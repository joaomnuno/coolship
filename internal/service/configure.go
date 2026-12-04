package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/joaomnuno/coolship/internal/auth"
	"github.com/joaomnuno/coolship/internal/preferences"
	"github.com/joaomnuno/coolship/internal/project"
)

// Config reports the effective local configuration for this invocation. It
// reads files only: a credential problem is a warning here, not a failure.
// The preferences report comes from Dependencies, as the executable already
// loaded it, once, before the command tree ran; Config assembles it into the
// result without a second read, so every caller gets the complete result.
func (a *App) Config(ctx context.Context, options Options) (ConfigResult, error) {
	if err := ctx.Err(); err != nil {
		return ConfigResult{}, err
	}
	p, err := project.Discover(project.Paths{CWD: options.CWD, ConfigPath: options.ConfigPath}, true)
	if err != nil {
		result, _ := a.configWithCredentials(ConfigResult{}, options, "")
		return result, input(err)
	}
	result := ConfigResult{GitRoot: p.GitRoot}
	if p.Exists {
		result.ConfigPath, result.ConfigRoot = p.ConfigPath, p.ConfigRoot
	} else if options.ConfigPath != "" {
		result, _ = a.configWithCredentials(result, options, "")
		return result, input(fmt.Errorf("project configuration %s does not exist", p.ConfigPath))
	}
	target, err := project.Select(p, options.Target, options.Environment)
	switch {
	case errors.Is(err, project.ErrNotLinked) && options.Target == "" && options.Environment == "":
		result.BindingStatus = "unlinked"
	case errors.Is(err, project.ErrTargetSelection) && options.Target == "" && options.Environment == "":
		result.BindingStatus = "target unselected"
	case err != nil:
		result, _ = a.configWithCredentials(result, options, "")
		return result, input(err)
	}
	result.Target, result.AppRoot, result.Binding = target.Key, target.AppRoot, target.Binding
	if target.Key != "" {
		configured := p.Config.Project.Environment
		if p.Config.Named() {
			configured = p.Config.Apps[target.Key].Environment
		}
		if options.Environment != "" && options.Environment != configured {
			result.Overrides = map[string]string{"environment": options.Environment}
		}
	}
	return a.configWithCredentials(result, options, target.Binding.Context)
}

func (a *App) configWithCredentials(result ConfigResult, options Options, configured string) (ConfigResult, error) {
	if options.Context != "" {
		if result.Overrides == nil {
			result.Overrides = map[string]string{}
		}
		result.Overrides["context"] = options.Context
	}
	authOptions := a.authOptions(options, configured)
	report := a.deps.InspectCredentials(authOptions)
	result.CredentialSource = report.Source
	result.CredentialPath = report.Path
	credentials, err := report.Selected(authOptions.Context)
	if err != nil {
		result.Warnings = append(result.Warnings, "Credentials: "+err.Error())
	} else {
		result.Instance = credentials.Name
		result.InstanceURL = credentials.URL
	}
	if a.deps.CredentialURL != "" {
		result.Warnings = append(result.Warnings, "COOLSHIP_URL and COOLSHIP_TOKEN select this invocation's instance; committed context is not used.")
	}
	result.Preferences = preferencesReport(a.deps.Preferences)
	if options.Context != "" && (errors.Is(err, auth.ErrContextNotFound) || errors.Is(err, auth.ErrInvalid)) {
		return result, input(err)
	}
	return result, nil
}

// preferencesReport describes the preferences file without a second read:
// the executable loaded it once, before the tree ran. Without a report there
// is no line to show.
func preferencesReport(report preferences.Report) *PreferencesReport {
	if report.Path == "" && report.Err == nil {
		return nil
	}
	out := &PreferencesReport{Path: report.Path, Present: report.Present, Preferences: report.Preferences}
	if report.Err != nil {
		out.Error = report.Err.Error()
		// The path is already its own field; keep only the cause.
		var typed *preferences.Error
		if errors.As(report.Err, &typed) {
			out.Error = typed.Err.Error()
		}
	}
	return out
}
