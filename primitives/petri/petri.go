// Package petri provides a zero-dependency Place/Transition Petri-Net execution
// and formal verification engine with weighted input/output/inhibitor arcs,
// state-space reachability exploration, deadlock detection, k-boundedness proofs,
// quasi-liveness analysis, and safety invariant model checking with counterexample traces.
package petri

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	// ErrUnknownPlace is returned when referencing a place ID that has not been added to the Net.
	ErrUnknownPlace = errors.New("petri: unknown place ID")
	// ErrUnknownTransition is returned when referencing a transition ID that has not been added to the Net.
	ErrUnknownTransition = errors.New("petri: unknown transition ID")
	// ErrTransitionNotEnabled is returned when firing a transition whose input/inhibitor/capacity guards are not met.
	ErrTransitionNotEnabled = errors.New("petri: transition is not enabled at the given marking")
)

// Marking represents the token distribution across places in a Petri-Net.
type Marking map[string]int

// Clone returns a deep copy of the Marking.
func (m Marking) Clone() Marking {
	cp := make(Marking, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return cp
}

// CanonicalKey returns a deterministic string representation of the Marking for state-space hashing.
func (m Marking) CanonicalKey(placeOrder []string) string {
	var b strings.Builder
	for i, p := range placeOrder {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=%d", p, m[p])
	}
	return b.String()
}

// Place represents a token holder in a Petri-Net.
type Place struct {
	ID            string `json:"id"`
	InitialTokens int    `json:"initial_tokens"`
	Capacity      int    `json:"capacity"` // 0 means unbounded
	Terminal      bool   `json:"terminal"` // true if tokens in this place represent valid workflow completion
}

// Transition represents an atomic event in a Petri-Net with weighted input, output, and inhibitor arcs.
type Transition struct {
	ID         string         `json:"id"`
	Inputs     map[string]int `json:"inputs"`     // placeID -> required token weight
	Outputs    map[string]int `json:"outputs"`    // placeID -> produced token weight
	Inhibitors map[string]int `json:"inhibitors"` // placeID -> inhibitor threshold (inhibited when marking[p] >= threshold)
}

// InvariantSpec defines a linear token conservation or mutual-exclusion safety invariant:
// sum_{p in Places} marking[p] <= MaxTokens.
type InvariantSpec struct {
	Name      string   `json:"name"`
	Places    []string `json:"places"`
	MaxTokens int      `json:"max_tokens"`
}

// InvariantResult reports whether an InvariantSpec held across all reachable markings,
// along with a shortest firing sequence counterexample if violated.
type InvariantResult struct {
	Name             string   `json:"name"`
	Holds            bool     `json:"holds"`
	ViolatingMarking Marking  `json:"violating_marking,omitempty"`
	Counterexample   []string `json:"counterexample,omitempty"`
}

// VerificationReport summarizes exhaustive state-space verification of a Petri-Net.
type VerificationReport struct {
	NetName            string                     `json:"net_name"`
	ReachableStates    int                        `json:"reachable_states"`
	EdgesExplored      int                        `json:"edges_explored"`
	StateLimitReached  bool                       `json:"state_limit_reached"`
	DeadlockFree       bool                       `json:"deadlock_free"`
	DeadlockMarkings   []Marking                  `json:"deadlock_markings,omitempty"`
	DeadlockTrace      []string                   `json:"deadlock_trace,omitempty"`
	TerminalMarkings   int                        `json:"terminal_markings"`
	MaxTokensByPlace   map[string]int             `json:"max_tokens_by_place"`
	KBound             int                        `json:"k_bound"`
	QuasiLive          bool                       `json:"quasi_live"`
	DeadTransitions    []string                   `json:"dead_transitions,omitempty"`
	InvariantsVerified bool                       `json:"invariants_verified"`
	InvariantResults   map[string]InvariantResult `json:"invariant_results,omitempty"`
}

// Net represents a Place/Transition Petri-Net.
type Net struct {
	Name            string                 `json:"name"`
	Places          map[string]*Place      `json:"places"`
	Transitions     map[string]*Transition `json:"transitions"`
	placeOrder      []string
	transitionOrder []string
}

// NewNet creates an empty Petri-Net with the given name.
func NewNet(name string) *Net {
	return &Net{
		Name:        name,
		Places:      make(map[string]*Place),
		Transitions: make(map[string]*Transition),
	}
}

// AddPlace registers a place with initial token count and optional capacity bound (0 = unbounded).
func (n *Net) AddPlace(id string, initialTokens, capacity int, terminal bool) *Place {
	if initialTokens < 0 {
		initialTokens = 0
	}
	p := &Place{
		ID:            id,
		InitialTokens: initialTokens,
		Capacity:      capacity,
		Terminal:      terminal,
	}
	if _, exists := n.Places[id]; !exists {
		n.placeOrder = append(n.placeOrder, id)
		sort.Strings(n.placeOrder)
	}
	n.Places[id] = p
	return p
}

// AddTransition registers a transition with weighted input, output, and optional inhibitor arcs.
func (n *Net) AddTransition(id string, inputs, outputs, inhibitors map[string]int) *Transition {
	inCopy := make(map[string]int, len(inputs))
	for k, v := range inputs {
		if v > 0 {
			inCopy[k] = v
		}
	}
	outCopy := make(map[string]int, len(outputs))
	for k, v := range outputs {
		if v > 0 {
			outCopy[k] = v
		}
	}
	inhCopy := make(map[string]int, len(inhibitors))
	for k, v := range inhibitors {
		if v > 0 {
			inhCopy[k] = v
		}
	}
	tr := &Transition{
		ID:         id,
		Inputs:     inCopy,
		Outputs:    outCopy,
		Inhibitors: inhCopy,
	}
	if _, exists := n.Transitions[id]; !exists {
		n.transitionOrder = append(n.transitionOrder, id)
		sort.Strings(n.transitionOrder)
	}
	n.Transitions[id] = tr
	return tr
}

// InitialMarking returns the initial token distribution across all places.
func (n *Net) InitialMarking() Marking {
	m := make(Marking, len(n.Places))
	for id, p := range n.Places {
		m[id] = p.InitialTokens
	}
	return m
}

// IsEnabled returns true if transition tID can fire at marking m.
func (n *Net) IsEnabled(m Marking, tID string) bool {
	tr, ok := n.Transitions[tID]
	if !ok {
		return false
	}
	for pID, weight := range tr.Inputs {
		if m[pID] < weight {
			return false
		}
	}
	for pID, thresh := range tr.Inhibitors {
		if m[pID] >= thresh {
			return false
		}
	}
	for pID, outWeight := range tr.Outputs {
		pl, exists := n.Places[pID]
		if !exists {
			return false
		}
		if pl.Capacity > 0 {
			nextTokens := m[pID] - tr.Inputs[pID] + outWeight
			if nextTokens > pl.Capacity {
				return false
			}
		}
	}
	return true
}

// EnabledTransitions returns all transition IDs in deterministic sorted order that are enabled at marking m.
func (n *Net) EnabledTransitions(m Marking) []string {
	enabled := make([]string, 0, len(n.transitionOrder))
	for _, tID := range n.transitionOrder {
		if n.IsEnabled(m, tID) {
			enabled = append(enabled, tID)
		}
	}
	return enabled
}

// Fire executes transition tID from marking m and returns the successor Marking.
func (n *Net) Fire(m Marking, tID string) (Marking, error) {
	tr, ok := n.Transitions[tID]
	if !ok {
		return nil, ErrUnknownTransition
	}
	if !n.IsEnabled(m, tID) {
		return nil, fmt.Errorf("%w: %s", ErrTransitionNotEnabled, tID)
	}
	next := m.Clone()
	for pID, w := range tr.Inputs {
		next[pID] -= w
	}
	for pID, w := range tr.Outputs {
		next[pID] += w
	}
	return next, nil
}

func (n *Net) isValidTerminalMarking(m Marking) bool {
	hasTerminalPlace := false
	hasTerminalToken := false
	for pID, pl := range n.Places {
		if pl.Terminal {
			hasTerminalPlace = true
			if m[pID] > 0 {
				hasTerminalToken = true
			}
		}
	}
	if !hasTerminalPlace {
		return false
	}
	// If any non-terminal place still holds tokens while no transitions are enabled,
	// only consider it a clean terminal marking when all non-terminal places are empty
	// or a terminal token has been reached without stranded active work.
	for pID, pl := range n.Places {
		if !pl.Terminal && m[pID] > 0 {
			return false
		}
	}
	return hasTerminalToken
}

type bfsNode struct {
	marking Marking
	trace   []string
}

// Explore performs an exhaustive Breadth-First Search (BFS) over the reachable state space
// (up to maxStates) and verifies deadlock freedom, k-boundedness, transition quasi-liveness,
// and all supplied safety InvariantSpecs.
func (n *Net) Explore(maxStates int, invariants ...InvariantSpec) *VerificationReport {
	if maxStates <= 0 {
		maxStates = 5000
	}
	initM := n.InitialMarking()
	initKey := initM.CanonicalKey(n.placeOrder)

	visited := map[string]bool{initKey: true}
	queue := []bfsNode{{marking: initM, trace: nil}}

	maxTokens := make(map[string]int, len(n.Places))
	for _, pID := range n.placeOrder {
		maxTokens[pID] = initM[pID]
	}
	firedCount := make(map[string]int, len(n.Transitions))

	invResults := make(map[string]InvariantResult, len(invariants))
	for _, inv := range invariants {
		invResults[inv.Name] = InvariantResult{
			Name:  inv.Name,
			Holds: true,
		}
	}

	var deadlocks []Marking
	var firstDeadlockTrace []string
	terminalCount := 0
	edges := 0
	limitReached := false

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]

		// Update k-boundedness stats
		for _, pID := range n.placeOrder {
			if curr.marking[pID] > maxTokens[pID] {
				maxTokens[pID] = curr.marking[pID]
			}
		}

		// Check safety invariants on curr.marking
		for _, inv := range invariants {
			res := invResults[inv.Name]
			if !res.Holds {
				continue
			}
			sum := 0
			for _, pID := range inv.Places {
				sum += curr.marking[pID]
			}
			if sum > inv.MaxTokens {
				traceCopy := make([]string, len(curr.trace))
				copy(traceCopy, curr.trace)
				invResults[inv.Name] = InvariantResult{
					Name:             inv.Name,
					Holds:            false,
					ViolatingMarking: curr.marking.Clone(),
					Counterexample:   traceCopy,
				}
			}
		}

		enabled := n.EnabledTransitions(curr.marking)
		if len(enabled) == 0 {
			if n.isValidTerminalMarking(curr.marking) {
				terminalCount++
			} else {
				deadlocks = append(deadlocks, curr.marking.Clone())
				if firstDeadlockTrace == nil {
					firstDeadlockTrace = make([]string, len(curr.trace))
					copy(firstDeadlockTrace, curr.trace)
				}
			}
			continue
		}

		for _, tID := range enabled {
			firedCount[tID]++
			edges++
			nextM, err := n.Fire(curr.marking, tID)
			if err != nil {
				continue
			}
			nextKey := nextM.CanonicalKey(n.placeOrder)
			if !visited[nextKey] {
				if len(visited) >= maxStates {
					limitReached = true
					continue
				}
				visited[nextKey] = true
				nextTrace := make([]string, len(curr.trace)+1)
				copy(nextTrace, curr.trace)
				nextTrace[len(curr.trace)] = tID
				queue = append(queue, bfsNode{marking: nextM, trace: nextTrace})
			}
		}
	}

	kBound := 0
	for _, mTok := range maxTokens {
		if mTok > kBound {
			kBound = mTok
		}
	}

	var deadTransitions []string
	for _, tID := range n.transitionOrder {
		if firedCount[tID] == 0 {
			deadTransitions = append(deadTransitions, tID)
		}
	}

	allInvariantsHold := true
	for _, res := range invResults {
		if !res.Holds {
			allInvariantsHold = false
			break
		}
	}

	return &VerificationReport{
		NetName:            n.Name,
		ReachableStates:    len(visited),
		EdgesExplored:      edges,
		StateLimitReached:  limitReached,
		DeadlockFree:       len(deadlocks) == 0,
		DeadlockMarkings:   deadlocks,
		DeadlockTrace:      firstDeadlockTrace,
		TerminalMarkings:   terminalCount,
		MaxTokensByPlace:   maxTokens,
		KBound:             kBound,
		QuasiLive:          len(deadTransitions) == 0,
		DeadTransitions:    deadTransitions,
		InvariantsVerified: allInvariantsHold,
		InvariantResults:   invResults,
	}
}
