package p2p

import (
	"crypto/ecdsa"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"
)

var updateAskGolden = flag.Bool("update-ask-golden", false, "rewrite testdata/ask-record.v1.json with a fresh signature")

const (
	askHeadA  = "0123456789abcdef0123456789abcdef01234567"
	askHeadB  = "fedcba9876543210fedcba9876543210fedcba98"
	askSigned = `{"ask":"apr_example01","expires_at":1797422460000,"head":"` + askHeadA + `","nonce":"AAECAwQFBgcICQoLDA0ODw","option":"Merge #1850","pr":1850,"repo":"inorbithr/ahto","signed_at":1797422400000,"v":1}`
)

var askNow = time.UnixMilli(1797422430000)

// askRecord signs signed with key (low s) and returns the kept record.
func askRecord(t testing.TB, key *ecdsa.PrivateKey, pub []byte, signed string, mutate func(sig []byte) []byte) []byte {
	t.Helper()
	dg := DomainDigest(PhoneAnswerDomain, []byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, key, dg[:])
	if err != nil {
		t.Fatal(err)
	}
	if s.Cmp(p256HalfN) > 0 {
		s = new(big.Int).Sub(elliptic256N(), s)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	if mutate != nil {
		sig = mutate(sig)
	}
	b, _ := json.Marshal(AskRecord{Signed: signed, Signature: base64.RawURLEncoding.EncodeToString(sig), KeyID: AskKeyID(pub)})
	return b
}

func elliptic256N() *big.Int {
	return new(big.Int).Lsh(p256HalfN, 1).Add(new(big.Int).Lsh(p256HalfN, 1), big.NewInt(1))
}

func TestAskRecordGolden(t *testing.T) {
	key, pub := fixtureKey(t)
	const path = "testdata/ask-record.v1.json"
	if *updateAskGolden {
		if err := os.WriteFile(path, askRecord(t, key, pub, askSigned, nil), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rec, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a, err := VerifyAskRecord(rec, [][]byte{pub}, AskWant{"inorbithr/ahto", 1850, askHeadA}, askNow)
	if err != nil || a.Ask != "apr_example01" || a.Option != "Merge #1850" {
		t.Fatalf("golden record: %v %+v", err, a)
	}
}

func TestVerifyAskRecord(t *testing.T) {
	key, pub := fixtureKey(t)
	_, other := phoneKey(t)
	want := AskWant{"inorbithr/ahto", 1850, askHeadA}
	with := func(old, new string) string { return strings.Replace(askSigned, old, new, 1) }
	highS := func(sig []byte) []byte {
		s := new(big.Int).Sub(elliptic256N(), new(big.Int).SetBytes(sig[32:]))
		s.FillBytes(sig[32:])
		return sig
	}
	tests := []struct {
		name   string
		rec    []byte
		keys   [][]byte
		want   AskWant
		now    time.Time
		reason string // "" is a valid go
	}{
		{"good", askRecord(t, key, pub, askSigned, nil), [][]byte{pub}, want, askNow, ""},
		{"wrong head", askRecord(t, key, pub, askSigned, nil), [][]byte{pub}, AskWant{want.Repo, want.PR, askHeadB}, askNow, "the answer names another head"},
		{"wrong pr", askRecord(t, key, pub, askSigned, nil), [][]byte{pub}, AskWant{want.Repo, 1851, want.Head}, askNow, "the answer is for pull request 1850, not 1851"},
		{"wrong repo", askRecord(t, key, pub, askSigned, nil), [][]byte{pub}, AskWant{"inorbithr/other", 1850, want.Head}, askNow, `the answer is for the repository "inorbithr/ahto", not "inorbithr/other"`},
		{"high s", askRecord(t, key, pub, askSigned, highS), [][]byte{pub}, want, askNow, "the signature is not valid"},
		{"unknown key", askRecord(t, key, pub, askSigned, nil), [][]byte{other}, want, askNow, "the signer is not a known device key"},
		{"expired", askRecord(t, key, pub, askSigned, nil), [][]byte{pub}, want, askNow.Add(time.Minute), "the answer has expired"},
		{"from the future", askRecord(t, key, pub, askSigned, nil), [][]byte{pub}, want, askNow.Add(-10 * time.Minute), "the answer is signed in the future"},
		{"option Hold", askRecord(t, key, pub, with("Merge #1850", "Hold"), nil), [][]byte{pub}, want, askNow, `the option "Hold" is not a merge`},
		{"tampered", func() []byte {
			var r AskRecord
			_ = json.Unmarshal(askRecord(t, key, pub, askSigned, nil), &r)
			r.Signed = with("1850", "1851")
			b, _ := json.Marshal(r)
			return b
		}(), [][]byte{pub}, AskWant{want.Repo, 1851, want.Head}, askNow, "the signature is not valid"},
		{"window over 10 minutes", askRecord(t, key, pub, with("1797422460000", "1797423060001"), nil), [][]byte{pub}, want, askNow, "the validity window is empty or over 10 minutes"},
		{"short head", askRecord(t, key, pub, with(askHeadA, askHeadA[:12]), nil), [][]byte{pub}, AskWant{want.Repo, want.PR, askHeadA[:12]}, askNow, "head is not a full lower-case hex commit id"},
		{"unknown key in signed", askRecord(t, key, pub, with(`"v":1`, `"v":1,"z":1`), nil), [][]byte{pub}, want, askNow, `the key "z" is not one the answer has`},
		{"missing repo", askRecord(t, key, pub, strings.Replace(askSigned, `"repo":"inorbithr/ahto",`, "", 1), nil), [][]byte{pub}, want, askNow, "the signed answer has no repo"},
		{"not a record", []byte(`{}`), [][]byte{pub}, want, askNow, "the record is not a signed answer with signed, signature and key_id"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := VerifyAskRecord(tc.rec, tc.keys, tc.want, tc.now)
			switch {
			case tc.reason == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tc.reason != "" && (err == nil || err.Error() != tc.reason):
				t.Fatalf("err = %v, want %q", err, tc.reason)
			}
		})
	}
}

// BenchmarkVerifyAskRecord is the cost of the whole check; BenchmarkVerifyAskRecordBase is the
// loop with no check, the "nothing" it is read against. Neither is on a hot path: one call per merge.
func BenchmarkVerifyAskRecord(b *testing.B) {
	key, pub := fixtureKey(b)
	rec := askRecord(b, key, pub, askSigned, nil)
	keys, want := [][]byte{pub}, AskWant{"inorbithr/ahto", 1850, askHeadA}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := VerifyAskRecord(rec, keys, want, askNow); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyAskRecordBase(b *testing.B) {
	key, pub := fixtureKey(b)
	rec := askRecord(b, key, pub, askSigned, nil)
	b.ReportAllocs()
	n := 0
	for b.Loop() {
		n += len(rec)
	}
	_ = n
}
