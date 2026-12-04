package cmd

import (
	"fmt"
	"strings"

	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
	"github.com/spf13/cobra"
)

func newDevCommand(app Application, options *commandOptions, streams ui.Streams) *cobra.Command {
	var dev service.DevOptions
	command := &cobra.Command{
		Use:         "dev [-- command...]",
		Annotations: map[string]string{targetAnnotation: targetDev},
		Short:       "Run a local command with the application's variables",
		Long: `Run a command in the application root with its Coolify runtime variables.
Use -- to pass a command directly, or let the binding's dev setting run in a shell.`,
		Example: `  coolship dev --target web
  coolship dev --target web -- npm run dev -- --port 3000`,
		Args: func(command *cobra.Command, args []string) error {
			dash := command.ArgsLenAtDash()
			if dash < 0 {
				if len(args) > 1 {
					return inputError(fmt.Errorf("dev accepts at most one target argument; put the command after --, as in: coolship dev -- %s", strings.Join(args, " ")))
				}
				dash = len(args)
			}
			dev.Command = args[dash:]
			return targetArg(options)(command, args[:dash])
		},
		RunE: func(command *cobra.Command, _ []string) error {
			if options.format == "json" {
				return inputError(fmt.Errorf("dev does not support JSON output; use --format human"))
			}
			dev.Options = options.Options
			return app.Dev(command.Context(), dev, ui.NewRenderer(streams, options.format).DeploymentEvent)
		},
	}
	command.Flags().BoolVar(&dev.Preview, "preview", false, "Inject the preview-deployment scope instead of the regular one")
	return command
}
