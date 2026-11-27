package access

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultMaxHierarchyDepth bounds role inheritance DAG depth.
	DefaultMaxHierarchyDepth = 16
	// DefaultMaxTraversalSteps bounds ReBAC / resource parent graph traversal steps.
	DefaultMaxTraversalSteps = 64
	// DefaultMaxDelegationDepth bounds chained delegation depth.
	DefaultMaxDelegationDepth = 3
	// MaxRulesPerDocument bounds serialized PolicyDocument rule count.
	MaxRulesPerDocument = 256
	// MaxConditionsPerRule bounds conditions per declarative PolicyRule.
	MaxConditionsPerRule = 16
)

// RoleDefinition defines a named role within a tenant, its allowed and explicitly denied
// permission patterns, and any parent roles it inherits from.
type RoleDefinition struct {
	Name            string   `json:"name"`
	TenantID        string   `json:"tenant_id"`
	Permissions     []string `json:"permissions,omitempty"`
	DenyPermissions []string `json:"deny_permissions,omitempty"`
	Parents         []string `json:"parents,omitempty"`
	Description     string   `json:"description,omitempty"`
}

// Validate checks that RoleDefinition is structurally valid.
func (r RoleDefinition) Validate() error {
	name := strings.TrimSpace(r.Name)
	if name == "" || len(name) > 128 {
		return fmt.Errorf("%w: invalid role name %q", ErrPolicyMalformed, r.Name)
	}
	for _, p := range r.Permissions {
		if err := ValidatePattern(p); err != nil {
			return err
		}
	}
	for _, dp := range r.DenyPermissions {
		if err := ValidatePattern(dp); err != nil {
			return err
		}
	}
	for _, parent := range r.Parents {
		pn := strings.TrimSpace(parent)
		if pn == "" || pn == name {
			return fmt.Errorf("%w: role %q cannot inherit from itself or empty parent", ErrCycleDetected, name)
		}
	}
	return nil
}

// Clone returns a deep copy of RoleDefinition.
func (r RoleDefinition) Clone() RoleDefinition {
	cp := r
	cp.Name = strings.TrimSpace(r.Name)
	cp.TenantID = NormalizeTenant(r.TenantID)
	cp.Permissions = slices.Clone(r.Permissions)
	cp.DenyPermissions = slices.Clone(r.DenyPermissions)
	cp.Parents = slices.Clone(r.Parents)
	return cp
}

// RoleAssignment binds a Subject to a Role within a specific TenantID and optional hierarchical Scope.
type RoleAssignment struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	SubjectID string    `json:"subject_id"`
	Role      string    `json:"role"`
	Scope     string    `json:"scope,omitempty"`
	NotBefore time.Time `json:"not_before,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	RevokedAt time.Time `json:"revoked_at,omitempty"`
}

// IsActiveAt reports whether the RoleAssignment is unrevoked and within [NotBefore, ExpiresAt) at now.
func (a RoleAssignment) IsActiveAt(now time.Time) bool {
	if !a.RevokedAt.IsZero() {
		return false
	}
	if !a.NotBefore.IsZero() && now.Before(a.NotBefore) {
		return false
	}
	if !a.ExpiresAt.IsZero() && !now.Before(a.ExpiresAt) {
		return false
	}
	return true
}

// PermissionGrant directly grants or explicitly denies a permission pattern to a Subject
// within a TenantID, optional Scope, and optional target Resource.
type PermissionGrant struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id"`
	SubjectID    string    `json:"subject_id"`
	Permission   string    `json:"permission"`
	Effect       Effect    `json:"effect"`
	Scope        string    `json:"scope,omitempty"`
	ResourceType string    `json:"resource_type,omitempty"`
	ResourceID   string    `json:"resource_id,omitempty"`
	NotBefore    time.Time `json:"not_before,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	RevokedAt    time.Time `json:"revoked_at,omitempty"`
}

// IsActiveAt reports whether the PermissionGrant is unrevoked and within [NotBefore, ExpiresAt) at now.
func (g PermissionGrant) IsActiveAt(now time.Time) bool {
	if !g.RevokedAt.IsZero() {
		return false
	}
	if !g.NotBefore.IsZero() && now.Before(g.NotBefore) {
		return false
	}
	if !g.ExpiresAt.IsZero() && !now.Before(g.ExpiresAt) {
		return false
	}
	return true
}

// Validate checks that PermissionGrant is well-formed.
func (g PermissionGrant) Validate() error {
	if strings.TrimSpace(g.SubjectID) == "" {
		return ErrInvalidInput
	}
	if err := ValidatePattern(g.Permission); err != nil {
		return err
	}
	if g.Effect != EffectAllow && g.Effect != EffectDeny {
		return fmt.Errorf("%w: grant effect must be allow or deny", ErrPolicyMalformed)
	}
	return nil
}

// RelationshipTuple represents a Zanzibar-style relationship edge:
// Resource (TenantID, ResourceType, ResourceID) has Relation to Subject (SubjectType, SubjectID).
//
// Examples:
//   - ("acme", "folder", "eng", "editor", "user", "alice")
//   - ("acme", "document", "spec-1", "parent", "folder", "eng")
//   - ("acme", "group", "sre", "member", "user", "bob")
type RelationshipTuple struct {
	TenantID        string         `json:"tenant_id"`
	ResourceType    string         `json:"resource_type"`
	ResourceID      string         `json:"resource_id"`
	Relation        string         `json:"relation"`
	SubjectType     string         `json:"subject_type"`
	SubjectID       string         `json:"subject_id"`
	SubjectRelation string         `json:"subject_relation,omitempty"`
	Condition       string         `json:"condition,omitempty"`
	CaveatName      string         `json:"caveat_name,omitempty"`
	CaveatContext   map[string]any `json:"caveat_context,omitempty"`
}

// Clone returns a deep copy of RelationshipTuple including CaveatContext.
func (t RelationshipTuple) Clone() RelationshipTuple {
	cp := t
	if t.CaveatContext != nil {
		cp.CaveatContext = cloneCaveatMap(t.CaveatContext)
	}
	return cp
}

// SameEdge reports whether two tuples describe the same (TenantID, Object, Relation, Subject) edge.
func (t RelationshipTuple) SameEdge(other RelationshipTuple) bool {
	return t.TenantID == other.TenantID &&
		t.ResourceType == other.ResourceType &&
		t.ResourceID == other.ResourceID &&
		t.Relation == other.Relation &&
		t.SubjectType == other.SubjectType &&
		t.SubjectID == other.SubjectID &&
		t.SubjectRelation == other.SubjectRelation
}

// Equal reports whether two RelationshipTuples are identical, including Condition, CaveatName, and CaveatContext.
func (t RelationshipTuple) Equal(other RelationshipTuple) bool {
	return t.SameEdge(other) &&
		t.Condition == other.Condition &&
		t.CaveatName == other.CaveatName &&
		caveatMapsEqual(t.CaveatContext, other.CaveatContext)
}

// Validate checks that all required fields of RelationshipTuple are non-empty.
func (t RelationshipTuple) Validate() error {
	if strings.TrimSpace(t.ResourceType) == "" ||
		strings.TrimSpace(t.ResourceID) == "" ||
		strings.TrimSpace(t.Relation) == "" ||
		strings.TrimSpace(t.SubjectType) == "" ||
		strings.TrimSpace(t.SubjectID) == "" {
		return ErrPolicyMalformed
	}
	return nil
}

// RelationSchema defines how relations on a ResourceType map to permissions, parent inheritance,
// and Zanzibar-style recursive userset rewrites (union, intersection, exclusion, tupleToUserset).
type RelationSchema struct {
	ResourceType        string                 `json:"resource_type"`
	RelationPermissions map[string][]string    `json:"relation_permissions,omitempty"`
	ParentRelations     []string               `json:"parent_relations,omitempty"`
	Relations           map[string]RewriteRule `json:"relations,omitempty"`
	ComputedPermissions map[string]RewriteRule `json:"computed_permissions,omitempty"`
}

// Clone returns a deep copy of RelationSchema.
func (s RelationSchema) Clone() RelationSchema {
	cp := RelationSchema{
		ResourceType:    s.ResourceType,
		ParentRelations: slices.Clone(s.ParentRelations),
	}
	if s.RelationPermissions != nil {
		cp.RelationPermissions = make(map[string][]string, len(s.RelationPermissions))
		for k, v := range s.RelationPermissions {
			cp.RelationPermissions[k] = slices.Clone(v)
		}
	}
	if s.Relations != nil {
		cp.Relations = make(map[string]RewriteRule, len(s.Relations))
		for k, v := range s.Relations {
			cp.Relations[k] = v.Clone()
		}
	}
	if s.ComputedPermissions != nil {
		cp.ComputedPermissions = make(map[string]RewriteRule, len(s.ComputedPermissions))
		for k, v := range s.ComputedPermissions {
			cp.ComputedPermissions[k] = v.Clone()
		}
	}
	return cp
}

// DelegationGrant represents a constrained, time-bounded delegation of specific permissions
// from DelegatorID to DelegateeID.
//
// Security invariant: A DelegationGrant is only effective if DelegatorID STILL possesses
// the delegated permission at evaluation time, and Depth <= MaxDepth.
type DelegationGrant struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id"`
	DelegatorID  string    `json:"delegator_id"`
	DelegateeID  string    `json:"delegatee_id"`
	Permissions  []string  `json:"permissions"`
	Scope        string    `json:"scope,omitempty"`
	ResourceType string    `json:"resource_type,omitempty"`
	ResourceID   string    `json:"resource_id,omitempty"`
	Depth        int       `json:"depth"`
	MaxDepth     int       `json:"max_depth"`
	CreatedAt    time.Time `json:"created_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	RevokedAt    time.Time `json:"revoked_at,omitempty"`
}

// IsActiveAt reports whether the DelegationGrant is unrevoked and unexpired at now.
func (d DelegationGrant) IsActiveAt(now time.Time) bool {
	if !d.RevokedAt.IsZero() {
		return false
	}
	if d.ExpiresAt.IsZero() || !now.Before(d.ExpiresAt) {
		return false
	}
	return true
}

// Validate checks structural invariants on DelegationGrant.
func (d DelegationGrant) Validate() error {
	if strings.TrimSpace(d.DelegatorID) == "" || strings.TrimSpace(d.DelegateeID) == "" {
		return ErrDelegationInvalid
	}
	if d.DelegatorID == d.DelegateeID {
		return fmt.Errorf("%w: cannot delegate to self", ErrDelegationInvalid)
	}
	if len(d.Permissions) == 0 {
		return fmt.Errorf("%w: delegation must specify at least one permission", ErrDelegationInvalid)
	}
	for _, p := range d.Permissions {
		if err := ValidatePattern(p); err != nil {
			return err
		}
		if strings.TrimSpace(p) == "*" {
			return fmt.Errorf("%w: wildcard '*' cannot be delegated", ErrDelegationInvalid)
		}
	}
	if d.ExpiresAt.IsZero() {
		return fmt.Errorf("%w: delegation requires an explicit ExpiresAt timestamp", ErrDelegationInvalid)
	}
	if d.Depth < 1 || (d.MaxDepth > 0 && d.Depth > d.MaxDepth) || d.Depth > DefaultMaxDelegationDepth {
		return ErrDepthExceeded
	}
	return nil
}

// ConditionOp identifies a declarative condition operator.
type ConditionOp string

const (
	OpEquals            ConditionOp = "eq"
	OpNotEquals         ConditionOp = "neq"
	OpIn                ConditionOp = "in"
	OpPrefix            ConditionOp = "prefix"
	OpEqualsSubjectAttr ConditionOp = "eq_subject_attr"
	OpIsOwner           ConditionOp = "is_owner"
)

// Condition evaluates a single attribute predicate on a Request.
// Field must be prefixed with "subject.", "resource.", or "context." (except for OpIsOwner).
type Condition struct {
	Field  string      `json:"field,omitempty"`
	Op     ConditionOp `json:"op"`
	Value  string      `json:"value,omitempty"`
	Values []string    `json:"values,omitempty"`
}

// Validate verifies that the Condition uses a supported operator and field namespace.
func (c Condition) Validate() error {
	switch c.Op {
	case OpIsOwner:
		return nil
	case OpEquals, OpNotEquals, OpIn, OpPrefix, OpEqualsSubjectAttr:
	default:
		return fmt.Errorf("%w: unsupported condition op %q", ErrPolicyMalformed, c.Op)
	}
	f := strings.TrimSpace(c.Field)
	if !strings.HasPrefix(f, "subject.") && !strings.HasPrefix(f, "resource.") && !strings.HasPrefix(f, "context.") {
		return fmt.Errorf("%w: condition field %q must start with subject., resource., or context.", ErrPolicyMalformed, c.Field)
	}
	if c.Op == OpIn && len(c.Values) == 0 {
		return fmt.Errorf("%w: condition op 'in' requires non-empty values", ErrPolicyMalformed)
	}
	return nil
}

// Evaluate checks whether req satisfies the Condition. Missing attributes always evaluate to false.
func (c Condition) Evaluate(req Request) bool {
	if c.Op == OpIsOwner {
		return req.Subject.ID != "" && req.Resource.OwnerID != "" && req.Subject.ID == req.Resource.OwnerID
	}
	actual, ok := lookupRequestField(req, strings.TrimSpace(c.Field))
	if !ok {
		return false
	}
	switch c.Op {
	case OpEquals:
		return actual == c.Value
	case OpNotEquals:
		return actual != c.Value
	case OpPrefix:
		return c.Value != "" && strings.HasPrefix(actual, c.Value)
	case OpIn:
		return slices.Contains(c.Values, actual)
	case OpEqualsSubjectAttr:
		subjVal, exists := req.Subject.Attributes[strings.TrimSpace(c.Value)]
		return exists && subjVal != "" && actual == subjVal
	default:
		return false
	}
}

func lookupRequestField(req Request, field string) (string, bool) {
	if after, ok := strings.CutPrefix(field, "subject."); ok {
		switch after {
		case "id":
			return req.Subject.ID, req.Subject.ID != ""
		case "tenant_id":
			return NormalizeTenant(req.Subject.TenantID), true
		default:
			v, exists := req.Subject.Attributes[after]
			return v, exists
		}
	}
	if after, ok := strings.CutPrefix(field, "resource."); ok {
		switch after {
		case "type":
			return req.Resource.Type, req.Resource.Type != ""
		case "id":
			return req.Resource.ID, req.Resource.ID != ""
		case "owner_id":
			return req.Resource.OwnerID, req.Resource.OwnerID != ""
		case "scope":
			return req.Resource.Scope, req.Resource.Scope != ""
		default:
			v, exists := req.Resource.Attributes[after]
			return v, exists
		}
	}
	if after, ok := strings.CutPrefix(field, "context."); ok {
		v, exists := req.Context[after]
		return v, exists
	}
	return "", false
}

// PolicyRule is a single declarative rule inside a PolicyDocument.
type PolicyRule struct {
	ID            string      `json:"id"`
	Effect        Effect      `json:"effect"`
	Roles         []string    `json:"roles,omitempty"`
	Subjects      []string    `json:"subjects,omitempty"`
	Actions       []string    `json:"actions"`
	ResourceTypes []string    `json:"resource_types,omitempty"`
	Scopes        []string    `json:"scopes,omitempty"`
	Conditions    []Condition `json:"conditions,omitempty"`
}

// Validate checks that PolicyRule is well-formed and within complexity bounds.
func (r PolicyRule) Validate() error {
	if strings.TrimSpace(r.ID) == "" {
		return fmt.Errorf("%w: rule id is required", ErrPolicyMalformed)
	}
	if r.Effect != EffectAllow && r.Effect != EffectDeny {
		return fmt.Errorf("%w: rule %q effect must be allow or deny", ErrPolicyMalformed, r.ID)
	}
	if len(r.Actions) == 0 {
		return fmt.Errorf("%w: rule %q must specify at least one action", ErrPolicyMalformed, r.ID)
	}
	for _, a := range r.Actions {
		if err := ValidatePattern(a); err != nil {
			return err
		}
	}
	if len(r.Conditions) > MaxConditionsPerRule {
		return fmt.Errorf("%w: rule %q exceeds max conditions (%d)", ErrPolicyMalformed, r.ID, MaxConditionsPerRule)
	}
	for _, c := range r.Conditions {
		if err := c.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// PolicyDocument is a validated, versioned collection of declarative PolicyRules for a tenant.
type PolicyDocument struct {
	Version  string       `json:"version"`
	TenantID string       `json:"tenant_id"`
	Rules    []PolicyRule `json:"rules"`
}

// Validate checks all rules in the PolicyDocument and enforces structural bounds.
func (doc *PolicyDocument) Validate() error {
	if doc == nil {
		return ErrPolicyMalformed
	}
	if len(doc.Rules) > MaxRulesPerDocument {
		return fmt.Errorf("%w: policy document exceeds max rules (%d)", ErrPolicyMalformed, MaxRulesPerDocument)
	}
	seenIDs := make(map[string]struct{}, len(doc.Rules))
	for _, rule := range doc.Rules {
		if err := rule.Validate(); err != nil {
			return err
		}
		if _, exists := seenIDs[rule.ID]; exists {
			return fmt.Errorf("%w: duplicate rule id %q", ErrPolicyMalformed, rule.ID)
		}
		seenIDs[rule.ID] = struct{}{}
	}
	return nil
}

// ParsePolicyDocument parses and validates a JSON-serialized PolicyDocument.
func ParsePolicyDocument(rawJSON []byte) (*PolicyDocument, error) {
	if len(rawJSON) == 0 || len(rawJSON) > (1<<20) {
		return nil, ErrPolicyMalformed
	}
	var doc PolicyDocument
	dec := json.NewDecoder(strings.NewReader(string(rawJSON)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPolicyMalformed, err)
	}
	doc.TenantID = NormalizeTenant(doc.TenantID)
	if err := doc.Validate(); err != nil {
		return nil, err
	}
	return &doc, nil
}

// TenantSnapshot holds an immutable, point-in-time view of a tenant's authorization state.
type TenantSnapshot struct {
	TenantID    string
	Epoch       uint64
	Roles       map[string]RoleDefinition
	Assignments map[string][]RoleAssignment    // subjectID -> assignments
	Grants      map[string][]PermissionGrant   // subjectID -> direct grants
	Schemas     map[string]RelationSchema      // resourceType -> schema
	TuplesByObj map[string][]RelationshipTuple // "resourceType:resourceID" -> tuples
	Delegations map[string][]DelegationGrant   // delegateeID -> delegations
	Caveats     map[string]CaveatDefinition    // caveatName -> definition
	Documents   []PolicyDocument

	graphIdx atomic.Pointer[snapshotGraphIndex] `json:"-"`
}

// Store defines the persistence contract for rawgo-access policy state.
// Applications can use the built-in atomic MemoryStore or supply their own database-backed Store.
type Store interface {
	// Snapshot returns an immutable point-in-time TenantSnapshot and global PolicyEpoch.
	Snapshot(ctx context.Context, tenantID string) (*TenantSnapshot, uint64, error)
	// Epoch returns the current monotonic policy epoch.
	Epoch(ctx context.Context) (uint64, error)
}

// MemoryStore is a thread-safe, copy-on-write, transactional in-memory Store.
// Concurrent evaluations read immutable snapshots without blocking each other, while
// Update transactions validate and commit multi-step mutations atomically.
type MemoryStore struct {
	mu      sync.RWMutex
	epoch   uint64
	tenants map[string]*TenantSnapshot
}

// NewMemoryStore creates an initialized MemoryStore at epoch 1.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		epoch:   1,
		tenants: make(map[string]*TenantSnapshot),
	}
}

func newEmptyTenantSnapshot(tenantID string, epoch uint64) *TenantSnapshot {
	return &TenantSnapshot{
		TenantID:    NormalizeTenant(tenantID),
		Epoch:       epoch,
		Roles:       make(map[string]RoleDefinition),
		Assignments: make(map[string][]RoleAssignment),
		Grants:      make(map[string][]PermissionGrant),
		Schemas:     make(map[string]RelationSchema),
		TuplesByObj: make(map[string][]RelationshipTuple),
		Delegations: make(map[string][]DelegationGrant),
		Caveats:     make(map[string]CaveatDefinition),
	}
}

func cloneTenantSnapshot(src *TenantSnapshot, newEpoch uint64) *TenantSnapshot {
	if src == nil {
		return nil
	}
	dst := newEmptyTenantSnapshot(src.TenantID, newEpoch)
	for k, v := range src.Roles {
		dst.Roles[k] = v.Clone()
	}
	for k, v := range src.Assignments {
		dst.Assignments[k] = slices.Clone(v)
	}
	for k, v := range src.Grants {
		dst.Grants[k] = slices.Clone(v)
	}
	for k, v := range src.Schemas {
		dst.Schemas[k] = v.Clone()
	}
	for k, v := range src.TuplesByObj {
		clonedList := make([]RelationshipTuple, len(v))
		for i := range v {
			clonedList[i] = v[i].Clone()
		}
		dst.TuplesByObj[k] = clonedList
	}
	for k, v := range src.Delegations {
		dst.Delegations[k] = slices.Clone(v)
	}
	for k, v := range src.Caveats {
		dst.Caveats[k] = v.Clone()
	}
	dst.Documents = slices.Clone(src.Documents)
	return dst
}

// Epoch returns the current monotonic policy epoch.
func (s *MemoryStore) Epoch(ctx context.Context) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.epoch, nil
}

// Snapshot returns an immutable point-in-time TenantSnapshot for tenantID.
func (s *MemoryStore) Snapshot(ctx context.Context, tenantID string) (*TenantSnapshot, uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	norm := NormalizeTenant(tenantID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap, ok := s.tenants[norm]
	if !ok {
		return newEmptyTenantSnapshot(norm, s.epoch), s.epoch, nil
	}
	return snap, s.epoch, nil
}

// MutationTx represents an atomic copy-on-write policy mutation transaction on MemoryStore.
// If the callback passed to MemoryStore.Update returns an error, all changes in MutationTx
// are discarded and existing readers never see partial state.
type MutationTx struct {
	nextEpoch uint64
	working   map[string]*TenantSnapshot
	base      map[string]*TenantSnapshot
}

func (tx *MutationTx) tenant(tenantID string) *TenantSnapshot {
	norm := NormalizeTenant(tenantID)
	if snap, ok := tx.working[norm]; ok {
		return snap
	}
	if baseSnap, ok := tx.base[norm]; ok {
		cloned := cloneTenantSnapshot(baseSnap, tx.nextEpoch)
		tx.working[norm] = cloned
		return cloned
	}
	fresh := newEmptyTenantSnapshot(norm, tx.nextEpoch)
	tx.working[norm] = fresh
	return fresh
}

// DefineRole adds or updates a RoleDefinition and verifies that the tenant's role inheritance
// graph remains a valid cycle-free DAG within DefaultMaxHierarchyDepth.
func (tx *MutationTx) DefineRole(role RoleDefinition) error {
	if err := role.Validate(); err != nil {
		return err
	}
	cp := role.Clone()
	snap := tx.tenant(cp.TenantID)
	snap.Roles[cp.Name] = cp
	return validateRoleDAG(snap.Roles, DefaultMaxHierarchyDepth)
}

// DeleteRole removes a role definition from tenantID.
func (tx *MutationTx) DeleteRole(tenantID, roleName string) error {
	snap := tx.tenant(tenantID)
	delete(snap.Roles, strings.TrimSpace(roleName))
	return nil
}

// AssignRole assigns a role to subjectID within tenantID and optional scope.
func (tx *MutationTx) AssignRole(a RoleAssignment) error {
	a.TenantID = NormalizeTenant(a.TenantID)
	a.SubjectID = strings.TrimSpace(a.SubjectID)
	a.Role = strings.TrimSpace(a.Role)
	a.Scope = NormalizeScope(a.Scope)
	if a.SubjectID == "" || a.Role == "" {
		return ErrInvalidInput
	}
	snap := tx.tenant(a.TenantID)
	list := snap.Assignments[a.SubjectID]
	for i, existing := range list {
		if (a.ID != "" && existing.ID == a.ID) || (existing.Role == a.Role && existing.Scope == a.Scope && existing.RevokedAt.IsZero()) {
			list[i] = a
			snap.Assignments[a.SubjectID] = list
			return nil
		}
	}
	snap.Assignments[a.SubjectID] = append(list, a)
	return nil
}

// RevokeRole revokes a role assignment for subjectID in tenantID and scope.
func (tx *MutationTx) RevokeRole(tenantID, subjectID, roleName, scope string, revokedAt time.Time) int {
	snap := tx.tenant(tenantID)
	normScope := NormalizeScope(scope)
	list := snap.Assignments[strings.TrimSpace(subjectID)]
	if revokedAt.IsZero() {
		revokedAt = time.Now().UTC()
	}
	count := 0
	for i := range list {
		if list[i].Role == strings.TrimSpace(roleName) && (scope == "*" || list[i].Scope == normScope) && list[i].RevokedAt.IsZero() {
			list[i].RevokedAt = revokedAt
			count++
		}
	}
	snap.Assignments[strings.TrimSpace(subjectID)] = list
	return count
}

// GrantPermission adds a direct allow or explicit deny PermissionGrant.
func (tx *MutationTx) GrantPermission(g PermissionGrant) error {
	if g.Effect == "" {
		g.Effect = EffectAllow
	}
	if err := g.Validate(); err != nil {
		return err
	}
	g.TenantID = NormalizeTenant(g.TenantID)
	g.SubjectID = strings.TrimSpace(g.SubjectID)
	g.Scope = NormalizeScope(g.Scope)
	snap := tx.tenant(g.TenantID)
	snap.Grants[g.SubjectID] = append(snap.Grants[g.SubjectID], g)
	return nil
}

// RevokePermissionGrant marks matching direct permission grants as revoked.
func (tx *MutationTx) RevokePermissionGrant(tenantID, subjectID, permissionOrID string, revokedAt time.Time) int {
	snap := tx.tenant(tenantID)
	sub := strings.TrimSpace(subjectID)
	target := strings.TrimSpace(permissionOrID)
	if revokedAt.IsZero() {
		revokedAt = time.Now().UTC()
	}
	list := snap.Grants[sub]
	count := 0
	for i := range list {
		if (list[i].ID == target || list[i].Permission == target || target == "*") && list[i].RevokedAt.IsZero() {
			list[i].RevokedAt = revokedAt
			count++
		}
	}
	snap.Grants[sub] = list
	return count
}

// SetRelationSchema registers a RelationSchema for a ResourceType in tenantID.
func (tx *MutationTx) SetRelationSchema(tenantID string, schema RelationSchema) error {
	if strings.TrimSpace(schema.ResourceType) == "" {
		return ErrPolicyMalformed
	}
	for _, perms := range schema.RelationPermissions {
		for _, p := range perms {
			if err := ValidatePattern(p); err != nil {
				return err
			}
		}
	}
	for name, rule := range schema.Relations {
		if strings.TrimSpace(name) == "" {
			return ErrPolicyMalformed
		}
		if err := rule.Validate(0); err != nil {
			return err
		}
	}
	for name, rule := range schema.ComputedPermissions {
		if strings.TrimSpace(name) == "" {
			return ErrPolicyMalformed
		}
		if err := rule.Validate(0); err != nil {
			return err
		}
	}
	snap := tx.tenant(tenantID)
	snap.Schemas[strings.TrimSpace(schema.ResourceType)] = schema.Clone()
	return nil
}

// WriteTuple adds a RelationshipTuple and verifies that parent relations do not form a cycle.
func (tx *MutationTx) WriteTuple(t RelationshipTuple) error {
	if err := t.Validate(); err != nil {
		return err
	}
	t.TenantID = NormalizeTenant(t.TenantID)
	t.CaveatName = strings.TrimSpace(t.CaveatName)
	cp := t.Clone()
	snap := tx.tenant(cp.TenantID)
	objKey := cp.ResourceType + ":" + cp.ResourceID
	list := snap.TuplesByObj[objKey]
	for i, existing := range list {
		if existing.Equal(cp) {
			return nil
		}
		if existing.SameEdge(cp) {
			list[i] = cp
			snap.TuplesByObj[objKey] = list
			return nil
		}
	}
	snap.TuplesByObj[objKey] = append(list, cp)
	if cp.Relation == "parent" {
		if err := detectParentCycle(snap.TuplesByObj, cp.ResourceType, cp.ResourceID, DefaultMaxTraversalSteps); err != nil {
			return err
		}
	}
	return nil
}

// DeleteTuple removes a RelationshipTuple.
func (tx *MutationTx) DeleteTuple(t RelationshipTuple) int {
	t.TenantID = NormalizeTenant(t.TenantID)
	t.CaveatName = strings.TrimSpace(t.CaveatName)
	snap := tx.tenant(t.TenantID)
	objKey := t.ResourceType + ":" + t.ResourceID
	list := snap.TuplesByObj[objKey]
	removed := 0
	filtered := list[:0]
	for _, existing := range list {
		if existing.SameEdge(t) && (t.CaveatName == "" || existing.CaveatName == t.CaveatName) && (t.Condition == "" || existing.Condition == t.Condition) {
			removed++
			continue
		}
		filtered = append(filtered, existing)
	}
	snap.TuplesByObj[objKey] = filtered
	return removed
}

// AddDelegation stores a validated DelegationGrant.
func (tx *MutationTx) AddDelegation(d DelegationGrant) error {
	if d.Depth == 0 {
		d.Depth = 1
	}
	if d.MaxDepth == 0 {
		d.MaxDepth = DefaultMaxDelegationDepth
	}
	if err := d.Validate(); err != nil {
		return err
	}
	d.TenantID = NormalizeTenant(d.TenantID)
	d.Scope = NormalizeScope(d.Scope)
	snap := tx.tenant(d.TenantID)
	snap.Delegations[d.DelegateeID] = append(snap.Delegations[d.DelegateeID], d)
	return nil
}

// RevokeDelegation marks a DelegationGrant (by ID or DelegatorID) as revoked.
func (tx *MutationTx) RevokeDelegation(tenantID, delegateeID, idOrDelegator string, revokedAt time.Time) int {
	snap := tx.tenant(tenantID)
	if revokedAt.IsZero() {
		revokedAt = time.Now().UTC()
	}
	list := snap.Delegations[strings.TrimSpace(delegateeID)]
	count := 0
	for i := range list {
		if (list[i].ID == idOrDelegator || list[i].DelegatorID == idOrDelegator || idOrDelegator == "*") && list[i].RevokedAt.IsZero() {
			list[i].RevokedAt = revokedAt
			count++
		}
	}
	snap.Delegations[strings.TrimSpace(delegateeID)] = list
	return count
}

// SetPolicyDocument validates and stores a declarative PolicyDocument for its tenant.
func (tx *MutationTx) SetPolicyDocument(doc PolicyDocument) error {
	doc.TenantID = NormalizeTenant(doc.TenantID)
	if err := doc.Validate(); err != nil {
		return err
	}
	snap := tx.tenant(doc.TenantID)
	cp := PolicyDocument{
		Version:  doc.Version,
		TenantID: doc.TenantID,
		Rules:    slices.Clone(doc.Rules),
	}
	snap.Documents = []PolicyDocument{cp}
	return nil
}

// Update executes fn inside an atomic copy-on-write transaction. If fn returns nil,
// all modified tenant snapshots are published atomically and the store Epoch increments.
// If fn returns a non-nil error, all modifications are discarded.
func (s *MemoryStore) Update(ctx context.Context, fn func(tx *MutationTx) error) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx := &MutationTx{
		nextEpoch: s.epoch + 1,
		working:   make(map[string]*TenantSnapshot),
		base:      s.tenants,
	}
	if err := fn(tx); err != nil {
		return s.epoch, err
	}
	newTenants := maps.Clone(s.tenants)
	for tenantID, snap := range tx.working {
		snap.Epoch = tx.nextEpoch
		newTenants[tenantID] = snap
	}
	s.tenants = newTenants
	s.epoch = tx.nextEpoch
	return s.epoch, nil
}

func validateRoleDAG(roles map[string]RoleDefinition, maxDepth int) error {
	for roleName := range roles {
		visited := make(map[string]bool, 8)
		if err := walkRoleParents(roles, roleName, visited, 0, maxDepth); err != nil {
			return err
		}
	}
	return nil
}

func walkRoleParents(roles map[string]RoleDefinition, current string, path map[string]bool, depth, maxDepth int) error {
	if depth > maxDepth {
		return ErrDepthExceeded
	}
	if path[current] {
		return fmt.Errorf("%w: role cycle involving %q", ErrCycleDetected, current)
	}
	def, ok := roles[current]
	if !ok {
		return nil
	}
	path[current] = true
	for _, parent := range def.Parents {
		if err := walkRoleParents(roles, parent, path, depth+1, maxDepth); err != nil {
			return err
		}
	}
	delete(path, current)
	return nil
}

func detectParentCycle(tuplesByObj map[string][]RelationshipTuple, startType, startID string, maxSteps int) error {
	startKey := startType + ":" + startID
	visited := map[string]bool{startKey: true}
	queue := []string{startKey}
	steps := 0

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, t := range tuplesByObj[cur] {
			if t.Relation != "parent" {
				continue
			}
			steps++
			if steps > maxSteps {
				return ErrDepthExceeded
			}
			parentKey := t.SubjectType + ":" + t.SubjectID
			if parentKey == startKey || visited[parentKey] {
				return fmt.Errorf("%w: resource parent cycle involving %q", ErrCycleDetected, parentKey)
			}
			visited[parentKey] = true
			queue = append(queue, parentKey)
		}
	}
	return nil
}
