// Origin: Native RawGo companion implementation aligned with primitives/ntt (psi-twisted Number-Theoretic Transform over Z_Q[X]/(X^N + 1)).
// Maintained independently inside primitives/pqc with zero sibling-module imports per AGENTS.md.
package pqc

// NTTRingReport summarizes an O(N log N) psi-twisted NTT negacyclic product in Z_Q[X]/(X^N + 1)
// (Q = 3329, N = 64, 2N = 128 | Q - 1 = 3328 = 26 * 128, primitive root g = 17) cross-verified against PolyMul.
type NTTRingReport struct {
	Product             Poly  `json:"product"`
	PsiRoot             int32 `json:"psi_root"`
	MatchesSchoolbook   bool  `json:"matches_schoolbook"`
	RoundTripVerified   bool  `json:"round_trip_verified"`
	CertificateVerified bool  `json:"certificate_verified"`
}

func pqcModPow(base, exp int32) int32 {
	res := int32(1)
	b := ((base % Q) + Q) % Q
	e := exp
	for e > 0 {
		if e&1 == 1 {
			res = (res * b) % Q
		}
		b = (b * b) % Q
		e >>= 1
	}
	return res
}

func pqcNTT64(a *[N]int32, root int32, invert bool) {
	for i, j := 1, 0; i < N; i++ {
		bit := N >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	wBase := root
	if invert {
		wBase = pqcModPow(root, Q-2)
	}
	for length := 2; length <= N; length <<= 1 {
		wLen := pqcModPow(wBase, int32(N/length))
		half := length >> 1
		for i := 0; i < N; i += length {
			w := int32(1)
			for j := 0; j < half; j++ {
				u := a[i+j]
				v := (a[i+j+half] * w) % Q
				s := u + v
				if s >= Q {
					s -= Q
				}
				d := u - v
				if d < 0 {
					d += Q
				}
				a[i+j] = s
				a[i+j+half] = d
				w = (w * wLen) % Q
			}
		}
	}
	if invert {
		nInv := pqcModPow(N, Q-2)
		for i := 0; i < N; i++ {
			a[i] = (a[i] * nInv) % Q
		}
	}
}

// MultiplyNegacyclicNTT multiplies two polynomials a, b in Z_3329[X]/(X^64 + 1) in O(N log N)
// using the 128th root of unity psi = 17^26 mod 3329 = 33 and cross-verifies against PolyMul.
func MultiplyNegacyclicNTT(a, b Poly) NTTRingReport {
	// g = 17 is a primitive root mod 3329; (3329 - 1) / (2 * 64) = 3328 / 128 = 26.
	const g = int32(17)
	psi := pqcModPow(g, (Q-1)/(2*N))
	psiInv := pqcModPow(psi, Q-2)
	omega := (psi * psi) % Q // primitive 64th root of unity mod 3329

	var fa, fb, rt [N]int32
	psiPow := int32(1)
	for i := 0; i < N; i++ {
		ai := ((int32(a[i]) % Q) + Q) % Q
		bi := ((int32(b[i]) % Q) + Q) % Q
		rt[i] = ai
		fa[i] = (ai * psiPow) % Q
		fb[i] = (bi * psiPow) % Q
		psiPow = (psiPow * psi) % Q
	}

	pqcNTT64(&rt, omega, false)
	pqcNTT64(&rt, omega, true)
	rtOK := true
	for i := 0; i < N; i++ {
		if int16(rt[i]) != modQ(int32(a[i])) {
			rtOK = false
			break
		}
	}

	pqcNTT64(&fa, omega, false)
	pqcNTT64(&fb, omega, false)
	var fc [N]int32
	for i := 0; i < N; i++ {
		fc[i] = (fa[i] * fb[i]) % Q
	}
	pqcNTT64(&fc, omega, true)

	var out Poly
	psiInvPow := int32(1)
	for i := 0; i < N; i++ {
		out[i] = int16((fc[i] * psiInvPow) % Q)
		psiInvPow = (psiInvPow * psiInv) % Q
	}

	ref := PolyMul(a, b)
	match := out == ref
	return NTTRingReport{
		Product:             out,
		PsiRoot:             psi,
		MatchesSchoolbook:   match,
		RoundTripVerified:   rtOK,
		CertificateVerified: match && rtOK,
	}
}
