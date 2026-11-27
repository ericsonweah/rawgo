package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/nexosjs"
)

func TestSovereignQuantFundSDEMechanismGameTheoryCausalAndPGM(t *testing.T) {
	qf, err := NewQuantFundPlatform()
	if err != nil {
		t.Fatalf("NewQuantFundPlatform failed: %v", err)
	}

	srv := httptest.NewServer(qf.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/quant-fund/status")
	if err != nil {
		t.Fatalf("GET /api/quant-fund/status failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var rep QuantFundReport
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}

	if rep.PutCallParityError > 1e-10 || math.Abs(rep.OUMeanReversion-5.0) > 0.05 {
		t.Fatalf("unexpected SDE/Black-Scholes metrics: %+v", rep)
	}
	if rep.VCGSocialWelfare != 130.0 || rep.VCGClarkeRevenue != 90.0 || rep.GaleShapleyBlocks != 0 {
		t.Fatalf("unexpected VCG / Gale-Shapley metrics: %+v", rep)
	}
	if rep.MyersonWinnerID != "inst-tier1" || rep.MyersonPayment != 70.0 {
		t.Fatalf("expected Myerson winner inst-tier1 paying 70.0, got %s (%.1f)", rep.MyersonWinnerID, rep.MyersonPayment)
	}
	if rep.RegretExploitability > 0.03 || rep.BimatrixNashCount != 3 {
		t.Fatalf("unexpected GameTheory metrics: exploit=%.4f nashCount=%d", rep.RegretExploitability, rep.BimatrixNashCount)
	}
	if !rep.SimpsonsReversal || math.Abs(rep.CausalBackdoorATE-0.20) > 1e-9 {
		t.Fatalf("expected Simpson's reversal with CausalBackdoorATE=0.20, got %+v", rep)
	}
	if rep.HungarianDeskCost != 275.0 || math.Abs(rep.SimplexPortfolioW0-0.8) > 1e-4 || rep.NSGA2Hypervolume2D < 11.5 {
		t.Fatalf("unexpected Opt / NSGA-II metrics: %+v", rep)
	}
	if len(rep.HMMViterbiRegimes) != 5 || rep.HMMViterbiRegimes[0] != 0 || rep.HMMViterbiRegimes[4] != 1 {
		t.Fatalf("unexpected HMM Viterbi regimes: %v", rep.HMMViterbiRegimes)
	}

	// Verify NexosJS v0.2.0 SSR & Partial Sub-Layout Navigation
	ssrResp, err := http.Get(srv.URL + "/funds/CITADEL-01/derivatives-sde")
	if err != nil {
		t.Fatalf("GET /funds/CITADEL-01/derivatives-sde failed: %v", err)
	}
	defer ssrResp.Body.Close()
	if ssrResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on SSR route, got %d", ssrResp.StatusCode)
	}

	gen := qf.nexosSrv.Recovery().Current()
	diffReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/funds/CITADEL-01/causal-alpha", nil)
	diffReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	diffReq.Header.Set(nexosjs.HeaderNexosFromPath, "/funds/CITADEL-01/derivatives-sde")
	diffReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	diffReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	diffReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	diffResp, err := http.DefaultClient.Do(diffReq)
	if err != nil {
		t.Fatalf("partial navigation failed: %v", err)
	}
	defer diffResp.Body.Close()
	if diffResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on partial navigation, got %d", diffResp.StatusCode)
	}
	var navPayload map[string]any
	if err := json.NewDecoder(diffResp.Body).Decode(&navPayload); err != nil {
		t.Fatalf("decode navPayload: %v", err)
	}
	layoutDiff, _ := navPayload["layoutDiff"].(map[string]any)
	if layoutDiff["pivotLayoutId"] != "fund-shell" {
		t.Fatalf("expected pivotLayoutId=fund-shell, got %+v", layoutDiff)
	}
}
