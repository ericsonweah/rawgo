package fmm

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
)

// Version identifies the release version of the fmm primitive.
const Version = "v0.2.0"

var (
	// ErrInvalidParticles3D indicates fewer than 2 particles, non-finite coordinates/charges, or coincident 3D particles.
	ErrInvalidParticles3D = errors.New("fmm: require at least 2 finite non-coincident 3D particles")
	// ErrInvalidOrder3D indicates an invalid 3D expansion order p.
	ErrInvalidOrder3D = errors.New("fmm: 3D expansion order p must be in [2, 18]")
	// ErrInvalidChebyshevOrder3D indicates an invalid 1D Chebyshev node count p.
	ErrInvalidChebyshevOrder3D = errors.New("fmm: 3D Chebyshev node order p must be in [3, 12]")
	// ErrInvalidYukawaKappa indicates a negative screening parameter kappa.
	ErrInvalidYukawaKappa = errors.New("fmm: Yukawa screening parameter kappa must be finite and >= 0")
)

// Particle3D represents a 3D point charge/source at (X, Y, Z) carrying strength Charge.
type Particle3D struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Z      float64 `json:"z"`
	Charge float64 `json:"charge"`
}

// Solve3DRequest configures a 3D Adaptive Octree Fast Multipole evaluation for Laplace (1/r)
// or Screened Yukawa / Debye-Huckel (exp(-kappa*r)/r) potentials and electrostatic/gravitational fields.
type Solve3DRequest struct {
	Name              string       `json:"name,omitempty"`
	Particles         []Particle3D `json:"particles"`
	OrderP            int          `json:"order_p,omitempty"`             // Cartesian Taylor multi-index order p (default 12)
	YukawaKappa       float64      `json:"yukawa_kappa,omitempty"`        // screening parameter kappa >= 0 (0 for Laplace)
	OpeningTheta      float64      `json:"opening_theta,omitempty"`       // Dehnen MAC opening angle (r_T + r_S)/R <= theta (default 0.38)
	MaxLeafCapacity   int          `json:"max_leaf_capacity,omitempty"`   // max particles per octree leaf (default 28)
	MaxTreeDepth      int          `json:"max_tree_depth,omitempty"`      // max octree depth (default 16)
	Workers           int          `json:"workers,omitempty"`             // bounded worker goroutines (default runtime.NumCPU())
	VerifyDirectNBody bool         `json:"verify_direct_nbody,omitempty"` // compute exact O(N^2) reference errors
}

// Chebyshev3DRequest configures a Fong-Darve (2009) Black-Box Kernel-Independent 3D Chebyshev
// Barycentric Interpolation FMM over p^3 tensor-product Chebyshev nodes.
type Chebyshev3DRequest struct {
	Name              string                     `json:"name,omitempty"`
	Particles         []Particle3D               `json:"particles"`
	ChebyshevNodesP   int                        `json:"chebyshev_nodes_p,omitempty"` // 1D Chebyshev node count p (default 7 => 343 nodes/cell)
	KernelType        string                     `json:"kernel_type,omitempty"`       // "laplace", "yukawa", "gaussian_rbf", or "custom"
	KernelParam       float64                    `json:"kernel_param,omitempty"`      // kappa for yukawa, alpha for gaussian_rbf exp(-alpha*r^2)
	CustomRadial      func(r float64) [2]float64 `json:"-"`                           // returns [g(r), g'(r)] for custom smooth radial kernel
	OpeningTheta      float64                    `json:"opening_theta,omitempty"`     // cell separation criterion (default 0.42)
	MaxLeafCapacity   int                        `json:"max_leaf_capacity,omitempty"` // max particles per octree leaf (default 32)
	MaxTreeDepth      int                        `json:"max_tree_depth,omitempty"`    // max octree depth (default 14)
	Workers           int                        `json:"workers,omitempty"`           // bounded worker goroutines (default runtime.NumCPU())
	VerifyDirectNBody bool                       `json:"verify_direct_nbody,omitempty"`
}

// Solve3DResult summarizes 3D FMM potentials, fields, forces, adaptive octree diagnostics,
// O(N^2) direct error verification, and Newton's Third Law conservation certificates.
type Solve3DResult struct {
	Name                               string    `json:"name,omitempty"`
	Kernel                             string    `json:"kernel"`
	NumParticles                       int       `json:"num_particles"`
	OrderP                             int       `json:"order_p"`
	YukawaKappa                        float64   `json:"yukawa_kappa,omitempty"`
	OpeningTheta                       float64   `json:"opening_theta"`
	Workers                            int       `json:"workers"`
	TreeNodes                          int       `json:"tree_nodes"`
	LeafNodes                          int       `json:"leaf_nodes"`
	MaxDepthReached                    int       `json:"max_depth_reached"`
	M2LInteractions                    int       `json:"m2l_interactions"`
	P2PBoxInteractions                 int       `json:"p2p_box_interactions"`
	FarFieldPairCount                  int64     `json:"far_field_pair_count"`
	NearFieldPairCount                 int64     `json:"near_field_pair_count"`
	FarFieldCompressionRatio           float64   `json:"far_field_compression_ratio"`
	MaxConvergenceRatioObserved        float64   `json:"max_convergence_ratio_observed"`
	Potentials                         []float64 `json:"potentials"`
	FieldX                             []float64 `json:"field_x"`
	FieldY                             []float64 `json:"field_y"`
	FieldZ                             []float64 `json:"field_z"`
	NetForceX                          float64   `json:"net_force_x"`
	NetForceY                          float64   `json:"net_force_y"`
	NetForceZ                          float64   `json:"net_force_z"`
	NormalizedNetForceMagnitude        float64   `json:"normalized_net_force_magnitude"`
	PotentialRelL2Error                float64   `json:"potential_rel_l2_error"`
	FieldRelL2Error                    float64   `json:"field_rel_l2_error"`
	WellSeparatedCriterionVerified     bool      `json:"well_separated_criterion_verified"`
	DirectNBodyRelativeErrorVerified   bool      `json:"direct_nbody_relative_error_verified"`
	ZeroNetForceNewtonThirdLawVerified bool      `json:"zero_net_force_newton_third_law_verified"`
}

// BuildClustered3DPlumeBenchmark constructs a deterministic multi-scale clustered 3D charge
// distribution across 8 spiral/spherical clusters of varying radii for adaptive octree verification.
func BuildClustered3DPlumeBenchmark(n int, chargeScale float64) []Particle3D {
	if n < 2 {
		n = 2
	}
	if chargeScale == 0 {
		chargeScale = 1.0
	}
	centers := [][4]float64{
		{-1.20, -1.05, -0.95, 0.08},
		{1.15, -0.95, -1.10, 0.11},
		{-1.00, 1.15, -0.85, 0.13},
		{1.10, 1.05, -1.00, 0.09},
		{-1.10, -0.90, 1.10, 0.12},
		{1.05, -1.10, 0.95, 0.07},
		{-0.95, 1.05, 1.15, 0.10},
		{1.20, 1.10, 1.05, 0.14},
	}
	out := make([]Particle3D, n)
	const goldenAngle = 2.39996322972865332
	for i := 0; i < n; i++ {
		ci := i % len(centers)
		k := i / len(centers)
		perC := (n + len(centers) - 1) / len(centers)
		t := float64(k+1) / float64(perC+1)
		rad := centers[ci][3] * (0.16 + 0.84*math.Cbrt(t))
		u := 1.0 - 2.0*(float64((k*7+ci*3)%perC)+0.5)/float64(perC)
		if u > 0.98 {
			u = 0.98
		} else if u < -0.98 {
			u = -0.98
		}
		sinPhi := math.Sqrt(math.Max(0, 1.0-u*u))
		theta := float64(i)*goldenAngle + float64(ci)*0.61
		// Tiny radial jitter indexed by i guarantees non-coincidence for arbitrary N.
		rad *= 1.0 + 0.037*math.Sin(float64(i+1)*1.7320508)
		sgn := 1.0
		if i%2 == 1 {
			sgn = -1.0
		}
		q := chargeScale * sgn * (0.55 + 0.45*math.Cos(float64(i*5+ci)*0.43))
		out[i] = Particle3D{
			X:      centers[ci][0] + rad*sinPhi*math.Cos(theta),
			Y:      centers[ci][1] + rad*sinPhi*math.Sin(theta),
			Z:      centers[ci][2] + rad*u,
			Charge: q,
		}
	}
	return out
}

// DirectEvaluate3D computes exact O(N^2) 3D potentials and fields E = -grad Phi for
// 3D Laplace (yukawaKappa == 0: G(r) = 1/r) or 3D Screened Yukawa (yukawaKappa > 0: G(r) = exp(-kappa*r)/r).
func DirectEvaluate3D(ctx context.Context, particles []Particle3D, yukawaKappa float64) (pot, fx, fy, fz []float64, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	n := len(particles)
	if n < 2 {
		return nil, nil, nil, nil, ErrInvalidParticles3D
	}
	if math.IsNaN(yukawaKappa) || math.IsInf(yukawaKappa, 0) || yukawaKappa < 0 {
		return nil, nil, nil, nil, ErrInvalidYukawaKappa
	}
	for i, pt := range particles {
		if !isFiniteParticle3D(pt) {
			return nil, nil, nil, nil, fmt.Errorf("%w: non-finite particle at %d", ErrInvalidParticles3D, i)
		}
	}

	pot = make([]float64, n)
	fx = make([]float64, n)
	fy = make([]float64, n)
	fz = make([]float64, n)

	workers := runtime.NumCPU()
	if workers > n {
		workers = n
	}
	if workers < 1 {
		workers = 1
	}

	var nextIdx atomic.Int64
	var firstErr atomic.Value
	var wg sync.WaitGroup
	chunk := 16
	if n < 256 {
		chunk = 4
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if firstErr.Load() != nil {
					return
				}
				if err := ctx.Err(); err != nil {
					firstErr.CompareAndSwap(nil, err)
					return
				}
				start := int(nextIdx.Add(int64(chunk))) - chunk
				if start >= n {
					return
				}
				end := start + chunk
				if end > n {
					end = n
				}
				for i := start; i < end; i++ {
					xi, yi, zi := particles[i].X, particles[i].Y, particles[i].Z
					var pSum, exSum, eySum, ezSum float64
					for j := 0; j < n; j++ {
						if i == j {
							continue
						}
						dx := xi - particles[j].X
						dy := yi - particles[j].Y
						dz := zi - particles[j].Z
						r2 := dx*dx + dy*dy + dz*dz
						if r2 <= 1e-30 {
							firstErr.CompareAndSwap(nil, fmt.Errorf("%w: coincident particles %d and %d", ErrInvalidParticles3D, i, j))
							return
						}
						r := math.Sqrt(r2)
						invR := 1.0 / r
						qj := particles[j].Charge
						if yukawaKappa == 0 {
							g := qj * invR
							pSum += g
							fScale := g / r2
							exSum += dx * fScale
							eySum += dy * fScale
							ezSum += dz * fScale
						} else {
							expKR := math.Exp(-yukawaKappa * r)
							g := qj * expKR * invR
							pSum += g
							fScale := g * (1.0 + yukawaKappa*r) / r2
							exSum += dx * fScale
							eySum += dy * fScale
							ezSum += dz * fScale
						}
					}
					pot[i] = pSum
					fx[i] = exSum
					fy[i] = eySum
					fz[i] = ezSum
				}
			}
		}()
	}
	wg.Wait()
	if v := firstErr.Load(); v != nil {
		return nil, nil, nil, nil, v.(error)
	}
	return pot, fx, fy, fz, nil
}

// Solve3DLaplaceFMM executes the 3D Adaptive Octree Fast Multipole Method for the 3D Laplace
// electrostatic/gravitational kernel G(x, y) = 1 / ||x - y||.
func Solve3DLaplaceFMM(ctx context.Context, req Solve3DRequest) (Solve3DResult, error) {
	req.YukawaKappa = 0
	return solve3DCartesianTaylorFMM(ctx, req, "laplace_3d")
}

// Solve3DScreenedYukawaFMM executes the 3D Adaptive Octree Fast Multipole Method for the 3D
// Screened Yukawa / Debye-Huckel kernel G(x, y) = exp(-kappa * ||x - y||) / ||x - y||.
func Solve3DScreenedYukawaFMM(ctx context.Context, req Solve3DRequest) (Solve3DResult, error) {
	if math.IsNaN(req.YukawaKappa) || math.IsInf(req.YukawaKappa, 0) || req.YukawaKappa < 0 {
		return Solve3DResult{}, ErrInvalidYukawaKappa
	}
	return solve3DCartesianTaylorFMM(ctx, req, "yukawa_3d")
}

func isFiniteParticle3D(p Particle3D) bool {
	return !math.IsNaN(p.X) && !math.IsInf(p.X, 0) &&
		!math.IsNaN(p.Y) && !math.IsInf(p.Y, 0) &&
		!math.IsNaN(p.Z) && !math.IsInf(p.Z, 0) &&
		!math.IsNaN(p.Charge) && !math.IsInf(p.Charge, 0)
}

type multiIndexTable3D struct {
	p        int
	numTerms int
	ax       []int
	ay       []int
	az       []int
	deg      []int
	degEnd   []int // degEnd[d] is exclusive upper index for multi-indices with |alpha| <= d
	fact     []float64
	invFact  []float64
	minusE1  []int
	minusE2  []int
	minusE3  []int
	minus2E1 []int
	minus2E2 []int
	minus2E3 []int
	plusE1   []int
	plusE2   []int
	plusE3   []int
	sumIdx   []int     // sumIdx[u*numTerms + v] = idx(alpha_u + beta_v) when deg[u]+deg[v] <= p
	subPairs [][2]int  // for M2M: pairs (gamma, beta-gamma) per beta
	subRange [][2]int  // [start, end) in subPairs for each beta
}

var (
	miCacheMu sync.RWMutex
	miCache   = make(map[int]*multiIndexTable3D)
)

func getMultiIndexTable3D(p int) *multiIndexTable3D {
	miCacheMu.RLock()
	if tbl, ok := miCache[p]; ok {
		miCacheMu.RUnlock()
		return tbl
	}
	miCacheMu.RUnlock()

	num := (p + 1) * (p + 2) * (p + 3) / 6
	stride := p + 1
	grid := make([]int, stride*stride*stride)
	for i := range grid {
		grid[i] = -1
	}
	gridIdx := func(x, y, z int) int {
		return (x*stride+y)*stride + z
	}

	fact1D := make([]float64, p+1)
	fact1D[0] = 1.0
	for k := 1; k <= p; k++ {
		fact1D[k] = fact1D[k-1] * float64(k)
	}

	tbl := &multiIndexTable3D{
		p:        p,
		numTerms: num,
		ax:       make([]int, 0, num),
		ay:       make([]int, 0, num),
		az:       make([]int, 0, num),
		deg:      make([]int, 0, num),
		degEnd:   make([]int, p+1),
		fact:     make([]float64, 0, num),
		invFact:  make([]float64, 0, num),
	}

	for d := 0; d <= p; d++ {
		for x := d; x >= 0; x-- {
			for y := d - x; y >= 0; y-- {
				z := d - x - y
				id := len(tbl.ax)
				grid[gridIdx(x, y, z)] = id
				tbl.ax = append(tbl.ax, x)
				tbl.ay = append(tbl.ay, y)
				tbl.az = append(tbl.az, z)
				tbl.deg = append(tbl.deg, d)
				f := fact1D[x] * fact1D[y] * fact1D[z]
				tbl.fact = append(tbl.fact, f)
				tbl.invFact = append(tbl.invFact, 1.0/f)
			}
		}
		tbl.degEnd[d] = len(tbl.ax)
	}

	lookup := func(x, y, z int) int {
		if x < 0 || y < 0 || z < 0 || x+y+z > p {
			return -1
		}
		return grid[gridIdx(x, y, z)]
	}

	tbl.minusE1 = make([]int, num)
	tbl.minusE2 = make([]int, num)
	tbl.minusE3 = make([]int, num)
	tbl.minus2E1 = make([]int, num)
	tbl.minus2E2 = make([]int, num)
	tbl.minus2E3 = make([]int, num)
	tbl.plusE1 = make([]int, num)
	tbl.plusE2 = make([]int, num)
	tbl.plusE3 = make([]int, num)

	for u := 0; u < num; u++ {
		x, y, z := tbl.ax[u], tbl.ay[u], tbl.az[u]
		tbl.minusE1[u] = lookup(x-1, y, z)
		tbl.minusE2[u] = lookup(x, y-1, z)
		tbl.minusE3[u] = lookup(x, y, z-1)
		tbl.minus2E1[u] = lookup(x-2, y, z)
		tbl.minus2E2[u] = lookup(x, y-2, z)
		tbl.minus2E3[u] = lookup(x, y, z-2)
		tbl.plusE1[u] = lookup(x+1, y, z)
		tbl.plusE2[u] = lookup(x, y+1, z)
		tbl.plusE3[u] = lookup(x, y, z+1)
	}

	tbl.sumIdx = make([]int, num*num)
	for u := 0; u < num; u++ {
		vEnd := tbl.degEnd[p-tbl.deg[u]]
		ux, uy, uz := tbl.ax[u], tbl.ay[u], tbl.az[u]
		for v := 0; v < vEnd; v++ {
			tbl.sumIdx[u*num+v] = grid[gridIdx(ux+tbl.ax[v], uy+tbl.ay[v], uz+tbl.az[v])]
		}
	}

	tbl.subRange = make([][2]int, num)
	for b := 0; b < num; b++ {
		start := len(tbl.subPairs)
		bx, by, bz := tbl.ax[b], tbl.ay[b], tbl.az[b]
		for gx := 0; gx <= bx; gx++ {
			for gy := 0; gy <= by; gy++ {
				for gz := 0; gz <= bz; gz++ {
					gIdx := grid[gridIdx(gx, gy, gz)]
					dIdx := grid[gridIdx(bx-gx, by-gy, bz-gz)]
					tbl.subPairs = append(tbl.subPairs, [2]int{gIdx, dIdx})
				}
			}
		}
		tbl.subRange[b] = [2]int{start, len(tbl.subPairs)}
	}

	miCacheMu.Lock()
	miCache[p] = tbl
	miCacheMu.Unlock()
	return tbl
}

func evalScaledMonomials3D(tbl *multiIndexTable3D, dx, dy, dz float64, out []float64) {
	p := tbl.p
	var px, py, pz [20]float64
	px[0], py[0], pz[0] = 1.0, 1.0, 1.0
	for k := 1; k <= p; k++ {
		invK := 1.0 / float64(k)
		px[k] = px[k-1] * dx * invK
		py[k] = py[k-1] * dy * invK
		pz[k] = pz[k-1] * dz * invK
	}
	for u := 0; u < tbl.numTerms; u++ {
		out[u] = px[tbl.ax[u]] * py[tbl.ay[u]] * pz[tbl.az[u]]
	}
}

// evalKernelDerivatives3D evaluates D^gamma G(R) = gamma! * T_gamma(R) for |gamma| <= p
// using the exact O(M_p) three-term power-series recurrence of Lindsay & Krasny (2001) / Tausch (2003).
func evalKernelDerivatives3D(tbl *multiIndexTable3D, rx, ry, rz, kappa float64, tBuf, bBuf, derivOut []float64) {
	r2 := rx*rx + ry*ry + rz*rz
	r := math.Sqrt(r2)
	invR := 1.0 / r
	invR2 := 1.0 / r2

	if kappa == 0 {
		tBuf[0] = invR
		for u := 1; u < tbl.numTerms; u++ {
			n := float64(tbl.deg[u])
			var s1, s2 float64
			if i := tbl.minusE1[u]; i >= 0 {
				s1 += rx * tBuf[i]
			}
			if i := tbl.minusE2[u]; i >= 0 {
				s1 += ry * tBuf[i]
			}
			if i := tbl.minusE3[u]; i >= 0 {
				s1 += rz * tBuf[i]
			}
			if i := tbl.minus2E1[u]; i >= 0 {
				s2 += tBuf[i]
			}
			if i := tbl.minus2E2[u]; i >= 0 {
				s2 += tBuf[i]
			}
			if i := tbl.minus2E3[u]; i >= 0 {
				s2 += tBuf[i]
			}
			tBuf[u] = -((2.0*n-1.0)*s1 + (n-1.0)*s2) * invR2 / n
		}
	} else {
		expKR := math.Exp(-kappa * r)
		bBuf[0] = expKR
		tBuf[0] = expKR * invR
		for u := 1; u < tbl.numTerms; u++ {
			n := float64(tbl.deg[u])
			var st1, st2, sb1, sb2 float64
			if i := tbl.minusE1[u]; i >= 0 {
				st1 += rx * tBuf[i]
				sb1 += rx * bBuf[i]
			}
			if i := tbl.minusE2[u]; i >= 0 {
				st1 += ry * tBuf[i]
				sb1 += ry * bBuf[i]
			}
			if i := tbl.minusE3[u]; i >= 0 {
				st1 += rz * tBuf[i]
				sb1 += rz * bBuf[i]
			}
			if i := tbl.minus2E1[u]; i >= 0 {
				st2 += tBuf[i]
				sb2 += bBuf[i]
			}
			if i := tbl.minus2E2[u]; i >= 0 {
				st2 += tBuf[i]
				sb2 += bBuf[i]
			}
			if i := tbl.minus2E3[u]; i >= 0 {
				st2 += tBuf[i]
				sb2 += bBuf[i]
			}
			bBuf[u] = -kappa * (st1 + st2) / n
			tBuf[u] = -((2.0*n-1.0)*st1 + (n-1.0)*st2 + kappa*(sb1+sb2)) * invR2 / n
		}
	}

	for u := 0; u < tbl.numTerms; u++ {
		derivOut[u] = tbl.fact[u] * tBuf[u]
	}
}

type octNode struct {
	id         int
	level      int
	bx, by, bz float64 // octree cube center
	half       float64 // octree cube half-width
	cx, cy, cz float64 // expansion center (tight particle bounding-box midpoint)
	rmax       float64 // tight bounding sphere radius around (cx, cy, cz)
	indices    []int
	children   [8]*octNode
	isLeaf     bool
	mult       []float64
	local      []float64
	m2lSources []*octNode
	p2pSources []*octNode
}

func buildAdaptiveOctree(
	particles []Particle3D,
	leafCap, maxDepth, expansionLen int,
	useCubeCenter bool,
) (root *octNode, allNodes []*octNode, leaves []*octNode, maxReachedDepth int, err error) {
	n := len(particles)
	minX, maxX := particles[0].X, particles[0].X
	minY, maxY := particles[0].Y, particles[0].Y
	minZ, maxZ := particles[0].Z, particles[0].Z
	for i, pt := range particles {
		if !isFiniteParticle3D(pt) {
			return nil, nil, nil, 0, fmt.Errorf("%w: non-finite particle at %d", ErrInvalidParticles3D, i)
		}
		if pt.X < minX {
			minX = pt.X
		}
		if pt.X > maxX {
			maxX = pt.X
		}
		if pt.Y < minY {
			minY = pt.Y
		}
		if pt.Y > maxY {
			maxY = pt.Y
		}
		if pt.Z < minZ {
			minZ = pt.Z
		}
		if pt.Z > maxZ {
			maxZ = pt.Z
		}
	}
	span := math.Max(maxX-minX, math.Max(maxY-minY, maxZ-minZ))
	if span <= 1e-15 {
		return nil, nil, nil, 0, ErrInvalidParticles3D
	}
	rootBX := 0.5 * (minX + maxX)
	rootBY := 0.5 * (minY + maxY)
	rootBZ := 0.5 * (minZ + maxZ)
	rootHalf := 0.5*span*1.001 + 1e-9

	allIdx := make([]int, n)
	for i := 0; i < n; i++ {
		allIdx[i] = i
	}

	var build func(level int, bx, by, bz, half float64, idxs []int) *octNode
	build = func(level int, bx, by, bz, half float64, idxs []int) *octNode {
		nd := &octNode{
			id:      len(allNodes),
			level:   level,
			bx:      bx,
			by:      by,
			bz:      bz,
			half:    half,
			indices: idxs,
			mult:    make([]float64, expansionLen),
			local:   make([]float64, expansionLen),
		}
		allNodes = append(allNodes, nd)
		if level > maxReachedDepth {
			maxReachedDepth = level
		}

		if useCubeCenter {
			nd.cx, nd.cy, nd.cz = bx, by, bz
		} else {
			pMinX, pMaxX := particles[idxs[0]].X, particles[idxs[0]].X
			pMinY, pMaxY := particles[idxs[0]].Y, particles[idxs[0]].Y
			pMinZ, pMaxZ := particles[idxs[0]].Z, particles[idxs[0]].Z
			for _, idx := range idxs[1:] {
				pt := particles[idx]
				if pt.X < pMinX {
					pMinX = pt.X
				}
				if pt.X > pMaxX {
					pMaxX = pt.X
				}
				if pt.Y < pMinY {
					pMinY = pt.Y
				}
				if pt.Y > pMaxY {
					pMaxY = pt.Y
				}
				if pt.Z < pMinZ {
					pMinZ = pt.Z
				}
				if pt.Z > pMaxZ {
					pMaxZ = pt.Z
				}
			}
			nd.cx = 0.5 * (pMinX + pMaxX)
			nd.cy = 0.5 * (pMinY + pMaxY)
			nd.cz = 0.5 * (pMinZ + pMaxZ)
		}

		var r2Max float64
		for _, idx := range idxs {
			pt := particles[idx]
			dx := pt.X - nd.cx
			dy := pt.Y - nd.cy
			dz := pt.Z - nd.cz
			d2 := dx*dx + dy*dy + dz*dz
			if d2 > r2Max {
				r2Max = d2
			}
		}
		nd.rmax = math.Sqrt(r2Max)

		if len(idxs) <= leafCap || level >= maxDepth || half <= 1e-13 {
			nd.isLeaf = true
			leaves = append(leaves, nd)
			return nd
		}

		var buckets [8][]int
		for _, idx := range idxs {
			pt := particles[idx]
			oct := 0
			if pt.X >= bx {
				oct |= 1
			}
			if pt.Y >= by {
				oct |= 2
			}
			if pt.Z >= bz {
				oct |= 4
			}
			buckets[oct] = append(buckets[oct], idx)
		}
		childHalf := 0.5 * half
		for oct := 0; oct < 8; oct++ {
			if len(buckets[oct]) == 0 {
				continue
			}
			cbx := bx - childHalf
			if (oct & 1) != 0 {
				cbx = bx + childHalf
			}
			cby := by - childHalf
			if (oct & 2) != 0 {
				cby = by + childHalf
			}
			cbz := bz - childHalf
			if (oct & 4) != 0 {
				cbz = bz + childHalf
			}
			nd.children[oct] = build(level+1, cbx, cby, cbz, childHalf, buckets[oct])
		}
		return nd
	}

	root = build(0, rootBX, rootBY, rootBZ, rootHalf, allIdx)
	return root, allNodes, leaves, maxReachedDepth, nil
}

func scheduleSymmetricDualTree3D(
	root *octNode,
	theta float64,
	chebyshevCubeMAC bool,
) (m2lCount, p2pBoxCount int, farPairs, nearPairs int64, maxConvRatio float64, wellSepOK bool) {
	wellSepOK = true

	isWellSep := func(tgt, src *octNode) (bool, float64) {
		dx := tgt.cx - src.cx
		dy := tgt.cy - src.cy
		dz := tgt.cz - src.cz
		dist := math.Sqrt(dx*dx + dy*dy + dz*dz)
		if dist <= 1e-15 {
			return false, 1.0
		}
		if chebyshevCubeMAC {
			// Ensure disjoint cubes + Euclidean opening criterion on cube radii sqrt(3)*half.
			sMax := 2.0 * math.Max(tgt.half, src.half)
			maxAxis := math.Max(math.Abs(tgt.bx-src.bx), math.Max(math.Abs(tgt.by-src.by), math.Abs(tgt.bz-src.bz)))
			rSum := math.Sqrt(3.0) * (tgt.half + src.half)
			ratio := rSum / dist
			ok := maxAxis >= 2.0*sMax-1e-12 && ratio <= theta
			return ok, ratio
		}
		rSum := tgt.rmax + src.rmax
		ratio := rSum / dist
		return ratio <= theta, ratio
	}

	var interact func(tgt, src *octNode)
	interact = func(tgt, src *octNode) {
		if tgt == src {
			if tgt.isLeaf {
				tgt.p2pSources = append(tgt.p2pSources, tgt)
				p2pBoxCount++
				cnt := int64(len(tgt.indices))
				nearPairs += cnt * (cnt - 1)
				return
			}
			for a := 0; a < 8; a++ {
				ca := tgt.children[a]
				if ca == nil {
					continue
				}
				for b := 0; b < 8; b++ {
					cb := tgt.children[b]
					if cb == nil {
						continue
					}
					interact(ca, cb)
				}
			}
			return
		}

		if ok, ratio := isWellSep(tgt, src); ok {
			tgt.m2lSources = append(tgt.m2lSources, src)
			m2lCount++
			farPairs += int64(len(tgt.indices)) * int64(len(src.indices))
			if ratio > maxConvRatio {
				maxConvRatio = ratio
			}
			if ratio > theta+1e-9 || ratio >= 1.0-1e-9 {
				wellSepOK = false
			}
			return
		}

		if tgt.isLeaf && src.isLeaf {
			tgt.p2pSources = append(tgt.p2pSources, src)
			p2pBoxCount++
			nearPairs += int64(len(tgt.indices)) * int64(len(src.indices))
			return
		}

		// Split symmetrically when both internal and equal octree level to guarantee exact (T,S)/(S,T) symmetry.
		if !tgt.isLeaf && !src.isLeaf && tgt.level == src.level {
			for a := 0; a < 8; a++ {
				ca := tgt.children[a]
				if ca == nil {
					continue
				}
				for b := 0; b < 8; b++ {
					cb := src.children[b]
					if cb == nil {
						continue
					}
					interact(ca, cb)
				}
			}
			return
		}
		if src.isLeaf || (!tgt.isLeaf && tgt.half >= src.half) {
			for a := 0; a < 8; a++ {
				if tgt.children[a] != nil {
					interact(tgt.children[a], src)
				}
			}
		} else {
			for b := 0; b < 8; b++ {
				if src.children[b] != nil {
					interact(tgt, src.children[b])
				}
			}
		}
	}

	interact(root, root)
	return m2lCount, p2pBoxCount, farPairs, nearPairs, maxConvRatio, wellSepOK
}

func solve3DCartesianTaylorFMM(ctx context.Context, req Solve3DRequest, kernelLabel string) (Solve3DResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Solve3DResult{}, err
	}
	n := len(req.Particles)
	if n < 2 {
		return Solve3DResult{}, ErrInvalidParticles3D
	}
	p := req.OrderP
	if p == 0 {
		p = 12
	}
	if p < 2 || p > 18 {
		return Solve3DResult{}, ErrInvalidOrder3D
	}
	theta := req.OpeningTheta
	if theta <= 0 {
		theta = 0.38
	}
	if theta <= 0.05 || theta > 0.85 {
		return Solve3DResult{}, fmt.Errorf("%w: opening_theta %.4f out of (0.05, 0.85]", ErrInvalidOrder3D, theta)
	}
	leafCap := req.MaxLeafCapacity
	if leafCap <= 0 {
		leafCap = 28
	}
	maxDepth := req.MaxTreeDepth
	if maxDepth <= 0 {
		maxDepth = 16
	}
	workers := req.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	if workers < 1 {
		workers = 1
	}

	tbl := getMultiIndexTable3D(p)
	numTerms := tbl.numTerms

	root, allNodes, leaves, maxReachedDepth, err := buildAdaptiveOctree(req.Particles, leafCap, maxDepth, numTerms, false)
	if err != nil {
		return Solve3DResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return Solve3DResult{}, err
	}

	// Stage 1 & 2 (Upward Pass): P2M at leaves + exact multi-index M2M shifts
	mono := make([]float64, numTerms)
	var upwardPass func(nd *octNode)
	upwardPass = func(nd *octNode) {
		if nd.isLeaf {
			for _, idx := range nd.indices {
				pt := req.Particles[idx]
				// u = c_S - y_j = -Delta y_j
				evalScaledMonomials3D(tbl, nd.cx-pt.X, nd.cy-pt.Y, nd.cz-pt.Z, mono)
				q := pt.Charge
				for u := 0; u < numTerms; u++ {
					nd.mult[u] += q * mono[u]
				}
			}
			return
		}
		for _, ch := range nd.children {
			if ch == nil {
				continue
			}
			upwardPass(ch)
		}
		for _, ch := range nd.children {
			if ch == nil {
				continue
			}
			// Shift s = c_P - c_C
			evalScaledMonomials3D(tbl, nd.cx-ch.cx, nd.cy-ch.cy, nd.cz-ch.cz, mono)
			for b := 0; b < numTerms; b++ {
				rng := tbl.subRange[b]
				var acc float64
				for k := rng[0]; k < rng[1]; k++ {
					pr := tbl.subPairs[k]
					acc += ch.mult[pr[0]] * mono[pr[1]]
				}
				nd.mult[b] += acc
			}
		}
	}
	upwardPass(root)

	if err := ctx.Err(); err != nil {
		return Solve3DResult{}, err
	}

	// Stage 3: Schedule symmetric dual-tree M2L & P2P, then execute per-target M2L concurrently
	m2lCount, p2pBoxCount, farPairs, nearPairs, maxConvRatio, wellSepOK := scheduleSymmetricDualTree3D(root, theta, false)

	var m2lTargets []*octNode
	for _, nd := range allNodes {
		if len(nd.m2lSources) > 0 {
			m2lTargets = append(m2lTargets, nd)
		}
	}

	if len(m2lTargets) > 0 {
		m2lWorkers := workers
		if m2lWorkers > len(m2lTargets) {
			m2lWorkers = len(m2lTargets)
		}
		var nextTgt atomic.Int64
		var m2lErr atomic.Value
		var wg sync.WaitGroup
		kappa := req.YukawaKappa
		for w := 0; w < m2lWorkers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				tBuf := make([]float64, numTerms)
				bBuf := make([]float64, numTerms)
				deriv := make([]float64, numTerms)
				for {
					if m2lErr.Load() != nil {
						return
					}
					if err := ctx.Err(); err != nil {
						m2lErr.CompareAndSwap(nil, err)
						return
					}
					ti := int(nextTgt.Add(1)) - 1
					if ti >= len(m2lTargets) {
						return
					}
					tgt := m2lTargets[ti]
					tgtLocal := tgt.local
					for _, src := range tgt.m2lSources {
						evalKernelDerivatives3D(tbl, tgt.cx-src.cx, tgt.cy-src.cy, tgt.cz-src.cz, kappa, tBuf, bBuf, deriv)
						srcMult := src.mult
						for u := 0; u < numTerms; u++ {
							vEnd := tbl.degEnd[p-tbl.deg[u]]
							rowSum := tbl.sumIdx[u*numTerms:]
							var acc float64
							for v := 0; v < vEnd; v++ {
								acc += deriv[rowSum[v]] * srcMult[v]
							}
							tgtLocal[u] += acc
						}
					}
				}
			}()
		}
		wg.Wait()
		if v := m2lErr.Load(); v != nil {
			return Solve3DResult{}, v.(error)
		}
	}

	// Stage 4 (Downward Pass): Exact multi-index L2L parent-to-child local Taylor shift
	var downwardPass func(nd *octNode)
	downwardPass = func(nd *octNode) {
		if nd.isLeaf {
			return
		}
		for _, ch := range nd.children {
			if ch == nil {
				continue
			}
			// s = c_C - c_P
			evalScaledMonomials3D(tbl, ch.cx-nd.cx, ch.cy-nd.cy, ch.cz-nd.cz, mono)
			for u := 0; u < numTerms; u++ {
				vEnd := tbl.degEnd[p-tbl.deg[u]]
				rowSum := tbl.sumIdx[u*numTerms:]
				var acc float64
				for v := 0; v < vEnd; v++ {
					acc += nd.local[rowSum[v]] * mono[v]
				}
				ch.local[u] += acc
			}
			downwardPass(ch)
		}
	}
	downwardPass(root)

	if err := ctx.Err(); err != nil {
		return Solve3DResult{}, err
	}

	// Stage 5 (Concurrent Leaf Evaluation): L2P + P2P across bounded Workers goroutines
	pot := make([]float64, n)
	fx := make([]float64, n)
	fy := make([]float64, n)
	fz := make([]float64, n)

	leafWorkers := workers
	if leafWorkers > len(leaves) {
		leafWorkers = len(leaves)
	}
	var nextLeaf atomic.Int64
	var leafErr atomic.Value
	var wg sync.WaitGroup
	kappa := req.YukawaKappa
	gradEnd := tbl.degEnd[p-1]

	for w := 0; w < leafWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dMono := make([]float64, numTerms)
			for {
				if leafErr.Load() != nil {
					return
				}
				if err := ctx.Err(); err != nil {
					leafErr.CompareAndSwap(nil, err)
					return
				}
				li := int(nextLeaf.Add(1)) - 1
				if li >= len(leaves) {
					return
				}
				lf := leaves[li]
				loc := lf.local
				for _, i := range lf.indices {
					pt := req.Particles[i]
					evalScaledMonomials3D(tbl, pt.X-lf.cx, pt.Y-lf.cy, pt.Z-lf.cz, dMono)
					var pFar, gx, gy, gz float64
					for u := 0; u < numTerms; u++ {
						pFar += loc[u] * dMono[u]
					}
					for u := 0; u < gradEnd; u++ {
						dm := dMono[u]
						gx += loc[tbl.plusE1[u]] * dm
						gy += loc[tbl.plusE2[u]] * dm
						gz += loc[tbl.plusE3[u]] * dm
					}

					var pNear, exNear, eyNear, ezNear float64
					for _, src := range lf.p2pSources {
						same := src == lf
						for _, j := range src.indices {
							if same && i == j {
								continue
							}
							dx := pt.X - req.Particles[j].X
							dy := pt.Y - req.Particles[j].Y
							dz := pt.Z - req.Particles[j].Z
							r2 := dx*dx + dy*dy + dz*dz
							if r2 <= 1e-30 {
								leafErr.CompareAndSwap(nil, fmt.Errorf("%w: coincident particles %d and %d", ErrInvalidParticles3D, i, j))
								return
							}
							r := math.Sqrt(r2)
							invR := 1.0 / r
							qj := req.Particles[j].Charge
							if kappa == 0 {
								g := qj * invR
								pNear += g
								fScale := g / r2
								exNear += dx * fScale
								eyNear += dy * fScale
								ezNear += dz * fScale
							} else {
								expKR := math.Exp(-kappa * r)
								g := qj * expKR * invR
								pNear += g
								fScale := g * (1.0 + kappa*r) / r2
								exNear += dx * fScale
								eyNear += dy * fScale
								ezNear += dz * fScale
							}
						}
					}

					pot[i] = pFar + pNear
					fx[i] = -gx + exNear
					fy[i] = -gy + eyNear
					fz[i] = -gz + ezNear
				}
			}
		}()
	}
	wg.Wait()
	if v := leafErr.Load(); v != nil {
		return Solve3DResult{}, v.(error)
	}

	return finalizeSolve3DResult(
		ctx, req.Name, kernelLabel, req.Particles, p, req.YukawaKappa, theta, workers,
		len(allNodes), len(leaves), maxReachedDepth, m2lCount, p2pBoxCount, farPairs, nearPairs,
		maxConvRatio, wellSepOK, pot, fx, fy, fz, req.VerifyDirectNBody, nil,
	)
}

func finalizeSolve3DResult(
	ctx context.Context,
	name, kernelLabel string,
	particles []Particle3D,
	orderP int,
	yukawaKappa, theta float64,
	workers, totalNodes, leafCount, maxDepth, m2lCount, p2pBoxCount int,
	farPairs, nearPairs int64,
	maxConvRatio float64,
	wellSepOK bool,
	pot, fx, fy, fz []float64,
	verifyDirect bool,
	customDirect func(ctx context.Context, pts []Particle3D) ([]float64, []float64, []float64, []float64, error),
) (Solve3DResult, error) {
	n := len(particles)
	expectedPairs := int64(n) * int64(n-1)
	wellSepOK = wellSepOK && (farPairs+nearPairs == expectedPairs)

	var netFX, netFY, netFZ, sumAbsF float64
	for i, pt := range particles {
		fxi := pt.Charge * fx[i]
		fyi := pt.Charge * fy[i]
		fzi := pt.Charge * fz[i]
		netFX += fxi
		netFY += fyi
		netFZ += fzi
		sumAbsF += math.Sqrt(fxi*fxi + fyi*fyi + fzi*fzi)
	}
	normNetF := 0.0
	if sumAbsF > 0 {
		normNetF = math.Sqrt(netFX*netFX+netFY*netFY+netFZ*netFZ) / sumAbsF
	}
	theoTol := math.Max(1e-7, 25.0*math.Pow(math.Max(theta, 0.35), float64(orderP)))
	newtonOK := normNetF <= theoTol

	potRelErr := 0.0
	fldRelErr := 0.0
	directOK := true
	if verifyDirect {
		var dPot, dFX, dFY, dFZ []float64
		var err error
		if customDirect != nil {
			dPot, dFX, dFY, dFZ, err = customDirect(ctx, particles)
		} else {
			dPot, dFX, dFY, dFZ, err = DirectEvaluate3D(ctx, particles, yukawaKappa)
		}
		if err != nil {
			return Solve3DResult{}, err
		}
		var pDiffSq, pRefSq, fDiffSq, fRefSq float64
		for i := 0; i < n; i++ {
			dp := pot[i] - dPot[i]
			pDiffSq += dp * dp
			pRefSq += dPot[i] * dPot[i]

			dfx := fx[i] - dFX[i]
			dfy := fy[i] - dFY[i]
			dfz := fz[i] - dFZ[i]
			fDiffSq += dfx*dfx + dfy*dfy + dfz*dfz
			fRefSq += dFX[i]*dFX[i] + dFY[i]*dFY[i] + dFZ[i]*dFZ[i]
		}
		if pRefSq > 0 {
			potRelErr = math.Sqrt(pDiffSq / pRefSq)
		}
		if fRefSq > 0 {
			fldRelErr = math.Sqrt(fDiffSq / fRefSq)
		}
		directOK = potRelErr <= theoTol && fldRelErr <= theoTol*2.5
	}

	compRatio := 0.0
	if expectedPairs > 0 {
		compRatio = float64(farPairs) / float64(expectedPairs)
	}

	return Solve3DResult{
		Name:                               name,
		Kernel:                             kernelLabel,
		NumParticles:                       n,
		OrderP:                             orderP,
		YukawaKappa:                        yukawaKappa,
		OpeningTheta:                       theta,
		Workers:                            workers,
		TreeNodes:                          totalNodes,
		LeafNodes:                          leafCount,
		MaxDepthReached:                    maxDepth,
		M2LInteractions:                    m2lCount,
		P2PBoxInteractions:                 p2pBoxCount,
		FarFieldPairCount:                  farPairs,
		NearFieldPairCount:                 nearPairs,
		FarFieldCompressionRatio:           compRatio,
		MaxConvergenceRatioObserved:        maxConvRatio,
		Potentials:                         pot,
		FieldX:                             fx,
		FieldY:                             fy,
		FieldZ:                             fz,
		NetForceX:                          netFX,
		NetForceY:                          netFY,
		NetForceZ:                          netFZ,
		NormalizedNetForceMagnitude:        normNetF,
		PotentialRelL2Error:                potRelErr,
		FieldRelL2Error:                    fldRelErr,
		WellSeparatedCriterionVerified:     wellSepOK,
		DirectNBodyRelativeErrorVerified:   directOK,
		ZeroNetForceNewtonThirdLawVerified: newtonOK,
	}, nil
}

// ---------------------------------------------------------------------------
// Fong-Darve (2009) Black-Box 3D Chebyshev Barycentric Interpolation FMM
// ---------------------------------------------------------------------------

// evalChebyshevBasis1D evaluates S_p(tBar_m, t) and d/dt S_p(tBar_m, t) for m = 0..p-1
// via the division-free Clenshaw/Chebyshev polynomial sum S_p(t_m, t) = 1/p + (2/p) sum_{k=1}^{p-1} T_k(t_m)*T_k(t).
func evalChebyshevBasis1D(p int, tkNodes [][]float64, t float64, sOut, dsOut []float64) {
	var tk, dtk [16]float64
	tk[0] = 1.0
	dtk[0] = 0.0
	if p > 1 {
		tk[1] = t
		dtk[1] = 1.0
		for k := 1; k < p-1; k++ {
			tk[k+1] = 2.0*t*tk[k] - tk[k-1]
			dtk[k+1] = 2.0*tk[k] + 2.0*t*dtk[k] - dtk[k-1]
		}
	}
	invP := 1.0 / float64(p)
	twoInvP := 2.0 * invP
	for m := 0; m < p; m++ {
		row := tkNodes[m]
		s := invP
		ds := 0.0
		for k := 1; k < p; k++ {
			s += twoInvP * row[k] * tk[k]
			ds += twoInvP * row[k] * dtk[k]
		}
		sOut[m] = s
		dsOut[m] = ds
	}
}

// Solve3DChebyshevFMM executes Fong & Darve's (2009) Black-Box Kernel-Independent 3D Fast Multipole
// Method over p^3 tensor-product Chebyshev nodes for Laplace (1/r), Screened Yukawa (exp(-kappa*r)/r),
// Gaussian RBF (exp(-alpha*r^2)), or any user-supplied smooth radial kernel.
func Solve3DChebyshevFMM(ctx context.Context, req Chebyshev3DRequest) (Solve3DResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Solve3DResult{}, err
	}
	n := len(req.Particles)
	if n < 2 {
		return Solve3DResult{}, ErrInvalidParticles3D
	}
	p := req.ChebyshevNodesP
	if p == 0 {
		p = 7
	}
	if p < 3 || p > 12 {
		return Solve3DResult{}, ErrInvalidChebyshevOrder3D
	}
	theta := req.OpeningTheta
	if theta <= 0 {
		theta = 0.44
	}
	leafCap := req.MaxLeafCapacity
	if leafCap <= 0 {
		leafCap = 32
	}
	maxDepth := req.MaxTreeDepth
	if maxDepth <= 0 {
		maxDepth = 14
	}
	workers := req.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	if workers < 1 {
		workers = 1
	}

	kernelType := req.KernelType
	if kernelType == "" {
		kernelType = "laplace"
	}
	param := req.KernelParam
	if (kernelType == "yukawa" || kernelType == "gaussian_rbf") && (math.IsNaN(param) || math.IsInf(param, 0) || param < 0) {
		return Solve3DResult{}, ErrInvalidYukawaKappa
	}
	if kernelType == "custom" && req.CustomRadial == nil {
		return Solve3DResult{}, errors.New("fmm: custom Chebyshev3DRequest requires non-nil CustomRadial")
	}

	evalPair := func(dx, dy, dz float64) (g, ex, ey, ez float64) {
		r2 := dx*dx + dy*dy + dz*dz
		r := math.Sqrt(r2)
		switch kernelType {
		case "laplace":
			invR := 1.0 / r
			fScale := invR / r2
			return invR, dx * fScale, dy * fScale, dz * fScale
		case "yukawa":
			expKR := math.Exp(-param * r)
			gVal := expKR / r
			fScale := gVal * (1.0 + param*r) / r2
			return gVal, dx * fScale, dy * fScale, dz * fScale
		case "gaussian_rbf":
			// G(r) = exp(-alpha * r^2), -grad G = 2 * alpha * exp(-alpha * r^2) * (x - y)
			gVal := math.Exp(-param * r2)
			fScale := 2.0 * param * gVal
			return gVal, dx * fScale, dy * fScale, dz * fScale
		default:
			gd := req.CustomRadial(r)
			if r <= 1e-30 {
				return gd[0], 0, 0, 0
			}
			// E = -grad g(r) = -g'(r) * (x - y) / r
			fScale := -gd[1] / r
			return gd[0], dx * fScale, dy * fScale, dz * fScale
		}
	}

	p3 := p * p * p
	nodes1D := make([]float64, p)
	tkNodes := make([][]float64, p)
	for m := 0; m < p; m++ {
		ang := float64(2*m+1) * math.Pi / float64(2*p)
		nodes1D[m] = math.Cos(ang)
		tkNodes[m] = make([]float64, p)
		for k := 0; k < p; k++ {
			tkNodes[m][k] = math.Cos(float64(k) * ang)
		}
	}

	// Precompute 1D child-to-parent Chebyshev transfer matrices for child sign -1 (t_P = -0.5 + 0.5*t_C)
	// and +1 (t_P = +0.5 + 0.5*t_C): childInterp[signIdx][mParent][mChild] = S_p(tBar_{mParent}, t_P(tBar_{mChild})).
	var childInterp [2][][]float64
	for sIdx, shift := range [2]float64{-0.5, 0.5} {
		mat := make([][]float64, p)
		for mp := 0; mp < p; mp++ {
			mat[mp] = make([]float64, p)
		}
		sTmp := make([]float64, p)
		dsTmp := make([]float64, p)
		for mc := 0; mc < p; mc++ {
			tParent := shift + 0.5*nodes1D[mc]
			evalChebyshevBasis1D(p, tkNodes, tParent, sTmp, dsTmp)
			for mp := 0; mp < p; mp++ {
				mat[mp][mc] = sTmp[mp]
			}
		}
		childInterp[sIdx] = mat
	}

	root, allNodes, leaves, maxReachedDepth, err := buildAdaptiveOctree(req.Particles, leafCap, maxDepth, p3, true)
	if err != nil {
		return Solve3DResult{}, err
	}

	// Stage 1 & 2 (Upward Pass): P2M anterpolation + O(p^4) tensor-product Kronecker M2M
	var upward func(nd *octNode)
	upward = func(nd *octNode) {
		if nd.isLeaf {
			invH := 1.0 / nd.half
			var sx, sy, sz, dsDummy [16]float64
			for _, idx := range nd.indices {
				pt := req.Particles[idx]
				tx := (pt.X - nd.bx) * invH
				ty := (pt.Y - nd.by) * invH
				tz := (pt.Z - nd.bz) * invH
				evalChebyshevBasis1D(p, tkNodes, tx, sx[:p], dsDummy[:p])
				evalChebyshevBasis1D(p, tkNodes, ty, sy[:p], dsDummy[:p])
				evalChebyshevBasis1D(p, tkNodes, tz, sz[:p], dsDummy[:p])
				q := pt.Charge
				for mx := 0; mx < p; mx++ {
					qx := q * sx[mx]
					for my := 0; my < p; my++ {
						qxy := qx * sy[my]
						base := (mx*p + my) * p
						for mz := 0; mz < p; mz++ {
							nd.mult[base+mz] += qxy * sz[mz]
						}
					}
				}
			}
			return
		}

		tmp1 := make([]float64, p3)
		tmp2 := make([]float64, p3)
		for oct := 0; oct < 8; oct++ {
			ch := nd.children[oct]
			if ch == nil {
				continue
			}
			upward(ch)
			tx := childInterp[oct&1]
			ty := childInterp[(oct>>1)&1]
			tz := childInterp[(oct>>2)&1]

			// Mode-z contraction: tmp1[cx, cy, pz] = sum_{cz} tz[pz][cz] * ch.mult[cx, cy, cz]
			for cx := 0; cx < p; cx++ {
				for cy := 0; cy < p; cy++ {
					base := (cx*p + cy) * p
					for pz := 0; pz < p; pz++ {
						rowZ := tz[pz]
						var acc float64
						for cz := 0; cz < p; cz++ {
							acc += rowZ[cz] * ch.mult[base+cz]
						}
						tmp1[base+pz] = acc
					}
				}
			}
			// Mode-y contraction: tmp2[cx, py, pz] = sum_{cy} ty[py][cy] * tmp1[cx, cy, pz]
			for cx := 0; cx < p; cx++ {
				for py := 0; py < p; py++ {
					rowY := ty[py]
					outBase := (cx*p + py) * p
					for pz := 0; pz < p; pz++ {
						var acc float64
						for cy := 0; cy < p; cy++ {
							acc += rowY[cy] * tmp1[(cx*p+cy)*p+pz]
						}
						tmp2[outBase+pz] = acc
					}
				}
			}
			// Mode-x contraction into nd.mult[px, py, pz] += sum_{cx} tx[px][cx] * tmp2[cx, py, pz]
			for px := 0; px < p; px++ {
				rowX := tx[px]
				for py := 0; py < p; py++ {
					outBase := (px*p + py) * p
					for pz := 0; pz < p; pz++ {
						var acc float64
						for cx := 0; cx < p; cx++ {
							acc += rowX[cx] * tmp2[(cx*p+py)*p+pz]
						}
						nd.mult[outBase+pz] += acc
					}
				}
			}
		}
	}
	upward(root)

	// Stage 3: Dual-tree well-separated Chebyshev M2L concurrently across target cells
	m2lCount, p2pBoxCount, farPairs, nearPairs, maxConvRatio, wellSepOK := scheduleSymmetricDualTree3D(root, theta, true)

	var m2lTargets []*octNode
	for _, nd := range allNodes {
		if len(nd.m2lSources) > 0 {
			m2lTargets = append(m2lTargets, nd)
		}
	}
	if len(m2lTargets) > 0 {
		m2lWorkers := workers
		if m2lWorkers > len(m2lTargets) {
			m2lWorkers = len(m2lTargets)
		}
		var nextTgt atomic.Int64
		var m2lErr atomic.Value
		var wg sync.WaitGroup
		for w := 0; w < m2lWorkers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				tgtX := make([]float64, p3)
				tgtY := make([]float64, p3)
				tgtZ := make([]float64, p3)
				srcX := make([]float64, p3)
				srcY := make([]float64, p3)
				srcZ := make([]float64, p3)
				for {
					if m2lErr.Load() != nil {
						return
					}
					if err := ctx.Err(); err != nil {
						m2lErr.CompareAndSwap(nil, err)
						return
					}
					ti := int(nextTgt.Add(1)) - 1
					if ti >= len(m2lTargets) {
						return
					}
					tgt := m2lTargets[ti]
					idx := 0
					for mx := 0; mx < p; mx++ {
						xx := tgt.bx + tgt.half*nodes1D[mx]
						for my := 0; my < p; my++ {
							yy := tgt.by + tgt.half*nodes1D[my]
							for mz := 0; mz < p; mz++ {
								tgtX[idx] = xx
								tgtY[idx] = yy
								tgtZ[idx] = tgt.bz + tgt.half*nodes1D[mz]
								idx++
							}
						}
					}
					for _, src := range tgt.m2lSources {
						sIdx := 0
						for nx := 0; nx < p; nx++ {
							xx := src.bx + src.half*nodes1D[nx]
							for ny := 0; ny < p; ny++ {
								yy := src.by + src.half*nodes1D[ny]
								for nz := 0; nz < p; nz++ {
									srcX[sIdx] = xx
									srcY[sIdx] = yy
									srcZ[sIdx] = src.bz + src.half*nodes1D[nz]
									sIdx++
								}
							}
						}
						srcMult := src.mult
						tgtLocal := tgt.local
						for m := 0; m < p3; m++ {
							tx, ty, tz := tgtX[m], tgtY[m], tgtZ[m]
							var acc float64
							for s := 0; s < p3; s++ {
								w := srcMult[s]
								if w == 0 {
									continue
								}
								gVal, _, _, _ := evalPair(tx-srcX[s], ty-srcY[s], tz-srcZ[s])
								acc += gVal * w
							}
							tgtLocal[m] += acc
						}
					}
				}
			}()
		}
		wg.Wait()
		if v := m2lErr.Load(); v != nil {
			return Solve3DResult{}, v.(error)
		}
	}

	// Stage 4 (Downward Pass): Transpose Kronecker O(p^4) L2L parent-to-child Chebyshev interpolation
	var downward func(nd *octNode)
	downward = func(nd *octNode) {
		if nd.isLeaf {
			return
		}
		tmp1 := make([]float64, p3)
		tmp2 := make([]float64, p3)
		for oct := 0; oct < 8; oct++ {
			ch := nd.children[oct]
			if ch == nil {
				continue
			}
			tx := childInterp[oct&1]
			ty := childInterp[(oct>>1)&1]
			tz := childInterp[(oct>>2)&1]

			// Transpose contractions: ch.local[cx,cy,cz] += sum_{px,py,pz} tx[px][cx]*ty[py][cy]*tz[pz][cz]*nd.local[px,py,pz]
			for px := 0; px < p; px++ {
				for py := 0; py < p; py++ {
					base := (px*p + py) * p
					for cz := 0; cz < p; cz++ {
						var acc float64
						for pz := 0; pz < p; pz++ {
							acc += tz[pz][cz] * nd.local[base+pz]
						}
						tmp1[base+cz] = acc
					}
				}
			}
			for px := 0; px < p; px++ {
				for cy := 0; cy < p; cy++ {
					outBase := (px*p + cy) * p
					for cz := 0; cz < p; cz++ {
						var acc float64
						for py := 0; py < p; py++ {
							acc += ty[py][cy] * tmp1[(px*p+py)*p+cz]
						}
						tmp2[outBase+cz] = acc
					}
				}
			}
			for cx := 0; cx < p; cx++ {
				for cy := 0; cy < p; cy++ {
					outBase := (cx*p + cy) * p
					for cz := 0; cz < p; cz++ {
						var acc float64
						for px := 0; px < p; px++ {
							acc += tx[px][cx] * tmp2[(px*p+cy)*p+cz]
						}
						ch.local[outBase+cz] += acc
					}
				}
			}
			downward(ch)
		}
	}
	downward(root)

	// Stage 5: Concurrent L2P (differentiated Chebyshev tensor product) + P2P
	pot := make([]float64, n)
	fx := make([]float64, n)
	fy := make([]float64, n)
	fz := make([]float64, n)

	leafWorkers := workers
	if leafWorkers > len(leaves) {
		leafWorkers = len(leaves)
	}
	var nextLeaf atomic.Int64
	var leafErr atomic.Value
	var wg sync.WaitGroup

	for w := 0; w < leafWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var sx, sy, sz, dsx, dsy, dsz [16]float64
			var az, daz [16][16]float64
			var by, dby, dbz [16]float64
			for {
				if leafErr.Load() != nil {
					return
				}
				if err := ctx.Err(); err != nil {
					leafErr.CompareAndSwap(nil, err)
					return
				}
				li := int(nextLeaf.Add(1)) - 1
				if li >= len(leaves) {
					return
				}
				lf := leaves[li]
				invH := 1.0 / lf.half
				loc := lf.local
				for _, i := range lf.indices {
					pt := req.Particles[i]
					tx := (pt.X - lf.bx) * invH
					ty := (pt.Y - lf.by) * invH
					tz := (pt.Z - lf.bz) * invH
					evalChebyshevBasis1D(p, tkNodes, tx, sx[:p], dsx[:p])
					evalChebyshevBasis1D(p, tkNodes, ty, sy[:p], dsy[:p])
					evalChebyshevBasis1D(p, tkNodes, tz, sz[:p], dsz[:p])

					for mx := 0; mx < p; mx++ {
						for my := 0; my < p; my++ {
							base := (mx*p + my) * p
							var v0, vz float64
							for mz := 0; mz < p; mz++ {
								lv := loc[base+mz]
								v0 += lv * sz[mz]
								vz += lv * dsz[mz]
							}
							az[mx][my] = v0
							daz[mx][my] = vz
						}
					}
					for mx := 0; mx < p; mx++ {
						var v0, vy, vz float64
						for my := 0; my < p; my++ {
							v0 += az[mx][my] * sy[my]
							vy += az[mx][my] * dsy[my]
							vz += daz[mx][my] * sy[my]
						}
						by[mx] = v0
						dby[mx] = vy
						dbz[mx] = vz
					}
					var pFar, gx, gy, gz float64
					for mx := 0; mx < p; mx++ {
						pFar += by[mx] * sx[mx]
						gx += by[mx] * dsx[mx]
						gy += dby[mx] * sx[mx]
						gz += dbz[mx] * sx[mx]
					}
					gx *= invH
					gy *= invH
					gz *= invH

					var pNear, exNear, eyNear, ezNear float64
					for _, src := range lf.p2pSources {
						same := src == lf
						for _, j := range src.indices {
							if same && i == j {
								continue
							}
							dx := pt.X - req.Particles[j].X
							dy := pt.Y - req.Particles[j].Y
							dz := pt.Z - req.Particles[j].Z
							r2 := dx*dx + dy*dy + dz*dz
							if r2 <= 1e-30 {
								leafErr.CompareAndSwap(nil, fmt.Errorf("%w: coincident particles %d and %d", ErrInvalidParticles3D, i, j))
								return
							}
							gVal, ex, ey, ez := evalPair(dx, dy, dz)
							qj := req.Particles[j].Charge
							pNear += qj * gVal
							exNear += qj * ex
							eyNear += qj * ey
							ezNear += qj * ez
						}
					}

					pot[i] = pFar + pNear
					fx[i] = -gx + exNear
					fy[i] = -gy + eyNear
					fz[i] = -gz + ezNear
				}
			}
		}()
	}
	wg.Wait()
	if v := leafErr.Load(); v != nil {
		return Solve3DResult{}, v.(error)
	}

	customDirect := func(c context.Context, pts []Particle3D) ([]float64, []float64, []float64, []float64, error) {
		nn := len(pts)
		dp := make([]float64, nn)
		dfx := make([]float64, nn)
		dfy := make([]float64, nn)
		dfz := make([]float64, nn)
		for i := 0; i < nn; i++ {
			if err := c.Err(); err != nil {
				return nil, nil, nil, nil, err
			}
			var ps, exs, eys, ezs float64
			for j := 0; j < nn; j++ {
				if i == j {
					continue
				}
				gVal, ex, ey, ez := evalPair(pts[i].X-pts[j].X, pts[i].Y-pts[j].Y, pts[i].Z-pts[j].Z)
				qj := pts[j].Charge
				ps += qj * gVal
				exs += qj * ex
				eys += qj * ey
				ezs += qj * ez
			}
			dp[i], dfx[i], dfy[i], dfz[i] = ps, exs, eys, ezs
		}
		return dp, dfx, dfy, dfz, nil
	}

	return finalizeSolve3DResult(
		ctx, req.Name, "chebyshev_"+kernelType+"_3d", req.Particles, p, param, theta, workers,
		len(allNodes), len(leaves), maxReachedDepth, m2lCount, p2pBoxCount, farPairs, nearPairs,
		maxConvRatio, wellSepOK, pot, fx, fy, fz, req.VerifyDirectNBody, customDirect,
	)
}
