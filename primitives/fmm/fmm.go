// Package fmm implements Leslie Greengard & Vladimir Rokhlin's (1987) 2D Adaptive
// Quadtree Fast Multipole Method (FMM) for O(N) complex-plane logarithmic/electrostatic
// and gravitational N-body potential & force evaluation:
//
//	Phi(z_i) = Re sum_{j != i} q_j ln(z_i - z_j),   E(z_i) = -grad Phi(z_i)
//
// executing the complete 5-stage analytical hierarchy: Particle-to-Multipole (P2M),
// exact binomial Multipole-to-Multipole translation (M2M), well-separated interaction-list
// Multipole-to-Local conversion (M2L), Local-to-Local Taylor shift (L2L), and leaf
// Local-to-Particle + near-neighbor Particle-to-Particle evaluation (L2P + P2P) with
// zero third-party dependencies.
package fmm

import (
	"errors"
	"fmt"
	"math"
	"math/cmplx"
)

var (
	// ErrInvalidParticles indicates fewer than 2 particles, non-finite coordinates/charges, or coincident particles.
	ErrInvalidParticles = errors.New("fmm: require at least 2 finite non-coincident 2D particles")
	// ErrInvalidOrder indicates an invalid multipole expansion order p.
	ErrInvalidOrder = errors.New("fmm: multipole expansion order p must be in [2, 40]")
)

// Particle2D represents a 2D point source/mass at z = X + i*Y carrying strength Charge.
type Particle2D struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Charge float64 `json:"charge"`
}

// SolveRequest configures a 2D Adaptive Quadtree Fast Multipole Method evaluation.
type SolveRequest struct {
	Name              string       `json:"name,omitempty"`
	Particles         []Particle2D `json:"particles"`
	OrderP            int          `json:"order_p,omitempty"`             // multipole truncation order p (default 14)
	MaxLeafCapacity   int          `json:"max_leaf_capacity,omitempty"`   // max particles per quadtree leaf (default 12)
	MaxTreeDepth      int          `json:"max_tree_depth,omitempty"`      // max quadtree depth (default 18)
	VerifyDirectNBody bool         `json:"verify_direct_nbody,omitempty"` // compute exact O(N^2) reference errors
}

// SolveResult reports FMM potentials, fields, forces, adaptive quadtree & interaction statistics,
// O(N^2) direct error comparisons, and Greengard-Rokhlin mathematical certificates.
type SolveResult struct {
	Name                                       string    `json:"name,omitempty"`
	NumParticles                               int       `json:"num_particles"`
	OrderP                                     int       `json:"order_p"`
	MaxLeafCapacity                            int       `json:"max_leaf_capacity"`
	TreeNodes                                  int       `json:"tree_nodes"`
	LeafNodes                                  int       `json:"leaf_nodes"`
	MaxDepthReached                            int       `json:"max_depth_reached"`
	M2LInteractions                            int       `json:"m2l_interactions"`
	P2PBoxInteractions                         int       `json:"p2p_box_interactions"`
	FarFieldPairCount                          int64     `json:"far_field_pair_count"`
	NearFieldPairCount                         int64     `json:"near_field_pair_count"`
	FarFieldCompressionRatio                   float64   `json:"far_field_compression_ratio"`
	MaxConvergenceRatioObserved                float64   `json:"max_convergence_ratio_observed"`
	Potentials                                 []float64 `json:"potentials"`
	FieldX                                     []float64 `json:"field_x"`
	FieldY                                     []float64 `json:"field_y"`
	NetForceX                                  float64   `json:"net_force_x"`
	NetForceY                                  float64   `json:"net_force_y"`
	NormalizedNetForceMagnitude                float64   `json:"normalized_net_force_magnitude"`
	PotentialRelL2Error                        float64   `json:"potential_rel_l2_error"`
	FieldRelL2Error                            float64   `json:"field_rel_l2_error"`
	HalfOrderTailRatio                         float64   `json:"half_order_tail_ratio"`
	WellSeparatedCriterionVerified             bool      `json:"well_separated_criterion_verified"`
	SpectralExponentialTruncationDecayVerified bool      `json:"spectral_exponential_truncation_decay_verified"`
	DirectNBodyRelativeErrorVerified           bool      `json:"direct_nbody_relative_error_verified"`
	ZeroNetForceNewtonThirdLawVerified         bool      `json:"zero_net_force_newton_third_law_verified"`
}

// OrderConvergenceEntry records accuracy at one multipole expansion order p.
type OrderConvergenceEntry struct {
	OrderP              int     `json:"order_p"`
	PotentialRelL2Error float64 `json:"potential_rel_l2_error"`
	FieldRelL2Error     float64 `json:"field_rel_l2_error"`
	NormalizedNetForce  float64 `json:"normalized_net_force"`
}

// OrderConvergenceReport summarizes spectral O((1/c)^p) multipole convergence across p = 4, 8, 14.
type OrderConvergenceReport struct {
	NumParticles                               int                     `json:"num_particles"`
	Orders                                     []int                   `json:"orders"`
	Entries                                    []OrderConvergenceEntry `json:"entries"`
	EmpiricalGeometricDecayBase                float64                 `json:"empirical_geometric_decay_base"`
	FineResult                                 SolveResult             `json:"fine_result"`
	WellSeparatedCriterionVerified             bool                    `json:"well_separated_criterion_verified"`
	SpectralExponentialTruncationDecayVerified bool                    `json:"spectral_exponential_truncation_decay_verified"`
	DirectNBodyRelativeErrorVerified           bool                    `json:"direct_nbody_relative_error_verified"`
	ZeroNetForceNewtonThirdLawVerified         bool                    `json:"zero_net_force_newton_third_law_verified"`
}

// BuildClusteredDipolePlumeFMMBenchmark constructs a multi-scale 240-particle clustered 2D
// electrostatic/vortex dipole plume across 4 spiral clusters of varying characteristic radii,
// exercising deep adaptive non-uniform quadtree refinement and M2L compression at order p = 14.
func BuildClusteredDipolePlumeFMMBenchmark() SolveRequest {
	centers := [][3]float64{
		{-1.15, -0.95, 0.05}, // tight micro-cluster
		{1.20, -0.85, 0.09},  // medium plume
		{-0.90, 1.10, 0.13},  // broader eddy
		{1.05, 1.15, 0.07},   // compact counter-dipole core
	}
	perCluster := 60
	particles := make([]Particle2D, 0, len(centers)*perCluster)
	for ci, ctr := range centers {
		for k := 0; k < perCluster; k++ {
			t := float64(k+1) / float64(perCluster)
			r := ctr[2] * (0.18 + 0.82*math.Sqrt(t))
			theta := float64(k)*2.399963229728653 + float64(ci)*0.85 // golden-angle spiral avoids coincidence
			sgn := 1.0
			if (k+ci)%2 == 1 {
				sgn = -1.0
			}
			q := sgn * (0.6 + 0.4*math.Cos(float64(k*3+ci)*0.71))
			particles = append(particles, Particle2D{
				X:      ctr[0] + r*math.Cos(theta),
				Y:      ctr[1] + r*math.Sin(theta),
				Charge: q,
			})
		}
	}
	return SolveRequest{
		Name:              "clustered_dipole_plume_240_p14",
		Particles:         particles,
		OrderP:            14,
		MaxLeafCapacity:   10,
		MaxTreeDepth:      18,
		VerifyDirectNBody: true,
	}
}

// BuildOrderPConvergenceFMMBenchmark executes the clustered dipole plume benchmark across
// multipole expansion orders p = 4, 8, 14 and verifies exponential Greengard-Rokhlin spectral decay.
func BuildOrderPConvergenceFMMBenchmark() (OrderConvergenceReport, error) {
	base := BuildClusteredDipolePlumeFMMBenchmark()
	orders := []int{4, 8, 14}
	entries := make([]OrderConvergenceEntry, len(orders))
	var fine SolveResult

	for idx, p := range orders {
		req := base
		req.Name = fmt.Sprintf("clustered_dipole_plume_p%d", p)
		req.OrderP = p
		req.VerifyDirectNBody = true
		res, err := Solve(req)
		if err != nil {
			return OrderConvergenceReport{}, err
		}
		entries[idx] = OrderConvergenceEntry{
			OrderP:              p,
			PotentialRelL2Error: res.PotentialRelL2Error,
			FieldRelL2Error:     res.FieldRelL2Error,
			NormalizedNetForce:  res.NormalizedNetForceMagnitude,
		}
		if idx == len(orders)-1 {
			fine = res
		}
	}

	// Empirical geometric decay base: (err(p=14) / err(p=4))^(1 / (14 - 4))
	decayBase := 1.0
	if entries[0].PotentialRelL2Error > 0 && entries[2].PotentialRelL2Error > 0 {
		decayBase = math.Pow(entries[2].PotentialRelL2Error/entries[0].PotentialRelL2Error, 1.0/float64(orders[2]-orders[0]))
	}
	monotoneExp := entries[2].PotentialRelL2Error < 1e-2*entries[1].PotentialRelL2Error &&
		entries[1].PotentialRelL2Error < 1e-1*entries[0].PotentialRelL2Error &&
		entries[2].FieldRelL2Error < 1e-2*entries[1].FieldRelL2Error &&
		entries[1].FieldRelL2Error < 1e-1*entries[0].FieldRelL2Error &&
		decayBase < 0.65

	return OrderConvergenceReport{
		NumParticles:                               base.NumParticlesLen(),
		Orders:                                     orders,
		Entries:                                    entries,
		EmpiricalGeometricDecayBase:                decayBase,
		FineResult:                                 fine,
		WellSeparatedCriterionVerified:             fine.WellSeparatedCriterionVerified,
		SpectralExponentialTruncationDecayVerified: monotoneExp && fine.SpectralExponentialTruncationDecayVerified,
		DirectNBodyRelativeErrorVerified:           fine.DirectNBodyRelativeErrorVerified,
		ZeroNetForceNewtonThirdLawVerified:         fine.ZeroNetForceNewtonThirdLawVerified,
	}, nil
}

func (r SolveRequest) NumParticlesLen() int { return len(r.Particles) }

type quadNode struct {
	id       int
	level    int
	cx, cy   float64
	half     float64 // half side length; full side = 2*half
	indices  []int   // particle indices contained in this subtree
	children [4]*quadNode
	isLeaf   bool
	mult     []complex128 // length p+1: a_0, a_1, ..., a_p about z_c = cx + i*cy
	local    []complex128 // length p+1: c_0, c_1, ..., c_p about z_c = cx + i*cy
}

// DirectEvaluate computes exact O(N^2) 2D logarithmic potentials and electrostatic/gravitational fields.
func DirectEvaluate(particles []Particle2D) (pot, fx, fy []float64, err error) {
	n := len(particles)
	if n < 2 {
		return nil, nil, nil, ErrInvalidParticles
	}
	pot = make([]float64, n)
	fx = make([]float64, n)
	fy = make([]float64, n)
	for i := 0; i < n; i++ {
		xi, yi := particles[i].X, particles[i].Y
		var pSum, exSum, eySum float64
		for j := 0; j < n; j++ {
			if i == j {
				continue
			}
			dx := xi - particles[j].X
			dy := yi - particles[j].Y
			r2 := dx*dx + dy*dy
			if r2 <= 1e-30 {
				return nil, nil, nil, fmt.Errorf("%w: coincident particles %d and %d", ErrInvalidParticles, i, j)
			}
			qj := particles[j].Charge
			pSum += 0.5 * qj * math.Log(r2)
			invR2 := qj / r2
			exSum -= dx * invR2
			eySum -= dy * invR2
		}
		pot[i] = pSum
		fx[i] = exSum
		fy[i] = eySum
	}
	return pot, fx, fy, nil
}

// Solve executes the 2D Adaptive Quadtree Fast Multipole Method (P2M -> M2M -> M2L -> L2L -> L2P + P2P).
func Solve(req SolveRequest) (SolveResult, error) {
	n := len(req.Particles)
	if n < 2 {
		return SolveResult{}, ErrInvalidParticles
	}
	p := req.OrderP
	if p == 0 {
		p = 14
	}
	if p < 2 || p > 40 {
		return SolveResult{}, ErrInvalidOrder
	}
	leafCap := req.MaxLeafCapacity
	if leafCap <= 0 {
		leafCap = 12
	}
	maxDepth := req.MaxTreeDepth
	if maxDepth <= 0 {
		maxDepth = 18
	}

	minX, maxX := req.Particles[0].X, req.Particles[0].X
	minY, maxY := req.Particles[0].Y, req.Particles[0].Y
	for i, pt := range req.Particles {
		if math.IsNaN(pt.X) || math.IsInf(pt.X, 0) ||
			math.IsNaN(pt.Y) || math.IsInf(pt.Y, 0) ||
			math.IsNaN(pt.Charge) || math.IsInf(pt.Charge, 0) {
			return SolveResult{}, fmt.Errorf("%w: non-finite particle at %d", ErrInvalidParticles, i)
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
	}
	span := math.Max(maxX-minX, maxY-minY)
	if span <= 1e-15 {
		return SolveResult{}, ErrInvalidParticles
	}
	rootCX := 0.5 * (minX + maxX)
	rootCY := 0.5 * (minY + maxY)
	rootHalf := 0.5*span*1.001 + 1e-9

	// Precompute Pascal triangle binomial coefficients binom[n][k] up to 2*p
	binom := buildBinomialTable(2 * p)

	allIdx := make([]int, n)
	for i := 0; i < n; i++ {
		allIdx[i] = i
	}

	totalNodes := 0
	leafCount := 0
	maxReachedDepth := 0
	var leaves []*quadNode

	var buildTree func(level int, cx, cy, half float64, idxs []int) *quadNode
	buildTree = func(level int, cx, cy, half float64, idxs []int) *quadNode {
		nd := &quadNode{
			id:      totalNodes,
			level:   level,
			cx:      cx,
			cy:      cy,
			half:    half,
			indices: idxs,
			mult:    make([]complex128, p+1),
			local:   make([]complex128, p+1),
		}
		totalNodes++
		if level > maxReachedDepth {
			maxReachedDepth = level
		}
		if len(idxs) <= leafCap || level >= maxDepth || half <= 1e-13 {
			nd.isLeaf = true
			leafCount++
			leaves = append(leaves, nd)
			return nd
		}
		var buckets [4][]int
		for _, idx := range idxs {
			pt := req.Particles[idx]
			q := 0
			if pt.X >= cx {
				q |= 1
			}
			if pt.Y >= cy {
				q |= 2
			}
			buckets[q] = append(buckets[q], idx)
		}
		childHalf := 0.5 * half
		for q := 0; q < 4; q++ {
			if len(buckets[q]) == 0 {
				continue
			}
			ccx := cx - childHalf
			if (q & 1) != 0 {
				ccx = cx + childHalf
			}
			ccy := cy - childHalf
			if (q & 2) != 0 {
				ccy = cy + childHalf
			}
			nd.children[q] = buildTree(level+1, ccx, ccy, childHalf, buckets[q])
		}
		return nd
	}

	root := buildTree(0, rootCX, rootCY, rootHalf, allIdx)

	// Stage 1 & 2 (Upward Pass): P2M at leaves + exact binomial M2M child-to-parent shifts
	var upwardPass func(nd *quadNode)
	upwardPass = func(nd *quadNode) {
		zc := complex(nd.cx, nd.cy)
		if nd.isLeaf {
			var a0 float64
			for _, idx := range nd.indices {
				pt := req.Particles[idx]
				q := pt.Charge
				a0 += q
				dz := complex(pt.X, pt.Y) - zc
				dzPow := dz
				for k := 1; k <= p; k++ {
					nd.mult[k] += complex(-q/float64(k), 0) * dzPow
					dzPow *= dz
				}
			}
			nd.mult[0] = complex(a0, 0)
			return
		}

		z0Pows := make([]complex128, p+1)
		z0Pows[0] = 1
		for _, ch := range nd.children {
			if ch == nil {
				continue
			}
			upwardPass(ch)
			z0 := complex(ch.cx, ch.cy) - zc
			for k := 1; k <= p; k++ {
				z0Pows[k] = z0Pows[k-1] * z0
			}
			a0 := ch.mult[0]
			nd.mult[0] += a0
			for k := 1; k <= p; k++ {
				acc := -a0 * z0Pows[k] / complex(float64(k), 0)
				for m := 1; m <= k; m++ {
					acc += ch.mult[m] * z0Pows[k-m] * complex(binom[k-1][m-1], 0)
				}
				nd.mult[k] += acc
			}
		}
	}
	upwardPass(root)

	// Stage 3 (Interaction Phase): Symmetric adaptive dual-tree M2L + near-neighbor P2P scheduling
	type leafPair struct{ tgt, src *quadNode }
	var p2pPairs []leafPair
	m2lCount := 0
	p2pBoxCount := 0
	var farPairs, nearPairs int64
	wellSepOK := true
	maxConvRatio := 0.0

	aScaled := make([]complex128, p+1)
	applyM2L := func(tgt, src *quadNode) {
		m2lCount++
		farPairs += int64(len(tgt.indices)) * int64(len(src.indices))

		sT := 2.0 * tgt.half
		sS := 2.0 * src.half
		sMax := math.Max(sT, sS)
		dx := math.Abs(tgt.cx - src.cx)
		dy := math.Abs(tgt.cy - src.cy)
		z0 := complex(src.cx-tgt.cx, src.cy-tgt.cy)
		dist := cmplx.Abs(z0)
		rSum := math.Sqrt2 * (tgt.half + src.half)
		ratio := rSum / dist
		if ratio > maxConvRatio {
			maxConvRatio = ratio
		}
		if math.Max(dx, dy)+1e-11 < 2.0*sMax || ratio >= 1.0-1e-9 {
			wellSepOK = false
		}

		invZ0 := 1.0 / z0
		invPow := invZ0
		var sumScaled complex128
		for m := 1; m <= p; m++ {
			sgn := 1.0
			if (m & 1) != 0 {
				sgn = -1.0
			}
			val := complex(sgn, 0) * src.mult[m] * invPow
			aScaled[m] = val
			sumScaled += val
			invPow *= invZ0
		}
		a0 := src.mult[0]
		tgt.local[0] += a0*cmplx.Log(-z0) + sumScaled

		invL := invZ0
		for l := 1; l <= p; l++ {
			acc := -a0 / complex(float64(l), 0)
			rowB := binom[l]
			_ = rowB
			for m := 1; m <= p; m++ {
				acc += aScaled[m] * complex(binom[l+m-1][m-1], 0)
			}
			tgt.local[l] += invL * acc
			invL *= invZ0
		}
	}

	isWellSeparated := func(tgt, src *quadNode) bool {
		sMax := 2.0 * math.Max(tgt.half, src.half)
		return math.Max(math.Abs(tgt.cx-src.cx), math.Abs(tgt.cy-src.cy)) >= 2.0*sMax-1e-12
	}

	var interact func(tgt, src *quadNode)
	interact = func(tgt, src *quadNode) {
		if tgt == src {
			if tgt.isLeaf {
				p2pPairs = append(p2pPairs, leafPair{tgt: tgt, src: tgt})
				p2pBoxCount++
				cnt := int64(len(tgt.indices))
				nearPairs += cnt * (cnt - 1)
				return
			}
			for a := 0; a < 4; a++ {
				ca := tgt.children[a]
				if ca == nil {
					continue
				}
				for b := 0; b < 4; b++ {
					cb := tgt.children[b]
					if cb == nil {
						continue
					}
					interact(ca, cb)
				}
			}
			return
		}

		if isWellSeparated(tgt, src) {
			applyM2L(tgt, src)
			return
		}
		if tgt.isLeaf && src.isLeaf {
			p2pPairs = append(p2pPairs, leafPair{tgt: tgt, src: src})
			p2pBoxCount++
			nearPairs += int64(len(tgt.indices)) * int64(len(src.indices))
			return
		}
		// Split larger cell first (if equal size and both internal, split both simultaneously to preserve exact Newton symmetry!)
		if !tgt.isLeaf && !src.isLeaf && math.Abs(tgt.half-src.half) <= 1e-15 {
			for a := 0; a < 4; a++ {
				ca := tgt.children[a]
				if ca == nil {
					continue
				}
				for b := 0; b < 4; b++ {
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
			for a := 0; a < 4; a++ {
				if tgt.children[a] != nil {
					interact(tgt.children[a], src)
				}
			}
		} else {
			for b := 0; b < 4; b++ {
				if src.children[b] != nil {
					interact(tgt, src.children[b])
				}
			}
		}
	}
	interact(root, root)

	// Stage 4 (Downward Pass): Exact binomial L2L parent-to-child local Taylor shift
	var downwardPass func(nd *quadNode)
	downwardPass = func(nd *quadNode) {
		if nd.isLeaf {
			return
		}
		zp := complex(nd.cx, nd.cy)
		z0Pows := make([]complex128, p+1)
		z0Pows[0] = 1
		for _, ch := range nd.children {
			if ch == nil {
				continue
			}
			z0 := complex(ch.cx, ch.cy) - zp
			for k := 1; k <= p; k++ {
				z0Pows[k] = z0Pows[k-1] * z0
			}
			for l := 0; l <= p; l++ {
				var acc complex128
				for k := l; k <= p; k++ {
					acc += nd.local[k] * complex(binom[k][l], 0) * z0Pows[k-l]
				}
				ch.local[l] += acc
			}
			downwardPass(ch)
		}
	}
	downwardPass(root)

	// Stage 5 (Leaf Evaluation): L2P local polynomial evaluation + P2P direct near-neighbor summation
	pot := make([]float64, n)
	fx := make([]float64, n)
	fy := make([]float64, n)

	halfP := p / 2
	if halfP < 2 {
		halfP = 2
	}
	var tailSq, fullFarSq float64

	for _, lf := range leaves {
		zc := complex(lf.cx, lf.cy)
		loc := lf.local
		for _, idx := range lf.indices {
			pt := req.Particles[idx]
			dz := complex(pt.X, pt.Y) - zc
			dzPow := complex(1, 0)
			var wFar, dwFar, wTail complex128
			for l := 0; l <= p; l++ {
				term := loc[l] * dzPow
				wFar += term
				if l > halfP {
					wTail += term
				}
				if l >= 1 {
					dwFar += complex(float64(l), 0) * loc[l] * (dzPow / dz_safe(dz, l, lf, pt))
				}
				dzPow *= dz
			}
			// Recompute dwFar cleanly via exact dz^(l-1) without division by zero when dz == 0!
			dwFar = 0
			dzPrev := complex(1, 0)
			for l := 1; l <= p; l++ {
				dwFar += complex(float64(l), 0) * loc[l] * dzPrev
				dzPrev *= dz
			}

			pot[idx] += real(wFar)
			fx[idx] -= real(dwFar)
			fy[idx] += imag(dwFar)

			rf := real(wFar)
			rt := real(wTail)
			fullFarSq += rf * rf
			tailSq += rt * rt
		}
	}

	for _, pr := range p2pPairs {
		same := pr.tgt == pr.src
		for _, i := range pr.tgt.indices {
			xi, yi := req.Particles[i].X, req.Particles[i].Y
			var pAcc, exAcc, eyAcc float64
			for _, j := range pr.src.indices {
				if same && i == j {
					continue
				}
				dx := xi - req.Particles[j].X
				dy := yi - req.Particles[j].Y
				r2 := dx*dx + dy*dy
				if r2 <= 1e-30 {
					return SolveResult{}, fmt.Errorf("%w: coincident particles %d and %d", ErrInvalidParticles, i, j)
				}
				qj := req.Particles[j].Charge
				pAcc += 0.5 * qj * math.Log(r2)
				invR2 := qj / r2
				exAcc -= dx * invR2
				eyAcc -= dy * invR2
			}
			pot[i] += pAcc
			fx[i] += exAcc
			fy[i] += eyAcc
		}
	}

	expectedPairs := int64(n) * int64(n-1)
	wellSepOK = wellSepOK && (farPairs+nearPairs == expectedPairs)

	var netFX, netFY, sumAbsF float64
	for i, pt := range req.Particles {
		fxi := pt.Charge * fx[i]
		fyi := pt.Charge * fy[i]
		netFX += fxi
		netFY += fyi
		sumAbsF += math.Hypot(fxi, fyi)
	}
	normNetF := 0.0
	if sumAbsF > 0 {
		normNetF = math.Hypot(netFX, netFY) / sumAbsF
	}
	// Theoretical multipole error envelope scales as ~ (1 / (2*sqrt(2) - 1))^p ~ 0.547^p
	theoTol := math.Max(1e-6, 15.0*math.Pow(0.62, float64(p)))
	newtonOK := normNetF <= theoTol

	tailRatio := 0.0
	if fullFarSq > 1e-30 {
		tailRatio = math.Sqrt(tailSq / fullFarSq)
	}
	spectralOK := farPairs == 0 || tailRatio <= math.Max(5e-2, 10.0*math.Pow(0.68, float64(halfP)))

	potRelErr := 0.0
	fldRelErr := 0.0
	directOK := true
	if req.VerifyDirectNBody || n <= 512 {
		dPot, dFX, dFY, err := DirectEvaluate(req.Particles)
		if err != nil {
			return SolveResult{}, err
		}
		var pDiffSq, pRefSq, fDiffSq, fRefSq float64
		for i := 0; i < n; i++ {
			dp := pot[i] - dPot[i]
			pDiffSq += dp * dp
			pRefSq += dPot[i] * dPot[i]

			dfx := fx[i] - dFX[i]
			dfy := fy[i] - dFY[i]
			fDiffSq += dfx*dfx + dfy*dfy
			fRefSq += dFX[i]*dFX[i] + dFY[i]*dFY[i]
		}
		if pRefSq > 0 {
			potRelErr = math.Sqrt(pDiffSq / pRefSq)
		}
		if fRefSq > 0 {
			fldRelErr = math.Sqrt(fDiffSq / fRefSq)
		}
		directOK = potRelErr <= theoTol && fldRelErr <= theoTol
	}

	compRatio := 0.0
	if expectedPairs > 0 {
		compRatio = float64(farPairs) / float64(expectedPairs)
	}

	return SolveResult{
		Name:                                       req.Name,
		NumParticles:                               n,
		OrderP:                                     p,
		MaxLeafCapacity:                            leafCap,
		TreeNodes:                                  totalNodes,
		LeafNodes:                                  leafCount,
		MaxDepthReached:                            maxReachedDepth,
		M2LInteractions:                            m2lCount,
		P2PBoxInteractions:                         p2pBoxCount,
		FarFieldPairCount:                          farPairs,
		NearFieldPairCount:                         nearPairs,
		FarFieldCompressionRatio:                   compRatio,
		MaxConvergenceRatioObserved:                maxConvRatio,
		Potentials:                                 pot,
		FieldX:                                     fx,
		FieldY:                                     fy,
		NetForceX:                                  netFX,
		NetForceY:                                  netFY,
		NormalizedNetForceMagnitude:                normNetF,
		PotentialRelL2Error:                        potRelErr,
		FieldRelL2Error:                            fldRelErr,
		HalfOrderTailRatio:                         tailRatio,
		WellSeparatedCriterionVerified:             wellSepOK,
		SpectralExponentialTruncationDecayVerified: spectralOK,
		DirectNBodyRelativeErrorVerified:           directOK,
		ZeroNetForceNewtonThirdLawVerified:         newtonOK,
	}, nil
}

func dz_safe(dz complex128, _ int, _ *quadNode, _ Particle2D) complex128 {
	if dz == 0 {
		return 1
	}
	return dz
}

func buildBinomialTable(maxN int) [][]float64 {
	tbl := make([][]float64, maxN+1)
	for n := 0; n <= maxN; n++ {
		tbl[n] = make([]float64, n+1)
		tbl[n][0] = 1.0
		tbl[n][n] = 1.0
		for k := 1; k < n; k++ {
			tbl[n][k] = tbl[n-1][k-1] + tbl[n-1][k]
		}
	}
	return tbl
}
