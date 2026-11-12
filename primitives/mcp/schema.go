package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Schema represents a JSON Schema subset used for MCP Tool inputSchema and outputSchema,
// as well as runtime argument validation prior to tool handler execution.
type Schema struct {
	Type                 string             `json:"type,omitempty"`
	Description          string             `json:"description,omitempty"`
	Properties           map[string]*Schema `json:"properties,omitempty"`
	Required             []string           `json:"required,omitempty"`
	Items                *Schema            `json:"items,omitempty"`
	Enum                 []any              `json:"enum,omitempty"`
	Format               string             `json:"format,omitempty"`
	Minimum              *float64           `json:"minimum,omitempty"`
	Maximum              *float64           `json:"maximum,omitempty"`
	MinLength            *int               `json:"minLength,omitempty"`
	MaxLength            *int               `json:"maxLength,omitempty"`
	AdditionalProperties any                `json:"additionalProperties,omitempty"`
	Default              any                `json:"default,omitempty"`
}

// MarshalJSON ensures MCP root object schemas always include `"properties":{}` even when empty,
// as required by strict MCP clients and LLM tool-calling engines.
func (s Schema) MarshalJSON() ([]byte, error) {
	type alias Schema
	a := alias(s)
	if a.Type == "object" && a.Properties == nil && a.AdditionalProperties == nil {
		return json.Marshal(struct {
			Type        string         `json:"type"`
			Description string         `json:"description,omitempty"`
			Properties  map[string]any `json:"properties"`
			Required    []string       `json:"required,omitempty"`
		}{
			Type:        "object",
			Description: a.Description,
			Properties:  map[string]any{},
			Required:    a.Required,
		})
	}
	return json.Marshal(a)
}

var (
	timeType       = reflect.TypeFor[time.Time]()
	rawMessageType = reflect.TypeFor[json.RawMessage]()
	byteSliceType  = reflect.TypeFor[[]byte]()
)

// DeriveSchema derives an MCP JSON Schema from Go type T.
// For tool input types, T must be a struct (or pointer to struct) or map[string]T.
func DeriveSchema[T any]() (*Schema, error) {
	return SchemaFromType(reflect.TypeFor[T]())
}

// SchemaFromType derives a JSON Schema from a reflect.Type using `json:"..."` and
// `mcp:"desc=...,required,enum=a|b,min=...,max=...,minLen=...,maxLen=...,format=..."` struct tags.
func SchemaFromType(t reflect.Type) (*Schema, error) {
	if t == nil {
		return &Schema{Type: "object", Properties: map[string]*Schema{}}, nil
	}
	visited := make(map[reflect.Type]int)
	return buildSchema(t, visited)
}

func buildSchema(t reflect.Type, visited map[reflect.Type]int) (*Schema, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t == rawMessageType || t.Kind() == reflect.Interface {
		return &Schema{}, nil
	}
	if t == timeType {
		return &Schema{Type: "string", Format: "date-time"}, nil
	}
	if t == byteSliceType {
		return &Schema{Type: "string", Format: "byte"}, nil
	}

	switch t.Kind() {
	case reflect.String:
		return &Schema{Type: "string"}, nil
	case reflect.Bool:
		return &Schema{Type: "boolean"}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return &Schema{Type: "integer"}, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		zero := 0.0
		return &Schema{Type: "integer", Minimum: &zero}, nil
	case reflect.Float32, reflect.Float64:
		return &Schema{Type: "number"}, nil
	case reflect.Slice, reflect.Array:
		elemSchema, err := buildSchema(t.Elem(), visited)
		if err != nil {
			return nil, err
		}
		return &Schema{
			Type:  "array",
			Items: elemSchema,
		}, nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("mcp: unsupported map key kind %s in schema", t.Key().Kind())
		}
		valSchema, err := buildSchema(t.Elem(), visited)
		if err != nil {
			return nil, err
		}
		return &Schema{
			Type:                 "object",
			AdditionalProperties: valSchema,
		}, nil
	case reflect.Struct:
		if visited[t] > 1 {
			return &Schema{Type: "object"}, nil
		}
		visited[t]++
		defer func() { visited[t]-- }()

		props := make(map[string]*Schema)
		var req []string
		if err := collectStructFields(t, props, &req, visited); err != nil {
			return nil, err
		}
		return &Schema{
			Type:                 "object",
			Properties:           props,
			Required:             req,
			AdditionalProperties: false,
		}, nil
	default:
		return nil, fmt.Errorf("mcp: unsupported Go kind %s for JSON schema derivation", t.Kind())
	}
}

func collectStructFields(t reflect.Type, props map[string]*Schema, req *[]string, visited map[reflect.Type]int) error {
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if sf.PkgPath != "" && !sf.Anonymous {
			continue // unexported field
		}
		jsonTag := sf.Tag.Get("json")
		if jsonTag == "-" {
			continue
		}

		name, jsonOpts := parseJSONTag(jsonTag)
		if sf.Anonymous && name == "" {
			ft := sf.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && ft != timeType {
				if err := collectStructFields(ft, props, req, visited); err != nil {
					return err
				}
				continue
			}
		}
		if name == "" {
			name = sf.Name
		}

		fieldSchema, err := buildSchema(sf.Type, visited)
		if err != nil {
			return fmt.Errorf("field %s: %w", sf.Name, err)
		}
		_ = jsonOpts

		isReq, err := applyMCPTag(fieldSchema, sf.Type, sf.Tag.Get("mcp"))
		if err != nil {
			return fmt.Errorf("field %s: %w", sf.Name, err)
		}
		if isReq {
			*req = appendUnique(*req, name)
		}
		props[name] = fieldSchema
	}
	return nil
}

func appendUnique(list []string, val string) []string {
	for _, existing := range list {
		if existing == val {
			return list
		}
	}
	return append(list, val)
}

func parseJSONTag(tag string) (string, string) {
	if tag == "" {
		return "", ""
	}
	idx := strings.IndexByte(tag, ',')
	if idx == -1 {
		return tag, ""
	}
	return tag[:idx], tag[idx+1:]
}

func applyMCPTag(s *Schema, fieldType reflect.Type, tag string) (bool, error) {
	if strings.TrimSpace(tag) == "" {
		return false, nil
	}
	for fieldType.Kind() == reflect.Pointer {
		fieldType = fieldType.Elem()
	}

	required := false
	parts := splitMCPTagParts(tag)
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == "required" {
			required = true
			continue
		}
		if part == "optional" {
			required = false
			continue
		}
		eq := strings.IndexByte(part, '=')
		if eq == -1 {
			continue
		}
		key := strings.TrimSpace(part[:eq])
		val := strings.TrimSpace(part[eq+1:])
		switch key {
		case "desc", "description":
			s.Description = val
		case "required":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return false, fmt.Errorf("invalid mcp required=%q: %w", val, err)
			}
			required = b
		case "enum":
			rawVals := strings.Split(val, "|")
			enums := make([]any, 0, len(rawVals))
			for _, rv := range rawVals {
				parsed, err := coerceScalarForKind(rv, fieldType.Kind())
				if err != nil {
					return false, fmt.Errorf("invalid mcp enum value %q: %w", rv, err)
				}
				enums = append(enums, parsed)
			}
			s.Enum = enums
		case "min", "minimum":
			f, err := strconv.ParseFloat(val, 64)
			if err != nil {
				return false, fmt.Errorf("invalid mcp min=%q: %w", val, err)
			}
			s.Minimum = &f
		case "max", "maximum":
			f, err := strconv.ParseFloat(val, 64)
			if err != nil {
				return false, fmt.Errorf("invalid mcp max=%q: %w", val, err)
			}
			s.Maximum = &f
		case "minLen", "minLength":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return false, fmt.Errorf("invalid mcp minLen=%q", val)
			}
			s.MinLength = &n
		case "maxLen", "maxLength":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return false, fmt.Errorf("invalid mcp maxLen=%q", val)
			}
			s.MaxLength = &n
		case "format":
			s.Format = val
		case "default":
			parsed, err := coerceScalarForKind(val, fieldType.Kind())
			if err != nil {
				return false, fmt.Errorf("invalid mcp default=%q: %w", val, err)
			}
			s.Default = parsed
		}
	}
	return required, nil
}

// splitMCPTagParts splits comma-separated directives while allowing escaped `\,` inside desc.
func splitMCPTagParts(tag string) []string {
	var parts []string
	var cur strings.Builder
	escaped := false
	for i := 0; i < len(tag); i++ {
		ch := tag[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if ch == ',' {
			parts = append(parts, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	parts = append(parts, cur.String())
	return parts
}

func coerceScalarForKind(raw string, k reflect.Kind) (any, error) {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, err
		}
		return n, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return nil, err
		}
		return n, nil
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, err
		}
		return f, nil
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, err
		}
		return b, nil
	default:
		return raw, nil
	}
}

// ValidateArguments validates incoming JSON tool arguments against schema before
// invoking a tool handler. Missing/empty raw arguments are treated as `{}`.
func ValidateArguments(schema *Schema, raw json.RawMessage) error {
	if schema == nil {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return fmt.Errorf("invalid arguments json: %w", err)
	}
	if dec.More() {
		return errors.New("unexpected trailing tokens in arguments json")
	}
	return validateValue(schema, "$", val)
}

func validateValue(s *Schema, path string, val any) error {
	if s == nil {
		return nil
	}

	if val == nil {
		if s.Type != "" {
			return fmt.Errorf("%s: expected %s, got null", path, s.Type)
		}
		return nil
	}

	switch s.Type {
	case "":
		// Unconstrained JSON value, still check enum if present.
	case "object":
		obj, ok := val.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: expected object, got %T", path, val)
		}
		for _, reqKey := range s.Required {
			v, exists := obj[reqKey]
			if !exists || v == nil {
				return fmt.Errorf("%s.%s: missing required property %q", path, reqKey, reqKey)
			}
		}
		disallowExtra := false
		var extraSchema *Schema
		switch ap := s.AdditionalProperties.(type) {
		case bool:
			disallowExtra = !ap
		case *Schema:
			extraSchema = ap
		}
		for k, v := range obj {
			propPath := path + "." + k
			if propSchema, known := s.Properties[k]; known {
				if v == nil {
					// Optional nullable / pointer field omitted as null is allowed when not required.
					if isInSlice(s.Required, k) {
						return fmt.Errorf("%s: required property %q cannot be null", propPath, k)
					}
					continue
				}
				if err := validateValue(propSchema, propPath, v); err != nil {
					return err
				}
				continue
			}
			if disallowExtra {
				return fmt.Errorf("%s: unknown property %q", propPath, k)
			}
			if extraSchema != nil && v != nil {
				if err := validateValue(extraSchema, propPath, v); err != nil {
					return err
				}
			}
		}
	case "string":
		str, ok := val.(string)
		if !ok {
			return fmt.Errorf("%s: expected string, got %T", path, val)
		}
		runeCount := utf8.RuneCountInString(str)
		if s.MinLength != nil && runeCount < *s.MinLength {
			return fmt.Errorf("%s: string length %d is less than minLength %d", path, runeCount, *s.MinLength)
		}
		if s.MaxLength != nil && runeCount > *s.MaxLength {
			return fmt.Errorf("%s: string length %d exceeds maxLength %d", path, runeCount, *s.MaxLength)
		}
	case "boolean":
		if _, ok := val.(bool); !ok {
			return fmt.Errorf("%s: expected boolean, got %T", path, val)
		}
	case "integer":
		f, isInt, ok := extractNumber(val)
		if !ok || !isInt {
			return fmt.Errorf("%s: expected integer, got %v", path, val)
		}
		if s.Minimum != nil && f < *s.Minimum {
			return fmt.Errorf("%s: value %v is less than minimum %v", path, f, *s.Minimum)
		}
		if s.Maximum != nil && f > *s.Maximum {
			return fmt.Errorf("%s: value %v exceeds maximum %v", path, f, *s.Maximum)
		}
	case "number":
		f, _, ok := extractNumber(val)
		if !ok {
			return fmt.Errorf("%s: expected number, got %T", path, val)
		}
		if s.Minimum != nil && f < *s.Minimum {
			return fmt.Errorf("%s: value %v is less than minimum %v", path, f, *s.Minimum)
		}
		if s.Maximum != nil && f > *s.Maximum {
			return fmt.Errorf("%s: value %v exceeds maximum %v", path, f, *s.Maximum)
		}
	case "array":
		arr, ok := val.([]any)
		if !ok {
			return fmt.Errorf("%s: expected array, got %T", path, val)
		}
		if s.Items != nil {
			for idx, elem := range arr {
				if err := validateValue(s.Items, fmt.Sprintf("%s[%d]", path, idx), elem); err != nil {
					return err
				}
			}
		}
	default:
		return fmt.Errorf("%s: unsupported schema type %q", path, s.Type)
	}

	if len(s.Enum) > 0 {
		if !matchesEnum(val, s.Enum) {
			return fmt.Errorf("%s: value %v is not one of allowed enum values %v", path, val, s.Enum)
		}
	}
	return nil
}

func isInSlice(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func extractNumber(val any) (float64, bool, bool) {
	switch n := val.(type) {
	case json.Number:
		s := n.String()
		if !strings.ContainsAny(s, ".eE") {
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				return float64(i), true, true
			}
			if u, err := strconv.ParseUint(s, 10, 64); err == nil {
				return float64(u), true, true
			}
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false, false
		}
		// Reject fractional values like 3.5 for integer; exact integral float like 3.0 if exponent is checked via Modf.
		if strings.Contains(s, ".") {
			return f, false, true
		}
		_, frac := math.Modf(f)
		return f, frac == 0, true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false, false
		}
		_, frac := math.Modf(n)
		return n, frac == 0, true
	case int:
		return float64(n), true, true
	case int64:
		return float64(n), true, true
	case uint64:
		return float64(n), true, true
	default:
		return 0, false, false
	}
}

func matchesEnum(val any, allowed []any) bool {
	vf, _, vNum := extractNumber(val)
	for _, candidate := range allowed {
		if vNum {
			if cf, _, cNum := extractNumber(candidate); cNum && vf == cf {
				return true
			}
			continue
		}
		if reflect.DeepEqual(val, candidate) {
			return true
		}
	}
	return false
}
