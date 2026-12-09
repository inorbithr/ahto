package objstore

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestTokenCredentialsSecretIsSHA256HexOfToken(t *testing.T) {
	const token = "fake-token-value-for-tests"
	sum := sha256.Sum256([]byte(token))
	c, err := TokenCredentials("fake-key-id", token)
	if err != nil {
		t.Fatal(err)
	}
	if c.AccessKeyID != "fake-key-id" || c.SecretAccessKey != hex.EncodeToString(sum[:]) || c.SessionToken != "" {
		t.Errorf("credentials %+v", c)
	}
	// Known vector: sha256("abc").
	c, _ = TokenCredentials("id", "abc")
	if c.SecretAccessKey != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Errorf("secret %s", c.SecretAccessKey)
	}
	for _, in := range [][2]string{{"", "t"}, {"id", ""}} {
		if _, err := TokenCredentials(in[0], in[1]); err == nil {
			t.Errorf("%v accepted", in)
		}
	}
}

func TestTokenCredentialsErrorsHideValues(t *testing.T) {
	_, err := TokenCredentials("", "fake-token-value-for-tests")
	if err == nil || strings.Contains(err.Error(), "fake-token-value-for-tests") {
		t.Errorf("error %v", err)
	}
}
