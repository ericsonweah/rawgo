package access_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/access"
)

func TestBatchDeduplicationFilterAuthorizedIDsAndCLI(t *testing.T) {
	ctx := context.Background()
	eng := access.DefaultEngine()
	if err := eng.DefineRole(ctx, access.RoleDefinition{
		Name:        "billing-admin",
		Permissions: []string{"invoice:read", "invoice:approve"},
	}); err != nil {
		t.Fatalf("DefineRole: %v", err)
	}
	if err := eng.AssignRole(ctx, access.RoleAssignment{
		SubjectID: "usr:cfo",
		Role:      "billing-admin",
	}); err != nil {
		t.Fatalf("AssignRole: %v", err)
	}

	var auditCount int
	engAudited := access.NewEngine(access.Config{
		Store:       eng.Store(),
		EnableCache: true,
		AuditHook: func(_ context.Context, _ access.Decision) {
			auditCount++
		},
	})

	// 10 identical requests in one batch should coalesce to 1 Engine.Evaluate call (1 AuditHook firing)
	// while still populating all 10 output slots accurately.
	reqs := make([]access.Request, 10)
	for i := range reqs {
		reqs[i] = access.Request{
			Subject:  access.Subject{ID: "usr:cfo"},
			Action:   "invoice:approve",
			Resource: access.Resource{Type: "invoice", ID: "inv-2026-01"},
		}
	}
	decs, err := engAudited.EvaluateBatchDeduplicated(ctx, reqs, 4)
	if err != nil || len(decs) != 10 {
		t.Fatalf("EvaluateBatchDeduplicated err=%v len=%d", err, len(decs))
	}
	for i, d := range decs {
		if !d.Allowed {
			t.Fatalf("slot %d expected Allowed=true, got %+v", i, d)
		}
	}
	if auditCount != 1 {
		t.Fatalf("expected 1 deduplicated Evaluate call, got %d", auditCount)
	}

	// FilterAuthorizedIDs over mixed authorized/denied resource grants.
	engScoped := access.DefaultEngine()
	_ = engScoped.GrantPermission(ctx, access.PermissionGrant{
		ID:           "g-1",
		SubjectID:    "usr:contractor",
		Effect:       access.EffectAllow,
		Permission:   "repo:read",
		ResourceType: "repo",
		ResourceID:   "repo-alpha",
	})
	_ = engScoped.GrantPermission(ctx, access.PermissionGrant{
		ID:           "g-2",
		SubjectID:    "usr:contractor",
		Effect:       access.EffectAllow,
		Permission:   "repo:read",
		ResourceType: "repo",
		ResourceID:   "repo-gamma",
	})
	ids, err := engScoped.FilterAuthorizedIDs(ctx, access.Subject{ID: "usr:contractor"}, "repo:read", "repo", []string{"repo-alpha", "repo-beta", "repo-gamma"})
	if err != nil || len(ids) != 2 || ids[0] != "repo-alpha" || ids[1] != "repo-gamma" {
		t.Fatalf("FilterAuthorizedIDs = %v, err=%v", ids, err)
	}

	// Verify RunCLI self-test, check, and bench.
	var out, errBuf bytes.Buffer
	if code := access.RunCLI(ctx, []string{"self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI self-test exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true, got %s", out.String())
	}

	polDoc := access.PolicyDocument{
		Version: "1",
		Rules: []access.PolicyRule{
			{
				ID:            "allow-ops-deploy",
				Effect:        access.EffectAllow,
				Subjects:      []string{"usr:ops"},
				Actions:       []string{"cluster:deploy"},
				ResourceTypes: []string{"cluster"},
			},
		},
	}
	polBytes, _ := json.Marshal(polDoc)
	polFile := filepath.Join(t.TempDir(), "policy.json")
	_ = os.WriteFile(polFile, polBytes, 0o600)

	out.Reset()
	errBuf.Reset()
	if code := access.RunCLI(ctx, []string{
		"check",
		"--policy", polFile,
		"--subject", "usr:ops",
		"--action", "cluster:deploy",
		"--resource", "cluster:prod",
		"--json",
	}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI check allow exit=%d stderr=%s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := access.RunCLI(ctx, []string{
		"check",
		"--policy", polFile,
		"--subject", "usr:guest",
		"--action", "cluster:deploy",
		"--resource", "cluster:prod",
		"--json",
	}, &out, &errBuf); code != 1 {
		t.Fatalf("RunCLI check deny expected exit=1, got %d", code)
	}

	out.Reset()
	errBuf.Reset()
	if code := access.RunCLI(ctx, []string{"bench", "--ops", "4000", "--workers", "4", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI bench exit=%d stderr=%s", code, errBuf.String())
	}
}
