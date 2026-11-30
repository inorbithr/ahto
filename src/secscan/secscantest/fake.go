// Package secscantest holds the fake secrets the tests of the code scan plant.
//
// They are put together at run time, so no file of the repository holds one whole: a
// secret scanner on the repository (GitHub push protection, or ahto's own) finds nothing
// to stop.
package secscantest

import "strings"

// Fake returns a fake secret per rule id of src/secscan.
func Fake() map[string]string {
	body := strings.Repeat("MIIEvQIBADANBgkqhkiG9w0BAQEFAASC", 3)
	return map[string]string{
		"aws-access-key":          "AK" + "IA" + "Q3ZRBN4W7XKT2LMJ",
		"aws-secret-access-key":   "wJ8rXq" + "2LmN5t" + "Vb7KcZ9" + "pYh3Fd6" + "Gs1Ra4W" + "e0Tu8Io",
		"github-pat":              "gh" + "p_" + "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3z5A",
		"github-oauth":            "gh" + "o_" + "Zq8Wx7Ec6Rv5Tb4Yn3Um2Ik1Ol0Pa9Sd8Fg7H",
		"github-fine-grained-pat": "github" + "_pat_" + "11ABCDEFG0" + strings.Repeat("aZ9bY8cX7dW6", 6) + "eV5fU4gT3h",
		"private-key":             "-----BEGIN " + "RSA PRIVATE KEY-----\n" + body + "\n" + body + "\n-----END RSA PRIVATE KEY-----",
		"slack-bot-token":         "xo" + "xb-" + "1234567890123-9876543210987-AbCdEfGhIjKlMnOpQrStUvWx",
		"anthropic-key":           "sk-" + "ant-" + "api03-" + strings.Repeat("Qw3rTy7uIo9pAs2dFg", 5) + "Hj4kLz8xCv5" + "AA",
		"google-api-key":          "AI" + "za" + "SyD4f7Gh2Jk9Lm3Np6Qr8St1Uv5Wx0Yz7Ab",
		"generic-secret":          "Zt7" + "qP2mX9vL4kR8wN3c",
	}
}

// Leaks says which fake secret text holds, whole or its last 12 characters, empty when none.
func Leaks(text string) string {
	for id, v := range Fake() {
		if strings.Contains(text, v) || strings.Contains(text, v[len(v)-12:]) {
			return id
		}
	}
	return ""
}
