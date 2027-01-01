import datetime

from ahto.options.v1 import options_pb2 as _options_pb2
from google.api import annotations_pb2 as _annotations_pb2
from google.api import field_behavior_pb2 as _field_behavior_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class Severity(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    SEVERITY_UNSPECIFIED: _ClassVar[Severity]
    SEVERITY_UNKNOWN: _ClassVar[Severity]
    SEVERITY_NONE: _ClassVar[Severity]
    SEVERITY_LOW: _ClassVar[Severity]
    SEVERITY_MEDIUM: _ClassVar[Severity]
    SEVERITY_HIGH: _ClassVar[Severity]
    SEVERITY_CRITICAL: _ClassVar[Severity]

class Order(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    ORDER_UNSPECIFIED: _ClassVar[Order]
    ORDER_MODIFIED: _ClassVar[Order]
    ORDER_SCORE: _ClassVar[Order]
    ORDER_EPSS: _ClassVar[Order]
    ORDER_PUBLISHED: _ClassVar[Order]

class Grade(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    GRADE_UNSPECIFIED: _ClassVar[Grade]
    GRADE_A: _ClassVar[Grade]
    GRADE_B: _ClassVar[Grade]
    GRADE_C: _ClassVar[Grade]
    GRADE_D: _ClassVar[Grade]
    GRADE_E: _ClassVar[Grade]
    GRADE_F: _ClassVar[Grade]

class FeedState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    FEED_STATE_UNSPECIFIED: _ClassVar[FeedState]
    FEED_STATE_NEVER_SYNCED: _ClassVar[FeedState]
    FEED_STATE_SYNCED: _ClassVar[FeedState]
    FEED_STATE_STALE: _ClassVar[FeedState]

class PostureStatus(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    POSTURE_STATUS_UNSPECIFIED: _ClassVar[PostureStatus]
    POSTURE_STATUS_LOOKS_SAFE: _ClassVar[PostureStatus]
    POSTURE_STATUS_NEEDS_ATTENTION: _ClassVar[PostureStatus]
    POSTURE_STATUS_NOT_CHECKED: _ClassVar[PostureStatus]

class CheckLevel(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    CHECK_LEVEL_UNSPECIFIED: _ClassVar[CheckLevel]
    CHECK_LEVEL_RISK: _ClassVar[CheckLevel]
    CHECK_LEVEL_WATCH: _ClassVar[CheckLevel]
    CHECK_LEVEL_GOOD: _ClassVar[CheckLevel]
    CHECK_LEVEL_UNCHECKED: _ClassVar[CheckLevel]

class FindingOrder(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    FINDING_ORDER_UNSPECIFIED: _ClassVar[FindingOrder]
    FINDING_ORDER_EPSS: _ClassVar[FindingOrder]
    FINDING_ORDER_PUBLISHED: _ClassVar[FindingOrder]
    FINDING_ORDER_PACKAGE: _ClassVar[FindingOrder]
    FINDING_ORDER_NEWEST: _ClassVar[FindingOrder]
SEVERITY_UNSPECIFIED: Severity
SEVERITY_UNKNOWN: Severity
SEVERITY_NONE: Severity
SEVERITY_LOW: Severity
SEVERITY_MEDIUM: Severity
SEVERITY_HIGH: Severity
SEVERITY_CRITICAL: Severity
ORDER_UNSPECIFIED: Order
ORDER_MODIFIED: Order
ORDER_SCORE: Order
ORDER_EPSS: Order
ORDER_PUBLISHED: Order
GRADE_UNSPECIFIED: Grade
GRADE_A: Grade
GRADE_B: Grade
GRADE_C: Grade
GRADE_D: Grade
GRADE_E: Grade
GRADE_F: Grade
FEED_STATE_UNSPECIFIED: FeedState
FEED_STATE_NEVER_SYNCED: FeedState
FEED_STATE_SYNCED: FeedState
FEED_STATE_STALE: FeedState
POSTURE_STATUS_UNSPECIFIED: PostureStatus
POSTURE_STATUS_LOOKS_SAFE: PostureStatus
POSTURE_STATUS_NEEDS_ATTENTION: PostureStatus
POSTURE_STATUS_NOT_CHECKED: PostureStatus
CHECK_LEVEL_UNSPECIFIED: CheckLevel
CHECK_LEVEL_RISK: CheckLevel
CHECK_LEVEL_WATCH: CheckLevel
CHECK_LEVEL_GOOD: CheckLevel
CHECK_LEVEL_UNCHECKED: CheckLevel
FINDING_ORDER_UNSPECIFIED: FindingOrder
FINDING_ORDER_EPSS: FindingOrder
FINDING_ORDER_PUBLISHED: FindingOrder
FINDING_ORDER_PACKAGE: FindingOrder
FINDING_ORDER_NEWEST: FindingOrder

class Source(_message.Message):
    __slots__ = ("name", "url", "status", "error", "records", "bytes", "fetched", "changed", "duration_ms")
    NAME_FIELD_NUMBER: _ClassVar[int]
    URL_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    RECORDS_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    FETCHED_FIELD_NUMBER: _ClassVar[int]
    CHANGED_FIELD_NUMBER: _ClassVar[int]
    DURATION_MS_FIELD_NUMBER: _ClassVar[int]
    name: str
    url: str
    status: str
    error: str
    records: int
    bytes: int
    fetched: _timestamp_pb2.Timestamp
    changed: _timestamp_pb2.Timestamp
    duration_ms: int
    def __init__(self, name: _Optional[str] = ..., url: _Optional[str] = ..., status: _Optional[str] = ..., error: _Optional[str] = ..., records: _Optional[int] = ..., bytes: _Optional[int] = ..., fetched: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., changed: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., duration_ms: _Optional[int] = ...) -> None: ...

class GetSourcesRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetSourcesResponse(_message.Message):
    __slots__ = ("sources", "manifest_seq", "known")
    SOURCES_FIELD_NUMBER: _ClassVar[int]
    MANIFEST_SEQ_FIELD_NUMBER: _ClassVar[int]
    KNOWN_FIELD_NUMBER: _ClassVar[int]
    sources: _containers.RepeatedCompositeFieldContainer[Source]
    manifest_seq: int
    known: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, sources: _Optional[_Iterable[_Union[Source, _Mapping]]] = ..., manifest_seq: _Optional[int] = ..., known: _Optional[_Iterable[str]] = ...) -> None: ...

class SyncAdvisoriesRequest(_message.Message):
    __slots__ = ("feeds", "offline")
    FEEDS_FIELD_NUMBER: _ClassVar[int]
    OFFLINE_FIELD_NUMBER: _ClassVar[int]
    feeds: _containers.RepeatedScalarFieldContainer[str]
    offline: bool
    def __init__(self, feeds: _Optional[_Iterable[str]] = ..., offline: _Optional[bool] = ...) -> None: ...

class SyncAdvisoriesResponse(_message.Message):
    __slots__ = ("feed", "phase", "records", "status", "error", "report")
    FEED_FIELD_NUMBER: _ClassVar[int]
    PHASE_FIELD_NUMBER: _ClassVar[int]
    RECORDS_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    REPORT_FIELD_NUMBER: _ClassVar[int]
    feed: str
    phase: str
    records: int
    status: str
    error: str
    report: SyncReport
    def __init__(self, feed: _Optional[str] = ..., phase: _Optional[str] = ..., records: _Optional[int] = ..., status: _Optional[str] = ..., error: _Optional[str] = ..., report: _Optional[_Union[SyncReport, _Mapping]] = ...) -> None: ...

class SyncReport(_message.Message):
    __slots__ = ("advisories", "duplicates", "skipped", "manifest_seq", "sources")
    ADVISORIES_FIELD_NUMBER: _ClassVar[int]
    DUPLICATES_FIELD_NUMBER: _ClassVar[int]
    SKIPPED_FIELD_NUMBER: _ClassVar[int]
    MANIFEST_SEQ_FIELD_NUMBER: _ClassVar[int]
    SOURCES_FIELD_NUMBER: _ClassVar[int]
    advisories: int
    duplicates: int
    skipped: int
    manifest_seq: int
    sources: _containers.RepeatedCompositeFieldContainer[Source]
    def __init__(self, advisories: _Optional[int] = ..., duplicates: _Optional[int] = ..., skipped: _Optional[int] = ..., manifest_seq: _Optional[int] = ..., sources: _Optional[_Iterable[_Union[Source, _Mapping]]] = ...) -> None: ...

class SearchAdvisoriesRequest(_message.Message):
    __slots__ = ("query", "ecosystem", "package", "severity_min", "kev_only", "include_withdrawn", "order", "page_size", "page_token", "epss_min")
    QUERY_FIELD_NUMBER: _ClassVar[int]
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    PACKAGE_FIELD_NUMBER: _ClassVar[int]
    SEVERITY_MIN_FIELD_NUMBER: _ClassVar[int]
    KEV_ONLY_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_WITHDRAWN_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    EPSS_MIN_FIELD_NUMBER: _ClassVar[int]
    query: str
    ecosystem: str
    package: str
    severity_min: Severity
    kev_only: bool
    include_withdrawn: bool
    order: Order
    page_size: int
    page_token: str
    epss_min: float
    def __init__(self, query: _Optional[str] = ..., ecosystem: _Optional[str] = ..., package: _Optional[str] = ..., severity_min: _Optional[_Union[Severity, str]] = ..., kev_only: _Optional[bool] = ..., include_withdrawn: _Optional[bool] = ..., order: _Optional[_Union[Order, str]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., epss_min: _Optional[float] = ...) -> None: ...

class Advisory(_message.Message):
    __slots__ = ("id", "aliases", "cve", "summary", "severity", "score", "vector", "published", "modified", "withdrawn", "kev", "epss", "epss_percentile", "ecosystems", "packages", "cwes", "feed")
    ID_FIELD_NUMBER: _ClassVar[int]
    ALIASES_FIELD_NUMBER: _ClassVar[int]
    CVE_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    SEVERITY_FIELD_NUMBER: _ClassVar[int]
    SCORE_FIELD_NUMBER: _ClassVar[int]
    VECTOR_FIELD_NUMBER: _ClassVar[int]
    PUBLISHED_FIELD_NUMBER: _ClassVar[int]
    MODIFIED_FIELD_NUMBER: _ClassVar[int]
    WITHDRAWN_FIELD_NUMBER: _ClassVar[int]
    KEV_FIELD_NUMBER: _ClassVar[int]
    EPSS_FIELD_NUMBER: _ClassVar[int]
    EPSS_PERCENTILE_FIELD_NUMBER: _ClassVar[int]
    ECOSYSTEMS_FIELD_NUMBER: _ClassVar[int]
    PACKAGES_FIELD_NUMBER: _ClassVar[int]
    CWES_FIELD_NUMBER: _ClassVar[int]
    FEED_FIELD_NUMBER: _ClassVar[int]
    id: str
    aliases: _containers.RepeatedScalarFieldContainer[str]
    cve: str
    summary: str
    severity: Severity
    score: float
    vector: str
    published: _timestamp_pb2.Timestamp
    modified: _timestamp_pb2.Timestamp
    withdrawn: _timestamp_pb2.Timestamp
    kev: bool
    epss: float
    epss_percentile: float
    ecosystems: _containers.RepeatedScalarFieldContainer[str]
    packages: _containers.RepeatedScalarFieldContainer[str]
    cwes: _containers.RepeatedScalarFieldContainer[str]
    feed: str
    def __init__(self, id: _Optional[str] = ..., aliases: _Optional[_Iterable[str]] = ..., cve: _Optional[str] = ..., summary: _Optional[str] = ..., severity: _Optional[_Union[Severity, str]] = ..., score: _Optional[float] = ..., vector: _Optional[str] = ..., published: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., modified: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., withdrawn: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., kev: _Optional[bool] = ..., epss: _Optional[float] = ..., epss_percentile: _Optional[float] = ..., ecosystems: _Optional[_Iterable[str]] = ..., packages: _Optional[_Iterable[str]] = ..., cwes: _Optional[_Iterable[str]] = ..., feed: _Optional[str] = ...) -> None: ...

class Facet(_message.Message):
    __slots__ = ("value", "count")
    VALUE_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    value: str
    count: int
    def __init__(self, value: _Optional[str] = ..., count: _Optional[int] = ...) -> None: ...

class SearchAdvisoriesResponse(_message.Message):
    __slots__ = ("advisories", "total", "next_page_token", "ecosystems", "severities", "kev", "manifest_seq", "published_by_month", "kev_by_month", "epss_buckets", "cwes")
    ADVISORIES_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    ECOSYSTEMS_FIELD_NUMBER: _ClassVar[int]
    SEVERITIES_FIELD_NUMBER: _ClassVar[int]
    KEV_FIELD_NUMBER: _ClassVar[int]
    MANIFEST_SEQ_FIELD_NUMBER: _ClassVar[int]
    PUBLISHED_BY_MONTH_FIELD_NUMBER: _ClassVar[int]
    KEV_BY_MONTH_FIELD_NUMBER: _ClassVar[int]
    EPSS_BUCKETS_FIELD_NUMBER: _ClassVar[int]
    CWES_FIELD_NUMBER: _ClassVar[int]
    advisories: _containers.RepeatedCompositeFieldContainer[Advisory]
    total: int
    next_page_token: str
    ecosystems: _containers.RepeatedCompositeFieldContainer[Facet]
    severities: _containers.RepeatedCompositeFieldContainer[Facet]
    kev: int
    manifest_seq: int
    published_by_month: _containers.RepeatedCompositeFieldContainer[Facet]
    kev_by_month: _containers.RepeatedCompositeFieldContainer[Facet]
    epss_buckets: _containers.RepeatedCompositeFieldContainer[Facet]
    cwes: _containers.RepeatedCompositeFieldContainer[Facet]
    def __init__(self, advisories: _Optional[_Iterable[_Union[Advisory, _Mapping]]] = ..., total: _Optional[int] = ..., next_page_token: _Optional[str] = ..., ecosystems: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., severities: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., kev: _Optional[int] = ..., manifest_seq: _Optional[int] = ..., published_by_month: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., kev_by_month: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., epss_buckets: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., cwes: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ...) -> None: ...

class GetAdvisoryRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class Event(_message.Message):
    __slots__ = ("kind", "value")
    KIND_FIELD_NUMBER: _ClassVar[int]
    VALUE_FIELD_NUMBER: _ClassVar[int]
    kind: str
    value: str
    def __init__(self, kind: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...

class Range(_message.Message):
    __slots__ = ("type", "repo", "events")
    TYPE_FIELD_NUMBER: _ClassVar[int]
    REPO_FIELD_NUMBER: _ClassVar[int]
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    type: str
    repo: str
    events: _containers.RepeatedCompositeFieldContainer[Event]
    def __init__(self, type: _Optional[str] = ..., repo: _Optional[str] = ..., events: _Optional[_Iterable[_Union[Event, _Mapping]]] = ...) -> None: ...

class Affected(_message.Message):
    __slots__ = ("ecosystem", "package", "purl", "ranges", "versions")
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    PACKAGE_FIELD_NUMBER: _ClassVar[int]
    PURL_FIELD_NUMBER: _ClassVar[int]
    RANGES_FIELD_NUMBER: _ClassVar[int]
    VERSIONS_FIELD_NUMBER: _ClassVar[int]
    ecosystem: str
    package: str
    purl: str
    ranges: _containers.RepeatedCompositeFieldContainer[Range]
    versions: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, ecosystem: _Optional[str] = ..., package: _Optional[str] = ..., purl: _Optional[str] = ..., ranges: _Optional[_Iterable[_Union[Range, _Mapping]]] = ..., versions: _Optional[_Iterable[str]] = ...) -> None: ...

class Reference(_message.Message):
    __slots__ = ("type", "url", "commit")
    TYPE_FIELD_NUMBER: _ClassVar[int]
    URL_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    type: str
    url: str
    commit: str
    def __init__(self, type: _Optional[str] = ..., url: _Optional[str] = ..., commit: _Optional[str] = ...) -> None: ...

class Kev(_message.Message):
    __slots__ = ("vendor", "product", "name", "description", "required_action", "date_added", "due_date", "ransomware")
    VENDOR_FIELD_NUMBER: _ClassVar[int]
    PRODUCT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    REQUIRED_ACTION_FIELD_NUMBER: _ClassVar[int]
    DATE_ADDED_FIELD_NUMBER: _ClassVar[int]
    DUE_DATE_FIELD_NUMBER: _ClassVar[int]
    RANSOMWARE_FIELD_NUMBER: _ClassVar[int]
    vendor: str
    product: str
    name: str
    description: str
    required_action: str
    date_added: str
    due_date: str
    ransomware: str
    def __init__(self, vendor: _Optional[str] = ..., product: _Optional[str] = ..., name: _Optional[str] = ..., description: _Optional[str] = ..., required_action: _Optional[str] = ..., date_added: _Optional[str] = ..., due_date: _Optional[str] = ..., ransomware: _Optional[str] = ...) -> None: ...

class CommitInLake(_message.Message):
    __slots__ = ("repo", "commit", "role")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    role: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., role: _Optional[str] = ...) -> None: ...

class GetAdvisoryResponse(_message.Message):
    __slots__ = ("advisory", "details", "affected", "references", "related", "kev_entry", "commits")
    ADVISORY_FIELD_NUMBER: _ClassVar[int]
    DETAILS_FIELD_NUMBER: _ClassVar[int]
    AFFECTED_FIELD_NUMBER: _ClassVar[int]
    REFERENCES_FIELD_NUMBER: _ClassVar[int]
    RELATED_FIELD_NUMBER: _ClassVar[int]
    KEV_ENTRY_FIELD_NUMBER: _ClassVar[int]
    COMMITS_FIELD_NUMBER: _ClassVar[int]
    advisory: Advisory
    details: str
    affected: _containers.RepeatedCompositeFieldContainer[Affected]
    references: _containers.RepeatedCompositeFieldContainer[Reference]
    related: _containers.RepeatedScalarFieldContainer[str]
    kev_entry: Kev
    commits: _containers.RepeatedCompositeFieldContainer[CommitInLake]
    def __init__(self, advisory: _Optional[_Union[Advisory, _Mapping]] = ..., details: _Optional[str] = ..., affected: _Optional[_Iterable[_Union[Affected, _Mapping]]] = ..., references: _Optional[_Iterable[_Union[Reference, _Mapping]]] = ..., related: _Optional[_Iterable[str]] = ..., kev_entry: _Optional[_Union[Kev, _Mapping]] = ..., commits: _Optional[_Iterable[_Union[CommitInLake, _Mapping]]] = ...) -> None: ...

class GetPostureRequest(_message.Message):
    __slots__ = ("repo", "commit")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ...) -> None: ...

class Manifest(_message.Message):
    __slots__ = ("path", "ecosystem", "dependencies", "error")
    PATH_FIELD_NUMBER: _ClassVar[int]
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    DEPENDENCIES_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    path: str
    ecosystem: str
    dependencies: int
    error: str
    def __init__(self, path: _Optional[str] = ..., ecosystem: _Optional[str] = ..., dependencies: _Optional[int] = ..., error: _Optional[str] = ...) -> None: ...

class Exposure(_message.Message):
    __slots__ = ("ecosystem", "packages", "advisories", "by_severity", "kev")
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    PACKAGES_FIELD_NUMBER: _ClassVar[int]
    ADVISORIES_FIELD_NUMBER: _ClassVar[int]
    BY_SEVERITY_FIELD_NUMBER: _ClassVar[int]
    KEV_FIELD_NUMBER: _ClassVar[int]
    ecosystem: str
    packages: int
    advisories: int
    by_severity: _containers.RepeatedCompositeFieldContainer[Facet]
    kev: int
    def __init__(self, ecosystem: _Optional[str] = ..., packages: _Optional[int] = ..., advisories: _Optional[int] = ..., by_severity: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., kev: _Optional[int] = ...) -> None: ...

class DependencyCounts(_message.Message):
    __slots__ = ("total", "direct", "by_ecosystem")
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    DIRECT_FIELD_NUMBER: _ClassVar[int]
    BY_ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    total: int
    direct: int
    by_ecosystem: _containers.RepeatedCompositeFieldContainer[Facet]
    def __init__(self, total: _Optional[int] = ..., direct: _Optional[int] = ..., by_ecosystem: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ...) -> None: ...

class GetPostureResponse(_message.Message):
    __slots__ = ("repo", "commit", "grade", "grade_reason", "findings", "by_severity", "kev", "fixable", "advisories", "oldest_open_published", "dependencies", "exposure", "manifests", "manifests_truncated", "manifest_seq", "by_kind", "code", "vex", "aside", "feeds", "feeds_synced", "status", "status_check", "checks", "aside_by_reason", "graded_findings", "graded_by_severity", "graded_fixable", "development", "development_by_severity")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    GRADE_FIELD_NUMBER: _ClassVar[int]
    GRADE_REASON_FIELD_NUMBER: _ClassVar[int]
    FINDINGS_FIELD_NUMBER: _ClassVar[int]
    BY_SEVERITY_FIELD_NUMBER: _ClassVar[int]
    KEV_FIELD_NUMBER: _ClassVar[int]
    FIXABLE_FIELD_NUMBER: _ClassVar[int]
    ADVISORIES_FIELD_NUMBER: _ClassVar[int]
    OLDEST_OPEN_PUBLISHED_FIELD_NUMBER: _ClassVar[int]
    DEPENDENCIES_FIELD_NUMBER: _ClassVar[int]
    EXPOSURE_FIELD_NUMBER: _ClassVar[int]
    MANIFESTS_FIELD_NUMBER: _ClassVar[int]
    MANIFESTS_TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    MANIFEST_SEQ_FIELD_NUMBER: _ClassVar[int]
    BY_KIND_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    VEX_FIELD_NUMBER: _ClassVar[int]
    ASIDE_FIELD_NUMBER: _ClassVar[int]
    FEEDS_FIELD_NUMBER: _ClassVar[int]
    FEEDS_SYNCED_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    STATUS_CHECK_FIELD_NUMBER: _ClassVar[int]
    CHECKS_FIELD_NUMBER: _ClassVar[int]
    ASIDE_BY_REASON_FIELD_NUMBER: _ClassVar[int]
    GRADED_FINDINGS_FIELD_NUMBER: _ClassVar[int]
    GRADED_BY_SEVERITY_FIELD_NUMBER: _ClassVar[int]
    GRADED_FIXABLE_FIELD_NUMBER: _ClassVar[int]
    DEVELOPMENT_FIELD_NUMBER: _ClassVar[int]
    DEVELOPMENT_BY_SEVERITY_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    grade: Grade
    grade_reason: str
    findings: int
    by_severity: _containers.RepeatedCompositeFieldContainer[Facet]
    kev: int
    fixable: int
    advisories: int
    oldest_open_published: _timestamp_pb2.Timestamp
    dependencies: DependencyCounts
    exposure: _containers.RepeatedCompositeFieldContainer[Exposure]
    manifests: _containers.RepeatedCompositeFieldContainer[Manifest]
    manifests_truncated: bool
    manifest_seq: int
    by_kind: _containers.RepeatedCompositeFieldContainer[Facet]
    code: CodeScan
    vex: VexSummary
    aside: int
    feeds: FeedState
    feeds_synced: _timestamp_pb2.Timestamp
    status: PostureStatus
    status_check: str
    checks: _containers.RepeatedCompositeFieldContainer[PostureCheck]
    aside_by_reason: _containers.RepeatedCompositeFieldContainer[Facet]
    graded_findings: int
    graded_by_severity: _containers.RepeatedCompositeFieldContainer[Facet]
    graded_fixable: int
    development: int
    development_by_severity: _containers.RepeatedCompositeFieldContainer[Facet]
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., grade: _Optional[_Union[Grade, str]] = ..., grade_reason: _Optional[str] = ..., findings: _Optional[int] = ..., by_severity: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., kev: _Optional[int] = ..., fixable: _Optional[int] = ..., advisories: _Optional[int] = ..., oldest_open_published: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., dependencies: _Optional[_Union[DependencyCounts, _Mapping]] = ..., exposure: _Optional[_Iterable[_Union[Exposure, _Mapping]]] = ..., manifests: _Optional[_Iterable[_Union[Manifest, _Mapping]]] = ..., manifests_truncated: _Optional[bool] = ..., manifest_seq: _Optional[int] = ..., by_kind: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., code: _Optional[_Union[CodeScan, _Mapping]] = ..., vex: _Optional[_Union[VexSummary, _Mapping]] = ..., aside: _Optional[int] = ..., feeds: _Optional[_Union[FeedState, str]] = ..., feeds_synced: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., status: _Optional[_Union[PostureStatus, str]] = ..., status_check: _Optional[str] = ..., checks: _Optional[_Iterable[_Union[PostureCheck, _Mapping]]] = ..., aside_by_reason: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., graded_findings: _Optional[int] = ..., graded_by_severity: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., graded_fixable: _Optional[int] = ..., development: _Optional[int] = ..., development_by_severity: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ...) -> None: ...

class PostureCheck(_message.Message):
    __slots__ = ("key", "name", "level", "answer", "why")
    KEY_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    ANSWER_FIELD_NUMBER: _ClassVar[int]
    WHY_FIELD_NUMBER: _ClassVar[int]
    key: str
    name: str
    level: CheckLevel
    answer: str
    why: str
    def __init__(self, key: _Optional[str] = ..., name: _Optional[str] = ..., level: _Optional[_Union[CheckLevel, str]] = ..., answer: _Optional[str] = ..., why: _Optional[str] = ...) -> None: ...

class CodeScan(_message.Message):
    __slots__ = ("files", "skipped", "bytes", "truncated", "counted")
    FILES_FIELD_NUMBER: _ClassVar[int]
    SKIPPED_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    COUNTED_FIELD_NUMBER: _ClassVar[int]
    files: int
    skipped: int
    bytes: int
    truncated: bool
    counted: _containers.RepeatedCompositeFieldContainer[CodeCount]
    def __init__(self, files: _Optional[int] = ..., skipped: _Optional[int] = ..., bytes: _Optional[int] = ..., truncated: _Optional[bool] = ..., counted: _Optional[_Iterable[_Union[CodeCount, _Mapping]]] = ...) -> None: ...

class CodeCount(_message.Message):
    __slots__ = ("rule_id", "title", "cwe", "count", "documented", "in_tests")
    RULE_ID_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    CWE_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    DOCUMENTED_FIELD_NUMBER: _ClassVar[int]
    IN_TESTS_FIELD_NUMBER: _ClassVar[int]
    rule_id: str
    title: str
    cwe: str
    count: int
    documented: int
    in_tests: int
    def __init__(self, rule_id: _Optional[str] = ..., title: _Optional[str] = ..., cwe: _Optional[str] = ..., count: _Optional[int] = ..., documented: _Optional[int] = ..., in_tests: _Optional[int] = ...) -> None: ...

class ListDependenciesRequest(_message.Message):
    __slots__ = ("repo", "commit", "ecosystem", "query", "direct_only", "vulnerable_only", "page_size", "page_token")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    QUERY_FIELD_NUMBER: _ClassVar[int]
    DIRECT_ONLY_FIELD_NUMBER: _ClassVar[int]
    VULNERABLE_ONLY_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    ecosystem: str
    query: str
    direct_only: bool
    vulnerable_only: bool
    page_size: int
    page_token: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., ecosystem: _Optional[str] = ..., query: _Optional[str] = ..., direct_only: _Optional[bool] = ..., vulnerable_only: _Optional[bool] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class Dependency(_message.Message):
    __slots__ = ("ecosystem", "name", "version", "direct", "paths", "findings", "max_severity", "kev", "aside", "development", "development_findings")
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    DIRECT_FIELD_NUMBER: _ClassVar[int]
    PATHS_FIELD_NUMBER: _ClassVar[int]
    FINDINGS_FIELD_NUMBER: _ClassVar[int]
    MAX_SEVERITY_FIELD_NUMBER: _ClassVar[int]
    KEV_FIELD_NUMBER: _ClassVar[int]
    ASIDE_FIELD_NUMBER: _ClassVar[int]
    DEVELOPMENT_FIELD_NUMBER: _ClassVar[int]
    DEVELOPMENT_FINDINGS_FIELD_NUMBER: _ClassVar[int]
    ecosystem: str
    name: str
    version: str
    direct: bool
    paths: _containers.RepeatedScalarFieldContainer[str]
    findings: int
    max_severity: Severity
    kev: bool
    aside: str
    development: bool
    development_findings: int
    def __init__(self, ecosystem: _Optional[str] = ..., name: _Optional[str] = ..., version: _Optional[str] = ..., direct: _Optional[bool] = ..., paths: _Optional[_Iterable[str]] = ..., findings: _Optional[int] = ..., max_severity: _Optional[_Union[Severity, str]] = ..., kev: _Optional[bool] = ..., aside: _Optional[str] = ..., development: _Optional[bool] = ..., development_findings: _Optional[int] = ...) -> None: ...

class ListDependenciesResponse(_message.Message):
    __slots__ = ("repo", "commit", "dependencies", "total", "next_page_token", "ecosystems", "aside", "development")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    DEPENDENCIES_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    ECOSYSTEMS_FIELD_NUMBER: _ClassVar[int]
    ASIDE_FIELD_NUMBER: _ClassVar[int]
    DEVELOPMENT_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    dependencies: _containers.RepeatedCompositeFieldContainer[Dependency]
    total: int
    next_page_token: str
    ecosystems: _containers.RepeatedCompositeFieldContainer[Facet]
    aside: int
    development: int
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., dependencies: _Optional[_Iterable[_Union[Dependency, _Mapping]]] = ..., total: _Optional[int] = ..., next_page_token: _Optional[str] = ..., ecosystems: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., aside: _Optional[int] = ..., development: _Optional[int] = ...) -> None: ...

class ListFindingsRequest(_message.Message):
    __slots__ = ("repo", "commit", "severity_min", "kev_only", "fixable_only", "direct_only", "ecosystem", "query", "order", "page_size", "page_token", "kinds", "aside", "aside_reason")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    SEVERITY_MIN_FIELD_NUMBER: _ClassVar[int]
    KEV_ONLY_FIELD_NUMBER: _ClassVar[int]
    FIXABLE_ONLY_FIELD_NUMBER: _ClassVar[int]
    DIRECT_ONLY_FIELD_NUMBER: _ClassVar[int]
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    QUERY_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    KINDS_FIELD_NUMBER: _ClassVar[int]
    ASIDE_FIELD_NUMBER: _ClassVar[int]
    ASIDE_REASON_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    severity_min: Severity
    kev_only: bool
    fixable_only: bool
    direct_only: bool
    ecosystem: str
    query: str
    order: FindingOrder
    page_size: int
    page_token: str
    kinds: _containers.RepeatedScalarFieldContainer[str]
    aside: bool
    aside_reason: str
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., severity_min: _Optional[_Union[Severity, str]] = ..., kev_only: _Optional[bool] = ..., fixable_only: _Optional[bool] = ..., direct_only: _Optional[bool] = ..., ecosystem: _Optional[str] = ..., query: _Optional[str] = ..., order: _Optional[_Union[FindingOrder, str]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., kinds: _Optional[_Iterable[str]] = ..., aside: _Optional[bool] = ..., aside_reason: _Optional[str] = ...) -> None: ...

class Finding(_message.Message):
    __slots__ = ("id", "kind", "advisory", "also", "ecosystem", "package", "version", "paths", "direct", "fixed_version", "fixed_commit", "rule", "introduced_commit", "fixed_commits", "severity", "path", "line", "rule_id", "cwe", "title", "fingerprint", "vex", "aside", "records", "aside_reason", "development")
    ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    ADVISORY_FIELD_NUMBER: _ClassVar[int]
    ALSO_FIELD_NUMBER: _ClassVar[int]
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    PACKAGE_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    PATHS_FIELD_NUMBER: _ClassVar[int]
    DIRECT_FIELD_NUMBER: _ClassVar[int]
    FIXED_VERSION_FIELD_NUMBER: _ClassVar[int]
    FIXED_COMMIT_FIELD_NUMBER: _ClassVar[int]
    RULE_FIELD_NUMBER: _ClassVar[int]
    INTRODUCED_COMMIT_FIELD_NUMBER: _ClassVar[int]
    FIXED_COMMITS_FIELD_NUMBER: _ClassVar[int]
    SEVERITY_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    RULE_ID_FIELD_NUMBER: _ClassVar[int]
    CWE_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    VEX_FIELD_NUMBER: _ClassVar[int]
    ASIDE_FIELD_NUMBER: _ClassVar[int]
    RECORDS_FIELD_NUMBER: _ClassVar[int]
    ASIDE_REASON_FIELD_NUMBER: _ClassVar[int]
    DEVELOPMENT_FIELD_NUMBER: _ClassVar[int]
    id: str
    kind: str
    advisory: Advisory
    also: _containers.RepeatedScalarFieldContainer[str]
    ecosystem: str
    package: str
    version: str
    paths: _containers.RepeatedScalarFieldContainer[str]
    direct: bool
    fixed_version: str
    fixed_commit: str
    rule: str
    introduced_commit: str
    fixed_commits: _containers.RepeatedScalarFieldContainer[str]
    severity: Severity
    path: str
    line: int
    rule_id: str
    cwe: str
    title: str
    fingerprint: str
    vex: Vex
    aside: str
    records: _containers.RepeatedCompositeFieldContainer[FindingRecord]
    aside_reason: str
    development: bool
    def __init__(self, id: _Optional[str] = ..., kind: _Optional[str] = ..., advisory: _Optional[_Union[Advisory, _Mapping]] = ..., also: _Optional[_Iterable[str]] = ..., ecosystem: _Optional[str] = ..., package: _Optional[str] = ..., version: _Optional[str] = ..., paths: _Optional[_Iterable[str]] = ..., direct: _Optional[bool] = ..., fixed_version: _Optional[str] = ..., fixed_commit: _Optional[str] = ..., rule: _Optional[str] = ..., introduced_commit: _Optional[str] = ..., fixed_commits: _Optional[_Iterable[str]] = ..., severity: _Optional[_Union[Severity, str]] = ..., path: _Optional[str] = ..., line: _Optional[int] = ..., rule_id: _Optional[str] = ..., cwe: _Optional[str] = ..., title: _Optional[str] = ..., fingerprint: _Optional[str] = ..., vex: _Optional[_Union[Vex, _Mapping]] = ..., aside: _Optional[str] = ..., records: _Optional[_Iterable[_Union[FindingRecord, _Mapping]]] = ..., aside_reason: _Optional[str] = ..., development: _Optional[bool] = ...) -> None: ...

class FindingRecord(_message.Message):
    __slots__ = ("id", "range", "matched")
    ID_FIELD_NUMBER: _ClassVar[int]
    RANGE_FIELD_NUMBER: _ClassVar[int]
    MATCHED_FIELD_NUMBER: _ClassVar[int]
    id: str
    range: str
    matched: bool
    def __init__(self, id: _Optional[str] = ..., range: _Optional[str] = ..., matched: _Optional[bool] = ...) -> None: ...

class Vex(_message.Message):
    __slots__ = ("status", "justification", "evidence", "author", "date", "source", "lapsed")
    STATUS_FIELD_NUMBER: _ClassVar[int]
    JUSTIFICATION_FIELD_NUMBER: _ClassVar[int]
    EVIDENCE_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_FIELD_NUMBER: _ClassVar[int]
    DATE_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    LAPSED_FIELD_NUMBER: _ClassVar[int]
    status: str
    justification: str
    evidence: str
    author: str
    date: str
    source: str
    lapsed: bool
    def __init__(self, status: _Optional[str] = ..., justification: _Optional[str] = ..., evidence: _Optional[str] = ..., author: _Optional[str] = ..., date: _Optional[str] = ..., source: _Optional[str] = ..., lapsed: _Optional[bool] = ...) -> None: ...

class VexSummary(_message.Message):
    __slots__ = ("source", "not_affected", "accepted", "lapsed", "error", "warnings")
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    NOT_AFFECTED_FIELD_NUMBER: _ClassVar[int]
    ACCEPTED_FIELD_NUMBER: _ClassVar[int]
    LAPSED_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    WARNINGS_FIELD_NUMBER: _ClassVar[int]
    source: str
    not_affected: int
    accepted: int
    lapsed: int
    error: str
    warnings: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, source: _Optional[str] = ..., not_affected: _Optional[int] = ..., accepted: _Optional[int] = ..., lapsed: _Optional[int] = ..., error: _Optional[str] = ..., warnings: _Optional[_Iterable[str]] = ...) -> None: ...

class ListFindingsResponse(_message.Message):
    __slots__ = ("repo", "commit", "findings", "total", "next_page_token", "severities", "ecosystems", "kev", "fixable", "manifest_seq", "kinds", "folders", "aside", "development", "development_by_severity")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    FINDINGS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    SEVERITIES_FIELD_NUMBER: _ClassVar[int]
    ECOSYSTEMS_FIELD_NUMBER: _ClassVar[int]
    KEV_FIELD_NUMBER: _ClassVar[int]
    FIXABLE_FIELD_NUMBER: _ClassVar[int]
    MANIFEST_SEQ_FIELD_NUMBER: _ClassVar[int]
    KINDS_FIELD_NUMBER: _ClassVar[int]
    FOLDERS_FIELD_NUMBER: _ClassVar[int]
    ASIDE_FIELD_NUMBER: _ClassVar[int]
    DEVELOPMENT_FIELD_NUMBER: _ClassVar[int]
    DEVELOPMENT_BY_SEVERITY_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    findings: _containers.RepeatedCompositeFieldContainer[Finding]
    total: int
    next_page_token: str
    severities: _containers.RepeatedCompositeFieldContainer[Facet]
    ecosystems: _containers.RepeatedCompositeFieldContainer[Facet]
    kev: int
    fixable: int
    manifest_seq: int
    kinds: _containers.RepeatedCompositeFieldContainer[Facet]
    folders: _containers.RepeatedCompositeFieldContainer[Facet]
    aside: int
    development: int
    development_by_severity: _containers.RepeatedCompositeFieldContainer[Facet]
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., findings: _Optional[_Iterable[_Union[Finding, _Mapping]]] = ..., total: _Optional[int] = ..., next_page_token: _Optional[str] = ..., severities: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., ecosystems: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., kev: _Optional[int] = ..., fixable: _Optional[int] = ..., manifest_seq: _Optional[int] = ..., kinds: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., folders: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ..., aside: _Optional[int] = ..., development: _Optional[int] = ..., development_by_severity: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ...) -> None: ...

class StreamFindingsRequest(_message.Message):
    __slots__ = ("repo", "commit", "severity_min", "kev_only", "fixable_only", "direct_only", "ecosystem", "query", "kinds")
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    SEVERITY_MIN_FIELD_NUMBER: _ClassVar[int]
    KEV_ONLY_FIELD_NUMBER: _ClassVar[int]
    FIXABLE_ONLY_FIELD_NUMBER: _ClassVar[int]
    DIRECT_ONLY_FIELD_NUMBER: _ClassVar[int]
    ECOSYSTEM_FIELD_NUMBER: _ClassVar[int]
    QUERY_FIELD_NUMBER: _ClassVar[int]
    KINDS_FIELD_NUMBER: _ClassVar[int]
    repo: str
    commit: str
    severity_min: Severity
    kev_only: bool
    fixable_only: bool
    direct_only: bool
    ecosystem: str
    query: str
    kinds: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, repo: _Optional[str] = ..., commit: _Optional[str] = ..., severity_min: _Optional[_Union[Severity, str]] = ..., kev_only: _Optional[bool] = ..., fixable_only: _Optional[bool] = ..., direct_only: _Optional[bool] = ..., ecosystem: _Optional[str] = ..., query: _Optional[str] = ..., kinds: _Optional[_Iterable[str]] = ...) -> None: ...

class StreamFindingsResponse(_message.Message):
    __slots__ = ("finding", "phase", "sent", "repo", "commit", "code")
    FINDING_FIELD_NUMBER: _ClassVar[int]
    PHASE_FIELD_NUMBER: _ClassVar[int]
    SENT_FIELD_NUMBER: _ClassVar[int]
    REPO_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    finding: Finding
    phase: str
    sent: int
    repo: str
    commit: str
    code: CodeScan
    def __init__(self, finding: _Optional[_Union[Finding, _Mapping]] = ..., phase: _Optional[str] = ..., sent: _Optional[int] = ..., repo: _Optional[str] = ..., commit: _Optional[str] = ..., code: _Optional[_Union[CodeScan, _Mapping]] = ...) -> None: ...
