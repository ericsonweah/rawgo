package larssonsadakane

import (
	"bytes"
	"sort"
	"testing"
)

func TestLarssonSadakaneAdversarialStringsAndPresets(t *testing.T) {
	repOK, err := ScanLarssonSadakane(PresetLarssonSadakaneSpec("certified_larsson_sadakane_doubling_clean", "clean-lss"))
	if err != nil || !repOK.GateLarssonSadakaneSafe || repOK.Verdict != "CERTIFIED_LARSSON_SADAKANE_DOUBLING_CLEAN" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.SingletonRunSkipValidOK || !repOK.InverseRankBijectionOK || !repOK.DirectSortOracleExactOK {
		t.Fatalf("expected all Larsson-Sadakane invariants true: %+v", repOK)
	}

	repWarn, err := ScanLarssonSadakane(PresetLarssonSadakaneSpec("long_tie_group_doubling_near_cap_warn", "warn-lss"))
	if err != nil || !repWarn.GateLarssonSadakaneSafe || repWarn.Verdict != "WARN_LARSSON_SADAKANE_TIES_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBrk, err := ScanLarssonSadakane(PresetLarssonSadakaneSpec("critical_larsson_cascade_storm_breach", "brk-lss"))
	if err != nil || repBrk.GateLarssonSadakaneSafe || repBrk.Verdict != "BREACH_LARSSON_SADAKANE_CASCADE_CAP" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBrk)
	}

	for _, s := range []string{
		"a", "aaaaaa", "mississippi", "abracadabraabracadabra",
		"abaababaabaababaababa", "01001010010010100101001",
	} {
		raw := []byte(s)
		sa, rk, _, _, _, skipOK := BuildSuffixArrayLarssonSadakane(raw)
		if !skipOK || len(sa) != len(raw) {
			t.Fatalf("skipOK=%v len(sa)=%d for %q", skipOK, len(sa), s)
		}
		want := make([]int, len(raw))
		for i := range want {
			want[i] = i
		}
		sort.Slice(want, func(i, j int) bool {
			return bytes.Compare(raw[want[i]:], raw[want[j]:]) < 0
		})
		for i := range sa {
			if sa[i] != want[i] || sa[rk[i]] != i {
				t.Fatalf("mismatch for %q at %d: sa=%v want=%v rk=%v", s, i, sa, want, rk)
			}
		}
	}
}
