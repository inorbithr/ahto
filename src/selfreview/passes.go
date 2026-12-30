package selfreview

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/filerole"
)

// vendoredOrGenerated says whether a row's file is someone else's code or generated: the
// pass would rank it for what no person here can fix. It is the one classifier of every
// pass (src/filerole, the same rules the lake's role column holds): the row's own role
// column when it has one (the lake read the content too), else the path's role.
func vendoredOrGenerated(path string, r Row) bool {
	role := str(r, "role")
	if role == "" {
		role = filerole.Of(path, "", false)
	}
	return role == filerole.Vendor || role == filerole.Generated
}

// SecuritySource is the optional second capability the Risk pass uses: the Security service
// is not a function built-in (src/source/posture.go), so a Caller that can also reach it
// implements this. When a Caller does not, the Risk pass falls back to the hygiene built-ins
// and says so, rather than inventing a signal (RFC 0040).
type SecuritySource interface {
	// Findings lists the security findings for repo at commit `at` ("" = head) as rows with at
	// least: severity (string), rule (string), path (string), line (int), title (string).
	Findings(ctx context.Context, repo, at string) ([]Row, error)
}

// Limits the passes ask the built-ins for. A pass whose list comes back exactly this long may
// have been cut short, so it is not complete (see Result.Complete).
const (
	fnLimit    = 1000 // largest_functions
	apiLimit   = 500  // exported_api
	parseLimit = 100  // parse_errors
	todoLimit  = 200  // todo_comments
)

// senseHotspots composes hot_files (churn) with largest_functions (complexity): a file that is
// both busy and intricate sorts first. Raw = commits * the longest function's length, anchored
// at that function. Neither built-in is reimplemented.
func senseHotspots(ctx context.Context, c Caller, repo, at string, opt Options) ([]Finding, string, bool, error) {
	limit := strconv.Itoa(opt.hotLimit())
	hot, err := c.Builtin(ctx, "hot_files", repo, at, map[string]string{"limit": limit})
	if err != nil {
		return nil, "", false, fmt.Errorf("hot_files: %w", err)
	}
	// Longest function per file, from one largest_functions call over the whole repo.
	fns, err := c.Builtin(ctx, "largest_functions", repo, at, map[string]string{"limit": strconv.Itoa(fnLimit)})
	if err != nil {
		return nil, "", false, fmt.Errorf("largest_functions: %w", err)
	}
	type fn struct {
		name string
		line int
		size float64
	}
	longest := map[string]fn{} // path -> its longest function (largest_functions is longest-first)
	for _, r := range fns {
		p := str(r, "path")
		if _, seen := longest[p]; seen {
			continue // first row for a path is its longest
		}
		longest[p] = fn{name: str(r, "name"), line: int(num(r, "line")), size: num(r, "lines")}
	}
	var out []Finding
	for _, r := range hot {
		path := str(r, "path")
		if vendoredOrGenerated(path, r) {
			continue
		}
		commits := num(r, "commits")
		lf, ok := longest[path]
		if !ok || commits <= 0 {
			continue // no parsed function in the file, or no churn: not a hotspot
		}
		out = append(out, Finding{
			Signal: Hotspot, File: path, Line: lf.line, Symbol: lf.name,
			Raw:      commits * lf.size,
			Detail:   fmt.Sprintf("%s: %.0f commits, longest function %s is %.0f lines", path, commits, lf.name, lf.size),
			Evidence: []Row{r, {"longest_function": lf.name, "function_lines": lf.size, "line": lf.line}},
			Call:     fmt.Sprintf("hot_files(limit=%s) x largest_functions(path=%s)", limit, path),
		})
	}
	complete := len(hot) < opt.hotLimit() && len(fns) < fnLimit
	note := fmt.Sprintf("%d hot files with a parsed function", len(out))
	if !complete {
		note += "; a list hit its limit, so absent files are not proven cleared"
	}
	return out, note, complete, nil
}

// placeRe parses one "path:line name" entry of duplicate_functions' places column.
var placeRe = regexp.MustCompile(`^(.+?):(\d+)\s+(.*)$`)

// senseDuplicates composes duplicate_functions: exact body-hash copies, already ordered
// copies*lines. One finding per cluster, anchored at its first place; Raw = copies * lines.
// Exact-signal only, so it never cries wolf.
func senseDuplicates(ctx context.Context, c Caller, repo, at string, opt Options) ([]Finding, string, bool, error) {
	rows, err := c.Builtin(ctx, "duplicate_functions", repo, at, map[string]string{
		"min_lines": "6", "limit": strconv.Itoa(opt.hotLimit()),
	})
	if err != nil {
		return nil, "", false, fmt.Errorf("duplicate_functions: %w", err)
	}
	var out []Finding
	for _, r := range rows {
		copies, lines := num(r, "copies"), num(r, "lines")
		if copies < 2 || lines <= 0 {
			continue
		}
		file, line, sym := firstPlace(str(r, "places"))
		if file == "" || vendoredOrGenerated(file, nil) {
			continue // a cluster anchored in a vendored copy is its own project's
		}
		out = append(out, Finding{
			Signal: Duplicate, File: file, Line: line, Symbol: sym,
			Raw:      copies * lines,
			Detail:   fmt.Sprintf("%s copied %.0f times (%.0f lines each): %s", sym, copies, lines, clipPlaces(str(r, "places"))),
			Evidence: []Row{r},
			Call:     fmt.Sprintf("duplicate_functions(min_lines=6, limit=%d)", opt.hotLimit()),
		})
	}
	complete := len(rows) < opt.hotLimit()
	note := fmt.Sprintf("%d duplicated clusters (>=6 lines)", len(out))
	if !complete {
		note += "; list hit its limit, so absent clusters are not proven cleared"
	}
	return out, note, complete, nil
}

func firstPlace(places string) (file string, line int, sym string) {
	first := places
	if i := strings.Index(places, ","); i >= 0 {
		first = places[:i]
	}
	m := placeRe.FindStringSubmatch(strings.TrimSpace(first))
	if m == nil {
		return "", 0, ""
	}
	n, _ := strconv.Atoi(m[2])
	return m[1], n, m[3]
}

func clipPlaces(places string) string {
	if len(places) > 160 {
		return places[:157] + "..."
	}
	return places
}

// senseWeakTests composes exported_api (the exported set) with explain_symbol's "tests that
// reach it" section: an exported function or method no test reaches is a finding, scored by its
// caller count so the untested code the most things rely on sorts first. Bounded by Options.TestCap
// explain_symbol probes (noted), and restricted to functions and methods.
func senseWeakTests(ctx context.Context, c Caller, repo, at string, opt Options) ([]Finding, string, bool, error) {
	api, err := c.Builtin(ctx, "exported_api", repo, at, map[string]string{"documented": "any", "limit": strconv.Itoa(apiLimit)})
	if err != nil {
		return nil, "", false, fmt.Errorf("exported_api: %w", err)
	}
	cap := opt.testCap()
	var out []Finding
	probed, truncated, failed := 0, false, 0
	for _, r := range api {
		kind, path, name := str(r, "kind"), str(r, "path"), str(r, "name")
		if kind != "function" && kind != "method" {
			continue
		}
		if path == "" || name == "" || filerole.IsTest(path, false) {
			continue
		}
		if probed >= cap {
			truncated = true
			break
		}
		probed++
		line := int(num(r, "line"))
		args := map[string]string{"name": name, "path": path, "section": "caller,test"}
		symbol := name
		if container := strings.TrimLeft(str(r, "container"), "*"); container != "" {
			// Two types in one file may both have a Close: each is asked for by itself.
			args["container"], symbol = container, container+"."+name
		}
		secs, err := c.Builtin(ctx, "explain_symbol", repo, at, args)
		if err != nil {
			failed++ // one symbol failing to explain does not sink the pass, but it is not complete
			continue
		}
		tests, callers, missing := 0, 0, false
		for _, s := range secs {
			switch str(s, "section") {
			case "not_found":
				missing = true
			case "test":
				if str(s, "name") != "" || str(s, "path") != "" { // not a "more" placeholder row
					tests++
				}
			case "caller":
				callers++
			}
		}
		if missing || tests > 0 {
			continue // not found in the tree, or reached by a test: not weak
		}
		out = append(out, Finding{
			Signal: WeakTest, File: path, Line: line, Symbol: symbol,
			Raw:      float64(callers) + 1, // +1 so an untested leaf still ranks above nothing
			Detail:   fmt.Sprintf("exported %s %s has no test reaching it (%d caller(s))", kind, symbol, callers),
			Evidence: []Row{r, {"tests": tests, "callers": callers}},
			Call:     fmt.Sprintf("exported_api + explain_symbol(name=%s, path=%s)", symbol, path),
		})
	}
	note := fmt.Sprintf("%d untested exported funcs/methods (probed %d)", len(out), probed)
	if truncated {
		note += fmt.Sprintf("; cap %d reached, deeper symbols unprobed", cap)
	}
	if failed > 0 {
		note += fmt.Sprintf("; %d symbol(s) failed to explain", failed)
	}
	if len(api) >= apiLimit {
		note += fmt.Sprintf("; exported_api hit its limit %d", apiLimit)
	}
	return out, note, !truncated && failed == 0 && len(api) < apiLimit, nil
}

// severityRaw maps a security severity name to a comparable 0..100 raw.
func severityRaw(sev string) float64 {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return 100
	case "high":
		return 70
	case "medium", "moderate":
		return 40
	case "low":
		return 15
	default:
		return 5
	}
}

// senseRisk is security + hygiene. Security findings (via SecuritySource when the Caller offers
// one) lead, scored by their own severity; parse_errors (broken source) and FIXME/HACK/XXX
// comments fold in as hygiene on a comparable scale. If no SecuritySource is wired the pass
// yields only hygiene and says so.
func senseRisk(ctx context.Context, c Caller, repo, at string, opt Options) ([]Finding, string, bool, error) {
	var out []Finding
	secNote := "no security source wired"
	complete := false // without the security source the pass cannot prove a security finding gone
	if ss, ok := c.(SecuritySource); ok {
		rows, err := ss.Findings(ctx, repo, at)
		if err != nil {
			secNote = "security findings failed: " + err.Error()
		} else {
			for _, r := range rows {
				if vendoredOrGenerated(str(r, "path"), r) {
					continue
				}
				out = append(out, Finding{
					Signal: Risk, File: str(r, "path"), Line: int(num(r, "line")), Symbol: str(r, "rule"),
					Raw:      severityRaw(str(r, "severity")),
					Detail:   fmt.Sprintf("%s %s: %s", str(r, "severity"), str(r, "rule"), str(r, "title")),
					Evidence: []Row{r},
					Call:     "security_list_findings",
				})
			}
			secNote = fmt.Sprintf("%d security findings", len(rows))
			complete = true
		}
	}
	// parse_errors: broken source is serious hygiene.
	if pe, err := c.Builtin(ctx, "parse_errors", repo, at, map[string]string{"limit": strconv.Itoa(parseLimit)}); err == nil {
		complete = complete && len(pe) < parseLimit
		for _, r := range pe {
			if vendoredOrGenerated(str(r, "path"), r) {
				continue
			}
			out = append(out, Finding{
				Signal: Risk, File: str(r, "path"), Line: 1, Symbol: "parse-error",
				Raw:      60 + num(r, "errors"),
				Detail:   fmt.Sprintf("%s does not parse: %s", str(r, "path"), str(r, "error")),
				Evidence: []Row{r},
				Call:     "parse_errors(limit=100)",
			})
		}
	} else {
		complete = false
	}
	// FIXME/HACK/XXX only: TODO is too noisy to file (RFC: never cry wolf).
	if td, err := c.Builtin(ctx, "todo_comments", repo, at, map[string]string{"tag": "any", "limit": strconv.Itoa(todoLimit)}); err == nil {
		complete = complete && len(td) < todoLimit
		for _, r := range td {
			if vendoredOrGenerated(str(r, "path"), r) {
				continue
			}
			tag := strings.ToUpper(str(r, "tag"))
			raw := 0.0
			switch tag {
			case "FIXME":
				raw = 25
			case "HACK", "XXX":
				raw = 30
			default:
				continue // TODO left out
			}
			out = append(out, Finding{
				Signal: Risk, File: str(r, "path"), Line: int(num(r, "line")), Symbol: tag,
				Raw:      raw,
				Detail:   fmt.Sprintf("%s at %s:%d: %s", tag, str(r, "path"), int(num(r, "line")), clipPlaces(str(r, "text"))),
				Evidence: []Row{r},
				Call:     "todo_comments(tag=any, limit=200)",
			})
		}
	} else {
		complete = false
	}
	note := "security: " + secNote + "; plus parse_errors and FIXME/HACK/XXX hygiene"
	if !complete {
		note += "; incomplete, so absent risks are not proven cleared"
	}
	return out, note, complete, nil
}
