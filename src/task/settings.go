package task

import (
	"errors"
	"fmt"
	"time"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/internal/repoglob"
)

// Settings say where the node's task store is.
type Settings struct {
	// Path is the DuckDB file of the store. One process at a time opens it, read-write:
	// `ahto serve`, or `ahto task` while no gateway holds it. The default is
	// tasks/tasks.duckdb in ahto's data folder ($XDG_DATA_HOME/ahto, or
	// ~/.local/share/ahto).
	Path string `yaml:"path"`
	// Issues say which forge issues the node reads and writes (atlas/rfc/0046).
	Issues IssueSettings `yaml:"issues"`
	// Limits cap the store's DuckDB threads and memory. The node sets them at open time from
	// lake.Limits.StoreEngine; they are not a setting.
	Limits duckdb.StoreLimits `yaml:"-"`
}

// IssueSettings are the settings of the link between tasks and forge issues. They are off
// until repos names a repository.
type IssueSettings struct {
	// Repos are the repositories whose issues the node reads and writes: globs (path.Match)
	// over the identity key host/owner/repo, such as github.com/acme/*, the form of
	// agents.dispatch.repos. Empty is off: no request is made. A link on any other
	// repository is stored and never contacted.
	Repos []string `yaml:"repos"`
	// SyncEvery is how often `ahto serve` runs a pass; 0 turns the timer off, and `ahto task
	// sync` still works.
	SyncEvery time.Duration `yaml:"sync_every"`
	// Token points to the GitHub token the node asks GitHub with: {env: NAME}, {file: PATH}
	// or {command: [...]}, never the token itself (the secret handling of lake.git.credentials).
	// Empty falls back to the logins on the machine: lake.git.credentials, GH_TOKEN and
	// GITHUB_TOKEN, the git credential helper, and the gh sign-in. Give it a fine-grained
	// token limited to the repositories in repos, with Issues read and write.
	Token adapters.Secret `yaml:"token,omitempty"`
}

// SetDefaults fills the default path and the sync interval.
func (s *Settings) SetDefaults() {
	s.Path = datadir.Join("tasks", "tasks.duckdb")
	s.Issues.SyncEvery = 5 * time.Minute
}

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	if s.Path == "" {
		return errors.New("tasks.path is empty and there is no home folder to default to")
	}
	var errs []error
	for i, g := range s.Issues.Repos {
		if !repoglob.Valid(g) {
			errs = append(errs, fmt.Errorf("tasks.issues.repos[%d]: %q is not a host/path glob", i, g))
		}
	}
	if err := s.Issues.Token.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("tasks.issues.token: %w", err))
	}
	if s.Issues.SyncEvery < 0 {
		errs = append(errs, errors.New("tasks.issues.sync_every is negative"))
	}
	return errors.Join(errs...)
}
