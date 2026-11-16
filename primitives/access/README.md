# `rawgo-access` (`github.com/ericsonweah/rawgo/primitives/access`)

**Production-Grade, Zero-Dependency Authorization and Access Control Primitive for Go (`v0.3.0`)**

`rawgo-access` is a completely self-contained, zero-third-party-dependency authorization and access-control engine for Go 1.27+. It supports Role-Based Access Control (RBAC) with bounded DAG inheritance, Attribute-Based Access Control (ABAC), first-class resource ownership, multi-tenant and hierarchical scope isolation, Zanzibar-style Relationship-Based Access Control (ReBAC) with **Parameterized Contextual Caveats (Kleene 3-valued logic)**, **Reverse Graph Queries (`LookupResources` / `LookupSubjects`)**, **Epoch-Coherent `LeopardGroupIndex` transitive group/role bitsets**, constrained temporary delegation with live delegator verification, epoch-invalidated sharded decision caching, collection filtering, and reusable guards across HTTP, CLI, background jobs, and real-time streams.

---

## 1. Architectural Independence & Zero Dependencies

- **Module Path**: `github.com/ericsonweah/rawgo/primitives/access`
- **Version**: `v0.3.0`
- **Go Toolchain**: `go 1.27`
- **Dependencies**: **0** third-party modules, **0** `golang.org/x/...` packages, **0** CGo dependencies (`CGO_ENABLED=0`), and **0** sibling RawGo primitive imports (`go.mod` contains zero `require` and zero `replace` directives).
- **Standalone & MVC Ready**: Works directly in any standard `net/http`, CLI, RPC, or worker Go application (see [`examples/access-showcase`](../../examples/access-showcase)), and composes into [`github.com/ericsonweah/rawgo/mvc`](../../mvc) via [`mvc/access_mvc.go`](../../mvc/access_mvc.go).

---

## 2. What's New in `v0.3.0`

1. **Parameterized Contextual Caveats on Zanzibar Relationship Tuples**:
   - `RelationshipTuple` compatibly supports `CaveatName` and tuple-bound `CaveatContext` (`map[string]any`), while `Request` accepts typed `Environment` (`map[string]any`) alongside string `Context` (`map[string]string`). Tuple-bound parameters take strict precedence over untrusted caller attributes.
   - `CaveatDefinition` (`RegisterCaveat` on `*Engine` and `*MutationTx`) compiles safe, deterministic predicate expressions into a reflection-free AST supporting `string`, `int64`, `float64`, `bool`, `timestamp`, `ip_cidr`, and `string_slice` across `==`, `!=`, `<`, `<=`, `>`, `>=`, `in`, `starts_with`, `ip_in_cidr`, `&&`, `||`, and `!`.
   - Full Kleene 3-valued evaluation (`CaveatTrue`, `CaveatFalse`, `CaveatConditional` with sorted `MissingParams []string`) via `EvaluateCaveat` and `Engine.EvaluateCaveatedZanzibar`, while `Engine.Evaluate` fails closed unless a valid path evaluates to `CaveatTrue`.
2. **Reverse Zanzibar Graph Queries (`LookupResources` & `LookupSubjects`)**:
   - `Engine.LookupResources` returns sorted, cursor-paginated `LookupResourcesPage` (`ResourceIDs`, `NextCursor`, `ConditionalCaveats`, `Zookie`) across RBAC, ownership, direct grants, `this`, `computed_userset`, `tuple_to_userset`, `union`, `intersection`, `exclusion`, and 3-valued caveats using reverse reachability candidate narrowing.
   - `Engine.LookupSubjects` (and `Engine.LookupResolvedSubjects`) returns sorted `SubjectIDs` and `[]ResolvedSubject` holding a relation/permission on a resource, honoring `Exclusion` subtraction, `Intersection`, `LeopardGroupIndex` expansion, and caveats.
3. **Epoch-Coherent `LeopardGroupIndex` Transitive Membership Accelerator**:
   - Lazily materializes per-epoch dense `[]uint64` word bitsets and sorted transitive group/member slices (`CheckGroupTransitive`, `TransitiveGroupsForMember`, `TransitiveMembersOfGroup`) via lock-free `atomic.Pointer` caching on `TenantSnapshot`, accelerating 12-hop nested group checks to O(1) with zero-stale invalidation on any `MutationTx` epoch bump.

---

## 3. Deterministic 11-Stage Authorization Precedence

Every call to `Engine.Evaluate(ctx, req)`, `Engine.Authorize(ctx, req)`, or `Engine.Can(ctx, subj, action, res)` executes a deterministic, fail-closed 11-stage precedence order:

1. **Input & Context Validation**: Canceled/expired `context.Context` (`ReasonEvaluationError`), empty `Subject.ID` (`ReasonDeniedUnauthenticated` / `ErrUnauthenticated`), or empty/malformed `Action` (`ErrInvalidInput`) fails closed immediately.
2. **Tenant Boundary Enforcement**: `Subject.TenantID` must match `Request.TargetTenant()` and `Resource.TenantID` (when set). Cross-tenant requests fail closed with `ReasonDeniedByTenantMismatch` (`ErrTenantMismatch`).
3. **Token / Session Scope Ceiling**: When `Subject.ConstrainByScopes == true`, the requested action must be permitted by `Subject.Scopes` or evaluation fails with `ReasonDeniedByScopeConstraint` (`ErrScopeMismatch`).
4. **Explicit Deny Precedence (`Deny-Overrides`)**: Explicit `EffectDeny` rules on direct `PermissionGrant`s, active `RoleDefinition.DenyPermissions`, declarative `PolicyDocument` rules, or registered custom `PolicyFunc` callbacks override all allow grants.
5. **Audited Super-Admin Role**: If `Config.SuperAdminRole` is configured and held by the subject in the target scope, returns `ReasonAllowedBySuperAdmin`.
6. **Custom `PolicyFunc` Allow & First-Class Resource Ownership**: Evaluates registered domain `PolicyFunc` callbacks and `AllowOwnerActions` (`Subject.ID == Resource.OwnerID`, `ReasonAllowedByOwnership`).
7. **Direct `PermissionGrant`s & Declarative `PolicyDocument` Allow Rules**: Evaluates direct subject permissions, time-bounded `PermissionGrant` records, and validated JSON `PolicyDocument` ABAC conditions (`eq`, `neq`, `in`, `prefix`, `eq_subject_attr`, `is_owner`).
8. **Scoped RBAC with Bounded DAG Inheritance**: Evaluates roles assigned in the target scope (or ancestor scopes via `/` boundary matching) and traverses parent roles up to `MaxHierarchyDepth` (default 16) with cycle detection.
9. **Relationship-Based Access Control (ReBAC), Parameterized Caveats & `LeopardGroupIndex`**: Evaluates Zanzibar userset rewrites (`this`, `computed_userset`, `tuple_to_userset`, `union`, `intersection`, `exclusion`), tuple caveats, `LeopardGroupIndex` transitive group memberships, and parent resource hierarchies up to `MaxTraversalSteps` (default 64).
10. **Constrained Temporary Delegation**: Evaluates unexpired, unrevoked `DelegationGrant` records within `MaxDelegationDepth` (default 3) and **live-verifies that the delegator still holds the delegated permission at evaluation time**.
11. **Default Deny**: Returns `EffectDeny` with `ReasonDeniedByDefault` (`ErrAccessDenied`).

---

## 4. Verification Commands

```bash
cd primitives/access
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem -benchtime=100ms -count=3 ./...
```
