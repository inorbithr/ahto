package source

import (
	"slices"
	"strings"

	sourcev1 "github.com/inorbithr/ahto/src/pb/ahto/source/v1"
)

// The forges whose noreply addresses name the account (ahto-ui, 2026-11-25).
var forges = []struct{ host, forge, url, sep string }{
	// ID+login@users.noreply.github.com, or login@ for accounts made before July 2017.
	{"users.noreply.github.com", "github", "https://github.com/", "+"},
	// ID-login@users.noreply.gitlab.com.
	{"users.noreply.gitlab.com", "gitlab", "https://gitlab.com/", "-"},
}

// bots are the bot accounts and names whose login or name has no "[bot]" suffix.
var bots = []string{"bors", "dependabot", "github-actions"}

// profileOf is the forge account behind an author: the login a GitHub or GitLab noreply
// address names, and whether the author is a bot (a login or name that ends in "[bot]" or
// is a known bot). nil when neither is known: a login is never guessed from a name, and the
// address itself never leaves the gateway.
func profileOf(name, email string) *sourcev1.Profile {
	out := &sourcev1.Profile{}
	local, host, ok := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	for _, f := range forges {
		if !ok || host != f.host {
			continue
		}
		login := local
		if id, rest, cut := strings.Cut(local, f.sep); cut && digits(id) {
			login = rest
		} else if f.forge == "gitlab" {
			login = "" // GitLab always puts the ID first
		}
		if login != "" && !strings.ContainsAny(login, "/?#+ ") {
			out.Forge, out.Login, out.Url = f.forge, login, f.url+login
			if app, bot := strings.CutSuffix(login, "[bot]"); bot && f.forge == "github" {
				out.Url = f.url + "apps/" + app // a GitHub App's page
			}
		}
	}
	out.Bot = isBot(out.Login) || isBot(strings.ToLower(strings.TrimSpace(name)))
	if out.Login == "" && !out.Bot {
		return nil
	}
	return out
}

// isBot reports whether a lowercase login or name is a bot's.
func isBot(s string) bool {
	return strings.HasSuffix(s, "[bot]") || (s != "" && slices.Contains(bots, strings.TrimSuffix(s, "[bot]")))
}

// digits reports whether s is one or more ASCII digits.
func digits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
