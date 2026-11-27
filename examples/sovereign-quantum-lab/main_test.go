package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/nexosjs"
)

func TestSovereignQuantumLabGroverCASODETDAAndOptimalTransport(t *testing.T) {
	lab, err := NewQuantumDiscoveryLab()
	if err != nil {
		t.Fatalf("NewQuantumDiscoveryLab failed: %v", err)
	}

	srv := httptest.NewServer(lab.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/quantum-lab/status")
	if err != nil {
		t.Fatalf("GET /api/quantum-lab/status failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var rep QuantumLabReport
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}

	if rep.GroverTargetState != 23 || rep.GroverProbability < 0.99 {
		t.Fatalf("expected Grover |23> with P >= 0.99, got state=%d P=%.4f", rep.GroverTargetState, rep.GroverProbability)
	}
	if !rep.ViolatesLocalRealism || math.Abs(rep.CHSHCorrelatorS-2.0*math.Sqrt2) > 1e-6 {
		t.Fatalf("expected CHSH S=2*sqrt(2) violating local realism, got %+v", rep)
	}
	if math.Abs(rep.SymbolicDerivAtZero-2.0) > 1e-9 || rep.GroebnerBasisCount != 2 || !rep.GroebnerEliminationValid {
		t.Fatalf("unexpected CAS / Gröbner report: %+v", rep)
	}
	if rep.EGraphOptimalExpr != "(<< x 1)" || rep.EGraphOptimalCost != 4.0 {
		t.Fatalf("expected E-Graph optimal '(<< x 1)' cost 4.0, got %q (%.1f)", rep.EGraphOptimalExpr, rep.EGraphOptimalCost)
	}
	if rep.SymplecticMaxEnergyDrift > 1e-3 {
		t.Fatalf("expected symplectic energy drift < 1e-3, got %.6f", rep.SymplecticMaxEnergyDrift)
	}
	if rep.TDACircleBetti0 != 1 || rep.TDACircleBetti1 != 1 || rep.TDAMaxH1Lifetime < 1.0 {
		t.Fatalf("expected TDA Betti [1, 1] and H1 > 1.0, got [%d, %d] (%.4f)", rep.TDACircleBetti0, rep.TDACircleBetti1, rep.TDAMaxH1Lifetime)
	}
	if math.Abs(rep.SinkhornTransportCost-4.0) > 0.02 || rep.WassersteinBarycenterMid < 0.45 {
		t.Fatalf("unexpected Optimal Transport metrics: W1=%.4f BaryMid=%.4f", rep.SinkhornTransportCost, rep.WassersteinBarycenterMid)
	}

	// Verify NexosJS v0.2.0 SSR & Partial Sub-Layout Navigation
	ssrResp, err := http.Get(srv.URL + "/labs/Q-01/quantum-circuits")
	if err != nil {
		t.Fatalf("GET /labs/Q-01/quantum-circuits failed: %v", err)
	}
	defer ssrResp.Body.Close()
	if ssrResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on SSR route, got %d", ssrResp.StatusCode)
	}

	gen := lab.nexosSrv.Recovery().Current()
	diffReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/labs/Q-01/topological-phase", nil)
	diffReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	diffReq.Header.Set(nexosjs.HeaderNexosFromPath, "/labs/Q-01/quantum-circuits")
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
	if layoutDiff["pivotLayoutId"] != "lab-shell" {
		t.Fatalf("expected pivotLayoutId=lab-shell, got %+v", layoutDiff)
	}
}
