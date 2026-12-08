package objstore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// TokenCredentials is the S3 key pair of a Cloudflare R2 API token: the access key id is the
// token's id and the secret access key is the hex SHA-256 of the token value (Cloudflare R2
// docs, developers.cloudflare.com/r2/api/tokens/, read 2026-12-08). The pair reaches exactly
// what the token is allowed on its bucket. It is computed from the inputs on every call, so
// nothing is stored, and neither value is ever put in an error. The REST route for temporary,
// narrower credentials is not used: it refuses Object Read and Write tokens (#897).
func TokenCredentials(accessKeyID, token string) (Credentials, error) {
	if accessKeyID == "" || token == "" {
		return Credentials{}, errors.New("objstore: the token's access key id and the token are required")
	}
	sum := sha256.Sum256([]byte(token))
	return Credentials{AccessKeyID: accessKeyID, SecretAccessKey: hex.EncodeToString(sum[:])}, nil
}
