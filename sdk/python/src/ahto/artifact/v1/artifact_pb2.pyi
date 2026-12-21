import datetime

from ahto.base.v1 import options_pb2 as _options_pb2
from ahto.options.v1 import options_pb2 as _options_pb2_1
from google.api import annotations_pb2 as _annotations_pb2
from google.api import field_behavior_pb2 as _field_behavior_pb2
from google.protobuf import struct_pb2 as _struct_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class PutBlobRequest(_message.Message):
    __slots__ = ("project", "sha256", "media_type", "bytes", "offset", "data")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    SHA256_FIELD_NUMBER: _ClassVar[int]
    MEDIA_TYPE_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    OFFSET_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    project: str
    sha256: str
    media_type: str
    bytes: int
    offset: int
    data: bytes
    def __init__(self, project: _Optional[str] = ..., sha256: _Optional[str] = ..., media_type: _Optional[str] = ..., bytes: _Optional[int] = ..., offset: _Optional[int] = ..., data: _Optional[bytes] = ...) -> None: ...

class PutBlobResponse(_message.Message):
    __slots__ = ("sha256", "received", "complete")
    SHA256_FIELD_NUMBER: _ClassVar[int]
    RECEIVED_FIELD_NUMBER: _ClassVar[int]
    COMPLETE_FIELD_NUMBER: _ClassVar[int]
    sha256: str
    received: int
    complete: bool
    def __init__(self, sha256: _Optional[str] = ..., received: _Optional[int] = ..., complete: _Optional[bool] = ...) -> None: ...

class GetBlobRequest(_message.Message):
    __slots__ = ("sha256", "offset", "length")
    SHA256_FIELD_NUMBER: _ClassVar[int]
    OFFSET_FIELD_NUMBER: _ClassVar[int]
    LENGTH_FIELD_NUMBER: _ClassVar[int]
    sha256: str
    offset: int
    length: int
    def __init__(self, sha256: _Optional[str] = ..., offset: _Optional[int] = ..., length: _Optional[int] = ...) -> None: ...

class GetBlobResponse(_message.Message):
    __slots__ = ("sha256", "media_type", "bytes", "offset", "data", "disposition")
    SHA256_FIELD_NUMBER: _ClassVar[int]
    MEDIA_TYPE_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    OFFSET_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    DISPOSITION_FIELD_NUMBER: _ClassVar[int]
    sha256: str
    media_type: str
    bytes: int
    offset: int
    data: bytes
    disposition: str
    def __init__(self, sha256: _Optional[str] = ..., media_type: _Optional[str] = ..., bytes: _Optional[int] = ..., offset: _Optional[int] = ..., data: _Optional[bytes] = ..., disposition: _Optional[str] = ...) -> None: ...

class Artifact(_message.Message):
    __slots__ = ("id", "project", "kind", "title", "private", "removed", "created_at", "created_by", "versions", "comments", "heads")
    ID_FIELD_NUMBER: _ClassVar[int]
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    PRIVATE_FIELD_NUMBER: _ClassVar[int]
    REMOVED_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    CREATED_BY_FIELD_NUMBER: _ClassVar[int]
    VERSIONS_FIELD_NUMBER: _ClassVar[int]
    COMMENTS_FIELD_NUMBER: _ClassVar[int]
    HEADS_FIELD_NUMBER: _ClassVar[int]
    id: str
    project: str
    kind: str
    title: str
    private: bool
    removed: bool
    created_at: _timestamp_pb2.Timestamp
    created_by: str
    versions: int
    comments: int
    heads: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, id: _Optional[str] = ..., project: _Optional[str] = ..., kind: _Optional[str] = ..., title: _Optional[str] = ..., private: _Optional[bool] = ..., removed: _Optional[bool] = ..., created_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., created_by: _Optional[str] = ..., versions: _Optional[int] = ..., comments: _Optional[int] = ..., heads: _Optional[_Iterable[str]] = ...) -> None: ...

class BlobRef(_message.Message):
    __slots__ = ("sha256", "bytes", "media_type")
    SHA256_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    MEDIA_TYPE_FIELD_NUMBER: _ClassVar[int]
    sha256: str
    bytes: int
    media_type: str
    def __init__(self, sha256: _Optional[str] = ..., bytes: _Optional[int] = ..., media_type: _Optional[str] = ...) -> None: ...

class CodeBody(_message.Message):
    __slots__ = ("lang", "source", "blob", "contract", "asks", "view_kind")
    LANG_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    BLOB_FIELD_NUMBER: _ClassVar[int]
    CONTRACT_FIELD_NUMBER: _ClassVar[int]
    ASKS_FIELD_NUMBER: _ClassVar[int]
    VIEW_KIND_FIELD_NUMBER: _ClassVar[int]
    lang: str
    source: str
    blob: BlobRef
    contract: int
    asks: _containers.RepeatedScalarFieldContainer[str]
    view_kind: str
    def __init__(self, lang: _Optional[str] = ..., source: _Optional[str] = ..., blob: _Optional[_Union[BlobRef, _Mapping]] = ..., contract: _Optional[int] = ..., asks: _Optional[_Iterable[str]] = ..., view_kind: _Optional[str] = ...) -> None: ...

class SiteFile(_message.Message):
    __slots__ = ("path", "blob")
    PATH_FIELD_NUMBER: _ClassVar[int]
    BLOB_FIELD_NUMBER: _ClassVar[int]
    path: str
    blob: BlobRef
    def __init__(self, path: _Optional[str] = ..., blob: _Optional[_Union[BlobRef, _Mapping]] = ...) -> None: ...

class SiteBody(_message.Message):
    __slots__ = ("entry", "files")
    ENTRY_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    entry: str
    files: _containers.RepeatedCompositeFieldContainer[SiteFile]
    def __init__(self, entry: _Optional[str] = ..., files: _Optional[_Iterable[_Union[SiteFile, _Mapping]]] = ...) -> None: ...

class Element(_message.Message):
    __slots__ = ("kind", "id")
    KIND_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    kind: str
    id: str
    def __init__(self, kind: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class ArtifactVersion(_message.Message):
    __slots__ = ("id", "artifact_id", "n", "author", "parents", "body_kind", "body", "note", "hlc")
    ID_FIELD_NUMBER: _ClassVar[int]
    ARTIFACT_ID_FIELD_NUMBER: _ClassVar[int]
    N_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_FIELD_NUMBER: _ClassVar[int]
    PARENTS_FIELD_NUMBER: _ClassVar[int]
    BODY_KIND_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    NOTE_FIELD_NUMBER: _ClassVar[int]
    HLC_FIELD_NUMBER: _ClassVar[int]
    id: str
    artifact_id: str
    n: int
    author: str
    parents: _containers.RepeatedScalarFieldContainer[str]
    body_kind: str
    body: _struct_pb2.Struct
    note: str
    hlc: str
    def __init__(self, id: _Optional[str] = ..., artifact_id: _Optional[str] = ..., n: _Optional[int] = ..., author: _Optional[str] = ..., parents: _Optional[_Iterable[str]] = ..., body_kind: _Optional[str] = ..., body: _Optional[_Union[_struct_pb2.Struct, _Mapping]] = ..., note: _Optional[str] = ..., hlc: _Optional[str] = ...) -> None: ...

class ArtifactComment(_message.Message):
    __slots__ = ("id", "artifact_id", "version_id", "element", "text", "reply_to", "via", "device_id", "author", "resolved", "hlc")
    ID_FIELD_NUMBER: _ClassVar[int]
    ARTIFACT_ID_FIELD_NUMBER: _ClassVar[int]
    VERSION_ID_FIELD_NUMBER: _ClassVar[int]
    ELEMENT_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    REPLY_TO_FIELD_NUMBER: _ClassVar[int]
    VIA_FIELD_NUMBER: _ClassVar[int]
    DEVICE_ID_FIELD_NUMBER: _ClassVar[int]
    AUTHOR_FIELD_NUMBER: _ClassVar[int]
    RESOLVED_FIELD_NUMBER: _ClassVar[int]
    HLC_FIELD_NUMBER: _ClassVar[int]
    id: str
    artifact_id: str
    version_id: str
    element: Element
    text: str
    reply_to: str
    via: str
    device_id: str
    author: str
    resolved: bool
    hlc: str
    def __init__(self, id: _Optional[str] = ..., artifact_id: _Optional[str] = ..., version_id: _Optional[str] = ..., element: _Optional[_Union[Element, _Mapping]] = ..., text: _Optional[str] = ..., reply_to: _Optional[str] = ..., via: _Optional[str] = ..., device_id: _Optional[str] = ..., author: _Optional[str] = ..., resolved: _Optional[bool] = ..., hlc: _Optional[str] = ...) -> None: ...

class ArtifactOp(_message.Message):
    __slots__ = ("id", "kind", "peer", "hlc", "artifact_id", "body", "prev_hash", "local")
    ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    PEER_FIELD_NUMBER: _ClassVar[int]
    HLC_FIELD_NUMBER: _ClassVar[int]
    ARTIFACT_ID_FIELD_NUMBER: _ClassVar[int]
    BODY_FIELD_NUMBER: _ClassVar[int]
    PREV_HASH_FIELD_NUMBER: _ClassVar[int]
    LOCAL_FIELD_NUMBER: _ClassVar[int]
    id: str
    kind: str
    peer: str
    hlc: str
    artifact_id: str
    body: str
    prev_hash: str
    local: bool
    def __init__(self, id: _Optional[str] = ..., kind: _Optional[str] = ..., peer: _Optional[str] = ..., hlc: _Optional[str] = ..., artifact_id: _Optional[str] = ..., body: _Optional[str] = ..., prev_hash: _Optional[str] = ..., local: _Optional[bool] = ...) -> None: ...

class RetitleArtifactResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class SetArtifactPrivateResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class RemoveArtifactResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class AddVersionResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class AddCommentResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class ResolveCommentResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class ApproveVersionResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class CosignVersionResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class SetArtifactRoleResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class SetMigrateFloorResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class CreateArtifactRequest(_message.Message):
    __slots__ = ("project", "title", "kind", "private")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    PRIVATE_FIELD_NUMBER: _ClassVar[int]
    project: str
    title: str
    kind: str
    private: bool
    def __init__(self, project: _Optional[str] = ..., title: _Optional[str] = ..., kind: _Optional[str] = ..., private: _Optional[bool] = ...) -> None: ...

class CreateArtifactResponse(_message.Message):
    __slots__ = ("artifact", "op")
    ARTIFACT_FIELD_NUMBER: _ClassVar[int]
    OP_FIELD_NUMBER: _ClassVar[int]
    artifact: Artifact
    op: ArtifactOp
    def __init__(self, artifact: _Optional[_Union[Artifact, _Mapping]] = ..., op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...

class ListArtifactsRequest(_message.Message):
    __slots__ = ("project", "include_removed", "page_size", "page_token")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_REMOVED_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    project: str
    include_removed: bool
    page_size: int
    page_token: str
    def __init__(self, project: _Optional[str] = ..., include_removed: _Optional[bool] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListArtifactsResponse(_message.Message):
    __slots__ = ("artifacts", "total", "next_page_token")
    ARTIFACTS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    artifacts: _containers.RepeatedCompositeFieldContainer[Artifact]
    total: int
    next_page_token: str
    def __init__(self, artifacts: _Optional[_Iterable[_Union[Artifact, _Mapping]]] = ..., total: _Optional[int] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class GetArtifactRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetArtifactResponse(_message.Message):
    __slots__ = ("artifact",)
    ARTIFACT_FIELD_NUMBER: _ClassVar[int]
    artifact: Artifact
    def __init__(self, artifact: _Optional[_Union[Artifact, _Mapping]] = ...) -> None: ...

class RetitleArtifactRequest(_message.Message):
    __slots__ = ("id", "title")
    ID_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    id: str
    title: str
    def __init__(self, id: _Optional[str] = ..., title: _Optional[str] = ...) -> None: ...

class SetArtifactPrivateRequest(_message.Message):
    __slots__ = ("id", "private")
    ID_FIELD_NUMBER: _ClassVar[int]
    PRIVATE_FIELD_NUMBER: _ClassVar[int]
    id: str
    private: bool
    def __init__(self, id: _Optional[str] = ..., private: _Optional[bool] = ...) -> None: ...

class RemoveArtifactRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class AddVersionRequest(_message.Message):
    __slots__ = ("id", "parents", "note", "picture", "blob", "code", "site")
    ID_FIELD_NUMBER: _ClassVar[int]
    PARENTS_FIELD_NUMBER: _ClassVar[int]
    NOTE_FIELD_NUMBER: _ClassVar[int]
    PICTURE_FIELD_NUMBER: _ClassVar[int]
    BLOB_FIELD_NUMBER: _ClassVar[int]
    CODE_FIELD_NUMBER: _ClassVar[int]
    SITE_FIELD_NUMBER: _ClassVar[int]
    id: str
    parents: _containers.RepeatedScalarFieldContainer[str]
    note: str
    picture: _struct_pb2.Struct
    blob: BlobRef
    code: CodeBody
    site: SiteBody
    def __init__(self, id: _Optional[str] = ..., parents: _Optional[_Iterable[str]] = ..., note: _Optional[str] = ..., picture: _Optional[_Union[_struct_pb2.Struct, _Mapping]] = ..., blob: _Optional[_Union[BlobRef, _Mapping]] = ..., code: _Optional[_Union[CodeBody, _Mapping]] = ..., site: _Optional[_Union[SiteBody, _Mapping]] = ...) -> None: ...

class ListVersionsRequest(_message.Message):
    __slots__ = ("id", "page_size", "page_token")
    ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    id: str
    page_size: int
    page_token: str
    def __init__(self, id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListVersionsResponse(_message.Message):
    __slots__ = ("versions", "total", "next_page_token")
    VERSIONS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    versions: _containers.RepeatedCompositeFieldContainer[ArtifactVersion]
    total: int
    next_page_token: str
    def __init__(self, versions: _Optional[_Iterable[_Union[ArtifactVersion, _Mapping]]] = ..., total: _Optional[int] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class AddCommentRequest(_message.Message):
    __slots__ = ("id", "version_id", "element", "text", "reply_to", "via", "device_id")
    ID_FIELD_NUMBER: _ClassVar[int]
    VERSION_ID_FIELD_NUMBER: _ClassVar[int]
    ELEMENT_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    REPLY_TO_FIELD_NUMBER: _ClassVar[int]
    VIA_FIELD_NUMBER: _ClassVar[int]
    DEVICE_ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    version_id: str
    element: Element
    text: str
    reply_to: str
    via: str
    device_id: str
    def __init__(self, id: _Optional[str] = ..., version_id: _Optional[str] = ..., element: _Optional[_Union[Element, _Mapping]] = ..., text: _Optional[str] = ..., reply_to: _Optional[str] = ..., via: _Optional[str] = ..., device_id: _Optional[str] = ...) -> None: ...

class ResolveCommentRequest(_message.Message):
    __slots__ = ("id", "comment_id", "resolved")
    ID_FIELD_NUMBER: _ClassVar[int]
    COMMENT_ID_FIELD_NUMBER: _ClassVar[int]
    RESOLVED_FIELD_NUMBER: _ClassVar[int]
    id: str
    comment_id: str
    resolved: bool
    def __init__(self, id: _Optional[str] = ..., comment_id: _Optional[str] = ..., resolved: _Optional[bool] = ...) -> None: ...

class ListCommentsRequest(_message.Message):
    __slots__ = ("id", "page_size", "page_token")
    ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    id: str
    page_size: int
    page_token: str
    def __init__(self, id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListCommentsResponse(_message.Message):
    __slots__ = ("comments", "total", "next_page_token")
    COMMENTS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    comments: _containers.RepeatedCompositeFieldContainer[ArtifactComment]
    total: int
    next_page_token: str
    def __init__(self, comments: _Optional[_Iterable[_Union[ArtifactComment, _Mapping]]] = ..., total: _Optional[int] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class ApproveVersionRequest(_message.Message):
    __slots__ = ("id", "version_id", "verdict", "shadow_events", "shadow_digest", "shadow_changed", "budget")
    ID_FIELD_NUMBER: _ClassVar[int]
    VERSION_ID_FIELD_NUMBER: _ClassVar[int]
    VERDICT_FIELD_NUMBER: _ClassVar[int]
    SHADOW_EVENTS_FIELD_NUMBER: _ClassVar[int]
    SHADOW_DIGEST_FIELD_NUMBER: _ClassVar[int]
    SHADOW_CHANGED_FIELD_NUMBER: _ClassVar[int]
    BUDGET_FIELD_NUMBER: _ClassVar[int]
    id: str
    version_id: str
    verdict: str
    shadow_events: int
    shadow_digest: str
    shadow_changed: bool
    budget: int
    def __init__(self, id: _Optional[str] = ..., version_id: _Optional[str] = ..., verdict: _Optional[str] = ..., shadow_events: _Optional[int] = ..., shadow_digest: _Optional[str] = ..., shadow_changed: _Optional[bool] = ..., budget: _Optional[int] = ...) -> None: ...

class CosignVersionRequest(_message.Message):
    __slots__ = ("id", "version_id")
    ID_FIELD_NUMBER: _ClassVar[int]
    VERSION_ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    version_id: str
    def __init__(self, id: _Optional[str] = ..., version_id: _Optional[str] = ...) -> None: ...

class SetArtifactRoleRequest(_message.Message):
    __slots__ = ("id", "member", "role")
    ID_FIELD_NUMBER: _ClassVar[int]
    MEMBER_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    id: str
    member: str
    role: str
    def __init__(self, id: _Optional[str] = ..., member: _Optional[str] = ..., role: _Optional[str] = ...) -> None: ...

class SetMigrateFloorRequest(_message.Message):
    __slots__ = ("id", "contract", "override_reason")
    ID_FIELD_NUMBER: _ClassVar[int]
    CONTRACT_FIELD_NUMBER: _ClassVar[int]
    OVERRIDE_REASON_FIELD_NUMBER: _ClassVar[int]
    id: str
    contract: int
    override_reason: str
    def __init__(self, id: _Optional[str] = ..., contract: _Optional[int] = ..., override_reason: _Optional[str] = ...) -> None: ...

class ListArtifactOpsRequest(_message.Message):
    __slots__ = ("id", "page_size", "page_token")
    ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    id: str
    page_size: int
    page_token: str
    def __init__(self, id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListArtifactOpsResponse(_message.Message):
    __slots__ = ("ops", "total", "next_page_token")
    OPS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    ops: _containers.RepeatedCompositeFieldContainer[ArtifactOp]
    total: int
    next_page_token: str
    def __init__(self, ops: _Optional[_Iterable[_Union[ArtifactOp, _Mapping]]] = ..., total: _Optional[int] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class WatchArtifactsRequest(_message.Message):
    __slots__ = ("project", "artifact", "after_hlc", "kinds")
    PROJECT_FIELD_NUMBER: _ClassVar[int]
    ARTIFACT_FIELD_NUMBER: _ClassVar[int]
    AFTER_HLC_FIELD_NUMBER: _ClassVar[int]
    KINDS_FIELD_NUMBER: _ClassVar[int]
    project: str
    artifact: str
    after_hlc: str
    kinds: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, project: _Optional[str] = ..., artifact: _Optional[str] = ..., after_hlc: _Optional[str] = ..., kinds: _Optional[_Iterable[str]] = ...) -> None: ...

class WatchArtifactsResponse(_message.Message):
    __slots__ = ("op",)
    OP_FIELD_NUMBER: _ClassVar[int]
    op: ArtifactOp
    def __init__(self, op: _Optional[_Union[ArtifactOp, _Mapping]] = ...) -> None: ...
