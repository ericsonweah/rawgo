package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKolmogorovThreatPipeline(t *testing.T) {
	rep, err := RunKolmogorovThreatAudit()
	if err != nil {
		t.Fatalf("RunKolmogorovThreatAudit failed: %v", err)
	}
	if rep.PackedShellcodeLZ.NormalizedComplexity <= rep.BenignLZReport.NormalizedComplexity {
		t.Fatalf("expected packed shellcode LZ complexity (%.3f) > benign API (%.3f)",
			rep.PackedShellcodeLZ.NormalizedComplexity, rep.BenignLZReport.NormalizedComplexity)
	}
	if rep.SameFamilyVariantNCD.NCD >= rep.CrossFamilyNCD.NCD || rep.SameFamilyVariantNCD.NCD >= 0.65 {
		t.Fatalf("expected same-family malware variants NCD (%.4f) < cross-family NCD (%.4f)",
			rep.SameFamilyVariantNCD.NCD, rep.CrossFamilyNCD.NCD)
	}
	if rep.CrossFamilyNCD.NCD <= 0.70 || !rep.WAFQuarantineScore.IsAnomalous {
		t.Fatalf("expected high cross-family NCD (%.4f) and WAF quarantine=true", rep.CrossFamilyNCD.NCD)
	}
	if rep.C2JitterMDL.OptimalDegree != 1 {
		t.Fatalf("expected Rissanen MDL to select linear degree 1 for C2 beacon drift, got %d",
			rep.C2JitterMDL.OptimalDegree)
	}
	if !rep.AttackGraphChordal.IsChordal || rep.AttackGraphChordal.ChromaticNumberChi != 3 {
		t.Fatalf("expected chordal attack graph with chi=omega=3, got %+v", rep.AttackGraphChordal)
	}
	if rep.ExfilTrajectoryRTS.VarianceReductionPc <= 30.0 {
		t.Fatalf("expected RTS exfil variance reduction > 30%%, got %.2f%%", rep.ExfilTrajectoryRTS.VarianceReductionPc)
	}
	if rep.KillChainErgodic.MeanFirstPassageTime[0][3] <= 2.0 {
		t.Fatalf("expected positive MFPT from Recon(0) to CrownJewel(3), got %.2f",
			rep.KillChainErgodic.MeanFirstPassageTime[0][3])
	}
}

func TestKolmogorovThreatHTTP(t *testing.T) {
	r := BuildRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/kolmogorov-threat/audit", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from JSON endpoint, got %d", w.Code)
	}
	var rep KolmogorovThreatAuditReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if rep.Status != "KOLMOGOROV_NCD_CLUSTERING_AND_CHORDAL_ISOLATION_VERIFIED" {
		t.Fatalf("unexpected status: %s", rep.Status)
	}

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from HTML dashboard, got %d", wHTML.Code)
	}
	body := wHTML.Body.String()
	if !strings.Contains(body, "Sovereign Algorithmic Information Theory") || !strings.Contains(body, "SOVEREIGN-KOLMOGOROV-SOC-2026") {
		t.Fatalf("HTML dashboard missing expected content")
	}
}
