package git

import (
	"bytes"
	"context"
	"errors"
	"strings"
)

// Submodule is one submodule section of a .gitmodules blob.
type Submodule struct {
	Name, Path, URL, Branch string
}

// Gitmodules reads a .gitmodules blob as data with `git config --blob -z --list`.
// --no-includes is required: without it git follows include.path in the blob and reads
// files of the machine that crawls.
func (r *Runner) Gitmodules(ctx context.Context, gitDir string, blob OID) ([]Submodule, error) {
	// git repeats the name of the section with each key, so its output can be many times the file.
	out, over, err := r.RunCapped(ctx, gitDir, 16<<20, "config", "--blob", string(blob), "--no-includes", "-z", "--list")
	if err != nil {
		return nil, err
	}
	if over {
		return nil, errors.New("git: .gitmodules: over 16 MiB of settings")
	}
	return ParseGitmodules(out), nil
}

// ParseGitmodules reads the output of `git config -z --list`: NUL-terminated records of
// "key\nvalue", or "key" for a key with no value. It keeps the submodule.<name>.<var>
// keys, in the order a name first appears; the URL has its credentials stripped.
func ParseGitmodules(b []byte) []Submodule {
	var out []Submodule
	at := map[string]int{}
	for rec := range bytes.SplitSeq(b, []byte{0}) {
		key, value, _ := bytes.Cut(rec, []byte{'\n'})
		k := string(key)
		if !strings.HasPrefix(k, "submodule.") {
			continue
		}
		k = k[len("submodule."):]
		dot := strings.LastIndexByte(k, '.')
		if dot <= 0 {
			continue
		}
		name, v := k[:dot], k[dot+1:]
		i, ok := at[name]
		if !ok {
			i = len(out)
			at[name] = i
			out = append(out, Submodule{Name: name})
		}
		switch v {
		case "path":
			out[i].Path = string(value)
		case "url":
			out[i].URL = SubmoduleURL(string(value))
		case "branch":
			out[i].Branch = string(value)
		}
	}
	return out
}

// SubmoduleURL is a submodule URL as the lake stores it: a URL or scp-like address
// normalized without its password or token, a relative or local path as written.
func SubmoduleURL(raw string) string {
	n, err := NormalizeURL(raw)
	if err != nil {
		return Redact(raw)
	}
	if n.Scheme == "file" && !strings.Contains(raw, "://") {
		return raw
	}
	return n.FetchURL
}
