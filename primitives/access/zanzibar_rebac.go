package access

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RewriteOp identifies a Zanzibar userset rewrite operator.
type RewriteOp string

const (
	// RewriteThis matches direct tuples (object#relation@subject) as well as indirect
	// userset tuples (object#relation@group:id#rel) stored under the current relation.
	RewriteThis RewriteOp = "this"
	// RewriteComputedUserset rewrites to another relation or permission on the same object.
	RewriteComputedUserset RewriteOp = "computed_userset"
	// RewriteTupleToUserset traverses tuples of TuplesetRelation on the current object
	// and evaluates ComputedUsersetRelation on each target object.
	RewriteTupleToUserset RewriteOp = "tuple_to_userset"
	// RewriteUnion succeeds if any child RewriteRule succeeds (logical OR).
	RewriteUnion RewriteOp = "union"
	// RewriteIntersection succeeds only if all child RewriteRules succeed (logical AND).
	RewriteIntersection RewriteOp = "intersection"
	// RewriteExclusion succeeds if Base (or Children[0]) succeeds and Subtract (or Children[1:]) all evaluate to false (logical BUT NOT).
	RewriteExclusion RewriteOp = "exclusion"
)

// RewriteRule defines a recursive Zanzibar userset rewrite expression for a relation or computed permission.
type RewriteRule struct {
	Op                      RewriteOp     `json:"op"`
	Relation                string        `json:"relation,omitempty"`
	TuplesetRelation        string        `json:"tupleset_relation,omitempty"`
	ComputedUsersetRelation string        `json:"computed_userset_relation,omitempty"`
	Children                []RewriteRule `json:"children,omitempty"`
	Base                    *RewriteRule  `json:"base,omitempty"`
	Subtract                *RewriteRule  `json:"subtract,omitempty"`
}

// This returns a RewriteRule that evaluates direct and userset tuples on the current relation.
func This() RewriteRule {
	return RewriteRule{Op: RewriteThis}
}

// ComputedUserset returns a RewriteRule that evaluates another relation/permission on the same object.
func ComputedUserset(relation string) RewriteRule {
	return RewriteRule{
		Op:       RewriteComputedUserset,
		Relation: strings.TrimSpace(relation),
	}
}

// TupleToUserset returns a RewriteRule that follows tuplesetRelation on the current object
// and evaluates computedRelation on each target object.
func TupleToUserset(tuplesetRelation, computedRelation string) RewriteRule {
	return RewriteRule{
		Op:                      RewriteTupleToUserset,
		TuplesetRelation:        strings.TrimSpace(tuplesetRelation),
		ComputedUsersetRelation: strings.TrimSpace(computedRelation),
	}
}

// Union returns a RewriteRule that succeeds when at least one child RewriteRule succeeds.
func Union(children ...RewriteRule) RewriteRule {
	return RewriteRule{
		Op:       RewriteUnion,
		Children: slices.Clone(children),
	}
}

// Intersection returns a RewriteRule that succeeds only when every child RewriteRule succeeds.
func Intersection(children ...RewriteRule) RewriteRule {
	return RewriteRule{
		Op:       RewriteIntersection,
		Children: slices.Clone(children),
	}
}

// Exclusion returns a RewriteRule that succeeds when base succeeds and none of the subtract rules succeed.
func Exclusion(base RewriteRule, subtract ...RewriteRule) RewriteRule {
	if len(subtract) == 1 {
		b := base.Clone()
		s := subtract[0].Clone()
		return RewriteRule{
			Op:       RewriteExclusion,
			Base:     &b,
			Subtract: &s,
		}
	}
	b := base.Clone()
	u := Union(subtract...)
	return RewriteRule{
		Op:       RewriteExclusion,
		Base:     &b,
		Subtract: &u,
	}
}

// Clone returns a deep copy of RewriteRule.
func (r RewriteRule) Clone() RewriteRule {
	cp := RewriteRule{
		Op:                      r.Op,
		Relation:                r.Relation,
		TuplesetRelation:        r.TuplesetRelation,
		ComputedUsersetRelation: r.ComputedUsersetRelation,
	}
	if len(r.Children) > 0 {
		cp.Children = make([]RewriteRule, len(r.Children))
		for i := range r.Children {
			cp.Children[i] = r.Children[i].Clone()
		}
	}
	if r.Base != nil {
		b := r.Base.Clone()
		cp.Base = &b
	}
	if r.Subtract != nil {
		s := r.Subtract.Clone()
		cp.Subtract = &s
	}
	return cp
}

// Validate checks that the RewriteRule tree is structurally valid and bounded in depth.
func (r RewriteRule) Validate(depth int) error {
	if depth > DefaultMaxHierarchyDepth {
		return ErrDepthExceeded
	}
	switch r.Op {
	case "", RewriteThis:
		return nil
	case RewriteComputedUserset:
		if strings.TrimSpace(r.Relation) == "" {
			return fmt.Errorf("%w: computed_userset requires relation", ErrPolicyMalformed)
		}
		return nil
	case RewriteTupleToUserset:
		if strings.TrimSpace(r.TuplesetRelation) == "" || strings.TrimSpace(r.ComputedUsersetRelation) == "" {
			return fmt.Errorf("%w: tuple_to_userset requires tupleset_relation and computed_userset_relation", ErrPolicyMalformed)
		}
		return nil
	case RewriteUnion, RewriteIntersection:
		if len(r.Children) == 0 {
			return fmt.Errorf("%w: %s requires at least one child rule", ErrPolicyMalformed, r.Op)
		}
		for _, c := range r.Children {
			if err := c.Validate(depth + 1); err != nil {
				return err
			}
		}
		return nil
	case RewriteExclusion:
		if r.Base != nil && r.Subtract != nil {
			if err := r.Base.Validate(depth + 1); err != nil {
				return err
			}
			return r.Subtract.Validate(depth + 1)
		}
		if len(r.Children) >= 2 {
			for _, c := range r.Children {
				if err := c.Validate(depth + 1); err != nil {
					return err
				}
			}
			return nil
		}
		return fmt.Errorf("%w: exclusion requires base and subtract rules", ErrPolicyMalformed)
	default:
		return fmt.Errorf("%w: unsupported rewrite op %q", ErrPolicyMalformed, r.Op)
	}
}

// ParseRewriteExpression parses a Zanzibar DSL expression into a RewriteRule.
//
// Supported syntax:
//   - "this" -> This()
//   - "editor" -> ComputedUserset("editor")
//   - "parent->viewer" or "parent.viewer" -> TupleToUserset("parent", "viewer")
//   - "a | b | c" -> Union(...)
//   - "a & b" -> Intersection(...)
//   - "(a | b) - blocked" -> Exclusion(...)
func ParseRewriteExpression(expr string) (RewriteRule, error) {
	p := &rewriteParser{src: strings.TrimSpace(expr)}
	if p.src == "" {
		return RewriteRule{}, ErrPolicyMalformed
	}
	rule, err := p.parseExclusion()
	if err != nil {
		return RewriteRule{}, err
	}
	p.skipWS()
	if p.pos < len(p.src) {
		return RewriteRule{}, fmt.Errorf("%w: unexpected trailing input %q in rewrite expression", ErrPolicyMalformed, p.src[p.pos:])
	}
	if err := rule.Validate(0); err != nil {
		return RewriteRule{}, err
	}
	return rule, nil
}

type rewriteParser struct {
	src string
	pos int
}

func (p *rewriteParser) skipWS() {
	for p.pos < len(p.src) && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t' || p.src[p.pos] == '\n' || p.src[p.pos] == '\r') {
		p.pos++
	}
}

func (p *rewriteParser) parseExclusion() (RewriteRule, error) {
	left, err := p.parseUnion()
	if err != nil {
		return RewriteRule{}, err
	}
	for {
		p.skipWS()
		if p.pos < len(p.src) && p.src[p.pos] == '-' && (p.pos+1 >= len(p.src) || p.src[p.pos+1] != '>') {
			p.pos++
			right, err := p.parseUnion()
			if err != nil {
				return RewriteRule{}, err
			}
			left = Exclusion(left, right)
			continue
		}
		break
	}
	return left, nil
}

func (p *rewriteParser) parseUnion() (RewriteRule, error) {
	first, err := p.parseIntersection()
	if err != nil {
		return RewriteRule{}, err
	}
	var items []RewriteRule
	for {
		p.skipWS()
		if p.pos < len(p.src) && p.src[p.pos] == '|' {
			p.pos++
			if items == nil {
				items = []RewriteRule{first}
			}
			next, err := p.parseIntersection()
			if err != nil {
				return RewriteRule{}, err
			}
			items = append(items, next)
			continue
		}
		break
	}
	if len(items) > 0 {
		return Union(items...), nil
	}
	return first, nil
}

func (p *rewriteParser) parseIntersection() (RewriteRule, error) {
	first, err := p.parsePrimary()
	if err != nil {
		return RewriteRule{}, err
	}
	var items []RewriteRule
	for {
		p.skipWS()
		if p.pos < len(p.src) && p.src[p.pos] == '&' {
			p.pos++
			if items == nil {
				items = []RewriteRule{first}
			}
			next, err := p.parsePrimary()
			if err != nil {
				return RewriteRule{}, err
			}
			items = append(items, next)
			continue
		}
		break
	}
	if len(items) > 0 {
		return Intersection(items...), nil
	}
	return first, nil
}

func (p *rewriteParser) parsePrimary() (RewriteRule, error) {
	p.skipWS()
	if p.pos >= len(p.src) {
		return RewriteRule{}, ErrPolicyMalformed
	}
	if p.src[p.pos] == '(' {
		p.pos++
		inner, err := p.parseExclusion()
		if err != nil {
			return RewriteRule{}, err
		}
		p.skipWS()
		if p.pos >= len(p.src) || p.src[p.pos] != ')' {
			return RewriteRule{}, fmt.Errorf("%w: missing closing ')' in rewrite expression", ErrPolicyMalformed)
		}
		p.pos++
		return inner, nil
	}

	start := p.pos
	for p.pos < len(p.src) {
		ch := p.src[p.pos]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '|' || ch == '&' || ch == '(' || ch == ')' {
			break
		}
		if ch == '-' && (p.pos+1 >= len(p.src) || p.src[p.pos+1] != '>') {
			break
		}
		p.pos++
	}
	token := strings.TrimSpace(p.src[start:p.pos])
	if token == "" {
		return RewriteRule{}, ErrPolicyMalformed
	}
	if token == "this" || token == "_this" || token == "self" {
		return This(), nil
	}
	if before, after, ok := strings.Cut(token, "->"); ok {
		return TupleToUserset(before, after), nil
	}
	if before, after, ok := strings.Cut(token, "."); ok {
		return TupleToUserset(before, after), nil
	}
	return ComputedUserset(token), nil
}

// ObjectRef returns "resourceType:resourceID".
func (t RelationshipTuple) ObjectRef() string {
	return strings.TrimSpace(t.ResourceType) + ":" + strings.TrimSpace(t.ResourceID)
}

// SubjectRef returns "subjectType:subjectID" or "subjectType:subjectID#subjectRelation".
func (t RelationshipTuple) SubjectRef() string {
	base := strings.TrimSpace(t.SubjectType) + ":" + strings.TrimSpace(t.SubjectID)
	if sr := strings.TrimSpace(t.SubjectRelation); sr != "" {
		return base + "#" + sr
	}
	return base
}

// TupleString formats the RelationshipTuple in canonical Zanzibar notation:
// "resourceType:resourceID#relation@subjectType:subjectID[#subjectRelation]".
func (t RelationshipTuple) TupleString() string {
	return t.ObjectRef() + "#" + strings.TrimSpace(t.Relation) + "@" + t.SubjectRef()
}

// ParseTupleString parses a canonical Zanzibar tuple string such as:
//   - "doc:readme#viewer@user:alice"
//   - "doc:readme#viewer@group:eng#member"
//   - "doc:readme#parent@folder:eng"
//   - "doc:public#viewer@user:*"
func ParseTupleString(tenantID, tupleStr string) (RelationshipTuple, error) {
	raw := strings.TrimSpace(tupleStr)
	hashIdx := strings.IndexByte(raw, '#')
	atIdx := strings.IndexByte(raw, '@')
	if hashIdx <= 0 || atIdx <= hashIdx+1 || atIdx >= len(raw)-1 {
		return RelationshipTuple{}, fmt.Errorf("%w: invalid tuple string %q (expected objectType:objectID#relation@subjectType:subjectID[#subjectRelation])", ErrPolicyMalformed, tupleStr)
	}
	objPart := strings.TrimSpace(raw[:hashIdx])
	relPart := strings.TrimSpace(raw[hashIdx+1 : atIdx])
	subjPart := strings.TrimSpace(raw[atIdx+1:])

	resType, resID, ok := strings.Cut(objPart, ":")
	if !ok || strings.TrimSpace(resType) == "" || strings.TrimSpace(resID) == "" {
		return RelationshipTuple{}, fmt.Errorf("%w: invalid object %q in tuple", ErrPolicyMalformed, objPart)
	}

	var subjRel string
	if subjMain, sr, hasSubjRel := strings.Cut(subjPart, "#"); hasSubjRel {
		subjPart = strings.TrimSpace(subjMain)
		subjRel = strings.TrimSpace(sr)
		if subjRel == "" {
			return RelationshipTuple{}, fmt.Errorf("%w: empty subject relation in %q", ErrPolicyMalformed, tupleStr)
		}
	}

	subjType, subjID, ok := strings.Cut(subjPart, ":")
	if !ok || strings.TrimSpace(subjType) == "" || strings.TrimSpace(subjID) == "" {
		return RelationshipTuple{}, fmt.Errorf("%w: invalid subject %q in tuple", ErrPolicyMalformed, subjPart)
	}

	tuple := RelationshipTuple{
		TenantID:        NormalizeTenant(tenantID),
		ResourceType:    strings.TrimSpace(resType),
		ResourceID:      strings.TrimSpace(resID),
		Relation:        strings.TrimSpace(relPart),
		SubjectType:     strings.TrimSpace(subjType),
		SubjectID:       strings.TrimSpace(subjID),
		SubjectRelation: subjRel,
	}
	if err := tuple.Validate(); err != nil {
		return RelationshipTuple{}, err
	}
	return tuple, nil
}

// MustParseTupleString parses tupleStr or panics on malformed syntax.
func MustParseTupleString(tenantID, tupleStr string) RelationshipTuple {
	t, err := ParseTupleString(tenantID, tupleStr)
	if err != nil {
		panic(err)
	}
	return t
}

// WriteTupleString parses a Zanzibar tuple string and writes it inside the MutationTx.
func (tx *MutationTx) WriteTupleString(tenantID, tupleStr string) error {
	t, err := ParseTupleString(tenantID, tupleStr)
	if err != nil {
		return err
	}
	return tx.WriteTuple(t)
}

// DeleteTupleString parses a Zanzibar tuple string and removes it inside the MutationTx.
func (tx *MutationTx) DeleteTupleString(tenantID, tupleStr string) error {
	t, err := ParseTupleString(tenantID, tupleStr)
	if err != nil {
		return err
	}
	tx.DeleteTuple(t)
	return nil
}

// WriteTupleString parses a Zanzibar tuple string and writes it into the Engine's Store.
func (e *Engine) WriteTupleString(ctx context.Context, tenantID, tupleStr string) error {
	t, err := ParseTupleString(tenantID, tupleStr)
	if err != nil {
		return err
	}
	return e.WriteTuple(ctx, t)
}

// DeleteTupleString parses a Zanzibar tuple string and removes it from the Engine's Store.
func (e *Engine) DeleteTupleString(ctx context.Context, tenantID, tupleStr string) error {
	t, err := ParseTupleString(tenantID, tupleStr)
	if err != nil {
		return err
	}
	return e.DeleteTuple(ctx, t)
}

// FormatZookie encodes a Zanzibar consistency token (Zookie) for a tenant and monotonic epoch.
func FormatZookie(tenantID string, epoch uint64) string {
	return fmt.Sprintf("zookie:v1:%s:%d", NormalizeTenant(tenantID), epoch)
}

// ParseZookie decodes a Zookie consistency token into its tenantID and epoch.
func ParseZookie(token string) (string, uint64, error) {
	raw := strings.TrimSpace(token)
	if !strings.HasPrefix(raw, "zookie:v1:") {
		return "", 0, fmt.Errorf("%w: invalid zookie %q", ErrInvalidInput, token)
	}
	rest := strings.TrimPrefix(raw, "zookie:v1:")
	lastColon := strings.LastIndexByte(rest, ':')
	if lastColon <= 0 || lastColon >= len(rest)-1 {
		return "", 0, fmt.Errorf("%w: invalid zookie %q", ErrInvalidInput, token)
	}
	tenantID := NormalizeTenant(rest[:lastColon])
	ep, err := strconv.ParseUint(rest[lastColon+1:], 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("%w: invalid zookie epoch in %q", ErrInvalidInput, token)
	}
	return tenantID, ep, nil
}

// TupleFilter filters relationship tuples within a tenant.
type TupleFilter struct {
	TenantID        string `json:"tenant_id,omitempty"`
	ResourceType    string `json:"resource_type,omitempty"`
	ResourceID      string `json:"resource_id,omitempty"`
	Relation        string `json:"relation,omitempty"`
	SubjectType     string `json:"subject_type,omitempty"`
	SubjectID       string `json:"subject_id,omitempty"`
	SubjectRelation string `json:"subject_relation,omitempty"`
}

// ListTuples returns all RelationshipTuples in the tenant snapshot matching filter.
func (e *Engine) ListTuples(ctx context.Context, filter TupleFilter) ([]RelationshipTuple, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snap, _, err := e.store.Snapshot(ctx, NormalizeTenant(filter.TenantID))
	if err != nil {
		return nil, err
	}
	var out []RelationshipTuple
	if filter.ResourceType != "" && filter.ResourceID != "" {
		objKey := strings.TrimSpace(filter.ResourceType) + ":" + strings.TrimSpace(filter.ResourceID)
		for _, t := range snap.TuplesByObj[objKey] {
			if matchTupleFilter(t, filter) {
				out = append(out, t)
			}
		}
	} else {
		for _, list := range snap.TuplesByObj {
			for _, t := range list {
				if matchTupleFilter(t, filter) {
					out = append(out, t)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].TupleString() < out[j].TupleString()
	})
	return out, nil
}

func matchTupleFilter(t RelationshipTuple, f TupleFilter) bool {
	if f.ResourceType != "" && t.ResourceType != strings.TrimSpace(f.ResourceType) {
		return false
	}
	if f.ResourceID != "" && t.ResourceID != strings.TrimSpace(f.ResourceID) {
		return false
	}
	if f.Relation != "" && t.Relation != strings.TrimSpace(f.Relation) {
		return false
	}
	if f.SubjectType != "" && t.SubjectType != strings.TrimSpace(f.SubjectType) {
		return false
	}
	if f.SubjectID != "" && t.SubjectID != strings.TrimSpace(f.SubjectID) {
		return false
	}
	if f.SubjectRelation != "" && t.SubjectRelation != strings.TrimSpace(f.SubjectRelation) {
		return false
	}
	return true
}

// CheckRequest represents a Zanzibar graph Check query:
// Does Subject (SubjectType:SubjectID[#SubjectRelation]) have Relation (or computed permission)
// on Resource (ResourceType:ResourceID) within TenantID?
type CheckRequest struct {
	TenantID          string            `json:"tenant_id,omitempty"`
	ResourceType      string            `json:"resource_type"`
	ResourceID        string            `json:"resource_id"`
	Relation          string            `json:"relation"`
	SubjectType       string            `json:"subject_type,omitempty"`
	SubjectID         string            `json:"subject_id"`
	SubjectRelation   string            `json:"subject_relation,omitempty"`
	EffectiveRoles    []string          `json:"effective_roles,omitempty"`
	ContextualTuples  []RelationshipTuple `json:"contextual_tuples,omitempty"`
	MinZookie         string            `json:"min_zookie,omitempty"`
}

// CheckResult holds the outcome and resolution proof path of a Zanzibar Check query.
type CheckResult struct {
	Allowed        bool     `json:"allowed"`
	MatchedRule    string   `json:"matched_rule,omitempty"`
	ResolutionPath []string `json:"resolution_path,omitempty"`
	Zookie         string   `json:"zookie"`
	Epoch          uint64   `json:"epoch"`
}

// Check executes a Zanzibar graph reachability & computed-permission rewrite check.
func (e *Engine) Check(ctx context.Context, req CheckRequest) (CheckResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CheckResult{}, err
	}
	tenantID := NormalizeTenant(req.TenantID)
	resType := strings.TrimSpace(req.ResourceType)
	resID := strings.TrimSpace(req.ResourceID)
	rel := strings.TrimSpace(req.Relation)
	subjType := strings.TrimSpace(req.SubjectType)
	if subjType == "" {
		subjType = "user"
	}
	subjID := strings.TrimSpace(req.SubjectID)
	subjRel := strings.TrimSpace(req.SubjectRelation)
	if resType == "" || resID == "" || rel == "" || subjID == "" {
		return CheckResult{}, ErrInvalidInput
	}

	if req.MinZookie != "" {
		zTenant, minEpoch, err := ParseZookie(req.MinZookie)
		if err != nil {
			return CheckResult{}, err
		}
		if zTenant != tenantID {
			return CheckResult{}, ErrTenantMismatch
		}
		curEpoch, err := e.store.Epoch(ctx)
		if err != nil {
			return CheckResult{}, err
		}
		if curEpoch < minEpoch {
			return CheckResult{}, fmt.Errorf("%w: store epoch %d < required zookie epoch %d", ErrStoreUnavailable, curEpoch, minEpoch)
		}
	}

	snap, epoch, err := e.store.Snapshot(ctx, tenantID)
	if err != nil || snap == nil {
		return CheckResult{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	effectiveRoles := slices.Clone(req.EffectiveRoles)
	if subjType == "user" {
		roles, rErr := collectEffectiveRoles(snap, Subject{ID: subjID, TenantID: tenantID, Roles: effectiveRoles}, "", e.now(time.Time{}), e.cfg.MaxHierarchyDepth)
		if rErr == nil {
			effectiveRoles = roles
		}
	}

	eval := &zanzibarEvaluator{
		snap:            snap,
		contextualByObj: indexContextualTuples(req.ContextualTuples),
		subjType:        subjType,
		subjID:          subjID,
		subjRel:         subjRel,
		effectiveRoles:  effectiveRoles,
		maxSteps:        e.cfg.MaxTraversalSteps,
		visited:         make(map[string]bool, 16),
	}

	allowed, path, evalErr := eval.checkObjectRelation(resType, resID, rel)
	if evalErr != nil {
		return CheckResult{}, evalErr
	}
	res := CheckResult{
		Allowed:        allowed,
		ResolutionPath: path,
		Zookie:         FormatZookie(tenantID, epoch),
		Epoch:          epoch,
	}
	if allowed && len(path) > 0 {
		res.MatchedRule = "rebac:" + strings.Join(path, " -> ")
	}
	return res, nil
}

// UsersetTreeNode represents a node in an expanded Zanzibar userset tree returned by Engine.Expand.
type UsersetTreeNode struct {
	Type       string             `json:"type"` // "this", "union", "intersection", "exclusion", "computed_userset", "tuple_to_userset", "leaf_subject", "userset_subject"
	Object     string             `json:"object,omitempty"`
	Relation   string             `json:"relation,omitempty"`
	Subject    string             `json:"subject,omitempty"`
	Subjects   []string           `json:"subjects,omitempty"`
	Children   []*UsersetTreeNode `json:"children,omitempty"`
}

// Expand expands the Zanzibar userset rewrite tree for resourceType:resourceID#relation within tenantID.
func (e *Engine) Expand(ctx context.Context, tenantID, resourceType, resourceID, relation string) (*UsersetTreeNode, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	normTenant := NormalizeTenant(tenantID)
	rt := strings.TrimSpace(resourceType)
	rid := strings.TrimSpace(resourceID)
	rel := strings.TrimSpace(relation)
	if rt == "" || rid == "" || rel == "" {
		return nil, ErrInvalidInput
	}
	snap, _, err := e.store.Snapshot(ctx, normTenant)
	if err != nil || snap == nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	visited := make(map[string]bool, 16)
	return expandUsersetTree(snap, rt, rid, rel, visited, 0, e.cfg.MaxHierarchyDepth)
}

func expandUsersetTree(snap *TenantSnapshot, resType, resID, rel string, visited map[string]bool, depth, maxDepth int) (*UsersetTreeNode, error) {
	if depth > maxDepth {
		return nil, ErrDepthExceeded
	}
	visitKey := resType + ":" + resID + "#" + rel
	if visited[visitKey] {
		return &UsersetTreeNode{
			Type:     "cycle_ref",
			Object:   resType + ":" + resID,
			Relation: rel,
		}, nil
	}
	visited[visitKey] = true
	defer delete(visited, visitKey)

	schema := snap.Schemas[resType]
	rule, hasRule := resolveRewriteRule(schema, rel)
	if !hasRule {
		return expandDirectThisNode(snap, resType, resID, rel, visited, depth, maxDepth)
	}
	return expandRewriteRuleNode(snap, resType, resID, rel, rule, visited, depth, maxDepth)
}

func expandRewriteRuleNode(snap *TenantSnapshot, resType, resID, rel string, rule RewriteRule, visited map[string]bool, depth, maxDepth int) (*UsersetTreeNode, error) {
	switch rule.Op {
	case "", RewriteThis:
		return expandDirectThisNode(snap, resType, resID, rel, visited, depth, maxDepth)

	case RewriteComputedUserset:
		targetRel := strings.TrimSpace(rule.Relation)
		child, err := expandUsersetTree(snap, resType, resID, targetRel, visited, depth+1, maxDepth)
		if err != nil {
			return nil, err
		}
		return &UsersetTreeNode{
			Type:     string(RewriteComputedUserset),
			Object:   resType + ":" + resID,
			Relation: rel + "->" + targetRel,
			Children: []*UsersetTreeNode{child},
		}, nil

	case RewriteTupleToUserset:
		tuplesetRel := strings.TrimSpace(rule.TuplesetRelation)
		computedRel := strings.TrimSpace(rule.ComputedUsersetRelation)
		objKey := resType + ":" + resID
		var children []*UsersetTreeNode
		for _, t := range snap.TuplesByObj[objKey] {
			if t.Relation == tuplesetRel {
				subTree, err := expandUsersetTree(snap, t.SubjectType, t.SubjectID, computedRel, visited, depth+1, maxDepth)
				if err != nil {
					return nil, err
				}
				children = append(children, subTree)
			}
		}
		return &UsersetTreeNode{
			Type:     string(RewriteTupleToUserset),
			Object:   objKey,
			Relation: tuplesetRel + "->" + computedRel,
			Children: children,
		}, nil

	case RewriteUnion, RewriteIntersection:
		children := make([]*UsersetTreeNode, 0, len(rule.Children))
		for _, chRule := range rule.Children {
			chNode, err := expandRewriteRuleNode(snap, resType, resID, rel, chRule, visited, depth+1, maxDepth)
			if err != nil {
				return nil, err
			}
			children = append(children, chNode)
		}
		return &UsersetTreeNode{
			Type:     string(rule.Op),
			Object:   resType + ":" + resID,
			Relation: rel,
			Children: children,
		}, nil

	case RewriteExclusion:
		baseRule, subRule := resolveExclusionParts(rule)
		baseNode, err := expandRewriteRuleNode(snap, resType, resID, rel, baseRule, visited, depth+1, maxDepth)
		if err != nil {
			return nil, err
		}
		subNode, err := expandRewriteRuleNode(snap, resType, resID, rel, subRule, visited, depth+1, maxDepth)
		if err != nil {
			return nil, err
		}
		return &UsersetTreeNode{
			Type:     string(RewriteExclusion),
			Object:   resType + ":" + resID,
			Relation: rel,
			Children: []*UsersetTreeNode{baseNode, subNode},
		}, nil
	}
	return expandDirectThisNode(snap, resType, resID, rel, visited, depth, maxDepth)
}

func expandDirectThisNode(snap *TenantSnapshot, resType, resID, rel string, visited map[string]bool, depth, maxDepth int) (*UsersetTreeNode, error) {
	objKey := resType + ":" + resID
	node := &UsersetTreeNode{
		Type:     string(RewriteThis),
		Object:   objKey,
		Relation: rel,
	}
	for _, t := range snap.TuplesByObj[objKey] {
		if t.Relation != rel {
			continue
		}
		subjRef := t.SubjectRef()
		node.Subjects = append(node.Subjects, subjRef)
		if t.SubjectRelation != "" {
			subTree, err := expandUsersetTree(snap, t.SubjectType, t.SubjectID, t.SubjectRelation, visited, depth+1, maxDepth)
			if err != nil {
				return nil, err
			}
			node.Children = append(node.Children, &UsersetTreeNode{
				Type:     "userset_subject",
				Subject:  subjRef,
				Children: []*UsersetTreeNode{subTree},
			})
		} else if t.SubjectType == "group" {
			// Implicit group#member expansion
			subTree, err := expandUsersetTree(snap, "group", t.SubjectID, "member", visited, depth+1, maxDepth)
			if err == nil && (len(subTree.Subjects) > 0 || len(subTree.Children) > 0) {
				node.Children = append(node.Children, &UsersetTreeNode{
					Type:     "userset_subject",
					Subject:  "group:" + t.SubjectID + "#member",
					Children: []*UsersetTreeNode{subTree},
				})
			}
		}
	}
	sort.Strings(node.Subjects)
	return node, nil
}

// LookupResourcesRequest queries all resources of ResourceType on which Subject holds Relation (or permission).
type LookupResourcesRequest struct {
	TenantID         string              `json:"tenant_id,omitempty"`
	ResourceType     string              `json:"resource_type"`
	Relation         string              `json:"relation"`
	SubjectType      string              `json:"subject_type,omitempty"`
	SubjectID        string              `json:"subject_id"`
	SubjectRelation  string              `json:"subject_relation,omitempty"`
	EffectiveRoles   []string            `json:"effective_roles,omitempty"`
	CandidateIDs     []string            `json:"candidate_ids,omitempty"`
	ContextualTuples []RelationshipTuple `json:"contextual_tuples,omitempty"`
}

// LookupResourcesResult contains the authorized ResourceIDs and proof paths.
type LookupResourcesResult struct {
	ResourceType string              `json:"resource_type"`
	Relation     string              `json:"relation"`
	Subject      string              `json:"subject"`
	ResourceIDs  []string            `json:"resource_ids"`
	Proofs       map[string][]string `json:"proofs,omitempty"`
	Zookie       string              `json:"zookie"`
	Epoch        uint64              `json:"epoch"`
}

// LookupResources finds all resource IDs of ResourceType on which Subject possesses Relation (or computed permission).
func (e *Engine) LookupResources(ctx context.Context, req LookupResourcesRequest) (LookupResourcesResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LookupResourcesResult{}, err
	}
	tenantID := NormalizeTenant(req.TenantID)
	resType := strings.TrimSpace(req.ResourceType)
	rel := strings.TrimSpace(req.Relation)
	subjType := strings.TrimSpace(req.SubjectType)
	if subjType == "" {
		subjType = "user"
	}
	subjID := strings.TrimSpace(req.SubjectID)
	subjRel := strings.TrimSpace(req.SubjectRelation)
	if resType == "" || rel == "" || subjID == "" {
		return LookupResourcesResult{}, ErrInvalidInput
	}

	snap, epoch, err := e.store.Snapshot(ctx, tenantID)
	if err != nil || snap == nil {
		return LookupResourcesResult{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	effectiveRoles := slices.Clone(req.EffectiveRoles)
	if subjType == "user" {
		roles, rErr := collectEffectiveRoles(snap, Subject{ID: subjID, TenantID: tenantID, Roles: effectiveRoles}, "", e.cfg.Clock().UTC(), e.cfg.MaxHierarchyDepth)
		if rErr == nil {
			effectiveRoles = roles
		}
	}

	ctxByObj := indexContextualTuples(req.ContextualTuples)

	// Collect candidate resource IDs for ResourceType
	candidateSet := make(map[string]struct{})
	if len(req.CandidateIDs) > 0 {
		for _, id := range req.CandidateIDs {
			if clean := strings.TrimSpace(id); clean != "" {
				candidateSet[clean] = struct{}{}
			}
		}
	} else {
		prefix := resType + ":"
		for objKey := range snap.TuplesByObj {
			if strings.HasPrefix(objKey, prefix) {
				id := strings.TrimPrefix(objKey, prefix)
				if id != "" {
					candidateSet[id] = struct{}{}
				}
			}
		}
		for objKey := range ctxByObj {
			if strings.HasPrefix(objKey, prefix) {
				id := strings.TrimPrefix(objKey, prefix)
				if id != "" {
					candidateSet[id] = struct{}{}
				}
			}
		}
	}

	var authorizedIDs []string
	proofs := make(map[string][]string)

	for id := range candidateSet {
		eval := &zanzibarEvaluator{
			snap:            snap,
			contextualByObj: ctxByObj,
			subjType:        subjType,
			subjID:          subjID,
			subjRel:         subjRel,
			effectiveRoles:  effectiveRoles,
			maxSteps:        e.cfg.MaxTraversalSteps,
			visited:         make(map[string]bool, 16),
		}
		ok, path, evalErr := eval.checkObjectRelation(resType, id, rel)
		if evalErr != nil {
			return LookupResourcesResult{}, evalErr
		}
		if ok {
			authorizedIDs = append(authorizedIDs, id)
			proofs[id] = path
		}
	}
	sort.Strings(authorizedIDs)

	subjRef := subjType + ":" + subjID
	if subjRel != "" {
		subjRef += "#" + subjRel
	}
	return LookupResourcesResult{
		ResourceType: resType,
		Relation:     rel,
		Subject:      subjRef,
		ResourceIDs:  authorizedIDs,
		Proofs:       proofs,
		Zookie:       FormatZookie(tenantID, epoch),
		Epoch:        epoch,
	}, nil
}

// LookupSubjectsRequest queries all subjects of SubjectType that hold Relation (or computed permission)
// on ResourceType:ResourceID.
type LookupSubjectsRequest struct {
	TenantID         string              `json:"tenant_id,omitempty"`
	ResourceType     string              `json:"resource_type"`
	ResourceID       string              `json:"resource_id"`
	Relation         string              `json:"relation"`
	SubjectType      string              `json:"subject_type,omitempty"`
	ContextualTuples []RelationshipTuple `json:"contextual_tuples,omitempty"`
}

// LookupSubjectsResult contains all SubjectIDs of SubjectType authorized for Relation on ResourceType:ResourceID.
type LookupSubjectsResult struct {
	ResourceType string              `json:"resource_type"`
	ResourceID   string              `json:"resource_id"`
	Relation     string              `json:"relation"`
	SubjectType  string              `json:"subject_type"`
	SubjectIDs   []string            `json:"subject_ids"`
	Proofs       map[string][]string `json:"proofs,omitempty"`
	Zookie       string              `json:"zookie"`
	Epoch        uint64              `json:"epoch"`
}

// LookupSubjects finds all subjects of SubjectType (default "user") that possess Relation on ResourceType:ResourceID.
func (e *Engine) LookupSubjects(ctx context.Context, req LookupSubjectsRequest) (LookupSubjectsResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LookupSubjectsResult{}, err
	}
	tenantID := NormalizeTenant(req.TenantID)
	resType := strings.TrimSpace(req.ResourceType)
	resID := strings.TrimSpace(req.ResourceID)
	rel := strings.TrimSpace(req.Relation)
	subjType := strings.TrimSpace(req.SubjectType)
	if subjType == "" {
		subjType = "user"
	}
	if resType == "" || resID == "" || rel == "" {
		return LookupSubjectsResult{}, ErrInvalidInput
	}

	snap, epoch, err := e.store.Snapshot(ctx, tenantID)
	if err != nil || snap == nil {
		return LookupSubjectsResult{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	ctxByObj := indexContextualTuples(req.ContextualTuples)

	// Discover candidate subject IDs of subjType across tuples and role assignments
	candidates := make(map[string]struct{})
	for _, list := range snap.TuplesByObj {
		for _, t := range list {
			if t.SubjectType == subjType && t.SubjectID != "" {
				candidates[t.SubjectID] = struct{}{}
			}
		}
	}
	for _, list := range ctxByObj {
		for _, t := range list {
			if t.SubjectType == subjType && t.SubjectID != "" {
				candidates[t.SubjectID] = struct{}{}
			}
		}
	}
	if subjType == "user" {
		for uid := range snap.Assignments {
			if uid != "" {
				candidates[uid] = struct{}{}
			}
		}
	}

	var matched []string
	proofs := make(map[string][]string)
	for cid := range candidates {
		var roles []string
		if subjType == "user" {
			roles, _ = collectEffectiveRoles(snap, Subject{ID: cid, TenantID: tenantID}, "", e.cfg.Clock().UTC(), e.cfg.MaxHierarchyDepth)
		}
		eval := &zanzibarEvaluator{
			snap:            snap,
			contextualByObj: ctxByObj,
			subjType:        subjType,
			subjID:          cid,
			effectiveRoles:  roles,
			maxSteps:        e.cfg.MaxTraversalSteps,
			visited:         make(map[string]bool, 16),
		}
		ok, path, evalErr := eval.checkObjectRelation(resType, resID, rel)
		if evalErr != nil {
			return LookupSubjectsResult{}, evalErr
		}
		if ok {
			matched = append(matched, cid)
			proofs[cid] = path
		}
	}
	sort.Strings(matched)

	return LookupSubjectsResult{
		ResourceType: resType,
		ResourceID:   resID,
		Relation:     rel,
		SubjectType:  subjType,
		SubjectIDs:   matched,
		Proofs:       proofs,
		Zookie:       FormatZookie(tenantID, epoch),
		Epoch:        epoch,
	}, nil
}

// -----------------------------------------------------------------------------
// Internal Recursive Zanzibar Graph & Rewrite Evaluator
// -----------------------------------------------------------------------------

type zanzibarEvaluator struct {
	snap            *TenantSnapshot
	contextualByObj map[string][]RelationshipTuple
	subjType        string
	subjID          string
	subjRel         string
	effectiveRoles  []string
	steps           int
	maxSteps        int
	visited         map[string]bool
}

func indexContextualTuples(tuples []RelationshipTuple) map[string][]RelationshipTuple {
	if len(tuples) == 0 {
		return nil
	}
	out := make(map[string][]RelationshipTuple, len(tuples))
	for _, t := range tuples {
		key := strings.TrimSpace(t.ResourceType) + ":" + strings.TrimSpace(t.ResourceID)
		out[key] = append(out[key], t)
	}
	return out
}

func (ev *zanzibarEvaluator) tuplesForObject(resType, resID string) []RelationshipTuple {
	objKey := resType + ":" + resID
	base := ev.snap.TuplesByObj[objKey]
	extra := ev.contextualByObj[objKey]
	if len(extra) == 0 {
		return base
	}
	combined := make([]RelationshipTuple, 0, len(base)+len(extra))
	combined = append(combined, base...)
	combined = append(combined, extra...)
	return combined
}

func resolveRewriteRule(schema RelationSchema, relationOrPerm string) (RewriteRule, bool) {
	if schema.ComputedPermissions != nil {
		if r, ok := schema.ComputedPermissions[relationOrPerm]; ok {
			return r, true
		}
	}
	if schema.Relations != nil {
		if r, ok := schema.Relations[relationOrPerm]; ok {
			return r, true
		}
	}
	// If RelationPermissions maps one or more relations to this action/permission,
	// synthesize a Union of ComputedUsersets + ParentRelations TupleToUserset!
	if len(schema.RelationPermissions) > 0 {
		var matchingRels []RewriteRule
		for relName, perms := range schema.RelationPermissions {
			if relName == relationOrPerm {
				continue
			}
			for _, p := range perms {
				if MatchPermission(p, relationOrPerm) {
					matchingRels = append(matchingRels, ComputedUserset(relName))
					break
				}
			}
		}
		if len(matchingRels) > 0 {
			// Also include direct tuples on relationOrPerm ("this") and parent relation traversal
			rules := make([]RewriteRule, 0, len(matchingRels)+len(schema.ParentRelations)+2)
			rules = append(rules, This())
			rules = append(rules, matchingRels...)
			parentRels := slices.Clone(schema.ParentRelations)
			if !slices.Contains(parentRels, "parent") {
				parentRels = append(parentRels, "parent")
			}
			for _, pr := range parentRels {
				rules = append(rules, TupleToUserset(pr, relationOrPerm))
			}
			return Union(rules...), true
		}
	}
	return RewriteRule{}, false
}

func resolveExclusionParts(rule RewriteRule) (RewriteRule, RewriteRule) {
	if rule.Base != nil && rule.Subtract != nil {
		return *rule.Base, *rule.Subtract
	}
	if len(rule.Children) >= 2 {
		if len(rule.Children) == 2 {
			return rule.Children[0], rule.Children[1]
		}
		return rule.Children[0], Union(rule.Children[1:]...)
	}
	return This(), RewriteRule{}
}

func (ev *zanzibarEvaluator) checkObjectRelation(resType, resID, rel string) (bool, []string, error) {
	ev.steps++
	if ev.steps > ev.maxSteps {
		return false, nil, ErrDepthExceeded
	}
	visitKey := resType + ":" + resID + "#" + rel
	if ev.visited[visitKey] {
		return false, nil, nil
	}
	ev.visited[visitKey] = true
	defer delete(ev.visited, visitKey)

	schema := ev.snap.Schemas[resType]
	if rule, hasRewrite := resolveRewriteRule(schema, rel); hasRewrite {
		ok, subPath, err := ev.evalRewriteRule(resType, resID, rel, rule)
		if err != nil {
			return false, nil, err
		}
		if ok {
			return true, append([]string{visitKey}, subPath...), nil
		}
		return false, nil, nil
	}

	// Default behavior when no explicit RewriteRule is defined for rel:
	// 1. Evaluate direct & userset tuples on (resType:resID#rel)
	ok, subPath, err := ev.evalDirectThis(resType, resID, rel)
	if err != nil {
		return false, nil, err
	}
	if ok {
		return true, append([]string{visitKey}, subPath...), nil
	}

	// 2. Follow "parent" or schema.ParentRelations if rel is inherited
	tuples := ev.tuplesForObject(resType, resID)
	for _, t := range tuples {
		if t.Relation == "parent" || slices.Contains(schema.ParentRelations, t.Relation) {
			parentKey := t.SubjectType + ":" + t.SubjectID
			if ev.visited[parentKey+"#parent_cycle"] {
				return false, nil, ErrCycleDetected
			}
			ev.visited[parentKey+"#parent_cycle"] = true
			pOK, pPath, pErr := ev.checkObjectRelation(t.SubjectType, t.SubjectID, rel)
			delete(ev.visited, parentKey+"#parent_cycle")
			if pErr != nil {
				return false, nil, pErr
			}
			if pOK {
				return true, append([]string{visitKey, "parent(" + parentKey + ")"}, pPath...), nil
			}
		}
	}
	return false, nil, nil
}

func (ev *zanzibarEvaluator) evalRewriteRule(resType, resID, rel string, rule RewriteRule) (bool, []string, error) {
	switch rule.Op {
	case "", RewriteThis:
		return ev.evalDirectThis(resType, resID, rel)

	case RewriteComputedUserset:
		targetRel := strings.TrimSpace(rule.Relation)
		if targetRel == "" {
			return false, nil, nil
		}
		return ev.checkObjectRelation(resType, resID, targetRel)

	case RewriteTupleToUserset:
		tuplesetRel := strings.TrimSpace(rule.TuplesetRelation)
		computedRel := strings.TrimSpace(rule.ComputedUsersetRelation)
		tuples := ev.tuplesForObject(resType, resID)
		for _, t := range tuples {
			if t.Relation != tuplesetRel {
				continue
			}
			// Check for cycle in parent relation if tuplesetRel is "parent"
			if tuplesetRel == "parent" {
				if err := detectParentCycle(ev.snap.TuplesByObj, resType, resID, ev.maxSteps); err != nil {
					return false, nil, err
				}
			}
			ok, path, err := ev.checkObjectRelation(t.SubjectType, t.SubjectID, computedRel)
			if err != nil {
				return false, nil, err
			}
			if ok {
				step := fmt.Sprintf("tuple_to_userset(%s->%s:%s#%s)", tuplesetRel, t.SubjectType, t.SubjectID, computedRel)
				return true, append([]string{step}, path...), nil
			}
		}
		return false, nil, nil

	case RewriteUnion:
		for _, child := range rule.Children {
			ok, path, err := ev.evalRewriteRule(resType, resID, rel, child)
			if err != nil {
				return false, nil, err
			}
			if ok {
				return true, path, nil
			}
		}
		return false, nil, nil

	case RewriteIntersection:
		if len(rule.Children) == 0 {
			return false, nil, nil
		}
		var combinedPath []string
		for _, child := range rule.Children {
			ok, path, err := ev.evalRewriteRule(resType, resID, rel, child)
			if err != nil {
				return false, nil, err
			}
			if !ok {
				return false, nil, nil
			}
			combinedPath = append(combinedPath, path...)
		}
		return true, combinedPath, nil

	case RewriteExclusion:
		baseRule, subRule := resolveExclusionParts(rule)
		baseOK, basePath, err := ev.evalRewriteRule(resType, resID, rel, baseRule)
		if err != nil || !baseOK {
			return false, nil, err
		}
		subOK, _, subErr := ev.evalRewriteRule(resType, resID, rel, subRule)
		if subErr != nil {
			return false, nil, subErr
		}
		if subOK {
			return false, nil, nil
		}
		return true, append(basePath, "not(excluded)"), nil
	}
	return false, nil, nil
}

func (ev *zanzibarEvaluator) evalDirectThis(resType, resID, rel string) (bool, []string, error) {
	tuples := ev.tuplesForObject(resType, resID)
	for _, t := range tuples {
		if t.Relation != rel {
			continue
		}
		// 1. Direct subject match (including wildcard subjectType:*)
		if t.SubjectType == ev.subjType && (t.SubjectID == ev.subjID || t.SubjectID == "*") && t.SubjectRelation == ev.subjRel {
			return true, []string{t.TupleString()}, nil
		}
		// 2. Role subject match for user subjects
		if ev.subjType == "user" && t.SubjectType == "role" && t.SubjectRelation == "" && slices.Contains(ev.effectiveRoles, t.SubjectID) {
			return true, []string{t.TupleString(), "role:" + t.SubjectID + "@user:" + ev.subjID}, nil
		}
		// 3. Explicit userset tuple: object#rel@subjectType:subjectID#subjectRelation
		if t.SubjectRelation != "" {
			ok, subPath, err := ev.checkObjectRelation(t.SubjectType, t.SubjectID, t.SubjectRelation)
			if err != nil {
				return false, nil, err
			}
			if ok {
				return true, append([]string{t.TupleString()}, subPath...), nil
			}
		}
		// 4. Implicit group membership shorthand: object#rel@group:groupID (checks group:groupID#member)
		if t.SubjectType == "group" && t.SubjectRelation == "" {
			ok, subPath, err := ev.checkObjectRelation("group", t.SubjectID, "member")
			if err != nil {
				return false, nil, err
			}
			if ok {
				return true, append([]string{t.TupleString()}, subPath...), nil
			}
		}
	}
	return false, nil, nil
}

// evaluateZanzibarForDecision integrates the Zanzibar recursive evaluator into Engine.Evaluate.
func evaluateZanzibarForDecision(snap *TenantSnapshot, subjID string, effectiveRoles []string, res Resource, action string, maxSteps int) (string, error) {
	resType := strings.TrimSpace(res.Type)
	resID := strings.TrimSpace(res.ID)
	if resType == "" || resID == "" {
		return "", nil
	}
	var ctxTuples []RelationshipTuple
	if res.ParentType != "" && res.ParentID != "" {
		ctxTuples = append(ctxTuples, RelationshipTuple{
			TenantID:     snap.TenantID,
			ResourceType: resType,
			ResourceID:   resID,
			Relation:     "parent",
			SubjectType:  strings.TrimSpace(res.ParentType),
			SubjectID:    strings.TrimSpace(res.ParentID),
		})
	}
	eval := &zanzibarEvaluator{
		snap:            snap,
		contextualByObj: indexContextualTuples(ctxTuples),
		subjType:        "user",
		subjID:          subjID,
		effectiveRoles:  effectiveRoles,
		maxSteps:        maxSteps,
		visited:         make(map[string]bool, 16),
	}
	ok, path, err := eval.checkObjectRelation(resType, resID, action)
	if err != nil {
		return "", err
	}
	if ok && len(path) > 0 {
		return "rebac:" + path[0], nil
	}
	return "", nil
}
