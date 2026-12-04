package cmd

import (
	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
	"github.com/spf13/cobra"
)

func newUnlinkCommand(app Application, options *commandOptions, streams ui.Streams) *cobra.Command {
	var unlink service.UnlinkOptions
	command := &cobra.Command{
		Use:         "unlink",
		Annotations: map[string]string{targetAnnotation: targetFlag},
		Short:       "Remove a local Coolify binding",
		Long: `Remove the binding selected by the working directory or --target.
Use --all to remove every binding. Remote applications are unaffected.
Confirmation is required unless you pass --yes.`,
		Example: `  coolship unlink --target web --dry-run --json
  coolship unlink --target web --no-input --yes`,
		Args: noArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			unlink.Options = options.Options
			result, err := app.Unlink(command.Context(), unlink, ui.NewPrompter(streams).ConfirmUnlink)
			if err != nil {
				return err
			}
			renderer := ui.NewRenderer(streams, options.format)
			if unlink.DryRun {
				return renderer.DryRun(result.Plan, nil)
			}
			return renderer.Unlink(result)
		},
	}
	approvalFlag(command, &unlink.Yes)
	dryRunFlag(command, &unlink.DryRun)
	command.Flags().BoolVar(&unlink.All, "all", false, "Remove every binding in the configuration")
	return command
}
