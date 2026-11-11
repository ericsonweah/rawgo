package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildBiCGSTABKrylovReport(t *testing.T) {
	rep, err := BuildBiCGSTABKrylovReport()
	if err != nil {
		t.Fatalf("BuildBiCGSTABKrylovReport failed: %v", err)
	}
	if rep.FlagshipNumber != 120 || rep.PrimitivesCount != 7 || rep.Milestone != "120_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE" {
		t.Fatalf("expected FlagshipNumber=120, PrimitivesCount=7, and 120 Milestone, got %d / %d / %q", rep.FlagshipNumber, rep.PrimitivesCount, rep.Milestone)
	}
	if !rep.AdvectionILU0BiCGSTAB.ZeroFillSparsityVerified ||
		!rep.AdvectionILU0BiCGSTAB.LocalMROrConjugacyVerified ||
		!rep.AdvectionILU0BiCGSTAB.PreconditionerAccelerationVerified ||
		!rep.AdvectionILU0BiCGSTAB.LinearSystemConvergedVerified {
		t.Fatalf("expected all ILU(0)-BiCGSTAB certificates true: %+v", rep.AdvectionILU0BiCGSTAB)
	}
	if !rep.PoissonIC0PCG.ZeroFillSparsityVerified ||
		!rep.PoissonIC0PCG.LocalMROrConjugacyVerified ||
		!rep.PoissonIC0PCG.PreconditionerAccelerationVerified ||
		!rep.PoissonIC0PCG.LinearSystemConvergedVerified {
		t.Fatalf("expected all IC(0)-PCG certificates true: %+v", rep.PoissonIC0PCG)
	}
	if !rep.SolverCompanionMatch {
		t.Fatalf("expected Solver ILU(0)-BiCGSTAB companion parity match")
	}
	if !rep.HistoryCanUndo || !rep.HistoryCanRedo || rep.HistoryActiveIndex == "" {
		t.Fatalf("expected Exosphere undo/redo active index non-empty, got idx=%q undo=%v redo=%v", rep.HistoryActiveIndex, rep.HistoryCanUndo, rep.HistoryCanRedo)
	}
	if !strings.Contains(rep.ShortcutAttr, "Alt+K") || !strings.Contains(rep.HeatmapSVG, "<svg") || !strings.Contains(rep.SplitPaneHTML, `role="separator"`) {
		t.Fatalf("expected Thermosphere v0.9 ShortcutAttr, HeatmapSVG, and SplitPaneHTML")
	}
	if !rep.A11yAudit.Passed || !strings.Contains(rep.ImportMapCSPHash, "sha256-") {
		t.Fatalf("expected WCAG AA a11y pass and sha256 CSP hash, got a11y=%+v hash=%q", rep.A11yAudit, rep.ImportMapCSPHash)
	}
}

func TestBiCGSTABKrylovHTTPServer(t *testing.T) {
	h, err := NewBiCGSTABKrylovRouter()
	if err != nil {
		t.Fatalf("NewBiCGSTABKrylovRouter failed: %v", err)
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

	apiRes, err := http.Get(srv.URL + "/api/bicgstab-krylov")
	if err != nil {
		t.Fatalf("GET /api/bicgstab-krylov failed: %v", err)
	}
	defer apiRes.Body.Close()
	if apiRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/bicgstab-krylov, got %d", apiRes.StatusCode)
	}
	var decoded BiCGSTABKrylovReport
	if err := json.NewDecoder(apiRes.Body).Decode(&decoded); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if decoded.Milestone != "120_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE" || !decoded.SolverCompanionMatch {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
}
