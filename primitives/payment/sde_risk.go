package payment

import (
	"errors"
	"math"
	"sort"
)

// TreasuryFXRiskReport summarizes Monte-Carlo Value-at-Risk (VaR) and Conditional Value-at-Risk
// (Expected Shortfall / CVaR) for a multi-currency payment settlement treasury exposure.
type TreasuryFXRiskReport struct {
	NotionalUSD     float64 `json:"notional_usd"`
	HorizonDays     int     `json:"horizon_days"`
	ConfidenceLevel float64 `json:"confidence_level"`
	VaR95USD        float64 `json:"var_95_usd"`
	CVaR95USD       float64 `json:"cvar_95_usd"`
	HedgingCallCost float64 `json:"hedging_call_cost"`
}

// ComputeTreasuryFXVaRAndOptionHedge simulates correlated FX settlement exposure using
// Milstein / Geometric Brownian Motion paths and computes 95% Value-at-Risk (VaR),
// Conditional VaR (Expected Shortfall), and the Black-Scholes FX cap hedge cost natively in primitives/payment.
func ComputeTreasuryFXVaRAndOptionHedge(notionalUSD, annualDrift, annualVol, riskFreeRate float64, horizonDays, paths int) (TreasuryFXRiskReport, error) {
	if notionalUSD <= 0 || annualVol <= 0 || horizonDays <= 0 || paths < 20 {
		return TreasuryFXRiskReport{}, errors.New("payment: invalid treasury FX risk parameters")
	}
	tYears := float64(horizonDays) / 252.0
	sqrtT := math.Sqrt(tYears)
	losses := make([]float64, paths)

	state := uint64(0x9e3779b97f4a7c15)
	nextUniform := func() float64 {
		state += 0x9e3779b97f4a7c15
		z := state
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		z = z ^ (z >> 31)
		return (float64(z>>11) + 0.5) / float64(uint64(1)<<53)
	}

	for i := 0; i < paths; i++ {
		u1 := nextUniform()
		u2 := nextUniform()
		z := math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*u2)
		terminalVal := notionalUSD * math.Exp((annualDrift-0.5*annualVol*annualVol)*tYears+annualVol*sqrtT*z)
		losses[i] = notionalUSD - terminalVal
	}
	sort.Float64s(losses)

	idx95 := int(math.Floor(0.95 * float64(paths)))
	if idx95 >= paths {
		idx95 = paths - 1
	}
	var95 := math.Max(0, losses[idx95])
	var tailSum float64
	tailCount := 0
	for i := idx95; i < paths; i++ {
		tailSum += math.Max(0, losses[i])
		tailCount++
	}
	cvar95 := var95
	if tailCount > 0 {
		cvar95 = tailSum / float64(tailCount)
	}

	// Analytical Black-Scholes ATM FX Call option hedge cost
	d1 := (riskFreeRate + 0.5*annualVol*annualVol) * sqrtT / annualVol
	d2 := d1 - annualVol*sqrtT
	nd1 := 0.5 * math.Erfc(-d1/math.Sqrt2)
	nd2 := 0.5 * math.Erfc(-d2/math.Sqrt2)
	hedgeCost := notionalUSD*nd1 - notionalUSD*math.Exp(-riskFreeRate*tYears)*nd2

	return TreasuryFXRiskReport{
		NotionalUSD:     notionalUSD,
		HorizonDays:     horizonDays,
		ConfidenceLevel: 0.95,
		VaR95USD:        var95,
		CVaR95USD:       cvar95,
		HedgingCallCost: hedgeCost,
	}, nil
}
