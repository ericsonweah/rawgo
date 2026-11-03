package config

import (
	"fmt"
	"strings"
)

// ErrorCode classifies structured configuration errors for programmatic inspection.
type ErrorCode string

const (
	ErrCodeMissing           ErrorCode = "missing_key"
	ErrCodeNull              ErrorCode = "null_value"
	ErrCodeInvalidType       ErrorCode = "invalid_type"
	ErrCodeOutOfRange        ErrorCode = "out_of_range"
	ErrCodeHierarchyConflict ErrorCode = "hierarchy_conflict"
	ErrCodeCycle             ErrorCode = "interpolation_cycle"
	ErrCodeMaxDepth          ErrorCode = "interpolation_max_depth"
	ErrCodeUnresolvedRef     ErrorCode = "unresolved_reference"
	ErrCodeDecodeTarget      ErrorCode = "invalid_decode_target"
	ErrCodeUnusedKeys        ErrorCode = "unused_keys"
	ErrCodeFileLimit         ErrorCode = "file_size_limit"
	ErrCodeIrregularFile     ErrorCode = "irregular_file"
)

// AccessError describes a missing, null, or unconvertible configuration lookup.
// Sensitive values are never included in Error() output.
type AccessError struct {
	Key          string
	Code         ErrorCode
	ExpectedType string
	Sensitive    bool
	Detail       string
	Cause        error
}

func (e *AccessError) Error() string {
	switch e.Code {
	case ErrCodeMissing:
		return fmt.Sprintf("config key %s: required key is missing", e.Key)
	case ErrCodeNull:
		return fmt.Sprintf("config key %s: value is null (expected %s)", e.Key, e.ExpectedType)
	default:
		if e.Detail != "" {
			return fmt.Sprintf("config key %s: invalid %s (%s)", e.Key, e.ExpectedType, e.Detail)
		}
		return fmt.Sprintf("config key %s: invalid %s", e.Key, e.ExpectedType)
	}
}

func (e *AccessError) Unwrap() error {
	return e.Cause
}

// ConflictError reports an irreconcilable hierarchical conflict when StrictHierarchy is enabled
// (for example, overriding a map namespace with a scalar or vice versa).
type ConflictError struct {
	Path           string
	ExistingKind   ValueKind
	ExistingSource string
	IncomingKind   ValueKind
	IncomingSource string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf(
		"config hierarchy conflict at %q: cannot merge %s (from %s) onto %s (from %s)",
		e.Path, e.IncomingKind, e.IncomingSource, e.ExistingKind, e.ExistingSource,
	)
}

// InterpolationError reports a cycle, depth overflow, or unresolved reference during
// configuration value interpolation without exposing secret payloads.
type InterpolationError struct {
	Key       string
	Reference string
	Chain     []string
	Code      ErrorCode
}

func (e *InterpolationError) Error() string {
	switch e.Code {
	case ErrCodeCycle:
		return fmt.Sprintf("config interpolation cycle detected: %s", strings.Join(e.Chain, " -> "))
	case ErrCodeMaxDepth:
		return fmt.Sprintf("config interpolation exceeded max depth at key %q", e.Key)
	default:
		return fmt.Sprintf("config interpolation unresolved reference %q in key %q", e.Reference, e.Key)
	}
}

// DecodeError reports one or more failures encountered while decoding configuration
// into a Go struct. Sensitive field values are never echoed.
type DecodeError struct {
	FieldPath string
	Code      ErrorCode
	Message   string
	Cause     error
}

func (e *DecodeError) Error() string {
	if e.FieldPath == "" {
		return "config decode error: " + e.Message
	}
	return fmt.Sprintf("config decode field %q: %s", e.FieldPath, e.Message)
}

func (e *DecodeError) Unwrap() error {
	return e.Cause
}

// ValidationIssue describes a single deterministic schema or cross-field failure.
type ValidationIssue struct {
	Key     string `json:"key,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ValidationError aggregates one or more configuration validation failures.
// Problems preserves backward-compatible human-readable descriptions while Issues
// exposes structured diagnostic records for programmatic tooling.
type ValidationError struct {
	Problems []string
	Issues   []ValidationIssue
}

func (e *ValidationError) Error() string {
	return "config validation failed: " + strings.Join(e.Problems, "; ")
}
