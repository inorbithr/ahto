from google.protobuf import descriptor_pb2 as _descriptor_pb2
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from typing import ClassVar as _ClassVar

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
    NEED_NETWORK_READ: _ClassVar[Need]
    NEED_PHONE_LINK: _ClassVar[Need]
NEED_UNSPECIFIED: Need
NEED_PUBLIC: Need
NEED_SESSION: Need
NEED_READ: Need
NEED_TASKS_WRITE: Need
NEED_SOURCE_WRITE: Need
NEED_RUNS_DISPATCH: Need
NEED_ADMIN: Need
NEED_NETWORK_READ: Need
NEED_PHONE_LINK: Need
NEEDS_FIELD_NUMBER: _ClassVar[int]
needs: _descriptor.FieldDescriptor
LONG_LIVED_FIELD_NUMBER: _ClassVar[int]
long_lived: _descriptor.FieldDescriptor
