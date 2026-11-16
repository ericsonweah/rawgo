package bitap

import (
	"errors"
	"math/rand"
	"strings"
	"testing"
)

// independentSemiGlobalOracle computes for each exclusive end offset endExcl in 1..len(text)
// the exact minimum edit distance min_{0 <= s <= endExcl} dist(pattern, text[s:endExcl])
// using an independent 2D Wagner-Fischer / Damerau-OSA dynamic programming table.
func independentSemiGlobalOracle(wm *WuManberBitap, text string) []int {
	m := wm.PatternLength()
	n := len(text)
	dp := make([][]int, m+1)
	for i := 0; i <= m; i++ {
		dp[i] = make([]int, n+1)
		dp[i][0] = i
	}
	// Free start anywhere in text: dp[0][j] = 0 for all j >= 0.
	for j := 0; j <= n; j++ {
		dp[0][j] = 0
	}

	for j := 1; j <= n; j++ {
		bj := text[j-1]
		for i := 1; i <= m; i++ {
			cost := 1
			if wm.atomMatchesByte(i-1, bj) {
				cost = 0
			}
			best := dp[i-1][j-1] + cost
			if dp[i-1][j]+1 < best {
				best = dp[i-1][j] + 1
			}
			if dp[i][j-1]+1 < best {
				best = dp[i][j-1] + 1
			}
			if wm.opts.Transposition && i >= 2 && j >= 2 &&
				wm.atomMatchesByte(i-1, text[j-2]) && wm.atomMatchesByte(i-2, bj) {
				// Note: in semi-global search with free start at row 0, any substring starting at s <= j-2
				// uses standard dp[i-2][j-2] + 1!
				if dp[i-2][j-2]+1 < best {
					best = dp[i-2][j-2] + 1
				}
			}
			dp[i][j] = best
		}
	}

	out := make([]int, n)
	for j := 1; j <= n; j++ {
		out[j-1] = dp[m][j]
	}
	return out
}

func assertMatchesAgreeWithOracle(t *testing.T, wm *WuManberBitap, text string) {
	t.Helper()
	oracle := independentSemiGlobalOracle(wm, text)
	matches := wm.FindAllApprox(text)
	byteMatches := wm.FindAllApproxBytes([]byte(text))
	if len(matches) != len(byteMatches) {
		t.Fatalf("FindAllApprox (%d) != FindAllApproxBytes (%d)", len(matches), len(byteMatches))
	}

	var expectedEnds []int
	var expectedDists []int
	for idx, sc := range oracle {
		if sc <= wm.MaxEdits() {
			expectedEnds = append(expectedEnds, idx+1)
			expectedDists = append(expectedDists, sc)
		}
	}

	if len(matches) != len(expectedEnds) {
		t.Fatalf("pattern=%q k=%d opts=%+v text=%q: got %d matches (%+v), want %d ends %v (dists %v)",
			wm.rawPattern, wm.MaxEdits(), wm.opts, text, len(matches), matches, len(expectedEnds), expectedEnds, expectedDists)
	}

	for i, m := range matches {
		if m.EndIndex != expectedEnds[i] || m.EditDistance != expectedDists[i] {
			t.Fatalf("match[%d] = %+v, want EndIndex=%d EditDistance=%d", i, m, expectedEnds[i], expectedDists[i])
		}
		if m.StartIndex < 0 || m.StartIndex > m.EndIndex || m.EndIndex > len(text) {
			t.Fatalf("invalid span in match[%d]: %+v", i, m)
		}
		if m.MatchedText != text[m.StartIndex:m.EndIndex] {
			t.Fatalf("MatchedText %q != slice %q", m.MatchedText, text[m.StartIndex:m.EndIndex])
		}
		actualSegDist := wm.ExactDPDistance(m.MatchedText)
		if actualSegDist != m.EditDistance {
			t.Fatalf("reconstructed segment %q ExactDPDistance=%d != reported EditDistance=%d",
				m.MatchedText, actualSegDist, m.EditDistance)
		}
		if byteMatches[i] != m {
			t.Fatalf("byteMatches[%d]=%+v != matches[%d]=%+v", i, byteMatches[i], i, m)
		}
	}

	gotContains := wm.ContainsApprox(text)
	gotContainsBytes := wm.ContainsApproxBytes([]byte(text))
	wantContains := len(expectedEnds) > 0
	if gotContains != wantContains || gotContainsBytes != wantContains {
		t.Fatalf("ContainsApprox=%v ContainsApproxBytes=%v, want %v", gotContains, gotContainsBytes, wantContains)
	}
}

func TestWuManberSingleWordMultiWordAndDamerauOracle(t *testing.T) {
	// 1. Single-word exact & approximate Levenshtein + Damerau transposition
	// Notice "abcd" vs "acbd" has Levenshtein=2, Damerau=1!
	wmLev, err := CompileWuManberBitap("abcd", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !wmLev.IsSingleWord() || wmLev.ContainsApprox("zzzacbdzzz") {
		t.Fatalf("expected standard Levenshtein k=1 NOT to match transposition 'acbd'")
	}

	wmDam, err := CompileDamerauBitap("abcd", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !wmDam.ContainsApprox("zzzacbdzzz") {
		t.Fatalf("expected Damerau k=1 to match transposition 'acbd'")
	}
	assertMatchesAgreeWithOracle(t, wmLev, "zzzacbdzzz_abcd_abxd_abc_axbcd")
	assertMatchesAgreeWithOracle(t, wmDam, "zzzacbdzzz_abcd_abxd_bacd_abdc")

	// 2. Boundary m = 63 (single-word max) and m = 64, 65, 92 (multi-word) including cross-word transposition at 63<->64!
	for _, patLen := range []int{1, 7, 31, 63, 64, 65, 92} {
		var sb strings.Builder
		alpha := "abcdefghij"
		for i := 0; i < patLen; i++ {
			sb.WriteByte(alpha[i%len(alpha)])
		}
		pat := sb.String()

		// Construct mutated copy with adjacent transposition across index min(patLen-2, 63) + 1 substitution + 1 insertion.
		mutBytes := []byte(pat)
		if patLen >= 65 {
			// Transpose P[63] and P[64] directly across the 64-bit word boundary!
			mutBytes[63], mutBytes[64] = mutBytes[64], mutBytes[63]
		} else if patLen >= 2 {
			mutBytes[0], mutBytes[1] = mutBytes[1], mutBytes[0]
		}
		text := "xx_prefix_" + string(mutBytes) + "_mid_" + pat + "_suffix"

		for _, k := range []int{0, 1, 2, 3} {
			for _, trans := range []bool{false, true} {
				wm, err := CompileWuManberBitapWithOptions(pat, k, WuManberOptions{Transposition: trans})
				if err != nil {
					t.Fatalf("m=%d k=%d trans=%v compile failed: %v", patLen, k, trans, err)
				}
				if (patLen <= 63) != wm.IsSingleWord() {
					t.Fatalf("m=%d IsSingleWord=%v mismatch", patLen, wm.IsSingleWord())
				}
				assertMatchesAgreeWithOracle(t, wm, text)
			}
		}
	}

	// 3. Randomized fuzz parity against Wagner-Fischer / Damerau-OSA oracle!
	rng := rand.New(rand.NewSource(1337))
	dna := "ACGT"
	for trial := 0; trial < 30; trial++ {
		m := 4 + rng.Intn(72) // exercises both m <= 63 and m > 63
		pBuf := make([]byte, m)
		for i := range pBuf {
			pBuf[i] = dna[rng.Intn(len(dna))]
		}
		tBuf := make([]byte, 140)
		for i := range tBuf {
			tBuf[i] = dna[rng.Intn(len(dna))]
		}
		k := rng.Intn(4)
		trans := trial%2 == 1
		wm, err := CompileWuManberBitapWithOptions(string(pBuf), k, WuManberOptions{Transposition: trans})
		if err != nil {
			t.Fatal(err)
		}
		assertMatchesAgreeWithOracle(t, wm, string(tBuf))
	}
}

func TestWildcardCharacterClassAndCaseInsensitiveZeroAllocs(t *testing.T) {
	// Pattern with '?' single-byte wildcard, '[a-z]' range, '[^0-9]' negated class, and case-insensitive ASCII.
	pat := "user_[a-z][a-z]??_[^0-9]\\?"
	wm, err := CompileWildcardBitap(pat, 1, true)
	if err != nil {
		t.Fatalf("CompileWildcardBitap failed: %v", err)
	}

	text := "log: USER_AB99_X? and exact user_xy12_Z? plus 1-edit USER_MN77_Z! and nonmatch 000000000000"
	assertMatchesAgreeWithOracle(t, wm, text)

	hits := wm.FindAllApprox(text)
	if len(hits) < 3 {
		t.Fatalf("expected >= 3 exact/1-edit wildcard matches, got %+v", hits)
	}
	foundExact0 := false
	for _, h := range hits {
		if h.EditDistance == 0 && (h.MatchedText == "USER_AB99_X?" || h.MatchedText == "user_xy12_Z?") {
			foundExact0 = true
		}
	}
	if !foundExact0 {
		t.Fatalf("expected exact distance-0 case-insensitive wildcard match in %+v", hits)
	}

	// Verify 0 allocs/op on ContainsApprox and ScanApproxCallback (single-word m <= 63).
	allocsContains := testing.AllocsPerRun(200, func() {
		if !wm.ContainsApprox(text) {
			t.Fatal("expected true")
		}
	})
	if allocsContains != 0 {
		t.Fatalf("expected 0 allocs/op for ContainsApprox, got %v", allocsContains)
	}

	allocsScan := testing.AllocsPerRun(200, func() {
		n := wm.ScanApproxCallback(text, func(m ApproxMatch) bool {
			return m.EndIndex >= m.StartIndex
		})
		if n == 0 {
			t.Fatal("expected matches")
		}
	})
	if allocsScan != 0 {
		t.Fatalf("expected 0 allocs/op for ScanApproxCallback, got %v", allocsScan)
	}

	// Verify 0 allocs/op on multi-word (m = 96 > 63) ContainsApprox and ScanApproxCallback!
	longPat := strings.Repeat("[a-f0-9]?", 48) // 96 pattern atoms (> 63 -> 2 uint64 words)
	wmMulti, err := CompileWildcardBitap(longPat, 2, true)
	if err != nil {
		t.Fatalf("CompileWildcardBitap(multi) failed: %v", err)
	}
	if wmMulti.IsSingleWord() || wmMulti.PatternLength() != 96 {
		t.Fatalf("expected 96-atom multi-word matcher")
	}
	longText := "header_" + strings.Repeat("a9", 48) + "_footer"
	assertMatchesAgreeWithOracle(t, wmMulti, longText)

	allocsMulti := testing.AllocsPerRun(100, func() {
		if !wmMulti.ContainsApprox(longText) {
			t.Fatal("expected match")
		}
		wmMulti.ScanApproxCallback(longText, func(m ApproxMatch) bool {
			return true
		})
	})
	if allocsMulti != 0 {
		t.Fatalf("expected 0 allocs/op for multi-word ContainsApprox/ScanApproxCallback, got %v", allocsMulti)
	}
}

func TestWuManberValidationErrors(t *testing.T) {
	if _, err := CompileWuManberBitap("", 1); !errors.Is(err, ErrEmptyPattern) {
		t.Fatalf("expected ErrEmptyPattern, got %v", err)
	}
	if _, err := CompileWuManberBitap("abc", -1); !errors.Is(err, ErrInvalidMaxDist) {
		t.Fatalf("expected ErrInvalidMaxDist, got %v", err)
	}
	for _, badWild := range []string{"[a-z", "[]", "[^]", "[z-a]", "abc\\"} {
		if _, err := CompileWildcardBitap(badWild, 0, false); !errors.Is(err, ErrInvalidCharacterClass) {
			t.Fatalf("pattern %q: expected ErrInvalidCharacterClass, got %v", badWild, err)
		}
	}
}

func BenchmarkWuManberBitap(b *testing.B) {
	text := strings.Repeat("ATCGATCGATCGATCGATCGATCGATCGATCG_GAGTCCGAGCAGAAGAAGAAGGG_TTAA_", 256)

	b.Run("SingleWord_k2_ContainsApprox", func(b *testing.B) {
		wm, err := CompileWuManberBitap("GAGTCCGAGCAGAAGAAGAAGGG", 2)
		if err != nil {
			b.Fatal(err)
		}
		missText := strings.Repeat("CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC", 512)
		b.SetBytes(int64(len(missText)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if wm.ContainsApprox(missText) {
				b.Fatal("unexpected match")
			}
		}
	})

	b.Run("WildcardClass_k1_ScanApproxCallback", func(b *testing.B) {
		wm, err := CompileWildcardBitap("GAGTCC[GATC]?GCAGAAGAAGA[^0-9]GGG", 1, true)
		if err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(len(text)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			n := wm.ScanApproxCallback(text, func(m ApproxMatch) bool { return true })
			if n == 0 {
				b.Fatal("expected hits")
			}
		}
	})

	b.Run("MultiWord96_k2_ContainsApprox", func(b *testing.B) {
		wm, err := CompileWuManberBitap(strings.Repeat("ACGTAGCT", 12), 2)
		if err != nil {
			b.Fatal(err)
		}
		missText := strings.Repeat("TTTTTTTTTTTTTTTT", 1024)
		b.SetBytes(int64(len(missText)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if wm.ContainsApprox(missText) {
				b.Fatal("unexpected match")
			}
		}
	})
}
