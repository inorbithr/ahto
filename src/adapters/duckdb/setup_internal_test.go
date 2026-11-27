package duckdb

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters"
)

func TestStatements(t *testing.T) {
	t.Setenv("DUCK_TEST_KEY", "it's secret")
	sec := SecretSettings{
		Name: "lake", Type: "s3",
		Params:       map[string]string{"region": "eu-central-1", "scope": "s3://b"},
		SecretParams: map[string]adapters.Secret{"secret": {Env: "DUCK_TEST_KEY"}},
	}
	got, err := sec.statement()
	want := `CREATE OR REPLACE TEMPORARY SECRET "lake" (TYPE s3, region 'eu-central-1', scope 's3://b', secret 'it''s secret')`
	if err != nil || got != want {
		t.Fatalf("secret statement:\n%s\n%v", got, err)
	}
	sec.SecretParams["secret"] = adapters.Secret{Env: "DUCK_TEST_UNSET"}
	if _, err := sec.statement(); err == nil || strings.Contains(err.Error(), "it's") {
		t.Fatalf("unset secret: %v", err)
	}

	att := Attachment{Name: "pg", Path: "dbname=x", Type: "postgres", ReadOnly: true, Options: map[string]string{"secret": "s"}}
	if got, want := att.statement(), `ATTACH IF NOT EXISTS 'dbname=x' AS "pg" (TYPE postgres, READ_ONLY, secret 's')`; got != want {
		t.Fatal(got)
	}
	if got := (Attachment{Name: "o", Path: "o.duckdb"}).statement(); got != `ATTACH IF NOT EXISTS 'o.duckdb' AS "o"` {
		t.Fatal(got)
	}
	ext := Extension{Name: "h3", Install: true, Repository: "community"}
	if got := strings.Join(ext.statements(), "; "); got != "INSTALL h3 FROM community; LOAD h3" {
		t.Fatal(got)
	}
	ext.Repository = "https://example.org/ext"
	if got := ext.statements()[0]; got != "INSTALL h3 FROM 'https://example.org/ext'" {
		t.Fatal(got)
	}
}

func TestValidateSetup(t *testing.T) {
	bad := Settings{
		Extensions: []Extension{{Name: "x; DROP"}},
		Secrets: []SecretSettings{
			{Name: "a", Type: "s3", Params: map[string]string{"k": "v"}, SecretParams: map[string]adapters.Secret{"k": {Env: "E"}, "z": {}}},
			{Name: "a", Type: "bad type"},
		},
		Attach: []Attachment{{Name: "d", Path: "p", Options: map[string]string{"a b": "c"}}, {Name: "d", Path: ""}},
		Init:   []string{" "},
	}
	if got := len(bad.validateSetup()); got != 9 {
		t.Fatalf("%d problems: %v", got, bad.validateSetup())
	}
}
