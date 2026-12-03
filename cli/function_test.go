package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
)

// function list finds the built-ins by category and words; function call runs one on
// the only repository of the lake and prints its rows as csv and json; an unknown
// function and an argument that is not key=value give a short error.
func TestFunctionCommand(t *testing.T) {
	duckdbtest.NeedArrow(t)
	ahto, lakeDir, _ := lakeCLI(t)

	sec := ahto("function", "list", "--category", "security", "-o", "json")
	var listed struct {
		Functions []struct {
			Name, Kind, Category string
		} `json:"functions"`
	}
	if err := json.Unmarshal([]byte(sec), &listed); err != nil {
		t.Fatalf("list json: %v\n%s", err, sec)
	}
	if len(listed.Functions) == 0 {
		t.Fatal("no security functions")
	}
	for _, f := range listed.Functions {
		if f.Category != "security" {
			t.Errorf("%s is in %q", f.Name, f.Category)
		}
	}
	if out := ahto("function", "list", "largest"); !strings.Contains(out, "largest_files") {
		t.Errorf("a word search misses largest_files:\n%s", out)
	}

	csv := ahto("function", "call", "largest_files", "limit=2", "-o", "csv")
	lines := strings.Split(strings.TrimSpace(csv), "\n")
	if len(lines) != 3 || lines[0] != "path,language,role,size,lines" || lines[1] != ".gitmodules,Git Config,config,65,3" {
		t.Errorf("csv:\n%s", csv)
	}
	js := ahto("function", "call", "largest_files", "-o", "json")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(js), &rows); err != nil || len(rows) < 3 || rows[0]["path"] != ".gitmodules" || rows[0]["size"] != float64(65) {
		t.Errorf("json (%v):\n%s", err, js)
	}

	// --repos answers one table with the repository first, named as given: here by name.
	name := "repo"
	across := strings.Split(strings.TrimSpace(ahto("function", "call", "largest_files", "limit=2", "--repos", name, "-o", "csv")), "\n")
	if len(across) != 3 || across[0] != "repository,path,language,role,size,lines" || across[1] != name+",.gitmodules,Git Config,config,65,3" {
		t.Errorf("--repos csv:\n%s", strings.Join(across, "\n"))
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"function", "call", "nope"}, "nope"},
		{[]string{"function", "call", "largest_files", "--repos", "a", "--repo", "b"}, "not both"},
		{[]string{"function", "call", "largest_files", "limit"}, "not key=value"},
		{[]string{"function", "call", "largest_files", "limit=x"}, "limit"},
	} {
		_, err := runCLI(t, "", append([]string{"--lake", lakeDir}, c.args...)...)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "rpc error") {
			t.Errorf("%v: %v, want an error naming %q", c.args, err, c.want)
		}
	}
}
