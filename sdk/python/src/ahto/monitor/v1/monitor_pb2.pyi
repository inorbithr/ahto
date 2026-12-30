import datetime

from ahto.base.v1 import options_pb2 as _options_pb2
from ahto.options.v1 import options_pb2 as _options_pb2_1
from google.api import annotations_pb2 as _annotations_pb2
from google.api import field_behavior_pb2 as _field_behavior_pb2
from google.protobuf import field_mask_pb2 as _field_mask_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class MonitorKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    MONITOR_KIND_UNSPECIFIED: _ClassVar[MonitorKind]
    MONITOR_KIND_HTTP: _ClassVar[MonitorKind]
    MONITOR_KIND_TCP: _ClassVar[MonitorKind]
    MONITOR_KIND_GRPC: _ClassVar[MonitorKind]

class Health(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    HEALTH_UNSPECIFIED: _ClassVar[Health]
    HEALTH_UP: _ClassVar[Health]
    HEALTH_DOWN: _ClassVar[Health]
    HEALTH_UNKNOWN: _ClassVar[Health]
    HEALTH_PAUSED: _ClassVar[Health]

class ErrorClass(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    ERROR_CLASS_UNSPECIFIED: _ClassVar[ErrorClass]
    ERROR_CLASS_DNS: _ClassVar[ErrorClass]
    ERROR_CLASS_REFUSED: _ClassVar[ErrorClass]
    ERROR_CLASS_TIMEOUT: _ClassVar[ErrorClass]
    ERROR_CLASS_TLS: _ClassVar[ErrorClass]
    ERROR_CLASS_STATUS: _ClassVar[ErrorClass]
    ERROR_CLASS_SLOW: _ClassVar[ErrorClass]
    ERROR_CLASS_BLOCKED_ADDRESS: _ClassVar[ErrorClass]
    ERROR_CLASS_OTHER: _ClassVar[ErrorClass]

class RunSource(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    RUN_SOURCE_UNSPECIFIED: _ClassVar[RunSource]
    RUN_SOURCE_SCHEDULED: _ClassVar[RunSource]
    RUN_SOURCE_RUN_ONCE: _ClassVar[RunSource]
MONITOR_KIND_UNSPECIFIED: MonitorKind
MONITOR_KIND_HTTP: MonitorKind
MONITOR_KIND_TCP: MonitorKind
MONITOR_KIND_GRPC: MonitorKind
HEALTH_UNSPECIFIED: Health
HEALTH_UP: Health
HEALTH_DOWN: Health
HEALTH_UNKNOWN: Health
HEALTH_PAUSED: Health
ERROR_CLASS_UNSPECIFIED: ErrorClass
ERROR_CLASS_DNS: ErrorClass
ERROR_CLASS_REFUSED: ErrorClass
ERROR_CLASS_TIMEOUT: ErrorClass
ERROR_CLASS_TLS: ErrorClass
ERROR_CLASS_STATUS: ErrorClass
ERROR_CLASS_SLOW: ErrorClass
ERROR_CLASS_BLOCKED_ADDRESS: ErrorClass
ERROR_CLASS_OTHER: ErrorClass
RUN_SOURCE_UNSPECIFIED: RunSource
RUN_SOURCE_SCHEDULED: RunSource
RUN_SOURCE_RUN_ONCE: RunSource

class Monitor(_message.Message):
    __slots__ = ("id", "name", "kind", "target", "interval_secs", "timeout_ms", "expect_status", "max_ms", "fail_after", "private", "paused", "tags", "health", "last_run_at", "next_run_at", "removable", "created_by")
    class TagsEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    TARGET_FIELD_NUMBER: _ClassVar[int]
    INTERVAL_SECS_FIELD_NUMBER: _ClassVar[int]
    TIMEOUT_MS_FIELD_NUMBER: _ClassVar[int]
    EXPECT_STATUS_FIELD_NUMBER: _ClassVar[int]
    MAX_MS_FIELD_NUMBER: _ClassVar[int]
    FAIL_AFTER_FIELD_NUMBER: _ClassVar[int]
    PRIVATE_FIELD_NUMBER: _ClassVar[int]
    PAUSED_FIELD_NUMBER: _ClassVar[int]
    TAGS_FIELD_NUMBER: _ClassVar[int]
    HEALTH_FIELD_NUMBER: _ClassVar[int]
    LAST_RUN_AT_FIELD_NUMBER: _ClassVar[int]
    NEXT_RUN_AT_FIELD_NUMBER: _ClassVar[int]
    REMOVABLE_FIELD_NUMBER: _ClassVar[int]
    CREATED_BY_FIELD_NUMBER: _ClassVar[int]
    id: str
    name: str
    kind: MonitorKind
    target: str
    interval_secs: int
    timeout_ms: int
    expect_status: int
    max_ms: int
    fail_after: int
    private: bool
    paused: bool
    tags: _containers.ScalarMap[str, str]
    health: Health
    last_run_at: _timestamp_pb2.Timestamp
    next_run_at: _timestamp_pb2.Timestamp
    removable: bool
    created_by: str
    def __init__(self, id: _Optional[str] = ..., name: _Optional[str] = ..., kind: _Optional[_Union[MonitorKind, str]] = ..., target: _Optional[str] = ..., interval_secs: _Optional[int] = ..., timeout_ms: _Optional[int] = ..., expect_status: _Optional[int] = ..., max_ms: _Optional[int] = ..., fail_after: _Optional[int] = ..., private: _Optional[bool] = ..., paused: _Optional[bool] = ..., tags: _Optional[_Mapping[str, str]] = ..., health: _Optional[_Union[Health, str]] = ..., last_run_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., next_run_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., removable: _Optional[bool] = ..., created_by: _Optional[str] = ...) -> None: ...

class Run(_message.Message):
    __slots__ = ("at", "ok", "latency_ms", "status_class", "error_class")
    AT_FIELD_NUMBER: _ClassVar[int]
    OK_FIELD_NUMBER: _ClassVar[int]
    LATENCY_MS_FIELD_NUMBER: _ClassVar[int]
    STATUS_CLASS_FIELD_NUMBER: _ClassVar[int]
    ERROR_CLASS_FIELD_NUMBER: _ClassVar[int]
    at: _timestamp_pb2.Timestamp
    ok: bool
    latency_ms: int
    status_class: int
    error_class: ErrorClass
    def __init__(self, at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., ok: _Optional[bool] = ..., latency_ms: _Optional[int] = ..., status_class: _Optional[int] = ..., error_class: _Optional[_Union[ErrorClass, str]] = ...) -> None: ...

class Bucket(_message.Message):
    __slots__ = ("start", "runs", "passes", "p50_ms", "p95_ms", "failures")
    class FailuresEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: int
        def __init__(self, key: _Optional[str] = ..., value: _Optional[int] = ...) -> None: ...
    START_FIELD_NUMBER: _ClassVar[int]
    RUNS_FIELD_NUMBER: _ClassVar[int]
    PASSES_FIELD_NUMBER: _ClassVar[int]
    P50_MS_FIELD_NUMBER: _ClassVar[int]
    P95_MS_FIELD_NUMBER: _ClassVar[int]
    FAILURES_FIELD_NUMBER: _ClassVar[int]
    start: _timestamp_pb2.Timestamp
    runs: int
    passes: int
    p50_ms: int
    p95_ms: int
    failures: _containers.ScalarMap[str, int]
    def __init__(self, start: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., runs: _Optional[int] = ..., passes: _Optional[int] = ..., p50_ms: _Optional[int] = ..., p95_ms: _Optional[int] = ..., failures: _Optional[_Mapping[str, int]] = ...) -> None: ...

class Window(_message.Message):
    __slots__ = ("seconds", "runs", "passes", "uptime", "p50_ms", "p95_ms")
    SECONDS_FIELD_NUMBER: _ClassVar[int]
    RUNS_FIELD_NUMBER: _ClassVar[int]
    PASSES_FIELD_NUMBER: _ClassVar[int]
    UPTIME_FIELD_NUMBER: _ClassVar[int]
    P50_MS_FIELD_NUMBER: _ClassVar[int]
    P95_MS_FIELD_NUMBER: _ClassVar[int]
    seconds: int
    runs: int
    passes: int
    uptime: float
    p50_ms: int
    p95_ms: int
    def __init__(self, seconds: _Optional[int] = ..., runs: _Optional[int] = ..., passes: _Optional[int] = ..., uptime: _Optional[float] = ..., p50_ms: _Optional[int] = ..., p95_ms: _Optional[int] = ...) -> None: ...

class ListMonitorsRequest(_message.Message):
    __slots__ = ("page_size", "page_token")
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    page_size: int
    page_token: str
    def __init__(self, page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListMonitorsResponse(_message.Message):
    __slots__ = ("monitors", "next_page_token", "total_size")
    MONITORS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    monitors: _containers.RepeatedCompositeFieldContainer[Monitor]
    next_page_token: str
    total_size: int
    def __init__(self, monitors: _Optional[_Iterable[_Union[Monitor, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class GetMonitorRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetMonitorResponse(_message.Message):
    __slots__ = ("monitor",)
    MONITOR_FIELD_NUMBER: _ClassVar[int]
    monitor: Monitor
    def __init__(self, monitor: _Optional[_Union[Monitor, _Mapping]] = ...) -> None: ...

class AddMonitorRequest(_message.Message):
    __slots__ = ("monitor",)
    MONITOR_FIELD_NUMBER: _ClassVar[int]
    monitor: Monitor
    def __init__(self, monitor: _Optional[_Union[Monitor, _Mapping]] = ...) -> None: ...

class AddMonitorResponse(_message.Message):
    __slots__ = ("monitor",)
    MONITOR_FIELD_NUMBER: _ClassVar[int]
    monitor: Monitor
    def __init__(self, monitor: _Optional[_Union[Monitor, _Mapping]] = ...) -> None: ...

class UpdateMonitorRequest(_message.Message):
    __slots__ = ("id", "monitor", "update_mask")
    ID_FIELD_NUMBER: _ClassVar[int]
    MONITOR_FIELD_NUMBER: _ClassVar[int]
    UPDATE_MASK_FIELD_NUMBER: _ClassVar[int]
    id: str
    monitor: Monitor
    update_mask: _field_mask_pb2.FieldMask
    def __init__(self, id: _Optional[str] = ..., monitor: _Optional[_Union[Monitor, _Mapping]] = ..., update_mask: _Optional[_Union[_field_mask_pb2.FieldMask, _Mapping]] = ...) -> None: ...

class UpdateMonitorResponse(_message.Message):
    __slots__ = ("monitor",)
    MONITOR_FIELD_NUMBER: _ClassVar[int]
    monitor: Monitor
    def __init__(self, monitor: _Optional[_Union[Monitor, _Mapping]] = ...) -> None: ...

class RunOnceRequest(_message.Message):
    __slots__ = ("id", "parts")
    ID_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    id: str
    parts: bool
    def __init__(self, id: _Optional[str] = ..., parts: _Optional[bool] = ...) -> None: ...

class GetLastFailureRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetLastFailureResponse(_message.Message):
    __slots__ = ("failure",)
    FAILURE_FIELD_NUMBER: _ClassVar[int]
    failure: LastFailure
    def __init__(self, failure: _Optional[_Union[LastFailure, _Mapping]] = ...) -> None: ...

class LastFailure(_message.Message):
    __slots__ = ("at", "error_class", "latency_ms", "http_status", "grpc_status", "parts", "text")
    AT_FIELD_NUMBER: _ClassVar[int]
    ERROR_CLASS_FIELD_NUMBER: _ClassVar[int]
    LATENCY_MS_FIELD_NUMBER: _ClassVar[int]
    HTTP_STATUS_FIELD_NUMBER: _ClassVar[int]
    GRPC_STATUS_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    at: _timestamp_pb2.Timestamp
    error_class: ErrorClass
    latency_ms: int
    http_status: int
    grpc_status: str
    parts: Parts
    text: str
    def __init__(self, at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., error_class: _Optional[_Union[ErrorClass, str]] = ..., latency_ms: _Optional[int] = ..., http_status: _Optional[int] = ..., grpc_status: _Optional[str] = ..., parts: _Optional[_Union[Parts, _Mapping]] = ..., text: _Optional[str] = ...) -> None: ...

class Parts(_message.Message):
    __slots__ = ("dns_ms", "connect_ms", "tls_ms", "wait_ms", "receive_ms")
    DNS_MS_FIELD_NUMBER: _ClassVar[int]
    CONNECT_MS_FIELD_NUMBER: _ClassVar[int]
    TLS_MS_FIELD_NUMBER: _ClassVar[int]
    WAIT_MS_FIELD_NUMBER: _ClassVar[int]
    RECEIVE_MS_FIELD_NUMBER: _ClassVar[int]
    dns_ms: int
    connect_ms: int
    tls_ms: int
    wait_ms: int
    receive_ms: int
    def __init__(self, dns_ms: _Optional[int] = ..., connect_ms: _Optional[int] = ..., tls_ms: _Optional[int] = ..., wait_ms: _Optional[int] = ..., receive_ms: _Optional[int] = ...) -> None: ...

class RunOnceResponse(_message.Message):
    __slots__ = ("run", "monitor", "parts")
    RUN_FIELD_NUMBER: _ClassVar[int]
    MONITOR_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    run: Run
    monitor: Monitor
    parts: Parts
    def __init__(self, run: _Optional[_Union[Run, _Mapping]] = ..., monitor: _Optional[_Union[Monitor, _Mapping]] = ..., parts: _Optional[_Union[Parts, _Mapping]] = ...) -> None: ...

class TestMonitorRequest(_message.Message):
    __slots__ = ("monitor", "parts")
    MONITOR_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    monitor: Monitor
    parts: bool
    def __init__(self, monitor: _Optional[_Union[Monitor, _Mapping]] = ..., parts: _Optional[bool] = ...) -> None: ...

class TestMonitorResponse(_message.Message):
    __slots__ = ("run", "parts")
    RUN_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    run: Run
    parts: Parts
    def __init__(self, run: _Optional[_Union[Run, _Mapping]] = ..., parts: _Optional[_Union[Parts, _Mapping]] = ...) -> None: ...

class RemoveMonitorRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class RemoveMonitorResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class WatchMonitorsRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class MonitorState(_message.Message):
    __slots__ = ("monitor", "latest_run")
    MONITOR_FIELD_NUMBER: _ClassVar[int]
    LATEST_RUN_FIELD_NUMBER: _ClassVar[int]
    monitor: Monitor
    latest_run: Run
    def __init__(self, monitor: _Optional[_Union[Monitor, _Mapping]] = ..., latest_run: _Optional[_Union[Run, _Mapping]] = ...) -> None: ...

class MonitorSnapshot(_message.Message):
    __slots__ = ("monitors",)
    MONITORS_FIELD_NUMBER: _ClassVar[int]
    monitors: _containers.RepeatedCompositeFieldContainer[MonitorState]
    def __init__(self, monitors: _Optional[_Iterable[_Union[MonitorState, _Mapping]]] = ...) -> None: ...

class MonitorRun(_message.Message):
    __slots__ = ("monitor", "run", "source")
    MONITOR_FIELD_NUMBER: _ClassVar[int]
    RUN_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    monitor: Monitor
    run: Run
    source: RunSource
    def __init__(self, monitor: _Optional[_Union[Monitor, _Mapping]] = ..., run: _Optional[_Union[Run, _Mapping]] = ..., source: _Optional[_Union[RunSource, str]] = ...) -> None: ...

class WatchMonitorsResponse(_message.Message):
    __slots__ = ("snapshot", "run", "added", "changed", "removed")
    SNAPSHOT_FIELD_NUMBER: _ClassVar[int]
    RUN_FIELD_NUMBER: _ClassVar[int]
    ADDED_FIELD_NUMBER: _ClassVar[int]
    CHANGED_FIELD_NUMBER: _ClassVar[int]
    REMOVED_FIELD_NUMBER: _ClassVar[int]
    snapshot: MonitorSnapshot
    run: MonitorRun
    added: Monitor
    changed: Monitor
    removed: str
    def __init__(self, snapshot: _Optional[_Union[MonitorSnapshot, _Mapping]] = ..., run: _Optional[_Union[MonitorRun, _Mapping]] = ..., added: _Optional[_Union[Monitor, _Mapping]] = ..., changed: _Optional[_Union[Monitor, _Mapping]] = ..., removed: _Optional[str] = ...) -> None: ...

class ListRunsRequest(_message.Message):
    __slots__ = ("id", "page_size", "page_token")
    ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    id: str
    page_size: int
    page_token: str
    def __init__(self, id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListRunsResponse(_message.Message):
    __slots__ = ("runs", "next_page_token", "total_size")
    RUNS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    runs: _containers.RepeatedCompositeFieldContainer[Run]
    next_page_token: str
    total_size: int
    def __init__(self, runs: _Optional[_Iterable[_Union[Run, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class GetSeriesRequest(_message.Message):
    __slots__ = ("id", "window_secs", "buckets")
    ID_FIELD_NUMBER: _ClassVar[int]
    WINDOW_SECS_FIELD_NUMBER: _ClassVar[int]
    BUCKETS_FIELD_NUMBER: _ClassVar[int]
    id: str
    window_secs: int
    buckets: int
    def __init__(self, id: _Optional[str] = ..., window_secs: _Optional[int] = ..., buckets: _Optional[int] = ...) -> None: ...

class GetSeriesResponse(_message.Message):
    __slots__ = ("buckets", "bucket_secs")
    BUCKETS_FIELD_NUMBER: _ClassVar[int]
    BUCKET_SECS_FIELD_NUMBER: _ClassVar[int]
    buckets: _containers.RepeatedCompositeFieldContainer[Bucket]
    bucket_secs: int
    def __init__(self, buckets: _Optional[_Iterable[_Union[Bucket, _Mapping]]] = ..., bucket_secs: _Optional[int] = ...) -> None: ...

class GetSummaryRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetSummaryResponse(_message.Message):
    __slots__ = ("monitor", "windows", "last_failure_at")
    MONITOR_FIELD_NUMBER: _ClassVar[int]
    WINDOWS_FIELD_NUMBER: _ClassVar[int]
    LAST_FAILURE_AT_FIELD_NUMBER: _ClassVar[int]
    monitor: Monitor
    windows: _containers.RepeatedCompositeFieldContainer[Window]
    last_failure_at: _timestamp_pb2.Timestamp
    def __init__(self, monitor: _Optional[_Union[Monitor, _Mapping]] = ..., windows: _Optional[_Iterable[_Union[Window, _Mapping]]] = ..., last_failure_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...
