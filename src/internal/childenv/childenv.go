// Package childenv is the one place that builds the environment of a program ahto
// starts: only the variables an allow list names pass from ahto's own environment, so
// a secret ahto holds never reaches a child unless the caller hands it over on purpose.
package childenv

import (
	"runtime"
	"slices"
	"strings"
)

// Proxy are the proxy settings, in both spellings tools read.
var Proxy = []string{
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "ALL_PROXY",
	"https_proxy", "http_proxy", "no_proxy", "all_proxy",
}

// Build returns the variables of parent whose name is in keep, followed by set, a list
// of NAME=value pairs. A name in keep that ends in "*" keeps every variable with that
// prefix (LC_*). A variable in set replaces one of the same name from parent.
func Build(parent, keep []string, set ...string) []string {
	given := make(map[string]bool, len(set))
	for _, kv := range set {
		given[name(kv)] = true
	}
	env := make([]string, 0, len(keep)+len(set))
	for _, kv := range parent {
		k, _, ok := strings.Cut(kv, "=")
		if ok && !given[name(kv)] && kept(keep, k) {
			env = append(env, kv)
		}
	}
	return append(env, set...)
}

// fold is true where variable names ignore case (Windows keeps PATH as "Path").
var fold = runtime.GOOS == "windows"

func kept(keep []string, k string) bool {
	if fold {
		k = strings.ToUpper(k)
	}
	return slices.ContainsFunc(keep, func(n string) bool {
		if fold {
			n = strings.ToUpper(n)
		}
		if p, ok := strings.CutSuffix(n, "*"); ok {
			return strings.HasPrefix(k, p)
		}
		return n == k
	})
}

// name is the variable name of a NAME=value pair, upper-cased where names ignore case.
func name(kv string) string {
	k, _, _ := strings.Cut(kv, "=")
	if fold {
		return strings.ToUpper(k)
	}
	return k
}
