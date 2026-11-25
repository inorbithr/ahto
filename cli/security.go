package cli

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/0x19/ahto/src/advisory"
	"github.com/0x19/ahto/src/lake"
	"github.com/0x19/ahto/src/query"
)

// SecurityCommand returns the "security" command group: the advisory tables of the lake
// (atlas/rfc/0009), the same data and filters as the SecurityService.
func SecurityCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "security",
		Usage: "vulnerability advisories (OSV, CISA KEV, FIRST EPSS) kept in the lake",
		Commands: []*ucli.Command{
			{
				Name: "sync", Usage: "download the feeds and replace the advisory tables in one lake run",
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
					&ucli.StringFlag{Name: "severity", Usage: "this severity and above: " + strings.Join(query.Severities, ", ")},
					&ucli.BoolFlag{Name: "kev", Usage: "only CVEs in CISA's Known Exploited Vulnerabilities catalog"},
					&ucli.FloatFlag{Name: "epss", Usage: "only an EPSS score of at least this, 0 to 1"},
					&ucli.BoolFlag{Name: "withdrawn", Usage: "also withdrawn advisories"},
					&ucli.StringFlag{Name: "order", Usage: "relevance, modified, published, score or epss"},
					&ucli.IntFlag{Name: "limit", Value: 50, Usage: "at most this many"},
				},
				Action: securitySearch,
			},
			{
				Name: "show", Usage: "one advisory by its id or an alias, with ranges, references, KEV and the lake commits it names",
				ArgsUsage: "<id>", Flags: []ucli.Flag{outputFlag()}, Action: securityShow,
			},
			{
				Name: "sources", Usage: "the feeds of the last sync and how each went",
				Flags: []ucli.Flag{outputFlag()}, Action: securitySources,
			},
		},
	}
}

func securitySync(ctx context.Context, cmd *ucli.Command) error {
	feeds, err := advisory.Select(cmd.Args().Slice())
	if err != nil {
		return err
	}
	l, err := openLake(ctx, lake.Write)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	status := newStatusWriter(cmd.Root().ErrWriter)
	rep, err := advisory.Sync(ctx, l, advisory.Options{Feeds: feeds, Offline: cmd.Bool("offline"), Progress: func(p advisory.Progress) {
		switch {
		case p.Phase == "done":
			line := fmt.Sprintf("%-14s %-9s %d records", p.Feed, p.Status, p.Records)
			if p.Error != "" {
				line += ": " + p.Error
			}
			status.println(line)
		default:
			status.status(fmt.Sprintf("%-14s %s %d", p.Feed, p.Phase, p.Records))
		}
	}})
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
		EPSSMin: cmd.Float("epss"), IncludeWithdrawn: cmd.Bool("withdrawn"), Order: cmd.String("order"), Limit: int(cmd.Int("limit"))}
	return withEngine(ctx, func(_ *lake.Lake, e *query.Engine) error {
		page, err := e.SearchAdvisories(ctx, s)
		if err != nil {
			return err
		}
		t := table{header: []string{"ID", "SEVERITY", "SCORE", "EPSS", "KEV", "MODIFIED", "PACKAGES", "SUMMARY"}}
		for _, a := range page.Advisories {
			t.rows = append(t.rows, []string{a.ID, a.Severity, optNum(a.Score, 1), optNum(a.EPSS, 3), yes(a.KEV),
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
	return withEngine(ctx, func(_ *lake.Lake, e *query.Engine) error {
		d, err := e.Advisory(ctx, cmd.Args().First())
		if errors.Is(err, query.ErrNotInLake) {
			return fmt.Errorf("no advisory %q in the lake; run ahto security sync first if it is new", cmd.Args().First())
		}
		if err != nil {
			return err
		}
		t := table{header: []string{"FIELD", "VALUE"}}
		add := func(k, v string) {
			if v != "" {
				t.rows = append(t.rows, []string{k, v})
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
	return withEngine(ctx, func(_ *lake.Lake, e *query.Engine) error {
		rows, err := e.AdvisorySources(ctx)
		if err != nil {
			return err
		}
		t := table{header: []string{"FEED", "STATUS", "RECORDS", "MB", "TOOK", "CHANGED", "ERROR"}}
		for _, r := range rows {
			msg := ""
			if r.Error != nil {
				msg = *r.Error
			}
			t.rows = append(t.rows, []string{r.Name, r.Status, strconv.FormatInt(r.Records, 10),
				strconv.FormatFloat(float64(r.Bytes)/1e6, 'f', 1, 64), duration(time.Duration(r.Duration) * time.Microsecond),
				day(r.Changed), msg})
		}
		return printRecords(cmd, rows, nil, t)
	})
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
