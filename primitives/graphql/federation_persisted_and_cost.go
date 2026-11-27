package graphql

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// FederationCapabilitiesVersion identifies the Apollo Federation v2, Trusted Document,
// and Static AST Cost Analyzer capability revision of github.com/ericsonweah/rawgo/primitives/graphql.
const FederationCapabilitiesVersion = "0.2.0"

var (
	// ErrUntrustedDocument indicates an ad-hoc query or unregistered document hash was rejected
	// by TrustedDocumentStore in strict allowlist mode.
	ErrUntrustedDocument = errors.New("graphql: document is not registered in TrustedDocumentStore")
	// ErrASTCostExceeded indicates a GraphQL document exceeded configured ASTCostBudget limits.
	ErrASTCostExceeded = errors.New("graphql: query exceeded static AST cost budget")
)

// ============================================================================
// 1. Apollo Federation v2 Subgraph & Multi-Subgraph FederationGateway
// ============================================================================

// EntityRepresentation is a single Apollo Federation `_Any` entity key map
// containing `"__typename"` plus `@key` fields (e.g. `{"__typename":"User","id":"u-1"}`).
type EntityRepresentation map[string]any

// EntityBatchResolverFunc resolves a batch of EntityRepresentations for a single `__typename`
// in exact input slice order.
type EntityBatchResolverFunc func(ctx context.Context, reps []EntityRepresentation) ([]map[string]any, error)

// SubgraphConfig configures an Apollo Federation v2 FederatedSubgraph.
type SubgraphConfig struct {
	Name            string
	SDL             string
	Schema          *Schema
	EntityKeys      map[string]string // typename -> primary key field name (e.g. "User" -> "id")
	EntityResolvers map[string]EntityBatchResolverFunc
}

// FederatedSubgraph wraps a standalone GraphQL *Schema with `_service { sdl }` and
// batched `_entities(representations: [JSON!]!)` resolution.
type FederatedSubgraph struct {
	name            string
	sdl             string
	schema          *Schema
	entityKeys      map[string]string
	entityResolvers map[string]EntityBatchResolverFunc
}

// NewFederatedSubgraph attaches `_service` and `_entities` onto cfg.Schema and returns a FederatedSubgraph.
func NewFederatedSubgraph(cfg SubgraphConfig) (*FederatedSubgraph, error) {
	if cfg.Schema == nil {
		return nil, errors.New("graphql: SubgraphConfig.Schema must not be nil")
	}
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = "subgraph"
	}
	keys := make(map[string]string, len(cfg.EntityKeys))
	for k, v := range cfg.EntityKeys {
		keys[k] = v
	}
	resolvers := make(map[string]EntityBatchResolverFunc, len(cfg.EntityResolvers))
	for k, v := range cfg.EntityResolvers {
		resolvers[k] = v
	}

	sg := &FederatedSubgraph{
		name:            name,
		sdl:             cfg.SDL,
		schema:          cfg.Schema,
		entityKeys:      keys,
		entityResolvers: resolvers,
	}

	serviceObj := NewObject(ObjectConfig{
		Name: "_Service",
		Fields: FieldMap{
			"sdl": {
				Type: GraphQLString,
				Resolve: func(_ context.Context, _ ResolveParams) (any, error) {
					return sg.sdl, nil
				},
			},
		},
	})
	cfg.Schema.RegisterType(serviceObj)
	cfg.Schema.QueryType().AddField("_service", &FieldDefinition{
		Name: "_service",
		Type: NewNonNull(serviceObj),
		Resolve: func(_ context.Context, _ ResolveParams) (any, error) {
			return map[string]any{"sdl": sg.sdl}, nil
		},
	})
	cfg.Schema.QueryType().AddField("_entities", &FieldDefinition{
		Name: "_entities",
		Type: NewNonNull(NewList(GraphQLJSON)),
		Args: ArgumentConfigMap{
			"representations": {
				Type: NewNonNull(NewList(NewNonNull(GraphQLJSON))),
			},
		},
		Resolve: func(ctx context.Context, p ResolveParams) (any, error) {
			rawList, _ := p.Args["representations"].([]any)
			reps := make([]EntityRepresentation, 0, len(rawList))
			for _, item := range rawList {
				switch m := item.(type) {
				case map[string]any:
					reps = append(reps, EntityRepresentation(m))
				case EntityRepresentation:
					reps = append(reps, m)
				default:
					reps = append(reps, EntityRepresentation{})
				}
			}
			resolved, err := sg.ResolveEntities(ctx, reps)
			if err != nil {
				return nil, err
			}
			out := make([]any, len(resolved))
			for i, r := range resolved {
				out[i] = r
			}
			return out, nil
		},
	})

	return sg, nil
}

// Name returns the subgraph identifier.
func (sg *FederatedSubgraph) Name() string { return sg.name }

// Schema returns the underlying GraphQL *Schema.
func (sg *FederatedSubgraph) Schema() *Schema { return sg.schema }

// ResolveEntities groups representations by `__typename`, invokes each registered
// EntityBatchResolverFunc once per typename batch, and scatters results back to input order.
func (sg *FederatedSubgraph) ResolveEntities(ctx context.Context, reps []EntityRepresentation) ([]map[string]any, error) {
	if len(reps) == 0 {
		return nil, nil
	}
	out := make([]map[string]any, len(reps))
	byType := make(map[string][]int)
	for i, r := range reps {
		tn, _ := r["__typename"].(string)
		if tn == "" {
			continue
		}
		byType[tn] = append(byType[tn], i)
	}

	for tn, indices := range byType {
		resolver, ok := sg.entityResolvers[tn]
		if !ok || resolver == nil {
			continue
		}
		batch := make([]EntityRepresentation, len(indices))
		for j, origIdx := range indices {
			batch[j] = reps[origIdx]
		}
		batchOut, err := resolver(ctx, batch)
		if err != nil {
			return nil, err
		}
		if len(batchOut) != len(indices) {
			return nil, fmt.Errorf("graphql: entity resolver %q returned %d items for %d representations", tn, len(batchOut), len(indices))
		}
		for j, origIdx := range indices {
			out[origIdx] = batchOut[j]
		}
	}
	return out, nil
}

// FederationGateway composes multiple FederatedSubgraphs into a unified supergraph
// execution planner supporting cross-subgraph `@key` entity joins in O(subgraphs) batches.
type FederationGateway struct {
	subgraphs []*FederatedSubgraph
}

// NewFederationGateway creates a FederationGateway across subgraphs.
func NewFederationGateway(subgraphs ...*FederatedSubgraph) (*FederationGateway, error) {
	var clean []*FederatedSubgraph
	for _, sg := range subgraphs {
		if sg != nil && sg.schema != nil {
			clean = append(clean, sg)
		}
	}
	if len(clean) == 0 {
		return nil, errors.New("graphql: FederationGateway requires at least one non-nil FederatedSubgraph")
	}
	return &FederationGateway{subgraphs: clean}, nil
}

// ComposedSDL concatenates subgraph SDLs in deterministic registration order.
func (gw *FederationGateway) ComposedSDL() string {
	parts := make([]string, 0, len(gw.subgraphs))
	for _, sg := range gw.subgraphs {
		if strings.TrimSpace(sg.sdl) != "" {
			parts = append(parts, fmt.Sprintf("# --- subgraph: %s ---\n%s", sg.name, strings.TrimSpace(sg.sdl)))
		}
	}
	return strings.Join(parts, "\n\n")
}

func unwrapNamedObject(t Type) *ObjectType {
	for t != nil {
		switch tv := t.(type) {
		case *NonNullType:
			t = tv.OfType
		case *ListType:
			t = tv.OfType
		case *ObjectType:
			return tv
		default:
			return nil
		}
	}
	return nil
}

// Execute plans and executes a federated query across owning subgraphs and merges
// cross-subgraph entity extensions via batched ResolveEntities calls.
func (gw *FederationGateway) Execute(ctx context.Context, req Request) Response {
	doc, err := Parse(req.Query)
	if err != nil {
		var gErr GraphQLError
		if errors.As(err, &gErr) {
			return Response{Errors: []GraphQLError{gErr}}
		}
		return Response{Errors: []GraphQLError{{Message: err.Error()}}}
	}
	if len(doc.Operations) == 0 {
		return Response{Errors: []GraphQLError{{Message: "document contains no operations"}}}
	}
	op := doc.Operations[0]
	if req.OperationName != "" {
		for _, cand := range doc.Operations {
			if cand.Name == req.OperationName {
				op = cand
				break
			}
		}
	}

	mergedData := make(map[string]any)
	var allErrs []GraphQLError

	for _, sel := range op.SelectionSet {
		rootField, ok := sel.(*Field)
		if !ok {
			continue
		}
		var ownerSG *FederatedSubgraph
		var rootFD *FieldDefinition
		for _, sg := range gw.subgraphs {
			if fd := sg.schema.QueryType().Fields()[rootField.Name]; fd != nil {
				ownerSG = sg
				rootFD = fd
				break
			}
		}
		if ownerSG == nil || rootFD == nil {
			allErrs = append(allErrs, GraphQLError{Message: fmt.Sprintf("root field %q is not defined on any subgraph", rootField.Name)})
			continue
		}

		retObj := unwrapNamedObject(rootFD.Type)
		ownerFields := FieldMap{}
		keyField := "id"
		typeName := ""
		if retObj != nil {
			typeName = retObj.Name()
			ownerFields = retObj.Fields()
			if kf, ok := ownerSG.entityKeys[typeName]; ok && kf != "" {
				keyField = kf
			}
		}

		// Partition selection into owner subgraph fields vs extension subgraph fields
		var ownerSubSelections []string
		var extSelections []*Field
		needKey := false
		for _, childSel := range rootField.SelectionSet {
			cf, isF := childSel.(*Field)
			if !isF {
				continue
			}
			if cf.Name == "__typename" || ownerFields[cf.Name] != nil {
				ownerSubSelections = append(ownerSubSelections, formatFieldQuery(cf))
			} else {
				extSelections = append(extSelections, cf)
				needKey = true
			}
		}
		if needKey && typeName != "" {
			hasKey := false
			for _, s := range ownerSubSelections {
				if s == keyField {
					hasKey = true
					break
				}
			}
			if !hasKey {
				ownerSubSelections = append(ownerSubSelections, keyField)
			}
		}

		ownerQuery := buildRootFieldQuery(op, rootField, ownerSubSelections)
		subResp := ownerSG.schema.Execute(ctx, Request{
			Query:     ownerQuery,
			Variables: req.Variables,
		})
		allErrs = append(allErrs, subResp.Errors...)
		respMap, _ := subResp.Data.(map[string]any)
		if respMap == nil {
			continue
		}
		rootVal := respMap[rootField.ResponseKey()]

		// Resolve cross-subgraph entity extensions in batch!
		if len(extSelections) > 0 && typeName != "" && rootVal != nil {
			if err := gw.enrichFederationEntities(ctx, typeName, keyField, rootVal, extSelections); err != nil {
				allErrs = append(allErrs, GraphQLError{Message: err.Error()})
			}
		}
		mergedData[rootField.ResponseKey()] = rootVal
	}

	return Response{
		Data:   mergedData,
		Errors: allErrs,
	}
}

func (gw *FederationGateway) enrichFederationEntities(
	ctx context.Context,
	typeName, keyField string,
	rootVal any,
	extFields []*Field,
) error {
	var records []map[string]any
	switch tv := rootVal.(type) {
	case map[string]any:
		records = []map[string]any{tv}
	case []any:
		for _, elem := range tv {
			if m, ok := elem.(map[string]any); ok {
				records = append(records, m)
			}
		}
	}
	if len(records) == 0 {
		return nil
	}

	reps := make([]EntityRepresentation, len(records))
	for i, rec := range records {
		reps[i] = EntityRepresentation{
			"__typename": typeName,
			keyField:     rec[keyField],
		}
	}

	// Group extension fields by the subgraph that defines an EntityResolver for typeName
	for _, sg := range gw.subgraphs {
		if _, hasResolver := sg.entityResolvers[typeName]; !hasResolver {
			continue
		}
		extObj, _ := sg.schema.Type(typeName).(*ObjectType)
		var matched []*Field
		for _, ef := range extFields {
			if extObj == nil || extObj.Fields()[ef.Name] != nil {
				matched = append(matched, ef)
			}
		}
		if len(matched) == 0 {
			continue
		}
		resolved, err := sg.ResolveEntities(ctx, reps)
		if err != nil {
			return err
		}
		for i, extMap := range resolved {
			if extMap == nil {
				continue
			}
			for _, ef := range matched {
				if v, exists := extMap[ef.Name]; exists {
					records[i][ef.ResponseKey()] = v
				}
			}
		}
	}
	return nil
}

func formatFieldQuery(f *Field) string {
	var sb strings.Builder
	if f.Alias != "" {
		sb.WriteString(f.Alias)
		sb.WriteString(": ")
	}
	sb.WriteString(f.Name)
	if len(f.Arguments) > 0 {
		sb.WriteByte('(')
		keys := make([]string, 0, len(f.Arguments))
		for k := range f.Arguments {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for i, k := range keys {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(k)
			sb.WriteString(": ")
			sb.WriteString(formatASTValue(f.Arguments[k]))
		}
		sb.WriteByte(')')
	}
	if len(f.SelectionSet) > 0 {
		sb.WriteString(" { ")
		for i, child := range f.SelectionSet {
			if cf, ok := child.(*Field); ok {
				if i > 0 {
					sb.WriteByte(' ')
				}
				sb.WriteString(formatFieldQuery(cf))
			}
		}
		sb.WriteString(" }")
	}
	return sb.String()
}

func formatASTValue(v Value) string {
	switch v.Kind {
	case ValueVariable:
		return "$" + v.Raw
	case ValueString:
		return strconv.Quote(v.Raw)
	case ValueBoolean:
		if v.Bool {
			return "true"
		}
		return "false"
	case ValueNull:
		return "null"
	default:
		return v.Raw
	}
}

func buildRootFieldQuery(op *OperationDefinition, rf *Field, subSelections []string) string {
	var sb strings.Builder
	sb.WriteString("query")
	if len(op.VariableDefinitions) > 0 {
		sb.WriteByte('(')
		for i, vd := range op.VariableDefinitions {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteByte('$')
			sb.WriteString(vd.Variable)
			sb.WriteString(": ")
			sb.WriteString(vd.Type.String())
		}
		sb.WriteByte(')')
	}
	sb.WriteString(" { ")
	clone := *rf
	clone.SelectionSet = nil
	sb.WriteString(formatFieldQuery(&clone))
	if len(subSelections) > 0 {
		sb.WriteString(" { ")
		sb.WriteString(strings.Join(subSelections, " "))
		sb.WriteString(" }")
	}
	sb.WriteString(" }")
	return sb.String()
}

// ============================================================================
// 2. Trusted Persisted Document Store & Static AST Cost Budget Analyzer
// ============================================================================

// ASTCostBudget bounds static GraphQL AST depth, alias fan-out, and weighted field count.
type ASTCostBudget struct {
	MaxDepth       int            `json:"max_depth"`
	MaxAliases     int            `json:"max_aliases"`
	MaxTotalFields int            `json:"max_total_fields"`
	MaxCost        int            `json:"max_cost"`
	FieldWeights   map[string]int `json:"field_weights,omitempty"`
}

// ASTCostEstimate summarizes static pre-execution AST metrics for a GraphQL Document.
type ASTCostEstimate struct {
	MaxDepth    int `json:"max_depth"`
	Aliases     int `json:"aliases"`
	TotalFields int `json:"total_fields"`
	TotalCost   int `json:"total_cost"`
}

// EvaluateASTCost statically walks doc (expanding named & inline fragments with cycle guards)
// and verifies it against budget prior to resolver execution.
func EvaluateASTCost(doc *Document, budget ASTCostBudget) (ASTCostEstimate, error) {
	var est ASTCostEstimate
	if doc == nil {
		return est, nil
	}

	var walk func(sels []Selection, depth int, multiplier int, visitedFrags map[string]bool)
	walk = func(sels []Selection, depth int, multiplier int, visitedFrags map[string]bool) {
		if len(sels) == 0 {
			return
		}
		if depth > est.MaxDepth {
			est.MaxDepth = depth
		}
		for _, sel := range sels {
			switch node := sel.(type) {
			case *Field:
				est.TotalFields++
				if node.Alias != "" {
					est.Aliases++
				}
				w := 1
				if budget.FieldWeights != nil {
					if customW, ok := budget.FieldWeights[node.Name]; ok && customW >= 0 {
						w = customW
					}
				}
				localMult := multiplier
				for _, argName := range []string{"first", "last", "limit"} {
					if av, ok := node.Arguments[argName]; ok && av.Kind == ValueInt {
						if n, err := strconv.Atoi(av.Raw); err == nil && n > 1 {
							if n > 1000 {
								n = 1000
							}
							localMult = multiplier * n
						}
					}
				}
				est.TotalCost += w * localMult
				if len(node.SelectionSet) > 0 {
					walk(node.SelectionSet, depth+1, localMult, visitedFrags)
				}
			case *InlineFragment:
				walk(node.SelectionSet, depth, multiplier, visitedFrags)
			case *FragmentSpread:
				if visitedFrags[node.Name] {
					continue
				}
				if frag := doc.Fragments[node.Name]; frag != nil {
					visitedFrags[node.Name] = true
					walk(frag.SelectionSet, depth, multiplier, visitedFrags)
					delete(visitedFrags, node.Name)
				}
			}
		}
	}

	for _, op := range doc.Operations {
		walk(op.SelectionSet, 1, 1, make(map[string]bool))
	}

	if budget.MaxDepth > 0 && est.MaxDepth > budget.MaxDepth {
		return est, fmt.Errorf("%w: depth %d exceeds max %d", ErrASTCostExceeded, est.MaxDepth, budget.MaxDepth)
	}
	if budget.MaxAliases > 0 && est.Aliases > budget.MaxAliases {
		return est, fmt.Errorf("%w: alias count %d exceeds max %d", ErrASTCostExceeded, est.Aliases, budget.MaxAliases)
	}
	if budget.MaxTotalFields > 0 && est.TotalFields > budget.MaxTotalFields {
		return est, fmt.Errorf("%w: field count %d exceeds max %d", ErrASTCostExceeded, est.TotalFields, budget.MaxTotalFields)
	}
	if budget.MaxCost > 0 && est.TotalCost > budget.MaxCost {
		return est, fmt.Errorf("%w: estimated cost %d exceeds max %d", ErrASTCostExceeded, est.TotalCost, budget.MaxCost)
	}
	return est, nil
}

// TrustedDocumentStore manages pre-approved SHA-256 persisted GraphQL documents
// for production allowlist enforcement and zero-reparse hot execution.
type TrustedDocumentStore struct {
	allowAdHoc bool
	budget     ASTCostBudget

	mu   sync.RWMutex
	docs map[string]string

	hits      atomic.Uint64
	rejected  atomic.Uint64
}

// NewTrustedDocumentStore creates a SHA-256 persisted document registry.
// When allowAdHocQueries is false, ONLY pre-registered document hashes may execute.
func NewTrustedDocumentStore(allowAdHocQueries bool, budget ASTCostBudget) *TrustedDocumentStore {
	return &TrustedDocumentStore{
		allowAdHoc: allowAdHocQueries,
		budget:     budget,
		docs:       make(map[string]string),
	}
}

// Register validates query's syntax and static AST cost, stores it under its hex SHA-256 ID,
// and returns the 64-char SHA-256 document ID.
func (s *TrustedDocumentStore) Register(query string) (string, error) {
	doc, err := Parse(query)
	if err != nil {
		return "", err
	}
	if _, err := EvaluateASTCost(doc, s.budget); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(query))
	id := hex.EncodeToString(sum[:])
	s.mu.Lock()
	s.docs[id] = query
	s.mu.Unlock()
	return id, nil
}

// ExecuteTrusted resolves docID from the trusted allowlist (or adHocQuery when allowAdHocQueries is true),
// enforces ASTCostBudget, and executes against schema.
func (s *TrustedDocumentStore) ExecuteTrusted(
	ctx context.Context,
	schema *Schema,
	docID string,
	adHocQuery string,
	variables map[string]any,
) Response {
	cleanID := strings.TrimSpace(docID)
	var query string
	if cleanID != "" {
		s.mu.RLock()
		q, ok := s.docs[cleanID]
		s.mu.RUnlock()
		if !ok {
			s.rejected.Add(1)
			return Response{Errors: []GraphQLError{{Message: ErrUntrustedDocument.Error()}}}
		}
		s.hits.Add(1)
		query = q
	} else {
		if !s.allowAdHoc || strings.TrimSpace(adHocQuery) == "" {
			s.rejected.Add(1)
			return Response{Errors: []GraphQLError{{Message: ErrUntrustedDocument.Error()}}}
		}
		doc, err := Parse(adHocQuery)
		if err != nil {
			return Response{Errors: []GraphQLError{{Message: err.Error()}}}
		}
		if _, err := EvaluateASTCost(doc, s.budget); err != nil {
			s.rejected.Add(1)
			return Response{Errors: []GraphQLError{{Message: err.Error()}}}
		}
		query = adHocQuery
	}

	return schema.Execute(ctx, Request{
		Query:     query,
		Variables: variables,
	})
}
