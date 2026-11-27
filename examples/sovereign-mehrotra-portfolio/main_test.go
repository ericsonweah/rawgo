package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildMehrotraPortfolioReport(t *testing.T) {
	rep, err := BuildMehrotraPortfolioReport()
	if err != nil {
		t.Fatalf("BuildMehrotraPortfolioReport failed: %v", err)
	}
	if rep.Platform != "sovereign-mehrotra-portfolio" || rep.FlagshipNumber != 124 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.MehrotraKleeMintyLP.ComplementarySlacknessVerified || !rep.MehrotraKleeMintyLP.StrongDualityZeroGapVerified {
		t.Fatalf("Mehrotra LP failed: %+v", rep.MehrotraKleeMintyLP)
	}
	if !rep.MehrotraMarkowitzQP.ComplementarySlacknessVerified || !rep.MehrotraMarkowitzQP.StrongDualityZeroGapVerified {
		t.Fatalf("Mehrotra QP failed: %+v", rep.MehrotraMarkowitzQP)
	}
	if !rep.OptIPMCompanionMatch {
		t.Fatalf("expected opt.SolveLinearProgramMehrotraIPM exact match")
	}
	if !rep.RiccatiCARESynthesis.RiccatiResidualVerified || !rep.RiccatiCARESynthesis.ClosedLoopStabilityVerified || !rep.RiccatiCARESynthesis.BellmanCostIdentityVerified {
		t.Fatalf("Riccati CARE verification failed: %+v", rep.RiccatiCARESynthesis)
	}
	if !rep.ArnoldiGMRES.LinearSystemConvergedVerified || !rep.ArnoldiGMRES.KrylovOrthonormalityVerified {
		t.Fatalf("Arnoldi GMRES verification failed: %+v", rep.ArnoldiGMRES)
	}
	if !strings.Contains(rep.VectorFieldSVG, `data-live-chart="vector-field"`) || !strings.Contains(rep.TreeInspectorHTML, `role="tree"`) {
		t.Fatalf("expected Exobase v1.0 vector field and tree inspector")
	}
	if !rep.A11yAudit.Passed || rep.A11yAudit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit, got %+v", rep.A11yAudit)
	}
}

func TestMehrotraPortfolioHTTPServer(t *testing.T) {
	srv := NewServer()

	recH := httptest.NewRecorder()
	srv.ServeHTTP(recH, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recH.Code != http.StatusOK || !strings.Contains(recH.Body.String(), `"flagship":124`) {
		t.Fatalf("healthz failed: %d %s", recH.Code, recH.Body.String())
	}

	recD := httptest.NewRecorder()
	srv.ServeHTTP(recD, httptest.NewRequest(http.MethodGet, "/", nil))
	if recD.Code != http.StatusOK || !strings.Contains(recD.Body.String(), `<!DOCTYPE html>`) {
		t.Fatalf("dashboard failed: %d", recD.Code)
	}

	recA := httptest.NewRecorder()
	srv.ServeHTTP(recA, httptest.NewRequest(http.MethodGet, "/api/mehrotra/audit", nil))
	if recA.Code != http.StatusOK {
		t.Fatalf("audit failed: %d", recA.Code)
	}
	var payload MehrotraPortfolioReport
	if err := json.Unmarshal(recA.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	if payload.Status != "MEHROTRA_OPT_RICCATI_ARNOLDI_EXOBASE_V10_VERIFIED" {
		t.Fatalf("unexpected status: %s", payload.Status)
	}
}
