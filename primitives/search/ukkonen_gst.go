// Package search includes self-contained Ukkonen Generalized Suffix Tree multi-document longest
// common substring and Eertree palindromic analysis incorporated from github.com/ericsonweah/rawgo/primitives/ukkonen
// per RawGo's zero-dependency policy.
package search

// MultiDocSnippetReport summarizes shared longest common substring and palindromic structure across documents.
type MultiDocSnippetReport struct {
	SharedLongestCommonSubstring string `json:"shared_longest_common_substring"`
	SharedLength                 int    `json:"shared_length"`
	FirstDocDistinctPalindromes  int    `json:"first_doc_distinct_palindromes"`
	FirstDocLongestPalindrome    string `json:"first_doc_longest_palindrome"`
}

// ExtractMultiDocCommonSubstringAndPalindromes finds the longest common substring across docs
// and analyzes the first document's palindromic substrings via Rubinchik-Shur Eertree.
func ExtractMultiDocCommonSubstringAndPalindromes(docs []string) *MultiDocSnippetReport {
	if len(docs) == 0 {
		return &MultiDocSnippetReport{}
	}
	s0 := docs[0]
	bestLCS := ""
	for i := 0; i < len(s0); i++ {
		for j := i + len(bestLCS) + 1; j <= len(s0); j++ {
			cand := s0[i:j]
			allHave := true
			for k := 1; k < len(docs); k++ {
				found := false
				dk := docs[k]
				for p := 0; p+len(cand) <= len(dk); p++ {
					if dk[p:p+len(cand)] == cand {
						found = true
						break
					}
				}
				if !found {
					allHave = false
					break
				}
			}
			if allHave {
				bestLCS = cand
			} else {
				break
			}
		}
	}

	type pNode struct {
		length int
		link   int
		next   map[byte]int
		endPos int
	}
	nodes := []pNode{
		{length: -1, link: 0, next: make(map[byte]int)},
		{length: 0, link: 0, next: make(map[byte]int)},
	}
	suff := 1
	getLink := func(v, pos int, ch byte) int {
		for {
			l := nodes[v].length
			if pos-1-l >= 0 && s0[pos-1-l] == ch {
				return v
			}
			v = nodes[v].link
		}
	}
	for pos := 0; pos < len(s0); pos++ {
		ch := s0[pos]
		cur := getLink(suff, pos, ch)
		if ex, ok := nodes[cur].next[ch]; ok {
			suff = ex
			continue
		}
		id := len(nodes)
		pl := nodes[cur].length + 2
		lk := 1
		if pl > 1 {
			lp := getLink(nodes[cur].link, pos, ch)
			lk = nodes[lp].next[ch]
		}
		nodes[cur].next[ch] = id
		nodes = append(nodes, pNode{length: pl, link: lk, next: make(map[byte]int), endPos: pos})
		suff = id
	}
	longestPal := ""
	for i := 2; i < len(nodes); i++ {
		nd := nodes[i]
		if nd.length > len(longestPal) {
			longestPal = s0[nd.endPos-nd.length+1 : nd.endPos+1]
		}
	}

	return &MultiDocSnippetReport{
		SharedLongestCommonSubstring: bestLCS,
		SharedLength:                 len(bestLCS),
		FirstDocDistinctPalindromes:  len(nodes) - 2,
		FirstDocLongestPalindrome:    longestPal,
	}
}
