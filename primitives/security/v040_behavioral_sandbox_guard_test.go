package security

import "testing"

func TestBehavioralSandboxCapabilitiesAndAutoQuarantine(t *testing.T) {
	reg := NewBehavioralSandboxRegistry([]byte("sandbox-test-hmac-key-32bytes!!!"))
	prof := DefaultBehavioralSandboxProfile("srv_prod_01")
	prof.AutoQuarantineOnCritical = true

	m, err := reg.SetProfile(prof)
	if err != nil {
		t.Fatalf("SetProfile failed: %v", err)
	}
	if !m.Enabled || m.Quarantined {
		t.Fatalf("unexpected initial sandbox metrics: %+v", m)
	}

	// 1. Permitted write and port connect
	okWrite := reg.EvaluateEvent("srv_prod_01", BehavioralEvent{
		WorkloadID: "api-worker",
		Category:   "file_write",
		TargetPath: "/tmp/upload-buffer.tmp",
	})
	if !okWrite.Allowed || okWrite.Action != "allowed" {
		t.Fatalf("expected /tmp write allowed, got %+v", okWrite)
	}

	// 2. Non-critical port violation blocks without quarantining
	badPort := reg.EvaluateEvent("srv_prod_01", BehavioralEvent{
		WorkloadID: "api-worker",
		Category:   "net_connect",
		TargetPort: 6667,
	})
	if badPort.Allowed || badPort.Action != "blocked" || badPort.Quarantined {
		t.Fatalf("expected non-critical port 6667 blocked without quarantine, got %+v", badPort)
	}

	// 3. Critical denied syscall (`ptrace`) blocks AND triggers automatic workload quarantine!
	crit := reg.EvaluateEvent("srv_prod_01", BehavioralEvent{
		WorkloadID: "api-worker",
		Category:   "syscall",
		Syscall:    "ptrace",
	})
	if crit.Allowed || crit.Action != "quarantined" || !crit.Quarantined || crit.ReceiptHMAC == "" {
		t.Fatalf("expected ptrace to trigger auto-quarantine, got %+v", crit)
	}

	// 4. Subsequent benign operations are rejected while quarantined until explicitly released.
	locked := reg.EvaluateEvent("srv_prod_01", BehavioralEvent{
		WorkloadID: "api-worker",
		Category:   "file_write",
		TargetPath: "/tmp/after-quarantine.tmp",
	})
	if locked.Allowed || locked.Action != "quarantined" {
		t.Fatalf("expected quarantined workload to reject subsequent operations, got %+v", locked)
	}

	released := reg.ReleaseQuarantine("srv_prod_01", "api-worker")
	if released.Quarantined {
		t.Fatalf("expected quarantine cleared after ReleaseQuarantine: %+v", released)
	}
}
