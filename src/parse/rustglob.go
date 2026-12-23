package parse

import (
	"slices"
	"strings"
)

// A glob use (use super::*, use crate::a::*) brings names into one module or function of a
// file, which the calls table cannot say: an inline mod leaves no row. So the parser writes
// on each call a glob could answer the globs its own scope sees, in calls.import_path with
// resolution none, and the resolver (rustOf in src/source) looks for the callee in them.

// rustGlob is one glob use: its path, the inline module it stands in and the function it is
// in, -1 outside one.
type rustGlob struct {
	mod, path string
	fn        int32
}

// rustAddGlobs keeps the globs of the use that added the imports from first on.
func (t *tsx) rustAddGlobs(first int, c tctx) {
	for _, i := range t.res.Imports[first:] {
		if i.Name == "*" {
			t.globs = append(t.globs, rustGlob{mod: c.mod, path: i.Path, fn: c.fn})
		}
	}
}

// rustGlobScope writes the globs on the calls they could answer: unresolved calls of a bare
// name no binding of the function takes, or of a path (a::f) whose first module the file
// does not declare. Macro invocations and method calls are left out.
func (t *tsx) rustGlobScope() {
	if len(t.globs) == 0 {
		return
	}
	bound := map[int32]map[string]bool{}
	for _, rc := range t.calls {
		row := &t.res.Calls[rc.row]
		if row.Resolution != "none" || rc.macro || (rc.hasQual && !rc.path) {
			continue
		}
		if rc.hasQual {
			switch head := firstSegment(rc.qual); {
			case head == "crate", head == "self", head == "super", head == "Self", t.childMods[head]:
				continue
			}
		} else if rc.fn >= 0 {
			names, ok := bound[rc.fn]
			if !ok {
				names = map[string]bool{}
				t.rustBound(t.declAt[rc.fn], names)
				bound[rc.fn] = names
			}
			if names[rc.callee] {
				continue
			}
		}
		var scope []string
		var parts []string
		if rc.mod != "" {
			parts = strings.Split(rc.mod, "::")
		}
		t.rustScope(parts, rc.fn, &scope)
		if len(scope) == 0 {
			continue
		}
		slices.Sort(scope)
		row.ImportPath = t.x.strp(strings.Join(slices.Compact(scope), ","))
	}
}

// rustScope adds to out the globs that the inline module mod of the file sees in function
// fn, each written as read from the file's own module: self, super::x, crate::x or a
// crate's name. A super that stays inside the file adds the globs of that outer module
// too, which is always a shorter mod, so this ends.
func (t *tsx) rustScope(mod []string, fn int32, out *[]string) {
	at, depth := strings.Join(mod, "::"), len(mod)
	for _, g := range t.globs {
		if g.mod != at || (g.fn >= 0 && g.fn != fn) {
			continue
		}
		segs := strings.Split(strings.TrimPrefix(g.path, "::"), "::")
		switch segs[0] {
		case "super":
			n := 1
			for n < len(segs) && segs[n] == "super" {
				n++
			}
			rest := segs[n:]
			switch {
			case n <= depth && len(rest) == 0:
				*out = append(*out, "self")
				t.rustScope(mod[:depth-n], -1, out)
			case n == depth:
				*out = append(*out, "self::"+strings.Join(rest, "::"))
			case n == depth+1:
				*out = append(*out, strings.Join(append([]string{"super"}, rest...), "::"))
			}
		case "self":
			if depth == 0 && len(segs) > 1 {
				*out = append(*out, g.path)
			}
		default:
			if depth == 0 && t.childMods[segs[0]] {
				*out = append(*out, "self::"+g.path)
			} else {
				*out = append(*out, strings.TrimPrefix(g.path, "::"))
			}
		}
	}
}

// rustBound adds the names that n, a function, binds: in its parameters, let, if let,
// match, for and closure patterns, and the functions declared inside it. A call of such a
// name is not a call of what a glob brings in.
func (t *tsx) rustBound(n *tsn, out map[string]bool) {
	var names func(p *tsn)
	names = func(p *tsn) {
		if p.kind == "identifier" || p.kind == "shorthand_field_identifier" {
			out[t.text(p)] = true
		}
		for _, k := range p.kids {
			if k.field != "condition" {
				names(k)
			}
		}
	}
	var walk func(p *tsn)
	walk = func(p *tsn) {
		for _, k := range p.kids {
			switch {
			case k.field == "pattern" || k.kind == "closure_parameters":
				names(k)
				continue
			case k.kind == "function_item":
				if nm := k.f("name"); nm != nil {
					out[t.text(nm)] = true
				}
			}
			walk(k)
		}
	}
	if n != nil {
		walk(n)
	}
}
