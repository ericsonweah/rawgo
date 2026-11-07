package validation

import (
	"encoding/json"
	"fmt"
	"html"
	"reflect"
	"sort"
	"strings"
)

// IsomorphicGroupConstraint describes a multi-field group rule (at_least_one, exactly_one, mutually_exclusive)
// shared between Go's MapSchema and JavaScript's SchemaValidator.
type IsomorphicGroupConstraint struct {
	Kind    string   `json:"kind"`
	Fields  []string `json:"fields"`
	Message string   `json:"message,omitempty"`
}

// IsomorphicFieldMeta describes the type, flags, and native HTML5 constraint attributes for a validated field.
type IsomorphicFieldMeta struct {
	Field          string            `json:"field"`
	Label          string            `json:"label"`
	Type           string            `json:"type"` // "string", "number", "integer", "boolean", "array", "object"
	Sensitive      bool              `json:"sensitive,omitempty"`
	Bail           bool              `json:"bail,omitempty"`
	Required       bool              `json:"required,omitempty"`
	HTMLAttributes map[string]string `json:"htmlAttributes,omitempty"`
}

// IsomorphicSchema is a portable, JSON-serializable validation & form schema exported by rawgo-validator
// and consumed directly by frontend/reactive/core/SchemaValidator.js and frontend/live/forms/LiveFormController.js.
type IsomorphicSchema struct {
	Name             string                         `json:"name,omitempty"`
	StatePath        string                         `json:"statePath,omitempty"`
	SubmitAction     string                         `json:"submitAction,omitempty"`
	Locale           string                         `json:"locale,omitempty"`
	StopOnFirstError bool                           `json:"stopOnFirstError,omitempty"`
	Rules            map[string][]string            `json:"rules"`
	Labels           map[string]string              `json:"labels"`
	Messages         map[string]string              `json:"messages,omitempty"`
	Groups           []IsomorphicGroupConstraint    `json:"groups,omitempty"`
	Fields           map[string]IsomorphicFieldMeta `json:"fields,omitempty"`
	Initial          map[string]any                 `json:"initial,omitempty"`
	Errors           map[string][]string            `json:"errors,omitempty"`
}

// WithName sets the logical form/schema name and default statePath.
func (s *IsomorphicSchema) WithName(name string) *IsomorphicSchema {
	if s == nil {
		return nil
	}
	s.Name = strings.TrimSpace(name)
	if s.StatePath == "" {
		s.StatePath = s.Name
	}
	return s
}

// WithSubmitAction sets the Live/MVC submit action for this form schema.
func (s *IsomorphicSchema) WithSubmitAction(action string) *IsomorphicSchema {
	if s == nil {
		return nil
	}
	s.SubmitAction = strings.TrimSpace(action)
	return s
}

// WithInitial attaches initial field values to the exported schema.
func (s *IsomorphicSchema) WithInitial(values map[string]any) *IsomorphicSchema {
	if s == nil {
		return nil
	}
	if values == nil {
		s.Initial = nil
		return s
	}
	cp := make(map[string]any, len(values))
	for k, v := range values {
		if IsSensitiveFieldName(k) {
			continue
		}
		cp[k] = v
	}
	s.Initial = cp
	return s
}

// WithResult attaches current validation errors from a Go *Result onto the schema.
func (s *IsomorphicSchema) WithResult(res *Result) *IsomorphicSchema {
	if s == nil {
		return nil
	}
	if res == nil || res.Valid() {
		s.Errors = nil
		return s
	}
	s.Errors = res.ToErrors()
	return s
}

// JSON serializes the IsomorphicSchema into compact JSON.
func (s *IsomorphicSchema) JSON() (string, error) {
	if s == nil {
		return "{}", nil
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// LiveFormsAttributeJSON returns the `{"<formName>": <schema>}` JSON payload expected by
// `data-rawgo-forms` / `data-rn-forms` on a Live or Universal View container.
func (s *IsomorphicSchema) LiveFormsAttributeJSON(formName string) (string, error) {
	if s == nil {
		return "{}", nil
	}
	name := strings.TrimSpace(formName)
	if name == "" {
		name = s.Name
	}
	if name == "" {
		name = "form"
	}
	cp := *s
	if cp.Name == "" {
		cp.Name = name
	}
	if cp.StatePath == "" {
		cp.StatePath = name
	}
	raw, err := json.Marshal(map[string]any{
		name: cp,
	})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// HTMLAttributesFor returns a copy of the derived HTML5 constraint attributes for field.
func (s *IsomorphicSchema) HTMLAttributesFor(field string) map[string]string {
	if s == nil || s.Fields == nil {
		return nil
	}
	meta, ok := s.Fields[field]
	if !ok || len(meta.HTMLAttributes) == 0 {
		return nil
	}
	out := make(map[string]string, len(meta.HTMLAttributes))
	for k, v := range meta.HTMLAttributes {
		out[k] = v
	}
	return out
}

// HTMLAttributesString formats the derived HTML5 constraint attributes for field as a deterministic,
// HTML-escaped attribute string suitable for embedding in an `<input>` or `<textarea>` element.
func (s *IsomorphicSchema) HTMLAttributesString(field string) string {
	attrs := s.HTMLAttributesFor(field)
	if len(attrs) == 0 {
		return ""
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		v := attrs[k]
		if k == "required" && (v == "" || v == "true" || v == "required") {
			parts = append(parts, "required")
			continue
		}
		parts = append(parts, fmt.Sprintf(`%s="%s"`, html.EscapeString(k), html.EscapeString(v)))
	}
	return strings.Join(parts, " ")
}

// ExportIsomorphicSchema exports the compiled StructSchema[T] into an IsomorphicSchema.
func (s *StructSchema[T]) ExportIsomorphicSchema() *IsomorphicSchema {
	if s == nil || s.engine == nil || s.plan == nil {
		return &IsomorphicSchema{
			Rules:  map[string][]string{},
			Labels: map[string]string{},
		}
	}
	return s.engine.exportStructPlan(s.plan)
}

// ExportStructSchema compiles (or retrieves from cache) the struct plan for sampleOrType
// and exports an IsomorphicSchema for shared Go + JavaScript validation.
func (e *Engine) ExportStructSchema(sampleOrType any) (*IsomorphicSchema, error) {
	if e == nil {
		e = DefaultEngine()
	}
	if sampleOrType == nil {
		return nil, &ConfigError{Message: "ExportStructSchema requires a struct value, pointer, or reflect.Type"}
	}
	var t reflect.Type
	if rt, ok := sampleOrType.(reflect.Type); ok {
		t = rt
	} else {
		t = reflect.TypeOf(sampleOrType)
	}
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, &ConfigError{Message: "ExportStructSchema requires a struct type"}
	}
	plan, err := e.getOrCompileStructPlan(t)
	if err != nil {
		return nil, err
	}
	return e.exportStructPlan(plan), nil
}

// ExportStructSchema exports an IsomorphicSchema using the DefaultEngine.
func ExportStructSchema(sampleOrType any) (*IsomorphicSchema, error) {
	return DefaultEngine().ExportStructSchema(sampleOrType)
}

// ExportIsomorphicSchema exports the compiled MapSchema into an IsomorphicSchema.
func (ms *MapSchema) ExportIsomorphicSchema() *IsomorphicSchema {
	eng := DefaultEngine()
	if ms != nil && ms.engine != nil {
		eng = ms.engine
	}
	out := &IsomorphicSchema{
		Locale:           eng.opts.Locale,
		StopOnFirstError: eng.opts.StopOnFirstError,
		Rules:            make(map[string][]string),
		Labels:           make(map[string]string),
		Messages:         make(map[string]string),
		Fields:           make(map[string]IsomorphicFieldMeta),
	}
	if ms == nil {
		return out
	}

	labelToPath := make(map[string]string, len(ms.fields))
	for _, fr := range ms.fields {
		labelToPath[fr.field] = fr.field
		labelToPath[fr.label] = fr.field
	}

	for _, fr := range ms.fields {
		inferredType := inferFieldTypeFromRules(nil, fr.plan)
		eng.populateIsomorphicField(out, fr.field, fr.label, inferredType, fr.plan, labelToPath)
	}

	for _, g := range ms.groups {
		param := strings.Join(g.fields, ", ")
		msg := ""
		if len(g.fields) > 0 {
			msg = eng.opts.Translator.Translate(eng.opts.Locale, g.kind, g.fields[0], param)
		}
		out.Groups = append(out.Groups, IsomorphicGroupConstraint{
			Kind:    g.kind,
			Fields:  append([]string(nil), g.fields...),
			Message: msg,
		})
	}
	return out
}

func (e *Engine) exportStructPlan(plan *compiledStructPlan) *IsomorphicSchema {
	out := &IsomorphicSchema{
		Name:             plan.typ.Name(),
		Locale:           e.opts.Locale,
		StopOnFirstError: e.opts.StopOnFirstError,
		Rules:            make(map[string][]string),
		Labels:           make(map[string]string),
		Messages:         make(map[string]string),
		Fields:           make(map[string]IsomorphicFieldMeta),
	}
	e.exportStructPlanWalk(out, plan, "", make(map[reflect.Type]bool))
	return out
}

func (e *Engine) exportStructPlanWalk(
	out *IsomorphicSchema,
	plan *compiledStructPlan,
	prefix string,
	seen map[reflect.Type]bool,
) {
	if plan == nil || seen[plan.typ] {
		return
	}
	seen[plan.typ] = true
	defer delete(seen, plan.typ)

	labelToPath := make(map[string]string, len(plan.fields)*2)
	for _, fp := range plan.fields {
		if fp.skip {
			continue
		}
		fullPath := fp.pathName
		if prefix != "" && fullPath != "" {
			fullPath = prefix + "." + fullPath
		} else if prefix != "" {
			fullPath = prefix
		}
		labelToPath[fp.structFieldName] = fullPath
		labelToPath[fp.pathName] = fullPath
		labelToPath[fp.label] = fullPath
	}

	for _, fp := range plan.fields {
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
		sf := plan.typ.FieldByIndex(fp.index)
		ft := sf.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}

		if fp.traverseStruct && ft.Kind() == reflect.Struct && ft != timeType {
			if subPlan, err := e.getOrCompileStructPlan(ft); err == nil {
				e.exportStructPlanWalk(out, subPlan, fullPath, seen)
			}
			if !fp.required && !fp.nonNil && len(fp.rules) == 0 {
				continue
			}
		}

		fieldType := inferFieldTypeFromRules(ft, fp)
		e.populateIsomorphicField(out, fullPath, fp.label, fieldType, fp, labelToPath)
	}
}

func (e *Engine) populateIsomorphicField(
	out *IsomorphicSchema,
	fullPath, label, fieldType string,
	fp compiledFieldPlan,
	labelToPath map[string]string,
) {
	if fullPath == "" {
		return
	}
	out.Labels[fullPath] = label

	var tokens []string
	if fp.bail {
		tokens = append(tokens, "bail")
	}
	if fieldType != "" && fieldType != "object" {
		tokens = append(tokens, fieldType)
	}
	if fp.nonNil {
		tokens = append(tokens, "nonnil")
		out.Messages[fullPath+".nonnil"] = e.opts.Translator.Translate(e.opts.Locale, "nonnil", label, "")
	}
	if fp.required {
		tokens = append(tokens, "required")
		out.Messages[fullPath+".required"] = e.opts.Translator.Translate(e.opts.Locale, "required", label, "")
	}

	for _, r := range fp.rules {
		if r.isContextRule {
			// Context-aware server rules (e.g. DB uniqueness checks) execute on the server;
			// skip emitting them as synchronous client-only failure rules.
			continue
		}
		tok, msgParam := formatIsomorphicRuleToken(r, labelToPath)
		tokens = append(tokens, tok)
		out.Messages[fullPath+"."+r.name] = e.opts.Translator.Translate(e.opts.Locale, r.name, label, msgParam)
	}

	out.Rules[fullPath] = tokens
	out.Fields[fullPath] = IsomorphicFieldMeta{
		Field:          fullPath,
		Label:          label,
		Type:           fieldType,
		Sensitive:      fp.sensitive,
		Bail:           fp.bail,
		Required:       fp.required || fp.nonNil,
		HTMLAttributes: buildHTMLConstraintAttrs(fullPath, fieldType, fp),
	}
}

func formatIsomorphicRuleToken(r compiledRule, labelToPath map[string]string) (string, string) {
	switch r.name {
	case "oneof", "not_in":
		return r.name + ":" + strings.Join(r.options, ","), r.param
	case "eqfield", "nefield", "gtfield", "gtefield", "ltfield", "ltefield",
		"required_with", "required_without", "excluded_with":
		targetPath := r.param
		if p, ok := labelToPath[r.param]; ok && p != "" {
			targetPath = p
		} else if p, ok := labelToPath[r.targetLabel]; ok && p != "" {
			targetPath = p
		}
		return r.name + ":" + targetPath, r.targetLabel
	case "required_if", "required_unless":
		targetPath := r.targetLabel
		if p, ok := labelToPath[r.targetLabel]; ok && p != "" {
			targetPath = p
		}
		return fmt.Sprintf("%s:%s,%s", r.name, targetPath, r.expectedVal), r.param
	default:
		if r.param != "" {
			return r.name + ":" + r.param, r.param
		}
		return r.name, ""
	}
}

func inferFieldTypeFromRules(ft reflect.Type, fp compiledFieldPlan) string {
	if ft != nil {
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		switch ft.Kind() {
		case reflect.String:
			return "string"
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return "integer"
		case reflect.Float32, reflect.Float64:
			return "number"
		case reflect.Bool:
			return "boolean"
		case reflect.Slice, reflect.Array:
			return "array"
		case reflect.Struct, reflect.Map:
			if ft == timeType {
				return "string"
			}
			return "object"
		}
	}
	for _, r := range fp.rules {
		switch r.name {
		case "email", "url", "http_url", "https_url", "uuid", "ulid", "ip", "ipv4", "ipv6",
			"cidr", "hostname", "alpha", "alphanum", "ascii", "slug", "lowercase", "uppercase",
			"startswith", "endswith", "contains", "excludes", "hex", "base64", "semver", "json",
			"luhn", "e164", "iso3166_alpha2", "iso4217", "password_strength", "pattern":
			return "string"
		case "unique_items":
			return "array"
		}
	}
	return "string"
}

func buildHTMLConstraintAttrs(fieldPath, fieldType string, fp compiledFieldPlan) map[string]string {
	attrs := make(map[string]string)
	if fieldPath != "" {
		attrs["name"] = fieldPath
		attrs["data-rawgo-field"] = fieldPath
	}
	if fp.required || fp.nonNil {
		attrs["required"] = "required"
	}
	if fieldType == "integer" {
		attrs["type"] = "number"
		attrs["step"] = "1"
		attrs["inputmode"] = "numeric"
	} else if fieldType == "number" {
		attrs["type"] = "number"
		attrs["step"] = "any"
		attrs["inputmode"] = "decimal"
	}
	if fp.sensitive {
		attrs["type"] = "password"
		if strings.Contains(strings.ToLower(fieldPath), "new") || strings.Contains(strings.ToLower(fieldPath), "confirm") {
			attrs["autocomplete"] = "new-password"
		} else {
			attrs["autocomplete"] = "current-password"
		}
	}

	for _, r := range fp.rules {
		switch r.name {
		case "email":
			attrs["type"] = "email"
			attrs["autocomplete"] = "email"
			attrs["autocorrect"] = "off"
			attrs["autocapitalize"] = "off"
			attrs["spellcheck"] = "false"
		case "url", "http_url", "https_url":
			attrs["type"] = "url"
			attrs["autocomplete"] = "url"
			attrs["autocorrect"] = "off"
			attrs["autocapitalize"] = "off"
			attrs["spellcheck"] = "false"
		case "e164":
			attrs["type"] = "tel"
			attrs["autocomplete"] = "tel"
			attrs["pattern"] = `\+[1-9][0-9]{6,14}`
		case "slug":
			attrs["pattern"] = `^[a-z0-9]+(?:-[a-z0-9]+)*$`
			attrs["autocorrect"] = "off"
			attrs["autocapitalize"] = "off"
			attrs["spellcheck"] = "false"
		case "uuid", "ulid", "hostname", "hex", "semver":
			attrs["autocorrect"] = "off"
			attrs["autocapitalize"] = "off"
			attrs["spellcheck"] = "false"
		case "numeric", "luhn":
			attrs["inputmode"] = "numeric"
			attrs["autocorrect"] = "off"
			attrs["autocapitalize"] = "off"
			attrs["spellcheck"] = "false"
		case "min", "gte":
			if fieldType == "integer" || fieldType == "number" {
				attrs["min"] = r.param
			} else if fieldType == "string" {
				attrs["minlength"] = r.param
			}
		case "max", "lte":
			if fieldType == "integer" || fieldType == "number" {
				attrs["max"] = r.param
			} else if fieldType == "string" {
				attrs["maxlength"] = r.param
			}
		case "len":
			if fieldType == "string" {
				attrs["minlength"] = r.param
				attrs["maxlength"] = r.param
			}
		case "between":
			parts := strings.Split(r.param, "..")
			if len(parts) == 2 {
				if fieldType == "integer" || fieldType == "number" {
					attrs["min"] = parts[0]
					attrs["max"] = parts[1]
				} else if fieldType == "string" {
					attrs["minlength"] = parts[0]
					attrs["maxlength"] = parts[1]
				}
			}
		case "pattern":
			if r.param != "" {
				attrs["pattern"] = r.param
			}
		case "password_strength":
			if _, hasMin := attrs["minlength"]; !hasMin {
				attrs["minlength"] = "8"
			}
			if _, hasPat := attrs["pattern"]; !hasPat {
				attrs["pattern"] = `(?=.*\d)(?=.*[a-z])(?=.*[A-Z])(?=.*[\W_]).{8,}`
			}
		}
	}
	return attrs
}
