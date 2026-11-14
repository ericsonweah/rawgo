package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"

	rawai "github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/belief"
	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/smt"
)

// ProofGuardPolicy defines formal SMT linear arithmetic invariants (QF_LRA / QF_LIA) and
// Standard Deontic Logic (KD) norms that must be provably satisfied before a tool executes.
type ProofGuardPolicy struct {
	Name            string                     `json:"name"`
	SMTConstraints  []smt.LinearConstraint     `json:"smt_constraints,omitempty"`
	IntegerVars     []string                   `json:"integer_vars,omitempty"`
	DeonticRules    []kripke.DeonticNormRule   `json:"deontic_rules,omitempty"`
	StaticNumerics  map[string]string          `json:"static_numerics,omitempty"`
	StaticFacts     []string                   `json:"static_facts,omitempty"`
	ActionExtractor func(toolName string, args map[string]any) (extraNumerics map[string]string, contextAtoms []string, actionAtoms []string) `json:"-"`
}

// ProofGuardVerdict records either a verified formal execution clearance or a fail-closed
// CEGAR counterexample (Farkas dual infeasibility proof and/or Kripke KD conflict model).
type ProofGuardVerdict struct {
	ToolName            string                            `json:"tool_name"`
	Allowed             bool                              `json:"allowed"`
	SMTSatisfiable      bool                              `json:"smt_satisfiable"`
	SMTCertVerified     bool                              `json:"smt_cert_verified"`
	SMTRatWitness       map[string]string                 `json:"smt_rat_witness,omitempty"`
	FarkasCertificate   *smt.FarkasCertificate            `json:"farkas_certificate,omitempty"`
	DeonticAllowed      bool                              `json:"deontic_allowed"`
	DeonticAxiomD       bool                              `json:"deontic_axiom_d"`
	DeonticConflict     *kripke.DeonticConflictCertificate `json:"deontic_conflict,omitempty"`
	RepairGuidance      []string                          `json:"repair_guidance,omitempty"`
}

// CEGARDeductiveError wraps a fail-closed ProofGuardVerdict as a structured JSON error so
// rawai.RunToolLoop feeds the exact Farkas / Kripke counterexample back to the model turn.
type CEGARDeductiveError struct {
	Verdict ProofGuardVerdict
}

func (e *CEGARDeductiveError) Error() string {
	raw, err := json.Marshal(map[string]any{
		"status":  "PROOF_GUARD_REJECTED_CEGAR",
		"verdict": e.Verdict,
	})
	if err != nil {
		return "proof guard rejected tool call"
	}
	return string(raw)
}

func formatJSONNumberExact(v any) (string, bool) {
	switch x := v.(type) {
	case json.Number:
		if _, ok := new(big.Rat).SetString(x.String()); ok {
			return x.String(), true
		}
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case float64:
		s := strconv.FormatFloat(x, 'f', -1, 64)
		if _, ok := new(big.Rat).SetString(s); ok {
			return s, true
		}
	case string:
		if _, ok := new(big.Rat).SetString(strings.TrimSpace(x)); ok {
			return strings.TrimSpace(x), true
		}
	}
	return "", false
}

// EvaluateProofGuard checks a proposed tool call against SMT (QF_LRA/QF_LIA) and Kripke (KD) invariants.
func EvaluateProofGuard(toolName string, policy ProofGuardPolicy, args map[string]any) (ProofGuardVerdict, error) {
	numerics := make(map[string]string)
	for k, v := range policy.StaticNumerics {
		numerics[k] = v
	}
	contextAtoms := append([]string(nil), policy.StaticFacts...)
	actionAtoms := []string{"action:" + strings.TrimSpace(toolName)}

	for k, v := range args {
		if ratStr, ok := formatJSONNumberExact(v); ok {
			numerics[k] = ratStr
		} else if b, ok := v.(bool); ok {
			if b {
				contextAtoms = append(contextAtoms, k+":true", k)
			} else {
				contextAtoms = append(contextAtoms, k+":false")
			}
		} else if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			contextAtoms = append(contextAtoms, k+":"+strings.TrimSpace(s))
		}
	}

	if policy.ActionExtractor != nil {
		extraNum, extraCtx, extraAct := policy.ActionExtractor(toolName, args)
		for k, v := range extraNum {
			numerics[k] = v
		}
		contextAtoms = append(contextAtoms, extraCtx...)
		actionAtoms = append(actionAtoms, extraAct...)
	}

	// 1. Evaluate SMT Linear Arithmetic Guard (QF_LRA or QF_LIA)
	smtSat := true
	smtCertOK := true
	var witness map[string]string
	var farkas *smt.FarkasCertificate
	var guidance []string

	if len(policy.SMTConstraints) > 0 {
		referenced := make(map[string]bool)
		for _, c := range policy.SMTConstraints {
			for _, t := range c.Terms {
				referenced[strings.TrimSpace(t.Var)] = true
			}
		}
		allConstraints := append([]smt.LinearConstraint(nil), policy.SMTConstraints...)
		keys := make([]string, 0, len(numerics))
		for k := range numerics {
			if referenced[k] {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			allConstraints = append(allConstraints, smt.LinearConstraint{
				ID:    "arg_" + k,
				Terms: []smt.LinearTerm{{Var: k, Coeff: "1"}},
				Op:    "==",
				RHS:   numerics[k],
			})
		}

		if len(policy.IntegerVars) > 0 {
			liaRes, err := smt.SolveLIA(allConstraints, policy.IntegerVars)
			if err != nil {
				return ProofGuardVerdict{}, err
			}
			smtSat = liaRes.Satisfiable
			smtCertOK = liaRes.CertificateVerified
			witness = liaRes.RatModel
			farkas = liaRes.RootFarkas
			if !smtSat {
				if farkas != nil {
					guidance = append(guidance, farkas.Explanation)
				} else {
					guidance = append(guidance, fmt.Sprintf("QF_LIA integer integrality violated across %v (cuts=%d, branches=%d)", policy.IntegerVars, liaRes.CutsGenerated, liaRes.BranchesExplored))
				}
			}
		} else {
			lraRes, err := smt.SolveLRA(allConstraints)
			if err != nil {
				return ProofGuardVerdict{}, err
			}
			smtSat = lraRes.Satisfiable
			smtCertOK = lraRes.CertificateVerified
			witness = lraRes.RatModel
			farkas = lraRes.Farkas
			if !smtSat && farkas != nil {
				guidance = append(guidance, farkas.Explanation)
			}
		}
	}

	// 2. Evaluate Kripke Standard Deontic Logic (KD) Norm Guard
	deonticOK := true
	axiomD := true
	var deonticCert *kripke.DeonticConflictCertificate
	if len(policy.DeonticRules) > 0 {
		verdict, err := kripke.CheckDeonticActionGuard(policy.DeonticRules, contextAtoms, actionAtoms)
		if err != nil {
			return ProofGuardVerdict{}, err
		}
		deonticOK = verdict.Allowed
		axiomD = verdict.AxiomDSerialVerified
		deonticCert = verdict.ConflictCertificate
		if !deonticOK && deonticCert != nil {
			guidance = append(guidance, deonticCert.Explanation)
		}
	}

	return ProofGuardVerdict{
		ToolName:          toolName,
		Allowed:           smtSat && deonticOK,
		SMTSatisfiable:    smtSat,
		SMTCertVerified:   smtCertOK,
		SMTRatWitness:     witness,
		FarkasCertificate: farkas,
		DeonticAllowed:    deonticOK,
		DeonticAxiomD:     axiomD,
		DeonticConflict:   deonticCert,
		RepairGuidance:    guidance,
	}, nil
}

// ProofGuardedMCPMiddleware wraps an mcp.ToolHandler with fail-closed SMT + Kripke KD verification.
func ProofGuardedMCPMiddleware(toolName string, policy ProofGuardPolicy, next mcp.ToolHandler) mcp.ToolHandler {
	return func(ctx context.Context, cc *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		verdict, err := EvaluateProofGuard(toolName, policy, args)
		if err != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{mcp.TextContent{Text: err.Error()}},
			}, nil
		}
		if !verdict.Allowed {
			raw, _ := json.Marshal(map[string]any{
				"status":  "PROOF_GUARD_REJECTED_CEGAR",
				"verdict": verdict,
			})
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{mcp.TextContent{Text: string(raw)}},
			}, nil
		}
		return next(ctx, cc, args)
	}
}

// RegisterProofGuardedAITool registers a tool in rawai.ToolRegistry guarded by ProofGuardPolicy
// so rawai.RunToolLoop automatically executes Counterexample-Guided Deductive Repair (CEGAR) on violation.
func RegisterProofGuardedAITool(registry *rawai.ToolRegistry, spec rawai.ToolSpec, policy ProofGuardPolicy, handler func(ctx context.Context, args map[string]any, verdict ProofGuardVerdict) (any, error)) {
	registry.Register(spec, func(ctx context.Context, rawArgs json.RawMessage) (any, error) {
		dec := json.NewDecoder(strings.NewReader(string(rawArgs)))
		dec.UseNumber()
		args := make(map[string]any)
		if len(strings.TrimSpace(string(rawArgs))) > 0 {
			if err := dec.Decode(&args); err != nil {
				return nil, err
			}
		}
		verdict, err := EvaluateProofGuard(spec.Name, policy, args)
		if err != nil {
			return nil, err
		}
		if !verdict.Allowed {
			return nil, &CEGARDeductiveError{Verdict: verdict}
		}
		return handler(ctx, args, verdict)
	})
}

// --- Conflict-Aware AGM Epistemic RAG & Causal Grounding ---

// EpistemicRAGDocument pairs a text knowledge chunk with its formal belief assertion and authority score.
type EpistemicRAGDocument struct {
	ID           string             `json:"id"`
	Source       string             `json:"source"`
	Text         string             `json:"text"`
	Entrenchment float64            `json:"entrenchment"` // [0, 1] authority/recency weight
	Embedding    []float32          `json:"embedding,omitempty"`
	Assertion    belief.PropFormula `json:"assertion"`
}

// AGMRAGSynthesisResult reports the conflict-free retrieved chunks, retracted stale chunks,
// AGM 8-postulate certificate, and optional Rung 3 counterfactual summary.
type AGMRAGSynthesisResult struct {
	AcceptedDocuments []EpistemicRAGDocument       `json:"accepted_documents"`
	RetractedChunks   []belief.RetractedBelief     `json:"retracted_chunks,omitempty"`
	AGMReport         belief.AGMRevisionResult     `json:"agm_report"`
	Counterfactual    *causal.CounterfactualResult `json:"counterfactual,omitempty"`
	GroundedContext   string                       `json:"grounded_context"`
}

// SynthesizeConflictAwareAGMRAG consolidates potentially contradictory retrieved documents using
// Grove's AGM epistemic entrenchment spheres, revises by optional live telemetry, and formats
// a provenance-preserving context free of lower-entrenchment contradictions.
func SynthesizeConflictAwareAGMRAG(docs []EpistemicRAGDocument, liveObservation *belief.PropFormula, queries map[string]belief.PropFormula, scm *causal.StructuralCausalModel, cfReq *causal.CounterfactualRequest) (AGMRAGSynthesisResult, error) {
	base := make([]belief.EntrenchedBelief, len(docs))
	docByID := make(map[string]EpistemicRAGDocument, len(docs))
	for i, d := range docs {
		base[i] = belief.EntrenchedBelief{
			ID:           d.ID,
			Source:       d.Source,
			Entrenchment: d.Entrenchment,
			Formula:      d.Assertion,
		}
		docByID[d.ID] = d
	}

	input := belief.PTrue()
	if liveObservation != nil {
		input = *liveObservation
	}

	agmRes, err := belief.ReviseAGM(belief.AGMRevisionRequest{
		Base:             base,
		Operation:        "revise",
		Input:            input,
		QueryEntailments: queries,
	})
	if err != nil {
		return AGMRAGSynthesisResult{}, err
	}

	accepted := make([]EpistemicRAGDocument, 0, len(agmRes.RetainedBeliefIDs))
	var ctxLines []string
	for _, id := range agmRes.RetainedBeliefIDs {
		if d, ok := docByID[id]; ok {
			accepted = append(accepted, d)
			ctxLines = append(ctxLines, fmt.Sprintf("[%s | source=%s | entrenchment=%.2f] %s", d.ID, d.Source, d.Entrenchment, d.Text))
		}
	}

	var cfRes *causal.CounterfactualResult
	if scm != nil && cfReq != nil {
		cf, err := scm.EvaluateCounterfactual(*cfReq)
		if err != nil {
			return AGMRAGSynthesisResult{}, err
		}
		cfRes = cf
		ctxLines = append(ctxLines, fmt.Sprintf("[causal_rung3 | target=%s] E[Y_cf]=%.4f (ICE=%+.4f, P(evidence)=%.4f)",
			cf.Target, cf.ExpectedCounterfactual, cf.IndividualCausalEffect, cf.AbductedEvidenceMass))
	}

	return AGMRAGSynthesisResult{
		AcceptedDocuments: accepted,
		RetractedChunks:   agmRes.RetractedBeliefs,
		AGMReport:         agmRes,
		Counterfactual:    cfRes,
		GroundedContext:   strings.Join(ctxLines, "\n"),
	}, nil
}
