# `rawgo-access` Security Architecture & Threat Mitigations

## 1. Fail-Closed Security Model

`rawgo-access` enforces a strict **deny-by-default and fail-closed** security posture across all evaluation stages:

1. **Unauthenticated & Missing Identity Rejection**: An empty `Subject.ID` immediately returns `EffectDeny` with `ReasonDeniedUnauthenticated` (`ErrUnauthenticated`).
2. **Context Cancellation & Store Failure Handling**: If `ctx.Err() != nil` or the backing `Store` returns an error, `Engine.Evaluate` fails closed with `EffectError` and `ReasonEvaluationError` (`ErrStoreUnavailable`) and **never caches error results**.
3. **Observer Panic Isolation**: `Config.AuditHook` is wrapped in a `recover()` guard so a panicking observer or telemetry sink can never turn a deny into an allow or crash the HTTP server.

---

## 2. Threat Model & Concrete Defenses

| Threat / Attack Vector | `rawgo-access` Defense | Verification Evidence |
|---|---|---|
| **Broken Object-Level Authorization (BOLA / IDOR)** | `Resource.OwnerID` and `Resource.TenantID` are evaluated against `Subject.ID` and `Subject.TenantID`. `FilterAuthorized` strips unauthorized items from list responses. | [`TestOutcome5_ResourceOwnershipAndIDManipulationDefense`](rbac_scopes_ownership_test.go), [`TestBatchAndCollectionFiltering`](http_workflows_negative_test.go) |
| **Cross-Tenant Data / Cache Bleed** | Every evaluation enforces `Subject.TenantID == TargetTenant` before inspecting roles or cache. Sharded cache keys include `PolicyEpoch`, `TenantID`, `Scope`, `SubjectID`, `Roles`, `Resource`, and `OwnerID`. | [`TestOutcome6_StrictTenantIsolationWithOverlappingResourceIDsAndCache`](rbac_scopes_ownership_test.go) |
| **Scope Prefix Confusion (`org:acme` vs `org:acmecorp`)** | `MatchScope` enforces strict `/` segment boundary matching (`strings.HasPrefix(ts, gs+"/")`), preventing lookalike prefix escalation. | [`TestOutcome4And10_ScopedRolesWildcardsInheritanceAndConflictResolution`](rbac_scopes_ownership_test.go) |
| **Privilege Escalation via Scoped API Key** | When `Subject.ConstrainByScopes == true`, requested actions are intersected against `Subject.Scopes` in Stage 3 before any role or super-admin evaluation. | [`TestOutcome4And10_ScopedRolesWildcardsInheritanceAndConflictResolution`](rbac_scopes_ownership_test.go), [`TestMVCAccessIntegrationWithAuthSessionsScopedAPIKeysAndOperations`](../../mvc/access_mvc_test.go) |
| **Cyclic Role or Resource Hierarchy DoS** | `MutationTx.DefineRole` and `MutationTx.WriteTuple` reject cycles at write time (`ErrCycleDetected`), and runtime graph traversal enforces `MaxHierarchyDepth` (16) and `MaxTraversalSteps` (64) (`ErrDepthExceeded`). | [`TestRoleHierarchyCycleDetectionAndDepthLimit`](rbac_scopes_ownership_test.go), [`TestReBAC_CycleDetectionAndMaxTraversalLimit`](rebac_delegation_concurrency_test.go) |
| **Unauthorized or Stale Delegation** | `Engine.Delegate` rejects wildcard `*`, self-delegation, missing expiry, and permissions the delegator does not hold. At evaluation time, Stage 10 **live-verifies that the delegator still holds the permission**. | [`TestDelegation_ConstrainedGrantLiveDelegatorCheckAndRevocation`](rebac_delegation_concurrency_test.go) |
| **Stale Access in Queued Jobs & Long-Lived Streams** | `OperationGuard.AuthorizeAndRunWorker` and `StreamSession.Revalidate` reload the live `Subject` and re-evaluate against the current policy store epoch before executing jobs or continuing streams. | [`TestWorkflows_OperationGuardQueuedJobAndStreamRevocation`](http_workflows_negative_test.go) |
| **Sensitive Data Leakage in Logs / Errors** | `Subject.String()`, `Resource.String()`, and `Decision.SafeExplanation()` omit `Resource.Value` and sensitive attributes; HTTP middleware responses set `Cache-Control: no-store`. | [`model.go`](model.go), [`http_and_workflows.go`](http_and_workflows.go) |
