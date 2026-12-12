package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
	"github.com/spf13/cobra"
)

// ErrDifferences reports a diff with changes when --exit-code is requested.
// Like git diff --exit-code, the status is the whole answer: the diff is
// already printed, so the boundary adds no diagnostic for it.
var ErrDifferences = errors.New("variables differ")

func newEnvCommand(app Application, options *commandOptions, streams ui.Streams, order declaredOrder) *cobra.Command {
	var env service.EnvOptions
	group := &cobra.Command{
		Use:   "env",
		Short: "Synchronize a local .env file with the linked application's variables",
		Long: `Synchronize dotenv with Coolify. Use --preview for preview variables and
--file - to stream dotenv on stdin or stdout.`,
		Example: `  coolship env pull
  coolship env diff
  coolship env push --dry-run`,
		Args: unknownSubcommand,
		RunE: func(command *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(command.OutOrStdout(), `Environment variables

  coolship env pull   Update .env from Coolify
  coolship env diff   Compare .env with Coolify
  coolship env push   Apply changes from .env to Coolify

Run coolship env --help for options.`)
			return err
		},
		Annotations: map[string]string{menuAnnotation: menuSubcommandsOnly},
	}
	group.PersistentFlags().StringVar(&env.File, "file", ".env", "Dotenv file, relative to the application root; - uses stdin or stdout")
	group.PersistentFlags().BoolVar(&env.Preview, "preview", false, "Act on the preview-deployment scope instead of the regular one")

	var reveal, exitCode bool
	diff := &cobra.Command{
		Use:         "diff",
		Annotations: map[string]string{targetAnnotation: targetFlag},
		Short:       "Compare the local file with the remote variables",
		Example: `  coolship env diff
  coolship env diff --target web --file - --json < .env.local`,
		Args: noArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			env.Options = options.Options
			if env.File == "-" {
				env.Input = streams.In
			}
			result, err := app.EnvDiff(command.Context(), env)
			if err != nil {
				return err
			}
			if err := ui.NewRenderer(streams, options.format).EnvDiff(result, reveal); err != nil {
				return err
			}
			if exitCode && !result.Clean() {
				return &service.ExitError{Code: 1, Err: ErrDifferences}
			}
			return nil
		},
	}
	diff.Flags().BoolVar(&reveal, "show-values", false, "Print values instead of masking them")
	diff.Flags().BoolVar(&exitCode, "exit-code", false, "Exit with status 1, and no further message, when there are differences")

	pull := &cobra.Command{
		Use:         "pull",
		Annotations: map[string]string{targetAnnotation: targetFlag},
		Short:       "Write the remote variables into the local file",
		Long: `Write remote variables to the local file or to stdout with --file -.
Dotenv output may contain secrets.`,
		Example: `  coolship env pull
  coolship env pull --target web --file - > .env.local`,
		Args: noArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			env.Options = options.Options
			if env.File == "-" && options.format == "json" {
				return inputError(errors.New("env pull --file - writes dotenv; use --format human or select a file for JSON output"))
			}
			result, err := app.EnvPull(command.Context(), env)
			if err != nil {
				return err
			}
			return ui.NewRenderer(streams, options.format).EnvPull(result)
		},
	}

	var push service.EnvPushOptions
	pushCommand := &cobra.Command{
		Use:         "push",
		Annotations: map[string]string{targetAnnotation: targetFlag},
		Short:       "Apply the local file to the remote variables",
		Long: `Apply local dotenv values to Coolify. Use --file - to read stdin with --yes.
Pruning requires a file on disk.`,
		Example: `  coolship env push --dry-run
  coolship env push
  coolship env push --target web --file - --no-input --yes < .env.local`,
		Args: noArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			env.Options = options.Options
			if env.File == "-" {
				env.Input = streams.In
			}
			push.EnvOptions = env
			prompter := ui.NewPrompter(streams)
			steps := ui.NewSteps(streams, options.format, []string{"Compare variables", "Write variables"})
			var result service.EnvPushResult
			var err error
			if !push.DryRun && push.File != "-" && steps.Live() {
				result, err = pushWithSteps(command.Context(), app, push, prompter, steps)
			} else {
				result, err = app.EnvPush(command.Context(), push, prompter.ConfirmPush)
			}
			if err != nil {
				return err
			}
			renderer := ui.NewRenderer(streams, options.format)
			if push.DryRun {
				return renderer.DryRun(result.Plan, result.Warnings)
			}
			return renderer.EnvPush(result)
		},
	}
	pushCommand.Flags().BoolVar(&push.Prune, "prune", false, "Delete remote variables that are not in the local file")
	pushCommand.Flags().BoolVar(&push.Force, "force", false, "Overwrite remote values Coolify withholds")
	approvalFlag(pushCommand, &push.Yes)
	dryRunFlag(pushCommand, &push.DryRun)

	group.AddCommand(pull, diff, pushCommand)
	order[group] = []*cobra.Command{pull, diff, pushCommand}
	return group
}

// pushWithSteps runs env push as a checklist: the comparison, then the
// write. The confirmation pauses the checklist, so the finished comparison
// stays above the plan it asks about; --yes answers it here, since the
// service's confirmation is where the comparison ends. Details name keys and
// counts, never values.
func pushWithSteps(ctx context.Context, app Application, options service.EnvPushOptions, prompter *ui.Prompter, steps *ui.Steps) (service.EnvPushResult, error) {
	defer steps.Close()
	yes := options.Yes
	options.Yes = false
	steps.Start(0)
	current := 0
	confirm := func(ctx context.Context, plan service.EnvPushPlan) (bool, error) {
		steps.Done(0, pushCounts(plan))
		current = -1
		if !yes {
			steps.Pause()
			accepted, err := prompter.ConfirmPush(ctx, plan)
			if err != nil || !accepted {
				return accepted, err
			}
			steps.Resume()
		}
		steps.Start(1)
		current = 1
		return true, nil
	}
	result, err := app.EnvPush(ctx, options, confirm)
	switch {
	case err == nil && current == 0:
		// An empty plan is never confirmed.
		steps.Done(0, "no changes")
		steps.Skip(1, "nothing to push")
	case err == nil && current == 1:
		steps.Done(1, pushKeys(result.Plan))
	case errors.Is(err, service.ErrCancelled) && current == -1:
		steps.Skip(1, "cancelled")
	case err != nil && current >= 0:
		steps.Fail(current, err)
	}
	return result, err
}

// pushCounts is what the comparison found, such as "2 to create, 1 to delete".
func pushCounts(plan service.EnvPushPlan) string {
	var parts []string
	for _, count := range []struct {
		n    int
		verb string
	}{{len(plan.Create), "create"}, {len(plan.Update), "update"}, {len(plan.Delete), "delete"}} {
		if count.n > 0 {
			parts = append(parts, fmt.Sprintf("%d to %s", count.n, count.verb))
		}
	}
	return strings.Join(parts, ", ")
}

// pushKeys names the variables written, by key only.
func pushKeys(plan service.EnvPushPlan) string {
	var keys []string
	for _, changes := range [][]service.EnvChange{plan.Create, plan.Update, plan.Delete} {
		for _, change := range changes {
			keys = append(keys, change.Key)
		}
	}
	return strings.Join(keys, ", ")
}
