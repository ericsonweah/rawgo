package erasure

import (
	"bytes"
	"errors"
	"testing"
)

func TestGF256FieldAxiomsAndMatrixInversion(t *testing.T) {
	for a := 1; a <= 255; a++ {
		ba := byte(a)
		inv, err := GF256Inv(ba)
		if err != nil {
			t.Fatalf("GF256Inv(%d) failed: %v", a, err)
		}
		if prod := GF256Mul(ba, inv); prod != 1 {
			t.Fatalf("expected %d * inv(%d) = 1, got %d", a, a, prod)
		}
		// Distributive law over sample values
		b := byte((a * 37) & 0xFF)
		c := byte((a * 73) & 0xFF)
		lhs := GF256Mul(ba, GF256Add(b, c))
		rhs := GF256Add(GF256Mul(ba, b), GF256Mul(ba, c))
		if lhs != rhs {
			t.Fatalf("distributive law failed for a=%d, b=%d, c=%d", a, b, c)
		}
	}

	mat, err := NewEncodingMatrix(6, 3)
	if err != nil {
		t.Fatalf("NewEncodingMatrix(6, 3) failed: %v", err)
	}
	// Test that any 6 rows out of 9 form an invertible 6x6 matrix
	sub := mat.SubMatrixRows([]int{0, 2, 4, 6, 7, 8})
	inv, err := sub.Invert()
	if err != nil {
		t.Fatalf("Invert failed on Cauchy submatrix: %v", err)
	}
	prod, err := sub.Multiply(inv)
	if err != nil {
		t.Fatalf("Multiply failed: %v", err)
	}
	id := NewIdentityMatrix(6)
	for r := 0; r < 6; r++ {
		if !bytes.Equal(prod.Data[r], id.Data[r]) {
			t.Fatalf("row %d of sub * inv != I: got %v", r, prod.Data[r])
		}
	}
}

func TestReedSolomonEncodeScrubAndSelfHealAllCombinations(t *testing.T) {
	codec, err := NewCodec(6, 3)
	if err != nil {
		t.Fatalf("NewCodec(6, 3) failed: %v", err)
	}

	payload := bytes.Repeat([]byte("RawGo-Zero-Dependency-Reed-Solomon-GF256-Erasure-Coding!"), 43)
	stripe, err := codec.Encode(payload)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	// Test every 3-shard loss combination out of 9 shards (C(9,3) = 84 combinations)
	total := codec.TotalShards()
	combosTested := 0
	for i := 0; i < total; i++ {
		for j := i + 1; j < total; j++ {
			for l := j + 1; l < total; l++ {
				damaged := stripe.Clone()
				// Drop shard i completely, bit-flip shard j, truncate shard l
				damaged.Shards[i] = nil
				damaged.Shards[j].Data[0] ^= 0xFF
				damaged.Shards[l].Data = damaged.Shards[l].Data[:1]

				scrub := codec.Scrub(damaged)
				if !scrub.Recoverable || scrub.HealthyShards != 6 || len(scrub.CorruptedShardIndices) != 3 {
					t.Fatalf("unexpected scrub report for losses (%d,%d,%d): %+v", i, j, l, scrub)
				}

				rebuilt, heal, err := codec.Reconstruct(damaged)
				if err != nil {
					t.Fatalf("Reconstruct failed for losses (%d,%d,%d): %v", i, j, l, err)
				}
				if !heal.Verified || !bytes.Equal(rebuilt, payload) {
					t.Fatalf("payload mismatch after healing losses (%d,%d,%d)", i, j, l)
				}
				// Verify in-place self-healing restored all 9 shards to healthy state
				postScrub := codec.Scrub(damaged)
				if postScrub.NeedsHeal || postScrub.HealthyShards != 9 {
					t.Fatalf("expected all 9 shards healthy after self-healing, got %+v", postScrub)
				}
				combosTested++
			}
		}
	}
	if combosTested != 84 {
		t.Fatalf("expected 84 3-shard loss combinations tested, got %d", combosTested)
	}

	// Exceeding m=3 losses (4 shards lost) must return ErrTooManyMissingShards
	unrecoverable := stripe.Clone()
	for idx := 0; idx < 4; idx++ {
		unrecoverable.Shards[idx] = nil
	}
	if _, _, err := codec.Reconstruct(unrecoverable); !errors.Is(err, ErrTooManyMissingShards) {
		t.Fatalf("expected ErrTooManyMissingShards when 4 shards lost, got %v", err)
	}
}
