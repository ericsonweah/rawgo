package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// AuditHook is invoked after each authorization Decision. Panics inside AuditHook
// are recovered so observer failures never turn a deny into an allow or crash a server.
type AuditHook func(ctx context.Context, dec Decision)

// PolicyFunc evaluates custom resource or domain authorization logic.
// Returning EffectAllow permits access, EffectDeny explicitly denies access (overriding
// role/rebac grants), and EffectAbstain defers to subsequent evaluation stages.
type PolicyFunc func(ctx context.Context, req Request) (effect Effect, ruleName string, err error)

// Config configures an access Engine.
type Config struct {
	Store                          Store
	SuperAdminRole                 string
	SuperAdminBypassesExplicitDeny bool
	MaxHierarchyDepth              int
	MaxTraversalSteps              int
	MaxDelegationDepth             int
	EnableCache                    bool
	CacheMaxEntries                int
	CacheTTL                       time.Duration
	DisableLeopardIndex            bool
	AuditHook                      AuditHook
	Clock                          func() time.Time
}

// DefaultConfig returns production-safe defaults for Engine.
func DefaultConfig() Config {
	return Config{
		Store:              NewMemoryStore(),
		MaxHierarchyDepth:  DefaultMaxHierarchyDepth,
		MaxTraversalSteps:  DefaultMaxTraversalSteps,
		MaxDelegationDepth: DefaultMaxDelegationDepth,
		EnableCache:        true,
		CacheMaxEntries:    8192,
		CacheTTL:           5 * time.Minute,
		Clock:              func() time.Time { return time.Now().UTC() },
	}
}

// CacheStats reports decision cache hit, miss, and eviction counters.
type CacheStats struct {
	Hits      uint64 `json:"hits"`
	Misses    uint64 `json:"misses"`
	Evictions uint64 `json:"evictions"`
}

const numCacheShards = 16

type cacheEntry struct {
	decision  Decision
	expiresAt time.Time
}

type cacheShard struct {
	mu      sync.RWMutex
	entries map[string]cacheEntry
	maxSize int
}

type decisionCache struct {
	shards    [numCacheShards]cacheShard
	ttl       time.Duration
	hits      atomic.Uint64
	misses    atomic.Uint64
	evictions atomic.Uint64
}

func newDecisionCache(maxEntries int, ttl time.Duration) *decisionCache {
	if maxEntries <= 0 {
		maxEntries = 8192
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	perShard := maxEntries / numCacheShards
	if perShard < 16 {
		perShard = 16
	}
	dc := &decisionCache{ttl: ttl}
	for i := 0; i < numCacheShards; i++ {
		dc.shards[i] = cacheShard{
			entries: make(map[string]cacheEntry, perShard),
			maxSize: perShard,
		}
	}
	return dc
}

func fnv32aBytes(key []byte) uint32 {
	const offset32 = 2166136261
	const prime32 = 16777619
	h := uint32(offset32)
	for _, b := range key {
		h ^= uint32(b)
		h *= prime32
	}
	return h
}

func (dc *decisionCache) shardForBytes(key []byte) *cacheShard {
	return &dc.shards[fnv32aBytes(key)%numCacheShards]
}

func (dc *decisionCache) getBytes(key []byte, now time.Time) (Decision, bool) {
	sh := dc.shardForBytes(key)
	sh.mu.RLock()
	entry, ok := sh.entries[string(key)]
	sh.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		dc.misses.Add(1)
		return Decision{}, false
	}
	dc.hits.Add(1)
	dec := entry.decision
	dec.Cached = true
	dec.EvaluatedAt = now
	return dec, true
}

func (dc *decisionCache) putBytes(key []byte, dec Decision, now time.Time) {
	if dec.Err != nil && !errors.Is(dec.Err, ErrAccessDenied) {
		return
	}
	if dec.Effect == EffectError {
		return
	}
	sh := dc.shardForBytes(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()

	if len(sh.entries) >= sh.maxSize {
		// Evict expired first; if still full, evict a quarter of entries.
		for k, v := range sh.entries {
			if !now.Before(v.expiresAt) {
				delete(sh.entries, k)
				dc.evictions.Add(1)
			}
		}
		if len(sh.entries) >= sh.maxSize {
			removed := 0
			target := sh.maxSize / 4
			if target < 1 {
				target = 1
			}
			for k := range sh.entries {
				delete(sh.entries, k)
				dc.evictions.Add(1)
				removed++
				if removed >= target {
					break
				}
			}
		}
	}
	cp := dec
	cp.Cached = false
	sh.entries[string(key)] = cacheEntry{
		decision:  cp,
		expiresAt: now.Add(dc.ttl),
	}
}

func (dc *decisionCache) purgeAll() {
	for i := 0; i < numCacheShards; i++ {
		sh := &dc.shards[i]
		sh.mu.Lock()
		clear(sh.entries)
		sh.mu.Unlock()
	}
}

// Engine evaluates authorization requests across RBAC, ABAC, ownership, ReBAC,
// resource hierarchies, and constrained delegation.
type Engine struct {
	cfg   Config
	store Store
	cache *decisionCache

	hasPolicies  atomic.Bool
	hasCaveats   atomic.Bool
	hasOwners    atomic.Bool
	mu           sync.RWMutex
	policies     map[string]PolicyFunc          // "resourceType|action" -> PolicyFunc
	ownerActions map[string]map[string]struct{} // resourceType -> set of action patterns
	caveats      map[string]CaveatDefinition    // caveatName -> compiled CaveatDefinition
}

// NewEngine constructs an Engine from cfg.
func NewEngine(cfg Config) *Engine {
	if cfg.Store == nil {
		cfg.Store = NewMemoryStore()
	}
	if cfg.MaxHierarchyDepth <= 0 {
		cfg.MaxHierarchyDepth = DefaultMaxHierarchyDepth
	}
	if cfg.MaxTraversalSteps <= 0 {
		cfg.MaxTraversalSteps = DefaultMaxTraversalSteps
	}
	if cfg.MaxDelegationDepth <= 0 {
		cfg.MaxDelegationDepth = DefaultMaxDelegationDepth
	}
	if cfg.Clock == nil {
		cfg.Clock = func() time.Time { return time.Now().UTC() }
	}
	var dc *decisionCache
	if cfg.EnableCache {
		dc = newDecisionCache(cfg.CacheMaxEntries, cfg.CacheTTL)
	}
	return &Engine{
		cfg:          cfg,
		store:        cfg.Store,
		cache:        dc,
		policies:     make(map[string]PolicyFunc),
		ownerActions: make(map[string]map[string]struct{}),
		caveats:      make(map[string]CaveatDefinition),
	}
}

// DefaultEngine creates an Engine with DefaultConfig() (including EnableCache: true).
func DefaultEngine() *Engine {
	return NewEngine(DefaultConfig())
}

// Store returns the underlying policy Store.
func (e *Engine) Store() Store {
	return e.store
}

// CacheStats returns the current decision cache counters.
func (e *Engine) CacheStats() CacheStats {
	if e.cache == nil {
		return CacheStats{}
	}
	return CacheStats{
		Hits:      e.cache.hits.Load(),
		Misses:    e.cache.misses.Load(),
		Evictions: e.cache.evictions.Load(),
	}
}

// PurgeCache clears all cached decisions immediately.
func (e *Engine) PurgeCache() {
	if e.cache != nil {
		e.cache.purgeAll()
	}
}

// RegisterPolicy registers a custom PolicyFunc for resourceType and action.
// Use resourceType "*" or action "*" to apply across resource types or actions.
func (e *Engine) RegisterPolicy(resourceType, action string, fn PolicyFunc) {
	if fn == nil {
		return
	}
	rt := strings.TrimSpace(resourceType)
	if rt == "" {
		rt = "*"
	}
	act := strings.TrimSpace(action)
	if act == "" {
		act = "*"
	}
	e.mu.Lock()
	e.policies[rt+"|"+act] = fn
	e.hasPolicies.Store(true)
	e.mu.Unlock()
	e.PurgeCache()
}

// RegisterBoolPolicy registers a boolean predicate policy for resourceType and action.
// When fn returns true, EffectAllow is returned; when false, EffectAbstain is returned so
// other grants (or default deny) can still be evaluated.
func (e *Engine) RegisterBoolPolicy(resourceType, action string, ruleName string, fn func(ctx context.Context, req Request) bool) {
	if ruleName == "" {
		ruleName = "policy:" + resourceType + ":" + action
	}
	e.RegisterPolicy(resourceType, action, func(ctx context.Context, req Request) (Effect, string, error) {
		if fn(ctx, req) {
			return EffectAllow, ruleName, nil
		}
		return EffectAbstain, "", nil
	})
}

// AllowOwnerActions declares that whenever Subject.ID == Resource.OwnerID (both non-empty
// and within the same tenant), the specified action patterns are permitted on resourceType.
func (e *Engine) AllowOwnerActions(resourceType string, actions ...string) error {
	rt := strings.TrimSpace(resourceType)
	if rt == "" {
		return ErrInvalidInput
	}
	for _, a := range actions {
		if err := ValidatePattern(a); err != nil {
			return err
		}
	}
	e.mu.Lock()
	set := e.ownerActions[rt]
	if set == nil {
		set = make(map[string]struct{}, len(actions))
		e.ownerActions[rt] = set
	}
	for _, a := range actions {
		set[strings.TrimSpace(a)] = struct{}{}
	}
	e.mu.Unlock()
	e.PurgeCache()
	return nil
}

type transactionalStore interface {
	Update(ctx context.Context, fn func(tx *MutationTx) error) (uint64, error)
}

// Transact executes an atomic mutation batch on the underlying Store (such as MemoryStore or FileStore).
func (e *Engine) Transact(ctx context.Context, fn func(tx *MutationTx) error) error {
	ts, ok := e.store.(transactionalStore)
	if !ok {
		return ErrStoreUnavailable
	}
	_, err := ts.Update(ctx, fn)
	return err
}

// DefineRole adds or updates a RoleDefinition in the Engine's MemoryStore.
func (e *Engine) DefineRole(ctx context.Context, role RoleDefinition) error {
	return e.Transact(ctx, func(tx *MutationTx) error {
		return tx.DefineRole(role)
	})
}

// AssignRole assigns a role to a subject in the Engine's MemoryStore.
func (e *Engine) AssignRole(ctx context.Context, a RoleAssignment) error {
	return e.Transact(ctx, func(tx *MutationTx) error {
		return tx.AssignRole(a)
	})
}

// RevokeRole revokes a role assignment in the Engine's MemoryStore.
func (e *Engine) RevokeRole(ctx context.Context, tenantID, subjectID, roleName, scope string) error {
	return e.Transact(ctx, func(tx *MutationTx) error {
		tx.RevokeRole(tenantID, subjectID, roleName, scope, e.now(time.Time{}))
		return nil
	})
}

// GrantPermission adds a direct allow or explicit deny PermissionGrant.
func (e *Engine) GrantPermission(ctx context.Context, g PermissionGrant) error {
	return e.Transact(ctx, func(tx *MutationTx) error {
		return tx.GrantPermission(g)
	})
}

// RevokePermission revokes a direct PermissionGrant by ID or permission pattern.
func (e *Engine) RevokePermission(ctx context.Context, tenantID, subjectID, permissionOrID string) error {
	return e.Transact(ctx, func(tx *MutationTx) error {
		tx.RevokePermissionGrant(tenantID, subjectID, permissionOrID, e.now(time.Time{}))
		return nil
	})
}

// SetRelationSchema configures ReBAC relation-to-permission mappings and parent relations for a resource type.
func (e *Engine) SetRelationSchema(ctx context.Context, tenantID string, schema RelationSchema) error {
	return e.Transact(ctx, func(tx *MutationTx) error {
		return tx.SetRelationSchema(tenantID, schema)
	})
}

// WriteTuple writes a ReBAC / hierarchy RelationshipTuple.
func (e *Engine) WriteTuple(ctx context.Context, t RelationshipTuple) error {
	return e.Transact(ctx, func(tx *MutationTx) error {
		return tx.WriteTuple(t)
	})
}

// DeleteTuple removes a RelationshipTuple.
func (e *Engine) DeleteTuple(ctx context.Context, t RelationshipTuple) error {
	return e.Transact(ctx, func(tx *MutationTx) error {
		tx.DeleteTuple(t)
		return nil
	})
}

// Delegate validates and stores a constrained DelegationGrant.
// It verifies before persisting that DelegatorID currently possesses every permission
// in d.Permissions within d.TenantID, d.Scope, and d.ResourceType/d.ResourceID.
func (e *Engine) Delegate(ctx context.Context, d DelegationGrant) error {
	if d.Depth == 0 {
		d.Depth = 1
	}
	if d.MaxDepth == 0 {
		d.MaxDepth = e.cfg.MaxDelegationDepth
	}
	if err := d.Validate(); err != nil {
		return err
	}
	now := e.now(d.CreatedAt)
	if !d.IsActiveAt(now) {
		return ErrGrantExpired
	}
	tenantID := NormalizeTenant(d.TenantID)
	for _, perm := range d.Permissions {
		checkReq := Request{
			Subject: Subject{
				ID:       d.DelegatorID,
				TenantID: tenantID,
			},
			Action: perm,
			Resource: Resource{
				Type:     d.ResourceType,
				ID:       d.ResourceID,
				TenantID: tenantID,
				Scope:    d.Scope,
			},
			TenantID: tenantID,
			Scope:    d.Scope,
			At:       now,
		}
		dec := e.evaluateInternal(ctx, checkReq, d.Depth-1)
		if !dec.Allowed {
			return fmt.Errorf("%w: delegator %q does not hold permission %q in scope %q",
				ErrDelegationInvalid, d.DelegatorID, perm, d.Scope)
		}
	}
	return e.Transact(ctx, func(tx *MutationTx) error {
		return tx.AddDelegation(d)
	})
}

// RevokeDelegation revokes a DelegationGrant for delegateeID by delegation ID or delegator ID.
func (e *Engine) RevokeDelegation(ctx context.Context, tenantID, delegateeID, idOrDelegator string) error {
	return e.Transact(ctx, func(tx *MutationTx) error {
		tx.RevokeDelegation(tenantID, delegateeID, idOrDelegator, e.now(time.Time{}))
		return nil
	})
}

// SetPolicyDocument validates and stores a declarative PolicyDocument.
func (e *Engine) SetPolicyDocument(ctx context.Context, doc PolicyDocument) error {
	return e.Transact(ctx, func(tx *MutationTx) error {
		return tx.SetPolicyDocument(doc)
	})
}

func (e *Engine) now(override time.Time) time.Time {
	if !override.IsZero() {
		return override.UTC()
	}
	return e.cfg.Clock().UTC()
}

// Can is a convenience helper reporting whether subj is permitted to perform action on res.
func (e *Engine) Can(ctx context.Context, subj Subject, action string, res Resource) bool {
	return e.Evaluate(ctx, Request{
		Subject:  subj,
		Action:   action,
		Resource: res,
	}).Allowed
}

// Authorize evaluates req and returns nil when Allowed is true, or a descriptive sentinel error when denied.
func (e *Engine) Authorize(ctx context.Context, req Request) error {
	dec := e.Evaluate(ctx, req)
	if dec.Allowed {
		return nil
	}
	if dec.Err != nil {
		return dec.Err
	}
	switch dec.Reason {
	case ReasonDeniedUnauthenticated:
		return ErrUnauthenticated
	case ReasonDeniedByTenantMismatch:
		return ErrTenantMismatch
	case ReasonDeniedByScopeConstraint:
		return ErrScopeMismatch
	default:
		return ErrAccessDenied
	}
}

// Evaluate performs a full authorization decision for req, invoking any configured AuditHook.
func (e *Engine) Evaluate(ctx context.Context, req Request) Decision {
	dec := e.evaluateInternal(ctx, req, 0)
	if e.cfg.AuditHook != nil {
		func() {
			defer func() { _ = recover() }()
			e.cfg.AuditHook(ctx, dec)
		}()
	}
	return dec
}

// EvaluateBatch evaluates a slice of Requests and returns their corresponding Decisions in order.
func (e *Engine) EvaluateBatch(ctx context.Context, reqs []Request) ([]Decision, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]Decision, len(reqs))
	for i := range reqs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out[i] = e.Evaluate(ctx, reqs[i])
	}
	return out, nil
}

// FilterAuthorized filters items, returning a new slice containing only the elements
// for which subj is authorized to perform action. If an underlying store or context error
// occurs during evaluation, FilterAuthorized fails closed and returns (nil, err).
func FilterAuthorized[T any](ctx context.Context, eng *Engine, subj Subject, action string, items []T, toResource func(T) Resource) ([]T, error) {
	if eng == nil || toResource == nil {
		return nil, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]T, 0, len(items))
	for _, item := range items {
		res := toResource(item)
		dec := eng.Evaluate(ctx, Request{
			Subject:  subj,
			Action:   action,
			Resource: res,
		})
		if dec.Err != nil && !errors.Is(dec.Err, ErrAccessDenied) && !errors.Is(dec.Err, ErrTenantMismatch) && !errors.Is(dec.Err, ErrScopeMismatch) {
			return nil, dec.Err
		}
		if dec.Allowed {
			out = append(out, item)
		}
	}
	return out, nil
}

func (e *Engine) evaluateInternal(ctx context.Context, req Request, delegationDepth int) Decision {
	now := e.now(req.At)
	targetTenant := req.TargetTenant()
	targetScope := req.TargetScope()
	subjID := strings.TrimSpace(req.Subject.ID)
	act := strings.TrimSpace(req.Action)

	baseDec := Decision{
		SubjectID:    subjID,
		Action:       act,
		ResourceType: strings.TrimSpace(req.Resource.Type),
		ResourceID:   strings.TrimSpace(req.Resource.ID),
		TenantID:     targetTenant,
		Scope:        targetScope,
		EvaluatedAt:  now,
	}

	// 1. Context cancellation & input validation (fail closed).
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		baseDec.Effect = EffectError
		baseDec.Reason = ReasonEvaluationError
		baseDec.Err = err
		return baseDec
	}
	if subjID == "" {
		baseDec.Effect = EffectDeny
		baseDec.Reason = ReasonDeniedUnauthenticated
		baseDec.Err = ErrUnauthenticated
		return baseDec
	}
	if act == "" || ValidatePattern(act) != nil {
		baseDec.Effect = EffectError
		baseDec.Reason = ReasonEvaluationError
		baseDec.Err = ErrInvalidInput
		return baseDec
	}

	// 2. Tenant boundary enforcement (fail closed on cross-tenant access).
	subjTenant := NormalizeTenant(req.Subject.TenantID)
	if subjTenant != targetTenant {
		baseDec.Effect = EffectDeny
		baseDec.Reason = ReasonDeniedByTenantMismatch
		baseDec.Err = ErrTenantMismatch
		return baseDec
	}
	if resTenant := strings.TrimSpace(req.Resource.TenantID); resTenant != "" && NormalizeTenant(resTenant) != targetTenant {
		baseDec.Effect = EffectDeny
		baseDec.Reason = ReasonDeniedByTenantMismatch
		baseDec.Err = ErrTenantMismatch
		return baseDec
	}

	// 3. Token / session scope ceiling enforcement.
	if req.Subject.ConstrainByScopes {
		scopeMatched := false
		for _, sc := range req.Subject.Scopes {
			if MatchPermission(sc, act) || (baseDec.ResourceType != "" && MatchPermission(sc, baseDec.ResourceType+":"+act)) {
				scopeMatched = true
				break
			}
		}
		if !scopeMatched {
			baseDec.Effect = EffectDeny
			baseDec.Reason = ReasonDeniedByScopeConstraint
			baseDec.Err = ErrScopeMismatch
			return baseDec
		}
	}

	// Load immutable tenant snapshot from Store.
	snap, epoch, err := e.store.Snapshot(ctx, targetTenant)
	if err != nil || snap == nil {
		baseDec.Effect = EffectError
		baseDec.Reason = ReasonEvaluationError
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			baseDec.Err = err
		} else {
			baseDec.Err = fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		return baseDec
	}
	baseDec.PolicyEpoch = epoch

	// Check DecisionCache if eligible (using stack buffer so cached hits allocate 0 B/op).
	var keyScratch [256]byte
	cacheKey, cacheable := e.appendCacheKey(keyScratch[:0], req, snap, epoch, delegationDepth)
	if cacheable && e.cache != nil {
		if cachedDec, ok := e.cache.getBytes(cacheKey, now); ok {
			return cachedDec
		}
	}

	// Collect effective roles for Subject in targetScope (zero-alloc stack fast-path for role trees <= 8 roles).
	var roleStack [8]string
	var depthStack [8]int
	effectiveRoles := roleStack[:0]
	depths := depthStack[:0]
	needFullDAG := false
	for _, r := range req.Subject.Roles {
		rn := strings.TrimSpace(r)
		if rn != "" && !slices.Contains(effectiveRoles, rn) {
			if len(effectiveRoles) >= len(roleStack) {
				needFullDAG = true
				break
			}
			effectiveRoles = append(effectiveRoles, rn)
			depths = append(depths, 0)
		}
	}
	if !needFullDAG {
		for _, assign := range snap.Assignments[subjID] {
			if assign.IsActiveAt(now) && MatchScope(assign.Scope, targetScope) {
				if !slices.Contains(effectiveRoles, assign.Role) {
					if len(effectiveRoles) >= len(roleStack) {
						needFullDAG = true
						break
					}
					effectiveRoles = append(effectiveRoles, assign.Role)
					depths = append(depths, 0)
				}
			}
		}
	}
	for idx := 0; !needFullDAG && idx < len(effectiveRoles); idx++ {
		def, ok := snap.Roles[effectiveRoles[idx]]
		if !ok || len(def.Parents) == 0 {
			continue
		}
		nextDepth := depths[idx] + 1
		if nextDepth > e.cfg.MaxHierarchyDepth {
			needFullDAG = true
			break
		}
		for _, parent := range def.Parents {
			if slices.Contains(effectiveRoles, parent) || len(effectiveRoles) >= len(roleStack) {
				needFullDAG = true
				break
			}
			effectiveRoles = append(effectiveRoles, parent)
			depths = append(depths, nextDepth)
		}
	}
	var roleErr error
	if needFullDAG {
		effectiveRoles, roleErr = collectEffectiveRoles(snap, req.Subject, targetScope, now, e.cfg.MaxHierarchyDepth)
	}
	if roleErr != nil {
		baseDec.Effect = EffectError
		baseDec.Reason = ReasonEvaluationError
		baseDec.Err = roleErr
		return baseDec
	}

	// 4. Explicit Deny Precedence (Deny-Overrides):
	//    4a. Direct explicit deny grants on Subject
	for _, g := range snap.Grants[subjID] {
		if g.Effect == EffectDeny && g.IsActiveAt(now) &&
			MatchScope(g.Scope, targetScope) &&
			matchResourceTarget(g.ResourceType, g.ResourceID, baseDec.ResourceType, baseDec.ResourceID) &&
			MatchPermission(g.Permission, act) {
			baseDec.Effect = EffectDeny
			baseDec.Reason = ReasonDeniedByExplicitRule
			baseDec.MatchedRule = "grant:deny:" + g.Permission
			e.maybeCache(cacheable, cacheKey, baseDec, now)
			return baseDec
		}
	}
	//    4b. Explicit DenyPermissions on any active role
	for _, roleName := range effectiveRoles {
		if def, ok := snap.Roles[roleName]; ok {
			for _, dp := range def.DenyPermissions {
				if MatchPermission(dp, act) {
					baseDec.Effect = EffectDeny
					baseDec.Reason = ReasonDeniedByExplicitRule
					baseDec.MatchedRule = "role:deny:" + roleName + ":" + dp
					e.maybeCache(cacheable, cacheKey, baseDec, now)
					return baseDec
				}
			}
		}
	}
	//    4c. Explicit Deny rules in declarative PolicyDocuments
	for _, doc := range snap.Documents {
		for _, rule := range doc.Rules {
			if rule.Effect == EffectDeny && matchDeclarativeRule(rule, req, effectiveRoles, act, baseDec.ResourceType, targetScope) {
				baseDec.Effect = EffectDeny
				baseDec.Reason = ReasonDeniedByExplicitRule
				baseDec.MatchedRule = "policy_rule:deny:" + rule.ID
				e.maybeCache(cacheable, cacheKey, baseDec, now)
				return baseDec
			}
		}
	}

	//    4d. Registered custom PolicyFunc returning EffectDeny (or EffectError)
	policyEff, policyRule, policyErr := e.evaluateCustomPolicies(ctx, req, baseDec.ResourceType, act)
	if policyErr != nil {
		baseDec.Effect = EffectError
		baseDec.Reason = ReasonEvaluationError
		baseDec.Err = fmt.Errorf("%w: %v", ErrEvaluationFailed, policyErr)
		return baseDec
	}
	if policyEff == EffectDeny {
		baseDec.Effect = EffectDeny
		baseDec.Reason = ReasonDeniedByPolicy
		baseDec.MatchedRule = policyRule
		return baseDec
	}

	// 5. Audited Super-Admin Override.
	if e.cfg.SuperAdminRole != "" && slices.Contains(effectiveRoles, e.cfg.SuperAdminRole) {
		baseDec.Allowed = true
		baseDec.Effect = EffectAllow
		baseDec.Reason = ReasonAllowedBySuperAdmin
		baseDec.MatchedRule = "superadmin:" + e.cfg.SuperAdminRole
		e.maybeCache(cacheable, cacheKey, baseDec, now)
		return baseDec
	}

	// 6. Custom PolicyFunc EffectAllow & First-Class Resource Ownership.
	if policyEff == EffectAllow {
		baseDec.Allowed = true
		baseDec.Effect = EffectAllow
		baseDec.Reason = ReasonAllowedByPolicy
		baseDec.MatchedRule = policyRule
		return baseDec
	}
	if req.Resource.OwnerID != "" && req.Resource.OwnerID == subjID {
		if matchedOwnerPattern := e.matchesOwnerAction(baseDec.ResourceType, act); matchedOwnerPattern != "" {
			baseDec.Allowed = true
			baseDec.Effect = EffectAllow
			baseDec.Reason = ReasonAllowedByOwnership
			baseDec.MatchedRule = "owner:" + baseDec.ResourceType + ":" + matchedOwnerPattern
			e.maybeCache(cacheable, cacheKey, baseDec, now)
			return baseDec
		}
	}

	// 7. Direct Permission Grants (Subject.Permissions + Store PermissionGrants) & Declarative Allow Rules.
	for _, sp := range req.Subject.Permissions {
		if MatchPermission(sp, act) {
			baseDec.Allowed = true
			baseDec.Effect = EffectAllow
			baseDec.Reason = ReasonAllowedByDirectGrant
			baseDec.MatchedRule = "subject_perm:" + sp
			e.maybeCache(cacheable, cacheKey, baseDec, now)
			return baseDec
		}
	}
	for _, g := range snap.Grants[subjID] {
		if g.Effect == EffectAllow && g.IsActiveAt(now) &&
			MatchScope(g.Scope, targetScope) &&
			matchResourceTarget(g.ResourceType, g.ResourceID, baseDec.ResourceType, baseDec.ResourceID) &&
			MatchPermission(g.Permission, act) {
			baseDec.Allowed = true
			baseDec.Effect = EffectAllow
			baseDec.Reason = ReasonAllowedByDirectGrant
			baseDec.MatchedRule = "grant:allow:" + g.Permission
			e.maybeCache(cacheable, cacheKey, baseDec, now)
			return baseDec
		}
	}
	for _, doc := range snap.Documents {
		for _, rule := range doc.Rules {
			if rule.Effect == EffectAllow && matchDeclarativeRule(rule, req, effectiveRoles, act, baseDec.ResourceType, targetScope) {
				baseDec.Allowed = true
				baseDec.Effect = EffectAllow
				baseDec.Reason = ReasonAllowedByPolicy
				baseDec.MatchedRule = "policy_rule:allow:" + rule.ID
				e.maybeCache(cacheable, cacheKey, baseDec, now)
				return baseDec
			}
		}
	}

	// 8. Scoped RBAC (with bounded role inheritance DAG).
	for _, roleName := range effectiveRoles {
		if def, ok := snap.Roles[roleName]; ok {
			for _, perm := range def.Permissions {
				if MatchPermission(perm, act) {
					baseDec.Allowed = true
					baseDec.Effect = EffectAllow
					baseDec.Reason = ReasonAllowedByRole
					baseDec.MatchedRule = "role:" + roleName + ":" + perm
					e.maybeCache(cacheable, cacheKey, baseDec, now)
					return baseDec
				}
			}
		}
	}

	// 9. Relationship-Based Access Control (ReBAC) & Resource Parent Hierarchy (with Caveats & Leopard index).
	if baseDec.ResourceType != "" && baseDec.ResourceID != "" {
		rebacRule, rebacErr := e.evaluateReBACWithCaveats(snap, req, subjID, effectiveRoles, act, now)
		if rebacErr != nil {
			baseDec.Effect = EffectError
			baseDec.Reason = ReasonEvaluationError
			baseDec.Err = rebacErr
			return baseDec
		}
		if rebacRule != "" {
			baseDec.Allowed = true
			baseDec.Effect = EffectAllow
			baseDec.Reason = ReasonAllowedByReBAC
			baseDec.MatchedRule = rebacRule
			e.maybeCache(cacheable, cacheKey, baseDec, now)
			return baseDec
		}
	}

	// 10. Constrained Temporary Delegation (verifies delegator STILL holds the permission).
	if delegationDepth < e.cfg.MaxDelegationDepth {
		for _, del := range snap.Delegations[subjID] {
			if !del.IsActiveAt(now) {
				continue
			}
			if delegationDepth+del.Depth > e.cfg.MaxDelegationDepth || (del.MaxDepth > 0 && delegationDepth+1 > del.MaxDepth) {
				continue
			}
			if !MatchScope(del.Scope, targetScope) ||
				!matchResourceTarget(del.ResourceType, del.ResourceID, baseDec.ResourceType, baseDec.ResourceID) {
				continue
			}
			permMatched := ""
			for _, p := range del.Permissions {
				if MatchPermission(p, act) {
					permMatched = p
					break
				}
			}
			if permMatched == "" {
				continue
			}
			// Re-verify live delegator authority!
			delegatorReq := Request{
				Subject: Subject{
					ID:       del.DelegatorID,
					TenantID: targetTenant,
				},
				Action:   act,
				Resource: req.Resource,
				TenantID: targetTenant,
				Scope:    targetScope,
				At:       now,
			}
			delegatorDec := e.evaluateInternal(ctx, delegatorReq, delegationDepth+del.Depth)
			if delegatorDec.Allowed {
				baseDec.Allowed = true
				baseDec.Effect = EffectAllow
				baseDec.Reason = ReasonAllowedByDelegation
				baseDec.MatchedRule = "delegation:" + del.DelegatorID + "->" + subjID + ":" + permMatched
				return baseDec
			}
		}
	}

	// 11. Default Deny.
	baseDec.Allowed = false
	baseDec.Effect = EffectDeny
	baseDec.Reason = ReasonDeniedByDefault
	baseDec.Err = ErrAccessDenied
	e.maybeCache(cacheable, cacheKey, baseDec, now)
	return baseDec
}

func (e *Engine) maybeCache(cacheable bool, key []byte, dec Decision, now time.Time) {
	if cacheable && e.cache != nil && len(key) > 0 && (dec.Err == nil || errors.Is(dec.Err, ErrAccessDenied)) {
		e.cache.putBytes(key, dec, now)
	}
}

func (e *Engine) appendCacheKey(dst []byte, req Request, snap *TenantSnapshot, epoch uint64, delegationDepth int) ([]byte, bool) {
	if e.cache == nil || delegationDepth > 0 {
		return nil, false
	}
	if req.Resource.Value != nil || len(req.Subject.Attributes) > 0 || len(req.Resource.Attributes) > 0 || len(req.Context) > 0 || len(req.Environment) > 0 {
		return nil, false
	}
	if len(snap.Caveats) > 0 || e.hasRegisteredCaveats() {
		return nil, false
	}
	rt := strings.TrimSpace(req.Resource.Type)
	act := strings.TrimSpace(req.Action)
	if e.hasCustomPolicy(rt, act) {
		return nil, false
	}
	subjID := strings.TrimSpace(req.Subject.ID)
	// Disable caching if subject has time-bounded assignments, grants, or delegations.
	for _, a := range snap.Assignments[subjID] {
		if !a.ExpiresAt.IsZero() || !a.NotBefore.IsZero() {
			return nil, false
		}
	}
	for _, g := range snap.Grants[subjID] {
		if !g.ExpiresAt.IsZero() || !g.NotBefore.IsZero() {
			return nil, false
		}
	}
	if len(snap.Delegations[subjID]) > 0 {
		return nil, false
	}

	dst = strconv.AppendUint(dst, epoch, 10)
	dst = append(dst, '|')
	dst = append(dst, req.TargetTenant()...)
	dst = append(dst, '|')
	dst = append(dst, req.TargetScope()...)
	dst = append(dst, '|')
	dst = append(dst, subjID...)
	dst = append(dst, '|')
	for _, r := range req.Subject.Roles {
		dst = append(dst, r...)
		dst = append(dst, ',')
	}
	dst = append(dst, '|')
	for _, p := range req.Subject.Permissions {
		dst = append(dst, p...)
		dst = append(dst, ',')
	}
	dst = append(dst, '|')
	if req.Subject.ConstrainByScopes {
		dst = append(dst, '1')
		for _, s := range req.Subject.Scopes {
			dst = append(dst, s...)
			dst = append(dst, ',')
		}
	}
	dst = append(dst, '|')
	dst = append(dst, act...)
	dst = append(dst, '|')
	dst = append(dst, rt...)
	dst = append(dst, ':')
	dst = append(dst, strings.TrimSpace(req.Resource.ID)...)
	dst = append(dst, '|')
	dst = append(dst, strings.TrimSpace(req.Resource.OwnerID)...)
	dst = append(dst, '|')
	dst = append(dst, strings.TrimSpace(req.Resource.ParentType)...)
	dst = append(dst, ':')
	dst = append(dst, strings.TrimSpace(req.Resource.ParentID)...)
	return dst, true
}

func (e *Engine) hasCustomPolicy(resourceType, action string) bool {
	if !e.hasPolicies.Load() {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if len(e.policies) == 0 {
		return false
	}
	for _, key := range [4]string{
		resourceType + "|" + action,
		resourceType + "|*",
		"*|" + action,
		"*|*",
	} {
		if _, ok := e.policies[key]; ok {
			return true
		}
	}
	return false
}

func (e *Engine) evaluateCustomPolicies(ctx context.Context, req Request, resourceType, action string) (Effect, string, error) {
	if !e.hasPolicies.Load() {
		return EffectAbstain, "", nil
	}
	e.mu.RLock()
	var fnBuf [4]PolicyFunc
	fns := fnBuf[:0]
	for _, key := range [4]string{
		resourceType + "|" + action,
		resourceType + "|*",
		"*|" + action,
		"*|*",
	} {
		if fn, ok := e.policies[key]; ok {
			fns = append(fns, fn)
		}
	}
	e.mu.RUnlock()

	var allowRule string
	for _, fn := range fns {
		eff, rule, err := fn(ctx, req)
		if err != nil {
			return EffectError, "", err
		}
		if eff == EffectDeny {
			if rule == "" {
				rule = "custom_policy:deny"
			}
			return EffectDeny, rule, nil
		}
		if eff == EffectAllow && allowRule == "" {
			if rule == "" {
				rule = "custom_policy:allow"
			}
			allowRule = rule
		}
	}
	if allowRule != "" {
		return EffectAllow, allowRule, nil
	}
	return EffectAbstain, "", nil
}

func (e *Engine) matchesOwnerAction(resourceType, action string) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, rt := range []string{resourceType, "*"} {
		if patterns, ok := e.ownerActions[rt]; ok {
			for pat := range patterns {
				if MatchPermission(pat, action) {
					return pat
				}
			}
		}
	}
	return ""
}

func collectEffectiveRoles(snap *TenantSnapshot, subj Subject, targetScope string, now time.Time, maxDepth int) ([]string, error) {
	return collectEffectiveRolesInto(make([]string, 0, len(subj.Roles)+2), snap, subj, targetScope, now, maxDepth)
}

func collectEffectiveRolesInto(dst []string, snap *TenantSnapshot, subj Subject, targetScope string, now time.Time, maxDepth int) ([]string, error) {
	for _, r := range subj.Roles {
		rn := strings.TrimSpace(r)
		if rn != "" && !slices.Contains(dst, rn) {
			dst = append(dst, rn)
		}
	}
	for _, assign := range snap.Assignments[strings.TrimSpace(subj.ID)] {
		if assign.IsActiveAt(now) && MatchScope(assign.Scope, targetScope) {
			if !slices.Contains(dst, assign.Role) {
				dst = append(dst, assign.Role)
			}
		}
	}
	if len(dst) == 0 {
		return dst, nil
	}

	// Zero-allocation fast path when none of the seed roles inherit parent roles.
	hasParents := false
	for _, r := range dst {
		if def, ok := snap.Roles[r]; ok && len(def.Parents) > 0 {
			hasParents = true
			break
		}
	}
	if !hasParents {
		return dst, nil
	}

	var seedStack [8]string
	seeds := append(seedStack[:0], dst...)
	effective := make([]string, 0, len(seeds)*2)
	var pathStack [16]string
	for _, r := range seeds {
		var err error
		effective, err = expandRoleDAG(effective, pathStack[:0], snap, r, 0, maxDepth)
		if err != nil {
			return nil, err
		}
	}
	return effective, nil
}

func expandRoleDAG(effective, path []string, snap *TenantSnapshot, roleName string, depth, maxDepth int) ([]string, error) {
	if depth > maxDepth {
		return effective, ErrDepthExceeded
	}
	if slices.Contains(path, roleName) {
		return effective, ErrCycleDetected
	}
	if !slices.Contains(effective, roleName) {
		effective = append(effective, roleName)
	}
	def, ok := snap.Roles[roleName]
	if !ok || len(def.Parents) == 0 {
		return effective, nil
	}
	nextPath := append(path, roleName)
	for _, parent := range def.Parents {
		var err error
		effective, err = expandRoleDAG(effective, nextPath, snap, parent, depth+1, maxDepth)
		if err != nil {
			return effective, err
		}
	}
	return effective, nil
}

func matchResourceTarget(grantResType, grantResID, reqResType, reqResID string) bool {
	grt := strings.TrimSpace(grantResType)
	grid := strings.TrimSpace(grantResID)
	if grt != "" && grt != "*" && grt != reqResType {
		return false
	}
	if grid != "" && grid != "*" && grid != reqResID {
		return false
	}
	return true
}

func matchDeclarativeRule(rule PolicyRule, req Request, effectiveRoles []string, action, resType, targetScope string) bool {
	if len(rule.Subjects) > 0 && !slices.Contains(rule.Subjects, req.Subject.ID) && !slices.Contains(rule.Subjects, "*") {
		return false
	}
	if len(rule.Roles) > 0 {
		roleHit := false
		for _, r := range rule.Roles {
			if slices.Contains(effectiveRoles, r) {
				roleHit = true
				break
			}
		}
		if !roleHit {
			return false
		}
	}
	if len(rule.ResourceTypes) > 0 && !slices.Contains(rule.ResourceTypes, resType) && !slices.Contains(rule.ResourceTypes, "*") {
		return false
	}
	if len(rule.Scopes) > 0 {
		scopeHit := false
		for _, sc := range rule.Scopes {
			if MatchScope(sc, targetScope) {
				scopeHit = true
				break
			}
		}
		if !scopeHit {
			return false
		}
	}
	actionHit := false
	for _, pat := range rule.Actions {
		if MatchPermission(pat, action) {
			actionHit = true
			break
		}
	}
	if !actionHit {
		return false
	}
	for _, cond := range rule.Conditions {
		if !cond.Evaluate(req) {
			return false
		}
	}
	return true
}

type objRef struct {
	resType string
	resID   string
}

func evaluateReBAC(snap *TenantSnapshot, subjID string, effectiveRoles []string, res Resource, action string, maxSteps int) (string, error) {
	if rule, err := evaluateZanzibarForDecision(snap, subjID, effectiveRoles, res, action, maxSteps); err != nil || rule != "" {
		return rule, err
	}
	queue := []objRef{{resType: strings.TrimSpace(res.Type), resID: strings.TrimSpace(res.ID)}}
	if res.ParentType != "" && res.ParentID != "" {
		queue = append(queue, objRef{resType: strings.TrimSpace(res.ParentType), resID: strings.TrimSpace(res.ParentID)})
	}
	visitedObj := map[string]bool{
		queue[0].resType + ":" + queue[0].resID: true,
	}
	steps := 0

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		objKey := cur.resType + ":" + cur.resID
		tuples := snap.TuplesByObj[objKey]
		schema := snap.Schemas[cur.resType]

		for _, t := range tuples {
			steps++
			if steps > maxSteps {
				return "", ErrDepthExceeded
			}
			// Check if tuple grants a relation to this user (or one of the user's groups/roles)
			subjectMatched := (t.SubjectType == "user" && (t.SubjectID == subjID || t.SubjectID == "*")) ||
				(t.SubjectType == "role" && slices.Contains(effectiveRoles, t.SubjectID)) ||
				(t.SubjectType == "group" && userInGroup(snap, subjID, t.SubjectID))

			if subjectMatched {
				for _, perm := range schema.RelationPermissions[t.Relation] {
					if MatchPermission(perm, action) {
						return fmt.Sprintf("rebac:%s:%s#%s@%s:%s", cur.resType, cur.resID, t.Relation, t.SubjectType, t.SubjectID), nil
					}
				}
			}

			// Follow parent edges
			isParentRel := t.Relation == "parent" || slices.Contains(schema.ParentRelations, t.Relation)
			if isParentRel {
				parentKey := t.SubjectType + ":" + t.SubjectID
				if visitedObj[parentKey] {
					return "", ErrCycleDetected
				}
				visitedObj[parentKey] = true
				queue = append(queue, objRef{resType: t.SubjectType, resID: t.SubjectID})
			}
		}
	}
	return "", nil
}

func userInGroup(snap *TenantSnapshot, userID, groupID string) bool {
	for _, t := range snap.TuplesByObj["group:"+groupID] {
		if t.Relation == "member" && t.SubjectType == "user" && t.SubjectID == userID {
			return true
		}
	}
	return false
}
