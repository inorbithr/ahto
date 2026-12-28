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

class State(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STATE_UNSPECIFIED: _ClassVar[State]
    STATE_BACKLOG: _ClassVar[State]
    STATE_READY: _ClassVar[State]
    STATE_DOING: _ClassVar[State]
    STATE_REVIEW: _ClassVar[State]
    STATE_DONE: _ClassVar[State]
    STATE_DROPPED: _ClassVar[State]

class LinkKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    LINK_KIND_UNSPECIFIED: _ClassVar[LinkKind]
    LINK_KIND_DEPENDS_ON: _ClassVar[LinkKind]
    LINK_KIND_RELATES: _ClassVar[LinkKind]
    LINK_KIND_DUPLICATES: _ClassVar[LinkKind]

class OpKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    OP_KIND_UNSPECIFIED: _ClassVar[OpKind]
    OP_KIND_CREATE: _ClassVar[OpKind]
    OP_KIND_SET: _ClassVar[OpKind]
    OP_KIND_MOVE: _ClassVar[OpKind]
    OP_KIND_STATE: _ClassVar[OpKind]
    OP_KIND_LINK: _ClassVar[OpKind]
    OP_KIND_UNLINK: _ClassVar[OpKind]
    OP_KIND_COMMENT: _ClassVar[OpKind]
    OP_KIND_DELETE: _ClassVar[OpKind]

class TaskView(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    TASK_VIEW_UNSPECIFIED: _ClassVar[TaskView]
    TASK_VIEW_SHORT: _ClassVar[TaskView]
    TASK_VIEW_WHOLE: _ClassVar[TaskView]
STATE_UNSPECIFIED: State
STATE_BACKLOG: State
STATE_READY: State
STATE_DOING: State
STATE_REVIEW: State
STATE_DONE: State
STATE_DROPPED: State
LINK_KIND_UNSPECIFIED: LinkKind
LINK_KIND_DEPENDS_ON: LinkKind
LINK_KIND_RELATES: LinkKind
LINK_KIND_DUPLICATES: LinkKind
OP_KIND_UNSPECIFIED: OpKind
OP_KIND_CREATE: OpKind
OP_KIND_SET: OpKind
OP_KIND_MOVE: OpKind
OP_KIND_STATE: OpKind
OP_KIND_LINK: OpKind
OP_KIND_UNLINK: OpKind
OP_KIND_COMMENT: OpKind
OP_KIND_DELETE: OpKind
TASK_VIEW_UNSPECIFIED: TaskView
TASK_VIEW_SHORT: TaskView
TASK_VIEW_WHOLE: TaskView

class Task(_message.Message):
    __slots__ = ("id", "parent_id", "rank", "title", "body", "state", "size", "hours", "start_on", "due_on", "labels", "assignee", "assignee_kind", "repository_id", "acceptance", "evidence", "pr", "deleted", "version", "created_at", "created_by", "updated_at", "issue", "folders", "form", "waits_for")
    ID_FIELD_NUMBER: _ClassVar[int]
    PARENT_ID_FIELD_NUMBER: _ClassVar[int]
    RANK_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    SIZE_FIELD_NUMBER: _ClassVar[int]
    HOURS_FIELD_NUMBER: _ClassVar[int]
    START_ON_FIELD_NUMBER: _ClassVar[int]
    DUE_ON_FIELD_NUMBER: _ClassVar[int]
    LABELS_FIELD_NUMBER: _ClassVar[int]
    ASSIGNEE_FIELD_NUMBER: _ClassVar[int]
    ASSIGNEE_KIND_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_ID_FIELD_NUMBER: _ClassVar[int]
    ACCEPTANCE_FIELD_NUMBER: _ClassVar[int]
    EVIDENCE_FIELD_NUMBER: _ClassVar[int]
    PR_FIELD_NUMBER: _ClassVar[int]
    DELETED_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    CREATED_BY_FIELD_NUMBER: _ClassVar[int]
    UPDATED_AT_FIELD_NUMBER: _ClassVar[int]
    ISSUE_FIELD_NUMBER: _ClassVar[int]
    FOLDERS_FIELD_NUMBER: _ClassVar[int]
    FORM_FIELD_NUMBER: _ClassVar[int]
    WAITS_FOR_FIELD_NUMBER: _ClassVar[int]
    id: str
    parent_id: str
    rank: str
    title: str
    body: str
    state: State
    size: str
    hours: float
    start_on: str
    due_on: str
    labels: _containers.RepeatedScalarFieldContainer[str]
    assignee: str
    assignee_kind: str
    repository_id: str
    acceptance: _containers.RepeatedScalarFieldContainer[str]
    evidence: _containers.RepeatedScalarFieldContainer[str]
    pr: str
    deleted: bool
    version: str
    created_at: _timestamp_pb2.Timestamp
    created_by: str
    updated_at: _timestamp_pb2.Timestamp
    issue: IssueRef
    folders: _containers.RepeatedScalarFieldContainer[str]
    form: str
    waits_for: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, id: _Optional[str] = ..., parent_id: _Optional[str] = ..., rank: _Optional[str] = ..., title: _Optional[str] = ..., body: _Optional[str] = ..., state: _Optional[_Union[State, str]] = ..., size: _Optional[str] = ..., hours: _Optional[float] = ..., start_on: _Optional[str] = ..., due_on: _Optional[str] = ..., labels: _Optional[_Iterable[str]] = ..., assignee: _Optional[str] = ..., assignee_kind: _Optional[str] = ..., repository_id: _Optional[str] = ..., acceptance: _Optional[_Iterable[str]] = ..., evidence: _Optional[_Iterable[str]] = ..., pr: _Optional[str] = ..., deleted: _Optional[bool] = ..., version: _Optional[str] = ..., created_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., created_by: _Optional[str] = ..., updated_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., issue: _Optional[_Union[IssueRef, _Mapping]] = ..., folders: _Optional[_Iterable[str]] = ..., form: _Optional[str] = ..., waits_for: _Optional[_Iterable[str]] = ...) -> None: ...

class FormPoint(_message.Message):
    __slots__ = ("rule", "field", "line", "message", "only_told")
    RULE_FIELD_NUMBER: _ClassVar[int]
    FIELD_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    ONLY_TOLD_FIELD_NUMBER: _ClassVar[int]
    rule: str
    field: str
    line: int
    message: str
    only_told: bool
    def __init__(self, rule: _Optional[str] = ..., field: _Optional[str] = ..., line: _Optional[int] = ..., message: _Optional[str] = ..., only_told: _Optional[bool] = ...) -> None: ...

class IssueRef(_message.Message):
    __slots__ = ("kind", "repo", "number", "url", "observed")
    KIND_FIELD_NUMBER: _ClassVar[int]
    REPO_FIELD_NUMBER: _ClassVar[int]
    NUMBER_FIELD_NUMBER: _ClassVar[int]
    URL_FIELD_NUMBER: _ClassVar[int]
    OBSERVED_FIELD_NUMBER: _ClassVar[int]
    kind: str
    repo: str
    number: int
    url: str
    observed: IssueObserved
    def __init__(self, kind: _Optional[str] = ..., repo: _Optional[str] = ..., number: _Optional[int] = ..., url: _Optional[str] = ..., observed: _Optional[_Union[IssueObserved, _Mapping]] = ...) -> None: ...

class IssueObserved(_message.Message):
    __slots__ = ("state", "pr", "read_at", "synced_at", "last_error")
    STATE_FIELD_NUMBER: _ClassVar[int]
    PR_FIELD_NUMBER: _ClassVar[int]
    READ_AT_FIELD_NUMBER: _ClassVar[int]
    SYNCED_AT_FIELD_NUMBER: _ClassVar[int]
    LAST_ERROR_FIELD_NUMBER: _ClassVar[int]
    state: str
    pr: str
    read_at: _timestamp_pb2.Timestamp
    synced_at: _timestamp_pb2.Timestamp
    last_error: str
    def __init__(self, state: _Optional[str] = ..., pr: _Optional[str] = ..., read_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., synced_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_error: _Optional[str] = ...) -> None: ...

class Rollup(_message.Message):
    __slots__ = ("total", "done", "dropped", "hours", "latest_due_on")
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    DONE_FIELD_NUMBER: _ClassVar[int]
    DROPPED_FIELD_NUMBER: _ClassVar[int]
    HOURS_FIELD_NUMBER: _ClassVar[int]
    LATEST_DUE_ON_FIELD_NUMBER: _ClassVar[int]
    total: int
    done: int
    dropped: int
    hours: float
    latest_due_on: str
    def __init__(self, total: _Optional[int] = ..., done: _Optional[int] = ..., dropped: _Optional[int] = ..., hours: _Optional[float] = ..., latest_due_on: _Optional[str] = ...) -> None: ...

class Link(_message.Message):
    __slots__ = ("from_id", "to_id", "kind", "title", "state")
    FROM_ID_FIELD_NUMBER: _ClassVar[int]
    TO_ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    from_id: str
    to_id: str
    kind: LinkKind
    title: str
    state: State
    def __init__(self, from_id: _Optional[str] = ..., to_id: _Optional[str] = ..., kind: _Optional[_Union[LinkKind, str]] = ..., title: _Optional[str] = ..., state: _Optional[_Union[State, str]] = ...) -> None: ...

class Op(_message.Message):
    __slots__ = ("op_id", "peer_id", "seq", "hlc", "task_id", "kind", "body", "sig", "at", "actor", "scope", "network", "prev_hash")
    OP_ID_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    HLC_FIELD_NUMBER: _ClassVar[int]
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    SIG_FIELD_NUMBER: _ClassVar[int]
    AT_FIELD_NUMBER: _ClassVar[int]
    ACTOR_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PREV_HASH_FIELD_NUMBER: _ClassVar[int]
    op_id: str
    peer_id: str
    seq: int
    hlc: str
    task_id: str
    kind: OpKind
    body: str
    sig: bytes
    at: _timestamp_pb2.Timestamp
    actor: str
    scope: str
    network: str
    prev_hash: str
    def __init__(self, op_id: _Optional[str] = ..., peer_id: _Optional[str] = ..., seq: _Optional[int] = ..., hlc: _Optional[str] = ..., task_id: _Optional[str] = ..., kind: _Optional[_Union[OpKind, str]] = ..., body: _Optional[str] = ..., sig: _Optional[bytes] = ..., at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., actor: _Optional[str] = ..., scope: _Optional[str] = ..., network: _Optional[str] = ..., prev_hash: _Optional[str] = ...) -> None: ...

class Refusal(_message.Message):
    __slots__ = ("guard", "message", "forceable", "task_ids", "points")
    GUARD_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    FORCEABLE_FIELD_NUMBER: _ClassVar[int]
    TASK_IDS_FIELD_NUMBER: _ClassVar[int]
    POINTS_FIELD_NUMBER: _ClassVar[int]
    guard: str
    message: str
    forceable: bool
    task_ids: _containers.RepeatedScalarFieldContainer[str]
    points: _containers.RepeatedCompositeFieldContainer[FormPoint]
    def __init__(self, guard: _Optional[str] = ..., message: _Optional[str] = ..., forceable: _Optional[bool] = ..., task_ids: _Optional[_Iterable[str]] = ..., points: _Optional[_Iterable[_Union[FormPoint, _Mapping]]] = ...) -> None: ...

class Conflict(_message.Message):
    __slots__ = ("current",)
    CURRENT_FIELD_NUMBER: _ClassVar[int]
    current: Task
    def __init__(self, current: _Optional[_Union[Task, _Mapping]] = ...) -> None: ...

class ListTasksRequest(_message.Message):
    __slots__ = ("parent_id", "depth", "roots", "states", "label", "repository_id", "assignee", "include_deleted", "page_size", "page_token", "folder", "view")
    PARENT_ID_FIELD_NUMBER: _ClassVar[int]
    DEPTH_FIELD_NUMBER: _ClassVar[int]
    ROOTS_FIELD_NUMBER: _ClassVar[int]
    STATES_FIELD_NUMBER: _ClassVar[int]
    LABEL_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_ID_FIELD_NUMBER: _ClassVar[int]
    ASSIGNEE_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_DELETED_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    FOLDER_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    parent_id: str
    depth: int
    roots: bool
    states: _containers.RepeatedScalarFieldContainer[State]
    label: str
    repository_id: str
    assignee: str
    include_deleted: bool
    page_size: int
    page_token: str
    folder: str
    view: TaskView
    def __init__(self, parent_id: _Optional[str] = ..., depth: _Optional[int] = ..., roots: _Optional[bool] = ..., states: _Optional[_Iterable[_Union[State, str]]] = ..., label: _Optional[str] = ..., repository_id: _Optional[str] = ..., assignee: _Optional[str] = ..., include_deleted: _Optional[bool] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., folder: _Optional[str] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class ListTasksResponse(_message.Message):
    __slots__ = ("tasks", "next_page_token", "total", "hint", "short")
    TASKS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    HINT_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    tasks: _containers.RepeatedCompositeFieldContainer[Task]
    next_page_token: str
    total: int
    hint: str
    short: bool
    def __init__(self, tasks: _Optional[_Iterable[_Union[Task, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total: _Optional[int] = ..., hint: _Optional[str] = ..., short: _Optional[bool] = ...) -> None: ...

class GetTaskRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetTaskResponse(_message.Message):
    __slots__ = ("task", "path", "children", "open_children", "rollup", "links", "comments")
    TASK_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    CHILDREN_FIELD_NUMBER: _ClassVar[int]
    OPEN_CHILDREN_FIELD_NUMBER: _ClassVar[int]
    ROLLUP_FIELD_NUMBER: _ClassVar[int]
    LINKS_FIELD_NUMBER: _ClassVar[int]
    COMMENTS_FIELD_NUMBER: _ClassVar[int]
    task: Task
    path: _containers.RepeatedCompositeFieldContainer[Task]
    children: int
    open_children: int
    rollup: Rollup
    links: _containers.RepeatedCompositeFieldContainer[Link]
    comments: int
    def __init__(self, task: _Optional[_Union[Task, _Mapping]] = ..., path: _Optional[_Iterable[_Union[Task, _Mapping]]] = ..., children: _Optional[int] = ..., open_children: _Optional[int] = ..., rollup: _Optional[_Union[Rollup, _Mapping]] = ..., links: _Optional[_Iterable[_Union[Link, _Mapping]]] = ..., comments: _Optional[int] = ...) -> None: ...

class GetTreeRequest(_message.Message):
    __slots__ = ("id", "depth", "include_deleted", "page_size", "page_token", "view")
    ID_FIELD_NUMBER: _ClassVar[int]
    DEPTH_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_DELETED_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    id: str
    depth: int
    include_deleted: bool
    page_size: int
    page_token: str
    view: TaskView
    def __init__(self, id: _Optional[str] = ..., depth: _Optional[int] = ..., include_deleted: _Optional[bool] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class GetTreeResponse(_message.Message):
    __slots__ = ("nodes", "next_page_token", "total", "short")
    NODES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    nodes: _containers.RepeatedCompositeFieldContainer[TreeNode]
    next_page_token: str
    total: int
    short: bool
    def __init__(self, nodes: _Optional[_Iterable[_Union[TreeNode, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total: _Optional[int] = ..., short: _Optional[bool] = ...) -> None: ...

class TreeNode(_message.Message):
    __slots__ = ("task", "depth", "rollup")
    TASK_FIELD_NUMBER: _ClassVar[int]
    DEPTH_FIELD_NUMBER: _ClassVar[int]
    ROLLUP_FIELD_NUMBER: _ClassVar[int]
    task: Task
    depth: int
    rollup: Rollup
    def __init__(self, task: _Optional[_Union[Task, _Mapping]] = ..., depth: _Optional[int] = ..., rollup: _Optional[_Union[Rollup, _Mapping]] = ...) -> None: ...

class AddTaskRequest(_message.Message):
    __slots__ = ("parent_id", "title", "body", "state", "size", "hours", "start_on", "due_on", "labels", "folders", "assignee", "repository_id", "acceptance", "before_id", "after_id", "issue", "issue_create", "view")
    PARENT_ID_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    SIZE_FIELD_NUMBER: _ClassVar[int]
    HOURS_FIELD_NUMBER: _ClassVar[int]
    START_ON_FIELD_NUMBER: _ClassVar[int]
    DUE_ON_FIELD_NUMBER: _ClassVar[int]
    LABELS_FIELD_NUMBER: _ClassVar[int]
    FOLDERS_FIELD_NUMBER: _ClassVar[int]
    ASSIGNEE_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_ID_FIELD_NUMBER: _ClassVar[int]
    ACCEPTANCE_FIELD_NUMBER: _ClassVar[int]
    BEFORE_ID_FIELD_NUMBER: _ClassVar[int]
    AFTER_ID_FIELD_NUMBER: _ClassVar[int]
    ISSUE_FIELD_NUMBER: _ClassVar[int]
    ISSUE_CREATE_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    parent_id: str
    title: str
    body: str
    state: State
    size: str
    hours: float
    start_on: str
    due_on: str
    labels: _containers.RepeatedScalarFieldContainer[str]
    folders: _containers.RepeatedScalarFieldContainer[str]
    assignee: str
    repository_id: str
    acceptance: _containers.RepeatedScalarFieldContainer[str]
    before_id: str
    after_id: str
    issue: IssueRef
    issue_create: bool
    view: TaskView
    def __init__(self, parent_id: _Optional[str] = ..., title: _Optional[str] = ..., body: _Optional[str] = ..., state: _Optional[_Union[State, str]] = ..., size: _Optional[str] = ..., hours: _Optional[float] = ..., start_on: _Optional[str] = ..., due_on: _Optional[str] = ..., labels: _Optional[_Iterable[str]] = ..., folders: _Optional[_Iterable[str]] = ..., assignee: _Optional[str] = ..., repository_id: _Optional[str] = ..., acceptance: _Optional[_Iterable[str]] = ..., before_id: _Optional[str] = ..., after_id: _Optional[str] = ..., issue: _Optional[_Union[IssueRef, _Mapping]] = ..., issue_create: _Optional[bool] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class AddTaskResponse(_message.Message):
    __slots__ = ("task", "issue_error", "points", "short")
    TASK_FIELD_NUMBER: _ClassVar[int]
    ISSUE_ERROR_FIELD_NUMBER: _ClassVar[int]
    POINTS_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    task: Task
    issue_error: str
    points: _containers.RepeatedCompositeFieldContainer[FormPoint]
    short: bool
    def __init__(self, task: _Optional[_Union[Task, _Mapping]] = ..., issue_error: _Optional[str] = ..., points: _Optional[_Iterable[_Union[FormPoint, _Mapping]]] = ..., short: _Optional[bool] = ...) -> None: ...

class CreateTaskIssueRequest(_message.Message):
    __slots__ = ("id", "view")
    ID_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    id: str
    view: TaskView
    def __init__(self, id: _Optional[str] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class CreateTaskIssueResponse(_message.Message):
    __slots__ = ("task", "created", "short")
    TASK_FIELD_NUMBER: _ClassVar[int]
    CREATED_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    task: Task
    created: bool
    short: bool
    def __init__(self, task: _Optional[_Union[Task, _Mapping]] = ..., created: _Optional[bool] = ..., short: _Optional[bool] = ...) -> None: ...

class UpdateTaskRequest(_message.Message):
    __slots__ = ("id", "expected_version", "task", "update_mask", "view")
    ID_FIELD_NUMBER: _ClassVar[int]
    EXPECTED_VERSION_FIELD_NUMBER: _ClassVar[int]
    TASK_FIELD_NUMBER: _ClassVar[int]
    UPDATE_MASK_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    id: str
    expected_version: str
    task: Task
    update_mask: _field_mask_pb2.FieldMask
    view: TaskView
    def __init__(self, id: _Optional[str] = ..., expected_version: _Optional[str] = ..., task: _Optional[_Union[Task, _Mapping]] = ..., update_mask: _Optional[_Union[_field_mask_pb2.FieldMask, _Mapping]] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class UpdateTaskResponse(_message.Message):
    __slots__ = ("task", "points", "short")
    TASK_FIELD_NUMBER: _ClassVar[int]
    POINTS_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    task: Task
    points: _containers.RepeatedCompositeFieldContainer[FormPoint]
    short: bool
    def __init__(self, task: _Optional[_Union[Task, _Mapping]] = ..., points: _Optional[_Iterable[_Union[FormPoint, _Mapping]]] = ..., short: _Optional[bool] = ...) -> None: ...

class SyncIssuesRequest(_message.Message):
    __slots__ = ("task_id",)
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    task_id: str
    def __init__(self, task_id: _Optional[str] = ...) -> None: ...

class SyncIssuesResponse(_message.Message):
    __slots__ = ("visited", "read", "written", "skipped", "errors")
    VISITED_FIELD_NUMBER: _ClassVar[int]
    READ_FIELD_NUMBER: _ClassVar[int]
    WRITTEN_FIELD_NUMBER: _ClassVar[int]
    SKIPPED_FIELD_NUMBER: _ClassVar[int]
    ERRORS_FIELD_NUMBER: _ClassVar[int]
    visited: int
    read: int
    written: int
    skipped: int
    errors: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, visited: _Optional[int] = ..., read: _Optional[int] = ..., written: _Optional[int] = ..., skipped: _Optional[int] = ..., errors: _Optional[_Iterable[str]] = ...) -> None: ...

class MoveTaskRequest(_message.Message):
    __slots__ = ("id", "expected_version", "parent_id", "before_id", "after_id", "view")
    ID_FIELD_NUMBER: _ClassVar[int]
    EXPECTED_VERSION_FIELD_NUMBER: _ClassVar[int]
    PARENT_ID_FIELD_NUMBER: _ClassVar[int]
    BEFORE_ID_FIELD_NUMBER: _ClassVar[int]
    AFTER_ID_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    id: str
    expected_version: str
    parent_id: str
    before_id: str
    after_id: str
    view: TaskView
    def __init__(self, id: _Optional[str] = ..., expected_version: _Optional[str] = ..., parent_id: _Optional[str] = ..., before_id: _Optional[str] = ..., after_id: _Optional[str] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class MoveTaskResponse(_message.Message):
    __slots__ = ("task", "short")
    TASK_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    task: Task
    short: bool
    def __init__(self, task: _Optional[_Union[Task, _Mapping]] = ..., short: _Optional[bool] = ...) -> None: ...

class SetStateRequest(_message.Message):
    __slots__ = ("id", "expected_version", "state", "reason", "evidence", "pr", "force_reason", "body", "acceptance", "view")
    ID_FIELD_NUMBER: _ClassVar[int]
    EXPECTED_VERSION_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    EVIDENCE_FIELD_NUMBER: _ClassVar[int]
    PR_FIELD_NUMBER: _ClassVar[int]
    FORCE_REASON_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    ACCEPTANCE_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    id: str
    expected_version: str
    state: State
    reason: str
    evidence: _containers.RepeatedScalarFieldContainer[str]
    pr: str
    force_reason: str
    body: str
    acceptance: _containers.RepeatedScalarFieldContainer[str]
    view: TaskView
    def __init__(self, id: _Optional[str] = ..., expected_version: _Optional[str] = ..., state: _Optional[_Union[State, str]] = ..., reason: _Optional[str] = ..., evidence: _Optional[_Iterable[str]] = ..., pr: _Optional[str] = ..., force_reason: _Optional[str] = ..., body: _Optional[str] = ..., acceptance: _Optional[_Iterable[str]] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class SetStateResponse(_message.Message):
    __slots__ = ("task", "points", "short")
    TASK_FIELD_NUMBER: _ClassVar[int]
    POINTS_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    task: Task
    points: _containers.RepeatedCompositeFieldContainer[FormPoint]
    short: bool
    def __init__(self, task: _Optional[_Union[Task, _Mapping]] = ..., points: _Optional[_Iterable[_Union[FormPoint, _Mapping]]] = ..., short: _Optional[bool] = ...) -> None: ...

class AddLinkRequest(_message.Message):
    __slots__ = ("from_id", "to_id", "kind")
    FROM_ID_FIELD_NUMBER: _ClassVar[int]
    TO_ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    from_id: str
    to_id: str
    kind: LinkKind
    def __init__(self, from_id: _Optional[str] = ..., to_id: _Optional[str] = ..., kind: _Optional[_Union[LinkKind, str]] = ...) -> None: ...

class AddLinkResponse(_message.Message):
    __slots__ = ("link",)
    LINK_FIELD_NUMBER: _ClassVar[int]
    link: Link
    def __init__(self, link: _Optional[_Union[Link, _Mapping]] = ...) -> None: ...

class RemoveLinkRequest(_message.Message):
    __slots__ = ("from_id", "to_id", "kind")
    FROM_ID_FIELD_NUMBER: _ClassVar[int]
    TO_ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    from_id: str
    to_id: str
    kind: LinkKind
    def __init__(self, from_id: _Optional[str] = ..., to_id: _Optional[str] = ..., kind: _Optional[_Union[LinkKind, str]] = ...) -> None: ...

class RemoveLinkResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class AddCommentRequest(_message.Message):
    __slots__ = ("task_id", "text")
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    task_id: str
    text: str
    def __init__(self, task_id: _Optional[str] = ..., text: _Optional[str] = ...) -> None: ...

class AddCommentResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: Op
    def __init__(self, op: _Optional[_Union[Op, _Mapping]] = ...) -> None: ...

class RemoveTaskRequest(_message.Message):
    __slots__ = ("id", "expected_version", "reason")
    ID_FIELD_NUMBER: _ClassVar[int]
    EXPECTED_VERSION_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    id: str
    expected_version: str
    reason: str
    def __init__(self, id: _Optional[str] = ..., expected_version: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class RemoveTaskResponse(_message.Message):
    __slots__ = ("removed",)
    REMOVED_FIELD_NUMBER: _ClassVar[int]
    removed: int
    def __init__(self, removed: _Optional[int] = ...) -> None: ...

class ListHistoryRequest(_message.Message):
    __slots__ = ("task_id", "subtree", "kinds", "page_size", "page_token", "include_private")
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    SUBTREE_FIELD_NUMBER: _ClassVar[int]
    KINDS_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_PRIVATE_FIELD_NUMBER: _ClassVar[int]
    task_id: str
    subtree: bool
    kinds: _containers.RepeatedScalarFieldContainer[OpKind]
    page_size: int
    page_token: str
    include_private: bool
    def __init__(self, task_id: _Optional[str] = ..., subtree: _Optional[bool] = ..., kinds: _Optional[_Iterable[_Union[OpKind, str]]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., include_private: _Optional[bool] = ...) -> None: ...

class ListHistoryResponse(_message.Message):
    __slots__ = ("ops", "next_page_token", "lessons_withheld")
    OPS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    LESSONS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    ops: _containers.RepeatedCompositeFieldContainer[Op]
    next_page_token: str
    lessons_withheld: int
    def __init__(self, ops: _Optional[_Iterable[_Union[Op, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., lessons_withheld: _Optional[int] = ...) -> None: ...

class ListNextRequest(_message.Message):
    __slots__ = ("parent_id", "assignee", "label", "repository_id", "page_size", "page_token", "folder", "view")
    PARENT_ID_FIELD_NUMBER: _ClassVar[int]
    ASSIGNEE_FIELD_NUMBER: _ClassVar[int]
    LABEL_FIELD_NUMBER: _ClassVar[int]
    REPOSITORY_ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    FOLDER_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    parent_id: str
    assignee: str
    label: str
    repository_id: str
    page_size: int
    page_token: str
    folder: str
    view: TaskView
    def __init__(self, parent_id: _Optional[str] = ..., assignee: _Optional[str] = ..., label: _Optional[str] = ..., repository_id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., folder: _Optional[str] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class ListNextResponse(_message.Message):
    __slots__ = ("tasks", "next_page_token", "hint", "short")
    TASKS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    HINT_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    tasks: _containers.RepeatedCompositeFieldContainer[Task]
    next_page_token: str
    hint: str
    short: bool
    def __init__(self, tasks: _Optional[_Iterable[_Union[Task, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., hint: _Optional[str] = ..., short: _Optional[bool] = ...) -> None: ...

class PlanTasksRequest(_message.Message):
    __slots__ = ("root_id", "hours_per_day", "start_on", "page_size", "page_token", "view")
    ROOT_ID_FIELD_NUMBER: _ClassVar[int]
    HOURS_PER_DAY_FIELD_NUMBER: _ClassVar[int]
    START_ON_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    root_id: str
    hours_per_day: float
    start_on: str
    page_size: int
    page_token: str
    view: TaskView
    def __init__(self, root_id: _Optional[str] = ..., hours_per_day: _Optional[float] = ..., start_on: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class PlanTasksResponse(_message.Message):
    __slots__ = ("days", "misses", "planned", "unestimated", "ends_on", "next_page_token", "hint", "short")
    DAYS_FIELD_NUMBER: _ClassVar[int]
    MISSES_FIELD_NUMBER: _ClassVar[int]
    PLANNED_FIELD_NUMBER: _ClassVar[int]
    UNESTIMATED_FIELD_NUMBER: _ClassVar[int]
    ENDS_ON_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    HINT_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    days: _containers.RepeatedCompositeFieldContainer[PlanDay]
    misses: _containers.RepeatedCompositeFieldContainer[Miss]
    planned: int
    unestimated: int
    ends_on: str
    next_page_token: str
    hint: str
    short: bool
    def __init__(self, days: _Optional[_Iterable[_Union[PlanDay, _Mapping]]] = ..., misses: _Optional[_Iterable[_Union[Miss, _Mapping]]] = ..., planned: _Optional[int] = ..., unestimated: _Optional[int] = ..., ends_on: _Optional[str] = ..., next_page_token: _Optional[str] = ..., hint: _Optional[str] = ..., short: _Optional[bool] = ...) -> None: ...

class PlanDay(_message.Message):
    __slots__ = ("day", "hours", "items")
    DAY_FIELD_NUMBER: _ClassVar[int]
    HOURS_FIELD_NUMBER: _ClassVar[int]
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    day: str
    hours: float
    items: _containers.RepeatedCompositeFieldContainer[PlanItem]
    def __init__(self, day: _Optional[str] = ..., hours: _Optional[float] = ..., items: _Optional[_Iterable[_Union[PlanItem, _Mapping]]] = ...) -> None: ...

class PlanItem(_message.Message):
    __slots__ = ("task_id", "title", "hours", "ends", "due_on")
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    HOURS_FIELD_NUMBER: _ClassVar[int]
    ENDS_FIELD_NUMBER: _ClassVar[int]
    DUE_ON_FIELD_NUMBER: _ClassVar[int]
    task_id: str
    title: str
    hours: float
    ends: bool
    due_on: str
    def __init__(self, task_id: _Optional[str] = ..., title: _Optional[str] = ..., hours: _Optional[float] = ..., ends: _Optional[bool] = ..., due_on: _Optional[str] = ...) -> None: ...

class Miss(_message.Message):
    __slots__ = ("task", "reason", "ends_on", "task_ids", "due_on")
    TASK_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    ENDS_ON_FIELD_NUMBER: _ClassVar[int]
    TASK_IDS_FIELD_NUMBER: _ClassVar[int]
    DUE_ON_FIELD_NUMBER: _ClassVar[int]
    task: Task
    reason: str
    ends_on: str
    task_ids: _containers.RepeatedScalarFieldContainer[str]
    due_on: str
    def __init__(self, task: _Optional[_Union[Task, _Mapping]] = ..., reason: _Optional[str] = ..., ends_on: _Optional[str] = ..., task_ids: _Optional[_Iterable[str]] = ..., due_on: _Optional[str] = ...) -> None: ...

class GetChainRequest(_message.Message):
    __slots__ = ("root_id", "page_size", "page_token", "view")
    ROOT_ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    root_id: str
    page_size: int
    page_token: str
    view: TaskView
    def __init__(self, root_id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class GetChainResponse(_message.Message):
    __slots__ = ("tasks", "hours", "cycle_ids", "next_page_token", "hint", "short")
    TASKS_FIELD_NUMBER: _ClassVar[int]
    HOURS_FIELD_NUMBER: _ClassVar[int]
    CYCLE_IDS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    HINT_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    tasks: _containers.RepeatedCompositeFieldContainer[Task]
    hours: float
    cycle_ids: _containers.RepeatedScalarFieldContainer[str]
    next_page_token: str
    hint: str
    short: bool
    def __init__(self, tasks: _Optional[_Iterable[_Union[Task, _Mapping]]] = ..., hours: _Optional[float] = ..., cycle_ids: _Optional[_Iterable[str]] = ..., next_page_token: _Optional[str] = ..., hint: _Optional[str] = ..., short: _Optional[bool] = ...) -> None: ...

class ListLateRequest(_message.Message):
    __slots__ = ("root_id", "hours_per_day", "start_on", "page_size", "page_token", "view")
    ROOT_ID_FIELD_NUMBER: _ClassVar[int]
    HOURS_PER_DAY_FIELD_NUMBER: _ClassVar[int]
    START_ON_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    VIEW_FIELD_NUMBER: _ClassVar[int]
    root_id: str
    hours_per_day: float
    start_on: str
    page_size: int
    page_token: str
    view: TaskView
    def __init__(self, root_id: _Optional[str] = ..., hours_per_day: _Optional[float] = ..., start_on: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., view: _Optional[_Union[TaskView, str]] = ...) -> None: ...

class ListLateResponse(_message.Message):
    __slots__ = ("tasks", "next_page_token", "hint", "short")
    TASKS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    HINT_FIELD_NUMBER: _ClassVar[int]
    SHORT_FIELD_NUMBER: _ClassVar[int]
    tasks: _containers.RepeatedCompositeFieldContainer[Miss]
    next_page_token: str
    hint: str
    short: bool
    def __init__(self, tasks: _Optional[_Iterable[_Union[Miss, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., hint: _Optional[str] = ..., short: _Optional[bool] = ...) -> None: ...

class WatchTasksRequest(_message.Message):
    __slots__ = ("task_id", "after_hlc", "include_private")
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    AFTER_HLC_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_PRIVATE_FIELD_NUMBER: _ClassVar[int]
    task_id: str
    after_hlc: str
    include_private: bool
    def __init__(self, task_id: _Optional[str] = ..., after_hlc: _Optional[str] = ..., include_private: _Optional[bool] = ...) -> None: ...

class WatchTasksResponse(_message.Message):
    __slots__ = ("op", "lessons_withheld")
    OP_FIELD_NUMBER: _ClassVar[int]
    LESSONS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    op: Op
    lessons_withheld: int
    def __init__(self, op: _Optional[_Union[Op, _Mapping]] = ..., lessons_withheld: _Optional[int] = ...) -> None: ...

class ExportRequest(_message.Message):
    __slots__ = ("include_private",)
    INCLUDE_PRIVATE_FIELD_NUMBER: _ClassVar[int]
    include_private: bool
    def __init__(self, include_private: _Optional[bool] = ...) -> None: ...

class ExportResponse(_message.Message):
    __slots__ = ("export", "lessons_withheld")
    EXPORT_FIELD_NUMBER: _ClassVar[int]
    LESSONS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    export: TaskExport
    lessons_withheld: int
    def __init__(self, export: _Optional[_Union[TaskExport, _Mapping]] = ..., lessons_withheld: _Optional[int] = ...) -> None: ...

class TaskExport(_message.Message):
    __slots__ = ("format", "peer_id", "exported_at", "ops")
    FORMAT_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    EXPORTED_AT_FIELD_NUMBER: _ClassVar[int]
    OPS_FIELD_NUMBER: _ClassVar[int]
    format: str
    peer_id: str
    exported_at: _timestamp_pb2.Timestamp
    ops: _containers.RepeatedCompositeFieldContainer[Op]
    def __init__(self, format: _Optional[str] = ..., peer_id: _Optional[str] = ..., exported_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., ops: _Optional[_Iterable[_Union[Op, _Mapping]]] = ...) -> None: ...

class ImportRequest(_message.Message):
    __slots__ = ("export",)
    EXPORT_FIELD_NUMBER: _ClassVar[int]
    export: TaskExport
    def __init__(self, export: _Optional[_Union[TaskExport, _Mapping]] = ...) -> None: ...

class ImportResponse(_message.Message):
    __slots__ = ("added", "skipped", "tasks", "left_out")
    ADDED_FIELD_NUMBER: _ClassVar[int]
    SKIPPED_FIELD_NUMBER: _ClassVar[int]
    TASKS_FIELD_NUMBER: _ClassVar[int]
    LEFT_OUT_FIELD_NUMBER: _ClassVar[int]
    added: int
    skipped: int
    tasks: int
    left_out: int
    def __init__(self, added: _Optional[int] = ..., skipped: _Optional[int] = ..., tasks: _Optional[int] = ..., left_out: _Optional[int] = ...) -> None: ...

class Role(_message.Message):
    __slots__ = ("project", "name", "role", "holder", "lease", "hop", "live", "entries", "ops", "conflict", "restricted", "parent", "children", "lessons_withheld", "forgotten_in_file_since")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    HOLDER_FIELD_NUMBER: _ClassVar[int]
    LEASE_FIELD_NUMBER: _ClassVar[int]
    HOP_FIELD_NUMBER: _ClassVar[int]
    LIVE_FIELD_NUMBER: _ClassVar[int]
    ENTRIES_FIELD_NUMBER: _ClassVar[int]
    OPS_FIELD_NUMBER: _ClassVar[int]
    CONFLICT_FIELD_NUMBER: _ClassVar[int]
    RESTRICTED_FIELD_NUMBER: _ClassVar[int]
    PARENT_FIELD_NUMBER: _ClassVar[int]
    CHILDREN_FIELD_NUMBER: _ClassVar[int]
    LESSONS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    FORGOTTEN_IN_FILE_SINCE_FIELD_NUMBER: _ClassVar[int]
    project: str
    name: str
    role: str
    holder: RoleHolder
    lease: RoleLease
    hop: int
    live: bool
    entries: _containers.RepeatedCompositeFieldContainer[RoleEntry]
    ops: int
    conflict: RoleConflict
    restricted: bool
    parent: str
    children: _containers.RepeatedCompositeFieldContainer[RoleChild]
    lessons_withheld: int
    forgotten_in_file_since: _timestamp_pb2.Timestamp
    def __init__(self, project: _Optional[str] = ..., name: _Optional[str] = ..., role: _Optional[str] = ..., holder: _Optional[_Union[RoleHolder, _Mapping]] = ..., lease: _Optional[_Union[RoleLease, _Mapping]] = ..., hop: _Optional[int] = ..., live: _Optional[bool] = ..., entries: _Optional[_Iterable[_Union[RoleEntry, _Mapping]]] = ..., ops: _Optional[int] = ..., conflict: _Optional[_Union[RoleConflict, _Mapping]] = ..., restricted: _Optional[bool] = ..., parent: _Optional[str] = ..., children: _Optional[_Iterable[_Union[RoleChild, _Mapping]]] = ..., lessons_withheld: _Optional[int] = ..., forgotten_in_file_since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class RoleChild(_message.Message):
    __slots__ = ("project", "name", "role", "parent", "holder_name", "live", "lease", "last_note_at", "depth")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    PARENT_FIELD_NUMBER: _ClassVar[int]
    HOLDER_NAME_FIELD_NUMBER: _ClassVar[int]
    LIVE_FIELD_NUMBER: _ClassVar[int]
    LEASE_FIELD_NUMBER: _ClassVar[int]
    LAST_NOTE_AT_FIELD_NUMBER: _ClassVar[int]
    DEPTH_FIELD_NUMBER: _ClassVar[int]
    project: str
    name: str
    role: str
    parent: str
    holder_name: str
    live: bool
    lease: RoleLease
    last_note_at: _timestamp_pb2.Timestamp
    depth: int
    def __init__(self, project: _Optional[str] = ..., name: _Optional[str] = ..., role: _Optional[str] = ..., parent: _Optional[str] = ..., holder_name: _Optional[str] = ..., live: _Optional[bool] = ..., lease: _Optional[_Union[RoleLease, _Mapping]] = ..., last_note_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., depth: _Optional[int] = ...) -> None: ...

class RoleConflict(_message.Message):
    __slots__ = ("epoch", "sessions")
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    SESSIONS_FIELD_NUMBER: _ClassVar[int]
    epoch: int
    sessions: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, epoch: _Optional[int] = ..., sessions: _Optional[_Iterable[str]] = ...) -> None: ...

class RoleHolder(_message.Message):
    __slots__ = ("session", "name", "node", "pane", "since")
    SESSION_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    NODE_FIELD_NUMBER: _ClassVar[int]
    PANE_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    session: str
    name: str
    node: str
    pane: str
    since: _timestamp_pb2.Timestamp
    def __init__(self, session: _Optional[str] = ..., name: _Optional[str] = ..., node: _Optional[str] = ..., pane: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class RoleLease(_message.Message):
    __slots__ = ("until", "epoch", "seen_at")
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    SEEN_AT_FIELD_NUMBER: _ClassVar[int]
    until: _timestamp_pb2.Timestamp
    epoch: int
    seen_at: _timestamp_pb2.Timestamp
    def __init__(self, until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., epoch: _Optional[int] = ..., seen_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class RoleRef(_message.Message):
    __slots__ = ("kind", "ref", "title")
    KIND_FIELD_NUMBER: _ClassVar[int]
    REF_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    kind: str
    ref: str
    title: str
    def __init__(self, kind: _Optional[str] = ..., ref: _Optional[str] = ..., title: _Optional[str] = ...) -> None: ...

class RoleWhen(_message.Message):
    __slots__ = ("start", "files", "commands", "tools", "repeat_error")
    START_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    COMMANDS_FIELD_NUMBER: _ClassVar[int]
    TOOLS_FIELD_NUMBER: _ClassVar[int]
    REPEAT_ERROR_FIELD_NUMBER: _ClassVar[int]
    start: bool
    files: _containers.RepeatedScalarFieldContainer[str]
    commands: _containers.RepeatedScalarFieldContainer[str]
    tools: _containers.RepeatedScalarFieldContainer[str]
    repeat_error: bool
    def __init__(self, start: _Optional[bool] = ..., files: _Optional[_Iterable[str]] = ..., commands: _Optional[_Iterable[str]] = ..., tools: _Optional[_Iterable[str]] = ..., repeat_error: _Optional[bool] = ...) -> None: ...

class RoleEntry(_message.Message):
    __slots__ = ("kind", "key", "text", "why", "refs", "state", "blocked_on", "task_id", "by", "name", "epoch", "at", "op_id", "standing", "when", "said", "scope", "expires_at", "check")
    KIND_FIELD_NUMBER: _ClassVar[int]
    KEY_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    WHY_FIELD_NUMBER: _ClassVar[int]
    REFS_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    BLOCKED_ON_FIELD_NUMBER: _ClassVar[int]
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    BY_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    AT_FIELD_NUMBER: _ClassVar[int]
    OP_ID_FIELD_NUMBER: _ClassVar[int]
    STANDING_FIELD_NUMBER: _ClassVar[int]
    WHEN_FIELD_NUMBER: _ClassVar[int]
    SAID_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    CHECK_FIELD_NUMBER: _ClassVar[int]
    kind: str
    key: str
    text: str
    why: str
    refs: _containers.RepeatedCompositeFieldContainer[RoleRef]
    state: str
    blocked_on: str
    task_id: str
    by: str
    name: str
    epoch: int
    at: _timestamp_pb2.Timestamp
    op_id: str
    standing: str
    when: RoleWhen
    said: str
    scope: str
    expires_at: _timestamp_pb2.Timestamp
    check: str
    def __init__(self, kind: _Optional[str] = ..., key: _Optional[str] = ..., text: _Optional[str] = ..., why: _Optional[str] = ..., refs: _Optional[_Iterable[_Union[RoleRef, _Mapping]]] = ..., state: _Optional[str] = ..., blocked_on: _Optional[str] = ..., task_id: _Optional[str] = ..., by: _Optional[str] = ..., name: _Optional[str] = ..., epoch: _Optional[int] = ..., at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., op_id: _Optional[str] = ..., standing: _Optional[str] = ..., when: _Optional[_Union[RoleWhen, _Mapping]] = ..., said: _Optional[str] = ..., scope: _Optional[str] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., check: _Optional[str] = ...) -> None: ...

class ClaimRoleRequest(_message.Message):
    __slots__ = ("project", "name", "session", "holder_name", "node", "pane", "token", "epoch", "parent")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    SESSION_FIELD_NUMBER: _ClassVar[int]
    HOLDER_NAME_FIELD_NUMBER: _ClassVar[int]
    NODE_FIELD_NUMBER: _ClassVar[int]
    PANE_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    PARENT_FIELD_NUMBER: _ClassVar[int]
    project: str
    name: str
    session: str
    holder_name: str
    node: str
    pane: str
    token: str
    epoch: int
    parent: str
    def __init__(self, project: _Optional[str] = ..., name: _Optional[str] = ..., session: _Optional[str] = ..., holder_name: _Optional[str] = ..., node: _Optional[str] = ..., pane: _Optional[str] = ..., token: _Optional[str] = ..., epoch: _Optional[int] = ..., parent: _Optional[str] = ...) -> None: ...

class ClaimRoleResponse(_message.Message):
    __slots__ = ("role", "renewed", "took_over", "token", "entry_kinds")
    ROLE_FIELD_NUMBER: _ClassVar[int]
    RENEWED_FIELD_NUMBER: _ClassVar[int]
    TOOK_OVER_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    ENTRY_KINDS_FIELD_NUMBER: _ClassVar[int]
    role: Role
    renewed: bool
    took_over: bool
    token: str
    entry_kinds: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, role: _Optional[_Union[Role, _Mapping]] = ..., renewed: _Optional[bool] = ..., took_over: _Optional[bool] = ..., token: _Optional[str] = ..., entry_kinds: _Optional[_Iterable[str]] = ...) -> None: ...

class ReleaseRoleRequest(_message.Message):
    __slots__ = ("project", "name", "session", "token", "epoch")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    SESSION_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    project: str
    name: str
    session: str
    token: str
    epoch: int
    def __init__(self, project: _Optional[str] = ..., name: _Optional[str] = ..., session: _Optional[str] = ..., token: _Optional[str] = ..., epoch: _Optional[int] = ...) -> None: ...

class ReleaseRoleResponse(_message.Message):
    __slots__ = ("role",)
    ROLE_FIELD_NUMBER: _ClassVar[int]
    role: Role
    def __init__(self, role: _Optional[_Union[Role, _Mapping]] = ...) -> None: ...

class TakeOverRoleRequest(_message.Message):
    __slots__ = ("claim", "reason")
    CLAIM_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    claim: ClaimRoleRequest
    reason: str
    def __init__(self, claim: _Optional[_Union[ClaimRoleRequest, _Mapping]] = ..., reason: _Optional[str] = ...) -> None: ...

class TakeOverRoleResponse(_message.Message):
    __slots__ = ("role", "from_session", "token")
    ROLE_FIELD_NUMBER: _ClassVar[int]
    FROM_SESSION_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    role: Role
    from_session: str
    token: str
    def __init__(self, role: _Optional[_Union[Role, _Mapping]] = ..., from_session: _Optional[str] = ..., token: _Optional[str] = ...) -> None: ...

class NoteRoleRequest(_message.Message):
    __slots__ = ("project", "name", "session", "epoch", "kind", "key", "text", "why", "refs", "state", "blocked_on", "task_id", "token", "standing", "when", "said", "scope", "expires_at", "check")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    SESSION_FIELD_NUMBER: _ClassVar[int]
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    KEY_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    WHY_FIELD_NUMBER: _ClassVar[int]
    REFS_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    BLOCKED_ON_FIELD_NUMBER: _ClassVar[int]
    TASK_ID_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    STANDING_FIELD_NUMBER: _ClassVar[int]
    WHEN_FIELD_NUMBER: _ClassVar[int]
    SAID_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    CHECK_FIELD_NUMBER: _ClassVar[int]
    project: str
    name: str
    session: str
    epoch: int
    kind: str
    key: str
    text: str
    why: str
    refs: _containers.RepeatedCompositeFieldContainer[RoleRef]
    state: str
    blocked_on: str
    task_id: str
    token: str
    standing: str
    when: RoleWhen
    said: str
    scope: str
    expires_at: _timestamp_pb2.Timestamp
    check: str
    def __init__(self, project: _Optional[str] = ..., name: _Optional[str] = ..., session: _Optional[str] = ..., epoch: _Optional[int] = ..., kind: _Optional[str] = ..., key: _Optional[str] = ..., text: _Optional[str] = ..., why: _Optional[str] = ..., refs: _Optional[_Iterable[_Union[RoleRef, _Mapping]]] = ..., state: _Optional[str] = ..., blocked_on: _Optional[str] = ..., task_id: _Optional[str] = ..., token: _Optional[str] = ..., standing: _Optional[str] = ..., when: _Optional[_Union[RoleWhen, _Mapping]] = ..., said: _Optional[str] = ..., scope: _Optional[str] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., check: _Optional[str] = ...) -> None: ...

class NoteRoleResponse(_message.Message):
    __slots__ = ("entry", "masked")
    ENTRY_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    entry: RoleEntry
    masked: bool
    def __init__(self, entry: _Optional[_Union[RoleEntry, _Mapping]] = ..., masked: _Optional[bool] = ...) -> None: ...

class GetRoleRequest(_message.Message):
    __slots__ = ("project", "name", "subtree", "token", "include_private")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    SUBTREE_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_PRIVATE_FIELD_NUMBER: _ClassVar[int]
    project: str
    name: str
    subtree: bool
    token: str
    include_private: bool
    def __init__(self, project: _Optional[str] = ..., name: _Optional[str] = ..., subtree: _Optional[bool] = ..., token: _Optional[str] = ..., include_private: _Optional[bool] = ...) -> None: ...

class ForgetRoleNotesRequest(_message.Message):
    __slots__ = ("project", "name", "key", "token", "epoch", "include_private")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    KEY_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_PRIVATE_FIELD_NUMBER: _ClassVar[int]
    project: str
    name: str
    key: str
    token: str
    epoch: int
    include_private: bool
    def __init__(self, project: _Optional[str] = ..., name: _Optional[str] = ..., key: _Optional[str] = ..., token: _Optional[str] = ..., epoch: _Optional[int] = ..., include_private: _Optional[bool] = ...) -> None: ...

class ForgetRoleNotesResponse(_message.Message):
    __slots__ = ("forgotten", "kinds", "in_file_since")
    FORGOTTEN_FIELD_NUMBER: _ClassVar[int]
    KINDS_FIELD_NUMBER: _ClassVar[int]
    IN_FILE_SINCE_FIELD_NUMBER: _ClassVar[int]
    forgotten: int
    kinds: _containers.RepeatedCompositeFieldContainer[RoleKindCount]
    in_file_since: _timestamp_pb2.Timestamp
    def __init__(self, forgotten: _Optional[int] = ..., kinds: _Optional[_Iterable[_Union[RoleKindCount, _Mapping]]] = ..., in_file_since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class RoleKindCount(_message.Message):
    __slots__ = ("kind", "count")
    KIND_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    kind: str
    count: int
    def __init__(self, kind: _Optional[str] = ..., count: _Optional[int] = ...) -> None: ...

class GetRoleResponse(_message.Message):
    __slots__ = ("role", "summary")
    ROLE_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    role: Role
    summary: str
    def __init__(self, role: _Optional[_Union[Role, _Mapping]] = ..., summary: _Optional[str] = ...) -> None: ...
