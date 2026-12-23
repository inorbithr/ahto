package debug

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/debug/rewrite"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// lateLake is twoRepos, and runs once, at the first question about a commit, what another build
// sends in that moment.
type lateLake struct {
	twoRepos
	late *func()
}

func (l lateLake) CommitHolders(ctx context.Context, c []string) (map[string][]string, error) {
	if f := *l.late; f != nil {
		*l.late = nil
		f()
	}
	return l.twoRepos.CommitHolders(ctx, c)
}

// A listed build sends its first record under a service and version an open one has, between the
// judgement and the query.
func TestFirstRecordDuringTheCall(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)
	sendLog(t, hs.URL, "api", "dev", openRev, "open words")
	late := func() { sendLog(t, hs.URL, "api", "dev", listedRev, "secret words") }
	s := NewServer(st, nil, lateLake{late: &late})
	s.SetOpenRepository(func(id string) bool { return id == "open" })
	r, err := s.ListLogs(filtered(t), &debugv1.ListLogsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range r.GetLogs() {
		if strings.Contains(l.GetBody(), "secret") {
			t.Errorf("a listed record is answered, built from %q", l.GetBuiltFrom())
		}
	}
}

// What a filtered caller learns of a listed build by asking for its probe sites.
func TestProbeCallsTellNothingOfAWithheldBuild(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)
	sendLog(t, hs.URL, "listed", "v1", listedRev, "hello")
	const path = "corp.example/secret/internal/billing/main.go"
	if err := st.putSites(t.Context(), "listed", "v1", listedRev, true, []rewrite.Site{{File: path, Line: 17, Func: "charge"}, {File: path, Line: 40, Func: "refund"}}); err != nil {
		t.Fatal(err)
	}
	s := NewServer(st, nil, twoRepos{})
	s.SetOpenRepository(func(id string) bool { return id == "open" })
	create := func(service, file string) string {
		_, err := s.CreateProbe(filtered(t), &debugv1.CreateProbeRequest{Service: service, Version: "v1", File: file, Line: 20, Kind: "snapshot"})
		if err == nil {
			return "ok"
		}
		return err.Error()
	}
	sites := func(service, file string) string {
		r, err := s.GetProbeSites(filtered(t), &debugv1.GetProbeSitesRequest{Service: service, Version: "v1", File: file})
		if err != nil {
			return err.Error()
		}
		if len(r.GetBuiltFrom()) == 0 || r.GetBuiltFrom()[0] != "open" {
			return "withheld by Redact"
		}
		return r.String()
	}
	if got := create("listed", "main.go"); strings.Contains(got, "corp.example") || strings.Contains(got, "17") {
		t.Errorf("CreateProbe tells a path and lines of a listed build: %s", got)
	}
	if a, b := create("listed", "nofile.go"), create("nobody", "nofile.go"); a != b {
		t.Errorf("CreateProbe tells a listed build from none:\n %s\n %s", a, b)
	}
	if a, b := sites("listed", "main.go"), sites("listed", "nofile.go"); a != b {
		t.Errorf("GetProbeSites tells a file a listed build has from one it has not:\n %s\n %s", a, b)
	}
}

// A site table names no commit. A listed build sends one under the service and version of an open one.
func TestSitesOfASharedVersion(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)
	sendLog(t, hs.URL, "api", "dev", openRev, "hello")
	if code, b := post(t, hs.URL+"/v1/sites", "application/json", []byte(`{"service":"api","version":"dev","reset":true,"sites":[{"file":"corp.example/secret/main.go","line":17,"func":"charge"}]}`), false); code >= 300 {
		t.Fatalf("sites: %d %s", code, b)
	}
	s := NewServer(st, nil, twoRepos{})
	s.SetOpenRepository(func(id string) bool { return id == "open" })
	r, err := s.GetProbeSites(filtered(t), &debugv1.GetProbeSitesRequest{Service: "api", Version: "dev", File: "main.go"})
	if err == nil && len(r.GetBuiltFrom()) == 1 && r.GetBuiltFrom()[0] == "open" && len(r.GetSites()) > 0 {
		t.Errorf("a site table of an unknown commit is answered as open: %v", r)
	}
}

// Each file of a site table is answered by the commit its sender named, and a probe on a withheld
// build is, by its id, one that is not there.
func TestSitesAndProbesByCommit(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)
	sendLog(t, hs.URL, "api", "dev", openRev, "hello")
	sendLog(t, hs.URL, "listed", "v1", listedRev, "hello")
	table := func(file, rev string) {
		body := fmt.Sprintf(`{"service":"api","version":"dev","revision":%q,"sites":[{"file":%q,"line":17,"func":"charge"}]}`, rev, file)
		if code, b := post(t, hs.URL+"/v1/sites", "application/json", []byte(body), false); code >= 300 {
			t.Fatalf("sites: %d %s", code, b)
		}
	}
	table("acme/open.go", openRev)
	table("acme/listed.go", listedRev)
	table("acme/unsaid.go", "")
	s := NewServer(st, nil, twoRepos{})
	s.SetOpenRepository(func(id string) bool { return id == "open" })
	for file, want := range map[string]bool{"open.go": true, "listed.go": false, "unsaid.go": false, "none.go": false} {
		r, err := s.GetProbeSites(filtered(t), &debugv1.GetProbeSitesRequest{Service: "api", Version: "dev", File: file})
		if (err == nil && len(r.GetSites()) == 1) != want {
			t.Errorf("sites of %s for a filtered caller: %v, %v", file, r, err)
		}
		if err != nil && !strings.Contains(err.Error(), "no probe site in "+file) {
			t.Errorf("sites of %s: %v", file, err)
		}
		if r, err := s.GetProbeSites(t.Context(), &debugv1.GetProbeSitesRequest{Service: "api", Version: "dev", File: file}); (err == nil) != (file != "none.go") {
			t.Errorf("sites of %s for any other caller: %v, %v", file, r, err)
		}
	}
	// This build names its commit in 12 digits, as a Go pseudo-version does, and its table the whole of it.
	short := "v0.0.0-20261130093000-" + openRev[:12]
	sendLog(t, hs.URL, "api", short, "", "hello")
	if code, b := post(t, hs.URL+"/v1/sites", "application/json", fmt.Appendf(nil, `{"service":"api","version":%q,"revision":%q,"sites":[{"file":"acme/open.go","line":17,"func":"charge"}]}`, short, openRev), false); code >= 300 {
		t.Fatalf("sites: %d %s", code, b)
	}
	if r, err := s.GetProbeSites(filtered(t), &debugv1.GetProbeSitesRequest{Service: "api", Version: short, File: "open.go"}); err != nil || len(r.GetSites()) != 1 {
		t.Errorf("sites of a build of 12 digits for a filtered caller: %v, %v", r, err)
	}
	p, err := s.CreateProbe(t.Context(), &debugv1.CreateProbeRequest{Service: "listed", Version: "v1", File: "main.go", Line: 20, Kind: "snapshot"})
	if err != nil {
		t.Fatal(err)
	}
	id := p.GetProbe().GetId()
	if _, err := s.RemoveProbe(filtered(t), &debugv1.RemoveProbeRequest{Id: id}); status.Code(err) != codes.NotFound {
		t.Errorf("RemoveProbe of a withheld build's probe: %v", err)
	}
	person := metadata.NewIncomingContext(t.Context(), metadata.Pairs(protocol.MDFiltered, "1", protocol.MDOrigin, "http://localhost"))
	if _, err := s.ApproveProbe(person, &debugv1.ApproveProbeRequest{Id: id}); status.Code(err) != codes.NotFound {
		t.Errorf("ApproveProbe of a withheld build's probe: %v", err)
	}
	if r, err := s.ListProbes(t.Context(), &debugv1.ListProbesRequest{}); err != nil || len(r.GetProbes()) != 1 || r.GetProbes()[0].GetState() != "pending" {
		t.Errorf("the probe after both: %v, %v", r, err)
	}
	if p, err = s.CreateProbe(filtered(t), &debugv1.CreateProbeRequest{Service: "api", Version: "dev", File: "open.go", Line: 17, Kind: "snapshot"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RemoveProbe(filtered(t), &debugv1.RemoveProbeRequest{Id: p.GetProbe().GetId()}); err != nil {
		t.Errorf("RemoveProbe of an open build's probe: %v", err)
	}
}
