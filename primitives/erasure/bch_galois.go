package erasure

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/bch
// (Bose-Chaudhuri-Hocquenghem BCH(n, k, t) binary cyclic codes over GF(2^m) with Berlekamp-Massey + Chien search).

import (
	"errors"
	"sort"
)

// BCHCyclicReport summarizes BCH(n, k, t) systematic cyclic encoding and Berlekamp-Massey/Chien decoding in package erasure.
type BCHCyclicReport struct {
	M                                    int     `json:"m"`
	N                                    int     `json:"n"`
	K                                    int     `json:"k"`
	T                                    int     `json:"t"`
	GeneratorPoly                        []uint8 `json:"generator_poly"`
	Codeword                             []uint8 `json:"codeword"`
	DecodedMessage                       []uint8 `json:"decoded_message"`
	LocatedErrorPositions                []int   `json:"located_error_positions"`
	UncorrectableDetected                bool    `json:"uncorrectable_detected"`
	GeneratorRootsZeroVerified           bool    `json:"generator_roots_zero_verified"`
	SystematicCodewordDivisibleVerified  bool    `json:"systematic_codeword_divisible_verified"`
	BerlekampMasseyDegreeBoundVerified   bool    `json:"berlekamp_massey_degree_bound_verified"`
	ChienRootCountMatchesLocatorVerified bool    `json:"chien_root_count_matches_locator_verified"`
}

// EncodeDecodeBCHCyclic synthesizes binary primitive BCH(2^m - 1, k, t) over GF(2^m) (m in 3..8),
// systematically encodes messageBits (using a deterministic pattern if nil/empty), flips flipPositions,
// and decodes via Berlekamp-Massey O(t^2) LFSR synthesis and Chien exhaustive root search.
func EncodeDecodeBCHCyclic(m, t int, messageBits []uint8, flipPositions []int) (BCHCyclicReport, error) {
	prims := map[int]uint16{3: 0x00B, 4: 0x013, 5: 0x025, 6: 0x043, 7: 0x083, 8: 0x11D}
	prim, ok := prims[m]
	if !ok || t < 1 {
		return BCHCyclicReport{}, errors.New("erasure: invalid BCH GF(2^m) degree or t")
	}
	order := 1 << m
	n := order - 1
	if 2*t >= n {
		return BCHCyclicReport{}, errors.New("erasure: 2*t must be < n")
	}

	exp := make([]uint16, 2*n)
	logT := make([]int, order)
	var x uint16 = 1
	top := uint16(1 << m)
	for i := 0; i < n; i++ {
		exp[i] = x
		logT[x] = i
		x <<= 1
		if (x & top) != 0 {
			x ^= prim
		}
	}
	for i := n; i < 2*n; i++ {
		exp[i] = exp[i-n]
	}
	gfMul := func(a, b uint16) uint16 {
		if a == 0 || b == 0 {
			return 0
		}
		return exp[logT[a]+logT[b]]
	}
	gfDiv := func(a, b uint16) uint16 {
		if a == 0 {
			return 0
		}
		return exp[logT[a]+n-logT[b]]
	}

	trimP := func(p []uint8) []uint8 {
		o := append([]uint8(nil), p...)
		for i := range o {
			o[i] &= 1
		}
		for len(o) > 1 && o[len(o)-1] == 0 {
			o = o[:len(o)-1]
		}
		if len(o) == 0 {
			return []uint8{0}
		}
		return o
	}
	degP := func(p []uint8) int {
		for i := len(p) - 1; i >= 0; i-- {
			if (p[i] & 1) != 0 {
				return i
			}
		}
		return -1
	}
	mulP := func(a, b []uint8) []uint8 {
		da, db := degP(a), degP(b)
		if da < 0 || db < 0 {
			return []uint8{0}
		}
		r := make([]uint8, da+db+1)
		for i := 0; i <= da; i++ {
			if (a[i] & 1) != 0 {
				for j := 0; j <= db; j++ {
					r[i+j] ^= b[j] & 1
				}
			}
		}
		return trimP(r)
	}
	divModP := func(num, den []uint8) ([]uint8, []uint8) {
		dd := degP(den)
		rem := trimP(num)
		dr := degP(rem)
		if dr < dd {
			return []uint8{0}, rem
		}
		q := make([]uint8, dr-dd+1)
		for dr >= dd {
			sh := dr - dd
			q[sh] = 1
			for i := 0; i <= dd; i++ {
				rem[i+sh] ^= den[i] & 1
			}
			rem = trimP(rem)
			dr = degP(rem)
		}
		return trimP(q), rem
	}
	lcmP := func(a, b []uint8) []uint8 {
		xP, yP := trimP(a), trimP(b)
		for degP(yP) >= 0 {
			_, r := divModP(xP, yP)
			xP, yP = yP, r
		}
		q, _ := divModP(a, xP)
		return mulP(q, b)
	}

	vis := make([]bool, n)
	gen := []uint8{1}
	for r := 1; r <= 2*t-1; r += 2 {
		if vis[r] {
			continue
		}
		var exps []int
		cur := r % n
		for !vis[cur] {
			vis[cur] = true
			exps = append(exps, cur)
			cur = (cur * 2) % n
		}
		mp := []uint16{1}
		for _, s := range exps {
			rt := exp[s]
			nxt := make([]uint16, len(mp)+1)
			for d, cf := range mp {
				nxt[d] ^= gfMul(cf, rt)
				nxt[d+1] ^= cf
			}
			mp = nxt
		}
		mpB := make([]uint8, len(mp))
		for d, cf := range mp {
			mpB[d] = uint8(cf & 1)
		}
		gen = lcmP(gen, mpB)
	}

	pDeg := degP(gen)
	k := n - pDeg
	if k < 1 {
		return BCHCyclicReport{}, errors.New("erasure: degenerate BCH k < 1")
	}
	msg := messageBits
	if len(msg) == 0 {
		msg = make([]uint8, k)
		for i := 0; i < k; i++ {
			msg[i] = uint8((i*3 + 1) & 1)
		}
	}
	if len(msg) != k {
		return BCHCyclicReport{}, errors.New("erasure: messageBits length must equal BCH k")
	}

	rootsOK := true
	for i := 1; i <= 2*t; i++ {
		ai := exp[i%n]
		var val uint16
		var pw uint16 = 1
		for _, b := range gen {
			if b != 0 {
				val ^= pw
			}
			pw = gfMul(pw, ai)
		}
		if val != 0 {
			rootsOK = false
		}
	}

	sh := make([]uint8, n)
	for i := 0; i < k; i++ {
		sh[pDeg+i] = msg[i] & 1
	}
	_, rem := divModP(sh, gen)
	cw := make([]uint8, n)
	for i := 0; i < len(rem) && i < pDeg; i++ {
		cw[i] = rem[i]
	}
	for i := 0; i < k; i++ {
		cw[pDeg+i] = msg[i] & 1
	}
	_, checkRem := divModP(cw, gen)
	sysOK := len(checkRem) == 1 && checkRem[0] == 0

	rec := append([]uint8(nil), cw...)
	seen := make(map[int]bool)
	var cleanFlips []int
	for _, p := range flipPositions {
		if p < 0 || p >= n {
			return BCHCyclicReport{}, errors.New("erasure: flip position out of range")
		}
		if !seen[p] {
			seen[p] = true
			cleanFlips = append(cleanFlips, p)
			rec[p] ^= 1
		}
	}
	sort.Ints(cleanFlips)

	synd := make([]uint16, 2*t)
	allZero := true
	for s := 1; s <= 2*t; s++ {
		var acc uint16
		for j := 0; j < n; j++ {
			if rec[j] != 0 {
				acc ^= exp[(s*j)%n]
			}
		}
		synd[s-1] = acc
		if acc != 0 {
			allZero = false
		}
	}

	if allZero {
		return BCHCyclicReport{
			M:                                    m,
			N:                                    n,
			K:                                    k,
			T:                                    t,
			GeneratorPoly:                        gen,
			Codeword:                             cw,
			DecodedMessage:                       append([]uint8(nil), rec[pDeg:]...),
			GeneratorRootsZeroVerified:           rootsOK,
			SystematicCodewordDivisibleVerified:  sysOK,
			BerlekampMasseyDegreeBoundVerified:   true,
			ChienRootCountMatchesLocatorVerified: true,
		}, nil
	}

	lam := []uint16{1}
	B := []uint16{1}
	L := 0
	mSh := 1
	var bV uint16 = 1
	for r := 0; r < 2*t; r++ {
		del := synd[r]
		for d := 1; d <= L && d < len(lam); d++ {
			del ^= gfMul(lam[d], synd[r-d])
		}
		if del == 0 {
			mSh++
			continue
		}
		sc := gfDiv(del, bV)
		nd := len(B) + mSh
		if len(lam) > nd {
			nd = len(lam)
		}
		T := make([]uint16, nd)
		copy(T, lam)
		for i := 0; i < len(B); i++ {
			T[i+mSh] ^= gfMul(sc, B[i])
		}
		if 2*L <= r {
			L = r + 1 - L
			B = lam
			bV = del
			mSh = 1
		} else {
			mSh++
		}
		lam = T
	}
	for len(lam) > 1 && lam[len(lam)-1] == 0 {
		lam = lam[:len(lam)-1]
	}
	degL := len(lam) - 1

	var roots []int
	for j := 0; j < n; j++ {
		invE := (n - j) % n
		var ev uint16 = 1
		for d := 1; d <= degL; d++ {
			if lam[d] != 0 {
				ev ^= gfMul(lam[d], exp[(invE*d)%n])
			}
		}
		if ev == 0 {
			roots = append(roots, j)
		}
	}

	if L > t || degL != L || len(roots) != degL {
		return BCHCyclicReport{
			M:                                   m,
			N:                                   n,
			K:                                   k,
			T:                                   t,
			GeneratorPoly:                       gen,
			Codeword:                            cw,
			LocatedErrorPositions:               roots,
			UncorrectableDetected:               true,
			GeneratorRootsZeroVerified:          rootsOK,
			SystematicCodewordDivisibleVerified: sysOK,
		}, errors.New("erasure: uncorrectable BCH error pattern (>t errors)")
	}

	repaired := append([]uint8(nil), rec...)
	for _, pos := range roots {
		repaired[pos] ^= 1
	}
	_, repRem := divModP(repaired, gen)
	if !(len(repRem) == 1 && repRem[0] == 0) {
		return BCHCyclicReport{
			M:                     m,
			N:                     n,
			K:                     k,
			T:                     t,
			UncorrectableDetected: true,
		}, errors.New("erasure: uncorrectable BCH post-repair syndrome")
	}

	return BCHCyclicReport{
		M:                                    m,
		N:                                    n,
		K:                                    k,
		T:                                    t,
		GeneratorPoly:                        gen,
		Codeword:                             cw,
		DecodedMessage:                       append([]uint8(nil), repaired[pDeg:]...),
		LocatedErrorPositions:                roots,
		GeneratorRootsZeroVerified:           rootsOK,
		SystematicCodewordDivisibleVerified:  sysOK,
		BerlekampMasseyDegreeBoundVerified:   L <= t && degL == L,
		ChienRootCountMatchesLocatorVerified: len(roots) == degL,
	}, nil
}
