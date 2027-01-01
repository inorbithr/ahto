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
		} else if t.lang == "Rust" && c.mod != "" && t.imports[i.Name] == i.Path {
			t.imports[i.Name] = rustFileUse(c.mod, i.Path)
		} else if t.lang == "Rust" && c.mod == "" && firstSegment(i.Path) != "crate" {
			t.topUses = append(t.topUses, i.Name)
		}
	}
	if t.lostUse {
		t.lostUse = false
		t.globs = append(t.globs, rustGlob{path: noPath, mod: c.mod, fn: c.fn})
	}
}

// The limits of what is kept for one call. The largest scope in 181,130 files of published crates
// sees 58 globs, in 953 bytes (2026-12-23). A scope over a limit has no list, so its calls stay
// unresolved: half a list could name the wrong function.
const (
	maxGlobs    = 256  // globs one scope sees
	maxGlobText = 8192 // bytes of the list
	// maxFileGlobText is the bytes of all lists of a file, each scope's counted once. Over it, no
	// further call of the file gets a list.
	maxFileGlobText = 1 << 20
)

// rustSees is what a scope sees: the globs, sorted, each once, or that it is over a limit.
type rustSees struct {
	paths []string
	over  bool
}

// rustScopeKey is a function of an inline module of the file, or the module itself (fn -1).
type rustScopeKey struct {
	mod string
	fn  int32
}

// rustGlobs works out what each scope of the file sees, once.
type rustGlobs struct {
	t     *tsx
	own   map[rustScopeKey][]string // the glob paths written in each scope, as written
	seen  map[rustScopeKey]rustSees // scope's results
	lists map[rustScopeKey]*string  // the results as calls.import_path holds them
	text  int                       // the bytes of lists
}

// rustGlobScope writes the globs on the calls they could answer: unresolved calls of a bare
// name no binding of the function takes, or of a path (a::f) whose first module the file
// does not declare. Macro invocations and method calls are left out.
func (t *tsx) rustGlobScope() {
	t.rustPaths()
	if len(t.globs) == 0 {
		return
	}
	gs := rustGlobs{
		t: t, own: map[rustScopeKey][]string{}, seen: map[rustScopeKey]rustSees{}, lists: map[rustScopeKey]*string{},
	}
	written := map[rustGlob]bool{}
	for _, g := range t.globs {
		if !written[g] {
			written[g] = true
			k := rustScopeKey{g.mod, g.fn}
			gs.own[k] = append(gs.own[k], g.path)
		}
	}
	given := int64(0)
	bound := map[int32]map[string]bool{}
	steps := 8 * len(t.src) // of rustBound: functions nested in each other are read once for each
	for _, rc := range t.calls {
		row := &t.res.Calls[rc.row]
		if row.Resolution != "none" || rc.macro || (rc.hasQual && !rc.path) || len(rc.mod) > maxPath {
			continue
		}
		list := gs.list(rc.mod, rc.fn)
		if gs.text > maxFileGlobText {
			return
		}
		if list == nil {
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
				t.rustBound(t.declAt[rc.fn], names, &steps)
				bound[rc.fn] = names
			}
			if steps <= 0 {
				return // what the functions left bind is not known
			}
			if names[rc.callee] {
				continue
			}
		}
		if given += int64(len(*list)); given > mostText(len(t.src)) {
			return // one text for all the calls of a scope, but read for each row
		}
		row.ImportPath = list
	}
}

// rustChildUses writes a use of a module this file declares (mod a; use a::f;) from self, so that a is
// not taken for a crate. The module may be declared after the use, so it runs at the end.
func (t *tsx) rustChildUses() {
	for _, name := range t.topUses {
		if p := t.imports[name]; t.childMods[firstSegment(p)] {
			t.imports[name] = "self::" + p
		}
	}
}

// rustPaths writes on an unresolved call of a path the module that path starts from, read from the
// file's own module, where the join finds it: the path itself for one from self or super (it can
// start in an inline module), and self for one through a module this file declares (mod a; a::f()).
func (t *tsx) rustPaths() {
	if t.lang != "Rust" {
		return // Cairo writes modules alike, and the join reads Rust only
	}
	for _, rc := range t.calls {
		if row := &t.res.Calls[rc.row]; row.Resolution == "none" && rc.path && !rc.macro {
			row.ImportPath = t.rustFrom(rc.mod, rc.qual)
		}
	}
	for _, rr := range t.refs {
		if row := &t.res.Refs[rr.row]; row.Resolution == "none" && rr.qual != "" {
			row.ImportPath = t.rustFrom(rr.mod, rr.qual)
		}
	}
}

// rustFrom is what rustPaths writes for the path q in the inline module mod, or nil.
func (t *tsx) rustFrom(mod, q string) *string {
	switch head := firstSegment(q); {
	case head == "self", head == "super":
		if p := rustFileUse(mod, q); p != "" && len(p) <= maxPath {
			return t.x.strp(p)
		}
	case mod == "" && t.childMods[head]:
		return t.x.strp("self")
	}
	return nil
}

// rustFileUse is the path p from self or super, written in the inline module mod, as read from the
// file's own module: super::a in the module tests is self::a, and super::super::a is super::a. A
// path from crate or another name is the same everywhere.
func rustFileUse(mod, p string) string {
	if h := firstSegment(p); mod == "" || h != "self" && h != "super" {
		return p
	}
	in, segs := strings.Split(mod, "::"), strings.Split(p, "::")
	if segs[0] == "self" {
		segs = segs[1:]
	}
	for len(segs) > 0 && segs[0] == "super" && len(in) > 0 {
		in, segs = in[:len(in)-1], segs[1:]
	}
	if len(in) == 0 && len(segs) > 0 && segs[0] == "super" {
		return strings.Join(segs, "::")
	}
	return strings.Join(slices.Concat([]string{"self"}, in, segs), "::")
}

// list is what function fn of the inline module mod sees, joined by commas, or nil when it
// sees no glob or more than the limits.
func (gs *rustGlobs) list(mod string, fn int32) *string {
	k := rustScopeKey{mod, fn}
	if fn >= 0 && gs.own[k] == nil {
		k.fn = -1
	}
	l, ok := gs.lists[k]
	if !ok {
		if s := strings.Join(gs.scope(k).paths, ","); s != "" {
			l = gs.t.x.strp(s)
			gs.text += len(s)
		}
		gs.lists[k] = l
	}
	return l
}

// scope is the globs that k sees, each written as read from the file's own module: self,
// super::x, crate::x or a crate's name. A super that stays inside the file adds the globs of
// that outer module too, which is always a shorter mod, so this ends. A scope that takes one
// over a limit in is over it too.
func (gs *rustGlobs) scope(k rustScopeKey) rustSees {
	if out, ok := gs.seen[k]; ok {
		return out
	}
	var mod []string
	if k.mod != "" {
		mod = strings.Split(k.mod, "::")
	}
	depth := len(mod)
	var out rustSees
	text := 0
	add := func(p string) {
		if at, ok := slices.BinarySearch(out.paths, p); !ok {
			out.paths = slices.Insert(out.paths, at, p)
			text += len(p) + 1
			out.over = out.over || len(out.paths) > maxGlobs || text > maxGlobText
		}
	}
	take := func(from rustSees) {
		out.over = out.over || from.over
		for _, p := range from.paths {
			add(p)
		}
	}
	if k.fn >= 0 {
		take(gs.scope(rustScopeKey{k.mod, -1}))
	}
	for _, path := range gs.own[k] {
		if out.over = out.over || len(path) > maxPath; out.over {
			break
		}
		segs := strings.Split(strings.TrimPrefix(path, "::"), "::")
		switch segs[0] {
		case "super":
			n := 1
			for n < len(segs) && segs[n] == "super" {
				n++
			}
			rest := segs[n:]
			switch {
			case n <= depth && len(rest) == 0:
				add("self")
				take(gs.scope(rustScopeKey{strings.Join(mod[:depth-n], "::"), -1}))
			case n == depth:
				add("self::" + strings.Join(rest, "::"))
			case n == depth+1:
				add(strings.Join(append([]string{"super"}, rest...), "::"))
			}
		case "self":
			if depth == 0 && len(segs) > 1 {
				add(path)
			}
		default:
			if depth == 0 && gs.t.childMods[segs[0]] {
				add("self::" + path)
			} else {
				add(strings.TrimPrefix(path, "::"))
			}
		}
	}
	if out.over {
		out.paths = nil
	}
	gs.seen[k] = out
	return out
}

// rustBound adds the names that n, a function, binds: in its parameters, let, if let,
// match, for and closure patterns, and the functions declared inside it. A call of such a
// name is not a call of what a glob brings in. It takes one of steps for each node and ends
// when none is left.
func (t *tsx) rustBound(n *tsn, out map[string]bool, steps *int) {
	var names func(p *tsn)
	names = func(p *tsn) {
		if p.kind == "identifier" || p.kind == "shorthand_field_identifier" {
			out[t.text(p)] = true
		}
		for _, k := range p.kids {
			*steps--
			if k.field != "condition" {
				names(k)
			}
		}
	}
	var walk func(p *tsn)
	walk = func(p *tsn) {
		for _, k := range p.kids {
			if *steps--; *steps <= 0 {
				return
			}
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
