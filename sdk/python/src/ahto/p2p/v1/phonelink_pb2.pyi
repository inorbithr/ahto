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

class PhoneOwn(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PHONE_OWN_UNSPECIFIED: _ClassVar[PhoneOwn]
    PHONE_OWN_YES: _ClassVar[PhoneOwn]
    PHONE_OWN_NO: _ClassVar[PhoneOwn]
    PHONE_OWN_UNDECIDED: _ClassVar[PhoneOwn]

class PhoneState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PHONE_STATE_UNSPECIFIED: _ClassVar[PhoneState]
    PHONE_STATE_CONNECTED: _ClassVar[PhoneState]
    PHONE_STATE_DISCONNECTED: _ClassVar[PhoneState]
    PHONE_STATE_REVOKED: _ClassVar[PhoneState]

class PhoneAnswerStatus(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PHONE_ANSWER_STATUS_UNSPECIFIED: _ClassVar[PhoneAnswerStatus]
    PHONE_ANSWER_STATUS_ACCEPTED: _ClassVar[PhoneAnswerStatus]
    PHONE_ANSWER_STATUS_REFUSED: _ClassVar[PhoneAnswerStatus]

class PhoneSigner(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PHONE_SIGNER_UNSPECIFIED: _ClassVar[PhoneSigner]
    PHONE_SIGNER_P256_RAW: _ClassVar[PhoneSigner]
    PHONE_SIGNER_WEBAUTHN: _ClassVar[PhoneSigner]

class TerminalEnd(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    TERMINAL_END_UNSPECIFIED: _ClassVar[TerminalEnd]
    TERMINAL_END_UNSHARED: _ClassVar[TerminalEnd]
    TERMINAL_END_CLOSED: _ClassVar[TerminalEnd]
    TERMINAL_END_STOPPED: _ClassVar[TerminalEnd]
    TERMINAL_END_SLOW: _ClassVar[TerminalEnd]
    TERMINAL_END_REVOKED: _ClassVar[TerminalEnd]
    TERMINAL_END_EXPIRED: _ClassVar[TerminalEnd]
    TERMINAL_END_DISABLED: _ClassVar[TerminalEnd]
    TERMINAL_END_PHONE_LIMIT: _ClassVar[TerminalEnd]
    TERMINAL_END_NETWORK_LIMIT: _ClassVar[TerminalEnd]
    TERMINAL_END_ALREADY_OPEN: _ClassVar[TerminalEnd]
    TERMINAL_END_NOT_OWN_PHONE: _ClassVar[TerminalEnd]

class AgentState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    AGENT_STATE_UNSPECIFIED: _ClassVar[AgentState]
    AGENT_STATE_WORKING: _ClassVar[AgentState]
    AGENT_STATE_IDLE: _ClassVar[AgentState]
    AGENT_STATE_HELD: _ClassVar[AgentState]
    AGENT_STATE_ASKING: _ClassVar[AgentState]

class PhoneRequestKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PHONE_REQUEST_KIND_UNSPECIFIED: _ClassVar[PhoneRequestKind]
    PHONE_REQUEST_KIND_START_WORKFLOW: _ClassVar[PhoneRequestKind]
    PHONE_REQUEST_KIND_NEW_AGENT: _ClassVar[PhoneRequestKind]
    PHONE_REQUEST_KIND_SEND_TEXT: _ClassVar[PhoneRequestKind]
    PHONE_REQUEST_KIND_ARTIFACT_COMMENT: _ClassVar[PhoneRequestKind]

class PhoneRequestStatus(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PHONE_REQUEST_STATUS_UNSPECIFIED: _ClassVar[PhoneRequestStatus]
    PHONE_REQUEST_STATUS_QUEUED: _ClassVar[PhoneRequestStatus]
    PHONE_REQUEST_STATUS_DONE: _ClassVar[PhoneRequestStatus]
    PHONE_REQUEST_STATUS_REFUSED: _ClassVar[PhoneRequestStatus]
    PHONE_REQUEST_STATUS_EXPIRED: _ClassVar[PhoneRequestStatus]
PHONE_OWN_UNSPECIFIED: PhoneOwn
PHONE_OWN_YES: PhoneOwn
PHONE_OWN_NO: PhoneOwn
PHONE_OWN_UNDECIDED: PhoneOwn
PHONE_STATE_UNSPECIFIED: PhoneState
PHONE_STATE_CONNECTED: PhoneState
PHONE_STATE_DISCONNECTED: PhoneState
PHONE_STATE_REVOKED: PhoneState
PHONE_ANSWER_STATUS_UNSPECIFIED: PhoneAnswerStatus
PHONE_ANSWER_STATUS_ACCEPTED: PhoneAnswerStatus
PHONE_ANSWER_STATUS_REFUSED: PhoneAnswerStatus
PHONE_SIGNER_UNSPECIFIED: PhoneSigner
PHONE_SIGNER_P256_RAW: PhoneSigner
PHONE_SIGNER_WEBAUTHN: PhoneSigner
TERMINAL_END_UNSPECIFIED: TerminalEnd
TERMINAL_END_UNSHARED: TerminalEnd
TERMINAL_END_CLOSED: TerminalEnd
TERMINAL_END_STOPPED: TerminalEnd
TERMINAL_END_SLOW: TerminalEnd
TERMINAL_END_REVOKED: TerminalEnd
TERMINAL_END_EXPIRED: TerminalEnd
TERMINAL_END_DISABLED: TerminalEnd
TERMINAL_END_PHONE_LIMIT: TerminalEnd
TERMINAL_END_NETWORK_LIMIT: TerminalEnd
TERMINAL_END_ALREADY_OPEN: TerminalEnd
TERMINAL_END_NOT_OWN_PHONE: TerminalEnd
AGENT_STATE_UNSPECIFIED: AgentState
AGENT_STATE_WORKING: AgentState
AGENT_STATE_IDLE: AgentState
AGENT_STATE_HELD: AgentState
AGENT_STATE_ASKING: AgentState
PHONE_REQUEST_KIND_UNSPECIFIED: PhoneRequestKind
PHONE_REQUEST_KIND_START_WORKFLOW: PhoneRequestKind
PHONE_REQUEST_KIND_NEW_AGENT: PhoneRequestKind
PHONE_REQUEST_KIND_SEND_TEXT: PhoneRequestKind
PHONE_REQUEST_KIND_ARTIFACT_COMMENT: PhoneRequestKind
PHONE_REQUEST_STATUS_UNSPECIFIED: PhoneRequestStatus
PHONE_REQUEST_STATUS_QUEUED: PhoneRequestStatus
PHONE_REQUEST_STATUS_DONE: PhoneRequestStatus
PHONE_REQUEST_STATUS_REFUSED: PhoneRequestStatus
PHONE_REQUEST_STATUS_EXPIRED: PhoneRequestStatus

class PublishItemsRequest(_message.Message):
    __slots__ = ("network", "seq", "snapshot", "upserts", "resolved_ids", "paired_peers", "resolved", "own_phones")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    SNAPSHOT_FIELD_NUMBER: _ClassVar[int]
    UPSERTS_FIELD_NUMBER: _ClassVar[int]
    RESOLVED_IDS_FIELD_NUMBER: _ClassVar[int]
    PAIRED_PEERS_FIELD_NUMBER: _ClassVar[int]
    RESOLVED_FIELD_NUMBER: _ClassVar[int]
    OWN_PHONES_FIELD_NUMBER: _ClassVar[int]
    network: str
    seq: int
    snapshot: bool
    upserts: _containers.RepeatedCompositeFieldContainer[PhoneItem]
    resolved_ids: _containers.RepeatedScalarFieldContainer[str]
    paired_peers: _containers.RepeatedScalarFieldContainer[str]
    resolved: _containers.RepeatedCompositeFieldContainer[ResolvedItem]
    own_phones: OwnPhones
    def __init__(self, network: _Optional[str] = ..., seq: _Optional[int] = ..., snapshot: _Optional[bool] = ..., upserts: _Optional[_Iterable[_Union[PhoneItem, _Mapping]]] = ..., resolved_ids: _Optional[_Iterable[str]] = ..., paired_peers: _Optional[_Iterable[str]] = ..., resolved: _Optional[_Iterable[_Union[ResolvedItem, _Mapping]]] = ..., own_phones: _Optional[_Union[OwnPhones, _Mapping]] = ...) -> None: ...

class OwnPhones(_message.Message):
    __slots__ = ("peers", "undecided")
    PEERS_FIELD_NUMBER: _ClassVar[int]
    UNDECIDED_FIELD_NUMBER: _ClassVar[int]
    peers: _containers.RepeatedScalarFieldContainer[str]
    undecided: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, peers: _Optional[_Iterable[str]] = ..., undecided: _Optional[_Iterable[str]] = ...) -> None: ...

class PhoneOwnUpdate(_message.Message):
    __slots__ = ("own",)
    OWN_FIELD_NUMBER: _ClassVar[int]
    own: PhoneOwn
    def __init__(self, own: _Optional[_Union[PhoneOwn, str]] = ...) -> None: ...

class ResolvedItem(_message.Message):
    __slots__ = ("id", "why", "replaced_by")
    ID_FIELD_NUMBER: _ClassVar[int]
    WHY_FIELD_NUMBER: _ClassVar[int]
    REPLACED_BY_FIELD_NUMBER: _ClassVar[int]
    id: str
    why: str
    replaced_by: str
    def __init__(self, id: _Optional[str] = ..., why: _Optional[str] = ..., replaced_by: _Optional[str] = ...) -> None: ...

class PublishItemsResponse(_message.Message):
    __slots__ = ("accepted_seq", "phones_reached", "refused")
    ACCEPTED_SEQ_FIELD_NUMBER: _ClassVar[int]
    PHONES_REACHED_FIELD_NUMBER: _ClassVar[int]
    REFUSED_FIELD_NUMBER: _ClassVar[int]
    accepted_seq: int
    phones_reached: int
    refused: _containers.RepeatedCompositeFieldContainer[RefusedItem]
    def __init__(self, accepted_seq: _Optional[int] = ..., phones_reached: _Optional[int] = ..., refused: _Optional[_Iterable[_Union[RefusedItem, _Mapping]]] = ...) -> None: ...

class RefusedItem(_message.Message):
    __slots__ = ("id", "reason")
    ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    id: str
    reason: str
    def __init__(self, id: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class WatchLinkRequest(_message.Message):
    __slots__ = ("network", "install_id", "version")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    INSTALL_ID_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    network: str
    install_id: str
    version: str
    def __init__(self, network: _Optional[str] = ..., install_id: _Optional[str] = ..., version: _Optional[str] = ...) -> None: ...

class WatchLinkResponse(_message.Message):
    __slots__ = ("hello", "detail_requested", "answer_received", "peer_changed", "terminal_requested", "terminal_released", "request_received", "view_requested", "view_released")
    HELLO_FIELD_NUMBER: _ClassVar[int]
    DETAIL_REQUESTED_FIELD_NUMBER: _ClassVar[int]
    ANSWER_RECEIVED_FIELD_NUMBER: _ClassVar[int]
    PEER_CHANGED_FIELD_NUMBER: _ClassVar[int]
    TERMINAL_REQUESTED_FIELD_NUMBER: _ClassVar[int]
    TERMINAL_RELEASED_FIELD_NUMBER: _ClassVar[int]
    REQUEST_RECEIVED_FIELD_NUMBER: _ClassVar[int]
    VIEW_REQUESTED_FIELD_NUMBER: _ClassVar[int]
    VIEW_RELEASED_FIELD_NUMBER: _ClassVar[int]
    hello: WatchLinkHello
    detail_requested: DetailRequested
    answer_received: AnswerReceived
    peer_changed: PhonePeerChanged
    terminal_requested: TerminalRequested
    terminal_released: TerminalReleased
    request_received: AnswerReceived
    view_requested: ViewRequested
    view_released: ViewReleased
    def __init__(self, hello: _Optional[_Union[WatchLinkHello, _Mapping]] = ..., detail_requested: _Optional[_Union[DetailRequested, _Mapping]] = ..., answer_received: _Optional[_Union[AnswerReceived, _Mapping]] = ..., peer_changed: _Optional[_Union[PhonePeerChanged, _Mapping]] = ..., terminal_requested: _Optional[_Union[TerminalRequested, _Mapping]] = ..., terminal_released: _Optional[_Union[TerminalReleased, _Mapping]] = ..., request_received: _Optional[_Union[AnswerReceived, _Mapping]] = ..., view_requested: _Optional[_Union[ViewRequested, _Mapping]] = ..., view_released: _Optional[_Union[ViewReleased, _Mapping]] = ...) -> None: ...

class TerminalRequested(_message.Message):
    __slots__ = ("request_id", "terminal_id", "from_peer", "name")
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    TERMINAL_ID_FIELD_NUMBER: _ClassVar[int]
    FROM_PEER_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    terminal_id: str
    from_peer: str
    name: str
    def __init__(self, request_id: _Optional[str] = ..., terminal_id: _Optional[str] = ..., from_peer: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class TerminalReleased(_message.Message):
    __slots__ = ("request_id", "end")
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    END_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    end: TerminalEnd
    def __init__(self, request_id: _Optional[str] = ..., end: _Optional[_Union[TerminalEnd, str]] = ...) -> None: ...

class WatchLinkHello(_message.Message):
    __slots__ = ("gateway_peer_id", "network", "node_time")
    GATEWAY_PEER_ID_FIELD_NUMBER: _ClassVar[int]
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    NODE_TIME_FIELD_NUMBER: _ClassVar[int]
    gateway_peer_id: str
    network: str
    node_time: _timestamp_pb2.Timestamp
    def __init__(self, gateway_peer_id: _Optional[str] = ..., network: _Optional[str] = ..., node_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class DetailRequested(_message.Message):
    __slots__ = ("request_id", "item_id", "from_peer")
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    ITEM_ID_FIELD_NUMBER: _ClassVar[int]
    FROM_PEER_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    item_id: str
    from_peer: str
    def __init__(self, request_id: _Optional[str] = ..., item_id: _Optional[str] = ..., from_peer: _Optional[str] = ...) -> None: ...

class AnswerReceived(_message.Message):
    __slots__ = ("from_peer", "answer_frame", "received", "relayed", "answer_id")
    FROM_PEER_FIELD_NUMBER: _ClassVar[int]
    ANSWER_FRAME_FIELD_NUMBER: _ClassVar[int]
    RECEIVED_FIELD_NUMBER: _ClassVar[int]
    RELAYED_FIELD_NUMBER: _ClassVar[int]
    ANSWER_ID_FIELD_NUMBER: _ClassVar[int]
    from_peer: str
    answer_frame: bytes
    received: _timestamp_pb2.Timestamp
    relayed: bool
    answer_id: str
    def __init__(self, from_peer: _Optional[str] = ..., answer_frame: _Optional[bytes] = ..., received: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., relayed: _Optional[bool] = ..., answer_id: _Optional[str] = ...) -> None: ...

class PhonePeerChanged(_message.Message):
    __slots__ = ("peer_id", "name", "state", "relayed", "language")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    RELAYED_FIELD_NUMBER: _ClassVar[int]
    LANGUAGE_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    name: str
    state: PhoneState
    relayed: bool
    language: str
    def __init__(self, peer_id: _Optional[str] = ..., name: _Optional[str] = ..., state: _Optional[_Union[PhoneState, str]] = ..., relayed: _Optional[bool] = ..., language: _Optional[str] = ...) -> None: ...

class PublishDetailRequest(_message.Message):
    __slots__ = ("network", "request_id", "item_id", "detail", "refused")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    ITEM_ID_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    REFUSED_FIELD_NUMBER: _ClassVar[int]
    network: str
    request_id: str
    item_id: str
    detail: PhoneDetail
    refused: str
    def __init__(self, network: _Optional[str] = ..., request_id: _Optional[str] = ..., item_id: _Optional[str] = ..., detail: _Optional[_Union[PhoneDetail, _Mapping]] = ..., refused: _Optional[str] = ...) -> None: ...

class PublishDetailResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ResolveAnswerRequest(_message.Message):
    __slots__ = ("network", "answer_id", "from_peer", "status", "reason")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    ANSWER_ID_FIELD_NUMBER: _ClassVar[int]
    FROM_PEER_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    network: str
    answer_id: str
    from_peer: str
    status: PhoneAnswerStatus
    reason: str
    def __init__(self, network: _Optional[str] = ..., answer_id: _Optional[str] = ..., from_peer: _Optional[str] = ..., status: _Optional[_Union[PhoneAnswerStatus, str]] = ..., reason: _Optional[str] = ...) -> None: ...

class ResolveAnswerResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListPhonesRequest(_message.Message):
    __slots__ = ("network",)
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    network: str
    def __init__(self, network: _Optional[str] = ...) -> None: ...

class ListPhonesResponse(_message.Message):
    __slots__ = ("phones",)
    PHONES_FIELD_NUMBER: _ClassVar[int]
    phones: _containers.RepeatedCompositeFieldContainer[PhonePeer]
    def __init__(self, phones: _Optional[_Iterable[_Union[PhonePeer, _Mapping]]] = ...) -> None: ...

class PhonePeer(_message.Message):
    __slots__ = ("peer_id", "name", "device_kind", "connected", "relayed", "rtt_ms", "last_seen")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    DEVICE_KIND_FIELD_NUMBER: _ClassVar[int]
    CONNECTED_FIELD_NUMBER: _ClassVar[int]
    RELAYED_FIELD_NUMBER: _ClassVar[int]
    RTT_MS_FIELD_NUMBER: _ClassVar[int]
    LAST_SEEN_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    name: str
    device_kind: str
    connected: bool
    relayed: bool
    rtt_ms: int
    last_seen: _timestamp_pb2.Timestamp
    def __init__(self, peer_id: _Optional[str] = ..., name: _Optional[str] = ..., device_kind: _Optional[str] = ..., connected: _Optional[bool] = ..., relayed: _Optional[bool] = ..., rtt_ms: _Optional[int] = ..., last_seen: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class PhoneItem(_message.Message):
    __slots__ = ("id", "kind", "level", "project", "tab", "title", "line", "since", "count", "deadline", "deadline_action", "answers", "has_detail", "machine", "agent", "agent_id")
    ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    TAB_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    DEADLINE_FIELD_NUMBER: _ClassVar[int]
    DEADLINE_ACTION_FIELD_NUMBER: _ClassVar[int]
    ANSWERS_FIELD_NUMBER: _ClassVar[int]
    HAS_DETAIL_FIELD_NUMBER: _ClassVar[int]
    MACHINE_FIELD_NUMBER: _ClassVar[int]
    AGENT_FIELD_NUMBER: _ClassVar[int]
    AGENT_ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    kind: str
    level: str
    project: str
    tab: str
    title: str
    line: str
    since: _timestamp_pb2.Timestamp
    count: int
    deadline: _timestamp_pb2.Timestamp
    deadline_action: str
    answers: _containers.RepeatedCompositeFieldContainer[PhoneAnswerOption]
    has_detail: bool
    machine: str
    agent: str
    agent_id: str
    def __init__(self, id: _Optional[str] = ..., kind: _Optional[str] = ..., level: _Optional[str] = ..., project: _Optional[str] = ..., tab: _Optional[str] = ..., title: _Optional[str] = ..., line: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., count: _Optional[int] = ..., deadline: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., deadline_action: _Optional[str] = ..., answers: _Optional[_Iterable[_Union[PhoneAnswerOption, _Mapping]]] = ..., has_detail: _Optional[bool] = ..., machine: _Optional[str] = ..., agent: _Optional[str] = ..., agent_id: _Optional[str] = ...) -> None: ...

class PhoneAnswerOption(_message.Message):
    __slots__ = ("code", "label")
    CODE_FIELD_NUMBER: _ClassVar[int]
    LABEL_FIELD_NUMBER: _ClassVar[int]
    code: str
    label: str
    def __init__(self, code: _Optional[str] = ..., label: _Optional[str] = ...) -> None: ...

class PhoneDetail(_message.Message):
    __slots__ = ("item_id", "hash", "canonical", "expires_at")
    ITEM_ID_FIELD_NUMBER: _ClassVar[int]
    HASH_FIELD_NUMBER: _ClassVar[int]
    CANONICAL_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    item_id: str
    hash: str
    canonical: bytes
    expires_at: int
    def __init__(self, item_id: _Optional[str] = ..., hash: _Optional[str] = ..., canonical: _Optional[bytes] = ..., expires_at: _Optional[int] = ...) -> None: ...

class PhoneAnswer(_message.Message):
    __slots__ = ("item_id", "answer_id", "signed", "signature", "signer", "edit", "assertion")
    ITEM_ID_FIELD_NUMBER: _ClassVar[int]
    ANSWER_ID_FIELD_NUMBER: _ClassVar[int]
    SIGNED_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    SIGNER_FIELD_NUMBER: _ClassVar[int]
    EDIT_FIELD_NUMBER: _ClassVar[int]
    ASSERTION_FIELD_NUMBER: _ClassVar[int]
    item_id: str
    answer_id: str
    signed: bytes
    signature: bytes
    signer: PhoneSigner
    edit: bytes
    assertion: bytes
    def __init__(self, item_id: _Optional[str] = ..., answer_id: _Optional[str] = ..., signed: _Optional[bytes] = ..., signature: _Optional[bytes] = ..., signer: _Optional[_Union[PhoneSigner, str]] = ..., edit: _Optional[bytes] = ..., assertion: _Optional[bytes] = ...) -> None: ...

class ItemsUpdate(_message.Message):
    __slots__ = ("seq", "snapshot", "upserts", "resolved_ids", "resolved")
    SEQ_FIELD_NUMBER: _ClassVar[int]
    SNAPSHOT_FIELD_NUMBER: _ClassVar[int]
    UPSERTS_FIELD_NUMBER: _ClassVar[int]
    RESOLVED_IDS_FIELD_NUMBER: _ClassVar[int]
    RESOLVED_FIELD_NUMBER: _ClassVar[int]
    seq: int
    snapshot: bool
    upserts: _containers.RepeatedCompositeFieldContainer[PhoneItem]
    resolved_ids: _containers.RepeatedScalarFieldContainer[str]
    resolved: _containers.RepeatedCompositeFieldContainer[ResolvedItem]
    def __init__(self, seq: _Optional[int] = ..., snapshot: _Optional[bool] = ..., upserts: _Optional[_Iterable[_Union[PhoneItem, _Mapping]]] = ..., resolved_ids: _Optional[_Iterable[str]] = ..., resolved: _Optional[_Iterable[_Union[ResolvedItem, _Mapping]]] = ...) -> None: ...

class PublishAgentsRequest(_message.Message):
    __slots__ = ("network", "agents")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    AGENTS_FIELD_NUMBER: _ClassVar[int]
    network: str
    agents: _containers.RepeatedCompositeFieldContainer[PhoneAgent]
    def __init__(self, network: _Optional[str] = ..., agents: _Optional[_Iterable[_Union[PhoneAgent, _Mapping]]] = ...) -> None: ...

class PublishAgentsResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class PublishStatusRequest(_message.Message):
    __slots__ = ("network", "status")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    network: str
    status: PhoneStatus
    def __init__(self, network: _Optional[str] = ..., status: _Optional[_Union[PhoneStatus, _Mapping]] = ...) -> None: ...

class PublishStatusResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class PublishSharesRequest(_message.Message):
    __slots__ = ("network", "terminals")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    TERMINALS_FIELD_NUMBER: _ClassVar[int]
    network: str
    terminals: _containers.RepeatedCompositeFieldContainer[PhoneTerminal]
    def __init__(self, network: _Optional[str] = ..., terminals: _Optional[_Iterable[_Union[PhoneTerminal, _Mapping]]] = ...) -> None: ...

class PublishSharesResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class PhoneTerminal(_message.Message):
    __slots__ = ("terminal_id", "title", "agent_id", "expires_ms", "may_type")
    TERMINAL_ID_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    AGENT_ID_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_MS_FIELD_NUMBER: _ClassVar[int]
    MAY_TYPE_FIELD_NUMBER: _ClassVar[int]
    terminal_id: str
    title: str
    agent_id: str
    expires_ms: int
    may_type: bool
    def __init__(self, terminal_id: _Optional[str] = ..., title: _Optional[str] = ..., agent_id: _Optional[str] = ..., expires_ms: _Optional[int] = ..., may_type: _Optional[bool] = ...) -> None: ...

class PushTerminalFrameRequest(_message.Message):
    __slots__ = ("network", "frame", "terminal_id")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    FRAME_FIELD_NUMBER: _ClassVar[int]
    TERMINAL_ID_FIELD_NUMBER: _ClassVar[int]
    network: str
    frame: TerminalFrame
    terminal_id: str
    def __init__(self, network: _Optional[str] = ..., frame: _Optional[_Union[TerminalFrame, _Mapping]] = ..., terminal_id: _Optional[str] = ...) -> None: ...

class PushTerminalFrameResponse(_message.Message):
    __slots__ = ("accepted", "ended")
    ACCEPTED_FIELD_NUMBER: _ClassVar[int]
    ENDED_FIELD_NUMBER: _ClassVar[int]
    accepted: bool
    ended: TerminalEnd
    def __init__(self, accepted: _Optional[bool] = ..., ended: _Optional[_Union[TerminalEnd, str]] = ...) -> None: ...

class TerminalFrame(_message.Message):
    __slots__ = ("terminal_id", "request_id", "seq", "data", "snapshot", "cols", "rows", "end")
    TERMINAL_ID_FIELD_NUMBER: _ClassVar[int]
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    SNAPSHOT_FIELD_NUMBER: _ClassVar[int]
    COLS_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    END_FIELD_NUMBER: _ClassVar[int]
    terminal_id: str
    request_id: str
    seq: int
    data: bytes
    snapshot: bool
    cols: int
    rows: int
    end: TerminalEnd
    def __init__(self, terminal_id: _Optional[str] = ..., request_id: _Optional[str] = ..., seq: _Optional[int] = ..., data: _Optional[bytes] = ..., snapshot: _Optional[bool] = ..., cols: _Optional[int] = ..., rows: _Optional[int] = ..., end: _Optional[_Union[TerminalEnd, str]] = ...) -> None: ...

class TerminalOpen(_message.Message):
    __slots__ = ("terminal_id",)
    TERMINAL_ID_FIELD_NUMBER: _ClassVar[int]
    terminal_id: str
    def __init__(self, terminal_id: _Optional[str] = ...) -> None: ...

class TerminalClose(_message.Message):
    __slots__ = ("request_id",)
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    def __init__(self, request_id: _Optional[str] = ...) -> None: ...

class PhoneTerminals(_message.Message):
    __slots__ = ("terminals", "publisher_peer_id")
    TERMINALS_FIELD_NUMBER: _ClassVar[int]
    PUBLISHER_PEER_ID_FIELD_NUMBER: _ClassVar[int]
    terminals: _containers.RepeatedCompositeFieldContainer[PhoneTerminal]
    publisher_peer_id: str
    def __init__(self, terminals: _Optional[_Iterable[_Union[PhoneTerminal, _Mapping]]] = ..., publisher_peer_id: _Optional[str] = ...) -> None: ...

class PhoneViews(_message.Message):
    __slots__ = ("network", "views")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    VIEWS_FIELD_NUMBER: _ClassVar[int]
    network: str
    views: _containers.RepeatedCompositeFieldContainer[PhoneView]
    def __init__(self, network: _Optional[str] = ..., views: _Optional[_Iterable[_Union[PhoneView, _Mapping]]] = ...) -> None: ...

class PhoneView(_message.Message):
    __slots__ = ("id", "kind", "agent_id", "title", "project", "line", "line_ms", "can_write", "why_not")
    ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    AGENT_ID_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    LINE_MS_FIELD_NUMBER: _ClassVar[int]
    CAN_WRITE_FIELD_NUMBER: _ClassVar[int]
    WHY_NOT_FIELD_NUMBER: _ClassVar[int]
    id: str
    kind: str
    agent_id: str
    title: str
    project: str
    line: str
    line_ms: int
    can_write: bool
    why_not: str
    def __init__(self, id: _Optional[str] = ..., kind: _Optional[str] = ..., agent_id: _Optional[str] = ..., title: _Optional[str] = ..., project: _Optional[str] = ..., line: _Optional[str] = ..., line_ms: _Optional[int] = ..., can_write: _Optional[bool] = ..., why_not: _Optional[str] = ...) -> None: ...

class PhoneViewOpen(_message.Message):
    __slots__ = ("request_id", "view_id", "live", "before", "after", "item")
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    VIEW_ID_FIELD_NUMBER: _ClassVar[int]
    LIVE_FIELD_NUMBER: _ClassVar[int]
    BEFORE_FIELD_NUMBER: _ClassVar[int]
    AFTER_FIELD_NUMBER: _ClassVar[int]
    ITEM_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    view_id: str
    live: bool
    before: str
    after: str
    item: str
    def __init__(self, request_id: _Optional[str] = ..., view_id: _Optional[str] = ..., live: _Optional[bool] = ..., before: _Optional[str] = ..., after: _Optional[str] = ..., item: _Optional[str] = ...) -> None: ...

class PhoneViewClose(_message.Message):
    __slots__ = ("request_id",)
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    def __init__(self, request_id: _Optional[str] = ...) -> None: ...

class PhoneViewPart(_message.Message):
    __slots__ = ("view_id", "request_id", "seq", "data", "end")
    VIEW_ID_FIELD_NUMBER: _ClassVar[int]
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    END_FIELD_NUMBER: _ClassVar[int]
    view_id: str
    request_id: str
    seq: int
    data: bytes
    end: TerminalEnd
    def __init__(self, view_id: _Optional[str] = ..., request_id: _Optional[str] = ..., seq: _Optional[int] = ..., data: _Optional[bytes] = ..., end: _Optional[_Union[TerminalEnd, str]] = ...) -> None: ...

class PublishViewsRequest(_message.Message):
    __slots__ = ("network", "views", "phones")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    VIEWS_FIELD_NUMBER: _ClassVar[int]
    PHONES_FIELD_NUMBER: _ClassVar[int]
    network: str
    views: _containers.RepeatedCompositeFieldContainer[PhoneView]
    phones: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, network: _Optional[str] = ..., views: _Optional[_Iterable[_Union[PhoneView, _Mapping]]] = ..., phones: _Optional[_Iterable[str]] = ...) -> None: ...

class PublishViewsResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class PushViewPartRequest(_message.Message):
    __slots__ = ("network", "part", "view_id")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PART_FIELD_NUMBER: _ClassVar[int]
    VIEW_ID_FIELD_NUMBER: _ClassVar[int]
    network: str
    part: PhoneViewPart
    view_id: str
    def __init__(self, network: _Optional[str] = ..., part: _Optional[_Union[PhoneViewPart, _Mapping]] = ..., view_id: _Optional[str] = ...) -> None: ...

class PushViewPartResponse(_message.Message):
    __slots__ = ("accepted", "ended")
    ACCEPTED_FIELD_NUMBER: _ClassVar[int]
    ENDED_FIELD_NUMBER: _ClassVar[int]
    accepted: bool
    ended: TerminalEnd
    def __init__(self, accepted: _Optional[bool] = ..., ended: _Optional[_Union[TerminalEnd, str]] = ...) -> None: ...

class ViewRequested(_message.Message):
    __slots__ = ("request_id", "view_id", "live", "before", "after", "item", "from_peer", "relayed")
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    VIEW_ID_FIELD_NUMBER: _ClassVar[int]
    LIVE_FIELD_NUMBER: _ClassVar[int]
    BEFORE_FIELD_NUMBER: _ClassVar[int]
    AFTER_FIELD_NUMBER: _ClassVar[int]
    ITEM_FIELD_NUMBER: _ClassVar[int]
    FROM_PEER_FIELD_NUMBER: _ClassVar[int]
    RELAYED_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    view_id: str
    live: bool
    before: str
    after: str
    item: str
    from_peer: str
    relayed: bool
    def __init__(self, request_id: _Optional[str] = ..., view_id: _Optional[str] = ..., live: _Optional[bool] = ..., before: _Optional[str] = ..., after: _Optional[str] = ..., item: _Optional[str] = ..., from_peer: _Optional[str] = ..., relayed: _Optional[bool] = ...) -> None: ...

class ViewReleased(_message.Message):
    __slots__ = ("request_id", "end")
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    END_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    end: TerminalEnd
    def __init__(self, request_id: _Optional[str] = ..., end: _Optional[_Union[TerminalEnd, str]] = ...) -> None: ...

class PhoneAgent(_message.Message):
    __slots__ = ("id", "name", "machine", "project", "state", "since_ms", "terminal_id", "harness", "model")
    ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    MACHINE_FIELD_NUMBER: _ClassVar[int]
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    SINCE_MS_FIELD_NUMBER: _ClassVar[int]
    TERMINAL_ID_FIELD_NUMBER: _ClassVar[int]
    HARNESS_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    id: str
    name: str
    machine: str
    project: str
    state: AgentState
    since_ms: int
    terminal_id: str
    harness: str
    model: str
    def __init__(self, id: _Optional[str] = ..., name: _Optional[str] = ..., machine: _Optional[str] = ..., project: _Optional[str] = ..., state: _Optional[_Union[AgentState, str]] = ..., since_ms: _Optional[int] = ..., terminal_id: _Optional[str] = ..., harness: _Optional[str] = ..., model: _Optional[str] = ...) -> None: ...

class PhoneStatus(_message.Message):
    __slots__ = ("state", "line", "since_ms")
    STATE_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    SINCE_MS_FIELD_NUMBER: _ClassVar[int]
    state: str
    line: str
    since_ms: int
    def __init__(self, state: _Optional[str] = ..., line: _Optional[str] = ..., since_ms: _Optional[int] = ...) -> None: ...

class AgentsUpdate(_message.Message):
    __slots__ = ("agents", "publisher_peer_id")
    AGENTS_FIELD_NUMBER: _ClassVar[int]
    PUBLISHER_PEER_ID_FIELD_NUMBER: _ClassVar[int]
    agents: _containers.RepeatedCompositeFieldContainer[PhoneAgent]
    publisher_peer_id: str
    def __init__(self, agents: _Optional[_Iterable[_Union[PhoneAgent, _Mapping]]] = ..., publisher_peer_id: _Optional[str] = ...) -> None: ...

class StatusUpdate(_message.Message):
    __slots__ = ("status", "publisher_peer_id", "relay_addrs")
    STATUS_FIELD_NUMBER: _ClassVar[int]
    PUBLISHER_PEER_ID_FIELD_NUMBER: _ClassVar[int]
    RELAY_ADDRS_FIELD_NUMBER: _ClassVar[int]
    status: PhoneStatus
    publisher_peer_id: str
    relay_addrs: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, status: _Optional[_Union[PhoneStatus, _Mapping]] = ..., publisher_peer_id: _Optional[str] = ..., relay_addrs: _Optional[_Iterable[str]] = ...) -> None: ...

class PhoneHello(_message.Message):
    __slots__ = ("version", "install_id", "network", "node_peer_id", "node_time", "resume_seq", "epoch", "language", "relay_addrs", "own")
    VERSION_FIELD_NUMBER: _ClassVar[int]
    INSTALL_ID_FIELD_NUMBER: _ClassVar[int]
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    NODE_PEER_ID_FIELD_NUMBER: _ClassVar[int]
    NODE_TIME_FIELD_NUMBER: _ClassVar[int]
    RESUME_SEQ_FIELD_NUMBER: _ClassVar[int]
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    LANGUAGE_FIELD_NUMBER: _ClassVar[int]
    RELAY_ADDRS_FIELD_NUMBER: _ClassVar[int]
    OWN_FIELD_NUMBER: _ClassVar[int]
    version: int
    install_id: str
    network: str
    node_peer_id: str
    node_time: _timestamp_pb2.Timestamp
    resume_seq: int
    epoch: int
    language: str
    relay_addrs: _containers.RepeatedScalarFieldContainer[str]
    own: PhoneOwn
    def __init__(self, version: _Optional[int] = ..., install_id: _Optional[str] = ..., network: _Optional[str] = ..., node_peer_id: _Optional[str] = ..., node_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., resume_seq: _Optional[int] = ..., epoch: _Optional[int] = ..., language: _Optional[str] = ..., relay_addrs: _Optional[_Iterable[str]] = ..., own: _Optional[_Union[PhoneOwn, str]] = ...) -> None: ...

class PhoneAnswerResult(_message.Message):
    __slots__ = ("answer_id", "status", "reason")
    ANSWER_ID_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    answer_id: str
    status: PhoneAnswerStatus
    reason: str
    def __init__(self, answer_id: _Optional[str] = ..., status: _Optional[_Union[PhoneAnswerStatus, str]] = ..., reason: _Optional[str] = ...) -> None: ...

class PhoneFrame(_message.Message):
    __slots__ = ("hello", "items", "detail_get", "detail", "answer", "result", "ping", "agents", "terminal_open", "terminal_close", "terminals", "terminal_frame", "status", "push_token", "attest_challenge", "attest", "request", "request_result", "offers", "sign_in", "sign_in_result", "views", "view_open", "view_close", "view_part", "own")
    HELLO_FIELD_NUMBER: _ClassVar[int]
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    DETAIL_GET_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    ANSWER_FIELD_NUMBER: _ClassVar[int]
    RESULT_FIELD_NUMBER: _ClassVar[int]
    PING_FIELD_NUMBER: _ClassVar[int]
    AGENTS_FIELD_NUMBER: _ClassVar[int]
    TERMINAL_OPEN_FIELD_NUMBER: _ClassVar[int]
    TERMINAL_CLOSE_FIELD_NUMBER: _ClassVar[int]
    TERMINALS_FIELD_NUMBER: _ClassVar[int]
    TERMINAL_FRAME_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    PUSH_TOKEN_FIELD_NUMBER: _ClassVar[int]
    ATTEST_CHALLENGE_FIELD_NUMBER: _ClassVar[int]
    ATTEST_FIELD_NUMBER: _ClassVar[int]
    REQUEST_FIELD_NUMBER: _ClassVar[int]
    REQUEST_RESULT_FIELD_NUMBER: _ClassVar[int]
    OFFERS_FIELD_NUMBER: _ClassVar[int]
    SIGN_IN_FIELD_NUMBER: _ClassVar[int]
    SIGN_IN_RESULT_FIELD_NUMBER: _ClassVar[int]
    VIEWS_FIELD_NUMBER: _ClassVar[int]
    VIEW_OPEN_FIELD_NUMBER: _ClassVar[int]
    VIEW_CLOSE_FIELD_NUMBER: _ClassVar[int]
    VIEW_PART_FIELD_NUMBER: _ClassVar[int]
    OWN_FIELD_NUMBER: _ClassVar[int]
    hello: PhoneHello
    items: ItemsUpdate
    detail_get: PhoneDetailGet
    detail: PhoneDetailReply
    answer: PhoneAnswer
    result: PhoneAnswerResult
    ping: PhonePing
    agents: AgentsUpdate
    terminal_open: TerminalOpen
    terminal_close: TerminalClose
    terminals: PhoneTerminals
    terminal_frame: TerminalFrame
    status: StatusUpdate
    push_token: PhonePushToken
    attest_challenge: PhoneAttestChallenge
    attest: PhoneAttest
    request: PhoneRequest
    request_result: PhoneRequestResult
    offers: PhoneOffers
    sign_in: PhoneSignIn
    sign_in_result: PhoneSignInResult
    views: PhoneViews
    view_open: PhoneViewOpen
    view_close: PhoneViewClose
    view_part: PhoneViewPart
    own: PhoneOwnUpdate
    def __init__(self, hello: _Optional[_Union[PhoneHello, _Mapping]] = ..., items: _Optional[_Union[ItemsUpdate, _Mapping]] = ..., detail_get: _Optional[_Union[PhoneDetailGet, _Mapping]] = ..., detail: _Optional[_Union[PhoneDetailReply, _Mapping]] = ..., answer: _Optional[_Union[PhoneAnswer, _Mapping]] = ..., result: _Optional[_Union[PhoneAnswerResult, _Mapping]] = ..., ping: _Optional[_Union[PhonePing, _Mapping]] = ..., agents: _Optional[_Union[AgentsUpdate, _Mapping]] = ..., terminal_open: _Optional[_Union[TerminalOpen, _Mapping]] = ..., terminal_close: _Optional[_Union[TerminalClose, _Mapping]] = ..., terminals: _Optional[_Union[PhoneTerminals, _Mapping]] = ..., terminal_frame: _Optional[_Union[TerminalFrame, _Mapping]] = ..., status: _Optional[_Union[StatusUpdate, _Mapping]] = ..., push_token: _Optional[_Union[PhonePushToken, _Mapping]] = ..., attest_challenge: _Optional[_Union[PhoneAttestChallenge, _Mapping]] = ..., attest: _Optional[_Union[PhoneAttest, _Mapping]] = ..., request: _Optional[_Union[PhoneRequest, _Mapping]] = ..., request_result: _Optional[_Union[PhoneRequestResult, _Mapping]] = ..., offers: _Optional[_Union[PhoneOffers, _Mapping]] = ..., sign_in: _Optional[_Union[PhoneSignIn, _Mapping]] = ..., sign_in_result: _Optional[_Union[PhoneSignInResult, _Mapping]] = ..., views: _Optional[_Union[PhoneViews, _Mapping]] = ..., view_open: _Optional[_Union[PhoneViewOpen, _Mapping]] = ..., view_close: _Optional[_Union[PhoneViewClose, _Mapping]] = ..., view_part: _Optional[_Union[PhoneViewPart, _Mapping]] = ..., own: _Optional[_Union[PhoneOwnUpdate, _Mapping]] = ...) -> None: ...

class PhoneSignIn(_message.Message):
    __slots__ = ("state", "code", "completion_key")
    STATE_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    COMPLETION_KEY_FIELD_NUMBER: _ClassVar[int]
    state: str
    code: str
    completion_key: bytes
    def __init__(self, state: _Optional[str] = ..., code: _Optional[str] = ..., completion_key: _Optional[bytes] = ...) -> None: ...

class PhoneSignInResult(_message.Message):
    __slots__ = ("ok", "reason")
    OK_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    ok: bool
    reason: str
    def __init__(self, ok: _Optional[bool] = ..., reason: _Optional[str] = ...) -> None: ...

class PhoneAttestChallenge(_message.Message):
    __slots__ = ("challenge",)
    CHALLENGE_FIELD_NUMBER: _ClassVar[int]
    challenge: bytes
    def __init__(self, challenge: _Optional[bytes] = ...) -> None: ...

class PhoneAttest(_message.Message):
    __slots__ = ("key_id", "attestation")
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    ATTESTATION_FIELD_NUMBER: _ClassVar[int]
    key_id: bytes
    attestation: bytes
    def __init__(self, key_id: _Optional[bytes] = ..., attestation: _Optional[bytes] = ...) -> None: ...

class PhonePushToken(_message.Message):
    __slots__ = ("token", "environment", "seal_key")
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    ENVIRONMENT_FIELD_NUMBER: _ClassVar[int]
    SEAL_KEY_FIELD_NUMBER: _ClassVar[int]
    token: bytes
    environment: str
    seal_key: bytes
    def __init__(self, token: _Optional[bytes] = ..., environment: _Optional[str] = ..., seal_key: _Optional[bytes] = ...) -> None: ...

class PhoneDetailGet(_message.Message):
    __slots__ = ("request_id", "item_id")
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    ITEM_ID_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    item_id: str
    def __init__(self, request_id: _Optional[str] = ..., item_id: _Optional[str] = ...) -> None: ...

class PhoneDetailReply(_message.Message):
    __slots__ = ("request_id", "detail", "refused")
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    REFUSED_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    detail: PhoneDetail
    refused: str
    def __init__(self, request_id: _Optional[str] = ..., detail: _Optional[_Union[PhoneDetail, _Mapping]] = ..., refused: _Optional[str] = ...) -> None: ...

class PhonePing(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class PublishOffersRequest(_message.Message):
    __slots__ = ("network", "offers")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    OFFERS_FIELD_NUMBER: _ClassVar[int]
    network: str
    offers: PhoneOffers
    def __init__(self, network: _Optional[str] = ..., offers: _Optional[_Union[PhoneOffers, _Mapping]] = ...) -> None: ...

class PublishOffersResponse(_message.Message):
    __slots__ = ("requests_on",)
    REQUESTS_ON_FIELD_NUMBER: _ClassVar[int]
    requests_on: bool
    def __init__(self, requests_on: _Optional[bool] = ...) -> None: ...

class ResolvePhoneRequestRequest(_message.Message):
    __slots__ = ("network", "request_id", "from_peer", "status", "reason", "detail")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    FROM_PEER_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    network: str
    request_id: str
    from_peer: str
    status: PhoneRequestStatus
    reason: str
    detail: str
    def __init__(self, network: _Optional[str] = ..., request_id: _Optional[str] = ..., from_peer: _Optional[str] = ..., status: _Optional[_Union[PhoneRequestStatus, str]] = ..., reason: _Optional[str] = ..., detail: _Optional[str] = ...) -> None: ...

class ResolvePhoneRequestResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class PhoneRequest(_message.Message):
    __slots__ = ("id", "kind", "target", "name", "project", "text", "submit", "signed", "signature", "signer", "target_kind", "artifact", "version", "element", "reply_to")
    ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    TARGET_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    SUBMIT_FIELD_NUMBER: _ClassVar[int]
    SIGNED_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    SIGNER_FIELD_NUMBER: _ClassVar[int]
    TARGET_KIND_FIELD_NUMBER: _ClassVar[int]
    ARTIFACT_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    ELEMENT_FIELD_NUMBER: _ClassVar[int]
    REPLY_TO_FIELD_NUMBER: _ClassVar[int]
    id: str
    kind: PhoneRequestKind
    target: str
    name: str
    project: str
    text: str
    submit: bool
    signed: bytes
    signature: bytes
    signer: PhoneSigner
    target_kind: str
    artifact: str
    version: int
    element: ArtifactElement
    reply_to: str
    def __init__(self, id: _Optional[str] = ..., kind: _Optional[_Union[PhoneRequestKind, str]] = ..., target: _Optional[str] = ..., name: _Optional[str] = ..., project: _Optional[str] = ..., text: _Optional[str] = ..., submit: _Optional[bool] = ..., signed: _Optional[bytes] = ..., signature: _Optional[bytes] = ..., signer: _Optional[_Union[PhoneSigner, str]] = ..., target_kind: _Optional[str] = ..., artifact: _Optional[str] = ..., version: _Optional[int] = ..., element: _Optional[_Union[ArtifactElement, _Mapping]] = ..., reply_to: _Optional[str] = ...) -> None: ...

class ArtifactElement(_message.Message):
    __slots__ = ("kind", "id")
    KIND_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    kind: str
    id: str
    def __init__(self, kind: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class PhoneRequestResult(_message.Message):
    __slots__ = ("id", "status", "reason", "detail")
    ID_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    id: str
    status: PhoneRequestStatus
    reason: str
    detail: str
    def __init__(self, id: _Optional[str] = ..., status: _Optional[_Union[PhoneRequestStatus, str]] = ..., reason: _Optional[str] = ..., detail: _Optional[str] = ...) -> None: ...

class PhoneOffer(_message.Message):
    __slots__ = ("id", "label")
    ID_FIELD_NUMBER: _ClassVar[int]
    LABEL_FIELD_NUMBER: _ClassVar[int]
    id: str
    label: str
    def __init__(self, id: _Optional[str] = ..., label: _Optional[str] = ...) -> None: ...

class PhoneOffers(_message.Message):
    __slots__ = ("workflows", "tools", "projects", "start_workflow", "new_agent", "send_text_agent", "send_text_terminal", "requests_on", "artifact_comment", "mac_locked")
    WORKFLOWS_FIELD_NUMBER: _ClassVar[int]
    TOOLS_FIELD_NUMBER: _ClassVar[int]
    PROJECTS_FIELD_NUMBER: _ClassVar[int]
    START_WORKFLOW_FIELD_NUMBER: _ClassVar[int]
    NEW_AGENT_FIELD_NUMBER: _ClassVar[int]
    SEND_TEXT_AGENT_FIELD_NUMBER: _ClassVar[int]
    SEND_TEXT_TERMINAL_FIELD_NUMBER: _ClassVar[int]
    REQUESTS_ON_FIELD_NUMBER: _ClassVar[int]
    ARTIFACT_COMMENT_FIELD_NUMBER: _ClassVar[int]
    MAC_LOCKED_FIELD_NUMBER: _ClassVar[int]
    workflows: _containers.RepeatedCompositeFieldContainer[PhoneOffer]
    tools: _containers.RepeatedCompositeFieldContainer[PhoneOffer]
    projects: _containers.RepeatedCompositeFieldContainer[PhoneOffer]
    start_workflow: bool
    new_agent: bool
    send_text_agent: bool
    send_text_terminal: bool
    requests_on: bool
    artifact_comment: bool
    mac_locked: bool
    def __init__(self, workflows: _Optional[_Iterable[_Union[PhoneOffer, _Mapping]]] = ..., tools: _Optional[_Iterable[_Union[PhoneOffer, _Mapping]]] = ..., projects: _Optional[_Iterable[_Union[PhoneOffer, _Mapping]]] = ..., start_workflow: _Optional[bool] = ..., new_agent: _Optional[bool] = ..., send_text_agent: _Optional[bool] = ..., send_text_terminal: _Optional[bool] = ..., requests_on: _Optional[bool] = ..., artifact_comment: _Optional[bool] = ..., mac_locked: _Optional[bool] = ...) -> None: ...
