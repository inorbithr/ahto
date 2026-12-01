package query

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/lake"
)

// Client SQL never reads an email address (atlas/adr/0028). Hiding them in the answer
// alone is not enough: reverse(author_email) or hex(author_email) is no longer an
// address when the answer is checked. So client SQL runs over a shadow of each table
// that holds addresses (shadow): an address becomes the first 16 hex characters of its
// salted SHA-256, the same for the same address in every table, so a client can still
// count, group and join authors; the text and raw bytes that may hold an address pass
// through masked before the client's SQL sees them.

// hashed is an email column the shadow hashes; other columns name masked's type.
const hashed = "hash"

// shadowed are the tables that hold email addresses and how the shadow changes each
// column that may hold one. signature and extra_headers hold a kind and header names.
var shadowed = []struct {
	table string
	cols  [][2]string // column, hashed or the type masked hides addresses of
}{
	{lake.TableCommits, [][2]string{
		{"author_email", hashed}, {"committer_email", hashed},
		{"author_raw", "BLOB"}, {"committer_raw", "BLOB"}, {"message_raw", "BLOB"},
		{"message", "VARCHAR"},
	}},
	{lake.TableTags, [][2]string{
		{"tagger_email", hashed}, {"tagger_raw", "BLOB"}, {"message_raw", "BLOB"}, {"message", "VARCHAR"},
	}},
	{lake.TablePathChanges, [][2]string{{"author_email", hashed}, {"subject", "VARCHAR"}}},
	// Already trimmed and lowercase, so its hash is the one of commits.
	{lake.TableAuthorLogins, [][2]string{{"author_email", hashed}}},
}

// shadow is the WITH clause that puts the shadow of each table that holds addresses,
// and that the engine has, in place of the table for the SELECT after it. Its CTEs are
// NOT MATERIALIZED, so DuckDB still pushes filters and the columns read into the scan.
// It holds the salt: no error or log may carry it.
func (e *Engine) shadow() string {
	var ctes []string
	for _, t := range shadowed {
		if _, ok := e.views[t.table]; !ok {
			continue
		}
		items := make([]string, len(t.cols))
		for i, c := range t.cols {
			col := duckdb.QuoteName(c[0])
			if c[1] == hashed {
				items[i] = hashEmailSQL(col)
			} else {
				items[i] = masked(col, c[1])
			}
		}
		name := duckdb.QuoteName(t.table)
		ctes = append(ctes, fmt.Sprintf("%s AS NOT MATERIALIZED (SELECT * REPLACE (%s) FROM %s)", name, strings.Join(items, ", "), name))
	}
	if len(ctes) == 0 {
		return ""
	}
	return "WITH " + strings.Join(ctes, ", ") + " "
}

// hashEmailSQL is the SQL item that puts the hash of the address in the column c in its
// place: the first 16 hex characters of the SHA-256 of the salt and the trimmed, lower
// case address. An empty or blank one stays as it is and NULL stays NULL.
func hashEmailSQL(c string) string {
	return fmt.Sprintf("CASE WHEN trim(%s) = '' THEN %s ELSE left(sha256(%s || lower(trim(%s))), 16) END AS %s",
		c, c, duckdb.QuoteText(emailSalt()), c, c)
}

// emailSalt is the secret this install mixes into each email address before it hashes
// it (hashEmailSQL): 64 hex characters from the file private/email-salt in the data
// folder, made on first use, so a hash stays the same across restarts and a client
// cannot hash a guessed address to find it. Without a data folder, when the file cannot
// be made or read, and in tests, it is random for this process: the hashes still hide
// the addresses but change at each start.
var emailSalt = sync.OnceValue(func() string {
	if dir := datadir.Join("private"); dir != "" && !testing.Testing() {
		if s, err := loadSalt(filepath.Join(dir, "email-salt")); err == nil {
			return s
		}
	}
	return newSalt()
})

func newSalt() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go 1.24)
	return hex.EncodeToString(b)
}

// loadSalt reads the salt in path, writing a new one first when there is none. Its
// folder is made private (datadir.Private). Of two processes that start at once, one
// writes the salt and the other reads it.
func loadSalt(path string) (string, error) {
	if err := datadir.Private(filepath.Dir(path)); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	name := filepath.Base(path)
	if err := atomicfile.WriteOnce(root, name, []byte(newSalt()+"\n")); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	b, err := root.ReadFile(name)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if _, err := hex.DecodeString(s); err != nil || len(s) != 64 {
		return "", errors.New("query: the email salt is not 64 hex characters")
	}
	return s, nil
}
