package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOrganExchangePipeline(t *testing.T) {
	rep, err := RunOrganExchangeAudit()
	if err != nil {
		t.Fatalf("RunOrganExchangeAudit failed: %v", err)
	}
	if !rep.BlossomKPDMatching.IsPerfect || rep.BlossomKPDMatching.Cardinality != 4 {
		t.Fatalf("expected Edmonds Blossom perfect matching of 4 pairs (8 vertices), got card=%d perfect=%v",
			rep.BlossomKPDMatching.Cardinality, rep.BlossomKPDMatching.IsPerfect)
	}
	if rep.BipartiteAltruistic.Cardinality != 4 || rep.BipartiteAltruistic.KonigCoverSize != 4 {
		t.Fatalf("expected Hopcroft-Karp cardinality == Konig cover size == 4, got card=%d cover=%d",
			rep.BipartiteAltruistic.Cardinality, rep.BipartiteAltruistic.KonigCoverSize)
	}
	if !rep.SurgicalTeamRedundancy.FullRedundancy || rep.SurgicalTeamRedundancy.TotalPairs != 3 {
		t.Fatalf("expected 3 surgical transport redundancy pairs, got %+v", rep.SurgicalTeamRedundancy)
	}
	if !rep.ConflictFreeORChains.IsIndependent || rep.ConflictFreeORChains.TotalWeight < 80.0 {
		t.Fatalf("expected conflict-free OR chains with QALY weight >= 80, got %.1f", rep.ConflictFreeORChains.TotalWeight)
	}
	if !rep.CenterShapleyCredits.ShapleyInCore {
		t.Fatalf("expected Shapley credits to lie in the Bondareva-Shapley core")
	}
	if rep.HLACrossmatchLineage != "abo_o_neg_tok*hla_xm_neg_tok*unos_irb_tok" {
		t.Fatalf("unexpected HLA crossmatch provenance polynomial: %s", rep.HLACrossmatchLineage)
	}
}

func TestOrganExchangeHTTP(t *testing.T) {
	r := BuildRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/organ-exchange/audit", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from JSON endpoint, got %d", w.Code)
	}
	var rep OrganExchangeAuditReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "BLOSSOM_PERFECT_KPD_MATCH_AND_KONIG_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from HTML dashboard, got %d", wHTML.Code)
	}
	body := wHTML.Body.String()
	if !strings.Contains(body, "Sovereign Kidney Paired Donation") || !strings.Contains(body, "UNOS-KPD-NATIONAL-WAVE-2026-Q4") {
		t.Fatalf("HTML dashboard missing expected content")
	}
}
