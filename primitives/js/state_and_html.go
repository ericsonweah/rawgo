package js

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"
)

// DefaultMaxStateBytes is the default maximum serialized JSON byte size for initial state (64 KiB).
const DefaultMaxStateBytes = 64 * 1024

var (
	// ErrStateTooLarge is returned when serialized state exceeds the configured byte limit.
	ErrStateTooLarge = errors.New("rawgo-js: serialized state exceeds maximum allowed byte limit")
	// ErrForbiddenStateKey is returned when state contains prototype-pollution keys (__proto__, constructor, prototype).
	ErrForbiddenStateKey = errors.New("rawgo-js: state contains forbidden prototype key")
	// ErrInvalidStatePayload is returned when state does not serialize to a JSON object.
	ErrInvalidStatePayload = errors.New("rawgo-js: state must serialize to a JSON object")
)

var forbiddenKeys = map[string]struct{}{
	"__proto__":   {},
	"constructor": {},
	"prototype":   {},
}

func validateNoForbiddenKeys(val any) error {
	switch typed := val.(type) {
	case map[string]any:
		for k, v := range typed {
			if _, bad := forbiddenKeys[k]; bad {
				return fmt.Errorf("%w: %q", ErrForbiddenStateKey, k)
			}
			if err := validateNoForbiddenKeys(v); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range typed {
			if err := validateNoForbiddenKeys(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// SerializeState serializes a Go map or struct into an HTML-safe JSON object string
// with `<`, `>`, `&`, `\u2028`, and `\u2029` escaped to prevent `</script>` breakout XSS,
// and validates against prototype-pollution keys within DefaultMaxStateBytes.
func SerializeState(v any) (string, error) {
	return SerializeStateWithLimit(v, DefaultMaxStateBytes)
}

// SerializeStateWithLimit serializes state like SerializeState with an explicit byte limit.
func SerializeStateWithLimit(v any, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxStateBytes
	}
	if v == nil {
		return "{}", nil
	}

	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("rawgo-js: failed marshaling state: %w", err)
	}
	if len(raw) > maxBytes {
		return "", fmt.Errorf("%w (%d > %d bytes)", ErrStateTooLarge, len(raw), maxBytes)
	}

	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return "", err
	}
	obj, ok := generic.(map[string]any)
	if !ok {
		return "", ErrInvalidStatePayload
	}
	if err := validateNoForbiddenKeys(obj); err != nil {
		return "", err
	}

	// json.Marshal escapes `<`, `>`, `&`, `\u2028`, and `\u2029` by default when SetEscapeHTML(true) is active.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(true)
	if err := enc.Encode(obj); err != nil {
		return "", err
	}
	safeJSON := strings.TrimSpace(buf.String())
	if len(safeJSON) > maxBytes {
		return "", fmt.Errorf("%w (%d > %d bytes)", ErrStateTooLarge, len(safeJSON), maxBytes)
	}
	return safeJSON, nil
}

// StateScriptHTML returns a `<script type="application/json" data-rg-state>` element
// containing the safely escaped JSON representation of `v`.
func StateScriptHTML(id string, v any) (template.HTML, error) {
	safeJSON, err := SerializeState(v)
	if err != nil {
		return "", err
	}
	var idAttr string
	if cleanID := strings.TrimSpace(id); cleanID != "" {
		idAttr = fmt.Sprintf(` id="%s"`, template.HTMLEscapeString(cleanID))
	}
	tag := fmt.Sprintf(`<script type="application/json" data-rg-state%s>%s</script>`, idAttr, safeJSON)
	return template.HTML(tag), nil
}

// ValidationPayload represents the structured 422 validation error format consumed
// by rawgo-js's `bindFormValidationErrors`.
type ValidationPayload struct {
	Message string              `json:"message"`
	Errors  map[string][]string `json:"errors"`
}

// WriteValidationErrors writes a structured JSON validation response (defaulting to 422 Unprocessable Entity)
// that rawgo-js automatically binds to `[name="..."]`, `[data-rg-error-for="..."]`, and `[data-rg-form-summary]`.
func WriteValidationErrors(w http.ResponseWriter, status int, message string, fieldErrors map[string][]string) error {
	if status <= 0 {
		status = http.StatusUnprocessableEntity
	}
	cleanErrors := make(map[string][]string, len(fieldErrors))
	for k, msgs := range fieldErrors {
		if _, bad := forbiddenKeys[k]; bad {
			continue
		}
		cleanErrors[k] = msgs
	}
	if strings.TrimSpace(message) == "" {
		message = "Please correct the highlighted fields."
	}
	payload := ValidationPayload{
		Message: message,
		Errors:  cleanErrors,
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	return enc.Encode(payload)
}

// TriggerFullPageReload sets response headers instructing rawgo-js to abort partial
// fragment swapping and perform a full browser navigation (for example after a deployment
// version change or authentication boundary redirect).
func TriggerFullPageReload(w http.ResponseWriter, redirectURL string) {
	w.Header().Set("X-RawGo-JS-Reload", "true")
	if clean := strings.TrimSpace(redirectURL); clean != "" {
		w.Header().Set("X-RawGo-JS-Location", clean)
	}
}
