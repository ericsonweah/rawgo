package admm

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	// ErrInvalidADMMInput indicates invalid matrix dimensions, bounds, or parameters.
	ErrInvalidADMMInput = errors.New("admm: invalid problem dimensions or configuration")
)

// AAADMMConfig configures Boyd adaptive residual-balancing and Zhang-O'Donoghue-Boyd
// safeguarded Type-II Anderson-Accelerated ADMM (AA-ADMM).
type AAADMMConfig struct {
	Rho               float64 `json:"rho,omitempty"`                // Initial augmented Lagrangian penalty > 0 (default 1.0)
	RelaxationAlpha   float64 `json:"relaxation_alpha,omitempty"`   // Over-relaxation parameter in (0, 2) (default 1.6 with AA, 1.0 if DisableAnderson)
	AndersonMemory    int     `json:"anderson_memory,omitempty"`    // Type-II Anderson history depth m (default 5 unless DisableAnderson is true)
	DisableAnderson   bool    `json:"disable_anderson,omitempty"`   // Disable Anderson acceleration (run plain/over-relaxed ADMM)
	AdaptiveRho       *bool   `json:"adaptive_rho,omitempty"`       // Enable Boyd adaptive penalty balancing (default true)
	RhoBalanceMu      float64 `json:"rho_balance_mu,omitempty"`     // Residual imbalance ratio mu > 1 (default 10.0)
	RhoBalanceTau     float64 `json:"rho_balance_tau,omitempty"`    // Initial penalty scaling factor tau > 1 (default 2.0)
	RhoDecay          float64 `json:"rho_decay,omitempty"`          // Geometric decay in (0, 1) so tau -> 1 and rho stabilizes (default 0.85)
	RhoCheckInterval  int     `json:"rho_check_interval,omitempty"` // Iterations between adaptive rho checks (default 10)
	MaxRhoAdaptations int     `json:"max_rho_adaptations,omitempty"`// Maximum adaptive rho updates (default 20)
	AndersonReg       float64 `json:"anderson_reg,omitempty"`       // Relative Tikhonov regularization for Type-II AA least squares (default 1e-10)
	MaxIterations     int     `json:"max_iterations,omitempty"`     // Maximum outer ADMM iterations (default 2000)
	AbsTol            float64 `json:"abs_tol,omitempty"`            // Primal & dual L2 residual tolerance (default 1e-9)
	RelTol            float64 `json:"rel_tol,omitempty"`            // Optional Boyd relative residual tolerance (default 0)
}

func normalizeAAConfig(cfg AAADMMConfig) AAADMMConfig {
	if cfg.Rho <= 0 || math.IsNaN(cfg.Rho) || math.IsInf(cfg.Rho, 0) {
		cfg.Rho = 1.0
	}
	if cfg.DisableAnderson {
		cfg.AndersonMemory = 0
		if cfg.RelaxationAlpha <= 0 || cfg.RelaxationAlpha >= 2.0 {
			cfg.RelaxationAlpha = 1.0
		}
	} else {
		if cfg.AndersonMemory <= 0 {
			cfg.AndersonMemory = 5
		}
		if cfg.RelaxationAlpha <= 0 || cfg.RelaxationAlpha >= 2.0 {
			cfg.RelaxationAlpha = 1.6
		}
	}
	if cfg.AdaptiveRho == nil {
		tr := true
		cfg.AdaptiveRho = &tr
	}
	if cfg.RhoBalanceMu <= 1.0 {
		cfg.RhoBalanceMu = 10.0
	}
	if cfg.RhoBalanceTau <= 1.0 {
		cfg.RhoBalanceTau = 2.0
	}
	if cfg.RhoDecay <= 0 || cfg.RhoDecay >= 1.0 {
		cfg.RhoDecay = 0.85
	}
	if cfg.RhoCheckInterval <= 0 {
		cfg.RhoCheckInterval = 10
	}
	if cfg.MaxRhoAdaptations <= 0 {
		cfg.MaxRhoAdaptations = 20
	}
	if cfg.AndersonReg <= 0 {
		cfg.AndersonReg = 1e-10
	}
	if cfg.MaxIterations <= 0 {
		cfg.MaxIterations = 2000
	}
	if cfg.AbsTol <= 0 {
		cfg.AbsTol = 1e-9
	}
	if cfg.RelTol < 0 {
		cfg.RelTol = 0
	}
	return cfg
}

// stepEval holds a single evaluation of the Douglas-Rachford / ADMM fixed-point map g(v).
type stepEval struct {
	v          []float64
	z          []float64
	x          []float64
	gv         []float64
	fv         []float64
	zNext      []float64
	uNext      []float64
	rNorm      float64
	sNorm      float64
	rCombSq    float64
	cxNorm     float64
	zNextNorm  float64
	ctyNorm    float64
}

type aaHistoryEntry struct {
	v  []float64
	gv []float64
	fv []float64
}

type admmSplittingOperator interface {
	dimV() int
	dimX() int
	onRhoChanged(rho float64) error
	evaluate(v []float64, rho, alpha float64) (stepEval, error)
}

type aaEngineSummary struct {
	last        stepEval
	finalRho    float64
	iterations  int
	aaAccepted  int
	aaFallbacks int
	rhoAdapts   int
	converged   bool
}

func runSafeguardedAAADMM(op admmSplittingOperator, rawCfg AAADMMConfig) (aaEngineSummary, error) {
	cfg := normalizeAAConfig(rawCfg)
	rho := cfg.Rho
	alpha := cfg.RelaxationAlpha
	if err := op.onRhoChanged(rho); err != nil {
		return aaEngineSummary{}, err
	}

	dv := op.dimV()
	dx := op.dimX()
	v0 := make([]float64, dv)

	curr, err := op.evaluate(v0, rho, alpha)
	if err != nil {
		return aaEngineSummary{}, err
	}

	checkConverged := func(ev stepEval) bool {
		epsPri := cfg.AbsTol
		epsDual := cfg.AbsTol
		if cfg.RelTol > 0 {
			epsPri = math.Sqrt(float64(dv))*cfg.AbsTol + cfg.RelTol*math.Max(ev.cxNorm, ev.zNextNorm)
			epsDual = math.Sqrt(float64(dx))*cfg.AbsTol + cfg.RelTol*ev.ctyNorm
		}
		return ev.rNorm <= epsPri && ev.sNorm <= epsDual
	}

	if checkConverged(curr) {
		return aaEngineSummary{
			last:       curr,
			finalRho:   rho,
			iterations: 1,
			converged:  true,
		}, nil
	}

	maxHist := cfg.AndersonMemory + 1
	var hist []aaHistoryEntry
	pushHist := func(ev stepEval) {
		if cfg.DisableAnderson || cfg.AndersonMemory <= 0 {
			return
		}
		entry := aaHistoryEntry{
			v:  cloneSlice(ev.v),
			gv: cloneSlice(ev.gv),
			fv: cloneSlice(ev.fv),
		}
		if len(hist) < maxHist {
			hist = append(hist, entry)
		} else {
			copy(hist, hist[1:])
			hist[len(hist)-1] = entry
		}
	}
	pushHist(curr)

	aaAccepted := 0
	aaFallbacks := 0
	rhoAdapts := 0
	itersUsed := 1
	converged := false

	for iter := 2; iter <= cfg.MaxIterations; iter++ {
		itersUsed = iter

		// Boyd adaptive penalty rho-balancing with geometric safeguard decay so rho stabilizes.
		if *cfg.AdaptiveRho && (iter-1)%cfg.RhoCheckInterval == 0 && rhoAdapts < cfg.MaxRhoAdaptations {
			tauEff := 1.0 + (cfg.RhoBalanceTau-1.0)*math.Pow(cfg.RhoDecay, float64(rhoAdapts))
			if tauEff > 1.01 && (curr.rNorm > 10.0*cfg.AbsTol || curr.sNorm > 10.0*cfg.AbsTol) {
				newRho := rho
				if curr.rNorm > cfg.RhoBalanceMu*curr.sNorm {
					newRho = math.Min(1e8, rho*tauEff)
				} else if curr.sNorm > cfg.RhoBalanceMu*curr.rNorm {
					newRho = math.Max(1e-8, rho/tauEff)
				}
				if math.Abs(newRho-rho) > 1e-15*rho {
					scale := newRho / rho
					vScaled := make([]float64, dv)
					for k := 0; k < dv; k++ {
						vScaled[k] = curr.zNext[k] + curr.uNext[k]/scale
					}
					rho = newRho
					rhoAdapts++
					if err := op.onRhoChanged(rho); err != nil {
						return aaEngineSummary{}, err
					}
					hist = hist[:0]
					curr, err = op.evaluate(vScaled, rho, alpha)
					if err != nil {
						return aaEngineSummary{}, err
					}
					if checkConverged(curr) {
						converged = true
						break
					}
					pushHist(curr)
					continue
				}
			}
		}

		if !cfg.DisableAnderson && cfg.AndersonMemory > 0 && len(hist) >= 2 {
			vTrial, ok := computeTypeIIAndersonStep(hist, cfg.AndersonReg)
			if ok {
				trialEval, tErr := op.evaluate(vTrial, rho, alpha)
				if tErr == nil && !math.IsNaN(trialEval.rCombSq) && !math.IsInf(trialEval.rCombSq, 0) && trialEval.rCombSq < curr.rCombSq {
					curr = trialEval
					aaAccepted++
				} else {
					aaFallbacks++
					curr, err = op.evaluate(curr.gv, rho, alpha)
					if err != nil {
						return aaEngineSummary{}, err
					}
				}
			} else {
				curr, err = op.evaluate(curr.gv, rho, alpha)
				if err != nil {
					return aaEngineSummary{}, err
				}
			}
		} else {
			curr, err = op.evaluate(curr.gv, rho, alpha)
			if err != nil {
				return aaEngineSummary{}, err
			}
		}

		if checkConverged(curr) {
			converged = true
			break
		}
		pushHist(curr)
	}

	return aaEngineSummary{
		last:        curr,
		finalRho:    rho,
		iterations:  itersUsed,
		aaAccepted:  aaAccepted,
		aaFallbacks: aaFallbacks,
		rhoAdapts:   rhoAdapts,
		converged:   converged,
	}, nil
}

// computeTypeIIAndersonStep computes the Zhang-O'Donoghue-Boyd / Walker-Ni Type-II
// multisecant Anderson extrapolation v_AA = g(v_k) - G_k * gamma, where gamma solves
// min_gamma ||f_k - Y_k gamma||_2^2 + reg * ||Y_k||_F^2 * ||gamma||_2^2.
func computeTypeIIAndersonStep(hist []aaHistoryEntry, relReg float64) ([]float64, bool) {
	mk := len(hist) - 1
	if mk < 1 {
		return nil, false
	}
	p := len(hist[0].v)
	last := hist[mk]

	// Build Y_k^T Y_k (mk x mk) and Y_k^T f_k (mk), where col j is df_j = f_{j+1} - f_j.
	yty := make([][]float64, mk)
	for i := 0; i < mk; i++ {
		yty[i] = make([]float64, mk)
	}
	ytf := make([]float64, mk)
	frobSq := 0.0

	df := make([][]float64, mk)
	dg := make([][]float64, mk)
	for j := 0; j < mk; j++ {
		dfj := make([]float64, p)
		dgj := make([]float64, p)
		hj := hist[j]
		hj1 := hist[j+1]
		for i := 0; i < p; i++ {
			d := hj1.fv[i] - hj.fv[i]
			dfj[i] = d
			frobSq += d * d
			dgj[i] = hj1.gv[i] - hj.gv[i]
		}
		df[j] = dfj
		dg[j] = dgj
	}
	if frobSq < 1e-30 {
		return nil, false
	}

	reg := relReg * frobSq
	if reg < 1e-24 {
		reg = 1e-24
	}
	for r := 0; r < mk; r++ {
		ytf[r] = dotVec(df[r], last.fv)
		for c := r; c < mk; c++ {
			val := dotVec(df[r], df[c])
			if r == c {
				val += reg
			}
			yty[r][c] = val
			yty[c][r] = val
		}
	}

	chol, err := choleskyFactorize(yty)
	if err != nil {
		return nil, false
	}
	gamma := choleskySolve(chol, ytf)

	// Guard against extreme extrapolation coefficients.
	gammaNorm := 0.0
	for _, g := range gamma {
		if math.IsNaN(g) || math.IsInf(g, 0) {
			return nil, false
		}
		gammaNorm += g * g
	}
	if gammaNorm > 1e12 {
		return nil, false
	}

	vAA := cloneSlice(last.gv)
	for j := 0; j < mk; j++ {
		gj := gamma[j]
		dgj := dg[j]
		for i := 0; i < p; i++ {
			vAA[i] -= gj * dgj[i]
		}
	}
	return vAA, true
}

// ============================================================================
// 1. SolveLassoElasticNetADMM
// ============================================================================

// LassoElasticNetRequest configures min_x 0.5*||A x - b||_2^2 + lambda1*||x||_1 + 0.5*lambda2*||x||_2^2.
type LassoElasticNetRequest struct {
	A       [][]float64  `json:"a"`
	B       []float64    `json:"b"`
	Lambda1 float64      `json:"lambda_1"`
	Lambda2 float64      `json:"lambda_2,omitempty"`
	Config  AAADMMConfig `json:"config,omitempty"`
}

// LassoElasticNetResult reports the primal/consensus solution, residuals, KKT subgradient check, and AA telemetry.
type LassoElasticNetResult struct {
	Dimension                  int       `json:"dimension"`
	NumObservations            int       `json:"num_observations"`
	Iterations                 int       `json:"iterations"`
	X                          []float64 `json:"x"`
	Z                          []float64 `json:"z"`
	DualU                      []float64 `json:"dual_u"`
	Objective                  float64   `json:"objective"`
	PrimalResidualNorm         float64   `json:"primal_residual_norm"`
	DualResidualNorm           float64   `json:"dual_residual_norm"`
	CombinedResidualNorm       float64   `json:"combined_residual_norm"`
	MaxKKTSubgradientViolation float64   `json:"max_kkt_subgradient_violation"`
	FinalRho                   float64   `json:"final_rho"`
	NonZeroSupportCount        int       `json:"non_zero_support_count"`
	AndersonAcceptedSteps      int       `json:"anderson_accepted_steps"`
	AndersonSafeguardFallbacks int       `json:"anderson_safeguard_fallbacks"`
	RhoAdaptations             int       `json:"rho_adaptations"`
	CholeskyFactorizations     int       `json:"cholesky_factorizations"`
	UsedWoodburyIdentity       bool      `json:"used_woodbury_identity"`
	Converged                  bool      `json:"converged"`
	KKTVerified                bool      `json:"kkt_verified"`
}

type lassoElasticOp struct {
	m, n         int
	A            [][]float64
	b            []float64
	lambda1      float64
	lambda2      float64
	atb          []float64
	ata          [][]float64 // n x n when m >= n
	aat          [][]float64 // m x m when m < n (Woodbury)
	useWoodbury  bool
	chol         [][]float64
	eta          float64
	cholCount    int
}

func (op *lassoElasticOp) dimV() int { return op.n }
func (op *lassoElasticOp) dimX() int { return op.n }

func (op *lassoElasticOp) onRhoChanged(rho float64) error {
	op.eta = rho + op.lambda2
	if op.useWoodbury {
		// Factor S = eta * I_m + A A^T (m x m SPD)
		s := make([][]float64, op.m)
		for i := 0; i < op.m; i++ {
			s[i] = make([]float64, op.m)
			copy(s[i], op.aat[i])
			s[i][i] += op.eta
		}
		l, err := choleskyFactorize(s)
		if err != nil {
			return err
		}
		op.chol = l
	} else {
		// Factor M = A^T A + eta * I_n (n x n SPD)
		mat := make([][]float64, op.n)
		for i := 0; i < op.n; i++ {
			mat[i] = make([]float64, op.n)
			copy(mat[i], op.ata[i])
			mat[i][i] += op.eta
		}
		l, err := choleskyFactorize(mat)
		if err != nil {
			return err
		}
		op.chol = l
	}
	op.cholCount++
	return nil
}

func (op *lassoElasticOp) solveX(w []float64, rho float64) []float64 {
	rhs := make([]float64, op.n)
	for j := 0; j < op.n; j++ {
		rhs[j] = op.atb[j] + rho*w[j]
	}
	if !op.useWoodbury {
		return choleskySolve(op.chol, rhs)
	}
	// Woodbury identity: (A^T A + eta I_n)^{-1} rhs = (1/eta) * (rhs - A^T (eta I_m + A A^T)^{-1} A rhs)
	arhs := make([]float64, op.m)
	for i := 0; i < op.m; i++ {
		arhs[i] = dotVec(op.A[i], rhs)
	}
	mid := choleskySolve(op.chol, arhs)
	x := make([]float64, op.n)
	invEta := 1.0 / op.eta
	for j := 0; j < op.n; j++ {
		atMid := 0.0
		for i := 0; i < op.m; i++ {
			atMid += op.A[i][j] * mid[i]
		}
		x[j] = invEta * (rhs[j] - atMid)
	}
	return x
}

func (op *lassoElasticOp) evaluate(v []float64, rho, alpha float64) (stepEval, error) {
	n := op.n
	kappa := op.lambda1 / rho
	z := make([]float64, n)
	w := make([]float64, n)
	for i := 0; i < n; i++ {
		zi := softThreshold(v[i], kappa)
		z[i] = zi
		w[i] = 2.0*zi - v[i] // z - u where u = v - z
	}
	x := op.solveX(w, rho)

	gv := make([]float64, n)
	fv := make([]float64, n)
	zNext := make([]float64, n)
	uNext := make([]float64, n)

	var rSq, sSq, xSq, zNextSq, uSq float64
	for i := 0; i < n; i++ {
		diff := x[i] - z[i]
		fvi := alpha * diff
		gvi := v[i] + fvi
		zni := softThreshold(gvi, kappa)
		uni := gvi - zni

		fv[i] = fvi
		gv[i] = gvi
		zNext[i] = zni
		uNext[i] = uni

		ri := x[i] - zni
		si := rho * (zni - z[i] - (alpha-1.0)*diff)
		rSq += ri * ri
		sSq += si * si
		xSq += x[i] * x[i]
		zNextSq += zni * zni
		yi := rho * uni
		uSq += yi * yi
	}

	return stepEval{
		v:         cloneSlice(v),
		z:         z,
		x:         x,
		gv:        gv,
		fv:        fv,
		zNext:     zNext,
		uNext:     uNext,
		rNorm:     math.Sqrt(rSq),
		sNorm:     math.Sqrt(sSq),
		rCombSq:   rho*rSq + sSq/rho,
		cxNorm:    math.Sqrt(xSq),
		zNextNorm: math.Sqrt(zNextSq),
		ctyNorm:   math.Sqrt(uSq),
	}, nil
}

// SolveLassoElasticNetADMM solves min_x 0.5*||A x - b||_2^2 + lambda1*||x||_1 + 0.5*lambda2*||x||_2^2
// via safeguarded Type-II Anderson-Accelerated ADMM with cached Cholesky / Woodbury linear solves.
func SolveLassoElasticNetADMM(req LassoElasticNetRequest) (LassoElasticNetResult, error) {
	m := len(req.A)
	if m == 0 || m != len(req.B) {
		return LassoElasticNetResult{}, fmt.Errorf("%w: len(A)=%d must match len(B)=%d and be >= 1", ErrInvalidADMMInput, m, len(req.B))
	}
	n := len(req.A[0])
	if n == 0 {
		return LassoElasticNetResult{}, fmt.Errorf("%w: A must have >= 1 column", ErrInvalidADMMInput)
	}
	for i := 0; i < m; i++ {
		if len(req.A[i]) != n {
			return LassoElasticNetResult{}, fmt.Errorf("%w: ragged matrix A at row %d", ErrInvalidADMMInput, i)
		}
	}
	if req.Lambda1 < 0 || req.Lambda2 < 0 || math.IsNaN(req.Lambda1) || math.IsNaN(req.Lambda2) {
		return LassoElasticNetResult{}, fmt.Errorf("%w: lambda1 and lambda2 must be >= 0", ErrInvalidADMMInput)
	}
	if req.Lambda1 == 0 && req.Lambda2 == 0 && m < n {
		return LassoElasticNetResult{}, fmt.Errorf("%w: underdetermined unregularized system (lambda1=0, lambda2=0, m<n)", ErrInvalidADMMInput)
	}

	atb := make([]float64, n)
	for i := 0; i < m; i++ {
		bi := req.B[i]
		row := req.A[i]
		for j := 0; j < n; j++ {
			atb[j] += row[j] * bi
		}
	}

	useWoodbury := m < n
	op := &lassoElasticOp{
		m:           m,
		n:           n,
		A:           req.A,
		b:           req.B,
		lambda1:     req.Lambda1,
		lambda2:     req.Lambda2,
		atb:         atb,
		useWoodbury: useWoodbury,
	}
	if useWoodbury {
		aat := make([][]float64, m)
		for i := 0; i < m; i++ {
			aat[i] = make([]float64, m)
		}
		for i := 0; i < m; i++ {
			for k := i; k < m; k++ {
				val := dotVec(req.A[i], req.A[k])
				aat[i][k] = val
				aat[k][i] = val
			}
		}
		op.aat = aat
	} else {
		ata := make([][]float64, n)
		for i := 0; i < n; i++ {
			ata[i] = make([]float64, n)
		}
		for r := 0; r < m; r++ {
			row := req.A[r]
			for i := 0; i < n; i++ {
				ri := row[i]
				for j := i; j < n; j++ {
					ata[i][j] += ri * row[j]
				}
			}
		}
		for i := 0; i < n; i++ {
			for j := 0; j < i; j++ {
				ata[i][j] = ata[j][i]
			}
		}
		op.ata = ata
	}

	summary, err := runSafeguardedAAADMM(op, req.Config)
	if err != nil {
		return LassoElasticNetResult{}, err
	}

	zSol := summary.last.zNext
	xSol := cloneSlice(zSol)
	if req.Lambda1 == 0 {
		xSol = cloneSlice(summary.last.x)
	}

	// Evaluate objective and exact subgradient optimality violation at xSol.
	axMinusB := make([]float64, m)
	loss := 0.0
	for i := 0; i < m; i++ {
		d := dotVec(req.A[i], xSol) - req.B[i]
		axMinusB[i] = d
		loss += 0.5 * d * d
	}
	l1Norm := 0.0
	l2Sq := 0.0
	nnz := 0
	for j := 0; j < n; j++ {
		l1Norm += math.Abs(xSol[j])
		l2Sq += xSol[j] * xSol[j]
		if math.Abs(xSol[j]) > 1e-7 {
			nnz++
		}
	}
	obj := loss + req.Lambda1*l1Norm + 0.5*req.Lambda2*l2Sq

	maxKKTViol := 0.0
	for j := 0; j < n; j++ {
		gradJ := req.Lambda2 * xSol[j]
		for i := 0; i < m; i++ {
			gradJ += req.A[i][j] * axMinusB[i]
		}
		var viol float64
		if math.Abs(xSol[j]) > 1e-7 {
			sgn := 1.0
			if xSol[j] < 0 {
				sgn = -1.0
			}
			viol = math.Abs(gradJ + req.Lambda1*sgn)
		} else {
			viol = math.Max(0.0, math.Abs(gradJ)-req.Lambda1)
		}
		if viol > maxKKTViol {
			maxKKTViol = viol
		}
	}

	cfg := normalizeAAConfig(req.Config)
	kktOK := maxKKTViol <= math.Max(1e-5, 100.0*cfg.AbsTol)

	return LassoElasticNetResult{
		Dimension:                  n,
		NumObservations:            m,
		Iterations:                 summary.iterations,
		X:                          xSol,
		Z:                          zSol,
		DualU:                      summary.last.uNext,
		Objective:                  obj,
		PrimalResidualNorm:         summary.last.rNorm,
		DualResidualNorm:           summary.last.sNorm,
		CombinedResidualNorm:       math.Sqrt(summary.last.rCombSq),
		MaxKKTSubgradientViolation: maxKKTViol,
		FinalRho:                   summary.finalRho,
		NonZeroSupportCount:        nnz,
		AndersonAcceptedSteps:      summary.aaAccepted,
		AndersonSafeguardFallbacks: summary.aaFallbacks,
		RhoAdaptations:             summary.rhoAdapts,
		CholeskyFactorizations:     op.cholCount,
		UsedWoodburyIdentity:       useWoodbury,
		Converged:                  summary.converged,
		KKTVerified:                kktOK,
	}, nil
}

// ============================================================================
// 2. SolveConsensusADMM
// ============================================================================

// ConsensusAgent specifies one distributed agent's local convex objective f_i(x_i):
// Either provide Prox (computing argmin_x { f_i(x) + (rho/2)||x - v||_2^2 }) + optional Eval,
// OR provide least-squares data (A, B, L2Weight) for f_i(x) = 0.5*||A_i x - b_i||_2^2 + 0.5*L2Weight*||x||_2^2.
type ConsensusAgent struct {
	A        [][]float64                           `json:"a,omitempty"`
	B        []float64                             `json:"b,omitempty"`
	L2Weight float64                               `json:"l2_weight,omitempty"`
	Prox     func(v []float64, rho float64) []float64 `json:"-"`
	Eval     func(x []float64) float64             `json:"-"`
}

// ConsensusADMMRequest configures multi-agent consensus optimization:
//   min_{x_1..x_N, z} sum_{i=1}^N f_i(x_i) + g(z)   s.t. x_i = z (i = 1..N)
// where g(z) implements global projection / regularization ("none", "nonnegative", "box", "simplex", "l1_ball", "l1_reg").
type ConsensusADMMRequest struct {
	Dimension        int              `json:"dimension,omitempty"`
	Agents           []ConsensusAgent `json:"agents"`
	GlobalConstraint string           `json:"global_constraint,omitempty"` // "none", "nonnegative", "box", "simplex", "l1_ball", "l1_reg"
	LowerBounds      []float64        `json:"lower_bounds,omitempty"`      // For "box"
	UpperBounds      []float64        `json:"upper_bounds,omitempty"`      // For "box"
	Radius           float64          `json:"radius,omitempty"`            // For "simplex" (default 1.0) or "l1_ball" (> 0)
	GlobalLambda1    float64          `json:"global_lambda_1,omitempty"`   // For "l1_reg" (> 0)
	Workers          int              `json:"workers,omitempty"`           // Parallel goroutines for local agent prox updates (<=1 sequential)
	Config           AAADMMConfig     `json:"config,omitempty"`
}

// ConsensusADMMResult summarizes the global consensus vector, per-agent states, and AA-ADMM convergence metrics.
type ConsensusADMMResult struct {
	NumAgents                  int         `json:"num_agents"`
	Dimension                  int         `json:"dimension"`
	Iterations                 int         `json:"iterations"`
	ConsensusZ                 []float64   `json:"consensus_z"`
	AgentX                     [][]float64 `json:"agent_x"`
	AgentDualU                 [][]float64 `json:"agent_dual_u"`
	Objective                  float64     `json:"objective"`
	PrimalResidualNorm         float64     `json:"primal_residual_norm"`
	DualResidualNorm           float64     `json:"dual_residual_norm"`
	CombinedResidualNorm       float64     `json:"combined_residual_norm"`
	MaxAgentDisagreement       float64     `json:"max_agent_disagreement"`
	FinalRho                   float64     `json:"final_rho"`
	AndersonAcceptedSteps      int         `json:"anderson_accepted_steps"`
	AndersonSafeguardFallbacks int         `json:"anderson_safeguard_fallbacks"`
	RhoAdaptations             int         `json:"rho_adaptations"`
	Converged                  bool        `json:"converged"`
}

type preparedAgent struct {
	hasCustomProx bool
	prox          func(v []float64, rho float64) []float64
	eval          func(x []float64) float64
	lsOp          *lassoElasticOp
}

type consensusOp struct {
	numAgents  int
	n          int
	agents     []preparedAgent
	globalMode string
	lower      []float64
	upper      []float64
	radius     float64
	lambda1    float64
	workers    int
}

func (op *consensusOp) dimV() int { return op.numAgents * op.n }
func (op *consensusOp) dimX() int { return op.numAgents * op.n }

func (op *consensusOp) onRhoChanged(rho float64) error {
	for i := range op.agents {
		if !op.agents[i].hasCustomProx {
			if err := op.agents[i].lsOp.onRhoChanged(rho); err != nil {
				return err
			}
		}
	}
	return nil
}

func (op *consensusOp) globalProx(vStack []float64, rho float64) []float64 {
	n := op.n
	N := op.numAgents
	invN := 1.0 / float64(N)
	vBar := make([]float64, n)
	for i := 0; i < N; i++ {
		off := i * n
		for j := 0; j < n; j++ {
			vBar[j] += vStack[off+j]
		}
	}
	for j := 0; j < n; j++ {
		vBar[j] *= invN
	}

	switch op.globalMode {
	case "", "none":
		return vBar
	case "nonnegative":
		for j := 0; j < n; j++ {
			if vBar[j] < 0 {
				vBar[j] = 0
			}
		}
		return vBar
	case "box":
		for j := 0; j < n; j++ {
			if vBar[j] < op.lower[j] {
				vBar[j] = op.lower[j]
			} else if vBar[j] > op.upper[j] {
				vBar[j] = op.upper[j]
			}
		}
		return vBar
	case "simplex":
		return projectSimplex(vBar, op.radius)
	case "l1_ball":
		return projectL1Ball(vBar, op.radius)
	case "l1_reg":
		kappa := op.lambda1 / (float64(N) * rho)
		for j := 0; j < n; j++ {
			vBar[j] = softThreshold(vBar[j], kappa)
		}
		return vBar
	default:
		return vBar
	}
}

func (op *consensusOp) evaluate(v []float64, rho, alpha float64) (stepEval, error) {
	N := op.numAgents
	n := op.n
	total := N * n

	zGlobal := op.globalProx(v, rho)
	zStack := make([]float64, total)
	for i := 0; i < N; i++ {
		copy(zStack[i*n:(i+1)*n], zGlobal)
	}

	xStack := make([]float64, total)
	updateAgent := func(i int) {
		off := i * n
		wi := make([]float64, n)
		for j := 0; j < n; j++ {
			wi[j] = 2.0*zGlobal[j] - v[off+j]
		}
		var xi []float64
		if op.agents[i].hasCustomProx {
			xi = op.agents[i].prox(wi, rho)
		} else {
			xi = op.agents[i].lsOp.solveX(wi, rho)
		}
		copy(xStack[off:off+n], xi)
	}

	if op.workers <= 1 || N == 1 {
		for i := 0; i < N; i++ {
			updateAgent(i)
		}
	} else {
		workers := op.workers
		if workers > N {
			workers = N
		}
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			wID := w
			go func() {
				defer wg.Done()
				for i := wID; i < N; i += workers {
					updateAgent(i)
				}
			}()
		}
		wg.Wait()
	}

	gv := make([]float64, total)
	fv := make([]float64, total)
	for k := 0; k < total; k++ {
		diff := xStack[k] - zStack[k]
		fvk := alpha * diff
		fv[k] = fvk
		gv[k] = v[k] + fvk
	}

	zNextGlobal := op.globalProx(gv, rho)
	zNext := make([]float64, total)
	uNext := make([]float64, total)
	var rSq, sSq, xSq, zNextSq, uSq float64

	for i := 0; i < N; i++ {
		off := i * n
		for j := 0; j < n; j++ {
			k := off + j
			zn := zNextGlobal[j]
			un := gv[k] - zn
			zNext[k] = zn
			uNext[k] = un

			diff := xStack[k] - zGlobal[j]
			rk := xStack[k] - zn
			sk := rho * (zn - zGlobal[j] - (alpha-1.0)*diff)
			rSq += rk * rk
			sSq += sk * sk
			xSq += xStack[k] * xStack[k]
			zNextSq += zn * zn
			yk := rho * un
			uSq += yk * yk
		}
	}

	return stepEval{
		v:         cloneSlice(v),
		z:         zStack,
		x:         xStack,
		gv:        gv,
		fv:        fv,
		zNext:     zNext,
		uNext:     uNext,
		rNorm:     math.Sqrt(rSq),
		sNorm:     math.Sqrt(sSq),
		rCombSq:   rho*rSq + sSq/rho,
		cxNorm:    math.Sqrt(xSq),
		zNextNorm: math.Sqrt(zNextSq),
		ctyNorm:   math.Sqrt(uSq),
	}, nil
}

// SolveConsensusADMM solves distributed consensus problems min sum_{i=1}^N f_i(x_i) + g(z) s.t. x_i = z
// with parallelizable local proximal updates and simplex/box/L1/nonnegative global projections.
func SolveConsensusADMM(req ConsensusADMMRequest) (ConsensusADMMResult, error) {
	N := len(req.Agents)
	if N == 0 {
		return ConsensusADMMResult{}, fmt.Errorf("%w: consensus requires >= 1 agent", ErrInvalidADMMInput)
	}
	n := req.Dimension
	if n <= 0 {
		for _, ag := range req.Agents {
			if len(ag.A) > 0 && len(ag.A[0]) > 0 {
				n = len(ag.A[0])
				break
			}
		}
	}
	if n <= 0 {
		return ConsensusADMMResult{}, fmt.Errorf("%w: positive Dimension is required when using custom Prox agents", ErrInvalidADMMInput)
	}

	mode := strings.ToLower(strings.TrimSpace(req.GlobalConstraint))
	switch mode {
	case "", "none", "nonnegative", "simplex", "l1_ball", "l1_reg", "box":
	default:
		return ConsensusADMMResult{}, fmt.Errorf("%w: unsupported global_constraint %q", ErrInvalidADMMInput, req.GlobalConstraint)
	}

	lower := make([]float64, n)
	upper := make([]float64, n)
	if mode == "box" {
		if len(req.LowerBounds) != n || len(req.UpperBounds) != n {
			return ConsensusADMMResult{}, fmt.Errorf("%w: box constraint requires LowerBounds and UpperBounds of length %d", ErrInvalidADMMInput, n)
		}
		for j := 0; j < n; j++ {
			if req.LowerBounds[j] > req.UpperBounds[j] {
				return ConsensusADMMResult{}, fmt.Errorf("%w: LowerBounds[%d] > UpperBounds[%d]", ErrInvalidADMMInput, j, j)
			}
			lower[j] = req.LowerBounds[j]
			upper[j] = req.UpperBounds[j]
		}
	}
	radius := req.Radius
	if mode == "simplex" && radius <= 0 {
		radius = 1.0
	}
	if mode == "l1_ball" && radius <= 0 {
		return ConsensusADMMResult{}, fmt.Errorf("%w: l1_ball requires Radius > 0", ErrInvalidADMMInput)
	}
	if mode == "l1_reg" && req.GlobalLambda1 < 0 {
		return ConsensusADMMResult{}, fmt.Errorf("%w: l1_reg requires GlobalLambda1 >= 0", ErrInvalidADMMInput)
	}

	prep := make([]preparedAgent, N)
	for i, ag := range req.Agents {
		if ag.Prox != nil {
			prep[i] = preparedAgent{
				hasCustomProx: true,
				prox:          ag.Prox,
				eval:          ag.Eval,
			}
			continue
		}
		mi := len(ag.A)
		if mi == 0 || mi != len(ag.B) {
			return ConsensusADMMResult{}, fmt.Errorf("%w: agent %d requires Prox or valid (A, B)", ErrInvalidADMMInput, i)
		}
		for r := 0; r < mi; r++ {
			if len(ag.A[r]) != n {
				return ConsensusADMMResult{}, fmt.Errorf("%w: agent %d matrix A column mismatch", ErrInvalidADMMInput, i)
			}
		}
		atb := make([]float64, n)
		for r := 0; r < mi; r++ {
			for j := 0; j < n; j++ {
				atb[j] += ag.A[r][j] * ag.B[r]
			}
		}
		useWB := mi < n
		ls := &lassoElasticOp{
			m:           mi,
			n:           n,
			A:           ag.A,
			b:           ag.B,
			lambda2:     ag.L2Weight,
			atb:         atb,
			useWoodbury: useWB,
		}
		if useWB {
			aat := make([][]float64, mi)
			for r := 0; r < mi; r++ {
				aat[r] = make([]float64, mi)
			}
			for r := 0; r < mi; r++ {
				for c := r; c < mi; c++ {
					v := dotVec(ag.A[r], ag.A[c])
					aat[r][c] = v
					aat[c][r] = v
				}
			}
			ls.aat = aat
		} else {
			ata := make([][]float64, n)
			for r := 0; r < n; r++ {
				ata[r] = make([]float64, n)
			}
			for r := 0; r < mi; r++ {
				row := ag.A[r]
				for c1 := 0; c1 < n; c1++ {
					for c2 := c1; c2 < n; c2++ {
						ata[c1][c2] += row[c1] * row[c2]
					}
				}
			}
			for c1 := 0; c1 < n; c1++ {
				for c2 := 0; c2 < c1; c2++ {
					ata[c1][c2] = ata[c2][c1]
				}
			}
			ls.ata = ata
		}
		agentCopy := ag
		prep[i] = preparedAgent{
			hasCustomProx: false,
			lsOp:          ls,
			eval: func(x []float64) float64 {
				val := 0.0
				for r := 0; r < len(agentCopy.A); r++ {
					d := dotVec(agentCopy.A[r], x) - agentCopy.B[r]
					val += 0.5 * d * d
				}
				if agentCopy.L2Weight > 0 {
					val += 0.5 * agentCopy.L2Weight * dotVec(x, x)
				}
				return val
			},
		}
	}

	op := &consensusOp{
		numAgents:  N,
		n:          n,
		agents:     prep,
		globalMode: mode,
		lower:      lower,
		upper:      upper,
		radius:     radius,
		lambda1:    req.GlobalLambda1,
		workers:    req.Workers,
	}

	summary, err := runSafeguardedAAADMM(op, req.Config)
	if err != nil {
		return ConsensusADMMResult{}, err
	}

	zSol := cloneSlice(summary.last.zNext[:n])
	agentX := make([][]float64, N)
	agentU := make([][]float64, N)
	maxDisagree := 0.0
	for i := 0; i < N; i++ {
		off := i * n
		agentX[i] = cloneSlice(summary.last.x[off : off+n])
		agentU[i] = cloneSlice(summary.last.uNext[off : off+n])
		for j := 0; j < n; j++ {
			d := math.Abs(agentX[i][j] - zSol[j])
			if d > maxDisagree {
				maxDisagree = d
			}
		}
	}

	obj := 0.0
	for i := 0; i < N; i++ {
		if prep[i].eval != nil {
			obj += prep[i].eval(zSol)
		}
	}
	if mode == "l1_reg" {
		for j := 0; j < n; j++ {
			obj += req.GlobalLambda1 * math.Abs(zSol[j])
		}
	}

	return ConsensusADMMResult{
		NumAgents:                  N,
		Dimension:                  n,
		Iterations:                 summary.iterations,
		ConsensusZ:                 zSol,
		AgentX:                     agentX,
		AgentDualU:                 agentU,
		Objective:                  obj,
		PrimalResidualNorm:         summary.last.rNorm,
		DualResidualNorm:           summary.last.sNorm,
		CombinedResidualNorm:       math.Sqrt(summary.last.rCombSq),
		MaxAgentDisagreement:       maxDisagree,
		FinalRho:                   summary.finalRho,
		AndersonAcceptedSteps:      summary.aaAccepted,
		AndersonSafeguardFallbacks: summary.aaFallbacks,
		RhoAdaptations:             summary.rhoAdapts,
		Converged:                  summary.converged,
	}, nil
}

// ============================================================================
// 3. SolveQPBoxADMM (OSQP-Style Splitting)
// ============================================================================

// QPBoxADMMRequest configures OSQP-style convex quadratic programming:
//   min_x  0.5 * x^T P x + q^T x   s.t.   l <= A x <= u
// Supports P >= 0 (PSD or SPD), equality rows (l_i == u_i), and one-sided bounds (-Inf / +Inf).
type QPBoxADMMRequest struct {
	P      [][]float64  `json:"p"`
	Q      []float64    `json:"q"`
	A      [][]float64  `json:"a,omitempty"` // m x n; defaults to I_n if nil
	Lower  []float64    `json:"lower"`
	Upper  []float64    `json:"upper"`
	Sigma  float64      `json:"sigma,omitempty"` // Optional OSQP primal regularization >= 0 (auto 1e-6 if P + rho A^T A is singular)
	Config AAADMMConfig `json:"config,omitempty"`
}

// QPBoxADMMResult reports primal/dual solutions, KKT optimality certificates, and AA-ADMM telemetry.
type QPBoxADMMResult struct {
	Dimension                  int       `json:"dimension"`
	NumConstraints             int       `json:"num_constraints"`
	Iterations                 int       `json:"iterations"`
	X                          []float64 `json:"x"`
	Z                          []float64 `json:"z"`
	DualY                      []float64 `json:"dual_y"`
	Objective                  float64   `json:"objective"`
	PrimalResidualNorm         float64   `json:"primal_residual_norm"`
	DualResidualNorm           float64   `json:"dual_residual_norm"`
	CombinedResidualNorm       float64   `json:"combined_residual_norm"`
	KKTStationarityNorm        float64   `json:"kkt_stationarity_norm"`
	BoundViolationInf          float64   `json:"bound_violation_inf"`
	ComplementarityInf         float64   `json:"complementarity_inf"`
	FinalRho                   float64   `json:"final_rho"`
	AndersonAcceptedSteps      int       `json:"anderson_accepted_steps"`
	AndersonSafeguardFallbacks int       `json:"anderson_safeguard_fallbacks"`
	RhoAdaptations             int       `json:"rho_adaptations"`
	CholeskyFactorizations     int       `json:"cholesky_factorizations"`
	Converged                  bool      `json:"converged"`
	KKTVerified                bool      `json:"kkt_verified"`
}

type qpBoxOp struct {
	n, m      int
	P         [][]float64
	q         []float64
	A         [][]float64
	ata       [][]float64
	lower     []float64
	upper     []float64
	sigma     float64
	useSigma  bool
	chol      [][]float64
	cholCount int
}

func (op *qpBoxOp) dimV() int {
	if op.useSigma {
		return op.m + op.n
	}
	return op.m
}

func (op *qpBoxOp) dimX() int { return op.n }

func (op *qpBoxOp) onRhoChanged(rho float64) error {
	mat := make([][]float64, op.n)
	for i := 0; i < op.n; i++ {
		mat[i] = make([]float64, op.n)
		for j := 0; j < op.n; j++ {
			mat[i][j] = op.P[i][j] + rho*op.ata[i][j]
		}
		if op.useSigma {
			mat[i][i] += op.sigma
		}
	}
	l, err := choleskyFactorize(mat)
	if err != nil && !op.useSigma {
		// Automatically fall back to OSQP sigma > 0 regularization if P + rho A^T A is only PSD.
		op.useSigma = true
		if op.sigma <= 0 {
			op.sigma = 1e-6
		}
		for i := 0; i < op.n; i++ {
			mat[i][i] += op.sigma
		}
		l, err = choleskyFactorize(mat)
	}
	if err != nil {
		return err
	}
	op.chol = l
	op.cholCount++
	return nil
}

func (op *qpBoxOp) clipBox(val float64, idx int) float64 {
	if val < op.lower[idx] {
		return op.lower[idx]
	}
	if val > op.upper[idx] {
		return op.upper[idx]
	}
	return val
}

func (op *qpBoxOp) evaluate(v []float64, rho, alpha float64) (stepEval, error) {
	m, n := op.m, op.n
	dv := len(v)

	zA := make([]float64, m)
	wA := make([]float64, m)
	for i := 0; i < m; i++ {
		zi := op.clipBox(v[i], i)
		zA[i] = zi
		wA[i] = 2.0*zi - v[i]
	}

	rhs := make([]float64, n)
	for j := 0; j < n; j++ {
		atw := 0.0
		for i := 0; i < m; i++ {
			atw += op.A[i][j] * wA[i]
		}
		rhs[j] = -op.q[j] + rho*atw
		if op.useSigma && dv == m+n {
			rhs[j] += op.sigma * v[m+j]
		}
	}

	x := choleskySolve(op.chol, rhs)
	ax := make([]float64, m)
	for i := 0; i < m; i++ {
		ax[i] = dotVec(op.A[i], x)
	}

	gv := make([]float64, dv)
	fv := make([]float64, dv)
	zNext := make([]float64, dv)
	uNext := make([]float64, dv)
	zStack := make([]float64, dv)

	var rSq, axSq, zNextSq float64
	sA := make([]float64, m)
	yA := make([]float64, m)

	for i := 0; i < m; i++ {
		zStack[i] = zA[i]
		diff := ax[i] - zA[i]
		fvi := alpha * diff
		gvi := v[i] + fvi
		zni := op.clipBox(gvi, i)
		uni := gvi - zni

		fv[i] = fvi
		gv[i] = gvi
		zNext[i] = zni
		uNext[i] = uni

		ri := ax[i] - zni
		rSq += ri * ri
		axSq += ax[i] * ax[i]
		zNextSq += zni * zni
		sA[i] = rho * (zni - zA[i] - (alpha-1.0)*diff)
		yA[i] = rho * uni
	}

	if op.useSigma && dv == m+n {
		for j := 0; j < n; j++ {
			vx := v[m+j]
			zStack[m+j] = vx
			diff := x[j] - vx
			fvj := alpha * diff
			gvj := vx + fvj
			fv[m+j] = fvj
			gv[m+j] = gvj
			zNext[m+j] = gvj // prox of 0 is identity, so u_x == 0
			uNext[m+j] = 0
			rj := x[j] - gvj
			rSq += rj * rj
		}
	}

	var sSq, ctySq float64
	for j := 0; j < n; j++ {
		sj := 0.0
		yj := 0.0
		for i := 0; i < m; i++ {
			sj += op.A[i][j] * sA[i]
			yj += op.A[i][j] * yA[i]
		}
		if op.useSigma && dv == m+n {
			sj += op.sigma * (zNext[m+j] - v[m+j] - (alpha-1.0)*(x[j]-v[m+j]))
		}
		sSq += sj * sj
		ctySq += yj * yj
	}

	return stepEval{
		v:         cloneSlice(v),
		z:         zStack,
		x:         x,
		gv:        gv,
		fv:        fv,
		zNext:     zNext,
		uNext:     uNext,
		rNorm:     math.Sqrt(rSq),
		sNorm:     math.Sqrt(sSq),
		rCombSq:   rho*rSq + sSq/rho,
		cxNorm:    math.Sqrt(axSq),
		zNextNorm: math.Sqrt(zNextSq),
		ctyNorm:   math.Sqrt(ctySq),
	}, nil
}

// SolveQPBoxADMM solves min_x 0.5*x^T P x + q^T x s.t. l <= A x <= u via OSQP-style variable splitting
// accelerated by safeguarded Type-II Anderson Acceleration and Boyd residual balancing.
func SolveQPBoxADMM(req QPBoxADMMRequest) (QPBoxADMMResult, error) {
	n := len(req.P)
	if n == 0 || len(req.Q) != n {
		return QPBoxADMMResult{}, fmt.Errorf("%w: P must be non-empty n x n matching len(Q)", ErrInvalidADMMInput)
	}
	for i := 0; i < n; i++ {
		if len(req.P[i]) != n {
			return QPBoxADMMResult{}, fmt.Errorf("%w: P is not square at row %d", ErrInvalidADMMInput, i)
		}
	}
	A := req.A
	if len(A) == 0 {
		if len(req.Lower) != n || len(req.Upper) != n {
			return QPBoxADMMResult{}, fmt.Errorf("%w: when A is nil, Lower and Upper must have length n=%d", ErrInvalidADMMInput, n)
		}
		A = make([][]float64, n)
		for i := 0; i < n; i++ {
			A[i] = make([]float64, n)
			A[i][i] = 1.0
		}
	}
	m := len(A)
	if len(req.Lower) != m || len(req.Upper) != m {
		return QPBoxADMMResult{}, fmt.Errorf("%w: Lower/Upper length must match rows of A (%d)", ErrInvalidADMMInput, m)
	}
	for i := 0; i < m; i++ {
		if len(A[i]) != n {
			return QPBoxADMMResult{}, fmt.Errorf("%w: ragged matrix A at row %d", ErrInvalidADMMInput, i)
		}
		if req.Lower[i] > req.Upper[i] {
			return QPBoxADMMResult{}, fmt.Errorf("%w: Lower[%d] > Upper[%d]", ErrInvalidADMMInput, i, i)
		}
	}
	if req.Sigma < 0 || math.IsNaN(req.Sigma) {
		return QPBoxADMMResult{}, fmt.Errorf("%w: sigma must be >= 0", ErrInvalidADMMInput)
	}

	// Symmetrize P and precompute A^T A.
	pSym := make([][]float64, n)
	ata := make([][]float64, n)
	for i := 0; i < n; i++ {
		pSym[i] = make([]float64, n)
		ata[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			pSym[i][j] = 0.5 * (req.P[i][j] + req.P[j][i])
		}
	}
	for r := 0; r < m; r++ {
		row := A[r]
		for i := 0; i < n; i++ {
			ri := row[i]
			for j := i; j < n; j++ {
				ata[i][j] += ri * row[j]
			}
		}
	}
	for i := 0; i < n; i++ {
		for j := 0; j < i; j++ {
			ata[i][j] = ata[j][i]
		}
	}

	cfg := normalizeAAConfig(req.Config)
	useSigma := req.Sigma > 0
	sigma := req.Sigma
	if !useSigma {
		// Probe Cholesky at initial rho to know upfront whether OSQP sigma splitting is needed.
		probe := make([][]float64, n)
		for i := 0; i < n; i++ {
			probe[i] = make([]float64, n)
			for j := 0; j < n; j++ {
				probe[i][j] = pSym[i][j] + cfg.Rho*ata[i][j]
			}
		}
		if _, err := choleskyFactorize(probe); err != nil {
			useSigma = true
			sigma = 1e-6
		}
	}

	op := &qpBoxOp{
		n:        n,
		m:        m,
		P:        pSym,
		q:        req.Q,
		A:        A,
		ata:      ata,
		lower:    req.Lower,
		upper:    req.Upper,
		sigma:    sigma,
		useSigma: useSigma,
	}

	summary, err := runSafeguardedAAADMM(op, req.Config)
	if err != nil {
		return QPBoxADMMResult{}, err
	}

	xSol := summary.last.x
	zSol := cloneSlice(summary.last.zNext[:m])
	ySol := make([]float64, m)
	for i := 0; i < m; i++ {
		ySol[i] = summary.finalRho * summary.last.uNext[i]
	}

	// Compute objective 0.5 x^T P x + q^T x and exact KKT residuals.
	obj := dotVec(req.Q, xSol)
	px := make([]float64, n)
	for i := 0; i < n; i++ {
		px[i] = dotVec(pSym[i], xSol)
		obj += 0.5 * xSol[i] * px[i]
	}

	statSq := 0.0
	for j := 0; j < n; j++ {
		aty := 0.0
		for i := 0; i < m; i++ {
			aty += A[i][j] * ySol[i]
		}
		g := px[j] + req.Q[j] + aty
		statSq += g * g
	}
	statNorm := math.Sqrt(statSq)

	boundViol := 0.0
	compInf := 0.0
	for i := 0; i < m; i++ {
		axi := dotVec(A[i], xSol)
		if axi < req.Lower[i] {
			if v := req.Lower[i] - axi; v > boundViol {
				boundViol = v
			}
		}
		if axi > req.Upper[i] {
			if v := axi - req.Upper[i]; v > boundViol {
				boundViol = v
			}
		}
		// Normal cone complementarity: y_i > 0 => z_i == u_i; y_i < 0 => z_i == l_i.
		if ySol[i] > 1e-12 && !math.IsInf(req.Upper[i], 1) {
			if c := math.Abs(ySol[i] * (axi - req.Upper[i])); c > compInf {
				compInf = c
			}
		} else if ySol[i] < -1e-12 && !math.IsInf(req.Lower[i], -1) {
			if c := math.Abs(ySol[i] * (axi - req.Lower[i])); c > compInf {
				compInf = c
			}
		}
	}

	tol := math.Max(1e-6, 100.0*cfg.AbsTol)
	kktOK := statNorm <= tol && boundViol <= tol && compInf <= tol

	return QPBoxADMMResult{
		Dimension:                  n,
		NumConstraints:             m,
		Iterations:                 summary.iterations,
		X:                          xSol,
		Z:                          zSol,
		DualY:                      ySol,
		Objective:                  obj,
		PrimalResidualNorm:         summary.last.rNorm,
		DualResidualNorm:           summary.last.sNorm,
		CombinedResidualNorm:       math.Sqrt(summary.last.rCombSq),
		KKTStationarityNorm:        statNorm,
		BoundViolationInf:          boundViol,
		ComplementarityInf:         compInf,
		FinalRho:                   summary.finalRho,
		AndersonAcceptedSteps:      summary.aaAccepted,
		AndersonSafeguardFallbacks: summary.aaFallbacks,
		RhoAdaptations:             summary.rhoAdapts,
		CholeskyFactorizations:     op.cholCount,
		Converged:                  summary.converged,
		KKTVerified:                kktOK,
	}, nil
}

// ============================================================================
// Linear Algebra & Euclidean Projection Primitives
// ============================================================================

func choleskyFactorize(a [][]float64) ([][]float64, error) {
	n := len(a)
	l := make([][]float64, n)
	for i := 0; i < n; i++ {
		l[i] = make([]float64, n)
		for j := 0; j <= i; j++ {
			sum := a[i][j]
			for k := 0; k < j; k++ {
				sum -= l[i][k] * l[j][k]
			}
			if i == j {
				if sum <= 1e-15 || math.IsNaN(sum) || math.IsInf(sum, 0) {
					return nil, errors.New("admm: matrix is not strictly symmetric positive definite")
				}
				l[i][j] = math.Sqrt(sum)
			} else {
				l[i][j] = sum / l[j][j]
			}
		}
	}
	return l, nil
}

func choleskySolve(l [][]float64, b []float64) []float64 {
	n := len(l)
	y := make([]float64, n)
	for i := 0; i < n; i++ {
		sum := b[i]
		li := l[i]
		for j := 0; j < i; j++ {
			sum -= li[j] * y[j]
		}
		y[i] = sum / li[i]
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		sum := y[i]
		for j := i + 1; j < n; j++ {
			sum -= l[j][i] * x[j]
		}
		x[i] = sum / l[i][i]
	}
	return x
}

// projectSimplex computes the exact Euclidean projection onto {z >= 0 : sum_j z_j = radius} (Duchi et al., 2008).
func projectSimplex(v []float64, radius float64) []float64 {
	n := len(v)
	u := cloneSlice(v)
	sort.Float64s(u)
	for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
		u[i], u[j] = u[j], u[i]
	}
	cssv := 0.0
	rhoIdx := 0
	for i := 0; i < n; i++ {
		cssv += u[i]
		if u[i]+(radius-cssv)/float64(i+1) > 0 {
			rhoIdx = i
		}
	}
	sumTop := 0.0
	for i := 0; i <= rhoIdx; i++ {
		sumTop += u[i]
	}
	theta := (sumTop - radius) / float64(rhoIdx+1)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		if val := v[i] - theta; val > 0 {
			out[i] = val
		}
	}
	return out
}

// projectL1Ball computes the exact Euclidean projection onto {z : ||z||_1 <= radius}.
func projectL1Ball(v []float64, radius float64) []float64 {
	n := len(v)
	absSum := 0.0
	absV := make([]float64, n)
	for i, x := range v {
		a := math.Abs(x)
		absV[i] = a
		absSum += a
	}
	if absSum <= radius {
		return cloneSlice(v)
	}
	w := projectSimplex(absV, radius)
	out := make([]float64, n)
	for i, x := range v {
		if x >= 0 {
			out[i] = w[i]
		} else {
			out[i] = -w[i]
		}
	}
	return out
}

func dotVec(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func cloneSlice(v []float64) []float64 {
	out := make([]float64, len(v))
	copy(out, v)
	return out
}
