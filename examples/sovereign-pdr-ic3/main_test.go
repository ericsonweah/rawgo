package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildPDRIC3Report(t *testing.T) {
	rep, err := BuildPDRIC3Report()
	if err != nil {
		t.Fatalf("BuildPDRIC3Report failed: %v", err)
	}
	if rep.FlagshipNumber != 131 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 131 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.SafePipelinedArbiter.Safe || rep.SafePipelinedArbiter.PropertyAloneInductive ||
		!rep.SafePipelinedArbiter.InitiationVerified || !rep.SafePipelinedArbiter.ConsecutionVerified ||
		!rep.SafePipelinedArbiter.SafetyEntailmentVerified {
		t.Fatalf("expected non-1-inductive safe pipelined arbiter to be proved with full inductive certificates")
	}
	if rep.BuggyPipelinedArbiter.Safe || !rep.BuggyPipelinedArbiter.CounterexampleVerified || len(rep.BuggyPipelinedArbiter.Counterexample) < 4 {
		t.Fatalf("expected buggy pipelined arbiter falsified with multi-cycle verified trace")
	}
	if !rep.BDDCompanionMatch || rep.MutexInvariantCDCL.Satisfiable {
		t.Fatalf("expected ROBDD IC3 parity and UNSAT CDCL mutex guard")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.VectorFieldSVG, "<svg") {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 A11y/CSP/SVG verification")
	}
}

func TestPDRIC3HTTPServer(t *testing.T) {
	h, err := NewPDRIC3Router()
	if err != nil {
		t.Fatalf("NewPDRIC3Router failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/pdr-ic3")
	if err != nil {
		t.Fatalf("GET /api/pdr-ic3 failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded PDRIC3Report
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 131 || !decoded.BDDCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.BDDCompanionMatch)
	}
}
