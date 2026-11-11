package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildHopcroftKarpDMReport(t *testing.T) {
	rep, err := BuildHopcroftKarpDMReport()
	if err != nil {
		t.Fatalf("BuildHopcroftKarpDMReport failed: %v", err)
	}
	if rep.FlagshipNumber != 127 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected flagship 127 with 7 primitives, got #%d (%d)", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if rep.SparseDAEBlockTriangular.Cardinality != 8 || len(rep.SparseDAEBlockTriangular.DulmageMendelsohn.FineSquareBlocks) != 3 {
		t.Fatalf("expected 8x8 full structural rank with 3 fine Hall blocks, got rank=%d blocks=%d",
			rep.SparseDAEBlockTriangular.Cardinality, len(rep.SparseDAEBlockTriangular.DulmageMendelsohn.FineSquareBlocks))
	}
	if !rep.SparseDAEBlockTriangular.ValidDisjointMatchingVerified ||
		!rep.SparseDAEBlockTriangular.KonigStrongDualityVerified ||
		!rep.SparseDAEBlockTriangular.DMBlockUpperTriangularVerified {
		t.Fatalf("expected all DAE matching/Konig/BTF verifiers true")
	}
	if rep.HallDeficiencySystem.HallDeficiency <= 0 || !rep.HallDeficiencySystem.HallDeficiencyCertificateVerified {
		t.Fatalf("expected positive Hall deficiency witness on overconstrained benchmark")
	}
	if !rep.MatchingCompanionMatch {
		t.Fatalf("expected matching.DecomposeDulmageMendelsohnAndHall parity")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("expected Undo/Redo history active")
	}
	if !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.VectorFieldSVG, "<svg") ||
		!strings.Contains(rep.SplitPaneHTML, `role="separator"`) || !strings.Contains(rep.TreeInspectorHTML, `role="tree"`) {
		t.Fatalf("expected Exobase v1.0 & Thermosphere v0.9 SVG/ARIA widgets")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG A11y pass and sha256 CSP hash, got passed=%v hash=%q", rep.A11yAudit.Passed, rep.ImportMapCSPHash)
	}
}

func TestHopcroftKarpDMHTTPServer(t *testing.T) {
	h, err := NewHopcroftKarpDMRouter()
	if err != nil {
		t.Fatalf("NewHopcroftKarpDMRouter failed: %v", err)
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

	apiResp, err := http.Get(srv.URL + "/api/hopcroftkarp-dm")
	if err != nil {
		t.Fatalf("GET /api/hopcroftkarp-dm failed: %v", err)
	}
	defer apiResp.Body.Close()
	var decoded HopcroftKarpDMReport
	if err := json.NewDecoder(apiResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode JSON failed: %v", err)
	}
	if decoded.FlagshipNumber != 127 || !decoded.MatchingCompanionMatch {
		t.Fatalf("unexpected decoded payload: #%d match=%v", decoded.FlagshipNumber, decoded.MatchingCompanionMatch)
	}
}
