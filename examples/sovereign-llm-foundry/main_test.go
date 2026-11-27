package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLLMFoundryWorkflowAndEndpoints(t *testing.T) {
	rep, err := RunLLMFoundryWorkflow()
	if err != nil {
		t.Fatalf("RunLLMFoundryWorkflow failed: %v", err)
	}

	if rep.FinalTrainingLoss >= rep.InitialTrainingLoss {
		t.Fatalf("expected AdamW training loss to decrease: initial=%.6f final=%.6f", rep.InitialTrainingLoss, rep.FinalTrainingLoss)
	}
	if rep.Int8MaxQuantizationError <= 0 || rep.Int8MaxQuantizationError > 0.05 {
		t.Fatalf("expected bounded INT8 matmul quantization error, got %.6f", rep.Int8MaxQuantizationError)
	}
	if rep.FisherRaoPosteriorDrift <= 0.4 {
		t.Fatalf("expected positive Fisher-Rao Riemannian distance, got %.5f", rep.FisherRaoPosteriorDrift)
	}
	if rep.NaturalGradientNormL2 <= 0 || rep.AlphaDivergenceCheck <= 0 {
		t.Fatalf("expected positive natural gradient norm and alpha divergence: norm=%.6f alpha=%.6f",
			rep.NaturalGradientNormL2, rep.AlphaDivergenceCheck)
	}
	if rep.HNSWTopRAGDocID != "DOC-INFOGEO-01" || rep.BM25TopLexicalDocID != "DOC-INFOGEO-01" {
		t.Fatalf("expected hybrid HNSW + BM25 agreement on DOC-INFOGEO-01, got vec=%s bm25=%s",
			rep.HNSWTopRAGDocID, rep.BM25TopLexicalDocID)
	}
	if rep.EliasFanoBitsPerOffset <= 0 || rep.WaveletTreeMedianTokenID != 205 {
		t.Fatalf("unexpected succinct metrics: ef_bits=%.2f median_token=%d",
			rep.EliasFanoBitsPerOffset, rep.WaveletTreeMedianTokenID)
	}

	srv, err := NewLLMFoundryServer()
	if err != nil {
		t.Fatalf("NewLLMFoundryServer failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/foundry/report", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/v1/foundry/report, got %d", rec.Code)
	}
	var decoded LLMFoundryReport
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("failed to decode JSON report: %v", err)
	}
	if decoded.HNSWTopRAGDocID != "DOC-INFOGEO-01" {
		t.Fatalf("unexpected decoded top RAG doc: %s", decoded.HNSWTopRAGDocID)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	recHTML := httptest.NewRecorder()
	srv.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || !strings.Contains(recHTML.Body.String(), "Sovereign Foundation Model") {
		t.Fatalf("unexpected HTML response: code=%d", recHTML.Code)
	}
}
