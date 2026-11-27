package workflow

import (
	"fmt"
	"sort"
	"strings"
)

// WorkflowPetriPlace represents a place in a workflow Petri-Net model.
type WorkflowPetriPlace struct {
	ID            string `json:"id"`
	InitialTokens int    `json:"initial_tokens"`
	Terminal      bool   `json:"terminal"`
}

// WorkflowPetriTransition represents a step transition in a workflow Petri-Net model.
type WorkflowPetriTransition struct {
	ID      string         `json:"id"`
	Inputs  map[string]int `json:"inputs"`
	Outputs map[string]int `json:"outputs"`
}

// WorkflowPetriResult summarizes the formal state-space analysis of a workflow Petri-Net.
type WorkflowPetriResult struct {
	WorkflowName     string           `json:"workflow_name"`
	ReachableStates  int              `json:"reachable_states"`
	DeadlockFree     bool             `json:"deadlock_free"`
	DeadlockTrace    []string         `json:"deadlock_trace,omitempty"`
	DeadlockMarkings []map[string]int `json:"deadlock_markings,omitempty"`
	TerminalStates   int              `json:"terminal_states"`
	KBound           int              `json:"k_bound"`
	QuasiLive        bool             `json:"quasi_live"`
}

// WorkflowPetriNet models a workflow DAG/state-machine as a Place/Transition Petri-Net
// to formally prove deadlock freedom and k-boundedness before execution.
type WorkflowPetriNet struct {
	Name        string
	places      map[string]WorkflowPetriPlace
	transitions map[string]WorkflowPetriTransition
	placeOrder  []string
	transOrder  []string
}

// NewWorkflowPetriNet creates a new Petri-Net model for a workflow definition.
func NewWorkflowPetriNet(name string) *WorkflowPetriNet {
	return &WorkflowPetriNet{
		Name:        name,
		places:      make(map[string]WorkflowPetriPlace),
		transitions: make(map[string]WorkflowPetriTransition),
	}
}

// AddPlace registers a place in the workflow Petri-Net.
func (w *WorkflowPetriNet) AddPlace(id string, initialTokens int, terminal bool) {
	if _, exists := w.places[id]; !exists {
		w.placeOrder = append(w.placeOrder, id)
		sort.Strings(w.placeOrder)
	}
	w.places[id] = WorkflowPetriPlace{
		ID:            id,
		InitialTokens: initialTokens,
		Terminal:      terminal,
	}
}

// AddTransition registers a workflow step transition consuming input places and producing output places.
func (w *WorkflowPetriNet) AddTransition(id string, inputs, outputs map[string]int) {
	if _, exists := w.transitions[id]; !exists {
		w.transOrder = append(w.transOrder, id)
		sort.Strings(w.transOrder)
	}
	w.transitions[id] = WorkflowPetriTransition{
		ID:      id,
		Inputs:  inputs,
		Outputs: outputs,
	}
}

func (w *WorkflowPetriNet) canonicalKey(m map[string]int) string {
	var b strings.Builder
	for i, p := range w.placeOrder {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=%d", p, m[p])
	}
	return b.String()
}

func (w *WorkflowPetriNet) isEnabled(m map[string]int, tID string) bool {
	tr := w.transitions[tID]
	for pID, weight := range tr.Inputs {
		if m[pID] < weight {
			return false
		}
	}
	return true
}

func (w *WorkflowPetriNet) isTerminalMarking(m map[string]int) bool {
	hasTerminal := false
	for pID, pl := range w.places {
		if pl.Terminal && m[pID] > 0 {
			hasTerminal = true
		}
		if !pl.Terminal && m[pID] > 0 {
			return false
		}
	}
	return hasTerminal
}

// VerifyStateSpace explores all reachable markings (up to maxStates) via BFS and proves
// whether the workflow topology is deadlock-free, quasi-live, and k-bounded.
func (w *WorkflowPetriNet) VerifyStateSpace(maxStates int) *WorkflowPetriResult {
	if maxStates <= 0 {
		maxStates = 2000
	}
	initM := make(map[string]int, len(w.places))
	for id, pl := range w.places {
		initM[id] = pl.InitialTokens
	}

	type node struct {
		marking map[string]int
		trace   []string
	}

	visited := map[string]bool{w.canonicalKey(initM): true}
	queue := []node{{marking: initM, trace: nil}}
	fired := make(map[string]int, len(w.transitions))
	kBound := 0
	var deadlocks []map[string]int
	var deadlockTrace []string
	terminals := 0

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]

		for _, tok := range curr.marking {
			if tok > kBound {
				kBound = tok
			}
		}

		var enabled []string
		for _, tID := range w.transOrder {
			if w.isEnabled(curr.marking, tID) {
				enabled = append(enabled, tID)
			}
		}

		if len(enabled) == 0 {
			if w.isTerminalMarking(curr.marking) {
				terminals++
			} else {
				cp := make(map[string]int, len(curr.marking))
				for k, v := range curr.marking {
					cp[k] = v
				}
				deadlocks = append(deadlocks, cp)
				if deadlockTrace == nil {
					deadlockTrace = curr.trace
				}
			}
			continue
		}

		for _, tID := range enabled {
			fired[tID]++
			tr := w.transitions[tID]
			next := make(map[string]int, len(curr.marking))
			for k, v := range curr.marking {
				next[k] = v
			}
			for pID, weight := range tr.Inputs {
				next[pID] -= weight
			}
			for pID, weight := range tr.Outputs {
				next[pID] += weight
			}
			key := w.canonicalKey(next)
			if !visited[key] && len(visited) < maxStates {
				visited[key] = true
				nextTrace := make([]string, len(curr.trace)+1)
				copy(nextTrace, curr.trace)
				nextTrace[len(curr.trace)] = tID
				queue = append(queue, node{marking: next, trace: nextTrace})
			}
		}
	}

	quasiLive := true
	for _, tID := range w.transOrder {
		if fired[tID] == 0 {
			quasiLive = false
			break
		}
	}

	return &WorkflowPetriResult{
		WorkflowName:     w.Name,
		ReachableStates:  len(visited),
		DeadlockFree:     len(deadlocks) == 0,
		DeadlockTrace:    deadlockTrace,
		DeadlockMarkings: deadlocks,
		TerminalStates:   terminals,
		KBound:           kBound,
		QuasiLive:        quasiLive,
	}
}
