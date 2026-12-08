from google.protobuf import descriptor_pb2 as _descriptor_pb2
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from typing import ClassVar as _ClassVar, Optional as _Optional

DESCRIPTOR: _descriptor.FileDescriptor

class Need(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    NEED_UNSPECIFIED: _ClassVar[Need]
    NEED_PUBLIC: _ClassVar[Need]
    NEED_SESSION: _ClassVar[Need]
    NEED_READ: _ClassVar[Need]
    NEED_TASKS_WRITE: _ClassVar[Need]
    NEED_SOURCE_WRITE: _ClassVar[Need]
    NEED_RUNS_DISPATCH: _ClassVar[Need]
    NEED_ADMIN: _ClassVar[Need]
NEED_UNSPECIFIED: Need
NEED_PUBLIC: Need
NEED_SESSION: Need
NEED_READ: Need
NEED_TASKS_WRITE: Need
NEED_SOURCE_WRITE: Need
NEED_RUNS_DISPATCH: Need
NEED_ADMIN: Need
TOOL_FIELD_NUMBER: _ClassVar[int]
tool: _descriptor.FieldDescriptor
NEEDS_FIELD_NUMBER: _ClassVar[int]
needs: _descriptor.FieldDescriptor

class ToolHints(_message.Message):
    __slots__ = ("read_only", "destructive", "idempotent", "secret")
    READ_ONLY_FIELD_NUMBER: _ClassVar[int]
    DESTRUCTIVE_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENT_FIELD_NUMBER: _ClassVar[int]
    SECRET_FIELD_NUMBER: _ClassVar[int]
    read_only: bool
    destructive: bool
    idempotent: bool
    secret: bool
    def __init__(self, read_only: _Optional[bool] = ..., destructive: _Optional[bool] = ..., idempotent: _Optional[bool] = ..., secret: _Optional[bool] = ...) -> None: ...
