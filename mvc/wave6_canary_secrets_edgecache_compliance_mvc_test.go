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
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

func TestWave6PlatformOperationsComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave6MVC",
		"APP_SECRET": "wave6-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	v, _ := vault.Open(t.TempDir())
	_, _ = v.Initialize(2, 3)
	_ = v.PutTenantSecret("org_mvc", "org_mvc", "envs/prod/API_KEY", map[string]string{"value": "v1-key"})

	mc := proxy.NewEdgeMicrocache()
	app.RegisterWave6PlatformOperations(v, mc)

	// 1. Progressive canary SLO evaluation via MVC
	decOut, err := app.ExecuteOperation(ctx, "canary_slo.evaluate", map[string]any{
		"policy": resilience.CanarySLOPolicy{
			Steps:           []int{10, 50, 100},
			MinSampleCount:  3,
			MaxErrorRate:    0.05,
			MaxP95LatencyMS: 200,
		},
		"observation": resilience.CanaryObservationWindow{
			CurrentWeightPct: 10,
			TotalRequests:    5,
			ErrorCount:       0,
			LatenciesMS:      []float64{12, 18, 25, 31, 40},
		},
	})
	if err != nil || decOut.(resilience.CanaryGateDecision).NextWeightPct != 50 {
		t.Fatalf("canary_slo.evaluate failed: %+v err=%v", decOut, err)
	}

	// 2. Vault dual-version secret rotation via MVC
	rotOut, err := app.ExecuteOperation(ctx, "vault_secret.rotate_with_grace", map[string]any{
		"tenant_id": "org_mvc",
		"path":      "envs/prod/API_KEY",
		"field":     "value",
		"spec":      vault.SecretRotationSpec{Prefix: "rf_", LengthBytes: 16, GraceTTL: 15 * time.Minute},
		"now":       time.Now().UTC(),
	})
	if err != nil || !rotOut.(vault.RotatedSecretVersion).DualActive {
		t.Fatalf("vault_secret.rotate_with_grace failed: %+v err=%v", rotOut, err)
	}

	// 3. EdgeMicrocache HIT + instant Purge via MVC
	_, err = app.ExecuteOperation(ctx, "edge_cache.configure", map[string]any{
		"host":   "cdn.mvc.test",
		"policy": proxy.EdgeCachePolicy{Enabled: true, FreshTTLSec: 60},
	})
	if err != nil {
		t.Fatalf("edge_cache.configure: %v", err)
	}
	wrapped := mvc.WrapWithEdgeMicrocache(mc, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("cached-payload"))
	}))
	rec1 := httptest.NewRecorder()
	wrapped.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "http://cdn.mvc.test/assets/app", nil))
	rec2 := httptest.NewRecorder()
	wrapped.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "http://cdn.mvc.test/assets/app", nil))
	if rec1.Header().Get("X-RawGo-Cache") != "MISS" || rec2.Header().Get("X-RawGo-Cache") != "HIT" {
		t.Fatalf("expected MISS then HIT, got %q then %q", rec1.Header().Get("X-RawGo-Cache"), rec2.Header().Get("X-RawGo-Cache"))
	}
	purged, err := app.ExecuteOperation(ctx, "edge_cache.purge", map[string]any{"host": "cdn.mvc.test"})
	if err != nil || purged.(int) != 1 {
		t.Fatalf("edge_cache.purge failed: %v err=%v", purged, err)
	}

	// 4. Tamper-evident hash-chained audit checkpoint via MVC
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	e1 := journal.AppendChainedAuditEntry(nil, "ev_1", "org_mvc", "ops@mvc.test", "deploy.cutover", "env:prod", "allow", []byte(`{}`), time.Now().UTC())
	cpOut, err := app.ExecuteOperation(ctx, "audit_chain.sign_checkpoint", map[string]any{
		"tenant_id":   "org_mvc",
		"entries":     []journal.ChainedAuditEntry{e1},
		"key_id":      "k1",
		"private_key": priv,
		"now":         time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("audit_chain.sign_checkpoint: %v", err)
	}
	if err := journal.VerifyAuditCheckpointEd25519(cpOut.(journal.SignedAuditCheckpoint), []journal.ChainedAuditEntry{e1}, pub); err != nil {
		t.Fatalf("VerifyAuditCheckpointEd25519: %v", err)
	}
}
