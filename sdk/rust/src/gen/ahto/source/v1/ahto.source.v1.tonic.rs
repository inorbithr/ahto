// @generated
/// Generated client implementations.
pub mod source_service_client {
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
    pub struct SourceServiceClient<T> {
        inner: tonic::client::Grpc<T>,
    }
    impl SourceServiceClient<tonic::transport::Channel> {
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
    impl<T> SourceServiceClient<T>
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
        ) -> SourceServiceClient<InterceptedService<T, F>>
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
            SourceServiceClient::new(InterceptedService::new(inner, interceptor))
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
        pub async fn list_repositories(
            &mut self,
            request: impl tonic::IntoRequest<super::ListRepositoriesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListRepositoriesResponse>,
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
                "/ahto.source.v1.SourceService/ListRepositories",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "ListRepositories"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_refs(
            &mut self,
            request: impl tonic::IntoRequest<super::ListRefsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListRefsResponse>,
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
                "/ahto.source.v1.SourceService/ListRefs",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "ListRefs"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn resolve(
            &mut self,
            request: impl tonic::IntoRequest<super::ResolveRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ResolveResponse>,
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
                "/ahto.source.v1.SourceService/Resolve",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "Resolve"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_tree(
            &mut self,
            request: impl tonic::IntoRequest<super::GetTreeRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetTreeResponse>,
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
                "/ahto.source.v1.SourceService/GetTree",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetTree"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_file(
            &mut self,
            request: impl tonic::IntoRequest<super::GetFileRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetFileResponse>,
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
                "/ahto.source.v1.SourceService/GetFile",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetFile"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_syntax(
            &mut self,
            request: impl tonic::IntoRequest<super::GetSyntaxRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetSyntaxResponse>,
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
                "/ahto.source.v1.SourceService/GetSyntax",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetSyntax"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_history(
            &mut self,
            request: impl tonic::IntoRequest<super::ListHistoryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListHistoryResponse>,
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
                "/ahto.source.v1.SourceService/ListHistory",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "ListHistory"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_commit(
            &mut self,
            request: impl tonic::IntoRequest<super::GetCommitRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetCommitResponse>,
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
                "/ahto.source.v1.SourceService/GetCommit",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetCommit"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_review(
            &mut self,
            request: impl tonic::IntoRequest<super::GetReviewRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetReviewResponse>,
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
                "/ahto.source.v1.SourceService/GetReview",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetReview"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn find_files(
            &mut self,
            request: impl tonic::IntoRequest<super::FindFilesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::FindFilesResponse>,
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
                "/ahto.source.v1.SourceService/FindFiles",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "FindFiles"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_activity(
            &mut self,
            request: impl tonic::IntoRequest<super::GetActivityRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetActivityResponse>,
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
                "/ahto.source.v1.SourceService/GetActivity",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetActivity"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_file_stats(
            &mut self,
            request: impl tonic::IntoRequest<super::ListFileStatsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListFileStatsResponse>,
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
                "/ahto.source.v1.SourceService/ListFileStats",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "ListFileStats"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_file_summary(
            &mut self,
            request: impl tonic::IntoRequest<super::GetFileSummaryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetFileSummaryResponse>,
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
                "/ahto.source.v1.SourceService/GetFileSummary",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "GetFileSummary"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_authors(
            &mut self,
            request: impl tonic::IntoRequest<super::ListAuthorsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListAuthorsResponse>,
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
                "/ahto.source.v1.SourceService/ListAuthors",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "ListAuthors"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_upkeep(
            &mut self,
            request: impl tonic::IntoRequest<super::GetUpkeepRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetUpkeepResponse>,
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
                "/ahto.source.v1.SourceService/GetUpkeep",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetUpkeep"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn search(
            &mut self,
            request: impl tonic::IntoRequest<super::SearchRequest>,
        ) -> std::result::Result<tonic::Response<super::SearchResponse>, tonic::Status> {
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
                "/ahto.source.v1.SourceService/Search",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "Search"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn run_query(
            &mut self,
            request: impl tonic::IntoRequest<super::RunQueryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::RunQueryResponse>,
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
                "/ahto.source.v1.SourceService/RunQuery",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "RunQuery"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_schema(
            &mut self,
            request: impl tonic::IntoRequest<super::GetSchemaRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetSchemaResponse>,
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
                "/ahto.source.v1.SourceService/GetSchema",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetSchema"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn get_blame(
            &mut self,
            request: impl tonic::IntoRequest<super::GetBlameRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetBlameResponse>,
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
                "/ahto.source.v1.SourceService/GetBlame",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetBlame"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn watch_snapshots(
            &mut self,
            request: impl tonic::IntoRequest<super::WatchSnapshotsRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::WatchSnapshotsResponse>>,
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
                "/ahto.source.v1.SourceService/WatchSnapshots",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "WatchSnapshots"),
                );
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn get_pulls(
            &mut self,
            request: impl tonic::IntoRequest<super::GetPullsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetPullsResponse>,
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
                "/ahto.source.v1.SourceService/GetPulls",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetPulls"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn watch_pulls(
            &mut self,
            request: impl tonic::IntoRequest<super::WatchPullsRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::WatchPullsResponse>>,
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
                "/ahto.source.v1.SourceService/WatchPulls",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "WatchPulls"));
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn stream_file_stats(
            &mut self,
            request: impl tonic::IntoRequest<super::StreamFileStatsRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::StreamFileStatsResponse>>,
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
                "/ahto.source.v1.SourceService/StreamFileStats",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "StreamFileStats"),
                );
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn stream_history(
            &mut self,
            request: impl tonic::IntoRequest<super::StreamHistoryRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::StreamHistoryResponse>>,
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
                "/ahto.source.v1.SourceService/StreamHistory",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "StreamHistory"),
                );
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn stream_time_lapse(
            &mut self,
            request: impl tonic::IntoRequest<super::StreamTimeLapseRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::StreamTimeLapseResponse>>,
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
                "/ahto.source.v1.SourceService/StreamTimeLapse",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "StreamTimeLapse"),
                );
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn stream_activity(
            &mut self,
            request: impl tonic::IntoRequest<super::StreamActivityRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::StreamActivityResponse>>,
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
                "/ahto.source.v1.SourceService/StreamActivity",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "StreamActivity"),
                );
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn stream_upkeep(
            &mut self,
            request: impl tonic::IntoRequest<super::StreamUpkeepRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::StreamUpkeepResponse>>,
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
                "/ahto.source.v1.SourceService/StreamUpkeep",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "StreamUpkeep"));
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn stream_query(
            &mut self,
            request: impl tonic::IntoRequest<super::StreamQueryRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::StreamQueryResponse>>,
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
                "/ahto.source.v1.SourceService/StreamQuery",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "StreamQuery"));
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn add_repository(
            &mut self,
            request: impl tonic::IntoRequest<super::AddRepositoryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::AddRepositoryResponse>,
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
                "/ahto.source.v1.SourceService/AddRepository",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "AddRepository"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_folders(
            &mut self,
            request: impl tonic::IntoRequest<super::ListFoldersRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListFoldersResponse>,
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
                "/ahto.source.v1.SourceService/ListFolders",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "ListFolders"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn sync_repository(
            &mut self,
            request: impl tonic::IntoRequest<super::SyncRepositoryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::SyncRepositoryResponse>,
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
                "/ahto.source.v1.SourceService/SyncRepository",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "SyncRepository"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn remove_repository(
            &mut self,
            request: impl tonic::IntoRequest<super::RemoveRepositoryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::RemoveRepositoryResponse>,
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
                "/ahto.source.v1.SourceService/RemoveRepository",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "RemoveRepository"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn set_sync_schedule(
            &mut self,
            request: impl tonic::IntoRequest<super::SetSyncScheduleRequest>,
        ) -> std::result::Result<
            tonic::Response<super::SetSyncScheduleResponse>,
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
                "/ahto.source.v1.SourceService/SetSyncSchedule",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "SetSyncSchedule"),
                );
            self.inner.unary(req, path, codec).await
        }
        pub async fn watch_sync_jobs(
            &mut self,
            request: impl tonic::IntoRequest<super::WatchSyncJobsRequest>,
        ) -> std::result::Result<
            tonic::Response<tonic::codec::Streaming<super::WatchSyncJobsResponse>>,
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
                "/ahto.source.v1.SourceService/WatchSyncJobs",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(
                    GrpcMethod::new("ahto.source.v1.SourceService", "WatchSyncJobs"),
                );
            self.inner.server_streaming(req, path, codec).await
        }
        pub async fn get_sync_job(
            &mut self,
            request: impl tonic::IntoRequest<super::GetSyncJobRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetSyncJobResponse>,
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
                "/ahto.source.v1.SourceService/GetSyncJob",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "GetSyncJob"));
            self.inner.unary(req, path, codec).await
        }
        pub async fn list_sync_jobs(
            &mut self,
            request: impl tonic::IntoRequest<super::ListSyncJobsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListSyncJobsResponse>,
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
                "/ahto.source.v1.SourceService/ListSyncJobs",
            );
            let mut req = request.into_request();
            req.extensions_mut()
                .insert(GrpcMethod::new("ahto.source.v1.SourceService", "ListSyncJobs"));
            self.inner.unary(req, path, codec).await
        }
    }
}
/// Generated server implementations.
pub mod source_service_server {
    #![allow(
        unused_variables,
        dead_code,
        missing_docs,
        clippy::wildcard_imports,
        clippy::let_unit_value,
    )]
    use tonic::codegen::*;
    /// Generated trait containing gRPC methods that should be implemented for use with SourceServiceServer.
    #[async_trait]
    pub trait SourceService: std::marker::Send + std::marker::Sync + 'static {
        async fn list_repositories(
            &self,
            request: tonic::Request<super::ListRepositoriesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListRepositoriesResponse>,
            tonic::Status,
        >;
        async fn list_refs(
            &self,
            request: tonic::Request<super::ListRefsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListRefsResponse>,
            tonic::Status,
        >;
        async fn resolve(
            &self,
            request: tonic::Request<super::ResolveRequest>,
        ) -> std::result::Result<tonic::Response<super::ResolveResponse>, tonic::Status>;
        async fn get_tree(
            &self,
            request: tonic::Request<super::GetTreeRequest>,
        ) -> std::result::Result<tonic::Response<super::GetTreeResponse>, tonic::Status>;
        async fn get_file(
            &self,
            request: tonic::Request<super::GetFileRequest>,
        ) -> std::result::Result<tonic::Response<super::GetFileResponse>, tonic::Status>;
        async fn get_syntax(
            &self,
            request: tonic::Request<super::GetSyntaxRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetSyntaxResponse>,
            tonic::Status,
        >;
        async fn list_history(
            &self,
            request: tonic::Request<super::ListHistoryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListHistoryResponse>,
            tonic::Status,
        >;
        async fn get_commit(
            &self,
            request: tonic::Request<super::GetCommitRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetCommitResponse>,
            tonic::Status,
        >;
        async fn get_review(
            &self,
            request: tonic::Request<super::GetReviewRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetReviewResponse>,
            tonic::Status,
        >;
        async fn find_files(
            &self,
            request: tonic::Request<super::FindFilesRequest>,
        ) -> std::result::Result<
            tonic::Response<super::FindFilesResponse>,
            tonic::Status,
        >;
        async fn get_activity(
            &self,
            request: tonic::Request<super::GetActivityRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetActivityResponse>,
            tonic::Status,
        >;
        async fn list_file_stats(
            &self,
            request: tonic::Request<super::ListFileStatsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListFileStatsResponse>,
            tonic::Status,
        >;
        async fn get_file_summary(
            &self,
            request: tonic::Request<super::GetFileSummaryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetFileSummaryResponse>,
            tonic::Status,
        >;
        async fn list_authors(
            &self,
            request: tonic::Request<super::ListAuthorsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListAuthorsResponse>,
            tonic::Status,
        >;
        async fn get_upkeep(
            &self,
            request: tonic::Request<super::GetUpkeepRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetUpkeepResponse>,
            tonic::Status,
        >;
        async fn search(
            &self,
            request: tonic::Request<super::SearchRequest>,
        ) -> std::result::Result<tonic::Response<super::SearchResponse>, tonic::Status>;
        async fn run_query(
            &self,
            request: tonic::Request<super::RunQueryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::RunQueryResponse>,
            tonic::Status,
        >;
        async fn get_schema(
            &self,
            request: tonic::Request<super::GetSchemaRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetSchemaResponse>,
            tonic::Status,
        >;
        async fn get_blame(
            &self,
            request: tonic::Request<super::GetBlameRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetBlameResponse>,
            tonic::Status,
        >;
        /// Server streaming response type for the WatchSnapshots method.
        type WatchSnapshotsStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::WatchSnapshotsResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn watch_snapshots(
            &self,
            request: tonic::Request<super::WatchSnapshotsRequest>,
        ) -> std::result::Result<
            tonic::Response<Self::WatchSnapshotsStream>,
            tonic::Status,
        >;
        async fn get_pulls(
            &self,
            request: tonic::Request<super::GetPullsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetPullsResponse>,
            tonic::Status,
        >;
        /// Server streaming response type for the WatchPulls method.
        type WatchPullsStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::WatchPullsResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn watch_pulls(
            &self,
            request: tonic::Request<super::WatchPullsRequest>,
        ) -> std::result::Result<tonic::Response<Self::WatchPullsStream>, tonic::Status>;
        /// Server streaming response type for the StreamFileStats method.
        type StreamFileStatsStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::StreamFileStatsResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn stream_file_stats(
            &self,
            request: tonic::Request<super::StreamFileStatsRequest>,
        ) -> std::result::Result<
            tonic::Response<Self::StreamFileStatsStream>,
            tonic::Status,
        >;
        /// Server streaming response type for the StreamHistory method.
        type StreamHistoryStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::StreamHistoryResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn stream_history(
            &self,
            request: tonic::Request<super::StreamHistoryRequest>,
        ) -> std::result::Result<
            tonic::Response<Self::StreamHistoryStream>,
            tonic::Status,
        >;
        /// Server streaming response type for the StreamTimeLapse method.
        type StreamTimeLapseStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::StreamTimeLapseResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn stream_time_lapse(
            &self,
            request: tonic::Request<super::StreamTimeLapseRequest>,
        ) -> std::result::Result<
            tonic::Response<Self::StreamTimeLapseStream>,
            tonic::Status,
        >;
        /// Server streaming response type for the StreamActivity method.
        type StreamActivityStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::StreamActivityResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn stream_activity(
            &self,
            request: tonic::Request<super::StreamActivityRequest>,
        ) -> std::result::Result<
            tonic::Response<Self::StreamActivityStream>,
            tonic::Status,
        >;
        /// Server streaming response type for the StreamUpkeep method.
        type StreamUpkeepStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::StreamUpkeepResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn stream_upkeep(
            &self,
            request: tonic::Request<super::StreamUpkeepRequest>,
        ) -> std::result::Result<
            tonic::Response<Self::StreamUpkeepStream>,
            tonic::Status,
        >;
        /// Server streaming response type for the StreamQuery method.
        type StreamQueryStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::StreamQueryResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn stream_query(
            &self,
            request: tonic::Request<super::StreamQueryRequest>,
        ) -> std::result::Result<
            tonic::Response<Self::StreamQueryStream>,
            tonic::Status,
        >;
        async fn add_repository(
            &self,
            request: tonic::Request<super::AddRepositoryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::AddRepositoryResponse>,
            tonic::Status,
        >;
        async fn list_folders(
            &self,
            request: tonic::Request<super::ListFoldersRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListFoldersResponse>,
            tonic::Status,
        >;
        async fn sync_repository(
            &self,
            request: tonic::Request<super::SyncRepositoryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::SyncRepositoryResponse>,
            tonic::Status,
        >;
        async fn remove_repository(
            &self,
            request: tonic::Request<super::RemoveRepositoryRequest>,
        ) -> std::result::Result<
            tonic::Response<super::RemoveRepositoryResponse>,
            tonic::Status,
        >;
        async fn set_sync_schedule(
            &self,
            request: tonic::Request<super::SetSyncScheduleRequest>,
        ) -> std::result::Result<
            tonic::Response<super::SetSyncScheduleResponse>,
            tonic::Status,
        >;
        /// Server streaming response type for the WatchSyncJobs method.
        type WatchSyncJobsStream: tonic::codegen::tokio_stream::Stream<
                Item = std::result::Result<super::WatchSyncJobsResponse, tonic::Status>,
            >
            + std::marker::Send
            + 'static;
        async fn watch_sync_jobs(
            &self,
            request: tonic::Request<super::WatchSyncJobsRequest>,
        ) -> std::result::Result<
            tonic::Response<Self::WatchSyncJobsStream>,
            tonic::Status,
        >;
        async fn get_sync_job(
            &self,
            request: tonic::Request<super::GetSyncJobRequest>,
        ) -> std::result::Result<
            tonic::Response<super::GetSyncJobResponse>,
            tonic::Status,
        >;
        async fn list_sync_jobs(
            &self,
            request: tonic::Request<super::ListSyncJobsRequest>,
        ) -> std::result::Result<
            tonic::Response<super::ListSyncJobsResponse>,
            tonic::Status,
        >;
    }
    #[derive(Debug)]
    pub struct SourceServiceServer<T> {
        inner: Arc<T>,
        accept_compression_encodings: EnabledCompressionEncodings,
        send_compression_encodings: EnabledCompressionEncodings,
        max_decoding_message_size: Option<usize>,
        max_encoding_message_size: Option<usize>,
    }
    impl<T> SourceServiceServer<T> {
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
    impl<T, B> tonic::codegen::Service<http::Request<B>> for SourceServiceServer<T>
    where
        T: SourceService,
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
                "/ahto.source.v1.SourceService/ListRepositories" => {
                    #[allow(non_camel_case_types)]
                    struct ListRepositoriesSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::ListRepositoriesRequest>
                    for ListRepositoriesSvc<T> {
                        type Response = super::ListRepositoriesResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListRepositoriesRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::list_repositories(&inner, request)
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
                        let method = ListRepositoriesSvc(inner);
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
                "/ahto.source.v1.SourceService/ListRefs" => {
                    #[allow(non_camel_case_types)]
                    struct ListRefsSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::ListRefsRequest>
                    for ListRefsSvc<T> {
                        type Response = super::ListRefsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListRefsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::list_refs(&inner, request).await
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
                        let method = ListRefsSvc(inner);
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
                "/ahto.source.v1.SourceService/Resolve" => {
                    #[allow(non_camel_case_types)]
                    struct ResolveSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::ResolveRequest>
                    for ResolveSvc<T> {
                        type Response = super::ResolveResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ResolveRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::resolve(&inner, request).await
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
                        let method = ResolveSvc(inner);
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
                "/ahto.source.v1.SourceService/GetTree" => {
                    #[allow(non_camel_case_types)]
                    struct GetTreeSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetTreeRequest>
                    for GetTreeSvc<T> {
                        type Response = super::GetTreeResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetTreeRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_tree(&inner, request).await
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
                        let method = GetTreeSvc(inner);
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
                "/ahto.source.v1.SourceService/GetFile" => {
                    #[allow(non_camel_case_types)]
                    struct GetFileSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetFileRequest>
                    for GetFileSvc<T> {
                        type Response = super::GetFileResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetFileRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_file(&inner, request).await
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
                        let method = GetFileSvc(inner);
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
                "/ahto.source.v1.SourceService/GetSyntax" => {
                    #[allow(non_camel_case_types)]
                    struct GetSyntaxSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetSyntaxRequest>
                    for GetSyntaxSvc<T> {
                        type Response = super::GetSyntaxResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetSyntaxRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_syntax(&inner, request).await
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
                        let method = GetSyntaxSvc(inner);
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
                "/ahto.source.v1.SourceService/ListHistory" => {
                    #[allow(non_camel_case_types)]
                    struct ListHistorySvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::ListHistoryRequest>
                    for ListHistorySvc<T> {
                        type Response = super::ListHistoryResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListHistoryRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::list_history(&inner, request).await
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
                        let method = ListHistorySvc(inner);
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
                "/ahto.source.v1.SourceService/GetCommit" => {
                    #[allow(non_camel_case_types)]
                    struct GetCommitSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetCommitRequest>
                    for GetCommitSvc<T> {
                        type Response = super::GetCommitResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetCommitRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_commit(&inner, request).await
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
                        let method = GetCommitSvc(inner);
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
                "/ahto.source.v1.SourceService/GetReview" => {
                    #[allow(non_camel_case_types)]
                    struct GetReviewSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetReviewRequest>
                    for GetReviewSvc<T> {
                        type Response = super::GetReviewResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetReviewRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_review(&inner, request).await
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
                        let method = GetReviewSvc(inner);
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
                "/ahto.source.v1.SourceService/FindFiles" => {
                    #[allow(non_camel_case_types)]
                    struct FindFilesSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::FindFilesRequest>
                    for FindFilesSvc<T> {
                        type Response = super::FindFilesResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::FindFilesRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::find_files(&inner, request).await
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
                        let method = FindFilesSvc(inner);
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
                "/ahto.source.v1.SourceService/GetActivity" => {
                    #[allow(non_camel_case_types)]
                    struct GetActivitySvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetActivityRequest>
                    for GetActivitySvc<T> {
                        type Response = super::GetActivityResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetActivityRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_activity(&inner, request).await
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
                        let method = GetActivitySvc(inner);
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
                "/ahto.source.v1.SourceService/ListFileStats" => {
                    #[allow(non_camel_case_types)]
                    struct ListFileStatsSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::ListFileStatsRequest>
                    for ListFileStatsSvc<T> {
                        type Response = super::ListFileStatsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListFileStatsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::list_file_stats(&inner, request).await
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
                        let method = ListFileStatsSvc(inner);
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
                "/ahto.source.v1.SourceService/GetFileSummary" => {
                    #[allow(non_camel_case_types)]
                    struct GetFileSummarySvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetFileSummaryRequest>
                    for GetFileSummarySvc<T> {
                        type Response = super::GetFileSummaryResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetFileSummaryRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_file_summary(&inner, request)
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
                        let method = GetFileSummarySvc(inner);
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
                "/ahto.source.v1.SourceService/ListAuthors" => {
                    #[allow(non_camel_case_types)]
                    struct ListAuthorsSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::ListAuthorsRequest>
                    for ListAuthorsSvc<T> {
                        type Response = super::ListAuthorsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListAuthorsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::list_authors(&inner, request).await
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
                        let method = ListAuthorsSvc(inner);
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
                "/ahto.source.v1.SourceService/GetUpkeep" => {
                    #[allow(non_camel_case_types)]
                    struct GetUpkeepSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetUpkeepRequest>
                    for GetUpkeepSvc<T> {
                        type Response = super::GetUpkeepResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetUpkeepRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_upkeep(&inner, request).await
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
                        let method = GetUpkeepSvc(inner);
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
                "/ahto.source.v1.SourceService/Search" => {
                    #[allow(non_camel_case_types)]
                    struct SearchSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::SearchRequest>
                    for SearchSvc<T> {
                        type Response = super::SearchResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::SearchRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::search(&inner, request).await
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
                        let method = SearchSvc(inner);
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
                "/ahto.source.v1.SourceService/RunQuery" => {
                    #[allow(non_camel_case_types)]
                    struct RunQuerySvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::RunQueryRequest>
                    for RunQuerySvc<T> {
                        type Response = super::RunQueryResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::RunQueryRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::run_query(&inner, request).await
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
                        let method = RunQuerySvc(inner);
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
                "/ahto.source.v1.SourceService/GetSchema" => {
                    #[allow(non_camel_case_types)]
                    struct GetSchemaSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetSchemaRequest>
                    for GetSchemaSvc<T> {
                        type Response = super::GetSchemaResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetSchemaRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_schema(&inner, request).await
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
                        let method = GetSchemaSvc(inner);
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
                "/ahto.source.v1.SourceService/GetBlame" => {
                    #[allow(non_camel_case_types)]
                    struct GetBlameSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetBlameRequest>
                    for GetBlameSvc<T> {
                        type Response = super::GetBlameResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetBlameRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_blame(&inner, request).await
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
                        let method = GetBlameSvc(inner);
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
                "/ahto.source.v1.SourceService/WatchSnapshots" => {
                    #[allow(non_camel_case_types)]
                    struct WatchSnapshotsSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::ServerStreamingService<super::WatchSnapshotsRequest>
                    for WatchSnapshotsSvc<T> {
                        type Response = super::WatchSnapshotsResponse;
                        type ResponseStream = T::WatchSnapshotsStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::WatchSnapshotsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::watch_snapshots(&inner, request).await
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
                        let method = WatchSnapshotsSvc(inner);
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
                "/ahto.source.v1.SourceService/GetPulls" => {
                    #[allow(non_camel_case_types)]
                    struct GetPullsSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetPullsRequest>
                    for GetPullsSvc<T> {
                        type Response = super::GetPullsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetPullsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_pulls(&inner, request).await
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
                        let method = GetPullsSvc(inner);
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
                "/ahto.source.v1.SourceService/WatchPulls" => {
                    #[allow(non_camel_case_types)]
                    struct WatchPullsSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::ServerStreamingService<super::WatchPullsRequest>
                    for WatchPullsSvc<T> {
                        type Response = super::WatchPullsResponse;
                        type ResponseStream = T::WatchPullsStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::WatchPullsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::watch_pulls(&inner, request).await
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
                        let method = WatchPullsSvc(inner);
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
                "/ahto.source.v1.SourceService/StreamFileStats" => {
                    #[allow(non_camel_case_types)]
                    struct StreamFileStatsSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::ServerStreamingService<
                        super::StreamFileStatsRequest,
                    > for StreamFileStatsSvc<T> {
                        type Response = super::StreamFileStatsResponse;
                        type ResponseStream = T::StreamFileStatsStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::StreamFileStatsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::stream_file_stats(&inner, request)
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
                        let method = StreamFileStatsSvc(inner);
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
                "/ahto.source.v1.SourceService/StreamHistory" => {
                    #[allow(non_camel_case_types)]
                    struct StreamHistorySvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::ServerStreamingService<super::StreamHistoryRequest>
                    for StreamHistorySvc<T> {
                        type Response = super::StreamHistoryResponse;
                        type ResponseStream = T::StreamHistoryStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::StreamHistoryRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::stream_history(&inner, request).await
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
                        let method = StreamHistorySvc(inner);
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
                "/ahto.source.v1.SourceService/StreamTimeLapse" => {
                    #[allow(non_camel_case_types)]
                    struct StreamTimeLapseSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::ServerStreamingService<
                        super::StreamTimeLapseRequest,
                    > for StreamTimeLapseSvc<T> {
                        type Response = super::StreamTimeLapseResponse;
                        type ResponseStream = T::StreamTimeLapseStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::StreamTimeLapseRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::stream_time_lapse(&inner, request)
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
                        let method = StreamTimeLapseSvc(inner);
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
                "/ahto.source.v1.SourceService/StreamActivity" => {
                    #[allow(non_camel_case_types)]
                    struct StreamActivitySvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::ServerStreamingService<super::StreamActivityRequest>
                    for StreamActivitySvc<T> {
                        type Response = super::StreamActivityResponse;
                        type ResponseStream = T::StreamActivityStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::StreamActivityRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::stream_activity(&inner, request).await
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
                        let method = StreamActivitySvc(inner);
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
                "/ahto.source.v1.SourceService/StreamUpkeep" => {
                    #[allow(non_camel_case_types)]
                    struct StreamUpkeepSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::ServerStreamingService<super::StreamUpkeepRequest>
                    for StreamUpkeepSvc<T> {
                        type Response = super::StreamUpkeepResponse;
                        type ResponseStream = T::StreamUpkeepStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::StreamUpkeepRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::stream_upkeep(&inner, request).await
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
                        let method = StreamUpkeepSvc(inner);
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
                "/ahto.source.v1.SourceService/StreamQuery" => {
                    #[allow(non_camel_case_types)]
                    struct StreamQuerySvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::ServerStreamingService<super::StreamQueryRequest>
                    for StreamQuerySvc<T> {
                        type Response = super::StreamQueryResponse;
                        type ResponseStream = T::StreamQueryStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::StreamQueryRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::stream_query(&inner, request).await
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
                        let method = StreamQuerySvc(inner);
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
                "/ahto.source.v1.SourceService/AddRepository" => {
                    #[allow(non_camel_case_types)]
                    struct AddRepositorySvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::AddRepositoryRequest>
                    for AddRepositorySvc<T> {
                        type Response = super::AddRepositoryResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::AddRepositoryRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::add_repository(&inner, request).await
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
                        let method = AddRepositorySvc(inner);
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
                "/ahto.source.v1.SourceService/ListFolders" => {
                    #[allow(non_camel_case_types)]
                    struct ListFoldersSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::ListFoldersRequest>
                    for ListFoldersSvc<T> {
                        type Response = super::ListFoldersResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListFoldersRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::list_folders(&inner, request).await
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
                        let method = ListFoldersSvc(inner);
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
                "/ahto.source.v1.SourceService/SyncRepository" => {
                    #[allow(non_camel_case_types)]
                    struct SyncRepositorySvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::SyncRepositoryRequest>
                    for SyncRepositorySvc<T> {
                        type Response = super::SyncRepositoryResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::SyncRepositoryRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::sync_repository(&inner, request).await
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
                        let method = SyncRepositorySvc(inner);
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
                "/ahto.source.v1.SourceService/RemoveRepository" => {
                    #[allow(non_camel_case_types)]
                    struct RemoveRepositorySvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::RemoveRepositoryRequest>
                    for RemoveRepositorySvc<T> {
                        type Response = super::RemoveRepositoryResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::RemoveRepositoryRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::remove_repository(&inner, request)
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
                        let method = RemoveRepositorySvc(inner);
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
                "/ahto.source.v1.SourceService/SetSyncSchedule" => {
                    #[allow(non_camel_case_types)]
                    struct SetSyncScheduleSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::SetSyncScheduleRequest>
                    for SetSyncScheduleSvc<T> {
                        type Response = super::SetSyncScheduleResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::SetSyncScheduleRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::set_sync_schedule(&inner, request)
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
                        let method = SetSyncScheduleSvc(inner);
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
                "/ahto.source.v1.SourceService/WatchSyncJobs" => {
                    #[allow(non_camel_case_types)]
                    struct WatchSyncJobsSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::ServerStreamingService<super::WatchSyncJobsRequest>
                    for WatchSyncJobsSvc<T> {
                        type Response = super::WatchSyncJobsResponse;
                        type ResponseStream = T::WatchSyncJobsStream;
                        type Future = BoxFuture<
                            tonic::Response<Self::ResponseStream>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::WatchSyncJobsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::watch_sync_jobs(&inner, request).await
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
                        let method = WatchSyncJobsSvc(inner);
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
                "/ahto.source.v1.SourceService/GetSyncJob" => {
                    #[allow(non_camel_case_types)]
                    struct GetSyncJobSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::GetSyncJobRequest>
                    for GetSyncJobSvc<T> {
                        type Response = super::GetSyncJobResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::GetSyncJobRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::get_sync_job(&inner, request).await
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
                        let method = GetSyncJobSvc(inner);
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
                "/ahto.source.v1.SourceService/ListSyncJobs" => {
                    #[allow(non_camel_case_types)]
                    struct ListSyncJobsSvc<T: SourceService>(pub Arc<T>);
                    impl<
                        T: SourceService,
                    > tonic::server::UnaryService<super::ListSyncJobsRequest>
                    for ListSyncJobsSvc<T> {
                        type Response = super::ListSyncJobsResponse;
                        type Future = BoxFuture<
                            tonic::Response<Self::Response>,
                            tonic::Status,
                        >;
                        fn call(
                            &mut self,
                            request: tonic::Request<super::ListSyncJobsRequest>,
                        ) -> Self::Future {
                            let inner = Arc::clone(&self.0);
                            let fut = async move {
                                <T as SourceService>::list_sync_jobs(&inner, request).await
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
                        let method = ListSyncJobsSvc(inner);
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
    impl<T> Clone for SourceServiceServer<T> {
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
    pub const SERVICE_NAME: &str = "ahto.source.v1.SourceService";
    impl<T> tonic::server::NamedService for SourceServiceServer<T> {
        const NAME: &'static str = SERVICE_NAME;
    }
}
