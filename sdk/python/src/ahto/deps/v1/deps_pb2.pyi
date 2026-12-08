import datetime

from ahto.options.v1 import options_pb2 as _options_pb2
from google.api import annotations_pb2 as _annotations_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class ListOutdatedRequest(_message.Message):
    __slots__ = ("repo", "commit", "pending")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PENDING_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    pending: bool
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., pending: _Optional[bool] = ...) -> None: ...

class ListOutdatedResponse(_message.Message):
    __slots__ = ("repos", "manifest_seq")
    REPOS_FIELD_NUMBER: _ClassVar[int]
    MANIFEST_SEQ_FIELD_NUMBER: _ClassVar[int]
    repos: _containers.RepeatedCompositeFieldContainer[RepoPlan]
    manifest_seq: int
    def __init__(self, repos: _Optional[_Iterable[_Union[RepoPlan, _Mapping]]] = ..., manifest_seq: _Optional[int] = ...) -> None: ...

class RepoPlan(_message.Message):
    __slots__ = ("repo", "commit", "policy", "updates", "up_to_date", "unknown", "skipped")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    POLICY_FIELD_NUMBER: _ClassVar[int]
    UPDATES_FIELD_NUMBER: _ClassVar[int]
    UP_TO_DATE_FIELD_NUMBER: _ClassVar[int]
    UNKNOWN_FIELD_NUMBER: _ClassVar[int]
    SKIPPED_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    policy: str
    updates: _containers.RepeatedCompositeFieldContainer[Update]
    up_to_date: int
    unknown: _containers.RepeatedCompositeFieldContainer[Dependency]
    skipped: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., policy: _Optional[str] = ..., updates: _Optional[_Iterable[_Union[Update, _Mapping]]] = ..., up_to_date: _Optional[int] = ..., unknown: _Optional[_Iterable[_Union[Dependency, _Mapping]]] = ..., skipped: _Optional[_Iterable[str]] = ...) -> None: ...

class Dependency(_message.Message):
    __slots__ = ("ecosystem", "name", "version", "paths")
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    PATHS_FIELD_NUMBER: _ClassVar[int]
    ecosystem: str
    name: str
    version: str
    paths: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, ecosystem: _Optional[str] = ..., name: _Optional[str] = ..., version: _Optional[str] = ..., paths: _Optional[_Iterable[str]] = ...) -> None: ...

class Update(_message.Message):
    __slots__ = ("ecosystem", "name", "to", "latest", "kind", "paths", "published_at", "first_seen_at", "eligible_at", "cooldown_days", "pending", "security", "advisories")
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    FROM_FIELD_NUMBER: _ClassVar[int]
    TO_FIELD_NUMBER: _ClassVar[int]
    LATEST_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    PATHS_FIELD_NUMBER: _ClassVar[int]
    PUBLISHED_AT_FIELD_NUMBER: _ClassVar[int]
    FIRST_SEEN_AT_FIELD_NUMBER: _ClassVar[int]
    ELIGIBLE_AT_FIELD_NUMBER: _ClassVar[int]
    COOLDOWN_DAYS_FIELD_NUMBER: _ClassVar[int]
    PENDING_FIELD_NUMBER: _ClassVar[int]
    SECURITY_FIELD_NUMBER: _ClassVar[int]
    ADVISORIES_FIELD_NUMBER: _ClassVar[int]
    ecosystem: str
    name: str
    to: str
    latest: str
    kind: str
    paths: _containers.RepeatedScalarFieldContainer[str]
    published_at: _timestamp_pb2.Timestamp
    first_seen_at: _timestamp_pb2.Timestamp
    eligible_at: _timestamp_pb2.Timestamp
    cooldown_days: int
    pending: bool
    security: bool
    advisories: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, ecosystem: _Optional[str] = ..., name: _Optional[str] = ..., to: _Optional[str] = ..., latest: _Optional[str] = ..., kind: _Optional[str] = ..., paths: _Optional[_Iterable[str]] = ..., published_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., first_seen_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., eligible_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., cooldown_days: _Optional[int] = ..., pending: _Optional[bool] = ..., security: _Optional[bool] = ..., advisories: _Optional[_Iterable[str]] = ..., **kwargs) -> None: ...

class SyncVersionsRequest(_message.Message):
    __slots__ = ("repos",)
    REPOS_FIELD_NUMBER: _ClassVar[int]
    repos: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, repos: _Optional[_Iterable[str]] = ...) -> None: ...

class SyncVersionsResponse(_message.Message):
    __slots__ = ("ecosystems", "versions", "proposed", "manifest_seq", "skipped")
    ECOSYSTEMS_FIELD_NUMBER: _ClassVar[int]
    VERSIONS_FIELD_NUMBER: _ClassVar[int]
    PROPOSED_FIELD_NUMBER: _ClassVar[int]
    MANIFEST_SEQ_FIELD_NUMBER: _ClassVar[int]
    SKIPPED_FIELD_NUMBER: _ClassVar[int]
    ecosystems: _containers.RepeatedCompositeFieldContainer[EcosystemReport]
    versions: int
    proposed: int
    manifest_seq: int
    skipped: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, ecosystems: _Optional[_Iterable[_Union[EcosystemReport, _Mapping]]] = ..., versions: _Optional[int] = ..., proposed: _Optional[int] = ..., manifest_seq: _Optional[int] = ..., skipped: _Optional[_Iterable[str]] = ...) -> None: ...

class EcosystemReport(_message.Message):
    __slots__ = ("ecosystem", "source", "packages", "versions", "unchanged", "skipped", "failed", "errors")
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    PACKAGES_FIELD_NUMBER: _ClassVar[int]
    VERSIONS_FIELD_NUMBER: _ClassVar[int]
    UNCHANGED_FIELD_NUMBER: _ClassVar[int]
    SKIPPED_FIELD_NUMBER: _ClassVar[int]
    FAILED_FIELD_NUMBER: _ClassVar[int]
    ERRORS_FIELD_NUMBER: _ClassVar[int]
    ecosystem: str
    source: str
    packages: int
    versions: int
    unchanged: int
    skipped: int
    failed: int
    errors: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, ecosystem: _Optional[str] = ..., source: _Optional[str] = ..., packages: _Optional[int] = ..., versions: _Optional[int] = ..., unchanged: _Optional[int] = ..., skipped: _Optional[int] = ..., failed: _Optional[int] = ..., errors: _Optional[_Iterable[str]] = ...) -> None: ...
