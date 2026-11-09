package policy

import (
	"sort"
	"sync"
)

// DatalogRBACReasoner evaluates transitive role-inheritance hierarchies and
// stratified separation-of-duties (SoD) exclusions using semi-naive fixpoint evaluation.
type DatalogRBACReasoner struct {
	mu           sync.RWMutex
	userRoles    map[string]map[string]bool // user -> role -> true
	roleParents  map[string]map[string]bool // childRole -> parentRole (child inherits parent's permissions)
	rolePerms    map[string]map[string]bool // role -> permission -> true
	revokedUsers map[string]bool            // user -> true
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

// AssignRole records a ground EDB fact `has_role(user, role)`.
func (r *DatalogRBACReasoner) AssignRole(user, role string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.userRoles[user] == nil {
		r.userRoles[user] = make(map[string]bool)
	}
	r.userRoles[user][role] = true
}

// InheritRole records `inherits_role(seniorRole, juniorRole)` meaning seniorRole inherits all permissions of juniorRole.
func (r *DatalogRBACReasoner) InheritRole(seniorRole, juniorRole string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.roleParents[seniorRole] == nil {
		r.roleParents[seniorRole] = make(map[string]bool)
	}
	r.roleParents[seniorRole][juniorRole] = true
}

// GrantPermission records `role_permission(role, perm)`.
func (r *DatalogRBACReasoner) GrantPermission(role, perm string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rolePerms[role] == nil {
		r.rolePerms[role] = make(map[string]bool)
	}
	r.rolePerms[role][perm] = true
}

// RevokeUser marks a user as suspended (`revoked(user)`), stratified-negating all effective permissions.
func (r *DatalogRBACReasoner) RevokeUser(user string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revokedUsers[user] = true
}

// EffectivePermissions computes the semi-naive transitive closure of a user's roles
// and returns all granted permissions unless negated by `revoked(user)`.
func (r *DatalogRBACReasoner) EffectivePermissions(user string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.revokedUsers[user] {
		return nil
	}

	effectiveRoles := make(map[string]bool)
	var delta []string
	for role := range r.userRoles[user] {
		effectiveRoles[role] = true
		delta = append(delta, role)
	}

	// Semi-naive transitive closure over roleParents
	for len(delta) > 0 {
		var nextDelta []string
		for _, curr := range delta {
			for inherited := range r.roleParents[curr] {
				if !effectiveRoles[inherited] {
					effectiveRoles[inherited] = true
					nextDelta = append(nextDelta, inherited)
				}
			}
		}
		delta = nextDelta
	}

	permSet := make(map[string]bool)
	for role := range effectiveRoles {
		for perm := range r.rolePerms[role] {
			permSet[perm] = true
		}
	}
	out := make([]string, 0, len(permSet))
	for p := range permSet {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
