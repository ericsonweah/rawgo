package support

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxFlattenDepth bounds recursive map traversal and dot-path nesting to prevent stack/memory exhaustion.
const MaxFlattenDepth = 32

// ErrMaxDepthExceeded is returned when nested map operations exceed MaxFlattenDepth.
var ErrMaxDepthExceeded = errors.New("support: maximum map nesting depth exceeded")

// ErrConversionFailed is returned when safe type coercion fails or overflows.
var ErrConversionFailed = errors.New("support: value conversion failed")

// SplitWords splits a string into words across camelCase, PascalCase, acronyms (e.g. "HTTPServerID" -> ["HTTP", "Server", "ID"]),
// underscores, hyphens, dots, and whitespace without using regular expressions.
func SplitWords(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	runes := []rune(s)
	var words []string
	var cur []rune

	flush := func() {
		if len(cur) > 0 {
			words = append(words, string(cur))
			cur = cur[:0]
		}
	}

	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if len(cur) == 0 {
			cur = append(cur, r)
			continue
		}
		prev := cur[len(cur)-1]
		if unicode.IsUpper(r) {
			if unicode.IsLower(prev) || unicode.IsDigit(prev) {
				flush()
			} else if unicode.IsUpper(prev) && i+1 < len(runes) && unicode.IsLower(runes[i+1]) {
				flush()
			}
		} else if unicode.IsDigit(r) && unicode.IsLetter(prev) && !unicode.IsUpper(prev) {
			// keep digits attached to lowercase words (e.g. "v2") unless separated
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

// SnakeCase converts s into lowercase snake_case (e.g. "HTTPServerID" -> "http_server_id").
func SnakeCase(s string) string {
	words := SplitWords(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i, w := range words {
		if i > 0 {
			b.WriteByte('_')
		}
		b.WriteString(strings.ToLower(w))
	}
	return b.String()
}

// ScreamingSnakeCase converts s into UPPER_SNAKE_CASE (e.g. "HTTPServerID" -> "HTTP_SERVER_ID").
func ScreamingSnakeCase(s string) string {
	words := SplitWords(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i, w := range words {
		if i > 0 {
			b.WriteByte('_')
		}
		b.WriteString(strings.ToUpper(w))
	}
	return b.String()
}

// KebabCase converts s into lowercase kebab-case (e.g. "HTTPServerID" -> "http-server-id").
func KebabCase(s string) string {
	words := SplitWords(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i, w := range words {
		if i > 0 {
			b.WriteByte('-')
		}
		b.WriteString(strings.ToLower(w))
	}
	return b.String()
}

// CamelCase converts s into lowerCamelCase (e.g. "http_server_id" -> "httpServerId").
func CamelCase(s string) string {
	words := SplitWords(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for i, w := range words {
		if i == 0 {
			b.WriteString(strings.ToLower(w))
		} else {
			b.WriteString(capitalizeWord(w))
		}
	}
	return b.String()
}

// PascalCase converts s into UpperCamelCase / PascalCase (e.g. "http_server_id" -> "HttpServerId").
func PascalCase(s string) string {
	words := SplitWords(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, w := range words {
		b.WriteString(capitalizeWord(w))
	}
	return b.String()
}

func capitalizeWord(w string) string {
	if w == "" {
		return ""
	}
	r, size := utf8.DecodeRuneInString(w)
	return string(unicode.ToUpper(r)) + strings.ToLower(w[size:])
}

// Slugify converts an arbitrary Unicode string into a clean lowercase ASCII URL slug,
// transliterating common accented Latin characters (e.g. "Élodie Sørensen & Co!" -> "elodie-sorensen-co").
func Slugify(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevHyphen := false

	for _, r := range s {
		mapped := transliterateLatinRune(r)
		for _, mr := range mapped {
			lower := unicode.ToLower(mr)
			if (lower >= 'a' && lower <= 'z') || (lower >= '0' && lower <= '9') {
				b.WriteRune(lower)
				prevHyphen = false
			} else if b.Len() > 0 && !prevHyphen {
				b.WriteByte('-')
				prevHyphen = true
			}
		}
	}
	out := b.String()
	return strings.TrimSuffix(out, "-")
}

func transliterateLatinRune(r rune) string {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å', 'À', 'Á', 'Â', 'Ã', 'Ä', 'Å':
		return "a"
	case 'æ', 'Æ':
		return "ae"
	case 'ç', 'ć', 'č', 'Ç', 'Ć', 'Č':
		return "c"
	case 'è', 'é', 'ê', 'ë', 'È', 'É', 'Ê', 'Ë':
		return "e"
	case 'ì', 'í', 'î', 'ï', 'Ì', 'Í', 'Î', 'Ï':
		return "i"
	case 'ñ', 'ń', 'Ñ', 'Ń':
		return "n"
	case 'ò', 'ó', 'ô', 'õ', 'ö', 'ø', 'Ò', 'Ó', 'Ô', 'Õ', 'Ö', 'Ø':
		return "o"
	case 'œ', 'Œ':
		return "oe"
	case 'ß':
		return "ss"
	case 'ù', 'ú', 'û', 'ü', 'Ù', 'Ú', 'Û', 'Ü':
		return "u"
	case 'ý', 'ÿ', 'Ý', 'Ÿ':
		return "y"
	case 'ž', 'ź', 'ż', 'Ž', 'Ź', 'Ż':
		return "z"
	case 'ł', 'Ł':
		return "l"
	default:
		return string(r)
	}
}

// TruncateRunes truncates s to at most maxRunes UTF-8 code points without splitting multi-byte runes,
// appending suffix (such as "...") when truncation occurs.
func TruncateRunes(s string, maxRunes int, suffix string) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	suffixRunes := []rune(suffix)
	if len(suffixRunes) >= maxRunes {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-len(suffixRunes)]) + suffix
}

// MaskSensitive masks a secret or PII string, preserving at most keepPrefix leading runes
// and keepSuffix trailing runes. If the string is shorter than or equal to keepPrefix+keepSuffix+2,
// the entire value is masked as "****" to prevent leaking short secrets.
func MaskSensitive(s string, keepPrefix, keepSuffix int) string {
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if keepPrefix < 0 {
		keepPrefix = 0
	}
	if keepSuffix < 0 {
		keepSuffix = 0
	}
	if len(runes) <= keepPrefix+keepSuffix+2 {
		return "****"
	}
	return string(runes[:keepPrefix]) + "****" + string(runes[len(runes)-keepSuffix:])
}

// HumanBytes formats a byte count into a human-readable IEC string (e.g. "1.50 MiB").
func HumanBytes(b int64) string {
	if b < 0 {
		return "-" + HumanBytes(-b)
	}
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}
	val := float64(b)
	unitIdx := -1
	for val >= 1024 && unitIdx+1 < len(units) {
		val /= 1024
		unitIdx++
	}
	return fmt.Sprintf("%.2f %s", val, units[unitIdx])
}

// GetPath retrieves a nested value from a map[string]any using dot-separated path segments
// (e.g. "user.profile.email" or "items.0.sku").
func GetPath(data map[string]any, path string) (any, bool) {
	if data == nil || path == "" {
		return nil, false
	}
	if v, ok := data[path]; ok {
		return v, true
	}
	parts := strings.Split(path, ".")
	var cur any = data
	for _, seg := range parts {
		switch typed := cur.(type) {
		case map[string]any:
			val, exists := typed[seg]
			if !exists {
				return nil, false
			}
			cur = val
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(typed) {
				return nil, false
			}
			cur = typed[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

// SetPath sets a nested value inside data using dot-separated path segments, creating intermediate
// map[string]any nodes as needed up to MaxFlattenDepth.
func SetPath(data map[string]any, path string, val any) error {
	if data == nil {
		return errors.New("support: cannot SetPath on nil map")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("support: empty path")
	}
	parts := strings.Split(path, ".")
	if len(parts) > MaxFlattenDepth {
		return ErrMaxDepthExceeded
	}
	cur := data
	for i := 0; i < len(parts)-1; i++ {
		seg := parts[i]
		if existing, ok := cur[seg]; ok {
			if nextMap, isMap := existing.(map[string]any); isMap {
				cur = nextMap
				continue
			}
		}
		nextMap := make(map[string]any)
		cur[seg] = nextMap
		cur = nextMap
	}
	cur[parts[len(parts)-1]] = val
	return nil
}

// FlattenMap flattens a nested map[string]any into dot-separated keys up to MaxFlattenDepth.
func FlattenMap(data map[string]any) (map[string]any, error) {
	out := make(map[string]any)
	if err := flattenInto(data, "", 0, out); err != nil {
		return nil, err
	}
	return out, nil
}

func flattenInto(cur map[string]any, prefix string, depth int, out map[string]any) error {
	if depth > MaxFlattenDepth {
		return ErrMaxDepthExceeded
	}
	keys := make([]string, 0, len(cur))
	for k := range cur {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := cur[k]
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		if subMap, ok := v.(map[string]any); ok && len(subMap) > 0 {
			if err := flattenInto(subMap, fullKey, depth+1, out); err != nil {
				return err
			}
		} else {
			out[fullKey] = v
		}
	}
	return nil
}

// UnflattenMap reconstructs a nested map[string]any from dot-separated keys.
func UnflattenMap(flat map[string]any) (map[string]any, error) {
	out := make(map[string]any)
	keys := make([]string, 0, len(flat))
	for k := range flat {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := SetPath(out, k, flat[k]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CoerceInt64 safely converts integers, whole floats, and numeric strings into int64 with overflow checking.
func CoerceInt64(v any) (int64, error) {
	switch val := v.(type) {
	case int:
		return int64(val), nil
	case int8:
		return int64(val), nil
	case int16:
		return int64(val), nil
	case int32:
		return int64(val), nil
	case int64:
		return val, nil
	case uint:
		if uint64(val) > math.MaxInt64 {
			return 0, fmt.Errorf("%w: uint %d overflows int64", ErrConversionFailed, val)
		}
		return int64(val), nil
	case uint8:
		return int64(val), nil
	case uint16:
		return int64(val), nil
	case uint32:
		return int64(val), nil
	case uint64:
		if val > math.MaxInt64 {
			return 0, fmt.Errorf("%w: uint64 %d overflows int64", ErrConversionFailed, val)
		}
		return int64(val), nil
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) || math.Trunc(val) != val || val < float64(math.MinInt64) || val >= float64(math.MaxInt64) {
			return 0, fmt.Errorf("%w: float64 %v cannot be represented exactly as int64", ErrConversionFailed, val)
		}
		return int64(val), nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%w: %v", ErrConversionFailed, err)
		}
		return n, nil
	default:
		return 0, fmt.Errorf("%w: unsupported type %T", ErrConversionFailed, v)
	}
}

// CoerceFloat64 safely converts numeric types and strings into a finite float64 (rejecting NaN and Inf).
func CoerceFloat64(v any) (float64, error) {
	var f float64
	switch val := v.(type) {
	case float64:
		f = val
	case float32:
		f = float64(val)
	case int:
		f = float64(val)
	case int64:
		f = float64(val)
	case uint64:
		f = float64(val)
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
		if err != nil {
			return 0, fmt.Errorf("%w: %v", ErrConversionFailed, err)
		}
		f = parsed
	default:
		return 0, fmt.Errorf("%w: unsupported type %T", ErrConversionFailed, v)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%w: non-finite float %v", ErrConversionFailed, f)
	}
	return f, nil
}

// CoerceBool safely converts booleans, 1/0 integers, and standard boolean strings into bool.
func CoerceBool(v any) (bool, error) {
	switch val := v.(type) {
	case bool:
		return val, nil
	case int:
		if val == 1 {
			return true, nil
		}
		if val == 0 {
			return false, nil
		}
		return false, fmt.Errorf("%w: int %d is not 0 or 1", ErrConversionFailed, val)
	case string:
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "true", "1", "yes", "on":
			return true, nil
		case "false", "0", "no", "off":
			return false, nil
		default:
			return false, fmt.Errorf("%w: invalid boolean string %q", ErrConversionFailed, val)
		}
	default:
		return false, fmt.Errorf("%w: unsupported type %T", ErrConversionFailed, v)
	}
}

// CoerceTime parses a time.Time, Unix epoch seconds (int64), or RFC3339/ISO-8601 date string into UTC time.Time.
func CoerceTime(v any) (time.Time, error) {
	switch val := v.(type) {
	case time.Time:
		return val.UTC(), nil
	case int64:
		return time.Unix(val, 0).UTC(), nil
	case string:
		s := strings.TrimSpace(val)
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC(), nil
			}
		}
		return time.Time{}, fmt.Errorf("%w: unrecognized time format %q", ErrConversionFailed, s)
	default:
		return time.Time{}, fmt.Errorf("%w: unsupported type %T", ErrConversionFailed, v)
	}
}
