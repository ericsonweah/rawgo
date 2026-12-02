package storage

import "testing"

// TestGF256TablesMatchGenerator proves the compile-time gf256Exp/gf256Log literals are
// bit-identical to the import-time init() builders they replaced in erasure_raid.go and
// reedsolomon_scrub.go (primitive polynomial 0x11D, exp table doubled to 512 entries).
func TestGF256TablesMatchGenerator(t *testing.T) {
	var exp [512]byte
	var log [256]byte
	x := 1
	for i := 0; i < 255; i++ {
		exp[i] = byte(x)
		exp[i+255] = byte(x)
		log[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	exp[510] = exp[0]
	exp[511] = exp[1]

	if exp != gf256Exp {
		for i := range exp {
			if exp[i] != gf256Exp[i] {
				t.Fatalf("gf256Exp[%d] = %#02x, want %#02x", i, gf256Exp[i], exp[i])
			}
		}
	}
	if log != gf256Log {
		for i := range log {
			if log[i] != gf256Log[i] {
				t.Fatalf("gf256Log[%d] = %#02x, want %#02x", i, gf256Log[i], log[i])
			}
		}
	}

	// Field sanity: every non-zero element has a multiplicative inverse.
	for a := 1; a < 256; a++ {
		if rsMul(byte(a), rsDiv(1, byte(a))) != 1 || gfMul(byte(a), gfInv(byte(a))) != 1 {
			t.Fatalf("element %#02x has no consistent inverse", a)
		}
	}
}
