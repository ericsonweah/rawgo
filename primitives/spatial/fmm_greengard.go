package spatial

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/fmm
// (Greengard & Rokhlin 1987 2D Adaptive Quadtree Fast Multipole Method P2M/M2M/M2L/L2L/L2P+P2P).

import (
	"fmt"
	"math"
	"math/cmplx"
)

// FastMultipole2DReport summarizes a 2D Adaptive Quadtree FMM electrostatic/logarithmic evaluation in package spatial.
type FastMultipole2DReport struct {
	NumParticles                       int       `json:"num_particles"`
	OrderP                             int       `json:"order_p"`
	TreeNodes                          int       `json:"tree_nodes"`
	LeafNodes                          int       `json:"leaf_nodes"`
	M2LInteractions                    int       `json:"m2l_interactions"`
	FarFieldCompressionRatio           float64   `json:"far_field_compression_ratio"`
	Potentials                         []float64 `json:"potentials"`
	FieldX                             []float64 `json:"field_x"`
	FieldY                             []float64 `json:"field_y"`
	PotentialRelL2Error                float64   `json:"potential_rel_l2_error"`
	FieldRelL2Error                    float64   `json:"field_rel_l2_error"`
	NormalizedNetForceMagnitude        float64   `json:"normalized_net_force_magnitude"`
	WellSeparatedCriterionVerified     bool      `json:"well_separated_criterion_verified"`
	DirectNBodyRelativeErrorVerified   bool      `json:"direct_nbody_relative_error_verified"`
	ZeroNetForceNewtonThirdLawVerified bool      `json:"zero_net_force_newton_third_law_verified"`
}

// Evaluate2DFastMultipole evaluates Phi(z_i) = Re sum_{j != i} q_j ln(z_i - z_j) and -grad Phi(z_i)
// via Greengard-Rokhlin 2D Adaptive Quadtree Fast Multipole Method at expansion order orderP.
func Evaluate2DFastMultipole(xs, ys, charges []float64, orderP, maxLeafCap int) (FastMultipole2DReport, error) {
	n := len(xs)
	if n < 2 || len(ys) != n || len(charges) != n {
		return FastMultipole2DReport{}, fmt.Errorf("spatial: require >= 2 particles with matching xs, ys, charges lengths")
	}
	if orderP <= 0 {
		orderP = 14
	}
	if orderP < 2 || orderP > 40 {
		return FastMultipole2DReport{}, fmt.Errorf("spatial: orderP must be in [2, 40]")
	}
	if maxLeafCap <= 0 {
		maxLeafCap = 12
	}

	minX, maxX := xs[0], xs[0]
	minY, maxY := ys[0], ys[0]
	for i := 0; i < n; i++ {
		if xs[i] < minX {
			minX = xs[i]
		}
		if xs[i] > maxX {
			maxX = xs[i]
		}
		if ys[i] < minY {
			minY = ys[i]
		}
		if ys[i] > maxY {
			maxY = ys[i]
		}
	}
	span := math.Max(maxX-minX, maxY-minY)
	if span <= 1e-15 {
		return FastMultipole2DReport{}, fmt.Errorf("spatial: degenerate zero-span particle configuration")
	}

	binom := make([][]float64, 2*orderP+1)
	for r := 0; r <= 2*orderP; r++ {
		binom[r] = make([]float64, r+1)
		binom[r][0], binom[r][r] = 1, 1
		for c := 1; c < r; c++ {
			binom[r][c] = binom[r-1][c-1] + binom[r-1][c]
		}
	}

	type qNode struct {
		cx, cy, half float64
		idxs         []int
		ch           [4]*qNode
		leaf         bool
		mult, local  []complex128
	}
	nodes := 0
	var leaves []*qNode

	var build func(lv int, cx, cy, half float64, idxs []int) *qNode
	build = func(lv int, cx, cy, half float64, idxs []int) *qNode {
		nd := &qNode{
			cx: cx, cy: cy, half: half, idxs: idxs,
			mult: make([]complex128, orderP+1), local: make([]complex128, orderP+1),
		}
		nodes++
		if len(idxs) <= maxLeafCap || lv >= 18 || half <= 1e-13 {
			nd.leaf = true
			leaves = append(leaves, nd)
			return nd
		}
		var b [4][]int
		for _, id := range idxs {
			q := 0
			if xs[id] >= cx {
				q |= 1
			}
			if ys[id] >= cy {
				q |= 2
			}
			b[q] = append(b[q], id)
		}
		chH := 0.5 * half
		for q := 0; q < 4; q++ {
			if len(b[q]) == 0 {
				continue
			}
			ccx := cx - chH
			if (q & 1) != 0 {
				ccx = cx + chH
			}
			ccy := cy - chH
			if (q & 2) != 0 {
				ccy = cy + chH
			}
			nd.ch[q] = build(lv+1, ccx, ccy, chH, b[q])
		}
		return nd
	}

	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	root := build(0, 0.5*(minX+maxX), 0.5*(minY+maxY), 0.5*span*1.001+1e-9, all)

	var upward func(nd *qNode)
	upward = func(nd *qNode) {
		zc := complex(nd.cx, nd.cy)
		if nd.leaf {
			var a0 float64
			for _, id := range nd.idxs {
				q := charges[id]
				a0 += q
				dz := complex(xs[id], ys[id]) - zc
				pw := dz
				for k := 1; k <= orderP; k++ {
					nd.mult[k] += complex(-q/float64(k), 0) * pw
					pw *= dz
				}
			}
			nd.mult[0] = complex(a0, 0)
			return
		}
		zp := make([]complex128, orderP+1)
		zp[0] = 1
		for _, ch := range nd.ch {
			if ch == nil {
				continue
			}
			upward(ch)
			z0 := complex(ch.cx, ch.cy) - zc
			for k := 1; k <= orderP; k++ {
				zp[k] = zp[k-1] * z0
			}
			a0 := ch.mult[0]
			nd.mult[0] += a0
			for k := 1; k <= orderP; k++ {
				acc := -a0 * zp[k] / complex(float64(k), 0)
				for m := 1; m <= k; m++ {
					acc += ch.mult[m] * zp[k-m] * complex(binom[k-1][m-1], 0)
				}
				nd.mult[k] += acc
			}
		}
	}
	upward(root)

	type lPair struct{ t, s *qNode }
	var p2p []lPair
	m2lCnt := 0
	var farPairs, nearPairs int64
	wsOK := true
	aSc := make([]complex128, orderP+1)

	var interact func(t, s *qNode)
	interact = func(t, s *qNode) {
		if t == s {
			if t.leaf {
				p2p = append(p2p, lPair{t, t})
				c := int64(len(t.idxs))
				nearPairs += c * (c - 1)
				return
			}
			for a := 0; a < 4; a++ {
				if t.ch[a] == nil {
					continue
				}
				for b := 0; b < 4; b++ {
					if t.ch[b] != nil {
						interact(t.ch[a], t.ch[b])
					}
				}
			}
			return
		}
		sMax := 2.0 * math.Max(t.half, s.half)
		if math.Max(math.Abs(t.cx-s.cx), math.Abs(t.cy-s.cy)) >= 2.0*sMax-1e-12 {
			m2lCnt++
			farPairs += int64(len(t.idxs)) * int64(len(s.idxs))
			z0 := complex(s.cx-t.cx, s.cy-t.cy)
			if math.Sqrt2*(t.half+s.half)/cmplx.Abs(z0) >= 1.0-1e-9 {
				wsOK = false
			}
			invZ := 1.0 / z0
			ip := invZ
			var sumS complex128
			for m := 1; m <= orderP; m++ {
				sg := 1.0
				if (m & 1) != 0 {
					sg = -1.0
				}
				v := complex(sg, 0) * s.mult[m] * ip
				aSc[m] = v
				sumS += v
				ip *= invZ
			}
			a0 := s.mult[0]
			t.local[0] += a0*cmplx.Log(-z0) + sumS
			il := invZ
			for l := 1; l <= orderP; l++ {
				acc := -a0 / complex(float64(l), 0)
				for m := 1; m <= orderP; m++ {
					acc += aSc[m] * complex(binom[l+m-1][m-1], 0)
				}
				t.local[l] += il * acc
				il *= invZ
			}
			return
		}
		if t.leaf && s.leaf {
			p2p = append(p2p, lPair{t, s})
			nearPairs += int64(len(t.idxs)) * int64(len(s.idxs))
			return
		}
		if !t.leaf && !s.leaf && math.Abs(t.half-s.half) <= 1e-15 {
			for a := 0; a < 4; a++ {
				if t.ch[a] == nil {
					continue
				}
				for b := 0; b < 4; b++ {
					if s.ch[b] != nil {
						interact(t.ch[a], s.ch[b])
					}
				}
			}
			return
		}
		if s.leaf || (!t.leaf && t.half >= s.half) {
			for a := 0; a < 4; a++ {
				if t.ch[a] != nil {
					interact(t.ch[a], s)
				}
			}
		} else {
			for b := 0; b < 4; b++ {
				if s.ch[b] != nil {
					interact(t, s.ch[b])
				}
			}
		}
	}
	interact(root, root)

	var downward func(nd *qNode)
	downward = func(nd *qNode) {
		if nd.leaf {
			return
		}
		zp := complex(nd.cx, nd.cy)
		zPow := make([]complex128, orderP+1)
		zPow[0] = 1
		for _, ch := range nd.ch {
			if ch == nil {
				continue
			}
			z0 := complex(ch.cx, ch.cy) - zp
			for k := 1; k <= orderP; k++ {
				zPow[k] = zPow[k-1] * z0
			}
			for l := 0; l <= orderP; l++ {
				var acc complex128
				for k := l; k <= orderP; k++ {
					acc += nd.local[k] * complex(binom[k][l], 0) * zPow[k-l]
				}
				ch.local[l] += acc
			}
			downward(ch)
		}
	}
	downward(root)

	pot := make([]float64, n)
	fx := make([]float64, n)
	fy := make([]float64, n)
	for _, lf := range leaves {
		zc := complex(lf.cx, lf.cy)
		for _, id := range lf.idxs {
			dz := complex(xs[id], ys[id]) - zc
			pw := complex(1, 0)
			var wF, dwF complex128
			for l := 0; l <= orderP; l++ {
				wF += lf.local[l] * pw
				if l >= 1 {
					dwF += complex(float64(l), 0) * lf.local[l] * (pw / dzNonZero(dz))
				}
				pw *= dz
			}
			dwF = 0
			dp := complex(1, 0)
			for l := 1; l <= orderP; l++ {
				dwF += complex(float64(l), 0) * lf.local[l] * dp
				dp *= dz
			}
			pot[id] += real(wF)
			fx[id] -= real(dwF)
			fy[id] += imag(dwF)
		}
	}

	for _, pr := range p2p {
		same := pr.t == pr.s
		for _, i := range pr.t.idxs {
			xi, yi := xs[i], ys[i]
			var pA, exA, eyA float64
			for _, j := range pr.s.idxs {
				if same && i == j {
					continue
				}
				dx := xi - xs[j]
				dy := yi - ys[j]
				r2 := dx*dx + dy*dy
				if r2 <= 1e-30 {
					return FastMultipole2DReport{}, fmt.Errorf("spatial: coincident particles %d and %d", i, j)
				}
				qj := charges[j]
				pA += 0.5 * qj * math.Log(r2)
				invR2 := qj / r2
				exA -= dx * invR2
				eyA -= dy * invR2
			}
			pot[i] += pA
			fx[i] += exA
			fy[i] += eyA
		}
	}

	var pDiff, pRef, fDiff, fRef, netFX, netFY, sumF float64
	for i := 0; i < n; i++ {
		fxi, fyi := charges[i]*fx[i], charges[i]*fy[i]
		netFX += fxi
		netFY += fyi
		sumF += math.Hypot(fxi, fyi)

		var dp, dex, dey float64
		for j := 0; j < n; j++ {
			if i == j {
				continue
			}
			dx := xs[i] - xs[j]
			dy := ys[i] - ys[j]
			r2 := dx*dx + dy*dy
			qj := charges[j]
			dp += 0.5 * qj * math.Log(r2)
			dex -= dx * qj / r2
			dey -= dy * qj / r2
		}
		pDiff += (pot[i] - dp) * (pot[i] - dp)
		pRef += dp * dp
		fDiff += (fx[i]-dex)*(fx[i]-dex) + (fy[i]-dey)*(fy[i]-dey)
		fRef += dex*dex + dey*dey
	}

	potErr := math.Sqrt(pDiff / math.Max(1e-30, pRef))
	fldErr := math.Sqrt(fDiff / math.Max(1e-30, fRef))
	normNet := 0.0
	if sumF > 0 {
		normNet = math.Hypot(netFX, netFY) / sumF
	}
	totPairs := int64(n) * int64(n-1)
	tol := math.Max(1e-6, 15.0*math.Pow(0.62, float64(orderP)))

	return FastMultipole2DReport{
		NumParticles:                       n,
		OrderP:                             orderP,
		TreeNodes:                          nodes,
		LeafNodes:                          len(leaves),
		M2LInteractions:                    m2lCnt,
		FarFieldCompressionRatio:           float64(farPairs) / float64(totPairs),
		Potentials:                         pot,
		FieldX:                             fx,
		FieldY:                             fy,
		PotentialRelL2Error:                potErr,
		FieldRelL2Error:                    fldErr,
		NormalizedNetForceMagnitude:        normNet,
		WellSeparatedCriterionVerified:     wsOK && (farPairs+nearPairs == totPairs),
		DirectNBodyRelativeErrorVerified:   potErr <= tol && fldErr <= tol,
		ZeroNetForceNewtonThirdLawVerified: normNet <= tol,
	}, nil
}

func dzNonZero(dz complex128) complex128 {
	if dz == 0 {
		return 1
	}
	return dz
}
