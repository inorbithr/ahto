//go:build unix

package source

import (
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// oomHelper is the body of a test program started with LC_AHTO_TEST_OOM: it caps its address
// space and allocates past the cap, so the Go runtime ends it with its own "out of memory"
// fatal error (exit status 2) and the worker writes no answer (#1374).
func oomHelper() {
	lim := &syscall.Rlimit{Cur: 512 << 20, Max: 512 << 20}
	if err := syscall.Setrlimit(syscall.RLIMIT_AS, lim); err != nil {
		os.Exit(3)
	}
	hog := make([]byte, 2<<30)
	for i := 0; i < len(hog); i += 4096 {
		hog[i] = 1
	}
	runtime.KeepAlive(hog)
	os.Exit(4)
}

// A worker the Go runtime ended for lack of memory under its address space cap answers with
// the memory message, not "the query's process failed" (#1374). Linux only: macOS does not
// enforce RLIMIT_AS. The race runtime reserves more address space than the cap.
func TestExitMessageRuntimeOutOfMemory(t *testing.T) {
	if runtime.GOOS != "linux" || raceBuilt {
		t.Skip("RLIMIT_AS is enforced on Linux, and not under the race detector")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe)
	cmd.Env = append(os.Environ(), "LC_AHTO_TEST_OOM=1")
	tail := &tailBuffer{}
	cmd.Stderr = tail
	done := make(chan error, 1)
	go func() { done <- cmd.Run() }()
	var waitErr error
	select {
	case waitErr = <-done:
	case <-time.After(time.Minute):
		_ = cmd.Process.Kill()
		t.Fatal("the helper did not end")
	}
	if waitErr == nil || cmd.ProcessState.ExitCode() != 2 {
		t.Fatalf("helper ended %v (%v), want exit status 2; stderr %q", cmd.ProcessState, waitErr, tail.String())
	}
	if got := exitMessage(cmd.ProcessState, waitErr, caps{Memory: 512 << 20}, tail.memory); got != memoryCapMessage {
		t.Errorf("exitMessage = %q, want the memory cap message; stderr %q", got, tail.String())
	}
}

// The tail notes an out-of-memory line even when a long dump after it pushes the line out.
func TestTailBufferNotesOutOfMemory(t *testing.T) {
	tb := &tailBuffer{}
	_, _ = tb.Write([]byte("fatal error: runtime: out of mem"))
	_, _ = tb.Write([]byte("ory\n" + strings.Repeat("goroutine 1 [running]:\n", 500)))
	if !tb.memory || strings.Contains(tb.String(), "out of memory") {
		t.Errorf("memory = %v, tail has the line = %v; want the line noted and gone from the tail", tb.memory, strings.Contains(tb.String(), "out of memory"))
	}
	other := &tailBuffer{}
	_, _ = other.Write([]byte("panic: boom\n"))
	if other.memory {
		t.Error("memory noted for a panic")
	}
}

// exitMessage names memory only when a memory cap is set and the process left an
// out-of-memory line; every other failure keeps its message.
func TestExitMessageCases(t *testing.T) {
	failed := func(args ...string) *os.ProcessState {
		var out bytes.Buffer
		cmd := exec.CommandContext(t.Context(), "sh", args...)
		cmd.Stderr = &out
		_ = cmd.Run()
		return cmd.ProcessState
	}
	exit2 := failed("-c", "exit 2")
	killed := failed("-c", "kill -KILL $$")
	fail := &exec.ExitError{}
	cases := []struct {
		name string
		ps   *os.ProcessState
		c    caps
		oom  bool
		want string
		not  string
	}{
		{"cap and runtime oom", exit2, caps{Memory: 1 << 30}, true, memoryCapMessage, ""},
		{"cap and allocator", exit2, caps{Memory: 1 << 30}, true, memoryCapMessage, ""},
		{"no cap", exit2, caps{}, true, "the query's process failed", ""},
		{"other stderr", exit2, caps{Memory: 1 << 30}, false, "the query's process failed", ""},
		{"signal exit", killed, caps{Memory: 1 << 30}, true, "", memoryCapMessage},
	}
	for _, c := range cases {
		got := exitMessage(c.ps, fail, c.c, c.oom)
		if c.want != "" && got != c.want || c.not != "" && got == c.not || !strings.HasPrefix(got, "the query") && got != memoryCapMessage {
			t.Errorf("%s: exitMessage = %q", c.name, got)
		}
	}
}

// The parent logs how a worker that ended without an answer ended: its exit code and its
// state, with the tail of its stderr (issue 1334).
func TestNoAnswerLogsTheWorkersExitCode(t *testing.T) {
	var buf bytes.Buffer
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "echo boom >&2; exit 3")
	tail := &tailBuffer{}
	cmd.Stderr = tail
	waited := cmd.Run()
	p := &workerProc{s: &Workers{logger: zerolog.New(&buf)}, cmd: cmd, waited: waited, tail: tail}
	_ = p.noAnswer()
	out := buf.String()
	for _, want := range []string{`"exit_code":3`, `exit status 3`, "boom", "ended without an answer"} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q lacks %q", out, want)
		}
	}
}

// A worker whose parent is gone writes its exit line to a closed stderr pipe. Go would end it
// with SIGPIPE there; the exit status must stay 1 (review of the exit-cause change).
func TestExitNoteToClosedStderrKeepsTheStatus(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	cmd := exec.CommandContext(t.Context(), exe)
	cmd.Env = append(os.Environ(), "LC_AHTO_TEST_EXITNOTE=1")
	cmd.Stderr = w
	err = cmd.Run()
	_ = w.Close()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("helper ended %v (%v), want exit status 1 (not a SIGPIPE death)", cmd.ProcessState, err)
	}
}

// The line a worker leaves on a cap exit is built from constants and the exit code only: no
// query text, no path.
func TestExitNoteLineHasOnlyConstants(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	exitNote(1, cpuCapMessage)
	exitNote(1, memoryCapMessage)
	os.Stderr = old
	_ = w.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	want := "ahto: query worker: exit 1: " + cpuCapMessage + "\nahto: query worker: exit 1: " + memoryCapMessage + "\n"
	if buf.String() != want {
		t.Errorf("lines %q, want %q", buf.String(), want)
	}
}
