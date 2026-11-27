package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAhoGovernanceReport(t *testing.T) {
	rep, err := BuildAhoGovernanceReport()
	if err != nil {
		t.Fatalf("BuildAhoGovernanceReport failed: %v", err)
	}
	if rep.PrimitivesCount != 8 {
		t.Fatalf("expected 8 primitives, got %d", rep.PrimitivesCount)
	}
	// Verify Aho-Corasick overlapping match enumeration ("AKIA" + "AKIAIOSFODNN7EXAMPLE", "PRIVATE KEY" + "RSA PRIVATE KEY", "ssn:999-00-1234" = 5 matches)
	// and longest-leftmost non-overlapping redaction (3 segments)
	if rep.AhoDLPScan.TotalMatches != 5 || rep.AhoDLPScan.RedactedSegments != 3 {
		t.Fatalf("expected 5 overlapping matches and 3 redacted segments, got %+v", rep.AhoDLPScan)
	}
	if strings.Contains(rep.AhoDLPScan.RedactedText, "AKIA") || strings.Contains(rep.AhoDLPScan.RedactedText, "PRIVATE KEY") {
		t.Fatalf("expected secrets to be redacted, got %q", rep.AhoDLPScan.RedactedText)
	}
	// Verify security signature bridge
	if !rep.SecuritySignatureScan.Blocked || rep.SecuritySignatureScan.TotalHits != 2 {
		t.Fatalf("expected security signature scan to block 2 hits, got %+v", rep.SecuritySignatureScan)
	}
	// Verify Ganter Next-Closure FCA Concept Lattice & RBAC Role Mining
	if len(rep.FCAConceptLattice.Concepts) < 4 || len(rep.MinedRBACRoles) != len(rep.FCAConceptLattice.Concepts) {
		t.Fatalf("unexpected FCA concept lattice or mined RBAC roles: lattice=%d roles=%d",
			len(rep.FCAConceptLattice.Concepts), len(rep.MinedRBACRoles))
	}
	// Verify Provenance Semiring N[X] How-polynomial and counterfactual survival
	authFact, ok := rep.ProvenanceEval.Facts["authorized(alice,kms:Decrypt)"]
	if !ok || len(authFact.WhyWitnesses) != 2 {
		t.Fatalf("expected 2 minimal Why-witness sets for authorized(alice,kms:Decrypt), got %+v", authFact)
	}
	if _, survives := rep.CounterfactualRevoke.SurvivingFacts["authorized(alice,kms:Decrypt)"]; !survives {
		t.Fatalf("expected authorized(alice,kms:Decrypt) to survive single-role revocation")
	}
	if !rep.AccessDecisionExplain.Granted || !rep.AccessDecisionExplain.SurvivesAfterRevoke {
		t.Fatalf("expected access decision explanation to confirm survival, got %+v", rep.AccessDecisionExplain)
	}
	// Verify Horizon v0.6 Virtualized Viewport & Zenith v0.4 A11y
	if rep.VirtualViewportSlice.TotalRows != 50000 || rep.PaletteCommandCount != 2 || !rep.A11yAudit.Passed {
		t.Fatalf("expected passed A11y audit and virtual viewport, got %+v", rep.A11yAudit)
	}
}

func TestAhoGovernanceHTTPServer(t *testing.T) {
	srv := NewServer()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/aho-governance/report", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/aho-governance/report, got %d", w.Code)
	}
	var rep AhoGovernanceReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal report failed: %v", err)
	}
	if rep.Status != "VERIFIED_AHO_CORASICK_FCA_AND_PROVENANCE_SEMIRING_OK" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Flagship #50") {
		t.Fatalf("expected HTML dashboard on /, got code=%d", w.Code)
	}
}
