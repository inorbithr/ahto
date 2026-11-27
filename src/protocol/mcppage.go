package protocol

import (
	"context"
	"encoding/json"

	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// A line-paged rpc reads a range of lines of one file: its request has the integer
// fields start_line and end_line, and its answer has total_lines, truncated and
// next_start_line (source GetFile and GetBlame). Over MCP such an answer is not cut by
// fit, which would leave the rpc's own fields wrong: the gateway asks again for fewer
// lines until the answer fits max_bytes, and sets truncated and next_start_line. Its
// tool takes no skip; start_line is the one way to read on.

// linePaged is whether rpc reads a range of lines as above.
func linePaged(rpc *transcode.Rpc) bool {
	in, out := rpc.Method.Input().Fields(), rpc.Method.Output().Fields()
	isInt := func(f protoreflect.FieldDescriptor) bool {
		return f != nil && !f.IsList() && f.Kind() == protoreflect.Int32Kind
	}
	trunc := out.ByName("truncated")
	return isInt(in.ByName("start_line")) && isInt(in.ByName("end_line")) &&
		isInt(out.ByName("total_lines")) && isInt(out.ByName("next_start_line")) &&
		trunc != nil && trunc.Kind() == protoreflect.BoolKind
}

// pageLines is the line-paged answer raw (to msg) cut to maxBytes: asked again for as
// many lines from start_line as fit, at least one, with truncated and next_start_line
// set when it stops before the end the call asked for.
func (g *Gateway) pageLines(ctx context.Context, rpc *transcode.Rpc, msg proto.Message, raw []byte, maxBytes int) ([]byte, error) {
	type page struct {
		TotalLines    int  `json:"total_lines"`
		Truncated     bool `json:"truncated"`
		NextStartLine int  `json:"next_start_line"`
	}
	var p page
	if len(raw) <= maxBytes || json.Unmarshal(raw, &p) != nil {
		return raw, nil //nolint:nilerr // an answer that fits, or is not a page, goes as it is
	}
	m := msg.ProtoReflect()
	fields := m.Descriptor().Fields()
	startF, endF := fields.ByName("start_line"), fields.ByName("end_line")
	start := max(int(m.Get(startF).Int()), 1)
	end := int(m.Get(endF).Int())
	if end == 0 || end > p.TotalLines {
		end = p.TotalLines
	}
	last := end // the last line raw holds
	if p.Truncated && p.NextStartLine > start {
		last = p.NextStartLine - 1
	}
	for len(raw) > maxBytes && last > start {
		lines := last - start + 1
		// the lines in proportion to the bytes, a tenth less for the fields around them
		n := max(1, min(lines-1, lines*maxBytes*9/(10*len(raw))))
		ask := proto.Clone(msg)
		ask.ProtoReflect().Set(endF, protoreflect.ValueOfInt32(int32(start+n-1))) //nolint:gosec // a line number
		next, err := g.Call(ctx, SurfaceMCP, rpc, ask)
		if err != nil {
			return nil, err
		}
		raw, last = next, start+n-1
	}
	if last >= end {
		return raw, nil
	}
	members, ok := objectMembers(raw)
	if !ok {
		return raw, nil
	}
	for i, m := range members {
		switch m.key {
		case "truncated":
			members[i].raw = json.RawMessage("true")
		case "next_start_line":
			members[i].raw, _ = json.Marshal(last + 1)
		}
	}
	return writeMembers(members), nil
}
