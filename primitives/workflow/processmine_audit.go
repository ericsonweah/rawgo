package workflow

import (
	"math"
)

// WorkflowAuditTrace represents a recorded execution history of workflow step transitions.
type WorkflowAuditTrace struct {
	RunID string   `json:"run_id"`
	Steps []string `json:"steps"`
}

// WorkflowConformanceAuditResult summarizes Token-Replay conformance against an expected DAG.
type WorkflowConformanceAuditResult struct {
	ConsumedTokens  int      `json:"consumed_tokens"`
	ProducedTokens  int      `json:"produced_tokens"`
	MissingTokens   int      `json:"missing_tokens"`
	RemainingTokens int      `json:"remaining_tokens"`
	Fitness         float64  `json:"fitness"`
	NonConforming   []string `json:"non_conforming"`
}

// AuditWorkflowConformanceTokenReplay checks recorded workflow execution traces against
// required predecessor edges (expectedCauses[step] = list of required prior steps) using
// Van der Aalst token-replay accounting natively inside primitives/workflow.
func AuditWorkflowConformanceTokenReplay(expectedCauses map[string][]string, startStep, endStep string, traces []WorkflowAuditTrace) WorkflowConformanceAuditResult {
	var pTotal, cTotal, mTotal, rTotal int
	var nonConforming []string

	for _, tr := range traces {
		tokens := make(map[string]int)
		tokens["__start__"] = 1
		pCase := 1
		cCase := 0
		mCase := 0

		for _, step := range tr.Steps {
			if step == startStep {
				cCase++
				if tokens["__start__"] > 0 {
					tokens["__start__"]--
				} else {
					mCase++
				}
			}
			for _, reqPred := range expectedCauses[step] {
				placeKey := reqPred + "->" + step
				cCase++
				if tokens[placeKey] > 0 {
					tokens[placeKey]--
				} else {
					mCase++
				}
			}
			// Produce tokens for all steps that depend on step
			for succ, preds := range expectedCauses {
				for _, p := range preds {
					if p == step {
						tokens[step+"->"+succ]++
						pCase++
					}
				}
			}
			if step == endStep {
				tokens["__end__"]++
				pCase++
			}
		}

		cCase++
		if tokens["__end__"] > 0 {
			tokens["__end__"]--
		} else {
			mCase++
		}

		rCase := 0
		for _, v := range tokens {
			if v > 0 {
				rCase += v
			}
		}
		if mCase > 0 || rCase > 0 {
			nonConforming = append(nonConforming, tr.RunID)
		}
		pTotal += pCase
		cTotal += cCase
		mTotal += mCase
		rTotal += rCase
	}

	fitness := 1.0
	if cTotal > 0 && pTotal > 0 {
		fitness = 0.5*math.Max(0, 1.0-float64(mTotal)/float64(cTotal)) + 0.5*math.Max(0, 1.0-float64(rTotal)/float64(pTotal))
	}
	return WorkflowConformanceAuditResult{
		ConsumedTokens:  cTotal,
		ProducedTokens:  pTotal,
		MissingTokens:   mTotal,
		RemainingTokens: rTotal,
		Fitness:         fitness,
		NonConforming:   nonConforming,
	}
}
