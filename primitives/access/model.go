package access

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// DefaultTenantID is the canonical fallback tenant identifier when TenantID is omitted.
const DefaultTenantID = "default"

// NormalizeTenant returns DefaultTenantID if tenantID is empty or whitespace.
func NormalizeTenant(tenantID string) string {
	t := strings.TrimSpace(tenantID)
	if t == "" {
		return DefaultTenantID
	}
	return t
}

// NormalizeScope trims leading/trailing whitespace and slashes from a scope path.
func NormalizeScope(scope string) string {
	return strings.Trim(strings.TrimSpace(scope), "/")
}

// Subject represents the actor (user, service account, API client, or worker) requesting access.
type Subject struct {
	ID                string            `json:"id"`
	TenantID          string            `json:"tenant_id"`
	Roles             []string          `json:"roles,omitempty"`
	Permissions       []string          `json:"permissions,omitempty"`
	Scopes            []string          `json:"scopes,omitempty"`
	ConstrainByScopes bool              `json:"constrain_by_scopes,omitempty"`
	Attributes        map[string]string `json:"attributes,omitempty"`
}

// Clone returns a deep copy of Subject.
func (s Subject) Clone() Subject {
	cp := s
	cp.Roles = slices.Clone(s.Roles)
	cp.Permissions = slices.Clone(s.Permissions)
	cp.Scopes = slices.Clone(s.Scopes)
	if s.Attributes != nil {
		cp.Attributes = maps.Clone(s.Attributes)
	}
	return cp
}

// HasRole reports whether Subject directly holds role in Subject.Roles.
func (s Subject) HasRole(role string) bool {
	return slices.Contains(s.Roles, role)
}

// String returns a safe, redacted summary of Subject.
func (s Subject) String() string {
	return fmt.Sprintf("Subject{ID:%q, TenantID:%q, Roles:%v}", s.ID, NormalizeTenant(s.TenantID), s.Roles)
}

// GoString returns a safe, redacted summary of Subject for %#v formatting.
func (s Subject) GoString() string {
	return s.String()
}

// Resource represents the target entity or collection being accessed.
type Resource struct {
	Type       string            `json:"type"`
	ID         string            `json:"id,omitempty"`
	TenantID   string            `json:"tenant_id,omitempty"`
	Scope      string            `json:"scope,omitempty"`
	OwnerID    string            `json:"owner_id,omitempty"`
	ParentType string            `json:"parent_type,omitempty"`
	ParentID   string            `json:"parent_id,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
	Value      any               `json:"-"`
}

// Clone returns a deep copy of Resource metadata.
func (r Resource) Clone() Resource {
	cp := r
	if r.Attributes != nil {
		cp.Attributes = maps.Clone(r.Attributes)
	}
	return cp
}

// String returns a safe summary of Resource that omits Value and sensitive attributes.
func (r Resource) String() string {
	return fmt.Sprintf("Resource{Type:%q, ID:%q, TenantID:%q, Scope:%q, OwnerID:%q}",
		r.Type, r.ID, r.TenantID, r.Scope, r.OwnerID)
}

// GoString returns a safe summary of Resource for %#v formatting.
func (r Resource) GoString() string {
	return r.String()
}

// Request encapsulates a complete authorization query.
type Request struct {
	Subject     Subject           `json:"subject"`
	Action      string            `json:"action"`
	Resource    Resource          `json:"resource"`
	TenantID    string            `json:"tenant_id,omitempty"`
	Scope       string            `json:"scope,omitempty"`
	Context     map[string]string `json:"context,omitempty"`
	Environment map[string]any    `json:"environment,omitempty"`
	At          time.Time         `json:"at,omitempty"`
}

// TargetTenant resolves the authoritative target tenant for the Request.
// If Request.TenantID is set, it takes precedence; otherwise Resource.TenantID, then Subject.TenantID.
func (req Request) TargetTenant() string {
	if t := strings.TrimSpace(req.TenantID); t != "" {
		return t
	}
	if t := strings.TrimSpace(req.Resource.TenantID); t != "" {
		return t
	}
	return NormalizeTenant(req.Subject.TenantID)
}

// TargetScope resolves the normalized target scope for the Request.
func (req Request) TargetScope() string {
	if s := NormalizeScope(req.Scope); s != "" {
		return s
	}
	return NormalizeScope(req.Resource.Scope)
}

// Effect represents the outcome of evaluating a policy, rule, or grant.
type Effect string

const (
	EffectAllow   Effect = "allow"
	EffectDeny    Effect = "deny"
	EffectAbstain Effect = "abstain"
	EffectError   Effect = "error"
)

// ReasonCode provides a machine-readable, bounded-cardinality explanation for a Decision.
type ReasonCode string

const (
	ReasonAllowedByRole           ReasonCode = "allowed_by_role"
	ReasonAllowedByDirectGrant    ReasonCode = "allowed_by_direct_grant"
	ReasonAllowedByOwnership      ReasonCode = "allowed_by_ownership"
	ReasonAllowedByPolicy         ReasonCode = "allowed_by_policy"
	ReasonAllowedByReBAC          ReasonCode = "allowed_by_rebac"
	ReasonAllowedByDelegation     ReasonCode = "allowed_by_delegation"
	ReasonAllowedBySuperAdmin     ReasonCode = "allowed_by_super_admin"
	ReasonDeniedByDefault         ReasonCode = "denied_by_default"
	ReasonDeniedByExplicitRule    ReasonCode = "denied_by_explicit_rule"
	ReasonDeniedByPolicy          ReasonCode = "denied_by_policy"
	ReasonDeniedByTenantMismatch  ReasonCode = "denied_by_tenant_mismatch"
	ReasonDeniedByScopeConstraint ReasonCode = "denied_by_scope_constraint"
	ReasonDeniedUnauthenticated   ReasonCode = "denied_unauthenticated"
	ReasonEvaluationError         ReasonCode = "evaluation_error"
)

// Decision represents the complete, auditable result of an authorization evaluation.
type Decision struct {
	Allowed      bool       `json:"allowed"`
	Effect       Effect     `json:"effect"`
	Reason       ReasonCode `json:"reason"`
	MatchedRule  string     `json:"matched_rule,omitempty"`
	SubjectID    string     `json:"subject_id"`
	Action       string     `json:"action"`
	ResourceType string     `json:"resource_type,omitempty"`
	ResourceID   string     `json:"resource_id,omitempty"`
	TenantID     string     `json:"tenant_id"`
	Scope        string     `json:"scope,omitempty"`
	Cached       bool       `json:"cached,omitempty"`
	PolicyEpoch  uint64     `json:"policy_epoch"`
	EvaluatedAt  time.Time  `json:"evaluated_at"`
	Err          error      `json:"-"`
}

// SafeExplanation returns a deterministic diagnostic string suitable for structured logs
// and developer debugging without exposing sensitive attributes or resource payloads.
func (d Decision) SafeExplanation() string {
	outcome := "DENY"
	if d.Allowed {
		outcome = "ALLOW"
	}
	res := d.ResourceType
	if d.ResourceID != "" {
		res = res + ":" + d.ResourceID
	}
	if res == "" {
		res = "*"
	}
	ruleInfo := d.MatchedRule
	if ruleInfo == "" {
		ruleInfo = "none"
	}
	return fmt.Sprintf("%s subject=%q action=%q resource=%q tenant=%q scope=%q reason=%s rule=%q epoch=%d cached=%t",
		outcome, d.SubjectID, d.Action, res, d.TenantID, d.Scope, d.Reason, ruleInfo, d.PolicyEpoch, d.Cached)
}

// String returns SafeExplanation.
func (d Decision) String() string {
	return d.SafeExplanation()
}

// GoString returns SafeExplanation.
func (d Decision) GoString() string {
	return d.SafeExplanation()
}

// ValidatePattern checks whether a permission/action pattern is well-formed.
func ValidatePattern(pattern string) error {
	p := strings.TrimSpace(pattern)
	if p == "" || len(p) > 256 {
		return ErrPolicyMalformed
	}
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] == 0x7f {
			return ErrPolicyMalformed
		}
	}
	return nil
}

// MatchPermission reports whether permission pattern covers action.
// Supported forms:
//   - "*" matches any non-empty action.
//   - Exact match: "incidents.write" == "incidents.write".
//   - Dot or colon prefix wildcard: "incidents.*" matches "incidents.read" and "incidents.comments.write".
//   - Segment wildcard: "projects:*:read" matches "projects:alpha:read" (where segments are split by '.' or ':').
func MatchPermission(pattern, action string) bool {
	pat := strings.TrimSpace(pattern)
	act := strings.TrimSpace(action)
	if pat == "" || act == "" {
		return false
	}
	if pat == "*" || pat == act {
		return true
	}
	if strings.HasSuffix(pat, ".*") {
		prefix := strings.TrimSuffix(pat, "*")
		if strings.HasPrefix(act, prefix) && len(act) > len(prefix) {
			return true
		}
	}
	if strings.HasSuffix(pat, ":*") {
		prefix := strings.TrimSuffix(pat, "*")
		if strings.HasPrefix(act, prefix) && len(act) > len(prefix) {
			return true
		}
	}
	if strings.Contains(pat, "*") {
		return matchSegmentedWildcard(pat, act)
	}
	return false
}

func matchSegmentedWildcard(pat, act string) bool {
	sep := "."
	if strings.Contains(pat, ":") && !strings.Contains(pat, ".") {
		sep = ":"
	}
	patParts := strings.Split(pat, sep)
	actParts := strings.Split(act, sep)
	if len(patParts) != len(actParts) {
		return false
	}
	for i := range patParts {
		if patParts[i] == "*" {
			if actParts[i] == "" {
				return false
			}
			continue
		}
		if patParts[i] != actParts[i] {
			return false
		}
	}
	return true
}

// MatchScope reports whether a grant's scope covers targetScope.
//   - An empty grantScope or "*" is tenant-wide and covers any targetScope within the same tenant.
//   - Exact match ("org:acme/project:alpha" == "org:acme/project:alpha") is allowed.
//   - Ancestor path prefix ("org:acme" covers "org:acme/project:alpha") is allowed ONLY on
//     a '/' boundary so "org:acme" never matches "org:acmecorp".
func MatchScope(grantScope, targetScope string) bool {
	gs := NormalizeScope(grantScope)
	if gs == "" || gs == "*" {
		return true
	}
	ts := NormalizeScope(targetScope)
	if ts == "" {
		// Grant is restricted to a sub-scope, but the request is asking for tenant-wide ("") access.
		return false
	}
	if gs == ts {
		return true
	}
	if strings.HasPrefix(ts, gs+"/") {
		return true
	}
	return false
}
