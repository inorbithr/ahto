package main

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	var o options
	flag.StringVar(&o.binary, "binary", "", "the built program")
	flag.StringVar(&o.out, "out", "THIRD_PARTY_LICENSES.txt", "the file to write")
	flag.StringVar(&o.web, "web", "ui/app/dist", "the built web app, with its npm-licences.json")
	flag.BoolVar(&o.musl, "musl", false, "the program is linked statically against musl")
	flag.BoolVar(&o.mimalloc, "mimalloc", false, "the program has mimalloc linked in")
	flag.Parse()
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "licences:", err)
		os.Exit(1)
	}
}

type options struct {
	binary, out, web string
	musl, mimalloc   bool
}

// goPackage is what `go list -deps -json` says about one package.
type goPackage struct {
	ImportPath, Dir string
	Standard        bool
	Module          *goModule
}

type goModule struct {
	Path, Version, Dir string
	Main               bool
	Replace            *goModule
}

// run runs in the repository root.
func run(o options) error {
	bi, err := buildinfo.ReadFile(o.binary)
	if err != nil {
		return err
	}
	set := map[string]string{}
	for _, s := range bi.Settings {
		set[s.Key] = s.Value
	}
	// The same platform and tags as the program, whatever this machine is.
	env := append(os.Environ(), "GOOS="+set["GOOS"], "GOARCH="+set["GOARCH"], "CGO_ENABLED="+set["CGO_ENABLED"])
	out, err := goTool(env, "env", "GOVERSION", "GOROOT")
	if err != nil {
		return err
	}
	goenv := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(goenv) != 2 || strings.Fields(goenv[0])[0] != strings.Fields(bi.GoVersion)[0] {
		return fmt.Errorf("%s was built with %s, the go command here is %s", o.binary, bi.GoVersion, goenv[0])
	}
	out, err = goTool(env, "list", "-deps", "-json=ImportPath,Dir,Standard,Module", "-tags="+set["-tags"], bi.Path)
	if err != nil {
		return err
	}

	modules := map[string]*part{}
	var grammars []part
	web := false
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p goPackage
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
		m := p.Module
		switch {
		case p.Standard || m == nil:
		case m.Main:
			rel := strings.TrimPrefix(p.ImportPath, m.Path+"/")
			web = web || rel == "src/webui"
			if name, ok := strings.CutPrefix(rel, "third_party/treesitter/"); ok {
				grammars = append(grammars, part{Name: "tree-sitter-" + name, Version: "(vendored in " + rel + ")", Dir: p.Dir})
			}
		default:
			src := m
			if m.Replace != nil {
				src = m.Replace
			}
			if modules[m.Path] == nil {
				name, version, note := m.Path, m.Version, ""
				if m.Replace != nil {
					note = "Replaced by " + strings.TrimSpace(src.Path+" "+src.Version)
					if src.Version != "" {
						name, version, note = src.Path, src.Version, "Replaces "+m.Path
					}
				}
				modules[m.Path] = &part{Name: name, Version: version, Dir: src.Dir, Note: note}
			}
			modules[m.Path].Packages = append(modules[m.Path].Packages, p.Dir)
		}
	}
	if err := sameModules(bi, modules); err != nil {
		return err
	}
	mods := make([]part, 0, len(modules))
	for _, p := range modules {
		if v := duckdbVersion(p.Dir); v != "" {
			p.Note = "Holds the DuckDB " + v + " library, linked into this program."
		}
		mods = append(mods, *p)
	}

	others := []part{{Name: "Go standard library and runtime", Version: strings.Fields(bi.GoVersion)[0], Dir: goenv[1]}}
	if o.musl {
		others = append(others, part{Name: "musl libc", Version: "(of the build image)", Dir: filepath.Join("third_party", "licences", "musl")})
	}
	if o.mimalloc {
		others = append(others, part{Name: "mimalloc", Version: "(of the build image)", Dir: filepath.Join("third_party", "licences", "mimalloc")})
	}

	var npm []part
	if web {
		var done func()
		if npm, done, err = webParts(o.web); err != nil {
			return err
		}
		defer done()
	}

	build := "full"
	if set["CGO_ENABLED"] != "1" {
		build = "light"
	}
	head := fmt.Sprintf("Third-party software in ahto (%s/%s, %s build)\n\n"+
		"ahto's own licence is in LICENSE, beside this file. This file lists the third-party\n"+
		"parts inside this program, then gives the licence and notice texts that came with each.\n",
		set["GOOS"], set["GOARCH"], build)
	text, err := render(head, []section{
		{title: "Go modules", module: true, parts: mods},
		{title: "tree-sitter grammars", parts: grammars},
		{title: "npm packages in the web UI", parts: npm},
		{title: "Language runtime and C libraries", parts: others},
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(o.out), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(o.out, text, 0o644); err != nil { //nolint:gosec // a public text shipped in the release
		return err
	}
	fmt.Printf("wrote %s: %d Go modules, %d grammars, %d npm packages, %d bytes\n", o.out, len(mods), len(grammars), len(npm), len(text))
	return nil
}

func goTool(env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(context.Background(), "go", args...) //nolint:gosec // fixed go subcommands; tags and path come from the built program
	cmd.Env = env
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w", args[0], err)
	}
	return out, nil
}

// sameModules stops when the modules of `go list` are not those the program records
// (`go version -m`): the file must fit the program it is shipped with.
func sameModules(bi *buildinfo.BuildInfo, listed map[string]*part) error {
	var diff []string
	linked := map[string]bool{}
	for _, d := range bi.Deps {
		linked[d.Path] = true
		p := listed[d.Path]
		v := d
		// A replacement by a directory has no version of its own ("(devel)"): the required one stands.
		if d.Replace != nil && d.Replace.Version != "" && d.Replace.Version != "(devel)" {
			v = d.Replace
		}
		switch {
		case p == nil:
			diff = append(diff, d.Path+" is in the program and not in go list")
		case v.Version != p.Version:
			diff = append(diff, fmt.Sprintf("%s is %s in the program and %s in go list", d.Path, v.Version, p.Version))
		}
	}
	for path := range listed {
		if !linked[path] {
			diff = append(diff, path+" is in go list and not in the program")
		}
	}
	if len(diff) > 0 {
		sort.Strings(diff)
		return fmt.Errorf("the module lists differ: %s", strings.Join(diff, "; "))
	}
	return nil
}

// duckdbVersion reads the DuckDB version a libduckdb module was built from.
func duckdbVersion(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "provenance.json"))
	if err != nil {
		return ""
	}
	var p struct {
		Version string `json:"duckdb_version"`
	}
	if json.Unmarshal(b, &p) != nil {
		return ""
	}
	return p.Version
}

// webParts reads npm-licences.json, which the web build writes (ui/app/vite.config.ts), and
// lays each package's texts out in a temporary directory so they are read and checked like
// every other part's. A program that holds the web package of a build with no web app gets none.
func webParts(web string) ([]part, func(), error) {
	none := func() {}
	if _, err := os.Stat(filepath.Join(web, "index.html")); errors.Is(err, fs.ErrNotExist) {
		return nil, none, nil
	} else if err != nil {
		return nil, none, err
	}
	b, err := os.ReadFile(filepath.Join(web, "npm-licences.json"))
	if err != nil {
		return nil, none, fmt.Errorf("the web app in %s has no list of its npm packages (build it again): %w", web, err)
	}
	var pkgs []struct {
		Name, Version string
		Files         []struct{ Name, Text string }
	}
	if err := json.Unmarshal(b, &pkgs); err != nil {
		return nil, none, fmt.Errorf("npm-licences.json: %w", err)
	}
	if len(pkgs) == 0 {
		return nil, none, errors.New("npm-licences.json lists no package")
	}
	tmp, err := os.MkdirTemp("", "ahto-npm-licences-")
	if err != nil {
		return nil, none, err
	}
	done := func() { _ = os.RemoveAll(tmp) }
	var parts []part
	for i, p := range pkgs {
		// A package that publishes no licence file has its project's in third_party/licences/npm; with
		// neither, the run stops like for any part without a text.
		kept := filepath.Join("third_party", "licences", "npm", filepath.FromSlash(p.Name))
		if _, err := os.Stat(kept); len(p.Files) == 0 && filepath.IsLocal(filepath.FromSlash(p.Name)) && err == nil {
			parts = append(parts, part{Name: p.Name, Version: p.Version, Dir: kept,
				Note: "The package publishes no licence file; this is the text kept in " + filepath.ToSlash(kept) + "."})
			continue
		}
		dir := filepath.Join(tmp, fmt.Sprint(i))
		if err := os.Mkdir(dir, 0o700); err != nil {
			done()
			return nil, none, err
		}
		for _, f := range p.Files {
			if err := os.WriteFile(filepath.Join(dir, filepath.Base(f.Name)), []byte(f.Text), 0o600); err != nil {
				done()
				return nil, none, err
			}
		}
		parts = append(parts, part{Name: p.Name, Version: p.Version, Dir: dir})
	}
	return parts, done, nil
}
