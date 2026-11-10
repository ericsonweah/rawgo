package egraph

import (
	"fmt"
	"sort"
)

// KBCompletionReport summarizes S-expression Knuth-Bendix completion for E-Graph rule synthesis.
type KBCompletionReport struct {
	CompletedRules                []RewriteRule `json:"completed_rules"`
	CompletedRuleCount            int           `json:"completed_rule_count"`
	CriticalPairsGenerated        int           `json:"critical_pairs_generated"`
	TerminationOrderingVerified   bool          `json:"termination_ordering_verified"`
	LocalConfluenceNewmanVerified bool          `json:"local_confluence_newman_verified"`
}

func clonePat(p *Pattern) *Pattern {
	if p == nil {
		return nil
	}
	if p.IsVar {
		return &Pattern{Op: p.Op, IsVar: true}
	}
	ch := make([]*Pattern, len(p.Children))
	for i, c := range p.Children {
		ch[i] = clonePat(c)
	}
	return &Pattern{Op: p.Op, Children: ch}
}

func patEqual(a, b *Pattern) bool {
	if a.IsVar != b.IsVar || a.Op != b.Op || len(a.Children) != len(b.Children) {
		return false
	}
	for i := range a.Children {
		if !patEqual(a.Children[i], b.Children[i]) {
			return false
		}
	}
	return true
}

func patSize(p *Pattern) int {
	s := 1
	for _, c := range p.Children {
		s += patSize(c)
	}
	return s
}

func patString(p *Pattern) string {
	if len(p.Children) == 0 {
		return p.Op
	}
	out := "(" + p.Op
	for _, c := range p.Children {
		out += " " + patString(c)
	}
	return out + ")"
}

func patOccurs(v string, p *Pattern) bool {
	if p.IsVar {
		return p.Op == v
	}
	for _, c := range p.Children {
		if patOccurs(v, c) {
			return true
		}
	}
	return false
}

func applyPatSubst(p *Pattern, sigma map[string]*Pattern) *Pattern {
	if p.IsVar {
		if r, ok := sigma[p.Op]; ok {
			return clonePat(r)
		}
		return clonePat(p)
	}
	ch := make([]*Pattern, len(p.Children))
	for i, c := range p.Children {
		ch[i] = applyPatSubst(c, sigma)
	}
	return &Pattern{Op: p.Op, Children: ch}
}

func unifyPat(a, b *Pattern) (map[string]*Pattern, bool) {
	sigma := make(map[string]*Pattern)
	type pair struct{ x, y *Pattern }
	work := []pair{{a, b}}

	bind := func(v string, t *Pattern) bool {
		if patOccurs(v, t) {
			return false
		}
		one := map[string]*Pattern{v: t}
		for k, ex := range sigma {
			sigma[k] = applyPatSubst(ex, one)
		}
		sigma[v] = clonePat(t)
		for i := range work {
			work[i].x = applyPatSubst(work[i].x, one)
			work[i].y = applyPatSubst(work[i].y, one)
		}
		return true
	}

	for len(work) > 0 {
		cur := work[len(work)-1]
		work = work[:len(work)-1]
		x := applyPatSubst(cur.x, sigma)
		y := applyPatSubst(cur.y, sigma)
		if patEqual(x, y) {
			continue
		}
		if x.IsVar {
			if !bind(x.Op, y) {
				return nil, false
			}
			continue
		}
		if y.IsVar {
			if !bind(y.Op, x) {
				return nil, false
			}
			continue
		}
		if x.Op != y.Op || len(x.Children) != len(y.Children) {
			return nil, false
		}
		for i := len(x.Children) - 1; i >= 0; i-- {
			work = append(work, pair{x.Children[i], y.Children[i]})
		}
	}
	return sigma, true
}

func matchPatOneWay(pat, target *Pattern, sigma map[string]*Pattern) bool {
	if pat.IsVar {
		if ex, ok := sigma[pat.Op]; ok {
			return patEqual(ex, target)
		}
		sigma[pat.Op] = clonePat(target)
		return true
	}
	if target.IsVar || pat.Op != target.Op || len(pat.Children) != len(target.Children) {
		return false
	}
	for i := range pat.Children {
		if !matchPatOneWay(pat.Children[i], target.Children[i], sigma) {
			return false
		}
	}
	return true
}

func lpoPatGreater(s, t *Pattern, rank map[string]int) bool {
	if t.IsVar {
		return !patEqual(s, t) && patOccurs(t.Op, s)
	}
	if s.IsVar {
		return false
	}
	for _, si := range s.Children {
		if patEqual(si, t) || lpoPatGreater(si, t, rank) {
			return true
		}
	}
	precGt := false
	if s.Op != t.Op {
		rs, okS := rank[s.Op]
		rt, okT := rank[t.Op]
		if okS && okT {
			precGt = rs < rt
		} else if okS != okT {
			precGt = okS
		} else {
			precGt = s.Op > t.Op
		}
	}
	if precGt {
		for _, tj := range t.Children {
			if !lpoPatGreater(s, tj, rank) {
				return false
			}
		}
		return true
	}
	if s.Op == t.Op && len(s.Children) == len(t.Children) {
		diff := -1
		for i := range s.Children {
			if !patEqual(s.Children[i], t.Children[i]) {
				diff = i
				break
			}
		}
		if diff < 0 || !lpoPatGreater(s.Children[diff], t.Children[diff], rank) {
			return false
		}
		for j := diff + 1; j < len(t.Children); j++ {
			if !lpoPatGreater(s, t.Children[j], rank) {
				return false
			}
		}
		return true
	}
	return false
}

type kbPatRule struct {
	id  int
	lhs *Pattern
	rhs *Pattern
}

func renamePatVars(p *Pattern, suffix string) *Pattern {
	if p.IsVar {
		return &Pattern{Op: p.Op + suffix, IsVar: true}
	}
	ch := make([]*Pattern, len(p.Children))
	for i, c := range p.Children {
		ch[i] = renamePatVars(c, suffix)
	}
	return &Pattern{Op: p.Op, Children: ch}
}

func canonPatRuleVars(l, r *Pattern) (*Pattern, *Pattern) {
	palette := []string{"?x", "?y", "?z", "?u", "?v", "?w"}
	m := make(map[string]string)
	idx := 0
	var walk func(*Pattern) *Pattern
	walk = func(p *Pattern) *Pattern {
		if p.IsVar {
			nm, ok := m[p.Op]
			if !ok {
				if idx < len(palette) {
					nm = palette[idx]
				} else {
					nm = fmt.Sprintf("?x%d", idx)
				}
				idx++
				m[p.Op] = nm
			}
			return &Pattern{Op: nm, IsVar: true}
		}
		ch := make([]*Pattern, len(p.Children))
		for i, c := range p.Children {
			ch[i] = walk(c)
		}
		return &Pattern{Op: p.Op, Children: ch}
	}
	return walk(l), walk(r)
}

func stepPatRewrite(p *Pattern, rules []kbPatRule) (*Pattern, bool) {
	for i, c := range p.Children {
		if rc, ok := stepPatRewrite(c, rules); ok {
			cp := clonePat(p)
			cp.Children[i] = rc
			return cp, true
		}
	}
	if !p.IsVar {
		for _, r := range rules {
			sig := make(map[string]*Pattern)
			if matchPatOneWay(r.lhs, p, sig) {
				return applyPatSubst(r.rhs, sig), true
			}
		}
	}
	return p, false
}

func normPat(p *Pattern, rules []kbPatRule) *Pattern {
	cur := clonePat(p)
	for s := 0; s < 800; s++ {
		nxt, ok := stepPatRewrite(cur, rules)
		if !ok {
			return cur
		}
		cur = nxt
	}
	return cur
}

func criticalPatPairs(r1, r2 kbPatRule) [][2]*Pattern {
	l1, d1 := renamePatVars(r1.lhs, "_1"), renamePatVars(r1.rhs, "_1")
	l2, d2 := renamePatVars(r2.lhs, "_2"), renamePatVars(r2.rhs, "_2")
	var out [][2]*Pattern
	var visit func(cur *Pattern, root bool, rebuild func(*Pattern) *Pattern)
	visit = func(cur *Pattern, root bool, rebuild func(*Pattern) *Pattern) {
		if cur.IsVar {
			return
		}
		if !(root && r1.id == r2.id) {
			if sig, ok := unifyPat(cur, l2); ok {
				ca := applyPatSubst(rebuild(d2), sig)
				cb := applyPatSubst(d1, sig)
				if !patEqual(ca, cb) {
					out = append(out, [2]*Pattern{ca, cb})
				}
			}
		}
		for i := range cur.Children {
			ci := i
			visit(cur.Children[ci], false, func(rep *Pattern) *Pattern {
				cp := clonePat(cur)
				cp.Children[ci] = rep
				return rebuild(cp)
			})
		}
	}
	visit(l1, true, func(rep *Pattern) *Pattern { return rep })
	return out
}

// CompleteEquationalRulesKB runs Huet's LPO Knuth-Bendix completion on S-expression axioms
// (e.g. {"(mul e ?x)", "?x"}) and synthesizes a convergent slice of E-Graph RewriteRules.
func CompleteEquationalRulesKB(axioms [][2]string, precedence []string) (KBCompletionReport, error) {
	if len(axioms) == 0 {
		return KBCompletionReport{}, fmt.Errorf("egraph: at least one equational axiom is required")
	}
	rank := make(map[string]int, len(precedence))
	for i, s := range precedence {
		rank[s] = i
	}
	queue := make([][2]*Pattern, 0, len(axioms))
	for i, ax := range axioms {
		lp, err := ParsePattern(ax[0])
		if err != nil {
			return KBCompletionReport{}, fmt.Errorf("axiom %d LHS: %w", i, err)
		}
		rp, err := ParsePattern(ax[1])
		if err != nil {
			return KBCompletionReport{}, fmt.Errorf("axiom %d RHS: %w", i, err)
		}
		queue = append(queue, [2]*Pattern{lp, rp})
	}

	var active []kbPatRule
	nextID := 1
	done := make(map[[2]int]bool)
	cpCount := 0

	for step := 0; step < 2000; step++ {
		for len(queue) > 0 {
			bestIdx := -1
			bestSz := 0
			var ol, or *Pattern
			nextQ := make([][2]*Pattern, 0, len(queue))
			for _, eq := range queue {
				s := normPat(eq[0], active)
				t := normPat(eq[1], active)
				if patEqual(s, t) {
					continue
				}
				idx := len(nextQ)
				nextQ = append(nextQ, [2]*Pattern{s, t})
				sz := patSize(s) + patSize(t)
				if lpoPatGreater(s, t, rank) {
					if bestIdx < 0 || sz < bestSz {
						bestIdx, bestSz, ol, or = idx, sz, s, t
					}
				} else if lpoPatGreater(t, s, rank) {
					if bestIdx < 0 || sz < bestSz {
						bestIdx, bestSz, ol, or = idx, sz, t, s
					}
				}
			}
			queue = nextQ
			if len(queue) == 0 || bestIdx < 0 {
				break
			}
			queue = append(queue[:bestIdx], queue[bestIdx+1:]...)
			cl, cr := canonPatRuleVars(ol, or)
			nr := kbPatRule{id: nextID, lhs: cl, rhs: cr}
			nextID++

			onlyNew := []kbPatRule{nr}
			kept := make([]kbPatRule, 0, len(active)+1)
			for _, old := range active {
				if redL, ok := stepPatRewrite(old.lhs, onlyNew); ok {
					queue = append(queue, [2]*Pattern{redL, old.rhs})
					continue
				}
				kept = append(kept, old)
			}
			kept = append(kept, nr)
			for i := range kept {
				kept[i].rhs = normPat(kept[i].rhs, kept)
				kept[i].lhs, kept[i].rhs = canonPatRuleVars(kept[i].lhs, kept[i].rhs)
			}
			active = kept
		}

		bi, bj, bw := -1, -1, 0
		for i := range active {
			for j := range active {
				if done[[2]int{active[i].id, active[j].id}] {
					continue
				}
				w := patSize(active[i].lhs) + patSize(active[j].lhs)
				if bi < 0 || w < bw {
					bi, bj, bw = i, j, w
				}
			}
		}
		if bi < 0 {
			if len(queue) > 0 {
				return KBCompletionReport{}, fmt.Errorf("egraph: unorientable equation %s = %s", patString(queue[0][0]), patString(queue[0][1]))
			}
			break
		}
		done[[2]int{active[bi].id, active[bj].id}] = true
		cps := criticalPatPairs(active[bi], active[bj])
		cpCount += len(cps)
		for _, cp := range cps {
			na := normPat(cp[0], active)
			nb := normPat(cp[1], active)
			if !patEqual(na, nb) {
				queue = append(queue, [2]*Pattern{na, nb})
			}
		}
	}

	sort.Slice(active, func(i, j int) bool {
		if patSize(active[i].lhs) != patSize(active[j].lhs) {
			return patSize(active[i].lhs) < patSize(active[j].lhs)
		}
		return patString(active[i].lhs) < patString(active[j].lhs)
	})

	termOK := true
	for _, r := range active {
		if !lpoPatGreater(r.lhs, r.rhs, rank) {
			termOK = false
		}
	}
	newmanOK := true
	for i := range active {
		for j := range active {
			for _, cp := range criticalPatPairs(active[i], active[j]) {
				if !patEqual(normPat(cp[0], active), normPat(cp[1], active)) {
					newmanOK = false
				}
			}
		}
	}

	out := make([]RewriteRule, len(active))
	for i, r := range active {
		out[i] = RewriteRule{
			Name: fmt.Sprintf("kb-rule-%d", i+1),
			LHS:  r.lhs,
			RHS:  r.rhs,
		}
	}
	return KBCompletionReport{
		CompletedRules:                out,
		CompletedRuleCount:            len(out),
		CriticalPairsGenerated:        cpCount,
		TerminationOrderingVerified:   termOK,
		LocalConfluenceNewmanVerified: newmanOK,
	}, nil
}

// DecideWordProblemKB rewrites lhsExpr and rhsExpr to canonical normal forms using completed KB rules.
func DecideWordProblemKB(lhsExpr, rhsExpr string, rules []RewriteRule) (string, string, bool, error) {
	lp, err := ParsePattern(lhsExpr)
	if err != nil {
		return "", "", false, err
	}
	rp, err := ParsePattern(rhsExpr)
	if err != nil {
		return "", "", false, err
	}
	kr := make([]kbPatRule, len(rules))
	for i, r := range rules {
		kr[i] = kbPatRule{id: i + 1, lhs: r.LHS, rhs: r.RHS}
	}
	nl := normPat(lp, kr)
	nr := normPat(rp, kr)
	return patString(nl), patString(nr), patEqual(nl, nr), nil
}
