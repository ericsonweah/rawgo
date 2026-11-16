package fountain

import (
	"bytes"
	"testing"
)

func TestFountainVersionV020AndGF256FieldAxioms(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version = %q, got %q", "v0.2.0", Version)
	}

	initGF256Tables()
	// Verify every non-zero element in GF(256) modulo x^8 + x^4 + x^3 + x + 1 has an exact multiplicative inverse
	seenExp := make(map[uint8]bool, 255)
	for i := 0; i < 255; i++ {
		e := gf256Exp[i]
		if e == 0 {
			t.Fatalf("gf256Exp[%d] = 0", i)
		}
		seenExp[e] = true
	}
	if len(seenExp) != 255 {
		t.Fatalf("generator 0x03 did not span all 255 non-zero elements of GF(256): got %d", len(seenExp))
	}
	for a := 1; a <= 255; a++ {
		ua := uint8(a)
		inv := gf256Inv(ua)
		if prod := gf256Mul(ua, inv); prod != 1 {
			t.Fatalf("GF(256) inverse failed for 0x%02x: inv=0x%02x, prod=0x%02x", ua, inv, prod)
		}
	}
}

func TestSystematicRaptorGF256PreCodeAndAnyKPlus2SubsetRecovery(t *testing.T) {
	payload := make([]byte, 1500) // Non-multiple of 64 -> K = 24 source symbols (last block padded)
	for i := range payload {
		payload[i] = byte((i*131 + 17) & 0xFF)
	}

	cfg := RaptorConfig{
		SymbolSize: 64,
		Seed:       20261115,
	}
	codec, err := NewSystematicRaptorCodec(payload, cfg)
	if err != nil {
		t.Fatalf("NewSystematicRaptorCodec failed: %v", err)
	}
	if codec.K != 24 {
		t.Fatalf("expected K=24, got %d", codec.K)
	}

	// 1. Verify algebraic pre-code & systematic identity A * C == [0_S; 0_H; D]
	if !codec.VerifyPreCodeConstraints() {
		t.Fatal("VerifyPreCodeConstraints() failed: A * C != [0; D]")
	}

	// Generate K=24 systematic source symbols + 36 rateless repair symbols (60 total packets, > 60% loss tolerance!)
	pool := codec.EncodeSourceAndRepair(36)
	if len(pool) != 60 {
		t.Fatalf("expected 60 packets, got %d", len(pool))
	}

	// Verify systematic packets 0..K-1 carry exact unencoded source slices
	for i := 0; i < codec.K; i++ {
		if !pool[i].IsSystematic || int(pool[i].ESI) != i {
			t.Fatalf("packet %d expected systematic ESI=%d, got %+v", i, i, pool[i])
		}
		start := i * codec.SymbolSize
		end := min(start+codec.SymbolSize, len(payload))
		if !bytes.Equal(pool[i].Payload[:end-start], payload[start:end]) {
			t.Fatalf("systematic packet %d payload does not match raw source slice", i)
		}
	}
	for i := codec.K; i < len(pool); i++ {
		if pool[i].IsSystematic {
			t.Fatalf("repair packet %d unexpectedly marked systematic", i)
		}
	}

	// 2. Zero-loss systematic fast path (exact K systematic packets)
	recFast, statsFast, err := DecodeFromPacketsWithStats(pool[:codec.K], cfg)
	if err != nil || !bytes.Equal(recFast, payload) {
		t.Fatalf("zero-loss systematic decode failed: err=%v", err)
	}
	if statsFast.SystematicDirectCount != codec.K || statsFast.GF256GaussElimOps != 0 {
		t.Fatalf("expected zero-loss bypass with 0 Gauss ops, got %+v", statsFast)
	}

	// 3. Complete 100% burst erasure of ALL K systematic packets (receive ONLY K+2 repair packets!)
	onlyRepair := pool[codec.K : codec.K+codec.K+2]
	recBurst, statsBurst, err := codec.DecodeWithStats(onlyRepair)
	if err != nil {
		t.Fatalf("100%% systematic burst erasure (K+2 repair packets) failed: %v", err)
	}
	if !bytes.Equal(recBurst, payload) {
		t.Fatal("payload mismatch after 100%% systematic burst erasure recovery")
	}
	if statsBurst.PeeledSymbols == 0 {
		t.Fatalf("expected sparse LT peeling progress before compact GF(256) core, got %+v", statsBurst)
	}

	// 4. Head/Middle/Tail 50%+ burst loss + 200 deterministic Fisher-Yates random subsets of EXACTLY K+2 packets!
	needed := codec.K + 2
	rng := newSplitMix64(0xCAFEBABE12345678)
	indices := make([]int, len(pool))
	for i := range indices {
		indices[i] = i
	}

	for trial := 0; trial < 200; trial++ {
		// Deterministic Fisher-Yates shuffle over all 60 source+repair packets (60% packet drop -> 26 survive = K+2!)
		for i := len(indices) - 1; i > 0; i-- {
			j := int(rng.nextUint64() % uint64(i+1))
			indices[i], indices[j] = indices[j], indices[i]
		}
		subset := make([]RaptorPacket, needed)
		for i := 0; i < needed; i++ {
			subset[i] = pool[indices[i]]
		}

		recovered, err := DecodeFromPackets(subset, cfg)
		if err != nil {
			t.Fatalf("trial %d failed to decode from K+2=%d packets: %v", trial, needed, err)
		}
		if !bytes.Equal(recovered, payload) {
			t.Fatalf("trial %d decoded payload mismatch", trial)
		}
	}

	// 5. Edge case K = 1 single-block payload
	tiny := []byte("RawGo-Tiny-GF256-Payload")
	tinyCodec, err := NewSystematicRaptorCodec(tiny, RaptorConfig{SymbolSize: 64})
	if err != nil {
		t.Fatalf("NewSystematicRaptorCodec(K=1) failed: %v", err)
	}
	r1 := tinyCodec.EncodeSymbol(5)
	r2 := tinyCodec.EncodeSymbol(9)
	r3 := tinyCodec.EncodeSymbol(14)
	tinyOut, err := tinyCodec.DecodeFromPackets([]RaptorPacket{r1, r2, r3})
	if err != nil || !bytes.Equal(tinyOut, tiny) {
		t.Fatalf("K=1 repair-only decode failed: err=%v out=%q", err, tinyOut)
	}
}

func BenchmarkSystematicRaptorCodecEncodeAndDecode50PctLoss(b *testing.B) {
	payload := bytes.Repeat([]byte("RawGo-Systematic-Raptor-GF256-Inactivation-Benchmark-2026!!"), 32) // 1888 bytes, K=30
	cfg := RaptorConfig{SymbolSize: 64, Seed: 99}
	codec, err := NewSystematicRaptorCodec(payload, cfg)
	if err != nil {
		b.Fatalf("NewSystematicRaptorCodec: %v", err)
	}
	all := codec.EncodeSourceAndRepair(codec.K + 4)
	// Drop 50% of systematic packets and supply K+2 total packets
	subset := make([]RaptorPacket, 0, codec.K+2)
	for i := 0; i < len(all) && len(subset) < codec.K+2; i++ {
		if i < codec.K && i%2 == 0 {
			continue // 50% loss on systematic packets
		}
		subset = append(subset, all[i])
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := DecodeFromPackets(subset, cfg)
		if err != nil || len(out) != len(payload) {
			b.Fatalf("DecodeFromPackets benchmark failed: %v", err)
		}
	}
}
