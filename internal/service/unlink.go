package service

import (
	"context"
	"errors"

	"github.com/joaomnuno/coolship/internal/project"
)

// Unlink removes the local binding. It needs no credentials and touches
// nothing remote.
func (a *App) Unlink(ctx context.Context, options UnlinkOptions, confirm ConfirmUnlink) (UnlinkResult, error) {
	if err := ctx.Err(); err != nil {
		return UnlinkResult{}, err
	}
	if options.All && options.Target != "" {
		return UnlinkResult{}, input(errors.New("--all cannot be combined with --target"))
	}
	p, err := project.Discover(project.Paths{CWD: options.CWD, ConfigPath: options.ConfigPath}, false)
	if err != nil {
		return UnlinkResult{}, input(err)
	}
	plan := UnlinkPlan{Path: p.ConfigPath, Binding: p.Config.Project, All: options.All}
	var key string
	if options.All {
		for _, name := range p.Config.TargetNames() {
			plan.Targets = append(plan.Targets, UnlinkTarget{Name: name, Binding: p.Config.Apps[name]})
		}
	} else {
		selected, binding, err := project.BindingToRemove(p, options.Target)
		if err != nil {
			return UnlinkResult{}, input(err)
		}
		key = selected
		if p.Config.Named() {
			plan.Targets = []UnlinkTarget{{Name: key, Binding: binding}}
		}
	}
	if options.DryRun {
		return UnlinkResult{Path: plan.Path, All: plan.All, Plan: plan}, nil
	}
	if !options.Yes {
		if confirm == nil {
			return UnlinkResult{}, input(errors.New("unlinking requires --yes when input is noninteractive"))
		}
		accepted, err := confirm(ctx, plan)
		if err != nil {
			return UnlinkResult{}, err
		}
		if !accepted {
			return UnlinkResult{}, ErrCancelled
		}
	}
	if err := ctx.Err(); err != nil {
		return UnlinkResult{}, err
	}
	if err := project.RemoveBinding(p, key); err != nil {
		return UnlinkResult{}, input(err)
	}
	result := UnlinkResult{Path: p.ConfigPath, All: plan.All}
	for _, target := range plan.Targets {
		result.Targets = append(result.Targets, target.Name)
	}
	return result, nil
}
