package automata

// ============================================================================
// 1. Aho-Corasick Multi-Pattern Failure & Dictionary Suffix Automaton
// ============================================================================

// ACMatch represents a single pattern match found by the Aho-Corasick automaton.
type ACMatch struct {
	PatternIndex int    `json:"pattern_index"`
	Pattern      string `json:"pattern"`
	StartOffset  int    `json:"start_offset"`
	EndOffset    int    `json:"end_offset"`
}

type acNode struct {
	next   map[byte]int
	fail   int
	output []int // indices into patterns slice
}

// AhoCorasick is a deterministic multi-pattern string-matching automaton.
type AhoCorasick struct {
	patterns []string
	nodes    []acNode
}

// BuildAhoCorasick compiles a list of patterns into an Aho-Corasick automaton in O(sum |P_i|) time.
func BuildAhoCorasick(patterns []string) *AhoCorasick {
	ac := &AhoCorasick{
		patterns: append([]string(nil), patterns...),
		nodes: []acNode{
			{next: make(map[byte]int)},
		},
	}

	// 1. Build keyword trie
	for idx, pat := range patterns {
		if len(pat) == 0 {
			continue
		}
		curr := 0
		for i := 0; i < len(pat); i++ {
			ch := pat[i]
			nxt, ok := ac.nodes[curr].next[ch]
			if !ok {
				nxt = len(ac.nodes)
				ac.nodes = append(ac.nodes, acNode{next: make(map[byte]int)})
				ac.nodes[curr].next[ch] = nxt
			}
			curr = nxt
		}
		ac.nodes[curr].output = append(ac.nodes[curr].output, idx)
	}

	// 2. BFS construction of failure links and merged output lists
	queue := make([]int, 0, len(ac.nodes))
	for _, nxt := range ac.nodes[0].next {
		ac.nodes[nxt].fail = 0
		queue = append(queue, nxt)
	}

	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]

		for ch, v := range ac.nodes[u].next {
			queue = append(queue, v)
			f := ac.nodes[u].fail
			for f > 0 {
				if _, ok := ac.nodes[f].next[ch]; ok {
					break
				}
				f = ac.nodes[f].fail
			}
			if target, ok := ac.nodes[f].next[ch]; ok && target != v {
				ac.nodes[v].fail = target
			} else {
				ac.nodes[v].fail = 0
			}
			failNode := ac.nodes[v].fail
			if len(ac.nodes[failNode].output) > 0 {
				ac.nodes[v].output = append(ac.nodes[v].output, ac.nodes[failNode].output...)
			}
		}
	}

	return ac
}

// Scan scans text in a single O(|text| + matches) pass and returns all pattern occurrences.
func (ac *AhoCorasick) Scan(text string) []ACMatch {
	var matches []ACMatch
	curr := 0
	for i := 0; i < len(text); i++ {
		ch := text[i]
		for curr > 0 {
			if _, ok := ac.nodes[curr].next[ch]; ok {
				break
			}
			curr = ac.nodes[curr].fail
		}
		if nxt, ok := ac.nodes[curr].next[ch]; ok {
			curr = nxt
		}
		for _, patIdx := range ac.nodes[curr].output {
			pat := ac.patterns[patIdx]
			matches = append(matches, ACMatch{
				PatternIndex: patIdx,
				Pattern:      pat,
				StartOffset:  i - len(pat) + 1,
				EndOffset:    i + 1,
			})
		}
	}
	return matches
}

// StateCount returns the number of states in the Aho-Corasick trie.
func (ac *AhoCorasick) StateCount() int {
	return len(ac.nodes)
}

// ============================================================================
// 2. Blumer O(N) Suffix Automaton (SAM)
// ============================================================================

type samState struct {
	length   int
	link     int
	firstPos int
	next     map[byte]int
}

// SuffixAutomaton is a minimal directed acyclic word graph (DAWG) representing all substrings of a text in O(N) states.
type SuffixAutomaton struct {
	text   string
	states []samState
	last   int
}

// BuildSuffixAutomaton constructs a Blumer Suffix Automaton for text in O(|text|) time and space.
func BuildSuffixAutomaton(text string) *SuffixAutomaton {
	sam := &SuffixAutomaton{
		text: text,
		states: []samState{
			{length: 0, link: -1, firstPos: -1, next: make(map[byte]int)},
		},
		last: 0,
	}
	for i := 0; i < len(text); i++ {
		sam.extend(text[i], i)
	}
	return sam
}

func (sam *SuffixAutomaton) extend(c byte, pos int) {
	cur := len(sam.states)
	sam.states = append(sam.states, samState{
		length:   sam.states[sam.last].length + 1,
		link:     0,
		firstPos: pos,
		next:     make(map[byte]int),
	})
	p := sam.last
	for p != -1 {
		if _, ok := sam.states[p].next[c]; ok {
			break
		}
		sam.states[p].next[c] = cur
		p = sam.states[p].link
	}
	if p == -1 {
		sam.states[cur].link = 0
	} else {
		q := sam.states[p].next[c]
		if sam.states[p].length+1 == sam.states[q].length {
			sam.states[cur].link = q
		} else {
			clone := len(sam.states)
			clonedNext := make(map[byte]int, len(sam.states[q].next))
			for k, v := range sam.states[q].next {
				clonedNext[k] = v
			}
			sam.states = append(sam.states, samState{
				length:   sam.states[p].length + 1,
				link:     sam.states[q].link,
				firstPos: sam.states[q].firstPos,
				next:     clonedNext,
			})
			for p != -1 && sam.states[p].next[c] == q {
				sam.states[p].next[c] = clone
				p = sam.states[p].link
			}
			sam.states[q].link = clone
			sam.states[cur].link = clone
		}
	}
	sam.last = cur
}

// StateCount returns the number of equivalence-class states in the Suffix Automaton (at most 2*N - 1).
func (sam *SuffixAutomaton) StateCount() int {
	return len(sam.states)
}

// Contains checks in O(|pattern|) time whether pattern is a substring of the indexed text.
func (sam *SuffixAutomaton) Contains(pattern string) (bool, int) {
	curr := 0
	for i := 0; i < len(pattern); i++ {
		nxt, ok := sam.states[curr].next[pattern[i]]
		if !ok {
			return false, -1
		}
		curr = nxt
	}
	if len(pattern) == 0 {
		return true, 0
	}
	return true, sam.states[curr].firstPos - len(pattern) + 1
}

// CountDistinctSubstrings returns the exact number of distinct non-empty substrings in O(|states|) time.
// By Suffix Automaton theory, each state u > 0 contributes exactly len(u) - len(link(u)) distinct substrings.
func (sam *SuffixAutomaton) CountDistinctSubstrings() int64 {
	var total int64
	for i := 1; i < len(sam.states); i++ {
		link := sam.states[i].link
		total += int64(sam.states[i].length - sam.states[link].length)
	}
	return total
}

// LongestCommonSubstring computes the longest common substring between the SAM's text and other in O(|other|) time.
func (sam *SuffixAutomaton) LongestCommonSubstring(other string) (string, int) {
	v := 0
	l := 0
	bestLen := 0
	bestEndPos := 0

	for i := 0; i < len(other); i++ {
		ch := other[i]
		for v > 0 {
			if _, ok := sam.states[v].next[ch]; ok {
				break
			}
			v = sam.states[v].link
			l = sam.states[v].length
		}
		if nxt, ok := sam.states[v].next[ch]; ok {
			v = nxt
			l++
		}
		if l > bestLen {
			bestLen = l
			bestEndPos = i
		}
	}
	if bestLen == 0 {
		return "", 0
	}
	start := bestEndPos - bestLen + 1
	return other[start : bestEndPos+1], bestLen
}
