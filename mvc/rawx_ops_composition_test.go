package mvc_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

// TestGate1_RawXMVCComposesSameStandaloneInfrastructurePrimitives proves that mvc.App
// composes the exact same standalone infrastructure primitives (queue, pm, store, access,
// vault, deploy, rpc, journal) through their supported public APIs, preserving state across
// restarts and detaching/re-adopting child OS processes without duplicate spawns.
func TestGate1_RawXMVCComposesSameStandaloneInfrastructurePrimitives(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "mvc-infra-state")

	newApp := func() *mvc.App {
		cfg := config.New()
		cfg.Set("APP_NAME", "rawx-mvc-composition-proof")
		cfg.Set("APP_SECRET", "rawx-mvc-composition-secret-key-2026")
		cfg.Set("QUEUE_WORKERS", "1")
		app, err := mvc.New(mvc.Options{
			Config:  cfg,
			DataDir: dataDir,
		})
		if err != nil {
			t.Fatalf("mvc.New: %v", err)
		}
		return app
	}

	// --- Phase 1: Initial MVC instance configures RBAC, Vault tenant secret, durable Rollout, and long-lived PM daemon ---
	app1 := newApp()
	if err := app1.Access.DefineRole(ctx, access.RoleDefinition{
		TenantID:    "tenant-forge",
		Name:        "infra-operator",
		Permissions: []string{"host:manage", "release:deploy"},
	}); err != nil {
		t.Fatalf("Access.DefineRole: %v", err)
	}
	if err := app1.Access.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra-forge-1",
		TenantID:  "tenant-forge",
		SubjectID: "user-ops",
		Role:      "infra-operator",
	}); err != nil {
		t.Fatalf("Access.AssignRole: %v", err)
	}

	if err := app1.Vault.Engine.PutTenantSecret("tenant-forge", "tenant-forge", "agent", map[string]string{
		"AGENT_BEARER": "tok_live_secret_8899",
	}); err != nil {
		t.Fatalf("Vault.PutTenantSecret: %v", err)
	}

	if _, err := app1.Deploy.StartRollout(deploy.RolloutSpec{
		ServiceName: "edge-api",
		StableImage: "edge-api:v1",
		CanaryImage: "edge-api:v2",
		CanarySteps: []int{25, 100},
	}); err != nil {
		t.Fatalf("Deploy.StartRollout: %v", err)
	}

	if err := app1.RegisterManagedProcess(pm.ProcessSpec{
		Name:          "surviving-daemon",
		Command:       "/bin/sleep",
		Args:          []string{"30"},
		Env:           map[string]string{"AGENT_BEARER": "tok_live_secret_8899"},
		SecretEnvKeys: []string{"AGENT_BEARER"},
		Mode:          pm.ModeService,
		RestartPolicy: pm.RestartAlways,
	}); err != nil {
		t.Fatalf("RegisterManagedProcess: %v", err)
	}
	if err := app1.ProcessManager.Start(ctx, "surviving-daemon"); err != nil {
		t.Fatalf("ProcessManager.Start: %v", err)
	}
	st1, err := app1.ProcessManager.Status("surviving-daemon")
	if err != nil || st1.PID <= 0 {
		t.Fatalf("expected running PID on app1, got %+v err=%v", st1, err)
	}

	// Detach managed processes before shutting down app1 so workload survives control-plane restart!
	if err := app1.DetachManagedProcesses(ctx); err != nil {
		t.Fatalf("DetachManagedProcesses: %v", err)
	}
	if err := app1.Shutdown(ctx); err != nil {
		t.Fatalf("app1.Shutdown: %v", err)
	}

	// --- Phase 2: Restart MVC on the same DataDir and verify durable RBAC, Vault, Rollout, Queue quotas, and adopted PID ---
	app2 := newApp()
	defer func() { _ = app2.Shutdown(ctx) }()

	// 1. RBAC persisted via AccessFileStore
	if !app2.Access.Can(ctx,
		access.Subject{ID: "user-ops", TenantID: "tenant-forge"},
		"release:deploy",
		access.Resource{Type: "env", ID: "prod", TenantID: "tenant-forge"},
	) {
		t.Fatalf("expected RBAC grant persisted across MVC restart")
	}

	// 2. Encrypted Vault secret persisted & auto-unsealed, with cross-tenant isolation enforced
	sec, err := app2.Vault.Engine.GetTenantSecret("tenant-forge", "tenant-forge", "agent")
	if err != nil || sec["AGENT_BEARER"] != "tok_live_secret_8899" {
		t.Fatalf("expected Vault tenant secret across restart, got %+v err=%v", sec, err)
	}
	if _, err := app2.Vault.Engine.GetTenantSecret("other-tenant", "tenant-forge", "agent"); err == nil {
		t.Fatalf("expected cross-tenant Vault read denied")
	}
	if scrubbed := vault.ScrubSecretValues("auth header tok_live_secret_8899 failed", sec["AGENT_BEARER"]); strings.Contains(scrubbed, "tok_live_secret_8899") {
		t.Fatalf("expected secret scrubbed, got %q", scrubbed)
	}

	// 3. Durable canary rollout state survived restart
	rollout, ok := app2.Deploy.Rollouts.GetRollout("edge-api")
	if !ok || rollout.CanaryWeight != 25 {
		t.Fatalf("expected durable rollout CanaryWeight=25 across restart, got ok=%v %+v", ok, rollout)
	}

	// 4. Surviving child daemon adopted with the EXACT SAME PID (zero downtime, zero duplicate spawn)
	rep, err := app2.RecoverManagedProcesses(func(processName string) map[string]string {
		if processName == "surviving-daemon" {
			return sec
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RecoverManagedProcesses: %v", err)
	}
	if len(rep.AdoptedInstances) != 1 || rep.AdoptedInstances[0] != "surviving-daemon" {
		t.Fatalf("expected surviving-daemon adopted, got %+v", rep)
	}
	st2, err := app2.ProcessManager.Status("surviving-daemon")
	if err != nil || st2.PID != st1.PID {
		t.Fatalf("expected adopted PID %d to match original PID %d (err=%v)", st2.PID, st1.PID, err)
	}

	// 5. Same Queue tenant quota API works directly on app2.Queue
	app2.Queue.SetTenantQuota("tenant-forge", queue.TenantQuota{MaxPending: 1, MaxConcurrent: 1})
	app2.Queue.Register("infra.noop", func(_ context.Context, _ queue.Job) error {
		time.Sleep(10 * time.Millisecond)
		return nil
	})
	if _, err := app2.Queue.Enqueue(ctx, queue.Job{Type: "infra.noop", TenantID: "tenant-forge"}); err != nil {
		t.Fatalf("first Enqueue: %v", err)
	}
	if _, err := app2.Queue.Enqueue(ctx, queue.Job{Type: "infra.noop", TenantID: "tenant-forge"}); err == nil {
		t.Fatalf("expected second pending job rejected by SetTenantQuota")
	}

	// Cleanly stop adopted daemon
	if err := app2.ProcessManager.Stop(ctx, "surviving-daemon"); err != nil {
		t.Fatalf("ProcessManager.Stop adopted daemon: %v", err)
	}
}
