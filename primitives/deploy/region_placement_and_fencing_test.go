package deploy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func buildMultiRegionTestCluster() []FailureDomainNode {
	regions := []string{"us-east", "us-west", "eu-central"}
	zones := []string{"a", "b"}
	racks := []string{"r1", "r2"}

	var nodes []FailureDomainNode
	seq := 0
	for _, reg := range regions {
		for _, z := range zones {
			for _, rk := range racks {
				seq++
				nodes = append(nodes, FailureDomainNode{
					NodeID:           fmt.Sprintf("node-%s-%s-%s-%02d", reg, z, rk, seq),
					Region:           reg,
					Zone:             fmt.Sprintf("%s-%s", reg, z),
					Rack:             rk,
					CapacityCPU:      16,
					CapacityMemoryMB: 32768,
					UsedCPU:          (seq % 4) * 2,
					UsedMemoryMB:     (seq % 4) * 2048,
					Healthy:          true,
					Cordoned:         false,
					Labels:           map[string]string{"tier": "prod"},
				})
			}
		}
	}
	// Add unhealthy, cordoned, and capacity-exhausted nodes that MUST never be selected.
	nodes = append(nodes,
		FailureDomainNode{
			NodeID:           "node-unhealthy-01",
			Region:           "us-east",
			Zone:             "us-east-a",
			Rack:             "r9",
			CapacityCPU:      64,
			CapacityMemoryMB: 131072,
			Healthy:          false,
		},
		FailureDomainNode{
			NodeID:           "node-cordoned-01",
			Region:           "us-west",
			Zone:             "us-west-a",
			Rack:             "r9",
			CapacityCPU:      64,
			CapacityMemoryMB: 131072,
			Healthy:          true,
			Cordoned:         true,
		},
		FailureDomainNode{
			NodeID:           "node-tight-01",
			Region:           "eu-central",
			Zone:             "eu-central-a",
			Rack:             "r9",
			CapacityCPU:      16,
			CapacityMemoryMB: 32768,
			UsedCPU:          15, // Only 1 CPU free (< RequiredCPUPerReplica=4)
			UsedMemoryMB:     1024,
			Healthy:          true,
		},
	)
	return nodes
}

func TestFailureDomainPlacementDeterministicHierarchicalSpreadAndQuorum(t *testing.T) {
	nodes := buildMultiRegionTestCluster()
	policy := PlacementPolicy{
		ReplicaCount:               5,
		MinDistinctRegions:         3,
		MinDistinctZones:           5,
		MaxReplicasPerZone:         1,
		MaxReplicasPerNode:         1,
		RequireRackSpread:          true,
		RequiredCPUPerReplica:      4,
		RequiredMemoryMBPerReplica: 4096,
		SurviveSingleRegionLoss:    true,
		SurviveSingleZoneLoss:      true,
	}

	plan, err := PlanFailureDomainPlacement(nodes, policy)
	if err != nil {
		t.Fatalf("PlanFailureDomainPlacement: %v", err)
	}
	if len(plan.Assignments) != 5 {
		t.Fatalf("expected 5 assignments, got %d", len(plan.Assignments))
	}
	if plan.QuorumMajority != 3 {
		t.Fatalf("expected QuorumMajority(5) == 3, got %d", plan.QuorumMajority)
	}
	if !plan.QuorumSafeUnderRegionLoss || !plan.QuorumSafeUnderZoneLoss {
		t.Fatalf("expected QuorumSafeUnderRegionLoss and QuorumSafeUnderZoneLoss true, got %+v", plan)
	}
	if plan.MaxRegionFailureBlastRadius != 2 {
		t.Fatalf("expected MaxRegionFailureBlastRadius == 2 for 5 replicas across 3 regions, got %d", plan.MaxRegionFailureBlastRadius)
	}
	if plan.MaxZoneFailureBlastRadius != 1 {
		t.Fatalf("expected MaxZoneFailureBlastRadius == 1, got %d", plan.MaxZoneFailureBlastRadius)
	}
	if len(plan.RegionDistribution) != 3 || len(plan.ZoneDistribution) != 5 {
		t.Fatalf("expected 3 regions and 5 zones, got regions=%v zones=%v", plan.RegionDistribution, plan.ZoneDistribution)
	}

	for _, a := range plan.Assignments {
		if a.NodeID == "node-unhealthy-01" || a.NodeID == "node-cordoned-01" || a.NodeID == "node-tight-01" {
			t.Fatalf("ineligible node %q was selected", a.NodeID)
		}
	}

	// Verify 100% determinism under reversed/permuted input node slice ordering.
	reversed := make([]FailureDomainNode, len(nodes))
	for i := range nodes {
		reversed[i] = nodes[len(nodes)-1-i]
	}
	planRev, err := PlanFailureDomainPlacement(reversed, policy)
	if err != nil {
		t.Fatalf("PlanFailureDomainPlacement(reversed): %v", err)
	}
	for i := range plan.Assignments {
		if plan.Assignments[i] != planRev.Assignments[i] {
			t.Fatalf("non-deterministic assignment at index %d: %+v vs %+v",
				i, plan.Assignments[i], planRev.Assignments[i])
		}
	}
}

func TestFailureDomainPlacementUnsatisfiableDiagnostics(t *testing.T) {
	twoRegionNodes := []FailureDomainNode{
		{NodeID: "n1", Region: "us-east", Zone: "us-east-a", Rack: "r1", CapacityCPU: 8, CapacityMemoryMB: 8192, Healthy: true},
		{NodeID: "n2", Region: "us-east", Zone: "us-east-b", Rack: "r2", CapacityCPU: 8, CapacityMemoryMB: 8192, Healthy: true},
		{NodeID: "n3", Region: "us-west", Zone: "us-west-a", Rack: "r1", CapacityCPU: 8, CapacityMemoryMB: 8192, Healthy: true},
	}

	// 1. SurviveSingleRegionLoss impossible with 3 replicas across only 2 regions (lose region with 2 -> 1 < quorum 2).
	_, err := PlanFailureDomainPlacement(twoRegionNodes, PlacementPolicy{
		ReplicaCount:            3,
		SurviveSingleRegionLoss: true,
	})
	if !errors.Is(err, ErrUnsatisfiablePlacement) {
		t.Fatalf("expected ErrUnsatisfiablePlacement for 2-region quorum loss, got %v", err)
	}

	// 2. MinDistinctRegions exceeds available regions.
	_, err = PlanFailureDomainPlacement(twoRegionNodes, PlacementPolicy{
		ReplicaCount:       3,
		MinDistinctRegions: 3,
	})
	if !errors.Is(err, ErrUnsatisfiablePlacement) {
		t.Fatalf("expected ErrUnsatisfiablePlacement for MinDistinctRegions=3 on 2 regions, got %v", err)
	}

	// 3. RequireRackSpread impossible when 2 nodes share the same zone+rack.
	sameRack := []FailureDomainNode{
		{NodeID: "n1", Region: "r1", Zone: "z1", Rack: "rack-shared", CapacityCPU: 8, CapacityMemoryMB: 8192, Healthy: true},
		{NodeID: "n2", Region: "r1", Zone: "z1", Rack: "rack-shared", CapacityCPU: 8, CapacityMemoryMB: 8192, Healthy: true},
	}
	_, err = PlanFailureDomainPlacement(sameRack, PlacementPolicy{
		ReplicaCount:      2,
		RequireRackSpread: true,
	})
	if !errors.Is(err, ErrUnsatisfiablePlacement) {
		t.Fatalf("expected ErrUnsatisfiablePlacement for shared rack with RequireRackSpread, got %v", err)
	}

	// 4. Insufficient CPU capacity.
	_, err = PlanFailureDomainPlacement(twoRegionNodes, PlacementPolicy{
		ReplicaCount:          2,
		RequiredCPUPerReplica: 32,
	})
	if !errors.Is(err, ErrUnsatisfiablePlacement) {
		t.Fatalf("expected ErrUnsatisfiablePlacement for insufficient CPU, got %v", err)
	}
}

func TestFailureDomainPlacementMinimalMoveRebalancer(t *testing.T) {
	nodes := buildMultiRegionTestCluster()
	policy := PlacementPolicy{
		ReplicaCount:               5,
		MinDistinctRegions:         3,
		MinDistinctZones:           5,
		MaxReplicasPerZone:         1,
		MaxReplicasPerNode:         1,
		RequireRackSpread:          true,
		RequiredCPUPerReplica:      4,
		RequiredMemoryMBPerReplica: 4096,
		SurviveSingleRegionLoss:    true,
		SurviveSingleZoneLoss:      true,
	}

	initialPlan, err := PlanFailureDomainPlacement(nodes, policy)
	if err != nil {
		t.Fatalf("initial PlanFailureDomainPlacement: %v", err)
	}

	// 1. Stable healthy cluster (even if CPU load shifts slightly on another node): 0 moves!
	tweakedNodes := append([]FailureDomainNode(nil), nodes...)
	for i := range tweakedNodes {
		if tweakedNodes[i].NodeID == initialPlan.Assignments[0].NodeID {
			tweakedNodes[i].UsedCPU = 6 // still 6 + 4 = 10 <= 16 healthy capacity!
		}
	}
	stableReb, err := RebalanceFailureDomainPlacement(initialPlan.Assignments, tweakedNodes, policy)
	if err != nil {
		t.Fatalf("RebalanceFailureDomainPlacement(stable): %v", err)
	}
	if len(stableReb.Moves) != 0 || stableReb.PreservedCount != 5 {
		t.Fatalf("expected 0 moves and 5 preserved on healthy placement, got moves=%+v preserved=%d",
			stableReb.Moves, stableReb.PreservedCount)
	}

	// 2. Mark replica[1]'s node unhealthy and cordon replica[3]'s node -> exactly 2 moves, 3 preserved!
	degradedNodes := append([]FailureDomainNode(nil), nodes...)
	unhealthyNodeID := initialPlan.Assignments[1].NodeID
	cordonedNodeID := initialPlan.Assignments[3].NodeID
	for i := range degradedNodes {
		switch degradedNodes[i].NodeID {
		case unhealthyNodeID:
			degradedNodes[i].Healthy = false
		case cordonedNodeID:
			degradedNodes[i].Cordoned = true
		}
	}
	reb, err := RebalanceFailureDomainPlacement(initialPlan.Assignments, degradedNodes, policy)
	if err != nil {
		t.Fatalf("RebalanceFailureDomainPlacement(degraded): %v", err)
	}
	if len(reb.Moves) != 2 || reb.PreservedCount != 3 || reb.EvictedCount != 2 {
		t.Fatalf("expected exactly 2 moves and 3 preserved, got moves=%+v preserved=%d evicted=%d",
			reb.Moves, reb.PreservedCount, reb.EvictedCount)
	}
	if !reb.Plan.QuorumSafeUnderRegionLoss || !reb.Plan.QuorumSafeUnderZoneLoss {
		t.Fatalf("rebalanced plan lost quorum survivability: %+v", reb.Plan)
	}
	for _, a := range reb.Assignments {
		if a.NodeID == unhealthyNodeID || a.NodeID == cordonedNodeID {
			t.Fatalf("rebalanced plan retained degraded node %q", a.NodeID)
		}
	}

	// 3. Anti-affinity skew repair: 3 replicas all piled into us-east when us-west and eu-central are healthy.
	// Rebalancer must preserve 1 healthy us-east replica and migrate ONLY the 2 skewed replicas!
	var usEastNodes []FailureDomainNode
	for _, n := range nodes {
		if n.Region == "us-east" && n.Healthy && !n.Cordoned {
			usEastNodes = append(usEastNodes, n)
		}
	}
	skewedCurrent := []ReplicaAssignment{
		{ReplicaIndex: 0, NodeID: usEastNodes[0].NodeID, Region: usEastNodes[0].Region, Zone: usEastNodes[0].Zone, Rack: usEastNodes[0].Rack},
		{ReplicaIndex: 1, NodeID: usEastNodes[1].NodeID, Region: usEastNodes[1].Region, Zone: usEastNodes[1].Zone, Rack: usEastNodes[1].Rack},
		{ReplicaIndex: 2, NodeID: usEastNodes[2].NodeID, Region: usEastNodes[2].Region, Zone: usEastNodes[2].Zone, Rack: usEastNodes[2].Rack},
	}
	skewPolicy := PlacementPolicy{
		ReplicaCount:            3,
		MinDistinctRegions:      3,
		SurviveSingleRegionLoss: true,
	}
	skewReb, err := RebalanceFailureDomainPlacement(skewedCurrent, nodes, skewPolicy)
	if err != nil {
		t.Fatalf("RebalanceFailureDomainPlacement(skew): %v", err)
	}
	if len(skewReb.Moves) != 2 || skewReb.PreservedCount != 1 {
		t.Fatalf("expected 2 minimal anti-affinity moves and 1 preserved us-east replica, got moves=%+v preserved=%d",
			skewReb.Moves, skewReb.PreservedCount)
	}
	if len(skewReb.Plan.RegionDistribution) != 3 || !skewReb.Plan.QuorumSafeUnderRegionLoss {
		t.Fatalf("expected 3 distinct regions after skew rebalance, got %+v", skewReb.Plan)
	}
}

func TestFencingLeaseMonotonicTokensRenewalAndSplitBrainZombieGuard(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}

	fakeNow := time.Date(2026, 11, 15, 3, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	}
	advanceClock := func(d time.Duration) time.Time {
		clockMu.Lock()
		fakeNow = fakeNow.Add(d)
		cur := fakeNow
		clockMu.Unlock()
		return cur
	}

	coord, err := NewFencingLeaseCoordinator(priv, 10*time.Second)
	if err != nil {
		t.Fatalf("NewFencingLeaseCoordinator: %v", err)
	}
	coord.Now = nowFn

	guard := NewFencedTargetGuard(pub)
	guard.Now = nowFn

	// 1. Holder A acquires initial lease -> FencingToken == 1.
	lease1, err := coord.AcquireLease("shard-primary", "coord-a", 10*time.Second)
	if err != nil {
		t.Fatalf("AcquireLease 1: %v", err)
	}
	if lease1.FencingToken != 1 {
		t.Fatalf("expected FencingToken 1, got %d", lease1.FencingToken)
	}
	if err := guard.ValidateAndAdvance(*lease1, nowFn()); err != nil {
		t.Fatalf("ValidateAndAdvance(lease1): %v", err)
	}
	if guard.HighWaterToken("shard-primary") != 1 {
		t.Fatalf("expected highWaterToken == 1, got %d", guard.HighWaterToken("shard-primary"))
	}

	// 2. Competing holder B is rejected with ErrLeaseHeldByAnother while lease1 is unexpired.
	advanceClock(3 * time.Second)
	if _, err := coord.AcquireLease("shard-primary", "coord-b", 10*time.Second); !errors.Is(err, ErrLeaseHeldByAnother) {
		t.Fatalf("expected ErrLeaseHeldByAnother, got %v", err)
	}

	// 3. Holder A renews lease1 -> keeps FencingToken == 1 with extended ExpiresAt; guard accepts >= highWaterToken.
	renewed1, err := coord.RenewLease("shard-primary", "coord-a", 1, 10*time.Second)
	if err != nil {
		t.Fatalf("RenewLease: %v", err)
	}
	if renewed1.FencingToken != 1 {
		t.Fatalf("expected renewed token 1, got %d", renewed1.FencingToken)
	}
	advanceClock(8 * time.Second) // t0+11s: original lease1 would have expired, renewed1 valid until t0+13s!
	if err := guard.ValidateAndAdvance(*renewed1, nowFn()); err != nil {
		t.Fatalf("ValidateAndAdvance(renewed1): %v", err)
	}
	if err := guard.ValidateAndAdvance(*lease1, nowFn()); !errors.Is(err, ErrFencingLeaseExpired) {
		t.Fatalf("expected original unrenewed lease1 to fail with ErrFencingLeaseExpired at t0+11s, got %v", err)
	}

	// 4. ReleaseLease + re-acquire -> strictly monotonic FencingToken == 2.
	if err := coord.ReleaseLease("shard-primary", "coord-a", 1); err != nil {
		t.Fatalf("ReleaseLease: %v", err)
	}
	lease2, err := coord.AcquireLease("shard-primary", "coord-b", 20*time.Second)
	if err != nil {
		t.Fatalf("AcquireLease 2: %v", err)
	}
	if lease2.FencingToken != 2 {
		t.Fatalf("expected FencingToken 2 after release, got %d", lease2.FencingToken)
	}
	if err := guard.ValidateAndAdvance(*lease2, nowFn()); err != nil {
		t.Fatalf("ValidateAndAdvance(lease2): %v", err)
	}

	// 5. Split-Brain Zombie Leader Scenario:
	// coord-b (lease2, token=2, valid for 20s more!) suffers a GC pause / network partition.
	// Operator invokes ForcePreemptExpiredOrRevoke(..., true) after only 2s, and coord-c acquires token=3!
	advanceClock(2 * time.Second)
	preempted, err := coord.ForcePreemptExpiredOrRevoke("shard-primary", true)
	if err != nil || !preempted {
		t.Fatalf("ForcePreemptExpiredOrRevoke: preempted=%v err=%v", preempted, err)
	}

	lease3, err := coord.AcquireLease("shard-primary", "coord-c", 20*time.Second)
	if err != nil {
		t.Fatalf("AcquireLease 3: %v", err)
	}
	if lease3.FencingToken != 3 {
		t.Fatalf("expected FencingToken 3, got %d", lease3.FencingToken)
	}
	if err := guard.ValidateAndAdvance(*lease3, nowFn()); err != nil {
		t.Fatalf("ValidateAndAdvance(lease3): %v", err)
	}
	if guard.HighWaterToken("shard-primary") != 3 {
		t.Fatalf("expected highWaterToken == 3, got %d", guard.HighWaterToken("shard-primary"))
	}

	// Zombie coord-b wakes up 1s later: lease2 STILL HAS 17 SECONDS BEFORE ITS WALL-CLOCK ExpiresAt!
	// Guard MUST permanently reject lease2 with ErrStaleFencingToken!
	advanceClock(time.Second)
	if !nowFn().Before(lease2.ExpiresAt) {
		t.Fatalf("test setup invariant: expected now (%v) < lease2.ExpiresAt (%v)", nowFn(), lease2.ExpiresAt)
	}
	if err := guard.ValidateAndAdvance(*lease2, nowFn()); !errors.Is(err, ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken for unexpired zombie lease2 (token=2 < 3), got %v", err)
	}

	// 6. Cryptographic tamper detection: mutating FencingToken or HolderID fails with ErrInvalidFencingSignature!
	forged := cloneSignedFencingLease(*lease3)
	forged.FencingToken = 99
	if err := guard.ValidateAndAdvance(forged, nowFn()); !errors.Is(err, ErrInvalidFencingSignature) {
		t.Fatalf("expected ErrInvalidFencingSignature on forged token, got %v", err)
	}
}

func TestFencingLeaseQuorumRolloutCoordinatorIntegration(t *testing.T) {
	bundleDir, bundlePub, _ := synthesizeSignedTestBundle(t, "rawgo-fenced-rollout")
	bundle, err := NewSignedReleaseBundleFromDir(bundleDir, 2, bundlePub)
	if err != nil {
		t.Fatalf("NewSignedReleaseBundleFromDir: %v", err)
	}

	leasePub, leasePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	leaseCoord, err := NewFencingLeaseCoordinator(leasePriv, 30*time.Second)
	if err != nil {
		t.Fatalf("NewFencingLeaseCoordinator: %v", err)
	}
	guard := NewFencedResourceGuard(leasePub)

	// Lease 1 acquired by zombie coordinator 1; Lease 2 acquired after preemption by active coordinator 2.
	lease1, err := leaseCoord.AcquireLease("fleet-rollout", "rollout-coord-1", 30*time.Second)
	if err != nil {
		t.Fatalf("AcquireLease 1: %v", err)
	}
	_, _ = leaseCoord.ForcePreemptExpiredOrRevoke("fleet-rollout", true)
	lease2, err := leaseCoord.AcquireLease("fleet-rollout", "rollout-coord-2", 30*time.Second)
	if err != nil {
		t.Fatalf("AcquireLease 2: %v", err)
	}

	// Scenario A: Coordinator 2 advances guard to token=2 FIRST; Coordinator 1's pre-flight check MUST abort!
	if err := guard.ValidateAndAdvance(*lease2, time.Now().UTC()); err != nil {
		t.Fatalf("guard.ValidateAndAdvance(lease2): %v", err)
	}

	build3WaveShards := func(onWave0Complete func()) ([]ShardTarget, *atomic.Int32) {
		var rollbacksCalled atomic.Int32
		shards := make([]ShardTarget, 3)
		for i := 0; i < 3; i++ {
			idx := i
			sup := NewRollingCanarySupervisor(1, CanaryDriver{
				StartCandidate: func(context.Context, uint64) error { return nil },
				ProbeReadiness: func(context.Context, uint64) error { return nil },
				CommitCutover:  func(context.Context, uint64) error { return nil },
				DrainPrevious:  func(context.Context, uint64) error { return nil },
				AbortCandidate: func(context.Context, uint64, string) error { return nil },
			})
			shards[i] = ShardTarget{
				ShardID:        fmt.Sprintf("shard-%d", i),
				Wave:           i,
				Supervisor:     sup,
				ReadinessProbe: func(context.Context) error { return nil },
				SampleProvider: func(ctx context.Context, shardID string, cand ProcessHandle) ([]CanaryRequestSample, error) {
					if idx == 0 && onWave0Complete != nil {
						onWave0Complete()
					}
					return healthySamples(20, 5*time.Millisecond), nil
				},
				Rollback: func(ctx context.Context, shardID string, restoredGen uint64) error {
					rollbacksCalled.Add(1)
					return nil
				},
			}
		}
		return shards, &rollbacksCalled
	}

	shardsA, _ := build3WaveShards(nil)
	coord1, err := NewQuorumRolloutCoordinator(shardsA, DefaultQuorumRolloutPolicy(3))
	if err != nil {
		t.Fatalf("NewQuorumRolloutCoordinator: %v", err)
	}
	coord1.WithFencingLease(guard, *lease1)

	repA, err := coord1.ExecuteQuorumRollout(context.Background(), bundle)
	if !errors.Is(err, ErrStaleFencingToken) || !errors.Is(err, ErrQuorumRolloutAborted) {
		t.Fatalf("expected ErrStaleFencingToken + ErrQuorumRolloutAborted on pre-flight, got %v", err)
	}
	if repA.SkippedShards != 3 || repA.PromotedShards != 0 {
		t.Fatalf("expected all 3 shards skipped on pre-flight fencing abort, got %+v", repA)
	}

	// Scenario B: Mid-rollout preemption between Wave 0 and Wave 1!
	// Coordinator 2 starts with valid token=2; during Wave 0, Coordinator 3 acquires token=3 and advances guard!
	// Before Wave 1 starts, Coordinator 2 MUST abort with ErrStaleFencingToken without touching Wave 1/2
	// AND without executing zombie rollback mutations!
	shardsB, rbCalledB := build3WaveShards(func() {
		_, _ = leaseCoord.ForcePreemptExpiredOrRevoke("fleet-rollout", true)
		lease3, lErr := leaseCoord.AcquireLease("fleet-rollout", "rollout-coord-3", 30*time.Second)
		if lErr != nil {
			t.Errorf("AcquireLease 3: %v", lErr)
			return
		}
		if vErr := guard.ValidateAndAdvance(*lease3, time.Now().UTC()); vErr != nil {
			t.Errorf("ValidateAndAdvance(lease3): %v", vErr)
		}
	})
	coord2, err := NewQuorumRolloutCoordinator(shardsB, DefaultQuorumRolloutPolicy(3))
	if err != nil {
		t.Fatalf("NewQuorumRolloutCoordinator 2: %v", err)
	}
	coord2.WithFencingLease(guard, *lease2)

	repB, err := coord2.ExecuteQuorumRollout(context.Background(), bundle)
	if !errors.Is(err, ErrStaleFencingToken) || !errors.Is(err, ErrQuorumRolloutAborted) {
		t.Fatalf("expected mid-rollout ErrStaleFencingToken + ErrQuorumRolloutAborted, got %v", err)
	}
	if repB.PromotedShards != 1 || repB.SkippedShards != 2 {
		t.Fatalf("expected Wave 0 promoted (1) and Waves 1-2 skipped (2), got %+v", repB)
	}
	if rbCalledB.Load() != 0 {
		t.Fatalf("fenced zombie coordinator MUST NOT issue rollback mutations, got %d rollback calls", rbCalledB.Load())
	}
}

func BenchmarkPlanFailureDomainPlacement(b *testing.B) {
	nodes := buildMultiRegionTestCluster()
	policy := PlacementPolicy{
		ReplicaCount:               5,
		MinDistinctRegions:         3,
		MinDistinctZones:           5,
		MaxReplicasPerZone:         1,
		MaxReplicasPerNode:         1,
		RequireRackSpread:          true,
		RequiredCPUPerReplica:      4,
		RequiredMemoryMBPerReplica: 4096,
		SurviveSingleRegionLoss:    true,
		SurviveSingleZoneLoss:      true,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := PlanFailureDomainPlacement(nodes, policy); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFencingLeaseAcquireAndVerify(b *testing.B) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	now := time.Date(2026, 11, 15, 3, 0, 0, 0, time.UTC)
	coord, err := NewFencingLeaseCoordinator(priv, 30*time.Second)
	if err != nil {
		b.Fatal(err)
	}
	coord.Now = func() time.Time { return now }
	guard := NewFencedResourceGuard(pub)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lease, aErr := coord.AcquireLease("shard-bench", "holder-1", 30*time.Second)
		if aErr != nil {
			b.Fatal(aErr)
		}
		if vErr := guard.ValidateAndAdvance(*lease, now); vErr != nil {
			b.Fatal(vErr)
		}
	}
}
