package crypto

import (
	"crypto/rand"
	"errors"
)

// ErrInvalidShamirThreshold is returned when threshold < 2, totalShares < threshold, or totalShares > 255.
var ErrInvalidShamirThreshold = errors.New("crypto: invalid Shamir threshold or share count")

// ShamirShare represents a single GF(2^8) Shamir secret share.
type ShamirShare struct {
	X int    `json:"x"`
	Y []byte `json:"y"`
}

func gf256Mul(a, b byte) byte {
	var p byte
	for i := 0; i < 8; i++ {
		if (b & 1) != 0 {
			p ^= a
		}
		hi := (a & 0x80) != 0
		a <<= 1
		if hi {
			a ^= 0x1B
		}
		b >>= 1
	}
	return p
}

func gf256Inv(a byte) byte {
	res := byte(1)
	base := a
	exp := 254
	for exp > 0 {
		if (exp & 1) != 0 {
			res = gf256Mul(res, base)
		}
		base = gf256Mul(base, base)
		exp >>= 1
	}
	return res
}

// ShamirSplit splits a secret byte slice into totalShares GF(2^8) shares requiring threshold shares to reconstruct.
func ShamirSplit(secret []byte, threshold, totalShares int) ([]ShamirShare, error) {
	if len(secret) == 0 || threshold < 2 || totalShares < threshold || totalShares > 255 {
		return nil, ErrInvalidShamirThreshold
	}
	shares := make([]ShamirShare, totalShares)
	for i := 0; i < totalShares; i++ {
		shares[i] = ShamirShare{X: i + 1, Y: make([]byte, len(secret))}
	}
	coeffs := make([]byte, threshold)
	for idx, sb := range secret {
		coeffs[0] = sb
		if _, err := rand.Read(coeffs[1:]); err != nil {
			return nil, err
		}
		if coeffs[threshold-1] == 0 {
			coeffs[threshold-1] = 1
		}
		for s := 0; s < totalShares; s++ {
			x := byte(shares[s].X)
			var val byte
			for c := threshold - 1; c >= 0; c-- {
				val = gf256Mul(val, x) ^ coeffs[c]
			}
			shares[s].Y[idx] = val
		}
	}
	return shares, nil
}

// ShamirCombine reconstructs the original secret from at least k distinct ShamirShares via Lagrange interpolation at x=0.
func ShamirCombine(shares []ShamirShare) ([]byte, error) {
	if len(shares) < 2 {
		return nil, ErrInvalidShamirThreshold
	}
	nBytes := len(shares[0].Y)
	if nBytes == 0 {
		return nil, ErrInvalidShamirThreshold
	}
	seen := make(map[int]bool, len(shares))
	for _, sh := range shares {
		if sh.X < 1 || sh.X > 255 || len(sh.Y) != nBytes || seen[sh.X] {
			return nil, ErrInvalidShamirThreshold
		}
		seen[sh.X] = true
	}

	out := make([]byte, nBytes)
	for bIdx := 0; bIdx < nBytes; bIdx++ {
		var acc byte
		for i := 0; i < len(shares); i++ {
			xi := byte(shares[i].X)
			yi := shares[i].Y[bIdx]
			num := byte(1)
			den := byte(1)
			for j := 0; j < len(shares); j++ {
				if i == j {
					continue
				}
				xj := byte(shares[j].X)
				num = gf256Mul(num, xj)
				den = gf256Mul(den, xi^xj)
			}
			basis := gf256Mul(num, gf256Inv(den))
			acc ^= gf256Mul(yi, basis)
		}
		out[bIdx] = acc
	}
	return out, nil
}
