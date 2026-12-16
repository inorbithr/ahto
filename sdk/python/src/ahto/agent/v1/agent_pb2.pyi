import datetime

from ahto.options.v1 import options_pb2 as _options_pb2
from google.api import annotations_pb2 as _annotations_pb2
from google.api import field_behavior_pb2 as _field_behavior_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class Agent(_message.Message):
    __slots__ = ("name", "kind", "auth", "model", "sandbox", "enabled", "ready", "reason", "version")
    NAME_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    AUTH_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    SANDBOX_FIELD_NUMBER: _ClassVar[int]
    ENABLED_FIELD_NUMBER: _ClassVar[int]
    READY_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    name: str
    kind: str
    auth: str
    model: str
    sandbox: str
    enabled: bool
    ready: bool
    reason: str
    version: str
    def __init__(self, name: _Optional[str] = ..., kind: _Optional[str] = ..., auth: _Optional[str] = ..., model: _Optional[str] = ..., sandbox: _Optional[str] = ..., enabled: _Optional[bool] = ..., ready: _Optional[bool] = ..., reason: _Optional[str] = ..., version: _Optional[str] = ...) -> None: ...

class TestMCPServerRequest(_message.Message):
    __slots__ = ("name",)
    NAME_FIELD_NUMBER: _ClassVar[int]
    name: str
    def __init__(self, name: _Optional[str] = ...) -> None: ...

class TestMCPServerResponse(_message.Message):
    __slots__ = ("ok", "tool_count", "error", "tools")
    OK_FIELD_NUMBER: _ClassVar[int]
    TOOL_COUNT_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    TOOLS_FIELD_NUMBER: _ClassVar[int]
    ok: bool
    tool_count: int
    error: str
    tools: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, ok: _Optional[bool] = ..., tool_count: _Optional[int] = ..., error: _Optional[str] = ..., tools: _Optional[_Iterable[str]] = ...) -> None: ...

class ListAgentsRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListAgentsResponse(_message.Message):
    __slots__ = ("agents", "default_agent")
    AGENTS_FIELD_NUMBER: _ClassVar[int]
    DEFAULT_AGENT_FIELD_NUMBER: _ClassVar[int]
    agents: _containers.RepeatedCompositeFieldContainer[Agent]
    default_agent: str
    def __init__(self, agents: _Optional[_Iterable[_Union[Agent, _Mapping]]] = ..., default_agent: _Optional[str] = ...) -> None: ...

class RunRequest(_message.Message):
    __slots__ = ("name", "prompt", "model", "system", "dir", "max_turns", "on", "provider", "repo_url", "commit", "egress_hosts", "edit_paths", "mcp", "keep_running", "task_id", "parent_run_id", "harness", "host")
    NAME_FIELD_NUMBER: _ClassVar[int]
    PROMPT_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    SYSTEM_FIELD_NUMBER: _ClassVar[int]
    DIR_FIELD_NUMBER: _ClassVar[int]
    MAX_TURNS_FIELD_NUMBER: _ClassVar[int]
    ON_FIELD_NUMBER: _ClassVar[int]
    PROVIDER_FIELD_NUMBER: _ClassVar[int]
    REPO_URL_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    EGRESS_HOSTS_FIELD_NUMBER: _ClassVar[int]
    EDIT_PATHS_FIELD_NUMBER: _ClassVar[int]
    MCP_FIELD_NUMBER: _ClassVar[int]
    KEEP_RUNNING_FIELD_NUMBER: _ClassVar[int]
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    PARENT_RUN_ID_FIELD_NUMBER: _ClassVar[int]
    HARNESS_FIELD_NUMBER: _ClassVar[int]
    HOST_FIELD_NUMBER: _ClassVar[int]
    name: str
    prompt: str
    model: str
    system: str
    dir: str
    max_turns: int
    on: str
    provider: str
    repo_url: str
    commit: str
    egress_hosts: _containers.RepeatedScalarFieldContainer[str]
    edit_paths: _containers.RepeatedScalarFieldContainer[str]
    mcp: bool
    keep_running: bool
    task_id: str
    parent_run_id: str
    harness: str
    host: str
    def __init__(self, name: _Optional[str] = ..., prompt: _Optional[str] = ..., model: _Optional[str] = ..., system: _Optional[str] = ..., dir: _Optional[str] = ..., max_turns: _Optional[int] = ..., on: _Optional[str] = ..., provider: _Optional[str] = ..., repo_url: _Optional[str] = ..., commit: _Optional[str] = ..., egress_hosts: _Optional[_Iterable[str]] = ..., edit_paths: _Optional[_Iterable[str]] = ..., mcp: _Optional[bool] = ..., keep_running: _Optional[bool] = ..., task_id: _Optional[str] = ..., parent_run_id: _Optional[str] = ..., harness: _Optional[str] = ..., host: _Optional[str] = ...) -> None: ...

class RunResponse(_message.Message):
    __slots__ = ("event", "run_id", "seq")
    EVENT_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    event: Event
    run_id: str
    seq: int
    def __init__(self, event: _Optional[_Union[Event, _Mapping]] = ..., run_id: _Optional[str] = ..., seq: _Optional[int] = ...) -> None: ...

class WatchRunResponse(_message.Message):
    __slots__ = ("event", "run_id", "seq")
    EVENT_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    event: Event
    run_id: str
    seq: int
    def __init__(self, event: _Optional[_Union[Event, _Mapping]] = ..., run_id: _Optional[str] = ..., seq: _Optional[int] = ...) -> None: ...

class WatchRunRequest(_message.Message):
    __slots__ = ("id", "after_seq")
    ID_FIELD_NUMBER: _ClassVar[int]
    AFTER_SEQ_FIELD_NUMBER: _ClassVar[int]
    id: str
    after_seq: int
    def __init__(self, id: _Optional[str] = ..., after_seq: _Optional[int] = ...) -> None: ...

class AskRequest(_message.Message):
    __slots__ = ("name", "prompt", "model", "system", "dir", "max_turns", "on", "provider", "repo_url", "commit", "egress_hosts", "edit_paths", "mcp", "task_id", "parent_run_id", "harness", "host")
    NAME_FIELD_NUMBER: _ClassVar[int]
    PROMPT_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    SYSTEM_FIELD_NUMBER: _ClassVar[int]
    DIR_FIELD_NUMBER: _ClassVar[int]
    MAX_TURNS_FIELD_NUMBER: _ClassVar[int]
    ON_FIELD_NUMBER: _ClassVar[int]
    PROVIDER_FIELD_NUMBER: _ClassVar[int]
    REPO_URL_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    EGRESS_HOSTS_FIELD_NUMBER: _ClassVar[int]
    EDIT_PATHS_FIELD_NUMBER: _ClassVar[int]
    MCP_FIELD_NUMBER: _ClassVar[int]
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    PARENT_RUN_ID_FIELD_NUMBER: _ClassVar[int]
    HARNESS_FIELD_NUMBER: _ClassVar[int]
    HOST_FIELD_NUMBER: _ClassVar[int]
    name: str
    prompt: str
    model: str
    system: str
    dir: str
    max_turns: int
    on: str
    provider: str
    repo_url: str
    commit: str
    egress_hosts: _containers.RepeatedScalarFieldContainer[str]
    edit_paths: _containers.RepeatedScalarFieldContainer[str]
    mcp: bool
    task_id: str
    parent_run_id: str
    harness: str
    host: str
    def __init__(self, name: _Optional[str] = ..., prompt: _Optional[str] = ..., model: _Optional[str] = ..., system: _Optional[str] = ..., dir: _Optional[str] = ..., max_turns: _Optional[int] = ..., on: _Optional[str] = ..., provider: _Optional[str] = ..., repo_url: _Optional[str] = ..., commit: _Optional[str] = ..., egress_hosts: _Optional[_Iterable[str]] = ..., edit_paths: _Optional[_Iterable[str]] = ..., mcp: _Optional[bool] = ..., task_id: _Optional[str] = ..., parent_run_id: _Optional[str] = ..., harness: _Optional[str] = ..., host: _Optional[str] = ...) -> None: ...

class AskResponse(_message.Message):
    __slots__ = ("text", "usage", "events", "run_id")
    TEXT_FIELD_NUMBER: _ClassVar[int]
    USAGE_FIELD_NUMBER: _ClassVar[int]
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    text: str
    usage: Usage
    events: _containers.RepeatedCompositeFieldContainer[Event]
    run_id: str
    def __init__(self, text: _Optional[str] = ..., usage: _Optional[_Union[Usage, _Mapping]] = ..., events: _Optional[_Iterable[_Union[Event, _Mapping]]] = ..., run_id: _Optional[str] = ...) -> None: ...

class Event(_message.Message):
    __slots__ = ("kind", "text", "tool", "usage", "time", "exit_code", "patch", "state", "truncated", "full_bytes")
    KIND_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    TOOL_FIELD_NUMBER: _ClassVar[int]
    USAGE_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    EXIT_CODE_FIELD_NUMBER: _ClassVar[int]
    PATCH_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    FULL_BYTES_FIELD_NUMBER: _ClassVar[int]
    kind: str
    text: str
    tool: ToolCall
    usage: Usage
    time: _timestamp_pb2.Timestamp
    exit_code: int
    patch: Patch
    state: State
    truncated: bool
    full_bytes: int
    def __init__(self, kind: _Optional[str] = ..., text: _Optional[str] = ..., tool: _Optional[_Union[ToolCall, _Mapping]] = ..., usage: _Optional[_Union[Usage, _Mapping]] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., exit_code: _Optional[int] = ..., patch: _Optional[_Union[Patch, _Mapping]] = ..., state: _Optional[_Union[State, _Mapping]] = ..., truncated: _Optional[bool] = ..., full_bytes: _Optional[int] = ...) -> None: ...

class State(_message.Message):
    __slots__ = ("state", "phase", "peer", "model", "peer_run_id")
    STATE_FIELD_NUMBER: _ClassVar[int]
    PHASE_FIELD_NUMBER: _ClassVar[int]
    PEER_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    PEER_RUN_ID_FIELD_NUMBER: _ClassVar[int]
    state: str
    phase: str
    peer: str
    model: str
    peer_run_id: str
    def __init__(self, state: _Optional[str] = ..., phase: _Optional[str] = ..., peer: _Optional[str] = ..., model: _Optional[str] = ..., peer_run_id: _Optional[str] = ...) -> None: ...

class Patch(_message.Message):
    __slots__ = ("files", "commands", "hosts", "base_commit", "diff_sha256", "diff", "truncated", "refused_hosts", "lists_cut", "partial")
    FILES_FIELD_NUMBER: _ClassVar[int]
    COMMANDS_FIELD_NUMBER: _ClassVar[int]
    HOSTS_FIELD_NUMBER: _ClassVar[int]
    BASE_COMMIT_FIELD_NUMBER: _ClassVar[int]
    DIFF_SHA256_FIELD_NUMBER: _ClassVar[int]
    DIFF_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    REFUSED_HOSTS_FIELD_NUMBER: _ClassVar[int]
    LISTS_CUT_FIELD_NUMBER: _ClassVar[int]
    PARTIAL_FIELD_NUMBER: _ClassVar[int]
    files: _containers.RepeatedScalarFieldContainer[str]
    commands: _containers.RepeatedScalarFieldContainer[str]
    hosts: _containers.RepeatedScalarFieldContainer[str]
    base_commit: str
    diff_sha256: str
    diff: bytes
    truncated: bool
    refused_hosts: _containers.RepeatedScalarFieldContainer[str]
    lists_cut: bool
    partial: bool
    def __init__(self, files: _Optional[_Iterable[str]] = ..., commands: _Optional[_Iterable[str]] = ..., hosts: _Optional[_Iterable[str]] = ..., base_commit: _Optional[str] = ..., diff_sha256: _Optional[str] = ..., diff: _Optional[bytes] = ..., truncated: _Optional[bool] = ..., refused_hosts: _Optional[_Iterable[str]] = ..., lists_cut: _Optional[bool] = ..., partial: _Optional[bool] = ...) -> None: ...

class CancelRunRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class CancelRunResponse(_message.Message):
    __slots__ = ("run", "stopping")
    RUN_FIELD_NUMBER: _ClassVar[int]
    STOPPING_FIELD_NUMBER: _ClassVar[int]
    run: Run
    stopping: bool
    def __init__(self, run: _Optional[_Union[Run, _Mapping]] = ..., stopping: _Optional[bool] = ...) -> None: ...

class CancelDispatchRequest(_message.Message):
    __slots__ = ("run_id", "caller_run_id")
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    CALLER_RUN_ID_FIELD_NUMBER: _ClassVar[int]
    run_id: str
    caller_run_id: str
    def __init__(self, run_id: _Optional[str] = ..., caller_run_id: _Optional[str] = ...) -> None: ...

class CancelDispatchResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class DispatchRequest(_message.Message):
    __slots__ = ("run", "lease_until", "caller_run_id", "job")
    RUN_FIELD_NUMBER: _ClassVar[int]
    LEASE_UNTIL_FIELD_NUMBER: _ClassVar[int]
    CALLER_RUN_ID_FIELD_NUMBER: _ClassVar[int]
    JOB_FIELD_NUMBER: _ClassVar[int]
    run: RunRequest
    lease_until: _timestamp_pb2.Timestamp
    caller_run_id: str
    job: str
    def __init__(self, run: _Optional[_Union[RunRequest, _Mapping]] = ..., lease_until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., caller_run_id: _Optional[str] = ..., job: _Optional[str] = ...) -> None: ...

class DispatchResponse(_message.Message):
    __slots__ = ("accepted", "run_id", "peer", "event", "model")
    ACCEPTED_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    PEER_FIELD_NUMBER: _ClassVar[int]
    EVENT_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    accepted: bool
    run_id: str
    peer: str
    event: Event
    model: str
    def __init__(self, accepted: _Optional[bool] = ..., run_id: _Optional[str] = ..., peer: _Optional[str] = ..., event: _Optional[_Union[Event, _Mapping]] = ..., model: _Optional[str] = ...) -> None: ...

class ToolCall(_message.Message):
    __slots__ = ("id", "name", "input_json", "output", "is_error")
    ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    INPUT_JSON_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_FIELD_NUMBER: _ClassVar[int]
    IS_ERROR_FIELD_NUMBER: _ClassVar[int]
    id: str
    name: str
    input_json: str
    output: str
    is_error: bool
    def __init__(self, id: _Optional[str] = ..., name: _Optional[str] = ..., input_json: _Optional[str] = ..., output: _Optional[str] = ..., is_error: _Optional[bool] = ...) -> None: ...

class Usage(_message.Message):
    __slots__ = ("input_tokens", "output_tokens", "cached_tokens", "cost_usd", "turns", "final", "cost_known")
    INPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
    CACHED_TOKENS_FIELD_NUMBER: _ClassVar[int]
    COST_USD_FIELD_NUMBER: _ClassVar[int]
    TURNS_FIELD_NUMBER: _ClassVar[int]
    FINAL_FIELD_NUMBER: _ClassVar[int]
    COST_KNOWN_FIELD_NUMBER: _ClassVar[int]
    input_tokens: int
    output_tokens: int
    cached_tokens: int
    cost_usd: float
    turns: int
    final: bool
    cost_known: bool
    def __init__(self, input_tokens: _Optional[int] = ..., output_tokens: _Optional[int] = ..., cached_tokens: _Optional[int] = ..., cost_usd: _Optional[float] = ..., turns: _Optional[int] = ..., final: _Optional[bool] = ..., cost_known: _Optional[bool] = ...) -> None: ...

class Run(_message.Message):
    __slots__ = ("id", "agent", "peer", "state", "created_at", "queued_at", "assigned_at", "started_at", "ended_at", "lease_until", "exit_code", "error", "seq", "task_id", "base_commit", "model", "input_tokens", "output_tokens", "cached_tokens", "cost_usd", "turns", "tool_calls", "failed_tool_calls", "kept_until", "answer", "answer_truncated", "answer_bytes", "patch_diff", "patch_diff_dropped", "cost_known", "parent_run_id", "harness", "host", "waiting_on")
    ID_FIELD_NUMBER: _ClassVar[int]
    AGENT_FIELD_NUMBER: _ClassVar[int]
    PEER_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    QUEUED_AT_FIELD_NUMBER: _ClassVar[int]
    ASSIGNED_AT_FIELD_NUMBER: _ClassVar[int]
    STARTED_AT_FIELD_NUMBER: _ClassVar[int]
    ENDED_AT_FIELD_NUMBER: _ClassVar[int]
    LEASE_UNTIL_FIELD_NUMBER: _ClassVar[int]
    EXIT_CODE_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    BASE_COMMIT_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    INPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
    CACHED_TOKENS_FIELD_NUMBER: _ClassVar[int]
    COST_USD_FIELD_NUMBER: _ClassVar[int]
    TURNS_FIELD_NUMBER: _ClassVar[int]
    TOOL_CALLS_FIELD_NUMBER: _ClassVar[int]
    FAILED_TOOL_CALLS_FIELD_NUMBER: _ClassVar[int]
    KEPT_UNTIL_FIELD_NUMBER: _ClassVar[int]
    ANSWER_FIELD_NUMBER: _ClassVar[int]
    ANSWER_TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    ANSWER_BYTES_FIELD_NUMBER: _ClassVar[int]
    PATCH_DIFF_FIELD_NUMBER: _ClassVar[int]
    PATCH_DIFF_DROPPED_FIELD_NUMBER: _ClassVar[int]
    COST_KNOWN_FIELD_NUMBER: _ClassVar[int]
    PARENT_RUN_ID_FIELD_NUMBER: _ClassVar[int]
    HARNESS_FIELD_NUMBER: _ClassVar[int]
    HOST_FIELD_NUMBER: _ClassVar[int]
    WAITING_ON_FIELD_NUMBER: _ClassVar[int]
    id: str
    agent: str
    peer: str
    state: str
    created_at: _timestamp_pb2.Timestamp
    queued_at: _timestamp_pb2.Timestamp
    assigned_at: _timestamp_pb2.Timestamp
    started_at: _timestamp_pb2.Timestamp
    ended_at: _timestamp_pb2.Timestamp
    lease_until: _timestamp_pb2.Timestamp
    exit_code: int
    error: str
    seq: int
    task_id: str
    base_commit: str
    model: str
    input_tokens: int
    output_tokens: int
    cached_tokens: int
    cost_usd: float
    turns: int
    tool_calls: int
    failed_tool_calls: int
    kept_until: _timestamp_pb2.Timestamp
    answer: str
    answer_truncated: bool
    answer_bytes: int
    patch_diff: bytes
    patch_diff_dropped: bool
    cost_known: bool
    parent_run_id: str
    harness: str
    host: str
    waiting_on: str
    def __init__(self, id: _Optional[str] = ..., agent: _Optional[str] = ..., peer: _Optional[str] = ..., state: _Optional[str] = ..., created_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., queued_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., assigned_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., started_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., ended_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., lease_until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., exit_code: _Optional[int] = ..., error: _Optional[str] = ..., seq: _Optional[int] = ..., task_id: _Optional[str] = ..., base_commit: _Optional[str] = ..., model: _Optional[str] = ..., input_tokens: _Optional[int] = ..., output_tokens: _Optional[int] = ..., cached_tokens: _Optional[int] = ..., cost_usd: _Optional[float] = ..., turns: _Optional[int] = ..., tool_calls: _Optional[int] = ..., failed_tool_calls: _Optional[int] = ..., kept_until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., answer: _Optional[str] = ..., answer_truncated: _Optional[bool] = ..., answer_bytes: _Optional[int] = ..., patch_diff: _Optional[bytes] = ..., patch_diff_dropped: _Optional[bool] = ..., cost_known: _Optional[bool] = ..., parent_run_id: _Optional[str] = ..., harness: _Optional[str] = ..., host: _Optional[str] = ..., waiting_on: _Optional[str] = ...) -> None: ...

class RunEvent(_message.Message):
    __slots__ = ("run_id", "seq", "time", "kind", "to", "peer", "text", "truncated", "full_bytes")
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    FROM_FIELD_NUMBER: _ClassVar[int]
    TO_FIELD_NUMBER: _ClassVar[int]
    PEER_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    FULL_BYTES_FIELD_NUMBER: _ClassVar[int]
    run_id: str
    seq: int
    time: _timestamp_pb2.Timestamp
    kind: str
    to: str
    peer: str
    text: str
    truncated: bool
    full_bytes: int
    def __init__(self, run_id: _Optional[str] = ..., seq: _Optional[int] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., kind: _Optional[str] = ..., to: _Optional[str] = ..., peer: _Optional[str] = ..., text: _Optional[str] = ..., truncated: _Optional[bool] = ..., full_bytes: _Optional[int] = ..., **kwargs) -> None: ...

class ListRunsRequest(_message.Message):
    __slots__ = ("agent", "states", "page_size", "page_token", "peer", "task_id", "parent_run_id")
    AGENT_FIELD_NUMBER: _ClassVar[int]
    STATES_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    PEER_FIELD_NUMBER: _ClassVar[int]
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    PARENT_RUN_ID_FIELD_NUMBER: _ClassVar[int]
    agent: str
    states: _containers.RepeatedScalarFieldContainer[str]
    page_size: int
    page_token: str
    peer: str
    task_id: str
    parent_run_id: str
    def __init__(self, agent: _Optional[str] = ..., states: _Optional[_Iterable[str]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., peer: _Optional[str] = ..., task_id: _Optional[str] = ..., parent_run_id: _Optional[str] = ...) -> None: ...

class ListRunsResponse(_message.Message):
    __slots__ = ("runs", "next_page_token", "detached")
    RUNS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    DETACHED_FIELD_NUMBER: _ClassVar[int]
    runs: _containers.RepeatedCompositeFieldContainer[Run]
    next_page_token: str
    detached: Detached
    def __init__(self, runs: _Optional[_Iterable[_Union[Run, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., detached: _Optional[_Union[Detached, _Mapping]] = ...) -> None: ...

class Detached(_message.Message):
    __slots__ = ("mine", "per_person_limit", "gateway", "gateway_limit")
    MINE_FIELD_NUMBER: _ClassVar[int]
    PER_PERSON_LIMIT_FIELD_NUMBER: _ClassVar[int]
    GATEWAY_FIELD_NUMBER: _ClassVar[int]
    GATEWAY_LIMIT_FIELD_NUMBER: _ClassVar[int]
    mine: int
    per_person_limit: int
    gateway: int
    gateway_limit: int
    def __init__(self, mine: _Optional[int] = ..., per_person_limit: _Optional[int] = ..., gateway: _Optional[int] = ..., gateway_limit: _Optional[int] = ...) -> None: ...

class GetRunRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetRunResponse(_message.Message):
    __slots__ = ("run",)
    RUN_FIELD_NUMBER: _ClassVar[int]
    run: Run
    def __init__(self, run: _Optional[_Union[Run, _Mapping]] = ...) -> None: ...

class ListRunEventsRequest(_message.Message):
    __slots__ = ("id", "after_seq", "limit")
    ID_FIELD_NUMBER: _ClassVar[int]
    AFTER_SEQ_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    id: str
    after_seq: int
    limit: int
    def __init__(self, id: _Optional[str] = ..., after_seq: _Optional[int] = ..., limit: _Optional[int] = ...) -> None: ...

class ListRunEventsResponse(_message.Message):
    __slots__ = ("events",)
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    events: _containers.RepeatedCompositeFieldContainer[RunEvent]
    def __init__(self, events: _Optional[_Iterable[_Union[RunEvent, _Mapping]]] = ...) -> None: ...
