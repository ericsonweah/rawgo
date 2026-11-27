package raft

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type slowPeerTransport struct {
	base     *MemoryTransport
	slowPeer string
	delay    time.Duration
}

func (s *slowPeerTransport) pause(ctx context.Context, target string) error {
	if target != s.slowPeer || s.delay <= 0 {
		return nil
	}
	t := time.NewTimer(s.delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (s *slowPeerTransport) SendRequestVote(ctx context.Context, target string, req RequestVoteRequest) (RequestVoteResponse, error) {
	if err := s.pause(ctx, target); err != nil {
		return RequestVoteResponse{}, err
	}
	return s.base.SendRequestVote(ctx, target, req)
}

func (s *slowPeerTransport) SendAppendEntries(ctx context.Context, target string, req AppendEntriesRequest) (AppendEntriesResponse, error) {
	if err := s.pause(ctx, target); err != nil {
		return AppendEntriesResponse{}, err
	}
	return s.base.SendAppendEntries(ctx, target, req)
}

func (s *slowPeerTransport) SendInstallSnapshot(ctx context.Context, target string, req InstallSnapshotRequest) (InstallSnapshotResponse, error) {
	if err := s.pause(ctx, target); err != nil {
		return InstallSnapshotResponse{}, err
	}
	return s.base.SendInstallSnapshot(ctx, target, req)
}

func TestWALDurabilitySingleWriterTornTailCorruptionAndDoubleVoteSafety(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	n1, err := OpenNode(Config{
		NodeID:  "raft-1",
		Peers:   []string{"raft-1"},
		DataDir: dir,
	})
	if err != nil {
		t.Fatalf("OpenNode: %v", err)
	}

	// Second concurrent writer on the same DataDir must fail with ErrStorageLocked.
	if _, err := OpenNode(Config{
		NodeID:  "raft-1-dup",
		Peers:   []string{"raft-1-dup"},
		DataDir: dir,
	}); !errors.Is(err, ErrStorageLocked) {
		t.Fatalf("expected ErrStorageLocked on concurrent open, got %v", err)
	}

	if err := n1.Campaign(ctx); err != nil {
		t.Fatalf("Campaign: %v", err)
	}
	for i := 0; i < 6; i++ {
		key := "k" + string(rune('0'+i))
		if _, err := n1.ProposeKV(ctx, key, []byte("val-"+key)); err != nil {
			t.Fatalf("ProposeKV(%s): %v", key, err)
		}
	}
	// Compact first 4 entries into snapshot, keeping 2 trailing log entries in WAL.
	snap, err := n1.TakeSnapshot(2)
	if err != nil || snap.Metadata.LastIncludedIndex == 0 {
		t.Fatalf("TakeSnapshot(2): snap=%+v err=%v", snap.Metadata, err)
	}
	// Grant a vote in higher term 5 to candidate "raft-2" and close node to simulate restart.
	voteResp := n1.HandleRequestVote(RequestVoteRequest{
		Term:         5,
		CandidateID:  "raft-2",
		LastLogIndex: 99,
		LastLogTerm:  5,
	})
	if !voteResp.VoteGranted {
		t.Fatal("expected vote granted to raft-2 in term 5")
	}
	if err := n1.Close(); err != nil {
		t.Fatalf("Close n1: %v", err)
	}

	// Simulate a torn tail write at the end of raft.wal (partial frame header + partial bytes).
	walPath := filepath.Join(dir, "raft.wal")
	origWAL, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("ReadFile wal: %v", err)
	}
	tornWAL := append(append([]byte(nil), origWAL...), []byte{walRecordAppendEntries, 0x00, 0x00, 0x00, 0x40, 0xde, 0xad}...)
	if err := os.WriteFile(walPath, tornWAL, 0o600); err != nil {
		t.Fatalf("WriteFile torn wal: %v", err)
	}

	// Reopen: must truncate torn tail cleanly, preserve all 6 KV entries, and prevent double-voting in term 5!
	n1Recovered, err := OpenNode(Config{
		NodeID:  "raft-1",
		Peers:   []string{"raft-1"},
		DataDir: dir,
	})
	if err != nil {
		t.Fatalf("OpenNode after torn tail: %v", err)
	}
	ws, ok := n1Recovered.Storage().(*WALStorage)
	if !ok || !ws.Stats().RecoveredTornTail {
		t.Fatalf("expected RecoveredTornTail=true, stats=%+v", ws.Stats())
	}
	for i := 0; i < 6; i++ {
		key := "k" + string(rune('0'+i))
		got, exists := n1Recovered.DefaultStateMachine().GetKV(key)
		if !exists || string(got) != "val-"+key {
			t.Fatalf("missing durable key %s after restart: got=%q exists=%v", key, string(got), exists)
		}
	}
	// Attempting to vote for a DIFFERENT candidate ("raft-3") in term 5 after restart MUST be rejected!
	dupVote := n1Recovered.HandleRequestVote(RequestVoteRequest{
		Term:         5,
		CandidateID:  "raft-3",
		LastLogIndex: 100,
		LastLogTerm:  5,
	})
	if dupVote.VoteGranted {
		t.Fatal("SAFETY VIOLATION: node double-voted in term 5 after restart!")
	}
	// Read-only WAL inspection works while node is open or closed.
	insp, err := InspectWALDir(dir)
	if err != nil {
		t.Fatalf("InspectWALDir: %v", err)
	}
	if !insp.HasSnapshot || insp.HardState.Term != 5 || insp.HardState.VotedFor != "raft-2" {
		t.Fatalf("unexpected WALInspection: %+v", insp)
	}
	_ = n1Recovered.Close()

	// Interior bit-rot inside a complete frame must fail closed with ErrCorruptWAL.
	cleanWAL, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("ReadFile cleanWAL: %v", err)
	}
	corrupted := append([]byte(nil), cleanWAL...)
	corrupted[len(walMagicHeader)+walFrameHeaderSize] ^= 0xFF
	if err := os.WriteFile(walPath, corrupted, 0o600); err != nil {
		t.Fatalf("WriteFile corrupted: %v", err)
	}
	if _, err := OpenNode(Config{
		NodeID:  "raft-1",
		Peers:   []string{"raft-1"},
		DataDir: dir,
	}); !errors.Is(err, ErrCorruptWAL) {
		t.Fatalf("expected ErrCorruptWAL on corrupted complete frame, got %v", err)
	}
}

func TestTCPAndHTTPNetworkTransportsWithHMACAuthBoundsAndSnapshots(t *testing.T) {
	ctx := context.Background()
	const secret = "cluster-hmac-secret-2026"
	ids := []string{"tcp-1", "tcp-2", "tcp-3"}

	// 1. Real 3-node TCP socket cluster
	tcpNodes := make(map[string]*Node, 3)
	tcpTransports := make(map[string]*TCPTransport, 3)
	peerAddrs := make(map[string]string, 3)

	for _, id := range ids {
		nd, err := OpenNode(Config{
			NodeID:           id,
			Peers:            ids,
			DataDir:          filepath.Join(t.TempDir(), id),
			PreVote:          true,
			LeaseReadEnabled: true,
			MaxApplyHistory:  32,
		})
		if err != nil {
			t.Fatalf("OpenNode(%s): %v", id, err)
		}
		tr, err := NewTCPTransport(nd, TCPTransportConfig{
			NodeID:        id,
			ListenAddr:    "127.0.0.1:0",
			ClusterSecret: secret,
			MaxFrameBytes: 64 << 10, // 64 KiB frame cap
		})
		if err != nil {
			t.Fatalf("NewTCPTransport(%s): %v", id, err)
		}
		tcpNodes[id] = nd
		tcpTransports[id] = tr
		peerAddrs[id] = tr.Addr()
	}
	defer func() {
		for _, tr := range tcpTransports {
			_ = tr.Close()
		}
		for _, nd := range tcpNodes {
			_ = nd.Close()
		}
	}()
	for _, id := range ids {
		tcpTransports[id].SetPeers(peerAddrs)
		tcpNodes[id].SetTransport(tcpTransports[id])
	}

	leader := tcpNodes["tcp-1"]
	if err := leader.Campaign(ctx); err != nil {
		t.Fatalf("TCP Campaign: %v", err)
	}
	for i := 0; i < 5; i++ {
		k := "net-k-" + string(rune('0'+i))
		if _, err := leader.ProposeKV(ctx, k, []byte("net-v-"+k)); err != nil {
			t.Fatalf("TCP ProposeKV(%s): %v", k, err)
		}
	}
	// Immediately after ProposeKV, LinearizableGet on leader and >= 2/3 majority nodes have net-k-4.
	lval, _, lok, lerr := leader.LinearizableGet(ctx, "net-k-4")
	if lerr != nil || !lok || string(lval) != "net-v-net-k-4" {
		t.Fatalf("TCP LinearizableGet net-k-4 failed: val=%q ok=%v err=%v", string(lval), lok, lerr)
	}
	majorityCount := 0
	for _, id := range ids {
		if v, ok := tcpNodes[id].DefaultStateMachine().GetKV("net-k-4"); ok && string(v) == "net-v-net-k-4" {
			majorityCount++
		}
	}
	if majorityCount < 2 {
		t.Fatalf("expected >= 2/3 durable TCP nodes committed immediately after ProposeKV, got %d", majorityCount)
	}
	// Full cluster BroadcastAppendEntries syncs commitIndex across all 3/3 durable TCP nodes.
	if ok, err := leader.BroadcastAppendEntries(ctx); err != nil || !ok {
		t.Fatalf("TCP BroadcastAppendEntries: ok=%v err=%v", ok, err)
	}
	for _, id := range ids {
		v, ok := tcpNodes[id].DefaultStateMachine().GetKV("net-k-4")
		if !ok || string(v) != "net-v-net-k-4" {
			t.Fatalf("TCP node %s missing replicated key net-k-4: got=%q ok=%v", id, string(v), ok)
		}
	}

	// Wrong HMAC secret over TCP must fail with ErrUnauthorizedPeer.
	rogueNode := NewNode(Config{NodeID: "rogue", Peers: ids})
	rogueTr, err := NewTCPTransport(rogueNode, TCPTransportConfig{
		NodeID:        "rogue",
		ListenAddr:    "127.0.0.1:0",
		Peers:         peerAddrs,
		ClusterSecret: "wrong-secret",
	})
	if err != nil {
		t.Fatalf("NewTCPTransport rogue: %v", err)
	}
	defer rogueTr.Close()
	defer rogueNode.Close()
	if _, err := rogueTr.SendRequestVote(ctx, "tcp-1", RequestVoteRequest{Term: 99, CandidateID: "rogue"}); !errors.Is(err, ErrUnauthorizedPeer) {
		t.Fatalf("expected ErrUnauthorizedPeer for wrong TCP HMAC secret, got %v", err)
	}

	// Oversized payload exceeding 64 KiB MaxFrameBytes must fail with ErrFrameTooLarge.
	hugePayload := bytes.Repeat([]byte("X"), 80<<10)
	if _, err := tcpTransports["tcp-1"].SendAppendEntries(ctx, "tcp-2", AppendEntriesRequest{
		Term:     leader.Status().Term,
		LeaderID: "tcp-1",
		Entries:  []LogEntry{{Index: 100, Term: 1, Type: EntryCommand, Command: hugePayload}},
	}); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge on oversized TCP RPC, got %v", err)
	}

	// 2. Real 3-node HTTP transport cluster
	httpIDs := []string{"http-1", "http-2", "http-3"}
	httpNodes := make(map[string]*Node, 3)
	httpServers := make(map[string]*httptest.Server, 3)
	httpURLs := make(map[string]string, 3)
	for _, id := range httpIDs {
		nd := NewNode(Config{NodeID: id, Peers: httpIDs, PreVote: true})
		srv := httptest.NewServer(nd.HTTPHandler(HTTPServerOptions{
			ClusterSecret: secret,
			MaxRPCBytes:   32 << 10,
		}))
		httpNodes[id] = nd
		httpServers[id] = srv
		httpURLs[id] = srv.URL
	}
	defer func() {
		for _, srv := range httpServers {
			srv.Close()
		}
		for _, nd := range httpNodes {
			_ = nd.Close()
		}
	}()
	for _, id := range httpIDs {
		tr := NewHTTPTransport(HTTPTransportConfig{
			SelfID:        id,
			Peers:         httpURLs,
			ClusterSecret: secret,
			MaxRPCBytes:   32 << 10,
		})
		defer tr.Close()
		httpNodes[id].SetTransport(tr)
	}

	hLeader := httpNodes["http-1"]
	if err := hLeader.Campaign(ctx); err != nil {
		t.Fatalf("HTTP Campaign: %v", err)
	}
	if _, err := hLeader.ProposeKV(ctx, "http-key", []byte("http-val")); err != nil {
		t.Fatalf("HTTP ProposeKV: %v", err)
	}
	for _, id := range httpIDs {
		v, ok := httpNodes[id].DefaultStateMachine().GetKV("http-key")
		if !ok || string(v) != "http-val" {
			t.Fatalf("HTTP node %s missing http-key: got=%q ok=%v", id, string(v), ok)
		}
	}

	// Unauthenticated HTTP request must receive 401 / ErrUnauthorizedPeer.
	badHTTP := NewHTTPTransport(HTTPTransportConfig{
		SelfID:        "bad",
		Peers:         httpURLs,
		ClusterSecret: "bad-secret",
	})
	defer badHTTP.Close()
	if _, err := badHTTP.SendRequestVote(ctx, "http-1", RequestVoteRequest{Term: 10, CandidateID: "bad"}); !errors.Is(err, ErrUnauthorizedPeer) {
		t.Fatalf("expected ErrUnauthorizedPeer on bad HTTP secret, got %v", err)
	}
	// GET /raft/status returns 200 OK JSON
	stResp, err := http.Get(httpURLs["http-1"] + "/raft/status")
	if err != nil || stResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /raft/status failed: resp=%v err=%v", stResp, err)
	}
	_ = stResp.Body.Close()
}

func TestConcurrentQuorumFastPathUncertainProposalAndIdempotentClientSessions(t *testing.T) {
	ctx := context.Background()
	cluster := NewCluster([]string{"n1", "n2", "n3"}, Config{
		PreVote:          true,
		LeaseReadEnabled: true,
		RPCTimeout:       250 * time.Millisecond,
	})
	defer func() {
		for _, nd := range cluster.Nodes {
			_ = nd.Close()
		}
	}()

	// Slow down n2 by 45ms; n1 + n3 form fast 2/3 majority quorum!
	st := &slowPeerTransport{
		base:     cluster.Transport,
		slowPeer: "n2",
		delay:    45 * time.Millisecond,
	}
	for _, nd := range cluster.Nodes {
		nd.SetTransport(st)
	}

	leader := cluster.Nodes["n1"]
	if err := leader.Campaign(ctx); err != nil {
		t.Fatalf("Campaign: %v", err)
	}

	t0 := time.Now()
	for i := 0; i < 5; i++ {
		if _, err := leader.ProposeKV(ctx, "fast-quorum", []byte("ok")); err != nil {
			t.Fatalf("ProposeKV #%d: %v", i, err)
		}
	}
	elapsed := time.Since(t0)
	// Serial 5 x (2 rounds x 45ms) would take ~450ms; concurrent majority completes well under 80ms!
	if elapsed >= 120*time.Millisecond {
		t.Fatalf("expected fast 2/3 quorum without waiting on 45ms slow follower, took %v", elapsed)
	}

	// Isolate BOTH followers so leader appends to local log, fails quorum, and returns UncertainProposalError!
	cluster.Transport.Isolate("n2")
	cluster.Transport.Isolate("n3")

	op := CommandOp{
		Op:          "kv_cas",
		ClientID:    "billing-worker-1",
		SequenceNum: 1,
		Key:         "invoice:42",
		Expected:    nil,
		Value:       []byte("paid"),
	}
	_, err := leader.Propose(ctx, op)
	if !errors.Is(err, ErrProposalOutcomeUnknown) || !errors.Is(err, ErrQuorumUnreachable) {
		t.Fatalf("expected UncertainProposalError wrapping ErrQuorumUnreachable, got %v", err)
	}
	ue, ok := IsUncertainProposal(err)
	if !ok || ue.Index == 0 {
		t.Fatalf("expected IsUncertainProposal=true with valid Index, got ok=%v ue=%+v", ok, ue)
	}

	// Heal network: a subsequent heartbeat commits the earlier appended op, AND retrying the exact same
	// (ClientID, SequenceNum) returns Deduplicated=true with CASMatched=true instead of failing CAS!
	cluster.Transport.Heal()
	for _, nd := range cluster.Nodes {
		nd.SetTransport(cluster.Transport)
	}
	if ok, err := leader.BroadcastAppendEntries(ctx); err != nil || !ok {
		t.Fatalf("BroadcastAppendEntries after heal: ok=%v err=%v", ok, err)
	}

	retryRes, err := leader.Propose(ctx, op)
	if err != nil {
		t.Fatalf("idempotent retry Propose failed: %v", err)
	}
	if !retryRes.Deduplicated || !retryRes.CASMatched || string(retryRes.Value) != "paid" {
		t.Fatalf("expected idempotent deduplicated CASMatched=true result, got %+v", retryRes)
	}
}
