package reedsolomon

import (
	"errors"
	"fmt"
)

var (
	gfExp [512]byte
	gfLog [256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d // x^8 + x^4 + x^3 + x^2 + 1
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

// GFAdd returns a + b in GF(2^8) (bitwise XOR).
func GFAdd(a, b byte) byte { return a ^ b }

// GFMul returns a * b in GF(2^8).
func GFMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

// GFDiv returns a / b in GF(2^8).
func GFDiv(a, b byte) byte {
	if b == 0 {
		panic("reedsolomon: division by zero in GF(2^8)")
	}
	if a == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+255-int(gfLog[b])]
}

// GFPow returns a^n in GF(2^8) for any integer n.
func GFPow(a byte, n int) byte {
	if n == 0 {
		return 1
	}
	if a == 0 {
		return 0
	}
	exp := (int(gfLog[a]) * n) % 255
	if exp < 0 {
		exp += 255
	}
	return gfExp[exp]
}

// GFInv returns a^{-1} in GF(2^8).
func GFInv(a byte) byte {
	if a == 0 {
		panic("reedsolomon: inverse of zero in GF(2^8)")
	}
	return gfExp[255-int(gfLog[a])]
}

// ReedSolomonCodec encodes and decodes systematic Reed-Solomon codewords over GF(2^8).
type ReedSolomonCodec struct {
	ParitySymbols int    `json:"parity_symbols"`
	Generator     []byte `json:"generator"` // highest-degree first: x^{2t} + g_{2t-1} x^{2t-1} + ... + g_0
}

// NewReedSolomonCodec constructs a systematic Reed-Solomon codec with paritySymbols (2t) parity bytes.
func NewReedSolomonCodec(paritySymbols int) (*ReedSolomonCodec, error) {
	if paritySymbols < 2 || paritySymbols > 64 || paritySymbols%2 != 0 {
		return nil, errors.New("reedsolomon: paritySymbols must be an even integer in [2, 64]")
	}
	// Build generator polynomial g(x) = prod_{i=0}^{2t-1} (x - alpha^i) in highest-degree-first order
	gen := []byte{1}
	for i := 0; i < paritySymbols; i++ {
		root := gfExp[i]
		next := make([]byte, len(gen)+1)
		for j := 0; j < len(gen); j++ {
			next[j] ^= gen[j]
			next[j+1] ^= GFMul(gen[j], root)
		}
		gen = next
	}
	return &ReedSolomonCodec{
		ParitySymbols: paritySymbols,
		Generator:     gen,
	}, nil
}

// EncodeSystematic appends ParitySymbols Reed-Solomon parity bytes to msg.
func (c *ReedSolomonCodec) EncodeSystematic(msg []byte) ([]byte, error) {
	if len(msg) == 0 || len(msg)+c.ParitySymbols > 255 {
		return nil, errors.New("reedsolomon: total codeword length must be in [1+ParitySymbols, 255]")
	}
	out := make([]byte, len(msg)+c.ParitySymbols)
	copy(out, msg)

	// Synthetic polynomial division of msg(x)*x^{2t} by Generator(x)
	for i := 0; i < len(msg); i++ {
		coef := out[i]
		if coef != 0 {
			for j := 1; j < len(c.Generator); j++ {
				out[i+j] ^= GFMul(c.Generator[j], coef)
			}
		}
	}
	// Restore systematic message prefix
	copy(out, msg)
	return out, nil
}

// ComputeSyndromes evaluates S_i = codeword(alpha^i) for i = 0, ..., 2t-1.
func (c *ReedSolomonCodec) ComputeSyndromes(codeword []byte) []byte {
	synd := make([]byte, c.ParitySymbols)
	for i := 0; i < c.ParitySymbols; i++ {
		alphaI := gfExp[i]
		var val byte
		for _, b := range codeword {
			val = GFMul(val, alphaI) ^ b
		}
		synd[i] = val
	}
	return synd
}

// AllZeroSyndromes returns true if every syndrome symbol is zero.
func AllZeroSyndromes(syndromes []byte) bool {
	for _, s := range syndromes {
		if s != 0 {
			return false
		}
	}
	return true
}

// BerlekampMassey synthesizes the minimal error-locator polynomial Lambda(z) = 1 + Lambda_1 z + ... + Lambda_v z^v
// (returned in degree-ascending order: Lambda[k] is coefficient of z^k).
func BerlekampMassey(syndromes []byte) []byte {
	lambda := []byte{1}
	B := []byte{1}
	L := 0
	m := 1
	var b byte = 1

	for r := 0; r < len(syndromes); r++ {
		// Discrepancy delta = S_r + sum_{j=1}^L Lambda[j] * S_{r-j}
		delta := syndromes[r]
		for j := 1; j <= L && j < len(lambda); j++ {
			delta ^= GFMul(lambda[j], syndromes[r-j])
		}
		if delta == 0 {
			m++
			continue
		}
		scale := GFDiv(delta, b)
		needLen := len(B) + m
		if len(lambda) > needLen {
			needLen = len(lambda)
		}
		T := make([]byte, needLen)
		copy(T, lambda)
		for i := 0; i < len(B); i++ {
			T[i+m] ^= GFMul(scale, B[i])
		}
		if 2*L <= r {
			L = r + 1 - L
			B = lambda
			b = delta
			m = 1
		} else {
			m++
		}
		lambda = T
	}
	// Trim trailing zeros
	for len(lambda) > 1 && lambda[len(lambda)-1] == 0 {
		lambda = lambda[:len(lambda)-1]
	}
	return lambda
}

// ChienSearch finds the corrupted byte indices in [0, codewordLen) from the roots of Lambda(z).
func ChienSearch(lambda []byte, codewordLen int) ([]int, error) {
	numErrors := len(lambda) - 1
	if numErrors == 0 {
		return nil, nil
	}
	var positions []int
	for pos := 0; pos < codewordLen; pos++ {
		power := codewordLen - 1 - pos // X_l = alpha^power
		xInv := GFPow(2, -power)       // X_l^{-1}
		var eval byte
		xInvPow := byte(1)
		for k := 0; k < len(lambda); k++ {
			eval ^= GFMul(lambda[k], xInvPow)
			xInvPow = GFMul(xInvPow, xInv)
		}
		if eval == 0 {
			positions = append(positions, pos)
		}
	}
	if len(positions) != numErrors {
		return nil, fmt.Errorf("reedsolomon: Chien search found %d roots, expected %d (uncorrectable errors)", len(positions), numErrors)
	}
	return positions, nil
}

// ForneyCorrect evaluates error magnitudes via Forney's algorithm and returns the repaired codeword.
func (c *ReedSolomonCodec) ForneyCorrect(codeword, syndromes, lambda []byte, errPositions []int) ([]byte, error) {
	twoT := c.ParitySymbols
	// Error evaluator polynomial Omega(z) = S(z) * Lambda(z) mod z^{2t}
	omega := make([]byte, twoT)
	for k := 0; k < twoT; k++ {
		var sum byte
		for j := 0; j <= k && j < len(lambda); j++ {
			sum ^= GFMul(syndromes[k-j], lambda[j])
		}
		omega[k] = sum
	}

	repaired := append([]byte(nil), codeword...)
	n := len(codeword)
	for _, pos := range errPositions {
		power := n - 1 - pos
		X := GFPow(2, power)
		XInv := GFInv(X)

		// Evaluate Omega(X^{-1})
		var omegaVal byte
		xInvPow := byte(1)
		for k := 0; k < len(omega); k++ {
			omegaVal ^= GFMul(omega[k], xInvPow)
			xInvPow = GFMul(xInvPow, XInv)
		}

		// Evaluate formal derivative Lambda'(X^{-1}) = sum_{k odd} Lambda[k] * (X^{-1})^{k-1}
		var derivVal byte
		for k := 1; k < len(lambda); k += 2 {
			derivVal ^= GFMul(lambda[k], GFPow(XInv, k-1))
		}
		if derivVal == 0 {
			return nil, errors.New("reedsolomon: zero formal derivative in Forney algorithm")
		}

		errMag := GFDiv(GFMul(X, omegaVal), derivVal)
		repaired[pos] ^= errMag
	}
	return repaired, nil
}

// DecodeAndCorrect detects and corrects up to ParitySymbols/2 unknown symbol errors in received.
func (c *ReedSolomonCodec) DecodeAndCorrect(received []byte) ([]byte, []byte, []int, error) {
	if len(received) <= c.ParitySymbols || len(received) > 255 {
		return nil, nil, nil, errors.New("reedsolomon: invalid received codeword length")
	}
	synd := c.ComputeSyndromes(received)
	if AllZeroSyndromes(synd) {
		cw := append([]byte(nil), received...)
		return cw, cw[:len(cw)-c.ParitySymbols], nil, nil
	}

	lambda := BerlekampMassey(synd)
	if len(lambda)-1 > c.ParitySymbols/2 {
		return nil, nil, nil, errors.New("reedsolomon: error count exceeds correction capacity t")
	}
	positions, err := ChienSearch(lambda, len(received))
	if err != nil {
		return nil, nil, nil, err
	}
	repaired, err := c.ForneyCorrect(received, synd, lambda, positions)
	if err != nil {
		return nil, nil, nil, err
	}
	// Verify post-repair syndromes are identically zero
	if !AllZeroSyndromes(c.ComputeSyndromes(repaired)) {
		return nil, nil, nil, errors.New("reedsolomon: post-repair syndrome verification failed")
	}
	return repaired, repaired[:len(repaired)-c.ParitySymbols], positions, nil
}
