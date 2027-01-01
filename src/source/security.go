package source

import (
	"context"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/inorbithr/ahto/sdk/go"
	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
)

// SecurityName is the security service's name in the gateway.
const SecurityName = "security"

// Security is the SecurityService over the same lake and engine as the source server
// (atlas/rfc/0009): the advisories a sync keeps in the lake, searched with SQL.
type Security struct {
	securityv1.UnimplementedSecurityServiceServer
	s *Server
}

// Security returns the security service of the server.
func (s *Server) Security() *Security { return &Security{s: s} }

// Local is the security service as a backend of the gateway.
func (x *Security) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: SecurityName, Desc: &securityv1.SecurityService_ServiceDesc, Impl: x, Files: files}, nil
}

// FeedNotice is one line for the startup log when no advisory feed has ever synced or the
// latest sync is stale, naming the fix; empty when the feeds are current or cannot be read.
// It reuses feedState, the same state GetPosture answers, and never syncs.
func (x *Security) FeedNotice(ctx context.Context) string {
	fi, ok := x.feedNow(ctx)
	if !ok {
		return ""
	}
	switch fi.state {
	case securityv1.FeedState_FEED_STATE_NEVER_SYNCED:
		return "security: no advisory feed has ever synced, so a repository with no finding has status unknown, not safe; run `ahto security sync`"
	case securityv1.FeedState_FEED_STATE_STALE:
		return "security: advisory feeds last synced " + fi.at.AsTime().Format("2006-01-02") + ", older than lake.security.feed_max_age, so a repository with no finding has status unknown; run `ahto security sync`"
	}
	return ""
}

// feedNow is the feed state now, false when it cannot be read.
func (x *Security) feedNow(ctx context.Context) (feedInfo, bool) {
	var fi feedInfo
	if cur := x.s.peek(); cur == nil || cur.engine == nil {
		fi.state = securityv1.FeedState_FEED_STATE_NEVER_SYNCED // no lake yet (a lake that fails to open is logged by Start), so no feed either
		return fi, true
	}
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return fi, false
	}
	defer release()
	if fi, err = x.feedState(ctx, st, time.Now()); err != nil {
		return fi, false
	}
	return fi, true
}

// refillAdvisories reads the kept feed copies again, once, when the stored advisories
// lack a column this version reads. It downloads nothing, so it does not depend on
// lake.security.first_sync. Until it has run, such a finding is graded as before.
func (x *Security) refillAdvisories(ctx context.Context) {
	if cur := x.s.peek(); cur == nil || cur.engine == nil {
		return // no lake yet, so nothing stored
	}
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return
	}
	lack, err := st.engine.AdvisoriesLackInformational(ctx)
	var rows []lake.AdvisorySourceRow
	if err == nil && lack {
		rows, err = st.engine.AdvisorySources(ctx)
	}
	release()
	if err != nil {
		x.s.logger.Warn().Err(err).Msg("security: could not check the stored advisories")
		return
	}
	if !lack {
		return
	}
	x.s.logger.Info().Msg("security: stored advisories lack RustSec's informational marker; reading the kept feed copies again (no download)")
	ran := false
	_, err = x.write(ctx, func(l *lake.Lake) (rep advisory.Report, err error) {
		rep, ran, err = advisory.Reread(ctx, l, rows)
		return rep, err
	})
	switch {
	case err != nil:
		x.s.logger.Warn().Err(err).Msg("security: reading the feed copies again failed; `ahto security sync` does the same")
	case !ran:
		x.s.logger.Warn().Msg("security: a feed copy is gone, so the stored advisories are left as they are; run `ahto security sync`")
	default:
		x.s.logger.Info().Msg("security: the advisories are read again")
	}
}

// FirstSync runs one sync of the default feeds when no feed has ever synced and
// lake.security.first_sync is on (#777). It is the
// same sync as SyncAdvisories and `ahto security sync` (runSync), waits its turn for the
// lake's write lock, and answers false with no error when it had nothing to do (feeds
// present, switched off, or public mode). The caller runs it in the background.
func (x *Security) FirstSync(ctx context.Context) (bool, advisory.Report, error) {
	if x.s.public.Load() {
		return false, advisory.Report{}, nil
	}
	x.refillAdvisories(ctx)
	if !x.s.settings.Security.FirstSync {
		return false, advisory.Report{}, nil
	}
	if fi, ok := x.feedNow(ctx); !ok || fi.state != securityv1.FeedState_FEED_STATE_NEVER_SYNCED {
		return false, advisory.Report{}, nil
	}
	feeds, err := advisory.Select(nil)
	if err != nil {
		return false, advisory.Report{}, err
	}
	x.s.logger.Info().Msg("security: no advisory feed has synced; fetching the default feeds in the background (lake.security.first_sync: false turns this off)")
	rep, err := x.runSync(ctx, feeds, false, nil)
	return true, rep, err
}

// runSync is the one server-side sync path: it downloads, waits for the lake's write lock, runs
// advisory.Sync, and refreshes the served state so the new tables are read at once.
func (x *Security) runSync(ctx context.Context, feeds []advisory.Feed, offline bool, progress func(advisory.Progress)) (advisory.Report, error) {
	o, err := advisory.Download(ctx, x.s.settings.FeedDir(), advisory.Options{Feeds: feeds, Offline: offline, Progress: progress})
	if err != nil {
		return advisory.Report{}, err
	}
	return x.write(ctx, func(l *lake.Lake) (advisory.Report, error) { return advisory.Sync(ctx, l, o) })
}

// write runs one change of the advisory tables under the lake's write lock and refreshes
// the served state.
func (x *Security) write(ctx context.Context, change func(*lake.Lake) (advisory.Report, error)) (advisory.Report, error) {
	l, release, err := x.s.sync.OpenWrite(ctx)
	if err != nil {
		return advisory.Report{}, err
	}
	rep, err := change(l)
	release()
	if err != nil {
		return rep, err
	}
	// The new tables are in the lake now; the next call reads them, sent or not.
	if err := x.s.refresh(context.WithoutCancel(ctx)); err != nil {
		x.s.logger.Warn().Err(err).Msg("refresh after an advisory sync")
	}
	return rep, nil
}

func (x *Security) GetSources(ctx context.Context, _ *securityv1.GetSourcesRequest) (*securityv1.GetSourcesResponse, error) {
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	rows, err := st.engine.AdvisorySources(ctx)
	if err != nil {
		return nil, StatusOf(err)
	}
	return &securityv1.GetSourcesResponse{Sources: sources(rows), ManifestSeq: st.seq, Known: advisory.Names()}, nil
}

// SyncAdvisories downloads the feeds into one lake run, as `ahto security sync` does, and
// waits its turn with the crawls for the lake's write lock.
func (x *Security) SyncAdvisories(req *securityv1.SyncAdvisoriesRequest, stream grpc.ServerStreamingServer[securityv1.SyncAdvisoriesResponse]) error {
	if x.s.public.Load() {
		return status.Error(codes.PermissionDenied, "a sync writes the lake, which public mode does not allow")
	}
	feeds, err := advisory.Select(req.GetFeeds())
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	ctx := stream.Context()
	var sendErr error
	rep, err := x.runSync(ctx, feeds, req.GetOffline(), func(p advisory.Progress) {
		if sendErr == nil {
			sendErr = stream.Send(&securityv1.SyncAdvisoriesResponse{Feed: p.Feed, Phase: p.Phase, Records: p.Records,
				Status: p.Status, Error: p.Error})
		}
	})
	if err != nil {
		return StatusOf(err)
	}
	if sendErr != nil {
		return sendErr
	}
	return stream.Send(&securityv1.SyncAdvisoriesResponse{Phase: "done", Status: "ok", Report: &securityv1.SyncReport{
		Advisories: rep.Advisories, Duplicates: rep.Duplicates, Skipped: rep.Skipped, ManifestSeq: rep.Seq,
		Sources: sources(rep.Sources)}})
}

func (x *Security) SearchAdvisories(ctx context.Context, req *securityv1.SearchAdvisoriesRequest) (*securityv1.SearchAdvisoriesResponse, error) {
	size, offset, err := paging.Args(req, 50, 200)
	if err != nil {
		return nil, err
	}
	s := query.AdvisorySearch{Query: req.GetQuery(), Ecosystem: req.GetEcosystem(), Package: req.GetPackage(),
		KEVOnly: req.GetKevOnly(), EPSSMin: req.GetEpssMin(), IncludeWithdrawn: req.GetIncludeWithdrawn(),
		Limit: size, Offset: offset}
	if v := req.GetSeverityMin(); v != securityv1.Severity_SEVERITY_UNSPECIFIED {
		s.SeverityMin = severityName(v)
	}
	switch req.GetOrder() {
	case securityv1.Order_ORDER_MODIFIED:
		s.Order = "modified"
	case securityv1.Order_ORDER_SCORE:
		s.Order = "score"
	case securityv1.Order_ORDER_EPSS:
		s.Order = "epss"
	case securityv1.Order_ORDER_PUBLISHED:
		s.Order = "published"
	}
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	page, err := st.engine.SearchAdvisories(ctx, s)
	if err != nil {
		return nil, StatusOf(err)
	}
	out := &securityv1.SearchAdvisoriesResponse{Total: page.Total, Kev: page.KEV, ManifestSeq: st.seq,
		Ecosystems: facets(page.Ecosystems), Severities: facets(page.Severities),
		PublishedByMonth: facets(page.PublishedByMonth), KevByMonth: facets(page.KEVByMonth),
		EpssBuckets: facets(page.EPSSBuckets), Cwes: facets(page.CWEs)}
	for i := range page.Advisories {
		out.Advisories = append(out.Advisories, advisoryMsg(&page.Advisories[i]))
	}
	out.NextPageToken = paging.Next(req, offset, len(page.Advisories), int(page.Total))
	return out, nil
}

func (x *Security) GetAdvisory(ctx context.Context, req *securityv1.GetAdvisoryRequest) (*securityv1.GetAdvisoryResponse, error) {
	if strings.TrimSpace(req.GetId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "id is required")
	}
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	d, err := st.engine.Advisory(ctx, req.GetId())
	if err != nil {
		return nil, StatusOf(err)
	}
	out := &securityv1.GetAdvisoryResponse{Advisory: advisoryMsg(&d.Advisory), Details: d.Details, Related: d.Related}
	for _, a := range d.Affected {
		m := &securityv1.Affected{Ecosystem: a.Ecosystem, Package: a.Package, Purl: a.PURL, Versions: a.Versions}
		for _, r := range a.Ranges {
			rm := &securityv1.Range{Type: r.Type, Repo: r.Repo}
			for _, e := range r.Events {
				rm.Events = append(rm.Events, &securityv1.Event{Kind: e.Kind, Value: e.Value})
			}
			m.Ranges = append(m.Ranges, rm)
		}
		out.Affected = append(out.Affected, m)
	}
	for _, r := range d.References {
		ref := &securityv1.Reference{Type: r.Type, Url: r.URL}
		if r.Commit != nil {
			ref.Commit = *r.Commit
		}
		out.References = append(out.References, ref)
	}
	if k := d.KEVEntry; k != nil {
		out.KevEntry = &securityv1.Kev{Vendor: k.Vendor, Product: k.Product, Name: k.Name, Description: k.Description,
			RequiredAction: k.RequiredAct, DateAdded: k.DateAdded, DueDate: k.DueDate, Ransomware: k.Ransomware}
	}
	for _, c := range d.Commits {
		out.Commits = append(out.Commits, &securityv1.CommitInLake{Repo: c.Repo, Commit: c.Commit, Role: c.Role})
	}
	return out, nil
}

func advisoryMsg(a *query.Advisory) *securityv1.Advisory {
	return &securityv1.Advisory{Id: a.ID, Aliases: a.Aliases, Cve: a.CVE, Summary: a.Summary, Severity: severityEnum(a.Severity),
		Score: a.Score, Vector: a.Vector, Published: microsOpt(a.PublishedTS), Modified: micros(a.ModifiedTS),
		Withdrawn: microsOpt(a.WithdrawnTS), Kev: a.KEV, Epss: a.EPSS, EpssPercentile: a.Percentile, Ecosystems: a.Ecosystems,
		Packages: a.Packages, Cwes: a.CWEs, Feed: a.Feed}
}

func sources(rows []lake.AdvisorySourceRow) []*securityv1.Source {
	out := make([]*securityv1.Source, 0, len(rows))
	for _, r := range rows {
		m := &securityv1.Source{Name: r.Name, Url: r.URL, Status: r.Status, Records: r.Records, Bytes: r.Bytes,
			Fetched: micros(r.Fetched), Changed: micros(r.Changed), DurationMs: r.Duration / 1000}
		if r.Error != nil {
			m.Error = *r.Error
		}
		out = append(out, m)
	}
	return out
}

func facets(cs []query.Count) []*securityv1.Facet {
	out := make([]*securityv1.Facet, len(cs))
	for i, c := range cs {
		out[i] = &securityv1.Facet{Value: c.Value, Count: c.Count}
	}
	return out
}

// microsOpt is micros for a time that may be absent.
func microsOpt(us *int64) *timestamppb.Timestamp {
	if us == nil {
		return nil
	}
	return micros(*us)
}

// severityEnum and severityName map the lake's severity names, advisory.Severities, to the
// enum, whose values run from unknown (1) up to critical (6).
func severityEnum(s string) securityv1.Severity {
	if slices.Contains(advisory.Severities(), s) {
		return securityv1.Severity(advisory.SeverityRank(s) + 1)
	}
	return securityv1.Severity_SEVERITY_UNKNOWN
}

func severityName(v securityv1.Severity) string {
	sevs := advisory.Severities()
	i := len(sevs) - int(v)
	if i < 0 || i >= len(sevs) {
		return "unknown"
	}
	return sevs[i]
}
