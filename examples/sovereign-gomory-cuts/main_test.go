package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildGomoryCutsStudioReport(t *testing.T) {
	rep, err := BuildGomoryCutsStudioReport()
	if err != nil {
		t.Fatalf("BuildGomoryCutsStudioReport failed: %v", err)
	}
	if rep.FlagshipNumber != 147 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 147 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.ChvatalGomoryPureILP.SolvedPurelyByRootCuts ||
		!rep.ChvatalGomoryPureILP.LPBoundTightenedVerified ||
		!rep.ChvatalGomoryPureILP.DualSimplexMonotoneBoundVerified ||
		!rep.ChvatalGomoryPureILP.AllCutsValidForOptimumVerified ||
		!rep.ChvatalGomoryPureILP.GlobalIntegerOptimumVerified {
		t.Fatalf("expected Chvatal-Gomory pure root cut & global optimum verifiers true")
	}
	if !rep.FacilityLotSizingMILP.GlobalIntegerOptimumVerified || !rep.SolverCompanionMatch {
		t.Fatalf("expected Facility MILP optimum and solver.SolveGomoryBranchAndCut companion parity")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) ||
		!strings.Contains(rep.ContourSVG, `data-live-chart="contour-isoline"`) ||
		!strings.Contains(rep.TreeGridHTML, `role="treegrid"`) ||
		!strings.Contains(rep.CommandDialogHTML, `command="show-modal"`) {
		t.Fatalf("expected Magnetosphere v1.1 + Exobase v1.0 + Thermosphere v0.9 A11y/CSP/Contour/TreeGrid/Dialog verification")
	}
}

func TestGomoryCutsHTTPServer(t *testing.T) {
	h, err := NewGomoryCutsRouter()
	if err != nil {
		t.Fatalf("NewGomoryCutsRouter failed: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d", resp.StatusCode)
	}

	apiResp, err := http.Get(srv.URL + "/api/gomory-cuts")
	if err != nil {
		t.Fatalf("GET /api/gomory-cuts failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded GomoryCutsStudioReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 147 || !decoded.SolverCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.SolverCompanionMatch)
	}
}
