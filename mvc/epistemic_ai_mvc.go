package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	"github.com/ericsonweah/rawgo/primitives/belief"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/smt"
)

// EpistemicAIManager coordinates CEGAR Proof-Guarded MCP/AI tool verification (SMT QF_LRA/QF_LIA
// Farkas certificates + Kripke KD deontic norms), intuitionistic Martin-Lof Dependent Type Theory
// (MLTT) + Heyting/Galois constructive policy witnesses, and AGM conflict-aware RAG synthesis in RawGo MVC.
type EpistemicAIManager struct {
	guardEvaluations   atomic.Uint64
	guardBlocks        atomic.Uint64
	agmSyntheses       atomic.Uint64
	constructiveChecks atomic.Uint64
	cubicalChecks      atomic.Uint64
	univalenceChecks   atomic.Uint64
	cohesiveDELChecks  atomic.Uint64
}

// ProofGuardEvaluateRequest wraps a tool name, formal policy, and proposed argument map.
type ProofGuardEvaluateRequest struct {
	ToolName string                  `json:"tool_name"`
	Policy   aipack.ProofGuardPolicy `json:"policy"`
	Args     map[string]any          `json:"args"`
}

func (m *EpistemicAIManager) EvaluateProofGuard(toolName string, policy aipack.ProofGuardPolicy, args map[string]any) (aipack.ProofGuardVerdict, error) {
	v, err := aipack.EvaluateProofGuard(toolName, policy, args)
	if err == nil {
		m.guardEvaluations.Add(1)
		if !v.Allowed {
			m.guardBlocks.Add(1)
		}
	}
	return v, err
}

func (m *EpistemicAIManager) SynthesizeAGMRAG(docs []aipack.EpistemicRAGDocument, liveObs *belief.PropFormula, queries map[string]belief.PropFormula) (aipack.AGMRAGSynthesisResult, error) {
	res, err := aipack.SynthesizeConflictAwareAGMRAG(docs, liveObs, queries, nil, nil)
	if err == nil {
		m.agmSyntheses.Add(1)
	}
	return res, err
}

func (m *EpistemicAIManager) VerifyConstructivePolicyWitness(budgetCap, proposedSpend int) (aipack.ConstructivePolicyWitnessReport, error) {
	rep, err := aipack.VerifyConstructivePolicyWitness(budgetCap, proposedSpend)
	if err == nil {
		m.constructiveChecks.Add(1)
	}
	return rep, err
}

func (m *EpistemicAIManager) VerifyCubicalAndCategoricalPipeline(req aipack.CubicalCategoricalRequest) (aipack.CubicalCategoricalReport, error) {
	rep, err := aipack.VerifyCubicalAndCategoricalPipeline(req)
	if err == nil {
		m.cubicalChecks.Add(1)
	}
	return rep, err
}

func (m *EpistemicAIManager) VerifyUnivalenceAndJustificationPipeline(req aipack.UnivalenceJustificationRequest) (aipack.UnivalenceJustificationReport, error) {
	rep, err := aipack.VerifyUnivalenceAndJustificationPipeline(req)
	if err == nil {
		m.univalenceChecks.Add(1)
	}
	return rep, err
}

func (m *EpistemicAIManager) VerifyCohesiveModalAndDELPipeline(req aipack.CohesiveDELRequest) (aipack.CohesiveDELReport, error) {
	rep, err := aipack.VerifyCohesiveModalAndDELPipeline(req)
	if err == nil {
		m.cohesiveDELChecks.Add(1)
	}
	return rep, err
}

func (a *App) configureEpistemicAIIntegration() error {
	mgr := &EpistemicAIManager{}
	a.EpistemicAI = mgr

	a.Router.Post("/api/epistemic-ai/proof-guard", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		var req ProofGuardEvaluateRequest
		if err := dec.Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.EvaluateProofGuard(req.ToolName, req.Policy, req.Args)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/epistemic-ai/constructive-witness", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req aipack.ConstructivePolicyWitnessRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.VerifyConstructivePolicyWitness(req.BudgetCap, req.ProposedSpend)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/epistemic-ai/cubical-categorical", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req aipack.CubicalCategoricalRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := mgr.VerifyCubicalAndCategoricalPipeline(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/epistemic-ai/univalence-justification", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req aipack.UnivalenceJustificationRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := mgr.VerifyUnivalenceAndJustificationPipeline(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/epistemic-ai/cohesive-del", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req aipack.CohesiveDELRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := mgr.VerifyCohesiveModalAndDELPipeline(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/epistemic-ai/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		farkasCheck, fErr := smt.SolveLRA(smt.BuildFarkasPortfolioGuardUnsatBenchmark())
		ctdCheck, cErr := kripke.CheckDeonticKD(kripke.BuildChisholmCTDBenchmark())
		palCheck, pErr := kripke.CheckEpistemicS5(kripke.BuildMuddyChildrenPALBenchmark(3, 2))
		mlttCheck, mErr := aipack.VerifyConstructivePolicyWitness(10, 6)
		cubCheck, cubErr := aipack.VerifyCubicalAndCategoricalPipeline(aipack.CubicalCategoricalRequest{})
		univCheck, univErr := aipack.VerifyUnivalenceAndJustificationPipeline(aipack.UnivalenceJustificationRequest{})
		cdelCheck, cdelErr := aipack.VerifyCohesiveModalAndDELPipeline(aipack.CohesiveDELRequest{MuddyAgents: 3, MuddyCount: 2})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":                             "epistemic_ai_cegar_mltt_cubical_univalence_cohesive_del_and_agm_rag",
			"guard_evaluations":                     mgr.guardEvaluations.Load(),
			"guard_blocks":                          mgr.guardBlocks.Load(),
			"agm_syntheses":                         mgr.agmSyntheses.Load(),
			"constructive_witness_checks":           mgr.constructiveChecks.Load(),
			"cubical_categorical_checks":            mgr.cubicalChecks.Load(),
			"univalence_justification_checks":       mgr.univalenceChecks.Load(),
			"cohesive_del_checks":                   mgr.cohesiveDELChecks.Load(),
			"farkas_lra_self_test_ok":               fErr == nil && !farkasCheck.Satisfiable && farkasCheck.CertificateVerified,
			"chisholm_ctd_self_test_ok":             cErr == nil && ctdCheck.AllPropertiesHold && ctdCheck.AxiomDSerialVerified,
			"muddy_s5_pal_self_test_ok":             pErr == nil && palCheck.AllPropertiesHold && palCheck.S5EquivalenceVerified,
			"mltt_heyting_self_test_ok":             mErr == nil && mlttCheck.Allowed && mlttCheck.HeytingIntuitionisticNonLEM && mlttCheck.HeytingGlivenkoVerified && mlttCheck.GaloisAbstractInterpSound,
			"cubical_categorical_self_test_ok":      cubErr == nil && cubCheck.AllVerified,
			"univalence_justification_self_test_ok": univErr == nil && univCheck.AllVerified,
			"cohesive_del_self_test_ok":             cdelErr == nil && cdelCheck.AllVerified,
		})
	}))
	return nil
}
