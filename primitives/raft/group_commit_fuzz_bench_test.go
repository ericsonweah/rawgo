package raft

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrentProposalCoalescingGroupCommitProposeBatchAndLegacyWALCompat(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	ids := []string{"gc-1", "gc-2", "gc-3"}

	cluster, err := OpenDurableCluster(rootDir, ids, Config{
		PreVote:              true,
		WALOptions:           WALOptions{SyncPolicy: SyncGroupCommit},
		MaxProposalBatchSize: 32,
	})
	if err != nil {
		t.Fatalf("OpenDurableCluster: %v", err)
	}

	leader := cluster.Nodes["gc-1"]
	if err := leader.Campaign(ctx); err != nil {
		_ = cluster.Close()
		t.Fatalf("Campaign: %v", err)
	}

	// 1. ProposeBatch commits multiple operations in 1 WAL frame + 1 replication round.
	batchRes, err := leader.ProposeBatch(ctx, []CommandOp{
		{Op: "kv_put", Key: "batch:k1", Value: []byte("v1"), ClientID: "batch-c", SequenceNum: 1},
		{Op: "kv_put", Key: "batch:k2", Value: []byte("v2"), ClientID: "batch-c", SequenceNum: 2},
		{Op: "lock_acquire", Resource: "lock:batch", Owner: "gc-1", TTLNano: int64(20 * time.Second)},
	})
	if err != nil || len(batchRes) != 3 || batchRes[2].Lock == nil || batchRes[2].Lock.FencingToken == 0 {
		_ = cluster.Close()
		t.Fatalf("ProposeBatch failed: res=%+v err=%v", batchRes, err)
	}

	// 2. 32 concurrent ProposeKV goroutines coalesce into fewer batches & WAL fsyncs.
	const conc = 32
	var wg sync.WaitGroup
	errCh := make(chan error, conc)
	for i := 0; i < conc; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := fmt.Sprintf("conc:%02d", i)
			_, pErr := leader.Propose(ctx, CommandOp{
				Op:          "kv_put",
				Key:         key,
				Value:       []byte("val-" + key),
				ClientID:    key,
				SequenceNum: 1,
			})
			errCh <- pErr
		}()
	}
	wg.Wait()
	close(errCh)
	for pErr := range errCh {
		if pErr != nil {
			_ = cluster.Close()
			t.Fatalf("concurrent Propose failed: %v", pErr)
		}
	}

	_, _ = leader.BroadcastAppendEntries(ctx)
	st := leader.Status()
	if st.ProposalBatches == 0 || st.CoalescedProposals == 0 {
		_ = cluster.Close()
		t.Fatalf("expected concurrent proposals to coalesce, got status=%+v", st)
	}

	if err := cluster.Close(); err != nil {
		t.Fatalf("cluster.Close: %v", err)
	}

	// 3. Reopen durable node and verify all 34 KV entries survived binary WAL replay!
	reopened, err := OpenNode(Config{
		NodeID:  "gc-1",
		Peers:   ids,
		DataDir: filepath.Join(rootDir, "gc-1"),
	})
	if err != nil {
		t.Fatalf("OpenNode reopen: %v", err)
	}
	defer reopened.Close()

	for i := 0; i < conc; i++ {
		key := fmt.Sprintf("conc:%02d", i)
		got, ok := reopened.DefaultStateMachine().GetKV(key)
		if !ok || string(got) != "val-"+key {
			t.Fatalf("missing durable key %s after binary WAL replay: got=%q ok=%v", key, string(got), ok)
		}
	}

	// 4. Verify mixed Legacy JSON WAL frames (kind 1 & 2) + Binary WAL frames (kind 4 & 5) replay cleanly together!
	mixedDir := t.TempDir()
	var legacyBuf bytes.Buffer
	legacyBuf.WriteString(walMagicHeader)
	rawLegacyEntries, _ := json.Marshal([]LogEntry{
		{Index: 1, Term: 1, Type: EntryCommand, Key: "legacy-k", Command: []byte("legacy-v")},
	})
	appendEncodedWALFrame(&legacyBuf, walRecordAppendEntries, rawLegacyEntries)
	rawLegacyHS, _ := json.Marshal(HardState{Term: 1, VotedFor: "m1", CommitIndex: 1})
	appendEncodedWALFrame(&legacyBuf, walRecordHardState, rawLegacyHS)
	if err := os.WriteFile(filepath.Join(mixedDir, "raft.wal"), legacyBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write legacy WAL: %v", err)
	}

	wsMixed, err := OpenWALStorage(mixedDir, WALOptions{SyncPolicy: SyncGroupCommit})
	if err != nil {
		t.Fatalf("OpenWALStorage mixed: %v", err)
	}
	newHS := HardState{Term: 2, VotedFor: "m1", CommitIndex: 2}
	if err := wsMixed.SaveState(&newHS, []LogEntry{
		{Index: 2, Term: 2, Type: EntryCommand, Key: "bin-k", Command: []byte("bin-v")},
	}, 0); err != nil {
		wsMixed.Close()
		t.Fatalf("SaveState binary onto legacy WAL: %v", err)
	}
	hsOut, _, entriesOut, err := wsMixed.LoadState()
	wsMixed.Close()
	if err != nil || hsOut.Term != 2 || len(entriesOut) != 2 || entriesOut[0].Key != "legacy-k" || entriesOut[1].Key != "bin-k" {
		t.Fatalf("mixed WAL replay failed: hs=%+v entries=%+v err=%v", hsOut, entriesOut, err)
	}
}

func TestWALDirectConcurrentGroupCommitAndPreAppendContextCancel(t *testing.T) {
	dir := t.TempDir()
	ws, err := OpenWALStorage(dir, WALOptions{SyncPolicy: SyncGroupCommit})
	if err != nil {
		t.Fatalf("OpenWALStorage: %v", err)
	}
	defer ws.Close()

	const writers = 24
	var wg sync.WaitGroup
	var seq atomic.Uint64
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 4; j++ {
				idx := seq.Add(1)
				if sErr := ws.SaveState(nil, []LogEntry{{
					Index:   idx,
					Term:    1,
					Type:    EntryCommand,
					Key:     "k",
					Command: []byte("payload"),
				}}, 0); sErr != nil {
					t.Errorf("SaveState: %v", sErr)
					return
				}
			}
		}()
	}
	wg.Wait()

	st := ws.Stats()
	if st.FramesWritten != writers*4 {
		t.Fatalf("expected %d frames written, got %d", writers*4, st.FramesWritten)
	}
	if st.SyncsTotal >= st.FramesWritten {
		t.Fatalf("expected group commit to reduce fsyncs below %d, got syncs=%d (group_commits=%d)",
			st.FramesWritten, st.SyncsTotal, st.GroupCommitsTotal)
	}

	// Pre-append cancellation while waiting in pendingProposals causes zero log side effects.
	cluster := NewCluster([]string{"c1", "c2", "c3"}, Config{PreVote: true})
	defer cluster.Close()
	slow := &slowPeerTransport{base: cluster.Transport, slowPeer: "c2", delay: 60 * time.Millisecond}
	slow2 := &slowPeerTransport{base: cluster.Transport, slowPeer: "c3", delay: 60 * time.Millisecond}
	_ = slow2
	// Delay all remote peers so wave #1 holds propFlushRunning for ~60ms.
	for _, nd := range cluster.Nodes {
		nd.SetTransport(&allPeersDelayTransport{base: cluster.Transport, delay: 40 * time.Millisecond})
	}
	leader := cluster.Nodes["c1"]
	if err := leader.Campaign(context.Background()); err != nil {
		t.Fatalf("Campaign: %v", err)
	}
	_ = slow

	wave1Done := make(chan error, 1)
	go func() {
		_, err := leader.ProposeKV(context.Background(), "wave1", []byte("ok"))
		wave1Done <- err
	}()
	time.Sleep(5 * time.Millisecond)

	shortCtx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	_, cancelErr := leader.ProposeKV(shortCtx, "never-appended", []byte("cancelled"))
	if !errors.Is(cancelErr, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on pre-append cancelled proposal, got %v", cancelErr)
	}
	if err := <-wave1Done; err != nil {
		t.Fatalf("wave1 failed: %v", err)
	}
	if _, exists := leader.DefaultStateMachine().GetKV("never-appended"); exists {
		t.Fatal("pre-append cancelled proposal must not be applied!")
	}
}

type allPeersDelayTransport struct {
	base  *MemoryTransport
	delay time.Duration
}

func (a *allPeersDelayTransport) wait(ctx context.Context) error {
	if a.delay <= 0 {
		return nil
	}
	tm := time.NewTimer(a.delay)
	defer tm.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-tm.C:
		return nil
	}
}

func (a *allPeersDelayTransport) SendRequestVote(ctx context.Context, target string, req RequestVoteRequest) (RequestVoteResponse, error) {
	return a.base.SendRequestVote(ctx, target, req)
}

func (a *allPeersDelayTransport) SendAppendEntries(ctx context.Context, target string, req AppendEntriesRequest) (AppendEntriesResponse, error) {
	if err := a.wait(ctx); err != nil {
		return AppendEntriesResponse{}, err
	}
	return a.base.SendAppendEntries(ctx, target, req)
}

func (a *allPeersDelayTransport) SendInstallSnapshot(ctx context.Context, target string, req InstallSnapshotRequest) (InstallSnapshotResponse, error) {
	return a.base.SendInstallSnapshot(ctx, target, req)
}

func TestRaftStandaloneCLI(t *testing.T) {
	ctx := context.Background()
	var out, errBuf bytes.Buffer

	if code := RunCLI(ctx, []string{"help"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "rawgo-raft") {
		t.Fatalf("help failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{"self-test", "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"status": "ok"`) {
		t.Fatalf("self-test --json failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{"bench-wal", "--entries", "32", "--concurrency", "8", "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"ops_per_sec"`) {
		t.Fatalf("bench-wal --json failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	dir := t.TempDir()
	ws, err := OpenWALStorage(dir)
	if err != nil {
		t.Fatalf("OpenWALStorage: %v", err)
	}
	hs := HardState{Term: 3, VotedFor: "n1", CommitIndex: 1}
	_ = ws.SaveState(&hs, []LogEntry{{Index: 1, Term: 3, Type: EntryCommand, Key: "cli-k", Command: []byte("cli-v")}}, 0)
	_ = ws.Close()

	out.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{"inspect", "--dir", dir, "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"term": 3`) {
		t.Fatalf("inspect --json failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
}

func FuzzDecodeWALBinaryFrames(f *testing.F) {
	sampleEntries := marshalLogEntriesBin([]LogEntry{
		{Index: 1, Term: 1, Type: EntryCommand, Key: "alpha", Command: []byte("value-1"), TimestampUnixNano: 12345},
		{Index: 2, Term: 1, Type: EntryNoop, Key: "", Command: nil, TimestampUnixNano: 12346},
	})
	f.Add(sampleEntries)
	f.Add([]byte{})
	f.Add([]byte{0, 0, 0, 1, 0xff})

	f.Fuzz(func(t *testing.T, raw []byte) {
		entries, err := decodeLogEntriesBin(raw)
		if err == nil {
			reencoded := marshalLogEntriesBin(entries)
			roundTrip, err2 := decodeLogEntriesBin(reencoded)
			if err2 != nil || len(roundTrip) != len(entries) {
				t.Fatalf("binary LogEntry round-trip mismatch: err=%v len=%d/%d", err2, len(roundTrip), len(entries))
			}
		}
		_, _ = decodeHardStateBin(raw)
	})
}

func BenchmarkWALSaveStateBinary(b *testing.B) {
	ws, err := OpenWALStorage(b.TempDir(), WALOptions{SyncPolicy: SyncBatch})
	if err != nil {
		b.Fatalf("OpenWALStorage: %v", err)
	}
	defer ws.Close()

	payload := []byte(`{"op":"kv_put","key":"acct:42","value":"100000"}`)
	hs := HardState{Term: 4, VotedFor: "n1", CommitIndex: 1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := uint64(i + 1)
		hs.CommitIndex = idx
		if err := ws.SaveState(&hs, []LogEntry{{
			Index:             idx,
			Term:              4,
			Type:              EntryCommand,
			Key:               "acct:42",
			Command:           payload,
			TimestampUnixNano: 1700000000,
		}}, 0); err != nil {
			b.Fatalf("SaveState: %v", err)
		}
	}
}

func BenchmarkDurableProposeConcurrentGroupCommit(b *testing.B) {
	ctx := context.Background()
	cluster, err := OpenDurableCluster(b.TempDir(), []string{"g1", "g2", "g3"}, Config{
		PreVote:              true,
		WALOptions:           WALOptions{SyncPolicy: SyncGroupCommit},
		MaxProposalBatchSize: 64,
		SnapshotThreshold:    1000000,
	})
	if err != nil {
		b.Fatalf("OpenDurableCluster: %v", err)
	}
	defer cluster.Close()

	leader := cluster.Nodes["g1"]
	if err := leader.Campaign(ctx); err != nil {
		b.Fatalf("Campaign: %v", err)
	}

	val := []byte("group-commit-bench-payload")
	b.SetParallelism(4)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := leader.ProposeRaw(ctx, EntryCommand, "hot", val); err != nil {
				b.Fatalf("ProposeRaw: %v", err)
			}
		}
	})
}
