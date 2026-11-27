package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/iam"
)

func TestIAMShowcaseSCIMAndSAML2EndToEnd(t *testing.T) {
	mux, dir, _, edPriv := buildIAMShowcaseMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 1. Provision via SCIM 2.0
	u, err := dir.CreateUser(iam.SCIMUser{
		UserName:    "marcus@enterprise.local",
		DisplayName: "Marcus Aurelius",
		Active:      true,
		Groups:      []string{"Platform-Security"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if !slices.Contains(u.Roles, "security.admin") {
		t.Fatalf("expected security.admin JIT role, got %v", u.Roles)
	}

	// 2. Submit signed SAML 2.0 assertion to /saml/acs
	now := time.Now().UTC()
	xmlBytes, err := iam.BuildSignedSAMLResponse(
		"resp-100",
		"https://idp.enterprise.local",
		"https://sp.rawgo.local/saml/acs",
		"req-100",
		iam.SAMLAssertion{
			ID:                "assert-100",
			IssueInstant:      now.Format(time.RFC3339),
			Issuer:            "https://idp.enterprise.local",
			SubjectNameID:     "marcus@enterprise.local",
			NotBefore:         now.Add(-1 * time.Minute).Format(time.RFC3339),
			NotOnOrAfter:      now.Add(5 * time.Minute).Format(time.RFC3339),
			Audience:          "https://sp.rawgo.local/saml/metadata",
			AuthnContextClass: "urn:oasis:names:tc:SAML:2.0:ac:classes:PasswordProtectedTransport",
			Attributes: []iam.SAMLAttribute{
				{Name: "groups", Values: []string{"Platform-Security"}},
			},
		},
		nil,
		edPriv,
	)
	if err != nil {
		t.Fatalf("BuildSignedSAMLResponse: %v", err)
	}

	body, _ := json.Marshal(map[string]string{"xml": string(xmlBytes)})
	resp, err := http.Post(srv.URL+"/saml/acs", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /saml/acs: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /saml/acs status=%d, want 200", resp.StatusCode)
	}
	var validated iam.ValidatedSAMLPrincipal
	if err := json.NewDecoder(resp.Body).Decode(&validated); err != nil {
		t.Fatalf("decode ValidatedSAMLPrincipal: %v", err)
	}
	if validated.SubjectEmail != "marcus@enterprise.local" || !slices.Contains(validated.GrantedRoles, "security.admin") {
		t.Fatalf("unexpected validated principal: %+v", validated)
	}
}
