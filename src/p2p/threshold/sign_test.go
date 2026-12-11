//go:build threshold_spike

package threshold

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"math/big"
	"testing"
	"time"

	"go.dedis.ch/kyber/v4"
	"go.dedis.ch/kyber/v4/share"
	"go.dedis.ch/kyber/v4/sign/tbls"

	"github.com/inorbithr/ahto/src/p2p"
)

// trusted makes a polynomial of threshold t and its n shares, for the tests of the signing
// side alone. Slots are 0..n-1.
func trusted(n, t int) (shares []*share.PriShare, pub *share.PubPoly) {
	poly := share.NewPriPoly(grpKey, uint32(t), nil, suite.RandomStream())
	return poly.Shares(uint32(n)), poly.Commit(baseG2())
}

func partials(shares []*share.PriShare, mask int, msg []byte, dst string) (out []Partial) {
	for i, s := range shares {
		if mask&(1<<i) != 0 {
			out = append(out, Partial{Slot: uint16(s.I), Sig: PartialSign(s.V, msg, dst)})
		}
	}
	return out
}

func popcount(x int) (n int) {
	for ; x > 0; x &= x - 1 {
		n++
	}
	return n
}

// Property: any t of n holders sign, and t-1 cannot, for every subset of every shape tried.
func TestAnyTSignAndT1Cannot(t *testing.T) {
	msg := []byte("the exact operation")
	for _, sh := range [][2]int{{3, 2}, {4, 3}, {5, 3}, {6, 4}, {7, 4}} {
		n, th := sh[0], sh[1]
		shares, pub := trusted(n, th)
		gk := pub.Commit()
		for mask := 1; mask < 1<<n; mask++ {
			k := popcount(mask)
			parts := partials(shares, mask, msg, DST)
			for _, p := range parts {
				if err := VerifyBLS(pub.Eval(uint32(p.Slot)).V, msg, p.Sig, DST); err != nil {
					t.Fatalf("n=%d t=%d: a valid partial fails: %v", n, th, err)
				}
			}
			if k >= th {
				sig, err := Aggregate(parts, th)
				if err != nil || VerifyBLS(gk, msg, sig, DST) != nil {
					t.Fatalf("n=%d t=%d mask %b: %d partials did not sign: %v", n, th, mask, k, err)
				}
				continue
			}
			if _, err := Aggregate(parts, th); err == nil {
				t.Fatalf("n=%d t=%d: %d partials aggregated", n, th, k)
			}
			if k == th-1 && k > 0 {
				// Even interpolating the t-1 partials as if they were enough gives no signature.
				if sig, err := Aggregate(parts, k); err == nil && VerifyBLS(gk, msg, sig, DST) == nil {
					t.Fatalf("n=%d t=%d: %d partials made a valid signature", n, th, k)
				}
			}
		}
	}
}

// Vectors shared with plain kyber v4.0.2: with kyber's own tag, our partials, aggregate and
// verification agree byte for byte with kyber's tbls; with the ahto tag they differ, ours
// verify and kyber's refuse them.
func TestVectorsAgainstKyberTBLS(t *testing.T) {
	scheme := tbls.NewThresholdSchemeOnG1(suite)
	for _, sh := range [][2]int{{3, 2}, {5, 3}, {7, 4}} {
		n, th := sh[0], sh[1]
		shares, pub := trusted(n, th)
		msg := []byte("vector message")
		var kparts [][]byte
		for _, s := range shares {
			kp, err := scheme.Sign(s, msg)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(kp[2:], PartialSign(s.V, msg, DefaultDST)) {
				t.Fatalf("slot %d: our partial differs from kyber's", s.I)
			}
			if err := scheme.VerifyPartial(pub, msg, kp); err != nil {
				t.Fatalf("kyber refuses its own partial: %v", err)
			}
			if err := VerifyBLS(pub.Eval(s.I).V, msg, kp[2:], DefaultDST); err != nil {
				t.Fatalf("we refuse kyber's partial: %v", err)
			}
			kparts = append(kparts, kp)
		}
		krec, err := scheme.Recover(pub, msg, kparts[:th], uint32(th), uint32(n))
		if err != nil {
			t.Fatal(err)
		}
		mine, err := Aggregate(partials(shares, 1<<th-1, msg, DefaultDST), th)
		if err != nil || !bytes.Equal(mine, krec) {
			t.Fatalf("aggregate differs from kyber's: %v", err)
		}
		if scheme.VerifyRecovered(pub.Commit(), msg, mine) != nil || VerifyBLS(pub.Commit(), msg, krec, DefaultDST) != nil {
			t.Fatal("a group signature does not cross-verify")
		}
		// The ahto tag: a different, valid signature that kyber's verifier refuses.
		ours, err := Aggregate(partials(shares, 1<<th-1, msg, DST), th)
		if err != nil || bytes.Equal(ours, mine) {
			t.Fatalf("the ahto tag gave the same signature as the default: %v", err)
		}
		if VerifyBLS(pub.Commit(), msg, ours, DST) != nil || scheme.VerifyRecovered(pub.Commit(), msg, ours) == nil {
			t.Fatal("the ahto-tag signature should verify with the ahto tag only")
		}
	}
}

// The hash to curve is RFC 9380 (appendix J.9.1, BLS12381G1_XMD:SHA-256_SSWU_RO_, empty
// message): the x coordinate of the point kyber's circl G1 gives under the standard's test tag.
func TestHashToCurveVector(t *testing.T) {
	const x = "052926add2207b76ca4fa57a8734416c8dc95e24501772c814278700eed6d1e4e8cf62d9c09db0fac349612b759e79a1"
	got := encodePoint(hashToG1(nil, "QUUX-V01-CS02-with-BLS12381G1_XMD:SHA-256_SSWU_RO_"))
	got[0] &= 0x1f // the compression and sign flags
	if hex.EncodeToString(got) != x {
		t.Fatalf("x = %x", got)
	}
}

// Subgroup and infinity: every point decoder refuses infinity and a point on the curve but
// outside the prime-order subgroup, and a partial that is either is refused by the ledger.
func offSubgroupG1(t *testing.T) []byte {
	t.Helper()
	p, _ := new(big.Int).SetString("1a0111ea397fe69a4b1ba7b6434bacd764774b84f38512bf6730d2a0f6b0f6241eabfffeb153ffffb9feffffffffaaab", 16)
	for x := int64(1); x < 1000; x++ {
		xb := big.NewInt(x)
		y2 := new(big.Int).Exp(xb, big.NewInt(3), p)
		y2.Add(y2, big.NewInt(4)).Mod(y2, p)
		y := new(big.Int).ModSqrt(y2, p)
		if y == nil {
			continue
		}
		// x is on the curve with this y by construction; a random curve point is in the
		// prime-order subgroup with probability about 2^-126, so it is outside it.
		b := make([]byte, g1Len)
		xb.FillBytes(b)
		b[0] |= 0x80
		return b
	}
	t.Fatal("no point found")
	return nil
}

func TestSubgroupAndInfinityRefused(t *testing.T) {
	inf1 := append([]byte{0xc0}, make([]byte, g1Len-1)...)
	inf2 := append([]byte{0xc0}, make([]byte, g2Len-1)...)
	if _, err := decodeG1(inf1); err == nil {
		t.Fatal("G1 infinity decoded")
	}
	if _, err := decodeG2(inf2); err == nil {
		t.Fatal("G2 infinity decoded")
	}
	off := offSubgroupG1(t)
	if _, err := decodeG1(off); err == nil {
		t.Fatal("a point outside the subgroup decoded")
	}
	good := encodePoint(grpSig.Point().Mul(randScalar(), nil))
	if _, err := decodeG1(good); err != nil {
		t.Fatalf("a good point was refused: %v", err)
	}
	if _, err := decodeG2(good); err == nil {
		t.Fatal("a G1 encoding decoded as G2")
	}
	if _, err := decodeG1(good[:g1Len-1]); err == nil {
		t.Fatal("a short point decoded")
	}
	if VerifyBLS(grpKey.Point().Null(), []byte("m"), good, DST) == nil {
		t.Fatal("verified under a key at infinity")
	}
	if VerifyBLS(baseG2(), []byte("m"), inf1, DST) == nil {
		t.Fatal("an infinite signature verified")
	}

	// In the ledger: a partial at infinity, or off the subgroup, with a valid credential
	// signature, is refused and not stored.
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	h.dkg(3, idx)
	h.derive(idx)
	id := h.request(0, Action{Method: "m", Expiry: h.now + 3600}, h.now+1)
	for k, bad := range [][]byte{inf1, off} {
		h.add(1, h.rawPartial(1, id, bad, h.nodes[1].CredKey, PartialDomain), h.now+2+int64(k))
	}
	if n := len(h.ledger().Counted(id)); n != 0 {
		t.Fatalf("%d bad partials counted", n)
	}
	if len(h.ledger().Refused) != 2 {
		t.Fatalf("refusals: %v", h.ledger().Refused)
	}
	h.agree()
}

// rawPartial is a partial entry for holder i with the given partial bytes, its credential
// signature made under domain.
func (h *net) rawPartial(i int, id [32]byte, partial, _ []byte, domain string) p2p.Draft {
	l := h.ledger()
	sig, err := p2p.SignDomain(h.nodes[i].Cred, domain, PartialCredMsg(netName, id, l.cur.Epoch, l.cur.GroupKeyID, partial))
	if err != nil {
		h.t.Fatal(err)
	}
	hdr := new(w).raw(id[:]).u64(l.cur.Epoch).u16(h.nodes[i].Slot).out()
	dr, err := draft(KindPartial, hdr, new(w).raw(partial).bytes(sig).out(), 0)
	if err != nil {
		h.t.Fatal(err)
	}
	return dr
}

// Domain tag: a credential signature made for another use is refused as a partial's.
func TestDomainTag(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	h.dkg(3, idx)
	h.derive(idx)
	id := h.request(0, Action{Method: "m", Expiry: h.now + 3600}, h.now+1)
	pl, _ := h.ledger().Payload(id)
	dg := payloadDigest(pl)
	partial := PartialSign(h.nodes[1].Share, dg[:], DST)
	for k, dom := range []string{"ahto/signin/v2\n", ceremonyDomain, "ahto-partial-cred-v0", ""} {
		h.add(1, h.rawPartial(1, id, partial, nil, dom), h.now+2+int64(k))
	}
	// A guardian-quorum style signature: Ed25519 over the raw bytes with an ahto-gdn tag.
	l := h.ledger()
	raw := ed25519.Sign(h.nodes[1].Cred.(ed25519.PrivateKey), append([]byte("ahto-gdn"), PartialCredMsg(netName, id, l.cur.Epoch, l.cur.GroupKeyID, partial)...))
	hdr := new(w).raw(id[:]).u64(l.cur.Epoch).u16(1).out()
	dr, _ := draft(KindPartial, hdr, new(w).raw(partial).bytes(raw).out(), 0)
	h.add(1, dr, h.now+10)
	if len(h.ledger().Counted(id)) != 0 || len(h.ledger().Refused) != 5 {
		t.Fatalf("counted %d, refused %v", len(h.ledger().Counted(id)), h.ledger().Refused)
	}
	// The same partial under the right domain counts.
	h.partial(1, id, h.now+11)
	if len(h.ledger().Counted(id)) != 1 {
		t.Fatal("the right domain was refused")
	}
	h.agree()
}

// Sizes against maxFieldV2 (1024, logv2.go:146), and times, per shape.
func TestSizesAndTimes(t *testing.T) {
	const maxFieldV2 = 1024
	for _, sh := range [][2]int{{3, 2}, {5, 3}, {9, 5}, {17, 9}, {32, 17}} {
		n, th := sh[0], sh[1]
		spec := &Spec{T: th, Epoch: 1}
		for i := range n {
			spec.Holders = append(spec.Holders, Holder{Slot: uint16(i), Person: "person-" + string(rune('a'+i%26)), Cred: make([]byte, 33), KEM: encodePoint(grpSig.Point().Mul(randScalar(), nil))})
		}
		var id [32]byte
		start := time.Now()
		d, err := NewDeal(id, spec, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		deal := time.Since(start)
		body := d.encode()
		commits, shares := len(d.Commits)*g2Len, len(d.Cts)*scalarLen+g1Len
		open := len(spec.encode())
		t1 := time.Now()
		_ = popVerify(id, 1, 0, d.Commits[0], d.Pop)
		for j := range n {
			_ = checkShare(d.Commits, uint16(j), d.plain[uint16(j)])
		}
		verify := time.Since(t1)
		over := ""
		if commits > maxFieldV2 {
			over = " (commitments exceed one field)"
		}
		t.Logf("n=%d t=%d: deal body %d B in %d fields (commitments %d B, masked shares %d B), open spec %d B in %d fields, make %v, verify one deal %v%s",
			n, th, len(body), (len(body)+maxChunk-1)/maxChunk+1, commits, shares, open, (open+maxChunk-1)/maxChunk+1, deal.Round(time.Millisecond), verify.Round(time.Millisecond), over)
		if _, err := fields(make([]byte, 100), body); err != nil {
			t.Fatalf("n=%d t=%d: a deal does not fit in 7 fields: %v", n, th, err)
		}
		if _, err := fields(make([]byte, 100), spec.encode()); err != nil && n <= 32 {
			t.Fatalf("n=%d t=%d: the opening does not fit in 7 fields: %v", n, th, err)
		}
	}
	shares, pub := trusted(5, 3)
	msg := []byte("m")
	t1 := time.Now()
	sig := PartialSign(shares[0].V, msg, DST)
	sign := time.Since(t1)
	t1 = time.Now()
	_ = VerifyBLS(pub.Eval(0).V, msg, sig, DST)
	ver := time.Since(t1)
	parts := partials(shares, 0b111, msg, DST)
	t1 = time.Now()
	gs, _ := Aggregate(parts, 3)
	agg := time.Since(t1)
	t.Logf("partial %d B: sign %v, verify %v; group signature %d B: aggregate 3 %v; group key %d B; scalar %d B",
		len(sig), sign.Round(time.Microsecond), ver.Round(time.Microsecond), len(gs), agg.Round(time.Microsecond), g2Len, scalarLen)
	var _ kyber.Point
}
