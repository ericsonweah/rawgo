package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGenomicStringologyPipeline(t *testing.T) {
	rep, err := RunGenomicStringologyPipeline()
	if err != nil {
		t.Fatalf("RunGenomicStringologyPipeline failed: %v", err)
	}
	if rep.DistinctSubstringsCount <= 50 {
		t.Fatalf("expected > 50 distinct substrings in isolate sequence, got %d", rep.DistinctSubstringsCount)
	}
	if rep.LongestRepeatedTandemMotif != "ATGCTATAATGCGA" {
		t.Fatalf("expected longest tandem motif ATGCTATAATGCGA, got %q", rep.LongestRepeatedTandemMotif)
	}
	if len(rep.PromoterMotifOccurrences) != 2 {
		t.Fatalf("expected 2 occurrences of TATAAT promoter motif, got %v", rep.PromoterMotifOccurrences)
	}
	if rep.PanGenomicConservedLCS != "_GCTAGCGATCG_" {
		t.Fatalf("expected pan-genomic conserved LCS '_GCTAGCGATCG_', got %q", rep.PanGenomicConservedLCS)
	}
	if rep.EertreeLongestCRISPRHairpin != "CTTAAGGCCATGCGTACCGGAATTC" {
		t.Fatalf("unexpected longest CRISPR palindrome: %q", rep.EertreeLongestCRISPRHairpin)
	}
	if rep.FCACladeConceptCount <= 0 || !rep.EpistaticShapleyInCore {
		t.Fatalf("expected valid FCA clade concepts and Core-stable epistatic Shapley values: %+v", rep)
	}
}

func TestGenomicStringologyHTTP(t *testing.T) {
	r := NewGenomicStringologyRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/genomics/stringology", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var rep GenomicStringologyReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.ReferenceIsolateID != "PAN-GENOME-ISOLATE-2026-X1" {
		t.Fatalf("unexpected isolate ID: %s", rep.ReferenceIsolateID)
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	recDash := httptest.NewRecorder()
	r.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /dashboard, got %d", recDash.Code)
	}
	if !strings.Contains(recDash.Body.String(), "PAN-GENOME-ISOLATE-2026-X1") {
		t.Fatalf("expected isolate ID in dashboard HTML")
	}
}
