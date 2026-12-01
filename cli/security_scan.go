package cli

import (
	"bufio"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/secscan"
)

// securityScanCommand is "security scan": secscan's rules over files on this machine,
// with every dismissed match shown and why, for a check of what is about to be published
// or already is (scripts/public-safety.sh). It reads no lake.
func securityScanCommand() *ucli.Command {
	return &ucli.Command{
		Name: "scan", Usage: "check files for secrets, and with --public for what a public page must not show",
		ArgsUsage: "<path...>",
		Description: "Each finding is HIT, a problem, or ok?, dismissed with its reason (a placeholder, low entropy, a documentation " +
			"address, an example domain, an address already masked); a secret shows only its first characters. Exits 1 on a HIT. " +
			"Text prints one line per finding: \"HIT check: file:line excerpt\" or \"ok? check: file:line excerpt (dismissed: reason)\".",
		Flags: []ucli.Flag{
			outputFlag(),
			&ucli.BoolFlag{Name: "public", Usage: "also home paths, IPv4 addresses, email addresses and the docs' private markers"},
			&ucli.StringFlag{Name: "patterns", Sources: ucli.EnvVars(EnvPrefix + "PUBLIC_SAFETY_PATTERNS"),
				Usage: "a file of \"label<TAB>regular expression\" lines, strings that must never appear; a match is a HIT shown by its label alone"},
		},
		Action: securityScan,
	}
}

// scanFinding is one line of security scan.
type scanFinding struct {
	Verdict string `json:"verdict"`
	Check   string `json:"check"`
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Excerpt string `json:"excerpt,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// The verdicts of security scan: a problem, and a likely false positive kept in sight.
const (
	verdictHit       = "HIT"
	verdictDismissed = "ok?"
)

func securityScan(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() == 0 {
		return fmt.Errorf("security scan: name a file or a directory")
	}
	patterns, err := readPatterns(cmd.String("patterns"))
	if err != nil {
		return err
	}
	var out []scanFinding
	seen := map[scanFinding]bool{}
	add := func(f scanFinding) {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	scanFile := func(p string, data []byte) {
		if secscan.Binary(data) {
			return
		}
		cs := secscan.Candidates(p, data)
		if cmd.Bool("public") {
			cs = append(cs, secscan.Public(data)...)
		}
		for _, c := range cs {
			f := scanFinding{Verdict: verdictHit, Check: c.Check, Path: p, Line: c.Line, Excerpt: c.Excerpt, Reason: c.Dismissed}
			if c.Dismissed != "" {
				f.Verdict = verdictDismissed
			}
			add(f)
		}
		for _, pt := range patterns {
			for _, m := range pt.re.FindAllIndex(data, -1) {
				add(scanFinding{Verdict: verdictHit, Check: pt.label, Path: p, Line: 1 + strings.Count(string(data[:m[0]]), "\n")})
			}
		}
	}
	for _, root := range cmd.Args().Slice() {
		if err := scanPath(ctx, root, scanFile); err != nil {
			return err
		}
	}
	if err := printScan(cmd, out); err != nil {
		return err
	}
	hits := 0
	for _, f := range out {
		if f.Verdict == verdictHit {
			hits++
		}
	}
	if hits > 0 {
		return ucli.Exit(fmt.Sprintf("ahto security scan: %d HIT", hits), 1)
	}
	return nil
}

// scanPath calls f with each file under root, or root itself when it is a file, skipping
// .git. A directory is read through an os.Root, so a symlink cannot lead the walk outside it.
func scanPath(ctx context.Context, root string, f func(p string, data []byte)) error {
	st, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		data, err := os.ReadFile(root)
		if err == nil {
			f(root, data)
		}
		return err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	fsys := r.FS()
	return fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == ".git":
			return fs.SkipDir
		case d.IsDir():
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err == nil {
			f(filepath.Join(root, filepath.FromSlash(p)), data)
		}
		return err
	})
}

// printScan prints the findings: text as one line each, the others as records. In text
// the same dismissal repeated in a file (a bundle's 127.0.0.1 a hundred times) is one line,
// at its first place, with how many more there are; every HIT keeps its own line.
func printScan(cmd *ucli.Command, out []scanFinding) error {
	if cmd.String("output") == "text" {
		more := map[scanFinding]int{}
		first := func(f scanFinding) scanFinding { f.Line = 0; return f }
		for _, f := range out {
			if f.Verdict == verdictDismissed {
				more[first(f)]++
			}
		}
		w := bufio.NewWriter(cmd.Writer)
		for _, f := range out {
			n, folded := more[first(f)]
			if f.Verdict == verdictDismissed && folded && n == 0 {
				continue // folded into its first line
			}
			_, _ = fmt.Fprintf(w, "%s %s: %s:%d", f.Verdict, f.Check, f.Path, f.Line)
			if f.Excerpt != "" {
				_, _ = fmt.Fprintf(w, " %s", f.Excerpt)
			}
			if f.Reason != "" {
				_, _ = fmt.Fprintf(w, " (dismissed: %s)", f.Reason)
			}
			if f.Verdict == verdictDismissed {
				if n > 1 {
					_, _ = fmt.Fprintf(w, " and %d more in this file", n-1)
				}
				more[first(f)] = 0
			}
			_, _ = fmt.Fprintln(w)
		}
		return w.Flush()
	}
	t := newTable(len(out), "VERDICT", "CHECK", "PATH", "LINE", "EXCERPT", "REASON")
	for _, f := range out {
		t.Add(f.Verdict, f.Check, f.Path, strconv.Itoa(f.Line), f.Excerpt, f.Reason)
	}
	return printRecords(cmd, out, nil, t)
}

// scanPattern is one line of a --patterns file.
type scanPattern struct {
	label string
	re    *regexp.Regexp
}

// readPatterns reads a --patterns file: "label<TAB>regular expression" lines; blank
// lines and lines that start with # are skipped. An empty path is no patterns.
func readPatterns(path string) ([]scanPattern, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("security scan: --patterns: %w", err)
	}
	var ps []scanPattern
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		label, expr, ok := strings.Cut(line, "\t")
		if !ok || label == "" || expr == "" {
			return nil, fmt.Errorf("security scan: --patterns line %d: want a label, a tab and a regular expression", i+1)
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			// The error quotes the expression, which may be private: name the line only.
			return nil, fmt.Errorf("security scan: --patterns line %d (%s): not a regular expression", i+1, label)
		}
		ps = append(ps, scanPattern{label, re})
	}
	return ps, nil
}
