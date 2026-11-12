package rawsql

import (
	"bytes"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// Null[T] is a generic nullable value wrapper that preserves SQL NULL versus zero
// values across scanning, parameter binding, and JSON serialization.
type Null[T any] struct {
	V     T
	Valid bool
}

// Some constructs a valid (non-NULL) Null[T].
func Some[T any](v T) Null[T] {
	return Null[T]{V: v, Valid: true}
}

// None constructs a NULL Null[T].
func None[T any]() Null[T] {
	return Null[T]{Valid: false}
}

// ValueOr returns n.V when Valid is true, or fallback when NULL.
func (n Null[T]) ValueOr(fallback T) T {
	if n.Valid {
		return n.V
	}
	return fallback
}

// Ptr returns a pointer to a copy of n.V when Valid is true, or nil when NULL.
func (n Null[T]) Ptr() *T {
	if !n.Valid {
		return nil
	}
	v := n.V
	return &v
}

// Value implements driver.Valuer.
func (n Null[T]) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	if valuer, ok := any(n.V).(driver.Valuer); ok {
		return valuer.Value()
	}
	// Defensive copy for []byte
	if b, ok := any(n.V).([]byte); ok {
		cp := make([]byte, len(b))
		copy(cp, b)
		return cp, nil
	}
	return any(n.V), nil
}

// Scan implements sql.Scanner with exact integer-range, decimal, timestamp, and byte-copy checks.
func (n *Null[T]) Scan(src any) error {
	if n == nil {
		return errors.New("rawsql: Null.Scan on nil pointer")
	}
	if src == nil {
		var zero T
		n.V = zero
		n.Valid = false
		return nil
	}
	var dst T
	if err := convertAssignStrict(reflect.ValueOf(&dst).Elem(), src, ScanOptions{}); err != nil {
		return err
	}
	n.V = dst
	n.Valid = true
	return nil
}

// MarshalJSON serializes Invalid as JSON null and Valid as JSON(V).
func (n Null[T]) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte("null"), nil
	}
	return json.Marshal(n.V)
}

// UnmarshalJSON deserializes JSON null as Invalid and any other valid JSON value into V.
func (n *Null[T]) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		var zero T
		n.V = zero
		n.Valid = false
		return nil
	}
	var v T
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	n.V = v
	n.Valid = true
	return nil
}

// JSONColumn[T] wraps an arbitrary Go struct/slice/map so it binds as UTF-8 JSON text/bytes
// via driver.Valuer and decodes safely from SQL JSON/TEXT/BLOB columns via sql.Scanner.
type JSONColumn[T any] struct {
	V     T
	Valid bool
}

// NewJSONColumn constructs a non-NULL JSONColumn[T].
func NewJSONColumn[T any](v T) JSONColumn[T] {
	return JSONColumn[T]{V: v, Valid: true}
}

// Value implements driver.Valuer, serializing V to UTF-8 JSON string (or nil when !Valid).
func (j JSONColumn[T]) Value() (driver.Value, error) {
	if !j.Valid {
		return nil, nil
	}
	raw, err := json.Marshal(j.V)
	if err != nil {
		return nil, fmt.Errorf("rawsql: marshal JSONColumn: %w", err)
	}
	return string(raw), nil
}

// Scan implements sql.Scanner, decoding UTF-8 JSON bytes or string without retaining driver buffers.
func (j *JSONColumn[T]) Scan(src any) error {
	if j == nil {
		return errors.New("rawsql: JSONColumn.Scan on nil pointer")
	}
	if src == nil {
		var zero T
		j.V = zero
		j.Valid = false
		return nil
	}
	var payload []byte
	switch s := src.(type) {
	case []byte:
		payload = bytes.TrimSpace(s)
	case string:
		payload = bytes.TrimSpace([]byte(s))
	default:
		return fmt.Errorf("rawsql: cannot scan %T into JSONColumn", src)
	}
	if len(payload) == 0 {
		return errors.New("rawsql: empty payload for JSONColumn")
	}
	var dst T
	if err := json.Unmarshal(payload, &dst); err != nil {
		return fmt.Errorf("rawsql: unmarshal JSONColumn: %w", err)
	}
	j.V = dst
	j.Valid = true
	return nil
}

// DefaultMarker represents the SQL DEFAULT keyword inside INSERT or UPDATE builders
// (for example, InsertInto("users").Columns("id", "role").Values(1, DefaultVal())).
// It is deliberately NOT a raw SQL string so untrusted values can never masquerade as DEFAULT.
type DefaultMarker struct{}

// DefaultVal returns a marker instructing InsertQuery/UpdateQuery to emit the SQL keyword DEFAULT
// instead of a bound parameter placeholder.
func DefaultVal() DefaultMarker {
	return DefaultMarker{}
}

// ScanOptions configures row-to-Go value and struct mapping policies.
type ScanOptions struct {
	// AllowUnmappedColumns permits SELECT columns that have no matching field on the target struct.
	// By default (false), unmapped columns fail with ErrUnmappedColumn so misspelled aliases surface immediately.
	AllowUnmappedColumns bool

	// AllowDuplicateColumns permits duplicate column names in a SELECT list (binding the first occurrence
	// and discarding duplicates). By default (false), duplicate column names fail with ErrDuplicateColumn.
	AllowDuplicateColumns bool

	// AllowFloatDecimalLoss permits scanning exact string/[]byte DECIMAL representations into float32/float64.
	// By default (false), scanning decimal text/bytes into float32/float64 fails with ErrPrecisionLoss.
	AllowFloatDecimalLoss bool

	// TimeLocation specifies the location used when parsing timezone-less SQL DATETIME / DATE strings.
	// Defaults to time.UTC (never implicitly converting to host-local time.Local).
	TimeLocation *time.Location
}

var (
	scannerInterfaceType = reflect.TypeFor[sql.Scanner]()
	timeValueType        = reflect.TypeFor[time.Time]()
	decimalValueType     = reflect.TypeFor[Decimal]()
	byteSliceType        = reflect.TypeFor[[]byte]()
	rawBytesType         = reflect.TypeFor[sql.RawBytes]()
)

// convertAssignStrict assigns a database/sql scanned source value (int64, uint64, float64, bool,
// []byte, string, time.Time, nil) into dstVal without silent truncation, integer overflow,
// float decimal precision loss, implicit timezone mutation, or retaining borrowed driver buffers.
func convertAssignStrict(dstVal reflect.Value, src any, opts ScanOptions) error {
	if !dstVal.CanSet() {
		return errors.New("rawsql: destination value is not settable")
	}

	// 1. Check sql.Scanner on addressable pointer to dstVal first (covers Decimal, Null[T], sql.Null*, custom types).
	if dstVal.CanAddr() {
		addr := dstVal.Addr()
		if addr.Type().Implements(scannerInterfaceType) {
			return addr.Interface().(sql.Scanner).Scan(src)
		}
	}

	// 2. Handle SQL NULL explicitly.
	if src == nil {
		switch dstVal.Kind() {
		case reflect.Pointer, reflect.Interface:
			dstVal.SetZero()
			return nil
		default:
			return fmt.Errorf("%w: destination type %s is not nullable", ErrNullValue, dstVal.Type())
		}
	}

	// Normalize sql.RawBytes to []byte before any further handling.
	if rb, ok := src.(sql.RawBytes); ok {
		src = []byte(rb)
	}

	// 3. Dereference pointer destinations (allocating non-nil target for non-NULL SQL values).
	if dstVal.Kind() == reflect.Pointer {
		elem := reflect.New(dstVal.Type().Elem())
		if err := convertAssignStrict(elem.Elem(), src, opts); err != nil {
			return err
		}
		dstVal.Set(elem)
		return nil
	}

	// 4. Special-case empty interface (any): always clone []byte so driver buffers are never retained!
	if dstVal.Kind() == reflect.Interface && dstVal.Type().NumMethod() == 0 {
		if b, ok := src.([]byte); ok {
			cp := make([]byte, len(b))
			copy(cp, b)
			dstVal.Set(reflect.ValueOf(cp))
			return nil
		}
		dstVal.Set(reflect.ValueOf(src))
		return nil
	}

	dstType := dstVal.Type()

	// 5. time.Time handling (preserving instant / explicit TimeLocation, default UTC).
	if dstType == timeValueType {
		tm, err := parseSQLTime(src, opts.TimeLocation)
		if err != nil {
			return err
		}
		dstVal.Set(reflect.ValueOf(tm))
		return nil
	}

	// 6. []byte / sql.RawBytes handling: ALWAYS allocate a fresh copy!
	if dstType == byteSliceType || dstType == rawBytesType || (dstVal.Kind() == reflect.Slice && dstType.Elem().Kind() == reflect.Uint8) {
		switch v := src.(type) {
		case []byte:
			cp := reflect.MakeSlice(dstType, len(v), len(v))
			reflect.Copy(cp, reflect.ValueOf(v))
			dstVal.Set(cp)
			return nil
		case string:
			raw := []byte(v)
			cp := reflect.MakeSlice(dstType, len(raw), len(raw))
			reflect.Copy(cp, reflect.ValueOf(raw))
			dstVal.Set(cp)
			return nil
		default:
			return fmt.Errorf("rawsql: cannot scan %T into %s", src, dstType)
		}
	}

	// 7. Primitive & defined scalar kinds.
	switch dstVal.Kind() {
	case reflect.String:
		switch v := src.(type) {
		case string:
			dstVal.SetString(v)
			return nil
		case []byte:
			dstVal.SetString(string(v))
			return nil
		case time.Time:
			dstVal.SetString(v.Format(time.RFC3339Nano))
			return nil
		case int64:
			dstVal.SetString(strconv.FormatInt(v, 10))
			return nil
		case uint64:
			dstVal.SetString(strconv.FormatUint(v, 10))
			return nil
		case bool:
			dstVal.SetString(strconv.FormatBool(v))
			return nil
		default:
			return fmt.Errorf("rawsql: cannot scan %T into string (%s)", src, dstType)
		}

	case reflect.Bool:
		b, err := parseSQLBool(src)
		if err != nil {
			return err
		}
		dstVal.SetBool(b)
		return nil

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		iv, err := parseSQLSignedInt(src, dstVal.Type().Bits())
		if err != nil {
			return err
		}
		dstVal.SetInt(iv)
		return nil

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		uv, err := parseSQLUnsignedInt(src, dstVal.Type().Bits())
		if err != nil {
			return err
		}
		dstVal.SetUint(uv)
		return nil

	case reflect.Float32, reflect.Float64:
		fv, err := parseSQLFloat(src, dstVal.Type().Bits(), opts.AllowFloatDecimalLoss)
		if err != nil {
			return err
		}
		dstVal.SetFloat(fv)
		return nil

	case reflect.Array:
		if dstType.Len() == 16 && dstType.Elem().Kind() == reflect.Uint8 {
			u16, err := parseSQLUUID16(src)
			if err != nil {
				return err
			}
			reflect.Copy(dstVal, reflect.ValueOf(u16[:]))
			return nil
		}

	case reflect.Slice:
		// 1D PostgreSQL array literal ("{a,b,NULL}") -> typed Go slice ([]int64, []string, []*int64, etc.)
		if dstType.Elem().Kind() != reflect.Uint8 {
			return scanPG1DArrayIntoSlice(dstVal, src, opts)
		}
	}

	return fmt.Errorf("rawsql: unsupported scan from %T into %s", src, dstType)
}

func parseSQLUUID16(src any) ([16]byte, error) {
	var out [16]byte
	switch v := src.(type) {
	case [16]byte:
		return v, nil
	case []byte:
		if len(v) == 16 {
			copy(out[:], v)
			return out, nil
		}
		return parseUUIDText16(string(v))
	case string:
		return parseUUIDText16(v)
	default:
		return out, fmt.Errorf("rawsql: cannot scan %T into [16]byte UUID", src)
	}
}

func parseUUIDText16(s string) ([16]byte, error) {
	var out [16]byte
	s = strings.TrimSpace(s)
	if len(s) == 38 && s[0] == '{' && s[37] == '}' {
		s = s[1:37]
	}
	if len(s) == 36 {
		if s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
			return out, fmt.Errorf("rawsql: invalid UUID format %q", s)
		}
		var compact [32]byte
		copy(compact[0:8], s[0:8])
		copy(compact[8:12], s[9:13])
		copy(compact[12:16], s[14:18])
		copy(compact[16:20], s[19:23])
		copy(compact[20:32], s[24:36])
		if _, err := hex.Decode(out[:], compact[:]); err != nil {
			return out, fmt.Errorf("rawsql: invalid UUID hex in %q: %w", s, err)
		}
		return out, nil
	}
	if len(s) == 32 {
		if _, err := hex.Decode(out[:], []byte(s)); err != nil {
			return out, fmt.Errorf("rawsql: invalid 32-char UUID hex %q: %w", s, err)
		}
		return out, nil
	}
	return out, fmt.Errorf("rawsql: invalid UUID length %d", len(s))
}

func scanPG1DArrayIntoSlice(dstVal reflect.Value, src any, opts ScanOptions) error {
	var raw string
	switch v := src.(type) {
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return fmt.Errorf("rawsql: cannot scan %T into slice %s", src, dstVal.Type())
	}

	tokens, err := parsePG1DArrayTokens(raw)
	if err != nil {
		return err
	}

	sliceType := dstVal.Type()
	elemType := sliceType.Elem()
	elemOpts := opts
	derefElem := elemType
	for derefElem.Kind() == reflect.Pointer {
		derefElem = derefElem.Elem()
	}
	if derefElem.Kind() == reflect.Float32 || derefElem.Kind() == reflect.Float64 {
		elemOpts.AllowFloatDecimalLoss = true
	}

	out := reflect.MakeSlice(sliceType, len(tokens), len(tokens))
	for i, tok := range tokens {
		var elemSrc any
		if !tok.isNull {
			elemSrc = tok.val
		}
		if err := convertAssignStrict(out.Index(i), elemSrc, elemOpts); err != nil {
			return fmt.Errorf("array index %d: %w", i, err)
		}
	}
	dstVal.Set(out)
	return nil
}

type pgArrayTok struct {
	val    string
	isNull bool
}

func parsePG1DArrayTokens(input string) ([]pgArrayTok, error) {
	s := strings.TrimSpace(input)
	if eq := strings.IndexByte(s, '='); eq > 0 && s[0] == '[' {
		s = s[eq+1:]
	}
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, fmt.Errorf("rawsql: malformed PostgreSQL 1D array literal %q", input)
	}
	inner := s[1 : len(s)-1]
	if inner == "" {
		return []pgArrayTok{}, nil
	}
	var out []pgArrayTok
	i := 0
	n := len(inner)
	for i < n {
		if inner[i] == '{' {
			return nil, errors.New("rawsql: multidimensional PostgreSQL arrays are not supported for 1D slice scan")
		}
		if inner[i] == '"' {
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				ch := inner[i]
				if ch == '\\' {
					if i+1 >= n {
						return nil, errors.New("rawsql: unterminated escape in PostgreSQL array literal")
					}
					i++
					sb.WriteByte(inner[i])
					i++
					continue
				}
				if ch == '"' {
					if i+1 < n && inner[i+1] == '"' {
						sb.WriteByte('"')
						i += 2
						continue
					}
					closed = true
					i++
					break
				}
				sb.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, errors.New("rawsql: unterminated quoted element in PostgreSQL array literal")
			}
			out = append(out, pgArrayTok{val: sb.String()})
			if i < n {
				if inner[i] != ',' {
					return nil, errors.New("rawsql: expected ',' after quoted PostgreSQL array element")
				}
				i++
				if i == n {
					return nil, errors.New("rawsql: trailing ',' in PostgreSQL array literal")
				}
			}
		} else {
			start := i
			for i < n && inner[i] != ',' {
				if inner[i] == '"' || inner[i] == '{' || inner[i] == '}' {
					return nil, errors.New("rawsql: unexpected delimiter in PostgreSQL array literal")
				}
				i++
			}
			elem := inner[start:i]
			if strings.EqualFold(elem, "NULL") {
				out = append(out, pgArrayTok{isNull: true})
			} else {
				out = append(out, pgArrayTok{val: elem})
			}
			if i < n && inner[i] == ',' {
				i++
				if i == n {
					return nil, errors.New("rawsql: trailing ',' in PostgreSQL array literal")
				}
			}
		}
	}
	return out, nil
}

func parseSQLBool(src any) (bool, error) {
	switch v := src.(type) {
	case bool:
		return v, nil
	case int64:
		if v == 0 {
			return false, nil
		}
		if v == 1 {
			return true, nil
		}
		return false, fmt.Errorf("%w: integer %d is not a boolean (0 or 1)", ErrOverflow, v)
	case uint64:
		if v == 0 {
			return false, nil
		}
		if v == 1 {
			return true, nil
		}
		return false, fmt.Errorf("%w: unsigned integer %d is not a boolean (0 or 1)", ErrOverflow, v)
	case []byte:
		if len(v) == 1 && (v[0] == 0 || v[0] == 1) {
			return v[0] == 1, nil
		}
		return parseBoolText(string(v))
	case string:
		return parseBoolText(v)
	default:
		return false, fmt.Errorf("rawsql: cannot scan %T into bool", src)
	}
}

func parseBoolText(s string) (bool, error) {
	switch s {
	case "1", "t", "T", "true", "TRUE", "True":
		return true, nil
	case "0", "f", "F", "false", "FALSE", "False":
		return false, nil
	default:
		return false, fmt.Errorf("rawsql: invalid boolean text %q", s)
	}
}

func parseSQLSignedInt(src any, bits int) (int64, error) {
	var v int64
	switch s := src.(type) {
	case int64:
		v = s
	case int:
		v = int64(s)
	case int32:
		v = int64(s)
	case int16:
		v = int64(s)
	case int8:
		v = int64(s)
	case uint64:
		if s > math.MaxInt64 {
			return 0, fmt.Errorf("%w: uint64 %d overflows int%d", ErrOverflow, s, bits)
		}
		v = int64(s)
	case []byte:
		parsed, err := strconv.ParseInt(string(s), 10, 64)
		if err != nil {
			if errors.Is(err, strconv.ErrRange) {
				return 0, fmt.Errorf("%w: %q overflows int%d", ErrOverflow, string(s), bits)
			}
			return 0, fmt.Errorf("rawsql: invalid integer %q: %w", string(s), err)
		}
		v = parsed
	case string:
		parsed, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			if errors.Is(err, strconv.ErrRange) {
				return 0, fmt.Errorf("%w: %q overflows int%d", ErrOverflow, s, bits)
			}
			return 0, fmt.Errorf("rawsql: invalid integer %q: %w", s, err)
		}
		v = parsed
	case float64:
		return 0, fmt.Errorf("%w: refusing implicit float64 (%v) to int%d conversion", ErrPrecisionLoss, s, bits)
	default:
		return 0, fmt.Errorf("rawsql: cannot scan %T into int%d", src, bits)
	}

	if bits < 64 {
		minVal := -(int64(1) << (bits - 1))
		maxVal := (int64(1) << (bits - 1)) - 1
		if v < minVal || v > maxVal {
			return 0, fmt.Errorf("%w: %d out of range for int%d [%d, %d]", ErrOverflow, v, bits, minVal, maxVal)
		}
	}
	return v, nil
}

func parseSQLUnsignedInt(src any, bits int) (uint64, error) {
	var v uint64
	switch s := src.(type) {
	case uint64:
		v = s
	case uint:
		v = uint64(s)
	case uint32:
		v = uint64(s)
	case uint16:
		v = uint64(s)
	case uint8:
		v = uint64(s)
	case int64:
		if s < 0 {
			return 0, fmt.Errorf("%w: negative integer %d cannot scan into uint%d", ErrOverflow, s, bits)
		}
		v = uint64(s)
	case []byte:
		parsed, err := strconv.ParseUint(string(s), 10, 64)
		if err != nil {
			if errors.Is(err, strconv.ErrRange) || (len(s) > 0 && s[0] == '-') {
				return 0, fmt.Errorf("%w: %q out of range for uint%d", ErrOverflow, string(s), bits)
			}
			return 0, fmt.Errorf("rawsql: invalid unsigned integer %q: %w", string(s), err)
		}
		v = parsed
	case string:
		parsed, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			if errors.Is(err, strconv.ErrRange) || (len(s) > 0 && s[0] == '-') {
				return 0, fmt.Errorf("%w: %q out of range for uint%d", ErrOverflow, s, bits)
			}
			return 0, fmt.Errorf("rawsql: invalid unsigned integer %q: %w", s, err)
		}
		v = parsed
	default:
		return 0, fmt.Errorf("rawsql: cannot scan %T into uint%d", src, bits)
	}

	if bits < 64 {
		maxVal := (uint64(1) << bits) - 1
		if v > maxVal {
			return 0, fmt.Errorf("%w: %d out of range for uint%d [0, %d]", ErrOverflow, v, bits, maxVal)
		}
	}
	return v, nil
}

func parseSQLFloat(src any, bits int, allowDecimalLoss bool) (float64, error) {
	switch s := src.(type) {
	case float64:
		if bits == 32 && !math.IsNaN(s) && !math.IsInf(s, 0) && math.Abs(s) > math.MaxFloat32 {
			return 0, fmt.Errorf("%w: %v exceeds float32 range", ErrOverflow, s)
		}
		return s, nil
	case float32:
		return float64(s), nil
	case int64:
		// Exact integer fit check for IEEE-754 mantissa (53 bits for float64, 24 bits for float32)
		maxExact := int64(1) << 53
		if bits == 32 {
			maxExact = int64(1) << 24
		}
		if s > maxExact || s < -maxExact {
			return 0, fmt.Errorf("%w: integer %d exceeds exact float%d significand", ErrPrecisionLoss, s, bits)
		}
		return float64(s), nil
	case []byte:
		if !allowDecimalLoss {
			return 0, fmt.Errorf("%w: scan into rawsql.Decimal instead of float%d (or set AllowFloatDecimalLoss)", ErrPrecisionLoss, bits)
		}
		f, err := strconv.ParseFloat(string(s), bits)
		if err != nil {
			return 0, err
		}
		return f, nil
	case string:
		if !allowDecimalLoss {
			return 0, fmt.Errorf("%w: scan into rawsql.Decimal instead of float%d (or set AllowFloatDecimalLoss)", ErrPrecisionLoss, bits)
		}
		f, err := strconv.ParseFloat(s, bits)
		if err != nil {
			return 0, err
		}
		return f, nil
	default:
		return 0, fmt.Errorf("rawsql: cannot scan %T into float%d", src, bits)
	}
}

var sqlTimeFormatsWithZone = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999-07",
	"2006-01-02 15:04:05Z07:00",
	"2006-01-02 15:04:05-07:00",
	"2006-01-02 15:04:05-07",
}

var sqlTimeFormatsNoZone = []string{
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

func parseSQLTime(src any, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	switch v := src.(type) {
	case time.Time:
		return v, nil
	case []byte:
		return parseSQLTimeString(string(v), loc)
	case string:
		return parseSQLTimeString(v, loc)
	default:
		return time.Time{}, fmt.Errorf("rawsql: cannot scan %T into time.Time", src)
	}
}

func parseSQLTimeString(s string, loc *time.Location) (time.Time, error) {
	if s == "0000-00-00" || s == "0000-00-00 00:00:00" || s == "0000-00-00 00:00:00.000000" {
		return time.Time{}, nil
	}
	for _, layout := range sqlTimeFormatsWithZone {
		if tm, err := time.Parse(layout, s); err == nil {
			return tm, nil
		}
	}
	for _, layout := range sqlTimeFormatsNoZone {
		if tm, err := time.ParseInLocation(layout, s, loc); err == nil {
			return tm, nil
		}
	}
	return time.Time{}, fmt.Errorf("rawsql: unrecognized SQL timestamp %q", s)
}
