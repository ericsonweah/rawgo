package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/compliance"
)

func TestComplianceShowcaseClassifyCryptoShredAndEvidence(t *testing.T) {
	mux, eng := buildComplianceShowcaseMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 1. Encrypt subject record
	env, err := eng.EncryptSubjectData("patient-007", "ehr.diagnosis", []byte("J06.9"))
	if err != nil {
		t.Fatalf("EncryptSubjectData: %v", err)
	}

	// 2. Classify payload over HTTP
	classifyBody, _ := json.Marshal(map[string]any{
		"email":     "patient007@clinic.internal",
		"diagnosis": "J06.9",
	})
	resp, err := http.Post(srv.URL+"/api/compliance/classify", "application/json", bytes.NewReader(classifyBody))
	if err != nil {
		t.Fatalf("POST /api/compliance/classify: %v", err)
	}
	defer resp.Body.Close()
	var rep compliance.ClassificationReport
	_ = json.NewDecoder(resp.Body).Decode(&rep)
	if !rep.ContainsPHI || !rep.ContainsPII {
		t.Fatalf("expected PHI and PII in classification report, got %+v", rep)
	}

	// 3. Crypto-shred subject over HTTP
	shredBody, _ := json.Marshal(map[string]string{
		"subject_id": "patient-007",
		"reason":     "GDPR Art. 17 erasure",
		"actor":      "dpo@clinic.internal",
	})
	sResp, err := http.Post(srv.URL+"/api/compliance/shred", "application/json", bytes.NewReader(shredBody))
	if err != nil {
		t.Fatalf("POST /api/compliance/shred: %v", err)
	}
	sResp.Body.Close()

	if _, err := eng.DecryptSubjectData(env); !errors.Is(err, compliance.ErrSubjectCryptoShredded) {
		t.Fatalf("expected ErrSubjectCryptoShredded, got %v", err)
	}

	// 4. Fetch & verify signed evidence bundle
	eResp, err := http.Get(srv.URL + "/api/compliance/evidence")
	if err != nil {
		t.Fatalf("GET /api/compliance/evidence: %v", err)
	}
	defer eResp.Body.Close()
	var bundle compliance.ComplianceEvidenceBundle
	if err := json.NewDecoder(eResp.Body).Decode(&bundle); err != nil {
		t.Fatalf("decode bundle: %v", err)
	}
	if err := compliance.VerifyEvidenceBundle(bundle); err != nil {
		t.Fatalf("VerifyEvidenceBundle: %v", err)
	}
}
