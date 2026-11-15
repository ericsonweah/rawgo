package ops

import "github.com/ericsonweah/rawgo/primitives/control"

// HInfinityGameControlRequest configures continuous-time zero-sum differential game / H_infinity
// Generalized Algebraic Riccati Equation (GARE) synthesis and Bounded Real Lemma gamma* bisection.
type HInfinityGameControlRequest struct {
	Gamma          float64 `json:"gamma,omitempty"`
	GammaMin       float64 `json:"gamma_min,omitempty"`
	GammaMax       float64 `json:"gamma_max,omitempty"`
	BisectionSteps int     `json:"bisection_steps,omitempty"`
}

// HInfinityGameControlReport summarizes GARE feedback gains, closed-loop Hurwitz stability,
// RK4 minimax saddle verification, and minimal Bounded Real Lemma gamma* synthesis.
type HInfinityGameControlReport struct {
	NominalGammaGame   control.HInfinityGameAREReport          `json:"nominal_gamma_game"`
	OptimalGammaBisect control.OptimalHInfinitySynthesisReport `json:"optimal_gamma_bisect"`
	AllCertified       bool                                    `json:"all_certified"`
}

// VerifyHInfinityDifferentialGameController synthesizes a robust H_infinity / zero-sum differential
// game state-feedback controller against adversarial disturbances for an open-loop unstable plant.
func VerifyHInfinityDifferentialGameController(req HInfinityGameControlRequest) (HInfinityGameControlReport, error) {
	a := [][]float64{
		{0.0, 1.0},
		{1.5, -0.4},
	}
	b1 := [][]float64{
		{0.0},
		{1.0},
	}
	b2 := [][]float64{
		{0.3},
		{0.5},
	}
	q := [][]float64{
		{2.0, 0.0},
		{0.0, 1.0},
	}
	r := [][]float64{
		{1.0},
	}

	gamma := req.Gamma
	if !(gamma > 0) {
		gamma = 2.0
	}
	gMin := req.GammaMin
	if !(gMin > 0) {
		gMin = 0.1
	}
	gMax := req.GammaMax
	if !(gMax > gMin) {
		gMax = 4.0
	}
	steps := req.BisectionSteps
	if steps <= 0 {
		steps = 28
	}

	gameRep, err := control.SolveHInfinityGameARE(a, b1, b2, q, r, gamma)
	if err != nil {
		return HInfinityGameControlReport{}, err
	}
	optRep, err := control.SynthesizeOptimalHInfinityGamma(a, b1, b2, q, r, gMin, gMax, steps)
	if err != nil {
		return HInfinityGameControlReport{}, err
	}

	allOK := gameRep.GAREResidualVerified &&
		gameRep.PositiveSemiDefiniteVerified &&
		gameRep.NominalHurwitzVerified &&
		gameRep.WorstCaseHurwitzVerified &&
		gameRep.SaddlePointInequalityVerified &&
		optRep.BoundedRealThresholdVerified

	return HInfinityGameControlReport{
		NominalGammaGame:   gameRep,
		OptimalGammaBisect: optRep,
		AllCertified:       allOK,
	}, nil
}
