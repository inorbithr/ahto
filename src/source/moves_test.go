package source

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// history and owner go on at the path a file had before a commit moved it without an edit, and only then.
func TestExplainSymbolFollowsMoves(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	code := func(name, body string) string {
		return "package p\n\n// " + name + " is one.\nfunc " + name + "() int { return " + body + " }\n"
	}
	who := ""
	commit := func(file, content, msg string) {
		t.Helper()
		gittest.Commit(t, w, file, content, msg)
		gittest.Git(t, w, "commit", "-q", "--amend", "--no-edit", "--author", who+" <"+strings.ToLower(who)+"@example.com>")
	}
	mv := func(from, to string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(w, to)), 0o755); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "mv", from, to)
	}
	who = "Stranger"
	commit("old/again.go", code("Again", "0"), "an older file at that path")
	commit("mid/through.go", code("Through", "0"), "an older file between")
	gittest.Git(t, w, "rm", "-q", "old/again.go", "mid/through.go")
	commit("note", "0", "remove it")
	who = "Writer"
	commit("old/again.go", code("Again", "1"), "write again")
	commit("old/through.go", code("Through", "1"), "write through")
	commit("old/back.go", code("Back", "1"), "write back")
	commit("old/twice.go", code("Twice", "1"), "write twice")
	commit("old/edited.go", code("Edited", "1"), "write edited")
	commit("old/copied.go", code("Copied", "1"), "write copied")
	commit("old/both.go", code("Both", "1"), "write both")
	commit("old/twin.go", code("Both", "1"), "write its twin")
	commit("old/later.go", code("Later", "1"), "write later")
	who = "Mover"
	mv("old/twice.go", "mid/twice.go")
	mv("old/later.go", "new/later.go")
	mv("old/again.go", "new/again.go")
	mv("old/through.go", "mid/through.go")
	mv("old/back.go", "mid/back.go")
	commit("note", "1", "move some")
	mv("mid/twice.go", "new/twice.go")
	mv("mid/through.go", "new/through.go")
	mv("mid/back.go", "old/back.go")
	commit("note", "2", "move again")
	mv("old/edited.go", "new/edited.go") // moved and edited in one commit: not certain, not followed
	commit("new/edited.go", code("Edited", "2"), "move and edit")
	commit("new/copied.go", code("Copied", "1"), "copy, the old one stays")
	mv("old/both.go", "new/other.go") // two files with these bytes go in one commit, neither has the new name
	gittest.Git(t, w, "rm", "-q", "old/twin.go")
	commit("note", "3", "move one of two")
	who = "Editor"
	commit("new/later.go", code("Later", "2"), "edit after the move")
	commit("old/twice.go", code("Unrelated", "1"), "another file at the first path")
	gittest.Git(t, w, "tag", "v1")

	f := serveParsed(t, w)
	for _, tc := range []struct {
		name, path      string
		owners, history []string // the owners, and path and subject of each history row
	}{
		{"Twice", "new", []string{"Writer"}, []string{"old/twice.go write twice"}},
		{"Later", "new", []string{"Editor", "Writer"}, []string{"new/later.go edit after the move", "old/later.go write later"}},
		{"Again", "new", []string{"Writer"}, []string{"old/again.go write again"}},
		{"Through", "new", []string{"Writer"}, []string{"old/through.go write through"}},
		{"Back", "old", []string{"Writer"}, []string{"old/back.go write back"}},
		{"Edited", "new", []string{"Mover"}, []string{"new/edited.go move and edit"}},
		{"Copied", "new", []string{"Mover"}, []string{"new/copied.go copy, the old one stays"}},
		{"Both", "new", []string{"Mover"}, []string{"new/other.go move one of two"}},
		{"Unrelated", "old", []string{"Editor"}, []string{"old/twice.go another file at the first path"}},
	} {
		rows, err := runTool(t, f, "explain_symbol", map[string]string{"name": tc.name, "path": tc.path, "section": "history,owner"})
		if err != nil {
			t.Fatal(tc.name, err)
		}
		var owners, history []string
		for _, r := range rows {
			switch r["section"] {
			case "owner":
				owners = append(owners, r["name"])
			case "history":
				_, subject, _ := strings.Cut(r["detail"], ": ")
				history = append(history, r["path"]+" "+subject)
			}
		}
		slices.Sort(owners)
		if !slices.Equal(owners, tc.owners) || !slices.Equal(history, tc.history) {
			t.Errorf("%s: owners %q, history %q\nwant %q and %q", tc.name, owners, history, tc.owners, tc.history)
		}
	}
}
