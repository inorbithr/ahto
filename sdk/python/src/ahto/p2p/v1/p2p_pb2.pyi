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

class FirstKeyState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    FIRST_KEY_STATE_UNSPECIFIED: _ClassVar[FirstKeyState]
    FIRST_KEY_STATE_NONE: _ClassVar[FirstKeyState]
    FIRST_KEY_STATE_WAITING: _ClassVar[FirstKeyState]
    FIRST_KEY_STATE_ON: _ClassVar[FirstKeyState]

class DeviceKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    DEVICE_KIND_UNSPECIFIED: _ClassVar[DeviceKind]
    DEVICE_KIND_PHONE: _ClassVar[DeviceKind]
    DEVICE_KIND_TABLET: _ClassVar[DeviceKind]
    DEVICE_KIND_LAPTOP: _ClassVar[DeviceKind]
    DEVICE_KIND_SERVER: _ClassVar[DeviceKind]
    DEVICE_KIND_COMPUTER: _ClassVar[DeviceKind]

class JoinState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    JOIN_STATE_UNSPECIFIED: _ClassVar[JoinState]
    JOIN_STATE_PENDING: _ClassVar[JoinState]
    JOIN_STATE_ADMITTED: _ClassVar[JoinState]
    JOIN_STATE_DECLINED: _ClassVar[JoinState]
    JOIN_STATE_EXPIRED: _ClassVar[JoinState]
FIRST_KEY_STATE_UNSPECIFIED: FirstKeyState
FIRST_KEY_STATE_NONE: FirstKeyState
FIRST_KEY_STATE_WAITING: FirstKeyState
FIRST_KEY_STATE_ON: FirstKeyState
DEVICE_KIND_UNSPECIFIED: DeviceKind
DEVICE_KIND_PHONE: DeviceKind
DEVICE_KIND_TABLET: DeviceKind
DEVICE_KIND_LAPTOP: DeviceKind
DEVICE_KIND_SERVER: DeviceKind
DEVICE_KIND_COMPUTER: DeviceKind
JOIN_STATE_UNSPECIFIED: JoinState
JOIN_STATE_PENDING: JoinState
JOIN_STATE_ADMITTED: JoinState
JOIN_STATE_DECLINED: JoinState
JOIN_STATE_EXPIRED: JoinState

class ListNetworksRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListNetworksResponse(_message.Message):
    __slots__ = ("networks",)
    NETWORKS_FIELD_NUMBER: _ClassVar[int]
    networks: _containers.RepeatedCompositeFieldContainer[Network]
    def __init__(self, networks: _Optional[_Iterable[_Union[Network, _Mapping]]] = ...) -> None: ...

class Network(_message.Message):
    __slots__ = ("id", "admission", "ca", "fingerprint", "peer_id", "mode", "reachability", "members", "connected", "shares", "restart_required", "is_member", "holds_ca_key", "running")
    ID_FIELD_NUMBER: _ClassVar[int]
    ADMISSION_FIELD_NUMBER: _ClassVar[int]
    CA_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    MODE_FIELD_NUMBER: _ClassVar[int]
    REACHABILITY_FIELD_NUMBER: _ClassVar[int]
    MEMBERS_FIELD_NUMBER: _ClassVar[int]
    CONNECTED_FIELD_NUMBER: _ClassVar[int]
    SHARES_FIELD_NUMBER: _ClassVar[int]
    RESTART_REQUIRED_FIELD_NUMBER: _ClassVar[int]
    IS_MEMBER_FIELD_NUMBER: _ClassVar[int]
    HOLDS_CA_KEY_FIELD_NUMBER: _ClassVar[int]
    RUNNING_FIELD_NUMBER: _ClassVar[int]
    id: str
    admission: str
    ca: str
    fingerprint: str
    peer_id: str
    mode: str
    reachability: str
    members: int
    connected: int
    shares: _containers.RepeatedCompositeFieldContainer[Share]
    restart_required: bool
    is_member: bool
    holds_ca_key: bool
    running: bool
    def __init__(self, id: _Optional[str] = ..., admission: _Optional[str] = ..., ca: _Optional[str] = ..., fingerprint: _Optional[str] = ..., peer_id: _Optional[str] = ..., mode: _Optional[str] = ..., reachability: _Optional[str] = ..., members: _Optional[int] = ..., connected: _Optional[int] = ..., shares: _Optional[_Iterable[_Union[Share, _Mapping]]] = ..., restart_required: _Optional[bool] = ..., is_member: _Optional[bool] = ..., holds_ca_key: _Optional[bool] = ..., running: _Optional[bool] = ...) -> None: ...

class Share(_message.Message):
    __slots__ = ("repo", "access")
    REPO_FIELD_NUMBER: _ClassVar[int]
    ACCESS_FIELD_NUMBER: _ClassVar[int]
    repo: str
    access: str
    def __init__(self, repo: _Optional[str] = ..., access: _Optional[str] = ...) -> None: ...

class GetSelfRequest(_message.Message):
    __slots__ = ("network",)
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    network: str
    def __init__(self, network: _Optional[str] = ...) -> None: ...

class GetSelfResponse(_message.Message):
    __slots__ = ("network", "peer_id", "mode", "listen", "addrs", "reachability", "routing", "bootstrap", "log_entries", "private_only", "is_member", "holds_ca_key", "relay_addresses", "relay_client")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    MODE_FIELD_NUMBER: _ClassVar[int]
    LISTEN_FIELD_NUMBER: _ClassVar[int]
    ADDRS_FIELD_NUMBER: _ClassVar[int]
    REACHABILITY_FIELD_NUMBER: _ClassVar[int]
    ROUTING_FIELD_NUMBER: _ClassVar[int]
    BOOTSTRAP_FIELD_NUMBER: _ClassVar[int]
    LOG_ENTRIES_FIELD_NUMBER: _ClassVar[int]
    PRIVATE_ONLY_FIELD_NUMBER: _ClassVar[int]
    IS_MEMBER_FIELD_NUMBER: _ClassVar[int]
    HOLDS_CA_KEY_FIELD_NUMBER: _ClassVar[int]
    RELAY_ADDRESSES_FIELD_NUMBER: _ClassVar[int]
    RELAY_CLIENT_FIELD_NUMBER: _ClassVar[int]
    network: str
    peer_id: str
    mode: str
    listen: _containers.RepeatedScalarFieldContainer[str]
    addrs: _containers.RepeatedScalarFieldContainer[str]
    reachability: str
    routing: int
    bootstrap: _containers.RepeatedCompositeFieldContainer[Bootstrap]
    log_entries: int
    private_only: bool
    is_member: bool
    holds_ca_key: bool
    relay_addresses: _containers.RepeatedScalarFieldContainer[str]
    relay_client: bool
    def __init__(self, network: _Optional[str] = ..., peer_id: _Optional[str] = ..., mode: _Optional[str] = ..., listen: _Optional[_Iterable[str]] = ..., addrs: _Optional[_Iterable[str]] = ..., reachability: _Optional[str] = ..., routing: _Optional[int] = ..., bootstrap: _Optional[_Iterable[_Union[Bootstrap, _Mapping]]] = ..., log_entries: _Optional[int] = ..., private_only: _Optional[bool] = ..., is_member: _Optional[bool] = ..., holds_ca_key: _Optional[bool] = ..., relay_addresses: _Optional[_Iterable[str]] = ..., relay_client: _Optional[bool] = ...) -> None: ...

class Bootstrap(_message.Message):
    __slots__ = ("peer_id", "connected", "addrs")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    CONNECTED_FIELD_NUMBER: _ClassVar[int]
    ADDRS_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    connected: bool
    addrs: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, peer_id: _Optional[str] = ..., connected: _Optional[bool] = ..., addrs: _Optional[_Iterable[str]] = ...) -> None: ...

class ListPeersRequest(_message.Message):
    __slots__ = ("network",)
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    network: str
    def __init__(self, network: _Optional[str] = ...) -> None: ...

class ListPeersResponse(_message.Message):
    __slots__ = ("peers",)
    PEERS_FIELD_NUMBER: _ClassVar[int]
    peers: _containers.RepeatedCompositeFieldContainer[Peer]
    def __init__(self, peers: _Optional[_Iterable[_Union[Peer, _Mapping]]] = ...) -> None: ...

class Peer(_message.Message):
    __slots__ = ("peer_id", "name", "addrs", "direction", "latency_ms")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    ADDRS_FIELD_NUMBER: _ClassVar[int]
    DIRECTION_FIELD_NUMBER: _ClassVar[int]
    LATENCY_MS_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    name: str
    addrs: _containers.RepeatedScalarFieldContainer[str]
    direction: str
    latency_ms: int
    def __init__(self, peer_id: _Optional[str] = ..., name: _Optional[str] = ..., addrs: _Optional[_Iterable[str]] = ..., direction: _Optional[str] = ..., latency_ms: _Optional[int] = ...) -> None: ...

class WatchPeersRequest(_message.Message):
    __slots__ = ("network",)
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    network: str
    def __init__(self, network: _Optional[str] = ...) -> None: ...

class WatchPeersResponse(_message.Message):
    __slots__ = ("peers",)
    PEERS_FIELD_NUMBER: _ClassVar[int]
    peers: _containers.RepeatedCompositeFieldContainer[Peer]
    def __init__(self, peers: _Optional[_Iterable[_Union[Peer, _Mapping]]] = ...) -> None: ...

class ListMembersRequest(_message.Message):
    __slots__ = ("network",)
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    network: str
    def __init__(self, network: _Optional[str] = ...) -> None: ...

class ListMembersResponse(_message.Message):
    __slots__ = ("members",)
    MEMBERS_FIELD_NUMBER: _ClassVar[int]
    members: _containers.RepeatedCompositeFieldContainer[Member]
    def __init__(self, members: _Optional[_Iterable[_Union[Member, _Mapping]]] = ...) -> None: ...

class Member(_message.Message):
    __slots__ = ("peer_id", "name", "roles", "expires", "revoked", "live", "connected", "no_dialable_address", "last_seen")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    ROLES_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_FIELD_NUMBER: _ClassVar[int]
    REVOKED_FIELD_NUMBER: _ClassVar[int]
    LIVE_FIELD_NUMBER: _ClassVar[int]
    CONNECTED_FIELD_NUMBER: _ClassVar[int]
    NO_DIALABLE_ADDRESS_FIELD_NUMBER: _ClassVar[int]
    LAST_SEEN_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    name: str
    roles: _containers.RepeatedScalarFieldContainer[str]
    expires: _timestamp_pb2.Timestamp
    revoked: bool
    live: bool
    connected: bool
    no_dialable_address: bool
    last_seen: _timestamp_pb2.Timestamp
    def __init__(self, peer_id: _Optional[str] = ..., name: _Optional[str] = ..., roles: _Optional[_Iterable[str]] = ..., expires: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., revoked: _Optional[bool] = ..., live: _Optional[bool] = ..., connected: _Optional[bool] = ..., no_dialable_address: _Optional[bool] = ..., last_seen: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class GetMemberAtRequest(_message.Message):
    __slots__ = ("network", "peer_id", "at")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    AT_FIELD_NUMBER: _ClassVar[int]
    network: str
    peer_id: str
    at: _timestamp_pb2.Timestamp
    def __init__(self, network: _Optional[str] = ..., peer_id: _Optional[str] = ..., at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class GetMemberAtResponse(_message.Message):
    __slots__ = ("found", "live", "revoked", "name", "roles", "expires")
    FOUND_FIELD_NUMBER: _ClassVar[int]
    LIVE_FIELD_NUMBER: _ClassVar[int]
    REVOKED_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    ROLES_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_FIELD_NUMBER: _ClassVar[int]
    found: bool
    live: bool
    revoked: bool
    name: str
    roles: _containers.RepeatedScalarFieldContainer[str]
    expires: _timestamp_pb2.Timestamp
    def __init__(self, found: _Optional[bool] = ..., live: _Optional[bool] = ..., revoked: _Optional[bool] = ..., name: _Optional[str] = ..., roles: _Optional[_Iterable[str]] = ..., expires: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class CreateInviteRequest(_message.Message):
    __slots__ = ("network", "ttl_seconds", "bootstrap")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    TTL_SECONDS_FIELD_NUMBER: _ClassVar[int]
    BOOTSTRAP_FIELD_NUMBER: _ClassVar[int]
    network: str
    ttl_seconds: int
    bootstrap: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, network: _Optional[str] = ..., ttl_seconds: _Optional[int] = ..., bootstrap: _Optional[_Iterable[str]] = ...) -> None: ...

class CreateInviteResponse(_message.Message):
    __slots__ = ("network", "invite", "fingerprint", "expires", "needs_psk", "host_only")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    INVITE_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_FIELD_NUMBER: _ClassVar[int]
    NEEDS_PSK_FIELD_NUMBER: _ClassVar[int]
    HOST_ONLY_FIELD_NUMBER: _ClassVar[int]
    network: str
    invite: str
    fingerprint: str
    expires: _timestamp_pb2.Timestamp
    needs_psk: bool
    host_only: bool
    def __init__(self, network: _Optional[str] = ..., invite: _Optional[str] = ..., fingerprint: _Optional[str] = ..., expires: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., needs_psk: _Optional[bool] = ..., host_only: _Optional[bool] = ...) -> None: ...

class JoinNetworkRequest(_message.Message):
    __slots__ = ("invite", "fingerprint", "listen", "move_announce")
    INVITE_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    LISTEN_FIELD_NUMBER: _ClassVar[int]
    MOVE_ANNOUNCE_FIELD_NUMBER: _ClassVar[int]
    invite: str
    fingerprint: str
    listen: _containers.RepeatedScalarFieldContainer[str]
    move_announce: bool
    def __init__(self, invite: _Optional[str] = ..., fingerprint: _Optional[str] = ..., listen: _Optional[_Iterable[str]] = ..., move_announce: _Optional[bool] = ...) -> None: ...

class JoinNetworkResponse(_message.Message):
    __slots__ = ("network", "fingerprint", "peer_id", "invite_id", "settings", "restart_required", "grant_key", "moved_announce_to", "also_started")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    INVITE_ID_FIELD_NUMBER: _ClassVar[int]
    SETTINGS_FIELD_NUMBER: _ClassVar[int]
    RESTART_REQUIRED_FIELD_NUMBER: _ClassVar[int]
    GRANT_KEY_FIELD_NUMBER: _ClassVar[int]
    MOVED_ANNOUNCE_TO_FIELD_NUMBER: _ClassVar[int]
    ALSO_STARTED_FIELD_NUMBER: _ClassVar[int]
    network: str
    fingerprint: str
    peer_id: str
    invite_id: str
    settings: str
    restart_required: bool
    grant_key: str
    moved_announce_to: str
    also_started: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, network: _Optional[str] = ..., fingerprint: _Optional[str] = ..., peer_id: _Optional[str] = ..., invite_id: _Optional[str] = ..., settings: _Optional[str] = ..., restart_required: _Optional[bool] = ..., grant_key: _Optional[str] = ..., moved_announce_to: _Optional[str] = ..., also_started: _Optional[_Iterable[str]] = ...) -> None: ...

class BeginFirstKeyRequest(_message.Message):
    __slots__ = ("network",)
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    network: str
    def __init__(self, network: _Optional[str] = ...) -> None: ...

class BeginFirstKeyResponse(_message.Message):
    __slots__ = ("network", "peer_id", "fingerprint", "state", "nonce", "expires_at", "keys", "founding_sha256")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    NONCE_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    KEYS_FIELD_NUMBER: _ClassVar[int]
    FOUNDING_SHA256_FIELD_NUMBER: _ClassVar[int]
    network: str
    peer_id: str
    fingerprint: str
    state: FirstKeyState
    nonce: bytes
    expires_at: _timestamp_pb2.Timestamp
    keys: _containers.RepeatedScalarFieldContainer[bytes]
    founding_sha256: str
    def __init__(self, network: _Optional[str] = ..., peer_id: _Optional[str] = ..., fingerprint: _Optional[str] = ..., state: _Optional[_Union[FirstKeyState, str]] = ..., nonce: _Optional[bytes] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., keys: _Optional[_Iterable[bytes]] = ..., founding_sha256: _Optional[str] = ...) -> None: ...

class DiscardFirstKeyRequest(_message.Message):
    __slots__ = ("nonce", "node_signature")
    NONCE_FIELD_NUMBER: _ClassVar[int]
    NODE_SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    nonce: bytes
    node_signature: bytes
    def __init__(self, nonce: _Optional[bytes] = ..., node_signature: _Optional[bytes] = ...) -> None: ...

class DiscardFirstKeyResponse(_message.Message):
    __slots__ = ("set_aside",)
    SET_ASIDE_FIELD_NUMBER: _ClassVar[int]
    set_aside: str
    def __init__(self, set_aside: _Optional[str] = ...) -> None: ...

class FinishFirstKeyRequest(_message.Message):
    __slots__ = ("nonce", "key", "signature", "node_signature")
    NONCE_FIELD_NUMBER: _ClassVar[int]
    KEY_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    NODE_SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    nonce: bytes
    key: bytes
    signature: bytes
    node_signature: bytes
    def __init__(self, nonce: _Optional[bytes] = ..., key: _Optional[bytes] = ..., signature: _Optional[bytes] = ..., node_signature: _Optional[bytes] = ...) -> None: ...

class FinishFirstKeyResponse(_message.Message):
    __slots__ = ("network", "sign_in_fingerprint", "keys")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    SIGN_IN_FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    KEYS_FIELD_NUMBER: _ClassVar[int]
    network: str
    sign_in_fingerprint: str
    keys: _containers.RepeatedScalarFieldContainer[bytes]
    def __init__(self, network: _Optional[str] = ..., sign_in_fingerprint: _Optional[str] = ..., keys: _Optional[_Iterable[bytes]] = ...) -> None: ...

class CreateNetworkRequest(_message.Message):
    __slots__ = ("network", "listen", "takes_invites", "move_announce", "identity_authority")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    LISTEN_FIELD_NUMBER: _ClassVar[int]
    TAKES_INVITES_FIELD_NUMBER: _ClassVar[int]
    MOVE_ANNOUNCE_FIELD_NUMBER: _ClassVar[int]
    IDENTITY_AUTHORITY_FIELD_NUMBER: _ClassVar[int]
    network: str
    listen: _containers.RepeatedScalarFieldContainer[str]
    takes_invites: bool
    move_announce: bool
    identity_authority: bool
    def __init__(self, network: _Optional[str] = ..., listen: _Optional[_Iterable[str]] = ..., takes_invites: _Optional[bool] = ..., move_announce: _Optional[bool] = ..., identity_authority: _Optional[bool] = ...) -> None: ...

class CreateNetworkResponse(_message.Message):
    __slots__ = ("network", "peer_id", "settings", "restart_required", "takes_invites", "fingerprint", "moved_announce_to", "identity_authority", "identity_authority_reason", "also_started")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    SETTINGS_FIELD_NUMBER: _ClassVar[int]
    RESTART_REQUIRED_FIELD_NUMBER: _ClassVar[int]
    TAKES_INVITES_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    MOVED_ANNOUNCE_TO_FIELD_NUMBER: _ClassVar[int]
    IDENTITY_AUTHORITY_FIELD_NUMBER: _ClassVar[int]
    IDENTITY_AUTHORITY_REASON_FIELD_NUMBER: _ClassVar[int]
    ALSO_STARTED_FIELD_NUMBER: _ClassVar[int]
    network: str
    peer_id: str
    settings: str
    restart_required: bool
    takes_invites: bool
    fingerprint: str
    moved_announce_to: str
    identity_authority: bool
    identity_authority_reason: str
    also_started: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, network: _Optional[str] = ..., peer_id: _Optional[str] = ..., settings: _Optional[str] = ..., restart_required: _Optional[bool] = ..., takes_invites: _Optional[bool] = ..., fingerprint: _Optional[str] = ..., moved_announce_to: _Optional[str] = ..., identity_authority: _Optional[bool] = ..., identity_authority_reason: _Optional[str] = ..., also_started: _Optional[_Iterable[str]] = ...) -> None: ...

class AdmitMemberRequest(_message.Message):
    __slots__ = ("network", "peer_id", "name", "roles", "invite_id", "expires", "grant_key", "grant_ttl_seconds", "signing_key")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    ROLES_FIELD_NUMBER: _ClassVar[int]
    INVITE_ID_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_FIELD_NUMBER: _ClassVar[int]
    GRANT_KEY_FIELD_NUMBER: _ClassVar[int]
    GRANT_TTL_SECONDS_FIELD_NUMBER: _ClassVar[int]
    SIGNING_KEY_FIELD_NUMBER: _ClassVar[int]
    network: str
    peer_id: str
    name: str
    roles: _containers.RepeatedScalarFieldContainer[str]
    invite_id: str
    expires: _timestamp_pb2.Timestamp
    grant_key: str
    grant_ttl_seconds: int
    signing_key: str
    def __init__(self, network: _Optional[str] = ..., peer_id: _Optional[str] = ..., name: _Optional[str] = ..., roles: _Optional[_Iterable[str]] = ..., invite_id: _Optional[str] = ..., expires: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., grant_key: _Optional[str] = ..., grant_ttl_seconds: _Optional[int] = ..., signing_key: _Optional[str] = ...) -> None: ...

class AdmitMemberResponse(_message.Message):
    __slots__ = ("network", "peer_id", "entry_index", "roles", "expires", "log_entries", "grant", "grant_expires")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    ENTRY_INDEX_FIELD_NUMBER: _ClassVar[int]
    ROLES_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_FIELD_NUMBER: _ClassVar[int]
    LOG_ENTRIES_FIELD_NUMBER: _ClassVar[int]
    GRANT_FIELD_NUMBER: _ClassVar[int]
    GRANT_EXPIRES_FIELD_NUMBER: _ClassVar[int]
    network: str
    peer_id: str
    entry_index: int
    roles: _containers.RepeatedScalarFieldContainer[str]
    expires: _timestamp_pb2.Timestamp
    log_entries: int
    grant: str
    grant_expires: _timestamp_pb2.Timestamp
    def __init__(self, network: _Optional[str] = ..., peer_id: _Optional[str] = ..., entry_index: _Optional[int] = ..., roles: _Optional[_Iterable[str]] = ..., expires: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., log_entries: _Optional[int] = ..., grant: _Optional[str] = ..., grant_expires: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class PublishLogRequest(_message.Message):
    __slots__ = ("network", "to")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    TO_FIELD_NUMBER: _ClassVar[int]
    network: str
    to: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, network: _Optional[str] = ..., to: _Optional[_Iterable[str]] = ...) -> None: ...

class PublishLogResponse(_message.Message):
    __slots__ = ("targets", "log_entries", "head", "fingerprint")
    TARGETS_FIELD_NUMBER: _ClassVar[int]
    LOG_ENTRIES_FIELD_NUMBER: _ClassVar[int]
    HEAD_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    targets: _containers.RepeatedCompositeFieldContainer[PublishTarget]
    log_entries: int
    head: str
    fingerprint: str
    def __init__(self, targets: _Optional[_Iterable[_Union[PublishTarget, _Mapping]]] = ..., log_entries: _Optional[int] = ..., head: _Optional[str] = ..., fingerprint: _Optional[str] = ...) -> None: ...

class PublishTarget(_message.Message):
    __slots__ = ("peer_id", "ok", "error")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    OK_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    ok: bool
    error: str
    def __init__(self, peer_id: _Optional[str] = ..., ok: _Optional[bool] = ..., error: _Optional[str] = ...) -> None: ...

class FinishJoinRequest(_message.Message):
    __slots__ = ("grant",)
    GRANT_FIELD_NUMBER: _ClassVar[int]
    grant: str
    def __init__(self, grant: _Optional[str] = ...) -> None: ...

class FinishJoinResponse(_message.Message):
    __slots__ = ("network", "psk_file", "restart_required")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PSK_FILE_FIELD_NUMBER: _ClassVar[int]
    RESTART_REQUIRED_FIELD_NUMBER: _ClassVar[int]
    network: str
    psk_file: str
    restart_required: bool
    def __init__(self, network: _Optional[str] = ..., psk_file: _Optional[str] = ..., restart_required: _Optional[bool] = ...) -> None: ...

class RevokeInviteRequest(_message.Message):
    __slots__ = ("network", "invite_id", "expires")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    INVITE_ID_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_FIELD_NUMBER: _ClassVar[int]
    network: str
    invite_id: str
    expires: _timestamp_pb2.Timestamp
    def __init__(self, network: _Optional[str] = ..., invite_id: _Optional[str] = ..., expires: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class RevokeInviteResponse(_message.Message):
    __slots__ = ("pending_dropped", "until")
    PENDING_DROPPED_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    pending_dropped: int
    until: _timestamp_pb2.Timestamp
    def __init__(self, pending_dropped: _Optional[int] = ..., until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class LeaveNetworkRequest(_message.Message):
    __slots__ = ("network", "confirm_peer_id", "force", "confirm_ca_fingerprint")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    CONFIRM_PEER_ID_FIELD_NUMBER: _ClassVar[int]
    FORCE_FIELD_NUMBER: _ClassVar[int]
    CONFIRM_CA_FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    network: str
    confirm_peer_id: str
    force: bool
    confirm_ca_fingerprint: str
    def __init__(self, network: _Optional[str] = ..., confirm_peer_id: _Optional[str] = ..., force: _Optional[bool] = ..., confirm_ca_fingerprint: _Optional[str] = ...) -> None: ...

class LeaveNetworkResponse(_message.Message):
    __slots__ = ("network", "files_removed", "restart_required")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    FILES_REMOVED_FIELD_NUMBER: _ClassVar[int]
    RESTART_REQUIRED_FIELD_NUMBER: _ClassVar[int]
    network: str
    files_removed: int
    restart_required: bool
    def __init__(self, network: _Optional[str] = ..., files_removed: _Optional[int] = ..., restart_required: _Optional[bool] = ...) -> None: ...

class SetNetworkBootstrapRequest(_message.Message):
    __slots__ = ("network", "add", "remove")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    ADD_FIELD_NUMBER: _ClassVar[int]
    REMOVE_FIELD_NUMBER: _ClassVar[int]
    network: str
    add: _containers.RepeatedScalarFieldContainer[str]
    remove: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, network: _Optional[str] = ..., add: _Optional[_Iterable[str]] = ..., remove: _Optional[_Iterable[str]] = ...) -> None: ...

class SetNetworkBootstrapResponse(_message.Message):
    __slots__ = ("network", "bootstrap", "settings", "restart_required")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    BOOTSTRAP_FIELD_NUMBER: _ClassVar[int]
    SETTINGS_FIELD_NUMBER: _ClassVar[int]
    RESTART_REQUIRED_FIELD_NUMBER: _ClassVar[int]
    network: str
    bootstrap: _containers.RepeatedScalarFieldContainer[str]
    settings: str
    restart_required: bool
    def __init__(self, network: _Optional[str] = ..., bootstrap: _Optional[_Iterable[str]] = ..., settings: _Optional[str] = ..., restart_required: _Optional[bool] = ...) -> None: ...

class JoinRequest(_message.Message):
    __slots__ = ("peer_id", "name", "device_kind", "invite_id", "compare_code", "received", "expires", "signing_key", "key_id")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    DEVICE_KIND_FIELD_NUMBER: _ClassVar[int]
    INVITE_ID_FIELD_NUMBER: _ClassVar[int]
    COMPARE_CODE_FIELD_NUMBER: _ClassVar[int]
    RECEIVED_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_FIELD_NUMBER: _ClassVar[int]
    SIGNING_KEY_FIELD_NUMBER: _ClassVar[int]
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    name: str
    device_kind: DeviceKind
    invite_id: str
    compare_code: str
    received: _timestamp_pb2.Timestamp
    expires: _timestamp_pb2.Timestamp
    signing_key: str
    key_id: str
    def __init__(self, peer_id: _Optional[str] = ..., name: _Optional[str] = ..., device_kind: _Optional[_Union[DeviceKind, str]] = ..., invite_id: _Optional[str] = ..., compare_code: _Optional[str] = ..., received: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expires: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., signing_key: _Optional[str] = ..., key_id: _Optional[str] = ...) -> None: ...

class AnnounceJoinRequest(_message.Message):
    __slots__ = ("network", "invite", "name", "device_kind")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    INVITE_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    DEVICE_KIND_FIELD_NUMBER: _ClassVar[int]
    network: str
    invite: str
    name: str
    device_kind: DeviceKind
    def __init__(self, network: _Optional[str] = ..., invite: _Optional[str] = ..., name: _Optional[str] = ..., device_kind: _Optional[_Union[DeviceKind, str]] = ...) -> None: ...

class AnnounceJoinResponse(_message.Message):
    __slots__ = ("compare_code", "admin_peer_id")
    COMPARE_CODE_FIELD_NUMBER: _ClassVar[int]
    ADMIN_PEER_ID_FIELD_NUMBER: _ClassVar[int]
    compare_code: str
    admin_peer_id: str
    def __init__(self, compare_code: _Optional[str] = ..., admin_peer_id: _Optional[str] = ...) -> None: ...

class GetJoinStatusRequest(_message.Message):
    __slots__ = ("network",)
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    network: str
    def __init__(self, network: _Optional[str] = ...) -> None: ...

class GetJoinStatusResponse(_message.Message):
    __slots__ = ("state", "compare_code", "admin_peer_id", "announced", "checked")
    STATE_FIELD_NUMBER: _ClassVar[int]
    COMPARE_CODE_FIELD_NUMBER: _ClassVar[int]
    ADMIN_PEER_ID_FIELD_NUMBER: _ClassVar[int]
    ANNOUNCED_FIELD_NUMBER: _ClassVar[int]
    CHECKED_FIELD_NUMBER: _ClassVar[int]
    state: JoinState
    compare_code: str
    admin_peer_id: str
    announced: _timestamp_pb2.Timestamp
    checked: _timestamp_pb2.Timestamp
    def __init__(self, state: _Optional[_Union[JoinState, str]] = ..., compare_code: _Optional[str] = ..., admin_peer_id: _Optional[str] = ..., announced: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., checked: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ListJoinRequestsRequest(_message.Message):
    __slots__ = ("network",)
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    network: str
    def __init__(self, network: _Optional[str] = ...) -> None: ...

class ListJoinRequestsResponse(_message.Message):
    __slots__ = ("requests",)
    REQUESTS_FIELD_NUMBER: _ClassVar[int]
    requests: _containers.RepeatedCompositeFieldContainer[JoinRequest]
    def __init__(self, requests: _Optional[_Iterable[_Union[JoinRequest, _Mapping]]] = ...) -> None: ...

class WatchJoinRequestsRequest(_message.Message):
    __slots__ = ("network",)
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    network: str
    def __init__(self, network: _Optional[str] = ...) -> None: ...

class DeclineJoinRequestRequest(_message.Message):
    __slots__ = ("network", "peer_id")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    network: str
    peer_id: str
    def __init__(self, network: _Optional[str] = ..., peer_id: _Optional[str] = ...) -> None: ...

class DeclineJoinRequestResponse(_message.Message):
    __slots__ = ("peer_id", "entry_index")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    ENTRY_INDEX_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    entry_index: int
    def __init__(self, peer_id: _Optional[str] = ..., entry_index: _Optional[int] = ...) -> None: ...

class RevokeMemberRequest(_message.Message):
    __slots__ = ("network", "peer_id")
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    network: str
    peer_id: str
    def __init__(self, network: _Optional[str] = ..., peer_id: _Optional[str] = ...) -> None: ...

class RevokeMemberResponse(_message.Message):
    __slots__ = ("peer_id", "entry_index")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    ENTRY_INDEX_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    entry_index: int
    def __init__(self, peer_id: _Optional[str] = ..., entry_index: _Optional[int] = ...) -> None: ...

class WatchJoinRequestsResponse(_message.Message):
    __slots__ = ("requests",)
    REQUESTS_FIELD_NUMBER: _ClassVar[int]
    requests: _containers.RepeatedCompositeFieldContainer[JoinRequest]
    def __init__(self, requests: _Optional[_Iterable[_Union[JoinRequest, _Mapping]]] = ...) -> None: ...
