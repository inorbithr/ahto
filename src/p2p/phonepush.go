package p2p

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// A generic push to a paired phone that is away (RFC 0052, step 10). The gateway keeps the phone's
// APNs device token and, when an item is published while the phone is not connected, sends one
// alert with a fixed text to Apple. The alert holds nothing of the item. RFC 0048 (the wake
// through the bootstrap) stays the later design.

const (
	// PushText is the whole body of the alert: no item text, id or name.
	PushText = "Ahto: a question is waiting"

	pushCollapseID   = "ahto-ask"
	pushSealKeyLen   = 32   // an X25519 public key
	pushTagLen       = 16   // the ChaCha20-Poly1305 tag
	pushMaxPayload   = 4096 // APNs refuses a larger payload
	pushSealInfo     = "ahto phone push v1"
	pushMaxToken     = 100
	pushQueue        = 64
	pushMinGap       = 60 * time.Second // at most one push per phone in it
	pushJWTRefresh   = 50 * time.Minute // Apple refuses a token older than 60 minutes and one made more often than every 20
	pushEnvProd      = "production"
	pushEnvDev       = "development"
	pushHostProd     = "https://api.push.apple.com"
	pushHostDev      = "https://api.sandbox.push.apple.com"
	pushRequestLimit = 15 * time.Second
	pushStoreSuffix  = ".phone-push.json"
)

// pushBody is the one payload ever sent.
var pushBody = []byte(`{"aps":{"alert":{"body":"` + PushText + `"},"sound":"default","interruption-level":"time-sensitive"}}`)

// pushSealed is the payload of a push sealed to the phone's key (RFC 0052, "The sealed push"):
// the same alert, a mutable-content flag so the phone's extension runs, and the item sealed with
// HPKE (RFC 9180, base mode) as base64 of enc || ciphertext.
const (
	pushSealedHead = `{"aps":{"alert":{"body":"` + PushText + `"},"sound":"default","interruption-level":"time-sensitive","mutable-content":1},"ahto":"`
	pushSealedTail = `"}`
)

var (
	pushKEM  = hpke.DHKEM(ecdh.X25519())
	pushKDF  = hpke.HKDFSHA256()
	pushAEAD = hpke.ChaCha20Poly1305()
)

// pushItem is the newest new item of the publish that woke the phones: what a sealed push names.
// It is a value of two pointers (the hub for the fingerprint, the row the table already holds), so
// the publish path allocates nothing for it; the zero value sends the generic push.
type pushItem struct {
	hub *PhoneHub
	it  *p2pv1.PhoneItem
}

// pushPlain is the sealed plaintext (the phone team's contract, v 1).
type pushPlain struct {
	V       int    `json:"v"`
	Network string `json:"network"`
	Project string `json:"project"`
	Title   string `json:"title"`
	Item    string `json:"item"`
	Kind    string `json:"kind"`
}

// build is the APNs body and collapse id for the phone holding tok. Without a key, with no item, or
// when the seal cannot be made, it is the generic push, unchanged. The sealed payload is at most
// pushMaxPayload bytes: the title is cut (on a rune boundary) to make it so.
func (pi pushItem) build(tok pushToken) (body []byte, collapse string) {
	if pi.it == nil || len(tok.Seal) != pushSealKeyLen {
		return pushBody, pushCollapseID
	}
	pk, err := pushKEM.NewPublicKey(tok.Seal)
	if err != nil {
		return pushBody, pushCollapseID
	}
	fp := pi.hub.networkFingerprint()
	it := pi.it
	pl := pushPlain{V: 1, Network: fp, Project: it.GetProject(), Title: it.GetTitle(), Item: it.GetId(), Kind: it.GetKind()}
	// base64 of (enc[32] || plaintext || tag[16]) must fit between the head and the tail.
	room := (pushMaxPayload - len(pushSealedHead) - len(pushSealedTail)) / 4 * 3
	maxPlain := room - pushSealKeyLen - pushTagLen
	pt, _ := json.Marshal(pl)
	if len(pt) > maxPlain { // too long: the longest title prefix that fits, on a rune boundary (escapes make the size not the bytes')
		full := pl.Title
		lo, hi := 0, len(full) // lo fits (when anything does), hi does not
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			for mid > lo && !utf8.RuneStart(full[mid]) {
				mid--
			}
			if mid == lo { // no boundary between lo and hi
				break
			}
			pl.Title = full[:mid]
			if pt, _ = json.Marshal(pl); len(pt) <= maxPlain {
				lo = mid
			} else {
				hi = mid
			}
		}
		pl.Title = full[:lo]
		pt, _ = json.Marshal(pl)
	}
	if len(pt) > maxPlain {
		return pushBody, pushCollapseID
	}
	sealed, err := hpke.Seal(pk, pushKDF, pushAEAD, []byte(pushSealInfo), pt)
	if err != nil {
		return pushBody, pushCollapseID
	}
	body = make([]byte, 0, len(pushSealedHead)+base64.StdEncoding.EncodedLen(len(sealed))+len(pushSealedTail))
	body = append(body, pushSealedHead...)
	body = base64.StdEncoding.AppendEncode(body, sealed)
	body = append(body, pushSealedTail...)
	h := sha256.New()
	h.Write(tok.Seal)
	h.Write([]byte(fp))
	h.Write([]byte(it.GetId()))
	var sum [sha256.Size]byte
	return body, "ahto-" + hex.EncodeToString(h.Sum(sum[:0])[:16])
}

// PushSettings are p2p.phone.push.
type PushSettings struct {
	// Enabled sends a generic push to a paired phone that is not connected when an item is
	// published. Default off.
	Enabled bool `yaml:"enabled"`
	// KeyFile is the APNs signing key (.p8), in p2p.dir unless absolute. The gateway reads it
	// from this path and nowhere else; it never copies or logs it.
	KeyFile string `yaml:"key_file"`
	// KeyID is the key's id (the JWT kid).
	KeyID string `yaml:"key_id"`
	// TeamID is the Apple developer team id (the JWT iss).
	TeamID string `yaml:"team_id"`
	// Topic is the app's bundle id (apns-topic).
	Topic string `yaml:"topic"`
}

// PushSender signs and sends the pushes of every hub. One goroutine drains a bounded queue, so
// publishing never waits on Apple.
type PushSender struct {
	key           *ecdsa.PrivateKey
	keyID, teamID string
	topic         string
	client        *http.Client
	hosts         map[string]string // environment to base URL
	now           func() time.Time

	queue   chan pushJob
	dropped atomic.Uint64
	stop    chan struct{}
	ctx     context.Context // ends with Close: a send in flight is cut, not waited for
	cancel  context.CancelFunc
	done    chan struct{}

	jwtMu sync.Mutex
	jwt   string
	jwtAt time.Time
}

type pushJob struct {
	tokens *pushTokens
	peer   string
	tok    pushToken
	item   pushItem // the newest item of the publish; the zero value sends the generic push
}

type pushToken struct {
	Token string `json:"token"` // hex
	Env   string `json:"env"`
	Seal  []byte `json:"seal,omitempty"` // the phone's X25519 key (32 bytes); never logged
}

// NewPushSender reads the key and starts the sender. The error names the path, never the contents.
func NewPushSender(s Settings) (*PushSender, error) {
	c := s.Phone.Push
	if c.KeyFile == "" || c.KeyID == "" || c.TeamID == "" || c.Topic == "" {
		return nil, errors.New("p2p.phone.push needs key_file, key_id, team_id and topic")
	}
	path := s.file(c.KeyFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("p2p.phone.push: cannot read key_file %s: %w", path, errors.Unwrap(err))
	}
	key, err := parsePushKey(raw)
	if err != nil {
		return nil, fmt.Errorf("p2p.phone.push: key_file %s is not a P-256 PKCS#8 key", path)
	}
	return newPushSender(key, c.KeyID, c.TeamID, c.Topic, &http.Client{
		Timeout:   pushRequestLimit,
		Transport: &http.Transport{ForceAttemptHTTP2: true, MaxIdleConns: 2, IdleConnTimeout: 5 * time.Minute, TLSHandshakeTimeout: 10 * time.Second},
	}), nil
}

func parsePushKey(raw []byte) (*ecdsa.PrivateKey, error) {
	blk, _ := pem.Decode(raw)
	if blk == nil {
		return nil, errors.New("no PEM block")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("not a P-256 key")
	}
	return ec, nil
}

func newPushSender(key *ecdsa.PrivateKey, keyID, teamID, topic string, client *http.Client) *PushSender {
	p := &PushSender{key: key, keyID: keyID, teamID: teamID, topic: topic, client: client, now: time.Now,
		hosts: map[string]string{pushEnvProd: pushHostProd, pushEnvDev: pushHostDev},
		queue: make(chan pushJob, pushQueue), stop: make(chan struct{}), done: make(chan struct{})}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	go p.run()
	return p
}

// Close stops the sender; jobs still queued are dropped.
func (p *PushSender) Close() {
	select {
	case <-p.stop:
	default:
		close(p.stop)
	}
	p.cancel()
	<-p.done
}

// Dropped is how many pushes a full queue refused.
func (p *PushSender) Dropped() uint64 { return p.dropped.Load() }

func (p *PushSender) enqueue(j pushJob) bool {
	select {
	case <-p.stop:
		return false // closed: nothing is queued and nothing counted
	default:
	}
	select {
	case p.queue <- j:
		return true
	default:
		p.dropped.Add(1)
		return false
	}
}

func (p *PushSender) run() {
	defer close(p.done)
	for {
		select {
		case <-p.stop:
			return
		case j := <-p.queue:
			p.send(j)
		}
	}
}

// token is the provider token: made again after 50 minutes.
func (p *PushSender) token(now time.Time) (string, error) {
	p.jwtMu.Lock()
	defer p.jwtMu.Unlock()
	if p.jwt != "" && now.Sub(p.jwtAt) < pushJWTRefresh {
		return p.jwt, nil
	}
	j, err := p.signJWT(now)
	if err != nil {
		return "", err
	}
	p.jwt, p.jwtAt = j, now
	return j, nil
}

func (p *PushSender) invalidate() {
	p.jwtMu.Lock()
	p.jwt = ""
	p.jwtMu.Unlock()
}

func (p *PushSender) signJWT(now time.Time) (string, error) {
	hdr, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": p.keyID})
	clm, _ := json.Marshal(map[string]any{"iss": p.teamID, "iat": now.Unix()})
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(hdr) + "." + enc.EncodeToString(clm)
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, p.key, sum[:])
	if err != nil {
		return "", err
	}
	var sig [64]byte
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signing + "." + enc.EncodeToString(sig[:]), nil
}

func (p *PushSender) send(j pushJob) {
	if h := j.item.hub; h != nil && !h.getsPush(j.peer) { // it was unpaired, or is no own phone any more, while this waited
		return
	}
	raw, err := hex.DecodeString(j.tok.Token)
	if err != nil {
		return
	}
	base := p.hosts[j.tok.Env]
	if base == "" {
		return
	}
	jwt, err := p.token(p.now())
	if err != nil {
		log.Warn().Msg("p2p: phone push: the provider token could not be made")
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, pushRequestLimit)
	defer cancel()
	payload, collapse := j.item.build(j.tok)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/3/device/"+hex.EncodeToString(raw), bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("authorization", "bearer "+jwt)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-topic", p.topic)
	req.Header.Set("apns-priority", "10")
	req.Header.Set("apns-collapse-id", collapse)
	req.Header.Set("content-type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil { // the error text holds the URL, which holds the token: log neither
		log.Warn().Msg("p2p: phone push: the request to APNs failed")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		Reason string `json:"reason"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	_ = json.Unmarshal(b, &body)
	switch {
	case resp.StatusCode == http.StatusOK:
	case body.Reason == "DeviceTokenNotForTopic": // the topic setting is wrong, not the token: keep every token
		log.Error().Str("topic", p.topic).Msg("p2p: phone push: APNs says the token is not for this topic; check p2p.phone.push.topic (tokens kept)")
	case resp.StatusCode == http.StatusGone, body.Reason == "BadDeviceToken", body.Reason == "Unregistered":
		j.tokens.forget(j.peer, j.tok.Token) // the phone is gone or the token is stale
		log.Info().Int("status", resp.StatusCode).Str("reason", body.Reason).Msg("p2p: phone push: the stored token was refused and is dropped")
	default:
		if body.Reason == "ExpiredProviderToken" || body.Reason == "InvalidProviderToken" {
			p.invalidate()
		}
		log.Warn().Int("status", resp.StatusCode).Str("reason", body.Reason).Msg("p2p: phone push: APNs refused the push")
	}
}

// pushTokens are one hub's tokens, by the phone's peer id, kept in a file so they survive a restart.
type pushTokens struct {
	path string
	now  func() time.Time

	mu   sync.Mutex
	m    map[string]pushToken
	last map[string]time.Time
}

func newPushTokens(path string, now func() time.Time) *pushTokens {
	t := &pushTokens{path: path, now: now, m: map[string]pushToken{}, last: map[string]time.Time{}}
	if b, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(b, &t.m) != nil || t.m == nil {
			t.m = map[string]pushToken{}
		}
	}
	return t
}

// validPushToken reports whether (token, environment) is storable.
func validPushToken(token []byte, env string) bool {
	return len(token) >= 1 && len(token) <= pushMaxToken && (env == pushEnvProd || env == pushEnvDev)
}

// set keeps the phone's token, replacing the old one. A seal key of any length but 32 is kept as
// none: the token still counts and the push stays generic.
func (t *pushTokens) set(peer string, token []byte, env string, seal []byte) {
	if !validPushToken(token, env) {
		return
	}
	if len(seal) != pushSealKeyLen {
		seal = nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.m[peer] = pushToken{Token: hex.EncodeToString(token), Env: env, Seal: bytes.Clone(seal)}
	t.saveLocked()
}

// forget drops the phone's token; with a non-empty only it drops that token and no newer one.
func (t *pushTokens) forget(peer, only string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	cur, ok := t.m[peer]
	if !ok || only != "" && cur.Token != only {
		return
	}
	delete(t.m, peer)
	delete(t.last, peer)
	t.saveLocked()
}

// keep drops every token whose phone is no longer paired.
func (t *pushTokens) keep(paired map[string]struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(t.m)
	for peer := range t.m {
		if _, ok := paired[peer]; !ok {
			delete(t.m, peer)
			delete(t.last, peer)
		}
	}
	if len(t.m) != n {
		t.saveLocked()
	}
}

func (t *pushTokens) has(peer string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.m[peer]
	return ok
}

// saveLocked writes the file atomically with mode 0600.
func (t *pushTokens) saveLocked() {
	if t.path == "" {
		return
	}
	b, _ := json.Marshal(t.m)
	writeStoreFile(t.path, b, "push")
}

// wake queues one push for each phone that has a token and was not pushed in the last minute.
// item is the newest item of the publish; a phone with a seal key gets it sealed.
func (t *pushTokens) wake(s *PushSender, peers []string, item pushItem) {
	now := s.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, peer := range peers {
		tok, ok := t.m[peer]
		if !ok {
			continue
		}
		if l, ok := t.last[peer]; ok && now.Sub(l) < pushMinGap {
			continue
		}
		if s.enqueue(pushJob{tokens: t, peer: peer, tok: tok, item: item}) {
			t.last[peer] = now
		}
	}
}

// pushState is what a hub holds when the push is on.
type pushState struct {
	sender *PushSender
	tokens *pushTokens
}

// SetPush turns the push on for the hub: tokens are kept in path.
func (h *PhoneHub) SetPush(s *PushSender, path string) {
	h.push.Store(&pushState{sender: s, tokens: newPushTokens(path, s.now)})
}

// pushToken takes the phone's token message: a bad one is dropped without a word, and the token
// is never logged.
func (h *PhoneHub) pushToken(c *PhoneConn, b []byte) {
	ps := h.push.Load()
	if ps == nil {
		return
	}
	h.mu.Lock()
	_, attached := h.conns[c]
	h.mu.Unlock()
	if !attached {
		return
	}
	var m p2pv1.PhonePushToken
	if proto.Unmarshal(b, &m) != nil {
		return
	}
	ps.tokens.set(c.Peer, m.GetToken(), m.GetEnvironment(), m.GetSealKey())
}

// setFingerprint tells the hub where to read the network's fingerprint (the genesis hash of the
// log, RFC 0008) for the sealed push.
func (h *PhoneHub) setFingerprint(f func() string) { h.fingerprint.Store(&f) }

// networkFingerprint is what a sealed push names as the network: the fingerprint the node gave the
// hub. A hub with no node, or a nil hub, gives "" (the network id is not the fingerprint, so a phone
// could not match it): the phone then opens the generic way.
func (h *PhoneHub) networkFingerprint() string {
	if h == nil {
		return ""
	}
	if f := h.fingerprint.Load(); f != nil {
		return (*f)()
	}
	return ""
}
