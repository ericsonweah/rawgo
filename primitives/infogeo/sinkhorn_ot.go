package infogeo

import (
	"fmt"
	"math"
)

// InfoGeoSinkhornOTReport summarizes an Entropic-Regularized Sinkhorn Optimal Transport solve in primitives/infogeo.
type InfoGeoSinkhornOTReport struct {
	Rows                     int         `json:"rows"`
	Cols                     int         `json:"cols"`
	Epsilon                  float64     `json:"epsilon"`
	Iterations               int         `json:"iterations"`
	CouplingPlan             [][]float64 `json:"coupling_plan"`
	SharpTransportCost       float64     `json:"sharp_transport_cost"`
	EntropicPrimalObjective  float64     `json:"entropic_primal_objective"`
	KantorovichDualObjective float64     `json:"kantorovich_dual_objective"`
	DualityGap               float64     `json:"duality_gap"`
	RowColMarginalsVerified  bool        `json:"row_col_marginals_verified"`
	StrongDualityGapVerified bool        `json:"strong_duality_gap_verified"`
}

func infogeoLogSumExp(vals []float64) float64 {
	maxV := math.Inf(-1)
	for _, v := range vals {
		if v > maxV {
			maxV = v
		}
	}
	sum := 0.0
	for _, v := range vals {
		sum += math.Exp(v - maxV)
	}
	return maxV + math.Log(sum)
}

// ComputeEntropicSinkhornTransport solves entropic-regularized optimal transport inside primitives/infogeo
// via log-domain stabilized Sinkhorn-Knopp dual updates.
func ComputeEntropicSinkhornTransport(source, target []float64, cost [][]float64, epsilon float64, maxIterations int) (InfoGeoSinkhornOTReport, error) {
	m := len(source)
	n := len(target)
	if m == 0 || n == 0 || len(cost) != m {
		return InfoGeoSinkhornOTReport{}, fmt.Errorf("infogeo: invalid Sinkhorn marginals or cost matrix")
	}
	r := make([]float64, m)
	c := make([]float64, n)
	rSum, cSum := 0.0, 0.0
	for i, x := range source {
		if x < 0 {
			return InfoGeoSinkhornOTReport{}, fmt.Errorf("infogeo: negative source entry")
		}
		r[i] = math.Max(x, 1e-15)
		rSum += r[i]
	}
	for j, x := range target {
		if x < 0 {
			return InfoGeoSinkhornOTReport{}, fmt.Errorf("infogeo: negative target entry")
		}
		c[j] = math.Max(x, 1e-15)
		cSum += c[j]
	}
	for i := range r {
		r[i] /= rSum
	}
	for j := range c {
		c[j] /= cSum
	}
	for i := 0; i < m; i++ {
		if len(cost[i]) != n {
			return InfoGeoSinkhornOTReport{}, fmt.Errorf("infogeo: ragged cost matrix")
		}
	}
	if epsilon <= 0 {
		epsilon = 0.05
	}
	if maxIterations <= 0 {
		maxIterations = 500
	}

	f := make([]float64, m)
	g := make([]float64, n)
	logR := make([]float64, m)
	logC := make([]float64, n)
	for i := 0; i < m; i++ {
		logR[i] = math.Log(r[i])
	}
	for j := 0; j < n; j++ {
		logC[j] = math.Log(c[j])
	}

	bufN := make([]float64, n)
	bufM := make([]float64, m)
	iters := 0
	for iter := 1; iter <= maxIterations; iter++ {
		iters = iter
		maxDiff := 0.0
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				bufN[j] = logC[j] + (g[j]-cost[i][j])/epsilon
			}
			nfi := -epsilon * infogeoLogSumExp(bufN)
			if d := math.Abs(nfi - f[i]); d > maxDiff {
				maxDiff = d
			}
			f[i] = nfi
		}
		for j := 0; j < n; j++ {
			for i := 0; i < m; i++ {
				bufM[i] = logR[i] + (f[i]-cost[i][j])/epsilon
			}
			ngj := -epsilon * infogeoLogSumExp(bufM)
			if d := math.Abs(ngj - g[j]); d > maxDiff {
				maxDiff = d
			}
			g[j] = ngj
		}
		if maxDiff <= 1e-10 {
			break
		}
	}

	P := make([][]float64, m)
	rowSums := make([]float64, m)
	colSums := make([]float64, n)
	sharp := 0.0
	kl := 0.0
	mass := 0.0
	for i := 0; i < m; i++ {
		P[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			pij := r[i] * c[j] * math.Exp((f[i]+g[j]-cost[i][j])/epsilon)
			P[i][j] = pij
			rowSums[i] += pij
			colSums[j] += pij
			mass += pij
			sharp += pij * cost[i][j]
			if pij > 0 {
				kl += pij * (math.Log(pij/(r[i]*c[j])) - 1.0)
			}
		}
	}

	primal := sharp + epsilon*kl
	dual := -epsilon * mass
	for i := 0; i < m; i++ {
		dual += f[i] * r[i]
	}
	for j := 0; j < n; j++ {
		dual += g[j] * c[j]
	}
	gap := math.Abs(primal - dual)

	rErr, cErr := 0.0, 0.0
	for i := 0; i < m; i++ {
		rErr += math.Abs(rowSums[i] - r[i])
	}
	for j := 0; j < n; j++ {
		cErr += math.Abs(colSums[j] - c[j])
	}

	return InfoGeoSinkhornOTReport{
		Rows:                     m,
		Cols:                     n,
		Epsilon:                  epsilon,
		Iterations:               iters,
		CouplingPlan:             P,
		SharpTransportCost:       sharp,
		EntropicPrimalObjective:  primal,
		KantorovichDualObjective: dual,
		DualityGap:               gap,
		RowColMarginalsVerified:  rErr <= 1e-6 && cErr <= 1e-6,
		StrongDualityGapVerified: gap <= 1e-6,
	}, nil
}
