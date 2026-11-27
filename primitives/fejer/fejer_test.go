package fejer_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/fejer"
)

func TestFejerFirstAndSecondPositiveWeightsAndPolynomialExactness(t *testing.T) {
	for _, kind := range []int{1, 2} {
		for n := 1; n <= 24; n++ {
			nodes, weights, err := fejer.NodesAndWeights(kind, n)
			if err != nil {
				t.Fatalf("NodesAndWeights(%d, %d): %v", kind, n, err)
			}
			sum := 0.0
			for i := 0; i < n; i++ {
				if nodes[i] <= -1.0 || nodes[i] >= 1.0 {
					t.Fatalf("kind=%d n=%d node[%d]=%g not strictly inside (-1,1)", kind, n, i, nodes[i])
				}
				if weights[i] <= 0 {
					t.Fatalf("kind=%d n=%d weight[%d]=%g not strictly positive", kind, n, i, weights[i])
				}
				sum += weights[i]
			}
			if math.Abs(sum-2.0) > 1e-12 {
				t.Fatalf("kind=%d n=%d weight sum=%g, want 2.0", kind, n, sum)
			}
			maxDeg := n - 1
			if n%2 == 1 {
				maxDeg = n
			}
			for d := 0; d <= maxDeg; d++ {
				got := 0.0
				for i := 0; i < n; i++ {
					got += weights[i] * math.Pow(nodes[i], float64(d))
				}
				want := 0.0
				if d%2 == 0 {
					want = 2.0 / float64(d+1)
				}
				if math.Abs(got-want) > 1e-11 {
					t.Fatalf("kind=%d n=%d degree=%d moment mismatch: got %.15g want %.15g", kind, n, d, got, want)
				}
			}
		}
	}
}

func TestSolveFejerPresets(t *testing.T) {
	opt, err := fejer.SolveFejer(fejer.PresetFejerSpec("certified_fejer_positive_open_optimal", "fejer-opt"))
	if err != nil {
		t.Fatalf("optimal: %v", err)
	}
	if !opt.GateFejerSafe || opt.Verdict != "CERTIFIED_FEJER_POSITIVE_OPEN_OPTIMAL" || !opt.MomentExactDegreeNMinus1OK || !opt.StrictlyPositiveOpenNodesOK || !opt.BeatsUniformMidpointRuleOK {
		t.Fatalf("unexpected optimal report: %+v", opt)
	}

	warnRep, err := fejer.SolveFejer(fejer.PresetFejerSpec("fejer_open_endpoint_surge_near_cap_warn", "fejer-warn"))
	if err != nil {
		t.Fatalf("warn: %v", err)
	}
	if !warnRep.GateFejerSafe || warnRep.Verdict != "WARN_FEJER_SURGE_NEAR_CAP" {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	breach, err := fejer.SolveFejer(fejer.PresetFejerSpec("critical_fejer_budget_cap_breach", "fejer-breach"))
	if err != nil {
		t.Fatalf("breach: %v", err)
	}
	if breach.GateFejerSafe || breach.Verdict != "BREACH_FEJER_BUDGET_EXCEEDED" {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
