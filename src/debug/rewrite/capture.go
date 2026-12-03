package rewrite

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
)

// maxVars is the most values one site captures, the nearest first, so a long function
// does not grow a long guard.
const maxVars = 8

// tinfo is what the type checker knew of a package.
type tinfo struct {
	pkg  *types.Package
	info *types.Info
}

// capVar is one value a guard passes to Hit: its name as the debugger shows it and the
// Go expression that builds its typed slot.
type capVar struct {
	name string
	expr string
}

func varNames(vs []capVar) []string {
	if len(vs) == 0 {
		return nil
	}
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = v.name
	}
	return out
}

// check type-checks the files of one package. Any error gives nil: a guard that names a
// variable must be sure of its type, and a half-checked package is not sure of any.
func check(fset *token.FileSet, files []*ast.File, o Options) *tinfo {
	info := &types.Info{Scopes: map[ast.Node]*types.Scope{}}
	bad := false
	conf := types.Config{Importer: o.Importer, GoVersion: o.GoVersion, Error: func(error) { bad = true }}
	pkg, _ := conf.Check(o.Path, fset, files, info)
	if bad || pkg == nil {
		return nil
	}
	return &tinfo{pkg: pkg, info: info}
}

// scopeOf is the scope of a function: its receiver, parameters and results.
func (w *walker) scopeOf(ft *ast.FuncType) *types.Scope {
	if w.ti == nil {
		return nil
	}
	return w.ti.info.Scopes[ft]
}

// capture lists the values in scope at pos, inside the function being walked, that a site
// can copy without making anything escape when the site is off:
//
//   - integers, floats, bools and strings (and types built on them) by value, in the
//     typed slot probe.Int64, Float, Bool or String;
//   - slices, maps and channels by length, as "name.len", never the elements.
//
// A pointer, a struct, an interface or a function is left out: handing one to Hit as
// an any would make what it points to escape to the heap in every run, probed or not
// (checked with -gcflags=-m, rewrite_test.go).
func (w *walker) capture(pos token.Pos) []capVar {
	if w.ti == nil || w.fscope == nil {
		return nil
	}
	sc := w.ti.pkg.Scope().Innermost(pos)
	var out []capVar
	seen := map[string]bool{}
	for ; sc != nil && len(out) < maxVars; sc = sc.Parent() {
		for _, name := range sc.Names() {
			obj := sc.Lookup(name)
			// A name declared after pos is not in scope yet, and hides nothing.
			if name == "_" || seen[name] || len(out) >= maxVars || !obj.Pos().IsValid() || obj.Pos() >= pos {
				continue
			}
			seen[name] = true // an inner name hides an outer one of the same name
			v, ok := obj.(*types.Var)
			if !ok || v.IsField() {
				continue
			}
			if e, label, ok := w.slot(name, v.Type(), pos); ok {
				out = append(out, capVar{name: label, expr: e})
			}
		}
		if sc == w.fscope {
			break
		}
	}
	return out
}

// slot is the expression that copies a variable called name, of type t, into its typed
// slot, and the name the debugger shows. ok is false for a type left out.
func (w *walker) slot(name string, t types.Type, pos token.Pos) (expr, label string, ok bool) {
	q := strconv.Quote(name)
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Info()&types.IsBoolean != 0:
			return fmt.Sprintf("_ahtoprobe.Bool("+q+", bool(%s))", name), name, w.free("bool", pos)
		case u.Info()&types.IsInteger != 0 && u.Kind() != types.Uintptr:
			return fmt.Sprintf("_ahtoprobe.Int64("+q+", int64(%s))", name), name, w.free("int64", pos)
		case u.Info()&types.IsFloat != 0:
			return fmt.Sprintf("_ahtoprobe.Float("+q+", float64(%s))", name), name, w.free("float64", pos)
		case u.Info()&types.IsString != 0:
			return fmt.Sprintf("_ahtoprobe.String("+q+", string(%s))", name), name, w.free("string", pos)
		}
	case *types.Slice, *types.Map, *types.Chan:
		return fmt.Sprintf("_ahtoprobe.Int("+strconv.Quote(name+".len")+", len(%s))", name), name + ".len", w.free("len", pos)
	}
	return "", "", false
}

// free says whether the predeclared identifier id means what it does in the universe at
// pos, that is, no variable or type of the program has taken the name.
func (w *walker) free(id string, pos token.Pos) bool {
	sc := w.ti.pkg.Scope().Innermost(pos)
	_, obj := sc.LookupParent(id, pos)
	return obj != nil && obj.Parent() == types.Universe
}
