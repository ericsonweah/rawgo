// Package access provides RawGo's standalone, zero-third-party-dependency authorization
// and access-control engine (rawgo-access).
//
// It answers the core authorization question:
//
//	"May this Subject perform this Action on this Resource, within this Scope and under these Conditions?"
//
// # Architecture and Independence
//
// Package access uses only the Go standard library. It has zero external dependencies
// and never imports rawgo-auth, rawgo-session, rawgo-jwt, rawgo-security, or github.com/ericsonweah/rawgo/mvc.
// Importing this package never starts background goroutines, opens network connections,
// or mutates global state.
//
// # Deterministic Conflict Resolution and Security Semantics
//
// Every authorization evaluation follows a strict, deterministic precedence order:
//
//  1. Input & Context Validation: Missing Subject ID, empty Action, or canceled context
//     immediately fails closed (ReasonDeniedUnauthenticated / ReasonEvaluationError).
//  2. Tenant Boundary Isolation: Cross-tenant requests (Subject.TenantID != Target TenantID)
//     are unconditionally denied (ReasonDeniedByTenantMismatch, ErrTenantMismatch).
//  3. Token / Session Scope Ceiling: If Subject.ConstrainByScopes is true, any Action not
//     covered by Subject.Scopes is denied (ReasonDeniedByScopeConstraint) regardless of role.
//  4. Explicit Deny Precedence (Deny-Overrides): Explicit deny rules on roles, direct grants,
//     declarative policies, or resource policy callbacks immediately deny access
//     (ReasonDeniedByExplicitRule / ReasonDeniedByPolicy).
//  5. Audited Super-Admin Override: If configured and held by Subject within the tenant,
//     grants access (ReasonAllowedBySuperAdmin) unless overridden by an explicit deny.
//  6. Resource Ownership & Custom Resource Policies: Evaluates OwnerID rules and registered
//     PolicyFunc callbacks (ReasonAllowedByOwnership / ReasonAllowedByPolicy).
//  7. Direct Permission Grants & Declarative ABAC Rules: Evaluates time-bounded, scoped
//     direct grants and validated PolicyDocuments (ReasonAllowedByDirectGrant / ReasonAllowedByPolicy).
//  8. Scoped RBAC with Bounded Role Inheritance: Evaluates Subject.Roles and scoped
//     RoleAssignments across the role DAG (bounded by MaxHierarchyDepth, cycle-safe)
//     (ReasonAllowedByRole).
//  9. Relationship-Based Access Control (ReBAC) & Resource Hierarchies: Traverses
//     parent resources and relationship tuples within MaxTraversalSteps (ReasonAllowedByReBAC).
// 10. Constrained Temporary Delegation: Verifies unexpired DelegationGrants AND live
//     verification that the delegator still possesses the delegated permission
//     (ReasonAllowedByDelegation).
// 11. Default Deny: If no rule explicitly permits the operation, access is denied
//     (ReasonDeniedByDefault, ErrAccessDenied).
package access
