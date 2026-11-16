package fst

import (
	"bytes"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"
)

func bruteForceEditDistance(a, b []byte, damerauOSA bool) int {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
		dp[i][0] = i
	}
	for j := 0; j <= m; j++ {
		dp[0][j] = j
	}
	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			best := dp[i-1][j-1] + cost
			if dp[i-1][j]+1 < best {
				best = dp[i-1][j] + 1
			}
			if dp[i][j-1]+1 < best {
				best = dp[i][j-1] + 1
			}
			if damerauOSA && i >= 2 && j >= 2 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				if dp[i-2][j-2]+1 < best {
					best = dp[i-2][j-2] + 1
				}
			}
			dp[i][j] = best
		}
	}
	return dp[n][m]
}

func buildSyntheticSortedCorpus(count int, seed int64) []LexiconEntry {
	rng := rand.New(rand.NewSource(seed))
	stems := []string{
		"", "a", "ab", "alg", "algo", "algorithm", "algorithms",
		"btree", "buffer", "byte", "bytes",
		"cache", "column", "comp", "compile", "compiled", "compiler", "compilers", "compiling",
		"compress", "compressed", "compression",
		"cursor", "data", "database", "decode", "decoder", "delta",
		"edit", "elias", "encode", "encoder", "engine",
		"fano", "filter", "finite", "fst", "fuzzy",
		"graph", "grapheme", "graphic", "graphics",
		"hash", "index", "incremental", "join", "kernel", "key",
		"levenshtein", "lexicon", "lcp", "lookup",
		"merge", "minimal", "morsel", "node", "offset",
		"page", "pager", "parse", "parser", "pivot", "prefix", "probe",
		"query", "range", "rank", "repeat", "row",
		"sais", "scan", "search", "select", "skew", "slice", "sort", "sparse", "sqlite", "state", "stream", "suffix",
		"table", "token", "transduce", "transducer", "transducers", "trie", "tuple",
		"unpivot", "value", "vector", "view", "wal", "window",
	}
	suffixes := []string{"", "s", "ed", "er", "ers", "ing", "ion", "ions", "_v1", "_v2", "_idx", "_0", "_1", "_42"}
	kv := make(map[string]uint64, count+len(stems)*len(suffixes))
	for i, st := range stems {
		if st == "" {
			kv[""] = 7
			continue
		}
		for j, sfx := range suffixes {
			w := st + sfx
			kv[w] = uint64((i+1)*131 + j*17)
		}
	}
	alpha := "abcdefghirstuvwxyz_"
	for len(kv) < count {
		ln := 2 + rng.Intn(10)
		buf := make([]byte, ln)
		for i := range buf {
			buf[i] = alpha[rng.Intn(len(alpha))]
		}
		kv[string(buf)] = uint64(rng.Intn(1_000_000))
	}

	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	entries := make([]LexiconEntry, len(keys))
	for i, k := range keys {
		entries[i] = LexiconEntry{Key: k, Value: kv[k]}
	}
	return entries
}

func TestCompiledFSTMihovMaurelZeroAllocAndSerialization(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	entries := buildSyntheticSortedCorpus(2500, 20261116)

	// Verify out-of-order key rejection
	badBuilder := NewMinimalFSTBuilder()
	if err := badBuilder.InsertString("beta", 2); err != nil {
		t.Fatalf("unexpected first insert error: %v", err)
	}
	if err := badBuilder.InsertString("alpha", 1); err == nil {
		t.Fatalf("expected out-of-order insert error")
	}

	// Build with streaming MinimalFSTBuilder
	builder := NewMinimalFSTBuilderWithCapacity(65536)
	for _, e := range entries {
		if err := builder.InsertString(e.Key, e.Value); err != nil {
			t.Fatalf("InsertString(%q): %v", e.Key, err)
		}
	}
	if builder.Len() != len(entries) {
		t.Fatalf("builder.Len() = %d, want %d", builder.Len(), len(entries))
	}
	cfst, err := builder.Finish()
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if builder.RegistryHits() == 0 {
		t.Fatalf("expected substantial suffix state deduplication hits, got 0")
	}

	// Verify state count matches reference Daciuk-Mihov MinimalFST
	refFST, err := BuildMinimalLexiconFST(entries)
	if err != nil {
		t.Fatalf("BuildMinimalLexiconFST: %v", err)
	}
	if cfst.NumStates() != len(refFST.States) {
		t.Fatalf("CompiledFST NumStates = %d, want minimal %d", cfst.NumStates(), len(refFST.States))
	}

	// Round-trip flat byte image deserialization + corruption detection
	raw := append([]byte(nil), cfst.Bytes()...)
	loaded, err := LoadCompiledFST(raw)
	if err != nil {
		t.Fatalf("LoadCompiledFST: %v", err)
	}
	corrupted := append([]byte(nil), raw...)
	corrupted[len(corrupted)-1] ^= 0xff
	if _, err := LoadCompiledFST(corrupted); err == nil {
		t.Fatalf("expected checksum error on corrupted flat image")
	}

	// Exact bijection check over all entries + misses
	for _, e := range entries {
		got, ok := loaded.Get([]byte(e.Key))
		if !ok || got != e.Value {
			t.Fatalf("Get(%q) = (%d, %v), want (%d, true)", e.Key, got, ok, e.Value)
		}
		gotS, okS := loaded.GetString(e.Key)
		if !okS || gotS != e.Value {
			t.Fatalf("GetString(%q) = (%d, %v), want (%d, true)", e.Key, gotS, okS, e.Value)
		}
	}
	for _, miss := range []string{"!absent", "compilerz", "zzzzzzzzzz", "compil"} {
		if _, ok := loaded.GetString(miss); ok {
			t.Fatalf("expected miss for %q", miss)
		}
	}

	// Strict 0-allocation verification for Get, GetString, and CommonPrefixIter
	hitKey := []byte("compilers_v2")
	missKey := []byte("compilers_nonexistent")
	allocsHit := testing.AllocsPerRun(200, func() {
		v, ok := loaded.Get(hitKey)
		if !ok || v == 0 {
			t.Fatal("unexpected miss")
		}
	})
	allocsMiss := testing.AllocsPerRun(200, func() {
		if _, ok := loaded.Get(missKey); ok {
			t.Fatal("unexpected hit")
		}
	})
	var pfxScratch [16]FSTPrefixMatch
	allocsPrefix := testing.AllocsPerRun(200, func() {
		res := loaded.CommonPrefixSearchInto(hitKey, pfxScratch[:0])
		if len(res) < 4 {
			t.Fatalf("expected >=4 prefixes, got %d", len(res))
		}
	})
	if allocsHit != 0 || allocsMiss != 0 || allocsPrefix != 0 {
		t.Fatalf("expected 0 allocations, got hit=%.1f miss=%.1f prefix=%.1f", allocsHit, allocsMiss, allocsPrefix)
	}

	// Verify CommonPrefixSearch exactness on "compilers_v2_extra"
	probe := []byte("compilers_v2_extra")
	gotPfx := loaded.CommonPrefixSearch(probe)
	var wantPfx []FSTPrefixMatch
	for l := 0; l <= len(probe); l++ {
		sub := string(probe[:l])
		idx := sort.Search(len(entries), func(i int) bool { return entries[i].Key >= sub })
		if idx < len(entries) && entries[idx].Key == sub {
			wantPfx = append(wantPfx, FSTPrefixMatch{Prefix: probe[:l:l], Value: entries[idx].Value})
		}
	}
	if !reflect.DeepEqual(gotPfx, wantPfx) {
		t.Fatalf("CommonPrefixSearch mismatch:\ngot:  %+v\nwant: %+v", gotPfx, wantPfx)
	}
}

func TestCompiledFSTRangeIterExactnessAndZeroStepAllocs(t *testing.T) {
	entries := buildSyntheticSortedCorpus(1500, 99182736)
	cfst, err := BuildCompiledFST(entries)
	if err != nil {
		t.Fatalf("BuildCompiledFST: %v", err)
	}

	// 1. Full unbounded scan [nil, nil]
	all := cfst.RangeIter(nil, nil).Collect()
	if !reflect.DeepEqual(all, entries) {
		t.Fatalf("RangeIter(nil, nil) count=%d, want %d", len(all), len(entries))
	}

	// 2. Inverted bounds [z, a] -> empty
	if got := cfst.RangeIter([]byte("z"), []byte("a")).Collect(); len(got) != 0 {
		t.Fatalf("expected empty inverted range, got %d", len(got))
	}

	// 3. Randomized [low, high] differential checks (both exact keys and synthetic mid-keys)
	rng := rand.New(rand.NewSource(424242))
	for trial := 0; trial < 120; trial++ {
		var low, high []byte
		switch trial % 4 {
		case 0:
			i := rng.Intn(len(entries))
			j := rng.Intn(len(entries))
			if i > j {
				i, j = j, i
			}
			low = []byte(entries[i].Key)
			high = []byte(entries[j].Key)
		case 1:
			low = []byte(fmt.Sprintf("%c%c", 'a'+rng.Intn(20), 'a'+rng.Intn(20)))
			high = []byte(fmt.Sprintf("%c%c~", low[0]+byte(rng.Intn(4)), 'a'+rng.Intn(20)))
		case 2:
			low = nil
			high = []byte(entries[rng.Intn(len(entries))].Key)
		case 3:
			low = []byte(entries[rng.Intn(len(entries))].Key)
			high = nil
		}

		got := cfst.RangeIter(low, high).Collect()
		var want []LexiconEntry
		for _, e := range entries {
			kb := []byte(e.Key)
			if low != nil && bytes.Compare(kb, low) < 0 {
				continue
			}
			if high != nil && bytes.Compare(kb, high) > 0 {
				continue
			}
			want = append(want, e)
		}
		if len(got) != len(want) || (len(got) > 0 && !reflect.DeepEqual(got, want)) {
			t.Fatalf("trial %d RangeIter(%q, %q) mismatch: got %d entries, want %d", trial, low, high, len(got), len(want))
		}
	}

	// 4. Verify bounded-registry streaming builder on larger key stream still preserves exactness
	smallReg := NewMinimalFSTBuilderWithCapacity(32)
	for _, e := range entries {
		if err := smallReg.InsertString(e.Key, e.Value); err != nil {
			t.Fatalf("smallReg Insert: %v", err)
		}
	}
	boundedFST, err := smallReg.Finish()
	if err != nil {
		t.Fatalf("smallReg Finish: %v", err)
	}
	if got := boundedFST.RangeIter(nil, nil).Collect(); !reflect.DeepEqual(got, entries) {
		t.Fatalf("bounded-registry CompiledFST lost bijection: got %d entries, want %d", len(got), len(entries))
	}
}

func TestSchulzMihovLevenshteinAutomatonBruteForceParity(t *testing.T) {
	entries := buildSyntheticSortedCorpus(3000, 77712345)
	cfst, err := BuildCompiledFST(entries)
	if err != nil {
		t.Fatalf("BuildCompiledFST: %v", err)
	}

	queries := []string{
		"compilr",     // deletion
		"transduxer",  // substitution
		"comprssion",  // deletion
		"lagorithm",   // adjacent transposition "la" <-> "al"
		"teh",         // short transposition
		"grapehme",    // internal transposition "eh" <-> "he"
		"elais",       // transposition "ai" <-> "ia"
		"sqlite3",     // insertion
		"a",           // near empty key ""
		"",            // empty query
		"unpivto",     // trailing transposition
	}

	for _, useOSA := range []bool{false, true} {
		for _, k := range []int{1, 2} {
			for _, q := range queries {
				qb := []byte(q)
				got, err := SearchFuzzyFST(cfst, qb, k, useOSA)
				if err != nil {
					t.Fatalf("SearchFuzzyFST(q=%q, k=%d, osa=%v): %v", q, k, useOSA, err)
				}

				var want []FuzzyMatch
				for _, e := range entries {
					d := bruteForceEditDistance([]byte(e.Key), qb, useOSA)
					if d <= k {
						want = append(want, FuzzyMatch{
							Key:      e.Key,
							Value:    e.Value,
							Distance: d,
						})
					}
				}
				if len(got) != len(want) {
					t.Fatalf("SearchFuzzyFST(q=%q, k=%d, osa=%v) count=%d, want %d\ngot:  %+v\nwant: %+v",
						q, k, useOSA, len(got), len(want), got, want)
				}
				for i := range want {
					if got[i] != want[i] {
						t.Fatalf("SearchFuzzyFST(q=%q, k=%d, osa=%v) mismatch at %d: got %+v, want %+v",
							q, k, useOSA, i, got[i], want[i])
					}
				}
			}
		}
	}

	// Verify Damerau–OSA specifically catches adjacent transposition at k=1 where standard Levenshtein requires k=2
	stdHits, _ := cfst.SearchFuzzyFST([]byte("lagorithm"), 1, false)
	osaHits, _ := cfst.SearchFuzzyFST([]byte("lagorithm"), 1, true)
	foundStd := false
	for _, h := range stdHits {
		if h.Key == "algorithm" {
			foundStd = true
		}
	}
	foundOSA := false
	for _, h := range osaHits {
		if h.Key == "algorithm" && h.Distance == 1 {
			foundOSA = true
		}
	}
	if foundStd || !foundOSA {
		t.Fatalf("expected 'algorithm' at k=1 only under Damerau-OSA: std=%v osa=%v", stdHits, osaHits)
	}
}

func BenchmarkCompiledFSTBuild_10KKeys(b *testing.B) {
	entries := buildSyntheticSortedCorpus(10000, 202601)
	rawKeys := make([][]byte, len(entries))
	for i, e := range entries {
		rawKeys[i] = []byte(e.Key)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		builder := NewMinimalFSTBuilder()
		for j := range rawKeys {
			_ = builder.Insert(rawKeys[j], entries[j].Value)
		}
		_, _ = builder.Finish()
	}
}

func BenchmarkCompiledFSTGetZeroAlloc_10KKeys(b *testing.B) {
	entries := buildSyntheticSortedCorpus(10000, 202601)
	cfst, err := BuildCompiledFST(entries)
	if err != nil {
		b.Fatal(err)
	}
	probes := make([][]byte, 256)
	for i := range probes {
		probes[i] = []byte(entries[(i*37)%len(entries)].Key)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v, ok := cfst.Get(probes[i&255])
		if !ok {
			b.Fatal(v)
		}
	}
}

func BenchmarkCompiledFSTFuzzyLevenshteinK1_10KKeys(b *testing.B) {
	entries := buildSyntheticSortedCorpus(10000, 202601)
	cfst, err := BuildCompiledFST(entries)
	if err != nil {
		b.Fatal(err)
	}
	la, err := NewLevenshteinAutomaton([]byte("transduxer"), 1, true)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hits := cfst.IntersectLevenshtein(la)
		if len(hits) == 0 {
			b.Fatal("expected fuzzy match")
		}
	}
}

func BenchmarkCompiledFSTFuzzyLevenshteinK2_10KKeys(b *testing.B) {
	entries := buildSyntheticSortedCorpus(10000, 202601)
	cfst, err := BuildCompiledFST(entries)
	if err != nil {
		b.Fatal(err)
	}
	la, err := NewLevenshteinAutomaton([]byte("transduxer"), 2, true)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hits := cfst.IntersectLevenshtein(la)
		if len(hits) == 0 {
			b.Fatal("expected fuzzy match")
		}
	}
}
