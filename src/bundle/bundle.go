// Package bundle is the publisher side of downloadable crawl results (atlas/rfc/0044, Part B):
// it describes a lake as a signed manifest of content-addressed files and uploads it to an
// S3-compatible bucket in an order that never shows a reader a half-published bundle.
//
// Bucket layout:
//
//	objects/<sha256[:2]>/<sha256>        every file of every bundle, named by its content
//	<prefix>/<id>/manifest.json          the file list, one entry per lake file
//	<prefix>/<id>/manifest.sig           ed25519 signature over the manifest bytes
//	<prefix>/latest.json                 the pointer to the newest id (its signature is embedded
//	                                     in the file), written last
package bundle

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/lakedir"
)

// Kinds and versions of the two documents. A reader refuses a V it does not know.
const (
	KindManifest = "ahto.crawl.bundle"
	KindLatest   = "ahto.crawl.latest"
	V            = 1
)

// Signature domains: a signature over one document cannot pass for another.
const (
	DomainManifest = "ahto/crawl-bundle/v1\n"
	DomainLatest   = "ahto/crawl-latest/v1\n"
)

// File is one lake file of the bundle. Its object key is ObjectKey(SHA256).
type File struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Manifest is manifest.json.
type Manifest struct {
	Kind                 string    `json:"kind"`
	V                    int       `json:"v"`
	Name                 string    `json:"name"`
	Source               string    `json:"source,omitempty"`
	SourceCommit         string    `json:"source_commit,omitempty"`
	CrawledAt            time.Time `json:"crawled_at"`
	AhtoVersion          string    `json:"ahto_version"`
	StorageSchemaVersion int       `json:"storage_schema_version"`
	LakeFormat           int       `json:"lake_format"`
	BytesTotal           int64     `json:"bytes_total"`
	RowsTotal            int64     `json:"rows_total"`
	Files                []File    `json:"files"`
	// LakeManifest is the lake's own manifest file, a path in Files.
	LakeManifest string `json:"lake_manifest"`
}

// Latest is latest.json: where the newest manifest of a prefix is.
type Latest struct {
	Kind           string    `json:"kind"`
	V              int       `json:"v"`
	Name           string    `json:"name"`
	ID             string    `json:"id"`
	Manifest       string    `json:"manifest"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	BytesTotal     int64     `json:"bytes_total"`
	PublishedAt    time.Time `json:"published_at"`
}

// Meta is what a lake cannot say about itself.
type Meta struct {
	Name         string
	Source       string
	SourceCommit string
	AhtoVersion  string
	CrawledAt    time.Time
}

// ObjectKey is where the content with this sha256 lives in the bucket.
func ObjectKey(sha256hex string) string {
	return "objects/" + sha256hex[:2] + "/" + sha256hex
}

// Build describes the lake in dir at its current manifest lm: its data files and seen
// indexes, the lake manifest, the pointer to it and the marker. Every file is read once to
// hash it. A name that escapes the lake, or a file whose size is not the one the lake
// manifest records, is an error: such a lake would not verify for a reader either.
func Build(dir string, lm lake.Manifest, meta Meta) (Manifest, error) {
	if meta.Name == "" {
		return Manifest{}, errors.New("bundle: a name is required")
	}
	if lm.Seq == 0 {
		return Manifest{}, errors.New("bundle: the lake has no published manifest yet; crawl first")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Manifest{}, err
	}
	defer func() { _ = root.Close() }()
	want := map[string]int64{}
	for _, files := range lm.Tables {
		for _, f := range files {
			want[f.Path] = f.Bytes
		}
	}
	lakeManifest := "manifest/" + lakedir.ManifestName(lm.Seq)
	names := append(lm.Names(), lakedir.Marker, lakedir.Current, lakeManifest)
	slices.Sort(names)
	names = slices.Compact(names)
	m := Manifest{
		Kind: KindManifest, V: V, Name: meta.Name, Source: meta.Source, SourceCommit: meta.SourceCommit,
		CrawledAt: meta.CrawledAt.UTC(), AhtoVersion: meta.AhtoVersion,
		StorageSchemaVersion: lm.SchemaVersion, LakeFormat: lm.Format, LakeManifest: lakeManifest,
	}
	for table := range lm.Tables {
		m.RowsTotal += lm.Rows(table)
	}
	for _, name := range names {
		f, err := root.Open(name)
		if err != nil {
			return Manifest{}, fmt.Errorf("bundle: %s: %w", name, errors.Unwrap(err))
		}
		sum, n, err := digest.Reader(f)
		_ = f.Close()
		if err != nil {
			return Manifest{}, fmt.Errorf("bundle: %s: %w", name, err)
		}
		if w, ok := want[name]; ok && w != n {
			return Manifest{}, fmt.Errorf("bundle: %s is %d bytes, the lake manifest says %d", name, n, w)
		}
		m.Files = append(m.Files, File{Path: name, Bytes: n, SHA256: sum})
		m.BytesTotal += n
	}
	return m, nil
}

// Encode is the bytes of the manifest as published and signed.
func (m Manifest) Encode() ([]byte, error) { return json.MarshalIndent(m, "", " ") }

// sigFile is the content of a .sig file.
type sigFile struct {
	V     int    `json:"v"`
	Alg   string `json:"alg"`
	KeyID string `json:"key_id"`
	Sig   string `json:"sig"`
}

// KeyID names a public key in a signature: the first 8 bytes of its sha256, hex.
func KeyID(pub ed25519.PublicKey) string { return digest.Hex(8, pub) }

// Sign is the .sig file for body under a domain: ed25519 over domain then body.
func Sign(priv ed25519.PrivateKey, domain string, body []byte) ([]byte, error) {
	sig := ed25519.Sign(priv, append([]byte(domain), body...))
	pub, _ := priv.Public().(ed25519.PublicKey)
	return json.Marshal(sigFile{V: 1, Alg: "ed25519", KeyID: KeyID(pub), Sig: base64.StdEncoding.EncodeToString(sig)})
}

// ErrBadSignature is returned by Verify for a signature that does not check against any key.
var ErrBadSignature = errors.New("bundle: the signature does not match the document")

// Verify checks a .sig file for body against the trusted keys. A reader holds the keys; the
// bucket does not.
func Verify(trusted []ed25519.PublicKey, domain string, body, sig []byte) error {
	var s sigFile
	if err := json.Unmarshal(sig, &s); err != nil || s.V != 1 || s.Alg != "ed25519" {
		return errors.New("bundle: unreadable signature file")
	}
	raw, err := base64.StdEncoding.DecodeString(s.Sig)
	if err != nil {
		return errors.New("bundle: unreadable signature file")
	}
	msg := append([]byte(domain), body...)
	for _, k := range trusted {
		if KeyID(k) == s.KeyID && ed25519.Verify(k, msg, raw) {
			return nil
		}
	}
	return ErrBadSignature
}

// Prefix cleans a bucket prefix: no leading or trailing slash, no dot segments.
func Prefix(p string) (string, error) {
	p = strings.Trim(p, "/")
	if p == "" {
		return "", errors.New("bundle: a prefix is required")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "\\ \t") {
			return "", fmt.Errorf("bundle: prefix %q has an unusable segment", p)
		}
	}
	return p, nil
}

// signedLatest is latest.json. The pointer and its signature are one object, so a reader can
// never pair a new pointer with an old signature: Payload is the JSON of a Latest.
type signedLatest struct {
	V       int    `json:"v"`
	Payload []byte `json:"payload"`
	Alg     string `json:"alg"`
	KeyID   string `json:"key_id"`
	Sig     string `json:"sig"`
}

// SignLatest is the bytes of latest.json for l.
func SignLatest(priv ed25519.PrivateKey, l Latest) ([]byte, error) {
	payload, err := json.Marshal(l)
	if err != nil {
		return nil, err
	}
	raw, err := Sign(priv, DomainLatest, payload)
	if err != nil {
		return nil, err
	}
	var s sigFile
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return json.Marshal(signedLatest{V: 1, Payload: payload, Alg: s.Alg, KeyID: s.KeyID, Sig: s.Sig})
}

// VerifyLatest checks latest.json against the trusted keys and returns the pointer.
func VerifyLatest(trusted []ed25519.PublicKey, data []byte) (Latest, error) {
	var s signedLatest
	if err := json.Unmarshal(data, &s); err != nil || s.V != 1 {
		return Latest{}, errors.New("bundle: unreadable latest.json")
	}
	sig, _ := json.Marshal(sigFile{V: 1, Alg: s.Alg, KeyID: s.KeyID, Sig: s.Sig})
	if err := Verify(trusted, DomainLatest, s.Payload, sig); err != nil {
		return Latest{}, err
	}
	var l Latest
	if err := json.Unmarshal(s.Payload, &l); err != nil || l.Kind != KindLatest || l.V > V {
		return Latest{}, errors.New("bundle: latest.json is not a pointer this ahto reads")
	}
	return l, nil
}
