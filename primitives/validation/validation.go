package validation

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Version is the semantic version of the rawgo-validator (primitives/validation) module.
const Version = "v0.2.0"

// Errors maps field names to one or more human-readable validation messages.
// Preserved from v0.1.0 for 100% backward compatibility with MVC views and forms.
type Errors map[string][]string

// Error implements the standard error interface with deterministic sorted field ordering.
func (e Errors) Error() string {
	if len(e) == 0 {
		return ""
	}
	keys := make([]string, 0, len(e))
	for k := range e {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %s", k, strings.Join(e[k], ", ")))
	}
	return "validation failed: " + strings.Join(parts, "; ")
}

// HasErrors reports whether any validation error has been recorded.
func (e Errors) HasErrors() bool {
	return len(e) > 0
}

// HasField reports whether field has at least one validation error.
func (e Errors) HasField(field string) bool {
	return len(e[field]) > 0
}

// First returns the first validation message for field, or "" if valid.
func (e Errors) First(field string) string {
	if msgs := e[field]; len(msgs) > 0 {
		return msgs[0]
	}
	return ""
}

// Fields returns all field names with errors in deterministic sorted order.
func (e Errors) Fields() []string {
	if len(e) == 0 {
		return nil
	}
	out := make([]string, 0, len(e))
	for k := range e {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Merge combines another Errors map into e.
func (e Errors) Merge(other Errors) {
	for k, msgs := range other {
		e[k] = append(e[k], msgs...)
	}
}

// ConfigError represents an invalid validation rule, malformed struct tag, unsupported type,
// or invalid schema definition. It is distinct from user-input validation failures (*Result).
type ConfigError struct {
	Target  string
	Rule    string
	Message string
	Err     error
}

func (e *ConfigError) Error() string {
	if e.Target != "" && e.Rule != "" {
		return fmt.Sprintf("validation config error on %s (rule %q): %s", e.Target, e.Rule, e.Message)
	}
	if e.Rule != "" {
		return fmt.Sprintf("validation config error (rule %q): %s", e.Rule, e.Message)
	}
	return "validation config error: " + e.Message
}

func (e *ConfigError) Unwrap() error {
	return e.Err
}

// FieldError represents a single structured machine-readable and human-readable validation failure.
type FieldError struct {
	Field   string            `json:"field"`
	Label   string            `json:"label,omitempty"`
	Rule    string            `json:"rule"`
	Code    string            `json:"code"`
	Param   string            `json:"param,omitempty"`
	Message string            `json:"message"`
	Meta    map[string]string `json:"meta,omitempty"`
	Value   any               `json:"value,omitempty"`
}

// Error implements the standard error interface.
func (fe FieldError) Error() string {
	return fmt.Sprintf("%s (%s): %s", fe.Field, fe.Rule, fe.Message)
}

// Result holds structured validation errors produced by Engine, StructSchema, MapSchema, or Validator.
type Result struct {
	items []FieldError
}

// NewResult creates an empty Result.
func NewResult() *Result {
	return &Result{}
}

// Add appends a structured FieldError to the result. Sensitive field values are automatically omitted.
func (r *Result) Add(fe FieldError) {
	if fe.Code == "" && fe.Rule != "" {
		fe.Code = "validation." + fe.Rule
	}
	if IsSensitiveFieldName(fe.Field) || IsSensitiveFieldName(fe.Label) {
		fe.Value = nil
	} else if str, ok := fe.Value.(string); ok {
		if IsSensitiveValueString(str) {
			fe.Value = nil
		} else if len(str) > 128 {
			fe.Value = str[:128] + "..."
		}
	}
	r.items = append(r.items, fe)
}

// Valid reports whether zero validation errors were recorded.
func (r *Result) Valid() bool {
	return r == nil || len(r.items) == 0
}

// HasErrors reports whether at least one validation error was recorded.
func (r *Result) HasErrors() bool {
	return r != nil && len(r.items) > 0
}

// HasField reports whether the given field path has at least one validation error.
func (r *Result) HasField(field string) bool {
	if r == nil {
		return false
	}
	for i := range r.items {
		if r.items[i].Field == field {
			return true
		}
	}
	return false
}

// Len returns the total number of recorded FieldErrors.
func (r *Result) Len() int {
	if r == nil {
		return 0
	}
	return len(r.items)
}

// Items returns a deterministic copy of all recorded FieldErrors sorted by Field path and Rule.
func (r *Result) Items() []FieldError {
	if r == nil || len(r.items) == 0 {
		return nil
	}
	out := make([]FieldError, len(r.items))
	copy(out, r.items)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Field != out[j].Field {
			return out[i].Field < out[j].Field
		}
		return out[i].Rule < out[j].Rule
	})
	return out
}

// FieldErrors returns all FieldErrors for a specific field path.
func (r *Result) FieldErrors(field string) []FieldError {
	if r == nil {
		return nil
	}
	var out []FieldError
	for _, item := range r.items {
		if item.Field == field {
			out = append(out, item)
		}
	}
	return out
}

// First returns the first FieldError for field, or false if none exists.
func (r *Result) First(field string) (FieldError, bool) {
	if r == nil {
		return FieldError{}, false
	}
	for _, item := range r.items {
		if item.Field == field {
			return item, true
		}
	}
	return FieldError{}, false
}

// ToErrors converts the structured Result into the v0.1.0 Errors map (map[string][]string)
// for seamless integration with HTML templates and MVC views.
func (r *Result) ToErrors() Errors {
	if r == nil || len(r.items) == 0 {
		return nil
	}
	out := make(Errors)
	for _, item := range r.Items() {
		out[item.Field] = append(out[item.Field], item.Message)
	}
	return out
}

// Error implements the standard error interface.
func (r *Result) Error() string {
	if r == nil || len(r.items) == 0 {
		return ""
	}
	return r.ToErrors().Error()
}

// Err returns nil if Valid(), or r as an error if HasErrors().
func (r *Result) Err() error {
	if r.Valid() {
		return nil
	}
	return r
}

// MarshalJSON serializes the validation result into a deterministic JSON structure.
func (r *Result) MarshalJSON() ([]byte, error) {
	items := r.Items()
	byField := r.ToErrors()
	payload := struct {
		Valid   bool                `json:"valid"`
		Summary string              `json:"summary,omitempty"`
		Errors  []FieldError        `json:"errors,omitempty"`
		Fields  map[string][]string `json:"fields,omitempty"`
	}{
		Valid:   len(items) == 0,
		Summary: r.Error(),
		Errors:  items,
		Fields:  byField,
	}
	return json.Marshal(payload)
}

// Translator formats localized validation messages given a locale, rule name, display label, and parameter.
type Translator interface {
	Translate(locale, rule, label, param string) string
}

// CatalogTranslator is a thread-safe multi-locale message template catalog.
// Templates support {field} and {param} placeholders.
type CatalogTranslator struct {
	mu       sync.RWMutex
	catalogs map[string]map[string]string
}

var defaultCatalog = map[string]map[string]string{
	"en": {
		"required":           "{field} is required.",
		"nonnil":             "{field} must not be null.",
		"min":                "{field} must be at least {param}.",
		"max":                "{field} must be at most {param}.",
		"len":                "{field} must have length {param}.",
		"between":            "{field} must be between {param}.",
		"gt":                 "{field} must be greater than {param}.",
		"gte":                "{field} must be greater than or equal to {param}.",
		"lt":                 "{field} must be less than {param}.",
		"lte":                "{field} must be less than or equal to {param}.",
		"eq":                 "{field} must equal {param}.",
		"ne":                 "{field} must not equal {param}.",
		"oneof":              "{field} must be one of: {param}.",
		"not_in":             "{field} must not be one of: {param}.",
		"email":              "{field} must be a valid email address.",
		"url":                "{field} must be a valid URL.",
		"http_url":           "{field} must be a valid http or https URL.",
		"https_url":          "{field} must be a valid https URL.",
		"uuid":               "{field} must be a valid UUID.",
		"ulid":               "{field} must be a valid ULID.",
		"ip":                 "{field} must be a valid IP address.",
		"ipv4":               "{field} must be a valid IPv4 address.",
		"ipv6":               "{field} must be a valid IPv6 address.",
		"cidr":               "{field} must be a valid CIDR notation.",
		"hostname":           "{field} must be a valid hostname.",
		"alpha":              "{field} must contain only alphabetic characters.",
		"alphanum":           "{field} must contain only alphanumeric characters.",
		"ascii":              "{field} must contain only ASCII characters.",
		"slug":               "{field} must be a valid lowercase URL slug.",
		"lowercase":          "{field} must be lowercase.",
		"uppercase":          "{field} must be uppercase.",
		"startswith":         "{field} must start with {param}.",
		"endswith":           "{field} must end with {param}.",
		"contains":           "{field} must contain {param}.",
		"excludes":           "{field} must not contain {param}.",
		"numeric":            "{field} must be numeric.",
		"hex":                "{field} must be a valid hexadecimal string.",
		"base64":             "{field} must be a valid Base64 string.",
		"semver":             "{field} must be a valid semantic version (vX.Y.Z).",
		"json":               "{field} must be valid JSON.",
		"luhn":               "{field} failed checksum validation.",
		"e164":               "{field} must be a valid E.164 phone number.",
		"iso3166_alpha2":     "{field} must be a valid 2-letter ISO country code.",
		"iso4217":            "{field} must be a valid 3-letter ISO currency code.",
		"no_control_chars":   "{field} contains disallowed control characters.",
		"utf8":               "{field} contains invalid UTF-8 characters.",
		"pattern":            "{field} has an invalid format.",
		"password_strength":  "{field} does not meet password complexity requirements.",
		"unique_items":       "{field} must not contain duplicate items.",
		"datetime":           "{field} must match format {param}.",
		"eqfield":            "{field} must match {param}.",
		"nefield":            "{field} must differ from {param}.",
		"gtfield":            "{field} must be greater than {param}.",
		"gtefield":           "{field} must be greater than or equal to {param}.",
		"ltfield":            "{field} must be less than {param}.",
		"ltefield":           "{field} must be less than or equal to {param}.",
		"required_if":        "{field} is required when {param}.",
		"required_unless":    "{field} is required unless {param}.",
		"required_with":      "{field} is required when {param} is present.",
		"required_without":   "{field} is required when {param} is not present.",
		"excluded_with":      "{field} cannot be provided together with {param}.",
		"at_least_one":       "At least one of [{param}] must be provided.",
		"exactly_one":        "Exactly one of [{param}] must be provided.",
		"mutually_exclusive": "Fields [{param}] are mutually exclusive.",
		"max_depth":          "{field} exceeds maximum nesting depth of {param}.",
		"cycle_detected":     "{field} contains a cyclic reference.",
	},
	"es": {
		"required": "{field} es obligatorio.",
		"min":      "{field} debe tener al menos {param}.",
		"max":      "{field} debe tener como máximo {param}.",
		"email":    "{field} debe ser un correo electrónico válido.",
		"oneof":    "{field} debe ser uno de: {param}.",
		"eqfield":  "{field} debe coincidir con {param}.",
	},
	"fr": {
		"required": "{field} est obligatoire.",
		"min":      "{field} doit être au moins {param}.",
		"max":      "{field} doit être au maximum {param}.",
		"email":    "{field} doit être une adresse e-mail valide.",
		"oneof":    "{field} doit être l'un des suivants : {param}.",
		"eqfield":  "{field} doit correspondre à {param}.",
	},
}

var sharedDefaultTranslator Translator = NewCatalogTranslator()

// NewCatalogTranslator constructs a CatalogTranslator seeded with built-in "en", "es", and "fr" templates.
func NewCatalogTranslator() *CatalogTranslator {
	ct := &CatalogTranslator{
		catalogs: make(map[string]map[string]string, len(defaultCatalog)),
	}
	for loc, rules := range defaultCatalog {
		m := make(map[string]string, len(rules))
		for k, v := range rules {
			m[k] = v
		}
		ct.catalogs[loc] = m
	}
	return ct
}

// RegisterMessage registers or overrides a localized template for locale and rule.
func (ct *CatalogTranslator) RegisterMessage(locale, rule, template string) {
	loc := strings.ToLower(strings.TrimSpace(locale))
	if loc == "" {
		loc = "en"
	}
	ct.mu.Lock()
	if ct.catalogs[loc] == nil {
		ct.catalogs[loc] = make(map[string]string)
	}
	ct.catalogs[loc][rule] = template
	ct.mu.Unlock()
}

// Translate renders a localized validation message, falling back to "en" if locale or rule is missing.
func (ct *CatalogTranslator) Translate(locale, rule, label, param string) string {
	loc := strings.ToLower(strings.TrimSpace(locale))
	if loc == "" {
		loc = "en"
	}
	ct.mu.RLock()
	var tmpl string
	if m, ok := ct.catalogs[loc]; ok {
		tmpl = m[rule]
	}
	if tmpl == "" {
		if m, ok := ct.catalogs["en"]; ok {
			tmpl = m[rule]
		}
	}
	ct.mu.RUnlock()

	if tmpl == "" {
		if param != "" {
			return fmt.Sprintf("%s failed %s validation (%s).", label, rule, param)
		}
		return fmt.Sprintf("%s failed %s validation.", label, rule)
	}
	out := strings.ReplaceAll(tmpl, "{field}", label)
	out = strings.ReplaceAll(out, "{param}", param)
	return out
}

// Validator accumulates field validation errors across server-side checks.
type Validator struct {
	errs       Errors
	result     *Result
	stopOnFail bool
	locale     string
	translator Translator
}

// New creates a new Validator instance.
func New() *Validator {
	return &Validator{
		locale:     "en",
		translator: sharedDefaultTranslator,
	}
}

// WithStopOnFirstError configures the Validator to stop recording further errors once the first failure occurs.
func (v *Validator) WithStopOnFirstError(stop bool) *Validator {
	v.stopOnFail = stop
	return v
}

// WithLocale sets the locale used for structured error messages on this Validator.
func (v *Validator) WithLocale(locale string) *Validator {
	v.locale = strings.TrimSpace(locale)
	return v
}

// WithTranslator sets a custom Translator on this Validator.
func (v *Validator) WithTranslator(tr Translator) *Validator {
	if tr != nil {
		v.translator = tr
	}
	return v
}

func (v *Validator) shouldSkip() bool {
	return v.stopOnFail && len(v.errs) > 0
}

// AddError appends a validation message for field.
func (v *Validator) AddError(field, message string) *Validator {
	return v.AddRuleError(field, field, "custom", "", message)
}

// AddRuleError appends a structured FieldError and updates the legacy Errors map.
func (v *Validator) AddRuleError(field, label, rule, param, message string) *Validator {
	if v.shouldSkip() {
		return v
	}
	if v.errs == nil {
		v.errs = make(Errors)
	}
	v.errs[field] = append(v.errs[field], message)
	if v.result == nil {
		v.result = NewResult()
	}
	v.result.Add(FieldError{
		Field:   field,
		Label:   displayLabel(field, label),
		Rule:    rule,
		Code:    "validation." + rule,
		Param:   param,
		Message: message,
	})
	return v
}

// Valid reports whether all checks so far have passed.
func (v *Validator) Valid() bool {
	return len(v.errs) == 0
}

// Result returns the structured *Result accumulated by this Validator.
func (v *Validator) Result() *Result {
	if v.result == nil {
		return NewResult()
	}
	return v.result
}

// Errors returns the accumulated Errors map, or nil if no errors exist.
func (v *Validator) Errors() Errors {
	if len(v.errs) == 0 {
		return nil
	}
	out := make(Errors, len(v.errs))
	for k, msgs := range v.errs {
		cp := make([]string, len(msgs))
		copy(cp, msgs)
		out[k] = cp
	}
	return out
}

func displayLabel(field, label string) string {
	if strings.TrimSpace(label) != "" {
		return label
	}
	return field
}

// Required ensures value is non-empty after trimming whitespace.
func (v *Validator) Required(field, value, label string) *Validator {
	if strings.TrimSpace(value) == "" {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "required", "", fmt.Sprintf("%s is required.", lbl))
	}
	return v
}

// MinLen ensures value contains at least min UTF-8 runes (if non-empty).
func (v *Validator) MinLen(field, value string, min int, label string) *Validator {
	if value == "" {
		return v
	}
	if utf8.RuneCountInString(value) < min {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "min", strconv.Itoa(min), fmt.Sprintf("%s must be at least %d characters.", lbl, min))
	}
	return v
}

// MaxLen ensures value contains at most max UTF-8 runes.
func (v *Validator) MaxLen(field, value string, max int, label string) *Validator {
	if utf8.RuneCountInString(value) > max {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "max", strconv.Itoa(max), fmt.Sprintf("%s must be at most %d characters.", lbl, max))
	}
	return v
}

// ExactLen ensures value contains exactly length UTF-8 runes (if non-empty).
func (v *Validator) ExactLen(field, value string, length int, label string) *Validator {
	if value == "" {
		return v
	}
	if utf8.RuneCountInString(value) != length {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "len", strconv.Itoa(length), fmt.Sprintf("%s must be exactly %d characters.", lbl, length))
	}
	return v
}

// ByteLen ensures value contains between minBytes and maxBytes raw UTF-8 bytes (if non-empty).
func (v *Validator) ByteLen(field, value string, minBytes, maxBytes int, label string) *Validator {
	if value == "" {
		return v
	}
	n := len(value)
	if (minBytes > 0 && n < minBytes) || (maxBytes > 0 && n > maxBytes) {
		lbl := displayLabel(field, label)
		param := fmt.Sprintf("%d..%d", minBytes, maxBytes)
		v.AddRuleError(field, lbl, "byte_len", param, fmt.Sprintf("%s must be between %d and %d bytes.", lbl, minBytes, maxBytes))
	}
	return v
}

// Email validates that value is a well-formed email address with a domain part.
func (v *Validator) Email(field, value, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	if !IsEmail(trimmed) {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "email", "", fmt.Sprintf("%s must be a valid email address.", lbl))
	}
	return v
}

// In ensures value matches one of the allowed options (if non-empty).
func (v *Validator) In(field, value string, allowed []string, label string) *Validator {
	if value == "" {
		return v
	}
	for _, opt := range allowed {
		if value == opt {
			return v
		}
	}
	lbl := displayLabel(field, label)
	param := strings.Join(allowed, ", ")
	v.AddRuleError(field, lbl, "oneof", param, fmt.Sprintf("%s must be one of: %s.", lbl, param))
	return v
}

// NotIn ensures value does not match any of the disallowed options.
func (v *Validator) NotIn(field, value string, disallowed []string, label string) *Validator {
	if value == "" {
		return v
	}
	for _, opt := range disallowed {
		if value == opt {
			lbl := displayLabel(field, label)
			param := strings.Join(disallowed, ", ")
			v.AddRuleError(field, lbl, "not_in", param, fmt.Sprintf("%s must not be one of: %s.", lbl, param))
			return v
		}
	}
	return v
}

// IntRange validates that value parses as an integer between min and max inclusive.
func (v *Validator) IntRange(field, value string, min, max int, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < min || n > max {
		lbl := displayLabel(field, label)
		param := fmt.Sprintf("%d..%d", min, max)
		v.AddRuleError(field, lbl, "between", param, fmt.Sprintf("%s must be a whole number between %d and %d.", lbl, min, max))
	}
	return v
}

// FloatRange validates that value parses as a finite float64 between min and max inclusive.
func (v *Validator) FloatRange(field, value string, min, max float64, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	f, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || !isFiniteFloat(f) || f < min || f > max {
		lbl := displayLabel(field, label)
		param := fmt.Sprintf("%g..%g", min, max)
		v.AddRuleError(field, lbl, "between", param, fmt.Sprintf("%s must be a number between %g and %g.", lbl, min, max))
	}
	return v
}

// Pattern validates value against a compiled regular expression.
func (v *Validator) Pattern(field, value string, re *regexp.Regexp, message string) *Validator {
	if value == "" || re == nil {
		return v
	}
	if len(value) > MaxRegexInputBytes || !re.MatchString(value) {
		if message == "" {
			message = fmt.Sprintf("%s has an invalid format.", field)
		}
		v.AddRuleError(field, field, "pattern", re.String(), message)
	}
	return v
}

// HTTPURL validates that value is an absolute http:// or https:// URL with a host.
func (v *Validator) HTTPURL(field, value, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	if !IsHTTPURL(trimmed) {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "http_url", "", fmt.Sprintf("%s must be a valid http or https URL.", lbl))
	}
	return v
}

// UUID validates that value is a well-formed RFC 4122 / RFC 9562 UUID (if non-empty).
func (v *Validator) UUID(field, value, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	if !IsUUID(trimmed) {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "uuid", "", fmt.Sprintf("%s must be a valid UUID.", lbl))
	}
	return v
}

// IP validates that value is a valid IPv4 or IPv6 address (if non-empty).
func (v *Validator) IP(field, value, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	if !IsIP(trimmed) {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "ip", "", fmt.Sprintf("%s must be a valid IP address.", lbl))
	}
	return v
}

// Hostname validates that value is a valid RFC 1123 hostname (if non-empty).
func (v *Validator) Hostname(field, value, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	if !IsHostname(trimmed) {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "hostname", "", fmt.Sprintf("%s must be a valid hostname.", lbl))
	}
	return v
}

// Slug validates that value is a lowercase alphanumeric hyphenated slug (if non-empty).
func (v *Validator) Slug(field, value, label string) *Validator {
	if value == "" {
		return v
	}
	if !IsSlug(value) {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "slug", "", fmt.Sprintf("%s must be a valid lowercase URL slug.", lbl))
	}
	return v
}

// EqualsField validates that value equals otherValue (e.g. password confirmation).
func (v *Validator) EqualsField(field, value, otherValue, label, otherLabel string) *Validator {
	if value != otherValue {
		lbl := displayLabel(field, label)
		otherLbl := displayLabel(otherLabel, otherLabel)
		v.AddRuleError(field, lbl, "eqfield", otherLbl, fmt.Sprintf("%s must match %s.", lbl, otherLbl))
	}
	return v
}

// DateTime validates that value parses according to layout (e.g. time.RFC3339 or "2006-01-02").
func (v *Validator) DateTime(field, value, layout, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	if _, err := time.Parse(layout, trimmed); err != nil {
		lbl := displayLabel(field, label)
		v.AddRuleError(field, lbl, "datetime", layout, fmt.Sprintf("%s must match format %s.", lbl, layout))
	}
	return v
}

// NoControlChars rejects strings containing ASCII/Unicode control characters
// other than standard whitespace (\n, \r, \t).
func (v *Validator) NoControlChars(field, value, label string) *Validator {
	lbl := displayLabel(field, label)
	if !utf8.ValidString(value) {
		v.AddRuleError(field, lbl, "utf8", "", fmt.Sprintf("%s contains invalid UTF-8 characters.", lbl))
		return v
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			v.AddRuleError(field, lbl, "no_control_chars", "", fmt.Sprintf("%s contains disallowed control characters.", lbl))
			return v
		}
	}
	return v
}

// Check records message for field if ok is false.
func (v *Validator) Check(field string, ok bool, message string) *Validator {
	if !ok {
		v.AddError(field, message)
	}
	return v
}

var defaultSensitiveFormFields = map[string]bool{
	"password":              true,
	"current_password":      true,
	"new_password":          true,
	"password_confirmation": true,
	"confirm_password":      true,
	"secret":                true,
	"client_secret":         true,
	"api_key":               true,
	"access_token":          true,
	"refresh_token":         true,
	"private_key":           true,
	"credit_card":           true,
	"card_number":           true,
	"cvv":                   true,
	"cvc":                   true,
	"ssn":                   true,
	"token":                 true,
	"_csrf":                 true,
	"csrf_token":            true,
}

// IsSensitiveFieldName reports whether a field name or path refers to a sensitive credential or secret.
func IsSensitiveFieldName(field string) bool {
	lower := strings.ToLower(strings.TrimSpace(field))
	if lower == "" {
		return false
	}
	if idx := strings.LastIndexByte(lower, '.'); idx >= 0 {
		lower = lower[idx+1:]
	}
	if defaultSensitiveFormFields[lower] {
		return true
	}
	for _, sub := range []string{"password", "passwd", "secret", "token", "api_key", "apikey", "private_key", "card_number", "cvv", "ssn"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

// IsSensitiveValueString reports whether a raw string value resembles a Bearer token or JWT.
func IsSensitiveValueString(val string) bool {
	trimmed := strings.TrimSpace(val)
	if len(trimmed) > 16 {
		lower := strings.ToLower(trimmed[:16])
		if strings.HasPrefix(lower, "bearer ") || strings.HasPrefix(lower, "basic ") || strings.HasPrefix(trimmed, "eyJ") {
			return true
		}
	}
	return false
}

// SanitizeOldInput extracts single-value fields from form values while omitting
// sensitive fields (such as passwords and CSRF tokens) so failed form submissions
// can safely repopulate user input.
func SanitizeOldInput(form url.Values, extraExclude ...string) map[string]string {
	exclude := make(map[string]bool, len(defaultSensitiveFormFields)+len(extraExclude))
	for k := range defaultSensitiveFormFields {
		exclude[k] = true
	}
	for _, k := range extraExclude {
		exclude[strings.ToLower(strings.TrimSpace(k))] = true
	}
	out := make(map[string]string, len(form))
	for k, vals := range form {
		lower := strings.ToLower(strings.TrimSpace(k))
		if exclude[lower] || IsSensitiveFieldName(lower) {
			continue
		}
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out
}

// OnlySafeOldInput extracts single-value fields from form values for only the
// explicitly allowlisted safeFields while still enforcing sensitive-field and
// sensitive-value exclusions (passwords, tokens, secrets, CSRF tokens).
func OnlySafeOldInput(form url.Values, safeFields ...string) map[string]string {
	sanitized := SanitizeOldInput(form)
	out := make(map[string]string, len(safeFields))
	for _, field := range safeFields {
		f := strings.TrimSpace(field)
		if f == "" || IsSensitiveFieldName(f) {
			continue
		}
		if val, ok := sanitized[f]; ok && !IsSensitiveValueString(val) {
			out[f] = val
		}
	}
	return out
}

// Rule applies a validation check against a Validator and field map.
type Rule func(v *Validator, fields map[string]string)

// Required returns a Rule asserting that field is non-empty after whitespace trimming.
func Required(field string) Rule {
	return func(v *Validator, fields map[string]string) {
		var val string
		if fields != nil {
			val = fields[field]
		}
		v.Required(field, val, field)
	}
}

// Validate runs rules against fields and returns the resulting Errors map.
func Validate(fields map[string]string, rules ...Rule) Errors {
	if len(rules) == 0 {
		return nil
	}
	v := Validator{
		locale:     "en",
		translator: sharedDefaultTranslator,
	}
	for _, r := range rules {
		if r != nil {
			r(&v, fields)
		}
	}
	if len(v.errs) == 0 {
		return nil
	}
	return v.Errors()
}

// keep net/mail referenced for Email compatibility
var _ = mail.ParseAddress
