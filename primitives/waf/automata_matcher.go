package waf

import (
	"strings"
	"sync"
)

// ThreatSignatureMatch represents a threat signature matched by the WAF Aho-Corasick automaton.
type ThreatSignatureMatch struct {
	Signature   string         `json:"signature"`
	Category    AttackCategory `json:"category"`
	StartOffset int            `json:"start_offset"`
	EndOffset   int            `json:"end_offset"`
}

type wafACNode struct {
	next   map[byte]int
	fail   int
	output []int
}

type wafThreatSig struct {
	pattern  string
	category AttackCategory
}

// AhoCorasickThreatScanner performs single-pass multi-pattern L7 payload inspection inside primitives/waf.
type AhoCorasickThreatScanner struct {
	mu    sync.RWMutex
	sigs  []wafThreatSig
	nodes []wafACNode
}

// NewAhoCorasickThreatScanner builds an Aho-Corasick failure automaton preloaded with L7 attack signatures.
func NewAhoCorasickThreatScanner(custom map[string]AttackCategory) *AhoCorasickThreatScanner {
	defaults := []wafThreatSig{
		{pattern: "union select", category: CategorySQLi},
		{pattern: "or 1=1", category: CategorySQLi},
		{pattern: "<script", category: CategoryXSS},
		{pattern: "javascript:", category: CategoryXSS},
		{pattern: "../", category: CategoryPathTraversal},
		{pattern: "169.254.169.254", category: CategorySSRF},
		{pattern: "/bin/sh", category: CategoryCmdInjection},
	}
	for pat, cat := range custom {
		defaults = append(defaults, wafThreatSig{
			pattern:  strings.ToLower(pat),
			category: cat,
		})
	}
	s := &AhoCorasickThreatScanner{
		sigs: defaults,
		nodes: []wafACNode{
			{next: make(map[byte]int)},
		},
	}
	s.compile()
	return s
}

func (s *AhoCorasickThreatScanner) compile() {
	for idx, sig := range s.sigs {
		if len(sig.pattern) == 0 {
			continue
		}
		curr := 0
		for i := 0; i < len(sig.pattern); i++ {
			ch := sig.pattern[i]
			nxt, ok := s.nodes[curr].next[ch]
			if !ok {
				nxt = len(s.nodes)
				s.nodes = append(s.nodes, wafACNode{next: make(map[byte]int)})
				s.nodes[curr].next[ch] = nxt
			}
			curr = nxt
		}
		s.nodes[curr].output = append(s.nodes[curr].output, idx)
	}

	queue := make([]int, 0, len(s.nodes))
	for _, nxt := range s.nodes[0].next {
		s.nodes[nxt].fail = 0
		queue = append(queue, nxt)
	}
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for ch, v := range s.nodes[u].next {
			queue = append(queue, v)
			f := s.nodes[u].fail
			for f > 0 {
				if _, ok := s.nodes[f].next[ch]; ok {
					break
				}
				f = s.nodes[f].fail
			}
			if target, ok := s.nodes[f].next[ch]; ok && target != v {
				s.nodes[v].fail = target
			}
			fn := s.nodes[v].fail
			if len(s.nodes[fn].output) > 0 {
				s.nodes[v].output = append(s.nodes[v].output, s.nodes[fn].output...)
			}
		}
	}
}

// ScanPayload inspects an arbitrary payload in a single O(N) pass and returns all matched threat signatures.
func (s *AhoCorasickThreatScanner) ScanPayload(payload string) []ThreatSignatureMatch {
	s.mu.RLock()
	defer s.mu.RUnlock()

	lower := strings.ToLower(payload)
	var matches []ThreatSignatureMatch
	curr := 0
	for i := 0; i < len(lower); i++ {
		ch := lower[i]
		for curr > 0 {
			if _, ok := s.nodes[curr].next[ch]; ok {
				break
			}
			curr = s.nodes[curr].fail
		}
		if nxt, ok := s.nodes[curr].next[ch]; ok {
			curr = nxt
		}
		for _, idx := range s.nodes[curr].output {
			sig := s.sigs[idx]
			matches = append(matches, ThreatSignatureMatch{
				Signature:   sig.pattern,
				Category:    sig.category,
				StartOffset: i - len(sig.pattern) + 1,
				EndOffset:   i + 1,
			})
		}
	}
	return matches
}
