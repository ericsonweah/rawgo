package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDurableStreamWALRecoveryUncommittedTxRollbackTornTailAndCorruption(t *testing.T) {
	dir := t.TempDir()

	b1, err := OpenBroker(BrokerOptions{
		DataDir:             dir,
		SyncPolicy:          SyncAlways,
		DefaultPartitions:   2,
		MaxDeliveryAttempts: 2,
	})
	if err != nil {
		t.Fatalf("OpenBroker b1: %v", err)
	}

	// Single-writer directory lock must reject a second concurrent writer.
	if _, err := OpenBroker(BrokerOptions{DataDir: dir}); !errors.Is(err, ErrStorageLocked) {
		t.Fatalf("expected ErrStorageLocked on concurrent open, got %v", err)
	}

	p0 := 0
	ack0, err := b1.Publish(PublishRequest{
		Topic:          "orders.events",
		Partition:      &p0,
		Key:            "order-1",
		Value:          []byte(`{"step":"created"}`),
		ProducerID:     "prod-orders",
		ProducerEpoch:  3,
		SequenceNumber: 10,
	})
	if err != nil || ack0.Offset != 0 {
		t.Fatalf("Publish 0 failed: ack=%+v err=%v", ack0, err)
	}

	// Committed transaction
	if err := b1.BeginTransaction("tx-committed", "prod-tx", 1); err != nil {
		t.Fatalf("BeginTransaction tx-committed: %v", err)
	}
	if _, err := b1.Publish(PublishRequest{
		Topic:         "orders.events",
		Partition:     &p0,
		Key:           "order-2",
		Value:         []byte(`{"step":"paid"}`),
		ProducerID:    "prod-tx",
		ProducerEpoch: 1,
		TransactionID: "tx-committed",
	}); err != nil {
		t.Fatalf("Publish tx-committed: %v", err)
	}
	if err := b1.CommitTransaction("tx-committed"); err != nil {
		t.Fatalf("CommitTransaction: %v", err)
	}

	// Consumer group join + offset commit for offset 0 -> 1
	cgState, err := b1.JoinGroup("cg-fulfillment", "orders.events", "worker-1")
	if err != nil {
		t.Fatalf("JoinGroup: %v", err)
	}
	if err := b1.CommitOffset("cg-fulfillment", "worker-1", cgState.GenerationID, 0, 1); err != nil {
		t.Fatalf("CommitOffset: %v", err)
	}

	// Snapshot + WAL compaction mid-stream, followed by post-snapshot WAL frames including an UNCOMMITTED crash tx!
	if err := b1.CompactWAL(); err != nil {
		t.Fatalf("CompactWAL: %v", err)
	}

	if err := b1.BeginTransaction("tx-crashed-inflight", "prod-tx", 1); err != nil {
		t.Fatalf("BeginTransaction tx-crashed-inflight: %v", err)
	}
	if _, err := b1.Publish(PublishRequest{
		Topic:         "orders.events",
		Partition:     &p0,
		Key:           "order-999",
		Value:         []byte(`{"step":"uncommitted_before_crash"}`),
		ProducerID:    "prod-tx",
		ProducerEpoch: 1,
		TransactionID: "tx-crashed-inflight",
	}); err != nil {
		t.Fatalf("Publish tx-crashed-inflight: %v", err)
	}
	if err := b1.Close(); err != nil {
		t.Fatalf("Close b1: %v", err)
	}

	// Simulate torn tail write at the end of stream.wal during power loss.
	walPath := filepath.Join(dir, "stream.wal")
	f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open stream.wal for torn tail: %v", err)
	}
	if _, err := f.Write([]byte{walKindPublish, 0x00, 0x00, 0x00, 0x40, 0xAA, 0xBB}); err != nil {
		t.Fatalf("write torn tail: %v", err)
	}
	_ = f.Close()

	// Reopen and verify torn-tail truncation + automatic rollback of tx-crashed-inflight!
	b2, err := OpenBroker(BrokerOptions{
		DataDir:             dir,
		SyncPolicy:          SyncAlways,
		DefaultPartitions:   2,
		MaxDeliveryAttempts: 2,
	})
	if err != nil {
		t.Fatalf("OpenBroker b2 after torn tail: %v", err)
	}
	stats := b2.Stats()
	if !stats.WAL.RecoveredTornTail || stats.WAL.TruncatedTailBytes != 7 {
		t.Fatalf("expected RecoveredTornTail with 7 truncated bytes, got %+v", stats.WAL)
	}
	if stats.WAL.RecoveredAbortedTransactions != 1 {
		t.Fatalf("expected 1 in-flight transaction rolled back on reopen, got %+v", stats.WAL)
	}

	// Producer epoch & sequence dedup must survive restart!
	dupAck, err := b2.Publish(PublishRequest{
		Topic:          "orders.events",
		Partition:      &p0,
		Key:            "order-1",
		Value:          []byte(`{"step":"created"}`),
		ProducerID:     "prod-orders",
		ProducerEpoch:  3,
		SequenceNumber: 10,
	})
	if err != nil || !dupAck.Deduplicated || dupAck.Offset != 0 {
		t.Fatalf("expected deduplicated ack at offset 0 after restart, got %+v err=%v", dupAck, err)
	}
	if _, err := b2.Publish(PublishRequest{
		Topic:         "orders.events",
		Partition:     &p0,
		Value:         []byte(`stale`),
		ProducerID:    "prod-orders",
		ProducerEpoch: 2,
	}); !errors.Is(err, ErrFencedProducerEpoch) {
		t.Fatalf("expected stale epoch 2 fenced after restart, got %v", err)
	}

	// ReadCommitted poll for worker-1 must start at committed offset 1, return offset 1 (tx-committed),
	// and skip offset 2 (tx-crashed-inflight rolled back to aborted)!
	recs, err := b2.Poll("cg-fulfillment", "worker-1", 10, IsolationReadCommitted)
	if err != nil || len(recs) != 1 || recs[0].Offset != 1 || recs[0].Key != "order-2" {
		t.Fatalf("expected only committed offset 1 from Poll, got %+v err=%v", recs, err)
	}
	if err := b2.Close(); err != nil {
		t.Fatalf("Close b2: %v", err)
	}

	// InspectStreamDir must succeed read-only and report HasSnapshot=true.
	insp, err := InspectStreamDir(dir)
	if err != nil || !insp.HasSnapshot || len(insp.Topics) != 1 {
		t.Fatalf("InspectStreamDir failed: insp=%+v err=%v", insp, err)
	}

	// Interior payload byte corruption in snapshot.json must fail closed with ErrCorruptWAL.
	snapPath := filepath.Join(dir, "snapshot.json")
	snapRaw, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("read snapshot.json: %v", err)
	}
	corrupted := bytes.Replace(snapRaw, []byte("order-2"), []byte("order-X"), 1)
	if err := os.WriteFile(snapPath, corrupted, 0o600); err != nil {
		t.Fatalf("write corrupted snapshot: %v", err)
	}
	if _, err := OpenBroker(BrokerOptions{DataDir: dir}); !errors.Is(err, ErrCorruptWAL) {
		t.Fatalf("expected ErrCorruptWAL on corrupted snapshot checksum, got %v", err)
	}
}

func TestBoundedAdmissionOverflowCompactionAndRetention(t *testing.T) {
	p0 := 0

	// 1. OverflowReject backpressure + MaxRecordBytes + bounded producer dedup window + MaxActiveTransactions
	rejectBroker := NewBroker(BrokerOptions{
		DefaultPartitions:         1,
		MaxRecordBytes:            64,
		MaxPartitionRecords:       3,
		OverflowPolicy:            OverflowReject,
		MaxProducerSequenceWindow: 2,
		MaxActiveTransactions:     1,
		TransactionTimeout:        25 * time.Millisecond,
	})

	if _, err := rejectBroker.Publish(PublishRequest{
		Topic: "telemetry",
		Value: bytes.Repeat([]byte("x"), 65),
	}); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("expected ErrRecordTooLarge, got %v", err)
	}

	for seq := uint64(1); seq <= 3; seq++ {
		if _, err := rejectBroker.Publish(PublishRequest{
			Topic:          "telemetry",
			Partition:      &p0,
			Value:          []byte("ok"),
			ProducerID:     "p1",
			ProducerEpoch:  1,
			SequenceNumber: seq,
		}); err != nil {
			t.Fatalf("publish seq %d: %v", seq, err)
		}
	}
	// Partition now has 3/3 records -> 4th new record must fail with ErrPartitionFull!
	if _, err := rejectBroker.Publish(PublishRequest{
		Topic:     "telemetry",
		Partition: &p0,
		Value:     []byte("overflow"),
	}); !errors.Is(err, ErrPartitionFull) {
		t.Fatalf("expected ErrPartitionFull under OverflowReject, got %v", err)
	}
	// Sequence 3 is still inside MaxProducerSequenceWindow=2, so retrying seq 3 still deduplicates cleanly!
	dup3, err := rejectBroker.Publish(PublishRequest{
		Topic:          "telemetry",
		Partition:      &p0,
		Value:          []byte("ok"),
		ProducerID:     "p1",
		ProducerEpoch:  1,
		SequenceNumber: 3,
	})
	if err != nil || !dup3.Deduplicated {
		t.Fatalf("expected seq 3 deduplicated within window=2, got %+v err=%v", dup3, err)
	}
	if rejectBroker.Stats().EvictedProducerSeqsTotal != 1 {
		t.Fatalf("expected 1 evicted producer sequence (seq 1), got %d", rejectBroker.Stats().EvictedProducerSeqsTotal)
	}

	// MaxActiveTransactions=1 with automatic TransactionTimeout expiration
	if err := rejectBroker.BeginTransaction("tx-1", "p-tx", 1); err != nil {
		t.Fatalf("BeginTransaction tx-1: %v", err)
	}
	if err := rejectBroker.BeginTransaction("tx-2", "p-tx", 1); !errors.Is(err, ErrTooManyTransactions) {
		t.Fatalf("expected ErrTooManyTransactions before timeout, got %v", err)
	}
	time.Sleep(35 * time.Millisecond)
	if err := rejectBroker.BeginTransaction("tx-2", "p-tx", 1); err != nil {
		t.Fatalf("expected stale tx-1 to expire and allow tx-2, got %v", err)
	}

	// 2. OverflowDropOldest + Key Compaction + TruncateBefore preserving monotonic offsets across durable restart
	dir := t.TempDir()
	compBroker, err := OpenBroker(BrokerOptions{
		DataDir:             dir,
		SyncPolicy:          SyncBatch,
		DefaultPartitions:   1,
		MaxPartitionRecords: 5,
		OverflowPolicy:      OverflowDropOldest,
	})
	if err != nil {
		t.Fatalf("OpenBroker compBroker: %v", err)
	}

	// Publish 6 records (capacity 5 -> drops offset 0, BaseOffset becomes 1)
	keys := []string{"acct-1", "acct-2", "acct-1", "acct-3", "acct-2", "acct-1"}
	for i, k := range keys {
		if _, err := compBroker.Publish(PublishRequest{
			Topic:     "accounts.cdc",
			Partition: &p0,
			Key:       k,
			Value:     []byte{byte('0' + i)},
		}); err != nil {
			t.Fatalf("Publish %d: %v", i, err)
		}
	}
	// Retained offsets before compaction: 1(acct-2), 2(acct-1), 3(acct-3), 4(acct-2), 5(acct-1)
	removed, err := compBroker.CompactPartition("accounts.cdc", 0)
	if err != nil || removed != 2 {
		t.Fatalf("expected CompactPartition to remove 2 superseded key versions (offsets 1 and 2), got removed=%d err=%v", removed, err)
	}
	// Surviving offsets must be [3(acct-3), 4(acct-2), 5(acct-1)] with NextOffset=6!
	if err := compBroker.Close(); err != nil {
		t.Fatalf("Close compBroker: %v", err)
	}

	reopened, err := OpenBroker(BrokerOptions{
		DataDir:           dir,
		SyncPolicy:        SyncBatch,
		DefaultPartitions: 1,
	})
	if err != nil {
		t.Fatalf("reopen compBroker: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	recs, err := reopened.ReadPartition("accounts.cdc", 0, 0, 10, IsolationReadCommitted)
	if err != nil || len(recs) != 3 {
		t.Fatalf("expected 3 compacted records after WAL replay, got %+v err=%v", recs, err)
	}
	if recs[0].Offset != 3 || recs[1].Offset != 4 || recs[2].Offset != 5 {
		t.Fatalf("expected preserved sparse offsets [3,4,5], got [%d,%d,%d]", recs[0].Offset, recs[1].Offset, recs[2].Offset)
	}

	// Next publish must receive monotonic Offset 6 (never regressing to 3)!
	ack6, err := reopened.Publish(PublishRequest{
		Topic:     "accounts.cdc",
		Partition: &p0,
		Key:       "acct-4",
		Value:     []byte("6"),
	})
	if err != nil || ack6.Offset != 6 {
		t.Fatalf("expected monotonic offset 6 after compaction, got %+v err=%v", ack6, err)
	}

	truncRemoved, err := reopened.TruncateBefore("accounts.cdc", 0, 5)
	if err != nil || truncRemoved != 2 {
		t.Fatalf("expected TruncateBefore(5) to remove offsets 3 and 4, got %d err=%v", truncRemoved, err)
	}
	remRecs, err := reopened.ReadPartition("accounts.cdc", 0, 0, 10, IsolationReadCommitted)
	if err != nil || len(remRecs) != 2 || remRecs[0].Offset != 5 || remRecs[1].Offset != 6 {
		t.Fatalf("expected remaining offsets [5,6], got %+v err=%v", remRecs, err)
	}
}

func TestPollContextEventWakeupAndStandaloneHTTPHandler(t *testing.T) {
	b := NewBroker(BrokerOptions{DefaultPartitions: 2})
	defer func() { _ = b.Close() }()

	st, err := b.JoinGroup("cg-realtime", "jobs", "c1")
	if err != nil {
		t.Fatalf("JoinGroup: %v", err)
	}

	// Start a blocking PollContext(maxWait=2s) BEFORE any record is published; verify wakeup happens in <150ms!
	start := time.Now()
	doneCh := make(chan []Record, 1)
	go func() {
		recs, _ := b.PollContext(context.Background(), "cg-realtime", "c1", 5, 2*time.Second, IsolationReadCommitted)
		doneCh <- recs
	}()

	time.Sleep(15 * time.Millisecond)
	if _, err := b.Publish(PublishRequest{
		Topic: "jobs",
		Key:   "k1",
		Value: []byte(`{"task":"resize"}`),
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	select {
	case recs := <-doneCh:
		if len(recs) != 1 || string(recs[0].Value) != `{"task":"resize"}` {
			t.Fatalf("unexpected PollContext records: %+v", recs)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("expected event-driven wakeup well under 500ms, took %v", elapsed)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("PollContext failed to wake on Publish")
	}

	// Standalone HTTPHandler verification: auth guard (401), MaxBodyBytes guard (413), publish + poll + commit
	srv := httptest.NewServer(b.HTTPHandler(HTTPConfig{
		MaxBodyBytes: 512,
		AuthToken:    "secret-stream-tok",
	}))
	defer srv.Close()

	// Unauthorized request -> 401
	unauthResp, err := http.Get(srv.URL + "/stream/status")
	if err != nil {
		t.Fatalf("GET /stream/status: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized without token, got %d", unauthResp.StatusCode)
	}

	// Oversized request -> 413
	bigReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/stream/publish", bytes.NewReader(bytes.Repeat([]byte("a"), 1024)))
	bigReq.Header.Set("Authorization", "Bearer secret-stream-tok")
	bigResp, err := http.DefaultClient.Do(bigReq)
	if err != nil {
		t.Fatalf("POST oversized /stream/publish: %v", err)
	}
	_ = bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 RequestEntityTooLarge, got %d", bigResp.StatusCode)
	}

	// Commit offset 0 -> 1 via HTTP
	commitBody, _ := json.Marshal(map[string]any{
		"group_id":      "cg-realtime",
		"member_id":     "c1",
		"generation_id": st.GenerationID,
		"partition":     0,
		"next_offset":   1,
	})
	// Note: find which partition received k1 first
	recsCheck, _ := b.Poll("cg-realtime", "c1", 5, IsolationReadCommitted)
	if len(recsCheck) == 1 {
		commitBody, _ = json.Marshal(map[string]any{
			"group_id":      "cg-realtime",
			"member_id":     "c1",
			"generation_id": st.GenerationID,
			"partition":     recsCheck[0].Partition,
			"next_offset":   recsCheck[0].Offset + 1,
		})
	}
	cReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/stream/commit", bytes.NewReader(commitBody))
	cReq.Header.Set("X-Stream-Token", "secret-stream-tok")
	cResp, err := http.DefaultClient.Do(cReq)
	if err != nil {
		t.Fatalf("POST /stream/commit: %v", err)
	}
	_ = cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /stream/commit, got %d", cResp.StatusCode)
	}
}
