package source

import (
	"cmp"
	"context"
	"encoding/base64"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/0x19/ahto/src/deps"
	"github.com/0x19/ahto/src/git"
	securityv1 "github.com/0x19/ahto/src/pb/ahto/security/v1"
	"github.com/0x19/ahto/src/query"
)

// analysis is query.Analysis with the repository's name. A commit's files never change,
// so it is kept in the state's cache, which a new lake manifest (a crawl or an advisory
// sync) replaces.
type analysis struct {
	*query.Analysis
	repo string
}

// analyse is the analysis of repo at rev (a full id, a ref, or empty for the default
// branch head), read once per commit and lake manifest. seq is that manifest.
func (x *Security) analyse(ctx context.Context, repo, rev string) (*analysis, int64, error) {
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	r, err := st.repo(repo)
	if err != nil {
		return nil, 0, err
	}
	commit, err := r.At(ctx, rev, "commit")
	if err != nil {
		return nil, 0, grpcError(err)
	}
	key := "security.analysis\x00" + r.Row.RepoID + "\x00" + string(commit)
	if v, ok := st.cache.get(key); ok {
		return v.(*analysis), st.seq, nil
	}
	qa, err := r.Analyse(ctx, commit, func(oid git.OID) ([]byte, error) { return x.s.blob(ctx, repo, oid) })
	if err != nil {
		return nil, 0, grpcError(err)
	}
	a := &analysis{Analysis: qa, repo: r.Row.DisplayName}
	st.cache.add(key, a)
	return a, st.seq, nil
}

// grades maps query.Analysis.Grade to the enum.
var grades = map[string]securityv1.Grade{"A": securityv1.Grade_GRADE_A, "B": securityv1.Grade_GRADE_B,
	"C": securityv1.Grade_GRADE_C, "D": securityv1.Grade_GRADE_D, "E": securityv1.Grade_GRADE_E, "F": securityv1.Grade_GRADE_F}

// GetPosture is a repository's safety level at a commit.
func (x *Security) GetPosture(ctx context.Context, req *securityv1.GetPostureRequest) (*securityv1.GetPostureResponse, error) {
	a, seq, err := x.analyse(ctx, req.GetRepo(), req.GetCommit())
	if err != nil {
		return nil, err
	}
	out := &securityv1.GetPostureResponse{Repo: a.repo, Commit: string(a.Commit), Findings: int64(len(a.Findings)),
		ManifestsTruncated: a.Truncated, ManifestSeq: seq}
	g, reason := a.Grade()
	out.Grade, out.GradeReason = grades[g], reason
	for _, m := range a.Manifests {
		out.Manifests = append(out.Manifests, &securityv1.Manifest{Path: m.Path, Ecosystem: m.Ecosystem,
			Dependencies: int64(m.Dependencies), Error: m.Error})
	}
	bySev, byKind := map[string]int64{}, map[string]int64{}
	ids := map[string]bool{}
	var oldest *int64
	for _, f := range a.Findings {
		bySev[f.Severity]++
		byKind[f.Kind]++
		ids[f.ID] = true
		if f.KEV {
			out.Kev++
		}
		if f.Fixable() {
			out.Fixable++
		}
		if p := f.PublishedTS; p != nil && (oldest == nil || *p < *oldest) {
			oldest = p
		}
	}
	out.BySeverity, out.ByKind = severityFacets(bySev), kindFacets(byKind)
	out.Advisories = int64(len(ids))
	out.OldestOpenPublished = microsOpt(oldest)
	dc := &securityv1.DependencyCounts{Total: int64(len(a.Packages))}
	byEco := map[string]int64{}
	for _, p := range a.Packages {
		if p.Direct {
			dc.Direct++
		}
		byEco[p.Ecosystem]++
	}
	dc.ByEcosystem = countFacets(byEco)
	out.Dependencies = dc
	for _, e := range a.Exposure {
		out.Exposure = append(out.Exposure, &securityv1.Exposure{Ecosystem: e.Ecosystem, Packages: e.Packages,
			Advisories: e.Advisories, BySeverity: facets(e.Severities), Kev: e.KEV})
	}
	return out, nil
}

// ListDependencies lists the packages a repository pins at a commit.
func (x *Security) ListDependencies(ctx context.Context, req *securityv1.ListDependenciesRequest) (*securityv1.ListDependenciesResponse, error) {
	size, offset, err := pageArgs(req.GetPageSize(), req.GetPageToken(), 200, 1000)
	if err != nil {
		return nil, err
	}
	a, _, err := x.analyse(ctx, req.GetRepo(), req.GetCommit())
	if err != nil {
		return nil, err
	}
	words := strings.Fields(req.GetQuery())
	out := &securityv1.ListDependenciesResponse{Repo: a.repo, Commit: string(a.Commit)}
	byEco := map[string]int64{}
	var match []*query.Package
	for _, p := range a.Packages {
		if (req.GetDirectOnly() && !p.Direct) || (req.GetVulnerableOnly() && p.Findings == 0) || !query.HasWords(p.Name, words) {
			continue
		}
		byEco[p.Ecosystem]++
		if e := req.GetEcosystem(); e != "" && !strings.EqualFold(e, p.Ecosystem) {
			continue
		}
		match = append(match, p)
	}
	out.Ecosystems = countFacets(byEco)
	out.Total = int64(len(match))
	for _, p := range page(match, offset, size) {
		m := &securityv1.Dependency{Ecosystem: p.Ecosystem, Name: p.Name, Version: p.Version, Direct: p.Direct,
			Paths: p.Paths, Findings: p.Findings, Kev: p.KEV}
		if p.Worst != "" {
			m.MaxSeverity = severityEnum(p.Worst)
		}
		out.Dependencies = append(out.Dependencies, m)
	}
	out.NextPageToken = nextToken(offset, size, len(match))
	return out, nil
}

// ListFindings lists what is wrong in a repository at a commit.
func (x *Security) ListFindings(ctx context.Context, req *securityv1.ListFindingsRequest) (*securityv1.ListFindingsResponse, error) {
	size, offset, err := pageArgs(req.GetPageSize(), req.GetPageToken(), 100, 500)
	if err != nil {
		return nil, err
	}
	a, seq, err := x.analyse(ctx, req.GetRepo(), req.GetCommit())
	if err != nil {
		return nil, err
	}
	ff, err := findingFilter(req)
	if err != nil {
		return nil, err
	}
	out := &securityv1.ListFindingsResponse{Repo: a.repo, Commit: string(a.Commit), ManifestSeq: seq}
	bySev, byEco, byKind := map[string]int64{}, map[string]int64{}, map[string]int64{}
	var match []query.Finding
	for _, f := range a.Findings {
		if !ff.Keep(&f) {
			continue
		}
		ecoOK := req.GetEcosystem() == "" || strings.EqualFold(req.GetEcosystem(), f.Ecosystem)
		if ff.KeepKind(&f) {
			byEco[f.Ecosystem]++
		}
		if ecoOK {
			byKind[f.Kind]++
		}
		if !ecoOK || !ff.KeepKind(&f) {
			continue
		}
		bySev[f.Severity]++
		if f.KEV {
			out.Kev++
		}
		if f.Fixable() {
			out.Fixable++
		}
		match = append(match, f)
	}
	switch req.GetOrder() {
	case securityv1.FindingOrder_FINDING_ORDER_EPSS:
		slices.SortStableFunc(match, func(x, y query.Finding) int { return cmpDesc(x.EPSS, y.EPSS) })
	case securityv1.FindingOrder_FINDING_ORDER_PUBLISHED:
		slices.SortStableFunc(match, func(x, y query.Finding) int { return -cmpDesc(x.PublishedTS, y.PublishedTS) })
	case securityv1.FindingOrder_FINDING_ORDER_PACKAGE:
		slices.SortStableFunc(match, func(x, y query.Finding) int {
			return cmp.Or(strings.Compare(x.Ecosystem, y.Ecosystem), strings.Compare(x.Package, y.Package),
				deps.Compare(x.Ecosystem, x.Version, y.Version))
		})
	}
	out.Severities, out.Ecosystems, out.Kinds, out.Total = severityFacets(bySev), countFacets(byEco), kindFacets(byKind), int64(len(match))
	for _, f := range page(match, offset, size) {
		out.Findings = append(out.Findings, findingMsg(&f))
	}
	out.NextPageToken = nextToken(offset, size, len(match))
	return out, nil
}

// findingFilter reads the filters ListFindings and StreamFindings share, but the ecosystem.
func findingFilter(req *securityv1.ListFindingsRequest) (query.FindingFilter, error) {
	ff := query.FindingFilter{KEVOnly: req.GetKevOnly(), FixableOnly: req.GetFixableOnly(),
		DirectOnly: req.GetDirectOnly(), Query: req.GetQuery()}
	if v := req.GetSeverityMin(); v != securityv1.Severity_SEVERITY_UNSPECIFIED {
		ff.SeverityMin = severityName(v)
	}
	if err := query.CheckKinds(req.GetKinds()); err != nil {
		return ff, status.Error(codes.InvalidArgument, err.Error())
	}
	ff.Kinds = req.GetKinds()
	return ff, nil
}

// findingMsg is a finding as the API sends it. Its id is stable for the same flaw and
// place, so a reader can track it across commits.
func findingMsg(f *query.Finding) *securityv1.Finding {
	m := &securityv1.Finding{Kind: f.Kind, Also: f.Also, Ecosystem: f.Ecosystem, Package: f.Package,
		Version: f.Version, Paths: f.Paths, Direct: f.Direct, FixedVersion: f.Fixed, Rule: f.Rule,
		IntroducedCommit: f.Introduced, FixedCommits: f.FixedCommits}
	if f.ID != "" {
		m.Advisory = advisoryMsg(&f.Advisory)
	}
	switch f.Kind {
	case query.KindCommit:
		m.Id = f.Kind + ":" + f.ID
		if len(f.FixedCommits) > 0 {
			m.FixedCommit = f.FixedCommits[0]
		}
	default:
		m.Id = f.Kind + ":" + f.ID + ":" + f.Ecosystem + ":" + f.Package + "@" + f.Version
	}
	return m
}

// kindFacets counts per kind of finding with every kind present, in query.Kinds order.
func kindFacets(m map[string]int64) []*securityv1.Facet {
	out := make([]*securityv1.Facet, len(query.Kinds))
	for i, k := range query.Kinds {
		out[i] = &securityv1.Facet{Value: k, Count: m[k]}
	}
	return out
}

// cmpDesc orders known values high to low, absent ones last.
func cmpDesc[T cmp.Ordered](a, b *T) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*b, *a)
}

// severityFacets counts per severity with every key present, worst first.
func severityFacets(m map[string]int64) []*securityv1.Facet {
	out := make([]*securityv1.Facet, len(query.Severities))
	for i, s := range query.Severities {
		out[i] = &securityv1.Facet{Value: s, Count: m[s]}
	}
	return out
}

// countFacets is m as facets, the largest first.
func countFacets(m map[string]int64) []*securityv1.Facet {
	out := make([]*securityv1.Facet, 0, len(m))
	for v, n := range m {
		out = append(out, &securityv1.Facet{Value: v, Count: n})
	}
	slices.SortFunc(out, func(a, b *securityv1.Facet) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Value, b.Value))
	})
	return out
}

// pageArgs reads a page size (0 means def, at most max) and a page token.
func pageArgs(size int32, token string, def, max int) (int, int, error) {
	n := int(size)
	switch {
	case n == 0:
		n = def
	case n < 0 || n > max:
		return 0, 0, status.Errorf(codes.InvalidArgument, "page_size %d is not 1 to %d", n, max)
	}
	offset, err := pageOffset(token)
	return n, offset, err
}

func page[T any](s []T, offset, size int) []T {
	if offset >= len(s) {
		return nil
	}
	return s[offset:min(offset+size, len(s))]
}

// nextToken is the page token after a page, empty on the last.
func nextToken(offset, size, total int) string {
	if next := offset + size; next < total {
		return base64.RawURLEncoding.EncodeToString([]byte("o" + strconv.Itoa(next)))
	}
	return ""
}
