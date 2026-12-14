package p2p

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// v2File builds a v2 log file of about n entries, four to a person (person, admit,
// credential, grant) and a revoke of every tenth node, signed by the CA. It appends through
// take, not Add, so building does not publish a snapshot per entry.
func v2File(tb testing.TB, n int) *fixtureV2 {
	tb.Helper()
	_, ca, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		tb.Fatal(err)
	}
	caKey, _ := KeyV2(ca)
	var probe peer.ID
	l := NewLogV2("acme", nil)
	now := uint64(time.Now().Unix())
	put := func(d Draft) []byte {
		d.Time = now
		raw, err := l.dom.seal(ca, uint64(len(l.raws())), l.head, d)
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
	for i := 0; len(l.raws()) < n; i++ {
		id := randomID(tb)
		who := []byte{byte(i), byte(i >> 8), byte(i >> 16), 'p'}
		put(Draft{Kind: KindPerson, F: [][]byte{who, []byte("person")}})
		adm := put(Draft{Kind: KindAdmit, F: [][]byte{[]byte(id), []byte("node"), who}})
		put(Draft{Kind: KindCredential, F: [][]byte{who, append([]byte{KeyEd25519}, ed25519.NewKeyFromSeed(hashOf(who)).Public().(ed25519.PublicKey)...), nil, nil}})
		put(Draft{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{who, nil}})
		if i%10 == 9 {
			put(Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(id), hashOf(adm)}})
		} else {
			probe = id
		}
	}
	path := filepath.Join(tb.TempDir(), "log.v2")
	if err := l.Save(path); err != nil {
		tb.Fatal(err)
	}
	return &fixtureV2{path, probe, ca}
}

func hash256(b []byte) [32]byte { return [32]byte(hashOf(b)) }

var (
	v2Once  sync.Map // size -> *fixtureV2
	v2Mutex sync.Mutex
)

type fixtureV2 struct {
	path  string
	probe peer.ID
	ca    ed25519.PrivateKey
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
	f := v2File(b, n)
	final := filepath.Join(dir, "log.v2")
	if err := os.Rename(f.path, final); err != nil {
		data, _ := os.ReadFile(f.path)
		if err := os.WriteFile(final, data, 0o600); err != nil {
			b.Fatal(err)
		}
	}
	f.path = final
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

// BenchmarkParseVerifyMLDSA is the cost of an entry an ML-DSA-65 admin signs.
func BenchmarkParseVerifyMLDSA(b *testing.B) {
	f := newV2(b)
	pq := mldsaKey(b)
	key, _ := KeyV2(pq)
	f.add(b, f.admin, Draft{Kind: KindMinReader, Arg: mldsaReader})
	f.add(b, f.ca, Draft{Kind: KindDelegate, F: [][]byte{key}})
	raw := f.add(b, pq, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	dom := newDomainV2("acme")
	b.ReportAllocs()
	for b.Loop() {
		e, err := ParseV2(raw)
		if err != nil || dom.verify(e) != nil {
			b.Fatal("bad")
		}
	}
}

func benchAuthorizeV2(b *testing.B, n int) {
	f := cachedV2(b, n)
	l, err := LoadLogV2(f.path, "acme", nil)
	if err != nil {
		b.Fatal(err)
	}
	s := l.Snapshot()
	if !s.Authorize(f.probe, "read") {
		b.Fatal("the probe is denied")
	}
	b.ReportAllocs()
	for b.Loop() {
		s.Authorize(f.probe, "read")
	}
}

func BenchmarkAuthorizeV2(b *testing.B)      { benchAuthorizeV2(b, 1000) }
func BenchmarkAuthorizeV2_100k(b *testing.B) { benchAuthorizeV2(b, 100_000) }

// BenchmarkAppendV2_100k appends one entry to a log of 100,000, as the authority's FSM
// applies one committed command. The entries are sealed before the clock runs.
func BenchmarkAppendV2_100k(b *testing.B) {
	f := cachedV2(b, 100_000)
	var l *LogV2
	var raws [][]byte
	refill := func() {
		var err error
		if l, err = LoadLogV2(f.path, "acme", nil); err != nil {
			b.Fatal(err)
		}
		raws = raws[:0]
		head, at := l.head, uint64(len(l.raws()))
		for i := range 256 {
			who := []byte{byte(i), byte(i >> 8), 'b'}
			raw, err := l.dom.seal(f.ca, at, head, Draft{Kind: KindPerson, Time: l.st.time, F: [][]byte{who, []byte("person")}})
			if err != nil {
				b.Fatal(err)
			}
			raws, head, at = append(raws, raw), hash256(raw), at+1
		}
	}
	refill()
	b.ReportAllocs()
	next := 0
	for b.Loop() {
		if next == len(raws) {
			b.StopTimer()
			refill()
			next = 0
			b.StartTimer()
		}
		if ok, err := l.Append(raws[next]); !ok || err != nil {
			b.Fatal(ok, err)
		}
		next++
	}
}

// BenchmarkEncodeV2_100k is the authority's FSM snapshot of a log of 100,000 entries.
func BenchmarkEncodeV2_100k(b *testing.B) {
	l, err := LoadLogV2(cachedV2(b, 100_000).path, "acme", nil)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = l.Encode()
	}
}

// benchLoadV2 loads a v2 file. Most of the speed-up over v1 at the default -cpu comes from
// verifying signatures in parallel, not from the format: at -cpu 1, 10k entries take about
// 283 ms against 332 ms for v1. The format's own gain is memory, about ten times less.
func benchLoadV2(b *testing.B, n int) {
	f := cachedV2(b, n)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := LoadLogV2(f.path, "acme", nil); err != nil {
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
		if _, err := LoadLog(p, "acme", nil, ""); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLoadV1_10k(b *testing.B)  { benchLoadV1(b, 10_000) }
func BenchmarkLoadV1_100k(b *testing.B) { benchLoadV1(b, 100_000) }

// benchRestoreV2 is a node's restart from its own snapshot of n entries: with trust=full
// every signature is checked again, with trust=marked the node's verified marker covers the
// whole log (RFC 0014). Compare the two with benchstat -col /trust.
func benchRestoreV2(b *testing.B, n int) {
	l, err := LoadLogV2(cachedV2(b, n).path, "acme", nil)
	if err != nil {
		b.Fatal(err)
	}
	snap, t, cp, _ := l.EncodeAll()
	b.Run("encode-state", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _, _, _ = l.EncodeAll()
		}
		b.ReportMetric(float64(len(cp.Raw)), "checkpoint-B")
	})
	for _, mode := range []string{"full", "marked", "checkpoint"} {
		for _, store := range []string{"mem", "file"} {
			marked := mode != "full"
			b.Run("trust="+mode+"/store="+store, func(b *testing.B) {
				restore := func(snap []byte) *LogV2 {
					r := NewLogV2("acme", nil)
					if store == "file" {
						if err := r.Spill(filepath.Join(b.TempDir(), "entries")); err != nil {
							b.Fatal(err)
						}
						b.Cleanup(func() { _ = r.Close() })
					}
					if marked {
						r.TrustNext(&t)
					}
					if mode == "checkpoint" {
						r.CheckpointNext(&cp)
					}
					if err := r.Restore(snap); err != nil {
						b.Fatal(err)
					}
					return r
				}
				b.ReportAllocs()
				for b.Loop() {
					restore(snap)
				}
				// retained-B is the heap the restored log keeps after a GC: what a node holds
				// for its membership, beside the allocations the restore made on the way. The
				// log keeps its entries as slices of the snapshot it was restored from, so the
				// restore reads a copy made inside the measurement, as a node reads its own.
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				r := restore(bytes.Clone(snap))
				runtime.GC()
				runtime.ReadMemStats(&after)
				b.ReportMetric(float64(int64(after.HeapAlloc)-int64(before.HeapAlloc)), "retained-B")
				runtime.KeepAlive(r)
			})
		}
	}
}

func BenchmarkRestoreV2_10k(b *testing.B)  { benchRestoreV2(b, 10_000) }
func BenchmarkRestoreV2_100k(b *testing.B) { benchRestoreV2(b, 100_000) }

// BenchmarkApplyApproveV2 is the apply of one approval (atlas/rfc/0050 step 2) on a state
// with a holder set and an open action: the accepted one, whose cost is the signature check,
// and one refused before it, for a key that is no holder, which is what a flood of refused
// entries costs. The state is reset each round, so only apply is measured.
func BenchmarkApplyApproveV2(b *testing.B) {
	f := newCosign(b)
	if err := f.setHolders(); err != nil {
		b.Fatal(err)
	}
	id, err := f.request("req", "op")
	if err != nil {
		b.Fatal(err)
	}
	pl := f.action(b, id).Payload()
	entry := func(who string) EntryV2 {
		sig, err := SignDomain(f.keys[who], domainApprove, pl)
		if err != nil {
			b.Fatal(err)
		}
		raw, err := f.log.dom.seal(f.admin, 0, [32]byte{}, Draft{Kind: KindApprove, Time: f.log.st.time, F: [][]byte{id[:], f.tagged[who], sig}})
		if err != nil {
			b.Fatal(err)
		}
		e, err := ParseV2(raw)
		if err != nil {
			b.Fatal(err)
		}
		return e
	}
	for name, who := range map[string]string{"accepted_ed25519": "h1", "accepted_p256": "h2", "refused_nonholder": "out"} {
		e := entry(who)
		b.Run(name, func(b *testing.B) {
			st, saved := f.log.st, f.log.st.actions
			b.ReportAllocs()
			for b.Loop() {
				st.actions = saved
				if err := st.approveAction(e); (err == nil) != (who != "out") {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkApplyActionV2 is the cost of apply for a KindAction entry (the hot path openAction):
// an accepted request, whose cost is the requester's signature check, and a refused one with
// a wrong signature. The state is reset each round, so only apply is measured.
func BenchmarkApplyActionV2(b *testing.B) {
	f := newCosign(b)
	if err := f.setHolders(); err != nil {
		b.Fatal(err)
	}
	entry := func(who string, bad bool) (EntryV2, [32]byte) {
		d := f.requestDraft(b, who, "acme", "op", f.exp)
		if bad {
			d.F[3] = make([]byte, len(d.F[3]))
		}
		d.Time = f.log.st.time
		raw, err := f.log.dom.seal(f.admin, 0, [32]byte{}, d)
		if err != nil {
			b.Fatal(err)
		}
		e, err := ParseV2(raw)
		if err != nil {
			b.Fatal(err)
		}
		return e, sha256.Sum256(raw)
	}
	for name, c := range map[string]struct {
		who string
		bad bool
	}{"accepted_ed25519": {"req", false}, "accepted_p256": {"h2", false}, "refused_signature": {"req", true}} {
		e, h := entry(c.who, c.bad)
		b.Run(name, func(b *testing.B) {
			st, saved, used := f.log.st, f.log.st.actions, f.log.st.used
			b.ReportAllocs()
			for b.Loop() {
				st.actions, st.used = saved, used
				if err := st.openAction(e, h); (err == nil) == c.bad {
					b.Fatal(err)
				}
			}
		})
	}
}
