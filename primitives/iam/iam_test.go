package iam

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"
)

func TestSCIMFilterASTPatchETagAndBulkProvisioning(t *testing.T) {
	dir := NewSCIMDirectory("/scim/v2")
	dir.AddRoleMappingRule(RoleMappingRule{
		ID:         "rule-sec-eng",
		MatchGroup: "Security-Engineering",
		MatchAttrs: map[string]string{"department": "Platform Security"},
		GrantRoles: []string{"security.admin", "incident.responder"},
	})

	srv := httptest.NewServer(dir.Handler())
	defer srv.Close()

	// 1. Bulk provision 2 users and 1 group referencing bulkId:u1 and bulkId:u2
	bulkReq := SCIMBulkRequest{
		Schemas:      []string{SchemaSCIMBulkRequest},
		FailOnErrors: 1,
		Operations: []SCIMBulkOperation{
			{
				Method: "POST",
				BulkID: "u1",
				Path:   "/Users",
				Data:   json.RawMessage(`{"userName":"alice@enterprise.internal","displayName":"Alice Vance","active":true,"emails":[{"value":"alice@enterprise.internal","primary":true}],"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User":{"department":"Platform Security"}}`),
			},
			{
				Method: "POST",
				BulkID: "u2",
				Path:   "/Users",
				Data:   json.RawMessage(`{"userName":"bob@enterprise.internal","displayName":"Bob Chen","active":true,"emails":[{"value":"bob@enterprise.internal","primary":true}],"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User":{"department":"Finance"}}`),
			},
			{
				Method: "POST",
				BulkID: "g1",
				Path:   "/Groups",
				Data:   json.RawMessage(`{"displayName":"Security-Engineering","members":[{"value":"bulkId:u1","display":"Alice Vance"},{"value":"bulkId:u2","display":"Bob Chen"}]}`),
			},
		},
	}
	rawBulk, _ := json.Marshal(bulkReq)
	resp, err := http.Post(srv.URL+"/scim/v2/Bulk", "application/scim+json", bytes.NewReader(rawBulk))
	if err != nil {
		t.Fatalf("POST /Bulk error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /Bulk status = %d, want 200", resp.StatusCode)
	}
	var bulkRes SCIMBulkResponse
	if err := json.NewDecoder(resp.Body).Decode(&bulkRes); err != nil {
		t.Fatalf("decode bulk response: %v", err)
	}
	if len(bulkRes.Operations) != 3 || bulkRes.Operations[0].Status != "201" || bulkRes.Operations[2].Status != "201" {
		t.Fatalf("unexpected bulk operations: %+v", bulkRes.Operations)
	}

	// 2. Query users via complex SCIM 2.0 Filter AST
	filterQuery := `userName sw "alice@" and active eq true and (department eq "Platform Security" or title pr)`
	qURL := srv.URL + "/scim/v2/Users?filter=" + url.QueryEscape(filterQuery)
	qResp, err := http.Get(qURL)
	if err != nil {
		t.Fatalf("GET /Users filter error: %v", err)
	}
	defer qResp.Body.Close()
	var listRes SCIMListResponse
	if err := json.NewDecoder(qResp.Body).Decode(&listRes); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if listRes.TotalResults != 1 {
		t.Fatalf("TotalResults = %d, want 1", listRes.TotalResults)
	}

	// Verify Alice received JIT roles from group + department rule
	aliceMap := listRes.Resources[0].(map[string]any)
	aliceID := aliceMap["id"].(string)
	aliceUser, err := dir.GetUser(aliceID)
	if err != nil {
		t.Fatalf("GetUser(alice): %v", err)
	}
	if !slices.Contains(aliceUser.Roles, "security.admin") || !slices.Contains(aliceUser.Roles, "incident.responder") {
		t.Fatalf("expected JIT roles on Alice, got %v", aliceUser.Roles)
	}

	// 3. Test ETag optimistic concurrency on PATCH /Users/{id}
	patchPayload := []byte(`{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"title","value":"Principal Security Architect"}]}`)
	staleReq, _ := http.NewRequest(http.MethodPatch, srv.URL+"/scim/v2/Users/"+aliceID, bytes.NewReader(patchPayload))
	staleReq.Header.Set("If-Match", `W/"v999"`)
	staleResp, err := http.DefaultClient.Do(staleReq)
	if err != nil {
		t.Fatalf("stale PATCH error: %v", err)
	}
	staleResp.Body.Close()
	if staleResp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("stale ETag status = %d, want 412 Precondition Failed", staleResp.StatusCode)
	}

	validReq, _ := http.NewRequest(http.MethodPatch, srv.URL+"/scim/v2/Users/"+aliceID, bytes.NewReader(patchPayload))
	validReq.Header.Set("If-Match", aliceUser.Meta.Version)
	validResp, err := http.DefaultClient.Do(validReq)
	if err != nil {
		t.Fatalf("valid PATCH error: %v", err)
	}
	validResp.Body.Close()
	if validResp.StatusCode != http.StatusOK {
		t.Fatalf("valid PATCH status = %d, want 200", validResp.StatusCode)
	}

	// 4. Test Group PATCH removing a specific member via JSON Path filter `members[value eq "..."]`
	groupsList, _ := dir.QueryGroups(`displayName eq "Security-Engineering"`, 1, 10)
	grpMap := groupsList.Resources[0].(SCIMGroup)
	bobList, _ := dir.QueryUsers(`userName eq "bob@enterprise.internal"`, 1, 10)
	bobUser := bobList.Resources[0].(SCIMUser)

	updatedGrp, err := dir.PatchGroup(grpMap.ID, SCIMPatchRequest{
		Operations: []SCIMPatchOperation{
			{Op: "remove", Path: `members[value eq "` + bobUser.ID + `"]`},
		},
	}, grpMap.Meta.Version)
	if err != nil {
		t.Fatalf("PatchGroup remove member: %v", err)
	}
	if len(updatedGrp.Members) != 1 || updatedGrp.Members[0].Value != aliceID {
		t.Fatalf("expected only Alice remaining in group, got %+v", updatedGrp.Members)
	}
}

func TestSAML2AssertionSigningXSWDefenseAndDirectoryReconciliation(t *testing.T) {
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519 keygen: %v", err)
	}

	sp := NewSAMLServiceProvider(
		"https://sp.rawgo.internal/saml/metadata",
		"https://sp.rawgo.internal/saml/acs",
		[]string{"https://idp.okta.enterprise.internal"},
		nil,
		edPub,
	)
	sp.RoleRules = []RoleMappingRule{
		{
			ID:         "saml-sre-lead",
			MatchGroup: "SRE-Leads",
			GrantRoles: []string{"sre.lead", "deploy.approver"},
		},
	}

	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	assertion := SAMLAssertion{
		ID:                "assert-001",
		IssueInstant:      now.Format(time.RFC3339),
		Issuer:            "https://idp.okta.enterprise.internal",
		SubjectNameID:     "diana@enterprise.internal",
		NotBefore:         now.Add(-1 * time.Minute).Format(time.RFC3339),
		NotOnOrAfter:      now.Add(5 * time.Minute).Format(time.RFC3339),
		Audience:          "https://sp.rawgo.internal/saml/metadata",
		AuthnContextClass: "urn:oasis:names:tc:SAML:2.0:ac:classes:PasswordProtectedTransport",
		Attributes: []SAMLAttribute{
			{Name: "groups", Values: []string{"SRE-Leads", "All-Staff"}},
			{Name: "department", Values: []string{"Reliability"}},
		},
	}

	xmlBytes, err := BuildSignedSAMLResponse(
		"resp-001",
		"https://idp.okta.enterprise.internal",
		"https://sp.rawgo.internal/saml/acs",
		"req-abc",
		assertion,
		nil,
		edPriv,
	)
	if err != nil {
		t.Fatalf("BuildSignedSAMLResponse: %v", err)
	}

	principal, err := sp.ValidateSAMLResponse(xmlBytes, now)
	if err != nil {
		t.Fatalf("ValidateSAMLResponse: %v", err)
	}
	if principal.SubjectEmail != "diana@enterprise.internal" || !slices.Contains(principal.GrantedRoles, "sre.lead") {
		t.Fatalf("unexpected validated SAML principal: %+v", principal)
	}

	// Replay of the same Assertion ID must be rejected
	if _, err := sp.ValidateSAMLResponse(xmlBytes, now); !errors.Is(err, ErrSAMLReplayDetected) {
		t.Fatalf("expected ErrSAMLReplayDetected on replay, got %v", err)
	}

	//Tampering with SubjectNameID (XSW / attribute tampering) must fail signature verification
	tampered := bytes.ReplaceAll(xmlBytes, []byte("diana@enterprise.internal"), []byte("attacker@enterprise.internal"))
	if _, err := sp.ValidateSAMLResponse(tampered, now); !errors.Is(err, ErrSAMLInvalidSignature) {
		t.Fatalf("expected ErrSAMLInvalidSignature on tampered XML, got %v", err)
	}

	// Directory Snapshot Reconciliation
	dir := NewSCIMDirectory("/scim/v2")
	_, _ = dir.CreateUser(SCIMUser{UserName: "legacy@enterprise.internal", DisplayName: "Legacy User", Active: true})
	rec, err := dir.ReconcileDirectorySnapshot([]ExternalDirectoryUser{
		{ExternalID: "ext-1", UserName: "diana@enterprise.internal", DisplayName: "Diana Prince", Department: "Reliability", Active: true},
	}, true)
	if err != nil {
		t.Fatalf("ReconcileDirectorySnapshot: %v", err)
	}
	if len(rec.CreatedUsers) != 1 || len(rec.DeactivatedUsers) != 1 || rec.DeactivatedUsers[0] != "legacy@enterprise.internal" {
		t.Fatalf("unexpected reconciliation result: %+v", rec)
	}
}
