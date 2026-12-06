package debug

import (
	"bytes"
	"cmp"
	"context"
	"slices"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
)

const (
	effRows   = 1024 // tool rows an efficiency report gives
	effModels = 32   // model rows an efficiency report gives
	// effTools is the most tools the tap keeps of one request; a request at it may have
	// offered more.
	effTools = 256
)

// GetAgentEfficiency says how well the agents use the tools they are offered. It reads
// the ring once, oldest first, up to the newest packet when it starts.
func (s *Server) GetAgentEfficiency(_ context.Context, req *debugv1.GetAgentEfficiencyRequest) (*debugv1.GetAgentEfficiencyResponse, error) {
	if err := s.agentAllowed(); err != nil {
		return nil, err
	}
	t := s.tap.Load()
	if t == nil {
		return nil, status.Error(codes.FailedPrecondition, "the agent tap is off on this gateway")
	}
	f := trafficFilter{agent: req.GetAgent(), session: req.GetSession()}
	sc := scanPool.Get().(*trafficScan) //nolint:forcetypeassert // the pool holds only scans
	defer sc.put()
	e := effPool.Get().(*effScan) //nolint:forcetypeassert // the pool holds only scans
	defer e.put()
	resp := new(debugv1.GetAgentEfficiencyResponse)
	ring := t.Ring()
	to := ring.Last()
	for from := uint64(0); ; {
		var next uint64
		sc.buf, next, _ = ring.Since(from, sc.buf[:0])
		for i := range sc.buf {
			p := &sc.buf[i]
			if p.Seq > to {
				break
			}
			if !f.pass(p) {
				continue
			}
			if resp.FromSeq == 0 {
				resp.FromSeq = p.Seq
			}
			resp.ToSeq = p.Seq
			sc.stats.add(p)
			e.add(sc.conv, p)
		}
		if len(sc.buf) == 0 || next > to {
			break
		}
		from = next
	}
	resp.Summary = new(debugv1.AgentTrafficSummary)
	sc.stats.summary(resp.Summary)
	e.finish(sc.conv, resp)
	return resp, nil
}

// turnKey names one exchange of a session.
type turnKey struct {
	session string
	turn    uint64
}

// effTurn is one exchange seen: the tools its request offered, the tokens its reply
// spent, and which of the offered tools its calls used (bit i: Tools[i]).
type effTurn struct {
	key    turnKey
	set    *agenttap.ToolSet
	tokens int64
	used   [effTools / 64]uint64
}

// toolKey names one tool row: an MCP server's tool, a whole server (no name), or a
// tool of the agent's own.
type toolKey struct{ server, name string }

type effRow struct {
	key                                           toolKey
	kind                                          agenttap.Kind
	offered, called, used, defBytes, offeredBytes int64
	around                                        int64
}

// effVal is one call's tokens around it, for its row's median.
type effVal struct {
	row int32
	v   int64
}

// effCall is one call that found the exchange whose reply asked for it.
type effCall struct{ row, turn int32 }

// effScan is what an efficiency report counts with. Reports share them through effPool,
// so the maps and slices of one serve the next.
type effScan struct {
	turns   map[turnKey]int32
	turnv   []effTurn
	rows    map[toolKey]int32
	rowv    []effRow
	sets    map[*agenttap.ToolSet]int64 // replies whose request offered the set
	calls   []effCall
	vals    []effVal
	models  map[string]*trafficStats
	names   []string
	spare   []*trafficStats
	rowsCut bool
}

var effPool = sync.Pool{New: func() any {
	return &effScan{
		turns: make(map[turnKey]int32), rows: make(map[toolKey]int32),
		sets: make(map[*agenttap.ToolSet]int64), models: make(map[string]*trafficStats),
	}
}}

// put returns e to the pool, empty, keeping its buffers.
func (e *effScan) put() {
	clear(e.turns)
	clear(e.rows)
	clear(e.sets)
	for _, st := range e.models {
		st.reset()
		e.spare = append(e.spare, st)
	}
	clear(e.models)
	e.turnv, e.rowv, e.calls, e.vals, e.names = e.turnv[:0], e.rowv[:0], e.calls[:0], e.vals[:0], e.names[:0]
	e.rowsCut = false
	effPool.Put(e)
}

// add counts one packet that passed the filter.
func (e *effScan) add(c *trafficConv, p *agenttap.Packet) {
	switch p.Kind {
	case agenttap.KindModelResponse:
		e.model(c, p)
		k := turnKey{c.str(p.Session), p.Turn}
		i, ok := e.turns[k]
		if !ok {
			i = int32(len(e.turnv)) //nolint:gosec // bounded by the ring
			e.turns[k] = i
			e.turnv = append(e.turnv, effTurn{})
		}
		e.turnv[i] = effTurn{key: k, set: p.Tools, tokens: p.InputTokens + p.OutputTokens}
		if p.Tools == nil {
			return
		}
		if e.sets[p.Tools] == 0 { // rows in the order tools are first offered
			for j := range p.Tools.Tools {
				d := &p.Tools.Tools[j]
				e.row(c, d.Server, d.Name, agenttap.CallKind(d.Name, d.Server))
			}
		}
		e.sets[p.Tools]++
	case agenttap.KindToolCall, agenttap.KindMCPCall, agenttap.KindSkillLoad:
		e.model(c, p)
		name := p.Name // a skill load counts toward the tool that loads skills
		if p.Kind == agenttap.KindSkillLoad {
			name = skillTool
		}
		r := e.row(c, p.Server, name, p.Kind)
		if r >= 0 {
			e.rowv[r].called++
		}
		ti, ok := e.turns[turnKey{c.str(p.Session), p.Turn}]
		if !ok {
			return // its reply went out of the ring or never came
		}
		if r >= 0 {
			e.calls = append(e.calls, effCall{row: r, turn: ti})
		}
		tn := &e.turnv[ti]
		if tn.set == nil {
			return
		}
		for j := range tn.set.Tools {
			d := &tn.set.Tools[j]
			if !covers(d, p.Server, name) || tn.used[j/64]&(1<<(j%64)) != 0 {
				continue
			}
			tn.used[j/64] |= 1 << (j % 64)
			if dr := e.row(c, d.Server, d.Name, agenttap.CallKind(d.Name, d.Server)); dr >= 0 {
				e.rowv[dr].used++
			}
		}
	default:
	}
}

// skillTool is the row key every skill load counts toward.
var skillTool = []byte(agenttap.SkillTool)

// covers reports whether a call of the tool name on server used the offered tool d: the
// same tool, or any tool of the MCP server d connects as a whole.
func covers(d *agenttap.ToolDef, server, name []byte) bool {
	if !bytes.Equal(d.Server, server) {
		return false
	}
	if len(d.Name) == 0 {
		return len(d.Server) > 0
	}
	return bytes.Equal(d.Name, name)
}

// row is the index of the row of the tool, made on first sight; -1 once the report
// holds effRows rows.
func (e *effScan) row(c *trafficConv, server, name []byte, kind agenttap.Kind) int32 {
	k := toolKey{c.str(server), c.str(name)}
	if i, ok := e.rows[k]; ok {
		return i
	}
	if len(e.rowv) >= effRows {
		e.rowsCut = true
		return -1
	}
	i := int32(len(e.rowv)) //nolint:gosec // below effRows
	e.rows[k] = i
	e.rowv = append(e.rowv, effRow{key: k, kind: kind})
	return i
}

// model counts p for its model, up to effModels models.
func (e *effScan) model(c *trafficConv, p *agenttap.Packet) {
	m := c.str(p.Model)
	st, ok := e.models[m]
	if !ok {
		if len(e.models) >= effModels {
			e.rowsCut = true
			return
		}
		if n := len(e.spare); n > 0 {
			st, e.spare = e.spare[n-1], e.spare[:n-1]
		} else {
			st = newTrafficStats(summaryWindow)
		}
		e.models[m] = st
	}
	st.add(p)
}

// finish turns the counts into the report's rows.
func (e *effScan) finish(c *trafficConv, resp *debugv1.GetAgentEfficiencyResponse) {
	for ts, n := range e.sets {
		if len(ts.Tools) >= effTools {
			resp.CutRequests += n
		}
		for j := range ts.Tools {
			d := &ts.Tools[j]
			i, ok := e.rows[toolKey{c.str(d.Server), c.str(d.Name)}]
			if !ok {
				continue // past effRows
			}
			r := &e.rowv[i]
			r.offered += n
			r.offeredBytes += n * int64(d.Bytes)
			r.defBytes = max(r.defBytes, int64(d.Bytes))
		}
	}
	// Tokens around a call: its reply's and the next reply's in the session.
	for _, cl := range e.calls {
		tn := &e.turnv[cl.turn]
		v := tn.tokens
		if ni, ok := e.turns[turnKey{tn.key.session, tn.key.turn + 1}]; ok {
			v += e.turnv[ni].tokens
		}
		e.vals = append(e.vals, effVal{row: cl.row, v: v})
	}
	slices.SortFunc(e.vals, func(a, b effVal) int { return cmp.Or(cmp.Compare(a.row, b.row), cmp.Compare(a.v, b.v)) })
	for i := 0; i < len(e.vals); {
		j := i
		for j < len(e.vals) && e.vals[j].row == e.vals[i].row {
			j++
		}
		e.rowv[e.vals[i].row].around = e.vals[i+agenttap.Rank(j-i, 50)].v
		i = j
	}
	slices.SortFunc(e.rowv, func(a, b effRow) int {
		return cmp.Or(cmp.Compare(b.offered, a.offered), cmp.Compare(b.called, a.called),
			cmp.Compare(a.key.server, b.key.server), cmp.Compare(a.key.name, b.key.name))
	})
	if n := len(e.rowv); n > 0 {
		block, ptrs := make([]debugv1.AgentToolEfficiency, n), make([]*debugv1.AgentToolEfficiency, n)
		for i := range e.rowv {
			r, m := &e.rowv[i], &block[i]
			m.Name, m.McpServer, m.Kind = r.key.name, r.key.server, r.kind.String()
			m.Offered, m.Called, m.OfferedUnused = r.offered, r.called, max(r.offered-r.used, 0)
			m.DefinitionBytes, m.OfferedBytes, m.TokensAroundP50 = r.defBytes, r.offeredBytes, r.around
			ptrs[i] = m
		}
		resp.Tools = ptrs
	}
	for m := range e.models {
		e.names = append(e.names, m)
	}
	slices.SortFunc(e.names, func(a, b string) int {
		return cmp.Or(cmp.Compare(e.models[b].replies, e.models[a].replies), cmp.Compare(a, b))
	})
	if n := len(e.names); n > 0 {
		block, sums, ptrs := make([]debugv1.AgentModelEfficiency, n), make([]debugv1.AgentTrafficSummary, n), make([]*debugv1.AgentModelEfficiency, n)
		for i, name := range e.names {
			m := &block[i]
			m.Model, m.Summary = name, &sums[i]
			e.models[name].summary(m.Summary)
			ptrs[i] = m
		}
		resp.Models = ptrs
	}
	resp.RowsCut = e.rowsCut
}
