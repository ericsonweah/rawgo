package discovery

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSelectRendezvousInstances(t *testing.T) {
	top := SelectRendezvousInstances("customer-99", []string{"inst-1", "inst-2", "inst-3"}, 2)
	if len(top) != 2 || top[0] == top[1] {
		t.Fatalf("unexpected HRW top-2 instances: %v", top)
	}
}

func TestSelectRendezvousInstancesTopKDeterminismAndSingleAlloc(t *testing.T) {
	candidates := make([]string, 64)
	for i := range candidates {
		candidates[i] = fmt.Sprintf("orders-node-%03d", i)
	}

	for k := 0; k < 200; k++ {
		key := fmt.Sprintf("tenant-partition-%d", k)
		top1 := SelectRendezvousInstances(key, candidates, 1)
		top3 := SelectRendezvousInstances(key, candidates, 3)
		top3Repeat := SelectRendezvousInstances(key, candidates, 3)

		if len(top1) != 1 || len(top3) != 3 {
			t.Fatalf("unexpected lengths: top1=%d top3=%d", len(top1), len(top3))
		}
		if top1[0] != top3[0] {
			t.Fatalf("key %q topK=1 winner %q != topK=3[0] %q", key, top1[0], top3[0])
		}
		for i := range top3 {
			if top3[i] != top3Repeat[i] {
				t.Fatalf("non-deterministic top3 for %q: %v vs %v", key, top3, top3Repeat)
			}
		}
		if top3[0] == top3[1] || top3[1] == top3[2] || top3[0] == top3[2] {
			t.Fatalf("duplicate instances in top3: %v", top3)
		}
	}

	allocs := testing.AllocsPerRun(1000, func() {
		res := SelectRendezvousInstances("hot-partition-key-42", candidates, 1)
		if len(res) != 1 {
			t.Fatal("expected 1 instance")
		}
	})
	if allocs > 1 {
		t.Fatalf("expected SelectRendezvousInstances topK=1 to perform <= 1 alloc/op, got %.2f", allocs)
	}
}

func TestSelectZoneAwareRendezvousLocalityPreferenceAndBrownoutSpillover(t *testing.T) {
	// 1. Healthy localZone ("us-east-1a"): 3 of 4 local nodes eligible (0.75 >= 0.50).
	// Traffic must remain 100% inside "us-east-1a" and respect relative weights (300 vs 100 vs 100).
	healthyPool := []ZoneEndpointCandidate{
		{ID: "east-a-heavy", Address: "10.0.1.1:8080", Zone: "us-east-1a", Weight: 300, Eligible: true},
		{ID: "east-a-light-1", Address: "10.0.1.2:8080", Zone: "us-east-1a", Weight: 100, Eligible: true},
		{ID: "east-a-light-2", Address: "10.0.1.3:8080", Zone: "us-east-1a", Weight: 100, Eligible: true},
		{ID: "east-a-down", Address: "10.0.1.4:8080", Zone: "us-east-1a", Weight: 100, Eligible: false},
		{ID: "east-b-1", Address: "10.0.2.1:8080", Zone: "us-east-1b", Weight: 200, Eligible: true},
		{ID: "east-c-1", Address: "10.0.3.1:8080", Zone: "us-east-1c", Weight: 200, Eligible: true},
	}

	counts := make(map[string]int)
	for i := 0; i < 2000; i++ {
		key := fmt.Sprintf("order-key-%d", i)
		picked := SelectZoneAwareRendezvous(key, "us-east-1a", healthyPool, 0.5, 1)
		if len(picked) != 1 {
			t.Fatalf("expected 1 selected endpoint, got %d", len(picked))
		}
		if !picked[0].Eligible || picked[0].Zone != "us-east-1a" {
			t.Fatalf("expected healthy local zone us-east-1a endpoint, got %+v", picked[0])
		}
		counts[picked[0].ID]++
	}
	// east-a-heavy has weight 300 / 500 = 60% of local capacity; verify it clearly dominates 100-weight peers.
	if counts["east-a-heavy"] <= counts["east-a-light-1"] || counts["east-a-heavy"] < 950 {
		t.Fatalf("expected weighted Rendezvous to favor east-a-heavy (~1200/2000), got counts=%v", counts)
	}

	// Verify topK=1 allocation bound on SelectZoneAwareRendezvous.
	zoneAllocs := testing.AllocsPerRun(1000, func() {
		res := SelectZoneAwareRendezvous("order-key-99", "us-east-1a", healthyPool, 0.5, 1)
		if len(res) != 1 {
			t.Fatal("expected 1 candidate")
		}
	})
	if zoneAllocs > 1 {
		t.Fatalf("expected SelectZoneAwareRendezvous topK=1 to perform <= 1 alloc/op, got %.2f", zoneAllocs)
	}

	// 2. Zone Brownout ("us-east-1a" drops to 1 of 4 eligible = 0.25 < minLocalHealthyRatio 0.50).
	// Must enter panic spillover across all eligible zones so the lone local survivor is not crushed!
	brownoutPool := []ZoneEndpointCandidate{
		{ID: "east-a-survivor", Address: "10.0.1.1:8080", Zone: "us-east-1a", Weight: 100, Eligible: true},
		{ID: "east-a-down-1", Address: "10.0.1.2:8080", Zone: "us-east-1a", Weight: 100, Eligible: false},
		{ID: "east-a-down-2", Address: "10.0.1.3:8080", Zone: "us-east-1a", Weight: 100, Eligible: false},
		{ID: "east-a-down-3", Address: "10.0.1.4:8080", Zone: "us-east-1a", Weight: 100, Eligible: false},
		{ID: "east-b-1", Address: "10.0.2.1:8080", Zone: "us-east-1b", Weight: 100, Eligible: true},
		{ID: "east-c-1", Address: "10.0.3.1:8080", Zone: "us-east-1c", Weight: 100, Eligible: true},
	}

	zoneHits := make(map[string]int)
	for i := 0; i < 600; i++ {
		key := fmt.Sprintf("order-key-%d", i)
		picked := SelectZoneAwareRendezvous(key, "us-east-1a", brownoutPool, 0.5, 1)
		if len(picked) != 1 || !picked[0].Eligible {
			t.Fatalf("expected 1 eligible endpoint during spillover, got %+v", picked)
		}
		zoneHits[picked[0].Zone]++
	}
	if zoneHits["us-east-1b"] == 0 || zoneHits["us-east-1c"] == 0 || zoneHits["us-east-1a"] == 0 {
		t.Fatalf("expected spillover across all 3 zones during brownout, got zoneHits=%v", zoneHits)
	}

	// Also verify SelectZoneAwareInstances wrapper on Instance records.
	insts := []Instance{
		{InstanceID: "i-local", Zone: "us-east-1a", Weight: 100, Lifecycle: LifecycleActive, Readiness: ReadinessReady, Liveness: LivenessHealthy, Eligible: true, Endpoints: []Endpoint{{Address: "http://10.0.1.1:8080"}}},
		{InstanceID: "i-remote", Zone: "us-east-1b", Weight: 100, Lifecycle: LifecycleActive, Readiness: ReadinessReady, Liveness: LivenessHealthy, Eligible: true, Endpoints: []Endpoint{{Address: "http://10.0.2.1:8080"}}},
	}
	gotInsts := SelectZoneAwareInstances("acct-1", "us-east-1a", insts, 0.5, 1)
	if len(gotInsts) != 1 || gotInsts[0].InstanceID != "i-local" {
		t.Fatalf("expected SelectZoneAwareInstances to pick i-local, got %+v", gotInsts)
	}
}

func TestFileStoreSingleWriterLockFencingAndInspectPersistenceDir(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := DefaultPersistenceConfig(tmpDir)
	cfg.SyncOnWrite = false

	// 1. Acquire exclusive LOCK with first FileStore
	fs1, err := NewFileStore(cfg)
	if err != nil {
		t.Fatalf("NewFileStore 1: %v", err)
	}

	// 2. Concurrent second writer on same directory MUST fail with *Error wrapping ErrStoreLocked & ErrPersistenceFailure
	_, lockErr := NewFileStore(cfg)
	if lockErr == nil {
		t.Fatalf("expected concurrent NewFileStore on locked directory to fail")
	}
	if !errors.Is(lockErr, ErrStoreLocked) {
		t.Fatalf("expected errors.Is(err, ErrStoreLocked), got %v", lockErr)
	}
	if !errors.Is(lockErr, ErrPersistenceFailure) {
		t.Fatalf("expected errors.Is(err, ErrPersistenceFailure), got %v", lockErr)
	}
	var derr *Error
	if !errors.As(lockErr, &derr) || derr.Code != CodePersistenceFailure {
		t.Fatalf("expected *Error with CodePersistenceFailure, got %T (%v)", lockErr, lockErr)
	}

	// 3. Write snapshot + WAL entries, then close fs1 and verify reopening succeeds seamlessly
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	i1 := testInstance("prod", "payments", "pay-1", "http://10.0.1.10:8080")
	i1.ExpiresAt = now.Add(time.Minute)
	i2 := testInstance("prod", "payments", "pay-2", "http://10.0.1.11:8080")
	i2.ExpiresAt = now.Add(time.Minute)

	if err := fs1.SaveSnapshot("reg-lock-01", 3, 12, []Instance{i1, i2}, now); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	i3 := testInstance("prod", "payments", "pay-3", "http://10.0.1.12:8080")
	i3.ExpiresAt = now.Add(time.Minute)
	if err := fs1.AppendUpsert("reg-lock-01", 3, 13, i3); err != nil {
		t.Fatalf("AppendUpsert 1: %v", err)
	}
	if err := fs1.AppendDelete("reg-lock-01", 3, 14, "prod", "payments", "pay-2"); err != nil {
		t.Fatalf("AppendDelete 2: %v", err)
	}

	// Read-only InspectPersistenceDir works even while fs1 holds LOCK!
	liveInsp, err := InspectPersistenceDir(tmpDir)
	if err != nil {
		t.Fatalf("InspectPersistenceDir while open: %v", err)
	}
	if !liveInsp.SnapshotExists || !liveInsp.SnapshotCRCValid || liveInsp.SnapshotEpoch != 3 ||
		liveInsp.SnapshotRevision != 12 || liveInsp.SnapshotInstances != 2 ||
		!liveInsp.WALExists || liveInsp.WALValidRecords != 2 || liveInsp.WALTornTailBytes != 0 {
		t.Fatalf("unexpected live PersistenceInspection: %+v", liveInsp)
	}

	// Close fs1 -> releases LOCK -> reopen fs2 succeeds!
	if err := fs1.Close(); err != nil {
		t.Fatalf("fs1.Close: %v", err)
	}
	fs2, err := NewFileStore(cfg)
	if err != nil {
		t.Fatalf("NewFileStore reopen after Close failed: %v", err)
	}
	if err := fs2.Close(); err != nil {
		t.Fatalf("fs2.Close: %v", err)
	}

	// 4. Inject a 5-byte torn WAL tail and verify offline InspectPersistenceDir reports WALTornTailBytes=5 without mutating WAL
	walPath := filepath.Join(tmpDir, "wal.log")
	wf, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open wal: %v", err)
	}
	_, _ = wf.Write([]byte{0x00, 0x00, 0x01, 0x00, 0xaa})
	_ = wf.Close()

	tornInsp, err := InspectPersistenceDir(tmpDir)
	if err != nil {
		t.Fatalf("InspectPersistenceDir with torn WAL: %v", err)
	}
	if tornInsp.WALValidRecords != 2 || tornInsp.WALTornTailBytes != 5 || tornInsp.WALBytes != liveInsp.WALBytes+5 {
		t.Fatalf("expected 2 valid WAL records and 5 torn tail bytes, got %+v", tornInsp)
	}

	// Corrupt snapshot.json CRC and verify SnapshotCRCValid flips to false
	snapPath := filepath.Join(tmpDir, "snapshot.json")
	rawSnap, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("ReadFile snapshot: %v", err)
	}
	corrupted := bytesReplaceFirst(rawSnap, []byte(`"pay-1"`), []byte(`"pay-X"`))
	if err := os.WriteFile(snapPath, corrupted, 0o600); err != nil {
		t.Fatalf("WriteFile corrupted snapshot: %v", err)
	}
	corruptInsp, err := InspectPersistenceDir(tmpDir)
	if err != nil {
		t.Fatalf("InspectPersistenceDir with corrupt snapshot: %v", err)
	}
	if !corruptInsp.SnapshotExists || corruptInsp.SnapshotCRCValid {
		t.Fatalf("expected SnapshotCRCValid=false on tampered snapshot, got %+v", corruptInsp)
	}
}

func bytesReplaceFirst(b, old, repl []byte) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	for i := 0; i+len(old) <= len(out); i++ {
		match := true
		for j := range old {
			if out[i+j] != old[j] {
				match = false
				break
			}
		}
		if match {
			copy(out[i:i+len(repl)], repl)
			return out
		}
	}
	return out
}

func BenchmarkSelectRendezvousInstancesTop1(b *testing.B) {
	candidates := make([]string, 32)
	for i := range candidates {
		candidates[i] = fmt.Sprintf("node-%02d", i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = SelectRendezvousInstances("customer-account-88412", candidates, 1)
	}
}

func BenchmarkSelectZoneAwareRendezvousTop1(b *testing.B) {
	candidates := make([]ZoneEndpointCandidate, 32)
	zones := []string{"us-east-1a", "us-east-1b", "us-east-1c"}
	for i := range candidates {
		candidates[i] = ZoneEndpointCandidate{
			ID:       fmt.Sprintf("node-%02d", i),
			Address:  fmt.Sprintf("10.0.%d.%d:8080", i%3, i+1),
			Zone:     zones[i%len(zones)],
			Weight:   100,
			Eligible: true,
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = SelectZoneAwareRendezvous("customer-account-88412", "us-east-1a", candidates, 0.5, 1)
	}
}
