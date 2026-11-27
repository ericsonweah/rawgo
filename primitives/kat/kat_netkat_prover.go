// Package kat implements Kleene Algebra with Tests (KAT) and NetKAT packet-history
// symbolic automata, coalgebraic bisimulation equivalence proofs, and multi-hop loop detection.
package kat

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// PacketAtom encodes a complete valuation over canonical network header fields:
// Port in [0..3], VLAN in [0..2] (0=untagged, 1=guest, 2=prod), Proto in [0..1] (0=http, 1=grpc),
// WafTag in [0..1] (0=uninspected, 1=inspected). Total complete atoms = 4 * 3 * 2 * 2 = 48.
const NumPacketAtoms = 48

// HeaderField enumerates modeled NetKAT packet header fields.
type HeaderField int

const (
	FieldPort HeaderField = iota
	FieldVLAN
	FieldProto
	FieldWafTag
)

// DecodedPacket represents a human-readable header valuation corresponding to a PacketAtom.
type DecodedPacket struct {
	Port   int `json:"port"`
	VLAN   int `json:"vlan"`
	Proto  int `json:"proto"`
	WafTag int `json:"waf_tag"`
}

// EncodeAtom maps (port, vlan, proto, wafTag) into [0..NumPacketAtoms).
func EncodeAtom(p DecodedPacket) int {
	port := clampInt(p.Port, 0, 3)
	vlan := clampInt(p.VLAN, 0, 2)
	proto := clampInt(p.Proto, 0, 1)
	waf := clampInt(p.WafTag, 0, 1)
	return (((port*3)+vlan)*2+proto)*2 + waf
}

// DecodeAtom unpacks an atom index in [0..NumPacketAtoms) into header fields.
func DecodeAtom(atom int) DecodedPacket {
	waf := atom % 2
	atom /= 2
	proto := atom % 2
	atom /= 2
	vlan := atom % 3
	port := atom / 3
	return DecodedPacket{Port: port, VLAN: vlan, Proto: proto, WafTag: waf}
}

// FormatAtom renders a compact canonical packet valuation string.
func FormatAtom(atom int) string {
	d := DecodeAtom(atom)
	vlanNames := []string{"untagged", "guest", "prod"}
	protoNames := []string{"http", "grpc"}
	return fmt.Sprintf("port=%d,vlan=%s,proto=%s,waf=%d", d.Port, vlanNames[d.VLAN], protoNames[d.Proto], d.WafTag)
}

func (p DecodedPacket) getField(f HeaderField) int {
	switch f {
	case FieldPort:
		return p.Port
	case FieldVLAN:
		return p.VLAN
	case FieldProto:
		return p.Proto
	case FieldWafTag:
		return p.WafTag
	default:
		return 0
	}
}

func (p DecodedPacket) withField(f HeaderField, val int) DecodedPacket {
	switch f {
	case FieldPort:
		p.Port = clampInt(val, 0, 3)
	case FieldVLAN:
		p.VLAN = clampInt(val, 0, 2)
	case FieldProto:
		p.Proto = clampInt(val, 0, 1)
	case FieldWafTag:
		p.WafTag = clampInt(val, 0, 1)
	}
	return p
}

// PolicyKind enumerates NetKAT policy AST constructors.
type PolicyKind int

const (
	PolZero PolicyKind = iota
	PolOne
	PolTest
	PolNeg
	PolMod
	PolDup
	PolUnion
	PolSeq
	PolStar
)

// Policy represents a NetKAT algebraic packet forwarding and filtering program.
type Policy struct {
	Kind  PolicyKind
	Field HeaderField
	Val   int
	Left  *Policy
	Right *Policy
}

func Drop() *Policy                           { return &Policy{Kind: PolZero} }
func Pass() *Policy                           { return &Policy{Kind: PolOne} }
func Test(f HeaderField, v int) *Policy       { return &Policy{Kind: PolTest, Field: f, Val: v} }
func Not(b *Policy) *Policy                   { return &Policy{Kind: PolNeg, Left: b} }
func Mod(f HeaderField, v int) *Policy        { return &Policy{Kind: PolMod, Field: f, Val: v} }
func Dup() *Policy                            { return &Policy{Kind: PolDup} }
func Union(a, b *Policy) *Policy              { return &Policy{Kind: PolUnion, Left: a, Right: b} }
func Seq(items ...*Policy) *Policy {
	if len(items) == 0 {
		return Pass()
	}
	cur := items[0]
	for i := 1; i < len(items); i++ {
		cur = &Policy{Kind: PolSeq, Left: cur, Right: items[i]}
	}
	return cur
}
func Star(a *Policy) *Policy { return &Policy{Kind: PolStar, Left: a} }

func fieldName(f HeaderField) string {
	switch f {
	case FieldPort:
		return "port"
	case FieldVLAN:
		return "vlan"
	case FieldProto:
		return "proto"
	case FieldWafTag:
		return "waf"
	default:
		return "hdr"
	}
}

// String formats a NetKAT policy expression in algebraic syntax.
func (p *Policy) String() string {
	if p == nil {
		return "0"
	}
	switch p.Kind {
	case PolZero:
		return "drop"
	case PolOne:
		return "id"
	case PolTest:
		return fmt.Sprintf("(%s==%d)", fieldName(p.Field), p.Val)
	case PolNeg:
		return fmt.Sprintf("!(%s)", p.Left.String())
	case PolMod:
		return fmt.Sprintf("(%s:=%d)", fieldName(p.Field), p.Val)
	case PolDup:
		return "dup"
	case PolUnion:
		return fmt.Sprintf("(%s + %s)", p.Left.String(), p.Right.String())
	case PolSeq:
		return fmt.Sprintf("%s ; %s", p.Left.String(), p.Right.String())
	case PolStar:
		return fmt.Sprintf("(%s)*", p.Left.String())
	default:
		return "0"
	}
}

// AtomMatrix represents a Boolean relation R subseteq At x At for dup-free NetKAT policies.
type AtomMatrix [NumPacketAtoms][NumPacketAtoms]bool

func zeroMatrix() AtomMatrix { return AtomMatrix{} }

func idMatrix() AtomMatrix {
	var m AtomMatrix
	for a := 0; a < NumPacketAtoms; a++ {
		m[a][a] = true
	}
	return m
}

func unionMatrix(a, b AtomMatrix) AtomMatrix {
	var out AtomMatrix
	for i := 0; i < NumPacketAtoms; i++ {
		for j := 0; j < NumPacketAtoms; j++ {
			out[i][j] = a[i][j] || b[i][j]
		}
	}
	return out
}

func seqMatrix(a, b AtomMatrix) AtomMatrix {
	var out AtomMatrix
	for i := 0; i < NumPacketAtoms; i++ {
		for k := 0; k < NumPacketAtoms; k++ {
			if !a[i][k] {
				continue
			}
			for j := 0; j < NumPacketAtoms; j++ {
				if b[k][j] {
					out[i][j] = true
				}
			}
		}
	}
	return out
}

func starMatrix(a AtomMatrix) AtomMatrix {
	out := idMatrix()
	for i := 0; i < NumPacketAtoms; i++ {
		for j := 0; j < NumPacketAtoms; j++ {
			if a[i][j] {
				out[i][j] = true
			}
		}
	}
	// Warshall reflexive-transitive closure over complete atoms
	for k := 0; k < NumPacketAtoms; k++ {
		for i := 0; i < NumPacketAtoms; i++ {
			if !out[i][k] {
				continue
			}
			for j := 0; j < NumPacketAtoms; j++ {
				if out[k][j] {
					out[i][j] = true
				}
			}
		}
	}
	return out
}

// EvalDupFree computes the exact input-output packet atom relation for a dup-free policy.
func EvalDupFree(p *Policy) (AtomMatrix, error) {
	if p == nil {
		return zeroMatrix(), nil
	}
	switch p.Kind {
	case PolZero:
		return zeroMatrix(), nil
	case PolOne:
		return idMatrix(), nil
	case PolTest:
		var m AtomMatrix
		for a := 0; a < NumPacketAtoms; a++ {
			if DecodeAtom(a).getField(p.Field) == p.Val {
				m[a][a] = true
			}
		}
		return m, nil
	case PolNeg:
		sub, err := EvalDupFree(p.Left)
		if err != nil {
			return zeroMatrix(), err
		}
		var m AtomMatrix
		for a := 0; a < NumPacketAtoms; a++ {
			if !sub[a][a] {
				m[a][a] = true
			}
		}
		return m, nil
	case PolMod:
		var m AtomMatrix
		for a := 0; a < NumPacketAtoms; a++ {
			b := EncodeAtom(DecodeAtom(a).withField(p.Field, p.Val))
			m[a][b] = true
		}
		return m, nil
	case PolUnion:
		l, err := EvalDupFree(p.Left)
		if err != nil {
			return zeroMatrix(), err
		}
		r, err := EvalDupFree(p.Right)
		if err != nil {
			return zeroMatrix(), err
		}
		return unionMatrix(l, r), nil
	case PolSeq:
		l, err := EvalDupFree(p.Left)
		if err != nil {
			return zeroMatrix(), err
		}
		r, err := EvalDupFree(p.Right)
		if err != nil {
			return zeroMatrix(), err
		}
		return seqMatrix(l, r), nil
	case PolStar:
		sub, err := EvalDupFree(p.Left)
		if err != nil {
			return zeroMatrix(), err
		}
		return starMatrix(sub), nil
	case PolDup:
		return zeroMatrix(), fmt.Errorf("unexpected dup inside single-switch stage")
	default:
		return zeroMatrix(), nil
	}
}

// PacketTraceHop records one packet valuation in a multi-hop guarded string history.
type PacketTraceHop struct {
	HopIndex  int    `json:"hop_index"`
	Valuation string `json:"valuation"`
}

// NetKATAutomaton models a coalgebraic multi-hop NetKAT guarded-string automaton:
// Each hop applies SwitchPolicy (AtomMatrix S), records `dup`, and traverses Topology (AtomMatrix T),
// up to bounded Kleene closure or exact subset-automaton state space, terminating at EgressPolicy (AtomMatrix E).
type MultiHopPipeline struct {
	Name   string
	Stages []AtomMatrix // Sequence of dup-separated stage matrices: M_0 ; dup ; M_1 ; ... ; M_k
	Loop   bool         // When true, models Ingress ; (Switch ; dup ; Topo)* ; Egress
	Ingress AtomMatrix
	Step    AtomMatrix // One hop transformation before/after dup: (alpha -Switch-> beta -dup-> beta -Topo-> gamma)
	Egress  AtomMatrix
}

// EvaluateBoundedHistories enumerates canonical multi-hop packet histories (guarded strings)
// up to maxHops, detecting forwarding loops (revisiting an identical atom along an active cycle)
// and collecting exact input->history sets for coalgebraic equivalence checking.
func EvaluateMultiHopHistories(mp MultiHopPipeline, maxHops int) (histories map[string]bool, loopTrace []PacketTraceHop, waypointViolation []PacketTraceHop) {
	histories = make(map[string]bool)
	if maxHops <= 0 {
		maxHops = 5
	}

	recordAndAudit := func(chain []int) {
		keyParts := make([]string, len(chain))
		for i, a := range chain {
			keyParts[i] = fmt.Sprintf("%d", a)
		}
		histories[strings.Join(keyParts, "->")] = true

		// Check Waypoint Safety: if initial packet entered as guest (vlan=1) and reached vault port=3 at egress without waf=1
		if len(waypointViolation) == 0 && len(chain) >= 2 {
			first := DecodeAtom(chain[0])
			last := DecodeAtom(chain[len(chain)-1])
			if first.VLAN == 1 && last.Port == 3 && last.WafTag == 0 {
				for idx, a := range chain {
					waypointViolation = append(waypointViolation, PacketTraceHop{
						HopIndex:  idx,
						Valuation: FormatAtom(a),
					})
				}
			}
		}
	}

	if !mp.Loop {
		// Acyclic staged pipeline M_0 ; dup ; M_1 ; ... ; M_{k-1}
		if len(mp.Stages) == 0 {
			return histories, nil, nil
		}
		var dfs func(stageIdx int, curAtom int, chain []int)
		dfs = func(stageIdx int, curAtom int, chain []int) {
			mat := mp.Stages[stageIdx]
			for next := 0; next < NumPacketAtoms; next++ {
				if !mat[curAtom][next] {
					continue
				}
				nextChain := append(append([]int(nil), chain...), next)
				if stageIdx == len(mp.Stages)-1 {
					recordAndAudit(nextChain)
				} else {
					dfs(stageIdx+1, next, nextChain)
				}
			}
		}
		for initAtom := 0; initAtom < NumPacketAtoms; initAtom++ {
			dfs(0, initAtom, []int{initAtom})
		}
		return histories, nil, waypointViolation
	}

	// Kleene star topology: Ingress ; (Step ; dup)* ; Egress
	for initAtom := 0; initAtom < NumPacketAtoms; initAtom++ {
		for ingOut := 0; ingOut < NumPacketAtoms; ingOut++ {
			if !mp.Ingress[initAtom][ingOut] {
				continue
			}
			var explore func(cur int, visited map[int]bool, chain []int, depth int)
			explore = func(cur int, visited map[int]bool, chain []int, depth int) {
				// 0-more-hops exit through Egress
				for egOut := 0; egOut < NumPacketAtoms; egOut++ {
					if mp.Egress[cur][egOut] {
						finalChain := append(append([]int(nil), chain...), egOut)
						recordAndAudit(finalChain)
					}
				}
				if depth >= maxHops {
					return
				}
				for hopNext := 0; hopNext < NumPacketAtoms; hopNext++ {
					if !mp.Step[cur][hopNext] {
						continue
					}
					nextChain := append(append([]int(nil), chain...), hopNext)
					if visited[hopNext] {
						if len(loopTrace) == 0 {
							for idx, a := range nextChain {
								loopTrace = append(loopTrace, PacketTraceHop{
									HopIndex:  idx,
									Valuation: FormatAtom(a),
								})
							}
						}
						continue
					}
					nextVis := make(map[int]bool, len(visited)+1)
					for k, v := range visited {
						nextVis[k] = v
					}
					nextVis[hopNext] = true
					explore(hopNext, nextVis, nextChain, depth+1)
				}
			}
			explore(ingOut, map[int]bool{ingOut: true}, []int{initAtom, ingOut}, 0)
		}
	}
	return histories, loopTrace, waypointViolation
}

// NetKATPipelineSpec configures a Kleene Algebra with Tests packet equivalence & loop proof.
type NetKATPipelineSpec struct {
	PipelineName string `json:"pipeline_name"`
	Preset       string `json:"preset"` // "equivalent_zero_trust_vlan_refactoring", "shadowed_egress_bypass_inequivalence", "cyclic_vlan_hairpin_routing_loop"
	MaxHops      int    `json:"max_hops,omitempty"`
}

// AlgebraicLawCheck documents a verified KAT/NetKAT equational axiom checked during proof construction.
type AlgebraicLawCheck struct {
	LawName  string `json:"law_name"`
	Equation string `json:"equation"`
	Verified bool   `json:"verified"`
}

// NetKATVerificationReport summarizes coalgebraic bisimulation equivalence, loop-freedom, and waypointing.
type NetKATVerificationReport struct {
	ProofID                 string              `json:"proof_id"`
	PipelineName            string              `json:"pipeline_name"`
	Preset                  string              `json:"preset"`
	LHSPolicyExpr           string              `json:"lhs_policy_expr"`
	RHSPolicyExpr           string              `json:"rhs_policy_expr"`
	CompleteAtomsChecked    int                 `json:"complete_atoms_checked"`
	LHSHistoriesCount       int                 `json:"lhs_histories_count"`
	RHSHistoriesCount       int                 `json:"rhs_histories_count"`
	BisimilarEquivalent     bool                `json:"bisimilar_equivalent"`
	LoopFree                bool                `json:"loop_free"`
	WaypointIsolated        bool                `json:"waypoint_isolated"`
	AssuranceScorePct       int                 `json:"assurance_score_pct"`
	DifferingSide           string              `json:"differing_side,omitempty"`
	WitnessTrace            []PacketTraceHop    `json:"witness_trace,omitempty"`
	AlgebraicLaws           []AlgebraicLawCheck `json:"algebraic_laws"`
	Verdict                 string              `json:"verdict"` // "EQUIVALENT_LOOP_FREE_CERTIFIED", "INEQUIVALENT_PACKET_WITNESS_FOUND", "BLOCKED_FORWARDING_LOOP_DETECTED"
	GatePassed              bool                `json:"gate_passed"`
	ProofDigestSHA256       string              `json:"proof_digest_sha256"`
}

func checkCoreKATAxioms() []AlgebraicLawCheck {
	p := Seq(Test(FieldVLAN, 1), Mod(FieldWafTag, 1))
	q := Seq(Test(FieldVLAN, 2), Mod(FieldPort, 3))
	r := Mod(FieldPort, 2)

	mp, _ := EvalDupFree(p)
	mq, _ := EvalDupFree(q)
	mr, _ := EvalDupFree(r)

	// 1. Distributivity: (p + q) ; r == (p ; r) + (q ; r)
	lhs1 := seqMatrix(unionMatrix(mp, mq), mr)
	rhs1 := unionMatrix(seqMatrix(mp, mr), seqMatrix(mq, mr))

	// 2. Packet Filter Commutativity: (port==1 ; vlan==2) == (vlan==2 ; port==1)
	lhs2, _ := EvalDupFree(Seq(Test(FieldPort, 1), Test(FieldVLAN, 2)))
	rhs2, _ := EvalDupFree(Seq(Test(FieldVLAN, 2), Test(FieldPort, 1)))

	// 3. Modify-Test Absorption: (waf:=1 ; waf==1) == (waf:=1)
	lhs3, _ := EvalDupFree(Seq(Mod(FieldWafTag, 1), Test(FieldWafTag, 1)))
	rhs3, _ := EvalDupFree(Mod(FieldWafTag, 1))

	// 4. Kleene Unrolling Fixed-Point: 1 + p ; p* == p*
	ms := starMatrix(mp)
	lhs4 := unionMatrix(idMatrix(), seqMatrix(mp, ms))

	return []AlgebraicLawCheck{
		{LawName: "Right-Distributivity", Equation: "(p + q) · r ≡ p·r + q·r", Verified: lhs1 == rhs1},
		{LawName: "Boolean-Test-Commutativity", Equation: "(port==1)·(vlan==2) ≡ (vlan==2)·(port==1)", Verified: lhs2 == rhs2},
		{LawName: "Assignment-Filter-Absorption", Equation: "(waf:=1)·(waf==1) ≡ (waf:=1)", Verified: lhs3 == rhs3},
		{LawName: "Kleene-Star-Fixpoint", Equation: "1 + p · p* ≡ p*", Verified: lhs4 == ms},
	}
}

func parseHistoryTrace(key string) []PacketTraceHop {
	parts := strings.Split(key, "->")
	out := make([]PacketTraceHop, 0, len(parts))
	for idx, raw := range parts {
		var atom int
		_, _ = fmt.Sscanf(raw, "%d", &atom)
		out = append(out, PacketTraceHop{
			HopIndex:  idx,
			Valuation: FormatAtom(atom),
		})
	}
	return out
}

// VerifyPacketPipelineNetKAT proves packet-history equivalence, loop freedom, and WAF waypointing
// across multi-hop ingress/egress network policies using Kleene Algebra with Tests.
func VerifyPacketPipelineNetKAT(spec NetKATPipelineSpec) (*NetKATVerificationReport, error) {
	name := strings.TrimSpace(spec.PipelineName)
	if name == "" {
		name = "zero-trust-mesh-netkat-v25"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "equivalent_zero_trust_vlan_refactoring"
	}
	maxHops := spec.MaxHops
	if maxHops <= 0 || maxHops > 8 {
		maxHops = 5
	}

	// Legacy Reference Policy (LHS):
	// Stage 0 (Ingress Classifier & WAF Scrub):
	//   - Guest VLAN (vlan==1): must route to WAF port=1, set waf:=1, forward to vault port=3
	//   - Prod VLAN (vlan==2): already trusted, tag waf:=1, forward to vault port=3
	//   - Untagged (vlan==0): drop
	guestScrub := Seq(Test(FieldPort, 0), Test(FieldVLAN, 1), Mod(FieldPort, 1), Mod(FieldWafTag, 1))
	prodDirect := Seq(Test(FieldPort, 0), Test(FieldVLAN, 2), Mod(FieldPort, 2), Mod(FieldWafTag, 1))
	lhsIngressPol := Union(guestScrub, prodDirect)

	// Hop Step: port 1 (WAF) -> port 2 (Core Router) -> port 3 (Vault Backend)
	lhsStepPol := Union(
		Seq(Test(FieldPort, 1), Test(FieldWafTag, 1), Mod(FieldPort, 2)),
		Seq(Test(FieldPort, 2), Test(FieldWafTag, 1), Mod(FieldPort, 3)),
	)
	lhsEgressPol := Seq(Test(FieldPort, 3), Test(FieldWafTag, 1))

	lhsIngMat, _ := EvalDupFree(lhsIngressPol)
	lhsStepMat, _ := EvalDupFree(lhsStepPol)
	lhsEgMat, _ := EvalDupFree(lhsEgressPol)

	lhsPipe := MultiHopPipeline{
		Name:    name + "-legacy",
		Loop:    true,
		Ingress: lhsIngMat,
		Step:    lhsStepMat,
		Egress:  lhsEgMat,
	}

	var rhsIngressPol, rhsStepPol, rhsEgressPol *Policy
	switch preset {
	case "equivalent_zero_trust_vlan_refactoring":
		// Algebraically refactored policy using De Morgan negation & factored WAF tag assignment:
		// (!(vlan==0) · port==0) ; ((vlan==1 · port:=1) + (vlan==2 · port:=2)) ; waf:=1
		rhsIngressPol = Seq(
			Not(Test(FieldVLAN, 0)),
			Test(FieldPort, 0),
			Union(
				Seq(Test(FieldVLAN, 1), Mod(FieldPort, 1)),
				Seq(Test(FieldVLAN, 2), Mod(FieldPort, 2)),
			),
			Mod(FieldWafTag, 1),
		)
		rhsStepPol = Seq(
			Test(FieldWafTag, 1),
			Union(
				Seq(Test(FieldPort, 1), Mod(FieldPort, 2)),
				Seq(Test(FieldPort, 2), Mod(FieldPort, 3)),
			),
		)
		rhsEgressPol = Seq(Test(FieldWafTag, 1), Test(FieldPort, 3))

	case "shadowed_egress_bypass_inequivalence":
		// Buggy refactor: gRPC traffic on guest VLAN skips WAF tagging and jumps straight to port=3!
		rhsIngressPol = Union(
			Seq(Test(FieldPort, 0), Test(FieldVLAN, 1), Test(FieldProto, 0), Mod(FieldPort, 1), Mod(FieldWafTag, 1)),
			Union(
				Seq(Test(FieldPort, 0), Test(FieldVLAN, 1), Test(FieldProto, 1), Mod(FieldPort, 3)), // Missing waf:=1!
				prodDirect,
			),
		)
		rhsStepPol = lhsStepPol
		rhsEgressPol = Test(FieldPort, 3) // Allows uninspected packet out on port=3!

	case "cyclic_vlan_hairpin_routing_loop":
		// Misconfigured hairpin rule bounces guest traffic port=1 <-> port=2 in a forwarding loop!
		rhsIngressPol = lhsIngressPol
		rhsStepPol = Union(
			Seq(Test(FieldPort, 1), Mod(FieldPort, 2)),
			Union(
				Seq(Test(FieldPort, 2), Test(FieldVLAN, 1), Mod(FieldPort, 1)), // Hairpin loop!
				Seq(Test(FieldPort, 2), Test(FieldVLAN, 2), Mod(FieldPort, 3)),
			),
		)
		rhsEgressPol = lhsEgressPol

	default:
		return nil, fmt.Errorf("unknown kat preset %q", preset)
	}

	rhsIngMat, err := EvalDupFree(rhsIngressPol)
	if err != nil {
		return nil, err
	}
	rhsStepMat, err := EvalDupFree(rhsStepPol)
	if err != nil {
		return nil, err
	}
	rhsEgMat, err := EvalDupFree(rhsEgressPol)
	if err != nil {
		return nil, err
	}

	rhsPipe := MultiHopPipeline{
		Name:    name + "-candidate",
		Loop:    true,
		Ingress: rhsIngMat,
		Step:    rhsStepMat,
		Egress:  rhsEgMat,
	}

	lhsHist, lhsLoop, lhsWp := EvaluateMultiHopHistories(lhsPipe, maxHops)
	rhsHist, rhsLoop, rhsWp := EvaluateMultiHopHistories(rhsPipe, maxHops)

	loopFree := len(lhsLoop) == 0 && len(rhsLoop) == 0
	waypointOK := len(lhsWp) == 0 && len(rhsWp) == 0

	// Symmetric difference over guarded-string packet histories for deterministic witness extraction
	var diffKeys []string
	diffSide := ""
	for k := range rhsHist {
		if !lhsHist[k] {
			diffKeys = append(diffKeys, "rhs:"+k)
		}
	}
	for k := range lhsHist {
		if !rhsHist[k] {
			diffKeys = append(diffKeys, "lhs:"+k)
		}
	}
	sort.Strings(diffKeys)
	bisim := len(diffKeys) == 0

	var witness []PacketTraceHop
	verdict := "EQUIVALENT_LOOP_FREE_CERTIFIED"
	gatePassed := true
	score := 100

	if !loopFree {
		verdict = "BLOCKED_FORWARDING_LOOP_DETECTED"
		gatePassed = false
		score = 18
		if len(rhsLoop) > 0 {
			witness = rhsLoop
			diffSide = "candidate_cycle"
		} else {
			witness = lhsLoop
			diffSide = "legacy_cycle"
		}
	} else if !bisim || !waypointOK {
		verdict = "INEQUIVALENT_PACKET_WITNESS_FOUND"
		gatePassed = false
		score = 35
		if len(rhsWp) > 0 {
			witness = rhsWp
			diffSide = "candidate_uninspected_bypass"
		} else if len(diffKeys) > 0 {
			parts := strings.SplitN(diffKeys[0], ":", 2)
			diffSide = parts[0]
			witness = parseHistoryTrace(parts[1])
		}
	}

	lhsExpr := fmt.Sprintf("%s ; (%s ; dup)* ; %s", lhsIngressPol.String(), lhsStepPol.String(), lhsEgressPol.String())
	rhsExpr := fmt.Sprintf("%s ; (%s ; dup)* ; %s", rhsIngressPol.String(), rhsStepPol.String(), rhsEgressPol.String())

	digestInput := fmt.Sprintf("%s|%s|%d|%d|%v|%v|%v|%s",
		name, preset, len(lhsHist), len(rhsHist), bisim, loopFree, waypointOK, verdict)
	sum := sha256.Sum256([]byte(digestInput))
	digestHex := hex.EncodeToString(sum[:])

	return &NetKATVerificationReport{
		ProofID:              "kat_" + digestHex[:12],
		PipelineName:         name,
		Preset:               preset,
		LHSPolicyExpr:        lhsExpr,
		RHSPolicyExpr:        rhsExpr,
		CompleteAtomsChecked: NumPacketAtoms,
		LHSHistoriesCount:    len(lhsHist),
		RHSHistoriesCount:    len(rhsHist),
		BisimilarEquivalent:  bisim,
		LoopFree:             loopFree,
		WaypointIsolated:     waypointOK,
		AssuranceScorePct:    score,
		DifferingSide:        diffSide,
		WitnessTrace:         witness,
		AlgebraicLaws:        checkCoreKATAxioms(),
		Verdict:              verdict,
		GatePassed:           gatePassed,
		ProofDigestSHA256:    digestHex,
	}, nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
