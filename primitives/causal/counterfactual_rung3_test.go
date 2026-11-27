package causal

import (
	"math"
	"testing"
)

func TestPearlRung3TwinNetworkFiringSquadAndProbabilitiesOfCausation(t *testing.T) {
	// Classic Pearl Firing Squad / Redundant Backup Circuit SCM:
	//   U_order in {0, 1} (P=0.6 for 1): Captain gives order C = U_order
	//   Rifleman A shoots iff C == 1 (A = C)
	//   Rifleman B shoots iff C == 1 OR U_nervous == 1 (P(U_nervous=1) = 0.25 independent)
	//   Outcome D = 1 iff A == 1 OR B == 1
	scm, err := NewStructuralCausalModel(
		[]StructuralEquation{
			{Variable: "C", Func: func(_, u map[string]float64) float64 { return u["u_order"] }},
			{Variable: "A", Parents: []string{"C"}, Func: func(pa, _ map[string]float64) float64 { return pa["C"] }},
			{Variable: "B", Parents: []string{"C"}, Func: func(pa, u map[string]float64) float64 {
				if pa["C"] == 1 || u["u_nervous"] == 1 {
					return 1
				}
				return 0
			}},
			{Variable: "D", Parents: []string{"A", "B"}, Func: func(pa, _ map[string]float64) float64 {
				if pa["A"] == 1 || pa["B"] == 1 {
					return 1
				}
				return 0
			}},
		},
		[]ExogenousWorld{
			{ID: "ord0_nerv0", Prob: 0.4 * 0.75, U: map[string]float64{"u_order": 0, "u_nervous": 0}},
			{ID: "ord0_nerv1", Prob: 0.4 * 0.25, U: map[string]float64{"u_order": 0, "u_nervous": 1}},
			{ID: "ord1_nerv0", Prob: 0.6 * 0.75, U: map[string]float64{"u_order": 1, "u_nervous": 0}},
			{ID: "ord1_nerv1", Prob: 0.6 * 0.25, U: map[string]float64{"u_order": 1, "u_nervous": 1}},
		},
	)
	if err != nil {
		t.Fatalf("NewStructuralCausalModel: %v", err)
	}

	// Query 1: Given D == 1 AND A == 0 (so Captain did NOT order, B fired due to nervousness!),
	// what if B had been prevented from shooting do(B=0)? D_{B=0} MUST be 0 with probability 1!
	cf1, err := scm.EvaluateCounterfactual(CounterfactualRequest{
		Evidence:     map[string]float64{"D": 1, "A": 0},
		Intervention: map[string]float64{"B": 0},
		Target:       "D",
	})
	if err != nil {
		t.Fatalf("EvaluateCounterfactual 1: %v", err)
	}
	if math.Abs(cf1.ExpectedCounterfactual-0.0) > 1e-9 || math.Abs(cf1.AbductedEvidenceMass-0.10) > 1e-9 {
		t.Fatalf("expected P(D_{B=0}=1 | D=1, A=0)=0 with mass 0.10, got %+v", cf1)
	}

	// Query 2: Given C == 1 (Captain ordered => A=1, B=1, D=1), what if A had NOT shot do(A=0)?
	// Because B ALSO shot (from C=1), D_{A=0} remains 1.0 (overdetermination)!
	cf2, err := scm.EvaluateCounterfactual(CounterfactualRequest{
		Evidence:     map[string]float64{"C": 1, "D": 1},
		Intervention: map[string]float64{"A": 0},
		Target:       "D",
	})
	if err != nil {
		t.Fatalf("EvaluateCounterfactual 2: %v", err)
	}
	if math.Abs(cf2.ExpectedCounterfactual-1.0) > 1e-9 {
		t.Fatalf("expected overdetermined D_{A=0}=1 given C=1, got %+v", cf2)
	}

	// Query 3: Exact & Tian-Pearl Bounded Probabilities of Causation for Captain's Order C -> D:
	// Notice D_{C=1} = 1 always, and D_{C=0} = 1 iff u_nervous=1 (prob 0.25), so C->D is monotonic!
	// Exact PNS = P(D_{C=1}=1, D_{C=0}=0) = P(u_nervous=0) = 0.75!
	poc, err := scm.ComputeProbabilitiesOfCausation("C", "D")
	if err != nil {
		t.Fatalf("ComputeProbabilitiesOfCausation: %v", err)
	}
	if math.Abs(poc.ExactPNS-0.75) > 1e-9 || math.Abs(poc.MonotonicPNS-0.75) > 1e-9 {
		t.Fatalf("expected ExactPNS = MonotonicPNS = 0.75, got %+v", poc)
	}
	if poc.ExactPN < poc.PNBounds[0]-1e-9 || poc.ExactPN > poc.PNBounds[1]+1e-9 {
		t.Fatalf("ExactPN %.6f outside Tian-Pearl sharp bounds %v", poc.ExactPN, poc.PNBounds)
	}
}

func TestAdditiveNoiseCounterfactualPCDiscoveryAndCinelliHazlettRV(t *testing.T) {
	// 1. Unit-level continuous Additive Noise Model:
	//    X = U_X, M = 2*X + U_M, Y = 3*M - X + U_Y
	//    Observed unit: X=2, M=5 (so u_M = 1), Y=14 (3*5 - 2 + u_Y = 13 + u_Y => u_Y = 1)
	//    Under do(X=4): M_{X=4} = 2*4 + 1 = 9, Y_{X=4} = 3*9 - 4 + 1 = 24!
	cfMap, noise, err := EvaluateAdditiveNoiseCounterfactual(
		[]AdditiveNoiseEquation{
			{Variable: "X", DetFunc: func(_ map[string]float64) float64 { return 0 }},
			{Variable: "M", Parents: []string{"X"}, DetFunc: func(pa map[string]float64) float64 { return 2.0 * pa["X"] }},
			{Variable: "Y", Parents: []string{"X", "M"}, DetFunc: func(pa map[string]float64) float64 { return 3.0*pa["M"] - pa["X"] }},
		},
		map[string]float64{"X": 2, "M": 5, "Y": 14},
		map[string]float64{"X": 4},
	)
	if err != nil {
		t.Fatalf("EvaluateAdditiveNoiseCounterfactual: %v", err)
	}
	if math.Abs(noise["M"]-1.0) > 1e-9 || math.Abs(noise["Y"]-1.0) > 1e-9 || math.Abs(cfMap["Y"]-24.0) > 1e-9 {
		t.Fatalf("expected u_M=1, u_Y=1, Y_{X=4}=24, got cf=%v noise=%v", cfMap, noise)
	}

	// 2. Spirtes-Glymour-Scheines PC Discovery on collider + chain X1 -> Z <- X2, Z -> W
	//    Both X1 -> Z <- X2 (v-structure) AND Z -> W (via Meek Rule R1!) are uniquely identifiable!
	const n = 600
	data := make([][]float64, n)
	var state uint64 = 0x9E3779B97F4A7C15
	nextNorm := func() float64 {
		// Deterministic xorshift64* + Box-Muller
		xorshift := func() float64 {
			state ^= state >> 12
			state ^= state << 25
			state ^= state >> 27
			return (float64((state*0x2545F4914F6CDD1D)>>11) + 0.5) / float64(uint64(1)<<53)
		}
		u1 := xorshift()
		u2 := xorshift()
		return math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*u2)
	}
	for i := 0; i < n; i++ {
		x1 := nextNorm()
		x2 := nextNorm()
		z := 1.4*x1 + 1.4*x2 + 0.5*nextNorm()
		w := 1.5*z + 0.5*nextNorm()
		data[i] = []float64{x1, x2, z, w}
	}
	cpdag, err := DiscoverPCCPDAG([]string{"X1", "X2", "Z", "W"}, data, 0.01)
	if err != nil {
		t.Fatalf("DiscoverPCCPDAG: %v", err)
	}
	hasDir := func(u, v string) bool {
		for _, e := range cpdag.DirectedEdges {
			if e[0] == u && e[1] == v {
				return true
			}
		}
		return false
	}
	if !hasDir("X1", "Z") || !hasDir("X2", "Z") || !hasDir("Z", "W") {
		t.Fatalf("expected PC + Meek R1 to recover X1->Z, X2->Z, and Z->W, got directed=%v undir=%v", cpdag.DirectedEdges, cpdag.UndirectedEdges)
	}

	// 3. Cinelli & Hazlett (2020) Omitted-Variable Sensitivity & Robustness Value RV
	sens, err := ComputeOmittedVariableSensitivity(SensitivityRequest{
		Estimate:      0.08,
		StdError:      0.01,
		DOF:           400,
		R2TreatConf:   0.04,
		R2OutcomeConf: 0.04,
		ReductionQ:    1.0,
		Alpha:         0.05,
	})
	if err != nil {
		t.Fatalf("ComputeOmittedVariableSensitivity: %v", err)
	}
	// Notice t = 8, df = 400 => f = 8/20 = 0.4 => RV_1 > 0.30, so a 4% confounder CANNOT flip the sign!
	if !sens.DirectionPreserved || sens.RobustnessValueQ < 0.30 || sens.RobustnessValueAlpha <= 0.20 {
		t.Fatalf("expected strong RV > 0.30 preserving causal sign against 4%% confounder, got %+v", sens)
	}
}

func BenchmarkDiscoverPCCPDAG(b *testing.B) {
	const n = 300
	data := make([][]float64, n)
	var st uint64 = 123456789
	rnd := func() float64 {
		st ^= st << 13
		st ^= st >> 7
		st ^= st << 17
		return float64(st%10000)/5000.0 - 1.0
	}
	for i := 0; i < n; i++ {
		x1 := rnd()
		x2 := rnd()
		z := x1 + x2 + 0.3*rnd()
		w := z + 0.3*rnd()
		data[i] = []float64{x1, x2, z, w}
	}
	vars := []string{"X1", "X2", "Z", "W"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := DiscoverPCCPDAG(vars, data, 0.01); err != nil {
			b.Fatal(err)
		}
	}
}
