---
kind: study
number: 25
title: Hardware keys and the authenticators policy
status: done
date: 2026-11-28
public: false
summary: "Done for RFC 0014 chunk h. Log entries are now signed through crypto.Signer alone, so a P-256 key in the Secure Enclave or a TPM signs as a key in memory does. A network can list the authenticators (by AAGUID) its passkeys may come from and refuse synced passkeys, checked when a passkey binds and at every sign-in, at 0 allocations. Attestation statements other than none are not verified: without trust anchors the AAGUID is the authenticator's own word, and the record says so."
---

## What was asked

RFC 0014 chunk h is hardware keys. Its test plan was:

- a P-256 key from the Secure Enclave signs entries;
- an AAGUID policy refuses an unlisted authenticator, and a synced passkey when it is set.

The owner's wider ask is an enterprise identity that never logs a person out and is
key-based only, so the policy has to hold at every sign-in, not only when a passkey is
first added.

## What was found (2026-11-28)

### Signing assumed the key was in memory

`seal` switched on the private key's Go type: an `ed25519.PrivateKey` signed directly,
an `*ecdsa.PrivateKey` was signed with `ecdsa.Sign` and normalised to low s. A key held
by the Secure Enclave, a TPM or a PKCS #11 token is none of those. Such keys reach Go
only as a `crypto.Signer`: `Public()` and `Sign(rand, digest, opts)`. For ECDSA keys,
`Sign` returns an ASN.1 DER `SEQUENCE { r, s }` (Go `crypto/ecdsa`, `PrivateKey.Sign`),
and the hardware does not promise low s. Apple's Secure Enclave keys are P-256 only
(CryptoKit `SecureEnclave.P256`), which is why key type 2 is P-256.

### What WebAuthn gives the server about an authenticator

From WebAuthn Level 3 (https://www.w3.org/TR/webauthn-3/, read 2026-11-28):

- **§6.1 Authenticator Data.** Bit 3 of the flags is BE (backup eligible), bit 4 is BS
  (backed up, the credential is synced). Both are in the authenticator data of every
  ceremony, so a passkey that syncs after it was registered reports BS at its next
  sign-in.
- **§6.5.1 Attested Credential Data.** The AAGUID, 16 bytes, names the authenticator's
  model. It is only in the registration's attested credential data.
- **§6.5.2 Attestation Statement Formats** and **§8.7 None.** With `none` there is no
  statement, and nothing vouches for the AAGUID.
- **§8.2 Packed.** With an `x5c` chain, the statement is a signature by a certificate
  that chains to the maker's root. Without `x5c` it is self attestation, a signature by
  the credential's own key, which proves only that the authenticator holds that key.
- **§5.4.7 Attestation Conveyance** has an `enterprise` value, which lets an
  authenticator a company issued send an attestation that names the device.

The roots that make an `x5c` chain mean something come from each maker or from the FIDO
Alliance Metadata Service (https://fidoalliance.org/metadata/). ahto ships neither, and
taking MDS means a signed download and a trust decision per network.

## What was decided and why

- **Sign through `crypto.Signer` alone.** One path for every key, in memory or not. A P-256
  signature arrives as DER and becomes the entry's r‖s with low s, so the wire format and
  the replicas' check are unchanged. A signer that returns something that is not DER
  seals nothing. Trade-off: one DER parse per P-256 entry, which costs nothing next to the
  signature itself.
- **The policy is a log entry, kind 23.** Like every rule of the network it replicates
  with the log and every node checks the same thing. The last entry wins; an empty list
  allows any authenticator. It is at most 64 AAGUIDs, which fits one field and covers the
  authenticators a company would allow.
- **Check at bind and at every sign-in.** A policy can change after a passkey bound, and a
  passkey can sync after it bound. The sign-in check reads the AAGUID the log kept and the
  BE and BS bits of that ceremony, so the policy holds at once without revoking anything.
  `AdmitPasskey` makes no allocation; sign-in is a hot path.
- **A self-lockout is refused.** An admin cannot set a policy that refuses the passkey
  they are signed in with. An admin signed in with a device key is not bound by it.
- **Attestation is not verified, and the record says so.** Verifying `packed` without
  roots would be a check that looks like a guarantee and is not one. The doc comment on
  `webauthn.go`, RFC 0014 and this study say the AAGUID and the BS bit are the
  authenticator's own word. The policy still stops mistakes, consumer authenticators and
  synced passkeys from ordinary platforms, which is what it is for until trust anchors
  exist.

## What was built

Four commits on `raft-h`, each with its test:

| Commit | What | Test |
|---|---|---|
| 9370c06 | Entries signed through `crypto.Signer` alone | `TestV2HardwareSigner` |
| 143f09c | The authenticators entry and `Snapshot.AdmitPasskey` | `TestAuthenticators` |
| 2ba8823 | Sign-in and registration check the policy | `TestPasskeyAuthenticators` |
| f3f057b | `NetworkPolicy.authenticators`, read, set and audited | `TestNetworkPolicyAuthenticators` |

RFC 0014, "Built: chunk h", has what each test proves and what is left open: attestation
trust (admin trust anchors for `packed` and `tpm`, enterprise attestation), a node key
loaded from the Secure Enclave or a TPM (a cgo or TPM library decision), a console screen
(ahto-ui), and ML-DSA.
