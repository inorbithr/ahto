package task

import (
	"context"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/git"
)

// githubHost is the host whose token the issue sync asks for.
const githubHost = "github.com"

// tokenTTL is how long a token read is kept: the gh sign-in and a credential helper start a
// program, and one pass makes several requests.
const tokenTTL = time.Minute

// TokenSource is the GitHub token of the issue sync, as forge.Client.Token wants it. It is
// the node's one resolver (git.Settings.Token) with the sync's own setting in front:
//
//  1. tasks.issues.token, a pointer to a secret (an environment variable, a file or a
//     command), read through the same secret handling as lake.git.credentials;
//  2. the logins on the machine, by lake.git.credentials, the token variables, the git
//     credential helper and then the gh sign-in, exactly as a fetch finds them, and only
//     where lake.git.local_logins allows.
//
// The token is never logged and never part of an error; a source that fails says only that
// it found nothing. The answer is kept for a minute.
func TokenSource(set IssueSettings, login git.Settings) func(ctx context.Context) string {
	var (
		mu   sync.Mutex
		tok  string
		born time.Time
	)
	return func(ctx context.Context) string {
		mu.Lock()
		defer mu.Unlock()
		if !born.IsZero() && time.Since(born) < tokenTTL {
			return tok
		}
		tok, _ = set.Token.Read()
		if tok == "" {
			tok, _ = login.Token(ctx, githubHost)
		}
		born = time.Now()
		return tok
	}
}
