package authority

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/p2p"
)

// The co-sign protocol, one round per stream, each message one p2p frame:
//
//	request  u8 version | certificate body, as p2p.NewCert writes it
//	answer   u8 status | [64] Ed25519 signature when the status is 0
//
// A guardian answers only the group's current voters and resets every other stream, and over
// this protocol signs only the renewal of the certificate its node has installed, Cert.Renewal:
// one voter alone cannot get a certificate for another group or another not_after signed.
// A group change is signed by each guardian's owner through Guardian.Sign.
const (
	cosignVersion = 1
	maxCosign     = 1 + 1024 // a signed certificate is one log field, 1024 bytes at most
	cosignWait    = 5 * time.Second
)

// refusals are the co-sign statuses after 0, in the order a guardian's error is matched
// against them; a status past them is a guardian that failed to sign.
var refusals = [...]error{ErrConflict, ErrNetwork, ErrWindow, p2p.ErrCert, ErrRenewal}

var (
	// ErrRenewal is a co-sign request for anything but the installed certificate's renewal.
	ErrRenewal  = errors.New("authority: not the renewal of the installed certificate")
	errGuardian = errors.New("authority: the guardian failed to sign")
)

// Serve answers co-sign requests from the voters of ly's group on ly's host until the
// returned func stops it.
func (g *Guardian) Serve(ly *Layer) func() {
	p := p2p.Proto(ly.network, "cosign")
	p2p.ServeStream(ly.h, ly.network, "cosign", func(s network.Stream) {
		if !ly.voter(s.Conn().RemotePeer()) {
			_ = s.Reset()
			return
		}
		_ = s.SetDeadline(time.Now().Add(cosignWait))
		req, err := p2p.ReadFrame(s, maxCosign)
		if err != nil {
			_ = s.Reset()
			return
		}
		body, err := cosignBody(req)
		var sig []byte
		if err == nil {
			sig, err = g.renew(ly, body)
		}
		st := byte(0)
		if err != nil {
			st = byte(len(refusals) + 1)
			for i, r := range refusals {
				if errors.Is(err, r) {
					st = byte(i + 1)
					break
				}
			}
		}
		if _, err := s.Write(p2p.AppendFrame(nil, append([]byte{st}, sig...))); err != nil {
			_ = s.Reset()
			return
		}
		_ = s.Close()
	})
	return func() { ly.h.RemoveStreamHandler(p) }
}

// renew is the guardian's signature of body when body is the renewal of the certificate ly's
// node has installed, ErrRenewal for any other body.
func (g *Guardian) renew(ly *Layer, body []byte) ([]byte, error) {
	now := time.Now()
	if want, err := ly.log.Snapshot().Cert().Renewal(now.Unix()); err != nil || !bytes.Equal(body, want) {
		return nil, ErrRenewal
	}
	return g.Sign(body, now)
}

// cosignBody is the certificate body of a co-sign request, a slice of it. It allocates
// nothing.
func cosignBody(req []byte) ([]byte, error) {
	if len(req) < 2 || req[0] != cosignVersion {
		return nil, fmt.Errorf("%w: not a version %d co-sign request", p2p.ErrCert, cosignVersion)
	}
	return req[1:], nil
}

// cosignAnswer is the signature in a guardian's answer, a slice of it, or its refusal. It
// allocates nothing.
func cosignAnswer(ans []byte) ([]byte, error) {
	switch {
	case len(ans) == 1+ed25519.SignatureSize && ans[0] == 0:
		return ans[1:], nil
	case len(ans) == 1 && ans[0] >= 1 && int(ans[0]) <= len(refusals):
		return nil, refusals[ans[0]-1]
	}
	return nil, errGuardian
}

// Cosign asks the guardians for their signatures of body all at once and returns the signed
// certificate as soon as the genesis's k of them verify, or an error once timeout passes.
// guardians[i] is the peer that serves guardian i, "" for one it cannot reach. local, when
// not nil, is a guardian in this process: it signs in place, under the checks Serve makes,
// since libp2p opens no stream to its own host.
func (l *Layer) Cosign(body []byte, guardians []peer.ID, local *Guardian, timeout time.Duration) ([]byte, error) {
	keys, k := l.log.Snapshot().Guardians()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	type answer struct {
		i   int
		sig []byte
		err error
	}
	answers := make(chan answer, len(guardians))
	asked := 0
	for i, id := range guardians {
		if (i+1)*ed25519.PublicKeySize > len(keys) {
			break
		}
		var ask func() ([]byte, error)
		switch {
		case local != nil && bytes.Equal(local.key[ed25519.SeedSize:], keys[i*ed25519.PublicKeySize:(i+1)*ed25519.PublicKeySize]):
			ask = func() ([]byte, error) { return local.renew(l, body) }
		case id != "":
			ask = func() ([]byte, error) { return l.cosign(ctx, id, body) }
		default:
			continue
		}
		asked++
		go func() {
			sig, err := ask()
			answers <- answer{i, sig, err}
		}()
	}
	sigs, n := make([][]byte, len(keys)/ed25519.PublicKeySize), 0
	var errs []error
	for ; asked > 0; asked-- {
		a := <-answers
		if a.err == nil && !ed25519.Verify(keys[a.i*ed25519.PublicKeySize:(a.i+1)*ed25519.PublicKeySize], body, a.sig) {
			a.err = errGuardian
		}
		if a.err != nil {
			errs = append(errs, fmt.Errorf("guardian %d: %w", a.i, a.err))
			continue
		}
		if sigs[a.i], n = a.sig, n+1; n == k {
			return p2p.SignedCert(body, sigs), nil
		}
	}
	return nil, fmt.Errorf("%w: %d of %d guardians signed: %w", p2p.ErrCert, n, k, errors.Join(errs...))
}

// cosign runs one co-sign round with the guardian at id.
func (l *Layer) cosign(ctx context.Context, id peer.ID, body []byte) ([]byte, error) {
	l.redial(id)
	s, err := l.h.NewStream(ctx, id, p2p.Proto(l.network, "cosign"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = s.Close() }()
	if d, ok := ctx.Deadline(); ok {
		_ = s.SetDeadline(d)
	}
	if _, err := s.Write(p2p.AppendFrame(nil, append([]byte{cosignVersion}, body...))); err != nil {
		return nil, err
	}
	ans, err := p2p.ReadFrame(s, 1+ed25519.SignatureSize)
	if err != nil {
		return nil, err
	}
	return cosignAnswer(ans)
}
