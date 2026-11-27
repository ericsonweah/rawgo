package ukkonen

import (
	"errors"
	"sort"
)

var (
	// ErrEmptyInput indicates an empty text or document slice.
	ErrEmptyInput = errors.New("ukkonen: empty input string or document list")
)

type stNode struct {
	start      int
	end        *int
	suffixLink int
	children   map[byte]int
	suffixIdx  int
}

// SuffixTree represents a compressed Ukkonen Suffix Tree over Text + sentinel.
type SuffixTree struct {
	Text  string
	raw   string
	nodes []stNode
	root  int
}

// EertreeResult holds the Rubinchik-Shur Palindromic Tree (Eertree) analysis of a string.
type EertreeResult struct {
	DistinctPalindromes    int            `json:"distinct_palindromes"`
	TotalPalindromeOccs    int            `json:"total_palindrome_occs"`
	LongestPalindrome      string         `json:"longest_palindrome"`
	PalindromeFrequencies  map[string]int `json:"palindrome_frequencies"`
}

// BuildUkkonenSuffixTree constructs a compressed suffix tree for text using Ukkonen's O(N) online algorithm.
func BuildUkkonenSuffixTree(text string) (*SuffixTree, error) {
	if len(text) == 0 {
		return nil, ErrEmptyInput
	}
	// Append unique terminal sentinel byte 0x00
	raw := text + "\x00"
	n := len(raw)

	rootEnd := -1
	nodes := []stNode{
		{
			start:      -1,
			end:        &rootEnd,
			suffixLink: -1,
			children:   make(map[byte]int),
			suffixIdx:  -1,
		},
	}

	newNode := func(start int, end *int) int {
		id := len(nodes)
		nodes = append(nodes, stNode{
			start:      start,
			end:        end,
			suffixLink: 0,
			children:   make(map[byte]int),
			suffixIdx:  -1,
		})
		return id
	}

	edgeLen := func(id int) int {
		return *(nodes[id].end) - nodes[id].start + 1
	}

	leafEnd := -1
	activeNode := 0
	activeEdge := -1
	activeLen := 0
	remainder := 0

	for pos := 0; pos < n; pos++ {
		leafEnd = pos
		remainder++
		lastNewNode := -1

		for remainder > 0 {
			if activeLen == 0 {
				activeEdge = pos
			}
			ch := raw[activeEdge]
			nextID, exists := nodes[activeNode].children[ch]
			if !exists {
				leafID := newNode(pos, &leafEnd)
				nodes[activeNode].children[ch] = leafID
				if lastNewNode != -1 {
					nodes[lastNewNode].suffixLink = activeNode
					lastNewNode = -1
				}
			} else {
				el := edgeLen(nextID)
				if activeLen >= el {
					activeEdge += el
					activeLen -= el
					activeNode = nextID
					continue
				}
				if raw[nodes[nextID].start+activeLen] == raw[pos] {
					if lastNewNode != -1 && activeNode != 0 {
						nodes[lastNewNode].suffixLink = activeNode
						lastNewNode = -1
					}
					activeLen++
					break
				}

				splitEnd := nodes[nextID].start + activeLen - 1
				splitID := newNode(nodes[nextID].start, &splitEnd)
				nodes[activeNode].children[ch] = splitID

				leafID := newNode(pos, &leafEnd)
				nodes[splitID].children[raw[pos]] = leafID
				nodes[nextID].start += activeLen
				nodes[splitID].children[raw[nodes[nextID].start]] = nextID

				if lastNewNode != -1 {
					nodes[lastNewNode].suffixLink = splitID
				}
				lastNewNode = splitID
			}

			remainder--
			if activeNode == 0 && activeLen > 0 {
				activeLen--
				activeEdge = pos - remainder + 1
			} else if activeNode != 0 {
				activeNode = nodes[activeNode].suffixLink
			}
		}
	}

	// Set suffixIdx on leaves via DFS
	var markLeaves func(u, depth int)
	markLeaves = func(u, depth int) {
		if len(nodes[u].children) == 0 {
			nodes[u].suffixIdx = n - depth
			return
		}
		for _, v := range nodes[u].children {
			markLeaves(v, depth+edgeLen(v))
		}
	}
	markLeaves(0, 0)

	return &SuffixTree{
		Text:  text,
		raw:   raw,
		nodes: nodes,
		root:  0,
	}, nil
}

// SearchPattern returns all 0-based start positions of pattern in st.Text in O(|P| + occ) time.
func (st *SuffixTree) SearchPattern(pattern string) []int {
	if st == nil || len(pattern) == 0 {
		return nil
	}
	curr := st.root
	i := 0
	for i < len(pattern) {
		nextID, ok := st.nodes[curr].children[pattern[i]]
		if !ok {
			return nil
		}
		nd := st.nodes[nextID]
		el := *(nd.end) - nd.start + 1
		for j := 0; j < el && i < len(pattern); j++ {
			if st.raw[nd.start+j] != pattern[i] {
				return nil
			}
			i++
		}
		curr = nextID
	}

	var out []int
	var collect func(u int)
	collect = func(u int) {
		nd := st.nodes[u]
		if len(nd.children) == 0 {
			if nd.suffixIdx >= 0 && nd.suffixIdx < len(st.Text) {
				out = append(out, nd.suffixIdx)
			}
			return
		}
		for _, v := range nd.children {
			collect(v)
		}
	}
	collect(curr)
	sort.Ints(out)
	return out
}

// CountDistinctSubstrings returns the exact number of distinct non-empty substrings in st.Text.
func (st *SuffixTree) CountDistinctSubstrings() int {
	if st == nil {
		return 0
	}
	total := 0
	textLen := len(st.Text)
	for id := 1; id < len(st.nodes); id++ {
		nd := st.nodes[id]
		endIdx := *(nd.end)
		// Exclude the trailing sentinel byte at index textLen
		if endIdx >= textLen {
			endIdx = textLen - 1
		}
		if endIdx >= nd.start {
			total += endIdx - nd.start + 1
		}
	}
	return total
}

// LongestRepeatedSubstring returns the longest substring that appears at least twice in st.Text.
func (st *SuffixTree) LongestRepeatedSubstring() string {
	if st == nil {
		return ""
	}
	bestLen := 0
	bestEnd := 0

	var dfs func(u, depth int)
	dfs = func(u, depth int) {
		nd := st.nodes[u]
		if len(nd.children) == 0 {
			return
		}
		if u != st.root && depth > bestLen {
			bestLen = depth
			bestEnd = *(nd.end) + 1
		}
		for _, v := range nd.children {
			vLen := *(st.nodes[v].end) - st.nodes[v].start + 1
			dfs(v, depth+vLen)
		}
	}
	dfs(st.root, 0)
	if bestLen == 0 {
		return ""
	}
	return st.raw[bestEnd-bestLen : bestEnd]
}

// GeneralizedLongestCommonSubstring computes the longest substring shared by all documents in docs.
func GeneralizedLongestCommonSubstring(docs []string) (string, error) {
	if len(docs) == 0 {
		return "", ErrEmptyInput
	}
	if len(docs) == 1 {
		return docs[0], nil
	}
	shortest := docs[0]
	if len(shortest) == 0 {
		return "", nil
	}

	// Build Ukkonen suffix trees for docs[1..] and match prefixes of suffixes of shortest
	trees := make([]*SuffixTree, len(docs)-1)
	for i := 1; i < len(docs); i++ {
		if len(docs[i]) == 0 {
			return "", nil
		}
		st, err := BuildUkkonenSuffixTree(docs[i])
		if err != nil {
			return "", err
		}
		trees[i-1] = st
	}

	longestMatchInTree := func(st *SuffixTree, s string) int {
		curr := st.root
		matched := 0
		for matched < len(s) {
			nextID, ok := st.nodes[curr].children[s[matched]]
			if !ok {
				break
			}
			nd := st.nodes[nextID]
			el := *(nd.end) - nd.start + 1
			step := 0
			for step < el && matched < len(s) {
				if st.raw[nd.start+step] != s[matched] {
					return matched
				}
				step++
				matched++
			}
			curr = nextID
		}
		return matched
	}

	best := ""
	for start := 0; start < len(shortest); start++ {
		if len(shortest)-start <= len(best) {
			break
		}
		minCommon := len(shortest) - start
		sub := shortest[start:]
		for _, st := range trees {
			m := longestMatchInTree(st, sub)
			if m < minCommon {
				minCommon = m
			}
		}
		if minCommon > len(best) {
			best = shortest[start : start+minCommon]
		}
	}
	return best, nil
}

// BuildEertree constructs the Rubinchik-Shur Palindromic Tree (Eertree) for text in O(N) time.
func BuildEertree(text string) (*EertreeResult, error) {
	if len(text) == 0 {
		return nil, ErrEmptyInput
	}
	type palNode struct {
		length   int
		link     int
		next     map[byte]int
		occ      int
		firstEnd int
	}
	// Node 0: imaginary root of length -1; Node 1: empty root of length 0
	nodes := []palNode{
		{length: -1, link: 0, next: make(map[byte]int)},
		{length: 0, link: 0, next: make(map[byte]int)},
	}
	suff := 1

	getLink := func(v, pos int, ch byte) int {
		for {
			l := nodes[v].length
			if pos-1-l >= 0 && text[pos-1-l] == ch {
				return v
			}
			v = nodes[v].link
		}
	}

	for pos := 0; pos < len(text); pos++ {
		ch := text[pos]
		cur := getLink(suff, pos, ch)
		if existing, ok := nodes[cur].next[ch]; ok {
			suff = existing
			nodes[suff].occ++
			continue
		}
		newID := len(nodes)
		palLen := nodes[cur].length + 2
		linkID := 1
		if palLen > 1 {
			linkParent := getLink(nodes[cur].link, pos, ch)
			linkID = nodes[linkParent].next[ch]
		}
		nodes[cur].next[ch] = newID
		nodes = append(nodes, palNode{
			length:   palLen,
			link:     linkID,
			next:     make(map[byte]int),
			occ:      1,
			firstEnd: pos,
		})
		suff = newID
	}

	// Accumulate occurrences bottom-up along suffix links
	totalOcc := 0
	longest := ""
	freqs := make(map[string]int, len(nodes)-2)
	for i := len(nodes) - 1; i >= 2; i-- {
		nd := nodes[i]
		nodes[nd.link].occ += nd.occ
		totalOcc += nd.occ
		palStr := text[nd.firstEnd-nd.length+1 : nd.firstEnd+1]
		freqs[palStr] = nd.occ
		if len(palStr) > len(longest) {
			longest = palStr
		}
	}

	return &EertreeResult{
		DistinctPalindromes:   len(nodes) - 2,
		TotalPalindromeOccs:   totalOcc,
		LongestPalindrome:     longest,
		PalindromeFrequencies: freqs,
	}, nil
}
