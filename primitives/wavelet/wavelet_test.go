package wavelet

import (
	"math"
	"testing"
)

func TestHaarDWTajuanDaubechiesD4DCT2DAndPerceptualHash(t *testing.T) {
	// 1. Multi-level orthonormal Haar DWT -> IDWT & energy conservation
	sig := []float64{4.0, 6.0, 10.0, 12.0, 8.0, 6.0, 5.0, 5.0}
	coeffs, err := HaarDWT1D(sig, 3)
	if err != nil {
		t.Fatalf("HaarDWT1D: %v", err)
	}
	rec, err := HaarIDWT1D(coeffs, 3)
	if err != nil {
		t.Fatalf("HaarIDWT1D: %v", err)
	}
	for i := range sig {
		if math.Abs(rec[i]-sig[i]) > 1e-12 {
			t.Fatalf("Haar round-trip mismatch at %d: got %f, want %f", i, rec[i], sig[i])
		}
	}

	// 2. Daubechies D4 4-tap orthonormal wavelet forward & inverse round-trip
	d4Coeffs, err := DaubechiesD4DWT(sig)
	if err != nil {
		t.Fatalf("DaubechiesD4DWT: %v", err)
	}
	d4Rec, err := DaubechiesD4IDWT(d4Coeffs)
	if err != nil {
		t.Fatalf("DaubechiesD4IDWT: %v", err)
	}
	for i := range sig {
		if math.Abs(d4Rec[i]-sig[i]) > 1e-12 {
			t.Fatalf("Daubechies D4 round-trip mismatch at %d: got %f, want %f", i, d4Rec[i], sig[i])
		}
	}

	// 3. 2D DCT -> IDCT exact reconstruction & 64-bit Perceptual Hash similarity
	gridA := make([][]float64, 8)
	gridB := make([][]float64, 8)
	gridC := make([][]float64, 8)
	for r := 0; r < 8; r++ {
		gridA[r] = make([]float64, 8)
		gridB[r] = make([]float64, 8)
		gridC[r] = make([]float64, 8)
		for c := 0; c < 8; c++ {
			base := 100.0 + 40.0*math.Cos(float64(r)*0.4)*math.Cos(float64(c)*0.5) + 3.5*float64((r+1)*(c+1))
			gridA[r][c] = base
			gridB[r][c] = base * 1.02 + 2.0 // brightness & contrast shift
			gridC[r][c] = 255.0 - base      // inverted pattern
		}
	}

	dctA := DCT2D(gridA)
	idctA := IDCT2D(dctA)
	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			if math.Abs(idctA[r][c]-gridA[r][c]) > 1e-10 {
				t.Fatalf("DCT2D/IDCT2D mismatch at (%d,%d): got %f, want %f", r, c, idctA[r][c], gridA[r][c])
			}
		}
	}

	hashA, err := ComputePerceptualHash64(gridA)
	if err != nil {
		t.Fatalf("ComputePerceptualHash64 A: %v", err)
	}
	hashB, _ := ComputePerceptualHash64(gridB)
	hashC, _ := ComputePerceptualHash64(gridC)

	distAB := PHashHammingDistance(hashA, hashB)
	distAC := PHashHammingDistance(hashA, hashC)
	if distAB > 4 {
		t.Fatalf("expected perceptually similar grids A and B to have Hamming distance <= 4, got %d", distAB)
	}
	if distAC < 40 {
		t.Fatalf("expected inverted grid C to have large Hamming distance >= 40, got %d", distAC)
	}
}
