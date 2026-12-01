package ai

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/angluin"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/cic"
	"github.com/ericsonweah/rawgo/primitives/datalog"
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/grobner"
	"github.com/ericsonweah/rawgo/primitives/knuthbendix"
	"github.com/ericsonweah/rawgo/primitives/lr1"
	"github.com/ericsonweah/rawgo/primitives/lsp"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/pomdp"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// VerifyConsolidatedDomainPrimitives executes representative standalone formal & decision-theoretic primitives for the ai pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rep1, err := cic.VerifyDependentGovernanceProof(cic.DependentGovernanceSpec{})
	if err != nil {
		return nil, err
	}
	spec2 := pomdp.PresetPOMDPSpec("", "standalone-showcase")
	rep2, err := pomdp.SolvePOMDPBeliefPlan(spec2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack":          "ai",
		"cic":           rep1,
		"pomdp":         rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}

// ============================================================================
// Directed HoTT, Relational Octagon, Büchi Liveness & Capability-Guarded RAG
// ============================================================================

// DirectedHoTTOctagonBuchiRAGReport summarizes the formal-verification & agentic RAG pipeline:
//   - gentzen Riehl-Shulman Directed / Simplicial Type Theory (Delta^1, Segal, Rezk, covariant Yoneda)
//   - absinterp Mine (2006) Relational Octagon Abstract Domain conservation certification
//   - buchi LTL -> GBA -> BA + Courcoubetis-Vardi-Wolper-Yannakakis NDFS lasso counterexample synthesis
//   - mcp HMAC-SHA256 capability token attenuation, server->client elicitation, & structured tool output
//   - vector IVF-PQ + RaBitQ 1-bit POPCNT quantization + Reciprocal Rank Fusion (RRF)
type DirectedHoTTOctagonBuchiRAGReport struct {
	DirectedHoTT                gentzen.DirectedHoTTReport       `json:"directed_hott"`
	OctagonConservation         absinterp.ConservationLoopReport `json:"octagon_conservation"`
	SettlementLiveness          buchi.SettlementLivenessReport   `json:"settlement_liveness"`
	MCPCapabilityAttenuated     bool                             `json:"mcp_capability_attenuated"`
	MCPEscalationRejected       bool                             `json:"mcp_escalation_rejected"`
	MCPForbiddenToolDenied      bool                             `json:"mcp_forbidden_tool_denied"`
	MCPElicitationAccepted      bool                             `json:"mcp_elicitation_accepted"`
	MCPStructuredOutputVerified bool                             `json:"mcp_structured_output_verified"`
	IVFPQCompressionRatio       float64                          `json:"ivfpq_compression_ratio"`
	RaBitQOrthogonalityMaxErr   float64                          `json:"rabitq_orthogonality_max_err"`
	HybridRRFTopDocumentID      string                           `json:"hybrid_rrf_top_document_id"`
	HybridRRFResultCount        int                              `json:"hybrid_rrf_result_count"`
	AllCertified                bool                             `json:"all_certified"`
}

type wave6RAGStructuredOut struct {
	Approved bool   `json:"approved"`
	Reviewer string `json:"reviewer"`
	TopDoc   string `json:"top_doc"`
	RRFHits  int    `json:"rrf_hits"`
}

// VerifyDirectedHoTTOctagonBuchiAndRAG executes the Directed-HoTT, Octagon, Büchi, MCP capability sandbox,
// and IVF-PQ / RaBitQ / RRF hybrid retrieval verification suite.
func VerifyDirectedHoTTOctagonBuchiAndRAG(ctx context.Context) (*DirectedHoTTOctagonBuchiRAGReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	dhott, err := gentzen.VerifyDirectedHoTTSuite()
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: VerifyDirectedHoTTSuite: %w", err)
	}
	if !dhott.AllChecksPassed {
		return nil, errors.New("ai/wave6: DirectedHoTTSuite checks did not all pass")
	}

	octRep, err := absinterp.VerifyConservationLoopOctagon(1000, 10, 25)
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: VerifyConservationLoopOctagon: %w", err)
	}
	if !octRep.OctagonConservationCertified || !octRep.OctagonAccountBoundsCertified || octRep.IntervalConservationCertified {
		return nil, fmt.Errorf("ai/wave6: unexpected octagon conservation report: %+v", octRep)
	}

	livRep, err := buchi.VerifySettlementLivenessSuite()
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: VerifySettlementLivenessSuite: %w", err)
	}
	if !livRep.AllChecksPassed || livRep.UnfairStarvationLasso == nil {
		return nil, fmt.Errorf("ai/wave6: unexpected settlement liveness report: %+v", livRep)
	}

	const dim = 16
	corpus := make([]vector.Record, 0, 12)
	docNames := []string{
		"doc-directed-hott",
		"doc-octagon-conservation",
		"doc-buchi-liveness",
		"doc-mcp-capabilities",
		"doc-rabitq-popcnt",
		"doc-ivfpq-adc",
		"doc-frost-schnorr",
		"doc-bfv-simd",
		"doc-halo-ipa",
		"doc-frtb-pillar1",
		"doc-nodal-dg",
		"doc-mgrit-parareal",
	}
	for i, id := range docNames {
		vec := make([]float32, dim)
		vec[i%dim] = 1.0
		vec[(i+3)%dim] = 0.35
		vec[(i+7)%dim] = -0.20
		corpus = append(corpus, vector.Record{
			ID:       id,
			Vector:   vec,
			Metadata: map[string]string{"topic": id},
		})
	}
	queryVec := make([]float32, dim)
	copy(queryVec, corpus[0].Vector)

	ivfIdx, err := vector.NewIVFPQIndex(vector.IVFPQConfig{
		Dimension:   dim,
		Metric:      vector.MetricCosine,
		NList:       4,
		M:           4,
		KSub:        8,
		KMeansIters: 12,
		Seed:        20261115,
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: NewIVFPQIndex: %w", err)
	}
	if err := ivfIdx.TrainAndAdd(corpus); err != nil {
		return nil, fmt.Errorf("ai/wave6: IVFPQ TrainAndAdd: %w", err)
	}
	ivfHits, err := ivfIdx.SearchADC(queryVec, 4, 5, nil)
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: IVFPQ SearchADC: %w", err)
	}
	compStats := ivfIdx.CompressionStats()

	rabitqIdx, err := vector.NewRaBitQIndex(vector.RaBitQConfig{
		Dimension:        dim,
		Metric:           vector.MetricCosine,
		Seed:             20261115,
		QueryBits:        4,
		KeepExactVectors: true,
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: NewRaBitQIndex: %w", err)
	}
	if err := rabitqIdx.Build(corpus); err != nil {
		return nil, fmt.Errorf("ai/wave6: RaBitQ Build: %w", err)
	}
	rabitqHits, err := rabitqIdx.Search(queryVec, 5, 2, nil)
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: RaBitQ Search: %w", err)
	}
	orthoErr := rabitqIdx.MaxOrthogonalityError()

	rrfFused := vector.FuseReciprocalRank(60, ivfHits, rabitqHits)
	if len(rrfFused) == 0 || rrfFused[0].ID != "doc-directed-hott" {
		return nil, fmt.Errorf("ai/wave6: unexpected RRF top result: %+v", rrfFused)
	}

	capSecret := []byte("rawgo-wave6-ai-mcp-capability-secret-32b!")
	now := time.Now()
	rootCap, err := mcp.NewCapabilityToken(capSecret, mcp.CapabilityToken{
		Principal:                  "agent-orchestrator",
		IssuedAtUnix:               now.Add(-time.Minute).Unix(),
		ExpiresAtUnix:              now.Add(10 * time.Minute).Unix(),
		AllowedTools:               []string{"rag.hybrid_verify", "rag.read_status"},
		AllowedResourceURIPrefixes: []string{"rawgo://formal/"},
		MaxCalls:                   4,
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: NewCapabilityToken: %w", err)
	}
	childCap, err := mcp.AttenuateCapabilityToken(capSecret, rootCap, mcp.CapabilityToken{
		Principal:                  "agent-verifier-worker",
		ExpiresAtUnix:              now.Add(5 * time.Minute).Unix(),
		AllowedTools:               []string{"rag.hybrid_verify"},
		AllowedResourceURIPrefixes: []string{"rawgo://formal/proofs/"},
		MaxCalls:                   2,
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: AttenuateCapabilityToken: %w", err)
	}
	_, escErr := mcp.AttenuateCapabilityToken(capSecret, childCap, mcp.CapabilityToken{
		ExpiresAtUnix: now.Add(5 * time.Minute).Unix(),
		AllowedTools:  []string{"admin.drop_index"},
		MaxCalls:      1,
	})
	escalationRejected := errors.Is(escErr, mcp.ErrCapabilityEscalation)
	if !escalationRejected {
		return nil, fmt.Errorf("ai/wave6: expected ErrCapabilityEscalation, got %v", escErr)
	}

	mcpSrv := mcp.NewServer(mcp.ServerConfig{
		Name:    "rawgo-ai-wave6-mcp",
		Version: "0.2.0",
	})
	mcp.WithCapabilityGuard(mcpSrv, capSecret)

	outSchema := &mcp.Schema{
		Type: "object",
		Properties: map[string]*mcp.Schema{
			"approved": {Type: "boolean"},
			"reviewer": {Type: "string"},
			"top_doc":  {Type: "string"},
			"rrf_hits": {Type: "integer"},
		},
		Required: []string{"approved", "reviewer", "top_doc", "rrf_hits"},
	}
	if err := mcpSrv.RegisterTool(mcp.Tool{
		Name:         "rag.hybrid_verify",
		Description:  "Executes capability-guarded formal RAG verification with user elicitation",
		InputSchema:  &mcp.Schema{Type: "object"},
		OutputSchema: outSchema,
	}, func(toolCtx context.Context, cc *mcp.CallContext, _ map[string]any) (*mcp.CallToolResult, error) {
		elicitRes, eErr := cc.Elicit(toolCtx, mcp.ElicitationRequest{
			Message: "Approve formal Directed-HoTT + Octagon + Buchi verification certificate?",
			RequestedSchema: &mcp.Schema{
				Type: "object",
				Properties: map[string]*mcp.Schema{
					"approved": {Type: "boolean"},
					"reviewer": {Type: "string"},
				},
				Required: []string{"approved", "reviewer"},
			},
		})
		if eErr != nil {
			return nil, eErr
		}
		approved, _ := elicitRes.Content["approved"].(bool)
		reviewer, _ := elicitRes.Content["reviewer"].(string)
		return mcp.NewStructuredResult(wave6RAGStructuredOut{
			Approved: approved && elicitRes.Action == mcp.ElicitationAccept,
			Reviewer: reviewer,
			TopDoc:   rrfFused[0].ID,
			RRFHits:  len(rrfFused),
		})
	}); err != nil {
		return nil, fmt.Errorf("ai/wave6: RegisterTool rag.hybrid_verify: %w", err)
	}
	_ = mcpSrv.RegisterTool(mcp.Tool{
		Name:        "admin.drop_index",
		Description: "Privileged tool denied to attenuated worker token",
		InputSchema: &mcp.Schema{Type: "object"},
	}, func(_ context.Context, _ *mcp.CallContext, _ map[string]any) (*mcp.CallToolResult, error) {
		return mcp.NewTextResult("dropped"), nil
	})

	cliPipe, srvPipe := mcp.NewMemoryPipePair()
	srvCtx, srvCancel := context.WithCancel(ctx)
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = mcpSrv.ServeIO(srvCtx, srvPipe, srvPipe)
	}()

	elicitAccepted := false
	mcpCli, err := mcp.DialIO(ctx, cliPipe, cliPipe, mcp.ClientConfig{
		ElicitationHandler: func(_ context.Context, req mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
			if req.Message == "" {
				return nil, errors.New("empty elicitation message")
			}
			elicitAccepted = true
			return &mcp.ElicitationResult{
				Action: mcp.ElicitationAccept,
				Content: map[string]any{
					"approved": true,
					"reviewer": "secops-formal-auditor",
				},
			}, nil
		},
	})
	if err != nil {
		_ = cliPipe.Close()
		_ = srvPipe.Close()
		srvCancel()
		<-srvDone
		return nil, fmt.Errorf("ai/wave6: mcp.DialIO: %w", err)
	}

	guardedCtx := mcp.WithCapabilityToken(ctx, childCap)
	toolRes, callErr := mcpCli.CallTool(guardedCtx, "rag.hybrid_verify", map[string]any{})
	_, forbiddenErr := mcpCli.CallTool(guardedCtx, "admin.drop_index", map[string]any{})

	_ = mcpCli.Close()
	_ = srvPipe.Close()
	srvCancel()
	<-srvDone

	if callErr != nil {
		return nil, fmt.Errorf("ai/wave6: CallTool(rag.hybrid_verify) failed: %w", callErr)
	}
	if err := mcp.ValidateStructuredOutput(outSchema, toolRes.StructuredContent); err != nil {
		return nil, fmt.Errorf("ai/wave6: structured output schema validation failed: %w", err)
	}
	forbiddenDenied := forbiddenErr != nil

	return &DirectedHoTTOctagonBuchiRAGReport{
		DirectedHoTT:                dhott,
		OctagonConservation:         octRep,
		SettlementLiveness:          livRep,
		MCPCapabilityAttenuated:     childCap.ParentID == rootCap.TokenID,
		MCPEscalationRejected:       escalationRejected,
		MCPForbiddenToolDenied:      forbiddenDenied,
		MCPElicitationAccepted:      elicitAccepted,
		MCPStructuredOutputVerified: toolRes.StructuredContent != nil,
		IVFPQCompressionRatio:       compStats.CompressionRatio,
		RaBitQOrthogonalityMaxErr:   orthoErr,
		HybridRRFTopDocumentID:      rrfFused[0].ID,
		HybridRRFResultCount:        len(rrfFused),
		AllCertified: dhott.AllChecksPassed &&
			octRep.OctagonConservationCertified &&
			livRep.AllChecksPassed &&
			escalationRejected &&
			forbiddenDenied &&
			elicitAccepted &&
			toolRes.StructuredContent != nil &&
			rrfFused[0].ID == "doc-directed-hott",
	}, nil
}

// ============================================================================
// E-Graph Conditional Equality Saturation, Stratified Datalog & Homotopy Pushouts
// ============================================================================

// EGraphDatalogPushoutReport summarizes the neuro-symbolic & homotopy-theoretic pipeline.
type EGraphDatalogPushoutReport struct {
	EGraphVersion             string                              `json:"egraph_version"`
	EGraphSaturatedClasses    int                                 `json:"egraph_saturated_classes"`
	EGraphOptimalAST          string                              `json:"egraph_optimal_ast"`
	EGraphOptimalASTCost      float64                             `json:"egraph_optimal_ast_cost"`
	EGraphDAGScheduleSteps    int                                 `json:"egraph_dag_schedule_steps"`
	EGraphDAGSharedClasses    int                                 `json:"egraph_dag_shared_classes"`
	EGraphTotalDAGCost        float64                             `json:"egraph_total_dag_cost"`
	EGraphEquivalentTreeCost  float64                             `json:"egraph_equivalent_tree_cost"`
	EGraphZeroGuardSound      bool                                `json:"egraph_zero_guard_sound"`
	DatalogVersion            string                              `json:"datalog_version"`
	DatalogStrataCount        int                                 `json:"datalog_strata_count"`
	DatalogSemiNaiveStats     datalog.SemiNaiveStats              `json:"datalog_semi_naive_stats"`
	DatalogWhyProvenance      datalog.WhyProvenanceExplanation    `json:"datalog_why_provenance"`
	DatalogMagicPredicates    []string                            `json:"datalog_magic_predicates"`
	DatalogMagicMatchedTuples int                                 `json:"datalog_magic_matched_tuples"`
	GentzenVersion            string                              `json:"gentzen_version"`
	SuspensionBoolS1Certified bool                                `json:"suspension_bool_s1_certified"`
	TorusMayerVietorisBetti   []int                               `json:"torus_mayer_vietoris_betti"`
	TorusEulerCharacteristic  int                                 `json:"torus_euler_characteristic"`
	HomotopyPushoutSuite      *gentzen.HomotopyPushoutTorusReport `json:"homotopy_pushout_suite"`
	AllCertified              bool                                `json:"all_certified"`
}

// VerifyEGraphDatalogAndHomotopyPushout executes the E-Graph, Stratified Datalog, and Homotopy Pushout domain bridge.
func VerifyEGraphDatalogAndHomotopyPushout(ctx context.Context) (*EGraphDatalogPushoutReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	analysis := egraph.NewConstantAndIntervalAnalysis()
	analysis.SetVarInterval("x", 4.0, 12.0)
	analysis.SetVarInterval("y", 2.0, 8.0)
	analysis.SetVarInterval("z", -5.0, 5.0)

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

// ============================================================================
// Hopf Fibration, Serre Spectral Sequence, CDCL/DRAT, Gröbner F4 & LSP Rope
// ============================================================================

// HopfSpectralCDCLGrobnerReport summarizes the homotopy-theoretic, SAT/DRAT, symbolic-algebraic,
// and incremental language-server domain certification suite.
type HopfSpectralCDCLGrobnerReport struct {
	GentzenVersion                   string `json:"gentzen_version"`
	CDCLVersion                      string `json:"cdcl_version"`
	GrobnerVersion                   string `json:"grobner_version"`
	LSPVersion                       string `json:"lsp_version"`
	HopfEtaInvariant                 int    `json:"hopf_eta_invariant"`
	TrivialBundleHopfInvariant       int    `json:"trivial_bundle_hopf_invariant"`
	JoinS1S1Betti                    []int  `json:"join_s1_s1_betti"`
	HopfFiberTransportShift          int    `json:"hopf_fiber_transport_shift"`
	JamesSplittingVerified           bool   `json:"james_splitting_verified"`
	HopfSerreTotalBetti              []int  `json:"hopf_serre_total_betti"`
	HopfSerreStabilizedPage          int    `json:"hopf_serre_stabilized_page"`
	TrivialSerreTotalBetti           []int  `json:"trivial_serre_total_betti"`
	TrivialSerreStabilizedPage       int    `json:"trivial_serre_stabilized_page"`
	S3SeparatedFromS2xS1             bool   `json:"s3_separated_from_s2_x_s1"`
	CDCLSatModelVerified             bool   `json:"cdcl_sat_model_verified"`
	CDCLPHP43UnsatProven             bool   `json:"cdcl_php43_unsat_proven"`
	CDCLDRATProofSteps               int    `json:"cdcl_drat_proof_steps"`
	CDCLDRATCertificateVerified      bool   `json:"cdcl_drat_certificate_verified"`
	GrobnerF4BasisSize               int    `json:"grobner_f4_basis_size"`
	GrobnerQuotientDimension         int    `json:"grobner_quotient_dimension"`
	GrobnerCommutingMatricesVerified bool   `json:"grobner_commuting_matrices_verified"`
	GrobnerRadicalMemberVerified     bool   `json:"grobner_radical_member_verified"`
	GrobnerRadicalExponent           int    `json:"grobner_radical_exponent"`
	LSPRopeUTF16RoundTripVerified    bool   `json:"lsp_rope_utf16_round_trip_verified"`
	LSPSemanticTokenCount            int    `json:"lsp_semantic_token_count"`
	LSPCrossLayerRenameFilesEdited   int    `json:"lsp_cross_layer_rename_files_edited"`
	LSPQuickFixActionsGenerated      int    `json:"lsp_quick_fix_actions_generated"`
	AllCertified                     bool   `json:"all_certified"`
}

func buildPHP43Clauses() (int, [][]int) {
	var clauses [][]int
	v := func(p, h int) int { return p*3 + h + 1 }
	for p := 0; p < 4; p++ {
		clauses = append(clauses, []int{v(p, 0), v(p, 1), v(p, 2)})
	}
	for h := 0; h < 3; h++ {
		for p1 := 0; p1 < 4; p1++ {
			for p2 := p1 + 1; p2 < 4; p2++ {
				clauses = append(clauses, []int{-v(p1, h), -v(p2, h)})
			}
		}
	}
	return 12, clauses
}

// VerifyHopfSpectralCDCLGrobnerAndLSP executes the Hopf fibration, CDCL DRAT, Gröbner F4, and LSP certification bridge.
func VerifyHopfSpectralCDCLGrobnerAndLSP(ctx context.Context) (*HopfSpectralCDCLGrobnerReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	hopfRep, err := gentzen.EvaluateHopfFibrationS3(gentzen.HopfFibrationSpec{
		BaseDegreeK:      1,
		InitialFiberWind: 2,
		MeridianSamples:  []int{-2, -1, 0, 1, 2},
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave8: EvaluateHopfFibrationS3: %w", err)
	}
	if !hopfRep.DistinguishesS3FromS2xS1 || hopfRep.HopfInvariant != 1 || !hopfRep.JoinEquivS3BettiVerified {
		return nil, fmt.Errorf("ai/wave8: unexpected HopfInvariantReport: %+v", hopfRep)
	}

	trRep, err := gentzen.TransportHopfFiberS1(3, -2)
	if err != nil || !trRep.CubicalVerified || trRep.WindingShift != -2 {
		return nil, fmt.Errorf("ai/wave8: TransportHopfFiberS1 failed: %+v err=%v", trRep, err)
	}

	jamesRep, err := gentzen.VerifyJamesSuspensionSplitting(4)
	if err != nil || !jamesRep.AllSuspensionSplittingsOK || !jamesRep.AllFiltrationInclusionsOK || !jamesRep.CubicalOmegaSuspMapVerified {
		return nil, fmt.Errorf("ai/wave8: VerifyJamesSuspensionSplitting failed: %+v err=%v", jamesRep, err)
	}

	hopfSerre, err := gentzen.ComputeSpectralSequence(gentzen.BuildHopfSerreSpectralModel())
	if err != nil {
		return nil, fmt.Errorf("ai/wave8: ComputeSpectralSequence(Hopf): %w", err)
	}
	trivSerre, err := gentzen.ComputeSpectralSequence(gentzen.BuildTrivialProductS2xS1SpectralModel())
	if err != nil {
		return nil, fmt.Errorf("ai/wave8: ComputeSpectralSequence(Trivial): %w", err)
	}
	suiteRep, err := gentzen.VerifyHopfJamesSpectralSuite()
	if err != nil || !suiteRep.AllChecksPassed {
		return nil, fmt.Errorf("ai/wave8: VerifyHopfJamesSpectralSuite failed: %+v err=%v", suiteRep, err)
	}

	s3Separated := slices.Equal(hopfSerre.TotalCohomologyBetti, []int{1, 0, 0, 1}) &&
		slices.Equal(trivSerre.TotalCohomologyBetti, []int{1, 1, 1, 1}) &&
		hopfSerre.StabilizedPage == 3 &&
		trivSerre.StabilizedPage == 0 &&
		hopfSerre.ConvergedVerified &&
		trivSerre.ConvergedVerified
	if !s3Separated {
		return nil, fmt.Errorf("ai/wave8: Serre spectral sequence did not separate S^3 %v from S^2xS^1 %v",
			hopfSerre.TotalCohomologyBetti, trivSerre.TotalCohomologyBetti)
	}

	satClauses := [][]int{
		{1, 2},
		{-1, 3},
		{-2, 3},
		{-3, 4},
	}
	satRes, err := cdcl.SolveCDCL2WL(4, satClauses)
	if err != nil || !satRes.Satisfiable || !satRes.CertificateVerified || !cdcl.VerifyCNFModel(satClauses, satRes.Assignment) {
		return nil, fmt.Errorf("ai/wave8: SolveCDCL2WL(SAT) failed: %+v err=%v", satRes, err)
	}

	phpVars, phpClauses := buildPHP43Clauses()
	unsatRes, err := cdcl.SolveCDCL2WL(phpVars, phpClauses)
	if err != nil || unsatRes.Satisfiable || !unsatRes.CertificateVerified || len(unsatRes.DRATProof) == 0 {
		return nil, fmt.Errorf("ai/wave8: SolveCDCL2WL(PHP43) failed: %+v err=%v", unsatRes, err)
	}
	dratText := cdcl.FormatDRATText(unsatRes.DRATProof)
	parsedDRAT, err := cdcl.ParseDRATText(dratText)
	if err != nil || len(parsedDRAT) == 0 {
		return nil, fmt.Errorf("ai/wave8: FormatDRATText/ParseDRATText failed: %v", err)
	}
	dratOK, err := cdcl.VerifyDRATProof(phpClauses, parsedDRAT)
	if err != nil || !dratOK {
		return nil, fmt.Errorf("ai/wave8: VerifyDRATProof failed: ok=%v err=%v", dratOK, err)
	}

	g1 := grobner.NewRatPoly(2, grobner.OrderGrevLex, []grobner.RatTerm{
		grobner.NewRatTerm(1, 1, 2, 0),
		grobner.NewRatTerm(1, 1, 0, 2),
		grobner.NewRatTerm(-1, 1, 0, 0),
	})
	g2 := grobner.NewRatPoly(2, grobner.OrderGrevLex, []grobner.RatTerm{
		grobner.NewRatTerm(1, 1, 2, 0),
		grobner.NewRatTerm(-1, 1, 0, 1),
	})
	f4Res, err := grobner.ComputeGrobnerF4(grobner.F4Config{
		NumVars:    2,
		Order:      grobner.OrderGrevLex,
		Generators: []grobner.RatPoly{g1, g2},
	})
	if err != nil || len(f4Res.ReducedBasis) == 0 {
		return nil, fmt.Errorf("ai/wave8: ComputeGrobnerF4 failed: %+v err=%v", f4Res, err)
	}
	quotRep, err := grobner.AnalyzeQuotientAlgebra([]grobner.RatPoly{g1, g2}, 2, grobner.OrderGrevLex)
	if err != nil || !quotRep.IsZeroDimensional || quotRep.VectorSpaceDimension != 4 || !quotRep.CommutingVerified {
		return nil, fmt.Errorf("ai/wave8: AnalyzeQuotientAlgebra failed: %+v err=%v", quotRep, err)
	}

	radGen1 := grobner.NewRatPoly(2, grobner.OrderGrevLex, []grobner.RatTerm{
		grobner.NewRatTerm(1, 1, 2, 0),
		grobner.NewRatTerm(-1, 1, 0, 1),
	})
	radGen2 := grobner.NewRatPoly(2, grobner.OrderGrevLex, []grobner.RatTerm{
		grobner.NewRatTerm(1, 1, 0, 2),
	})
	targetX := grobner.NewRatPoly(2, grobner.OrderGrevLex, []grobner.RatTerm{
		grobner.NewRatTerm(1, 1, 1, 0),
	})
	radRep, err := grobner.ProveRadicalIdealMembership(
		[]grobner.RatPoly{radGen1, radGen2},
		targetX,
		2,
		grobner.OrderGrevLex,
	)
	if err != nil || !radRep.InRadical || radRep.InIdealDirectly || radRep.RadicalExponent != 4 {
		return nil, fmt.Errorf("ai/wave8: ProveRadicalIdealMembership failed: %+v err=%v", radRep, err)
	}

	rope := lsp.NewTextRope("<h1>🚀 Desk</h1>\r\n<a href=\"{{ route \"orders.show\" }}\">Open</a>\n")
	posBefore := rope.ByteToLineColUTF16(rope.Len())
	backByte, err := rope.LineColUTF16ToByte(posBefore)
	if err != nil || backByte != rope.Len() {
		return nil, fmt.Errorf("ai/wave8: TextRope UTF-16 coordinate round-trip failed: byte=%d want=%d err=%v", backByte, rope.Len(), err)
	}
	if err := rope.ApplyIncrementalChange(lsp.TextDocumentContentChangeEvent{
		Range: &lsp.Range{
			Start: lsp.Position{Line: 0, Character: 4},
			End:   lsp.Position{Line: 0, Character: 6},
		},
		Text: "Quantum",
	}); err != nil || !strings.HasPrefix(rope.String(), "<h1>Quantum Desk</h1>\r\n") {
		return nil, fmt.Errorf("ai/wave8: TextRope surrogate-pair edit failed: got=%q err=%v", rope.String(), err)
	}

	wsIdx := lsp.NewWorkspaceIndex()
	ds := lsp.NewDocumentStore()
	goURI := lsp.DocumentURI("file:///workspace/app/routes.go")
	goSrc := "package app\nfunc register(r *Router) {\n\tr.Get(\"/orders/{id}\", showOrder).Name(\"orders.show\")\n}\n"
	tplURI := lsp.DocumentURI("file:///workspace/views/orders.rawgo.html")
	tplSrc := "<section>\n  <a href=\"{{ route \"orders.show\" }}\">Show</a>\n  <a href=\"{{ route \"orders.shwo\" }}\">Typo</a>\n</section>\n"
	ds.Open(lsp.TextDocumentItem{URI: goURI, LanguageID: "go", Version: 1, Text: goSrc})
	tplDoc := ds.Open(lsp.TextDocumentItem{URI: tplURI, LanguageID: "rawgo-html", Version: 1, Text: tplSrc})
	if err := wsIdx.IndexFile(goURI, goSrc); err != nil {
		return nil, fmt.Errorf("ai/wave8: wsIdx.IndexFile(goURI): %w", err)
	}
	if err := wsIdx.IndexFile(tplURI, tplSrc); err != nil {
		return nil, fmt.Errorf("ai/wave8: wsIdx.IndexFile(tplURI): %w", err)
	}

	semTokens := lsp.EncodeSemanticTokensFull(tplDoc, wsIdx)
	decodedTokens := lsp.DecodeSemanticTokens(semTokens.Data, lsp.DefaultSemanticTokensLegend())
	if len(decodedTokens) == 0 {
		return nil, fmt.Errorf("ai/wave8: expected non-empty SemanticTokensFull on .rawgo.html template")
	}

	renameEdit, err := lsp.ComputeCrossLayerRename(
		tplDoc,
		lsp.Position{Line: 1, Character: 22},
		"orders.detail",
		wsIdx,
		ds,
	)
	if err != nil || renameEdit == nil || len(renameEdit.Changes) < 2 {
		return nil, fmt.Errorf("ai/wave8: ComputeCrossLayerRename failed: edit=%+v err=%v", renameEdit, err)
	}

	diags, err := lsp.NewBladeProvider().Analyze(ctx, lsp.AnalysisContext{
		Document: tplDoc,
		Index:    wsIdx,
		Store:    ds,
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave8: BladeProvider.Analyze: %w", err)
	}
	actions := lsp.ComputeDiagnosticCodeActions(tplDoc, diags, wsIdx)
	if len(actions) == 0 {
		return nil, fmt.Errorf("ai/wave8: expected Levenshtein quick-fix CodeAction for typo route 'orders.shwo', diags=%+v", diags)
	}

	return &HopfSpectralCDCLGrobnerReport{
		GentzenVersion:                   gentzen.Version,
		CDCLVersion:                      cdcl.Version,
		GrobnerVersion:                   grobner.Version,
		LSPVersion:                       lsp.Version,
		HopfEtaInvariant:                 hopfRep.HopfInvariant,
		TrivialBundleHopfInvariant:       hopfRep.TrivialS2xS1HopfInvariant,
		JoinS1S1Betti:                    hopfRep.JoinS1S1Betti,
		HopfFiberTransportShift:          trRep.WindingShift,
		JamesSplittingVerified:           jamesRep.AllSuspensionSplittingsOK,
		HopfSerreTotalBetti:              hopfSerre.TotalCohomologyBetti,
		HopfSerreStabilizedPage:          hopfSerre.StabilizedPage,
		TrivialSerreTotalBetti:           trivSerre.TotalCohomologyBetti,
		TrivialSerreStabilizedPage:       trivSerre.StabilizedPage,
		S3SeparatedFromS2xS1:             s3Separated,
		CDCLSatModelVerified:             satRes.CertificateVerified,
		CDCLPHP43UnsatProven:             !unsatRes.Satisfiable,
		CDCLDRATProofSteps:               len(parsedDRAT),
		CDCLDRATCertificateVerified:      dratOK,
		GrobnerF4BasisSize:               len(f4Res.ReducedBasis),
		GrobnerQuotientDimension:         quotRep.VectorSpaceDimension,
		GrobnerCommutingMatricesVerified: quotRep.CommutingVerified,
		GrobnerRadicalMemberVerified:     radRep.InRadical && !radRep.InIdealDirectly,
		GrobnerRadicalExponent:           radRep.RadicalExponent,
		LSPRopeUTF16RoundTripVerified:    true,
		LSPSemanticTokenCount:            len(decodedTokens),
		LSPCrossLayerRenameFilesEdited:   len(renameEdit.Changes),
		LSPQuickFixActionsGenerated:      len(actions),
		AllCertified:                     true,
	}, nil
}

// ============================================================================
// Freudenthal Suspension, Cup-Product Ring, Knuth-Bendix & Incremental LALR(1)
// ============================================================================

// FreudenthalKnuthBendixLR1Report summarizes Freudenthal suspension, equational completion, and incremental LR(1) verification.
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

// VerifyFreudenthalCupRingKnuthBendixAndLR1 runs the formal homotopy, equational completion, and incremental LR(1) suite.
func VerifyFreudenthalCupRingKnuthBendixAndLR1(ctx context.Context) (*FreudenthalKnuthBendixLR1Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	freudEq, err := gentzen.FreudenthalSuspensionEquiv(gentzen.FreudenthalSpec{
		SphereDimN:   3,
		QueryDegreeK: 4,
		SampleDegree: 3,
	})
	if err != nil || !freudEq.IsIsomorphismInStableRange || !freudEq.DegreePreservationVerified {
		return nil, fmt.Errorf("ai/wave9: FreudenthalSuspensionEquiv failed: rep=%+v err=%v", freudEq, err)
	}
	suiteRep, err := gentzen.VerifyFreudenthalAndCupRingSuite()
	if err != nil || !suiteRep.AllChecksPassed {
		return nil, fmt.Errorf("ai/wave9: VerifyFreudenthalAndCupRingSuite failed: rep=%+v err=%v", suiteRep, err)
	}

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

// ============================================================================
// Poincaré Duality, Postnikov Towers, Whitehead Equivalence & Angluin L*
// ============================================================================

// PoincarePostnikovAngluinReport summarizes Poincaré duality, Postnikov towers, Whitehead equivalence, and Angluin active learning.
type PoincarePostnikovAngluinReport struct {
	GentzenVersion                      string `json:"gentzen_version"`
	AngluinVersion                      string `json:"angluin_version"`
	TorusOrientableZ                    bool   `json:"torus_orientable_z"`
	TorusIntegralPoincareDualityOK      bool   `json:"torus_integral_poincare_duality_ok"`
	TorusMiddleIntersectionDetAbs       int    `json:"torus_middle_intersection_det_abs"`
	CP2KuehnelIntegralPoincareDualityOK bool   `json:"cp2_kuehnel_integral_poincare_duality_ok"`
	KleinOrientableZ                    bool   `json:"klein_orientable_z"`
	KleinIntegralPoincareDualityOK      bool   `json:"klein_integral_poincare_duality_ok"`
	KleinMod2PoincareDualityOK          bool   `json:"klein_mod2_poincare_duality_ok"`
	PostnikovS2NonTrivialKInvariant     bool   `json:"postnikov_s2_non_trivial_k_invariant"`
	PostnikovS2SeparatedFromEMProduct   bool   `json:"postnikov_s2_separated_from_em_product"`
	WhiteheadDeg1IntegralEquivalence    bool   `json:"whitehead_deg1_integral_equivalence"`
	WhiteheadDeg2RationalOnlyVerified   bool   `json:"whitehead_deg2_rational_only_verified"`
	AngluinTreeMinimalStates            int    `json:"angluin_tree_minimal_states"`
	AngluinTreeMembershipQueries        int    `json:"angluin_tree_membership_queries"`
	AngluinTableMembershipQueries       int    `json:"angluin_table_membership_queries"`
	AngluinRivestSchapireSavingsOK      bool   `json:"angluin_rivest_schapire_savings_ok"`
	MealyTCPLearnedStates               int    `json:"mealy_tcp_learned_states"`
	MealyTCPCanonicalIsomorphicOK       bool   `json:"mealy_tcp_canonical_isomorphic_ok"`
	AllCertified                        bool   `json:"all_certified"`
}

// VerifyPoincareDualityPostnikovWhiteheadAndAngluin executes the Poincaré duality, Postnikov, Whitehead, and Angluin active-learning suite.
func VerifyPoincareDualityPostnikovWhiteheadAndAngluin(ctx context.Context) (*PoincarePostnikovAngluinReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	t2Spec, err := gentzen.BuildTorusSimplicialDiagonalSpec()
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: BuildTorusSimplicialDiagonalSpec: %w", err)
	}
	pdT2, err := gentzen.CertifyPoincareDuality(t2Spec)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: CertifyPoincareDuality(T^2): %w", err)
	}

	cp2Spec, err := gentzen.BuildCP2KuehnelSimplicialDiagonalSpec()
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: BuildCP2KuehnelSimplicialDiagonalSpec: %w", err)
	}
	pdCP2, err := gentzen.CertifyPoincareDuality(cp2Spec)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: CertifyPoincareDuality(CP^2): %w", err)
	}

	kleinSpec, err := gentzen.BuildKleinBottleSimplicialDiagonalSpec()
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: BuildKleinBottleSimplicialDiagonalSpec: %w", err)
	}
	pdKlein, err := gentzen.CertifyPoincareDuality(kleinSpec)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: CertifyPoincareDuality(Klein): %w", err)
	}

	p4S2, err := gentzen.ConstructPostnikovTower(gentzen.NewSphere2PostnikovSpec(4))
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: ConstructPostnikovTower(S^2): %w", err)
	}
	splitProd, err := gentzen.ConstructPostnikovTower(gentzen.NewSplitKZ2xKZ3PostnikovSpec())
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: ConstructPostnikovTower(split): %w", err)
	}
	postnikovSeparated := p4S2.HasNonTrivialKInvariant && p4S2.NonSplitFromEMProduct &&
		p4S2.AllFiberSequencesExact && !splitProd.HasNonTrivialKInvariant &&
		!slices.Equal(p4S2.Stages[2].RationalBettiThroughNPlus1, splitProd.Stages[2].RationalBettiThroughNPlus1)

	whDeg1, err := gentzen.VerifyWhiteheadEquivalence(gentzen.NewSphereCellularMapSpec(2, 1))
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: VerifyWhiteheadEquivalence(deg=1): %w", err)
	}
	whDeg2, err := gentzen.VerifyWhiteheadEquivalence(gentzen.NewSphereCellularMapSpec(2, 2))
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: VerifyWhiteheadEquivalence(deg=2): %w", err)
	}
	whiteheadDeg2RationalOnly := !whDeg2.IsIntegralHomotopyEquivalence && whDeg2.IsRationalOnlyEquivalence && whDeg2.ConeLESConsistencyVerified

	mod6Req := angluin.LearnRequest{
		NumStates:       6,
		StartState:      0,
		AcceptingStates: []int{5},
		Alphabet:        []string{"a", "b"},
		Transitions: []angluin.DFATransition{
			{From: 0, Symbol: "a", To: 1}, {From: 0, Symbol: "b", To: 0},
			{From: 1, Symbol: "a", To: 2}, {From: 1, Symbol: "b", To: 1},
			{From: 2, Symbol: "a", To: 3}, {From: 2, Symbol: "b", To: 2},
			{From: 3, Symbol: "a", To: 4}, {From: 3, Symbol: "b", To: 3},
			{From: 4, Symbol: "a", To: 5}, {From: 4, Symbol: "b", To: 4},
			{From: 5, Symbol: "a", To: 0}, {From: 5, Symbol: "b", To: 5},
		},
	}
	targetMod6 := &angluin.DFA{
		NumStates:       mod6Req.NumStates,
		StartState:      mod6Req.StartState,
		AcceptingStates: mod6Req.AcceptingStates,
		Alphabet:        mod6Req.Alphabet,
		Transitions:     mod6Req.Transitions,
	}
	makeLongOracle := func() (*angluin.ExactDFAOracle, error) {
		orc, oErr := angluin.NewExactDFAOracle(mod6Req)
		if oErr != nil {
			return nil, oErr
		}
		orc.CustomCounterexampleFn = func(hyp *angluin.DFA, shortest []string) []string {
			prefix := make([]string, 180)
			for i := range prefix {
				prefix[i] = "b"
			}
			cand := append(prefix, shortest...)
			tAns, _ := targetMod6.Accepts(cand)
			hAns, _ := hyp.Accepts(cand)
			if tAns != hAns {
				return cand
			}
			return shortest
		}
		return orc, nil
	}

	tableOracle, err := makeLongOracle()
	if err != nil {
		return nil, err
	}
	tableRes, err := angluin.LearnDFATableWithOracle(tableOracle)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: LearnDFATableWithOracle: %w", err)
	}

	treeOracle, err := makeLongOracle()
	if err != nil {
		return nil, err
	}
	treeRes, err := angluin.LearnDFADiscriminationTree(treeOracle)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: LearnDFADiscriminationTree: %w", err)
	}
	rsSavingsOK := treeRes.MinimalCanonicalVerified && treeRes.LearnedDFA.NumStates == 6 &&
		treeRes.MembershipQueriesCount*3 < tableRes.MembershipQueriesCount

	tcpTarget := &angluin.MealyMachine{
		NumStates:     4,
		StartState:    0,
		InputAlphabet: []string{"SYN", "ACK", "DATA", "FIN", "RST"},
		Transitions: []angluin.MealyTransition{
			{From: 0, Input: "SYN", To: 1, Output: "SYN+ACK"},
			{From: 0, Input: "ACK", To: 0, Output: "RST"},
			{From: 0, Input: "DATA", To: 0, Output: "RST"},
			{From: 0, Input: "FIN", To: 0, Output: "RST"},
			{From: 0, Input: "RST", To: 0, Output: "NONE"},
			{From: 1, Input: "SYN", To: 1, Output: "SYN+ACK"},
			{From: 1, Input: "ACK", To: 2, Output: "ESTABLISHED_OK"},
			{From: 1, Input: "DATA", To: 1, Output: "IGNORE"},
			{From: 1, Input: "FIN", To: 0, Output: "FIN+ACK"},
			{From: 1, Input: "RST", To: 0, Output: "CLOSED_RST"},
			{From: 2, Input: "SYN", To: 0, Output: "RST"},
			{From: 2, Input: "ACK", To: 2, Output: "NOP"},
			{From: 2, Input: "DATA", To: 2, Output: "DATA_ACK"},
			{From: 2, Input: "FIN", To: 3, Output: "ACK_FIN"},
			{From: 2, Input: "RST", To: 0, Output: "CLOSED_RST"},
			{From: 3, Input: "SYN", To: 0, Output: "RST"},
			{From: 3, Input: "ACK", To: 0, Output: "CLOSED_OK"},
			{From: 3, Input: "DATA", To: 3, Output: "REJECT"},
			{From: 3, Input: "FIN", To: 3, Output: "ACK_FIN"},
			{From: 3, Input: "RST", To: 0, Output: "CLOSED_RST"},
		},
	}
	mealyOracle, err := angluin.NewExactMealyOracle(tcpTarget)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: NewExactMealyOracle: %w", err)
	}
	mealyRes, err := angluin.LearnMealyMachine(mealyOracle)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: LearnMealyMachine: %w", err)
	}
	isoTCP, err := mealyRes.LearnedMachine.IsIsomorphicTo(tcpTarget)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: IsIsomorphicTo: %w", err)
	}
	mealyOK := mealyRes.MinimalCanonicalVerified && mealyRes.LearnedMachine.NumStates == 4 && isoTCP

	cp2OK := pdCP2.OrientableZ && pdCP2.IntegralPoincareDualityHolds && pdCP2.MiddleIntersectionDetAbs == 1
	allOK := pdT2.OrientableZ &&
		pdT2.IntegralPoincareDualityHolds &&
		pdT2.MiddleIntersectionDetAbs == 1 &&
		cp2OK &&
		!pdKlein.OrientableZ &&
		!pdKlein.IntegralPoincareDualityHolds &&
		pdKlein.Mod2PoincareDualityHolds &&
		postnikovSeparated &&
		whDeg1.IsIntegralHomotopyEquivalence &&
		whiteheadDeg2RationalOnly &&
		rsSavingsOK &&
		mealyOK

	return &PoincarePostnikovAngluinReport{
		GentzenVersion:                      gentzen.Version,
		AngluinVersion:                      angluin.Version,
		TorusOrientableZ:                    pdT2.OrientableZ,
		TorusIntegralPoincareDualityOK:      pdT2.IntegralPoincareDualityHolds,
		TorusMiddleIntersectionDetAbs:       pdT2.MiddleIntersectionDetAbs,
		CP2KuehnelIntegralPoincareDualityOK: cp2OK,
		KleinOrientableZ:                    pdKlein.OrientableZ,
		KleinIntegralPoincareDualityOK:      pdKlein.IntegralPoincareDualityHolds,
		KleinMod2PoincareDualityOK:          pdKlein.Mod2PoincareDualityHolds,
		PostnikovS2NonTrivialKInvariant:     p4S2.HasNonTrivialKInvariant,
		PostnikovS2SeparatedFromEMProduct:   postnikovSeparated,
		WhiteheadDeg1IntegralEquivalence:    whDeg1.IsIntegralHomotopyEquivalence,
		WhiteheadDeg2RationalOnlyVerified:   whiteheadDeg2RationalOnly,
		AngluinTreeMinimalStates:            treeRes.LearnedDFA.NumStates,
		AngluinTreeMembershipQueries:        treeRes.MembershipQueriesCount,
		AngluinTableMembershipQueries:       tableRes.MembershipQueriesCount,
		AngluinRivestSchapireSavingsOK:      rsSavingsOK,
		MealyTCPLearnedStates:               mealyRes.LearnedMachine.NumStates,
		MealyTCPCanonicalIsomorphicOK:       mealyOK,
		AllCertified:                        allOK,
	}, nil
}
