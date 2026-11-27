package polar

import (
	"bytes"
	"errors"
	"math"
	"math/rand"
	"testing"
)

func TestCASCLPolarBlocklengthsCRCsConstructionsAndSystematicEncoding(t *testing.T) {
	cases := []struct {
		n            int
		k            int
		crcBits      int
		construction PolarConstruction
		systematic   bool
	}{
		{n: 64, k: 32, crcBits: CRC8, construction: ConstructionGA, systematic: true},
		{n: 128, k: 64, crcBits: CRC16, construction: ConstructionGA, systematic: true},
		{n: 256, k: 128, crcBits: CRC24, construction: ConstructionGA, systematic: true},
		{n: 512, k: 256, crcBits: CRC16, construction: ConstructionBhattacharyya, systematic: true},
		{n: 1024, k: 512, crcBits: CRC24, construction: ConstructionGA, systematic: false},
	}

	rng := rand.New(rand.NewSource(20261116))
	for _, tc := range cases {
		codec, err := NewCASCLPolarCodec(CASCLPolarConfig{
			N:               tc.n,
			K:               tc.k,
			CRCBits:         tc.crcBits,
			Construction:    tc.construction,
			DesignSNRdB:     2.5,
			DesignErasureZ0: 0.32,
			Systematic:      tc.systematic,
		})
		if err != nil {
			t.Fatalf("NewCASCLPolarCodec(%+v) failed: %v", tc, err)
		}

		msg := make([]uint8, tc.k)
		for i := range msg {
			msg[i] = uint8(rng.Intn(2))
		}
		cw, err := codec.Encode(msg)
		if err != nil {
			t.Fatalf("Encode(%+v) failed: %v", tc, err)
		}
		if len(cw) != tc.n {
			t.Fatalf("expected codeword len %d, got %d", tc.n, len(cw))
		}

		// Verify (cw * G_N)[frozen] == 0 for every valid Polar codeword!
		uBack := PolarTransform(cw)
		frozen := codec.FrozenBits()
		for i, isF := range frozen {
			if isF && uBack[i] != 0 {
				t.Fatalf("N=%d: frozen bit %d violated: uBack=%d", tc.n, i, uBack[i])
			}
		}

		// Verify systematic property: cw at activeIndices[:K] equals msg!
		if tc.systematic {
			active := codec.InfoIndices()
			for idx := 0; idx < tc.k; idx++ {
				if cw[active[idx]] != msg[idx] {
					t.Fatalf("N=%d: systematic bit mismatch at active[%d]=%d", tc.n, idx, active[idx])
				}
			}
		}

		// Clean channel round-trip across L in {1, 2, 4, 8, 16, 32}
		llr := make([]float64, tc.n)
		for j, b := range cw {
			if b == 0 {
				llr[j] = 5.0
			} else {
				llr[j] = -5.0
			}
		}
		listSizes := []int{1, 2, 4, 8, 16, 32}
		if tc.n == 1024 {
			listSizes = []int{1, 8}
		}
		for _, L := range listSizes {
			res, err := codec.DecodeCASCL(llr, L)
			if err != nil {
				t.Fatalf("N=%d L=%d DecodeCASCL failed: %v", tc.n, L, err)
			}
			if !res.CRCPassed || !bytes.Equal(res.MessageBits, msg) || !bytes.Equal(res.Codeword, cw) {
				t.Fatalf("N=%d L=%d failed round-trip recovery", tc.n, L)
			}
			exactNLL := exactChannelMetric(res.Codeword, llr)
			if math.Abs(res.PathMetric-exactNLL) > 1e-9 {
				t.Fatalf("N=%d L=%d path metric %g != exact NLL %g", tc.n, L, res.PathMetric, exactNLL)
			}
			if L >= 2 && res.LazyClonesSaved == 0 {
				t.Fatalf("N=%d L=%d expected LazyClonesSaved > 0", tc.n, L)
			}
		}
	}
}

func TestCASCLPolarFERL8StrictlyBeatsSCL1OnSeededAWGN(t *testing.T) {
	// (N=256, K=128, CRC-8) systematic Polar code designed via Gaussian Approximation
	// at operating Es/N0 = -0.9 dB (Eb/N0 = 2.1 dB at rate 1/2).
	codecCA, err := NewCASCLPolarCodec(CASCLPolarConfig{
		N:              256,
		K:              128,
		CRCBits:        CRC8,
		Construction:   ConstructionGA,
		DesignSNRdB:    -0.9,
		DesignSNRdBSet: true,
		Systematic:     true,
	})
	if err != nil {
		t.Fatalf("NewCASCLPolarCodec CA failed: %v", err)
	}

	// Baseline pure SC (L=1, no CRC) at exact same information rate (N=256, K=128)
	codecSC, err := NewCASCLPolarCodec(CASCLPolarConfig{
		N:              256,
		K:              128,
		CRCBits:        CRCNone,
		Construction:   ConstructionGA,
		DesignSNRdB:    -0.9,
		DesignSNRdBSet: true,
		Systematic:     true,
	})
	if err != nil {
		t.Fatalf("NewCASCLPolarCodec SC failed: %v", err)
	}

	ebn0dB := 2.0
	esn0 := codecCA.Rate() * math.Pow(10.0, ebn0dB/10.0)
	sigma := 1.0 / math.Sqrt(2.0*esn0)
	llrScale := 2.0 / (sigma * sigma)

	rng := rand.New(rand.NewSource(13372026))
	const numFrames = 300

	scFrameErrorsL1OnCA := 0
	scFrameErrorsPure := 0
	casclFrameErrorsL8 := 0

	msg := make([]uint8, codecCA.K())
	noise := make([]float64, codecCA.N())
	llrCA := make([]float64, codecCA.N())
	llrSC := make([]float64, codecSC.N())

	for f := 0; f < numFrames; f++ {
		for i := range msg {
			msg[i] = uint8(rng.Intn(2))
		}
		for j := range noise {
			noise[j] = sigma * rng.NormFloat64()
		}

		cwCA, _ := codecCA.Encode(msg)
		cwSC, _ := codecSC.Encode(msg)
		for j := range cwCA {
			bpskCA := 1.0
			if cwCA[j] == 1 {
				bpskCA = -1.0
			}
			llrCA[j] = llrScale * (bpskCA + noise[j])

			bpskSC := 1.0
			if cwSC[j] == 1 {
				bpskSC = -1.0
			}
			llrSC[j] = llrScale * (bpskSC + noise[j])
		}

		resL1OnCA, err := codecCA.DecodeCASCL(llrCA, 1)
		if err != nil {
			t.Fatalf("DecodeCASCL L=1 failed: %v", err)
		}
		if !bytes.Equal(resL1OnCA.MessageBits, msg) {
			scFrameErrorsL1OnCA++
		}

		resPureSC, err := codecSC.DecodeCASCL(llrSC, 1)
		if err != nil {
			t.Fatalf("DecodeCASCL pure SC L=1 failed: %v", err)
		}
		if !bytes.Equal(resPureSC.MessageBits, msg) {
			scFrameErrorsPure++
		}

		resL8, err := codecCA.DecodeCASCL(llrCA, 8)
		if err != nil {
			t.Fatalf("DecodeCASCL L=8 failed: %v", err)
		}
		if !bytes.Equal(resL8.MessageBits, msg) {
			casclFrameErrorsL8++
		}
	}

	ferL1CA := float64(scFrameErrorsL1OnCA) / float64(numFrames)
	ferPureSC := float64(scFrameErrorsPure) / float64(numFrames)
	ferL8 := float64(casclFrameErrorsL8) / float64(numFrames)
	t.Logf("Polar (256,128) @ Eb/N0=%.1f dB (%d frames): FER(SC L=1)=%.4f (%d errs), FER(CA L=1)=%.4f (%d errs), FER(CA-SCL L=8)=%.4f (%d errs)",
		ebn0dB, numFrames, ferPureSC, scFrameErrorsPure, ferL1CA, scFrameErrorsL1OnCA, ferL8, casclFrameErrorsL8)

	if scFrameErrorsPure < 15 {
		t.Fatalf("expected baseline SC (L=1) to experience >= 15 frame errors at %.1f dB, got %d", ebn0dB, scFrameErrorsPure)
	}
	if casclFrameErrorsL8 >= scFrameErrorsPure || casclFrameErrorsL8 > (scFrameErrorsPure*2)/3 || casclFrameErrorsL8 >= scFrameErrorsL1OnCA/3 {
		t.Fatalf("expected CA-SCL (L=8) FER (%d) to be strictly & substantially lower than SC L=1 (%d / %d)",
			casclFrameErrorsL8, scFrameErrorsPure, scFrameErrorsL1OnCA)
	}
}

func TestCASCLPolarValidationErrors(t *testing.T) {
	if _, err := NewCASCLPolarCodec(CASCLPolarConfig{N: 100, K: 50, CRCBits: CRC8}); !errors.Is(err, ErrInvalidCodeParams) {
		t.Fatalf("expected ErrInvalidCodeParams for non-power-of-2 N, got %v", err)
	}
	if _, err := NewCASCLPolarCodec(CASCLPolarConfig{N: 64, K: 32, CRCBits: 12}); !errors.Is(err, ErrInvalidCRCLength) {
		t.Fatalf("expected ErrInvalidCRCLength, got %v", err)
	}
	c, _ := NewCASCLPolarCodec(CASCLPolarConfig{N: 64, K: 32, CRCBits: CRC8})
	if _, err := c.DecodeCASCL(make([]float64, 64), 0); !errors.Is(err, ErrInvalidListSize) {
		t.Fatalf("expected ErrInvalidListSize, got %v", err)
	}
	if _, err := c.DecodeCASCL(make([]float64, 32), 8); !errors.Is(err, ErrInvalidLLRVector) {
		t.Fatalf("expected ErrInvalidLLRVector, got %v", err)
	}
}

func BenchmarkCASCLPolarEncodeSystematic512(b *testing.B) {
	c, err := NewCASCLPolarCodec(CASCLPolarConfig{
		N:            512,
		K:            256,
		CRCBits:      CRC16,
		Construction: ConstructionGA,
		DesignSNRdB:  2.5,
		Systematic:   true,
	})
	if err != nil {
		b.Fatal(err)
	}
	msg := make([]uint8, 256)
	for i := range msg {
		msg[i] = uint8(i & 1)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = c.EncodeSystematic(msg)
	}
}

func BenchmarkCASCLPolarDecodeL8N256(b *testing.B) {
	c, err := NewCASCLPolarCodec(CASCLPolarConfig{
		N:            256,
		K:            128,
		CRCBits:      CRC16,
		Construction: ConstructionGA,
		DesignSNRdB:  2.5,
		Systematic:   true,
	})
	if err != nil {
		b.Fatal(err)
	}
	msg := make([]uint8, 128)
	for i := range msg {
		msg[i] = uint8((i * 5) & 1)
	}
	cw, _ := c.Encode(msg)
	rng := rand.New(rand.NewSource(77))
	llr := make([]float64, 256)
	for j, bit := range cw {
		bpsk := 1.0
		if bit == 1 {
			bpsk = -1.0
		}
		llr[j] = 4.0 * (bpsk + 0.65*rng.NormFloat64())
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = c.DecodeCASCL(llr, 8)
	}
}
