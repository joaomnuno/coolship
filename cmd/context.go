package cmd

import (
	"errors"

	"github.com/joaomnuno/coolship/internal/ui"
	"github.com/spf13/cobra"
)

func newContextCommand(app Application, options *commandOptions, streams ui.Streams, order declaredOrder) *cobra.Command {
	group := &cobra.Command{
		Use: "context", Short: "Inspect saved contexts or choose the default",
		Example: `  coolship context list
  coolship context current --target web --json
  coolship context use work`,
		Args: unknownSubcommand, RunE: func(c *cobra.Command, _ []string) error { return c.Help() },
		Annotations: map[string]string{menuAnnotation: menuSubcommandsOnly},
	}
	for _, entry := range []struct{ name, short string }{
		{"list", "List saved contexts and the effective selection"},
		{"current", "Show the effective context and the saved default"},
	} {
		command := &cobra.Command{
			Use: entry.name, Short: entry.short, Args: noArgs,
			Annotations: map[string]string{targetAnnotation: targetFlag},
			RunE: func(command *cobra.Command, _ []string) error {
				result, err := app.ContextStatus(command.Context(), options.Options)
				if err != nil {
					return err
				}
				return ui.NewRenderer(streams, options.format).ContextStatus(result, entry.name == "list")
			},
		}
		group.AddCommand(command)
		order[group] = append(order[group], command)
	}
	use := &cobra.Command{
		Use: "use NAME", Short: "Set the saved default context",
		Args: func(command *cobra.Command, args []string) error {
			if err := cobra.ExactArgs(1)(command, args); err != nil {
				return inputError(err)
			}
			return nil
		},
		RunE: func(command *cobra.Command, args []string) error {
			if command.Flags().Changed("context") {
				return inputError(errors.New("context use takes the context name as its argument"))
			}
			result, err := app.UseContext(command.Context(), options.CoolifyConfig, args[0])
			if err != nil {
				return err
			}
			return ui.NewRenderer(streams, options.format).ContextUse(result)
		},
	}
	group.AddCommand(use)
	order[group] = append(order[group], use)
	return group
}

// contextCommand reports whether a command belongs to the offline context group.
func contextCommand(command *cobra.Command) bool {
	for c := command; c != nil; c = c.Parent() {
		if c.Name() == "context" {
			return true
		}
	}
	return false
}
