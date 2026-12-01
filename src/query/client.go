package query

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	driver "github.com/duckdb/duckdb-go/v2"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/runs"
)

// Client SQL (Select, SelectEach, SelectArrow) runs on an engine of its own whose views
// hide email addresses before the query sees them, not only in its output (security pass
// of 2026-12-01). Hiding them in the output alone let an expression over an address
// carry it out: replace(author_email, '@', ' at ') or to_base64(author_email::BLOB) is
// no longer an address, so the output mask did not see it. The built-ins and the CLI
// keep the engine with the addresses (Open).
//
// In the client's views:
//   - an email column (a VARCHAR whose name holds "email") is a salted hash, "hidden:"
//     and 16 hex digits, the same for the same address (in any case) for the life of the
//     process, so GROUP BY and joins on it still work, and no address can be read back;
//   - the raw bytes of a person (author_raw, committer_raw, tagger_raw) are NULL;
//   - free text (textColumns) has each address replaced by HiddenEmail, and a raw message
//     (message_raw, text_raw) that holds an '@' is NULL;
//   - every other lake column (an id, a path, a name: plainColumns) is as it is, so a
//     filter on it still reaches the Parquet scan;
//   - a column of a run view or of a derived table (fn_) is masked by its type, as the
//     output is (masked), except an email column, which is the hash.
//
// TestClientColumns fails for a lake column that is in neither list, so a new column is
// classified when it is added.

// emailSalt keys the hash of an email column; it is new in every process.
var emailSalt = func() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go 1.24)
	return hex.EncodeToString(b)
}()

// textColumns are the lake columns of free text, which may hold an address anywhere.
var textColumns = map[string]bool{
	"message": true, "extra_headers": true, "signature": true, "subject": true, "text": true, "doc": true,
	"summary": true, "details": true, "description": true, "required_action": true, "author_name": true,
	"committer_name": true, "tagger_name": true, "display_name": true, "url": true, "error": true,
	"identity_key": true, "message_raw": true, "text_raw": true,
}

// personRaw are the raw bytes of a person: name and address together.
var personRaw = map[string]bool{"author_raw": true, "committer_raw": true, "tagger_raw": true}

// plainColumns are the lake columns that hold no address: ids, hashes, paths, names of
// code, versions and kinds.
var plainColumns = map[string]bool{
	"advisory_id": true, "ahto_version": true, "alias": true, "aliases": true, "blob_oid": true, "body_hash": true,
	"branch": true, "callee": true, "catalog_version": true, "commit": true, "commit_oid": true, "container": true,
	"created_run": true, "cve": true, "cwes": true, "date_added": true, "due_date": true, "ecosystem": true,
	"ecosystems": true, "encoding": true, "etag": true, "event": true, "feed": true, "fetched_oid": true,
	"first_run": true, "from_version": true, "fsck_flags": true, "git_version": true, "gitmodules_blob_oid": true,
	"grp": true, "head_state": true, "head_target": true, "host": true, "import_path": true, "kind": true,
	"language": true, "lfs_oid": true, "linguist_version": true, "login": true, "mode": true, "model": true,
	"name": true, "name_raw": true, "new_mode": true, "new_oid": true, "object_format": true, "oid": true,
	"old_mode": true, "old_oid": true, "package": true, "packages": true, "parent_oid": true, "parser": true,
	"path": true, "path_raw": true, "peeled_oid": true, "product": true, "purl": true, "qualifier": true,
	"range_type": true, "ransomware": true, "related": true, "remote_id": true, "removed_run": true, "repo": true,
	"repo_id": true, "resolution": true, "role": true, "run_id": true, "scheme": true, "score_date": true,
	"selection": true, "severity": true, "snapshot_id": true, "source": true, "status": true,
	"symlink_target": true, "tag_oid": true, "target_oid": true, "target_type": true, "to_version": true,
	"tree_oid": true, "type": true, "value": true, "vector": true, "vendor": true, "version": true,
}

// emailColumn is whether a column of type typ named name holds an address by its name.
func emailColumn(name, typ string) bool {
	return typ == "VARCHAR" && strings.Contains(strings.ToLower(name), "email")
}

// hashedEmail is the select expression of email column c (quoted): NULL stays NULL.
func hashedEmail(c string) string {
	return fmt.Sprintf("'hidden:' || left(sha256(%s || lower(trim(%s))), 16) AS %s", duckdb.QuoteText(emailSalt), c, c)
}

// clientMask is the select expression of column name of type typ in a client's view, or
// "" when it stays as it is. With known, name is a lake column classified above; without,
// the column is masked by its type.
func clientMask(name, typ string, known bool) string {
	c := duckdb.QuoteName(name)
	switch {
	case emailColumn(name, typ):
		return hashedEmail(c)
	case personRaw[name]:
		return fmt.Sprintf("CAST(NULL AS %s) AS %s", typ, c)
	case known && !textColumns[name]:
		return ""
	case plainType.MatchString(typ):
		return ""
	}
	return masked(c, typ)
}

// maskedView is sel with each column of cols (name and SQL type) masked by clientMask.
func maskedView(sel string, cols [][2]string, known bool) string {
	var repl []string
	for _, col := range cols {
		if m := clientMask(col[0], col[1], known); m != "" {
			repl = append(repl, m)
		}
	}
	if len(repl) == 0 {
		return sel
	}
	return fmt.Sprintf("SELECT * REPLACE (%s) FROM (\n%s\n)", strings.Join(repl, ", "), sel)
}

// clientViews replaces each view of views with its client's view. parent describes the
// derived tables, whose columns only their files know.
func clientViews(ctx context.Context, parent *Engine, views map[string]string) error {
	for _, t := range lake.Tables {
		cols, err := lake.Columns(t)
		if err != nil {
			return err
		}
		named := make([][2]string, len(cols))
		for i, c := range cols {
			named[i] = [2]string{c.Name, c.Type}
		}
		views[t] = maskedView(views[t], named, true)
	}
	for _, v := range runs.Views {
		var named [][2]string
		for _, c := range v.Columns {
			if c.Type == driver.TYPE_VARCHAR {
				named = append(named, [2]string{c.Name, map[bool]string{false: "VARCHAR", true: "VARCHAR[]"}[c.List]})
			}
		}
		views[v.Name] = maskedView(views[v.Name], named, false)
	}
	for _, t := range parent.m.Derived() {
		res, err := parent.SQL(ctx, "DESCRIBE "+views[t])
		if err != nil {
			return fmt.Errorf("query: the columns of %s: %w", t, err)
		}
		named := make([][2]string, len(res.Rows))
		for i, r := range res.Rows {
			name, _ := r[0].(string)
			typ, _ := r[1].(string)
			named[i] = [2]string{name, typ}
		}
		views[t] = maskedView(views[t], named, false)
	}
	return nil
}

// memoryShare is half of a memory limit such as "4GB" or "50%": the client's engine takes
// half of what the engine it serves may. Empty, or one it cannot read, stays as it is.
var memoryShare = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*(.*)$`)

func halfMemory(limit string) string {
	m := memoryShare.FindStringSubmatch(strings.TrimSpace(limit))
	if m == nil {
		return limit
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return limit
	}
	return strconv.FormatFloat(n/2, 'f', -1, 64) + m[2]
}

// clientEngine is the engine client SQL runs on, opened on first use over the same
// manifest, and locked down when e is.
func (e *Engine) clientEngine(ctx context.Context) (*Engine, error) {
	if e.parent != nil {
		return e, nil
	}
	e.clientMu.Lock()
	defer e.clientMu.Unlock()
	if e.client != nil {
		return e.client, nil
	}
	c, err := build(ctx, e.l, e.m, e.raw, "", e)
	if err != nil {
		return nil, err
	}
	if e.locked {
		if err := c.LockDown(ctx); err != nil {
			_ = c.Close()
			return nil, err
		}
	}
	e.client = c
	return c, nil
}
