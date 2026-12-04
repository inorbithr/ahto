// Package toolexec runs the probe rewriter inside a Go build (atlas/prd/0005, #395).
//
// `go build -toolexec probebuild` runs `probebuild /path/to/compile args...` for every
// package. For a package of the main module the wrapper rewrites the source files into a
// temp dir, points the compiler at them, and adds the probe SDK to the package's
// -importcfg (the SDK is not imported by the source, so go does not list it). The link
// step gets the same extra lines. Everything else runs unchanged, and any failure of the
// wrapper falls back to the plain compile, so a probe build is never worse than a build.
//
// Build cache: cmd/go keys a tool's actions on its `-V=full` output, so the wrapper
// prints a changed version line for compile and link (it hashes the real line, the
// rewriter version and the config). A rewritten build and a plain build never share
// cache entries.
//
// -trimpath: the file name given to the SDK site must equal what runtime.Caller returns,
// so the wrapper applies the compiler's own -trimpath mapping to it. The rewritten file
// keeps a //line directive with the original path, so panics and positions still name the
// real file.
package toolexec

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/debug/rewrite"
)

// RewriterVersion changes when the rewriter's output changes, so cached builds are not reused.
const RewriterVersion = "6"

// Config says which packages are rewritten.
type Config struct {
	// Packages limits the rewrite to import paths with one of these prefixes (the import
	// path is the module path plus the directory). Empty means the whole main module.
	Packages []string
	// Dir is the main module's directory; empty finds it from each file's go.mod.
	Dir string
}

// FromEnv reads AHTO_PROBE_PACKAGES (comma separated import path prefixes) and AHTO_PROBE_MODULE.
func FromEnv() Config {
	c := Config{Dir: os.Getenv("AHTO_PROBE_MODULE")}
	for _, p := range strings.Split(os.Getenv("AHTO_PROBE_PACKAGES"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			c.Packages = append(c.Packages, p)
		}
	}
	return c
}

func (c Config) String() string {
	return RewriterVersion + "|" + strings.Join(c.Packages, ",") + "|" + c.Dir
}

// Run executes args as a toolexec wrapper: args[0] is the tool, the rest its arguments.
func Run(c Config, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "probebuild: no tool to run")
		return 2
	}
	tool := strings.TrimSuffix(filepath.Base(args[0]), ".exe")
	rest := args[1:]
	setToolchain(args[0])
	switch {
	case len(rest) == 1 && rest[0] == "-V=full" && (tool == "compile" || tool == "link"):
		return version(c, args, stdout, stderr)
	case tool == "compile":
		if r, ok := rewriteCompile(withMainModule(c), rest); ok {
			defer r.cleanup()
			rest = r.args
		}
	case tool == "link":
		if a, ok := linkArgs(rest); ok {
			rest = a
		}
	}
	return run(args[0], rest, stdout, stderr)
}

func run(tool string, args []string, stdout, stderr io.Writer) int {
	cmd := exec.Command(tool, args...) //nolint:gosec,noctx // the wrapper runs the tool go asked for
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		_, _ = fmt.Fprintln(stderr, "probebuild:", err)
		return 1
	}
	return 0
}

// version prints the tool's -V=full line made different for this wrapper and config.
// cmd/go reads the third field for a release and the buildID= field for a devel line.
func version(c Config, args []string, stdout, stderr io.Writer) int {
	var out bytes.Buffer
	if code := run(args[0], args[1:], &out, stderr); code != 0 {
		return code
	}
	h := sha256.Sum256([]byte(strings.TrimSpace(out.String()) + "|" + c.String() + "|" + sdkHashHere(c)))
	_, _ = fmt.Fprintf(stdout, "%s version devel +ahtoprobe buildID=_/_/_/%s\n",
		strings.TrimSuffix(filepath.Base(args[0]), ".exe"), hex.EncodeToString(h[:16]))
	return 0
}

// sdkHashHere is the SDK hash of the module the build runs in, so a changed SDK source
// changes the tool version go keys every compile and link on (#434). "" outside a module.
func sdkHashHere(c Config) string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	root, _ := moduleOf(c, cwd)
	if root == "" {
		return ""
	}
	return sdkHash(root)
}

type rewritten struct {
	args []string
	dir  string
}

func (r rewritten) cleanup() { _ = os.RemoveAll(r.dir) }

// flagValue returns the value after name ("-p x") and its index in args.
func flagValue(args []string, name string) (string, int) {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name {
			return args[i+1], i + 1
		}
	}
	return "", -1
}

// goFiles are the source files at the end of a compile command line.
func goFiles(args []string) (first int) {
	first = len(args)
	for first > 0 && strings.HasSuffix(args[first-1], ".go") {
		first--
	}
	return first
}

func rewriteCompile(c Config, args []string) (r rewritten, ok bool) {
	first := goFiles(args)
	if first == len(args) {
		return r, false
	}
	cwd, err := os.Getwd()
	if err != nil {
		return r, false
	}
	abs := make([]string, 0, len(args)-first)
	for _, f := range args[first:] {
		if !filepath.IsAbs(f) {
			f = filepath.Join(cwd, f)
		}
		abs = append(abs, f)
	}
	if ok, _ := Selected(c, abs); !ok {
		return r, false
	}
	cfgPath, ci := flagValue(args, "-importcfg")
	if ci < 0 {
		return r, false
	}
	cfg, err := readImportcfg(cfgPath)
	if err != nil {
		return r, false
	}
	pkgPath, _ := flagValue(args, "-p")
	if strings.HasPrefix(pkgPath, rewrite.SDKPath) {
		return r, false // the SDK calls itself; a site there is an import cycle
	}
	trim, _ := flagValue(args, "-trimpath")
	var in []rewrite.Source
	for _, f := range abs {
		src, err := os.ReadFile(f)
		if err != nil {
			return r, false
		}
		// The sites name the file the way runtime.Caller will: with -trimpath applied.
		in = append(in, rewrite.Source{Name: trimmed(trim, f), Src: src})
	}
	if err := cfg.addSDK(cwd); err != nil {
		return r, false
	}
	lang, _ := flagValue(args, "-lang")
	res, err := rewrite.Package(in, rewrite.Options{Path: pkgPath, GoVersion: lang, Importer: cfg.importer()})
	if err != nil {
		return r, false
	}
	dir, err := os.MkdirTemp("", "ahtoprobe")
	if err != nil {
		return r, false
	}
	out := append([]string(nil), args...)
	changed := false
	for i, rs := range res {
		if rs.Err != nil || len(rs.Sites) == 0 {
			continue
		}
		p := filepath.Join(dir, fmt.Sprintf("%d_%s", i, filepath.Base(abs[i])))
		body := append([]byte("//line "+abs[i]+":1\n"), rs.Out...)
		if os.WriteFile(p, body, 0o600) != nil {
			continue
		}
		out[first+i] = p
		changed = true
	}
	if !changed {
		_ = os.RemoveAll(dir)
		return r, false
	}
	np := filepath.Join(dir, "importcfg")
	if os.WriteFile(np, cfg.bytes(), 0o600) != nil {
		_ = os.RemoveAll(dir)
		return r, false
	}
	out[ci] = np
	return rewritten{args: out, dir: dir}, true
}

// trimmed applies the compiler's -trimpath ("from=>to;from=>to") to a file name.
func trimmed(trim, name string) string {
	for _, m := range strings.Split(trim, ";") {
		from, to, ok := strings.Cut(m, "=>")
		if !ok || from == "" {
			continue
		}
		if name == from || strings.HasPrefix(name, from+string(filepath.Separator)) {
			return to + strings.TrimPrefix(name, from)
		}
	}
	return name
}

// Selected says whether a package, given as the absolute paths of its files, is rewritten,
// and the module path and directory it belongs to. Packages outside the main module (the
// standard library, the module cache, vendor) and generated cgo files are left alone.
func Selected(c Config, files []string) (bool, string) {
	if len(files) == 0 {
		return false, ""
	}
	dir := filepath.Dir(files[0])
	root, mod := moduleOf(c, dir)
	if root == "" || mod == "std" || mod == "cmd" {
		// $GOROOT/src/go.mod is "module std" ($GOROOT/src/cmd/go.mod "module cmd"): the
		// toolchain is never rewritten, whatever the package list says (#762).
		return false, ""
	}
	for _, f := range files {
		if filepath.Dir(f) != dir {
			return false, ""
		}
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || strings.HasPrefix(rel, "..") || strings.Contains(filepath.ToSlash(dir), "/vendor/") ||
		strings.Contains(filepath.ToSlash(dir), "/pkg/mod/") {
		return false, ""
	}
	path := mod
	if rel != "." {
		path += "/" + filepath.ToSlash(rel)
	}
	if len(c.Packages) == 0 {
		return true, path
	}
	for _, p := range c.Packages {
		if path == p || strings.HasPrefix(path, strings.TrimSuffix(p, "/")+"/") || strings.HasSuffix(p, "/") && strings.HasPrefix(path, p) {
			return true, path
		}
	}
	return false, path
}

// moduleOf finds the go.mod at or above dir and returns its directory and module path.
func moduleOf(c Config, dir string) (root, mod string) {
	for d := dir; ; d = filepath.Dir(d) {
		if c.Dir != "" && d != c.Dir {
			if filepath.Dir(d) == d {
				return "", ""
			}
			continue
		}
		if b, err := os.ReadFile(filepath.Join(d, "go.mod")); err == nil {
			sc := bufio.NewScanner(bytes.NewReader(b))
			for sc.Scan() {
				if m, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "module "); ok {
					return d, strings.Trim(strings.TrimSpace(m), `"`)
				}
			}
			return "", ""
		}
		if filepath.Dir(d) == d {
			return "", ""
		}
	}
}

// importcfg is a parsed -importcfg file.
type importcfg struct {
	lines   []string
	files   map[string]string // import path to export data
	mapping map[string]string // importmap
}

func readImportcfg(path string) (*importcfg, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &importcfg{files: map[string]string{}, mapping: map[string]string{}}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		c.lines = append(c.lines, l)
		kind, kv, _ := strings.Cut(l, " ")
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch kind {
		case "packagefile":
			c.files[k] = v
		case "importmap":
			c.mapping[k] = v
		}
	}
	return c, nil
}

func (c *importcfg) bytes() []byte { return []byte(strings.Join(c.lines, "\n") + "\n") }

// importer reads the export data the config names, for the type checker.
func (c *importcfg) importer() types.Importer {
	return importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) {
		if m, ok := c.mapping[path]; ok {
			path = m
		}
		f, ok := c.files[path]
		if !ok {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(f)
	})
}

// addSDK adds the probe SDK, and context, with their dependencies to the config.
func (c *importcfg) addSDK(dir string) error {
	extra, err := sdkExports(dir)
	if err != nil {
		return err
	}
	for path, file := range extra {
		if _, ok := c.files[path]; ok {
			continue
		}
		c.files[path] = file
		c.lines = append(c.lines, "packagefile "+path+"="+file)
	}
	return nil
}

// linkArgs adds the SDK to the link's importcfg.
func linkArgs(args []string) ([]string, bool) {
	cfgPath, i := flagValue(args, "-importcfg")
	if i < 0 {
		return nil, false
	}
	cfg, err := readImportcfg(cfgPath)
	if err != nil {
		return nil, false
	}
	wd, _ := os.Getwd()
	if cfg.addSDK(wd) != nil {
		return nil, false
	}
	dir, err := os.MkdirTemp("", "ahtolink")
	if err != nil {
		return nil, false
	}
	np := filepath.Join(dir, "importcfg.link")
	if os.WriteFile(np, cfg.bytes(), 0o600) != nil {
		return nil, false
	}
	out := append([]string(nil), args...)
	out[i] = np
	return out, true
}
