import datetime

from ahto.base.v1 import options_pb2 as _options_pb2
from ahto.options.v1 import options_pb2 as _options_pb2_1
from google.api import annotations_pb2 as _annotations_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class HistoryReason(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    HISTORY_REASON_UNSPECIFIED: _ClassVar[HistoryReason]
    HISTORY_REASON_SECRET_FOUND: _ClassVar[HistoryReason]
    HISTORY_REASON_WITHHELD: _ClassVar[HistoryReason]
    HISTORY_REASON_DIGEST_MISMATCH: _ClassVar[HistoryReason]
    HISTORY_REASON_PART_TOO_LARGE: _ClassVar[HistoryReason]
    HISTORY_REASON_BAD_REFERENCE: _ClassVar[HistoryReason]
    HISTORY_REASON_FORGOTTEN: _ClassVar[HistoryReason]
    HISTORY_REASON_PAST_END: _ClassVar[HistoryReason]
    HISTORY_REASON_BAD_ID: _ClassVar[HistoryReason]
    HISTORY_REASON_FIELD_TOO_LARGE: _ClassVar[HistoryReason]

class HistoryEncoding(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    HISTORY_ENCODING_UNSPECIFIED: _ClassVar[HistoryEncoding]
    HISTORY_ENCODING_ZSTD: _ClassVar[HistoryEncoding]
HISTORY_REASON_UNSPECIFIED: HistoryReason
HISTORY_REASON_SECRET_FOUND: HistoryReason
HISTORY_REASON_WITHHELD: HistoryReason
HISTORY_REASON_DIGEST_MISMATCH: HistoryReason
HISTORY_REASON_PART_TOO_LARGE: HistoryReason
HISTORY_REASON_BAD_REFERENCE: HistoryReason
HISTORY_REASON_FORGOTTEN: HistoryReason
HISTORY_REASON_PAST_END: HistoryReason
HISTORY_REASON_BAD_ID: HistoryReason
HISTORY_REASON_FIELD_TOO_LARGE: HistoryReason
HISTORY_ENCODING_UNSPECIFIED: HistoryEncoding
HISTORY_ENCODING_ZSTD: HistoryEncoding

class HistorySession(_message.Message):
    __slots__ = ("id", "program", "title", "project", "first_event_at", "last_event_at", "events")
    ID_FIELD_NUMBER: _ClassVar[int]
    PROGRAM_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    FIRST_EVENT_AT_FIELD_NUMBER: _ClassVar[int]
    LAST_EVENT_AT_FIELD_NUMBER: _ClassVar[int]
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    id: str
    program: str
    title: str
    project: str
    first_event_at: _timestamp_pb2.Timestamp
    last_event_at: _timestamp_pb2.Timestamp
    events: int
    def __init__(self, id: _Optional[str] = ..., program: _Optional[str] = ..., title: _Optional[str] = ..., project: _Optional[str] = ..., first_event_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_event_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., events: _Optional[int] = ...) -> None: ...

class HistoryEvent(_message.Message):
    __slots__ = ("id", "session_id", "happened", "position", "program", "model", "thread", "parent", "project", "kind", "who", "whom", "tool", "file", "command", "text", "error", "call", "ref", "source", "bytes", "tokens_in", "tokens_out", "tokens_cached", "cost_micros", "duration_ms", "parts", "withheld_slots", "withheld_reasons", "held_back", "version")
    ID_FIELD_NUMBER: _ClassVar[int]
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    HAPPENED_FIELD_NUMBER: _ClassVar[int]
    POSITION_FIELD_NUMBER: _ClassVar[int]
    PROGRAM_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    THREAD_FIELD_NUMBER: _ClassVar[int]
    PARENT_FIELD_NUMBER: _ClassVar[int]
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    WHO_FIELD_NUMBER: _ClassVar[int]
    WHOM_FIELD_NUMBER: _ClassVar[int]
    TOOL_FIELD_NUMBER: _ClassVar[int]
    FILE_FIELD_NUMBER: _ClassVar[int]
    COMMAND_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    CALL_FIELD_NUMBER: _ClassVar[int]
    REF_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    TOKENS_IN_FIELD_NUMBER: _ClassVar[int]
    TOKENS_OUT_FIELD_NUMBER: _ClassVar[int]
    TOKENS_CACHED_FIELD_NUMBER: _ClassVar[int]
    COST_MICROS_FIELD_NUMBER: _ClassVar[int]
    DURATION_MS_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    WITHHELD_SLOTS_FIELD_NUMBER: _ClassVar[int]
    WITHHELD_REASONS_FIELD_NUMBER: _ClassVar[int]
    HELD_BACK_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    id: str
    session_id: str
    happened: _timestamp_pb2.Timestamp
    position: int
    program: str
    model: str
    thread: str
    parent: str
    project: str
    kind: str
    who: str
    whom: str
    tool: str
    file: str
    command: str
    text: str
    error: str
    call: str
    ref: str
    source: str
    bytes: int
    tokens_in: int
    tokens_out: int
    tokens_cached: int
    cost_micros: int
    duration_ms: int
    parts: _containers.RepeatedScalarFieldContainer[bytes]
    withheld_slots: _containers.RepeatedScalarFieldContainer[int]
    withheld_reasons: _containers.RepeatedScalarFieldContainer[HistoryReason]
    held_back: HistoryReason
    version: int
    def __init__(self, id: _Optional[str] = ..., session_id: _Optional[str] = ..., happened: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., position: _Optional[int] = ..., program: _Optional[str] = ..., model: _Optional[str] = ..., thread: _Optional[str] = ..., parent: _Optional[str] = ..., project: _Optional[str] = ..., kind: _Optional[str] = ..., who: _Optional[str] = ..., whom: _Optional[str] = ..., tool: _Optional[str] = ..., file: _Optional[str] = ..., command: _Optional[str] = ..., text: _Optional[str] = ..., error: _Optional[str] = ..., call: _Optional[str] = ..., ref: _Optional[str] = ..., source: _Optional[str] = ..., bytes: _Optional[int] = ..., tokens_in: _Optional[int] = ..., tokens_out: _Optional[int] = ..., tokens_cached: _Optional[int] = ..., cost_micros: _Optional[int] = ..., duration_ms: _Optional[int] = ..., parts: _Optional[_Iterable[bytes]] = ..., withheld_slots: _Optional[_Iterable[int]] = ..., withheld_reasons: _Optional[_Iterable[_Union[HistoryReason, str]]] = ..., held_back: _Optional[_Union[HistoryReason, str]] = ..., version: _Optional[int] = ...) -> None: ...

class HistoryPart(_message.Message):
    __slots__ = ("digest", "data")
    DIGEST_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    digest: bytes
    data: bytes
    def __init__(self, digest: _Optional[bytes] = ..., data: _Optional[bytes] = ...) -> None: ...

class HistoryRejection(_message.Message):
    __slots__ = ("event_id", "digest", "reason")
    EVENT_ID_FIELD_NUMBER: _ClassVar[int]
    DIGEST_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    event_id: str
    digest: bytes
    reason: HistoryReason
    def __init__(self, event_id: _Optional[str] = ..., digest: _Optional[bytes] = ..., reason: _Optional[_Union[HistoryReason, str]] = ...) -> None: ...

class GetHistoryStatusRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetHistoryStatusResponse(_message.Message):
    __slots__ = ("enabled", "keep_days", "max_bytes", "used_bytes", "percent_full", "kept_from", "sessions", "events", "parts", "size_removed_events", "size_removed_bytes", "size_removed_at", "age_removed_events", "age_removed_bytes", "held_back", "store_full", "max_batch_bytes", "max_batch_events", "max_batch_parts", "max_part_bytes", "max_has_digests")
    ENABLED_FIELD_NUMBER: _ClassVar[int]
    KEEP_DAYS_FIELD_NUMBER: _ClassVar[int]
    MAX_BYTES_FIELD_NUMBER: _ClassVar[int]
    USED_BYTES_FIELD_NUMBER: _ClassVar[int]
    PERCENT_FULL_FIELD_NUMBER: _ClassVar[int]
    KEPT_FROM_FIELD_NUMBER: _ClassVar[int]
    SESSIONS_FIELD_NUMBER: _ClassVar[int]
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    SIZE_REMOVED_EVENTS_FIELD_NUMBER: _ClassVar[int]
    SIZE_REMOVED_BYTES_FIELD_NUMBER: _ClassVar[int]
    SIZE_REMOVED_AT_FIELD_NUMBER: _ClassVar[int]
    AGE_REMOVED_EVENTS_FIELD_NUMBER: _ClassVar[int]
    AGE_REMOVED_BYTES_FIELD_NUMBER: _ClassVar[int]
    HELD_BACK_FIELD_NUMBER: _ClassVar[int]
    STORE_FULL_FIELD_NUMBER: _ClassVar[int]
    MAX_BATCH_BYTES_FIELD_NUMBER: _ClassVar[int]
    MAX_BATCH_EVENTS_FIELD_NUMBER: _ClassVar[int]
    MAX_BATCH_PARTS_FIELD_NUMBER: _ClassVar[int]
    MAX_PART_BYTES_FIELD_NUMBER: _ClassVar[int]
    MAX_HAS_DIGESTS_FIELD_NUMBER: _ClassVar[int]
    enabled: bool
    keep_days: int
    max_bytes: int
    used_bytes: int
    percent_full: int
    kept_from: _timestamp_pb2.Timestamp
    sessions: int
    events: int
    parts: int
    size_removed_events: int
    size_removed_bytes: int
    size_removed_at: _timestamp_pb2.Timestamp
    age_removed_events: int
    age_removed_bytes: int
    held_back: int
    store_full: bool
    max_batch_bytes: int
    max_batch_events: int
    max_batch_parts: int
    max_part_bytes: int
    max_has_digests: int
    def __init__(self, enabled: _Optional[bool] = ..., keep_days: _Optional[int] = ..., max_bytes: _Optional[int] = ..., used_bytes: _Optional[int] = ..., percent_full: _Optional[int] = ..., kept_from: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., sessions: _Optional[int] = ..., events: _Optional[int] = ..., parts: _Optional[int] = ..., size_removed_events: _Optional[int] = ..., size_removed_bytes: _Optional[int] = ..., size_removed_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., age_removed_events: _Optional[int] = ..., age_removed_bytes: _Optional[int] = ..., held_back: _Optional[int] = ..., store_full: _Optional[bool] = ..., max_batch_bytes: _Optional[int] = ..., max_batch_events: _Optional[int] = ..., max_batch_parts: _Optional[int] = ..., max_part_bytes: _Optional[int] = ..., max_has_digests: _Optional[int] = ...) -> None: ...

class HasHistoryPartsRequest(_message.Message):
    __slots__ = ("digests",)
    DIGESTS_FIELD_NUMBER: _ClassVar[int]
    digests: _containers.RepeatedScalarFieldContainer[bytes]
    def __init__(self, digests: _Optional[_Iterable[bytes]] = ...) -> None: ...

class HasHistoryPartsResponse(_message.Message):
    __slots__ = ("missing",)
    MISSING_FIELD_NUMBER: _ClassVar[int]
    missing: _containers.RepeatedScalarFieldContainer[bytes]
    def __init__(self, missing: _Optional[_Iterable[bytes]] = ...) -> None: ...

class PutHistoryBatchRequest(_message.Message):
    __slots__ = ("sessions", "parts", "events")
    SESSIONS_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    sessions: _containers.RepeatedCompositeFieldContainer[HistorySession]
    parts: _containers.RepeatedCompositeFieldContainer[HistoryPart]
    events: _containers.RepeatedCompositeFieldContainer[HistoryEvent]
    def __init__(self, sessions: _Optional[_Iterable[_Union[HistorySession, _Mapping]]] = ..., parts: _Optional[_Iterable[_Union[HistoryPart, _Mapping]]] = ..., events: _Optional[_Iterable[_Union[HistoryEvent, _Mapping]]] = ...) -> None: ...

class PutHistoryBatchResponse(_message.Message):
    __slots__ = ("kept_events", "known_events", "kept_parts", "known_parts", "rejected")
    KEPT_EVENTS_FIELD_NUMBER: _ClassVar[int]
    KNOWN_EVENTS_FIELD_NUMBER: _ClassVar[int]
    KEPT_PARTS_FIELD_NUMBER: _ClassVar[int]
    KNOWN_PARTS_FIELD_NUMBER: _ClassVar[int]
    REJECTED_FIELD_NUMBER: _ClassVar[int]
    kept_events: int
    known_events: int
    kept_parts: int
    known_parts: int
    rejected: _containers.RepeatedCompositeFieldContainer[HistoryRejection]
    def __init__(self, kept_events: _Optional[int] = ..., known_events: _Optional[int] = ..., kept_parts: _Optional[int] = ..., known_parts: _Optional[int] = ..., rejected: _Optional[_Iterable[_Union[HistoryRejection, _Mapping]]] = ...) -> None: ...

class ListHistorySessionsRequest(_message.Message):
    __slots__ = ("page_size", "page_token", "program")
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    PROGRAM_FIELD_NUMBER: _ClassVar[int]
    page_size: int
    page_token: str
    program: str
    def __init__(self, page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., program: _Optional[str] = ...) -> None: ...

class ListHistorySessionsResponse(_message.Message):
    __slots__ = ("sessions", "next_page_token", "total_size")
    SESSIONS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    sessions: _containers.RepeatedCompositeFieldContainer[HistorySession]
    next_page_token: str
    total_size: int
    def __init__(self, sessions: _Optional[_Iterable[_Union[HistorySession, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class ListHistoryEventsRequest(_message.Message):
    __slots__ = ("session_id", "page_size", "page_token", "kinds", "newest_first")
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    KINDS_FIELD_NUMBER: _ClassVar[int]
    NEWEST_FIRST_FIELD_NUMBER: _ClassVar[int]
    session_id: str
    page_size: int
    page_token: str
    kinds: _containers.RepeatedScalarFieldContainer[str]
    newest_first: bool
    def __init__(self, session_id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., kinds: _Optional[_Iterable[str]] = ..., newest_first: _Optional[bool] = ...) -> None: ...

class ListHistoryEventsResponse(_message.Message):
    __slots__ = ("events", "next_page_token")
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    events: _containers.RepeatedCompositeFieldContainer[HistoryEvent]
    next_page_token: str
    def __init__(self, events: _Optional[_Iterable[_Union[HistoryEvent, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class GetHistoryPartRequest(_message.Message):
    __slots__ = ("digest_hex", "encoding")
    DIGEST_HEX_FIELD_NUMBER: _ClassVar[int]
    ENCODING_FIELD_NUMBER: _ClassVar[int]
    digest_hex: str
    encoding: HistoryEncoding
    def __init__(self, digest_hex: _Optional[str] = ..., encoding: _Optional[_Union[HistoryEncoding, str]] = ...) -> None: ...

class GetHistoryPartResponse(_message.Message):
    __slots__ = ("data", "encoding", "raw_bytes")
    DATA_FIELD_NUMBER: _ClassVar[int]
    ENCODING_FIELD_NUMBER: _ClassVar[int]
    RAW_BYTES_FIELD_NUMBER: _ClassVar[int]
    data: bytes
    encoding: HistoryEncoding
    raw_bytes: int
    def __init__(self, data: _Optional[bytes] = ..., encoding: _Optional[_Union[HistoryEncoding, str]] = ..., raw_bytes: _Optional[int] = ...) -> None: ...

class GetHistoryPartsRequest(_message.Message):
    __slots__ = ("digests", "encoding")
    DIGESTS_FIELD_NUMBER: _ClassVar[int]
    ENCODING_FIELD_NUMBER: _ClassVar[int]
    digests: _containers.RepeatedScalarFieldContainer[bytes]
    encoding: HistoryEncoding
    def __init__(self, digests: _Optional[_Iterable[bytes]] = ..., encoding: _Optional[_Union[HistoryEncoding, str]] = ...) -> None: ...

class HistoryPartData(_message.Message):
    __slots__ = ("digest", "data", "raw_bytes")
    DIGEST_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    RAW_BYTES_FIELD_NUMBER: _ClassVar[int]
    digest: bytes
    data: bytes
    raw_bytes: int
    def __init__(self, digest: _Optional[bytes] = ..., data: _Optional[bytes] = ..., raw_bytes: _Optional[int] = ...) -> None: ...

class GetHistoryPartsResponse(_message.Message):
    __slots__ = ("parts", "encoding", "rest")
    PARTS_FIELD_NUMBER: _ClassVar[int]
    ENCODING_FIELD_NUMBER: _ClassVar[int]
    REST_FIELD_NUMBER: _ClassVar[int]
    parts: _containers.RepeatedCompositeFieldContainer[HistoryPartData]
    encoding: HistoryEncoding
    rest: _containers.RepeatedScalarFieldContainer[bytes]
    def __init__(self, parts: _Optional[_Iterable[_Union[HistoryPartData, _Mapping]]] = ..., encoding: _Optional[_Union[HistoryEncoding, str]] = ..., rest: _Optional[_Iterable[bytes]] = ...) -> None: ...

class ForgetHistoryRequest(_message.Message):
    __slots__ = ("session_id", "everything", "confirm")
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    EVERYTHING_FIELD_NUMBER: _ClassVar[int]
    CONFIRM_FIELD_NUMBER: _ClassVar[int]
    session_id: str
    everything: bool
    confirm: str
    def __init__(self, session_id: _Optional[str] = ..., everything: _Optional[bool] = ..., confirm: _Optional[str] = ...) -> None: ...

class ForgetHistoryResponse(_message.Message):
    __slots__ = ("removed_events", "removed_parts", "removed_bytes", "rewritten")
    REMOVED_EVENTS_FIELD_NUMBER: _ClassVar[int]
    REMOVED_PARTS_FIELD_NUMBER: _ClassVar[int]
    REMOVED_BYTES_FIELD_NUMBER: _ClassVar[int]
    REWRITTEN_FIELD_NUMBER: _ClassVar[int]
    removed_events: int
    removed_parts: int
    removed_bytes: int
    rewritten: bool
    def __init__(self, removed_events: _Optional[int] = ..., removed_parts: _Optional[int] = ..., removed_bytes: _Optional[int] = ..., rewritten: _Optional[bool] = ...) -> None: ...
