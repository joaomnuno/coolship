package cmd

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type commandOptions struct {
	service.Options
	format  string
	json    bool
	noInput bool
	quiet   bool
	// verbosity is resolved once, before any command runs.
	verbosity ui.Verbosity
	// noHints is the hints = false preference; every next-step hint goes
	// through hint so the preference is honored in one place.
	noHints bool
	// rerunPending: this run is a fix, and the command that failed runs
	// again after it, so deploying is left to that command.
	rerunPending bool
	// run executes another command line in a new tree with the same
	// dependencies, for a follow-up the user asked for.
	run func(ctx context.Context, args []string) error
}

// hintsShown reports whether next-step hints and the questions after them
// reach a person: hints on, human output, and interactive streams.
func (o *commandOptions) hintsShown(streams ui.Streams) bool {
	return !o.quiet && !o.noHints && o.format == "human" && streams.CanPrompt()
}

// globalArgs repeats the global flags this run was given, so a follow-up
// command addresses the same directory, instance, and target. --format is
// left out: follow-ups only run for human output. A target given as a
// positional argument is repeated as --target.
func globalArgs(root *cobra.Command) []string {
	var args []string
	root.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if flag.Name == "format" || flag.Name == "json" {
			return
		}
		if !flag.Changed && (flag.Name != "target" || flag.Value.String() == "") {
			return
		}
		args = append(args, "--"+flag.Name+"="+flag.Value.String())
	})
	return args
}

// withoutTargetFlag filters the canonical flags generated for another invocation.
func withoutTargetFlag(flags []string) []string {
	return slices.DeleteFunc(slices.Clone(flags), func(flag string) bool {
		return strings.HasPrefix(flag, "--target=")
	})
}

// hint prints a next-step suggestion unless the hints preference is off;
// ui.Hint decides whether the streams and format want one at all.
func (o *commandOptions) hint(streams ui.Streams, text string) {
	if o.quiet || o.noHints {
		return
	}
	ui.Hint(streams, o.format, text)
}

func dryRunFlag(command *cobra.Command, enabled *bool) {
	command.Flags().BoolVar(enabled, "dry-run", false, "Show the plan without making changes")
}

func approvalFlag(command *cobra.Command, approved *bool) {
	command.Flags().BoolVarP(approved, "yes", "y", false, "Approve this action without prompting")
}

func noArgs(command *cobra.Command, args []string) error {
	if err := cobra.NoArgs(command, args); err != nil {
		return inputError(err)
	}
	return nil
}

func inputError(err error) error { return &service.InputError{Err: err} }

const (
	targetAnnotation = "coolship.target"
	targetFlag       = "flag"
	targetPositional = "positional"
	targetCancel     = "cancel"
	targetDev        = "dev"
)

func targetMode(command *cobra.Command) string {
	return command.Annotations[targetAnnotation]
}

// targetArg accepts an optional positional target, as a compatibility shortcut alongside --target.
// The two selectors must agree.
func targetArg(options *commandOptions) cobra.PositionalArgs {
	return func(command *cobra.Command, args []string) error {
		if len(args) > 1 {
			return inputError(fmt.Errorf("%s accepts at most one target argument", command.Name()))
		}
		if len(args) == 1 {
			return setPositionalTarget(options, args[0])
		}
		return nil
	}
}

func setPositionalTarget(options *commandOptions, target string) error {
	if options.Target != "" && options.Target != target {
		return inputError(fmt.Errorf("target %q conflicts with --target %q", target, options.Target))
	}
	options.Target = target
	return nil
}
