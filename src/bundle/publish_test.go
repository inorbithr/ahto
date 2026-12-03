package bundle

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/objstore"
	"github.com/inorbithr/ahto/src/objstore/objstoretest"
)

const (
	testAccess = objstoretest.Access
	testSecret = objstoretest.Secret
)

type rig struct {
	fs  *objstoretest.Fake
	srv *httptest.Server
	dir string
	m   Manifest
	pub ed25519.PublicKey
	pk  ed25519.PrivateKey
	out bytes.Buffer
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{fs: objstoretest.New(t), dir: t.TempDir()}
	r.srv = httptest.NewServer(r.fs)
	t.Cleanup(r.srv.Close)
	r.pub, r.pk, _ = ed25519.GenerateKey(rand.Reader)
	r.m = Manifest{Kind: KindManifest, V: V, Name: "demo"}
	for name, content := range map[string]string{"data/a.parquet": "aaaa", "data/b.parquet": "bbbbbb", "LAKE": "marker"} {
		p := filepath.Join(r.dir, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(content), 0o600)
		sum := sha256.Sum256([]byte(content))
		r.m.Files = append(r.m.Files, File{Path: name, Bytes: int64(len(content)), SHA256: hex.EncodeToString(sum[:])})
		r.m.BytesTotal += int64(len(content))
	}
	return r
}

func (r *rig) setFail(fn func(string) bool) { r.fs.SetFail(fn) }

func (r *rig) obj(k string) ([]byte, bool) { return r.fs.Obj(k) }

func (r *rig) keys() (all, puts []string) { return r.fs.Keys() }

func (r *rig) publisher() *Publisher {
	return &Publisher{
		Client: &objstore.Client{Endpoint: r.srv.URL, Bucket: "bkt", Region: "auto",
			Creds: objstore.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, Sleep: func(time.Duration) {}, Attempts: 1},
		Key: r.pk, Dir: r.dir, Prefix: "crawls", ID: "run1", Jobs: 3, Out: &r.out,
	}
}

func TestPublishOrderAndRerun(t *testing.T) {
	r := newRig(t)
	if _, err := r.publisher().Publish(context.Background(), r.m); err != nil {
		t.Fatal(err)
	}
	_, puts := r.keys()
	n := len(puts)
	if n != 3+3 {
		t.Fatalf("puts = %v", puts)
	}
	for i, k := range puts[:3] {
		if !strings.HasPrefix(k, "objects/") {
			t.Fatalf("put %d is %s, want an object first: %v", i, k, puts)
		}
	}
	if puts[3] != "crawls/run1/manifest.json" || puts[4] != "crawls/run1/manifest.sig" || puts[5] != "crawls/latest.json" {
		t.Fatalf("documents out of order: %v", puts[3:])
	}
	// The signed documents verify with the public key and not with another.
	body, _ := r.obj("crawls/run1/manifest.json")
	sig, _ := r.obj("crawls/run1/manifest.sig")
	if err := Verify([]ed25519.PublicKey{r.pub}, DomainManifest, body, sig); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyLatest([]ed25519.PublicKey{r.pub}, latestBytes(r)); err != nil {
		t.Fatal(err)
	}
	// Run again: every object is skipped, only the documents are written.
	r.fs.ResetPuts()
	res, err := r.publisher().Publish(context.Background(), r.m)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 3 || res.Uploaded != 0 {
		t.Fatalf("rerun result = %+v", res)
	}
	_, again := r.keys()
	for _, k := range again {
		if strings.HasPrefix(k, "objects/") {
			t.Fatalf("rerun uploaded %s", k)
		}
	}
}

func TestFailedObjectPublishesNoManifest(t *testing.T) {
	r := newRig(t)
	bad := ObjectKey(r.m.Files[1].SHA256)
	r.setFail(func(k string) bool { return k == bad })
	if _, err := r.publisher().Publish(context.Background(), r.m); err == nil {
		t.Fatal("want an error")
	}
	all, _ := r.keys()
	for _, k := range all {
		if !strings.HasPrefix(k, "objects/") {
			t.Fatalf("%s was published after an object failed", k)
		}
	}
	// Fixed: the resumed run finishes and skips what went up before.
	r.setFail(nil)
	if _, err := r.publisher().Publish(context.Background(), r.m); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.obj("crawls/latest.json"); !ok {
		t.Fatal("latest.json missing after the resumed run")
	}
}

func TestNoSecretInOutputOrErrors(t *testing.T) {
	r := newRig(t)
	r.setFail(func(string) bool { return true })
	_, err := r.publisher().Publish(context.Background(), r.m)
	if err == nil {
		t.Fatal("want an error")
	}
	r.setFail(nil)
	if _, err2 := r.publisher().Publish(context.Background(), r.m); err2 != nil {
		t.Fatal(err2)
	}
	for _, s := range []string{r.out.String(), err.Error()} {
		if strings.Contains(s, testSecret) || strings.Contains(s, testAccess) {
			t.Fatalf("a credential leaked: %q", s)
		}
	}
	// A wrong secret is a refused request whose message still has no credential.
	p := r.publisher()
	p.Client.Creds.SecretAccessKey = "wrong-secret-value"
	_, err = p.Publish(context.Background(), r.m)
	if err == nil || strings.Contains(err.Error(), "wrong-secret-value") || strings.Contains(err.Error(), testAccess) {
		t.Fatalf("error = %v", err)
	}
}

func TestDryRunSendsNothing(t *testing.T) {
	r := newRig(t)
	var b bytes.Buffer
	Describe(&b, r.m, "crawls", "run1")
	if all, puts := r.keys(); len(puts) != 0 || len(all) != 0 {
		t.Fatal("dry run wrote")
	}
	out := b.String()
	for _, want := range []string{"would put  crawls/latest.json  (last)", "crawls/run1/manifest.json", ObjectKey(r.m.Files[0].SHA256)} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
}

func TestSignVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	body := []byte(`{"a":1}`)
	sig, _ := Sign(priv, DomainManifest, body)
	trusted := []ed25519.PublicKey{pub}
	if err := Verify(trusted, DomainManifest, body, sig); err != nil {
		t.Fatal(err)
	}
	if Verify(trusted, DomainManifest, []byte(`{"a":2}`), sig) == nil {
		t.Fatal("tampered body verified")
	}
	if Verify([]ed25519.PublicKey{other}, DomainManifest, body, sig) == nil {
		t.Fatal("wrong key verified")
	}
	if Verify(trusted, DomainLatest, body, sig) == nil {
		t.Fatal("a manifest signature verified as a pointer")
	}
}

func latestBytes(r *rig) []byte { b, _ := r.obj("crawls/latest.json"); return b }

// A file above the part threshold goes up in parts and is skipped on a re-run.
func TestPublishLargeObjectInParts(t *testing.T) {
	r := newRig(t)
	big := make([]byte, 11<<20)
	_, _ = rand.Read(big)
	if err := os.WriteFile(filepath.Join(r.dir, "data/big.parquet"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(big)
	f := File{Path: "data/big.parquet", Bytes: int64(len(big)), SHA256: hex.EncodeToString(sum[:])}
	r.m.Files = append(r.m.Files, f)
	r.m.BytesTotal += f.Bytes
	p := r.publisher()
	p.Client.PartSize = 5 << 20
	if _, err := p.Publish(context.Background(), r.m); err != nil {
		t.Fatal(err)
	}
	got, ok := r.obj(ObjectKey(f.SHA256))
	if !ok || !bytes.Equal(got, big) {
		t.Fatal("the large object is missing or differs")
	}
	if sz := r.fs.PartSizes(ObjectKey(f.SHA256)); len(sz) != 3 {
		t.Fatalf("part sizes = %v", sz)
	}
	res, err := p.Publish(context.Background(), r.m)
	if err != nil || res.Uploaded != 0 || res.Skipped != 4 {
		t.Fatalf("rerun = %+v %v", res, err)
	}
}

func TestPublishSignsSessionToken(t *testing.T) {
	r := newRig(t)
	r.fs.RequireToken("tmp-session-token")
	p := r.publisher()
	p.Client.Creds.SessionToken = "tmp-session-token"
	if _, err := p.Publish(context.Background(), r.m); err != nil {
		t.Fatal(err)
	}
	if r.fs.Seen() < 6 {
		t.Errorf("only %d requests carried the session token", r.fs.Seen())
	}
	if _, ok := r.obj("crawls/latest.json"); !ok {
		t.Error("latest.json was not written")
	}
}

// The credentials expire mid-publish: the next request must be signed with fresh ones.
func TestPublishRenewsExpiredCredentials(t *testing.T) {
	r := newRig(t)
	var issued atomic.Int32
	cf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := issued.Add(1)
		_, _ = fmt.Fprintf(w, `{"success":true,"result":{"accessKeyId":%q,"secretAccessKey":%q,"sessionToken":"tok%d"}}`, testAccess, testSecret, n)
	}))
	defer cf.Close()
	var ticks atomic.Int64
	base := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	now := func() time.Time { return base.Add(time.Duration(ticks.Add(1)) * 10 * time.Minute) }
	src := &objstore.TempSource{Now: now, Request: objstore.TempRequest{APIBase: cf.URL, APIToken: "t", AccountID: "a",
		ParentAccessKeyID: "p", Bucket: "bkt", Prefixes: []string{"objects/", "crawls/"}, TTL: time.Hour}}
	if err := src.Start(); err != nil {
		t.Fatal(err)
	}
	p := r.publisher()
	p.Jobs = 1
	p.Client.Now = now
	p.Client.Source = src.Get
	if _, err := p.Publish(context.Background(), r.m); err != nil {
		t.Fatal(err)
	}
	if issued.Load() < 2 || len(r.fs.Tokens()) < 2 {
		t.Errorf("credentials issued %d times, the bucket saw tokens %v; want a fresh token after expiry", issued.Load(), r.fs.Tokens())
	}
}

// A refused renewal is named in the publish error, with the API's message and no secret.
func TestPublishNamesRenewalFailure(t *testing.T) {
	r := newRig(t)
	var issued atomic.Int32
	cf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if issued.Add(1) == 1 {
			_, _ = fmt.Fprintf(w, `{"success":true,"result":{"accessKeyId":%q,"secretAccessKey":%q,"sessionToken":"tok1"}}`, testAccess, testSecret)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"token revoked"}]}`))
	}))
	defer cf.Close()
	var ticks atomic.Int64
	base := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	now := func() time.Time { return base.Add(time.Duration(ticks.Add(1)) * 10 * time.Minute) }
	src := &objstore.TempSource{Now: now, Request: objstore.TempRequest{APIBase: cf.URL, APIToken: "api-secret", AccountID: "a",
		ParentAccessKeyID: "p", Bucket: "bkt", Prefixes: []string{"objects/", "crawls/"}, TTL: time.Hour}}
	if err := src.Start(); err != nil {
		t.Fatal(err)
	}
	// Once the renewal is refused the old credentials have expired, so the bucket refuses writes.
	r.fs.SetFail(func(string) bool { return issued.Load() >= 2 })
	p := r.publisher()
	p.Jobs = 1
	p.Client.Now = now
	p.Client.Source = src.Get
	_, err := p.Publish(context.Background(), r.m)
	if err == nil {
		t.Fatal("publish succeeded with a refused renewal")
	}
	err = src.Wrap(err)
	for _, want := range []string{"credential renewal failed", "403", "token revoked"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "api-secret") {
		t.Errorf("error holds the API token: %v", err)
	}
}

// Many requests across expiry cause one renewal, and a failing renewal is not retried
// before the backoff passes.
func TestTempSourceConcurrentGetRenewsOnce(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		var issued atomic.Int32
		cf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			n := issued.Add(1)
			if refuse && n > 1 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = fmt.Fprintf(w, `{"success":true,"result":{"accessKeyId":"i","secretAccessKey":"s","sessionToken":"tok%d"}}`, n)
		}))
		var off atomic.Int64
		base := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
		now := func() time.Time { return base.Add(time.Duration(off.Load())) }
		src := &objstore.TempSource{Now: now, Request: objstore.TempRequest{APIBase: cf.URL, APIToken: "t", AccountID: "a",
			ParentAccessKeyID: "p", Bucket: "bkt", Prefixes: []string{"objects/"}, TTL: time.Hour}}
		if err := src.Start(); err != nil {
			t.Fatal(err)
		}
		off.Store(int64(58 * time.Minute)) // inside the 5 minute margin
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 5; j++ {
					src.Get()
				}
			}()
		}
		wg.Wait()
		if got := issued.Load(); got != 2 {
			t.Errorf("refuse=%v: %d exchanges, want 2 (the first and one renewal)", refuse, got)
		}
		if refuse && src.Err() == nil {
			t.Error("a refused renewal left no error")
		}
		cf.Close()
	}
}
