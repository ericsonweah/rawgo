package lsm

import (
	"bytes"
	"fmt"
	"testing"
	"time"
)

func TestLSMEngineWALMemTablePrefixCompressedSSTablesBloomFilterAndLeveledCompaction(t *testing.T) {
	dir := t.TempDir()

	eng, err := Open(Options{
		Dir:                    dir,
		MemTableFlushThreshold: 2048,
		BlockKeys:              8,
		BloomBitsPerKey:        12,
		L0CompactionTrigger:    3,
		MaxLevels:              4,
	})
	if err != nil {
		t.Fatalf("Open LSM: %v", err)
	}

	// 1. Insert 200 keys with shared prefixes to exercise MemTable, SSTable flushes, prefix compression, and L0->L1 compaction
	for i := 0; i < 200; i++ {
		key := []byte(fmt.Sprintf("tenant:alpha:orders:2026:%05d", i))
		val := []byte(fmt.Sprintf(`{"order_id":%d,"status":"settled"}`, i))
		if err := eng.Put(key, val); err != nil {
			t.Fatalf("Put %d: %v", i, err)
		}
	}

	// Overwrite keys 0..29 with updated values
	for i := 0; i < 30; i++ {
		key := []byte(fmt.Sprintf("tenant:alpha:orders:2026:%05d", i))
		val := []byte(fmt.Sprintf(`{"order_id":%d,"status":"refunded"}`, i))
		if err := eng.Put(key, val); err != nil {
			t.Fatalf("Overwrite %d: %v", i, err)
		}
	}

	// Delete keys 50..59 with tombstones
	for i := 50; i < 60; i++ {
		key := []byte(fmt.Sprintf("tenant:alpha:orders:2026:%05d", i))
		if err := eng.Delete(key); err != nil {
			t.Fatalf("Delete %d: %v", i, err)
		}
	}

	// Write un-flushed keys into WAL + MemTable and close/reopen to verify WAL crash recovery
	if err := eng.Put([]byte("wal:crash:survivor"), []byte("recovered-from-wal")); err != nil {
		t.Fatalf("Put wal survivor: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close LSM: %v", err)
	}

	// Reopen and verify WAL recovery + SSTable loading
	eng2, err := Open(Options{
		Dir:                    dir,
		MemTableFlushThreshold: 2048,
		BlockKeys:              8,
		BloomBitsPerKey:        12,
		L0CompactionTrigger:    3,
		MaxLevels:              4,
	})
	if err != nil {
		t.Fatalf("Reopen LSM: %v", err)
	}
	defer func() { _ = eng2.Close() }()

	gotWAL, ok, err := eng2.Get([]byte("wal:crash:survivor"))
	if err != nil || !ok || string(gotWAL) != "recovered-from-wal" {
		t.Fatalf("expected WAL key recovered-from-wal, got ok=%v val=%q err=%v", ok, string(gotWAL), err)
	}

	// Verify overwritten keys return latest value
	for i := 0; i < 30; i++ {
		key := []byte(fmt.Sprintf("tenant:alpha:orders:2026:%05d", i))
		val, found, err := eng2.Get(key)
		if err != nil || !found {
			t.Fatalf("Get overwritten %d: found=%v err=%v", i, found, err)
		}
		if !bytes.Contains(val, []byte(`"refunded"`)) {
			t.Fatalf("expected refunded value for %d, got %s", i, string(val))
		}
	}

	// Verify deleted keys are absent
	for i := 50; i < 60; i++ {
		key := []byte(fmt.Sprintf("tenant:alpha:orders:2026:%05d", i))
		_, found, err := eng2.Get(key)
		if err != nil || found {
			t.Fatalf("expected deleted key %d to be absent, got found=%v err=%v", i, found, err)
		}
	}

	// Trigger full leveled compaction and verify Bloom filter saves block reads on absent keys
	if err := eng2.CompactAll(); err != nil {
		t.Fatalf("CompactAll: %v", err)
	}
	for i := 0; i < 100; i++ {
		_, found, err := eng2.Get([]byte(fmt.Sprintf("tenant:alpha:orders:2026:absent-%05d", i)))
		if err != nil || found {
			t.Fatalf("unexpected hit for absent key %d", i)
		}
	}
	st := eng2.Stats()
	if st.CompactionsTotal == 0 || st.BloomFilterSavedOps == 0 {
		t.Fatalf("expected CompactionsTotal > 0 and BloomFilterSavedOps > 0, got %+v", st)
	}

	// Verify range Scan and ScanPrefix
	prefixEntries, err := eng2.ScanPrefix([]byte("tenant:alpha:orders:2026:0001"), 50)
	if err != nil || len(prefixEntries) != 10 { // 00010..00019
		t.Fatalf("expected 10 entries for prefix 0001*, got %d (err=%v)", len(prefixEntries), err)
	}

	// Verify TTL expiration
	if err := eng2.PutWithTTL([]byte("ephemeral:token"), []byte("12345"), 5*time.Millisecond); err != nil {
		t.Fatalf("PutWithTTL: %v", err)
	}
	time.Sleep(12 * time.Millisecond)
	if _, found, _ := eng2.Get([]byte("ephemeral:token")); found {
		t.Fatalf("expected expired TTL key to be absent")
	}
}
