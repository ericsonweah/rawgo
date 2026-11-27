package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/sbom"
)

func TestSBOMShowcaseSPDXCycloneDXAndSLSAProvenanceAdmission(t *testing.T) {
	mux, _, priv := buildSBOMShowcaseMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 1. Fetch SPDX 2.3 JSON
	spdxResp, err := http.Get(srv.URL + "/api/sbom/spdx")
	if err != nil {
		t.Fatalf("GET /api/sbom/spdx: %v", err)
	}
	defer spdxResp.Body.Close()
	var spdxDoc sbom.SPDX23Document
	if err := json.NewDecoder(spdxResp.Body).Decode(&spdxDoc); err != nil || spdxDoc.SPDXVersion != "SPDX-2.3" {
		t.Fatalf("unexpected SPDX response: err=%v doc=%+v", err, spdxDoc)
	}

	// 2. Fetch CycloneDX 1.5 JSON
	cdxResp, err := http.Get(srv.URL + "/api/sbom/cyclonedx")
	if err != nil {
		t.Fatalf("GET /api/sbom/cyclonedx: %v", err)
	}
	defer cdxResp.Body.Close()
	var cdxDoc sbom.CycloneDX15BOM
	if err := json.NewDecoder(cdxResp.Body).Decode(&cdxDoc); err != nil || cdxDoc.SpecVersion != "1.5" {
		t.Fatalf("unexpected CycloneDX response: err=%v doc=%+v", err, cdxDoc)
	}

	// 3. Sign SLSA v1.0 Provenance in DSSE v1.0 and verify admission
	dsseEnv, _, err := sbom.BuildAndSignSLSAProvenance(
		[]sbom.InTotoSubject{
			{Name: "github.com/ericsonweah/rawgo/primitives/sbom", Digest: map[string]string{"sha256": "1111aaaa"}},
			{Name: "@rawgo/frontend", Digest: map[string]string{"sha256": "2222bbbb"}},
		},
		"https://rawgo.local/cicd/build@v1",
		"https://rawgo.local/builders/sovereign-01",
		"inv-001",
		"master",
		"key-1",
		priv,
	)
	if err != nil {
		t.Fatalf("BuildAndSignSLSAProvenance: %v", err)
	}

	admitBody, _ := json.Marshal(map[string]any{
		"dsse": dsseEnv,
		"expected_artifacts": map[string]string{
			"github.com/ericsonweah/rawgo/primitives/sbom": "1111aaaa",
			"@rawgo/frontend":             "2222bbbb",
		},
	})
	aResp, err := http.Post(srv.URL+"/api/sbom/admit", "application/json", bytes.NewReader(admitBody))
	if err != nil {
		t.Fatalf("POST /api/sbom/admit: %v", err)
	}
	defer aResp.Body.Close()
	if aResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/sbom/admit status=%d, want 200", aResp.StatusCode)
	}
	var verdict sbom.AdmissionVerdict
	_ = json.NewDecoder(aResp.Body).Decode(&verdict)
	if !verdict.Admitted || !verdict.ZeroThirdPartyOK {
		t.Fatalf("unexpected admission verdict: %+v", verdict)
	}
}
