// Package choreography implements a Honda-Yoshida-Carbone Multiparty Asynchronous
// Choreographic Projection Compiler with Full-Merge Knowledge-of-Choice verification
// and bounded-FIFO Communicating Finite-State Machine (CFSM) deadlock & orphan-message
// freedom model checking.
package choreography

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// GlobalKind enumerates Multiparty Global Choreography AST constructors.
type GlobalKind int

const (
	GEnd GlobalKind = iota
	GInteract
)

// GlobalBranch is one labeled message branch p -> q : Label(Payload) . Cont.
type GlobalBranch struct {
	Label   string
	Payload string
	Cont    *GlobalType
}

// GlobalType represents a global multiparty choreography G.
type GlobalType struct {
	Kind     GlobalKind
	Sender   string
	Receiver string
	Branches []GlobalBranch
}

func EndG() *GlobalType { return &GlobalType{Kind: GEnd} }

func InteractG(sender, receiver string, branches ...GlobalBranch) *GlobalType {
	return &GlobalType{
		Kind:     GInteract,
		Sender:   sender,
		Receiver: receiver,
		Branches: branches,
	}
}

// LocalKind enumerates Local Endpoint Session Type / CFSM constructors.
type LocalKind int

const (
	LEnd    LocalKind = iota
	LSend             // Internal choice (+) to Peer: Peer ! { l_i(S_i). T_i }
	LRecv             // External branch (&) from Peer: Peer ? { l_i(S_i). T_i }
)

type LocalBranch struct {
	Label   string
	Payload string
	Cont    *LocalType
}

type LocalType struct {
	Kind     LocalKind
	Peer     string
	Branches []LocalBranch
}

func (lt *LocalType) Format() string {
	if lt == nil || lt.Kind == LEnd {
		return "end"
	}
	parts := make([]string, len(lt.Branches))
	for i, b := range lt.Branches {
		parts[i] = fmt.Sprintf("%s<%s>.%s", b.Label, b.Payload, b.Cont.Format())
	}
	op := "!"
	prefix := "⊕"
	if lt.Kind == LRecv {
		op = "?"
		prefix = "&"
	}
	if len(parts) == 1 {
		return fmt.Sprintf("%s%s%s", lt.Peer, op, parts[0])
	}
	return fmt.Sprintf("%s%s%s{%s}", prefix, lt.Peer, op, strings.Join(parts, " | "))
}

func localEqual(a, b *LocalType) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil || a.Kind != b.Kind || a.Peer != b.Peer || len(a.Branches) != len(b.Branches) {
		return false
	}
	for i := range a.Branches {
		if a.Branches[i].Label != b.Branches[i].Label ||
			a.Branches[i].Payload != b.Branches[i].Payload ||
			!localEqual(a.Branches[i].Cont, b.Branches[i].Cont) {
			return false
		}
	}
	return true
}

// fullMerge implements Castagna-Padovani-Yoshida Full Merge (T1 |_| T2) for uninvolved endpoints:
//   - Identical local types merge directly (T |_| T = T).
//   - External receptions (&) from the SAME peer can merge distinct labels by unioning branches
//     and recursively merging shared labels (Knowledge of Choice via explicit message label!).
//   - Internal sends (+) or receptions from different peers CANNOT merge if they differ (blind choice!).
func fullMerge(a, b *LocalType) (*LocalType, error) {
	if localEqual(a, b) {
		return a, nil
	}
	if a.Kind == LRecv && b.Kind == LRecv && a.Peer == b.Peer {
		byLabel := make(map[string]LocalBranch)
		order := make([]string, 0, len(a.Branches)+len(b.Branches))
		for _, br := range a.Branches {
			byLabel[br.Label] = br
			order = append(order, br.Label)
		}
		for _, br := range b.Branches {
			if existing, exists := byLabel[br.Label]; exists {
				if existing.Payload != br.Payload {
					return nil, fmt.Errorf("payload mismatch on label %s: %s vs %s", br.Label, existing.Payload, br.Payload)
				}
				mergedCont, err := fullMerge(existing.Cont, br.Cont)
				if err != nil {
					return nil, err
				}
				byLabel[br.Label] = LocalBranch{Label: br.Label, Payload: br.Payload, Cont: mergedCont}
			} else {
				byLabel[br.Label] = br
				order = append(order, br.Label)
			}
		}
		sort.Strings(order)
		out := make([]LocalBranch, 0, len(order))
		for _, lbl := range order {
			out = append(out, byLabel[lbl])
		}
		return &LocalType{Kind: LRecv, Peer: a.Peer, Branches: out}, nil
	}
	return nil, fmt.Errorf("unmergeable blind choice between (%s) and (%s): participant lacks distinguishing external branch reception", a.Format(), b.Format())
}

// ProjectEndpoint projects a GlobalType G onto participant role r (G | r).
func ProjectEndpoint(g *GlobalType, role string) (*LocalType, error) {
	if g == nil || g.Kind == GEnd {
		return &LocalType{Kind: LEnd}, nil
	}
	if role == g.Sender {
		brs := make([]LocalBranch, len(g.Branches))
		for i, b := range g.Branches {
			cont, err := ProjectEndpoint(b.Cont, role)
			if err != nil {
				return nil, err
			}
			brs[i] = LocalBranch{Label: b.Label, Payload: b.Payload, Cont: cont}
		}
		return &LocalType{Kind: LSend, Peer: g.Receiver, Branches: brs}, nil
	}
	if role == g.Receiver {
		brs := make([]LocalBranch, len(g.Branches))
		for i, b := range g.Branches {
			cont, err := ProjectEndpoint(b.Cont, role)
			if err != nil {
				return nil, err
			}
			brs[i] = LocalBranch{Label: b.Label, Payload: b.Payload, Cont: cont}
		}
		return &LocalType{Kind: LRecv, Peer: g.Sender, Branches: brs}, nil
	}

	// Uninvolved role: project all branches and fold via Full Merge |_|
	var acc *LocalType
	for i, b := range g.Branches {
		proj, err := ProjectEndpoint(b.Cont, role)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			acc = proj
		} else {
			merged, mErr := fullMerge(acc, proj)
			if mErr != nil {
				return nil, fmt.Errorf("role %q projection failed under %s->%s choice: %w", role, g.Sender, g.Receiver, mErr)
			}
			acc = merged
		}
	}
	return acc, nil
}

// EndpointProjectionItem summarizes one projected local CFSM endpoint.
type EndpointProjectionItem struct {
	ParticipantRole string `json:"participant_role"`
	LocalTypeExpr   string `json:"local_type_expr"`
	ActionDepth     int    `json:"action_depth"`
	MergeableValid  bool   `json:"mergeable_valid"`
	ProjectionError string `json:"projection_error,omitempty"`
}

// ChoreographySpec configures multiparty choreographic projection & asynchronous FIFO verification.
type ChoreographySpec struct {
	ProtocolName string `json:"protocol_name"`
	Preset       string `json:"preset"`
}

// ChoreographyReport contains projected endpoint types and asynchronous FIFO model-checking proofs.
type ChoreographyReport struct {
	ProofID                   string                   `json:"proof_id"`
	ProtocolName              string                   `json:"protocol_name"`
	Preset                    string                   `json:"preset"`
	GlobalChoreographyFormula string                   `json:"global_choreography_formula"`
	ParticipantsCount         int                      `json:"participants_count"`
	ExploredAsyncStates       int                      `json:"explored_async_states"`
	KnowledgeOfChoiceValid    bool                     `json:"knowledge_of_choice_valid"`
	DeadlockFree              bool                     `json:"deadlock_free"`
	OrphanMessageFree         bool                     `json:"orphan_message_free"`
	RealizabilityScorePct     int                      `json:"realizability_score_pct"`
	CounterexampleDiagnostic  string                   `json:"counterexample_diagnostic,omitempty"`
	Endpoints                 []EndpointProjectionItem `json:"endpoints"`
	Verdict                   string                   `json:"verdict"` // "CERTIFIED_REALIZABLE_CHOREOGRAPHY", "REJECTED_UNMERGEABLE_BLIND_CHOICE", "BLOCKED_ASYNCHRONOUS_ORPHAN_MESSAGE"
	GatePassed                bool                     `json:"gate_passed"`
	ProofDigestSHA256         string                   `json:"proof_digest_sha256"`
}

func localDepth(lt *LocalType) int {
	if lt == nil || lt.Kind == LEnd {
		return 0
	}
	best := 0
	for _, b := range lt.Branches {
		if d := 1 + localDepth(b.Cont); d > best {
			best = d
		}
	}
	return best
}

type asyncMachineState struct {
	locals map[string]*LocalType
	queues map[string][]string // key "p->q" -> FIFO labels
}

func serializeAsyncState(roles []string, st asyncMachineState) string {
	var sb strings.Builder
	for _, r := range roles {
		sb.WriteString(r)
		sb.WriteByte('=')
		sb.WriteString(st.locals[r].Format())
		sb.WriteByte(';')
	}
	qKeys := make([]string, 0, len(st.queues))
	for k, q := range st.queues {
		if len(q) > 0 {
			qKeys = append(qKeys, k)
		}
	}
	sort.Strings(qKeys)
	for _, k := range qKeys {
		sb.WriteString(k)
		sb.WriteByte(':')
		sb.WriteString(strings.Join(st.queues[k], ","))
		sb.WriteByte(';')
	}
	return sb.String()
}

func verifyAsyncCFSMs(roles []string, initLocals map[string]*LocalType) (explored int, deadlockFree, orphanFree bool, diag string) {
	start := asyncMachineState{
		locals: make(map[string]*LocalType, len(roles)),
		queues: make(map[string][]string),
	}
	for _, r := range roles {
		start.locals[r] = initLocals[r]
	}

	visited := map[string]bool{serializeAsyncState(roles, start): true}
	frontier := []asyncMachineState{start}
	deadlockFree = true
	orphanFree = true

	for len(frontier) > 0 && len(visited) < 512 {
		cur := frontier[0]
		frontier = frontier[1:]

		allEnded := true
		progressed := false

		for _, r := range roles {
			lt := cur.locals[r]
			if lt != nil && lt.Kind != LEnd {
				allEnded = false
			}
			if lt == nil {
				continue
			}
			switch lt.Kind {
			case LSend:
				qKey := r + "->" + lt.Peer
				if len(cur.queues[qKey]) >= 3 {
					continue
				}
				for _, br := range lt.Branches {
					next := cloneAsyncState(roles, cur)
					next.locals[r] = br.Cont
					next.queues[qKey] = append(next.queues[qKey], br.Label)
					progressed = true
					sig := serializeAsyncState(roles, next)
					if !visited[sig] {
						visited[sig] = true
						frontier = append(frontier, next)
					}
				}
			case LRecv:
				qKey := lt.Peer + "->" + r
				q := cur.queues[qKey]
				if len(q) == 0 {
					continue
				}
				head := q[0]
				for _, br := range lt.Branches {
					if br.Label == head {
						next := cloneAsyncState(roles, cur)
						next.locals[r] = br.Cont
						next.queues[qKey] = append([]string(nil), q[1:]...)
						progressed = true
						sig := serializeAsyncState(roles, next)
						if !visited[sig] {
							visited[sig] = true
							frontier = append(frontier, next)
						}
					}
				}
			}
		}

		if allEnded {
			// Check for any unread orphan messages left in FIFO channels!
			for ch, q := range cur.queues {
				if len(q) > 0 {
					orphanFree = false
					if diag == "" {
						diag = fmt.Sprintf("orphan unread FIFO message %q left in channel %s after all endpoints terminated", q[0], ch)
					}
				}
			}
		} else if !progressed {
			deadlockFree = false
			if diag == "" {
				diag = "asynchronous CFSM deadlock / unspecified reception reached before termination"
			}
		}
	}
	return len(visited), deadlockFree, orphanFree, diag
}

func cloneAsyncState(roles []string, src asyncMachineState) asyncMachineState {
	dst := asyncMachineState{
		locals: make(map[string]*LocalType, len(roles)),
		queues: make(map[string][]string, len(src.queues)),
	}
	for _, r := range roles {
		dst.locals[r] = src.locals[r]
	}
	for k, q := range src.queues {
		if len(q) > 0 {
			cp := make([]string, len(q))
			copy(cp, q)
			dst.queues[k] = cp
		}
	}
	return dst
}

// CompileAndVerifyChoreography projects a global multiparty cutover choreography onto local CFSMs
// and model-checks asynchronous FIFO deadlock & orphan-message freedom.
func CompileAndVerifyChoreography(spec ChoreographySpec) (*ChoreographyReport, error) {
	name := strings.TrimSpace(spec.ProtocolName)
	if name == "" {
		name = "mpst-3party-canary-cutover-v27"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "realizable_three_party_canary_cutover"
	}

	roles := []string{"controller", "schema_worker", "edge_proxy"}
	var g *GlobalType
	var globalFormula string
	injectAsyncOrphanRace := false

	switch preset {
	case "realizable_three_party_canary_cutover":
		// controller -> schema_worker : { PromoteV2 -> controller -> edge_proxy : SwitchV2 -> schema_worker -> controller : AckCommitted ,
		//                                 AbortV1   -> controller -> edge_proxy : KeepV1   -> schema_worker -> controller : AckRolledBack }
		g = InteractG("controller", "schema_worker",
			GlobalBranch{
				Label:   "PromoteV2",
				Payload: "EpochToken",
				Cont: InteractG("controller", "edge_proxy",
					GlobalBranch{
						Label:   "SwitchV2",
						Payload: "RouteTable",
						Cont: InteractG("schema_worker", "controller",
							GlobalBranch{Label: "AckCommitted", Payload: "LSN", Cont: EndG()},
						),
					},
				),
			},
			GlobalBranch{
				Label:   "AbortV1",
				Payload: "Reason",
				Cont: InteractG("controller", "edge_proxy",
					GlobalBranch{
						Label:   "KeepV1",
						Payload: "RouteTable",
						Cont: InteractG("schema_worker", "controller",
							GlobalBranch{Label: "AckRolledBack", Payload: "LSN", Cont: EndG()},
						),
					},
				),
			},
		)
		globalFormula = "controller → schema_worker : { PromoteV2⟨Epoch⟩. controller → edge_proxy : SwitchV2. schema_worker → controller : AckCommitted , AbortV1⟨Reason⟩. controller → edge_proxy : KeepV1. schema_worker → controller : AckRolledBack }"

	case "blind_choice_uninformed_participant":
		// controller chooses PromoteV2 vs AbortV1 with schema_worker, NEVER informs edge_proxy, yet edge_proxy sends different telemetry!
		g = InteractG("controller", "schema_worker",
			GlobalBranch{
				Label:   "PromoteV2",
				Payload: "EpochToken",
				Cont: InteractG("edge_proxy", "controller",
					GlobalBranch{Label: "ServingV2Ready", Payload: "Port", Cont: EndG()},
				),
			},
			GlobalBranch{
				Label:   "AbortV1",
				Payload: "Reason",
				Cont: InteractG("edge_proxy", "controller",
					GlobalBranch{Label: "DrainedToV1", Payload: "Port", Cont: EndG()},
				),
			},
		)
		globalFormula = "controller → schema_worker : { PromoteV2. edge_proxy → controller : ServingV2Ready , AbortV1. edge_proxy → controller : DrainedToV1 } [UNMERGEABLE BLIND CHOICE]"

	case "causal_race_orphan_message_leak":
		g = InteractG("controller", "schema_worker",
			GlobalBranch{
				Label:   "PrepareV2",
				Payload: "EpochToken",
				Cont: InteractG("controller", "edge_proxy",
					GlobalBranch{Label: "AbortFast", Payload: "Reason", Cont: EndG()},
				),
			},
		)
		injectAsyncOrphanRace = true
		globalFormula = "(schema_worker ! PreWarmAck || controller → edge_proxy : AbortFast) [ASYNC FIFO ORPHAN RACE]"

	default:
		return nil, fmt.Errorf("unknown multiparty choreography preset %q", preset)
	}

	endpoints := make([]EndpointProjectionItem, 0, len(roles))
	projected := make(map[string]*LocalType, len(roles))
	knowledgeOK := true
	diag := ""

	for _, r := range roles {
		lt, err := ProjectEndpoint(g, r)
		if err != nil {
			knowledgeOK = false
			if diag == "" {
				diag = err.Error()
			}
			endpoints = append(endpoints, EndpointProjectionItem{
				ParticipantRole: r,
				LocalTypeExpr:   "⊥ (unprojectable)",
				ActionDepth:     0,
				MergeableValid:  false,
				ProjectionError: err.Error(),
			})
			continue
		}
		if injectAsyncOrphanRace && r == "schema_worker" {
			// schema_worker asynchronously emits an unconsumed PreWarmAck after receiving PrepareV2 while controller already terminated!
			lt = &LocalType{
				Kind: LRecv,
				Peer: "controller",
				Branches: []LocalBranch{
					{
						Label:   "PrepareV2",
						Payload: "EpochToken",
						Cont: &LocalType{
							Kind: LSend,
							Peer: "controller",
							Branches: []LocalBranch{
								{Label: "PreWarmAck", Payload: "Lease", Cont: &LocalType{Kind: LEnd}},
							},
						},
					},
				},
			}
		}
		projected[r] = lt
		endpoints = append(endpoints, EndpointProjectionItem{
			ParticipantRole: r,
			LocalTypeExpr:   lt.Format(),
			ActionDepth:     localDepth(lt),
			MergeableValid:  true,
		})
	}

	explored := 0
	deadlockFree := false
	orphanFree := false
	if knowledgeOK {
		var asyncDiag string
		explored, deadlockFree, orphanFree, asyncDiag = verifyAsyncCFSMs(roles, projected)
		if asyncDiag != "" {
			diag = asyncDiag
		}
	}

	verdict := "CERTIFIED_REALIZABLE_CHOREOGRAPHY"
	gatePassed := knowledgeOK && deadlockFree && orphanFree
	score := 100

	if !knowledgeOK {
		verdict = "REJECTED_UNMERGEABLE_BLIND_CHOICE"
		score = 15
	} else if !orphanFree || !deadlockFree {
		verdict = "BLOCKED_ASYNCHRONOUS_ORPHAN_MESSAGE"
		score = 26
	}

	digestInput := fmt.Sprintf("%s|%s|%s|%d|%v|%v", name, preset, verdict, explored, deadlockFree, orphanFree)
	sum := sha256.Sum256([]byte(digestInput))
	digestHex := hex.EncodeToString(sum[:])

	return &ChoreographyReport{
		ProofID:                   "mpst_" + digestHex[:12],
		ProtocolName:              name,
		Preset:                    preset,
		GlobalChoreographyFormula: globalFormula,
		ParticipantsCount:         len(roles),
		ExploredAsyncStates:       explored,
		KnowledgeOfChoiceValid:    knowledgeOK,
		DeadlockFree:              deadlockFree,
		OrphanMessageFree:         orphanFree,
		RealizabilityScorePct:     score,
		CounterexampleDiagnostic:  diag,
		Endpoints:                 endpoints,
		Verdict:                   verdict,
		GatePassed:                gatePassed,
		ProofDigestSHA256:         digestHex,
	}, nil
}
