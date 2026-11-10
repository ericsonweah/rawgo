package security

import "errors"

// AhoSignatureScanReport summarizes multi-signature Aho-Corasick threat scanning across a payload.
type AhoSignatureScanReport struct {
	AutomatonStates int            `json:"automatonStates"`
	TotalHits       int            `json:"totalHits"`
	SignatureHits   map[string]int `json:"signatureHits"`
	Blocked         bool           `json:"blocked"`
}

// ScanPayloadAhoCorasickSignatures compiles a 256-ary Aho-Corasick automaton with BFS failure
// and dictionary suffix links to scan a payload for all signature occurrences in O(N + Z) time.
func ScanPayloadAhoCorasickSignatures(signatures []string, payload string) (AhoSignatureScanReport, error) {
	if len(signatures) == 0 {
		return AhoSignatureScanReport{}, errors.New("security: signatures must be non-empty")
	}
	type node struct {
		next   [256]int
		fail   int
		dict   int
		output []int
	}
	newNode := func() node {
		var n node
		for i := 0; i < 256; i++ {
			n.next[i] = -1
		}
		n.dict = -1
		return n
	}
	nodes := []node{newNode()}
	for idx, sig := range signatures {
		if sig == "" {
			return AhoSignatureScanReport{}, errors.New("security: empty signature")
		}
		u := 0
		for i := 0; i < len(sig); i++ {
			b := sig[i]
			v := nodes[u].next[b]
			if v == -1 {
				v = len(nodes)
				nodes = append(nodes, newNode())
				nodes[u].next[b] = v
			}
			u = v
		}
		nodes[u].output = append(nodes[u].output, idx)
	}

	var q []int
	for c := 0; c < 256; c++ {
		v := nodes[0].next[c]
		if v != -1 {
			nodes[v].fail = 0
			q = append(q, v)
		} else {
			nodes[0].next[c] = 0
		}
	}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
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
				q = append(q, v)
			} else {
				nodes[u].next[c] = nodes[nodes[u].fail].next[c]
			}
		}
	}

	hits := make(map[string]int, len(signatures))
	for _, s := range signatures {
		hits[s] = 0
	}
	total := 0
	u := 0
	for i := 0; i < len(payload); i++ {
		u = nodes[u].next[payload[i]]
		for cur := u; cur != 0 && cur != -1; {
			for _, idx := range nodes[cur].output {
				hits[signatures[idx]]++
				total++
			}
			cur = nodes[cur].dict
		}
	}

	return AhoSignatureScanReport{
		AutomatonStates: len(nodes),
		TotalHits:       total,
		SignatureHits:   hits,
		Blocked:         total > 0,
	}, nil
}
