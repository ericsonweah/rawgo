package admm

import (
	"errors"
	"math"
	"testing"
)

func buildIllConditionedLasso(m, n int) ([][]float64, []float64) {
	// Construct correlated + geometrically graded columns so cond(A^T A) ~ 1e4.
	A := make([][]float64, m)
	for i := 0; i < m; i++ {
		A[i] = make([]float64, n)
		base := math.Sin(float64(i+1) * 0.37)
		for j := 0; j < n; j++ {
			scale := math.Pow(100.0, -float64(j)/float64(max(1, n-1)))
			osc := math.Cos(float64((i+1)*(j+2)) * 0.29)
			A[i][j] = scale * (0.75*base + 0.25*osc)
		}
	}
	xTrue := make([]float64, n)
	if n >= 12 {
		xTrue[0] = 2.0
		xTrue[3] = -1.5
		xTrue[7] = 3.2
		xTrue[11] = -2.4
	}
	b := make([]float64, m)
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			b[i] += A[i][j] * xTrue[j]
		}
		b[i] += 0.01 * math.Sin(float64(i+3)*1.13)
	}
	return A, b
}

func TestAAADMMAcceleratesIllConditionedLassoUnderHalfIterations(t *testing.T) {
	A, b := buildIllConditionedLasso(36, 20)
	const tol = 1e-10
	noAdapt := false

	// 1. Unaccelerated fixed-rho ADMM baseline (alpha = 1.0, Anderson disabled, fixed rho = 1.0).
	plainRes, err := SolveLassoElasticNetADMM(LassoElasticNetRequest{
		A:       A,
		B:       b,
		Lambda1: 0.02,
		Lambda2: 1e-4,
		Config: AAADMMConfig{
			Rho:             1.0,
			RelaxationAlpha: 1.0,
			DisableAnderson: true,
			AdaptiveRho:     &noAdapt,
			MaxIterations:   15000,
			AbsTol:          tol,
		},
	})
	if err != nil {
		t.Fatalf("unaccelerated SolveLassoElasticNetADMM failed: %v", err)
	}
	if !plainRes.Converged || plainRes.PrimalResidualNorm >= 1e-9 || plainRes.DualResidualNorm >= 1e-9 {
		t.Fatalf("expected unaccelerated ADMM to converge < 1e-9, got %+v", plainRes)
	}

	// 2. Safeguarded Type-II Anderson-Accelerated + Boyd Adaptive-Rho ADMM (AA-ADMM).
	aaRes, err := SolveLassoElasticNetADMM(LassoElasticNetRequest{
		A:       A,
		B:       b,
		Lambda1: 0.02,
		Lambda2: 1e-4,
		Config: AAADMMConfig{
			Rho:             1.0,
			RelaxationAlpha: 1.6,
			AndersonMemory:  5,
			MaxIterations:   15000,
			AbsTol:          tol,
		},
	})
	if err != nil {
		t.Fatalf("AA-ADMM SolveLassoElasticNetADMM failed: %v", err)
	}
	if !aaRes.Converged || !aaRes.KKTVerified {
		t.Fatalf("expected AA-ADMM convergence and KKT verification, got %+v", aaRes)
	}
	if aaRes.PrimalResidualNorm >= 1e-9 || aaRes.DualResidualNorm >= 1e-9 {
		t.Fatalf("expected AA-ADMM primal & dual residuals < 1e-9, got r=%g s=%g", aaRes.PrimalResidualNorm, aaRes.DualResidualNorm)
	}
	if aaRes.AndersonAcceptedSteps == 0 {
		t.Fatalf("expected positive accepted Type-II Anderson steps, got 0")
	}
	if aaRes.Iterations*2 >= plainRes.Iterations {
		t.Fatalf("expected AA-ADMM iterations (%d) < 0.5 * unaccelerated ADMM iterations (%d)", aaRes.Iterations, plainRes.Iterations)
	}
	if math.Abs(aaRes.Objective-plainRes.Objective) > 1e-7 {
		t.Fatalf("objective mismatch between AA-ADMM (%.10f) and plain ADMM (%.10f)", aaRes.Objective, plainRes.Objective)
	}
	t.Logf("Ill-conditioned Lasso (<1e-9): unaccelerated=%d iters, AA-ADMM=%d iters (%.2fx speedup, AA accepted=%d, fallbacks=%d, chol=%d)",
		plainRes.Iterations, aaRes.Iterations, float64(plainRes.Iterations)/float64(aaRes.Iterations),
		aaRes.AndersonAcceptedSteps, aaRes.AndersonSafeguardFallbacks, aaRes.CholeskyFactorizations)
}

func TestLassoElasticNetWoodburyHighDimensional(t *testing.T) {
	// m < n triggers Sherman-Morrison-Woodbury identity (m=18, n=48).
	A, b := buildIllConditionedLasso(18, 48)
	res, err := SolveLassoElasticNetADMM(LassoElasticNetRequest{
		A:       A,
		B:       b,
		Lambda1: 0.03,
		Lambda2: 0.01,
		Config: AAADMMConfig{
			Rho:            1.0,
			AndersonMemory: 6,
			MaxIterations:  3000,
			AbsTol:         1e-10,
		},
	})
	if err != nil {
		t.Fatalf("Woodbury SolveLassoElasticNetADMM failed: %v", err)
	}
	if !res.UsedWoodburyIdentity {
		t.Fatalf("expected UsedWoodburyIdentity=true when m < n")
	}
	if !res.Converged || !res.KKTVerified || res.PrimalResidualNorm >= 1e-9 || res.DualResidualNorm >= 1e-9 {
		t.Fatalf("expected Woodbury AA-ADMM KKT & residual < 1e-9, got %+v", res)
	}
}

func TestAAADMMAcceleratesIllConditionedOSQPBoxQPUnderHalfIterations(t *testing.T) {
	// Construct an ill-conditioned 16-variable constrained QP with cond(P) ~ 2500,
	// linear equality constraint sum(x) = 1.5, and tight coupled inequality bounds l <= A x <= u.
	n := 16
	basis := make([][]float64, n)
	for i := 0; i < n; i++ {
		basis[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			if i == j {
				basis[i][j] = 1.0
			} else {
				basis[i][j] = 0.25 * math.Sin(float64((i+1)*(j+2))*0.41)
			}
		}
	}
	eigs := make([]float64, n)
	for k := 0; k < n; k++ {
		eigs[k] = 0.02 * math.Pow(2500.0, float64(k)/float64(n-1))
	}
	P := make([][]float64, n)
	for i := 0; i < n; i++ {
		P[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			s := 0.0
			for k := 0; k < n; k++ {
				s += basis[k][i] * eigs[k] * basis[k][j]
			}
			P[i][j] = s
		}
	}
	q := make([]float64, n)
	for i := 0; i < n; i++ {
		q[i] = math.Cos(float64(i+1)*0.73) * 1.5
	}

	// Constraints:
	// Row 0: equality sum_j x_j == 1.5
	// Rows 1..n: box bounds -0.25 <= x_j <= 0.65
	// Rows n+1..n+4: coupled two-sided linear constraints
	m := 1 + n + 4
	A := make([][]float64, m)
	lower := make([]float64, m)
	upper := make([]float64, m)

	A[0] = make([]float64, n)
	for j := 0; j < n; j++ {
		A[0][j] = 1.0
	}
	lower[0], upper[0] = 1.5, 1.5

	for j := 0; j < n; j++ {
		A[1+j] = make([]float64, n)
		A[1+j][j] = 1.0
		lower[1+j] = -0.25
		upper[1+j] = 0.65
	}
	for r := 0; r < 4; r++ {
		row := make([]float64, n)
		for j := 0; j < n; j++ {
			row[j] = math.Sin(float64((r+2)*(j+1)) * 0.53)
		}
		A[1+n+r] = row
		lower[1+n+r] = -0.6
		upper[1+n+r] = 0.8
	}

	const tol = 1e-10
	noAdapt := false

	plainQP, err := SolveQPBoxADMM(QPBoxADMMRequest{
		P:     P,
		Q:     q,
		A:     A,
		Lower: lower,
		Upper: upper,
		Config: AAADMMConfig{
			Rho:             1.0,
			RelaxationAlpha: 1.0,
			DisableAnderson: true,
			AdaptiveRho:     &noAdapt,
			MaxIterations:   20000,
			AbsTol:          tol,
		},
	})
	if err != nil {
		t.Fatalf("unaccelerated SolveQPBoxADMM failed: %v", err)
	}
	if !plainQP.Converged || plainQP.PrimalResidualNorm >= 1e-9 || plainQP.DualResidualNorm >= 1e-9 {
		t.Fatalf("expected unaccelerated QP ADMM < 1e-9, got %+v", plainQP)
	}

	aaQP, err := SolveQPBoxADMM(QPBoxADMMRequest{
		P:     P,
		Q:     q,
		A:     A,
		Lower: lower,
		Upper: upper,
		Config: AAADMMConfig{
			Rho:             1.0,
			RelaxationAlpha: 1.65,
			AndersonMemory:  6,
			MaxIterations:   20000,
			AbsTol:          tol,
		},
	})
	if err != nil {
		t.Fatalf("AA-ADMM SolveQPBoxADMM failed: %v", err)
	}
	if !aaQP.Converged || !aaQP.KKTVerified {
		t.Fatalf("expected AA-ADMM QP convergence & KKT certificate, got %+v", aaQP)
	}
	if aaQP.PrimalResidualNorm >= 1e-9 || aaQP.DualResidualNorm >= 1e-9 {
		t.Fatalf("expected AA-ADMM QP primal & dual residual < 1e-9, got r=%g s=%g", aaQP.PrimalResidualNorm, aaQP.DualResidualNorm)
	}
	if aaQP.Iterations*2 >= plainQP.Iterations {
		t.Fatalf("expected AA-ADMM QP iterations (%d) < 0.5 * unaccelerated QP iterations (%d)", aaQP.Iterations, plainQP.Iterations)
	}
	if math.Abs(aaQP.Objective-plainQP.Objective) > 1e-7 {
		t.Fatalf("QP objective mismatch: AA=%.10f vs Plain=%.10f", aaQP.Objective, plainQP.Objective)
	}
	t.Logf("Ill-conditioned OSQP Box-QP (<1e-9): unaccelerated=%d iters, AA-ADMM=%d iters (%.2fx speedup, AA accepted=%d, fallbacks=%d)",
		plainQP.Iterations, aaQP.Iterations, float64(plainQP.Iterations)/float64(aaQP.Iterations),
		aaQP.AndersonAcceptedSteps, aaQP.AndersonSafeguardFallbacks)
}

func TestSolveQPBoxADMMRankDeficientPSDWithSigma(t *testing.T) {
	// Rank-deficient P = 0 (pure LP over box bounds): min q^T x s.t. 0 <= x_i <= 2, x_0 + x_1 <= 2.5
	P := [][]float64{
		{0, 0},
		{0, 0},
	}
	q := []float64{-3.0, -2.0}
	A := [][]float64{
		{1, 0},
		{0, 1},
		{1, 1},
	}
	lower := []float64{0.0, 0.0, math.Inf(-1)}
	upper := []float64{2.0, 2.0, 2.5}

	res, err := SolveQPBoxADMM(QPBoxADMMRequest{
		P:     P,
		Q:     q,
		A:     A,
		Lower: lower,
		Upper: upper,
		Sigma: 1e-6,
		Config: AAADMMConfig{
			Rho:            1.0,
			AndersonMemory: 5,
			MaxIterations:  2000,
			AbsTol:         1e-10,
		},
	})
	if err != nil {
		t.Fatalf("rank-deficient SolveQPBoxADMM failed: %v", err)
	}
	// Optimal x* = (2.0, 0.5), objective = -3*2 - 2*0.5 = -7.0
	if !res.Converged || !res.KKTVerified || math.Abs(res.X[0]-2.0) > 1e-7 || math.Abs(res.X[1]-0.5) > 1e-7 {
		t.Fatalf("expected LP optimum (2.0, 0.5), got %+v", res)
	}
}

func TestSolveConsensusADMMParallelAndGlobalProjections(t *testing.T) {
	n := 6
	numAgents := 8
	agents := make([]ConsensusAgent, numAgents)
	for i := 0; i < numAgents; i++ {
		Ai := make([][]float64, 4)
		bi := make([]float64, 4)
		for r := 0; r < 4; r++ {
			Ai[r] = make([]float64, n)
			for j := 0; j < n; j++ {
				Ai[r][j] = math.Cos(float64((i+1)*(r+2)*(j+1)) * 0.31)
				if r == j%4 {
					Ai[r][j] += 1.2
				}
			}
			bi[r] = math.Sin(float64((i+2)*(r+1)) * 0.67)
		}
		agents[i] = ConsensusAgent{A: Ai, B: bi, L2Weight: 0.05}
	}

	// 1. Probability Simplex global consensus: parallel (Workers=4) vs sequential (Workers=1)
	seqSimplex, err := SolveConsensusADMM(ConsensusADMMRequest{
		Dimension:        n,
		Agents:           agents,
		GlobalConstraint: "simplex",
		Radius:           1.0,
		Workers:          1,
		Config:           AAADMMConfig{AbsTol: 1e-10, MaxIterations: 2000},
	})
	if err != nil {
		t.Fatalf("sequential simplex consensus failed: %v", err)
	}
	parSimplex, err := SolveConsensusADMM(ConsensusADMMRequest{
		Dimension:        n,
		Agents:           agents,
		GlobalConstraint: "simplex",
		Radius:           1.0,
		Workers:          4,
		Config:           AAADMMConfig{AbsTol: 1e-10, MaxIterations: 2000},
	})
	if err != nil {
		t.Fatalf("parallel simplex consensus failed: %v", err)
	}
	if !seqSimplex.Converged || !parSimplex.Converged || parSimplex.MaxAgentDisagreement > 1e-9 {
		t.Fatalf("expected converged parallel simplex consensus, got %+v", parSimplex)
	}
	sumZ := 0.0
	for j := 0; j < n; j++ {
		if parSimplex.ConsensusZ[j] < -1e-12 {
			t.Fatalf("simplex consensus entry negative: %g", parSimplex.ConsensusZ[j])
		}
		sumZ += parSimplex.ConsensusZ[j]
		if math.Abs(seqSimplex.ConsensusZ[j]-parSimplex.ConsensusZ[j]) > 1e-8 {
			t.Fatalf("parallel vs sequential mismatch at %d: %g vs %g", j, seqSimplex.ConsensusZ[j], parSimplex.ConsensusZ[j])
		}
	}
	if math.Abs(sumZ-1.0) > 1e-9 {
		t.Fatalf("expected simplex sum == 1.0, got %.12f", sumZ)
	}

	// 2. Box, L1-ball, Nonnegative, and Custom Proximal Agents
	for _, mode := range []string{"nonnegative", "l1_ball", "box", "l1_reg"} {
		lb := []float64{-0.1, -0.1, -0.1, -0.1, -0.1, -0.1}
		ub := []float64{0.2, 0.2, 0.2, 0.2, 0.2, 0.2}
		res, err := SolveConsensusADMM(ConsensusADMMRequest{
			Dimension:        n,
			Agents:           agents,
			GlobalConstraint: mode,
			LowerBounds:      lb,
			UpperBounds:      ub,
			Radius:           0.4,
			GlobalLambda1:    0.1,
			Workers:          3,
			Config:           AAADMMConfig{AbsTol: 1e-10, MaxIterations: 2000},
		})
		if err != nil {
			t.Fatalf("consensus mode %q failed: %v", mode, err)
		}
		if !res.Converged || res.PrimalResidualNorm >= 1e-9 || res.DualResidualNorm >= 1e-9 {
			t.Fatalf("consensus mode %q failed residual < 1e-9: %+v", mode, res)
		}
		if mode == "l1_ball" {
			l1 := 0.0
			for _, v := range res.ConsensusZ {
				l1 += math.Abs(v)
			}
			if l1 > 0.4+1e-9 {
				t.Fatalf("expected ||z||_1 <= 0.4, got %g", l1)
			}
		}
	}

	// 3. Custom proximal agents: min sum_{i=1}^3 0.5*w_i*||x - target_i||_2^2 => weighted average!
	targets := [][]float64{{1.0, 4.0}, {2.0, 1.0}, {6.0, 4.0}}
	weights := []float64{1.0, 2.0, 3.0}
	customAgents := make([]ConsensusAgent, 3)
	for i := 0; i < 3; i++ {
		ti := targets[i]
		wi := weights[i]
		customAgents[i] = ConsensusAgent{
			Prox: func(v []float64, rho float64) []float64 {
				return []float64{
					(wi*ti[0] + rho*v[0]) / (wi + rho),
					(wi*ti[1] + rho*v[1]) / (wi + rho),
				}
			},
			Eval: func(x []float64) float64 {
				d0, d1 := x[0]-ti[0], x[1]-ti[1]
				return 0.5 * wi * (d0*d0 + d1*d1)
			},
		}
	}
	cRes, err := SolveConsensusADMM(ConsensusADMMRequest{
		Dimension: 2,
		Agents:    customAgents,
		Workers:   2,
		Config:    AAADMMConfig{AbsTol: 1e-11},
	})
	if err != nil {
		t.Fatalf("custom prox consensus failed: %v", err)
	}
	// Exact weighted average: ((1*1 + 2*2 + 3*6)/6, (1*4 + 2*1 + 3*4)/6) = (23/6, 3.0)
	if math.Abs(cRes.ConsensusZ[0]-23.0/6.0) > 1e-9 || math.Abs(cRes.ConsensusZ[1]-3.0) > 1e-9 {
		t.Fatalf("expected weighted consensus (3.833333333, 3.0), got %v", cRes.ConsensusZ)
	}
}

func TestAAADMMValidationErrors(t *testing.T) {
	if _, err := SolveLassoElasticNetADMM(LassoElasticNetRequest{}); !errors.Is(err, ErrInvalidADMMInput) {
		t.Fatalf("expected ErrInvalidADMMInput, got %v", err)
	}
	if _, err := SolveConsensusADMM(ConsensusADMMRequest{}); !errors.Is(err, ErrInvalidADMMInput) {
		t.Fatalf("expected ErrInvalidADMMInput, got %v", err)
	}
	if _, err := SolveQPBoxADMM(QPBoxADMMRequest{}); !errors.Is(err, ErrInvalidADMMInput) {
		t.Fatalf("expected ErrInvalidADMMInput, got %v", err)
	}
}

func BenchmarkLassoElasticNetAAADMM(b *testing.B) {
	A, obs := buildIllConditionedLasso(36, 20)
	req := LassoElasticNetRequest{
		A:       A,
		B:       obs,
		Lambda1: 0.02,
		Lambda2: 1e-4,
		Config:  AAADMMConfig{Rho: 1.0, AndersonMemory: 5, AbsTol: 1e-9},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveLassoElasticNetADMM(req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkQPBoxOSQPAAADMM(b *testing.B) {
	P := [][]float64{
		{4.0, 1.0, 0.5, 0.0},
		{1.0, 3.0, 0.2, 0.1},
		{0.5, 0.2, 2.5, -0.3},
		{0.0, 0.1, -0.3, 1.5},
	}
	q := []float64{-1.0, 2.0, -1.5, 0.5}
	lower := []float64{0.0, -0.5, 0.0, -1.0}
	upper := []float64{0.4, 0.5, 1.0, 1.0}
	req := QPBoxADMMRequest{
		P:      P,
		Q:      q,
		Lower:  lower,
		Upper:  upper,
		Config: AAADMMConfig{Rho: 1.0, AndersonMemory: 5, AbsTol: 1e-9},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveQPBoxADMM(req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkConsensusADMM(b *testing.B) {
	agents := make([]ConsensusAgent, 4)
	for i := 0; i < 4; i++ {
		agents[i] = ConsensusAgent{
			A: [][]float64{
				{1.5, 0.2, -0.1, 0.0},
				{0.1, 1.3, 0.3, -0.2},
				{-0.2, 0.1, 1.4, 0.2},
			},
			B:        []float64{float64(i + 1), -0.5 * float64(i), 0.8},
			L2Weight: 0.05,
		}
	}
	req := ConsensusADMMRequest{
		Dimension:        4,
		Agents:           agents,
		GlobalConstraint: "simplex",
		Radius:           1.0,
		Workers:          1,
		Config:           AAADMMConfig{AbsTol: 1e-9},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveConsensusADMM(req); err != nil {
			b.Fatal(err)
		}
	}
}
