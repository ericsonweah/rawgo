package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompilerVerificationAuditAndHTTP(t *testing.T) {
	eng := NewCompilerVerificationEngine()
	rep, err := eng.RunAudit(context.Background())
	if err != nil {
		t.Fatalf("RunAudit: %v", err)
	}
	if rep.MILPOptimalRegisterSpill <= 0 || len(rep.CSPRegisterColoring) != 3 {
		t.Fatalf("unexpected MILP/CSP register allocation: %+v", rep)
	}
	if !rep.AbstractDivisionSafe || !rep.DBMZoneConsistent {
		t.Fatalf("expected abstract interpretation safety and DBM zone consistency: %+v", rep)
	}
	if rep.EGraphOptimizedExpr != "x" || rep.EGraphOptimizedCost != 1 {
		t.Fatalf("expected E-Graph algebraic simplification to 'x' (cost 1), got %s (cost %d)", rep.EGraphOptimizedExpr, rep.EGraphOptimizedCost)
	}
	if !rep.SessionTypesAreDual {
		t.Fatalf("expected session types to be dual: %+v", rep)
	}
	if !rep.VASSBoundedAndDeadlockFree || rep.VASSPlaceInvariants == 0 {
		t.Fatalf("expected VASS boundedness and deadlock freedom: %+v", rep)
	}
	if rep.WASMCompiledResult != 64 || !rep.WASISandboxEscapeBlocked || rep.WASISandboxArtifactReadback != "QED:WASM+WASI+VASS+EGRAPH-VERIFIED" {
		t.Fatalf("unexpected WASM/WASI sandbox result: %+v", rep)
	}

	h := eng.NewHTTPHandler()

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	h.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "Sovereign Formal Verification") {
		t.Fatalf("unexpected dashboard response: %d", recDash.Code)
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/compiler/audit", nil)
	recAudit := httptest.NewRecorder()
	h.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit status: %d", recAudit.Code)
	}
	var decoded CompilerVerificationAuditReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if decoded.ToolchainID != eng.ToolchainID {
		t.Fatalf("toolchain id mismatch: %s", decoded.ToolchainID)
	}
}
