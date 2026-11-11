package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLogisticsTwinAuditAndHTTP(t *testing.T) {
	eng := NewLogisticsTwinEngine()
	rep, err := eng.RunAudit()
	if err != nil {
		t.Fatalf("RunAudit: %v", err)
	}
	if rep.VCGSocialWelfare != 180.0 || rep.VCGTotalClarkeRevenue <= 0 || rep.GaleShapleyBlockingPairs != 0 {
		t.Fatalf("unexpected VCG / Gale-Shapley metrics: %+v", rep)
	}
	if !rep.CausalBackdoorValid || math.Abs(rep.CausalBackdoorATE-0.20) > 1e-6 || rep.CausalNaiveDiff >= 0 {
		t.Fatalf("expected Simpson's paradox reversal resolved by Pearl backdoor ATE=+0.20, got %+v", rep)
	}
	if rep.ParetoRank0Routes != 3 || rep.ParetoHypervolume2D <= 0 {
		t.Fatalf("unexpected Pareto frontier metrics: %+v", rep)
	}
	if rep.HungarianOptimalFleetCost != 275.0 || rep.SimulatedCustomersServed != 1500 {
		t.Fatalf("unexpected Hungarian or M/M/c simulation metrics: %+v", rep)
	}
	if rep.BayesianDisruptionPosterior <= 0.30 || len(rep.ViterbiHiddenRegimePath) != 4 {
		t.Fatalf("unexpected Bayesian PGM or HMM Viterbi metrics: %+v", rep)
	}

	h := eng.NewHTTPHandler()

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	h.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "Global Supply-Chain Digital Twin") {
		t.Fatalf("unexpected dashboard response: %d", recDash.Code)
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/logistics/audit", nil)
	recAudit := httptest.NewRecorder()
	h.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit status: %d", recAudit.Code)
	}
	var decoded LogisticsTwinAuditReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if decoded.TwinNetworkID != eng.TwinNetworkID {
		t.Fatalf("twin network id mismatch: %s", decoded.TwinNetworkID)
	}
}
