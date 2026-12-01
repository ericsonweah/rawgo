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
	"sync"
	"unicode/utf8"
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
	var rawDigits [24]byte
	digits := strconv.AppendUint(rawDigits[:0], mag, 10)
	if scale == 0 {
		if neg && mag != 0 {
			var out [25]byte
			out[0] = '-'
			copy(out[1:], digits)
			return string(out[:1+len(digits)])
		}
		return string(digits)
	}
	if scale <= 18 {
		var out [48]byte
		pos := 0
		if neg && mag != 0 {
			out[pos] = '-'
			pos++
		}
		if len(digits) <= scale {
			out[pos] = '0'
			pos++
			out[pos] = '.'
			pos++
			zeros := scale - len(digits)
			for i := 0; i < zeros; i++ {
				out[pos] = '0'
				pos++
			}
			copy(out[pos:], digits)
			pos += len(digits)
		} else {
			split := len(digits) - scale
			copy(out[pos:], digits[:split])
			pos += split
			out[pos] = '.'
			pos++
			copy(out[pos:], digits[split:])
			pos += scale
		}
		return string(out[:pos])
	}
	sDigits := string(digits)
	if len(sDigits) <= scale {
		sDigits = strings.Repeat("0", scale-len(sDigits)+1) + sDigits
	}
	split := len(sDigits) - scale
	res := sDigits[:split] + "." + sDigits[split:]
	if neg && mag != 0 {
		return "-" + res
	}
	return res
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

var portableJSONBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 512)
		return &b
	},
}

const portableHexDigits = "0123456789abcdef"

func appendPortableJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b >= 0x20 && b != '\\' && b != '"' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			switch b {
			case '\\', '"':
				dst = append(dst, '\\', b)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', portableHexDigits[b>>4], portableHexDigits[b&0x0f])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\ufffd`...)
			i += size
			start = i
			continue
		}
		if r == '\u2028' || r == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, '\\', 'u', '2', '0', '2', portableHexDigits[r&0x0f])
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	return append(dst, '"')
}

func appendPortableFloat(dst []byte, f float64, bits int) ([]byte, error) {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return dst, fmt.Errorf("view: unsupported float value %v in portable state", f)
	}
	abs := math.Abs(f)
	fmtByte := byte('f')
	if bits == 64 && (abs != 0 && (abs < 1e-6 || abs >= 1e21)) || bits == 32 && (float32(abs) != 0 && (float32(abs) < 1e-6 || float32(abs) >= 1e21)) {
		fmtByte = 'e'
	}
	dst = strconv.AppendFloat(dst, f, fmtByte, -1, bits)
	if fmtByte == 'e' {
		n := len(dst)
		if n >= 4 && dst[n-4] == 'e' && dst[n-3] == '-' && dst[n-2] == '0' {
			dst[n-2] = dst[n-1]
			dst = dst[:n-1]
		}
	}
	return dst, nil
}

func appendPortableInt64(dst []byte, n int64) []byte {
	if IsSafeJSInt(n) {
		return strconv.AppendInt(dst, n, 10)
	}
	dst = append(dst, `{"$rawgo_type":"int64","value":"`...)
	dst = strconv.AppendInt(dst, n, 10)
	return append(dst, `"}`...)
}

func appendPortableUint64(dst []byte, u uint64) []byte {
	if IsSafeJSUint(u) {
		return strconv.AppendUint(dst, u, 10)
	}
	dst = append(dst, `{"$rawgo_type":"uint64","value":"`...)
	dst = strconv.AppendUint(dst, u, 10)
	return append(dst, `"}`...)
}

func appendPortableMoneyJSON(dst []byte, m PortableMoney) []byte {
	minor := m.NormalizedAmountMinor()
	scale := m.Scale
	if scale < 0 {
		scale = 0
	}
	var dec string
	if m.AmountMinor != 0 && m.Scale >= 0 && m.Decimal != "" && m.Decimal[0] > ' ' && m.Decimal[len(m.Decimal)-1] > ' ' {
		dec = m.NormalizedDecimal()
	} else {
		dec = m.NormalizedDecimal()
	}
	cur := strings.TrimSpace(m.Currency)
	dst = append(dst, `{"$rawgo_type":"money","amount_minor":"`...)
	dst = strconv.AppendInt(dst, minor, 10)
	dst = append(dst, `","currency":`...)
	dst = appendPortableJSONString(dst, cur)
	dst = append(dst, `,"decimal":`...)
	dst = appendPortableJSONString(dst, dec)
	dst = append(dst, `,"scale":`...)
	dst = strconv.AppendInt(dst, int64(scale), 10)
	return append(dst, '}')
}

func isForbiddenPortableKey(k string) bool {
	return k == "__proto__" || k == "constructor" || k == "prototype"
}

func appendCanonicalPortableValue(dst []byte, v any) ([]byte, error) {
	if v == nil {
		return append(dst, "null"...), nil
	}
	switch val := v.(type) {
	case string:
		return appendPortableJSONString(dst, val), nil
	case bool:
		if val {
			return append(dst, "true"...), nil
		}
		return append(dst, "false"...), nil
	case int:
		return appendPortableInt64(dst, int64(val)), nil
	case int64:
		return appendPortableInt64(dst, val), nil
	case int32:
		return strconv.AppendInt(dst, int64(val), 10), nil
	case int16:
		return strconv.AppendInt(dst, int64(val), 10), nil
	case int8:
		return strconv.AppendInt(dst, int64(val), 10), nil
	case uint:
		return appendPortableUint64(dst, uint64(val)), nil
	case uint64:
		return appendPortableUint64(dst, val), nil
	case uint32:
		return strconv.AppendUint(dst, uint64(val), 10), nil
	case uint16:
		return strconv.AppendUint(dst, uint64(val), 10), nil
	case uint8:
		return strconv.AppendUint(dst, uint64(val), 10), nil
	case float64:
		return appendPortableFloat(dst, val, 64)
	case float32:
		return appendPortableFloat(dst, float64(val), 32)
	case json.Number:
		s := strings.TrimSpace(val.String())
		if !strings.ContainsAny(s, ".eE") {
			if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
				if !IsSafeJSInt(iv) {
					dst = append(dst, `{"$rawgo_type":"int64","value":`...)
					dst = appendPortableJSONString(dst, s)
					return append(dst, '}'), nil
				}
				return strconv.AppendInt(dst, iv, 10), nil
			}
			if uv, err := strconv.ParseUint(s, 10, 64); err == nil {
				if !IsSafeJSUint(uv) {
					dst = append(dst, `{"$rawgo_type":"uint64","value":`...)
					dst = appendPortableJSONString(dst, s)
					return append(dst, '}'), nil
				}
				return strconv.AppendUint(dst, uv, 10), nil
			}
		}
		if fv, err := strconv.ParseFloat(s, 64); err == nil {
			return appendPortableFloat(dst, fv, 64)
		}
		return appendPortableJSONString(dst, s), nil
	case PortableMoney:
		return appendPortableMoneyJSON(dst, val), nil
	case *PortableMoney:
		if val == nil {
			return append(dst, "null"...), nil
		}
		return appendPortableMoneyJSON(dst, *val), nil
	case map[string]any:
		if rawType, ok := val[rawgoTypeKey].(string); ok {
			switch rawType {
			case rawgoTypeInt64, rawgoTypeUint64:
				dst = append(dst, `{"$rawgo_type":`...)
				dst = appendPortableJSONString(dst, rawType)
				dst = append(dst, `,"value":`...)
				dst = appendPortableJSONString(dst, fmt.Sprint(val["value"]))
				return append(dst, '}'), nil
			case rawgoTypeMoney:
				if pm, isPM, err := decodePortableMoneyMap(val); err == nil && isPM {
					return appendPortableMoneyJSON(dst, pm), nil
				}
			}
		}
		var stackKeys [16]string
		var keys []string
		if len(val) <= len(stackKeys) {
			keys = stackKeys[:0]
		} else {
			keys = make([]string, 0, len(val))
		}
		for k := range val {
			if !isForbiddenPortableKey(k) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		dst = append(dst, '{')
		for i, k := range keys {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendPortableJSONString(dst, k)
			dst = append(dst, ':')
			var err error
			dst, err = appendCanonicalPortableValue(dst, val[k])
			if err != nil {
				return dst, err
			}
		}
		return append(dst, '}'), nil
	case map[string]string:
		var stackKeys [16]string
		var keys []string
		if len(val) <= len(stackKeys) {
			keys = stackKeys[:0]
		} else {
			keys = make([]string, 0, len(val))
		}
		for k := range val {
			if !isForbiddenPortableKey(k) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		dst = append(dst, '{')
		for i, k := range keys {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendPortableJSONString(dst, k)
			dst = append(dst, ':')
			dst = appendPortableJSONString(dst, val[k])
		}
		return append(dst, '}'), nil
	case []any:
		dst = append(dst, '[')
		for i, elem := range val {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = appendCanonicalPortableValue(dst, elem)
			if err != nil {
				return dst, err
			}
		}
		return append(dst, ']'), nil
	case []map[string]any:
		dst = append(dst, '[')
		for i, elem := range val {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = appendCanonicalPortableValue(dst, elem)
			if err != nil {
				return dst, err
			}
		}
		return append(dst, ']'), nil
	case []string:
		dst = append(dst, '[')
		for i, elem := range val {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendPortableJSONString(dst, elem)
		}
		return append(dst, ']'), nil
	}

	prepared := PreparePortableHydrationValue(v)
	switch pv := prepared.(type) {
	case nil, string, bool, int, int64, uint, uint64, float64, float32, map[string]any, []any:
		return appendCanonicalPortableValue(dst, pv)
	default:
		var elemBuf bytes.Buffer
		enc := json.NewEncoder(&elemBuf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(pv); err != nil {
			return dst, err
		}
		trimmed := bytes.TrimSuffix(elemBuf.Bytes(), []byte("\n"))
		return append(dst, trimmed...), nil
	}
}

// EncodePortableState serializes an arbitrary state payload into deterministic, lossless JSON bytes
// preserving unsafe 64-bit integers and PortableMoney values via "$rawgo_type" envelopes.
func EncodePortableState(v any) ([]byte, error) {
	bp := portableJSONBufPool.Get().(*[]byte)
	buf := (*bp)[:0]
	var err error
	buf, err = appendCanonicalPortableValue(buf, v)
	if err != nil {
		if cap(buf) <= 64*1024 {
			*bp = buf[:0]
			portableJSONBufPool.Put(bp)
		}
		return nil, err
	}
	out := make([]byte, len(buf))
	copy(out, buf)
	if cap(buf) <= 64*1024 {
		*bp = buf[:0]
		portableJSONBufPool.Put(bp)
	}
	return out, nil
}

func marshalCanonicalPortableJSON(v any) ([]byte, error) {
	return EncodePortableState(v)
}

// DecodePortableState decodes JSON state bytes produced by EncodePortableState (or browser clients),
// restoring "$rawgo_type":"int64" -> int64, "$rawgo_type":"uint64" -> uint64, and
// "$rawgo_type":"money" -> PortableMoney without IEEE-754 float precision loss.
func DecodePortableState(data []byte) (map[string]any, error) {
	var rd bytes.Reader
	rd.Reset(data)
	dec := json.NewDecoder(&rd)
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	if raw == nil {
		return map[string]any{}, nil
	}
	revived, err := revivePortableValueInPlace(raw)
	if err != nil {
		return nil, err
	}
	mp, ok := revived.(map[string]any)
	if !ok {
		return nil, errors.New("view: portable state root must be a JSON object")
	}
	return mp, nil
}

func revivePortableValueInPlace(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch val := v.(type) {
	case json.Number:
		s := val.String()
		if strings.IndexByte(s, '.') == -1 && strings.IndexByte(s, 'e') == -1 && strings.IndexByte(s, 'E') == -1 {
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
		for i, elem := range val {
			rev, err := revivePortableValueInPlace(elem)
			if err != nil {
				return nil, err
			}
			val[i] = rev
		}
		return val, nil
	case map[string]any:
		if rawType, ok := val[rawgoTypeKey].(string); ok {
			switch rawType {
			case rawgoTypeInt64:
				var valStr string
				if sv, isS := val["value"].(string); isS {
					valStr = strings.TrimSpace(sv)
				} else {
					valStr = strings.TrimSpace(fmt.Sprint(val["value"]))
				}
				iv, err := strconv.ParseInt(valStr, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("view: invalid $rawgo_type int64 value %q: %w", valStr, err)
				}
				return iv, nil
			case rawgoTypeUint64:
				var valStr string
				if sv, isS := val["value"].(string); isS {
					valStr = strings.TrimSpace(sv)
				} else {
					valStr = strings.TrimSpace(fmt.Sprint(val["value"]))
				}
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
		for k, elem := range val {
			if isForbiddenPortableKey(k) {
				delete(val, k)
				continue
			}
			rev, err := revivePortableValueInPlace(elem)
			if err != nil {
				return nil, err
			}
			val[k] = rev
		}
		return val, nil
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
