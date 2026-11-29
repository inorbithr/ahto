package transcode

import (
	"fmt"
	"net/url"
	"strings"
)

// Template is a parsed google.api.http path template, for example
// "/v1/{name=shelves/*}/books/{book_id}:archive".
//
//	Template = "/" Segments [ ":" Verb ]
//	Segment  = "*" | "**" | LITERAL | "{" FieldPath [ "=" Segments ] "}"
type Template struct {
	raw      string
	segments []segment
	vars     []variable
	verb     string
}

type segment struct {
	literal string // set when kind is segLiteral
	kind    int
}

const (
	segLiteral = iota
	segStar    // one path segment
	segRest    // every remaining segment; only allowed last
)

// variable names the request field that receives segments [start, end).
type variable struct {
	field      string
	start, end int
}

// ParseTemplate parses a path template.
func ParseTemplate(raw string) (*Template, error) {
	t := &Template{raw: raw}
	path := raw
	if !strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("transcode: template %q: must start with /", raw)
	}
	// The verb is a ":" after the last "/" and outside any variable.
	if i := strings.LastIndex(path, ":"); i > strings.LastIndex(path, "/") && i > strings.LastIndex(path, "}") {
		t.verb = path[i+1:]
		path = path[:i]
	}
	rest := path[1:]
	for rest != "" {
		var part string
		if strings.HasPrefix(rest, "{") {
			end := strings.Index(rest, "}")
			if end < 0 {
				return nil, fmt.Errorf("transcode: template %q: unclosed {", raw)
			}
			part, rest = rest[1:end], rest[end+1:]
			field, pattern, found := strings.Cut(part, "=")
			if !found {
				pattern = "*"
			}
			if field == "" {
				return nil, fmt.Errorf("transcode: template %q: variable with no field", raw)
			}
			v := variable{field: field, start: len(t.segments)}
			for p := range strings.SplitSeq(pattern, "/") {
				t.segments = append(t.segments, toSegment(p))
			}
			v.end = len(t.segments)
			t.vars = append(t.vars, v)
		} else {
			part, rest, _ = strings.Cut(rest, "/")
			t.segments = append(t.segments, toSegment(part))
			continue
		}
		if rest != "" {
			if !strings.HasPrefix(rest, "/") {
				return nil, fmt.Errorf("transcode: template %q: expected / after }", raw)
			}
			rest = rest[1:]
		}
	}
	for i, s := range t.segments {
		if s.kind == segRest && i != len(t.segments)-1 {
			return nil, fmt.Errorf("transcode: template %q: ** must be the last segment", raw)
		}
	}
	return t, nil
}

func toSegment(p string) segment {
	switch p {
	case "*":
		return segment{kind: segStar}
	case "**":
		return segment{kind: segRest}
	}
	return segment{kind: segLiteral, literal: p}
}

// String returns the template as written in the proto.
func (t *Template) String() string { return t.raw }

// Fields returns the request fields the path fills, in template order.
func (t *Template) Fields() []string {
	out := make([]string, len(t.vars))
	for i, v := range t.vars {
		out[i] = v.field
	}
	return out
}

// Literals is how many segments of the template are literal. When two templates match
// one path, the one with more literals is the more specific: /v1/tasks/tree before
// /v1/tasks/{id}.
func (t *Template) Literals() int {
	n := 0
	for _, s := range t.segments {
		if s.kind == segLiteral {
			n++
		}
	}
	return n
}

// Match reports whether an escaped URL path fits the template, and returns the value of
// each variable keyed by its field path.
func (t *Template) Match(escapedPath string) (map[string]string, bool) {
	path := strings.TrimPrefix(escapedPath, "/")
	if t.verb != "" {
		var ok bool
		if path, ok = strings.CutSuffix(path, ":"+t.verb); !ok {
			return nil, false
		}
	}
	var parts []string
	if path != "" {
		parts = strings.Split(path, "/")
	}
	n := len(t.segments)
	rest := n > 0 && t.segments[n-1].kind == segRest
	if (!rest && len(parts) != n) || (rest && len(parts) < n-1) {
		return nil, false
	}
	for i, s := range t.segments {
		if s.kind == segRest {
			break
		}
		if s.kind == segLiteral && parts[i] != s.literal {
			return nil, false
		}
		if s.kind == segStar && parts[i] == "" {
			return nil, false
		}
	}
	vars := make(map[string]string, len(t.vars))
	for _, v := range t.vars {
		end := v.end
		if end == n && rest {
			end = len(parts)
		}
		chunk := parts[v.start:end]
		decoded := make([]string, len(chunk))
		for i, c := range chunk {
			u, err := url.PathUnescape(c)
			if err != nil {
				return nil, false
			}
			decoded[i] = u
		}
		vars[v.field] = strings.Join(decoded, "/")
	}
	return vars, true
}
