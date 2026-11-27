// Package access includes self-contained Formal Concept Analysis (FCA) Galois lattice role mining
// incorporated from github.com/ericsonweah/rawgo/primitives/fca per RawGo's zero-dependency policy.
package access

// DiscoveredRoleConcept represents a closed RBAC role discovered via Ganter's Next-Closure algorithm.
type DiscoveredRoleConcept struct {
	RoleID      int      `json:"role_id"`
	Members     []string `json:"members"`
	Permissions []string `json:"permissions"`
}

// MineRBACRoleConcepts applies Formal Concept Analysis (Ganter's Next-Closure) to a user-permission
// assignment matrix to discover closed candidate RBAC roles without permission redundancy.
func MineRBACRoleConcepts(users, permissions []string, matrix [][]bool) []DiscoveredRoleConcept {
	n := len(users)
	m := len(permissions)
	primeObjs := func(objs []int) []int {
		var out []int
		for j := 0; j < m; j++ {
			ok := true
			for _, i := range objs {
				if !matrix[i][j] {
					ok = false
					break
				}
			}
			if ok {
				out = append(out, j)
			}
		}
		return out
	}
	primeAttrs := func(attrs []int) []int {
		var out []int
		for i := 0; i < n; i++ {
			ok := true
			for _, j := range attrs {
				if !matrix[i][j] {
					ok = false
					break
				}
			}
			if ok {
				out = append(out, i)
			}
		}
		return out
	}
	closure := func(attrs []int) []bool {
		c := primeObjs(primeAttrs(attrs))
		b := make([]bool, m)
		for _, j := range c {
			b[j] = true
		}
		return b
	}

	curr := closure(nil)
	var roles []DiscoveredRoleConcept
	for curr != nil {
		var attrIdx []int
		for j, v := range curr {
			if v {
				attrIdx = append(attrIdx, j)
			}
		}
		objIdx := primeAttrs(attrIdx)
		uNames := make([]string, len(objIdx))
		for k, i := range objIdx {
			uNames[k] = users[i]
		}
		pNames := make([]string, len(attrIdx))
		for k, j := range attrIdx {
			pNames[k] = permissions[j]
		}
		roles = append(roles, DiscoveredRoleConcept{
			RoleID:      len(roles),
			Members:     uNames,
			Permissions: pNames,
		})

		var next []bool
		for i := m - 1; i >= 0; i-- {
			if curr[i] {
				continue
			}
			var cand []int
			for j := 0; j < i; j++ {
				if curr[j] {
					cand = append(cand, j)
				}
			}
			cand = append(cand, i)
			b := closure(cand)
			ok := true
			for j := 0; j < i; j++ {
				if b[j] != curr[j] {
					ok = false
					break
				}
			}
			if ok {
				next = b
				break
			}
		}
		curr = next
	}
	return roles
}
