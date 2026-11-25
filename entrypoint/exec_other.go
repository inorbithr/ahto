//go:build !unix

package main

import (
	"errors"
	"os"
	"os/exec"
)

// run starts the engine with this process's standard streams, waits for it and exits
// with its exit code: Windows has no exec.
func run(engine string, args, env []string) error {
	cmd := exec.Command(engine, args[1:]...)
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = env, os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.ExitCode())
	}
	if err == nil {
		os.Exit(0)
	}
	return err
}
