package graphql

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Request represents a GraphQL execution request.
type Request struct {
	Query         string         `json:"query"`
	OperationName string         `json:"operationName,omitempty"`
	Variables     map[string]any `json:"variables,omitempty"`
	Extensions    map[string]any `json:"extensions,omitempty"`
	RootValue     any            `json:"-"`
}

// Response represents a specification-compliant GraphQL execution response.
type Response struct {
	Data       any            `json:"data,omitempty"`
	Errors     []GraphQLError `json:"errors,omitempty"`
	Extensions map[string]any `json:"extensions,omitempty"`
}

// HasErrors returns true if the response contains one or more GraphQLErrors.
func (r Response) HasErrors() bool {
	return len(r.Errors) > 0
}

type executionContext struct {
	ctx       context.Context
	schema    *Schema
	doc       *Document
	operation *OperationDefinition
	variables map[string]any
	rootValue any

	errMu  sync.Mutex
	errors []GraphQLError
}

func (ec *executionContext) addError(err GraphQLError) {
	ec.errMu.Lock()
	ec.errors = append(ec.errors, err)
	ec.errMu.Unlock()
}

// Execute parses, validates, and executes a GraphQL query or mutation Request against the Schema.
func (s *Schema) Execute(ctx context.Context, req Request) Response {
	if s == nil {
		return Response{
			Errors: []GraphQLError{{Message: "schema is nil"}},
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if s.loaderFactory != nil && LoadersFromContext(ctx) == nil {
		ctx = WithLoaders(ctx, s.loaderFactory(ctx))
	}

	doc, err := Parse(req.Query)
	if err != nil {
		if gqlErr, ok := err.(GraphQLError); ok {
			return Response{Errors: []GraphQLError{gqlErr}}
		}
		return Response{Errors: []GraphQLError{{Message: err.Error()}}}
	}

	op, gErr := selectOperation(doc, req.OperationName)
	if gErr != nil {
		return Response{Errors: []GraphQLError{*gErr}}
	}

	if err := validateDepth(doc, op.SelectionSet, 1, s.maxDepth); err != nil {
		if gqlErr, ok := err.(GraphQLError); ok {
			return Response{Errors: []GraphQLError{gqlErr}}
		}
		return Response{Errors: []GraphQLError{{Message: err.Error()}}}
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
		// Per GraphQL specification: top-level Mutation fields execute serially in document order!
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

// Subscribe validates and starts a real-time GraphQL subscription, returning a channel of Response payloads.
func (s *Schema) Subscribe(ctx context.Context, req Request) (<-chan Response, error) {
	if s == nil {
		return nil, GraphQLError{Message: "schema is nil"}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	doc, err := Parse(req.Query)
	if err != nil {
		return nil, err
	}

	op, gErr := selectOperation(doc, req.OperationName)
	if gErr != nil {
		return nil, *gErr
	}
	if op.Operation != OperationSubscription {
		return nil, GraphQLError{
			Message:   fmt.Sprintf("expected subscription operation, got %q", op.Operation),
			Locations: []Location{op.Location},
		}
	}
	if err := validateDepth(doc, op.SelectionSet, 1, s.maxDepth); err != nil {
		return nil, err
	}

	subType := s.SubscriptionType()
	if subType == nil {
		return nil, GraphQLError{
			Message:   "schema is not configured for subscriptions",
			Locations: []Location{op.Location},
		}
	}

	vars, varErr := coerceVariableValues(op.VariableDefinitions, req.Variables)
	if varErr != nil {
		return nil, *varErr
	}

	ec := &executionContext{
		ctx:       ctx,
		schema:    s,
		doc:       doc,
		operation: op,
		variables: vars,
		rootValue: req.RootValue,
	}

	grouped := ec.collectFields(subType, op.SelectionSet, make(map[string]bool))
	if len(grouped) != 1 {
		return nil, GraphQLError{
			Message:   "subscription operations must select exactly one root field",
			Locations: []Location{op.Location},
		}
	}

	rootEntry := grouped[0]
	rootFieldAST := rootEntry.fields[0]
	fieldDef := subType.Fields()[rootFieldAST.Name]
	if fieldDef == nil || fieldDef.Subscribe == nil {
		return nil, GraphQLError{
			Message:   fmt.Sprintf("subscription field %q is not defined on %s", rootFieldAST.Name, subType.Name()),
			Locations: []Location{rootFieldAST.Location},
		}
	}

	args := ec.coerceArgumentValues(fieldDef.Args, rootFieldAST.Arguments)
	sourceCh, err := fieldDef.Subscribe(ctx, ResolveParams{
		Source:  req.RootValue,
		Args:    args,
		Context: ctx,
		Info: ResolveInfo{
			FieldName:  rootFieldAST.Name,
			Path:       []any{rootEntry.responseKey},
			ParentType: subType,
			ReturnType: fieldDef.Type,
			Operation:  op,
			Schema:     s,
			Fragments:  doc.Fragments,
			Variables:  vars,
		},
	})
	if err != nil {
		return nil, GraphQLError{
			Message:   err.Error(),
			Locations: []Location{rootFieldAST.Location},
			Path:      []any{rootEntry.responseKey},
		}
	}

	outCh := make(chan Response, 16)
	go func() {
		defer close(outCh)
		for {
			select {
			case <-ctx.Done():
				return
			case evPayload, ok := <-sourceCh:
				if !ok {
					return
				}
				eventCtx := ctx
				if s.loaderFactory != nil {
					eventCtx = WithLoaders(ctx, s.loaderFactory(ctx))
				}
				eventEC := &executionContext{
					ctx:       eventCtx,
					schema:    s,
					doc:       doc,
					operation: op,
					variables: vars,
					rootValue: evPayload,
				}
				var resolved any
				if fieldDef.Resolve != nil {
					var rErr error
					resolved, rErr = fieldDef.Resolve(eventCtx, ResolveParams{
						Source:  evPayload,
						Args:    args,
						Context: eventCtx,
						Info: ResolveInfo{
							FieldName:  rootFieldAST.Name,
							Path:       []any{rootEntry.responseKey},
							ParentType: subType,
							ReturnType: fieldDef.Type,
							Operation:  op,
							Schema:     s,
							Fragments:  doc.Fragments,
							Variables:  vars,
						},
					})
					if rErr != nil {
						eventEC.addError(GraphQLError{
							Message:   rErr.Error(),
							Locations: []Location{rootFieldAST.Location},
							Path:      []any{rootEntry.responseKey},
						})
					}
				} else {
					resolved = evPayload
				}

				completed, valid := eventEC.completeValue(
					eventCtx,
					fieldDef.Type,
					rootEntry.fields,
					resolved,
					[]any{rootEntry.responseKey},
				)
				var resp Response
				if !valid {
					resp = Response{Data: nil, Errors: eventEC.errors}
				} else {
					resp = Response{
						Data: map[string]any{
							rootEntry.responseKey: completed,
						},
						Errors: eventEC.errors,
					}
				}
				select {
				case outCh <- resp:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return outCh, nil
}

func selectOperation(doc *Document, opName string) (*OperationDefinition, *GraphQLError) {
	if len(doc.Operations) == 0 {
		return nil, &GraphQLError{Message: "document contains no executable operations"}
	}
	if opName == "" {
		if len(doc.Operations) == 1 {
			return doc.Operations[0], nil
		}
		return nil, &GraphQLError{Message: "operationName is required when document contains multiple operations"}
	}
	for _, op := range doc.Operations {
		if op.Name == opName {
			return op, nil
		}
	}
	return nil, &GraphQLError{Message: fmt.Sprintf("unknown operation %q", opName)}
}

func validateDepth(doc *Document, sels []Selection, currentDepth, maxDepth int) error {
	if currentDepth > maxDepth {
		return GraphQLError{
			Message: fmt.Sprintf("query depth %d exceeds maximum allowed depth %d", currentDepth, maxDepth),
		}
	}
	for _, sel := range sels {
		switch tv := sel.(type) {
		case *Field:
			if len(tv.SelectionSet) > 0 {
				if err := validateDepth(doc, tv.SelectionSet, currentDepth+1, maxDepth); err != nil {
					return err
				}
			}
		case *InlineFragment:
			if err := validateDepth(doc, tv.SelectionSet, currentDepth, maxDepth); err != nil {
				return err
			}
		case *FragmentSpread:
			frag, ok := doc.Fragments[tv.Name]
			if !ok {
				return GraphQLError{
					Message:   fmt.Sprintf("unknown fragment %q", tv.Name),
					Locations: []Location{tv.Location},
				}
			}
			if err := validateDepth(doc, frag.SelectionSet, currentDepth, maxDepth); err != nil {
				return err
			}
		}
	}
	return nil
}

func coerceVariableValues(defs []*VariableDefinition, rawVars map[string]any) (map[string]any, *GraphQLError) {
	out := make(map[string]any)
	for k, v := range rawVars {
		out[k] = v
	}
	for _, def := range defs {
		val, exists := out[def.Variable]
		if (!exists || val == nil) && def.DefaultValue.Location.Line > 0 {
			val = evaluateASTValue(def.DefaultValue, nil)
			out[def.Variable] = val
			exists = true
		}
		if def.Type.NonNull && (!exists || val == nil) {
			return nil, &GraphQLError{
				Message:   fmt.Sprintf("variable \"$%s\" of required type %q was not provided", def.Variable, def.Type.String()),
				Locations: []Location{def.Location},
			}
		}
	}
	return out, nil
}

type groupedFieldEntry struct {
	responseKey string
	fields      []*Field
}

func (ec *executionContext) collectFields(
	runtimeType *ObjectType,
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
				if !ec.shouldIncludeNode(tv.Directives) {
					continue
				}
				rk := tv.ResponseKey()
				if _, seen := byKey[rk]; !seen {
					order = append(order, rk)
				}
				byKey[rk] = append(byKey[rk], tv)

			case *InlineFragment:
				if !ec.shouldIncludeNode(tv.Directives) {
					continue
				}
				if tv.TypeCondition != "" && !ec.doesFragmentTypeApply(runtimeType, tv.TypeCondition) {
					continue
				}
				collect(tv.SelectionSet)

			case *FragmentSpread:
				if !ec.shouldIncludeNode(tv.Directives) {
					continue
				}
				if visitedFragments[tv.Name] {
					continue
				}
				visitedFragments[tv.Name] = true
				frag, ok := ec.doc.Fragments[tv.Name]
				if !ok {
					continue
				}
				if frag.TypeCondition != "" && !ec.doesFragmentTypeApply(runtimeType, frag.TypeCondition) {
					continue
				}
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

func (ec *executionContext) shouldIncludeNode(dirs []*Directive) bool {
	for _, d := range dirs {
		switch d.Name {
		case "skip":
			ifVal := evaluateASTValue(d.Arguments["if"], ec.variables)
			if b, ok := ifVal.(bool); ok && b {
				return false
			}
		case "include":
			ifVal := evaluateASTValue(d.Arguments["if"], ec.variables)
			if b, ok := ifVal.(bool); ok && !b {
				return false
			}
		}
	}
	return true
}

func (ec *executionContext) doesFragmentTypeApply(objectType *ObjectType, typeCondition string) bool {
	if objectType == nil {
		return false
	}
	if objectType.Name() == typeCondition {
		return true
	}
	for _, iface := range objectType.Interfaces() {
		if iface != nil && iface.Name() == typeCondition {
			return true
		}
	}
	if condType := ec.schema.Type(typeCondition); condType != nil {
		if unionType, ok := condType.(*UnionType); ok {
			for _, m := range unionType.Types() {
				if m != nil && m.Name() == objectType.Name() {
					return true
				}
			}
		}
	}
	return false
}

func (ec *executionContext) executeSelectionSet(
	ctx context.Context,
	objType *ObjectType,
	source any,
	selections []Selection,
	path []any,
	parallel bool,
) (map[string]any, bool) {
	grouped := ec.collectFields(objType, selections, make(map[string]bool))
	resultMap := make(map[string]any, len(grouped))

	if !parallel || len(grouped) <= 1 {
		for _, entry := range grouped {
			fieldPath := appendPath(path, entry.responseKey)
			val, ok := ec.executeField(ctx, objType, source, entry.fields, fieldPath)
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
			val, ok := ec.executeField(ctx, objType, source, ent.fields, fieldPath)
			outcomes[idx] = fieldOutcome{
				key:   ent.responseKey,
				val:   val,
				valid: ok,
			}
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

func (ec *executionContext) executeField(
	ctx context.Context,
	parentType *ObjectType,
	source any,
	fields []*Field,
	path []any,
) (any, bool) {
	firstField := fields[0]
	fieldName := firstField.Name

	// Handle GraphQL Introspection fields
	switch fieldName {
	case "__typename":
		return parentType.Name(), true
	case "__schema":
		if parentType == ec.schema.query {
			return ec.resolveIntrospectionSchema(ctx, fields, path)
		}
	case "__type":
		if parentType == ec.schema.query {
			return ec.resolveIntrospectionType(ctx, firstField, fields, path)
		}
	}

	fieldDef := parentType.Fields()[fieldName]
	if fieldDef == nil {
		ec.addError(GraphQLError{
			Message:   fmt.Sprintf("cannot query field %q on type %q", fieldName, parentType.Name()),
			Locations: []Location{firstField.Location},
			Path:      path,
		})
		return nil, true
	}

	args := ec.coerceArgumentValues(fieldDef.Args, firstField.Arguments)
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
				Operation:  ec.operation,
				Schema:     ec.schema,
				Fragments:  ec.doc.Fragments,
				Variables:  ec.variables,
			},
		})
	} else {
		resolved, err = defaultFieldResolver(ctx, source, fieldName)
	}

	if err != nil {
		ec.addError(GraphQLError{
			Message:   err.Error(),
			Locations: []Location{firstField.Location},
			Path:      path,
		})
		if _, isNonNull := fieldDef.Type.(*NonNullType); isNonNull {
			return nil, false
		}
		return nil, true
	}

	return ec.completeValue(ctx, fieldDef.Type, fields, resolved, path)
}

func (ec *executionContext) completeValue(
	ctx context.Context,
	fieldType Type,
	fields []*Field,
	result any,
	path []any,
) (any, bool) {
	if nonNull, ok := fieldType.(*NonNullType); ok {
		completed, valid := ec.completeValue(ctx, nonNull.OfType, fields, result, path)
		if !valid || completed == nil {
			ec.addError(GraphQLError{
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
			ec.addError(GraphQLError{
				Message:   fmt.Sprintf("expected iterable list for field %q, got %T", fields[0].Name, result),
				Locations: []Location{fields[0].Location},
				Path:      path,
			})
			return nil, true
		}
		n := rv.Len()
		out := make([]any, n)
		type elemOutcome struct {
			val   any
			valid bool
		}
		outcomes := make([]elemOutcome, n)
		var wg sync.WaitGroup
		wg.Add(n)
		for i := 0; i < n; i++ {
			item := rv.Index(i).Interface()
			go func(idx int, elemVal any) {
				defer wg.Done()
				elemPath := appendPath(path, idx)
				completed, valid := ec.completeValue(ctx, tv.OfType, fields, elemVal, elemPath)
				outcomes[idx] = elemOutcome{val: completed, valid: valid}
			}(i, item)
		}
		wg.Wait()
		for i, outItem := range outcomes {
			if !outItem.valid {
				return nil, false
			}
			out[i] = outItem.val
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
		return ec.executeSelectionSet(ctx, tv, result, subSelections, path, true)

	case *InterfaceType:
		runtimeObj := ec.resolveAbstractObjectType(tv.cfg.ResolveType, result)
		if runtimeObj == nil {
			ec.addError(GraphQLError{
				Message:   fmt.Sprintf("could not resolve concrete ObjectType for interface %q", tv.Name()),
				Locations: []Location{fields[0].Location},
				Path:      path,
			})
			return nil, true
		}
		subSelections := mergeSelectionSets(fields)
		return ec.executeSelectionSet(ctx, runtimeObj, result, subSelections, path, true)

	case *UnionType:
		runtimeObj := ec.resolveAbstractObjectType(tv.cfg.ResolveType, result)
		if runtimeObj == nil {
			ec.addError(GraphQLError{
				Message:   fmt.Sprintf("could not resolve concrete ObjectType for union %q", tv.Name()),
				Locations: []Location{fields[0].Location},
				Path:      path,
			})
			return nil, true
		}
		subSelections := mergeSelectionSets(fields)
		return ec.executeSelectionSet(ctx, runtimeObj, result, subSelections, path, true)

	default:
		return result, true
	}
}

func (ec *executionContext) resolveAbstractObjectType(resolveFn func(value any) string, result any) *ObjectType {
	typeName := ""
	if resolveFn != nil {
		typeName = resolveFn(result)
	}
	if typeName == "" {
		if m, ok := result.(map[string]any); ok {
			if tn, ok := m["__typename"].(string); ok {
				typeName = tn
			}
		}
	}
	if typeName == "" {
		rt := reflect.TypeOf(result)
		for rt != nil && rt.Kind() == reflect.Pointer {
			rt = rt.Elem()
		}
		if rt != nil {
			typeName = rt.Name()
		}
	}
	if typeName == "" {
		return nil
	}
	t := ec.schema.Type(typeName)
	obj, _ := t.(*ObjectType)
	return obj
}

func mergeSelectionSets(fields []*Field) []Selection {
	var out []Selection
	for _, f := range fields {
		out = append(out, f.SelectionSet...)
	}
	return out
}

func (ec *executionContext) coerceArgumentValues(argDefs ArgumentConfigMap, argASTs map[string]Value) map[string]any {
	out := make(map[string]any)
	for name, astVal := range argASTs {
		out[name] = evaluateASTValue(astVal, ec.variables)
	}
	for name, def := range argDefs {
		if def == nil {
			continue
		}
		val, exists := out[name]
		if (!exists || val == nil) && def.DefaultValue != nil {
			out[name] = def.DefaultValue
		}
	}
	return out
}

func evaluateASTValue(v Value, variables map[string]any) any {
	switch v.Kind {
	case ValueVariable:
		if variables == nil {
			return nil
		}
		return variables[v.Raw]
	case ValueInt:
		n, err := strconv.Atoi(v.Raw)
		if err == nil {
			return n
		}
		n64, _ := strconv.ParseInt(v.Raw, 10, 64)
		return int(n64)
	case ValueFloat:
		f, _ := strconv.ParseFloat(v.Raw, 64)
		return f
	case ValueString, ValueEnum:
		return v.Raw
	case ValueBoolean:
		return v.Bool
	case ValueNull:
		return nil
	case ValueList:
		out := make([]any, len(v.List))
		for i, elem := range v.List {
			out[i] = evaluateASTValue(elem, variables)
		}
		return out
	case ValueObject:
		out := make(map[string]any, len(v.Object))
		for k, elem := range v.Object {
			out[k] = evaluateASTValue(elem, variables)
		}
		return out
	default:
		return nil
	}
}

func defaultFieldResolver(ctx context.Context, source any, fieldName string) (any, error) {
	if isNilValue(source) {
		return nil, nil
	}
	switch m := source.(type) {
	case map[string]any:
		if v, ok := m[fieldName]; ok {
			return v, nil
		}
		snake := toSnakeOrCamel(fieldName)
		if v, ok := m[snake]; ok {
			return v, nil
		}
		for k, v := range m {
			if strings.EqualFold(k, fieldName) || strings.EqualFold(k, snake) {
				return v, nil
			}
		}
		return nil, nil
	case map[string]string:
		if v, ok := m[fieldName]; ok {
			return v, nil
		}
		snake := toSnakeOrCamel(fieldName)
		if v, ok := m[snake]; ok {
			return v, nil
		}
		return nil, nil
	}

	rv := reflect.ValueOf(source)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, nil
		}
		rv = rv.Elem()
	}

	if rv.Kind() == reflect.Map && rv.Type().Key().Kind() == reflect.String {
		val := rv.MapIndex(reflect.ValueOf(fieldName))
		if val.IsValid() {
			return val.Interface(), nil
		}
		snake := toSnakeOrCamel(fieldName)
		val = rv.MapIndex(reflect.ValueOf(snake))
		if val.IsValid() {
			return val.Interface(), nil
		}
		return nil, nil
	}

	if rv.Kind() == reflect.Struct {
		rt := rv.Type()
		snake := toSnakeOrCamel(fieldName)
		for i := 0; i < rt.NumField(); i++ {
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			dbTag := sf.Tag.Get("db")
			if strings.Contains(dbTag, "hidden") || dbTag == "-" {
				continue
			}
			derived := deriveGraphQLFieldName(sf)
			if derived == fieldName || derived == snake || strings.EqualFold(sf.Name, fieldName) || strings.EqualFold(sf.Name, strings.ReplaceAll(fieldName, "_", "")) {
				fv := rv.Field(i)
				if fv.Type() == reflect.TypeOf(time.Time{}) {
					tVal := fv.Interface().(time.Time)
					if tVal.IsZero() {
						return "", nil
					}
					return tVal.UTC().Format(time.RFC3339), nil
				}
				return fv.Interface(), nil
			}
		}
	}

	// Check zero-arg or (ctx) exported method on source
	origVal := reflect.ValueOf(source)
	for i := 0; i < origVal.NumMethod(); i++ {
		mType := origVal.Type().Method(i)
		if strings.EqualFold(mType.Name, fieldName) || strings.EqualFold(mType.Name, strings.ReplaceAll(fieldName, "_", "")) {
			mv := origVal.Method(i)
			mt := mv.Type()
			var results []reflect.Value
			if mt.NumIn() == 0 {
				results = mv.Call(nil)
			} else if mt.NumIn() == 1 && mt.In(0) == reflect.TypeOf((*context.Context)(nil)).Elem() {
				results = mv.Call([]reflect.Value{reflect.ValueOf(ctx)})
			} else {
				continue
			}
			if len(results) == 1 {
				return results[0].Interface(), nil
			}
			if len(results) == 2 {
				if !results[1].IsNil() {
					if err, ok := results[1].Interface().(error); ok {
						return nil, err
					}
				}
				return results[0].Interface(), nil
			}
		}
	}

	return nil, nil
}

func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

func appendPath(path []any, elem any) []any {
	next := make([]any, len(path)+1)
	copy(next, path)
	next[len(path)] = elem
	return next
}

// ============================================================================
// Built-in GraphQL Introspection (__schema & __type)
// ============================================================================

var (
	introspectionTypeObj   *ObjectType
	introspectionFieldObj  *ObjectType
	introspectionSchemaObj *ObjectType
	introspectionOnce      sync.Once
)

func initIntrospectionTypes() {
	introspectionOnce.Do(func() {
		introspectionTypeObj = NewObject(ObjectConfig{
			Name: "__Type",
			FieldsThunk: func() FieldMap {
				return FieldMap{
					"kind":        {Type: GraphQLString},
					"name":        {Type: GraphQLString},
					"description": {Type: GraphQLString},
					"fields":      {Type: NewList(introspectionFieldObj)},
					"ofType":      {Type: introspectionTypeObj},
				}
			},
		})
		introspectionFieldObj = NewObject(ObjectConfig{
			Name: "__Field",
			Fields: FieldMap{
				"name":        {Type: GraphQLString},
				"description": {Type: GraphQLString},
				"type":        {Type: introspectionTypeObj},
			},
		})
		introspectionSchemaObj = NewObject(ObjectConfig{
			Name: "__Schema",
			Fields: FieldMap{
				"queryType":        {Type: introspectionTypeObj},
				"mutationType":     {Type: introspectionTypeObj},
				"subscriptionType": {Type: introspectionTypeObj},
				"types":            {Type: NewList(introspectionTypeObj)},
			},
		})
	})
}

func serializeTypeForIntrospection(t Type) map[string]any {
	if t == nil {
		return nil
	}
	switch tv := t.(type) {
	case *NonNullType:
		return map[string]any{
			"kind":   "NON_NULL",
			"name":   nil,
			"ofType": serializeTypeForIntrospection(tv.OfType),
		}
	case *ListType:
		return map[string]any{
			"kind":   "LIST",
			"name":   nil,
			"ofType": serializeTypeForIntrospection(tv.OfType),
		}
	case *ObjectType:
		fMap := tv.Fields()
		names := make([]string, 0, len(fMap))
		for k := range fMap {
			names = append(names, k)
		}
		var fieldList []map[string]any
		for _, k := range names {
			fd := fMap[k]
			if fd == nil {
				continue
			}
			fieldList = append(fieldList, map[string]any{
				"name":        fd.Name,
				"description": fd.Description,
				"type":        serializeTypeForIntrospection(fd.Type),
			})
		}
		return map[string]any{
			"kind":        tv.Kind(),
			"name":        tv.Name(),
			"description": tv.Description(),
			"fields":      fieldList,
			"ofType":      nil,
		}
	default:
		return map[string]any{
			"kind":        t.Kind(),
			"name":        t.Name(),
			"description": t.Description(),
			"fields":      nil,
			"ofType":      nil,
		}
	}
}

func (ec *executionContext) resolveIntrospectionSchema(ctx context.Context, fields []*Field, path []any) (any, bool) {
	initIntrospectionTypes()
	var typesList []map[string]any
	for _, t := range ec.schema.Types() {
		typesList = append(typesList, serializeTypeForIntrospection(t))
	}
	var mutMap, subMap any
	if mt := ec.schema.MutationType(); mt != nil {
		mutMap = serializeTypeForIntrospection(mt)
	}
	if st := ec.schema.SubscriptionType(); st != nil {
		subMap = serializeTypeForIntrospection(st)
	}
	rawSchema := map[string]any{
		"queryType":        serializeTypeForIntrospection(ec.schema.QueryType()),
		"mutationType":     mutMap,
		"subscriptionType": subMap,
		"types":            typesList,
	}
	return ec.completeValue(ctx, introspectionSchemaObj, fields, rawSchema, path)
}

func (ec *executionContext) resolveIntrospectionType(ctx context.Context, firstField *Field, fields []*Field, path []any) (any, bool) {
	initIntrospectionTypes()
	nameVal := evaluateASTValue(firstField.Arguments["name"], ec.variables)
	typeName, _ := nameVal.(string)
	if typeName == "" {
		return nil, true
	}
	t := ec.schema.Type(typeName)
	if t == nil {
		return nil, true
	}
	return ec.completeValue(ctx, introspectionTypeObj, fields, serializeTypeForIntrospection(t), path)
}
