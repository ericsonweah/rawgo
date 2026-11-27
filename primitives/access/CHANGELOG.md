# Changelog — `rawgo-access` (`github.com/ericsonweah/rawgo/primitives/access`)

## `v0.2.0` — 2026-11-03

### Added
- **Standalone Zero-Dependency Authorization Primitive (`github.com/ericsonweah/rawgo/primitives/access`)**:
  - Core authorization domain model (`Subject`, `Resource`, `Request`, `Effect`, `ReasonCode`, `Decision`, `SafeExplanation`, `MatchPermission`, `MatchScope`).
  - Deterministic 11-stage evaluation precedence in `Engine` with strict default-deny, explicit deny-overrides, tenant boundary isolation, and token/session scope ceiling enforcement (`ConstrainByScopes`).
  - Scoped RBAC with bounded DAG inheritance (`MaxHierarchyDepth = 16`), cycle detection at definition and evaluation time, and role-level `DenyPermissions`.
  - First-class resource ownership (`AllowOwnerActions`) and custom domain policy callbacks (`RegisterPolicy`, `RegisterBoolPolicy`).
  - Validated declarative JSON `PolicyDocument`s (`ParsePolicyDocument`, `Condition` operators `eq`, `neq`, `in`, `prefix`, `eq_subject_attr`, `is_owner`).
  - Zanzibar-style Relationship-Based Access Control (ReBAC) (`RelationSchema`, `RelationshipTuple`) with group membership (`group#member`) and parent resource hierarchy traversal (`MaxTraversalSteps = 64`).
  - Constrained temporary delegation (`DelegationGrant`, `Engine.Delegate`) with live delegator authority verification, depth bounds, and instant revocation.
  - Copy-on-write transactional `MemoryStore` (`MutationTx`) with atomic rollback on error and monotonic `Epoch` invalidation.
  - 16-shard bounded `decisionCache` with `CacheStats` and zero error caching.
  - Batch and collection filtering (`EvaluateBatch`, `FilterAuthorized[T]`).
  - Native `net/http` middleware (`SubjectMiddleware`, `RequireActionMiddleware`, `RequireAdminMiddleware`) and cross-transport guards (`OperationGuard`, `QueuedJobAccess`, `StreamSession`).
- **Standalone Showcase (`examples/access-showcase`)** and **MVC Integration (`mvc/access_mvc.go`)**.
