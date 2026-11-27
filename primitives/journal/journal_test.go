package journal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOpenAppendReadReplayAndWatermarks(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	j, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer j.Close()

	wm0 := j.Watermarks()
	if wm0.FirstSeq != 0 || wm0.AcceptedSeq != 0 || wm0.VisibleSeq != 0 || wm0.DurableSeq != 0 || wm0.NextSeq != 1 {
		t.Fatalf("unexpected initial watermarks: %+v", wm0)
	}

	res1, err := j.Append(ctx, Entry{
		Kind:    "order.created",
		Key:     []byte("ord-1001"),
		Headers: map[string]string{"tenant": "acme", "region": "us-east"},
		Payload: []byte(`{"id":"ord-1001","amount":4500}`),
	})
	if err != nil {
		t.Fatalf("Append 1 failed: %v", err)
	}
	if res1.Seq != 1 || !res1.Durable || res1.DurableSeq != 1 {
		t.Fatalf("unexpected Append 1 result: %+v", res1)
	}

	res2, err := j.AppendBytes(ctx, []byte("opaque-binary-payload-2"))
	if err != nil {
		t.Fatalf("AppendBytes 2 failed: %v", err)
	}
	if res2.Seq != 2 || !res2.Durable || res2.DurableSeq != 2 {
		t.Fatalf("unexpected Append 2 result: %+v", res2)
	}

	batchRes, err := j.AppendBatch(ctx, []Entry{
		{Kind: "order.item", Key: []byte("ord-1001"), Payload: []byte("item-A")},
		{Kind: "order.item", Key: []byte("ord-1001"), Payload: []byte("item-B")},
		{Kind: "order.confirmed", Key: []byte("ord-1001"), Payload: []byte("confirmed")},
	})
	if err != nil {
		t.Fatalf("AppendBatch failed: %v", err)
	}
	if batchRes.FirstSeq != 3 || batchRes.LastSeq != 5 || batchRes.Count != 3 || !batchRes.Durable || batchRes.BatchID == 0 {
		t.Fatalf("unexpected AppendBatch result: %+v", batchRes)
	}

	wm := j.Watermarks()
	if wm.FirstSeq != 1 || wm.AcceptedSeq != 5 || wm.VisibleSeq != 5 || wm.DurableSeq != 5 || wm.NextSeq != 6 {
		t.Fatalf("unexpected watermarks after 5 records: %+v", wm)
	}

	// Point lookup via Get.
	rec1, err := j.Get(ctx, 1)
	if err != nil {
		t.Fatalf("Get(1) failed: %v", err)
	}
	if rec1.Seq != 1 || rec1.Kind != "order.created" || string(rec1.Key) != "ord-1001" || rec1.Headers["tenant"] != "acme" || !rec1.Durable {
		t.Fatalf("unexpected Get(1) record: %+v", rec1)
	}
	rec4, err := j.Get(ctx, 4)
	if err != nil {
		t.Fatalf("Get(4) failed: %v", err)
	}
	if rec4.BatchID != batchRes.BatchID || rec4.BatchIndex != 1 || rec4.BatchSize != 3 || string(rec4.Payload) != "item-B" {
		t.Fatalf("unexpected batch metadata on seq 4: %+v", rec4)
	}

	if _, err := j.Get(ctx, 99); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("expected ErrRecordNotFound for seq 99, got %v", err)
	}

	// Ordered range read.
	win, err := j.ReadRange(ctx, 2, 3)
	if err != nil {
		t.Fatalf("ReadRange(2, 3) failed: %v", err)
	}
	if len(win.Records) != 3 || win.Records[0].Seq != 2 || win.Records[2].Seq != 4 || win.LastSeq != 4 {
		t.Fatalf("unexpected ReadRange window: %+v", win)
	}

	// Replay with callback invoking SaveCheckpoint and Watermarks (verifies no lock re-entrancy deadlock).
	var replayedSeqs []uint64
	summary, err := j.Replay(ctx, 1, func(r Record) error {
		replayedSeqs = append(replayedSeqs, r.Seq)
		_ = j.Watermarks()
		if r.Seq == 3 {
			if _, err := j.SaveCheckpoint(ctx, "projection-worker", r.Seq, map[string]string{"stage": "mid"}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if summary.RecordsReplayed != 5 || summary.FirstReplayedSeq != 1 || summary.LastReplayedSeq != 5 {
		t.Fatalf("unexpected ReplaySummary: %+v", summary)
	}
	if len(replayedSeqs) != 5 {
		t.Fatalf("expected 5 replayed seqs, got %v", replayedSeqs)
	}

	// Filtered Replay by Kind.
	var itemCount int
	_, err = j.ReplayWithOptions(ctx, 1, ReadOptions{FilterKind: "order.item"}, func(r Record) error {
		itemCount++
		return nil
	})
	if err != nil || itemCount != 2 {
		t.Fatalf("expected 2 filtered order.item records, got count=%d err=%v", itemCount, err)
	}
}

func TestBufferOwnershipAndImmutability(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	j, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer j.Close()

	callerKey := []byte("mutable-key")
	callerHeaders := map[string]string{"h1": "initial"}
	callerPayload := []byte("original-payload-bytes")

	res, err := j.Append(ctx, Entry{
		Kind:    "test.ownership",
		Key:     callerKey,
		Headers: callerHeaders,
		Payload: callerPayload,
	})
	if err != nil {
		t.Fatalf("Append failed: %v", err)
	}

	// Mutate caller buffers immediately after Append.
	callerKey[0] = 'X'
	callerHeaders["h1"] = "mutated"
	callerHeaders["h2"] = "injected"
	callerPayload[0] = 'Z'

	recA, err := j.Get(ctx, res.Seq)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if string(recA.Key) != "mutable-key" || recA.Headers["h1"] != "initial" || len(recA.Headers) != 1 || string(recA.Payload) != "original-payload-bytes" {
		t.Fatalf("caller buffer mutation leaked into stored record: %+v", recA)
	}

	// Mutate returned Record fields and verify subsequent reads remain unaffected.
	recA.Key[0] = 'Q'
	recA.Headers["h1"] = "corrupted-by-reader"
	recA.Payload[0] = 'Y'

	recB, err := j.Get(ctx, res.Seq)
	if err != nil {
		t.Fatalf("second Get failed: %v", err)
	}
	if string(recB.Key) != "mutable-key" || recB.Headers["h1"] != "initial" || string(recB.Payload) != "original-payload-bytes" {
		t.Fatalf("returned Record mutation leaked into subsequent read: %+v", recB)
	}
}

func TestDurabilityPoliciesAndWatermarks(t *testing.T) {
	ctx := context.Background()

	// 1. DurabilitySyncOnDemand: AcceptedSeq & VisibleSeq advance immediately; DurableSeq advances on Sync or Close.
	dirOnDemand := t.TempDir()
	jOD, err := Open(dirOnDemand, Options{
		DurabilityPolicy: DurabilitySyncOnDemand,
	})
	if err != nil {
		t.Fatalf("Open SyncOnDemand failed: %v", err)
	}
	r1, err := jOD.AppendBytes(ctx, []byte("unsynced-1"))
	if err != nil {
		t.Fatalf("Append 1 failed: %v", err)
	}
	if r1.Durable || r1.DurableSeq != 0 {
		t.Fatalf("expected Durable=false and DurableSeq=0 under SyncOnDemand, got %+v", r1)
	}
	wm := jOD.Watermarks()
	if wm.AcceptedSeq != 1 || wm.VisibleSeq != 1 || wm.DurableSeq != 0 {
		t.Fatalf("unexpected watermarks before Sync: %+v", wm)
	}
	gotRec, err := jOD.Get(ctx, 1)
	if err != nil {
		t.Fatalf("Get(1) failed: %v", err)
	}
	if gotRec.Durable {
		t.Fatalf("expected Record.Durable=false before Sync")
	}

	dSeq, err := jOD.Sync(ctx)
	if err != nil || dSeq != 1 {
		t.Fatalf("Sync failed: dSeq=%d err=%v", dSeq, err)
	}
	gotRecAfter, err := jOD.Get(ctx, 1)
	if err != nil || !gotRecAfter.Durable {
		t.Fatalf("expected Record.Durable=true after Sync, got %+v err=%v", gotRecAfter, err)
	}
	if err := jOD.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// 2. DurabilitySyncBatch: coalesces concurrent writers into group-commit batches.
	dirBatch := t.TempDir()
	jBatch, err := Open(dirBatch, Options{
		DurabilityPolicy:    DurabilitySyncBatch,
		BatchSyncMaxDelay:   3 * time.Millisecond,
		BatchSyncMaxRecords: 16,
	})
	if err != nil {
		t.Fatalf("Open SyncBatch failed: %v", err)
	}
	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			res, err := jBatch.AppendBytes(ctx, []byte(fmt.Sprintf("batch-worker-%d", id)))
			if err != nil {
				errs <- err
				return
			}
			if !res.Durable {
				errs <- fmt.Errorf("expected Durable=true in DurabilitySyncBatch")
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent SyncBatch append error: %v", err)
	}
	st := jBatch.Stats()
	if st.DurableSeq != workers || st.GroupCommitCoalesced == 0 {
		t.Fatalf("expected DurableSeq=%d and GroupCommitCoalesced > 0, got %+v", workers, st)
	}
	if err := jBatch.Close(); err != nil {
		t.Fatalf("Close jBatch failed: %v", err)
	}
}

func TestReaderPayloadStreamingAndFollowerLiveTailing(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	j, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer j.Close()

	payloads := []string{
		strings.Repeat("alpha-stream-", 200),
		strings.Repeat("bravo-stream-", 300),
		strings.Repeat("charlie-stream-", 150),
	}
	for i, p := range payloads {
		if _, err := j.Append(ctx, Entry{
			Kind:    "blob.chunk",
			Key:     []byte(fmt.Sprintf("k-%d", i+1)),
			Payload: []byte(p),
		}); err != nil {
			t.Fatalf("Append %d failed: %v", i+1, err)
		}
	}

	// Stream payloads via Reader.OpenPayloadReader (native io.ReadCloser).
	reader, err := j.OpenReader(1)
	if err != nil {
		t.Fatalf("OpenReader failed: %v", err)
	}
	defer reader.Close()

	for i, want := range payloads {
		meta, rc, err := reader.OpenPayloadReader(ctx)
		if err != nil {
			t.Fatalf("OpenPayloadReader %d failed: %v", i+1, err)
		}
		if meta.Seq != uint64(i+1) || meta.PayloadSize != len(want) {
			rc.Close()
			t.Fatalf("unexpected RecordMeta: %+v", meta)
		}
		var buf bytes.Buffer
		if _, err := io.Copy(&buf, rc); err != nil {
			rc.Close()
			t.Fatalf("io.Copy payload %d failed: %v", i+1, err)
		}
		if err := rc.Close(); err != nil {
			t.Fatalf("rc.Close %d failed: %v", i+1, err)
		}
		if buf.String() != want {
			t.Fatalf("payload %d mismatch: got len %d, want len %d", i+1, buf.Len(), len(want))
		}
	}
	if _, _, err := reader.OpenPayloadReader(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF at end of stream, got %v", err)
	}

	// Seek back to seq 2 and read with Next.
	if err := reader.Seek(2); err != nil {
		t.Fatalf("Seek(2) failed: %v", err)
	}
	rec2, err := reader.Next(ctx)
	if err != nil || rec2.Seq != 2 {
		t.Fatalf("Next after Seek(2) failed: rec=%+v err=%v", rec2, err)
	}

	// Live Follower tailing from seq 3 across new appends.
	follower, err := j.Follow(ctx, 3)
	if err != nil {
		t.Fatalf("Follow(3) failed: %v", err)
	}
	defer follower.Close()

	// Seq 3 is already present.
	fRec3, err := follower.Next(ctx)
	if err != nil || fRec3.Seq != 3 {
		t.Fatalf("Follower.Next for seq 3 failed: %+v err=%v", fRec3, err)
	}

	// Append seq 4 asynchronously and verify Follower wakes up promptly.
	go func() {
		time.Sleep(15 * time.Millisecond)
		_, _ = j.AppendBytes(context.Background(), []byte("live-tailed-4"))
	}()

	followCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	fRec4, err := follower.Next(followCtx)
	if err != nil {
		t.Fatalf("Follower.Next for live seq 4 failed: %v", err)
	}
	if fRec4.Seq != 4 || string(fRec4.Payload) != "live-tailed-4" {
		t.Fatalf("unexpected live-tailed record: %+v", fRec4)
	}
}

func TestConcurrentAppendsReadersAndRotation(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	j, err := Open(dir, Options{
		MaxSegmentBytes:     4096, // force frequent segment rotations under concurrency
		MaxOpenSegmentFiles: 4,    // exercise LRU handle pool eviction under concurrent reads
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer j.Close()

	const (
		writers       = 8
		recsPerWriter = 30
		totalExpected = writers * recsPerWriter
	)

	var wg sync.WaitGroup
	errCh := make(chan error, writers+4)

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(writerID int) {
			defer wg.Done()
			for i := 0; i < recsPerWriter; i++ {
				payload := []byte(fmt.Sprintf("writer=%d iter=%d data=%s", writerID, i, strings.Repeat("x", 64)))
				if i%5 == 0 && i+1 < recsPerWriter {
					// Mix 2-record atomic batches with single appends.
					p2 := []byte(fmt.Sprintf("writer=%d iter=%d data=%s", writerID, i+1, strings.Repeat("y", 64)))
					if _, err := j.AppendBatch(ctx, []Entry{
						{Kind: "batch.a", Payload: payload},
						{Kind: "batch.b", Payload: p2},
					}); err != nil {
						errCh <- err
						return
					}
					i++
					continue
				}
				if _, err := j.Append(ctx, Entry{Kind: "single", Payload: payload}); err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}

	// Concurrent reader exercising ReadRange while segments rotate.
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for r := 0; r < 3; r++ {
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			for {
				select {
				case <-stopReaders:
					return
				default:
					win, err := j.ReadRange(ctx, 1, 25)
					if err != nil {
						errCh <- err
						return
					}
					for idx := 1; idx < len(win.Records); idx++ {
						if win.Records[idx].Seq != win.Records[idx-1].Seq+1 {
							errCh <- fmt.Errorf("non-contiguous ReadRange: %d -> %d", win.Records[idx-1].Seq, win.Records[idx].Seq)
							return
						}
					}
					time.Sleep(time.Millisecond)
				}
			}
		}()
	}

	wg.Wait()
	close(stopReaders)
	readerWG.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent operation error: %v", err)
	}

	wm := j.Watermarks()
	if wm.DurableSeq != totalExpected || wm.FirstSeq != 1 {
		t.Fatalf("expected DurableSeq=%d FirstSeq=1, got %+v", totalExpected, wm)
	}
	st := j.Stats()
	if st.SegmentsRotated == 0 || st.SegmentCount < 2 {
		t.Fatalf("expected multiple rotated segments, got %+v", st)
	}

	// Replay all records and verify strict 1..totalExpected sequence ordering.
	var count uint64
	_, err = j.Replay(ctx, 1, func(r Record) error {
		count++
		if r.Seq != count {
			return fmt.Errorf("expected seq %d, got %d", count, r.Seq)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Replay verification failed: %v", err)
	}
	if count != totalExpected {
		t.Fatalf("replayed %d records, want %d", count, totalExpected)
	}
}

func TestValidationBoundsCapacityAndLifecycle(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	j, err := Open(dir, Options{
		MaxRecordBytes:   128,
		MaxKeyBytes:      16,
		MaxKindBytes:     16,
		MaxHeadersBytes:  64,
		MaxHeaderCount:   2,
		MaxBatchRecords:  3,
		MaxBatchBytes:    512,
		AdmissionPolicy:  AdmissionRejectImmediate,
		MaxPendingWrites: 1,
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer j.Close()

	if _, err := j.AppendBytes(ctx, make([]byte, 129)); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("expected ErrRecordTooLarge for payload, got %v", err)
	}
	if _, err := j.Append(ctx, Entry{Key: make([]byte, 17)}); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("expected ErrRecordTooLarge for key, got %v", err)
	}
	if _, err := j.Append(ctx, Entry{Kind: "this-kind-is-way-too-long"}); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("expected ErrRecordTooLarge for kind, got %v", err)
	}
	if _, err := j.Append(ctx, Entry{Headers: map[string]string{"a": "1", "b": "2", "c": "3"}}); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("expected ErrRecordTooLarge for header count, got %v", err)
	}
	if _, err := j.Append(ctx, Entry{Headers: map[string]string{"": "empty-key"}}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty header key, got %v", err)
	}
	if _, err := j.AppendBatch(ctx, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty batch, got %v", err)
	}
	if _, err := j.AppendBatch(ctx, make([]Entry, 4)); !errors.Is(err, ErrBatchTooLarge) {
		t.Fatalf("expected ErrBatchTooLarge for 4 entries, got %v", err)
	}
	if _, err := j.SaveCheckpoint(ctx, "../traversal", 1, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for unsafe consumerID, got %v", err)
	}

	// Pre-cancelled context before admission must return context.Canceled and NOT ErrUncertainCommit.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := j.AppendBytes(canceledCtx, []byte("never-admitted")); !errors.Is(err, context.Canceled) || errors.Is(err, ErrUncertainCommit) {
		t.Fatalf("expected clean context.Canceled before admission, got %v", err)
	}
	if j.Watermarks().AcceptedSeq != 0 {
		t.Fatalf("cancelled append must not advance AcceptedSeq")
	}

	// ShutdownAdmission rejects new writes while reads still succeed.
	if _, err := j.AppendBytes(ctx, []byte("last-accepted")); err != nil {
		t.Fatalf("Append before ShutdownAdmission failed: %v", err)
	}
	j.ShutdownAdmission()
	if _, err := j.AppendBytes(ctx, []byte("rejected")); !errors.Is(err, ErrAdmissionClosed) {
		t.Fatalf("expected ErrAdmissionClosed after ShutdownAdmission, got %v", err)
	}
	if rec, err := j.Get(ctx, 1); err != nil || string(rec.Payload) != "last-accepted" {
		t.Fatalf("Get after ShutdownAdmission failed: %+v err=%v", rec, err)
	}

	if err := j.Drain(ctx); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}
	if err := j.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := j.Get(ctx, 1); !errors.Is(err, ErrJournalClosed) {
		t.Fatalf("expected ErrJournalClosed after Close, got %v", err)
	}
}

func TestMaxTotalBytesAndObserverRedaction(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	var events []JournalEvent
	var evMu sync.Mutex

	j, err := Open(dir, Options{
		MaxSegmentBytes: 256,
		MaxTotalBytes:   600,
		Observer: func(ev JournalEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer j.Close()

	secretPayload := "SECRET_API_TOKEN_998877"
	// Append until MaxTotalBytes is reached.
	var hitCap bool
	for i := 0; i < 20; i++ {
		_, err := j.Append(ctx, Entry{
			Kind:    "secret.event",
			Key:     []byte("SECRET_KEY_ID"),
			Headers: map[string]string{"authorization": "Bearer TOP_SECRET"},
			Payload: []byte(secretPayload),
		})
		if errors.Is(err, ErrStorageLimitReached) {
			hitCap = true
			break
		}
		if err != nil {
			t.Fatalf("unexpected error at iter %d: %v", i, err)
		}
	}
	if !hitCap {
		t.Fatalf("expected ErrStorageLimitReached when exceeding MaxTotalBytes without AutoRetention")
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(events) == 0 {
		t.Fatalf("expected Observer events to be emitted")
	}
	for _, ev := range events {
		formatted := fmt.Sprintf("%+v", ev)
		if strings.Contains(formatted, secretPayload) || strings.Contains(formatted, "SECRET_KEY_ID") || strings.Contains(formatted, "TOP_SECRET") {
			t.Fatalf("Observer event leaked secret payload/key/header: %s", formatted)
		}
	}

	// Verify restrictive directory/file permissions on Unix.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "MANIFEST"))
		if err != nil {
			t.Fatalf("stat MANIFEST: %v", err)
		}
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Fatalf("expected MANIFEST permissions to exclude group/other access (0600), got %04o", perm)
		}
	}
}
