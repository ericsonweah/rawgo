package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTensorTreewidthPipeline(t *testing.T) {
	rep, err := RunTensorTreewidthAudit()
	if err != nil {
		t.Fatalf("RunTensorTreewidthAudit failed: %v", err)
	}
	if !rep.InteractionTreeDecomp.ValidRunningIntersection || rep.InteractionTreeDecomp.Width > 2 {
		t.Fatalf("expected valid tree decomposition of width <= 2, got width=%d valid=%v",
			rep.InteractionTreeDecomp.Width, rep.InteractionTreeDecomp.ValidRunningIntersection)
	}
	if !rep.StabilizerMWIS.IsIndependent || rep.StabilizerMWIS.TotalWeight < 3.90 {
		t.Fatalf("expected 4 independent stabilizers with total fidelity >= 3.90, got %.4f", rep.StabilizerMWIS.TotalWeight)
	}
	if rep.MoralElimination.InducedTreewidth != 2 {
		t.Fatalf("expected moralized plaquette treewidth 2, got %d", rep.MoralElimination.InducedTreewidth)
	}
	if !rep.BlossomSyndromePairing.IsPerfect || rep.BlossomSyndromePairing.Cardinality != 3 {
		t.Fatalf("expected perfect matching of 3 syndrome defect pairs, got %+v", rep.BlossomSyndromePairing)
	}
	if rep.AncillaBipartiteRouting.Cardinality != 4 || rep.AncillaBipartiteRouting.KonigCoverSize != 4 {
		t.Fatalf("expected bipartite coupler routing cardinality == Konig cover == 4, got %+v", rep.AncillaBipartiteRouting)
	}
	// Cycle 0->1->2->3->0 in spinAdj has weight (1.5+1.0+1.5+1.5)/4 = 5.5/4 = 1.375
	if math.Abs(rep.TropicalGroundEnergy-1.375) > 1e-6 {
		t.Fatalf("expected tropical ground mean cycle energy 1.375, got %.4f", rep.TropicalGroundEnergy)
	}
	if rep.TensorHOSVD.RelativeError > 1e-9 || rep.TensorHOSVD.CompressionRatio < 1.5 {
		t.Fatalf("expected exact HOSVD reconstruction with compression >= 1.5x, got err=%e ratio=%.2f",
			rep.TensorHOSVD.RelativeError, rep.TensorHOSVD.CompressionRatio)
	}
	if rep.ReadoutCrosstalkCopula.Gumbel.UpperTailDependence <= 0.70 {
		t.Fatalf("expected Gumbel readout crosstalk tail dependence > 0.70, got %.4f",
			rep.ReadoutCrosstalkCopula.Gumbel.UpperTailDependence)
	}
}

func TestTensorTreewidthHTTP(t *testing.T) {
	r := BuildRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tensor-treewidth/audit", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from JSON endpoint, got %d", w.Code)
	}
	var rep TensorTreewidthAuditReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "TREEWIDTH_CONTRACTION_AND_BLOSSOM_QEC_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from HTML dashboard, got %d", wHTML.Code)
	}
	body := wHTML.Body.String()
	if !strings.Contains(body, "Sovereign Tensor-Network Contraction") || !strings.Contains(body, "SOVEREIGN-HEAVYHEX-QEC-COMPILER-2026") {
		t.Fatalf("HTML dashboard missing expected content")
	}
}
