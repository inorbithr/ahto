package source

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/query"
)

// explain_symbol as it is called: one name or several, with the code of the definitions
// when section asks for it. explainSymbol builds the answer of one name.

const (
	// maxExplainNames is the most names one call answers.
	maxExplainNames = 8
	// The code section holds the first maxCodeDefs definitions of a name, maxCodeDefLines
	// lines and maxCodeDefBytes bytes of each, and maxCodeLines lines in the whole answer.
	maxCodeDefs     = 5
	maxCodeDefLines = 120
	maxCodeDefBytes = 16 << 10
	maxCodeLines    = 400
	// explainForm is in explain_symbol's version: it changes with the form of the answer or what it counts,
	// so an answer kept in an older form is not served.
	explainForm = "3\x00"
)

// explainVersion is what explain_symbol's kept answers are of, beside the repository.
func (s *Server) explainVersion(repo string) string {
	return explainForm + s.feedsVersion(repo) + "\x00" + s.comingVersion(repo)
}

// explain is the query of explain_symbol. One name is explainSymbol's query as it is.
// Several names are those queries, each under a symbol row with the name, one following the other
// (query.Named.Next).
func (s *Server) explain(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
	if err := r.IndexNear(ctx, c); err != nil {
		return query.Named{}, err
	}
	names, err := explainNames(ctx, r, c, call.Args["name"])
	if err != nil {
		return query.Named{}, err
	}
	if len(names) > maxExplainNames {
		return query.Named{}, status.Errorf(codes.InvalidArgument, "explain_symbol takes at most %d names at once, and name holds %d; ask for the others in another call", maxExplainNames, len(names))
	}
	calls := []function.BuiltinCall{call}
	if len(names) > 0 {
		calls = make([]function.BuiltinCall, len(names))
		for i, n := range names {
			calls[i] = withArg(call, "name", n)
		}
	}
	several := len(calls) > 1
	for _, one := range calls {
		if _, _, _, err := symbolName(one); err != nil {
			return query.Named{}, err
		}
	}
	unread := unreadHint(ctx, r, c)
	ps := make([]*parts, len(calls))
	sels := make([]string, len(calls))
	free := func() {
		for _, p := range ps {
			if p != nil {
				p.free()
			}
		}
	}
	var defs [][][]any
	if several {
		want, err := sectionsOf(call)
		if err != nil {
			return query.Named{}, err
		}
		if readsDefs(want) {
			if defs, err = readAllDefs(ctx, r, c, calls); err != nil {
				return query.Named{}, err
			}
		}
	}
	// Each name's parts are built at once: most of the time is the reads of its definitions.
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for i, one := range calls {
		ps[i] = &parts{tables: r.HeadTables(c), ordered: several, unread: unread}
		if defs != nil {
			ps[i].defs = defs[i]
		}
		g.Go(func() (err error) {
			sels[i], _, err = explainSymbol(gctx, r, c, one, ps[i])
			return err
		})
	}
	if err := g.Wait(); err != nil {
		free()
		return query.Named{}, err
	}
	// The code is read one name after the other: the names asked first get the lines.
	lines := maxCodeLines
	for _, p := range ps {
		if err := s.addCode(ctx, r, c, p, &lines); err != nil {
			free()
			return query.Named{}, err
		}
	}
	if !several {
		return query.Named{SQL: ps[0].with(sels[0]), Args: ps[0].args, Release: free}, nil
	}
	// Each name is a query of its own: in one query the engine computes all names at once and
	// needs the memory of all of them (turns.each).
	qs := make([]query.Named, len(ps))
	for i, p := range ps {
		sql := "SELECT section, path, line, name, detail, matched FROM (\nSELECT 0 AS k, 'symbol' AS section, NULL::VARCHAR AS path, NULL::BIGINT AS line, " +
			duckdb.QuoteText(calls[i].Args["name"]) + " AS name, NULL::VARCHAR AS detail, NULL::VARCHAR AS matched, 0 AS o, 0 AS rn\nUNION ALL\nSELECT 1, * FROM (" + sels[i] + ")"
		if i == len(ps)-1 && len(listItems(call.Args["section"])) == 0 {
			sql += "\nUNION ALL\nSELECT 2, 'sections', NULL, NULL, NULL, " + duckdb.QuoteText(sectionsHint) + ", NULL, 0, 0"
		}
		qs[i] = query.Named{SQL: p.with(sql + "\n) ORDER BY k, o, rn"), Args: p.args, Release: p.free}
	}
	first := qs[0]
	first.Next, first.Release = qs[1:], free
	return first, nil
}

// explainNames is the names that text asks for, each once. The title of a test is a symbol's name
// too, with spaces and commas in it: a symbol of the tree at c named as the whole text is the one
// asked for, and only else is the text a list.
func explainNames(ctx context.Context, r *query.Repo, c git.OID, text string) ([]string, error) {
	var names []string
	for _, n := range listItems(text) {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	whole := strings.TrimSpace(text)
	if len(names) == 0 || names[0] == whole || !utf8.ValidString(whole) || strings.Contains(whole, "\x00") {
		return names, nil
	}
	is := false
	if oids, ok := r.HeadUses(c, query.UseSymbols, whole); ok {
		is = len(oids) > 0
	} else {
		p := &parts{tables: r.HeadTables(c)}
		defer p.free()
		if err := files(ctx, r, c, p, false, ""); err != nil {
			return nil, err
		}
		if err := r.Each(ctx, p.with(`SELECT EXISTS (SELECT 1 FROM f JOIN symbols s ON s.blob_oid = f.oid WHERE s.name = ?)`), append(p.args, whole), func(row []any) error {
			is, _ = row[0].(bool)
			return nil
		}); err != nil {
			return nil, err
		}
	}
	if is {
		return []string{whole}, nil
	}
	return names, nil
}

// withArg is call with the argument name set to value; call's own map is left as it is.
func withArg(call function.BuiltinCall, name, value string) function.BuiltinCall {
	call.Args = maps.Clone(call.Args)
	if call.Args == nil {
		call.Args = map[string]string{}
	}
	call.Args[name] = value
	return call
}

// codeDecl is a definition whose lines the code section holds.
type codeDecl struct {
	path, name, blob string
	start, end       int64
}

// defCols are the columns of d (addSymbols) and their types.
var defCols = [][2]string{{"path", "VARCHAR"}, {"dir", "VARCHAR"}, {"blob_oid", "VARCHAR"}, {"idx", "INTEGER"}, {"kind", "VARCHAR"}, {"name", "VARCHAR"},
	{"container", "VARCHAR"}, {"start_line", "BIGINT"}, {"line", "BIGINT"}, {"end_line", "BIGINT"}, {"signature", "VARCHAR"}, {"body_hash", "VARCHAR"},
	{"doc", "VARCHAR"}, {"exported", "BOOLEAN"}, {"outside", "BOOLEAN"}}

// defsOrder is the order of the rows of d.
var defsOrder = `ORDER BY d.kind = 'field', ` + isTest("d.path") + `, d.path, ` + symbolKeys("d.")

// readAllDefs reads the rows of readDefs for the calls in one query: they differ in the name
// alone, and most of the time of a read of one name is the engine planning it. A call has no rows here,
// and reads its own, when its name needs a rule of its own (Type.Method) or the files that declare
// it are not known, and so do all when that leaves a single one.
func readAllDefs(ctx context.Context, r *query.Repo, c git.OID, calls []function.BuiltinCall) ([][][]any, error) {
	of := make(map[string]int, len(calls))
	var h headBlobs
	var names []string
	var container string // the one of all names read here
	rule := "name"
	for i, call := range calls {
		name, in, fromName, err := symbolName(call)
		if err != nil {
			return nil, err
		}
		one := usesOfName(r, c, name)(query.UseSymbols)
		if fromName || !one.ok || len(names) > 0 && in != container {
			continue
		}
		container = in
		if in != "" {
			rule = "container"
		}
		of[name], names = i, append(names, name)
		h.oids = append(h.oids, one.oids...)
	}
	all := make([][][]any, len(calls))
	if len(names) < 2 {
		return all, nil
	}
	slices.Sort(h.oids)
	h.oids, h.ok = slices.Compact(h.oids), true
	p := &parts{tables: r.HeadTables(c)}
	defer p.free()
	if err := files(ctx, r, c, p, false, ""); err != nil {
		return nil, err
	}
	p.sql("nsb", `SELECT `+nsymCols+` FROM symbols WHERE true`+h.in("blob_oid"))
	p.sql("nsym", `SELECT * FROM nsb WHERE name IN (`+textList(names)+`)`)
	scope, args := inPath("f.path", calls[0]) // the calls have one path
	addSymbols(p, "d", `FROM f JOIN nsym s ON s.blob_oid = f.oid WHERE (? = '' OR ltrim(coalesce(s.container, ''), '*') = ?) AND `+scope+`
QUALIFY row_number() OVER (PARTITION BY s.name ORDER BY s.kind = 'field', `+isTest("f.path")+`, f.path, `+symbolKeys("s.")+`) <= `+strconv.Itoa(maxExplainDefs), append([]any{container, container}, args...)...)
	sel := make([]string, len(defCols))
	for i, col := range defCols {
		sel[i] = "d." + col[0]
	}
	err := r.Each(ctx, p.with(`SELECT `+strings.Join(sel, ", ")+` FROM d
`+defsOrder), p.args, func(row []any) error {
		name, _ := row[5].(string)
		i := of[name]
		all[i] = append(all[i], append([]any{rule}, row...))
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, i := range of {
		if all[i] == nil { // no definition
			all[i] = [][]any{append([]any{rule}, make([]any, len(defCols))...)}
		}
	}
	return all, nil
}

// maxFixedDefs is the most bytes of definitions readDefs writes into the query: reading them there
// takes time too.
const maxFixedDefs = 32 << 10

// readDefs reads rule and d, the definitions of the name, once: it answers what the rest of the
// query is shaped by, sets p.decls, and puts the rows themselves in place of the parts addRule and
// addDefinitions added: those of p after the first n, their arguments after the first args. They were read three times for one answer:
// for the lines of the code, for the languages, and in the query.
func readDefs(ctx context.Context, r *query.Repo, p *parts, n, args int) (defFacts, error) {
	var (
		facts  defFacts
		b      strings.Builder
		sel    []string
		rule   string
		fixed  = true
		rows   int
		inJS   = func(ext string) bool { return slices.Contains(filerole.JSExts, ext) }
		inRust = func(ext string) bool { return slices.Contains(filerole.RustExts, ext) }
	)
	for _, c := range defCols {
		sel = append(sel, "d."+c[0])
	}
	read := func(row []any) error {
		rule, _ = row[0].(string)
		at, ok := row[1].(string)
		if !ok {
			return nil // no definition
		}
		text := func(col int) string { s, _ := row[col].(string); return s }
		num := func(col int) int64 { v, _ := row[col].(int64); return v }
		member := row[7] != nil
		name := text(6)
		if member {
			name = text(7) + "." + name
		}
		p.decls = append(p.decls, codeDecl{path: at, name: name, start: num(8), end: num(10), blob: text(3)})
		if !slices.Contains(facts.paths, at) {
			facts.paths = append(facts.paths, at)
		}
		ext := path.Ext(at)
		facts.rs, facts.js = facts.rs || !member && inRust(ext), facts.js || !member && inJS(ext)
		if fixed = fixed && b.Len() <= maxFixedDefs; !fixed {
			return nil
		}
		if rows++; rows > 1 {
			b.WriteString(", ")
		}
		for i, v := range row[1:] {
			b.WriteString([]string{"(", ", "}[min(i, 1)])
			switch v := v.(type) {
			case nil:
				b.WriteString("NULL")
			case string:
				fixed = fixed && !strings.Contains(v, "\x00")
				b.WriteString(duckdb.QuoteText(v))
			default:
				fmt.Fprint(&b, v)
			}
		}
		b.WriteString(")")
		return nil
	}
	var err error
	if p.defs != nil {
		for _, row := range p.defs {
			_ = read(row) // it answers no error
		}
	} else {
		err = r.Each(ctx, p.with(`SELECT rule.rule, `+strings.Join(sel, ", ")+` FROM rule LEFT JOIN d ON true
`+defsOrder), p.args, read)
	}
	if err != nil || !fixed || b.Len() > maxFixedDefs {
		return facts, err
	}
	// nsym stays, and its one argument: the history reads the name's older versions from it.
	n += slices.Index(p.names[n:], "nsym") + 1
	p.names, p.ctes, p.args = p.names[:n], p.ctes[:n], p.args[:args+1]
	p.sql("rule", "SELECT "+duckdb.QuoteText(rule)+" AS rule")
	names, casts := make([]string, len(defCols)), make([]string, len(defCols))
	for i, c := range defCols {
		names[i], casts[i] = c[0], c[0]+"::"+c[1]+" AS "+c[0]
		if rows == 0 {
			casts[i] = "NULL::" + c[1] + " AS " + c[0]
		}
	}
	if rows == 0 {
		p.sql("d", "SELECT "+strings.Join(casts, ", ")+" WHERE false")
	} else {
		p.sql("d", "SELECT "+strings.Join(casts, ", ")+" FROM (VALUES "+b.String()+") v("+strings.Join(names, ", ")+")")
	}
	return facts, nil
}

// addCode adds the code rows of p's definitions to its u, from the file texts that
// source_get_file answers, taking their lines from left.
func (s *Server) addCode(ctx context.Context, r *query.Repo, c git.OID, p *parts, left *int) error {
	if len(p.decls) == 0 {
		return nil
	}
	st, release, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	head, err := r.Head(ctx, "commit")
	if err != nil {
		return StatusOf(err)
	}
	text := s.blobTexts(ctx, st, r, c, c == head)
	decls := p.decls[:min(len(p.decls), maxCodeDefs)]
	var u strings.Builder
	for i, d := range decls {
		var data []byte
		if *left > 0 { // with no lines left the file is not read
			data = text(d.path, d.blob)
		}
		body := codeOf(data, d, left)
		if i == len(decls)-1 && len(p.decls) > len(decls) {
			atLeast := ""
			if len(p.decls) == maxExplainDefs {
				atLeast = "at least "
			}
			body += fmt.Sprintf("\n... %s%d more definition(s) not shown; narrow with path or container", atLeast, len(p.decls)-len(decls))
		}
		u.WriteString("\n  UNION ALL SELECT " + strconv.Itoa(oCode) + ", 'code', ?, " + strconv.FormatInt(d.start, 10) + ", ?, ?, " + strconv.Itoa(i+1))
		p.args = append(p.args, d.path, d.name, body)
	}
	// u is the last part, so its new arguments are the last ones.
	p.ctes[len(p.ctes)-1] += u.String()
	return nil
}

// codeOf is the lines of d in data, at most maxCodeDefLines, maxCodeDefBytes and left of
// them, which it takes from left. A cut one says where the rest is. An e-mail address in
// it is masked, as in every answer of a built-in.
func codeOf(data []byte, d codeDecl, left *int) string {
	for n := d.start; n > 1 && len(data) > 0; n-- {
		data = data[lineEnd(data):]
	}
	size, lines := 0, 0
	for rest := data; int64(lines) <= d.end-d.start && lines < min(maxCodeDefLines, *left) && len(rest) > 0; lines++ {
		n := lineEnd(rest)
		if size+n > maxCodeDefBytes {
			break
		}
		size, rest = size+n, rest[n:]
	}
	*left -= lines
	body := strings.TrimSuffix(string(data[:size]), "\n")
	switch {
	case len(data) == 0:
		return fmt.Sprintf("... not read; read %s lines %d-%d with source_get_file", d.path, d.start, d.end)
	case !utf8.ValidString(body):
		return fmt.Sprintf("... not UTF-8 text; %s lines %d-%d", d.path, d.start, d.end)
	}
	body = query.HideEmails(body)
	if total := d.end - d.start + 1; int64(lines) < total {
		if lines > 0 {
			body += "\n"
		}
		body += fmt.Sprintf("... cut: %d of %d lines; read %s lines %d-%d with source_get_file", lines, total, d.path, d.start+int64(lines), d.end)
	}
	return body
}

// lineEnd is the length of the first line of data with its newline.
func lineEnd(data []byte) int {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1
	}
	return len(data)
}

// blobTexts answers the text of a file of r at commit c, by its path and blob: at the head
// from the code index once that is built, with no call to git; else from each distinct
// blob once. A blob that cannot be read is answered empty.
func (s *Server) blobTexts(ctx context.Context, st *state, r *query.Repo, c git.OID, atHead bool) func(path, blob string) []byte {
	var (
		x      *codeIndex
		looked bool
		dir    string
		texts  map[string][]byte // read from git, only for the files the index does not hold
	)
	return func(path, blob string) []byte {
		if atHead && !looked {
			x, _ = s.codeIndex(ctx, st, r, c, false)
			looked = true
		}
		if b, ok := x.textOf(path); ok {
			return b
		}
		if blob == "" {
			return nil
		}
		if texts == nil {
			d, err := st.engine.MirrorDir(r.Row.RepoID)
			if err != nil {
				return nil
			}
			dir, texts = d, map[string][]byte{}
		}
		b, ok := texts[blob]
		if !ok {
			var err error
			if b, err = s.blobs.read(ctx, s, r.Row.RepoID, dir, git.OID(blob), 0); err != nil {
				s.logger.Debug().Err(err).Str("repo", r.Row.RepoID).Msg("source: could not read a symbol's blob")
			}
			texts[blob] = b
		}
		return b
	}
}
