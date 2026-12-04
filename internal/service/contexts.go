package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/joaomnuno/coolship/internal/auth"
	"github.com/joaomnuno/coolship/internal/project"
)

// ContextStatusResult reports saved and effective context metadata separately.
type ContextStatusResult struct {
	Path            string          `json:"path"`
	Saved           []auth.Instance `json:"saved"`
	SavedDefault    *auth.Instance  `json:"saved_default"`
	DefaultState    string          `json:"default_state"`
	Effective       *auth.Instance  `json:"effective"`
	EffectiveSource string          `json:"effective_source,omitempty"`
	Detail          string          `json:"detail,omitempty"`
}

// ContextStatus inspects the credential store and project locally.
func (a *App) ContextStatus(ctx context.Context, options Options) (ContextStatusResult, error) {
	if err := ctx.Err(); err != nil {
		return ContextStatusResult{}, err
	}
	path, saved, err := auth.ReadContexts(options.CoolifyConfig)
	if err != nil {
		return ContextStatusResult{}, input(err)
	}
	result := ContextStatusResult{Path: path, Saved: saved, DefaultState: "missing"}
	for _, current := range saved {
		if !current.Default {
			continue
		}
		if result.SavedDefault != nil {
			result.SavedDefault = nil
			result.DefaultState = "ambiguous"
			break
		}
		result.SavedDefault, result.DefaultState = &current, "selected"
	}
	hasPair := a.deps.CredentialURL != "" || a.deps.CredentialToken != ""
	name, source := options.Context, "override"
	if (name == "" && !hasPair) || options.Target != "" || options.ConfigPath != "" {
		p, err := project.Discover(project.Paths{CWD: options.CWD, ConfigPath: options.ConfigPath}, false)
		if err == nil {
			target, selection := project.Select(p, options.Target, "")
			switch {
			case selection == nil:
				if name == "" && !hasPair {
					name, source = target.Binding.Context, "project"
				}
			case options.Target == "" && errors.Is(selection, project.ErrNotLinked):
				// A configuration can hold local settings before it has a binding.
			case options.Target == "" && errors.Is(selection, project.ErrTargetSelection):
				if name == "" && !hasPair {
					result.Detail = "Select a project target with --target to determine the effective context."
					return result, nil
				}
			default:
				return result, input(selection)
			}
		} else if !errors.Is(err, project.ErrNotLinked) || options.Target != "" || options.ConfigPath != "" {
			return result, input(err)
		}
	}
	if hasPair {
		selected, err := auth.Inspect(a.authOptions(options, "")).Selected("")
		if err != nil {
			return result, input(err)
		}
		result.Effective, result.EffectiveSource = &selected, "environment"
		return result, nil
	}
	if name != "" {
		selected, err := auth.NamedContext(saved, name)
		if err != nil {
			if options.Context != "" {
				return result, input(err)
			}
			result.Detail = err.Error()
			return result, nil
		}
		if result.DefaultState != "ambiguous" {
			result.Effective, result.EffectiveSource = &selected, source
			return result, nil
		}
	}
	switch result.DefaultState {
	case "ambiguous":
		result.Detail = "Several contexts are marked as default. Choose one with coolship context use NAME."
	case "missing":
		result.Detail = "No saved default. Pass --context NAME or run coolship context use NAME."
	default:
		selected, err := auth.NamedContext(saved, result.SavedDefault.Name)
		if err != nil {
			result.Detail = err.Error()
			return result, nil
		}
		result.Effective, result.EffectiveSource = &selected, "default"
	}
	return result, nil
}

type ContextUseResult struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Changed bool   `json:"changed"`
}

// UseContext updates the saved default without resolving or verifying a token.
func (a *App) UseContext(ctx context.Context, path, name string) (ContextUseResult, error) {
	if err := ctx.Err(); err != nil {
		return ContextUseResult{}, err
	}
	path, changed, err := auth.SetDefault(path, name)
	if errors.Is(err, auth.ErrInvalid) || errors.Is(err, auth.ErrContextNotFound) {
		return ContextUseResult{}, input(err)
	}
	if err != nil {
		return ContextUseResult{}, fmt.Errorf("select saved default: %w", err)
	}
	return ContextUseResult{Name: name, Path: path, Changed: changed}, nil
}
