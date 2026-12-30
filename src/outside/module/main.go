// Command module is the function `outside`: the rules of src/outside/rules as a WASM module
// with no grant. It takes one change and answers one row of JSON.
//
// The input has one row per changed file; the args gate, title and main (every path on
// main, one a line) hold the rest.
package main

import (
	"encoding/json"
	"strings"

	"github.com/inorbithr/ahto/src/function/guest"
	"github.com/inorbithr/ahto/src/outside/rules"
)

func init() { guest.Handle(run) }

func run(req *guest.Request, _ guest.Host) (*guest.Batch, error) {
	t := req.Rows
	paths := t.Strings("path")
	c := rules.Change{Gate: req.Args["gate"], Title: req.Args["title"], Main: strings.Split(req.Args["main"], "\n"), Files: make([]rules.File, len(paths))}
	previous, status := t.Strings("previous"), t.Strings("status")
	oldMode, newMode := t.Strings("old_mode"), t.Strings("new_mode")
	unread := t.Strings("unread")
	for i, p := range paths {
		c.Files[i] = rules.File{
			Path: p, Previous: previous[i], Status: status[i], OldMode: oldMode[i], NewMode: newMode[i],
			Old: t.Column("old").Blobs[i], New: t.Column("new").Blobs[i], Unread: unread[i] != "",
		}
	}
	found, err := rules.Judge(c)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(struct {
		Files    int             `json:"files"`
		Findings []rules.Finding `json:"findings"`
	}{len(paths), found})
	if err != nil {
		return nil, err
	}
	return new(guest.Batch).AddStrings("answer", []string{string(b)}), nil
}

func main() {}
