from ahto.options.v1 import options_pb2 as _options_pb2
from google.api import annotations_pb2 as _annotations_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class MadeBy(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    MADE_BY_UNSPECIFIED: _ClassVar[MadeBy]
    MADE_BY_VIEW: _ClassVar[MadeBy]
    MADE_BY_MERMAID: _ClassVar[MadeBy]
    MADE_BY_TEXT: _ClassVar[MadeBy]
MADE_BY_UNSPECIFIED: MadeBy
MADE_BY_VIEW: MadeBy
MADE_BY_MERMAID: MadeBy
MADE_BY_TEXT: MadeBy

class MakeRequest(_message.Message):
    __slots__ = ("source", "max_bytes")
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    FOR_FIELD_NUMBER: _ClassVar[int]
    MAX_BYTES_FIELD_NUMBER: _ClassVar[int]
    source: str
    max_bytes: int
    def __init__(self, source: _Optional[str] = ..., max_bytes: _Optional[int] = ..., **kwargs) -> None: ...

class Refusal(_message.Message):
    __slots__ = ("code", "path", "message")
    CODE_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    code: str
    path: str
    message: str
    def __init__(self, code: _Optional[str] = ..., path: _Optional[str] = ..., message: _Optional[str] = ...) -> None: ...

class MakeResponse(_message.Message):
    __slots__ = ("picture", "text", "made_by", "reason", "refusals")
    PICTURE_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    MADE_BY_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    REFUSALS_FIELD_NUMBER: _ClassVar[int]
    picture: bytes
    text: str
    made_by: MadeBy
    reason: str
    refusals: _containers.RepeatedCompositeFieldContainer[Refusal]
    def __init__(self, picture: _Optional[bytes] = ..., text: _Optional[str] = ..., made_by: _Optional[_Union[MadeBy, str]] = ..., reason: _Optional[str] = ..., refusals: _Optional[_Iterable[_Union[Refusal, _Mapping]]] = ...) -> None: ...

class CheckRequest(_message.Message):
    __slots__ = ("picture",)
    PICTURE_FIELD_NUMBER: _ClassVar[int]
    picture: bytes
    def __init__(self, picture: _Optional[bytes] = ...) -> None: ...

class CheckResponse(_message.Message):
    __slots__ = ("ok", "refusals")
    OK_FIELD_NUMBER: _ClassVar[int]
    REFUSALS_FIELD_NUMBER: _ClassVar[int]
    ok: bool
    refusals: _containers.RepeatedCompositeFieldContainer[Refusal]
    def __init__(self, ok: _Optional[bool] = ..., refusals: _Optional[_Iterable[_Union[Refusal, _Mapping]]] = ...) -> None: ...
