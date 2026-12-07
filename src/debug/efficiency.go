package debug

import (
	"bytes"
	"cmp"
	"context"
	"hash/maphash"
	"math/bits"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
)

const (
	effRows   = 1024 // tool rows an efficiency report gives
	effModels = 32   // model rows an efficiency report gives
	effRoutes = 32   // route rows an efficiency report gives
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
	f := trafficFilter{agent: req.GetAgent(), session: req.GetSession(), route: req.GetRoute()}
	sc := scanPool.Get().(*trafficScan) //nolint:forcetypeassert // the pool holds only scans
	defer sc.put()
	e := effPool.Get().(*effScan) //nolint:forcetypeassert // the pool holds only scans
	defer e.put()
	resp := new(debugv1.GetAgentEfficiencyResponse)
	ring := t.Ring()
	to := ring.Last()
	keep := f.keep()
	// The ring copies only the packets f passes, up to to; an empty read means it looked at
	// every packet up to to.
	for from := uint64(0); to > 0; {
		var next uint64
		sc.buf, next, _ = ring.SinceKept(from, to, sc.buf[:0], keep)
		for i := range sc.buf {
			p := &sc.buf[i]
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
	around, results, errors, retries, loaded      int64
	lat                                           [3]int64 // P50, P95 and P99, in microseconds
}

// A rank value packs a row's index above valBits bits of value, so one sort of plain
// integers groups the values by row and orders each row's values.
const (
	valBits = 52
	valMax  = 1<<valBits - 1
)

// rankVal packs v for row; a value past valMax counts as valMax.
func rankVal(row int32, v int64) uint64 {
	return uint64(row)<<valBits | uint64(min(max(v, 0), valMax)) //nolint:gosec // row is below effRows, v is clamped
}

// effTry is a call that can be a retry: key hashes its row, session and arguments, so
// one sort of integers puts the calls with the same three in turn order.
type effTry struct {
	key, tn uint64
	call    int32
}

// effCall is one call of a row: the exchange whose reply asked for it (-1 when that
// reply is not in the scan), its session and turn, a hash of its call_id (0 when it has
// none) and of its arguments (0 when they are unknown).
type effCall struct {
	row, turn int32
	session   string
	tn        uint64
	id, args  uint64
}

// effID is where a call_id's call and result are in calls and results: -1 for none, and
// a call of a cut row is cutCall.
type effID struct{ call, res int32 }

// cutCall marks a call whose row was cut: its result is matched but not counted.
const cutCall = -2

// effResult is one tool result, the reports of a call_id merged: failed when any report
// says so, the longest latency any gives.
type effResult struct {
	id      uint64
	session string
	lat     time.Duration
	failed  bool
}

// retryTurns is how many turns after a call the same call counts as a retry.
const retryTurns = 3

// idSeed hashes call_ids, so a report keeps none of them; 64 bits make a collision
// among a ring's calls unlikely enough to ignore.
var idSeed = maphash.MakeSeed()

// effScan is what an efficiency report counts with. Reports share them through effPool,
// so the maps and slices of one serve the next.
type effScan struct {
	turns   map[turnKey]int32
	turnv   []effTurn
	rows    map[toolKey]int32
	rowv    []effRow
	sets    map[*agenttap.ToolSet]int64 // replies whose request offered the set
	calls   []effCall
	ids     map[uint64]effID // a call_id's hash to its call and its result
	results []effResult
	loose   int64    // results with no call_id
	vals    []uint64 // rank values, see rankVal
	tries   []effTry
	models  statGroup
	routes  statGroup
	rowsCut bool
}

// statGroup counts packets in one trafficStats per key, up to a limit of keys. Its stats
// are kept when it is emptied, so the next report reuses them.
type statGroup struct {
	m     map[string]*trafficStats
	names []string
	spare []*trafficStats
}

// add counts p for key and reports whether the group was full, so p was left out.
func (g *statGroup) add(key string, p *agenttap.Packet, limit int) (cut bool) {
	st, ok := g.m[key]
	if !ok {
		if len(g.m) >= limit {
			return true
		}
		if n := len(g.spare); n > 0 {
			st, g.spare = g.spare[n-1], g.spare[:n-1]
		} else {
			st = newTrafficStats(summaryWindow)
		}
		g.m[key] = st
	}
	st.add(p)
	return false
}

// reset empties g, keeping the stats for the next report.
func (g *statGroup) reset() {
	for _, st := range g.m {
		st.reset()
		g.spare = append(g.spare, st)
	}
	clear(g.m)
	g.names = g.names[:0]
}

// sorted is the keys, the most replies first, then by name.
func (g *statGroup) sorted() []string {
	for k := range g.m {
		g.names = append(g.names, k)
	}
	slices.SortFunc(g.names, func(a, b string) int {
		return cmp.Or(cmp.Compare(g.m[b].replies, g.m[a].replies), cmp.Compare(a, b))
	})
	return g.names
}

// groupRows makes one row of type T per key of g, in the order of sorted: set fills the
// row for key from its summary. The rows and summaries come from one block each.
func groupRows[T any](g *statGroup, set func(row *T, key string, sum *debugv1.AgentTrafficSummary)) []*T {
	names := g.sorted()
	n := len(names)
	if n == 0 {
		return nil
	}
	block, sums, ptrs := make([]T, n), make([]debugv1.AgentTrafficSummary, n), make([]*T, n)
	for i, name := range names {
		g.m[name].summary(&sums[i])
		set(&block[i], name, &sums[i])
		ptrs[i] = &block[i]
	}
	return ptrs
}

var effPool = sync.Pool{New: func() any {
	return &effScan{
		turns: make(map[turnKey]int32), rows: make(map[toolKey]int32),
		sets: make(map[*agenttap.ToolSet]int64), ids: make(map[uint64]effID),
		models: statGroup{m: make(map[string]*trafficStats)}, routes: statGroup{m: make(map[string]*trafficStats)},
	}
}}

// put returns e to the pool, empty, keeping its buffers.
func (e *effScan) put() {
	clear(e.turns)
	clear(e.rows)
	clear(e.sets)
	clear(e.ids)
	e.models.reset()
	e.routes.reset()
	e.turnv, e.rowv, e.calls, e.vals = e.turnv[:0], e.rowv[:0], e.calls[:0], e.vals[:0]
	e.tries = e.tries[:0]
	e.results, e.loose, e.rowsCut = e.results[:0], 0, false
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
		if p.Reported() { // a skill load the agent reported, maybe the same as a Skill call
			if r := e.row(c, p.Server, skillTool, p.Kind); r >= 0 {
				e.rowv[r].loaded++
			}
			return
		}
		e.model(c, p)
		name := p.Name // a skill load counts toward the tool that loads skills
		if p.Kind == agenttap.KindSkillLoad {
			name = skillTool
		}
		r := e.row(c, p.Server, name, p.Kind)
		session := c.str(p.Session)
		ti, ok := e.turns[turnKey{session, p.Turn}]
		if r >= 0 {
			e.rowv[r].called++
			cl := effCall{row: r, turn: -1, session: session, tn: p.Turn, args: p.ArgsHash}
			if ok {
				cl.turn = ti
			}
			if len(p.CallID) > 0 {
				cl.id = maphash.Bytes(idSeed, p.CallID)
				e.callID(cl.id, int32(len(e.calls))) //nolint:gosec // bounded by the ring
			}
			e.calls = append(e.calls, cl)
		} else if len(p.CallID) > 0 {
			e.callID(maphash.Bytes(idSeed, p.CallID), cutCall)
		}
		if !ok {
			return // its reply went out of the ring or never came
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
	case agenttap.KindToolResult:
		e.result(c, p)
	default:
	}
}

// result records a tool result, merging it with an earlier report of its call_id.
func (e *effScan) result(c *trafficConv, p *agenttap.Packet) {
	if len(p.CallID) == 0 {
		e.loose++
		return
	}
	id := maphash.Bytes(idSeed, p.CallID)
	at, ok := e.ids[id]
	if !ok {
		at.call = -1
	}
	if !ok || at.res < 0 {
		at.res = int32(len(e.results)) //nolint:gosec // bounded by the ring
		e.ids[id] = at
		e.results = append(e.results, effResult{id: id})
	}
	r := &e.results[at.res]
	if len(r.session) == 0 {
		r.session = c.str(p.Session)
	}
	r.lat = max(r.lat, p.Latency)
	r.failed = r.failed || len(p.Error) > 0
}

// callID records call as the call of the call_id hashed to id.
func (e *effScan) callID(id uint64, call int32) {
	at, ok := e.ids[id]
	if !ok {
		at.res = -1
	}
	at.call = call
	e.ids[id] = at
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

// model counts p for its model, up to effModels models, and for its route when it came
// through one, up to effRoutes routes.
func (e *effScan) model(c *trafficConv, p *agenttap.Packet) {
	if e.models.add(c.str(p.Model), p, effModels) {
		e.rowsCut = true
	}
	if p.OnRoute() && e.routes.add(c.str(p.Provider), p, effRoutes) {
		e.rowsCut = true
	}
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
		if cl.turn < 0 {
			continue
		}
		tn := &e.turnv[cl.turn]
		v := tn.tokens
		if ni, ok := e.turns[turnKey{tn.key.session, tn.key.turn + 1}]; ok {
			v += e.turnv[ni].tokens
		}
		e.vals = append(e.vals, rankVal(cl.row, v))
	}
	e.ranks(func(r *effRow, v []uint64) { r.around = int64(v[agenttap.Rank(len(v), 50)] & valMax) }) //nolint:gosec // masked to valBits
	resp.UnmatchedResults = e.loose + e.matchResults()
	e.ranks(func(r *effRow, v []uint64) {
		for k, pct := range [...]int{50, 95, 99} {
			r.lat[k] = int64(v[agenttap.Rank(len(v), pct)] & valMax) //nolint:gosec // masked to valBits
		}
	})
	e.retries()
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
			m.Results, m.Errors, m.Retries, m.Loaded = r.results, r.errors, r.retries, r.loaded
			m.LatencyP50Us, m.LatencyP95Us, m.LatencyP99Us = r.lat[0], r.lat[1], r.lat[2]
			ptrs[i] = m
		}
		resp.Tools = ptrs
	}
	resp.Models = groupRows(&e.models, func(m *debugv1.AgentModelEfficiency, key string, sum *debugv1.AgentTrafficSummary) {
		m.Model, m.Summary = key, sum
	})
	resp.Routes = groupRows(&e.routes, func(r *debugv1.AgentRouteEfficiency, key string, sum *debugv1.AgentTrafficSummary) {
		r.Route, r.Summary = key, sum
	})
	resp.RowsCut = e.rowsCut
}

// ranks sorts vals by row then value, hands each row its values, then empties vals.
func (e *effScan) ranks(f func(r *effRow, v []uint64)) {
	slices.Sort(e.vals)
	for i := 0; i < len(e.vals); {
		row, j := e.vals[i]>>valBits, i
		for j < len(e.vals) && e.vals[j]>>valBits == row {
			j++
		}
		f(&e.rowv[row], e.vals[i:j])
		i = j
	}
	e.vals = e.vals[:0]
}

// matchResults counts each result toward the row of its call and leaves the latencies
// that are known in vals. It returns the results that matched no call: none has its
// call_id, or the one that has it ran in another session.
func (e *effScan) matchResults() int64 {
	var unmatched int64
	for i := range e.results {
		res := &e.results[i]
		ci := e.ids[res.id].call
		if ci >= 0 {
			if s := e.calls[ci].session; len(s) > 0 && len(res.session) > 0 && s != res.session {
				ci = -1
			}
		}
		if ci == cutCall {
			continue
		}
		if ci < 0 {
			unmatched++
			continue
		}
		row := e.calls[ci].row
		r := &e.rowv[row]
		r.results++
		if res.failed {
			r.errors++
		}
		if res.lat > 0 {
			e.vals = append(e.vals, rankVal(row, res.lat.Microseconds()))
		}
	}
	return unmatched
}

// retries counts, per row, the calls with the arguments of an earlier call in the same
// session at most retryTurns turns before, the same turn included: an identical call made
// alongside another does the same work twice. Calls whose arguments or turn are unknown
// count as none.
func (e *effScan) retries() {
	var session string
	var sh uint64
	for i := range e.calls {
		cl := &e.calls[i]
		if cl.args == 0 || cl.tn == 0 {
			continue
		}
		if i == 0 || cl.session != session { // calls run in sessions, so hash each run once
			session, sh = cl.session, maphash.String(idSeed, cl.session)
		}
		key := sh ^ bits.RotateLeft64(cl.args, 29) ^ uint64(cl.row)*0x9e3779b97f4a7c15 //nolint:gosec // row is below effRows
		e.tries = append(e.tries, effTry{key: key, tn: cl.tn, call: int32(i)})         //nolint:gosec // bounded by the ring
	}
	slices.SortFunc(e.tries, func(a, b effTry) int {
		if a.key != b.key {
			return cmp.Compare(a.key, b.key)
		}
		return cmp.Compare(a.tn, b.tn)
	})
	for i := 1; i < len(e.tries); i++ {
		ta, tb := &e.tries[i-1], &e.tries[i]
		if ta.key != tb.key || tb.tn-ta.tn > retryTurns {
			continue
		}
		a, b := &e.calls[ta.call], &e.calls[tb.call]
		if a.row == b.row && a.args == b.args && a.session == b.session { // the hash matched; the call must too
			e.rowv[b.row].retries++
		}
	}
}
