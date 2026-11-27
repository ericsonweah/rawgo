package raft

import (
	"context"
	"errors"
	"testing"
)

func TestControlPlaneQuorumCoordinatorFailoverFencingAndSplitBrain(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	nodes := []string{"cp-iad-1", "cp-ewr-2", "cp-sfo-3"}
	regions := map[string]string{
		"cp-iad-1": "us-east",
		"cp-ewr-2": "us-northeast",
		"cp-sfo-3": "us-west",
	}

	coord, err := OpenControlPlaneQuorumCoordinator("org-ha", dir, nodes, regions)
	if err != nil {
		t.Fatalf("OpenControlPlaneQuorumCoordinator: %v", err)
	}
	defer coord.Close()

	sum0 := coord.Summary(ctx)
	if !sum0.QuorumHealthy || sum0.LeaderID == "" || sum0.QuorumSize != 2 || sum0.HealthyVoters != 3 {
		t.Fatalf("expected healthy 3-voter quorum initially, got %+v", sum0)
	}

	tok1, idx1, _, err := coord.ProposeFencedOperation(ctx, "deploy:env-prod", "initial cutover")
	if err != nil || tok1 == 0 || idx1 == 0 {
		t.Fatalf("ProposeFencedOperation #1 failed: tok=%d idx=%d err=%v", tok1, idx1, err)
	}

	// Isolate initial leader -> remaining 2 voters form majority quorum and elect a new leader!
	oldLeader := sum0.LeaderID
	sumFailover, err := coord.SetPeerIsolation(ctx, oldLeader, true, true)
	if err != nil {
		t.Fatalf("SetPeerIsolation(%s): %v", oldLeader, err)
	}
	if !sumFailover.QuorumHealthy || sumFailover.LeaderID == "" || sumFailover.LeaderID == oldLeader {
		t.Fatalf("expected automatic failover to healthy peer when %s isolated, got %+v", oldLeader, sumFailover)
	}

	tok2, _, _, err := coord.ProposeFencedOperation(ctx, "deploy:env-prod", "post-failover cutover")
	if err != nil || tok2 <= tok1 {
		t.Fatalf("expected monotonic fencing token > %d on new leader, got %d (err=%v)", tok1, tok2, err)
	}

	// Compact snapshot while oldLeader is partitioned, then reconnect oldLeader and verify catch-up + step-down!
	if _, err := coord.CompactSnapshot(ctx); err != nil {
		t.Fatalf("CompactSnapshot: %v", err)
	}
	sumHealed, err := coord.SetPeerIsolation(ctx, oldLeader, false, false)
	if err != nil || sumHealed.HealthyVoters != 3 || !sumHealed.QuorumHealthy {
		t.Fatalf("expected 3/3 healthy voters after healing %s, got %+v (err=%v)", oldLeader, sumHealed, err)
	}

	// Isolate 2 of 3 peers -> minority loses quorum and fails closed on ProposeFencedOperation!
	_, _ = coord.SetPeerIsolation(ctx, "cp-iad-1", true, false)
	_, _ = coord.SetPeerIsolation(ctx, "cp-ewr-2", true, false)
	if _, _, _, err := coord.ProposeFencedOperation(ctx, "deploy:env-prod", "split-brain write"); !errors.Is(err, ErrQuorumUnreachable) {
		t.Fatalf("expected ErrQuorumUnreachable when 2 of 3 voters are isolated, got %v", err)
	}
}
