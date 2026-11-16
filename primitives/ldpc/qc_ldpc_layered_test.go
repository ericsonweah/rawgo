package ldpc

import (
	"bytes"
	"errors"
	"math"
	"math/rand"
	"testing"
)

func TestQCLDPCStandardPresetsSystematicEncodingAndGirth(t *testing.T) {
	cases := []struct {
		rate  string
		wantK int
		wantM int
	}{
		{rate: "1/2", wantK: 324, wantM: 324},
		{rate: "2/3", wantK: 432, wantM: 216},
		{rate: "3/4", wantK: 486, wantM: 162},
	}

	rng := rand.New(rand.NewSource(20261116))
	for _, tc := range cases {
		codec, err := NewStandardQCLDPCCodec(tc.rate, 27)
		if err != nil {
			t.Fatalf("NewStandardQCLDPCCodec(%q, 27) failed: %v", tc.rate, err)
		}
		if codec.CodeLengthN() != 648 || codec.DimensionK() != tc.wantK || codec.NumChecksM() != tc.wantM {
			t.Fatalf("rate %s: unexpected (N,K,M)=(%d,%d,%d)", tc.rate, codec.CodeLengthN(), codec.DimensionK(), codec.NumChecksM())
		}
		if !codec.IsSystematicLeading() {
			t.Fatalf("rate %s: expected leading systematic columns 0..%d", tc.rate, tc.wantK-1)
		}

		h := codec.ParityCheckMatrix()
		girth := ComputeTannerGirth(h)
		if girth < 6 {
			t.Fatalf("rate %s: expected cycle-4-free QC-LDPC Tanner girth >= 6, got %d", tc.rate, girth)
		}

		msg := make([]uint8, codec.DimensionK())
		for i := range msg {
			msg[i] = uint8(rng.Intn(2))
		}
		cw, err := codec.Encode(msg)
		if err != nil {
			t.Fatalf("rate %s: Encode failed: %v", tc.rate, err)
		}
		if !bytes.Equal(cw[:codec.DimensionK()], msg) {
			t.Fatalf("rate %s: systematic prefix mismatch", tc.rate)
		}
		if syn := codec.CheckSyndrome(cw); syn != 0 {
			t.Fatalf("rate %s: expected zero syndrome on encoded codeword, got %d", tc.rate, syn)
		}
	}
}

func TestQCLDPCLayeredConvergenceSpeedupAndAWGNCodingGain(t *testing.T) {
	codec, err := NewStandardQCLDPCCodec("1/2", 27) // (648, 324) IEEE 802.11n QC-LDPC
	if err != nil {
		t.Fatalf("NewStandardQCLDPCCodec failed: %v", err)
	}

	// Eb/N0 = 2.9 dB at rate R = 0.5 => Es/N0 = R * 10^(EbN0/10), sigma = 1 / sqrt(2 * Es/N0)
	ebn0dB := 2.9
	esn0 := codec.Rate() * math.Pow(10.0, ebn0dB/10.0)
	sigma := 1.0 / math.Sqrt(2.0*esn0)
	llrScale := 2.0 / (sigma * sigma)

	rng := rand.New(rand.NewSource(424242))
	const numFrames = 80

	totalUncodedBitErrors := 0
	totalLayeredMSBitErrors := 0
	totalLayeredSPBitErrors := 0
	totalLayeredIters := 0
	totalFloodingIters := 0
	bothConvergedFrames := 0

	llr := make([]float64, codec.CodeLengthN())
	msg := make([]uint8, codec.DimensionK())

	for f := 0; f < numFrames; f++ {
		for i := range msg {
			msg[i] = uint8(rng.Intn(2))
		}
		cw, err := codec.Encode(msg)
		if err != nil {
			t.Fatalf("Encode failed: %v", err)
		}

		frameUncodedErrs := 0
		for j, bit := range cw {
			bpsk := 1.0
			if bit == 1 {
				bpsk = -1.0
			}
			y := bpsk + sigma*rng.NormFloat64()
			if (y < 0 && bit == 0) || (y >= 0 && bit == 1) {
				frameUncodedErrs++
			}
			llr[j] = llrScale * y
		}
		totalUncodedBitErrors += frameUncodedErrs

		resLayeredMS, err := codec.DecodeLayeredMinSum(llr, 0.75, 30)
		if err != nil {
			t.Fatalf("DecodeLayeredMinSum failed: %v", err)
		}
		for j := range cw {
			if resLayeredMS.Codeword[j] != cw[j] {
				totalLayeredMSBitErrors++
			}
		}

		resLayeredSP, err := codec.DecodeSumProduct(llr, 30)
		if err != nil {
			t.Fatalf("DecodeSumProduct failed: %v", err)
		}
		for j := range cw {
			if resLayeredSP.Codeword[j] != cw[j] {
				totalLayeredSPBitErrors++
			}
		}

		resFloodingMS, err := codec.DecodeFloodingMinSum(llr, 0.75, 60)
		if err != nil {
			t.Fatalf("DecodeFloodingMinSum failed: %v", err)
		}

		if resLayeredMS.Converged && resFloodingMS.Converged && frameUncodedErrs > 0 {
			bothConvergedFrames++
			totalLayeredIters += resLayeredMS.Iterations
			totalFloodingIters += resFloodingMS.Iterations
		}
	}

	if totalUncodedBitErrors < 2500 {
		t.Fatalf("expected substantial uncoded BPSK channel bit errors (>2500 across %d frames), got %d", numFrames, totalUncodedBitErrors)
	}
	if totalLayeredMSBitErrors > totalUncodedBitErrors/50 {
		t.Fatalf("expected dramatic coding gain for Layered Min-Sum: uncoded=%d vs coded=%d", totalUncodedBitErrors, totalLayeredMSBitErrors)
	}
	if totalLayeredSPBitErrors > totalUncodedBitErrors/50 {
		t.Fatalf("expected dramatic coding gain for Layered Sum-Product: uncoded=%d vs coded=%d", totalUncodedBitErrors, totalLayeredSPBitErrors)
	}
	if bothConvergedFrames < 50 {
		t.Fatalf("expected >= 50 noisy converged frames, got %d", bothConvergedFrames)
	}

	speedup := float64(totalFloodingIters) / float64(totalLayeredIters)
	t.Logf("QC-LDPC (648,324) @ Eb/N0=%.1f dB: uncodedErrors=%d, layeredMSErrors=%d, layeredSPErrors=%d, avgLayeredIters=%.2f, avgFloodingIters=%.2f (%.2fx faster)",
		ebn0dB, totalUncodedBitErrors, totalLayeredMSBitErrors, totalLayeredSPBitErrors,
		float64(totalLayeredIters)/float64(bothConvergedFrames),
		float64(totalFloodingIters)/float64(bothConvergedFrames),
		speedup)

	if speedup < 1.65 {
		t.Fatalf("expected TDMP / Layered Min-Sum to converge ~2x faster (>= 1.65x) than flooding, got %.2fx (layered=%d, flooding=%d)",
			speedup, totalLayeredIters, totalFloodingIters)
	}
}

func TestQCLDPCCustomProtographAndValidationErrors(t *testing.T) {
	if _, err := NewQCLDPCCodec(nil, 8); !errors.Is(err, ErrInvalidProtograph) {
		t.Fatalf("expected ErrInvalidProtograph for empty shifts, got %v", err)
	}
	if _, err := NewQCLDPCCodec([][]int{{0, 1}, {1, 0}}, 4); !errors.Is(err, ErrInvalidProtograph) {
		t.Fatalf("expected ErrInvalidProtograph when nb <= mb, got %v", err)
	}
	if _, err := NewStandardQCLDPCCodec("5/6", 27); !errors.Is(err, ErrUnsupportedQCRate) {
		t.Fatalf("expected ErrUnsupportedQCRate, got %v", err)
	}

	customBase := [][]int{
		{0, 1, 2, 0, 0, -1},
		{2, 0, 1, -1, 0, 0},
		{1, 3, 0, 1, -1, 0},
	}
	codec, err := NewQCLDPCCodec(customBase, 8)
	if err != nil {
		t.Fatalf("NewQCLDPCCodec custom failed: %v", err)
	}
	intsMsg := make([]int, codec.DimensionK())
	for i := range intsMsg {
		intsMsg[i] = i & 1
	}
	cwInts, err := codec.EncodeInts(intsMsg)
	if err != nil {
		t.Fatalf("EncodeInts failed: %v", err)
	}
	if len(cwInts) != 48 {
		t.Fatalf("expected length 48, got %d", len(cwInts))
	}
	if _, err := codec.DecodeLayeredMinSum([]float64{1.0}, 0.75, 10); !errors.Is(err, ErrInvalidChannelInput) {
		t.Fatalf("expected ErrInvalidChannelInput on wrong LLR length, got %v", err)
	}
}

func BenchmarkQCLDPCEncode648(b *testing.B) {
	codec, err := NewStandardQCLDPCCodec("1/2", 27)
	if err != nil {
		b.Fatal(err)
	}
	msg := make([]uint8, codec.DimensionK())
	for i := range msg {
		msg[i] = uint8(i & 1)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = codec.Encode(msg)
	}
}

func BenchmarkQCLDPCDecodeLayeredMinSum648(b *testing.B) {
	codec, err := NewStandardQCLDPCCodec("1/2", 27)
	if err != nil {
		b.Fatal(err)
	}
	msg := make([]uint8, codec.DimensionK())
	for i := range msg {
		msg[i] = uint8((i * 7) & 1)
	}
	cw, _ := codec.Encode(msg)
	rng := rand.New(rand.NewSource(99))
	sigma := 0.72
	scale := 2.0 / (sigma * sigma)
	llr := make([]float64, codec.CodeLengthN())
	for j, bit := range cw {
		bpsk := 1.0
		if bit == 1 {
			bpsk = -1.0
		}
		llr[j] = scale * (bpsk + sigma*rng.NormFloat64())
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = codec.DecodeLayeredMinSum(llr, 0.75, 20)
	}
}

func BenchmarkQCLDPCDecodeSumProduct648(b *testing.B) {
	codec, err := NewStandardQCLDPCCodec("1/2", 27)
	if err != nil {
		b.Fatal(err)
	}
	msg := make([]uint8, codec.DimensionK())
	for i := range msg {
		msg[i] = uint8((i * 7) & 1)
	}
	cw, _ := codec.Encode(msg)
	rng := rand.New(rand.NewSource(99))
	sigma := 0.72
	scale := 2.0 / (sigma * sigma)
	llr := make([]float64, codec.CodeLengthN())
	for j, bit := range cw {
		bpsk := 1.0
		if bit == 1 {
			bpsk = -1.0
		}
		llr[j] = scale * (bpsk + sigma*rng.NormFloat64())
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = codec.DecodeSumProduct(llr, 20)
	}
}
