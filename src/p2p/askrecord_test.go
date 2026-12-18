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
	askSigned = `{"ask":"apr_example01","code":"merge","expires_at":1797422460000,"head":"` + askHeadA + `","nonce":"AAECAwQFBgcICQoLDA0ODw","option":"Merge #1850","pr":1850,"repo":"inorbithr/ahto","signed_at":1797422400000,"v":1}`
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
		{"code deny with a Merge option", askRecord(t, key, pub, with(`"code":"merge"`, `"code":"deny"`), nil), [][]byte{pub}, want, askNow, `the code "deny" is not "merge"`},
		{"code approve", askRecord(t, key, pub, with(`"code":"merge"`, `"code":"approve"`), nil), [][]byte{pub}, want, askNow, `the code "approve" is not "merge"`},
		{"no code", askRecord(t, key, pub, with(`"code":"merge",`, ""), nil), [][]byte{pub}, want, askNow, "the signed answer has no code"},
		{"deny_with_reason with text", askRecord(t, key, pub, with(`"code":"merge"`, `"code":"deny_with_reason","text":"not now"`), nil), [][]byte{pub}, want, askNow, `the key "text" is not allowed in a merge go`},
		{"option with a reason after it", askRecord(t, key, pub, with("Merge #1850", "Merge: no, hold"), nil), [][]byte{pub}, want, askNow, `the option "Merge: no, hold" is not a merge`},
		{"option sharing only a prefix", askRecord(t, key, pub, with("Merge #1850", "Mergers are frozen, hold"), nil), [][]byte{pub}, want, askNow, `the option "Mergers are frozen, hold" is not a merge`},
		{"option for another pr", askRecord(t, key, pub, with("Merge #1850", "Merge #1851"), nil), [][]byte{pub}, want, askNow, `the option "Merge #1851" is not a merge`},
		{"option plain Merge", askRecord(t, key, pub, with("Merge #1850", "Merge"), nil), [][]byte{pub}, want, askNow, ""},
		{"paragraph separator in the option", askRecord(t, key, pub, with("Merge #1850", "Merge\u2029Do not merge"), nil), [][]byte{pub}, want, askNow, "option has a control, format or separator character"},
		{"combining mark in the option", askRecord(t, key, pub, with("Merge #1850", "Merge\u0338 #1850"), nil), [][]byte{pub}, want, askNow, "the option \"Merge\u0338 #1850\" is not a merge"},
		{"empty ask", askRecord(t, key, pub, with(`"ask":"apr_example01"`, `"ask":""`), nil), [][]byte{pub}, want, askNow, "ask is required and nonce is base64url of at least 16 bytes"},
		{"empty nonce", askRecord(t, key, pub, with(`"nonce":"AAECAwQFBgcICQoLDA0ODw"`, `"nonce":""`), nil), [][]byte{pub}, want, askNow, "ask is required and nonce is base64url of at least 16 bytes"},
		{"short nonce, 12 bytes", askRecord(t, key, pub, with(`"nonce":"AAECAwQFBgcICQoLDA0ODw"`, `"nonce":"AAECAwQFBgcICQoL"`), nil), [][]byte{pub}, want, askNow, "ask is required and nonce is base64url of at least 16 bytes"},
		{"nonce not base64url", askRecord(t, key, pub, with(`"nonce":"AAECAwQFBgcICQoLDA0ODw"`, `"nonce":"AAECAwQFBgcICQoLDA0O+w"`), nil), [][]byte{pub}, want, askNow, "ask is required and nonce is base64url of at least 16 bytes"},
		{"non-ASCII ask", askRecord(t, key, pub, with("apr_example01", "apr_exämple01"), nil), [][]byte{pub}, want, askNow, "ask is not plain ASCII"},
		{"extra key item", askRecord(t, key, pub, with(`"v":1`, `"v":1,"item":"x"`), nil), [][]byte{pub}, want, askNow, `the key "item" is not allowed in a merge go`},
		{"extra key hash", askRecord(t, key, pub, with(`"v":1`, `"v":1,"hash":"x"`), nil), [][]byte{pub}, want, askNow, `the key "hash" is not allowed in a merge go`},
		{"extra key aud", askRecord(t, key, pub, with(`"v":1`, `"v":1,"aud":"x"`), nil), [][]byte{pub}, want, askNow, `the key "aud" is not allowed in a merge go`},
		{"extra key op", askRecord(t, key, pub, with(`"v":1`, `"v":1,"op":"x"`), nil), [][]byte{pub}, want, askNow, `the key "op" is not allowed in a merge go`},
		{"extra key net", askRecord(t, key, pub, with(`"v":1`, `"v":1,"net":"x"`), nil), [][]byte{pub}, want, askNow, `the key "net" is not allowed in a merge go`},
		{"extra key node", askRecord(t, key, pub, with(`"v":1`, `"v":1,"node":"x"`), nil), [][]byte{pub}, want, askNow, `the key "node" is not allowed in a merge go`},
		{"extra key request_hash", askRecord(t, key, pub, with(`"v":1`, `"v":1,"request_hash":"x"`), nil), [][]byte{pub}, want, askNow, `the key "request_hash" is not allowed in a merge go`},
		{"extra key edit_sha256", askRecord(t, key, pub, with(`"v":1`, `"v":1,"edit_sha256":"x"`), nil), [][]byte{pub}, want, askNow, `the key "edit_sha256" is not allowed in a merge go`},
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
