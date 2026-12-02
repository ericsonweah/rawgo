package policy

// Origin: Native RawGo Cedar-style Entity-Hierarchy ABAC & Symbolic ROBDD Equivalence/Escalation Engine.
// Self-contained ROBDD implementation maintained natively inside primitives/policy (zero sibling imports).

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// 1. Cedar-Style `permit` / `forbid` Entity-Hierarchy ABAC Engine
// ============================================================================

// CedarEffect represents the authorization effect of a Cedar policy (`permit` or `forbid`).
type CedarEffect string

const (
	CedarPermit CedarEffect = "permit"
	CedarForbid CedarEffect = "forbid"
)

// CedarEntityUID uniquely identifies a typed entity in a Cedar hierarchy, e.g. `Group::"treasury-dealers"`.
type CedarEntityUID struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// NewCedarUID constructs a CedarEntityUID (`Type::"ID"`).
func NewCedarUID(entityType, id string) CedarEntityUID {
	return CedarEntityUID{
		Type: strings.TrimSpace(entityType),
		ID:   id,
	}
}

func (u CedarEntityUID) String() string {
	return fmt.Sprintf(`%s::%q`, u.Type, u.ID)
}

func (u CedarEntityUID) isZero() bool {
	return u.Type == "" && u.ID == ""
}

// CedarEntity represents a node in the entity DAG with parent memberships and structured attributes.
type CedarEntity struct {
	UID        CedarEntityUID    `json:"uid"`
	Parents    []CedarEntityUID  `json:"parents,omitempty"`
	Attributes map[string]any    `json:"attributes,omitempty"`
}

// CedarAttrRef references a dynamic attribute on `"principal"`, `"resource"`, or `"context"` for right-hand comparisons.
type CedarAttrRef struct {
	Target    string `json:"target"`    // "principal", "resource", "context"
	Attribute string `json:"attribute"` // attribute key
}

// CedarCondition represents an atomic guard expression inside a policy's `when` or `unless` clause.
// Supported operators (`Op`): `"=="`, `"!="`, `"<"`, `"<="`, `">"`, `">="`, `"contains"`, `"has"`.
type CedarCondition struct {
	Target    string `json:"target"`    // "principal", "resource", "context"
	Attribute string `json:"attribute"` // attribute name
	Op        string `json:"op"`        // "==", "!=", "<", "<=", ">", ">=", "contains", "has"
	Value     any    `json:"value,omitempty"`
}

// CedarPolicy defines a Cedar-style `permit` or `forbid` rule over principal, action, resource scopes,
// and `when` / `unless` attribute guard clauses.
type CedarPolicy struct {
	ID          string           `json:"id"`
	Description string           `json:"description,omitempty"`
	Effect      CedarEffect      `json:"effect"`
	PrincipalEq *CedarEntityUID  `json:"principal_eq,omitempty"`
	PrincipalIn *CedarEntityUID  `json:"principal_in,omitempty"`
	PrincipalIs string           `json:"principal_is,omitempty"`
	ActionEq    *CedarEntityUID  `json:"action_eq,omitempty"`
	ActionIn    []CedarEntityUID `json:"action_in,omitempty"`
	ResourceEq  *CedarEntityUID  `json:"resource_eq,omitempty"`
	ResourceIn  *CedarEntityUID  `json:"resource_in,omitempty"`
	ResourceIs  string           `json:"resource_is,omitempty"`
	When        []CedarCondition `json:"when,omitempty"`
	Unless      []CedarCondition `json:"unless,omitempty"`
}

// CedarPolicySet groups Cedar policies evaluated under default-deny and explicit forbid-overrides-permit semantics.
type CedarPolicySet struct {
	Policies []CedarPolicy `json:"policies"`
}

// CedarRequest supplies the `(principal, action, resource, context)` tuple for authorization evaluation.
type CedarRequest struct {
	Principal CedarEntityUID `json:"principal"`
	Action    CedarEntityUID `json:"action"`
	Resource  CedarEntityUID `json:"resource"`
	Context   map[string]any `json:"context,omitempty"`
}

// CedarDecision reports the authorization decision, determining policy IDs, and evaluation diagnostics.
type CedarDecision struct {
	Allowed              bool     `json:"allowed"`
	ExplicitlyForbidden  bool     `json:"explicitly_forbidden"`
	DeterminingPolicyIDs []string `json:"determining_policy_ids,omitempty"`
	Diagnostics          []string `json:"diagnostics,omitempty"`
}

type cedarHierarchyIndex struct {
	entities  map[CedarEntityUID]CedarEntity
	ancestors map[CedarEntityUID]map[CedarEntityUID]bool // reflexive + transitive `in` closure
}

func buildCedarHierarchyIndex(entities []CedarEntity) *cedarHierarchyIndex {
	idx := &cedarHierarchyIndex{
		entities:  make(map[CedarEntityUID]CedarEntity, len(entities)),
		ancestors: make(map[CedarEntityUID]map[CedarEntityUID]bool, len(entities)),
	}
	for _, e := range entities {
		idx.entities[e.UID] = e
	}
	var computeAncestors func(u CedarEntityUID, visiting map[CedarEntityUID]bool) map[CedarEntityUID]bool
	computeAncestors = func(u CedarEntityUID, visiting map[CedarEntityUID]bool) map[CedarEntityUID]bool {
		if memo, ok := idx.ancestors[u]; ok {
			return memo
		}
		res := map[CedarEntityUID]bool{u: true}
		if visiting[u] {
			return res
		}
		visiting[u] = true
		if ent, ok := idx.entities[u]; ok {
			for _, p := range ent.Parents {
				res[p] = true
				for anc := range computeAncestors(p, visiting) {
					res[anc] = true
				}
			}
		}
		delete(visiting, u)
		idx.ancestors[u] = res
		return res
	}
	for _, e := range entities {
		computeAncestors(e.UID, make(map[CedarEntityUID]bool))
	}
	return idx
}

func (idx *cedarHierarchyIndex) isIn(member, ancestor CedarEntityUID) bool {
	if member == ancestor {
		return true
	}
	if ancMap, ok := idx.ancestors[member]; ok {
		return ancMap[ancestor]
	}
	if ent, ok := idx.entities[member]; ok {
		visited := map[CedarEntityUID]bool{member: true}
		queue := append([]CedarEntityUID(nil), ent.Parents...)
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if cur == ancestor {
				return true
			}
			if visited[cur] {
				continue
			}
			visited[cur] = true
			if pe, exists := idx.entities[cur]; exists {
				queue = append(queue, pe.Parents...)
			}
		}
	}
	return false
}

func (idx *cedarHierarchyIndex) lookupAttr(target string, attr string, req CedarRequest) (any, bool) {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "principal":
		if ent, ok := idx.entities[req.Principal]; ok && ent.Attributes != nil {
			v, exists := ent.Attributes[attr]
			return v, exists
		}
		return nil, false
	case "resource":
		if ent, ok := idx.entities[req.Resource]; ok && ent.Attributes != nil {
			v, exists := ent.Attributes[attr]
			return v, exists
		}
		return nil, false
	case "context", "":
		if req.Context == nil {
			return nil, false
		}
		v, exists := req.Context[attr]
		return v, exists
	default:
		return nil, false
	}
}

func cedarToFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float32:
		return float64(n), true
	case float64:
		return n, true
	default:
		return 0, false
	}
}

func cedarValuesEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if lf, ok1 := cedarToFloat64(a); ok1 {
		if rf, ok2 := cedarToFloat64(b); ok2 {
			return lf == rf
		}
		return false
	}
	if _, ok2 := cedarToFloat64(b); ok2 {
		return false
	}
	switch av := a.(type) {
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case CedarEntityUID:
		bv, ok := b.(CedarEntityUID)
		return ok && av == bv
	case []string:
		bv, ok := b.([]string)
		return ok && slices.Equal(av, bv)
	case []int:
		bv, ok := b.([]int)
		return ok && slices.Equal(av, bv)
	case []int64:
		bv, ok := b.([]int64)
		return ok && slices.Equal(av, bv)
	case []float64:
		bv, ok := b.([]float64)
		return ok && slices.Equal(av, bv)
	case []bool:
		bv, ok := b.([]bool)
		return ok && slices.Equal(av, bv)
	case []CedarEntityUID:
		bv, ok := b.([]CedarEntityUID)
		return ok && slices.Equal(av, bv)
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !cedarValuesEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	default:
		return fmt.Sprintf("%T:%v", a, a) == fmt.Sprintf("%T:%v", b, b)
	}
}

type cedarDiagKind uint8

const (
	cedarDiagNone cedarDiagKind = iota
	cedarDiagTypeMismatch
	cedarDiagContainsType
	cedarDiagUnsupportedOp
)

type cedarDiag struct {
	kind  cedarDiagKind
	op    string
	left  any
	right any
}

func (d cedarDiag) format() string {
	switch d.kind {
	case cedarDiagTypeMismatch:
		return fmt.Sprintf("type mismatch for %q on (%T, %T)", d.op, d.left, d.right)
	case cedarDiagContainsType:
		return fmt.Sprintf("contains requires slice or string, got %T", d.left)
	case cedarDiagUnsupportedOp:
		return fmt.Sprintf("unsupported condition operator %q", d.op)
	default:
		return ""
	}
}

func evalCedarValuesFast(left any, op string, right any) (bool, cedarDiag) {
	switch op {
	case "==":
		return cedarValuesEqual(left, right), cedarDiag{}
	case "!=":
		return !cedarValuesEqual(left, right), cedarDiag{}
	case "<", "<=", ">", ">=":
		lf, ok1 := cedarToFloat64(left)
		rf, ok2 := cedarToFloat64(right)
		if ok1 && ok2 {
			switch op {
			case "<":
				return lf < rf, cedarDiag{}
			case "<=":
				return lf <= rf, cedarDiag{}
			case ">":
				return lf > rf, cedarDiag{}
			case ">=":
				return lf >= rf, cedarDiag{}
			}
		}
		ls, oks1 := left.(string)
		rs, oks2 := right.(string)
		if oks1 && oks2 {
			switch op {
			case "<":
				return ls < rs, cedarDiag{}
			case "<=":
				return ls <= rs, cedarDiag{}
			case ">":
				return ls > rs, cedarDiag{}
			case ">=":
				return ls >= rs, cedarDiag{}
			}
		}
		return false, cedarDiag{kind: cedarDiagTypeMismatch, op: op, left: left, right: right}
	case "contains":
		switch coll := left.(type) {
		case []string:
			if ws, ok := right.(string); ok {
				return slices.Contains(coll, ws), cedarDiag{}
			}
			return slices.Contains(coll, fmt.Sprint(right)), cedarDiag{}
		case []any:
			for _, item := range coll {
				if cedarValuesEqual(item, right) {
					return true, cedarDiag{}
				}
			}
			return false, cedarDiag{}
		case string:
			if ws, ok := right.(string); ok {
				return strings.Contains(coll, ws), cedarDiag{}
			}
			return strings.Contains(coll, fmt.Sprint(right)), cedarDiag{}
		default:
			return false, cedarDiag{kind: cedarDiagContainsType, left: left}
		}
	default:
		return false, cedarDiag{kind: cedarDiagUnsupportedOp, op: op}
	}
}

func evalCedarValuesOp(left any, op string, right any) (bool, string) {
	ok, d := evalCedarValuesFast(left, op, right)
	if d.kind == cedarDiagNone {
		return ok, ""
	}
	return ok, d.format()
}

func evalCedarCondition(idx *cedarHierarchyIndex, cond CedarCondition, req CedarRequest) (bool, string) {
	op := strings.TrimSpace(cond.Op)
	if op == "has" {
		_, exists := idx.lookupAttr(cond.Target, cond.Attribute, req)
		if wantBool, ok := cond.Value.(bool); ok {
			return exists == wantBool, ""
		}
		return exists, ""
	}

	lhs, exists := idx.lookupAttr(cond.Target, cond.Attribute, req)
	if !exists {
		return false, ""
	}

	rhs := cond.Value
	if ref, isRef := cond.Value.(CedarAttrRef); isRef {
		rv, rExists := idx.lookupAttr(ref.Target, ref.Attribute, req)
		if !rExists {
			return false, ""
		}
		rhs = rv
	}
	return evalCedarValuesOp(lhs, op, rhs)
}

type cedarEntityGraph struct {
	entities []CedarEntity
	byUID    map[CedarEntityUID]int
	pIdx     int // cached index of req.Principal (-1 = absent, -2 = uncomputed)
	rIdx     int // cached index of req.Resource (-1 = absent, -2 = uncomputed)
}

func newCedarEntityGraph(entities []CedarEntity) cedarEntityGraph {
	g := cedarEntityGraph{
		entities: entities,
		pIdx:     -2,
		rIdx:     -2,
	}
	if len(entities) > 64 {
		m := make(map[CedarEntityUID]int, len(entities))
		for i := range entities {
			m[entities[i].UID] = i
		}
		g.byUID = m
	}
	return g
}

func (g *cedarEntityGraph) findIndex(uid CedarEntityUID) int {
	if g.byUID != nil {
		if idx, ok := g.byUID[uid]; ok {
			return idx
		}
		return -1
	}
	for i := len(g.entities) - 1; i >= 0; i-- {
		if g.entities[i].UID == uid {
			return i
		}
	}
	return -1
}

func (g *cedarEntityGraph) isIn(member, ancestor CedarEntityUID) bool {
	if member == ancestor {
		return true
	}
	startIdx := g.findIndex(member)
	if startIdx < 0 {
		return false
	}
	parents := g.entities[startIdx].Parents
	if len(parents) == 0 {
		return false
	}

	var visitedBuf [16]CedarEntityUID
	var queueBuf [16]CedarEntityUID
	visited := visitedBuf[:0]
	queue := queueBuf[:0]
	var visitedMap map[CedarEntityUID]bool

	markVisited := func(u CedarEntityUID) bool {
		if visitedMap != nil {
			if visitedMap[u] {
				return false
			}
			visitedMap[u] = true
			return true
		}
		for i := 0; i < len(visited); i++ {
			if visited[i] == u {
				return false
			}
		}
		if len(visited) < cap(visited) {
			visited = append(visited, u)
			return true
		}
		visitedMap = make(map[CedarEntityUID]bool, 32)
		for _, ex := range visited {
			visitedMap[ex] = true
		}
		visitedMap[u] = true
		return true
	}

	markVisited(member)
	for _, p := range parents {
		if p == ancestor {
			return true
		}
		if markVisited(p) {
			queue = append(queue, p)
		}
	}

	qHead := 0
	for qHead < len(queue) {
		cur := queue[qHead]
		qHead++
		cIdx := g.findIndex(cur)
		if cIdx < 0 {
			continue
		}
		for _, p := range g.entities[cIdx].Parents {
			if p == ancestor {
				return true
			}
			if markVisited(p) {
				queue = append(queue, p)
			}
		}
	}
	return false
}

func cedarTargetKind(target string) byte {
	switch target {
	case "principal", "Principal", "PRINCIPAL":
		return 'p'
	case "resource", "Resource", "RESOURCE":
		return 'r'
	case "context", "Context", "CONTEXT", "":
		return 'c'
	default:
		switch strings.ToLower(strings.TrimSpace(target)) {
		case "principal":
			return 'p'
		case "resource":
			return 'r'
		case "context", "":
			return 'c'
		default:
			return 0
		}
	}
}

func (g *cedarEntityGraph) lookupAttr(target string, attr string, req *CedarRequest) (any, bool) {
	switch cedarTargetKind(target) {
	case 'p':
		if g.pIdx == -2 {
			g.pIdx = g.findIndex(req.Principal)
		}
		if g.pIdx >= 0 && g.entities[g.pIdx].Attributes != nil {
			v, exists := g.entities[g.pIdx].Attributes[attr]
			return v, exists
		}
		return nil, false
	case 'r':
		if g.rIdx == -2 {
			g.rIdx = g.findIndex(req.Resource)
		}
		if g.rIdx >= 0 && g.entities[g.rIdx].Attributes != nil {
			v, exists := g.entities[g.rIdx].Attributes[attr]
			return v, exists
		}
		return nil, false
	case 'c':
		if req.Context == nil {
			return nil, false
		}
		v, exists := req.Context[attr]
		return v, exists
	default:
		return nil, false
	}
}

func evalCedarConditionGraph(g *cedarEntityGraph, cond *CedarCondition, req *CedarRequest) (bool, cedarDiag) {
	op := cond.Op
	if len(op) > 0 && (op[0] == ' ' || op[len(op)-1] == ' ') {
		op = strings.TrimSpace(op)
	}
	if op == "has" {
		_, exists := g.lookupAttr(cond.Target, cond.Attribute, req)
		if wantBool, ok := cond.Value.(bool); ok {
			return exists == wantBool, cedarDiag{}
		}
		return exists, cedarDiag{}
	}

	lhs, exists := g.lookupAttr(cond.Target, cond.Attribute, req)
	if !exists {
		return false, cedarDiag{}
	}

	rhs := cond.Value
	if ref, isRef := cond.Value.(CedarAttrRef); isRef {
		rv, rExists := g.lookupAttr(ref.Target, ref.Attribute, req)
		if !rExists {
			return false, cedarDiag{}
		}
		rhs = rv
	}
	return evalCedarValuesFast(lhs, op, rhs)
}

func matchesCedarScopeGraph(g *cedarEntityGraph, p *CedarPolicy, req *CedarRequest) bool {
	if p.PrincipalIs != "" && req.Principal.Type != p.PrincipalIs {
		return false
	}
	if p.PrincipalEq != nil && req.Principal != *p.PrincipalEq {
		return false
	}
	if p.PrincipalIn != nil && !g.isIn(req.Principal, *p.PrincipalIn) {
		return false
	}

	if p.ActionEq != nil && req.Action != *p.ActionEq {
		return false
	}
	if len(p.ActionIn) > 0 {
		matchedAction := false
		for _, cand := range p.ActionIn {
			if g.isIn(req.Action, cand) {
				matchedAction = true
				break
			}
		}
		if !matchedAction {
			return false
		}
	}

	if p.ResourceIs != "" && req.Resource.Type != p.ResourceIs {
		return false
	}
	if p.ResourceEq != nil && req.Resource != *p.ResourceEq {
		return false
	}
	if p.ResourceIn != nil && !g.isIn(req.Resource, *p.ResourceIn) {
		return false
	}
	return true
}

func resolveCedarPolicyID(id string, idx int) string {
	if id != "" {
		return id
	}
	return "policy_" + strconv.Itoa(idx)
}

// EvaluateCedar evaluates a CedarRequest against a CedarPolicySet and entity hierarchy DAG.
// Semantics:
//   - Transitive `in` hierarchy over principal, action, and resource DAGs
//   - Default-deny when zero `permit` policies match
//   - Explicit `forbid`-overrides-`permit` whenever any `forbid` policy matches
func EvaluateCedar(ps CedarPolicySet, entities []CedarEntity, req CedarRequest) CedarDecision {
	g := newCedarEntityGraph(entities)
	var permits []string
	var forbids []string
	var diags []string

	for i := range ps.Policies {
		pol := &ps.Policies[i]
		if !matchesCedarScopeGraph(&g, pol, &req) {
			continue
		}

		whenOK := true
		for wi := range pol.When {
			ok, d := evalCedarConditionGraph(&g, &pol.When[wi], &req)
			if d.kind != cedarDiagNone {
				diags = append(diags, resolveCedarPolicyID(pol.ID, i)+": "+d.format())
			}
			if !ok {
				whenOK = false
				break
			}
		}
		if !whenOK {
			continue
		}

		unlessTriggered := false
		for ui := range pol.Unless {
			ok, d := evalCedarConditionGraph(&g, &pol.Unless[ui], &req)
			if d.kind != cedarDiagNone {
				diags = append(diags, resolveCedarPolicyID(pol.ID, i)+": "+d.format())
			}
			if ok {
				unlessTriggered = true
				break
			}
		}
		if unlessTriggered {
			continue
		}

		if pol.Effect == CedarForbid {
			forbids = append(forbids, resolveCedarPolicyID(pol.ID, i))
		} else if pol.Effect == CedarPermit {
			permits = append(permits, resolveCedarPolicyID(pol.ID, i))
		}
	}

	if len(forbids) > 0 {
		if len(permits) > 0 {
			diags = append(diags, fmt.Sprintf("forbid policies %v overrode permit policies %v", forbids, permits))
		}
		return CedarDecision{
			Allowed:              false,
			ExplicitlyForbidden:  true,
			DeterminingPolicyIDs: forbids,
			Diagnostics:          diags,
		}
	}
	if len(permits) > 0 {
		return CedarDecision{
			Allowed:              true,
			ExplicitlyForbidden:  false,
			DeterminingPolicyIDs: permits,
			Diagnostics:          diags,
		}
	}
	diags = append(diags, "default deny: no permit policy matched")
	return CedarDecision{
		Allowed:     false,
		Diagnostics: diags,
	}
}

// ============================================================================
// 2. Native Canonical ROBDD Compiler & Symbolic Cedar Policy Diff / Escalation
// ============================================================================

type policyBDDNode struct {
	v    int
	low  int
	high int
}

type policyBDDKey struct {
	v    int
	low  int
	high int
}

type policyITEKey struct {
	f, g, h int
}

type policyROBDD struct {
	nodes  []policyBDDNode
	unique map[policyBDDKey]int
	memo   map[policyITEKey]int
}

const (
	pBDDFalse = 0
	pBDDTrue  = 1
)

func newPolicyROBDD() *policyROBDD {
	return &policyROBDD{
		nodes: []policyBDDNode{
			{v: -1, low: 0, high: 0},
			{v: -1, low: 1, high: 1},
		},
		unique: make(map[policyBDDKey]int, 256),
		memo:   make(map[policyITEKey]int, 512),
	}
}

func (b *policyROBDD) mk(v, low, high int) int {
	if low == high {
		return low
	}
	k := policyBDDKey{v: v, low: low, high: high}
	if id, ok := b.unique[k]; ok {
		return id
	}
	id := len(b.nodes)
	b.nodes = append(b.nodes, policyBDDNode{v: v, low: low, high: high})
	b.unique[k] = id
	return id
}

func (b *policyROBDD) varNode(v int) int {
	return b.mk(v, pBDDFalse, pBDDTrue)
}

func (b *policyROBDD) topVar(f, g, h int) int {
	best := int(^uint(0) >> 1)
	for _, u := range [3]int{f, g, h} {
		if u > pBDDTrue && b.nodes[u].v < best {
			best = b.nodes[u].v
		}
	}
	return best
}

func (b *policyROBDD) cofactors(u, v int) (int, int) {
	if u <= pBDDTrue || b.nodes[u].v != v {
		return u, u
	}
	return b.nodes[u].low, b.nodes[u].high
}

func (b *policyROBDD) ite(f, g, h int) int {
	if f == pBDDTrue {
		return g
	}
	if f == pBDDFalse {
		return h
	}
	if g == h {
		return g
	}
	if g == pBDDTrue && h == pBDDFalse {
		return f
	}
	k := policyITEKey{f: f, g: g, h: h}
	if id, ok := b.memo[k]; ok {
		return id
	}
	v := b.topVar(f, g, h)
	f0, f1 := b.cofactors(f, v)
	g0, g1 := b.cofactors(g, v)
	h0, h1 := b.cofactors(h, v)
	res := b.mk(v, b.ite(f0, g0, h0), b.ite(f1, g1, h1))
	b.memo[k] = res
	return res
}

func (b *policyROBDD) not(u int) int    { return b.ite(u, pBDDFalse, pBDDTrue) }
func (b *policyROBDD) and(u, v int) int { return b.ite(u, v, pBDDFalse) }
func (b *policyROBDD) or(u, v int) int  { return b.ite(u, pBDDTrue, v) }

func (b *policyROBDD) satCount(u, numVars int) uint64 {
	if u == pBDDFalse {
		return 0
	}
	if u == pBDDTrue {
		if numVars <= 0 {
			return 1
		}
		return uint64(1) << uint(numVars)
	}
	memo := make(map[int]uint64)
	var count func(id int) uint64
	count = func(id int) uint64 {
		if id == pBDDFalse {
			return 0
		}
		if id == pBDDTrue {
			return 1
		}
		if c, ok := memo[id]; ok {
			return c
		}
		n := b.nodes[id]
		lv := numVars
		if n.low > pBDDTrue {
			lv = b.nodes[n.low].v
		}
		hv := numVars
		if n.high > pBDDTrue {
			hv = b.nodes[n.high].v
		}
		res := (uint64(1)<<uint(lv-n.v-1))*count(n.low) + (uint64(1)<<uint(hv-n.v-1))*count(n.high)
		memo[id] = res
		return res
	}
	return (uint64(1) << uint(b.nodes[u].v)) * count(u)
}

func (b *policyROBDD) anySat(u, numVars int) (map[int]bool, bool) {
	if u == pBDDFalse {
		return nil, false
	}
	asgn := make(map[int]bool, numVars)
	cur := u
	for cur > pBDDTrue {
		n := b.nodes[cur]
		if n.low != pBDDFalse {
			asgn[n.v] = false
			cur = n.low
		} else {
			asgn[n.v] = true
			cur = n.high
		}
	}
	return asgn, true
}

// EscalationWitness describes a concrete counterexample request witnessing a semantic difference
// between two CedarPolicySets (`NewlyPermitted` privilege escalation or `NewlyRevoked` regression),
// cross-verified against EvaluateCedar.
type EscalationWitness struct {
	Kind                   string         `json:"kind"` // "newly_permitted" or "newly_revoked"
	Request                CedarRequest   `json:"request"`
	OldAllowed             bool           `json:"old_allowed"`
	NewAllowed             bool           `json:"new_allowed"`
	OldDeterminingPolicies []string       `json:"old_determining_policies,omitempty"`
	NewDeterminingPolicies []string       `json:"new_determining_policies,omitempty"`
	CrossVerified          bool           `json:"cross_verified"`
}

// PolicyDiffReport summarizes canonical ROBDD equivalence proving and privilege-escalation witness synthesis.
type PolicyDiffReport struct {
	Equivalent          bool                `json:"equivalent"`
	OldRootNode         int                 `json:"old_root_node"`
	NewRootNode         int                 `json:"new_root_node"`
	ROBDDNodeCount      int                 `json:"robdd_node_count"`
	NumBooleanVars      int                 `json:"num_boolean_vars"`
	NewlyPermittedCount uint64              `json:"newly_permitted_count"`
	NewlyRevokedCount   uint64              `json:"newly_revoked_count"`
	NewlyPermitted      []EscalationWitness `json:"newly_permitted,omitempty"`
	NewlyRevoked        []EscalationWitness `json:"newly_revoked,omitempty"`
	CrossVerified       bool                `json:"cross_verified"`
}

type symbolicFiniteSlot struct {
	bitVars []int
	size    int
}

func allocFiniteSlot(bdd *policyROBDD, nextVar *int, size int) (symbolicFiniteSlot, int) {
	if size <= 1 {
		v := *nextVar
		*nextVar++
		// Single valid index 0 -> bit must be false
		return symbolicFiniteSlot{bitVars: []int{v}, size: 1}, bdd.not(bdd.varNode(v))
	}
	bits := 0
	for (1 << bits) < size {
		bits++
	}
	vars := make([]int, bits)
	for i := 0; i < bits; i++ {
		vars[i] = *nextVar
		*nextVar++
	}
	slot := symbolicFiniteSlot{bitVars: vars, size: size}
	dom := pBDDFalse
	for idx := 0; idx < size; idx++ {
		dom = bdd.or(dom, slot.cubeForIndex(bdd, idx))
	}
	return slot, dom
}

func (s symbolicFiniteSlot) cubeForIndex(bdd *policyROBDD, idx int) int {
	cube := pBDDTrue
	for bIdx, v := range s.bitVars {
		vn := bdd.varNode(v)
		if ((idx >> bIdx) & 1) == 1 {
			cube = bdd.and(cube, vn)
		} else {
			cube = bdd.and(cube, bdd.not(vn))
		}
	}
	return cube
}

func (s symbolicFiniteSlot) decodeIndex(asgn map[int]bool) int {
	idx := 0
	for bIdx, v := range s.bitVars {
		if asgn[v] {
			idx |= (1 << bIdx)
		}
	}
	if idx >= s.size {
		return 0
	}
	return idx
}

type contextAttrModel struct {
	name          string
	isContainsSet bool
	presentVar    int
	elemNames     []string
	elemVars      []int

	// For scalar finite-partitioned attributes (index 0 = absent sentinel)
	slot   symbolicFiniteSlot
	values []any // values[0] == nil (absent), values[1..] == concrete values
}

type cedarSymbolicUniverse struct {
	bdd            *policyROBDD
	idx            *cedarHierarchyIndex
	principals     []CedarEntityUID
	actions        []CedarEntityUID
	resources      []CedarEntityUID
	principalSlot  symbolicFiniteSlot
	actionSlot     symbolicFiniteSlot
	resourceSlot   symbolicFiniteSlot
	contextAttrs   map[string]*contextAttrModel
	contextOrder   []string
	domainValidBDD int
	totalVars      int
}

func sortDedupeUIDs(uids []CedarEntityUID) []CedarEntityUID {
	seen := make(map[CedarEntityUID]bool, len(uids))
	out := make([]CedarEntityUID, 0, len(uids))
	for _, u := range uids {
		if u.isZero() || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func buildCedarSymbolicUniverse(oldSet, newSet CedarPolicySet, entities []CedarEntity) *cedarSymbolicUniverse {
	bdd := newPolicyROBDD()
	idx := buildCedarHierarchyIndex(entities)

	var pUIDs, aUIDs, rUIDs []CedarEntityUID
	pTypes := make(map[string]bool)
	rTypes := make(map[string]bool)

	for _, e := range entities {
		if strings.EqualFold(e.UID.Type, "Action") {
			aUIDs = append(aUIDs, e.UID)
		} else {
			pUIDs = append(pUIDs, e.UID)
			rUIDs = append(rUIDs, e.UID)
		}
	}

	allPolicies := append(append([]CedarPolicy(nil), oldSet.Policies...), newSet.Policies...)
	ctxConds := make(map[string][]CedarCondition)

	recordCond := func(c CedarCondition) {
		tgt := strings.ToLower(strings.TrimSpace(c.Target))
		if tgt == "" || tgt == "context" {
			ctxConds[c.Attribute] = append(ctxConds[c.Attribute], c)
		}
		if ref, ok := c.Value.(CedarAttrRef); ok {
			rt := strings.ToLower(strings.TrimSpace(ref.Target))
			if rt == "" || rt == "context" {
				ctxConds[ref.Attribute] = append(ctxConds[ref.Attribute], CedarCondition{
					Target:    "context",
					Attribute: ref.Attribute,
					Op:        c.Op,
				})
			}
		}
	}

	for _, pol := range allPolicies {
		if pol.PrincipalEq != nil {
			pUIDs = append(pUIDs, *pol.PrincipalEq)
		}
		if pol.PrincipalIn != nil {
			pUIDs = append(pUIDs, *pol.PrincipalIn)
		}
		if pol.PrincipalIs != "" {
			pTypes[pol.PrincipalIs] = true
		}
		if pol.ActionEq != nil {
			aUIDs = append(aUIDs, *pol.ActionEq)
		}
		for _, au := range pol.ActionIn {
			aUIDs = append(aUIDs, au)
		}
		if pol.ResourceEq != nil {
			rUIDs = append(rUIDs, *pol.ResourceEq)
		}
		if pol.ResourceIn != nil {
			rUIDs = append(rUIDs, *pol.ResourceIn)
		}
		if pol.ResourceIs != "" {
			rTypes[pol.ResourceIs] = true
		}
		for _, w := range pol.When {
			recordCond(w)
		}
		for _, u := range pol.Unless {
			recordCond(u)
		}
	}

	pUIDs = append(pUIDs, NewCedarUID("User", "__unmatched_principal__"))
	for pt := range pTypes {
		pUIDs = append(pUIDs, NewCedarUID(pt, "__synthetic_"+pt+"__"))
	}
	aUIDs = append(aUIDs, NewCedarUID("Action", "__unmatched_action__"))
	rUIDs = append(rUIDs, NewCedarUID("Resource", "__unmatched_resource__"))
	for rt := range rTypes {
		rUIDs = append(rUIDs, NewCedarUID(rt, "__synthetic_"+rt+"__"))
	}

	pUIDs = sortDedupeUIDs(pUIDs)
	aUIDs = sortDedupeUIDs(aUIDs)
	rUIDs = sortDedupeUIDs(rUIDs)

	nextVar := 0
	pSlot, pDom := allocFiniteSlot(bdd, &nextVar, len(pUIDs))
	aSlot, aDom := allocFiniteSlot(bdd, &nextVar, len(aUIDs))
	rSlot, rDom := allocFiniteSlot(bdd, &nextVar, len(rUIDs))
	domainValid := bdd.and(pDom, bdd.and(aDom, rDom))

	var ctxNames []string
	for k := range ctxConds {
		ctxNames = append(ctxNames, k)
	}
	sort.Strings(ctxNames)

	ctxModels := make(map[string]*contextAttrModel, len(ctxNames))
	for _, name := range ctxNames {
		conds := ctxConds[name]
		usesContains := false
		isNumeric := false
		isBool := false
		var nums []float64
		var strs []string
		var elems []string

		for _, c := range conds {
			if c.Op == "contains" {
				usesContains = true
				elems = append(elems, fmt.Sprint(c.Value))
				continue
			}
			if c.Op == "has" || c.Value == nil {
				continue
			}
			if _, isRef := c.Value.(CedarAttrRef); isRef {
				// Collect entity attribute constants of same type for exact cross-attribute partitioning
				for _, e := range entities {
					for _, av := range e.Attributes {
						if nf, ok := cedarToFloat64(av); ok {
							isNumeric = true
							nums = append(nums, nf)
						} else if sv, ok := av.(string); ok {
							strs = append(strs, sv)
						}
					}
				}
				continue
			}
			if nf, ok := cedarToFloat64(c.Value); ok {
				isNumeric = true
				nums = append(nums, nf)
			} else if _, ok := c.Value.(bool); ok {
				isBool = true
			} else if sv, ok := c.Value.(string); ok {
				strs = append(strs, sv)
			}
		}

		if usesContains {
			slices.Sort(elems)
			elems = slices.Compact(elems)
			presVar := nextVar
			nextVar++
			eVars := make([]int, len(elems))
			for i := range elems {
				eVars[i] = nextVar
				nextVar++
			}
			ctxModels[name] = &contextAttrModel{
				name:          name,
				isContainsSet: true,
				presentVar:    presVar,
				elemNames:     elems,
				elemVars:      eVars,
			}
			continue
		}

		vals := []any{nil} // index 0 = absent attribute
		if isNumeric {
			sort.Float64s(nums)
			var uniqNums []float64
			for _, v := range nums {
				if len(uniqNums) == 0 || math.Abs(v-uniqNums[len(uniqNums)-1]) > 1e-12 {
					uniqNums = append(uniqNums, v)
				}
			}
			if len(uniqNums) == 0 {
				vals = append(vals, float64(0))
			} else {
				vals = append(vals, uniqNums[0]-1.0)
				for i, cVal := range uniqNums {
					vals = append(vals, cVal)
					if i+1 < len(uniqNums) {
						vals = append(vals, (cVal+uniqNums[i+1])/2.0)
					}
				}
				vals = append(vals, uniqNums[len(uniqNums)-1]+1.0)
			}
		} else if isBool {
			vals = append(vals, false, true)
		} else {
			slices.Sort(strs)
			strs = slices.Compact(strs)
			for _, s := range strs {
				vals = append(vals, s)
			}
			vals = append(vals, "__other_context_value__")
		}

		slot, cDom := allocFiniteSlot(bdd, &nextVar, len(vals))
		domainValid = bdd.and(domainValid, cDom)
		ctxModels[name] = &contextAttrModel{
			name:   name,
			slot:   slot,
			values: vals,
		}
	}

	return &cedarSymbolicUniverse{
		bdd:            bdd,
		idx:            idx,
		principals:     pUIDs,
		actions:        aUIDs,
		resources:      rUIDs,
		principalSlot:  pSlot,
		actionSlot:     aSlot,
		resourceSlot:   rSlot,
		contextAttrs:   ctxModels,
		contextOrder:   ctxNames,
		domainValidBDD: domainValid,
		totalVars:      nextVar,
	}
}

func (u *cedarSymbolicUniverse) compileScope(pol CedarPolicy) int {
	pBDD := pBDDFalse
	for i, cand := range u.principals {
		if pol.PrincipalIs != "" && cand.Type != pol.PrincipalIs {
			continue
		}
		if pol.PrincipalEq != nil && cand != *pol.PrincipalEq {
			continue
		}
		if pol.PrincipalIn != nil && !u.idx.isIn(cand, *pol.PrincipalIn) {
			continue
		}
		pBDD = u.bdd.or(pBDD, u.principalSlot.cubeForIndex(u.bdd, i))
	}

	aBDD := pBDDFalse
	for i, cand := range u.actions {
		if pol.ActionEq != nil && cand != *pol.ActionEq {
			continue
		}
		if len(pol.ActionIn) > 0 {
			ok := false
			for _, target := range pol.ActionIn {
				if u.idx.isIn(cand, target) {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		aBDD = u.bdd.or(aBDD, u.actionSlot.cubeForIndex(u.bdd, i))
	}

	rBDD := pBDDFalse
	for i, cand := range u.resources {
		if pol.ResourceIs != "" && cand.Type != pol.ResourceIs {
			continue
		}
		if pol.ResourceEq != nil && cand != *pol.ResourceEq {
			continue
		}
		if pol.ResourceIn != nil && !u.idx.isIn(cand, *pol.ResourceIn) {
			continue
		}
		rBDD = u.bdd.or(rBDD, u.resourceSlot.cubeForIndex(u.bdd, i))
	}

	return u.bdd.and(pBDD, u.bdd.and(aBDD, rBDD))
}

func (u *cedarSymbolicUniverse) compileCondition(cond CedarCondition) int {
	tgt := strings.ToLower(strings.TrimSpace(cond.Target))
	if tgt == "" {
		tgt = "context"
	}

	// Context `contains` set model
	if tgt == "context" {
		if cm, ok := u.contextAttrs[cond.Attribute]; ok && cm.isContainsSet {
			presNode := u.bdd.varNode(cm.presentVar)
			if cond.Op == "has" {
				if want, isB := cond.Value.(bool); isB && !want {
					return u.bdd.not(presNode)
				}
				return presNode
			}
			if cond.Op == "contains" {
				want := fmt.Sprint(cond.Value)
				for i, en := range cm.elemNames {
					if en == want {
						return u.bdd.and(presNode, u.bdd.varNode(cm.elemVars[i]))
					}
				}
				return pBDDFalse
			}
		}
	}

	ref, hasRef := cond.Value.(CedarAttrRef)
	refTgt := ""
	if hasRef {
		refTgt = strings.ToLower(strings.TrimSpace(ref.Target))
		if refTgt == "" {
			refTgt = "context"
		}
	}

	needsP := tgt == "principal" || (hasRef && refTgt == "principal")
	needsR := tgt == "resource" || (hasRef && refTgt == "resource")
	ctxAttr := ""
	if tgt == "context" {
		ctxAttr = cond.Attribute
	} else if hasRef && refTgt == "context" {
		ctxAttr = ref.Attribute
	}

	pIndices := []int{0}
	if needsP {
		pIndices = make([]int, len(u.principals))
		for i := range u.principals {
			pIndices[i] = i
		}
	}
	rIndices := []int{0}
	if needsR {
		rIndices = make([]int, len(u.resources))
		for i := range u.resources {
			rIndices[i] = i
		}
	}

	var cModel *contextAttrModel
	cIndices := []int{0}
	if ctxAttr != "" {
		cModel = u.contextAttrs[ctxAttr]
		if cModel != nil && !cModel.isContainsSet {
			cIndices = make([]int, len(cModel.values))
			for i := range cModel.values {
				cIndices[i] = i
			}
		}
	}

	res := pBDDFalse
	for _, pi := range pIndices {
		for _, ri := range rIndices {
			for _, ci := range cIndices {
				var ctx map[string]any
				if cModel != nil && !cModel.isContainsSet && cModel.values[ci] != nil {
					ctx = map[string]any{ctxAttr: cModel.values[ci]}
				}
				req := CedarRequest{
					Principal: u.principals[pi],
					Action:    u.actions[0],
					Resource:  u.resources[ri],
					Context:   ctx,
				}
				if ok, _ := evalCedarCondition(u.idx, cond, req); ok {
					cube := pBDDTrue
					if needsP {
						cube = u.bdd.and(cube, u.principalSlot.cubeForIndex(u.bdd, pi))
					}
					if needsR {
						cube = u.bdd.and(cube, u.resourceSlot.cubeForIndex(u.bdd, ri))
					}
					if cModel != nil && !cModel.isContainsSet {
						cube = u.bdd.and(cube, cModel.slot.cubeForIndex(u.bdd, ci))
					}
					res = u.bdd.or(res, cube)
				}
			}
		}
	}
	return res
}

func (u *cedarSymbolicUniverse) compilePolicySet(ps CedarPolicySet) int {
	permitBDD := pBDDFalse
	forbidBDD := pBDDFalse

	for _, pol := range ps.Policies {
		ruleBDD := u.compileScope(pol)
		for _, w := range pol.When {
			ruleBDD = u.bdd.and(ruleBDD, u.compileCondition(w))
		}
		for _, un := range pol.Unless {
			ruleBDD = u.bdd.and(ruleBDD, u.bdd.not(u.compileCondition(un)))
		}
		if pol.Effect == CedarForbid {
			forbidBDD = u.bdd.or(forbidBDD, ruleBDD)
		} else if pol.Effect == CedarPermit {
			permitBDD = u.bdd.or(permitBDD, ruleBDD)
		}
	}
	return u.bdd.and(u.domainValidBDD, u.bdd.and(permitBDD, u.bdd.not(forbidBDD)))
}

func (u *cedarSymbolicUniverse) decodeAssignment(asgn map[int]bool) (CedarRequest, int) {
	pi := u.principalSlot.decodeIndex(asgn)
	ai := u.actionSlot.decodeIndex(asgn)
	ri := u.resourceSlot.decodeIndex(asgn)

	pointCube := u.bdd.and(
		u.principalSlot.cubeForIndex(u.bdd, pi),
		u.bdd.and(
			u.actionSlot.cubeForIndex(u.bdd, ai),
			u.resourceSlot.cubeForIndex(u.bdd, ri),
		),
	)

	ctx := make(map[string]any)
	for _, name := range u.contextOrder {
		cm := u.contextAttrs[name]
		if cm.isContainsSet {
			if asgn[cm.presentVar] {
				pointCube = u.bdd.and(pointCube, u.bdd.varNode(cm.presentVar))
				elems := make([]string, 0, len(cm.elemNames))
				for i, ev := range cm.elemVars {
					if asgn[ev] {
						elems = append(elems, cm.elemNames[i])
						pointCube = u.bdd.and(pointCube, u.bdd.varNode(ev))
					} else {
						pointCube = u.bdd.and(pointCube, u.bdd.not(u.bdd.varNode(ev)))
					}
				}
				ctx[name] = elems
			} else {
				pointCube = u.bdd.and(pointCube, u.bdd.not(u.bdd.varNode(cm.presentVar)))
			}
			continue
		}
		ci := cm.slot.decodeIndex(asgn)
		pointCube = u.bdd.and(pointCube, cm.slot.cubeForIndex(u.bdd, ci))
		if cm.values[ci] != nil {
			val := cm.values[ci]
			if fv, ok := val.(float64); ok && fv == math.Trunc(fv) && math.Abs(fv) < 1e15 {
				// Preserve clean integer JSON representation when threshold midpoint is integral
				ctx[name] = fv
			} else {
				ctx[name] = val
			}
		}
	}
	if len(ctx) == 0 {
		ctx = nil
	}
	return CedarRequest{
		Principal: u.principals[pi],
		Action:    u.actions[ai],
		Resource:  u.resources[ri],
		Context:   ctx,
	}, pointCube
}

func extractVerifiedWitnesses(
	u *cedarSymbolicUniverse,
	diffNode int,
	kind string,
	oldSet, newSet CedarPolicySet,
	entities []CedarEntity,
	maxWitnesses int,
) ([]EscalationWitness, bool) {
	cur := diffNode
	var out []EscalationWitness
	allVerified := true

	for len(out) < maxWitnesses && cur != pBDDFalse {
		asgn, ok := u.bdd.anySat(cur, u.totalVars)
		if !ok {
			break
		}
		req, pointCube := u.decodeAssignment(asgn)
		oldDec := EvaluateCedar(oldSet, entities, req)
		newDec := EvaluateCedar(newSet, entities, req)

		verified := false
		if kind == "newly_permitted" {
			verified = !oldDec.Allowed && newDec.Allowed
		} else {
			verified = oldDec.Allowed && !newDec.Allowed
		}
		if !verified {
			allVerified = false
		}
		out = append(out, EscalationWitness{
			Kind:                   kind,
			Request:                req,
			OldAllowed:             oldDec.Allowed,
			NewAllowed:             newDec.Allowed,
			OldDeterminingPolicies: oldDec.DeterminingPolicyIDs,
			NewDeterminingPolicies: newDec.DeterminingPolicyIDs,
			CrossVerified:          verified,
		})
		cur = u.bdd.and(cur, u.bdd.not(pointCube))
	}
	return out, allVerified
}

// DiffCedarPoliciesSymbolic lowers two CedarPolicySets (oldSet, newSet) over a shared atomic predicate
// and entity-hierarchy universe into canonical Reduced Ordered BDDs inside primitives/policy:
//   - Proves exact semantic equivalence (oldRoot == newRoot in O(1) root node ID equality), OR
//   - Synthesizes concrete privilege-escalation (`NewlyPermitted`: new && !old) and regression
//     (`NewlyRevoked`: old && !new) counterexamples, cross-verified by running EvaluateCedar on each witness.
func DiffCedarPoliciesSymbolic(oldSet, newSet CedarPolicySet, entities []CedarEntity) (PolicyDiffReport, error) {
	u := buildCedarSymbolicUniverse(oldSet, newSet, entities)
	oldRoot := u.compilePolicySet(oldSet)
	newRoot := u.compilePolicySet(newSet)

	if oldRoot == newRoot {
		return PolicyDiffReport{
			Equivalent:     true,
			OldRootNode:    oldRoot,
			NewRootNode:    newRoot,
			ROBDDNodeCount: len(u.bdd.nodes),
			NumBooleanVars: u.totalVars,
			CrossVerified:  true,
		}, nil
	}

	newlyPermittedBDD := u.bdd.and(newRoot, u.bdd.not(oldRoot))
	newlyRevokedBDD := u.bdd.and(oldRoot, u.bdd.not(newRoot))

	permWitnesses, v1 := extractVerifiedWitnesses(u, newlyPermittedBDD, "newly_permitted", oldSet, newSet, entities, 8)
	revWitnesses, v2 := extractVerifiedWitnesses(u, newlyRevokedBDD, "newly_revoked", oldSet, newSet, entities, 8)

	// Reformat strconv check unused guard via deterministic diagnostic string if needed
	_ = strconv.IntSize

	return PolicyDiffReport{
		Equivalent:          false,
		OldRootNode:         oldRoot,
		NewRootNode:         newRoot,
		ROBDDNodeCount:      len(u.bdd.nodes),
		NumBooleanVars:      u.totalVars,
		NewlyPermittedCount: u.bdd.satCount(newlyPermittedBDD, u.totalVars),
		NewlyRevokedCount:   u.bdd.satCount(newlyRevokedBDD, u.totalVars),
		NewlyPermitted:      permWitnesses,
		NewlyRevoked:        revWitnesses,
		CrossVerified:       v1 && v2 && (len(permWitnesses)+len(revWitnesses) > 0),
	}, nil
}
