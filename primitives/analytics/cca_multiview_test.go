package analytics

import (
	"math"
	"testing"
)

func TestAnalyzeMultiViewCanonicalCorrelation(t *testing.T) {
	n := 60
	X := make([][2]float64, n)
	Y := make([][2]float64, n)
	for i := 0; i < n; i++ {
		tm := float64(i) / float64(n)
		z1 := math.Sin(2.0 * math.Pi * 3.0 * tm)
		z2 := math.Cos(2.0 * math.Pi * 7.0 * tm)
		n1 := 0.15 * math.Sin(2.0*math.Pi*13.0*tm)
		n2 := 0.45 * math.Cos(2.0*math.Pi*17.0*tm)
		X[i] = [2]float64{1.2*z1 + 0.3*z2, -0.4*z1 + 1.1*z2}
		Y[i] = [2]float64{0.9*z1 - 0.2*z2 + n1, 0.5*z1 + 0.8*z2 + n2}
	}
	rep, err := AnalyzeMultiViewCanonicalCorrelation(X, Y)
	if err != nil {
		t.Fatalf("AnalyzeMultiViewCanonicalCorrelation failed: %v", err)
	}
	if !rep.WithinViewOrthogonalVerified || !rep.CrossViewCorrelationVerified || rep.CanonicalCorrelations[0] < 0.95 {
		t.Fatalf("unexpected analytics CCA report: %+v", rep)
	}
}
