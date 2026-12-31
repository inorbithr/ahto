package lake

// The parsing tables (atlas/rfc/0004, Analysis tables and Built (Phase 3 for Go and for
// other languages)). ahto parse fills them from the source blobs of the lake, once per distinct blob: every row is
// keyed by blob_oid, whatever path or commit holds the blob. Spans are byte offsets into
// the blob plus 1-based lines.

// Parsing table names.
const (
	TableParseStatus = "parse_status"
	TableSymbols     = "symbols"
	TableImports     = "imports"
	TableSymbolRefs  = "symbol_refs"
	TableCalls       = "calls"
	TableComments    = "comments"
	TableSyntaxNodes = "syntax_nodes"
)

// Parse statuses.
const (
	ParseOK               = "ok"
	ParseSyntaxError      = "syntax_error"
	ParseSkippedSize      = "skipped_size"
	ParseSkippedGenerated = "skipped_generated"
	ParseSkippedLanguage  = "skipped_language"
)

// ParseStatusRow is a row of parse_status: one per blob that ahto parse looked at, parsed
// or skipped. A blob with a row is in the seen index "parsed" and is not parsed again.
type ParseStatusRow struct {
	BlobOID    string  `parquet:"blob_oid" doc:"the blob"`
	Language   string  `parquet:"language" doc:"the language it was parsed as, a go-enry name such as Go, Rust or TypeScript"`
	Parser     string  `parquet:"parser" doc:"the parser and ahto's extraction version, such as go/parser go1.27.4 v1 or tree-sitter v0.25.0 tree-sitter-rust v0.24.2 v1"`
	Status     string  `parquet:"status,dict" doc:"ok, syntax_error, skipped_size or skipped_generated"`
	Errors     int32   `parquet:"errors" doc:"syntax errors the parser reported; the rows hold what it recovered"`
	Error      *string `parquet:"error,optional" doc:"the first syntax error, else NULL"`
	Bytes      int64   `parquet:"bytes" doc:"the blob's size"`
	Nodes      int64   `parquet:"nodes" doc:"syntax nodes in the tree, 0 when skipped"`
	DurationUS int64   `parquet:"duration_us" doc:"time to parse and extract, microseconds"`
	RunID      string  `parquet:"run_id" doc:"the run that parsed it"`
}

// SymbolRow is a row of symbols: a declaration at package level, a method, or a field or
// method of a declared struct or interface type.
type SymbolRow struct {
	BlobOID       string  `parquet:"blob_oid,dict" doc:"the blob"`
	Idx           int32   `parquet:"idx,delta" doc:"the symbol's order in the file, from 0"`
	Kind          string  `parquet:"kind,dict" doc:"function, method, type, interface, struct, constant, variable, field or interface_method"`
	Name          string  `parquet:"name,dict" doc:"the declared name"`
	Container     *string `parquet:"container,optional,dict" doc:"the receiver type or class of a method, the type of a field, else NULL"`
	StartByte     int32   `parquet:"start_byte,delta" doc:"start of the declaration, doc comment included"`
	EndByte       int32   `parquet:"end_byte,delta" doc:"end of the declaration"`
	StartLine     int32   `parquet:"start_line,delta" doc:"line of start_byte"`
	EndLine       int32   `parquet:"end_line,delta" doc:"line of end_byte"`
	NameStartByte int32   `parquet:"name_start_byte,delta" doc:"start of the name"`
	NameLine      int32   `parquet:"name_line,delta" doc:"line of name_start_byte: the declaration's own line, after its doc comment and any attributes, annotations or decorators; NULL in rows of an older parse"`
	Exported      bool    `parquet:"exported" doc:"visible outside its file or package: Go upper-case, pub, export, public, not static or underscored, by language"`
	Signature     *string `parquet:"signature,optional,dict" doc:"the parameters and results of a function or method as written, whitespace collapsed"`
	BodyHash      *string `parquet:"body_hash,optional,dict" doc:"FNV-1a 64 of the body (function body, type, or values) with whitespace runs collapsed, hex"`
	Doc           *string `parquet:"doc,optional,dict" doc:"the doc comment text, else NULL"`
}

// ImportRow is a row of imports: one import spec.
type ImportRow struct {
	BlobOID   string  `parquet:"blob_oid,dict" doc:"the blob"`
	Idx       int32   `parquet:"idx,delta" doc:"the import's order in the file, from 0"`
	Path      string  `parquet:"path,dict" doc:"the import path, unquoted; as written, quotes included, when unquoting fails or gives bytes that are not UTF-8"`
	Alias     *string `parquet:"alias,optional,dict" doc:"the name written before the path (a name, _ or .), else NULL"`
	Name      string  `parquet:"name,dict" doc:"the name the file uses for the package: the alias, else the path's last element without a /vN suffix"`
	StartByte int32   `parquet:"start_byte,delta" doc:"start of the spec"`
	EndByte   int32   `parquet:"end_byte,delta" doc:"end of the spec"`
	StartLine int32   `parquet:"start_line,delta" doc:"line of start_byte"`
	Kind      *string `parquet:"kind,optional,dict" doc:"NULL for an import; Swift: test_fn (a @Test or XCTest method); Dart: export (an export directive), part and part_of; Rust: pub_use (a plain pub use), mod or pub_mod (an out-of-line mod x;, path self::x, private or plain pub); test_fn, test_macro, test_macro_def (a macro_rules! that writes tests; Name is the macro) and test_macro_call (an invocation of it; Path is the macro, Name the test it makes or empty), test_macro_tpl (one per test fn of a test_macro_def: Path the macro, Name the test name with {0} to {3} for the invocation's arguments, Alias the count of arguments the macro takes) and test_macro_use (an item-level invocation of a macro not defined in the file: Path the macro, Name its arguments joined by the unit separator); NULL in rows of an older parse"`
}

// SymbolRefRow is a row of symbol_refs: a use of a name that is not a local variable, a
// predeclared name or a call (calls holds those).
type SymbolRefRow struct {
	BlobOID         string  `parquet:"blob_oid,dict" doc:"the blob"`
	Idx             int32   `parquet:"idx,delta" doc:"the reference's order in the file, from 0"`
	Kind            string  `parquet:"kind,dict" doc:"type (a name in a type position) or value"`
	Name            string  `parquet:"name,dict" doc:"the name used"`
	Qualifier       *string `parquet:"qualifier,optional,dict" doc:"the package name of pkg.Name, else NULL"`
	ImportPath      *string `parquet:"import_path,optional,dict" doc:"the import path the qualifier names, else NULL"`
	StartByte       int32   `parquet:"start_byte,delta" doc:"start of the name (of pkg.Name: of pkg)"`
	EndByte         int32   `parquet:"end_byte,delta" doc:"end of the name"`
	StartLine       int32   `parquet:"start_line,delta" doc:"line of start_byte"`
	Resolution      string  `parquet:"resolution,dict" doc:"same_file (a symbol of this blob), import (pkg.Name) or none (another file of the package or a dot import)"`
	TargetSymbolIdx *int32  `parquet:"target_symbol_idx,optional,dict" doc:"the symbol of same_file, else NULL"`
	SymbolIdx       *int32  `parquet:"symbol_idx,optional,dict" doc:"the package-level symbol the reference is inside, else NULL"`
}

// CallRow is a row of calls: one call expression, a conversion such as T(x) included,
// since only a type checker tells them apart.
type CallRow struct {
	BlobOID         string  `parquet:"blob_oid,dict" doc:"the blob"`
	Idx             int32   `parquet:"idx,delta" doc:"the call's order in the file, from 0"`
	Callee          string  `parquet:"callee,dict" doc:"the called name: f of f(), Sel of x.Sel(); empty for a call of another expression"`
	Qualifier       *string `parquet:"qualifier,optional,dict" doc:"x of x.Sel() when x is a name or a chain of names (s.rt of s.rt.Run()), else NULL"`
	ImportPath      *string `parquet:"import_path,optional,dict" doc:"the import path when the qualifier is an import name; of a Rust call of resolution none, the glob uses its scope sees, comma separated; else NULL"`
	Resolution      string  `parquet:"resolution,dict" doc:"same_file, import, local (the name or qualifier is a local variable), predeclared, value (a method call on a value with no plain name, such as f().x()), or none"`
	TargetSymbolIdx *int32  `parquet:"target_symbol_idx,optional,dict" doc:"the called symbol of same_file, else NULL"`
	CallerIdx       *int32  `parquet:"caller_idx,optional,dict" doc:"the function or method symbol the call is in, else NULL"`
	Args            int32   `parquet:"args,dict" doc:"arguments written"`
	StartByte       int32   `parquet:"start_byte,delta" doc:"start of the call"`
	EndByte         int32   `parquet:"end_byte,delta" doc:"end of the call"`
	StartLine       int32   `parquet:"start_line,delta" doc:"line of start_byte"`
	ReceiverType    *string `parquet:"receiver_type,optional,dict" doc:"Swift: what the source says of the type of the local value the call is on: T (written, a cast or T(...)) or make() (the value that make returns); else NULL, also in rows of an older parse"`
}

// CommentRow is a row of comments: one // or /* */ comment.
type CommentRow struct {
	BlobOID   string  `parquet:"blob_oid,dict" doc:"the blob"`
	Idx       int32   `parquet:"idx,delta" doc:"the comment's order in the file, from 0"`
	Kind      string  `parquet:"kind,dict" doc:"line or block"`
	StartByte int32   `parquet:"start_byte,delta" doc:"start of the comment"`
	EndByte   int32   `parquet:"end_byte,delta" doc:"end of the comment"`
	StartLine int32   `parquet:"start_line,delta" doc:"line of start_byte"`
	EndLine   int32   `parquet:"end_line,delta" doc:"line of end_byte"`
	Text      *string `parquet:"text,optional,dict" doc:"the comment as written, markers included, when valid UTF-8"`
	TextRaw   []byte  `parquet:"text_raw,optional" doc:"the comment bytes when not valid UTF-8"`
	Directive bool    `parquet:"directive" doc:"a //go: or //line directive, or a // +build or //export line"`
	SymbolIdx *int32  `parquet:"symbol_idx,optional,dict" doc:"the symbol whose doc comment this is, else NULL"`
}

// SyntaxNodeRow is a row of syntax_nodes: one go/ast node, in the delta layout the owner
// chose on 2026-11-23. A blob's rows are written together, in preorder, in one file, so
// the row order gives node_idx back; the syntax_tree view rebuilds node_idx, parent_idx,
// start_byte and end_byte with window functions (atlas/rfc/0004, Built (Phase 3 for Go)).
type SyntaxNodeRow struct {
	BlobOID     string  `parquet:"blob_oid,dict" doc:"the blob"`
	ParentDelta int32   `parquet:"parent_delta,dict" doc:"node_idx minus the parent's node_idx, 0 for the root File"`
	StartDelta  int32   `parquet:"start_delta,dict" doc:"start byte minus the previous node's start byte, 0 for the root File (it spans the blob); negative after a doc comment"`
	Len         int32   `parquet:"len,dict" doc:"end byte minus start byte"`
	Depth       int32   `parquet:"depth,dict" doc:"0 for the root File, the parent's depth plus 1 otherwise"`
	Kind        string  `parquet:"kind,dict" doc:"the go/ast type, such as FuncDecl, Ident or BasicLit"`
	Name        *string `parquet:"name,optional,dict" doc:"Ident: the name; BasicLit: the literal as written; an operator or keyword for BinaryExpr, UnaryExpr, AssignStmt, IncDecStmt, BranchStmt and GenDecl; else NULL"`
	NameRaw     []byte  `parquet:"name_raw,optional" doc:"the name bytes when not valid UTF-8"`
}

// ParseTables lists the parsing tables in the order ahto parse writes them.
var ParseTables = []string{
	TableParseStatus, TableSymbols, TableImports, TableSymbolRefs, TableCalls, TableComments, TableSyntaxNodes,
}

// The parsing tables join Tables and Rows here, after the tables a crawl writes.
func init() {
	Tables = append(Tables, ParseTables...)
	for t, row := range map[string]any{
		TableParseStatus: ParseStatusRow{}, TableSymbols: SymbolRow{}, TableImports: ImportRow{},
		TableSymbolRefs: SymbolRefRow{}, TableCalls: CallRow{}, TableComments: CommentRow{},
		TableSyntaxNodes: SyntaxNodeRow{},
	} {
		Rows[t] = row
	}
}

// textLen is the bytes of the texts a row holds.
func textLen(texts ...*string) (n int) {
	for _, s := range texts {
		if s != nil {
			n += len(*s)
		}
	}
	return n
}

// textBytes is the text of a row whose table can hold large texts, for TableWriter.
func (r *ParseStatusRow) textBytes() int { return textLen(r.Error) }
func (r *SymbolRow) textBytes() int {
	return len(r.Name) + textLen(r.Container, r.Signature, r.Doc)
}
func (r *ImportRow) textBytes() int { return len(r.Path) + len(r.Name) + textLen(r.Alias) }
func (r *SymbolRefRow) textBytes() int {
	return len(r.Name) + textLen(r.Qualifier, r.ImportPath)
}
func (r *CallRow) textBytes() int {
	return len(r.Callee) + textLen(r.Qualifier, r.ImportPath, r.ReceiverType)
}
func (r *CommentRow) textBytes() int    { return len(r.TextRaw) + textLen(r.Text) }
func (r *SyntaxNodeRow) textBytes() int { return len(r.NameRaw) + textLen(r.Name) }
