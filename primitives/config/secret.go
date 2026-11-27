package config

import (
	"encoding/json"
	"log/slog"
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

// Len returns the byte length of the underlying secret without exposing its contents.
func (s SecretValue) Len() int {
	return len(s.raw)
}

// String implements fmt.Stringer and always returns RedactedMask when non-empty.
func (s SecretValue) String() string {
	if s.raw == "" {
		return ""
	}
	return RedactedMask
}

// GoString implements fmt.GoStringer and always returns a redacted representation.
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

// MarshalJSON implements json.Marshaler and emits RedactedMask when non-empty.
func (s SecretValue) MarshalJSON() ([]byte, error) {
	if s.raw == "" {
		return []byte(`""`), nil
	}
	return json.Marshal(RedactedMask)
}

// UnmarshalText implements encoding.TextUnmarshaler so SecretValue can be decoded
// safely by standard text decoders and config struct binding.
func (s *SecretValue) UnmarshalText(text []byte) error {
	s.raw = string(text)
	return nil
}

var sensitiveUpperMarkers = [...]string{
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

// IsSensitiveKey reports whether a configuration key name or hierarchical path
// indicates sensitive material. It runs with zero heap allocations.
func IsSensitiveKey(key string) bool {
	start, end := trimBoundsASCII(key)
	if start >= end {
		return false
	}
	trimmed := key[start:end]
	for i := 0; i < len(sensitiveUpperMarkers); i++ {
		if containsFoldOrDotSepASCII(trimmed, sensitiveUpperMarkers[i]) {
			return true
		}
	}
	return false
}

// containsFoldOrDotSepASCII reports whether haystack contains needle (uppercase ASCII),
// treating '.' and '-' in haystack as equivalent to '_' in needle so both
// "API_KEY", "api.key", and "api-key" are detected without allocating.
func containsFoldOrDotSepASCII(haystack, needle string) bool {
	nLen := len(needle)
	hLen := len(haystack)
	if nLen == 0 || hLen < nLen {
		return false
	}
	limit := hLen - nLen
	for i := 0; i <= limit; i++ {
		matched := true
		for j := 0; j < nLen; j++ {
			hc := haystack[i+j]
			if hc >= 'a' && hc <= 'z' {
				hc -= 'a' - 'A'
			} else if hc == '.' || hc == '-' {
				hc = '_'
			}
			if hc != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}
