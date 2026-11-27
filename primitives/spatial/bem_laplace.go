package spatial

import (
	"fmt"
	"math"
)

// SpatialBEMLaplaceReport summarizes a 2D Boundary Element Method Laplace potential solve in primitives/spatial.
type SpatialBEMLaplaceReport struct {
	NumPanels          int     `json:"num_panels"`
	Radius             float64 `json:"radius"`
	CenterPotential    float64 `json:"center_potential"`
	ExactCenterPot     float64 `json:"exact_center_pot"`
	InteriorL2Error    float64 `json:"interior_l2_error"`
	NetBoundaryFlux    float64 `json:"net_boundary_flux"`
	GaussFluxConserved bool    `json:"gauss_flux_conserved"`
}

// SolveSpatialLaplaceBEM2D solves the 2D Laplace boundary integral equation H u = G q on a circular
// boundary of `numPanels` constant elements using analytical weakly-singular diagonal integrals.
// Self-contained inside primitives/spatial (zero sibling imports).
func SolveSpatialLaplaceBEM2D(numPanels int, radius float64) (SpatialBEMLaplaceReport, error) {
	if numPanels < 8 || radius <= 0 {
		return SpatialBEMLaplaceReport{}, fmt.Errorf("spatial: numPanels >= 8 and radius > 0 required")
	}
	glN := [4]float64{-0.8611363115940526, -0.3399810435848563, 0.3399810435848563, 0.8611363115940526}
	glW := [4]float64{0.3478548451374538, 0.6521451548625461, 0.6521451548625461, 0.3478548451374538}
	exactU := func(x, y float64) float64 {
		return (x*x - y*y) + 2.0*x*y + 3.0*x - y + 1.0
	}

	type p2 struct{ x, y float64 }
	start := make([]p2, numPanels)
	end := make([]p2, numPanels)
	mid := make([]p2, numPanels)
	norm := make([]p2, numPanels)
	lengths := make([]float64, numPanels)
	uBC := make([]float64, numPanels)

	for i := 0; i < numPanels; i++ {
		t0 := 2.0 * math.Pi * float64(i) / float64(numPanels)
		t1 := 2.0 * math.Pi * float64(i+1) / float64(numPanels)
		start[i] = p2{radius * math.Cos(t0), radius * math.Sin(t0)}
		end[i] = p2{radius * math.Cos(t1), radius * math.Sin(t1)}
		dx := end[i].x - start[i].x
		dy := end[i].y - start[i].y
		L := math.Hypot(dx, dy)
		lengths[i] = L
		mid[i] = p2{0.5 * (start[i].x + end[i].x), 0.5 * (start[i].y + end[i].y)}
		norm[i] = p2{dy / L, -dx / L}
		uBC[i] = exactU(mid[i].x, mid[i].y)
	}

	G := make([][]float64, numPanels)
	H := make([][]float64, numPanels)
	inv2Pi := 1.0 / (2.0 * math.Pi)
	for i := 0; i < numPanels; i++ {
		G[i] = make([]float64, numPanels)
		H[i] = make([]float64, numPanels)
		var offDiagH float64
		for j := 0; j < numPanels; j++ {
			Lj := lengths[j]
			if i == j {
				G[i][i] = Lj * inv2Pi * (1.0 - math.Log(0.5*Lj))
				continue
			}
			var gS, hS float64
			for q := 0; q < 4; q++ {
				s0 := 0.5 * (1.0 - glN[q])
				s1 := 0.5 * (1.0 + glN[q])
				yx := s0*start[j].x + s1*end[j].x
				yy := s0*start[j].y + s1*end[j].y
				rx := yx - mid[i].x
				ry := yy - mid[i].y
				r2 := rx*rx + ry*ry
				r := math.Sqrt(r2)
				gS += glW[q] * (-inv2Pi * math.Log(r))
				hS += glW[q] * (-inv2Pi * (rx*norm[j].x + ry*norm[j].y) / r2)
			}
			G[i][j] = 0.5 * Lj * gS
			H[i][j] = 0.5 * Lj * hS
			offDiagH += H[i][j]
		}
		H[i][i] = -offDiagH
	}

	aug := make([][]float64, numPanels)
	for i := 0; i < numPanels; i++ {
		aug[i] = make([]float64, numPanels+1)
		copy(aug[i][:numPanels], G[i])
		var rhs float64
		for j := 0; j < numPanels; j++ {
			rhs += H[i][j] * uBC[j]
		}
		aug[i][numPanels] = rhs
	}
	for col := 0; col < numPanels; col++ {
		piv := col
		for r := col + 1; r < numPanels; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		for j := col; j <= numPanels; j++ {
			aug[col][j] /= div
		}
		for r := 0; r < numPanels; r++ {
			if r != col {
				f := aug[r][col]
				for j := col; j <= numPanels; j++ {
					aug[r][j] -= f * aug[col][j]
				}
			}
		}
	}
	qBound := make([]float64, numPanels)
	netFlux := 0.0
	for j := 0; j < numPanels; j++ {
		qBound[j] = aug[j][numPanels]
		netFlux += qBound[j] * lengths[j]
	}

	pts := []p2{{0, 0}, {0.25 * radius, 0.15 * radius}, {-0.2 * radius, 0.3 * radius}}
	var sqErr, centerU float64
	for idx, pt := range pts {
		var uVal float64
		for j := 0; j < numPanels; j++ {
			Lj := lengths[j]
			var gI, hI float64
			for q := 0; q < 4; q++ {
				s0 := 0.5 * (1.0 - glN[q])
				s1 := 0.5 * (1.0 + glN[q])
				yx := s0*start[j].x + s1*end[j].x
				yy := s0*start[j].y + s1*end[j].y
				rx := yx - pt.x
				ry := yy - pt.y
				r2 := rx*rx + ry*ry
				r := math.Sqrt(r2)
				gI += glW[q] * (-inv2Pi * math.Log(r))
				hI += glW[q] * (-inv2Pi * (rx*norm[j].x + ry*norm[j].y) / r2)
			}
			uVal += 0.5 * Lj * (gI*qBound[j] - hI*uBC[j])
		}
		if idx == 0 {
			centerU = uVal
		}
		diff := uVal - exactU(pt.x, pt.y)
		sqErr += diff * diff
	}

	return SpatialBEMLaplaceReport{
		NumPanels:          numPanels,
		Radius:             radius,
		CenterPotential:    centerU,
		ExactCenterPot:     1.0,
		InteriorL2Error:    math.Sqrt(sqErr / float64(len(pts))),
		NetBoundaryFlux:    netFlux,
		GaussFluxConserved: math.Abs(netFlux) <= 1e-2,
	}, nil
}
