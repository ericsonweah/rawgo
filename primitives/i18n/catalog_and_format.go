package i18n

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Catalog stores localized message tables and formatting conventions across locales.
type Catalog struct {
	mu            sync.RWMutex
	defaultLocale string
	messages      map[string]map[string]string
}

// NewCatalog creates a new thread-safe i18n Catalog with the given default fallback locale (e.g., "en-US").
func NewCatalog(defaultLocale string) *Catalog {
	tag, err := ParseTag(defaultLocale)
	norm := "en"
	if err == nil {
		norm = tag.Canonical
	} else if strings.TrimSpace(defaultLocale) != "" {
		norm = strings.TrimSpace(defaultLocale)
	}
	return &Catalog{
		defaultLocale: norm,
		messages:      make(map[string]map[string]string),
	}
}

// DefaultLocale returns the catalog's default fallback locale.
func (c *Catalog) DefaultLocale() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.defaultLocale
}

// Set stores a single localized message template for a locale and key.
func (c *Catalog) Set(locale, key, template string) error {
	tag, err := ParseTag(locale)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.messages[tag.Canonical] == nil {
		c.messages[tag.Canonical] = make(map[string]string)
	}
	c.messages[tag.Canonical][key] = template
	return nil
}

// SetMessages bulk-loads a map of message keys to templates for a locale.
func (c *Catalog) SetMessages(locale string, bundle map[string]string) error {
	tag, err := ParseTag(locale)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.messages[tag.Canonical] == nil {
		c.messages[tag.Canonical] = make(map[string]string, len(bundle))
	}
	for k, v := range bundle {
		c.messages[tag.Canonical][k] = v
	}
	return nil
}

// SupportedLocales returns the sorted list of registered canonical locales.
func (c *Catalog) SupportedLocales() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]string, 0, len(c.messages))
	for loc := range c.messages {
		out = append(out, loc)
	}
	sort.Strings(out)
	return out
}

// Negotiate chooses the best registered locale for an HTTP Accept-Language header.
func (c *Catalog) Negotiate(acceptLanguageHeader string) string {
	supported := c.SupportedLocales()
	def := c.DefaultLocale()
	return NegotiateAcceptLanguage(acceptLanguageHeader, supported, def)
}

// Lookup resolves a message key across the locale's fallback chain, returning (template, resolvedLocale, found).
func (c *Catalog) Lookup(locale, key string) (string, string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	var chain []string
	if tag, err := ParseTag(locale); err == nil {
		chain = tag.FallbackChain(c.defaultLocale)
	} else {
		chain = []string{locale, c.defaultLocale}
	}
	for _, candidate := range chain {
		if tbl, ok := c.messages[candidate]; ok {
			if msg, exists := tbl[key]; exists {
				return msg, candidate, true
			}
		}
	}
	return "", "", false
}

// Format resolves a message key and evaluates ICU plural/select blocks and placeholders.
func (c *Catalog) Format(locale, key string, args map[string]any) (string, error) {
	tmpl, resolvedLoc, ok := c.Lookup(locale, key)
	if !ok {
		return key, ErrMessageNotFound
	}
	return FormatMessage(resolvedLoc, tmpl, args, false)
}

// FormatHTML resolves a message key and HTML-escapes all interpolated argument values before substitution.
func (c *Catalog) FormatHTML(locale, key string, args map[string]any) (string, error) {
	tmpl, resolvedLoc, ok := c.Lookup(locale, key)
	if !ok {
		return html.EscapeString(key), ErrMessageNotFound
	}
	return FormatMessage(resolvedLoc, tmpl, args, true)
}

// FormatMessage evaluates an ICU-subset template string for the given locale.
// Supported constructs:
//   - {name} simple interpolation
//   - {count, plural, =0 {No items} one {# item} other {# items}}
//   - {count, selectordinal, one {#st} two {#nd} few {#rd} other {#th}}
//   - {role, select, admin {Administrator} other {User}}
func FormatMessage(locale, tmpl string, args map[string]any, escapeHTML bool) (string, error) {
	return evalICUSegment(locale, tmpl, args, escapeHTML, nil)
}

func evalICUSegment(locale, tmpl string, args map[string]any, escapeHTML bool, activeNumber *float64) (string, error) {
	var out strings.Builder
	i := 0
	n := len(tmpl)
	for i < n {
		ch := tmpl[i]
		if ch == '#' && activeNumber != nil {
			numStr := FormatNumber(locale, *activeNumber, 0)
			if *activeNumber != math.Trunc(*activeNumber) {
				numStr = FormatNumber(locale, *activeNumber, 2)
			}
			out.WriteString(numStr)
			i++
			continue
		}
		if ch != '{' {
			out.WriteByte(ch)
			i++
			continue
		}
		// Find matching closing brace accounting for nested braces
		end, ok := findMatchingBrace(tmpl, i)
		if !ok {
			return "", ErrInvalidICUSyntax
		}
		inner := strings.TrimSpace(tmpl[i+1 : end])
		if inner == "" {
			return "", ErrInvalidICUSyntax
		}
		rendered, err := evalICUExpression(locale, inner, args, escapeHTML)
		if err != nil {
			return "", err
		}
		out.WriteString(rendered)
		i = end + 1
	}
	return out.String(), nil
}

func evalICUExpression(locale, expr string, args map[string]any, escapeHTML bool) (string, error) {
	firstComma := strings.IndexByte(expr, ',')
	if firstComma < 0 {
		// Simple {varName} replacement
		varName := strings.TrimSpace(expr)
		val, exists := args[varName]
		if !exists || val == nil {
			return "{" + varName + "}", nil
		}
		str := fmt.Sprint(val)
		if escapeHTML {
			str = html.EscapeString(str)
		}
		return str, nil
	}

	varName := strings.TrimSpace(expr[:firstComma])
	rest := strings.TrimSpace(expr[firstComma+1:])
	secondComma := strings.IndexByte(rest, ',')
	if secondComma < 0 {
		return "", ErrInvalidICUSyntax
	}
	kind := strings.ToLower(strings.TrimSpace(rest[:secondComma]))
	branchesRaw := strings.TrimSpace(rest[secondComma+1:])
	branches, err := parseICUBranches(branchesRaw)
	if err != nil {
		return "", err
	}

	rawVal := args[varName]
	switch kind {
	case "plural":
		num := toFloat64(rawVal)
		exactKey := "=" + strconv.FormatInt(int64(num), 10)
		if num == math.Trunc(num) {
			if branch, ok := branches[exactKey]; ok {
				return evalICUSegment(locale, branch, args, escapeHTML, &num)
			}
		}
		cat := string(SelectCardinalPlural(locale, num))
		if branch, ok := branches[cat]; ok {
			return evalICUSegment(locale, branch, args, escapeHTML, &num)
		}
		if branch, ok := branches["other"]; ok {
			return evalICUSegment(locale, branch, args, escapeHTML, &num)
		}
		return "", ErrInvalidICUSyntax

	case "selectordinal":
		num := toFloat64(rawVal)
		intVal := int64(math.Trunc(num))
		exactKey := "=" + strconv.FormatInt(intVal, 10)
		if branch, ok := branches[exactKey]; ok {
			return evalICUSegment(locale, branch, args, escapeHTML, &num)
		}
		cat := string(SelectOrdinalPlural(locale, intVal))
		if branch, ok := branches[cat]; ok {
			return evalICUSegment(locale, branch, args, escapeHTML, &num)
		}
		if branch, ok := branches["other"]; ok {
			return evalICUSegment(locale, branch, args, escapeHTML, &num)
		}
		return "", ErrInvalidICUSyntax

	case "select":
		selKey := fmt.Sprint(rawVal)
		if rawVal == nil {
			selKey = ""
		}
		if branch, ok := branches[selKey]; ok {
			return evalICUSegment(locale, branch, args, escapeHTML, nil)
		}
		if branch, ok := branches["other"]; ok {
			return evalICUSegment(locale, branch, args, escapeHTML, nil)
		}
		return "", ErrInvalidICUSyntax

	default:
		return "", ErrInvalidICUSyntax
	}
}

func parseICUBranches(s string) (map[string]string, error) {
	branches := make(map[string]string)
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
			i++
		}
		if i >= n {
			break
		}
		keyStart := i
		for i < n && s[i] != '{' && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
			i++
		}
		key := strings.TrimSpace(s[keyStart:i])
		if key == "" {
			return nil, ErrInvalidICUSyntax
		}
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
			i++
		}
		if i >= n || s[i] != '{' {
			return nil, ErrInvalidICUSyntax
		}
		end, ok := findMatchingBrace(s, i)
		if !ok {
			return nil, ErrInvalidICUSyntax
		}
		branches[key] = s[i+1 : end]
		i = end + 1
	}
	if len(branches) == 0 {
		return nil, ErrInvalidICUSyntax
	}
	return branches, nil
}

func findMatchingBrace(s string, openIdx int) (int, bool) {
	depth := 0
	for i := openIdx; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return -1, false
}

func toFloat64(v any) float64 {
	switch val := v.(type) {
	case int:
		return float64(val)
	case int64:
		return float64(val)
	case int32:
		return float64(val)
	case float64:
		return val
	case float32:
		return float64(val)
	case uint:
		return float64(val)
	case uint64:
		return float64(val)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(val), 64)
		return f
	default:
		return 0
	}
}

// FormatNumber formats a floating-point number with locale-specific grouping and decimal separators.
func FormatNumber(locale string, value float64, decimals int) string {
	if decimals < 0 {
		decimals = 0
	}
	if decimals > 8 {
		decimals = 8
	}
	lang := baseLanguage(locale)
	groupSep := ","
	decSep := "."
	switch lang {
	case "de", "es", "it", "pt", "nl", "tr", "vi", "id":
		groupSep = "."
		decSep = ","
	case "fr", "ru", "uk", "pl", "cs", "sv", "fi":
		groupSep = "\u00a0"
		decSep = ","
	}

	neg := value < 0
	absVal := math.Abs(value)
	fixed := strconv.FormatFloat(absVal, 'f', decimals, 64)
	parts := strings.SplitN(fixed, ".", 2)
	intPart := parts[0]

	var grouped strings.Builder
	if neg {
		grouped.WriteByte('-')
	}
	rem := len(intPart) % 3
	if rem > 0 {
		grouped.WriteString(intPart[:rem])
		if len(intPart) > rem {
			grouped.WriteString(groupSep)
		}
	}
	for i := rem; i < len(intPart); i += 3 {
		if i > rem {
			grouped.WriteString(groupSep)
		}
		grouped.WriteString(intPart[i : i+3])
	}
	if decimals > 0 && len(parts) == 2 {
		grouped.WriteString(decSep)
		grouped.WriteString(parts[1])
	}
	return grouped.String()
}

var currencyMeta = map[string]struct {
	Symbol   string
	Decimals int
}{
	"USD": {Symbol: "$", Decimals: 2},
	"EUR": {Symbol: "€", Decimals: 2},
	"GBP": {Symbol: "£", Decimals: 2},
	"JPY": {Symbol: "¥", Decimals: 0},
	"CAD": {Symbol: "CA$", Decimals: 2},
	"CHF": {Symbol: "CHF", Decimals: 2},
	"CNY": {Symbol: "¥", Decimals: 2},
	"INR": {Symbol: "₹", Decimals: 2},
	"BRL": {Symbol: "R$", Decimals: 2},
}

// FormatCurrency formats a monetary amount according to the locale and ISO 4217 currency code.
func FormatCurrency(locale string, amount float64, currencyCode string) string {
	code := strings.ToUpper(strings.TrimSpace(currencyCode))
	meta, ok := currencyMeta[code]
	if !ok {
		meta = struct {
			Symbol   string
			Decimals int
		}{Symbol: code, Decimals: 2}
	}
	neg := amount < 0
	numStr := FormatNumber(locale, math.Abs(amount), meta.Decimals)
	lang := baseLanguage(locale)
	var formatted string
	switch lang {
	case "fr", "de", "es", "ru", "pl", "cs", "vi":
		formatted = numStr + "\u00a0" + meta.Symbol
	default:
		if len(meta.Symbol) > 2 && isAlphaASCII(meta.Symbol) {
			formatted = meta.Symbol + "\u00a0" + numStr
		} else {
			formatted = meta.Symbol + numStr
		}
	}
	if neg {
		return "-" + formatted
	}
	return formatted
}

// FormatDate formats a time.Time in a localized human-readable date representation.
func FormatDate(locale string, t time.Time) string {
	lang := baseLanguage(locale)
	switch lang {
	case "ja", "zh", "ko":
		return fmt.Sprintf("%04d年%02d月%02d日", t.Year(), int(t.Month()), t.Day())
	case "de", "ru", "uk", "pl", "cs", "tr":
		return fmt.Sprintf("%02d.%02d.%04d", t.Day(), int(t.Month()), t.Year())
	case "fr", "es", "it", "pt", "ar":
		return fmt.Sprintf("%02d/%02d/%04d", t.Day(), int(t.Month()), t.Year())
	default:
		if strings.HasSuffix(strings.ToUpper(locale), "-GB") || strings.HasSuffix(strings.ToUpper(locale), "_GB") {
			return fmt.Sprintf("%02d/%02d/%04d", t.Day(), int(t.Month()), t.Year())
		}
		return t.Format("Jan 2, 2006")
	}
}

// FormatRelativeTime formats the offset between target and anchor (e.g., "in 3 days", "5 minutes ago").
func FormatRelativeTime(locale string, target, anchor time.Time) string {
	diff := target.Sub(anchor)
	future := diff >= 0
	absDiff := diff
	if absDiff < 0 {
		absDiff = -absDiff
	}

	lang := baseLanguage(locale)
	var value int64
	var unit string
	switch {
	case absDiff < time.Minute:
		value = int64(absDiff.Seconds())
		unit = "second"
	case absDiff < time.Hour:
		value = int64(absDiff.Minutes())
		unit = "minute"
	case absDiff < 24*time.Hour:
		value = int64(absDiff.Hours())
		unit = "hour"
	default:
		value = int64(absDiff.Hours() / 24)
		unit = "day"
	}

	switch lang {
	case "fr":
		u := map[string]string{"second": "seconde", "minute": "minute", "hour": "heure", "day": "jour"}[unit]
		if value > 1 {
			u += "s"
		}
		if future {
			return fmt.Sprintf("dans %d %s", value, u)
		}
		return fmt.Sprintf("il y a %d %s", value, u)
	case "es":
		u := map[string]string{"second": "segundo", "minute": "minuto", "hour": "hora", "day": "día"}[unit]
		if value != 1 {
			u += "s"
		}
		if future {
			return fmt.Sprintf("en %d %s", value, u)
		}
		return fmt.Sprintf("hace %d %s", value, u)
	default:
		u := unit
		if value != 1 {
			u += "s"
		}
		if future {
			return fmt.Sprintf("in %d %s", value, u)
		}
		return fmt.Sprintf("%d %s ago", value, u)
	}
}

// BrowserBundle represents an isomorphic localization bundle exported for @rawgo/frontend/i18n.
type BrowserBundle struct {
	Locale        string            `json:"locale"`
	Fallback      string            `json:"fallback"`
	Direction     Direction         `json:"direction"`
	Messages      map[string]string `json:"messages"`
	SHA256        string            `json:"sha256"`
	SchemaVersion int               `json:"schema_version"`
}

// ExportBrowserBundle exports a merged locale message table (fallback + locale overrides) with a deterministic SHA-256 digest.
func (c *Catalog) ExportBrowserBundle(locale string) BrowserBundle {
	c.mu.RLock()
	defer c.mu.RUnlock()

	tag, err := ParseTag(locale)
	if err != nil {
		tag, _ = ParseTag(c.defaultLocale)
	}
	chain := tag.FallbackChain(c.defaultLocale)
	merged := make(map[string]string)
	// Apply from most general fallback to most specific locale so specific overrides win
	for i := len(chain) - 1; i >= 0; i-- {
		loc := chain[i]
		if tbl, ok := c.messages[loc]; ok {
			for k, v := range tbl {
				merged[k] = v
			}
		}
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	h.Write([]byte(tag.Canonical))
	h.Write([]byte{0})
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{'='})
		h.Write([]byte(merged[k]))
		h.Write([]byte{0})
	}

	return BrowserBundle{
		Locale:        tag.Canonical,
		Fallback:      c.defaultLocale,
		Direction:     tag.Direction(),
		Messages:      merged,
		SHA256:        hex.EncodeToString(h.Sum(nil)),
		SchemaVersion: 1,
	}
}

// MarshalBrowserBundleJSON serializes the BrowserBundle as compact JSON.
func (c *Catalog) MarshalBrowserBundleJSON(locale string) ([]byte, error) {
	bundle := c.ExportBrowserBundle(locale)
	return json.Marshal(bundle)
}
