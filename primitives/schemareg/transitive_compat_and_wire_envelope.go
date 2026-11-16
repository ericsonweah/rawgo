package schemareg

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ViolationCode categorizes a structured schema evolution violation.
type ViolationCode string

const (
	ViolationMissingRequiredDefault  ViolationCode = "MISSING_REQUIRED_DEFAULT"
	ViolationTypeNarrowing           ViolationCode = "TYPE_NARROWING_OR_MISMATCH"
	ViolationEnumNarrowing           ViolationCode = "ENUM_SYMBOL_NARROWING"
	ViolationUnionIncompatible       ViolationCode = "UNION_BRANCH_INCOMPATIBLE"
	ViolationNullabilityIncompatible ViolationCode = "NULLABILITY_INCOMPATIBLE"
	ViolationFieldTagReuse           ViolationCode = "FIELD_TAG_REUSE"
)

// CompatibilityViolation describes a concrete compatibility failure between a candidate
// schema and a historical subject schema version.
type CompatibilityViolation struct {
	Code           ViolationCode `json:"code"`
	SubjectVersion int           `json:"subject_version,omitempty"`
	Direction      string        `json:"direction"` // "backward", "forward", or "tag_history"
	Field          string        `json:"field"`
	Tag            int           `json:"tag,omitempty"`
	WriterType     string        `json:"writer_type,omitempty"`
	ReaderType     string        `json:"reader_type,omitempty"`
	Detail         string        `json:"detail"`
}

func (v CompatibilityViolation) String() string {
	if v.SubjectVersion > 0 {
		return fmt.Sprintf("[%s v%d %s field=%q] %s", v.Code, v.SubjectVersion, v.Direction, v.Field, v.Detail)
	}
	return fmt.Sprintf("[%s %s field=%q] %s", v.Code, v.Direction, v.Field, v.Detail)
}

// CompatibilityReport summarizes the full evaluation of a candidate schema across the
// configured CompatibilityMode lattice and unwraps to ErrIncompatibleSchema on failure.
type CompatibilityReport struct {
	Mode       CompatibilityMode        `json:"mode"`
	Compatible bool                     `json:"compatible"`
	Violations []CompatibilityViolation `json:"violations,omitempty"`
}

// Error implements error for CompatibilityReport.
func (r *CompatibilityReport) Error() string {
	if r == nil || r.Compatible || len(r.Violations) == 0 {
		return ""
	}
	parts := make([]string, len(r.Violations))
	for i, v := range r.Violations {
		parts[i] = v.String()
	}
	return fmt.Sprintf("%s (%s): %s", ErrIncompatibleSchema.Error(), r.Mode, strings.Join(parts, "; "))
}

// Unwrap allows errors.Is(err, ErrIncompatibleSchema) to succeed seamlessly.
func (r *CompatibilityReport) Unwrap() error {
	if r == nil || r.Compatible {
		return nil
	}
	return ErrIncompatibleSchema
}

// EvaluateCompatibility evaluates candidate against history under the 7-mode compatibility
// lattice (NONE, BACKWARD, FORWARD, FULL, BACKWARD_TRANSITIVE, FORWARD_TRANSITIVE, FULL_TRANSITIVE),
// returning a structured *CompatibilityReport and a non-nil error if any violation is detected.
func EvaluateCompatibility(mode CompatibilityMode, history []SchemaDef, candidate SchemaDef) (*CompatibilityReport, error) {
	if mode == "" {
		mode = CompatFullTransitive
	}
	report := &CompatibilityReport{
		Mode:       mode,
		Compatible: true,
	}

	// Always validate internal duplicate tags inside candidate itself even at v1 (unless NONE).
	if mode != CompatNone {
		seenCandidateTags := make(map[int]string)
		reservedInCandidate := make(map[int]bool, len(candidate.ReservedTags))
		for _, rt := range candidate.ReservedTags {
			if rt > 0 {
				reservedInCandidate[rt] = true
			}
		}
		for _, f := range candidate.Fields {
			if f.Tag <= 0 {
				continue
			}
			if reservedInCandidate[f.Tag] {
				report.Violations = append(report.Violations, CompatibilityViolation{
					Code:      ViolationFieldTagReuse,
					Direction: "tag_history",
					Field:     f.Name,
					Tag:       f.Tag,
					Detail:    fmt.Sprintf("field %q uses reserved wire tag %d", f.Name, f.Tag),
				})
			}
			if prevField, dup := seenCandidateTags[f.Tag]; dup {
				report.Violations = append(report.Violations, CompatibilityViolation{
					Code:      ViolationFieldTagReuse,
					Direction: "tag_history",
					Field:     f.Name,
					Tag:       f.Tag,
					Detail:    fmt.Sprintf("duplicate wire tag %d shared by %q and %q", f.Tag, prevField, f.Name),
				})
			}
			seenCandidateTags[f.Tag] = f.Name
		}
	}

	if len(history) == 0 || mode == CompatNone {
		if len(report.Violations) > 0 {
			report.Compatible = false
			return report, report
		}
		return report, nil
	}

	// Check wire field tag reuse against relevant history window (latest for non-transitive, all history for transitive).
	tagHistoryStart := len(history) - 1
	switch mode {
	case CompatBackwardTransitive, CompatForwardTransitive, CompatFullTransitive:
		tagHistoryStart = 0
	}
	for i := tagHistoryStart; i < len(history); i++ {
		verNum := i + 1
		report.Violations = append(report.Violations, detectFieldTagReuse(history[i], verNum, candidate)...)
	}

	latestIdx := len(history) - 1
	latest := history[latestIdx]
	latestVer := latestIdx + 1

	switch mode {
	case CompatBackward:
		report.Violations = append(report.Violations,
			evaluatePairViolations(candidate, latest, true, latestVer, "backward")...)

	case CompatBackwardTransitive:
		for i, old := range history {
			report.Violations = append(report.Violations,
				evaluatePairViolations(candidate, old, true, i+1, "backward")...)
		}

	case CompatForward:
		report.Violations = append(report.Violations,
			evaluatePairViolations(latest, candidate, true, latestVer, "forward")...)

	case CompatForwardTransitive:
		for i, old := range history {
			report.Violations = append(report.Violations,
				evaluatePairViolations(old, candidate, true, i+1, "forward")...)
		}

	case CompatFull:
		report.Violations = append(report.Violations,
			evaluatePairViolations(candidate, latest, false, latestVer, "backward")...)
		report.Violations = append(report.Violations,
			evaluatePairViolations(latest, candidate, false, latestVer, "forward")...)

	case CompatFullTransitive:
		for i, old := range history {
			report.Violations = append(report.Violations,
				evaluatePairViolations(candidate, old, false, i+1, "backward")...)
			report.Violations = append(report.Violations,
				evaluatePairViolations(old, candidate, false, i+1, "forward")...)
		}

	default:
		report.Violations = append(report.Violations,
			evaluatePairViolations(candidate, latest, true, latestVer, "backward")...)
	}

	if len(report.Violations) > 0 {
		report.Compatible = false
		return report, report
	}
	return report, nil
}

func detectFieldTagReuse(historical SchemaDef, histVersion int, candidate SchemaDef) []CompatibilityViolation {
	var out []CompatibilityViolation
	histReserved := make(map[int]bool, len(historical.ReservedTags))
	for _, rt := range historical.ReservedTags {
		if rt > 0 {
			histReserved[rt] = true
		}
	}
	histByTag := make(map[int]FieldDef)
	for _, hf := range historical.Fields {
		if hf.Tag > 0 {
			histByTag[hf.Tag] = hf
		}
	}

	for _, cf := range candidate.Fields {
		if cf.Tag <= 0 {
			continue
		}
		if histReserved[cf.Tag] {
			out = append(out, CompatibilityViolation{
				Code:           ViolationFieldTagReuse,
				SubjectVersion: histVersion,
				Direction:      "tag_history",
				Field:          cf.Name,
				Tag:            cf.Tag,
				Detail:         fmt.Sprintf("field %q reuses tag %d retired/reserved in v%d", cf.Name, cf.Tag, histVersion),
			})
			continue
		}
		hf, exists := histByTag[cf.Tag]
		if !exists {
			continue
		}
		if !sameOrAliasedField(hf, cf) {
			out = append(out, CompatibilityViolation{
				Code:           ViolationFieldTagReuse,
				SubjectVersion: histVersion,
				Direction:      "tag_history",
				Field:          cf.Name,
				Tag:            cf.Tag,
				WriterType:     string(hf.Type),
				ReaderType:     string(cf.Type),
				Detail:         fmt.Sprintf("wire tag %d was bound to field %q in v%d and cannot be reused for unrelated field %q", cf.Tag, hf.Name, histVersion, cf.Name),
			})
		} else if hf.Type != cf.Type && !isWideningAllowed(hf.Type, cf.Type) && !isWideningAllowed(cf.Type, hf.Type) {
			out = append(out, CompatibilityViolation{
				Code:           ViolationFieldTagReuse,
				SubjectVersion: histVersion,
				Direction:      "tag_history",
				Field:          cf.Name,
				Tag:            cf.Tag,
				WriterType:     string(hf.Type),
				ReaderType:     string(cf.Type),
				Detail:         fmt.Sprintf("wire tag %d on field %q changed wire-incompatible type from %q (v%d) to %q", cf.Tag, cf.Name, hf.Type, histVersion, cf.Type),
			})
		}
	}
	return out
}

func sameOrAliasedField(a, b FieldDef) bool {
	if a.Name == b.Name {
		return true
	}
	for _, al := range a.Aliases {
		if al == b.Name {
			return true
		}
	}
	for _, bl := range b.Aliases {
		if bl == a.Name {
			return true
		}
	}
	return false
}

func effectiveFieldBranches(f FieldDef) []FieldType {
	if f.Type == TypeUnion && len(f.UnionTypes) > 0 {
		return f.UnionTypes
	}
	return []FieldType{f.Type}
}

func evaluatePairViolations(readerSchema, writerSchema SchemaDef, allowTypeWidening bool, subjectVer int, direction string) []CompatibilityViolation {
	var violations []CompatibilityViolation

	writerByName := make(map[string]FieldDef, len(writerSchema.Fields))
	for _, wf := range writerSchema.Fields {
		writerByName[wf.Name] = wf
	}

	for _, rf := range readerSchema.Fields {
		wf, found := writerByName[rf.Name]
		if !found {
			// Check reader aliases -> writer field name
			for _, alias := range rf.Aliases {
				if cand, ok := writerByName[alias]; ok {
					wf = cand
					found = true
					break
				}
			}
		}
		if !found {
			// Also check writer aliases -> reader field name (for forward/bidirectional symmetry)
			for _, cand := range writerSchema.Fields {
				for _, wAlias := range cand.Aliases {
					if wAlias == rf.Name {
						wf = cand
						found = true
						break
					}
				}
				if found {
					break
				}
			}
		}

		if !found {
			// Reader expects rf, which writer does not emit: reader MUST be optional/nullable or have a default.
			if rf.Required && !rf.HasDefault && !rf.Nullable {
				violations = append(violations, CompatibilityViolation{
					Code:           ViolationMissingRequiredDefault,
					SubjectVersion: subjectVer,
					Direction:      direction,
					Field:          rf.Name,
					Tag:            rf.Tag,
					ReaderType:     string(rf.Type),
					Detail:         fmt.Sprintf("reader requires field %q without a default value when reading writer data", rf.Name),
				})
			}
			continue
		}

		// Check nullability compatibility: if writer can write null, reader must accept null or supply a default.
		if wf.Nullable && !rf.Nullable && !rf.HasDefault {
			violations = append(violations, CompatibilityViolation{
				Code:           ViolationNullabilityIncompatible,
				SubjectVersion: subjectVer,
				Direction:      direction,
				Field:          rf.Name,
				Tag:            rf.Tag,
				WriterType:     string(wf.Type) + "|null",
				ReaderType:     string(rf.Type),
				Detail:         fmt.Sprintf("field %q is nullable in writer but non-nullable without default in reader", rf.Name),
			})
		}

		// Union vs primitive / union compatibility.
		if wf.Type == TypeUnion || rf.Type == TypeUnion {
			wBranches := effectiveFieldBranches(wf)
			rBranches := effectiveFieldBranches(rf)
			for _, wb := range wBranches {
				covered := false
				for _, rb := range rBranches {
					if wb == rb || (allowTypeWidening && isWideningAllowed(wb, rb)) {
						covered = true
						break
					}
				}
				if !covered {
					violations = append(violations, CompatibilityViolation{
						Code:           ViolationUnionIncompatible,
						SubjectVersion: subjectVer,
						Direction:      direction,
						Field:          rf.Name,
						Tag:            rf.Tag,
						WriterType:     fmt.Sprintf("%v", wBranches),
						ReaderType:     fmt.Sprintf("%v", rBranches),
						Detail:         fmt.Sprintf("union field %q in reader does not accept writer union branch %q", rf.Name, wb),
					})
				}
			}
			continue
		}

		// Standard scalar/enum type evolution check.
		if rf.Type != wf.Type {
			if !allowTypeWidening || !isWideningAllowed(wf.Type, rf.Type) {
				violations = append(violations, CompatibilityViolation{
					Code:           ViolationTypeNarrowing,
					SubjectVersion: subjectVer,
					Direction:      direction,
					Field:          rf.Name,
					Tag:            rf.Tag,
					WriterType:     string(wf.Type),
					ReaderType:     string(rf.Type),
					Detail:         fmt.Sprintf("field %q narrowed or incompatibly changed type from %q to %q", rf.Name, wf.Type, rf.Type),
				})
			}
		}

		if rf.Type == TypeEnum && wf.Type == TypeEnum && len(wf.EnumSymbols) > 0 {
			readerSyms := make(map[string]bool, len(rf.EnumSymbols))
			for _, sym := range rf.EnumSymbols {
				readerSyms[sym] = true
			}
			for _, wsym := range wf.EnumSymbols {
				if !readerSyms[wsym] {
					violations = append(violations, CompatibilityViolation{
						Code:           ViolationEnumNarrowing,
						SubjectVersion: subjectVer,
						Direction:      direction,
						Field:          rf.Name,
						Tag:            rf.Tag,
						WriterType:     strings.Join(wf.EnumSymbols, ","),
						ReaderType:     strings.Join(rf.EnumSymbols, ","),
						Detail:         fmt.Sprintf("enum field %q in reader removed writer symbol %q", rf.Name, wsym),
					})
				}
			}
		}
	}

	return violations
}

// =============================================================================
// 2. Canonical Normalized Schema SHA-256 Fingerprinting
// =============================================================================

var nonSemanticSchemaKeys = map[string]bool{
	"doc":      true,
	"comment":  true,
	"$comment": true,
}

var primitiveTypeNames = map[string]bool{
	"null":    true,
	"boolean": true,
	"int":     true,
	"long":    true,
	"float":   true,
	"double":  true,
	"bytes":   true,
	"string":  true,
}

// stripJSONComments strips // line comments and /* ... */ block comments from
// raw schema text while preserving comment-like sequences inside quoted JSON strings.
func stripJSONComments(src string) (string, error) {
	var out strings.Builder
	out.Grow(len(src))
	inString := false
	escaped := false

	for i := 0; i < len(src); i++ {
		c := src[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}

		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if i < len(src) {
					out.WriteByte('\n')
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				closed := false
				for i+1 < len(src) {
					if src[i] == '*' && src[i+1] == '/' {
						i++
						closed = true
						break
					}
					i++
				}
				if !closed {
					return "", errors.New("schemareg: unterminated /* block comment in schema")
				}
				out.WriteByte(' ')
				continue
			}
		}
		out.WriteByte(c)
	}
	return out.String(), nil
}

func normalizeSchemaAST(node any, parentKey string) any {
	switch v := node.(type) {
	case map[string]any:
		cleaned := make(map[string]any, len(v))
		for k, child := range v {
			if nonSemanticSchemaKeys[k] {
				continue
			}
			// Drop defaultformat noise like "has_default": false or empty slices
			if k == "aliases" || k == "reserved_tags" {
				if arr, ok := child.([]any); ok && len(arr) == 0 {
					continue
				}
			}
			cleaned[k] = normalizeSchemaAST(child, k)
		}
		// Avro Parsing Canonical Form rule: collapse {"type": "string"} -> "string"
		if len(cleaned) == 1 {
			if tStr, ok := cleaned["type"].(string); ok && primitiveTypeNames[tStr] {
				return tStr
			}
		}
		return cleaned

	case []any:
		out := make([]any, len(v))
		for i, elem := range v {
			out[i] = normalizeSchemaAST(elem, parentKey)
		}
		// Canonicalize order-independent sets (aliases, reserved_tags, fields by name if named objects).
		switch parentKey {
		case "aliases":
			sort.Slice(out, func(i, j int) bool {
				return fmt.Sprint(out[i]) < fmt.Sprint(out[j])
			})
		case "reserved_tags":
			sort.Slice(out, func(i, j int) bool {
				return fmt.Sprint(out[i]) < fmt.Sprint(out[j])
			})
		case "fields":
			allNamed := len(out) > 1
			for _, item := range out {
				m, ok := item.(map[string]any)
				if !ok || m["name"] == nil {
					allNamed = false
					break
				}
			}
			if allNamed {
				sort.Slice(out, func(i, j int) bool {
					mi := out[i].(map[string]any)
					mj := out[j].(map[string]any)
					return fmt.Sprint(mi["name"]) < fmt.Sprint(mj["name"])
				})
			}
		}
		return out

	default:
		return v
	}
}

func writeCanonicalJSON(buf *bytes.Buffer, v any) error {
	switch val := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonicalJSON(buf, val[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil

	case []any:
		buf.WriteByte('[')
		for i, elem := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSON(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil

	case json.Number:
		// Canonicalize integral numbers without trailing .0 (e.g. 1.0 -> 1).
		if i64, err := val.Int64(); err == nil {
			buf.WriteString(fmt.Sprintf("%d", i64))
			return nil
		}
		f64, err := val.Float64()
		if err != nil {
			return err
		}
		b, err := json.Marshal(f64)
		if err != nil {
			return err
		}
		buf.Write(b)
		return nil

	default:
		b, err := json.Marshal(val)
		if err != nil {
			return err
		}
		buf.Write(b)
		return nil
	}
}

// NormalizeSchemaJSON strips // and /* */ comments, removes non-semantic documentation
// fields, normalizes primitive type shorthands, sorts object keys and order-independent
// arrays, and emits compact canonical JSON bytes.
func NormalizeSchemaJSON(rawSchema string) ([]byte, error) {
	stripped, err := stripJSONComments(rawSchema)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(stripped)
	if trimmed == "" {
		return nil, errors.New("schemareg: empty schema definition")
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("schemareg: invalid schema JSON: %w", err)
	}
	normalized := normalizeSchemaAST(parsed, "")
	var buf bytes.Buffer
	if err := writeCanonicalJSON(&buf, normalized); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// CanonicalSchemaFingerprint computes the SHA-256 hex fingerprint of a normalized schema,
// invariant under JSON object key order, whitespace, indentation, // and /* */ comments,
// doc/comment annotations, and Avro primitive type shorthand forms.
func CanonicalSchemaFingerprint(rawSchema string) (string, error) {
	norm, err := NormalizeSchemaJSON(rawSchema)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(norm)
	return hex.EncodeToString(sum[:]), nil
}

// ParseSchemaText parses a JSON/Avro raw schema (with optional comments) into a SchemaDef.
func ParseSchemaText(rawSchema string) (SchemaDef, error) {
	stripped, err := stripJSONComments(rawSchema)
	if err != nil {
		return SchemaDef{}, err
	}
	var rawObj map[string]any
	if err := json.Unmarshal([]byte(stripped), &rawObj); err != nil {
		return SchemaDef{}, fmt.Errorf("schemareg: invalid schema JSON: %w", err)
	}

	def := SchemaDef{
		Name:      fmt.Sprint(rawObj["name"]),
		Namespace: stringOrEmpty(rawObj["namespace"]),
		Format:    SchemaFormat(strings.ToUpper(stringOrEmpty(rawObj["format"]))),
	}
	if def.Format == "" {
		def.Format = FormatAvro
	}
	if resRaw, ok := rawObj["reserved_tags"].([]any); ok {
		for _, item := range resRaw {
			if tagFloat, ok := item.(float64); ok {
				def.ReservedTags = append(def.ReservedTags, int(tagFloat))
			}
		}
	}

	fieldsRaw, _ := rawObj["fields"].([]any)
	for _, fItem := range fieldsRaw {
		fm, ok := fItem.(map[string]any)
		if !ok {
			continue
		}
		fd := FieldDef{
			Name:     stringOrEmpty(fm["name"]),
			Required: true,
		}
		if reqBool, hasReq := fm["required"].(bool); hasReq {
			fd.Required = reqBool
		}
		if tagNum, hasTag := fm["tag"].(float64); hasTag {
			fd.Tag = int(tagNum)
		}
		if defVal, hasDef := fm["default"]; hasDef {
			fd.HasDefault = true
			fd.DefaultValue = defVal
		} else if hasDefBool, ok := fm["has_default"].(bool); ok && hasDefBool {
			fd.HasDefault = true
			fd.DefaultValue = fm["default_value"]
		}
		if alRaw, ok := fm["aliases"].([]any); ok {
			for _, a := range alRaw {
				if s, ok := a.(string); ok {
					fd.Aliases = append(fd.Aliases, s)
				}
			}
		}
		parseRawFieldType(&fd, fm["type"], fm)
		def.Fields = append(def.Fields, fd)
	}
	return def, nil
}

func parseRawFieldType(fd *FieldDef, tRaw any, fm map[string]any) {
	switch tv := tRaw.(type) {
	case string:
		fd.Type = FieldType(tv)
	case map[string]any:
		inner := stringOrEmpty(tv["type"])
		fd.Type = FieldType(inner)
		if syms, ok := tv["symbols"].([]any); ok {
			for _, s := range syms {
				if str, ok := s.(string); ok {
					fd.EnumSymbols = append(fd.EnumSymbols, str)
				}
			}
		}
	case []any:
		var branches []FieldType
		for _, elem := range tv {
			if s, ok := elem.(string); ok {
				if s == "null" {
					fd.Nullable = true
					continue
				}
				branches = append(branches, FieldType(s))
			} else if m, ok := elem.(map[string]any); ok {
				branches = append(branches, FieldType(stringOrEmpty(m["type"])))
			}
		}
		if len(branches) == 1 {
			fd.Type = branches[0]
		} else if len(branches) > 1 {
			fd.Type = TypeUnion
			fd.UnionTypes = branches
		}
	}
	if syms, ok := fm["enum_symbols"].([]any); ok && len(fd.EnumSymbols) == 0 {
		for _, s := range syms {
			if str, ok := s.(string); ok {
				fd.EnumSymbols = append(fd.EnumSymbols, str)
			}
		}
	}
	if nb, ok := fm["nullable"].(bool); ok && nb {
		fd.Nullable = true
	}
}

func stringOrEmpty(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// RegisterRawSchema normalizes rawSchema via CanonicalSchemaFingerprint, parses its SchemaDef,
// checks compatibility under subject's policy, and deduplicates equivalent schemas to the same Schema ID.
func (r *SchemaRegistry) RegisterRawSchema(subject, rawSchema string) (RegisteredSchema, error) {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return RegisteredSchema{}, errors.New("schemareg: subject is required")
	}
	fp, err := CanonicalSchemaFingerprint(rawSchema)
	if err != nil {
		return RegisteredSchema{}, err
	}
	def, err := ParseSchemaText(rawSchema)
	if err != nil {
		return RegisteredSchema{}, err
	}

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

// =============================================================================
// 3. Confluent-Style 5-Byte Magic Header + Schema-ID Binary Wire Framing
// =============================================================================

// EncodeSchemaFramedPayload prepends the 5-byte Confluent-compatible binary wire header
// (0x00 magic byte + 4-byte big-endian uint32 schemaID) onto arbitrary binary payload bytes.
func EncodeSchemaFramedPayload(schemaID uint32, payload []byte) ([]byte, error) {
	if schemaID == 0 {
		return nil, fmt.Errorf("%w: schemaID must be > 0", ErrInvalidWireFrame)
	}
	frame := make([]byte, 5+len(payload))
	frame[0] = WireMagicByte
	binary.BigEndian.PutUint32(frame[1:5], schemaID)
	copy(frame[5:], payload)
	return frame, nil
}

// DecodeSchemaFramedPayload validates the 5-byte binary wire header (0x00 magic byte +
// non-zero 4-byte big-endian schemaID) and returns (schemaID, payloadCopy, nil).
func DecodeSchemaFramedPayload(frame []byte) (uint32, []byte, error) {
	if len(frame) < 5 || frame[0] != WireMagicByte {
		return 0, nil, ErrInvalidWireFrame
	}
	schemaID := binary.BigEndian.Uint32(frame[1:5])
	if schemaID == 0 {
		return 0, nil, fmt.Errorf("%w: schemaID cannot be 0", ErrInvalidWireFrame)
	}
	payload := make([]byte, len(frame)-5)
	copy(payload, frame[5:])
	return schemaID, payload, nil
}

// =============================================================================
// 4. Declarative Bidirectional Schema Lens / Multi-Hop Projection
// =============================================================================

// FieldLensOp identifies a declarative bidirectional schema lens transformation.
type FieldLensOp string

const (
	LensRename  FieldLensOp = "rename"
	LensDefault FieldLensOp = "default"
	LensDrop    FieldLensOp = "drop"
	LensMapEnum FieldLensOp = "map_enum"
)

// FieldLensRule defines a reversible transformation rule between adjacent schema versions.
type FieldLensRule struct {
	Op              FieldLensOp       `json:"op"`
	Field           string            `json:"field"`
	TargetField     string            `json:"target_field,omitempty"`
	ForwardDefault  any               `json:"forward_default,omitempty"`
	BackwardDefault any               `json:"backward_default,omitempty"`
	ForwardValueMap map[string]string `json:"forward_value_map,omitempty"`
	ReverseValueMap map[string]string `json:"reverse_value_map,omitempty"`
}

// SchemaLens binds declarative FieldLensRules to an adjacent version hop (FromVersion -> ToVersion).
// When projecting backward (ToVersion -> FromVersion), each rule is automatically inverted!
type SchemaLens struct {
	FromVersion int             `json:"from_version"`
	ToVersion   int             `json:"to_version"`
	Rules       []FieldLensRule `json:"rules"`
}

// ProjectRecordBetweenVersions projects record from fromVersion to toVersion across
// multi-hop version chains (both upcasting v1 -> vN and downcasting vN -> v1),
// applying declarative SchemaLens rules, bidirectional FieldDef.Aliases, default injection,
// type coercion, and field drop rules, then validating against the target schema.
func ProjectRecordBetweenVersions(
	reg *SchemaRegistry,
	subject string,
	fromVersion, toVersion int,
	record map[string]any,
	lenses ...SchemaLens,
) (map[string]any, error) {
	if reg == nil {
		return nil, errors.New("schemareg: SchemaRegistry is nil")
	}
	srcReg, err := reg.GetByVersion(subject, fromVersion)
	if err != nil {
		return nil, err
	}
	dstReg, err := reg.GetByVersion(subject, toVersion)
	if err != nil {
		return nil, err
	}

	cur := clonePayload(record)
	if fromVersion == toVersion {
		projected := projectSingleStep(srcReg.Definition, dstReg.Definition, cur)
		if err := ValidatePayload(dstReg.Definition, projected); err != nil {
			return nil, err
		}
		return projected, nil
	}

	step := 1
	if toVersion < fromVersion {
		step = -1
	}

	curDef := srcReg.Definition
	for v := fromVersion; v != toVersion; v += step {
		nextV := v + step
		nextReg, err := reg.GetByVersion(subject, nextV)
		if err != nil {
			return nil, err
		}
		nextDef := nextReg.Definition

		// Apply matching declarative SchemaLens (either forward v->nextV or inverted nextV->v).
		for _, lens := range lenses {
			if lens.FromVersion == v && lens.ToVersion == nextV {
				cur = applyLensForward(cur, lens.Rules)
			} else if lens.FromVersion == nextV && lens.ToVersion == v {
				cur = applyLensInverse(cur, lens.Rules)
			}
		}

		cur = projectSingleStep(curDef, nextDef, cur)
		curDef = nextDef
	}

	if err := ValidatePayload(dstReg.Definition, cur); err != nil {
		return nil, err
	}
	return cur, nil
}

func applyLensForward(in map[string]any, rules []FieldLensRule) map[string]any {
	out := clonePayload(in)
	for _, r := range rules {
		switch r.Op {
		case LensRename:
			if val, ok := out[r.Field]; ok {
				out[r.TargetField] = val
				delete(out, r.Field)
			}
		case LensDefault:
			if val, ok := out[r.Field]; !ok || val == nil {
				out[r.Field] = r.ForwardDefault
			}
		case LensDrop:
			delete(out, r.Field)
		case LensMapEnum:
			if s, ok := out[r.Field].(string); ok {
				if mapped, exists := r.ForwardValueMap[s]; exists {
					out[r.Field] = mapped
				}
			}
		}
	}
	return out
}

func applyLensInverse(in map[string]any, rules []FieldLensRule) map[string]any {
	out := clonePayload(in)
	// Execute in reverse rule order for exact algebraic inversion.
	for i := len(rules) - 1; i >= 0; i-- {
		r := rules[i]
		switch r.Op {
		case LensRename:
			if val, ok := out[r.TargetField]; ok {
				out[r.Field] = val
				delete(out, r.TargetField)
			}
		case LensDefault:
			delete(out, r.Field)
		case LensDrop:
			if _, ok := out[r.Field]; !ok && r.BackwardDefault != nil {
				out[r.Field] = r.BackwardDefault
			}
		case LensMapEnum:
			if s, ok := out[r.Field].(string); ok {
				if mapped, exists := r.ReverseValueMap[s]; exists {
					out[r.Field] = mapped
				} else {
					for fk, fv := range r.ForwardValueMap {
						if fv == s {
							out[r.Field] = fk
							break
						}
					}
				}
			}
		}
	}
	return out
}

func projectSingleStep(srcDef, dstDef SchemaDef, in map[string]any) map[string]any {
	out := make(map[string]any, len(dstDef.Fields))
	for _, df := range dstDef.Fields {
		// 1. Direct name match
		if val, ok := in[df.Name]; ok && val != nil {
			out[df.Name] = coerceProjectedValue(df.Type, val)
			continue
		}
		// 2. Destination field's declared Aliases (upcast alias resolution)
		matched := false
		for _, alias := range df.Aliases {
			if val, ok := in[alias]; ok && val != nil {
				out[df.Name] = coerceProjectedValue(df.Type, val)
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		// 3. Reverse alias lookup in source schema (downcast alias resolution!)
		for _, sf := range srcDef.Fields {
			for _, sAlias := range sf.Aliases {
				if sAlias == df.Name {
					if val, ok := in[sf.Name]; ok && val != nil {
						out[df.Name] = coerceProjectedValue(df.Type, val)
						matched = true
						break
					}
				}
			}
			if matched {
				break
			}
		}
		if matched {
			continue
		}
		// 4. Default injection or explicit null preservation for nullable fields
		if df.HasDefault {
			out[df.Name] = coerceProjectedValue(df.Type, df.DefaultValue)
		} else if rawVal, exists := in[df.Name]; exists && rawVal == nil && df.Nullable {
			out[df.Name] = nil
		}
	}
	// Fields absent from dstDef.Fields are deterministically dropped by projection.
	return out
}

func coerceProjectedValue(targetType FieldType, val any) any {
	switch targetType {
	case TypeInt32:
		switch n := val.(type) {
		case int:
			return int32(n)
		case int64:
			return int32(n)
		case float64:
			return int32(n)
		}
	case TypeInt64:
		switch n := val.(type) {
		case int:
			return int64(n)
		case int32:
			return int64(n)
		case float64:
			return int64(n)
		}
	case TypeFloat64:
		switch n := val.(type) {
		case int:
			return float64(n)
		case int32:
			return float64(n)
		case int64:
			return float64(n)
		case float32:
			return float64(n)
		}
	}
	return val
}
