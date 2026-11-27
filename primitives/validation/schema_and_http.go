package validation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
)

// StructRuleFunc defines a strongly-typed object-level or cross-field rule on T.
type StructRuleFunc[T any] func(ctx context.Context, item T, v *Validator) error

// StructSchema is an immutable, pre-compiled validation schema for a Go struct type T.
// It avoids runtime tag parsing and sync.Map lookups on repeated executions.
type StructSchema[T any] struct {
	engine      *Engine
	plan        *compiledStructPlan
	customRules []StructRuleFunc[T]
}

// CompileStructSchema pre-compiles a StructSchema[T] using the provided Engine (or DefaultEngine if nil).
func CompileStructSchema[T any](engine *Engine, customRules ...StructRuleFunc[T]) (*StructSchema[T], error) {
	if engine == nil {
		engine = DefaultEngine()
	}
	var zero T
	t := reflect.TypeOf(zero)
	if t == nil {
		return nil, &ConfigError{Message: "CompileStructSchema requires a concrete struct type T"}
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil, &ConfigError{Target: t.String(), Message: "CompileStructSchema requires a struct type T"}
	}
	plan, err := engine.getOrCompileStructPlan(t)
	if err != nil {
		return nil, err
	}
	cpRules := make([]StructRuleFunc[T], len(customRules))
	copy(cpRules, customRules)
	return &StructSchema[T]{
		engine:      engine,
		plan:        plan,
		customRules: cpRules,
	}, nil
}

// Validate executes the pre-compiled schema against item.
func (s *StructSchema[T]) Validate(ctx context.Context, item T) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rv := reflect.ValueOf(item)
	var visited map[uintptr]bool
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, &ConfigError{Message: "cannot validate nil struct pointer"}
		}
		ptr := rv.Pointer()
		if ptr != 0 {
			if visited == nil {
				visited = make(map[uintptr]bool)
			}
			visited[ptr] = true
		}
		rv = rv.Elem()
	}

	res := NewResult()
	for i := range s.plan.fields {
		if s.engine.opts.StopOnFirstError && res.HasErrors() {
			return res, nil
		}
		fp := &s.plan.fields[i]
		if fp.skip {
			continue
		}
		fv := rv.FieldByIndex(fp.index)
		if err := s.engine.evalFieldPlan(ctx, rv, fv, *fp, fp.pathName, fp.label, res, visited, 0, nil); err != nil {
			return nil, err
		}
	}

	if err := s.engine.invokeCustomInterfaces(ctx, rv, "", res); err != nil {
		return nil, err
	}

	for _, fn := range s.customRules {
		if fn == nil {
			continue
		}
		if s.engine.opts.StopOnFirstError && res.HasErrors() {
			break
		}
		v := New().WithLocale(s.engine.opts.Locale).WithTranslator(s.engine.opts.Translator)
		if err := fn(ctx, item, v); err != nil {
			return nil, err
		}
		mergeValidatorIntoResult(v, "", res)
	}
	return res, nil
}

// ValidatePartial validates only the specified field names on item.
func (s *StructSchema[T]) ValidatePartial(ctx context.Context, item T, onlyFields ...string) (*Result, error) {
	return s.engine.ValidateStructPartial(ctx, item, onlyFields...)
}

type mapFieldRule struct {
	field     string
	label     string
	plan      compiledFieldPlan
	condition func(data map[string]any) bool
}

type mapGroupConstraint struct {
	kind   string // "at_least_one", "exactly_one", "mutually_exclusive"
	fields []string
}

// MapSchema is a reusable compiled validation schema for map[string]any and url.Values payloads,
// independent of Go struct tags.
type MapSchema struct {
	engine      *Engine
	fields      []mapFieldRule
	groups      []mapGroupConstraint
	customFns   []func(ctx context.Context, data map[string]any, v *Validator) error
}

// NewMapSchema creates a new MapSchema bound to engine (or DefaultEngine if nil).
func NewMapSchema(engine ...*Engine) *MapSchema {
	var eng *Engine
	if len(engine) > 0 && engine[0] != nil {
		eng = engine[0]
	} else {
		eng = DefaultEngine()
	}
	return &MapSchema{
		engine: eng,
	}
}

// Field compiles and registers a field validation rule on the MapSchema.
func (ms *MapSchema) Field(field, label, tagRules string) error {
	return ms.When(nil, field, label, tagRules)
}

// MustField compiles and registers a field rule, panicking only if tagRules has a syntax/config error.
func (ms *MapSchema) MustField(field, label, tagRules string) *MapSchema {
	if err := ms.Field(field, label, tagRules); err != nil {
		panic(err)
	}
	return ms
}

// When registers a conditional field rule that only executes when cond(data) returns true.
func (ms *MapSchema) When(cond func(data map[string]any) bool, field, label, tagRules string) error {
	field = strings.TrimSpace(field)
	if field == "" {
		return &ConfigError{Message: "map schema field name must not be empty"}
	}
	if strings.TrimSpace(label) == "" {
		label = field
	}
	fp, err := ms.engine.parseFieldTag(field, field, label, IsSensitiveFieldName(field), tagRules, nil)
	if err != nil {
		return err
	}
	ms.fields = append(ms.fields, mapFieldRule{
		field:     field,
		label:     label,
		plan:      fp,
		condition: cond,
	})
	return nil
}

// RequireAtLeastOne ensures at least one of the specified fields is non-empty in the map.
func (ms *MapSchema) RequireAtLeastOne(fields ...string) *MapSchema {
	ms.groups = append(ms.groups, mapGroupConstraint{
		kind:   "at_least_one",
		fields: fields,
	})
	return ms
}

// RequireExactlyOne ensures exactly one of the specified fields is non-empty in the map.
func (ms *MapSchema) RequireExactlyOne(fields ...string) *MapSchema {
	ms.groups = append(ms.groups, mapGroupConstraint{
		kind:   "exactly_one",
		fields: fields,
	})
	return ms
}

// MutuallyExclusive ensures at most one of the specified fields is non-empty in the map.
func (ms *MapSchema) MutuallyExclusive(fields ...string) *MapSchema {
	ms.groups = append(ms.groups, mapGroupConstraint{
		kind:   "mutually_exclusive",
		fields: fields,
	})
	return ms
}

// Custom registers an object-level validation function over the map.
func (ms *MapSchema) Custom(fn func(ctx context.Context, data map[string]any, v *Validator) error) *MapSchema {
	if fn != nil {
		ms.customFns = append(ms.customFns, fn)
	}
	return ms
}

// ValidateMap validates a map[string]any against all compiled field, conditional, and group rules.
func (ms *MapSchema) ValidateMap(ctx context.Context, data map[string]any) (*Result, error) {
	return ms.validateMapInternal(ctx, data, false)
}

// ValidatePartialMap validates only the keys present in data (ideal for HTTP PATCH payloads).
func (ms *MapSchema) ValidatePartialMap(ctx context.Context, data map[string]any) (*Result, error) {
	return ms.validateMapInternal(ctx, data, true)
}

// ValidateForm validates a standard url.Values form against the MapSchema.
func (ms *MapSchema) ValidateForm(ctx context.Context, form url.Values) (*Result, error) {
	m := make(map[string]any, len(form))
	for k, vals := range form {
		if len(vals) == 1 {
			m[k] = vals[0]
		} else if len(vals) > 1 {
			m[k] = vals
		}
	}
	return ms.ValidateMap(ctx, m)
}

func (ms *MapSchema) validateMapInternal(ctx context.Context, data map[string]any, partialOnly bool) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res := NewResult()

	for _, fr := range ms.fields {
		if ms.engine.opts.StopOnFirstError && res.HasErrors() {
			return res, nil
		}
		if fr.condition != nil && !fr.condition(data) {
			continue
		}
		val, exists := lookupNestedMapPath(data, fr.field)
		if partialOnly && !exists {
			continue
		}
		var rv reflect.Value
		if exists && val != nil {
			rv = reflect.ValueOf(val)
		}
		if err := ms.engine.evalFieldPlan(ctx, reflect.Value{}, rv, fr.plan, fr.field, fr.label, res, make(map[uintptr]bool), 0, nil); err != nil {
			return nil, err
		}
	}

	if !partialOnly {
		for _, g := range ms.groups {
			presentCount := 0
			for _, f := range g.fields {
				val, ok := lookupNestedMapPath(data, f)
				if ok && val != nil && !isEmptyValue(reflect.ValueOf(val)) {
					presentCount++
				}
			}
			param := strings.Join(g.fields, ", ")
			switch g.kind {
			case "at_least_one":
				if presentCount == 0 && len(g.fields) > 0 {
					msg := ms.engine.opts.Translator.Translate(ms.engine.opts.Locale, "at_least_one", g.fields[0], param)
					res.Add(FieldError{Field: g.fields[0], Rule: "at_least_one", Code: "validation.at_least_one", Param: param, Message: msg})
				}
			case "exactly_one":
				if presentCount != 1 && len(g.fields) > 0 {
					msg := ms.engine.opts.Translator.Translate(ms.engine.opts.Locale, "exactly_one", g.fields[0], param)
					res.Add(FieldError{Field: g.fields[0], Rule: "exactly_one", Code: "validation.exactly_one", Param: param, Message: msg})
				}
			case "mutually_exclusive":
				if presentCount > 1 && len(g.fields) > 0 {
					msg := ms.engine.opts.Translator.Translate(ms.engine.opts.Locale, "mutually_exclusive", g.fields[0], param)
					res.Add(FieldError{Field: g.fields[0], Rule: "mutually_exclusive", Code: "validation.mutually_exclusive", Param: param, Message: msg})
				}
			}
		}
	}

	for _, fn := range ms.customFns {
		v := New().WithLocale(ms.engine.opts.Locale).WithTranslator(ms.engine.opts.Translator)
		if err := fn(ctx, data, v); err != nil {
			return nil, err
		}
		mergeValidatorIntoResult(v, "", res)
	}

	return res, nil
}

func lookupNestedMapPath(data map[string]any, path string) (any, bool) {
	if data == nil {
		return nil, false
	}
	if val, ok := data[path]; ok {
		return val, true
	}
	parts := strings.Split(path, ".")
	var cur any = data
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		val, exists := m[p]
		if !exists {
			return nil, false
		}
		cur = val
	}
	return cur, true
}

// DecodeAndValidateJSON decodes a bounded JSON HTTP request body into T and validates it using engine (or DefaultEngine).
func DecodeAndValidateJSON[T any](r *http.Request, engine *Engine, maxBytes int64) (T, *Result, error) {
	var out T
	if r == nil || r.Body == nil {
		return out, nil, errors.New("validation: nil HTTP request body")
	}
	if engine == nil {
		engine = DefaultEngine()
	}
	if maxBytes <= 0 {
		maxBytes = 1024 * 1024 // 1 MiB default
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBytes))
	if err := dec.Decode(&out); err != nil {
		res := NewResult()
		res.Add(FieldError{
			Field:   "_body",
			Label:   "Request Body",
			Rule:    "json",
			Code:    "validation.json",
			Message: "Request body must be valid JSON.",
		})
		return out, res, nil
	}
	res, err := engine.ValidateContext(r.Context(), &out)
	return out, res, err
}

// WriteValidationErrorJSON writes a structured JSON validation failure response (HTTP 422 by default).
func WriteValidationErrorJSON(w http.ResponseWriter, status int, res *Result) {
	if status <= 0 {
		status = http.StatusUnprocessableEntity
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if res == nil {
		_, _ = fmt.Fprint(w, `{"valid":true}`)
		return
	}
	raw, err := json.Marshal(res)
	if err != nil {
		_, _ = fmt.Fprint(w, `{"valid":false,"summary":"validation failed"}`)
		return
	}
	_, _ = w.Write(raw)
}
