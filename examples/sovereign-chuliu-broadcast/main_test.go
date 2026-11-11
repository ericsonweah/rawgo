package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildChuLiuBroadcastReport(t *testing.T) {
	rep, err := BuildChuLiuBroadcastReport()
	if err != nil {
		t.Fatalf("BuildChuLiuBroadcastReport failed: %v", err)
	}
	if rep.Platform != "sovereign-chuliu-broadcast" || rep.FlagshipNumber != 123 || rep.PrimitivesCount != 7 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.ChuLiuArborescence.SpanningArborescenceVerified ||
		!rep.ChuLiuArborescence.FulkersonDualFeasibilityVerified ||
		!rep.ChuLiuArborescence.FulkersonStrongDualityVerified ||
		!rep.ChuLiuArborescence.BruteForceGlobalOptimumVerified {
		t.Fatalf("Chu-Liu arborescence verification failed: %+v", rep.ChuLiuArborescence)
	}
	if !rep.GraphCompanionMatch {
		t.Fatalf("expected graph.ComputeChuLiuEdmondsArborescence exact match")
	}
	if !rep.JohnsonAPSP.BellmanOptimalityVerified || !rep.JohnsonAPSP.FloydWarshallMatchVerified {
		t.Fatalf("Johnson APSP verification failed: %+v", rep.JohnsonAPSP)
	}
	if !rep.DinicBackboneMaxFlow.MaxFlowMinCutStrongDualityVerified {
		t.Fatalf("Dinic blocking max-flow failed: %+v", rep.DinicBackboneMaxFlow)
	}
	if !strings.Contains(rep.VectorFieldSVG, `data-live-chart="vector-field"`) ||
		!strings.Contains(rep.TreeInspectorHTML, `role="tree"`) ||
		!strings.Contains(rep.PresenceBarHTML, `aria-live="polite"`) {
		t.Fatalf("expected Exobase v1.0 vector field, tree inspector, and presence bar")
	}
	if !rep.A11yAudit.Passed || rep.A11yAudit.Score != 100 || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit and CSP hash, got %+v", rep.A11yAudit)
	}
}

func TestChuLiuBroadcastHTTPServer(t *testing.T) {
	srv := NewServer()

	recH := httptest.NewRecorder()
	srv.ServeHTTP(recH, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recH.Code != http.StatusOK || !strings.Contains(recH.Body.String(), `"flagship":123`) {
		t.Fatalf("healthz failed: %d %s", recH.Code, recH.Body.String())
	}

	recD := httptest.NewRecorder()
	srv.ServeHTTP(recD, httptest.NewRequest(http.MethodGet, "/", nil))
	if recD.Code != http.StatusOK || !strings.Contains(recD.Body.String(), `<!DOCTYPE html>`) || !strings.Contains(recD.Body.String(), `role="tree"`) {
		t.Fatalf("dashboard failed: %d %s", recD.Code, recD.Body.String())
	}

	recA := httptest.NewRecorder()
	srv.ServeHTTP(recA, httptest.NewRequest(http.MethodGet, "/api/chuliu/audit", nil))
	if recA.Code != http.StatusOK {
		t.Fatalf("audit failed: %d", recA.Code)
	}
	var payload ChuLiuBroadcastReport
	if err := json.Unmarshal(recA.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	if payload.Status != "CHULIU_FULKERSON_JOHNSON_DINIC_EXOBASE_V10_VERIFIED" {
		t.Fatalf("unexpected status: %s", payload.Status)
	}
}
