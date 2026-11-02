// Package config provides a zero-dependency layered configuration loader,
// schema validator, and automatic secret redaction primitive for Go applications.
package config

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RedactedMask is the constant string emitted when formatting sensitive values.
const RedactedMask = "[REDACTED]"

// SecretValue wraps a sensitive configuration value so it is never accidentally
// printed in logs, fmt output, or JSON diagnostics. Use Expose() only when
// passing the raw secret to an authorized consumer (e.g. cryptographic key init).
type SecretValue struct {
	raw string
}

// NewSecret wraps a raw string in a SecretValue.
func NewSecret(raw string) SecretValue {
	return SecretValue{raw: raw}
}

// Expose returns the underlying secret value.
func (s SecretValue) Expose() string {
	return s.raw
}

// IsEmpty reports whether the underlying secret is empty.
func (s SecretValue) IsEmpty() bool {
	return s.raw == ""
}

// String implements fmt.Stringer and always returns RedactedMask.
func (s SecretValue) String() string {
	if s.raw == "" {
		return ""
	}
	return RedactedMask
}

// GoString implements fmt.GoStringer and always returns RedactedMask.
func (s SecretValue) GoString() string {
	return "config.SecretValue{" + RedactedMask + "}"
}

// LogValue implements slog.LogValuer so structured logs never leak the secret.
func (s SecretValue) LogValue() slog.Value {
	if s.raw == "" {
		return slog.StringValue("")
	}
	return slog.StringValue(RedactedMask)
}

// MarshalJSON implements json.Marshaler and emits RedactedMask.
func (s SecretValue) MarshalJSON() ([]byte, error) {
	if s.raw == "" {
		return json.Marshal("")
	}
	return json.Marshal(RedactedMask)
}

// ValueType identifies the expected primitive type of a configuration setting.
type ValueType string

const (
	TypeString   ValueType = "string"
	TypeInt      ValueType = "int"
	TypeBool     ValueType = "bool"
	TypeDuration ValueType = "duration"
	TypePort     ValueType = "port"
)

// Rule defines validation and sensitivity constraints for a single configuration key.
type Rule struct {
	Key           string
	Type          ValueType
	Required      bool
	Default       string
	Sensitive     bool
	AllowedValues []string
	MinInt        *int
	MaxInt        *int
	Validator     func(val string) error
	Description   string
}

// ValidationError aggregates one or more configuration validation failures.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	return "config validation failed: " + strings.Join(e.Problems, "; ")
}

// LoaderFunc populates key/value entries into a configuration map.
type LoaderFunc func(dst map[string]string) error

// Config holds normalized configuration key/value pairs and sensitivity metadata.
type Config struct {
	mu        sync.RWMutex
	values    map[string]string
	sensitive map[string]bool
}

// New creates an empty Config instance without loading any ambient state.
func New() *Config {
	return &Config{
		values:    make(map[string]string),
		sensitive: make(map[string]bool),
	}
}

// Load constructs a Config by applying loaders in order (later loaders override earlier ones).
func Load(loaders ...LoaderFunc) (*Config, error) {
	c := New()
	for _, loader := range loaders {
		if loader == nil {
			continue
		}
		stage := make(map[string]string)
		if err := loader(stage); err != nil {
			return nil, err
		}
		for k, v := range stage {
			norm := normalizeKey(k)
			c.values[norm] = v
			if IsSensitiveKey(norm) {
				c.sensitive[norm] = true
			}
		}
	}
	return c, nil
}

func normalizeKey(k string) string {
	return strings.TrimSpace(strings.ToUpper(k))
}

var sensitiveSubstrings = []string{
	"SECRET",
	"PASSWORD",
	"PASSWD",
	"TOKEN",
	"PRIVATE_KEY",
	"API_KEY",
	"CREDENTIAL",
	"DSN",
	"COOKIE_KEY",
	"SIGNING_KEY",
	"AUTH_KEY",
	"ENCRYPTION_KEY",
	"SMTP_PASS",
}

// IsSensitiveKey reports whether a configuration key name indicates sensitive material.
func IsSensitiveKey(key string) bool {
	upper := normalizeKey(key)
	for _, marker := range sensitiveSubstrings {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

// WithDefaults supplies default key/value pairs.
func WithDefaults(defaults map[string]string) LoaderFunc {
	return func(dst map[string]string) error {
		for k, v := range defaults {
			dst[normalizeKey(k)] = v
		}
		return nil
	}
}

// WithMap supplies explicit key/value pairs.
func WithMap(values map[string]string) LoaderFunc {
	return WithDefaults(values)
}

// WithEnv loads OS environment variables. If prefix is non-empty (e.g. "RAWGO_"),
// only variables starting with that prefix are loaded, and stripPrefix controls
// whether the prefix is stripped from the resulting key.
func WithEnv(prefix string, stripPrefix bool) LoaderFunc {
	return func(dst map[string]string) error {
		normPrefix := strings.ToUpper(prefix)
		for _, entry := range os.Environ() {
			eq := strings.IndexByte(entry, '=')
			if eq <= 0 {
				continue
			}
			k := entry[:eq]
			v := entry[eq+1:]
			upperK := strings.ToUpper(k)
			if normPrefix != "" {
				if !strings.HasPrefix(upperK, normPrefix) {
					continue
				}
				if stripPrefix {
					upperK = strings.TrimPrefix(upperK, normPrefix)
				}
			}
			if upperK != "" {
				dst[upperK] = v
			}
		}
		return nil
	}
}

// WithDotEnvFile loads key/value pairs from a .env formatted file.
// If optional is true, a missing file is ignored without error.
func WithDotEnvFile(path string, optional bool) LoaderFunc {
	return func(dst map[string]string) error {
		f, err := os.Open(path)
		if err != nil {
			if optional && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("config: open dotenv %q: %w", path, err)
		}
		defer f.Close()
		parsed, err := ParseDotEnv(f)
		if err != nil {
			return fmt.Errorf("config: parse dotenv %q: %w", path, err)
		}
		for k, v := range parsed {
			dst[k] = v
		}
		return nil
	}
}

// ParseDotEnv parses a .env stream into normalized uppercase keys and string values.
func ParseDotEnv(r io.Reader) (map[string]string, error) {
	out := make(map[string]string)
	scanner := bufio.NewScanner(r)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return nil, fmt.Errorf("line %d: missing '=' assignment", lineNo)
		}
		rawKey := strings.TrimSpace(line[:eq])
		if rawKey == "" || strings.ContainsAny(rawKey, " \t\"'") {
			return nil, fmt.Errorf("line %d: invalid key %q", lineNo, rawKey)
		}
		rawVal := strings.TrimSpace(line[eq+1:])
		val, err := parseDotEnvValue(rawVal, lineNo)
		if err != nil {
			return nil, err
		}
		out[normalizeKey(rawKey)] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func parseDotEnvValue(raw string, lineNo int) (string, error) {
	if raw == "" {
		return "", nil
	}
	if raw[0] == '"' {
		if len(raw) < 2 || raw[len(raw)-1] != '"' {
			return "", fmt.Errorf("line %d: unterminated double-quoted value", lineNo)
		}
		inner := raw[1 : len(raw)-1]
		var b strings.Builder
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				i++
				switch inner[i] {
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				case '"':
					b.WriteByte('"')
				case '\\':
					b.WriteByte('\\')
				default:
					b.WriteByte(inner[i])
				}
			} else {
				b.WriteByte(inner[i])
			}
		}
		return b.String(), nil
	}
	if raw[0] == '\'' {
		if len(raw) < 2 || raw[len(raw)-1] != '\'' {
			return "", fmt.Errorf("line %d: unterminated single-quoted value", lineNo)
		}
		return raw[1 : len(raw)-1], nil
	}
	// Strip inline comment for unquoted values if preceded by space
	if idx := strings.Index(raw, " #"); idx >= 0 {
		raw = strings.TrimSpace(raw[:idx])
	}
	return raw, nil
}

// WithJSONFile loads configuration from a JSON file. Nested objects are flattened
// with underscore separators (e.g. {"http": {"port": 8080}} -> "HTTP_PORT": "8080").
func WithJSONFile(path string, optional bool) LoaderFunc {
	return func(dst map[string]string) error {
		data, err := os.ReadFile(path)
		if err != nil {
			if optional && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("config: read json %q: %w", path, err)
		}
		var raw map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("config: decode json %q: %w", path, err)
		}
		flattenJSON("", raw, dst)
		return nil
	}
}

func flattenJSON(prefix string, m map[string]any, dst map[string]string) {
	for k, v := range m {
		fullKey := normalizeKey(k)
		if prefix != "" {
			fullKey = prefix + "_" + fullKey
		}
		switch typed := v.(type) {
		case map[string]any:
			flattenJSON(fullKey, typed, dst)
		case string:
			dst[fullKey] = typed
		case float64:
			if typed == float64(int64(typed)) {
				dst[fullKey] = strconv.FormatInt(int64(typed), 10)
			} else {
				dst[fullKey] = strconv.FormatFloat(typed, 'f', -1, 64)
			}
		case bool:
			dst[fullKey] = strconv.FormatBool(typed)
		case []any:
			parts := make([]string, 0, len(typed))
			for _, item := range typed {
				parts = append(parts, fmt.Sprint(item))
			}
			dst[fullKey] = strings.Join(parts, ",")
		case nil:
			// ignore null
		default:
			dst[fullKey] = fmt.Sprint(typed)
		}
	}
}

// Set sets a configuration key and updates its sensitivity status.
func (c *Config) Set(key, value string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	norm := normalizeKey(key)
	c.values[norm] = value
	if IsSensitiveKey(norm) {
		c.sensitive[norm] = true
	}
}

// MarkSensitive explicitly marks one or more keys as sensitive so their values are redacted.
func (c *Config) MarkSensitive(keys ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		c.sensitive[normalizeKey(k)] = true
	}
}

// Get retrieves the raw string value for key and reports whether it was present and non-empty.
func (c *Config) Get(key string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.values[normalizeKey(key)]
	return v, ok && v != ""
}

// String returns the string value for key, or fallback if unset or empty.
func (c *Config) String(key, fallback string) string {
	if v, ok := c.Get(key); ok {
		return v
	}
	return fallback
}

// Secret returns a SecretValue wrapper for key. It also marks the key as sensitive.
func (c *Config) Secret(key string) SecretValue {
	c.MarkSensitive(key)
	v, _ := c.Get(key)
	return SecretValue{raw: v}
}

// Int parses the value for key as an integer, returning fallback if unset.
func (c *Config) Int(key string, fallback int) (int, error) {
	v, ok := c.Get(key)
	if !ok {
		return fallback, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return fallback, fmt.Errorf("config key %s: invalid int", normalizeKey(key))
	}
	return n, nil
}

// Bool parses the value for key as a boolean, returning fallback if unset.
func (c *Config) Bool(key string, fallback bool) (bool, error) {
	v, ok := c.Get(key)
	if !ok {
		return fallback, nil
	}
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return fallback, fmt.Errorf("config key %s: invalid bool", normalizeKey(key))
	}
	return b, nil
}

// Duration parses the value for key as a time.Duration, returning fallback if unset.
func (c *Config) Duration(key string, fallback time.Duration) (time.Duration, error) {
	v, ok := c.Get(key)
	if !ok {
		return fallback, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil {
		return fallback, fmt.Errorf("config key %s: invalid duration", normalizeKey(key))
	}
	return d, nil
}

// Strings splits a comma-separated (or custom sep) value into trimmed non-empty elements.
func (c *Config) Strings(key, sep string) []string {
	v, ok := c.Get(key)
	if !ok {
		return nil
	}
	if sep == "" {
		sep = ","
	}
	rawParts := strings.Split(v, sep)
	out := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Validate applies schema rules, populates Rule.Default values when keys are unset,
// marks Rule.Sensitive keys, and returns a *ValidationError if any rule fails.
// Sensitive values are never echoed in error messages.
func (c *Config) Validate(rules ...Rule) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	var problems []string
	for _, r := range rules {
		key := normalizeKey(r.Key)
		if key == "" {
			continue
		}
		if r.Sensitive || IsSensitiveKey(key) {
			c.sensitive[key] = true
		}
		val, exists := c.values[key]
		if (!exists || val == "") && r.Default != "" {
			val = r.Default
			c.values[key] = val
			exists = true
		}
		if r.Required && (!exists || strings.TrimSpace(val) == "") {
			problems = append(problems, fmt.Sprintf("%s is required", key))
			continue
		}
		if !exists || val == "" {
			continue
		}
		isSens := c.sensitive[key]
		displayVal := val
		if isSens {
			displayVal = RedactedMask
		}

		switch r.Type {
		case TypeInt:
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s must be a valid integer (got %q)", key, displayVal))
				continue
			}
			if r.MinInt != nil && n < *r.MinInt {
				problems = append(problems, fmt.Sprintf("%s must be >= %d", key, *r.MinInt))
			}
			if r.MaxInt != nil && n > *r.MaxInt {
				problems = append(problems, fmt.Sprintf("%s must be <= %d", key, *r.MaxInt))
			}
		case TypePort:
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || n < 1 || n > 65535 {
				problems = append(problems, fmt.Sprintf("%s must be a valid TCP port (1-65535, got %q)", key, displayVal))
				continue
			}
		case TypeBool:
			if _, err := strconv.ParseBool(strings.TrimSpace(val)); err != nil {
				problems = append(problems, fmt.Sprintf("%s must be a valid boolean (got %q)", key, displayVal))
				continue
			}
		case TypeDuration:
			if _, err := time.ParseDuration(strings.TrimSpace(val)); err != nil {
				problems = append(problems, fmt.Sprintf("%s must be a valid duration (got %q)", key, displayVal))
				continue
			}
		}

		if len(r.AllowedValues) > 0 {
			matched := false
			for _, allowed := range r.AllowedValues {
				if val == allowed {
					matched = true
					break
				}
			}
			if !matched {
				problems = append(problems, fmt.Sprintf("%s must be one of [%s] (got %q)", key, strings.Join(r.AllowedValues, ", "), displayVal))
			}
		}

		if r.Validator != nil {
			if err := r.Validator(val); err != nil {
				problems = append(problems, fmt.Sprintf("%s failed validation: %v", key, err))
			}
		}
	}

	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	return nil
}

// RedactedSnapshot returns a sorted map copy of all configuration values with
// sensitive entries replaced by RedactedMask.
func (c *Config) RedactedSnapshot() map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]string, len(c.values))
	for k, v := range c.values {
		if c.sensitive[k] || IsSensitiveKey(k) {
			if v == "" {
				out[k] = ""
			} else {
				out[k] = RedactedMask
			}
		} else {
			out[k] = v
		}
	}
	return out
}

// LogValue implements slog.LogValuer so logging a *Config emits only redacted values.
func (c *Config) LogValue() slog.Value {
	snap := c.RedactedSnapshot()
	keys := make([]string, 0, len(snap))
	for k := range snap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	attrs := make([]slog.Attr, 0, len(keys))
	for _, k := range keys {
		attrs = append(attrs, slog.String(k, snap[k]))
	}
	return slog.GroupValue(attrs...)
}
