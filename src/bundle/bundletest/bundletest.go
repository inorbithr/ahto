// Package bundletest publishes a small real crawled lake as a signed bundle to the shared
// fake bucket and serves it over plain HTTP on 127.0.0.1, for tests of the readers of a
// bundle (ahto bundle fetch, ahto setup) that live outside package bundle.
package bundletest

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/bundle"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/objstore"
	"github.com/inorbithr/ahto/src/objstore/objstoretest"
)

// Bundle is a published bundle and the server that reads it.
type Bundle struct {
	// URL is the public base URL; Prefix is the bundle's prefix under it.
	URL, Prefix string
	// Public is the key the bundle is signed with; Other is a key that did not sign it.
	Public, Other ed25519.PublicKey
	Manifest      bundle.Manifest
	// Gets counts the requests the server answered.
	Gets func() int
	// Move publishes a second bundle, named "moved", so latest.json points at a different
	// manifest than the one a reader may already have seen.
	Move func()
}

// Publish crawls a three-commit repository into a lake, publishes it under prefix with the
// real Publisher into the fake bucket, and serves the bucket's objects over HTTP.
func Publish(t *testing.T, prefix string) *Bundle {
	t.Helper()
	gittest.RequireGit(t)
	src := gittest.Init(t)
	gittest.Commit(t, src, "README.md", "hello\nworld", "first")
	gittest.Commit(t, src, "sub/a.txt", "a\n", "second")
	gittest.Commit(t, src, "sub/b.txt", "b\n", "third")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	in, err := crawl.ResolveInputs(s, []string{src})
	if err == nil {
		_, err = crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
	}
	_ = l.Close()
	if err != nil {
		t.Fatal(err)
	}
	if l, err = lake.Open(t.Context(), s, lake.Read); err != nil {
		t.Fatal(err)
	}
	m, err := bundle.Build(l.Dir(), l.Current(), bundle.Meta{Name: "demo", AhtoVersion: "test", CrawledAt: time.Now()})
	_ = l.Close()
	if err != nil {
		t.Fatal(err)
	}

	fake := objstoretest.New(t)
	api := httptest.NewServer(fake)
	t.Cleanup(api.Close)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	p := &bundle.Publisher{
		Client: &objstore.Client{Endpoint: api.URL, Bucket: "bkt", Region: "auto", Creds: objstoretest.Creds(), Sleep: func(time.Duration) {}, Attempts: 1},
		Key:    priv, Dir: s.Dir, Prefix: prefix, ID: "run1", Jobs: 3,
	}
	if _, err := p.Publish(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	var gets atomic.Int32
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gets.Add(1)
		body, ok := fake.Obj(strings.TrimPrefix(r.URL.Path, "/"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body) //nolint:gosec // test fixture serving stored bytes verbatim
	}))
	t.Cleanup(public.Close)
	move := func() {
		m2 := m
		m2.Name = "moved"
		p.ID = "run2"
		if _, err := p.Publish(t.Context(), m2); err != nil {
			t.Fatal(err)
		}
	}
	return &Bundle{Move: move, URL: public.URL, Prefix: prefix, Public: pub, Other: other, Manifest: m, Gets: func() int { return int(gets.Load()) }}
}
