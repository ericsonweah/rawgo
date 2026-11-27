package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGrobnerKinematicsReport(t *testing.T) {
	rep, err := BuildGrobnerKinematicsReport()
	if err != nil {
		t.Fatalf("BuildGrobnerKinematicsReport failed: %v", err)
	}
	if rep.PrimitivesCount != 6 {
		t.Fatalf("expected 6 primitives, got %d", rep.PrimitivesCount)
	}
	// Verify Buchberger Reduced Gröbner Basis and ideal membership x^2 - y^4 in <x^2+y-1, x-y^2>
	if !rep.LexEliminationBasis.InIdeal || len(rep.LexEliminationBasis.ReducedBasis) != 2 {
		t.Fatalf("expected lex reduced basis of size 2 and InIdeal=true, got %+v", rep.LexEliminationBasis)
	}
	if len(rep.GRevLexBasis.ReducedBasis) < 3 || !rep.CASIdealMembership.InIdeal {
		t.Fatalf("expected grevlex basis and CAS ideal membership, got grevlex=%+v cas=%+v", rep.GRevLexBasis, rep.CASIdealMembership)
	}
	if !rep.KinematicChordalGraph.IsChordal || rep.KinematicChordalGraph.ChromaticNumberChi != 3 {
		t.Fatalf("expected chordal kinematic graph with chi=3, got %+v", rep.KinematicChordalGraph)
	}
	// Verify Exosphere v0.8 LiveHistory Undo/Redo, ViewTransitionAttrs, and IntersectAttrs
	if rep.ActivePoseLabel != "pose-pick-1" || !rep.CanUndoPose || !rep.CanRedoPose {
		t.Fatalf("expected active pose pose-pick-1 with CanUndo=true and CanRedo=true, got label=%s undo=%v redo=%v",
			rep.ActivePoseLabel, rep.CanUndoPose, rep.CanRedoPose)
	}
	if !strings.Contains(rep.ViewTransitionAttr, "view-transition-name:kinematic-end-effector-card") || !strings.Contains(rep.IntersectAttr, "data-live-intersect=") {
		t.Fatalf("expected Exosphere v0.8 ViewTransition and Intersect attributes, got vt=%q int=%q", rep.ViewTransitionAttr, rep.IntersectAttr)
	}
	if !rep.A11yAudit.Passed {
		t.Fatalf("expected passed A11y audit: %+v", rep.A11yAudit)
	}
}

func TestGrobnerKinematicsHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/api/grobner-kinematics/audit", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/grobner-kinematics/audit, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep GrobnerKinematicsReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "GROBNER_BUCHBERGER_CAS_CHORDAL_EXOSPHERE_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "<svg") {
		t.Fatalf("expected HTML dashboard with SVG sparkline, got code=%d", recHTML.Code)
	}
}
