from ahto.options.v1 import options_pb2 as _options_pb2
from google.api import annotations_pb2 as _annotations_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class ListSettingsRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListSettingsResponse(_message.Message):
    __slots__ = ("settings", "writable", "read_only_reason", "saved_file", "restart_needed", "can_restart", "restart_blocked_reason")
    SETTINGS_FIELD_NUMBER: _ClassVar[int]
    WRITABLE_FIELD_NUMBER: _ClassVar[int]
    READ_ONLY_REASON_FIELD_NUMBER: _ClassVar[int]
    SAVED_FILE_FIELD_NUMBER: _ClassVar[int]
    RESTART_NEEDED_FIELD_NUMBER: _ClassVar[int]
    CAN_RESTART_FIELD_NUMBER: _ClassVar[int]
    RESTART_BLOCKED_REASON_FIELD_NUMBER: _ClassVar[int]
    settings: _containers.RepeatedCompositeFieldContainer[Setting]
    writable: bool
    read_only_reason: str
    saved_file: str
    restart_needed: bool
    can_restart: bool
    restart_blocked_reason: str
    def __init__(self, settings: _Optional[_Iterable[_Union[Setting, _Mapping]]] = ..., writable: _Optional[bool] = ..., read_only_reason: _Optional[str] = ..., saved_file: _Optional[str] = ..., restart_needed: _Optional[bool] = ..., can_restart: _Optional[bool] = ..., restart_blocked_reason: _Optional[str] = ...) -> None: ...

class Setting(_message.Message):
    __slots__ = ("key", "value", "next_value", "default_value", "source", "source_file", "env", "apply", "editable", "locked_reason", "secret", "pending", "kind")
    KEY_FIELD_NUMBER: _ClassVar[int]
    VALUE_FIELD_NUMBER: _ClassVar[int]
    NEXT_VALUE_FIELD_NUMBER: _ClassVar[int]
    DEFAULT_VALUE_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FILE_FIELD_NUMBER: _ClassVar[int]
    ENV_FIELD_NUMBER: _ClassVar[int]
    APPLY_FIELD_NUMBER: _ClassVar[int]
    EDITABLE_FIELD_NUMBER: _ClassVar[int]
    LOCKED_REASON_FIELD_NUMBER: _ClassVar[int]
    SECRET_FIELD_NUMBER: _ClassVar[int]
    PENDING_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    key: str
    value: str
    next_value: str
    default_value: str
    source: str
    source_file: str
    env: str
    apply: str
    editable: bool
    locked_reason: str
    secret: bool
    pending: bool
    kind: str
    def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ..., next_value: _Optional[str] = ..., default_value: _Optional[str] = ..., source: _Optional[str] = ..., source_file: _Optional[str] = ..., env: _Optional[str] = ..., apply: _Optional[str] = ..., editable: _Optional[bool] = ..., locked_reason: _Optional[str] = ..., secret: _Optional[bool] = ..., pending: _Optional[bool] = ..., kind: _Optional[str] = ...) -> None: ...

class UpdateSettingsRequest(_message.Message):
    __slots__ = ("values", "unset")
    class ValuesEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    VALUES_FIELD_NUMBER: _ClassVar[int]
    UNSET_FIELD_NUMBER: _ClassVar[int]
    values: _containers.ScalarMap[str, str]
    unset: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, values: _Optional[_Mapping[str, str]] = ..., unset: _Optional[_Iterable[str]] = ...) -> None: ...

class UpdateSettingsResponse(_message.Message):
    __slots__ = ("settings", "applied", "restart")
    SETTINGS_FIELD_NUMBER: _ClassVar[int]
    APPLIED_FIELD_NUMBER: _ClassVar[int]
    RESTART_FIELD_NUMBER: _ClassVar[int]
    settings: ListSettingsResponse
    applied: _containers.RepeatedScalarFieldContainer[str]
    restart: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, settings: _Optional[_Union[ListSettingsResponse, _Mapping]] = ..., applied: _Optional[_Iterable[str]] = ..., restart: _Optional[_Iterable[str]] = ...) -> None: ...

class RestartGatewayRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class RestartGatewayResponse(_message.Message):
    __slots__ = ("restarting", "supervisor")
    RESTARTING_FIELD_NUMBER: _ClassVar[int]
    SUPERVISOR_FIELD_NUMBER: _ClassVar[int]
    restarting: bool
    supervisor: str
    def __init__(self, restarting: _Optional[bool] = ..., supervisor: _Optional[str] = ...) -> None: ...
