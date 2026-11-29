package identity

import (
	"bytes"
	"crypto/x509"
	"encoding/asn1"
	"slices"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// idFidoAAGUID is id-fido-gen-ce-aaguid, the extension a packed attestation certificate
// names its authenticator's AAGUID in (§8.2.1).
var idFidoAAGUID = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 45724, 1, 1, 4}

// attestationAlgs maps a packed statement's COSE alg to the signature it is checked as.
var attestationAlgs = map[int64]x509.SignatureAlgorithm{
	-7: x509.ECDSAWithSHA256, -35: x509.ECDSAWithSHA384, -36: x509.ECDSAWithSHA512,
	-257: x509.SHA256WithRSA, -8: x509.PureEd25519,
}

var errUnattested = status.Error(codes.PermissionDenied, "the network requires an attested passkey: create it with attestation direct, by an authenticator whose maker the network trusts")

// packed verifies a packed attestation statement with a certificate chain (§8.2 Packed
// Attestation Statement Format, the verification procedure) over authData and the client
// data hash, and is the RootTag of the network root the chain ends at: the top
// certificate is a root's key or signed by one. Self attestation proves nothing about the
// authenticator and is refused. Every certificate is read at now. Enterprise attestation
// (§5.4.7) is not served.
func packed(stmt cbor.RawMessage, auth []byte, cdHash [32]byte, aaguid [16]byte, roots [][]byte, now time.Time) (uint64, error) {
	var st struct {
		Alg int64    `cbor:"alg"`
		Sig []byte   `cbor:"sig"`
		X5c [][]byte `cbor:"x5c"`
	}
	if err := cborDec.Unmarshal(stmt, &st); err != nil {
		return 0, status.Error(codes.InvalidArgument, "a packed statement is CBOR of alg, sig and x5c")
	}
	alg, ok := attestationAlgs[st.Alg]
	if !ok || len(st.X5c) == 0 {
		return 0, errUnattested
	}
	chain := make([]*x509.Certificate, len(st.X5c))
	for i, der := range st.X5c {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return 0, status.Error(codes.InvalidArgument, "an attestation certificate is not DER X.509")
		}
		if now.Before(c.NotBefore) || now.After(c.NotAfter) {
			return 0, status.Error(codes.PermissionDenied, "an attestation certificate is not valid now")
		}
		chain[i] = c
	}
	leaf := chain[0]
	if err := attestationLeaf(leaf, aaguid); err != nil {
		return 0, err
	}
	if leaf.CheckSignature(alg, slices.Concat(auth, cdHash[:]), st.Sig) != nil {
		return 0, status.Error(codes.Unauthenticated, "the attestation signature does not verify")
	}
	for i := range len(chain) - 1 {
		if chain[i].CheckSignatureFrom(chain[i+1]) != nil {
			return 0, status.Error(codes.PermissionDenied, "the attestation chain is broken")
		}
	}
	top := chain[len(chain)-1]
	for _, r := range roots {
		if len(r) == 0 {
			continue
		}
		if bytes.Equal(top.RawSubjectPublicKeyInfo, r) {
			return p2p.RootTag(r), nil
		}
		if pub, err := x509.ParsePKIXPublicKey(r); err == nil && (&x509.Certificate{PublicKey: pub}).CheckSignature(top.SignatureAlgorithm, top.RawTBSCertificate, top.Signature) == nil {
			return p2p.RootTag(r), nil
		}
	}
	return 0, status.Error(codes.PermissionDenied, "the passkey's attestation does not chain to a root the network trusts")
}

// attestationLeaf checks the attestation certificate's requirements (§8.2.1): version 3,
// OU "Authenticator Attestation", not a CA, and the AAGUID extension, when present, not
// critical and the authenticator's.
func attestationLeaf(c *x509.Certificate, aaguid [16]byte) error {
	if c.Version != 3 || !slices.Contains(c.Subject.OrganizationalUnit, "Authenticator Attestation") || c.IsCA {
		return status.Error(codes.PermissionDenied, "the attestation certificate is not an authenticator's (version 3, OU Authenticator Attestation, not a CA)")
	}
	for _, e := range c.Extensions {
		if !e.Id.Equal(idFidoAAGUID) {
			continue
		}
		var v []byte
		if rest, err := asn1.Unmarshal(e.Value, &v); err != nil || len(rest) > 0 || e.Critical || !bytes.Equal(v, aaguid[:]) {
			return status.Error(codes.PermissionDenied, "the attestation certificate names another authenticator")
		}
	}
	return nil
}
