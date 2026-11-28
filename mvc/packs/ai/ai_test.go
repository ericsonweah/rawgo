package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	rawai "github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/belief"
	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/smt"
)

// cegarRepairProvider simulates an AI model inside RunToolLoop that initially proposes
// an out-of-policy capital execution (amount_minor=85000 without dual_officer signoff),
// inspects the returned Farkas + Kripke KD counterexample in StepFunctionResult,
// and deductively repairs its arguments on Turn 2!
type cegarRepairProvider struct {
	turns atomic.Int32
}

func (p *cegarRepairProvider) Name() string { return "cegar-repair" }

func (p *cegarRepairProvider) Generate(_ context.Context, req *rawai.Request) (*rawai.Response, error) {
	turn := p.turns.Add(1)
	if turn == 1 {
		// Turn 1: propose violating tool call: amount_minor=85000 (85000 + exposure 30000 = 115000 > 100000 cap!)
		// and approval="none" (violating KD oblige_prereq approval:dual_officer)
		return &rawai.Response{
			Provider: p.Name(),
			Model:    "cegar-v1",
			ToolCalls: []rawai.ToolCall{
				{
					ID:        "call_1",
					Name:      "treasury.allocate",
					Arguments: json.RawMessage(`{"amount_minor":85000,"lots":17,"approval":"none"}`),
				},
			},
			Usage: rawai.Usage{InputTokens: 40, OutputTokens: 20, TotalTokens: 60},
		}, nil
	}

	if turn == 2 {
		// Verify Turn 1 tool output contained both FarkasCertificate and DeonticConflict!
		var sawCEGAR bool
		for _, st := range req.Steps {
			if st.Type == rawai.StepFunctionResult && st.FunctionResult != nil && st.FunctionResult.IsError {
				txt := string(st.FunctionResult.Content)
				if strings.Contains(txt, "PROOF_GUARD_REJECTED_CEGAR") &&
					strings.Contains(txt, "Farkas/Motzkin contradiction") &&
					strings.Contains(txt, "approval:dual_officer") {
					sawCEGAR = true
				}
			}
		}
		if !sawCEGAR {
			return &rawai.Response{Provider: p.Name(), Text: "MISSING_CEGAR_FEEDBACK"}, nil
		}
		// Deductive repair: reduce amount_minor to 70000 (70000 + 30000 <= 100000, 70000 == 5000 * 14 lots) + dual_officer!
		return &rawai.Response{
			Provider: p.Name(),
			Model:    "cegar-v1",
			ToolCalls: []rawai.ToolCall{
				{
					ID:        "call_2",
					Name:      "treasury.allocate",
					Arguments: json.RawMessage(`{"amount_minor":70000,"lots":14,"approval":"dual_officer"}`),
				},
			},
			Usage: rawai.Usage{InputTokens: 80, OutputTokens: 25, TotalTokens: 105},
		}, nil
	}

	return &rawai.Response{
		Provider: p.Name(),
		Model:    "cegar-v1",
		Text:     "ALLOCATION_VERIFIED_AND_EXECUTED",
		Usage:    rawai.Usage{InputTokens: 90, OutputTokens: 15, TotalTokens: 105},
	}, nil
}

func (p *cegarRepairProvider) Stream(_ context.Context, _ *rawai.Request) (rawai.Stream, error) {
	return nil, rawai.ErrInvalidRequest
}

func (p *cegarRepairProvider) Embed(_ context.Context, _ *rawai.EmbedRequest) (*rawai.EmbedResponse, error) {
	return &rawai.EmbedResponse{Provider: p.Name()}, nil
}

func TestProofGuardedMCPAndCEGARToolRepairLoop(t *testing.T) {
	policy := ProofGuardPolicy{
		Name:           "treasury_risk_and_deontic_guard",
		StaticNumerics: map[string]string{"exposure_minor": "30000"},
		SMTConstraints: []smt.LinearConstraint{
			{
				ID: "exposure_cap",
				Terms: []smt.LinearTerm{
					{Var: "amount_minor", Coeff: "1"},
					{Var: "exposure_minor", Coeff: "1"},
				},
				Op:  "<=",
				RHS: "100000",
			},
			{
				ID: "lot_multiple",
				Terms: []smt.LinearTerm{
					{Var: "amount_minor", Coeff: "1"},
					{Var: "lots", Coeff: "-5000"},
				},
				Op:  "==",
				RHS: "0",
			},
			{
				ID:    "positive_lots",
				Terms: []smt.LinearTerm{{Var: "lots", Coeff: "1"}},
				Op:    ">=",
				RHS:   "1",
			},
		},
		IntegerVars: []string{"amount_minor", "lots", "exposure_minor"},
		DeonticRules: []kripke.DeonticNormRule{
			{
				ID:             "oblige_dual_officer",
				Kind:           "oblige_prereq",
				ConditionAtoms: []string{"action:treasury.allocate"},
				TargetAtom:     "approval:dual_officer",
			},
			{
				ID:             "forbid_sanctioned_desk",
				Kind:           "forbid",
				ConditionAtoms: []string{"action:treasury.allocate"},
				TargetAtom:     "desk:sanctioned",
			},
		},
	}

	var executedCalls atomic.Int32
	prov := &cegarRepairProvider{}
	cli, err := rawai.NewClient(rawai.ClientConfig{
		DefaultProvider: prov.Name(),
		Providers:       []rawai.Provider{prov},
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	reg := rawai.NewToolRegistry()
	RegisterProofGuardedAITool(reg, rawai.ToolSpec{
		Name:        "treasury.allocate",
		Description: "Allocates capital minor units in exact 5000-unit lots under exposure and deontic dual-officer guards",
	}, policy, func(_ context.Context, args map[string]any, verdict ProofGuardVerdict) (any, error) {
		executedCalls.Add(1)
		return map[string]any{
			"status":          "EXECUTED",
			"smt_witness":     verdict.SMTRatWitness,
			"deontic_axiom_d": verdict.DeonticAxiomD,
			"args":            args,
		}, nil
	})

	resp, err := rawai.RunToolLoop(context.Background(), cli, &rawai.Request{
		Prompt: "Allocate maximum compliant treasury capital",
	}, reg, rawai.ToolLoopOptions{MaxTurns: 5})
	if err != nil {
		t.Fatalf("RunToolLoop CEGAR: %v", err)
	}
	if resp.Text != "ALLOCATION_VERIFIED_AND_EXECUTED" {
		t.Fatalf("expected CEGAR repair to succeed on Turn 2, got text=%q", resp.Text)
	}
	// Crucial safety invariant: Turn 1 MUST NOT have touched the side-effecting handler!
	if executedCalls.Load() != 1 {
		t.Fatalf("expected side-effecting handler to run strictly 1 time (Turn 2 only), ran %d times", executedCalls.Load())
	}

	// Also verify MCP middleware blocks sanctioned desk calls fail-closed
	mcpCalled := false
	wrappedMCP := ProofGuardedMCPMiddleware("treasury.allocate", policy, func(_ context.Context, _ *mcp.CallContext, _ map[string]any) (*mcp.CallToolResult, error) {
		mcpCalled = true
		return mcp.NewTextResult("ok"), nil
	})
	mcpRes, err := wrappedMCP(context.Background(), nil, map[string]any{
		"amount_minor": 50000,
		"lots":         10,
		"approval":     "dual_officer",
		"desk":         "sanctioned",
	})
	if err != nil {
		t.Fatalf("wrappedMCP: %v", err)
	}
	if !mcpRes.IsError || mcpCalled {
		t.Fatalf("expected MCP middleware to block sanctioned desk fail-closed, got %+v", mcpRes)
	}

	// Verify core.App Attach with updated Primitives()
	cfg := config.New()
	cfg.Set("APP_SECRET", "test-secret-0123456789abcdef")
	cApp, err := core.New(core.Options{Config: cfg, DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = cApp.Shutdown(context.Background()) }()
	pk := New()
	if err := pk.Attach(cApp); err != nil {
		t.Fatalf("pk.Attach(cApp): %v", err)
	}
	if len(pk.Primitives()) != 35 {
		t.Fatalf("expected 35 primitives in ai pack, got %d", len(pk.Primitives()))
	}
}

func TestVerifyCubicalAndCategoricalPipeline(t *testing.T) {
	rep, err := VerifyCubicalAndCategoricalPipeline(CubicalCategoricalRequest{WireLabel: "Qubit", TestInputNat: 7})
	if err != nil {
		t.Fatalf("VerifyCubicalAndCategoricalPipeline: %v", err)
	}
	if !rep.AllVerified || !rep.ProofCertificate.Verified || !rep.ProofCertificate.SignaturePreserved || rep.OptimizedDiagramCost >= rep.OriginalDiagramCost {
		t.Fatalf("expected all cubical + categorical pipeline invariants verified, got %+v", rep)
	}
}

func TestVerifyUnivalenceAndJustificationPipeline(t *testing.T) {
	rep, err := VerifyUnivalenceAndJustificationPipeline(UnivalenceJustificationRequest{ModusPonensSteps: 6})
	if err != nil {
		t.Fatalf("VerifyUnivalenceAndJustificationPipeline: %v", err)
	}
	if !rep.AllVerified || !rep.UnivalenceSuite.AllChecksPassed || !rep.JustificationSuite.AllChecksPassed || rep.UnivalenceSuite.WindingLoop3 != 3 {
		t.Fatalf("expected all univalence + justification LP invariants verified, got %+v", rep)
	}
}

func TestVerifyConstructivePolicyWitnessMLTTAndHeytingGalois(t *testing.T) {
	okRep, err := VerifyConstructivePolicyWitness(18, 13)
	if err != nil {
		t.Fatalf("VerifyConstructivePolicyWitness(18, 13): %v", err)
	}
	if !okRep.Allowed || okRep.ConstructiveSlackWitness != 5 || okRep.MLTTJudgment == nil || !okRep.MLTTJudgment.Valid {
		t.Fatalf("expected constructive MLTT Sigma witness slack=5, got %+v", okRep)
	}
	if !okRep.MLTTBenchmark.GirardUniverseSelfTypeBlocked ||
		!okRep.MLTTBenchmark.NPlusZeroInductiveProofVerified ||
		!okRep.MLTTBenchmark.ConstructiveAxiomOfChoiceVerified {
		t.Fatalf("expected full MLTT benchmark verification, got %+v", okRep.MLTTBenchmark)
	}
	if !okRep.HeytingIntuitionisticNonLEM || !okRep.HeytingGlivenkoVerified || !okRep.HeytingBrouwerTripleNegOK || !okRep.GaloisAbstractInterpSound {
		t.Fatalf("expected Heyting + Galois soundness flags true, got %+v", okRep)
	}

	rejectRep, err := VerifyConstructivePolicyWitness(12, 19)
	if err != nil {
		t.Fatalf("VerifyConstructivePolicyWitness(12, 19): %v", err)
	}
	if rejectRep.Allowed || rejectRep.RejectionReason == "" {
		t.Fatalf("expected out-of-budget spend 19 > 12 to fail MLTT kernel conversion check, got %+v", rejectRep)
	}
}

func TestSynthesizeConflictAwareAGMRAGWithRung3Counterfactual(t *testing.T) {
	docs := []EpistemicRAGDocument{
		{
			ID:           "doc_reg_2026",
			Source:       "policy/margin_2026.md",
			Text:         "Effective 2026: initial margin haircut is 15% (haircut_15 and not haircut_5).",
			Entrenchment: 0.95,
			Assertion:    belief.PAnd(belief.PAtom("haircut_15"), belief.PNot(belief.PAtom("haircut_5"))),
		},
		{
			ID:           "doc_legacy_2021",
			Source:       "archive/margin_2021.md",
			Text:         "Legacy 2021 memo: initial margin haircut is 5% (haircut_5 and not haircut_15).",
			Entrenchment: 0.30,
			Assertion:    belief.PAnd(belief.PAtom("haircut_5"), belief.PNot(belief.PAtom("haircut_15"))),
		},
		{
			ID:           "doc_intraday_rule",
			Source:       "policy/intraday.md",
			Text:         "If stress_regime holds, intraday margin call is mandatory.",
			Entrenchment: 0.88,
			Assertion:    belief.PImplies(belief.PAtom("stress_regime"), belief.PAtom("intraday_call")),
		},
	}

	scm, err := causal.NewStructuralCausalModel(
		[]causal.StructuralEquation{
			{Variable: "haircut_bps", Func: func(_, u map[string]float64) float64 { return u["u_regime"] }},
			{Variable: "liquidation_loss", Parents: []string{"haircut_bps"}, Func: func(pa, u map[string]float64) float64 {
				return mathMax0(u["u_shock"] - pa["haircut_bps"])
			}},
		},
		[]causal.ExogenousWorld{
			{ID: "mild", Prob: 0.7, U: map[string]float64{"u_regime": 500, "u_shock": 800}},
			{ID: "severe", Prob: 0.3, U: map[string]float64{"u_regime": 500, "u_shock": 1800}},
		},
	)
	if err != nil {
		t.Fatalf("NewStructuralCausalModel: %v", err)
	}

	liveObs := belief.PAtom("stress_regime")
	cfReq := &causal.CounterfactualRequest{
		Evidence:     map[string]float64{"haircut_bps": 500, "liquidation_loss": 1300}, // uniquely identifies "severe" shock (1800)!
		Intervention: map[string]float64{"haircut_bps": 1500},                          // under 15% (1500 bps), loss drops from 1300 to 300!
		Target:       "liquidation_loss",
	}

	syn, err := SynthesizeConflictAwareAGMRAG(docs, &liveObs, map[string]belief.PropFormula{
		"enforce_15":    belief.PAtom("haircut_15"),
		"enforce_5":     belief.PAtom("haircut_5"),
		"intraday_call": belief.PAtom("intraday_call"),
	}, scm, cfReq)
	if err != nil {
		t.Fatalf("SynthesizeConflictAwareAGMRAG: %v", err)
	}
	if !syn.AGMReport.Postulates.AllVerified || !syn.AGMReport.Entailments["enforce_15"] || syn.AGMReport.Entailments["enforce_5"] || !syn.AGMReport.Entailments["intraday_call"] {
		t.Fatalf("unexpected AGM RAG synthesis entailments: %+v", syn.AGMReport)
	}
	if len(syn.RetractedChunks) != 1 || syn.RetractedChunks[0].ID != "doc_legacy_2021" {
		t.Fatalf("expected legacy 2021 doc retracted, got %+v", syn.RetractedChunks)
	}
	if syn.Counterfactual == nil || syn.Counterfactual.ExpectedCounterfactual != 300 {
		t.Fatalf("expected Rung 3 counterfactual loss 300 under do(haircut_bps=1500), got %+v", syn.Counterfactual)
	}
}

func mathMax0(x float64) float64 {
	if x < 0 {
		return 0
	}
	return x
}

func TestVerifyCohesiveModalAndDELPipeline(t *testing.T) {
	rep, err := VerifyCohesiveModalAndDELPipeline(CohesiveDELRequest{
		MuddyAgents: 4,
		MuddyCount:  3,
	})
	if err != nil {
		t.Fatalf("VerifyCohesiveModalAndDELPipeline: %v", err)
	}
	if !rep.AllVerified ||
		!rep.CohesiveModalSuite.AllChecksPassed ||
		!rep.CohesiveModalSuite.NonCollapseRefuted ||
		!rep.CohesiveModalSuite.ModalUnivalenceVerified ||
		!rep.CohesiveModalSuite.BoxPathEquivVerified ||
		!rep.DELSuite.AllChecksPassed ||
		!rep.DELSuite.MooreParadox.UnsuccessfulUpdateVerified ||
		!rep.DELSuite.PrivateAnnouncementVerified ||
		!rep.DELSuite.WiretapAnnouncementVerified ||
		!rep.DELSuite.BisimulationVerified ||
		!rep.CustomMuddyChildren.Solved {
		t.Fatalf("unexpected Cohesive Modal + DEL pipeline report: %+v", rep)
	}
}

func TestVerifyRealCohesivePDELAndUFLRAGuard(t *testing.T) {
	rep, err := VerifyRealCohesivePDELAndUFLRAGuard(RealCohesivePDELUFLRARequest{
		ProposedSpendMinor: 3500,
		BudgetCapMinor:     12000,
		DepositMinor:       4200,
	})
	if err != nil {
		t.Fatalf("VerifyRealCohesivePDELAndUFLRAGuard: %v", err)
	}
	if !rep.AllChecksPassed ||
		!rep.RealCohesive.AllChecksPassed ||
		!rep.RealCohesive.AdjunctionShapeFlatVerified ||
		!rep.RealCohesive.AdjunctionFlatSharpCrispVerified ||
		!rep.RealCohesive.ShapeBoolEquivVerified ||
		!rep.RealCohesive.ShapeIntervalContractibleVerified ||
		!rep.ProbabilisticDEL.AllChecksPassed ||
		!rep.UFLRASatVerified ||
		!rep.UFLRAUnsatNelsonOppenVerified ||
		!rep.ArrayUFLRASatVerified ||
		!rep.ArrayUFLRAUnsatVerified {
		t.Fatalf("unexpected RealCohesive + PDEL + UFLRA report: %+v", rep)
	}

	// Verify HTTP route /api/ai/real-cohesive-pdel on core.App
	cfg := config.New()
	cfg.Set("APP_SECRET", "test-secret-0123456789abcdef")
	cApp, err := core.New(core.Options{Config: cfg, DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = cApp.Shutdown(context.Background()) }()
	if err := cApp.Use(New()); err != nil {
		t.Fatalf("cApp.Use(ai.New()): %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ai/real-cohesive-pdel", bytes.NewReader([]byte(`{"proposed_spend_minor":2000,"budget_cap_minor":8000}`)))
	req.Header.Set("Content-Type", "application/json")
	requesttest.AddCSRF(t, cApp.CSRF, req)
	cApp.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/real-cohesive-pdel status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var httpRep RealCohesivePDELUFLRAReport
	if err := json.Unmarshal(rec.Body.Bytes(), &httpRep); err != nil {
		t.Fatalf("decode HTTP response: %v", err)
	}
	if !httpRep.AllChecksPassed || !httpRep.UFLRAUnsatNelsonOppenVerified || !httpRep.ArrayUFLRAUnsatVerified {
		t.Fatalf("HTTP response checks incomplete: %+v", httpRep)
	}
}
