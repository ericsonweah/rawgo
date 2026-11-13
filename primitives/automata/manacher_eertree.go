package automata

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/manacher
// (Glenn K. Manacher O(N) center radii, Rubinchik-Shur Eertree palindromic automaton, and O(N log N) series-link partition).

// AutomataEertreeReport summarizes Manacher O(N) radii and Rubinchik-Shur Eertree construction in primitives/automata.
type AutomataEertreeReport struct {
	RuneLength                     int      `json:"rune_length"`
	OddRadii                       []int    `json:"odd_radii"`
	EvenRadii                      []int    `json:"even_radii"`
	LongestPalindrome              string   `json:"longest_palindrome"`
	TotalPalindromicOccurrences    int64    `json:"total_palindromic_occurrences"`
	NumDistinctPalindromes         int      `json:"num_distinct_palindromes"`
	IsRichWord                     bool     `json:"is_rich_word"`
	MinPartitionCount              int      `json:"min_partition_count"`
	MinPartitionPieces             []string `json:"min_partition_pieces,omitempty"`
	EertreeMultiplicitySumVerified bool     `json:"eertree_multiplicity_sum_verified"`
	MinPartitionExactVerified      bool     `json:"min_partition_exact_verified"`
}

// BuildPalindromicEertreeAndManacher builds Glenn K. Manacher's O(N) odd/even center arrays,
// Mikhail Rubinchik & Arseny Shur's Palindromic Automaton (Eertree), and the O(N log N)
// series-link minimum palindrome factorization inside primitives/automata.
func BuildPalindromicEertreeAndManacher(text string) AutomataEertreeReport {
	runes := []rune(text)
	n := len(runes)
	d1 := make([]int, n)
	d2 := make([]int, n)

	l, r := 0, -1
	for i := 0; i < n; i++ {
		k := 1
		if i <= r {
			if r-i+1 < d1[l+r-i] {
				k = r - i + 1
			} else {
				k = d1[l+r-i]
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
			if r-i+1 < d2[l+r-i+1] {
				k = r - i + 1
			} else {
				k = d2[l+r-i+1]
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

	type pNode struct {
		length int
		link   int
		diff   int
		slink  int
		count  int64
		next   map[rune]int
	}
	nodes := make([]pNode, 2, n+2)
	nodes[0] = pNode{length: -1, link: 0, next: make(map[rune]int)}
	nodes[1] = pNode{length: 0, link: 0, next: make(map[rune]int)}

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
	choice := make([]int, n+1)
	for i := 1; i <= n; i++ {
		dp[i] = n + 1
	}
	sVal := []int{n + 1, n + 1}
	sLen := []int{0, 0}
	last := 1

	for pos := 0; pos < n; pos++ {
		ch := runes[pos]
		u := getFail(last, pos)
		cur, ok := nodes[u].next[ch]
		if !ok {
			cur = len(nodes)
			nd := pNode{length: nodes[u].length + 2, next: make(map[rune]int)}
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
			sVal = append(sVal, n+1)
			sLen = append(sLen, 0)
			nodes[u].next[ch] = cur
		}
		nodes[cur].count++
		last = cur

		pref := pos + 1
		for v := last; nodes[v].length > 0; v = nodes[v].slink {
			shortL := nodes[nodes[v].slink].length + nodes[v].diff
			bv := dp[pref-shortL]
			bl := shortL
			lnk := nodes[v].link
			if nodes[v].diff == nodes[lnk].diff && sVal[lnk] < bv {
				bv = sVal[lnk]
				bl = sLen[lnk] + nodes[v].diff
			}
			sVal[v] = bv
			sLen[v] = bl
			if bv+1 < dp[pref] {
				dp[pref] = bv + 1
				choice[pref] = bl
			}
		}
	}

	var totEertree int64
	for id := len(nodes) - 1; id >= 2; id-- {
		totEertree += nodes[id].count // Wait: propagate first, then sum!
	}
	totEertree = 0
	for id := len(nodes) - 1; id >= 2; id-- {
		if nodes[id].link >= 2 {
			nodes[nodes[id].link].count += nodes[id].count
		}
		totEertree += nodes[id].count
	}

	var totManacher int64
	bestStart, bestLen := 0, 0
	for i := 0; i < n; i++ {
		totManacher += int64(d1[i]) + int64(d2[i])
		if 2*d1[i]-1 > bestLen {
			bestLen = 2*d1[i] - 1
			bestStart = i - d1[i] + 1
		}
		if 2*d2[i] > bestLen {
			bestLen = 2 * d2[i]
			bestStart = i - d2[i]
		}
	}

	var pieces []string
	for cur := n; cur > 0; {
		l := choice[cur]
		pieces = append(pieces, string(runes[cur-l:cur]))
		cur -= l
	}
	for i, j := 0, len(pieces)-1; i < j; i, j = i+1, j-1 {
		pieces[i], pieces[j] = pieces[j], pieces[i]
	}

	partOK := len(pieces) == dp[n]
	var rec []rune
	for _, p := range pieces {
		pr := []rune(p)
		for a, b := 0, len(pr)-1; a < b; a, b = a+1, b-1 {
			if pr[a] != pr[b] {
				partOK = false
			}
		}
		rec = append(rec, pr...)
	}
	if string(rec) != text {
		partOK = false
	}

	longest := ""
	if bestLen > 0 {
		longest = string(runes[bestStart : bestStart+bestLen])
	}
	numDist := len(nodes) - 2
	return AutomataEertreeReport{
		RuneLength:                     n,
		OddRadii:                       d1,
		EvenRadii:                      d2,
		LongestPalindrome:              longest,
		TotalPalindromicOccurrences:    totManacher,
		NumDistinctPalindromes:         numDist,
		IsRichWord:                     numDist == n,
		MinPartitionCount:              dp[n],
		MinPartitionPieces:             pieces,
		EertreeMultiplicitySumVerified: totEertree == totManacher,
		MinPartitionExactVerified:      partOK,
	}
}
