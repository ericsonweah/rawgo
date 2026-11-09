package analyzer

import "testing"

func TestVerifyLoopSliceBoundsSafetyInAnalyzer(t *testing.T) {
	safe := VerifyLoopSliceBoundsSafety(LoopBoundsCheckSpec{
		LoopVar:        "i",
		InitValue:      0,
		LimitExclusive: 32,
		Step:           1,
		SliceName:      "frame",
		SliceCapacity:  36,
		IndexOffset:    4,
	})
	if !safe.BoundsProvenSafe || safe.AccessLow != 4 || safe.AccessHigh != 35 {
		t.Fatalf("expected proven safe bounds [4, 35], got %+v", safe)
	}

	unsafe := VerifyLoopSliceBoundsSafety(LoopBoundsCheckSpec{
		LoopVar:        "i",
		InitValue:      0,
		LimitExclusive: 32,
		Step:           1,
		SliceName:      "frame",
		SliceCapacity:  34,
		IndexOffset:    4,
	})
	if unsafe.BoundsProvenSafe || unsafe.Diagnostic == "" {
		t.Fatalf("expected out-of-bounds diagnostic, got %+v", unsafe)
	}
}
