package helpers

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	// ErrPathTraversal is returned by SafeJoinPath when a relative path escapes baseDir.
	ErrPathTraversal = errors.New("helpers: path traversal escapes base directory")
	// ErrInvalidPath is returned when a path contains NUL bytes or invalid syntax.
	ErrInvalidPath = errors.New("helpers: invalid path")
)

var defaultSensitiveQueryKeys = map[string]struct{}{
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"api_key":       {},
	"apikey":        {},
	"key":           {},
	"secret":        {},
	"password":      {},
	"passwd":        {},
	"sig":           {},
	"signature":     {},
}

// URLBuilder provides fluent, mutation-safe construction and redaction of URLs and query parameters.
type URLBuilder struct {
	u     *url.URL
	query url.Values
}

// ParseURLBuilder parses rawURL into a URLBuilder.
func ParseURLBuilder(rawURL string) (*URLBuilder, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, err
	}
	return &URLBuilder{
		u:     parsed,
		query: parsed.Query(),
	}, nil
}

// WithScheme sets the URL scheme (e.g., "https").
func (b *URLBuilder) WithScheme(scheme string) *URLBuilder {
	b.u.Scheme = strings.ToLower(strings.TrimSpace(scheme))
	return b
}

// WithHost sets the URL host (and optional port).
func (b *URLBuilder) WithHost(host string) *URLBuilder {
	b.u.Host = strings.TrimSpace(host)
	return b
}

// WithPath sets the URL path.
func (b *URLBuilder) WithPath(p string) *URLBuilder {
	b.u.Path = p
	return b
}

// JoinPath appends path segments cleanly to the URL path.
func (b *URLBuilder) JoinPath(segments ...string) *URLBuilder {
	all := append([]string{b.u.Path}, segments...)
	joined := path.Join(all...)
	if !strings.HasPrefix(joined, "/") {
		joined = "/" + joined
	}
	b.u.Path = joined
	return b
}

// SetQuery sets key=value in the URL query parameters, replacing any existing values for key.
func (b *URLBuilder) SetQuery(key, value string) *URLBuilder {
	b.query.Set(key, value)
	return b
}

// AddQuery appends key=value to the URL query parameters.
func (b *URLBuilder) AddQuery(key, value string) *URLBuilder {
	b.query.Add(key, value)
	return b
}

// SetQueryInt sets an integer query parameter.
func (b *URLBuilder) SetQueryInt(key string, value int64) *URLBuilder {
	b.query.Set(key, strconv.FormatInt(value, 10))
	return b
}

// DelQuery removes key from the URL query parameters.
func (b *URLBuilder) DelQuery(key string) *URLBuilder {
	b.query.Del(key)
	return b
}

// Build returns a cloned *url.URL with encoded query parameters applied.
func (b *URLBuilder) Build() *url.URL {
	clone := *b.u
	clone.RawQuery = b.query.Encode()
	return &clone
}

// String returns the canonical string representation of the built URL.
func (b *URLBuilder) String() string {
	return b.Build().String()
}

// RedactedString returns the URL string with userinfo credentials and sensitive query
// parameters (such as token, secret, api_key, password, signature) replaced by "[REDACTED]".
func (b *URLBuilder) RedactedString() string {
	clone := *b.u
	if clone.User != nil {
		clone.User = url.UserPassword(clone.User.Username(), "REDACTED")
	}
	redactedQ := make(url.Values, len(b.query))
	for k, vals := range b.query {
		if _, sensitive := defaultSensitiveQueryKeys[strings.ToLower(k)]; sensitive {
			redactedQ[k] = []string{"[REDACTED]"}
		} else {
			cp := make([]string, len(vals))
			copy(cp, vals)
			redactedQ[k] = cp
		}
	}
	clone.RawQuery = redactedQ.Encode()
	return clone.String()
}

// NormalizeURL canonicalizes rawURL by lowercasing scheme/host, stripping default ports (:80 for http, :443 for https),
// cleaning the path, and sorting query parameters deterministically.
func NormalizeURL(rawURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", err
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	if (parsed.Scheme == "http" && strings.HasSuffix(parsed.Host, ":80")) ||
		(parsed.Scheme == "https" && strings.HasSuffix(parsed.Host, ":443")) {
		if idx := strings.LastIndexByte(parsed.Host, ':'); idx >= 0 {
			parsed.Host = parsed.Host[:idx]
		}
	}
	if parsed.Path != "" {
		cleaned := path.Clean(parsed.Path)
		if cleaned == "." {
			cleaned = "/"
		}
		parsed.Path = cleaned
	}
	parsed.RawQuery = parsed.Query().Encode()
	return parsed.String(), nil
}

// SafeJoinPath joins elems onto baseDir and verifies that the resulting lexical path remains
// strictly inside baseDir, rejecting "..", NUL bytes, or volume-escaping segments with ErrPathTraversal.
func SafeJoinPath(baseDir string, elems ...string) (string, error) {
	if strings.TrimSpace(baseDir) == "" || strings.IndexByte(baseDir, 0) >= 0 {
		return "", ErrInvalidPath
	}
	cleanBase := filepath.Clean(baseDir)
	parts := make([]string, 0, len(elems)+1)
	parts = append(parts, cleanBase)
	for _, e := range elems {
		if strings.IndexByte(e, 0) >= 0 {
			return "", ErrInvalidPath
		}
		parts = append(parts, e)
	}
	joined := filepath.Clean(filepath.Join(parts...))
	rel, err := filepath.Rel(cleanBase, joined)
	if err != nil {
		return "", ErrPathTraversal
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", ErrPathTraversal
	}
	return joined, nil
}

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// SanitizeFilename produces a safe single-segment filename by replacing path separators,
// control characters, and reserved characters (`<>:"/\|?*`), trimming leading/trailing dots and spaces,
// and guarding against Windows reserved device names.
func SanitizeFilename(name string, replacement rune) string {
	if replacement == 0 {
		replacement = '_'
	}
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteRune(replacement)
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.Trim(b.String(), ". ")
	if cleaned == "" {
		return "unnamed"
	}
	stem := cleaned
	if dot := strings.IndexByte(cleaned, '.'); dot >= 0 {
		stem = cleaned[:dot]
	}
	if _, reserved := windowsReservedNames[strings.ToUpper(stem)]; reserved {
		cleaned = string(replacement) + cleaned
	}
	if len(cleaned) > 255 {
		cleaned = string([]rune(cleaned)[:255])
	}
	return cleaned
}

// Base64URLEncode encodes data using URL-safe unpadded Base64 (RFC 4648 Section 5).
func Base64URLEncode(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}

// Base64URLDecode decodes URL-safe Base64 (accepting both unpadded and padded inputs).
func Base64URLDecode(s string) ([]byte, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "=")
	return base64.RawURLEncoding.DecodeString(s)
}

// ConstantTimeEqualString compares two strings in constant time with respect to their contents.
func ConstantTimeEqualString(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// MaskEmail masks the local part of an email address for safe display/logging
// (e.g., "alice.smith@example.com" -> "a***h@example.com").
func MaskEmail(email string) string {
	local, domain, ok := strings.Cut(strings.TrimSpace(email), "@")
	if !ok || local == "" || domain == "" {
		return "****"
	}
	runes := []rune(local)
	if len(runes) <= 2 {
		return string(runes[0]) + "***@" + domain
	}
	return string(runes[0]) + "***" + string(runes[len(runes)-1]) + "@" + domain
}

// RecoveredError wraps a recovered panic value as an error.
type RecoveredError struct {
	Value any
}

func (e *RecoveredError) Error() string {
	return fmt.Sprintf("helpers: recovered panic: %v", e.Value)
}

// SafeRun executes fn and converts any panic into a *RecoveredError.
func SafeRun(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &RecoveredError{Value: r}
		}
	}()
	return fn()
}

// SafeRunValue executes fn and converts any panic into a *RecoveredError while returning the zero value of T.
func SafeRunValue[T any](fn func() (T, error)) (val T, err error) {
	defer func() {
		if r := recover(); r != nil {
			var zero T
			val = zero
			err = &RecoveredError{Value: r}
		}
	}()
	return fn()
}

// ErrorList aggregates multiple errors safely and implements standard error and Unwrap() []error contracts.
type ErrorList struct {
	mu   sync.Mutex
	errs []error
}

// Add appends non-nil errors to the ErrorList.
func (el *ErrorList) Add(errs ...error) {
	el.mu.Lock()
	defer el.mu.Unlock()
	for _, err := range errs {
		if err != nil {
			el.errs = append(el.errs, err)
		}
	}
}

// Len returns the number of collected errors.
func (el *ErrorList) Len() int {
	el.mu.Lock()
	defer el.mu.Unlock()
	return len(el.errs)
}

// Err returns nil if no errors were added, the single error if only one was added,
// or a joined error supporting errors.Is and errors.As.
func (el *ErrorList) Err() error {
	el.mu.Lock()
	defer el.mu.Unlock()
	if len(el.errs) == 0 {
		return nil
	}
	return errors.Join(slices.Clone(el.errs)...)
}

// CloserGroup manages a stack of io.Closer or cleanup functions and closes them in LIFO order.
type CloserGroup struct {
	mu      sync.Mutex
	closers []func() error
}

// Add registers an io.Closer to be closed when Close is called.
func (cg *CloserGroup) Add(c io.Closer) {
	if c == nil {
		return
	}
	cg.AddFunc(c.Close)
}

// AddFunc registers a cleanup function to be invoked in LIFO order when Close is called.
func (cg *CloserGroup) AddFunc(fn func() error) {
	if fn == nil {
		return
	}
	cg.mu.Lock()
	cg.closers = append(cg.closers, fn)
	cg.mu.Unlock()
}

// Close invokes all registered cleanup functions in reverse registration (LIFO) order and joins any errors.
func (cg *CloserGroup) Close() error {
	cg.mu.Lock()
	fns := cg.closers
	cg.closers = nil
	cg.mu.Unlock()

	var errs []error
	for i := len(fns) - 1; i >= 0; i-- {
		if err := fns[i](); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// BackoffConfig configures RetryWithBackoff.
type BackoffConfig struct {
	MaxAttempts  int
	BaseDelay    time.Duration
	MaxDelay     time.Duration
	Multiplier   float64
	JitterFactor float64
	RetryIf      func(error) bool
}

// RetryWithBackoff executes fn up to cfg.MaxAttempts times with exponential backoff,
// cryptographic jitter, and context cancellation semantics.
func RetryWithBackoff[T any](ctx context.Context, cfg BackoffConfig, fn func(ctx context.Context, attempt int) (T, error)) (T, error) {
	var zero T
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 3
	}
	if cfg.BaseDelay <= 0 {
		cfg.BaseDelay = 10 * time.Millisecond
	}
	if cfg.MaxDelay <= 0 {
		cfg.MaxDelay = 2 * time.Second
	}
	if cfg.Multiplier <= 1.0 {
		cfg.Multiplier = 2.0
	}
	if cfg.JitterFactor < 0 {
		cfg.JitterFactor = 0
	} else if cfg.JitterFactor > 1.0 {
		cfg.JitterFactor = 1.0
	}

	var lastErr error
	delay := cfg.BaseDelay
	for attempt := 1; attempt <= cfg.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		res, err := fn(ctx, attempt)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if cfg.RetryIf != nil && !cfg.RetryIf(err) {
			return zero, err
		}
		if attempt == cfg.MaxAttempts {
			break
		}
		sleepDur := delay
		if cfg.JitterFactor > 0 {
			var b [8]byte
			if _, rerr := rand.Read(b[:]); rerr == nil {
				unit := float64(binary.LittleEndian.Uint64(b[:])) / float64(^uint64(0))
				jitter := (unit*2.0 - 1.0) * cfg.JitterFactor * float64(sleepDur)
				sleepDur = time.Duration(float64(sleepDur) + jitter)
				if sleepDur < 0 {
					sleepDur = 0
				}
			}
		}
		timer := time.NewTimer(sleepDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, ctx.Err()
		case <-timer.C:
		}
		nextDelay := time.Duration(float64(delay) * cfg.Multiplier)
		if nextDelay > cfg.MaxDelay {
			nextDelay = cfg.MaxDelay
		}
		delay = nextDelay
	}
	return zero, lastErr
}
