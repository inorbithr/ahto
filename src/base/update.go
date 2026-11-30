package base

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/forge"
	basev1 "github.com/inorbithr/ahto/src/pb/ahto/base/v1"
	"github.com/inorbithr/ahto/src/upgrade"
)

// UpdateAPI is the GitHub API of the ahto repository, where CheckUpdate looks.
const UpdateAPI = "https://api.github.com/repos/inorbithr/ahto"

// How long CheckUpdate answers from its last look: an answer for an hour, an error for
// five minutes. GitHub allows 60 unauthenticated requests an hour.
const (
	updateTTL      = time.Hour
	updateErrorTTL = 5 * time.Minute
	updateTimeout  = 10 * time.Second
)

// updateInstall is how a build from source is updated (README, Install).
const updateInstall = "git pull && mise run build"

// commitPattern finds the commit in a version: `git describe` output (b937550,
// v0.1.0-3-gb937550, either with -dirty) or a Go pseudo-version.
var commitPattern = regexp.MustCompile(`(?:^|-g|-\d{14}-)([0-9a-f]{7,40})$`)

// CheckUpdate says whether a newer ahto exists: for a release build the newest GitHub
// release, for a build from source the default branch on GitHub.
// Public mode refuses it: any visitor could make the server call GitHub, and the answer
// is about the server's build, which is not the visitor's to update.
func (s *Service) CheckUpdate(ctx context.Context, req *basev1.CheckUpdateRequest) (*basev1.CheckUpdateResponse, error) {
	if s.Public {
		return nil, status.Error(codes.PermissionDenied, "public mode does not check for updates")
	}
	s.update.Lock()
	defer s.update.Unlock()
	now := s.clock()
	if last := s.update.last; last != nil && !req.GetRefresh() && now.Before(s.update.until) {
		return last, nil
	}
	out := s.checkUpdate(ctx, now)
	ttl := updateTTL
	if out.GetError() != "" {
		ttl = updateErrorTTL
	}
	s.update.last, s.update.until = out, now.Add(ttl)
	return out, nil
}

func (s *Service) checkUpdate(ctx context.Context, now time.Time) *basev1.CheckUpdateResponse {
	out := &basev1.CheckUpdateResponse{Current: s.Version, Install: updateInstall, CheckedTime: now.UTC().Format(time.RFC3339)}
	if upgrade.IsRelease(s.Version) {
		return s.checkRelease(ctx, out)
	}
	var head struct {
		SHA    string `json:"sha"`
		Commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := s.github(ctx, "/commits/HEAD", &head); err != nil {
		out.Error = err.Error()
		if errors.Is(err, forge.ErrNotFound) {
			// GitHub answers 404, not 403, for a private repository asked without a token.
			out.Error = "GitHub does not show the repository to anyone signed out (it is private or not there), so there is nothing to compare with"
		}
		return out
	}
	if len(head.SHA) < 12 {
		out.Error = fmt.Sprintf("GitHub answered a commit id %q", head.SHA)
		return out
	}
	out.Latest, out.LatestTime = head.SHA[:12], head.Commit.Committer.Date.UTC().Format(time.RFC3339)
	running := runningCommit(s.Version)
	if running == "" {
		out.Error = "this build does not say which commit it was made from"
		return out
	}
	if strings.HasPrefix(head.SHA, running) {
		out.Known = true
		return out
	}
	var cmp struct {
		Status string `json:"status"`
	}
	if err := s.github(ctx, "/compare/"+url.PathEscape(running)+"..."+url.PathEscape(head.SHA), &cmp); err != nil {
		if errors.Is(err, forge.ErrNotFound) {
			out.Error = fmt.Sprintf("GitHub does not have commit %s, which this build was made from", running)
		} else {
			out.Error = err.Error()
		}
		return out
	}
	out.Known = true
	// ahead: the branch has commits the build has not; diverged: both have their own.
	out.UpdateAvailable = cmp.Status == "ahead" || cmp.Status == "diverged"
	return out
}

// checkRelease compares a release build with the newest release; `ahto upgrade` installs it.
func (s *Service) checkRelease(ctx context.Context, out *basev1.CheckUpdateResponse) *basev1.CheckUpdateResponse {
	out.Install = "ahto upgrade"
	client := s.HTTP
	if client == nil {
		client = &http.Client{Timeout: updateTimeout}
	}
	rel, err := upgrade.Client{HTTP: client, API: s.UpdateAPI}.Latest(ctx)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Latest, out.LatestTime, out.Known = rel.Tag, rel.Time.Format(time.RFC3339), true
	out.UpdateAvailable = upgrade.Newer(s.Version, rel.Tag)
	return out
}

// github GETs path under the update API into v (forge.GetJSON, no token).
func (s *Service) github(ctx context.Context, path string, v any) error {
	api := s.UpdateAPI
	if api == "" {
		api = UpdateAPI
	}
	client := s.HTTP
	if client == nil {
		client = &http.Client{Timeout: updateTimeout}
	}
	_, err := forge.GetJSON(ctx, client, api+path, "", v)
	return err
}

// runningCommit is the commit the running build was made from: from its version, else
// from the build's VCS stamp; empty when neither says.
func runningCommit(version string) string {
	if m := commitPattern.FindStringSubmatch(strings.TrimSuffix(version, "-dirty")); m != nil {
		return m[1]
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, kv := range bi.Settings {
			if kv.Key == "vcs.revision" && len(kv.Value) >= 12 {
				return kv.Value[:12]
			}
		}
	}
	return ""
}
