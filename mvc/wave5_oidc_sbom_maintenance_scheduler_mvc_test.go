package mvc_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

func TestWave5PlatformOperationsComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave5MVC",
		"APP_SECRET": "wave5-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	authSvc, err := auth.NewAuthenticator(auth.Config{
		Store:                auth.NewMemoryStore(),
		AllowedRedirectHosts: []string{"console.test"},
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	shield := proxy.NewEdgeShield()
	app.RegisterWave5PlatformOperations(authSvc, shield)

	// 1. OIDC discovery + JIT mapping via MVC
	idp, err := auth.StartTestOIDCProvider("mvc-client", "mvc-secret", auth.TestOIDCUserIdentity{
		Subject:       "sub-1",
		Email:         "grace@hopper.example",
		EmailVerified: true,
		Groups:        []string{"platform-owners"},
	})
	if err != nil {
		t.Fatalf("StartTestOIDCProvider: %v", err)
	}
	defer idp.Close()

	beginOut, err := app.ExecuteOperation(ctx, "oidc_sso.begin", map[string]any{
		"config": auth.DiscoveredOIDCFlowConfig{
			ProviderName: "hopper-idp",
			IssuerURL:    idp.IssuerURL(),
			ClientID:     "mvc-client",
			ClientSecret: "mvc-secret",
			RedirectURL:  "https://console.test/callback",
		},
		"tenant_id":  "org_1",
		"return_url": "/overview",
	})
	if err != nil || beginOut.(*auth.OIDCAuthRequest).AuthorizationURL == "" {
		t.Fatalf("oidc_sso.begin failed: out=%+v err=%v", beginOut, err)
	}

	jitOut, err := app.ExecuteOperation(ctx, "oidc_sso.evaluate_jit", map[string]any{
		"claims": &auth.OIDCEnterpriseClaims{
			Email:         "grace@hopper.example",
			EmailVerified: true,
			Groups:        []string{"platform-owners"},
		},
		"policy": auth.OIDCJITRolePolicy{
			RequireVerifiedEmail: true,
			AllowedEmailDomains:  []string{"hopper.example"},
			GroupRoleMap:         map[string]string{"platform-owners": "owner"},
			DefaultRole:          "viewer",
		},
	})
	if err != nil || jitOut.(auth.OIDCJITDecision).AssignedRole != "owner" {
		t.Fatalf("oidc_sso.evaluate_jit failed: %+v err=%v", jitOut, err)
	}

	// 2. SBOM + SLSA v1.0 DSSE admission gate via MVC
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	digests := map[string]string{"app.tar.gz": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	bundle, err := sbom.BuildReleaseAttestationBundle(
		t.TempDir(), "mvc-app", "v1.0.0", "github.com/ericsonweah/rawgo/",
		digests, "https://rawgo.dev/build/v1", "mvc-builder", "inv-1", "abc1234", "k1", priv,
	)
	if err != nil {
		t.Fatalf("BuildReleaseAttestationBundle: %v", err)
	}
	admOut, err := app.ExecuteOperation(ctx, "sbom.verify_admission", map[string]any{
		"trusted_public_key":       pub,
		"allowed_builders":         []string{"mvc-builder"},
		"require_zero_third_party": true,
		"dsse_envelope":            bundle.DSSEEnvelope,
		"inventory":                bundle.Inventory,
		"artifact_digests":         digests,
	})
	if err != nil || !admOut.(sbom.AdmissionVerdict).Admitted {
		t.Fatalf("sbom.verify_admission failed: %+v err=%v", admOut, err)
	}

	// 3. Maintenance curtain via MVC
	_, err = app.ExecuteOperation(ctx, "maintenance_curtain.configure", map[string]any{
		"host": "maint.example.test",
		"policy": proxy.EdgeShieldPolicy{
			MaintenanceMode:          true,
			MaintenanceTitle:         "Planned Cutover",
			MaintenanceRetryAfterSec: 45,
			MaintenanceBypassCIDRs:   []string{"10.0.0.0/8"},
		},
	})
	if err != nil {
		t.Fatalf("maintenance_curtain.configure: %v", err)
	}
	wrapped := mvc.WrapWithEdgeShield(shield, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://maint.example.test/", nil)
	req.RemoteAddr = "198.51.100.10:4000"
	wrapped.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 maintenance curtain, got %d", rec.Code)
	}

	// 4. Retention policy via MVC
	now := time.Now().UTC()
	retOut, err := app.ExecuteOperation(ctx, "retention.evaluate", map[string]any{
		"now": now,
		"candidates": []scheduler.RetentionCandidate{
			{ID: "b2", Scope: "s1", CreatedAt: now.Add(-1 * time.Hour), Healthy: true},
			{ID: "b1", Scope: "s1", CreatedAt: now.Add(-72 * time.Hour), Healthy: true},
		},
		"policy": scheduler.RetentionPolicy{KeepLastN: 1, MinHealthyKeep: 1},
	})
	if err != nil || len(retOut.(scheduler.RetentionPlan).Prune) != 1 {
		t.Fatalf("retention.evaluate failed: %+v err=%v", retOut, err)
	}
}
