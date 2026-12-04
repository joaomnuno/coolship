package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/joaomnuno/coolship/internal/problem"
	"github.com/joaomnuno/coolship/internal/service"
)

// ExitCode maps successful, interrupted, input, and operational outcomes.
func ExitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, context.Canceled), errors.Is(err, service.ErrCancelled):
		return 130
	case errors.Is(err, service.ErrInput):
		return 2
	}
	var exit *service.ExitError
	if errors.As(err, &exit) && exit.Code > 0 {
		return exit.Code
	}
	return 1
}

// PrintError is ReportError for human output.
func PrintError(streams Streams, err error) error { return ReportError(streams, "human", err) }

// ReportError writes the diagnostic and the command's machine-readable failure.
// A streaming command ends with an NDJSON error event. Ordinary commands can
// attach a partial result to the same document as the error.
func ReportError(streams Streams, format string, err error) error {
	if err == nil {
		return nil
	}
	streams = streams.Normalized()
	var exit *service.ExitError
	if errors.As(err, &exit) && !errors.Is(err, context.Canceled) {
		return nil
	}
	var reported *reportedError
	if errors.As(err, &reported) {
		return nil
	}
	report, catalogued := describeError(err)
	textErr := writeErrorText(streams, report, catalogued)
	var outputErr *outputWriteError
	if format != "json" || errors.As(err, &outputErr) {
		return textErr
	}
	result := errorObject{Error: errorBody{
		Code: string(report.Code), Message: report.Message, Hint: report.Hint, DocsURL: report.DocsURL}}
	var partial *partialResultError
	if errors.As(err, &partial) {
		result.Result = partial.result
	}
	var stream *streamError
	if errors.As(err, &stream) {
		result.Type = "error"
	}
	return errors.Join(textErr, writeJSON(streams.Out, result))
}

// Reported marks a failure whose diagnostic is already on screen, such as
// the one printed above an offer to fix it, so ReportError does not print it
// again. The failure keeps its exit code and its place in the error chain.
func Reported(err error) error {
	if err == nil {
		return nil
	}
	return &reportedError{err: err}
}

type reportedError struct{ err error }

func (e *reportedError) Error() string { return e.err.Error() }
func (e *reportedError) Unwrap() error { return e.err }

// PartialResult attaches the public portion of a command's result to a failure.
func PartialResult(err error, result any) error {
	if err == nil {
		return nil
	}
	return &partialResultError{err: err, result: result}
}

type partialResultError struct {
	err    error
	result any
}

func (e *partialResultError) Error() string { return e.err.Error() }
func (e *partialResultError) Unwrap() error { return e.err }

// StreamError marks a failure that ends an NDJSON stream.
func StreamError(err error) error {
	return &streamError{err: err}
}

type streamError struct{ err error }

func (e *streamError) Error() string { return e.err.Error() }
func (e *streamError) Unwrap() error { return e.err }

// outputWriteError remembers that stdout already refused a JSON write. It may
// have received some bytes, so the boundary only writes a stderr diagnostic.
type outputWriteError struct{ err error }

func (e *outputWriteError) Error() string { return "write JSON output: " + e.err.Error() }
func (e *outputWriteError) Unwrap() error { return e.err }

func writeJSON(out io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode JSON output: %w", err)
	}
	data = append(data, '\n')
	n, err := out.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return &outputWriteError{err: err}
	}
	return nil
}

type errorObject struct {
	Type   string    `json:"type,omitempty"`
	Error  errorBody `json:"error"`
	Result any       `json:"result,omitempty"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
	DocsURL string `json:"docs_url"`
}

// describeError classifies err through the catalog, or gives it a generic
// code, and reports whether the catalog knew it.
func describeError(err error) (problem.Problem, bool) {
	text := err.Error()
	if errors.Is(err, service.ErrCancelled) && !errors.Is(err, context.Canceled) {
		return problem.Problem{Code: problem.CodeCancelled, Message: "cancelled"}, false
	}
	// The catalog comes before the interrupt: an interrupt after a deployment
	// request was sent is an uncertain submission, not a safe stop.
	if found, ok := problem.Classify(err); ok {
		found.Message = strings.ReplaceAll(found.Message, context.Canceled.Error(), "interrupted")
		return found, true
	}
	if errors.Is(err, context.Canceled) {
		return problem.Problem{Code: problem.CodeInterrupted, Message: strings.ReplaceAll(text, context.Canceled.Error(), "interrupted")}, false
	}
	switch {
	case errors.Is(err, service.ErrChecksFailed):
		return problem.Problem{Code: problem.CodeChecksFailed, Message: text}, false
	case errors.Is(err, service.ErrInput):
		return problem.Problem{Code: problem.CodeInvalidInput, Message: text}, false
	}
	return problem.Problem{Code: problem.CodeUnclassified, Message: text}, false
}

func writeErrorText(streams Streams, report problem.Problem, catalogued bool) error {
	w, style := streams.Err, streams.errPalette()
	switch {
	case report.Code == problem.CodeCancelled:
		_, err := fmt.Fprintln(w, style.apply(dim, "Cancelled"))
		return err
	case report.Code == problem.CodeInterrupted && report.Message == "interrupted":
		_, err := fmt.Fprintln(w, style.apply(dim, "Interrupted"))
		return err
	case !catalogued:
		_, err := fmt.Fprintf(w, "%s %s\n", style.apply(redBold, "Error:"), singleLine(report.Message))
		return err
	}
	lines := []string{fmt.Sprintf("%s %s", style.apply(redBold, "Error ["+string(report.Code)+"]:"), singleLine(report.Message))}
	if report.Hint != "" {
		lines = append(lines, style.apply(dim, "Hint: "+report.Hint))
	}
	if report.DocsURL != "" {
		lines = append(lines, style.apply(dim, "Docs: "+report.DocsURL))
	}
	_, err := fmt.Fprintln(w, strings.Join(lines, "\n"))
	return err
}
