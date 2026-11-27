package booth_test

import (
	"bytes"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/booth"
)

func TestBoothExhaustiveAll3279TernaryStringsAnd3NBound(t *testing.T) {
	alphabet := []byte{'a', 'b', 'c'}
	checked := 0

	var gen func(target int, cur []byte)
	gen = func(target int, cur []byte) {
		if len(cur) == target {
			gotK, gotCanon, comps := booth.LeastCircularRotation(cur)
			if comps > 4*len(cur) {
				t.Fatalf("string %q exceeded 4N linear comparison bound: comps=%d N=%d", string(cur), comps, len(cur))
			}

			// Exact naive O(N^2) oracle for leftmost lexicographically least rotation
			n := len(cur)
			wantCanon := append([]byte(nil), cur...)
			wantK := 0
			buf := make([]byte, n)
			for k := 1; k < n; k++ {
				copy(buf, cur[k:])
				copy(buf[n-k:], cur[:k])
				if bytes.Compare(buf, wantCanon) < 0 {
					copy(wantCanon, buf)
					wantK = k
				}
			}
			if gotK != wantK || !bytes.Equal(gotCanon, wantCanon) {
				t.Fatalf("string %q mismatch: got k=%d (%q), want k=%d (%q)",
					string(cur), gotK, string(gotCanon), wantK, string(wantCanon))
			}
			checked++
			return
		}
		for _, ch := range alphabet {
			gen(target, append(cur, ch))
		}
	}

	for n := 1; n <= 7; n++ {
		gen(n, nil)
	}
	if checked != 3279 {
		t.Fatalf("expected 3279 ternary strings checked, got %d", checked)
	}
}

func TestBoothPresetsAndDeterminism(t *testing.T) {
	cases := []struct {
		preset      string
		wantVerdict string
		wantSafe    bool
	}{
		{"certified_booth_clean", "CERTIFIED_BOOTH_CANONICAL_CLEAN", true},
		{"elevated_booth_cyclic_warn", "WARN_BOOTH_CYCLIC_DRIFT", false},
		{"critical_booth_phase_storm", "CRITICAL_BOOTH_PHASE_STORM", false},
	}
	for _, tc := range cases {
		spec := booth.PresetBoothSpec(tc.preset, "scan-"+tc.preset)
		r1, err := booth.ScanBooth(spec)
		if err != nil {
			t.Fatalf("ScanBooth(%s): %v", tc.preset, err)
		}
		r2, err := booth.ScanBooth(spec)
		if err != nil {
			t.Fatalf("ScanBooth(%s) replay: %v", tc.preset, err)
		}
		if r1.Verdict != tc.wantVerdict || r1.GateBoothSafe != tc.wantSafe {
			t.Fatalf("%s: got verdict=%s safe=%v, want %s/%v", tc.preset, r1.Verdict, r1.GateBoothSafe, tc.wantVerdict, tc.wantSafe)
		}
		if !r1.AllRotationsBound3NOK || !r1.NecklaceInvarianceProvenOK || !r1.NaiveRotationOracleExactOK {
			t.Fatalf("%s: expected all Booth mathematical proof flags true: %+v", tc.preset, r1)
		}
		if r1.ProofDigestSHA256 != r2.ProofDigestSHA256 || r1.PrimitiveOrdinal != 515 {
			t.Fatalf("%s: non-deterministic digest or wrong ordinal: %+v", tc.preset, r1)
		}
	}
}
