package lake

import (
	"fmt"
	"unicode/utf8"

	"github.com/0x19/ahto/src/adapters/parquet"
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
)

// Tables lists the Phase 1 tables in the order a crawl writes them.
var Tables = []string{
	TableRepositories, TableRemotes, TableCrawlRuns, TableSnapshots, TableRefs, TableRefUpdates,
	TableCommits, TableCommitParents, TableRepoCommits, TableTags, TableTrees, TableTreeEntries, TableBlobs,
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
	RepoID       string  `parquet:"repo_id"`
	IdentityKey  string  `parquet:"identity_key"`
	DisplayName  string  `parquet:"display_name"`
	ObjectFormat string  `parquet:"object_format"`
	CreatedRun   string  `parquet:"created_run"`
	RemovedRun   *string `parquet:"removed_run,optional"`
	RowSeq       int64   `parquet:"row_seq"`
}

// RemoteRow is a row of remotes.
type RemoteRow struct {
	RemoteID string `parquet:"remote_id"`
	RepoID   string `parquet:"repo_id"`
	URL      string `parquet:"url"`
	Scheme   string `parquet:"scheme"`
	Host     string `parquet:"host"`
	Path     string `parquet:"path"`
	FirstRun string `parquet:"first_run"`
}

// CrawlRunRow is a row of crawl_runs.
type CrawlRunRow struct {
	RunID         string `parquet:"run_id"`
	RepoID        string `parquet:"repo_id"`
	RemoteID      string `parquet:"remote_id"`
	StartedTS     int64  `parquet:"started_ts"`
	FinishedTS    int64  `parquet:"finished_ts"`
	Status        string `parquet:"status"`
	SnapshotID    string `parquet:"snapshot_id"`
	Selection     string `parquet:"selection"`
	Depth         int32  `parquet:"depth"`
	Fsck          bool   `parquet:"fsck"`
	AhtoVersion   string `parquet:"ahto_version"`
	GitVersion    string `parquet:"git_version"`
	SchemaVersion int32  `parquet:"schema_version"`
	ManifestSeq   int64  `parquet:"manifest_seq"`
	NewCommits    int64  `parquet:"new_commits"`
	NewTrees      int64  `parquet:"new_trees"`
	NewBlobs      int64  `parquet:"new_blobs"`
	NewTags       int64  `parquet:"new_tags"`
}

// SnapshotRow is a row of snapshots.
type SnapshotRow struct {
	SnapshotID   string  `parquet:"snapshot_id"`
	ObjectFormat string  `parquet:"object_format"`
	HeadState    string  `parquet:"head_state"`
	HeadTarget   *string `parquet:"head_target,optional"`
	RefCount     int32   `parquet:"ref_count"`
}

// RefRow is a row of refs.
type RefRow struct {
	SnapshotID string  `parquet:"snapshot_id"`
	Name       *string `parquet:"name,optional"`
	NameRaw    []byte  `parquet:"name_raw,optional"`
	TargetOID  string  `parquet:"target_oid"`
	PeeledOID  *string `parquet:"peeled_oid,optional"`
	Selected   bool    `parquet:"selected"`
	FetchedOID *string `parquet:"fetched_oid,optional"`
	TargetType *string `parquet:"target_type,optional"`
}

// RefUpdateRow is a row of ref_updates.
type RefUpdateRow struct {
	RunID  string  `parquet:"run_id"`
	RepoID string  `parquet:"repo_id"`
	Name   string  `parquet:"name"`
	OldOID *string `parquet:"old_oid,optional"`
	NewOID *string `parquet:"new_oid,optional"`
	Kind   string  `parquet:"kind"`
}

// CommitRow is a row of commits.
type CommitRow struct {
	CommitOID      string  `parquet:"commit_oid"`
	TreeOID        string  `parquet:"tree_oid"`
	ParentCount    int16   `parquet:"parent_count"`
	AuthorName     *string `parquet:"author_name,optional"`
	AuthorEmail    *string `parquet:"author_email,optional"`
	AuthorRaw      []byte  `parquet:"author_raw,optional"`
	AuthorTS       *int64  `parquet:"author_ts,optional"`
	AuthorTZ       *int16  `parquet:"author_tz,optional"`
	CommitterName  *string `parquet:"committer_name,optional"`
	CommitterEmail *string `parquet:"committer_email,optional"`
	CommitterRaw   []byte  `parquet:"committer_raw,optional"`
	CommitterTS    *int64  `parquet:"committer_ts,optional"`
	CommitterTZ    *int16  `parquet:"committer_tz,optional"`
	Message        *string `parquet:"message,optional"`
	MessageRaw     []byte  `parquet:"message_raw,optional"`
	Encoding       *string `parquet:"encoding,optional"`
	Signature      string  `parquet:"signature"`
	HasMergetag    bool    `parquet:"has_mergetag"`
	ExtraHeaders   *string `parquet:"extra_headers,optional"`
	Size           int32   `parquet:"size"`
}

// CommitParentRow is a row of commit_parents.
type CommitParentRow struct {
	CommitOID string `parquet:"commit_oid"`
	Idx       int16  `parquet:"idx"`
	ParentOID string `parquet:"parent_oid"`
}

// RepoCommitRow is a row of repo_commits.
type RepoCommitRow struct {
	RepoID    string `parquet:"repo_id"`
	CommitOID string `parquet:"commit_oid"`
	FirstRun  string `parquet:"first_run"`
	Shallow   bool   `parquet:"shallow"`
}

// TagRow is a row of tags.
type TagRow struct {
	TagOID      string  `parquet:"tag_oid"`
	TargetOID   string  `parquet:"target_oid"`
	TargetType  string  `parquet:"target_type"`
	Name        *string `parquet:"name,optional"`
	NameRaw     []byte  `parquet:"name_raw,optional"`
	TaggerName  *string `parquet:"tagger_name,optional"`
	TaggerEmail *string `parquet:"tagger_email,optional"`
	TaggerRaw   []byte  `parquet:"tagger_raw,optional"`
	TaggerTS    *int64  `parquet:"tagger_ts,optional"`
	TaggerTZ    *int16  `parquet:"tagger_tz,optional"`
	Message     *string `parquet:"message,optional"`
	MessageRaw  []byte  `parquet:"message_raw,optional"`
	Signature   string  `parquet:"signature"`
}

// TreeRow is a row of trees.
type TreeRow struct {
	TreeOID    string  `parquet:"tree_oid"`
	EntryCount int32   `parquet:"entry_count"`
	Size       int32   `parquet:"size"`
	FsckFlags  *string `parquet:"fsck_flags,optional"`
}

// TreeEntryRow is a row of tree_entries.
type TreeEntryRow struct {
	TreeOID   string  `parquet:"tree_oid"`
	Name      *string `parquet:"name,optional"`
	NameRaw   []byte  `parquet:"name_raw,optional"`
	Mode      string  `parquet:"mode"`
	Kind      string  `parquet:"kind"`
	TargetOID string  `parquet:"target_oid"`
}

// BlobRow is a row of blobs.
type BlobRow struct {
	BlobOID   string  `parquet:"blob_oid"`
	Size      int64   `parquet:"size"`
	Scanned   bool    `parquet:"scanned"`
	IsBinary  *bool   `parquet:"is_binary,optional"`
	UTF8Valid *bool   `parquet:"utf8_valid,optional"`
	LineCount *int64  `parquet:"line_count,optional"`
	LFSOID    *string `parquet:"lfs_oid,optional"`
	LFSSize   *int64  `parquet:"lfs_size,optional"`
}
