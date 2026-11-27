package main

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/sde"
)

func TestSDEShowcase(t *testing.T) {
	bs, err := sde.BlackScholesAnalytical(100, 100, 0.05, 0.2, 1.0)
	if err != nil {
		t.Fatalf("BlackScholesAnalytical failed: %v", err)
	}
	if math.Abs(bs.CallPrice-10.4506) > 1e-3 {
		t.Fatalf("expected BS Call ~ 10.4506, got %.4f", bs.CallPrice)
	}
}
