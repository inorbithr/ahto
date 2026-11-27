package p2p

import (
	"crypto/ed25519"
	"crypto/rand"
	"github.com/0x19/ahto/src/p2p/p2ptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// v2File builds a v2 log file of about n entries, four to a person (person, admit,
// credential, grant) and a revoke of every tenth node, signed by the CA. It appends through
// take, not Add, so building does not publish a snapshot per entry.
func v2File(tb testing.TB, n int) (path string, probe peer.ID) {
	tb.Helper()
	_, ca, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		tb.Fatal(err)
	}
	caKey, _ := KeyV2(ca)
	l := NewLogV2("acme", nil, testMethods)
	now := uint64(time.Now().Unix())
	put := func(d Draft) []byte {
		d.Time = now
		raw, err := l.dom.seal(ca, uint64(len(l.raws)), l.head, d)
		if err != nil {
			tb.Fatal(err)
		}
		e, _ := ParseV2(raw)
		if err := l.take(e, hash256(raw)); err != nil {
			tb.Fatal(err)
		}
		return raw
	}
	_, gpub := p2ptest.Guardians(4)
	put(Draft{Kind: KindGenesis, Arg: 3, F: [][]byte{caKey, gpub}})
	for i := 0; len(l.raws) < n; i++ {
		id := randomID(tb)
		who := []byte{byte(i), byte(i >> 8), byte(i >> 16), 'p'}
		put(Draft{Kind: KindPerson, F: [][]byte{who, []byte("person")}})
		adm := put(Draft{Kind: KindAdmit, F: [][]byte{[]byte(id), []byte("node"), who}})
		put(Draft{Kind: KindCredential, F: [][]byte{who, append([]byte{KeyEd25519}, gpub[:keySize]...), nil, nil}})
		put(Draft{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{who, nil}})
		if i%10 == 9 {
			put(Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(id), hashOf(adm)}})
		} else {
			probe = id
		}
	}
	path = filepath.Join(tb.TempDir(), "log.v2")
	if err := l.Save(path); err != nil {
		tb.Fatal(err)
	}
	return path, probe
}

func hash256(b []byte) [32]byte { return [32]byte(hashOf(b)) }

var (
	v2Once  sync.Map // size -> *fixtureV2
	v2Mutex sync.Mutex
)

type fixtureV2 struct {
	path  string
	probe peer.ID
}

func cachedV2(b *testing.B, n int) *fixtureV2 {
	v2Mutex.Lock()
	defer v2Mutex.Unlock()
	if f, ok := v2Once.Load(n); ok {
		return f.(*fixtureV2)
	}
	dir, err := os.MkdirTemp("", "logv2-bench")
	if err != nil {
		b.Fatal(err)
	}
	p, probe := v2File(b, n)
	final := filepath.Join(dir, "log.v2")
	if err := os.Rename(p, final); err != nil {
		data, _ := os.ReadFile(p)
		if err := os.WriteFile(final, data, 0o600); err != nil {
			b.Fatal(err)
		}
	}
	f := &fixtureV2{final, probe}
	v2Once.Store(n, f)
	return f
}

func BenchmarkParseVerifyV2(b *testing.B) {
	f := newV2(b)
	raw := f.add(b, f.ca, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	dom := newDomainV2("acme")
	b.ReportAllocs()
	for b.Loop() {
		e, err := ParseV2(raw)
		if err != nil || dom.verify(e) != nil {
			b.Fatal("bad")
		}
	}
}

func BenchmarkAuthorizeV2(b *testing.B) {
	path, probe := v2File(b, 1000)
	l, err := LoadLogV2(path, "acme", nil, testMethods)
	if err != nil {
		b.Fatal(err)
	}
	s := l.Snapshot()
	if !s.Authorize(probe, "read") {
		b.Fatal("the probe is denied")
	}
	b.ReportAllocs()
	for b.Loop() {
		s.Authorize(probe, "read")
	}
}

// benchLoadV2 loads a v2 file. Most of the speed-up over v1 at the default -cpu comes from
// verifying signatures in parallel, not from the format: at -cpu 1, 10k entries take about
// 283 ms against 332 ms for v1. The format's own gain is memory, about ten times less.
func benchLoadV2(b *testing.B, n int) {
	f := cachedV2(b, n)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := LoadLogV2(f.path, "acme", nil, testMethods); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLoadV2_10k(b *testing.B)  { benchLoadV2(b, 10_000) }
func BenchmarkLoadV2_100k(b *testing.B) { benchLoadV2(b, 100_000) }

// The v1 JSON log: the same count of entries, every one an admit, since v1 has no person
// or credential kinds.
func v1File(b *testing.B, n int) string {
	key, _, err := LoadKey(filepath.Join(b.TempDir(), "ca.key"), true)
	if err != nil {
		b.Fatal(err)
	}
	ca, _ := PublicCA(key)
	l := NewLog("acme", nil)
	if _, err := l.Add(key, Entry{Action: ActGenesis, Key: ca}); err != nil {
		b.Fatal(err)
	}
	for i := 1; i < n; i++ {
		if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: randomID(b).String(), Name: "node"}); err != nil {
			b.Fatal(err)
		}
	}
	p := filepath.Join(b.TempDir(), "log.v1")
	if err := l.Save(p); err != nil {
		b.Fatal(err)
	}
	return p
}

func benchLoadV1(b *testing.B, n int) {
	p := v1File(b, n)
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := LoadLog(p, "acme", nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLoadV1_10k(b *testing.B)  { benchLoadV1(b, 10_000) }
func BenchmarkLoadV1_100k(b *testing.B) { benchLoadV1(b, 100_000) }
