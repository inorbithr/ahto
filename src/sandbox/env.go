package sandbox

import (
	"strings"

	"github.com/inorbithr/ahto/src/internal/childenv"
)

func buildEnv(parent, keep []string, set ...string) []string {
	env := childenv.Build(parent, keep, set...)
	if env == nil {
		env = []string{}
	}
	return env
}

// WithEnv returns env with each NAME=value of set replacing a variable of the same name,
// or appended. A provider adds its own variables to an exec environment with it.
func WithEnv(env []string, set ...string) []string {
	names := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); !strings.HasSuffix(k, "*") {
			names = append(names, k) // a trailing * would keep a whole prefix
		}
	}
	return buildEnv(env, names, set...)
}
