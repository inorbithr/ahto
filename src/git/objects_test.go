package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// fixture is a small repository with a merge, an annotated tag, a nested tree, an
// executable, a symlink and an LFS pointer. It returns the work tree.
func fixture(t testing.TB) string {
	t.Helper()
	work := gittest.Init(t)
	gittest.Commit(t, work, "a.txt", "one\n", "one")
	gittest.Git(t, work, "checkout", "-q", "-b", "side")
	gittest.Commit(t, work, "dir/sub/b.txt", "side\n", "side\n\nwith a body")
	gittest.Git(t, work, "checkout", "-q", "main")
	gittest.Commit(t, work, "c.sh", "#!/bin/sh\n", "script")
	gittest.Git(t, work, "update-index", "--chmod=+x", "c.sh")
	if err := os.Symlink("a.txt", filepath.Join(work, "link")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, work, "add", "link")
	gittest.Commit(t, work, "big.bin", "version https://git-lfs.github.com/spec/v1\noid sha256:"+strings.Repeat("ab", 32)+"\nsize 12345\n", "lfs")
	gittest.Git(t, work, "merge", "-q", "--no-ff", "-m", "merge side", "side")
	gittest.Git(t, work, "tag", "-a", "v1", "-m", "release one")
	return work
}

// objects lists every object of the work tree's repository.
func objects(t testing.TB, r *Runner, gitDir string) []ObjectInfo {
	t.Helper()
	var all []ObjectInfo
	if err := r.AllObjects(t.Context(), gitDir, func(o ObjectInfo) error {
		all = append(all, o)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return all
}

func oids(infos []ObjectInfo) func(func(OID) bool) {
	return func(yield func(OID) bool) {
		for _, o := range infos {
			if !yield(o.OID) {
				return
			}
		}
	}
}

// Every commit, tree and tag of the fixture parses to what git itself prints.
func TestParseAgainstGit(t *testing.T) {
	r := fileRunner(t)
	work := fixture(t)
	gitDir := filepath.Join(work, ".git")
	all := objects(t, r, gitDir)
	s, err := r.OpenStream(t.Context(), gitDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	counts := map[string]int{}
	err = s.Each(t.Context(), oids(all), func(o ObjectInfo) bool { return o.Type != "blob" }, func(o ObjectInfo, b []byte) error {
		counts[o.Type]++
		switch o.Type {
		case "commit":
			c, err := ParseCommit(b, SHA1)
			if err != nil {
				return err
			}
			want := gittest.Git(t, work, "show", "-s", "--format=%T|%P|%an|%ae|%at|%B", string(o.OID))
			parents := make([]string, len(c.Parents))
			for i, p := range c.Parents {
				parents[i] = string(p)
			}
			got := fmt.Sprintf("%s|%s|%s|%s|%d|%s", c.Tree, strings.Join(parents, " "), c.Author.Name, c.Author.Email, c.Author.TS, c.Message)
			if strings.TrimSpace(got) != want {
				t.Errorf("commit %s:\n got %q\nwant %q", o.OID, got, want)
			}
			if !c.Author.OK || c.Author.TZ != 0 || c.Signature != "none" || len(c.Extra) != 0 {
				t.Errorf("commit %s: %+v", o.OID, c)
			}
		case "tree":
			var lines []string
			for e, err := range ParseTree(b, SHA1) {
				if err != nil {
					return err
				}
				lines = append(lines, fmt.Sprintf("%06s %s\t%s", e.Mode, e.OID, e.Name))
			}
			out := gittest.Git(t, work, "ls-tree", string(o.OID))
			var want []string
			for line := range strings.Lines(out) {
				// ls-tree prints "mode type oid\tname"; drop the type.
				mode, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
				_, rest, _ = strings.Cut(rest, " ")
				want = append(want, mode+" "+rest)
			}
			if !slices.Equal(lines, want) {
				t.Errorf("tree %s:\n got %q\nwant %q", o.OID, lines, want)
			}
		case "tag":
			tag, err := ParseTag(b, SHA1)
			if err != nil {
				return err
			}
			if string(tag.Name) != "v1" || tag.Type != "commit" || tag.Tagger == nil || !tag.Tagger.OK || string(tag.Message) != "release one\n" || tag.Signature != "none" {
				t.Errorf("tag: %+v", tag)
			}
			if want := gittest.Git(t, work, "rev-parse", "v1^{commit}"); string(tag.Object) != want {
				t.Errorf("tag object %s, want %s", tag.Object, want)
			}
		case "blob":
			if b != nil {
				t.Errorf("blob %s read although not wanted", o.OID)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The store may hold unreachable commits git made on the way (git 2.56.1 leaves two
	// from the merge), so reachable ones are a lower bound.
	if counts["commit"] < 5 || counts["tag"] != 1 || counts["tree"] < 5 || counts["blob"] < 5 {
		t.Errorf("counts %v", counts)
	}
}

// More than 1,000 objects cross a flush, every one is read once, in order, and a
// missing object is an error that names it.
func TestStreamFlush(t *testing.T) {
	r := fileRunner(t)
	work := gittest.Init(t)
	for i := range 1100 {
		if err := os.WriteFile(filepath.Join(work, fmt.Sprintf("f%04d", i)), []byte(strconv.Itoa(i)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, work, "add", ".")
	gittest.Git(t, work, "commit", "-q", "-m", "many")
	gitDir := filepath.Join(work, ".git")
	all := objects(t, r, gitDir)
	if len(all) != 1102 {
		t.Fatalf("%d objects, want 1,102", len(all))
	}
	s, err := r.OpenStream(t.Context(), gitDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var seen []OID
	err = s.Each(t.Context(), oids(all), func(ObjectInfo) bool { return true }, func(o ObjectInfo, b []byte) error {
		if int64(len(b)) != o.Size {
			return fmt.Errorf("%s: %d bytes, size %d", o.OID, len(b), o.Size)
		}
		seen = append(seen, o.OID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Info answers come first, so unwanted objects would come out of order; all are
	// wanted here, so the order is the input's within each batch.
	if len(seen) != len(all) {
		t.Fatalf("read %d objects, want %d", len(seen), len(all))
	}

	missing := OID(strings.Repeat("0", 40))
	err = s.Each(t.Context(), slices.Values([]OID{all[0].OID, missing}), nil, func(ObjectInfo, []byte) error { return nil })
	if err == nil || !strings.Contains(err.Error(), string(missing)) {
		t.Errorf("missing object: %v", err)
	}
	if err := s.Each(t.Context(), slices.Values([]OID{all[0].OID}), nil, func(ObjectInfo, []byte) error { return nil }); err == nil {
		t.Error("a closed stream read again")
	}
}

// TestStreamTimeoutPerRound: the runner's timeout bounds each round, not the stream's
// life (the server parse of 2026-11-26 died at exactly 1h on a stream read for longer),
// and a stream left unused for longer than the timeout is stopped with that reason.
func TestStreamTimeoutPerRound(t *testing.T) {
	var set Settings
	set.SetDefaults()
	set.Timeout = time.Second
	r, err := NewRunner(set, Target{Scheme: "file"})
	if err != nil {
		t.Fatal(err)
	}
	work := gittest.Init(t)
	if err := os.WriteFile(filepath.Join(work, "a"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, work, "add", ".")
	gittest.Git(t, work, "commit", "-q", "-m", "one")
	gitDir := filepath.Join(work, ".git")
	all := objects(t, r, gitDir)
	read := func(s *Stream) error {
		return s.Each(t.Context(), oids(all), func(ObjectInfo) bool { return true }, func(ObjectInfo, []byte) error { return nil })
	}

	s, err := r.OpenStream(t.Context(), gitDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	start := time.Now()
	for time.Since(start) < 2*set.Timeout {
		if err := read(s); err != nil {
			t.Fatalf("after %s: %v", time.Since(start).Round(time.Millisecond), err)
		}
		time.Sleep(set.Timeout / 4)
	}

	idle, err := r.OpenStream(t.Context(), gitDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idle.Close() }()
	time.Sleep(set.Timeout + set.Timeout/2)
	err = read(idle)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "within 1s") {
		t.Errorf("idle stream: %v, want the timeout", err)
	}
}

// RevListObjects lists what the new tip adds and nothing the old one has.
func TestRevListObjects(t *testing.T) {
	r := fileRunner(t)
	work := gittest.Init(t)
	c1 := gittest.Commit(t, work, "a.txt", "one\n", "one")
	c2 := gittest.Commit(t, work, "a.txt", "two\n", "two")
	var got []OID
	if err := r.RevListObjects(t.Context(), filepath.Join(work, ".git"), []OID{OID(c2)}, []OID{OID(c1)}, func(id OID) error {
		got = append(got, id)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The commit, its root tree and the new blob.
	if len(got) != 3 || got[0] != OID(c2) {
		t.Errorf("new objects %v", got)
	}
}

func TestParseIdent(t *testing.T) {
	for in, want := range map[string]Ident{
		"A U Thor <a@example.com> 1700000000 +0130": {Name: "A U Thor", Email: "a@example.com", TS: 1700000000, TZ: 90, OK: true},
		"<> 0 -0800":                       {TS: 0, TZ: -480, OK: true},
		"x <a<b>c> 1 +0000":                {Name: "x", Email: "a<b>c", TS: 1, OK: true},
		"no email 1 +0000":                 {},
		"x <a> notanumber +0000":           {},
		"x <a> 1 0000":                     {},
		"x <a> 1 +0000 extra":              {},
		"x <a> -5 +0000":                   {Name: "x", Email: "a", TS: -5, OK: true},
		"\xff\xfe <a@example.com> 1 +0000": {Name: "\xff\xfe", Email: "a@example.com", TS: 1, OK: true},
	} {
		got := ParseIdent([]byte(in))
		if string(got.Raw) != in {
			t.Errorf("%q: raw %q", in, got.Raw)
		}
		got.Raw = nil
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%q: %+v, want %+v", in, got, want)
		}
	}
}

func TestParseCommitHeaders(t *testing.T) {
	tree := strings.Repeat("a", 40)
	sig := "gpgsig -----BEGIN SSH SIGNATURE-----\n abc\n -----END SSH SIGNATURE-----\n"
	raw := "tree " + tree + "\nauthor a <b> 1 +0000\ncommitter a <b> 1 +0000\nencoding ISO-8859-1\n" + sig +
		"mergetag object x\n type commit\nx-custom 1\n\nmsg\n"
	c, err := ParseCommit([]byte(raw), SHA1)
	if err != nil {
		t.Fatal(err)
	}
	if c.Tree != OID(tree) || c.Encoding != "ISO-8859-1" || c.Signature != "ssh" || !c.MergeTag || !slices.Equal(c.Extra, []string{"x-custom"}) || string(c.Message) != "msg\n" {
		t.Errorf("%+v", c)
	}
	for name, bad := range map[string]string{
		"no tree":     "author a <b> 1 +0000\n\nmsg",
		"short tree":  "tree abc\n\n",
		"upper hex":   "tree " + strings.Repeat("A", 40) + "\n\n",
		"two trees":   "tree " + tree + "\ntree " + tree + "\n\n",
		"no newline":  "tree " + tree,
		"bad parent":  "tree " + tree + "\nparent zz\n\n",
		"no name":     "tree " + tree + "\nnoname\n\n",
		"cut gpgsig":  "tree " + tree + "\ngpgsig x\n y",
		"sha256 tree": "tree " + tree + "\n\n",
	} {
		f := SHA1
		if name == "sha256 tree" {
			f = SHA256
		}
		if _, err := ParseCommit([]byte(bad), f); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestParseTagSignature(t *testing.T) {
	obj := strings.Repeat("b", 40)
	raw := "object " + obj + "\ntype commit\ntag v2\n\nnotes\n-----BEGIN PGP SIGNATURE-----\nxyz\n-----END PGP SIGNATURE-----\n"
	tag, err := ParseTag([]byte(raw), SHA1)
	if err != nil {
		t.Fatal(err)
	}
	if tag.Signature != "gpg" || string(tag.Message) != "notes\n" || tag.Tagger != nil {
		t.Errorf("%+v", tag)
	}
	if _, err := ParseTag([]byte("type commit\n\n"), SHA1); err == nil {
		t.Error("a tag without object parsed")
	}
}

func TestParseTreeMalformed(t *testing.T) {
	hash := bytes.Repeat([]byte{0xab}, 20)
	good := append([]byte("100644 a\x00"), hash...)
	for name, b := range map[string][]byte{
		"no mode":  []byte(" a\x00"),
		"bad mode": append([]byte("10064x a\x00"), hash...),
		"no nul":   []byte("100644 a"),
		"short":    append([]byte("100644 a\x00"), hash[:19]...),
		"trailing": append(slices.Clone(good), '1'),
	} {
		var err error
		for _, err = range ParseTree(b, SHA1) {
			if err != nil {
				break
			}
		}
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	n := 0
	for e, err := range ParseTree(good, SHA1) {
		if err != nil || e.Mode != "100644" || string(e.Name) != "a" || e.OID != OID(strings.Repeat("ab", 20)) {
			t.Errorf("good entry: %+v %v", e, err)
		}
		n++
	}
	if n != 1 {
		t.Errorf("%d entries", n)
	}
}

func TestParseLFSPointer(t *testing.T) {
	hex := strings.Repeat("0a", 32)
	good := "version https://git-lfs.github.com/spec/v1\noid sha256:" + hex + "\nsize 42\n"
	if oid, size, ok := ParseLFSPointer([]byte(good)); !ok || oid != hex || size != 42 {
		t.Errorf("good pointer: %q %d %v", oid, size, ok)
	}
	for name, b := range map[string]string{
		"no version": "oid sha256:" + hex + "\nsize 42\n",
		"md5":        strings.Replace(good, "sha256:", "md5:", 1),
		"short oid":  strings.Replace(good, hex, hex[:10], 1),
		"upper oid":  strings.Replace(good, hex, strings.ToUpper(hex), 1),
		"no size":    strings.Replace(good, "size 42\n", "", 1),
		"bad size":   strings.Replace(good, "size 42", "size -1", 1),
		"too long":   good + strings.Repeat("x", 1024),
	} {
		if _, _, ok := ParseLFSPointer([]byte(b)); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The parsers never panic, and what they return keeps its invariants.
func FuzzParseTree(f *testing.F) {
	f.Add(append([]byte("100644 a\x00"), bytes.Repeat([]byte{1}, 20)...), false)
	f.Add(append([]byte("40000 dir\x00"), bytes.Repeat([]byte{2}, 32)...), true)
	f.Add([]byte("100644 \x00"), false)
	f.Add([]byte(""), false)
	f.Add([]byte("1 a\x00\x00"), true)
	f.Fuzz(func(t *testing.T, b []byte, sha256 bool) {
		format := SHA1
		if sha256 {
			format = SHA256
		}
		for e, err := range ParseTree(b, format) {
			if err != nil {
				return
			}
			if len(e.OID) != format.HexLen() || e.Mode == "" || bytes.IndexByte(e.Name, 0) >= 0 {
				t.Fatalf("bad entry %+v", e)
			}
		}
	})
}

func FuzzParseCommit(f *testing.F) {
	tree := strings.Repeat("a", 40)
	f.Add([]byte("tree " + tree + "\nparent " + tree + "\nauthor a <b> 1 +0000\ncommitter a <b> 1 +0000\n\nmsg\n"))
	f.Add([]byte("tree " + tree + "\ngpgsig -----BEGIN PGP SIGNATURE-----\n x\n\nm"))
	f.Add([]byte("tree " + tree + "\nauthor <<>> x y\n\n"))
	f.Add([]byte("tree\n\n"))
	f.Add([]byte("\n"))
	f.Add([]byte("object " + tree + "\ntype tree\ntag t\ntagger a <b> 1 +0100\n\nm\n-----BEGIN SSH SIGNATURE-----\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if c, err := ParseCommit(b, SHA1); err == nil {
			if len(c.Tree) != 40 || c.Signature == "" {
				t.Fatalf("bad commit %+v", c)
			}
			for _, id := range []Ident{c.Author, c.Committer} {
				if id.OK && (id.TZ > 99*60+99 || id.TZ < -(99*60+99)) {
					t.Fatalf("bad zone %+v", id)
				}
			}
		}
		if tag, err := ParseTag(b, SHA1); err == nil && (len(tag.Object) != 40 || tag.Signature == "" || len(tag.Message) > len(b)) {
			t.Fatalf("bad tag %+v", tag)
		}
		_, _, _ = ParseLFSPointer(b)
	})
}

// A read that fails mid-round (a build that reached its limit) stops git at once: git is
// blocked on a full stdout and Close alone would wait for it until the runner's timeout.
func TestStreamEachErrorStopsGit(t *testing.T) {
	r := fileRunner(t)
	work := gittest.Init(t)
	for i := range 24 {
		b := make([]byte, 256<<10)
		for j := range b {
			b[j] = byte(((j*131 + i*17) ^ (j >> 5)) | 1) // never NUL, never a repeat
		}
		if err := os.WriteFile(filepath.Join(work, fmt.Sprintf("f%02d.txt", i)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, work, "add", ".")
	gittest.Git(t, work, "commit", "-q", "-m", "big")
	var ids []OID
	for _, o := range objects(t, r, filepath.Join(work, ".git")) {
		if o.Type == "blob" {
			ids = append(ids, o.OID)
		}
	}
	s, err := r.OpenStream(t.Context(), filepath.Join(work, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	stop := errors.New("limit")
	done := make(chan error, 1)
	go func() {
		done <- s.Each(t.Context(), slices.Values(ids), func(ObjectInfo) bool { return true },
			func(ObjectInfo, []byte) error { return stop })
	}()
	select {
	case err := <-done:
		if !errors.Is(err, stop) {
			t.Errorf("got %v, want the callback's error", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Each did not return: Close waits for a git that nobody reads")
	}
}

// A blob over the reader's limit is refused by its size, and the stream still answers the next one.
func TestStreamBlob(t *testing.T) {
	r := fileRunner(t)
	work := gittest.Init(t)
	gittest.Commit(t, work, "small", "12345", "small")
	gittest.Commit(t, work, "large", strings.Repeat("x", 1<<20), "large")
	gittest.Commit(t, work, "larger", strings.Repeat("y", 2<<20), "larger")
	s, err := r.OpenStream(t.Context(), filepath.Join(work, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	id := func(rev string) OID { return OID(gittest.Git(t, work, "rev-parse", rev)) }
	for _, c := range []struct {
		rev   string
		most  int64
		bytes int
		size  int64 // of the refusal
	}{{"HEAD:small", 5, 5, 0}, {"HEAD:small", 4, 0, 5}, {"HEAD:large", 1<<20 - 1, 0, 1 << 20}, {"HEAD:large", 1 << 20, 1 << 20, 0}, {"HEAD:large", 0, 1 << 20, 0}} {
		b, err := s.Blob(t.Context(), id(c.rev), c.most)
		var large *TooLargeError
		if errors.As(err, &large) != (c.size != 0) || c.size != 0 && large.Size != c.size || c.size == 0 && err != nil || len(b) != c.bytes {
			t.Errorf("%s, at most %d: %d bytes, %v", c.rev, c.most, len(b), err)
		}
	}
	larger, err := s.Blob(t.Context(), id("HEAD:larger"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if cap(s.buf) > keptBuffer {
		t.Errorf("the stream keeps %d bytes", cap(s.buf))
	}
	if _, err := s.Blob(t.Context(), id("HEAD:large"), 0); err != nil || string(larger) != strings.Repeat("y", 2<<20) {
		t.Errorf("the next read changed the bytes of the one before: %v", err)
	}
	for rev, want := range map[string]string{"HEAD:larger": "yyy", "HEAD:small": "123"} {
		if b, err := s.Head(t.Context(), id(rev), 3); err != nil || string(b) != want {
			t.Errorf("the start of %s: %q, %v", rev, b, err)
		}
	}
	if b, err := s.Head(t.Context(), id("HEAD:small"), 9); err != nil || string(b) != "12345" {
		t.Errorf("the start of a shorter one: %q, %v", b, err)
	}
	if _, err := s.Blob(t.Context(), id("HEAD^{tree}"), 0); !errors.Is(err, ErrNotBlob) {
		t.Errorf("a tree: %v", err)
	}
}
