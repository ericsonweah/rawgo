package oram

import (
	"bytes"
	"testing"
)

func TestPathORAMTwoServerPIRAndSearchableSymmetricEncryption(t *testing.T) {
	// 1. Stefanov Path ORAM oblivious read/write & leaf re-randomization
	oram := NewPathORAM(4, 4, 16, 32)
	payload := []byte("secret-record-07")
	_, traceW, err := oram.Access(true, 7, payload)
	if err != nil {
		t.Fatalf("PathORAM Write: %v", err)
	}
	got1, traceR1, err := oram.Access(false, 7, nil)
	if err != nil {
		t.Fatalf("PathORAM Read 1: %v", err)
	}
	if !bytes.Equal(got1, payload) {
		t.Fatalf("PathORAM Read 1 mismatch: got %q, want %q", got1, payload)
	}
	if traceR1.AccessedLeaf != traceW.NewLeaf {
		t.Fatalf("expected Read 1 to traverse NewLeaf from Write (%d), got %d", traceW.NewLeaf, traceR1.AccessedLeaf)
	}
	got2, traceR2, err := oram.Access(false, 7, nil)
	if err != nil {
		t.Fatalf("PathORAM Read 2: %v", err)
	}
	if !bytes.Equal(got2, payload) || traceR2.AccessedLeaf != traceR1.NewLeaf {
		t.Fatalf("PathORAM Read 2 mismatch")
	}

	// 2. Two-Server Information-Theoretic XOR PIR
	db := [][]byte{
		[]byte("block-0-alpha-00"),
		[]byte("block-1-bravo-11"),
		[]byte("block-2-charlie2"),
		[]byte("block-3-delta-33"),
	}
	q0, q1, err := GenerateTwoServerPIRQueries(len(db), 2)
	if err != nil {
		t.Fatalf("GenerateTwoServerPIRQueries: %v", err)
	}
	r0 := AnswerPIRQuery(db, q0)
	r1 := AnswerPIRQuery(db, q1)
	recovered := ReconstructPIRBlock(r0, r1)
	if !bytes.Equal(recovered, db[2]) {
		t.Fatalf("PIR reconstruction mismatch: got %q, want %q", recovered, db[2])
	}

	// 3. Curtmola Searchable Symmetric Encryption (SSE)
	masterKey := []byte("0123456789abcdef0123456789abcdef")
	sse := NewSSEIndex()
	tdClearance := DeriveSSETrapdoor(masterKey, "clearance:top-secret")
	sse.AddEncryptedPosting(tdClearance, "doc-101")
	sse.AddEncryptedPosting(tdClearance, "doc-205")

	docs := sse.SearchTrapdoor(tdClearance)
	if len(docs) != 2 || docs[0] != "doc-101" || docs[1] != "doc-205" {
		t.Fatalf("unexpected SSE search results: %v", docs)
	}
}
