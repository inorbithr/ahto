package git

import (
	"bytes"
	"context"
	"io"
	"slices"
)

type progressKey struct{}

// WithProgress returns a context under which Fetch and FetchCommit ask git for its
// progress (--progress, not --quiet) and pass each progress line to fn, such as
// "Receiving objects:  45% (450/1000), 1.20 MiB | 2.40 MiB/s". Every other line git
// writes to stderr stays in the error, as without progress. fn is called from the
// goroutine that copies git's stderr, one line at a time.
func WithProgress(ctx context.Context, fn func(line string)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressKey{}, fn)
}

func progressFrom(ctx context.Context) func(string) {
	fn, _ := ctx.Value(progressKey{}).(func(string))
	return fn
}

// withProgressArg swaps --quiet for --progress when ctx asks for progress.
func withProgressArg(ctx context.Context, args []string) []string {
	if progressFrom(ctx) == nil {
		return args
	}
	if i := slices.Index(args, "--quiet"); i >= 0 {
		args[i] = "--progress"
	}
	return args
}

// progressWriter splits git's stderr at \r and \n. A progress line goes to fn; every
// other line goes to rest, so an error message is not crowded out of the kept stderr.
type progressWriter struct {
	fn   func(string)
	rest io.Writer
	line []byte
}

func (w *progressWriter) Write(p []byte) (int, error) {
	for _, b := range p {
		if b != '\r' && b != '\n' {
			w.line = append(w.line, b)
			continue
		}
		w.flush(b)
	}
	return len(p), nil
}

// flush ends the current line at end (\r, \n, or 0 when git closed stderr).
func (w *progressWriter) flush(end byte) {
	line := bytes.TrimSpace(w.line)
	w.line = w.line[:0]
	if len(line) == 0 {
		return
	}
	if end == '\r' || isProgressLine(line) {
		w.fn(string(line))
		return
	}
	_, _ = w.rest.Write(append(line, '\n'))
}

// isProgressLine is a counter line git ends with \n: "Receiving objects: 100% (9/9),
// done." or "remote: Enumerating objects: 9, done.".
func isProgressLine(line []byte) bool {
	return bytes.HasSuffix(line, []byte(", done.")) || bytes.Contains(line, []byte("% ("))
}
