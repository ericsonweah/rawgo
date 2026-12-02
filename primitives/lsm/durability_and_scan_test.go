package lsm

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestV2HelperSubprocessLock(t *testing.T) {
	dir := os.Getenv("RAWGO_LSM_LOCK_TEST_DIR")
	if dir == "" {
		return
	}
	eng, err := Open(Options{Dir: dir})
	if err == nil {
		_ = eng.Close()
		os.Exit(2)
	}
	if !errors.Is(err, ErrDirLocked) {
		fmt.Fprintf(os.Stderr, "expected ErrDirLocked, got: %v\n", err)
		os.Exit(3)
	}
	os.Exit(0)
}

func TestV2SingleWriterDirLockInProcessAndSubprocess(t *testing.T) {
	dir := t.TempDir()

	eng, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}

	// 1. Second Open in the same process must fail with ErrDirLocked
	if eng2, err := Open(Options{Dir: dir}); !errors.Is(err, ErrDirLocked) {
		if eng2 != nil {
			_ = eng2.Close()
		}
		t.Fatalf("expected same-process double Open to return ErrDirLocked, got %v", err)
	}

	// 2. Subprocess Open against the locked directory must also fail with ErrDirLocked
	cmd := exec.Command(os.Args[0], "-test.run=^TestV2HelperSubprocessLock$")
	cmd.Env = append(os.Environ(), "RAWGO_LSM_LOCK_TEST_DIR="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("subprocess lock probe failed: %v\noutput: %s", err, string(out))
	}

	if err := eng.Put([]byte("fenced:key"), []byte("safe")); err != nil {
		t.Fatalf("Put under lock: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 3. Failed Open must release the directory lock cleanly
	walPath := filepath.Join(dir, "wal.log")
	// Write a 2-record WAL with mid-file bitrot in record 1 so Open fails
	r1 := encodeWALRecord(Entry{Key: []byte("k1"), Value: []byte("value-one"), SeqNum: 10})
	r2 := encodeWALRecord(Entry{Key: []byte("k2"), Value: []byte("value-two"), SeqNum: 11})
	r1[len(r1)-1] ^= 0xff // corrupt record 1 payload before valid record 2
	var badWAL bytes.Buffer
	badWAL.Write(walMagicV2[:])
	badWAL.Write(r1)
	badWAL.Write(r2)
	if err := os.WriteFile(walPath, badWAL.Bytes(), 0o644); err != nil {
		t.Fatalf("write corrupt wal: %v", err)
	}

	if _, err := Open(Options{Dir: dir}); !errors.Is(err, ErrCorruptWAL) {
		t.Fatalf("expected ErrCorruptWAL on mid-file bitrot, got %v", err)
	}

	// Remove the bad WAL and verify lock was released by the failed Open
	if err := os.Remove(walPath); err != nil {
		t.Fatalf("remove bad wal: %v", err)
	}
	eng3, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatalf("Open after failed Open lock release: %v", err)
	}
	_ = eng3.Close()
}

func TestV2WALCastagnoliHeaderSyncModesTornTailAndMidFileBitrot(t *testing.T) {
	dir := t.TempDir()

	eng, err := Open(Options{
		Dir:      dir,
		SyncMode: SyncAlways,
	})
	if err != nil {
		t.Fatalf("Open SyncAlways: %v", err)
	}
	for i := 0; i < 5; i++ {
		if err := eng.Put([]byte(fmt.Sprintf("wal:key:%d", i)), []byte(fmt.Sprintf("val-%d", i))); err != nil {
			t.Fatalf("Put %d: %v", i, err)
		}
	}
	if err := eng.Sync(); err != nil {
		t.Fatalf("explicit Sync: %v", err)
	}
	if st := eng.Stats(); st.WALSyncsTotal < 6 {
		t.Fatalf("expected WALSyncsTotal >= 6 under SyncAlways + Sync(), got %d", st.WALSyncsTotal)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Verify 8-byte RGLSMWL2 header on wal.log
	walPath := filepath.Join(dir, "wal.log")
	origWAL, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("read wal.log: %v", err)
	}
	if len(origWAL) < 8 || !bytes.Equal(origWAL[:8], walMagicV2[:]) {
		t.Fatalf("expected RGLSMWL2 magic header, got %q", origWAL[:min(8, len(origWAL))])
	}

	// 1. Append an incomplete torn frame at EOF (13 bytes of partial frame)
	tornFrame := encodeWALRecord(Entry{Key: []byte("torn:key"), Value: []byte("never-finished"), SeqNum: 99})
	tornPrefix := tornFrame[:13]
	withTornTail := append(append([]byte(nil), origWAL...), tornPrefix...)
	if err := os.WriteFile(walPath, withTornTail, 0o644); err != nil {
		t.Fatalf("write torn wal: %v", err)
	}

	// With TruncateCorruptTail=false, Open must reject the torn tail with ErrCorruptWAL
	if _, err := Open(Options{Dir: dir, TruncateCorruptTail: Bool(false)}); !errors.Is(err, ErrCorruptWAL) {
		t.Fatalf("expected ErrCorruptWAL when TruncateCorruptTail=false, got %v", err)
	}

	// With default TruncateCorruptTail=true, Open must trim exact torn bytes and recover the 5 valid keys
	engRecovered, err := Open(Options{Dir: dir, SyncMode: SyncNone})
	if err != nil {
		t.Fatalf("Open with torn tail recovery: %v", err)
	}
	st := engRecovered.Stats()
	if st.WALTornBytesTrimmed != uint64(len(tornPrefix)) {
		t.Fatalf("expected WALTornBytesTrimmed=%d, got %d", len(tornPrefix), st.WALTornBytesTrimmed)
	}
	for i := 0; i < 5; i++ {
		got, ok, err := engRecovered.Get([]byte(fmt.Sprintf("wal:key:%d", i)))
		if err != nil || !ok || string(got) != fmt.Sprintf("val-%d", i) {
			t.Fatalf("recovered key %d mismatch: ok=%v got=%q err=%v", i, ok, string(got), err)
		}
	}
	if _, ok, _ := engRecovered.Get([]byte("torn:key")); ok {
		t.Fatalf("expected torn tail key to be discarded")
	}
	_ = engRecovered.Close()

	// Verify file on disk was physically truncated back to origWAL length
	afterTruncWAL, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("read truncated wal: %v", err)
	}
	if len(afterTruncWAL) != len(origWAL) {
		t.Fatalf("expected truncated wal size %d, got %d", len(origWAL), len(afterTruncWAL))
	}

	// 2. Corrupt a byte in the middle of the WAL (inside record 1, followed by valid records 2..5)
	midCorrupt := append([]byte(nil), origWAL...)
	midCorrupt[20] ^= 0x40
	if err := os.WriteFile(walPath, midCorrupt, 0o644); err != nil {
		t.Fatalf("write mid-corrupt wal: %v", err)
	}
	if _, err := Open(Options{Dir: dir}); !errors.Is(err, ErrCorruptWAL) {
		t.Fatalf("expected ErrCorruptWAL for mid-file payload corruption, got %v", err)
	}

	// 3. Corrupt record 1's BodyLen header field specifically so it claims a huge length while valid records follow
	lenCorrupt := append([]byte(nil), origWAL...)
	binary.LittleEndian.PutUint32(lenCorrupt[12:16], 9999999)
	if err := os.WriteFile(walPath, lenCorrupt, 0o644); err != nil {
		t.Fatalf("write len-corrupt wal: %v", err)
	}
	if _, err := Open(Options{Dir: dir}); !errors.Is(err, ErrCorruptWAL) {
		t.Fatalf("expected ErrCorruptWAL for mid-file BodyLen corruption, got %v", err)
	}
}

func writeLegacyV1SSTableForTest(path string, level int, entries []Entry) error {
	bloom := NewBloomFilter(len(entries), 10)
	var buf bytes.Buffer
	buf.Write(sstableMagic[:]) // v1 magic RGSST\x01\x00\x00

	var indexEntries []sstableBlockIndexEntry
	var minSeq, maxSeq uint64
	blockKeys := 4
	for i := 0; i < len(entries); i += blockKeys {
		end := min(i+blockKeys, len(entries))
		chunk := entries[i:end]
		blockOffset := uint64(buf.Len())

		var blockBuf bytes.Buffer
		var countHdr [4]byte
		binary.LittleEndian.PutUint32(countHdr[:], uint32(len(chunk)))
		blockBuf.Write(countHdr[:])

		var prevKey []byte
		for _, e := range chunk {
			bloom.Add(e.Key)
			if minSeq == 0 || e.SeqNum < minSeq {
				minSeq = e.SeqNum
			}
			if e.SeqNum > maxSeq {
				maxSeq = e.SeqNum
			}
			shared := sharedPrefixLength(prevKey, e.Key)
			unshared := len(e.Key) - shared
			var ubuf [binary.MaxVarintLen64 * 4]byte
			n := binary.PutUvarint(ubuf[0:], uint64(shared))
			n += binary.PutUvarint(ubuf[n:], uint64(unshared))
			n += binary.PutUvarint(ubuf[n:], uint64(len(e.Value)))
			n += binary.PutUvarint(ubuf[n:], e.SeqNum)
			blockBuf.Write(ubuf[:n])
			if e.Tombstone {
				blockBuf.WriteByte(1)
			} else {
				blockBuf.WriteByte(0)
			}
			var expBytes [8]byte
			binary.LittleEndian.PutUint64(expBytes[:], uint64(e.ExpiresAtUnixNano))
			blockBuf.Write(expBytes[:])
			blockBuf.Write(e.Key[shared:])
			blockBuf.Write(e.Value)
			prevKey = e.Key
		}

		blockBytes := blockBuf.Bytes()
		var crcBytes [4]byte
		binary.LittleEndian.PutUint32(crcBytes[:], crc32.ChecksumIEEE(blockBytes))
		buf.Write(blockBytes)
		buf.Write(crcBytes[:])

		indexEntries = append(indexEntries, sstableBlockIndexEntry{
			FirstKey: append([]byte(nil), chunk[0].Key...),
			Offset:   blockOffset,
			Length:   uint64(len(blockBytes) + 4),
		})
	}

	indexOffset := uint64(buf.Len())
	var indexBuf bytes.Buffer
	var idxCount [4]byte
	binary.LittleEndian.PutUint32(idxCount[:], uint32(len(indexEntries)))
	indexBuf.Write(idxCount[:])
	for _, ie := range indexEntries {
		var ubuf [binary.MaxVarintLen64 * 3]byte
		n := binary.PutUvarint(ubuf[0:], uint64(len(ie.FirstKey)))
		n += binary.PutUvarint(ubuf[n:], ie.Offset)
		n += binary.PutUvarint(ubuf[n:], ie.Length)
		indexBuf.Write(ubuf[:n])
		indexBuf.Write(ie.FirstKey)
	}
	buf.Write(indexBuf.Bytes())
	indexLen := uint64(indexBuf.Len())

	bloomOffset := uint64(buf.Len())
	bloomBytes := bloom.MarshalBinary()
	buf.Write(bloomBytes)
	bloomLen := uint64(len(bloomBytes))

	var footer [68]byte
	binary.LittleEndian.PutUint64(footer[0:8], indexOffset)
	binary.LittleEndian.PutUint64(footer[8:16], indexLen)
	binary.LittleEndian.PutUint64(footer[16:24], bloomOffset)
	binary.LittleEndian.PutUint64(footer[24:32], bloomLen)
	binary.LittleEndian.PutUint64(footer[32:40], minSeq)
	binary.LittleEndian.PutUint64(footer[40:48], maxSeq)
	binary.LittleEndian.PutUint64(footer[48:56], uint64(len(entries)))
	binary.LittleEndian.PutUint32(footer[56:60], uint32(level))
	copy(footer[60:68], sstableMagic[:])
	buf.Write(footer[:])

	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func encodeLegacyV1WALRecordForTest(e Entry) []byte {
	var body []byte
	body = encodeWALRecordBody(body, e)
	frame := make([]byte, 8+len(body))
	binary.LittleEndian.PutUint32(frame[0:4], crc32.ChecksumIEEE(body))
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(body)))
	copy(frame[8:], body)
	return frame
}

func TestV2BackwardCompatibilityLegacyV1SSTableAndLegacyV1WAL(t *testing.T) {
	dir := t.TempDir()

	// Create a legacy v0.1.0 directory: v1 SSTable + v1 IEEE WAL + no MANIFEST
	v1Entries := []Entry{
		{Key: []byte("legacy:001"), Value: []byte("v1-one"), SeqNum: 1},
		{Key: []byte("legacy:002"), Value: []byte("v1-two"), SeqNum: 2},
		{Key: []byte("legacy:003"), Value: []byte("v1-three"), SeqNum: 3},
		{Key: []byte("legacy:004"), Value: []byte("v1-four"), SeqNum: 4},
		{Key: []byte("legacy:005"), Value: []byte("v1-five"), SeqNum: 5},
	}
	if err := writeLegacyV1SSTableForTest(filepath.Join(dir, "sst_L1_000007.sst"), 1, v1Entries); err != nil {
		t.Fatalf("write legacy v1 sstable: %v", err)
	}
	var legacyWAL bytes.Buffer
	legacyWAL.Write(encodeLegacyV1WALRecordForTest(Entry{Key: []byte("legacy:wal"), Value: []byte("from-ieee-wal"), SeqNum: 6}))
	if err := os.WriteFile(filepath.Join(dir, "wal.log"), legacyWAL.Bytes(), 0o644); err != nil {
		t.Fatalf("write legacy v1 wal: %v", err)
	}

	eng, err := Open(Options{Dir: dir, SyncMode: SyncNone})
	if err != nil {
		t.Fatalf("Open legacy v0.1.0 directory: %v", err)
	}

	for _, exp := range v1Entries {
		got, ok, err := eng.Get(exp.Key)
		if err != nil || !ok || !bytes.Equal(got, exp.Value) {
			t.Fatalf("Get legacy SSTable key %s: ok=%v got=%q err=%v", exp.Key, ok, got, err)
		}
	}
	gotWAL, ok, err := eng.Get([]byte("legacy:wal"))
	if err != nil || !ok || string(gotWAL) != "from-ieee-wal" {
		t.Fatalf("Get legacy WAL key: ok=%v got=%q err=%v", ok, gotWAL, err)
	}

	// Write a new v2 entry, compact everything to v2 SSTables, close and reopen
	if err := eng.Put([]byte("modern:v2"), []byte("castagnoli")); err != nil {
		t.Fatalf("Put v2 entry: %v", err)
	}
	if err := eng.CompactAll(); err != nil {
		t.Fatalf("CompactAll mixed v1+v2: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	insp, err := InspectDir(dir)
	if err != nil {
		t.Fatalf("InspectDir after upgrade: %v", err)
	}
	if !insp.ManifestPresent || !insp.ManifestValid || !insp.AllSSTablesCRCValid {
		t.Fatalf("expected valid MANIFEST and v2 SSTables after upgrade, got %+v", insp)
	}
	for _, s := range insp.SSTables {
		if s.FormatVersion != 2 {
			t.Fatalf("expected compacted SSTable format version 2, got %d", s.FormatVersion)
		}
	}
}

func TestV2ManifestCrashRecoveryOrphanedTmpAndUncommittedSSTables(t *testing.T) {
	dir := t.TempDir()

	eng, err := Open(Options{Dir: dir, SyncMode: SyncNone})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for i := 0; i < 25; i++ {
		if err := eng.Put([]byte(fmt.Sprintf("committed:%03d", i)), []byte(fmt.Sprintf("v-%03d", i))); err != nil {
			t.Fatalf("Put %d: %v", i, err)
		}
	}
	if err := eng.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Simulate crash artifacts left before MANIFEST swap:
	// 1) Orphaned .sst.tmp and MANIFEST.tmp files
	if err := os.WriteFile(filepath.Join(dir, "sst_L0_000998.sst.tmp"), []byte("partial-tmp"), 0o644); err != nil {
		t.Fatalf("write orphan sst.tmp: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "MANIFEST.tmp"), []byte("partial-manifest"), 0o644); err != nil {
		t.Fatalf("write orphan MANIFEST.tmp: %v", err)
	}
	// 2) Fully written .sst file NOT referenced in MANIFEST
	uncommittedPath := filepath.Join(dir, "sst_L0_000999.sst")
	uncommittedSST, err := writeSSTable(uncommittedPath, "sst_L0_000999", 0, []Entry{
		{Key: []byte("phantom:uncommitted"), Value: []byte("should-be-gc-deleted"), SeqNum: 500},
	}, 8, 10, nil)
	if err != nil {
		t.Fatalf("write uncommitted sstable: %v", err)
	}
	uncommittedSST.forceCleanup()

	// Offline InspectDir before recovery should report both the orphaned SSTable and temp files
	inspBefore, err := InspectDir(dir)
	if err != nil {
		t.Fatalf("InspectDir before Open: %v", err)
	}
	if len(inspBefore.OrphanedSSTables) != 1 || len(inspBefore.OrphanedTempFiles) != 2 {
		t.Fatalf("expected 1 orphaned SSTable and 2 orphaned temp files, got %+v", inspBefore)
	}

	// Reopen: MANIFEST recovery must purge uncommitted .sst and .tmp artifacts
	eng2, err := Open(Options{Dir: dir, SyncMode: SyncNone})
	if err != nil {
		t.Fatalf("Reopen after simulated crash: %v", err)
	}
	defer func() { _ = eng2.Close() }()

	if _, found, err := eng2.Get([]byte("phantom:uncommitted")); err != nil || found {
		t.Fatalf("expected uncommitted SSTable key to be absent, got found=%v err=%v", found, err)
	}
	for i := 0; i < 25; i++ {
		val, found, err := eng2.Get([]byte(fmt.Sprintf("committed:%03d", i)))
		if err != nil || !found || string(val) != fmt.Sprintf("v-%03d", i) {
			t.Fatalf("committed key %d lost: found=%v val=%q err=%v", i, found, string(val), err)
		}
	}

	if _, err := os.Stat(uncommittedPath); !os.IsNotExist(err) {
		t.Fatalf("expected uncommitted .sst file to be garbage-collected on Open")
	}
	if _, err := os.Stat(filepath.Join(dir, "sst_L0_000998.sst.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected orphaned .sst.tmp file to be deleted on Open")
	}
}

func TestV2BlockCacheHitsEvictionAndMutationIsolation(t *testing.T) {
	dir := t.TempDir()

	// Populate 32 keys with BlockKeys=4 (8 blocks) and BlockCacheCapacity=3 to exercise hits & LRU eviction
	eng, err := Open(Options{
		Dir:                dir,
		BlockKeys:          4,
		BlockCacheCapacity: 3,
		SyncMode:           SyncNone,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for i := 0; i < 32; i++ {
		if err := eng.Put([]byte(fmt.Sprintf("cache:key:%03d", i)), []byte(fmt.Sprintf("immutable-val-%03d", i))); err != nil {
			t.Fatalf("Put %d: %v", i, err)
		}
	}
	if err := eng.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen so block cache starts completely cold (and verify openSSTable did NOT decode blocks on Open!)
	eng2, err := Open(Options{
		Dir:                dir,
		BlockKeys:          4,
		BlockCacheCapacity: 3,
		SyncMode:           SyncNone,
	})
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer func() { _ = eng2.Close() }()

	if st := eng2.Stats(); st.SSTableBlockReads != 0 || st.BlockCacheHits != 0 || st.BlockCacheMisses != 0 {
		t.Fatalf("expected 0 block reads on O(1) Open, got %+v", st)
	}

	// Cold read of key 000 -> 1 miss, 1 physical block read
	val0, ok, err := eng2.Get([]byte("cache:key:000"))
	if err != nil || !ok || string(val0) != "immutable-val-000" {
		t.Fatalf("cold Get: ok=%v val=%q err=%v", ok, string(val0), err)
	}
	st1 := eng2.Stats()
	if st1.BlockCacheMisses != 1 || st1.SSTableBlockReads != 1 || st1.BlockCacheHits != 0 {
		t.Fatalf("expected 1 miss / 1 read / 0 hits, got %+v", st1)
	}

	// Mutate caller's returned slice aggressively
	for i := range val0 {
		val0[i] = 'X'
	}

	// Hot read of key 000 and sibling key 002 in the SAME block -> 2 cache hits, 0 additional disk block reads, uncorrupted value!
	val0Again, ok, err := eng2.Get([]byte("cache:key:000"))
	if err != nil || !ok || string(val0Again) != "immutable-val-000" {
		t.Fatalf("cached Get corrupted by caller mutation: got %q", string(val0Again))
	}
	val2, ok, err := eng2.Get([]byte("cache:key:002"))
	if err != nil || !ok || string(val2) != "immutable-val-002" {
		t.Fatalf("sibling cached Get failed: got %q", string(val2))
	}
	st2 := eng2.Stats()
	if st2.BlockCacheHits != 2 || st2.BlockCacheMisses != 1 || st2.SSTableBlockReads != 1 {
		t.Fatalf("expected 2 hits / 1 miss / 1 physical read, got %+v", st2)
	}

	// Touch 3 more distinct blocks (keys 004, 008, 012) -> evicts block 0 from capacity=3 LRU cache
	for _, k := range []string{"cache:key:004", "cache:key:008", "cache:key:012"} {
		if _, ok, err := eng2.Get([]byte(k)); err != nil || !ok {
			t.Fatalf("Get %s: ok=%v err=%v", k, ok, err)
		}
	}
	// Reading key 000 again must now incur a miss because block 0 was LRU-evicted
	if _, ok, err := eng2.Get([]byte("cache:key:000")); err != nil || !ok {
		t.Fatalf("re-read evicted key 000: ok=%v err=%v", ok, err)
	}
	if st3 := eng2.Stats(); st3.BlockCacheMisses != 5 {
		t.Fatalf("expected 5 total misses after LRU eviction, got %+v", st3)
	}
}

func TestV2StreamingBlockSeekingIteratorLimit10AndSnapshots(t *testing.T) {
	dir := t.TempDir()

	eng, err := Open(Options{
		Dir:                    dir,
		MemTableFlushThreshold: 512 * 1024,
		BlockKeys:              32, // 4,000 keys -> 125 blocks
		BlockCacheCapacity:     64,
		L0CompactionTrigger:    4,
		MaxLevels:              4,
		SyncMode:               SyncNone,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Write 4,000 keys and compact to L1+
	for i := 0; i < 4000; i++ {
		k := []byte(fmt.Sprintf("item:%05d", i))
		v := []byte(fmt.Sprintf("l1-v-%05d", i))
		if err := eng.Put(k, v); err != nil {
			t.Fatalf("Put %d: %v", i, err)
		}
	}
	if err := eng.CompactAll(); err != nil {
		t.Fatalf("CompactAll: %v", err)
	}

	// Create an L0 SSTable with overwrites & tombstones in the target range [2500..2520)
	if err := eng.Put([]byte("item:02501"), []byte("l0-updated-02501")); err != nil {
		t.Fatalf("Put L0 update: %v", err)
	}
	if err := eng.Delete([]byte("item:02502")); err != nil {
		t.Fatalf("Delete L0 key: %v", err)
	}
	if err := eng.Flush(); err != nil {
		t.Fatalf("Flush L0: %v", err)
	}

	// Close & reopen to measure cold-cache block reads during a small limit=10 Scan!
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	eng2, err := Open(Options{
		Dir:                    dir,
		MemTableFlushThreshold: 512 * 1024,
		BlockKeys:              32,
		BlockCacheCapacity:     64,
		SyncMode:               SyncNone,
	})
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer func() { _ = eng2.Close() }()

	// Add MemTable mutations: overwrite 02503, delete 02504, expired TTL on 02505
	if err := eng2.Put([]byte("item:02503"), []byte("mem-updated-02503")); err != nil {
		t.Fatalf("Put mem update: %v", err)
	}
	if err := eng2.Delete([]byte("item:02504")); err != nil {
		t.Fatalf("Delete mem key: %v", err)
	}
	if err := eng2.PutWithTTL([]byte("item:02505"), []byte("expired-soon"), 5*time.Millisecond); err != nil {
		t.Fatalf("PutWithTTL: %v", err)
	}
	time.Sleep(12 * time.Millisecond)

	// Capture point-in-time snapshot BEFORE further mutations!
	snap := eng2.NewSnapshot()
	defer func() { _ = snap.Close() }()

	beforeReads := eng2.Stats().SSTableBlockReads
	got, err := eng2.Scan([]byte("item:02500"), []byte("item:03999"), 10)
	if err != nil {
		t.Fatalf("Scan limit=10: %v", err)
	}
	afterReads := eng2.Stats().SSTableBlockReads
	blocksDecoded := afterReads - beforeReads

	// Out of ~125 blocks in L1 + 1 block in L0, seeking to item:02500 with limit=10 must touch at most 3 blocks total!
	if blocksDecoded > 3 {
		t.Fatalf("expected streaming block-seeking Scan(limit=10) to decode <= 3 blocks, decoded %d blocks!", blocksDecoded)
	}
	if len(got) != 10 {
		t.Fatalf("expected 10 entries, got %d", len(got))
	}

	// Expected live keys starting at 02500 (02502 deleted in L0, 02504 deleted in Mem, 02505 TTL-expired shadowing L1!):
	// 02500, 02501(l0), 02503(mem), 02506, 02507, 02508, 02509, 02510, 02511, 02512
	expectedKeys := []string{
		"item:02500", "item:02501", "item:02503", "item:02506", "item:02507",
		"item:02508", "item:02509", "item:02510", "item:02511", "item:02512",
	}
	for i, wantK := range expectedKeys {
		if string(got[i].Key) != wantK {
			t.Fatalf("Scan[%d]: expected key %s, got %s", i, wantK, string(got[i].Key))
		}
	}
	if string(got[1].Value) != "l0-updated-02501" || string(got[2].Value) != "mem-updated-02503" {
		t.Fatalf("unexpected merged values: [1]=%q [2]=%q", got[1].Value, got[2].Value)
	}

	// Mutate engine HEAVILY after snapshot (overwrite MemTable keys, resurrect deleted key, Flush, and CompactAll!)
	if err := eng2.Put([]byte("item:02500"), []byte("post-snapshot-overwrite")); err != nil {
		t.Fatalf("post-snap Put 02500: %v", err)
	}
	if err := eng2.Put([]byte("item:02503"), []byte("post-snapshot-mem-overwrite")); err != nil {
		t.Fatalf("post-snap Put 02503: %v", err)
	}
	if err := eng2.Put([]byte("item:02502"), []byte("resurrected-after-snap")); err != nil {
		t.Fatalf("post-snap resurrect 02502: %v", err)
	}
	if err := eng2.CompactAll(); err != nil {
		t.Fatalf("post-snap CompactAll: %v", err)
	}

	// Verify Snapshot still observes the exact pre-mutation point-in-time state!
	snapVal0, ok, err := snap.Get([]byte("item:02500"))
	if err != nil || !ok || string(snapVal0) != "l1-v-02500" {
		t.Fatalf("Snapshot Get 02500: ok=%v got=%q err=%v", ok, snapVal0, err)
	}
	snapVal3, ok, err := snap.Get([]byte("item:02503"))
	if err != nil || !ok || string(snapVal3) != "mem-updated-02503" {
		t.Fatalf("Snapshot Get 02503 (MVCC MemTable): ok=%v got=%q err=%v", ok, snapVal3, err)
	}
	if _, ok, err := snap.Get([]byte("item:02502")); err != nil || ok {
		t.Fatalf("Snapshot Get 02502 should remain deleted at snapSeq, got ok=%v err=%v", ok, err)
	}
	snapScan, err := snap.Scan([]byte("item:02500"), []byte("item:03999"), 10)
	if err != nil || len(snapScan) != 10 {
		t.Fatalf("Snapshot Scan failed: len=%d err=%v", len(snapScan), err)
	}
	for i, wantK := range expectedKeys {
		if string(snapScan[i].Key) != wantK {
			t.Fatalf("Snapshot Scan[%d]: want %s, got %s", i, wantK, snapScan[i].Key)
		}
	}

	// Verify direct NewIterator allows concurrent Engine writes inside the loop without deadlocking!
	it, err := eng2.NewIterator([]byte("item:00000"), []byte("item:00005"))
	if err != nil {
		t.Fatalf("NewIterator: %v", err)
	}
	count := 0
	for it.Valid() {
		ent := it.Entry()
		if err := eng2.Put([]byte("concurrent:write:"+string(ent.Key)), []byte("ok")); err != nil {
			t.Fatalf("Put inside Iterator loop: %v", err)
		}
		count++
		it.Next()
	}
	if err := it.Err(); err != nil {
		t.Fatalf("Iterator Err: %v", err)
	}
	if err := it.Close(); err != nil {
		t.Fatalf("Iterator Close: %v", err)
	}
	if count != 5 {
		t.Fatalf("expected 5 iterated entries, got %d", count)
	}
}

func TestV2PayloadLimitsInspectDirAndHTTPHandler(t *testing.T) {
	dir := t.TempDir()

	eng, err := Open(Options{
		Dir:           dir,
		MaxKeyBytes:   32,
		MaxValueBytes: 128,
		SyncMode:      SyncNone,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// 1. Direct API payload limits & atomic WriteBatch validation
	bigKey := bytes.Repeat([]byte("k"), 33)
	bigVal := bytes.Repeat([]byte("v"), 129)
	if err := eng.Put(bigKey, []byte("ok")); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge on oversized key, got %v", err)
	}
	if err := eng.Put([]byte("ok"), bigVal); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge on oversized value, got %v", err)
	}
	if err := eng.Delete(bigKey); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge on Delete oversized key, got %v", err)
	}
	if err := eng.WriteBatch([]BatchOp{
		{Key: []byte("batch:should-not-commit"), Value: []byte("v1")},
		{Key: []byte("batch:too-big"), Value: bigVal},
	}); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge on WriteBatch, got %v", err)
	}
	if _, found, _ := eng.Get([]byte("batch:should-not-commit")); found {
		t.Fatalf("failed WriteBatch must not partially commit earlier ops")
	}

	// 2. Standalone HTTPHandler end-to-end test
	srv := httptest.NewServer(eng.HTTPHandler())
	defer srv.Close()
	client := srv.Client()

	// PUT /put?key=alpha:1
	reqPut, _ := http.NewRequest(http.MethodPut, srv.URL+"/put?key=alpha:1", strings.NewReader("val-one"))
	resp, err := client.Do(reqPut)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /put status=%v err=%v", respStatus(resp), err)
	}
	_ = resp.Body.Close()

	// POST /put with JSON body
	resp, err = client.Post(srv.URL+"/put", "application/json", strings.NewReader(`{"key":"alpha:2","value":"val-two"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /put JSON status=%v err=%v", respStatus(resp), err)
	}
	_ = resp.Body.Close()

	// PUT /put exceeding MaxValueBytes -> 413 Request Entity Too Large
	reqBigVal, _ := http.NewRequest(http.MethodPut, srv.URL+"/put?key=ok", bytes.NewReader(bigVal))
	resp, err = client.Do(reqBigVal)
	if err != nil || resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized value PUT, got %v (err=%v)", respStatus(resp), err)
	}
	_ = resp.Body.Close()

	// GET /get exceeding MaxKeyBytes -> 413 Request Entity Too Large
	resp, err = client.Get(srv.URL + "/get?key=" + string(bigKey))
	if err != nil || resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized key GET, got %v (err=%v)", respStatus(resp), err)
	}
	_ = resp.Body.Close()

	// GET /get?key=alpha:1 -> 200 OK JSON + raw=1 mode
	resp, err = client.Get(srv.URL + "/get?key=alpha:1")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /get hit: status=%v err=%v", respStatus(resp), err)
	}
	var getBody struct {
		Key   string `json:"key"`
		Value string `json:"value"`
		Found bool   `json:"found"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&getBody); err != nil {
		t.Fatalf("decode GET /get: %v", err)
	}
	_ = resp.Body.Close()
	if getBody.Value != "val-one" || !getBody.Found {
		t.Fatalf("unexpected GET /get payload: %+v", getBody)
	}

	resp, err = client.Get(srv.URL + "/get?key=alpha:2&raw=1")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /get raw=1: status=%v err=%v", respStatus(resp), err)
	}
	rawVal, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(rawVal) != "val-two" {
		t.Fatalf("expected raw val-two, got %q", string(rawVal))
	}

	// GET /get?key=missing -> 404 Not Found
	resp, err = client.Get(srv.URL + "/get?key=missing")
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on missing key, got %v (err=%v)", respStatus(resp), err)
	}
	_ = resp.Body.Close()

	// GET /scan?prefix=alpha:&limit=1 -> 1 entry
	resp, err = client.Get(srv.URL + "/scan?prefix=alpha:&limit=1")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /scan status=%v err=%v", respStatus(resp), err)
	}
	var scanBody struct {
		Count   int             `json:"count"`
		Entries []httpScanEntry `json:"entries"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&scanBody); err != nil {
		t.Fatalf("decode /scan: %v", err)
	}
	_ = resp.Body.Close()
	if scanBody.Count != 1 || scanBody.Entries[0].Key != "alpha:1" {
		t.Fatalf("unexpected /scan result: %+v", scanBody)
	}

	// DELETE /delete?key=alpha:1 -> 200 OK, followed by 404 on GET
	reqDel, _ := http.NewRequest(http.MethodDelete, srv.URL+"/delete?key=alpha:1", nil)
	resp, err = client.Do(reqDel)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /delete status=%v err=%v", respStatus(resp), err)
	}
	_ = resp.Body.Close()

	resp, err = client.Get(srv.URL + "/get?key=alpha:1")
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after DELETE, got %v", respStatus(resp))
	}
	_ = resp.Body.Close()

	// POST /flush, POST /compact, GET /stats
	resp, err = client.Post(srv.URL+"/flush", "application/json", nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /flush status=%v err=%v", respStatus(resp), err)
	}
	_ = resp.Body.Close()

	resp, err = client.Post(srv.URL+"/compact", "application/json", nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /compact status=%v err=%v", respStatus(resp), err)
	}
	_ = resp.Body.Close()

	resp, err = client.Get(srv.URL + "/stats")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /stats status=%v err=%v", respStatus(resp), err)
	}
	var httpStats Stats
	if err := json.NewDecoder(resp.Body).Decode(&httpStats); err != nil {
		t.Fatalf("decode /stats: %v", err)
	}
	_ = resp.Body.Close()
	if httpStats.FlushesTotal == 0 || httpStats.CompactionsTotal == 0 {
		t.Fatalf("expected non-zero flushes and compactions in /stats, got %+v", httpStats)
	}

	// Write one unflushed WAL entry, close engine, and test InspectDir healthy + damaged SSTable CRC detection
	if err := eng.Put([]byte("wal:live"), []byte("1")); err != nil {
		t.Fatalf("Put wal:live: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	inspOK, err := InspectDir(dir)
	if err != nil {
		t.Fatalf("InspectDir healthy: %v", err)
	}
	if !inspOK.ManifestPresent || !inspOK.ManifestValid || !inspOK.AllSSTablesCRCValid ||
		inspOK.ActiveSSTableCount == 0 || inspOK.WALFormatVersion != 2 || inspOK.WALValidRecords != 1 || inspOK.WALCorrupt {
		t.Fatalf("unexpected InspectDir report on healthy dir: %+v", inspOK)
	}

	// Flip 1 byte in the first SSTable data block (offset 14, right after 8-byte magic + 4-byte count) and verify InspectDir detects CRC failure
	targetSST := inspOK.SSTables[0].Path
	rawSST, err := os.ReadFile(targetSST)
	if err != nil {
		t.Fatalf("read target sstable: %v", err)
	}
	rawSST[14] ^= 0xff
	if err := os.WriteFile(targetSST, rawSST, 0o644); err != nil {
		t.Fatalf("write damaged sstable: %v", err)
	}

	inspBad, err := InspectDir(dir)
	if err != nil {
		t.Fatalf("InspectDir damaged sstable: %v", err)
	}
	if inspBad.AllSSTablesCRCValid || inspBad.SSTables[0].CRCValid {
		t.Fatalf("expected InspectDir to flag corrupted SSTable block CRC, got %+v", inspBad)
	}
}

func TestV2ConcurrentReadsWritesSnapshotsAndCompactionRace(t *testing.T) {
	dir := t.TempDir()
	eng, err := Open(Options{
		Dir:                    dir,
		MemTableFlushThreshold: 4096,
		BlockKeys:              8,
		BlockCacheCapacity:     32,
		L0CompactionTrigger:    3,
		SyncMode:               SyncNone,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	var wg sync.WaitGroup
	// 4 concurrent writers
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 80; i++ {
				k := []byte(fmt.Sprintf("race:%02d:%04d", worker, i%25))
				v := []byte(fmt.Sprintf("val-%d-%d", worker, i))
				if i%7 == 0 {
					_ = eng.Delete(k)
				} else {
					_ = eng.Put(k, v)
				}
			}
		}(w)
	}
	// 4 concurrent readers + iterators + snapshots + compactor
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func(reader int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				k := []byte(fmt.Sprintf("race:%02d:%04d", reader, i%25))
				val, ok, err := eng.Get(k)
				if err != nil {
					t.Errorf("concurrent Get: %v", err)
					return
				}
				if ok && len(val) > 0 {
					val[0] ^= 0x01 // ensure mutating returned slice never triggers race detector!
				}
				snap := eng.NewSnapshot()
				_, _ = snap.ScanPrefix([]byte("race:"), 5)
				_ = snap.Close()
				if reader == 0 && i%15 == 0 {
					_ = eng.CompactAll()
				}
			}
		}(r)
	}
	wg.Wait()
}

func respStatus(r *http.Response) int {
	if r == nil {
		return 0
	}
	return r.StatusCode
}

func BenchmarkLSMGetSSTableHit4000(b *testing.B) {
	dir := b.TempDir()
	eng, err := Open(Options{
		Dir:                    dir,
		MemTableFlushThreshold: 4 * 1024 * 1024,
		BlockKeys:              32,
		BlockCacheCapacity:     256,
		SyncMode:               SyncNone,
	})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	keys := make([][]byte, 4000)
	val := bytes.Repeat([]byte("x"), 64)
	for i := 0; i < 4000; i++ {
		keys[i] = []byte(fmt.Sprintf("bench:tenant:orders:%06d", i))
		if err := eng.Put(keys[i], val); err != nil {
			b.Fatalf("Put: %v", err)
		}
	}
	if err := eng.CompactAll(); err != nil {
		b.Fatalf("CompactAll: %v", err)
	}
	// Warm decoded block cache
	for i := 0; i < 4000; i += 32 {
		_, _, _ = eng.Get(keys[i])
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, ok, err := eng.Get(keys[i%4000])
		if err != nil || !ok || len(got) != 64 {
			b.Fatalf("Get hit failed: ok=%v err=%v", ok, err)
		}
	}
}

func BenchmarkLSMScanPrefixLimit10Over4000(b *testing.B) {
	dir := b.TempDir()
	eng, err := Open(Options{
		Dir:                    dir,
		MemTableFlushThreshold: 4 * 1024 * 1024,
		BlockKeys:              32,
		BlockCacheCapacity:     256,
		SyncMode:               SyncNone,
	})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	val := bytes.Repeat([]byte("y"), 64)
	for i := 0; i < 4000; i++ {
		k := []byte(fmt.Sprintf("bench:tenant:orders:%06d", i))
		if err := eng.Put(k, val); err != nil {
			b.Fatalf("Put: %v", err)
		}
	}
	if err := eng.CompactAll(); err != nil {
		b.Fatalf("CompactAll: %v", err)
	}

	prefix := []byte("bench:tenant:orders:002")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.ScanPrefix(prefix, 10)
		if err != nil || len(res) != 10 {
			b.Fatalf("ScanPrefix limit=10: len=%d err=%v", len(res), err)
		}
	}
}
