// Package perf is ahto's profiling and tuning kit: Go's profiles written to files, a
// pprof listener on loopback for a process that runs for a while, and named spans that
// time the phases of one command with their allocations.
//
// Everything is off unless asked for. A span with no recorder in its context and no
// execution trace running costs one context lookup and allocates nothing, so spans can
// stay in hot paths.
//
// Profiles cover Go code only. Time spent inside DuckDB (cgo) shows as runtime.cgocall
// in a CPU profile and its memory is not in a heap profile; a span around the call
// still times it, and query.Engine.Profile gives DuckDB's own plan with timings.
package perf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"path/filepath"
	"runtime"
	rpprof "runtime/pprof"
	"runtime/trace"
	"strings"
	"sync"
	"time"
)

// Options says what to collect. The zero value collects nothing.
type Options struct {
	// Dir, when set, receives one file per profile when the session stops: cpu.pprof,
	// allocs.pprof, heap.pprof, mutex.pprof, block.pprof, goroutine.pprof,
	// goroutineleak.pprof, and trace.out when Trace is set. goroutineleak (Go 1.26
	// experiment, on by default since Go 1.27) runs one extra GC that lists goroutines
	// blocked on something no other goroutine can reach, so they can never run again.
	Dir string
	// Trace adds an execution trace to Dir. It is off by default: the tracer records
	// every cgo call with its stack, so a tokio parse (tens of millions of tree-sitter
	// calls) spent a quarter of its CPU in the tracer and wrote 3 to 4.6 GB (2026-11-29).
	Trace bool
	// Report, when set, receives the spans and the process's allocation and GC totals as
	// a table when the session stops.
	Report io.Writer
	// Listen, when set, serves net/http/pprof on this address while the session runs.
	// It must be a loopback address: profiles show code paths, arguments and memory.
	Listen string
	// MutexFraction and BlockRate are passed to runtime.SetMutexProfileFraction and
	// runtime.SetBlockProfileRate while the session runs. Zero means 1 and 10,000 ns
	// when Dir or Listen is set, and off otherwise.
	MutexFraction int
	BlockRate     int
}

// Enabled reports whether o asks for anything.
func (o Options) Enabled() bool { return o.Dir != "" || o.Report != nil || o.Listen != "" }

// Session is a running collection. Stop ends it and writes what was asked for.
type Session struct {
	o        Options
	rec      *Recorder
	cpu      *os.File
	tr       *os.File
	srv      *http.Server
	ln       net.Listener
	stopOnce sync.Once
	err      error
}

// Start begins collecting what o asks for and returns ctx with the session's recorder
// when o.Report is set. Stop must be called, also when the command fails.
func Start(ctx context.Context, o Options) (context.Context, *Session, error) {
	s := &Session{o: o}
	if !o.Enabled() {
		return ctx, s, nil
	}
	if o.Dir != "" || o.Listen != "" {
		mf, br := o.MutexFraction, o.BlockRate
		if mf == 0 {
			mf = 1
		}
		if br == 0 {
			br = 10_000
		}
		runtime.SetMutexProfileFraction(mf)
		runtime.SetBlockProfileRate(br)
	}
	if o.Dir != "" {
		if err := os.MkdirAll(o.Dir, 0o750); err != nil {
			return ctx, s, fmt.Errorf("perf: %w", err)
		}
		var err error
		if s.cpu, err = os.Create(filepath.Join(o.Dir, "cpu.pprof")); err != nil {
			return ctx, s, fmt.Errorf("perf: %w", err)
		}
		if err := rpprof.StartCPUProfile(s.cpu); err != nil {
			_ = s.cpu.Close()
			s.cpu = nil
			return ctx, s, fmt.Errorf("perf: cpu profile: %w", err)
		}
	}
	if o.Dir != "" && o.Trace {
		var err error
		if s.tr, err = os.Create(filepath.Join(o.Dir, "trace.out")); err != nil {
			s.abort()
			return ctx, s, fmt.Errorf("perf: %w", err)
		}
		if err := trace.Start(s.tr); err != nil {
			_ = s.tr.Close()
			s.tr = nil
			s.abort()
			return ctx, s, fmt.Errorf("perf: trace: %w", err)
		}
	}
	if o.Listen != "" {
		if err := s.listen(o.Listen); err != nil {
			s.abort()
			return ctx, s, err
		}
	}
	if o.Report != nil {
		s.rec = NewRecorder()
		ctx = WithRecorder(ctx, s.rec)
	}
	return ctx, s, nil
}

// Addr is the address the pprof listener is bound to, or "" without one.
func (s *Session) Addr() string {
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Recorder is the session's span recorder, or nil without a report.
func (s *Session) Recorder() *Recorder { return s.rec }

func (s *Session) listen(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("perf: --pprof-listen %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("perf: --pprof-listen %q is not a loopback address; reach a remote one through an SSH tunnel", addr)
	}
	s.ln, err = new(net.ListenConfig).Listen(context.Background(), "tcp", addr)
	if err != nil {
		return fmt.Errorf("perf: %w", err)
	}
	s.srv = &http.Server{Handler: Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.srv.Serve(s.ln) }()
	return nil
}

// Handler serves net/http/pprof under /debug/pprof/ on its own mux, so nothing is added
// to http.DefaultServeMux and no other server exposes it by accident.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}

// abort stops what Start began without writing the end-of-session profiles.
func (s *Session) abort() {
	if s.cpu != nil {
		rpprof.StopCPUProfile()
		_ = s.cpu.Close()
		s.cpu = nil
	}
	if s.tr != nil {
		trace.Stop()
		_ = s.tr.Close()
		s.tr = nil
	}
	if s.srv != nil {
		_ = s.srv.Close()
	}
}

// Stop ends the session: it stops the CPU profile and the trace, writes the other
// profiles to Dir, writes the report and closes the listener. It is safe to call twice.
func (s *Session) Stop() error {
	s.stopOnce.Do(func() { s.err = s.stop() })
	return s.err
}

func (s *Session) stop() error {
	var errs []error
	if s.cpu != nil {
		rpprof.StopCPUProfile()
		errs = append(errs, s.cpu.Close())
	}
	if s.tr != nil {
		trace.Stop()
		errs = append(errs, s.tr.Close())
	}
	if s.o.Dir != "" {
		runtime.GC() // heap.pprof shows what is live after the command, as go test does
		for _, name := range []string{"allocs", "heap", "mutex", "block", "goroutine", "goroutineleak"} {
			errs = append(errs, writeProfile(filepath.Join(s.o.Dir, name+".pprof"), name))
		}
	}
	if s.rec != nil {
		errs = append(errs, s.rec.WriteReport(s.o.Report))
	}
	if s.srv != nil {
		errs = append(errs, s.srv.Close())
	}
	if s.o.Dir != "" || s.o.Listen != "" {
		runtime.SetMutexProfileFraction(0)
		runtime.SetBlockProfileRate(0)
	}
	return errors.Join(errs...)
}

func writeProfile(path, name string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	err = rpprof.Lookup(name).WriteTo(f, 0)
	return errors.Join(err, f.Close())
}

// Parse reads a --profile value: a directory, optionally followed by "report" and
// "trace" after commas ("out/prof,report,trace"), or just "report". It is the one place
// the flag's grammar lives, for the command line and for AHTO_PROFILE.
func Parse(v string, report io.Writer) Options {
	var o Options
	for part := range strings.SplitSeq(v, ",") {
		switch part = strings.TrimSpace(part); part {
		case "":
		case "report":
			o.Report = report
		case "trace":
			o.Trace = true
		default:
			o.Dir = part
		}
	}
	return o
}
