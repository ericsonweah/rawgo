package lyndon

import (
	"errors"
	"sort"
)

var ErrInvalidDeBruijn = errors.New("lyndon: De Bruijn alphabet must have >= 1 distinct rune and order >= 1")

// AnalyzeRequest configures Duval Lyndon factorization, Booth/Duval minimal cyclic rotation,
// and Gusfield Z-array prefix/pattern matching.
type AnalyzeRequest struct {
	Text         string   `json:"text"`
	Patterns     []string `json:"patterns,omitempty"`
	VerifyOracle bool     `json:"verify_oracle,omitempty"`
}

// LyndonPower groups consecutive identical Lyndon factors w^Exponent in the Chen-Fox-Lyndon factorization.
type LyndonPower struct {
	Word     string `json:"word"`
	Start    int    `json:"start"`
	Length   int    `json:"length"`
	Exponent int    `json:"exponent"`
}

// PatternMatch records all 0-indexed rune offsets where Pattern occurs in Text via sentinel-free Z-matching.
type PatternMatch struct {
	Pattern   string `json:"pattern"`
	Positions []int  `json:"positions"`
}

// AnalyzeResult summarizes Lyndon structure, canonical necklace rotation, and Z-array certificates.
type AnalyzeResult struct {
	RuneLength                   int            `json:"rune_length"`
	Factors                      []string       `json:"factors"`
	GroupedPowers                []LyndonPower  `json:"grouped_powers"`
	IsLyndonWord                 bool           `json:"is_lyndon_word"`
	SmallestNonEmptySuffix       string         `json:"smallest_non_empty_suffix"`
	MinimalRotationOffset        int            `json:"minimal_rotation_offset"`
	CanonicalNecklace            string         `json:"canonical_necklace"`
	NecklaceMinimalPeriod        int            `json:"necklace_minimal_period"`
	IsPrimitiveNecklace          bool           `json:"is_primitive_necklace"`
	ZValues                      []int          `json:"z_values"`
	PatternMatches               []PatternMatch `json:"pattern_matches,omitempty"`
	ChenFoxLyndonUniqueVerified  bool           `json:"chen_fox_lyndon_unique_verified"`
	BoothDuvalRotationVerified   bool           `json:"booth_duval_rotation_verified"`
	ZArrayExactLCPVerified       bool           `json:"z_array_exact_lcp_verified"`
	PatternMatchesExactVerified  bool           `json:"pattern_matches_exact_verified"`
}

func compareRunes(a, b []rune) int {
	m := len(a)
	if len(b) < m {
		m = len(b)
	}
	for i := 0; i < m; i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

// IsLyndonRunes checks directly whether w is non-empty and strictly lexicographically smaller
// than all of its non-empty proper suffixes.
func IsLyndonRunes(w []rune) bool {
	if len(w) == 0 {
		return false
	}
	for suf := 1; suf < len(w); suf++ {
		if compareRunes(w, w[suf:]) >= 0 {
			return false
		}
	}
	return true
}

// FactorizeLyndon computes the unique Chen-Fox-Lyndon factorization s = w_1 >= w_2 >= ... >= w_m
// in O(N) time and O(1) auxiliary workspace using Jean-Pierre Duval's (1983) algorithm.
func FactorizeLyndon(text string) []string {
	r := []rune(text)
	n := len(r)
	var out []string
	for i := 0; i < n; {
		j, k := i+1, i
		for j < n && r[k] <= r[j] {
			if r[k] < r[j] {
				k = i
			} else {
				k++
			}
			j++
		}
		step := j - k
		for i <= k {
			out = append(out, string(r[i:i+step]))
			i += step
		}
	}
	return out
}

// MinimalCyclicRotation computes the smallest starting rune index offset in [0, N) minimizing
// the cyclic shift s[offset:] + s[:offset], together with the canonical necklace string and minimal period,
// in O(N) time via Duval's doubled-string factorization.
func MinimalCyclicRotation(text string) (int, string, int) {
	r := []rune(text)
	n := len(r)
	if n == 0 {
		return 0, "", 0
	}
	doubled := make([]rune, 2*n)
	copy(doubled, r)
	copy(doubled[n:], r)

	ans := 0
	lastStep := n
	for i := 0; i < n; {
		ans = i
		j, k := i+1, i
		for j < 2*n && doubled[k] <= doubled[j] {
			if doubled[k] < doubled[j] {
				k = i
			} else {
				k++
			}
			j++
		}
		step := j - k
		lastStep = step
		for i <= k {
			i += step
		}
	}
	canon := string(doubled[ans : ans+n])
	period := n
	if lastStep > 0 && n%lastStep == 0 {
		ok := true
		for idx := lastStep; idx < n; idx++ {
			if doubled[ans+idx] != doubled[ans+idx-lastStep] {
				ok = false
				break
			}
		}
		if ok {
			period = lastStep
		}
	}
	return ans, canon, period
}

// BoothMinimalRotation computes the lexicographically minimal cyclic rotation start index
// in O(N) time using Kellogg S. Booth's (1980) modified KMP failure-function algorithm.
func BoothMinimalRotation(text string) int {
	s := []rune(text)
	n := len(s)
	if n <= 1 {
		return 0
	}
	f := make([]int, 2*n)
	for i := range f {
		f[i] = -1
	}
	k := 0
	for j := 1; j < 2*n; j++ {
		sj := s[j%n]
		i := f[j-k-1]
		for i != -1 && sj != s[(k+i+1)%n] {
			if sj < s[(k+i+1)%n] {
				k = j - i - 1
			}
			i = f[i]
		}
		if sj != s[(k+i+1)%n] {
			if sj < s[k%n] {
				k = j
			}
			f[j-k] = -1
		} else {
			f[j-k] = i + 1
		}
	}
	return k % n
}

// ZArray computes Dan Gusfield's Z-array in O(N) time where Z[0] = N (for N > 0) and
// Z[i] = LCP(runes, runes[i:]) for 1 <= i < N.
func ZArray(text string) []int {
	return zArrayRunes([]rune(text))
}

func zArrayRunes(r []rune) []int {
	n := len(r)
	if n == 0 {
		return nil
	}
	z := make([]int, n)
	z[0] = n
	left, right := 0, 0
	for i := 1; i < n; i++ {
		if i < right {
			rem := right - i
			if z[i-left] < rem {
				z[i] = z[i-left]
			} else {
				z[i] = rem
			}
		}
		for i+z[i] < n && r[z[i]] == r[i+z[i]] {
			z[i]++
		}
		if i+z[i] > right {
			left = i
			right = i + z[i]
		}
	}
	return z
}

// FindPatternZ finds all 0-indexed rune positions of non-empty pattern in text in O(|P| + |T|) time
// and O(|P|) space using sentinel-free Z-box scanning (immune to alphabet collisions).
func FindPatternZ(text, pattern string) []int {
	t := []rune(text)
	p := []rune(pattern)
	n, m := len(t), len(p)
	if m == 0 || m > n {
		return nil
	}
	zp := zArrayRunes(p)
	var hits []int
	left, right := 0, 0
	for i := 0; i < n; i++ {
		match := 0
		if i < right {
			rem := right - i
			if zp[i-left] < rem {
				match = zp[i-left]
			} else {
				match = rem
			}
		}
		for match < m && i+match < n && p[match] == t[i+match] {
			match++
		}
		if i+match > right {
			left = i
			right = i + match
		}
		if match == m {
			hits = append(hits, i)
		}
	}
	return hits
}

// DeBruijnSequence generates the lexicographically smallest cyclic De Bruijn sequence B(k, order)
// of length k^order by concatenating all Lyndon words over sorted alphabet whose length divides order
// in lexicographic order (Fredricksen & Maiorana 1978).
func DeBruijnSequence(alphabet string, order int) (string, error) {
	if order < 1 || order > 16 {
		return "", ErrInvalidDeBruijn
	}
	raw := []rune(alphabet)
	seen := make(map[rune]bool, len(raw))
	var alpha []rune
	for _, c := range raw {
		if !seen[c] {
			seen[c] = true
			alpha = append(alpha, c)
		}
	}
	sort.Slice(alpha, func(i, j int) bool { return alpha[i] < alpha[j] })
	k := len(alpha)
	if k == 0 {
		return "", ErrInvalidDeBruijn
	}
	if k == 1 {
		return string(alpha[0]), nil
	}

	// FKM necklace/Lyndon generator in O(1) amortized time per character.
	a := make([]int, order+1)
	var out []rune
	var fkm func(t, p int)
	fkm = func(t, p int) {
		if t > order {
			if order%p == 0 {
				for idx := 1; idx <= p; idx++ {
					out = append(out, alpha[a[idx]])
				}
			}
			return
		}
		a[t] = a[t-p]
		fkm(t+1, p)
		for j := a[t-p] + 1; j < k; j++ {
			a[t] = j
			fkm(t+1, t)
		}
	}
	fkm(1, 1)
	return string(out), nil
}

// Analyze computes Duval's Lyndon factorization, Booth & Duval minimal cyclic rotations,
// and Gusfield's Z-array & pattern matches, verifying all combinatorial invariants.
func Analyze(req AnalyzeRequest) (AnalyzeResult, error) {
	r := []rune(req.Text)
	n := len(r)
	factors := FactorizeLyndon(req.Text)

	var powers []LyndonPower
	runePos := 0
	for i := 0; i < len(factors); {
		w := factors[i]
		wLen := len([]rune(w))
		exp := 1
		for i+exp < len(factors) && factors[i+exp] == w {
			exp++
		}
		powers = append(powers, LyndonPower{
			Word:     w,
			Start:    runePos,
			Length:   wLen,
			Exponent: exp,
		})
		runePos += wLen * exp
		i += exp
	}

	// Smallest non-empty suffix via Duval property: in s = w_1 >= w_2 >= ... >= w_m,
	// wait: is the smallest non-empty suffix ALWAYS w_m?
	// Check "aba": CFL factorization is "ab" >= "a", smallest suffix IS "a" = w_2!
	// Check "abacaba": CFL factorization is "abac" >= "ab" >= "a", smallest suffix IS "a"!
	// Wait: what about "aab" (Lyndon word: m=1, w_1 = "aab", suffixes "aab" < "ab" < "b" -> smallest suffix IS "aab" = w_1)!
	// What about "abab": CFL factorization is "ab" >= "ab"; suffixes are "abab", "bab", "ab", "b", and "ab" < "abab" < "b" < "bab", so smallest suffix IS "ab" = w_m!!
	// Theorem (Duval 1983): The lexicographically smallest non-empty suffix of s is ALWAYS the last Lyndon factor w_m!
	smallestSuffix := ""
	if len(factors) > 0 {
		smallestSuffix = factors[len(factors)-1]
	}

	rotDuval, canon, period := MinimalCyclicRotation(req.Text)
	rotBooth := BoothMinimalRotation(req.Text)
	zVals := zArrayRunes(r)

	// Verify Chen-Fox-Lyndon uniqueness invariants: concatenation == Text, each w_i Lyndon, w_1 >= ... >= w_m, and smallest suffix == w_m.
	cflOK := true
	var recon []rune
	for idx, f := range factors {
		fr := []rune(f)
		if !IsLyndonRunes(fr) {
			cflOK = false
			break
		}
		if idx > 0 && compareRunes([]rune(factors[idx-1]), fr) < 0 {
			cflOK = false
			break
		}
		recon = append(recon, fr...)
	}
	if string(recon) != req.Text {
		cflOK = false
	}
	if cflOK && n > 0 && (req.VerifyOracle || n <= 512) {
		bestSuf := r
		for sIdx := 1; sIdx < n; sIdx++ {
			if compareRunes(r[sIdx:], bestSuf) < 0 {
				bestSuf = r[sIdx:]
			}
		}
		if string(bestSuf) != smallestSuffix {
			cflOK = false
		}
	}

	// Verify Booth == Duval minimal rotation and (for n <= 512) optimality over all cyclic shifts.
	rotOK := rotBooth == rotDuval
	if rotOK && n > 0 && (req.VerifyOracle || n <= 512) {
		canonRunes := []rune(canon)
		for shift := 0; shift < n; shift++ {
			cand := append(append([]rune(nil), r[shift:]...), r[:shift]...)
			cmp := compareRunes(canonRunes, cand)
			if cmp > 0 || (cmp == 0 && shift < rotDuval) {
				rotOK = false
				break
			}
		}
	}

	// Verify Z-array exact LCP invariants.
	zOK := true
	if n > 0 {
		if zVals[0] != n {
			zOK = false
		}
		for i := 1; i < n && zOK; i++ {
			zi := zVals[i]
			if zi < 0 || i+zi > n {
				zOK = false
				break
			}
			for k := 0; k < zi; k++ {
				if r[k] != r[i+k] {
					zOK = false
					break
				}
			}
			if i+zi < n && r[zi] == r[i+zi] {
				zOK = false
			}
		}
	}

	patOK := true
	var matches []PatternMatch
	for _, pat := range req.Patterns {
		hits := FindPatternZ(req.Text, pat)
		matches = append(matches, PatternMatch{Pattern: pat, Positions: hits})
		pr := []rune(pat)
		if len(pr) > 0 && len(pr) <= n && (req.VerifyOracle || n <= 1024) {
			var want []int
			for i := 0; i+len(pr) <= n; i++ {
				if compareRunes(r[i:i+len(pr)], pr) == 0 {
					want = append(want, i)
				}
			}
			if len(want) != len(hits) {
				patOK = false
			} else {
				for idx := range want {
					if want[idx] != hits[idx] {
						patOK = false
						break
					}
				}
			}
		}
	}

	isLyndon := len(factors) == 1 && n > 0
	isPrimNecklace := n > 0 && period == n

	return AnalyzeResult{
		RuneLength:                  n,
		Factors:                     factors,
		GroupedPowers:               powers,
		IsLyndonWord:                isLyndon,
		SmallestNonEmptySuffix:      smallestSuffix,
		MinimalRotationOffset:       rotDuval,
		CanonicalNecklace:           canon,
		NecklaceMinimalPeriod:       period,
		IsPrimitiveNecklace:         isPrimNecklace,
		ZValues:                     zVals,
		PatternMatches:              matches,
		ChenFoxLyndonUniqueVerified: cflOK,
		BoothDuvalRotationVerified:  rotOK,
		ZArrayExactLCPVerified:      zOK,
		PatternMatchesExactVerified: patOK,
	}, nil
}

// BuildDeBruijnAndPlasmidLyndonBenchmark builds a circular DNA plasmid origin-canonicalization
// and De Bruijn motif-discovery benchmark.
func BuildDeBruijnAndPlasmidLyndonBenchmark() AnalyzeRequest {
	db, _ := DeBruijnSequence("ACGT", 3) // 64-bp universal 3-mer De Bruijn necklace!
	// Rotate by 19 bp so MinimalCyclicRotation recovers the exact origin!
	r := []rune(db)
	rotated := string(append(append([]rune(nil), r[19:]...), r[:19]...))
	return AnalyzeRequest{
		Text:         rotated,
		Patterns:     []string{"AAA", "ACG", "TGT", "GGG"},
		VerifyOracle: true,
	}
}
