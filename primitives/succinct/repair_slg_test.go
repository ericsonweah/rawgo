package succinct

import "testing"

func TestBuildRePairGrammarAndExtractSubstring(t *testing.T) {
	prev, cur := "B", "A"
	for k := 2; k <= 13; k++ {
		prev, cur = cur, cur+prev
	}
	slg, err := BuildRePairGrammar(cur)
	if err != nil {
		t.Fatalf("BuildRePairGrammar failed: %v", err)
	}
	if !slg.DigramUniquenessVerified || slg.CompressionRatio < 7.0 {
		t.Fatalf("unexpected RePairSLG stats: %+v", slg)
	}
	for _, off := range []int{0, 37, 144, len(cur) - 29} {
		got, err := slg.ExtractSubstring(off, 29)
		if err != nil {
			t.Fatalf("ExtractSubstring(%d) failed: %v", off, err)
		}
		if got != cur[off:off+29] {
			t.Fatalf("slice mismatch at %d: got %q want %q", off, got, cur[off:off+29])
		}
	}
}
