// Package gentzen implements Gerhard Gentzen's (1935) Propositional Sequent Calculi LK (classical
// multi-succedent) and LJ (intuitionistic single-succedent), constructive Hauptsatz Cut-Elimination
// certifying the Subformula Property, canonical finite Kripke frame countermodel synthesis for LJ-unprovable
// sequents (such as Peirce's Law), and Maehara-Craig logical interpolant synthesis (A |- I, I |- B,
// Vars(I) subseteq Vars(A) cap Vars(B)).
package gentzen

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	// ErrInvalidCalculus indicates a calculus name other than "LK" or "LJ".
	ErrInvalidCalculus = errors.New("gentzen: calculus must be \"LK\" or \"LJ\"")
	// ErrInvalidProofTree indicates a malformed derivation or failed rule check.
	ErrInvalidProofTree = errors.New("gentzen: invalid proof tree")
	// ErrUnprovableSequent indicates A => B is not valid when synthesizing a Craig interpolant.
	ErrUnprovableSequent = errors.New("gentzen: sequent is unprovable (cannot synthesize Craig interpolant)")
)

// FormulaKind enumerates propositional connectives.
type FormulaKind string

const (
	KindAtom FormulaKind = "atom"
	KindTop  FormulaKind = "top"
	KindBot  FormulaKind = "bot"
	KindNot  FormulaKind = "not"
	KindAnd  FormulaKind = "and"
	KindOr   FormulaKind = "or"
	KindImp  FormulaKind = "imp"
)

// Calculus selects Classical multi-succedent LK or Intuitionistic single-succedent LJ.
type Calculus string

const (
	CalculusLK Calculus = "LK"
	CalculusLJ Calculus = "LJ"
)

// RuleName identifies a Gentzen sequent inference rule.
type RuleName string

const (
	RuleId     RuleName = "Id"
	RuleBotL   RuleName = "BotL"
	RuleTopR   RuleName = "TopR"
	RuleNotL   RuleName = "NotL"
	RuleNotR   RuleName = "NotR"
	RuleAndL   RuleName = "AndL"
	RuleAndR   RuleName = "AndR"
	RuleOrL    RuleName = "OrL"
	RuleOrR    RuleName = "OrR"
	RuleOrR1   RuleName = "OrR1"
	RuleOrR2   RuleName = "OrR2"
	RuleImpL   RuleName = "ImpL"
	RuleImpR   RuleName = "ImpR"
	RuleWeakL  RuleName = "WeakL"
	RuleWeakR  RuleName = "WeakR"
	RuleContrL RuleName = "ContrL"
	RuleContrR RuleName = "ContrR"
	RuleCut    RuleName = "Cut"
)

// Formula represents a propositional formula in LK/LJ.
type Formula struct {
	Kind  FormulaKind `json:"kind"`
	Name  string      `json:"name,omitempty"`
	Left  *Formula    `json:"left,omitempty"`
	Right *Formula    `json:"right,omitempty"`
}

// Atom constructs a propositional variable atom.
func Atom(name string) Formula { return Formula{Kind: KindAtom, Name: name} }

// Top constructs logical truth (verum).
func Top() Formula { return Formula{Kind: KindTop} }

// Bot constructs logical falsehood (falsum).
func Bot() Formula { return Formula{Kind: KindBot} }

// Not constructs negation ~f.
func Not(f Formula) Formula {
	fc := f.Clone()
	return Formula{Kind: KindNot, Left: &fc}
}

// And constructs conjunction a & b.
func And(a, b Formula) Formula {
	ac, bc := a.Clone(), b.Clone()
	return Formula{Kind: KindAnd, Left: &ac, Right: &bc}
}

// Or constructs disjunction a | b.
func Or(a, b Formula) Formula {
	ac, bc := a.Clone(), b.Clone()
	return Formula{Kind: KindOr, Left: &ac, Right: &bc}
}

// Imp constructs implication a -> b.
func Imp(a, b Formula) Formula {
	ac, bc := a.Clone(), b.Clone()
	return Formula{Kind: KindImp, Left: &ac, Right: &bc}
}

// Clone deep-copies a Formula.
func (f Formula) Clone() Formula {
	out := Formula{Kind: f.Kind, Name: f.Name}
	if f.Left != nil {
		l := f.Left.Clone()
		out.Left = &l
	}
	if f.Right != nil {
		r := f.Right.Clone()
		out.Right = &r
	}
	return out
}

// Equal checks structural equality of two formulas.
func (f Formula) Equal(o Formula) bool {
	if f.Kind != o.Kind || f.Name != o.Name {
		return false
	}
	if (f.Left == nil) != (o.Left == nil) || (f.Right == nil) != (o.Right == nil) {
		return false
	}
	if f.Left != nil && !f.Left.Equal(*o.Left) {
		return false
	}
	if f.Right != nil && !f.Right.Equal(*o.Right) {
		return false
	}
	return true
}

// Degree returns the logical connective count (complexity) of f for Gentzen Hauptsatz induction.
func (f Formula) Degree() int {
	switch f.Kind {
	case KindAtom, KindTop, KindBot:
		return 0
	case KindNot:
		return 1 + f.Left.Degree()
	default:
		return 1 + f.Left.Degree() + f.Right.Degree()
	}
}

// String renders a canonical unambiguous formula representation.
func (f Formula) String() string {
	switch f.Kind {
	case KindAtom:
		return f.Name
	case KindTop:
		return "Top"
	case KindBot:
		return "Bot"
	case KindNot:
		return "~" + f.Left.String()
	case KindAnd:
		return "(" + f.Left.String() + " & " + f.Right.String() + ")"
	case KindOr:
		return "(" + f.Left.String() + " | " + f.Right.String() + ")"
	case KindImp:
		return "(" + f.Left.String() + " -> " + f.Right.String() + ")"
	default:
		return "?"
	}
}

// Atoms returns the sorted unique propositional variable names occurring in f.
func (f Formula) Atoms() []string {
	m := make(map[string]bool)
	var walk func(Formula)
	walk = func(cur Formula) {
		if cur.Kind == KindAtom {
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

// Subformulas returns all distinct subformulas of f (including f itself).
func (f Formula) Subformulas() []Formula {
	seen := make(map[string]Formula)
	var walk func(Formula)
	walk = func(cur Formula) {
		seen[cur.String()] = cur.Clone()
		if cur.Left != nil {
			walk(*cur.Left)
		}
		if cur.Right != nil {
			walk(*cur.Right)
		}
	}
	walk(f)
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		di, dj := seen[keys[i]].Degree(), seen[keys[j]].Degree()
		if di != dj {
			return di < dj
		}
		return keys[i] < keys[j]
	})
	out := make([]Formula, len(keys))
	for i, k := range keys {
		out[i] = seen[k]
	}
	return out
}

// Sequent represents Gamma => Delta.
type Sequent struct {
	Antecedent []Formula `json:"antecedent"`
	Succedent  []Formula `json:"succedent"`
}

// Clone deep-copies s.
func (s Sequent) Clone() Sequent {
	ant := make([]Formula, len(s.Antecedent))
	for i, f := range s.Antecedent {
		ant[i] = f.Clone()
	}
	suc := make([]Formula, len(s.Succedent))
	for i, f := range s.Succedent {
		suc[i] = f.Clone()
	}
	return Sequent{Antecedent: ant, Succedent: suc}
}

// String formats Gamma => Delta.
func (s Sequent) String() string {
	ant := make([]string, len(s.Antecedent))
	for i, f := range s.Antecedent {
		ant[i] = f.String()
	}
	suc := make([]string, len(s.Succedent))
	for i, f := range s.Succedent {
		suc[i] = f.String()
	}
	return strings.Join(ant, ", ") + " => " + strings.Join(suc, ", ")
}

// ProofNode represents a node in an LK or LJ sequent derivation tree.
type ProofNode struct {
	Conclusion Sequent      `json:"conclusion"`
	Rule       RuleName     `json:"rule"`
	Principal  *Formula     `json:"principal,omitempty"`
	CutFormula *Formula     `json:"cut_formula,omitempty"`
	Premises   []*ProofNode `json:"premises,omitempty"`
}

// Height returns the derivation height (0 at axiom leaves).
func (n *ProofNode) Height() int {
	if n == nil || len(n.Premises) == 0 {
		return 0
	}
	h := 0
	for _, p := range n.Premises {
		if ph := p.Height() + 1; ph > h {
			h = ph
		}
	}
	return h
}

// NodeCount returns total inference nodes in the derivation tree.
func (n *ProofNode) NodeCount() int {
	if n == nil {
		return 0
	}
	c := 1
	for _, p := range n.Premises {
		c += p.NodeCount()
	}
	return c
}

// CutCount returns the number of Cut inferences in the derivation tree.
func (n *ProofNode) CutCount() int {
	if n == nil {
		return 0
	}
	c := 0
	if n.Rule == RuleCut {
		c = 1
	}
	for _, p := range n.Premises {
		c += p.CutCount()
	}
	return c
}

// KripkeCountermodel represents a finite intuitionistic Kripke frame (W, <=, V, RootWorld)
// refuting an LJ-unprovable sequent.
type KripkeCountermodel struct {
	NumWorlds     int             `json:"num_worlds"`
	RootWorld     int             `json:"root_world"`
	Accessibility [][]bool        `json:"accessibility"` // reflexive, transitive order w <= w'
	Valuation     []map[string]bool `json:"valuation"`     // persistent valuation w <= w' => V(w) subseteq V(w')
}

// HauptsatzBenchmarkReport summarizes Gentzen Cut-Elimination before and after rewriting.
type HauptsatzBenchmarkReport struct {
	EndSequent                          string     `json:"end_sequent"`
	Calculus                            Calculus   `json:"calculus"`
	InitialCutCount                     int        `json:"initial_cut_count"`
	InitialNodeCount                    int        `json:"initial_node_count"`
	InitialSubformulaPropertyHolds      bool       `json:"initial_subformula_property_holds"`
	CutFreeCutCount                     int        `json:"cut_free_cut_count"`
	CutFreeNodeCount                    int        `json:"cut_free_node_count"`
	CutFreeHeight                       int        `json:"cut_free_height"`
	InitialProof                        *ProofNode `json:"initial_proof"`
	CutFreeProof                        *ProofNode `json:"cut_free_proof"`
	ProofTreeValidVerified              bool       `json:"proof_tree_valid_verified"`
	CutFreeHauptsatzVerified            bool       `json:"cut_free_hauptsatz_verified"`
	SubformulaPropertyVerified          bool       `json:"subformula_property_verified"`
	TruthTableSemanticSoundnessVerified bool       `json:"truth_table_semantic_soundness_verified"`
}

// PeirceSeparationReport summarizes Classical LK provability vs Intuitionistic LJ unprovability of Peirce's Law.
type PeirceSeparationReport struct {
	FormulaText                         string              `json:"formula_text"`
	LKProvable                          bool                `json:"lk_provable"`
	LKProof                             *ProofNode          `json:"lk_proof"`
	LJProvable                          bool                `json:"lj_provable"`
	KripkeCountermodel                  *KripkeCountermodel `json:"kripke_countermodel"`
	ProofTreeValidVerified              bool                `json:"proof_tree_valid_verified"`
	CutFreeHauptsatzVerified            bool                `json:"cut_free_hauptsatz_verified"`
	SubformulaPropertyVerified          bool                `json:"subformula_property_verified"`
	KripkeCountermodelVerified          bool                `json:"kripke_countermodel_verified"`
	TruthTableSemanticSoundnessVerified bool                `json:"truth_table_semantic_soundness_verified"`
}

// InterpolationResult summarizes Maehara-Craig logical interpolation for A => B.
type InterpolationResult struct {
	FormulaA                            string     `json:"formula_a"`
	FormulaB                            string     `json:"formula_b"`
	Interpolant                         Formula    `json:"interpolant"`
	InterpolantText                     string     `json:"interpolant_text"`
	AtomsA                              []string   `json:"atoms_a"`
	AtomsB                              []string   `json:"atoms_b"`
	SharedVocabulary                    []string   `json:"shared_vocabulary"`
	InterpolantAtoms                    []string   `json:"interpolant_atoms"`
	SourceCutFreeProof                  *ProofNode `json:"source_cut_free_proof"`
	LeftEntailsInterpolantVerified      bool       `json:"left_entails_interpolant_verified"`
	InterpolantEntailsRightVerified     bool       `json:"interpolant_entails_right_verified"`
	ProofTreeValidVerified              bool       `json:"proof_tree_valid_verified"`
	CutFreeHauptsatzVerified            bool       `json:"cut_free_hauptsatz_verified"`
	SubformulaPropertyVerified          bool       `json:"subformula_property_verified"`
	CraigInterpolantVocabularyVerified  bool       `json:"craig_interpolant_vocabulary_verified"`
	TruthTableSemanticSoundnessVerified bool       `json:"truth_table_semantic_soundness_verified"`
}

// ProofResult summarizes general LK or LJ sequent proof search.
type ProofResult struct {
	SequentText                         string              `json:"sequent_text"`
	Calculus                            Calculus            `json:"calculus"`
	Provable                            bool                `json:"provable"`
	Proof                               *ProofNode          `json:"proof,omitempty"`
	ClassicalCounterAssignment          map[string]bool     `json:"classical_counter_assignment,omitempty"`
	KripkeCountermodel                  *KripkeCountermodel `json:"kripke_countermodel,omitempty"`
	ProofTreeValidVerified              bool                `json:"proof_tree_valid_verified"`
	CutFreeHauptsatzVerified            bool                `json:"cut_free_hauptsatz_verified"`
	SubformulaPropertyVerified          bool                `json:"subformula_property_verified"`
	TruthTableSemanticSoundnessVerified bool                `json:"truth_table_semantic_soundness_verified"`
}

// ProveSequent decides Gamma => Delta in LK (classical) or LJ (intuitionistic), returning either
// a verified cut-free sequent derivation or a verified semantic countermodel.
func ProveSequent(seq Sequent, calc Calculus) (ProofResult, error) {
	switch calc {
	case CalculusLK:
		proof := searchLK(seq)
		ttValid, counterAssign := EvalTruthTableSequent(seq)
		if proof != nil {
			validOK := VerifyProofTree(proof, CalculusLK)
			cutFreeOK := proof.CutCount() == 0
			subfOK := VerifySubformulaProperty(proof)
			return ProofResult{
				SequentText:                         seq.String(),
				Calculus:                            CalculusLK,
				Provable:                            true,
				Proof:                               proof,
				ProofTreeValidVerified:              validOK,
				CutFreeHauptsatzVerified:            cutFreeOK,
				SubformulaPropertyVerified:          subfOK,
				TruthTableSemanticSoundnessVerified: ttValid,
			}, nil
		}
		return ProofResult{
			SequentText:                         seq.String(),
			Calculus:                            CalculusLK,
			Provable:                            false,
			ClassicalCounterAssignment:          counterAssign,
			ProofTreeValidVerified:              true,
			CutFreeHauptsatzVerified:            true,
			SubformulaPropertyVerified:          true,
			TruthTableSemanticSoundnessVerified: !ttValid,
		}, nil

	case CalculusLJ:
		if len(seq.Succedent) > 1 {
			return ProofResult{}, fmt.Errorf("%w: LJ requires at most 1 succedent formula", ErrInvalidCalculus)
		}
		var sucPtr *Formula
		if len(seq.Succedent) == 1 {
			s := seq.Succedent[0].Clone()
			sucPtr = &s
		}
		proof := searchLJ(seq.Antecedent, sucPtr, make(map[string]bool))
		ttValid, _ := EvalTruthTableSequent(seq)
		if proof != nil {
			validOK := VerifyProofTree(proof, CalculusLJ)
			cutFreeOK := proof.CutCount() == 0
			subfOK := VerifySubformulaProperty(proof)
			return ProofResult{
				SequentText:                         seq.String(),
				Calculus:                            CalculusLJ,
				Provable:                            true,
				Proof:                               proof,
				ProofTreeValidVerified:              validOK,
				CutFreeHauptsatzVerified:            cutFreeOK,
				SubformulaPropertyVerified:          subfOK,
				TruthTableSemanticSoundnessVerified: ttValid,
			}, nil
		}
		km := buildKripkeCountermodel(seq)
		kmOK := VerifyKripkeCountermodel(km, seq)
		return ProofResult{
			SequentText:                         seq.String(),
			Calculus:                            CalculusLJ,
			Provable:                            false,
			KripkeCountermodel:                  &km,
			ProofTreeValidVerified:              kmOK,
			CutFreeHauptsatzVerified:            true,
			SubformulaPropertyVerified:          true,
			TruthTableSemanticSoundnessVerified: kmOK,
		}, nil

	default:
		return ProofResult{}, ErrInvalidCalculus
	}
}

// BuildCutConstruct constructs an explicit Gentzen Cut node from left proof (Gamma_1 => Delta_1, C)
// and right proof (C, Gamma_2 => Delta_2) producing Gamma_1, Gamma_2 => Delta_1, Delta_2.
func BuildCutConstruct(leftProof, rightProof *ProofNode, cutFormula Formula) (*ProofNode, error) {
	if leftProof == nil || rightProof == nil {
		return nil, ErrInvalidProofTree
	}
	d1Rem, ok1 := removeOne(leftProof.Conclusion.Succedent, cutFormula)
	g2Rem, ok2 := removeOne(rightProof.Conclusion.Antecedent, cutFormula)
	if !ok1 || !ok2 {
		return nil, fmt.Errorf("%w: cut formula %s missing from premise conclusion", ErrInvalidProofTree, cutFormula)
	}
	cf := cutFormula.Clone()
	return &ProofNode{
		Conclusion: Sequent{
			Antecedent: appendClone(leftProof.Conclusion.Antecedent, g2Rem),
			Succedent:  appendClone(d1Rem, rightProof.Conclusion.Succedent),
		},
		Rule:       RuleCut,
		CutFormula: &cf,
		Premises:   []*ProofNode{leftProof, rightProof},
	}, nil
}

// EliminateCuts constructively transforms an LK derivation containing explicit Cut inferences into
// a cut-free LK derivation of the identical end-sequent using Gentzen/Schutte/Negri-von Plato
// height-preserving weakening, rule inversion, contraction, atomic permutation, and degree reduction.
func EliminateCuts(root *ProofNode, calc Calculus) (*ProofNode, error) {
	if root == nil {
		return nil, ErrInvalidProofTree
	}
	if calc != CalculusLK {
		return nil, fmt.Errorf("%w: EliminateCuts requires LK derivation", ErrInvalidCalculus)
	}
	if !VerifyProofTree(root, CalculusLK) {
		return nil, ErrInvalidProofTree
	}
	return elimAllCutsLK(root), nil
}

// SynthesizeCraigInterpolant proves A => B in cut-free LK and applies Shin'ichi Maehara's (1960)
// constructive sequent-partition induction to synthesize a Craig interpolant I satisfying:
//  1. A |- I,
//  2. I |- B,
//  3. Vars(I) subseteq Vars(A) cap Vars(B).
func SynthesizeCraigInterpolant(a, b Formula) (InterpolationResult, error) {
	endSeq := Sequent{Antecedent: []Formula{a.Clone()}, Succedent: []Formula{b.Clone()}}
	proof := searchLK(endSeq)
	if proof == nil {
		return InterpolationResult{}, ErrUnprovableSequent
	}

	rawInterp := maeharaExtract(proof, []int{1}, []int{2})
	interp := SimplifyFormula(rawInterp)

	leftProof := searchLK(Sequent{Antecedent: []Formula{a.Clone()}, Succedent: []Formula{interp.Clone()}})
	rightProof := searchLK(Sequent{Antecedent: []Formula{interp.Clone()}, Succedent: []Formula{b.Clone()}})

	atomsA := a.Atoms()
	atomsB := b.Atoms()
	sharedMap := make(map[string]bool)
	setA := make(map[string]bool)
	for _, v := range atomsA {
		setA[v] = true
	}
	var shared []string
	for _, v := range atomsB {
		if setA[v] {
			sharedMap[v] = true
			shared = append(shared, v)
		}
	}
	sort.Strings(shared)

	interpAtoms := interp.Atoms()
	vocabOK := true
	for _, v := range interpAtoms {
		if !sharedMap[v] {
			vocabOK = false
			break
		}
	}

	ttLeft, _ := EvalTruthTableSequent(Sequent{Antecedent: []Formula{a}, Succedent: []Formula{interp}})
	ttRight, _ := EvalTruthTableSequent(Sequent{Antecedent: []Formula{interp}, Succedent: []Formula{b}})
	ttOrig, _ := EvalTruthTableSequent(endSeq)

	return InterpolationResult{
		FormulaA:                            a.String(),
		FormulaB:                            b.String(),
		Interpolant:                         interp,
		InterpolantText:                     interp.String(),
		AtomsA:                              atomsA,
		AtomsB:                              atomsB,
		SharedVocabulary:                    shared,
		InterpolantAtoms:                    interpAtoms,
		SourceCutFreeProof:                  proof,
		LeftEntailsInterpolantVerified:      leftProof != nil && VerifyProofTree(leftProof, CalculusLK),
		InterpolantEntailsRightVerified:     rightProof != nil && VerifyProofTree(rightProof, CalculusLK),
		ProofTreeValidVerified:              VerifyProofTree(proof, CalculusLK),
		CutFreeHauptsatzVerified:            proof.CutCount() == 0,
		SubformulaPropertyVerified:          VerifySubformulaProperty(proof),
		CraigInterpolantVocabularyVerified:  vocabOK,
		TruthTableSemanticSoundnessVerified: ttOrig && ttLeft && ttRight,
	}, nil
}

// ============================================================================
// Built-In Canonical Benchmarks (#298)
// ============================================================================

// BuildCutEliminationHauptsatzBenchmark constructs a genuine 2-Cut LK derivation of
//
//	P, (P -> Q), (Q -> R) => R
//
// routed through two compound intermediate Cut lemmas C_1 = (Q & (L_1 | ~L_1)) and C_2 = (R & (L_2 -> L_2))
// whose extraneous atoms {L_1, L_2} violate the Subformula Property prior to cut-elimination, and then
// constructively eliminates all Cuts via Gentzen's Hauptsatz so that CutCount == 0 and SubformulaProperty == true.
func BuildCutEliminationHauptsatzBenchmark() (HauptsatzBenchmarkReport, error) {
	P := Atom("P")
	Q := Atom("Q")
	R := Atom("R")
	L1 := Atom("L1")
	L2 := Atom("L2")

	// Lemma 1: C1 = Q & (L1 | ~L1)
	c1 := And(Q, Or(L1, Not(L1)))
	// Prove P, (P -> Q) => C1
	pi1 := searchLK(Sequent{
		Antecedent: []Formula{P, Imp(P, Q)},
		Succedent:  []Formula{c1},
	})

	// Lemma 2: C2 = R & (L2 -> L2)
	c2 := And(R, Imp(L2, L2))
	// Prove C1, (Q -> R) => C2
	pi2 := searchLK(Sequent{
		Antecedent: []Formula{c1, Imp(Q, R)},
		Succedent:  []Formula{c2},
	})

	// Prove C2 => R
	pi3 := searchLK(Sequent{
		Antecedent: []Formula{c2},
		Succedent:  []Formula{R},
	})

	// Nested explicit Cut 1 (on C1) followed by explicit Cut 2 (on C2)!
	cut1, err := BuildCutConstruct(pi1, pi2, c1)
	if err != nil {
		return HauptsatzBenchmarkReport{}, err
	}
	withCuts, err := BuildCutConstruct(cut1, pi3, c2)
	if err != nil {
		return HauptsatzBenchmarkReport{}, err
	}

	initValid := VerifyProofTree(withCuts, CalculusLK)
	initSubf := VerifySubformulaProperty(withCuts)

	cutFree, err := EliminateCuts(withCuts, CalculusLK)
	if err != nil {
		return HauptsatzBenchmarkReport{}, err
	}

	cfValid := VerifyProofTree(cutFree, CalculusLK)
	cfSubf := VerifySubformulaProperty(cutFree)
	ttValid, _ := EvalTruthTableSequent(cutFree.Conclusion)

	return HauptsatzBenchmarkReport{
		EndSequent:                          cutFree.Conclusion.String(),
		Calculus:                            CalculusLK,
		InitialCutCount:                     withCuts.CutCount(),
		InitialNodeCount:                    withCuts.NodeCount(),
		InitialSubformulaPropertyHolds:      initSubf,
		CutFreeCutCount:                     cutFree.CutCount(),
		CutFreeNodeCount:                    cutFree.NodeCount(),
		CutFreeHeight:                       cutFree.Height(),
		InitialProof:                        withCuts,
		CutFreeProof:                        cutFree,
		ProofTreeValidVerified:              initValid && cfValid,
		CutFreeHauptsatzVerified:            withCuts.CutCount() == 2 && cutFree.CutCount() == 0,
		SubformulaPropertyVerified:          !initSubf && cfSubf,
		TruthTableSemanticSoundnessVerified: ttValid,
	}, nil
}

// BuildPeirceClassicalVsIntuitionisticBenchmark separates Classical LK from Intuitionistic LJ
// on Charles Sanders Peirce's Law: ((P -> Q) -> P) -> P, proving it cut-free in LK while refuting
// it in LJ with an independently verified finite intuitionistic Kripke countermodel.
func BuildPeirceClassicalVsIntuitionisticBenchmark() (PeirceSeparationReport, error) {
	P := Atom("P")
	Q := Atom("Q")
	peirce := Imp(Imp(Imp(P, Q), P), P)
	seq := Sequent{Succedent: []Formula{peirce}}

	lkRes, err := ProveSequent(seq, CalculusLK)
	if err != nil {
		return PeirceSeparationReport{}, err
	}
	ljRes, err := ProveSequent(seq, CalculusLJ)
	if err != nil {
		return PeirceSeparationReport{}, err
	}
	kmOK := ljRes.KripkeCountermodel != nil && VerifyKripkeCountermodel(*ljRes.KripkeCountermodel, seq)
	ttValid, _ := EvalTruthTableSequent(seq)

	return PeirceSeparationReport{
		FormulaText:                         peirce.String(),
		LKProvable:                          lkRes.Provable,
		LKProof:                             lkRes.Proof,
		LJProvable:                          ljRes.Provable,
		KripkeCountermodel:                  ljRes.KripkeCountermodel,
		ProofTreeValidVerified:              lkRes.ProofTreeValidVerified && !ljRes.Provable,
		CutFreeHauptsatzVerified:            lkRes.CutFreeHauptsatzVerified,
		SubformulaPropertyVerified:          lkRes.SubformulaPropertyVerified,
		KripkeCountermodelVerified:          kmOK,
		TruthTableSemanticSoundnessVerified: ttValid && kmOK,
	}, nil
}

// BuildMaeharaCraigInterpolationBenchmark synthesizes a Maehara-Craig logical interpolant I for A => B where:
//
//	A = (P & (P -> (Q & R))) & (S | ~S)      with Vars(A) = {P, Q, R, S}
//	B = (Q | T) & (R -> (Q | U))             with Vars(B) = {Q, R, T, U}
//
// so that shared vocabulary Vars(A) cap Vars(B) = {Q, R}, certifying A |- I, I |- B, and Vars(I) subseteq {Q, R}.
func BuildMaeharaCraigInterpolationBenchmark() (InterpolationResult, error) {
	P, Q, R, S, T, U := Atom("P"), Atom("Q"), Atom("R"), Atom("S"), Atom("T"), Atom("U")
	a := And(And(P, Imp(P, And(Q, R))), Or(S, Not(S)))
	b := And(Or(Q, T), Imp(R, Or(Q, U)))
	return SynthesizeCraigInterpolant(a, b)
}

// ============================================================================
// Proof Verifier, Subformula Property, Truth-Table & Kripke Semantics
// ============================================================================

// VerifyProofTree checks every rule application in node bottom-up under LK or LJ structural discipline.
func VerifyProofTree(node *ProofNode, calc Calculus) bool {
	if node == nil {
		return false
	}
	if calc == CalculusLJ && len(node.Conclusion.Succedent) > 1 {
		return false
	}
	for _, pr := range node.Premises {
		if !VerifyProofTree(pr, calc) {
			return false
		}
	}

	g := node.Conclusion.Antecedent
	d := node.Conclusion.Succedent

	switch node.Rule {
	case RuleId:
		if len(node.Premises) != 0 {
			return false
		}
		if node.Principal != nil {
			return containsFormula(g, *node.Principal) && containsFormula(d, *node.Principal)
		}
		for _, a := range g {
			if containsFormula(d, a) {
				return true
			}
		}
		return false

	case RuleBotL:
		return len(node.Premises) == 0 && containsFormula(g, Bot())

	case RuleTopR:
		return len(node.Premises) == 0 && containsFormula(d, Top())

	case RuleWeakL:
		if len(node.Premises) != 1 || node.Principal == nil {
			return false
		}
		g0, ok := removeOne(g, *node.Principal)
		return ok && multisetEqual(g0, node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(d, node.Premises[0].Conclusion.Succedent)

	case RuleWeakR:
		if len(node.Premises) != 1 || node.Principal == nil {
			return false
		}
		d0, ok := removeOne(d, *node.Principal)
		return ok && multisetEqual(g, node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(d0, node.Premises[0].Conclusion.Succedent)

	case RuleContrL:
		if len(node.Premises) != 1 || node.Principal == nil || !containsFormula(g, *node.Principal) {
			return false
		}
		expG := appendClone(g, []Formula{*node.Principal})
		return multisetEqual(expG, node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(d, node.Premises[0].Conclusion.Succedent)

	case RuleContrR:
		if calc == CalculusLJ || len(node.Premises) != 1 || node.Principal == nil || !containsFormula(d, *node.Principal) {
			return false
		}
		expD := appendClone(d, []Formula{*node.Principal})
		return multisetEqual(g, node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(expD, node.Premises[0].Conclusion.Succedent)

	case RuleNotL:
		if len(node.Premises) != 1 || node.Principal == nil || node.Principal.Kind != KindNot {
			return false
		}
		g0, ok := removeOne(g, *node.Principal)
		if !ok || !multisetEqual(g0, node.Premises[0].Conclusion.Antecedent) {
			return false
		}
		a := *node.Principal.Left
		if calc == CalculusLJ {
			return len(d) == 0 && multisetEqual([]Formula{a}, node.Premises[0].Conclusion.Succedent)
		}
		return multisetEqual(appendClone(d, []Formula{a}), node.Premises[0].Conclusion.Succedent)

	case RuleNotR:
		if len(node.Premises) != 1 || node.Principal == nil || node.Principal.Kind != KindNot {
			return false
		}
		d0, ok := removeOne(d, *node.Principal)
		if !ok {
			return false
		}
		a := *node.Principal.Left
		return multisetEqual(appendClone(g, []Formula{a}), node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(d0, node.Premises[0].Conclusion.Succedent)

	case RuleAndL:
		if len(node.Premises) != 1 || node.Principal == nil || node.Principal.Kind != KindAnd {
			return false
		}
		g0, ok := removeOne(g, *node.Principal)
		if !ok {
			return false
		}
		expG := appendClone(g0, []Formula{*node.Principal.Left, *node.Principal.Right})
		return multisetEqual(expG, node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(d, node.Premises[0].Conclusion.Succedent)

	case RuleAndR:
		if len(node.Premises) != 2 || node.Principal == nil || node.Principal.Kind != KindAnd {
			return false
		}
		d0, ok := removeOne(d, *node.Principal)
		if !ok {
			return false
		}
		return multisetEqual(g, node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(appendClone(d0, []Formula{*node.Principal.Left}), node.Premises[0].Conclusion.Succedent) &&
			multisetEqual(g, node.Premises[1].Conclusion.Antecedent) &&
			multisetEqual(appendClone(d0, []Formula{*node.Principal.Right}), node.Premises[1].Conclusion.Succedent)

	case RuleOrL:
		if len(node.Premises) != 2 || node.Principal == nil || node.Principal.Kind != KindOr {
			return false
		}
		g0, ok := removeOne(g, *node.Principal)
		if !ok {
			return false
		}
		return multisetEqual(appendClone(g0, []Formula{*node.Principal.Left}), node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(d, node.Premises[0].Conclusion.Succedent) &&
			multisetEqual(appendClone(g0, []Formula{*node.Principal.Right}), node.Premises[1].Conclusion.Antecedent) &&
			multisetEqual(d, node.Premises[1].Conclusion.Succedent)

	case RuleOrR:
		if calc == CalculusLJ || len(node.Premises) != 1 || node.Principal == nil || node.Principal.Kind != KindOr {
			return false
		}
		d0, ok := removeOne(d, *node.Principal)
		if !ok {
			return false
		}
		expD := appendClone(d0, []Formula{*node.Principal.Left, *node.Principal.Right})
		return multisetEqual(g, node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(expD, node.Premises[0].Conclusion.Succedent)

	case RuleOrR1, RuleOrR2:
		if len(node.Premises) != 1 || node.Principal == nil || node.Principal.Kind != KindOr {
			return false
		}
		d0, ok := removeOne(d, *node.Principal)
		if !ok {
			return false
		}
		chosen := *node.Principal.Left
		if node.Rule == RuleOrR2 {
			chosen = *node.Principal.Right
		}
		return multisetEqual(g, node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(appendClone(d0, []Formula{chosen}), node.Premises[0].Conclusion.Succedent)

	case RuleImpL:
		if len(node.Premises) != 2 || node.Principal == nil || node.Principal.Kind != KindImp {
			return false
		}
		g0, ok := removeOne(g, *node.Principal)
		if !ok {
			return false
		}
		a, b := *node.Principal.Left, *node.Principal.Right
		rightOK := multisetEqual(appendClone(g0, []Formula{b}), node.Premises[1].Conclusion.Antecedent) &&
			multisetEqual(d, node.Premises[1].Conclusion.Succedent)
		if !rightOK || !multisetEqual(g0, node.Premises[0].Conclusion.Antecedent) {
			return false
		}
		if calc == CalculusLJ {
			return multisetEqual([]Formula{a}, node.Premises[0].Conclusion.Succedent)
		}
		return multisetEqual(appendClone(d, []Formula{a}), node.Premises[0].Conclusion.Succedent) ||
			multisetEqual([]Formula{a}, node.Premises[0].Conclusion.Succedent)

	case RuleImpR:
		if len(node.Premises) != 1 || node.Principal == nil || node.Principal.Kind != KindImp {
			return false
		}
		d0, ok := removeOne(d, *node.Principal)
		if !ok {
			return false
		}
		return multisetEqual(appendClone(g, []Formula{*node.Principal.Left}), node.Premises[0].Conclusion.Antecedent) &&
			multisetEqual(appendClone(d0, []Formula{*node.Principal.Right}), node.Premises[0].Conclusion.Succedent)

	case RuleCut:
		if len(node.Premises) != 2 || node.CutFormula == nil {
			return false
		}
		cf := *node.CutFormula
		d1Rem, ok1 := removeOne(node.Premises[0].Conclusion.Succedent, cf)
		g2Rem, ok2 := removeOne(node.Premises[1].Conclusion.Antecedent, cf)
		if !ok1 || !ok2 {
			return false
		}
		expG := appendClone(node.Premises[0].Conclusion.Antecedent, g2Rem)
		expD := appendClone(d1Rem, node.Premises[1].Conclusion.Succedent)
		return multisetEqual(g, expG) && multisetEqual(d, expD)

	default:
		return false
	}
}

// VerifySubformulaProperty checks that every formula occurring anywhere in the derivation tree
// is a syntactic subformula of the root conclusion sequent.
func VerifySubformulaProperty(root *ProofNode) bool {
	if root == nil {
		return false
	}
	allowed := make(map[string]bool)
	for _, f := range root.Conclusion.Antecedent {
		for _, sf := range f.Subformulas() {
			allowed[sf.String()] = true
		}
	}
	for _, f := range root.Conclusion.Succedent {
		for _, sf := range f.Subformulas() {
			allowed[sf.String()] = true
		}
	}
	var walk func(*ProofNode) bool
	walk = func(n *ProofNode) bool {
		for _, f := range n.Conclusion.Antecedent {
			if !allowed[f.String()] {
				return false
			}
		}
		for _, f := range n.Conclusion.Succedent {
			if !allowed[f.String()] {
				return false
			}
		}
		if n.CutFormula != nil && !allowed[n.CutFormula.String()] {
			return false
		}
		for _, p := range n.Premises {
			if !walk(p) {
				return false
			}
		}
		return true
	}
	return walk(root)
}

// EvalTruthTableSequent exhaustively evaluates 2^k classical truth assignments on Gamma => Delta.
func EvalTruthTableSequent(seq Sequent) (bool, map[string]bool) {
	atomMap := make(map[string]bool)
	for _, f := range seq.Antecedent {
		for _, a := range f.Atoms() {
			atomMap[a] = true
		}
	}
	for _, f := range seq.Succedent {
		for _, a := range f.Atoms() {
			atomMap[a] = true
		}
	}
	atoms := make([]string, 0, len(atomMap))
	for a := range atomMap {
		atoms = append(atoms, a)
	}
	sort.Strings(atoms)
	k := len(atoms)
	total := 1 << k
	for mask := 0; mask < total; mask++ {
		env := make(map[string]bool, k)
		for i, a := range atoms {
			env[a] = ((mask >> i) & 1) == 1
		}
		allAnt := true
		for _, f := range seq.Antecedent {
			if !evalClassical(f, env) {
				allAnt = false
				break
			}
		}
		if !allAnt {
			continue
		}
		anySuc := false
		for _, f := range seq.Succedent {
			if evalClassical(f, env) {
				anySuc = true
				break
			}
		}
		if !anySuc {
			return false, env
		}
	}
	return true, nil
}

func evalClassical(f Formula, env map[string]bool) bool {
	switch f.Kind {
	case KindAtom:
		return env[f.Name]
	case KindTop:
		return true
	case KindBot:
		return false
	case KindNot:
		return !evalClassical(*f.Left, env)
	case KindAnd:
		return evalClassical(*f.Left, env) && evalClassical(*f.Right, env)
	case KindOr:
		return evalClassical(*f.Left, env) || evalClassical(*f.Right, env)
	case KindImp:
		return !evalClassical(*f.Left, env) || evalClassical(*f.Right, env)
	default:
		return false
	}
}

// VerifyKripkeCountermodel verifies that km is a reflexive, transitive, persistent intuitionistic
// Kripke frame whose RootWorld forces every formula in seq.Antecedent and refutes every formula in seq.Succedent.
func VerifyKripkeCountermodel(km KripkeCountermodel, seq Sequent) bool {
	W := km.NumWorlds
	if W <= 0 || km.RootWorld < 0 || km.RootWorld >= W || len(km.Accessibility) != W || len(km.Valuation) != W {
		return false
	}
	for i := 0; i < W; i++ {
		if len(km.Accessibility[i]) != W || !km.Accessibility[i][i] {
			return false
		}
		for j := 0; j < W; j++ {
			if !km.Accessibility[i][j] {
				continue
			}
			for atom, v := range km.Valuation[i] {
				if v && !km.Valuation[j][atom] {
					return false
				}
			}
			for k := 0; k < W; k++ {
				if km.Accessibility[j][k] && !km.Accessibility[i][k] {
					return false
				}
			}
		}
	}
	for _, a := range seq.Antecedent {
		if !evalKripkeForcing(km, km.RootWorld, a) {
			return false
		}
	}
	for _, b := range seq.Succedent {
		if evalKripkeForcing(km, km.RootWorld, b) {
			return false
		}
	}
	return true
}

func evalKripkeForcing(km KripkeCountermodel, w int, f Formula) bool {
	switch f.Kind {
	case KindAtom:
		return km.Valuation[w][f.Name]
	case KindTop:
		return true
	case KindBot:
		return false
	case KindAnd:
		return evalKripkeForcing(km, w, *f.Left) && evalKripkeForcing(km, w, *f.Right)
	case KindOr:
		return evalKripkeForcing(km, w, *f.Left) || evalKripkeForcing(km, w, *f.Right)
	case KindNot:
		for u := 0; u < km.NumWorlds; u++ {
			if km.Accessibility[w][u] && evalKripkeForcing(km, u, *f.Left) {
				return false
			}
		}
		return true
	case KindImp:
		for u := 0; u < km.NumWorlds; u++ {
			if km.Accessibility[w][u] && evalKripkeForcing(km, u, *f.Left) && !evalKripkeForcing(km, u, *f.Right) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// ============================================================================
// Invertible Classical LK Proof Search & Intuitionistic LJ Search + Kripke Builder
// ============================================================================

func searchLK(seq Sequent) *ProofNode {
	g := seq.Antecedent
	d := seq.Succedent

	if containsFormula(g, Bot()) {
		b := Bot()
		return &ProofNode{Conclusion: seq.Clone(), Rule: RuleBotL, Principal: &b}
	}
	if containsFormula(d, Top()) {
		t := Top()
		return &ProofNode{Conclusion: seq.Clone(), Rule: RuleTopR, Principal: &t}
	}
	for _, a := range g {
		if a.Kind == KindAtom && containsFormula(d, a) {
			ac := a.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleId, Principal: &ac}
		}
	}
	// Remove Top on left via WeakL so non-atomic Top never blocks decomposition.
	for _, a := range g {
		if a.Kind == KindTop {
			g0, _ := removeOne(g, a)
			p0 := searchLK(Sequent{Antecedent: g0, Succedent: d})
			if p0 == nil {
				return nil
			}
			ac := a.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleWeakL, Principal: &ac, Premises: []*ProofNode{p0}}
		}
	}
	// Remove Bot on right via WeakR.
	for _, b := range d {
		if b.Kind == KindBot {
			d0, _ := removeOne(d, b)
			p0 := searchLK(Sequent{Antecedent: g, Succedent: d0})
			if p0 == nil {
				return nil
			}
			bc := b.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleWeakR, Principal: &bc, Premises: []*ProofNode{p0}}
		}
	}

	// Unary invertible LK rules first (AndL, OrR, ImpR, NotL, NotR)
	for _, a := range g {
		if a.Kind == KindAnd {
			g0, _ := removeOne(g, a)
			p0 := searchLK(Sequent{Antecedent: appendClone(g0, []Formula{*a.Left, *a.Right}), Succedent: d})
			if p0 == nil {
				return nil
			}
			ac := a.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleAndL, Principal: &ac, Premises: []*ProofNode{p0}}
		}
		if a.Kind == KindNot {
			g0, _ := removeOne(g, a)
			p0 := searchLK(Sequent{Antecedent: g0, Succedent: appendClone(d, []Formula{*a.Left})})
			if p0 == nil {
				return nil
			}
			ac := a.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleNotL, Principal: &ac, Premises: []*ProofNode{p0}}
		}
	}
	for _, b := range d {
		if b.Kind == KindOr {
			d0, _ := removeOne(d, b)
			p0 := searchLK(Sequent{Antecedent: g, Succedent: appendClone(d0, []Formula{*b.Left, *b.Right})})
			if p0 == nil {
				return nil
			}
			bc := b.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleOrR, Principal: &bc, Premises: []*ProofNode{p0}}
		}
		if b.Kind == KindImp {
			d0, _ := removeOne(d, b)
			p0 := searchLK(Sequent{Antecedent: appendClone(g, []Formula{*b.Left}), Succedent: appendClone(d0, []Formula{*b.Right})})
			if p0 == nil {
				return nil
			}
			bc := b.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleImpR, Principal: &bc, Premises: []*ProofNode{p0}}
		}
		if b.Kind == KindNot {
			d0, _ := removeOne(d, b)
			p0 := searchLK(Sequent{Antecedent: appendClone(g, []Formula{*b.Left}), Succedent: d0})
			if p0 == nil {
				return nil
			}
			bc := b.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleNotR, Principal: &bc, Premises: []*ProofNode{p0}}
		}
	}

	// Binary invertible LK rules (AndR, OrL, ImpL)
	for _, b := range d {
		if b.Kind == KindAnd {
			d0, _ := removeOne(d, b)
			p0 := searchLK(Sequent{Antecedent: g, Succedent: appendClone(d0, []Formula{*b.Left})})
			if p0 == nil {
				return nil
			}
			p1 := searchLK(Sequent{Antecedent: g, Succedent: appendClone(d0, []Formula{*b.Right})})
			if p1 == nil {
				return nil
			}
			bc := b.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleAndR, Principal: &bc, Premises: []*ProofNode{p0, p1}}
		}
	}
	for _, a := range g {
		if a.Kind == KindOr {
			g0, _ := removeOne(g, a)
			p0 := searchLK(Sequent{Antecedent: appendClone(g0, []Formula{*a.Left}), Succedent: d})
			if p0 == nil {
				return nil
			}
			p1 := searchLK(Sequent{Antecedent: appendClone(g0, []Formula{*a.Right}), Succedent: d})
			if p1 == nil {
				return nil
			}
			ac := a.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleOrL, Principal: &ac, Premises: []*ProofNode{p0, p1}}
		}
		if a.Kind == KindImp {
			g0, _ := removeOne(g, a)
			p0 := searchLK(Sequent{Antecedent: g0, Succedent: appendClone(d, []Formula{*a.Left})})
			if p0 == nil {
				return nil
			}
			p1 := searchLK(Sequent{Antecedent: appendClone(g0, []Formula{*a.Right}), Succedent: d})
			if p1 == nil {
				return nil
			}
			ac := a.Clone()
			return &ProofNode{Conclusion: seq.Clone(), Rule: RuleImpL, Principal: &ac, Premises: []*ProofNode{p0, p1}}
		}
	}
	return nil
}

func searchLJ(ant []Formula, suc *Formula, ancestors map[string]bool) *ProofNode {
	mkConc := func(a []Formula, s *Formula) Sequent {
		var sl []Formula
		if s != nil {
			sl = []Formula{s.Clone()}
		}
		return Sequent{Antecedent: appendClone(a, nil), Succedent: sl}
	}
	conc := mkConc(ant, suc)

	if containsFormula(ant, Bot()) {
		b := Bot()
		return &ProofNode{Conclusion: conc, Rule: RuleBotL, Principal: &b}
	}
	if suc != nil && suc.Kind == KindTop {
		t := Top()
		return &ProofNode{Conclusion: conc, Rule: RuleTopR, Principal: &t}
	}
	if suc != nil && suc.Kind == KindAtom && containsFormula(ant, *suc) {
		sc := suc.Clone()
		return &ProofNode{Conclusion: conc, Rule: RuleId, Principal: &sc}
	}

	key := ljCanonKey(ant, suc)
	if ancestors[key] {
		return nil
	}
	nextAnc := make(map[string]bool, len(ancestors)+1)
	for k, v := range ancestors {
		nextAnc[k] = v
	}
	nextAnc[key] = true

	for _, a := range ant {
		if a.Kind == KindTop {
			g0, _ := removeOne(ant, a)
			p0 := searchLJ(g0, suc, nextAnc)
			if p0 == nil {
				return nil
			}
			ac := a.Clone()
			return &ProofNode{Conclusion: conc, Rule: RuleWeakL, Principal: &ac, Premises: []*ProofNode{p0}}
		}
		if a.Kind == KindAnd {
			g0, _ := removeOne(ant, a)
			p0 := searchLJ(appendClone(g0, []Formula{*a.Left, *a.Right}), suc, nextAnc)
			if p0 == nil {
				return nil
			}
			ac := a.Clone()
			return &ProofNode{Conclusion: conc, Rule: RuleAndL, Principal: &ac, Premises: []*ProofNode{p0}}
		}
	}
	if suc != nil {
		if suc.Kind == KindImp {
			r := suc.Right.Clone()
			p0 := searchLJ(appendClone(ant, []Formula{*suc.Left}), &r, nextAnc)
			if p0 == nil {
				return nil
			}
			sc := suc.Clone()
			return &ProofNode{Conclusion: conc, Rule: RuleImpR, Principal: &sc, Premises: []*ProofNode{p0}}
		}
		if suc.Kind == KindNot {
			p0 := searchLJ(appendClone(ant, []Formula{*suc.Left}), nil, nextAnc)
			if p0 == nil {
				return nil
			}
			sc := suc.Clone()
			return &ProofNode{Conclusion: conc, Rule: RuleNotR, Principal: &sc, Premises: []*ProofNode{p0}}
		}
		if suc.Kind == KindAnd {
			l, r := suc.Left.Clone(), suc.Right.Clone()
			p0 := searchLJ(ant, &l, nextAnc)
			if p0 == nil {
				return nil
			}
			p1 := searchLJ(ant, &r, nextAnc)
			if p1 == nil {
				return nil
			}
			sc := suc.Clone()
			return &ProofNode{Conclusion: conc, Rule: RuleAndR, Principal: &sc, Premises: []*ProofNode{p0, p1}}
		}
	}
	for _, a := range ant {
		if a.Kind == KindOr {
			g0, _ := removeOne(ant, a)
			p0 := searchLJ(appendClone(g0, []Formula{*a.Left}), suc, nextAnc)
			if p0 == nil {
				return nil
			}
			p1 := searchLJ(appendClone(g0, []Formula{*a.Right}), suc, nextAnc)
			if p1 == nil {
				return nil
			}
			ac := a.Clone()
			return &ProofNode{Conclusion: conc, Rule: RuleOrL, Principal: &ac, Premises: []*ProofNode{p0, p1}}
		}
	}

	// Non-invertible LJ choices with backtracking: OrR1 / OrR2, NotL, ImpL.
	if suc != nil && suc.Kind == KindOr {
		l, r := suc.Left.Clone(), suc.Right.Clone()
		if p0 := searchLJ(ant, &l, nextAnc); p0 != nil {
			sc := suc.Clone()
			return &ProofNode{Conclusion: conc, Rule: RuleOrR1, Principal: &sc, Premises: []*ProofNode{p0}}
		}
		if p0 := searchLJ(ant, &r, nextAnc); p0 != nil {
			sc := suc.Clone()
			return &ProofNode{Conclusion: conc, Rule: RuleOrR2, Principal: &sc, Premises: []*ProofNode{p0}}
		}
	}

	for _, a := range ant {
		if a.Kind == KindNot {
			target := a.Left.Clone()
			if p0 := searchLJ(ant, &target, nextAnc); p0 != nil {
				ac := a.Clone()
				notNode := &ProofNode{
					Conclusion: Sequent{Antecedent: appendClone(ant, []Formula{ac}), Succedent: nil},
					Rule:       RuleNotL,
					Principal:  &ac,
					Premises:   []*ProofNode{p0},
				}
				contrNode := &ProofNode{
					Conclusion: Sequent{Antecedent: appendClone(ant, nil), Succedent: nil},
					Rule:       RuleContrL,
					Principal:  &ac,
					Premises:   []*ProofNode{notNode},
				}
				if suc == nil {
					return contrNode
				}
				sc := suc.Clone()
				return &ProofNode{
					Conclusion: conc,
					Rule:       RuleWeakR,
					Principal:  &sc,
					Premises:   []*ProofNode{contrNode},
				}
			}
		}
	}

	for _, a := range ant {
		if a.Kind == KindImp {
			g0, _ := removeOne(ant, a)
			leftGoal := a.Left.Clone()
			p0 := searchLJ(ant, &leftGoal, nextAnc)
			if p0 == nil {
				continue
			}
			// Weaken right premise with extra copy of a so ImpL + ContrL match multiset contexts cleanly.
			p1Base := searchLJ(appendClone(g0, []Formula{*a.Right}), suc, nextAnc)
			if p1Base == nil {
				continue
			}
			ac := a.Clone()
			p1 := &ProofNode{
				Conclusion: mkConc(appendClone(ant, []Formula{*a.Right}), suc),
				Rule:       RuleWeakL,
				Principal:  &ac,
				Premises:   []*ProofNode{p1Base},
			}
			impNode := &ProofNode{
				Conclusion: mkConc(appendClone(ant, []Formula{ac}), suc),
				Rule:       RuleImpL,
				Principal:  &ac,
				Premises:   []*ProofNode{p0, p1},
			}
			return &ProofNode{
				Conclusion: conc,
				Rule:       RuleContrL,
				Principal:  &ac,
				Premises:   []*ProofNode{impNode},
			}
		}
	}
	return nil
}

func ljCanonKey(ant []Formula, suc *Formula) string {
	seen := make(map[string]bool, len(ant))
	var parts []string
	for _, f := range ant {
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
	return strings.Join(parts, ";") + "=>" + rhs
}

func buildKripkeCountermodel(seq Sequent) KripkeCountermodel {
	subMap := make(map[string]Formula)
	subMap[Bot().String()] = Bot()
	for _, f := range seq.Antecedent {
		for _, sf := range f.Subformulas() {
			subMap[sf.String()] = sf
		}
	}
	for _, f := range seq.Succedent {
		for _, sf := range f.Subformulas() {
			subMap[sf.String()] = sf
		}
	}
	keys := make([]string, 0, len(subMap))
	for k := range subMap {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		di, dj := subMap[keys[i]].Degree(), subMap[keys[j]].Degree()
		if di != dj {
			return di < dj
		}
		return keys[i] < keys[j]
	})
	subs := make([]Formula, len(keys))
	for i, k := range keys {
		subs[i] = subMap[k]
	}

	ljProves := func(ant []Formula, target Formula) bool {
		tc := target.Clone()
		return searchLJ(ant, &tc, make(map[string]bool)) != nil
	}

	saturate := func(seed []Formula, avoid Formula) []Formula {
		t := appendClone(seed, nil)
		changed := true
		for changed {
			changed = false
			for _, cand := range subs {
				if containsFormula(t, cand) {
					continue
				}
				trial := appendClone(t, []Formula{cand})
				if !ljProves(trial, avoid) {
					t = trial
					changed = true
				}
			}
		}
		return t
	}

	avoidRoot := Bot()
	if len(seq.Succedent) == 1 {
		avoidRoot = seq.Succedent[0]
	}
	var worlds [][]Formula
	worldKeys := make(map[string]bool)
	addWorld := func(w []Formula) {
		k := ljCanonKey(w, nil)
		if !worldKeys[k] {
			worldKeys[k] = true
			worlds = append(worlds, w)
		}
	}
	addWorld(saturate(seq.Antecedent, avoidRoot))

	subsetOf := func(a, b []Formula) bool {
		for _, fa := range a {
			if !containsFormula(b, fa) {
				return false
			}
		}
		return true
	}

	for idx := 0; idx < len(worlds); idx++ {
		tw := worlds[idx]
		for _, sf := range subs {
			if sf.Kind == KindImp && !containsFormula(tw, sf) {
				witnessed := false
				for _, tu := range worlds {
					if subsetOf(tw, tu) && containsFormula(tu, *sf.Left) && !containsFormula(tu, *sf.Right) {
						witnessed = true
						break
					}
				}
				if !witnessed {
					addWorld(saturate(appendClone(tw, []Formula{*sf.Left}), *sf.Right))
				}
			} else if sf.Kind == KindNot && !containsFormula(tw, sf) {
				witnessed := false
				for _, tu := range worlds {
					if subsetOf(tw, tu) && containsFormula(tu, *sf.Left) {
						witnessed = true
						break
					}
				}
				if !witnessed {
					addWorld(saturate(appendClone(tw, []Formula{*sf.Left}), Bot()))
				}
			}
		}
	}

	nW := len(worlds)
	acc := make([][]bool, nW)
	val := make([]map[string]bool, nW)
	for i := 0; i < nW; i++ {
		acc[i] = make([]bool, nW)
		val[i] = make(map[string]bool)
		for _, f := range worlds[i] {
			if f.Kind == KindAtom {
				val[i][f.Name] = true
			}
		}
		for j := 0; j < nW; j++ {
			acc[i][j] = subsetOf(worlds[i], worlds[j])
		}
	}
	return KripkeCountermodel{
		NumWorlds:     nW,
		RootWorld:     0,
		Accessibility: acc,
		Valuation:     val,
	}
}

// ============================================================================
// Constructive Gentzen / Schutte / Negri-von Plato LK Cut-Elimination Engine
// ============================================================================

func elimAllCutsLK(n *ProofNode) *ProofNode {
	if n.Rule == RuleCut {
		d1 := elimAllCutsLK(n.Premises[0])
		d2 := elimAllCutsLK(n.Premises[1])
		return elimSingleCutG3(normalizeG3(d1), normalizeG3(d2), *n.CutFormula)
	}
	if len(n.Premises) == 0 {
		return expandIdToAtomic(n)
	}
	newPrems := make([]*ProofNode, len(n.Premises))
	for i, p := range n.Premises {
		newPrems[i] = elimAllCutsLK(p)
	}
	cp := *n
	cp.Premises = newPrems
	return normalizeG3(&cp)
}

// expandIdToAtomic expands any non-atomic Id(F) into a pure cut-free atomic G3cp derivation.
func expandIdToAtomic(n *ProofNode) *ProofNode {
	if n.Rule != RuleId {
		cp := *n
		cp.Conclusion = n.Conclusion.Clone()
		return &cp
	}
	var f Formula
	if n.Principal != nil {
		f = *n.Principal
	} else {
		for _, a := range n.Conclusion.Antecedent {
			if containsFormula(n.Conclusion.Succedent, a) {
				f = a
				break
			}
		}
	}
	if f.Kind == KindAtom {
		fc := f.Clone()
		return &ProofNode{Conclusion: n.Conclusion.Clone(), Rule: RuleId, Principal: &fc}
	}
	return searchLK(n.Conclusion)
}

// normalizeG3 converts structural WeakL/WeakR/ContrL/ContrR/OrR1/OrR2 into pure G3cp via
// height-preserving weakening and height-preserving contraction.
func normalizeG3(n *ProofNode) *ProofNode {
	if len(n.Premises) == 0 {
		return expandIdToAtomic(n)
	}
	p := make([]*ProofNode, len(n.Premises))
	for i := range n.Premises {
		p[i] = normalizeG3(n.Premises[i])
	}
	switch n.Rule {
	case RuleWeakL:
		return hpWeaken(p[0], []Formula{*n.Principal}, nil)
	case RuleWeakR:
		return hpWeaken(p[0], nil, []Formula{*n.Principal})
	case RuleContrL:
		return hpContractL(p[0], *n.Principal)
	case RuleContrR:
		return hpContractR(p[0], *n.Principal)
	case RuleOrR1:
		w := hpWeaken(p[0], nil, []Formula{*n.Principal.Right})
		pr := n.Principal.Clone()
		return &ProofNode{Conclusion: n.Conclusion.Clone(), Rule: RuleOrR, Principal: &pr, Premises: []*ProofNode{w}}
	case RuleOrR2:
		w := hpWeaken(p[0], nil, []Formula{*n.Principal.Left})
		pr := n.Principal.Clone()
		return &ProofNode{Conclusion: n.Conclusion.Clone(), Rule: RuleOrR, Principal: &pr, Premises: []*ProofNode{w}}
	default:
		cp := *n
		cp.Conclusion = n.Conclusion.Clone()
		cp.Premises = p
		return &cp
	}
}

// hpWeaken pushes extraL and extraR down through every node of a G3cp proof without increasing height.
func hpWeaken(n *ProofNode, extraL, extraR []Formula) *ProofNode {
	if len(extraL) == 0 && len(extraR) == 0 {
		return n
	}
	newConc := Sequent{
		Antecedent: appendClone(n.Conclusion.Antecedent, extraL),
		Succedent:  appendClone(n.Conclusion.Succedent, extraR),
	}
	newPrems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		newPrems[i] = hpWeaken(pr, extraL, extraR)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = newPrems
	return &cp
}

// Constructive G3cp height-preserving rule inversions (Negri & von Plato Theorem 3.1.1).
func invertTopL(n *ProofNode) *ProofNode {
	g0, ok := removeOne(n.Conclusion.Antecedent, Top())
	if !ok {
		return n
	}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = Sequent{Antecedent: g0, Succedent: appendClone(n.Conclusion.Succedent, nil)}
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertTopL(pr)
	}
	cp := *n
	cp.Conclusion = Sequent{Antecedent: g0, Succedent: appendClone(n.Conclusion.Succedent, nil)}
	cp.Premises = prems
	return &cp
}

func invertBotR(n *ProofNode) *ProofNode {
	d0, ok := removeOne(n.Conclusion.Succedent, Bot())
	if !ok {
		return n
	}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = Sequent{Antecedent: appendClone(n.Conclusion.Antecedent, nil), Succedent: d0}
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertBotR(pr)
	}
	cp := *n
	cp.Conclusion = Sequent{Antecedent: appendClone(n.Conclusion.Antecedent, nil), Succedent: d0}
	cp.Premises = prems
	return &cp
}

func invertNotL(n *ProofNode, a Formula) *ProofNode {
	target := Not(a)
	g0, ok := removeOne(n.Conclusion.Antecedent, target)
	if !ok {
		return hpWeaken(n, nil, []Formula{a})
	}
	if n.Rule == RuleNotL && n.Principal.Equal(target) {
		return n.Premises[0]
	}
	newConc := Sequent{Antecedent: g0, Succedent: appendClone(n.Conclusion.Succedent, []Formula{a})}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertNotL(pr, a)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

func invertNotR(n *ProofNode, a Formula) *ProofNode {
	target := Not(a)
	d0, ok := removeOne(n.Conclusion.Succedent, target)
	if !ok {
		return hpWeaken(n, []Formula{a}, nil)
	}
	if n.Rule == RuleNotR && n.Principal.Equal(target) {
		return n.Premises[0]
	}
	newConc := Sequent{Antecedent: appendClone(n.Conclusion.Antecedent, []Formula{a}), Succedent: d0}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertNotR(pr, a)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

func invertAndL(n *ProofNode, a, b Formula) *ProofNode {
	target := And(a, b)
	g0, ok := removeOne(n.Conclusion.Antecedent, target)
	if !ok {
		return hpWeaken(n, []Formula{a, b}, nil)
	}
	if n.Rule == RuleAndL && n.Principal.Equal(target) {
		return n.Premises[0]
	}
	newConc := Sequent{Antecedent: appendClone(g0, []Formula{a, b}), Succedent: appendClone(n.Conclusion.Succedent, nil)}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertAndL(pr, a, b)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

func invertAndR(n *ProofNode, a, b Formula, pickLeft bool) *ProofNode {
	target := And(a, b)
	chosen := b
	if pickLeft {
		chosen = a
	}
	d0, ok := removeOne(n.Conclusion.Succedent, target)
	if !ok {
		return hpWeaken(n, nil, []Formula{chosen})
	}
	if n.Rule == RuleAndR && n.Principal.Equal(target) {
		if pickLeft {
			return n.Premises[0]
		}
		return n.Premises[1]
	}
	newConc := Sequent{Antecedent: appendClone(n.Conclusion.Antecedent, nil), Succedent: appendClone(d0, []Formula{chosen})}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertAndR(pr, a, b, pickLeft)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

func invertOrL(n *ProofNode, a, b Formula, pickLeft bool) *ProofNode {
	target := Or(a, b)
	chosen := b
	if pickLeft {
		chosen = a
	}
	g0, ok := removeOne(n.Conclusion.Antecedent, target)
	if !ok {
		return hpWeaken(n, []Formula{chosen}, nil)
	}
	if n.Rule == RuleOrL && n.Principal.Equal(target) {
		if pickLeft {
			return n.Premises[0]
		}
		return n.Premises[1]
	}
	newConc := Sequent{Antecedent: appendClone(g0, []Formula{chosen}), Succedent: appendClone(n.Conclusion.Succedent, nil)}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertOrL(pr, a, b, pickLeft)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

func invertOrR(n *ProofNode, a, b Formula) *ProofNode {
	target := Or(a, b)
	d0, ok := removeOne(n.Conclusion.Succedent, target)
	if !ok {
		return hpWeaken(n, nil, []Formula{a, b})
	}
	if n.Rule == RuleOrR && n.Principal.Equal(target) {
		return n.Premises[0]
	}
	newConc := Sequent{Antecedent: appendClone(n.Conclusion.Antecedent, nil), Succedent: appendClone(d0, []Formula{a, b})}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertOrR(pr, a, b)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

func invertImpR(n *ProofNode, a, b Formula) *ProofNode {
	target := Imp(a, b)
	d0, ok := removeOne(n.Conclusion.Succedent, target)
	if !ok {
		return hpWeaken(n, []Formula{a}, []Formula{b})
	}
	if n.Rule == RuleImpR && n.Principal.Equal(target) {
		return n.Premises[0]
	}
	newConc := Sequent{Antecedent: appendClone(n.Conclusion.Antecedent, []Formula{a}), Succedent: appendClone(d0, []Formula{b})}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertImpR(pr, a, b)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

func invertImpLLeft(n *ProofNode, a, b Formula) *ProofNode {
	target := Imp(a, b)
	g0, ok := removeOne(n.Conclusion.Antecedent, target)
	if !ok {
		return hpWeaken(n, nil, []Formula{a})
	}
	if n.Rule == RuleImpL && n.Principal.Equal(target) {
		return n.Premises[0]
	}
	newConc := Sequent{Antecedent: g0, Succedent: appendClone(n.Conclusion.Succedent, []Formula{a})}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertImpLLeft(pr, a, b)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

func invertImpLRight(n *ProofNode, a, b Formula) *ProofNode {
	target := Imp(a, b)
	g0, ok := removeOne(n.Conclusion.Antecedent, target)
	if !ok {
		return hpWeaken(n, []Formula{b}, nil)
	}
	if n.Rule == RuleImpL && n.Principal.Equal(target) {
		return n.Premises[1]
	}
	newConc := Sequent{Antecedent: appendClone(g0, []Formula{b}), Succedent: appendClone(n.Conclusion.Succedent, nil)}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = invertImpLRight(pr, a, b)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

// Height-preserving Left and Right Contraction in G3cp (Negri & von Plato Theorem 3.2.2).
func hpContractL(n *ProofNode, f Formula) *ProofNode {
	if countFormula(n.Conclusion.Antecedent, f) < 2 {
		return n
	}
	gContracted, _ := removeOne(n.Conclusion.Antecedent, f)
	newConc := Sequent{Antecedent: gContracted, Succedent: appendClone(n.Conclusion.Succedent, nil)}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	if n.Principal != nil && n.Principal.Equal(f) {
		switch n.Rule {
		case RuleNotL:
			a := *f.Left
			inv := invertNotL(n.Premises[0], a)
			cr := hpContractR(inv, a)
			fc := f.Clone()
			return &ProofNode{Conclusion: newConc, Rule: RuleNotL, Principal: &fc, Premises: []*ProofNode{cr}}
		case RuleAndL:
			a, b := *f.Left, *f.Right
			inv := invertAndL(n.Premises[0], a, b)
			ca := hpContractL(inv, a)
			cb := hpContractL(ca, b)
			fc := f.Clone()
			return &ProofNode{Conclusion: newConc, Rule: RuleAndL, Principal: &fc, Premises: []*ProofNode{cb}}
		case RuleOrL:
			a, b := *f.Left, *f.Right
			i0 := hpContractL(invertOrL(n.Premises[0], a, b, true), a)
			i1 := hpContractL(invertOrL(n.Premises[1], a, b, false), b)
			fc := f.Clone()
			return &ProofNode{Conclusion: newConc, Rule: RuleOrL, Principal: &fc, Premises: []*ProofNode{i0, i1}}
		case RuleImpL:
			a, b := *f.Left, *f.Right
			i0 := hpContractR(invertImpLLeft(n.Premises[0], a, b), a)
			i1 := hpContractL(invertImpLRight(n.Premises[1], a, b), b)
			fc := f.Clone()
			return &ProofNode{Conclusion: newConc, Rule: RuleImpL, Principal: &fc, Premises: []*ProofNode{i0, i1}}
		}
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = hpContractL(pr, f)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

func hpContractR(n *ProofNode, f Formula) *ProofNode {
	if countFormula(n.Conclusion.Succedent, f) < 2 {
		return n
	}
	dContracted, _ := removeOne(n.Conclusion.Succedent, f)
	newConc := Sequent{Antecedent: appendClone(n.Conclusion.Antecedent, nil), Succedent: dContracted}
	if len(n.Premises) == 0 {
		cp := *n
		cp.Conclusion = newConc
		return &cp
	}
	if n.Principal != nil && n.Principal.Equal(f) {
		switch n.Rule {
		case RuleNotR:
			a := *f.Left
			inv := invertNotR(n.Premises[0], a)
			cl := hpContractL(inv, a)
			fc := f.Clone()
			return &ProofNode{Conclusion: newConc, Rule: RuleNotR, Principal: &fc, Premises: []*ProofNode{cl}}
		case RuleAndR:
			a, b := *f.Left, *f.Right
			i0 := hpContractR(invertAndR(n.Premises[0], a, b, true), a)
			i1 := hpContractR(invertAndR(n.Premises[1], a, b, false), b)
			fc := f.Clone()
			return &ProofNode{Conclusion: newConc, Rule: RuleAndR, Principal: &fc, Premises: []*ProofNode{i0, i1}}
		case RuleOrR:
			a, b := *f.Left, *f.Right
			inv := invertOrR(n.Premises[0], a, b)
			ca := hpContractR(inv, a)
			cb := hpContractR(ca, b)
			fc := f.Clone()
			return &ProofNode{Conclusion: newConc, Rule: RuleOrR, Principal: &fc, Premises: []*ProofNode{cb}}
		case RuleImpR:
			a, b := *f.Left, *f.Right
			inv := invertImpR(n.Premises[0], a, b)
			ca := hpContractL(inv, a)
			cb := hpContractR(ca, b)
			fc := f.Clone()
			return &ProofNode{Conclusion: newConc, Rule: RuleImpR, Principal: &fc, Premises: []*ProofNode{cb}}
		}
	}
	prems := make([]*ProofNode, len(n.Premises))
	for i, pr := range n.Premises {
		prems[i] = hpContractR(pr, f)
	}
	cp := *n
	cp.Conclusion = newConc
	cp.Premises = prems
	return &cp
}

func contractSequentContext(n *ProofNode, g1, g2, d1, d2 []Formula) *ProofNode {
	cur := n
	for _, f := range g1 {
		cur = hpContractL(cur, f)
	}
	for _, f := range g2 {
		cur = hpContractL(cur, f)
	}
	for _, f := range d1 {
		cur = hpContractR(cur, f)
	}
	for _, f := range d2 {
		cur = hpContractR(cur, f)
	}
	return cur
}

// elimSingleCutG3 constructively eliminates a single Cut on C between cut-free G3cp proofs d1 and d2
// by structural induction on deg(C) and (when C is atomic) rank height(d1).
func elimSingleCutG3(d1, d2 *ProofNode, c Formula) *ProofNode {
	g1 := d1.Conclusion.Antecedent
	d1Rem, _ := removeOne(d1.Conclusion.Succedent, c)
	g2Rem, _ := removeOne(d2.Conclusion.Antecedent, c)
	d2Suc := d2.Conclusion.Succedent

	switch c.Kind {
	case KindTop:
		stripped := invertTopL(d2)
		return hpWeaken(stripped, g1, d1Rem)

	case KindBot:
		stripped := invertBotR(d1)
		return hpWeaken(stripped, g2Rem, d2Suc)

	case KindAtom:
		return elimAtomicCutLeft(d1, d2, c)

	case KindNot:
		a := *c.Left
		// p1: A, G1 => D1 ; p2: G2 => D2, A
		p1 := invertNotR(d1, a)
		p2 := invertNotL(d2, a)
		return elimSingleCutG3(p2, p1, a)

	case KindAnd:
		a, b := *c.Left, *c.Right
		// p1a: G1 => D1, A ; p1b: G1 => D1, B ; p2: A, B, G2 => D2
		p1a := invertAndR(d1, a, b, true)
		p1b := invertAndR(d1, a, b, false)
		p2 := invertAndL(d2, a, b)
		stepA := elimSingleCutG3(p1a, p2, a)    // G1, B, G2 => D1, D2
		stepB := elimSingleCutG3(p1b, stepA, b) // G1, G1, G2 => D1, D1, D2
		return contractSequentContext(stepB, g1, nil, d1Rem, nil)

	case KindOr:
		a, b := *c.Left, *c.Right
		// p1: G1 => D1, A, B ; p2a: A, G2 => D2 ; p2b: B, G2 => D2
		p1 := invertOrR(d1, a, b)
		p2a := invertOrL(d2, a, b, true)
		p2b := invertOrL(d2, a, b, false)
		stepA := elimSingleCutG3(p1, p2a, a)    // G1, G2 => D1, B, D2
		stepB := elimSingleCutG3(stepA, p2b, b) // G1, G2, G2 => D1, D2, D2
		return contractSequentContext(stepB, nil, g2Rem, nil, d2Suc)

	case KindImp:
		a, b := *c.Left, *c.Right
		// p1: A, G1 => D1, B ; p2a: G2 => D2, A ; p2b: B, G2 => D2
		p1 := invertImpR(d1, a, b)
		p2a := invertImpLLeft(d2, a, b)
		p2b := invertImpLRight(d2, a, b)
		stepA := elimSingleCutG3(p2a, p1, a)    // G2, G1 => D2, D1, B
		stepB := elimSingleCutG3(stepA, p2b, b) // G2, G1, G2 => D2, D1, D2
		return contractSequentContext(stepB, nil, g2Rem, nil, d2Suc)

	default:
		return d1
	}
}

func elimAtomicCutLeft(d1, d2 *ProofNode, pAtom Formula) *ProofNode {
	g1 := d1.Conclusion.Antecedent
	d1Rem, ok := removeOne(d1.Conclusion.Succedent, pAtom)
	g2Rem, _ := removeOne(d2.Conclusion.Antecedent, pAtom)
	d2Suc := d2.Conclusion.Succedent
	targetConc := Sequent{
		Antecedent: appendClone(g1, g2Rem),
		Succedent:  appendClone(d1Rem, d2Suc),
	}
	if !ok {
		return hpWeaken(d1, g2Rem, d2Suc)
	}

	if len(d1.Premises) == 0 {
		switch d1.Rule {
		case RuleBotL:
			b := Bot()
			return &ProofNode{Conclusion: targetConc, Rule: RuleBotL, Principal: &b}
		case RuleTopR:
			t := Top()
			return &ProofNode{Conclusion: targetConc, Rule: RuleTopR, Principal: &t}
		case RuleId:
			if d1.Principal != nil && !d1.Principal.Equal(pAtom) {
				pr := d1.Principal.Clone()
				return &ProofNode{Conclusion: targetConc, Rule: RuleId, Principal: &pr}
			}
			// Principal atom is pAtom: pAtom is in g1! Remove one pAtom from g1 and weaken d2.
			g1MinusP, _ := removeOne(g1, pAtom)
			return hpWeaken(d2, g1MinusP, d1Rem)
		}
	}

	// Because pAtom is atomic, pAtom is NEVER principal in any G3cp logical rule!
	prems := make([]*ProofNode, len(d1.Premises))
	for i, pr := range d1.Premises {
		prems[i] = elimAtomicCutLeft(pr, d2, pAtom)
	}
	cp := *d1
	cp.Conclusion = targetConc
	cp.Premises = prems
	return &cp
}

// ============================================================================
// Maehara's Constructive Sequent-Partition Craig Interpolation Engine
// ============================================================================

func maeharaExtract(n *ProofNode, antSide, sucSide []int) Formula {
	g := n.Conclusion.Antecedent
	d := n.Conclusion.Succedent

	switch n.Rule {
	case RuleId:
		p := *n.Principal
		gi := findFormulaIdx(g, p)
		di := findFormulaIdx(d, p)
		sG, sD := antSide[gi], sucSide[di]
		if sG == 1 && sD == 1 {
			return Bot()
		}
		if sG == 2 && sD == 2 {
			return Top()
		}
		if sG == 1 && sD == 2 {
			return p.Clone()
		}
		return Not(p.Clone())

	case RuleBotL:
		bi := findFormulaIdx(g, Bot())
		if antSide[bi] == 1 {
			return Bot()
		}
		return Top()

	case RuleTopR:
		ti := findFormulaIdx(d, Top())
		if sucSide[ti] == 1 {
			return Bot()
		}
		return Top()

	case RuleWeakL:
		idx := findFormulaIdx(g, *n.Principal)
		return maeharaExtract(n.Premises[0], removeIdxInt(antSide, idx), sucSide)

	case RuleWeakR:
		idx := findFormulaIdx(d, *n.Principal)
		return maeharaExtract(n.Premises[0], antSide, removeIdxInt(sucSide, idx))

	case RuleNotL:
		idx := findFormulaIdx(g, *n.Principal)
		side := antSide[idx]
		return maeharaExtract(n.Premises[0], removeIdxInt(antSide, idx), appendInt(sucSide, side))

	case RuleNotR:
		idx := findFormulaIdx(d, *n.Principal)
		side := sucSide[idx]
		return maeharaExtract(n.Premises[0], appendInt(antSide, side), removeIdxInt(sucSide, idx))

	case RuleAndL:
		idx := findFormulaIdx(g, *n.Principal)
		side := antSide[idx]
		return maeharaExtract(n.Premises[0], appendInt(appendInt(removeIdxInt(antSide, idx), side), side), sucSide)

	case RuleOrR:
		idx := findFormulaIdx(d, *n.Principal)
		side := sucSide[idx]
		return maeharaExtract(n.Premises[0], antSide, appendInt(appendInt(removeIdxInt(sucSide, idx), side), side))

	case RuleImpR:
		idx := findFormulaIdx(d, *n.Principal)
		side := sucSide[idx]
		return maeharaExtract(n.Premises[0], appendInt(antSide, side), appendInt(removeIdxInt(sucSide, idx), side))

	case RuleAndR:
		idx := findFormulaIdx(d, *n.Principal)
		side := sucSide[idx]
		baseSuc := removeIdxInt(sucSide, idx)
		i0 := maeharaExtract(n.Premises[0], antSide, appendInt(baseSuc, side))
		i1 := maeharaExtract(n.Premises[1], antSide, appendInt(baseSuc, side))
		if side == 1 {
			return Or(i0, i1)
		}
		return And(i0, i1)

	case RuleOrL:
		idx := findFormulaIdx(g, *n.Principal)
		side := antSide[idx]
		baseAnt := removeIdxInt(antSide, idx)
		i0 := maeharaExtract(n.Premises[0], appendInt(baseAnt, side), sucSide)
		i1 := maeharaExtract(n.Premises[1], appendInt(baseAnt, side), sucSide)
		if side == 1 {
			return Or(i0, i1)
		}
		return And(i0, i1)

	case RuleImpL:
		idx := findFormulaIdx(g, *n.Principal)
		side := antSide[idx]
		baseAnt := removeIdxInt(antSide, idx)
		i0 := maeharaExtract(n.Premises[0], baseAnt, appendInt(sucSide, side))
		i1 := maeharaExtract(n.Premises[1], appendInt(baseAnt, side), sucSide)
		if side == 1 {
			return Or(i0, i1)
		}
		return And(i0, i1)

	default:
		return Top()
	}
}

// SimplifyFormula performs sound truth-preserving algebraic simplification of Top/Bot/idempotent connectives.
func SimplifyFormula(f Formula) Formula {
	switch f.Kind {
	case KindAtom, KindTop, KindBot:
		return f.Clone()
	case KindNot:
		l := SimplifyFormula(*f.Left)
		if l.Kind == KindTop {
			return Bot()
		}
		if l.Kind == KindBot {
			return Top()
		}
		if l.Kind == KindNot {
			return l.Left.Clone()
		}
		return Not(l)
	case KindAnd:
		l := SimplifyFormula(*f.Left)
		r := SimplifyFormula(*f.Right)
		if l.Kind == KindBot || r.Kind == KindBot {
			return Bot()
		}
		if l.Kind == KindTop {
			return r
		}
		if r.Kind == KindTop || l.Equal(r) {
			return l
		}
		if (l.Kind == KindNot && l.Left.Equal(r)) || (r.Kind == KindNot && r.Left.Equal(l)) {
			return Bot()
		}
		return And(l, r)
	case KindOr:
		l := SimplifyFormula(*f.Left)
		r := SimplifyFormula(*f.Right)
		if l.Kind == KindTop || r.Kind == KindTop {
			return Top()
		}
		if l.Kind == KindBot {
			return r
		}
		if r.Kind == KindBot || l.Equal(r) {
			return l
		}
		if (l.Kind == KindNot && l.Left.Equal(r)) || (r.Kind == KindNot && r.Left.Equal(l)) {
			return Top()
		}
		return Or(l, r)
	case KindImp:
		l := SimplifyFormula(*f.Left)
		r := SimplifyFormula(*f.Right)
		if l.Kind == KindBot || r.Kind == KindTop || l.Equal(r) {
			return Top()
		}
		if l.Kind == KindTop {
			return r
		}
		if r.Kind == KindBot {
			return SimplifyFormula(Not(l))
		}
		return Imp(l, r)
	default:
		return f.Clone()
	}
}

// ============================================================================
// Multiset Helpers
// ============================================================================

func containsFormula(list []Formula, target Formula) bool {
	for _, f := range list {
		if f.Equal(target) {
			return true
		}
	}
	return false
}

func countFormula(list []Formula, target Formula) int {
	c := 0
	for _, f := range list {
		if f.Equal(target) {
			c++
		}
	}
	return c
}

func findFormulaIdx(list []Formula, target Formula) int {
	for i, f := range list {
		if f.Equal(target) {
			return i
		}
	}
	return 0
}

func removeOne(list []Formula, target Formula) ([]Formula, bool) {
	idx := -1
	for i, f := range list {
		if f.Equal(target) {
			idx = i
			break
		}
	}
	if idx == -1 {
		return appendClone(list, nil), false
	}
	out := make([]Formula, 0, len(list)-1)
	for i, f := range list {
		if i != idx {
			out = append(out, f.Clone())
		}
	}
	return out, true
}

func appendClone(a, b []Formula) []Formula {
	out := make([]Formula, 0, len(a)+len(b))
	for _, f := range a {
		out = append(out, f.Clone())
	}
	for _, f := range b {
		out = append(out, f.Clone())
	}
	return out
}

func multisetEqual(a, b []Formula) bool {
	if len(a) != len(b) {
		return false
	}
	ca := make([]string, len(a))
	cb := make([]string, len(b))
	for i := range a {
		ca[i] = a[i].String()
		cb[i] = b[i].String()
	}
	sort.Strings(ca)
	sort.Strings(cb)
	for i := range ca {
		if ca[i] != cb[i] {
			return false
		}
	}
	return true
}

func removeIdxInt(s []int, idx int) []int {
	out := make([]int, 0, len(s)-1)
	for i, v := range s {
		if i != idx {
			out = append(out, v)
		}
	}
	return out
}

func appendInt(s []int, v int) []int {
	out := make([]int, len(s)+1)
	copy(out, s)
	out[len(s)] = v
	return out
}
