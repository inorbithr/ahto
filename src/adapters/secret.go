package adapters

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/childenv"
)

// Secret says where a secret is, never what it is: the name of an environment variable,
// the path of a file (a mounted secret, for example) or a program that prints it (a
// password manager or a vault client). A config file holds only this pointer, so a
// config can be committed and printed.
//
//	password: {env: ORDERS_DB_PASSWORD}
//	password: {file: /run/secrets/orders_db_password}
//	password: {command: [op, read, "op://dev/orders-db/password"]}
type Secret struct {
	// Env is the name of an environment variable that holds the secret.
	Env string `yaml:"env,omitempty"`
	// File is the path of a file that holds the secret; space around it is cut.
	File string `yaml:"file,omitempty"`
	// Command is a program and its arguments, run without a shell; what it prints on
	// stdout is the secret, with space around it cut. It has 30 seconds.
	Command []string `yaml:"command,omitempty,flow"`
}

// SecretCommandTimeout bounds a Secret's command.
const SecretCommandTimeout = 30 * time.Second

// IsZero reports whether the secret points nowhere.
func (s Secret) IsZero() bool { return s.Env == "" && s.File == "" && len(s.Command) == 0 }

// Validate reports a secret that points to more than one place, or a command with no
// program.
func (s Secret) Validate() error {
	n := 0
	for _, set := range []bool{s.Env != "", s.File != "", len(s.Command) > 0} {
		if set {
			n++
		}
	}
	if n > 1 {
		return errors.New("set one of env, file and command")
	}
	if len(s.Command) > 0 && s.Command[0] == "" {
		return errors.New("command: the program is empty")
	}
	return nil
}

// Read returns the secret, or "" when it points nowhere. An error names the variable
// or the file and never holds the secret.
func (s Secret) Read() (string, error) { return s.ReadContext(context.Background()) }

// ReadContext is Read; a command also ends when ctx does.
func (s Secret) ReadContext(ctx context.Context) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	switch {
	case s.Env != "":
		v, ok := os.LookupEnv(s.Env)
		if !ok || v == "" {
			return "", fmt.Errorf("the environment variable %s is not set", s.Env)
		}
		return v, nil
	case s.File != "":
		data, err := os.ReadFile(s.File)
		if err != nil {
			return "", fmt.Errorf("read the secret file: %w", err)
		}
		return strings.TrimSpace(string(data)), nil
	case len(s.Command) > 0:
		return s.run(ctx)
	}
	return "", nil
}

// run runs the secret's command. Its errors name the program and never hold what it
// printed on stdout; stderr is left out too, since a program may echo its input there.
func (s Secret) run(parent context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(parent, SecretCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Command[0], s.Command[1:]...) //nolint:gosec // the program is from the operator's config, run without a shell
	cmd.Env = childenv.Strip(os.Environ())
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if parent.Err() != nil {
			return "", fmt.Errorf("the secret command %s: %w", s.Command[0], parent.Err())
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("the secret command %s did not finish in %s", s.Command[0], SecretCommandTimeout)
		}
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			return "", fmt.Errorf("the secret command %s exited with status %d", s.Command[0], ee.ExitCode())
		}
		return "", fmt.Errorf("the secret command %s: %w", s.Command[0], err)
	}
	v := strings.TrimSpace(stdout.String())
	if v == "" {
		return "", fmt.Errorf("the secret command %s printed nothing", s.Command[0])
	}
	return v, nil
}
