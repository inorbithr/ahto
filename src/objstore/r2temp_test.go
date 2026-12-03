package objstore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTempCredentialsScope(t *testing.T) {
	var got map[string]any
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"accessKeyId":"tmpid","secretAccessKey":"tmpsecret","sessionToken":"tmptoken"}}`))
	}))
	defer srv.Close()
	c, err := TempCredentials(context.Background(), TempRequest{APIBase: srv.URL, APIToken: "cf-token", AccountID: "acct1",
		ParentAccessKeyID: "parent1", Bucket: "bkt", Prefixes: []string{"objects/", "crawls/"}, TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/accounts/acct1/r2/temp-access-credentials" || auth != "Bearer cf-token" {
		t.Errorf("path %q auth %q", path, auth)
	}
	want := map[string]any{"bucket": "bkt", "parentAccessKeyId": "parent1", "actions": []any{"HeadObject", "GetObject", "PutObject", "CreateMultipartUpload", "UploadPart", "CompleteMultipartUpload", "AbortMultipartUpload", "ListParts", "ListMultipartUploads"},
		"ttlSeconds": float64(3600), "prefixes": []any{"objects/", "crawls/"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("scope sent %v, want %v", got, want)
	}
	if c.AccessKeyID != "tmpid" || c.SecretAccessKey != "tmpsecret" || c.SessionToken != "tmptoken" {
		t.Errorf("credentials %+v", c)
	}
}

func TestTempCredentialsRefusedHidesToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"denied"}]}`))
	}))
	defer srv.Close()
	_, err := TempCredentials(context.Background(), TempRequest{APIBase: srv.URL, APIToken: "cf-token-secret", AccountID: "a",
		ParentAccessKeyID: "p", Bucket: "b", Prefixes: []string{"x/"}, TTL: time.Minute})
	if err == nil || !strings.Contains(err.Error(), "denied") || strings.Contains(err.Error(), "cf-token-secret") {
		t.Fatalf("err %v", err)
	}
	if _, err := TempCredentials(context.Background(), TempRequest{APIToken: "t", AccountID: "a", ParentAccessKeyID: "p", Bucket: "b", Prefixes: []string{"x/"}, TTL: 8 * 24 * time.Hour}); err == nil {
		t.Error("ttl over 7 days accepted")
	}
}
