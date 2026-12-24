package history

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	pb "github.com/inorbithr/ahto/sdk/go/ahto/history/v1"
)

// maxPageBytes is the most one page of events takes as a message, under the 4 MiB a gRPC
// client takes; a page is cut short of its page_size to keep it. An event counts its
// row's size, partSlot more for each part (its digest) and eventFrame for the tags and
// lengths.
const (
	maxPageBytes = MaxBatchBytes - 64<<10
	partSlot     = 34 - 8 // a digest in the answer, less the number the size counts
	eventFrame   = 256
)

// Status is what the owner's history holds and what left it. No content.
func (st *Store) Status(ctx context.Context, owner string) (*pb.GetHistoryStatusResponse, error) {
	unlock, err := st.rlock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	out := &pb.GetHistoryStatusResponse{Enabled: true, KeepDays: uint32(st.keepDays), MaxBytes: uint64(st.maxBytes), StoreFull: st.full.Load()} //nolint:gosec // both are 0 or more
	var from, removedAt sql.NullTime
	var eventBytes, partBytes int64
	err = st.db.QueryRowContext(ctx, `SELECT count(*), count(DISTINCT session_id), coalesce(sum(size), 0)::BIGINT, min(happened) FROM history_events WHERE owner = ?`, owner).
		Scan(&out.Events, &out.Sessions, &eventBytes, &from)
	if err != nil {
		return nil, err
	}
	if err := st.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(stored_bytes) FILTER (NOT waiting), 0)::BIGINT FROM history_parts WHERE owner = ?`, owner).Scan(&out.Parts, &partBytes); err != nil {
		return nil, err
	}
	err = st.db.QueryRowContext(ctx, `SELECT size_removed_events, size_removed_bytes, size_removed_at, age_removed_events, age_removed_bytes, held_back FROM history_owners WHERE owner = ?`, owner).
		Scan(&out.SizeRemovedEvents, &out.SizeRemovedBytes, &removedAt, &out.AgeRemovedEvents, &out.AgeRemovedBytes, &out.HeldBack)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	out.UsedBytes = uint64(eventBytes + partBytes) //nolint:gosec // sums of sizes
	if st.maxBytes > 0 {
		out.PercentFull = uint32(min(out.UsedBytes*100/uint64(st.maxBytes), 1<<31)) //nolint:gosec // clipped
	}
	if from.Valid {
		from.Time = midnight(from.Time)
	}
	out.KeptFrom, out.SizeRemovedAt = stampOf(from), stampOf(removedAt)
	return out, nil
}

// Missing is those of digests the owner's history does not hold, in the order asked.
func (st *Store) Missing(ctx context.Context, owner string, digests [][]byte) ([][]byte, error) {
	if len(digests) == 0 {
		return nil, nil
	}
	unlock, err := st.rlock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	kept := make(map[string]bool, len(digests))
	if err := st.byDigest(ctx, "digest", owner, digests, func(r *sql.Rows) error {
		var d []byte
		if err := r.Scan(&d); err != nil {
			return err
		}
		kept[string(d)] = true
		return nil
	}); err != nil {
		return nil, err
	}
	var out [][]byte
	for _, d := range digests {
		if !kept[string(d)] {
			out = append(out, d)
		}
	}
	return out, nil
}

// Sessions is a page of the owner's sessions, the newest event first, and how many there
// are.
func (st *Store) Sessions(ctx context.Context, owner, program string, limit, offset int) ([]*pb.HistorySession, int, error) {
	unlock, err := st.rlock(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer unlock()
	from := ` FROM history_sessions s JOIN history_events e ON e.owner = s.owner AND e.session_id = s.id WHERE s.owner = ?`
	args := []any{owner}
	if program != "" {
		from += " AND s.program = ?"
		args = append(args, program)
	}
	var total int
	if err := st.db.QueryRowContext(ctx, "SELECT count(DISTINCT s.id)"+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	var out []*pb.HistorySession
	q := "SELECT s.id, s.program, s.title, s.project, min(e.happened), max(e.happened), count(*)" + from +
		" GROUP BY s.id, s.program, s.title, s.project ORDER BY max(e.happened) DESC, s.id LIMIT ? OFFSET ?"
	err = each(ctx, st.db, q, append(args, limit, offset), func(r *sql.Rows) error {
		s := &pb.HistorySession{}
		var first, last sql.NullTime
		if err := r.Scan(&s.Id, &s.Program, &s.Title, &s.Project, &first, &last, &s.Events); err != nil {
			return err
		}
		s.FirstEventAt, s.LastEventAt = stampOf(first), stampOf(last)
		out = append(out, s)
		return nil
	})
	return out, total, err
}

// list reads a DuckDB list column.
func list[T any](v any) ([]T, error) {
	items, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("a list column reads as %T", v)
	}
	out := make([]T, len(items))
	for i, it := range items {
		if out[i], ok = it.(T); !ok {
			return nil, fmt.Errorf("a list item reads as %T", it)
		}
	}
	return out, nil
}

// Events is a page of one session's events, oldest first unless newestFirst, without the
// parts but with their digests, and whether more follow. ErrNotFound for a session that
// is not the owner's.
func (st *Store) Events(ctx context.Context, owner, session string, kinds []string, newestFirst bool, limit, offset int) ([]*pb.HistoryEvent, bool, error) {
	unlock, err := st.rlock(ctx)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	var found bool
	if err := st.db.QueryRowContext(ctx, "SELECT count(*) > 0 FROM history_events WHERE owner = ? AND session_id = ?", owner, session).Scan(&found); err != nil {
		return nil, false, err
	}
	if !found {
		return nil, false, ErrNotFound
	}
	q := `SELECT id, happened, position, version, program, model, thread, parent, project, kind, who, whom, tool, file, command, text, error, call_id, ref, source,
		bytes, tokens_in, tokens_out, tokens_cached, cost_micros, duration_ms, parts, withheld_slots, withheld_reasons, held_back, size
		FROM history_events WHERE owner = ? AND session_id = ?`
	args := []any{owner, session}
	if len(kinds) > 0 {
		q += " AND kind IN (" + marks(len(kinds)) + ")"
		for _, k := range kinds {
			args = append(args, k)
		}
	}
	order := " ORDER BY happened, position, id"
	if newestFirst {
		order = " ORDER BY happened DESC, position DESC, id DESC"
	}
	var out []*pb.HistoryEvent
	var nos [][]int64
	more, cut, bytes := false, false, int64(0)
	err = each(ctx, st.db, q+order+" LIMIT ? OFFSET ?", append(args, limit+1, offset), func(r *sql.Rows) error {
		if cut || len(out) == limit {
			more = true
			return nil
		}
		e := &pb.HistoryEvent{SessionId: session}
		var happened sql.NullTime
		var parts, emptyAt, emptyWhy any
		var held uint8
		var size int64
		if err := r.Scan(&e.Id, &happened, &e.Position, &e.Version, &e.Program, &e.Model, &e.Thread, &e.Parent, &e.Project, &e.Kind, &e.Who, &e.Whom, &e.Tool, &e.File, &e.Command, &e.Text, &e.Error, &e.Call, &e.Ref, &e.Source,
			&e.Bytes, &e.TokensIn, &e.TokensOut, &e.TokensCached, &e.CostMicros, &e.DurationMs, &parts, &emptyAt, &emptyWhy, &held, &size); err != nil {
			return err
		}
		e.Happened, e.HeldBack = stampOf(happened), pb.HistoryReason(held)
		n, err := list[int64](parts)
		if err != nil {
			return err
		}
		cost := size + partSlot*int64(len(n)) + eventFrame
		if len(out) > 0 && bytes+cost > maxPageBytes {
			cut, more = true, true
			return nil
		}
		bytes += cost
		if e.WithheldSlots, err = list[uint32](emptyAt); err != nil {
			return err
		}
		why, err := list[uint32](emptyWhy)
		if err != nil {
			return err
		}
		for _, w := range why {
			e.WithheldReasons = append(e.WithheldReasons, pb.HistoryReason(w)) //nolint:gosec // written from the enum
		}
		out, nos = append(out, e), append(nos, n)
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, more, st.digests(ctx, owner, out, nos)
}

// digests fills each event's parts with the digests of its part numbers; 0 stays empty.
func (st *Store) digests(ctx context.Context, owner string, events []*pb.HistoryEvent, nos [][]int64) error {
	var want []int64
	for _, n := range nos {
		want = append(want, n...)
	}
	slices.Sort(want)
	want = slices.Compact(want)
	if len(want) > 0 && want[0] == 0 {
		want = want[1:]
	}
	by := make(map[int64][]byte, len(want))
	if len(want) > 0 {
		// The numbers are this store's own integers, so they are written into the query:
		// thousands of parameters cost more than the lookup.
		var b strings.Builder
		for i, n := range want {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, "%d", n)
		}
		q := "SELECT part_no, digest FROM history_parts WHERE owner = ? AND part_no IN (" + b.String() + ")" //nolint:gosec // integers of this store
		if err := each(ctx, st.db, q, []any{owner}, func(r *sql.Rows) error {
			var no int64
			var d []byte
			if err := r.Scan(&no, &d); err != nil {
				return err
			}
			by[no] = d
			return nil
		}); err != nil {
			return err
		}
	}
	for i, e := range events {
		e.Parts = make([][]byte, len(nos[i]))
		for j, n := range nos[i] {
			e.Parts[j] = by[n]
		}
	}
	return nil
}

// maxAnswerData is the most data one answer of Parts carries, so it stays under the size of
// a message.
const maxAnswerData = MaxBatchBytes

// Parts is the owner's parts among digests, in the order asked, each once, as far as
// maxAnswerData holds, and the digests that did not fit. A digest that is not kept is in
// neither. Two scans whatever the number: the sizes, then the bytes of those that fit,
// which are decompressed without the lock.
func (st *Store) Parts(ctx context.Context, owner string, digests [][]byte, enc pb.HistoryEncoding) (*pb.GetHistoryPartsResponse, error) {
	out := &pb.GetHistoryPartsResponse{}
	if enc == pb.HistoryEncoding_HISTORY_ENCODING_ZSTD {
		out.Encoding = enc
	}
	if len(digests) == 0 {
		return out, nil
	}
	if err := st.frames(ctx, owner, digests, out); err != nil {
		return nil, err
	}
	if out.Encoding == pb.HistoryEncoding_HISTORY_ENCODING_ZSTD {
		return out, nil
	}
	for _, p := range out.Parts {
		data, err := st.dec.DecodeAll(p.Data, make([]byte, 0, p.RawBytes))
		if err != nil {
			return nil, fmt.Errorf("a kept part does not decompress: %w", err)
		}
		p.Data = data
	}
	return out, nil
}

// frames fills out with the kept zstd frames that fit, and the rest. Both queries are under
// one read lock, so no part leaves between them.
func (st *Store) frames(ctx context.Context, owner string, digests [][]byte, out *pb.GetHistoryPartsResponse) error {
	unlock, err := st.rlock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	type size struct{ raw, stored uint64 }
	sizes := make(map[string]size, len(digests))
	if err := st.byDigest(ctx, "digest, raw_bytes, stored_bytes", owner, digests, func(r *sql.Rows) error {
		var d []byte
		var s size
		if err := r.Scan(&d, &s.raw, &s.stored); err != nil {
			return err
		}
		sizes[string(d)] = s
		return nil
	}); err != nil {
		return err
	}
	var fit [][]byte
	seen := make(map[string]bool, len(sizes))
	var total uint64
	for _, d := range digests {
		s, ok := sizes[string(d)]
		if !ok || seen[string(d)] {
			continue
		}
		seen[string(d)] = true
		n := s.raw
		if out.Encoding == pb.HistoryEncoding_HISTORY_ENCODING_ZSTD {
			n = s.stored
		}
		if len(out.Rest) > 0 || (len(fit) > 0 && total+n > maxAnswerData) {
			out.Rest = append(out.Rest, d)
			continue
		}
		total += n
		fit = append(fit, d)
	}
	if len(fit) == 0 {
		return nil
	}
	frames := make(map[string][]byte, len(fit))
	if err := st.byDigest(ctx, "digest, data", owner, fit, func(r *sql.Rows) error {
		var d, data []byte
		if err := r.Scan(&d, &data); err != nil {
			return err
		}
		frames[string(d)] = data
		return nil
	}); err != nil {
		return err
	}
	out.Parts = make([]*pb.HistoryPartData, len(fit))
	for i, d := range fit {
		out.Parts[i] = &pb.HistoryPartData{Digest: d, Data: frames[string(d)], RawBytes: sizes[string(d)].raw}
	}
	return nil
}

// byDigest reads columns of the owner's parts that have one of digests, in one query. The
// caller holds mu.
func (st *Store) byDigest(ctx context.Context, columns, owner string, digests [][]byte, row func(*sql.Rows) error) error {
	args := make([]any, 1, len(digests)+1)
	args[0] = owner
	for _, d := range digests {
		args = append(args, d)
	}
	q := "SELECT " + columns + " FROM history_parts WHERE owner = ? AND digest IN (" + marks(len(digests)) + ")" //nolint:gosec // this package's columns and parameters
	return each(ctx, st.db, q, args, row)
}

// Part is one part of the owner's by its digest, as the zstd frame kept or decompressed.
func (st *Store) Part(ctx context.Context, owner string, digest []byte, enc pb.HistoryEncoding) (*pb.GetHistoryPartResponse, error) {
	unlock, err := st.rlock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	var data []byte
	var raw uint64
	err = st.db.QueryRowContext(ctx, "SELECT data, raw_bytes FROM history_parts WHERE owner = ? AND digest = ? LIMIT 1", owner, digest).Scan(&data, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if enc == pb.HistoryEncoding_HISTORY_ENCODING_ZSTD {
		return &pb.GetHistoryPartResponse{Data: data, Encoding: enc, RawBytes: raw}, nil
	}
	out, err := st.dec.DecodeAll(data, make([]byte, 0, raw))
	if err != nil {
		return nil, fmt.Errorf("a kept part does not decompress: %w", err)
	}
	return &pb.GetHistoryPartResponse{Data: out, RawBytes: raw}, nil
}
