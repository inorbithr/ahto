// Package outside makes the card of `ahto check outside` (atlas/rfc/0075): it reads a pull
// request as data, gives its texts to the rules of src/outside/rules inside a WASM module
// with no grant, and says where the signs are without one word of the change's own.
//
// Nothing of the change is checked out, built, run or written to disk. What a stranger wrote
// is never printed, and neither is an error that could carry it.
package outside

import (
	"cmp"
	"context"
	"crypto/sha1" //nolint:gosec // git's blob id
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/outside/rules"
)

// Repo is the repository the card reads; the default branch is mainBranch.
const (
	Repo       = "inorbithr/ahto"
	mainBranch = "main"
	moduleLine = "module github.com/inorbithr/ahto"
)

// The limits of a change. Past one of them the card cannot tell; the paths and modes of
// the files listed are judged all the same.
const (
	maxFiles = 200     // files whose texts are read
	maxText  = 1 << 20 // one text
	maxTotal = 8 << 20 // all of them
	maxList  = 3000    // GitHub lists no more
)

// heldForAll is GitHub's setting that makes every outside author's run wait.
const heldForAll = "all_external_contributors"

// The signs the command raises itself, outside the module.
const (
	doorOpen    = "outside-runs-not-held"
	newAccount  = "new-account"
	firstChange = "first-change-here"
	manyThatDay = "many-changes-that-day"
	newerRule   = "newer-rule"
	// A text nobody read because of its size or number stops: the author chose that.
	textOverLimit = "text-over-limit"
)

const (
	youngAccount = 90 * 24 * time.Hour
	manyOpened   = 10
	manyProjects = 5
)

// Level is what the card says. It is only ever raised.
type Level int

// The levels. ExitCode gives each its exit code.
const (
	Clear Level = iota
	LookCloser
	Stop
)

func (l Level) String() string { return [...]string{"clear", "look closer", "stop"}[l] }

// ExitCode is 0 for clear, 3 for look closer and 4 for stop.
func (l Level) ExitCode() int { return [...]int{0, 3, 4}[l] }

// Sign is one rule hit. Where is empty for a sign about the change as a whole.
type Sign struct {
	Level Level
	Rule  string
	Where string
	Line  int
}

// Card is what the command prints.
type Card struct {
	Number int
	// Head is the change's commit and Main the commit the rules come from, "" when not read.
	Head, Main string
	Local      bool
	Level      Level
	Signs      []Sign
	// Unsure are fixed sentences: why the card cannot tell.
	Unsure []string
}

func (c *Card) sign(l Level, rule, where string, line int) {
	c.Level = max(c.Level, l)
	c.Signs = append(c.Signs, Sign{l, rule, where, line})
}

func (c *Card) cannotTell(why string) {
	c.Level = max(c.Level, LookCloser)
	c.Unsure = append(c.Unsure, why)
}

// Write prints the card.
func (c *Card) Write(w io.Writer) error {
	var b strings.Builder
	if c.Local {
		b.WriteString("THE RULES ARE NOT MAIN'S: built from this checkout, for work on the rules only.\n")
	}
	fmt.Fprintf(&b, "ahto check outside %d\n", c.Number)
	if c.Head != "" {
		fmt.Fprintf(&b, "commit %s\n", c.Head)
	}
	if c.Main != "" && !c.Local {
		fmt.Fprintf(&b, "rules from main %s\n", c.Main)
	}
	fmt.Fprintf(&b, "level: %s\n", c.Level)
	signs := slices.Clone(c.Signs)
	slices.SortStableFunc(signs, func(a, b Sign) int { return int(b.Level - a.Level) })
	for _, s := range signs {
		level := "look"
		if s.Level == Stop {
			level = "stop"
		}
		fmt.Fprintf(&b, "%s  %s", level, s.Rule)
		if s.Where != "" {
			fmt.Fprintf(&b, "  %s", s.Where)
		}
		if s.Line > 0 {
			fmt.Fprintf(&b, ":%d", s.Line)
		}
		b.WriteByte('\n')
	}
	for _, u := range c.Unsure {
		fmt.Fprintf(&b, "cannot tell: %s\n", u)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// Options is one run.
type Options struct {
	// Root is the checkout of ahto: main's objects are read from it.
	Root   string
	Number int
	GitHub *forge.Client
	// LocalRules builds the rules from the checkout's files instead of main's commit.
	LocalRules bool
}

var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Check makes the card. It always answers one: what it cannot read is on the card.
func Check(ctx context.Context, o Options) *Card {
	c := &Card{Number: o.Number, Local: o.LocalRules}
	if why := c.check(ctx, o); why != "" {
		c.cannotTell(why)
	}
	return c
}

// check fills the card and returns why it had to stop, "" when it reached the end.
func (c *Card) check(ctx context.Context, o Options) string {
	mod, err := os.ReadFile(filepath.Join(o.Root, "go.mod"))
	if err != nil || !slices.Contains(strings.Split(strings.ReplaceAll(string(mod), "\r\n", "\n"), "\n"), moduleLine) {
		return "this is not a checkout of ahto: run it in one"
	}
	gh := o.GitHub
	pull, err := gh.GetPull(ctx, Repo, o.Number)
	if err != nil || !commitID.MatchString(pull.Head.SHA) || pull.Base.Repo == nil {
		return "GitHub did not give the pull request"
	}
	c.Head = pull.Head.SHA
	main, err := gh.BranchHead(ctx, Repo, mainBranch)
	if err != nil || !commitID.MatchString(main) {
		return "GitHub did not give main's commit"
	}
	c.Main = main

	switch policy, err := gh.OutsideApproval(ctx, Repo); {
	case err != nil:
		c.cannotTell("GitHub did not say whether outside authors' runs wait; it takes a login that may read the repository's settings")
	case policy != heldForAll:
		c.sign(Stop, doorOpen, "", 0)
	}
	if pull.Head.Repo == nil || pull.Head.Repo.ID != pull.Base.Repo.ID {
		c.who(ctx, gh, pull)
	}

	if pull.Base.Ref != mainBranch {
		return "the change does not go into main"
	}
	repo := gitRepo{root: o.Root}
	if !repo.has(ctx, main) {
		return "this checkout does not have main's commit: run `git fetch origin main`, then ask again"
	}
	mainPaths, err := repo.tree(ctx, main)
	if err != nil {
		return "main's list of files could not be read"
	}
	files, over, unsure := c.files(ctx, repo, gh, pull)
	for _, why := range unsure {
		c.cannotTell(why)
	}
	for _, i := range over {
		c.sign(Stop, textOverLimit, where(files[i].Path, i+1, mainPaths), 0)
	}
	answer, why := judge(ctx, repo, o, c.Main, pull.Title, files, mainPaths)
	if why != "" {
		return why
	}
	if unsureText := answer.texts; unsureText != "" {
		c.cannotTell(unsureText + " on the texts: only paths and modes were judged")
	}
	for _, f := range answer.findings {
		if f.Rule == rules.CannotTell {
			c.cannotTell(fmt.Sprintf("the rules could not read the text of file %d to its end", f.File+1))
			continue
		}
		level := LookCloser
		if f.Level == rules.Stop {
			level = Stop
		}
		rule := newerRule
		if i := slices.Index(rules.Names, f.Rule); i >= 0 {
			rule = rules.Names[i]
		}
		c.sign(level, rule, where(files[f.File].Path, f.File+1, mainPaths), f.Line)
	}

	again, err := gh.GetPull(ctx, Repo, o.Number)
	if err != nil || again.Head.SHA != pull.Head.SHA || again.ChangedFiles != pull.ChangedFiles || again.Base.Ref != pull.Base.Ref {
		return "the change moved while the card was made, or could not be read again: ask again"
	}
	return ""
}

var login = regexp.MustCompile(`^[A-Za-z0-9-]+(\[bot\])?$`)

// who reads what GitHub shows to everybody about the account. It can only raise the level.
func (c *Card) who(ctx context.Context, gh *forge.Client, p forge.OutsidePull) {
	const unread = "GitHub did not show the account that opened the change"
	name := p.User.Login
	if !login.MatchString(name) || p.Created.IsZero() {
		c.cannotTell(unread)
		return
	}
	since, err := gh.UserSince(ctx, name)
	if err != nil || since.IsZero() {
		c.cannotTell(unread)
		return
	}
	if p.Created.Sub(since) < youngAccount {
		c.sign(LookCloser, newAccount, "", 0)
	}
	here, _, err := gh.SearchPulls(ctx, "is:pr repo:"+Repo+" author:"+name)
	if err != nil {
		c.cannotTell(unread)
		return
	}
	if here <= 1 {
		c.sign(LookCloser, firstChange, "", 0)
	}
	day, projects, err := gh.SearchPulls(ctx, "is:pr author:"+name+" created:"+p.Created.UTC().Format(time.DateOnly))
	if err != nil {
		c.cannotTell(unread)
		return
	}
	if day >= manyOpened && projects >= manyProjects {
		c.sign(LookCloser, manyThatDay, "", 0)
	}
}

// files lists the changed files and reads their texts: the new ones from GitHub, the old
// ones from the merge base, which is main's past and so in the checkout. What it cannot
// read stays on the list, unread, and unsure says why. over are the files whose texts a
// limit left unread; of those past the number of files only the first.
func (c *Card) files(ctx context.Context, repo gitRepo, gh *forge.Client, pull forge.OutsidePull) (out []rules.File, over []int, unsure []string) {
	doubt := func(why string) {
		if !slices.Contains(unsure, why) {
			unsure = append(unsure, why)
		}
	}
	const (
		mismatch = "the list of files does not match the commit"
		tooLarge = "a text is over 1 MiB, or all of them are over 8 MiB: not every text was read"
	)
	list, err := gh.PullFiles(ctx, Repo, c.Number, maxList)
	if err != nil {
		return nil, nil, []string{"GitHub did not give the list of files"}
	}
	if len(list) != pull.ChangedFiles {
		doubt("GitHub's list of files is not as long as its own count")
	}
	if len(list) > maxFiles {
		doubt(fmt.Sprintf("more than %d files changed: past them only paths and modes were judged", maxFiles))
	}
	out = make([]rules.File, len(list))
	for i, f := range list {
		if !utf8.ValidString(f.Path) || !utf8.ValidString(f.Previous) || f.Path == "" {
			doubt("a path is not readable text")
		}
		out[i] = rules.File{Path: strings.ToValidUTF8(f.Path, "\ufffd"), Previous: strings.ToValidUTF8(f.Previous, "\ufffd"), Status: f.Status, Unread: true}
	}

	var old map[string]entry
	base, err := gh.MergeBase(ctx, Repo, c.Main, c.Head)
	if err != nil || !commitID.MatchString(base) {
		doubt("GitHub did not say where the change left main")
	} else if old, err = repo.tree(ctx, base); err != nil {
		doubt("the commit where the change left main is not in this checkout: run `git fetch origin main`")
	}
	head, err := gh.Tree(ctx, Repo, c.Head)
	if err != nil {
		doubt("GitHub did not give the whole tree of the change's commit")
	} else if old != nil && !covers(list, old, head) {
		doubt(mismatch)
	}

	// The modes first, for every file, then the texts that fit.
	type want struct {
		file      int
		old, blob string
		size, all int64 // of the new text, and of both
	}
	var wants []want
	for i, f := range list {
		w := want{file: i}
		o, had := old[from(f)]
		if had = had && f.Status != "added"; had {
			out[i].OldMode = o.Mode
		}
		n, has := head[f.Path]
		switch {
		case f.Status == "removed":
			if has && n.Type != "tree" {
				doubt(mismatch)
			}
			has = false
		case !has:
			if head != nil {
				doubt(mismatch)
			}
		default:
			out[i].NewMode = n.Mode
			if f.SHA != "" && f.SHA != n.SHA {
				doubt(mismatch)
			}
		}
		if i == maxFiles {
			over = append(over, i)
		}
		// Without the old tree or the head's, a text that needs it is not read.
		if i >= maxFiles || head == nil || (old == nil && f.Status != "added") || (f.Status != "removed" && !has) {
			continue
		}
		var before int64
		if had && o.Type == "blob" {
			w.old, before = o.SHA, o.Size
		}
		if has && n.Type == "blob" {
			w.blob, w.size = n.SHA, n.Size
		}
		w.all = before + w.size
		if max(before, w.size) > maxText {
			doubt(tooLarge)
			over = append(over, i)
			continue
		}
		wants = append(wants, w)
	}
	// The smallest first, so that large texts do not use up what a small one needs.
	slices.SortStableFunc(wants, func(a, b want) int { return cmp.Compare(a.all, b.all) })
	var total int64
	for i, w := range wants {
		if total += w.all; total > maxTotal {
			doubt(tooLarge)
			for _, left := range wants[i:] {
				over = append(over, left.file)
			}
			wants = wants[:i]
			break
		}
	}

	var ids []string
	for _, w := range wants {
		if w.old != "" {
			ids = append(ids, w.old)
		}
	}
	blobs, err := repo.blobs(ctx, ids)
	if err != nil {
		doubt("main's texts could not be read from this checkout")
	}
	for _, w := range wants {
		f := &out[w.file]
		if w.old != "" {
			b, ok := blobs[w.old]
			if !ok {
				continue
			}
			f.Old = b
		}
		if w.blob != "" {
			b, err := gh.Blob(ctx, Repo, w.blob)
			if err != nil || int64(len(b)) != w.size || blobID(b) != w.blob {
				doubt("GitHub did not give a text of the change whole")
				f.Old = nil
				continue
			}
			f.New = b
		}
		f.Unread = false
	}
	slices.Sort(over)
	return out, over, unsure
}

// from is where a file of the list lay before the change.
func from(f forge.PullFile) string {
	if f.Previous != "" {
		return f.Previous
	}
	return f.Path
}

// covers reports that every path the commit changes is in the list: what the commit has
// as a path of the list, what it no longer has also as where another came from.
func covers(list []forge.PullFile, old map[string]entry, head map[string]forge.TreeEntry) bool {
	now, before := map[string]bool{}, map[string]bool{}
	for _, f := range list {
		now[f.Path], before[f.Previous] = true, true
	}
	for p, n := range head {
		if o, ok := old[p]; n.Type != "tree" && (!ok || o.SHA != n.SHA || o.Mode != n.Mode) && !now[p] {
			return false
		}
	}
	for p, o := range old {
		if _, ok := head[p]; o.Type != "tree" && !ok && !now[p] && !before[p] {
			return false
		}
	}
	return true
}

func blobID(b []byte) string {
	h := sha1.New()                              //nolint:gosec // git's blob id
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(b)) // a hash never fails to write
	h.Write(b)
	return fmt.Sprintf("%x", h.Sum(nil))
}

// endings are the file endings the card may name.
var endings = strings.Fields(".adoc .bash .c .cc .cfg .cjs .conf .cpp .css .csv .dll .dylib .env .exe .gif .go .gz .h .html .ico .ini .jpg " +
	".js .json .jsx .lock .md .mdx .mjs .mod .png .proto .ps1 .py .rs .rst .s .service .sh .so .sql .sum .svg .tar .toml .ts .tsx .txt .wasm .xml .yaml .yml .zip .zsh")

// where names a file without saying anything main does not say: the path when main has it,
// else main's part of its folder, the file's number in the list, its length and ending.
func where(p string, number int, main map[string]entry) string {
	if _, ok := main[p]; ok {
		return p
	}
	dir := path.Dir(p)
	for dir != "." && dir != "/" {
		if e, ok := main[dir]; ok && e.Type == "tree" {
			break
		}
		dir = path.Dir(dir)
	}
	if dir == "." || dir == "/" {
		dir = ""
	} else {
		dir += "/ "
	}
	ending := "no ending"
	if ext := strings.ToLower(path.Ext(p)); ext != "" {
		ending = "another ending"
		if slices.Contains(endings, ext) {
			ending = ext
		}
	}
	return fmt.Sprintf("%sfile %d (%d characters, %s)", dir, number, utf8.RuneCountInString(p), ending)
}
