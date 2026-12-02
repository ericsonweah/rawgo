package crdt

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzCRDTSyncFrameAndWALDecode verifies that RCRD1 wire frame decoding and
// RWCRDWL1 WAL recovery/inspection never panic on arbitrary untrusted byte streams.
func FuzzCRDTSyncFrameAndWALDecode(f *testing.F) {
	nodePlain := NewSyncNode(SyncNodeConfig{NodeID: "fuzz-plain", MaxFrameBytes: 64 * 1024})
	nodeAuth := NewSyncNode(SyncNodeConfig{NodeID: "fuzz-auth", ClusterSecret: "fuzz-secret", MaxFrameBytes: 64 * 1024})

	var wireSeed bytes.Buffer
	_ = nodeAuth.writeFrame(&wireSeed, frameHello, helloPayload{
		DocID:        "doc:1",
		FromNodeID:   "node-a",
		MerkleDigest: "abc123",
	})
	f.Add(wireSeed.Bytes())

	deltaJSON, _ := json.Marshal(DeltaBatch{DocID: "doc:1", FromNodeID: "node-a"})
	var walSeed bytes.Buffer
	walSeed.WriteString(WALMagic)
	var hdr [walRecordHeaderBytes]byte
	hdr[0] = walKindDelta
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(deltaJSON)))
	binary.BigEndian.PutUint32(hdr[5:9], computeRecordCRC32C(walKindDelta, deltaJSON))
	walSeed.Write(hdr[:])
	walSeed.Write(deltaJSON)
	f.Add(walSeed.Bytes())
	f.Add([]byte("RCRD1\x01\x00\x00\x00\x02{}"))
	f.Add([]byte("RWCRDWL1\x01\x7f\xff\xff\xff\x00\x00\x00\x00"))
	f.Add([]byte{})

	walFuzzDir := f.TempDir()
	walPath := filepath.Join(walFuzzDir, "crdt.wal")

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 128*1024 {
			return
		}

		// 1. RCRD1 wire frame decode (plain & HMAC-verified).
		_, _, _ = nodePlain.readFrame(bytes.NewReader(data), false)
		_, _, _ = nodeAuth.readFrame(bytes.NewReader(data), true)

		// 2. RWCRDWL1 WAL inspection and recovery against arbitrary bytes.
		if err := os.WriteFile(walPath, data, 0o600); err == nil {
			_, _ = InspectStoreDir(walFuzzDir)
			if st, oerr := OpenDocumentStoreWithOptions(walFuzzDir, StoreOptions{
				NodeID:     "fuzz-store",
				SyncWrites: false,
			}); oerr == nil {
				_ = st.Close()
			}
		}
	})
}

func TestCRDTWALMidFileBitrotRejectedVsEOFTornTailTruncated(t *testing.T) {
	dir := t.TempDir()

	store, err := OpenDocumentStore(dir)
	if err != nil {
		t.Fatalf("OpenDocumentStore: %v", err)
	}

	doc1 := NewDocument("doc:one", "node-a")
	doc1.AddCounter("score", 10)
	if err := store.AppendDelta(doc1.ExportDeltaSince(nil)); err != nil {
		t.Fatalf("AppendDelta 1: %v", err)
	}

	doc2 := NewDocument("doc:two", "node-a")
	doc2.AddCounter("score", 20)
	if err := store.AppendDelta(doc2.ExportDeltaSince(nil)); err != nil {
		t.Fatalf("AppendDelta 2: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	walPath := filepath.Join(dir, "crdt.wal")
	cleanWAL, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("ReadFile clean WAL: %v", err)
	}

	// 1. Mid-file bitrot inside record 1 (while record 2 follows) MUST return ErrCorruptWAL
	// and MUST NOT silently truncate record 2!
	corruptMid := append([]byte(nil), cleanWAL...)
	rec1PayloadPos := len(WALMagic) + walRecordHeaderBytes + 2
	corruptMid[rec1PayloadPos] ^= 0xff
	if err := os.WriteFile(walPath, corruptMid, 0o600); err != nil {
		t.Fatalf("WriteFile corruptMid: %v", err)
	}

	if _, inspErr := InspectStoreDir(dir); !errors.Is(inspErr, ErrCorruptWAL) {
		t.Fatalf("expected InspectStoreDir to return ErrCorruptWAL on mid-file bitrot, got %v", inspErr)
	}
	if sBad, openErr := OpenDocumentStore(dir); !errors.Is(openErr, ErrCorruptWAL) {
		if sBad != nil {
			_ = sBad.Close()
		}
		t.Fatalf("expected OpenDocumentStore to return ErrCorruptWAL on mid-file bitrot, got %v", openErr)
	}
	afterFailedOpen, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("ReadFile after failed Open: %v", err)
	}
	if len(afterFailedOpen) != len(corruptMid) {
		t.Fatalf("expected failed Open on mid-file bitrot NOT to truncate WAL (got %d vs %d bytes)",
			len(afterFailedOpen), len(corruptMid))
	}

	// 2. Corrupt/incomplete tail at EOF MUST truncate cleanly and recover both committed records.
	tornEOF := append(append([]byte(nil), cleanWAL...), walKindDelta, 0, 0, 0, 32, 0xaa, 0xbb, 0xcc, 0xdd, '{')
	if err := os.WriteFile(walPath, tornEOF, 0o600); err != nil {
		t.Fatalf("WriteFile tornEOF: %v", err)
	}

	recovered, err := OpenDocumentStore(dir)
	if err != nil {
		t.Fatalf("OpenDocumentStore on EOF torn tail failed: %v", err)
	}
	defer recovered.Close()

	st := recovered.Stats()
	if st.TornTailRecoveries != 1 || st.TruncatedBytes != 10 {
		t.Fatalf("expected 1 torn-tail recovery trimming 10 bytes, got %+v", st)
	}
	d1, ok1 := recovered.GetDocument("doc:one")
	d2, ok2 := recovered.GetDocument("doc:two")
	if !ok1 || !ok2 || d1.CounterValue("score") != 10 || d2.CounterValue("score") != 20 {
		t.Fatalf("expected both doc:one (10) and doc:two (20) intact, got ok1=%v ok2=%v", ok1, ok2)
	}
}

func TestCRDTCLISelfTestAndInspect(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("self-test --json exit=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true, got %s", out.String())
	}

	dir := t.TempDir()
	st, err := OpenDocumentStore(dir)
	if err != nil {
		t.Fatalf("OpenDocumentStore: %v", err)
	}
	doc := NewDocument("doc:cli", "node-cli")
	doc.AddCounter("n", 1)
	_ = st.SaveDocument(doc)
	_ = st.Close()

	out.Reset()
	errOut.Reset()
	if code := RunCLI(context.Background(), []string{"inspect", "--json", dir}, &out, &errOut); code != 0 {
		t.Fatalf("inspect --json exit=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"wal_magic_valid":true`) {
		t.Fatalf("expected wal_magic_valid:true, got %s", out.String())
	}
}
