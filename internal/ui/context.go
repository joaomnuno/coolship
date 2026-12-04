package ui

import (
	"fmt"
	"io"
	"strings"

	"github.com/joaomnuno/coolship/internal/service"
)

func (r *Renderer) ContextStatus(result service.ContextStatusResult, list bool) error {
	if r.format == "json" {
		return writeJSON(r.streams.Out, result)
	}
	var text strings.Builder
	if list {
		if len(result.Saved) == 0 {
			text.WriteString("No saved contexts.\n")
		}
		for _, current := range result.Saved {
			mark := ""
			if current.Default {
				mark = " (default)"
			}
			fmt.Fprintf(&text, "%s  %s%s\n", singleLine(current.Name), singleLine(current.URL), mark)
		}
	}
	savedDefault := result.DefaultState
	if result.SavedDefault != nil {
		savedDefault = result.SavedDefault.Name
	}
	fmt.Fprintf(&text, "Saved default  %s\n", singleLine(savedDefault))
	if result.Effective != nil {
		fmt.Fprintf(&text, "Effective      %s  %s (%s)\n", singleLine(result.Effective.Name), singleLine(result.Effective.URL), singleLine(result.EffectiveSource))
	} else {
		text.WriteString("Effective      none\n")
		if result.Detail != "" {
			fmt.Fprintln(&text, singleLine(result.Detail))
		}
	}
	_, err := io.WriteString(r.streams.Out, text.String())
	return err
}

func (r *Renderer) ContextUse(result service.ContextUseResult) error {
	if r.format == "json" {
		return writeJSON(r.streams.Out, result)
	}
	if !result.Changed {
		_, err := fmt.Fprintf(r.streams.Out, "%s is already the saved default.\n", singleLine(result.Name))
		return err
	}
	_, err := fmt.Fprintf(r.streams.Out, "Set %s as the saved default.\n", singleLine(result.Name))
	return err
}
