package cli

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/ui"
	"github.com/inorbithr/ahto/src/upgrade"
)

// upgradeResult is what `ahto upgrade` reports.
type upgradeResult struct {
	Current  string `json:"current"`
	Latest   string `json:"latest,omitempty"`
	Path     string `json:"path"`
	Upgraded bool   `json:"upgraded"`
	Version  string `json:"version,omitempty"`
	Note     string `json:"note,omitempty"`
}

// UpgradeCommand returns the "upgrade" command (alias "update"): replace this binary with
// the newest release, checked against the release's SHA256SUMS. Same steps as
// scripts/get.sh, on the binary that runs.
func UpgradeCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "upgrade",
		Aliases:  []string{"update"},
		Usage:    "replace this ahto with the newest release",
		Category: "Look after ahto",
		Description: "Downloads ahto-<os>-<arch> of the newest GitHub release, checks it against the release's\n" +
			"SHA256SUMS, runs it once, then moves it over this binary. A gateway that is running keeps\n" +
			"its file until it is restarted. It never uses sudo. A build from source is left alone\n" +
			"unless --force is given; update it with `git pull && mise run build`. A binary that Homebrew\n" +
			"or apt installed is left alone too (it says `brew upgrade ahto` or `sudo apt upgrade ahto`);\n" +
			"--force replaces it anyway.",
		Flags: []ucli.Flag{
			&ucli.BoolFlag{Name: "check", Usage: "only say whether a newer release exists"},
			&ucli.StringFlag{Name: "version", Usage: "install this release, such as v0.1.2, also an older one"},
			&ucli.StringFlag{Name: "from", Usage: "a release URL or directory instead of GitHub, as scripts/get.sh --from", Sources: ucli.EnvVars("AHTO_DOWNLOAD_URL")},
			&ucli.BoolFlag{Name: "force", Usage: "replace a build from source or a package-managed binary, or reinstall the same release"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			exe, err := upgrade.Executable()
			if err != nil {
				return err
			}
			client, done := upgradeClient(cmd)
			// A panic or a cancel that skips the end of this function still ends the live line.
			ended := errUpgradeCut
			defer func() { done(ended) }()
			r, err := runUpgrade(ctx, client, upgrade.DpkgInfo, cmd.Root().Version, exe, runtime.GOOS, runtime.GOARCH,
				cmd.String("version"), cmd.String("from"), cmd.Bool("check"), cmd.Bool("force"))
			ended = err
			if err != nil {
				return err
			}
			if out := fancyOut(cmd); out != nil {
				printUpgrade(out, r)
				return nil
			}
			t := table{Header: []string{"CURRENT", "LATEST", "UPGRADED", "PATH", "NOTE"}}
			t.Rows = append(t.Rows, []string{r.Current, r.Latest, fmt.Sprint(r.Upgraded), r.Path, r.Note})
			return printRecords(cmd, []upgradeResult{r}, r, t)
		},
	}
}

// errUpgradeCut is what ends the steps when the run did not come back (a panic).
var errUpgradeCut = errors.New("upgrade cut short")

// upgradeClient is the release client of the command. On a terminal that takes colour its
// steps (download with a byte bar, verify, unpack, check, replace) show on stderr through
// the one Tracker; anywhere else Report stays nil and stderr says nothing, as before.
// done ends the steps: pass it the error of the run.
func upgradeClient(cmd *ucli.Command) (upgrade.Client, func(error)) {
	r := ui.For(cmd.Root().ErrWriter)
	if r.Mode() != ui.Fancy || cmd.String("output") != "text" { // -o json keeps stderr as it was
		return upgrade.Client{}, func(error) {}
	}
	t := r.Track()
	t.Intro = "upgrading"
	c := upgrade.Client{Report: func(phase string, done, total int64) {
		e := ui.Event{Scope: "ahto", Phase: phase, Done: done, Total: total}
		if phase == "download" {
			e.Unit = ui.UnitBytes
		}
		t.Report(e)
	}}
	return c, func(err error) {
		if err != nil {
			t.CloseWith("fail")
			return
		}
		t.Close()
	}
}

// printUpgrade is the text answer on a terminal: one summary line in place of the table.
func printUpgrade(r *ui.Renderer, res upgradeResult) {
	cur, latest, version, path, note := ui.Clean(res.Current), ui.Clean(res.Latest), ui.Clean(res.Version), ui.Clean(res.Path), ui.Clean(res.Note)
	status, head := "warn", "ahto "+cur
	if latest != "" && latest != cur { // --check: which release is the newest
		head += " (latest " + latest + ")"
	}
	head += ": " + note
	switch {
	case res.Upgraded:
		status, head = "ok", "upgraded "+cur+" to "+version
	case res.Note == "up to date":
		status = "ok"
	}
	r.Summary(status, head)
	r.Styled(ui.Muted, "  "+path)
	if res.Upgraded {
		r.Styled(ui.Muted, "  "+note)
	}
}

// runUpgrade decides and installs. want is --version, from is --from.
// dpkgInfo is where dpkg's file lists are read from; tests point it elsewhere.
func runUpgrade(ctx context.Context, c upgrade.Client, dpkgInfo, current, exe, goos, goarch, want, from string, check, force bool) (upgradeResult, error) {
	r := upgradeResult{Current: current, Path: exe}
	name := upgrade.Asset(goos, goarch)
	if want != "" && !strings.HasPrefix(want, "v") {
		want = "v" + want
	}
	if want != "" && !upgrade.IsRelease(want) {
		return r, fmt.Errorf("--version %s is not a release version, such as v0.1.2", want)
	}
	if from == "" {
		if want == "" {
			lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			rel, err := c.Latest(lctx)
			cancel()
			if err != nil {
				return r, err
			}
			if !rel.Has(name) {
				return r, fmt.Errorf("release %s has no build for %s/%s", rel.Tag, goos, goarch)
			}
			want = rel.Tag
		}
		from = upgrade.Downloads + "/" + want
	}
	r.Latest = want
	source := !upgrade.IsRelease(current)
	pkg, managed := upgrade.PackageManaged(exe, dpkgInfo)
	switch {
	case check:
		switch {
		case want == "":
			r.Note = "--check compares with GitHub's newest release; --from has no version to compare"
		case managed:
			r.Note = "a package manager owns this binary: update it with `" + pkg + "`"
		case source:
			r.Note = "a build from source: update it with `git pull && mise run build`, or ahto upgrade --force"
		case upgrade.Newer(current, want):
			r.Note = "a newer release exists: run ahto upgrade"
		default:
			r.Note = "up to date"
		}
		return r, nil
	case managed && !force:
		return r, fmt.Errorf("a package manager owns %s; update it with `%s`, or replace it anyway with --force", exe, pkg)
	case source && !force:
		return r, fmt.Errorf("this ahto (%s) is a build from source; update it with `git pull && mise run build`, or replace it with release %s with --force",
			current, orNewest(want))
	case want != "" && want == current && !force:
		r.Note = "up to date"
		return r, nil
	}
	got, err := c.Install(ctx, from, name, exe, want)
	if err != nil {
		return r, err
	}
	r.Upgraded, r.Version = true, got
	r.Note = "installed " + got + "; restart a running `ahto serve` to use it"
	return r, nil
}

func orNewest(v string) string {
	if v == "" {
		return "from --from"
	}
	return v
}
