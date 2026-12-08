package git

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/adapters"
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
	// MaxFetches bounds the `git fetch` children running at once in the process (each of a
	// big repository holds 1 to 2 GB). Default 2.
	MaxFetches int `yaml:"max_fetches"`
	// SSHCommand replaces the default "ssh -o BatchMode=yes".
	SSHCommand string `yaml:"ssh_command"`
	// Credentials are logins for https remotes, per host and path. The password is a
	// pointer to a secret (an environment variable, a file or a command), never the
	// secret itself. They are tried before any login found on the machine.
	Credentials []Credential `yaml:"credentials,omitempty"`
	// LocalLogins lets ahto use the logins already on the machine when an https remote
	// asks for one: token variables (GH_TOKEN, GITLAB_TOKEN, CI_JOB_TOKEN, ...), the
	// user's git credential helpers, and the gh and glab command lines. Default true;
	// a shared server turns it off and lists its logins in credentials.
	LocalLogins bool `yaml:"local_logins"`
	// NoRedirects stops git following an http redirect (http.followRedirects=false), so
	// a fetch reaches only the host it names. Set in code, for fetches made on behalf of
	// another peer; git's own default follows a redirect on the first request.
	NoRedirects bool `yaml:"-"`
}

// Credential is a login for the https remotes of one host, or of one path on it.
type Credential struct {
	// Host is the host, with the port when it is not 443 (git.example.com:8443).
	Host string `yaml:"host"`
	// Path limits the login to remotes under this path (/acme for an organization or
	// a group). Empty: every remote on the host. The longest matching path wins.
	Path string `yaml:"path,omitempty"`
	// Username is the user name sent with the password. Default x-access-token, which
	// GitHub, GitLab and Azure DevOps accept with a token; Bitbucket needs the account
	// name for an app password and x-token-auth for an access token.
	Username string `yaml:"username,omitempty"`
	// Password is the token or password.
	Password adapters.Secret `yaml:"password"`
}

// DefaultUsername is sent with a token when no user name is given.
const DefaultUsername = "x-access-token"

// DefaultTimeout bounds one git command when the settings do not.
const DefaultTimeout = time.Hour

// SetDefaults fills the settings ahto starts from.
func (s *Settings) SetDefaults() {
	*s = Settings{Binary: "git", Fsck: true, AllowLocal: true, Timeout: DefaultTimeout, MaxFetches: DefaultMaxFetches, LocalLogins: true}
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
	if s.MaxFetches < 0 {
		errs = append(errs, fmt.Errorf("max_fetches: %d is below 0", s.MaxFetches))
	}
	for i, c := range s.Credentials {
		if c.Host == "" || strings.ContainsAny(c.Host, "/@ ") {
			errs = append(errs, fmt.Errorf("credentials[%d].host: %q is not a host name (git.example.com or git.example.com:8443)", i, c.Host))
		}
		if c.Path != "" && !strings.HasPrefix(c.Path, "/") {
			errs = append(errs, fmt.Errorf("credentials[%d].path: %q does not start with /", i, c.Path))
		}
		if c.Password.IsZero() {
			errs = append(errs, fmt.Errorf("credentials[%d].password: set env, file or command", i))
		}
		if err := c.Password.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("credentials[%d].password: %w", i, err))
		}
	}
	return errors.Join(errs...)
}
