package lsm

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzWALAndSSTableDecode verifies that WAL frame decoders, Bloom/index decoders,
// and SSTable v1/v2 footer and prefix-compressed block decoders never panic on arbitrary bytes.
func FuzzWALAndSSTableDecode(f *testing.F) {
	seedWAL := encodeWALRecord(Entry{
		Key:               []byte("tenant:42:user:100"),
		Value:             []byte(`{"role":"admin"}`),
		SeqNum:            7,
		ExpiresAtUnixNano: 1893456000000000000,
	})
	f.Add(seedWAL)
	f.Add(append(walMagicV2[:], seedWAL...))

	tmpSeedDir, err := os.MkdirTemp("", "lsm-fuzz-seed-*")
	if err == nil {
		sstPath := filepath.Join(tmpSeedDir, "seed.sst")
		if sst, werr := writeSSTable(sstPath, "seed", 0, []Entry{
			{Key: []byte("alpha:001"), Value: []byte("v1"), SeqNum: 1},
			{Key: []byte("alpha:002"), Value: []byte("v2"), SeqNum: 2},
			{Key: []byte("beta:001"), Value: nil, SeqNum: 3, Tombstone: true},
		}, 2, 10, nil); werr == nil {
			sst.forceCleanup()
			if rawSST, rerr := os.ReadFile(sstPath); rerr == nil {
				f.Add(rawSST)
			}
		}
		_ = os.RemoveAll(tmpSeedDir)
	}
	f.Add([]byte{})
	f.Add([]byte("RGSST\x02\x00\x00corrupt"))

	fuzzScratchDir := f.TempDir()
	fuzzSSTPath := filepath.Join(fuzzScratchDir, "fuzz.sst")

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256*1024 {
			return
		}

		// 1. Direct WAL v2 and v1 frame decode + mid-stream scan.
		_, _, _ = decodeSingleWALFrame(data, true)
		_, _, _ = decodeSingleWALFrame(data, false)
		_ = hasValidWALFrameAfter(data, 0, true)
		_ = hasValidWALFrameAfter(data, 0, false)

		// Exercise inner WAL body varint/slice bounds with synthesized valid CRC32C header.
		if len(data) >= 17 && len(data) <= 4096 {
			framed := make([]byte, 8+len(data))
			copy(framed[8:], data)
			binary.LittleEndian.PutUint32(framed[0:4], checksumCRC32C(data))
			binary.LittleEndian.PutUint32(framed[4:8], uint32(len(data)))
			_, _, _ = decodeSingleWALFrame(framed, true)
		}

		// 2. Bloom filter and sparse index decode.
		if bf, err := UnmarshalBloomFilter(data); err == nil && bf != nil {
			_ = bf.MayContain([]byte("probe"))
		}
		_, _ = parseSparseBlockIndex(data, uint64(len(data)+64))

		// 3. Prefix-compressed SSTable block decode (raw and CRC-repaired).
		rawTable := &SSTable{formatVersion: 2, raw: data}
		_, _ = rawTable.decodeBlock(sstableBlockIndexEntry{Offset: 0, Length: uint64(len(data))})
		if len(data) >= 4 && len(data) <= 4096 {
			blk := make([]byte, len(data)+4)
			copy(blk, data)
			binary.LittleEndian.PutUint32(blk[len(data):], checksumCRC32C(data))
			crcTable := &SSTable{formatVersion: 2, raw: blk}
			_, _ = crcTable.decodeBlock(sstableBlockIndexEntry{Offset: 0, Length: uint64(len(blk))})
		}

		// 4. Full SSTable footer/metadata/block verification when magic matches or sufficient length.
		if len(data) >= 8+sstableV1FooterSize {
			if err := os.WriteFile(fuzzSSTPath, data, 0o644); err == nil {
				if sst, oerr := openSSTable(fuzzSSTPath, "fuzz", nil); oerr == nil {
					_ = sst.verifyAllBlocks()
					_, _, _, _ = sst.Get([]byte("alpha:001"))
					sst.forceCleanup()
				}
			}
		}
	})
}

func TestLSMCLISelfTestAndInspect(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("self-test --json exit=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected JSON ok:true, got %s", out.String())
	}

	dir := t.TempDir()
	eng, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := eng.Put([]byte("cli:key"), []byte("cli:val")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := eng.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	_ = eng.Close()

	out.Reset()
	errOut.Reset()
	if code := RunCLI(context.Background(), []string{"inspect", "--json", dir}, &out, &errOut); code != 0 {
		t.Fatalf("inspect --json exit=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"manifest_valid":true`) {
		t.Fatalf("expected manifest_valid:true, got %s", out.String())
	}
}
