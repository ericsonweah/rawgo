package nexosjs

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strings"
)

const (
	NexosName          = "NexosJS"
	NexosPackage       = "nexosjs"
	NexosVersion       = "0.1.0-r1.49"
	NexosSchemaVersion = 3
	NexosTagline       = "Reactive by default. Unified by design."

	ConstitutionDocID  = "NX-CONSTITUTION-0001"
	ConstitutionFile   = "NexosJS-Product-and-Architecture-Constitution-v0.1.md"
	ConstitutionSHA256 = "0e4fec55263c56c3dfdcedfa8eac488c6815eb85e0fffab98029013b12598c3c"

	ConformanceDocID  = "NX-CONFORMANCE-0001"
	ConformanceFile   = "NexosJS-v0.1-Capability-Conformance-Matrix-and-Implementation-Program.md"
	ConformanceSHA256 = "ac12907360e71d987452bcd1bace92343e338fb0d3a6dad1850066fc70a8bc53"
)

// RenderLimits defines the deterministic resource and payload budgets for NexosJS rendering and state serialization.
type RenderLimits struct {
	MaxDepth             int `json:"maxDepth"`
	MaxNodes             int `json:"maxNodes"`
	MaxStateBytes        int `json:"maxStateBytes"`
	MaxIslands           int `json:"maxIslands"`
	MaxHeadTags          int `json:"maxHeadTags"`
	MaxTitleChars        int `json:"maxTitleChars"`
	MaxMetaChars         int `json:"maxMetaChars"`
	MaxStreamChunks      int `json:"maxStreamChunks"`
	MaxStreamChunkBytes  int `json:"maxStreamChunkBytes"`
	MaxStreamBytes       int `json:"maxStreamBytes"`
	MaxLoadingBytes      int `json:"maxLoadingBytes"`
	MaxConcurrentStreams int `json:"maxConcurrentStreams"`
	MaxStreamTimeoutMs   int `json:"maxStreamTimeoutMs"`
	MaxLoaderTimeoutMs   int `json:"maxLoaderTimeoutMs"`
	MaxHeadTimeoutMs     int `json:"maxHeadTimeoutMs"`
}

// DefaultRenderLimits returns the canonical NexosJS R1 rendering budgets.
func DefaultRenderLimits() RenderLimits {
	return RenderLimits{
		MaxDepth:             24,
		MaxNodes:             10000,
		MaxStateBytes:        64 * 1024,
		MaxIslands:           128,
		MaxHeadTags:          64,
		MaxTitleChars:        240,
		MaxMetaChars:         1024,
		MaxStreamChunks:      256,
		MaxStreamChunkBytes:  64 * 1024,
		MaxStreamBytes:       512 * 1024,
		MaxLoadingBytes:      32 * 1024,
		MaxConcurrentStreams: 32,
		MaxStreamTimeoutMs:   5000,
		MaxLoaderTimeoutMs:   2500,
		MaxHeadTimeoutMs:     1000,
	}
}

func (l RenderLimits) withDefaults() RenderLimits {
	d := DefaultRenderLimits()
	if l.MaxDepth <= 0 {
		l.MaxDepth = d.MaxDepth
	}
	if l.MaxNodes <= 0 {
		l.MaxNodes = d.MaxNodes
	}
	if l.MaxStateBytes <= 0 {
		l.MaxStateBytes = d.MaxStateBytes
	}
	if l.MaxIslands <= 0 {
		l.MaxIslands = d.MaxIslands
	}
	if l.MaxHeadTags <= 0 {
		l.MaxHeadTags = d.MaxHeadTags
	}
	if l.MaxTitleChars <= 0 {
		l.MaxTitleChars = d.MaxTitleChars
	}
	if l.MaxMetaChars <= 0 {
		l.MaxMetaChars = d.MaxMetaChars
	}
	if l.MaxStreamChunks <= 0 {
		l.MaxStreamChunks = d.MaxStreamChunks
	}
	if l.MaxStreamChunkBytes <= 0 {
		l.MaxStreamChunkBytes = d.MaxStreamChunkBytes
	}
	if l.MaxStreamBytes <= 0 {
		l.MaxStreamBytes = d.MaxStreamBytes
	}
	if l.MaxLoadingBytes <= 0 {
		l.MaxLoadingBytes = d.MaxLoadingBytes
	}
	if l.MaxConcurrentStreams <= 0 {
		l.MaxConcurrentStreams = d.MaxConcurrentStreams
	}
	if l.MaxStreamTimeoutMs <= 0 {
		l.MaxStreamTimeoutMs = d.MaxStreamTimeoutMs
	}
	if l.MaxLoaderTimeoutMs <= 0 {
		l.MaxLoaderTimeoutMs = d.MaxLoaderTimeoutMs
	}
	if l.MaxHeadTimeoutMs <= 0 {
		l.MaxHeadTimeoutMs = d.MaxHeadTimeoutMs
	}
	return l
}

// NexosError represents a structured, fail-closed NexosJS error with machine-readable code and HTTP status.
type NexosError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Status  int            `json:"status,omitempty"`
	Details map[string]any `json:"details,omitempty"`
	Cause   error          `json:"-"`
}

func (e *NexosError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return e.Message
}

func (e *NexosError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// NewError creates a new structured NexosError.
func NewError(code, message string, status int, details map[string]any) *NexosError {
	if status <= 0 {
		status = http.StatusInternalServerError
	}
	return &NexosError{
		Code:    code,
		Message: message,
		Status:  status,
		Details: details,
	}
}

// ErrorCode extracts the machine-readable NexosJS error code from err, or returns fallback.
func ErrorCode(err error, fallback string) string {
	if err == nil {
		return ""
	}
	var nxErr *NexosError
	if errors.As(err, &nxErr) && nxErr.Code != "" {
		return nxErr.Code
	}
	var nfErr *NotFoundSignal
	if errors.As(err, &nfErr) {
		return "NEXOS_NOT_FOUND_SIGNAL"
	}
	var rdErr *RedirectSignal
	if errors.As(err, &rdErr) {
		return "NEXOS_REDIRECT_SIGNAL"
	}
	return fallback
}

// ErrorStatus extracts the HTTP status code from err, or returns fallback.
func ErrorStatus(err error, fallback int) int {
	if err == nil {
		return http.StatusOK
	}
	var nxErr *NexosError
	if errors.As(err, &nxErr) && nxErr.Status > 0 {
		return nxErr.Status
	}
	var nfErr *NotFoundSignal
	if errors.As(err, &nfErr) {
		return http.StatusNotFound
	}
	var rdErr *RedirectSignal
	if errors.As(err, &rdErr) {
		return rdErr.Status
	}
	return fallback
}

// NotFoundSignal is returned or panicked/propagated by loaders/pages to trigger a 404 boundary.
type NotFoundSignal struct {
	Details map[string]any `json:"details,omitempty"`
}

func (s *NotFoundSignal) Error() string {
	return "NEXOS_NOT_FOUND_SIGNAL: Nexos route triggered notFound()"
}

// NotFound creates a NotFoundSignal error.
func NotFound(details map[string]any) error {
	return &NotFoundSignal{Details: details}
}

// RedirectSignal is returned by loaders/pages to trigger a validated same-origin redirect.
type RedirectSignal struct {
	Location string `json:"location"`
	Status   int    `json:"status"`
}

func (s *RedirectSignal) Error() string {
	return fmt.Sprintf("NEXOS_REDIRECT_SIGNAL: Nexos route redirected to %s (%d)", s.Location, s.Status)
}

// Redirect creates a validated same-origin RedirectSignal error.
func Redirect(location string, status int) error {
	if status == 0 {
		status = http.StatusTemporaryRedirect
	}
	loc, err := NormalizeRedirectLocation(location)
	if err != nil {
		return err
	}
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return NewError("NEXOS_REDIRECT_STATUS_INVALID", "Redirect status must be 301, 302, 303, 307, or 308.", http.StatusInternalServerError, map[string]any{"status": status})
	}
	return &RedirectSignal{Location: loc, Status: status}
}

// NormalizeRedirectLocation validates that location is a normalized same-origin path.
func NormalizeRedirectLocation(location string) (string, error) {
	val := strings.TrimSpace(location)
	if !strings.HasPrefix(val, "/") || strings.HasPrefix(val, "//") || strings.ContainsRune(val, '\\') || hasControlChars(val) {
		return "", NewError("NEXOS_REDIRECT_LOCATION_INVALID", "Redirects must target a normalized same-origin path.", http.StatusBadRequest, map[string]any{"location": location})
	}
	return val, nil
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r <= 0x1f || r == 0x7f {
			return true
		}
	}
	return false
}

// EscapeHTML escapes untrusted text for safe interpolation inside HTML elements.
func EscapeHTML(value string) string {
	return strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&#39;",
	).Replace(value)
}

// EscapeAttribute escapes untrusted text for safe interpolation inside quoted HTML attributes.
func EscapeAttribute(value string) string {
	return EscapeHTML(value)
}

var (
	dangerousBlockTagREs = []*regexp.Regexp{
		regexp.MustCompile(`(?is)<\s*script\b[^>]*>.*?<\s*/\s*script\s*>`),
		regexp.MustCompile(`(?is)<\s*iframe\b[^>]*>.*?<\s*/\s*iframe\s*>`),
		regexp.MustCompile(`(?is)<\s*object\b[^>]*>.*?<\s*/\s*object\s*>`),
		regexp.MustCompile(`(?is)<\s*embed\b[^>]*>.*?<\s*/\s*embed\s*>`),
		regexp.MustCompile(`(?is)<\s*style\b[^>]*>.*?<\s*/\s*style\s*>`),
		regexp.MustCompile(`(?is)<\s*svg\b[^>]*>.*?<\s*/\s*svg\s*>`),
		regexp.MustCompile(`(?is)<\s*math\b[^>]*>.*?<\s*/\s*math\s*>`),
		regexp.MustCompile(`(?is)<\s*form\b[^>]*>.*?<\s*/\s*form\s*>`),
	}
	dangerousVoidTagRE  = regexp.MustCompile(`(?is)<\s*/?\s*(script|iframe|object|embed|style|svg|math|form|base|meta|link)\b[^>]*>`)
	inlineEventAttrRE   = regexp.MustCompile(`(?i)\s+(on[a-z0-9_]+|srcdoc|formaction)\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)`)
	dangerousProtocolRE = regexp.MustCompile(`(?i)\s+(href|src|xlink:href|action)\s*=\s*("\s*(javascript|vbscript|data):[^"]*"|'\s*(javascript|vbscript|data):[^']*'|[^\s>]*(javascript|vbscript|data):[^\s>]+)`)
)

// SanitizeUntrustedHTML strips executable tags, event handler attributes, and dangerous URL protocols from untrusted HTML fragments.
func SanitizeUntrustedHTML(dirtyHTML string) string {
	cleaned := dirtyHTML
	for _, re := range dangerousBlockTagREs {
		cleaned = re.ReplaceAllString(cleaned, "")
	}
	cleaned = dangerousVoidTagRE.ReplaceAllString(cleaned, "")
	cleaned = inlineEventAttrRE.ReplaceAllString(cleaned, "")
	cleaned = dangerousProtocolRE.ReplaceAllString(cleaned, "")
	return cleaned
}

var forbiddenStateKeys = map[string]bool{
	"__proto__":   true,
	"constructor": true,
	"prototype":   true,
}

// SafeData validates and normalizes value into an acyclic, plain-JSON representation within RenderLimits.
func SafeData(value any, limits RenderLimits) (any, error) {
	limits = limits.withDefaults()
	nodes := 0
	seen := make(map[uintptr]bool)

	var visit func(cur any, depth int, path string) (any, error)
	visit = func(cur any, depth int, path string) (any, error) {
		nodes++
		if nodes > limits.MaxNodes {
			return nil, NewError("NEXOS_STATE_NODE_BUDGET_EXCEEDED", "Serializable data exceeds the maximum node count.", http.StatusUnprocessableEntity, map[string]any{"path": path, "nodes": nodes})
		}
		if depth > limits.MaxDepth {
			return nil, NewError("NEXOS_STATE_DEPTH_EXCEEDED", "Serializable data exceeds the maximum depth.", http.StatusUnprocessableEntity, map[string]any{"path": path, "depth": depth})
		}
		if cur == nil {
			return nil, nil
		}
		switch v := cur.(type) {
		case string, bool:
			return v, nil
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			return v, nil
		case json.Number:
			f, err := v.Float64()
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, NewError("NEXOS_STATE_NON_FINITE_NUMBER", "Serializable data cannot contain NaN or Infinity.", http.StatusUnprocessableEntity, map[string]any{"path": path})
			}
			return v, nil
		case float32:
			f := float64(v)
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, NewError("NEXOS_STATE_NON_FINITE_NUMBER", "Serializable data cannot contain NaN or Infinity.", http.StatusUnprocessableEntity, map[string]any{"path": path})
			}
			return f, nil
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, NewError("NEXOS_STATE_NON_FINITE_NUMBER", "Serializable data cannot contain NaN or Infinity.", http.StatusUnprocessableEntity, map[string]any{"path": path})
			}
			return v, nil
		case map[string]any:
			ptr := reflect.ValueOf(v).Pointer()
			if ptr != 0 {
				if seen[ptr] {
					return nil, NewError("NEXOS_STATE_CYCLE", "Serializable data cannot contain circular references.", http.StatusUnprocessableEntity, map[string]any{"path": path})
				}
				seen[ptr] = true
				defer delete(seen, ptr)
			}
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			out := make(map[string]any, len(keys))
			for _, k := range keys {
				if forbiddenStateKeys[k] {
					return nil, NewError("NEXOS_STATE_FORBIDDEN_KEY", fmt.Sprintf("Forbidden object key '%s' in serializable state.", k), http.StatusUnprocessableEntity, map[string]any{"path": path, "key": k})
				}
				child, err := visit(v[k], depth+1, path+"."+k)
				if err != nil {
					return nil, err
				}
				out[k] = child
			}
			return out, nil
		case map[string]string:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			out := make(map[string]any, len(keys))
			for _, k := range keys {
				if forbiddenStateKeys[k] {
					return nil, NewError("NEXOS_STATE_FORBIDDEN_KEY", fmt.Sprintf("Forbidden object key '%s' in serializable state.", k), http.StatusUnprocessableEntity, map[string]any{"path": path, "key": k})
				}
				child, err := visit(v[k], depth+1, path+"."+k)
				if err != nil {
					return nil, err
				}
				out[k] = child
			}
			return out, nil
		case []any:
			ptr := reflect.ValueOf(v).Pointer()
			if ptr != 0 && len(v) > 0 {
				if seen[ptr] {
					return nil, NewError("NEXOS_STATE_CYCLE", "Serializable data cannot contain circular references.", http.StatusUnprocessableEntity, map[string]any{"path": path})
				}
				seen[ptr] = true
				defer delete(seen, ptr)
			}
			out := make([]any, len(v))
			for i, item := range v {
				child, err := visit(item, depth+1, fmt.Sprintf("%s[%d]", path, i))
				if err != nil {
					return nil, err
				}
				out[i] = child
			}
			return out, nil
		case []string:
			out := make([]any, len(v))
			for i, item := range v {
				child, err := visit(item, depth+1, fmt.Sprintf("%s[%d]", path, i))
				if err != nil {
					return nil, err
				}
				out[i] = child
			}
			return out, nil
		default:
			rv := reflect.ValueOf(cur)
			if rv.Kind() == reflect.Func || rv.Kind() == reflect.Chan || rv.Kind() == reflect.UnsafePointer {
				return nil, NewError("NEXOS_STATE_UNSERIALIZABLE", fmt.Sprintf("Unsupported serializable value of type '%T'.", cur), http.StatusUnprocessableEntity, map[string]any{"path": path})
			}
			// Marshal struct/slice types via JSON round-trip and re-validate
			raw, err := json.Marshal(cur)
			if err != nil {
				return nil, NewError("NEXOS_STATE_UNSERIALIZABLE", fmt.Sprintf("Unsupported serializable value of type '%T': %v", cur, err), http.StatusUnprocessableEntity, map[string]any{"path": path})
			}
			var decoded any
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if err := dec.Decode(&decoded); err != nil {
				return nil, NewError("NEXOS_STATE_UNSERIALIZABLE", err.Error(), http.StatusUnprocessableEntity, map[string]any{"path": path})
			}
			nodes-- // do not double-count the wrapper conversion
			return visit(decoded, depth, path)
		}
	}

	normalized, err := visit(value, 0, "$")
	if err != nil {
		return nil, err
	}
	encoded, err := StableJSON(normalized)
	if err != nil {
		return nil, err
	}
	if len(encoded) > limits.MaxStateBytes {
		return nil, NewError("NEXOS_STATE_BUDGET_EXCEEDED", "Serializable data exceeds the configured byte budget.", http.StatusUnprocessableEntity, map[string]any{
			"bytes":         len(encoded),
			"maxStateBytes": limits.MaxStateBytes,
		})
	}
	return normalized, nil
}

// StableJSON returns deterministic, sorted-key, unescaped-HTML JSON matching JavaScript's JSON.stringify(safeData(v)).
func StableJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// SafeJSONScript serializes value into a script-safe JSON string within RenderLimits.
func SafeJSONScript(value any, limits RenderLimits) (string, error) {
	limits = limits.withDefaults()
	normalized, err := SafeData(value, limits)
	if err != nil {
		return "", err
	}
	canonical, err := StableJSON(normalized)
	if err != nil {
		return "", err
	}
	escaped := strings.NewReplacer(
		"<", `\u003c`,
		">", `\u003e`,
		"&", `\u0026`,
		"\u2028", `\u2028`,
		"\u2029", `\u2029`,
	).Replace(canonical)
	if len(escaped) > limits.MaxStateBytes {
		return "", NewError("NEXOS_STATE_BUDGET_EXCEEDED", "Serialized route state exceeds the configured byte budget.", http.StatusUnprocessableEntity, map[string]any{
			"bytes":         len(escaped),
			"maxStateBytes": limits.MaxStateBytes,
		})
	}
	return escaped, nil
}

// SHA256Hex returns the lowercase 64-character hex SHA-256 digest of text.
func SHA256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// SRISHA256 returns the subresource integrity "sha256-<base64>" digest of data.
func SRISHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

// HeadMeta represents a normalized <meta name="..." content="..."> or <meta property="..." content="..."> entry.
type HeadMeta struct {
	Name     string `json:"name,omitempty"`
	Property string `json:"property,omitempty"`
	Content  string `json:"content"`
}

// HeadContribution represents a route or layout head metadata contribution.
type HeadContribution struct {
	Title       string     `json:"title,omitempty"`
	Description string     `json:"description,omitempty"`
	Canonical   string     `json:"canonical,omitempty"`
	Robots      string     `json:"robots,omitempty"`
	Meta        []HeadMeta `json:"meta,omitempty"`
}

// HeadSpec is the normalized, deterministic head specification for a rendered route.
type HeadSpec struct {
	Title     string     `json:"title"`
	Canonical *string    `json:"canonical"`
	Meta      []HeadMeta `json:"meta"`
}

var (
	safeMetaNames    = map[string]bool{"description": true, "robots": true, "viewport": true, "theme-color": true, "color-scheme": true, "referrer": true}
	safeMetaPrefixes = []string{"og:", "twitter:"}
	metaNameFormatRE = regexp.MustCompile(`^[a-z0-9:_-]{2,64}$`)
)

// NormalizeHead merges and validates head contributions from outer-to-inner layouts and the page.
func NormalizeHead(contributions []HeadContribution, limits RenderLimits) (HeadSpec, error) {
	limits = limits.withDefaults()
	title := "NexosJS"
	var description *string
	var canonical *string
	var robots *string

	type keyedMeta struct {
		key  string
		meta HeadMeta
	}
	metaByKey := make(map[string]HeadMeta)

	for _, c := range contributions {
		if c.Title != "" {
			t, err := validateHeadText("title", c.Title, limits.MaxTitleChars)
			if err != nil {
				return HeadSpec{}, err
			}
			title = t
		}
		if c.Description != "" {
			d, err := validateHeadText("description", c.Description, limits.MaxMetaChars)
			if err != nil {
				return HeadSpec{}, err
			}
			description = &d
		}
		if c.Robots != "" {
			r, err := validateHeadText("robots", c.Robots, 128)
			if err != nil {
				return HeadSpec{}, err
			}
			robots = &r
		}
		if c.Canonical != "" {
			can := strings.TrimSpace(c.Canonical)
			if !strings.HasPrefix(can, "/") || strings.HasPrefix(can, "//") || strings.ContainsRune(can, '\\') || hasControlChars(can) {
				return HeadSpec{}, NewError("NEXOS_HEAD_CANONICAL_INVALID", "Canonical head URLs must be normalized origin-relative paths.", http.StatusBadRequest, map[string]any{"canonical": c.Canonical})
			}
			canonical = &can
		}
		for _, m := range c.Meta {
			hasName := strings.TrimSpace(m.Name) != ""
			hasProp := strings.TrimSpace(m.Property) != ""
			if hasName == hasProp {
				return HeadSpec{}, NewError("NEXOS_HEAD_META_INVALID", "Head meta entries require content and either name or property.", http.StatusBadRequest, nil)
			}
			attr := "name"
			rawName := strings.ToLower(strings.TrimSpace(m.Name))
			if hasProp {
				attr = "property"
				rawName = strings.ToLower(strings.TrimSpace(m.Property))
			}
			allowed := safeMetaNames[rawName]
			if !allowed {
				for _, p := range safeMetaPrefixes {
					if strings.HasPrefix(rawName, p) {
						allowed = true
						break
					}
				}
			}
			if !allowed || !metaNameFormatRE.MatchString(rawName) {
				return HeadSpec{}, NewError("NEXOS_HEAD_META_FORBIDDEN", fmt.Sprintf("Forbidden head meta %s '%s'.", attr, rawName), http.StatusBadRequest, map[string]any{attr: rawName})
			}
			content, err := validateHeadText("meta.content", m.Content, limits.MaxMetaChars)
			if err != nil {
				return HeadSpec{}, err
			}
			key := attr + ":" + rawName
			if hasName {
				metaByKey[key] = HeadMeta{Name: rawName, Content: content}
			} else {
				metaByKey[key] = HeadMeta{Property: rawName, Content: content}
			}
		}
	}

	if description != nil {
		metaByKey["name:description"] = HeadMeta{Name: "description", Content: *description}
	}
	if robots != nil {
		metaByKey["name:robots"] = HeadMeta{Name: "robots", Content: *robots}
	}
	if len(metaByKey) > limits.MaxHeadTags {
		return HeadSpec{}, NewError("NEXOS_HEAD_BUDGET_EXCEEDED", "Head metadata exceeds the maximum tag count.", http.StatusBadRequest, map[string]any{"count": len(metaByKey)})
	}

	keys := make([]string, 0, len(metaByKey))
	for k := range metaByKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	sortedMeta := make([]HeadMeta, 0, len(keys))
	for _, k := range keys {
		sortedMeta = append(sortedMeta, metaByKey[k])
	}

	return HeadSpec{
		Title:     title,
		Canonical: canonical,
		Meta:      sortedMeta,
	}, nil
}

func validateHeadText(field, value string, maxChars int) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || len([]rune(trimmed)) > maxChars || hasControlChars(trimmed) {
		return "", NewError("NEXOS_HEAD_TEXT_INVALID", fmt.Sprintf("Invalid head %s value.", field), http.StatusBadRequest, map[string]any{"field": field})
	}
	return trimmed, nil
}

// RenderHeadHTML renders the deterministic HTML tags for a normalized HeadSpec.
func RenderHeadHTML(head HeadSpec) string {
	var b strings.Builder
	b.WriteString(`<meta charset="utf-8">`)
	b.WriteString(`<meta name="viewport" content="width=device-width, initial-scale=1">`)
	b.WriteString(`<title>`)
	b.WriteString(html.EscapeString(head.Title))
	b.WriteString(`</title>`)
	if head.Canonical != nil && *head.Canonical != "" {
		b.WriteString(`<link rel="canonical" href="`)
		b.WriteString(EscapeAttribute(*head.Canonical))
		b.WriteString(`">`)
	}
	for _, item := range head.Meta {
		if item.Name != "" {
			b.WriteString(`<meta name="`)
			b.WriteString(EscapeAttribute(item.Name))
			b.WriteString(`" content="`)
			b.WriteString(EscapeAttribute(item.Content))
			b.WriteString(`">`)
		} else if item.Property != "" {
			b.WriteString(`<meta property="`)
			b.WriteString(EscapeAttribute(item.Property))
			b.WriteString(`" content="`)
			b.WriteString(EscapeAttribute(item.Content))
			b.WriteString(`">`)
		}
	}
	return b.String()
}

// IslandSpec describes a selective island hydration boundary.
type IslandSpec struct {
	ID         string         `json:"id"`
	Module     string         `json:"module"`
	ExportName string         `json:"exportName"`
	Selector   string         `json:"selector"`
	Policy     string         `json:"policy"` // immediate | idle | visible
	Props      map[string]any `json:"props"`
	Assets     []string       `json:"assets"`
}

// ClientRootSpec describes the client root module for a "client" renderMode route.
type ClientRootSpec struct {
	Module     string `json:"module"`
	ExportName string `json:"exportName"`
}

// StateEnvelope is the SHA-256 verified #nexos-state route-state payload embedded in SSR/SSG/Stream/Client HTML and navigation responses.
type StateEnvelope struct {
	V          int                 `json:"v"`
	Kind       string              `json:"kind"`
	BuildID    string              `json:"buildId"`
	RouteID    string              `json:"routeId"`
	Pathname   string              `json:"pathname"`
	Mode       string              `json:"mode"`
	Params     map[string]string   `json:"params"`
	LoaderData any                 `json:"loaderData"`
	Head       HeadSpec            `json:"head"`
	ClientRoot *ClientRootSpec     `json:"clientRoot"`
	Islands    []IslandSpec        `json:"islands"`
	Generation *RecoveryGeneration `json:"generation,omitempty"`
	Hash       string              `json:"hash"`
}

// BuildStateEnvelope constructs and signs a StateEnvelope with a deterministic SHA-256 hash matching BrowserRuntime.verifyStateEnvelope().
func BuildStateEnvelope(env StateEnvelope, limits RenderLimits) (StateEnvelope, string, error) {
	limits = limits.withDefaults()
	env.V = 1
	env.Kind = "nexos.route-state"
	if env.Mode == "" {
		env.Mode = "server"
	}
	if env.Pathname == "" {
		env.Pathname = "/"
	}
	if env.Params == nil {
		env.Params = map[string]string{}
	}
	if env.Islands == nil {
		env.Islands = []IslandSpec{}
	}
	if len(env.Islands) > limits.MaxIslands {
		return StateEnvelope{}, "", NewError("NEXOS_ISLAND_BUDGET_EXCEEDED", "Route islands exceed the configured limit.", http.StatusUnprocessableEntity, map[string]any{"count": len(env.Islands)})
	}
	if env.Head.Title == "" {
		env.Head.Title = "NexosJS"
	}
	if env.Head.Meta == nil {
		env.Head.Meta = []HeadMeta{}
	}

	payloadMap := map[string]any{
		"v":          env.V,
		"kind":       env.Kind,
		"buildId":    env.BuildID,
		"routeId":    env.RouteID,
		"pathname":   env.Pathname,
		"mode":       env.Mode,
		"params":     env.Params,
		"loaderData": env.LoaderData,
		"head":       env.Head,
		"clientRoot": env.ClientRoot,
		"islands":    env.Islands,
	}
	if env.Generation != nil {
		payloadMap["generation"] = env.Generation
	}
	normalized, err := SafeData(payloadMap, limits)
	if err != nil {
		return StateEnvelope{}, "", err
	}
	canonicalPayload, err := StableJSON(normalized)
	if err != nil {
		return StateEnvelope{}, "", err
	}
	env.Hash = SHA256Hex(canonicalPayload)

	withHashMap, ok := normalized.(map[string]any)
	if !ok {
		return StateEnvelope{}, "", NewError("NEXOS_STATE_ENVELOPE_INVALID", "Normalized state envelope must be an object.", http.StatusInternalServerError, nil)
	}
	withHashMap["hash"] = env.Hash
	scriptJSON, err := SafeJSONScript(withHashMap, limits)
	if err != nil {
		return StateEnvelope{}, "", err
	}
	return env, scriptJSON, nil
}
