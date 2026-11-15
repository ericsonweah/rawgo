package deploy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type simulatedShardNode struct {
	shardID         string
	wave            int
	servingGen      atomic.Uint64
	startedCount    atomic.Int32
	abortedCount    atomic.Int32
	rollbackCount   atomic.Int32
	inCutover       atomic.Bool
	fleetAvailable  *atomic.Int64
	fleetMinObserve *atomic.Int64
}

func newSimulatedFleet(n int, waves []int, onStart func(idx int, ctx context.Context, gen uint64) error, onProbe func(idx int, ctx context.Context, gen uint64) error) ([]*simulatedShardNode, []*RollingCanarySupervisor, *atomic.Int64, *atomic.Int64) {
	fleetAvail := &atomic.Int64{}
	fleetAvail.Store(int64(n))
	fleetMin := &atomic.Int64{}
	fleetMin.Store(int64(n))

	nodes := make([]*simulatedShardNode, n)
	sups := make([]*RollingCanarySupervisor, n)

	recordMin := func(cur int64) {
		for {
			prev := fleetMin.Load()
			if cur >= prev || fleetMin.CompareAndSwap(prev, cur) {
				return
			}
		}
	}

	for i := 0; i < n; i++ {
		idx := i
		node := &simulatedShardNode{
			shardID:         fmt.Sprintf("shard-%d", idx),
			wave:            waves[idx],
			fleetAvailable:  fleetAvail,
			fleetMinObserve: fleetMin,
		}
		node.servingGen.Store(1)
		nodes[idx] = node

		sups[idx] = NewRollingCanarySupervisor(1, CanaryDriver{
			StartCandidate: func(ctx context.Context, candidateGen uint64) error {
				node.startedCount.Add(1)
				if node.inCutover.CompareAndSwap(false, true) {
					recordMin(fleetAvail.Add(-1))
				}
				if onStart != nil {
					return onStart(idx, ctx, candidateGen)
				}
				return nil
			},
			ProbeReadiness: func(ctx context.Context, candidateGen uint64) error {
				if onProbe != nil {
					return onProbe(idx, ctx, candidateGen)
				}
				return nil
			},
			CommitCutover: func(ctx context.Context, candidateGen uint64) error {
				node.servingGen.Store(candidateGen)
				return nil
			},
			DrainPrevious: func(ctx context.Context, previousGen uint64) error {
				if node.inCutover.CompareAndSwap(true, false) {
					fleetAvail.Add(1)
				}
				return nil
			},
			AbortCandidate: func(ctx context.Context, candidateGen uint64, reason string) error {
				node.abortedCount.Add(1)
				if node.inCutover.CompareAndSwap(true, false) {
					fleetAvail.Add(1)
				}
				return nil
			},
		})
	}
	return nodes, sups, fleetAvail, fleetMin
}

func healthySamples(count int, latency time.Duration) []CanaryRequestSample {
	out := make([]CanaryRequestSample, count)
	for i := 0; i < count; i++ {
		out[i] = CanaryRequestSample{
			Latency:    latency,
			StatusCode: 200,
		}
	}
	return out
}

func TestQuorumRolloutCoordinator5Shards3WavesHappyPath(t *testing.T) {
	if Version != "0.5.0" {
		t.Fatalf("expected deploy.Version == %q, got %q", "0.5.0", Version)
	}

	bundleDir, pubKey, _ := synthesizeSignedTestBundle(t, "rawgo-quorum-fleet")
	bundle, err := NewSignedReleaseBundleFromDir(bundleDir, 2, pubKey)
	if err != nil {
		t.Fatalf("NewSignedReleaseBundleFromDir: %v", err)
	}

	// 5 shards across 3 waves: Wave 0 (1 canary), Wave 1 (2 shards), Wave 2 (2 shards).
	waves := []int{0, 1, 1, 2, 2}
	var waveCompletionMu sync.Mutex
	var waveOrder []int

	nodes, sups, fleetAvail, fleetMin := newSimulatedFleet(5, waves, func(idx int, ctx context.Context, gen uint64) error {
		// Brief overlap inside multi-shard waves to exercise concurrent semaphore & availability tracking.
		time.Sleep(8 * time.Millisecond)
		return nil
	}, nil)

	targets := make([]ShardTarget, 5)
	for i := 0; i < 5; i++ {
		idx := i
		targets[i] = ShardTarget{
			ShardID:    nodes[idx].shardID,
			Wave:       waves[idx],
			Weight:     20,
			Supervisor: sups[idx],
			Candidate: ProcessHandle{
				PID:  1000 + idx,
				Addr: fmt.Sprintf("127.0.0.1:%d", 19000+idx),
			},
			SampleProvider: func(ctx context.Context, shardID string, candidate ProcessHandle) ([]CanaryRequestSample, error) {
				if candidate.ShardID != shardID || candidate.Generation != 2 {
					return nil, fmt.Errorf("unexpected candidate ProcessHandle: %+v", candidate)
				}
				waveCompletionMu.Lock()
				waveOrder = append(waveOrder, waves[idx])
				waveCompletionMu.Unlock()
				return healthySamples(25, 12*time.Millisecond), nil
			},
		}
	}

	slo := DefaultCanarySLOPolicy()
	slo.RequiredHealthyProbes = 2
	slo.ProbeInterval = 0

	coord, err := NewQuorumRolloutCoordinator(targets, QuorumRolloutPolicy{
		MinAvailableQuorum:            3,
		MaxUnavailable:                2,
		SLOPolicy:                     slo,
		RollbackPromotedWavesOnBreach: true,
	})
	if err != nil {
		t.Fatalf("NewQuorumRolloutCoordinator: %v", err)
	}

	report, err := coord.ExecuteRollout(context.Background(), bundle)
	if err != nil {
		t.Fatalf("ExecuteRollout unexpected error: %v", err)
	}

	if report.FleetState != "PROMOTED" {
		t.Fatalf("expected FleetState == PROMOTED, got %q", report.FleetState)
	}
	if report.PromotedShards != 5 || report.RolledBackShards != 0 || report.SkippedShards != 0 {
		t.Fatalf("unexpected shard counts in report: %+v", report)
	}
	if report.MinObservedAvailableShards < 3 {
		t.Fatalf("quorum violated: MinObservedAvailableShards=%d < MinAvailableQuorum=3", report.MinObservedAvailableShards)
	}
	if fleetMin.Load() < 3 {
		t.Fatalf("external availability tracker observed quorum breach: min=%d < 3", fleetMin.Load())
	}
	if fleetAvail.Load() != 5 {
		t.Fatalf("expected all 5 shards available after rollout, got %d", fleetAvail.Load())
	}

	// Verify wave ordering remained strictly monotonic (0 -> 1,1 -> 2,2).
	for i := 1; i < len(waveOrder); i++ {
		if waveOrder[i] < waveOrder[i-1] {
			t.Fatalf("expected non-decreasing wave execution order, got %v", waveOrder)
		}
	}

	// Verify every shard outcome and runtime node promoted cleanly to generation 2.
	for i, out := range report.Outcomes {
		if out.FinalState != ShardStatePromoted || out.ActiveGeneration != 2 || !out.Verdict.Passed {
			t.Fatalf("shard %d unexpected outcome: %+v", i, out)
		}
		if nodes[i].servingGen.Load() != 2 {
			t.Fatalf("shard %d serving generation=%d, want 2", i, nodes[i].servingGen.Load())
		}
	}
}

func TestQuorumRolloutCoordinatorWave1SLOBreachHaltsWave2AndRollsBackWave0(t *testing.T) {
	bundleDir, pubKey, _ := synthesizeSignedTestBundle(t, "rawgo-quorum-rollback")
	bundle, err := NewSignedReleaseBundleFromDir(bundleDir, 2, pubKey)
	if err != nil {
		t.Fatalf("NewSignedReleaseBundleFromDir: %v", err)
	}

	waves := []int{0, 1, 1, 2, 2}
	siblingEnteredProbe := make(chan struct{})
	breachEvaluated := make(chan struct{})

	nodes, sups, fleetAvail, fleetMin := newSimulatedFleet(5, waves, nil, func(idx int, ctx context.Context, gen uint64) error {
		if idx == 2 {
			// Wave 1 sibling ("shard-2") blocks in readiness probing until "shard-1" breaches SLO and cancels waveCtx!
			close(siblingEnteredProbe)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(3 * time.Second):
				return errors.New("timed out waiting for wave cancellation")
			}
		}
		return nil
	})

	targets := make([]ShardTarget, 5)
	for i := 0; i < 5; i++ {
		idx := i
		targets[i] = ShardTarget{
			ShardID:    nodes[idx].shardID,
			Wave:       waves[idx],
			Weight:     20,
			Supervisor: sups[idx],
			SampleProvider: func(ctx context.Context, shardID string, candidate ProcessHandle) ([]CanaryRequestSample, error) {
				if idx == 1 {
					// Wait until Wave 1 sibling ("shard-2") is actively in-flight so cancellation is deterministic.
					<-siblingEnteredProbe
					defer close(breachEvaluated)
					// Breach both P99 latency (450ms > 250ms) and error rate (20% = 2000 bps > 100 bps).
					samples := healthySamples(20, 30*time.Millisecond)
					for k := 0; k < 4; k++ {
						samples[k] = CanaryRequestSample{
							Latency:    450 * time.Millisecond,
							StatusCode: 503,
							IsError:    true,
						}
					}
					return samples, nil
				}
				return healthySamples(25, 10*time.Millisecond), nil
			},
			Rollback: func(ctx context.Context, shardID string, restoredGeneration uint64) error {
				nodes[idx].rollbackCount.Add(1)
				nodes[idx].servingGen.Store(restoredGeneration)
				return nil
			},
		}
	}

	slo := DefaultCanarySLOPolicy()
	slo.RequiredHealthyProbes = 1
	slo.ProbeTimeout = 2 * time.Second

	coord, err := NewQuorumRolloutCoordinator(targets, QuorumRolloutPolicy{
		MinAvailableQuorum:            3,
		MaxUnavailable:                2,
		SLOPolicy:                     slo,
		RollbackPromotedWavesOnBreach: true,
	})
	if err != nil {
		t.Fatalf("NewQuorumRolloutCoordinator: %v", err)
	}

	report, err := coord.ExecuteRollout(context.Background(), bundle)
	if err == nil {
		t.Fatalf("expected ExecuteRollout to abort on Wave 1 SLO breach")
	}
	if !errors.Is(err, ErrQuorumRolloutAborted) {
		t.Fatalf("expected error wrapping ErrQuorumRolloutAborted, got %v", err)
	}
	if !errors.Is(err, ErrCanarySLOBreach) {
		t.Fatalf("expected error wrapping ErrCanarySLOBreach, got %v", err)
	}

	<-breachEvaluated

	if report == nil {
		t.Fatalf("expected non-nil QuorumRolloutReport on aborted rollout")
	}
	if report.FleetState != "ROLLED_BACK" {
		t.Fatalf("expected FleetState == ROLLED_BACK, got %q", report.FleetState)
	}
	if report.BreachedShardID != "shard-1" {
		t.Fatalf("expected BreachedShardID == shard-1, got %q", report.BreachedShardID)
	}
	if report.MinObservedAvailableShards < 3 || fleetMin.Load() < 3 {
		t.Fatalf("quorum violated during breach/rollback: reportMin=%d externalMin=%d",
			report.MinObservedAvailableShards, fleetMin.Load())
	}
	if fleetAvail.Load() != 5 {
		t.Fatalf("expected all 5 shards available after rollback, got %d", fleetAvail.Load())
	}

	// Wave 0 canary ("shard-0") must have promoted initially and then executed fleet-wide rollback to generation 1.
	out0 := report.Outcomes[0]
	if out0.FinalState != ShardStateRolledBack || !out0.RolledBackFromPromoted || out0.ActiveGeneration != 1 {
		t.Fatalf("expected Wave 0 canary to roll back from promoted to gen 1, got %+v", out0)
	}
	if nodes[0].rollbackCount.Load() != 1 {
		t.Fatalf("expected Wave 0 canary Rollback hook invoked once, got %d", nodes[0].rollbackCount.Load())
	}

	// Wave 1 breached shard ("shard-1") and cancelled sibling ("shard-2") must be ROLLED_BACK at generation 1.
	for _, idx := range []int{1, 2} {
		out := report.Outcomes[idx]
		if out.FinalState != ShardStateRolledBack || out.RolledBackFromPromoted || out.ActiveGeneration != 1 {
			t.Fatalf("expected Wave 1 shard-%d ROLLED_BACK (not from promoted) at gen 1, got %+v", idx, out)
		}
		if nodes[idx].abortedCount.Load() != 1 {
			t.Fatalf("expected Wave 1 shard-%d candidate aborted once, got %d", idx, nodes[idx].abortedCount.Load())
		}
	}

	// Wave 2 shards ("shard-3", "shard-4") must be SKIPPED_HALTED and NEVER started.
	for _, idx := range []int{3, 4} {
		out := report.Outcomes[idx]
		if out.FinalState != ShardStateSkippedHalted || out.ActiveGeneration != 1 {
			t.Fatalf("expected Wave 2 shard-%d SKIPPED_HALTED at gen 1, got %+v", idx, out)
		}
		if nodes[idx].startedCount.Load() != 0 {
			t.Fatalf("expected Wave 2 shard-%d startedCount == 0, got %d", idx, nodes[idx].startedCount.Load())
		}
	}

	// Entire 5-shard fleet must converge atomically on generation 1!
	for i := 0; i < 5; i++ {
		if nodes[i].servingGen.Load() != 1 {
			t.Fatalf("shard-%d did not converge back to generation 1: got %d", i, nodes[i].servingGen.Load())
		}
		if sups[i].Snapshot().ActiveGeneration != 1 {
			t.Fatalf("shard-%d supervisor ActiveGeneration=%d, want 1", i, sups[i].Snapshot().ActiveGeneration)
		}
	}
}

func TestQuorumRolloutCoordinatorTamperedBundleRejectedBeforeWave0(t *testing.T) {
	bundleDir, pubKey, _ := synthesizeSignedTestBundle(t, "rawgo-tamper-check")

	// Tamper with a signed systemd unit file inside bundleDir.
	unitPath := filepath.Join(bundleDir, "systemd", "rawgo-tamper-check.service")
	if err := os.WriteFile(unitPath, []byte("[Unit]\nDescription=TAMPERED\n"), 0o644); err != nil {
		t.Fatalf("tamper unit file: %v", err)
	}

	bundle, err := NewSignedReleaseBundleFromDir(bundleDir, 2, pubKey)
	if err != nil {
		t.Fatalf("NewSignedReleaseBundleFromDir: %v", err)
	}

	waves := []int{0, 1, 1, 2, 2}
	nodes, sups, _, _ := newSimulatedFleet(5, waves, nil, nil)
	targets := make([]ShardTarget, 5)
	for i := 0; i < 5; i++ {
		targets[i] = ShardTarget{
			ShardID:    nodes[i].shardID,
			Wave:       waves[i],
			Supervisor: sups[i],
		}
	}

	coord, err := NewQuorumRolloutCoordinator(targets, DefaultQuorumRolloutPolicy(5))
	if err != nil {
		t.Fatalf("NewQuorumRolloutCoordinator: %v", err)
	}

	report, err := coord.ExecuteRollout(context.Background(), bundle)
	if !errors.Is(err, ErrQuorumRolloutAborted) || !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrQuorumRolloutAborted + ErrDigestMismatch, got %v", err)
	}
	if report == nil || report.FleetState != "ROLLED_BACK" || report.SkippedShards != 5 {
		t.Fatalf("unexpected report on tampered bundle: %+v", report)
	}
	for i := 0; i < 5; i++ {
		if nodes[i].startedCount.Load() != 0 {
			t.Fatalf("expected 0 shards touched on tampered bundle; shard-%d startedCount=%d", i, nodes[i].startedCount.Load())
		}
		if sups[i].Snapshot().State != CanaryStateIdle {
			t.Fatalf("expected shard-%d supervisor to remain IDLE, got %q", i, sups[i].Snapshot().State)
		}
	}

	// Also verify wrong Ed25519 public key on an in-memory SignedReleaseBundle fails with ErrInvalidSignature.
	_, signingPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	wrongPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey wrongPub: %v", err)
	}
	memBundle, err := BuildSignedReleaseBundle("rel-2", "rawgo-mem-svc", 2, map[string][]byte{
		"bin/app.meta": []byte("generation=2"),
	}, signingPriv)
	if err != nil {
		t.Fatalf("BuildSignedReleaseBundle: %v", err)
	}
	memBundle.TrustedPublicKey = wrongPub

	_, sigErr := coord.ExecuteRollout(context.Background(), memBundle)
	if !errors.Is(sigErr, ErrQuorumRolloutAborted) || !errors.Is(sigErr, ErrInvalidSignature) {
		t.Fatalf("expected ErrQuorumRolloutAborted + ErrInvalidSignature, got %v", sigErr)
	}
	for i := 0; i < 5; i++ {
		if nodes[i].startedCount.Load() != 0 {
			t.Fatalf("expected 0 shards touched on bad signature; shard-%d startedCount=%d", i, nodes[i].startedCount.Load())
		}
	}
}

func TestQuorumRolloutCoordinatorInvalidPolicyRejectedUpFront(t *testing.T) {
	waves := []int{0, 1, 1, 2, 2}
	nodes, sups, _, _ := newSimulatedFleet(5, waves, nil, nil)
	targets := make([]ShardTarget, 5)
	for i := 0; i < 5; i++ {
		targets[i] = ShardTarget{
			ShardID:    nodes[i].shardID,
			Wave:       waves[i],
			Supervisor: sups[i],
		}
	}

	// 1. MaxUnavailable (3) > N - MinAvailableQuorum (5 - 3 = 2) -> rejected!
	_, err := NewQuorumRolloutCoordinator(targets, QuorumRolloutPolicy{
		MinAvailableQuorum: 3,
		MaxUnavailable:     3,
		SLOPolicy:          DefaultCanarySLOPolicy(),
	})
	if !errors.Is(err, ErrInvalidQuorumPolicy) {
		t.Fatalf("expected ErrInvalidQuorumPolicy when MaxUnavailable > N - MinAvailableQuorum, got %v", err)
	}

	// 2. MinAvailableQuorum == N (5) leaves 0 shards available for cutover -> rejected!
	_, err = NewQuorumRolloutCoordinator(targets, QuorumRolloutPolicy{
		MinAvailableQuorum: 5,
		MaxUnavailable:     1,
		SLOPolicy:          DefaultCanarySLOPolicy(),
	})
	if !errors.Is(err, ErrInvalidQuorumPolicy) {
		t.Fatalf("expected ErrInvalidQuorumPolicy when MinAvailableQuorum == N, got %v", err)
	}

	// 3. Empty shard list -> rejected!
	_, err = NewQuorumRolloutCoordinator(nil, DefaultQuorumRolloutPolicy(5))
	if !errors.Is(err, ErrInvalidQuorumPolicy) {
		t.Fatalf("expected ErrInvalidQuorumPolicy on empty shard list, got %v", err)
	}

	// 4. Duplicate ShardID -> rejected!
	dupTargets := append([]ShardTarget(nil), targets...)
	dupTargets[4].ShardID = dupTargets[0].ShardID
	_, err = NewQuorumRolloutCoordinator(dupTargets, DefaultQuorumRolloutPolicy(5))
	if !errors.Is(err, ErrInvalidQuorumPolicy) {
		t.Fatalf("expected ErrInvalidQuorumPolicy on duplicate ShardID, got %v", err)
	}
}

func BenchmarkQuorumRolloutCoordinator5Shards(b *testing.B) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.Fatalf("ed25519.GenerateKey: %v", err)
	}

	samples := healthySamples(20, 8*time.Millisecond)
	slo := CanarySLOPolicy{
		RequiredHealthyProbes: 1,
		ProbeTimeout:          time.Second,
		MinObservationSamples: 20,
		MaxErrorRateBps:       100,
		MaxP95Latency:         100 * time.Millisecond,
		MaxP99Latency:         200 * time.Millisecond,
	}

	waves := []int{0, 1, 1, 2, 2}
	sups := make([]*RollingCanarySupervisor, 5)
	targets := make([]ShardTarget, 5)
	for i := 0; i < 5; i++ {
		sups[i] = NewRollingCanarySupervisor(0, CanaryDriver{
			ProbeReadiness: func(ctx context.Context, candidateGen uint64) error { return nil },
		})
		targets[i] = ShardTarget{
			ShardID:    fmt.Sprintf("shard-%d", i),
			Wave:       waves[i],
			Weight:     20,
			Supervisor: sups[i],
			SampleProvider: func(ctx context.Context, shardID string, candidate ProcessHandle) ([]CanaryRequestSample, error) {
				return samples, nil
			},
		}
	}

	coord, err := NewQuorumRolloutCoordinator(targets, QuorumRolloutPolicy{
		MinAvailableQuorum:            3,
		MaxUnavailable:                2,
		SLOPolicy:                     slo,
		RollbackPromotedWavesOnBreach: true,
	})
	if err != nil {
		b.Fatalf("NewQuorumRolloutCoordinator: %v", err)
	}

	baseBundle, err := BuildSignedReleaseBundle("bench-rel", "rawgo-bench-fleet", 1, map[string][]byte{
		"config/service.env": []byte("RAWGO_ENV=production\n"),
	}, priv)
	if err != nil {
		b.Fatalf("BuildSignedReleaseBundle: %v", err)
	}

	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bundle := baseBundle
		bundle.CandidateGeneration = uint64(i + 1)
		report, err := coord.ExecuteRollout(ctx, bundle)
		if err != nil || report.FleetState != "PROMOTED" {
			b.Fatalf("iteration %d failed: err=%v report=%+v", i, err, report)
		}
	}
}
