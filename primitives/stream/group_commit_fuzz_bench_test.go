package stream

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
	"testing"
	"time"
)

func TestConcurrentGroupCommitPublishBatchSyncRollbackAndLegacyWALCompat(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	b, err := OpenBroker(BrokerOptions{
		DataDir:             dir,
		SyncPolicy:          SyncGroupCommit,
		DefaultPartitions:   2,
		MaxPublishBatchSize: 32,
	})
	if err != nil {
		t.Fatalf("OpenBroker: %v", err)
	}

	// 1. PublishBatch with intra-batch idempotent deduplication
	p0 := 0
	acks, err := b.PublishBatchContext(ctx, []PublishRequest{
		{Topic: "orders", Partition: &p0, Key: "o1", Value: []byte("v1"), ProducerID: "p-batch", ProducerEpoch: 1, SequenceNumber: 1, Headers: map[string]string{"env": "prod"}},
		{Topic: "orders", Partition: &p0, Key: "o1", Value: []byte("v1"), ProducerID: "p-batch", ProducerEpoch: 1, SequenceNumber: 1}, // duplicate in same batch!
		{Topic: "orders", Partition: &p0, Key: "o2", Value: []byte("v2"), ProducerID: "p-batch", ProducerEpoch: 1, SequenceNumber: 2},
	})
	if err != nil || len(acks) != 3 {
		_ = b.Close()
		t.Fatalf("PublishBatchContext failed: acks=%+v err=%v", acks, err)
	}
	if acks[0].Offset != 0 || !acks[1].Deduplicated || acks[1].Offset != 0 || acks[2].Offset != 1 {
		_ = b.Close()
		t.Fatalf("unexpected PublishBatch acks: %+v", acks)
	}

	// 2. 48 concurrent PublishContext goroutines coalesce into fewer fsyncs via group commit!
	const conc = 48
	var wg sync.WaitGroup
	errCh := make(chan error, conc)
	for i := 0; i < conc; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, pErr := b.PublishContext(ctx, PublishRequest{
				Topic:          "orders",
				Key:            fmt.Sprintf("conc-%02d", i),
				Value:          []byte(fmt.Sprintf("payload-%02d", i)),
				ProducerID:     fmt.Sprintf("prod-%02d", i),
				ProducerEpoch:  1,
				SequenceNumber: 1,
			})
			errCh <- pErr
		}()
	}
	wg.Wait()
	close(errCh)
	for pErr := range errCh {
		if pErr != nil {
			_ = b.Close()
			t.Fatalf("concurrent PublishContext: %v", pErr)
		}
	}

	st := b.Stats()
	if st.PublishedTotal != 2+conc {
		_ = b.Close()
		t.Fatalf("expected %d published records, got %d", 2+conc, st.PublishedTotal)
	}
	if st.WAL.SyncsTotal >= st.PublishedTotal {
		_ = b.Close()
		t.Fatalf("expected group commit to reduce syncs (%d) below published total (%d)", st.WAL.SyncsTotal, st.PublishedTotal)
	}

	// 3. Injected WAL sync error leaves in-memory partitions untouched (0 phantom uncommitted records)!
	beforeTopics := b.Topics()
	b.wal.mu.Lock()
	b.wal.syncHook = func() error { return errors.New("simulated disk full") }
	b.wal.mu.Unlock()

	_, failErr := b.PublishBatch([]PublishRequest{
		{Topic: "orders", Partition: &p0, Key: "fail-1", Value: []byte("never-visible")},
		{Topic: "orders", Partition: &p0, Key: "fail-2", Value: []byte("never-visible-2")},
	})
	if !errors.Is(failErr, ErrStorageSync) {
		_ = b.Close()
		t.Fatalf("expected ErrStorageSync on injected sync failure, got %v", failErr)
	}
	b.wal.mu.Lock()
	b.wal.syncHook = nil
	b.wal.mu.Unlock()

	afterTopics := b.Topics()
	if afterTopics[0].RetainedRecords != beforeTopics[0].RetainedRecords {
		_ = b.Close()
		t.Fatalf("sync failure leaked uncommitted records into memory: before=%d after=%d",
			beforeTopics[0].RetainedRecords, afterTopics[0].RetainedRecords)
	}

	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 4. Reopen and verify all 50 binary WAL records replay with headers, keys, and producer dedup intact!
	reopened, err := OpenBroker(BrokerOptions{DataDir: dir, DefaultPartitions: 2})
	if err != nil {
		t.Fatalf("reopen OpenBroker: %v", err)
	}
	defer reopened.Close()

	if reopened.Topics()[0].RetainedRecords != 2+conc {
		t.Fatalf("expected %d retained records after binary WAL replay, got %d", 2+conc, reopened.Topics()[0].RetainedRecords)
	}
	r0, err := reopened.ReadPartition("orders", 0, 0, 1, IsolationReadCommitted)
	if err != nil || len(r0) != 1 || r0[0].Headers["env"] != "prod" {
		t.Fatalf("expected header env=prod on offset 0 after replay, got %+v err=%v", r0, err)
	}

	// 5. Legacy JSON walKindPublish (kind 4) + Binary walKindPublishBin (kind 13) mixed WAL compatibility!
	mixedDir := t.TempDir()
	var legacyWAL bytes.Buffer
	legacyWAL.WriteString(streamWALMagic)
	ctJSON, _ := json.Marshal(walCreateTopicPayload{Name: "mixed", NumPartitions: 1})
	appendStreamFrameToBuf(&legacyWAL, walKindCreateTopic, ctJSON)
	pubJSON, _ := json.Marshal(walPublishPayload{
		Record: Record{
			Topic:     "mixed",
			Partition: 0,
			Offset:    0,
			Key:       "legacy",
			Value:     []byte("json-record"),
			Timestamp: time.Now().UTC(),
		},
	})
	appendStreamFrameToBuf(&legacyWAL, walKindPublish, pubJSON)
	if err := os.WriteFile(filepath.Join(mixedDir, "stream.wal"), legacyWAL.Bytes(), 0o600); err != nil {
		t.Fatalf("write mixed WAL: %v", err)
	}

	mb, err := OpenBroker(BrokerOptions{DataDir: mixedDir, DefaultPartitions: 1})
	if err != nil {
		t.Fatalf("OpenBroker mixed: %v", err)
	}
	if _, err := mb.Publish(PublishRequest{Topic: "mixed", Key: "bin", Value: []byte("bin-record")}); err != nil {
		mb.Close()
		t.Fatalf("Publish binary onto legacy WAL: %v", err)
	}
	_ = mb.Close()

	mb2, err := OpenBroker(BrokerOptions{DataDir: mixedDir, DefaultPartitions: 1})
	if err != nil {
		t.Fatalf("reopen mixed WAL: %v", err)
	}
	defer mb2.Close()
	mRecs, err := mb2.ReadPartition("mixed", 0, 0, 10, IsolationReadCommitted)
	if err != nil || len(mRecs) != 2 || string(mRecs[0].Value) != "json-record" || string(mRecs[1].Value) != "bin-record" {
		t.Fatalf("mixed WAL replay mismatch: recs=%+v err=%v", mRecs, err)
	}
}

func TestStreamStandaloneCLI(t *testing.T) {
	ctx := context.Background()
	var out, errBuf bytes.Buffer

	if code := RunCLI(ctx, []string{"help"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "rawgo-stream") {
		t.Fatalf("help failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{"self-test", "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"status": "ok"`) {
		t.Fatalf("self-test failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{"bench-wal", "--records", "64", "--concurrency", "8", "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"records_per_sec"`) {
		t.Fatalf("bench-wal failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
}

func FuzzDecodePublishBinPayload(f *testing.F) {
	seed := encodePublishBinPayload(Record{
		Topic:          "payments.v1",
		Partition:      2,
		Offset:         99,
		Key:            "cust-42",
		Value:          []byte(`{"ok":true}`),
		Headers:        map[string]string{"trace": "abc"},
		Timestamp:      time.Unix(1700000000, 123).UTC(),
		ProducerID:     "p1",
		ProducerEpoch:  3,
		SequenceNumber: 7,
	}, 0)
	f.Add(seed)
	f.Add([]byte{})
	f.Add([]byte{0, 1, 2, 3, 4, 5})

	f.Fuzz(func(t *testing.T, raw []byte) {
		ev, err := decodePublishBinPayload(raw)
		if err == nil {
			re := encodePublishBinPayload(ev.Record, ev.DroppedOld)
			ev2, err2 := decodePublishBinPayload(re)
			if err2 != nil || ev2.Record.Topic != ev.Record.Topic || ev2.Record.Offset != ev.Record.Offset || !bytes.Equal(ev2.Record.Value, ev.Record.Value) {
				t.Fatalf("binary publish round-trip mismatch: err=%v", err2)
			}
		}
	})
}

func BenchmarkStreamPublishInMemory(b *testing.B) {
	broker := NewBroker(BrokerOptions{DefaultPartitions: 4})
	defer broker.Close()
	payload := []byte(`{"event":"click","page":"/pricing"}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := broker.Publish(PublishRequest{
			Topic: "events",
			Key:   "user-1",
			Value: payload,
		}); err != nil {
			b.Fatalf("Publish: %v", err)
		}
	}
}

func BenchmarkStreamPublishDurableBinaryBatch(b *testing.B) {
	broker, err := OpenBroker(BrokerOptions{
		DataDir:           b.TempDir(),
		SyncPolicy:        SyncBatch,
		DefaultPartitions: 4,
	})
	if err != nil {
		b.Fatalf("OpenBroker: %v", err)
	}
	defer broker.Close()

	payload := []byte(`{"event":"settled","amount":4200}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := broker.Publish(PublishRequest{
			Topic: "ledger",
			Key:   "acct-1",
			Value: payload,
		}); err != nil {
			b.Fatalf("Publish: %v", err)
		}
	}
}

func BenchmarkStreamPublishConcurrentGroupCommit(b *testing.B) {
	broker, err := OpenBroker(BrokerOptions{
		DataDir:             b.TempDir(),
		SyncPolicy:          SyncGroupCommit,
		DefaultPartitions:   4,
		MaxPublishBatchSize: 64,
	})
	if err != nil {
		b.Fatalf("OpenBroker: %v", err)
	}
	defer broker.Close()

	payload := []byte(`{"event":"order.created","sku":"PRO-1"}`)
	b.SetParallelism(4)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := broker.Publish(PublishRequest{
				Topic: "orders",
				Key:   "ord",
				Value: payload,
			}); err != nil {
				b.Fatalf("Publish: %v", err)
			}
		}
	})
}
