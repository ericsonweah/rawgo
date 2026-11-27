package raft

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestV030JointConsensusOnlineExpansion3To5AndShrink5To3RemovingActiveLeader(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cluster := NewCluster([]string{"n1", "n2", "n3"}, Config{
		PreVote:    true,
		RPCTimeout: 250 * time.Millisecond,
	})
	defer cluster.Close()

	n1 := cluster.Nodes["n1"]
	if err := n1.Campaign(ctx); err != nil {
		t.Fatalf("n1 Campaign: %v", err)
	}
	for i := 0; i < 5; i++ {
		k := fmt.Sprintf("init-k-%d", i)
		if _, err := n1.ProposeKV(ctx, k, []byte("val-"+k)); err != nil {
			t.Fatalf("ProposeKV(%s): %v", k, err)
		}
	}

	// Spin up n4 and n5 as non-voting joiners first, register on MemoryTransport, and expand 3 -> 4 -> 5 voters online.
	for _, newID := range []string{"n4", "n5"} {
		nd := NewNode(Config{
			NodeID:     newID,
			Peers:      []string{"n1", "n2", "n3"},
			NonVoter:   true,
			PreVote:    true,
			RPCTimeout: 250 * time.Millisecond,
			Transport:  cluster.Transport,
		})
		cluster.Nodes[newID] = nd
		cluster.NodeOrder = append(cluster.NodeOrder, newID)
		cluster.Transport.Register(nd)
	}

	cfg4, err := n1.AddVoter(ctx, "n4", "")
	if err != nil {
		t.Fatalf("AddVoter(n4): %v", err)
	}
	if cfg4.Joint || !reflect.DeepEqual(cfg4.Voters, []string{"n1", "n2", "n3", "n4"}) {
		t.Fatalf("unexpected 4-voter config: %+v", cfg4)
	}

	cfg5, err := n1.AddVoter(ctx, "n5", "")
	if err != nil {
		t.Fatalf("AddVoter(n5): %v", err)
	}
	if cfg5.Joint || !reflect.DeepEqual(cfg5.Voters, []string{"n1", "n2", "n3", "n4", "n5"}) {
		t.Fatalf("unexpected 5-voter config: %+v", cfg5)
	}

	// Verify both C_old,new (Joint=true) and C_new (Joint=false) config entries exist in the replicated log!
	jointEntries := 0
	finalEntries := 0
	for _, e := range n1.LogEntries() {
		if cc, ok := decodeConfigChangeEntry(e); ok {
			if cc.Joint {
				jointEntries++
			} else {
				finalEntries++
			}
		}
	}
	if jointEntries != 2 || finalEntries != 2 {
		t.Fatalf("expected 2 C_old,new and 2 C_new log entries after two expansions, got joint=%d final=%d", jointEntries, finalEntries)
	}

	// Sync all 5 nodes and verify n4 & n5 caught up with all historical KV writes!
	if ok, err := n1.BroadcastAppendEntries(ctx); err != nil || !ok {
		t.Fatalf("BroadcastAppendEntries on 5-node cluster: ok=%v err=%v", ok, err)
	}
	for _, id := range []string{"n4", "n5"} {
		v, ok := cluster.Nodes[id].DefaultStateMachine().GetKV("init-k-4")
		if !ok || string(v) != "val-init-k-4" {
			t.Fatalf("expanded voter %s missing init-k-4: got=%q ok=%v", id, string(v), ok)
		}
	}

	// Verify 5-node quorum: isolating 2 nodes (n4, n5) still allows 3/5 commits; isolating 3 nodes blocks 2/5 commits.
	cluster.Transport.Isolate("n4")
	cluster.Transport.Isolate("n5")
	if _, err := n1.ProposeKV(ctx, "five-quorum-ok", []byte("3-of-5")); err != nil {
		t.Fatalf("expected 3/5 quorum write to succeed, got %v", err)
	}
	cluster.Transport.Isolate("n3")
	shortCtx, shortCancel := context.WithTimeout(ctx, 120*time.Millisecond)
	_, err = n1.ProposeKV(shortCtx, "five-quorum-blocked", []byte("2-of-5"))
	shortCancel()
	if !errors.Is(err, ErrProposalOutcomeUnknown) {
		t.Fatalf("expected 2/5 minority write to fail quorum, got %v", err)
	}
	cluster.Transport.Heal()
	_, _ = n1.BroadcastAppendEntries(ctx)

	// Shrink 5 -> 4 by removing n5.
	cfgAfterN5, err := n1.RemoveServer(ctx, "n5")
	if err != nil {
		t.Fatalf("RemoveServer(n5): %v", err)
	}
	if !reflect.DeepEqual(cfgAfterN5.Voters, []string{"n1", "n2", "n3", "n4"}) {
		t.Fatalf("unexpected voters after removing n5: %+v", cfgAfterN5)
	}

	// Shrink 4 -> 3 by REMOVING THE ACTIVE LEADER (n1) ITSELF!
	cfg3, err := n1.RemoveServer(ctx, "n1")
	if err != nil {
		t.Fatalf("RemoveServer(active leader n1): %v", err)
	}
	if cfg3.Joint || !reflect.DeepEqual(cfg3.Voters, []string{"n2", "n3", "n4"}) {
		t.Fatalf("unexpected voters after removing active leader n1: %+v", cfg3)
	}

	// Active leader n1 must have stepped down cleanly to Follower upon committing C_new!
	if st := n1.Status(); st.Role != RoleFollower {
		t.Fatalf("expected removed leader n1 to step down to RoleFollower, got %+v", st)
	}
	// Ticking removed node n1 must NEVER trigger an election!
	for i := 0; i < 25; i++ {
		if err := n1.Tick(ctx); err != nil {
			t.Fatalf("n1.Tick: %v", err)
		}
	}
	if n1.Status().Role != RoleFollower {
		t.Fatalf("removed server n1 should remain follower on Tick, got %+v", n1.Status())
	}

	// Elect n2 among the remaining 3 voters {n2, n3, n4} and commit new state.
	n2 := cluster.Nodes["n2"]
	if err := n2.Campaign(ctx); err != nil {
		t.Fatalf("n2 Campaign after n1 removal: %v", err)
	}
	if n2.Status().Role != RoleLeader {
		t.Fatalf("expected n2 to become leader of {n2,n3,n4}, got %+v", n2.Status())
	}
	if _, err := n2.ProposeKV(ctx, "after-leader-removal", []byte("healthy")); err != nil {
		t.Fatalf("ProposeKV on n2 after shrinkage: %v", err)
	}
	_, _ = n2.BroadcastAppendEntries(ctx)
	for _, id := range []string{"n2", "n3", "n4"} {
		v, ok := cluster.Nodes[id].DefaultStateMachine().GetKV("after-leader-removal")
		if !ok || string(v) != "healthy" {
			t.Fatalf("remaining voter %s missing post-shrink write: got=%q ok=%v", id, string(v), ok)
		}
	}
}

func TestV030JointConsensusUncommittedDualMajorityPreventsSplitBrainAndConcurrentChangeRejection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Start C_old = {n1, n2, n3}
	cluster := NewCluster([]string{"n1", "n2", "n3"}, Config{
		PreVote:    false,
		RPCTimeout: 80 * time.Millisecond,
	})
	defer cluster.Close()

	for _, newID := range []string{"n4", "n5"} {
		nd := NewNode(Config{
			NodeID:     newID,
			Peers:      []string{"n1", "n2", "n3"},
			NonVoter:   true,
			RPCTimeout: 80 * time.Millisecond,
			Transport:  cluster.Transport,
		})
		cluster.Nodes[newID] = nd
		cluster.NodeOrder = append(cluster.NodeOrder, newID)
		cluster.Transport.Register(nd)
	}

	n1 := cluster.Nodes["n1"]
	if err := n1.Campaign(ctx); err != nil {
		t.Fatalf("n1 Campaign: %v", err)
	}
	if _, err := n1.ProposeKV(ctx, "seed", []byte("ok")); err != nil {
		t.Fatalf("ProposeKV seed: %v", err)
	}
	_, _ = n1.BroadcastAppendEntries(ctx)

	// Partition {n1, n2} (which IS a 2/3 majority of C_old!) from {n3, n4, n5} (which holds C_new = {n3, n4, n5}).
	cluster.Transport.Partition([]string{"n1", "n2"}, []string{"n3", "n4", "n5"})

	// Propose reconfiguration C_old={n1,n2,n3} -> C_new={n3,n4,n5}.
	// Even though {n1, n2} has a 2/3 majority of C_old, Phase 1 appends C_old,new immediately and
	// MUST require a majority of C_new ({n3, n4, n5}) as well — so it MUST NOT commit!
	reconfCtx, reconfCancel := context.WithTimeout(ctx, 180*time.Millisecond)
	_, err := n1.ProposeMembershipChange(reconfCtx, MembershipChangeRequest{
		Type:   MembershipReconfigure,
		Voters: []string{"n3", "n4", "n5"},
	})
	reconfCancel()
	if !errors.Is(err, ErrProposalOutcomeUnknown) {
		t.Fatalf("expected uncommitted C_old,new to block without C_new majority, got %v", err)
	}

	// Verify C_old,new took effect IMMEDIATELY on both n1 and n2 even though uncommitted!
	if !n1.ClusterConfiguration().Joint || !cluster.Nodes["n2"].ClusterConfiguration().Joint {
		t.Fatalf("expected Joint=true immediately before commit on n1 (%+v) and n2 (%+v)",
			n1.ClusterConfiguration(), cluster.Nodes["n2"].ClusterConfiguration())
	}

	// Concurrent membership change while C_old,new is uncommitted MUST fail with ErrMembershipChangeInProgress!
	if _, err := n1.AddVoter(ctx, "n6", ""); !errors.Is(err, ErrMembershipChangeInProgress) {
		t.Fatalf("expected ErrMembershipChangeInProgress while C_old,new is uncommitted, got %v", err)
	}

	// Now isolate n1 and connect {n2, n3} (2/3 majority of C_old, isolated from {n4, n5}):
	// Because n2 has uncommitted C_old,new in its log, n2 MUST require dual majorities for election too,
	// so {n2, n3} alone CANNOT elect n2!
	cluster.Transport.Heal()
	cluster.Transport.Isolate("n1")
	cluster.Transport.Isolate("n4")
	cluster.Transport.Isolate("n5")

	n2 := cluster.Nodes["n2"]
	electCtx, electCancel := context.WithTimeout(ctx, 150*time.Millisecond)
	_, _ = n2.runElectionRound(electCtx, false)
	electCancel()
	if n2.Status().Role == RoleLeader {
		t.Fatalf("SAFETY VIOLATION: n2 won election with C_old majority {n2,n3} alone while C_old,new was in log!")
	}

	// Reconnect n4 and n5 so {n2, n3, n4, n5} has BOTH majority(C_old)={n2,n3} AND majority(C_new)={n3,n4,n5}:
	// n2 can now win election, commit C_old,new, automatically append & commit C_new={n3,n4,n5}, and step down!
	cluster.Transport.Reconnect("n4")
	cluster.Transport.Reconnect("n5")
	if err := n2.Campaign(ctx); err != nil {
		t.Fatalf("n2 Campaign with dual majority failed: %v", err)
	}
	// After committing noop + C_old,new, completeCommittedJointConfigIfNeeded runs automatically (or on next Broadcast/Tick).
	_, _ = n2.BroadcastAppendEntries(ctx)
	n2.completeCommittedJointConfigIfNeeded(ctx)

	if cfg := cluster.Nodes["n3"].ClusterConfiguration(); cfg.Joint || !reflect.DeepEqual(cfg.Voters, []string{"n3", "n4", "n5"}) {
		t.Fatalf("expected n3 to reach final C_new={n3,n4,n5}, got %+v", cfg)
	}
	if n2.Status().Role != RoleFollower {
		t.Fatalf("expected n2 (not in C_new) to step down to follower after completing Phase 2, got %+v", n2.Status())
	}

	// Also verify uncommitted C_old,new log truncation rollback:
	// n1 still had uncommitted C_old,new at index 3 (term 1) from before it was deposed;
	// when a higher-term leader sends AppendEntries overwriting index 3 with a non-config entry in term 9,
	// n1 truncates the uncommitted C_old,new suffix and rolls its active ClusterConfig back to C_old={n1,n2,n3}!
	if !n1.ClusterConfiguration().Joint {
		t.Fatalf("expected isolated deposed n1 to still hold uncommitted Joint=true before overwrite")
	}
	overwriteResp := n1.HandleAppendEntries(AppendEntriesRequest{
		Term:         9,
		LeaderID:     "n3",
		PrevLogIndex: 2,
		PrevLogTerm:  1,
		Entries: []LogEntry{{
			Index: 3,
			Term:  9,
			Type:  EntryNoop,
		}},
		LeaderCommit: 3,
	})
	if !overwriteResp.Success {
		t.Fatalf("expected overwrite AppendEntries on n1 to succeed, got %+v", overwriteResp)
	}
	if cfgRollback := n1.ClusterConfiguration(); cfgRollback.Joint || !reflect.DeepEqual(cfgRollback.Voters, []string{"n1", "n2", "n3"}) {
		t.Fatalf("expected uncommitted C_old,new truncation on n1 to roll back to C_old={n1,n2,n3}, got %+v", cfgRollback)
	}
}

func TestV030LearnersCatchUpSnapshotAndPromotionWithoutAffectingQuorum(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cluster := NewCluster([]string{"n1", "n2", "n3"}, Config{
		PreVote:    true,
		RPCTimeout: 200 * time.Millisecond,
	})
	defer cluster.Close()

	n1 := cluster.Nodes["n1"]
	if err := n1.Campaign(ctx); err != nil {
		t.Fatalf("n1 Campaign: %v", err)
	}
	for i := 0; i < 12; i++ {
		k := fmt.Sprintf("lk-%02d", i)
		if _, err := n1.ProposeKV(ctx, k, []byte("lv-"+k)); err != nil {
			t.Fatalf("ProposeKV(%s): %v", k, err)
		}
	}
	// Compact snapshot on leader so new learner must catch up via InstallSnapshot + trailing AppendEntries!
	if _, err := n1.TakeSnapshot(2); err != nil {
		t.Fatalf("TakeSnapshot: %v", err)
	}

	learner := NewNode(Config{
		NodeID:     "learner-1",
		Peers:      []string{"n1", "n2", "n3"},
		NonVoter:   true,
		PreVote:    true,
		RPCTimeout: 200 * time.Millisecond,
		Transport:  cluster.Transport,
	})
	cluster.Nodes["learner-1"] = learner
	cluster.NodeOrder = append(cluster.NodeOrder, "learner-1")
	cluster.Transport.Register(learner)

	cfg, err := n1.AddLearner(ctx, "learner-1", "")
	if err != nil {
		t.Fatalf("AddLearner: %v", err)
	}
	if !reflect.DeepEqual(cfg.Learners, []string{"learner-1"}) || !reflect.DeepEqual(cfg.Voters, []string{"n1", "n2", "n3"}) {
		t.Fatalf("unexpected config after AddLearner: %+v", cfg)
	}

	// Learner must have caught up with both snapshot and trailing log entries!
	for _, k := range []string{"lk-00", "lk-05", "lk-11"} {
		v, ok := learner.DefaultStateMachine().GetKV(k)
		if !ok || string(v) != "lv-"+k {
			t.Fatalf("learner-1 missing %s after catch-up: got=%q ok=%v", k, string(v), ok)
		}
	}

	// Learner cannot campaign!
	if err := learner.Campaign(ctx); !errors.Is(err, ErrLearnerCannotCampaign) {
		t.Fatalf("expected ErrLearnerCannotCampaign on learner, got %v", err)
	}

	// Learner must NOT count toward commit quorum: isolate n2 & n3 -> {n1, learner-1} has only 1/3 voters!
	cluster.Transport.Isolate("n2")
	cluster.Transport.Isolate("n3")
	shortCtx, shortCancel := context.WithTimeout(ctx, 120*time.Millisecond)
	_, err = n1.ProposeKV(shortCtx, "learner-not-voter", []byte("nope"))
	shortCancel()
	if !errors.Is(err, ErrProposalOutcomeUnknown) {
		t.Fatalf("SAFETY VIOLATION: n1 + learner-1 committed entry without voter majority! err=%v", err)
	}

	// Reconnect n2 while isolating learner-1 -> {n1, n2} (2/3 voters) commits without blocking on offline learner!
	cluster.Transport.Reconnect("n2")
	cluster.Transport.Isolate("learner-1")
	if _, err := n1.ProposeKV(ctx, "voter-quorum-ok", []byte("yes")); err != nil {
		t.Fatalf("expected {n1,n2} voter majority to succeed while learner isolated, got %v", err)
	}

	// Reconnect learner-1, catch up, and promote learner-1 -> full voter!
	cluster.Transport.Heal()
	_, _ = n1.BroadcastAppendEntries(ctx)

	promotedCfg, err := n1.PromoteLearner(ctx, "learner-1")
	if err != nil {
		t.Fatalf("PromoteLearner: %v", err)
	}
	if len(promotedCfg.Learners) != 0 || !reflect.DeepEqual(promotedCfg.Voters, []string{"learner-1", "n1", "n2", "n3"}) {
		t.Fatalf("unexpected config after PromoteLearner: %+v", promotedCfg)
	}

	// Promoted voter can now campaign and win leadership!
	if err := learner.Campaign(ctx); err != nil {
		t.Fatalf("promoted learner Campaign failed: %v", err)
	}
	if learner.Status().Role != RoleLeader {
		t.Fatalf("expected promoted learner-1 to become leader, got %+v", learner.Status())
	}
}

func TestV030DurableWALAndSnapshotClusterConfigCrashRecoveryOverTCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	const secret = "v030-reconfig-secret"
	rootDir := t.TempDir()
	initIDs := []string{"tcp-1", "tcp-2", "tcp-3"}

	nodes := make(map[string]*Node)
	transports := make(map[string]*TCPTransport)
	addrs := make(map[string]string)

	openTCPMember := func(id string, peers []string, nonVoter bool) {
		nd, err := OpenNode(Config{
			NodeID:     id,
			Peers:      peers,
			NonVoter:   nonVoter,
			DataDir:    filepath.Join(rootDir, id),
			PreVote:    true,
			RPCTimeout: 400 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("OpenNode(%s): %v", id, err)
		}
		tr, err := NewTCPTransport(nd, TCPTransportConfig{
			NodeID:        id,
			ListenAddr:    "127.0.0.1:0",
			ClusterSecret: secret,
		})
		if err != nil {
			t.Fatalf("NewTCPTransport(%s): %v", id, err)
		}
		nodes[id] = nd
		transports[id] = tr
		addrs[id] = tr.Addr()
	}

	for _, id := range initIDs {
		openTCPMember(id, initIDs, false)
	}
	for _, id := range initIDs {
		transports[id].SetPeers(addrs)
		nodes[id].SetTransport(transports[id])
	}

	cleanupAll := func() {
		for _, tr := range transports {
			_ = tr.Close()
		}
		for _, nd := range nodes {
			_ = nd.Close()
		}
	}
	defer cleanupAll()

	leader := nodes["tcp-1"]
	if err := leader.Campaign(ctx); err != nil {
		t.Fatalf("tcp-1 Campaign: %v", err)
	}
	if _, err := leader.ProposeKV(ctx, "durable-before", []byte("v1")); err != nil {
		t.Fatalf("ProposeKV before reconfig: %v", err)
	}

	// Boot tcp-4 (voter candidate) and tcp-L1 (learner) over real TCP sockets!
	openTCPMember("tcp-4", initIDs, true)
	transports["tcp-4"].SetPeers(addrs)
	nodes["tcp-4"].SetTransport(transports["tcp-4"])

	openTCPMember("tcp-L1", initIDs, true)
	transports["tcp-L1"].SetPeers(addrs)
	nodes["tcp-L1"].SetTransport(transports["tcp-L1"])

	// Dynamically add tcp-4 and tcp-L1 WITH their TCP addresses; tcp-2 and tcp-3 learn addresses from Raft log!
	if _, err := leader.AddVoter(ctx, "tcp-4", addrs["tcp-4"]); err != nil {
		t.Fatalf("TCP AddVoter(tcp-4): %v", err)
	}
	if _, err := leader.AddLearner(ctx, "tcp-L1", addrs["tcp-L1"]); err != nil {
		t.Fatalf("TCP AddLearner(tcp-L1): %v", err)
	}
	if _, err := leader.ProposeKV(ctx, "durable-mid", []byte("v2")); err != nil {
		t.Fatalf("ProposeKV mid: %v", err)
	}
	_, _ = leader.BroadcastAppendEntries(ctx)

	// Take a snapshot on tcp-1 and tcp-2 so tcp-1/tcp-2 persist ClusterConfig via SnapshotMetadata,
	// while tcp-3/tcp-4/tcp-L1 persist ClusterConfig via uncompacted WAL EntryConfigChange frames!
	if _, err := nodes["tcp-1"].TakeSnapshot(0); err != nil {
		t.Fatalf("tcp-1 TakeSnapshot: %v", err)
	}
	if _, err := nodes["tcp-2"].TakeSnapshot(0); err != nil {
		t.Fatalf("tcp-2 TakeSnapshot: %v", err)
	}
	if _, err := leader.ProposeKV(ctx, "durable-after-snap", []byte("v3")); err != nil {
		t.Fatalf("ProposeKV after snap: %v", err)
	}
	_, _ = leader.BroadcastAppendEntries(ctx)

	// Simulate full cluster crash/shutdown and reopen from DataDir WITHOUT passing tcp-4 or tcp-L1 in Config.Peers!
	cleanupAll()
	transports = make(map[string]*TCPTransport)
	nodes = make(map[string]*Node)

	allIDs := []string{"tcp-1", "tcp-2", "tcp-3", "tcp-4", "tcp-L1"}
	for _, id := range allIDs {
		reopened, err := OpenNode(Config{
			NodeID:  id,
			Peers:   []string{"tcp-1"}, // intentionally minimal bootstrap Peers; durable WAL/Snapshot must win!
			DataDir: filepath.Join(rootDir, id),
		})
		if err != nil {
			t.Fatalf("reopen OpenNode(%s): %v", id, err)
		}
		nodes[id] = reopened
		gotCfg := reopened.ClusterConfiguration()
		if gotCfg.Joint {
			t.Fatalf("reopened %s unexpectedly Joint=true: %+v", id, gotCfg)
		}
		wantVoters := []string{"tcp-1", "tcp-2", "tcp-3", "tcp-4"}
		if !reflect.DeepEqual(gotCfg.Voters, wantVoters) {
			t.Fatalf("reopened %s recovered wrong Voters: got=%v want=%v", id, gotCfg.Voters, wantVoters)
		}
		if !reflect.DeepEqual(gotCfg.Learners, []string{"tcp-L1"}) {
			t.Fatalf("reopened %s recovered wrong Learners: got=%v", id, gotCfg.Learners)
		}
		if gotCfg.Addresses["tcp-4"] != addrs["tcp-4"] || gotCfg.Addresses["tcp-L1"] != addrs["tcp-L1"] {
			t.Fatalf("reopened %s missing persisted peer addresses: %+v", id, gotCfg.Addresses)
		}
		if v, ok := reopened.DefaultStateMachine().GetKV("durable-after-snap"); !ok || string(v) != "v3" {
			t.Fatalf("reopened %s missing KV durable-after-snap: got=%q ok=%v", id, string(v), ok)
		}
	}
}

func TestV030PartitionedStaleLeaderCannotServeStaleLinearizableGetReadIndex(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Configure LeaseReadEnabled=true with a HUGE 30s lease to prove that LinearizableGetReadIndex
	// is 100% lease-free (Ongaro Section 6.4) and NEVER serves stale data on a partitioned leader!
	cluster := NewCluster([]string{"n1", "n2", "n3", "n4", "n5"}, Config{
		PreVote:          true,
		LeaseReadEnabled: true,
		LeaseDuration:    30 * time.Second,
		RPCTimeout:       90 * time.Millisecond,
	})
	defer cluster.Close()

	n1 := cluster.Nodes["n1"]
	if err := n1.Campaign(ctx); err != nil {
		t.Fatalf("n1 Campaign: %v", err)
	}
	if _, err := n1.ProposeKV(ctx, "account:1", []byte("stale-v1")); err != nil {
		t.Fatalf("ProposeKV v1: %v", err)
	}
	_, _ = n1.BroadcastAppendEntries(ctx)

	// Partition minority {n1, n2} (which includes old leader n1!) from majority {n3, n4, n5}.
	cluster.Transport.Partition([]string{"n1", "n2"}, []string{"n3", "n4", "n5"})

	// Elect n3 on the majority side {n3, n4, n5} and commit fresh value "fresh-v2"!
	n3 := cluster.Nodes["n3"]
	if err := n3.Campaign(ctx); err != nil {
		t.Fatalf("n3 Campaign on majority partition: %v", err)
	}
	if _, err := n3.ProposeKV(ctx, "account:1", []byte("fresh-v2")); err != nil {
		t.Fatalf("n3 ProposeKV v2: %v", err)
	}

	// Old leader n1 STILL believes it is RoleLeader in term 1 because it is isolated from {n3, n4, n5}!
	if n1.Status().Role != RoleLeader {
		t.Fatalf("expected partitioned n1 to still think it is leader before ReadIndex, got %+v", n1.Status())
	}

	// LinearizableGetReadIndex on partitioned minority leader n1 MUST fail (NEVER returning "stale-v1")!
	staleCtx, staleCancel := context.WithTimeout(ctx, 200*time.Millisecond)
	gotVal, _, _, staleErr := n1.LinearizableGetReadIndex(staleCtx, "account:1")
	staleCancel()
	if staleErr == nil {
		t.Fatalf("LINEARIZABILITY VIOLATION: partitioned stale leader n1 served stale value %q!", string(gotVal))
	}
	if !errors.Is(staleErr, ErrQuorumUnreachable) && !errors.Is(staleErr, context.DeadlineExceeded) && !errors.Is(staleErr, ErrNotLeader) {
		t.Fatalf("unexpected error from partitioned stale leader ReadIndex: %v", staleErr)
	}

	// Meanwhile, LinearizableGetReadIndex on majority leader n3 succeeds with 0 extra log entries appended!
	logLenBefore := n3.Status().LastLogIndex
	freshVal, readIdx, ok, err := n3.LinearizableGetReadIndex(ctx, "account:1")
	if err != nil || !ok || !bytes.Equal(freshVal, []byte("fresh-v2")) || readIdx == 0 {
		t.Fatalf("majority leader n3 LinearizableGetReadIndex failed: val=%q readIdx=%d ok=%v err=%v",
			string(freshVal), readIdx, ok, err)
	}
	if n3.Status().LastLogIndex != logLenBefore {
		t.Fatalf("expected 0 log entries appended by LinearizableGetReadIndex, before=%d after=%d",
			logLenBefore, n3.Status().LastLogIndex)
	}

	// Heal network: querying n1 now discovers term 2 from {n3,n4,n5}, steps n1 down, and returns ErrNotLeader!
	cluster.Transport.Heal()
	if _, _, _, err := n1.LinearizableGetReadIndex(ctx, "account:1"); !errors.Is(err, ErrNotLeader) {
		t.Fatalf("expected healed deposed leader n1 to step down and return ErrNotLeader, got %v", err)
	}
	if n1.Status().Role != RoleFollower {
		t.Fatalf("expected n1 to step down to RoleFollower after higher-term heartbeat reply, got %+v", n1.Status())
	}
}

func TestV030ConcurrentReadIndexCoalescing64CallersZeroWALWrites(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	rootDir := t.TempDir()
	ids := []string{"r1", "r2", "r3"}
	cluster, err := OpenDurableCluster(rootDir, ids, Config{
		PreVote:                 true,
		LeaseReadEnabled:        false,
		ReadIndexCoalesceWindow: 400 * time.Microsecond,
	})
	if err != nil {
		t.Fatalf("OpenDurableCluster: %v", err)
	}
	defer cluster.Close()

	leader := cluster.Nodes["r1"]
	if err := leader.Campaign(ctx); err != nil {
		t.Fatalf("Campaign: %v", err)
	}
	if _, err := leader.ProposeKV(ctx, "ledger:total", []byte("987654")); err != nil {
		t.Fatalf("ProposeKV: %v", err)
	}
	// Sync commitIndex across all 3 followers before starting read-only workload.
	if ok, err := leader.BroadcastAppendEntries(ctx); err != nil || !ok {
		t.Fatalf("BroadcastAppendEntries: ok=%v err=%v", ok, err)
	}

	logIdxBefore := leader.Status().LastLogIndex
	roundsBefore := leader.ReadIndexRounds()
	framesBefore := make(map[string]int64, len(ids))
	for _, id := range ids {
		ws := cluster.Nodes[id].Storage().(*WALStorage)
		framesBefore[id] = ws.Stats().FramesWritten
	}

	const numCallers = 64
	startCh := make(chan struct{})
	var readyWG sync.WaitGroup
	var doneWG sync.WaitGroup
	readyWG.Add(numCallers)
	doneWG.Add(numCallers)

	var errCount atomic.Int32
	for i := 0; i < numCallers; i++ {
		go func() {
			defer doneWG.Done()
			readyWG.Done()
			<-startCh
			val, rIdx, ok, rErr := leader.LinearizableGetReadIndex(ctx, "ledger:total")
			if rErr != nil || !ok || string(val) != "987654" || rIdx < logIdxBefore {
				errCount.Add(1)
			}
		}()
	}
	readyWG.Wait()
	close(startCh)
	doneWG.Wait()

	if errCount.Load() != 0 {
		t.Fatalf("expected all %d concurrent LinearizableGetReadIndex calls to succeed, %d failed", numCallers, errCount.Load())
	}

	// Verify 0 log entries appended!
	if gotIdx := leader.Status().LastLogIndex; gotIdx != logIdxBefore {
		t.Fatalf("expected 0 log entries appended during 64 ReadIndex calls, before=%d after=%d", logIdxBefore, gotIdx)
	}

	// Verify 0 WAL frames written across ALL 3 durable nodes!
	for _, id := range ids {
		ws := cluster.Nodes[id].Storage().(*WALStorage)
		after := ws.Stats().FramesWritten
		if after != framesBefore[id] {
			t.Fatalf("expected 0 WAL disk writes on node %s during ReadIndex, before=%d after=%d", id, framesBefore[id], after)
		}
	}

	// Verify concurrent caller coalescing collapsed 64 callers into far fewer heartbeat rounds!
	roundsDelta := leader.ReadIndexRounds() - roundsBefore
	if roundsDelta == 0 || roundsDelta > 8 {
		t.Fatalf("expected 64 concurrent ReadIndex calls to coalesce into 1..8 rounds, got %d rounds", roundsDelta)
	}
}

// ============================================================================
// Matched v0.3.0 Benchmarks (-count=3 -benchmem)
// ============================================================================

func BenchmarkReadIndexCoalesced(b *testing.B) {
	ctx := context.Background()
	rootDir := b.TempDir()
	cluster, err := OpenDurableCluster(rootDir, []string{"b1", "b2", "b3"}, Config{
		PreVote:                 true,
		LeaseReadEnabled:        false,
		ReadIndexCoalesceWindow: 100 * time.Microsecond,
	})
	if err != nil {
		b.Fatalf("OpenDurableCluster: %v", err)
	}
	defer cluster.Close()

	leader := cluster.Nodes["b1"]
	if err := leader.Campaign(ctx); err != nil {
		b.Fatalf("Campaign: %v", err)
	}
	if _, err := leader.ProposeKV(ctx, "hot-key", []byte("hot-value-payload")); err != nil {
		b.Fatalf("ProposeKV: %v", err)
	}
	_, _ = leader.BroadcastAppendEntries(ctx)

	b.SetParallelism(4) // 4 * GOMAXPROCS (~64 concurrent readers on 16-hw-thread CPU)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			val, _, ok, err := leader.LinearizableGetReadIndex(ctx, "hot-key")
			if err != nil || !ok || len(val) == 0 {
				b.Fatalf("LinearizableGetReadIndex failed: ok=%v err=%v", ok, err)
			}
		}
	})
}

func BenchmarkReadIndexLogProposeComparison(b *testing.B) {
	ctx := context.Background()
	rootDir := b.TempDir()
	cluster, err := OpenDurableCluster(rootDir, []string{"p1", "p2", "p3"}, Config{
		PreVote:          true,
		LeaseReadEnabled: false,
	})
	if err != nil {
		b.Fatalf("OpenDurableCluster: %v", err)
	}
	defer cluster.Close()

	leader := cluster.Nodes["p1"]
	if err := leader.Campaign(ctx); err != nil {
		b.Fatalf("Campaign: %v", err)
	}
	if _, err := leader.ProposeKV(ctx, "hot-key", []byte("hot-value-payload")); err != nil {
		b.Fatalf("ProposeKV: %v", err)
	}
	_, _ = leader.BroadcastAppendEntries(ctx)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := leader.ProposeRaw(ctx, EntryNoop, "", nil); err != nil {
			b.Fatalf("ProposeRaw barrier failed: %v", err)
		}
		val, ok := leader.DefaultStateMachine().GetKV("hot-key")
		if !ok || len(val) == 0 {
			b.Fatal("missing hot-key")
		}
	}
}

func BenchmarkJointConsensusReconfig(b *testing.B) {
	ctx := context.Background()
	cluster := NewCluster([]string{"n1", "n2", "n3"}, Config{
		PreVote: true,
	})
	defer cluster.Close()

	n4 := NewNode(Config{
		NodeID:    "n4",
		Peers:     []string{"n1", "n2", "n3"},
		NonVoter:  true,
		Transport: cluster.Transport,
	})
	cluster.Nodes["n4"] = n4
	cluster.NodeOrder = append(cluster.NodeOrder, "n4")
	cluster.Transport.Register(n4)

	leader := cluster.Nodes["n1"]
	if err := leader.Campaign(ctx); err != nil {
		b.Fatalf("Campaign: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := leader.AddVoter(ctx, "n4", ""); err != nil {
			b.Fatalf("AddVoter(n4): %v", err)
		}
		if _, err := leader.RemoveServer(ctx, "n4"); err != nil {
			b.Fatalf("RemoveServer(n4): %v", err)
		}
	}
}
