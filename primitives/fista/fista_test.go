package fista

import (
	"math"
	"testing"
)

func TestFISTALassoGroupLassoSimplexAndLogisticKKT(t *testing.T) {
	// 1. Ill-conditioned correlated Lasso benchmark: FISTA+Restart vs ISTA
	lassoReq := BuildCorrelatedLassoFISTABenchmark()
	lassoRes, err := Solve(lassoReq)
	if err != nil {
		t.Fatalf("Solve correlated Lasso failed: %v", err)
	}
	if !lassoRes.QuadraticMajorantVerified || !lassoRes.ProximalGradientMappingVerified ||
		!lassoRes.SubdifferentialKKTVerified || !lassoRes.AccelerationOverISTAVerified {
		t.Fatalf("expected all FISTA Lasso certificates true, got %+v", lassoRes)
	}
	if lassoRes.Iterations >= lassoRes.ISTAIterations {
		t.Fatalf("expected FISTA+Restart (%d) to strictly beat ISTA (%d)", lassoRes.Iterations, lassoRes.ISTAIterations)
	}

	// 2. Group-Lasso L2,1 & Probability Simplex projection benchmarks
	grpReq, simReq := BuildGroupLassoAndSimplexBenchmarks()
	grpRes, err := Solve(grpReq)
	if err != nil {
		t.Fatalf("Solve Group-Lasso failed: %v", err)
	}
	if !grpRes.QuadraticMajorantVerified || !grpRes.SubdifferentialKKTVerified || grpRes.SupportSize != 4 {
		t.Fatalf("expected exact 4-variable active group in Group-Lasso, got support=%d res=%+v", grpRes.SupportSize, grpRes)
	}

	simRes, err := Solve(simReq)
	if err != nil {
		t.Fatalf("Solve Simplex failed: %v", err)
	}
	var sumW float64
	for _, w := range simRes.Solution {
		if w < -1e-12 {
			t.Fatalf("negative simplex weight: %g", w)
		}
		sumW += w
	}
	if math.Abs(sumW-1.0) > 1e-11 || !simRes.SubdifferentialKKTVerified {
		t.Fatalf("simplex feasibility/KKT failed: sum=%g res=%+v", sumW, simRes)
	}

	// 3. Sparse Elastic-Net Logistic Regression + Monotone MFISTA
	logReq := lassoReq
	logReq.LossType = "logistic"
	logReq.ProxType = "elastic_net"
	logReq.Lambda = 0.02
	logReq.Lambda2 = 0.01
	logReq.MonotoneMFISTA = true
	logReq.CompareWithISTA = false
	for i := range logReq.Target {
		if logReq.Target[i] >= 0 {
			logReq.Target[i] = 1.0
		} else {
			logReq.Target[i] = -1.0
		}
	}
	logRes, err := Solve(logReq)
	if err != nil {
		t.Fatalf("Solve Elastic-Net Logistic MFISTA failed: %v", err)
	}
	if !logRes.QuadraticMajorantVerified || !logRes.ProximalGradientMappingVerified || !logRes.SubdifferentialKKTVerified {
		t.Fatalf("unexpected logistic MFISTA certificates: %+v", logRes)
	}
	for k := 1; k < len(logRes.ObjectiveHistory); k++ {
		if logRes.ObjectiveHistory[k] > logRes.ObjectiveHistory[k-1]+1e-13 {
			t.Fatalf("MFISTA monotonicity violated at step %d: %g > %g", k, logRes.ObjectiveHistory[k], logRes.ObjectiveHistory[k-1])
		}
	}
}
