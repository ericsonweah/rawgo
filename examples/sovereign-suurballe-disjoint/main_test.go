package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildSuurballeDisjointReport(t *testing.T) {
	rep, err := BuildSuurballeDisjointReport()
	if err != nil {
		t.Fatalf("BuildSuurballeDisjointReport failed: %v", err)
	}
	if rep.FlagshipNumber != 119 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=119 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.EdgeDisjointTrap.FoundPair ||
		math.Abs(rep.EdgeDisjointTrap.TotalCost-10.0) > 1e-11 ||
		rep.EdgeDisjointTrap.SharedReversedArcsUncrossed < 1 ||
		!rep.EdgeDisjointTrap.ReducedCostsNonNegativeVerified ||
		!rep.EdgeDisjointTrap.DisjointnessVerified ||
		!rep.EdgeDisjointTrap.PotentialTelescopingVerified ||
		!rep.EdgeDisjointTrap.BeatsOrMatchesGreedyVerified ||
		!rep.EdgeDisjointTrap.MengerOrOptimalityVerified {
		t.Fatalf("expected all Suurballe edge-disjoint trap certificates true: %+v", rep.EdgeDisjointTrap)
	}
	if !rep.VertexDisjointProtection.FoundPair || !rep.VertexDisjointProtection.DisjointnessVerified {
		t.Fatalf("expected vertex-disjoint 1+1 protection pair verified: %+v", rep.VertexDisjointProtection)
	}
	if !rep.GraphCompanionMatch {
		t.Fatalf("expected Graph Suurballe companion parity match")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index non-empty, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+S") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestSuurballeDisjointHTTPServer(t *testing.T) {
	h, err := NewSuurballeDisjointRouter()
	if err != nil {
		t.Fatalf("NewSuurballeDisjointRouter failed: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /, got %d", res.StatusCode)
	}

	apiRes, err := http.Get(srv.URL + "/api/suurballe-disjoint")
	if err != nil {
		t.Fatalf("GET /api/suurballe-disjoint failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/suurballe-disjoint, got %d", apiRes.StatusCode)
	}
	var decoded SuurballeDisjointReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.EdgeDisjointTrap.DisjointnessVerified || !decoded.GraphCompanionMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
