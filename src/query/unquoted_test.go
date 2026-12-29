package query

import (
	"strings"
	"testing"
)

// TestUnquoted: a macro's name in a string is not seen, a call and its arguments are.
func TestUnquoted(t *testing.T) {
	for q, want := range map[string]string{
		`SELECT * FROM commits_of('r', 'head')`:                                                            `SELECT * FROM commits_of('r', 'head')`,
		`SELECT 'see commits_of(''x'', ''head'')', "head_files"`:                                           `SELECT  NULL , "head_files"`,
		`SELECT E'it\'s head_files(\'x\')', 1`:                                                             `SELECT E NULL , 1`,
		`SELECT name'a\' FROM head_tree('r')`:                                                              `SELECT name'a\' FROM head_tree('r')`,
		"SELECT $$ files_at('x') $$, $a$ $$ head_tree $a$, $1, $2 FROM files_at('a','b')":                  "SELECT  NULL ,  NULL , $1, $2 FROM files_at('a','b')",
		"-- don't\nSELECT 'head_tree' /* it's */, files_at('t', 'p')":                                      "-- don't\nSELECT  NULL  /* it's */, files_at('t', 'p')",
		`SELECT "a'b", 'COMMITS_OF', 'c'`:                                                                  `SELECT "a'b",  NULL , 'c'`,
		`SELECT 'not closed head_files`:                                                                    `SELECT  NULL `,
		`SELECT head_files('x/head_files'), COMMITS_OF ( 'it''s head_tree' , 'files_at' ), f('head_tree')`: `SELECT head_files('x/head_files'), COMMITS_OF ( 'it''s head_tree' , 'files_at' ), f( NULL )`,
	} {
		if got := unquoted(q); got != want {
			t.Errorf("unquoted(%s)\n got %s\nwant %s", q, got, want)
		}
	}
}

func FuzzUnquoted(f *testing.F) {
	f.Add("it's -- commits_of('x') /* $$")
	f.Add(`\' head_files(NULL) "`)
	f.Fuzz(func(t *testing.T, text string) {
		q := "SELECT '" + strings.ReplaceAll(text, "'", "''") + "', files_at('t', 'p')"
		want := q
		if holdsMacro(text) {
			want = "SELECT  NULL , files_at('t', 'p')"
		}
		if got := unquoted(q); got != want {
			t.Errorf("got %q\nwant %q", got, want)
		}
	})
}

func BenchmarkUnquoted(b *testing.B) {
	q := "WITH f AS (SELECT * FROM head_files('r'))" + strings.Repeat(" SELECT path, 'a text' FROM f UNION ALL", 400)
	b.SetBytes(int64(len(q)))
	b.ReportAllocs()
	for b.Loop() {
		unquoted(q)
	}
}
