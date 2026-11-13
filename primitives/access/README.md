# `rawgo-access` (`github.com/ericsonweah/rawgo/primitives/access`)

**Production-Grade, Zero-Dependency Authorization and Access Control Primitive for Go (`v0.2.0`)**

`rawgo-access` is a completely self-contained, zero-third-party-dependency authorization and access-control engine for Go 1.27+. It supports Role-Based Access Control (RBAC) with bounded DAG inheritance, Attribute-Based Access Control (ABAC), first-class resource ownership, multi-tenant and hierarchical scope isolation, Zanzibar-style Relationship-Based Access Control (ReBAC) with parent resource traversal, constrained temporary delegation with live delegator verification, epoch-invalidated sharded decision caching, collection filtering, and reusable guards across HTTP, CLI, background jobs, and real-time streams.

---

## 1. Architectural Independence & Zero Dependencies

- **Module Path**: `github.com/ericsonweah/rawgo/primitives/access` (candidate for public path confirmation)
- **Go Toolchain**: `go 1.27`
- **Dependencies**: **0** third-party modules, **0** `golang.org/x/...` packages, **0** CGo dependencies, and **0** sibling RawGo primitive imports (`go.mod` contains zero `require` and zero `replace` directives).
- **Standalone & MVC Ready**: Works directly in any standard `net/http`, CLI, gRPC, or worker Go application (see [`examples/access-showcase`](../../examples/access-showcase)), and composes into [`github.com/ericsonweah/rawgo/mvc`](../../mvc) via [`mvc/access_mvc.go`](../../mvc/access_mvc.go).

---

## 2. Deterministic 11-Stage Authorization Precedence

Every call to `Engine.Evaluate(ctx, req)`, `Engine.Authorize(ctx, req)`, or `Engine.Can(ctx, subj, action, res)` executes a deterministic, fail-closed 11-stage precedence order:

1. **Input & Context Validation**: Canceled/expired `context.Context` (`ReasonEvaluationError`), empty `Subject.ID` (`ReasonDeniedUnauthenticated` / `ErrUnauthenticated`), or empty/malformed `Action` (`ErrInvalidInput`) fails closed immediately.
2. **Tenant Boundary Enforcement**: `Subject.TenantID` must match `Request.TargetTenant()` and `Resource.TenantID` (when set). Cross-tenant requests fail closed with `ReasonDeniedByTenantMismatch` (`ErrTenantMismatch`).
3. **Token / Session Scope Ceiling**: When `Subject.ConstrainByScopes == true` (e.g., a scoped API key or OAuth2 bearer token), the requested action must be permitted by `Subject.Scopes` or evaluation fails with `ReasonDeniedByScopeConstraint` (`ErrScopeMismatch`), even if the subject's role has broader privileges.
4. **Explicit Deny Precedence (`Deny-Overrides`)**: Explicit `EffectDeny` rules on direct `PermissionGrant`s, active `RoleDefinition.DenyPermissions`, declarative `PolicyDocument` rules, or registered custom `PolicyFunc` callbacks override all allow grants—including `SuperAdminRole` (unless `SuperAdminBypassesExplicitDeny` is explicitly enabled).
5. **Audited Super-Admin Role**: If `Config.SuperAdminRole` is configured and held by the subject in the target scope, returns `ReasonAllowedBySuperAdmin`.
6. **Custom `PolicyFunc` Allow & First-Class Resource Ownership**: Evaluates registered domain `PolicyFunc` callbacks and `AllowOwnerActions` (`Subject.ID == Resource.OwnerID`, `ReasonAllowedByOwnership`).
7. **Direct `PermissionGrant`s & Declarative `PolicyDocument` Allow Rules**: Evaluates direct subject permissions, time-bounded `PermissionGrant` records, and validated JSON `PolicyDocument` ABAC conditions (`eq`, `neq`, `in`, `prefix`, `eq_subject_attr`, `is_owner`).
8. **Scoped RBAC with Bounded DAG Inheritance**: Evaluates roles assigned in the target scope (or ancestor scopes via `/` boundary matching) and traverses parent roles up to `MaxHierarchyDepth` (default 16) with cycle detection.
9. **Relationship-Based Access Control (ReBAC) & Resource Parent Hierarchy**: Traverses `RelationshipTuple` edges (`user`, `group#member`, `role`) and parent resource hierarchies (`folder` -> `document`) up to `MaxTraversalSteps` (default 64) with cycle detection.
10. **Constrained Temporary Delegation**: Evaluates unexpired, unrevoked `DelegationGrant` records within `MaxDelegationDepth` (default 3) and **live-verifies that the delegator still holds the delegated permission at evaluation time**.
11. **Default Deny**: Returns `EffectDeny` with `ReasonDeniedByDefault` (`ErrAccessDenied`).

---

## 3. Quick Start (Standalone Go Application)

```go
package main

import (
	"context"
	"fmt"
	"github.com/ericsonweah/rawgo/primitives/access"
)

func main() {
	ctx := context.Background()
	eng := access.DefaultEngine()

	// 1. Grant resource owners read/update rights on their own documents
	_ = eng.AllowOwnerActions("document", "document.read", "document.write")

	// 2. Define roles and scoped assignments atomically
	_ = eng.Transact(ctx, func(tx *access.MutationTx) error {
		if err := tx.DefineRole(access.RoleDefinition{
			Name:        "viewer",
			TenantID:    "acme",
			Permissions: []string{"document.read"},
		}); err != nil {
			return err
		}
		if err := tx.DefineRole(access.RoleDefinition{
			Name:            "editor",
			TenantID:        "acme",
			Parents:         []string{"viewer"},
			Permissions:     []string{"document.*"},
			DenyPermissions: []string{"document.destroy_prod"},
		}); err != nil {
			return err
		}
		return tx.AssignRole(access.RoleAssignment{
			ID:        "ra-1",
			TenantID:  "acme",
			SubjectID: "usr_alice",
			Role:      "editor",
			Scope:     "org:acme/project:alpha",
		})
	})

	alice := access.Subject{ID: "usr_alice", TenantID: "acme"}
	doc := access.Resource{
		Type:     "document",
		ID:       "doc_101",
		TenantID: "acme",
		Scope:    "org:acme/project:alpha/env:staging",
	}

	dec := eng.Evaluate(ctx, access.Request{
		Subject:  alice,
		Action:   "document.write",
		Resource: doc,
	})
	fmt.Println(dec.SafeExplanation())
	// Output: ALLOW subject="usr_alice" action="document.write" resource="document:doc_101" tenant="acme" scope="org:acme/project:alpha/env:staging" reason=allowed_by_role rule="role:editor:document.*" epoch=2 cached=false
}
```

---

## 4. Verification Commands

```bash
cd primitives/access
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem ./...
```
