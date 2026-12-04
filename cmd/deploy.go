package cmd

import (
	"errors"
	"time"

	"github.com/joaomnuno/coolship/internal/preferences"
	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
	"github.com/spf13/cobra"
)

func newDeployCommand(app Application, options *commandOptions, streams ui.Streams, prefs preferences.Preferences) *cobra.Command {
	var deploy service.DeployOptions
	var logs logFlags
	command := &cobra.Command{
		Use:         "deploy",
		Annotations: map[string]string{targetAnnotation: targetPositional},
		Short:       "Deploy the linked application using its configured Coolify source",
		Long: `Deploy the linked application using the source and branch already configured
in Coolify. This command does not upload your worktree or push local commits.

By default, wait for the submitted deployment to finish. Interrupting
observation stops local waiting; the remote deployment continues. Use
--no-wait to return the queued deployment UUID immediately.

In a terminal, deployment stages appear as a checklist. --logs streams the
build log on stderr. --no-logs hides live build logs and shows up to 8 KiB
from the end of the log if the server reports failure. Both flags apply to
terminal, piped, and JSON output. --quiet suppresses optional progress and
implicit build logging. Explicit --logs still streams the log.`,
		Args: targetArg(options),
		RunE: func(command *cobra.Command, _ []string) error {
			if deploy.Timeout <= 0 {
				return inputError(errors.New("--timeout must be greater than zero"))
			}
			showLogs, err := buildLogs(logs, prefs.BuildLogs, options, streams)
			if err != nil {
				return err
			}
			deploy.Options = options.Options
			return observeDeployment(streams, options, deploy.NoWait, showLogs, func(emit service.Emitter) (service.DeployResult, error) {
				return app.Deploy(command.Context(), deploy, emit)
			})
		},
	}
	command.Flags().BoolVar(&deploy.Force, "force", false, "Force Coolify to rebuild without cache")
	command.Flags().BoolVar(&deploy.NoWait, "no-wait", false, "Return after submission without observing completion")
	command.Flags().DurationVar(&deploy.Timeout, "timeout", 10*time.Minute, "Maximum time to wait for deployment completion")
	logs.register(command.Flags())
	return command
}

// deploymentFailure keeps the observed result with the error. The executable
// writes a single JSON document with both, or a stderr diagnostic in text mode.
func deploymentFailure(renderer *ui.Renderer, format string, result service.DeployResult, err error) error {
	if result.DeploymentUUID == "" {
		return err
	}
	if format != "json" && result.URL != "" {
		_ = renderer.DeploymentPage(result.URL)
	}
	return ui.PartialResult(err, result)
}
