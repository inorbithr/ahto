package source

import (
	"testing"

	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/query"
)

// The forge profile comes from noreply addresses, the login GitHub linked the email to
// (author_logins) and bot names, never from a name; the noreply login comes first.
func TestProfileOf(t *testing.T) {
	t.Parallel()
	gh := func(login, url string, bot bool) *sourcev1.Profile {
		return &sourcev1.Profile{Forge: "github", Login: login, Url: url, Bot: bot}
	}
	for _, c := range []struct {
		name, email string
		want        *sourcev1.Profile
	}{
		{"Octo Cat", "123+octo@users.noreply.github.com", gh("octo", "https://github.com/octo", false)},
		{"Octo Cat", "octo@users.noreply.github.com", gh("octo", "https://github.com/octo", false)},
		{"Octo Cat", " 123+OctO@Users.Noreply.GitHub.com ", gh("octo", "https://github.com/octo", false)},
		{"dependabot[bot]", "49699333+dependabot[bot]@users.noreply.github.com", gh("dependabot[bot]", "https://github.com/apps/dependabot", true)},
		{"Jane", "12-jane@users.noreply.gitlab.com", &sourcev1.Profile{Forge: "gitlab", Login: "jane", Url: "https://gitlab.com/jane"}},
		{"Jane", "jane@users.noreply.gitlab.com", nil},             // GitLab always puts the ID first
		{"Jane", "12-@users.noreply.gitlab.com", nil},              // no login
		{"Bad", "1+a/b@users.noreply.github.com", nil},             // not a login
		{"bors", "bors@example.com", &sourcev1.Profile{Bot: true}}, // a known bot by name only
		{"github-actions[bot]", "41898282@example.com", &sourcev1.Profile{Bot: true}},
		{"Renovate[Bot]", "", &sourcev1.Profile{Bot: true}},
		{"octo", "octo@github.com", nil}, // never guessed from a name or a normal address
		{"", "", nil},
	} {
		if got := profileOf(c.name, c.email, query.Account{}); !proto.Equal(got, c.want) {
			t.Errorf("profileOf(%q, %q) = %v, want %v", c.name, c.email, got, c.want)
		}
	}
	for _, c := range []struct {
		name, email string
		acct        query.Account
		want        *sourcev1.Profile
	}{
		{"Niko", "niko@example.org", query.Account{Login: "nikomatsakis"}, gh("nikomatsakis", "https://github.com/nikomatsakis", false)},
		{"Octo Cat", "123+octo@users.noreply.github.com", query.Account{Login: "other"}, gh("octo", "https://github.com/octo", false)},
		{"Old Hand", "old@example.org", query.Account{Unlinked: true}, &sourcev1.Profile{Unlinked: true}},
		{"Octo Cat", "octo@users.noreply.github.com", query.Account{Unlinked: true}, gh("octo", "https://github.com/octo", false)},
		{"Robot", "ci@example.org", query.Account{Login: "some[bot]"}, gh("some[bot]", "https://github.com/some[bot]", true)},
	} {
		if got := profileOf(c.name, c.email, c.acct); !proto.Equal(got, c.want) {
			t.Errorf("profileOf(%q, %q, %+v) = %v, want %v", c.name, c.email, c.acct, got, c.want)
		}
	}
}
