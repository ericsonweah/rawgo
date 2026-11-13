// Package kripke includes self-contained LTL-to-Buchi (Gerth-Peled-Vardi-Wolper tableau +
// degeneralization) and Nested-DFS omega-lasso model checking incorporated from
// github.com/ericsonweah/rawgo/primitives/buchi per RawGo's zero-dependency policy.
package kripke

import (
	"fmt"
	"sort"
	"strings"
)

// LTLFormula represents an LTL AST node inside primitives/kripke ("true", "false", "atom",
// "not", "and", "or", "implies", "X", "F", "G", "U", "R").
type LTLFormula struct {
	Op    string      `json:"op"`
	Atom  string      `json:"atom,omitempty"`
	Left  *LTLFormula `json:"left,omitempty"`
	Right *LTLFormula `json:"right,omitempty"`
}

// LTLBuchiReport summarizes explicit-state LTL Buchi model checking and omega-lasso verification
// inside primitives/kripke.
type LTLBuchiReport struct {
	Holds                       bool     `json:"holds"`
	NBAStates                   int      `json:"nba_states"`
	ProductStatesExplored       int      `json:"product_states_explored"`
	CounterexamplePrefix        []string `json:"counterexample_prefix,omitempty"`
	CounterexampleCycle         []string `json:"counterexample_cycle,omitempty"`
	LassoCounterexampleVerified bool     `json:"lasso_counterexample_verified"`
}

type kNNF struct {
	op    string // "true", "false", "atom", "not_atom", "and", "or", "X", "U", "R"
	atom  string
	left  *kNNF
	right *kNNF
	canon string
}

func mkKNNF(op, atom string, l, r *kNNF) *kNNF {
	var c string
	switch op {
	case "true", "false":
		c = op
	case "atom":
		c = atom
	case "not_atom":
		c = "!" + atom
	case "and", "or", "U", "R":
		c = "(" + l.canon + " " + op + " " + r.canon + ")"
	case "X":
		c = "X(" + l.canon + ")"
	}
	return &kNNF{op: op, atom: atom, left: l, right: r, canon: c}
}

func toKNNF(f LTLFormula, neg bool) (*kNNF, error) {
	switch f.Op {
	case "true":
		if neg {
			return mkKNNF("false", "", nil, nil), nil
		}
		return mkKNNF("true", "", nil, nil), nil
	case "false":
		if neg {
			return mkKNNF("true", "", nil, nil), nil
		}
		return mkKNNF("false", "", nil, nil), nil
	case "atom":
		if neg {
			return mkKNNF("not_atom", f.Atom, nil, nil), nil
		}
		return mkKNNF("atom", f.Atom, nil, nil), nil
	case "not":
		return toKNNF(*f.Left, !neg)
	case "implies":
		return toKNNF(LTLFormula{Op: "or", Left: &LTLFormula{Op: "not", Left: f.Left}, Right: f.Right}, neg)
	case "F":
		return toKNNF(LTLFormula{Op: "U", Left: &LTLFormula{Op: "true"}, Right: f.Left}, neg)
	case "G":
		return toKNNF(LTLFormula{Op: "R", Left: &LTLFormula{Op: "false"}, Right: f.Left}, neg)
	case "X":
		l, err := toKNNF(*f.Left, neg)
		if err != nil {
			return nil, err
		}
		return mkKNNF("X", "", l, nil), nil
	case "and":
		l, err := toKNNF(*f.Left, neg)
		if err != nil {
			return nil, err
		}
		r, err := toKNNF(*f.Right, neg)
		if err != nil {
			return nil, err
		}
		if neg {
			return mkKNNF("or", "", l, r), nil
		}
		return mkKNNF("and", "", l, r), nil
	case "or":
		l, err := toKNNF(*f.Left, neg)
		if err != nil {
			return nil, err
		}
		r, err := toKNNF(*f.Right, neg)
		if err != nil {
			return nil, err
		}
		if neg {
			return mkKNNF("and", "", l, r), nil
		}
		return mkKNNF("or", "", l, r), nil
	case "U":
		l, err := toKNNF(*f.Left, neg)
		if err != nil {
			return nil, err
		}
		r, err := toKNNF(*f.Right, neg)
		if err != nil {
			return nil, err
		}
		if neg {
			return mkKNNF("R", "", l, r), nil
		}
		return mkKNNF("U", "", l, r), nil
	case "R":
		l, err := toKNNF(*f.Left, neg)
		if err != nil {
			return nil, err
		}
		r, err := toKNNF(*f.Right, neg)
		if err != nil {
			return nil, err
		}
		if neg {
			return mkKNNF("U", "", l, r), nil
		}
		return mkKNNF("R", "", l, r), nil
	default:
		return nil, fmt.Errorf("kripke: unsupported LTL op %q", f.Op)
	}
}

type kLeaf struct {
	pos, neg, post map[string]bool
	next           map[string]*kNNF
}

func kCloneB(m map[string]bool) map[string]bool {
	o := make(map[string]bool, len(m))
	for k, v := range m {
		o[k] = v
	}
	return o
}

func kCloneN(m map[string]*kNNF) map[string]*kNNF {
	o := make(map[string]*kNNF, len(m))
	for k, v := range m {
		o[k] = v
	}
	return o
}

func kExpand(todo []*kNNF, done, pos, neg, post map[string]bool, next map[string]*kNNF, out *[]kLeaf) {
	for len(todo) > 0 {
		f := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if done[f.canon] {
			continue
		}
		switch f.op {
		case "true":
			done[f.canon] = true
		case "false":
			return
		case "atom":
			if neg[f.atom] {
				return
			}
			done[f.canon] = true
			pos[f.atom] = true
		case "not_atom":
			if pos[f.atom] {
				return
			}
			done[f.canon] = true
			neg[f.atom] = true
		case "and":
			done[f.canon] = true
			todo = append(todo, f.right, f.left)
		case "or":
			d1 := kCloneB(done)
			d1[f.canon] = true
			t1 := append(append([]*kNNF(nil), todo...), f.left)
			kExpand(t1, d1, kCloneB(pos), kCloneB(neg), kCloneB(post), kCloneN(next), out)
			done[f.canon] = true
			todo = append(todo, f.right)
			kExpand(todo, done, pos, neg, post, next, out)
			return
		case "X":
			done[f.canon] = true
			next[f.left.canon] = f.left
		case "U":
			d1 := kCloneB(done)
			d1[f.canon] = true
			t1 := append(append([]*kNNF(nil), todo...), f.right)
			kExpand(t1, d1, kCloneB(pos), kCloneB(neg), kCloneB(post), kCloneN(next), out)
			done[f.canon] = true
			post[f.canon] = true
			next[f.canon] = f
			todo = append(todo, f.left)
			kExpand(todo, done, pos, neg, post, next, out)
			return
		case "R":
			d1 := kCloneB(done)
			d1[f.canon] = true
			t1 := append(append([]*kNNF(nil), todo...), f.right, f.left)
			kExpand(t1, d1, kCloneB(pos), kCloneB(neg), kCloneB(post), kCloneN(next), out)
			done[f.canon] = true
			next[f.canon] = f
			todo = append(todo, f.right)
			kExpand(todo, done, pos, neg, post, next, out)
			return
		}
	}
	*out = append(*out, kLeaf{pos: pos, neg: neg, post: post, next: next})
}

func evalKNNFOnLasso(n *kNNF, labels map[string]map[string]bool, prefix, cycle []string) bool {
	p, r := len(prefix), len(cycle)
	tot := p + r
	tr := append(append([]string(nil), prefix...), cycle...)
	nxt := func(i int) int {
		if i+1 < tot {
			return i + 1
		}
		return p
	}
	var ev func(x *kNNF) []bool
	ev = func(x *kNNF) []bool {
		v := make([]bool, tot)
		switch x.op {
		case "true":
			for i := range v {
				v[i] = true
			}
		case "atom":
			for i := range v {
				v[i] = labels[tr[i]][x.atom]
			}
		case "not_atom":
			for i := range v {
				v[i] = !labels[tr[i]][x.atom]
			}
		case "and":
			a, b := ev(x.left), ev(x.right)
			for i := range v {
				v[i] = a[i] && b[i]
			}
		case "or":
			a, b := ev(x.left), ev(x.right)
			for i := range v {
				v[i] = a[i] || b[i]
			}
		case "X":
			a := ev(x.left)
			for i := range v {
				v[i] = a[nxt(i)]
			}
		case "U":
			a, b := ev(x.left), ev(x.right)
			copy(v, b)
			for ch := true; ch; {
				ch = false
				for i := range v {
					if !v[i] && a[i] && v[nxt(i)] {
						v[i] = true
						ch = true
					}
				}
			}
		case "R":
			// !( !a U !b ) via De Morgan on boolean vectors
			a, b := ev(x.left), ev(x.right)
			u := make([]bool, tot)
			for i := range u {
				u[i] = !b[i]
			}
			for ch := true; ch; {
				ch = false
				for i := range u {
					if !u[i] && !a[i] && u[nxt(i)] {
						u[i] = true
						ch = true
					}
				}
			}
			for i := range v {
				v[i] = !u[i]
			}
		}
		return v
	}
	return ev(n)[0]
}

// CheckLTLBuchiModel checks an LTLFormula over a Kripke structure via GPVW Buchi compilation
// and Nested-DFS inside primitives/kripke (zero sibling imports).
func CheckLTLBuchiModel(states []State, transitions []Transition, formula LTLFormula) (LTLBuchiReport, error) {
	if len(states) == 0 {
		return LTLBuchiReport{}, fmt.Errorf("kripke: empty states")
	}
	posNNF, err := toKNNF(formula, false)
	if err != nil {
		return LTLBuchiReport{}, err
	}
	negNNF, err := toKNNF(formula, true)
	if err != nil {
		return LTLBuchiReport{}, err
	}

	var untils []string
	seenU := make(map[string]bool)
	var walkU func(x *kNNF)
	walkU = func(x *kNNF) {
		if x == nil {
			return
		}
		if x.op == "U" && !seenU[x.canon] {
			seenU[x.canon] = true
			untils = append(untils, x.canon)
		}
		walkU(x.left)
		walkU(x.right)
	}
	walkU(negNNF)
	tracks := len(untils)
	if tracks == 0 {
		tracks = 1
	}

	type gTr struct {
		pos, neg map[string]bool
		mask     uint64
		to       int
	}
	gIdx := map[string]int{"{" + negNNF.canon + "}": 0}
	gLists := [][]*kNNF{{negNNF}}
	gAdj := [][]gTr{nil}
	gq := []int{0}
	for len(gq) > 0 {
		q := gq[0]
		gq = gq[1:]
		var leaves []kLeaf
		kExpand(append([]*kNNF(nil), gLists[q]...), map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]*kNNF{}, &leaves)
		for _, lf := range leaves {
			keys := make([]string, 0, len(lf.next))
			for k := range lf.next {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			key := "{" + strings.Join(keys, ";") + "}"
			to, ok := gIdx[key]
			if !ok {
				to = len(gLists)
				gIdx[key] = to
				lst := make([]*kNNF, len(keys))
				for i, k := range keys {
					lst[i] = lf.next[k]
				}
				gLists = append(gLists, lst)
				gAdj = append(gAdj, nil)
				gq = append(gq, to)
			}
			var mask uint64
			if len(untils) == 0 {
				mask = 1
			} else {
				for j, u := range untils {
					if !lf.post[u] {
						mask |= 1 << uint(j)
					}
				}
			}
			gAdj[q] = append(gAdj[q], gTr{pos: lf.pos, neg: lf.neg, mask: mask, to: to})
		}
	}

	type nKey struct {
		g, t  int
		h, st bool
	}
	nIdx := make(map[nKey]int)
	var nAcc []bool
	type nEd struct {
		pos, neg map[string]bool
		to       int
	}
	var nAdj [][]nEd
	getN := func(k nKey) (int, bool) {
		if id, ok := nIdx[k]; ok {
			return id, false
		}
		id := len(nAcc)
		nIdx[k] = id
		nAcc = append(nAcc, k.h)
		nAdj = append(nAdj, nil)
		return id, true
	}
	stKey := nKey{g: 0, t: 0, h: false, st: true}
	stID, _ := getN(stKey)
	nq := []nKey{stKey}
	for len(nq) > 0 {
		cur := nq[0]
		nq = nq[1:]
		u := nIdx[cur]
		for _, tr := range gAdj[cur.g] {
			t := cur.t
			for t < tracks && (tr.mask&(1<<uint(t))) != 0 {
				t++
			}
			h := false
			if t == tracks {
				t = 0
				h = true
			}
			nk := nKey{g: tr.to, t: t, h: h}
			v, fresh := getN(nk)
			if fresh {
				nq = append(nq, nk)
			}
			nAdj[u] = append(nAdj[u], nEd{pos: tr.pos, neg: tr.neg, to: v})
		}
	}

	idxS := make(map[string]int, len(states))
	lbls := make([]map[string]bool, len(states))
	lblByID := make(map[string]map[string]bool, len(states))
	var inits []int
	for i, s := range states {
		idxS[s.ID] = i
		m := make(map[string]bool, len(s.Labels))
		for _, l := range s.Labels {
			m[l] = true
		}
		lbls[i] = m
		lblByID[s.ID] = m
		if s.Initial {
			inits = append(inits, i)
		}
	}
	sAdj := make([][]int, len(states))
	for _, tr := range transitions {
		sAdj[idxS[tr.From]] = append(sAdj[idxS[tr.From]], idxS[tr.To])
	}

	numN := len(nAcc)
	enc := func(s, q int) int { return s*numN + q }
	match := func(pos, neg, l map[string]bool) bool {
		for k := range pos {
			if !l[k] {
				return false
			}
		}
		for k := range neg {
			if l[k] {
				return false
			}
		}
		return true
	}
	succ := func(p int) []int {
		s, q := p/numN, p%numN
		var out []int
		for _, sn := range sAdj[s] {
			for _, ed := range nAdj[q] {
				if match(ed.pos, ed.neg, lbls[sn]) {
					out = append(out, enc(sn, ed.to))
				}
			}
		}
		return out
	}

	outerVis := make(map[int]bool)
	onStack := make(map[int]int)
	innerVis := make(map[int]bool)
	var oStack, iPath []int
	var pre, cyc []string
	found := false

	var dfs2 func(u int) bool
	dfs2 = func(u int) bool {
		for _, v := range succ(u) {
			if pos, ok := onStack[v]; ok {
				for k := 0; k < pos; k++ {
					pre = append(pre, states[oStack[k]/numN].ID)
				}
				for k := pos; k < len(oStack); k++ {
					cyc = append(cyc, states[oStack[k]/numN].ID)
				}
				for k := 1; k < len(iPath); k++ {
					cyc = append(cyc, states[iPath[k]/numN].ID)
				}
				return true
			}
			if !innerVis[v] {
				innerVis[v] = true
				iPath = append(iPath, v)
				if dfs2(v) {
					return true
				}
				iPath = iPath[:len(iPath)-1]
			}
		}
		return false
	}
	var dfs1 func(u int) bool
	dfs1 = func(u int) bool {
		outerVis[u] = true
		onStack[u] = len(oStack)
		oStack = append(oStack, u)
		for _, v := range succ(u) {
			if !outerVis[v] && dfs1(v) {
				return true
			}
		}
		if nAcc[u%numN] {
			iPath = []int{u}
			if dfs2(u) {
				found = true
				return true
			}
		}
		oStack = oStack[:len(oStack)-1]
		delete(onStack, u)
		return false
	}

	for _, s0 := range inits {
		for _, ed := range nAdj[stID] {
			if match(ed.pos, ed.neg, lbls[s0]) {
				p0 := enc(s0, ed.to)
				if !outerVis[p0] && dfs1(p0) {
					break
				}
			}
		}
		if found {
			break
		}
	}

	lassoOK := true
	if found {
		lassoOK = !evalKNNFOnLasso(posNNF, lblByID, pre, cyc)
	}
	return LTLBuchiReport{
		Holds:                       !found,
		NBAStates:                   numN,
		ProductStatesExplored:       len(outerVis),
		CounterexamplePrefix:        pre,
		CounterexampleCycle:         cyc,
		LassoCounterexampleVerified: lassoOK,
	}, nil
}
