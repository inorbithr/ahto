package git

import (
	"errors"
	"fmt"
	"time"

	"github.com/0x19/ahto/src/adapters"
)

// Settings say how ahto runs git. They live under lake.git in the config.
type Settings struct {
	// Binary is the git program, a name looked up in PATH or a path. Default "git".
	Binary string `yaml:"binary"`
	// Fsck checks every fetched object (transfer.fsckObjects). Default true;
	// crawl --no-fsck turns it off for one run.
	Fsck bool `yaml:"fsck"`
	// AllowHTTP permits plain http:// remotes. Default false.
	AllowHTTP bool `yaml:"allow_http"`
	// AllowLocal permits local paths and file:// remotes. Default true.
	AllowLocal bool `yaml:"allow_local"`
	// Timeout bounds each git command. Default 1h.
	Timeout time.Duration `yaml:"timeout"`
	// SSHCommand replaces the default "ssh -o BatchMode=yes".
	SSHCommand string `yaml:"ssh_command"`
	// Credentials are user names and passwords per host for https remotes. The
	// password is a pointer to a secret (an environment variable or a file), never
	// the secret itself.
	Credentials []Credential `yaml:"credentials,omitempty"`
}

// Credential is a user name and password for one host.
type Credential struct {
	Host     string          `yaml:"host"`
	Username string          `yaml:"username"`
	Password adapters.Secret `yaml:"password"`
}

// DefaultTimeout bounds one git command when the settings do not.
const DefaultTimeout = time.Hour

// SetDefaults fills the settings ahto starts from.
func (s *Settings) SetDefaults() {
	*s = Settings{Binary: "git", Fsck: true, AllowLocal: true, Timeout: DefaultTimeout}
}

// Validate reports every invalid setting at once.
func (s Settings) Validate() error {
	var errs []error
	if s.Binary == "" {
		errs = append(errs, errors.New("binary: empty"))
	}
	if s.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("timeout: %s is not positive", s.Timeout))
	}
	for i, c := range s.Credentials {
		if c.Host == "" {
			errs = append(errs, fmt.Errorf("credentials[%d].host: empty", i))
		}
		if err := c.Password.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("credentials[%d].password: %w", i, err))
		}
	}
	return errors.Join(errs...)
}
