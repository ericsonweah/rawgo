package automata

import (
	"math"
	"testing"
)

func TestComposeAndDecodeWFSTMohri(t *testing.T) {
	arcs1 := []MohriWFSTArc{
		{From: 0, To: 1, ILabel: "g", OLabel: "g", Weight: 0.0},
		{From: 1, To: 2, ILabel: "o", OLabel: "", Weight: 0.4},
		{From: 0, To: 2, ILabel: "g", OLabel: "h", Weight: 1.2},
	}
	arcs2 := []MohriWFSTArc{
		{From: 0, To: 1, ILabel: "g", OLabel: "GO", Weight: 0.3},
		{From: 1, To: 2, ILabel: "", OLabel: "[TAG]", Weight: 0.2},
		{From: 0, To: 2, ILabel: "h", OLabel: "HI", Weight: 0.5},
	}
	rep, err := ComposeAndDecodeWFSTMohri(
		3, 0, map[int]float64{2: 0.0}, arcs1,
		3, 0, map[int]float64{2: 0.0}, arcs2,
	)
	if err != nil {
		t.Fatalf("ComposeAndDecodeWFSTMohri: %v", err)
	}
	if !rep.CompositionExactVerified || !rep.ViterbiPathVerified || math.Abs(rep.TropicalBestWeight-0.9) > 1e-9 {
		t.Fatalf("unexpected Mohri WFST report: %+v", rep)
	}
}
