package aho

import (
	"bytes"
	"io"
	"math/rand"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestCompiledDoubleArrayACParityAndZeroAllocs(t *testing.T) {
	patterns := []string{
		"he", "she", "his", "hers", "her", "sh", "ushers",
		"SELECT", "FROM", "WHERE", "QUALIFY", "LATERAL",
		"\x00\xFF\x00",
	}

	dfa, err := CompileDoubleArrayACStrings(patterns)
	if err != nil {
		t.Fatalf("CompileDoubleArrayACStrings failed: %v", err)
	}
	if dfa.NumPatterns() != len(patterns) || dfa.NumStates() < 20 || dfa.DoubleArraySize() < dfa.NumStates() {
		t.Fatalf("unexpected DFA stats: patterns=%d states=%d daSize=%d", dfa.NumPatterns(), dfa.NumStates(), dfa.DoubleArraySize())
	}

	// Verify StepDoubleArray matches flat dfaTrans on every valid state across all 256 byte values!
	for s := 0; s < dfa.DoubleArraySize(); s++ {
		if s != 0 && dfa.check[s] < 0 {
			continue
		}
		for b := 0; b < 256; b++ {
			gotDA := dfa.StepDoubleArray(int32(s), byte(b))
			gotFlat := int32(dfa.dfaTrans[s*256+b] & stateIndexMask)
			if gotDA != gotFlat {
				t.Fatalf("state=%d byte=0x%02x: StepDoubleArray=%d != flatDFA=%d", s, b, gotDA, gotFlat)
			}
		}
	}

	legacy, err := Build(patterns)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	corpus := []byte("ushers inhers SELECT * FROM t LATERAL (SELECT 1) QUALIFY r=1 \x00\xFF\x00\xFF\x00")
	gotMatches := dfa.FindAll(corpus)
	wantSummary := legacy.Scan(string(corpus), "***")
	if !reflect.DeepEqual(gotMatches, wantSummary.Matches) {
		t.Fatalf("FindAll mismatch vs v0.1 Automaton:\ngot:  %+v\nwant: %+v", gotMatches, wantSummary.Matches)
	}
	if dfa.CountAll(corpus) != len(wantSummary.Matches) {
		t.Fatalf("CountAll = %d, want %d", dfa.CountAll(corpus), len(wantSummary.Matches))
	}
	if !dfa.ContainsAny(corpus) {
		t.Fatalf("expected ContainsAny(corpus) = true")
	}
	if dfa.ContainsAny([]byte("zzz_no_hits_at_all_12345")) {
		t.Fatalf("expected ContainsAny(absent) = false")
	}

	// Verify early-exit callback support.
	seen := 0
	ret := dfa.ScanCallback(corpus, func(m Match) bool {
		seen++
		return seen < 3
	})
	if seen != 3 || ret != 3 {
		t.Fatalf("expected early-exit ScanCallback to stop at 3 matches, got seen=%d ret=%d", seen, ret)
	}

	// Verify strict 0 allocs/op on ScanCallback, CountAll, and ContainsAny!
	allocsScan := testing.AllocsPerRun(200, func() {
		n := dfa.ScanCallback(corpus, func(m Match) bool {
			return m.End > m.Start
		})
		if n != len(wantSummary.Matches) {
			t.Fatal("count mismatch")
		}
	})
	if allocsScan != 0 {
		t.Fatalf("expected 0 allocs/op for ScanCallback, got %v", allocsScan)
	}

	allocsCount := testing.AllocsPerRun(200, func() {
		if dfa.CountAll(corpus) != len(wantSummary.Matches) {
			t.Fatal("count mismatch")
		}
	})
	if allocsCount != 0 {
		t.Fatalf("expected 0 allocs/op for CountAll, got %v", allocsCount)
	}

	allocsContains := testing.AllocsPerRun(200, func() {
		if !dfa.ContainsAny(corpus) {
			t.Fatal("expected true")
		}
	})
	if allocsContains != 0 {
		t.Fatalf("expected 0 allocs/op for ContainsAny, got %v", allocsContains)
	}
}

func TestLeftmostLongestAndLeftmostFirstAgainstStdlibRegexp(t *testing.T) {
	testCases := []struct {
		name     string
		patterns []string
		texts    []string
	}{
		{
			name:     "overlapping_prefixes_and_bridges",
			patterns: []string{"a", "ab", "bc", "bcd", "abcde", "cd", "de"},
			texts: []string{
				"abcd",
				"abcde",
				"abcbcde",
				"xxabcdexxab",
				"zzzz",
			},
		},
		{
			name:     "lexer_tokens_priority_order",
			patterns: []string{"=", "==", "===", "!=", "!", "<", "<=", "<>", "if", "ifdef", "if_else"},
			texts: []string{
				"a===b!==c<=d<>e",
				"ifdef if_else if == != ===",
			},
		},
		{
			name:     "reverse_priority_order",
			patterns: []string{"abcdef", "abc", "a", "bcdef", "bcd"},
			texts: []string{
				"abcdef",
				"abcxbcdef",
				"abcbcdef",
			},
		},
		{
			name:     "duplicate_patterns_lowest_index_wins",
			patterns: []string{"foo", "foobar", "foo", "bar", "bar"},
			texts: []string{
				"foobarfoo",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dfa, err := CompileDoubleArrayACStrings(tc.patterns)
			if err != nil {
				t.Fatalf("CompileDoubleArrayACStrings failed: %v", err)
			}

			escaped := make([]string, len(tc.patterns))
			for i, p := range tc.patterns {
				escaped[i] = regexp.QuoteMeta(p)
			}
			altExpr := strings.Join(escaped, "|")
			reFirst := regexp.MustCompile(altExpr)
			reLongest := regexp.MustCompile(altExpr)
			reLongest.Longest()

			for _, txt := range tc.texts {
				raw := []byte(txt)

				gotFirst := dfa.FindLeftmostFirstNonOverlapping(raw)
				wantFirstSpans := reFirst.FindAllStringIndex(txt, -1)
				if len(gotFirst) != len(wantFirstSpans) {
					t.Fatalf("text=%q LeftmostFirst count=%d (%+v), want %d (%v)", txt, len(gotFirst), gotFirst, len(wantFirstSpans), wantFirstSpans)
				}
				for i, m := range gotFirst {
					if m.Start != wantFirstSpans[i][0] || m.End != wantFirstSpans[i][1] || m.Pattern != txt[m.Start:m.End] {
						t.Fatalf("text=%q LeftmostFirst[%d]=%+v, want span %v", txt, i, m, wantFirstSpans[i])
					}
					// Verify lowest PatternIndex for the chosen pattern string or priority!
					if tc.patterns[m.PatternIndex] != m.Pattern {
						t.Fatalf("invalid PatternIndex in %+v", m)
					}
				}

				gotLongest := dfa.FindLeftmostLongestNonOverlapping(raw)
				wantLongestSpans := reLongest.FindAllStringIndex(txt, -1)
				if len(gotLongest) != len(wantLongestSpans) {
					t.Fatalf("text=%q LeftmostLongest count=%d (%+v), want %d (%v)", txt, len(gotLongest), gotLongest, len(wantLongestSpans), wantLongestSpans)
				}
				for i, m := range gotLongest {
					if m.Start != wantLongestSpans[i][0] || m.End != wantLongestSpans[i][1] || m.Pattern != txt[m.Start:m.End] {
						t.Fatalf("text=%q LeftmostLongest[%d]=%+v, want span %v", txt, i, m, wantLongestSpans[i])
					}
					// Verify duplicate tie-break picked the lowest PatternIndex with this exact pattern.
					for idx, p := range tc.patterns {
						if p == m.Pattern {
							if m.PatternIndex != idx {
								t.Fatalf("expected lowest PatternIndex %d for %q, got %d", idx, m.Pattern, m.PatternIndex)
							}
							break
						}
					}
				}
			}
		})
	}
}

type oneByteReader struct {
	data []byte
	pos  int
}

func (r *oneByteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.data[r.pos]
	r.pos++
	return 1, nil
}

func TestStreamScannerChunkBoundaryInvariance(t *testing.T) {
	patterns := [][]byte{
		[]byte("alpha"),
		[]byte("pha_beta"),
		[]byte("beta"),
		[]byte("eta_gamma_delta"),
		[]byte("a"),
		[]byte("ab"),
		[]byte("ushers"),
		[]byte("she"),
		[]byte("he"),
		[]byte("hers"),
	}
	dfa, err := CompileDoubleArrayAC(patterns)
	if err != nil {
		t.Fatalf("CompileDoubleArrayAC failed: %v", err)
	}

	rng := rand.New(rand.NewSource(2026))
	var full bytes.Buffer
	for i := 0; i < 60; i++ {
		full.WriteString("xx_alpha_beta_gamma_delta_ushers_ab_")
	}
	fullBytes := full.Bytes()
	wantAll := dfa.FindAll(fullBytes)
	if len(wantAll) < 500 {
		t.Fatalf("expected rich match set, got %d", len(wantAll))
	}

	// 1. Exact 1-byte Feed chunks!
	sc1 := dfa.NewStreamScanner()
	var got1 []Match
	for i := 0; i < len(fullBytes); i++ {
		sc1.Feed(fullBytes[i:i+1], func(m Match) bool {
			got1 = append(got1, m)
			return true
		})
	}
	if sc1.Offset() != len(fullBytes) || !reflect.DeepEqual(got1, wantAll) {
		t.Fatalf("1-byte chunk StreamScanner mismatch: got %d matches, want %d", len(got1), len(wantAll))
	}

	// 2. Prime-sized (7-byte) and random-sized chunks + Reset reuse!
	for _, fixedSize := range []int{2, 3, 7, 13, 64, 509} {
		sc1.Reset()
		var got []Match
		for pos := 0; pos < len(fullBytes); {
			end := pos + fixedSize
			if end > len(fullBytes) {
				end = len(fullBytes)
			}
			got = append(got, sc1.FeedMatches(fullBytes[pos:end])...)
			pos = end
		}
		if !reflect.DeepEqual(got, wantAll) {
			t.Fatalf("chunkSize=%d StreamScanner mismatch", fixedSize)
		}
	}

	// Random chunk sizes including 0-length chunks.
	scRand := NewStreamScanner(dfa)
	var gotRand []Match
	for pos := 0; pos < len(fullBytes); {
		step := rng.Intn(19) // includes 0!
		end := pos + step
		if end > len(fullBytes) {
			end = len(fullBytes)
		}
		scRand.Feed(fullBytes[pos:end], func(m Match) bool {
			gotRand = append(gotRand, m)
			return true
		})
		pos = end
	}
	if !reflect.DeepEqual(gotRand, wantAll) {
		t.Fatalf("random-chunk StreamScanner mismatch")
	}

	// 3. io.Reader streaming over a 1-byte-per-Read reader!
	scReader := dfa.NewStreamScanner()
	gotReader, err := scReader.FindAllReader(&oneByteReader{data: fullBytes})
	if err != nil {
		t.Fatalf("FindAllReader failed: %v", err)
	}
	if !reflect.DeepEqual(gotReader, wantAll) {
		t.Fatalf("io.Reader 1-byte streaming mismatch")
	}

	// 4. Verify 0 allocs/op on StreamScanner.Feed!
	scZero := dfa.NewStreamScanner()
	chunk := fullBytes[:256]
	allocs := testing.AllocsPerRun(200, func() {
		scZero.Feed(chunk, func(m Match) bool {
			return m.End > m.Start
		})
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op for StreamScanner.Feed, got %v", allocs)
	}
}

func TestDoubleArrayFallbackPathDirect(t *testing.T) {
	// Force direct BASE/CHECK/FAIL traversal by clearing dfaTrans on a clone to verify the
	// pure Double-Array fallback path produces 100% identical results & 0 allocs/op!
	patterns := []string{"he", "she", "his", "hers", "alpha", "beta", "ab", "bc", "bcd"}
	dfa, err := CompileDoubleArrayACStrings(patterns)
	if err != nil {
		t.Fatal(err)
	}
	sparseClone := *dfa
	sparseClone.dfaTrans = nil

	txt := []byte("ushers alpha_beta abcd")
	if !reflect.DeepEqual(sparseClone.FindAll(txt), dfa.FindAll(txt)) {
		t.Fatal("Double-Array fallback FindAll mismatch")
	}
	if sparseClone.CountAll(txt) != dfa.CountAll(txt) || sparseClone.ContainsAny(txt) != dfa.ContainsAny(txt) {
		t.Fatal("Double-Array fallback CountAll/ContainsAny mismatch")
	}
	if !reflect.DeepEqual(sparseClone.FindLeftmostLongestNonOverlapping(txt), dfa.FindLeftmostLongestNonOverlapping(txt)) {
		t.Fatal("Double-Array fallback LeftmostLongest mismatch")
	}
	if !reflect.DeepEqual(sparseClone.FindLeftmostFirstNonOverlapping(txt), dfa.FindLeftmostFirstNonOverlapping(txt)) {
		t.Fatal("Double-Array fallback LeftmostFirst mismatch")
	}
	allocs := testing.AllocsPerRun(100, func() {
		sparseClone.ScanCallback(txt, func(m Match) bool { return true })
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on Double-Array fallback ScanCallback, got %v", allocs)
	}
}

func BenchmarkCompiledDoubleArrayAC64KB(b *testing.B) {
	patterns := []string{
		"SELECT", "INSERT", "UPDATE", "DELETE", "MERGE", "QUALIFY", "LATERAL",
		"OVER", "PARTITION", "ROW_NUMBER", "DENSE_RANK", "UNPIVOT", "PIVOT",
		"HTTP/1.1", "Content-Length", "Transfer-Encoding", "Authorization",
	}
	dfa, err := CompileDoubleArrayACStrings(patterns)
	if err != nil {
		b.Fatal(err)
	}
	text := bytes.Repeat([]byte("GET /api/v1/query?sql=SELECT+dept+FROM+payroll+QUALIFY+rnk=1 HTTP/1.1\r\nHost: rawgo.local\r\n\r\n"), 700)

	b.Run("ScanCallback_ZeroAlloc", func(b *testing.B) {
		b.SetBytes(int64(len(text)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			n := dfa.ScanCallback(text, func(m Match) bool { return true })
			if n == 0 {
				b.Fatal("expected matches")
			}
		}
	})

	b.Run("CountAll_ZeroAlloc", func(b *testing.B) {
		b.SetBytes(int64(len(text)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if dfa.CountAll(text) == 0 {
				b.Fatal("expected matches")
			}
		}
	})

	b.Run("ContainsAny_MissFullScan_ZeroAlloc", func(b *testing.B) {
		missText := bytes.Repeat([]byte("abcdefghijklmnopqrstuvwxyz0123456789_no_pattern_match_anywhere_"), 1024)
		b.SetBytes(int64(len(missText)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if dfa.ContainsAny(missText) {
				b.Fatal("unexpected match")
			}
		}
	})
}
