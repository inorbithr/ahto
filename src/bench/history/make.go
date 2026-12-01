package history

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/lake/lakedir"
)

// Pin is a repository at the commit its tasks are asked at, and how many tasks to pick.
type Pin struct {
	Repo, ID, Commit string
	Share            int      // tasks per family, but security_fix
	Security         int      // security_fix tasks; 0 asks none
	Floor            int      // commits a file needs to be asked about; 0 is 4
	Families         []string // the families to pick; nil is all
	// Lenient takes fewer tasks than asked when a family has too few clear answers, even
	// none, instead of failing: a repository someone benches at run time is what it is.
	Lenient bool
}

// pins are golang/go and the demo's four repositories, each at the head the lake had
// mirrored on 2026-11-30. golang/go is the only one whose messages name CVEs.
var pins = []Pin{
	{Repo: "golang/go", ID: "01a217a5-615d-7d04-9eac-3a9039aa5243", Commit: "c58fec1c4493db6bff4e0196a9676bd5dadce2ca", Share: 4, Security: 12, Floor: 15},
	{Repo: "golang/example", ID: "01a20db1-69b9-7328-9fc7-0c1ca1730d48", Commit: "7f05d217867b2af52b0a28c6d1c91df97e1b5b39", Share: 2},
	{Repo: "unpackdev/solgo", ID: "01a20d99-c535-725d-b736-7cd07316fd6c", Commit: "b65433229109d6bbdfe1a92d2935ed58915852af", Share: 2},
	{Repo: "peerdns/peerd", ID: "01a20e04-2d63-759d-a99b-4290e5dd7470", Commit: "dc788603dbe302abd8b158f6e0073c662d2a045b", Share: 2},
	{Repo: "0x19/goesl", ID: "01a20cf4-92ef-7d71-a60e-1ee07157dc33", Commit: "48992ef4fdb1e4ba3cf53f8fcc0c3fc7c5df9573", Share: 2},
}

// crossPairs are the repositories whose people overlap, for the cross_repo family: golang/go
// with its examples, and two of the demo's. More than two names work the same way.
var crossPairs = [][]string{{"golang/go", "golang/example"}, {"unpackdev/solgo", "peerdns/peerd"}}

// DefaultSeed is the seed of every pick unless one is given.
const DefaultSeed = 20261130

func cmdMake(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("make", flag.ContinueOnError)
	lake := fs.String("lake", lakedir.Default(), "the lake")
	seed := fs.Uint64("seed", DefaultSeed, "the seed of every pick")
	out := fs.String("out", "", "write the tasks here (default stdout)")
	cross := fs.Bool("cross", false, "pick only the cross_repo tasks (cross.json), of the pairs whose mirrors the lake holds")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var all []Task
	if *cross {
		for _, names := range crossPairs {
			ps, ok := pinsOf(names)
			if !ok || !hasMirrors(*lake, ps) {
				_, _ = fmt.Fprintf(os.Stderr, "%s: skipped, a mirror is not in the lake\n", strings.Join(names, "+"))
				continue
			}
			ts, err := MakeCross(ctx, *lake, ps)
			if err != nil {
				return fmt.Errorf("%s: %w", strings.Join(names, "+"), err)
			}
			all = append(all, ts...)
			_, _ = fmt.Fprintf(os.Stderr, "%s: %d tasks\n", strings.Join(names, "+"), len(ts))
		}
	}
	for _, p := range pins {
		if *cross {
			break
		}
		ts, err := MakeTasks(ctx, *lake, p, *seed)
		if err != nil {
			return fmt.Errorf("%s: %w", p.Repo, err)
		}
		all = append(all, ts...)
		_, _ = fmt.Fprintf(os.Stderr, "%s: %d tasks\n", p.Repo, len(ts))
	}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if *out == "" {
		_, err = stdout.Write(b)
		return err
	}
	return os.WriteFile(*out, b, 0o644) //nolint:gosec // the task list is checked in and read by everyone
}

// PickedFamilies are the families MakeTasks picks from any repository: all but lookup, whose
// questions are hand-picked (lookup.json), and cross_repo, which needs several (MakeCross).
var PickedFamilies = slices.DeleteFunc(slices.Clone(Families), func(f string) bool { return f == Lookup || f == Cross })

func pinsOf(names []string) ([]Pin, bool) {
	var ps []Pin
	for _, n := range names {
		i := slices.IndexFunc(pins, func(p Pin) bool { return p.Repo == n })
		if i < 0 {
			return nil, false
		}
		ps = append(ps, pins[i])
	}
	return ps, true
}

func hasMirrors(lake string, ps []Pin) bool {
	for _, p := range ps {
		if _, err := os.Stat(mirrorOf(lake, Task{RepoID: p.ID}).dir); err != nil {
			return false
		}
	}
	return true
}

// MakeCross picks the cross_repo tasks of two or more repositories, each at its pin, with
// plain git: who is the top author the repositories share, and how many people they share.
// A pair with fewer than two shared people, or a tie at the top, gives no task, because a
// question with one candidate or two winners grades nothing.
func MakeCross(ctx context.Context, lake string, ps []Pin) ([]Task, error) {
	if len(ps) < 2 {
		return nil, errors.New("a cross_repo question needs two repositories")
	}
	var ats []RepoAt
	var shorts []string
	for _, p := range ps {
		m := mirror{dir: mirrorOf(lake, Task{RepoID: p.ID}).dir, commit: p.Commit}
		out, err := m.git(ctx, "log", "-1", "--format=%cI", p.Commit)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.Repo, err)
		}
		_, none := m.git(ctx, "cat-file", "-e", p.Commit+":.mailmap")
		ats = append(ats, RepoAt{Repo: p.Repo, RepoID: p.ID, Commit: p.Commit, Date: strings.TrimSpace(string(out)), NoMailmap: none != nil})
		shorts = append(shorts, path.Base(p.Repo))
	}
	var ts []Task
	for n, kind := range CrossKinds {
		t := Task{
			ID: fmt.Sprintf("%s-%s-%02d", Cross, strings.Join(shorts, "-"), n+1), Family: Cross, Kind: kind,
			Repo: ats[0].Repo, RepoID: ats[0].RepoID, Commit: ats[0].Commit, Date: ats[0].Date, NoMailmap: ats[0].NoMailmap, With: ats[1:],
		}
		tr, err := crossTruth(ctx, lake, t)
		if errors.Is(err, ErrNoTruth) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if (kind == SharedPeople && tr.Count < 2) || (kind == SharedTop && tr.Count <= tr.Next) {
			continue
		}
		ts = append(ts, t)
	}
	return ts, nil
}

// maker picks one repository's tasks.
type maker struct {
	m      mirror
	p      Pin
	date   string
	rng    *rand.Rand
	counts map[string]int // commits per file present at the pin
	files  []string       // those files with enough commits, sorted
}

// MakeTasks picks one repository's tasks from its mirror in the lake, with plain git: the
// same seed and pin pick the same tasks.
func MakeTasks(ctx context.Context, lake string, p Pin, seed uint64) ([]Task, error) {
	mk := &maker{m: mirror{dir: mirrorOf(lake, Task{RepoID: p.ID}).dir, commit: p.Commit}, p: p}
	h := fnv.New64a()
	_, _ = h.Write([]byte(p.Repo))
	mk.rng = rand.New(rand.NewPCG(seed, h.Sum64())) //nolint:gosec // a seeded, repeatable pick, not a secret
	out, err := mk.m.git(ctx, "log", "-1", "--format=%cI", p.Commit)
	if err != nil {
		return nil, err
	}
	mk.date = strings.TrimSpace(string(out))
	if err := mk.loadFiles(ctx); err != nil {
		return nil, err
	}
	var ts []Task
	pickers := map[string]func(context.Context) ([]Task, error){
		Ownership: mk.ownership, BlastRadius: mk.blastRadius, Regression: mk.regression,
		SecurityFix: mk.securityFix, HotSpot: mk.hotSpot,
	}
	for _, fam := range PickedFamilies {
		if p.Families != nil && !contains(p.Families, fam) {
			continue
		}
		got, err := pickers[fam](ctx)
		if err != nil {
			return nil, err
		}
		ts = append(ts, got...)
	}
	return ts, nil
}

func (mk *maker) task(family string, n int) Task {
	short := path.Base(mk.p.Repo) // golang/go is go; a local repository is its folder
	return Task{
		ID: fmt.Sprintf("%s-%s-%02d", family, short, n), Family: family,
		Repo: mk.p.Repo, RepoID: mk.p.ID, Commit: mk.p.Commit, Date: mk.date,
	}
}

// skipped are paths no question is asked about: vendored and test data.
var skipped = regexp.MustCompile(`(^|/)(vendor|testdata|third_party)/`)

// generated are data files no line of which a person wrote, so no regression is asked in
// them: JSON, lock and sum files, and test fixtures.
var generated = regexp.MustCompile(`\.(json|sum|lock)$|(^|/)data/tests/`)

func (mk *maker) loadFiles(ctx context.Context) error {
	out, err := mk.m.git(ctx, "ls-tree", "-r", "--name-only", mk.p.Commit)
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for _, f := range lines(out) {
		present[f] = true
	}
	if out, err = mk.m.git(ctx, "log", "--no-merges", "--name-only", "--format=", mk.p.Commit); err != nil {
		return err
	}
	mk.counts = map[string]int{}
	for _, f := range lines(out) {
		if present[f] && !skipped.MatchString(f) {
			mk.counts[f]++
		}
	}
	floor := mk.p.Floor
	if floor == 0 {
		floor = 4
	}
	for f, n := range mk.counts {
		if n >= floor {
			mk.files = append(mk.files, f)
		}
	}
	sort.Strings(mk.files)
	return nil
}

// shuffled is the candidate files in this repository's seeded order.
func (mk *maker) shuffled() []string {
	fs := append([]string(nil), mk.files...)
	mk.rng.Shuffle(len(fs), func(i, j int) { fs[i], fs[j] = fs[j], fs[i] })
	return fs
}

// tries bounds the candidates looked at per family, so a repository with few clear
// answers fails loudly instead of scanning its whole history.
const tries = 400

func (mk *maker) ownership(ctx context.Context) ([]Task, error) {
	var ts []Task
	for i, f := range mk.shuffled() {
		if len(ts) == mk.p.Share || i == tries {
			break
		}
		kind := ByCommits
		if len(ts)%2 == 1 {
			kind = ByLines
		}
		tr, err := mk.m.ownership(ctx, f, kind)
		if err != nil || tr.Count <= tr.Next || tr.Count < 3 {
			continue // a tie, or too little to tell
		}
		t := mk.task(Ownership, len(ts)+1)
		t.Kind, t.Path = kind, f
		ts = append(ts, t)
	}
	return ts, mk.enough(Ownership, len(ts), mk.p.Share)
}

func (mk *maker) blastRadius(ctx context.Context) ([]Task, error) {
	var ts []Task
	for i, f := range mk.shuffled() {
		if len(ts) == mk.p.Share || i == tries {
			break
		}
		tr, err := mk.m.blastRadius(ctx, f)
		if err != nil || len(tr.Accept) != 1 || tr.Count < 3 || tr.Count <= tr.Next {
			continue
		}
		t := mk.task(BlastRadius, len(ts)+1)
		t.Path = f
		ts = append(ts, t)
	}
	return ts, mk.enough(BlastRadius, len(ts), mk.p.Share)
}

// regression picks a line that is unique in its file, was added by one commit that is not
// the file's first, was never removed or added again, and that blame also gives, so git
// log -S and git blame agree on the answer.
func (mk *maker) regression(ctx context.Context) ([]Task, error) {
	var ts []Task
	used := map[string]bool{}
	for i, f := range mk.shuffled() {
		if len(ts) == mk.p.Share || i == tries {
			break
		}
		if generated.MatchString(f) {
			continue
		}
		renamed, err := mk.m.git(ctx, "log", "--follow", "--diff-filter=R", "--format=%H", mk.p.Commit, "--", f)
		if err != nil || len(lines(renamed)) > 0 {
			continue
		}
		added, err := mk.m.git(ctx, "log", "--diff-filter=A", "--format=%H", mk.p.Commit, "--", f)
		if err != nil || len(lines(added)) != 1 {
			continue
		}
		text, answer, ok := mk.pickLine(ctx, f, lines(added)[0])
		if !ok || used[answer] {
			continue
		}
		used[answer] = true // one commit that added many files would make several tasks one
		t := mk.task(Regression, len(ts)+1)
		t.Path, t.Text = f, text
		ts = append(ts, t)
	}
	return ts, mk.enough(Regression, len(ts), mk.p.Share)
}

func (mk *maker) pickLine(ctx context.Context, path, first string) (text, answer string, ok bool) {
	blob, err := mk.m.git(ctx, "show", mk.p.Commit+":"+path)
	if err != nil {
		return "", "", false
	}
	all := strings.Split(string(blob), "\n")
	order := mk.rng.Perm(len(all))
	for n, i := range order {
		if n == 40 {
			break
		}
		s := strings.TrimSpace(all[i])
		if len(s) < 30 || len(s) > 100 || strings.Count(string(blob), s) != 1 || !isPrintable(s) {
			continue
		}
		tr, err := mk.m.regression(ctx, path, s)
		if err != nil || tr.Count != 1 || tr.Accept[0] == first {
			continue
		}
		bl, err := mk.m.git(ctx, "blame", "--porcelain", "-L", fmt.Sprintf("%d,%d", i+1, i+1), mk.p.Commit, "--", path)
		if err != nil || !strings.HasPrefix(string(bl), tr.Accept[0]) {
			continue
		}
		return s, tr.Accept[0], true
	}
	return "", "", false
}

func isPrintable(s string) bool {
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return true
}

var cveID = regexp.MustCompile(`CVE-\d{4}-\d{4,7}`)

func (mk *maker) securityFix(ctx context.Context) ([]Task, error) {
	if mk.p.Security == 0 {
		return nil, nil
	}
	out, err := mk.m.git(ctx, "log", "-E", "--grep=CVE-[0-9]{4}-[0-9]+", "--format=%B", mk.p.Commit)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var ids []string
	for _, id := range cveID.FindAllString(string(out), -1) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	mk.rng.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	var ts []Task
	for _, id := range ids {
		if len(ts) == mk.p.Security {
			break
		}
		if tr, err := mk.m.securityFix(ctx, id); err != nil || tr.Count == 0 {
			continue
		}
		t := mk.task(SecurityFix, len(ts)+1)
		t.Text = id
		ts = append(ts, t)
	}
	return ts, mk.enough(SecurityFix, len(ts), mk.p.Security)
}

// hotSpot picks calendar windows, inside the last ten years of the repository's history,
// with at least five commits and one file ahead of the rest: months first, then quarters
// and years for a repository too quiet to have enough busy months, then weeks for one whose
// history is a single burst.
func (mk *maker) hotSpot(ctx context.Context) ([]Task, error) {
	out, err := mk.m.git(ctx, "log", "--no-merges", "--format=%cI", mk.p.Commit)
	if err != nil {
		return nil, err
	}
	pinned, err := time.Parse(time.RFC3339, mk.date)
	if err != nil {
		return nil, err
	}
	var dates []time.Time
	for _, s := range lines(out) {
		if at, err := time.Parse(time.RFC3339, s); err == nil && !at.Before(pinned.AddDate(-10, 0, 0)) {
			dates = append(dates, at.UTC())
		}
	}
	var ts []Task
	used := map[string]bool{}
	// A span is months, or a week when zero.
	end := func(w time.Time, span int) time.Time {
		if span == 0 {
			return w.AddDate(0, 0, 7)
		}
		return w.AddDate(0, span, 0)
	}
	for _, span := range []int{1, 3, 12, 0} {
		counts := map[time.Time]int{}
		for _, at := range dates {
			if span == 0 {
				day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
				counts[day.AddDate(0, 0, -((int(day.Weekday())+6)%7))]++ // the Monday
				continue
			}
			m := (int(at.Month()) - 1) / span * span
			counts[time.Date(at.Year(), time.Month(m+1), 1, 0, 0, 0, 0, time.UTC)]++
		}
		var cands []time.Time
		for w, n := range counts {
			if n >= 5 && !end(w, span).After(pinned) {
				cands = append(cands, w)
			}
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].Before(cands[j]) })
		mk.rng.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
		for _, start := range cands {
			if len(ts) == mk.p.Share {
				return ts, nil
			}
			since, until := start.Format(time.RFC3339), end(start, span).Format(time.RFC3339)
			tr, err := mk.m.hotSpot(ctx, since, until)
			if err != nil || len(tr.Accept) != 1 || tr.Count < 2 || tr.Count <= tr.Next || used[tr.Accept[0]] {
				continue
			}
			used[tr.Accept[0]] = true // two windows with the same answer would test one thing twice
			t := mk.task(HotSpot, len(ts)+1)
			t.Since, t.Until = since, until
			ts = append(ts, t)
		}
	}
	return ts, mk.enough(HotSpot, len(ts), mk.p.Share)
}

func (mk *maker) enough(family string, got, want int) error {
	if got < want && !mk.p.Lenient {
		return fmt.Errorf("%s: found %d of %d tasks", family, got, want)
	}
	return nil
}
