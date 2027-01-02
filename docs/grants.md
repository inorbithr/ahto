# Grants per rpc

Generated from the `(ahto.options.v1.needs)` option of every rpc by `mise run proto`; do not edit.
Design: [RFC 0047](../atlas/rfc/0047-grants-between-member-and-admin.md). With identity on, a call
passes when the caller holds the grant the rpc needs, or `network.admin`, which holds every grant.
`public` needs no session, `session` any signed-in person (the rpc checks it is their own), and `read`
is the `read` grant. An rpc whose grant is not served yet is open to `network.admin` only.

| Rpc | Needs | Kind |
|---|---|---|
| `ahto.agent.v1.AgentService.Ask` | runs.dispatch | write |
| `ahto.agent.v1.AgentService.CancelDispatch` | network.admin | write |
| `ahto.agent.v1.AgentService.CancelRun` | runs.dispatch | write |
| `ahto.agent.v1.AgentService.Dispatch` | network.admin | write, stream |
| `ahto.agent.v1.AgentService.GetRun` | runs.dispatch | read |
| `ahto.agent.v1.AgentService.ListAgents` | runs.dispatch | read |
| `ahto.agent.v1.AgentService.ListRunEvents` | runs.dispatch | read |
| `ahto.agent.v1.AgentService.ListRuns` | runs.dispatch | read |
| `ahto.agent.v1.AgentService.Run` | runs.dispatch | write, stream |
| `ahto.agent.v1.AgentService.TestMCPServer` | network.admin | write |
| `ahto.agent.v1.AgentService.WatchRun` | runs.dispatch | read, stream |
| `ahto.artifact.v1.ArtifactService.AddComment` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.AddVersion` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.ApproveVersion` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.CosignVersion` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.CreateArtifact` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.GetArtifact` | read | read |
| `ahto.artifact.v1.ArtifactService.GetBlob` | read | read |
| `ahto.artifact.v1.ArtifactService.ListArtifactOps` | read | read |
| `ahto.artifact.v1.ArtifactService.ListArtifacts` | read | read |
| `ahto.artifact.v1.ArtifactService.ListComments` | read | read |
| `ahto.artifact.v1.ArtifactService.ListVersions` | read | read |
| `ahto.artifact.v1.ArtifactService.PutBlob` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.RemoveArtifact` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.ResolveComment` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.RetitleArtifact` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.SetArtifactPrivate` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.SetArtifactRole` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.SetMigrateFloor` | tasks.write | write |
| `ahto.artifact.v1.ArtifactService.WatchArtifacts` | read | read, stream |
| `ahto.base.v1.BaseService.CheckUpdate` | read | read |
| `ahto.base.v1.BaseService.GetInfo` | read | read |
| `ahto.base.v1.BaseService.GetSandbox` | read | read |
| `ahto.base.v1.BaseService.ListServices` | read | read |
| `ahto.base.v1.BaseService.Ping` | read | read |
| `ahto.base.v1.BaseService.Watch` | read | read, stream |
| `ahto.base.v1.BaseService.WatchStatus` | read | read, stream |
| `ahto.debug.v1.DebugService.ApproveProbe` | network.admin | write |
| `ahto.debug.v1.DebugService.CreateProbe` | network.admin | write |
| `ahto.debug.v1.DebugService.FindTraces` | read | read |
| `ahto.debug.v1.DebugService.GetAgentEfficiency` | network.admin | read |
| `ahto.debug.v1.DebugService.GetAgentSession` | network.admin | read |
| `ahto.debug.v1.DebugService.GetAgentTurn` | network.admin | read |
| `ahto.debug.v1.DebugService.GetCrash` | read | read |
| `ahto.debug.v1.DebugService.GetNodeStats` | network.admin | read |
| `ahto.debug.v1.DebugService.GetProbeSites` | read | read |
| `ahto.debug.v1.DebugService.GetTrace` | read | read |
| `ahto.debug.v1.DebugService.ListAgentSessions` | network.admin | read |
| `ahto.debug.v1.DebugService.ListAgentTraffic` | network.admin | read |
| `ahto.debug.v1.DebugService.ListCrashes` | read | read |
| `ahto.debug.v1.DebugService.ListLogs` | read | read |
| `ahto.debug.v1.DebugService.ListProbes` | read | read |
| `ahto.debug.v1.DebugService.ListTargets` | read | read |
| `ahto.debug.v1.DebugService.RemoveProbe` | network.admin | write |
| `ahto.debug.v1.DebugService.ReportCrash` | network.admin | write |
| `ahto.debug.v1.DebugService.WatchAgentTraffic` | network.admin | read, stream |
| `ahto.decide.v1.DecideService.Decide` | network.admin | write |
| `ahto.decide.v1.DecideService.RecordOutcome` | network.admin | write |
| `ahto.deps.v1.DepsService.ListOutdated` | read | read |
| `ahto.deps.v1.DepsService.SyncVersions` | source.write | write |
| `ahto.function.v1.FunctionService.Add` | source.write | write |
| `ahto.function.v1.FunctionService.Call` | runs.dispatch | write |
| `ahto.function.v1.FunctionService.Get` | read | read |
| `ahto.function.v1.FunctionService.GetRun` | read | read |
| `ahto.function.v1.FunctionService.List` | read | read |
| `ahto.function.v1.FunctionService.ListRuns` | read | read |
| `ahto.function.v1.FunctionService.Remove` | network.admin | write |
| `ahto.function.v1.FunctionService.Test` | read | read |
| `ahto.function.v1.FunctionService.WatchRuns` | read | read, stream |
| `ahto.history.v1.HistoryService.ForgetHistory` | session | write |
| `ahto.history.v1.HistoryService.GetHistoryPart` | session | read |
| `ahto.history.v1.HistoryService.GetHistoryParts` | session | read |
| `ahto.history.v1.HistoryService.GetHistoryStatus` | session | read |
| `ahto.history.v1.HistoryService.HasHistoryParts` | session | read |
| `ahto.history.v1.HistoryService.ListHistoryEvents` | session | read |
| `ahto.history.v1.HistoryService.ListHistorySessions` | session | read |
| `ahto.history.v1.HistoryService.PutHistoryBatch` | session | write |
| `ahto.identity.v1.IdentityService.AcceptInvite` | public | write |
| `ahto.identity.v1.IdentityService.AddCredential` | session | write |
| `ahto.identity.v1.IdentityService.AdmitWorkload` | network.admin | write |
| `ahto.identity.v1.IdentityService.BindDeviceKey` | public | write |
| `ahto.identity.v1.IdentityService.CancelQuorumRequest` | network.admin | write |
| `ahto.identity.v1.IdentityService.CancelSignIn` | public | write |
| `ahto.identity.v1.IdentityService.CheckpointLog` | network.admin | write |
| `ahto.identity.v1.IdentityService.CompleteSignIn` | public | write |
| `ahto.identity.v1.IdentityService.ConfirmRemovalStep` | network.admin | write |
| `ahto.identity.v1.IdentityService.CreateInvite` | network.admin | write |
| `ahto.identity.v1.IdentityService.CreateOneTimeCode` | public | write |
| `ahto.identity.v1.IdentityService.CreateSignInChallenge` | public | write |
| `ahto.identity.v1.IdentityService.DecideSignInRequest` | network.admin | write |
| `ahto.identity.v1.IdentityService.ExportAuditEvents` | network.admin | read, stream |
| `ahto.identity.v1.IdentityService.FinishProviderSignIn` | public | write |
| `ahto.identity.v1.IdentityService.GetAuthorityStatus` | read | read |
| `ahto.identity.v1.IdentityService.GetNetworkPolicy` | read | read |
| `ahto.identity.v1.IdentityService.GetPerson` | session | read |
| `ahto.identity.v1.IdentityService.GetRemoval` | network.admin | read |
| `ahto.identity.v1.IdentityService.GetSession` | session | read |
| `ahto.identity.v1.IdentityService.GetSignInRules` | read | read |
| `ahto.identity.v1.IdentityService.GrantRole` | network.admin | write |
| `ahto.identity.v1.IdentityService.LiftSuspension` | session | write |
| `ahto.identity.v1.IdentityService.ListAuditEvents` | network.admin | read |
| `ahto.identity.v1.IdentityService.ListCredentials` | session | read |
| `ahto.identity.v1.IdentityService.ListGuardians` | network.admin | read |
| `ahto.identity.v1.IdentityService.ListInvites` | network.admin | read |
| `ahto.identity.v1.IdentityService.ListPersons` | read | read |
| `ahto.identity.v1.IdentityService.ListSessions` | session | read |
| `ahto.identity.v1.IdentityService.ListSignInRequests` | network.admin | read |
| `ahto.identity.v1.IdentityService.ListWorkloads` | network.admin | read |
| `ahto.identity.v1.IdentityService.PeekInvite` | public | write |
| `ahto.identity.v1.IdentityService.RekeyCA` | network.admin | write |
| `ahto.identity.v1.IdentityService.Revoke` | network.admin | write |
| `ahto.identity.v1.IdentityService.RevokeRole` | network.admin | write |
| `ahto.identity.v1.IdentityService.RevokeSession` | session | write |
| `ahto.identity.v1.IdentityService.SetGuardians` | network.admin | write |
| `ahto.identity.v1.IdentityService.SetNetworkPolicy` | network.admin | write |
| `ahto.identity.v1.IdentityService.SetSignInRules` | network.admin | write |
| `ahto.identity.v1.IdentityService.SignOut` | session | write |
| `ahto.identity.v1.IdentityService.SignQuorumRequest` | session | write |
| `ahto.identity.v1.IdentityService.StartProviderSignIn` | public | write |
| `ahto.identity.v1.IdentityService.StartRecoveryRehearsal` | network.admin | write |
| `ahto.identity.v1.IdentityService.VerifySignIn` | public | write |
| `ahto.identity.v1.IdentityService.WatchRemoval` | network.admin | read, stream |
| `ahto.identity.v1.IdentityService.WatchSignIn` | public | read, stream |
| `ahto.monitor.v1.MonitorService.AddMonitor` | network.admin | write |
| `ahto.monitor.v1.MonitorService.GetLastFailure` | network.admin | write |
| `ahto.monitor.v1.MonitorService.GetMonitor` | read | read |
| `ahto.monitor.v1.MonitorService.GetSeries` | read | read |
| `ahto.monitor.v1.MonitorService.GetSummary` | read | read |
| `ahto.monitor.v1.MonitorService.ListMonitors` | read | read |
| `ahto.monitor.v1.MonitorService.ListRuns` | read | read |
| `ahto.monitor.v1.MonitorService.RemoveMonitor` | network.admin | write |
| `ahto.monitor.v1.MonitorService.RunOnce` | network.admin | write |
| `ahto.monitor.v1.MonitorService.TestMonitor` | network.admin | write |
| `ahto.monitor.v1.MonitorService.UpdateMonitor` | network.admin | write |
| `ahto.monitor.v1.MonitorService.WatchMonitors` | read | read, stream |
| `ahto.p2p.v1.P2PService.AdmitMember` | network.admin | write |
| `ahto.p2p.v1.P2PService.AnnounceJoin` | network.admin | write |
| `ahto.p2p.v1.P2PService.BeginFirstKey` | network.admin | write |
| `ahto.p2p.v1.P2PService.CreateInvite` | network.admin | write |
| `ahto.p2p.v1.P2PService.CreateNetwork` | network.admin | write |
| `ahto.p2p.v1.P2PService.DeclineJoinRequest` | network.admin | write |
| `ahto.p2p.v1.P2PService.DiscardFirstKey` | network.admin | write |
| `ahto.p2p.v1.P2PService.FinishFirstKey` | network.admin | write |
| `ahto.p2p.v1.P2PService.FinishJoin` | network.admin | write |
| `ahto.p2p.v1.P2PService.GetJoinStatus` | network.admin | read |
| `ahto.p2p.v1.P2PService.GetMemberAt` | network.admin | read |
| `ahto.p2p.v1.P2PService.GetSelf` | network.read | read |
| `ahto.p2p.v1.P2PService.JoinNetwork` | network.admin | write |
| `ahto.p2p.v1.P2PService.LeaveNetwork` | network.admin | write |
| `ahto.p2p.v1.P2PService.ListJoinRequests` | network.admin | read |
| `ahto.p2p.v1.P2PService.ListMembers` | network.read | read |
| `ahto.p2p.v1.P2PService.ListNetworks` | network.read | read |
| `ahto.p2p.v1.P2PService.ListPeers` | network.read | read |
| `ahto.p2p.v1.P2PService.PublishLog` | network.admin | write |
| `ahto.p2p.v1.P2PService.RevokeInvite` | network.admin | write |
| `ahto.p2p.v1.P2PService.RevokeMember` | network.admin | write |
| `ahto.p2p.v1.P2PService.SetNetworkBootstrap` | network.admin | write |
| `ahto.p2p.v1.P2PService.WatchJoinRequests` | network.admin | read, stream |
| `ahto.p2p.v1.P2PService.WatchPeers` | network.admin | read, stream |
| `ahto.p2p.v1.PhoneLinkService.ListPhones` | phone.link | read |
| `ahto.p2p.v1.PhoneLinkService.PublishAgents` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.PublishDetail` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.PublishItems` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.PublishOffers` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.PublishShares` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.PublishStatus` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.PublishViews` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.PushTerminalFrame` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.PushViewPart` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.ResolveAnswer` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.ResolvePhoneRequest` | phone.link | write |
| `ahto.p2p.v1.PhoneLinkService.WatchLink` | phone.link | write, stream |
| `ahto.picture.v1.PictureService.Check` | phone.link | read |
| `ahto.picture.v1.PictureService.Make` | phone.link | read |
| `ahto.security.v1.SecurityService.GetAdvisory` | read | read |
| `ahto.security.v1.SecurityService.GetPosture` | read | read |
| `ahto.security.v1.SecurityService.GetSources` | read | read |
| `ahto.security.v1.SecurityService.ListDependencies` | read | read |
| `ahto.security.v1.SecurityService.ListFindings` | read | read |
| `ahto.security.v1.SecurityService.SearchAdvisories` | read | read |
| `ahto.security.v1.SecurityService.StreamFindings` | read | read, stream |
| `ahto.security.v1.SecurityService.SyncAdvisories` | source.write | write, stream |
| `ahto.settings.v1.SettingsService.ListSettings` | read | read |
| `ahto.settings.v1.SettingsService.RestartGateway` | network.admin | write |
| `ahto.settings.v1.SettingsService.UpdateSettings` | network.admin | write |
| `ahto.source.v1.SourceService.AddRepository` | source.write | write |
| `ahto.source.v1.SourceService.FindFiles` | read | read |
| `ahto.source.v1.SourceService.GetActivity` | read | read |
| `ahto.source.v1.SourceService.GetBlame` | read | read |
| `ahto.source.v1.SourceService.GetCommit` | read | read |
| `ahto.source.v1.SourceService.GetFile` | read | read |
| `ahto.source.v1.SourceService.GetFileSummary` | read | read |
| `ahto.source.v1.SourceService.GetPulls` | read | read |
| `ahto.source.v1.SourceService.GetReview` | read | read |
| `ahto.source.v1.SourceService.GetSchema` | read | read |
| `ahto.source.v1.SourceService.GetSyncJob` | read | read |
| `ahto.source.v1.SourceService.GetSyntax` | read | read |
| `ahto.source.v1.SourceService.GetTree` | read | read |
| `ahto.source.v1.SourceService.GetUpkeep` | read | read |
| `ahto.source.v1.SourceService.ListAuthors` | read | read |
| `ahto.source.v1.SourceService.ListFileStats` | read | read |
| `ahto.source.v1.SourceService.ListFolders` | read | read |
| `ahto.source.v1.SourceService.ListHistory` | read | read |
| `ahto.source.v1.SourceService.ListRefs` | read | read |
| `ahto.source.v1.SourceService.ListRepositories` | read | read |
| `ahto.source.v1.SourceService.ListSyncJobs` | read | read |
| `ahto.source.v1.SourceService.RemoveRepository` | network.admin | write |
| `ahto.source.v1.SourceService.Resolve` | read | read |
| `ahto.source.v1.SourceService.RunQuery` | read | read |
| `ahto.source.v1.SourceService.Search` | read | read |
| `ahto.source.v1.SourceService.SetSyncSchedule` | source.write | write |
| `ahto.source.v1.SourceService.StreamActivity` | read | read, stream |
| `ahto.source.v1.SourceService.StreamFileStats` | read | read, stream |
| `ahto.source.v1.SourceService.StreamHistory` | read | read, stream |
| `ahto.source.v1.SourceService.StreamQuery` | read | read, stream |
| `ahto.source.v1.SourceService.StreamTimeLapse` | read | read, stream |
| `ahto.source.v1.SourceService.StreamUpkeep` | read | read, stream |
| `ahto.source.v1.SourceService.SyncRepository` | source.write | write |
| `ahto.source.v1.SourceService.WatchPulls` | read | read, stream |
| `ahto.source.v1.SourceService.WatchSnapshots` | read | read, stream |
| `ahto.source.v1.SourceService.WatchSyncJobs` | read | read, stream |
| `ahto.task.v1.TaskService.AddComment` | tasks.write | write |
| `ahto.task.v1.TaskService.AddLink` | tasks.write | write |
| `ahto.task.v1.TaskService.AddTask` | tasks.write | write |
| `ahto.task.v1.TaskService.ClaimRole` | tasks.write | write |
| `ahto.task.v1.TaskService.CreateTaskIssue` | network.admin | write |
| `ahto.task.v1.TaskService.Export` | read | read |
| `ahto.task.v1.TaskService.ForgetRoleNotes` | tasks.write | write |
| `ahto.task.v1.TaskService.GetChain` | read | read |
| `ahto.task.v1.TaskService.GetRole` | read | read |
| `ahto.task.v1.TaskService.GetTask` | read | read |
| `ahto.task.v1.TaskService.GetTree` | read | read |
| `ahto.task.v1.TaskService.Import` | network.admin | write |
| `ahto.task.v1.TaskService.ListHistory` | read | read |
| `ahto.task.v1.TaskService.ListLate` | read | read |
| `ahto.task.v1.TaskService.ListNext` | read | read |
| `ahto.task.v1.TaskService.ListTasks` | read | read |
| `ahto.task.v1.TaskService.MoveTask` | tasks.write | write |
| `ahto.task.v1.TaskService.NoteRole` | tasks.write | write |
| `ahto.task.v1.TaskService.PlanTasks` | read | read |
| `ahto.task.v1.TaskService.ReleaseRole` | tasks.write | write |
| `ahto.task.v1.TaskService.RemoveLink` | tasks.write | write |
| `ahto.task.v1.TaskService.RemoveTask` | network.admin | write |
| `ahto.task.v1.TaskService.SetState` | tasks.write | write |
| `ahto.task.v1.TaskService.SyncIssues` | network.admin | write |
| `ahto.task.v1.TaskService.TakeOverRole` | network.admin | write |
| `ahto.task.v1.TaskService.UpdateTask` | tasks.write | write |
| `ahto.task.v1.TaskService.WatchTasks` | read | read, stream |
