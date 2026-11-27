// Domain MVC Verification Suite: Cloud Infrastructure, Edge Shield, Passkeys, OIDC, Canary SLOs, Vault Rotation & Adaptive WAF.
package mvc_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/anomaly"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/storage"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

func TestMVCACMEHTTP01RouteAndS3VerifiedBackupOperations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave3ACMEAndS3MVC",
		"APP_SECRET": "wave3-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	httpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer httpLn.Close()

	ca, err := acme.StartLocalTestCA(acme.LocalTestCAConfig{
		HTTP01TargetAddr: httpLn.Addr().String(),
	})
	if err != nil {
		t.Fatalf("StartLocalTestCA: %v", err)
	}
	defer ca.Close()

	mgr, err := acme.NewManager(acme.ManagerConfig{
		DirectoryURL:       ca.DirectoryURL(),
		HostPolicy:         acme.AllowDomains("mvc-acme.rawgo.test"),
		PreferredChallenge: acme.ChallengeHTTP01,
	})
	if err != nil {
		t.Fatalf("acme.NewManager: %v", err)
	}
	defer mgr.Shutdown(ctx)

	app.MountACMEHTTP01ChallengeRoute(mgr)
	httpSrv := &http.Server{Handler: app.Router}
	go func() { _ = httpSrv.Serve(httpLn) }()
	defer httpSrv.Close()

	cert, err := mgr.GetOrIssue(ctx, "mvc-acme.rawgo.test")
	if err != nil {
		t.Fatalf("mgr.GetOrIssue via MVC router HTTP-01: %v", err)
	}
	if cert.Leaf == nil || cert.Leaf.Subject.CommonName != "mvc-acme.rawgo.test" {
		t.Fatalf("unexpected cert leaf: %+v", cert.Leaf)
	}

	s3Srv := storage.NewTestS3Server("AKIA_MVC", "SECRET_MVC_SIGV4_2026", "us-east-1")
	defer s3Srv.Close()

	s3Disk, err := storage.NewS3Disk(storage.S3Config{
		Endpoint:              s3Srv.Server.URL,
		Region:                "us-east-1",
		Bucket:                "mvc-backups",
		AccessKeyID:           "AKIA_MVC",
		SecretAccessKey:       "SECRET_MVC_SIGV4_2026",
		UseVirtualHostedStyle: true,
	})
	if err != nil {
		t.Fatalf("storage.NewS3Disk: %v", err)
	}
	app.RegisterS3VerifiedBackupOperations("s3_dr", s3Disk)

	if _, err := app.ExecuteOperation(ctx, "s3_dr.verify", map[string]any{"probe_prefix": "mvc-probes"}); err != nil {
		t.Fatalf("ExecuteOperation(s3_dr.verify): %v", err)
	}
	blob := []byte("mvc-verified-archive-bytes")
	sum := sha256.Sum256(blob)
	sumHex := hex.EncodeToString(sum[:])

	if _, err := app.ExecuteOperation(ctx, "s3_dr.replicate", map[string]any{
		"path":   "snapshots/snap-01.rfdr",
		"data":   blob,
		"sha256": sumHex,
	}); err != nil {
		t.Fatalf("ExecuteOperation(s3_dr.replicate): %v", err)
	}

	fetched, err := app.ExecuteOperation(ctx, "s3_dr.fetch_verified", map[string]any{
		"path":   "snapshots/snap-01.rfdr",
		"sha256": sumHex,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(s3_dr.fetch_verified): %v", err)
	}
	outMap, _ := fetched.(map[string]any)
	gotBytes, _ := outMap["bytes"].([]byte)
	if string(gotBytes) != string(blob) {
		t.Fatalf("unexpected fetched bytes: %q", string(gotBytes))
	}
}

func TestMVCWave4PasskeysShieldOneShotTaskAndOpenMetrics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave4MVC",
		"APP_SECRET": "wave4-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	hasher, err := auth.NewPasswordHasher(auth.PasswordConfig{Algorithm: auth.AlgorithmPBKDF2SHA256, PBKDF2Iterations: 10000})
	if err != nil {
		t.Fatalf("auth.NewPasswordHasher: %v", err)
	}
	authSvc, err := auth.NewAuthenticator(auth.Config{
		Store:  auth.NewMemoryStore(),
		Hasher: hasher,
		WebAuthn: auth.WebAuthnConfig{
			RPID:          "localhost",
			RPDisplayName: "Wave4MVC",
		},
	})
	if err != nil {
		t.Fatalf("auth.NewAuthenticator: %v", err)
	}

	shield := proxy.NewEdgeShield()
	rawTok := "mvc_scrape_secret_token"
	tokSum := sha256.Sum256([]byte(rawTok))
	app.RegisterWave4PlatformOperations(
		authSvc,
		shield,
		observe.ConstantTimeSHA256TokenVerifier([]string{hex.EncodeToString(tokSum[:])}),
	)

	loginOpts, err := app.ExecuteOperation(ctx, "passkeys.begin_login", map[string]any{"conditional": true})
	if err != nil || loginOpts == nil {
		t.Fatalf("passkeys.begin_login: %v", err)
	}

	if _, err := app.ExecuteOperation(ctx, "edge_shield.configure", map[string]any{
		"host": "mvc.local",
		"policy": proxy.EdgeShieldPolicy{
			Enabled:      true,
			BlockSQLiXSS: true,
		},
	}); err != nil {
		t.Fatalf("edge_shield.configure: %v", err)
	}
	protected := mvc.WrapWithEdgeShield(shield, app.Router)
	xssReq := httptest.NewRequest(http.MethodGet, "http://mvc.local/healthz?q=%3Cscript%3Ealert(1)%3C/script%3E", nil)
	xssRec := httptest.NewRecorder()
	protected.ServeHTTP(xssRec, xssReq)
	if xssRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 from EdgeShield, got %d", xssRec.Code)
	}

	if runtime.GOOS != "windows" {
		taskOut, err := app.ExecuteOperation(ctx, "release_task.exec", map[string]any{
			"command": "/bin/sh",
			"args":    []string{"-c", "printf 'mvc-task-ok'"},
			"timeout": 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("release_task.exec: %v", err)
		}
		res := taskOut.(pm.OneShotResult)
		if res.ExitCode != 0 || !strings.Contains(res.Output, "mvc-task-ok") {
			t.Fatalf("unexpected task result: %+v", res)
		}
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("healthy-upstream"))
	}))
	defer upstream.Close()

	if _, err := app.ExecuteOperation(ctx, "uptime_probe.run", map[string]any{
		"target": observe.SyntheticProbeTarget{
			ID:     "mvc_up",
			Kind:   "http",
			Target: upstream.URL,
		},
	}); err != nil {
		t.Fatalf("uptime_probe.run: %v", err)
	}

	mReq := httptest.NewRequest(http.MethodGet, "http://mvc.local/metrics/openmetrics", nil)
	mReq.Header.Set("Authorization", "Bearer "+rawTok)
	mReq.Header.Set("Accept", "application/openmetrics-text")
	mRec := httptest.NewRecorder()
	protected.ServeHTTP(mRec, mReq)
	if mRec.Code != http.StatusOK || !strings.Contains(mRec.Body.String(), "synthetic_probe_up_mvc_up 1") {
		t.Fatalf("unexpected /metrics response %d: %s", mRec.Code, mRec.Body.String())
	}
}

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

func TestWave7AutonomousGovernanceComposition(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave7MVC",
		"APP_SECRET": "wave7-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	flagsEng := feature.NewMemory()
	_ = flagsEng.Upsert(feature.Flag{
		Key:                "edge_fast_checkout",
		Enabled:            true,
		RolloutBasisPoints: 10000,
	})
	poolCoord := discovery.NewHostPoolCoordinator(discovery.PoolCircuitConfig{
		FailureThreshold: 2,
		OpenCooldown:     30 * time.Second,
	})
	now := time.Now().UTC()
	poolCoord.Cordon("srv_maint", "kernel patch", now)

	tsEng := tsdb.NewEngine()
	app.RegisterWave7AutonomousGovernance(flagsEng, poolCoord, tsEng)

	ffOut, err := app.ExecuteOperation(context.Background(), "feature_flags.evaluate_batch", map[string]any{
		"context": feature.EvalContext{SubjectKey: "usr_1"},
	})
	if err != nil {
		t.Fatalf("feature_flags.evaluate_batch: %v", err)
	}
	evals := ffOut.([]feature.EvaluationResult)
	if len(evals) != 1 || !evals[0].Enabled {
		t.Fatalf("expected enabled feature flag, got %+v", evals)
	}

	gvOut, err := app.ExecuteOperation(context.Background(), "guardrail.evaluate_gate", map[string]any{
		"policy": policy.EnvironmentGuardrailPolicy{
			Enabled:             true,
			RequirePeerApproval: true,
			RequiredApprovals:   1,
		},
		"request": policy.GuardrailGateContext{
			Action:      "deploy.trigger",
			InitiatorID: "usr_1",
			Now:         now,
		},
	})
	if err != nil {
		t.Fatalf("guardrail.evaluate_gate: %v", err)
	}
	if gv := gvOut.(policy.GuardrailGateVerdict); gv.Allowed || gv.Status != "pending_peer_approval" {
		t.Fatalf("expected pending_peer_approval, got %+v", gv)
	}

	poolOut, err := app.ExecuteOperation(context.Background(), "host_pool.select_eligible", map[string]any{
		"candidates": []string{"srv_maint", "srv_live"},
		"now":        now,
	})
	if err != nil {
		t.Fatalf("host_pool.select_eligible: %v", err)
	}
	if eligible := poolOut.(map[string]any)["eligible"].([]string); len(eligible) != 1 || eligible[0] != "srv_live" {
		t.Fatalf("expected [srv_live] eligible, got %v", eligible)
	}

	// 4. TSDB + Anomaly Scoring
	var samples []anomaly.MetricSamplePoint
	for i, v := range []float64{12.0, 12.5, 11.8, 12.2, 185.0} {
		samples = append(samples, anomaly.MetricSamplePoint{
			Timestamp: now.Add(time.Duration(i) * time.Minute),
			Value:     v,
		})
	}
	anomOut, err := app.ExecuteOperation(context.Background(), "telemetry.evaluate_anomaly", map[string]any{
		"metric":  "http_p95_ms",
		"samples": samples,
		"z_warn":  3.0,
		"z_crit":  5.0,
	})
	if err != nil {
		t.Fatalf("telemetry.evaluate_anomaly: %v", err)
	}
	if av := anomOut.(anomaly.MetricAnomalyVerdict); !av.IsAnomaly || av.Severity != "critical" {
		t.Fatalf("expected critical anomaly verdict, got %+v", av)
	}
	if tsEng.DetailedStats().SamplesIngested < 1 {
		t.Fatalf("expected TSDB sample ingestion")
	}
}

func TestWave8AutonomousRuntimeComposition(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave8MVC",
		"APP_SECRET": "wave8-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	shadowReg := proxy.NewHostShadowDiffRegistry()
	defer func() { _ = shadowReg.Shutdown(context.Background()) }()
	_ = shadowReg.SetHostPolicy("api.wave8.local", proxy.ShadowDiffPolicy{
		Enabled:       true,
		TargetURL:     "http://127.0.0.1:19999",
		SampleRateBps: 2500,
	})
	cronDisp := scheduler.NewLeasedCronDispatcher(nil)
	app.RegisterWave8AutonomousRuntime(shadowReg, cronDisp)

	now := time.Date(2026, 11, 19, 16, 0, 0, 0, time.UTC)

	smOut, err := app.ExecuteOperation(context.Background(), "shadow_mirror.metrics", map[string]any{
		"host": "api.wave8.local",
	})
	if err != nil {
		t.Fatalf("shadow_mirror.metrics: %v", err)
	}
	if sm := smOut.(proxy.ShadowDiffMetrics); !sm.Enabled || sm.SampleRateBps != 2500 {
		t.Fatalf("unexpected ShadowDiffMetrics: %+v", sm)
	}

	cronOut, err := app.ExecuteOperation(context.Background(), "workload_cron.preview_and_claim", map[string]any{
		"job_id":     "cron_cleanup",
		"expression": "0 * * * *",
		"time_zone":  "UTC",
		"after":      now,
	})
	if err != nil {
		t.Fatalf("workload_cron.preview_and_claim: %v", err)
	}
	cm := cronOut.(map[string]any)
	if !cm["claimed"].(bool) || cm["fencing_token"].(uint64) == 0 {
		t.Fatalf("expected fenced slot claimed, got %+v", cm)
	}

	ca, err := servicemesh.NewMeshTrustCA("wave8.mesh.rawgo", 365*24*time.Hour, now)
	if err != nil {
		t.Fatalf("NewMeshTrustCA: %v", err)
	}
	svidOut, err := app.ExecuteOperation(context.Background(), "mesh_identity.issue_svid", map[string]any{
		"ca":           ca,
		"env_id":       "env_prod",
		"service_slug": "billing-worker",
		"ttl":          24 * time.Hour,
		"now":          now,
	})
	if err != nil {
		t.Fatalf("mesh_identity.issue_svid: %v", err)
	}
	if svid := svidOut.(servicemesh.WorkloadSVID); svid.SPIFFEID != "spiffe://wave8.mesh.rawgo/env/env_prod/svc/billing-worker" {
		t.Fatalf("unexpected SPIFFEID: %q", svid.SPIFFEID)
	}

	finOut, err := app.ExecuteOperation(context.Background(), "finops.evaluate_burn", map[string]any{
		"budget": payment.FinOpsBudgetSpec{MonthlyBudgetMinor: 1000, AlertThresholdPct: 80},
		"rates":  payment.DefaultFinOpsRateCard(payment.USD),
		"usage": []payment.FinOpsUsageRecord{
			{ProjectID: "prj_1", ProjectName: "Platform", EnvID: "env_prod", EnvName: "Production", ComputeHours: 220},
		},
		"now": now,
	})
	if err != nil {
		t.Fatalf("finops.evaluate_burn: %v", err)
	}
	if rep := finOut.(payment.FinOpsBurnReport); !rep.AlertTriggered {
		t.Fatalf("expected FinOps burn alert triggered, got %+v", rep)
	}
}

func TestWave9DefenseAndGovernanceRuntimeComposition(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave9MVC",
		"APP_SECRET": "wave9-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	wafReg := waf.NewHostWAFRegistry()
	wafReg.SetPolicy(waf.HostWAFPolicy{
		Host:                   "mvc.rawgo.test",
		Enabled:                true,
		Mode:                   "enforce",
		ParanoiaScoreThreshold: 40,
		BlockCloudMetadataSSRF: true,
	})
	resReg := resilience.NewHostResilienceRegistry()
	if err := resReg.SetPolicy(resilience.HostResiliencePolicy{
		Host:                "mvc.rawgo.test",
		Enabled:             true,
		MaxInFlight:         8,
		ConsecutiveFailures: 3,
		OpenCooldownMS:      5000,
	}); err != nil {
		t.Fatalf("resReg.SetPolicy: %v", err)
	}

	app.RegisterWave9DefenseAndGovernanceRuntime(wafReg, resReg)

	stack := wafReg.Middleware(resReg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	okReq := httptest.NewRequest(http.MethodGet, "http://mvc.rawgo.test/health", nil)
	okRec := httptest.NewRecorder()
	stack.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on clean request, got %d", okRec.Code)
	}

	badReq := httptest.NewRequest(http.MethodGet, "http://mvc.rawgo.test/fetch?url=http://169.254.169.254/latest/meta-data", nil)
	badRec := httptest.NewRecorder()
	stack.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on SSRF request, got %d", badRec.Code)
	}

	ctx := context.Background()
	wmRaw, err := app.ExecuteOperation(ctx, "edge_waf.metrics", map[string]any{"host": "mvc.rawgo.test"})
	if err != nil {
		t.Fatalf("edge_waf.metrics: %v", err)
	}
	if wm := wmRaw.(waf.HostWAFMetrics); wm.BlockedRequests != 1 || wm.AllowedRequests != 1 {
		t.Fatalf("unexpected WAF metrics via MVC: %+v", wm)
	}

	rmRaw, err := app.ExecuteOperation(ctx, "edge_resilience.metrics", map[string]any{"host": "mvc.rawgo.test"})
	if err != nil {
		t.Fatalf("edge_resilience.metrics: %v", err)
	}
	if rm := rmRaw.(resilience.HostResilienceMetrics); rm.TotalAdmitted != 1 || rm.BreakerState != "closed" {
		t.Fatalf("unexpected resilience metrics via MVC: %+v", rm)
	}

	gateRaw, err := app.ExecuteOperation(ctx, "schema_migration.evaluate_gate", map[string]any{
		"specs": []rawsql.SchemaMigrationSpec{
			{Version: "0001", Name: "init", UpSQL: "CREATE TABLE items (id TEXT PRIMARY KEY);"},
		},
	})
	if err != nil {
		t.Fatalf("schema_migration.evaluate_gate: %v", err)
	}
	if rep := gateRaw.(rawsql.MigrationGateReport); !rep.Ready || len(rep.PendingVersions) != 1 {
		t.Fatalf("unexpected migration gate report: %+v", rep)
	}

	now := time.Date(2026, 11, 19, 17, 15, 0, 0, time.UTC)
	jitRaw, err := app.ExecuteOperation(ctx, "iam_jit.issue_and_verify", map[string]any{
		"spec": iam.JITGrantSpec{
			GrantID:             "jit-mvc-1",
			OrgID:               "org-mvc",
			SubjectUserID:       "usr-1",
			ElevatedRole:        "admin",
			TicketRef:           "OPS-10",
			Justification:       "Verify MVC JIT capability lease signing",
			TTL:                 20 * time.Minute,
			RequirePeerApproval: true,
		},
		"secret":   []byte("mvc-jit-secret-key-0123456789abcd"),
		"approver": "usr-2",
		"now":      now,
	})
	if err != nil {
		t.Fatalf("iam_jit.issue_and_verify: %v", err)
	}
	if lease := jitRaw.(iam.JITSignedLease); lease.Status != "active" || lease.Token == "" {
		t.Fatalf("unexpected JIT lease via MVC: %+v", lease)
	}
}
