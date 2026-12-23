package invite

import (
	"errors"
	"net/url"
	"slices"
	"strings"
)

// The invite link an admin's app hands out (atlas/rfc/0034, "Update 2026-12-22"):
// <base>#v=1&i=<invite>&f=<fingerprint>&n=<network>, each value percent-encoded and after
// `#`. It is as secret as the invite, so no error here quotes any part of what was given.

// linkBases are the bases a link may have, exactly: nothing before the `#` differs.
var linkBases = []string{"ahto://join", "https://ahto.dev/join"}

// Given is what a join was given, the link taken apart when it was one.
type Given struct {
	Invite, Fingerprint string
	// Link says the invite came out of a link; LinkFingerprint that the link carried one.
	Link, LinkFingerprint bool
}

// FingerprintKey is a fingerprint as it is compared: no whitespace, lower case.
func FingerprintKey(f string) string {
	return strings.ToLower(strings.Join(strings.Fields(f), ""))
}

// ReadLink takes the invite and the fingerprint out of text when it is an invite link.
// Anything without `:`, `#` and `?` (a bare invite never has one) is returned as given.
// fingerprint is the one given apart from the link; when the link carries one too, they
// must be the same. Only v, i, f and n may be in a link; n is a name for people and is not
// read: the network is the one the invite itself names.
func ReadLink(text, fingerprint string) (Given, error) {
	t := strings.TrimSpace(text)
	if !strings.ContainsAny(t, ":#?") {
		return Given{Invite: text, Fingerprint: fingerprint}, nil
	}
	base, fragment, ok := strings.Cut(t, "#")
	if !ok || !slices.Contains(linkBases, base) {
		return Given{}, errors.New("p2p: not an invite link ahto reads: a link starts with " + strings.Join(linkBases, "# or ") +
			"# and has no query; or give the invite alone")
	}
	values := map[string]string{}
	unknown := false
	for _, part := range strings.Split(fragment, "&") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return Given{}, errors.New("p2p: the invite link does not read: a part of it has no `=`; copy the whole link and put it in quotes")
		}
		if k != "v" && k != "i" && k != "f" && k != "n" {
			unknown = true
			continue
		}
		if _, twice := values[k]; twice {
			return Given{}, errors.New("p2p: the invite link does not read: it holds `" + k + "=` twice")
		}
		d, err := url.PathUnescape(v)
		if err != nil {
			return Given{}, errors.New("p2p: the invite link does not read: `" + k + "=` is not percent-encoded right")
		}
		values[k] = d
	}
	// The version first: a later one may add keys.
	if values["v"] != "1" {
		return Given{}, errors.New("p2p: the invite link's version (v=) is missing or not 1, the one this ahto reads; " +
			"copy the whole link in quotes, update ahto, or give the invite alone with its fingerprint")
	}
	if unknown {
		return Given{}, errors.New("p2p: the invite link holds a part other than v, i, f and n")
	}
	g := Given{Invite: values["i"], Fingerprint: fingerprint, Link: true}
	if g.Invite == "" {
		return Given{}, errors.New("p2p: the invite link holds no invite (i=); copy the whole link and put it in quotes")
	}
	f, has := values["f"]
	if !has {
		return g, nil
	}
	f = FingerprintKey(f)
	if f == "" || strings.Trim(f, "0123456789abcdef") != "" {
		return Given{}, errors.New("p2p: the invite link's fingerprint (f=) is not hex; ask the admin for a new link")
	}
	if apart := FingerprintKey(fingerprint); apart != "" && apart != f {
		return Given{}, errors.New("p2p: the invite link's fingerprint and the one given apart from it differ; do not join, and check with the admin")
	}
	g.Fingerprint, g.LinkFingerprint = f, true
	return g, nil
}
