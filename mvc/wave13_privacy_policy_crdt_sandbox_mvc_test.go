package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestWave13MVCComposition(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave13MVC",
		"APP_SECRET": "wave13-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	b := app.RegisterWave13PrivacyGatekeeperCRDTAndSandboxRuntime(nil, nil, nil, nil)

	// 1. Privacy pipeline via MVC operation
	_, err = b.Privacy.SetPolicy(privacy.DefaultPIIRedactionPolicy("org_mvc"))
	if err != nil {
		t.Fatalf("Privacy.SetPolicy: %v", err)
	}
	resPriv, err := app.ExecuteOperation(context.Background(), "wave13.privacy.scrub", map[string]any{
		"scope_id":     "org_mvc",
		"payload":      "login email=ops@rawgo.dev token=Bearer sk_live_1234567890abcdef",
		"raw_metric":   50.0,
		"cohort_count": 10,
	})
	if err != nil {
		t.Fatalf("wave13.privacy.scrub: %v", err)
	}
	rcpt := resPriv.(privacy.RedactionReceipt)
	if rcpt.TotalRedactions < 2 || !b.Privacy.VerifyReceipt(rcpt) {
		t.Fatalf("unexpected MVC privacy receipt: %+v", rcpt)
	}

	// 2. Datalog Admission Gatekeeper via MVC operation
	_, err = b.Gatekeeper.InstallBundle("org_mvc", policy.Bundle{ID: "mvc_bndl", Version: "v1"})
	if err != nil {
		t.Fatalf("Gatekeeper.InstallBundle: %v", err)
	}
	resPol, err := app.ExecuteOperation(context.Background(), "wave13.policy.admit", map[string]any{
		"scope_id": "org_mvc",
		"spec": policy.AdmissionWorkloadSpec{
			Subject:            "admin@rawgo.dev",
			Action:             "deploy",
			Resource:           "env:production/core",
			ActorRole:          "admin",
			EnvironmentKind:    "production",
			HasPQCSignature:    true,
			EnclavePCRVerified: true,
		},
	})
	if err != nil {
		t.Fatalf("wave13.policy.admit: %v", err)
	}
	verdict := resPol.(policy.AdmissionVerdict)
	if !verdict.Allowed {
		t.Fatalf("expected admitted verdict, got %+v", verdict)
	}

	// 3. CRDT Edge Mesh via MVC HTTP endpoint
	_, _ = b.CRDTMesh.ApplyMutation(crdt.EdgeMeshMutation{MeshID: "mesh_mvc", ReplicaID: "edge-1", Kind: "set_register", Key: "tls.min", Value: "1.3"})
	_, _ = b.CRDTMesh.EnsureReplica("mesh_mvc", "edge-2", "eu-west")
	_, _ = b.CRDTMesh.SyncAntiEntropy("mesh_mvc")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/crdt/status?mesh_id=mesh_mvc", nil)
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"converged":true`) {
		t.Fatalf("unexpected /_rawgo/crdt/status response: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Behavioral Sandbox via MVC operation
	_, err = b.Sandbox.SetProfile(security.DefaultBehavioralSandboxProfile("srv_mvc"))
	if err != nil {
		t.Fatalf("Sandbox.SetProfile: %v", err)
	}
	resSb, err := app.ExecuteOperation(context.Background(), "wave13.sandbox.audit", map[string]any{
		"scope_id": "srv_mvc",
		"event":    security.BehavioralEvent{WorkloadID: "worker-1", Category: "syscall", Syscall: "bpf"},
	})
	if err != nil {
		t.Fatalf("wave13.sandbox.audit: %v", err)
	}
	sbVerdict := resSb.(security.BehavioralVerdict)
	if sbVerdict.Allowed || !sbVerdict.Quarantined {
		t.Fatalf("expected bpf syscall blocked + quarantined, got %+v", sbVerdict)
	}
}
