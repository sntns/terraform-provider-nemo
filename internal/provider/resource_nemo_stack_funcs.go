package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/cnabio/cnab-go/secrets/host"
	"github.com/cnabio/cnab-go/valuesource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/sntns/nemo/pkg/credentials"
	"github.com/sntns/nemo/pkg/nemo"
	"github.com/sntns/nemo/pkg/progress"
	"github.com/sntns/nemo/pkg/runtime"
	"github.com/sntns/nemo/pkg/stack"
	"github.com/sntns/nemo/pkg/storage"
	"github.com/sntns/nemo/pkg/storage/volume"
	"github.com/sntns/nemo/pkg/target"
)

// owner is the tool nemo records as the manager of the stacks the provider
// writes.
const owner = "terraform"

// up brings the stack to its manifest, as nemo up does.
func up(ctx context.Context, manifest stack.Stack, purge bool) error {
	return withNemo(func(api *nemo.Nemo) error {
		_, err := api.Up(ctx, nemo.UpRequest{Stack: manifest, Purge: purge, Progress: logged(ctx)})
		return err
	})
}

// down uninstalls every installation of the stack, as nemo down does.
func down(ctx context.Context, manifest stack.Stack, purge bool) error {
	return withNemo(func(api *nemo.Nemo) error {
		_, err := api.Down(ctx, nemo.DownRequest{Name: manifest.Name, Manifest: &manifest, Purge: purge, Progress: logged(ctx)})
		return err
	})
}

// withNemo runs the operation with a nemo of its own: the stack's records
// are on its target, nothing is kept where Terraform runs.
func withNemo(operation func(*nemo.Nemo) error) error {
	home, err := os.MkdirTemp("", "terraform-provider-nemo-")
	if err != nil {
		return err
	}
	api, err := nemo.New(nemo.Options{Home: home, Owner: owner})
	if err != nil {
		return errors.Join(err, os.RemoveAll(home))
	}
	return errors.Join(operation(api), os.RemoveAll(home))
}

// installedOn returns the installations of the stack its target has, those
// uninstalled left out.
func installedOn(ctx context.Context, manifest stack.Stack) (_ []storage.Installation, err error) {
	api, err := runtime.Connect(manifest.Target)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, api.Close()) }()
	records, err := volume.Open(ctx, api, manifest.Name, manifest.Target.Volumes, false)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, records.Close(ctx)) }()
	installations, err := records.ListInstallations(ctx, manifest.Name)
	var present []storage.Installation
	for _, installation := range installations {
		if !installation.IsUninstalled() {
			present = append(present, installation)
		}
	}
	return present, err
}

// plannedObjects works out the objects the stack will have once an apply
// brought it to its manifest, as nemo up plans before it acts.
func plannedObjects(ctx context.Context, manifest stack.Stack) (objects []storage.ObjectUse, err error) {
	err = withNemo(func(api *nemo.Nemo) error {
		plan, err := api.Plan(ctx, nemo.UpRequest{Stack: manifest})
		objects = plan.Objects
		return err
	})
	return objects, err
}

// objectsAfter reads the objects of the stack once an apply ran. When its
// records can't be read, they are those the plan worked out, else none,
// with a warning.
func objectsAfter(ctx context.Context, manifest stack.Stack, planned types.List, diags *diag.Diagnostics) types.List {
	present, err := installedOn(ctx, manifest)
	if err != nil {
		diags.AddWarning("nemo stack objects unread", err.Error())
		if !planned.IsUnknown() && !planned.IsNull() {
			return planned
		}
	}
	return flattenObjects(storage.Objects(present), diags)
}

// refreshInstallations brings the model to the installations its target
// has: it drops those uninstalled, sets the version deployed of those that
// give one, and adds those Terraform does not know, by their names and
// versions. A stack just imported gets its target and installer from them
// too. Whoever reaches the target can write them: the model keeps the
// address the import reached, and takes no TLS source nor kubeconfig,
// which would be read where Terraform runs, and no bundle nor override,
// which nemo would load there and give the stack's credentials when it
// destroys the stack. The installations nemo makes for the objects several
// bundles share are no bundles: they are left out, and their objects are
// in objects, with all the others.
func refreshInstallations(ctx context.Context, model *nemoStackResourceModel, present []storage.Installation, diags *diag.Diagnostics) {
	model.Objects = flattenObjects(storage.Objects(present), diags)
	present = slices.DeleteFunc(slices.Clone(present), storage.Installation.IsObject)
	if model.Installations == nil && len(present) > 0 {
		imported, installer := present[0].Target, present[0].Installer
		imported.Host, imported.Context, imported.TLS = "", "", nil
		if reached := model.Target; reached != nil {
			imported.Host, imported.Context = reached.Host.ValueString(), reached.Context.ValueString()
		}
		if kubernetes := installer.Kubernetes; kubernetes != nil {
			installer.Kubernetes = &target.Kubernetes{Namespace: kubernetes.Namespace}
		}
		model.Target = flattenTarget(ctx, imported, diags)
		model.Installer = flattenInstaller(installer)
		model.PurgeOnDestroy = types.BoolValue(false)
	}
	byName := map[string]storage.Installation{}
	for _, installation := range present {
		byName[installation.Name] = installation
	}
	var installations []nemoStackInstallationModel
	for _, known := range model.Installations {
		if known.External != nil {
			installations = append(installations, known)
			continue
		}
		installation, ok := byName[known.Name.ValueString()]
		if !ok {
			continue
		}
		if !known.Version.IsNull() {
			known.Version = optionalString(deployedVersion(installation))
		}
		installations = append(installations, known)
		delete(byName, installation.Name)
	}
	for _, installation := range present {
		if _, unknown := byName[installation.Name]; unknown {
			unknown := nemoStackInstallationModel{
				Name:       types.StringValue(installation.Name),
				Version:    types.StringNull(),
				Repository: types.StringNull(),
				File:       types.StringNull(),
				Parameters: types.MapNull(types.StringType),
			}
			if installation.Bundle.File == "" {
				unknown.Version = optionalString(deployedVersion(installation))
			}
			installations = append(installations, unknown)
		}
	}
	model.Installations = installations
	model.ID = model.Name
}

// encodeManifest writes the manifest, its values redacted as nemo's records
// keep them.
func encodeManifest(manifest stack.Stack, diags *diag.Diagnostics) types.String {
	manifest.Credentials = credentials.Recorded(manifest.Credentials)
	manifest.Installations = slices.Clone(manifest.Installations)
	for i, installation := range manifest.Installations {
		manifest.Installations[i].Credentials = credentials.Recorded(installation.Credentials)
		if external := installation.External; external != nil {
			outputs := map[string]valuesource.Source{}
			for name, source := range external.Outputs {
				outputs[name] = *credentials.RecordedSource(&source)
			}
			manifest.Installations[i].External = &storage.External{Outputs: outputs}
		}
	}
	if tls := manifest.Target.TLS; tls != nil {
		manifest.Target.TLS = &target.TLS{CA: credentials.RecordedSource(tls.CA), Cert: credentials.RecordedSource(tls.Cert), Key: credentials.RecordedSource(tls.Key)}
	}
	encoded, err := stack.Encode(manifest, stack.YAML)
	if err != nil {
		diags.AddError("nemo stack manifest failed", err.Error())
		return types.StringNull()
	}
	return types.StringValue(string(encoded))
}

// bounded is the context of an operation, with the deadline its timeout
// gives it, else none: nemo bounds each action itself.
func bounded(ctx context.Context, timeout func(context.Context, time.Duration) (time.Duration, diag.Diagnostics), diags *diag.Diagnostics) (context.Context, context.CancelFunc) {
	duration, timeoutDiags := timeout(ctx, 0)
	diags.Append(timeoutDiags...)
	if duration <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, duration)
}

// logged writes nemo's progress to Terraform's logs, TF_LOG=INFO.
func logged(ctx context.Context) progress.Sink {
	return progress.SinkFunc(func(event progress.Event) {
		tflog.Info(ctx, event.Group+": "+event.Item, map[string]any{
			"installation": event.Installation, "state": event.State, "message": event.Message,
		})
	})
}

// importID splits an import ID into the Docker's address and the stack's
// name: NAME, or HOST/NAME.
func importID(id string) (string, string, error) {
	host, name := "", id
	if strings.Contains(id, "://") {
		index := strings.LastIndex(id, "/")
		host, name = id[:index], id[index+1:]
	}
	if !dockerName.MatchString(name) {
		return "", "", fmt.Errorf("%q: the stack's name, after the address of its Docker when the environment's is not the one: shop, or tcp://10.1.0.10:2376/shop", id)
	}
	return host, name, nil
}

// importIDOf is the import ID of the stack.
func importIDOf(manifest stack.Stack) string {
	if host := manifest.Target.Host; host != "" {
		return host + "/" + manifest.Name
	}
	return manifest.Name
}

// contentHash is the SHA-256 of what the stack deploys and Terraform keeps
// the source of only: its bundle files, in the installations' order, then
// the values of its credentials given by a file, a variable or a command, as
// the apply reads them. None without any. A credential that can't be read
// counts as such: the apply tells why, when an action needs it.
func contentHash(manifest stack.Stack) (types.String, error) {
	sum, hashed := sha256.New(), false
	add := func(data []byte, labels ...any) {
		digest := sha256.Sum256(data)
		fmt.Fprintln(sum, append(labels, hex.EncodeToString(digest[:]))...)
		hashed = true
	}
	for _, installation := range manifest.Installations {
		if installation.Bundle.File == "" {
			continue
		}
		data, err := os.ReadFile(installation.Bundle.File)
		if err != nil {
			return types.StringNull(), err
		}
		add(data)
	}
	credentials := func(scope string, strategies []valuesource.Strategy) {
		for _, strategy := range strategies {
			if strategy.Source.Key != host.SourceValue {
				value, err := (&host.SecretStore{}).Resolve(strategy.Source.Key, strategy.Source.Value)
				add([]byte(value), scope, strategy.Name, err == nil)
			}
		}
	}
	credentials("", manifest.Credentials)
	for _, installation := range manifest.Installations {
		credentials(installation.Name, installation.Credentials)
		if installation.External != nil {
			for _, name := range slices.Sorted(maps.Keys(installation.External.Outputs)) {
				credentials(installation.Name+" output", []valuesource.Strategy{{Name: name, Source: installation.External.Outputs[name]}})
			}
		}
	}
	if !hashed {
		return types.StringNull(), nil
	}
	return types.StringValue(hex.EncodeToString(sum.Sum(nil))), nil
}

// checkBundles loads the bundle of each installation the plan adds or takes
// from another source, as the apply will: one that is not there, or is not
// the installation's, fails the plan. A bundle.json, rebuilt at its path,
// is read at every plan. An installation whose bundle an apply computes is
// left to that apply.
func checkBundles(ctx context.Context, model nemoStackResourceModel, planned, current stack.Stack, diags *diag.Diagnostics) {
	if model.Remote.IsUnknown() {
		return
	}
	deployed := map[string]string{}
	for _, installation := range current.Installations {
		if source, err := current.Source(installation); err == nil {
			deployed[installation.Name] = source
		}
	}
	for i, installation := range planned.Installations {
		given := model.Installations[i]
		if installation.External != nil || given.Version.IsUnknown() || given.Repository.IsUnknown() || given.File.IsUnknown() {
			continue
		}
		at := path.Root("installations").AtListIndex(i)
		source, err := planned.Source(installation)
		if err != nil {
			diags.AddAttributeError(at, "nemo stack bundle unknown", err.Error())
			continue
		}
		if installation.Bundle.File == "" && deployed[installation.Name] == source {
			continue
		}
		loaded, err := nemo.LoadBundle(ctx, source)
		if err != nil {
			diags.AddAttributeError(at, "nemo stack bundle unreadable", fmt.Sprintf("%s: %s", source, err))
			continue
		}
		if loaded.Definition.Name != installation.Name {
			diags.AddAttributeError(at, "nemo stack bundle of another installation",
				fmt.Sprintf("the bundle at %s is %s, not %s: an installation is named after its bundle", source, loaded.Definition.Name, installation.Name))
		}
	}
}
