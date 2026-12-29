package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/sntns/nemo/pkg/bundle"
	"github.com/sntns/nemo/pkg/contract"
	"github.com/sntns/nemo/pkg/driver"
	"github.com/sntns/nemo/pkg/driver/drivertest"
	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/engine/enginetest"
	"github.com/sntns/nemo/pkg/event"
	"github.com/sntns/nemo/pkg/manifest"
	"github.com/sntns/nemo/pkg/orchestrator"
	"github.com/sntns/nemo/pkg/orchestrator/orchestratortest"
	"github.com/sntns/nemo/pkg/plugin"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/records/file"
	"github.com/sntns/nemo/pkg/target"
)

// fakeWorld has a target, a driver and a registry in memory. nemo built database
// and api; legacy is another builder's, whose credential applies to every
// action.
type fakeWorld struct {
	mu       sync.Mutex
	driver   *drivertest.FakeDriver
	target   *orchestratortest.FakeTarget
	bundles  map[string][]byte
	registry enginetest.Registry
	statuses map[string]string
	// currentTarget is what the host of the provider block leads to. It is target
	// until a test changes it.
	currentTarget *orchestratortest.FakeTarget
	// targetsByAddress replaces currentTarget for the tests that write an address in
	// the resource. A key has the orchestrator and the host, such as "swarm
	// ssh://vm1". No Docker answers at the other addresses.
	targetsByAddress map[string]*orchestratortest.FakeTarget
	// unreachableRun is the installation whose installer runs, but whose result
	// nemo cannot read, because it lost the connection.
	unreachableRun string
	// volumeListCount counts the calls to ListVolumes.
	volumeListCount int
	// cannotDeleteRecords is true while the shared records cannot be removed.
	cannotDeleteRecords bool
	// isStoreDown is true while the shared records cannot be read.
	isStoreDown bool
	// losesUnlock is true while the shared records remove a lock, but answer with an error.
	losesUnlock bool
	// refusedStatus is the status of the last operation that the shared records cannot
	// save. It is empty if they save everything.
	refusedStatus records.RunStatus
	// missingDriver is the installer driver that this computer cannot open.
	missingDriver string
	// failures are why the installer of an installation fails, by its name.
	failures map[string]string
	engine   *engine.Engine
}

func newFakeWorld(t *testing.T) *fakeWorld {
	t.Helper()
	world := &fakeWorld{
		driver:   drivertest.NewFakeDriver(),
		target:   orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "k2x9"}),
		bundles:  map[string][]byte{},
		statuses: map[string]string{"database": "Ready"},
		failures: map[string]string{},
	}
	world.currentTarget = world.target
	text := map[string]any{"type": "string"}
	world.pushBundle(t, "database", "16.2.0", true, map[string]any{
		"definitions": map[string]any{"text": text},
		"outputs": map[string]any{
			"url": map[string]any{
				"definition": "text",
				"path":       "/cnab/app/outputs/url",
				"applyTo":    []any{"install", "upgrade"},
			},
			"status": map[string]any{
				"definition": "text",
				"path":       "/cnab/app/outputs/status",
				"applyTo":    []any{"io.cnab.status"},
			},
		},
		"actions": map[string]any{"io.cnab.status": map[string]any{"modifies": false}},
	})
	world.pushBundle(t, "api", "1.4.0", true, map[string]any{
		"definitions": map[string]any{"text": text, "level": map[string]any{"type": "string", "default": "warn"}},
		"parameters": map[string]any{
			"log-level": map[string]any{"definition": "level", "destination": map[string]any{"env": "LOG_LEVEL"}},
			"payment-key": map[string]any{
				"definition":  "text",
				"destination": map[string]any{"env": "PAYMENT_KEY"},
				"applyTo":     []any{"install", "upgrade"},
			},
			"db-url": map[string]any{
				"definition":  "text",
				"destination": map[string]any{"env": "DB_URL"},
				"applyTo":     []any{"install", "upgrade"},
			},
		},
		"custom": map[string]any{
			"io.cnab.dependencies": map[string]any{"requires": map[string]any{"db": map[string]any{"bundle": "registry.example.com/shop/database"}}},
			"io.cnab.parameter-sources": map[string]any{"db-url": map[string]any{
				"priority": []any{"dependencies.output"},
				"sources":  map[string]any{"dependencies.output": map[string]any{"dependency": "db", "name": "url"}},
			}},
		},
	})
	world.pushBundle(t, "legacy", "1.0.0", false, map[string]any{
		"credentials": map[string]any{"vendor-token": map[string]any{"env": "VENDOR_TOKEN", "required": true}},
	})
	world.driver.RegisterProgram(formatInstallerImage("database", "16.2.0"), func(_ context.Context, operation driver.Operation, _ event.Sink) driver.Exit {
		world.mu.Lock()
		defer world.mu.Unlock()
		if operation.Action == "io.cnab.status" {
			return driver.Exit{Outputs: map[string][]byte{"status": []byte(`{"status":"` + world.statuses["database"] + `","message":"shop_database 0/1 running"}`)}}
		}
		return driver.Exit{Outputs: map[string][]byte{"url": []byte("postgres://shop_database:5432")}}
	})
	world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), func(_ context.Context, operation driver.Operation, _ event.Sink) driver.Exit {
		world.mu.Lock()
		defer world.mu.Unlock()
		if message := world.failures["api"]; message != "" && operation.Action != "uninstall" {
			return driver.Exit{Code: 1, Message: message}
		}
		if operation.Action != "uninstall" && operation.Environment["DB_URL"] == "" {
			return driver.Exit{Code: 1, Message: "no DB_URL"}
		}
		return driver.Exit{}
	})
	world.driver.RegisterProgram(formatInstallerImage("legacy", "1.0.0"), func(_ context.Context, operation driver.Operation, _ event.Sink) driver.Exit {
		if operation.Environment["VENDOR_TOKEN"] == "" {
			return driver.Exit{Code: 1, Message: "no VENDOR_TOKEN"}
		}
		return driver.Exit{}
	})
	var err error
	plugins := enginetest.Plugins(world, world.driver, world.target)
	// They check the compose files of a bundle, which these bundles do not have.
	plugins.ProjectValidators = nil
	world.driver.SetDeployFunc(func(operation driver.Operation) {
		if operation.Access == nil {
			return
		}
		if operation.Action == "uninstall" {
			world.findTarget(operation.Access.Environment["DOCKER_HOST"]).UninstallInstallation(operation.Stack, operation.Installation)
			return
		}
		world.findTarget(operation.Access.Environment["DOCKER_HOST"]).DeployInstallation(operation.Stack, operation.Installation)
	})
	for name := range plugins.Orchestrators {
		plugins.Orchestrators[name] = func(config plugin.Config) (orchestrator.Orchestrator, error) {
			endpoint := config.Endpoint
			if endpoint.Host == "" && endpoint.Context == "" && endpoint.Socket != "" {
				endpoint.Host = "unix://" + endpoint.Socket // as nemo does
			}
			address := name + " " + endpoint.String()
			openedOrchestrator, err := world.findTarget(address).Open(config)
			if err != nil {
				return nil, err
			}
			return fakeOrchestrator{
				FakeOrchestrator: openedOrchestrator.(*orchestratortest.FakeOrchestrator),
				world:            world,
				address:          address,
			}, nil
		}
	}
	for name := range plugins.Drivers {
		plugins.Drivers[name] = func(plugin.Config) (driver.Driver, error) {
			if name == world.missingDriver {
				return nil, fmt.Errorf("no Docker for the %s driver", name)
			}
			return fakeDriver{FakeDriver: world.driver, world: world}, nil
		}
	}
	plugins.Records = records.StoreFactories{file.Scheme: func(location records.Location) (records.Store, error) {
		store, err := file.Open(location)
		return fakeStore{Store: store, world: world}, err
	}}
	world.engine, err = engine.New(engine.WithPlugins(plugins))
	if err != nil {
		t.Fatal(err)
	}
	return world
}

// fakeDriver is a driver that can lose the connection to a running installer.
type fakeDriver struct {
	*drivertest.FakeDriver
	world *fakeWorld
}

func (d fakeDriver) Wait(ctx context.Context, runReference driver.RunReference, outputPaths map[string]string) (driver.Exit, error) {
	if runReference.Installation == d.world.unreachableRun {
		return driver.Exit{}, errors.New("connection lost")
	}
	return d.FakeDriver.Wait(ctx, runReference, outputPaths)
}

// fakeOrchestrator counts the calls to ListVolumes.
type fakeOrchestrator struct {
	*orchestratortest.FakeOrchestrator
	world *fakeWorld
	// address is a key of targetsByAddress.
	address string
}

func (o fakeOrchestrator) GetIdentity(ctx context.Context) (target.Identity, error) {
	if o.world.targetsByAddress != nil && o.world.targetsByAddress[o.address] == nil {
		return target.Identity{}, fmt.Errorf("cannot connect to %s", o.address)
	}
	return o.FakeOrchestrator.GetIdentity(ctx)
}

func (o fakeOrchestrator) GetAccess(ctx context.Context) (target.Access, error) {
	access, err := o.FakeOrchestrator.GetAccess(ctx)
	if o.world.targetsByAddress != nil {
		access.Environment["DOCKER_HOST"] = o.address
	}
	return access, err
}

// findTarget returns the Docker that an address leads to.
func (w *fakeWorld) findTarget(address string) *orchestratortest.FakeTarget {
	addressedTarget := w.targetsByAddress[address]
	if addressedTarget != nil {
		return addressedTarget
	}
	return w.currentTarget
}

func (o fakeOrchestrator) ListVolumes(ctx context.Context) ([]target.VolumeSummary, error) {
	o.world.mu.Lock()
	o.world.volumeListCount++
	o.world.mu.Unlock()
	return o.FakeOrchestrator.ListVolumes(ctx)
}

// fakeStore is a shared place of records that can be down.
type fakeStore struct {
	records.Store
	world *fakeWorld
}

func (s fakeStore) Get(ctx context.Context) ([]byte, error) {
	s.world.mu.Lock()
	defer s.world.mu.Unlock()
	if s.world.isStoreDown {
		return nil, errors.New("503 Service Unavailable")
	}
	return s.Store.Get(ctx)
}

func (s fakeStore) Put(ctx context.Context, document []byte) error {
	var stackRecords struct {
		LastOperation struct {
			Status records.RunStatus `json:"status"`
		} `json:"lastOperation"`
	}
	if err := json.Unmarshal(document, &stackRecords); err != nil {
		return err
	}
	s.world.mu.Lock()
	refusedStatus := s.world.refusedStatus
	s.world.mu.Unlock()
	if refusedStatus != "" && stackRecords.LastOperation.Status == refusedStatus {
		return errors.New("cannot save the records")
	}
	return s.Store.Put(ctx, document)
}

func (s fakeStore) Unlock(ctx context.Context, lockID string) error {
	err := s.Store.Unlock(ctx, lockID)
	s.world.mu.Lock()
	defer s.world.mu.Unlock()
	if s.world.losesUnlock {
		return errors.New("connection reset by peer")
	}
	return err
}

func (s fakeStore) Delete(ctx context.Context) error {
	if s.world.cannotDeleteRecords {
		return errors.New("403 AccessDenied")
	}
	return s.Store.Delete(ctx)
}

func (s fakeStore) ListStacks(ctx context.Context) ([]string, error) {
	return s.Store.(records.StackLister).ListStacks(ctx)
}

func (w *fakeWorld) setStoreDown(isDown bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.isStoreDown = isDown
}

// setFailure makes the installer of an installation fail with this message, or work again
// if it is empty.
func (w *fakeWorld) setFailure(installationName, message string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failures[installationName] = message
}

// newSharedStack returns a stack with a database, whose records are in a folder.
func newSharedStack(name, folder string) engine.Stack {
	return engine.Stack{
		Manifest: &manifest.Manifest{
			SchemaVersion: manifest.SchemaVersion,
			Name:          name,
			Remote:        "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}",
			Records:       folder,
			Target:        manifest.Target{Orchestrator: "swarm"},
			Installations: []manifest.Installation{
				{
					Name:   "database",
					Bundle: manifest.BundleRef{Version: "16.2.0"},
				},
			},
		},
	}
}

func formatInstallerImage(name, version string) string {
	return "registry.example.com/shop/" + name + ":" + version + "-installer"
}

// pushBundle puts a bundle in the registry. One that nemo built has the document of
// its compose file.
func (w *fakeWorld) pushBundle(t *testing.T, name, version string, isBuiltByNemo bool, document map[string]any) {
	t.Helper()
	document["schemaVersion"] = "1.2.0"
	document["name"] = name
	document["version"] = version
	document["invocationImages"] = []any{map[string]any{"imageType": "docker", "image": formatInstallerImage(name, version)}}
	if isBuiltByNemo {
		custom, _ := document["custom"].(map[string]any)
		if custom == nil {
			custom = map[string]any{}
		}
		custom["io.nemo.contract"] = 2
		custom["io.nemo.compose"] = map[string]any{"schemaVersion": "1.0.0", "compose": []any{map[string]any{"config": map[string]any{"services": map[string]any{name: map[string]any{"image": name}}}}}}
		document["custom"] = custom
		addNemoParameters(document)
	}
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	w.bundles["docker://registry.example.com/shop/"+name+":"+version] = data
	w.registry.Push("docker://registry.example.com/shop/"+name+":"+version, "sha256:"+strings.Repeat(name[:1], 64), data)
}

// addNemoParameters adds the parameters of every bundle that nemo builds, which have the
// networks and the volumes of the manifest.
func addNemoParameters(document map[string]any) {
	definitions, _ := document["definitions"].(map[string]any)
	if definitions == nil {
		definitions = map[string]any{}
	}
	parameters, _ := document["parameters"].(map[string]any)
	if parameters == nil {
		parameters = map[string]any{}
	}
	for name, variable := range map[string]string{
		contract.ParameterNetworks: "NEMO_NETWORKS",
		contract.ParameterVolumes:  "NEMO_VOLUMES",
	} {
		definitions[name] = map[string]any{"type": "object"}
		parameters[name] = map[string]any{
			"definition":  name,
			"destination": map[string]any{"env": variable},
		}
	}
	document["definitions"] = definitions
	document["parameters"] = parameters
}

// Pull reads a bundle by its digest, or by what its tag names now.
func (w *fakeWorld) Pull(ctx context.Context, address, digest string) (bundle.PulledBundle, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.registry.Pull(ctx, address, digest)
}

func (w *fakeWorld) ListTags(ctx context.Context, repository string) ([]string, error) {
	return w.registry.ListTags(ctx, repository)
}

// listOperations returns what the installers ran, in order, such as "install
// api". It leaves out the status actions.
func (w *fakeWorld) listOperations() []string {
	var operationNames []string
	for _, operation := range w.driver.Operations() {
		if operation.Action == "io.cnab.status" {
			continue
		}
		operationNames = append(operationNames, operation.Action+" "+operation.Installation)
	}
	return operationNames
}

// newProviderFactories gives the provider to the terraform command that a test
// runs, inside this process.
func (w *fakeWorld) newProviderFactories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"nemo": providerserver.NewProtocol6WithError(New("test", w.engine)()),
	}
}

func (w *fakeWorld) setStatus(installationName, status string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.statuses[installationName] = status
}

// readRecords reads the records of the stack shop in a shared folder. It returns
// nil if there are none.
func (w *fakeWorld) readRecords(t *testing.T, folder string) *records.StackRecords {
	t.Helper()
	stack := engine.Stack{
		Manifest: &manifest.Manifest{
			SchemaVersion: manifest.SchemaVersion,
			Name:          "shop",
			Records:       folder,
		},
	}
	stackRecords, _, err := w.engine.GetRecords(t.Context(), stack)
	if err != nil {
		t.Fatal(err)
	}
	return stackRecords
}
