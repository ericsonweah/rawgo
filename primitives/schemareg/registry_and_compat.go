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
	TypeFloat64 FieldType = "double"
	TypeBool    FieldType = "boolean"
	TypeBytes   FieldType = "bytes"
	TypeEnum    FieldType = "enum"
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
	Name         string    `json:"name"`
	Type         FieldType `json:"type"`
	Required     bool      `json:"required"`
	HasDefault   bool      `json:"has_default"`
	DefaultValue any       `json:"default_value,omitempty"`
	Aliases      []string  `json:"aliases,omitempty"`
	EnumSymbols  []string  `json:"enum_symbols,omitempty"`
}

// SchemaDef represents a structured schema definition for a subject version.
type SchemaDef struct {
	Name      string       `json:"name"`
	Namespace string       `json:"namespace,omitempty"`
	Format    SchemaFormat `json:"format"`
	Fields    []FieldDef   `json:"fields"`
}

// CanonicalFingerprint computes a deterministic SHA-256 fingerprint of the normalized schema definition.
func (s SchemaDef) CanonicalFingerprint() string {
	fields := make([]FieldDef, len(s.Fields))
	copy(fields, s.Fields)
	sort.Slice(fields, func(i, j int) bool {
		return fields[i].Name < fields[j].Name
	})
	h := sha256.New()
	h.Write([]byte(strings.TrimSpace(s.FormatString()) + "|" + strings.TrimSpace(s.Namespace) + "." + strings.TrimSpace(s.Name) + ":"))
	for _, f := range fields {
		h.Write([]byte(fmt.Sprintf("%s:%s:req=%t:def=%t:%v;", f.Name, f.Type, f.Required, f.HasDefault, f.DefaultValue)))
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
	writerByName := make(map[string]FieldDef, len(writerSchema.Fields))
	for _, wf := range writerSchema.Fields {
		writerByName[wf.Name] = wf
	}

	for _, rf := range readerSchema.Fields {
		wf, found := writerByName[rf.Name]
		if !found {
			// Try alias lookup in writer
			for _, alias := range rf.Aliases {
				if candidate, ok := writerByName[alias]; ok {
					wf = candidate
					found = true
					break
				}
			}
		}
		if !found {
			// Field exists in reader but not in writer: reader MUST have a default or be optional
			if rf.Required && !rf.HasDefault {
				return fmt.Errorf("%w: reader field %q added as required without a default value", ErrIncompatibleSchema, rf.Name)
			}
			continue
		}

		// Field exists in both: check type compatibility
		if rf.Type != wf.Type {
			if !allowTypeWidening || !isWideningAllowed(wf.Type, rf.Type) {
				return fmt.Errorf("%w: field %q changed type from %q to %q", ErrIncompatibleSchema, rf.Name, wf.Type, rf.Type)
			}
		}
		if rf.Type == TypeEnum && len(wf.EnumSymbols) > 0 {
			readerSyms := make(map[string]bool, len(rf.EnumSymbols))
			for _, sym := range rf.EnumSymbols {
				readerSyms[sym] = true
			}
			for _, wsym := range wf.EnumSymbols {
				if !readerSyms[wsym] {
					return fmt.Errorf("%w: enum field %q in reader is missing writer symbol %q", ErrIncompatibleSchema, rf.Name, wsym)
				}
			}
		}
	}
	return nil
}

func isWideningAllowed(writerType, readerType FieldType) bool {
	if writerType == TypeInt32 && (readerType == TypeInt64 || readerType == TypeFloat64) {
		return true
	}
	if writerType == TypeInt64 && readerType == TypeFloat64 {
		return true
	}
	return false
}

// CheckCompatibility evaluates candidate against history according to mode.
func CheckCompatibility(mode CompatibilityMode, history []SchemaDef, candidate SchemaDef) error {
	if len(history) == 0 || mode == CompatNone {
		return nil
	}
	latest := history[len(history)-1]

	switch mode {
	case CompatBackward:
		return CheckPairCompatibility(candidate, latest, true)
	case CompatBackwardTransitive:
		for i, old := range history {
			if err := CheckPairCompatibility(candidate, old, true); err != nil {
				return fmt.Errorf("backward-transitive check failed against v%d: %w", i+1, err)
			}
		}
		return nil
	case CompatForward:
		return CheckPairCompatibility(latest, candidate, true)
	case CompatForwardTransitive:
		for i, old := range history {
			if err := CheckPairCompatibility(old, candidate, true); err != nil {
				return fmt.Errorf("forward-transitive check failed against v%d: %w", i+1, err)
			}
		}
		return nil
	case CompatFull:
		if err := CheckPairCompatibility(candidate, latest, false); err != nil {
			return err
		}
		return CheckPairCompatibility(latest, candidate, false)
	case CompatFullTransitive:
		for i, old := range history {
			if err := CheckPairCompatibility(candidate, old, false); err != nil {
				return fmt.Errorf("full-transitive backward check failed against v%d: %w", i+1, err)
			}
			if err := CheckPairCompatibility(old, candidate, false); err != nil {
				return fmt.Errorf("full-transitive forward check failed against v%d: %w", i+1, err)
			}
		}
		return nil
	default:
		return CheckPairCompatibility(candidate, latest, true)
	}
}

// ValidatePayload verifies that payload satisfies all required fields and types of schema.
func ValidatePayload(schema SchemaDef, payload map[string]any) error {
	for _, f := range schema.Fields {
		val, exists := payload[f.Name]
		if !exists || val == nil {
			if f.Required && !f.HasDefault {
				return fmt.Errorf("%w: missing required field %q", ErrPayloadValidationFailed, f.Name)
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
	case TypeInt32, TypeInt64:
		switch val.(type) {
		case int, int32, int64, float64:
			return true
		default:
			return false
		}
	case TypeFloat64:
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
