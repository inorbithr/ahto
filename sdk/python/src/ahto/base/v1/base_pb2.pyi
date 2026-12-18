from ahto.options.v1 import options_pb2 as _options_pb2
from ahto.identity.v1 import identity_pb2 as _identity_pb2
from google.api import annotations_pb2 as _annotations_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class PingRequest(_message.Message):
    __slots__ = ("message",)
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    message: str
    def __init__(self, message: _Optional[str] = ...) -> None: ...

class PingResponse(_message.Message):
    __slots__ = ("message", "time")
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    message: str
    time: str
    def __init__(self, message: _Optional[str] = ..., time: _Optional[str] = ...) -> None: ...

class GetInfoRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetInfoResponse(_message.Message):
    __slots__ = ("version", "environment", "go_version", "os", "arch", "started_at", "commit", "build_time", "listen", "allow_remote", "tls", "surfaces", "public", "local", "denied_rpcs", "parsed_languages", "restarts_recent", "last_unclean_stop", "grants", "builds", "spill_cap_hits", "spill_cap_hits_last_hour", "writes_need_token", "keeps_request_record", "channel", "installed_by", "build_origin", "signer", "api_level", "capabilities", "node_credential_id")
    VERSION_FIELD_NUMBER: _ClassVar[int]
    ENVIRONMENT_FIELD_NUMBER: _ClassVar[int]
    GO_VERSION_FIELD_NUMBER: _ClassVar[int]
    OS_FIELD_NUMBER: _ClassVar[int]
    ARCH_FIELD_NUMBER: _ClassVar[int]
    STARTED_AT_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    BUILD_TIME_FIELD_NUMBER: _ClassVar[int]
    LISTEN_FIELD_NUMBER: _ClassVar[int]
    ALLOW_REMOTE_FIELD_NUMBER: _ClassVar[int]
    TLS_FIELD_NUMBER: _ClassVar[int]
    SURFACES_FIELD_NUMBER: _ClassVar[int]
    PUBLIC_FIELD_NUMBER: _ClassVar[int]
    LOCAL_FIELD_NUMBER: _ClassVar[int]
    DENIED_RPCS_FIELD_NUMBER: _ClassVar[int]
    PARSED_LANGUAGES_FIELD_NUMBER: _ClassVar[int]
    RESTARTS_RECENT_FIELD_NUMBER: _ClassVar[int]
    LAST_UNCLEAN_STOP_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    BUILDS_FIELD_NUMBER: _ClassVar[int]
    SPILL_CAP_HITS_FIELD_NUMBER: _ClassVar[int]
    SPILL_CAP_HITS_LAST_HOUR_FIELD_NUMBER: _ClassVar[int]
    WRITES_NEED_TOKEN_FIELD_NUMBER: _ClassVar[int]
    KEEPS_REQUEST_RECORD_FIELD_NUMBER: _ClassVar[int]
    CHANNEL_FIELD_NUMBER: _ClassVar[int]
    INSTALLED_BY_FIELD_NUMBER: _ClassVar[int]
    BUILD_ORIGIN_FIELD_NUMBER: _ClassVar[int]
    SIGNER_FIELD_NUMBER: _ClassVar[int]
    API_LEVEL_FIELD_NUMBER: _ClassVar[int]
    CAPABILITIES_FIELD_NUMBER: _ClassVar[int]
    NODE_CREDENTIAL_ID_FIELD_NUMBER: _ClassVar[int]
    version: str
    environment: str
    go_version: str
    os: str
    arch: str
    started_at: str
    commit: str
    build_time: str
    listen: str
    allow_remote: bool
    tls: bool
    surfaces: _containers.RepeatedCompositeFieldContainer[Surface]
    public: bool
    local: bool
    denied_rpcs: _containers.RepeatedScalarFieldContainer[str]
    parsed_languages: _containers.RepeatedCompositeFieldContainer[ParsedLanguage]
    restarts_recent: int
    last_unclean_stop: str
    grants: _containers.RepeatedScalarFieldContainer[str]
    builds: _containers.RepeatedCompositeFieldContainer[BuildHealth]
    spill_cap_hits: int
    spill_cap_hits_last_hour: int
    writes_need_token: bool
    keeps_request_record: bool
    channel: str
    installed_by: str
    build_origin: str
    signer: str
    api_level: int
    capabilities: _containers.RepeatedScalarFieldContainer[str]
    node_credential_id: str
    def __init__(self, version: _Optional[str] = ..., environment: _Optional[str] = ..., go_version: _Optional[str] = ..., os: _Optional[str] = ..., arch: _Optional[str] = ..., started_at: _Optional[str] = ..., commit: _Optional[str] = ..., build_time: _Optional[str] = ..., listen: _Optional[str] = ..., allow_remote: _Optional[bool] = ..., tls: _Optional[bool] = ..., surfaces: _Optional[_Iterable[_Union[Surface, _Mapping]]] = ..., public: _Optional[bool] = ..., local: _Optional[bool] = ..., denied_rpcs: _Optional[_Iterable[str]] = ..., parsed_languages: _Optional[_Iterable[_Union[ParsedLanguage, _Mapping]]] = ..., restarts_recent: _Optional[int] = ..., last_unclean_stop: _Optional[str] = ..., grants: _Optional[_Iterable[str]] = ..., builds: _Optional[_Iterable[_Union[BuildHealth, _Mapping]]] = ..., spill_cap_hits: _Optional[int] = ..., spill_cap_hits_last_hour: _Optional[int] = ..., writes_need_token: _Optional[bool] = ..., keeps_request_record: _Optional[bool] = ..., channel: _Optional[str] = ..., installed_by: _Optional[str] = ..., build_origin: _Optional[str] = ..., signer: _Optional[str] = ..., api_level: _Optional[int] = ..., capabilities: _Optional[_Iterable[str]] = ..., node_credential_id: _Optional[str] = ...) -> None: ...

class BuildHealth(_message.Message):
    __slots__ = ("kind", "name", "failures_since_start", "consecutive_failures", "last_ok", "last_failure", "last_outcome")
    KIND_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    FAILURES_SINCE_START_FIELD_NUMBER: _ClassVar[int]
    CONSECUTIVE_FAILURES_FIELD_NUMBER: _ClassVar[int]
    LAST_OK_FIELD_NUMBER: _ClassVar[int]
    LAST_FAILURE_FIELD_NUMBER: _ClassVar[int]
    LAST_OUTCOME_FIELD_NUMBER: _ClassVar[int]
    kind: str
    name: str
    failures_since_start: int
    consecutive_failures: int
    last_ok: str
    last_failure: str
    last_outcome: str
    def __init__(self, kind: _Optional[str] = ..., name: _Optional[str] = ..., failures_since_start: _Optional[int] = ..., consecutive_failures: _Optional[int] = ..., last_ok: _Optional[str] = ..., last_failure: _Optional[str] = ..., last_outcome: _Optional[str] = ...) -> None: ...

class ParsedLanguage(_message.Message):
    __slots__ = ("name", "parser", "extensions")
    NAME_FIELD_NUMBER: _ClassVar[int]
    PARSER_FIELD_NUMBER: _ClassVar[int]
    EXTENSIONS_FIELD_NUMBER: _ClassVar[int]
    name: str
    parser: str
    extensions: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, name: _Optional[str] = ..., parser: _Optional[str] = ..., extensions: _Optional[_Iterable[str]] = ...) -> None: ...

class Surface(_message.Message):
    __slots__ = ("name", "path")
    NAME_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    name: str
    path: str
    def __init__(self, name: _Optional[str] = ..., path: _Optional[str] = ...) -> None: ...

class GetSandboxRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetSandboxResponse(_message.Message):
    __slots__ = ("os", "arch", "kernel", "probed_at", "items")
    OS_FIELD_NUMBER: _ClassVar[int]
    ARCH_FIELD_NUMBER: _ClassVar[int]
    KERNEL_FIELD_NUMBER: _ClassVar[int]
    PROBED_AT_FIELD_NUMBER: _ClassVar[int]
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    os: str
    arch: str
    kernel: str
    probed_at: str
    items: _containers.RepeatedCompositeFieldContainer[SandboxItem]
    def __init__(self, os: _Optional[str] = ..., arch: _Optional[str] = ..., kernel: _Optional[str] = ..., probed_at: _Optional[str] = ..., items: _Optional[_Iterable[_Union[SandboxItem, _Mapping]]] = ...) -> None: ...

class SandboxItem(_message.Message):
    __slots__ = ("name", "status", "value", "reason")
    NAME_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    VALUE_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    name: str
    status: str
    value: str
    reason: str
    def __init__(self, name: _Optional[str] = ..., status: _Optional[str] = ..., value: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class ListServicesRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListServicesResponse(_message.Message):
    __slots__ = ("backends",)
    BACKENDS_FIELD_NUMBER: _ClassVar[int]
    backends: _containers.RepeatedCompositeFieldContainer[Backend]
    def __init__(self, backends: _Optional[_Iterable[_Union[Backend, _Mapping]]] = ...) -> None: ...

class Backend(_message.Message):
    __slots__ = ("name", "address", "services", "ready", "error")
    NAME_FIELD_NUMBER: _ClassVar[int]
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    SERVICES_FIELD_NUMBER: _ClassVar[int]
    READY_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    name: str
    address: str
    services: _containers.RepeatedScalarFieldContainer[str]
    ready: bool
    error: str
    def __init__(self, name: _Optional[str] = ..., address: _Optional[str] = ..., services: _Optional[_Iterable[str]] = ..., ready: _Optional[bool] = ..., error: _Optional[str] = ...) -> None: ...

class WatchRequest(_message.Message):
    __slots__ = ("count", "interval_ms")
    COUNT_FIELD_NUMBER: _ClassVar[int]
    INTERVAL_MS_FIELD_NUMBER: _ClassVar[int]
    count: int
    interval_ms: int
    def __init__(self, count: _Optional[int] = ..., interval_ms: _Optional[int] = ...) -> None: ...

class WatchResponse(_message.Message):
    __slots__ = ("sequence", "time")
    SEQUENCE_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    sequence: int
    time: str
    def __init__(self, sequence: _Optional[int] = ..., time: _Optional[str] = ...) -> None: ...

class WatchStatusRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class WatchStatusResponse(_message.Message):
    __slots__ = ("info", "backends", "authority")
    INFO_FIELD_NUMBER: _ClassVar[int]
    BACKENDS_FIELD_NUMBER: _ClassVar[int]
    AUTHORITY_FIELD_NUMBER: _ClassVar[int]
    info: GetInfoResponse
    backends: _containers.RepeatedCompositeFieldContainer[Backend]
    authority: _identity_pb2.GetAuthorityStatusResponse
    def __init__(self, info: _Optional[_Union[GetInfoResponse, _Mapping]] = ..., backends: _Optional[_Iterable[_Union[Backend, _Mapping]]] = ..., authority: _Optional[_Union[_identity_pb2.GetAuthorityStatusResponse, _Mapping]] = ...) -> None: ...

class CheckUpdateRequest(_message.Message):
    __slots__ = ("refresh",)
    REFRESH_FIELD_NUMBER: _ClassVar[int]
    refresh: bool
    def __init__(self, refresh: _Optional[bool] = ...) -> None: ...

class CheckUpdateResponse(_message.Message):
    __slots__ = ("current", "latest", "latest_time", "update_available", "known", "install", "checked_time", "error")
    CURRENT_FIELD_NUMBER: _ClassVar[int]
    LATEST_FIELD_NUMBER: _ClassVar[int]
    LATEST_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_AVAILABLE_FIELD_NUMBER: _ClassVar[int]
    KNOWN_FIELD_NUMBER: _ClassVar[int]
    INSTALL_FIELD_NUMBER: _ClassVar[int]
    CHECKED_TIME_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    current: str
    latest: str
    latest_time: str
    update_available: bool
    known: bool
    install: str
    checked_time: str
    error: str
    def __init__(self, current: _Optional[str] = ..., latest: _Optional[str] = ..., latest_time: _Optional[str] = ..., update_available: _Optional[bool] = ..., known: _Optional[bool] = ..., install: _Optional[str] = ..., checked_time: _Optional[str] = ..., error: _Optional[str] = ...) -> None: ...
