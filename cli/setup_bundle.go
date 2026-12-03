package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"

	"github.com/inorbithr/ahto/src/bundle"
	"github.com/inorbithr/ahto/src/perf"
)

// bundleOffer is the last step of ahto setup: offer the public crawl bundle, so a new
// install starts with a ready lake (atlas/rfc/0044). The download is `ahto bundle fetch`
// itself (bundle.Fetcher), with its trust rules: signed, hash-checked, verified, installed
// in one step. A nil bundleOffer leaves the step out.
type bundleOffer struct {
	// yes downloads without asking (--bundle). Without it the offer is made on a terminal
	// only and the answer defaults to no.
	yes bool
	// interactive says whether anyone can answer; ask puts the yes/no question and reads it.
	interactive bool
	ask         func(q string) bool
	// base, keys and dir are the fetch's --url and --key (setup: --bundle-url, --bundle-key) and --dir (the default dir
	// is lakedir.Bundles).
	base string
	keys []string
	dir  string
}

const bundlePrefix = "ahto"

// fetchHint is the line that says how to get the bundle later.
const fetchHint = "run `ahto bundle fetch` any time, or `ahto setup --bundle`"

// offerBundle runs the step. Every failure is reported here and returned; none stops the
// agent setup that ran before it.
func (s *agentSetup) offerBundle(ctx context.Context) error {
	o := s.bundle
	if o == nil {
		return nil
	}
	if s.dry {
		if o.yes {
			s.say("crawl bundle: would download it with ahto bundle fetch into %s", o.dir)
		} else {
			s.say("crawl bundle: would offer to download it with ahto bundle fetch (%s)", fetchHint)
		}
		return nil
	}
	if !o.yes && !o.interactive {
		// No one to ask: no download, no network read, and the default is no.
		s.say("crawl bundle: not downloaded, there is no terminal to ask on; %s", fetchHint)
		return nil
	}
	keys, err := bundleKeys(o.keys)
	if err != nil {
		if o.yes || !errors.Is(err, errNoBundleKey) {
			// An explicit download, or a key that does not parse, is an error to report.
			s.say("crawl bundle: not downloaded: %v", err)
			return err
		}
		// No key is compiled in yet, so an offer would end in a refusal; say how to pass one.
		s.say("crawl bundle: not offered, no trusted publisher key: pass --bundle-key ed25519:<base64> or set %s", envBundleKeys)
		return nil
	}
	f := &bundle.Fetcher{Base: o.base, Prefix: bundlePrefix, Trusted: keys, Dest: o.dir, Out: s.out}
	pre, err := f.Preview(ctx)
	if err != nil {
		s.say("crawl bundle: not downloaded: %v", err)
		return err
	}
	size := fmt.Sprintf("%s, %d files, %s (%d bytes)", noControl(pre.Manifest.Name), pre.Files, perf.ByteSize(uint64(max(pre.Bytes, 0))), pre.Bytes)
	s.say("crawl bundle: %s, signed and verified, goes into %s", size, o.dir)
	if !o.yes {
		q := "Download it now with ahto bundle fetch?"
		if _, err := os.Lstat(o.dir); err == nil {
			q = "Download it now with ahto bundle fetch? It replaces the lake there."
		}
		if !o.ask(q) {
			s.say("crawl bundle: skipped; %s", fetchHint)
			return nil
		}
	}
	// Install exactly what was shown: the fetch refuses if latest.json moved since.
	f.Pin = pre.Latest.ManifestSHA256
	res, err := f.Fetch(ctx)
	if err != nil {
		s.say("crawl bundle: not installed, nothing was changed: %v", err)
		return err
	}
	s.say("crawl bundle: installed %s (%d files, %d bytes) in %s; add it under lake.locations in the config to query it", noControl(res.Manifest.Name), res.Files, res.Bytes, res.Dest)
	return nil
}

// noControl drops control characters from text the publisher wrote, so a manifest name cannot
// move the cursor or draw over the question that follows it.
func noControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
