package opt

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/cmaes
// (Nikolaus Hansen & Andreas Ostermeier (mu/mu_W, lambda)-CMA-ES derivative-free covariance adaptation).

import (
	"math"
	"sort"
)

// CMAESEvolutionReport summarizes derivative-free (mu/mu_W, lambda)-CMA-ES optimization in primitives/opt.
type CMAESEvolutionReport struct {
	Dimension                   int       `json:"dimension"`
	PopulationLambda            int       `json:"population_lambda"`
	ParentsMu                   int       `json:"parents_mu"`
	MuEff                       float64   `json:"mu_eff"`
	Generations                 int       `json:"generations"`
	FunctionEvaluations         int       `json:"function_evaluations"`
	BestFitness                 float64   `json:"best_fitness"`
	BestX                       []float64 `json:"best_x"`
	CovarianceConditionNumber   float64   `json:"covariance_condition_number"`
	CovarianceSPDVerified       bool      `json:"covariance_spd_verified"`
	MonotoneBestFitnessVerified bool      `json:"monotone_best_fitness_verified"`
}

type cmaSplitMix struct {
	state uint64
	hasG  bool
	spare float64
}

func (r *cmaSplitMix) next() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *cmaSplitMix) uniform01() float64 {
	return (float64(r.next()>>11) + 0.5) * (1.0 / float64(uint64(1)<<53))
}

func (r *cmaSplitMix) normal() float64 {
	if r.hasG {
		r.hasG = false
		return r.spare
	}
	u1 := r.uniform01()
	u2 := r.uniform01()
	mag := math.Sqrt(-2.0 * math.Log(u1))
	ang := 2.0 * math.Pi * u2
	r.spare = mag * math.Sin(ang)
	r.hasG = true
	return mag * math.Cos(ang)
}

func cmaJacobiEigen(c [][]float64) ([][]float64, []float64) {
	n := len(c)
	a := make([][]float64, n)
	b := make([][]float64, n)
	for i := 0; i < n; i++ {
		a[i] = make([]float64, n)
		b[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			a[i][j] = 0.5 * (c[i][j] + c[j][i])
		}
		b[i][i] = 1.0
	}
	for sweep := 0; sweep < 50; sweep++ {
		var off float64
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				off += a[p][q] * a[p][q]
			}
		}
		if math.Sqrt(off) <= 1e-15 {
			break
		}
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				apq := a[p][q]
				if math.Abs(apq) <= 1e-16*(math.Abs(a[p][p])+math.Abs(a[q][q])) {
					a[p][q], a[q][p] = 0, 0
					continue
				}
				tau := (a[q][q] - a[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				cs := 1.0 / math.Sqrt(1.0+t*t)
				sn := t * cs
				a[p][p] -= t * apq
				a[q][q] += t * apq
				a[p][q], a[q][p] = 0, 0
				for r := 0; r < n; r++ {
					if r != p && r != q {
						arp, arq := a[r][p], a[r][q]
						a[r][p] = cs*arp - sn*arq
						a[p][r] = a[r][p]
						a[r][q] = sn*arp + cs*arq
						a[q][r] = a[r][q]
					}
					brp, brq := b[r][p], b[r][q]
					b[r][p] = cs*brp - sn*brq
					b[r][q] = sn*brp + cs*brq
				}
			}
		}
	}
	ord := make([]int, n)
	for i := range ord {
		ord[i] = i
	}
	sort.Slice(ord, func(i, j int) bool { return a[ord[i]][ord[i]] < a[ord[j]][ord[j]] })
	ev := make([]float64, n)
	bs := make([][]float64, n)
	for r := 0; r < n; r++ {
		bs[r] = make([]float64, n)
	}
	for col, oc := range ord {
		ev[col] = a[oc][oc]
		for r := 0; r < n; r++ {
			bs[r][col] = b[r][oc]
		}
	}
	return bs, ev
}

// MinimizeCMAES optimizes black-box scalar objective fn starting from initialMean and sigma0
// using Nikolaus Hansen's (mu/mu_W, lambda)-CMA-ES with CSA and Rank-1 + Rank-mu adaptation.
func MinimizeCMAES(fn func([]float64) float64, initialMean []float64, sigma0 float64, maxGen int, seed uint64) (CMAESEvolutionReport, error) {
	n := len(initialMean)
	if fn == nil || n == 0 {
		return CMAESEvolutionReport{}, ErrInvalidDimensions
	}
	if sigma0 <= 0 {
		sigma0 = 0.5
	}
	if maxGen <= 0 {
		maxGen = 500
	}
	if seed == 0 {
		seed = 20261110
	}
	rng := &cmaSplitMix{state: seed}

	lam := 4 + int(math.Floor(3.0*math.Log(float64(n)+1.0)))
	if lam < 8 {
		lam = 8
	}
	mu := lam / 2
	weights := make([]float64, mu)
	var wSum float64
	for i := 0; i < mu; i++ {
		weights[i] = math.Log(float64(mu)+0.5) - math.Log(float64(i+1))
		wSum += weights[i]
	}
	var wSq float64
	for i := 0; i < mu; i++ {
		weights[i] /= wSum
		wSq += weights[i] * weights[i]
	}
	muEff := 1.0 / wSq

	nf := float64(n)
	cSigma := (muEff + 2.0) / (nf + muEff + 5.0)
	dSigma := 1.0 + 2.0*math.Max(0.0, math.Sqrt((muEff-1.0)/(nf+1.0))-1.0) + cSigma
	cC := (4.0 + muEff/nf) / (nf + 4.0 + 2.0*muEff/nf)
	c1 := 2.0 / ((nf+1.3)*(nf+1.3) + muEff)
	cMu := math.Min(1.0-c1, 2.0*(muEff-2.0+1.0/muEff)/((nf+2.0)*(nf+2.0)+muEff))
	chiN := math.Sqrt(nf) * (1.0 - 1.0/(4.0*nf) + 1.0/(21.0*nf*nf))

	mean := append([]float64(nil), initialMean...)
	sigma := sigma0
	pSigma := make([]float64, n)
	pC := make([]float64, n)
	cov := make([][]float64, n)
	bMat := make([][]float64, n)
	dDiag := make([]float64, n)
	for i := 0; i < n; i++ {
		cov[i] = make([]float64, n)
		cov[i][i] = 1.0
		bMat[i] = make([]float64, n)
		bMat[i][i] = 1.0
		dDiag[i] = 1.0
	}

	bestX := append([]float64(nil), mean...)
	bestF := fn(bestX)
	evals := 1
	monoOK := true

	type sample struct {
		x []float64
		y []float64
		f float64
	}
	pop := make([]sample, lam)
	gens := 0

	for gen := 1; gen <= maxGen; gen++ {
		gens = gen
		prevBest := bestF
		var mirZ []float64
		for k := 0; k < lam; k++ {
			z := make([]float64, n)
			if k%2 == 1 && mirZ != nil {
				for i := 0; i < n; i++ {
					z[i] = -mirZ[i]
				}
			} else {
				for i := 0; i < n; i++ {
					z[i] = rng.normal()
				}
				mirZ = z
			}
			y := make([]float64, n)
			x := make([]float64, n)
			for i := 0; i < n; i++ {
				var s float64
				for j := 0; j < n; j++ {
					s += bMat[i][j] * (dDiag[j] * z[j])
				}
				y[i] = s
				x[i] = mean[i] + sigma*s
			}
			fv := fn(x)
			evals++
			pop[k] = sample{x: x, y: y, f: fv}
			if fv < bestF {
				bestF = fv
				copy(bestX, x)
			}
		}
		if bestF > prevBest+1e-15 {
			monoOK = false
		}
		sort.Slice(pop, func(i, j int) bool { return pop[i].f < pop[j].f })

		yW := make([]float64, n)
		for i := 0; i < mu; i++ {
			for d := 0; d < n; d++ {
				yW[d] += weights[i] * pop[i].y[d]
			}
		}
		for d := 0; d < n; d++ {
			mean[d] += sigma * yW[d]
		}

		btYW := make([]float64, n)
		for j := 0; j < n; j++ {
			var s float64
			for i := 0; i < n; i++ {
				s += bMat[i][j] * yW[i]
			}
			btYW[j] = s / math.Max(dDiag[j], 1e-15)
		}
		invSqrt := make([]float64, n)
		for i := 0; i < n; i++ {
			var s float64
			for j := 0; j < n; j++ {
				s += bMat[i][j] * btYW[j]
			}
			invSqrt[i] = s
		}

		coefPS := math.Sqrt(cSigma * (2.0 - cSigma) * muEff)
		var psSq float64
		for i := 0; i < n; i++ {
			pSigma[i] = (1.0-cSigma)*pSigma[i] + coefPS*invSqrt[i]
			psSq += pSigma[i] * pSigma[i]
		}
		psNorm := math.Sqrt(psSq)
		hSig := 0.0
		if psNorm/math.Sqrt(1.0-math.Pow(1.0-cSigma, float64(2*gen))) < (1.4+2.0/(nf+1.0))*chiN {
			hSig = 1.0
		}
		coefPC := hSig * math.Sqrt(cC*(2.0-cC)*muEff)
		for i := 0; i < n; i++ {
			pC[i] = (1.0-cC)*pC[i] + coefPC*yW[i]
		}
		oldSc := 1.0 - c1 - cMu + (1.0-hSig)*c1*cC*(2.0-cC)
		for r := 0; r < n; r++ {
			for c := r; c < n; c++ {
				var rmu float64
				for k := 0; k < mu; k++ {
					rmu += weights[k] * pop[k].y[r] * pop[k].y[c]
				}
				val := oldSc*cov[r][c] + c1*pC[r]*pC[c] + cMu*rmu
				cov[r][c], cov[c][r] = val, val
			}
		}
		sigma *= math.Exp(math.Max(-4.0, math.Min(4.0, (cSigma/dSigma)*(psNorm/chiN-1.0))))
		bNew, ev := cmaJacobiEigen(cov)
		bMat = bNew
		for i, e := range ev {
			if e < 1e-28 {
				e = 1e-28
			}
			dDiag[i] = math.Sqrt(e)
		}
		if sigma*dDiag[n-1] <= 1e-13 {
			break
		}
	}

	_, evFinal := cmaJacobiEigen(cov)
	spdOK := len(evFinal) == n && evFinal[0] > 0
	cond := 1.0
	if spdOK {
		cond = evFinal[n-1] / evFinal[0]
	}
	return CMAESEvolutionReport{
		Dimension:                   n,
		PopulationLambda:            lam,
		ParentsMu:                   mu,
		MuEff:                       muEff,
		Generations:                 gens,
		FunctionEvaluations:         evals,
		BestFitness:                 bestF,
		BestX:                       bestX,
		CovarianceConditionNumber:   cond,
		CovarianceSPDVerified:       spdOK,
		MonotoneBestFitnessVerified: monoOK,
	}, nil
}
