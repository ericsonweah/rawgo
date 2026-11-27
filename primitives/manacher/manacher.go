package manacher

import (
	"errors"
	"sort"
)

var ErrInvalidRange = errors.New("manacher: query range out of rune bounds")

// SubstringQuery specifies a 0-indexed rune slice [Start, End) to test for palindromicity in O(1).
type SubstringQuery struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// AnalyzeRequest configures Manacher O(N) radii, Eertree distinct-palindrome indexing,
// and O(N log N) series-link minimum palindrome factorization.
type AnalyzeRequest struct {
	Text         string           `json:"text"`
	Queries      []SubstringQuery `json:"queries,omitempty"`
	VerifyOracle bool             `json:"verify_oracle,omitempty"`
}

// DistinctPalindrome describes one state in the Rubinchik-Shur Palindromic Automaton (Eertree).
type DistinctPalindrome struct {
	NodeID     int    `json:"node_id"`
	Palindrome string `json:"palindrome"`
	Length     int    `json:"length"`
	Count      int64  `json:"count"`
	SuffixLink int    `json:"suffix_link"`
	SeriesLink int    `json:"series_link"`
	PeriodDiff int    `json:"period_diff"`
}

// AnalyzeResult summarizes linear-time palindromic structure, richness, and minimum partition.
type AnalyzeResult struct {
	RuneLength                     int                  `json:"rune_length"`
	OddRadii                       []int                `json:"odd_radii"`
	EvenRadii                      []int                `json:"even_radii"`
	LongestPalindrome              string               `json:"longest_palindrome"`
	LongestPalindromeStart         int                  `json:"longest_palindrome_start"`
	LongestPalindromeLength        int                  `json:"longest_palindrome_length"`
	TotalPalindromicOccurrences    int64                `json:"total_palindromic_occurrences"`
	NumDistinctPalindromes         int                  `json:"num_distinct_palindromes"`
	IsRichWord                     bool                 `json:"is_rich_word"` // Droubay-Justin-Pirillo upper bound |Pal(w)| == |w|
	DistinctPalindromes            []DistinctPalindrome `json:"distinct_palindromes,omitempty"`
	MinPartitionCount              int                  `json:"min_partition_count"`
	MinPartitionPieces             []string             `json:"min_partition_pieces,omitempty"`
	QueryAnswers                   []bool               `json:"query_answers,omitempty"`
	CenterRadiiExactVerified       bool                 `json:"center_radii_exact_verified"`
	EertreeMultiplicitySumVerified bool                 `json:"eertree_multiplicity_sum_verified"`
	RichnessBoundVerified          bool                 `json:"richness_bound_verified"`
	MinPartitionExactVerified      bool                 `json:"min_partition_exact_verified"`
}

type eertreeNode struct {
	length   int
	link     int
	diff     int
	slink    int
	firstEnd int
	count    int64
	next     map[rune]int
}

// PalindromeIndex holds O(N) Manacher center radii, the Rubinchik-Shur Eertree,
// and O(N log N) minimum palindrome partition tables over UTF-8 runes.
type PalindromeIndex struct {
	runes      []rune
	oddRadii   []int
	evenRadii  []int
	nodes      []eertreeNode
	minPartCnt int
	minPart    []string
}

// ManacherRadii computes Glenn K. Manacher's O(N) odd-center radii d1 and even-center radii d2
// over the UTF-8 runes of text.
func ManacherRadii(text string) ([]int, []int) {
	runes := []rune(text)
	return manacherRunes(runes)
}

func manacherRunes(runes []rune) ([]int, []int) {
	n := len(runes)
	d1 := make([]int, n)
	d2 := make([]int, n)
	l, r := 0, -1
	for i := 0; i < n; i++ {
		k := 1
		if i <= r {
			mir := d1[l+r-i]
			if r-i+1 < mir {
				k = r - i + 1
			} else {
				k = mir
			}
		}
		for i-k >= 0 && i+k < n && runes[i-k] == runes[i+k] {
			k++
		}
		d1[i] = k
		if i+k-1 > r {
			l = i - k + 1
			r = i + k - 1
		}
	}

	l, r = 0, -1
	for i := 0; i < n; i++ {
		k := 0
		if i <= r {
			mir := d2[l+r-i+1]
			if r-i+1 < mir {
				k = r - i + 1
			} else {
				k = mir
			}
		}
		for i-k-1 >= 0 && i+k < n && runes[i-k-1] == runes[i+k] {
			k++
		}
		d2[i] = k
		if i+k-1 > r {
			l = i - k
			r = i + k - 1
		}
	}
	return d1, d2
}

// NewIndex builds a complete Manacher + Rubinchik-Shur Eertree + O(N log N) series-link index.
func NewIndex(text string) *PalindromeIndex {
	runes := []rune(text)
	n := len(runes)
	d1, d2 := manacherRunes(runes)

	nodes := make([]eertreeNode, 2, n+2)
	// Node 0: imaginary length -1 root; Node 1: empty length 0 root.
	nodes[0] = eertreeNode{length: -1, link: 0, diff: 0, slink: 0, next: make(map[rune]int)}
	nodes[1] = eertreeNode{length: 0, link: 0, diff: 0, slink: 0, next: make(map[rune]int)}

	getFail := func(v, pos int) int {
		for {
			L := nodes[v].length
			if pos-1-L >= 0 && runes[pos-1-L] == runes[pos] {
				return v
			}
			v = nodes[v].link
		}
	}

	dp := make([]int, n+1)
	choiceLen := make([]int, n+1)
	for i := 1; i <= n; i++ {
		dp[i] = n + 1
	}
	seriesMinVal := make([]int, 2, n+2)
	seriesMinLen := make([]int, 2, n+2)
	seriesMinVal[0], seriesMinVal[1] = n+1, n+1

	last := 1
	for pos := 0; pos < n; pos++ {
		ch := runes[pos]
		u := getFail(last, pos)
		cur, exists := nodes[u].next[ch]
		if !exists {
			cur = len(nodes)
			nd := eertreeNode{
				length:   nodes[u].length + 2,
				firstEnd: pos,
				next:     make(map[rune]int),
			}
			if nd.length == 1 {
				nd.link = 1
			} else {
				w := getFail(nodes[u].link, pos)
				nd.link = nodes[w].next[ch]
			}
			nd.diff = nd.length - nodes[nd.link].length
			if nd.diff == nodes[nd.link].diff {
				nd.slink = nodes[nd.link].slink
			} else {
				nd.slink = nd.link
			}
			nodes = append(nodes, nd)
			seriesMinVal = append(seriesMinVal, n+1)
			seriesMinLen = append(seriesMinLen, 0)
			nodes[u].next[ch] = cur
		}
		nodes[cur].count++
		last = cur

		// Fici-Gagie-Karkkainen-Kempa / Rubinchik-Shur O(log N) series-link DP step.
		pref := pos + 1
		for v := last; nodes[v].length > 0; v = nodes[v].slink {
			shortLen := nodes[nodes[v].slink].length + nodes[v].diff
			bestVal := dp[pref-shortLen]
			bestL := shortLen
			lnk := nodes[v].link
			if nodes[v].diff == nodes[lnk].diff && seriesMinVal[lnk] < bestVal {
				bestVal = seriesMinVal[lnk]
				bestL = seriesMinLen[lnk] + nodes[v].diff
			}
			seriesMinVal[v] = bestVal
			seriesMinLen[v] = bestL
			if bestVal+1 < dp[pref] {
				dp[pref] = bestVal + 1
				choiceLen[pref] = bestL
			}
		}
	}

	// Accumulate total occurrence multiplicity bottom-up in reverse topological creation order.
	for id := len(nodes) - 1; id >= 2; id-- {
		lnk := nodes[id].link
		if lnk >= 2 {
			nodes[lnk].count += nodes[id].count
		}
	}

	// Reconstruct minimum palindrome partition pieces.
	var pieces []string
	if n > 0 {
		for cur := n; cur > 0; {
			l := choiceLen[cur]
			pieces = append(pieces, string(runes[cur-l:cur]))
			cur -= l
		}
		for i, j := 0, len(pieces)-1; i < j; i, j = i+1, j-1 {
			pieces[i], pieces[j] = pieces[j], pieces[i]
		}
	}

	return &PalindromeIndex{
		runes:      runes,
		oddRadii:   d1,
		evenRadii:  d2,
		nodes:      nodes,
		minPartCnt: dp[n],
		minPart:    pieces,
	}
}

// IsPalindromeSubstring answers in O(1) time whether runes[start:end] is a palindrome.
func (idx *PalindromeIndex) IsPalindromeSubstring(start, end int) (bool, error) {
	if start < 0 || end < start || end > len(idx.runes) {
		return false, ErrInvalidRange
	}
	length := end - start
	if length <= 1 {
		return true, nil
	}
	mid := (start + end) / 2
	if length%2 == 1 {
		return idx.oddRadii[mid] >= (length+1)/2, nil
	}
	return idx.evenRadii[mid] >= length/2, nil
}

func isRunesPalindrome(r []rune) bool {
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		if r[i] != r[j] {
			return false
		}
	}
	return true
}

func exactIntervalMinPartition(runes []rune, idx *PalindromeIndex) int {
	n := len(runes)
	if n == 0 {
		return 0
	}
	dp := make([]int, n+1)
	for i := 1; i <= n; i++ {
		dp[i] = i
		for j := 0; j < i; j++ {
			ok, _ := idx.IsPalindromeSubstring(j, i)
			if ok && dp[j]+1 < dp[i] {
				dp[i] = dp[j] + 1
			}
		}
	}
	return dp[n]
}

// Analyze constructs the Manacher + Eertree + Series-Link index for req.Text and verifies
// center maximality, Eertree occurrence conservation, richness upper bound, and optimal partition.
func Analyze(req AnalyzeRequest) (AnalyzeResult, error) {
	idx := NewIndex(req.Text)
	n := len(idx.runes)

	var qAns []bool
	if len(req.Queries) > 0 {
		qAns = make([]bool, len(req.Queries))
		for i, q := range req.Queries {
			ok, err := idx.IsPalindromeSubstring(q.Start, q.End)
			if err != nil {
				return AnalyzeResult{}, err
			}
			qAns[i] = ok
		}
	}

	var totalManacher int64
	bestStart, bestLen := 0, 0
	radiiOK := true
	for i := 0; i < n; i++ {
		k1 := idx.oddRadii[i]
		totalManacher += int64(k1)
		l1 := 2*k1 - 1
		s1 := i - k1 + 1
		if l1 > bestLen {
			bestLen = l1
			bestStart = s1
		}
		if k1 < 1 || s1 < 0 || i+k1 > n || !isRunesPalindrome(idx.runes[s1:i+k1]) {
			radiiOK = false
		}
		if i-k1 >= 0 && i+k1 < n && idx.runes[i-k1] == idx.runes[i+k1] {
			radiiOK = false
		}

		k2 := idx.evenRadii[i]
		totalManacher += int64(k2)
		if k2 > 0 {
			l2 := 2 * k2
			s2 := i - k2
			if l2 > bestLen {
				bestLen = l2
				bestStart = s2
			}
			if s2 < 0 || i+k2 > n || !isRunesPalindrome(idx.runes[s2:i+k2]) {
				radiiOK = false
			}
		}
		if i-k2-1 >= 0 && i+k2 < n && idx.runes[i-k2-1] == idx.runes[i+k2] {
			radiiOK = false
		}
	}

	numDistinct := len(idx.nodes) - 2
	distinct := make([]DistinctPalindrome, 0, numDistinct)
	var totalEertree int64
	eertreeOK := true
	seenPal := make(map[string]bool, numDistinct)
	for id := 2; id < len(idx.nodes); id++ {
		nd := idx.nodes[id]
		start := nd.firstEnd - nd.length + 1
		sub := idx.runes[start : nd.firstEnd+1]
		palStr := string(sub)
		if seenPal[palStr] || !isRunesPalindrome(sub) || nd.count <= 0 {
			eertreeOK = false
		}
		seenPal[palStr] = true

		// Verify suffix link points to exact longest proper palindromic suffix.
		wantSuffixLen := 0
		for sufStart := 1; sufStart < len(sub); sufStart++ {
			if isRunesPalindrome(sub[sufStart:]) {
				wantSuffixLen = len(sub) - sufStart
				break
			}
		}
		if idx.nodes[nd.link].length != wantSuffixLen {
			eertreeOK = false
		}

		totalEertree += nd.count
		distinct = append(distinct, DistinctPalindrome{
			NodeID:     id,
			Palindrome: palStr,
			Length:     nd.length,
			Count:      nd.count,
			SuffixLink: nd.link,
			SeriesLink: nd.slink,
			PeriodDiff: nd.diff,
		})
	}
	sort.Slice(distinct, func(i, j int) bool {
		if distinct[i].Length != distinct[j].Length {
			return distinct[i].Length < distinct[j].Length
		}
		return distinct[i].Palindrome < distinct[j].Palindrome
	})
	if totalEertree != totalManacher {
		eertreeOK = false
	}

	// Droubay-Justin-Pirillo (2001): |Pal(w)| <= |w| (counting non-empty distinct palindromes).
	richBoundOK := numDistinct <= n
	isRich := numDistinct == n

	// Verify minimum palindrome partition pieces & optional O(N^2) interval-DP oracle.
	partOK := len(idx.minPart) == idx.minPartCnt
	var recon []rune
	for _, p := range idx.minPart {
		pr := []rune(p)
		if len(pr) == 0 || !isRunesPalindrome(pr) {
			partOK = false
		}
		recon = append(recon, pr...)
	}
	if string(recon) != req.Text {
		partOK = false
	}
	if partOK && (req.VerifyOracle || n <= 512) {
		if idx.minPartCnt != exactIntervalMinPartition(idx.runes, idx) {
			partOK = false
		}
	}

	longestStr := ""
	if bestLen > 0 {
		longestStr = string(idx.runes[bestStart : bestStart+bestLen])
	}

	return AnalyzeResult{
		RuneLength:                     n,
		OddRadii:                       idx.oddRadii,
		EvenRadii:                      idx.evenRadii,
		LongestPalindrome:              longestStr,
		LongestPalindromeStart:         bestStart,
		LongestPalindromeLength:        bestLen,
		TotalPalindromicOccurrences:    totalManacher,
		NumDistinctPalindromes:         numDistinct,
		IsRichWord:                     isRich,
		DistinctPalindromes:            distinct,
		MinPartitionCount:              idx.minPartCnt,
		MinPartitionPieces:             idx.minPart,
		QueryAnswers:                   qAns,
		CenterRadiiExactVerified:       radiiOK,
		EertreeMultiplicitySumVerified: eertreeOK,
		RichnessBoundVerified:          richBoundOK,
		MinPartitionExactVerified:      partOK,
	}, nil
}

// BuildCRISPRInvertedRepeatPalindromeBenchmark returns a CRISPR-Cas palindromic repeat-spacer
// locus benchmark with embedded dyad-symmetric hairpins and range queries.
func BuildCRISPRInvertedRepeatPalindromeBenchmark() AnalyzeRequest {
	// Prefix "GTTTGAAACAAAGTTTC" (indices 0..17, containing 15-bp palindrome "TTTGAAACAAAGTTT" at 1..16),
	// followed by 21-bp palindrome "GCATGCATGCACGTACGTACG" at 17..38, and repeat "GTTTGAAACAAAGTTTC".
	text := "GTTTGAAACAAAGTTTCGCATGCATGCACGTACGTACGGTTTGAAACAAAGTTTC"
	return AnalyzeRequest{
		Text:         text,
		VerifyOracle: true,
		Queries: []SubstringQuery{
			{Start: 0, End: 17},  // "GTTTGAAACAAAGTTTC" -> G != C, false
			{Start: 1, End: 16},  // "TTTGAAACAAAGTTT" -> 15-bp palindrome, true
			{Start: 17, End: 38}, // "GCATGCATGCACGTACGTACG" -> 21-bp palindrome, true
		},
	}
}
