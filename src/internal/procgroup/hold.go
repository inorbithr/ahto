package procgroup

import (
	"os/exec"
	"runtime"
)

// StartPinned starts cmd from a goroutine that stays on its OS thread until release is called,
// and returns release. Pdeathsig (DieWithParent) fires when the thread that started the child
// exits, not when the process does; the Go scheduler may end an idle thread, which would kill
// a long-lived child early. A locked goroutine keeps its thread for as long as the child runs,
// so the signal can only come from the bench itself ending. The caller calls release after
// cmd.Wait has returned (and only then), exactly once.
func StartPinned(cmd *exec.Cmd) (release func(), err error) {
	started := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread() // never unlocked before release; the thread then ends with the goroutine
		err := cmd.Start()
		started <- err
		if err != nil {
			return
		}
		<-done
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	return func() { close(done) }, nil
}

// StartHeld is StartPinned that also waits: it returns the channel that gets cmd.Wait's result
// when the child ends, and releases the thread then.
func StartHeld(cmd *exec.Cmd) (<-chan error, error) {
	release, err := StartPinned(cmd)
	if err != nil {
		return nil, err
	}
	waited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		release()
		waited <- err
	}()
	return waited, nil
}
