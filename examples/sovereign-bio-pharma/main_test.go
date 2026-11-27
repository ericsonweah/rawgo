package main

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBioPharmaAuditAndHTTP(t *testing.T) {
	eng := NewBioPharmaEngine()
	rep, err := eng.RunAudit()
	if err != nil {
		t.Fatalf("RunAudit: %v", err)
	}
	if rep.SymplecticMDEnergyDrift > 1e-3 || math.Abs(rep.StiffEnzymeTerminalConc-0.25) > 1e-6 {
		t.Fatalf("unexpected symplectic MD or stiff enzyme kinetics: %+v", rep)
	}
	if rep.GroebnerBasisGenerators < 2 || !rep.PharmacophoreIdealMember {
		t.Fatalf("unexpected Groebner basis pharmacophore metrics: %+v", rep)
	}
	if rep.SinkhornConformerCost <= 0 || rep.WassersteinBarycenterPeak <= 0 {
		t.Fatalf("unexpected Sinkhorn OT metrics: %+v", rep)
	}
	if rep.FMIndexCRISPRMotifHits != 2 || rep.MyersFuzzyMutantMatches < 2 || rep.RoaringResponderCardinality != 80 {
		t.Fatalf("unexpected FM-Index, Myers, or Roaring cohort metrics: %+v", rep)
	}
	if rep.DPAnonymizedCohortRows != 4 || len(rep.DPFedAvgBiomarkerWeights) != 3 {
		t.Fatalf("unexpected DP federated clinical trial metrics: %+v", rep)
	}

	h := eng.NewHTTPHandler()

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	h.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "Computational Drug Discovery") {
		t.Fatalf("unexpected dashboard response: %d", recDash.Code)
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/biopharma/audit", nil)
	recAudit := httptest.NewRecorder()
	h.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit status: %d", recAudit.Code)
	}
	var decoded BioPharmaAuditReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if decoded.PlatformID != eng.PlatformID {
		t.Fatalf("platform id mismatch: %s", decoded.PlatformID)
	}

	reqScreen := httptest.NewRequest(http.MethodPost, "/api/biopharma/screen", bytes.NewBufferString(`{"guide_rna":"GGTGGCGTAGGCAAGAGTGC","max_edits":1}`))
	recScreen := httptest.NewRecorder()
	h.ServeHTTP(recScreen, reqScreen)
	if recScreen.Code != http.StatusOK || !strings.Contains(recScreen.Body.String(), "exact_offsets") {
		t.Fatalf("unexpected screen response: %d %s", recScreen.Code, recScreen.Body.String())
	}
}
