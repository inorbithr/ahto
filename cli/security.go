package cli

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/ui"
)

// SecurityCommand returns the "security" command group: the advisory tables of the lake
// (atlas/rfc/0009), the same data and filters as the SecurityService.
func SecurityCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "security",
		Usage:       "check repositories against vulnerability advisories",
		Description: "The OSV, CISA KEV and FIRST EPSS feeds are kept in the lake.",
		Category:    "Ask the lake",
		Commands: []*ucli.Command{
			{
				Name: "sync", Usage: "download the feeds and replace the advisory tables",
				ArgsUsage: "[feed...]",
				Description: "With no feed, the defaults; \"all\" for every feed. An OSV feed may be named by its ecosystem (Go). " +
					"Known feeds: " + strings.Join(advisory.Names(), ", "),
				Flags:  []ucli.Flag{&ucli.BoolFlag{Name: "offline", Usage: "read only the copies kept from the last sync"}},
				Action: securitySync,
			},
			{
				Name: "search", Usage: "search the advisories", ArgsUsage: "[words or an id]",
				Flags: []ucli.Flag{
					outputFlag(),
					&ucli.StringFlag{Name: "ecosystem", Usage: "only this ecosystem, such as Go, crates.io or Linux"},
					&ucli.StringFlag{Name: "package", Usage: "only advisories that name this package"},
					&ucli.StringFlag{Name: "severity", Usage: "this severity and above: " + strings.Join(advisory.Severities(), ", ")},
					&ucli.BoolFlag{Name: "kev", Usage: "only CVEs in CISA's Known Exploited Vulnerabilities catalog"},
					&ucli.FloatFlag{Name: "epss", Usage: "only an EPSS score of at least this, 0 to 1"},
					&ucli.BoolFlag{Name: "withdrawn", Usage: "also withdrawn advisories"},
					&ucli.StringFlag{Name: "order", Usage: "relevance, modified, published, score or epss"},
					&ucli.IntFlag{Name: "limit", Value: 50, Usage: "at most this many"},
				},
				Action: securitySearch,
			},
			{
				Name: "show", Usage: "show one advisory by its id or an alias", Description: "With its ranges, references, KEV entry and the lake commits it names.",
				ArgsUsage: "<id>", Flags: []ucli.Flag{outputFlag()}, Action: securityShow,
			},
			{
				Name: "sources", Usage: "show the feeds of the last sync and how each went",
				Flags: []ucli.Flag{outputFlag()}, Action: securitySources,
			},
			{
				Name: "posture", Usage: "show a repository's safety status at a commit", Description: "The status, the findings by severity, the packages and the manifests.",
				Flags: []ucli.Flag{repoFlag(), atFlag(), outputFlag()}, Action: securityPosture,
			},
			{
				Name: "deps", Usage: "list the packages a repository pins at a commit", Description: "From its manifests and lockfiles.", ArgsUsage: "[words]",
				Flags: []ucli.Flag{repoFlag(), atFlag(), outputFlag(),
					&ucli.BoolFlag{Name: "direct", Usage: "only packages a manifest names itself"},
					&ucli.BoolFlag{Name: "vulnerable", Usage: "only packages with a finding"},
				},
				Action: securityDeps,
			},
			{
				Name: "findings", Usage: "list what puts a repository at risk at a commit", Description: "Riskiest first: advisories by its packages and commits, secrets, dangerous calls and sensitive files in its code.", ArgsUsage: "[words]",
				Flags: []ucli.Flag{repoFlag(), atFlag(), outputFlag(),
					&ucli.StringFlag{Name: "severity", Usage: "this severity and above: " + strings.Join(advisory.Severities(), ", ")},
					&ucli.BoolFlag{Name: "kev", Usage: "only CVEs in CISA's Known Exploited Vulnerabilities catalog"},
					&ucli.BoolFlag{Name: "fixable", Usage: "only findings with a known fix: a fixed version or a fixed commit"},
					&ucli.BoolFlag{Name: "aside", Usage: "list the findings set aside (in tests, examples, generator folders or vendored code) instead of the others (a high or critical call set aside with a reason is in the default list too)"},
					&ucli.StringSliceFlag{Name: "kind", Usage: "only this kind of finding: " + strings.Join(query.Kinds, ", ") + "; repeat for more"},
					&ucli.BoolFlag{Name: "stream", Usage: "print each finding as it is found, the advisories' then the code scan's; json prints one per line"},
				},
				Action: securityFindings,
			},
			securityScanCommand(),
		},
	}
}

func securitySync(ctx context.Context, cmd *ucli.Command) error {
	feeds, err := advisory.Select(cmd.Args().Slice())
	if err != nil {
		return err
	}
	out := ui.For(cmd.Root().ErrWriter)
	cfg, _ := config.FromContext[Settings](ctx)
	o, err := advisory.Download(ctx, cfg.Lake.FeedDir(), advisory.Options{Feeds: feeds, Offline: cmd.Bool("offline"), Progress: func(p advisory.Progress) {
		switch p.Phase {
		case "done":
			line := fmt.Sprintf("%-14s %-9s %d records", p.Feed, p.Status, p.Records)
			if p.Error != "" {
				line += ": " + p.Error
			}
			out.Result(p.Status, line)
		default:
			out.Status(fmt.Sprintf("%-14s %s %d", p.Feed, p.Phase, p.Records))
		}
	}})
	out.Status("")
	if err != nil {
		return err
	}
	l, err := openLake(ctx, lake.Write)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	rep, err := advisory.Sync(ctx, l, o)
	out.Status("")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, "%d advisories (%d duplicates, %d skipped), manifest %d\n",
		rep.Advisories, rep.Duplicates, rep.Skipped, rep.Seq)
	return err
}

func securitySearch(ctx context.Context, cmd *ucli.Command) error {
	s := query.AdvisorySearch{Query: strings.Join(cmd.Args().Slice(), " "), Ecosystem: cmd.String("ecosystem"),
		Package: cmd.String("package"), SeverityMin: cmd.String("severity"), KEVOnly: cmd.Bool("kev"),
		EPSSMin: cmd.Float("epss"), IncludeWithdrawn: cmd.Bool("withdrawn"), Order: cmd.String("order"), Limit: cmd.Int("limit")}
	return withEngine(ctx, func(_ []*lake.Lake, e *query.Engine) error {
		page, err := e.SearchAdvisories(ctx, s)
		if err != nil {
			return err
		}
		t := table{Header: []string{"ID", "SEVERITY", "SCORE", "EPSS", "KEV", "MODIFIED", "PACKAGES", "SUMMARY"}}
		for _, a := range page.Advisories {
			t.Rows = append(t.Rows, []string{a.ID, a.Severity, optNum(a.Score, 1), optNum(a.EPSS, 3), yes(a.KEV),
				day(a.ModifiedTS), clip(strings.Join(a.Packages, " "), 40), clip(a.Summary, 70)})
		}
		if err := printRecords(cmd, page.Advisories, page, t); err != nil {
			return err
		}
		if cmd.String("output") == "text" {
			_, err = fmt.Fprintf(cmd.Root().ErrWriter, "%d of %d, %d in KEV\n", len(page.Advisories), page.Total, page.KEV)
		}
		return err
	})
}

func securityShow(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New("security show needs one advisory id, for example: ahto security show CVE-2026-31431")
	}
	return withEngine(ctx, func(_ []*lake.Lake, e *query.Engine) error {
		d, err := e.Advisory(ctx, cmd.Args().First())
		if errors.Is(err, query.ErrNotInLake) {
			return fmt.Errorf("no advisory %q in the lake; run ahto security sync first if it is new", cmd.Args().First())
		}
		if err != nil {
			return err
		}
		t := table{Header: []string{"FIELD", "VALUE"}}
		add := func(k, v string) {
			if v != "" {
				t.Rows = append(t.Rows, []string{k, v})
			}
		}
		add("id", d.ID)
		add("aliases", strings.Join(d.Aliases, " "))
		add("summary", d.Summary)
		add("severity", d.Severity+" "+optNum(d.Score, 1)+" "+d.Vector)
		add("epss", optNum(d.EPSS, 4))
		add("modified", day(d.ModifiedTS))
		add("ecosystems", strings.Join(d.Ecosystems, " "))
		add("cwes", strings.Join(d.CWEs, " "))
		if k := d.KEVEntry; k != nil {
			add("kev", k.DateAdded+", due "+k.DueDate+": "+k.RequiredAct)
		}
		for _, a := range d.Affected {
			for _, r := range a.Ranges {
				var ev []string
				for _, x := range r.Events {
					ev = append(ev, x.Kind+" "+x.Value)
				}
				add("affected", strings.TrimSpace(a.Ecosystem+" "+a.Package+" "+r.Type+" "+r.Repo)+": "+strings.Join(ev, ", "))
			}
		}
		for _, r := range d.References {
			add("reference", r.Type+" "+r.URL)
		}
		for _, c := range d.Commits {
			add("in lake", c.Role+" "+c.Commit+" in "+c.Repo)
		}
		return printRecords(cmd, []query.AdvisoryDetail{d}, d, t)
	})
}

func securitySources(ctx context.Context, cmd *ucli.Command) error {
	return withEngine(ctx, func(_ []*lake.Lake, e *query.Engine) error {
		rows, err := e.AdvisorySources(ctx)
		if err != nil {
			return err
		}
		t := table{Header: []string{"FEED", "STATUS", "RECORDS", "MB", "TOOK", "CHANGED", "ERROR"}}
		for _, r := range rows {
			msg := ""
			if r.Error != nil {
				msg = *r.Error
			}
			t.Rows = append(t.Rows, []string{r.Name, r.Status, strconv.FormatInt(r.Records, 10),
				strconv.FormatFloat(float64(r.Bytes)/1e6, 'f', 1, 64), ui.Duration(time.Duration(r.Duration) * time.Microsecond),
				day(r.Changed), msg})
		}
		return printRecords(cmd, rows, nil, t)
	})
}

// atFlag is --at on the commands that read one commit.
func atFlag() ucli.Flag {
	return &ucli.StringFlag{Name: "at", Usage: "HEAD, a ref of the last snapshot or a commit or tag id; default as for files"}
}

// scanFunc scans the analysed commit's files for code signals (query.ScanCode), giving
// each finding to emit, when not nil, as it is found.
type scanFunc func(emit func(query.Finding) error) (*query.CodeScan, error)

// analyse opens --repo and reads its packages and findings at --at; f may also scan the
// commit's files with scan.
func analyse(ctx context.Context, cmd *ucli.Command, f func(*scope, *query.Analysis, scanFunc) error) error {
	s, err := openScope(ctx, cmd)
	if err != nil {
		return err
	}
	defer s.close()
	commit, err := s.at(ctx, cmd.String("at"), "commit")
	if err != nil {
		return err
	}
	read := func(oid git.OID) ([]byte, error) { return s.blob(ctx, string(oid)) }
	a, err := s.repo.Analyse(ctx, commit, func(oid git.OID, most int64) ([]byte, error) { return s.blobUpTo(ctx, oid, most) })
	if err != nil {
		return err
	}
	return f(s, a, func(emit func(query.Finding) error) (*query.CodeScan, error) {
		return s.repo.ScanCode(ctx, commit, read, emit)
	})
}

type postureDoc struct {
	Repo        string                 `json:"repo"`
	Commit      string                 `json:"commit"`
	Grade       string                 `json:"grade"`
	Status      string                 `json:"status"`       // looks_safe, needs_attention or not_checked, as GetPosture says
	StatusCheck string                 `json:"status_check"` // the check that sets it: vulns, code, maintenance, ownership or feeds
	Checks      []query.PostureCheck   `json:"checks"`
	Reason      string                 `json:"grade_reason"`
	Findings    int                    `json:"findings"`
	Development int                    `json:"development"` // findings of development-only packages, counted apart, not in findings
	DevBy       map[string]int         `json:"development_by_severity"`
	BySeverity  map[string]int         `json:"by_severity"`
	ByKind      map[string]int         `json:"by_kind"`
	KEV         int                    `json:"kev"`
	Fixable     int                    `json:"fixable"`
	Packages    int                    `json:"packages"`
	Direct      int                    `json:"direct"`
	Manifests   []query.ManifestStatus `json:"manifests"`
	Truncated   bool                   `json:"manifests_truncated"`
	Exposure    []query.Exposure       `json:"exposure"`
	Code        *query.CodeScan        `json:"code"`
	VEX         query.VEXReport        `json:"vex"`
	Aside       int                    `json:"aside"`           // findings set aside for any reason, not counted
	AsideBy     map[string]int         `json:"aside_by_reason"` // the same, by Finding.aside (tests, examples, tooling, vendored, suppressed_in_code, reviewed)
	NotGraded   map[string]int         `json:"not_graded"`      // findings a VEX record keeps out of the grade, by status
}

func securityPosture(ctx context.Context, cmd *ucli.Command) error {
	return analyse(ctx, cmd, func(s *scope, a *query.Analysis, scan scanFunc) error {
		cs, err := scan(nil)
		if err != nil {
			return err
		}
		a = a.WithCode(cs)
		d := postureDoc{Repo: s.repo.Row.DisplayName, Commit: string(a.Commit), Findings: len(a.Findings), Code: cs,
			BySeverity: map[string]int{}, ByKind: map[string]int{}, Packages: len(a.Packages), Manifests: a.Manifests, Truncated: a.Truncated,
			Exposure: a.Exposure, VEX: a.VEX, NotGraded: map[string]int{}}
		rows, err := s.engine.AdvisorySources(ctx)
		if err != nil {
			return err
		}
		fs, at := query.FeedStateOf(rows, s.lakes[0].Settings().Security.FeedMaxAge, time.Now())
		up, err := s.repo.Upkeep(ctx, a.Commit, "", time.Now().UTC().Truncate(time.Minute))
		var upkeep *query.Upkeep
		if err == nil {
			upkeep = &up
		} else {
			fmt.Fprintf(os.Stderr, "ahto: upkeep not read, maintenance and ownership are not checked: %v\n", err)
		}
		// The gateway's rule, the same function GetPosture answers with.
		pst := query.PostureOf(a, query.PostureFacts{Feeds: fs, FeedsAt: at, FailedFeeds: query.FailedFeeds(rows), FeedCount: len(rows),
			Upkeep: upkeep, Now: time.Now()})
		d.Grade, d.Reason, d.Status, d.StatusCheck, d.Checks = pst.Grade, pst.Reason, string(pst.Status), pst.Driver, pst.Checks
		for _, sev := range advisory.Severities() {
			d.BySeverity[sev] = 0
		}
		for _, k := range query.Kinds {
			d.ByKind[k] = 0
		}
		d.AsideBy = query.AsideByReason(a.Findings) // the gateway's helper, so the split is the same
		for _, n := range d.AsideBy {
			d.Aside += n
		}
		d.DevBy = query.DevelopmentBySeverity(a.Findings) // the gateway's helper too
		for _, sev := range advisory.Severities() {
			d.Development += d.DevBy[sev]
			d.DevBy[sev] += 0
		}
		for _, f := range a.Findings {
			if f.Aside != "" { // set aside: not counted, as in the gateway's posture
				d.Findings--
				continue
			}
			if f.VEX != nil && !f.VEX.Lapsed {
				d.NotGraded[f.VEX.Status]++
			}
			if f.Development { // counted apart
				d.Findings--
				continue
			}
			d.BySeverity[f.Severity]++
			if f.KEV {
				d.KEV++
			}
			if f.Fixable() {
				d.Fixable++
			}
			d.ByKind[f.Kind]++
		}
		for _, p := range a.Packages {
			if p.Direct {
				d.Direct++
			}
		}
		t := table{Header: []string{"FIELD", "VALUE"}}
		add := func(k, v string) { t.Rows = append(t.Rows, []string{k, v}) }
		add("repo", d.Repo)
		add("commit", d.Commit)
		add("status", query.PostureStatus(d.Status).Text()+": "+d.statusLine())
		for _, c := range d.Checks {
			add("check "+c.Key, c.Name+" "+string(c.Level)+": "+c.Answer)
		}
		if d.Aside > 0 {
			var by []string
			for _, r := range slices.Sorted(maps.Keys(d.AsideBy)) {
				by = append(by, r+" "+strconv.Itoa(d.AsideBy[r]))
			}
			add("set aside", strconv.Itoa(d.Aside)+" not counted ("+strings.Join(by, ", ")+"; findings --aside)")
		}
		var sev []string
		for _, s := range advisory.Severities() {
			sev = append(sev, s+" "+strconv.Itoa(d.BySeverity[s]))
		}
		add("findings", strconv.Itoa(d.Findings)+" ("+strings.Join(sev, ", ")+"), kev "+strconv.Itoa(d.KEV)+
			", fixable "+strconv.Itoa(d.Fixable))
		if d.Development > 0 {
			var dev []string
			for _, s := range advisory.Severities() {
				dev = append(dev, s+" "+strconv.Itoa(d.DevBy[s]))
			}
			add("development tools", strconv.Itoa(d.Development)+" more, counted apart ("+strings.Join(dev, ", ")+")")
		}
		var kinds []string
		for _, k := range query.Kinds {
			kinds = append(kinds, k+" "+strconv.Itoa(d.ByKind[k]))
		}
		add("kinds", strings.Join(kinds, ", "))
		if d.VEX.Source != "" {
			add("vex", fmt.Sprintf("%s: %d not affected, %d accepted (with evidence), listed, not counted", d.VEX.Source,
				d.NotGraded[query.VEXNotAffected], d.NotGraded[query.VEXAccepted]))
			if d.VEX.Error != "" {
				add("vex", "refused: "+d.VEX.Error)
			}
		}
		for _, w := range d.VEX.Warnings {
			add("vex", "warning: "+w)
		}
		add("packages", strconv.Itoa(d.Packages)+", direct "+strconv.Itoa(d.Direct))
		code := strconv.Itoa(cs.Files) + " files read (" + strconv.FormatInt(cs.Bytes, 10) + " bytes), " + strconv.Itoa(cs.Skipped) + " skipped"
		if cs.Truncated {
			code += ", stopped at a bound: more not read"
		}
		add("code", code)
		for _, c := range cs.Counted {
			add("counted", fmt.Sprintf("%s %d (documented %d, in tests %d)", c.RuleID, c.Count, c.Documented, c.InTests))
		}
		for _, m := range a.Manifests {
			v := m.Ecosystem + " " + m.Path + ": " + strconv.Itoa(m.Dependencies) + " packages"
			if m.Error != "" {
				v += ", " + m.Error
			}
			add("manifest", v)
		}
		if a.Truncated {
			add("manifest", "more not read")
		}
		for _, e := range a.Exposure {
			add("exposure", e.Ecosystem+": "+strconv.FormatInt(e.Advisories, 10)+" advisories for "+
				strconv.FormatInt(e.Packages, 10)+" packages, kev "+strconv.FormatInt(e.KEV, 10))
		}
		return printRecords(cmd, []postureDoc{d}, d, t)
	})
}

func securityDeps(ctx context.Context, cmd *ucli.Command) error {
	words := cmd.Args().Slice()
	return analyse(ctx, cmd, func(_ *scope, a *query.Analysis, _ scanFunc) error {
		var rows []*query.Package
		t := table{Header: []string{"ECOSYSTEM", "NAME", "VERSION", "DIRECT", "FINDINGS", "WORST", "KEV", "PATHS"}}
		for _, p := range a.Packages {
			if (cmd.Bool("direct") && !p.Direct) || (cmd.Bool("vulnerable") && p.Findings == 0) || !query.HasWords(p.Name, words) {
				continue
			}
			rows = append(rows, p)
			t.Rows = append(t.Rows, []string{p.Ecosystem, p.Name, p.Version, yes(p.Direct), packageFindings(p), p.Worst, yes(p.KEV),
				clip(strings.Join(p.Paths, " "), 50)})
		}
		return printRecords(cmd, rows, rows, t)
	})
}

// packageFindings is a package's number of findings, empty for none, and why none counts.
func packageFindings(p *query.Package) string {
	switch {
	case p.Findings == 0:
		return ""
	case p.Aside != "": // set only when every finding of it is set aside
		return fmt.Sprintf("%d (%s, not counted)", p.Findings, p.Aside)
	case p.DevelopmentFindings == p.Findings:
		return fmt.Sprintf("%d (development tools)", p.Findings)
	case p.DevelopmentFindings > 0:
		return fmt.Sprintf("%d (%d in development tools)", p.Findings, p.DevelopmentFindings)
	}
	return strconv.FormatInt(p.Findings, 10)
}

func securityFindings(ctx context.Context, cmd *ucli.Command) error {
	ff := query.FindingFilter{SeverityMin: cmd.String("severity"), KEVOnly: cmd.Bool("kev"), FixableOnly: cmd.Bool("fixable"), Aside: cmd.Bool("aside"),
		Kinds: cmd.StringSlice("kind"), Query: strings.Join(cmd.Args().Slice(), " ")}
	if err := query.CheckKinds(ff.Kinds); err != nil {
		return fmt.Errorf("--kind: %w", err)
	}
	if ff.SeverityMin != "" && !slices.Contains(advisory.Severities(), ff.SeverityMin) {
		return fmt.Errorf("--severity %q is not one of %s", ff.SeverityMin, strings.Join(advisory.Severities(), ", "))
	}
	return analyse(ctx, cmd, func(_ *scope, a *query.Analysis, scan scanFunc) error {
		if cmd.Bool("stream") {
			return streamFindings(cmd, a, scan, ff)
		}
		if query.WantsCode(ff.Kinds) {
			cs, err := scan(nil)
			if err != nil {
				return err
			}
			a = a.WithCode(cs)
		}
		var rows []query.Finding
		t := table{Header: findingHeader}
		for _, f := range a.Findings {
			if !ff.Keep(&f) || !ff.KeepKind(&f) {
				continue
			}
			rows = append(rows, f)
			t.Rows = append(t.Rows, findingRow(&f))
		}
		return printRecords(cmd, rows, rows, t)
	})
}

// findingHeader and findingRow are a finding as a table row: an advisory's id, package and
// versions; a code signal's rule, path:line and CWE.
var findingHeader = []string{"ID", "SEVERITY", "EPSS", "KEV", "WHERE", "VERSION/CWE", "FIXED", "DIRECT", "SUMMARY"}

func findingRow(f *query.Finding) []string {
	id, where, version, fixed, summary := f.ID, f.Ecosystem+" "+f.Package, f.Version, f.Fixed, f.Summary
	switch f.Kind {
	case query.KindCommit: // the range's commits, short
		where, version, fixed = strings.TrimSpace(f.Ecosystem+" "+f.Package), "since "+short(f.Introduced), ""
		if len(f.FixedCommits) > 0 {
			fixed = short(f.FixedCommits[0])
		}
	case query.KindSecret, query.KindDangerous, query.KindSensitive:
		id, where, version, summary = f.RuleID, f.Path, f.CWE, f.Title
		if f.Line > 0 {
			where += ":" + strconv.Itoa(f.Line)
		}
	}
	if f.Aside != "" && f.ShownAside() { // listed in the default list, not counted: say why in the row
		summary = "[" + f.Aside + ": " + f.AsideReason + ", not counted] " + summary
	}
	if f.InDevelopment() {
		summary = "[development tools] " + summary
	}
	if v := f.VEX; v != nil { // listed, not counted: say why in the row
		summary = notGraded(v) + " " + summary
	}
	return []string{id, f.Severity, optNum(f.EPSS, 3), yes(f.KEV), where, version, fixed, yes(f.Direct), clip(summary, 60)}
}

// statusLine says what drives the status: the check at the worst level and its answer, or
// the grade's reason when no check ran.
func (d postureDoc) statusLine() string {
	for _, c := range d.Checks {
		if c.Key == d.StatusCheck {
			if c.Key == query.CheckFindings || c.Key == query.CheckFeeds {
				return c.Name + ": " + c.Answer + "; " + d.Reason
			}
			line := c.Name + ": " + c.Answer + " (" + c.Why + ")"
			if d.Grade == "unknown" { // the feeds' state matters as much: say how to fix it
				line += "; " + d.Reason
			}
			return line
		}
	}
	return d.Reason
}

// notGraded says in a few words that a record keeps a finding out of the count.
func notGraded(v *query.VEXStatus) string {
	if v.Lapsed {
		return "[accepted, lapsed: fix known, counted]"
	}
	return "[" + v.Status + ": " + v.Justification + ", not counted]"
}

// streamFindings prints each finding as it is found, as StreamFindings sends them: the
// advisories' first, then the code scan's. json and jsonl print one finding per line;
// text prints unaligned rows, then what the scan read.
func streamFindings(cmd *ucli.Command, a *query.Analysis, scan scanFunc, ff query.FindingFilter) error {
	w := cmd.Root().Writer
	format := cmd.String("output")
	enc, cw := json.NewEncoder(w), csv.NewWriter(w)
	n, accepted, dev := 0, 0, 0 // accepted and dev: shown beside the list, not in n
	out := func(f query.Finding) error {
		if !ff.Keep(&f) || !ff.KeepKind(&f) {
			return nil
		}
		if !ff.Aside && f.Aside == query.AsideAcceptedByProject {
			accepted++
		} else if f.InDevelopment() {
			dev++
		} else {
			n++
		}
		switch format {
		case "json", "jsonl":
			return enc.Encode(f)
		case "csv":
			_ = cw.Write(findingRow(&f))
			cw.Flush()
			return cw.Error()
		}
		row := findingRow(&f)
		for i, c := range row {
			if c == "" {
				row[i] = "-"
			}
		}
		_, err := fmt.Fprintln(w, strings.Join(row, "  "))
		return err
	}
	switch format {
	case "csv":
		_ = cw.Write(findingHeader)
	case "text":
		_, _ = fmt.Fprintln(w, strings.Join(findingHeader, "  "))
	}
	for _, f := range a.Findings {
		if err := out(f); err != nil {
			return err
		}
	}
	if !query.WantsCode(ff.Kinds) {
		cw.Flush()
		return cw.Error()
	}
	cs, err := scan(out)
	if err != nil {
		return err
	}
	cw.Flush()
	if format == "text" {
		more := ""
		if cs.Truncated {
			more = ", stopped at a bound: more not read"
		}
		own := ""
		if accepted > 0 {
			own = fmt.Sprintf(" (and %d accepted by the project's own list, listed, not counted)", accepted)
		}
		if dev > 0 {
			own += fmt.Sprintf(" (and %d in development tools, listed, counted apart)", dev)
		}
		_, err = fmt.Fprintf(w, "%d findings%s; code: %d files read, %d skipped%s\n", n, own, cs.Files, cs.Skipped, more)
	}
	return err
}

func optNum(v *float64, prec int) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', prec, 64)
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return ""
}

// day is a time in microseconds since 1970 as a UTC date.
func day(us int64) string {
	if us == 0 {
		return ""
	}
	return time.UnixMicro(us).UTC().Format("2006-01-02")
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
