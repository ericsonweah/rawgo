package wasm

import (
	"context"
	"testing"
)

func TestComponentCapabilityHostSnapshotsWITAllowlistsAndWASIConfinement(t *testing.T) {
	ctx := context.Background()
	host := NewComponentCapabilityHost()

	// 1. Deploy wit_header_guard with DeterministicRestore=true -> global[0] resets to 0->1 every call & SHA matches!
	sum, err := host.DeploySandbox(WitCapabilitySpec{
		SandboxID:            "sbx_edge_1",
		Name:                 "Tenant Header & Snapshot Filter",
		Preset:               "wit_header_guard",
		AllowedCapabilities:  []string{CapWitHTTPHeadersRW, CapWASIFSPreopenRO},
		GuestRoot:            "/sandbox/org1",
		MaxFuel:              5000,
		MaxMemoryPages:       2,
		DeterministicRestore: true,
	})
	if err != nil {
		t.Fatalf("DeploySandbox: %v", err)
	}
	if sum.BaselineSnapshotSHA == "" {
		t.Fatalf("expected non-empty baseline snapshot SHA-256")
	}

	rc1, _, err := host.InvokeComponent(ctx, "sbx_edge_1", ComponentInvocationInput{RequestPath: "/api/orders", HeaderToken: "allow-ok"})
	if err != nil {
		t.Fatalf("InvokeComponent 1: %v", err)
	}
	rc2, _, err := host.InvokeComponent(ctx, "sbx_edge_1", ComponentInvocationInput{RequestPath: "/api/orders", HeaderToken: "allow-ok"})
	if err != nil {
		t.Fatalf("InvokeComponent 2: %v", err)
	}
	// Because DeterministicRestore=true restored goldenSnap after call 1, call 2 ALSO observes global[0]==1 and identical SHA-256!
	if rc1.Verdict != "allowed" || rc2.GlobalCounterAfter != 1 || rc2.PostRestoreSHA != sum.BaselineSnapshotSHA {
		t.Fatalf("expected deterministic snapshot restore (counter=1, matching SHA), got rc1=%+v rc2=%+v", rc1, rc2)
	}

	// 2. WASI preopen directory traversal escape (`../../etc/shadow`) -> blocked with ENOTCAPABLE (76)!
	rcFS, _, err := host.InvokeComponent(ctx, "sbx_edge_1", ComponentInvocationInput{
		RequestPath: "/api/orders",
		ProbeFSPath: "../../etc/shadow",
	})
	if err != nil {
		t.Fatalf("InvokeComponent FS escape: %v", err)
	}
	if rcFS.Verdict != "denied_fs_escape" || rcFS.WASIPathErrno != 76 {
		t.Fatalf("expected denied_fs_escape with errno 76, got %+v", rcFS)
	}

	// 3. Deploy wit_unauthorized_net WITHOUT CapWitNetOutbound -> denied_capability!
	_, err = host.DeploySandbox(WitCapabilitySpec{
		SandboxID:           "sbx_net_deny",
		Preset:              "wit_unauthorized_net",
		AllowedCapabilities: []string{CapWitHTTPHeadersRW},
		MaxFuel:             5000,
	})
	if err != nil {
		t.Fatalf("DeploySandbox net_deny: %v", err)
	}
	rcNet, _, err := host.InvokeComponent(ctx, "sbx_net_deny", ComponentInvocationInput{RequestPath: "/egress"})
	if err != nil {
		t.Fatalf("InvokeComponent net_deny: %v", err)
	}
	if rcNet.Verdict != "denied_capability" || rcNet.DeniedCapability != CapWitNetOutbound {
		t.Fatalf("expected CapWitNetOutbound denial, got %+v", rcNet)
	}
}
