package ldpc

import (
	"errors"
	"testing"
)

func TestGirth6GallagerSumProductAndNormalizedMinSum(t *testing.T) {
	req := BuildGirth6GallagerLDPCBenchmark()
	res, err := Decode(req)
	if err != nil {
		t.Fatalf("Decode sum_product failed: %v", err)
	}
	if res.TannerGirth != 6 || !res.Cycle4FreeVerified {
		t.Fatalf("expected Tanner girth 6 (cycle-4-free), got girth=%d", res.TannerGirth)
	}
	if !res.GeneratorOrthogonalityVerified {
		t.Fatalf("expected G * H^T = 0 (mod 2)")
	}
	if res.InitialBitErrors < 2 {
		t.Fatalf("expected >= 2 initial hard-decision bit errors, got %d", res.InitialBitErrors)
	}
	if !res.ZeroSyndromeVerified || !res.CodewordRecoveredVerified || !res.MLCosetAgreementVerified {
		t.Fatalf("expected zero syndrome, exact codeword recovery & ML agreement: %+v", res)
	}

	// Also verify Normalized Min-Sum recovers the exact same codeword and matches ML!
	reqMS := req
	reqMS.Algorithm = "min_sum"
	reqMS.MinSumScale = 0.75
	resMS, err := Decode(reqMS)
	if err != nil {
		t.Fatalf("Decode min_sum failed: %v", err)
	}
	if !resMS.ZeroSyndromeVerified || !resMS.CodewordRecoveredVerified || !resMS.MLCosetAgreementVerified {
		t.Fatalf("expected min_sum zero syndrome & exact recovery: %+v", resMS)
	}
}

func TestInvalidParityMatrixAndChannelErrors(t *testing.T) {
	if _, err := Decode(DecodeRequest{ParityMatrixH: [][]int{{1, 2}}}); !errors.Is(err, ErrInvalidParityMatrix) {
		t.Fatalf("expected ErrInvalidParityMatrix, got %v", err)
	}
	req := BuildGirth6GallagerLDPCBenchmark()
	req.Algorithm = "unknown"
	if _, err := Decode(req); !errors.Is(err, ErrInvalidChannelInput) {
		t.Fatalf("expected ErrInvalidChannelInput, got %v", err)
	}
}
