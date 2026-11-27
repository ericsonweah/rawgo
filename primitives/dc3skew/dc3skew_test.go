package dc3skew

import (
	"bytes"
	"sort"
	"strings"
	"testing"
)

func TestDC3SkewAllMod3LengthsAndPresets(t *testing.T) {
	repOK, err := ScanDC3Skew(PresetDC3SkewSpec("certified_dc3_skew_mod3_linear_clean", "clean-dc3"))
	if err != nil || !repOK.GateDC3SkewSafe || repOK.Verdict != "CERTIFIED_DC3_SKEW_MOD3_LINEAR_CLEAN" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.CoverMod3PartitionOK || !repOK.SuffixPermutationValidOK || !repOK.DirectSortOracleExactOK {
		t.Fatalf("expected all DC3 invariants true, got %+v", repOK)
	}

	repWarn, err := ScanDC3Skew(PresetDC3SkewSpec("skew_mod3_retry_cluster_near_cap_warn", "warn-dc3"))
	if err != nil || !repWarn.GateDC3SkewSafe || repWarn.Verdict != "WARN_DC3_SKEW_MOD3_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBreach, err := ScanDC3Skew(PresetDC3SkewSpec("critical_dc3_cascade_storm_breach", "breach-dc3"))
	if err != nil || repBreach.GateDC3SkewSafe || repBreach.Verdict != "BREACH_DC3_SKEW_CASCADE_CAP" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBreach)
	}

	// Verify n mod 3 == 0, 1, 2 on deeply repetitive strings forcing multi-level DC3 recursion
	base := strings.Repeat("mississippi_banana_abababab_", 5)
	for delta := 0; delta < 6; delta++ {
		txt := []byte(base[:len(base)-delta])
		got, lvls, _, _ := BuildSuffixArrayDC3(txt)
		if lvls < 2 {
			t.Fatalf("expected multi-level DC3 recursion on repetitive input, got levels=%d", lvls)
		}
		want := make([]int, len(txt))
		for i := range want {
			want[i] = i
		}
		sort.Slice(want, func(i, j int) bool {
			return bytes.Compare(txt[want[i]:], txt[want[j]:]) < 0
		})
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("SA mismatch at n=%d (mod3=%d) idx=%d: got %d want %d", len(txt), len(txt)%3, i, got[i], want[i])
			}
		}
	}
}
