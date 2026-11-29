//go:build cgo

package parse_test

import (
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
)

// A FunC file has no go-enry language, so file_versions holds NULL for it: parse finds it by
// its extension. A Solidity file has one and is found by it.
func TestRunBlockchainLanguages(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "wallet.fc", "int helper(int v) method_id {\n  return v * 2;\n}\n", "func")
	gittest.Commit(t, src, "Token.sol", "contract Token {\n  function supply() public returns (uint) { return 1; }\n}\n", "sol")
	l, _ := newLake(t, "file://"+src, nil)
	langs := rows(t, l, `SELECT path, coalesce(language, '-') FROM file_versions ORDER BY path`)
	if len(langs) != 2 || langs[1][1] != "-" {
		t.Fatalf("file_versions languages %v (the test assumes go-enry knows no FunC)", langs)
	}
	if _, err := query.Derive(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	st, err := parse.Run(t.Context(), l, parse.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if st.Blobs != 2 || st.Parsed != 2 {
		t.Fatalf("stats %+v", st)
	}
	got := rows(t, l, `SELECT s.name FROM symbols s ORDER BY s.name`)
	if len(got) != 3 || got[0][0] != "Token" || got[1][0] != "helper" || got[2][0] != "supply" {
		t.Errorf("symbols %v", got)
	}
}
