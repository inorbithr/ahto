// @generated
/// Generated client implementations.
pub mod debug_service_client {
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
    pub struct DebugServiceClient<T> {
        inner: tonic::client::Grpc<T>,
    }
    impl DebugServiceClient<tonic::transport::Channel> {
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
    impl<T> DebugServiceClient<T>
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
        ) -> DebugServiceClient<InterceptedService<T, F>>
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
            DebugServiceClient::new(InterceptedService::new(inner, interceptor))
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
        pub async fn list_targets(
            &mut self,
            request: impl tonic::IntoRequest<super::ListTargetsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListTargetsResponse>,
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
                "/ahto.debug.v1.DebugService/ListTargets",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "ListTargets"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_node_stats(
            &mut self,
            request: impl tonic::IntoRequest<super::GetNodeStatsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetNodeStatsResponse>,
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
                "/ahto.debug.v1.DebugService/GetNodeStats",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "GetNodeStats"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn find_traces(
            &mut self,
            request: impl tonic::IntoRequest<super::FindTracesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::FindTracesResponse>,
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
                "/ahto.debug.v1.DebugService/FindTraces",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "FindTraces"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_trace(
            &mut self,
            request: impl tonic::IntoRequest<super::GetTraceRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetTraceResponse>,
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
                "/ahto.debug.v1.DebugService/GetTrace",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "GetTrace"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_logs(
            &mut self,
            request: impl tonic::IntoRequest<super::ListLogsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListLogsResponse>,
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
                "/ahto.debug.v1.DebugService/ListLogs",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "ListLogs"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn report_crash(
            &mut self,
            request: impl tonic::IntoRequest<super::ReportCrashRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ReportCrashResponse>,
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
                "/ahto.debug.v1.DebugService/ReportCrash",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "ReportCrash"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_crashes(
            &mut self,
            request: impl tonic::IntoRequest<super::ListCrashesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListCrashesResponse>,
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
                "/ahto.debug.v1.DebugService/ListCrashes",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "ListCrashes"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_crash(
            &mut self,
            request: impl tonic::IntoRequest<super::GetCrashRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetCrashResponse>,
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
                "/ahto.debug.v1.DebugService/GetCrash",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "GetCrash"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn create_probe(
            &mut self,
            request: impl tonic::IntoRequest<super::CreateProbeRequest>,
        ) -> std::result::Result<
            tonic::Response<super::CreateProbeResponse>,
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
                "/ahto.debug.v1.DebugService/CreateProbe",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "CreateProbe"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn approve_probe(
            &mut self,
            request: impl tonic::IntoRequest<super::ApproveProbeRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ApproveProbeResponse>,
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
                "/ahto.debug.v1.DebugService/ApproveProbe",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "ApproveProbe"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_probes(
            &mut self,
            request: impl tonic::IntoRequest<super::ListProbesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListProbesResponse>,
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
                "/ahto.debug.v1.DebugService/ListProbes",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "ListProbes"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_probe_sites(
            &mut self,
            request: impl tonic::IntoRequest<super::GetProbeSitesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetProbeSitesResponse>,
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
                "/ahto.debug.v1.DebugService/GetProbeSites",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "GetProbeSites"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn remove_probe(
            &mut self,
            request: impl tonic::IntoRequest<super::RemoveProbeRequest>,
        ) -> std::result::Result<
            tonic::Response<super::RemoveProbeResponse>,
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
                "/ahto.debug.v1.DebugService/RemoveProbe",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "RemoveProbe"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_agent_sessions(
            &mut self,
            request: impl tonic::IntoRequest<super::ListAgentSessionsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListAgentSessionsResponse>,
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
                "/ahto.debug.v1.DebugService/ListAgentSessions",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.debug.v1.DebugService", "ListAgentSessions"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_agent_session(
            &mut self,
            request: impl tonic::IntoRequest<super::GetAgentSessionRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetAgentSessionResponse>,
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
                "/ahto.debug.v1.DebugService/GetAgentSession",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.debug.v1.DebugService", "GetAgentSession"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_agent_traffic(
            &mut self,
            request: impl tonic::IntoRequest<super::ListAgentTrafficRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListAgentTrafficResponse>,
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
                "/ahto.debug.v1.DebugService/ListAgentTraffic",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.debug.v1.DebugService", "ListAgentTraffic"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn watch_agent_traffic(
            &mut self,
            request: impl tonic::IntoRequest<super::WatchAgentTrafficRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::WatchAgentTrafficResponse>>,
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
                "/ahto.debug.v1.DebugService/WatchAgentTraffic",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.debug.v1.DebugService", "WatchAgentTraffic"),
                );
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn get_agent_turn(
            &mut self,
            request: impl tonic::IntoRequest<super::GetAgentTurnRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetAgentTurnResponse>,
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
                "/ahto.debug.v1.DebugService/GetAgentTurn",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.debug.v1.DebugService", "GetAgentTurn"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_agent_efficiency(
            &mut self,
            request: impl tonic::IntoRequest<super::GetAgentEfficiencyRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetAgentEfficiencyResponse>,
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
                "/ahto.debug.v1.DebugService/GetAgentEfficiency",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.debug.v1.DebugService", "GetAgentEfficiency"),
                );
            self.inner.unary(req, path, codec).await
        }
    }
}
/// Generated server implementations.
pub mod debug_service_server {
    #![allow(
        unused_variables,
        dead_code,
        missing_docs,
        clippy::wildcard_imports,
        clippy::let_unit_value,
    )]
    use tonic::codegen::*;
    /// Generated trait containing gRPC methods that should be implemented for use with DebugServiceServer.
    #[async_trait]
    pub trait DebugService: std::marker::Send + std::marker::Sync + 'static {
        async fn list_targets(
            &self,
            request: tonic::Request<super::ListTargetsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListTargetsResponse>,
            tonic::Status,
        >;
        async fn get_node_stats(
            &self,
            request: tonic::Request<super::GetNodeStatsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetNodeStatsResponse>,
            tonic::Status,
        >;
        async fn find_traces(
            &self,
            request: tonic::Request<super::FindTracesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::FindTracesResponse>,
            tonic::Status,
        >;
        async fn get_trace(
            &self,
            request: tonic::Request<super::GetTraceRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetTraceResponse>,
            tonic::Status,
        >;
        async fn list_logs(
            &self,
            request: tonic::Request<super::ListLogsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListLogsResponse>,
            tonic::Status,
        >;
        async fn report_crash(
            &self,
            request: tonic::Request<super::ReportCrashRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ReportCrashResponse>,
            tonic::Status,
        >;
        async fn list_crashes(
            &self,
            request: tonic::Request<super::ListCrashesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListCrashesResponse>,
            tonic::Status,
        >;
        async fn get_crash(
            &self,
            request: tonic::Request<super::GetCrashRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetCrashResponse>,
            tonic::Status,
        >;
        async fn create_probe(
            &self,
            request: tonic::Request<super::CreateProbeRequest>,
        ) -> std::result::Result<
            tonic::Response<super::CreateProbeResponse>,
            tonic::Status,
        >;
        async fn approve_probe(
            &self,
            request: tonic::Request<super::ApproveProbeRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ApproveProbeResponse>,
            tonic::Status,
        >;
        async fn list_probes(
            &self,
            request: tonic::Request<super::ListProbesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListProbesResponse>,
            tonic::Status,
        >;
        async fn get_probe_sites(
            &self,
            request: tonic::Request<super::GetProbeSitesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetProbeSitesResponse>,
            tonic::Status,
        >;
        async fn remove_probe(
            &self,
            request: tonic::Request<super::RemoveProbeRequest>,
        ) -> std::result::Result<
            tonic::Response<super::RemoveProbeResponse>,
            tonic::Status,
        >;
        async fn list_agent_sessions(
            &self,
            request: tonic::Request<super::ListAgentSessionsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListAgentSessionsResponse>,
            tonic::Status,
        >;
        async fn get_agent_session(
            &self,
            request: tonic::Request<super::GetAgentSessionRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetAgentSessionResponse>,
            tonic::Status,
        >;
        async fn list_agent_traffic(
            &self,
            request: tonic::Request<super::ListAgentTrafficRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListAgentTrafficResponse>,
            tonic::Status,
        >;
        /// Server streaming response type for the WatchAgentTraffic method.
        type WatchAgentTrafficStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<
                    super::WatchAgentTrafficResponse,
                    tonic::Status,
                >,
            >
            + std::marker::Send
            + 'static;
        async fn watch_agent_traffic(
            &self,
            request: tonic::Request<super::WatchAgentTrafficRequest>,
        ) -> std::result::Result<
            tonic::Response<Self::WatchAgentTrafficStream>,
            tonic::Status,
        >;
        async fn get_agent_turn(
            &self,
            request: tonic::Request<super::GetAgentTurnRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetAgentTurnResponse>,
            tonic::Status,
        >;
        async fn get_agent_efficiency(
            &self,
            request: tonic::Request<super::GetAgentEfficiencyRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetAgentEfficiencyResponse>,
            tonic::Status,
        >;
    }
    #[derive(Debug)]
    pub struct DebugServiceServer<T> {
        inner: Arc<T>,
        accept_compression_encodings: EnabledCompressionEncodings,
        send_compression_encodings: EnabledCompressionEncodings,
        max_decoding_message_size: Option<usize>,
        max_encoding_message_size: Option<usize>,
    }
    impl<T> DebugServiceServer<T> {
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
    impl<T, B> tonic::codegen::Service<http::Request<B>> for DebugServiceServer<T>
    where
        T: DebugService,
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
                "/ahto.debug.v1.DebugService/ListTargets" => {
                    #[allow(non_camel_case_types)]
                    struct ListTargetsSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::ListTargetsRequest>
                    for ListTargetsSvc<T> {
                        type Response = super::ListTargetsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListTargetsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::list_targets(&inner, request).await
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
                        let method = ListTargetsSvc(inner);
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
                "/ahto.debug.v1.DebugService/GetNodeStats" => {
                    #[allow(non_camel_case_types)]
                    struct GetNodeStatsSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::GetNodeStatsRequest>
                    for GetNodeStatsSvc<T> {
                        type Response = super::GetNodeStatsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetNodeStatsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::get_node_stats(&inner, request).await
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
                        let method = GetNodeStatsSvc(inner);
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
                "/ahto.debug.v1.DebugService/FindTraces" => {
                    #[allow(non_camel_case_types)]
                    struct FindTracesSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::FindTracesRequest>
                    for FindTracesSvc<T> {
                        type Response = super::FindTracesResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::FindTracesRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::find_traces(&inner, request).await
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
                        let method = FindTracesSvc(inner);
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
                "/ahto.debug.v1.DebugService/GetTrace" => {
                    #[allow(non_camel_case_types)]
                    struct GetTraceSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::GetTraceRequest>
                    for GetTraceSvc<T> {
                        type Response = super::GetTraceResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetTraceRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::get_trace(&inner, request).await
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
                        let method = GetTraceSvc(inner);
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
                "/ahto.debug.v1.DebugService/ListLogs" => {
                    #[allow(non_camel_case_types)]
                    struct ListLogsSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::ListLogsRequest>
                    for ListLogsSvc<T> {
                        type Response = super::ListLogsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListLogsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::list_logs(&inner, request).await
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
                        let method = ListLogsSvc(inner);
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
                "/ahto.debug.v1.DebugService/ReportCrash" => {
                    #[allow(non_camel_case_types)]
                    struct ReportCrashSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::ReportCrashRequest>
                    for ReportCrashSvc<T> {
                        type Response = super::ReportCrashResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ReportCrashRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::report_crash(&inner, request).await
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
                        let method = ReportCrashSvc(inner);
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
                "/ahto.debug.v1.DebugService/ListCrashes" => {
                    #[allow(non_camel_case_types)]
                    struct ListCrashesSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::ListCrashesRequest>
                    for ListCrashesSvc<T> {
                        type Response = super::ListCrashesResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListCrashesRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::list_crashes(&inner, request).await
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
                        let method = ListCrashesSvc(inner);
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
                "/ahto.debug.v1.DebugService/GetCrash" => {
                    #[allow(non_camel_case_types)]
                    struct GetCrashSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::GetCrashRequest>
                    for GetCrashSvc<T> {
                        type Response = super::GetCrashResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetCrashRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::get_crash(&inner, request).await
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
                        let method = GetCrashSvc(inner);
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
                "/ahto.debug.v1.DebugService/CreateProbe" => {
                    #[allow(non_camel_case_types)]
                    struct CreateProbeSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::CreateProbeRequest>
                    for CreateProbeSvc<T> {
                        type Response = super::CreateProbeResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::CreateProbeRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::create_probe(&inner, request).await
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
                        let method = CreateProbeSvc(inner);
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
                "/ahto.debug.v1.DebugService/ApproveProbe" => {
                    #[allow(non_camel_case_types)]
                    struct ApproveProbeSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::ApproveProbeRequest>
                    for ApproveProbeSvc<T> {
                        type Response = super::ApproveProbeResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ApproveProbeRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::approve_probe(&inner, request).await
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
                        let method = ApproveProbeSvc(inner);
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
                "/ahto.debug.v1.DebugService/ListProbes" => {
                    #[allow(non_camel_case_types)]
                    struct ListProbesSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::ListProbesRequest>
                    for ListProbesSvc<T> {
                        type Response = super::ListProbesResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListProbesRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::list_probes(&inner, request).await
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
                        let method = ListProbesSvc(inner);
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
                "/ahto.debug.v1.DebugService/GetProbeSites" => {
                    #[allow(non_camel_case_types)]
                    struct GetProbeSitesSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::GetProbeSitesRequest>
                    for GetProbeSitesSvc<T> {
                        type Response = super::GetProbeSitesResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetProbeSitesRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::get_probe_sites(&inner, request).await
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
                        let method = GetProbeSitesSvc(inner);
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
                "/ahto.debug.v1.DebugService/RemoveProbe" => {
                    #[allow(non_camel_case_types)]
                    struct RemoveProbeSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::RemoveProbeRequest>
                    for RemoveProbeSvc<T> {
                        type Response = super::RemoveProbeResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::RemoveProbeRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::remove_probe(&inner, request).await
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
                        let method = RemoveProbeSvc(inner);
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
                "/ahto.debug.v1.DebugService/ListAgentSessions" => {
                    #[allow(non_camel_case_types)]
                    struct ListAgentSessionsSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::ListAgentSessionsRequest>
                    for ListAgentSessionsSvc<T> {
                        type Response = super::ListAgentSessionsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListAgentSessionsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::list_agent_sessions(&inner, request)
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
                        let method = ListAgentSessionsSvc(inner);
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
                "/ahto.debug.v1.DebugService/GetAgentSession" => {
                    #[allow(non_camel_case_types)]
                    struct GetAgentSessionSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::GetAgentSessionRequest>
                    for GetAgentSessionSvc<T> {
                        type Response = super::GetAgentSessionResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetAgentSessionRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::get_agent_session(&inner, request)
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
                        let method = GetAgentSessionSvc(inner);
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
                "/ahto.debug.v1.DebugService/ListAgentTraffic" => {
                    #[allow(non_camel_case_types)]
                    struct ListAgentTrafficSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::ListAgentTrafficRequest>
                    for ListAgentTrafficSvc<T> {
                        type Response = super::ListAgentTrafficResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListAgentTrafficRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::list_agent_traffic(&inner, request)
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
                        let method = ListAgentTrafficSvc(inner);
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
                "/ahto.debug.v1.DebugService/WatchAgentTraffic" => {
                    #[allow(non_camel_case_types)]
                    struct WatchAgentTrafficSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::ServerStreamingService<
                        super::WatchAgentTrafficRequest,
                    > for WatchAgentTrafficSvc<T> {
                        type Response = super::WatchAgentTrafficResponse;
                        type ResponseStream = T::WatchAgentTrafficStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::WatchAgentTrafficRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::watch_agent_traffic(&inner, request)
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
                        let method = WatchAgentTrafficSvc(inner);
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
                "/ahto.debug.v1.DebugService/GetAgentTurn" => {
                    #[allow(non_camel_case_types)]
                    struct GetAgentTurnSvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::GetAgentTurnRequest>
                    for GetAgentTurnSvc<T> {
                        type Response = super::GetAgentTurnResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetAgentTurnRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::get_agent_turn(&inner, request).await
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
                        let method = GetAgentTurnSvc(inner);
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
                "/ahto.debug.v1.DebugService/GetAgentEfficiency" => {
                    #[allow(non_camel_case_types)]
                    struct GetAgentEfficiencySvc<T: DebugService>(pub Arc<T>);
                    impl<
                        T: DebugService,
                    > tonic::server::UnaryService<super::GetAgentEfficiencyRequest>
                    for GetAgentEfficiencySvc<T> {
                        type Response = super::GetAgentEfficiencyResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetAgentEfficiencyRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as DebugService>::get_agent_efficiency(&inner, request)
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
                        let method = GetAgentEfficiencySvc(inner);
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
    impl<T> Clone for DebugServiceServer<T> {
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
    pub const SERVICE_NAME: &str = "ahto.debug.v1.DebugService";
    impl<T> tonic::server::NamedService for DebugServiceServer<T> {
        const NAME: &'static str = SERVICE_NAME;
    }
}
