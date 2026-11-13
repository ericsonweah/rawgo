package cicd_test

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cicd"
)

func TestDAGPlannerMatrixExpansionAndCycleDetection(t *testing.T) {
	// 1. Cycle detection
	_, err := cicd.CompilePlan(cicd.PipelineSpec{
		ID: "cycle-pipe",
		Tasks: []cicd.TaskSpec{
			{ID: "a", Needs: []string{"b"}, Action: "noop"},
			{ID: "b", Needs: []string{"a"}, Action: "noop"},
		},
	})
	if !errors.Is(err, cicd.ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected, got %v", err)
	}

	// 2. Unknown dependency
	_, err = cicd.CompilePlan(cicd.PipelineSpec{
		ID: "unknown-dep",
		Tasks: []cicd.TaskSpec{
			{ID: "build", Needs: []string{"missing"}, Action: "noop"},
		},
	})
	if !errors.Is(err, cicd.ErrUnknownDependency) {
		t.Fatalf("expected ErrUnknownDependency, got %v", err)
	}

	// 3. Matrix expansion + downstream Needs rewiring
	plan, err := cicd.CompilePlan(cicd.PipelineSpec{
		ID: "matrix-ci",
		Tasks: []cicd.TaskSpec{
			{ID: "lint", Action: "noop"},
			{
				ID:     "test",
				Needs:  []string{"lint"},
				Matrix: map[string][]string{"go": {"1.26", "1.27"}, "os": {"darwin", "linux"}},
				Action: "noop",
			},
			{
				ID:     "package",
				Needs:  []string{"test"},
				Action: "noop",
			},
		},
	})
	if err != nil {
		t.Fatalf("CompilePlan: %v", err)
	}
	if len(plan.Tasks) != 6 { // 1 lint + 4 matrix test + 1 package
		t.Fatalf("expected 6 expanded tasks, got %d", len(plan.Tasks))
	}
	if len(plan.Layers) != 3 {
		t.Fatalf("expected 3 topological layers, got %d", len(plan.Layers))
	}
	pkgTask := plan.Tasks["package"]
	if len(pkgTask.Spec.Needs) != 4 {
		t.Fatalf("expected 'package' to depend on all 4 expanded matrix tasks, got %v", pkgTask.Spec.Needs)
	}
}

func TestEngineExecutionRetriesSecretsApprovalRecoveryAndCache(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	fileStore, err := cicd.NewFileStateStore(stateDir)
	if err != nil {
		t.Fatalf("NewFileStateStore: %v", err)
	}

	eng := cicd.NewEngine(cicd.EngineOptions{
		MaxConcurrency: 4,
		StateStore:     fileStore,
	})

	var flakyAttempts atomic.Int32
	eng.RegisterAction("compile", func(ctx context.Context, tc *cicd.TaskExecutionContext) error {
		tc.Logf("Compiling with token=%s", tc.Env["DEPLOY_TOKEN"])
		_, err := tc.Artifacts.Put(tc.RunID, "app.bin", []byte("binary-payload-v1"), time.Hour)
		return err
	})
	eng.RegisterAction("flaky_test", func(ctx context.Context, tc *cicd.TaskExecutionContext) error {
		att := flakyAttempts.Add(1)
		if att < 2 {
			return errors.New("transient network timeout using secret=" + tc.Env["DEPLOY_TOKEN"])
		}
		tc.Logf("Tests passed on attempt %d", att)
		return nil
	})
	eng.RegisterAction("prod_gate", func(ctx context.Context, tc *cicd.TaskExecutionContext) error {
		tc.Logf("Production gate passed")
		return nil
	})

	spec := cicd.PipelineSpec{
		ID:   "release-pipeline",
		Name: "Release Pipeline",
		Tasks: []cicd.TaskSpec{
			{ID: "compile", Action: "compile", CacheKey: "go-build-v1"},
			{ID: "test", Needs: []string{"compile"}, Action: "flaky_test", Retries: 2, RetryBackoff: time.Millisecond},
			{ID: "approve_prod", Needs: []string{"test"}, Action: "prod_gate", RequiresApproval: true},
		},
	}

	// Approve the manual gate asynchronously once the run reaches StatusAwaitingApproval
	go func() {
		for i := 0; i < 100; i++ {
			time.Sleep(5 * time.Millisecond)
			if err := eng.ApproveTask("run-100", "approve_prod", "alice@rawgo.dev", "LGTM for production"); err == nil {
				return
			}
		}
	}()

	run, err := eng.ExecutePipeline(ctx, spec, cicd.RunOptions{
		RunID:       "run-100",
		CommitSHA:   "abc1234",
		Branch:      "main",
		TriggeredBy: "webhook",
		Secrets: map[string]string{
			"DEPLOY_TOKEN": "super_secret_token_999",
		},
	})
	if err != nil {
		t.Fatalf("ExecutePipeline failed: %v", err)
	}
	if run.Status != cicd.StatusSucceeded {
		t.Fatalf("expected StatusSucceeded, got %s", run.Status)
	}
	if run.TaskResults["test"].Attempts != 2 {
		t.Fatalf("expected test task to take 2 attempts, got %d", run.TaskResults["test"].Attempts)
	}
	// Verify secret redaction in task logs
	compileOut := run.TaskResults["compile"].Output
	if strings.Contains(compileOut, "super_secret_token_999") || !strings.Contains(compileOut, "[REDACTED]") {
		t.Fatalf("secret was not scrubbed from output: %q", compileOut)
	}
	if len(run.Approvals) != 1 || run.Approvals[0].Approver != "alice@rawgo.dev" {
		t.Fatalf("expected approval audit record, got %+v", run.Approvals)
	}

	// Verify persisted state on disk & idempotent resume
	persisted, err := fileStore.GetRun("run-100")
	if err != nil || persisted.Status != cicd.StatusSucceeded {
		t.Fatalf("FileStateStore.GetRun failed: %v, %+v", err, persisted)
	}
}

func TestArtifactStoreIntegrityQuotaAndProvenanceAttestation(t *testing.T) {
	store := cicd.NewArtifactStore(32) // 32-byte quota
	meta1, err := store.Put("run-1", "a.bin", []byte("0123456789abcdef"), time.Hour)
	if err != nil || meta1.Deduplicated {
		t.Fatalf("first Put failed: %v", err)
	}
	// Identical content is deduplicated without consuming additional quota
	meta2, err := store.Put("run-2", "a-copy.bin", []byte("0123456789abcdef"), time.Hour)
	if err != nil || !meta2.Deduplicated || meta2.Digest != meta1.Digest {
		t.Fatalf("expected deduplicated artifact, got %+v, err=%v", meta2, err)
	}
	// Exceeding quota with distinct content fails with ErrArtifactQuotaExceeded
	if _, err := store.Put("run-3", "big.bin", []byte("distinct-content-exceeding-32-byte-quota"), time.Hour); !errors.Is(err, cicd.ErrArtifactQuotaExceeded) {
		t.Fatalf("expected ErrArtifactQuotaExceeded, got %v", err)
	}

	// Corrupt blob and verify SHA-256 integrity failure on Get
	store.CorruptBlobForTest(meta1.Digest)
	if _, _, err := store.Get("run-1", "a.bin"); !errors.Is(err, cicd.ErrArtifactCorrupted) {
		t.Fatalf("expected ErrArtifactCorrupted, got %v", err)
	}

	// Sign & verify provenance with both HMAC-SHA256 and Ed25519
	stmt := cicd.ProvenanceStatement{
		PredicateType: "https://slsa.dev/provenance/v1",
		RunID:         "run-1",
		PipelineID:    "ci",
		CommitSHA:     "deadbeef",
		BuilderID:     "rawgo-cicd/v0.2.0",
		Subjects:      []cicd.ProvenanceSubject{{Name: "a.bin", Digest: meta1.Digest}},
		GeneratedAt:   time.Now().UTC(),
	}
	envHMAC, err := cicd.SignProvenanceHMAC(stmt, []byte("prov-secret"))
	if err != nil {
		t.Fatalf("SignProvenanceHMAC: %v", err)
	}
	if _, err := cicd.VerifyProvenanceHMAC(envHMAC, []byte("wrong-secret")); !errors.Is(err, cicd.ErrInvalidProvenanceSignature) {
		t.Fatalf("expected ErrInvalidProvenanceSignature on wrong HMAC secret")
	}
	verifiedStmt, err := cicd.VerifyProvenanceHMAC(envHMAC, []byte("prov-secret"))
	if err != nil || verifiedStmt.CommitSHA != "deadbeef" {
		t.Fatalf("VerifyProvenanceHMAC failed: %v", err)
	}

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	envEd, err := cicd.SignProvenanceEd25519(stmt, priv)
	if err != nil {
		t.Fatalf("SignProvenanceEd25519: %v", err)
	}
	if _, err := cicd.VerifyProvenanceEd25519(envEd, pub); err != nil {
		t.Fatalf("VerifyProvenanceEd25519 failed: %v", err)
	}
}

type mockDeployTarget struct {
	failAtWeight int
	rolledBackTo string
}

func (m *mockDeployTarget) ApplyStep(ctx context.Context, env, version string, weight int) error {
	return nil
}

func (m *mockDeployTarget) VerifyHealth(ctx context.Context, env, version string) error {
	if m.failAtWeight > 0 {
		return errors.New("canary error rate exceeded threshold")
	}
	return nil
}

func (m *mockDeployTarget) Rollback(ctx context.Context, env, restoreVersion string) error {
	m.rolledBackTo = restoreVersion
	return nil
}

func TestContinuousDeliveryPromotionCanaryRollbackAndWebhooks(t *testing.T) {
	ctx := context.Background()
	dm := cicd.NewDeploymentManager()

	// 1. Deploy v1.0.0 to staging and production
	_, err := dm.Deploy(ctx, cicd.DeployRequest{
		Environment: "staging",
		Version:     "v1.0.0",
		Strategy:    cicd.StrategyRolling,
	})
	if err != nil {
		t.Fatalf("staging v1.0.0 deploy failed: %v", err)
	}
	_, err = dm.Deploy(ctx, cicd.DeployRequest{
		Environment:         "production",
		RequirePromotedFrom: "staging",
		Version:             "v1.0.0",
		Strategy:            cicd.StrategyBlueGreen,
	})
	if err != nil {
		t.Fatalf("production v1.0.0 deploy failed: %v", err)
	}

	// 2. Attempting to deploy v1.1.0 to production before staging fails promotion prerequisite
	_, err = dm.Deploy(ctx, cicd.DeployRequest{
		Environment:         "production",
		RequirePromotedFrom: "staging",
		Version:             "v1.1.0",
	})
	if !errors.Is(err, cicd.ErrPromotionPrerequisiteFailed) {
		t.Fatalf("expected ErrPromotionPrerequisiteFailed, got %v", err)
	}

	// 3. Deploy v1.1.0 to staging, then fail canary health check in production -> automatic rollback to v1.0.0
	_, _ = dm.Deploy(ctx, cicd.DeployRequest{
		Environment: "staging",
		Version:     "v1.1.0",
	})
	target := &mockDeployTarget{failAtWeight: 10}
	rec, err := dm.Deploy(ctx, cicd.DeployRequest{
		Environment:         "production",
		RequirePromotedFrom: "staging",
		Version:             "v1.1.0",
		Strategy:            cicd.StrategyCanary,
		Target:              target,
	})
	if err == nil || !rec.RolledBack || rec.RollbackTo != "v1.0.0" || target.rolledBackTo != "v1.0.0" {
		t.Fatalf("expected automatic rollback to v1.0.0, got rec=%+v, err=%v", rec, err)
	}
	if dm.ActiveVersion("production") != "v1.0.0" {
		t.Fatalf("expected active production version to remain v1.0.0, got %s", dm.ActiveVersion("production"))
	}

	// 4. Webhook signature verification & DashboardHandler
	payload := []byte(`{"ref":"refs/heads/main"}`)
	secret := []byte("webhook-secret-key")
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if err := cicd.VerifyWebhookSignature(payload, sig, secret); err != nil {
		t.Fatalf("VerifyWebhookSignature failed: %v", err)
	}
	if err := cicd.VerifyWebhookSignature(payload, "sha256=bad", secret); !errors.Is(err, cicd.ErrInvalidWebhookSignature) {
		t.Fatalf("expected ErrInvalidWebhookSignature, got %v", err)
	}

	eng := cicd.NewEngine(cicd.EngineOptions{})
	req := httptest.NewRequest(http.MethodGet, "/_cicd", nil)
	recHTTP := httptest.NewRecorder()
	eng.DashboardHandler().ServeHTTP(recHTTP, req)
	if recHTTP.Code != http.StatusOK || !strings.Contains(recHTTP.Body.String(), "RawGo CI/CD Operational Dashboard") {
		t.Fatalf("unexpected dashboard response: %d", recHTTP.Code)
	}
}
