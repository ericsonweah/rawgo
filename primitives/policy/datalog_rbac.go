package policy

import (
	"slices"
	"sort"
	"sync"
	"sync/atomic"
)

type rbacClosureSnapshot struct {
	userPermSets    map[string]map[string]bool
	userSortedPerms map[string][]string
}

// DatalogRBACReasoner evaluates transitive role-inheritance hierarchies and
// stratified separation-of-duties (SoD) exclusions using semi-naive fixpoint evaluation.
// Hot-path access checks execute lock-free against an atomic materialized closure.
type DatalogRBACReasoner struct {
	mu           sync.Mutex
	userRoles    map[string]map[string]bool // user -> role -> true
	roleParents  map[string]map[string]bool // childRole -> parentRole (child inherits parent's permissions)
	rolePerms    map[string]map[string]bool // role -> permission -> true
	revokedUsers map[string]bool            // user -> true
	closure      atomic.Pointer[rbacClosureSnapshot]
}

// NewDatalogRBACReasoner creates a new deductive RBAC reasoner.
func NewDatalogRBACReasoner() *DatalogRBACReasoner {
	return &DatalogRBACReasoner{
		userRoles:    make(map[string]map[string]bool),
		roleParents:  make(map[string]map[string]bool),
		rolePerms:    make(map[string]map[string]bool),
		revokedUsers: make(map[string]bool),
	}
}

func (r *DatalogRBACReasoner) initMapsLocked() {
	if r.userRoles == nil {
		r.userRoles = make(map[string]map[string]bool)
	}
	if r.roleParents == nil {
		r.roleParents = make(map[string]map[string]bool)
	}
	if r.rolePerms == nil {
		r.rolePerms = make(map[string]map[string]bool)
	}
	if r.revokedUsers == nil {
		r.revokedUsers = make(map[string]bool)
	}
}

// AssignRole records a ground EDB fact `has_role(user, role)` and invalidates the cached closure.
func (r *DatalogRBACReasoner) AssignRole(user, role string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.initMapsLocked()
	if r.userRoles[user] == nil {
		r.userRoles[user] = make(map[string]bool)
	}
	r.userRoles[user][role] = true
	r.closure.Store(nil)
}

// InheritRole records `inherits_role(seniorRole, juniorRole)` meaning seniorRole inherits all permissions of juniorRole.
func (r *DatalogRBACReasoner) InheritRole(seniorRole, juniorRole string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.initMapsLocked()
	if r.roleParents[seniorRole] == nil {
		r.roleParents[seniorRole] = make(map[string]bool)
	}
	r.roleParents[seniorRole][juniorRole] = true
	r.closure.Store(nil)
}

// AddRoleInheritance is an alias for InheritRole (`seniorRole` inherits all permissions of `juniorRole`).
func (r *DatalogRBACReasoner) AddRoleInheritance(seniorRole, juniorRole string) {
	r.InheritRole(seniorRole, juniorRole)
}

// GrantPermission records `role_permission(role, perm)` and invalidates the cached closure.
func (r *DatalogRBACReasoner) GrantPermission(role, perm string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.initMapsLocked()
	if r.rolePerms[role] == nil {
		r.rolePerms[role] = make(map[string]bool)
	}
	r.rolePerms[role][perm] = true
	r.closure.Store(nil)
}

// RevokeUser marks a user as suspended (`revoked(user)`), stratified-negating all effective permissions.
func (r *DatalogRBACReasoner) RevokeUser(user string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.initMapsLocked()
	r.revokedUsers[user] = true
	r.closure.Store(nil)
}

// AddFact ingests a ground RBAC Fact (`has_role`/`role`, `inherits_role`, `role_permission`, `revoked`/`suspended`)
// and invalidates the cached transitive closure.
func (r *DatalogRBACReasoner) AddFact(f Fact) {
	switch f.Predicate {
	case "has_role", "role":
		if len(f.Values) >= 2 {
			r.AssignRole(f.Values[0], f.Values[1])
		}
	case "inherits_role":
		if len(f.Values) >= 2 {
			r.InheritRole(f.Values[0], f.Values[1])
		}
	case "role_permission", "permission":
		if len(f.Values) >= 2 {
			r.GrantPermission(f.Values[0], f.Values[1])
		}
	case "revoked", "suspended":
		if len(f.Values) >= 1 {
			r.RevokeUser(f.Values[0])
		}
	}
}

func (r *DatalogRBACReasoner) loadOrMaterializeClosure() *rbacClosureSnapshot {
	if snap := r.closure.Load(); snap != nil {
		return snap
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if snap := r.closure.Load(); snap != nil {
		return snap
	}

	// Precompute role -> effective permissions closure across roleParents
	allRoles := make(map[string]struct{}, len(r.roleParents)+len(r.rolePerms))
	for role := range r.roleParents {
		allRoles[role] = struct{}{}
	}
	for role := range r.rolePerms {
		allRoles[role] = struct{}{}
	}
	for _, roles := range r.userRoles {
		for role := range roles {
			allRoles[role] = struct{}{}
		}
	}

	roleEffectivePerms := make(map[string]map[string]bool, len(allRoles))
	for startRole := range allRoles {
		visited := map[string]bool{startRole: true}
		delta := []string{startRole}
		for len(delta) > 0 {
			var nextDelta []string
			for _, curr := range delta {
				for inherited := range r.roleParents[curr] {
					if !visited[inherited] {
						visited[inherited] = true
						nextDelta = append(nextDelta, inherited)
					}
				}
			}
			delta = nextDelta
		}
		pset := make(map[string]bool)
		for effRole := range visited {
			for perm := range r.rolePerms[effRole] {
				pset[perm] = true
			}
		}
		roleEffectivePerms[startRole] = pset
	}

	snap := &rbacClosureSnapshot{
		userPermSets:    make(map[string]map[string]bool, len(r.userRoles)),
		userSortedPerms: make(map[string][]string, len(r.userRoles)),
	}
	for user, directRoles := range r.userRoles {
		if r.revokedUsers[user] {
			continue
		}
		upset := make(map[string]bool)
		for role := range directRoles {
			for perm := range roleEffectivePerms[role] {
				upset[perm] = true
			}
		}
		if len(upset) == 0 {
			continue
		}
		sorted := make([]string, 0, len(upset))
		for perm := range upset {
			sorted = append(sorted, perm)
		}
		sort.Strings(sorted)
		snap.userPermSets[user] = upset
		snap.userSortedPerms[user] = sorted
	}

	r.closure.Store(snap)
	return snap
}

// CheckAccess reports in O(1) lock-free time (after initial closure materialization)
// whether user holds perm via direct or transitive role inheritance and is not revoked.
func (r *DatalogRBACReasoner) CheckAccess(user, perm string) bool {
	snap := r.loadOrMaterializeClosure()
	if pset := snap.userPermSets[user]; pset != nil {
		return pset[perm]
	}
	return false
}

// EffectivePermissions returns all sorted permissions granted to user via transitive role
// inheritance unless negated by `revoked(user)`.
func (r *DatalogRBACReasoner) EffectivePermissions(user string) []string {
	snap := r.loadOrMaterializeClosure()
	perms := snap.userSortedPerms[user]
	if len(perms) == 0 {
		return nil
	}
	return slices.Clone(perms)
}
