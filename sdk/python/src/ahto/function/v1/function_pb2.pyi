from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class Trigger(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    TRIGGER_UNSPECIFIED: _ClassVar[Trigger]
    TRIGGER_COMMIT: _ClassVar[Trigger]
    TRIGGER_BLOB: _ClassVar[Trigger]
    TRIGGER_SNAPSHOT: _ClassVar[Trigger]
    TRIGGER_VIEW: _ClassVar[Trigger]
    TRIGGER_CALL: _ClassVar[Trigger]

class ColumnType(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    COLUMN_TYPE_UNSPECIFIED: _ClassVar[ColumnType]
    COLUMN_TYPE_VARCHAR: _ClassVar[ColumnType]
    COLUMN_TYPE_INT32: _ClassVar[ColumnType]
    COLUMN_TYPE_INT64: _ClassVar[ColumnType]
    COLUMN_TYPE_FLOAT64: _ClassVar[ColumnType]
    COLUMN_TYPE_BOOLEAN: _ClassVar[ColumnType]
    COLUMN_TYPE_BLOB: _ClassVar[ColumnType]
    COLUMN_TYPE_UINT64: _ClassVar[ColumnType]
TRIGGER_UNSPECIFIED: Trigger
TRIGGER_COMMIT: Trigger
TRIGGER_BLOB: Trigger
TRIGGER_SNAPSHOT: Trigger
TRIGGER_VIEW: Trigger
TRIGGER_CALL: Trigger
COLUMN_TYPE_UNSPECIFIED: ColumnType
COLUMN_TYPE_VARCHAR: ColumnType
COLUMN_TYPE_INT32: ColumnType
COLUMN_TYPE_INT64: ColumnType
COLUMN_TYPE_FLOAT64: ColumnType
COLUMN_TYPE_BOOLEAN: ColumnType
COLUMN_TYPE_BLOB: ColumnType
COLUMN_TYPE_UINT64: ColumnType

class RunRequest(_message.Message):
    __slots__ = ("function", "version", "trigger", "repository", "commit_oid", "input", "args", "rows")
    class ArgsEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    FUNCTION_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    TRIGGER_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_FIELD_NUMBER: _ClassVar[int]
    COMMIT_OID_FIELD_NUMBER: _ClassVar[int]
    INPUT_FIELD_NUMBER: _ClassVar[int]
    ARGS_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    function: str
    version: str
    trigger: Trigger
    repository: str
    commit_oid: str
    input: bytes
    args: _containers.ScalarMap[str, str]
    rows: Batch
    def __init__(self, function: _Optional[str] = ..., version: _Optional[str] = ..., trigger: _Optional[_Union[Trigger, str]] = ..., repository: _Optional[str] = ..., commit_oid: _Optional[str] = ..., input: _Optional[bytes] = ..., args: _Optional[_Mapping[str, str]] = ..., rows: _Optional[_Union[Batch, _Mapping]] = ...) -> None: ...

class RunResponse(_message.Message):
    __slots__ = ("output", "logs", "error", "rows", "cached")
    OUTPUT_FIELD_NUMBER: _ClassVar[int]
    LOGS_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    CACHED_FIELD_NUMBER: _ClassVar[int]
    output: bytes
    logs: _containers.RepeatedScalarFieldContainer[str]
    error: Error
    rows: Batch
    cached: bool
    def __init__(self, output: _Optional[bytes] = ..., logs: _Optional[_Iterable[str]] = ..., error: _Optional[_Union[Error, _Mapping]] = ..., rows: _Optional[_Union[Batch, _Mapping]] = ..., cached: _Optional[bool] = ...) -> None: ...

class Error(_message.Message):
    __slots__ = ("code", "message", "input_id")
    CODE_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    INPUT_ID_FIELD_NUMBER: _ClassVar[int]
    code: str
    message: str
    input_id: str
    def __init__(self, code: _Optional[str] = ..., message: _Optional[str] = ..., input_id: _Optional[str] = ...) -> None: ...

class Batch(_message.Message):
    __slots__ = ("rows", "columns")
    ROWS_FIELD_NUMBER: _ClassVar[int]
    COLUMNS_FIELD_NUMBER: _ClassVar[int]
    rows: int
    columns: _containers.RepeatedCompositeFieldContainer[Column]
    def __init__(self, rows: _Optional[int] = ..., columns: _Optional[_Iterable[_Union[Column, _Mapping]]] = ...) -> None: ...

class Column(_message.Message):
    __slots__ = ("name", "type", "strings", "ints", "floats", "bools", "blobs", "nulls", "uints")
    NAME_FIELD_NUMBER: _ClassVar[int]
    TYPE_FIELD_NUMBER: _ClassVar[int]
    STRINGS_FIELD_NUMBER: _ClassVar[int]
    INTS_FIELD_NUMBER: _ClassVar[int]
    FLOATS_FIELD_NUMBER: _ClassVar[int]
    BOOLS_FIELD_NUMBER: _ClassVar[int]
    BLOBS_FIELD_NUMBER: _ClassVar[int]
    NULLS_FIELD_NUMBER: _ClassVar[int]
    UINTS_FIELD_NUMBER: _ClassVar[int]
    name: str
    type: ColumnType
    strings: _containers.RepeatedScalarFieldContainer[str]
    ints: _containers.RepeatedScalarFieldContainer[int]
    floats: _containers.RepeatedScalarFieldContainer[float]
    bools: _containers.RepeatedScalarFieldContainer[bool]
    blobs: _containers.RepeatedScalarFieldContainer[bytes]
    nulls: _containers.RepeatedScalarFieldContainer[bool]
    uints: _containers.RepeatedScalarFieldContainer[int]
    def __init__(self, name: _Optional[str] = ..., type: _Optional[_Union[ColumnType, str]] = ..., strings: _Optional[_Iterable[str]] = ..., ints: _Optional[_Iterable[int]] = ..., floats: _Optional[_Iterable[float]] = ..., bools: _Optional[_Iterable[bool]] = ..., blobs: _Optional[_Iterable[bytes]] = ..., nulls: _Optional[_Iterable[bool]] = ..., uints: _Optional[_Iterable[int]] = ...) -> None: ...

class ReadBlobRequest(_message.Message):
    __slots__ = ("blob_oid",)
    BLOB_OID_FIELD_NUMBER: _ClassVar[int]
    blob_oid: str
    def __init__(self, blob_oid: _Optional[str] = ...) -> None: ...

class ReadBlobResponse(_message.Message):
    __slots__ = ("data", "error")
    DATA_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    data: bytes
    error: Error
    def __init__(self, data: _Optional[bytes] = ..., error: _Optional[_Union[Error, _Mapping]] = ...) -> None: ...

class QueryRequest(_message.Message):
    __slots__ = ("sql", "row_limit")
    SQL_FIELD_NUMBER: _ClassVar[int]
    ROW_LIMIT_FIELD_NUMBER: _ClassVar[int]
    sql: str
    row_limit: int
    def __init__(self, sql: _Optional[str] = ..., row_limit: _Optional[int] = ...) -> None: ...

class QueryResponse(_message.Message):
    __slots__ = ("rows", "error")
    ROWS_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    rows: Batch
    error: Error
    def __init__(self, rows: _Optional[_Union[Batch, _Mapping]] = ..., error: _Optional[_Union[Error, _Mapping]] = ...) -> None: ...
