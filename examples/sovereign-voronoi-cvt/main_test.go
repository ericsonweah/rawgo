package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildVoronoiCVTReport(t *testing.T) {
	rep, err := BuildVoronoiCVTReport()
	if err != nil {
		t.Fatalf("BuildVoronoiCVTReport failed: %v", err)
	}
	if rep.FlagshipNumber != 111 || rep.PrimitivesCount != 7 {
		t.Fatalf("expected FlagshipNumber=111 and PrimitivesCount=7, got %d / %d", rep.FlagshipNumber, rep.PrimitivesCount)
	}
	if !rep.VoronoiLloydSibson.PartitionAreaConservationVerified ||
		!rep.VoronoiLloydSibson.ConvexCellsVerified ||
		!rep.VoronoiLloydSibson.DelaunayDualSymmetryVerified ||
		!rep.VoronoiLloydSibson.CircumcenterEquidistanceVerified ||
		!rep.VoronoiLloydSibson.LloydMonotonicEnergyDescentVerified {
		t.Fatalf("expected all Voronoi & Lloyd CVT certificates true: %+v", rep.VoronoiLloydSibson)
	}
	if rep.VoronoiLloydSibson.Sibson == nil || !rep.VoronoiLloydSibson.Sibson.PartitionOfUnityVerified || !rep.VoronoiLloydSibson.Sibson.SibsonLinearReproductionOK {
		t.Fatalf("expected Sibson C^1 natural-neighbor partition-of-unity & linear reproduction OK: %+v", rep.VoronoiLloydSibson.Sibson)
	}
	if !rep.DelaunayCompanionMatch {
		t.Fatalf("expected Delaunay CVT companion parity match")
	}
	if rep.WavefrontEikonalFMM.TargetArrivalTime <= 0 {
		t.Fatalf("expected positive Eikonal wavefront arrival time: %+v", rep.WavefrontEikonalFMM)
	}
	if !rep.SpectralHelmholtz2D.SpectralAccuracyVerified {
		t.Fatalf("expected 2D Chebyshev spectral Helmholtz accuracy verified: %+v", rep.SpectralHelmholtz2D)
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index 1, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+V") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestVoronoiCVTHTTPServer(t *testing.T) {
	h, err := NewVoronoiCVTRouter()
	if err != nil {
		t.Fatalf("NewVoronoiCVTRouter failed: %v", err)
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

	apiRes, err := http.Get(srv.URL + "/api/voronoi-cvt")
	if err != nil {
		t.Fatalf("GET /api/voronoi-cvt failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/voronoi-cvt, got %d", apiRes.StatusCode)
	}
	var decoded VoronoiCVTReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if !decoded.VoronoiLloydSibson.LloydMonotonicEnergyDescentVerified || !decoded.DelaunayCompanionMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
