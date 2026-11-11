package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLegalRegTechAuditAndPDFEndpoint(t *testing.T) {
	eng, err := NewRegTechEngine()
	if err != nil {
		t.Fatalf("NewRegTechEngine: %v", err)
	}

	rep, err := eng.RunAudit(context.Background())
	if err != nil {
		t.Fatalf("RunAudit: %v", err)
	}
	if !rep.VaultEnvelopeDecrypted || !rep.VaultCommitmentEqualityOK || !rep.VaultAuditChainIntact || rep.VaultRotatedKeyVersion != 2 {
		t.Fatalf("expected Shamir vault rotation, envelope decryption, and audit chain verification: %+v", rep)
	}
	if rep.AnonymizedRecordsOut != 3 || rep.DPFedAvgParticipants != 2 {
		t.Fatalf("expected k-anonymity output and DP FedAvg aggregation: %+v", rep)
	}
	if !rep.PaillierHomomorphicMatch || rep.PaillierAuditDecryptedCents != 41_000_000 {
		t.Fatalf("unexpected Paillier FHE tally: %+v", rep)
	}
	if !rep.ZKPSolvencyVerified || rep.ZKPSolvencyTau == 0 {
		t.Fatalf("expected R1CS/QAP zero-knowledge solvency proof verification: %+v", rep)
	}
	if !rep.PolicyBundleVerified || !rep.PolicyDecisionAllowed || rep.PolicyProofSteps < 1 {
		t.Fatalf("unexpected policy evaluation: %+v", rep)
	}
	if !rep.JournalChainIntact || rep.JournalRecordsVerified != 2 {
		t.Fatalf("unexpected journal verification: %+v", rep)
	}
	if rep.PDFReportPageCount < 1 || rep.PDFReportByteSize < 200 {
		t.Fatalf("unexpected PDF dossier metrics: %+v", rep)
	}

	h := eng.NewHTTPHandler()

	// 1. SSR Dashboard
	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	h.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "Sovereign RegTech") {
		t.Fatalf("unexpected dashboard response: %d", recDash.Code)
	}

	// 2. JSON Audit Endpoint
	reqAudit := httptest.NewRequest(http.MethodGet, "/api/regtech/audit", nil)
	recAudit := httptest.NewRecorder()
	h.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit status: %d", recAudit.Code)
	}
	var decoded LegalRegTechAuditReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode audit: %v", err)
	}

	// 3. ISO 32000-1 PDF 1.7 Dossier Endpoint
	reqPDF := httptest.NewRequest(http.MethodGet, "/api/regtech/dossier.pdf", nil)
	recPDF := httptest.NewRecorder()
	h.ServeHTTP(recPDF, reqPDF)
	if recPDF.Code != http.StatusOK || !bytes.HasPrefix(recPDF.Body.Bytes(), []byte("%PDF-1.7")) {
		t.Fatalf("expected valid %%PDF-1.7 binary response, code=%d", recPDF.Code)
	}
}
