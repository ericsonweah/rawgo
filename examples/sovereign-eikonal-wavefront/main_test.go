package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildEikonalWavefrontReport(t *testing.T) {
	rep, err := BuildEikonalWavefrontReport()
	if err != nil {
		t.Fatalf("BuildEikonalWavefrontReport error: %v", err)
	}
	if rep.Platform != "sovereign-eikonal-wavefront" {
		t.Fatalf("unexpected platform: %s", rep.Platform)
	}
	if rep.PrimitivesCount != 7 {
		t.Fatalf("expected 7 primitives, got %d", rep.PrimitivesCount)
	}

	// 1. Stratified Crustal Fast Marching Eikonal (Snell's Law faster refracted travel time < direct upper-crust distance sqrt(15^2 + 2^2) = 15.1327)
	if !rep.StratifiedCrustEikonalFMM.CausalityMonotonicityVerified || !rep.StratifiedCrustEikonalFMM.UpwindEikonalResidualVerified || !rep.StratifiedCrustEikonalFMM.GeodesicMonotoneDescentVerified {
		t.Fatalf("expected all Fast Marching Eikonal viscosity invariants verified, got %+v", rep.StratifiedCrustEikonalFMM)
	}
	directSlowTime := math.Hypot(15.0, 2.0) // ~15.1327 if staying strictly in F=1.0 upper crust
	if rep.StratifiedCrustEikonalFMM.TargetArrivalTime >= directSlowTime {
		t.Fatalf("expected Snell head-wave refraction through faster basement (T=%.4f < %.4f)", rep.StratifiedCrustEikonalFMM.TargetArrivalTime, directSlowTime)
	}

	// 2. Spatial Eikonal Bridge, 2D FDTD Wave & Delaunay Receiver Mesh
	if !rep.HomogeneousSpatialEikonal.CausalityMonotonicityVerified || !rep.HomogeneousSpatialEikonal.UpwindEikonalResidualVerified || math.Abs(rep.HomogeneousSpatialEikonal.TargetArrivalTime-12.0*math.Sqrt2) > 1.2 {
		t.Fatalf("expected accurate homogeneous Spatial Eikonal travel time, got %+v", rep.HomogeneousSpatialEikonal)
	}
	if !rep.FullWaveformSeismicFDTD.CFLStable || !rep.SeismometerArrayDelaunay.EmptyCircleVerified {
		t.Fatalf("expected CFL-stable 2D FDTD wave propagation and empty-circumcircle Delaunay mesh")
	}

	// 3. Exosphere v0.8 & Stratosphere v0.7
	if rep.HistoryActiveViscosityModel != "SNELL_HEADWAVE_GEODESIC" || !rep.HistoryCanUndo || !rep.HistoryCanRedo {
		t.Fatalf("unexpected LiveHistory state: model=%s undo=%v redo=%v", rep.HistoryActiveViscosityModel, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "eikonal-isochrone-wavefront-canvas") {
		t.Fatalf("missing view transition attr: %s", rep.ViewTransitionAttr)
	}
	if !strings.Contains(rep.IntersectAttr, "march_next_seismic_isochrone_band") {
		t.Fatalf("missing intersect attr: %s", rep.IntersectAttr)
	}
	if rep.DataGridView.TotalAll != 4 || !strings.Contains(rep.SparklineSVG, "<svg") {
		t.Fatalf("expected 4 datagrid rows and valid SVG sparkline")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.CSPImportMapHash, "sha256-") {
		t.Fatalf("expected passed A11y audit and sha256 CSP hash")
	}
}

func TestEikonalWavefrontHTTPServer(t *testing.T) {
	srv := NewServer()

	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	srv.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), "sovereign-eikonal-wavefront") {
		t.Fatalf("healthz failed: code=%d body=%s", recHealth.Code, recHealth.Body.String())
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/eikonal-wavefront/audit", nil)
	recAudit := httptest.NewRecorder()
	srv.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit endpoint failed: code=%d", recAudit.Code)
	}
	var rep EikonalWavefrontReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON audit report: %v", err)
	}
	if rep.Status != "EIKONAL_FMM_UPWIND_GODUNOV_SPATIAL_WAVEEQ_DELAUNAY_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	recIndex := httptest.NewRecorder()
	srv.ServeHTTP(recIndex, reqIndex)
	if recIndex.Code != http.StatusOK || !strings.Contains(recIndex.Body.String(), "<svg") {
		t.Fatalf("index HTML failed: code=%d", recIndex.Code)
	}
}
