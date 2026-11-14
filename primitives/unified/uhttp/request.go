package uhttp

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// DefaultMaxJSONBytes is the default maximum size for a JSON request body (1 MiB).
const DefaultMaxJSONBytes int64 = 1 << 20

// InputSource identifies a specific HTTP request input location for explicit precedence lookups.
type InputSource uint8

const (
	// SourcePath reads from route path/host parameters.
	SourcePath InputSource = iota + 1
	// SourceQuery reads from URL query parameters.
	SourceQuery
	// SourceHeader reads from HTTP request headers.
	SourceHeader
	// SourceForm reads from parsed URL-encoded or multipart form fields.
	SourceForm
)

// Validator can be implemented by request payload types to run automatic validation after decoding.
type Validator interface {
	Validate() error
}

// ContextValidator can be implemented by request payload types to run context-aware validation.
type ContextValidator interface {
	ValidateContext(ctx context.Context) error
}

// Normalizer can be implemented by request payload types to normalize/sanitize fields before validation.
type Normalizer interface {
	Normalize()
}

// Param retrieves a named route path or host parameter from r.
// It checks Go 1.22+ r.PathValue(name) first and falls back to rawhttp route context parameters.
func Param(r *http.Request, name string) string {
	if r == nil {
		return ""
	}
	if v := r.PathValue(name); v != "" {
		return v
	}
	ctx := r.Context()
	if rc, ok := ctx.Value(fastRouteCtxKey).(*routeContext); ok {
		if v, found := rc.lookup(name); found {
			return v
		}
	}
	if p, ok := ctx.Value(paramsCtxKey).(Params); ok && p != nil {
		return p[name]
	}
	return ""
}

// ParamOr returns the named route parameter or fallback if empty.
func ParamOr(r *http.Request, name, fallback string) string {
	if v := Param(r, name); v != "" {
		return v
	}
	return fallback
}

// ParamInt parses a named route parameter as an int.
func ParamInt(r *http.Request, name string) (int, error) {
	raw := Param(r, name)
	if raw == "" {
		return 0, fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%w: %q=%q (%v)", ErrParamType, name, raw, err)
	}
	return v, nil
}

// ParamInt64 parses a named route parameter as an int64.
func ParamInt64(r *http.Request, name string) (int64, error) {
	raw := Param(r, name)
	if raw == "" {
		return 0, fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %q=%q (%v)", ErrParamType, name, raw, err)
	}
	return v, nil
}

// ParamUint64 parses a named route parameter as a uint64.
func ParamUint64(r *http.Request, name string) (uint64, error) {
	raw := Param(r, name)
	if raw == "" {
		return 0, fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %q=%q (%v)", ErrParamType, name, raw, err)
	}
	return v, nil
}

// ParamFloat64 parses a named route parameter as a float64.
func ParamFloat64(r *http.Request, name string) (float64, error) {
	raw := Param(r, name)
	if raw == "" {
		return 0, fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %q=%q (%v)", ErrParamType, name, raw, err)
	}
	return v, nil
}

// ParamBool parses a named route parameter as a bool.
func ParamBool(r *http.Request, name string) (bool, error) {
	raw := Param(r, name)
	if raw == "" {
		return false, fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%w: %q=%q (%v)", ErrParamType, name, raw, err)
	}
	return v, nil
}

// ParamUUID validates and returns a canonical lowercase 36-character UUID parameter.
func ParamUUID(r *http.Request, name string) (string, error) {
	raw := Param(r, name)
	if raw == "" {
		return "", fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	if !isUUIDString(raw) {
		return "", fmt.Errorf("%w: %q is not a valid UUID", ErrParamType, name)
	}
	return strings.ToLower(raw), nil
}

func isUUIDString(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// Query returns the first query parameter value for key, or "".
func Query(r *http.Request, key string) string {
	if r == nil || r.URL == nil {
		return ""
	}
	return r.URL.Query().Get(key)
}

// QueryOr returns the first query parameter value for key, or fallback if absent/empty.
func QueryOr(r *http.Request, key, fallback string) string {
	if v := Query(r, key); v != "" {
		return v
	}
	return fallback
}

// QueryValues returns all repeated query parameter values for key in order.
func QueryValues(r *http.Request, key string) []string {
	if r == nil || r.URL == nil {
		return nil
	}
	vals := r.URL.Query()[key]
	if len(vals) == 0 {
		return nil
	}
	out := make([]string, len(vals))
	copy(out, vals)
	return out
}

// QuerySlice returns all query values for key, splitting comma-separated values if splitCommas is true.
func QuerySlice(r *http.Request, key string, splitCommas bool) []string {
	raw := QueryValues(r, key)
	if !splitCommas || len(raw) == 0 {
		return raw
	}
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

// QueryInt parses a query parameter as an int, returning fallback if the parameter is absent.
func QueryInt(r *http.Request, key string, fallback int) (int, error) {
	raw := Query(r, key)
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback, fmt.Errorf("rawhttp: invalid integer query param %q=%q: %w", key, raw, err)
	}
	return v, nil
}

// QueryInt64 parses a query parameter as an int64, returning fallback if absent.
func QueryInt64(r *http.Request, key string, fallback int64) (int64, error) {
	raw := Query(r, key)
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return fallback, fmt.Errorf("rawhttp: invalid int64 query param %q=%q: %w", key, raw, err)
	}
	return v, nil
}

// QueryFloat64 parses a query parameter as a float64, returning fallback if absent.
func QueryFloat64(r *http.Request, key string, fallback float64) (float64, error) {
	raw := Query(r, key)
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback, fmt.Errorf("rawhttp: invalid float64 query param %q=%q: %w", key, raw, err)
	}
	return v, nil
}

// QueryBool parses a query parameter as a bool, returning fallback if absent.
func QueryBool(r *http.Request, key string, fallback bool) (bool, error) {
	raw := Query(r, key)
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback, fmt.Errorf("rawhttp: invalid boolean query param %q=%q: %w", key, raw, err)
	}
	return v, nil
}

// Header returns the first value of an HTTP request header.
func Header(r *http.Request, key string) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get(key))
}

// HeaderValues returns all repeated values of an HTTP request header.
func HeaderValues(r *http.Request, key string) []string {
	if r == nil {
		return nil
	}
	vals := r.Header.Values(key)
	if len(vals) == 0 {
		return nil
	}
	out := make([]string, len(vals))
	copy(out, vals)
	return out
}

// BearerToken extracts a Bearer token from the Authorization header, if present.
func BearerToken(r *http.Request) (string, bool) {
	auth := Header(r, "Authorization")
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		return "", false
	}
	tok := strings.TrimSpace(auth[7:])
	return tok, tok != ""
}

// CookieValue returns the value of a named request cookie, or ("", false) if not present.
func CookieValue(r *http.Request, name string) (string, bool) {
	if r == nil {
		return "", false
	}
	ck, err := r.Cookie(name)
	if err != nil || ck == nil {
		return "", false
	}
	return ck.Value, true
}

// LookupInput resolves key across the explicitly ordered InputSources, returning
// the value, the winning InputSource, and true on the first non-empty match.
// This avoids silent input overwrites and enforces explicit source precedence.
func LookupInput(r *http.Request, key string, sources ...InputSource) (string, InputSource, bool) {
	if r == nil {
		return "", 0, false
	}
	for _, src := range sources {
		switch src {
		case SourcePath:
			if v := Param(r, key); v != "" {
				return v, SourcePath, true
			}
		case SourceQuery:
			if v := Query(r, key); v != "" {
				return v, SourceQuery, true
			}
		case SourceHeader:
			if v := Header(r, key); v != "" {
				return v, SourceHeader, true
			}
		case SourceForm:
			if r.PostForm != nil {
				if v := r.PostForm.Get(key); v != "" {
					return v, SourceForm, true
				}
			}
		}
	}
	return "", 0, false
}

// JSONErrorKind classifies structured JSON decoding errors for deterministic HTTP responses.
type JSONErrorKind string

const (
	JSONErrSyntax           JSONErrorKind = "syntax_error"
	JSONErrTypeMismatch     JSONErrorKind = "type_mismatch"
	JSONErrUnknownField     JSONErrorKind = "unknown_field"
	JSONErrEmptyBody        JSONErrorKind = "empty_body"
	JSONErrTooLarge         JSONErrorKind = "body_too_large"
	JSONErrTrailingData     JSONErrorKind = "trailing_data"
	JSONErrUnsupportedMedia JSONErrorKind = "unsupported_media_type"
	JSONErrValidation       JSONErrorKind = "validation_failed"
)

// JSONError provides structured diagnostic metadata for a failed JSON request decode.
type JSONError struct {
	Kind   JSONErrorKind `json:"kind"`
	Field  string        `json:"field,omitempty"`
	Offset int64         `json:"offset,omitempty"`
	Status int           `json:"status"`
	Detail string        `json:"detail"`
	Cause  error         `json:"-"`
}

func (e *JSONError) Error() string {
	if e.Field != "" {
		return fmt.Sprintf("rawhttp: %s on field %q: %s", e.Kind, e.Field, e.Detail)
	}
	return fmt.Sprintf("rawhttp: %s: %s", e.Kind, e.Detail)
}

func (e *JSONError) Unwrap() error {
	return e.Cause
}

// JSONDecodeOptions configures strict JSON decoding behavior.
type JSONDecodeOptions struct {
	MaxBytes            int64
	AllowUnknownFields  bool
	RequireJSONMedia    bool
	UseNumber           bool
	DisableAutoValidate bool
}

// JSONDecodeOption mutates JSONDecodeOptions.
type JSONDecodeOption func(*JSONDecodeOptions)

// WithMaxJSONBytes sets the maximum allowed JSON body size in bytes (enforced before reading).
func WithMaxJSONBytes(maxBytes int64) JSONDecodeOption {
	return func(o *JSONDecodeOptions) { o.MaxBytes = maxBytes }
}

// WithAllowUnknownFields permits unknown JSON object keys instead of rejecting them.
func WithAllowUnknownFields() JSONDecodeOption {
	return func(o *JSONDecodeOptions) { o.AllowUnknownFields = true }
}

// WithRequireContentType enforces that the request Content-Type is application/json (or +json).
func WithRequireContentType(require bool) JSONDecodeOption {
	return func(o *JSONDecodeOptions) { o.RequireJSONMedia = require }
}

// WithUseNumber configures the JSON decoder to unmarshal numbers into json.Number instead of float64.
func WithUseNumber() JSONDecodeOption {
	return func(o *JSONDecodeOptions) { o.UseNumber = true }
}

// DecodeJSON decodes a JSON request body into a value of type T with strict defaults:
//   - Enforces MaxBytes (default 1 MiB) before buffering via http.MaxBytesReader
//   - Disallows unknown fields by default
//   - Rejects empty bodies and trailing JSON values/tokens after the root object
//   - Automatically calls Normalize() and Validate() / ValidateContext(ctx) if T implements them
func DecodeJSON[T any](w http.ResponseWriter, r *http.Request, opts ...JSONDecodeOption) (T, error) {
	var zero T
	var dst T
	if err := BindJSON(w, r, &dst, opts...); err != nil {
		return zero, err
	}
	return dst, nil
}

// BindJSON decodes a JSON request body into dst (which must be a non-nil pointer).
func BindJSON(w http.ResponseWriter, r *http.Request, dst any, opts ...JSONDecodeOption) error {
	cfg := JSONDecodeOptions{
		MaxBytes:           DefaultMaxJSONBytes,
		AllowUnknownFields: false,
		RequireJSONMedia:   false,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return &JSONError{
			Kind:   JSONErrEmptyBody,
			Status: http.StatusBadRequest,
			Detail: "request body must not be empty",
			Cause:  ErrEmptyBody,
		}
	}

	if cfg.RequireJSONMedia {
		ct := r.Header.Get("Content-Type")
		if !isJSONMediaType(ct) {
			return &JSONError{
				Kind:   JSONErrUnsupportedMedia,
				Status: http.StatusUnsupportedMediaType,
				Detail: fmt.Sprintf("expected application/json Content-Type, got %q", ct),
				Cause:  ErrUnsupportedMedia,
			}
		}
	}

	bodyReader := r.Body
	if cfg.MaxBytes > 0 {
		if r.ContentLength > cfg.MaxBytes {
			return &JSONError{
				Kind:   JSONErrTooLarge,
				Status: http.StatusRequestEntityTooLarge,
				Detail: fmt.Sprintf("request body exceeds limit of %d bytes", cfg.MaxBytes),
				Cause:  ErrBodyTooLarge,
			}
		}
		bodyReader = http.MaxBytesReader(w, r.Body, cfg.MaxBytes)
	}

	dec := json.NewDecoder(bodyReader)
	if !cfg.AllowUnknownFields {
		dec.DisallowUnknownFields()
	}
	if cfg.UseNumber {
		dec.UseNumber()
	}

	if err := dec.Decode(dst); err != nil {
		return classifyJSONDecodeError(err, cfg.MaxBytes)
	}

	// Ensure there is no second JSON value or trailing garbage after the root JSON value.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return &JSONError{
				Kind:   JSONErrTrailingData,
				Status: http.StatusBadRequest,
				Detail: "request body must contain only a single JSON value",
				Cause:  ErrTrailingJSON,
			}
		}
		return &JSONError{
			Kind:   JSONErrTrailingData,
			Status: http.StatusBadRequest,
			Detail: fmt.Sprintf("trailing characters after root JSON value: %v", err),
			Cause:  ErrTrailingJSON,
		}
	}

	if norm, ok := dst.(Normalizer); ok {
		norm.Normalize()
	}

	if !cfg.DisableAutoValidate {
		if cv, ok := dst.(ContextValidator); ok {
			if err := cv.ValidateContext(r.Context()); err != nil {
				return &JSONError{
					Kind:   JSONErrValidation,
					Status: http.StatusUnprocessableEntity,
					Detail: err.Error(),
					Cause:  err,
				}
			}
		} else if v, ok := dst.(Validator); ok {
			if err := v.Validate(); err != nil {
				return &JSONError{
					Kind:   JSONErrValidation,
					Status: http.StatusUnprocessableEntity,
					Detail: err.Error(),
					Cause:  err,
				}
			}
		}
	}

	return nil
}

func classifyJSONDecodeError(err error, maxBytes int64) error {
	if errors.Is(err, io.EOF) {
		return &JSONError{
			Kind:   JSONErrEmptyBody,
			Status: http.StatusBadRequest,
			Detail: "request body must not be empty",
			Cause:  ErrEmptyBody,
		}
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return &JSONError{
			Kind:   JSONErrTooLarge,
			Status: http.StatusRequestEntityTooLarge,
			Detail: fmt.Sprintf("request body exceeds maximum size of %d bytes", maxBytes),
			Cause:  ErrBodyTooLarge,
		}
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return &JSONError{
			Kind:   JSONErrSyntax,
			Offset: syntaxErr.Offset,
			Status: http.StatusBadRequest,
			Detail: fmt.Sprintf("malformed JSON syntax at byte offset %d", syntaxErr.Offset),
			Cause:  err,
		}
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return &JSONError{
			Kind:   JSONErrSyntax,
			Status: http.StatusBadRequest,
			Detail: "unexpected end of JSON input",
			Cause:  err,
		}
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return &JSONError{
			Kind:   JSONErrTypeMismatch,
			Field:  typeErr.Field,
			Offset: typeErr.Offset,
			Status: http.StatusBadRequest,
			Detail: fmt.Sprintf("field %q expects type %s, got %s", typeErr.Field, typeErr.Type.String(), typeErr.Value),
			Cause:  err,
		}
	}
	msg := err.Error()
	if strings.HasPrefix(msg, "json: unknown field ") {
		fieldName := strings.Trim(strings.TrimPrefix(msg, "json: unknown field "), `"`)
		return &JSONError{
			Kind:   JSONErrUnknownField,
			Field:  fieldName,
			Status: http.StatusBadRequest,
			Detail: fmt.Sprintf("unknown field %q is not permitted", fieldName),
			Cause:  err,
		}
	}
	return &JSONError{
		Kind:   JSONErrSyntax,
		Status: http.StatusBadRequest,
		Detail: msg,
		Cause:  err,
	}
}

func isJSONMediaType(ct string) bool {
	if strings.TrimSpace(ct) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	mediaType = strings.ToLower(mediaType)
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

// ParseFormValues parses an application/x-www-form-urlencoded request body after
// enforcing maxBytes (defaults to 1 MiB if <= 0), returning the parsed post form values.
func ParseFormValues(w http.ResponseWriter, r *http.Request, maxBytes int64) (url.Values, error) {
	if r == nil {
		return nil, ErrEmptyBody
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxJSONBytes
	}
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	}
	if err := r.ParseForm(); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, fmt.Errorf("%w: %v", ErrBodyTooLarge, err)
		}
		return nil, err
	}
	return r.PostForm, nil
}

// ReadText reads a plain-text request body up to maxBytes (enforced before buffering).
func ReadText(w http.ResponseWriter, r *http.Request, maxBytes int64) (string, error) {
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return "", nil
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxJSONBytes
	}
	reader := http.MaxBytesReader(w, r.Body, maxBytes)
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return "", fmt.Errorf("%w: %v", ErrBodyTooLarge, err)
		}
		return "", err
	}
	return string(data), nil
}

// StreamBody returns a size-bounded io.ReadCloser for streaming large request bodies
// incrementally without buffering the entire payload in memory.
func StreamBody(w http.ResponseWriter, r *http.Request, maxBytes int64) io.ReadCloser {
	if r == nil || r.Body == nil {
		return http.NoBody
	}
	if maxBytes > 0 {
		return http.MaxBytesReader(w, r.Body, maxBytes)
	}
	return r.Body
}

var requestGzipReaderPool sync.Pool

func acquireGzipReader(r io.Reader) (*gzip.Reader, error) {
	if pooled := requestGzipReaderPool.Get(); pooled != nil {
		gz := pooled.(*gzip.Reader)
		if err := gz.Reset(r); err != nil {
			requestGzipReaderPool.Put(gz)
			return nil, err
		}
		return gz, nil
	}
	return gzip.NewReader(r)
}

func releaseGzipReader(gz *gzip.Reader) {
	if gz == nil {
		return
	}
	requestGzipReaderPool.Put(gz)
}

// DecompressRequestMiddleware transparently decompresses Content-Encoding: gzip request bodies
// while strictly bounding both the compressed wire size (maxCompressedBytes) and the
// decompressed stream size (maxDecompressedBytes) to defend against zip-bomb attacks.
func DecompressRequestMiddleware(maxCompressedBytes, maxDecompressedBytes int64) Middleware {
	if maxCompressedBytes <= 0 {
		maxCompressedBytes = 4 << 20 // 4 MiB wire ceiling
	}
	if maxDecompressedBytes <= 0 {
		maxDecompressedBytes = 16 << 20 // 16 MiB decompressed ceiling
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
			if enc == "" || enc == "identity" {
				next.ServeHTTP(w, r)
				return
			}
			if enc != "gzip" {
				_ = WriteProblem(w, r, ProblemDetails{
					Status: http.StatusUnsupportedMediaType,
					Title:  "Unsupported Content-Encoding",
					Detail: fmt.Sprintf("Content-Encoding %q is not supported", enc),
				})
				return
			}

			boundedWire := http.MaxBytesReader(w, r.Body, maxCompressedBytes)
			gz, err := acquireGzipReader(boundedWire)
			if err != nil {
				_ = boundedWire.Close()
				_ = WriteProblem(w, r, ProblemDetails{
					Status: http.StatusBadRequest,
					Title:  "Bad Request",
					Detail: "Malformed gzip request stream",
				})
				return
			}

			bdr := &boundedDecompressReader{
				gz:        gz,
				wire:      boundedWire,
				remaining: maxDecompressedBytes,
				maxLimit:  maxDecompressedBytes,
			}
			RegisterRequestCleanup(r, bdr.Close)

			r2 := new(http.Request)
			*r2 = *r
			r2.Header = r.Header.Clone()
			r2.Header.Del("Content-Encoding")
			r2.Header.Del("Content-Length")
			r2.ContentLength = -1
			r2.Body = bdr
			next.ServeHTTP(w, r2)
		})
	}
}

type boundedDecompressReader struct {
	mu        sync.Mutex
	gz        *gzip.Reader
	wire      io.ReadCloser
	remaining int64
	maxLimit  int64
	closed    bool
}

func (b *boundedDecompressReader) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.gz == nil {
		return 0, io.EOF
	}
	if b.remaining <= 0 {
		// Peek 1 byte to see if the stream is at EOF or exceeds maxDecompressedBytes.
		var scratch [1]byte
		n, err := b.gz.Read(scratch[:])
		if n > 0 {
			return 0, fmt.Errorf("%w: decompressed payload exceeds %d bytes", ErrBodyTooLarge, b.maxLimit)
		}
		return 0, err
	}
	if int64(len(p)) > b.remaining+1 {
		p = p[:b.remaining+1]
	}
	n, err := b.gz.Read(p)
	if int64(n) > b.remaining {
		return int(b.remaining), fmt.Errorf("%w: decompressed payload exceeds %d bytes", ErrBodyTooLarge, b.maxLimit)
	}
	b.remaining -= int64(n)
	return n, err
}

func (b *boundedDecompressReader) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	gz := b.gz
	b.gz = nil
	wire := b.wire
	b.mu.Unlock()

	var err1 error
	if gz != nil {
		err1 = gz.Close()
		releaseGzipReader(gz)
	}
	err2 := wire.Close()
	return errors.Join(err1, err2)
}
