// Origin: primitives/reedsolomon (RawGo native first-party copy for standalone independence)
package storage

import "errors"

var (
	rsExp [512]byte
	rsLog [256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		rsExp[i] = byte(x)
		rsLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	for i := 255; i < 512; i++ {
		rsExp[i] = rsExp[i-255]
	}
}

func rsMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return rsExp[int(rsLog[a])+int(rsLog[b])]
}

func rsDiv(a, b byte) byte {
	if a == 0 {
		return 0
	}
	return rsExp[int(rsLog[a])+255-int(rsLog[b])]
}

func rsPow(a byte, n int) byte {
	if n == 0 {
		return 1
	}
	if a == 0 {
		return 0
	}
	e := (int(rsLog[a]) * n) % 255
	if e < 0 {
		e += 255
	}
	return rsExp[e]
}

// ReedSolomonBlockScrubber protects storage blocks against silent bit-rot using GF(2^8)
// Berlekamp-Massey syndrome decoding, Chien search, and Forney error evaluation.
type ReedSolomonBlockScrubber struct {
	ParityBytes int
	Generator   []byte
}

// NewReedSolomonBlockScrubber constructs a GF(2^8) Reed-Solomon block scrubber with parityBytes (2t) parity symbols.
func NewReedSolomonBlockScrubber(parityBytes int) (*ReedSolomonBlockScrubber, error) {
	if parityBytes < 2 || parityBytes > 64 || parityBytes%2 != 0 {
		return nil, errors.New("storage: parityBytes must be even in [2, 64]")
	}
	gen := []byte{1}
	for i := 0; i < parityBytes; i++ {
		root := rsExp[i]
		next := make([]byte, len(gen)+1)
		for j := 0; j < len(gen); j++ {
			next[j] ^= gen[j]
			next[j+1] ^= rsMul(gen[j], root)
		}
		gen = next
	}
	return &ReedSolomonBlockScrubber{ParityBytes: parityBytes, Generator: gen}, nil
}

// SealBlock appends ParityBytes of systematic Reed-Solomon ECC to data.
func (s *ReedSolomonBlockScrubber) SealBlock(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)+s.ParityBytes > 255 {
		return nil, errors.New("storage: block length out of GF(2^8) codeword bounds")
	}
	out := make([]byte, len(data)+s.ParityBytes)
	copy(out, data)
	for i := 0; i < len(data); i++ {
		coef := out[i]
		if coef != 0 {
			for j := 1; j < len(s.Generator); j++ {
				out[i+j] ^= rsMul(s.Generator[j], coef)
			}
		}
	}
	copy(out, data)
	return out, nil
}

// ScrubAndHeal verifies syndromes and heals up to ParityBytes/2 corrupted bytes in sealedBlock.
func (s *ReedSolomonBlockScrubber) ScrubAndHeal(sealedBlock []byte) ([]byte, []int, error) {
	synd := make([]byte, s.ParityBytes)
	clean := true
	for i := 0; i < s.ParityBytes; i++ {
		alphaI := rsExp[i]
		var v byte
		for _, b := range sealedBlock {
			v = rsMul(v, alphaI) ^ b
		}
		synd[i] = v
		if v != 0 {
			clean = false
		}
	}
	if clean {
		return append([]byte(nil), sealedBlock[:len(sealedBlock)-s.ParityBytes]...), nil, nil
	}

	// Berlekamp-Massey
	lambda := []byte{1}
	B := []byte{1}
	L, m := 0, 1
	var b byte = 1
	for r := 0; r < len(synd); r++ {
		delta := synd[r]
		for j := 1; j <= L && j < len(lambda); j++ {
			delta ^= rsMul(lambda[j], synd[r-j])
		}
		if delta == 0 {
			m++
			continue
		}
		scale := rsDiv(delta, b)
		need := len(B) + m
		if len(lambda) > need {
			need = len(lambda)
		}
		T := make([]byte, need)
		copy(T, lambda)
		for i := 0; i < len(B); i++ {
			T[i+m] ^= rsMul(scale, B[i])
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
	for len(lambda) > 1 && lambda[len(lambda)-1] == 0 {
		lambda = lambda[:len(lambda)-1]
	}

	// Chien Search
	var positions []int
	n := len(sealedBlock)
	for pos := 0; pos < n; pos++ {
		xInv := rsPow(2, -(n-1-pos))
		var eval byte
		xp := byte(1)
		for k := 0; k < len(lambda); k++ {
			eval ^= rsMul(lambda[k], xp)
			xp = rsMul(xp, xInv)
		}
		if eval == 0 {
			positions = append(positions, pos)
		}
	}
	if len(positions) != len(lambda)-1 {
		return nil, nil, errors.New("storage: uncorrectable bit-rot in sealed block")
	}

	// Forney error evaluation
	omega := make([]byte, s.ParityBytes)
	for k := 0; k < s.ParityBytes; k++ {
		var sum byte
		for j := 0; j <= k && j < len(lambda); j++ {
			sum ^= rsMul(synd[k-j], lambda[j])
		}
		omega[k] = sum
	}
	repaired := append([]byte(nil), sealedBlock...)
	for _, pos := range positions {
		X := rsPow(2, n-1-pos)
		XInv := rsPow(2, -(n-1-pos))
		var om, deriv byte
		xp := byte(1)
		for k := 0; k < len(omega); k++ {
			om ^= rsMul(omega[k], xp)
			xp = rsMul(xp, XInv)
		}
		for k := 1; k < len(lambda); k += 2 {
			deriv ^= rsMul(lambda[k], rsPow(XInv, k-1))
		}
		repaired[pos] ^= rsDiv(rsMul(X, om), deriv)
	}
	return repaired[:n-s.ParityBytes], positions, nil
}
