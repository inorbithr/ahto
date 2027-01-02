// @generated
/// Generated client implementations.
pub mod p2p_service_client {
    #![allow(
        unused_variables,
        dead_code,
        missing_docs,
        clippy::wildcard_imports,
        clippy::let_unit_value,
    )]
    use tonic::codegen::*;
    use tonic::codegen::http::Uri;
    #[derive(Debug, Clone)]
    pub struct P2pServiceClient<T> {
        inner: tonic::client::Grpc<T>,
    }
    impl P2pServiceClient<tonic::transport::Channel> {
        /// Attempt to create a new client by connecting to a given endpoint.
        pub async fn connect<D>(dst: D) -> Result<Self, tonic::transport::Error>
        where
            D: TryInto<tonic::transport::Endpoint>,
            D::Error: Into<StdError>,
        {
            let conn = tonic::transport::Endpoint::new(dst)?.connect().await?;
            Ok(Self::new(conn))
        }
    }
    impl<T> P2pServiceClient<T>
    where
        T: tonic::client::GrpcService<tonic::body::Body>,
        T::Error: Into<StdError>,
        T::ResponseBody: Body<Data = Bytes> + std::marker::Send + 'static,
        <T::ResponseBody as Body>::Error: Into<StdError> + std::marker::Send,
    {
        pub fn new(inner: T) -> Self {
            let inner = tonic::client::Grpc::new(inner);
            Self { inner }
        }
        pub fn with_origin(inner: T, origin: Uri) -> Self {
            let inner = tonic::client::Grpc::with_origin(inner, origin);
            Self { inner }
        }
        pub fn with_interceptor<F>(
            inner: T,
            interceptor: F,
        ) -> P2pServiceClient<InterceptedService<T, F>>
        where
            F: tonic::service::Interceptor,
            T::ResponseBody: Default,
            T: tonic::codegen::Service<
                http::Request<tonic::body::Body>,
                Response = http::Response<
                    <T as tonic::client::GrpcService<tonic::body::Body>>::ResponseBody,
                >,
            >,
            <T as tonic::codegen::Service<
                http::Request<tonic::body::Body>,
            >>::Error: Into<StdError> + std::marker::Send + std::marker::Sync,
        {
            P2pServiceClient::new(InterceptedService::new(inner, interceptor))
        }
        /// Compress requests with the given encoding.
        ///
        /// This requires the server to support it otherwise it might respond with an
        /// error.
        #[must_use]
        pub fn send_compressed(mut self, encoding: CompressionEncoding) -> Self {
            self.inner = self.inner.send_compressed(encoding);
            self
        }
        /// Enable decompressing responses.
        #[must_use]
        pub fn accept_compressed(mut self, encoding: CompressionEncoding) -> Self {
            self.inner = self.inner.accept_compressed(encoding);
            self
        }
        /// Limits the maximum size of a decoded message.
        ///
        /// Default: `4MB`
        #[must_use]
        pub fn max_decoding_message_size(mut self, limit: usize) -> Self {
            self.inner = self.inner.max_decoding_message_size(limit);
            self
        }
        /// Limits the maximum size of an encoded message.
        ///
        /// Default: `usize::MAX`
        #[must_use]
        pub fn max_encoding_message_size(mut self, limit: usize) -> Self {
            self.inner = self.inner.max_encoding_message_size(limit);
            self
        }
        pub async fn create_network(
            &mut self,
            request: impl tonic::IntoRequest<super::CreateNetworkRequest>,
        ) -> std::result::Result<
            tonic::Response<super::CreateNetworkResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/CreateNetwork",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "CreateNetwork"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn begin_first_key(
            &mut self,
            request: impl tonic::IntoRequest<super::BeginFirstKeyRequest>,
        ) -> std::result::Result<
            tonic::Response<super::BeginFirstKeyResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/BeginFirstKey",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "BeginFirstKey"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn finish_first_key(
            &mut self,
            request: impl tonic::IntoRequest<super::FinishFirstKeyRequest>,
        ) -> std::result::Result<
            tonic::Response<super::FinishFirstKeyResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/FinishFirstKey",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "FinishFirstKey"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn discard_first_key(
            &mut self,
            request: impl tonic::IntoRequest<super::DiscardFirstKeyRequest>,
        ) -> std::result::Result<
            tonic::Response<super::DiscardFirstKeyResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/DiscardFirstKey",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "DiscardFirstKey"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn create_invite(
            &mut self,
            request: impl tonic::IntoRequest<super::CreateInviteRequest>,
        ) -> std::result::Result<
            tonic::Response<super::CreateInviteResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/CreateInvite",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "CreateInvite"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn join_network(
            &mut self,
            request: impl tonic::IntoRequest<super::JoinNetworkRequest>,
        ) -> std::result::Result<
            tonic::Response<super::JoinNetworkResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/JoinNetwork",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "JoinNetwork"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn announce_join(
            &mut self,
            request: impl tonic::IntoRequest<super::AnnounceJoinRequest>,
        ) -> std::result::Result<
            tonic::Response<super::AnnounceJoinResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/AnnounceJoin",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "AnnounceJoin"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_join_status(
            &mut self,
            request: impl tonic::IntoRequest<super::GetJoinStatusRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetJoinStatusResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/GetJoinStatus",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "GetJoinStatus"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn admit_member(
            &mut self,
            request: impl tonic::IntoRequest<super::AdmitMemberRequest>,
        ) -> std::result::Result<
            tonic::Response<super::AdmitMemberResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/AdmitMember",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "AdmitMember"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn publish_log(
            &mut self,
            request: impl tonic::IntoRequest<super::PublishLogRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishLogResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/PublishLog",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "PublishLog"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn finish_join(
            &mut self,
            request: impl tonic::IntoRequest<super::FinishJoinRequest>,
        ) -> std::result::Result<
            tonic::Response<super::FinishJoinResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/FinishJoin",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "FinishJoin"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn revoke_invite(
            &mut self,
            request: impl tonic::IntoRequest<super::RevokeInviteRequest>,
        ) -> std::result::Result<
            tonic::Response<super::RevokeInviteResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/RevokeInvite",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "RevokeInvite"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn leave_network(
            &mut self,
            request: impl tonic::IntoRequest<super::LeaveNetworkRequest>,
        ) -> std::result::Result<
            tonic::Response<super::LeaveNetworkResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/LeaveNetwork",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "LeaveNetwork"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn set_network_bootstrap(
            &mut self,
            request: impl tonic::IntoRequest<super::SetNetworkBootstrapRequest>,
        ) -> std::result::Result<
            tonic::Response<super::SetNetworkBootstrapResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/SetNetworkBootstrap",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.p2p.v1.P2PService", "SetNetworkBootstrap"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_networks(
            &mut self,
            request: impl tonic::IntoRequest<super::ListNetworksRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListNetworksResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/ListNetworks",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "ListNetworks"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_self(
            &mut self,
            request: impl tonic::IntoRequest<super::GetSelfRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetSelfResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/GetSelf",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "GetSelf"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_peers(
            &mut self,
            request: impl tonic::IntoRequest<super::ListPeersRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListPeersResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/ListPeers",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "ListPeers"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn watch_peers(
            &mut self,
            request: impl tonic::IntoRequest<super::WatchPeersRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::WatchPeersResponse>>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/WatchPeers",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "WatchPeers"));
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn list_join_requests(
            &mut self,
            request: impl tonic::IntoRequest<super::ListJoinRequestsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListJoinRequestsResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/ListJoinRequests",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "ListJoinRequests"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn watch_join_requests(
            &mut self,
            request: impl tonic::IntoRequest<super::WatchJoinRequestsRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::WatchJoinRequestsResponse>>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/WatchJoinRequests",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "WatchJoinRequests"));
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn decline_join_request(
            &mut self,
            request: impl tonic::IntoRequest<super::DeclineJoinRequestRequest>,
        ) -> std::result::Result<
            tonic::Response<super::DeclineJoinRequestResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/DeclineJoinRequest",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "DeclineJoinRequest"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn revoke_member(
            &mut self,
            request: impl tonic::IntoRequest<super::RevokeMemberRequest>,
        ) -> std::result::Result<
            tonic::Response<super::RevokeMemberResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/RevokeMember",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "RevokeMember"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_members(
            &mut self,
            request: impl tonic::IntoRequest<super::ListMembersRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListMembersResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/ListMembers",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "ListMembers"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_member_at(
            &mut self,
            request: impl tonic::IntoRequest<super::GetMemberAtRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetMemberAtResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.P2PService/GetMemberAt",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.P2PService", "GetMemberAt"));
            self.inner.unary(req, path, codec).await
        }
    }
}
/// Generated server implementations.
pub mod p2p_service_server {
    #![allow(
        unused_variables,
        dead_code,
        missing_docs,
        clippy::wildcard_imports,
        clippy::let_unit_value,
    )]
    use tonic::codegen::*;
    /// Generated trait containing gRPC methods that should be implemented for use with P2pServiceServer.
    #[async_trait]
    pub trait P2pService: std::marker::Send + std::marker::Sync + 'static {
        async fn create_network(
            &self,
            request: tonic::Request<super::CreateNetworkRequest>,
        ) -> std::result::Result<
            tonic::Response<super::CreateNetworkResponse>,
            tonic::Status,
        >;
        async fn begin_first_key(
            &self,
            request: tonic::Request<super::BeginFirstKeyRequest>,
        ) -> std::result::Result<
            tonic::Response<super::BeginFirstKeyResponse>,
            tonic::Status,
        >;
        async fn finish_first_key(
            &self,
            request: tonic::Request<super::FinishFirstKeyRequest>,
        ) -> std::result::Result<
            tonic::Response<super::FinishFirstKeyResponse>,
            tonic::Status,
        >;
        async fn discard_first_key(
            &self,
            request: tonic::Request<super::DiscardFirstKeyRequest>,
        ) -> std::result::Result<
            tonic::Response<super::DiscardFirstKeyResponse>,
            tonic::Status,
        >;
        async fn create_invite(
            &self,
            request: tonic::Request<super::CreateInviteRequest>,
        ) -> std::result::Result<
            tonic::Response<super::CreateInviteResponse>,
            tonic::Status,
        >;
        async fn join_network(
            &self,
            request: tonic::Request<super::JoinNetworkRequest>,
        ) -> std::result::Result<
            tonic::Response<super::JoinNetworkResponse>,
            tonic::Status,
        >;
        async fn announce_join(
            &self,
            request: tonic::Request<super::AnnounceJoinRequest>,
        ) -> std::result::Result<
            tonic::Response<super::AnnounceJoinResponse>,
            tonic::Status,
        >;
        async fn get_join_status(
            &self,
            request: tonic::Request<super::GetJoinStatusRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetJoinStatusResponse>,
            tonic::Status,
        >;
        async fn admit_member(
            &self,
            request: tonic::Request<super::AdmitMemberRequest>,
        ) -> std::result::Result<
            tonic::Response<super::AdmitMemberResponse>,
            tonic::Status,
        >;
        async fn publish_log(
            &self,
            request: tonic::Request<super::PublishLogRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishLogResponse>,
            tonic::Status,
        >;
        async fn finish_join(
            &self,
            request: tonic::Request<super::FinishJoinRequest>,
        ) -> std::result::Result<
            tonic::Response<super::FinishJoinResponse>,
            tonic::Status,
        >;
        async fn revoke_invite(
            &self,
            request: tonic::Request<super::RevokeInviteRequest>,
        ) -> std::result::Result<
            tonic::Response<super::RevokeInviteResponse>,
            tonic::Status,
        >;
        async fn leave_network(
            &self,
            request: tonic::Request<super::LeaveNetworkRequest>,
        ) -> std::result::Result<
            tonic::Response<super::LeaveNetworkResponse>,
            tonic::Status,
        >;
        async fn set_network_bootstrap(
            &self,
            request: tonic::Request<super::SetNetworkBootstrapRequest>,
        ) -> std::result::Result<
            tonic::Response<super::SetNetworkBootstrapResponse>,
            tonic::Status,
        >;
        async fn list_networks(
            &self,
            request: tonic::Request<super::ListNetworksRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListNetworksResponse>,
            tonic::Status,
        >;
        async fn get_self(
            &self,
            request: tonic::Request<super::GetSelfRequest>,
        ) -> std::result::Result<tonic::Response<super::GetSelfResponse>, tonic::Status>;
        async fn list_peers(
            &self,
            request: tonic::Request<super::ListPeersRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListPeersResponse>,
            tonic::Status,
        >;
        /// Server streaming response type for the WatchPeers method.
        type WatchPeersStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::WatchPeersResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn watch_peers(
            &self,
            request: tonic::Request<super::WatchPeersRequest>,
        ) -> std::result::Result<tonic::Response<Self::WatchPeersStream>, tonic::Status>;
        async fn list_join_requests(
            &self,
            request: tonic::Request<super::ListJoinRequestsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListJoinRequestsResponse>,
            tonic::Status,
        >;
        /// Server streaming response type for the WatchJoinRequests method.
        type WatchJoinRequestsStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<
                    super::WatchJoinRequestsResponse,
                    tonic::Status,
                >,
            >
            + std::marker::Send
            + 'static;
        async fn watch_join_requests(
            &self,
            request: tonic::Request<super::WatchJoinRequestsRequest>,
        ) -> std::result::Result<
            tonic::Response<Self::WatchJoinRequestsStream>,
            tonic::Status,
        >;
        async fn decline_join_request(
            &self,
            request: tonic::Request<super::DeclineJoinRequestRequest>,
        ) -> std::result::Result<
            tonic::Response<super::DeclineJoinRequestResponse>,
            tonic::Status,
        >;
        async fn revoke_member(
            &self,
            request: tonic::Request<super::RevokeMemberRequest>,
        ) -> std::result::Result<
            tonic::Response<super::RevokeMemberResponse>,
            tonic::Status,
        >;
        async fn list_members(
            &self,
            request: tonic::Request<super::ListMembersRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListMembersResponse>,
            tonic::Status,
        >;
        async fn get_member_at(
            &self,
            request: tonic::Request<super::GetMemberAtRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetMemberAtResponse>,
            tonic::Status,
        >;
    }
    #[derive(Debug)]
    pub struct P2pServiceServer<T> {
        inner: Arc<T>,
        accept_compression_encodings: EnabledCompressionEncodings,
        send_compression_encodings: EnabledCompressionEncodings,
        max_decoding_message_size: Option<usize>,
        max_encoding_message_size: Option<usize>,
    }
    impl<T> P2pServiceServer<T> {
        pub fn new(inner: T) -> Self {
            Self::from_arc(Arc::new(inner))
        }
        pub fn from_arc(inner: Arc<T>) -> Self {
            Self {
                inner,
                accept_compression_encodings: Default::default(),
                send_compression_encodings: Default::default(),
                max_decoding_message_size: None,
                max_encoding_message_size: None,
            }
        }
        pub fn with_interceptor<F>(
            inner: T,
            interceptor: F,
        ) -> InterceptedService<Self, F>
        where
            F: tonic::service::Interceptor,
        {
            InterceptedService::new(Self::new(inner), interceptor)
        }
        /// Enable decompressing requests with the given encoding.
        #[must_use]
        pub fn accept_compressed(mut self, encoding: CompressionEncoding) -> Self {
            self.accept_compression_encodings.enable(encoding);
            self
        }
        /// Compress responses with the given encoding, if the client supports it.
        #[must_use]
        pub fn send_compressed(mut self, encoding: CompressionEncoding) -> Self {
            self.send_compression_encodings.enable(encoding);
            self
        }
        /// Limits the maximum size of a decoded message.
        ///
        /// Default: `4MB`
        #[must_use]
        pub fn max_decoding_message_size(mut self, limit: usize) -> Self {
            self.max_decoding_message_size = Some(limit);
            self
        }
        /// Limits the maximum size of an encoded message.
        ///
        /// Default: `usize::MAX`
        #[must_use]
        pub fn max_encoding_message_size(mut self, limit: usize) -> Self {
            self.max_encoding_message_size = Some(limit);
            self
        }
    }
    impl<T, B> tonic::codegen::Service<http::Request<B>> for P2pServiceServer<T>
    where
        T: P2pService,
        B: Body + std::marker::Send + 'static,
        B::Error: Into<StdError> + std::marker::Send + 'static,
    {
        type Response = http::Response<tonic::body::Body>;
        type Error = std::convert::Infallible;
        type Future = BoxFuture<Self::Response, Self::Error>;
        fn poll_ready(
            &mut self,
            _cx: &mut Context<'_>,
        ) -> Poll<std::result::Result<(), Self::Error>> {
            Poll::Ready(Ok(()))
        }
        fn call(&mut self, req: http::Request<B>) -> Self::Future {
            match req.uri().path() {
                "/ahto.p2p.v1.P2PService/CreateNetwork" => {
                    #[allow(non_camel_case_types)]
                    struct CreateNetworkSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::CreateNetworkRequest>
                    for CreateNetworkSvc<T> {
                        type Response = super::CreateNetworkResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::CreateNetworkRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::create_network(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = CreateNetworkSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/BeginFirstKey" => {
                    #[allow(non_camel_case_types)]
                    struct BeginFirstKeySvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::BeginFirstKeyRequest>
                    for BeginFirstKeySvc<T> {
                        type Response = super::BeginFirstKeyResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::BeginFirstKeyRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::begin_first_key(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = BeginFirstKeySvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/FinishFirstKey" => {
                    #[allow(non_camel_case_types)]
                    struct FinishFirstKeySvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::FinishFirstKeyRequest>
                    for FinishFirstKeySvc<T> {
                        type Response = super::FinishFirstKeyResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::FinishFirstKeyRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::finish_first_key(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = FinishFirstKeySvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/DiscardFirstKey" => {
                    #[allow(non_camel_case_types)]
                    struct DiscardFirstKeySvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::DiscardFirstKeyRequest>
                    for DiscardFirstKeySvc<T> {
                        type Response = super::DiscardFirstKeyResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::DiscardFirstKeyRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::discard_first_key(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = DiscardFirstKeySvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/CreateInvite" => {
                    #[allow(non_camel_case_types)]
                    struct CreateInviteSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::CreateInviteRequest>
                    for CreateInviteSvc<T> {
                        type Response = super::CreateInviteResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::CreateInviteRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::create_invite(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = CreateInviteSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/JoinNetwork" => {
                    #[allow(non_camel_case_types)]
                    struct JoinNetworkSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::JoinNetworkRequest>
                    for JoinNetworkSvc<T> {
                        type Response = super::JoinNetworkResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::JoinNetworkRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::join_network(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = JoinNetworkSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/AnnounceJoin" => {
                    #[allow(non_camel_case_types)]
                    struct AnnounceJoinSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::AnnounceJoinRequest>
                    for AnnounceJoinSvc<T> {
                        type Response = super::AnnounceJoinResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::AnnounceJoinRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::announce_join(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = AnnounceJoinSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/GetJoinStatus" => {
                    #[allow(non_camel_case_types)]
                    struct GetJoinStatusSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::GetJoinStatusRequest>
                    for GetJoinStatusSvc<T> {
                        type Response = super::GetJoinStatusResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetJoinStatusRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::get_join_status(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = GetJoinStatusSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/AdmitMember" => {
                    #[allow(non_camel_case_types)]
                    struct AdmitMemberSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::AdmitMemberRequest>
                    for AdmitMemberSvc<T> {
                        type Response = super::AdmitMemberResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::AdmitMemberRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::admit_member(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = AdmitMemberSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/PublishLog" => {
                    #[allow(non_camel_case_types)]
                    struct PublishLogSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::PublishLogRequest>
                    for PublishLogSvc<T> {
                        type Response = super::PublishLogResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::PublishLogRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::publish_log(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = PublishLogSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/FinishJoin" => {
                    #[allow(non_camel_case_types)]
                    struct FinishJoinSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::FinishJoinRequest>
                    for FinishJoinSvc<T> {
                        type Response = super::FinishJoinResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::FinishJoinRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::finish_join(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = FinishJoinSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/RevokeInvite" => {
                    #[allow(non_camel_case_types)]
                    struct RevokeInviteSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::RevokeInviteRequest>
                    for RevokeInviteSvc<T> {
                        type Response = super::RevokeInviteResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::RevokeInviteRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::revoke_invite(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = RevokeInviteSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/LeaveNetwork" => {
                    #[allow(non_camel_case_types)]
                    struct LeaveNetworkSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::LeaveNetworkRequest>
                    for LeaveNetworkSvc<T> {
                        type Response = super::LeaveNetworkResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::LeaveNetworkRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::leave_network(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = LeaveNetworkSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/SetNetworkBootstrap" => {
                    #[allow(non_camel_case_types)]
                    struct SetNetworkBootstrapSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::SetNetworkBootstrapRequest>
                    for SetNetworkBootstrapSvc<T> {
                        type Response = super::SetNetworkBootstrapResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::SetNetworkBootstrapRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::set_network_bootstrap(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = SetNetworkBootstrapSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/ListNetworks" => {
                    #[allow(non_camel_case_types)]
                    struct ListNetworksSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::ListNetworksRequest>
                    for ListNetworksSvc<T> {
                        type Response = super::ListNetworksResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListNetworksRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::list_networks(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = ListNetworksSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/GetSelf" => {
                    #[allow(non_camel_case_types)]
                    struct GetSelfSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::GetSelfRequest>
                    for GetSelfSvc<T> {
                        type Response = super::GetSelfResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetSelfRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::get_self(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = GetSelfSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/ListPeers" => {
                    #[allow(non_camel_case_types)]
                    struct ListPeersSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::ListPeersRequest>
                    for ListPeersSvc<T> {
                        type Response = super::ListPeersResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListPeersRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::list_peers(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = ListPeersSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/WatchPeers" => {
                    #[allow(non_camel_case_types)]
                    struct WatchPeersSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::ServerStreamingService<super::WatchPeersRequest>
                    for WatchPeersSvc<T> {
                        type Response = super::WatchPeersResponse;
                        type ResponseStream = T::WatchPeersStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::WatchPeersRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::watch_peers(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = WatchPeersSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.server_streaming(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/ListJoinRequests" => {
                    #[allow(non_camel_case_types)]
                    struct ListJoinRequestsSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::ListJoinRequestsRequest>
                    for ListJoinRequestsSvc<T> {
                        type Response = super::ListJoinRequestsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListJoinRequestsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::list_join_requests(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = ListJoinRequestsSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/WatchJoinRequests" => {
                    #[allow(non_camel_case_types)]
                    struct WatchJoinRequestsSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::ServerStreamingService<
                        super::WatchJoinRequestsRequest,
                    > for WatchJoinRequestsSvc<T> {
                        type Response = super::WatchJoinRequestsResponse;
                        type ResponseStream = T::WatchJoinRequestsStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::WatchJoinRequestsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::watch_join_requests(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = WatchJoinRequestsSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.server_streaming(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/DeclineJoinRequest" => {
                    #[allow(non_camel_case_types)]
                    struct DeclineJoinRequestSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::DeclineJoinRequestRequest>
                    for DeclineJoinRequestSvc<T> {
                        type Response = super::DeclineJoinRequestResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::DeclineJoinRequestRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::decline_join_request(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = DeclineJoinRequestSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/RevokeMember" => {
                    #[allow(non_camel_case_types)]
                    struct RevokeMemberSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::RevokeMemberRequest>
                    for RevokeMemberSvc<T> {
                        type Response = super::RevokeMemberResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::RevokeMemberRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::revoke_member(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = RevokeMemberSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/ListMembers" => {
                    #[allow(non_camel_case_types)]
                    struct ListMembersSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::ListMembersRequest>
                    for ListMembersSvc<T> {
                        type Response = super::ListMembersResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListMembersRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::list_members(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = ListMembersSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.P2PService/GetMemberAt" => {
                    #[allow(non_camel_case_types)]
                    struct GetMemberAtSvc<T: P2pService>(pub Arc<T>);
                    impl<
                        T: P2pService,
                    > tonic::server::UnaryService<super::GetMemberAtRequest>
                    for GetMemberAtSvc<T> {
                        type Response = super::GetMemberAtResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetMemberAtRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as P2pService>::get_member_at(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = GetMemberAtSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                _ => {
                    Box::pin(async move {
                        let mut response = http::Response::new(
                            tonic::body::Body::default(),
                        );
                        let headers = response.headers_mut();
                        headers
                            .insert(
                                tonic::Status::GRPC_STATUS,
                                (tonic::Code::Unimplemented as i32).into(),
                            );
                        headers
                            .insert(
                                http::header::CONTENT_TYPE,
                                tonic::metadata::GRPC_CONTENT_TYPE,
                            );
                        Ok(response)
                    })
                }
            }
        }
    }
    impl<T> Clone for P2pServiceServer<T> {
        fn clone(&self) -> Self {
            let inner = self.inner.clone();
            Self {
                inner,
                accept_compression_encodings: self.accept_compression_encodings,
                send_compression_encodings: self.send_compression_encodings,
                max_decoding_message_size: self.max_decoding_message_size,
                max_encoding_message_size: self.max_encoding_message_size,
            }
        }
    }
    /// Generated gRPC service name
    pub const SERVICE_NAME: &str = "ahto.p2p.v1.P2PService";
    impl<T> tonic::server::NamedService for P2pServiceServer<T> {
        const NAME: &'static str = SERVICE_NAME;
    }
}
/// Generated client implementations.
pub mod phone_link_service_client {
    #![allow(
        unused_variables,
        dead_code,
        missing_docs,
        clippy::wildcard_imports,
        clippy::let_unit_value,
    )]
    use tonic::codegen::*;
    use tonic::codegen::http::Uri;
    #[derive(Debug, Clone)]
    pub struct PhoneLinkServiceClient<T> {
        inner: tonic::client::Grpc<T>,
    }
    impl PhoneLinkServiceClient<tonic::transport::Channel> {
        /// Attempt to create a new client by connecting to a given endpoint.
        pub async fn connect<D>(dst: D) -> Result<Self, tonic::transport::Error>
        where
            D: TryInto<tonic::transport::Endpoint>,
            D::Error: Into<StdError>,
        {
            let conn = tonic::transport::Endpoint::new(dst)?.connect().await?;
            Ok(Self::new(conn))
        }
    }
    impl<T> PhoneLinkServiceClient<T>
    where
        T: tonic::client::GrpcService<tonic::body::Body>,
        T::Error: Into<StdError>,
        T::ResponseBody: Body<Data = Bytes> + std::marker::Send + 'static,
        <T::ResponseBody as Body>::Error: Into<StdError> + std::marker::Send,
    {
        pub fn new(inner: T) -> Self {
            let inner = tonic::client::Grpc::new(inner);
            Self { inner }
        }
        pub fn with_origin(inner: T, origin: Uri) -> Self {
            let inner = tonic::client::Grpc::with_origin(inner, origin);
            Self { inner }
        }
        pub fn with_interceptor<F>(
            inner: T,
            interceptor: F,
        ) -> PhoneLinkServiceClient<InterceptedService<T, F>>
        where
            F: tonic::service::Interceptor,
            T::ResponseBody: Default,
            T: tonic::codegen::Service<
                http::Request<tonic::body::Body>,
                Response = http::Response<
                    <T as tonic::client::GrpcService<tonic::body::Body>>::ResponseBody,
                >,
            >,
            <T as tonic::codegen::Service<
                http::Request<tonic::body::Body>,
            >>::Error: Into<StdError> + std::marker::Send + std::marker::Sync,
        {
            PhoneLinkServiceClient::new(InterceptedService::new(inner, interceptor))
        }
        /// Compress requests with the given encoding.
        ///
        /// This requires the server to support it otherwise it might respond with an
        /// error.
        #[must_use]
        pub fn send_compressed(mut self, encoding: CompressionEncoding) -> Self {
            self.inner = self.inner.send_compressed(encoding);
            self
        }
        /// Enable decompressing responses.
        #[must_use]
        pub fn accept_compressed(mut self, encoding: CompressionEncoding) -> Self {
            self.inner = self.inner.accept_compressed(encoding);
            self
        }
        /// Limits the maximum size of a decoded message.
        ///
        /// Default: `4MB`
        #[must_use]
        pub fn max_decoding_message_size(mut self, limit: usize) -> Self {
            self.inner = self.inner.max_decoding_message_size(limit);
            self
        }
        /// Limits the maximum size of an encoded message.
        ///
        /// Default: `usize::MAX`
        #[must_use]
        pub fn max_encoding_message_size(mut self, limit: usize) -> Self {
            self.inner = self.inner.max_encoding_message_size(limit);
            self
        }
        pub async fn publish_items(
            &mut self,
            request: impl tonic::IntoRequest<super::PublishItemsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishItemsResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/PublishItems",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "PublishItems"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn watch_link(
            &mut self,
            request: impl tonic::IntoRequest<super::WatchLinkRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::WatchLinkResponse>>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/WatchLink",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "WatchLink"));
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn publish_detail(
            &mut self,
            request: impl tonic::IntoRequest<super::PublishDetailRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishDetailResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/PublishDetail",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "PublishDetail"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn resolve_answer(
            &mut self,
            request: impl tonic::IntoRequest<super::ResolveAnswerRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ResolveAnswerResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/ResolveAnswer",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "ResolveAnswer"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn publish_agents(
            &mut self,
            request: impl tonic::IntoRequest<super::PublishAgentsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishAgentsResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/PublishAgents",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "PublishAgents"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn publish_status(
            &mut self,
            request: impl tonic::IntoRequest<super::PublishStatusRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishStatusResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/PublishStatus",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "PublishStatus"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn publish_offers(
            &mut self,
            request: impl tonic::IntoRequest<super::PublishOffersRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishOffersResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/PublishOffers",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "PublishOffers"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn resolve_phone_request(
            &mut self,
            request: impl tonic::IntoRequest<super::ResolvePhoneRequestRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ResolvePhoneRequestResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/ResolvePhoneRequest",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new(
                        "ahto.p2p.v1.PhoneLinkService",
                        "ResolvePhoneRequest",
                    ),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn publish_shares(
            &mut self,
            request: impl tonic::IntoRequest<super::PublishSharesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishSharesResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/PublishShares",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "PublishShares"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn push_terminal_frame(
            &mut self,
            request: impl tonic::IntoRequest<super::PushTerminalFrameRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PushTerminalFrameResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/PushTerminalFrame",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "PushTerminalFrame"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn publish_views(
            &mut self,
            request: impl tonic::IntoRequest<super::PublishViewsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishViewsResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/PublishViews",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "PublishViews"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn push_view_part(
            &mut self,
            request: impl tonic::IntoRequest<super::PushViewPartRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PushViewPartResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/PushViewPart",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "PushViewPart"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_phones(
            &mut self,
            request: impl tonic::IntoRequest<super::ListPhonesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListPhonesResponse>,
            tonic::Status,
        > {
            self.inner
                .ready()
                .await
                .map_err(|e| {
                    tonic::Status::unknown(
                        format!("Service was not ready: {}", e.into()),
                    )
                })?;
            let codec = tonic_prost::ProstCodec::default();
            let path = http::uri::PathAndQuery::from_static(
                "/ahto.p2p.v1.PhoneLinkService/ListPhones",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.p2p.v1.PhoneLinkService", "ListPhones"));
            self.inner.unary(req, path, codec).await
        }
    }
}
/// Generated server implementations.
pub mod phone_link_service_server {
    #![allow(
        unused_variables,
        dead_code,
        missing_docs,
        clippy::wildcard_imports,
        clippy::let_unit_value,
    )]
    use tonic::codegen::*;
    /// Generated trait containing gRPC methods that should be implemented for use with PhoneLinkServiceServer.
    #[async_trait]
    pub trait PhoneLinkService: std::marker::Send + std::marker::Sync + 'static {
        async fn publish_items(
            &self,
            request: tonic::Request<super::PublishItemsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishItemsResponse>,
            tonic::Status,
        >;
        /// Server streaming response type for the WatchLink method.
        type WatchLinkStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::WatchLinkResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn watch_link(
            &self,
            request: tonic::Request<super::WatchLinkRequest>,
        ) -> std::result::Result<tonic::Response<Self::WatchLinkStream>, tonic::Status>;
        async fn publish_detail(
            &self,
            request: tonic::Request<super::PublishDetailRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishDetailResponse>,
            tonic::Status,
        >;
        async fn resolve_answer(
            &self,
            request: tonic::Request<super::ResolveAnswerRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ResolveAnswerResponse>,
            tonic::Status,
        >;
        async fn publish_agents(
            &self,
            request: tonic::Request<super::PublishAgentsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishAgentsResponse>,
            tonic::Status,
        >;
        async fn publish_status(
            &self,
            request: tonic::Request<super::PublishStatusRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishStatusResponse>,
            tonic::Status,
        >;
        async fn publish_offers(
            &self,
            request: tonic::Request<super::PublishOffersRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishOffersResponse>,
            tonic::Status,
        >;
        async fn resolve_phone_request(
            &self,
            request: tonic::Request<super::ResolvePhoneRequestRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ResolvePhoneRequestResponse>,
            tonic::Status,
        >;
        async fn publish_shares(
            &self,
            request: tonic::Request<super::PublishSharesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishSharesResponse>,
            tonic::Status,
        >;
        async fn push_terminal_frame(
            &self,
            request: tonic::Request<super::PushTerminalFrameRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PushTerminalFrameResponse>,
            tonic::Status,
        >;
        async fn publish_views(
            &self,
            request: tonic::Request<super::PublishViewsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PublishViewsResponse>,
            tonic::Status,
        >;
        async fn push_view_part(
            &self,
            request: tonic::Request<super::PushViewPartRequest>,
        ) -> std::result::Result<
            tonic::Response<super::PushViewPartResponse>,
            tonic::Status,
        >;
        async fn list_phones(
            &self,
            request: tonic::Request<super::ListPhonesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListPhonesResponse>,
            tonic::Status,
        >;
    }
    #[derive(Debug)]
    pub struct PhoneLinkServiceServer<T> {
        inner: Arc<T>,
        accept_compression_encodings: EnabledCompressionEncodings,
        send_compression_encodings: EnabledCompressionEncodings,
        max_decoding_message_size: Option<usize>,
        max_encoding_message_size: Option<usize>,
    }
    impl<T> PhoneLinkServiceServer<T> {
        pub fn new(inner: T) -> Self {
            Self::from_arc(Arc::new(inner))
        }
        pub fn from_arc(inner: Arc<T>) -> Self {
            Self {
                inner,
                accept_compression_encodings: Default::default(),
                send_compression_encodings: Default::default(),
                max_decoding_message_size: None,
                max_encoding_message_size: None,
            }
        }
        pub fn with_interceptor<F>(
            inner: T,
            interceptor: F,
        ) -> InterceptedService<Self, F>
        where
            F: tonic::service::Interceptor,
        {
            InterceptedService::new(Self::new(inner), interceptor)
        }
        /// Enable decompressing requests with the given encoding.
        #[must_use]
        pub fn accept_compressed(mut self, encoding: CompressionEncoding) -> Self {
            self.accept_compression_encodings.enable(encoding);
            self
        }
        /// Compress responses with the given encoding, if the client supports it.
        #[must_use]
        pub fn send_compressed(mut self, encoding: CompressionEncoding) -> Self {
            self.send_compression_encodings.enable(encoding);
            self
        }
        /// Limits the maximum size of a decoded message.
        ///
        /// Default: `4MB`
        #[must_use]
        pub fn max_decoding_message_size(mut self, limit: usize) -> Self {
            self.max_decoding_message_size = Some(limit);
            self
        }
        /// Limits the maximum size of an encoded message.
        ///
        /// Default: `usize::MAX`
        #[must_use]
        pub fn max_encoding_message_size(mut self, limit: usize) -> Self {
            self.max_encoding_message_size = Some(limit);
            self
        }
    }
    impl<T, B> tonic::codegen::Service<http::Request<B>> for PhoneLinkServiceServer<T>
    where
        T: PhoneLinkService,
        B: Body + std::marker::Send + 'static,
        B::Error: Into<StdError> + std::marker::Send + 'static,
    {
        type Response = http::Response<tonic::body::Body>;
        type Error = std::convert::Infallible;
        type Future = BoxFuture<Self::Response, Self::Error>;
        fn poll_ready(
            &mut self,
            _cx: &mut Context<'_>,
        ) -> Poll<std::result::Result<(), Self::Error>> {
            Poll::Ready(Ok(()))
        }
        fn call(&mut self, req: http::Request<B>) -> Self::Future {
            match req.uri().path() {
                "/ahto.p2p.v1.PhoneLinkService/PublishItems" => {
                    #[allow(non_camel_case_types)]
                    struct PublishItemsSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::PublishItemsRequest>
                    for PublishItemsSvc<T> {
                        type Response = super::PublishItemsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::PublishItemsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::publish_items(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = PublishItemsSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/WatchLink" => {
                    #[allow(non_camel_case_types)]
                    struct WatchLinkSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::ServerStreamingService<super::WatchLinkRequest>
                    for WatchLinkSvc<T> {
                        type Response = super::WatchLinkResponse;
                        type ResponseStream = T::WatchLinkStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::WatchLinkRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::watch_link(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = WatchLinkSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.server_streaming(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/PublishDetail" => {
                    #[allow(non_camel_case_types)]
                    struct PublishDetailSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::PublishDetailRequest>
                    for PublishDetailSvc<T> {
                        type Response = super::PublishDetailResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::PublishDetailRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::publish_detail(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = PublishDetailSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/ResolveAnswer" => {
                    #[allow(non_camel_case_types)]
                    struct ResolveAnswerSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::ResolveAnswerRequest>
                    for ResolveAnswerSvc<T> {
                        type Response = super::ResolveAnswerResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ResolveAnswerRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::resolve_answer(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = ResolveAnswerSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/PublishAgents" => {
                    #[allow(non_camel_case_types)]
                    struct PublishAgentsSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::PublishAgentsRequest>
                    for PublishAgentsSvc<T> {
                        type Response = super::PublishAgentsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::PublishAgentsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::publish_agents(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = PublishAgentsSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/PublishStatus" => {
                    #[allow(non_camel_case_types)]
                    struct PublishStatusSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::PublishStatusRequest>
                    for PublishStatusSvc<T> {
                        type Response = super::PublishStatusResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::PublishStatusRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::publish_status(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = PublishStatusSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/PublishOffers" => {
                    #[allow(non_camel_case_types)]
                    struct PublishOffersSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::PublishOffersRequest>
                    for PublishOffersSvc<T> {
                        type Response = super::PublishOffersResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::PublishOffersRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::publish_offers(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = PublishOffersSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/ResolvePhoneRequest" => {
                    #[allow(non_camel_case_types)]
                    struct ResolvePhoneRequestSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::ResolvePhoneRequestRequest>
                    for ResolvePhoneRequestSvc<T> {
                        type Response = super::ResolvePhoneRequestResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ResolvePhoneRequestRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::resolve_phone_request(
                                        &inner,
                                        request,
                                    )
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = ResolvePhoneRequestSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/PublishShares" => {
                    #[allow(non_camel_case_types)]
                    struct PublishSharesSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::PublishSharesRequest>
                    for PublishSharesSvc<T> {
                        type Response = super::PublishSharesResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::PublishSharesRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::publish_shares(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = PublishSharesSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/PushTerminalFrame" => {
                    #[allow(non_camel_case_types)]
                    struct PushTerminalFrameSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::PushTerminalFrameRequest>
                    for PushTerminalFrameSvc<T> {
                        type Response = super::PushTerminalFrameResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::PushTerminalFrameRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::push_terminal_frame(
                                        &inner,
                                        request,
                                    )
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = PushTerminalFrameSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/PublishViews" => {
                    #[allow(non_camel_case_types)]
                    struct PublishViewsSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::PublishViewsRequest>
                    for PublishViewsSvc<T> {
                        type Response = super::PublishViewsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::PublishViewsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::publish_views(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = PublishViewsSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/PushViewPart" => {
                    #[allow(non_camel_case_types)]
                    struct PushViewPartSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::PushViewPartRequest>
                    for PushViewPartSvc<T> {
                        type Response = super::PushViewPartResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::PushViewPartRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::push_view_part(&inner, request)
                                    .await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = PushViewPartSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                "/ahto.p2p.v1.PhoneLinkService/ListPhones" => {
                    #[allow(non_camel_case_types)]
                    struct ListPhonesSvc<T: PhoneLinkService>(pub Arc<T>);
                    impl<
                        T: PhoneLinkService,
                    > tonic::server::UnaryService<super::ListPhonesRequest>
                    for ListPhonesSvc<T> {
                        type Response = super::ListPhonesResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListPhonesRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as PhoneLinkService>::list_phones(&inner, request).await
                            };
                            Box::pin(fut)
                        }
                    }
                    let accept_compression_encodings = self.accept_compression_encodings;
                    let send_compression_encodings = self.send_compression_encodings;
                    let max_decoding_message_size = self.max_decoding_message_size;
                    let max_encoding_message_size = self.max_encoding_message_size;
                    let inner = self.inner.clone();
                    let fut = async move {
                        let method = ListPhonesSvc(inner);
                        let codec = tonic_prost::ProstCodec::default();
                        let mut grpc = tonic::server::Grpc::new(codec)
                            .apply_compression_config(
                                accept_compression_encodings,
                                send_compression_encodings,
                            )
                            .apply_max_message_size_config(
                                max_decoding_message_size,
                                max_encoding_message_size,
                            );
                        let res = grpc.unary(method, req).await;
                        Ok(res)
                    };
                    Box::pin(fut)
                }
                _ => {
                    Box::pin(async move {
                        let mut response = http::Response::new(
                            tonic::body::Body::default(),
                        );
                        let headers = response.headers_mut();
                        headers
                            .insert(
                                tonic::Status::GRPC_STATUS,
                                (tonic::Code::Unimplemented as i32).into(),
                            );
                        headers
                            .insert(
                                http::header::CONTENT_TYPE,
                                tonic::metadata::GRPC_CONTENT_TYPE,
                            );
                        Ok(response)
                    })
                }
            }
        }
    }
    impl<T> Clone for PhoneLinkServiceServer<T> {
        fn clone(&self) -> Self {
            let inner = self.inner.clone();
            Self {
                inner,
                accept_compression_encodings: self.accept_compression_encodings,
                send_compression_encodings: self.send_compression_encodings,
                max_decoding_message_size: self.max_decoding_message_size,
                max_encoding_message_size: self.max_encoding_message_size,
            }
        }
    }
    /// Generated gRPC service name
    pub const SERVICE_NAME: &str = "ahto.p2p.v1.PhoneLinkService";
    impl<T> tonic::server::NamedService for PhoneLinkServiceServer<T> {
        const NAME: &'static str = SERVICE_NAME;
    }
}
