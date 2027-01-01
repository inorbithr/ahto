package source

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/sdk/go"
	depsv1 "github.com/inorbithr/ahto/sdk/go/ahto/deps/v1"
	"github.com/inorbithr/ahto/src/depwatch"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/protocol"
)

// DepsName is the dependency service's name in the gateway.
const DepsName = "deps"

// Deps is the DepsService over the same lake and engine as the source server
// (atlas/rfc/0027): the versions the registries list and the updates ahto would propose.
// It reads and plans only; nothing is written to a repository.
type Deps struct {
	depsv1.UnimplementedDepsServiceServer
	s *Server
	// Readers replace the registry readers of a sync; nil means depwatch's defaults.
	Readers []depwatch.Reader
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// Deps returns the dependency service of the server.
func (s *Server) Deps() *Deps { return &Deps{s: s} }

// Local is the dependency service as a backend of the gateway.
func (x *Deps) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: DepsName, Desc: &depsv1.DepsService_ServiceDesc, Impl: x, Files: files}, nil
}

func (x *Deps) now() time.Time {
	if x.Now != nil {
		return x.Now()
	}
	return time.Now()
}

// named is a repository the service plans: the key it is selected by and its name.
type named struct{ key, name string }

// repos are the repositories a request names, or every one with a snapshot when it names
// none, by name; with none named, cold is the names of those whose head is still loading
// after a start (state.liveRepos), which are not read.
func (x *Deps) repos(ctx context.Context, names []string) (out []named, cold []string, err error) {
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	if len(names) == 0 {
		live, isCold := st.liveRepos()
		have := map[string]bool{}
		for _, r := range live {
			out = append(out, named{r.Row.RepoID, r.Row.DisplayName})
			have[r.Row.RepoID] = true
		}
		if isCold {
			for _, row := range st.live {
				if _, ok := st.repos[row.RepoID]; ok && !have[row.RepoID] {
					cold = append(cold, row.DisplayName)
				}
			}
		}
		return out, cold, nil
	}
	for _, n := range names {
		r, err := st.repo(n)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, named{r.Row.RepoID, r.Row.DisplayName})
	}
	return out, nil, nil
}

// target is the target of the repository key at rev (the default branch head when
// empty), from its security analysis, kept per commit, and its pin and policy files.
// warmUp: see Server.place.
func (x *Deps) target(ctx context.Context, key, rev string, warmUp bool) (depwatch.Target, []string, error) {
	a, _, _, err := x.s.Security().analyseFeeds(ctx, key, rev, false, warmUp)
	if err != nil {
		return depwatch.Target{}, nil, err
	}
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return depwatch.Target{}, nil, err
	}
	defer release()
	r, err := st.repo(key)
	if err != nil {
		return depwatch.Target{}, nil, err
	}
	done, err := x.s.place(ctx, x.s.manifests, warmUp)
	if err != nil {
		return depwatch.Target{}, nil, err
	}
	defer done()
	t, skipped, err := depwatch.Load(ctx, r, a.repo, a.Commit, a.Analysis, func(oid git.OID, most int64) ([]byte, error) {
		return x.s.blobUpTo(ctx, key, oid, most)
	})
	if err != nil {
		return depwatch.Target{}, nil, StatusOf(err)
	}
	return t, skipped, nil
}

func (x *Deps) ListOutdated(ctx context.Context, req *depsv1.ListOutdatedRequest) (*depsv1.ListOutdatedResponse, error) {
	if req.GetRepo() == "" && req.GetCommit() != "" {
		return nil, status.Error(codes.InvalidArgument, "commit needs repo")
	}
	var names []string
	if req.GetRepo() != "" {
		names = []string{req.GetRepo()}
	}
	repos, cold, err := x.repos(ctx, names)
	if err != nil {
		return nil, err
	}
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := st.engine.PackageVersions(ctx)
	seq := st.seq
	release()
	if err != nil {
		return nil, StatusOf(err)
	}
	ix, now := depwatch.NewIndex(rows), x.now()
	out := &depsv1.ListOutdatedResponse{ManifestSeq: seq}
	for _, n := range repos {
		t, skipped, err := x.target(ctx, n.key, req.GetCommit(), false)
		if err != nil {
			if len(names) > 0 || ctx.Err() != nil {
				return nil, err
			}
			// One repository that cannot be planned does not hide the others.
			out.Repos = append(out.Repos, &depsv1.RepoPlan{Repo: n.name, Skipped: []string{status.Convert(err).Message()}})
			continue
		}
		out.Repos = append(out.Repos, repoPlan(t, depwatch.Plan(t, ix, now), skipped, req.GetPending()))
	}
	for _, n := range cold { // still loading after a start: listed as skipped, not read
		out.Repos = append(out.Repos, &depsv1.RepoPlan{Repo: n, Skipped: []string{status.Convert(stillReading("the head of " + n)).Message()}})
	}
	return out, nil
}

// SyncVersions reads the registries into one lake run and waits its turn with the crawls
// and the advisory syncs for the lake's write lock.
func (x *Deps) SyncVersions(ctx context.Context, req *depsv1.SyncVersionsRequest) (*depsv1.SyncVersionsResponse, error) {
	if x.s.public.Load() {
		return nil, status.Error(codes.PermissionDenied, "a sync writes the lake, which public mode does not allow")
	}
	repos, cold, err := x.repos(ctx, req.GetRepos())
	if err != nil {
		return nil, err
	}
	if len(cold) > 0 {
		// A sync writes the lake from every repository's targets: with some still loading it
		// would write from part of them, so it waits (nothing is read or written).
		return nil, stillReading("the repositories")
	}
	o := depwatch.Options{Readers: x.Readers, Now: x.Now}
	var skipped []string
	for _, n := range repos {
		t, _, err := x.target(ctx, n.key, "", true)
		if err != nil {
			if ctx.Err() != nil || isStillReading(err) {
				return nil, err
			}
			skipped = append(skipped, n.name+": "+status.Convert(err).Message())
			continue
		}
		o.Targets = append(o.Targets, t)
	}
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	o.Previous, err = st.engine.PackageVersions(ctx)
	if err == nil {
		o.Shadow, err = st.engine.DepsShadow(ctx)
	}
	release()
	if err != nil {
		return nil, StatusOf(err)
	}
	l, unlock, err := x.s.sync.OpenWrite(ctx)
	if err != nil {
		return nil, StatusOf(err)
	}
	rep, err := depwatch.Sync(ctx, l, o)
	unlock()
	if err != nil {
		return nil, StatusOf(err)
	}
	if err := x.s.refresh(context.WithoutCancel(ctx)); err != nil {
		x.s.logger.Warn().Err(err).Msg("refresh after a dependency sync")
	}
	out := &depsv1.SyncVersionsResponse{Versions: int64(rep.Versions), Proposed: int64(rep.Proposed),
		ManifestSeq: rep.Seq, Skipped: skipped}
	for _, e := range rep.Ecosystems {
		out.Ecosystems = append(out.Ecosystems, &depsv1.EcosystemReport{Ecosystem: e.Ecosystem, Source: e.Source,
			Packages: int64(e.Packages), Versions: int64(e.Versions), Unchanged: int64(e.Unchanged),
			Skipped: int64(e.Skipped), Failed: int64(e.Failed), Errors: e.Errors})
	}
	return out, nil
}

// repoPlan is a plan as the API gives it; pending keeps the updates still in their
// cooldown.
func repoPlan(t depwatch.Target, res depwatch.Result, skipped []string, pending bool) *depsv1.RepoPlan {
	p := &depsv1.RepoPlan{Repo: t.Repo, Commit: t.Commit, Policy: t.Policy.Source,
		UpToDate: int32(res.UpToDate), Skipped: skipped} //nolint:gosec // a repository has fewer dependencies than int32
	for _, u := range res.Updates {
		if u.Pending && !pending {
			continue
		}
		p.Updates = append(p.Updates, &depsv1.Update{Ecosystem: u.Ecosystem, Name: u.Name, From: u.From, To: u.To,
			Latest: u.Latest, Kind: u.Kind, Paths: u.Paths, PublishedAt: protocol.Stamp(u.Published),
			FirstSeenAt: protocol.Stamp(u.Seen), EligibleAt: protocol.Stamp(u.Eligible), CooldownDays: int32(u.CooldownDays), //nolint:gosec // days fit
			Pending: u.Pending, Security: u.Security, Advisories: u.Advisories})
	}
	for _, w := range res.Unknown {
		p.Unknown = append(p.Unknown, &depsv1.Dependency{Ecosystem: w.Ecosystem, Name: w.Name, Version: w.Current, Paths: w.Paths})
	}
	return p
}
