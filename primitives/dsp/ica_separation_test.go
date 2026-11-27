package dsp

import (
	"math"
	"testing"
)

func TestSeparateDualChannelFastICA(t *testing.T) {
	T := 256
	ch0 := make([]float64, T)
	ch1 := make([]float64, T)
	for i := 0; i < T; i++ {
		tm := float64(i) / float64(T)
		s0 := math.Sin(2.0 * math.Pi * 4.0 * tm)
		ph := 9.0 * tm
		s1 := 2.0 * (ph - math.Floor(ph+0.5))
		ch0[i] = 0.8*s0 + 0.5*s1
		ch1[i] = -0.4*s0 + 0.9*s1
	}
	rep, err := SeparateDualChannelFastICA(ch0, ch1)
	if err != nil {
		t.Fatalf("SeparateDualChannelFastICA failed: %v", err)
	}
	if !rep.WhitenedCovarianceIdentity || !rep.UncorrelatedComponents {
		t.Fatalf("expected whitened identity and uncorrelated components, got %+v", rep)
	}
}
