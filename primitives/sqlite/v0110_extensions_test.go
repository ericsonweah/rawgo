package sqlite

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
)

// ============================================================================
// 1. Online Physical WAL-Frame Streaming Replication ("RGW1") Tests
// ============================================================================

func TestV0110WALStreamWireCodec_RoundtripAndTamperDetection(t *testing.T) {
	if Version != "v0.12.0" {
		t.Fatalf("Version = %q, want %q", Version, "v0.12.0")
	}

	page1 := make([]byte, DefaultPageSize)
	page2 := make([]byte, DefaultPageSize)
	for i := range page1 {
		page1[i] = byte((i*31 + 7) & 0xff)
		page2[i] = byte((i*17 + 99) & 0xff)
	}

	orig := &WALFrameBatch{
		Magic:         [4]byte{'R', 'G', 'W', '1'},
		GenerationID:  "0123456789abcdef0123456789abcdef",
		FromCommitSeq: 4,
		ToCommitSeq:   5,
		PageSize:      DefaultPageSize,
		DBPageCount:   12,
		Frames: []WALStreamFrame{
			{PageNo: 1, DBSizeAfterCommit: 10, Data: page1},
			{PageNo: 7, DBSizeAfterCommit: 12, Data: page2},
		},
	}

	raw, err := EncodeWALFrameBatch(orig)
	if err != nil {
		t.Fatalf("EncodeWALFrameBatch: %v", err)
	}
	if string(raw[:4]) != "RGW1" {
		t.Fatalf("wire magic = %q, want RGW1", string(raw[:4]))
	}
	if orig.BatchCRC32C == 0 || orig.Frames[0].FrameCRC32C == 0 || orig.Frames[1].FrameCRC32C == 0 {
		t.Fatalf("expected non-zero FrameCRC32C and BatchCRC32C to be populated on EncodeWALFrameBatch")
	}

	dec, err := DecodeWALFrameBatch(raw)
	if err != nil {
		t.Fatalf("DecodeWALFrameBatch: %v", err)
	}
	if dec.Magic != [4]byte{'R', 'G', 'W', '1'} ||
		dec.GenerationID != orig.GenerationID ||
		dec.FromCommitSeq != orig.FromCommitSeq ||
		dec.ToCommitSeq != orig.ToCommitSeq ||
		dec.PageSize != orig.PageSize ||
		dec.DBPageCount != orig.DBPageCount ||
		dec.BatchCRC32C != orig.BatchCRC32C ||
		len(dec.Frames) != 2 {
		t.Fatalf("decoded batch header mismatch: %+v vs %+v", dec, orig)
	}
	if !bytes.Equal(dec.Frames[0].Data, page1) || !bytes.Equal(dec.Frames[1].Data, page2) {
		t.Fatalf("decoded frame payload mismatch")
	}

	// Empty 0-frame caught-up batch roundtrip.
	emptyRaw, err := EncodeWALFrameBatch(&WALFrameBatch{
		GenerationID:  orig.GenerationID,
		FromCommitSeq: 5,
		ToCommitSeq:   5,
		PageSize:      DefaultPageSize,
		DBPageCount:   12,
	})
	if err != nil {
		t.Fatalf("EncodeWALFrameBatch(empty): %v", err)
	}
	emptyDec, err := DecodeWALFrameBatch(emptyRaw)
	if err != nil || len(emptyDec.Frames) != 0 || emptyDec.FromCommitSeq != 5 {
		t.Fatalf("DecodeWALFrameBatch(empty) = (%+v, %v)", emptyDec, err)
	}

	// Nil & invalid magic checks.
	if _, err := EncodeWALFrameBatch(nil); !errors.Is(err, ErrWALStreamCorrupt) {
		t.Fatalf("EncodeWALFrameBatch(nil) err = %v, want ErrWALStreamCorrupt", err)
	}
	if _, err := EncodeWALFrameBatch(&WALFrameBatch{
		Magic:        [4]byte{'B', 'A', 'D', '!'},
		GenerationID: "gen",
		PageSize:     DefaultPageSize,
	}); !errors.Is(err, ErrWALStreamCorrupt) {
		t.Fatalf("EncodeWALFrameBatch(bad magic) err = %v, want ErrWALStreamCorrupt", err)
	}

	// Bit-flip tamper checks across magic, header metadata, frame payload, frame CRC, and batch CRC.
	flipOffsets := []int{
		0,                // magic byte
		8,                // GenerationID byte
		len(raw) / 2,     // inside Frame 0 data
		len(raw) - 8,     // inside Frame 1 FrameCRC32C
		len(raw) - 1,     // inside BatchCRC32C
	}
	for _, idx := range flipOffsets {
		tampered := append([]byte(nil), raw...)
		tampered[idx] ^= 0x40
		if _, err := DecodeWALFrameBatch(tampered); !errors.Is(err, ErrWALStreamCorrupt) {
			t.Fatalf("flip at offset %d: got err=%v, want ErrWALStreamCorrupt", idx, err)
		}
	}

	// Truncation checks.
	for _, cut := range []int{0, 3, 20, 64, len(raw) - 5, len(raw) - 1} {
		if _, err := DecodeWALFrameBatch(raw[:cut]); !errors.Is(err, ErrWALStreamCorrupt) {
			t.Fatalf("truncation to %d bytes: got err=%v, want ErrWALStreamCorrupt", cut, err)
		}
	}
}

func TestV0110WALStreamReplication_PlaintextBootstrapMultiCommitVacuumAndSQLite3Integrity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	primaryPath := filepath.Join(dir, "primary.db")
	snapReplicaPath := filepath.Join(dir, "replica_wal.db")
	copiedReplicaPath := filepath.Join(dir, "replica_copied_delete.db")

	primary, err := OpenEngine(primaryPath)
	if err != nil {
		t.Fatalf("OpenEngine(primary): %v", err)
	}
	defer primary.Close()

	if _, err := primary.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE ledger (
			id INTEGER PRIMARY KEY,
			acct TEXT NOT NULL,
			cents INTEGER NOT NULL,
			memo TEXT NOT NULL
		);
		CREATE INDEX idx_ledger_acct ON ledger(acct);
		CREATE TABLE kv_meta (
			k TEXT PRIMARY KEY,
			v TEXT NOT NULL
		) WITHOUT ROWID;
	`); err != nil {
		t.Fatalf("primary DDL: %v", err)
	}

	if _, err := primary.Exec(ctx, `BEGIN;`); err != nil {
		t.Fatalf("begin seed: %v", err)
	}
	for i := 1; i <= 80; i++ {
		if _, err := primary.Exec(ctx, `INSERT INTO ledger VALUES (?, ?, ?, ?)`,
			i, fmt.Sprintf("acct-%02d", i%8), i*100, strings.Repeat("seed-payload-", 12)); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if _, err := primary.Exec(ctx, `INSERT INTO kv_meta VALUES ('epoch', 'v1'), ('region', 'us-east'); COMMIT;`); err != nil {
		t.Fatalf("seed commit: %v", err)
	}

	pos0 := primary.ReplicationPosition()
	if pos0.GenerationID == "" || pos0.CommitSeq == 0 || pos0.PageSize != DefaultPageSize || pos0.Encrypted {
		t.Fatalf("unexpected primary ReplicationPosition: %+v", pos0)
	}

	// Hot snapshot bootstrap while primary is in WAL mode with uncheckpointed WAL frames.
	snapPos, err := primary.SnapshotWithPosition(ctx, snapReplicaPath)
	if err != nil {
		t.Fatalf("SnapshotWithPosition: %v", err)
	}
	if snapPos.GenerationID != pos0.GenerationID || snapPos.CommitSeq != pos0.CommitSeq {
		t.Fatalf("snapPos = %+v, want GenerationID=%s CommitSeq=%d", snapPos, pos0.GenerationID, pos0.CommitSeq)
	}
	runExternalSQLite3Integrity(t, snapReplicaPath)

	// Simulate copying the snapshot file over the network to a second independent replica path.
	snapBytes, err := os.ReadFile(snapReplicaPath)
	if err != nil {
		t.Fatalf("ReadFile(snap): %v", err)
	}
	if err := os.WriteFile(copiedReplicaPath, snapBytes, 0o644); err != nil {
		t.Fatalf("WriteFile(copiedReplica): %v", err)
	}

	replicaWAL, err := OpenEngine(snapReplicaPath)
	if err != nil {
		t.Fatalf("OpenEngine(replicaWAL): %v", err)
	}
	defer replicaWAL.Close()
	if _, err := replicaWAL.Exec(ctx, `PRAGMA journal_mode = WAL;`); err != nil {
		t.Fatalf("replicaWAL set WAL: %v", err)
	}

	replicaDel, err := OpenEngine(copiedReplicaPath)
	if err != nil {
		t.Fatalf("OpenEngine(replicaDel): %v", err)
	}
	defer replicaDel.Close()

	// Wave 1: Multi-commit INSERT + UPDATE + new table creation + primary WAL checkpoint!
	if _, err := primary.Exec(ctx, `
		UPDATE ledger SET cents = cents + 55 WHERE id <= 20;
		INSERT INTO ledger VALUES (81, 'acct-99', 9900, 'post-snapshot-row-81');
	`); err != nil {
		t.Fatalf("wave1 dml: %v", err)
	}
	if _, err := primary.Exec(ctx, `
		CREATE TABLE audit_events (seq INTEGER PRIMARY KEY, tag TEXT NOT NULL);
		INSERT INTO audit_events VALUES (1, 'bootstrapped'), (2, 'replicated');
		UPDATE kv_meta SET v = 'v2' WHERE k = 'epoch';
	`); err != nil {
		t.Fatalf("wave1 ddl+dml: %v", err)
	}
	// Checkpoint & truncate primary WAL so only the in-engine replication ring holds the frames.
	if _, err := primary.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		t.Fatalf("primary wal_checkpoint(TRUNCATE): %v", err)
	}

	batch1, exportPos1, err := primary.ExportWALFramesSince(snapPos.CommitSeq)
	if err != nil {
		t.Fatalf("ExportWALFramesSince(wave1): %v", err)
	}
	if exportPos1.CommitSeq <= snapPos.CommitSeq {
		t.Fatalf("expected CommitSeq to advance: %d -> %d", snapPos.CommitSeq, exportPos1.CommitSeq)
	}

	repPos1, err := replicaWAL.ApplyWALStreamBatch(ctx, batch1)
	if err != nil {
		t.Fatalf("replicaWAL.ApplyWALStreamBatch(wave1): %v", err)
	}
	if repPos1.CommitSeq != exportPos1.CommitSeq || repPos1.GenerationID != exportPos1.GenerationID {
		t.Fatalf("repPos1 = %+v, want %+v", repPos1, exportPos1)
	}

	// Wave 2: Bulk DELETE + VACUUM shrinking DBPageCount!
	pagesBeforeShrink := primary.PageCount()
	if _, err := primary.Exec(ctx, `DELETE FROM ledger WHERE id > 10;`); err != nil {
		t.Fatalf("wave2 delete: %v", err)
	}
	if _, err := primary.Exec(ctx, `VACUUM;`); err != nil {
		t.Fatalf("wave2 vacuum: %v", err)
	}
	pagesAfterShrink := primary.PageCount()
	if pagesAfterShrink >= pagesBeforeShrink {
		t.Fatalf("expected VACUUM to shrink primary pages: before=%d after=%d", pagesBeforeShrink, pagesAfterShrink)
	}

	batch2, exportPos2, err := primary.ExportWALFramesSince(exportPos1.CommitSeq)
	if err != nil {
		t.Fatalf("ExportWALFramesSince(wave2): %v", err)
	}
	repPos2, err := replicaWAL.ApplyWALStreamBatch(ctx, batch2)
	if err != nil {
		t.Fatalf("replicaWAL.ApplyWALStreamBatch(wave2): %v", err)
	}
	if repPos2.CommitSeq != exportPos2.CommitSeq || repPos2.DBPageCount != pagesAfterShrink || replicaWAL.PageCount() != pagesAfterShrink {
		t.Fatalf("replicaWAL pos/pageCount = (%+v, %d), want seq=%d shrunk=%d", repPos2, replicaWAL.PageCount(), exportPos2.CommitSeq, pagesAfterShrink)
	}

	// Stream the entire span [snapPos.CommitSeq .. exportPos2.CommitSeq] in one batch to replicaDel!
	batchAll, _, err := primary.ExportWALFramesSince(snapPos.CommitSeq)
	if err != nil {
		t.Fatalf("ExportWALFramesSince(all): %v", err)
	}
	if _, err := replicaDel.ApplyWALStreamBatch(ctx, batchAll); err != nil {
		t.Fatalf("replicaDel.ApplyWALStreamBatch(all): %v", err)
	}
	if replicaDel.PageCount() != pagesAfterShrink {
		t.Fatalf("replicaDel page count = %d, want shrunk %d", replicaDel.PageCount(), pagesAfterShrink)
	}

	// Verify exact SQL state across primary, replicaWAL, and replicaDel.
	checkQuery := `
		SELECT
			(SELECT COUNT(*) FROM ledger),
			(SELECT SUM(cents) FROM ledger),
			(SELECT COUNT(*) FROM audit_events),
			(SELECT v FROM kv_meta WHERE k = 'epoch')
	`
	wantRes, err := primary.Query(ctx, checkQuery)
	if err != nil {
		t.Fatalf("primary checkQuery: %v", err)
	}
	for name, eng := range map[string]*Engine{"replicaWAL": replicaWAL, "replicaDel": replicaDel} {
		gotRes, err := eng.Query(ctx, checkQuery)
		if err != nil {
			t.Fatalf("%s checkQuery: %v", name, err)
		}
		if !reflect.DeepEqual(gotRes.Rows, wantRes.Rows) {
			t.Fatalf("%s rows = %v, want %v", name, gotRes.Rows, wantRes.Rows)
		}
		if msgs, err := eng.IntegrityCheck(); err != nil || len(msgs) != 1 || msgs[0] != "ok" {
			t.Fatalf("%s IntegrityCheck = (%v, %v)", name, msgs, err)
		}
	}

	if err := replicaWAL.Close(); err != nil {
		t.Fatalf("close replicaWAL: %v", err)
	}
	if err := replicaDel.Close(); err != nil {
		t.Fatalf("close replicaDel: %v", err)
	}
	runExternalSQLite3Integrity(t, snapReplicaPath)
	runExternalSQLite3Integrity(t, copiedReplicaPath)
}

func TestV0110WALStreamReplication_IdempotencySequenceGapsAndEviction(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	primary, err := OpenEngine(filepath.Join(dir, "primary.db"))
	if err != nil {
		t.Fatalf("OpenEngine(primary): %v", err)
	}
	defer primary.Close()

	replica, err := OpenEngine(filepath.Join(dir, "empty_replica.db"))
	if err != nil {
		t.Fatalf("OpenEngine(replica): %v", err)
	}
	defer replica.Close()

	// Commit 1, 2, 3 on primary.
	if _, err := primary.Exec(ctx, `CREATE TABLE seq_test (id INTEGER PRIMARY KEY, label TEXT);`); err != nil {
		t.Fatalf("commit 1: %v", err)
	}
	seq1 := primary.ReplicationPosition().CommitSeq
	if _, err := primary.Exec(ctx, `INSERT INTO seq_test VALUES (1, 'one');`); err != nil {
		t.Fatalf("commit 2: %v", err)
	}
	seq2 := primary.ReplicationPosition().CommitSeq
	if _, err := primary.Exec(ctx, `INSERT INTO seq_test VALUES (2, 'two');`); err != nil {
		t.Fatalf("commit 3: %v", err)
	}
	seq3 := primary.ReplicationPosition().CommitSeq

	// Attempting to apply [2..3] to an unbootstrapped replica at CommitSeq=0 must fail with ErrWALStreamGap!
	batch2to3, _, err := primary.ExportWALFramesSince(seq1)
	if err != nil {
		t.Fatalf("ExportWALFramesSince(seq1): %v", err)
	}
	if _, err := replica.ApplyWALStreamBatch(ctx, batch2to3); !errors.Is(err, ErrWALStreamGap) {
		t.Fatalf("expected ErrWALStreamGap on skipped sequence 1, got %v", err)
	}

	// Apply [1..2] first.
	batch1to3, _, err := primary.ExportWALFramesSince(0)
	if err != nil {
		t.Fatalf("ExportWALFramesSince(0): %v", err)
	}
	// Also test partial overlap: apply [1..2] via snapshot or commit-by-commit, then overlap [2..3].
	// First apply [1..3], then re-apply [1..3] idempotently!
	posAfterApply, err := replica.ApplyWALStreamBatch(ctx, batch1to3)
	if err != nil {
		t.Fatalf("ApplyWALStreamBatch(1..3): %v", err)
	}
	if posAfterApply.CommitSeq != seq3 {
		t.Fatalf("replica CommitSeq = %d, want %d", posAfterApply.CommitSeq, seq3)
	}

	// Duplicate replay of [1..3] and [2..3] must be idempotent no-ops.
	posDup1, err := replica.ApplyWALStreamBatch(ctx, batch1to3)
	if err != nil || posDup1.CommitSeq != seq3 || posDup1.FrameOffset != posAfterApply.FrameOffset {
		t.Fatalf("duplicate replay 1..3 = (%+v, %v), want unchanged %+v", posDup1, err, posAfterApply)
	}
	posDup2, err := replica.ApplyWALStreamBatch(ctx, batch2to3)
	if err != nil || posDup2.CommitSeq != seq3 {
		t.Fatalf("duplicate subset replay 2..3 = (%+v, %v)", posDup2, err)
	}

	// Commit 4 on primary, then export [3..4] (since seq2 -> commits 3 and 4, overlapping commit 3!).
	if _, err := primary.Exec(ctx, `INSERT INTO seq_test VALUES (3, 'three');`); err != nil {
		t.Fatalf("commit 4: %v", err)
	}
	seq4 := primary.ReplicationPosition().CommitSeq
	batch3to4, _, err := primary.ExportWALFramesSince(seq2)
	if err != nil {
		t.Fatalf("ExportWALFramesSince(seq2): %v", err)
	}
	posOverlap, err := replica.ApplyWALStreamBatch(ctx, batch3to4)
	if err != nil || posOverlap.CommitSeq != seq4 {
		t.Fatalf("overlapping batch [3..4] apply = (%+v, %v), want seq %d", posOverlap, err, seq4)
	}

	// Caught-up 0-frame export & apply.
	caughtUpRaw, _, err := primary.ExportWALFramesSince(seq4)
	if err != nil {
		t.Fatalf("ExportWALFramesSince(caught up): %v", err)
	}
	if _, err := replica.ApplyWALStreamBatch(ctx, caughtUpRaw); err != nil {
		t.Fatalf("ApplyWALStreamBatch(caught up): %v", err)
	}

	// GenerationID mismatch must return ErrWALStreamGap.
	otherPrimary, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine(otherPrimary): %v", err)
	}
	defer otherPrimary.Close()
	_, _ = otherPrimary.Exec(ctx, `CREATE TABLE rogue (x INT);`)
	rogueBatch, _, err := otherPrimary.ExportWALFramesSince(0)
	if err != nil {
		t.Fatalf("otherPrimary.ExportWALFramesSince: %v", err)
	}
	if _, err := replica.ApplyWALStreamBatch(ctx, rogueBatch); !errors.Is(err, ErrWALStreamGap) {
		t.Fatalf("expected ErrWALStreamGap on GenerationID mismatch, got %v", err)
	}

	// Ring-buffer eviction check via SetReplicationLogLimit(2).
	primary.SetReplicationLogLimit(2)
	for i := 4; i <= 7; i++ {
		if _, err := primary.Exec(ctx, `INSERT INTO seq_test VALUES (?, ?)`, i, fmt.Sprintf("v%d", i)); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if _, _, err := primary.ExportWALFramesSince(seq4); !errors.Is(err, ErrWALStreamGap) {
		t.Fatalf("expected ErrWALStreamGap after ring-buffer eviction, got %v", err)
	}

	// Tampered frame byte must return ErrWALStreamCorrupt and leave replica intact.
	tampered := append([]byte(nil), batch3to4...)
	tampered[len(tampered)/2] ^= 0x01
	if _, err := replica.ApplyWALStreamBatch(ctx, tampered); !errors.Is(err, ErrWALStreamCorrupt) {
		t.Fatalf("expected ErrWALStreamCorrupt on flipped byte, got %v", err)
	}
}

func TestV0110WALStreamReplication_EncryptedAES256GCMPrimaryToReplica(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	key := make([]byte, CipherKeySize)
	wrongKey := make([]byte, CipherKeySize)
	for i := range key {
		key[i] = byte(0x11 + i*3)
		wrongKey[i] = byte(0x91 + i*3)
	}

	primaryPath := filepath.Join(dir, "enc_primary.db")
	snapReplicaPath := filepath.Join(dir, "enc_replica_snap.db")
	freshReplicaPath := filepath.Join(dir, "enc_replica_fresh_salt.db")

	primary, err := OpenEncrypted(primaryPath, key)
	if err != nil {
		t.Fatalf("OpenEncrypted(primary): %v", err)
	}
	defer primary.Close()

	if _, err := primary.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE secrets (id INTEGER PRIMARY KEY, code TEXT NOT NULL);
		INSERT INTO secrets VALUES (1, 'TOP-SECRET-ALPHA-PAYLOAD'), (2, 'TOP-SECRET-BETA-PAYLOAD');
	`); err != nil {
		t.Fatalf("seed encrypted primary: %v", err)
	}

	snapPos, err := primary.SnapshotWithPosition(ctx, snapReplicaPath)
	if err != nil {
		t.Fatalf("SnapshotWithPosition(encrypted): %v", err)
	}
	if !snapPos.Encrypted {
		t.Fatalf("expected snapPos.Encrypted = true")
	}
	rawSnapBytes, err := os.ReadFile(snapReplicaPath)
	if err != nil {
		t.Fatalf("ReadFile(encSnap): %v", err)
	}
	if bytes.Contains(rawSnapBytes, []byte("SQLite format 3")) || bytes.Contains(rawSnapBytes, []byte("TOP-SECRET")) {
		t.Fatalf("encrypted snapshot leaked plaintext header or row payload")
	}

	// Open snapshot replica (same salt) AND a brand-new encrypted replica (distinct random salt, same master key).
	snapReplica, err := OpenEncrypted(snapReplicaPath, key)
	if err != nil {
		t.Fatalf("OpenEncrypted(snapReplica): %v", err)
	}
	defer snapReplica.Close()

	freshReplica, err := OpenEncrypted(freshReplicaPath, key)
	if err != nil {
		t.Fatalf("OpenEncrypted(freshReplica): %v", err)
	}
	defer freshReplica.Close()

	fullInitBatch, _, err := primary.ExportWALFramesSince(0)
	if err != nil {
		t.Fatalf("ExportWALFramesSince(0): %v", err)
	}
	if bytes.Contains(fullInitBatch, []byte("TOP-SECRET-ALPHA-PAYLOAD")) {
		t.Fatalf("encrypted WAL stream wire batch leaked plaintext payload")
	}
	if _, err := freshReplica.ApplyWALStreamBatch(ctx, fullInitBatch); err != nil {
		t.Fatalf("freshReplica.ApplyWALStreamBatch(0): %v", err)
	}

	// Incremental mutations on encrypted primary.
	if _, err := primary.Exec(ctx, `
		UPDATE secrets SET code = 'ROTATED-GAMMA-SECRET' WHERE id = 1;
		INSERT INTO secrets VALUES (3, 'NEW-DELTA-SECRET');
	`); err != nil {
		t.Fatalf("incremental encrypted dml: %v", err)
	}
	incBatch, _, err := primary.ExportWALFramesSince(snapPos.CommitSeq)
	if err != nil {
		t.Fatalf("ExportWALFramesSince(inc): %v", err)
	}
	if bytes.Contains(incBatch, []byte("ROTATED-GAMMA-SECRET")) {
		t.Fatalf("incremental encrypted WAL stream leaked plaintext")
	}

	// Wrong-key replica and plaintext replica must reject the encrypted stream!
	wrongReplica, err := OpenEncrypted(filepath.Join(dir, "wrong_key.db"), wrongKey)
	if err != nil {
		t.Fatalf("OpenEncrypted(wrongKey): %v", err)
	}
	defer wrongReplica.Close()
	if _, err := wrongReplica.ApplyWALStreamBatch(ctx, fullInitBatch); err == nil {
		t.Fatalf("expected wrong-key replica to fail authentication on encrypted WAL stream")
	}

	plainReplica, err := OpenEngine(filepath.Join(dir, "plain.db"))
	if err != nil {
		t.Fatalf("OpenEngine(plain): %v", err)
	}
	defer plainReplica.Close()
	if _, err := plainReplica.ApplyWALStreamBatch(ctx, fullInitBatch); err == nil {
		t.Fatalf("expected plaintext replica to reject encrypted WAL stream")
	}

	// Apply incremental batch to both encrypted replicas.
	if _, err := snapReplica.ApplyWALStreamBatch(ctx, incBatch); err != nil {
		t.Fatalf("snapReplica.ApplyWALStreamBatch(inc): %v", err)
	}
	if _, err := freshReplica.ApplyWALStreamBatch(ctx, incBatch); err != nil {
		t.Fatalf("freshReplica.ApplyWALStreamBatch(inc): %v", err)
	}

	want, _ := primary.Query(ctx, `SELECT id, code FROM secrets ORDER BY id`)
	for name, rep := range map[string]*Engine{"snapReplica": snapReplica, "freshReplica": freshReplica} {
		got, err := rep.Query(ctx, `SELECT id, code FROM secrets ORDER BY id`)
		if err != nil {
			t.Fatalf("%s query: %v", name, err)
		}
		if !reflect.DeepEqual(got.Rows, want.Rows) {
			t.Fatalf("%s rows = %v, want %v", name, got.Rows, want.Rows)
		}
	}

	// Decrypt snapReplica via PRAGMA rekey = '' and verify standard /usr/bin/sqlite3 integrity_check == "ok"!
	if _, err := snapReplica.Exec(ctx, `PRAGMA rekey = '';`); err != nil {
		t.Fatalf("snapReplica rekey to plaintext: %v", err)
	}
	if err := snapReplica.Close(); err != nil {
		t.Fatalf("snapReplica close: %v", err)
	}
	runExternalSQLite3Integrity(t, snapReplicaPath)
}

// ============================================================================
// 2. R*-Tree +aux Columns, Overlap-Minimizing Splits, k-NN & Geometry Tests
// ============================================================================

func TestV0110RTreeAuxColumns_ZeroJoinCRUDTypesAndPersistence(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "rtree_aux.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}

	// Invalid +aux placements must be rejected cleanly.
	if _, err := eng.Exec(ctx, `CREATE VIRTUAL TABLE bad1 USING rtree(id, +early, minX, maxX);`); err == nil {
		t.Fatalf("expected +aux before coordinate columns to fail")
	}
	if _, err := eng.Exec(ctx, `CREATE VIRTUAL TABLE bad2 USING rtree(id, minX, maxX, minY, +odd);`); err == nil {
		t.Fatalf("expected odd coordinate count before +aux to fail")
	}

	if _, err := eng.Exec(ctx, `
		CREATE VIRTUAL TABLE poi USING rtree(id, minX, maxX, minY, maxY, +name, +tier, +score, +blob_meta);
	`); err != nil {
		t.Fatalf("CREATE VIRTUAL TABLE rtree with +aux: %v", err)
	}

	if _, err := eng.Exec(ctx, `INSERT INTO poi VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 10.0, 12.0, 20.0, 22.0, "Central Cafe", "gold", 4.9, []byte{0xde, 0xad, 0xbe, 0xef}); err != nil {
		t.Fatalf("insert 1: %v", err)
	}
	if _, err := eng.Exec(ctx, `INSERT INTO poi VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 11.0, 14.0, 21.0, 25.0, "City Library", "silver", 4.7, nil); err != nil {
		t.Fatalf("insert 2: %v", err)
	}
	if _, err := eng.Exec(ctx, `INSERT INTO poi (id, minX, maxX, minY, maxY, name, tier) VALUES (3, 50.0, 55.0, 60.0, 65.0, 'Airport Hub', 'platinum')`); err != nil {
		t.Fatalf("insert 3 partial aux: %v", err)
	}

	// Spatial range query returning +aux columns directly with ZERO user-table joins!
	res, err := eng.Query(ctx, `
		SELECT id, name, tier, score, hex(blob_meta)
		FROM poi
		WHERE maxX >= 9.0 AND minX <= 15.0 AND maxY >= 19.0 AND minY <= 26.0
		ORDER BY id
	`)
	if err != nil {
		t.Fatalf("spatial select with +aux: %v", err)
	}
	if len(res.Rows) != 2 || res.Rows[0][1].Text() != "Central Cafe" || res.Rows[0][2].Text() != "gold" || res.Rows[0][4].Text() != "DEADBEEF" {
		t.Fatalf("unexpected row 0: %v", res.Rows)
	}
	if res.Rows[1][1].Text() != "City Library" || !res.Rows[1][4].IsNull() {
		t.Fatalf("unexpected row 1: %v", res.Rows)
	}

	// Update +aux columns only (in-place _rowid update) AND coordinates + aux together.
	if _, err := eng.Exec(ctx, `UPDATE poi SET tier = 'diamond', score = 5.0 WHERE id = 2;`); err != nil {
		t.Fatalf("update aux-only: %v", err)
	}
	if _, err := eng.Exec(ctx, `UPDATE poi SET minX = 11.5, maxX = 13.5, name = 'Airport Express' WHERE id = 3;`); err != nil {
		t.Fatalf("update coords+aux: %v", err)
	}
	if _, err := eng.Exec(ctx, `DELETE FROM poi WHERE id = 1;`); err != nil {
		t.Fatalf("delete id=1: %v", err)
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	runExternalSQLite3Integrity(t, dbPath)

	// Reopen from disk and verify +aux metadata & values survived cleanly.
	reopened, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	after, err := reopened.Query(ctx, `
		SELECT id, minX, maxX, name, tier, score
		FROM poi
		WHERE maxX >= 10.0 AND minX <= 20.0
		ORDER BY id
	`)
	if err != nil {
		t.Fatalf("query after reopen: %v", err)
	}
	if len(after.Rows) != 2 {
		t.Fatalf("expected 2 rows after reopen, got %v", after.Rows)
	}
	if after.Rows[0][0].Int64() != 2 || after.Rows[0][4].Text() != "diamond" || after.Rows[0][5].Float64() != 5.0 {
		t.Fatalf("row 2 mismatch after reopen: %v", after.Rows[0])
	}
	if after.Rows[1][0].Int64() != 3 || after.Rows[1][3].Text() != "Airport Express" || after.Rows[1][4].Text() != "platinum" {
		t.Fatalf("row 3 mismatch after reopen: %v", after.Rows[1])
	}
}

func TestV0110RTreeRStarSplitAndKNN_2000PointsPruningAndTVF(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "rtree_knn_2000.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE VIRTUAL TABLE poi USING rtree(id, minX, maxX, minY, maxY, +name, +tier);
		CREATE TABLE tier_bonus (tier TEXT PRIMARY KEY, mult INTEGER NOT NULL);
		INSERT INTO tier_bonus VALUES ('gold', 3), ('silver', 2), ('std', 1);
	`); err != nil {
		t.Fatalf("DDL: %v", err)
	}

	type refPoint struct {
		id                   int64
		minX, maxX, minY, maxY float64
		name, tier           string
	}
	const totalPoints = 2000
	refs := make([]refPoint, 0, totalPoints)

	if _, err := eng.Exec(ctx, `BEGIN;`); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	tiers := []string{"std", "silver", "gold"}
	for i := 1; i <= totalPoints; i++ {
		// Deterministic 20x20 cluster layout with unique offsets so distances are well-separated.
		clusterX := float64((i % 20) * 50)
		clusterY := float64(((i / 20) % 20) * 50)
		ox := float64((i*37)%100) * 0.17
		oy := float64((i*53)%100) * 0.19
		minX := clusterX + ox
		minY := clusterY + oy
		maxX := minX + 1.25
		maxY := minY + 1.25
		name := fmt.Sprintf("POI-%04d", i)
		tier := tiers[i%len(tiers)]
		refs = append(refs, refPoint{
			id: int64(i), minX: minX, maxX: maxX, minY: minY, maxY: maxY, name: name, tier: tier,
		})
		if _, err := eng.Exec(ctx, `INSERT INTO poi VALUES (?, ?, ?, ?, ?, ?, ?)`,
			i, minX, maxX, minY, maxY, name, tier); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		t.Fatalf("COMMIT: %v", err)
	}

	boxDist := func(r refPoint, qx, qy float64) float64 {
		var d2 float64
		if qx < r.minX {
			d := r.minX - qx
			d2 += d * d
		} else if qx > r.maxX {
			d := qx - r.maxX
			d2 += d * d
		}
		if qy < r.minY {
			d := r.minY - qy
			d2 += d * d
		} else if qy > r.maxY {
			d := qy - r.maxY
			d2 += d * d
		}
		return math.Sqrt(d2)
	}

	queries := [][2]float64{
		{255.3, 410.8},
		{12.0, 18.5},
		{880.2, 745.9},
	}

	for _, q := range queries {
		qx, qy := q[0], q[1]
		type scored struct {
			r    refPoint
			dist float64
		}
		brute := make([]scored, len(refs))
		for i, r := range refs {
			brute[i] = scored{r: r, dist: boxDist(r, qx, qy)}
		}
		sort.Slice(brute, func(i, j int) bool {
			if brute[i].dist != brute[j].dist {
				return brute[i].dist < brute[j].dist
			}
			return brute[i].r.id < brute[j].r.id
		})

		// 1. Go API: QueryRTreeKNN
		hits, err := eng.QueryRTreeKNN(ctx, "poi", []float64{qx, qy}, 5)
		if err != nil {
			t.Fatalf("QueryRTreeKNN(%v): %v", q, err)
		}
		if len(hits) != 5 {
			t.Fatalf("len(hits) = %d, want 5", len(hits))
		}
		stats := LastRTreeScanStats()
		if eng.LastRTreeScanStats() != stats {
			t.Fatalf("LastRTreeScanStats mismatch")
		}
		if stats.TotalNodes < 30 {
			t.Fatalf("expected multi-level R*-Tree (TotalNodes >= 30), got %+v", stats)
		}
		if stats.NodesVisited >= stats.TotalNodes/3 {
			t.Fatalf("expected priority-queue k-NN pruning (NodesVisited < TotalNodes/3), got Visited=%d Total=%d",
				stats.NodesVisited, stats.TotalNodes)
		}

		for i := 0; i < 5; i++ {
			if hits[i].RowID != brute[i].r.id {
				t.Fatalf("query %v rank %d: got RowID=%d (dist=%f), want RowID=%d (dist=%f)",
					q, i, hits[i].RowID, hits[i].Distance, brute[i].r.id, brute[i].dist)
			}
			if math.Abs(hits[i].Distance-brute[i].dist) > 1e-6 {
				t.Fatalf("query %v rank %d distance mismatch: got %f, want %f", q, i, hits[i].Distance, brute[i].dist)
			}
			if len(hits[i].AuxValues) != 2 || hits[i].AuxValues[0].Text() != brute[i].r.name || hits[i].AuxValues[1].Text() != brute[i].r.tier {
				t.Fatalf("query %v rank %d aux mismatch: %v", q, i, hits[i].AuxValues)
			}
		}

		// 2. SQL TVF: SELECT * FROM rtree_knn('poi', ?, ?, 5)
		tvfRes, err := eng.Query(ctx, `SELECT rowid, distance, name, tier FROM rtree_knn('poi', ?, ?, 5)`, qx, qy)
		if err != nil {
			t.Fatalf("SELECT FROM rtree_knn: %v", err)
		}
		if len(tvfRes.Rows) != 5 {
			t.Fatalf("rtree_knn TVF row count = %d, want 5", len(tvfRes.Rows))
		}
		tvfStats := eng.LastRTreeScanStats()
		if tvfStats.NodesVisited >= tvfStats.TotalNodes/3 {
			t.Fatalf("rtree_knn TVF did not prune: %+v", tvfStats)
		}
		for i := 0; i < 5; i++ {
			if tvfRes.Rows[i][0].Int64() != brute[i].r.id ||
				math.Abs(tvfRes.Rows[i][1].Float64()-brute[i].dist) > 1e-6 ||
				tvfRes.Rows[i][2].Text() != brute[i].r.name ||
				tvfRes.Rows[i][3].Text() != brute[i].r.tier {
				t.Fatalf("rtree_knn TVF row %d = %v, want id=%d dist=%f name=%s tier=%s",
					i, tvfRes.Rows[i], brute[i].r.id, brute[i].dist, brute[i].r.name, brute[i].r.tier)
			}
		}

		// 3. Verify rtree_distance scalar function agrees with brute-force top-5!
		scalarRes, err := eng.Query(ctx, `
			SELECT id, rtree_distance(minX, maxX, minY, maxY, ?, ?) AS d
			FROM poi
			ORDER BY d ASC, id ASC
			LIMIT 5
		`, qx, qy)
		if err != nil {
			t.Fatalf("rtree_distance query: %v", err)
		}
		for i := 0; i < 5; i++ {
			if scalarRes.Rows[i][0].Int64() != brute[i].r.id || math.Abs(scalarRes.Rows[i][1].Float64()-brute[i].dist) > 1e-6 {
				t.Fatalf("rtree_distance row %d = %v, want id=%d dist=%f", i, scalarRes.Rows[i], brute[i].r.id, brute[i].dist)
			}
		}
	}

	// Join rtree_knn TVF with a relational lookup table + verify EXPLAIN QUERY PLAN.
	joinRes, err := eng.Query(ctx, `
		SELECT k.rowid, k.name, b.mult
		FROM rtree_knn('poi', 255.3, 410.8, 3) AS k
		JOIN tier_bonus AS b ON b.tier = k.tier
		ORDER BY k.distance ASC, k.rowid ASC
	`)
	if err != nil || len(joinRes.Rows) != 3 {
		t.Fatalf("JOIN rtree_knn = (%v, %v)", joinRes, err)
	}
	eqp, err := eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT * FROM rtree_knn('poi', 10.0, 20.0, 5)`)
	if err != nil || len(eqp.Rows) == 0 || !strings.Contains(eqp.Rows[0][3].Text(), "rtree_knn") {
		t.Fatalf("unexpected EQP for rtree_knn: %v (%v)", eqp, err)
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	runExternalSQLite3Integrity(t, dbPath)
}

func TestV0110RTreeGeometryRegions_CirclePolygonAndCustomCallbackPruning(t *testing.T) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE VIRTUAL TABLE places USING rtree(id, minX, maxX, minY, maxY, +label);
		BEGIN;
	`); err != nil {
		t.Fatalf("DDL: %v", err)
	}

	type box2D struct {
		id                   int64
		minX, maxX, minY, maxY float64
	}
	var boxes []box2D
	id := int64(1)
	// 30 x 30 = 900 boxes across [0..90] x [0..90], each 1.5 x 1.5.
	for gx := 0; gx < 30; gx++ {
		for gy := 0; gy < 30; gy++ {
			bx := float64(gx) * 3.0
			by := float64(gy) * 3.0
			boxes = append(boxes, box2D{id: id, minX: bx, maxX: bx + 1.5, minY: by, maxY: by + 1.5})
			if _, err := eng.Exec(ctx, `INSERT INTO places VALUES (?, ?, ?, ?, ?, ?)`,
				id, bx, bx+1.5, by, by+1.5, fmt.Sprintf("B-%d", id)); err != nil {
				t.Fatalf("insert %d: %v", id, err)
			}
			id++
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		t.Fatalf("COMMIT: %v", err)
	}

	// 1. Built-in rtree_circle(45.0, 45.0, 14.0) via both `id MATCH ...` and `places MATCH ...`.
	const cx, cy, rad = 45.0, 45.0, 14.0
	var wantCircle []int64
	for _, b := range boxes {
		var d2 float64
		if cx < b.minX {
			d := b.minX - cx
			d2 += d * d
		} else if cx > b.maxX {
			d := cx - b.maxX
			d2 += d * d
		}
		if cy < b.minY {
			d := b.minY - cy
			d2 += d * d
		} else if cy > b.maxY {
			d := cy - b.maxY
			d2 += d * d
		}
		if d2 <= rad*rad+1e-9 {
			wantCircle = append(wantCircle, b.id)
		}
	}

	circleRes, err := eng.Query(ctx, `
		SELECT id, label FROM places WHERE id MATCH rtree_circle(?, ?, ?) ORDER BY id
	`, cx, cy, rad)
	if err != nil {
		t.Fatalf("MATCH rtree_circle: %v", err)
	}
	circleStats := eng.LastRTreeScanStats()
	if circleStats.NodesVisited >= circleStats.TotalNodes {
		t.Fatalf("expected rtree_circle RTreeDisjoint subtree pruning, got %+v", circleStats)
	}
	var gotCircle []int64
	for _, r := range circleRes.Rows {
		gotCircle = append(gotCircle, r[0].Int64())
	}
	if !reflect.DeepEqual(gotCircle, wantCircle) {
		t.Fatalf("rtree_circle got %d hits, want %d hits", len(gotCircle), len(wantCircle))
	}

	// Table-name LHS `WHERE places MATCH rtree_circle(...)` syntax.
	circleTblRes, err := eng.Query(ctx, `
		SELECT COUNT(*) FROM places WHERE places MATCH rtree_circle(45.0, 45.0, 14.0)
	`)
	if err != nil || circleTblRes.Rows[0][0].Int64() != int64(len(wantCircle)) {
		t.Fatalf("WHERE places MATCH rtree_circle = (%v, %v), want %d", circleTblRes, err, len(wantCircle))
	}

	// 2. Built-in rtree_polygon on a concave L-shaped region:
	//    [10..50] x [10..22] UNION [10..22] x [10..50]
	//    Vertices: (10,10) -> (50,10) -> (50,22) -> (22,22) -> (22,50) -> (10,50)
	var wantPoly []int64
	for _, b := range boxes {
		overlapsHorizArm := b.maxX >= 10.0 && b.minX <= 50.0 && b.maxY >= 10.0 && b.minY <= 22.0
		overlapsVertArm := b.maxX >= 10.0 && b.minX <= 22.0 && b.maxY >= 10.0 && b.minY <= 50.0
		if overlapsHorizArm || overlapsVertArm {
			wantPoly = append(wantPoly, b.id)
		}
	}
	polyRes, err := eng.Query(ctx, `
		SELECT id FROM places
		WHERE id MATCH rtree_polygon(10, 10, 50, 10, 50, 22, 22, 22, 22, 50, 10, 50)
		ORDER BY id
	`)
	if err != nil {
		t.Fatalf("MATCH rtree_polygon: %v", err)
	}
	var gotPoly []int64
	for _, r := range polyRes.Rows {
		gotPoly = append(gotPoly, r[0].Int64())
	}
	if !reflect.DeepEqual(gotPoly, wantPoly) {
		t.Fatalf("concave rtree_polygon got %v (len=%d), want %v (len=%d)", gotPoly, len(gotPoly), wantPoly, len(wantPoly))
	}

	// 3. Custom RegisterRTreeGeometry callback verifying BOTH RTreeDisjoint pruning AND RTreeFullyWithin fast-emit!
	var cbCalls atomic.Int64
	err = eng.RegisterRTreeGeometry("window_band", func(params []float64, mins, maxs []float64) (RTreeGeomRelation, error) {
		cbCalls.Add(1)
		if len(params) != 4 || len(mins) < 2 || len(maxs) < 2 {
			return RTreeDisjoint, fmt.Errorf("expected 4 params and 2D box")
		}
		loX, hiX, loY, hiY := params[0], params[1], params[2], params[3]
		if maxs[0] < loX || mins[0] > hiX || maxs[1] < loY || mins[1] > hiY {
			return RTreeDisjoint, nil
		}
		if mins[0] >= loX && maxs[0] <= hiX && mins[1] >= loY && maxs[1] <= hiY {
			return RTreeFullyWithin, nil
		}
		return RTreePartlyWithin, nil
	})
	if err != nil {
		t.Fatalf("RegisterRTreeGeometry: %v", err)
	}

	// Wide interior region [5..85] x [5..85] encompasses most leaf nodes completely, so interior/leaf
	// RTreeFullyWithin fast-emit avoids per-entry residual re-evaluation and skips enclosed subtrees!
	var wantBand int64
	for _, b := range boxes {
		if b.maxX >= 5.0 && b.minX <= 85.0 && b.maxY >= 5.0 && b.minY <= 85.0 {
			wantBand++
		}
	}
	cbCalls.Store(0)
	bandRes, err := eng.Query(ctx, `SELECT COUNT(*) FROM places WHERE id MATCH window_band(5.0, 85.0, 5.0, 85.0)`)
	if err != nil {
		t.Fatalf("MATCH window_band: %v", err)
	}
	if bandRes.Rows[0][0].Int64() != wantBand {
		t.Fatalf("window_band count = %d, want %d", bandRes.Rows[0][0].Int64(), wantBand)
	}
	// Because RTreeFullyWithin fast-emits entire leaf/directory subtrees without per-row residual calls,
	// cbCalls must be strictly smaller than wantBand!
	if cbCalls.Load() >= wantBand {
		t.Fatalf("expected RTreeFullyWithin subtree fast-emit (cbCalls=%d < matchingRows=%d)", cbCalls.Load(), wantBand)
	}

	eqp, err := eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT id FROM places WHERE id MATCH window_band(5, 85, 5, 85)`)
	if err != nil || len(eqp.Rows) == 0 || !strings.Contains(eqp.Rows[0][3].Text(), "MATCH window_band") {
		t.Fatalf("unexpected EQP for custom geometry MATCH: %v (%v)", eqp, err)
	}
}

// ============================================================================
// 3. SQL:1999 GROUPING SETS, ROLLUP, CUBE & GROUPING(...) Bitmask Tests
// ============================================================================

func TestV0110GroupingSetsRollupCube_AnalyticsNullDisambiguationAndEQP(t *testing.T) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE sales (
			id INTEGER PRIMARY KEY,
			region TEXT,
			channel TEXT,
			year INTEGER NOT NULL,
			quarter TEXT NOT NULL,
			customer TEXT NOT NULL,
			priority TEXT NOT NULL,
			amount INTEGER NOT NULL
		);
		INSERT INTO sales VALUES
			(1, 'NA',  'web',   2025, 'Q1', 'c1', 'high', 100),
			(2, 'NA',  'web',   2025, 'Q2', 'c2', 'low',   50),
			(3, 'NA',  'store', 2026, 'Q1', 'c1', 'high', 200),
			(4, 'EU',  'web',   2025, 'Q1', 'c3', 'high', 300),
			(5, 'EU',  NULL,    2026, 'Q2', 'c4', 'low',   80),
			(6, NULL,  'web',   2026, 'Q1', 'c5', 'high',  70);
	`); err != nil {
		t.Fatalf("seed sales: %v", err)
	}

	// 1. CUBE(region, channel) + GROUPING(region), GROUPING(channel), GROUPING(region, channel)
	//    Verifies real NULL (rows 5 & 6) has GROUPING = 0 while super-aggregated NULL has GROUPING = 1!
	cubeRes, err := eng.Query(ctx, `
		SELECT
			region,
			channel,
			GROUPING(region) AS gr,
			GROUPING(channel) AS gc,
			GROUPING(region, channel) AS grc,
			COUNT(*) AS cnt,
			SUM(amount) AS total_amt,
			COUNT(DISTINCT customer) AS uniq_cust,
			SUM(amount) FILTER (WHERE priority = 'high') AS high_amt,
			MIN(amount) AS min_amt,
			MAX(amount) AS max_amt,
			TOTAL(amount) AS tot_f,
			GROUP_CONCAT(quarter, '|') AS q_list,
			json_group_array(amount) AS amt_json
		FROM sales
		GROUP BY CUBE(region, channel)
		ORDER BY grc ASC, region ASC, channel ASC
	`)
	if err != nil {
		t.Fatalf("GROUP BY CUBE: %v", err)
	}

	// Verify single base-table scan: 6 rows in 1 leaf page -> TableLookupsLastQuery() == 1 (NOT 4 scans!).
	if lookups := eng.TableLookupsLastQuery(); lookups != 1 {
		t.Fatalf("expected single base-table scan (TableLookupsLastQuery == 1), got %d", lookups)
	}

	// Expected rows for CUBE(region, channel):
	// grc=0 ((region, channel) active):
	//   (NULL, 'web')   -> cnt=1, sum=70   (real NULL region -> gr=0, gc=0, grc=0!)
	//   ('EU', NULL)    -> cnt=1, sum=80   (real NULL channel -> gr=0, gc=0, grc=0!)
	//   ('EU', 'web')   -> cnt=1, sum=300
	//   ('NA', 'store') -> cnt=1, sum=200
	//   ('NA', 'web')   -> cnt=2, sum=150
	// grc=1 ((region) active, channel super-aggregated -> gr=0, gc=1, grc=1):
	//   (NULL, NULL)    -> cnt=1, sum=70   (real NULL region -> gr=0, gc=1, grc=1!)
	//   ('EU', NULL)    -> cnt=2, sum=380
	//   ('NA', NULL)    -> cnt=3, sum=350
	// grc=2 ((channel) active, region super-aggregated -> gr=1, gc=0, grc=2):
	//   (NULL, NULL)    -> cnt=1, sum=80   (real NULL channel -> gr=1, gc=0, grc=2!)
	//   (NULL, 'store') -> cnt=1, sum=200
	//   (NULL, 'web')   -> cnt=4, sum=520
	// grc=3 (() grand total -> gr=1, gc=1, grc=3):
	//   (NULL, NULL)    -> cnt=6, sum=800, uniq_cust=5, high_amt=670
	if len(cubeRes.Rows) != 12 {
		t.Fatalf("CUBE row count = %d, want 12; rows=%v", len(cubeRes.Rows), cubeRes.Rows)
	}

	// Spot-check real-NULL vs super-aggregate-NULL disambiguation!
	// Row 0: (NULL, 'web'), gr=0, gc=0, grc=0, sum=70
	r0 := cubeRes.Rows[0]
	if !r0[0].IsNull() || r0[1].Text() != "web" || r0[2].Int64() != 0 || r0[3].Int64() != 0 || r0[4].Int64() != 0 || r0[6].Int64() != 70 {
		t.Fatalf("real NULL region detail row mismatch: %v", r0)
	}
	// Row 1: ('EU', NULL), gr=0, gc=0, grc=0, sum=80
	r1 := cubeRes.Rows[1]
	if r1[0].Text() != "EU" || !r1[1].IsNull() || r1[2].Int64() != 0 || r1[3].Int64() != 0 || r1[4].Int64() != 0 || r1[6].Int64() != 80 {
		t.Fatalf("real NULL channel detail row mismatch: %v", r1)
	}
	// Row 5: (NULL, NULL) where region=NULL (real!) and channel=super-aggregated -> gr=0, gc=1, grc=1, sum=70
	r5 := cubeRes.Rows[5]
	if !r5[0].IsNull() || !r5[1].IsNull() || r5[2].Int64() != 0 || r5[3].Int64() != 1 || r5[4].Int64() != 1 || r5[6].Int64() != 70 {
		t.Fatalf("region=NULL subtotal row mismatch: %v", r5)
	}
	// Row 8: (NULL, NULL) where region=super-aggregated and channel=NULL (real!) -> gr=1, gc=0, grc=2, sum=80
	r8 := cubeRes.Rows[8]
	if !r8[0].IsNull() || !r8[1].IsNull() || r8[2].Int64() != 1 || r8[3].Int64() != 0 || r8[4].Int64() != 2 || r8[6].Int64() != 80 {
		t.Fatalf("channel=NULL subtotal row mismatch: %v", r8)
	}
	// Row 11: Grand total () -> (NULL, NULL), gr=1, gc=1, grc=3, cnt=6, sum=800, uniq_cust=5, high_amt=670
	gt := cubeRes.Rows[11]
	if !gt[0].IsNull() || !gt[1].IsNull() || gt[2].Int64() != 1 || gt[3].Int64() != 1 || gt[4].Int64() != 3 ||
		gt[5].Int64() != 6 || gt[6].Int64() != 800 || gt[7].Int64() != 5 || gt[8].Int64() != 670 ||
		gt[9].Int64() != 50 || gt[10].Int64() != 300 || gt[11].Float64() != 800.0 {
		t.Fatalf("grand total row mismatch: %v", gt)
	}

	// 2. HAVING GROUPING(region) = 0 + ORDER BY + LIMIT/OFFSET on GROUPING SETS
	gsRes, err := eng.Query(ctx, `
		SELECT region, channel, GROUPING(region, channel) AS mask, SUM(amount) AS s
		FROM sales
		WHERE region IS NOT NULL AND channel IS NOT NULL
		GROUP BY GROUPING SETS ((region, channel), (region), ())
		HAVING GROUPING(region) = 0
		ORDER BY mask DESC, region ASC, channel ASC
		LIMIT 4 OFFSET 0
	`)
	if err != nil {
		t.Fatalf("GROUPING SETS with HAVING GROUPING(region)=0: %v", err)
	}
	// () grand total has GROUPING(region)=1 so HAVING filters it out!
	// Remaining mask=1 rows: ('EU', NULL, 1, 300), ('NA', NULL, 1, 350), then mask=0 rows...
	if len(gsRes.Rows) != 4 || gsRes.Rows[0][0].Text() != "EU" || gsRes.Rows[0][2].Int64() != 1 || gsRes.Rows[0][3].Int64() != 300 ||
		gsRes.Rows[1][0].Text() != "NA" || gsRes.Rows[1][2].Int64() != 1 || gsRes.Rows[1][3].Int64() != 350 {
		t.Fatalf("HAVING GROUPING(region)=0 unexpected rows: %v", gsRes.Rows)
	}

	// 3. Mixed Cartesian SQL:1999 combination: GROUP BY region, ROLLUP(year, quarter)
	//    Expands to 3 sets: (region, year, quarter), (region, year), (region) — NO () grand total!
	cartRes, err := eng.Query(ctx, `
		SELECT
			region,
			year,
			quarter,
			GROUPING(region, year, quarter) AS gmask,
			SUM(amount)
		FROM sales
		WHERE region = 'NA'
		GROUP BY region, ROLLUP(year, quarter)
		ORDER BY gmask ASC, year ASC, quarter ASC
	`)
	if err != nil {
		t.Fatalf("Cartesian GROUP BY region, ROLLUP(year, quarter): %v", err)
	}
	// For 'NA':
	// gmask=0 (region, year, quarter): (NA,2025,Q1)=100, (NA,2025,Q2)=50, (NA,2026,Q1)=200
	// gmask=1 (region, year):          (NA,2025,NULL)=150, (NA,2026,NULL)=200
	// gmask=3 (region):                (NA,NULL,NULL)=350
	if len(cartRes.Rows) != 6 {
		t.Fatalf("Cartesian ROLLUP row count = %d, want 6: %v", len(cartRes.Rows), cartRes.Rows)
	}
	lastCart := cartRes.Rows[5]
	if lastCart[0].Text() != "NA" || !lastCart[1].IsNull() || !lastCart[2].IsNull() || lastCart[3].Int64() != 3 || lastCart[4].Int64() != 350 {
		t.Fatalf("Cartesian ROLLUP region subtotal mismatch: %v", lastCart)
	}

	// 4. ROLLUP(a, b, c) -> 4 sets & EXPLAIN QUERY PLAN check!
	eqpCube, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT region, channel, SUM(amount)
		FROM sales
		GROUP BY CUBE(region, channel)
	`)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN CUBE: %v", err)
	}
	foundGroupingSetsEQP := false
	for _, r := range eqpCube.Rows {
		if strings.Contains(r[3].Text(), "USE TEMP B-TREE FOR GROUPING SETS (4 sets)") {
			foundGroupingSetsEQP = true
		}
	}
	if !foundGroupingSetsEQP {
		t.Fatalf("expected 'USE TEMP B-TREE FOR GROUPING SETS (4 sets)' in EQP, got %v", eqpCube.Rows)
	}

	eqpCart, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT region, year, quarter, SUM(amount)
		FROM sales
		GROUP BY region, ROLLUP(year, quarter)
	`)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN Cartesian ROLLUP: %v", err)
	}
	found3Sets := false
	for _, r := range eqpCart.Rows {
		if strings.Contains(r[3].Text(), "USE TEMP B-TREE FOR GROUPING SETS (3 sets)") {
			found3Sets = true
		}
	}
	if !found3Sets {
		t.Fatalf("expected 'USE TEMP B-TREE FOR GROUPING SETS (3 sets)' in EQP, got %v", eqpCart.Rows)
	}
}
