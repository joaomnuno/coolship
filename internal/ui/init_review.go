package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/joaomnuno/coolship/internal/service"
)

// initReview lets an operator revise the server without starting setup over.
func (p *Prompter) initReview(ctx context.Context) (service.InitDecision, error) {
	const title = "What would you like to do?"
	in, terminal, ok := terminalInput(p.streams)
	if !ok {
		if err := p.block.println(p.streams.Err, p.question(title)+"\n  [y] Create application\n  [n] Change server\n  [q] Cancel setup"); err != nil {
			return service.InitCancel, err
		}
		for {
			if _, err := fmt.Fprint(p.streams.Err, p.block.prompt(p.question("Choice [y/n/q]:")+" ")); err != nil {
				return service.InitCancel, err
			}
			answer, err := p.readLine(ctx)
			if err != nil {
				return service.InitCancel, err
			}
			if decision, ok := initReviewShortcut(answer); ok {
				return decision, nil
			}
		}
	}

	decision := service.InitCancel
	field := huh.NewSelect[service.InitDecision]().Title(title).Options(
		huh.NewOption("Create application", service.InitCreate),
		huh.NewOption("Change server", service.InitChangeServer),
		huh.NewOption("Cancel setup", service.InitCancel),
	).Value(&decision)
	keys := huh.NewDefaultKeyMap()
	keys.Quit = key.NewBinding(key.WithKeys("esc", "ctrl+c"), key.WithHelp("esc", "cancel"))
	keys.Select.Filter = key.NewBinding(key.WithDisabled())
	form := huh.NewForm(huh.NewGroup(field)).WithTheme(pickerTheme(p.style)).WithKeyMap(keys)
	err := form.WithInput(in).WithOutput(terminal).WithProgramOptions(
		tea.WithoutSignalHandler(), tea.WithColorProfile(p.style.colorProfile()),
		tea.WithFilter(func(_ tea.Model, message tea.Msg) tea.Msg {
			if press, ok := message.(tea.KeyPressMsg); ok {
				if selected, ok := initReviewShortcut(press.String()); ok {
					decision = selected
					return tea.Quit()
				}
			}
			return message
		}),
	).RunWithContext(ctx)
	if ctx.Err() != nil {
		return service.InitCancel, ctx.Err()
	}
	if errors.Is(err, huh.ErrUserAborted) {
		return service.InitCancel, service.ErrCancelled
	}
	return decision, err
}

func initReviewShortcut(answer string) (service.InitDecision, bool) {
	switch strings.ToLower(answer) {
	case "y", "yes":
		return service.InitCreate, true
	case "n", "no":
		return service.InitChangeServer, true
	case "q", "quit":
		return service.InitCancel, true
	default:
		return service.InitCancel, false
	}
}
