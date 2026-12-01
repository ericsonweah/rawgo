package validation

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Validatable can be implemented by domain types to supply custom self-validation logic.
type Validatable interface {
	ValidateFields(v *Validator)
}

// ContextValidatable can be implemented by domain types that require context-aware validation.
type ContextValidatable interface {
	ValidateContext(ctx context.Context, v *Validator) error
}

// RuleFunc is a deterministic, side-effect-free custom validation function.
// It returns true if val satisfies the rule with optional param.
type RuleFunc func(val any, param string) bool

// ContextRuleFunc is a context-aware validation function (e.g. for uniqueness or quota checks).
// It returns (valid, nil) for validation outcomes, or (false, err) if an operational error occurred.
type ContextRuleFunc func(ctx context.Context, val any, param string) (bool, error)

// EngineOptions configures an Engine instance.
type EngineOptions struct {
	TagName          string
	LabelTag         string
	UseJSONFieldPath bool
	MaxDepth         int
	StopOnFirstError bool
	Locale           string
	Translator       Translator
}

// Engine is a concurrency-safe struct, slice, map, and value validation engine with reflection plan caching.
type Engine struct {
	opts         EngineOptions
	planCache    sync.Map // map[reflect.Type]*compiledStructPlan
	regexCache   sync.Map // map[string]*regexp.Regexp
	customMu     sync.RWMutex
	customRules  map[string]RuleFunc
	contextRules map[string]ContextRuleFunc
}

var defaultEngine = NewEngine()

// DefaultEngine returns a shared Engine with standard defaults (`validate` tag, JSON field paths, MaxDepth 32).
func DefaultEngine() *Engine {
	return defaultEngine
}

// ValidateStruct validates a struct using the DefaultEngine.
func ValidateStruct(s any) (*Result, error) {
	return defaultEngine.ValidateStruct(s)
}

// ValidateContext validates a struct with context using the DefaultEngine.
func ValidateContext(ctx context.Context, s any) (*Result, error) {
	return defaultEngine.ValidateContext(ctx, s)
}

// NewEngine constructs an Engine with safe defaults.
func NewEngine(opts ...EngineOptions) *Engine {
	var o EngineOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.TagName == "" {
		o.TagName = "validate"
	}
	if o.LabelTag == "" {
		o.LabelTag = "label"
	}
	if o.MaxDepth <= 0 {
		o.MaxDepth = 32
	}
	if o.Locale == "" {
		o.Locale = "en"
	}
	if o.Translator == nil {
		o.Translator = sharedDefaultTranslator
	}
	// Default UseJSONFieldPath to true unless explicitly configured otherwise via options
	if len(opts) == 0 {
		o.UseJSONFieldPath = true
	}
	return &Engine{
		opts:         o,
		customRules:  make(map[string]RuleFunc),
		contextRules: make(map[string]ContextRuleFunc),
	}
}

// RegisterRule registers a custom deterministic rule by name and clears cached struct plans so new rules take effect.
func (e *Engine) RegisterRule(name string, fn RuleFunc) error {
	name = strings.TrimSpace(name)
	if name == "" || fn == nil {
		return &ConfigError{Rule: name, Message: "rule name and function must be non-empty"}
	}
	e.customMu.Lock()
	e.customRules[name] = fn
	e.customMu.Unlock()
	e.planCache = sync.Map{}
	return nil
}

// RegisterContextRule registers a custom context-aware rule by name.
// Context rules execute only after all deterministic local rules on the same field pass.
func (e *Engine) RegisterContextRule(name string, fn ContextRuleFunc) error {
	name = strings.TrimSpace(name)
	if name == "" || fn == nil {
		return &ConfigError{Rule: name, Message: "context rule name and function must be non-empty"}
	}
	e.customMu.Lock()
	e.contextRules[name] = fn
	e.customMu.Unlock()
	e.planCache = sync.Map{}
	return nil
}

type compiledRule struct {
	name          string
	param         string
	numFloat      float64
	numFloat2     float64
	hasFloat      bool
	hasFloatRange bool
	options       []string
	re            *regexp.Regexp
	targetIndex   []int
	targetLabel   string
	expectedVal   string
	isCrossField  bool
	isContextRule bool
}

type compiledFieldPlan struct {
	structFieldName string
	pathName        string
	label           string
	index           []int
	sensitive       bool
	skip            bool
	bail            bool
	required        bool
	nonNil          bool
	dive            bool
	rules           []compiledRule
	diveKeyRules    []compiledRule
	diveValRules    []compiledRule
	traverseStruct  bool
}

type compiledStructPlan struct {
	typ    reflect.Type
	fields []compiledFieldPlan
}

var (
	timeType     = reflect.TypeOf(time.Time{})
	durationType = reflect.TypeOf(time.Duration(0))
)

// ValidateValue validates a single arbitrary Go value against a tag-formatted rule string (e.g. "required,email").
func (e *Engine) ValidateValue(val any, tagRules string) (*Result, error) {
	return e.ValidateValueContext(context.Background(), val, "value", "Value", tagRules)
}

// ValidateValueContext validates a single arbitrary Go value with context against a tag-formatted rule string.
func (e *Engine) ValidateValueContext(ctx context.Context, val any, fieldPath, label, tagRules string) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fp, err := e.parseFieldTag("value", fieldPath, label, false, tagRules, nil)
	if err != nil {
		return nil, err
	}
	res := NewResult()
	rv := reflect.ValueOf(val)
	if err := e.evalFieldPlan(ctx, reflect.Value{}, rv, fp, fieldPath, label, res, make(map[uintptr]bool), 0, nil); err != nil {
		return nil, err
	}
	return res, nil
}

// ValidateStruct validates a struct or pointer to a struct using cached reflection plans.
func (e *Engine) ValidateStruct(s any) (*Result, error) {
	return e.ValidateContext(context.Background(), s)
}

// ValidateStructPartial validates only the specified field paths (or top-level field names) of a struct,
// ideal for HTTP PATCH / partial profile updates.
func (e *Engine) ValidateStructPartial(ctx context.Context, s any, onlyFields ...string) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	filter := make(map[string]bool, len(onlyFields))
	for _, f := range onlyFields {
		trimmed := strings.TrimSpace(f)
		if trimmed != "" {
			filter[trimmed] = true
		}
	}
	return e.validateStructInternal(ctx, s, filter)
}

// ValidateContext validates a struct or pointer to a struct, propagating ctx to any ContextValidatable
// implementations or registered ContextRuleFuncs.
func (e *Engine) ValidateContext(ctx context.Context, s any) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return e.validateStructInternal(ctx, s, nil)
}

func (e *Engine) validateStructInternal(ctx context.Context, s any, onlyFields map[string]bool) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil {
		return nil, &ConfigError{Message: "cannot validate nil interface; expected struct or non-nil pointer to struct"}
	}
	rv := reflect.ValueOf(s)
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
	if rv.Kind() != reflect.Struct {
		return nil, &ConfigError{Target: rv.Type().String(), Message: "expected struct or pointer to struct"}
	}

	res := NewResult()
	if err := e.validateStructValue(ctx, rv, "", res, visited, 0, onlyFields); err != nil {
		return nil, err
	}
	return res, nil
}

func (e *Engine) validateStructValue(
	ctx context.Context,
	structVal reflect.Value,
	prefix string,
	res *Result,
	visited map[uintptr]bool,
	depth int,
	onlyFields map[string]bool,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > e.opts.MaxDepth {
		p := prefix
		if p == "" {
			p = structVal.Type().Name()
		}
		msg := e.opts.Translator.Translate(e.opts.Locale, "max_depth", p, strconv.Itoa(e.opts.MaxDepth))
		res.Add(FieldError{
			Field:   p,
			Label:   p,
			Rule:    "max_depth",
			Code:    "validation.max_depth",
			Param:   strconv.Itoa(e.opts.MaxDepth),
			Message: msg,
		})
		return nil
	}

	plan, err := e.getOrCompileStructPlan(structVal.Type())
	if err != nil {
		return err
	}

	for i := range plan.fields {
		if e.opts.StopOnFirstError && res.HasErrors() {
			return nil
		}
		fp := &plan.fields[i]
		if fp.skip {
			continue
		}
		fullPath := fp.pathName
		if prefix != "" {
			if fullPath != "" {
				fullPath = prefix + "." + fullPath
			} else {
				fullPath = prefix
			}
		}
		if len(onlyFields) > 0 {
			if !onlyFields[fullPath] && !onlyFields[fp.pathName] && !onlyFields[fp.structFieldName] {
				continue
			}
		}

		fv := structVal.FieldByIndex(fp.index)
		if err := e.evalFieldPlan(ctx, structVal, fv, *fp, fullPath, fp.label, res, visited, depth, onlyFields); err != nil {
			return err
		}
	}

	// Execute custom Validatable / ContextValidatable hooks if implemented
	if len(onlyFields) == 0 {
		if err := e.invokeCustomInterfaces(ctx, structVal, prefix, res); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) invokeCustomInterfaces(ctx context.Context, rv reflect.Value, prefix string, res *Result) error {
	var target any
	if rv.CanInterface() {
		target = rv.Interface()
	}
	if cv, ok := target.(ContextValidatable); ok {
		v := New().WithLocale(e.opts.Locale).WithTranslator(e.opts.Translator)
		if err := cv.ValidateContext(ctx, v); err != nil {
			return err
		}
		mergeValidatorIntoResult(v, prefix, res)
	} else if rv.CanAddr() && rv.Addr().CanInterface() {
		if cv, ok := rv.Addr().Interface().(ContextValidatable); ok {
			v := New().WithLocale(e.opts.Locale).WithTranslator(e.opts.Translator)
			if err := cv.ValidateContext(ctx, v); err != nil {
				return err
			}
			mergeValidatorIntoResult(v, prefix, res)
		}
	}

	if val, ok := target.(Validatable); ok {
		v := New().WithLocale(e.opts.Locale).WithTranslator(e.opts.Translator)
		val.ValidateFields(v)
		mergeValidatorIntoResult(v, prefix, res)
	} else if rv.CanAddr() && rv.Addr().CanInterface() {
		if val, ok := rv.Addr().Interface().(Validatable); ok {
			v := New().WithLocale(e.opts.Locale).WithTranslator(e.opts.Translator)
			val.ValidateFields(v)
			mergeValidatorIntoResult(v, prefix, res)
		}
	}
	return nil
}

func mergeValidatorIntoResult(v *Validator, prefix string, res *Result) {
	for _, fe := range v.Result().Items() {
		if prefix != "" && !strings.HasPrefix(fe.Field, prefix+".") {
			fe.Field = prefix + "." + fe.Field
		}
		res.Add(fe)
	}
}

func (e *Engine) evalFieldPlan(
	ctx context.Context,
	parentStruct reflect.Value,
	fv reflect.Value,
	fp compiledFieldPlan,
	fullPath string,
	label string,
	res *Result,
	visited map[uintptr]bool,
	depth int,
	onlyFields map[string]bool,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	initialErrors := res.Len()

	// 1. Check cross-field conditional presence rules first (e.g. required_if, excluded_with)
	for _, r := range fp.rules {
		if !r.isCrossField {
			continue
		}
		if r.name == "required_if" || r.name == "required_unless" || r.name == "required_with" || r.name == "required_without" || r.name == "excluded_with" {
			ok, paramDesc := evalConditionalPresenceRule(parentStruct, fv, r)
			if !ok {
				e.recordError(res, fullPath, label, r.name, paramDesc, fv, fp.sensitive)
				if fp.bail || e.opts.StopOnFirstError {
					return nil
				}
			}
		}
	}

	// 2. Check nonnil pointer rule
	if fp.nonNil && (fv.Kind() == reflect.Pointer || fv.Kind() == reflect.Interface) && fv.IsNil() {
		e.recordError(res, fullPath, label, "nonnil", "", fv, fp.sensitive)
		if fp.bail || e.opts.StopOnFirstError {
			return nil
		}
	}

	// 3. Check required rule
	isZero := isEmptyValue(fv)
	if fp.required && isZero {
		e.recordError(res, fullPath, label, "required", "", fv, fp.sensitive)
		if fp.bail || e.opts.StopOnFirstError {
			return nil
		}
	}

	// Unwrap pointers/interfaces for value evaluation
	unwrapped, isNilPtr, cycleDetected := unwrapValue(fv, visited)
	if cycleDetected {
		e.recordError(res, fullPath, label, "cycle_detected", "", fv, fp.sensitive)
		return nil
	}
	if isNilPtr {
		return nil
	}

	// 4. Evaluate deterministic local rules (if value is non-empty, or rule is cross-field comparison)
	localFailed := res.Len() > initialErrors
	if !isZero {
		for _, r := range fp.rules {
			if r.isContextRule {
				continue
			}
			if r.isCrossField {
				if r.name == "required_if" || r.name == "required_unless" || r.name == "required_with" || r.name == "required_without" || r.name == "excluded_with" {
					continue
				}
				if !evalCrossFieldComparison(parentStruct, unwrapped, r) {
					e.recordError(res, fullPath, label, r.name, r.targetLabel, unwrapped, fp.sensitive)
					localFailed = true
					if fp.bail || e.opts.StopOnFirstError {
						return nil
					}
				}
				continue
			}

			ok, err := e.evalSingleRule(unwrapped, r)
			if err != nil {
				return err
			}
			if !ok {
				e.recordError(res, fullPath, label, r.name, r.param, unwrapped, fp.sensitive)
				localFailed = true
				if fp.bail || e.opts.StopOnFirstError {
					return nil
				}
			}
		}
	}

	// 5. Evaluate context-aware external rules only if all deterministic local rules passed on this field
	if !isZero && !localFailed {
		for _, r := range fp.rules {
			if !r.isContextRule {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			e.customMu.RLock()
			ctxFn := e.contextRules[r.name]
			e.customMu.RUnlock()
			if ctxFn == nil {
				return &ConfigError{Target: fullPath, Rule: r.name, Message: "unregistered context rule"}
			}
			ok, err := ctxFn(ctx, unwrapped.Interface(), r.param)
			if err != nil {
				return err
			}
			if !ok {
				e.recordError(res, fullPath, label, r.name, r.param, unwrapped, fp.sensitive)
				if fp.bail || e.opts.StopOnFirstError {
					return nil
				}
			}
		}
	}

	// 6. Dive into collections (slices, arrays, maps) if requested
	if fp.dive {
		if err := e.evalDive(ctx, unwrapped, fp, fullPath, label, res, visited, depth); err != nil {
			return err
		}
	}

	// 7. Traverse nested struct if applicable
	if fp.traverseStruct && unwrapped.Kind() == reflect.Struct && unwrapped.Type() != timeType {
		// Copy visited map along current branch so sibling references to the same pointer are allowed,
		// while ancestor->descendant cycles are caught!
		branchVisited := cloneVisited(visited)
		if fv.Kind() == reflect.Pointer && !fv.IsNil() {
			branchVisited[fv.Pointer()] = true
		}
		if err := e.validateStructValue(ctx, unwrapped, fullPath, res, branchVisited, depth+1, nil); err != nil {
			return err
		}
	}

	return nil
}

func (e *Engine) evalDive(
	ctx context.Context,
	rv reflect.Value,
	fp compiledFieldPlan,
	fullPath string,
	label string,
	res *Result,
	visited map[uintptr]bool,
	depth int,
) error {
	if depth+1 > e.opts.MaxDepth {
		e.recordError(res, fullPath, label, "max_depth", strconv.Itoa(e.opts.MaxDepth), rv, fp.sensitive)
		return nil
	}

	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		for i := 0; i < rv.Len(); i++ {
			if e.opts.StopOnFirstError && res.HasErrors() {
				return nil
			}
			elem := rv.Index(i)
			elemPath := fmt.Sprintf("%s[%d]", fullPath, i)
			elemLabel := fmt.Sprintf("%s[%d]", label, i)
			elemUnwrapped, isNil, cycle := unwrapValue(elem, visited)
			if cycle {
				e.recordError(res, elemPath, elemLabel, "cycle_detected", "", elem, fp.sensitive)
				continue
			}
			if isNil {
				for _, r := range fp.diveValRules {
					if r.name == "required" || r.name == "nonnil" {
						e.recordError(res, elemPath, elemLabel, r.name, r.param, elem, fp.sensitive)
						break
					}
				}
				continue
			}
			for _, r := range fp.diveValRules {
				if r.name == "required" {
					if isEmptyValue(elemUnwrapped) {
						e.recordError(res, elemPath, elemLabel, "required", "", elemUnwrapped, fp.sensitive)
						if fp.bail {
							break
						}
					}
					continue
				}
				if isEmptyValue(elemUnwrapped) {
					continue
				}
				ok, err := e.evalRuleWithContext(ctx, elemUnwrapped, r, elemPath)
				if err != nil {
					return err
				}
				if !ok {
					e.recordError(res, elemPath, elemLabel, r.name, r.param, elemUnwrapped, fp.sensitive)
					if fp.bail {
						break
					}
				}
			}
			if elemUnwrapped.Kind() == reflect.Struct && elemUnwrapped.Type() != timeType {
				branchVisited := cloneVisited(visited)
				if elem.Kind() == reflect.Pointer && !elem.IsNil() {
					branchVisited[elem.Pointer()] = true
				}
				if err := e.validateStructValue(ctx, elemUnwrapped, elemPath, res, branchVisited, depth+1, nil); err != nil {
					return err
				}
			}
		}

	case reflect.Map:
		iter := rv.MapRange()
		for iter.Next() {
			if e.opts.StopOnFirstError && res.HasErrors() {
				return nil
			}
			k := iter.Key()
			v := iter.Value()
			keyStr := fmt.Sprintf("%v", k.Interface())
			elemPath := fmt.Sprintf("%s[%s]", fullPath, keyStr)
			keyPath := fmt.Sprintf("%s(key:%s)", fullPath, keyStr)

			for _, r := range fp.diveKeyRules {
				if r.name == "required" && isEmptyValue(k) {
					e.recordError(res, keyPath, keyPath, "required", "", k, fp.sensitive)
					continue
				}
				if !isEmptyValue(k) {
					ok, err := e.evalRuleWithContext(ctx, k, r, keyPath)
					if err != nil {
						return err
					}
					if !ok {
						e.recordError(res, keyPath, keyPath, r.name, r.param, k, fp.sensitive)
					}
				}
			}

			valUnwrapped, isNil, cycle := unwrapValue(v, visited)
			if cycle {
				e.recordError(res, elemPath, elemPath, "cycle_detected", "", v, fp.sensitive)
				continue
			}
			if isNil {
				for _, r := range fp.diveValRules {
					if r.name == "required" || r.name == "nonnil" {
						e.recordError(res, elemPath, elemPath, r.name, r.param, v, fp.sensitive)
						break
					}
				}
				continue
			}
			for _, r := range fp.diveValRules {
				if r.name == "required" {
					if isEmptyValue(valUnwrapped) {
						e.recordError(res, elemPath, elemPath, "required", "", valUnwrapped, fp.sensitive)
					}
					continue
				}
				if isEmptyValue(valUnwrapped) {
					continue
				}
				ok, err := e.evalRuleWithContext(ctx, valUnwrapped, r, elemPath)
				if err != nil {
					return err
				}
				if !ok {
					e.recordError(res, elemPath, elemPath, r.name, r.param, valUnwrapped, fp.sensitive)
				}
			}
			if valUnwrapped.Kind() == reflect.Struct && valUnwrapped.Type() != timeType {
				branchVisited := cloneVisited(visited)
				if v.Kind() == reflect.Pointer && !v.IsNil() {
					branchVisited[v.Pointer()] = true
				}
				if err := e.validateStructValue(ctx, valUnwrapped, elemPath, res, branchVisited, depth+1, nil); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (e *Engine) evalRuleWithContext(ctx context.Context, rv reflect.Value, r compiledRule, path string) (bool, error) {
	if r.isContextRule {
		e.customMu.RLock()
		ctxFn := e.contextRules[r.name]
		e.customMu.RUnlock()
		if ctxFn == nil {
			return false, &ConfigError{Target: path, Rule: r.name, Message: "unregistered context rule"}
		}
		return ctxFn(ctx, rv.Interface(), r.param)
	}
	return e.evalSingleRule(rv, r)
}

func (e *Engine) evalSingleRule(rv reflect.Value, r compiledRule) (bool, error) {
	switch r.name {
	case "min":
		return checkMin(rv, r.numFloat), nil
	case "max":
		return checkMax(rv, r.numFloat), nil
	case "len":
		return checkLen(rv, int(r.numFloat)), nil
	case "between":
		return checkMin(rv, r.numFloat) && checkMax(rv, r.numFloat2), nil
	case "gt":
		return checkGT(rv, r.numFloat), nil
	case "gte":
		return checkMin(rv, r.numFloat), nil
	case "lt":
		return checkLT(rv, r.numFloat), nil
	case "lte":
		return checkMax(rv, r.numFloat), nil
	case "eq":
		return fmt.Sprintf("%v", rv.Interface()) == r.param, nil
	case "ne":
		return fmt.Sprintf("%v", rv.Interface()) != r.param, nil
	case "oneof":
		valStr := valueAsString(rv)
		for _, opt := range r.options {
			if valStr == opt {
				return true, nil
			}
		}
		return false, nil
	case "not_in":
		valStr := valueAsString(rv)
		for _, opt := range r.options {
			if valStr == opt {
				return false, nil
			}
		}
		return true, nil
	case "email":
		return rv.Kind() == reflect.String && IsEmail(strings.TrimSpace(rv.String())), nil
	case "url":
		return rv.Kind() == reflect.String && IsURL(strings.TrimSpace(rv.String())), nil
	case "http_url":
		return rv.Kind() == reflect.String && IsHTTPURL(strings.TrimSpace(rv.String())), nil
	case "https_url":
		return rv.Kind() == reflect.String && IsHTTPSURL(strings.TrimSpace(rv.String())), nil
	case "uuid":
		return rv.Kind() == reflect.String && IsUUID(strings.TrimSpace(rv.String())), nil
	case "ulid":
		return rv.Kind() == reflect.String && IsULID(strings.TrimSpace(rv.String())), nil
	case "ip":
		return rv.Kind() == reflect.String && IsIP(strings.TrimSpace(rv.String())), nil
	case "ipv4":
		return rv.Kind() == reflect.String && IsIPv4(strings.TrimSpace(rv.String())), nil
	case "ipv6":
		return rv.Kind() == reflect.String && IsIPv6(strings.TrimSpace(rv.String())), nil
	case "cidr":
		return rv.Kind() == reflect.String && IsCIDR(strings.TrimSpace(rv.String())), nil
	case "hostname":
		return rv.Kind() == reflect.String && IsHostname(strings.TrimSpace(rv.String())), nil
	case "alpha":
		return rv.Kind() == reflect.String && IsAlpha(rv.String()), nil
	case "alphanum":
		return rv.Kind() == reflect.String && IsAlphaNum(rv.String()), nil
	case "ascii":
		return rv.Kind() == reflect.String && IsASCII(rv.String()), nil
	case "slug":
		return rv.Kind() == reflect.String && IsSlug(rv.String()), nil
	case "lowercase":
		return rv.Kind() == reflect.String && rv.String() == strings.ToLower(rv.String()), nil
	case "uppercase":
		return rv.Kind() == reflect.String && rv.String() == strings.ToUpper(rv.String()), nil
	case "startswith":
		return rv.Kind() == reflect.String && strings.HasPrefix(rv.String(), r.param), nil
	case "endswith":
		return rv.Kind() == reflect.String && strings.HasSuffix(rv.String(), r.param), nil
	case "contains":
		return rv.Kind() == reflect.String && strings.Contains(rv.String(), r.param), nil
	case "excludes":
		return rv.Kind() == reflect.String && !strings.Contains(rv.String(), r.param), nil
	case "numeric":
		return rv.Kind() == reflect.String && IsNumericString(rv.String()), nil
	case "hex":
		return rv.Kind() == reflect.String && IsHex(rv.String()), nil
	case "base64":
		return rv.Kind() == reflect.String && IsBase64(rv.String()), nil
	case "semver":
		return rv.Kind() == reflect.String && IsSemVer(rv.String()), nil
	case "json":
		return rv.Kind() == reflect.String && IsJSON(rv.String()), nil
	case "luhn":
		return rv.Kind() == reflect.String && IsLuhn(rv.String()), nil
	case "e164":
		return rv.Kind() == reflect.String && IsE164(rv.String()), nil
	case "iso3166_alpha2":
		return rv.Kind() == reflect.String && IsISO3166Alpha2(rv.String()), nil
	case "iso4217":
		return rv.Kind() == reflect.String && IsISO4217Currency(rv.String()), nil
	case "utf8":
		return rv.Kind() == reflect.String && utf8.ValidString(rv.String()), nil
	case "no_control_chars":
		if rv.Kind() != reflect.String {
			return false, nil
		}
		s := rv.String()
		if !utf8.ValidString(s) {
			return false, nil
		}
		for _, ch := range s {
			if unicode.IsControl(ch) && ch != '\n' && ch != '\r' && ch != '\t' {
				return false, nil
			}
		}
		return true, nil
	case "password_strength":
		return rv.Kind() == reflect.String && CheckPasswordStrength(rv.String(), DefaultPasswordPolicy()), nil
	case "datetime":
		if rv.Kind() != reflect.String {
			return false, nil
		}
		layout := r.param
		if layout == "" {
			layout = time.RFC3339
		}
		_, err := time.Parse(layout, strings.TrimSpace(rv.String()))
		return err == nil, nil
	case "pattern":
		if rv.Kind() != reflect.String || r.re == nil {
			return false, nil
		}
		s := rv.String()
		if len(s) > MaxRegexInputBytes {
			return false, nil
		}
		return r.re.MatchString(s), nil
	case "unique_items":
		if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
			return true, nil
		}
		seen := make(map[any]bool, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			elem := rv.Index(i)
			if !elem.Type().Comparable() {
				continue
			}
			val := elem.Interface()
			if seen[val] {
				return false, nil
			}
			seen[val] = true
		}
		return true, nil
	default:
		e.customMu.RLock()
		fn, ok := e.customRules[r.name]
		e.customMu.RUnlock()
		if !ok {
			return false, &ConfigError{Rule: r.name, Message: "unknown validation rule"}
		}
		return fn(rv.Interface(), r.param), nil
	}
}

func (e *Engine) recordError(res *Result, field, label, rule, param string, rv reflect.Value, sensitive bool) {
	msg := e.opts.Translator.Translate(e.opts.Locale, rule, label, param)
	var rawVal any
	if !sensitive && rv.IsValid() && rv.CanInterface() {
		k := rv.Kind()
		if k != reflect.Struct && k != reflect.Slice && k != reflect.Map && k != reflect.Array && k != reflect.Pointer {
			rawVal = rv.Interface()
		}
	}
	res.Add(FieldError{
		Field:   field,
		Label:   label,
		Rule:    rule,
		Code:    "validation." + rule,
		Param:   param,
		Message: msg,
		Value:   rawVal,
	})
}

func (e *Engine) getOrCompileStructPlan(t reflect.Type) (*compiledStructPlan, error) {
	if cached, ok := e.planCache.Load(t); ok {
		return cached.(*compiledStructPlan), nil
	}
	plan, err := e.compileStructPlan(t)
	if err != nil {
		return nil, err
	}
	e.planCache.Store(t, plan)
	return plan, nil
}

func (e *Engine) compileStructPlan(t reflect.Type) (*compiledStructPlan, error) {
	plan := &compiledStructPlan{
		typ:    t,
		fields: make([]compiledFieldPlan, 0, t.NumField()),
	}
	fieldLookup := make(map[string]structFieldMeta, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		lbl := sf.Tag.Get(e.opts.LabelTag)
		if lbl == "" {
			lbl = sf.Name
		}
		pName := sf.Name
		if e.opts.UseJSONFieldPath {
			if jTag := sf.Tag.Get("json"); jTag != "" {
				jName := strings.Split(jTag, ",")[0]
				if jName != "" && jName != "-" {
					pName = jName
				}
			}
		}
		fieldLookup[sf.Name] = structFieldMeta{index: sf.Index, label: lbl, pathName: pName}
		fieldLookup[pName] = structFieldMeta{index: sf.Index, label: lbl, pathName: pName}
	}

	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		rawTag := sf.Tag.Get(e.opts.TagName)
		if rawTag == "-" {
			continue
		}
		pathName := sf.Name
		if e.opts.UseJSONFieldPath {
			if jTag := sf.Tag.Get("json"); jTag != "" {
				jName := strings.Split(jTag, ",")[0]
				if jName == "-" {
					continue
				}
				if jName != "" {
					pathName = jName
				}
			}
		}
		if sf.Anonymous {
			ft := sf.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && ft != timeType && rawTag == "" {
				pathName = ""
			}
		}
		label := sf.Tag.Get(e.opts.LabelTag)
		if label == "" {
			if pathName != "" {
				label = pathName
			} else {
				label = sf.Name
			}
		}
		sensitive := sf.Tag.Get("sensitive") == "true" || IsSensitiveFieldName(sf.Name) || IsSensitiveFieldName(pathName)

		fp, err := e.parseFieldTag(sf.Name, pathName, label, sensitive, rawTag, fieldLookup)
		if err != nil {
			return nil, err
		}
		fp.index = sf.Index

		ft := sf.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct && ft != timeType {
			fp.traverseStruct = true
		}
		plan.fields = append(plan.fields, fp)
	}
	return plan, nil
}

type structFieldMeta struct {
	index    []int
	label    string
	pathName string
}

func (e *Engine) parseFieldTag(
	structFieldName, pathName, label string,
	sensitive bool,
	rawTag string,
	fieldLookup map[string]structFieldMeta,
) (compiledFieldPlan, error) {
	fp := compiledFieldPlan{
		structFieldName: structFieldName,
		pathName:        pathName,
		label:           label,
		sensitive:       sensitive,
	}
	rawTag = strings.TrimSpace(rawTag)
	if rawTag == "" {
		return fp, nil
	}

	tokens := splitTagTokens(rawTag)
	mode := "field" // "field", "dive_val", "dive_key"
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		name, param, _ := strings.Cut(tok, "=")
		name = strings.TrimSpace(name)
		param = strings.TrimSpace(param)

		if name == "dive" {
			fp.dive = true
			mode = "dive_val"
			continue
		}
		if name == "keys" && fp.dive {
			mode = "dive_key"
			continue
		}
		if name == "endkeys" && fp.dive {
			mode = "dive_val"
			continue
		}

		if mode == "field" {
			switch name {
			case "omitempty", "optional", "nullable":
				continue
			case "bail":
				fp.bail = true
				continue
			case "required":
				fp.required = true
				continue
			case "nonnil":
				fp.nonNil = true
				continue
			}
		}

		cr, err := e.compileSingleRule(pathName, name, param, fieldLookup)
		if err != nil {
			return fp, err
		}
		switch mode {
		case "field":
			fp.rules = append(fp.rules, cr)
		case "dive_key":
			fp.diveKeyRules = append(fp.diveKeyRules, cr)
		case "dive_val":
			fp.diveValRules = append(fp.diveValRules, cr)
		}
	}
	return fp, nil
}

func (e *Engine) compileSingleRule(targetPath, name, param string, fieldLookup map[string]structFieldMeta) (compiledRule, error) {
	cr := compiledRule{
		name:  name,
		param: param,
	}

	switch name {
	case "required", "nonnil", "optional", "omitempty", "nullable":
		return cr, nil

	case "min", "max", "len", "gt", "gte", "lt", "lte":
		if param == "" {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: "missing numeric parameter"}
		}
		if d, err := time.ParseDuration(param); err == nil {
			cr.numFloat = float64(d)
			cr.hasFloat = true
			return cr, nil
		}
		f, err := strconv.ParseFloat(param, 64)
		if err != nil || !isFiniteFloat(f) {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: fmt.Sprintf("invalid numeric parameter %q", param), Err: err}
		}
		cr.numFloat = f
		cr.hasFloat = true
		return cr, nil

	case "between":
		parts := strings.Split(param, "..")
		if len(parts) != 2 {
			parts = strings.Fields(param)
		}
		if len(parts) != 2 {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: fmt.Sprintf("expected range 'min..max', got %q", param)}
		}
		f1, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		f2, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err1 != nil || err2 != nil || !isFiniteFloat(f1) || !isFiniteFloat(f2) || f1 > f2 {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: fmt.Sprintf("invalid numeric range %q", param)}
		}
		cr.numFloat = f1
		cr.numFloat2 = f2
		cr.hasFloatRange = true
		cr.param = fmt.Sprintf("%s..%s", strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]))
		return cr, nil

	case "oneof", "not_in":
		var opts []string
		if strings.Contains(param, "|") {
			opts = strings.Split(param, "|")
		} else {
			opts = strings.Fields(param)
		}
		if len(opts) == 0 {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: "missing options list"}
		}
		cr.options = opts
		cr.param = strings.Join(opts, ", ")
		return cr, nil

	case "pattern":
		if param == "" {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: "missing regex pattern"}
		}
		if cached, ok := e.regexCache.Load(param); ok {
			cr.re = cached.(*regexp.Regexp)
			return cr, nil
		}
		re, err := regexp.Compile(param)
		if err != nil {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: "invalid regular expression", Err: err}
		}
		e.regexCache.Store(param, re)
		cr.re = re
		return cr, nil

	case "eqfield", "nefield", "gtfield", "gtefield", "ltfield", "ltefield",
		"required_with", "required_without", "excluded_with":
		cr.isCrossField = true
		if fieldLookup == nil {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: "cross-field rule requires a struct context"}
		}
		meta, ok := fieldLookup[param]
		if !ok {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: fmt.Sprintf("referenced sibling field %q does not exist", param)}
		}
		cr.targetIndex = meta.index
		cr.targetLabel = meta.label
		cr.param = meta.label
		return cr, nil

	case "required_if", "required_unless":
		cr.isCrossField = true
		if fieldLookup == nil {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: "conditional rule requires a struct context"}
		}
		otherField, expected, ok := strings.Cut(param, " ")
		if !ok {
			otherField, expected, ok = strings.Cut(param, ":")
		}
		otherField = strings.TrimSpace(otherField)
		expected = strings.TrimSpace(expected)
		if !ok || otherField == "" || expected == "" {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: fmt.Sprintf("expected '<Field> <Value>', got %q", param)}
		}
		meta, exists := fieldLookup[otherField]
		if !exists {
			return cr, &ConfigError{Target: targetPath, Rule: name, Message: fmt.Sprintf("referenced sibling field %q does not exist", otherField)}
		}
		cr.targetIndex = meta.index
		cr.targetLabel = meta.label
		cr.expectedVal = expected
		cr.param = fmt.Sprintf("%s=%s", meta.label, expected)
		return cr, nil

	case "eq", "ne", "email", "url", "http_url", "https_url", "uuid", "ulid",
		"ip", "ipv4", "ipv6", "cidr", "hostname", "alpha", "alphanum", "ascii",
		"slug", "lowercase", "uppercase", "startswith", "endswith", "contains",
		"excludes", "numeric", "hex", "base64", "semver", "json", "luhn", "e164",
		"iso3166_alpha2", "iso4217", "utf8", "no_control_chars", "password_strength",
		"datetime", "unique_items":
		return cr, nil

	default:
		e.customMu.RLock()
		_, hasSync := e.customRules[name]
		_, hasCtx := e.contextRules[name]
		e.customMu.RUnlock()
		if hasCtx {
			cr.isContextRule = true
			return cr, nil
		}
		if hasSync {
			return cr, nil
		}
		return cr, &ConfigError{Target: targetPath, Rule: name, Message: fmt.Sprintf("unknown validation rule %q", name)}
	}
}

func splitTagTokens(tag string) []string {
	return strings.Split(tag, ",")
}

func unwrapValue(rv reflect.Value, visited map[uintptr]bool) (reflect.Value, bool, bool) {
	for rv.IsValid() && (rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface) {
		if rv.IsNil() {
			return rv, true, false
		}
		if rv.Kind() == reflect.Pointer {
			ptr := rv.Pointer()
			if ptr != 0 && visited[ptr] {
				return rv, false, true
			}
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return rv, true, false
	}
	return rv, false, false
}

func cloneVisited(src map[uintptr]bool) map[uintptr]bool {
	out := make(map[uintptr]bool, len(src)+1)
	for k, v := range src {
		out[k] = v
	}
	return out
}

func isEmptyValue(rv reflect.Value) bool {
	if !rv.IsValid() {
		return true
	}
	switch rv.Kind() {
	case reflect.String:
		return strings.TrimSpace(rv.String()) == ""
	case reflect.Slice, reflect.Map, reflect.Array:
		return rv.Len() == 0
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return true
		}
		return isEmptyValue(rv.Elem())
	case reflect.Bool:
		return !rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return rv.Uint() == 0
	case reflect.Float32, reflect.Float64:
		f := rv.Float()
		return f == 0 || math.IsNaN(f)
	case reflect.Struct:
		if rv.Type() == timeType {
			return rv.Interface().(time.Time).IsZero()
		}
		return false
	default:
		return false
	}
}

func valueAsString(rv reflect.Value) string {
	switch rv.Kind() {
	case reflect.String:
		return rv.String()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(rv.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(rv.Uint(), 10)
	default:
		return fmt.Sprintf("%v", rv.Interface())
	}
}

func extractNumericMeasure(rv reflect.Value) (float64, bool) {
	switch rv.Kind() {
	case reflect.String:
		return float64(utf8.RuneCountInString(rv.String())), true
	case reflect.Slice, reflect.Array, reflect.Map:
		return float64(rv.Len()), true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(rv.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(rv.Uint()), true
	case reflect.Float32, reflect.Float64:
		f := rv.Float()
		if !isFiniteFloat(f) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func checkMin(rv reflect.Value, min float64) bool {
	m, ok := extractNumericMeasure(rv)
	return ok && m >= min
}

func checkMax(rv reflect.Value, max float64) bool {
	m, ok := extractNumericMeasure(rv)
	return ok && m <= max
}

func checkGT(rv reflect.Value, bound float64) bool {
	m, ok := extractNumericMeasure(rv)
	return ok && m > bound
}

func checkLT(rv reflect.Value, bound float64) bool {
	m, ok := extractNumericMeasure(rv)
	return ok && m < bound
}

func checkLen(rv reflect.Value, expected int) bool {
	switch rv.Kind() {
	case reflect.String:
		return utf8.RuneCountInString(rv.String()) == expected
	case reflect.Slice, reflect.Array, reflect.Map:
		return rv.Len() == expected
	default:
		return false
	}
}

func evalConditionalPresenceRule(parentStruct, fv reflect.Value, r compiledRule) (bool, string) {
	if !parentStruct.IsValid() {
		return true, r.param
	}
	other := parentStruct.FieldByIndex(r.targetIndex)
	otherUnwrapped, otherNil, _ := unwrapValue(other, nil)
	selfEmpty := isEmptyValue(fv)
	otherEmpty := isEmptyValue(other)

	switch r.name {
	case "required_if":
		var otherStr string
		if !otherNil && otherUnwrapped.IsValid() {
			otherStr = valueAsString(otherUnwrapped)
		}
		if otherStr == r.expectedVal && selfEmpty {
			return false, r.param
		}
	case "required_unless":
		var otherStr string
		if !otherNil && otherUnwrapped.IsValid() {
			otherStr = valueAsString(otherUnwrapped)
		}
		if otherStr != r.expectedVal && selfEmpty {
			return false, r.param
		}
	case "required_with":
		if !otherEmpty && selfEmpty {
			return false, r.targetLabel
		}
	case "required_without":
		if otherEmpty && selfEmpty {
			return false, r.targetLabel
		}
	case "excluded_with":
		if !otherEmpty && !selfEmpty {
			return false, r.targetLabel
		}
	}
	return true, r.param
}

func evalCrossFieldComparison(parentStruct, selfUnwrapped reflect.Value, r compiledRule) bool {
	if !parentStruct.IsValid() {
		return true
	}
	other := parentStruct.FieldByIndex(r.targetIndex)
	otherUnwrapped, otherNil, _ := unwrapValue(other, nil)
	if otherNil || !otherUnwrapped.IsValid() {
		return r.name == "nefield"
	}

	if selfUnwrapped.Type() == timeType && otherUnwrapped.Type() == timeType {
		t1 := selfUnwrapped.Interface().(time.Time)
		t2 := otherUnwrapped.Interface().(time.Time)
		switch r.name {
		case "eqfield":
			return t1.Equal(t2)
		case "nefield":
			return !t1.Equal(t2)
		case "gtfield":
			return t1.After(t2)
		case "gtefield":
			return t1.After(t2) || t1.Equal(t2)
		case "ltfield":
			return t1.Before(t2)
		case "ltefield":
			return t1.Before(t2) || t1.Equal(t2)
		}
	}

	if selfUnwrapped.Kind() == reflect.String && otherUnwrapped.Kind() == reflect.String {
		s1, s2 := selfUnwrapped.String(), otherUnwrapped.String()
		switch r.name {
		case "eqfield":
			return s1 == s2
		case "nefield":
			return s1 != s2
		case "gtfield":
			return s1 > s2
		case "gtefield":
			return s1 >= s2
		case "ltfield":
			return s1 < s2
		case "ltefield":
			return s1 <= s2
		}
	}

	m1, ok1 := extractNumericMeasure(selfUnwrapped)
	m2, ok2 := extractNumericMeasure(otherUnwrapped)
	if ok1 && ok2 {
		switch r.name {
		case "eqfield":
			return m1 == m2
		case "nefield":
			return m1 != m2
		case "gtfield":
			return m1 > m2
		case "gtefield":
			return m1 >= m2
		case "ltfield":
			return m1 < m2
		case "ltefield":
			return m1 <= m2
		}
	}

	eq := reflect.DeepEqual(selfUnwrapped.Interface(), otherUnwrapped.Interface())
	if r.name == "eqfield" {
		return eq
	}
	if r.name == "nefield" {
		return !eq
	}
	return false
}
