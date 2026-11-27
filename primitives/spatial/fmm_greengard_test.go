package spatial

import (
	"math"
	"testing"
)

func TestEvaluate2DFastMultipole(t *testing.T) {
	centers := [][3]float64{{-1.1, -0.9, 0.06}, {1.2, -0.8, 0.08}, {-0.9, 1.1, 0.10}, {1.0, 1.15, 0.07}}
	var xs, ys, qs []float64
	for ci, ctr := range centers {
		for k := 0; k < 40; k++ {
			r := ctr[2] * (0.2 + 0.8*math.Sqrt(float64(k+1)/40.0))
			th := float64(k)*2.399963 + float64(ci)
			sg := 1.0
			if (k+ci)%2 == 1 {
				sg = -1.0
			}
			xs = append(xs, ctr[0]+r*math.Cos(th))
			ys = append(ys, ctr[1]+r*math.Sin(th))
			qs = append(qs, sg*(0.7+0.3*math.Cos(float64(k))))
		}
	}
	rep, err := Evaluate2DFastMultipole(xs, ys, qs, 14, 10)
	if err != nil {
		t.Fatalf("Evaluate2DFastMultipole failed: %v", err)
	}
	if !rep.WellSeparatedCriterionVerified || !rep.DirectNBodyRelativeErrorVerified || !rep.ZeroNetForceNewtonThirdLawVerified {
		t.Fatalf("companion FMM certificate failure: %+v", rep)
	}
}
