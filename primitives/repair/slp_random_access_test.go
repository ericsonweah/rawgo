package repair

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func buildLargeFibonacciBytes(order int) []byte {
	prev := []byte("B")
	cur := []byte("A")
	for k := 2; k <= order; k++ {
		nxt := make([]byte, len(cur)+len(prev))
		copy(nxt, cur)
		copy(nxt[len(cur):], prev)
		prev, cur = cur, nxt
	}
	return cur
}

func buildThueMorseBytes(steps int) []byte {
	cur := []byte("0")
	for k := 0; k < steps; k++ {
		nxt := make([]byte, len(cur)*2)
		for i, b := range cur {
			if b == '0' {
				nxt[2*i] = '0'
				nxt[2*i+1] = '1'
			} else {
				nxt[2*i] = '1'
				nxt[2*i+1] = '0'
			}
		}
		cur = nxt
	}
	return cur
}

func buildRepetitiveJSONSQLLogs(entries int) []byte {
	var sb strings.Builder
	for i := 0; i < entries; i++ {
		tenant := fmt.Sprintf("tenant-%02d", i%6)
		status := "COMMITTED"
		if i%11 == 0 {
			status = "ROLLED_BACK"
		}
		sb.WriteString(`{"ts":"2026-11-16T10:00:00Z","svc":"ledger-posting","tenant":"`)
		sb.WriteString(tenant)
		sb.WriteString(`","sql":"INSERT INTO journal_postings(account_id,currency,debit_minor,credit_minor,status) VALUES ('acct:cash:usd','USD',125000,0,'`)
		sb.WriteString(status)
		sb.WriteString(`');"}` + "\n")
	}
	return []byte(sb.String())
}

func TestSLPIndexFibonacciAndThueMorseRandomAccess(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	fib := buildLargeFibonacciBytes(22) // |F_22| = 28,657 bytes
	tm := buildThueMorseBytes(14)       // 16,384 bytes
	corpus := append(append(append([]byte(nil), fib...), '|'), tm...)

	idx, err := BuildSLPIndex(corpus)
	if err != nil {
		t.Fatalf("BuildSLPIndex failed: %v", err)
	}
	if err := idx.VerifyDAG(); err != nil {
		t.Fatalf("VerifyDAG failed: %v", err)
	}

	stats := idx.CompressionStats()
	if stats.OriginalBytes != len(corpus) {
		t.Fatalf("OriginalBytes = %d, want %d", stats.OriginalBytes, len(corpus))
	}
	if stats.CompressionRatio < 50.0 {
		t.Fatalf("expected >50x compression on F_22 + Thue-Morse (%d bytes), got %.2fx (serialized=%d, rules=%d, height=%d)",
			stats.OriginalBytes, stats.CompressionRatio, stats.SerializedBytes, stats.RuleCount, stats.GrammarHeight)
	}

	if got := idx.Decompress(); !bytes.Equal(got, corpus) {
		t.Fatalf("Decompress mismatch: len(got)=%d len(want)=%d", len(got), len(corpus))
	}

	// Exhaustively check ByteAt across strided offsets and boundaries.
	for off := 0; off < len(corpus); off += 37 {
		b, errB := idx.ByteAt(off)
		if errB != nil || b != corpus[off] {
			t.Fatalf("ByteAt(%d) = (%q, %v), want %q", off, b, errB, corpus[off])
		}
	}
	for _, off := range []int{0, 1, len(fib) - 1, len(fib), len(fib) + 1, len(corpus) - 1} {
		b, errB := idx.ByteAt(off)
		if errB != nil || b != corpus[off] {
			t.Fatalf("boundary ByteAt(%d) = (%q, %v), want %q", off, b, errB, corpus[off])
		}
	}

	// Verify O(h + length) substring extraction across varied offsets and lengths without full decompression.
	for _, tc := range []struct{ off, ln int }{
		{0, 0},
		{0, 1},
		{0, 129},
		{len(fib) - 40, 85}, // straddles '|' separator between Fibonacci and Thue-Morse
		{12345, 512},
		{len(corpus) - 257, 257},
		{len(corpus), 0},
	} {
		got, errS := idx.ExtractSubstring(tc.off, tc.ln)
		if errS != nil {
			t.Fatalf("ExtractSubstring(%d, %d) failed: %v", tc.off, tc.ln, errS)
		}
		want := corpus[tc.off : tc.off+tc.ln]
		if !bytes.Equal(got, want) {
			t.Fatalf("ExtractSubstring(%d, %d) mismatch", tc.off, tc.ln)
		}
	}

	// Deterministic MarshalBinary + UnmarshalSLPIndex round-trip.
	wire1, err := idx.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary failed: %v", err)
	}
	wire2, err := idx.MarshalBinary()
	if err != nil {
		t.Fatalf("second MarshalBinary failed: %v", err)
	}
	if !bytes.Equal(wire1, wire2) {
		t.Fatalf("MarshalBinary must be 100%% deterministic")
	}
	if len(wire1) != stats.SerializedBytes {
		t.Fatalf("SerializedBytes = %d, MarshalBinary len = %d", stats.SerializedBytes, len(wire1))
	}

	restored, err := UnmarshalSLPIndex(wire1)
	if err != nil {
		t.Fatalf("UnmarshalSLPIndex failed: %v", err)
	}
	if restored.CompressionStats() != stats {
		t.Fatalf("restored stats %+v != original stats %+v", restored.CompressionStats(), stats)
	}
	sub, err := restored.ExtractSubstring(len(fib)-25, 64)
	if err != nil || !bytes.Equal(sub, corpus[len(fib)-25:len(fib)+39]) {
		t.Fatalf("restored ExtractSubstring mismatch: err=%v", err)
	}
}

func TestSLPIndexRepetitiveJSONSQLLogsAndBinaryAlphabet(t *testing.T) {
	logs := buildRepetitiveJSONSQLLogs(240)
	idx, err := BuildSLPIndex(logs)
	if err != nil {
		t.Fatalf("BuildSLPIndex(logs) failed: %v", err)
	}
	stats := idx.CompressionStats()
	if stats.CompressionRatio < 10.0 {
		t.Fatalf("expected >= 10x compression on repetitive JSON/SQL logs, got %.2fx", stats.CompressionRatio)
	}
	if !bytes.Equal(idx.Decompress(), logs) {
		t.Fatalf("Decompress(logs) mismatch")
	}
	for off := 0; off+96 <= len(logs); off += 777 {
		got, err := idx.ExtractSubstring(off, 96)
		if err != nil || !bytes.Equal(got, logs[off:off+96]) {
			t.Fatalf("ExtractSubstring(%d, 96) mismatch: err=%v", off, err)
		}
	}

	// Full 256-byte binary alphabet + homogeneous runs exercising overlapping (A, A) digram handling.
	raw := make([]byte, 0, 4096)
	for rep := 0; rep < 6; rep++ {
		for b := 0; b < 256; b++ {
			raw = append(raw, byte(b))
		}
		raw = append(raw, bytes.Repeat([]byte{0xFF}, 97)...)
		raw = append(raw, bytes.Repeat([]byte{0x00}, 65)...)
		raw = append(raw, []byte("AAABAAACAAADAAA")...) // single triplets have rawCount=2 but non-overlapping=1
	}
	binIdx, err := BuildSLPIndex(raw)
	if err != nil {
		t.Fatalf("BuildSLPIndex(binary) failed: %v", err)
	}
	if !bytes.Equal(binIdx.Decompress(), raw) {
		t.Fatalf("binary 256-symbol + homogeneous-run round-trip mismatch")
	}
	wire, err := binIdx.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary(binary) failed: %v", err)
	}
	binRestored, err := UnmarshalSLPIndex(wire)
	if err != nil || !bytes.Equal(binRestored.Decompress(), raw) {
		t.Fatalf("UnmarshalSLPIndex(binary) failed: %v", err)
	}
}

func TestSLPIndexEdgeCasesCycleDetectionAndCRCCorruption(t *testing.T) {
	// Empty, 1-byte, 2-byte, 3-byte inputs.
	for _, sample := range [][]byte{{}, {0x42}, []byte("xy"), []byte("AAA")} {
		idx, err := BuildSLPIndex(sample)
		if err != nil {
			t.Fatalf("BuildSLPIndex(%q) failed: %v", sample, err)
		}
		if !bytes.Equal(idx.Decompress(), sample) {
			t.Fatalf("Decompress(%q) mismatch", sample)
		}
		wire, err := idx.MarshalBinary()
		if err != nil {
			t.Fatalf("MarshalBinary(%q) failed: %v", sample, err)
		}
		dec, err := UnmarshalSLPIndex(wire)
		if err != nil || !bytes.Equal(dec.Decompress(), sample) {
			t.Fatalf("UnmarshalSLPIndex(%q) failed: %v", sample, err)
		}
	}

	idx, err := BuildSLPIndex([]byte("ABABABABABAB"))
	if err != nil {
		t.Fatalf("BuildSLPIndex failed: %v", err)
	}
	if _, err := idx.ByteAt(-1); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for ByteAt(-1), got %v", err)
	}
	if _, err := idx.ByteAt(12); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for ByteAt(12), got %v", err)
	}
	if _, err := idx.ExtractSubstring(8, 5); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for ExtractSubstring(8, 5), got %v", err)
	}

	// Mutual 2-cycle: 256 -> (257, 'A'), 257 -> (256, 'B')
	_, err = NewSLPIndexFromRules([]SLPRule{
		{Left: 257, Right: 'A'},
		{Left: 256, Right: 'B'},
	}, []uint32{256})
	if !errors.Is(err, ErrCyclicGrammar) {
		t.Fatalf("expected ErrCyclicGrammar on mutual cycle, got %v", err)
	}

	// Self-loop: 256 -> (256, 'A')
	_, err = NewSLPIndexFromRules([]SLPRule{
		{Left: 256, Right: 'A'},
	}, []uint32{256})
	if !errors.Is(err, ErrCyclicGrammar) {
		t.Fatalf("expected ErrCyclicGrammar on self-loop, got %v", err)
	}

	// Out-of-range symbol reference.
	_, err = NewSLPIndexFromRules([]SLPRule{
		{Left: 'A', Right: 999},
	}, []uint32{256})
	if !errors.Is(err, ErrInvalidSLPSymbol) {
		t.Fatalf("expected ErrInvalidSLPSymbol, got %v", err)
	}

	// CRC32 bit-flip detection.
	wire, err := idx.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary failed: %v", err)
	}
	corrupted := append([]byte(nil), wire...)
	corrupted[len(corrupted)/2] ^= 0x04
	if _, err := UnmarshalSLPIndex(corrupted); !errors.Is(err, ErrCorruptSLPBinary) {
		t.Fatalf("expected ErrCorruptSLPBinary on bit-flipped payload, got %v", err)
	}
	if _, err := UnmarshalSLPIndex(wire[:5]); !errors.Is(err, ErrCorruptSLPBinary) {
		t.Fatalf("expected ErrCorruptSLPBinary on truncated payload, got %v", err)
	}
}

func BenchmarkBuildSLPIndex_Fibonacci46K(b *testing.B) {
	fib := buildLargeFibonacciBytes(23) // 46,368 bytes
	b.SetBytes(int64(len(fib)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx, err := BuildSLPIndex(fib)
		if err != nil || idx.CompressionStats().OriginalBytes != len(fib) {
			b.Fatalf("BuildSLPIndex failed: %v", err)
		}
	}
}

func BenchmarkBuildSLPIndex_RepetitiveJSONLogs(b *testing.B) {
	logs := buildRepetitiveJSONSQLLogs(200)
	b.SetBytes(int64(len(logs)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx, err := BuildSLPIndex(logs)
		if err != nil || idx.CompressionStats().OriginalBytes != len(logs) {
			b.Fatalf("BuildSLPIndex failed: %v", err)
		}
	}
}

func BenchmarkSLPIndex_ByteAt(b *testing.B) {
	fib := buildLargeFibonacciBytes(23)
	idx, err := BuildSLPIndex(fib)
	if err != nil {
		b.Fatal(err)
	}
	n := len(fib)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := idx.ByteAt((i * 7919) % n)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSLPIndex_ExtractSubstring64B(b *testing.B) {
	logs := buildRepetitiveJSONSQLLogs(250)
	idx, err := BuildSLPIndex(logs)
	if err != nil {
		b.Fatal(err)
	}
	limit := len(logs) - 64
	b.SetBytes(64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sub, err := idx.ExtractSubstring((i*1031)%limit, 64)
		if err != nil || len(sub) != 64 {
			b.Fatal(err)
		}
	}
}
