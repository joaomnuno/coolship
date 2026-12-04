package ui

import (
	"fmt"
	"io"
	"strings"

	"github.com/joaomnuno/coolship/internal/service"
)

// DryRun presents the same plans that the workflows use before confirmation.
func (r *Renderer) DryRun(plan any, warnings []string) error {
	// Env push uses the original values to apply the plan. A public plan
	// carries only the keys, regardless of the output format.
	if env, ok := plan.(service.EnvPushPlan); ok {
		env.Create = maskChanges(env.Create)
		env.Update = maskChanges(env.Update)
		env.Delete = maskChanges(env.Delete)
		plan = env
	}
	if r.format == "json" {
		return writeJSON(r.streams.Out, struct {
			Plan     any      `json:"plan"`
			Warnings []string `json:"warnings,omitempty"`
		}{plan, warnings})
	}
	if err := r.warnings(warnings); err != nil {
		return err
	}
	var text strings.Builder
	text.WriteString("Dry run. No changes were made or resources reserved.\n")
	switch p := plan.(type) {
	case service.InitPlan:
		if p.NewDeployKey {
			fmt.Fprintf(&text, "Would create deploy key %s on %s for %s. Create the application after registering the key.\n",
				singleLine(p.DeployKey), singleLine(p.Instance), singleLine(p.Repository))
			break
		}
		if p.NewProject {
			fmt.Fprintf(&text, "Would create project %s.\n", singleLine(p.Project))
		}
		fmt.Fprintf(&text, "Would create %s in %s / %s on %s, then write target %s to %s.\n",
			singleLine(p.Name), singleLine(p.Project), singleLine(p.Environment), singleLine(p.Server), singleLine(p.Target), singleLine(p.Path))
		fmt.Fprintf(&text, "  Repository  %s (%s)\n  Build pack  %s\n", singleLine(p.Repository), singleLine(p.Branch), singleLine(p.BuildPack))
		if p.Port > 0 {
			fmt.Fprintf(&text, "  Port        %d\n", p.Port)
		}
		if p.GitHubApp != "" {
			fmt.Fprintf(&text, "  GitHub App  %s\n", singleLine(p.GitHubApp))
		}
		if p.DeployKey != "" {
			fmt.Fprintf(&text, "  Deploy key  %s\n", singleLine(p.DeployKey))
		}
		for _, field := range buildDetails(p) {
			fmt.Fprintf(&text, "  %-12s%s\n", field[0], singleLine(field[1]))
		}
		if p.Deploy {
			text.WriteString("Would deploy the application after linking.\n")
		}
	case service.LinkPlan:
		verb := "Would link"
		switch {
		case p.Unchanged:
			verb = "Already linked"
		case p.Converting:
			verb = "Would change configuration form and link"
		case p.Replacing:
			verb = "Would replace the binding for"
		}
		fmt.Fprintf(&text, "%s %s / %s / %s as target %s in %s.\n",
			verb, singleLine(p.Target.Project), singleLine(p.Target.Environment), singleLine(p.Target.Application), singleLine(p.Target.Target), singleLine(p.Path))
	case service.UnlinkPlan:
		fmt.Fprintf(&text, "Would remove bindings from %s.\n", singleLine(p.Path))
		if len(p.Targets) == 0 {
			fmt.Fprintf(&text, "  %s / %s / %s\n", singleLine(p.Binding.Project), singleLine(p.Binding.Environment), singleLine(p.Binding.Application))
		}
		for _, target := range p.Targets {
			fmt.Fprintf(&text, "  %s  %s / %s / %s\n", singleLine(target.Name), singleLine(target.Binding.Project), singleLine(target.Binding.Environment), singleLine(target.Binding.Application))
		}
	case service.DomainPlan:
		fmt.Fprintf(&text, "Requested domains for %s\n  Current   %s\n  Proposed  %s\n",
			singleLine(p.Target.Application), singleLine(domainList(p.Current, p.CurrentServices)), singleLine(domainList(p.Domains, p.Services)))
		if p.Redirect != "" {
			fmt.Fprintf(&text, "  Redirect  %s\n", singleLine(p.Redirect))
		}
		if p.Force {
			text.WriteString("Would bypass the server’s domain conflict check.\n")
		}
	case service.EnvPushPlan:
		fmt.Fprintf(&text, "Proposed %s variable changes for %s from %s\n", singleLine(p.Scope), singleLine(p.Target.Application), singleLine(p.File))
		for _, group := range []struct {
			label   string
			changes []service.EnvChange
		}{{"create", p.Create}, {"update", p.Update}, {"delete", p.Delete}} {
			for _, change := range group.changes {
				fmt.Fprintf(&text, "  %s  %s\n", group.label, singleLine(change.Key))
			}
		}
		for _, name := range p.Skipped {
			fmt.Fprintf(&text, "  skip withheld  %s\n", singleLine(name))
		}
	default:
		return fmt.Errorf("unsupported dry-run plan %T", plan)
	}
	_, err := io.WriteString(r.streams.Out, text.String())
	return err
}
