package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/buildinfo"
	"github.com/inorbithr/ahto/src/ui"
	"github.com/inorbithr/ahto/src/upgrade"
)

// envDownloadURL is the environment variable that stands for --from.
const envDownloadURL = "AHTO_DOWNLOAD_URL"

// upgradeResult is what `ahto upgrade` reports.
type upgradeResult struct {
	Current  string `json:"current"`
	Latest   string `json:"latest,omitempty"`
	Path     string `json:"path"`
	Upgraded bool   `json:"upgraded"`
	Version  string `json:"version,omitempty"`
	// BinarySHA256 is the sum of the program put in place, from the release's signed statement.
	BinarySHA256 string `json:"binary_sha256,omitempty"`
	Note         string `json:"note,omitempty"`
}

// The upgrade command is built here (UpgradeCommand is in every cli command set), so this binary says it has the capability.
func init() { buildinfo.Declare("upgrade") }

// UpgradeCommand returns the "upgrade" command (alias "update"): replace this binary with
// the newest release, checked against the release's SHA256SUMS. Same steps as
// scripts/get.sh, on the binary that runs.
func UpgradeCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "upgrade",
		Aliases:  []string{"update"},
		Usage:    "replace this ahto with the newest release",
		Category: "Look after ahto",
		Description: "Downloads ahto-<os>-<arch> of the newest GitHub release and checks the release's signed\n" +
			"statement (RELEASE.txt: key, tag, channel, date), then SHA256SUMS, then the archive and the\n" +
			"unpacked binary, runs it once, keeps this binary as ahto.previous (--rollback puts it back)\n" +
			"and moves the new one over it. A release older than this ahto is refused without\n" +
			"--allow-downgrade; one without a signed statement is not installed. A gateway that is running keeps\n" +
			"its file until it is restarted. It never uses sudo. A build from source is left alone\n" +
			"unless --force is given; update it with `git pull && mise run build`. A binary that Homebrew\n" +
			"or apt installed is left alone too (it says `brew upgrade ahto` or `sudo apt upgrade ahto`);\n" +
			"--force replaces it anyway.",
		Flags: []ucli.Flag{
			&ucli.BoolFlag{Name: "check", Usage: "only say whether a newer release exists"},
			&ucli.StringFlag{Name: "version", Usage: "install this release, such as v0.1.2, also an older one"},
			&ucli.StringFlag{Name: "from", Usage: "a release URL or directory instead of GitHub, as scripts/get.sh --from", Sources: ucli.EnvVars(envDownloadURL)},
			&ucli.BoolFlag{Name: "force", Usage: "replace a build from source or a package-managed binary, or reinstall the same release"},
			&ucli.BoolFlag{Name: "allow-downgrade", Usage: "install a release older than this one (still checked against its signed statement)"},
			&ucli.BoolFlag{Name: "rollback", Usage: "put the previous binary back, after its kept signed statement checks out"},
			&ucli.BoolFlag{Name: "verify-only", Usage: "check the release's signed statement and files (with --from, every archive present) and install nothing"},
			&ucli.StringFlag{Name: "verify-with", Usage: "an ahto you already trust: it runs --verify-only on the release files first. It is a second opinion on one fetch, and the install then fetches again; it does not prove the two fetches were the same files (the install checks its own against the signed statement)"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			exe, err := upgrade.Executable()
			if err != nil {
				return err
			}
			client, done := upgradeClient(cmd)
			if client.Trust, err = releaseTrust(); err != nil {
				return err
			}
			// A panic or a cancel that skips the end of this function still ends the live line.
			ended := errUpgradeCut
			defer func() { done(ended) }()
			from := cmd.String("from")
			if cmd.Bool("rollback") && from == os.Getenv(envDownloadURL) {
				from = "" // a rollback reads no release; the environment's location is not an argument to refuse
			}
			r, err := runUpgrade(ctx, client, upgrade.DpkgInfo, cmd.Root().Version, exe, runtime.GOOS, runtime.GOARCH, upgradeOpts{
				Want: cmd.String("version"), From: from, VerifyWith: cmd.String("verify-with"),
				Check: cmd.Bool("check"), Force: cmd.Bool("force"), AllowDowngrade: cmd.Bool("allow-downgrade"),
				Rollback: cmd.Bool("rollback"), VerifyOnly: cmd.Bool("verify-only"),
			})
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

// upgradeOpts are the flags of `ahto upgrade` that decide what runUpgrade does.
type upgradeOpts struct {
	Want, From, VerifyWith       string
	Check, Force, AllowDowngrade bool
	Rollback, VerifyOnly         bool
}

// runUpgrade decides and installs. dpkgInfo is where dpkg's file lists are read from; tests
// point it elsewhere. The release is checked against c.Trust before anything on disk changes.
func runUpgrade(ctx context.Context, c upgrade.Client, dpkgInfo, current, exe, goos, goarch string, o upgradeOpts) (upgradeResult, error) {
	r := upgradeResult{Current: current, Path: exe}
	name := upgrade.Asset(goos, goarch)
	want, from := o.Want, o.From
	if want != "" && !strings.HasPrefix(want, "v") {
		want = "v" + want
	}
	if want != "" && !upgrade.IsTag(want) {
		return r, fmt.Errorf("--version %s is not a release version, such as v0.1.2", want)
	}
	c.Current, c.AllowDowngrade = current, o.AllowDowngrade
	if o.Rollback {
		// A rollback writes the binary, so it never runs together with a flag that says
		// "read only", "just look" or "this other release".
		for flag, given := range map[string]bool{"--verify-only": o.VerifyOnly, "--check": o.Check, "--version": o.Want != "", "--from": o.From != "", "--verify-with": o.VerifyWith != ""} {
			if given {
				return r, fmt.Errorf("--rollback cannot be combined with %s: a rollback puts the kept binary back and nothing else", flag)
			}
		}
		return rollback(c, dpkgInfo, r, exe, goos, goarch, o)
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
			c.Newest = true
		}
		from = upgrade.Downloads + "/" + want
	}
	r.Latest = want
	source := !upgrade.IsTag(current)
	pkg, managed := upgrade.PackageManaged(exe, dpkgInfo)
	switch {
	case o.VerifyOnly:
		return verifyOnly(ctx, c, r, from, want, name, o)
	case o.Check:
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
	case managed && !o.Force:
		return r, fmt.Errorf("a package manager owns %s; update it with `%s`, or replace it anyway with --force", exe, pkg)
	case source && !o.Force:
		return r, fmt.Errorf("this ahto (%s) is a build from source; update it with `git pull && mise run build`, or replace it with release %s with --force",
			current, orNewest(want))
	case want != "" && want == current && !o.Force:
		r.Note = "up to date"
		return r, nil
	}
	if o.VerifyWith != "" {
		if err := verifyWith(ctx, o.VerifyWith, from, want); err != nil {
			return r, err
		}
	}
	got, err := c.Install(ctx, from, name, exe, want)
	var notRecorded *upgrade.NotRecordedError
	if err != nil && !errors.As(err, &notRecorded) {
		return r, err
	}
	r.Upgraded, r.Version, r.BinarySHA256 = true, got.Version, got.SHA256
	r.Note = "installed " + got.Version + "; previous kept as " + filepath.Base(exe) + upgrade.PreviousSuffix + " (ahto upgrade --rollback); restart a running `ahto serve` to use it (ahto service restart once a service is installed)"
	if notRecorded != nil {
		r.Note += "; WARNING: " + notRecorded.Error()
	}
	return r, nil
}

// rollback is `ahto upgrade --rollback`: the kept previous binary, after its statement checks out.
func rollback(c upgrade.Client, dpkgInfo string, r upgradeResult, exe, goos, goarch string, o upgradeOpts) (upgradeResult, error) {
	if pkg, managed := upgrade.PackageManaged(exe, dpkgInfo); managed && !o.Force {
		return r, fmt.Errorf("a package manager owns %s; update it with `%s`, or replace it anyway with --force", exe, pkg)
	}
	got, err := c.Trust.Rollback(exe, goos, goarch)
	if err != nil {
		return r, err
	}
	r.Upgraded, r.Version, r.BinarySHA256 = true, got.Version, got.SHA256
	r.Note = "rolled back from " + r.Current + " to " + got.Version + "; restart a running `ahto serve` to use it"
	return r, nil
}

// verifyOnly is `ahto upgrade --verify-only`: check the release files, install nothing.
func verifyOnly(ctx context.Context, c upgrade.Client, r upgradeResult, from, want, name string, o upgradeOpts) (upgradeResult, error) {
	var names []string
	if o.From == "" {
		names = []string{name}
	}
	s, err := c.Verify(ctx, from, want, names)
	if err != nil {
		return r, err
	}
	r.Latest = s.Tag
	r.Note = "verified " + s.Tag + " (" + s.Channel + " channel, issued " + s.IssuedAt.Format("2006-01-02") + "); nothing was installed"
	return r, nil
}

// verifyWith has another ahto, one the person already trusts, check the release files first
// (`<ahto> upgrade --verify-only --from <from>`), as get.sh --verify-with does.
func verifyWith(ctx context.Context, ahto, from, want string) error {
	args := []string{"upgrade", "--verify-only", "--from", from}
	if want != "" {
		args = append(args, "--version", want)
	}
	// ahto-scan: reviewed ahto is the binary the person named with --verify-with as the one they trust; the arguments are constants and the release location they gave
	out, err := exec.CommandContext(ctx, ahto, args...).CombinedOutput() //nolint:gosec // the ahto the person named with --verify-with
	if err != nil {
		return fmt.Errorf("%s did not verify the release: %w: %s", ahto, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func orNewest(v string) string {
	if v == "" {
		return "from --from"
	}
	return v
}
