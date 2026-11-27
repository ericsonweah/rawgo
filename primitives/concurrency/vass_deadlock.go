// Origin: primitives/vass (RawGo native first-party copy for standalone independence)
package concurrency

// VASSVerificationResult summarizes Karp-Miller coverability and deadlock verification of a concurrency protocol.
type VASSVerificationResult struct {
	VisitedMarkings int     `json:"visited_markings"`
	Bounded         bool    `json:"bounded"`
	DeadlockFree    bool    `json:"deadlock_free"`
	MaxActiveLocks  int     `json:"max_active_locks"`
	DeadlockState   []int   `json:"deadlock_state,omitempty"`
}

// VerifySemaphoreProtocolVASS explores the Karp-Miller coverability graph of a multi-resource semaphore protocol
// defined by Pre[t][p], Post[t][p], and Initial[p] to detect deadlocks and verify mutual-exclusion bounds.
func VerifySemaphoreProtocolVASS(pre, post [][]int, initial []int, criticalPlace int) VASSVerificationResult {
	const omega = -1
	type kmNode struct {
		m      []int
		parent int
	}
	nodes := []kmNode{{m: append([]int(nil), initial...), parent: -1}}
	queue := []int{0}
	bounded := true
	maxCrit := initial[criticalPlace]
	var deadlock []int

	eq := func(a, b []int) bool {
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	dominates := func(anc, cur []int) bool {
		strict := false
		for p := range anc {
			if anc[p] == omega {
				if cur[p] != omega {
					return false
				}
				continue
			}
			if cur[p] == omega {
				strict = true
				continue
			}
			if anc[p] > cur[p] {
				return false
			}
			if cur[p] > anc[p] {
				strict = true
			}
		}
		return strict
	}

	for len(queue) > 0 && len(nodes) < 1000 {
		u := queue[0]
		queue = queue[1:]
		m := nodes[u].m
		if m[criticalPlace] == omega {
			maxCrit = omega
		} else if maxCrit != omega && m[criticalPlace] > maxCrit {
			maxCrit = m[criticalPlace]
		}
		seenAnc := false
		for anc := nodes[u].parent; anc >= 0; anc = nodes[anc].parent {
			if eq(nodes[anc].m, m) {
				seenAnc = true
				break
			}
		}
		if seenAnc {
			continue
		}

		enabled := 0
		for t := range pre {
			canFire := true
			for p := range m {
				if m[p] != omega && m[p] < pre[t][p] {
					canFire = false
					break
				}
			}
			if !canFire {
				continue
			}
			enabled++
			next := make([]int, len(m))
			for p := range m {
				if m[p] == omega {
					next[p] = omega
				} else {
					next[p] = m[p] - pre[t][p] + post[t][p]
				}
			}
			for anc := u; anc >= 0; anc = nodes[anc].parent {
				if dominates(nodes[anc].m, next) {
					for p := range next {
						if next[p] != omega && nodes[anc].m[p] != omega && next[p] > nodes[anc].m[p] {
							next[p] = omega
							bounded = false
						}
					}
				}
			}
			idx := len(nodes)
			nodes = append(nodes, kmNode{m: next, parent: u})
			queue = append(queue, idx)
		}
		if enabled == 0 && deadlock == nil {
			deadlock = append([]int(nil), m...)
		}
	}

	return VASSVerificationResult{
		VisitedMarkings: len(nodes),
		Bounded:         bounded,
		DeadlockFree:    deadlock == nil,
		MaxActiveLocks:  maxCrit,
		DeadlockState:   deadlock,
	}
}
