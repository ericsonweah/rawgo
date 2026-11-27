package access

import "errors"

// Sentinel errors returned by rawgo-access. Error messages never expose credentials,
// sensitive attributes, or unauthorized resource payloads.
var (
	// ErrAccessDenied indicates authorization was denied by explicit rule or default deny.
	ErrAccessDenied = errors.New("access: permission denied")

	// ErrUnauthenticated indicates the Subject is missing or has an empty ID.
	ErrUnauthenticated = errors.New("access: subject is unauthenticated")

	// ErrTenantMismatch indicates the Subject's tenant does not match the target tenant boundary.
	ErrTenantMismatch = errors.New("access: cross-tenant access denied")

	// ErrScopeMismatch indicates the Subject or token scope does not permit the target scope/action.
	ErrScopeMismatch = errors.New("access: scope constraint denied access")

	// ErrInvalidInput indicates a required field (such as Action or Role name) is empty or invalid.
	ErrInvalidInput = errors.New("access: invalid authorization input")

	// ErrPolicyMalformed indicates a role, rule, wildcard, or serialized PolicyDocument is invalid.
	ErrPolicyMalformed = errors.New("access: malformed policy or rule definition")

	// ErrCycleDetected indicates a cycle was detected in role inheritance or resource parent hierarchy.
	ErrCycleDetected = errors.New("access: hierarchy cycle detected")

	// ErrDepthExceeded indicates role inheritance, resource parent traversal, or delegation depth exceeded bounds.
	ErrDepthExceeded = errors.New("access: hierarchy or traversal depth limit exceeded")

	// ErrDelegationInvalid indicates a delegation grant violates authority, scope, self-delegation, or depth rules.
	ErrDelegationInvalid = errors.New("access: invalid or unauthorized delegation grant")

	// ErrGrantExpired indicates a temporary grant or delegation is expired, revoked, or not yet active.
	ErrGrantExpired = errors.New("access: grant or delegation is expired or revoked")

	// ErrStoreUnavailable indicates the backing policy/grant store returned an error.
	ErrStoreUnavailable = errors.New("access: backing policy store unavailable")

	// ErrEvaluationFailed indicates a policy callback or condition evaluation returned an error.
	ErrEvaluationFailed = errors.New("access: policy evaluation failed")
)
