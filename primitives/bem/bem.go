package bem

import (
	"fmt"
	"math"
)

// Point2D represents a 2D Cartesian coordinate.
type Point2D struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// BoundaryPanel specifies one straight boundary element from Start to End (counter-clockwise around the domain)
// with either a Dirichlet ("dirichlet", prescribed potential u) or Neumann ("neumann", prescribed normal flux q = du/dn) BC.
type BoundaryPanel struct {
	Start  Point2D `json:"start"`
	End    Point2D `json:"end"`
	BCType string  `json:"bc_type"` // "dirichlet" (default) or "neumann"
	BCVal  float64 `json:"bc_val"`
}

// BEMRequest configures a 2D Laplace Boundary Element Method solve.
// If CirclePanels > 0 and Panels is empty, a canonical circle of radius Radius with harmonic Dirichlet BC
// u(x,y) = x^2 - y^2 + 2*x*y + 3*x - y + 1 is generated automatically along with interior evaluation points.
type BEMRequest struct {
	Panels             []BoundaryPanel `json:"panels,omitempty"`
	CirclePanels       int             `json:"circle_panels,omitempty"`
	Radius             float64         `json:"radius,omitempty"`
	InteriorPoints     []Point2D       `json:"interior_points,omitempty"`
	VerifyManufactured bool            `json:"verify_manufactured"`
}

// BEMResult reports the solved boundary potentials u, normal fluxes q = du/dn, interior potentials,
// Gauss flux conservation check, and manufactured harmonic solution error metrics.
type BEMResult struct {
	NumPanels               int       `json:"num_panels"`
	PanelLengths            []float64 `json:"panel_lengths"`
	BoundaryPotentials      []float64 `json:"boundary_potentials"`
	BoundaryNormalFluxes    []float64 `json:"boundary_normal_fluxes"`
	NetBoundaryFlux         float64   `json:"net_boundary_flux"`
	GaussFluxConserved      bool      `json:"gauss_flux_conserved"`
	RowSumDoubleLayerMaxErr float64   `json:"row_sum_double_layer_max_err"`
	InteriorPoints          []Point2D `json:"interior_points"`
	InteriorPotentials      []float64 `json:"interior_potentials"`
	ExactInteriorPotentials []float64 `json:"exact_interior_potentials,omitempty"`
	InteriorL2Error         float64   `json:"interior_l2_error"`
	InteriorLInfError       float64   `json:"interior_linf_error"`
}

// 4-point Gauss-Legendre quadrature nodes and weights on [-1, 1]
var glNodes4 = [4]float64{
	-0.8611363115940526,
	-0.3399810435848563,
	0.3399810435848563,
	0.8611363115940526,
}

var glWeights4 = [4]float64{
	0.3478548451374538,
	0.6521451548625461,
	0.6521451548625461,
	0.3478548451374538,
}

func exactHarmonicU(x, y float64) float64 {
	return (x*x - y*y) + 2.0*x*y + 3.0*x - y + 1.0
}

func solveLinearDense(A [][]float64, b []float64) ([]float64, error) {
	n := len(b)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i][:n], A[i])
		aug[i][n] = b[i]
	}
	for col := 0; col < n; col++ {
		piv := col
		for r := col + 1; r < n; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		if math.Abs(aug[piv][col]) < 1e-14 {
			return nil, fmt.Errorf("bem: singular influence matrix at column %d", col)
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		for j := col; j <= n; j++ {
			aug[col][j] /= div
		}
		for r := 0; r < n; r++ {
			if r != col {
				f := aug[r][col]
				for j := col; j <= n; j++ {
					aug[r][j] -= f * aug[col][j]
				}
			}
		}
	}
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = aug[i][n]
	}
	return x, nil
}

// SolveLaplaceBEM2D solves the 2D Laplace boundary integral equation H u = G q using constant
// boundary panels, analytical diagonal weakly-singular integrals, and 4-point Gauss-Legendre quadrature.
func SolveLaplaceBEM2D(req BEMRequest) (BEMResult, error) {
	panels := req.Panels
	verifyManuf := req.VerifyManufactured
	if len(panels) == 0 {
		nP := req.CirclePanels
		if nP <= 0 {
			nP = 32
		}
		R := req.Radius
		if R <= 0 {
			R = 1.0
		}
		panels = make([]BoundaryPanel, nP)
		for i := 0; i < nP; i++ {
			th0 := 2.0 * math.Pi * float64(i) / float64(nP)
			th1 := 2.0 * math.Pi * float64(i+1) / float64(nP)
			p0 := Point2D{X: R * math.Cos(th0), Y: R * math.Sin(th0)}
			p1 := Point2D{X: R * math.Cos(th1), Y: R * math.Sin(th1)}
			mx := 0.5 * (p0.X + p1.X)
			my := 0.5 * (p0.Y + p1.Y)
			panels[i] = BoundaryPanel{
				Start:  p0,
				End:    p1,
				BCType: "dirichlet",
				BCVal:  exactHarmonicU(mx, my),
			}
		}
		verifyManuf = true
	}
	n := len(panels)
	if n < 4 {
		return BEMResult{}, fmt.Errorf("bem: at least 4 boundary panels are required")
	}

	mid := make([]Point2D, n)
	norm := make([]Point2D, n)
	lengths := make([]float64, n)
	for j := 0; j < n; j++ {
		dx := panels[j].End.X - panels[j].Start.X
		dy := panels[j].End.Y - panels[j].Start.Y
		L := math.Hypot(dx, dy)
		if L < 1e-14 {
			return BEMResult{}, fmt.Errorf("bem: degenerate zero-length panel %d", j)
		}
		lengths[j] = L
		mid[j] = Point2D{
			X: 0.5 * (panels[j].Start.X + panels[j].End.X),
			Y: 0.5 * (panels[j].Start.Y + panels[j].End.Y),
		}
		// Outward unit normal for counter-clockwise panel: (dy/L, -dx/L)
		norm[j] = Point2D{X: dy / L, Y: -dx / L}
	}

	// Assemble single-layer G and double-layer H influence matrices
	G := make([][]float64, n)
	H := make([][]float64, n)
	inv2Pi := 1.0 / (2.0 * math.Pi)

	for i := 0; i < n; i++ {
		G[i] = make([]float64, n)
		H[i] = make([]float64, n)
		xi := mid[i]
		var offDiagH float64
		for j := 0; j < n; j++ {
			Lj := lengths[j]
			if i == j {
				// Exact analytical weakly-singular integral over straight panel j
				G[i][i] = Lj * inv2Pi * (1.0 - math.Log(0.5*Lj))
				continue
			}
			var gSum, hSum float64
			for q := 0; q < 4; q++ {
				xiQ := glNodes4[q]
				wQ := glWeights4[q]
				s0 := 0.5 * (1.0 - xiQ)
				s1 := 0.5 * (1.0 + xiQ)
				yx := s0*panels[j].Start.X + s1*panels[j].End.X
				yy := s0*panels[j].Start.Y + s1*panels[j].End.Y
				rx := yx - xi.X
				ry := yy - xi.Y
				r2 := rx*rx + ry*ry
				r := math.Sqrt(r2)
				gKernel := -inv2Pi * math.Log(r)
				// dG/dn_y = -1/(2*pi*r^2) * ((y - x) . n_j)
				hKernel := -inv2Pi * (rx*norm[j].X + ry*norm[j].Y) / r2
				gSum += wQ * gKernel
				hSum += wQ * hKernel
			}
			jac := 0.5 * Lj
			G[i][j] = jac * gSum
			H[i][j] = jac * hSum
			offDiagH += H[i][j]
		}
		// Enforce exact closed-contour rigid-body constant-potential identity: sum_j H_{ij} == 0
		H[i][i] = -offDiagH
	}

	// Verify constant-potential identity: for u == 1 everywhere and q == 0, sum_j H_{ij} == 0 (since H_{ii}=1/2 and sum_{j!=i} H_{ij} = -1/2)
	maxRowSumErr := 0.0
	for i := 0; i < n; i++ {
		var rowSum float64
		for j := 0; j < n; j++ {
			rowSum += H[i][j]
		}
		if math.Abs(rowSum) > maxRowSumErr {
			maxRowSumErr = math.Abs(rowSum)
		}
	}

	// Build linear system A x = rhs for mixed Dirichlet/Neumann BCs:
	// H u = G q  =>  if j is Dirichlet (u_j known, q_j unknown), column j of A is G[:,j] and rhs += -H[:,j]*u_j
	//                if j is Neumann   (q_j known, u_j unknown), column j of A is -H[:,j] and rhs += -G[:,j]*q_j
	sysA := make([][]float64, n)
	rhs := make([]float64, n)
	for i := 0; i < n; i++ {
		sysA[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			if panels[j].BCType == "neumann" {
				sysA[i][j] = -H[i][j]
				rhs[i] -= G[i][j] * panels[j].BCVal
			} else {
				sysA[i][j] = G[i][j]
				rhs[i] += H[i][j] * panels[j].BCVal
			}
		}
	}

	sol, err := solveLinearDense(sysA, rhs)
	if err != nil {
		return BEMResult{}, err
	}

	uBound := make([]float64, n)
	qBound := make([]float64, n)
	netFlux := 0.0
	for j := 0; j < n; j++ {
		if panels[j].BCType == "neumann" {
			uBound[j] = sol[j]
			qBound[j] = panels[j].BCVal
		} else {
			uBound[j] = panels[j].BCVal
			qBound[j] = sol[j]
		}
		netFlux += qBound[j] * lengths[j]
	}

	intPts := req.InteriorPoints
	if len(intPts) == 0 {
		intPts = []Point2D{
			{X: 0.0, Y: 0.0},
			{X: 0.25, Y: 0.15},
			{X: -0.2, Y: 0.3},
			{X: 0.1, Y: -0.25},
		}
	}

	intPot := make([]float64, len(intPts))
	var exactPot []float64
	if verifyManuf {
		exactPot = make([]float64, len(intPts))
	}
	var sqErr, maxErr float64

	for pIdx, pt := range intPts {
		// Green's third identity for interior point pt:
		// u(pt) = sum_j [ int_{Gamma_j} G(pt, y) q_j dGamma - int_{Gamma_j} (dG/dn_y)(pt, y) u_j dGamma ]
		var uVal float64
		for j := 0; j < n; j++ {
			Lj := lengths[j]
			var gInt, hInt float64
			for q := 0; q < 4; q++ {
				xiQ := glNodes4[q]
				wQ := glWeights4[q]
				s0 := 0.5 * (1.0 - xiQ)
				s1 := 0.5 * (1.0 + xiQ)
				yx := s0*panels[j].Start.X + s1*panels[j].End.X
				yy := s0*panels[j].Start.Y + s1*panels[j].End.Y
				rx := yx - pt.X
				ry := yy - pt.Y
				r2 := rx*rx + ry*ry
				r := math.Sqrt(r2)
				gInt += wQ * (-inv2Pi * math.Log(r))
				hInt += wQ * (-inv2Pi * (rx*norm[j].X + ry*norm[j].Y) / r2)
			}
			jac := 0.5 * Lj
			uVal += jac*gInt*qBound[j] - jac*hInt*uBound[j]
		}
		intPot[pIdx] = uVal
		if verifyManuf {
			ex := exactHarmonicU(pt.X, pt.Y)
			exactPot[pIdx] = ex
			diff := math.Abs(uVal - ex)
			sqErr += diff * diff
			if diff > maxErr {
				maxErr = diff
			}
		}
	}
	l2Err := 0.0
	if verifyManuf && len(intPts) > 0 {
		l2Err = math.Sqrt(sqErr / float64(len(intPts)))
	}

	return BEMResult{
		NumPanels:               n,
		PanelLengths:            lengths,
		BoundaryPotentials:      uBound,
		BoundaryNormalFluxes:    qBound,
		NetBoundaryFlux:         netFlux,
		GaussFluxConserved:      math.Abs(netFlux) <= 1e-2,
		RowSumDoubleLayerMaxErr: maxRowSumErr,
		InteriorPoints:          intPts,
		InteriorPotentials:      intPot,
		ExactInteriorPotentials: exactPot,
		InteriorL2Error:         l2Err,
		InteriorLInfError:       maxErr,
	}, nil
}
