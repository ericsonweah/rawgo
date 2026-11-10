// Package aho implements a zero-dependency Aho-Corasick multi-pattern string matching
// automaton with BFS failure links, dictionary suffix links, O(N + Z) overlapping match
// enumeration, and longest-leftmost non-overlapping redaction.
package aho

import (
	"errors"
	"strings"
)

// Match represents a single occurrence of a dictionary pattern in the input text.
type Match struct {
	PatternIndex int    `json:"patternIndex"`
	Pattern      string `json:"pattern"`
	Start        int    `json:"start"` // inclusive byte offset
	End          int    `json:"end"`   // exclusive byte offset
}

// ScanRequest parameterizes a multi-pattern Aho-Corasick scan and optional redaction.
type ScanRequest struct {
	Patterns          []string `json:"patterns"`
	Text              string   `json:"text"`
	RedactReplacement string   `json:"redactReplacement,omitempty"`
}

// ScanSummary reports all overlapping matches, per-pattern counts, automaton stats, and redacted text.
type ScanSummary struct {
	NumPatterns      int            `json:"numPatterns"`
	AutomatonStates  int            `json:"automatonStates"`
	MaxTrieDepth     int            `json:"maxTrieDepth"`
	TotalMatches     int            `json:"totalMatches"`
	Matches          []Match        `json:"matches"`
	PatternCounts    map[string]int `json:"patternCounts"`
	RedactedText     string         `json:"redactedText"`
	RedactedSegments int            `json:"redactedSegments"`
}

type acNode struct {
	next   [256]int
	fail   int
	dict   int   // nearest ancestor on failure chain that has output patterns
	output []int // pattern indices ending exactly at this state
	depth  int
}

// Automaton is a compiled 256-ary Aho-Corasick multi-pattern state machine.
type Automaton struct {
	patterns []string
	nodes    []acNode
	maxDepth int
}

// Build constructs an Aho-Corasick automaton with BFS failure and dictionary suffix links.
func Build(patterns []string) (*Automaton, error) {
	if len(patterns) == 0 {
		return nil, errors.New("aho: patterns must be non-empty")
	}
	newNode := func(depth int) acNode {
		var n acNode
		for i := 0; i < 256; i++ {
			n.next[i] = -1
		}
		n.dict = -1
		n.depth = depth
		return n
	}

	nodes := []acNode{newNode(0)}
	cleanPatterns := make([]string, len(patterns))
	maxDepth := 0

	for idx, pat := range patterns {
		if pat == "" {
			return nil, errors.New("aho: empty pattern is not allowed")
		}
		cleanPatterns[idx] = pat
		u := 0
		for i := 0; i < len(pat); i++ {
			b := pat[i]
			v := nodes[u].next[b]
			if v == -1 {
				v = len(nodes)
				nodes = append(nodes, newNode(nodes[u].depth+1))
				nodes[u].next[b] = v
				if nodes[v].depth > maxDepth {
					maxDepth = nodes[v].depth
				}
			}
			u = v
		}
		nodes[u].output = append(nodes[u].output, idx)
	}

	// Complete root transitions and seed BFS queue
	var queue []int
	for c := 0; c < 256; c++ {
		v := nodes[0].next[c]
		if v != -1 {
			nodes[v].fail = 0
			nodes[v].dict = -1
			queue = append(queue, v)
		} else {
			nodes[0].next[c] = 0
		}
	}

	// BFS to wire failure transitions, complete DFA table, and compute dictionary suffix links
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for c := 0; c < 256; c++ {
			v := nodes[u].next[c]
			if v != -1 {
				f := nodes[u].fail
				nodes[v].fail = nodes[f].next[c]
				fl := nodes[v].fail
				if len(nodes[fl].output) > 0 {
					nodes[v].dict = fl
				} else {
					nodes[v].dict = nodes[fl].dict
				}
				queue = append(queue, v)
			} else {
				nodes[u].next[c] = nodes[nodes[u].fail].next[c]
			}
		}
	}

	return &Automaton{
		patterns: cleanPatterns,
		nodes:    nodes,
		maxDepth: maxDepth,
	}, nil
}

// Scan runs the compiled Aho-Corasick automaton over text in O(N + Z) time.
func (a *Automaton) Scan(text, redactReplacement string) ScanSummary {
	if redactReplacement == "" {
		redactReplacement = "[REDACTED]"
	}
	counts := make(map[string]int, len(a.patterns))
	for _, p := range a.patterns {
		counts[p] = 0
	}

	var matches []Match
	u := 0
	for i := 0; i < len(text); i++ {
		u = a.nodes[u].next[text[i]]
		for cur := u; cur != 0 && cur != -1; {
			for _, patIdx := range a.nodes[cur].output {
				pat := a.patterns[patIdx]
				matches = append(matches, Match{
					PatternIndex: patIdx,
					Pattern:      pat,
					Start:        i + 1 - len(pat),
					End:          i + 1,
				})
				counts[pat]++
			}
			cur = a.nodes[cur].dict
		}
	}

	// Longest-leftmost non-overlapping redaction
	// For each start position, track the maximum end position among all matches starting at or covering it.
	maxEndAtStart := make([]int, len(text))
	for i := range maxEndAtStart {
		maxEndAtStart[i] = -1
	}
	for _, m := range matches {
		if m.End > maxEndAtStart[m.Start] {
			maxEndAtStart[m.Start] = m.End
		}
	}

	var b strings.Builder
	redactedSegs := 0
	pos := 0
	for pos < len(text) {
		if maxEndAtStart[pos] > pos {
			b.WriteString(redactReplacement)
			redactedSegs++
			pos = maxEndAtStart[pos]
		} else {
			b.WriteByte(text[pos])
			pos++
		}
	}

	return ScanSummary{
		NumPatterns:      len(a.patterns),
		AutomatonStates:  len(a.nodes),
		MaxTrieDepth:     a.maxDepth,
		TotalMatches:     len(matches),
		Matches:          matches,
		PatternCounts:    counts,
		RedactedText:     b.String(),
		RedactedSegments: redactedSegs,
	}
}

// ScanMultiPattern builds an Aho-Corasick automaton and scans req.Text in a single call.
func ScanMultiPattern(req ScanRequest) (ScanSummary, error) {
	ac, err := Build(req.Patterns)
	if err != nil {
		return ScanSummary{}, err
	}
	return ac.Scan(req.Text, req.RedactReplacement), nil
}
