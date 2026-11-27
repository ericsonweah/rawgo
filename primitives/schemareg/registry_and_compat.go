package schemareg

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	// ErrIncompatibleSchema indicates a candidate schema violates the subject's compatibility mode.
	ErrIncompatibleSchema = errors.New("schemareg: schema violates compatibility policy")
	// ErrSchemaNotFound indicates the requested schema ID or subject version does not exist.
	ErrSchemaNotFound = errors.New("schemareg: schema not found")
	// ErrPayloadValidationFailed indicates a record payload violates its schema definition.
	ErrPayloadValidationFailed = errors.New("schemareg: payload failed schema validation")
	// ErrInvalidWireFrame indicates a binary wire payload is missing the magic byte or 4-byte schema ID.
	ErrInvalidWireFrame = errors.New("schemareg: invalid wire frame")
)

// SchemaFormat identifies the schema serialization dialect.
type SchemaFormat string

const (
	FormatAvro SchemaFormat = "AVRO"
	FormatJSON SchemaFormat = "JSON"
	FormatWire SchemaFormat = "WIRE"
)

// FieldType defines canonical primitive and complex field types.
type FieldType string

const (
	TypeString  FieldType = "string"
	TypeInt32   FieldType = "int"
	TypeInt64   FieldType = "long"
	TypeFloat32 FieldType = "float"
	TypeFloat64 FieldType = "double"
	TypeBool    FieldType = "boolean"
	TypeBytes   FieldType = "bytes"
	TypeEnum    FieldType = "enum"
	TypeUnion   FieldType = "union"
)

// CompatibilityMode governs schema evolution rules within a subject.
type CompatibilityMode string

const (
	CompatNone               CompatibilityMode = "NONE"
	CompatBackward           CompatibilityMode = "BACKWARD"
	CompatBackwardTransitive CompatibilityMode = "BACKWARD_TRANSITIVE"
	CompatForward            CompatibilityMode = "FORWARD"
	CompatForwardTransitive  CompatibilityMode = "FORWARD_TRANSITIVE"
	CompatFull               CompatibilityMode = "FULL"
	CompatFullTransitive     CompatibilityMode = "FULL_TRANSITIVE"
)

// FieldDef describes a single typed field in a SchemaDef.
type FieldDef struct {
	Name         string      `json:"name"`
	Tag          int         `json:"tag,omitempty"`
	Type         FieldType   `json:"type"`
	Nullable     bool        `json:"nullable,omitempty"`
	UnionTypes   []FieldType `json:"union_types,omitempty"`
	Required     bool        `json:"required"`
	HasDefault   bool        `json:"has_default"`
	DefaultValue any         `json:"default_value,omitempty"`
	Aliases      []string    `json:"aliases,omitempty"`
	EnumSymbols  []string    `json:"enum_symbols,omitempty"`
	Doc          string      `json:"doc,omitempty"`
}

// SchemaDef represents a structured schema definition for a subject version.
type SchemaDef struct {
	Name         string       `json:"name"`
	Namespace    string       `json:"namespace,omitempty"`
	Format       SchemaFormat `json:"format"`
	Doc          string       `json:"doc,omitempty"`
	ReservedTags []int        `json:"reserved_tags,omitempty"`
	Fields       []FieldDef   `json:"fields"`
}

// CanonicalFingerprint computes a deterministic SHA-256 fingerprint of the normalized schema definition
// (invariant under field order, alias order, union branch order, reserved tag order, and Doc comments).
func (s SchemaDef) CanonicalFingerprint() string {
	fields := make([]FieldDef, len(s.Fields))
	copy(fields, s.Fields)
	sort.Slice(fields, func(i, j int) bool {
		return fields[i].Name < fields[j].Name
	})
	resTags := append([]int(nil), s.ReservedTags...)
	sort.Ints(resTags)

	h := sha256.New()
	h.Write([]byte(strings.TrimSpace(s.FormatString()) + "|" + strings.TrimSpace(s.Namespace) + "." + strings.TrimSpace(s.Name) + "|res=" + fmt.Sprintf("%v", resTags) + ":"))
	for _, f := range fields {
		aliases := append([]string(nil), f.Aliases...)
		sort.Strings(aliases)
		unions := make([]string, len(f.UnionTypes))
		for i, ut := range f.UnionTypes {
			unions[i] = string(ut)
		}
		sort.Strings(unions)
		h.Write([]byte(fmt.Sprintf("%s:tag=%d:%s:null=%t:union=%v:req=%t:def=%t:%v:alias=%v:enum=%v;",
			strings.TrimSpace(f.Name), f.Tag, f.Type, f.Nullable, unions, f.Required, f.HasDefault, f.DefaultValue, aliases, f.EnumSymbols)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// FormatString returns the normalized SchemaFormat string.
func (s SchemaDef) FormatString() string {
	if s.Format == "" {
		return string(FormatAvro)
	}
	return string(s.Format)
}

// RegisteredSchema is an immutable versioned schema entry in the SchemaRegistry.
type RegisteredSchema struct {
	ID          uint32            `json:"id"`
	Subject     string            `json:"subject"`
	Version     int               `json:"version"`
	Fingerprint string            `json:"fingerprint"`
	Mode        CompatibilityMode `json:"mode"`
	Definition  SchemaDef         `json:"definition"`
}

// CheckPairCompatibility verifies whether readerSchema can safely read data written by writerSchema.
func CheckPairCompatibility(readerSchema, writerSchema SchemaDef, allowTypeWidening bool) error {
	violations := evaluatePairViolations(readerSchema, writerSchema, allowTypeWidening, 0, "pair")
	if len(violations) == 0 {
		return nil
	}
	return &CompatibilityReport{
		Mode:       CompatBackward,
		Compatible: false,
		Violations: violations,
	}
}

func isWideningAllowed(writerType, readerType FieldType) bool {
	switch writerType {
	case TypeInt32:
		return readerType == TypeInt64 || readerType == TypeFloat32 || readerType == TypeFloat64
	case TypeInt64:
		return readerType == TypeFloat32 || readerType == TypeFloat64
	case TypeFloat32:
		return readerType == TypeFloat64
	default:
		return false
	}
}

// CheckCompatibility evaluates candidate against history according to mode, returning a
// *CompatibilityReport (which wraps ErrIncompatibleSchema) when any violation occurs.
func CheckCompatibility(mode CompatibilityMode, history []SchemaDef, candidate SchemaDef) error {
	_, err := EvaluateCompatibility(mode, history, candidate)
	return err
}

// ValidatePayload verifies that payload satisfies all required fields and types of schema.
func ValidatePayload(schema SchemaDef, payload map[string]any) error {
	for _, f := range schema.Fields {
		val, exists := payload[f.Name]
		if !exists {
			if f.Required && !f.HasDefault && !f.Nullable {
				return fmt.Errorf("%w: missing required field %q", ErrPayloadValidationFailed, f.Name)
			}
			continue
		}
		if val == nil {
			if !f.Nullable && f.Required && !f.HasDefault {
				return fmt.Errorf("%w: null value disallowed for non-nullable required field %q", ErrPayloadValidationFailed, f.Name)
			}
			continue
		}
		if !matchesFieldType(f, val) {
			return fmt.Errorf("%w: field %q value %v (%T) does not match type %q", ErrPayloadValidationFailed, f.Name, val, val, f.Type)
		}
	}
	return nil
}

func matchesFieldType(f FieldDef, val any) bool {
	switch f.Type {
	case TypeString:
		_, ok := val.(string)
		return ok
	case TypeBool:
		_, ok := val.(bool)
		return ok
	case TypeBytes:
		_, ok := val.([]byte)
		if ok {
			return true
		}
		_, okStr := val.(string)
		return okStr
	case TypeInt32, TypeInt64:
		switch val.(type) {
		case int, int32, int64, float64:
			return true
		default:
			return false
		}
	case TypeFloat32, TypeFloat64:
		switch val.(type) {
		case float32, float64, int, int32, int64:
			return true
		default:
			return false
		}
	case TypeEnum:
		s, ok := val.(string)
		if !ok {
			return false
		}
		if len(f.EnumSymbols) == 0 {
			return true
		}
		for _, sym := range f.EnumSymbols {
			if sym == s {
				return true
			}
		}
		return false
	case TypeUnion:
		if len(f.UnionTypes) == 0 {
			return true
		}
		for _, ut := range f.UnionTypes {
			if matchesFieldType(FieldDef{Name: f.Name, Type: ut, EnumSymbols: f.EnumSymbols}, val) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

// SchemaRegistry manages versioned subject schemas and enforces evolution compatibility policies.
type SchemaRegistry struct {
	mu          sync.RWMutex
	defaultMode CompatibilityMode
	subjectMode map[string]CompatibilityMode
	bySubject   map[string][]RegisteredSchema
	byID        map[uint32]RegisteredSchema
	nextID      uint32
}

// NewSchemaRegistry creates a new SchemaRegistry with defaultMode (defaults to CompatFullTransitive if empty).
func NewSchemaRegistry(defaultMode CompatibilityMode) *SchemaRegistry {
	if defaultMode == "" {
		defaultMode = CompatFullTransitive
	}
	return &SchemaRegistry{
		defaultMode: defaultMode,
		subjectMode: make(map[string]CompatibilityMode),
		bySubject:   make(map[string][]RegisteredSchema),
		byID:        make(map[uint32]RegisteredSchema),
	}
}

// SetSubjectCompatibility configures the compatibility policy for a specific subject.
func (r *SchemaRegistry) SetSubjectCompatibility(subject string, mode CompatibilityMode) {
	r.mu.Lock()
	r.subjectMode[strings.TrimSpace(subject)] = mode
	r.mu.Unlock()
}

// Register validates compatibility and registers a new schema version under subject (or returns existing if identical).
func (r *SchemaRegistry) Register(subject string, def SchemaDef) (RegisteredSchema, error) {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return RegisteredSchema{}, errors.New("schemareg: subject is required")
	}
	fp := def.CanonicalFingerprint()

	r.mu.Lock()
	defer r.mu.Unlock()

	existing := r.bySubject[subject]
	for _, reg := range existing {
		if reg.Fingerprint == fp {
			return reg, nil
		}
	}

	mode := r.defaultMode
	if m, ok := r.subjectMode[subject]; ok && m != "" {
		mode = m
	}

	historyDefs := make([]SchemaDef, len(existing))
	for i, reg := range existing {
		historyDefs[i] = reg.Definition
	}
	if err := CheckCompatibility(mode, historyDefs, def); err != nil {
		return RegisteredSchema{}, err
	}

	r.nextID++
	reg := RegisteredSchema{
		ID:          r.nextID,
		Subject:     subject,
		Version:     len(existing) + 1,
		Fingerprint: fp,
		Mode:        mode,
		Definition:  def,
	}
	r.bySubject[subject] = append(existing, reg)
	r.byID[reg.ID] = reg
	return reg, nil
}

// GetByID retrieves a registered schema by its global 32-bit ID.
func (r *SchemaRegistry) GetByID(id uint32) (RegisteredSchema, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	reg, ok := r.byID[id]
	if !ok {
		return RegisteredSchema{}, ErrSchemaNotFound
	}
	return reg, nil
}

// GetByVersion retrieves a specific version (1-based) of a subject's schema.
func (r *SchemaRegistry) GetByVersion(subject string, version int) (RegisteredSchema, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := r.bySubject[strings.TrimSpace(subject)]
	if version <= 0 || version > len(list) {
		return RegisteredSchema{}, ErrSchemaNotFound
	}
	return list[version-1], nil
}

// Latest retrieves the latest registered schema for subject.
func (r *SchemaRegistry) Latest(subject string) (RegisteredSchema, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := r.bySubject[strings.TrimSpace(subject)]
	if len(list) == 0 {
		return RegisteredSchema{}, ErrSchemaNotFound
	}
	return list[len(list)-1], nil
}

// Subjects returns all registered subject names in sorted order.
func (r *SchemaRegistry) Subjects() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.bySubject))
	for s := range r.bySubject {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
