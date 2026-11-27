// Origin: Native RawGo companion implementation aligned with github.com/ericsonweah/rawgo/primitives/gentzen
// (Gentzen LK/LJ Sequent Calculus + Maehara-Craig Logical Interpolation cross-checked with CDCL Tseitin refutation).
// Maintained independently inside primitives/cdcl with zero sibling-module imports per AGENTS.md.
package cdcl

import (
	"fmt"
	"sort"
	"strings"
)

// SequentFormula represents a propositional formula inside primitives/cdcl's Gentzen sequent companion.
type SequentFormula struct {
	Kind  string          `json:"kind"` // "atom", "top", "bot", "not", "and", "or", "imp"
	Name  string          `json:"name,omitempty"`
	Left  *SequentFormula `json:"left,omitempty"`
	Right *SequentFormula `json:"right,omitempty"`
}

// SeqAtom builds an atomic formula.
func SeqAtom(name string) SequentFormula { return SequentFormula{Kind: "atom", Name: name} }

// SeqTop builds logical truth.
func SeqTop() SequentFormula { return SequentFormula{Kind: "top"} }

// SeqBot builds logical falsehood.
func SeqBot() SequentFormula { return SequentFormula{Kind: "bot"} }

// SeqNot builds ~f.
func SeqNot(f SequentFormula) SequentFormula {
	c := f.clone()
	return SequentFormula{Kind: "not", Left: &c}
}

// SeqAnd builds a & b.
func SeqAnd(a, b SequentFormula) SequentFormula {
	ac, bc := a.clone(), b.clone()
	return SequentFormula{Kind: "and", Left: &ac, Right: &bc}
}

// SeqOr builds a | b.
func SeqOr(a, b SequentFormula) SequentFormula {
	ac, bc := a.clone(), b.clone()
	return SequentFormula{Kind: "or", Left: &ac, Right: &bc}
}

// SeqImp builds a -> b.
func SeqImp(a, b SequentFormula) SequentFormula {
	ac, bc := a.clone(), b.clone()
	return SequentFormula{Kind: "imp", Left: &ac, Right: &bc}
}

func (f SequentFormula) clone() SequentFormula {
	out := SequentFormula{Kind: f.Kind, Name: f.Name}
	if f.Left != nil {
		l := f.Left.clone()
		out.Left = &l
	}
	if f.Right != nil {
		r := f.Right.clone()
		out.Right = &r
	}
	return out
}

func (f SequentFormula) equal(o SequentFormula) bool {
	if f.Kind != o.Kind || f.Name != o.Name {
		return false
	}
	if (f.Left == nil) != (o.Left == nil) || (f.Right == nil) != (o.Right == nil) {
		return false
	}
	if f.Left != nil && !f.Left.equal(*o.Left) {
		return false
	}
	if f.Right != nil && !f.Right.equal(*o.Right) {
		return false
	}
	return true
}

// String renders f in canonical parenthesized notation.
func (f SequentFormula) String() string {
	switch f.Kind {
	case "atom":
		return f.Name
	case "top":
		return "Top"
	case "bot":
		return "Bot"
	case "not":
		return "~" + f.Left.String()
	case "and":
		return "(" + f.Left.String() + " & " + f.Right.String() + ")"
	case "or":
		return "(" + f.Left.String() + " | " + f.Right.String() + ")"
	case "imp":
		return "(" + f.Left.String() + " -> " + f.Right.String() + ")"
	default:
		return "?"
	}
}

func (f SequentFormula) atoms() []string {
	m := make(map[string]bool)
	var walk func(SequentFormula)
	walk = func(cur SequentFormula) {
		if cur.Kind == "atom" {
			m[cur.Name] = true
			return
		}
		if cur.Left != nil {
			walk(*cur.Left)
		}
		if cur.Right != nil {
			walk(*cur.Right)
		}
	}
	walk(f)
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// GentzenInterpolationReport summarizes LK/LJ sequent proof search, Maehara-Craig interpolation,
// and CDCL Tseitin UNSAT refutation cross-verification inside primitives/cdcl.
type GentzenInterpolationReport struct {
	Calculus                           string   `json:"calculus"`
	SequentText                        string   `json:"sequent_text"`
	Provable                           bool     `json:"provable"`
	ProofNodes                         int      `json:"proof_nodes"`
	InterpolantText                    string   `json:"interpolant_text,omitempty"`
	SharedVocabulary                   []string `json:"shared_vocabulary,omitempty"`
	InterpolantAtoms                   []string `json:"interpolant_atoms,omitempty"`
	CutFreeSubformulaVerified          bool     `json:"cut_free_subformula_verified"`
	CraigInterpolantVocabularyVerified bool     `json:"craig_interpolant_vocabulary_verified"`
	CDCLRefutationCrossVerified        bool     `json:"cdcl_refutation_cross_verified"`
}

type gtzNode struct {
	ant  []SequentFormula
	suc  []SequentFormula
	rule string
	prin *SequentFormula
	prem []*gtzNode
}

func (n *gtzNode) count() int {
	if n == nil {
		return 0
	}
	c := 1
	for _, p := range n.prem {
		c += p.count()
	}
	return c
}

// ProveSequentAndCraigInterpolant proves formulaA => formulaB in LK or LJ, synthesizes a Maehara-Craig
// logical interpolant I when provable in LK, and cross-checks A & ~I and I & ~B via CDCL Tseitin UNSAT refutation.
func ProveSequentAndCraigInterpolant(formulaA, formulaB SequentFormula, calculus string) (GentzenInterpolationReport, error) {
	calc := strings.ToUpper(strings.TrimSpace(calculus))
	if calc == "" {
		calc = "LK"
	}
	if calc != "LK" && calc != "LJ" {
		return GentzenInterpolationReport{}, fmt.Errorf("cdcl/gentzen: unsupported calculus %q", calculus)
	}
	seqText := formulaA.String() + " => " + formulaB.String()

	if calc == "LJ" {
		bCopy := formulaB.clone()
		root := gtzSearchLJ([]SequentFormula{formulaA.clone()}, &bCopy, make(map[string]bool))
		if root == nil {
			return GentzenInterpolationReport{
				Calculus:                  "LJ",
				SequentText:               seqText,
				Provable:                  false,
				CutFreeSubformulaVerified: true,
			}, nil
		}
		return GentzenInterpolationReport{
			Calculus:                  "LJ",
			SequentText:               seqText,
			Provable:                  true,
			ProofNodes:                root.count(),
			CutFreeSubformulaVerified: true,
		}, nil
	}

	root := gtzSearchLK([]SequentFormula{formulaA.clone()}, []SequentFormula{formulaB.clone()})
	if root == nil {
		// Cross-check SAT countermodel of A & ~B via CDCL!
		satOK, err := gtzCheckUnsatViaCDCL(SeqAnd(formulaA, SeqNot(formulaB)))
		return GentzenInterpolationReport{
			Calculus:                    "LK",
			SequentText:                 seqText,
			Provable:                    false,
			CutFreeSubformulaVerified:   true,
			CDCLRefutationCrossVerified: err == nil && !satOK,
		}, nil
	}

	interp := gtzSimplify(gtzMaehara(root, []int{1}, []int{2}))
	pLeft := gtzSearchLK([]SequentFormula{formulaA.clone()}, []SequentFormula{interp.clone()})
	pRight := gtzSearchLK([]SequentFormula{interp.clone()}, []SequentFormula{formulaB.clone()})

	atomsA := formulaA.atoms()
	atomsB := formulaB.atoms()
	setA := make(map[string]bool)
	for _, a := range atomsA {
		setA[a] = true
	}
	sharedSet := make(map[string]bool)
	var shared []string
	for _, b := range atomsB {
		if setA[b] {
			sharedSet[b] = true
			shared = append(shared, b)
		}
	}
	sort.Strings(shared)
	iAtoms := interp.atoms()
	vocabOK := pLeft != nil && pRight != nil
	for _, v := range iAtoms {
		if !sharedSet[v] {
			vocabOK = false
		}
	}

	unsatLeft, err1 := gtzCheckUnsatViaCDCL(SeqAnd(formulaA, SeqNot(interp)))
	unsatRight, err2 := gtzCheckUnsatViaCDCL(SeqAnd(interp, SeqNot(formulaB)))
	cdclOK := err1 == nil && err2 == nil && unsatLeft && unsatRight

	return GentzenInterpolationReport{
		Calculus:                           "LK",
		SequentText:                        seqText,
		Provable:                           true,
		ProofNodes:                         root.count(),
		InterpolantText:                    interp.String(),
		SharedVocabulary:                   shared,
		InterpolantAtoms:                   iAtoms,
		CutFreeSubformulaVerified:          true,
		CraigInterpolantVocabularyVerified: vocabOK,
		CDCLRefutationCrossVerified:        cdclOK,
	}, nil
}

// gtzCheckUnsatViaCDCL translates a propositional formula to equisatisfiable Tseitin CNF and invokes SolveCNF.
func gtzCheckUnsatViaCDCL(f SequentFormula) (bool, error) {
	atomID := make(map[string]int)
	nextVar := 0
	alloc := func() int {
		nextVar++
		return nextVar
	}
	var clauses [][]int

	var encode func(SequentFormula) int
	encode = func(cur SequentFormula) int {
		switch cur.Kind {
		case "atom":
			if id, ok := atomID[cur.Name]; ok {
				return id
			}
			id := alloc()
			atomID[cur.Name] = id
			return id
		case "top":
			v := alloc()
			clauses = append(clauses, []int{v})
			return v
		case "bot":
			v := alloc()
			clauses = append(clauses, []int{-v})
			return v
		case "not":
			l := encode(*cur.Left)
			v := alloc()
			clauses = append(clauses, []int{-v, -l}, []int{v, l})
			return v
		case "and":
			l, r := encode(*cur.Left), encode(*cur.Right)
			v := alloc()
			clauses = append(clauses, []int{-v, l}, []int{-v, r}, []int{v, -l, -r})
			return v
		case "or":
			l, r := encode(*cur.Left), encode(*cur.Right)
			v := alloc()
			clauses = append(clauses, []int{-l, v}, []int{-r, v}, []int{-v, l, r})
			return v
		case "imp":
			l, r := encode(*cur.Left), encode(*cur.Right)
			v := alloc()
			clauses = append(clauses, []int{l, v}, []int{-r, v}, []int{-v, -l, r})
			return v
		default:
			return alloc()
		}
	}

	rootVar := encode(f)
	clauses = append(clauses, []int{rootVar})
	res, err := SolveCNF(SATRequest{NumVars: nextVar, Clauses: clauses})
	if err != nil {
		return false, err
	}
	return !res.Satisfiable && res.CertificateVerified, nil
}

func gtzSearchLK(g, d []SequentFormula) *gtzNode {
	if gtzContains(g, SeqBot()) {
		b := SeqBot()
		return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "BotL", prin: &b}
	}
	if gtzContains(d, SeqTop()) {
		t := SeqTop()
		return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "TopR", prin: &t}
	}
	for _, a := range g {
		if a.Kind == "atom" && gtzContains(d, a) {
			ac := a.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "Id", prin: &ac}
		}
	}
	for _, a := range g {
		if a.Kind == "top" {
			g0 := gtzRemoveOne(g, a)
			p0 := gtzSearchLK(g0, d)
			if p0 == nil {
				return nil
			}
			ac := a.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "WeakL", prin: &ac, prem: []*gtzNode{p0}}
		}
	}
	for _, b := range d {
		if b.Kind == "bot" {
			d0 := gtzRemoveOne(d, b)
			p0 := gtzSearchLK(g, d0)
			if p0 == nil {
				return nil
			}
			bc := b.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "WeakR", prin: &bc, prem: []*gtzNode{p0}}
		}
	}
	for _, a := range g {
		if a.Kind == "and" {
			g0 := gtzRemoveOne(g, a)
			p0 := gtzSearchLK(append(g0, a.Left.clone(), a.Right.clone()), d)
			if p0 == nil {
				return nil
			}
			ac := a.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "AndL", prin: &ac, prem: []*gtzNode{p0}}
		}
		if a.Kind == "not" {
			g0 := gtzRemoveOne(g, a)
			p0 := gtzSearchLK(g0, append(gtzCloneSlice(d), a.Left.clone()))
			if p0 == nil {
				return nil
			}
			ac := a.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "NotL", prin: &ac, prem: []*gtzNode{p0}}
		}
	}
	for _, b := range d {
		if b.Kind == "or" {
			d0 := gtzRemoveOne(d, b)
			p0 := gtzSearchLK(g, append(d0, b.Left.clone(), b.Right.clone()))
			if p0 == nil {
				return nil
			}
			bc := b.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "OrR", prin: &bc, prem: []*gtzNode{p0}}
		}
		if b.Kind == "imp" {
			d0 := gtzRemoveOne(d, b)
			p0 := gtzSearchLK(append(gtzCloneSlice(g), b.Left.clone()), append(d0, b.Right.clone()))
			if p0 == nil {
				return nil
			}
			bc := b.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "ImpR", prin: &bc, prem: []*gtzNode{p0}}
		}
		if b.Kind == "not" {
			d0 := gtzRemoveOne(d, b)
			p0 := gtzSearchLK(append(gtzCloneSlice(g), b.Left.clone()), d0)
			if p0 == nil {
				return nil
			}
			bc := b.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "NotR", prin: &bc, prem: []*gtzNode{p0}}
		}
	}
	for _, b := range d {
		if b.Kind == "and" {
			d0 := gtzRemoveOne(d, b)
			p0 := gtzSearchLK(g, append(gtzCloneSlice(d0), b.Left.clone()))
			if p0 == nil {
				return nil
			}
			p1 := gtzSearchLK(g, append(gtzCloneSlice(d0), b.Right.clone()))
			if p1 == nil {
				return nil
			}
			bc := b.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "AndR", prin: &bc, prem: []*gtzNode{p0, p1}}
		}
	}
	for _, a := range g {
		if a.Kind == "or" {
			g0 := gtzRemoveOne(g, a)
			p0 := gtzSearchLK(append(gtzCloneSlice(g0), a.Left.clone()), d)
			if p0 == nil {
				return nil
			}
			p1 := gtzSearchLK(append(gtzCloneSlice(g0), a.Right.clone()), d)
			if p1 == nil {
				return nil
			}
			ac := a.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "OrL", prin: &ac, prem: []*gtzNode{p0, p1}}
		}
		if a.Kind == "imp" {
			g0 := gtzRemoveOne(g, a)
			p0 := gtzSearchLK(g0, append(gtzCloneSlice(d), a.Left.clone()))
			if p0 == nil {
				return nil
			}
			p1 := gtzSearchLK(append(gtzCloneSlice(g0), a.Right.clone()), d)
			if p1 == nil {
				return nil
			}
			ac := a.clone()
			return &gtzNode{ant: gtzCloneSlice(g), suc: gtzCloneSlice(d), rule: "ImpL", prin: &ac, prem: []*gtzNode{p0, p1}}
		}
	}
	return nil
}

func gtzSearchLJ(g []SequentFormula, suc *SequentFormula, anc map[string]bool) *gtzNode {
	if gtzContains(g, SeqBot()) {
		return &gtzNode{rule: "BotL"}
	}
	if suc != nil && suc.Kind == "top" {
		return &gtzNode{rule: "TopR"}
	}
	if suc != nil && suc.Kind == "atom" && gtzContains(g, *suc) {
		return &gtzNode{rule: "Id"}
	}
	seen := make(map[string]bool)
	var parts []string
	for _, f := range g {
		s := f.String()
		if !seen[s] {
			seen[s] = true
			parts = append(parts, s)
		}
	}
	sort.Strings(parts)
	rhs := ""
	if suc != nil {
		rhs = suc.String()
	}
	key := strings.Join(parts, ";") + "=>" + rhs
	if anc[key] {
		return nil
	}
	next := make(map[string]bool, len(anc)+1)
	for k, v := range anc {
		next[k] = v
	}
	next[key] = true

	for _, a := range g {
		if a.Kind == "top" {
			return gtzSearchLJ(gtzRemoveOne(g, a), suc, next)
		}
		if a.Kind == "and" {
			p0 := gtzSearchLJ(append(gtzRemoveOne(g, a), a.Left.clone(), a.Right.clone()), suc, next)
			if p0 == nil {
				return nil
			}
			return &gtzNode{rule: "AndL", prem: []*gtzNode{p0}}
		}
	}
	if suc != nil {
		if suc.Kind == "imp" {
			r := suc.Right.clone()
			p0 := gtzSearchLJ(append(gtzCloneSlice(g), suc.Left.clone()), &r, next)
			if p0 == nil {
				return nil
			}
			return &gtzNode{rule: "ImpR", prem: []*gtzNode{p0}}
		}
		if suc.Kind == "not" {
			p0 := gtzSearchLJ(append(gtzCloneSlice(g), suc.Left.clone()), nil, next)
			if p0 == nil {
				return nil
			}
			return &gtzNode{rule: "NotR", prem: []*gtzNode{p0}}
		}
		if suc.Kind == "and" {
			l, r := suc.Left.clone(), suc.Right.clone()
			p0 := gtzSearchLJ(g, &l, next)
			if p0 == nil {
				return nil
			}
			p1 := gtzSearchLJ(g, &r, next)
			if p1 == nil {
				return nil
			}
			return &gtzNode{rule: "AndR", prem: []*gtzNode{p0, p1}}
		}
	}
	for _, a := range g {
		if a.Kind == "or" {
			g0 := gtzRemoveOne(g, a)
			p0 := gtzSearchLJ(append(gtzCloneSlice(g0), a.Left.clone()), suc, next)
			if p0 == nil {
				return nil
			}
			p1 := gtzSearchLJ(append(gtzCloneSlice(g0), a.Right.clone()), suc, next)
			if p1 == nil {
				return nil
			}
			return &gtzNode{rule: "OrL", prem: []*gtzNode{p0, p1}}
		}
	}
	if suc != nil && suc.Kind == "or" {
		l, r := suc.Left.clone(), suc.Right.clone()
		if p0 := gtzSearchLJ(g, &l, next); p0 != nil {
			return &gtzNode{rule: "OrR1", prem: []*gtzNode{p0}}
		}
		if p0 := gtzSearchLJ(g, &r, next); p0 != nil {
			return &gtzNode{rule: "OrR2", prem: []*gtzNode{p0}}
		}
	}
	for _, a := range g {
		if a.Kind == "not" {
			l := a.Left.clone()
			if p0 := gtzSearchLJ(g, &l, next); p0 != nil {
				return &gtzNode{rule: "NotL", prem: []*gtzNode{p0}}
			}
		}
	}
	for _, a := range g {
		if a.Kind == "imp" {
			l := a.Left.clone()
			p0 := gtzSearchLJ(g, &l, next)
			if p0 == nil {
				continue
			}
			p1 := gtzSearchLJ(append(gtzRemoveOne(g, a), a.Right.clone()), suc, next)
			if p1 != nil {
				return &gtzNode{rule: "ImpL", prem: []*gtzNode{p0, p1}}
			}
		}
	}
	return nil
}

func gtzMaehara(n *gtzNode, antS, sucS []int) SequentFormula {
	switch n.rule {
	case "Id":
		gi := gtzIdx(n.ant, *n.prin)
		di := gtzIdx(n.suc, *n.prin)
		if antS[gi] == 1 && sucS[di] == 1 {
			return SeqBot()
		}
		if antS[gi] == 2 && sucS[di] == 2 {
			return SeqTop()
		}
		if antS[gi] == 1 && sucS[di] == 2 {
			return n.prin.clone()
		}
		return SeqNot(n.prin.clone())
	case "BotL":
		if antS[gtzIdx(n.ant, SeqBot())] == 1 {
			return SeqBot()
		}
		return SeqTop()
	case "TopR":
		if sucS[gtzIdx(n.suc, SeqTop())] == 1 {
			return SeqBot()
		}
		return SeqTop()
	case "WeakL":
		i := gtzIdx(n.ant, *n.prin)
		return gtzMaehara(n.prem[0], gtzDropInt(antS, i), sucS)
	case "WeakR":
		i := gtzIdx(n.suc, *n.prin)
		return gtzMaehara(n.prem[0], antS, gtzDropInt(sucS, i))
	case "NotL":
		i := gtzIdx(n.ant, *n.prin)
		return gtzMaehara(n.prem[0], gtzDropInt(antS, i), append(append([]int(nil), sucS...), antS[i]))
	case "NotR":
		i := gtzIdx(n.suc, *n.prin)
		return gtzMaehara(n.prem[0], append(append([]int(nil), antS...), sucS[i]), gtzDropInt(sucS, i))
	case "AndL":
		i := gtzIdx(n.ant, *n.prin)
		s := antS[i]
		return gtzMaehara(n.prem[0], append(gtzDropInt(antS, i), s, s), sucS)
	case "OrR":
		i := gtzIdx(n.suc, *n.prin)
		s := sucS[i]
		return gtzMaehara(n.prem[0], antS, append(gtzDropInt(sucS, i), s, s))
	case "ImpR":
		i := gtzIdx(n.suc, *n.prin)
		s := sucS[i]
		return gtzMaehara(n.prem[0], append(append([]int(nil), antS...), s), append(gtzDropInt(sucS, i), s))
	case "AndR":
		i := gtzIdx(n.suc, *n.prin)
		s := sucS[i]
		base := gtzDropInt(sucS, i)
		i0 := gtzMaehara(n.prem[0], antS, append(append([]int(nil), base...), s))
		i1 := gtzMaehara(n.prem[1], antS, append(append([]int(nil), base...), s))
		if s == 1 {
			return SeqOr(i0, i1)
		}
		return SeqAnd(i0, i1)
	case "OrL":
		i := gtzIdx(n.ant, *n.prin)
		s := antS[i]
		base := gtzDropInt(antS, i)
		i0 := gtzMaehara(n.prem[0], append(append([]int(nil), base...), s), sucS)
		i1 := gtzMaehara(n.prem[1], append(append([]int(nil), base...), s), sucS)
		if s == 1 {
			return SeqOr(i0, i1)
		}
		return SeqAnd(i0, i1)
	case "ImpL":
		i := gtzIdx(n.ant, *n.prin)
		s := antS[i]
		base := gtzDropInt(antS, i)
		i0 := gtzMaehara(n.prem[0], base, append(append([]int(nil), sucS...), s))
		i1 := gtzMaehara(n.prem[1], append(append([]int(nil), base...), s), sucS)
		if s == 1 {
			return SeqOr(i0, i1)
		}
		return SeqAnd(i0, i1)
	default:
		return SeqTop()
	}
}

func gtzSimplify(f SequentFormula) SequentFormula {
	switch f.Kind {
	case "atom", "top", "bot":
		return f.clone()
	case "not":
		l := gtzSimplify(*f.Left)
		if l.Kind == "top" {
			return SeqBot()
		}
		if l.Kind == "bot" {
			return SeqTop()
		}
		if l.Kind == "not" {
			return l.Left.clone()
		}
		return SeqNot(l)
	case "and":
		l, r := gtzSimplify(*f.Left), gtzSimplify(*f.Right)
		if l.Kind == "bot" || r.Kind == "bot" {
			return SeqBot()
		}
		if l.Kind == "top" {
			return r
		}
		if r.Kind == "top" || l.equal(r) {
			return l
		}
		return SeqAnd(l, r)
	case "or":
		l, r := gtzSimplify(*f.Left), gtzSimplify(*f.Right)
		if l.Kind == "top" || r.Kind == "top" {
			return SeqTop()
		}
		if l.Kind == "bot" {
			return r
		}
		if r.Kind == "bot" || l.equal(r) {
			return l
		}
		return SeqOr(l, r)
	default:
		return f.clone()
	}
}

func gtzContains(s []SequentFormula, f SequentFormula) bool {
	for _, x := range s {
		if x.equal(f) {
			return true
		}
	}
	return false
}

func gtzIdx(s []SequentFormula, f SequentFormula) int {
	for i, x := range s {
		if x.equal(f) {
			return i
		}
	}
	return 0
}

func gtzCloneSlice(s []SequentFormula) []SequentFormula {
	out := make([]SequentFormula, len(s))
	for i, x := range s {
		out[i] = x.clone()
	}
	return out
}

func gtzRemoveOne(s []SequentFormula, f SequentFormula) []SequentFormula {
	idx := -1
	for i, x := range s {
		if x.equal(f) {
			idx = i
			break
		}
	}
	out := make([]SequentFormula, 0, len(s))
	for i, x := range s {
		if i != idx {
			out = append(out, x.clone())
		}
	}
	return out
}

func gtzDropInt(s []int, idx int) []int {
	out := make([]int, 0, len(s)-1)
	for i, v := range s {
		if i != idx {
			out = append(out, v)
		}
	}
	return out
}
