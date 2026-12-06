package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"testing"
)

// Every Debugger RPC that reads what agents did (it calls agentAllowed) is denied to MCP
// clients, so a new one cannot reach an agent by being forgotten here.
func TestDebuggerOnlyCoversAgentRPCs(t *testing.T) {
	files, err := filepath.Glob("../src/debug/*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var found int
	for _, f := range files {
		if filepath.Ext(f) != ".go" || len(f) > 8 && f[len(f)-8:] == "_test.go" {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Body == nil || !ast.IsExported(fn.Name.Name) || !callsAgentAllowed(fn.Body) {
				continue
			}
			found++
			if !slices.Contains(debuggerOnly, "debug."+fn.Name.Name) {
				t.Errorf("debug.%s reads agent traffic but MCP clients may call it: add it to debuggerOnly", fn.Name.Name)
			}
		}
	}
	if found < 4 {
		t.Fatalf("found %d agent RPCs in src/debug; the scan is broken", found)
	}
}

func callsAgentAllowed(body *ast.BlockStmt) bool {
	var hit bool
	ast.Inspect(body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "agentAllowed" {
				hit = true
			}
		}
		return !hit
	})
	return hit
}
