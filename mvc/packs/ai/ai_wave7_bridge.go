package ai

import (
	"context"
	"errors"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/datalog"
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
)

// EGraphDatalogPushoutReport summarizes the Wave 7 neuro-symbolic & homotopy-theoretic pipeline:
//   - egraph v0.3.0 ConstantAndIntervalAnalysis + ConditionalRewriteRule + ExtractOptimalAST & ExtractDAGSharedSchedule
//   - datalog v0.2.0 StratifiedProgram + ComputeStrata + EvaluateSemiNaive + ExplainWhyProvenance N[X] + RewriteMagicSets
//   - gentzen v0.8.0 SuspensionBoolS1Equiv + NewTorusMayerVietorisSpan / ComputeMayerVietorisPushout beta=(1,2,1)
type EGraphDatalogPushoutReport struct {
	EGraphVersion               string                             `json:"egraph_version"`
	EGraphSaturatedClasses      int                                `json:"egraph_saturated_classes"`
	EGraphOptimalAST            string                             `json:"egraph_optimal_ast"`
	EGraphOptimalASTCost        float64                            `json:"egraph_optimal_ast_cost"`
	EGraphDAGScheduleSteps      int                                `json:"egraph_dag_schedule_steps"`
	EGraphDAGSharedClasses      int                                `json:"egraph_dag_shared_classes"`
	EGraphTotalDAGCost          float64                            `json:"egraph_total_dag_cost"`
	EGraphEquivalentTreeCost    float64                            `json:"egraph_equivalent_tree_cost"`
	EGraphZeroGuardSound        bool                               `json:"egraph_zero_guard_sound"`
	DatalogVersion              string                             `json:"datalog_version"`
	DatalogStrataCount          int                                `json:"datalog_strata_count"`
	DatalogSemiNaiveStats       datalog.SemiNaiveStats             `json:"datalog_semi_naive_stats"`
	DatalogWhyProvenance        datalog.WhyProvenanceExplanation   `json:"datalog_why_provenance"`
	DatalogMagicPredicates      []string                           `json:"datalog_magic_predicates"`
	DatalogMagicMatchedTuples   int                                `json:"datalog_magic_matched_tuples"`
	GentzenVersion              string                             `json:"gentzen_version"`
	SuspensionBoolS1Certified   bool                               `json:"suspension_bool_s1_certified"`
	TorusMayerVietorisBetti     []int                              `json:"torus_mayer_vietoris_betti"`
	TorusEulerCharacteristic    int                                `json:"torus_euler_characteristic"`
	HomotopyPushoutSuite        *gentzen.HomotopyPushoutTorusReport `json:"homotopy_pushout_suite"`
	AllCertified                bool                               `json:"all_certified"`
}

// VerifyEGraphDatalogAndHomotopyPushout executes the Wave 7 AI & Formal Verification domain bridge.
func VerifyEGraphDatalogAndHomotopyPushout(ctx context.Context) (*EGraphDatalogPushoutReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. E-Graph v0.3.0: ConstantAndIntervalAnalysis + ConditionalRewriteRule + AST & DAG-Shared Extraction.
	analysis := egraph.NewConstantAndIntervalAnalysis()
	analysis.SetVarInterval("x", 4.0, 12.0) // strictly positive -> DefinitelyNonZero
	analysis.SetVarInterval("y", 2.0, 8.0)  // strictly positive -> DefinitelyNonZero
	analysis.SetVarInterval("z", -5.0, 5.0) // straddles 0 -> NOT DefinitelyNonZero!

	ag := egraph.NewAnalyzedEGraph[egraph.ConstIntervalData](analysis)
	expr1, err := egraph.ParseExpr("(+ (/ (* (+ x 3) y) y) (/ (<< (+ x 3) 1) 2))")
	if err != nil {
		return nil, fmt.Errorf("ai/wave7: ParseExpr(expr1): %w", err)
	}
	expr2, err := egraph.ParseExpr("(* (/ y y) (+ x 3))")
	if err != nil {
		return nil, fmt.Errorf("ai/wave7: ParseExpr(expr2): %w", err)
	}
	unsafeDivExpr, err := egraph.ParseExpr("(/ z z)")
	if err != nil {
		return nil, fmt.Errorf("ai/wave7: ParseExpr(unsafeDivExpr): %w", err)
	}

	root1 := ag.AddExpr(expr1)
	root2 := ag.AddExpr(expr2)
	unsafeRoot := ag.AddExpr(unsafeDivExpr)
	oneID := ag.Add(egraph.ENode{Op: "1"})

	rules := egraph.StandardConditionalAlgebraicRules()
	customRule, err := egraph.MakeConditionalRule[egraph.ConstIntervalData](
		"double-add-to-shl1",
		"(+ ?a ?a)",
		"(<< ?a 1)",
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("ai/wave7: MakeConditionalRule: %w", err)
	}
	rules = append(rules, customRule)

	satRep := ag.SaturateConditional(rules, 16, 4000)
	zeroGuardSound := ag.Find(unsafeRoot) != ag.Find(oneID)
	if !zeroGuardSound {
		return nil, errors.New("ai/wave7: unsound (/ z z) => 1 rewrite fired when 0 in [-5, 5]")
	}

	costModel := egraph.DefaultCostModel()
	optAST, optCost, err := ag.ExtractOptimalAST(root1, costModel)
	if err != nil {
		return nil, fmt.Errorf("ai/wave7: ExtractOptimalAST: %w", err)
	}
	dagSched, err := ag.ExtractDAGSharedSchedule([]egraph.EClassID{root1, root2}, costModel)
	if err != nil {
		return nil, fmt.Errorf("ai/wave7: ExtractDAGSharedSchedule: %w", err)
	}
	if !dagSched.VerifyTopologicalAndAcyclic() || dagSched.TotalDAGCost >= dagSched.EquivalentTreeCost {
		return nil, fmt.Errorf("ai/wave7: unexpected DAG schedule: %+v", dagSched)
	}

	// 2. Datalog v0.2.0: StratifiedProgram + ComputeStrata + EvaluateSemiNaive + N[X] Provenance + Magic Sets.
	prog := datalog.NewStratifiedProgram()
	const dlSrc = `
		[e1] edge("n1", "n2").
		[e2] edge("n2", "n3").
		[e3] edge("n1", "n3").
		[e4] edge("n3", "n4").
		[e5] sanctioned("n4").

		reach(X, Y) :- edge(X, Y).
		reach(X, Z) :- reach(X, Y), edge(Y, Z).
		compliant_reach(X, Y) :- reach(X, Y), not sanctioned(Y).
		hop_fanout(X, COUNT(Y)) :- edge(X, Y).
	`
	if err := prog.LoadProgram(dlSrc); err != nil {
		return nil, fmt.Errorf("ai/wave7: LoadProgram: %w", err)
	}
	strata, err := prog.ComputeStrata()
	if err != nil {
		return nil, fmt.Errorf("ai/wave7: ComputeStrata: %w", err)
	}
	if len(strata) < 2 {
		return nil, fmt.Errorf("ai/wave7: expected >= 2 strata for stratified negation/aggregation, got %d", len(strata))
	}
	snStats, err := prog.EvaluateSemiNaive()
	if err != nil {
		return nil, fmt.Errorf("ai/wave7: EvaluateSemiNaive: %w", err)
	}
	whyExp := prog.ExplainWhyProvenance("reach", []string{"n1", "n3"})
	if !whyExp.Found || len(whyExp.MinimalWitnessSets) != 2 {
		return nil, fmt.Errorf("ai/wave7: expected 2 minimal witnesses for reach(n1,n3), got %+v", whyExp)
	}
	compliantRows, err := prog.Query(`compliant_reach("n1", Y)`)
	if err != nil || len(compliantRows) != 2 {
		return nil, fmt.Errorf("ai/wave7: unexpected compliant_reach rows=%+v err=%v", compliantRows, err)
	}

	magicGoal := datalog.Atom{
		Predicate: "reach",
		Terms: []datalog.Term{
			{Value: "n1", IsVariable: false},
			{Value: "Target", IsVariable: true},
		},
	}
	magicProg, err := datalog.RewriteMagicSets(prog, magicGoal)
	if err != nil {
		return nil, fmt.Errorf("ai/wave7: RewriteMagicSets: %w", err)
	}
	if _, err := magicProg.EvaluateSemiNaive(); err != nil {
		return nil, fmt.Errorf("ai/wave7: magicProg.EvaluateSemiNaive: %w", err)
	}
	magicHits, err := magicProg.QueryAtom(magicGoal)
	if err != nil || len(magicHits) != 3 || magicProg.MagicInfo == nil || len(magicProg.MagicInfo.MagicPredicates) == 0 {
		return nil, fmt.Errorf("ai/wave7: unexpected Magic Sets result hits=%d info=%+v err=%v", len(magicHits), magicProg.MagicInfo, err)
	}

	// 3. Gentzen v0.8.0: SuspensionBoolS1Equiv + Torus Mayer-Vietoris Homology beta=(1,2,1).
	cubCtx := gentzen.NewCubicalContext()
	sbEquiv := gentzen.SuspensionBoolS1Equiv()
	if err := gentzen.VerifyCubicalEquivalence(
		cubCtx,
		sbEquiv,
		[]gentzen.CubicalTerm{gentzen.North(), gentzen.South()},
		[]gentzen.CubicalTerm{gentzen.CubicalS1Base()},
	); err != nil {
		return nil, fmt.Errorf("ai/wave7: SuspensionBoolS1Equiv failed: %w", err)
	}
	torusSpan := gentzen.NewTorusMayerVietorisSpan()
	mvTorus, err := gentzen.ComputeMayerVietorisPushout(torusSpan)
	if err != nil {
		return nil, fmt.Errorf("ai/wave7: ComputeMayerVietorisPushout(T^2): %w", err)
	}
	if len(mvTorus.PushoutBetti) != 3 ||
		mvTorus.PushoutBetti[0] != 1 || mvTorus.PushoutBetti[1] != 2 || mvTorus.PushoutBetti[2] != 1 ||
		mvTorus.EulerCharacteristic != 0 || !mvTorus.ConeCrossCheckMatch {
		return nil, fmt.Errorf("ai/wave7: unexpected T^2 Mayer-Vietoris homology: %+v", mvTorus)
	}
	suiteRep, err := gentzen.VerifyHomotopyPushoutTorusSuite()
	if err != nil || !suiteRep.AllChecksPassed {
		return nil, fmt.Errorf("ai/wave7: VerifyHomotopyPushoutTorusSuite: rep=%+v err=%v", suiteRep, err)
	}

	allCertified := zeroGuardSound &&
		dagSched.VerifyTopologicalAndAcyclic() &&
		dagSched.TotalDAGCost < dagSched.EquivalentTreeCost &&
		whyExp.Found &&
		len(whyExp.MinimalWitnessSets) == 2 &&
		len(magicHits) == 3 &&
		mvTorus.ConeCrossCheckMatch &&
		suiteRep.AllChecksPassed

	return &EGraphDatalogPushoutReport{
		EGraphVersion:             "v0.3.0",
		EGraphSaturatedClasses:    satRep.Classes,
		EGraphOptimalAST:          optAST.String(),
		EGraphOptimalASTCost:      optCost,
		EGraphDAGScheduleSteps:    len(dagSched.Steps),
		EGraphDAGSharedClasses:    dagSched.SharedClasses,
		EGraphTotalDAGCost:        dagSched.TotalDAGCost,
		EGraphEquivalentTreeCost:  dagSched.EquivalentTreeCost,
		EGraphZeroGuardSound:      zeroGuardSound,
		DatalogVersion:            "v0.2.0",
		DatalogStrataCount:        len(strata),
		DatalogSemiNaiveStats:     snStats,
		DatalogWhyProvenance:      whyExp,
		DatalogMagicPredicates:    magicProg.MagicInfo.MagicPredicates,
		DatalogMagicMatchedTuples: len(magicHits),
		GentzenVersion:            gentzen.Version,
		SuspensionBoolS1Certified: true,
		TorusMayerVietorisBetti:   mvTorus.PushoutBetti,
		TorusEulerCharacteristic:  mvTorus.EulerCharacteristic,
		HomotopyPushoutSuite:      suiteRep,
		AllCertified:              allCertified,
	}, nil
}
