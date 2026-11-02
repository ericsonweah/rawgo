// Package validation provides declarative and fluent server-side input validation,
// field-error mapping, and safe form input preservation with zero third-party dependencies.
package validation

import (
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Errors maps field names to one or more human-readable validation messages.
type Errors map[string][]string

// Error implements the standard error interface.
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

// Validator accumulates field validation errors across server-side checks.
type Validator struct {
	errs Errors
}

// New creates a new Validator instance.
func New() *Validator {
	return &Validator{
		errs: make(Errors),
	}
}

// AddError appends a validation message for field.
func (v *Validator) AddError(field, message string) *Validator {
	v.errs[field] = append(v.errs[field], message)
	return v
}

// Valid reports whether all checks so far have passed.
func (v *Validator) Valid() bool {
	return len(v.errs) == 0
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
		v.AddError(field, fmt.Sprintf("%s is required.", displayLabel(field, label)))
	}
	return v
}

// MinLen ensures value contains at least min UTF-8 runes (if non-empty).
func (v *Validator) MinLen(field, value string, min int, label string) *Validator {
	if value == "" {
		return v
	}
	if utf8.RuneCountInString(value) < min {
		v.AddError(field, fmt.Sprintf("%s must be at least %d characters.", displayLabel(field, label), min))
	}
	return v
}

// MaxLen ensures value contains at most max UTF-8 runes.
func (v *Validator) MaxLen(field, value string, max int, label string) *Validator {
	if utf8.RuneCountInString(value) > max {
		v.AddError(field, fmt.Sprintf("%s must be at most %d characters.", displayLabel(field, label), max))
	}
	return v
}

// Email validates that value is a well-formed email address with a domain part.
func (v *Validator) Email(field, value, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr.Address != trimmed {
		v.AddError(field, fmt.Sprintf("%s must be a valid email address.", displayLabel(field, label)))
		return v
	}
	at := strings.LastIndexByte(trimmed, '@')
	if at <= 0 || at == len(trimmed)-1 || !strings.Contains(trimmed[at+1:], ".") {
		v.AddError(field, fmt.Sprintf("%s must be a valid email address.", displayLabel(field, label)))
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
	v.AddError(field, fmt.Sprintf("%s must be one of: %s.", displayLabel(field, label), strings.Join(allowed, ", ")))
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
		v.AddError(field, fmt.Sprintf("%s must be a whole number between %d and %d.", displayLabel(field, label), min, max))
	}
	return v
}

// Pattern validates value against a compiled regular expression.
func (v *Validator) Pattern(field, value string, re *regexp.Regexp, message string) *Validator {
	if value == "" || re == nil {
		return v
	}
	if !re.MatchString(value) {
		if message == "" {
			message = fmt.Sprintf("%s has an invalid format.", field)
		}
		v.AddError(field, message)
	}
	return v
}

// HTTPURL validates that value is an absolute http:// or https:// URL with a host.
func (v *Validator) HTTPURL(field, value, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		v.AddError(field, fmt.Sprintf("%s must be a valid http or https URL.", displayLabel(field, label)))
	}
	return v
}

// NoControlChars rejects strings containing ASCII/Unicode control characters
// other than standard whitespace (\n, \r, \t).
func (v *Validator) NoControlChars(field, value, label string) *Validator {
	if !utf8.ValidString(value) {
		v.AddError(field, fmt.Sprintf("%s contains invalid UTF-8 characters.", displayLabel(field, label)))
		return v
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			v.AddError(field, fmt.Sprintf("%s contains disallowed control characters.", displayLabel(field, label)))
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
	"secret":                true,
	"token":                 true,
	"_csrf":                 true,
	"csrf_token":            true,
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
		if exclude[lower] || strings.Contains(lower, "password") || strings.Contains(lower, "secret") {
			continue
		}
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out
}
