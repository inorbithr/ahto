package adapters

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Secret says where a secret is, never what it is: the name of an environment variable
// or the path of a file (a mounted secret, for example). A config file holds only this
// pointer, so a config can be committed and printed.
//
//	password: {env: ORDERS_DB_PASSWORD}
//	password: {file: /run/secrets/orders_db_password}
type Secret struct {
	// Env is the name of an environment variable that holds the secret.
	Env string `yaml:"env,omitempty"`
	// File is the path of a file that holds the secret; space around it is cut.
	File string `yaml:"file,omitempty"`
}

// IsZero reports whether the secret points nowhere.
func (s Secret) IsZero() bool { return s.Env == "" && s.File == "" }

// Validate reports a secret that points to two places.
func (s Secret) Validate() error {
	if s.Env != "" && s.File != "" {
		return errors.New("set env or file, not both")
	}
	return nil
}

// Read returns the secret, or "" when it points nowhere. An error names the variable
// or the file and never holds the secret.
func (s Secret) Read() (string, error) {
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
	}
	return "", nil
}
