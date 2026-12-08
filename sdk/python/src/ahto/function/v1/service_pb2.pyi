import datetime

from ahto.options.v1 import options_pb2 as _options_pb2
from ahto.function.v1 import function_pb2 as _function_pb2
from google.api import annotations_pb2 as _annotations_pb2
from google.api import field_behavior_pb2 as _field_behavior_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class FunctionInfo(_message.Message):
    __slots__ = ("name", "version", "trigger", "input_columns", "match_languages", "match_paths", "match_max_bytes", "output_table", "output_columns", "grants", "memory_bytes", "deadline_ms", "batch_rows", "module_bytes", "added_at", "inputs", "kind", "category", "tags", "title", "description", "params")
    NAME_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    TRIGGER_FIELD_NUMBER: _ClassVar[int]
    INPUT_COLUMNS_FIELD_NUMBER: _ClassVar[int]
    MATCH_LANGUAGES_FIELD_NUMBER: _ClassVar[int]
    MATCH_PATHS_FIELD_NUMBER: _ClassVar[int]
    MATCH_MAX_BYTES_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_TABLE_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_COLUMNS_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    MEMORY_BYTES_FIELD_NUMBER: _ClassVar[int]
    DEADLINE_MS_FIELD_NUMBER: _ClassVar[int]
    BATCH_ROWS_FIELD_NUMBER: _ClassVar[int]
    MODULE_BYTES_FIELD_NUMBER: _ClassVar[int]
    ADDED_AT_FIELD_NUMBER: _ClassVar[int]
    INPUTS_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    CATEGORY_FIELD_NUMBER: _ClassVar[int]
    TAGS_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    PARAMS_FIELD_NUMBER: _ClassVar[int]
    name: str
    version: str
    trigger: _function_pb2.Trigger
    input_columns: _containers.RepeatedScalarFieldContainer[str]
    match_languages: _containers.RepeatedScalarFieldContainer[str]
    match_paths: _containers.RepeatedScalarFieldContainer[str]
    match_max_bytes: int
    output_table: str
    output_columns: _containers.RepeatedCompositeFieldContainer[OutputColumn]
    grants: _containers.RepeatedScalarFieldContainer[str]
    memory_bytes: int
    deadline_ms: int
    batch_rows: int
    module_bytes: int
    added_at: _timestamp_pb2.Timestamp
    inputs: _containers.RepeatedCompositeFieldContainer[OutputColumn]
    kind: str
    category: str
    tags: _containers.RepeatedScalarFieldContainer[str]
    title: str
    description: str
    params: _containers.RepeatedCompositeFieldContainer[Param]
    def __init__(self, name: _Optional[str] = ..., version: _Optional[str] = ..., trigger: _Optional[_Union[_function_pb2.Trigger, str]] = ..., input_columns: _Optional[_Iterable[str]] = ..., match_languages: _Optional[_Iterable[str]] = ..., match_paths: _Optional[_Iterable[str]] = ..., match_max_bytes: _Optional[int] = ..., output_table: _Optional[str] = ..., output_columns: _Optional[_Iterable[_Union[OutputColumn, _Mapping]]] = ..., grants: _Optional[_Iterable[str]] = ..., memory_bytes: _Optional[int] = ..., deadline_ms: _Optional[int] = ..., batch_rows: _Optional[int] = ..., module_bytes: _Optional[int] = ..., added_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., inputs: _Optional[_Iterable[_Union[OutputColumn, _Mapping]]] = ..., kind: _Optional[str] = ..., category: _Optional[str] = ..., tags: _Optional[_Iterable[str]] = ..., title: _Optional[str] = ..., description: _Optional[str] = ..., params: _Optional[_Iterable[_Union[Param, _Mapping]]] = ...) -> None: ...

class Param(_message.Message):
    __slots__ = ("name", "type", "description", "default", "required", "choices")
    NAME_FIELD_NUMBER: _ClassVar[int]
    TYPE_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    DEFAULT_FIELD_NUMBER: _ClassVar[int]
    REQUIRED_FIELD_NUMBER: _ClassVar[int]
    CHOICES_FIELD_NUMBER: _ClassVar[int]
    name: str
    type: str
    description: str
    default: str
    required: bool
    choices: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, name: _Optional[str] = ..., type: _Optional[str] = ..., description: _Optional[str] = ..., default: _Optional[str] = ..., required: _Optional[bool] = ..., choices: _Optional[_Iterable[str]] = ...) -> None: ...

class OutputColumn(_message.Message):
    __slots__ = ("name", "type", "description")
    NAME_FIELD_NUMBER: _ClassVar[int]
    TYPE_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    name: str
    type: _function_pb2.ColumnType
    description: str
    def __init__(self, name: _Optional[str] = ..., type: _Optional[_Union[_function_pb2.ColumnType, str]] = ..., description: _Optional[str] = ...) -> None: ...

class ListRequest(_message.Message):
    __slots__ = ("query", "category", "kind", "tag")
    QUERY_FIELD_NUMBER: _ClassVar[int]
    CATEGORY_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    TAG_FIELD_NUMBER: _ClassVar[int]
    query: str
    category: str
    kind: str
    tag: str
    def __init__(self, query: _Optional[str] = ..., category: _Optional[str] = ..., kind: _Optional[str] = ..., tag: _Optional[str] = ...) -> None: ...

class ListResponse(_message.Message):
    __slots__ = ("functions", "facets")
    FUNCTIONS_FIELD_NUMBER: _ClassVar[int]
    FACETS_FIELD_NUMBER: _ClassVar[int]
    functions: _containers.RepeatedCompositeFieldContainer[FunctionInfo]
    facets: _containers.RepeatedCompositeFieldContainer[Facet]
    def __init__(self, functions: _Optional[_Iterable[_Union[FunctionInfo, _Mapping]]] = ..., facets: _Optional[_Iterable[_Union[Facet, _Mapping]]] = ...) -> None: ...

class Facet(_message.Message):
    __slots__ = ("field", "value", "count")
    FIELD_FIELD_NUMBER: _ClassVar[int]
    VALUE_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    field: str
    value: str
    count: int
    def __init__(self, field: _Optional[str] = ..., value: _Optional[str] = ..., count: _Optional[int] = ...) -> None: ...

class GetRequest(_message.Message):
    __slots__ = ("name",)
    NAME_FIELD_NUMBER: _ClassVar[int]
    name: str
    def __init__(self, name: _Optional[str] = ...) -> None: ...

class GetResponse(_message.Message):
    __slots__ = ("function",)
    FUNCTION_FIELD_NUMBER: _ClassVar[int]
    function: FunctionInfo
    def __init__(self, function: _Optional[_Union[FunctionInfo, _Mapping]] = ...) -> None: ...

class Upload(_message.Message):
    __slots__ = ("manifest", "module")
    MANIFEST_FIELD_NUMBER: _ClassVar[int]
    MODULE_FIELD_NUMBER: _ClassVar[int]
    manifest: bytes
    module: bytes
    def __init__(self, manifest: _Optional[bytes] = ..., module: _Optional[bytes] = ...) -> None: ...

class Fetch(_message.Message):
    __slots__ = ("manifest", "module_url", "module_sha256")
    MANIFEST_FIELD_NUMBER: _ClassVar[int]
    MODULE_URL_FIELD_NUMBER: _ClassVar[int]
    MODULE_SHA256_FIELD_NUMBER: _ClassVar[int]
    manifest: bytes
    module_url: str
    module_sha256: str
    def __init__(self, manifest: _Optional[bytes] = ..., module_url: _Optional[str] = ..., module_sha256: _Optional[str] = ...) -> None: ...

class AddRequest(_message.Message):
    __slots__ = ("folder", "upload", "fetch", "replace")
    FOLDER_FIELD_NUMBER: _ClassVar[int]
    UPLOAD_FIELD_NUMBER: _ClassVar[int]
    FETCH_FIELD_NUMBER: _ClassVar[int]
    REPLACE_FIELD_NUMBER: _ClassVar[int]
    folder: str
    upload: Upload
    fetch: Fetch
    replace: bool
    def __init__(self, folder: _Optional[str] = ..., upload: _Optional[_Union[Upload, _Mapping]] = ..., fetch: _Optional[_Union[Fetch, _Mapping]] = ..., replace: _Optional[bool] = ...) -> None: ...

class AddResponse(_message.Message):
    __slots__ = ("function", "replaced")
    FUNCTION_FIELD_NUMBER: _ClassVar[int]
    REPLACED_FIELD_NUMBER: _ClassVar[int]
    function: FunctionInfo
    replaced: bool
    def __init__(self, function: _Optional[_Union[FunctionInfo, _Mapping]] = ..., replaced: _Optional[bool] = ...) -> None: ...

class RemoveRequest(_message.Message):
    __slots__ = ("name",)
    NAME_FIELD_NUMBER: _ClassVar[int]
    name: str
    def __init__(self, name: _Optional[str] = ...) -> None: ...

class RemoveResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class CallRequest(_message.Message):
    __slots__ = ("name", "repository", "commit_oid", "args", "rows", "input", "repositories")
    class ArgsEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    NAME_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_FIELD_NUMBER: _ClassVar[int]
    COMMIT_OID_FIELD_NUMBER: _ClassVar[int]
    ARGS_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    INPUT_FIELD_NUMBER: _ClassVar[int]
    REPOSITORIES_FIELD_NUMBER: _ClassVar[int]
    name: str
    repository: str
    commit_oid: str
    args: _containers.ScalarMap[str, str]
    rows: _function_pb2.Batch
    input: bytes
    repositories: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, name: _Optional[str] = ..., repository: _Optional[str] = ..., commit_oid: _Optional[str] = ..., args: _Optional[_Mapping[str, str]] = ..., rows: _Optional[_Union[_function_pb2.Batch, _Mapping]] = ..., input: _Optional[bytes] = ..., repositories: _Optional[_Iterable[str]] = ...) -> None: ...

class TestRequest(_message.Message):
    __slots__ = ("folder", "upload", "fetch", "repository", "commit_oid", "args", "rows", "input")
    class ArgsEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    FOLDER_FIELD_NUMBER: _ClassVar[int]
    UPLOAD_FIELD_NUMBER: _ClassVar[int]
    FETCH_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_FIELD_NUMBER: _ClassVar[int]
    COMMIT_OID_FIELD_NUMBER: _ClassVar[int]
    ARGS_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    INPUT_FIELD_NUMBER: _ClassVar[int]
    folder: str
    upload: Upload
    fetch: Fetch
    repository: str
    commit_oid: str
    args: _containers.ScalarMap[str, str]
    rows: _function_pb2.Batch
    input: bytes
    def __init__(self, folder: _Optional[str] = ..., upload: _Optional[_Union[Upload, _Mapping]] = ..., fetch: _Optional[_Union[Fetch, _Mapping]] = ..., repository: _Optional[str] = ..., commit_oid: _Optional[str] = ..., args: _Optional[_Mapping[str, str]] = ..., rows: _Optional[_Union[_function_pb2.Batch, _Mapping]] = ..., input: _Optional[bytes] = ...) -> None: ...

class CallResponse(_message.Message):
    __slots__ = ("rows", "logs", "error", "cached", "run")
    ROWS_FIELD_NUMBER: _ClassVar[int]
    LOGS_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    CACHED_FIELD_NUMBER: _ClassVar[int]
    RUN_FIELD_NUMBER: _ClassVar[int]
    rows: _function_pb2.Batch
    logs: _containers.RepeatedScalarFieldContainer[str]
    error: _function_pb2.Error
    cached: bool
    run: FunctionRun
    def __init__(self, rows: _Optional[_Union[_function_pb2.Batch, _Mapping]] = ..., logs: _Optional[_Iterable[str]] = ..., error: _Optional[_Union[_function_pb2.Error, _Mapping]] = ..., cached: _Optional[bool] = ..., run: _Optional[_Union[FunctionRun, _Mapping]] = ...) -> None: ...

class TestResponse(_message.Message):
    __slots__ = ("rows", "logs", "error", "cached", "run")
    ROWS_FIELD_NUMBER: _ClassVar[int]
    LOGS_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    CACHED_FIELD_NUMBER: _ClassVar[int]
    RUN_FIELD_NUMBER: _ClassVar[int]
    rows: _function_pb2.Batch
    logs: _containers.RepeatedScalarFieldContainer[str]
    error: _function_pb2.Error
    cached: bool
    run: FunctionRun
    def __init__(self, rows: _Optional[_Union[_function_pb2.Batch, _Mapping]] = ..., logs: _Optional[_Iterable[str]] = ..., error: _Optional[_Union[_function_pb2.Error, _Mapping]] = ..., cached: _Optional[bool] = ..., run: _Optional[_Union[FunctionRun, _Mapping]] = ...) -> None: ...

class FunctionRun(_message.Message):
    __slots__ = ("id", "function", "version", "status", "error", "logs", "rows_in", "rows_out", "cached", "started_at", "duration_ms", "repository")
    ID_FIELD_NUMBER: _ClassVar[int]
    FUNCTION_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    LOGS_FIELD_NUMBER: _ClassVar[int]
    ROWS_IN_FIELD_NUMBER: _ClassVar[int]
    ROWS_OUT_FIELD_NUMBER: _ClassVar[int]
    CACHED_FIELD_NUMBER: _ClassVar[int]
    STARTED_AT_FIELD_NUMBER: _ClassVar[int]
    DURATION_MS_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_FIELD_NUMBER: _ClassVar[int]
    id: str
    function: str
    version: str
    status: str
    error: _function_pb2.Error
    logs: _containers.RepeatedScalarFieldContainer[str]
    rows_in: int
    rows_out: int
    cached: bool
    started_at: _timestamp_pb2.Timestamp
    duration_ms: int
    repository: str
    def __init__(self, id: _Optional[str] = ..., function: _Optional[str] = ..., version: _Optional[str] = ..., status: _Optional[str] = ..., error: _Optional[_Union[_function_pb2.Error, _Mapping]] = ..., logs: _Optional[_Iterable[str]] = ..., rows_in: _Optional[int] = ..., rows_out: _Optional[int] = ..., cached: _Optional[bool] = ..., started_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., duration_ms: _Optional[int] = ..., repository: _Optional[str] = ...) -> None: ...

class ListRunsRequest(_message.Message):
    __slots__ = ("name",)
    NAME_FIELD_NUMBER: _ClassVar[int]
    name: str
    def __init__(self, name: _Optional[str] = ...) -> None: ...

class ListRunsResponse(_message.Message):
    __slots__ = ("runs",)
    RUNS_FIELD_NUMBER: _ClassVar[int]
    runs: _containers.RepeatedCompositeFieldContainer[FunctionRun]
    def __init__(self, runs: _Optional[_Iterable[_Union[FunctionRun, _Mapping]]] = ...) -> None: ...

class WatchRunsRequest(_message.Message):
    __slots__ = ("name",)
    NAME_FIELD_NUMBER: _ClassVar[int]
    name: str
    def __init__(self, name: _Optional[str] = ...) -> None: ...

class WatchRunsResponse(_message.Message):
    __slots__ = ("reset", "runs")
    RESET_FIELD_NUMBER: _ClassVar[int]
    RUNS_FIELD_NUMBER: _ClassVar[int]
    reset: bool
    runs: _containers.RepeatedCompositeFieldContainer[FunctionRun]
    def __init__(self, reset: _Optional[bool] = ..., runs: _Optional[_Iterable[_Union[FunctionRun, _Mapping]]] = ...) -> None: ...

class GetRunRequest(_message.Message):
    __slots__ = ("name", "id")
    NAME_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    name: str
    id: str
    def __init__(self, name: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class GetRunResponse(_message.Message):
    __slots__ = ("run",)
    RUN_FIELD_NUMBER: _ClassVar[int]
    run: FunctionRun
    def __init__(self, run: _Optional[_Union[FunctionRun, _Mapping]] = ...) -> None: ...
