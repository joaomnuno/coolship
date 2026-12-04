package cmd

import (
	"context"
	"errors"
	"time"

	"github.com/joaomnuno/coolship/internal/config"
	"github.com/joaomnuno/coolship/internal/preferences"
	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
	"github.com/spf13/cobra"
)

func newInitCommand(app Application, options *commandOptions, streams ui.Streams, prefs preferences.Preferences) *cobra.Command {
	var create service.InitOptions
	var logs logFlags
	var composeDomains []string
	command := &cobra.Command{
		Use:         "init",
		Annotations: map[string]string{targetAnnotation: targetFlag},
		Short:       "Create a Coolify application for this repository, then link it",
		Long: `Create a Coolify application from this repository's Git remote and write
coolship.toml for it, exactly as link would.

The repository and branch are read from Git (the origin remote and the
checked-out branch) unless --repo and --branch say otherwise. The build pack
is detected from the application root the way Coolify's own form would, named
with --build-pack, or picked by naming --dockerfile or --compose-file (or
--compose-domain) alone:

  railpack       Coolify's default: detects the language and builds an
                 image. --install-command, --build-command, and
                 --start-command override what it detects; --static serves
                 the build output with nginx from --publish-dir (/dist).
  nixpacks       the same, through Nixpacks.
  static         serves the files as they are, with no build; chosen when
                 the root has an index.html and no package.json.
  dockerfile     builds the Dockerfile in the root, or the one --dockerfile
                 names.
  dockercompose  runs the compose file in the root (docker-compose.yaml,
                 docker-compose.yml, compose.yaml, or compose.yml, or the
                 one --compose-file names). Each service that should be
                 reachable takes a domain with --compose-domain SERVICE=URL;
                 without one, set them afterwards with
                 coolship domain set SERVICE=URL. Ports come from the
                 compose file, so --port does not apply.

--port is what the application listens on: 3000 for a Railpack or Nixpacks
build, 80 for a Dockerfile or a static site unless you say otherwise. Check
it: Coolify routes traffic there.

How Coolify clones is decided by --source. The default, auto, checks whether
the remote can be read without credentials: a public repository is cloned
anonymously, and a private one needs one of the sources Coolify supports,
which you are asked to choose (or must name with --source when input is
noninteractive). --source public skips that check and clones anonymously:

  github-app  a GitHub App installed on the repository and registered in
              Coolify. Pick it with --github-app NAME, or from a list. The
              app's access to the repository is checked through Coolify
              before anything is created, and so is the branch when the
              app's listing of them is complete.
  deploy-key  an SSH key Coolify holds, registered on the repository as a
              read-only deploy key. Pick an existing key with --deploy-key
              NAME, or from a list. --create-deploy-key NAME generates a new
              key, stores it in Coolify, prints its public half once, and
              stops: add that public key to the repository, then run init
              again with --deploy-key NAME. A deploy key clones over SSH, so
              the remote is stored in its SSH form.

The plan is shown and confirmed before anything is created, or requires
--yes when input is noninteractive. Nothing is deployed unless --deploy is
given, which then waits for the first deployment like deploy does. A
directory that is already linked is refused; use link to change a binding.

In a monorepo, --target NAME writes an [apps.NAME] table with the current
directory as its root, which becomes the application's base directory.`,
		Args: noArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if create.Timeout <= 0 {
				return inputError(errors.New("--timeout must be greater than zero"))
			}
			if !create.Deploy && (logs.logs || logs.noLogs) {
				return inputError(errors.New("--logs and --no-logs require --deploy with init"))
			}
			showLogs, err := buildLogs(logs, prefs.BuildLogs, options, streams)
			if err != nil {
				return err
			}
			create.Options = options.Options
			create.ComposeDomains = nil
			for _, value := range composeDomains {
				domain, err := service.ParseComposeDomain(value)
				if err != nil {
					return inputError(err)
				}
				create.ComposeDomains = append(create.ComposeDomains, domain)
			}
			if create.Target != "" && create.Target != "default" {
				if err := config.ValidateTargetName(create.Target); err != nil {
					return inputError(err)
				}
			}
			// On a terminal the whole run is one block behind a left bar:
			// plan, confirmation, checklist, result line, next steps, and
			// the closing question. A deployment's progress is not part of
			// it, so its events keep the streams without the bar.
			plain := streams
			checklist := ui.NewChecklist(plain, options.format, showLogs)
			streams := streams
			streams.Block = ui.NewBlock(streams, options.format)
			prompter := ui.NewPrompter(streams)
			renderer := ui.NewRenderer(streams, options.format)
			steps := ui.NewSteps(streams, options.format, []string{"Plan the application", "Create the application", "Write coolship.toml"})
			// The confirmation shows the plan's warnings, so the result
			// does not print those again.
			confirmed := false
			confirm := func(ctx context.Context, plan service.InitPlan) (bool, error) {
				confirmed = true
				return prompter.ConfirmInit(ctx, plan)
			}
			var result service.InitResult
			if !create.DryRun && steps.Live() {
				result, err = initWithSteps(command.Context(), app, create, prompter.Select, confirm, steps, checklist.Event)
			} else {
				// Piped, JSON, and verbose runs keep their lines.
				result, err = app.Init(command.Context(), create, prompter.Select, confirm, checklist.Event)
			}
			outcome := ui.OutcomeSucceeded
			if err != nil {
				outcome = ui.OutcomeStopped
				if result.Deployment != nil {
					outcome = deploymentOutcome(result.Deployment.Status)
				}
			}
			if closeErr := checklist.Close(outcome); closeErr != nil && err == nil {
				return closeErr
			}
			if err != nil && result.Target.ApplicationUUID != "" {
				// Created and linked; only the deployment failed, so a fix
				// deploys again rather than creating again.
				deploy := append([]string{"deploy"}, globalArgs(command.Root())...)
				if flag := command.Flags().Lookup("timeout"); flag != nil && flag.Changed {
					deploy = append(deploy, "--timeout="+flag.Value.String())
				}
				if logs.logs {
					deploy = append(deploy, "--logs")
				} else if logs.noLogs {
					deploy = append(deploy, "--no-logs")
				}
				return followUp(ui.PartialResult(err, result), deploy)
			}
			if err != nil {
				return err
			}
			if create.DryRun {
				return renderer.DryRun(result.Plan, result.Warnings)
			}
			if err := renderer.Init(result, confirmed); err != nil {
				return err
			}
			// A created deploy key already printed its own instructions.
			if result.Target.ApplicationUUID == "" {
				return nil
			}
			if result.Deployment != nil {
				// The deployment's progress ended the block.
				streams = plain
			}
			// Without --deploy, a question takes the place of the deploy hint.
			// As a fix, the command that failed runs next and decides whether
			// to deploy, so neither is offered here.
			ask := result.Deployment == nil && options.hintsShown(streams) && !options.rerunPending
			showNextSteps(command.Context(), app, options, streams, ui.NextStepOptions{Target: create.Target,
				Compose: result.Plan.BuildPack == service.BuildPackCompose, NoDeploy: ask || result.Deployment != nil || options.rerunPending})
			if !ask {
				return nil
			}
			return offerDeploy(command, options, streams)
		},
	}
	command.Flags().StringVar(&create.Repository, "repo", "", "Repository URL (default: the origin remote)")
	command.Flags().StringVar(&create.Branch, "branch", "", "Branch Coolify deploys (default: the checked-out branch)")
	command.Flags().StringVar(&create.BuildPack, "build-pack", "", "Build pack: railpack, nixpacks, static, dockerfile, or dockercompose (default: detected)")
	command.Flags().IntVar(&create.Port, "port", 0, "Port the application listens on (default: 3000 for railpack and nixpacks, 80 for dockerfile and static)")
	command.Flags().BoolVar(&create.Static, "static", false, "Serve the railpack or nixpacks build output as a static site")
	command.Flags().StringVar(&create.PublishDirectory, "publish-dir", "", "Directory to serve with --static or --build-pack static (default: /dist with --static)")
	command.Flags().StringVar(&create.InstallCommand, "install-command", "", "Install command for railpack and nixpacks (default: detected)")
	command.Flags().StringVar(&create.BuildCommand, "build-command", "", "Build command for railpack and nixpacks (default: detected)")
	command.Flags().StringVar(&create.StartCommand, "start-command", "", "Start command for railpack and nixpacks (default: detected)")
	command.Flags().StringVar(&create.Dockerfile, "dockerfile", "", "Dockerfile to build, relative to the application root (default: Dockerfile)")
	command.Flags().StringVar(&create.ComposeFile, "compose-file", "", "Compose file to run, relative to the application root (default: the one found)")
	command.Flags().StringArrayVar(&composeDomains, "compose-domain", nil, "Domain for one Compose service, SERVICE=URL (repeatable)")
	command.Flags().StringVar(&create.Name, "name", "", "Application name (default: the repository name)")
	command.Flags().StringVar(&create.Project, "project", "", "Exact Coolify project name (default: prompt, or the only project)")
	command.Flags().BoolVar(&create.CreateProject, "create-project", false, "Create the --project if it does not exist")
	command.Flags().StringVar(&create.Server, "server", "", "Exact server name (default: prompt, or the only usable server)")
	command.Flags().StringVar(&create.Source, "source", "auto", "How Coolify clones: auto, public, github-app, or deploy-key")
	command.Flags().StringVar(&create.GitHubApp, "github-app", "", "Exact name of the GitHub App to clone through (implies --source github-app)")
	command.Flags().StringVar(&create.DeployKey, "deploy-key", "", "Exact name of an existing Coolify key to clone with (implies --source deploy-key)")
	command.Flags().StringVar(&create.CreateDeployKey, "create-deploy-key", "", "Create a key with this name, print its public half, and stop (implies --source deploy-key)")
	approvalFlag(command, &create.Yes)
	dryRunFlag(command, &create.DryRun)
	command.Flags().BoolVar(&create.Deploy, "deploy", false, "Deploy after creating and wait for it")
	logs.register(command.Flags())
	command.Flags().DurationVar(&create.Timeout, "timeout", 10*time.Minute, "Maximum time to wait for the deployment with --deploy")
	return command
}

// initWithSteps runs init as a checklist: planning, with every choice asked
// while the checklist is paused, then the creation and the binding. The
// confirmation pauses it too, so the plan is read below the finished
// planning step; --yes answers it here. A deployment that follows closes the
// checklist and prints its own progress, as before.
func initWithSteps(ctx context.Context, app Application, options service.InitOptions, choose service.Selector, ask service.ConfirmInit, steps *ui.Steps, emit service.Emitter) (service.InitResult, error) {
	defer steps.Close()
	yes := options.Yes
	options.Yes = false
	steps.Start(0)
	current := 0
	selectChoice := func(ctx context.Context, kind string, choices []service.Choice) (string, error) {
		steps.Pause()
		defer steps.Resume()
		return choose(ctx, kind, choices)
	}
	confirm := func(ctx context.Context, plan service.InitPlan) (bool, error) {
		steps.Done(0, plan.Name+" on "+plan.Instance)
		current = -1
		if !yes {
			steps.Pause()
			accepted, err := ask(ctx, plan)
			if err != nil || !accepted {
				return accepted, err
			}
			steps.Resume()
		}
		steps.Start(1)
		current = 1
		return true, nil
	}
	deploying := false
	forward := func(event service.Event) error {
		if !deploying {
			deploying = true
			steps.Done(1, "")
			steps.Done(2, "")
			steps.Close()
		}
		return emit(event)
	}
	result, err := app.Init(ctx, options, selectChoice, confirm, forward)
	switch {
	case err == nil && result.DeployKey != nil && result.Target.ApplicationUUID == "":
		steps.Done(1, "deploy key "+result.DeployKey.Name)
		steps.Skip(2, "after the key is registered")
	case err == nil && !deploying:
		steps.Done(1, result.Plan.Name)
		steps.Done(2, "")
	case errors.Is(err, service.ErrCancelled) && current == -1:
		steps.Skip(1, "cancelled")
		steps.Skip(2, "cancelled")
	case err != nil && current >= 0 && !deploying:
		steps.Fail(current, err)
	}
	return result, err
}
