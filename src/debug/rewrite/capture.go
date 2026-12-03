package rewrite

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"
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
//   - slices, maps and channels by length, as "name.len", never the elements;
//   - an error (a static type that has Error) as its type and Error() text, in
//     probe.Err, nil when it is nil;
//   - a struct that holds no pointer, slice, map, interface or func, in probe.Any, so
//     its fields (unexported ones too) are read by reflection within probe.MaxDepth and
//     the hit's byte budget. A struct over maxStructBytes is left out;
//   - a pointer to such a plain value (or a number, string, array), copied in probe.Ptr,
//     nil when it is nil; a pointer to anything else by type only, in probe.Ref;
//   - an interface (but error) by dynamic type only, in probe.Type, and a func by type
//     only, in probe.Func.
//
// Ptr, Ref, Type and Func are generic or take their value in a parameter that does not
// escape, so even a site that is off adds no heap move (checked with -gcflags=-m,
// rewrite_test.go). A struct that holds a pointer, slice, map, interface or func is still
// left out of Any, which would leak what those point to; instead it is a probe.Group of
// the typed slots of its fields (and the pointee of a pointer to one, read through
// probe.Deref), built the same way, recursively, up to maxFieldDepth structs and maxSlots
// slots; the hit then cuts it to probe.MaxDepth and its byte budget.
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
	budget := maxSlots
	return w.slotOf(name, name, t, pos, 0, &budget)
}

// maxSlots is the most typed slots one variable's fields add to a guard.
const maxSlots = 64

// maxFieldDepth is how many structs deep a guard reads fields, the same as probe.MaxDepth
// (checked in rewrite_test.go); a struct deeper than that is shown by type.
const maxFieldDepth = 3

// slotOf is slot for the Go expression x (a variable, or a field of one) shown as name.
// depth counts the struct levels above it and budget the slots still allowed.
func (w *walker) slotOf(name, x string, t types.Type, pos token.Pos, depth int, budget *int) (expr, label string, ok bool) {
	if *budget <= 0 {
		return "", "", false
	}
	*budget--
	q := strconv.Quote(name)
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Info()&types.IsBoolean != 0:
			return fmt.Sprintf("_ahtoprobe.Bool("+q+", bool(%s))", x), name, w.free("bool", pos)
		case u.Info()&types.IsInteger != 0 && u.Kind() != types.Uintptr:
			return fmt.Sprintf("_ahtoprobe.Int64("+q+", int64(%s))", x), name, w.free("int64", pos)
		case u.Info()&types.IsFloat != 0:
			return fmt.Sprintf("_ahtoprobe.Float("+q+", float64(%s))", x), name, w.free("float64", pos)
		case u.Info()&types.IsString != 0:
			return fmt.Sprintf("_ahtoprobe.String("+q+", string(%s))", x), name, w.free("string", pos)
		}
	case *types.Slice, *types.Map, *types.Chan:
		return fmt.Sprintf("_ahtoprobe.Int("+strconv.Quote(name+".len")+", len(%s))", x), name + ".len", w.free("len", pos)
	case *types.Interface:
		if types.Implements(t, errorIface) {
			return fmt.Sprintf("_ahtoprobe.Err("+q+", error(%s))", x), name, w.free("error", pos)
		}
		return fmt.Sprintf("_ahtoprobe.Type("+q+", any(%s))", x), name, w.free("any", pos)
	case *types.Pointer:
		if _, isNamed := t.(*types.Named); isNamed {
			return "", "", false // a named pointer type cannot be inferred by Ptr's *T
		}
		e := u.Elem()
		if plain(e) && stdSizes.Sizeof(e) <= maxStructBytes {
			return fmt.Sprintf("_ahtoprobe.Ptr("+q+", %s)", x), name, true
		}
		if st, isStruct := e.Underlying().(*types.Struct); isStruct && depth < maxFieldDepth && stdSizes.Sizeof(st) <= maxStructBytes {
			// The fields of the pointee, read through Deref so a nil pointer does not panic.
			if kids, ok := w.fields(st, fmt.Sprintf("_ahtoprobe.Deref(%s)", x), pos, depth, budget); ok {
				return fmt.Sprintf("_ahtoprobe.Group("+q+", %s == nil, %s)", x, kids), name, true
			}
		}
		return fmt.Sprintf("_ahtoprobe.Ref("+q+", %s)", x), name, true
	case *types.Signature:
		return fmt.Sprintf("_ahtoprobe.Func("+q+", %s, %s != nil)", x, x), name, true
	case *types.Struct:
		if plain(u) && stdSizes.Sizeof(u) <= maxStructBytes {
			return fmt.Sprintf("_ahtoprobe.Any("+q+", %s)", x), name, true
		}
		if depth >= maxFieldDepth {
			// Deeper than a hit reads: its type only, a constant.
			return fmt.Sprintf("_ahtoprobe.String("+q+", %s)", strconv.Quote(types.TypeString(t, types.RelativeTo(w.ti.pkg)))), name, w.free("string", pos)
		}
		if kids, ok := w.fields(u, x, pos, depth, budget); ok {
			return fmt.Sprintf("_ahtoprobe.Group("+q+", false, %s)", kids), name, true
		}
	}
	return "", "", false
}

// fields is the comma-separated typed slots of the fields of the struct st read
// from the expression x, one per field a guard can name: a field of another package must be
// exported. ok is false when there is no field to show.
func (w *walker) fields(st *types.Struct, x string, pos token.Pos, depth int, budget *int) (string, bool) {
	here := w.ti.pkg
	var kids []string
	for f := range st.Fields() {
		if f.Name() == "_" || !f.Exported() && f.Pkg() != here {
			continue
		}
		if e, _, ok := w.slotOf(f.Name(), x+"."+f.Name(), f.Type(), pos, depth+1, budget); ok {
			kids = append(kids, e)
		}
	}
	return strings.Join(kids, ", "), len(kids) > 0
}

// maxStructBytes is the largest struct a site copies by value.
const maxStructBytes = 1024

var (
	stdSizes   = &types.StdSizes{WordSize: 8, MaxAlign: 8}
	errorIface = types.Universe.Lookup("error").Type().Underlying().(*types.Interface) //nolint:forcetypeassert // error is an interface
)

// plain says whether t holds only values: numbers, bools, strings, arrays and structs of
// them. Copying such a value into an any moves nothing else to the heap. time.Time
// counts: its location is never on a stack.
func plain(t types.Type) bool {
	if n, ok := t.(*types.Named); ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "time" && n.Obj().Name() == "Time" {
		return true
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		return u.Kind() != types.UnsafePointer && u.Info()&types.IsUntyped == 0
	case *types.Array:
		return plain(u.Elem())
	case *types.Struct:
		for f := range u.Fields() {
			if !plain(f.Type()) {
				return false
			}
		}
		return true
	}
	return false
}

// free says whether the predeclared identifier id means what it does in the universe at
// pos, that is, no variable or type of the program has taken the name.
func (w *walker) free(id string, pos token.Pos) bool {
	sc := w.ti.pkg.Scope().Innermost(pos)
	_, obj := sc.LookupParent(id, pos)
	return obj != nil && obj.Parent() == types.Universe
}
