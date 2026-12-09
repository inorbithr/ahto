package procgroup

import (
	"os/exec"
	"runtime"
)

// StartHeld starts cmd from a goroutine that stays on its OS thread until cmd ends, and
// returns the channel that gets cmd.Wait's result when it does. Pdeathsig (DieWithParent)
// fires when the thread that started the child exits, not when the process does; the Go
// scheduler may end an idle thread, which would kill a long-lived child early. A locked
// goroutine keeps its thread for as long as the child runs, so the signal can only come
// from the bench itself ending.
func StartHeld(cmd *exec.Cmd) (<-chan error, error) {
	started := make(chan error, 1)
	waited := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // never unlocked before Wait returns; the thread then ends with the goroutine
		err := cmd.Start()
		started <- err
		if err != nil {
			return
		}
		waited <- cmd.Wait()
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	return waited, nil
}
