// Package sessiontype provides a zero-dependency concurrent protocol verification engine
// implementing Honda-Vasconcelos-Kubo binary and multiparty Session Types (duality and
// global choreography projection), Milner's greatest-fixpoint Strong Bisimulation prover,
// and Hoare's Communicating Sequential Processes (CSP) Trace and Stable-Failures refinement
// model checker using only the Go standard library.
package sessiontype

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	ErrInvalidChoreography = errors.New("sessiontype: invalid global protocol choreography")
	ErrProtocolMismatch    = errors.New("sessiontype: endpoint session types are not dual")
)

// Kind identifies the constructor of a local SessionType.
type Kind string

const (
	KindSend   Kind = "send"   // !label<Payload>.Next
	KindRecv   Kind = "recv"   // ?label<Payload>.Next
	KindSelect Kind = "select" // +{l_i: S_i}
	KindBranch Kind = "branch" // &{l_i: S_i}
	KindEnd    Kind = "end"    // end
)

// SessionType describes the communication protocol of a channel endpoint.
type SessionType struct {
	Kind     Kind                    `json:"kind"`
	Peer     string                  `json:"peer,omitempty"`
	Label    string                  `json:"label,omitempty"`
	Payload  string                  `json:"payload,omitempty"`
	Next     *SessionType            `json:"next,omitempty"`
	Branches map[string]*SessionType `json:"branches,omitempty"`
}

// End returns the terminated session type.
func End() *SessionType { return &SessionType{Kind: KindEnd} }

// Send constructs !label<payload>.next towards peer.
func Send(peer, label, payload string, next *SessionType) *SessionType {
	if next == nil {
		next = End()
	}
	return &SessionType{Kind: KindSend, Peer: peer, Label: label, Payload: payload, Next: next}
}

// Recv constructs ?label<payload>.next from peer.
func Recv(peer, label, payload string, next *SessionType) *SessionType {
	if next == nil {
		next = End()
	}
	return &SessionType{Kind: KindRecv, Peer: peer, Label: label, Payload: payload, Next: next}
}

// Select constructs internal choice +{branches} towards peer.
func Select(peer string, branches map[string]*SessionType) *SessionType {
	return &SessionType{Kind: KindSelect, Peer: peer, Branches: branches}
}

// Branch constructs external choice &{branches} from peer.
func Branch(peer string, branches map[string]*SessionType) *SessionType {
	return &SessionType{Kind: KindBranch, Peer: peer, Branches: branches}
}

// Dual computes the exact dual session type \overline{S}.
func Dual(s *SessionType) *SessionType {
	if s == nil {
		return End()
	}
	switch s.Kind {
	case KindEnd:
		return End()
	case KindSend:
		return Recv(s.Peer, s.Label, s.Payload, Dual(s.Next))
	case KindRecv:
		return Send(s.Peer, s.Label, s.Payload, Dual(s.Next))
	case KindSelect:
		b := make(map[string]*SessionType, len(s.Branches))
		for k, v := range s.Branches {
			b[k] = Dual(v)
		}
		return Branch(s.Peer, b)
	case KindBranch:
		b := make(map[string]*SessionType, len(s.Branches))
		for k, v := range s.Branches {
			b[k] = Dual(v)
		}
		return Select(s.Peer, b)
	default:
		return End()
	}
}

// Equal checks structural equality of two SessionTypes (ignoring Peer identifiers when comparing duals).
func Equal(a, b *SessionType) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case KindEnd:
		return true
	case KindSend, KindRecv:
		return a.Label == b.Label && a.Payload == b.Payload && Equal(a.Next, b.Next)
	case KindSelect, KindBranch:
		if len(a.Branches) != len(b.Branches) {
			return false
		}
		for k, va := range a.Branches {
			vb, ok := b.Branches[k]
			if !ok || !Equal(va, vb) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// AreDual returns true iff endpoint session types a and b are exact duals (a == Dual(b)).
func AreDual(a, b *SessionType) bool {
	return Equal(a, Dual(b))
}

// Format renders a SessionType in standard process-calculus notation.
func (s *SessionType) Format() string {
	if s == nil || s.Kind == KindEnd {
		return "end"
	}
	switch s.Kind {
	case KindSend:
		return fmt.Sprintf("!%s<%s>.%s", s.Label, s.Payload, s.Next.Format())
	case KindRecv:
		return fmt.Sprintf("?%s<%s>.%s", s.Label, s.Payload, s.Next.Format())
	case KindSelect, KindBranch:
		prefix := "+"
		if s.Kind == KindBranch {
			prefix = "&"
		}
		var keys []string
		for k := range s.Branches {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var parts []string
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s: %s", k, s.Branches[k].Format()))
		}
		return fmt.Sprintf("%s{%s}", prefix, strings.Join(parts, ", "))
	default:
		return "end"
	}
}

// GlobalInteraction represents one step From -> To : Label<Payload> in a multiparty global choreography.
type GlobalInteraction struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Label   string `json:"label"`
	Payload string `json:"payload"`
}

// ProjectGlobalProtocol projects a global choreography onto a participant role's local SessionType.
func ProjectGlobalProtocol(steps []GlobalInteraction, role string) (*SessionType, error) {
	if len(steps) == 0 || strings.TrimSpace(role) == "" {
		return nil, ErrInvalidChoreography
	}
	cur := End()
	for i := len(steps) - 1; i >= 0; i-- {
		st := steps[i]
		if st.From == "" || st.To == "" || st.From == st.To || st.Label == "" {
			return nil, ErrInvalidChoreography
		}
		if st.From == role {
			cur = Send(st.To, st.Label, st.Payload, cur)
		} else if st.To == role {
			cur = Recv(st.From, st.Label, st.Payload, cur)
		}
	}
	return cur, nil
}

// --- Milner Strong Bisimulation & Hoare CSP Trace/Failures Refinement ---

// Transition represents p --Action--> q in a Labelled Transition System.
type Transition struct {
	From   string `json:"from"`
	Action string `json:"action"`
	To     string `json:"to"`
}

// LTS is a finite-state Labelled Transition System.
type LTS struct {
	Initial     string       `json:"initial"`
	Transitions []Transition `json:"transitions"`
}

func (l *LTS) statesAndAlphabet() ([]string, []string) {
	sMap := map[string]bool{l.Initial: true}
	aMap := map[string]bool{}
	for _, tr := range l.Transitions {
		sMap[tr.From] = true
		sMap[tr.To] = true
		aMap[tr.Action] = true
	}
	var states, actions []string
	for s := range sMap {
		states = append(states, s)
	}
	for a := range aMap {
		actions = append(actions, a)
	}
	sort.Strings(states)
	sort.Strings(actions)
	return states, actions
}

func (l *LTS) successors(state, action string) []string {
	var out []string
	for _, tr := range l.Transitions {
		if tr.From == state && tr.Action == action {
			out = append(out, tr.To)
		}
	}
	return out
}

// AreStronglyBisimilar computes Milner's greatest-fixpoint strong bisimulation relation (~)
// between ltsA (from ltsA.Initial) and ltsB (from ltsB.Initial).
func AreStronglyBisimilar(ltsA, ltsB *LTS) bool {
	statesA, actionsA := ltsA.statesAndAlphabet()
	statesB, actionsB := ltsB.statesAndAlphabet()

	actSet := map[string]bool{}
	for _, a := range actionsA {
		actSet[a] = true
	}
	for _, a := range actionsB {
		actSet[a] = true
	}
	var alphabet []string
	for a := range actSet {
		alphabet = append(alphabet, a)
	}

	type pair struct{ a, b string }
	rel := make(map[pair]bool, len(statesA)*len(statesB))
	for _, sa := range statesA {
		for _, sb := range statesB {
			rel[pair{sa, sb}] = true
		}
	}

	changed := true
	for changed {
		changed = false
		for pr := range rel {
			if !rel[pr] {
				continue
			}
			keep := true
			for _, act := range alphabet {
				succA := ltsA.successors(pr.a, act)
				succB := ltsB.successors(pr.b, act)
				// Every p --act--> p' must be matched by some q --act--> q' in rel
				for _, pNext := range succA {
					matched := false
					for _, qNext := range succB {
						if rel[pair{pNext, qNext}] {
							matched = true
							break
						}
					}
					if !matched {
						keep = false
						break
					}
				}
				if !keep {
					break
				}
				// Every q --act--> q' must be matched by some p --act--> p' in rel
				for _, qNext := range succB {
					matched := false
					for _, pNext := range succA {
						if rel[pair{pNext, qNext}] {
							matched = true
							break
						}
					}
					if !matched {
						keep = false
						break
					}
				}
				if !keep {
					break
				}
			}
			if !keep {
				delete(rel, pr)
				changed = true
			}
		}
	}

	return rel[pair{ltsA.Initial, ltsB.Initial}]
}

// CSPRefinementReport summarizes Hoare CSP Trace and Stable-Failures refinement checking.
type CSPRefinementReport struct {
	TracesRefined      bool   `json:"traces_refined"`
	FailuresRefined    bool   `json:"failures_refined"`
	SpecTracesCount    int    `json:"spec_traces_count"`
	ImplTracesCount    int    `json:"impl_traces_count"`
	CounterexampleInfo string `json:"counterexample_info,omitempty"`
}

// CheckCSPRefinement checks whether implementation LTS impl refines specification LTS spec
// up to bounded trace depth maxDepth under both CSP Trace semantics (Traces(impl) \subseteq Traces(spec))
// and Stable-Failures semantics (Failures(impl) \subseteq Failures(spec)).
func CheckCSPRefinement(spec, impl *LTS, maxDepth int) CSPRefinementReport {
	if maxDepth <= 0 {
		maxDepth = 6
	}
	_, actionsSpec := spec.statesAndAlphabet()
	_, actionsImpl := impl.statesAndAlphabet()
	actMap := map[string]bool{}
	for _, a := range actionsSpec {
		actMap[a] = true
	}
	for _, a := range actionsImpl {
		actMap[a] = true
	}
	var sigma []string
	for a := range actMap {
		sigma = append(sigma, a)
	}
	sort.Strings(sigma)

	enabledSet := func(l *LTS, st string) map[string]bool {
		en := map[string]bool{}
		for _, tr := range l.Transitions {
			if tr.From == st {
				en[tr.Action] = true
			}
		}
		return en
	}

	type stateTrace struct {
		state string
		trace string
		depth int
	}

	collectSemantics := func(l *LTS) (map[string]bool, map[string][]map[string]bool) {
		traces := map[string]bool{"": true}
		// trace -> list of enabled action sets at states reachable by trace
		enabledByTrace := map[string][]map[string]bool{}
		queue := []stateTrace{{state: l.Initial, trace: "", depth: 0}}
		visited := map[string]bool{l.Initial + "|": true}

		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			traces[cur.trace] = true
			enabledByTrace[cur.trace] = append(enabledByTrace[cur.trace], enabledSet(l, cur.state))

			if cur.depth >= maxDepth {
				continue
			}
			for _, tr := range l.Transitions {
				if tr.From == cur.state {
					nextTrace := tr.Action
					if cur.trace != "" {
						nextTrace = cur.trace + "." + tr.Action
					}
					key := tr.To + "|" + nextTrace
					if !visited[key] {
						visited[key] = true
						queue = append(queue, stateTrace{state: tr.To, trace: nextTrace, depth: cur.depth + 1})
					}
				}
			}
		}
		return traces, enabledByTrace
	}

	specTraces, specEnabled := collectSemantics(spec)
	implTraces, implEnabled := collectSemantics(impl)

	for tr := range implTraces {
		if !specTraces[tr] {
			return CSPRefinementReport{
				TracesRefined:      false,
				FailuresRefined:    false,
				SpecTracesCount:    len(specTraces),
				ImplTracesCount:    len(implTraces),
				CounterexampleInfo: "illegal trace: " + tr,
			}
		}
	}

	// In CSP Failures semantics, (trace, refusal X) is a failure of P iff there is a state s
	// reachable via trace where Enabled(s) \cap X == \emptyset.
	// Thus Failures(impl) \subseteq Failures(spec) iff for every state s_impl reachable by trace t,
	// there exists a state s_spec reachable by t such that Enabled(s_spec) \subseteq Enabled(s_impl)
	// (so any action set refused by s_impl can also be refused by s_spec!).
	for tr, implEnSets := range implEnabled {
		specEnSets := specEnabled[tr]
		for _, iEn := range implEnSets {
			covered := false
			for _, sEn := range specEnSets {
				subset := true
				for act := range sEn {
					if !iEn[act] {
						subset = false
						break
					}
				}
				if subset {
					covered = true
					break
				}
			}
			if !covered {
				return CSPRefinementReport{
					TracesRefined:      true,
					FailuresRefined:    false,
					SpecTracesCount:    len(specTraces),
					ImplTracesCount:    len(implTraces),
					CounterexampleInfo: "deadlock/refusal violation after trace: " + tr,
				}
			}
		}
	}

	return CSPRefinementReport{
		TracesRefined:   true,
		FailuresRefined: true,
		SpecTracesCount: len(specTraces),
		ImplTracesCount: len(implTraces),
	}
}
