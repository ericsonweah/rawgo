package auth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
)

func TestDiscoveredOIDCFlowAllSigningAlgsAndJITMapping(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	authn, err := NewAuthenticator(Config{
		Store:                store,
		AllowedRedirectHosts: []string{"console.example.test"},
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}

	idp, err := StartTestOIDCProvider("rf-enterprise-client", "super-secret-oidc", TestOIDCUserIdentity{
		Subject:       "idp-user-001",
		Email:         "ada@acme-corp.example",
		EmailVerified: true,
		Name:          "Ada Lovelace",
		HostedDomain:  "acme-corp.example",
		Groups:        []string{"engineering", "platform-admins"},
		SigningAlg:    "ES256",
	})
	if err != nil {
		t.Fatalf("StartTestOIDCProvider: %v", err)
	}
	defer idp.Close()

	noRedirectClient := &http.Client{
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	for _, alg := range []string{"ES256", "RS256", "EdDSA"} {
		idp.SetNextUser(TestOIDCUserIdentity{
			Subject:       "idp-user-" + alg,
			Email:         "user-" + alg + "@acme-corp.example",
			EmailVerified: true,
			Name:          "Engineer " + alg,
			HostedDomain:  "acme-corp.example",
			Groups:        []string{"developers", "sre-admins"},
			SigningAlg:    alg,
		})

		cfg := DiscoveredOIDCFlowConfig{
			ProviderName:               "okta-acme",
			IssuerURL:                  idp.IssuerURL(),
			ClientID:                   "rf-enterprise-client",
			ClientSecret:               "super-secret-oidc",
			RedirectURL:                "https://console.example.test/auth/sso/callback",
			AllowVerifiedEmailAutoLink: true,
		}

		beginRes, doc, err := authn.BeginDiscoveredOIDCFlow(ctx, cfg, "org_acme", "/deployments")
		if err != nil {
			t.Fatalf("BeginDiscoveredOIDCFlow(%s): %v", alg, err)
		}
		if doc.Issuer != idp.IssuerURL() {
			t.Fatalf("unexpected issuer %q", doc.Issuer)
		}

		resp, err := noRedirectClient.Get(beginRes.AuthorizationURL)
		if err != nil {
			t.Fatalf("authorize GET(%s): %v", alg, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("expected 302 redirect, got %d", resp.StatusCode)
		}
		loc, err := url.Parse(resp.Header.Get("Location"))
		if err != nil {
			t.Fatalf("parse callback location: %v", err)
		}

		cbRes, err := authn.CompleteDiscoveredOIDCFlow(ctx, cfg, loc.Query().Get("state"), loc.Query().Get("code"))
		if err != nil {
			t.Fatalf("CompleteDiscoveredOIDCFlow(%s): %v", alg, err)
		}
		if cbRes.LoginResult == nil || cbRes.LoginResult.Stage != StageAuthenticated {
			t.Fatalf("expected authenticated stage for %s", alg)
		}
		if cbRes.ReturnURL != "/deployments" {
			t.Fatalf("expected return URL /deployments, got %q", cbRes.ReturnURL)
		}

		decision, err := EvaluateOIDCJITRoleMapping(cbRes.Claims, OIDCJITRolePolicy{
			RequireVerifiedEmail: true,
			AllowedEmailDomains:  []string{"acme-corp.example"},
			GroupRoleMap: map[string]string{
				"developers": "developer",
				"sre-admins": "admin",
			},
			DefaultRole: "viewer",
		})
		if err != nil {
			t.Fatalf("EvaluateOIDCJITRoleMapping(%s): %v", alg, err)
		}
		if decision.AssignedRole != "admin" || decision.MatchedGroup != "sre-admins" {
			t.Fatalf("expected highest-precedence role admin from sre-admins, got %+v", decision)
		}
	}

	// Domain rejection check
	_, err = EvaluateOIDCJITRoleMapping(&OIDCEnterpriseClaims{
		Subject:       "ext-99",
		Email:         "intruder@other.example",
		EmailVerified: true,
	}, OIDCJITRolePolicy{
		RequireVerifiedEmail: true,
		AllowedEmailDomains:  []string{"acme-corp.example"},
		DefaultRole:          "viewer",
	})
	if !errors.Is(err, ErrOIDCEmailDomainRejected) {
		t.Fatalf("expected ErrOIDCEmailDomainRejected, got %v", err)
	}
}
