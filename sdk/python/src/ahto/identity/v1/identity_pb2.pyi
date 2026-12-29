import datetime

from ahto.options.v1 import options_pb2 as _options_pb2
from google.api import annotations_pb2 as _annotations_pb2
from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class KeyType(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    KEY_TYPE_UNSPECIFIED: _ClassVar[KeyType]
    KEY_TYPE_ED25519: _ClassVar[KeyType]
    KEY_TYPE_P256: _ClassVar[KeyType]
    KEY_TYPE_ML_DSA_65: _ClassVar[KeyType]

class Role(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    ROLE_UNSPECIFIED: _ClassVar[Role]
    ROLE_ADMIN: _ClassVar[Role]
    ROLE_MEMBER: _ClassVar[Role]

class TransportRole(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    TRANSPORT_ROLE_UNSPECIFIED: _ClassVar[TransportRole]
    TRANSPORT_ROLE_MEMBER: _ClassVar[TransportRole]
    TRANSPORT_ROLE_BOOTSTRAP: _ClassVar[TransportRole]
    TRANSPORT_ROLE_RELAY: _ClassVar[TransportRole]
    TRANSPORT_ROLE_CLIENT: _ClassVar[TransportRole]

class State(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STATE_UNSPECIFIED: _ClassVar[State]
    STATE_ACTIVE: _ClassVar[State]
    STATE_REVOKED: _ClassVar[State]
    STATE_EXPIRED: _ClassVar[State]

class OutagePolicy(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    OUTAGE_POLICY_UNSPECIFIED: _ClassVar[OutagePolicy]
    OUTAGE_POLICY_FAIL_CLOSED: _ClassVar[OutagePolicy]
    OUTAGE_POLICY_SERVE_LAST_VERIFIED: _ClassVar[OutagePolicy]

class Provider(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PROVIDER_UNSPECIFIED: _ClassVar[Provider]
    PROVIDER_GOOGLE: _ClassVar[Provider]
    PROVIDER_GITHUB: _ClassVar[Provider]
KEY_TYPE_UNSPECIFIED: KeyType
KEY_TYPE_ED25519: KeyType
KEY_TYPE_P256: KeyType
KEY_TYPE_ML_DSA_65: KeyType
ROLE_UNSPECIFIED: Role
ROLE_ADMIN: Role
ROLE_MEMBER: Role
TRANSPORT_ROLE_UNSPECIFIED: TransportRole
TRANSPORT_ROLE_MEMBER: TransportRole
TRANSPORT_ROLE_BOOTSTRAP: TransportRole
TRANSPORT_ROLE_RELAY: TransportRole
TRANSPORT_ROLE_CLIENT: TransportRole
STATE_UNSPECIFIED: State
STATE_ACTIVE: State
STATE_REVOKED: State
STATE_EXPIRED: State
OUTAGE_POLICY_UNSPECIFIED: OutagePolicy
OUTAGE_POLICY_FAIL_CLOSED: OutagePolicy
OUTAGE_POLICY_SERVE_LAST_VERIFIED: OutagePolicy
PROVIDER_UNSPECIFIED: Provider
PROVIDER_GOOGLE: Provider
PROVIDER_GITHUB: Provider

class CreateSignInChallengeRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class CreateSignInChallengeResponse(_message.Message):
    __slots__ = ("nonce", "expires_at", "network_fingerprint", "rp_id", "attestation_required", "audience")
    NONCE_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    NETWORK_FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    RP_ID_FIELD_NUMBER: _ClassVar[int]
    ATTESTATION_REQUIRED_FIELD_NUMBER: _ClassVar[int]
    AUDIENCE_FIELD_NUMBER: _ClassVar[int]
    nonce: bytes
    expires_at: _timestamp_pb2.Timestamp
    network_fingerprint: str
    rp_id: str
    attestation_required: bool
    audience: str
    def __init__(self, nonce: _Optional[bytes] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., network_fingerprint: _Optional[str] = ..., rp_id: _Optional[str] = ..., attestation_required: _Optional[bool] = ..., audience: _Optional[str] = ...) -> None: ...

class VerifySignInRequest(_message.Message):
    __slots__ = ("nonce", "key", "passkey", "one_time_code")
    NONCE_FIELD_NUMBER: _ClassVar[int]
    KEY_FIELD_NUMBER: _ClassVar[int]
    PASSKEY_FIELD_NUMBER: _ClassVar[int]
    ONE_TIME_CODE_FIELD_NUMBER: _ClassVar[int]
    nonce: bytes
    key: KeySignature
    passkey: WebAuthnAssertion
    one_time_code: str
    def __init__(self, nonce: _Optional[bytes] = ..., key: _Optional[_Union[KeySignature, _Mapping]] = ..., passkey: _Optional[_Union[WebAuthnAssertion, _Mapping]] = ..., one_time_code: _Optional[str] = ...) -> None: ...

class KeySignature(_message.Message):
    __slots__ = ("credential_id", "signature")
    CREDENTIAL_ID_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    credential_id: str
    signature: bytes
    def __init__(self, credential_id: _Optional[str] = ..., signature: _Optional[bytes] = ...) -> None: ...

class WebAuthnAssertion(_message.Message):
    __slots__ = ("credential_id", "client_data_json", "authenticator_data", "signature", "user_handle")
    CREDENTIAL_ID_FIELD_NUMBER: _ClassVar[int]
    CLIENT_DATA_JSON_FIELD_NUMBER: _ClassVar[int]
    AUTHENTICATOR_DATA_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    USER_HANDLE_FIELD_NUMBER: _ClassVar[int]
    credential_id: str
    client_data_json: bytes
    authenticator_data: bytes
    signature: bytes
    user_handle: bytes
    def __init__(self, credential_id: _Optional[str] = ..., client_data_json: _Optional[bytes] = ..., authenticator_data: _Optional[bytes] = ..., signature: _Optional[bytes] = ..., user_handle: _Optional[bytes] = ...) -> None: ...

class VerifySignInResponse(_message.Message):
    __slots__ = ("session", "person")
    SESSION_FIELD_NUMBER: _ClassVar[int]
    PERSON_FIELD_NUMBER: _ClassVar[int]
    session: Session
    person: Person
    def __init__(self, session: _Optional[_Union[Session, _Mapping]] = ..., person: _Optional[_Union[Person, _Mapping]] = ...) -> None: ...

class CreateOneTimeCodeRequest(_message.Message):
    __slots__ = ("nonce", "key")
    NONCE_FIELD_NUMBER: _ClassVar[int]
    KEY_FIELD_NUMBER: _ClassVar[int]
    nonce: bytes
    key: KeySignature
    def __init__(self, nonce: _Optional[bytes] = ..., key: _Optional[_Union[KeySignature, _Mapping]] = ...) -> None: ...

class CreateOneTimeCodeResponse(_message.Message):
    __slots__ = ("code", "expires_at")
    CODE_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    code: str
    expires_at: _timestamp_pb2.Timestamp
    def __init__(self, code: _Optional[str] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class Session(_message.Message):
    __slots__ = ("id", "person_id", "credential_id", "created_at", "last_used_at", "idle_expires_at", "expires_at", "needs_reauth", "current", "client", "page_secret")
    ID_FIELD_NUMBER: _ClassVar[int]
    PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    CREDENTIAL_ID_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    LAST_USED_AT_FIELD_NUMBER: _ClassVar[int]
    IDLE_EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    NEEDS_REAUTH_FIELD_NUMBER: _ClassVar[int]
    CURRENT_FIELD_NUMBER: _ClassVar[int]
    CLIENT_FIELD_NUMBER: _ClassVar[int]
    PAGE_SECRET_FIELD_NUMBER: _ClassVar[int]
    id: str
    person_id: str
    credential_id: str
    created_at: _timestamp_pb2.Timestamp
    last_used_at: _timestamp_pb2.Timestamp
    idle_expires_at: _timestamp_pb2.Timestamp
    expires_at: _timestamp_pb2.Timestamp
    needs_reauth: bool
    current: bool
    client: str
    page_secret: str
    def __init__(self, id: _Optional[str] = ..., person_id: _Optional[str] = ..., credential_id: _Optional[str] = ..., created_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_used_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., idle_expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., needs_reauth: _Optional[bool] = ..., current: _Optional[bool] = ..., client: _Optional[str] = ..., page_secret: _Optional[str] = ...) -> None: ...

class GetSessionRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetSessionResponse(_message.Message):
    __slots__ = ("session", "person")
    SESSION_FIELD_NUMBER: _ClassVar[int]
    PERSON_FIELD_NUMBER: _ClassVar[int]
    session: Session
    person: Person
    def __init__(self, session: _Optional[_Union[Session, _Mapping]] = ..., person: _Optional[_Union[Person, _Mapping]] = ...) -> None: ...

class ListSessionsRequest(_message.Message):
    __slots__ = ("person_id", "page_size", "page_token")
    PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    person_id: str
    page_size: int
    page_token: str
    def __init__(self, person_id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListSessionsResponse(_message.Message):
    __slots__ = ("sessions", "next_page_token", "total_size")
    SESSIONS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    sessions: _containers.RepeatedCompositeFieldContainer[Session]
    next_page_token: str
    total_size: int
    def __init__(self, sessions: _Optional[_Iterable[_Union[Session, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class RevokeSessionRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class RevokeSessionResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class SignOutRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class SignOutResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetAuthorityStatusRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetAuthorityStatusResponse(_message.Message):
    __slots__ = ("lease_state", "lease_expires_at", "last_verified_at", "serve_last_verified_until", "epoch", "certificate_not_after", "head_seq", "head_hash", "nodes", "outage", "certificate_superseded")
    class LeaseState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        LEASE_STATE_UNSPECIFIED: _ClassVar[GetAuthorityStatusResponse.LeaseState]
        LEASE_STATE_OK: _ClassVar[GetAuthorityStatusResponse.LeaseState]
        LEASE_STATE_RECONNECTING: _ClassVar[GetAuthorityStatusResponse.LeaseState]
        LEASE_STATE_SERVING_LAST_VERIFIED: _ClassVar[GetAuthorityStatusResponse.LeaseState]
        LEASE_STATE_OFF: _ClassVar[GetAuthorityStatusResponse.LeaseState]
        LEASE_STATE_NOT_VOTER: _ClassVar[GetAuthorityStatusResponse.LeaseState]
    LEASE_STATE_UNSPECIFIED: GetAuthorityStatusResponse.LeaseState
    LEASE_STATE_OK: GetAuthorityStatusResponse.LeaseState
    LEASE_STATE_RECONNECTING: GetAuthorityStatusResponse.LeaseState
    LEASE_STATE_SERVING_LAST_VERIFIED: GetAuthorityStatusResponse.LeaseState
    LEASE_STATE_OFF: GetAuthorityStatusResponse.LeaseState
    LEASE_STATE_NOT_VOTER: GetAuthorityStatusResponse.LeaseState
    LEASE_STATE_FIELD_NUMBER: _ClassVar[int]
    LEASE_EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    LAST_VERIFIED_AT_FIELD_NUMBER: _ClassVar[int]
    SERVE_LAST_VERIFIED_UNTIL_FIELD_NUMBER: _ClassVar[int]
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    CERTIFICATE_NOT_AFTER_FIELD_NUMBER: _ClassVar[int]
    HEAD_SEQ_FIELD_NUMBER: _ClassVar[int]
    HEAD_HASH_FIELD_NUMBER: _ClassVar[int]
    NODES_FIELD_NUMBER: _ClassVar[int]
    OUTAGE_FIELD_NUMBER: _ClassVar[int]
    CERTIFICATE_SUPERSEDED_FIELD_NUMBER: _ClassVar[int]
    lease_state: GetAuthorityStatusResponse.LeaseState
    lease_expires_at: _timestamp_pb2.Timestamp
    last_verified_at: _timestamp_pb2.Timestamp
    serve_last_verified_until: _timestamp_pb2.Timestamp
    epoch: int
    certificate_not_after: _timestamp_pb2.Timestamp
    head_seq: int
    head_hash: bytes
    nodes: _containers.RepeatedCompositeFieldContainer[AuthorityNode]
    outage: OutagePolicy
    certificate_superseded: bool
    def __init__(self, lease_state: _Optional[_Union[GetAuthorityStatusResponse.LeaseState, str]] = ..., lease_expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_verified_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., serve_last_verified_until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., epoch: _Optional[int] = ..., certificate_not_after: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., head_seq: _Optional[int] = ..., head_hash: _Optional[bytes] = ..., nodes: _Optional[_Iterable[_Union[AuthorityNode, _Mapping]]] = ..., outage: _Optional[_Union[OutagePolicy, str]] = ..., certificate_superseded: _Optional[bool] = ...) -> None: ...

class AuthorityNode(_message.Message):
    __slots__ = ("peer_id", "leader", "reachable")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    LEADER_FIELD_NUMBER: _ClassVar[int]
    REACHABLE_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    leader: bool
    reachable: bool
    def __init__(self, peer_id: _Optional[str] = ..., leader: _Optional[bool] = ..., reachable: _Optional[bool] = ...) -> None: ...

class Person(_message.Message):
    __slots__ = ("id", "display_name", "owner", "grants", "state", "created_at", "suspended")
    ID_FIELD_NUMBER: _ClassVar[int]
    DISPLAY_NAME_FIELD_NUMBER: _ClassVar[int]
    OWNER_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    SUSPENDED_FIELD_NUMBER: _ClassVar[int]
    id: str
    display_name: str
    owner: bool
    grants: _containers.RepeatedCompositeFieldContainer[Grant]
    state: State
    created_at: _timestamp_pb2.Timestamp
    suspended: Suspension
    def __init__(self, id: _Optional[str] = ..., display_name: _Optional[str] = ..., owner: _Optional[bool] = ..., grants: _Optional[_Iterable[_Union[Grant, _Mapping]]] = ..., state: _Optional[_Union[State, str]] = ..., created_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., suspended: _Optional[_Union[Suspension, _Mapping]] = ...) -> None: ...

class Grant(_message.Message):
    __slots__ = ("id", "principal_id", "role", "resource", "grants", "expires_at")
    ID_FIELD_NUMBER: _ClassVar[int]
    PRINCIPAL_ID_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    RESOURCE_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    id: str
    principal_id: str
    role: Role
    resource: str
    grants: _containers.RepeatedScalarFieldContainer[str]
    expires_at: _timestamp_pb2.Timestamp
    def __init__(self, id: _Optional[str] = ..., principal_id: _Optional[str] = ..., role: _Optional[_Union[Role, str]] = ..., resource: _Optional[str] = ..., grants: _Optional[_Iterable[str]] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ListPersonsRequest(_message.Message):
    __slots__ = ("page_size", "page_token", "include_revoked")
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_REVOKED_FIELD_NUMBER: _ClassVar[int]
    page_size: int
    page_token: str
    include_revoked: bool
    def __init__(self, page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., include_revoked: _Optional[bool] = ...) -> None: ...

class ListPersonsResponse(_message.Message):
    __slots__ = ("persons", "next_page_token", "total_size")
    PERSONS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    persons: _containers.RepeatedCompositeFieldContainer[Person]
    next_page_token: str
    total_size: int
    def __init__(self, persons: _Optional[_Iterable[_Union[Person, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class GetPersonRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetPersonResponse(_message.Message):
    __slots__ = ("person",)
    PERSON_FIELD_NUMBER: _ClassVar[int]
    person: Person
    def __init__(self, person: _Optional[_Union[Person, _Mapping]] = ...) -> None: ...

class Credential(_message.Message):
    __slots__ = ("id", "person_id", "kind", "label", "key_type", "fingerprint", "peer_id", "transport_role", "aaguid", "state", "created_at", "last_used_at")
    class Kind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        KIND_UNSPECIFIED: _ClassVar[Credential.Kind]
        KIND_DEVICE_KEY: _ClassVar[Credential.Kind]
        KIND_PASSKEY: _ClassVar[Credential.Kind]
    KIND_UNSPECIFIED: Credential.Kind
    KIND_DEVICE_KEY: Credential.Kind
    KIND_PASSKEY: Credential.Kind
    ID_FIELD_NUMBER: _ClassVar[int]
    PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    LABEL_FIELD_NUMBER: _ClassVar[int]
    KEY_TYPE_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    TRANSPORT_ROLE_FIELD_NUMBER: _ClassVar[int]
    AAGUID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    LAST_USED_AT_FIELD_NUMBER: _ClassVar[int]
    id: str
    person_id: str
    kind: Credential.Kind
    label: str
    key_type: KeyType
    fingerprint: str
    peer_id: str
    transport_role: TransportRole
    aaguid: str
    state: State
    created_at: _timestamp_pb2.Timestamp
    last_used_at: _timestamp_pb2.Timestamp
    def __init__(self, id: _Optional[str] = ..., person_id: _Optional[str] = ..., kind: _Optional[_Union[Credential.Kind, str]] = ..., label: _Optional[str] = ..., key_type: _Optional[_Union[KeyType, str]] = ..., fingerprint: _Optional[str] = ..., peer_id: _Optional[str] = ..., transport_role: _Optional[_Union[TransportRole, str]] = ..., aaguid: _Optional[str] = ..., state: _Optional[_Union[State, str]] = ..., created_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., last_used_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ListCredentialsRequest(_message.Message):
    __slots__ = ("person_id", "page_size", "page_token")
    PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    person_id: str
    page_size: int
    page_token: str
    def __init__(self, person_id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListCredentialsResponse(_message.Message):
    __slots__ = ("credentials", "next_page_token", "total_size")
    CREDENTIALS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    credentials: _containers.RepeatedCompositeFieldContainer[Credential]
    next_page_token: str
    total_size: int
    def __init__(self, credentials: _Optional[_Iterable[_Union[Credential, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class NewCredential(_message.Message):
    __slots__ = ("label", "device_key", "passkey")
    LABEL_FIELD_NUMBER: _ClassVar[int]
    DEVICE_KEY_FIELD_NUMBER: _ClassVar[int]
    PASSKEY_FIELD_NUMBER: _ClassVar[int]
    label: str
    device_key: DeviceKey
    passkey: WebAuthnRegistration
    def __init__(self, label: _Optional[str] = ..., device_key: _Optional[_Union[DeviceKey, _Mapping]] = ..., passkey: _Optional[_Union[WebAuthnRegistration, _Mapping]] = ...) -> None: ...

class DeviceKey(_message.Message):
    __slots__ = ("key_type", "public_key", "signature", "transport_role")
    KEY_TYPE_FIELD_NUMBER: _ClassVar[int]
    PUBLIC_KEY_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    TRANSPORT_ROLE_FIELD_NUMBER: _ClassVar[int]
    key_type: KeyType
    public_key: bytes
    signature: bytes
    transport_role: TransportRole
    def __init__(self, key_type: _Optional[_Union[KeyType, str]] = ..., public_key: _Optional[bytes] = ..., signature: _Optional[bytes] = ..., transport_role: _Optional[_Union[TransportRole, str]] = ...) -> None: ...

class WebAuthnRegistration(_message.Message):
    __slots__ = ("client_data_json", "attestation_object")
    CLIENT_DATA_JSON_FIELD_NUMBER: _ClassVar[int]
    ATTESTATION_OBJECT_FIELD_NUMBER: _ClassVar[int]
    client_data_json: bytes
    attestation_object: bytes
    def __init__(self, client_data_json: _Optional[bytes] = ..., attestation_object: _Optional[bytes] = ...) -> None: ...

class AddCredentialRequest(_message.Message):
    __slots__ = ("nonce", "credential")
    NONCE_FIELD_NUMBER: _ClassVar[int]
    CREDENTIAL_FIELD_NUMBER: _ClassVar[int]
    nonce: bytes
    credential: NewCredential
    def __init__(self, nonce: _Optional[bytes] = ..., credential: _Optional[_Union[NewCredential, _Mapping]] = ...) -> None: ...

class AddCredentialResponse(_message.Message):
    __slots__ = ("credential",)
    CREDENTIAL_FIELD_NUMBER: _ClassVar[int]
    credential: Credential
    def __init__(self, credential: _Optional[_Union[Credential, _Mapping]] = ...) -> None: ...

class Workload(_message.Message):
    __slots__ = ("id", "peer_id", "name", "transport_role", "owner_person_id", "state", "grants", "created_at", "transport_roles")
    ID_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    TRANSPORT_ROLE_FIELD_NUMBER: _ClassVar[int]
    OWNER_PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    TRANSPORT_ROLES_FIELD_NUMBER: _ClassVar[int]
    id: str
    peer_id: str
    name: str
    transport_role: TransportRole
    owner_person_id: str
    state: State
    grants: _containers.RepeatedCompositeFieldContainer[Grant]
    created_at: _timestamp_pb2.Timestamp
    transport_roles: _containers.RepeatedScalarFieldContainer[TransportRole]
    def __init__(self, id: _Optional[str] = ..., peer_id: _Optional[str] = ..., name: _Optional[str] = ..., transport_role: _Optional[_Union[TransportRole, str]] = ..., owner_person_id: _Optional[str] = ..., state: _Optional[_Union[State, str]] = ..., grants: _Optional[_Iterable[_Union[Grant, _Mapping]]] = ..., created_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., transport_roles: _Optional[_Iterable[_Union[TransportRole, str]]] = ...) -> None: ...

class ListWorkloadsRequest(_message.Message):
    __slots__ = ("page_size", "page_token")
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    page_size: int
    page_token: str
    def __init__(self, page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListWorkloadsResponse(_message.Message):
    __slots__ = ("workloads", "next_page_token", "total_size")
    WORKLOADS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    workloads: _containers.RepeatedCompositeFieldContainer[Workload]
    next_page_token: str
    total_size: int
    def __init__(self, workloads: _Optional[_Iterable[_Union[Workload, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class AdmitWorkloadRequest(_message.Message):
    __slots__ = ("peer_id", "name", "transport_role", "transport_roles", "replace")
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    TRANSPORT_ROLE_FIELD_NUMBER: _ClassVar[int]
    TRANSPORT_ROLES_FIELD_NUMBER: _ClassVar[int]
    REPLACE_FIELD_NUMBER: _ClassVar[int]
    peer_id: str
    name: str
    transport_role: TransportRole
    transport_roles: _containers.RepeatedScalarFieldContainer[TransportRole]
    replace: bool
    def __init__(self, peer_id: _Optional[str] = ..., name: _Optional[str] = ..., transport_role: _Optional[_Union[TransportRole, str]] = ..., transport_roles: _Optional[_Iterable[_Union[TransportRole, str]]] = ..., replace: _Optional[bool] = ...) -> None: ...

class AdmitWorkloadResponse(_message.Message):
    __slots__ = ("workload",)
    WORKLOAD_FIELD_NUMBER: _ClassVar[int]
    workload: Workload
    def __init__(self, workload: _Optional[_Union[Workload, _Mapping]] = ...) -> None: ...

class Invite(_message.Message):
    __slots__ = ("id", "role", "created_by_person_id", "created_at", "expires_at", "state", "used_by_person_id", "grants", "access_ttl", "display_name", "code_required", "phase", "used_at", "used_client", "person_state", "access_expires_at", "invitee_name", "invitee_email")
    class Phase(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        PHASE_UNSPECIFIED: _ClassVar[Invite.Phase]
        PHASE_SENT: _ClassVar[Invite.Phase]
        PHASE_USED: _ClassVar[Invite.Phase]
        PHASE_EXPIRED: _ClassVar[Invite.Phase]
        PHASE_REVOKED: _ClassVar[Invite.Phase]
        PHASE_BURNED: _ClassVar[Invite.Phase]
        PHASE_RESTING: _ClassVar[Invite.Phase]
    PHASE_UNSPECIFIED: Invite.Phase
    PHASE_SENT: Invite.Phase
    PHASE_USED: Invite.Phase
    PHASE_EXPIRED: Invite.Phase
    PHASE_REVOKED: Invite.Phase
    PHASE_BURNED: Invite.Phase
    PHASE_RESTING: Invite.Phase
    ID_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    CREATED_BY_PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    USED_BY_PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    ACCESS_TTL_FIELD_NUMBER: _ClassVar[int]
    DISPLAY_NAME_FIELD_NUMBER: _ClassVar[int]
    CODE_REQUIRED_FIELD_NUMBER: _ClassVar[int]
    PHASE_FIELD_NUMBER: _ClassVar[int]
    USED_AT_FIELD_NUMBER: _ClassVar[int]
    USED_CLIENT_FIELD_NUMBER: _ClassVar[int]
    PERSON_STATE_FIELD_NUMBER: _ClassVar[int]
    ACCESS_EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    INVITEE_NAME_FIELD_NUMBER: _ClassVar[int]
    INVITEE_EMAIL_FIELD_NUMBER: _ClassVar[int]
    id: str
    role: Role
    created_by_person_id: str
    created_at: _timestamp_pb2.Timestamp
    expires_at: _timestamp_pb2.Timestamp
    state: State
    used_by_person_id: str
    grants: _containers.RepeatedScalarFieldContainer[str]
    access_ttl: _duration_pb2.Duration
    display_name: str
    code_required: bool
    phase: Invite.Phase
    used_at: _timestamp_pb2.Timestamp
    used_client: str
    person_state: State
    access_expires_at: _timestamp_pb2.Timestamp
    invitee_name: str
    invitee_email: str
    def __init__(self, id: _Optional[str] = ..., role: _Optional[_Union[Role, str]] = ..., created_by_person_id: _Optional[str] = ..., created_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., state: _Optional[_Union[State, str]] = ..., used_by_person_id: _Optional[str] = ..., grants: _Optional[_Iterable[str]] = ..., access_ttl: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., display_name: _Optional[str] = ..., code_required: _Optional[bool] = ..., phase: _Optional[_Union[Invite.Phase, str]] = ..., used_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., used_client: _Optional[str] = ..., person_state: _Optional[_Union[State, str]] = ..., access_expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., invitee_name: _Optional[str] = ..., invitee_email: _Optional[str] = ...) -> None: ...

class CreateInviteRequest(_message.Message):
    __slots__ = ("role", "ttl", "grants", "access_ttl", "display_name", "require_code", "invitee_name", "invitee_email")
    ROLE_FIELD_NUMBER: _ClassVar[int]
    TTL_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    ACCESS_TTL_FIELD_NUMBER: _ClassVar[int]
    DISPLAY_NAME_FIELD_NUMBER: _ClassVar[int]
    REQUIRE_CODE_FIELD_NUMBER: _ClassVar[int]
    INVITEE_NAME_FIELD_NUMBER: _ClassVar[int]
    INVITEE_EMAIL_FIELD_NUMBER: _ClassVar[int]
    role: Role
    ttl: _duration_pb2.Duration
    grants: _containers.RepeatedScalarFieldContainer[str]
    access_ttl: _duration_pb2.Duration
    display_name: str
    require_code: bool
    invitee_name: str
    invitee_email: str
    def __init__(self, role: _Optional[_Union[Role, str]] = ..., ttl: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., grants: _Optional[_Iterable[str]] = ..., access_ttl: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., display_name: _Optional[str] = ..., require_code: _Optional[bool] = ..., invitee_name: _Optional[str] = ..., invitee_email: _Optional[str] = ...) -> None: ...

class CreateInviteResponse(_message.Message):
    __slots__ = ("invite", "token", "link", "code")
    INVITE_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    LINK_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    invite: Invite
    token: str
    link: str
    code: str
    def __init__(self, invite: _Optional[_Union[Invite, _Mapping]] = ..., token: _Optional[str] = ..., link: _Optional[str] = ..., code: _Optional[str] = ...) -> None: ...

class ListInvitesRequest(_message.Message):
    __slots__ = ("page_size", "page_token")
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    page_size: int
    page_token: str
    def __init__(self, page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListInvitesResponse(_message.Message):
    __slots__ = ("invites", "next_page_token", "total_size")
    INVITES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    invites: _containers.RepeatedCompositeFieldContainer[Invite]
    next_page_token: str
    total_size: int
    def __init__(self, invites: _Optional[_Iterable[_Union[Invite, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class PeekInviteRequest(_message.Message):
    __slots__ = ("token",)
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    token: str
    def __init__(self, token: _Optional[str] = ...) -> None: ...

class PeekInviteResponse(_message.Message):
    __slots__ = ("state", "display_name", "expires_at", "role", "grants", "read_only", "access_ttl", "tester_requests_per_second", "tester_calls_per_second", "used_device_kind")
    class State(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        STATE_UNSPECIFIED: _ClassVar[PeekInviteResponse.State]
        STATE_VALID: _ClassVar[PeekInviteResponse.State]
        STATE_NEEDS_CODE: _ClassVar[PeekInviteResponse.State]
        STATE_USED: _ClassVar[PeekInviteResponse.State]
        STATE_EXPIRED: _ClassVar[PeekInviteResponse.State]
        STATE_REVOKED: _ClassVar[PeekInviteResponse.State]
    STATE_UNSPECIFIED: PeekInviteResponse.State
    STATE_VALID: PeekInviteResponse.State
    STATE_NEEDS_CODE: PeekInviteResponse.State
    STATE_USED: PeekInviteResponse.State
    STATE_EXPIRED: PeekInviteResponse.State
    STATE_REVOKED: PeekInviteResponse.State
    STATE_FIELD_NUMBER: _ClassVar[int]
    DISPLAY_NAME_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    READ_ONLY_FIELD_NUMBER: _ClassVar[int]
    ACCESS_TTL_FIELD_NUMBER: _ClassVar[int]
    TESTER_REQUESTS_PER_SECOND_FIELD_NUMBER: _ClassVar[int]
    TESTER_CALLS_PER_SECOND_FIELD_NUMBER: _ClassVar[int]
    USED_DEVICE_KIND_FIELD_NUMBER: _ClassVar[int]
    state: PeekInviteResponse.State
    display_name: str
    expires_at: _timestamp_pb2.Timestamp
    role: Role
    grants: _containers.RepeatedScalarFieldContainer[str]
    read_only: bool
    access_ttl: _duration_pb2.Duration
    tester_requests_per_second: float
    tester_calls_per_second: float
    used_device_kind: str
    def __init__(self, state: _Optional[_Union[PeekInviteResponse.State, str]] = ..., display_name: _Optional[str] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., role: _Optional[_Union[Role, str]] = ..., grants: _Optional[_Iterable[str]] = ..., read_only: _Optional[bool] = ..., access_ttl: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., tester_requests_per_second: _Optional[float] = ..., tester_calls_per_second: _Optional[float] = ..., used_device_kind: _Optional[str] = ...) -> None: ...

class AcceptInviteRequest(_message.Message):
    __slots__ = ("token", "nonce", "display_name", "credential", "code")
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    NONCE_FIELD_NUMBER: _ClassVar[int]
    DISPLAY_NAME_FIELD_NUMBER: _ClassVar[int]
    CREDENTIAL_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    token: str
    nonce: bytes
    display_name: str
    credential: NewCredential
    code: str
    def __init__(self, token: _Optional[str] = ..., nonce: _Optional[bytes] = ..., display_name: _Optional[str] = ..., credential: _Optional[_Union[NewCredential, _Mapping]] = ..., code: _Optional[str] = ...) -> None: ...

class AcceptInviteResponse(_message.Message):
    __slots__ = ("person", "session")
    PERSON_FIELD_NUMBER: _ClassVar[int]
    SESSION_FIELD_NUMBER: _ClassVar[int]
    person: Person
    session: Session
    def __init__(self, person: _Optional[_Union[Person, _Mapping]] = ..., session: _Optional[_Union[Session, _Mapping]] = ...) -> None: ...

class GrantRoleRequest(_message.Message):
    __slots__ = ("principal_id", "role", "resource", "grants", "ttl")
    PRINCIPAL_ID_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    RESOURCE_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    TTL_FIELD_NUMBER: _ClassVar[int]
    principal_id: str
    role: Role
    resource: str
    grants: _containers.RepeatedScalarFieldContainer[str]
    ttl: _duration_pb2.Duration
    def __init__(self, principal_id: _Optional[str] = ..., role: _Optional[_Union[Role, str]] = ..., resource: _Optional[str] = ..., grants: _Optional[_Iterable[str]] = ..., ttl: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ...) -> None: ...

class GrantRoleResponse(_message.Message):
    __slots__ = ("grant",)
    GRANT_FIELD_NUMBER: _ClassVar[int]
    grant: Grant
    def __init__(self, grant: _Optional[_Union[Grant, _Mapping]] = ...) -> None: ...

class RevokeRoleRequest(_message.Message):
    __slots__ = ("grant_id", "principal_id", "grants")
    GRANT_ID_FIELD_NUMBER: _ClassVar[int]
    PRINCIPAL_ID_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    grant_id: str
    principal_id: str
    grants: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, grant_id: _Optional[str] = ..., principal_id: _Optional[str] = ..., grants: _Optional[_Iterable[str]] = ...) -> None: ...

class RevokeRoleResponse(_message.Message):
    __slots__ = ("grant_ids",)
    GRANT_IDS_FIELD_NUMBER: _ClassVar[int]
    grant_ids: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, grant_ids: _Optional[_Iterable[str]] = ...) -> None: ...

class RevokeRequest(_message.Message):
    __slots__ = ("person_id", "credential_id", "workload_id", "invite_id", "reason")
    PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    CREDENTIAL_ID_FIELD_NUMBER: _ClassVar[int]
    WORKLOAD_ID_FIELD_NUMBER: _ClassVar[int]
    INVITE_ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    person_id: str
    credential_id: str
    workload_id: str
    invite_id: str
    reason: str
    def __init__(self, person_id: _Optional[str] = ..., credential_id: _Optional[str] = ..., workload_id: _Optional[str] = ..., invite_id: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class RevokeResponse(_message.Message):
    __slots__ = ("seq", "removal_id", "committed_at", "outcome", "retry_after", "approvals_needed", "approvals_have", "closed_sessions", "closed_connections", "staying_workloads", "staying_workloads_total", "resting_invites")
    class Outcome(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        OUTCOME_UNSPECIFIED: _ClassVar[RevokeResponse.Outcome]
        OUTCOME_REMOVED: _ClassVar[RevokeResponse.Outcome]
        OUTCOME_SUSPENDED: _ClassVar[RevokeResponse.Outcome]
        OUTCOME_NEEDS_APPROVAL: _ClassVar[RevokeResponse.Outcome]
        OUTCOME_WAIT: _ClassVar[RevokeResponse.Outcome]
    OUTCOME_UNSPECIFIED: RevokeResponse.Outcome
    OUTCOME_REMOVED: RevokeResponse.Outcome
    OUTCOME_SUSPENDED: RevokeResponse.Outcome
    OUTCOME_NEEDS_APPROVAL: RevokeResponse.Outcome
    OUTCOME_WAIT: RevokeResponse.Outcome
    SEQ_FIELD_NUMBER: _ClassVar[int]
    REMOVAL_ID_FIELD_NUMBER: _ClassVar[int]
    COMMITTED_AT_FIELD_NUMBER: _ClassVar[int]
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    RETRY_AFTER_FIELD_NUMBER: _ClassVar[int]
    APPROVALS_NEEDED_FIELD_NUMBER: _ClassVar[int]
    APPROVALS_HAVE_FIELD_NUMBER: _ClassVar[int]
    CLOSED_SESSIONS_FIELD_NUMBER: _ClassVar[int]
    CLOSED_CONNECTIONS_FIELD_NUMBER: _ClassVar[int]
    STAYING_WORKLOADS_FIELD_NUMBER: _ClassVar[int]
    STAYING_WORKLOADS_TOTAL_FIELD_NUMBER: _ClassVar[int]
    RESTING_INVITES_FIELD_NUMBER: _ClassVar[int]
    seq: int
    removal_id: str
    committed_at: _timestamp_pb2.Timestamp
    outcome: RevokeResponse.Outcome
    retry_after: _duration_pb2.Duration
    approvals_needed: int
    approvals_have: int
    closed_sessions: int
    closed_connections: int
    staying_workloads: _containers.RepeatedCompositeFieldContainer[Workload]
    staying_workloads_total: int
    resting_invites: _containers.RepeatedCompositeFieldContainer[Invite]
    def __init__(self, seq: _Optional[int] = ..., removal_id: _Optional[str] = ..., committed_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., outcome: _Optional[_Union[RevokeResponse.Outcome, str]] = ..., retry_after: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., approvals_needed: _Optional[int] = ..., approvals_have: _Optional[int] = ..., closed_sessions: _Optional[int] = ..., closed_connections: _Optional[int] = ..., staying_workloads: _Optional[_Iterable[_Union[Workload, _Mapping]]] = ..., staying_workloads_total: _Optional[int] = ..., resting_invites: _Optional[_Iterable[_Union[Invite, _Mapping]]] = ...) -> None: ...

class LiftSuspensionRequest(_message.Message):
    __slots__ = ("person_id", "reason", "signature")
    PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    person_id: str
    reason: str
    signature: bytes
    def __init__(self, person_id: _Optional[str] = ..., reason: _Optional[str] = ..., signature: _Optional[bytes] = ...) -> None: ...

class LiftSuspensionResponse(_message.Message):
    __slots__ = ("seq", "payload", "domain")
    SEQ_FIELD_NUMBER: _ClassVar[int]
    PAYLOAD_FIELD_NUMBER: _ClassVar[int]
    DOMAIN_FIELD_NUMBER: _ClassVar[int]
    seq: int
    payload: bytes
    domain: str
    def __init__(self, seq: _Optional[int] = ..., payload: _Optional[bytes] = ..., domain: _Optional[str] = ...) -> None: ...

class Suspension(_message.Message):
    __slots__ = ("since", "by", "removal_id", "approvals_needed", "approvals_have", "lifted_at")
    SINCE_FIELD_NUMBER: _ClassVar[int]
    BY_FIELD_NUMBER: _ClassVar[int]
    REMOVAL_ID_FIELD_NUMBER: _ClassVar[int]
    APPROVALS_NEEDED_FIELD_NUMBER: _ClassVar[int]
    APPROVALS_HAVE_FIELD_NUMBER: _ClassVar[int]
    LIFTED_AT_FIELD_NUMBER: _ClassVar[int]
    since: _timestamp_pb2.Timestamp
    by: str
    removal_id: str
    approvals_needed: int
    approvals_have: int
    lifted_at: _timestamp_pb2.Timestamp
    def __init__(self, since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., by: _Optional[str] = ..., removal_id: _Optional[str] = ..., approvals_needed: _Optional[int] = ..., approvals_have: _Optional[int] = ..., lifted_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class WatchRemovalRequest(_message.Message):
    __slots__ = ("removal_id",)
    REMOVAL_ID_FIELD_NUMBER: _ClassVar[int]
    removal_id: str
    def __init__(self, removal_id: _Optional[str] = ...) -> None: ...

class GetRemovalRequest(_message.Message):
    __slots__ = ("removal_id",)
    REMOVAL_ID_FIELD_NUMBER: _ClassVar[int]
    removal_id: str
    def __init__(self, removal_id: _Optional[str] = ...) -> None: ...

class GetRemovalResponse(_message.Message):
    __slots__ = ("receipt",)
    RECEIPT_FIELD_NUMBER: _ClassVar[int]
    receipt: RemovalReceipt
    def __init__(self, receipt: _Optional[_Union[RemovalReceipt, _Mapping]] = ...) -> None: ...

class WatchRemovalResponse(_message.Message):
    __slots__ = ("removal_id", "step", "peer_id", "device_label", "n", "since_commit_ms", "peer_local_ms", "ok", "error", "reported_by")
    class Step(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        STEP_UNSPECIFIED: _ClassVar[WatchRemovalResponse.Step]
        STEP_COMMITTED: _ClassVar[WatchRemovalResponse.Step]
        STEP_SESSIONS_ENDED: _ClassVar[WatchRemovalResponse.Step]
        STEP_STREAMS_CUT: _ClassVar[WatchRemovalResponse.Step]
        STEP_KEYS_REVOKED: _ClassVar[WatchRemovalResponse.Step]
        STEP_GRANTS_DROPPED: _ClassVar[WatchRemovalResponse.Step]
        STEP_PROVIDER_REVOKED: _ClassVar[WatchRemovalResponse.Step]
        STEP_PEER_APPLIED: _ClassVar[WatchRemovalResponse.Step]
        STEP_PEER_CUT: _ClassVar[WatchRemovalResponse.Step]
        STEP_PEER_OFFLINE: _ClassVar[WatchRemovalResponse.Step]
        STEP_SHARED_SESSIONS_CLOSED: _ClassVar[WatchRemovalResponse.Step]
        STEP_DONE: _ClassVar[WatchRemovalResponse.Step]
        STEP_DONE_PARTIAL: _ClassVar[WatchRemovalResponse.Step]
        STEP_SUSPENDED: _ClassVar[WatchRemovalResponse.Step]
    STEP_UNSPECIFIED: WatchRemovalResponse.Step
    STEP_COMMITTED: WatchRemovalResponse.Step
    STEP_SESSIONS_ENDED: WatchRemovalResponse.Step
    STEP_STREAMS_CUT: WatchRemovalResponse.Step
    STEP_KEYS_REVOKED: WatchRemovalResponse.Step
    STEP_GRANTS_DROPPED: WatchRemovalResponse.Step
    STEP_PROVIDER_REVOKED: WatchRemovalResponse.Step
    STEP_PEER_APPLIED: WatchRemovalResponse.Step
    STEP_PEER_CUT: WatchRemovalResponse.Step
    STEP_PEER_OFFLINE: WatchRemovalResponse.Step
    STEP_SHARED_SESSIONS_CLOSED: WatchRemovalResponse.Step
    STEP_DONE: WatchRemovalResponse.Step
    STEP_DONE_PARTIAL: WatchRemovalResponse.Step
    STEP_SUSPENDED: WatchRemovalResponse.Step
    REMOVAL_ID_FIELD_NUMBER: _ClassVar[int]
    STEP_FIELD_NUMBER: _ClassVar[int]
    PEER_ID_FIELD_NUMBER: _ClassVar[int]
    DEVICE_LABEL_FIELD_NUMBER: _ClassVar[int]
    N_FIELD_NUMBER: _ClassVar[int]
    SINCE_COMMIT_MS_FIELD_NUMBER: _ClassVar[int]
    PEER_LOCAL_MS_FIELD_NUMBER: _ClassVar[int]
    OK_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    REPORTED_BY_FIELD_NUMBER: _ClassVar[int]
    removal_id: str
    step: WatchRemovalResponse.Step
    peer_id: str
    device_label: str
    n: int
    since_commit_ms: int
    peer_local_ms: int
    ok: bool
    error: str
    reported_by: str
    def __init__(self, removal_id: _Optional[str] = ..., step: _Optional[_Union[WatchRemovalResponse.Step, str]] = ..., peer_id: _Optional[str] = ..., device_label: _Optional[str] = ..., n: _Optional[int] = ..., since_commit_ms: _Optional[int] = ..., peer_local_ms: _Optional[int] = ..., ok: _Optional[bool] = ..., error: _Optional[str] = ..., reported_by: _Optional[str] = ...) -> None: ...

class RemovalReceipt(_message.Message):
    __slots__ = ("removal_id", "person_id", "reason", "removed_by", "requested_at", "committed_at", "events", "slowest_connected_ms", "offline_peers", "unconfirmed_peers", "partial", "suspension")
    REMOVAL_ID_FIELD_NUMBER: _ClassVar[int]
    PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    REMOVED_BY_FIELD_NUMBER: _ClassVar[int]
    REQUESTED_AT_FIELD_NUMBER: _ClassVar[int]
    COMMITTED_AT_FIELD_NUMBER: _ClassVar[int]
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    SLOWEST_CONNECTED_MS_FIELD_NUMBER: _ClassVar[int]
    OFFLINE_PEERS_FIELD_NUMBER: _ClassVar[int]
    UNCONFIRMED_PEERS_FIELD_NUMBER: _ClassVar[int]
    PARTIAL_FIELD_NUMBER: _ClassVar[int]
    SUSPENSION_FIELD_NUMBER: _ClassVar[int]
    removal_id: str
    person_id: str
    reason: str
    removed_by: str
    requested_at: _timestamp_pb2.Timestamp
    committed_at: _timestamp_pb2.Timestamp
    events: _containers.RepeatedCompositeFieldContainer[WatchRemovalResponse]
    slowest_connected_ms: int
    offline_peers: _containers.RepeatedScalarFieldContainer[str]
    unconfirmed_peers: _containers.RepeatedScalarFieldContainer[str]
    partial: bool
    suspension: Suspension
    def __init__(self, removal_id: _Optional[str] = ..., person_id: _Optional[str] = ..., reason: _Optional[str] = ..., removed_by: _Optional[str] = ..., requested_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., committed_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., events: _Optional[_Iterable[_Union[WatchRemovalResponse, _Mapping]]] = ..., slowest_connected_ms: _Optional[int] = ..., offline_peers: _Optional[_Iterable[str]] = ..., unconfirmed_peers: _Optional[_Iterable[str]] = ..., partial: _Optional[bool] = ..., suspension: _Optional[_Union[Suspension, _Mapping]] = ...) -> None: ...

class ConfirmRemovalStepRequest(_message.Message):
    __slots__ = ("removal_id", "step", "n", "took_ms")
    REMOVAL_ID_FIELD_NUMBER: _ClassVar[int]
    STEP_FIELD_NUMBER: _ClassVar[int]
    N_FIELD_NUMBER: _ClassVar[int]
    TOOK_MS_FIELD_NUMBER: _ClassVar[int]
    removal_id: str
    step: WatchRemovalResponse.Step
    n: int
    took_ms: int
    def __init__(self, removal_id: _Optional[str] = ..., step: _Optional[_Union[WatchRemovalResponse.Step, str]] = ..., n: _Optional[int] = ..., took_ms: _Optional[int] = ...) -> None: ...

class ConfirmRemovalStepResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class NetworkPolicy(_message.Message):
    __slots__ = ("session_profile", "idle_timeout", "absolute_timeout", "outage", "outage_minutes", "names", "epoch_lifetime", "authenticators")
    class SessionProfile(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        SESSION_PROFILE_UNSPECIFIED: _ClassVar[NetworkPolicy.SessionProfile]
        SESSION_PROFILE_PERSONAL: _ClassVar[NetworkPolicy.SessionProfile]
        SESSION_PROFILE_ENTERPRISE: _ClassVar[NetworkPolicy.SessionProfile]
    SESSION_PROFILE_UNSPECIFIED: NetworkPolicy.SessionProfile
    SESSION_PROFILE_PERSONAL: NetworkPolicy.SessionProfile
    SESSION_PROFILE_ENTERPRISE: NetworkPolicy.SessionProfile
    class Names(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        NAMES_UNSPECIFIED: _ClassVar[NetworkPolicy.Names]
        NAMES_SHARED: _ClassVar[NetworkPolicy.Names]
        NAMES_ADMINS: _ClassVar[NetworkPolicy.Names]
        NAMES_LOCAL: _ClassVar[NetworkPolicy.Names]
    NAMES_UNSPECIFIED: NetworkPolicy.Names
    NAMES_SHARED: NetworkPolicy.Names
    NAMES_ADMINS: NetworkPolicy.Names
    NAMES_LOCAL: NetworkPolicy.Names
    class Authenticators(_message.Message):
        __slots__ = ("aaguids", "refuse_synced", "attestation_roots")
        AAGUIDS_FIELD_NUMBER: _ClassVar[int]
        REFUSE_SYNCED_FIELD_NUMBER: _ClassVar[int]
        ATTESTATION_ROOTS_FIELD_NUMBER: _ClassVar[int]
        aaguids: _containers.RepeatedScalarFieldContainer[str]
        refuse_synced: bool
        attestation_roots: _containers.RepeatedScalarFieldContainer[bytes]
        def __init__(self, aaguids: _Optional[_Iterable[str]] = ..., refuse_synced: _Optional[bool] = ..., attestation_roots: _Optional[_Iterable[bytes]] = ...) -> None: ...
    SESSION_PROFILE_FIELD_NUMBER: _ClassVar[int]
    IDLE_TIMEOUT_FIELD_NUMBER: _ClassVar[int]
    ABSOLUTE_TIMEOUT_FIELD_NUMBER: _ClassVar[int]
    OUTAGE_FIELD_NUMBER: _ClassVar[int]
    OUTAGE_MINUTES_FIELD_NUMBER: _ClassVar[int]
    NAMES_FIELD_NUMBER: _ClassVar[int]
    EPOCH_LIFETIME_FIELD_NUMBER: _ClassVar[int]
    AUTHENTICATORS_FIELD_NUMBER: _ClassVar[int]
    session_profile: NetworkPolicy.SessionProfile
    idle_timeout: _duration_pb2.Duration
    absolute_timeout: _duration_pb2.Duration
    outage: OutagePolicy
    outage_minutes: int
    names: NetworkPolicy.Names
    epoch_lifetime: _duration_pb2.Duration
    authenticators: NetworkPolicy.Authenticators
    def __init__(self, session_profile: _Optional[_Union[NetworkPolicy.SessionProfile, str]] = ..., idle_timeout: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., absolute_timeout: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., outage: _Optional[_Union[OutagePolicy, str]] = ..., outage_minutes: _Optional[int] = ..., names: _Optional[_Union[NetworkPolicy.Names, str]] = ..., epoch_lifetime: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., authenticators: _Optional[_Union[NetworkPolicy.Authenticators, _Mapping]] = ...) -> None: ...

class GetNetworkPolicyRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetNetworkPolicyResponse(_message.Message):
    __slots__ = ("policy",)
    POLICY_FIELD_NUMBER: _ClassVar[int]
    policy: NetworkPolicy
    def __init__(self, policy: _Optional[_Union[NetworkPolicy, _Mapping]] = ...) -> None: ...

class SetNetworkPolicyRequest(_message.Message):
    __slots__ = ("policy",)
    POLICY_FIELD_NUMBER: _ClassVar[int]
    policy: NetworkPolicy
    def __init__(self, policy: _Optional[_Union[NetworkPolicy, _Mapping]] = ...) -> None: ...

class SetNetworkPolicyResponse(_message.Message):
    __slots__ = ("policy",)
    POLICY_FIELD_NUMBER: _ClassVar[int]
    policy: NetworkPolicy
    def __init__(self, policy: _Optional[_Union[NetworkPolicy, _Mapping]] = ...) -> None: ...

class Guardian(_message.Message):
    __slots__ = ("label", "key_type", "public_key", "fingerprint", "last_signed_at")
    LABEL_FIELD_NUMBER: _ClassVar[int]
    KEY_TYPE_FIELD_NUMBER: _ClassVar[int]
    PUBLIC_KEY_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    LAST_SIGNED_AT_FIELD_NUMBER: _ClassVar[int]
    label: str
    key_type: KeyType
    public_key: bytes
    fingerprint: str
    last_signed_at: _timestamp_pb2.Timestamp
    def __init__(self, label: _Optional[str] = ..., key_type: _Optional[_Union[KeyType, str]] = ..., public_key: _Optional[bytes] = ..., fingerprint: _Optional[str] = ..., last_signed_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class QuorumRequest(_message.Message):
    __slots__ = ("id", "kind", "payload", "threshold", "signers", "state", "expires_at", "error", "proved")
    class Kind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        KIND_UNSPECIFIED: _ClassVar[QuorumRequest.Kind]
        KIND_GUARDIAN_CHANGE: _ClassVar[QuorumRequest.Kind]
        KIND_REHEARSAL: _ClassVar[QuorumRequest.Kind]
        KIND_CA_REKEY: _ClassVar[QuorumRequest.Kind]
    KIND_UNSPECIFIED: QuorumRequest.Kind
    KIND_GUARDIAN_CHANGE: QuorumRequest.Kind
    KIND_REHEARSAL: QuorumRequest.Kind
    KIND_CA_REKEY: QuorumRequest.Kind
    class State(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        STATE_UNSPECIFIED: _ClassVar[QuorumRequest.State]
        STATE_OPEN: _ClassVar[QuorumRequest.State]
        STATE_DONE: _ClassVar[QuorumRequest.State]
        STATE_FAILED: _ClassVar[QuorumRequest.State]
        STATE_EXPIRED: _ClassVar[QuorumRequest.State]
        STATE_CANCELLED: _ClassVar[QuorumRequest.State]
    STATE_UNSPECIFIED: QuorumRequest.State
    STATE_OPEN: QuorumRequest.State
    STATE_DONE: QuorumRequest.State
    STATE_FAILED: QuorumRequest.State
    STATE_EXPIRED: QuorumRequest.State
    STATE_CANCELLED: QuorumRequest.State
    ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    PAYLOAD_FIELD_NUMBER: _ClassVar[int]
    THRESHOLD_FIELD_NUMBER: _ClassVar[int]
    SIGNERS_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    PROVED_FIELD_NUMBER: _ClassVar[int]
    id: str
    kind: QuorumRequest.Kind
    payload: bytes
    threshold: int
    signers: _containers.RepeatedScalarFieldContainer[str]
    state: QuorumRequest.State
    expires_at: _timestamp_pb2.Timestamp
    error: str
    proved: bool
    def __init__(self, id: _Optional[str] = ..., kind: _Optional[_Union[QuorumRequest.Kind, str]] = ..., payload: _Optional[bytes] = ..., threshold: _Optional[int] = ..., signers: _Optional[_Iterable[str]] = ..., state: _Optional[_Union[QuorumRequest.State, str]] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., error: _Optional[str] = ..., proved: _Optional[bool] = ...) -> None: ...

class ListGuardiansRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListGuardiansResponse(_message.Message):
    __slots__ = ("guardians", "threshold", "last_rehearsal_at", "open_requests")
    GUARDIANS_FIELD_NUMBER: _ClassVar[int]
    THRESHOLD_FIELD_NUMBER: _ClassVar[int]
    LAST_REHEARSAL_AT_FIELD_NUMBER: _ClassVar[int]
    OPEN_REQUESTS_FIELD_NUMBER: _ClassVar[int]
    guardians: _containers.RepeatedCompositeFieldContainer[Guardian]
    threshold: int
    last_rehearsal_at: _timestamp_pb2.Timestamp
    open_requests: _containers.RepeatedCompositeFieldContainer[QuorumRequest]
    def __init__(self, guardians: _Optional[_Iterable[_Union[Guardian, _Mapping]]] = ..., threshold: _Optional[int] = ..., last_rehearsal_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., open_requests: _Optional[_Iterable[_Union[QuorumRequest, _Mapping]]] = ...) -> None: ...

class SetGuardiansRequest(_message.Message):
    __slots__ = ("guardians", "threshold")
    GUARDIANS_FIELD_NUMBER: _ClassVar[int]
    THRESHOLD_FIELD_NUMBER: _ClassVar[int]
    guardians: _containers.RepeatedCompositeFieldContainer[Guardian]
    threshold: int
    def __init__(self, guardians: _Optional[_Iterable[_Union[Guardian, _Mapping]]] = ..., threshold: _Optional[int] = ...) -> None: ...

class SetGuardiansResponse(_message.Message):
    __slots__ = ("request",)
    REQUEST_FIELD_NUMBER: _ClassVar[int]
    request: QuorumRequest
    def __init__(self, request: _Optional[_Union[QuorumRequest, _Mapping]] = ...) -> None: ...

class StartRecoveryRehearsalRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class StartRecoveryRehearsalResponse(_message.Message):
    __slots__ = ("request",)
    REQUEST_FIELD_NUMBER: _ClassVar[int]
    request: QuorumRequest
    def __init__(self, request: _Optional[_Union[QuorumRequest, _Mapping]] = ...) -> None: ...

class CheckpointLogRequest(_message.Message):
    __slots__ = ("draft", "signed")
    DRAFT_FIELD_NUMBER: _ClassVar[int]
    SIGNED_FIELD_NUMBER: _ClassVar[int]
    draft: bool
    signed: bytes
    def __init__(self, draft: _Optional[bool] = ..., signed: _Optional[bytes] = ...) -> None: ...

class CheckpointLogResponse(_message.Message):
    __slots__ = ("entries", "draft")
    ENTRIES_FIELD_NUMBER: _ClassVar[int]
    DRAFT_FIELD_NUMBER: _ClassVar[int]
    entries: int
    draft: bytes
    def __init__(self, entries: _Optional[int] = ..., draft: _Optional[bytes] = ...) -> None: ...

class RekeyCARequest(_message.Message):
    __slots__ = ("new_ca", "proof", "delegate", "draft", "signed", "signer", "signature")
    NEW_CA_FIELD_NUMBER: _ClassVar[int]
    PROOF_FIELD_NUMBER: _ClassVar[int]
    DELEGATE_FIELD_NUMBER: _ClassVar[int]
    DRAFT_FIELD_NUMBER: _ClassVar[int]
    SIGNED_FIELD_NUMBER: _ClassVar[int]
    SIGNER_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    new_ca: bytes
    proof: bytes
    delegate: bytes
    draft: bool
    signed: bytes
    signer: bytes
    signature: bytes
    def __init__(self, new_ca: _Optional[bytes] = ..., proof: _Optional[bytes] = ..., delegate: _Optional[bytes] = ..., draft: _Optional[bool] = ..., signed: _Optional[bytes] = ..., signer: _Optional[bytes] = ..., signature: _Optional[bytes] = ...) -> None: ...

class RekeyCAResponse(_message.Message):
    __slots__ = ("request", "draft", "entries", "ca", "min_reader", "rekey_at", "former_admins")
    REQUEST_FIELD_NUMBER: _ClassVar[int]
    DRAFT_FIELD_NUMBER: _ClassVar[int]
    ENTRIES_FIELD_NUMBER: _ClassVar[int]
    CA_FIELD_NUMBER: _ClassVar[int]
    MIN_READER_FIELD_NUMBER: _ClassVar[int]
    REKEY_AT_FIELD_NUMBER: _ClassVar[int]
    FORMER_ADMINS_FIELD_NUMBER: _ClassVar[int]
    request: QuorumRequest
    draft: bytes
    entries: int
    ca: bytes
    min_reader: int
    rekey_at: int
    former_admins: _containers.RepeatedScalarFieldContainer[bytes]
    def __init__(self, request: _Optional[_Union[QuorumRequest, _Mapping]] = ..., draft: _Optional[bytes] = ..., entries: _Optional[int] = ..., ca: _Optional[bytes] = ..., min_reader: _Optional[int] = ..., rekey_at: _Optional[int] = ..., former_admins: _Optional[_Iterable[bytes]] = ...) -> None: ...

class SignQuorumRequestRequest(_message.Message):
    __slots__ = ("id", "fingerprint", "signature")
    ID_FIELD_NUMBER: _ClassVar[int]
    FINGERPRINT_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_FIELD_NUMBER: _ClassVar[int]
    id: str
    fingerprint: str
    signature: bytes
    def __init__(self, id: _Optional[str] = ..., fingerprint: _Optional[str] = ..., signature: _Optional[bytes] = ...) -> None: ...

class SignQuorumRequestResponse(_message.Message):
    __slots__ = ("request",)
    REQUEST_FIELD_NUMBER: _ClassVar[int]
    request: QuorumRequest
    def __init__(self, request: _Optional[_Union[QuorumRequest, _Mapping]] = ...) -> None: ...

class CancelQuorumRequestRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class CancelQuorumRequestResponse(_message.Message):
    __slots__ = ("request",)
    REQUEST_FIELD_NUMBER: _ClassVar[int]
    request: QuorumRequest
    def __init__(self, request: _Optional[_Union[QuorumRequest, _Mapping]] = ...) -> None: ...

class AuditEvent(_message.Message):
    __slots__ = ("seq", "time", "action", "actor_person_id", "actor_credential_id", "target", "outcome", "scope", "entry_hash", "reason")
    class Outcome(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        OUTCOME_UNSPECIFIED: _ClassVar[AuditEvent.Outcome]
        OUTCOME_OK: _ClassVar[AuditEvent.Outcome]
        OUTCOME_DENIED: _ClassVar[AuditEvent.Outcome]
        OUTCOME_FAILED: _ClassVar[AuditEvent.Outcome]
    OUTCOME_UNSPECIFIED: AuditEvent.Outcome
    OUTCOME_OK: AuditEvent.Outcome
    OUTCOME_DENIED: AuditEvent.Outcome
    OUTCOME_FAILED: AuditEvent.Outcome
    class Scope(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        SCOPE_UNSPECIFIED: _ClassVar[AuditEvent.Scope]
        SCOPE_NETWORK: _ClassVar[AuditEvent.Scope]
        SCOPE_NODE: _ClassVar[AuditEvent.Scope]
    SCOPE_UNSPECIFIED: AuditEvent.Scope
    SCOPE_NETWORK: AuditEvent.Scope
    SCOPE_NODE: AuditEvent.Scope
    SEQ_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    ACTION_FIELD_NUMBER: _ClassVar[int]
    ACTOR_PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    ACTOR_CREDENTIAL_ID_FIELD_NUMBER: _ClassVar[int]
    TARGET_FIELD_NUMBER: _ClassVar[int]
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    ENTRY_HASH_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    seq: int
    time: _timestamp_pb2.Timestamp
    action: str
    actor_person_id: str
    actor_credential_id: str
    target: str
    outcome: AuditEvent.Outcome
    scope: AuditEvent.Scope
    entry_hash: bytes
    reason: str
    def __init__(self, seq: _Optional[int] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., action: _Optional[str] = ..., actor_person_id: _Optional[str] = ..., actor_credential_id: _Optional[str] = ..., target: _Optional[str] = ..., outcome: _Optional[_Union[AuditEvent.Outcome, str]] = ..., scope: _Optional[_Union[AuditEvent.Scope, str]] = ..., entry_hash: _Optional[bytes] = ..., reason: _Optional[str] = ...) -> None: ...

class ListAuditEventsRequest(_message.Message):
    __slots__ = ("action", "person_id", "since", "until", "page_size", "page_token")
    ACTION_FIELD_NUMBER: _ClassVar[int]
    PERSON_ID_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    action: str
    person_id: str
    since: _timestamp_pb2.Timestamp
    until: _timestamp_pb2.Timestamp
    page_size: int
    page_token: str
    def __init__(self, action: _Optional[str] = ..., person_id: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListAuditEventsResponse(_message.Message):
    __slots__ = ("events", "next_page_token", "total_size")
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    events: _containers.RepeatedCompositeFieldContainer[AuditEvent]
    next_page_token: str
    total_size: int
    def __init__(self, events: _Optional[_Iterable[_Union[AuditEvent, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class ExportAuditEventsRequest(_message.Message):
    __slots__ = ("since", "until")
    SINCE_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    since: _timestamp_pb2.Timestamp
    until: _timestamp_pb2.Timestamp
    def __init__(self, since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ExportAuditEventsResponse(_message.Message):
    __slots__ = ("event",)
    EVENT_FIELD_NUMBER: _ClassVar[int]
    event: AuditEvent
    def __init__(self, event: _Optional[_Union[AuditEvent, _Mapping]] = ...) -> None: ...

class ProviderConfig(_message.Message):
    __slots__ = ("provider", "client_id", "mobile_client_id", "mobile_redirect_uri")
    PROVIDER_FIELD_NUMBER: _ClassVar[int]
    CLIENT_ID_FIELD_NUMBER: _ClassVar[int]
    MOBILE_CLIENT_ID_FIELD_NUMBER: _ClassVar[int]
    MOBILE_REDIRECT_URI_FIELD_NUMBER: _ClassVar[int]
    provider: Provider
    client_id: str
    mobile_client_id: str
    mobile_redirect_uri: str
    def __init__(self, provider: _Optional[_Union[Provider, str]] = ..., client_id: _Optional[str] = ..., mobile_client_id: _Optional[str] = ..., mobile_redirect_uri: _Optional[str] = ...) -> None: ...

class OrgRule(_message.Message):
    __slots__ = ("org", "team", "grants")
    ORG_FIELD_NUMBER: _ClassVar[int]
    TEAM_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    org: str
    team: str
    grants: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, org: _Optional[str] = ..., team: _Optional[str] = ..., grants: _Optional[_Iterable[str]] = ...) -> None: ...

class SignInRules(_message.Message):
    __slots__ = ("providers", "allowed_domains", "org_rules", "admit_by_hand", "resign_days", "check_every", "resign_grace", "default_grants", "remove_when_gone", "unknown_cap", "gone_min_gap", "removals_per_admin_hour", "removals_per_network_hour", "founder_signs_in_first")
    PROVIDERS_FIELD_NUMBER: _ClassVar[int]
    ALLOWED_DOMAINS_FIELD_NUMBER: _ClassVar[int]
    ORG_RULES_FIELD_NUMBER: _ClassVar[int]
    ADMIT_BY_HAND_FIELD_NUMBER: _ClassVar[int]
    RESIGN_DAYS_FIELD_NUMBER: _ClassVar[int]
    CHECK_EVERY_FIELD_NUMBER: _ClassVar[int]
    RESIGN_GRACE_FIELD_NUMBER: _ClassVar[int]
    DEFAULT_GRANTS_FIELD_NUMBER: _ClassVar[int]
    REMOVE_WHEN_GONE_FIELD_NUMBER: _ClassVar[int]
    UNKNOWN_CAP_FIELD_NUMBER: _ClassVar[int]
    GONE_MIN_GAP_FIELD_NUMBER: _ClassVar[int]
    REMOVALS_PER_ADMIN_HOUR_FIELD_NUMBER: _ClassVar[int]
    REMOVALS_PER_NETWORK_HOUR_FIELD_NUMBER: _ClassVar[int]
    FOUNDER_SIGNS_IN_FIRST_FIELD_NUMBER: _ClassVar[int]
    providers: _containers.RepeatedCompositeFieldContainer[ProviderConfig]
    allowed_domains: _containers.RepeatedScalarFieldContainer[str]
    org_rules: _containers.RepeatedCompositeFieldContainer[OrgRule]
    admit_by_hand: bool
    resign_days: int
    check_every: _duration_pb2.Duration
    resign_grace: _duration_pb2.Duration
    default_grants: _containers.RepeatedScalarFieldContainer[str]
    remove_when_gone: bool
    unknown_cap: _duration_pb2.Duration
    gone_min_gap: _duration_pb2.Duration
    removals_per_admin_hour: int
    removals_per_network_hour: int
    founder_signs_in_first: bool
    def __init__(self, providers: _Optional[_Iterable[_Union[ProviderConfig, _Mapping]]] = ..., allowed_domains: _Optional[_Iterable[str]] = ..., org_rules: _Optional[_Iterable[_Union[OrgRule, _Mapping]]] = ..., admit_by_hand: _Optional[bool] = ..., resign_days: _Optional[int] = ..., check_every: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., resign_grace: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., default_grants: _Optional[_Iterable[str]] = ..., remove_when_gone: _Optional[bool] = ..., unknown_cap: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., gone_min_gap: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., removals_per_admin_hour: _Optional[int] = ..., removals_per_network_hour: _Optional[int] = ..., founder_signs_in_first: _Optional[bool] = ...) -> None: ...

class StartProviderSignInRequest(_message.Message):
    __slots__ = ("provider", "redirect_uri", "code_challenge", "device_label", "mobile", "device_key_hash", "callback_port")
    PROVIDER_FIELD_NUMBER: _ClassVar[int]
    REDIRECT_URI_FIELD_NUMBER: _ClassVar[int]
    CODE_CHALLENGE_FIELD_NUMBER: _ClassVar[int]
    DEVICE_LABEL_FIELD_NUMBER: _ClassVar[int]
    MOBILE_FIELD_NUMBER: _ClassVar[int]
    DEVICE_KEY_HASH_FIELD_NUMBER: _ClassVar[int]
    CALLBACK_PORT_FIELD_NUMBER: _ClassVar[int]
    provider: Provider
    redirect_uri: str
    code_challenge: str
    device_label: str
    mobile: bool
    device_key_hash: bytes
    callback_port: int
    def __init__(self, provider: _Optional[_Union[Provider, str]] = ..., redirect_uri: _Optional[str] = ..., code_challenge: _Optional[str] = ..., device_label: _Optional[str] = ..., mobile: _Optional[bool] = ..., device_key_hash: _Optional[bytes] = ..., callback_port: _Optional[int] = ...) -> None: ...

class StartProviderSignInResponse(_message.Message):
    __slots__ = ("authorization_url", "state", "expires_at", "sign_in_id", "completion_key", "begin_url", "device")
    AUTHORIZATION_URL_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    SIGN_IN_ID_FIELD_NUMBER: _ClassVar[int]
    COMPLETION_KEY_FIELD_NUMBER: _ClassVar[int]
    BEGIN_URL_FIELD_NUMBER: _ClassVar[int]
    DEVICE_FIELD_NUMBER: _ClassVar[int]
    authorization_url: str
    state: str
    expires_at: _timestamp_pb2.Timestamp
    sign_in_id: str
    completion_key: bytes
    begin_url: str
    device: DeviceAuthorization
    def __init__(self, authorization_url: _Optional[str] = ..., state: _Optional[str] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., sign_in_id: _Optional[str] = ..., completion_key: _Optional[bytes] = ..., begin_url: _Optional[str] = ..., device: _Optional[_Union[DeviceAuthorization, _Mapping]] = ...) -> None: ...

class DeviceAuthorization(_message.Message):
    __slots__ = ("user_code", "verification_uri", "expires_in", "interval")
    USER_CODE_FIELD_NUMBER: _ClassVar[int]
    VERIFICATION_URI_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_IN_FIELD_NUMBER: _ClassVar[int]
    INTERVAL_FIELD_NUMBER: _ClassVar[int]
    user_code: str
    verification_uri: str
    expires_in: int
    interval: int
    def __init__(self, user_code: _Optional[str] = ..., verification_uri: _Optional[str] = ..., expires_in: _Optional[int] = ..., interval: _Optional[int] = ...) -> None: ...

class CompleteSignInRequest(_message.Message):
    __slots__ = ("state", "code", "completion_key")
    STATE_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    COMPLETION_KEY_FIELD_NUMBER: _ClassVar[int]
    state: str
    code: str
    completion_key: bytes
    def __init__(self, state: _Optional[str] = ..., code: _Optional[str] = ..., completion_key: _Optional[bytes] = ...) -> None: ...

class CompleteSignInResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class CancelSignInRequest(_message.Message):
    __slots__ = ("sign_in_id", "completion_key")
    SIGN_IN_ID_FIELD_NUMBER: _ClassVar[int]
    COMPLETION_KEY_FIELD_NUMBER: _ClassVar[int]
    sign_in_id: str
    completion_key: bytes
    def __init__(self, sign_in_id: _Optional[str] = ..., completion_key: _Optional[bytes] = ...) -> None: ...

class CancelSignInResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class WatchSignInRequest(_message.Message):
    __slots__ = ("sign_in_id",)
    SIGN_IN_ID_FIELD_NUMBER: _ClassVar[int]
    sign_in_id: str
    def __init__(self, sign_in_id: _Optional[str] = ...) -> None: ...

class WatchSignInResponse(_message.Message):
    __slots__ = ("state", "binding_token", "binding_expires_at", "request_id", "reason", "account_label", "person_name", "role", "network_name")
    class State(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        STATE_UNSPECIFIED: _ClassVar[WatchSignInResponse.State]
        STATE_WAITING_BROWSER: _ClassVar[WatchSignInResponse.State]
        STATE_EXCHANGING: _ClassVar[WatchSignInResponse.State]
        STATE_BIND_DEVICE: _ClassVar[WatchSignInResponse.State]
        STATE_PENDING_APPROVAL: _ClassVar[WatchSignInResponse.State]
        STATE_REFUSED: _ClassVar[WatchSignInResponse.State]
        STATE_EXPIRED: _ClassVar[WatchSignInResponse.State]
    STATE_UNSPECIFIED: WatchSignInResponse.State
    STATE_WAITING_BROWSER: WatchSignInResponse.State
    STATE_EXCHANGING: WatchSignInResponse.State
    STATE_BIND_DEVICE: WatchSignInResponse.State
    STATE_PENDING_APPROVAL: WatchSignInResponse.State
    STATE_REFUSED: WatchSignInResponse.State
    STATE_EXPIRED: WatchSignInResponse.State
    STATE_FIELD_NUMBER: _ClassVar[int]
    BINDING_TOKEN_FIELD_NUMBER: _ClassVar[int]
    BINDING_EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    ACCOUNT_LABEL_FIELD_NUMBER: _ClassVar[int]
    PERSON_NAME_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    NETWORK_NAME_FIELD_NUMBER: _ClassVar[int]
    state: WatchSignInResponse.State
    binding_token: str
    binding_expires_at: _timestamp_pb2.Timestamp
    request_id: str
    reason: str
    account_label: str
    person_name: str
    role: str
    network_name: str
    def __init__(self, state: _Optional[_Union[WatchSignInResponse.State, str]] = ..., binding_token: _Optional[str] = ..., binding_expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., request_id: _Optional[str] = ..., reason: _Optional[str] = ..., account_label: _Optional[str] = ..., person_name: _Optional[str] = ..., role: _Optional[str] = ..., network_name: _Optional[str] = ...) -> None: ...

class FinishProviderSignInRequest(_message.Message):
    __slots__ = ("state", "code", "code_verifier")
    STATE_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    CODE_VERIFIER_FIELD_NUMBER: _ClassVar[int]
    state: str
    code: str
    code_verifier: str
    def __init__(self, state: _Optional[str] = ..., code: _Optional[str] = ..., code_verifier: _Optional[str] = ...) -> None: ...

class FinishProviderSignInResponse(_message.Message):
    __slots__ = ("outcome", "binding_token", "binding_expires_at", "request_id", "reason", "account_label", "person_name", "role", "network_name")
    class Outcome(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        OUTCOME_UNSPECIFIED: _ClassVar[FinishProviderSignInResponse.Outcome]
        OUTCOME_BIND_DEVICE: _ClassVar[FinishProviderSignInResponse.Outcome]
        OUTCOME_PENDING_APPROVAL: _ClassVar[FinishProviderSignInResponse.Outcome]
        OUTCOME_REFUSED: _ClassVar[FinishProviderSignInResponse.Outcome]
    OUTCOME_UNSPECIFIED: FinishProviderSignInResponse.Outcome
    OUTCOME_BIND_DEVICE: FinishProviderSignInResponse.Outcome
    OUTCOME_PENDING_APPROVAL: FinishProviderSignInResponse.Outcome
    OUTCOME_REFUSED: FinishProviderSignInResponse.Outcome
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    BINDING_TOKEN_FIELD_NUMBER: _ClassVar[int]
    BINDING_EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    ACCOUNT_LABEL_FIELD_NUMBER: _ClassVar[int]
    PERSON_NAME_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    NETWORK_NAME_FIELD_NUMBER: _ClassVar[int]
    outcome: FinishProviderSignInResponse.Outcome
    binding_token: str
    binding_expires_at: _timestamp_pb2.Timestamp
    request_id: str
    reason: str
    account_label: str
    person_name: str
    role: str
    network_name: str
    def __init__(self, outcome: _Optional[_Union[FinishProviderSignInResponse.Outcome, str]] = ..., binding_token: _Optional[str] = ..., binding_expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., request_id: _Optional[str] = ..., reason: _Optional[str] = ..., account_label: _Optional[str] = ..., person_name: _Optional[str] = ..., role: _Optional[str] = ..., network_name: _Optional[str] = ...) -> None: ...

class BindDeviceKeyRequest(_message.Message):
    __slots__ = ("binding_token", "nonce", "display_name", "credential")
    BINDING_TOKEN_FIELD_NUMBER: _ClassVar[int]
    NONCE_FIELD_NUMBER: _ClassVar[int]
    DISPLAY_NAME_FIELD_NUMBER: _ClassVar[int]
    CREDENTIAL_FIELD_NUMBER: _ClassVar[int]
    binding_token: str
    nonce: bytes
    display_name: str
    credential: NewCredential
    def __init__(self, binding_token: _Optional[str] = ..., nonce: _Optional[bytes] = ..., display_name: _Optional[str] = ..., credential: _Optional[_Union[NewCredential, _Mapping]] = ...) -> None: ...

class BindDeviceKeyResponse(_message.Message):
    __slots__ = ("person", "session", "credential", "added")
    PERSON_FIELD_NUMBER: _ClassVar[int]
    SESSION_FIELD_NUMBER: _ClassVar[int]
    CREDENTIAL_FIELD_NUMBER: _ClassVar[int]
    ADDED_FIELD_NUMBER: _ClassVar[int]
    person: Person
    session: Session
    credential: Credential
    added: bool
    def __init__(self, person: _Optional[_Union[Person, _Mapping]] = ..., session: _Optional[_Union[Session, _Mapping]] = ..., credential: _Optional[_Union[Credential, _Mapping]] = ..., added: _Optional[bool] = ...) -> None: ...

class GetSignInRulesRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetSignInRulesResponse(_message.Message):
    __slots__ = ("rules", "providers")
    RULES_FIELD_NUMBER: _ClassVar[int]
    PROVIDERS_FIELD_NUMBER: _ClassVar[int]
    rules: SignInRules
    providers: _containers.RepeatedCompositeFieldContainer[ProviderStatus]
    def __init__(self, rules: _Optional[_Union[SignInRules, _Mapping]] = ..., providers: _Optional[_Iterable[_Union[ProviderStatus, _Mapping]]] = ...) -> None: ...

class SetSignInRulesRequest(_message.Message):
    __slots__ = ("rules",)
    RULES_FIELD_NUMBER: _ClassVar[int]
    rules: SignInRules
    def __init__(self, rules: _Optional[_Union[SignInRules, _Mapping]] = ...) -> None: ...

class SetSignInRulesResponse(_message.Message):
    __slots__ = ("rules", "providers")
    RULES_FIELD_NUMBER: _ClassVar[int]
    PROVIDERS_FIELD_NUMBER: _ClassVar[int]
    rules: SignInRules
    providers: _containers.RepeatedCompositeFieldContainer[ProviderStatus]
    def __init__(self, rules: _Optional[_Union[SignInRules, _Mapping]] = ..., providers: _Optional[_Iterable[_Union[ProviderStatus, _Mapping]]] = ...) -> None: ...

class ProviderStatus(_message.Message):
    __slots__ = ("provider", "client_id", "secret_present")
    PROVIDER_FIELD_NUMBER: _ClassVar[int]
    CLIENT_ID_FIELD_NUMBER: _ClassVar[int]
    SECRET_PRESENT_FIELD_NUMBER: _ClassVar[int]
    provider: Provider
    client_id: str
    secret_present: bool
    def __init__(self, provider: _Optional[_Union[Provider, str]] = ..., client_id: _Optional[str] = ..., secret_present: _Optional[bool] = ...) -> None: ...

class SignInRequest(_message.Message):
    __slots__ = ("id", "provider", "account_label", "device_label", "grants", "created_at", "expires_at")
    ID_FIELD_NUMBER: _ClassVar[int]
    PROVIDER_FIELD_NUMBER: _ClassVar[int]
    ACCOUNT_LABEL_FIELD_NUMBER: _ClassVar[int]
    DEVICE_LABEL_FIELD_NUMBER: _ClassVar[int]
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    id: str
    provider: Provider
    account_label: str
    device_label: str
    grants: _containers.RepeatedScalarFieldContainer[str]
    created_at: _timestamp_pb2.Timestamp
    expires_at: _timestamp_pb2.Timestamp
    def __init__(self, id: _Optional[str] = ..., provider: _Optional[_Union[Provider, str]] = ..., account_label: _Optional[str] = ..., device_label: _Optional[str] = ..., grants: _Optional[_Iterable[str]] = ..., created_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ListSignInRequestsRequest(_message.Message):
    __slots__ = ("page_size", "page_token")
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    page_size: int
    page_token: str
    def __init__(self, page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListSignInRequestsResponse(_message.Message):
    __slots__ = ("requests", "next_page_token", "total_size")
    REQUESTS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TOTAL_SIZE_FIELD_NUMBER: _ClassVar[int]
    requests: _containers.RepeatedCompositeFieldContainer[SignInRequest]
    next_page_token: str
    total_size: int
    def __init__(self, requests: _Optional[_Iterable[_Union[SignInRequest, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., total_size: _Optional[int] = ...) -> None: ...

class DecideSignInRequestRequest(_message.Message):
    __slots__ = ("id", "approve")
    ID_FIELD_NUMBER: _ClassVar[int]
    APPROVE_FIELD_NUMBER: _ClassVar[int]
    id: str
    approve: bool
    def __init__(self, id: _Optional[str] = ..., approve: _Optional[bool] = ...) -> None: ...

class DecideSignInRequestResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...
