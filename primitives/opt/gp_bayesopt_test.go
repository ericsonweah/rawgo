package opt

import (
	"math"
	"testing"
)

func TestSuggestHyperparameterBayesOpt1DInOpt(t *testing.T) {
	obsX := []float64{0.0, 1.0, 2.0, 3.0}
	obsY := []float64{math.Sin(0.0), math.Sin(1.0), math.Sin(2.0), math.Sin(3.0)}
	cands := []float64{0.3, 1.57, 2.6}

	res := SuggestHyperparameterBayesOpt1D(obsX, obsY, cands, 0.5)
	if math.Abs(res.RecommendedX-1.57) > 1e-6 || res.ExpectedImp <= 0 {
		t.Fatalf("expected recommended x=1.57, got %+v", res)
	}
}
