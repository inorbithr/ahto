// Package main writes THIRD_PARTY_LICENSES.txt, the licence texts of the third-party parts
// inside one built ahto program (atlas/rfc/0054, atlas/prd/0011).
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"golang.org/x/mod/module"
)

// part is one third-party part of the program.
type part struct {
	Name, Version string
	Dir           string   // where its licence files are
	Packages      []string // directories of its linked packages, inside Dir
	Note          string   // one line printed above the texts
}

// text is one licence or notice file, named relative to its part.
type text struct{ name, body string }

var (
	// licence files by name: LICENSE, LICENCE.md, COPYING, NOTICE.txt, LICENSE-MIT, Go-LICENSE, ...
	licenceName = regexp.MustCompile(`(?i)^((licen[cs]e|copying|copyright|notice|unlicense|patents)([-._].*)?|.+-licen[cs]e(\.(txt|md))?)$`)
	// names that only add to a licence and cannot stand in for one.
	noticeName = regexp.MustCompile(`(?i)^(notice|patents)([-._].*)?$`)
	// directories that hold one licence file per licence (REUSE, gonum).
	licenceDirs = []string{"LICENSES", "THIRD_PARTY_LICENSES"}
	sourceExts  = []string{".go", ".sh", ".png", ".json", ".yml", ".yaml", ".license"}
)

// texts reads the licence and notice files of a part: those in its root and in every directory
// between the root and a linked package. A part whose root holds no licence is an error.
func texts(p part) ([]text, error) {
	dirs := map[string]bool{".": true}
	for _, pkg := range p.Packages {
		rel, err := filepath.Rel(p.Dir, pkg)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("%s %s: package directory %s is outside %s", p.Name, p.Version, pkg, p.Dir)
		}
		for ; rel != "."; rel = filepath.Dir(rel) {
			dirs[rel] = true
		}
	}
	var out []text
	licensed := false
	add := func(rel string, licence bool) error {
		b, err := os.ReadFile(filepath.Join(p.Dir, rel))
		if err != nil {
			return err
		}
		body := strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n"))
		if body == "" {
			return nil
		}
		if licence {
			licensed = true
		}
		out = append(out, text{filepath.ToSlash(rel), body})
		return nil
	}
	for dir := range dirs {
		entries, err := os.ReadDir(filepath.Join(p.Dir, dir))
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", p.Name, p.Version, err)
		}
		for _, e := range entries {
			switch {
			case e.IsDir() && slices.Contains(licenceDirs, e.Name()):
				err = filepath.WalkDir(filepath.Join(p.Dir, dir, e.Name()), func(path string, d fs.DirEntry, err error) error {
					if err != nil || d.IsDir() {
						return err
					}
					rel, err := filepath.Rel(p.Dir, path)
					if err != nil {
						return err
					}
					return add(rel, dir == "." && e.Name() == "LICENSES")
				})
			case e.Type().IsRegular() && licenceName.MatchString(e.Name()) && !slices.Contains(sourceExts, strings.ToLower(filepath.Ext(e.Name()))):
				err = add(filepath.Join(dir, e.Name()), dir == "." && !noticeName.MatchString(e.Name()))
			}
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", p.Name, p.Version, err)
			}
		}
	}
	if !licensed {
		return nil, fmt.Errorf("%s %s: no licence text in %s", p.Name, p.Version, p.Dir)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

// kinds names the licences the texts are, as far as their wording tells. It is a label for the
// reader; the texts themselves follow it.
func kinds(ts []text) []string {
	var found []string
	for _, t := range ts {
		if noticeName.MatchString(filepath.Base(t.name)) {
			continue
		}
		s := strings.Join(strings.Fields(t.body), " ")
		has := func(x string) bool { return strings.Contains(s, x) }
		for _, k := range []struct {
			name string
			is   bool
		}{
			{"MPL-2.0", has("Mozilla Public License") && has("2.0") && has("1. Definitions")},
			{"Apache-2.0", has("Apache License") && has("Version 2.0")},
			{"MIT", has("Permission is hereby granted, free of charge")},
			{"BSD-3-Clause", has("Redistribution and use in source and binary forms") && has("endorse or promote")},
			{"BSD-2-Clause", has("Redistribution and use in source and binary forms") && !has("endorse or promote")},
			{"ISC", has("Permission to use, copy, modify, and") && has("this permission notice appear")},
			{"OFL-1.1", has("SIL OPEN FONT LICENSE")},
			{"Unlicense", has("free and unencumbered software")},
		} {
			if k.is && !slices.Contains(found, k.name) {
				found = append(found, k.name)
			}
		}
	}
	sort.Strings(found)
	return found
}

// sourceURL is where the module proxy serves the source of one version of a module.
func sourceURL(path, version string) (string, error) {
	p, err := module.EscapePath(path)
	if err != nil {
		return "", err
	}
	v, err := module.EscapeVersion(version)
	if err != nil {
		return "", err
	}
	return "https://proxy.golang.org/" + p + "/@v/" + v + ".zip", nil
}

// section is one group of parts in the file.
type section struct {
	title  string
	module bool // Go modules: an MPL one gets the address of its source
	parts  []part
}

// render writes the file: a list of the parts, then each part's texts. Every missing text is
// reported, by the part's name, and nothing is returned.
func render(head string, sections []section) ([]byte, error) {
	var list, body bytes.Buffer
	var missing []error
	const rule = "================================================================================\n"
	for _, s := range sections {
		if len(s.parts) == 0 {
			continue
		}
		sort.Slice(s.parts, func(i, j int) bool { return s.parts[i].Name < s.parts[j].Name })
		fmt.Fprintf(&list, "\n%s (%d)\n\n", s.title, len(s.parts))
		for _, p := range s.parts {
			ts, err := texts(p)
			if err != nil {
				missing = append(missing, err)
				continue
			}
			k := kinds(ts)
			label := strings.Join(k, ", ")
			if label == "" {
				label = "see text"
			}
			fmt.Fprintf(&list, "  %s %s  [%s]\n", p.Name, p.Version, label)
			fmt.Fprintf(&body, "\n%s%s %s\nLicence: %s\n", rule, p.Name, p.Version, label)
			if p.Note != "" {
				fmt.Fprintf(&body, "%s\n", p.Note)
			}
			if s.module && slices.Contains(k, "MPL-2.0") {
				u, err := sourceURL(p.Name, p.Version)
				if err != nil {
					missing = append(missing, fmt.Errorf("%s %s: no source address: %w", p.Name, p.Version, err))
					continue
				}
				fmt.Fprintf(&body, "Source of this version: %s\n", u)
			}
			body.WriteString(rule)
			for _, t := range ts {
				fmt.Fprintf(&body, "\n--- %s ---\n\n%s\n", t.name, t.body)
			}
		}
	}
	if err := errors.Join(missing...); err != nil {
		return nil, err
	}
	return []byte(head + list.String() + body.String()), nil
}
