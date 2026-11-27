package nystrom

import (
	"math"
	"testing"
)

func TestFitNystromKRRAndLOOCVIdentity(t *testing.T) {
	n := 12
	X := make([][]float64, n)
	Y := make([]float64, n)
	for i := 0; i < n; i++ {
		x := float64(i) / float64(n-1)
		X[i] = []float64{x}
		Y[i] = math.Sin(2.0 * math.Pi * x)
	}
	res, err := FitNystromKRR(KernelRequest{
		X:            X,
		Y:            Y,
		TestX:        [][]float64{{0.25}, {0.75}},
		Kernel:       "rbf",
		LengthScale:  0.25,
		Lambda:       1e-3,
		NumLandmarks: 8,
	})
	if err != nil {
		t.Fatalf("FitNystromKRR failed: %v", err)
	}
	if !res.LeverageSumMatchesEffDim || !res.LOOCVShortcutIdentityVerified {
		t.Fatalf("expected leverage sum == effDim and exact LOOCV identity verified, got %+v", res)
	}
	if res.RelativeFrobeniusError > 0.01 {
		t.Fatalf("expected rank-8 Nyström relative Frobenius error < 0.01, got %v", res.RelativeFrobeniusError)
	}
	if res.TrainRMSE > 0.05 || math.Abs(res.TestPredictions[0]-1.0) > 0.05 {
		t.Fatalf("unexpected KRR predictions: TrainRMSE=%v, TestPredictions=%v", res.TrainRMSE, res.TestPredictions)
	}
}
