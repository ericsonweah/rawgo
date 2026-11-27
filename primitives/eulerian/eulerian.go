// Package eulerian implements Hierholzer's O(E) cycle-splicing Eulerian circuit
// and trail certifier for zero-revisit supervision ring sweeps across directed
// and undirected fleet multigraphs.
package eulerian

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// RingLink defines one directed or undirected supervision link in the fleet multigraph.
type RingLink struct {
	EdgeID int    `json:"edge_id"`
	Label  string `json:"label"`
	From   string `json:"from"`
	To     string `json:"to"`
}

// EulerianSpec configures a Hierholzer O(E) Eulerian circuit/trail ring-sweep certification.
type EulerianSpec struct {
	RingName        string     `json:"ring_name"`
	Preset          string     `json:"preset"`
	Directed        bool       `json:"directed"`
	AllowOpenTrail  bool       `json:"allow_open_trail"`
	MaxImbalanceCap int        `json:"max_imbalance_cap"`
	Nodes           []string   `json:"nodes"`
	Links           []RingLink `json:"links"`
}

// SweepStep records one link traversal in Hierholzer's spliced O(E) Eulerian walk.
type SweepStep struct {
	StepIndex          int    `json:"step_index"`
	EdgeID             int    `json:"edge_id"`
	EdgeLabel          string `json:"edge_label"`
	FromNode           string `json:"from_node"`
	ToNode             string `json:"to_node"`
	SubtourSpliceDepth int    `json:"subtour_splice_depth"`
	ClampedProgressPct int    `json:"clamped_progress_pct"`
}

// NodeDegreeAudit summarizes degree balance at one supervision vertex.
type NodeDegreeAudit struct {
	NodeName  string `json:"node_name"`
	InDegree  int    `json:"in_degree"`
	OutDegree int    `json:"out_degree"`
	NetDelta  int    `json:"net_delta"`
	Role      string `json:"role"`
}

// EulerianReport summarizes a Hierholzer O(E) ring-sweep certification proof.
type EulerianReport struct {
	ProofID                 string            `json:"proof_id"`
	RingName                string            `json:"ring_name"`
	Preset                  string            `json:"preset"`
	Directed                bool              `json:"directed"`
	VerticesCount           int               `json:"vertices_count"`
	EdgesCount              int               `json:"edges_count"`
	ActiveComponentsCount   int               `json:"active_components_count"`
	SweepMode               string            `json:"sweep_mode"`
	StartNode               string            `json:"start_node"`
	EndNode                 string            `json:"end_node"`
	ImbalancedVerticesCount int               `json:"imbalanced_vertices_count"`
	MaxImbalanceCap         int               `json:"max_imbalance_cap"`
	ImbalancedNodes         []string          `json:"imbalanced_nodes"`
	AugmentEdgesNeeded      int               `json:"augment_edges_needed"`
	HierholzerStackPushes   int               `json:"hierholzer_stack_pushes"`
	HierholzerSubtourSplice int               `json:"hierholzer_subtour_splice"`
	SweepExposurePct        float64           `json:"sweep_exposure_pct"`
	ClampedSweepRingPct     int               `json:"clamped_sweep_ring_pct"`
	SingleComponentOK       bool              `json:"single_component_ok"`
	ExactEdgeBijectionOK    bool              `json:"exact_edge_bijection_ok"`
	WalkContinuityOK        bool              `json:"walk_continuity_ok"`
	ClosedRingVerified      bool              `json:"closed_ring_verified"`
	AssuranceScorePct       int               `json:"assurance_score_pct"`
	Diagnostic              string            `json:"diagnostic"`
	DegreeAudits            []NodeDegreeAudit `json:"degree_audits"`
	WalkSteps               []SweepStep       `json:"walk_steps"`
	Verdict                 string            `json:"verdict"`
	GateEulerianSafe        bool              `json:"gate_eulerian_safe"`
	ProofDigestSHA256       string            `json:"proof_digest_sha256"`
}

// PresetEulerianSpec returns one of three deterministic supervision ring-sweep topologies.
func PresetEulerianSpec(preset, ringName string) EulerianSpec {
	name := strings.TrimSpace(ringName)
	if name == "" {
		name = "hierholzer-eulerian-ring-v57"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_hierholzer_closed_eulerian_ring"
	}

	nodes := []string{"rack-0", "rack-1", "rack-2", "rack-3", "rack-4", "rack-5"}

	switch p {
	case "semi_eulerian_open_trail_near_cap_warn":
		// 11 directed links: outer 6-cycle missing rack-5 -> rack-0 return link, plus 5 inner chords
		// forming a balanced sub-cycle + chord path so rack-0 has net +1 and rack-5 has net -1 (2 imbalanced nodes).
		links := []RingLink{
			{EdgeID: 0, Label: "ring-0-1", From: "rack-0", To: "rack-1"},
			{EdgeID: 1, Label: "ring-1-2", From: "rack-1", To: "rack-2"},
			{EdgeID: 2, Label: "ring-2-3", From: "rack-2", To: "rack-3"},
			{EdgeID: 3, Label: "ring-3-4", From: "rack-3", To: "rack-4"},
			{EdgeID: 4, Label: "ring-4-5", From: "rack-4", To: "rack-5"},
			// Inner 6-cycle keeps in=out on all 6 vertices while rack-0..rack-5 outer path leaves net +1 at rack-0, -1 at rack-5:
			{EdgeID: 5, Label: "chord-0-2", From: "rack-0", To: "rack-2"},
			{EdgeID: 6, Label: "chord-2-4", From: "rack-2", To: "rack-4"},
			{EdgeID: 7, Label: "chord-4-0", From: "rack-4", To: "rack-0"},
			{EdgeID: 8, Label: "chord-1-3", From: "rack-1", To: "rack-3"},
			{EdgeID: 9, Label: "chord-3-5", From: "rack-3", To: "rack-5"},
			{EdgeID: 10, Label: "chord-5-1", From: "rack-5", To: "rack-1"},
		}
		return EulerianSpec{
			RingName:        name,
			Preset:          p,
			Directed:        true,
			AllowOpenTrail:  true,
			MaxImbalanceCap: 2,
			Nodes:           nodes,
			Links:           links,
		}

	case "degree_imbalance_non_eulerian_breach":
		// 12 directed links with 4 imbalanced vertices (rack-0 net +2, rack-1 net +1, rack-4 net -1, rack-5 net -2),
		// violating Eulerian and semi-Eulerian degree conditions (requires >= 3 minimum edge augmentations).
		links := []RingLink{
			{EdgeID: 0, Label: "fan-0-1", From: "rack-0", To: "rack-1"},
			{EdgeID: 1, Label: "fan-0-2", From: "rack-0", To: "rack-2"},
			{EdgeID: 2, Label: "fan-0-3", From: "rack-0", To: "rack-3"},
			{EdgeID: 3, Label: "fan-1-2", From: "rack-1", To: "rack-2"},
			{EdgeID: 4, Label: "fan-1-4", From: "rack-1", To: "rack-4"},
			{EdgeID: 5, Label: "fan-2-3", From: "rack-2", To: "rack-3"},
			{EdgeID: 6, Label: "fan-2-5", From: "rack-2", To: "rack-5"},
			{EdgeID: 7, Label: "fan-3-4", From: "rack-3", To: "rack-4"},
			{EdgeID: 8, Label: "fan-3-5", From: "rack-3", To: "rack-5"},
			{EdgeID: 9, Label: "fan-4-5", From: "rack-4", To: "rack-5"},
			{EdgeID: 10, Label: "ret-4-0", From: "rack-4", To: "rack-0"},
			{EdgeID: 11, Label: "ret-5-3", From: "rack-5", To: "rack-3"},
		}
		return EulerianSpec{
			RingName:        name,
			Preset:          p,
			Directed:        true,
			AllowOpenTrail:  true,
			MaxImbalanceCap: 2,
			Nodes:           nodes,
			Links:           links,
		}

	default:
		// Certified closed 12-edge 2-in/2-out directed double-chord ring:
		// Outer 6-cycle + two triangles (0->2->4->0 and 1->3->5->1), forcing Hierholzer subtour splicing!
		links := []RingLink{
			{EdgeID: 0, Label: "ring-0-1", From: "rack-0", To: "rack-1"},
			{EdgeID: 1, Label: "ring-1-2", From: "rack-1", To: "rack-2"},
			{EdgeID: 2, Label: "ring-2-3", From: "rack-2", To: "rack-3"},
			{EdgeID: 3, Label: "ring-3-4", From: "rack-3", To: "rack-4"},
			{EdgeID: 4, Label: "ring-4-5", From: "rack-4", To: "rack-5"},
			{EdgeID: 5, Label: "ring-5-0", From: "rack-5", To: "rack-0"},
			{EdgeID: 6, Label: "triA-0-2", From: "rack-0", To: "rack-2"},
			{EdgeID: 7, Label: "triA-2-4", From: "rack-2", To: "rack-4"},
			{EdgeID: 8, Label: "triA-4-0", From: "rack-4", To: "rack-0"},
			{EdgeID: 9, Label: "triB-1-3", From: "rack-1", To: "rack-3"},
			{EdgeID: 10, Label: "triB-3-5", From: "rack-3", To: "rack-5"},
			{EdgeID: 11, Label: "triB-5-1", From: "rack-5", To: "rack-1"},
		}
		return EulerianSpec{
			RingName:        name,
			Preset:          "certified_hierholzer_closed_eulerian_ring",
			Directed:        true,
			AllowOpenTrail:  true,
			MaxImbalanceCap: 2,
			Nodes:           nodes,
			Links:           links,
		}
	}
}

type adjArc struct {
	to      int
	edgeIdx int
}

type stackEntry struct {
	vertex      int
	viaEdgeIdx  int
	spliceDepth int
}

// CertifyEulerian executes Hierholzer's O(E) cycle-splicing algorithm and verifies exact edge bijection.
func CertifyEulerian(spec EulerianSpec) (*EulerianReport, error) {
	name := strings.TrimSpace(spec.RingName)
	if name == "" {
		return nil, errors.New("eulerian: ring_name is required")
	}
	if len(spec.Nodes) < 2 {
		return nil, errors.New("eulerian: at least 2 nodes are required")
	}
	if len(spec.Links) < 1 {
		return nil, errors.New("eulerian: at least 1 link is required")
	}
	if spec.MaxImbalanceCap < 0 {
		return nil, errors.New("eulerian: max_imbalance_cap must be >= 0")
	}

	nodeIdx := make(map[string]int, len(spec.Nodes))
	cleanNodes := make([]string, 0, len(spec.Nodes))
	for _, raw := range spec.Nodes {
		lbl := strings.TrimSpace(raw)
		if lbl == "" {
			return nil, errors.New("eulerian: empty node label")
		}
		if _, dup := nodeIdx[lbl]; dup {
			return nil, fmt.Errorf("eulerian: duplicate node %q", lbl)
		}
		nodeIdx[lbl] = len(cleanNodes)
		cleanNodes = append(cleanNodes, lbl)
	}

	vCount := len(cleanNodes)
	eCount := len(spec.Links)
	adj := make([][]adjArc, vCount)
	undirAdj := make([][]int, vCount)
	inDeg := make([]int, vCount)
	outDeg := make([]int, vCount)
	cleanLinks := make([]RingLink, eCount)

	for i, lk := range spec.Links {
		u, okU := nodeIdx[strings.TrimSpace(lk.From)]
		w, okW := nodeIdx[strings.TrimSpace(lk.To)]
		if !okU || !okW {
			return nil, fmt.Errorf("eulerian: link %d references unknown endpoint (%q -> %q)", i, lk.From, lk.To)
		}
		lbl := strings.TrimSpace(lk.Label)
		if lbl == "" {
			lbl = fmt.Sprintf("e-%d-%s-%s", i, cleanNodes[u], cleanNodes[w])
		}
		cleanLinks[i] = RingLink{
			EdgeID: i,
			Label:  lbl,
			From:   cleanNodes[u],
			To:     cleanNodes[w],
		}
		adj[u] = append(adj[u], adjArc{to: w, edgeIdx: i})
		outDeg[u]++
		inDeg[w]++
		if !spec.Directed {
			if u != w {
				adj[w] = append(adj[w], adjArc{to: u, edgeIdx: i})
			}
			outDeg[w]++
			inDeg[u]++
		}
		undirAdj[u] = append(undirAdj[u], w)
		undirAdj[w] = append(undirAdj[w], u)
	}

	// Connected components across active (non-isolated) vertices
	visited := make([]bool, vCount)
	activeComps := 0
	firstActive := -1
	for v := 0; v < vCount; v++ {
		if inDeg[v]+outDeg[v] == 0 {
			continue
		}
		if firstActive == -1 {
			firstActive = v
		}
		if visited[v] {
			continue
		}
		activeComps++
		queue := []int{v}
		visited[v] = true
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, nb := range undirAdj[cur] {
				if !visited[nb] {
					visited[nb] = true
					queue = append(queue, nb)
				}
			}
		}
	}
	singleComponentOK := activeComps <= 1

	// Degree audit & classification
	audits := make([]NodeDegreeAudit, vCount)
	imbalancedNodes := make([]string, 0)
	startIdx := firstActive
	endIdx := firstActive
	plusOneCount := 0
	minusOneCount := 0
	otherImbalance := 0
	posDeltaSum := 0
	oddCount := 0

	for v := 0; v < vCount; v++ {
		if spec.Directed {
			delta := outDeg[v] - inDeg[v]
			role := "BALANCED_SYNC"
			if delta != 0 {
				imbalancedNodes = append(imbalancedNodes, cleanNodes[v])
				if delta == 1 {
					plusOneCount++
					startIdx = v
					role = "TRAIL_SOURCE_+1"
				} else if delta == -1 {
					minusOneCount++
					endIdx = v
					role = "TRAIL_SINK_-1"
				} else {
					otherImbalance++
					role = fmt.Sprintf("IMBALANCED_%+d", delta)
				}
				if delta > 0 {
					posDeltaSum += delta
				}
			}
			audits[v] = NodeDegreeAudit{
				NodeName:  cleanNodes[v],
				InDegree:  inDeg[v],
				OutDegree: outDeg[v],
				NetDelta:  delta,
				Role:      role,
			}
		} else {
			deg := outDeg[v]
			odd := deg%2 != 0
			role := "EVEN_DEGREE"
			if odd {
				oddCount++
				imbalancedNodes = append(imbalancedNodes, cleanNodes[v])
				role = "ODD_ENDPOINT"
				if oddCount == 1 {
					startIdx = v
				} else if oddCount == 2 {
					endIdx = v
				}
			}
			audits[v] = NodeDegreeAudit{
				NodeName:  cleanNodes[v],
				InDegree:  deg,
				OutDegree: deg,
				NetDelta:  deg % 2,
				Role:      role,
			}
		}
	}
	sort.Strings(imbalancedNodes)

	sweepMode := "NON_EULERIAN_DEFICIT_IMBALANCE"
	augmentNeeded := 0
	canHierholzer := false

	if singleComponentOK && firstActive >= 0 {
		if spec.Directed {
			if len(imbalancedNodes) == 0 {
				sweepMode = "EULERIAN_CIRCUIT_CLOSED_RING"
				endIdx = startIdx
				canHierholzer = true
			} else if plusOneCount == 1 && minusOneCount == 1 && otherImbalance == 0 {
				sweepMode = "SEMI_EULERIAN_OPEN_TRAIL"
				augmentNeeded = 1
				canHierholzer = true
			} else {
				augmentNeeded = posDeltaSum
			}
		} else {
			if oddCount == 0 {
				sweepMode = "EULERIAN_CIRCUIT_CLOSED_RING"
				endIdx = startIdx
				canHierholzer = true
			} else if oddCount == 2 {
				sweepMode = "SEMI_EULERIAN_OPEN_TRAIL"
				augmentNeeded = 1
				canHierholzer = true
			} else {
				augmentNeeded = oddCount / 2
			}
		}
	} else if activeComps > 1 {
		augmentNeeded = activeComps + posDeltaSum
	}

	// Hierholzer O(E) stack splicing with per-vertex cursor adjHead[u] and usedEdge[e]
	walkSteps := make([]SweepStep, 0, eCount)
	stackPushes := 0
	subtourSplices := 0

	if canHierholzer {
		adjHead := make([]int, vCount)
		usedEdge := make([]bool, eCount)
		stack := []stackEntry{{vertex: startIdx, viaEdgeIdx: -1, spliceDepth: 0}}
		stackPushes++

		type revEdge struct {
			from        int
			to          int
			edgeIdx     int
			spliceDepth int
		}
		revWalk := make([]revEdge, 0, eCount)
		splicingActive := false

		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			u := top.vertex
			advanced := false
			for adjHead[u] < len(adj[u]) {
				arc := adj[u][adjHead[u]]
				adjHead[u]++
				if usedEdge[arc.edgeIdx] {
					continue
				}
				usedEdge[arc.edgeIdx] = true
				nextDepth := top.spliceDepth
				if splicingActive {
					nextDepth++
					subtourSplices++
					splicingActive = false
				}
				stack = append(stack, stackEntry{
					vertex:      arc.to,
					viaEdgeIdx:  arc.edgeIdx,
					spliceDepth: nextDepth,
				})
				stackPushes++
				advanced = true
				break
			}
			if !advanced {
				popped := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if popped.viaEdgeIdx >= 0 && len(stack) > 0 {
					prevVertex := stack[len(stack)-1].vertex
					revWalk = append(revWalk, revEdge{
						from:        prevVertex,
						to:          popped.vertex,
						edgeIdx:     popped.viaEdgeIdx,
						spliceDepth: popped.spliceDepth,
					})
					splicingActive = true
				}
			}
		}

		// Reverse spliced backtrack sequence into forward Eulerian walk
		for i := len(revWalk) - 1; i >= 0; i-- {
			stepIdx := len(walkSteps)
			re := revWalk[i]
			progPct := int(math.Round(float64(stepIdx+1) * 100.0 / float64(max(1, eCount))))
			progPct = max(0, min(100, progPct))
			walkSteps = append(walkSteps, SweepStep{
				StepIndex:          stepIdx,
				EdgeID:             re.edgeIdx,
				EdgeLabel:          cleanLinks[re.edgeIdx].Label,
				FromNode:           cleanNodes[re.from],
				ToNode:             cleanNodes[re.to],
				SubtourSpliceDepth: re.spliceDepth,
				ClampedProgressPct: progPct,
			})
		}
	}

	// Independent bijection & walk-continuity verification
	exactBijectionOK := false
	continuityOK := false
	closedRingOK := false

	if len(walkSteps) == eCount {
		seenEdges := make([]bool, eCount)
		bijection := true
		cont := true
		for i, st := range walkSteps {
			if st.EdgeID < 0 || st.EdgeID >= eCount || seenEdges[st.EdgeID] {
				bijection = false
				break
			}
			// Verify endpoint fidelity with original link
			orig := cleanLinks[st.EdgeID]
			if spec.Directed {
				if st.FromNode != orig.From || st.ToNode != orig.To {
					bijection = false
					break
				}
			} else {
				fwd := st.FromNode == orig.From && st.ToNode == orig.To
				rev := st.FromNode == orig.To && st.ToNode == orig.From
				if !fwd && !rev {
					bijection = false
					break
				}
			}
			seenEdges[st.EdgeID] = true
			if i > 0 && walkSteps[i-1].ToNode != st.FromNode {
				cont = false
			}
		}
		exactBijectionOK = bijection
		continuityOK = cont
		if bijection && cont && len(walkSteps) > 0 {
			closedRingOK = walkSteps[len(walkSteps)-1].ToNode == walkSteps[0].FromNode
		}
	}

	imbalancedCount := len(imbalancedNodes)
	// Exposure ring %: 18% baseline on balanced closed circuit (reflecting subtour splice overhead),
	// scaling linearly to 90% on 2-endpoint open trail warn, and 100% on degree-imbalance breach.
	var exposurePct float64
	if sweepMode == "EULERIAN_CIRCUIT_CLOSED_RING" && exactBijectionOK && closedRingOK {
		exposurePct = 18.0 + float64(min(12, subtourSplices*4))
	} else if spec.MaxImbalanceCap > 0 {
		exposurePct = math.Min(140.0, float64(imbalancedCount)*90.0/float64(spec.MaxImbalanceCap))
	} else if imbalancedCount > 0 {
		exposurePct = 100.0
	}
	clampedRingPct := max(0, min(100, int(math.Round(exposurePct))))

	verdict := "CERTIFIED_HIERHOLZER_EULERIAN_CIRCUIT"
	gateSafe := true
	score := 100
	var diag string

	if !singleComponentOK || !exactBijectionOK || !continuityOK || imbalancedCount > spec.MaxImbalanceCap || (sweepMode == "SEMI_EULERIAN_OPEN_TRAIL" && !spec.AllowOpenTrail) {
		verdict = "VIOLATED_EULERIAN_DEGREE_OR_COMPONENT_BREACH"
		gateSafe = false
		score = 26
		diag = fmt.Sprintf("Non-Eulerian mesh %s: mode=%s, imbalanced=%d (cap=%d), active_components=%d, augment_needed=%d.",
			name, sweepMode, imbalancedCount, spec.MaxImbalanceCap, activeComps, augmentNeeded)
	} else if sweepMode == "SEMI_EULERIAN_OPEN_TRAIL" || !closedRingOK {
		verdict = "WARN_SEMI_EULERIAN_OPEN_TRAIL_ENDPOINT_SKEW"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Semi-Eulerian open trail on %s (%s -> %s): %d/%d links swept once, %d return link needed to close ring.",
			name, cleanNodes[startIdx], cleanNodes[endIdx], len(walkSteps), eCount, augmentNeeded)
	} else {
		diag = fmt.Sprintf("Certified Hierholzer closed Eulerian circuit on %s (%s -> %s): %d/%d links swept in O(E) with %d subtour splices.",
			name, cleanNodes[startIdx], cleanNodes[endIdx], len(walkSteps), eCount, subtourSplices)
	}

	startLabel := ""
	endLabel := ""
	if firstActive >= 0 {
		startLabel = cleanNodes[startIdx]
		endLabel = cleanNodes[endIdx]
	}

	canon := fmt.Sprintf("eulerian|v1|%s|%s|%t|%d|%d|%s|%d|%d|%t|%t|%t|%s",
		name, spec.Preset, spec.Directed, vCount, eCount, sweepMode,
		imbalancedCount, subtourSplices, exactBijectionOK, continuityOK, closedRingOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &EulerianReport{
		ProofID:                 "eul_" + digest[:12],
		RingName:                name,
		Preset:                  spec.Preset,
		Directed:                spec.Directed,
		VerticesCount:           vCount,
		EdgesCount:              eCount,
		ActiveComponentsCount:   activeComps,
		SweepMode:               sweepMode,
		StartNode:               startLabel,
		EndNode:                 endLabel,
		ImbalancedVerticesCount: imbalancedCount,
		MaxImbalanceCap:         spec.MaxImbalanceCap,
		ImbalancedNodes:         imbalancedNodes,
		AugmentEdgesNeeded:      augmentNeeded,
		HierholzerStackPushes:   stackPushes,
		HierholzerSubtourSplice: subtourSplices,
		SweepExposurePct:        math.Round(exposurePct*10) / 10,
		ClampedSweepRingPct:     clampedRingPct,
		SingleComponentOK:       singleComponentOK,
		ExactEdgeBijectionOK:    exactBijectionOK,
		WalkContinuityOK:        continuityOK,
		ClosedRingVerified:      closedRingOK,
		AssuranceScorePct:       score,
		Diagnostic:              diag,
		DegreeAudits:            audits,
		WalkSteps:               walkSteps,
		Verdict:                 verdict,
		GateEulerianSafe:        gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
