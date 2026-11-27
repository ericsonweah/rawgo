package main

import (
	"math"
	"testing"
)

func TestPGMShowcase(t *testing.T) {
	pRain, path, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase: %v", err)
	}
	if math.Abs(pRain-(0.16038/0.44838)) > 1e-6 || len(path) != 4 || path[0] != 0 || path[3] != 1 {
		t.Fatalf("unexpected pRain=%f path=%v", pRain, path)
	}
}
