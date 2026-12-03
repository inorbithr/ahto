package lake

import (
	"fmt"
	"path"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/adapters/parquet"
)

// ReadTable reads every row of a table in the lake's current manifest, in publish order.
// T may hold a subset of the table's columns.
func ReadTable[T any](l *Lake, table string) ([]T, error) {
	var out []T
	for _, f := range l.Current().Files(table) {
		rows, err := parquet.Read[T](l.Store(), f)
		if err != nil {
			return nil, fmt.Errorf("lake: reading %s: %w", f, err)
		}
		out = append(out, rows...)
	}
	return out, nil
}

// The Phase 1 tables (atlas/rfc/0004, Schema specification). One row struct per table;
// a nullable column is a pointer, a raw-bytes column a []byte that is NULL when empty.
// UUIDs are VARCHAR: the RFC allows it, and it keeps the ids readable in every client.

// Table names.
const (
	TableRepositories  = "repositories"
	TableRemotes       = "remotes"
	TableCrawlRuns     = "crawl_runs"
	TableSnapshots     = "snapshots"
	TableRefs          = "refs"
	TableRefUpdates    = "ref_updates"
	TableCommits       = "commits"
	TableCommitParents = "commit_parents"
	TableRepoCommits   = "repo_commits"
	TableTags          = "tags"
	TableTrees         = "trees"
	TableTreeEntries   = "tree_entries"
	TableBlobs         = "blobs"
	TableChanges       = "changes"
	TableFileVersions  = "file_versions"
	TableSubmodules    = "submodules"
	TableLanguages     = "languages"
	TableBlobContents  = "blob_contents"
	// Read models (atlas/rfc/0005, Built in chunk 2): rows a crawl or ahto storage derive
	// writes from the tables above so a code browser reads one table.
	TableTreeFiles   = "tree_files"
	TablePathChanges = "path_changes"
	TableRustHidden  = "rust_hidden"
	// TableAuthorLogins is the GitHub account of each author email of a repository, read
	// from GitHub's GraphQL API with a sample commit when a token is set (atlas/rfc/0004,
	// Author logins).
	TableAuthorLogins = "author_logins"
)

// Tables lists the tables in the order a crawl writes them: Phase 1, then Phase 2.
var Tables = []string{
	TableRepositories, TableRemotes, TableCrawlRuns, TableSnapshots, TableRefs, TableRefUpdates,
	TableCommits, TableCommitParents, TableRepoCommits, TableTags, TableTrees, TableTreeEntries, TableBlobs,
	TableChanges, TableFileVersions, TableSubmodules, TableLanguages, TableBlobContents,
	TableTreeFiles, TablePathChanges, TableRustHidden, TableAuthorLogins,
}

// Rows maps each table to its row struct, so a reader can name the columns of a table
// that has no file yet (see Columns).
var Rows = map[string]any{
	TableRepositories: RepositoryRow{}, TableRemotes: RemoteRow{}, TableCrawlRuns: CrawlRunRow{},
	TableSnapshots: SnapshotRow{}, TableRefs: RefRow{}, TableRefUpdates: RefUpdateRow{},
	TableCommits: CommitRow{}, TableCommitParents: CommitParentRow{}, TableRepoCommits: RepoCommitRow{},
	TableTags: TagRow{}, TableTrees: TreeRow{}, TableTreeEntries: TreeEntryRow{}, TableBlobs: BlobRow{},
	TableChanges: ChangeRow{}, TableFileVersions: FileVersionRow{}, TableSubmodules: SubmoduleRow{},
	TableLanguages: LanguageRow{}, TableBlobContents: BlobContentRow{},
	TableTreeFiles: TreeFileRow{}, TablePathChanges: PathChangeRow{}, TableRustHidden: RustHiddenRow{},
	TableAuthorLogins: AuthorLoginRow{},
}

// Column is a column of a table: its name, its SQL type and a one-line description from
// the doc tag of its field.
type Column struct{ Name, Type, Doc string }

// Columns returns the columns of table from its row struct, with the SQL type of each Go
// field type.
func Columns(table string) ([]Column, error) {
	row, ok := Rows[table]
	if !ok {
		return nil, fmt.Errorf("lake: no table %q", table)
	}
	t := reflect.TypeOf(row)
	out := make([]Column, 0, t.NumField())
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("parquet"), ",")
		ft := f.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		var typ string
		switch ft.Kind() {
		case reflect.String:
			typ = "VARCHAR"
		case reflect.Slice:
			typ = "BLOB"
		case reflect.Int64:
			typ = "BIGINT"
		case reflect.Int32:
			typ = "INTEGER"
		case reflect.Int16:
			typ = "SMALLINT"
		case reflect.Bool:
			typ = "BOOLEAN"
		case reflect.Float64:
			typ = "DOUBLE"
		default:
			return nil, fmt.Errorf("lake: %s.%s has Go type %s", table, name, f.Type)
		}
		out = append(out, Column{Name: name, Type: typ, Doc: f.Tag.Get("doc")})
	}
	return out, nil
}

// TableSchema is a table and its columns.
type TableSchema struct {
	Name    string
	Columns []Column
}

// Schema returns every table with its columns in Tables order, or the one table named;
// an unknown name is an error that lists the tables.
func Schema(table string) ([]TableSchema, error) {
	names := Tables
	if table != "" {
		if _, ok := Rows[table]; !ok {
			return nil, fmt.Errorf("no table %q; the tables are %s", table, strings.Join(Tables, ", "))
		}
		names = []string{table}
	}
	out := make([]TableSchema, 0, len(names))
	for _, n := range names {
		cols, err := Columns(n)
		if err != nil {
			return nil, err
		}
		out = append(out, TableSchema{Name: n, Columns: cols})
	}
	return out, nil
}

// Text applies the bytes rule: valid UTF-8 goes to the VARCHAR column, anything else to
// the _raw BLOB column. Exactly one of the two is set.
func Text(b []byte) (*string, []byte) {
	if utf8.Valid(b) {
		s := string(b)
		return &s, nil
	}
	return nil, append([]byte{}, b...)
}

// TextOf is Text for a string already held: valid UTF-8 returns s itself, no copy.
func TextOf(s *string) (*string, []byte) {
	if utf8.ValidString(*s) {
		return s, nil
	}
	return nil, []byte(*s)
}

// Ptr returns a pointer to v, for nullable columns.
func Ptr[T any](v T) *T { return &v }

// OptString is s as a nullable column: NULL when empty.
func OptString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// RepositoryRow is a row of repositories. A change appends a row; the latest row_seq
// per repo_id wins.
type RepositoryRow struct {
	RepoID       string  `parquet:"repo_id" doc:"the repository id, a UUID v7"`
	IdentityKey  string  `parquet:"identity_key" doc:"the normalised remote URL that identifies the repository"`
	DisplayName  string  `parquet:"display_name" doc:"the name ahto shows, host/path; the folder name for a local repository"`
	ObjectFormat string  `parquet:"object_format" doc:"sha1 or sha256"`
	CreatedRun   string  `parquet:"created_run" doc:"the run that added the repository"`
	RemovedRun   *string `parquet:"removed_run,optional" doc:"the run of ahto repo rm, else NULL"`
	RowSeq       int64   `parquet:"row_seq" doc:"the order of this row among the rows of the repository; the highest wins"`
}

// DisplayName is the name a repository is shown by, from its display_name and
// identity_key. A local repository (key "file:" and its path) is shown by its folder's
// name, never its full path, so a path on the host does not reach a page or an API
// answer. Rows written before 2026-11-30 carry the key as the display name; they are
// shown by the folder too. Any other name is returned as it is.
func DisplayName(name, key string) string {
	p, ok := strings.CutPrefix(key, "file:")
	if !ok || name != key {
		return name
	}
	base := strings.TrimSuffix(path.Base(p), ".git")
	if base == "" || base == "." || base == "/" || strings.HasSuffix(base, ":") {
		return name
	}
	return base
}

// RemoteRow is a row of remotes.
type RemoteRow struct {
	RemoteID string `parquet:"remote_id" doc:"the remote id, a UUID v7"`
	RepoID   string `parquet:"repo_id" doc:"the repository of the remote"`
	URL      string `parquet:"url" doc:"the fetch URL, without credentials"`
	Scheme   string `parquet:"scheme" doc:"https, ssh, file and the like"`
	Host     string `parquet:"host" doc:"the host of the URL, empty for a local path"`
	Path     string `parquet:"path" doc:"the path of the URL"`
	FirstRun string `parquet:"first_run" doc:"the run that first fetched from the remote"`
}

// CrawlRunRow is a row of crawl_runs.
type CrawlRunRow struct {
	RunID         string `parquet:"run_id" doc:"the run id, a UUID v7"`
	RepoID        string `parquet:"repo_id" doc:"the repository crawled"`
	RemoteID      string `parquet:"remote_id" doc:"the remote fetched"`
	StartedTS     int64  `parquet:"started_ts" doc:"start time, Unix microseconds"`
	FinishedTS    int64  `parquet:"finished_ts" doc:"end time, Unix microseconds"`
	Status        string `parquet:"status" doc:"published or unchanged"`
	SnapshotID    string `parquet:"snapshot_id" doc:"the snapshot of the refs the run saw"`
	Selection     string `parquet:"selection" doc:"the selection flags as JSON"`
	Depth         int32  `parquet:"depth" doc:"--depth, 0 for the whole history"`
	Fsck          bool   `parquet:"fsck" doc:"whether the run checked objects with fsck"`
	AhtoVersion   string `parquet:"ahto_version" doc:"the ahto version that ran"`
	GitVersion    string `parquet:"git_version" doc:"the git version that ran"`
	SchemaVersion int32  `parquet:"schema_version" doc:"the lake schema version"`
	ManifestSeq   int64  `parquet:"manifest_seq" doc:"the manifest the run published"`
	NewCommits    int64  `parquet:"new_commits" doc:"commits the run added to the lake"`
	NewTrees      int64  `parquet:"new_trees" doc:"trees the run added to the lake"`
	NewBlobs      int64  `parquet:"new_blobs" doc:"blobs the run added to the lake"`
	NewTags       int64  `parquet:"new_tags" doc:"annotated tags the run added to the lake"`
}

// SnapshotRow is a row of snapshots.
type SnapshotRow struct {
	SnapshotID   string  `parquet:"snapshot_id" doc:"SHA-256 over the format, the refs and the HEAD state"`
	ObjectFormat string  `parquet:"object_format" doc:"sha1 or sha256"`
	HeadState    string  `parquet:"head_state" doc:"normal, detached, empty or dangling"`
	HeadTarget   *string `parquet:"head_target,optional" doc:"the ref HEAD names, or the commit of a detached HEAD"`
	RefCount     int32   `parquet:"ref_count" doc:"refs the remote advertised"`
}

// RefRow is a row of refs.
type RefRow struct {
	SnapshotID string  `parquet:"snapshot_id" doc:"the snapshot the ref belongs to"`
	Name       *string `parquet:"name,optional" doc:"the full ref name when it is valid UTF-8"`
	NameRaw    []byte  `parquet:"name_raw,optional" doc:"the ref name bytes when they are not valid UTF-8"`
	TargetOID  string  `parquet:"target_oid" doc:"the object the ref points at"`
	PeeledOID  *string `parquet:"peeled_oid,optional" doc:"the object an annotated tag peels to, else NULL"`
	Selected   bool    `parquet:"selected" doc:"whether the crawl selected the ref"`
	FetchedOID *string `parquet:"fetched_oid,optional" doc:"the id fetched for a selected ref"`
	TargetType *string `parquet:"target_type,optional" doc:"commit, tag, tree or blob; NULL when not fetched"`
}

// RefUpdateRow is a row of ref_updates.
type RefUpdateRow struct {
	RunID  string  `parquet:"run_id" doc:"the run that saw the change"`
	RepoID string  `parquet:"repo_id" doc:"the repository"`
	Name   string  `parquet:"name" doc:"the full ref name"`
	OldOID *string `parquet:"old_oid,optional" doc:"the id before, NULL for a new ref"`
	NewOID *string `parquet:"new_oid,optional" doc:"the id after, NULL for a deleted ref"`
	Kind   string  `parquet:"kind" doc:"created, deleted, fast_forward or forced"`
}

// CommitRow is a row of commits.
type CommitRow struct {
	CommitOID      string  `parquet:"commit_oid" doc:"the commit id"`
	TreeOID        string  `parquet:"tree_oid" doc:"the root tree of the commit"`
	ParentCount    int16   `parquet:"parent_count" doc:"number of parents"`
	AuthorName     *string `parquet:"author_name,optional" doc:"author name, as UTF-8 (decoded by the encoding header, else ISO-8859-1, when not UTF-8); NULL when the line has no usual shape"`
	AuthorEmail    *string `parquet:"author_email,optional" doc:"author email, as UTF-8 like the name. Client SQL (MCP, API) sees the first 16 hex characters of its salted SHA-256, the same for the same address in every table and repository: group and join on it, name the person with author_name"`
	AuthorRaw      []byte  `parquet:"author_raw,optional" doc:"the original author line bytes when the name or email had to be decoded or the line has no usual shape"`
	AuthorTS       *int64  `parquet:"author_ts,optional" doc:"author time, Unix seconds"`
	AuthorTZ       *int16  `parquet:"author_tz,optional" doc:"author time zone offset in minutes"`
	CommitterName  *string `parquet:"committer_name,optional" doc:"committer name, as UTF-8 (decoded by the encoding header, else ISO-8859-1, when not UTF-8); NULL when the line has no usual shape"`
	CommitterEmail *string `parquet:"committer_email,optional" doc:"committer email, as UTF-8 like the name. Client SQL (MCP, API) sees the first 16 hex characters of its salted SHA-256, the same for the same address in every table and repository: group and join on it, name the person with committer_name"`
	CommitterRaw   []byte  `parquet:"committer_raw,optional" doc:"the original committer line bytes when the name or email had to be decoded or the line has no usual shape"`
	CommitterTS    *int64  `parquet:"committer_ts,optional" doc:"commit time, Unix seconds"`
	CommitterTZ    *int16  `parquet:"committer_tz,optional" doc:"committer time zone offset in minutes"`
	Message        *string `parquet:"message,optional" doc:"the message when valid UTF-8"`
	MessageRaw     []byte  `parquet:"message_raw,optional" doc:"the message bytes when not valid UTF-8"`
	Encoding       *string `parquet:"encoding,optional" doc:"the encoding header, else NULL"`
	Signature      string  `parquet:"signature" doc:"none, gpg, ssh, x509 or unknown"`
	HasMergetag    bool    `parquet:"has_mergetag" doc:"whether the commit has a mergetag header"`
	ExtraHeaders   *string `parquet:"extra_headers,optional" doc:"names of other headers, comma-separated, else NULL"`
	Size           int32   `parquet:"size" doc:"the object size in bytes"`
}

// CommitParentRow is a row of commit_parents.
type CommitParentRow struct {
	CommitOID string `parquet:"commit_oid" doc:"the commit"`
	Idx       int16  `parquet:"idx" doc:"the parent position, 0 for the first parent"`
	ParentOID string `parquet:"parent_oid" doc:"the parent commit"`
}

// RepoCommitRow is a row of repo_commits.
type RepoCommitRow struct {
	RepoID    string `parquet:"repo_id" doc:"the repository id, a UUID; by name: repo_id IN (SELECT repo_id FROM repositories WHERE display_name LIKE '%/name'). People in every one of N repositories: join commits on commit_oid, GROUP BY author_email HAVING count(DISTINCT repo_id) = N"`
	CommitOID string `parquet:"commit_oid" doc:"a commit the repository reaches"`
	FirstRun  string `parquet:"first_run" doc:"the run that first saw the commit in the repository"`
	Shallow   bool   `parquet:"shallow" doc:"whether the commit is a shallow boundary, its parents not fetched"`
}

// TagRow is a row of tags.
type TagRow struct {
	TagOID      string  `parquet:"tag_oid" doc:"the annotated tag id"`
	TargetOID   string  `parquet:"target_oid" doc:"the object the tag points at"`
	TargetType  string  `parquet:"target_type" doc:"commit, tag, tree or blob"`
	Name        *string `parquet:"name,optional" doc:"the tag name when valid UTF-8"`
	NameRaw     []byte  `parquet:"name_raw,optional" doc:"the tag name bytes when not valid UTF-8"`
	TaggerName  *string `parquet:"tagger_name,optional" doc:"tagger name, as UTF-8 (decoded as ISO-8859-1 when not UTF-8; a tag has no encoding header); NULL when the line has no usual shape"`
	TaggerEmail *string `parquet:"tagger_email,optional" doc:"tagger email, as UTF-8 like the name. Client SQL (MCP, API) sees the first 16 hex characters of its salted SHA-256, the same for the same address in every table and repository: group and join on it, name the person with tagger_name"`
	TaggerRaw   []byte  `parquet:"tagger_raw,optional" doc:"the original tagger line bytes when the name or email had to be decoded or the line has no usual shape"`
	TaggerTS    *int64  `parquet:"tagger_ts,optional" doc:"tag time, Unix seconds"`
	TaggerTZ    *int16  `parquet:"tagger_tz,optional" doc:"tagger time zone offset in minutes"`
	Message     *string `parquet:"message,optional" doc:"the message when valid UTF-8"`
	MessageRaw  []byte  `parquet:"message_raw,optional" doc:"the message bytes when not valid UTF-8"`
	Signature   string  `parquet:"signature" doc:"none, gpg, ssh, x509 or unknown"`
}

// TreeRow is a row of trees.
type TreeRow struct {
	TreeOID    string  `parquet:"tree_oid" doc:"the tree id"`
	EntryCount int32   `parquet:"entry_count" doc:"number of entries"`
	Size       int32   `parquet:"size" doc:"the object size in bytes"`
	FsckFlags  *string `parquet:"fsck_flags,optional" doc:"fsck findings such as hasDotgit, else NULL"`
}

// TreeEntryRow is a row of tree_entries.
type TreeEntryRow struct {
	TreeOID   string  `parquet:"tree_oid" doc:"the tree"`
	Name      *string `parquet:"name,optional" doc:"the entry name when valid UTF-8"`
	NameRaw   []byte  `parquet:"name_raw,optional" doc:"the entry name bytes when not valid UTF-8"`
	Mode      string  `parquet:"mode" doc:"the octal mode, such as 100644"`
	Kind      string  `parquet:"kind" doc:"file, exec, symlink, tree, gitlink or other"`
	TargetOID string  `parquet:"target_oid" doc:"the blob, tree or commit the entry names"`
}

// BlobRow is a row of blobs.
type BlobRow struct {
	BlobOID   string  `parquet:"blob_oid" doc:"the blob id"`
	Size      int64   `parquet:"size" doc:"size in bytes"`
	Scanned   bool    `parquet:"scanned" doc:"false when larger than limits.blob_scan_bytes"`
	IsBinary  *bool   `parquet:"is_binary,optional" doc:"whether the first 8,000 bytes hold a NUL byte; NULL when not scanned"`
	UTF8Valid *bool   `parquet:"utf8_valid,optional" doc:"whether the content is valid UTF-8; NULL when not scanned"`
	LineCount *int64  `parquet:"line_count,optional" doc:"number of lines of a text blob, else NULL"`
	LFSOID    *string `parquet:"lfs_oid,optional" doc:"the Git LFS object id of a pointer file, else NULL"`
	LFSSize   *int64  `parquet:"lfs_size,optional" doc:"the Git LFS object size of a pointer file, else NULL"`
}

// ChangeRow is a row of changes: one path a commit changed against its first parent, or
// against the empty tree for a root commit. Modes and ids are NULL on the absent side.
type ChangeRow struct {
	CommitOID string  `parquet:"commit_oid" doc:"the commit"`
	ParentIdx *int16  `parquet:"parent_idx,optional" doc:"0 for a change against the first parent, NULL for a root commit"`
	Status    string  `parquet:"status" doc:"A, D, M or T"`
	Path      *string `parquet:"path,optional" doc:"the path when valid UTF-8"`
	PathRaw   []byte  `parquet:"path_raw,optional" doc:"the path bytes when not valid UTF-8"`
	OldMode   *string `parquet:"old_mode,optional" doc:"the mode before, NULL when added"`
	NewMode   *string `parquet:"new_mode,optional" doc:"the mode after, NULL when deleted"`
	OldOID    *string `parquet:"old_oid,optional" doc:"the object before, NULL when added"`
	NewOID    *string `parquet:"new_oid,optional" doc:"the object after, NULL when deleted"`
}

// FileVersionRow is a row of file_versions: a blob at a path with a mode, with go-enry's
// language and flags.
type FileVersionRow struct {
	Path            *string `parquet:"path,optional" doc:"the path when valid UTF-8"`
	PathRaw         []byte  `parquet:"path_raw,optional" doc:"the path bytes when not valid UTF-8"`
	BlobOID         string  `parquet:"blob_oid" doc:"the blob at the path"`
	Mode            string  `parquet:"mode" doc:"the octal mode"`
	Language        *string `parquet:"language,optional" doc:"the go-enry language, else NULL"`
	IsVendor        bool    `parquet:"is_vendor" doc:"go-enry says the path is vendored"`
	IsGenerated     bool    `parquet:"is_generated" doc:"go-enry says the file is generated"`
	IsTest          bool    `parquet:"is_test" doc:"go-enry says the path is a test"`
	IsDocumentation bool    `parquet:"is_documentation" doc:"go-enry says the path is documentation"`
	SymlinkTarget   *string `parquet:"symlink_target,optional" doc:"the target of a symlink when valid UTF-8, else NULL"`
	Role            *string `parquet:"role,optional" doc:"the part the file plays (src/filerole): code, test, docs, config, build, ci, deploy, data, asset, generated, vendor or other; NULL in a lake crawled before 2026-11-24, where file_role(path, language, is_generated) gives it"`
}

// SubmoduleRow is a row of submodules: one section of a .gitmodules blob.
type SubmoduleRow struct {
	GitmodulesBlobOID string  `parquet:"gitmodules_blob_oid" doc:"the .gitmodules blob"`
	Name              string  `parquet:"name" doc:"the submodule section name"`
	Path              *string `parquet:"path,optional" doc:"submodule.<name>.path"`
	URL               *string `parquet:"url,optional" doc:"submodule.<name>.url"`
	Branch            *string `parquet:"branch,optional" doc:"submodule.<name>.branch"`
}

// LanguageRow is a row of languages, go-enry's language data. A crawl writes the whole
// set when the lake has none from the linguist commit ahto was built with; the rows of
// the newest file win.
type LanguageRow struct {
	Language        string  `parquet:"language" doc:"the language name"`
	Type            string  `parquet:"type" doc:"programming, markup, data, prose or unknown"`
	Grp             *string `parquet:"grp,optional" doc:"the language group, else NULL"`
	LinguistVersion string  `parquet:"linguist_version" doc:"the linguist commit of the data"`
}

// BlobContentRow is a row of blob_contents, the optional text of a blob
// (atlas/rfc/0004, blob_contents): valid UTF-8, not binary and at most
// lake.content.max_bytes. lake.content.scope chooses the blobs.
type BlobContentRow struct {
	BlobOID string `parquet:"blob_oid" doc:"the blob id"`
	Text    string `parquet:"text" doc:"the content of a text blob up to lake.content.max_bytes"`
}

// TreeFileRow is a row of tree_files: every path under a root tree that is not a tree, as
// `git ls-tree -r` lists it. Derive writes the root tree of every ref tip a crawl selected
// and of each repository's head, once per tree (and of the other tags with
// lake.derive.tag_trees); files_at reads it before it walks
// tree_entries.
type TreeFileRow struct {
	TreeOID string  `parquet:"tree_oid" doc:"the root tree"`
	Path    *string `parquet:"path,optional" doc:"the full path when valid UTF-8"`
	PathRaw []byte  `parquet:"path_raw,optional" doc:"the full path bytes when not valid UTF-8"`
	Mode    string  `parquet:"mode" doc:"the octal mode"`
	Kind    string  `parquet:"kind" doc:"file, exec, symlink, gitlink or other"`
	OID     string  `parquet:"oid" doc:"the blob, or the commit of a gitlink"`
}

// RustHiddenRow is a row of rust_hidden: a Rust file that a private out-of-line module of
// a root tree hides, and the items a pub use of another file brings back (issue 614).
// Derive writes it once per root tree with a .rs file, from tree_files and imports. The
// symbols of the file are exported only for an item named here; Item ” marks the file as
// hidden, '*' a glob re-export, and a row with Path ” marks the tree as done.
type RustHiddenRow struct {
	TreeOID string `parquet:"tree_oid" doc:"the root tree"`
	Path    string `parquet:"path" doc:"the file in a hidden module; empty for the tree itself"`
	Item    string `parquet:"item" doc:"empty for the file hidden, else an item (or *) a pub use re-exports from it"`
}

// PathChangeRow is a row of path_changes: a row of changes with its commit's author and
// subject and the facts of its new blob, sorted by path. ahto storage derive writes it
// from changes, commits, blobs and file_versions; one row per row of changes.
type PathChangeRow struct {
	Path            *string `parquet:"path,optional" doc:"the path when valid UTF-8"`
	PathRaw         []byte  `parquet:"path_raw,optional" doc:"the path bytes when not valid UTF-8"`
	CommitOID       string  `parquet:"commit_oid" doc:"the commit"`
	Status          string  `parquet:"status" doc:"A, D, M or T"`
	NewMode         *string `parquet:"new_mode,optional" doc:"the mode after, NULL when deleted"`
	NewOID          *string `parquet:"new_oid,optional" doc:"the object after, NULL when deleted"`
	AuthorName      *string `parquet:"author_name,optional" doc:"the commit's author name"`
	AuthorEmail     *string `parquet:"author_email,optional" doc:"the commit's author email. Client SQL (MCP, API) sees the first 16 hex characters of its salted SHA-256, the same for the same address in every table and repository: group and join on it, name the person with author_name"`
	AuthorTS        *int64  `parquet:"author_ts,optional" doc:"the commit's author time, Unix seconds"`
	Subject         *string `parquet:"subject,optional" doc:"the first line of the commit message"`
	Size            *int64  `parquet:"size,optional" doc:"the new blob's size in bytes"`
	LineCount       *int64  `parquet:"line_count,optional" doc:"the new blob's lines when text"`
	IsBinary        *bool   `parquet:"is_binary,optional" doc:"the new blob holds a NUL byte"`
	UTF8Valid       *bool   `parquet:"utf8_valid,optional" doc:"the new blob is valid UTF-8"`
	Language        *string `parquet:"language,optional" doc:"the go-enry language of the new version"`
	IsVendor        *bool   `parquet:"is_vendor,optional" doc:"go-enry says the path is vendored"`
	IsGenerated     *bool   `parquet:"is_generated,optional" doc:"go-enry says the file is generated"`
	IsTest          *bool   `parquet:"is_test,optional" doc:"go-enry says the path is a test"`
	IsDocumentation *bool   `parquet:"is_documentation,optional" doc:"go-enry says the path is documentation"`
	SymlinkTarget   *string `parquet:"symlink_target,optional" doc:"the target of a symlink"`
}

// AuthorLoginRow is a row of author_logins: the GitHub account GitHub links to an author
// email of a GitHub repository, asked once per email with one of its commits. A NULL
// login means GitHub answered and the email is linked to no account. The rows of the
// newest file win per repository and email.
type AuthorLoginRow struct {
	RepoID      string  `parquet:"repo_id" doc:"the repository"`
	AuthorEmail string  `parquet:"author_email" doc:"the author email, trimmed and lowercase; hashed like commits.author_email"`
	Login       *string `parquet:"login,optional" doc:"the GitHub login, NULL when the email is linked to no account"`
	CommitOID   string  `parquet:"commit_oid" doc:"the commit GitHub was asked about"`
	ResolvedAt  int64   `parquet:"resolved_at" doc:"when GitHub answered, unix microseconds"`
}
