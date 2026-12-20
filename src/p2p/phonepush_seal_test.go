package p2p

import (
	"bytes"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// sealedPush is the part of a sealed APNs payload the phone reads.
type sealedPush struct {
	Aps struct {
		Alert   map[string]string `json:"alert"`
		Sound   string            `json:"sound"`
		Level   string            `json:"interruption-level"`
		Mutable int               `json:"mutable-content"`
	} `json:"aps"`
	Ahto string `json:"ahto"`
}

// openPush is what the phone's extension does: decode the payload, open the seal with the key.
func openPush(priv hpke.PrivateKey, body []byte) (pushPlain, error) {
	var sp sealedPush
	if err := json.Unmarshal(body, &sp); err != nil {
		return pushPlain{}, err
	}
	if sp.Ahto == "" {
		return pushPlain{}, errors.New("no sealed item")
	}
	raw, err := base64.StdEncoding.DecodeString(sp.Ahto)
	if err != nil {
		return pushPlain{}, err
	}
	pt, err := hpke.Open(priv, pushKDF, pushAEAD, []byte(pushSealInfo), raw)
	if err != nil {
		return pushPlain{}, err
	}
	var pl pushPlain
	return pl, json.Unmarshal(pt, &pl)
}

func sealKeys(t *testing.T) (hpke.PrivateKey, []byte) {
	t.Helper()
	priv, err := pushKEM.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return priv, priv.PublicKey().Bytes()
}

func sendSealedToken(t *testing.T, h *PhoneHub, peer string, token []byte, seal []byte) {
	t.Helper()
	b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_PushToken{PushToken: &p2pv1.PhonePushToken{Token: token, Environment: pushEnvProd, SealKey: seal}}})
	c := mustAttach(t, h, peer)
	h.HandleFrame(c, b, 0)
	h.Detach(c)
}

func wantCollapse(seal []byte, fp, id string) string {
	sum := sha256.Sum256(append(append(bytes.Clone(seal), fp...), id...))
	return "ahto-" + hex.EncodeToString(sum[:])[:32]
}

func newItemAsk(id, title string) *p2pv1.PublishItemsRequest {
	return &p2pv1.PublishItemsRequest{Upserts: []*p2pv1.PhoneItem{{Id: id, Kind: "permission_prompt", Project: "demo", Title: title}}, PairedPeers: []string{"p1"}}
}

// A phone with a key gets the item sealed to it: the payload opens with its private key, names the
// network and the newest item of the publish, and the collapse id follows the contract.
func TestPhonePushSealedRoundTrip(t *testing.T) {
	a := newAPNS(t)
	p, _ := testPushSender(t, a)
	h := pushHub(t, p, filepath.Join(t.TempDir(), "n.phone-push.json"))
	h.setFingerprint(func() string { return "fp-genesis-hash" })
	priv, pub := sealKeys(t)
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}})
	sendSealedToken(t, h, "p1", []byte{0xab, 0xcd}, pub)
	req := newItemAsk("older", "Older ask")
	req.Upserts = append(req.Upserts, &p2pv1.PhoneItem{Id: "newest", Kind: "handoff", Project: "web", Title: "Review the handoff"})
	publish(t, h, req)
	r := a.wait(t, 1)[0]
	if got := r.hdr.Get("Apns-Collapse-Id"); got != wantCollapse(pub, "fp-genesis-hash", "newest") {
		t.Fatalf("collapse id %q", got)
	}
	pl, err := openPush(priv, []byte(r.body))
	if err != nil {
		t.Fatalf("the phone cannot open the push: %v", err)
	}
	if want := (pushPlain{V: 1, Network: "fp-genesis-hash", Project: "web", Title: "Review the handoff", Item: "newest", Kind: "handoff"}); pl != want {
		t.Fatalf("plaintext %+v, want %+v", pl, want)
	}
	var sp sealedPush
	_ = json.Unmarshal([]byte(r.body), &sp)
	if sp.Aps.Alert["body"] != PushText || len(sp.Aps.Alert) != 1 || sp.Aps.Sound != "default" || sp.Aps.Level != "time-sensitive" || sp.Aps.Mutable != 1 {
		t.Fatalf("aps = %+v", sp.Aps)
	}
	for _, leak := range []string{"Review the handoff", "newest", "web", "handoff", "fp-genesis-hash"} {
		if strings.Contains(r.body, leak) {
			t.Fatalf("the clear payload leaks %q", leak)
		}
	}
	// the key survives a restart of the store
	again := newPushTokens(h.push.Load().tokens.path, p.now)
	if !bytes.Equal(again.m["p1"].Seal, pub) {
		t.Fatal("the seal key was not kept in the store file")
	}
}

// Negative control: the checks above fail when the seal is skipped or sealed to another key.
func TestPhonePushSealNegativeControl(t *testing.T) {
	priv, pub := sealKeys(t)
	other, _ := sealKeys(t)
	h := NewPhoneHub("acme", "gw")
	h.setFingerprint(func() string { return "fp" })
	it := pushItem{hub: h, it: &p2pv1.PhoneItem{Id: "i1", Project: "p", Title: "t", Kind: "k"}}
	body, _ := it.build(pushToken{Token: "01", Env: pushEnvProd, Seal: pub})
	if _, err := openPush(priv, body); err != nil {
		t.Fatalf("control: %v", err)
	}
	if _, err := openPush(other, body); err == nil {
		t.Fatal("another key opened the seal")
	}
	if _, err := openPush(priv, pushBody); err == nil { // what a skipped seal would send
		t.Fatal("the generic body passed as sealed: the round trip would not notice a skipped seal")
	}
	if bytes.Equal(body, pushBody) {
		t.Fatal("a key was given and the body is generic")
	}
}

// A key that is not 32 bytes is stored as no key: the token still counts and the push is the old one.
func TestPhonePushBadSealKeyIsGeneric(t *testing.T) {
	_, pub := sealKeys(t)
	for name, key := range map[string][]byte{"none": nil, "short": pub[:31], "long": append(bytes.Clone(pub), 0), "empty": {}} {
		t.Run(name, func(t *testing.T) {
			a := newAPNS(t)
			p, _ := testPushSender(t, a)
			path := filepath.Join(t.TempDir(), "n.phone-push.json")
			h := pushHub(t, p, path)
			publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}})
			sendSealedToken(t, h, "p1", []byte{0x01}, key)
			if !h.push.Load().tokens.has("p1") {
				t.Fatal("the token was not kept")
			}
			if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "seal") {
				t.Fatalf("a bad key was stored: %s", raw)
			}
			publish(t, h, newItemAsk("a1", "SECRET"))
			r := a.wait(t, 1)[0]
			if r.body != string(pushBody) || r.hdr.Get("Apns-Collapse-Id") != "ahto-ask" {
				t.Fatalf("not the generic push: %s %q", r.body, r.hdr.Get("Apns-Collapse-Id"))
			}
		})
	}
}

// A very long title is cut on a rune boundary so the whole payload is at most 4096 bytes, and it
// still opens; a title that fits is left whole.
func TestPhonePushSealedSizeBound(t *testing.T) {
	priv, pub := sealKeys(t)
	cases := map[string]string{
		"plain":      strings.Repeat("a", 20000),
		"multibyte":  strings.Repeat("é世\U0001F600", 5000),
		"escaped":    strings.Repeat("<\"\\\n\x01", 3000),
		"fits":       "short",
		"just below": strings.Repeat("a", 2800),
	}
	for name, title := range cases {
		t.Run(name, func(t *testing.T) {
			h := NewPhoneHub("acme", "gw")
			h.setFingerprint(func() string { return strings.Repeat("f", 64) })
			it := pushItem{hub: h, it: &p2pv1.PhoneItem{Id: strings.Repeat("i", 128), Project: "proj", Title: title, Kind: "permission_prompt"}}
			body, collapse := it.build(pushToken{Seal: pub})
			if len(body) > pushMaxPayload {
				t.Fatalf("payload is %d bytes", len(body))
			}
			pl, err := openPush(priv, body)
			if err != nil {
				t.Fatal(err)
			}
			if !utf8.ValidString(pl.Title) || !strings.HasPrefix(title, pl.Title) {
				t.Fatal("the title is not a clean prefix of the original")
			}
			if name == "fits" && pl.Title != title {
				t.Fatalf("a short title was cut: %q", pl.Title)
			}
			if len(title) > 4000 && len(body) < pushMaxPayload-8 { // cut to the byte (to the base64 quantum), not to a guess
				t.Fatalf("cut too much: %d bytes", len(body))
			}
			if !strings.HasPrefix(collapse, "ahto-") || len(collapse) != 5+32 {
				t.Fatalf("collapse id %q", collapse)
			}
		})
	}
}

// A seal key that is 32 bytes but not usable, and an item with fields too large for any title cut,
// fall back to the generic push rather than send nothing.
func TestPhonePushSealFallsBackToGeneric(t *testing.T) {
	_, pub := sealKeys(t)
	huge := pushItem{it: &p2pv1.PhoneItem{Id: "i", Project: strings.Repeat("p", 5000), Kind: "k"}}
	if body, c := huge.build(pushToken{Seal: pub}); !bytes.Equal(body, pushBody) || c != pushCollapseID {
		t.Fatal("an unfittable item was not sent generic")
	}
	if body, c := (pushItem{}).build(pushToken{Seal: pub}); !bytes.Equal(body, pushBody) || c != pushCollapseID {
		t.Fatal("no item was not sent generic")
	}
}

// The golden vector the phone team matches: a fixed recipient key, an enc || ct that must open to
// the plaintext, and the collapse id for the same inputs. The ciphertext is random per push, so
// the vector pins the open side.
func TestPhonePushGoldenVector(t *testing.T) {
	raw, err := os.ReadFile("testdata/phone-push-seal.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Info         string `json:"info"`
		PrivateKey   string `json:"recipient_private_key_hex"`
		PublicKey    string `json:"recipient_public_key_hex"`
		Network      string `json:"network"`
		Item         string `json:"item"`
		Plaintext    string `json:"plaintext_json"`
		EncCt        string `json:"enc_ciphertext_base64"`
		CollapseID   string `json:"collapse_id"`
		PayloadAhto  string `json:"payload_ahto_field"`
		PayloadAlert string `json:"payload_apns_example"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	privB, _ := hex.DecodeString(v.PrivateKey)
	pubB, _ := hex.DecodeString(v.PublicKey)
	priv, err := pushKEM.NewPrivateKey(privB)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(priv.PublicKey().Bytes(), pubB) {
		t.Fatal("the public key does not belong to the private key")
	}
	ct, _ := base64.StdEncoding.DecodeString(v.EncCt)
	pt, err := hpke.Open(priv, pushKDF, pushAEAD, []byte(v.Info), ct)
	if err != nil {
		t.Fatalf("the vector does not open: %v", err)
	}
	if v.Info != pushSealInfo {
		t.Fatalf("info %q", v.Info)
	}
	if string(pt) != v.Plaintext {
		t.Fatalf("plaintext %s, want %s", pt, v.Plaintext)
	}
	if got := wantCollapse(pubB, v.Network, v.Item); got != v.CollapseID {
		t.Fatalf("collapse id %q, want %q", got, v.CollapseID)
	}
	if v.PayloadAhto != v.EncCt || !strings.Contains(v.PayloadAlert, `"ahto":"`+v.EncCt+`"`) {
		t.Fatal("the example payload does not carry the vector")
	}
	var sp sealedPush
	if err := json.Unmarshal([]byte(v.PayloadAlert), &sp); err != nil || sp.Aps.Mutable != 1 {
		t.Fatalf("example payload: %v", err)
	}
}

// A hub with no node seals an empty network, never its network id: the phone then opens the generic way.
func TestPhonePushHubWithoutNodeSealsEmptyNetwork(t *testing.T) {
	priv, pub := sealKeys(t)
	h := NewPhoneHub("acme", "gw")
	body, _ := pushItem{hub: h, it: &p2pv1.PhoneItem{Id: "i1", Project: "p", Title: "t", Kind: "k"}}.build(pushToken{Seal: pub})
	pl, err := openPush(priv, body)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Network != "" || pl.Item != "i1" {
		t.Fatalf("plaintext %+v", pl)
	}
}
