package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/compliance"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func TestMVCTier1EnterpriseIAMSAML2SCIMComplianceCryptoShredAndSBOMSLSAEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Tier1-Enterprise-Suite")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)

	app, err := New(Options{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.GrantOperatorAdmin(app.SetPrincipalResolver)
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	// =========================================================================
	// 1. Track 1: Enterprise IAM, SCIM 2.0 Provisioning & SAML 2.0 Federation
	// =========================================================================
	app.IAM.Directory.AddRoleMappingRule(iam.RoleMappingRule{
		ID:         "scim-sec-admin",
		MatchGroup: "Security-Admins",
		GrantRoles: []string{"security.admin", "compliance.officer"},
	})
	app.IAM.SAMLProvider.RoleRules = []iam.RoleMappingRule{
		{
			ID:         "saml-sec-admin",
			MatchGroup: "Security-Admins",
			GrantRoles: []string{"security.admin", "compliance.officer"},
		},
	}

	// 1a. Provision user via SCIM 2.0 POST /scim/v2/Users
	scimCreateBody := []byte(`{"userName":"alice@enterprise.internal","displayName":"Alice Vance","active":true,"emails":[{"value":"alice@enterprise.internal","primary":true}],"groups":["Security-Admins"]}`)
	scimReq := httptest.NewRequest(http.MethodPost, "/scim/v2/Users", bytes.NewReader(scimCreateBody))
	scimReq.Header.Set("Content-Type", "application/scim+json")
	scimRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, scimRec, scimReq)
	if scimRec.Code != http.StatusCreated {
		t.Fatalf("POST /scim/v2/Users status=%d body=%s", scimRec.Code, scimRec.Body.String())
	}
	var createdSCIM iam.SCIMUser
	if err := json.Unmarshal(scimRec.Body.Bytes(), &createdSCIM); err != nil {
		t.Fatalf("decode SCIMUser: %v", err)
	}

	// Verify automatic JIT sync into app.Auth.Store()
	ctx := context.Background()
	acct, err := app.Auth.Store().GetAccountByEmail(ctx, "default", "alice@enterprise.internal")
	if err != nil {
		t.Fatalf("GetAccountByEmail(alice) in app.Auth.Store(): %v", err)
	}
	if acct.Status != auth.StatusActive || acct.SecurityEpoch != 1 || !slices.Contains(acct.Roles, "security.admin") {
		t.Fatalf("unexpected JIT-provisioned auth.Account: %+v", acct)
	}

	// 1b. Deactivate Alice via SCIM 2.0 PATCH /scim/v2/Users/:id -> must bump SecurityEpoch and disable Account
	scimPatchBody := []byte(`{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":false}]}`)
	patchReq := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/"+createdSCIM.ID, bytes.NewReader(scimPatchBody))
	patchReq.Header.Set("Content-Type", "application/scim+json")
	patchReq.Header.Set("If-Match", createdSCIM.Meta.Version)
	patchRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH /scim/v2/Users/:id status=%d body=%s", patchRec.Code, patchRec.Body.String())
	}
	acctAfterDeact, err := app.Auth.Store().GetAccountByEmail(ctx, "default", "alice@enterprise.internal")
	if err != nil {
		t.Fatalf("GetAccountByEmail after SCIM deactivation: %v", err)
	}
	if acctAfterDeact.Status != auth.StatusDisabled || acctAfterDeact.SecurityEpoch != 2 {
		t.Fatalf("expected StatusDisabled and SecurityEpoch=2 after SCIM deactivation, got status=%q epoch=%d", acctAfterDeact.Status, acctAfterDeact.SecurityEpoch)
	}

	// 1c. SAML 2.0 ACS Federated Login with JIT provisioning
	now := time.Now().UTC()
	samlXML, err := iam.BuildSignedSAMLResponse(
		"resp-mvc-1",
		"https://idp.enterprise.internal",
		"https://rawgo.local/api/iam/saml/acs",
		"req-mvc-1",
		iam.SAMLAssertion{
			ID:                "assert-mvc-1",
			IssueInstant:      now.Format(time.RFC3339),
			Issuer:            "https://idp.enterprise.internal",
			SubjectNameID:     "elena@enterprise.internal",
			NotBefore:         now.Add(-1 * time.Minute).Format(time.RFC3339),
			NotOnOrAfter:      now.Add(5 * time.Minute).Format(time.RFC3339),
			Audience:          "https://rawgo.local/saml/metadata",
			AuthnContextClass: "urn:oasis:names:tc:SAML:2.0:ac:classes:PasswordProtectedTransport",
			Attributes: []iam.SAMLAttribute{
				{Name: "groups", Values: []string{"Security-Admins"}},
			},
		},
		nil,
		app.IAM.SAMLSigningKey,
	)
	if err != nil {
		t.Fatalf("BuildSignedSAMLResponse: %v", err)
	}
	samlBody, _ := json.Marshal(map[string]string{"xml": string(samlXML)})
	samlReq := httptest.NewRequest(http.MethodPost, "/api/iam/saml/acs", bytes.NewReader(samlBody))
	samlReq.Header.Set("Content-Type", "application/json")
	samlRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, samlRec, samlReq)
	if samlRec.Code != http.StatusOK {
		t.Fatalf("POST /api/iam/saml/acs status=%d body=%s", samlRec.Code, samlRec.Body.String())
	}

	// =========================================================================
	// 2. Track 2: Immutable Compliance, Lineage, PII/PHI & Crypto-Shredding
	// =========================================================================
	// 2a. Seal subject record in both app.Compliance.Engine and app.DB
	env, err := app.Compliance.SealSubjectRecord(ctx, "default", "subj-patient-900", "ehr.diagnosis", []byte("ICD-10 J06.9 confidential"))
	if err != nil {
		t.Fatalf("SealSubjectRecord: %v", err)
	}

	// 2b. Record lineage flow into unencrypted search index -> verify policy violation
	lineageBody, _ := json.Marshal(map[string]any{
		"from_id": "mvc.http.ingress",
		"to_id":   "mvc.search.index",
		"fields":  []string{"patient_id", "diagnosis", "ssn"},
	})
	linReq := httptest.NewRequest(http.MethodPost, "/api/compliance/lineage", bytes.NewReader(lineageBody))
	linReq.Header.Set("Content-Type", "application/json")
	linRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, linRec, linReq)
	if linRec.Code != http.StatusOK {
		t.Fatalf("POST /api/compliance/lineage status=%d body=%s", linRec.Code, linRec.Body.String())
	}
	var linResp map[string]any
	_ = json.Unmarshal(linRec.Body.Bytes(), &linResp)
	if linResp["violation"] == nil {
		t.Fatalf("expected lineage policy violation for unencrypted search sink, got %+v", linResp)
	}

	// 2c. Execute GDPR Art. 17 crypto-shredding via reusable MVC operation
	shredOut, err := app.ExecuteOperation(ctx, "compliance.shred", map[string]any{
		"tenant_id":  "default",
		"subject_id": "subj-patient-900",
		"reason":     "GDPR Art. 17 erasure request #501",
		"actor":      "dpo@enterprise.internal",
	})
	shredRes, _ := shredOut.(map[string]any)
	if err != nil || shredRes["certificate_id"] == "" {
		t.Fatalf("ExecuteOperation(compliance.shred) failed: err=%v res=%+v", err, shredRes)
	}

	// Verify both in-memory envelope decryption and durable store decryption fail closed with ErrSubjectCryptoShredded
	if _, err := app.Compliance.Engine.DecryptSubjectData(env); !errors.Is(err, compliance.ErrSubjectCryptoShredded) {
		t.Fatalf("expected compliance.ErrSubjectCryptoShredded, got %v", err)
	}
	if _, err := app.DB.OpenSubjectRecord(ctx, "default", "subj-patient-900", "ehr.diagnosis"); !errors.Is(err, store.ErrSubjectCryptoShredded) {
		t.Fatalf("expected store.ErrSubjectCryptoShredded, got %v", err)
	}

	// 2d. Fetch and verify Ed25519-signed ComplianceEvidenceBundle
	evReq := httptest.NewRequest(http.MethodGet, "/api/compliance/evidence", nil)
	evRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, evRec, evReq)
	if evRec.Code != http.StatusOK {
		t.Fatalf("GET /api/compliance/evidence status=%d", evRec.Code)
	}
	var bundle compliance.ComplianceEvidenceBundle
	if err := json.Unmarshal(evRec.Body.Bytes(), &bundle); err != nil {
		t.Fatalf("decode ComplianceEvidenceBundle: %v", err)
	}
	if err := compliance.VerifyEvidenceBundle(bundle); err != nil {
		t.Fatalf("VerifyEvidenceBundle failed: %v", err)
	}

	// =========================================================================
	// 3. Track 3: Supply-Chain Attestation, SBOM (SPDX 2.3 / CycloneDX 1.5) & SLSA v1.0
	// =========================================================================
	spdxReq := httptest.NewRequest(http.MethodGet, "/api/sbom/spdx", nil)
	spdxRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, spdxRec, spdxReq)
	if spdxRec.Code != http.StatusOK {
		t.Fatalf("GET /api/sbom/spdx status=%d", spdxRec.Code)
	}
	var spdxDoc sbom.SPDX23Document
	if err := json.Unmarshal(spdxRec.Body.Bytes(), &spdxDoc); err != nil || spdxDoc.SPDXVersion != "SPDX-2.3" || len(spdxDoc.Packages) < 125 {
		t.Fatalf("unexpected SPDX 2.3 document: err=%v version=%q packages=%d", err, spdxDoc.SPDXVersion, len(spdxDoc.Packages))
	}

	// Sign SLSA v1.0 Provenance via POST /api/sbom/provenance and verify admission via POST /api/sbom/admit
	provBody, _ := json.Marshal(map[string]any{
		"subjects": []sbom.InTotoSubject{
			{Name: "github.com/ericsonweah/rawgo/mvc", Digest: map[string]string{"sha256": "deadbeef1234"}},
		},
		"builder_id":    "https://rawgo.local/builders/sovereign-01",
		"invocation_id": "inv-mvc-01",
		"source_commit": "master",
	})
	provReq := httptest.NewRequest(http.MethodPost, "/api/sbom/provenance", bytes.NewReader(provBody))
	provReq.Header.Set("Content-Type", "application/json")
	provRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, provRec, provReq)
	if provRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sbom/provenance status=%d body=%s", provRec.Code, provRec.Body.String())
	}
	var provOut struct {
		DSSE sbom.DSSEEnvelope `json:"dsse"`
	}
	_ = json.Unmarshal(provRec.Body.Bytes(), &provOut)

	admitBody, _ := json.Marshal(map[string]any{
		"pipeline_name": "production-release",
		"release_id":    "v0.1.0-r1.49",
		"dsse":          provOut.DSSE,
		"expected_artifacts": map[string]string{
			"github.com/ericsonweah/rawgo/mvc": "deadbeef1234",
		},
	})
	admitReq := httptest.NewRequest(http.MethodPost, "/api/sbom/admit", bytes.NewReader(admitBody))
	admitReq.Header.Set("Content-Type", "application/json")
	admitRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, admitRec, admitReq)
	if admitRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sbom/admit status=%d body=%s", admitRec.Code, admitRec.Body.String())
	}
	if len(app.SBOM.AdmissionGate.Records()) != 1 || !app.SBOM.AdmissionGate.Records()[0].Admitted {
		t.Fatalf("expected admitted record in app.SBOM.AdmissionGate, got %+v", app.SBOM.AdmissionGate.Records())
	}
}
