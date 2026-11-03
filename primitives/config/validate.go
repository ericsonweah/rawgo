package config

import (
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ValueType identifies the expected primitive or network type of a configuration setting.
type ValueType string

const (
	TypeString   ValueType = "string"
	TypeInt      ValueType = "int"
	TypeFloat    ValueType = "float"
	TypeBool     ValueType = "bool"
	TypeDuration ValueType = "duration"
	TypePort     ValueType = "port"
	TypeURL      ValueType = "url"
	TypeHostPort ValueType = "hostport"
	TypeStrings  ValueType = "strings"
)

// CrossValidator evaluates multi-field invariants across an immutable candidate Snapshot
// before configuration activation (for example, verifying TLS cert + key pairs or pool bounds).
type CrossValidator func(snap *Snapshot) error

// Rule defines validation, default, environment-scope, and sensitivity constraints
// for a single configuration key.
type Rule struct {
	Key           string
	Type          ValueType
	Required      bool
	RequiredIf    func(snap *Snapshot) bool
	Environments  []string
	Default       string
	Sensitive     bool
	AllowedValues []string
	MinInt        *int
	MaxInt        *int
	MinFloat      *float64
	MaxFloat      *float64
	MinDuration   *time.Duration
	MaxDuration   *time.Duration
	MinLen        *int
	MaxLen        *int
	Pattern       string
	Validator     func(val string) error
	Description   string
}

// Schema groups single-field Rules, cross-field CrossValidators, and an environment
// selector key (default "APP_ENV") for pre-activation validation.
type Schema struct {
	EnvironmentKey  string
	Rules           []Rule
	CrossValidators []CrossValidator
}

// validateBuildState applies Rule defaults and sensitivity markers onto st, freezes a
// candidate Snapshot, evaluates all single-key and cross-field rules, and returns the
// validated candidate Snapshot alongside any *ValidationError.
func validateBuildState(st *buildState, schema Schema, nextVersion uint64) (*Snapshot, error) {
	envKey := schema.EnvironmentKey
	if strings.TrimSpace(envKey) == "" {
		envKey = "APP_ENV"
	}

	// Pass 1: apply Rule.Sensitive and Rule.Default values before freezing candidate snapshot
	// so RequiredIf and CrossValidators observe applied defaults consistently.
	for _, r := range schema.Rules {
		key := normalizeFlatKey(r.Key)
		if key == "" {
			continue
		}
		if r.Sensitive || IsSensitiveKey(r.Key) {
			st.explicitSens[key] = true
			if existing, ok := st.flat[key]; ok && !existing.sensitive {
				existing.sensitive = true
				updateStateEntry(st, existing)
			}
		}
		existing, exists := st.flat[key]
		isEmpty := !exists || existing.kind == KindNull || (existing.kind == KindString && existing.str == "")
		if isEmpty && r.Default != "" {
			_ = st.putKey("schema-default", r.Key, r.Default, r.Sensitive)
		}
	}

	candidate := st.freeze(nextVersion)
	activeEnv := strings.ToLower(strings.TrimSpace(candidate.String(envKey, "")))

	var problems []string
	var issues []ValidationIssue
	addIssue := func(key, code, msg string) {
		problems = append(problems, msg)
		issues = append(issues, ValidationIssue{
			Key:     key,
			Code:    code,
			Message: msg,
		})
	}

	for _, r := range schema.Rules {
		key := normalizeFlatKey(r.Key)
		if key == "" {
			continue
		}
		if len(r.Environments) > 0 && !matchesEnvironment(activeEnv, r.Environments) {
			continue
		}

		e, exists := candidate.lookupEntry(r.Key)
		required := r.Required
		if !required && r.RequiredIf != nil {
			required = r.RequiredIf(candidate)
		}

		val := e.str
		valMissing := !exists || e.kind == KindNull || (e.kind != KindSlice && strings.TrimSpace(val) == "") || (e.kind == KindSlice && len(e.sliceVal) == 0)
		if required && valMissing {
			addIssue(key, "required", fmt.Sprintf("%s is required", key))
			continue
		}
		if !exists || e.kind == KindNull || (e.kind != KindSlice && val == "") {
			continue
		}

		isSens := e.sensitive || r.Sensitive || IsSensitiveKey(key)
		displayVal := val
		if isSens {
			displayVal = RedactedMask
		}

		switch r.Type {
		case TypeInt:
			n, err := parseEntryInt64(e, strconv.IntSize)
			if err != nil {
				addIssue(key, "type_int", fmt.Sprintf("%s must be a valid integer (got %q)", key, displayVal))
				continue
			}
			if r.MinInt != nil && int(n) < *r.MinInt {
				addIssue(key, "min_int", fmt.Sprintf("%s must be >= %d", key, *r.MinInt))
			}
			if r.MaxInt != nil && int(n) > *r.MaxInt {
				addIssue(key, "max_int", fmt.Sprintf("%s must be <= %d", key, *r.MaxInt))
			}
		case TypeFloat:
			f, err := parseEntryFloat64(e, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				addIssue(key, "type_float", fmt.Sprintf("%s must be a valid float (got %q)", key, displayVal))
				continue
			}
			if r.MinFloat != nil && f < *r.MinFloat {
				addIssue(key, "min_float", fmt.Sprintf("%s must be >= %v", key, *r.MinFloat))
			}
			if r.MaxFloat != nil && f > *r.MaxFloat {
				addIssue(key, "max_float", fmt.Sprintf("%s must be <= %v", key, *r.MaxFloat))
			}
		case TypePort:
			n, err := parseEntryInt64(e, strconv.IntSize)
			if err != nil || n < 1 || n > 65535 {
				addIssue(key, "type_port", fmt.Sprintf("%s must be a valid TCP port (1-65535, got %q)", key, displayVal))
				continue
			}
		case TypeBool:
			if _, err := parseEntryBool(e); err != nil {
				addIssue(key, "type_bool", fmt.Sprintf("%s must be a valid boolean (got %q)", key, displayVal))
				continue
			}
		case TypeDuration:
			d, err := parseEntryDuration(e)
			if err != nil {
				addIssue(key, "type_duration", fmt.Sprintf("%s must be a valid duration (got %q)", key, displayVal))
				continue
			}
			if r.MinDuration != nil && d < *r.MinDuration {
				addIssue(key, "min_duration", fmt.Sprintf("%s must be >= %s", key, *r.MinDuration))
			}
			if r.MaxDuration != nil && d > *r.MaxDuration {
				addIssue(key, "max_duration", fmt.Sprintf("%s must be <= %s", key, *r.MaxDuration))
			}
		case TypeURL:
			u, err := url.Parse(strings.TrimSpace(val))
			if err != nil || u.Scheme == "" || u.Host == "" {
				addIssue(key, "type_url", fmt.Sprintf("%s must be a valid URL with scheme and host (got %q)", key, displayVal))
				continue
			}
		case TypeHostPort:
			host, portStr, err := net.SplitHostPort(strings.TrimSpace(val))
			if err != nil || strings.TrimSpace(host) == "" {
				addIssue(key, "type_hostport", fmt.Sprintf("%s must be a valid host:port (got %q)", key, displayVal))
				continue
			}
			p, pErr := strconv.Atoi(portStr)
			if pErr != nil || p < 1 || p > 65535 {
				addIssue(key, "type_hostport", fmt.Sprintf("%s must have a valid TCP port 1-65535 (got %q)", key, displayVal))
				continue
			}
		case TypeStrings:
			items, sErr := candidate.StringSlice(r.Key)
			if sErr != nil {
				addIssue(key, "type_strings", fmt.Sprintf("%s must be a valid string list", key))
				continue
			}
			if r.MinLen != nil && len(items) < *r.MinLen {
				addIssue(key, "min_len", fmt.Sprintf("%s must contain at least %d item(s)", key, *r.MinLen))
			}
			if r.MaxLen != nil && len(items) > *r.MaxLen {
				addIssue(key, "max_len", fmt.Sprintf("%s must contain at most %d item(s)", key, *r.MaxLen))
			}
		default:
			if r.MinLen != nil && len(val) < *r.MinLen {
				addIssue(key, "min_len", fmt.Sprintf("%s must be at least %d characters", key, *r.MinLen))
			}
			if r.MaxLen != nil && len(val) > *r.MaxLen {
				addIssue(key, "max_len", fmt.Sprintf("%s must be at most %d characters", key, *r.MaxLen))
			}
		}

		if r.Pattern != "" {
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				addIssue(key, "invalid_pattern", fmt.Sprintf("%s has invalid schema regex: %v", key, err))
			} else if !re.MatchString(val) {
				addIssue(key, "pattern_mismatch", fmt.Sprintf("%s does not match required pattern %q (got %q)", key, r.Pattern, displayVal))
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
				addIssue(key, "allowed_values", fmt.Sprintf("%s must be one of [%s] (got %q)", key, strings.Join(r.AllowedValues, ", "), displayVal))
			}
		}

		if r.Validator != nil {
			if err := r.Validator(val); err != nil {
				addIssue(key, "custom_validator", fmt.Sprintf("%s failed validation: %v", key, err))
			}
		}
	}

	for _, cv := range schema.CrossValidators {
		if cv == nil {
			continue
		}
		if err := cv(candidate); err != nil {
			addIssue("", "cross_field", err.Error())
		}
	}

	if len(problems) > 0 {
		return candidate, &ValidationError{
			Problems: problems,
			Issues:   issues,
		}
	}
	return candidate, nil
}

func matchesEnvironment(activeEnv string, allowed []string) bool {
	for _, env := range allowed {
		if strings.EqualFold(strings.TrimSpace(env), activeEnv) {
			return true
		}
	}
	return false
}
