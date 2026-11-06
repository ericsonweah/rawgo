package journal

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestHelperProcessLockAndCrash is invoked as a subprocess by TestSingleWriterLockAndSubprocessCrashRecovery.
func TestHelperProcessLockAndCrash(t *testing.T) {
	dir := os.Getenv("RAWGO_JOURNAL_HELPER_DIR")
	if dir == "" {
		return
	}
	mode := os.Getenv("RAWGO_JOURNAL_HELPER_MODE")
	j, err := Open(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "OPEN_ERR:%v\n", err)
		os.Exit(2)
	}
	ctx := context.Background()
	for i := 1; i <= 5; i++ {
		if _, err := j.Append(ctx, Entry{
			Kind:    "child.record",
			Key:     []byte(fmt.Sprintf("child-key-%d", i)),
			Payload: []byte(fmt.Sprintf("child-payload-%d", i)),
		}); err != nil {
			fmt.Fprintf(os.Stderr, "APPEND_ERR:%v\n", err)
			os.Exit(3)
		}
	}
	// Signal parent that lock is held and 5 durable records are committed.
	_, _ = fmt.Fprintln(os.Stdout, "READY")

	if mode == "hold_until_killed" {
		// Block forever until parent sends SIGKILL.
		select {}
	}
	_ = j.Close()
	os.Exit(0)
}

func TestSingleWriterLockAndSubprocessCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	// 1. In-process duplicate Open must fail with ErrJournalLocked.
	j1, err := Open(dir)
	if err != nil {
		t.Fatalf("Open j1 failed: %v", err)
	}
	if _, err := Open(dir); !errors.Is(err, ErrJournalLocked) {
		j1.Close()
		t.Fatalf("expected ErrJournalLocked on second in-process Open, got %v", err)
	}
	if err := j1.Close(); err != nil {
		t.Fatalf("Close j1 failed: %v", err)
	}

	// 2. Cross-process lock enforcement + SIGKILL crash recovery with leftover journal.lock.
	subDir := filepath.Join(dir, "subproc-journal")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcessLockAndCrash$")
	cmd.Env = append(os.Environ(),
		"RAWGO_JOURNAL_HELPER_DIR="+subDir,
		"RAWGO_JOURNAL_HELPER_MODE=hold_until_killed",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child process: %v", err)
	}

	readyBuf := make([]byte, 6)
	if _, err := stdout.Read(readyBuf); err != nil || !bytes.HasPrefix(readyBuf, []byte("READY")) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("child failed to reach READY: err=%v out=%q stderr=%s", err, string(readyBuf), stderr.String())
	}

	// While child holds the OS advisory lock, parent Open must fail with ErrJournalLocked.
	if _, err := Open(subDir); !errors.Is(err, ErrJournalLocked) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("expected ErrJournalLocked while child process is alive, got %v", err)
	}

	// Kill child abruptly with SIGKILL so it cannot run Close() or remove journal.lock.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("Kill child: %v", err)
	}
	_ = cmd.Wait()

	// Confirm journal.lock file still exists on disk with stale PID metadata.
	if _, err := os.Stat(filepath.Join(subDir, "journal.lock")); err != nil {
		t.Fatalf("expected leftover journal.lock on disk after SIGKILL: %v", err)
	}

	// Parent must now succeed in opening subDir and recovering all 5 durable records written before SIGKILL.
	jRecovered, err := Open(subDir)
	if err != nil {
		t.Fatalf("Open after child SIGKILL failed: %v", err)
	}
	defer jRecovered.Close()

	wm := jRecovered.Watermarks()
	if wm.FirstSeq != 1 || wm.DurableSeq != 5 {
		t.Fatalf("expected FirstSeq=1 DurableSeq=5 after subprocess crash recovery, got %+v", wm)
	}
	for seq := uint64(1); seq <= 5; seq++ {
		rec, err := jRecovered.Get(ctx, seq)
		if err != nil {
			t.Fatalf("Get(%d) after crash failed: %v", seq, err)
		}
		wantPayload := fmt.Sprintf("child-payload-%d", seq)
		if string(rec.Payload) != wantPayload {
			t.Fatalf("seq %d payload=%q, want %q", seq, string(rec.Payload), wantPayload)
		}
	}
}

func TestShortWritesUncertainCommitsAndTailRecovery(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	j, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	for i := 1; i <= 3; i++ {
		if _, err := j.AppendBytes(ctx, []byte(fmt.Sprintf("committed-record-%d", i))); err != nil {
			t.Fatalf("Append %d failed: %v", i, err)
		}
	}

	// Inject a short write on the 4th append.
	j.SetFaultInjector(func(op FaultOp, segmentID uint64, seq uint64) error {
		if op == FaultSegmentShortWrite {
			return errors.New("simulated power interruption mid-frame")
		}
		return nil
	})

	_, shortErr := j.AppendBytes(ctx, []byte("uncommitted-partial-record-4-payload"))
	if !errors.Is(shortErr, ErrUncertainCommit) {
		t.Fatalf("expected ErrUncertainCommit on short write, got %v", shortErr)
	}
	var uce *UncertainCommitError
	if !errors.As(shortErr, &uce) || uce.FirstSeq != 4 || uce.LastSeq != 4 {
		t.Fatalf("expected UncertainCommitError with FirstSeq=4 LastSeq=4, got %+v", uce)
	}

	// Writer must now be fail-closed (ErrJournalUnhealthy) until reopened.
	if _, err := j.AppendBytes(ctx, []byte("after-unhealthy")); !errors.Is(err, ErrJournalUnhealthy) {
		t.Fatalf("expected ErrJournalUnhealthy after short write, got %v", err)
	}
	_ = j.Close()

	// Read-only Verify must report HasIncompleteTail and return ErrIncompleteTail.
	vReport, vErr := Verify(dir)
	if !errors.Is(vErr, ErrIncompleteTail) || !vReport.HasIncompleteTail || vReport.IncompleteTailBytes <= 0 {
		t.Fatalf("expected Verify to detect incomplete tail: report=%+v err=%v", vReport, vErr)
	}

	// Open with StrictRejectIncompleteTail=true must fail without modifying the segment file.
	if _, err := Open(dir, Options{StrictRejectIncompleteTail: true}); !errors.Is(err, ErrIncompleteTail) {
		t.Fatalf("expected ErrIncompleteTail under StrictRejectIncompleteTail, got %v", err)
	}

	// Explicit RepairUncommittedTail truncates the partial frame and preserves seq 1..3.
	repReport, err := RepairUncommittedTail(dir)
	if err != nil {
		t.Fatalf("RepairUncommittedTail failed: %v", err)
	}
	if repReport.BytesRemoved <= 0 || repReport.NewDurableSeq != 3 {
		t.Fatalf("unexpected RepairReport: %+v", repReport)
	}

	// Verify is now clean.
	vClean, err := Verify(dir)
	if err != nil || !vClean.Valid || vClean.LastSeq != 3 {
		t.Fatalf("expected clean Verify after repair: report=%+v err=%v", vClean, err)
	}

	// Reopen and append seq 4 cleanly.
	j2, err := Open(dir)
	if err != nil {
		t.Fatalf("Reopen after repair failed: %v", err)
	}
	defer j2.Close()

	res4, err := j2.AppendBytes(ctx, []byte("clean-record-4"))
	if err != nil || res4.Seq != 4 {
		t.Fatalf("expected new Append after tail repair to get seq 4, got %+v err=%v", res4, err)
	}
}

func TestAtomicBatchInterruptedTailVsInteriorAndDurableCorruption(t *testing.T) {
	ctx := context.Background()

	// 1. Incomplete multi-record AppendBatch at EOF of active segment rolls back entire batch.
	dirBatch := t.TempDir()
	j, err := Open(dirBatch)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := j.AppendBytes(ctx, []byte(fmt.Sprintf("durable-%d", i))); err != nil {
			t.Fatalf("Append %d failed: %v", i, err)
		}
	}
	// Sync so MANIFEST records DurableSeq = 2.
	if _, err := j.Sync(ctx); err != nil {
		t.Fatalf("Sync failed: %v", err)
	}

	// Write a 3-record batch (seq 3, 4, 5), then simulate crash before MANIFEST updates by truncating half of seq 5 on disk.
	batchRes, err := j.AppendBatch(ctx, []Entry{
		{Kind: "tx.step", Payload: []byte("step-1")},
		{Kind: "tx.step", Payload: []byte("step-2")},
		{Kind: "tx.step", Payload: []byte("step-3-long-payload")},
	})
	if err != nil {
		t.Fatalf("AppendBatch failed: %v", err)
	}
	// Revert MANIFEST back to DurableSeq=2 as if crash occurred before close/manifest sync, and chop 10 bytes off the end of seg-1.
	seg1Path := filepath.Join(dirBatch, "segments", fmt.Sprintf("seg-%020d.jnl", batchRes.SegmentID))
	j.mu.Lock()
	j.durableSeq = 2
	j.acceptedSeq = 2
	j.segments[0].lastSeq = 2
	j.segments[0].recordCount = 2
	j.segments[0].byteSize = batchRes.FirstOffset
	_ = j.writeManifestLocked()
	_ = j.activeFile.Close()
	j.activeFile = nil
	j.mu.Unlock()
	_ = j.Close()

	st, err := os.Stat(seg1Path)
	if err != nil {
		t.Fatalf("Stat seg1: %v", err)
	}
	// Chop 10 bytes from the 3rd record of the batch so records 3 & 4 are complete frames on disk, but record 5 is torn.
	if err := os.Truncate(seg1Path, st.Size()-10); err != nil {
		t.Fatalf("Truncate seg1: %v", err)
	}

	jRecovered, err := Open(dirBatch)
	if err != nil {
		t.Fatalf("Open with torn batch tail failed: %v", err)
	}
	recStats := jRecovered.Stats().LastRecovery
	if !recStats.IncompleteTailTruncated || recStats.TruncatedFrames != 3 || jRecovered.DurableSeq() != 2 {
		jRecovered.Close()
		t.Fatalf("expected all 3 frames of uncommitted atomic batch to be rolled back to seq 2, got stats=%+v durableSeq=%d",
			recStats, jRecovered.DurableSeq())
	}
	jRecovered.Close()

	// 2. Interior payload corruption MUST fail closed with ErrCorruptJournal (never skipped or truncated).
	dirCorrupt := t.TempDir()
	jC, err := Open(dirCorrupt)
	if err != nil {
		t.Fatalf("Open dirCorrupt: %v", err)
	}
	r1, _ := jC.AppendBytes(ctx, []byte("record-one-payload"))
	_, _ = jC.AppendBytes(ctx, []byte("record-two-payload"))
	_ = jC.Close()

	segCorruptPath := filepath.Join(dirCorrupt, "segments", fmt.Sprintf("seg-%020d.jnl", r1.Position.SegmentID))
	rawSeg, err := os.ReadFile(segCorruptPath)
	if err != nil {
		t.Fatalf("ReadFile segCorrupt: %v", err)
	}
	// Flip a byte inside record 1's payload (interior record).
	corruptOffset := int(r1.Position.Offset) + FrameHeaderSize + 2
	rawSeg[corruptOffset] ^= 0xFF
	if err := os.WriteFile(segCorruptPath, rawSeg, 0o600); err != nil {
		t.Fatalf("WriteFile segCorrupt: %v", err)
	}

	if _, err := Open(dirCorrupt); !errors.Is(err, ErrCorruptJournal) {
		t.Fatalf("expected ErrCorruptJournal on interior record CRC mismatch, got %v", err)
	}
	if _, err := Verify(dirCorrupt); !errors.Is(err, ErrCorruptJournal) {
		t.Fatalf("expected Verify to fail with ErrCorruptJournal on interior corruption, got %v", err)
	}

	// 3. Truncation of acknowledged durable record (below MANIFEST.DurableSeq) MUST fail closed.
	dirLostDurable := t.TempDir()
	jLD, err := Open(dirLostDurable)
	if err != nil {
		t.Fatalf("Open dirLostDurable: %v", err)
	}
	_, _ = jLD.AppendBytes(ctx, []byte("durable-1"))
	r2, _ := jLD.AppendBytes(ctx, []byte("durable-2"))
	_ = jLD.Close() // MANIFEST now has DurableSeq = 2.

	segLDPath := filepath.Join(dirLostDurable, "segments", fmt.Sprintf("seg-%020d.jnl", r2.Position.SegmentID))
	// Truncate the last 5 bytes of durable record 2.
	stLD, _ := os.Stat(segLDPath)
	_ = os.Truncate(segLDPath, stLD.Size()-5)

	if _, err := Open(dirLostDurable); !errors.Is(err, ErrCorruptJournal) {
		t.Fatalf("expected Open to fail closed when acknowledged durable record 2 is truncated, got %v", err)
	}

	// 4. Unsupported segment format version MUST fail with ErrUnsupportedVersion.
	dirBadVer := t.TempDir()
	jBV, _ := Open(dirBadVer)
	_, _ = jBV.AppendBytes(ctx, []byte("v1-record"))
	_ = jBV.Close()

	segBVPath := filepath.Join(dirBadVer, "segments", "seg-00000000000000000001.jnl")
	rawBV, _ := os.ReadFile(segBVPath)
	binary.BigEndian.PutUint16(rawBV[8:10], 99) // version 99
	_ = os.WriteFile(segBVPath, rawBV, 0o600)

	if _, err := Open(dirBadVer); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("expected ErrUnsupportedVersion for segment version 99, got %v", err)
	}
}

func TestDerivedIndexRebuildAndFaultInjection(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	j, err := Open(dir, Options{MaxSegmentRecords: 3})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	for i := 1; i <= 7; i++ {
		if _, err := j.AppendBytes(ctx, []byte(fmt.Sprintf("rec-%d", i))); err != nil {
			t.Fatalf("Append %d failed: %v", i, err)
		}
	}

	// Test fault injection on Sync, Manifest, and Checkpoint writes.
	j.SetFaultInjector(func(op FaultOp, segmentID uint64, seq uint64) error {
		if op == FaultSegmentSync {
			return errors.New("simulated EIO on fsync")
		}
		return nil
	})
	if _, err := j.AppendBytes(ctx, []byte("sync-fail-rec")); !errors.Is(err, ErrSyncFailed) {
		t.Fatalf("expected ErrSyncFailed when FaultSegmentSync injected, got %v", err)
	}
	// Clean rollback on sync failure should keep DurableSeq and AcceptedSeq at 7.
	if j.Watermarks().AcceptedSeq != 7 {
		t.Fatalf("expected clean rollback to AcceptedSeq=7 on sync failure, got %+v", j.Watermarks())
	}

	j.SetFaultInjector(func(op FaultOp, segmentID uint64, seq uint64) error {
		if op == FaultCheckpointRename {
			return errors.New("simulated checkpoint rename failure")
		}
		return nil
	})
	if _, err := j.SaveCheckpoint(ctx, "worker-a", 5, nil); err == nil {
		t.Fatalf("expected error on FaultCheckpointRename")
	}
	j.SetFaultInjector(nil)
	if _, err := j.SaveCheckpoint(ctx, "worker-a", 5, map[string]string{"ok": "true"}); err != nil {
		t.Fatalf("SaveCheckpoint after clearing fault failed: %v", err)
	}

	if err := j.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Delete seg-1.idx, corrupt seg-2.idx, and leave leftover .tmp files.
	segDir := filepath.Join(dir, "segments")
	_ = os.Remove(filepath.Join(segDir, "seg-00000000000000000001.idx"))
	_ = os.WriteFile(filepath.Join(segDir, "seg-00000000000000000002.idx"), []byte("corrupt-idx"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "MANIFEST.tmp"), []byte("partial"), 0o600)
	_ = os.WriteFile(filepath.Join(segDir, "seg-00000000000000000001.idx.tmp"), []byte("partial"), 0o600)

	vRep, err := Verify(dir)
	if err != nil || !vRep.Valid || vRep.StaleOrMissingIndexes != 2 {
		t.Fatalf("expected Verify to succeed with StaleOrMissingIndexes=2, got %+v err=%v", vRep, err)
	}

	jReopen, err := Open(dir)
	if err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	defer jReopen.Close()

	recRep := jReopen.Stats().LastRecovery
	if recRep.IndexesRebuilt != 2 || recRep.TempFilesCleaned != 2 {
		t.Fatalf("expected IndexesRebuilt=2 and TempFilesCleaned=2, got %+v", recRep)
	}
	for seq := uint64(1); seq <= 7; seq++ {
		r, err := jReopen.Get(ctx, seq)
		if err != nil || string(r.Payload) != fmt.Sprintf("rec-%d", seq) {
			t.Fatalf("Get(%d) after index rebuild failed: %+v err=%v", seq, r, err)
		}
	}
}

func TestRetentionReaderPinsCheckpointsAndInterruptedCleanup(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	j, err := Open(dir, Options{MaxSegmentRecords: 5})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	// Append 20 records across 4 segments (1..5, 6..10, 11..15, 16..20).
	for i := 1; i <= 20; i++ {
		if _, err := j.AppendBytes(ctx, []byte(fmt.Sprintf("item-%d", i))); err != nil {
			t.Fatalf("Append %d failed: %v", i, err)
		}
	}

	// Pin segment 1 with an open Reader at seq 2.
	reader, err := j.OpenReader(2)
	if err != nil {
		t.Fatalf("OpenReader(2) failed: %v", err)
	}

	// Attempt to compact before seq 15 while reader pins seq 2: 0 segments should be removed.
	retPinned, err := j.CompactBefore(ctx, 15)
	if err != nil {
		t.Fatalf("CompactBefore while pinned failed: %v", err)
	}
	if retPinned.SegmentsRemoved != 0 || !retPinned.PinnedByReaders || retPinned.PinnedFloorSeq != 2 {
		t.Fatalf("expected retention to be blocked by active reader pin at seq 2, got %+v", retPinned)
	}
	_ = reader.Close()

	// Save a consumer checkpoint at seq 8 (in segment 2: 6..10) and compact with RespectActiveCheckpoints=true.
	if _, err := j.SaveCheckpoint(ctx, "analytics-consumer", 8, nil); err != nil {
		t.Fatalf("SaveCheckpoint failed: %v", err)
	}
	retChk, err := j.ApplyRetention(ctx, RetentionPolicy{
		MinRetainedSeq:           16,
		RespectActiveCheckpoints: true,
	})
	if err != nil {
		t.Fatalf("ApplyRetention with RespectActiveCheckpoints failed: %v", err)
	}
	// Segment 1 (1..5) should be removed, while Segment 2 (6..10) is protected by checkpoint at seq 8.
	if retChk.SegmentsRemoved != 1 || retChk.NewFirstSeq != 6 || !retChk.PinnedByReaders || retChk.PinnedFloorSeq != 8 {
		t.Fatalf("expected 1 segment removed and NewFirstSeq=6 protected by checkpoint 8, got %+v", retChk)
	}

	// Verify cursor truncation reporting on ReadRange(1, 5).
	win, err := j.ReadRange(ctx, 1, 3)
	if err != nil {
		t.Fatalf("ReadRange(1, 3) after retention failed: %v", err)
	}
	if !win.Truncated || win.GapFromSeq != 1 || win.GapToSeq != 5 || len(win.Records) != 3 || win.Records[0].Seq != 6 {
		t.Fatalf("unexpected ReadWindow after retention: %+v", win)
	}

	// FailOnTruncatedCursor must return ErrCursorTruncated (wrapping ErrCursorOutOfRange).
	_, err = j.ReadRangeWithOptions(ctx, 1, 3, ReadOptions{FailOnTruncatedCursor: true})
	if !errors.Is(err, ErrCursorTruncated) || !errors.Is(err, ErrCursorOutOfRange) {
		t.Fatalf("expected ErrCursorTruncated / ErrCursorOutOfRange, got %v", err)
	}

	// Simulate interrupted retention file deletion on segment 2 (6..10):
	// MANIFEST is updated to NewFirstSeq=11, but FaultRetentionDelete prevents unlinking seg-2.jnl.
	j.SetFaultInjector(func(op FaultOp, segmentID uint64, seq uint64) error {
		if op == FaultRetentionDelete {
			return errors.New("simulated crash before unlink")
		}
		return nil
	})
	_, delErr := j.CompactBefore(ctx, 11)
	if delErr == nil {
		t.Fatalf("expected FaultRetentionDelete error")
	}
	j.SetFaultInjector(nil)
	_ = j.Close()

	// Reopening must reconcile MANIFEST and clean up the orphaned seg-2 file automatically.
	jRec, err := Open(dir)
	if err != nil {
		t.Fatalf("Reopen after interrupted retention failed: %v", err)
	}
	defer jRec.Close()

	if jRec.Stats().LastRecovery.OrphanSegmentsRemoved != 1 || jRec.Watermarks().FirstSeq != 11 {
		t.Fatalf("expected OrphanSegmentsRemoved=1 and FirstSeq=11, got stats=%+v wm=%+v",
			jRec.Stats().LastRecovery, jRec.Watermarks())
	}
}

func TestExplicitDestructiveTruncateAfter(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	j, err := Open(dir, Options{MaxSegmentRecords: 5})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	for i := 1; i <= 15; i++ {
		if _, err := j.AppendBytes(ctx, []byte(fmt.Sprintf("payload-%d", i))); err != nil {
			t.Fatalf("Append %d failed: %v", i, err)
		}
	}
	if _, err := j.SaveCheckpoint(ctx, "consumer-1", 14, nil); err != nil {
		t.Fatalf("SaveCheckpoint failed: %v", err)
	}
	_ = j.Close()

	// Corrupt segment 3 (records 11..15) so normal Open fails.
	seg3Path := filepath.Join(dir, "segments", "seg-00000000000000000003.jnl")
	_ = os.WriteFile(seg3Path, []byte("destroyed-segment-3"), 0o600)
	if _, err := Open(dir); !errors.Is(err, ErrCorruptJournal) {
		t.Fatalf("expected ErrCorruptJournal after destroying seg 3, got %v", err)
	}

	// Operator explicitly invokes destructive TruncateAfter(dir, 8) to salvage records 1..8.
	rep, err := TruncateAfter(dir, 8)
	if err != nil {
		t.Fatalf("TruncateAfter(8) failed: %v", err)
	}
	if rep.NewLastSeq != 8 || rep.NewDurableSeq != 8 || rep.SegmentsRemoved != 1 {
		t.Fatalf("unexpected TruncateAfter report: %+v", rep)
	}

	// Reopen and verify records 1..8 are intact, checkpoint was clamped to 8, and next append gets seq 9.
	j2, err := Open(dir)
	if err != nil {
		t.Fatalf("Open after TruncateAfter(8) failed: %v", err)
	}
	defer j2.Close()

	cp, ok, err := j2.LoadCheckpoint(ctx, "consumer-1")
	if err != nil || !ok || cp.Seq != 8 {
		t.Fatalf("expected consumer-1 checkpoint clamped to 8, got %+v ok=%v err=%v", cp, ok, err)
	}
	res9, err := j2.AppendBytes(ctx, []byte("fresh-payload-9"))
	if err != nil || res9.Seq != 9 {
		t.Fatalf("expected seq 9 on append after TruncateAfter(8), got %+v err=%v", res9, err)
	}
}

func TestReferenceModelInvariantAcrossRotationsRetentionsAndRestarts(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	type modelRecord struct {
		seq     uint64
		kind    string
		key     string
		payload string
	}
	var (
		model     []modelRecord
		minRetSeq uint64 = 1
	)

	opts := Options{
		MaxSegmentRecords: 4,
	}
	j, err := Open(dir, opts)
	if err != nil {
		t.Fatalf("initial Open failed: %v", err)
	}

	assertMatchesModel := func(step string) {
		t.Helper()
		wm := j.Watermarks()
		if len(model) == 0 {
			if wm.DurableSeq != 0 {
				t.Fatalf("[%s] expected DurableSeq=0, got %+v", step, wm)
			}
			return
		}
		expectedLast := model[len(model)-1].seq
		expectedFirst := model[0].seq
		if wm.DurableSeq != expectedLast || wm.FirstSeq != expectedFirst {
			t.Fatalf("[%s] watermark mismatch: got FirstSeq=%d DurableSeq=%d, want FirstSeq=%d DurableSeq=%d",
				step, wm.FirstSeq, wm.DurableSeq, expectedFirst, expectedLast)
		}

		var got []modelRecord
		_, err := j.Replay(ctx, minRetSeq, func(r Record) error {
			got = append(got, modelRecord{
				seq:     r.Seq,
				kind:    r.Kind,
				key:     string(r.Key),
				payload: string(r.Payload),
			})
			return nil
		})
		if err != nil {
			t.Fatalf("[%s] Replay failed: %v", step, err)
		}
		if len(got) != len(model) {
			t.Fatalf("[%s] Replay count=%d, want %d", step, len(got), len(model))
		}
		for i := range model {
			if got[i] != model[i] {
				t.Fatalf("[%s] record %d mismatch: got %+v, want %+v", step, i, got[i], model[i])
			}
		}
	}

	nextSeq := uint64(1)
	for cycle := 0; cycle < 5; cycle++ {
		// Append 3 single records.
		for i := 0; i < 3; i++ {
			k := fmt.Sprintf("k-%d", nextSeq)
			p := fmt.Sprintf("payload-%d-cycle-%d", nextSeq, cycle)
			res, err := j.Append(ctx, Entry{Kind: "evt.single", Key: []byte(k), Payload: []byte(p)})
			if err != nil || res.Seq != nextSeq {
				t.Fatalf("cycle %d single append failed: res=%+v err=%v", cycle, res, err)
			}
			model = append(model, modelRecord{seq: nextSeq, kind: "evt.single", key: k, payload: p})
			nextSeq++
		}

		// Append a 2-record atomic batch.
		bEntries := []Entry{
			{Kind: "evt.batch", Key: []byte(fmt.Sprintf("k-%d", nextSeq)), Payload: []byte(fmt.Sprintf("batch-a-%d", nextSeq))},
			{Kind: "evt.batch", Key: []byte(fmt.Sprintf("k-%d", nextSeq+1)), Payload: []byte(fmt.Sprintf("batch-b-%d", nextSeq+1))},
		}
		bRes, err := j.AppendBatch(ctx, bEntries)
		if err != nil || bRes.FirstSeq != nextSeq || bRes.LastSeq != nextSeq+1 {
			t.Fatalf("cycle %d batch append failed: res=%+v err=%v", cycle, bRes, err)
		}
		for idx, be := range bEntries {
			s := nextSeq + uint64(idx)
			model = append(model, modelRecord{seq: s, kind: be.Kind, key: string(be.Key), payload: string(be.Payload)})
		}
		nextSeq += 2

		assertMatchesModel(fmt.Sprintf("cycle-%d-after-appends", cycle))

		// Every odd cycle, compact oldest sealed segment and update model.
		if cycle%2 == 1 && len(model) > 6 {
			cutoff := model[4].seq
			retRes, err := j.CompactBefore(ctx, cutoff)
			if err != nil {
				t.Fatalf("cycle %d CompactBefore(%d) failed: %v", cycle, cutoff, err)
			}
			if retRes.NewFirstSeq > 0 {
				minRetSeq = retRes.NewFirstSeq
				var filtered []modelRecord
				for _, mr := range model {
					if mr.seq >= minRetSeq {
						filtered = append(filtered, mr)
					}
				}
				model = filtered
			}
			assertMatchesModel(fmt.Sprintf("cycle-%d-after-compact", cycle))
		}

		// Close and reopen to verify crash/restart persistence invariant.
		if err := j.Close(); err != nil {
			t.Fatalf("cycle %d Close failed: %v", cycle, err)
		}
		j, err = Open(dir, opts)
		if err != nil {
			t.Fatalf("cycle %d Reopen failed: %v", cycle, err)
		}
		assertMatchesModel(fmt.Sprintf("cycle-%d-after-reopen", cycle))
	}

	_ = j.Close()
}
