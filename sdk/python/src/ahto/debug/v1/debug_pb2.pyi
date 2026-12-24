import datetime

from ahto.base.v1 import options_pb2 as _options_pb2
from ahto.options.v1 import options_pb2 as _options_pb2_1
from google.api import annotations_pb2 as _annotations_pb2
from google.api import field_behavior_pb2 as _field_behavior_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class CodeRef(_message.Message):
    __slots__ = ("repository", "commit", "path", "line", "function", "modified")
    REPOSITORY_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    FUNCTION_FIELD_NUMBER: _ClassVar[int]
    MODIFIED_FIELD_NUMBER: _ClassVar[int]
    repository: str
    commit: str
    path: str
    line: int
    function: str
    modified: bool
    def __init__(self, repository: _Optional[str] = ..., commit: _Optional[str] = ..., path: _Optional[str] = ..., line: _Optional[int] = ..., function: _Optional[str] = ..., modified: _Optional[bool] = ...) -> None: ...

class Build(_message.Message):
    __slots__ = ("version", "commit", "repository", "modified", "first_seen", "last_seen", "traces", "errors", "logs", "crashes", "built_from")
    VERSION_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_FIELD_NUMBER: _ClassVar[int]
    MODIFIED_FIELD_NUMBER: _ClassVar[int]
    FIRST_SEEN_FIELD_NUMBER: _ClassVar[int]
    LAST_SEEN_FIELD_NUMBER: _ClassVar[int]
    TRACES_FIELD_NUMBER: _ClassVar[int]
    ERRORS_FIELD_NUMBER: _ClassVar[int]
    LOGS_FIELD_NUMBER: _ClassVar[int]
    CRASHES_FIELD_NUMBER: _ClassVar[int]
    BUILT_FROM_FIELD_NUMBER: _ClassVar[int]
    version: str
    commit: str
    repository: str
    modified: bool
    first_seen: _timestamp_pb2.Timestamp
    last_seen: _timestamp_pb2.Timestamp
    traces: int
    errors: int
    logs: int
    crashes: int
    built_from: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, version: _Optional[str] = ..., commit: _Optional[str] = ..., repository: _Optional[str] = ..., modified: _Optional[bool] = ..., first_seen: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_seen: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., traces: _Optional[int] = ..., errors: _Optional[int] = ..., logs: _Optional[int] = ..., crashes: _Optional[int] = ..., built_from: _Optional[_Iterable[str]] = ...) -> None: ...

class Target(_message.Message):
    __slots__ = ("service", "builds", "traces", "errors", "logs", "crashes", "last_seen")
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    BUILDS_FIELD_NUMBER: _ClassVar[int]
    TRACES_FIELD_NUMBER: _ClassVar[int]
    ERRORS_FIELD_NUMBER: _ClassVar[int]
    LOGS_FIELD_NUMBER: _ClassVar[int]
    CRASHES_FIELD_NUMBER: _ClassVar[int]
    LAST_SEEN_FIELD_NUMBER: _ClassVar[int]
    service: str
    builds: _containers.RepeatedCompositeFieldContainer[Build]
    traces: int
    errors: int
    logs: int
    crashes: int
    last_seen: _timestamp_pb2.Timestamp
    def __init__(self, service: _Optional[str] = ..., builds: _Optional[_Iterable[_Union[Build, _Mapping]]] = ..., traces: _Optional[int] = ..., errors: _Optional[int] = ..., logs: _Optional[int] = ..., crashes: _Optional[int] = ..., last_seen: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ListTargetsRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListTargetsResponse(_message.Message):
    __slots__ = ("targets", "ingest_on", "ingest_address", "retention_days")
    TARGETS_FIELD_NUMBER: _ClassVar[int]
    INGEST_ON_FIELD_NUMBER: _ClassVar[int]
    INGEST_ADDRESS_FIELD_NUMBER: _ClassVar[int]
    RETENTION_DAYS_FIELD_NUMBER: _ClassVar[int]
    targets: _containers.RepeatedCompositeFieldContainer[Target]
    ingest_on: bool
    ingest_address: str
    retention_days: int
    def __init__(self, targets: _Optional[_Iterable[_Union[Target, _Mapping]]] = ..., ingest_on: _Optional[bool] = ..., ingest_address: _Optional[str] = ..., retention_days: _Optional[int] = ...) -> None: ...

class Attribute(_message.Message):
    __slots__ = ("key", "value")
    KEY_FIELD_NUMBER: _ClassVar[int]
    VALUE_FIELD_NUMBER: _ClassVar[int]
    key: str
    value: str
    def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...

class SpanEvent(_message.Message):
    __slots__ = ("name", "time", "attributes")
    NAME_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTES_FIELD_NUMBER: _ClassVar[int]
    name: str
    time: _timestamp_pb2.Timestamp
    attributes: _containers.RepeatedCompositeFieldContainer[Attribute]
    def __init__(self, name: _Optional[str] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., attributes: _Optional[_Iterable[_Union[Attribute, _Mapping]]] = ...) -> None: ...

class Span(_message.Message):
    __slots__ = ("span_id", "parent_span_id", "name", "service", "kind", "start", "duration_us", "error", "status_message", "attributes", "events", "code", "built_from")
    SPAN_ID_FIELD_NUMBER: _ClassVar[int]
    PARENT_SPAN_ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    START_FIELD_NUMBER: _ClassVar[int]
    DURATION_US_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    STATUS_MESSAGE_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTES_FIELD_NUMBER: _ClassVar[int]
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    BUILT_FROM_FIELD_NUMBER: _ClassVar[int]
    span_id: str
    parent_span_id: str
    name: str
    service: str
    kind: str
    start: _timestamp_pb2.Timestamp
    duration_us: int
    error: bool
    status_message: str
    attributes: _containers.RepeatedCompositeFieldContainer[Attribute]
    events: _containers.RepeatedCompositeFieldContainer[SpanEvent]
    code: CodeRef
    built_from: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, span_id: _Optional[str] = ..., parent_span_id: _Optional[str] = ..., name: _Optional[str] = ..., service: _Optional[str] = ..., kind: _Optional[str] = ..., start: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., duration_us: _Optional[int] = ..., error: _Optional[bool] = ..., status_message: _Optional[str] = ..., attributes: _Optional[_Iterable[_Union[Attribute, _Mapping]]] = ..., events: _Optional[_Iterable[_Union[SpanEvent, _Mapping]]] = ..., code: _Optional[_Union[CodeRef, _Mapping]] = ..., built_from: _Optional[_Iterable[str]] = ...) -> None: ...

class TraceSummary(_message.Message):
    __slots__ = ("trace_id", "service", "root", "start", "duration_us", "spans", "error", "error_message", "version", "built_from", "error_built_from")
    TRACE_ID_FIELD_NUMBER: _ClassVar[int]
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    ROOT_FIELD_NUMBER: _ClassVar[int]
    START_FIELD_NUMBER: _ClassVar[int]
    DURATION_US_FIELD_NUMBER: _ClassVar[int]
    SPANS_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    ERROR_MESSAGE_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    BUILT_FROM_FIELD_NUMBER: _ClassVar[int]
    ERROR_BUILT_FROM_FIELD_NUMBER: _ClassVar[int]
    trace_id: str
    service: str
    root: str
    start: _timestamp_pb2.Timestamp
    duration_us: int
    spans: int
    error: bool
    error_message: str
    version: str
    built_from: _containers.RepeatedScalarFieldContainer[str]
    error_built_from: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, trace_id: _Optional[str] = ..., service: _Optional[str] = ..., root: _Optional[str] = ..., start: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., duration_us: _Optional[int] = ..., spans: _Optional[int] = ..., error: _Optional[bool] = ..., error_message: _Optional[str] = ..., version: _Optional[str] = ..., built_from: _Optional[_Iterable[str]] = ..., error_built_from: _Optional[_Iterable[str]] = ...) -> None: ...

class FindTracesRequest(_message.Message):
    __slots__ = ("service", "errors_only", "min_duration_us", "since", "query", "page_size", "page_token")
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    ERRORS_ONLY_FIELD_NUMBER: _ClassVar[int]
    MIN_DURATION_US_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    QUERY_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    service: str
    errors_only: bool
    min_duration_us: int
    since: _timestamp_pb2.Timestamp
    query: str
    page_size: int
    page_token: str
    def __init__(self, service: _Optional[str] = ..., errors_only: _Optional[bool] = ..., min_duration_us: _Optional[int] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., query: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class FindTracesResponse(_message.Message):
    __slots__ = ("traces", "next_page_token")
    TRACES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    traces: _containers.RepeatedCompositeFieldContainer[TraceSummary]
    next_page_token: str
    def __init__(self, traces: _Optional[_Iterable[_Union[TraceSummary, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class GetTraceRequest(_message.Message):
    __slots__ = ("trace_id",)
    TRACE_ID_FIELD_NUMBER: _ClassVar[int]
    trace_id: str
    def __init__(self, trace_id: _Optional[str] = ...) -> None: ...

class GetTraceResponse(_message.Message):
    __slots__ = ("summary", "spans", "logs")
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    SPANS_FIELD_NUMBER: _ClassVar[int]
    LOGS_FIELD_NUMBER: _ClassVar[int]
    summary: TraceSummary
    spans: _containers.RepeatedCompositeFieldContainer[Span]
    logs: _containers.RepeatedCompositeFieldContainer[LogRecord]
    def __init__(self, summary: _Optional[_Union[TraceSummary, _Mapping]] = ..., spans: _Optional[_Iterable[_Union[Span, _Mapping]]] = ..., logs: _Optional[_Iterable[_Union[LogRecord, _Mapping]]] = ...) -> None: ...

class LogRecord(_message.Message):
    __slots__ = ("time", "service", "severity", "body", "trace_id", "span_id", "attributes", "code", "probe_id", "built_from")
    TIME_FIELD_NUMBER: _ClassVar[int]
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    SEVERITY_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    TRACE_ID_FIELD_NUMBER: _ClassVar[int]
    SPAN_ID_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTES_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    PROBE_ID_FIELD_NUMBER: _ClassVar[int]
    BUILT_FROM_FIELD_NUMBER: _ClassVar[int]
    time: _timestamp_pb2.Timestamp
    service: str
    severity: str
    body: str
    trace_id: str
    span_id: str
    attributes: _containers.RepeatedCompositeFieldContainer[Attribute]
    code: CodeRef
    probe_id: str
    built_from: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., service: _Optional[str] = ..., severity: _Optional[str] = ..., body: _Optional[str] = ..., trace_id: _Optional[str] = ..., span_id: _Optional[str] = ..., attributes: _Optional[_Iterable[_Union[Attribute, _Mapping]]] = ..., code: _Optional[_Union[CodeRef, _Mapping]] = ..., probe_id: _Optional[str] = ..., built_from: _Optional[_Iterable[str]] = ...) -> None: ...

class ListLogsRequest(_message.Message):
    __slots__ = ("service", "min_severity", "trace_id", "query", "since", "page_size", "page_token", "probe_id")
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    MIN_SEVERITY_FIELD_NUMBER: _ClassVar[int]
    TRACE_ID_FIELD_NUMBER: _ClassVar[int]
    QUERY_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    PROBE_ID_FIELD_NUMBER: _ClassVar[int]
    service: str
    min_severity: str
    trace_id: str
    query: str
    since: _timestamp_pb2.Timestamp
    page_size: int
    page_token: str
    probe_id: str
    def __init__(self, service: _Optional[str] = ..., min_severity: _Optional[str] = ..., trace_id: _Optional[str] = ..., query: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., probe_id: _Optional[str] = ...) -> None: ...

class ListLogsResponse(_message.Message):
    __slots__ = ("logs", "next_page_token")
    LOGS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    logs: _containers.RepeatedCompositeFieldContainer[LogRecord]
    next_page_token: str
    def __init__(self, logs: _Optional[_Iterable[_Union[LogRecord, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class Frame(_message.Message):
    __slots__ = ("function", "file", "line", "code")
    FUNCTION_FIELD_NUMBER: _ClassVar[int]
    FILE_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    function: str
    file: str
    line: int
    code: CodeRef
    def __init__(self, function: _Optional[str] = ..., file: _Optional[str] = ..., line: _Optional[int] = ..., code: _Optional[_Union[CodeRef, _Mapping]] = ...) -> None: ...

class Goroutine(_message.Message):
    __slots__ = ("id", "state", "wait_minutes", "frames", "created_by")
    ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    WAIT_MINUTES_FIELD_NUMBER: _ClassVar[int]
    FRAMES_FIELD_NUMBER: _ClassVar[int]
    CREATED_BY_FIELD_NUMBER: _ClassVar[int]
    id: int
    state: str
    wait_minutes: int
    frames: _containers.RepeatedCompositeFieldContainer[Frame]
    created_by: str
    def __init__(self, id: _Optional[int] = ..., state: _Optional[str] = ..., wait_minutes: _Optional[int] = ..., frames: _Optional[_Iterable[_Union[Frame, _Mapping]]] = ..., created_by: _Optional[str] = ...) -> None: ...

class GoroutineGroup(_message.Message):
    __slots__ = ("state", "count", "ids", "frames")
    STATE_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    IDS_FIELD_NUMBER: _ClassVar[int]
    FRAMES_FIELD_NUMBER: _ClassVar[int]
    state: str
    count: int
    ids: _containers.RepeatedScalarFieldContainer[int]
    frames: _containers.RepeatedCompositeFieldContainer[Frame]
    def __init__(self, state: _Optional[str] = ..., count: _Optional[int] = ..., ids: _Optional[_Iterable[int]] = ..., frames: _Optional[_Iterable[_Union[Frame, _Mapping]]] = ...) -> None: ...

class CrashSummary(_message.Message):
    __slots__ = ("id", "service", "version", "panic", "top", "count", "first_seen", "last_seen", "source", "built_from")
    ID_FIELD_NUMBER: _ClassVar[int]
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    PANIC_FIELD_NUMBER: _ClassVar[int]
    TOP_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    FIRST_SEEN_FIELD_NUMBER: _ClassVar[int]
    LAST_SEEN_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    BUILT_FROM_FIELD_NUMBER: _ClassVar[int]
    id: str
    service: str
    version: str
    panic: str
    top: Frame
    count: int
    first_seen: _timestamp_pb2.Timestamp
    last_seen: _timestamp_pb2.Timestamp
    source: str
    built_from: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, id: _Optional[str] = ..., service: _Optional[str] = ..., version: _Optional[str] = ..., panic: _Optional[str] = ..., top: _Optional[_Union[Frame, _Mapping]] = ..., count: _Optional[int] = ..., first_seen: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_seen: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., source: _Optional[str] = ..., built_from: _Optional[_Iterable[str]] = ...) -> None: ...

class ReportCrashRequest(_message.Message):
    __slots__ = ("service", "version", "text")
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    service: str
    version: str
    text: str
    def __init__(self, service: _Optional[str] = ..., version: _Optional[str] = ..., text: _Optional[str] = ...) -> None: ...

class ReportCrashResponse(_message.Message):
    __slots__ = ("crash",)
    CRASH_FIELD_NUMBER: _ClassVar[int]
    crash: CrashSummary
    def __init__(self, crash: _Optional[_Union[CrashSummary, _Mapping]] = ...) -> None: ...

class ListCrashesRequest(_message.Message):
    __slots__ = ("service", "since", "page_size", "page_token")
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    service: str
    since: _timestamp_pb2.Timestamp
    page_size: int
    page_token: str
    def __init__(self, service: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListCrashesResponse(_message.Message):
    __slots__ = ("crashes", "next_page_token")
    CRASHES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    crashes: _containers.RepeatedCompositeFieldContainer[CrashSummary]
    next_page_token: str
    def __init__(self, crashes: _Optional[_Iterable[_Union[CrashSummary, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class GetCrashRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetCrashResponse(_message.Message):
    __slots__ = ("summary", "crashing", "groups", "trace_id", "raw")
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    CRASHING_FIELD_NUMBER: _ClassVar[int]
    GROUPS_FIELD_NUMBER: _ClassVar[int]
    TRACE_ID_FIELD_NUMBER: _ClassVar[int]
    RAW_FIELD_NUMBER: _ClassVar[int]
    summary: CrashSummary
    crashing: Goroutine
    groups: _containers.RepeatedCompositeFieldContainer[GoroutineGroup]
    trace_id: str
    raw: str
    def __init__(self, summary: _Optional[_Union[CrashSummary, _Mapping]] = ..., crashing: _Optional[_Union[Goroutine, _Mapping]] = ..., groups: _Optional[_Iterable[_Union[GoroutineGroup, _Mapping]]] = ..., trace_id: _Optional[str] = ..., raw: _Optional[str] = ...) -> None: ...

class Probe(_message.Message):
    __slots__ = ("id", "service", "version", "file", "line", "kind", "message", "state", "requested_by", "approved_by", "create_time", "approve_time", "end_time", "expire_time", "hits", "max_hits", "code", "built_from")
    ID_FIELD_NUMBER: _ClassVar[int]
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    FILE_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    REQUESTED_BY_FIELD_NUMBER: _ClassVar[int]
    APPROVED_BY_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    APPROVE_TIME_FIELD_NUMBER: _ClassVar[int]
    END_TIME_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    HITS_FIELD_NUMBER: _ClassVar[int]
    MAX_HITS_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    BUILT_FROM_FIELD_NUMBER: _ClassVar[int]
    id: str
    service: str
    version: str
    file: str
    line: int
    kind: str
    message: str
    state: str
    requested_by: str
    approved_by: str
    create_time: _timestamp_pb2.Timestamp
    approve_time: _timestamp_pb2.Timestamp
    end_time: _timestamp_pb2.Timestamp
    expire_time: _timestamp_pb2.Timestamp
    hits: int
    max_hits: int
    code: CodeRef
    built_from: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, id: _Optional[str] = ..., service: _Optional[str] = ..., version: _Optional[str] = ..., file: _Optional[str] = ..., line: _Optional[int] = ..., kind: _Optional[str] = ..., message: _Optional[str] = ..., state: _Optional[str] = ..., requested_by: _Optional[str] = ..., approved_by: _Optional[str] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., approve_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., end_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., hits: _Optional[int] = ..., max_hits: _Optional[int] = ..., code: _Optional[_Union[CodeRef, _Mapping]] = ..., built_from: _Optional[_Iterable[str]] = ...) -> None: ...

class CreateProbeRequest(_message.Message):
    __slots__ = ("service", "version", "file", "line", "kind", "message")
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    FILE_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    service: str
    version: str
    file: str
    line: int
    kind: str
    message: str
    def __init__(self, service: _Optional[str] = ..., version: _Optional[str] = ..., file: _Optional[str] = ..., line: _Optional[int] = ..., kind: _Optional[str] = ..., message: _Optional[str] = ...) -> None: ...

class CreateProbeResponse(_message.Message):
    __slots__ = ("probe",)
    PROBE_FIELD_NUMBER: _ClassVar[int]
    probe: Probe
    def __init__(self, probe: _Optional[_Union[Probe, _Mapping]] = ...) -> None: ...

class ApproveProbeRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class ApproveProbeResponse(_message.Message):
    __slots__ = ("probe",)
    PROBE_FIELD_NUMBER: _ClassVar[int]
    probe: Probe
    def __init__(self, probe: _Optional[_Union[Probe, _Mapping]] = ...) -> None: ...

class ListProbesRequest(_message.Message):
    __slots__ = ("service", "state", "page_size", "page_token")
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    service: str
    state: str
    page_size: int
    page_token: str
    def __init__(self, service: _Optional[str] = ..., state: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListProbesResponse(_message.Message):
    __slots__ = ("probes", "next_page_token")
    PROBES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    probes: _containers.RepeatedCompositeFieldContainer[Probe]
    next_page_token: str
    def __init__(self, probes: _Optional[_Iterable[_Union[Probe, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class GetProbeSitesRequest(_message.Message):
    __slots__ = ("service", "version", "file")
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    FILE_FIELD_NUMBER: _ClassVar[int]
    service: str
    version: str
    file: str
    def __init__(self, service: _Optional[str] = ..., version: _Optional[str] = ..., file: _Optional[str] = ...) -> None: ...

class ProbeSite(_message.Message):
    __slots__ = ("line", "function", "variables")
    LINE_FIELD_NUMBER: _ClassVar[int]
    FUNCTION_FIELD_NUMBER: _ClassVar[int]
    VARIABLES_FIELD_NUMBER: _ClassVar[int]
    line: int
    function: str
    variables: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, line: _Optional[int] = ..., function: _Optional[str] = ..., variables: _Optional[_Iterable[str]] = ...) -> None: ...

class GetProbeSitesResponse(_message.Message):
    __slots__ = ("known", "file", "sites", "built_from")
    KNOWN_FIELD_NUMBER: _ClassVar[int]
    FILE_FIELD_NUMBER: _ClassVar[int]
    SITES_FIELD_NUMBER: _ClassVar[int]
    BUILT_FROM_FIELD_NUMBER: _ClassVar[int]
    known: bool
    file: str
    sites: _containers.RepeatedCompositeFieldContainer[ProbeSite]
    built_from: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, known: _Optional[bool] = ..., file: _Optional[str] = ..., sites: _Optional[_Iterable[_Union[ProbeSite, _Mapping]]] = ..., built_from: _Optional[_Iterable[str]] = ...) -> None: ...

class RemoveProbeRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class RemoveProbeResponse(_message.Message):
    __slots__ = ("probe",)
    PROBE_FIELD_NUMBER: _ClassVar[int]
    probe: Probe
    def __init__(self, probe: _Optional[_Union[Probe, _Mapping]] = ...) -> None: ...

class GetNodeStatsRequest(_message.Message):
    __slots__ = ("window_seconds",)
    WINDOW_SECONDS_FIELD_NUMBER: _ClassVar[int]
    window_seconds: int
    def __init__(self, window_seconds: _Optional[int] = ...) -> None: ...

class GetNodeStatsResponse(_message.Message):
    __slots__ = ("schema", "body", "fingerprint", "key", "signature")
    SCHEMA_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    KEY_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    schema: str
    body: str
    fingerprint: str
    key: str
    signature: str
    def __init__(self, schema: _Optional[str] = ..., body: _Optional[str] = ..., fingerprint: _Optional[str] = ..., key: _Optional[str] = ..., signature: _Optional[str] = ...) -> None: ...

class AgentSession(_message.Message):
    __slots__ = ("id", "transport", "client", "start_time", "last_time", "calls", "errors")
    ID_FIELD_NUMBER: _ClassVar[int]
    TRANSPORT_FIELD_NUMBER: _ClassVar[int]
    CLIENT_FIELD_NUMBER: _ClassVar[int]
    START_TIME_FIELD_NUMBER: _ClassVar[int]
    LAST_TIME_FIELD_NUMBER: _ClassVar[int]
    CALLS_FIELD_NUMBER: _ClassVar[int]
    ERRORS_FIELD_NUMBER: _ClassVar[int]
    id: str
    transport: str
    client: str
    start_time: _timestamp_pb2.Timestamp
    last_time: _timestamp_pb2.Timestamp
    calls: int
    errors: int
    def __init__(self, id: _Optional[str] = ..., transport: _Optional[str] = ..., client: _Optional[str] = ..., start_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., calls: _Optional[int] = ..., errors: _Optional[int] = ...) -> None: ...

class AgentCall(_message.Message):
    __slots__ = ("seq", "time", "tool", "duration_ms", "error", "arguments", "arguments_cut", "result", "result_cut", "result_bytes", "person", "grant")
    SEQ_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    TOOL_FIELD_NUMBER: _ClassVar[int]
    DURATION_MS_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    ARGUMENTS_FIELD_NUMBER: _ClassVar[int]
    ARGUMENTS_CUT_FIELD_NUMBER: _ClassVar[int]
    RESULT_FIELD_NUMBER: _ClassVar[int]
    RESULT_CUT_FIELD_NUMBER: _ClassVar[int]
    RESULT_BYTES_FIELD_NUMBER: _ClassVar[int]
    PERSON_FIELD_NUMBER: _ClassVar[int]
    GRANT_FIELD_NUMBER: _ClassVar[int]
    seq: int
    time: _timestamp_pb2.Timestamp
    tool: str
    duration_ms: int
    error: str
    arguments: str
    arguments_cut: bool
    result: str
    result_cut: bool
    result_bytes: int
    person: str
    grant: str
    def __init__(self, seq: _Optional[int] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., tool: _Optional[str] = ..., duration_ms: _Optional[int] = ..., error: _Optional[str] = ..., arguments: _Optional[str] = ..., arguments_cut: _Optional[bool] = ..., result: _Optional[str] = ..., result_cut: _Optional[bool] = ..., result_bytes: _Optional[int] = ..., person: _Optional[str] = ..., grant: _Optional[str] = ...) -> None: ...

class ListAgentSessionsRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListAgentSessionsResponse(_message.Message):
    __slots__ = ("sessions", "enabled")
    SESSIONS_FIELD_NUMBER: _ClassVar[int]
    ENABLED_FIELD_NUMBER: _ClassVar[int]
    sessions: _containers.RepeatedCompositeFieldContainer[AgentSession]
    enabled: bool
    def __init__(self, sessions: _Optional[_Iterable[_Union[AgentSession, _Mapping]]] = ..., enabled: _Optional[bool] = ...) -> None: ...

class GetAgentSessionRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetAgentSessionResponse(_message.Message):
    __slots__ = ("session", "calls")
    SESSION_FIELD_NUMBER: _ClassVar[int]
    CALLS_FIELD_NUMBER: _ClassVar[int]
    session: AgentSession
    calls: _containers.RepeatedCompositeFieldContainer[AgentCall]
    def __init__(self, session: _Optional[_Union[AgentSession, _Mapping]] = ..., calls: _Optional[_Iterable[_Union[AgentCall, _Mapping]]] = ...) -> None: ...

class AgentPacket(_message.Message):
    __slots__ = ("seq", "time", "kind", "dir", "agent", "provider", "session", "turn", "model", "name", "mcp_server", "error", "status", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "latency_us", "ttft_us", "bytes", "tool_set", "system_bytes", "message_bytes", "headers", "body", "body_cut", "call_id")
    SEQ_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    DIR_FIELD_NUMBER: _ClassVar[int]
    AGENT_FIELD_NUMBER: _ClassVar[int]
    PROVIDER_FIELD_NUMBER: _ClassVar[int]
    SESSION_FIELD_NUMBER: _ClassVar[int]
    TURN_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    MCP_SERVER_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    INPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
    CACHE_READ_TOKENS_FIELD_NUMBER: _ClassVar[int]
    CACHE_WRITE_TOKENS_FIELD_NUMBER: _ClassVar[int]
    LATENCY_US_FIELD_NUMBER: _ClassVar[int]
    TTFT_US_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    TOOL_SET_FIELD_NUMBER: _ClassVar[int]
    SYSTEM_BYTES_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_BYTES_FIELD_NUMBER: _ClassVar[int]
    HEADERS_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    BODY_CUT_FIELD_NUMBER: _ClassVar[int]
    CALL_ID_FIELD_NUMBER: _ClassVar[int]
    seq: int
    time: _timestamp_pb2.Timestamp
    kind: str
    dir: str
    agent: str
    provider: str
    session: str
    turn: int
    model: str
    name: str
    mcp_server: str
    error: str
    status: int
    input_tokens: int
    output_tokens: int
    cache_read_tokens: int
    cache_write_tokens: int
    latency_us: int
    ttft_us: int
    bytes: int
    tool_set: int
    system_bytes: int
    message_bytes: int
    headers: _containers.RepeatedCompositeFieldContainer[Attribute]
    body: str
    body_cut: bool
    call_id: str
    def __init__(self, seq: _Optional[int] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., kind: _Optional[str] = ..., dir: _Optional[str] = ..., agent: _Optional[str] = ..., provider: _Optional[str] = ..., session: _Optional[str] = ..., turn: _Optional[int] = ..., model: _Optional[str] = ..., name: _Optional[str] = ..., mcp_server: _Optional[str] = ..., error: _Optional[str] = ..., status: _Optional[int] = ..., input_tokens: _Optional[int] = ..., output_tokens: _Optional[int] = ..., cache_read_tokens: _Optional[int] = ..., cache_write_tokens: _Optional[int] = ..., latency_us: _Optional[int] = ..., ttft_us: _Optional[int] = ..., bytes: _Optional[int] = ..., tool_set: _Optional[int] = ..., system_bytes: _Optional[int] = ..., message_bytes: _Optional[int] = ..., headers: _Optional[_Iterable[_Union[Attribute, _Mapping]]] = ..., body: _Optional[str] = ..., body_cut: _Optional[bool] = ..., call_id: _Optional[str] = ...) -> None: ...

class AgentToolSet(_message.Message):
    __slots__ = ("id", "tools", "bytes")
    ID_FIELD_NUMBER: _ClassVar[int]
    TOOLS_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    id: int
    tools: _containers.RepeatedCompositeFieldContainer[AgentTool]
    bytes: int
    def __init__(self, id: _Optional[int] = ..., tools: _Optional[_Iterable[_Union[AgentTool, _Mapping]]] = ..., bytes: _Optional[int] = ...) -> None: ...

class AgentTool(_message.Message):
    __slots__ = ("name", "mcp_server", "bytes")
    NAME_FIELD_NUMBER: _ClassVar[int]
    MCP_SERVER_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    name: str
    mcp_server: str
    bytes: int
    def __init__(self, name: _Optional[str] = ..., mcp_server: _Optional[str] = ..., bytes: _Optional[int] = ...) -> None: ...

class AgentTrafficSummary(_message.Message):
    __slots__ = ("replies", "errors", "latency_p50_us", "latency_p95_us", "latency_p99_us", "ttft_p50_us", "ttft_p95_us", "ttft_p99_us", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "tool_calls")
    REPLIES_FIELD_NUMBER: _ClassVar[int]
    ERRORS_FIELD_NUMBER: _ClassVar[int]
    LATENCY_P50_US_FIELD_NUMBER: _ClassVar[int]
    LATENCY_P95_US_FIELD_NUMBER: _ClassVar[int]
    LATENCY_P99_US_FIELD_NUMBER: _ClassVar[int]
    TTFT_P50_US_FIELD_NUMBER: _ClassVar[int]
    TTFT_P95_US_FIELD_NUMBER: _ClassVar[int]
    TTFT_P99_US_FIELD_NUMBER: _ClassVar[int]
    INPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
    CACHE_READ_TOKENS_FIELD_NUMBER: _ClassVar[int]
    CACHE_WRITE_TOKENS_FIELD_NUMBER: _ClassVar[int]
    TOOL_CALLS_FIELD_NUMBER: _ClassVar[int]
    replies: int
    errors: int
    latency_p50_us: int
    latency_p95_us: int
    latency_p99_us: int
    ttft_p50_us: int
    ttft_p95_us: int
    ttft_p99_us: int
    input_tokens: int
    output_tokens: int
    cache_read_tokens: int
    cache_write_tokens: int
    tool_calls: int
    def __init__(self, replies: _Optional[int] = ..., errors: _Optional[int] = ..., latency_p50_us: _Optional[int] = ..., latency_p95_us: _Optional[int] = ..., latency_p99_us: _Optional[int] = ..., ttft_p50_us: _Optional[int] = ..., ttft_p95_us: _Optional[int] = ..., ttft_p99_us: _Optional[int] = ..., input_tokens: _Optional[int] = ..., output_tokens: _Optional[int] = ..., cache_read_tokens: _Optional[int] = ..., cache_write_tokens: _Optional[int] = ..., tool_calls: _Optional[int] = ...) -> None: ...

class AgentTrafficFilter(_message.Message):
    __slots__ = ("agent", "session", "kinds", "name")
    AGENT_FIELD_NUMBER: _ClassVar[int]
    SESSION_FIELD_NUMBER: _ClassVar[int]
    KINDS_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    agent: str
    session: str
    kinds: _containers.RepeatedScalarFieldContainer[str]
    name: str
    def __init__(self, agent: _Optional[str] = ..., session: _Optional[str] = ..., kinds: _Optional[_Iterable[str]] = ..., name: _Optional[str] = ...) -> None: ...

class ListAgentTrafficRequest(_message.Message):
    __slots__ = ("filter", "page_size", "before_seq")
    FILTER_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    BEFORE_SEQ_FIELD_NUMBER: _ClassVar[int]
    filter: AgentTrafficFilter
    page_size: int
    before_seq: int
    def __init__(self, filter: _Optional[_Union[AgentTrafficFilter, _Mapping]] = ..., page_size: _Optional[int] = ..., before_seq: _Optional[int] = ...) -> None: ...

class ListAgentTrafficResponse(_message.Message):
    __slots__ = ("packets", "tool_sets", "summary", "next_seq", "older_seq", "routes", "enabled", "addr", "otlp_address")
    PACKETS_FIELD_NUMBER: _ClassVar[int]
    TOOL_SETS_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    NEXT_SEQ_FIELD_NUMBER: _ClassVar[int]
    OLDER_SEQ_FIELD_NUMBER: _ClassVar[int]
    ROUTES_FIELD_NUMBER: _ClassVar[int]
    ENABLED_FIELD_NUMBER: _ClassVar[int]
    ADDR_FIELD_NUMBER: _ClassVar[int]
    OTLP_ADDRESS_FIELD_NUMBER: _ClassVar[int]
    packets: _containers.RepeatedCompositeFieldContainer[AgentPacket]
    tool_sets: _containers.RepeatedCompositeFieldContainer[AgentToolSet]
    summary: AgentTrafficSummary
    next_seq: int
    older_seq: int
    routes: _containers.RepeatedScalarFieldContainer[str]
    enabled: bool
    addr: str
    otlp_address: str
    def __init__(self, packets: _Optional[_Iterable[_Union[AgentPacket, _Mapping]]] = ..., tool_sets: _Optional[_Iterable[_Union[AgentToolSet, _Mapping]]] = ..., summary: _Optional[_Union[AgentTrafficSummary, _Mapping]] = ..., next_seq: _Optional[int] = ..., older_seq: _Optional[int] = ..., routes: _Optional[_Iterable[str]] = ..., enabled: _Optional[bool] = ..., addr: _Optional[str] = ..., otlp_address: _Optional[str] = ...) -> None: ...

class GetAgentTurnRequest(_message.Message):
    __slots__ = ("session", "turn")
    SESSION_FIELD_NUMBER: _ClassVar[int]
    TURN_FIELD_NUMBER: _ClassVar[int]
    session: str
    turn: int
    def __init__(self, session: _Optional[str] = ..., turn: _Optional[int] = ...) -> None: ...

class GetAgentTurnResponse(_message.Message):
    __slots__ = ("packets", "tool_sets", "span")
    PACKETS_FIELD_NUMBER: _ClassVar[int]
    TOOL_SETS_FIELD_NUMBER: _ClassVar[int]
    SPAN_FIELD_NUMBER: _ClassVar[int]
    packets: _containers.RepeatedCompositeFieldContainer[AgentPacket]
    tool_sets: _containers.RepeatedCompositeFieldContainer[AgentToolSet]
    span: Span
    def __init__(self, packets: _Optional[_Iterable[_Union[AgentPacket, _Mapping]]] = ..., tool_sets: _Optional[_Iterable[_Union[AgentToolSet, _Mapping]]] = ..., span: _Optional[_Union[Span, _Mapping]] = ...) -> None: ...

class WatchAgentTrafficRequest(_message.Message):
    __slots__ = ("filter", "from_seq")
    FILTER_FIELD_NUMBER: _ClassVar[int]
    FROM_SEQ_FIELD_NUMBER: _ClassVar[int]
    filter: AgentTrafficFilter
    from_seq: int
    def __init__(self, filter: _Optional[_Union[AgentTrafficFilter, _Mapping]] = ..., from_seq: _Optional[int] = ...) -> None: ...

class WatchAgentTrafficResponse(_message.Message):
    __slots__ = ("packet", "tool_set", "summary", "dropped")
    PACKET_FIELD_NUMBER: _ClassVar[int]
    TOOL_SET_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    DROPPED_FIELD_NUMBER: _ClassVar[int]
    packet: AgentPacket
    tool_set: AgentToolSet
    summary: AgentTrafficSummary
    dropped: int
    def __init__(self, packet: _Optional[_Union[AgentPacket, _Mapping]] = ..., tool_set: _Optional[_Union[AgentToolSet, _Mapping]] = ..., summary: _Optional[_Union[AgentTrafficSummary, _Mapping]] = ..., dropped: _Optional[int] = ...) -> None: ...

class GetAgentEfficiencyRequest(_message.Message):
    __slots__ = ("agent", "session", "route")
    AGENT_FIELD_NUMBER: _ClassVar[int]
    SESSION_FIELD_NUMBER: _ClassVar[int]
    ROUTE_FIELD_NUMBER: _ClassVar[int]
    agent: str
    session: str
    route: str
    def __init__(self, agent: _Optional[str] = ..., session: _Optional[str] = ..., route: _Optional[str] = ...) -> None: ...

class GetAgentEfficiencyResponse(_message.Message):
    __slots__ = ("tools", "models", "summary", "from_seq", "to_seq", "cut_requests", "rows_cut", "unmatched_results", "routes")
    TOOLS_FIELD_NUMBER: _ClassVar[int]
    MODELS_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    FROM_SEQ_FIELD_NUMBER: _ClassVar[int]
    TO_SEQ_FIELD_NUMBER: _ClassVar[int]
    CUT_REQUESTS_FIELD_NUMBER: _ClassVar[int]
    ROWS_CUT_FIELD_NUMBER: _ClassVar[int]
    UNMATCHED_RESULTS_FIELD_NUMBER: _ClassVar[int]
    ROUTES_FIELD_NUMBER: _ClassVar[int]
    tools: _containers.RepeatedCompositeFieldContainer[AgentToolEfficiency]
    models: _containers.RepeatedCompositeFieldContainer[AgentModelEfficiency]
    summary: AgentTrafficSummary
    from_seq: int
    to_seq: int
    cut_requests: int
    rows_cut: bool
    unmatched_results: int
    routes: _containers.RepeatedCompositeFieldContainer[AgentRouteEfficiency]
    def __init__(self, tools: _Optional[_Iterable[_Union[AgentToolEfficiency, _Mapping]]] = ..., models: _Optional[_Iterable[_Union[AgentModelEfficiency, _Mapping]]] = ..., summary: _Optional[_Union[AgentTrafficSummary, _Mapping]] = ..., from_seq: _Optional[int] = ..., to_seq: _Optional[int] = ..., cut_requests: _Optional[int] = ..., rows_cut: _Optional[bool] = ..., unmatched_results: _Optional[int] = ..., routes: _Optional[_Iterable[_Union[AgentRouteEfficiency, _Mapping]]] = ...) -> None: ...

class AgentToolEfficiency(_message.Message):
    __slots__ = ("name", "mcp_server", "kind", "offered", "called", "offered_unused", "definition_bytes", "offered_bytes", "tokens_around_p50", "results", "errors", "latency_p50_us", "latency_p95_us", "latency_p99_us", "retries", "loaded")
    NAME_FIELD_NUMBER: _ClassVar[int]
    MCP_SERVER_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    OFFERED_FIELD_NUMBER: _ClassVar[int]
    CALLED_FIELD_NUMBER: _ClassVar[int]
    OFFERED_UNUSED_FIELD_NUMBER: _ClassVar[int]
    DEFINITION_BYTES_FIELD_NUMBER: _ClassVar[int]
    OFFERED_BYTES_FIELD_NUMBER: _ClassVar[int]
    TOKENS_AROUND_P50_FIELD_NUMBER: _ClassVar[int]
    RESULTS_FIELD_NUMBER: _ClassVar[int]
    ERRORS_FIELD_NUMBER: _ClassVar[int]
    LATENCY_P50_US_FIELD_NUMBER: _ClassVar[int]
    LATENCY_P95_US_FIELD_NUMBER: _ClassVar[int]
    LATENCY_P99_US_FIELD_NUMBER: _ClassVar[int]
    RETRIES_FIELD_NUMBER: _ClassVar[int]
    LOADED_FIELD_NUMBER: _ClassVar[int]
    name: str
    mcp_server: str
    kind: str
    offered: int
    called: int
    offered_unused: int
    definition_bytes: int
    offered_bytes: int
    tokens_around_p50: int
    results: int
    errors: int
    latency_p50_us: int
    latency_p95_us: int
    latency_p99_us: int
    retries: int
    loaded: int
    def __init__(self, name: _Optional[str] = ..., mcp_server: _Optional[str] = ..., kind: _Optional[str] = ..., offered: _Optional[int] = ..., called: _Optional[int] = ..., offered_unused: _Optional[int] = ..., definition_bytes: _Optional[int] = ..., offered_bytes: _Optional[int] = ..., tokens_around_p50: _Optional[int] = ..., results: _Optional[int] = ..., errors: _Optional[int] = ..., latency_p50_us: _Optional[int] = ..., latency_p95_us: _Optional[int] = ..., latency_p99_us: _Optional[int] = ..., retries: _Optional[int] = ..., loaded: _Optional[int] = ...) -> None: ...

class AgentModelEfficiency(_message.Message):
    __slots__ = ("model", "summary")
    MODEL_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    model: str
    summary: AgentTrafficSummary
    def __init__(self, model: _Optional[str] = ..., summary: _Optional[_Union[AgentTrafficSummary, _Mapping]] = ...) -> None: ...

class AgentRouteEfficiency(_message.Message):
    __slots__ = ("route", "summary")
    ROUTE_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    route: str
    summary: AgentTrafficSummary
    def __init__(self, route: _Optional[str] = ..., summary: _Optional[_Union[AgentTrafficSummary, _Mapping]] = ...) -> None: ...
