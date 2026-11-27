package image

import (
	"math"
	"testing"
)

func TestCompareLuminancePatchesPHashInImage(t *testing.T) {
	var p1, p2 [8][8]float64
	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			v := 100.0 + math.Sin(float64(r*r+c))*40.0 + math.Cos(float64(r+c*c))*30.0
			p1[r][c] = v
			p2[r][c] = v*1.02 + 2.0
		}
	}
	rep := CompareLuminancePatchesPHash(p1, p2, 4)
	if !rep.IsNearDuplicate || rep.HammingDistance > 4 {
		t.Fatalf("expected near-duplicate patches, got %+v", rep)
	}
}
