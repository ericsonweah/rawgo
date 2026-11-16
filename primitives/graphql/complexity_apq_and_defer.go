package graphql

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Error extension codes for Query Security and Automatic Persisted Queries (APQ).
const (
	ErrCodeQuerySecurityViolation     = "QUERY_SECURITY_VIOLATION"
	ErrCodePersistedQueryNotFound     = "PERSISTED_QUERY_NOT_FOUND"
	ErrCodePersistedQueryHashMismatch = "PERSISTED_QUERY_HASH_MISMATCH"
	ErrCodePersistedQueryNotSupported = "PERSISTED_QUERY_NOT_SUPPORTED"
)

var (
	// ErrPersistedQueryNotFound indicates an APQ hash-only request missed the APQStore.
	ErrPersistedQueryNotFound = errors.New("graphql: PersistedQueryNotFound")
	// ErrPersistedQueryHashMismatch indicates sha256(query) != extensions.persistedQuery.sha256Hash.
	ErrPersistedQueryHashMismatch = errors.New("graphql: PersistedQueryHashMismatch")
	// ErrQuerySecurityViolation indicates a query exceeded a configured QuerySecurityPolicy limit.
	ErrQuerySecurityViolation = errors.New("graphql: query security policy violation")
)

// ============================================================================
// 1. Static Query Cost, Depth, & Alias-Amplification Analyzer
// ============================================================================

// QuerySecurityPolicy configures static structural and weighted cost limits for GraphQL operations.
type QuerySecurityPolicy struct {
	MaxDepth              int            // Maximum selection nesting depth (0 = unlimited)
	MaxAliases            int            // Maximum aliased field selections (0 = unlimited)
	MaxDirectives         int            // Maximum directives across the expanded operation (0 = unlimited)
	MaxRootFields         int            // Maximum top-level root fields in the operation (0 = unlimited)
	MaxComplexity         int            // Maximum weighted static query cost (0 = unlimited)
	DefaultFieldWeight    int            // Default base weight per field (defaults to 1 if <= 0)
	FieldWeights          map[string]int // Optional weights keyed by "TypeName.fieldName" or "fieldName"
	MultiplierArgs        []string       // Pagination multiplier arg names (defaults to ["first","last","limit","pageSize","take"])
	DefaultListMultiplier int            // Optional fallback multiplier for list fields without an explicit multiplier argument
}

// QuerySecurityReport summarizes static structural metrics and policy violations for an operation.
type QuerySecurityReport struct {
	OperationName string   `json:"operationName,omitempty"`
	Depth         int      `json:"depth"`
	Aliases       int      `json:"aliases"`
	Directives    int      `json:"directives"`
	RootFields    int      `json:"rootFields"`
	Complexity    int      `json:"complexity"`
	Violations    []string `json:"violations,omitempty"`
}

var defaultMultiplierArgNames = []string{"first", "last", "limit", "pageSize", "take"}

// AnalyzeQuerySecurity parses query and statically evaluates depth, alias amplification,
// directive count, root field count, fragment cycles, and weighted query complexity.
func AnalyzeQuerySecurity(
	schema *Schema,
	query string,
	operationName string,
	variables map[string]any,
	policy QuerySecurityPolicy,
) (QuerySecurityReport, error) {
	doc, err := Parse(query)
	if err != nil {
		return QuerySecurityReport{}, err
	}
	return AnalyzeDocumentSecurity(schema, doc, operationName, variables, policy)
}

// AnalyzeDocumentSecurity statically analyzes an already-parsed *Document against policy,
// recursively expanding inline and named fragments while detecting fragment cycles.
func AnalyzeDocumentSecurity(
	schema *Schema,
	doc *Document,
	operationName string,
	variables map[string]any,
	policy QuerySecurityPolicy,
) (QuerySecurityReport, error) {
	if doc == nil {
		return QuerySecurityReport{}, GraphQLError{Message: "document is nil"}
	}
	if err := validateFragmentCycles(doc); err != nil {
		return QuerySecurityReport{}, err
	}
	op, gErr := selectOperation(doc, operationName)
	if gErr != nil {
		return QuerySecurityReport{}, *gErr
	}

	resolvedVars := resolveAnalysisVariables(op.VariableDefinitions, variables)
	defaultWeight := policy.DefaultFieldWeight
	if defaultWeight <= 0 {
		defaultWeight = 1
	}
	multArgs := policy.MultiplierArgs
	if len(multArgs) == 0 {
		multArgs = defaultMultiplierArgNames
	}

	var rootType *ObjectType
	if schema != nil {
		switch op.Operation {
		case OperationQuery:
			rootType = schema.QueryType()
		case OperationMutation:
			rootType = schema.MutationType()
		case OperationSubscription:
			rootType = schema.SubscriptionType()
		}
	}

	rep := QuerySecurityReport{
		OperationName: op.Name,
		Directives:    len(op.Directives),
	}

	visiting := make(map[string]bool)
	var analyzeSelections func(parentObj *ObjectType, sels []Selection, depth int, isRoot bool) (int, error)
	analyzeSelections = func(parentObj *ObjectType, sels []Selection, depth int, isRoot bool) (int, error) {
		totalCost := 0
		for _, sel := range sels {
			switch tv := sel.(type) {
			case *Field:
				rep.Directives += len(tv.Directives)
				if isSkippedByDirectives(tv.Directives, resolvedVars) {
					continue
				}
				if isRoot {
					rep.RootFields++
				}
				if tv.Alias != "" {
					rep.Aliases++
				}
				if depth > rep.Depth {
					rep.Depth = depth
				}

				baseWeight := lookupFieldWeight(parentObj, tv.Name, policy.FieldWeights, defaultWeight)
				var fieldDef *FieldDefinition
				if parentObj != nil {
					fieldDef = parentObj.Fields()[tv.Name]
				}

				mult, mErr := extractFieldMultiplier(tv, fieldDef, resolvedVars, multArgs, policy.DefaultListMultiplier)
				if mErr != nil {
					return 0, mErr
				}

				var childCost int
				if len(tv.SelectionSet) > 0 {
					childObj := unwrapSchemaObjectType(schema, fieldDef)
					var err error
					childCost, err = analyzeSelections(childObj, tv.SelectionSet, depth+1, false)
					if err != nil {
						return 0, err
					}
				}

				totalCost += mult * (baseWeight + childCost)

			case *InlineFragment:
				rep.Directives += len(tv.Directives)
				if isSkippedByDirectives(tv.Directives, resolvedVars) {
					continue
				}
				nextObj := parentObj
				if tv.TypeCondition != "" && schema != nil {
					if condObj, ok := schema.Type(tv.TypeCondition).(*ObjectType); ok {
						nextObj = condObj
					}
				}
				subCost, err := analyzeSelections(nextObj, tv.SelectionSet, depth, isRoot)
				if err != nil {
					return 0, err
				}
				totalCost += subCost

			case *FragmentSpread:
				rep.Directives += len(tv.Directives)
				if isSkippedByDirectives(tv.Directives, resolvedVars) {
					continue
				}
				if visiting[tv.Name] {
					return 0, GraphQLError{
						Message:   fmt.Sprintf("cannot spread fragment %q within itself", tv.Name),
						Locations: []Location{tv.Location},
					}
				}
				frag, ok := doc.Fragments[tv.Name]
				if !ok {
					return 0, GraphQLError{
						Message:   fmt.Sprintf("unknown fragment %q", tv.Name),
						Locations: []Location{tv.Location},
					}
				}
				rep.Directives += len(frag.Directives)
				if isSkippedByDirectives(frag.Directives, resolvedVars) {
					continue
				}
				nextObj := parentObj
				if frag.TypeCondition != "" && schema != nil {
					if condObj, ok := schema.Type(frag.TypeCondition).(*ObjectType); ok {
						nextObj = condObj
					}
				}
				visiting[tv.Name] = true
				subCost, err := analyzeSelections(nextObj, frag.SelectionSet, depth, isRoot)
				visiting[tv.Name] = false
				if err != nil {
					return 0, err
				}
				totalCost += subCost
			}
		}
		return totalCost, nil
	}

	cost, err := analyzeSelections(rootType, op.SelectionSet, 1, true)
	if err != nil {
		return rep, err
	}
	rep.Complexity = cost

	if policy.MaxDepth > 0 && rep.Depth > policy.MaxDepth {
		rep.Violations = append(rep.Violations, fmt.Sprintf("depth %d exceeds MaxDepth %d", rep.Depth, policy.MaxDepth))
	}
	if policy.MaxAliases > 0 && rep.Aliases > policy.MaxAliases {
		rep.Violations = append(rep.Violations, fmt.Sprintf("aliases %d exceeds MaxAliases %d", rep.Aliases, policy.MaxAliases))
	}
	if policy.MaxDirectives > 0 && rep.Directives > policy.MaxDirectives {
		rep.Violations = append(rep.Violations, fmt.Sprintf("directives %d exceeds MaxDirectives %d", rep.Directives, policy.MaxDirectives))
	}
	if policy.MaxRootFields > 0 && rep.RootFields > policy.MaxRootFields {
		rep.Violations = append(rep.Violations, fmt.Sprintf("root fields %d exceeds MaxRootFields %d", rep.RootFields, policy.MaxRootFields))
	}
	if policy.MaxComplexity > 0 && rep.Complexity > policy.MaxComplexity {
		rep.Violations = append(rep.Violations, fmt.Sprintf("complexity %d exceeds MaxComplexity %d", rep.Complexity, policy.MaxComplexity))
	}

	if len(rep.Violations) > 0 {
		return rep, GraphQLError{
			Message:   "query security policy violated: " + strings.Join(rep.Violations, "; "),
			Locations: []Location{op.Location},
			Extensions: map[string]any{
				"code":       ErrCodeQuerySecurityViolation,
				"violations": rep.Violations,
				"complexity": rep.Complexity,
				"depth":      rep.Depth,
				"aliases":    rep.Aliases,
				"directives": rep.Directives,
				"rootFields": rep.RootFields,
			},
		}
	}
	return rep, nil
}

// ExecuteWithSecurity analyzes req against policy before executing against s.
func (s *Schema) ExecuteWithSecurity(ctx context.Context, req Request, policy QuerySecurityPolicy) Response {
	if s == nil {
		return Response{Errors: []GraphQLError{{Message: "schema is nil"}}}
	}
	doc, err := Parse(req.Query)
	if err != nil {
		return errorToResponse(err)
	}
	if _, err := AnalyzeDocumentSecurity(s, doc, req.OperationName, req.Variables, policy); err != nil {
		return errorToResponse(err)
	}
	return s.executeParsedDocument(ctx, doc, req)
}

func resolveAnalysisVariables(defs []*VariableDefinition, raw map[string]any) map[string]any {
	out := make(map[string]any, len(raw)+len(defs))
	for k, v := range raw {
		out[k] = v
	}
	for _, d := range defs {
		if val, ok := out[d.Variable]; (!ok || val == nil) && d.DefaultValue.Location.Line > 0 {
			out[d.Variable] = evaluateASTValue(d.DefaultValue, nil)
		}
	}
	return out
}

func isSkippedByDirectives(dirs []*Directive, vars map[string]any) bool {
	for _, d := range dirs {
		switch d.Name {
		case "skip":
			if b, ok := evaluateASTValue(d.Arguments["if"], vars).(bool); ok && b {
				return true
			}
		case "include":
			if b, ok := evaluateASTValue(d.Arguments["if"], vars).(bool); ok && !b {
				return true
			}
		}
	}
	return false
}

func lookupFieldWeight(parentObj *ObjectType, fieldName string, weights map[string]int, defaultWeight int) int {
	if len(weights) > 0 {
		if parentObj != nil {
			if w, ok := weights[parentObj.Name()+"."+fieldName]; ok {
				return w
			}
		}
		if w, ok := weights[fieldName]; ok {
			return w
		}
	}
	return defaultWeight
}

func extractFieldMultiplier(
	field *Field,
	fieldDef *FieldDefinition,
	vars map[string]any,
	multArgs []string,
	defaultListMult int,
) (int, error) {
	for _, argName := range multArgs {
		if astVal, exists := field.Arguments[argName]; exists {
			raw := evaluateASTValue(astVal, vars)
			if n, ok := toIntMultiplier(raw); ok {
				if n < 0 {
					return 0, GraphQLError{
						Message:   fmt.Sprintf("negative list multiplier argument %q (%d) on field %q", argName, n, field.Name),
						Locations: []Location{field.Location},
					}
				}
				if n == 0 {
					return 1, nil
				}
				return n, nil
			}
		}
		if fieldDef != nil {
			if argCfg, ok := fieldDef.Args[argName]; ok && argCfg != nil && argCfg.DefaultValue != nil {
				if n, ok := toIntMultiplier(argCfg.DefaultValue); ok && n > 0 {
					return n, nil
				}
			}
		}
	}
	if fieldDef != nil && isListSchemaType(fieldDef.Type) && defaultListMult > 1 {
		return defaultListMult, nil
	}
	return 1, nil
}

func toIntMultiplier(v any) (int, bool) {
	switch tv := v.(type) {
	case int:
		return tv, true
	case int64:
		return int(tv), true
	case int32:
		return int(tv), true
	case float64:
		return int(tv), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(tv))
		if err == nil {
			return n, true
		}
	}
	return 0, false
}

func isListSchemaType(t Type) bool {
	if nn, ok := t.(*NonNullType); ok {
		return isListSchemaType(nn.OfType)
	}
	_, isList := t.(*ListType)
	return isList
}

func unwrapSchemaObjectType(schema *Schema, fd *FieldDefinition) *ObjectType {
	if fd == nil {
		return nil
	}
	cur := fd.Type
	for cur != nil {
		switch tv := cur.(type) {
		case *NonNullType:
			cur = tv.OfType
		case *ListType:
			cur = tv.OfType
		case *ObjectType:
			return tv
		default:
			if schema != nil && cur.Name() != "" {
				if obj, ok := schema.Type(cur.Name()).(*ObjectType); ok {
					return obj
				}
			}
			return nil
		}
	}
	return nil
}

// ============================================================================
// 2. Automatic Persisted Queries (APQ v1 Store & Executor)
// ============================================================================

// APQStats reports hit, miss, registration, mismatch, and eviction counters for an APQStore.
type APQStats struct {
	Hits           int64 `json:"hits"`
	Misses         int64 `json:"misses"`
	Registrations  int64 `json:"registrations"`
	HashMismatches int64 `json:"hashMismatches"`
	Evictions      int64 `json:"evictions"`
	Entries        int   `json:"entries"`
}

type apqNode struct {
	hash string
	q    string
	doc  *Document
	prev *apqNode
	next *apqNode
}

// APQStore is a concurrency-safe, bounded LRU cache mapping SHA-256 query digests
// to both raw GraphQL query strings and pre-parsed *Document ASTs.
type APQStore struct {
	mu       sync.Mutex
	capacity int
	items    map[string]*apqNode
	head     *apqNode
	tail     *apqNode

	hits           atomic.Int64
	misses         atomic.Int64
	registrations  atomic.Int64
	hashMismatches atomic.Int64
	evictions      atomic.Int64
}

// NewAPQStore constructs an APQStore with bounded LRU capacity (defaults to 1024 if maxEntries <= 0).
func NewAPQStore(maxEntries int) *APQStore {
	if maxEntries <= 0 {
		maxEntries = 1024
	}
	return &APQStore{
		capacity: maxEntries,
		items:    make(map[string]*apqNode),
	}
}

// ComputeQuerySHA256 returns the lowercase hexadecimal SHA-256 digest of query.
func ComputeQuerySHA256(query string) string {
	sum := sha256.Sum256([]byte(query))
	return hex.EncodeToString(sum[:])
}

// WithAPQExtension builds the standard GraphQL `extensions` map for APQ v1.
func WithAPQExtension(sha256Hash string) map[string]any {
	return map[string]any{
		"persistedQuery": map[string]any{
			"version":    1,
			"sha256Hash": sha256Hash,
		},
	}
}

// Get looks up sha256Hash in the APQStore and promotes it to MRU on hit.
func (st *APQStore) Get(sha256Hash string) (string, *Document, bool) {
	key := strings.ToLower(strings.TrimSpace(sha256Hash))
	st.mu.Lock()
	node, ok := st.items[key]
	if ok {
		st.moveToFrontLocked(node)
	}
	st.mu.Unlock()
	if !ok {
		return "", nil, false
	}
	return node.q, node.doc, true
}

// Put inserts or updates a verified (sha256Hash, query, parsedAST) entry in the APQStore.
func (st *APQStore) Put(sha256Hash string, query string, doc *Document) {
	key := strings.ToLower(strings.TrimSpace(sha256Hash))
	st.mu.Lock()
	defer st.mu.Unlock()
	if existing, ok := st.items[key]; ok {
		existing.q = query
		existing.doc = doc
		st.moveToFrontLocked(existing)
		return
	}
	node := &apqNode{
		hash: key,
		q:    query,
		doc:  doc,
	}
	st.items[key] = node
	st.pushFrontLocked(node)
	for len(st.items) > st.capacity && st.tail != nil {
		victim := st.tail
		st.removeLocked(victim)
		delete(st.items, victim.hash)
		st.evictions.Add(1)
	}
}

// Len returns the current number of cached persisted queries.
func (st *APQStore) Len() int {
	st.mu.Lock()
	n := len(st.items)
	st.mu.Unlock()
	return n
}

// Stats returns a snapshot of APQStore telemetry counters.
func (st *APQStore) Stats() APQStats {
	return APQStats{
		Hits:           st.hits.Load(),
		Misses:         st.misses.Load(),
		Registrations:  st.registrations.Load(),
		HashMismatches: st.hashMismatches.Load(),
		Evictions:      st.evictions.Load(),
		Entries:        st.Len(),
	}
}

func (st *APQStore) pushFrontLocked(n *apqNode) {
	n.prev = nil
	n.next = st.head
	if st.head != nil {
		st.head.prev = n
	}
	st.head = n
	if st.tail == nil {
		st.tail = n
	}
}

func (st *APQStore) removeLocked(n *apqNode) {
	if n.prev != nil {
		n.prev.next = n.next
	} else if st.head == n {
		st.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else if st.tail == n {
		st.tail = n.prev
	}
	n.prev = nil
	n.next = nil
}

func (st *APQStore) moveToFrontLocked(n *apqNode) {
	if st.head == n {
		return
	}
	st.removeLocked(n)
	st.pushFrontLocked(n)
}

// ExecuteWithAPQ executes req using the Automatic Persisted Queries (APQ v1) SHA-256 protocol:
//   - Hash-only cache miss -> PersistedQueryNotFound
//   - {query, sha256Hash} with sha256(query) != sha256Hash -> PersistedQueryHashMismatch
//   - {query, sha256Hash} valid -> registers & caches parsed AST, then executes
//   - Hash-only cache hit -> executes directly from cached *Document AST without re-parsing
func ExecuteWithAPQ(ctx context.Context, schema *Schema, store *APQStore, req Request) Response {
	if schema == nil {
		return Response{Errors: []GraphQLError{{Message: "schema is nil"}}}
	}
	if store == nil {
		return schema.Execute(ctx, req)
	}
	pqRaw, hasAPQ := req.Extensions["persistedQuery"]
	if !hasAPQ || pqRaw == nil {
		return schema.Execute(ctx, req)
	}

	version, hashHex, ok := parseAPQExtension(pqRaw)
	if !ok || version != 1 {
		return Response{
			Errors: []GraphQLError{{
				Message: "PersistedQueryNotSupported: version must be 1",
				Extensions: map[string]any{
					"code": ErrCodePersistedQueryNotSupported,
				},
			}},
		}
	}

	hashHex = strings.ToLower(strings.TrimSpace(hashHex))
	if len(hashHex) != 64 {
		store.hashMismatches.Add(1)
		return Response{
			Errors: []GraphQLError{{
				Message: "PersistedQueryHashMismatch: invalid sha256Hash",
				Extensions: map[string]any{
					"code": ErrCodePersistedQueryHashMismatch,
				},
			}},
		}
	}

	if req.Query == "" {
		_, cachedDoc, found := store.Get(hashHex)
		if !found {
			store.misses.Add(1)
			return Response{
				Errors: []GraphQLError{{
					Message: "PersistedQueryNotFound",
					Extensions: map[string]any{
						"code": ErrCodePersistedQueryNotFound,
					},
				}},
			}
		}
		store.hits.Add(1)
		return schema.executeParsedDocument(ctx, cachedDoc, req)
	}

	actualHash := ComputeQuerySHA256(req.Query)
	if subtle.ConstantTimeCompare([]byte(actualHash), []byte(hashHex)) != 1 {
		store.hashMismatches.Add(1)
		return Response{
			Errors: []GraphQLError{{
				Message: "PersistedQueryHashMismatch: provided sha does not match query",
				Extensions: map[string]any{
					"code": ErrCodePersistedQueryHashMismatch,
				},
			}},
		}
	}

	if _, cachedDoc, found := store.Get(actualHash); found {
		store.hits.Add(1)
		return schema.executeParsedDocument(ctx, cachedDoc, req)
	}

	doc, err := Parse(req.Query)
	if err != nil {
		return errorToResponse(err)
	}
	store.Put(actualHash, req.Query, doc)
	store.registrations.Add(1)
	return schema.executeParsedDocument(ctx, doc, req)
}

// ExecuteWithAPQ is a convenience method on *Schema delegating to ExecuteWithAPQ.
func (s *Schema) ExecuteWithAPQ(ctx context.Context, store *APQStore, req Request) Response {
	return ExecuteWithAPQ(ctx, s, store, req)
}

func parseAPQExtension(raw any) (version int, sha256Hash string, ok bool) {
	m, isMap := raw.(map[string]any)
	if !isMap {
		return 0, "", false
	}
	h, _ := m["sha256Hash"].(string)
	switch v := m["version"].(type) {
	case int:
		return v, h, true
	case int64:
		return int(v), h, true
	case float64:
		return int(v), h, true
	default:
		return 0, h, false
	}
}

func errorToResponse(err error) Response {
	if gqlErr, ok := err.(GraphQLError); ok {
		return Response{Errors: []GraphQLError{gqlErr}}
	}
	return Response{Errors: []GraphQLError{{Message: err.Error()}}}
}

func (s *Schema) executeParsedDocument(ctx context.Context, doc *Document, req Request) Response {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.loaderFactory != nil && LoadersFromContext(ctx) == nil {
		ctx = WithLoaders(ctx, s.loaderFactory(ctx))
	}

	op, gErr := selectOperation(doc, req.OperationName)
	if gErr != nil {
		return Response{Errors: []GraphQLError{*gErr}}
	}
	if err := validateDepth(doc, op.SelectionSet, 1, s.maxDepth); err != nil {
		return errorToResponse(err)
	}
	vars, varErr := coerceVariableValues(op.VariableDefinitions, req.Variables)
	if varErr != nil {
		return Response{Errors: []GraphQLError{*varErr}}
	}

	ec := &executionContext{
		ctx:       ctx,
		schema:    s,
		doc:       doc,
		operation: op,
		variables: vars,
		rootValue: req.RootValue,
	}

	switch op.Operation {
	case OperationQuery:
		data, ok := ec.executeSelectionSet(ctx, s.query, req.RootValue, op.SelectionSet, nil, true)
		if !ok {
			return Response{Data: nil, Errors: ec.errors}
		}
		return Response{Data: data, Errors: ec.errors}
	case OperationMutation:
		mutType := s.MutationType()
		if mutType == nil {
			return Response{
				Errors: []GraphQLError{{
					Message:   "schema is not configured for mutations",
					Locations: []Location{op.Location},
				}},
			}
		}
		data, ok := ec.executeSelectionSet(ctx, mutType, req.RootValue, op.SelectionSet, nil, false)
		if !ok {
			return Response{Data: nil, Errors: ec.errors}
		}
		return Response{Data: data, Errors: ec.errors}
	case OperationSubscription:
		return Response{
			Errors: []GraphQLError{{
				Message:   "subscription operations must be executed via Schema.Subscribe",
				Locations: []Location{op.Location},
			}},
		}
	default:
		return Response{
			Errors: []GraphQLError{{
				Message:   fmt.Sprintf("unsupported operation type %q", op.Operation),
				Locations: []Location{op.Location},
			}},
		}
	}
}

// ============================================================================
// 3. Incremental Delivery @defer Stream Execution
// ============================================================================

// IncrementalInitialResponse is the immediate initial payload returned by ExecuteIncrementalDefer.
type IncrementalInitialResponse struct {
	Data       any            `json:"data,omitempty"`
	Errors     []GraphQLError `json:"errors,omitempty"`
	HasNext    bool           `json:"hasNext"`
	Extensions map[string]any `json:"extensions,omitempty"`
}

// IncrementalPatch is a streamed incremental delivery chunk yielded for each @defer fragment.
type IncrementalPatch struct {
	Path       []any          `json:"path"`
	Label      string         `json:"label,omitempty"`
	Data       map[string]any `json:"data,omitempty"`
	Errors     []GraphQLError `json:"errors,omitempty"`
	HasNext    bool           `json:"hasNext"`
	Extensions map[string]any `json:"extensions,omitempty"`
}

type deferredFragmentTask struct {
	path       []any
	label      string
	objType    *ObjectType
	source     any
	selections []Selection
}

type incrementalRunner struct {
	ec    *executionContext
	mu    sync.Mutex
	tasks []deferredFragmentTask
}

func (ir *incrementalRunner) enqueueDeferred(task deferredFragmentTask) {
	ir.mu.Lock()
	ir.tasks = append(ir.tasks, task)
	ir.mu.Unlock()
}

func (ir *incrementalRunner) drainTasks() []deferredFragmentTask {
	ir.mu.Lock()
	out := ir.tasks
	ir.tasks = nil
	ir.mu.Unlock()
	return out
}

func (ir *incrementalRunner) inspectDeferDirective(dirs []*Directive) (isDeferred bool, label string) {
	for _, d := range dirs {
		if d.Name != "defer" {
			continue
		}
		if astIf, hasIf := d.Arguments["if"]; hasIf {
			if b, ok := evaluateASTValue(astIf, ir.ec.variables).(bool); ok && !b {
				return false, ""
			}
		}
		if astLabel, hasLabel := d.Arguments["label"]; hasLabel {
			if s, ok := evaluateASTValue(astLabel, ir.ec.variables).(string); ok {
				label = s
			}
		}
		return true, label
	}
	return false, ""
}

func (ir *incrementalRunner) collectIncrementalFields(
	runtimeType *ObjectType,
	source any,
	path []any,
	selections []Selection,
	visitedFragments map[string]bool,
) []groupedFieldEntry {
	var order []string
	byKey := make(map[string][]*Field)

	var collect func(sels []Selection)
	collect = func(sels []Selection) {
		for _, sel := range sels {
			switch tv := sel.(type) {
			case *Field:
				if !ir.ec.shouldIncludeNode(tv.Directives) {
					continue
				}
				rk := tv.ResponseKey()
				if _, seen := byKey[rk]; !seen {
					order = append(order, rk)
				}
				byKey[rk] = append(byKey[rk], tv)

			case *InlineFragment:
				if !ir.ec.shouldIncludeNode(tv.Directives) {
					continue
				}
				if tv.TypeCondition != "" && !ir.ec.doesFragmentTypeApply(runtimeType, tv.TypeCondition) {
					continue
				}
				if deferred, label := ir.inspectDeferDirective(tv.Directives); deferred {
					ir.enqueueDeferred(deferredFragmentTask{
						path:       cloneAnyPath(path),
						label:      label,
						objType:    runtimeType,
						source:     source,
						selections: tv.SelectionSet,
					})
					continue
				}
				collect(tv.SelectionSet)

			case *FragmentSpread:
				if !ir.ec.shouldIncludeNode(tv.Directives) {
					continue
				}
				frag, ok := ir.ec.doc.Fragments[tv.Name]
				if !ok {
					continue
				}
				if !ir.ec.shouldIncludeNode(frag.Directives) {
					continue
				}
				if frag.TypeCondition != "" && !ir.ec.doesFragmentTypeApply(runtimeType, frag.TypeCondition) {
					continue
				}
				if deferred, label := ir.inspectDeferDirective(tv.Directives); deferred {
					ir.enqueueDeferred(deferredFragmentTask{
						path:       cloneAnyPath(path),
						label:      label,
						objType:    runtimeType,
						source:     source,
						selections: frag.SelectionSet,
					})
					continue
				}
				if visitedFragments[tv.Name] {
					continue
				}
				visitedFragments[tv.Name] = true
				collect(frag.SelectionSet)
			}
		}
	}

	collect(selections)
	out := make([]groupedFieldEntry, len(order))
	for i, rk := range order {
		out[i] = groupedFieldEntry{
			responseKey: rk,
			fields:      byKey[rk],
		}
	}
	return out
}

func (ir *incrementalRunner) executeSelectionSet(
	ctx context.Context,
	objType *ObjectType,
	source any,
	selections []Selection,
	path []any,
	parallel bool,
) (map[string]any, bool) {
	grouped := ir.collectIncrementalFields(objType, source, path, selections, make(map[string]bool))
	resultMap := make(map[string]any, len(grouped))

	if !parallel || len(grouped) <= 1 {
		for _, entry := range grouped {
			fieldPath := appendPath(path, entry.responseKey)
			val, ok := ir.executeField(ctx, objType, source, entry.fields, fieldPath)
			if !ok {
				return nil, false
			}
			resultMap[entry.responseKey] = val
		}
		return resultMap, true
	}

	type fieldOutcome struct {
		key   string
		val   any
		valid bool
	}
	outcomes := make([]fieldOutcome, len(grouped))
	var wg sync.WaitGroup
	wg.Add(len(grouped))
	for i, entry := range grouped {
		go func(idx int, ent groupedFieldEntry) {
			defer wg.Done()
			fieldPath := appendPath(path, ent.responseKey)
			val, ok := ir.executeField(ctx, objType, source, ent.fields, fieldPath)
			outcomes[idx] = fieldOutcome{key: ent.responseKey, val: val, valid: ok}
		}(i, entry)
	}
	wg.Wait()

	for _, out := range outcomes {
		if !out.valid {
			return nil, false
		}
		resultMap[out.key] = out.val
	}
	return resultMap, true
}

func (ir *incrementalRunner) executeField(
	ctx context.Context,
	parentType *ObjectType,
	source any,
	fields []*Field,
	path []any,
) (any, bool) {
	firstField := fields[0]
	fieldName := firstField.Name

	switch fieldName {
	case "__typename":
		return parentType.Name(), true
	case "__schema":
		if parentType == ir.ec.schema.query {
			return ir.ec.resolveIntrospectionSchema(ctx, fields, path)
		}
	case "__type":
		if parentType == ir.ec.schema.query {
			return ir.ec.resolveIntrospectionType(ctx, firstField, fields, path)
		}
	}

	fieldDef := parentType.Fields()[fieldName]
	if fieldDef == nil {
		ir.ec.addError(GraphQLError{
			Message:   fmt.Sprintf("cannot query field %q on type %q", fieldName, parentType.Name()),
			Locations: []Location{firstField.Location},
			Path:      path,
		})
		return nil, true
	}

	args := ir.ec.coerceArgumentValues(fieldDef.Args, firstField.Arguments)
	var resolved any
	var err error
	if fieldDef.Resolve != nil {
		resolved, err = fieldDef.Resolve(ctx, ResolveParams{
			Source:  source,
			Args:    args,
			Context: ctx,
			Info: ResolveInfo{
				FieldName:  fieldName,
				Path:       path,
				ParentType: parentType,
				ReturnType: fieldDef.Type,
				Operation:  ir.ec.operation,
				Schema:     ir.ec.schema,
				Fragments:  ir.ec.doc.Fragments,
				Variables:  ir.ec.variables,
			},
		})
	} else {
		resolved, err = defaultFieldResolver(ctx, source, fieldName)
	}

	if err != nil {
		ir.ec.addError(GraphQLError{
			Message:   err.Error(),
			Locations: []Location{firstField.Location},
			Path:      path,
		})
		if _, isNonNull := fieldDef.Type.(*NonNullType); isNonNull {
			return nil, false
		}
		return nil, true
	}

	return ir.completeValue(ctx, fieldDef.Type, fields, resolved, path)
}

func (ir *incrementalRunner) completeValue(
	ctx context.Context,
	fieldType Type,
	fields []*Field,
	result any,
	path []any,
) (any, bool) {
	if nonNull, ok := fieldType.(*NonNullType); ok {
		completed, valid := ir.completeValue(ctx, nonNull.OfType, fields, result, path)
		if !valid || completed == nil {
			ir.ec.addError(GraphQLError{
				Message:   fmt.Sprintf("cannot return null for non-nullable field %q", fields[0].Name),
				Locations: []Location{fields[0].Location},
				Path:      path,
			})
			return nil, false
		}
		return completed, true
	}

	if isNilValue(result) {
		return nil, true
	}

	switch tv := fieldType.(type) {
	case *ListType:
		rv := reflect.ValueOf(result)
		for rv.Kind() == reflect.Pointer {
			if rv.IsNil() {
				return nil, true
			}
			rv = rv.Elem()
		}
		if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
			ir.ec.addError(GraphQLError{
				Message:   fmt.Sprintf("expected iterable list for field %q, got %T", fields[0].Name, result),
				Locations: []Location{fields[0].Location},
				Path:      path,
			})
			return nil, true
		}
		n := rv.Len()
		out := make([]any, n)
		// Execute sequentially across list items so deferred task ordering is deterministic by index!
		for i := 0; i < n; i++ {
			elemPath := appendPath(path, i)
			completed, valid := ir.completeValue(ctx, tv.OfType, fields, rv.Index(i).Interface(), elemPath)
			if !valid {
				return nil, false
			}
			out[i] = completed
		}
		return out, true

	case *ScalarType:
		if tv.cfg.Serialize != nil {
			return tv.cfg.Serialize(result), true
		}
		return result, true

	case *EnumType:
		str := fmt.Sprint(result)
		for k, v := range tv.Values() {
			if k == str || fmt.Sprint(v.Value) == str {
				return k, true
			}
		}
		return str, true

	case *ObjectType:
		subSelections := mergeSelectionSets(fields)
		return ir.executeSelectionSet(ctx, tv, result, subSelections, path, true)

	case *InterfaceType:
		runtimeObj := ir.ec.resolveAbstractObjectType(tv.cfg.ResolveType, result)
		if runtimeObj == nil {
			ir.ec.addError(GraphQLError{
				Message:   fmt.Sprintf("could not resolve concrete ObjectType for interface %q", tv.Name()),
				Locations: []Location{fields[0].Location},
				Path:      path,
			})
			return nil, true
		}
		subSelections := mergeSelectionSets(fields)
		return ir.executeSelectionSet(ctx, runtimeObj, result, subSelections, path, true)

	case *UnionType:
		runtimeObj := ir.ec.resolveAbstractObjectType(tv.cfg.ResolveType, result)
		if runtimeObj == nil {
			ir.ec.addError(GraphQLError{
				Message:   fmt.Sprintf("could not resolve concrete ObjectType for union %q", tv.Name()),
				Locations: []Location{fields[0].Location},
				Path:      path,
			})
			return nil, true
		}
		subSelections := mergeSelectionSets(fields)
		return ir.executeSelectionSet(ctx, runtimeObj, result, subSelections, path, true)

	default:
		return result, true
	}
}

func cloneAnyPath(p []any) []any {
	if len(p) == 0 {
		return []any{}
	}
	out := make([]any, len(p))
	copy(out, p)
	return out
}

// ExecuteIncrementalDefer executes non-deferred fields immediately into IncrementalInitialResponse
// and streams subsequent IncrementalPatch chunks (`path`, `label`, `data`, `errors`, `hasNext`)
// for `@defer`-annotated inline and named fragments.
func ExecuteIncrementalDefer(
	ctx context.Context,
	schema *Schema,
	req Request,
) (IncrementalInitialResponse, <-chan IncrementalPatch, error) {
	if schema == nil {
		return IncrementalInitialResponse{}, nil, GraphQLError{Message: "schema is nil"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if schema.loaderFactory != nil && LoadersFromContext(ctx) == nil {
		ctx = WithLoaders(ctx, schema.loaderFactory(ctx))
	}

	doc, err := Parse(req.Query)
	if err != nil {
		return IncrementalInitialResponse{}, nil, err
	}
	op, gErr := selectOperation(doc, req.OperationName)
	if gErr != nil {
		return IncrementalInitialResponse{}, nil, *gErr
	}
	if err := validateDepth(doc, op.SelectionSet, 1, schema.maxDepth); err != nil {
		return IncrementalInitialResponse{}, nil, err
	}
	vars, varErr := coerceVariableValues(op.VariableDefinitions, req.Variables)
	if varErr != nil {
		return IncrementalInitialResponse{}, nil, *varErr
	}

	var rootObj *ObjectType
	parallelRoot := true
	switch op.Operation {
	case OperationQuery:
		rootObj = schema.QueryType()
	case OperationMutation:
		rootObj = schema.MutationType()
		parallelRoot = false
		if rootObj == nil {
			return IncrementalInitialResponse{}, nil, GraphQLError{
				Message:   "schema is not configured for mutations",
				Locations: []Location{op.Location},
			}
		}
	default:
		return IncrementalInitialResponse{}, nil, GraphQLError{
			Message:   fmt.Sprintf("ExecuteIncrementalDefer supports query and mutation operations, got %q", op.Operation),
			Locations: []Location{op.Location},
		}
	}

	ec := &executionContext{
		ctx:       ctx,
		schema:    schema,
		doc:       doc,
		operation: op,
		variables: vars,
		rootValue: req.RootValue,
	}
	ir := &incrementalRunner{ec: ec}
	initialData, valid := ir.executeSelectionSet(ctx, rootObj, req.RootValue, op.SelectionSet, nil, parallelRoot)
	if !valid {
		closedCh := make(chan IncrementalPatch)
		close(closedCh)
		return IncrementalInitialResponse{
			Data:    nil,
			Errors:  ec.errors,
			HasNext: false,
		}, closedCh, nil
	}

	pending := ir.drainTasks()
	if len(pending) == 0 {
		closedCh := make(chan IncrementalPatch)
		close(closedCh)
		return IncrementalInitialResponse{
			Data:    initialData,
			Errors:  ec.errors,
			HasNext: false,
		}, closedCh, nil
	}

	initialResp := IncrementalInitialResponse{
		Data:    initialData,
		Errors:  append([]GraphQLError(nil), ec.errors...),
		HasNext: true,
	}

	patchCh := make(chan IncrementalPatch, len(pending))
	go func(queue []deferredFragmentTask) {
		defer close(patchCh)
		for len(queue) > 0 {
			if ctx.Err() != nil {
				return
			}
			task := queue[0]
			queue = queue[1:]

			patchEC := &executionContext{
				ctx:       ctx,
				schema:    schema,
				doc:       doc,
				operation: op,
				variables: vars,
				rootValue: task.source,
			}
			patchIR := &incrementalRunner{ec: patchEC}
			patchData, ok := patchIR.executeSelectionSet(ctx, task.objType, task.source, task.selections, task.path, true)
			nested := patchIR.drainTasks()
			if len(nested) > 0 {
				queue = append(queue, nested...)
			}
			if !ok {
				patchData = nil
			}
			patch := IncrementalPatch{
				Path:    task.path,
				Label:   task.label,
				Data:    patchData,
				Errors:  patchEC.errors,
				HasNext: len(queue) > 0,
			}
			select {
			case patchCh <- patch:
			case <-ctx.Done():
				return
			}
		}
	}(pending)

	return initialResp, patchCh, nil
}

// ExecuteIncrementalDefer is a convenience method on *Schema delegating to ExecuteIncrementalDefer.
func (s *Schema) ExecuteIncrementalDefer(
	ctx context.Context,
	req Request,
) (IncrementalInitialResponse, <-chan IncrementalPatch, error) {
	return ExecuteIncrementalDefer(ctx, s, req)
}
