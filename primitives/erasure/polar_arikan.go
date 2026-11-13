package erasure

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/polar
// (Erdal Arikan channel-polarizing codes + Tal-Vardy CRC-8 Successive-Cancellation List decoder).

import (
	"errors"
	"math"
	"sort"
)

// PolarSCLReport summarizes Arikan Polar encoding and Tal-Vardy CA-SCL decoding in package erasure.
type PolarSCLReport struct {
	N                                 int     `json:"n"`
	K                                 int     `json:"k"`
	ListSize                          int     `json:"list_size"`
	DecodedPayload                    []uint8 `json:"decoded_payload"`
	CRCPassed                         bool    `json:"crc_passed"`
	PathMetric                        float64 `json:"path_metric"`
	PolarizationConservationVerified  bool    `json:"polarization_conservation_verified"`
	GeneratorInvolutionVerified       bool    `json:"generator_involution_verified"`
	PathMetricExactLikelihoodVerified bool    `json:"path_metric_exact_likelihood_verified"`
}

// DecodePolarSuccessiveCancellationList constructs an (N, K + 8-bit CRC) Arikan Polar Code
// with design erasure parameter z0 and decodes channelLLRs via Tal-Vardy CA-SCL (listSize >= 1).
func DecodePolarSuccessiveCancellationList(n, k, listSize int, z0 float64, channelLLRs []float64) (PolarSCLReport, error) {
	if n < 16 || (n&(n-1)) != 0 || k <= 0 || k+8 > n || len(channelLLRs) != n {
		return PolarSCLReport{}, errors.New("erasure: invalid Polar (N, K) or LLR vector length")
	}
	if listSize <= 0 {
		listSize = 8
	}
	if z0 <= 0 || z0 >= 1 {
		z0 = 0.32
	}
	m := 0
	for (1 << m) < n {
		m++
	}

	var bhat func(sz int, z float64) []float64
	bhat = func(sz int, z float64) []float64 {
		if sz == 1 {
			return []float64{z}
		}
		h := sz >> 1
		l := bhat(h, 2*z-z*z)
		r := bhat(h, z*z)
		o := make([]float64, sz)
		copy(o[:h], l)
		copy(o[h:], r)
		return o
	}
	z := bhat(n, z0)
	sumCap := 0.0
	for _, zi := range z {
		sumCap += (1.0 - zi)
	}
	capOK := math.Abs(sumCap/float64(n)-(1.0-z0)) <= 1e-12

	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		if math.Abs(z[order[a]]-z[order[b]]) > 1e-15 {
			return z[order[a]] < z[order[b]]
		}
		return order[a] > order[b]
	})
	active := append([]int(nil), order[:k+8]...)
	sort.Ints(active)
	frozen := make([]bool, n)
	for i := range frozen {
		frozen[i] = true
	}
	for _, p := range active {
		frozen[p] = false
	}

	polarXform := func(u []uint8) []uint8 {
		o := make([]uint8, len(u))
		for i := range u {
			o[i] = u[i] & 1
		}
		for half := 1; half < len(o); half <<= 1 {
			step := half << 1
			for base := 0; base < len(o); base += step {
				for j := 0; j < half; j++ {
					o[base+j] ^= o[base+half+j]
				}
			}
		}
		return o
	}

	crc8 := func(bits []uint8) [8]uint8 {
		var reg uint16
		for _, b := range bits {
			top := ((reg & 0x80) != 0) != ((b & 1) != 0)
			reg = (reg << 1) & 0xff
			if top {
				reg ^= 0xd5
			}
		}
		var out [8]uint8
		for i := 0; i < 8; i++ {
			if (reg & (1 << (7 - i))) != 0 {
				out[i] = 1
			}
		}
		return out
	}

	boxPlus := func(a, b float64) float64 {
		sum := a + b
		num := math.Max(0, sum) + math.Log1p(math.Exp(-math.Abs(sum)))
		den := math.Max(a, b) + math.Log1p(math.Exp(-math.Abs(a-b)))
		return num - den
	}
	pen := func(alpha float64, bit uint8) float64 {
		s := 1.0
		if bit != 0 {
			s = -1.0
		}
		zz := -s * alpha
		if zz > 0 {
			return zz + math.Log1p(math.Exp(-zz))
		}
		return math.Log1p(math.Exp(zz))
	}

	type path struct {
		u    []uint8
		llr  [][]float64
		bits [][][2]uint8
		pm   float64
	}
	newPath := func() *path {
		ll := make([][]float64, m+1)
		bt := make([][][2]uint8, m+1)
		for lv := 0; lv <= m; lv++ {
			ll[lv] = make([]float64, 1<<lv)
			bt[lv] = make([][2]uint8, 1<<lv)
		}
		copy(ll[m], channelLLRs)
		return &path{u: make([]uint8, n), llr: ll, bits: bt}
	}
	clonePath := func(p *path) *path {
		cp := &path{
			u:    append([]uint8(nil), p.u...),
			llr:  make([][]float64, m+1),
			bits: make([][][2]uint8, m+1),
			pm:   p.pm,
		}
		for lv := 0; lv <= m; lv++ {
			cp.llr[lv] = append([]float64(nil), p.llr[lv]...)
			cp.bits[lv] = append([][2]uint8(nil), p.bits[lv]...)
		}
		return cp
	}
	leafAlpha := func(p *path, idx int) float64 {
		top := m
		if idx > 0 {
			tz := 0
			t := idx
			for (t & 1) == 0 {
				tz++
				t >>= 1
			}
			top = tz + 1
		}
		for s := top; s >= 1; s-- {
			h := 1 << (s - 1)
			if ((idx >> (s - 1)) & 1) == 0 {
				for j := 0; j < h; j++ {
					p.llr[s-1][j] = boxPlus(p.llr[s][j], p.llr[s][j+h])
				}
			} else {
				for j := 0; j < h; j++ {
					if p.bits[s-1][j][0] == 0 {
						p.llr[s-1][j] = p.llr[s][j+h] + p.llr[s][j]
					} else {
						p.llr[s-1][j] = p.llr[s][j+h] - p.llr[s][j]
					}
				}
			}
		}
		return p.llr[0][0]
	}
	prop := func(p *path, idx int, bit uint8) {
		p.u[idx] = bit
		p.bits[0][0][idx&1] = bit
		for s := 1; s <= m; s++ {
			if ((idx >> (s - 1)) & 1) == 0 {
				break
			}
			h := 1 << (s - 1)
			nb := 0
			if s < m {
				nb = (idx >> s) & 1
			}
			for j := 0; j < h; j++ {
				lb, rb := p.bits[s-1][j][0], p.bits[s-1][j][1]
				p.bits[s][j][nb] = lb ^ rb
				p.bits[s][j+h][nb] = rb
			}
		}
	}

	paths := []*path{newPath()}
	for i := 0; i < n; i++ {
		if frozen[i] {
			for _, p := range paths {
				a := leafAlpha(p, i)
				p.pm += pen(a, 0)
				prop(p, i, 0)
			}
			continue
		}
		type cand struct {
			par int
			bit uint8
			pm  float64
		}
		cs := make([]cand, 0, 2*len(paths))
		for idx, p := range paths {
			a := leafAlpha(p, i)
			cs = append(cs, cand{idx, 0, p.pm + pen(a, 0)}, cand{idx, 1, p.pm + pen(a, 1)})
		}
		sort.SliceStable(cs, func(a, b int) bool { return cs[a].pm < cs[b].pm })
		if len(cs) > listSize {
			cs = cs[:listSize]
		}
		nxt := make([]*path, len(cs))
		used := make([]bool, len(paths))
		for ci, c := range cs {
			var ch *path
			if !used[c.par] {
				used[c.par] = true
				ch = paths[c.par]
			} else {
				ch = clonePath(paths[c.par])
			}
			ch.pm = c.pm
			prop(ch, i, c.bit)
			nxt[ci] = ch
		}
		paths = nxt
	}

	sort.SliceStable(paths, func(a, b int) bool { return paths[a].pm < paths[b].pm })
	best := paths[0]
	crcOK := false
	for _, p := range paths {
		msg := make([]uint8, k+8)
		for idx, pos := range active {
			msg[idx] = p.u[pos]
		}
		rem := crc8(msg[:k])
		ok := true
		for j := 0; j < 8; j++ {
			if msg[k+j] != rem[j] {
				ok = false
				break
			}
		}
		if ok {
			best = p
			crcOK = true
			break
		}
	}

	msg := make([]uint8, k)
	for idx := 0; idx < k; idx++ {
		msg[idx] = best.u[active[idx]]
	}
	cw := polarXform(best.u)
	rt := polarXform(cw)
	invOK := true
	for i := 0; i < n; i++ {
		if rt[i] != best.u[i] {
			invOK = false
			break
		}
	}
	chPM := 0.0
	for j, b := range cw {
		chPM += pen(channelLLRs[j], b)
	}
	return PolarSCLReport{
		N:                                 n,
		K:                                 k,
		ListSize:                          listSize,
		DecodedPayload:                    msg,
		CRCPassed:                         crcOK,
		PathMetric:                        best.pm,
		PolarizationConservationVerified:  capOK,
		GeneratorInvolutionVerified:       invOK,
		PathMetricExactLikelihoodVerified: math.Abs(best.pm-chPM) <= 1e-10,
	}, nil
}

// EncodePolarCRC8 encodes k payload bits with DVB-S2 CRC-8 into an N-bit Arikan Polar codeword
// matching DecodePolarSuccessiveCancellationList's synthetic channel assignment.
func EncodePolarCRC8(n, k int, z0 float64, payload []uint8) ([]uint8, error) {
	if n < 16 || (n&(n-1)) != 0 || k <= 0 || k+8 > n || len(payload) != k {
		return nil, errors.New("erasure: invalid Polar (N, K) or payload length")
	}
	if z0 <= 0 || z0 >= 1 {
		z0 = 0.32
	}
	var bhat func(sz int, z float64) []float64
	bhat = func(sz int, z float64) []float64 {
		if sz == 1 {
			return []float64{z}
		}
		h := sz >> 1
		l := bhat(h, 2*z-z*z)
		r := bhat(h, z*z)
		o := make([]float64, sz)
		copy(o[:h], l)
		copy(o[h:], r)
		return o
	}
	z := bhat(n, z0)
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		if math.Abs(z[order[a]]-z[order[b]]) > 1e-15 {
			return z[order[a]] < z[order[b]]
		}
		return order[a] > order[b]
	})
	active := append([]int(nil), order[:k+8]...)
	sort.Ints(active)

	var reg uint16
	for _, b := range payload {
		top := ((reg & 0x80) != 0) != ((b & 1) != 0)
		reg = (reg << 1) & 0xff
		if top {
			reg ^= 0xd5
		}
	}
	mc := make([]uint8, k+8)
	copy(mc, payload)
	for i := 0; i < 8; i++ {
		if (reg & (1 << (7 - i))) != 0 {
			mc[k+i] = 1
		}
	}
	u := make([]uint8, n)
	for idx, pos := range active {
		u[pos] = mc[idx] & 1
	}
	for half := 1; half < n; half <<= 1 {
		step := half << 1
		for base := 0; base < n; base += step {
			for j := 0; j < half; j++ {
				u[base+j] ^= u[base+half+j]
			}
		}
	}
	return u, nil
}
