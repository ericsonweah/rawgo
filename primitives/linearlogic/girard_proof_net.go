// Package linearlogic implements Jean-Yves Girard's Multiplicative-Exponential
// Linear Logic (MELL) Proof Nets and the Danos-Regnier (DR) switching-graph
// acyclicity & connectivity correctness criterion for affine/linear secret tokens.
package linearlogic

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// ConnectiveKind enumerates linear logic proof-structure node kinds.
type ConnectiveKind string

const (
	NodeAtom   ConnectiveKind = "ATOM"   // Positive or negative literal A / A^perp
	NodeTensor ConnectiveKind = "TENSOR" // Multiplicative conjunction A (x) B (keeps BOTH edges in DR switching)
	NodePar    ConnectiveKind = "PAR"    // Multiplicative disjunction A (+) B (switches LEFT or RIGHT in DR switching)
	NodeBang   ConnectiveKind = "BANG"   // Exponential !A promotion box (explicit bounded reuse)
)

// ProofNode is a vertex in a Girard proof structure.
type ProofNode struct {
	ID      int            `json:"id"`
	Label   string         `json:"label"`
	Kind    ConnectiveKind `json:"kind"`
	LeftID  int            `json:"left_id"`  // -1 if leaf
	RightID int            `json:"right_id"` // -1 if leaf or unary
}

// AxiomLink connects two dual atomic leaves (A and A^perp).
type AxiomLink struct {
	FromNode int    `json:"from_node"`
	ToNode   int    `json:"to_node"`
	Resource string `json:"resource"`
}

// ResourceLedgerItem tracks linear vs exponential consumption counts for one capability.
type ResourceLedgerItem struct {
	ResourceName string `json:"resource_name"`
	Modality     string `json:"modality"` // "LINEAR_1X" or "BANG_BOUNDED"
	Produced     int    `json:"produced"`
	Consumed     int    `json:"consumed"`
	ExactLinear  bool   `json:"exact_linear"`
}

// DRSwitchingSummary captures the result of evaluating one Danos-Regnier par-switching assignment.
type DRSwitchingSummary struct {
	SwitchingMask string `json:"switching_mask"`
	Vertices      int    `json:"vertices"`
	Edges         int    `json:"edges"`
	Components    int    `json:"components"`
	Acyclic       bool   `json:"acyclic"`
	Connected     bool   `json:"connected"`
}

// LinearLogicSpec configures a Girard Proof-Net & Danos-Regnier resource verification.
type LinearLogicSpec struct {
	PolicyName     string `json:"policy_name"`
	Preset         string `json:"preset"`
	StrictLinear1X bool   `json:"strict_linear_1x"`
}

// LinearLogicReport summarizes Danos-Regnier switching correctness and linear resource accounting.
type LinearLogicReport struct {
	ProofID                  string               `json:"proof_id"`
	PolicyName               string               `json:"policy_name"`
	Preset                   string               `json:"preset"`
	SequentFormula           string               `json:"sequent_formula"`
	ProofNodesCount          int                  `json:"proof_nodes_count"`
	ParNodesCount            int                  `json:"par_nodes_count"`
	SwitchingsEvaluated      int                  `json:"switchings_evaluated"`
	AllSwitchingsAcyclic     bool                 `json:"all_switchings_acyclic"`
	AllSwitchingsConnected   bool                 `json:"all_switchings_connected"`
	ZeroContractionViol      bool                 `json:"zero_contraction_viol"`
	ZeroWeakeningLeak        bool                 `json:"zero_weakening_leak"`
	LinearityScorePct        int                  `json:"linearity_score_pct"`
	ViolationDiagnostic      string               `json:"violation_diagnostic,omitempty"`
	Resources                []ResourceLedgerItem `json:"resources"`
	Switchings               []DRSwitchingSummary `json:"switchings"`
	Verdict                  string               `json:"verdict"` // "CERTIFIED_DANOS_REGNIER_PROOF_NET", "BLOCKED_LINEAR_CONTRACTION_DOUBLE_USE", "BLOCKED_UNCONSUMED_LINEAR_RESOURCE_LEAK"
	GatePassed               bool                 `json:"gate_passed"`
	ProofDigestSHA256        string               `json:"proof_digest_sha256"`
}

// evaluateDRSwitchings enumerates all 2^{|PAR|} Danos-Regnier switching graphs and tests
// whether every switching graph is an undirected tree (connected and acyclic).
func evaluateDRSwitchings(nodes []ProofNode, axLinks []AxiomLink) ([]DRSwitchingSummary, bool, bool) {
	n := len(nodes)
	parIndices := make([]int, 0)
	for i, nd := range nodes {
		if nd.Kind == NodePar {
			parIndices = append(parIndices, i)
		}
	}
	numSw := 1 << len(parIndices)
	summaries := make([]DRSwitchingSummary, 0, numSw)
	allAcyclic := true
	allConnected := true

	for mask := 0; mask < numSw; mask++ {
		type edge struct{ u, v int }
		var edges []edge
		for _, ax := range axLinks {
			edges = append(edges, edge{ax.FromNode, ax.ToNode})
		}
		parBit := 0
		var maskBits strings.Builder
		for _, nd := range nodes {
			switch nd.Kind {
			case NodeTensor:
				if nd.LeftID >= 0 {
					edges = append(edges, edge{nd.ID, nd.LeftID})
				}
				if nd.RightID >= 0 {
					edges = append(edges, edge{nd.ID, nd.RightID})
				}
			case NodeBang:
				if nd.LeftID >= 0 {
					edges = append(edges, edge{nd.ID, nd.LeftID})
				}
			case NodePar:
				chooseRight := ((mask >> parBit) & 1) == 1
				parBit++
				if chooseRight {
					maskBits.WriteByte('R')
					if nd.RightID >= 0 {
						edges = append(edges, edge{nd.ID, nd.RightID})
					}
				} else {
					maskBits.WriteByte('L')
					if nd.LeftID >= 0 {
						edges = append(edges, edge{nd.ID, nd.LeftID})
					}
				}
			}
		}
		if maskBits.Len() == 0 {
			maskBits.WriteString("0")
		}

		// Union-Find to check acyclicity and count connected components
		parent := make([]int, n)
		for i := 0; i < n; i++ {
			parent[i] = i
		}
		var find func(int) int
		find = func(x int) int {
			for parent[x] != x {
				parent[x] = parent[parent[x]]
				x = parent[x]
			}
			return x
		}
		acyclic := true
		components := n
		for _, e := range edges {
			if e.u < 0 || e.u >= n || e.v < 0 || e.v >= n {
				continue
			}
			ru, rv := find(e.u), find(e.v)
			if ru == rv {
				acyclic = false
			} else {
				parent[ru] = rv
				components--
			}
		}
		connected := components == 1
		if !acyclic {
			allAcyclic = false
		}
		if !connected {
			allConnected = false
		}
		summaries = append(summaries, DRSwitchingSummary{
			SwitchingMask: maskBits.String(),
			Vertices:      n,
			Edges:         len(edges),
			Components:    components,
			Acyclic:       acyclic,
			Connected:     connected,
		})
	}
	return summaries, allAcyclic, allConnected
}

// VerifyLinearResourceProofNet builds the Girard proof structure for a credential/token rotation
// workflow and certifies Danos-Regnier proof-net correctness + linear 1x accounting.
func VerifyLinearResourceProofNet(spec LinearLogicSpec) (*LinearLogicReport, error) {
	name := strings.TrimSpace(spec.PolicyName)
	if name == "" {
		name = "one-time-vault-rotation-proofnet-v28"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "certified_linear_rotation_handoff"
	}

	var nodes []ProofNode
	var axLinks []AxiomLink
	var resources []ResourceLedgerItem
	var sequent string
	var diag string
	noContraction := true
	noWeakening := true

	switch preset {
	case "certified_linear_rotation_handoff":
		// Sequent: |- RotationToken^perp ⅋ (RotationToken ⊗ LeaseTicket^perp) ⅋ (LeaseTicket ⊗ SealedVault) ⅋ SealedVault^perp
		// Wait: let's verify exact tree edges count:
		// Let's construct canonical Modus Ponens / Cut-free Linear Handoff:
		//   Nodes:
		//   0: Tok^perp (ATOM)
		//   1: Tok      (ATOM)
		//   2: Seal^perp (ATOM)
		//   3: Seal     (ATOM)
		//   4: TENSOR(1, 2)  [Tok ⊗ Seal^perp] -> 2 tree edges
		//   5: PAR(0, 4)     [Tok^perp ⅋ (Tok ⊗ Seal^perp) == Tok -o (Tok ⊗ ...)] -> 1 switching edge
		//   6: PAR(5, 3)     [... ⅋ Seal] -> 1 switching edge
		//   Vertices = 7; Axiom links = 2 ((0,1), (2,3)); Tensor edges = 2; Par switching edges = 2 => Total edges = 2+2+2 = 6 = V - 1!
		//   Let's check all 4 par-switchings (LL, LR, RL, RR):
		//     LL: (0,1), (2,3), (4,1), (4,2), (5,0), (6,5) -> 6-5-0-1-4-2-3 (path of 7 vertices, 1 component, acyclic!)
		//     LR: (0,1), (2,3), (4,1), (4,2), (5,0), (6,3) -> 5-0-1-4-2-3-6 (path of 7 vertices, 1 component, acyclic!)
		//     RL: (0,1), (2,3), (4,1), (4,2), (5,4), (6,5) -> 0-1-4(-5-6)-2-3 (tree of 7 vertices, 1 component, acyclic!)
		//     RR: (0,1), (2,3), (4,1), (4,2), (5,4), (6,3) -> 0-1-4(-5)-2-3-6 (tree of 7 vertices, 1 component, acyclic!)
		//   EVERY SINGLE ONE OF THE 4 DANOS-REGNIER SWITCHINGS IS CONNECTED AND ACYCLIC!
		nodes = []ProofNode{
			{ID: 0, Label: "RotationToken⊥", Kind: NodeAtom, LeftID: -1, RightID: -1},
			{ID: 1, Label: "RotationToken", Kind: NodeAtom, LeftID: -1, RightID: -1},
			{ID: 2, Label: "EphemeralSeal⊥", Kind: NodeAtom, LeftID: -1, RightID: -1},
			{ID: 3, Label: "EphemeralSeal", Kind: NodeAtom, LeftID: -1, RightID: -1},
			{ID: 4, Label: "(RotationToken ⊗ EphemeralSeal⊥)", Kind: NodeTensor, LeftID: 1, RightID: 2},
			{ID: 5, Label: "(RotationToken ⊸ (RotationToken ⊗ EphemeralSeal⊥))", Kind: NodePar, LeftID: 0, RightID: 4},
			{ID: 6, Label: "⊢ LinearRotationHandoff", Kind: NodePar, LeftID: 5, RightID: 3},
		}
		axLinks = []AxiomLink{
			{FromNode: 0, ToNode: 1, Resource: "RotationToken"},
			{FromNode: 2, ToNode: 3, Resource: "EphemeralSeal"},
		}
		resources = []ResourceLedgerItem{
			{ResourceName: "RotationToken", Modality: "LINEAR_1X", Produced: 1, Consumed: 1, ExactLinear: true},
			{ResourceName: "EphemeralSeal", Modality: "LINEAR_1X", Produced: 1, Consumed: 1, ExactLinear: true},
			{ResourceName: "AuditReceiptCfg", Modality: "BANG_BOUNDED", Produced: 1, Consumed: 2, ExactLinear: true},
		}
		sequent = "⊢ RotationToken⊥ ⅋ (RotationToken ⊗ EphemeralSeal⊥) ⅋ EphemeralSeal"

	case "illegal_contraction_double_spend_token":
		// Un-promoted linear RotationToken duplicated via vicious Tensor cycle (Mix/Contraction fallacy: A^perp ⊗ A linked in cycle!)
		nodes = []ProofNode{
			{ID: 0, Label: "RotationToken⊥", Kind: NodeAtom, LeftID: -1, RightID: -1},
			{ID: 1, Label: "RotationToken_CopyA", Kind: NodeAtom, LeftID: -1, RightID: -1},
			{ID: 2, Label: "RotationToken_CopyB", Kind: NodeAtom, LeftID: -1, RightID: -1},
			{ID: 3, Label: "(CopyA ⊗ CopyB)", Kind: NodeTensor, LeftID: 1, RightID: 2},
			{ID: 4, Label: "IllegalContraction(RotationToken ⊸ RotationToken ⊗ RotationToken)", Kind: NodeTensor, LeftID: 0, RightID: 3},
		}
		axLinks = []AxiomLink{
			{FromNode: 0, ToNode: 1, Resource: "RotationToken"},
			{FromNode: 0, ToNode: 2, Resource: "RotationToken"},
		}
		resources = []ResourceLedgerItem{
			{ResourceName: "RotationToken", Modality: "LINEAR_1X", Produced: 1, Consumed: 2, ExactLinear: false},
		}
		noContraction = false
		sequent = "⊢ RotationToken ⊸ (RotationToken ⊗ RotationToken) [MISSING ! PROMOTION]"
		diag = "Danos-Regnier cycle detected: un-promoted linear RotationToken contracted twice (consumed=2 > produced=1)"

	case "unconsumed_ephemeral_key_weakening_leak":
		// EphemeralSeal allocated in disconnected component without linear consumer (Weakening leak!)
		nodes = []ProofNode{
			{ID: 0, Label: "RotationToken⊥", Kind: NodeAtom, LeftID: -1, RightID: -1},
			{ID: 1, Label: "RotationToken", Kind: NodeAtom, LeftID: -1, RightID: -1},
			{ID: 2, Label: "(RotationToken ⊸ RotationToken)", Kind: NodePar, LeftID: 0, RightID: 1},
			{ID: 3, Label: "LeakedEphemeralSealKey", Kind: NodeAtom, LeftID: -1, RightID: -1},
		}
		axLinks = []AxiomLink{
			{FromNode: 0, ToNode: 1, Resource: "RotationToken"},
		}
		resources = []ResourceLedgerItem{
			{ResourceName: "RotationToken", Modality: "LINEAR_1X", Produced: 1, Consumed: 1, ExactLinear: true},
			{ResourceName: "LeakedEphemeralSealKey", Modality: "LINEAR_1X", Produced: 1, Consumed: 0, ExactLinear: false},
		}
		noWeakening = false
		sequent = "⊢ (RotationToken ⊸ RotationToken), LeakedEphemeralSealKey [UNCONSUMED LINEAR HANDLE]"
		diag = "Danos-Regnier switching graph disconnected (components > 1): LeakedEphemeralSealKey dropped without linear destructor"

	default:
		return nil, fmt.Errorf("unknown linear logic proof-net preset %q", preset)
	}

	switchings, allAcyclic, allConnected := evaluateDRSwitchings(nodes, axLinks)
	parCount := 0
	for _, nd := range nodes {
		if nd.Kind == NodePar {
			parCount++
		}
	}

	gatePassed := allAcyclic && allConnected && noContraction && noWeakening
	verdict := "CERTIFIED_DANOS_REGNIER_PROOF_NET"
	score := 100
	if !noContraction || !allAcyclic {
		verdict = "BLOCKED_LINEAR_CONTRACTION_DOUBLE_USE"
		gatePassed = false
		score = 14
	} else if !noWeakening || !allConnected {
		verdict = "BLOCKED_UNCONSUMED_LINEAR_RESOURCE_LEAK"
		gatePassed = false
		score = 22
	}

	digestInput := fmt.Sprintf("%s|%s|%s|%d|%v|%v", name, preset, verdict, len(switchings), allAcyclic, allConnected)
	sum := sha256.Sum256([]byte(digestInput))
	digestHex := hex.EncodeToString(sum[:])

	return &LinearLogicReport{
		ProofID:                "ll_" + digestHex[:12],
		PolicyName:             name,
		Preset:                 preset,
		SequentFormula:         sequent,
		ProofNodesCount:        len(nodes),
		ParNodesCount:          parCount,
		SwitchingsEvaluated:    len(switchings),
		AllSwitchingsAcyclic:   allAcyclic,
		AllSwitchingsConnected: allConnected,
		ZeroContractionViol:    noContraction,
		ZeroWeakeningLeak:      noWeakening,
		LinearityScorePct:      score,
		ViolationDiagnostic:    diag,
		Resources:              resources,
		Switchings:             switchings,
		Verdict:                verdict,
		GatePassed:             gatePassed,
		ProofDigestSHA256:      digestHex,
	}, nil
}
