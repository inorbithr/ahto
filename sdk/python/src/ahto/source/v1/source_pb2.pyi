import datetime

from ahto.options.v1 import options_pb2 as _options_pb2
from google.api import annotations_pb2 as _annotations_pb2
from google.api import field_behavior_pb2 as _field_behavior_pb2
from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import struct_pb2 as _struct_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class NameSource(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    NAME_SOURCE_UNSPECIFIED: _ClassVar[NameSource]
    NAME_SOURCE_MAILMAP: _ClassVar[NameSource]
    NAME_SOURCE_SIGNED_OFF_BY: _ClassVar[NameSource]
    NAME_SOURCE_EMAIL: _ClassVar[NameSource]
    NAME_SOURCE_COMMITTER: _ClassVar[NameSource]
    NAME_SOURCE_UNKNOWN: _ClassVar[NameSource]
    NAME_SOURCE_COMMIT: _ClassVar[NameSource]

class SearchKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    SEARCH_KIND_UNSPECIFIED: _ClassVar[SearchKind]
    SEARCH_KIND_FILE: _ClassVar[SearchKind]
    SEARCH_KIND_SYMBOL: _ClassVar[SearchKind]
    SEARCH_KIND_COMMIT: _ClassVar[SearchKind]
    SEARCH_KIND_PERSON: _ClassVar[SearchKind]
    SEARCH_KIND_CODE: _ClassVar[SearchKind]

class PullState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PULL_STATE_UNSPECIFIED: _ClassVar[PullState]
    PULL_STATE_OPEN: _ClassVar[PullState]
    PULL_STATE_MERGED: _ClassVar[PullState]
    PULL_STATE_CLOSED: _ClassVar[PullState]

class ChecksState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    CHECKS_STATE_UNSPECIFIED: _ClassVar[ChecksState]
    CHECKS_STATE_NONE: _ClassVar[ChecksState]
    CHECKS_STATE_PENDING: _ClassVar[ChecksState]
    CHECKS_STATE_PASSED: _ClassVar[ChecksState]
    CHECKS_STATE_FAILED: _ClassVar[ChecksState]
    CHECKS_STATE_UNKNOWN: _ClassVar[ChecksState]

class ReviewVerdict(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    REVIEW_VERDICT_UNSPECIFIED: _ClassVar[ReviewVerdict]
    REVIEW_VERDICT_APPROVED: _ClassVar[ReviewVerdict]
    REVIEW_VERDICT_CHANGES_REQUESTED: _ClassVar[ReviewVerdict]
    REVIEW_VERDICT_COMMENTED: _ClassVar[ReviewVerdict]
    REVIEW_VERDICT_DISMISSED: _ClassVar[ReviewVerdict]
NAME_SOURCE_UNSPECIFIED: NameSource
NAME_SOURCE_MAILMAP: NameSource
NAME_SOURCE_SIGNED_OFF_BY: NameSource
NAME_SOURCE_EMAIL: NameSource
NAME_SOURCE_COMMITTER: NameSource
NAME_SOURCE_UNKNOWN: NameSource
NAME_SOURCE_COMMIT: NameSource
SEARCH_KIND_UNSPECIFIED: SearchKind
SEARCH_KIND_FILE: SearchKind
SEARCH_KIND_SYMBOL: SearchKind
SEARCH_KIND_COMMIT: SearchKind
SEARCH_KIND_PERSON: SearchKind
SEARCH_KIND_CODE: SearchKind
PULL_STATE_UNSPECIFIED: PullState
PULL_STATE_OPEN: PullState
PULL_STATE_MERGED: PullState
PULL_STATE_CLOSED: PullState
CHECKS_STATE_UNSPECIFIED: ChecksState
CHECKS_STATE_NONE: ChecksState
CHECKS_STATE_PENDING: ChecksState
CHECKS_STATE_PASSED: ChecksState
CHECKS_STATE_FAILED: ChecksState
CHECKS_STATE_UNKNOWN: ChecksState
REVIEW_VERDICT_UNSPECIFIED: ReviewVerdict
REVIEW_VERDICT_APPROVED: ReviewVerdict
REVIEW_VERDICT_CHANGES_REQUESTED: ReviewVerdict
REVIEW_VERDICT_COMMENTED: ReviewVerdict
REVIEW_VERDICT_DISMISSED: ReviewVerdict

class AddRepositoryRequest(_message.Message):
    __slots__ = ("url", "depth", "branches", "tags", "all_branches", "sync_interval_seconds")
    URL_FIELD_NUMBER: _ClassVar[int]
    DEPTH_FIELD_NUMBER: _ClassVar[int]
    BRANCHES_FIELD_NUMBER: _ClassVar[int]
    TAGS_FIELD_NUMBER: _ClassVar[int]
    ALL_BRANCHES_FIELD_NUMBER: _ClassVar[int]
    SYNC_INTERVAL_SECONDS_FIELD_NUMBER: _ClassVar[int]
    url: str
    depth: int
    branches: _containers.RepeatedScalarFieldContainer[str]
    tags: _containers.RepeatedScalarFieldContainer[str]
    all_branches: bool
    sync_interval_seconds: int
    def __init__(self, url: _Optional[str] = ..., depth: _Optional[int] = ..., branches: _Optional[_Iterable[str]] = ..., tags: _Optional[_Iterable[str]] = ..., all_branches: _Optional[bool] = ..., sync_interval_seconds: _Optional[int] = ...) -> None: ...

class ListFoldersRequest(_message.Message):
    __slots__ = ("path", "hidden")
    PATH_FIELD_NUMBER: _ClassVar[int]
    HIDDEN_FIELD_NUMBER: _ClassVar[int]
    path: str
    hidden: bool
    def __init__(self, path: _Optional[str] = ..., hidden: _Optional[bool] = ...) -> None: ...

class ListFoldersResponse(_message.Message):
    __slots__ = ("path", "parent", "home", "folders", "repository", "truncated")
    PATH_FIELD_NUMBER: _ClassVar[int]
    PARENT_FIELD_NUMBER: _ClassVar[int]
    HOME_FIELD_NUMBER: _ClassVar[int]
    FOLDERS_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    path: str
    parent: str
    home: str
    folders: _containers.RepeatedCompositeFieldContainer[Folder]
    repository: bool
    truncated: bool
    def __init__(self, path: _Optional[str] = ..., parent: _Optional[str] = ..., home: _Optional[str] = ..., folders: _Optional[_Iterable[_Union[Folder, _Mapping]]] = ..., repository: _Optional[bool] = ..., truncated: _Optional[bool] = ...) -> None: ...

class Folder(_message.Message):
    __slots__ = ("name", "path", "repository")
    NAME_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_FIELD_NUMBER: _ClassVar[int]
    name: str
    path: str
    repository: bool
    def __init__(self, name: _Optional[str] = ..., path: _Optional[str] = ..., repository: _Optional[bool] = ...) -> None: ...

class AddRepositoryResponse(_message.Message):
    __slots__ = ("job",)
    JOB_FIELD_NUMBER: _ClassVar[int]
    job: SyncJob
    def __init__(self, job: _Optional[_Union[SyncJob, _Mapping]] = ...) -> None: ...

class SyncRepositoryRequest(_message.Message):
    __slots__ = ("repo", "wait_seconds")
    REPO_FIELD_NUMBER: _ClassVar[int]
    WAIT_SECONDS_FIELD_NUMBER: _ClassVar[int]
    repo: str
    wait_seconds: int
    def __init__(self, repo: _Optional[str] = ..., wait_seconds: _Optional[int] = ...) -> None: ...

class SyncRepositoryResponse(_message.Message):
    __slots__ = ("job",)
    JOB_FIELD_NUMBER: _ClassVar[int]
    job: SyncJob
    def __init__(self, job: _Optional[_Union[SyncJob, _Mapping]] = ...) -> None: ...

class RemoveRepositoryRequest(_message.Message):
    __slots__ = ("repo",)
    REPO_FIELD_NUMBER: _ClassVar[int]
    repo: str
    def __init__(self, repo: _Optional[str] = ...) -> None: ...

class RemoveRepositoryResponse(_message.Message):
    __slots__ = ("id", "name")
    ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    id: str
    name: str
    def __init__(self, id: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class SetSyncScheduleRequest(_message.Message):
    __slots__ = ("repo", "interval_seconds")
    REPO_FIELD_NUMBER: _ClassVar[int]
    INTERVAL_SECONDS_FIELD_NUMBER: _ClassVar[int]
    repo: str
    interval_seconds: int
    def __init__(self, repo: _Optional[str] = ..., interval_seconds: _Optional[int] = ...) -> None: ...

class SetSyncScheduleResponse(_message.Message):
    __slots__ = ("repository",)
    REPOSITORY_FIELD_NUMBER: _ClassVar[int]
    repository: Repository
    def __init__(self, repository: _Optional[_Union[Repository, _Mapping]] = ...) -> None: ...

class GetSyncJobRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetSyncJobResponse(_message.Message):
    __slots__ = ("job",)
    JOB_FIELD_NUMBER: _ClassVar[int]
    job: SyncJob
    def __init__(self, job: _Optional[_Union[SyncJob, _Mapping]] = ...) -> None: ...

class ListSyncJobsRequest(_message.Message):
    __slots__ = ("repo", "per_repo")
    REPO_FIELD_NUMBER: _ClassVar[int]
    PER_REPO_FIELD_NUMBER: _ClassVar[int]
    repo: str
    per_repo: int
    def __init__(self, repo: _Optional[str] = ..., per_repo: _Optional[int] = ...) -> None: ...

class ListSyncJobsResponse(_message.Message):
    __slots__ = ("jobs",)
    JOBS_FIELD_NUMBER: _ClassVar[int]
    jobs: _containers.RepeatedCompositeFieldContainer[SyncJob]
    def __init__(self, jobs: _Optional[_Iterable[_Union[SyncJob, _Mapping]]] = ...) -> None: ...

class WatchSyncJobsRequest(_message.Message):
    __slots__ = ("repo", "per_repo")
    REPO_FIELD_NUMBER: _ClassVar[int]
    PER_REPO_FIELD_NUMBER: _ClassVar[int]
    repo: str
    per_repo: int
    def __init__(self, repo: _Optional[str] = ..., per_repo: _Optional[int] = ...) -> None: ...

class WatchSyncJobsResponse(_message.Message):
    __slots__ = ("reset", "jobs", "removed")
    RESET_FIELD_NUMBER: _ClassVar[int]
    JOBS_FIELD_NUMBER: _ClassVar[int]
    REMOVED_FIELD_NUMBER: _ClassVar[int]
    reset: bool
    jobs: _containers.RepeatedCompositeFieldContainer[SyncJob]
    removed: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, reset: _Optional[bool] = ..., jobs: _Optional[_Iterable[_Union[SyncJob, _Mapping]]] = ..., removed: _Optional[_Iterable[str]] = ...) -> None: ...

class SyncJob(_message.Message):
    __slots__ = ("id", "kind", "trigger", "input", "repo", "repo_name", "state", "stage", "queue_time", "start_time", "finish_time", "error", "result", "step", "identity_key")
    ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    TRIGGER_FIELD_NUMBER: _ClassVar[int]
    INPUT_FIELD_NUMBER: _ClassVar[int]
    REPO_FIELD_NUMBER: _ClassVar[int]
    REPO_NAME_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    STAGE_FIELD_NUMBER: _ClassVar[int]
    QUEUE_TIME_FIELD_NUMBER: _ClassVar[int]
    START_TIME_FIELD_NUMBER: _ClassVar[int]
    FINISH_TIME_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    RESULT_FIELD_NUMBER: _ClassVar[int]
    STEP_FIELD_NUMBER: _ClassVar[int]
    IDENTITY_KEY_FIELD_NUMBER: _ClassVar[int]
    id: str
    kind: str
    trigger: str
    input: str
    repo: str
    repo_name: str
    state: str
    stage: str
    queue_time: _timestamp_pb2.Timestamp
    start_time: _timestamp_pb2.Timestamp
    finish_time: _timestamp_pb2.Timestamp
    error: str
    result: SyncResult
    step: SyncStep
    identity_key: str
    def __init__(self, id: _Optional[str] = ..., kind: _Optional[str] = ..., trigger: _Optional[str] = ..., input: _Optional[str] = ..., repo: _Optional[str] = ..., repo_name: _Optional[str] = ..., state: _Optional[str] = ..., stage: _Optional[str] = ..., queue_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., start_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., finish_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., error: _Optional[str] = ..., result: _Optional[_Union[SyncResult, _Mapping]] = ..., step: _Optional[_Union[SyncStep, _Mapping]] = ..., identity_key: _Optional[str] = ...) -> None: ...

class SyncStep(_message.Message):
    __slots__ = ("name", "done", "total", "detail", "start_time")
    NAME_FIELD_NUMBER: _ClassVar[int]
    DONE_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    START_TIME_FIELD_NUMBER: _ClassVar[int]
    name: str
    done: int
    total: int
    detail: str
    start_time: _timestamp_pb2.Timestamp
    def __init__(self, name: _Optional[str] = ..., done: _Optional[int] = ..., total: _Optional[int] = ..., detail: _Optional[str] = ..., start_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class SyncResult(_message.Message):
    __slots__ = ("run_id", "snapshot_id", "status", "refs_selected", "new_commits", "new_trees", "new_blobs", "new_tags", "new_changes", "new_file_versions", "warning")
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    SNAPSHOT_ID_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    REFS_SELECTED_FIELD_NUMBER: _ClassVar[int]
    NEW_COMMITS_FIELD_NUMBER: _ClassVar[int]
    NEW_TREES_FIELD_NUMBER: _ClassVar[int]
    NEW_BLOBS_FIELD_NUMBER: _ClassVar[int]
    NEW_TAGS_FIELD_NUMBER: _ClassVar[int]
    NEW_CHANGES_FIELD_NUMBER: _ClassVar[int]
    NEW_FILE_VERSIONS_FIELD_NUMBER: _ClassVar[int]
    WARNING_FIELD_NUMBER: _ClassVar[int]
    run_id: str
    snapshot_id: str
    status: str
    refs_selected: int
    new_commits: int
    new_trees: int
    new_blobs: int
    new_tags: int
    new_changes: int
    new_file_versions: int
    warning: str
    def __init__(self, run_id: _Optional[str] = ..., snapshot_id: _Optional[str] = ..., status: _Optional[str] = ..., refs_selected: _Optional[int] = ..., new_commits: _Optional[int] = ..., new_trees: _Optional[int] = ..., new_blobs: _Optional[int] = ..., new_tags: _Optional[int] = ..., new_changes: _Optional[int] = ..., new_file_versions: _Optional[int] = ..., warning: _Optional[str] = ...) -> None: ...

class ListRepositoriesRequest(_message.Message):
    __slots__ = ("query", "page_size", "page_token", "order_by", "state", "stats", "totals")
    QUERY_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    ORDER_BY_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    STATS_FIELD_NUMBER: _ClassVar[int]
    TOTALS_FIELD_NUMBER: _ClassVar[int]
    query: str
    page_size: int
    page_token: str
    order_by: str
    state: str
    stats: bool
    totals: bool
    def __init__(self, query: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., order_by: _Optional[str] = ..., state: _Optional[str] = ..., stats: _Optional[bool] = ..., totals: _Optional[bool] = ...) -> None: ...

class ListRepositoriesResponse(_message.Message):
    __slots__ = ("repositories", "next_page_token", "total_size", "ok_count", "needs_attention_count", "totals")
    REPOSITORIES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    OK_COUNT_FIELD_NUMBER: _ClassVar[int]
    NEEDS_ATTENTION_COUNT_FIELD_NUMBER: _ClassVar[int]
    TOTALS_FIELD_NUMBER: _ClassVar[int]
    repositories: _containers.RepeatedCompositeFieldContainer[Repository]
    next_page_token: str
    total_size: int
    ok_count: int
    needs_attention_count: int
    totals: LakeTotals
    def __init__(self, repositories: _Optional[_Iterable[_Union[Repository, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ..., ok_count: _Optional[int] = ..., needs_attention_count: _Optional[int] = ..., totals: _Optional[_Union[LakeTotals, _Mapping]] = ...) -> None: ...

class LakeTotals(_message.Message):
    __slots__ = ("changes", "people", "files", "bytes", "first_change_time", "last_change_time", "repositories")
    CHANGES_FIELD_NUMBER: _ClassVar[int]
    PEOPLE_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    FIRST_CHANGE_TIME_FIELD_NUMBER: _ClassVar[int]
    LAST_CHANGE_TIME_FIELD_NUMBER: _ClassVar[int]
    REPOSITORIES_FIELD_NUMBER: _ClassVar[int]
    changes: int
    people: int
    files: int
    bytes: int
    first_change_time: _timestamp_pb2.Timestamp
    last_change_time: _timestamp_pb2.Timestamp
    repositories: int
    def __init__(self, changes: _Optional[int] = ..., people: _Optional[int] = ..., files: _Optional[int] = ..., bytes: _Optional[int] = ..., first_change_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_change_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., repositories: _Optional[int] = ...) -> None: ...

class RepositoryStats(_message.Message):
    __slots__ = ("head_commit", "monthly_commits", "first_month", "changes", "people", "top_people", "files", "bytes", "last_change_time", "last_change_author", "last_error")
    HEAD_COMMIT_FIELD_NUMBER: _ClassVar[int]
    MONTHLY_COMMITS_FIELD_NUMBER: _ClassVar[int]
    FIRST_MONTH_FIELD_NUMBER: _ClassVar[int]
    CHANGES_FIELD_NUMBER: _ClassVar[int]
    PEOPLE_FIELD_NUMBER: _ClassVar[int]
    TOP_PEOPLE_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    LAST_CHANGE_TIME_FIELD_NUMBER: _ClassVar[int]
    LAST_CHANGE_AUTHOR_FIELD_NUMBER: _ClassVar[int]
    LAST_ERROR_FIELD_NUMBER: _ClassVar[int]
    head_commit: str
    monthly_commits: _containers.RepeatedScalarFieldContainer[int]
    first_month: str
    changes: int
    people: int
    top_people: _containers.RepeatedScalarFieldContainer[str]
    files: int
    bytes: int
    last_change_time: _timestamp_pb2.Timestamp
    last_change_author: str
    last_error: str
    def __init__(self, head_commit: _Optional[str] = ..., monthly_commits: _Optional[_Iterable[int]] = ..., first_month: _Optional[str] = ..., changes: _Optional[int] = ..., people: _Optional[int] = ..., top_people: _Optional[_Iterable[str]] = ..., files: _Optional[int] = ..., bytes: _Optional[int] = ..., last_change_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_change_author: _Optional[str] = ..., last_error: _Optional[str] = ...) -> None: ...

class Repository(_message.Message):
    __slots__ = ("id", "name", "identity_key", "object_format", "default_branch", "last_snapshot", "sync_interval_seconds", "last_sync_time", "last_sync_status", "next_sync_time", "sync_job", "stats")
    ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    IDENTITY_KEY_FIELD_NUMBER: _ClassVar[int]
    OBJECT_FORMAT_FIELD_NUMBER: _ClassVar[int]
    DEFAULT_BRANCH_FIELD_NUMBER: _ClassVar[int]
    LAST_SNAPSHOT_FIELD_NUMBER: _ClassVar[int]
    SYNC_INTERVAL_SECONDS_FIELD_NUMBER: _ClassVar[int]
    LAST_SYNC_TIME_FIELD_NUMBER: _ClassVar[int]
    LAST_SYNC_STATUS_FIELD_NUMBER: _ClassVar[int]
    NEXT_SYNC_TIME_FIELD_NUMBER: _ClassVar[int]
    SYNC_JOB_FIELD_NUMBER: _ClassVar[int]
    STATS_FIELD_NUMBER: _ClassVar[int]
    id: str
    name: str
    identity_key: str
    object_format: str
    default_branch: str
    last_snapshot: str
    sync_interval_seconds: int
    last_sync_time: _timestamp_pb2.Timestamp
    last_sync_status: str
    next_sync_time: _timestamp_pb2.Timestamp
    sync_job: SyncJob
    stats: RepositoryStats
    def __init__(self, id: _Optional[str] = ..., name: _Optional[str] = ..., identity_key: _Optional[str] = ..., object_format: _Optional[str] = ..., default_branch: _Optional[str] = ..., last_snapshot: _Optional[str] = ..., sync_interval_seconds: _Optional[int] = ..., last_sync_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_sync_status: _Optional[str] = ..., next_sync_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., sync_job: _Optional[_Union[SyncJob, _Mapping]] = ..., stats: _Optional[_Union[RepositoryStats, _Mapping]] = ...) -> None: ...

class ListRefsRequest(_message.Message):
    __slots__ = ("repo", "kind", "page_size", "page_token")
    REPO_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    repo: str
    kind: str
    page_size: int
    page_token: str
    def __init__(self, repo: _Optional[str] = ..., kind: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListRefsResponse(_message.Message):
    __slots__ = ("repo", "refs", "next_page_token", "snapshot", "total_size")
    REPO_FIELD_NUMBER: _ClassVar[int]
    REFS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    SNAPSHOT_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    repo: str
    refs: _containers.RepeatedCompositeFieldContainer[Ref]
    next_page_token: str
    snapshot: str
    total_size: int
    def __init__(self, repo: _Optional[str] = ..., refs: _Optional[_Iterable[_Union[Ref, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., snapshot: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class Ref(_message.Message):
    __slots__ = ("name", "short_name", "kind", "target", "commit", "selected")
    NAME_FIELD_NUMBER: _ClassVar[int]
    SHORT_NAME_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    TARGET_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    SELECTED_FIELD_NUMBER: _ClassVar[int]
    name: str
    short_name: str
    kind: str
    target: str
    commit: str
    selected: bool
    def __init__(self, name: _Optional[str] = ..., short_name: _Optional[str] = ..., kind: _Optional[str] = ..., target: _Optional[str] = ..., commit: _Optional[str] = ..., selected: _Optional[bool] = ...) -> None: ...

class ResolveRequest(_message.Message):
    __slots__ = ("repo", "rev", "path")
    REPO_FIELD_NUMBER: _ClassVar[int]
    REV_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    repo: str
    rev: str
    path: str
    def __init__(self, repo: _Optional[str] = ..., rev: _Optional[str] = ..., path: _Optional[str] = ...) -> None: ...

class ResolveResponse(_message.Message):
    __slots__ = ("repo", "commit", "object", "kind", "mode", "path", "snapshot")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    OBJECT_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    MODE_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    SNAPSHOT_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    object: str
    kind: str
    mode: str
    path: str
    snapshot: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., object: _Optional[str] = ..., kind: _Optional[str] = ..., mode: _Optional[str] = ..., path: _Optional[str] = ..., snapshot: _Optional[str] = ...) -> None: ...

class GetTreeRequest(_message.Message):
    __slots__ = ("repo", "commit", "path")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ...) -> None: ...

class GetTreeResponse(_message.Message):
    __slots__ = ("commit", "path", "tree", "entries")
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    TREE_FIELD_NUMBER: _ClassVar[int]
    ENTRIES_FIELD_NUMBER: _ClassVar[int]
    commit: str
    path: str
    tree: str
    entries: _containers.RepeatedCompositeFieldContainer[TreeEntry]
    def __init__(self, commit: _Optional[str] = ..., path: _Optional[str] = ..., tree: _Optional[str] = ..., entries: _Optional[_Iterable[_Union[TreeEntry, _Mapping]]] = ...) -> None: ...

class TreeEntry(_message.Message):
    __slots__ = ("name", "path", "kind", "mode", "oid", "size", "lines", "binary", "language", "vendored", "generated", "test", "documentation", "symlink_target", "last_change", "commits", "authors", "role")
    NAME_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    MODE_FIELD_NUMBER: _ClassVar[int]
    OID_FIELD_NUMBER: _ClassVar[int]
    SIZE_FIELD_NUMBER: _ClassVar[int]
    LINES_FIELD_NUMBER: _ClassVar[int]
    BINARY_FIELD_NUMBER: _ClassVar[int]
    LANGUAGE_FIELD_NUMBER: _ClassVar[int]
    VENDORED_FIELD_NUMBER: _ClassVar[int]
    GENERATED_FIELD_NUMBER: _ClassVar[int]
    TEST_FIELD_NUMBER: _ClassVar[int]
    DOCUMENTATION_FIELD_NUMBER: _ClassVar[int]
    SYMLINK_TARGET_FIELD_NUMBER: _ClassVar[int]
    LAST_CHANGE_FIELD_NUMBER: _ClassVar[int]
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    AUTHORS_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    name: str
    path: str
    kind: str
    mode: str
    oid: str
    size: int
    lines: int
    binary: bool
    language: str
    vendored: bool
    generated: bool
    test: bool
    documentation: bool
    symlink_target: str
    last_change: CommitSummary
    commits: int
    authors: int
    role: str
    def __init__(self, name: _Optional[str] = ..., path: _Optional[str] = ..., kind: _Optional[str] = ..., mode: _Optional[str] = ..., oid: _Optional[str] = ..., size: _Optional[int] = ..., lines: _Optional[int] = ..., binary: _Optional[bool] = ..., language: _Optional[str] = ..., vendored: _Optional[bool] = ..., generated: _Optional[bool] = ..., test: _Optional[bool] = ..., documentation: _Optional[bool] = ..., symlink_target: _Optional[str] = ..., last_change: _Optional[_Union[CommitSummary, _Mapping]] = ..., commits: _Optional[int] = ..., authors: _Optional[int] = ..., role: _Optional[str] = ...) -> None: ...

class CommitSummary(_message.Message):
    __slots__ = ("commit", "author_time", "author", "subject", "profile", "commit_time")
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_TIME_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_FIELD_NUMBER: _ClassVar[int]
    SUBJECT_FIELD_NUMBER: _ClassVar[int]
    PROFILE_FIELD_NUMBER: _ClassVar[int]
    COMMIT_TIME_FIELD_NUMBER: _ClassVar[int]
    commit: str
    author_time: _timestamp_pb2.Timestamp
    author: str
    subject: str
    profile: Profile
    commit_time: _timestamp_pb2.Timestamp
    def __init__(self, commit: _Optional[str] = ..., author_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., author: _Optional[str] = ..., subject: _Optional[str] = ..., profile: _Optional[_Union[Profile, _Mapping]] = ..., commit_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class Profile(_message.Message):
    __slots__ = ("forge", "login", "url", "bot", "unlinked")
    FORGE_FIELD_NUMBER: _ClassVar[int]
    LOGIN_FIELD_NUMBER: _ClassVar[int]
    URL_FIELD_NUMBER: _ClassVar[int]
    BOT_FIELD_NUMBER: _ClassVar[int]
    UNLINKED_FIELD_NUMBER: _ClassVar[int]
    forge: str
    login: str
    url: str
    bot: bool
    unlinked: bool
    def __init__(self, forge: _Optional[str] = ..., login: _Optional[str] = ..., url: _Optional[str] = ..., bot: _Optional[bool] = ..., unlinked: _Optional[bool] = ...) -> None: ...

class GetFileRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "content", "start_line", "end_line", "match")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    CONTENT_FIELD_NUMBER: _ClassVar[int]
    START_LINE_FIELD_NUMBER: _ClassVar[int]
    END_LINE_FIELD_NUMBER: _ClassVar[int]
    MATCH_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    content: bool
    start_line: int
    end_line: int
    match: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., content: _Optional[bool] = ..., start_line: _Optional[int] = ..., end_line: _Optional[int] = ..., match: _Optional[str] = ...) -> None: ...

class GetFileResponse(_message.Message):
    __slots__ = ("commit", "entry", "owners", "co_changes", "raw_url", "text", "binary", "total_lines", "truncated", "next_start_line", "manifest")
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    ENTRY_FIELD_NUMBER: _ClassVar[int]
    OWNERS_FIELD_NUMBER: _ClassVar[int]
    CO_CHANGES_FIELD_NUMBER: _ClassVar[int]
    RAW_URL_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    BINARY_FIELD_NUMBER: _ClassVar[int]
    TOTAL_LINES_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    NEXT_START_LINE_FIELD_NUMBER: _ClassVar[int]
    MANIFEST_FIELD_NUMBER: _ClassVar[int]
    commit: str
    entry: TreeEntry
    owners: _containers.RepeatedCompositeFieldContainer[Owner]
    co_changes: _containers.RepeatedCompositeFieldContainer[CoChange]
    raw_url: str
    text: str
    binary: bool
    total_lines: int
    truncated: bool
    next_start_line: int
    manifest: ManifestCounts
    def __init__(self, commit: _Optional[str] = ..., entry: _Optional[_Union[TreeEntry, _Mapping]] = ..., owners: _Optional[_Iterable[_Union[Owner, _Mapping]]] = ..., co_changes: _Optional[_Iterable[_Union[CoChange, _Mapping]]] = ..., raw_url: _Optional[str] = ..., text: _Optional[str] = ..., binary: _Optional[bool] = ..., total_lines: _Optional[int] = ..., truncated: _Optional[bool] = ..., next_start_line: _Optional[int] = ..., manifest: _Optional[_Union[ManifestCounts, _Mapping]] = ...) -> None: ...

class ManifestCounts(_message.Message):
    __slots__ = ("ecosystem", "direct", "indirect")
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    DIRECT_FIELD_NUMBER: _ClassVar[int]
    INDIRECT_FIELD_NUMBER: _ClassVar[int]
    ecosystem: str
    direct: int
    indirect: int
    def __init__(self, ecosystem: _Optional[str] = ..., direct: _Optional[int] = ..., indirect: _Optional[int] = ...) -> None: ...

class Owner(_message.Message):
    __slots__ = ("name", "email", "commits", "first_time", "last_time", "profile", "name_source")
    NAME_FIELD_NUMBER: _ClassVar[int]
    EMAIL_FIELD_NUMBER: _ClassVar[int]
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    FIRST_TIME_FIELD_NUMBER: _ClassVar[int]
    LAST_TIME_FIELD_NUMBER: _ClassVar[int]
    PROFILE_FIELD_NUMBER: _ClassVar[int]
    NAME_SOURCE_FIELD_NUMBER: _ClassVar[int]
    name: str
    email: str
    commits: int
    first_time: _timestamp_pb2.Timestamp
    last_time: _timestamp_pb2.Timestamp
    profile: Profile
    name_source: NameSource
    def __init__(self, name: _Optional[str] = ..., email: _Optional[str] = ..., commits: _Optional[int] = ..., first_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., profile: _Optional[_Union[Profile, _Mapping]] = ..., name_source: _Optional[_Union[NameSource, str]] = ...) -> None: ...

class CoChange(_message.Message):
    __slots__ = ("path", "commits")
    PATH_FIELD_NUMBER: _ClassVar[int]
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    path: str
    commits: int
    def __init__(self, path: _Optional[str] = ..., commits: _Optional[int] = ...) -> None: ...

class GetSyntaxRequest(_message.Message):
    __slots__ = ("repo", "commit", "path")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ...) -> None: ...

class GetSyntaxResponse(_message.Message):
    __slots__ = ("commit", "path", "blob", "language", "parser", "status", "error", "stored", "nodes")
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    BLOB_FIELD_NUMBER: _ClassVar[int]
    LANGUAGE_FIELD_NUMBER: _ClassVar[int]
    PARSER_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    STORED_FIELD_NUMBER: _ClassVar[int]
    NODES_FIELD_NUMBER: _ClassVar[int]
    commit: str
    path: str
    blob: str
    language: str
    parser: str
    status: str
    error: str
    stored: bool
    nodes: _containers.RepeatedCompositeFieldContainer[SyntaxNode]
    def __init__(self, commit: _Optional[str] = ..., path: _Optional[str] = ..., blob: _Optional[str] = ..., language: _Optional[str] = ..., parser: _Optional[str] = ..., status: _Optional[str] = ..., error: _Optional[str] = ..., stored: _Optional[bool] = ..., nodes: _Optional[_Iterable[_Union[SyntaxNode, _Mapping]]] = ...) -> None: ...

class SyntaxNode(_message.Message):
    __slots__ = ("kind", "parent", "depth", "start", "end", "name", "name_raw")
    KIND_FIELD_NUMBER: _ClassVar[int]
    PARENT_FIELD_NUMBER: _ClassVar[int]
    DEPTH_FIELD_NUMBER: _ClassVar[int]
    START_FIELD_NUMBER: _ClassVar[int]
    END_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    NAME_RAW_FIELD_NUMBER: _ClassVar[int]
    kind: str
    parent: int
    depth: int
    start: int
    end: int
    name: str
    name_raw: bytes
    def __init__(self, kind: _Optional[str] = ..., parent: _Optional[int] = ..., depth: _Optional[int] = ..., start: _Optional[int] = ..., end: _Optional[int] = ..., name: _Optional[str] = ..., name_raw: _Optional[bytes] = ...) -> None: ...

class ListHistoryRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "page_token", "limit", "since", "until", "page_size", "oldest_first")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    OLDEST_FIRST_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    page_token: str
    limit: int
    since: _timestamp_pb2.Timestamp
    until: _timestamp_pb2.Timestamp
    page_size: int
    oldest_first: bool
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., page_token: _Optional[str] = ..., limit: _Optional[int] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., page_size: _Optional[int] = ..., oldest_first: _Optional[bool] = ...) -> None: ...

class ListHistoryResponse(_message.Message):
    __slots__ = ("commits", "next_page_token")
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    commits: _containers.RepeatedCompositeFieldContainer[CommitSummary]
    next_page_token: str
    def __init__(self, commits: _Optional[_Iterable[_Union[CommitSummary, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class StreamHistoryRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "since", "until", "chunk", "paths")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    CHUNK_FIELD_NUMBER: _ClassVar[int]
    PATHS_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    since: _timestamp_pb2.Timestamp
    until: _timestamp_pb2.Timestamp
    chunk: int
    paths: bool
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., chunk: _Optional[int] = ..., paths: _Optional[bool] = ...) -> None: ...

class HistoryCommit(_message.Message):
    __slots__ = ("commit", "changed", "added", "deleted", "paths", "paths_cut")
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    CHANGED_FIELD_NUMBER: _ClassVar[int]
    ADDED_FIELD_NUMBER: _ClassVar[int]
    DELETED_FIELD_NUMBER: _ClassVar[int]
    PATHS_FIELD_NUMBER: _ClassVar[int]
    PATHS_CUT_FIELD_NUMBER: _ClassVar[int]
    commit: CommitSummary
    changed: int
    added: int
    deleted: int
    paths: _containers.RepeatedScalarFieldContainer[str]
    paths_cut: bool
    def __init__(self, commit: _Optional[_Union[CommitSummary, _Mapping]] = ..., changed: _Optional[int] = ..., added: _Optional[int] = ..., deleted: _Optional[int] = ..., paths: _Optional[_Iterable[str]] = ..., paths_cut: _Optional[bool] = ...) -> None: ...

class StreamHistoryResponse(_message.Message):
    __slots__ = ("commits", "sent", "done")
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    SENT_FIELD_NUMBER: _ClassVar[int]
    DONE_FIELD_NUMBER: _ClassVar[int]
    commits: _containers.RepeatedCompositeFieldContainer[HistoryCommit]
    sent: int
    done: bool
    def __init__(self, commits: _Optional[_Iterable[_Union[HistoryCommit, _Mapping]]] = ..., sent: _Optional[int] = ..., done: _Optional[bool] = ...) -> None: ...

class StreamTimeLapseRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "bucket", "since", "until", "from_commit")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    BUCKET_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    FROM_COMMIT_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    bucket: str
    since: _timestamp_pb2.Timestamp
    until: _timestamp_pb2.Timestamp
    from_commit: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., bucket: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., from_commit: _Optional[str] = ...) -> None: ...

class TimeLapseChange(_message.Message):
    __slots__ = ("path", "status", "size", "lines", "language", "role")
    PATH_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    SIZE_FIELD_NUMBER: _ClassVar[int]
    LINES_FIELD_NUMBER: _ClassVar[int]
    LANGUAGE_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    path: str
    status: str
    size: int
    lines: int
    language: str
    role: str
    def __init__(self, path: _Optional[str] = ..., status: _Optional[str] = ..., size: _Optional[int] = ..., lines: _Optional[int] = ..., language: _Optional[str] = ..., role: _Optional[str] = ...) -> None: ...

class StreamTimeLapseResponse(_message.Message):
    __slots__ = ("start", "commit", "commits", "authors", "changes", "frame_end", "frame", "frames", "done")
    START_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    AUTHORS_FIELD_NUMBER: _ClassVar[int]
    CHANGES_FIELD_NUMBER: _ClassVar[int]
    FRAME_END_FIELD_NUMBER: _ClassVar[int]
    FRAME_FIELD_NUMBER: _ClassVar[int]
    FRAMES_FIELD_NUMBER: _ClassVar[int]
    DONE_FIELD_NUMBER: _ClassVar[int]
    start: _timestamp_pb2.Timestamp
    commit: str
    commits: int
    authors: int
    changes: _containers.RepeatedCompositeFieldContainer[TimeLapseChange]
    frame_end: bool
    frame: int
    frames: int
    done: bool
    def __init__(self, start: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., commit: _Optional[str] = ..., commits: _Optional[int] = ..., authors: _Optional[int] = ..., changes: _Optional[_Iterable[_Union[TimeLapseChange, _Mapping]]] = ..., frame_end: _Optional[bool] = ..., frame: _Optional[int] = ..., frames: _Optional[int] = ..., done: _Optional[bool] = ...) -> None: ...

class StreamActivityRequest(_message.Message):
    __slots__ = ("repo", "commit", "paths", "bucket", "since", "until")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATHS_FIELD_NUMBER: _ClassVar[int]
    BUCKET_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    paths: _containers.RepeatedScalarFieldContainer[str]
    bucket: str
    since: _timestamp_pb2.Timestamp
    until: _timestamp_pb2.Timestamp
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., paths: _Optional[_Iterable[str]] = ..., bucket: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class StreamActivityResponse(_message.Message):
    __slots__ = ("path", "buckets", "sent", "total", "done")
    PATH_FIELD_NUMBER: _ClassVar[int]
    BUCKETS_FIELD_NUMBER: _ClassVar[int]
    SENT_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    DONE_FIELD_NUMBER: _ClassVar[int]
    path: str
    buckets: _containers.RepeatedCompositeFieldContainer[ActivityBucket]
    sent: int
    total: int
    done: bool
    def __init__(self, path: _Optional[str] = ..., buckets: _Optional[_Iterable[_Union[ActivityBucket, _Mapping]]] = ..., sent: _Optional[int] = ..., total: _Optional[int] = ..., done: _Optional[bool] = ...) -> None: ...

class StreamUpkeepRequest(_message.Message):
    __slots__ = ("repo", "commit", "paths", "as_of")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATHS_FIELD_NUMBER: _ClassVar[int]
    AS_OF_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    paths: _containers.RepeatedScalarFieldContainer[str]
    as_of: _timestamp_pb2.Timestamp
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., paths: _Optional[_Iterable[str]] = ..., as_of: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class StreamUpkeepResponse(_message.Message):
    __slots__ = ("path", "upkeep", "sent", "total", "done")
    PATH_FIELD_NUMBER: _ClassVar[int]
    UPKEEP_FIELD_NUMBER: _ClassVar[int]
    SENT_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    DONE_FIELD_NUMBER: _ClassVar[int]
    path: str
    upkeep: GetUpkeepResponse
    sent: int
    total: int
    done: bool
    def __init__(self, path: _Optional[str] = ..., upkeep: _Optional[_Union[GetUpkeepResponse, _Mapping]] = ..., sent: _Optional[int] = ..., total: _Optional[int] = ..., done: _Optional[bool] = ...) -> None: ...

class GetCommitRequest(_message.Message):
    __slots__ = ("repo", "commit")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ...) -> None: ...

class GetCommitResponse(_message.Message):
    __slots__ = ("commit", "tree", "parents", "author", "committer", "message", "changes")
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    TREE_FIELD_NUMBER: _ClassVar[int]
    PARENTS_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_FIELD_NUMBER: _ClassVar[int]
    COMMITTER_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    CHANGES_FIELD_NUMBER: _ClassVar[int]
    commit: str
    tree: str
    parents: _containers.RepeatedScalarFieldContainer[str]
    author: Signature
    committer: Signature
    message: str
    changes: _containers.RepeatedCompositeFieldContainer[FileChange]
    def __init__(self, commit: _Optional[str] = ..., tree: _Optional[str] = ..., parents: _Optional[_Iterable[str]] = ..., author: _Optional[_Union[Signature, _Mapping]] = ..., committer: _Optional[_Union[Signature, _Mapping]] = ..., message: _Optional[str] = ..., changes: _Optional[_Iterable[_Union[FileChange, _Mapping]]] = ...) -> None: ...

class Signature(_message.Message):
    __slots__ = ("name", "email", "time", "tz_minutes")
    NAME_FIELD_NUMBER: _ClassVar[int]
    EMAIL_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    TZ_MINUTES_FIELD_NUMBER: _ClassVar[int]
    name: str
    email: str
    time: _timestamp_pb2.Timestamp
    tz_minutes: int
    def __init__(self, name: _Optional[str] = ..., email: _Optional[str] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., tz_minutes: _Optional[int] = ...) -> None: ...

class FileChange(_message.Message):
    __slots__ = ("status", "path", "old_mode", "new_mode", "old_oid", "new_oid", "additions", "deletions", "binary")
    STATUS_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    OLD_MODE_FIELD_NUMBER: _ClassVar[int]
    NEW_MODE_FIELD_NUMBER: _ClassVar[int]
    OLD_OID_FIELD_NUMBER: _ClassVar[int]
    NEW_OID_FIELD_NUMBER: _ClassVar[int]
    ADDITIONS_FIELD_NUMBER: _ClassVar[int]
    DELETIONS_FIELD_NUMBER: _ClassVar[int]
    BINARY_FIELD_NUMBER: _ClassVar[int]
    status: str
    path: str
    old_mode: str
    new_mode: str
    old_oid: str
    new_oid: str
    additions: int
    deletions: int
    binary: bool
    def __init__(self, status: _Optional[str] = ..., path: _Optional[str] = ..., old_mode: _Optional[str] = ..., new_mode: _Optional[str] = ..., old_oid: _Optional[str] = ..., new_oid: _Optional[str] = ..., additions: _Optional[int] = ..., deletions: _Optional[int] = ..., binary: _Optional[bool] = ...) -> None: ...

class GetReviewRequest(_message.Message):
    __slots__ = ("repo", "commit")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ...) -> None: ...

class GetReviewResponse(_message.Message):
    __slots__ = ("review",)
    REVIEW_FIELD_NUMBER: _ClassVar[int]
    review: Review
    def __init__(self, review: _Optional[_Union[Review, _Mapping]] = ...) -> None: ...

class Review(_message.Message):
    __slots__ = ("kind", "number", "url", "title", "state", "author", "reviewers", "messages", "comments", "fetched")
    KIND_FIELD_NUMBER: _ClassVar[int]
    NUMBER_FIELD_NUMBER: _ClassVar[int]
    URL_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_FIELD_NUMBER: _ClassVar[int]
    REVIEWERS_FIELD_NUMBER: _ClassVar[int]
    MESSAGES_FIELD_NUMBER: _ClassVar[int]
    COMMENTS_FIELD_NUMBER: _ClassVar[int]
    FETCHED_FIELD_NUMBER: _ClassVar[int]
    kind: str
    number: int
    url: str
    title: str
    state: str
    author: str
    reviewers: _containers.RepeatedCompositeFieldContainer[Reviewer]
    messages: _containers.RepeatedCompositeFieldContainer[ReviewMessage]
    comments: _containers.RepeatedCompositeFieldContainer[ReviewComment]
    fetched: _timestamp_pb2.Timestamp
    def __init__(self, kind: _Optional[str] = ..., number: _Optional[int] = ..., url: _Optional[str] = ..., title: _Optional[str] = ..., state: _Optional[str] = ..., author: _Optional[str] = ..., reviewers: _Optional[_Iterable[_Union[Reviewer, _Mapping]]] = ..., messages: _Optional[_Iterable[_Union[ReviewMessage, _Mapping]]] = ..., comments: _Optional[_Iterable[_Union[ReviewComment, _Mapping]]] = ..., fetched: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class Reviewer(_message.Message):
    __slots__ = ("name", "verdict")
    NAME_FIELD_NUMBER: _ClassVar[int]
    VERDICT_FIELD_NUMBER: _ClassVar[int]
    name: str
    verdict: str
    def __init__(self, name: _Optional[str] = ..., verdict: _Optional[str] = ...) -> None: ...

class ReviewMessage(_message.Message):
    __slots__ = ("author", "time", "body")
    AUTHOR_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    author: str
    time: _timestamp_pb2.Timestamp
    body: str
    def __init__(self, author: _Optional[str] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., body: _Optional[str] = ...) -> None: ...

class ReviewComment(_message.Message):
    __slots__ = ("author", "time", "path", "line", "side", "body")
    AUTHOR_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    SIDE_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    author: str
    time: _timestamp_pb2.Timestamp
    path: str
    line: int
    side: str
    body: str
    def __init__(self, author: _Optional[str] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., path: _Optional[str] = ..., line: _Optional[int] = ..., side: _Optional[str] = ..., body: _Optional[str] = ...) -> None: ...

class WatchSnapshotsRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class WatchSnapshotsResponse(_message.Message):
    __slots__ = ("manifest_seq", "repositories")
    MANIFEST_SEQ_FIELD_NUMBER: _ClassVar[int]
    REPOSITORIES_FIELD_NUMBER: _ClassVar[int]
    manifest_seq: int
    repositories: _containers.RepeatedCompositeFieldContainer[RepositorySnapshot]
    def __init__(self, manifest_seq: _Optional[int] = ..., repositories: _Optional[_Iterable[_Union[RepositorySnapshot, _Mapping]]] = ...) -> None: ...

class RepositorySnapshot(_message.Message):
    __slots__ = ("repo", "snapshot")
    REPO_FIELD_NUMBER: _ClassVar[int]
    SNAPSHOT_FIELD_NUMBER: _ClassVar[int]
    repo: str
    snapshot: str
    def __init__(self, repo: _Optional[str] = ..., snapshot: _Optional[str] = ...) -> None: ...

class FindFilesRequest(_message.Message):
    __slots__ = ("repo", "commit", "text", "limit", "exclude")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    EXCLUDE_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    text: str
    limit: int
    exclude: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., text: _Optional[str] = ..., limit: _Optional[int] = ..., exclude: _Optional[str] = ...) -> None: ...

class FindFilesResponse(_message.Message):
    __slots__ = ("files", "total")
    FILES_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    files: _containers.RepeatedCompositeFieldContainer[FileMatch]
    total: int
    def __init__(self, files: _Optional[_Iterable[_Union[FileMatch, _Mapping]]] = ..., total: _Optional[int] = ...) -> None: ...

class FileMatch(_message.Message):
    __slots__ = ("path", "kind", "mode", "oid")
    PATH_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    MODE_FIELD_NUMBER: _ClassVar[int]
    OID_FIELD_NUMBER: _ClassVar[int]
    path: str
    kind: str
    mode: str
    oid: str
    def __init__(self, path: _Optional[str] = ..., kind: _Optional[str] = ..., mode: _Optional[str] = ..., oid: _Optional[str] = ...) -> None: ...

class GetActivityRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "bucket", "since", "until")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    BUCKET_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    bucket: str
    since: _timestamp_pb2.Timestamp
    until: _timestamp_pb2.Timestamp
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., bucket: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class GetActivityResponse(_message.Message):
    __slots__ = ("buckets",)
    BUCKETS_FIELD_NUMBER: _ClassVar[int]
    buckets: _containers.RepeatedCompositeFieldContainer[ActivityBucket]
    def __init__(self, buckets: _Optional[_Iterable[_Union[ActivityBucket, _Mapping]]] = ...) -> None: ...

class ActivityBucket(_message.Message):
    __slots__ = ("start", "commits", "authors", "commit", "author_time", "first_commit")
    START_FIELD_NUMBER: _ClassVar[int]
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    AUTHORS_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_TIME_FIELD_NUMBER: _ClassVar[int]
    FIRST_COMMIT_FIELD_NUMBER: _ClassVar[int]
    start: _timestamp_pb2.Timestamp
    commits: int
    authors: int
    commit: str
    author_time: _timestamp_pb2.Timestamp
    first_commit: str
    def __init__(self, start: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., commits: _Optional[int] = ..., authors: _Optional[int] = ..., commit: _Optional[str] = ..., author_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., first_commit: _Optional[str] = ...) -> None: ...

class ListFileStatsRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "limit")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    limit: int
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., limit: _Optional[int] = ...) -> None: ...

class ListFileStatsResponse(_message.Message):
    __slots__ = ("files", "total")
    FILES_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    files: _containers.RepeatedCompositeFieldContainer[FileStat]
    total: int
    def __init__(self, files: _Optional[_Iterable[_Union[FileStat, _Mapping]]] = ..., total: _Optional[int] = ...) -> None: ...

class GetFileSummaryRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "top")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    TOP_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    top: int
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., top: _Optional[int] = ...) -> None: ...

class GetFileSummaryResponse(_message.Message):
    __slots__ = ("files", "bytes", "lines", "folders", "top", "languages")
    FILES_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    LINES_FIELD_NUMBER: _ClassVar[int]
    FOLDERS_FIELD_NUMBER: _ClassVar[int]
    TOP_FIELD_NUMBER: _ClassVar[int]
    LANGUAGES_FIELD_NUMBER: _ClassVar[int]
    files: int
    bytes: int
    lines: int
    folders: int
    top: _containers.RepeatedCompositeFieldContainer[FileStat]
    languages: _containers.RepeatedCompositeFieldContainer[LanguageCount]
    def __init__(self, files: _Optional[int] = ..., bytes: _Optional[int] = ..., lines: _Optional[int] = ..., folders: _Optional[int] = ..., top: _Optional[_Iterable[_Union[FileStat, _Mapping]]] = ..., languages: _Optional[_Iterable[_Union[LanguageCount, _Mapping]]] = ...) -> None: ...

class LanguageCount(_message.Message):
    __slots__ = ("language", "files", "lines")
    LANGUAGE_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    LINES_FIELD_NUMBER: _ClassVar[int]
    language: str
    files: int
    lines: int
    def __init__(self, language: _Optional[str] = ..., files: _Optional[int] = ..., lines: _Optional[int] = ...) -> None: ...

class FileStat(_message.Message):
    __slots__ = ("path", "kind", "size", "lines", "language", "commits", "authors", "last_commit", "last_time", "role")
    PATH_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    SIZE_FIELD_NUMBER: _ClassVar[int]
    LINES_FIELD_NUMBER: _ClassVar[int]
    LANGUAGE_FIELD_NUMBER: _ClassVar[int]
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    AUTHORS_FIELD_NUMBER: _ClassVar[int]
    LAST_COMMIT_FIELD_NUMBER: _ClassVar[int]
    LAST_TIME_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    path: str
    kind: str
    size: int
    lines: int
    language: str
    commits: int
    authors: int
    last_commit: str
    last_time: _timestamp_pb2.Timestamp
    role: str
    def __init__(self, path: _Optional[str] = ..., kind: _Optional[str] = ..., size: _Optional[int] = ..., lines: _Optional[int] = ..., language: _Optional[str] = ..., commits: _Optional[int] = ..., authors: _Optional[int] = ..., last_commit: _Optional[str] = ..., last_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., role: _Optional[str] = ...) -> None: ...

class StreamFileStatsRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "chunk")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    CHUNK_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    chunk: int
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., chunk: _Optional[int] = ...) -> None: ...

class StreamFileStatsResponse(_message.Message):
    __slots__ = ("files", "sent", "total", "done")
    FILES_FIELD_NUMBER: _ClassVar[int]
    SENT_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    DONE_FIELD_NUMBER: _ClassVar[int]
    files: _containers.RepeatedCompositeFieldContainer[FileStat]
    sent: int
    total: int
    done: bool
    def __init__(self, files: _Optional[_Iterable[_Union[FileStat, _Mapping]]] = ..., sent: _Optional[int] = ..., total: _Optional[int] = ..., done: _Optional[bool] = ...) -> None: ...

class ListAuthorsRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "since", "until", "limit", "active_since")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    ACTIVE_SINCE_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    since: _timestamp_pb2.Timestamp
    until: _timestamp_pb2.Timestamp
    limit: int
    active_since: _timestamp_pb2.Timestamp
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., limit: _Optional[int] = ..., active_since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ListAuthorsResponse(_message.Message):
    __slots__ = ("authors", "total", "active")
    AUTHORS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    ACTIVE_FIELD_NUMBER: _ClassVar[int]
    authors: _containers.RepeatedCompositeFieldContainer[Owner]
    total: int
    active: int
    def __init__(self, authors: _Optional[_Iterable[_Union[Owner, _Mapping]]] = ..., total: _Optional[int] = ..., active: _Optional[int] = ...) -> None: ...

class GetUpkeepRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "as_of")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    AS_OF_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    as_of: _timestamp_pb2.Timestamp
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., as_of: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class GetUpkeepResponse(_message.Message):
    __slots__ = ("last_change", "months_idle", "active_authors", "authors", "as_of")
    LAST_CHANGE_FIELD_NUMBER: _ClassVar[int]
    MONTHS_IDLE_FIELD_NUMBER: _ClassVar[int]
    ACTIVE_AUTHORS_FIELD_NUMBER: _ClassVar[int]
    AUTHORS_FIELD_NUMBER: _ClassVar[int]
    AS_OF_FIELD_NUMBER: _ClassVar[int]
    last_change: _timestamp_pb2.Timestamp
    months_idle: int
    active_authors: _containers.RepeatedCompositeFieldContainer[Owner]
    authors: int
    as_of: _timestamp_pb2.Timestamp
    def __init__(self, last_change: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., months_idle: _Optional[int] = ..., active_authors: _Optional[_Iterable[_Union[Owner, _Mapping]]] = ..., authors: _Optional[int] = ..., as_of: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class SearchRequest(_message.Message):
    __slots__ = ("text", "repo", "kinds", "limit", "timeout", "commit", "path")
    TEXT_FIELD_NUMBER: _ClassVar[int]
    REPO_FIELD_NUMBER: _ClassVar[int]
    KINDS_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    TIMEOUT_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    text: str
    repo: str
    kinds: _containers.RepeatedScalarFieldContainer[SearchKind]
    limit: int
    timeout: _duration_pb2.Duration
    commit: str
    path: str
    def __init__(self, text: _Optional[str] = ..., repo: _Optional[str] = ..., kinds: _Optional[_Iterable[_Union[SearchKind, str]]] = ..., limit: _Optional[int] = ..., timeout: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ...) -> None: ...

class SearchResponse(_message.Message):
    __slots__ = ("groups", "read_as")
    GROUPS_FIELD_NUMBER: _ClassVar[int]
    READ_AS_FIELD_NUMBER: _ClassVar[int]
    groups: _containers.RepeatedCompositeFieldContainer[SearchGroup]
    read_as: str
    def __init__(self, groups: _Optional[_Iterable[_Union[SearchGroup, _Mapping]]] = ..., read_as: _Optional[str] = ...) -> None: ...

class SearchGroup(_message.Message):
    __slots__ = ("kind", "total", "more", "partial", "partial_repos", "hits")
    KIND_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    MORE_FIELD_NUMBER: _ClassVar[int]
    PARTIAL_FIELD_NUMBER: _ClassVar[int]
    PARTIAL_REPOS_FIELD_NUMBER: _ClassVar[int]
    HITS_FIELD_NUMBER: _ClassVar[int]
    kind: SearchKind
    total: int
    more: bool
    partial: bool
    partial_repos: _containers.RepeatedScalarFieldContainer[str]
    hits: _containers.RepeatedCompositeFieldContainer[SearchHit]
    def __init__(self, kind: _Optional[_Union[SearchKind, str]] = ..., total: _Optional[int] = ..., more: _Optional[bool] = ..., partial: _Optional[bool] = ..., partial_repos: _Optional[_Iterable[str]] = ..., hits: _Optional[_Iterable[_Union[SearchHit, _Mapping]]] = ...) -> None: ...

class SearchHit(_message.Message):
    __slots__ = ("repo", "commit", "file", "symbol", "commit_hit", "person", "code")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    FILE_FIELD_NUMBER: _ClassVar[int]
    SYMBOL_FIELD_NUMBER: _ClassVar[int]
    COMMIT_HIT_FIELD_NUMBER: _ClassVar[int]
    PERSON_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    file: FileHit
    symbol: SymbolHit
    commit_hit: CommitHit
    person: PersonHit
    code: CodeHit
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., file: _Optional[_Union[FileHit, _Mapping]] = ..., symbol: _Optional[_Union[SymbolHit, _Mapping]] = ..., commit_hit: _Optional[_Union[CommitHit, _Mapping]] = ..., person: _Optional[_Union[PersonHit, _Mapping]] = ..., code: _Optional[_Union[CodeHit, _Mapping]] = ...) -> None: ...

class FileHit(_message.Message):
    __slots__ = ("path", "language")
    PATH_FIELD_NUMBER: _ClassVar[int]
    LANGUAGE_FIELD_NUMBER: _ClassVar[int]
    path: str
    language: str
    def __init__(self, path: _Optional[str] = ..., language: _Optional[str] = ...) -> None: ...

class SymbolHit(_message.Message):
    __slots__ = ("name", "kind", "container", "path", "start_line", "signature", "line")
    NAME_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    CONTAINER_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    START_LINE_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    name: str
    kind: str
    container: str
    path: str
    start_line: int
    signature: str
    line: str
    def __init__(self, name: _Optional[str] = ..., kind: _Optional[str] = ..., container: _Optional[str] = ..., path: _Optional[str] = ..., start_line: _Optional[int] = ..., signature: _Optional[str] = ..., line: _Optional[str] = ...) -> None: ...

class CommitHit(_message.Message):
    __slots__ = ("oid", "subject", "author_name", "author_time")
    OID_FIELD_NUMBER: _ClassVar[int]
    SUBJECT_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_NAME_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_TIME_FIELD_NUMBER: _ClassVar[int]
    oid: str
    subject: str
    author_name: str
    author_time: _timestamp_pb2.Timestamp
    def __init__(self, oid: _Optional[str] = ..., subject: _Optional[str] = ..., author_name: _Optional[str] = ..., author_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class PersonHit(_message.Message):
    __slots__ = ("name", "commits", "last_time", "profile")
    NAME_FIELD_NUMBER: _ClassVar[int]
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    LAST_TIME_FIELD_NUMBER: _ClassVar[int]
    PROFILE_FIELD_NUMBER: _ClassVar[int]
    name: str
    commits: int
    last_time: _timestamp_pb2.Timestamp
    profile: Profile
    def __init__(self, name: _Optional[str] = ..., commits: _Optional[int] = ..., last_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., profile: _Optional[_Union[Profile, _Mapping]] = ...) -> None: ...

class CodeHit(_message.Message):
    __slots__ = ("path", "line", "text", "cut", "ranges", "comment")
    PATH_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    CUT_FIELD_NUMBER: _ClassVar[int]
    RANGES_FIELD_NUMBER: _ClassVar[int]
    COMMENT_FIELD_NUMBER: _ClassVar[int]
    path: str
    line: int
    text: str
    cut: bool
    ranges: _containers.RepeatedCompositeFieldContainer[TextRange]
    comment: bool
    def __init__(self, path: _Optional[str] = ..., line: _Optional[int] = ..., text: _Optional[str] = ..., cut: _Optional[bool] = ..., ranges: _Optional[_Iterable[_Union[TextRange, _Mapping]]] = ..., comment: _Optional[bool] = ...) -> None: ...

class TextRange(_message.Message):
    __slots__ = ("start", "end")
    START_FIELD_NUMBER: _ClassVar[int]
    END_FIELD_NUMBER: _ClassVar[int]
    start: int
    end: int
    def __init__(self, start: _Optional[int] = ..., end: _Optional[int] = ...) -> None: ...

class RunQueryRequest(_message.Message):
    __slots__ = ("sql", "limit", "timeout")
    SQL_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    TIMEOUT_FIELD_NUMBER: _ClassVar[int]
    sql: str
    limit: int
    timeout: _duration_pb2.Duration
    def __init__(self, sql: _Optional[str] = ..., limit: _Optional[int] = ..., timeout: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ...) -> None: ...

class RunQueryResponse(_message.Message):
    __slots__ = ("columns", "rows", "truncated", "types")
    COLUMNS_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    TYPES_FIELD_NUMBER: _ClassVar[int]
    columns: _containers.RepeatedScalarFieldContainer[str]
    rows: _containers.RepeatedCompositeFieldContainer[_struct_pb2.ListValue]
    truncated: bool
    types: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, columns: _Optional[_Iterable[str]] = ..., rows: _Optional[_Iterable[_Union[_struct_pb2.ListValue, _Mapping]]] = ..., truncated: _Optional[bool] = ..., types: _Optional[_Iterable[str]] = ...) -> None: ...

class GetSchemaRequest(_message.Message):
    __slots__ = ("table",)
    TABLE_FIELD_NUMBER: _ClassVar[int]
    table: str
    def __init__(self, table: _Optional[str] = ...) -> None: ...

class GetSchemaResponse(_message.Message):
    __slots__ = ("tables",)
    TABLES_FIELD_NUMBER: _ClassVar[int]
    tables: _containers.RepeatedCompositeFieldContainer[SchemaTable]
    def __init__(self, tables: _Optional[_Iterable[_Union[SchemaTable, _Mapping]]] = ...) -> None: ...

class SchemaTable(_message.Message):
    __slots__ = ("name", "columns")
    NAME_FIELD_NUMBER: _ClassVar[int]
    COLUMNS_FIELD_NUMBER: _ClassVar[int]
    name: str
    columns: _containers.RepeatedCompositeFieldContainer[SchemaColumn]
    def __init__(self, name: _Optional[str] = ..., columns: _Optional[_Iterable[_Union[SchemaColumn, _Mapping]]] = ...) -> None: ...

class SchemaColumn(_message.Message):
    __slots__ = ("name", "type", "description")
    NAME_FIELD_NUMBER: _ClassVar[int]
    TYPE_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    name: str
    type: str
    description: str
    def __init__(self, name: _Optional[str] = ..., type: _Optional[str] = ..., description: _Optional[str] = ...) -> None: ...

class StreamQueryRequest(_message.Message):
    __slots__ = ("sql", "limit", "timeout", "chunk")
    SQL_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    TIMEOUT_FIELD_NUMBER: _ClassVar[int]
    CHUNK_FIELD_NUMBER: _ClassVar[int]
    sql: str
    limit: int
    timeout: _duration_pb2.Duration
    chunk: int
    def __init__(self, sql: _Optional[str] = ..., limit: _Optional[int] = ..., timeout: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., chunk: _Optional[int] = ...) -> None: ...

class StreamQueryResponse(_message.Message):
    __slots__ = ("columns", "rows", "sent", "truncated", "done", "types")
    COLUMNS_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    SENT_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    DONE_FIELD_NUMBER: _ClassVar[int]
    TYPES_FIELD_NUMBER: _ClassVar[int]
    columns: _containers.RepeatedScalarFieldContainer[str]
    rows: _containers.RepeatedCompositeFieldContainer[_struct_pb2.ListValue]
    sent: int
    truncated: bool
    done: bool
    types: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, columns: _Optional[_Iterable[str]] = ..., rows: _Optional[_Iterable[_Union[_struct_pb2.ListValue, _Mapping]]] = ..., sent: _Optional[int] = ..., truncated: _Optional[bool] = ..., done: _Optional[bool] = ..., types: _Optional[_Iterable[str]] = ...) -> None: ...

class QueryError(_message.Message):
    __slots__ = ("kind", "message", "position", "length")
    KIND_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    POSITION_FIELD_NUMBER: _ClassVar[int]
    LENGTH_FIELD_NUMBER: _ClassVar[int]
    kind: str
    message: str
    position: int
    length: int
    def __init__(self, kind: _Optional[str] = ..., message: _Optional[str] = ..., position: _Optional[int] = ..., length: _Optional[int] = ...) -> None: ...

class GetBlameRequest(_message.Message):
    __slots__ = ("repo", "commit", "path", "start_line", "end_line", "authors_only", "limit")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    START_LINE_FIELD_NUMBER: _ClassVar[int]
    END_LINE_FIELD_NUMBER: _ClassVar[int]
    AUTHORS_ONLY_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    path: str
    start_line: int
    end_line: int
    authors_only: bool
    limit: int
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., start_line: _Optional[int] = ..., end_line: _Optional[int] = ..., authors_only: _Optional[bool] = ..., limit: _Optional[int] = ...) -> None: ...

class GetBlameResponse(_message.Message):
    __slots__ = ("hunks", "commits", "total_lines", "truncated", "next_start_line", "authors", "authors_total")
    HUNKS_FIELD_NUMBER: _ClassVar[int]
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_LINES_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    NEXT_START_LINE_FIELD_NUMBER: _ClassVar[int]
    AUTHORS_FIELD_NUMBER: _ClassVar[int]
    AUTHORS_TOTAL_FIELD_NUMBER: _ClassVar[int]
    hunks: _containers.RepeatedCompositeFieldContainer[BlameHunk]
    commits: _containers.RepeatedCompositeFieldContainer[BlameCommit]
    total_lines: int
    truncated: bool
    next_start_line: int
    authors: _containers.RepeatedCompositeFieldContainer[BlameAuthor]
    authors_total: int
    def __init__(self, hunks: _Optional[_Iterable[_Union[BlameHunk, _Mapping]]] = ..., commits: _Optional[_Iterable[_Union[BlameCommit, _Mapping]]] = ..., total_lines: _Optional[int] = ..., truncated: _Optional[bool] = ..., next_start_line: _Optional[int] = ..., authors: _Optional[_Iterable[_Union[BlameAuthor, _Mapping]]] = ..., authors_total: _Optional[int] = ...) -> None: ...

class BlameAuthor(_message.Message):
    __slots__ = ("author", "email", "lines", "commits")
    AUTHOR_FIELD_NUMBER: _ClassVar[int]
    EMAIL_FIELD_NUMBER: _ClassVar[int]
    LINES_FIELD_NUMBER: _ClassVar[int]
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    author: str
    email: str
    lines: int
    commits: int
    def __init__(self, author: _Optional[str] = ..., email: _Optional[str] = ..., lines: _Optional[int] = ..., commits: _Optional[int] = ...) -> None: ...

class BlameHunk(_message.Message):
    __slots__ = ("commit", "path", "original_line", "line", "lines")
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    ORIGINAL_LINE_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    LINES_FIELD_NUMBER: _ClassVar[int]
    commit: str
    path: str
    original_line: int
    line: int
    lines: int
    def __init__(self, commit: _Optional[str] = ..., path: _Optional[str] = ..., original_line: _Optional[int] = ..., line: _Optional[int] = ..., lines: _Optional[int] = ...) -> None: ...

class BlameCommit(_message.Message):
    __slots__ = ("commit", "author", "email", "author_time", "subject", "boundary", "previous", "previous_path", "profile")
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_FIELD_NUMBER: _ClassVar[int]
    EMAIL_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_TIME_FIELD_NUMBER: _ClassVar[int]
    SUBJECT_FIELD_NUMBER: _ClassVar[int]
    BOUNDARY_FIELD_NUMBER: _ClassVar[int]
    PREVIOUS_FIELD_NUMBER: _ClassVar[int]
    PREVIOUS_PATH_FIELD_NUMBER: _ClassVar[int]
    PROFILE_FIELD_NUMBER: _ClassVar[int]
    commit: str
    author: str
    email: str
    author_time: _timestamp_pb2.Timestamp
    subject: str
    boundary: bool
    previous: str
    previous_path: str
    profile: Profile
    def __init__(self, commit: _Optional[str] = ..., author: _Optional[str] = ..., email: _Optional[str] = ..., author_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., subject: _Optional[str] = ..., boundary: _Optional[bool] = ..., previous: _Optional[str] = ..., previous_path: _Optional[str] = ..., profile: _Optional[_Union[Profile, _Mapping]] = ...) -> None: ...

class GetPullsRequest(_message.Message):
    __slots__ = ("repo", "numbers")
    REPO_FIELD_NUMBER: _ClassVar[int]
    NUMBERS_FIELD_NUMBER: _ClassVar[int]
    repo: str
    numbers: _containers.RepeatedScalarFieldContainer[int]
    def __init__(self, repo: _Optional[str] = ..., numbers: _Optional[_Iterable[int]] = ...) -> None: ...

class GetPullsResponse(_message.Message):
    __slots__ = ("repo", "read_at", "pulls", "problem", "missing")
    REPO_FIELD_NUMBER: _ClassVar[int]
    READ_AT_FIELD_NUMBER: _ClassVar[int]
    PULLS_FIELD_NUMBER: _ClassVar[int]
    PROBLEM_FIELD_NUMBER: _ClassVar[int]
    MISSING_FIELD_NUMBER: _ClassVar[int]
    repo: str
    read_at: _timestamp_pb2.Timestamp
    pulls: _containers.RepeatedCompositeFieldContainer[Pull]
    problem: str
    missing: _containers.RepeatedScalarFieldContainer[int]
    def __init__(self, repo: _Optional[str] = ..., read_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., pulls: _Optional[_Iterable[_Union[Pull, _Mapping]]] = ..., problem: _Optional[str] = ..., missing: _Optional[_Iterable[int]] = ...) -> None: ...

class WatchPullsRequest(_message.Message):
    __slots__ = ("repo", "numbers")
    REPO_FIELD_NUMBER: _ClassVar[int]
    NUMBERS_FIELD_NUMBER: _ClassVar[int]
    repo: str
    numbers: _containers.RepeatedScalarFieldContainer[int]
    def __init__(self, repo: _Optional[str] = ..., numbers: _Optional[_Iterable[int]] = ...) -> None: ...

class WatchPullsResponse(_message.Message):
    __slots__ = ("repo", "read_at", "pulls", "problem", "all", "missing")
    REPO_FIELD_NUMBER: _ClassVar[int]
    READ_AT_FIELD_NUMBER: _ClassVar[int]
    PULLS_FIELD_NUMBER: _ClassVar[int]
    PROBLEM_FIELD_NUMBER: _ClassVar[int]
    ALL_FIELD_NUMBER: _ClassVar[int]
    MISSING_FIELD_NUMBER: _ClassVar[int]
    repo: str
    read_at: _timestamp_pb2.Timestamp
    pulls: _containers.RepeatedCompositeFieldContainer[Pull]
    problem: str
    all: bool
    missing: _containers.RepeatedScalarFieldContainer[int]
    def __init__(self, repo: _Optional[str] = ..., read_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., pulls: _Optional[_Iterable[_Union[Pull, _Mapping]]] = ..., problem: _Optional[str] = ..., all: _Optional[bool] = ..., missing: _Optional[_Iterable[int]] = ...) -> None: ...

class Pull(_message.Message):
    __slots__ = ("number", "url", "state", "merge_commit", "ended_at", "branch", "base", "head", "draft", "conflict", "checks", "reviews")
    NUMBER_FIELD_NUMBER: _ClassVar[int]
    URL_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    MERGE_COMMIT_FIELD_NUMBER: _ClassVar[int]
    ENDED_AT_FIELD_NUMBER: _ClassVar[int]
    BRANCH_FIELD_NUMBER: _ClassVar[int]
    BASE_FIELD_NUMBER: _ClassVar[int]
    HEAD_FIELD_NUMBER: _ClassVar[int]
    DRAFT_FIELD_NUMBER: _ClassVar[int]
    CONFLICT_FIELD_NUMBER: _ClassVar[int]
    CHECKS_FIELD_NUMBER: _ClassVar[int]
    REVIEWS_FIELD_NUMBER: _ClassVar[int]
    number: int
    url: str
    state: PullState
    merge_commit: str
    ended_at: _timestamp_pb2.Timestamp
    branch: str
    base: str
    head: str
    draft: bool
    conflict: bool
    checks: PullChecks
    reviews: _containers.RepeatedCompositeFieldContainer[PullReview]
    def __init__(self, number: _Optional[int] = ..., url: _Optional[str] = ..., state: _Optional[_Union[PullState, str]] = ..., merge_commit: _Optional[str] = ..., ended_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., branch: _Optional[str] = ..., base: _Optional[str] = ..., head: _Optional[str] = ..., draft: _Optional[bool] = ..., conflict: _Optional[bool] = ..., checks: _Optional[_Union[PullChecks, _Mapping]] = ..., reviews: _Optional[_Iterable[_Union[PullReview, _Mapping]]] = ...) -> None: ...

class PullChecks(_message.Message):
    __slots__ = ("state", "total", "failed", "running")
    STATE_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    FAILED_FIELD_NUMBER: _ClassVar[int]
    RUNNING_FIELD_NUMBER: _ClassVar[int]
    state: ChecksState
    total: int
    failed: _containers.RepeatedScalarFieldContainer[str]
    running: int
    def __init__(self, state: _Optional[_Union[ChecksState, str]] = ..., total: _Optional[int] = ..., failed: _Optional[_Iterable[str]] = ..., running: _Optional[int] = ...) -> None: ...

class PullReview(_message.Message):
    __slots__ = ("id", "person", "verdict", "commit", "at")
    ID_FIELD_NUMBER: _ClassVar[int]
    PERSON_FIELD_NUMBER: _ClassVar[int]
    VERDICT_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    AT_FIELD_NUMBER: _ClassVar[int]
    id: str
    person: str
    verdict: ReviewVerdict
    commit: str
    at: _timestamp_pb2.Timestamp
    def __init__(self, id: _Optional[str] = ..., person: _Optional[str] = ..., verdict: _Optional[_Union[ReviewVerdict, str]] = ..., commit: _Optional[str] = ..., at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...
