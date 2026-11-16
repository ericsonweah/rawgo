package ai

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/knuthbendix"
	"github.com/ericsonweah/rawgo/primitives/lr1"
)

// FreudenthalKnuthBendixLR1Report summarizes AI Pack Wave 9 verification:
//   - gentzen v0.10.0 (Synthetic Freudenthal Suspension Theorem, Stable Homotopy Sphere Range pi_4(S^3) = Z/2Z,
//     Eilenberg-MacLane Spaces K(G, n) representability, and Graded Cup-Product Ring separating CP^2 from S^2 v S^4)
//   - knuthbendix v0.2.0 (LPO & KBO reduction orderings, Bachmair-Dershowitz-Plaisted Unfailing Equational Completion
//     modulo AC commutativity, and DecideWordProblem)
//   - lr1 v0.2.0 (Pager Weak-Compatibility LALR(1) compilation with %left/%right precedence disambiguation,
//     Menhir-style conflict counterexample tree synthesis, and Wagner-Graham O(1) incremental CST subtree reuse)
type FreudenthalKnuthBendixLR1Report struct {
	GentzenVersion                   string `json:"gentzen_version"`
	KnuthBendixVersion               string `json:"knuthbendix_version"`
	LR1Version                       string `json:"lr1_version"`
	FreudenthalStableIsoVerified     bool   `json:"freudenthal_stable_iso_verified"`
	Pi4S3ZMod2Verified               bool   `json:"pi4_s3_z_mod_2_verified"`
	EMRP2H2ZCardinality              int    `json:"em_rp2_h2_z_cardinality"`
	CP2VsWedgeS2S4SeparatedByCupRing bool   `json:"cp2_vs_wedge_s2_s4_separated_by_cup_ring"`
	TorusExteriorAlgebraVerified     bool   `json:"torus_exterior_algebra_verified"`
	LPOAndKBOOrderingsVerified       bool   `json:"lpo_and_kbo_orderings_verified"`
	KBUnfailingRulesCount            int    `json:"kb_unfailing_rules_count"`
	KBConfluenceVerified             bool   `json:"kb_confluence_verified"`
	KBWordProblemDecidedEqual        bool   `json:"kb_word_problem_decided_equal"`
	KBWordProblemDistinctRejected    bool   `json:"kb_word_problem_distinct_rejected"`
	LALR1PagerMergedStates           int    `json:"lalr1_pager_merged_states"`
	LALR1ResolvedByPrecedence        int    `json:"lalr1_resolved_by_precedence"`
	ConflictCounterexampleUnifying   bool   `json:"conflict_counterexample_unifying"`
	IncrementalReusedSubtrees        int    `json:"incremental_reused_subtrees"`
	IncrementalReusedTokens          int    `json:"incremental_reused_tokens"`
	IncrementalParityVerified        bool   `json:"incremental_parity_verified"`
	AllCertified                     bool   `json:"all_certified"`
}

// VerifyFreudenthalCupRingKnuthBendixAndLR1 runs the AI Pack Wave 9 formal homotopy, equational completion, and incremental LR(1) suite.
func VerifyFreudenthalCupRingKnuthBendixAndLR1(ctx context.Context) (*FreudenthalKnuthBendixLR1Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. Gentzen v0.10.0: Freudenthal Suspension, K(G, n), and Cup-Product Ring (CP^2 vs S^2 v S^4 + Torus)
	freudEq, err := gentzen.FreudenthalSuspensionEquiv(gentzen.FreudenthalSpec{
		SphereDimN:   3,
		QueryDegreeK: 4, // 4 <= 2*3 - 2 = 4 -> stable 1-stem isomorphism pi_4(S^3) -> pi_5(S^4) = Z/2Z!
		SampleDegree: 3,
	})
	if err != nil || !freudEq.IsIsomorphismInStableRange || !freudEq.DegreePreservationVerified {
		return nil, fmt.Errorf("ai/wave9: FreudenthalSuspensionEquiv failed: rep=%+v err=%v", freudEq, err)
	}
	suiteRep, err := gentzen.VerifyFreudenthalAndCupRingSuite()
	if err != nil || !suiteRep.AllChecksPassed {
		return nil, fmt.Errorf("ai/wave9: VerifyFreudenthalAndCupRingSuite failed: rep=%+v err=%v", suiteRep, err)
	}

	// 2. Knuth-Bendix v0.2.0: LPO/KBO orderings + Unfailing Completion for Abelian Group + DecideWordProblem
	vset := map[string]bool{"x": true, "y": true, "z": true}
	termS, err := knuthbendix.ParseTerm("inv(add(x, y))", vset)
	if err != nil {
		return nil, err
	}
	termT, err := knuthbendix.ParseTerm("add(inv(y), inv(x))", vset)
	if err != nil {
		return nil, err
	}
	lpoCmp := knuthbendix.CompareLPO(termS, termT, []string{"inv", "add", "0"})
	kboCmp, err := knuthbendix.CompareKBO(termS, termT, knuthbendix.KBOSpec{
		Precedence:    []string{"inv", "add", "0"},
		SymbolWeights: map[string]int{"inv": 0, "add": 1, "0": 1},
		SymbolArities: map[string]int{"inv": 1, "add": 2, "0": 0},
		VarWeight:     1,
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave9: CompareKBO failed: %w", err)
	}
	lpoKboOK := lpoCmp == knuthbendix.OrderGreater && kboCmp == knuthbendix.OrderGreater

	abGroupTheory, err := knuthbendix.CompleteEquationalTheory(knuthbendix.EquationalTheorySpec{
		Name:       "abelian_group_unfailing",
		Ordering:   "lpo",
		Precedence: []string{"inv", "add", "0"},
		Variables:  []string{"x", "y", "z"},
		Equations: []knuthbendix.Equation{
			{LHS: "add(0, x)", RHS: "x"},
			{LHS: "add(inv(x), x)", RHS: "0"},
			{LHS: "add(add(x, y), z)", RHS: "add(x, add(y, z))"},
			{LHS: "add(x, y)", RHS: "add(y, x)"},
		},
	})
	if err != nil || !abGroupTheory.TerminationVerified || !abGroupTheory.AxiomsJoinableVerified || !abGroupTheory.ConfluenceVerified {
		return nil, fmt.Errorf("ai/wave9: CompleteEquationalTheory failed: res=%+v err=%v", abGroupTheory, err)
	}
	wordEq, err := knuthbendix.DecideWordProblem(abGroupTheory, "add(y, add(inv(x), add(x, z)))", "add(z, y)")
	if err != nil || !wordEq.Equal {
		return nil, fmt.Errorf("ai/wave9: DecideWordProblem equal check failed: dec=%+v err=%v", wordEq, err)
	}
	wordNeq, err := knuthbendix.DecideWordProblem(abGroupTheory, "add(x, y)", "add(x, z)")
	if err != nil || wordNeq.Equal {
		return nil, fmt.Errorf("ai/wave9: DecideWordProblem distinct check failed: dec=%+v err=%v", wordNeq, err)
	}

	// 3. LR(1) v0.2.0: Pager LALR(1) + Precedence Disambiguation + Counterexamples + Wagner-Graham Incremental Reuse
	ambigParser, err := lr1.CompileLALR1(lr1.GrammarSpec{
		StartSymbol: "E",
		Productions: []lr1.Production{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"id"}},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave9: CompileLALR1 ambiguous: %w", err)
	}
	counterexamples, err := lr1.SynthesizeConflictCounterexamples(ambigParser)
	if err != nil || len(counterexamples) == 0 || !counterexamples[0].Unifying {
		return nil, fmt.Errorf("ai/wave9: SynthesizeConflictCounterexamples failed: ce=%+v err=%v", counterexamples, err)
	}

	disambigParser, err := lr1.CompileLALR1(lr1.GrammarSpec{
		StartSymbol:   "Prog",
		MergeStrategy: "pager",
		Productions: []lr1.Production{
			{LHS: "Prog", RHS: []string{"Prog", "Stmt"}},
			{LHS: "Prog", RHS: []string{"Stmt"}},
			{LHS: "Stmt", RHS: []string{"E", ";"}},
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"E", "*", "E"}},
			{LHS: "E", RHS: []string{"id"}},
		},
		Precedence: []lr1.PrecedenceDecl{
			{Assoc: lr1.AssocLeft, Level: 1, Symbols: []string{"+"}},
			{Assoc: lr1.AssocLeft, Level: 2, Symbols: []string{"*"}},
		},
	})
	if err != nil || len(disambigParser.UnresolvedConflicts) != 0 || disambigParser.ResolvedByPrecedence == 0 {
		return nil, fmt.Errorf("ai/wave9: CompileLALR1 disambiguated failed: parser=%+v err=%v", disambigParser, err)
	}

	oldToks := []string{
		"id", "+", "id", "*", "id", ";",
		"id", "*", "id", "+", "id", ";",
		"id", "+", "id", ";",
		"id", "*", "id", ";",
	}
	initialTree, err := disambigParser.Parse(oldToks)
	if err != nil {
		return nil, fmt.Errorf("ai/wave9: initial Parse failed: %w", err)
	}
	// Edit only the 3rd statement ("id + id ;" -> "id * id + id ;") so prefix & suffix Stmts reuse O(1) CST subtrees!
	newToks := []string{
		"id", "+", "id", "*", "id", ";",
		"id", "*", "id", "+", "id", ";",
		"id", "*", "id", "+", "id", ";",
		"id", "*", "id", ";",
	}
	edit := lr1.DiffTokenEdit(oldToks, newToks)
	incRes, err := lr1.ParseIncremental(disambigParser, initialTree, edit, newToks)
	if err != nil {
		return nil, fmt.Errorf("ai/wave9: ParseIncremental failed: %w", err)
	}
	freshTree, err := disambigParser.Parse(newToks)
	if err != nil {
		return nil, fmt.Errorf("ai/wave9: fresh Parse failed: %w", err)
	}
	incParity := incRes.Tree != nil && incRes.Tree.Bracketed() == freshTree.Bracketed() && incRes.ReusedSubtrees >= 2
	if !incParity {
		return nil, fmt.Errorf("ai/wave9: incremental CST mismatch: reused=%d tree=%s vs %s",
			incRes.ReusedSubtrees, incRes.Tree.Bracketed(), freshTree.Bracketed())
	}

	return &FreudenthalKnuthBendixLR1Report{
		GentzenVersion:                   gentzen.Version,
		KnuthBendixVersion:               knuthbendix.Version,
		LR1Version:                       "v" + lr1.Version,
		FreudenthalStableIsoVerified:     freudEq.IsIsomorphismInStableRange && freudEq.DegreePreservationVerified,
		Pi4S3ZMod2Verified:               suiteRep.Pi4S3ZMod2SigmaEtaVerified,
		EMRP2H2ZCardinality:              suiteRep.EMRP2H2ZCardinality,
		CP2VsWedgeS2S4SeparatedByCupRing: suiteRep.CP2VsWedgeS2S4SeparatedByCupRing,
		TorusExteriorAlgebraVerified:     suiteRep.TorusExteriorAlgebraVerified,
		LPOAndKBOOrderingsVerified:       lpoKboOK,
		KBUnfailingRulesCount:            len(abGroupTheory.Rules),
		KBConfluenceVerified:             abGroupTheory.ConfluenceVerified,
		KBWordProblemDecidedEqual:        wordEq.Equal,
		KBWordProblemDistinctRejected:    !wordNeq.Equal,
		LALR1PagerMergedStates:           disambigParser.MergedStateCount,
		LALR1ResolvedByPrecedence:        disambigParser.ResolvedByPrecedence,
		ConflictCounterexampleUnifying:   counterexamples[0].Unifying,
		IncrementalReusedSubtrees:        incRes.ReusedSubtrees,
		IncrementalReusedTokens:          incRes.ReusedTokens,
		IncrementalParityVerified:        incParity,
		AllCertified:                     true,
	}, nil
}
