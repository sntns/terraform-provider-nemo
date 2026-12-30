package provider

import (
	"errors"
	"fmt"
	"runtime"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/sntns/nemo/pkg/errdefs"
	"github.com/sntns/nemo/pkg/labels"
	"github.com/sntns/nemo/pkg/records"
)

// convertError converts an error of the engine into diagnostics. It adds what
// to do about the error in a Terraform configuration.
func convertError(err error) diag.Diagnostics {
	var diags diag.Diagnostics
	diagnostics := errdefs.AsDiagnostics(err).AddRemedyDetails(formatRemedy)
	var lockError *records.LockError
	if errors.As(err, &lockError) && lockError.OutlivesProcess && lockError.Info.ID != "" {
		diags.AddError(
			err.Error(),
			fmt.Sprintf("If that command is no longer running, remove the lock with nemo stack unlock %s %s --records RECORDS, where RECORDS is the attribute records of the resource.", lockError.Stack, quoteForShell(lockError.Info.ID)),
		)
		return diags
	}

	for _, diagnostic := range diagnostics {
		summary := diagnostic.Summary
		subjectName, attributePath := findAttribute(diagnostic.Subject)
		if subjectName != "" {
			summary = subjectName + ": " + diagnostic.Summary
		}
		if diagnostic.Severity == errdefs.SeverityWarning {
			diags.AddWarning(summary, diagnostic.Detail)
			continue
		}
		if attributePath.Equal(path.Empty()) {
			diags.AddError(summary, diagnostic.Detail)
			continue
		}
		diags.AddAttributeError(attributePath, summary, diagnostic.Detail)
	}
	if !diags.HasError() {
		diags.AddError("nemo", err.Error())
	}
	return diags
}

// formatRemedy returns what to write in the configuration to fix a problem.
func formatRemedy(remedy errdefs.Remedy) string {
	switch remedy.Code {
	case errdefs.RemedyGiveCredential:
		credentials := strings.Join(remedy.Inputs, ", ")
		return fmt.Sprintf("Add %s to the credentials of the stack or of installations[%q]. Or add it to the credentials of the provider block, which are also used to uninstall.", credentials, remedy.Installation)

	case errdefs.RemedyGiveCredentialAgain:
		credentials := strings.Join(remedy.Inputs, ", ")
		return fmt.Sprintf("Add %s to the credentials of the provider block, the only ones that are used to uninstall.", credentials)

	case errdefs.RemedyGiveParameterAgain:
		parameters := strings.Join(remedy.Inputs, ", ")
		return fmt.Sprintf("Add %s to the parameters of the provider block, the only ones that are used to uninstall.", parameters)

	case errdefs.RemedyGiveOutput:
		return fmt.Sprintf("Add this output to external.outputs of installations[%q].", remedy.Installation)

	case errdefs.RemedyBindDependency:
		return fmt.Sprintf("Set dependencies = { %s = \"INSTALLATION\" } in installations[%q]. If the dependency is provided outside the stack, declare it as an installation with external.", remedy.Dependency, remedy.Installation)

	case errdefs.RemedyCopyBundle:
		return "To copy the bundle: nemo bundle copy " + quoteForShell(remedy.BundleAddress) + " docker://REGISTRY/REPOSITORY"

	case errdefs.RemedyRestoreInstaller:
		return fmt.Sprintf("If the bundle no longer exists anywhere, remove by hand the resources with both labels %s=%s and %s=%s, then run terraform state rm nemo_stack.NAME to remove the whole stack from the state.", labels.Stack, remedy.Stack, labels.Installation, remedy.Installation)

	case errdefs.RemedyReadRunResult:
		return fmt.Sprintf("Set target.host or target.context to the Docker of %s and apply, to read the result of the run. Then set the current one again.", remedy.Target)

	case errdefs.RemedyUninstallFromTarget:
		return "If another configuration installed it there, uninstall it with this one. If this resource left it there, do it with the nemo command. " + formatLeftTargetAdvice(remedy.Stack, remedy.Target)

	case errdefs.RemedyFindRecords:
		return "Destroy the stack where its records are: in the state of another configuration, in a shared location, or in the folder ~/.nemo of a user."

	default:
		return ""
	}
}

// formatLeftTargetAdvice says how to remove a stack from a target that the resource left. Only
// the nemo command does it, so the records must be in a place that it can read.
func formatLeftTargetAdvice(stackName, targetName string) string {
	targetFlag := quoteForShell(strings.Replace(targetName, " ", ":", 1))
	return fmt.Sprintf("To uninstall it from there, write the attribute manifest of the resource in a file, and run nemo down -f FILE --host ADDRESS --target %[1]s, or with --context CONTEXT instead of --host. "+
		"If %[2]s no longer exists, run nemo stack rm %[3]s --target %[1]s --records RECORDS --force, where RECORDS is the attribute records. "+
		"If the resource has no records, first set it and apply.", targetFlag, targetName, stackName)
}

// findAttribute returns the name to show for a place of the manifest, such as
// target.volumes.data. If the place is an attribute of the resource, it also
// returns its path, so that Terraform shows the line of the configuration.
// Otherwise the path is empty: the place is in the provider block, or it is not
// in the manifest, such as the name of an installation.
func findAttribute(manifestPlace string) (name string, attributePath path.Path) {
	block, key, _ := strings.Cut(manifestPlace, ".")
	switch block {
	case "remote", "records":
		attributePath = path.Root(block)

	case "target":
		if key == "tls" || strings.HasPrefix(key, "tls.") || key == "kubernetes.kubeconfig" {
			return key + " of the provider block", path.Empty()
		}
		volumeType, isVolumeType := strings.CutPrefix(key, "volumes.")
		if isVolumeType {
			attributePath = path.Root(block).AtName("volumes").AtMapKey(volumeType)
			break
		}
		attributePath = appendAttributes(path.Root(block), key)

	case "installer":
		if key == "kubernetes.kubeconfig" {
			return manifestPlace + " of the provider block", path.Empty()
		}
		key = strings.Replace(key, "gracePeriod", "grace_period", 1)
		key = strings.Replace(key, "gillImage", "gill_image", 1)
		attributePath = appendAttributes(path.Root(block), key)

	default:
		return manifestPlace, path.Empty()
	}
	return attributePath.String(), attributePath
}

// appendAttributes returns the path of an attribute inside another one. keys is
// a list such as kubernetes.context, and may be empty.
func appendAttributes(attributePath path.Path, keys string) path.Path {
	for key := range strings.SplitSeq(keys, ".") {
		if key != "" {
			attributePath = attributePath.AtName(key)
		}
	}
	return attributePath
}

// quoteForShell quotes an argument of a command to copy, if a shell would read
// it otherwise. A Windows path may have a tilde in the middle, such as
// C:\Users\RUNNER~1.
func quoteForShell(argument string) string {
	if !strings.HasPrefix(argument, "~") && !strings.ContainsAny(argument, " \t\n?&*;|<>()$`\"'#=[]{}!") {
		return argument
	}
	if runtime.GOOS == "windows" {
		return quoteForWindows(argument)
	}
	return "'" + strings.ReplaceAll(argument, "'", `'\''`) + "'"
}

// quoteForWindows quotes an argument for cmd.exe and for PowerShell, since the provider does
// not know which one the user has.
func quoteForWindows(argument string) string {
	// PowerShell runs what is in $(...), even between double quotes. It also reads curly quotes
	// as straight ones.
	if !strings.ContainsAny(argument, "$`“”„‘’‚‛") {
		// cmd.exe does not know the single quote. Both read two double quotes as one.
		return `"` + strings.ReplaceAll(argument, `"`, `""`) + `"`
	}
	// No quote is right for both shells, and cmd.exe would run what follows such a character
	if strings.ContainsAny(argument, "&|<>^\"‘’‚‛") {
		return "ARGUMENT"
	}
	return "'" + strings.ReplaceAll(argument, "'", "''") + "'"
}
