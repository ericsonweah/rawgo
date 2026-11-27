package view

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

const (
	// MaxSafeJSInt is IEEE-754 MAX_SAFE_INTEGER (2^53 - 1 = 9007199254740991).
	MaxSafeJSInt int64 = 9007199254740991
	// MinSafeJSInt is IEEE-754 MIN_SAFE_INTEGER (-(2^53 - 1) = -9007199254740991).
	MinSafeJSInt int64 = -9007199254740991

	rawgoTypeKey    = "$rawgo_type"
	rawgoTypeInt64  = "int64"
	rawgoTypeUint64 = "uint64"
	rawgoTypeMoney  = "money"
)

// IsSafeJSInt reports whether n can be represented exactly as an IEEE-754 double in JavaScript.
func IsSafeJSInt(n int64) bool {
	return n >= MinSafeJSInt && n <= MaxSafeJSInt
}

// IsSafeJSUint reports whether n can be represented exactly as an IEEE-754 double in JavaScript.
func IsSafeJSUint(n uint64) bool {
	return n <= uint64(MaxSafeJSInt)
}

// PortableMoney represents an exact decimal monetary value without IEEE-754 binary float rounding.
type PortableMoney struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Scale       int    `json:"scale"`
	Decimal     string `json:"decimal"`
}

// NewPortableMoney constructs an exact PortableMoney value from minor units (e.g. cents), ISO currency code, and scale.
func NewPortableMoney(amountMinor int64, currency string, scale int) PortableMoney {
	if scale < 0 {
		scale = 0
	}
	m := PortableMoney{
		AmountMinor: amountMinor,
		Currency:    strings.ToUpper(strings.TrimSpace(currency)),
		Scale:       scale,
	}
	m.Decimal = formatMinorUnitsDecimal(amountMinor, scale)
	return m
}

// ParsePortableMoney parses an exact decimal string (such as "1250.99" or "-0.05") into a PortableMoney value
// without binary floating-point intermediate conversion.
func ParsePortableMoney(decimalStr, currency string, scale int) (PortableMoney, error) {
	if scale < 0 || scale > 18 {
		return PortableMoney{}, fmt.Errorf("view: invalid money scale %d", scale)
	}
	s := strings.TrimSpace(decimalStr)
	if s == "" {
		return PortableMoney{}, errors.New("view: empty money decimal string")
	}
	neg := false
	if s[0] == '-' {
		neg = true
		s = s[1:]
	} else if s[0] == '+' {
		s = s[1:]
	}
	if s == "" {
		return PortableMoney{}, errors.New("view: invalid money decimal string")
	}
	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return PortableMoney{}, fmt.Errorf("view: invalid money decimal %q", decimalStr)
	}
	wholeStr := parts[0]
	fracStr := ""
	if len(parts) == 2 {
		fracStr = parts[1]
	}
	if wholeStr == "" && fracStr == "" {
		return PortableMoney{}, fmt.Errorf("view: invalid money decimal %q", decimalStr)
	}
	if wholeStr == "" {
		wholeStr = "0"
	}
	for i := 0; i < len(wholeStr); i++ {
		if wholeStr[i] < '0' || wholeStr[i] > '9' {
			return PortableMoney{}, fmt.Errorf("view: non-digit in money decimal %q", decimalStr)
		}
	}
	for i := 0; i < len(fracStr); i++ {
		if fracStr[i] < '0' || fracStr[i] > '9' {
			return PortableMoney{}, fmt.Errorf("view: non-digit in money decimal %q", decimalStr)
		}
	}
	if len(fracStr) > scale {
		// Allow trailing zeros beyond scale, reject non-zero truncation
		extra := fracStr[scale:]
		for i := 0; i < len(extra); i++ {
			if extra[i] != '0' {
				return PortableMoney{}, fmt.Errorf("view: fractional digits in %q exceed scale %d", decimalStr, scale)
			}
		}
		fracStr = fracStr[:scale]
	}
	for len(fracStr) < scale {
		fracStr += "0"
	}
	combined := wholeStr + fracStr
	u, err := strconv.ParseUint(combined, 10, 64)
	if err != nil {
		return PortableMoney{}, fmt.Errorf("view: money overflow in %q: %w", decimalStr, err)
	}
	var minor int64
	if neg {
		if u == uint64(math.MaxInt64)+1 {
			minor = math.MinInt64
		} else if u > uint64(math.MaxInt64) {
			return PortableMoney{}, fmt.Errorf("view: money underflow in %q", decimalStr)
		} else {
			minor = -int64(u)
		}
	} else {
		if u > uint64(math.MaxInt64) {
			return PortableMoney{}, fmt.Errorf("view: money overflow in %q", decimalStr)
		}
		minor = int64(u)
	}
	return NewPortableMoney(minor, currency, scale), nil
}

func formatMinorUnitsDecimal(amountMinor int64, scale int) string {
	if scale < 0 {
		scale = 0
	}
	neg := amountMinor < 0
	var mag uint64
	if neg {
		mag = uint64(-(amountMinor + 1)) + 1
	} else {
		mag = uint64(amountMinor)
	}
	digits := strconv.FormatUint(mag, 10)
	if scale == 0 {
		if neg && mag != 0 {
			return "-" + digits
		}
		return digits
	}
	if len(digits) <= scale {
		digits = strings.Repeat("0", scale-len(digits)+1) + digits
	}
	split := len(digits) - scale
	out := digits[:split] + "." + digits[split:]
	if neg && mag != 0 {
		return "-" + out
	}
	return out
}

// NormalizedDecimal returns the canonical exact decimal string without floating-point rounding.
func (m PortableMoney) NormalizedDecimal() string {
	scale := m.Scale
	if scale < 0 {
		scale = 0
	}
	if m.AmountMinor == 0 && strings.TrimSpace(m.Decimal) != "" {
		if parsed, err := ParsePortableMoney(m.Decimal, m.Currency, scale); err == nil {
			return parsed.Decimal
		}
		return strings.TrimSpace(m.Decimal)
	}
	return formatMinorUnitsDecimal(m.AmountMinor, scale)
}

// NormalizedAmountMinor returns AmountMinor, deriving it from Decimal if AmountMinor was left zero.
func (m PortableMoney) NormalizedAmountMinor() int64 {
	if m.AmountMinor != 0 || strings.TrimSpace(m.Decimal) == "" {
		return m.AmountMinor
	}
	if parsed, err := ParsePortableMoney(m.Decimal, m.Currency, m.Scale); err == nil {
		return parsed.AmountMinor
	}
	return 0
}

// Format renders PortableMoney for human/template display without binary float rounding
// (e.g. "USD 1250.99", or "1250.99" when Currency is empty).
func (m PortableMoney) Format() string {
	dec := m.NormalizedDecimal()
	cur := strings.TrimSpace(m.Currency)
	if cur == "" {
		return dec
	}
	return cur + " " + dec
}

// String implements fmt.Stringer for clean template rendering.
func (m PortableMoney) String() string {
	return m.Format()
}

type portableMoneyWire struct {
	RawGoType   string `json:"$rawgo_type"`
	AmountMinor string `json:"amount_minor"`
	Currency    string `json:"currency"`
	Scale       int    `json:"scale"`
	Decimal     string `json:"decimal"`
}

// MarshalJSON encodes PortableMoney using the canonical lossless "$rawgo_type":"money" wire envelope.
func (m PortableMoney) MarshalJSON() ([]byte, error) {
	minor := m.NormalizedAmountMinor()
	scale := m.Scale
	if scale < 0 {
		scale = 0
	}
	dec := m.NormalizedDecimal()
	return json.Marshal(portableMoneyWire{
		RawGoType:   rawgoTypeMoney,
		AmountMinor: strconv.FormatInt(minor, 10),
		Currency:    strings.TrimSpace(m.Currency),
		Scale:       scale,
		Decimal:     dec,
	})
}

// UnmarshalJSON decodes a PortableMoney from either the "$rawgo_type":"money" wire envelope or numeric fields.
func (m *PortableMoney) UnmarshalJSON(data []byte) error {
	var raw map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	parsed, ok, err := decodePortableMoneyMap(raw)
	if err != nil {
		return err
	}
	if !ok {
		// Accept plain struct-like JSON without $rawgo_type as well
		raw[rawgoTypeKey] = rawgoTypeMoney
		parsed, _, err = decodePortableMoneyMap(raw)
		if err != nil {
			return err
		}
	}
	*m = parsed
	return nil
}

func decodePortableMoneyMap(raw map[string]any) (PortableMoney, bool, error) {
	if raw == nil {
		return PortableMoney{}, false, nil
	}
	t, _ := raw[rawgoTypeKey].(string)
	if t != rawgoTypeMoney {
		return PortableMoney{}, false, nil
	}
	scale := 0
	switch sv := raw["scale"].(type) {
	case int:
		scale = sv
	case int64:
		scale = int(sv)
	case float64:
		scale = int(sv)
	case json.Number:
		iv, err := sv.Int64()
		if err != nil {
			return PortableMoney{}, true, fmt.Errorf("view: invalid money scale %q: %w", sv.String(), err)
		}
		scale = int(iv)
	case string:
		if strings.TrimSpace(sv) != "" {
			iv, err := strconv.Atoi(strings.TrimSpace(sv))
			if err != nil {
				return PortableMoney{}, true, fmt.Errorf("view: invalid money scale %q: %w", sv, err)
			}
			scale = iv
		}
	}
	currency, _ := raw["currency"].(string)
	decStr, _ := raw["decimal"].(string)

	var minor int64
	hasMinor := false
	if mv, exists := raw["amount_minor"]; exists && mv != nil {
		switch v := mv.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				parsedMinor, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
				if err != nil {
					return PortableMoney{}, true, fmt.Errorf("view: invalid money amount_minor %q: %w", v, err)
				}
				minor = parsedMinor
				hasMinor = true
			}
		case json.Number:
			parsedMinor, err := v.Int64()
			if err != nil {
				return PortableMoney{}, true, fmt.Errorf("view: invalid money amount_minor %q: %w", v.String(), err)
			}
			minor = parsedMinor
			hasMinor = true
		case int64:
			minor = v
			hasMinor = true
		case int:
			minor = int64(v)
			hasMinor = true
		case float64:
			minor = int64(v)
			hasMinor = true
		}
	}
	if !hasMinor && strings.TrimSpace(decStr) != "" {
		pm, err := ParsePortableMoney(decStr, currency, scale)
		if err != nil {
			return PortableMoney{}, true, err
		}
		return pm, true, nil
	}
	pm := PortableMoney{
		AmountMinor: minor,
		Currency:    strings.TrimSpace(currency),
		Scale:       scale,
		Decimal:     strings.TrimSpace(decStr),
	}
	if pm.Decimal == "" {
		pm.Decimal = pm.NormalizedDecimal()
	}
	return pm, true, nil
}

// PreparePortableHydrationValue transforms Go values into browser-portable representations:
//   - Safe integers (|n| <= 9007199254740991) remain native integer numbers.
//   - Unsafe 64-bit signed/unsigned integers (|n| > 9007199254740991) become {"$rawgo_type":"int64"|"uint64","value":"..."}.
//   - PortableMoney values become {"$rawgo_type":"money","amount_minor":"...","currency":"...","scale":...,"decimal":"..."}.
func PreparePortableHydrationValue(v any) any {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case string, bool, float32, float64, int8, int16, int32, uint8, uint16, uint32:
		return val
	case int:
		n := int64(val)
		if !IsSafeJSInt(n) {
			return map[string]any{
				rawgoTypeKey: rawgoTypeInt64,
				"value":      strconv.FormatInt(n, 10),
			}
		}
		return val
	case int64:
		if !IsSafeJSInt(val) {
			return map[string]any{
				rawgoTypeKey: rawgoTypeInt64,
				"value":      strconv.FormatInt(val, 10),
			}
		}
		return val
	case uint:
		u := uint64(val)
		if !IsSafeJSUint(u) {
			return map[string]any{
				rawgoTypeKey: rawgoTypeUint64,
				"value":      strconv.FormatUint(u, 10),
			}
		}
		return val
	case uint64:
		if !IsSafeJSUint(val) {
			return map[string]any{
				rawgoTypeKey: rawgoTypeUint64,
				"value":      strconv.FormatUint(val, 10),
			}
		}
		return val
	case json.Number:
		s := strings.TrimSpace(val.String())
		if !strings.ContainsAny(s, ".eE") {
			if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
				if !IsSafeJSInt(iv) {
					return map[string]any{
						rawgoTypeKey: rawgoTypeInt64,
						"value":      s,
					}
				}
				return iv
			}
			if uv, err := strconv.ParseUint(s, 10, 64); err == nil {
				if !IsSafeJSUint(uv) {
					return map[string]any{
						rawgoTypeKey: rawgoTypeUint64,
						"value":      s,
					}
				}
				return uv
			}
		}
		if fv, err := strconv.ParseFloat(s, 64); err == nil {
			return fv
		}
		return s
	case PortableMoney:
		minor := val.NormalizedAmountMinor()
		scale := val.Scale
		if scale < 0 {
			scale = 0
		}
		return map[string]any{
			rawgoTypeKey:   rawgoTypeMoney,
			"amount_minor": strconv.FormatInt(minor, 10),
			"currency":     strings.TrimSpace(val.Currency),
			"scale":        scale,
			"decimal":      val.NormalizedDecimal(),
		}
	case *PortableMoney:
		if val == nil {
			return nil
		}
		return PreparePortableHydrationValue(*val)
	}

	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	if pm, ok := rv.Interface().(PortableMoney); ok {
		return PreparePortableHydrationValue(pm)
	}

	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = PreparePortableHydrationValue(rv.Index(i).Interface())
		}
		return out
	case reflect.Map:
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			k := fmt.Sprint(iter.Key().Interface())
			if k == "__proto__" || k == "constructor" || k == "prototype" {
				continue
			}
			out[k] = iter.Value().Interface()
		}
		// Preserve already-encoded $rawgo_type envelopes without corrupting their fields
		if rawType, ok := out[rawgoTypeKey].(string); ok {
			switch rawType {
			case rawgoTypeInt64, rawgoTypeUint64:
				return map[string]any{
					rawgoTypeKey: rawType,
					"value":      fmt.Sprint(out["value"]),
				}
			case rawgoTypeMoney:
				if pm, isPM, err := decodePortableMoneyMap(out); err == nil && isPM {
					return PreparePortableHydrationValue(pm)
				}
			}
		}
		for k, elem := range out {
			out[k] = PreparePortableHydrationValue(elem)
		}
		return out
	case reflect.Struct:
		mp := toExportedMap(rv.Interface())
		out := make(map[string]any, len(mp))
		for k, elem := range mp {
			if k == "__proto__" || k == "constructor" || k == "prototype" {
				continue
			}
			out[k] = PreparePortableHydrationValue(elem)
		}
		return out
	default:
		return rv.Interface()
	}
}

// EncodePortableState serializes an arbitrary state payload into deterministic, lossless JSON bytes
// preserving unsafe 64-bit integers and PortableMoney values via "$rawgo_type" envelopes.
func EncodePortableState(v any) ([]byte, error) {
	prepared := PreparePortableHydrationValue(v)
	canonical, err := marshalCanonicalPortableJSON(prepared)
	if err != nil {
		return nil, err
	}
	return canonical, nil
}

func marshalCanonicalPortableJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeCanonicalJSON(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonicalJSON(buf *bytes.Buffer, v any) error {
	if v == nil {
		buf.WriteString("null")
		return nil
	}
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
			kb, err := jsonStringNoEscapeHTML(k)
			if err != nil {
				return err
			}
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
	default:
		var elemBuf bytes.Buffer
		enc := json.NewEncoder(&elemBuf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(val); err != nil {
			return err
		}
		trimmed := bytes.TrimSuffix(elemBuf.Bytes(), []byte("\n"))
		buf.Write(trimmed)
		return nil
	}
}

func jsonStringNoEscapeHTML(s string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// DecodePortableState decodes JSON state bytes produced by EncodePortableState (or browser clients),
// restoring "$rawgo_type":"int64" -> int64, "$rawgo_type":"uint64" -> uint64, and
// "$rawgo_type":"money" -> PortableMoney without IEEE-754 float precision loss.
func DecodePortableState(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	if raw == nil {
		return map[string]any{}, nil
	}
	revived, err := revivePortableValue(raw)
	if err != nil {
		return nil, err
	}
	mp, ok := revived.(map[string]any)
	if !ok {
		return nil, errors.New("view: portable state root must be a JSON object")
	}
	return mp, nil
}

func revivePortableValue(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch val := v.(type) {
	case json.Number:
		s := val.String()
		if !strings.ContainsAny(s, ".eE") {
			if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
				return iv, nil
			}
			if uv, err := strconv.ParseUint(s, 10, 64); err == nil {
				return uv, nil
			}
		}
		fv, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, err
		}
		return fv, nil
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			rev, err := revivePortableValue(elem)
			if err != nil {
				return nil, err
			}
			out[i] = rev
		}
		return out, nil
	case map[string]any:
		if rawType, ok := val[rawgoTypeKey].(string); ok {
			switch rawType {
			case rawgoTypeInt64:
				valStr := strings.TrimSpace(fmt.Sprint(val["value"]))
				iv, err := strconv.ParseInt(valStr, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("view: invalid $rawgo_type int64 value %q: %w", valStr, err)
				}
				return iv, nil
			case rawgoTypeUint64:
				valStr := strings.TrimSpace(fmt.Sprint(val["value"]))
				uv, err := strconv.ParseUint(valStr, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("view: invalid $rawgo_type uint64 value %q: %w", valStr, err)
				}
				return uv, nil
			case rawgoTypeMoney:
				pm, _, err := decodePortableMoneyMap(val)
				if err != nil {
					return nil, err
				}
				return pm, nil
			}
		}
		out := make(map[string]any, len(val))
		for k, elem := range val {
			if k == "__proto__" || k == "constructor" || k == "prototype" {
				continue
			}
			rev, err := revivePortableValue(elem)
			if err != nil {
				return nil, err
			}
			out[k] = rev
		}
		return out, nil
	default:
		return val, nil
	}
}

// FormatPortableValue formats 64-bit integers, json.Number, PortableMoney, and $rawgo_type wire maps
// cleanly without IEEE-754 float rounding.
func FormatPortableValue(val any) (string, bool) {
	if val == nil {
		return "", true
	}
	switch v := val.(type) {
	case int:
		return strconv.Itoa(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case uint:
		return strconv.FormatUint(uint64(v), 10), true
	case uint64:
		return strconv.FormatUint(v, 10), true
	case json.Number:
		return v.String(), true
	case PortableMoney:
		return v.Format(), true
	case *PortableMoney:
		if v == nil {
			return "", true
		}
		return v.Format(), true
	case map[string]any:
		if rawType, ok := v[rawgoTypeKey].(string); ok {
			switch rawType {
			case rawgoTypeInt64, rawgoTypeUint64:
				if rawVal, exists := v["value"]; exists && rawVal != nil {
					return strings.TrimSpace(fmt.Sprint(rawVal)), true
				}
			case rawgoTypeMoney:
				if pm, isPM, err := decodePortableMoneyMap(v); err == nil && isPM {
					return pm.Format(), true
				}
			}
		}
	}
	return "", false
}
