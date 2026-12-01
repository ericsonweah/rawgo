package rawhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	// OpenAPIVersion31 is the canonical OpenAPI Specification version emitted by ContractRegistry.
	OpenAPIVersion31 = "3.1.0"
	// JSONSchemaDialect202012 is the canonical JSON Schema dialect used in OpenAPI 3.1 documents.
	JSONSchemaDialect202012 = "https://json-schema.org/draft/2020-12/schema"
)

// NoContentOutput is the sentinel output type for typed HTTP handlers that return 204 No Content.
type NoContentOutput struct{}

// ProblemCarrier can be implemented by domain errors to project directly into RFC 9457 ProblemDetails.
type ProblemCarrier interface {
	Problem() ProblemDetails
}

// TypedHandlerFunc is a strongly typed synchronous Go handler backed by Go's net/http concurrency model.
type TypedHandlerFunc[In, Out any] func(ctx context.Context, in In) (Out, error)

// ServerEntry describes an OpenAPI 3.1 target server URL.
type ServerEntry struct {
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
}

// SecurityScheme describes an OpenAPI 3.1 authentication scheme under components.securitySchemes.
type SecurityScheme struct {
	Type         string `json:"type"`                   // "http", "apiKey", "oauth2", "openIdConnect"
	Scheme       string `json:"scheme,omitempty"`       // e.g. "bearer"
	BearerFormat string `json:"bearerFormat,omitempty"` // e.g. "JWT"
	Name         string `json:"name,omitempty"`         // header/query/cookie parameter name for apiKey
	In           string `json:"in,omitempty"`           // "header", "query", "cookie"
	Description  string `json:"description,omitempty"`
}

// ContractConfig configures an OpenAPI 3.1 ContractRegistry and default typed handler limits.
type ContractConfig struct {
	Title               string                    `json:"title"`
	Version             string                    `json:"version"`
	Description         string                    `json:"description,omitempty"`
	Servers             []ServerEntry             `json:"servers,omitempty"`
	SecuritySchemes     map[string]SecurityScheme `json:"security_schemes,omitempty"`
	DefaultMaxBodyBytes int64                     `json:"default_max_body_bytes,omitempty"`
	AllowUnknownFields  bool                      `json:"allow_unknown_fields,omitempty"`
}

// OperationSpec defines metadata and transport rules for a single typed HTTP endpoint.
type OperationSpec struct {
	OperationID        string                `json:"operation_id,omitempty"`
	Method             string                `json:"method"`
	Pattern            string                `json:"pattern"`
	Summary            string                `json:"summary,omitempty"`
	Description        string                `json:"description,omitempty"`
	Tags               []string              `json:"tags,omitempty"`
	SuccessStatus      int                   `json:"success_status,omitempty"`
	Deprecated         bool                  `json:"deprecated,omitempty"`
	Security           []map[string][]string `json:"security,omitempty"`
	MaxBodyBytes       int64                 `json:"max_body_bytes,omitempty"`
	AllowUnknownFields *bool                 `json:"allow_unknown_fields,omitempty"`
}

// JSONSchema represents a JSON Schema Draft 2020-12 / OpenAPI 3.1 Schema Object.
type JSONSchema struct {
	Ref                  string                 `json:"$ref,omitempty"`
	Type                 any                    `json:"type,omitempty"` // string or []string (e.g. ["string", "null"])
	Format               string                 `json:"format,omitempty"`
	ContentEncoding      string                 `json:"contentEncoding,omitempty"`
	Title                string                 `json:"title,omitempty"`
	Description          string                 `json:"description,omitempty"`
	Default              any                    `json:"default,omitempty"`
	Example              any                    `json:"example,omitempty"`
	Enum                 []any                  `json:"enum,omitempty"`
	Pattern              string                 `json:"pattern,omitempty"`
	Minimum              *float64               `json:"minimum,omitempty"`
	Maximum              *float64               `json:"maximum,omitempty"`
	MinLength            *int                   `json:"minLength,omitempty"`
	MaxLength            *int                   `json:"maxLength,omitempty"`
	MinItems             *int                   `json:"minItems,omitempty"`
	MaxItems             *int                   `json:"maxItems,omitempty"`
	Properties           map[string]*JSONSchema `json:"properties,omitempty"`
	Required             []string               `json:"required,omitempty"`
	Items                *JSONSchema            `json:"items,omitempty"`
	AdditionalProperties any                    `json:"additionalProperties,omitempty"` // bool or *JSONSchema
	OneOf                []*JSONSchema          `json:"oneOf,omitempty"`
	Deprecated           bool                   `json:"deprecated,omitempty"`
}

// OpenAPIParameter represents an OpenAPI 3.1 Parameter Object (path, query, header, cookie).
type OpenAPIParameter struct {
	Name        string      `json:"name"`
	In          string      `json:"in"`
	Description string      `json:"description,omitempty"`
	Required    bool        `json:"required,omitempty"`
	Deprecated  bool        `json:"deprecated,omitempty"`
	Schema      *JSONSchema `json:"schema"`
}

// OpenAPIMediaType represents a media-type schema entry in requestBody or responses.
type OpenAPIMediaType struct {
	Schema *JSONSchema `json:"schema,omitempty"`
}

// OpenAPIRequestBody represents an OpenAPI 3.1 Request Body Object.
type OpenAPIRequestBody struct {
	Description string                      `json:"description,omitempty"`
	Required    bool                        `json:"required,omitempty"`
	Content     map[string]OpenAPIMediaType `json:"content"`
}

// OpenAPIHeader describes a typed HTTP response header in an OpenAPI 3.1 Response Object.
type OpenAPIHeader struct {
	Description string      `json:"description,omitempty"`
	Schema      *JSONSchema `json:"schema"`
}

// OpenAPIResponse represents an OpenAPI 3.1 Response Object.
type OpenAPIResponse struct {
	Description string                      `json:"description"`
	Headers     map[string]OpenAPIHeader    `json:"headers,omitempty"`
	Content     map[string]OpenAPIMediaType `json:"content,omitempty"`
}

// OpenAPIOperation represents an OpenAPI 3.1 Operation Object.
type OpenAPIOperation struct {
	OperationID string                     `json:"operationId"`
	Summary     string                     `json:"summary,omitempty"`
	Description string                     `json:"description,omitempty"`
	Tags        []string                   `json:"tags,omitempty"`
	Deprecated  bool                       `json:"deprecated,omitempty"`
	Security    []map[string][]string      `json:"security,omitempty"`
	Parameters  []OpenAPIParameter         `json:"parameters,omitempty"`
	RequestBody *OpenAPIRequestBody        `json:"requestBody,omitempty"`
	Responses   map[string]OpenAPIResponse `json:"responses"`
}

// OpenAPIInfo represents the top-level info block of an OpenAPI 3.1 Document.
type OpenAPIInfo struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

// OpenAPIComponents holds reusable schemas and security schemes.
type OpenAPIComponents struct {
	Schemas         map[string]*JSONSchema    `json:"schemas,omitempty"`
	SecuritySchemes map[string]SecurityScheme `json:"securitySchemes,omitempty"`
}

// OpenAPIDocument is a complete OpenAPI 3.1.0 + JSON Schema 2020-12 document.
type OpenAPIDocument struct {
	OpenAPI           string                          `json:"openapi"`
	JSONSchemaDialect string                          `json:"jsonSchemaDialect"`
	Info              OpenAPIInfo                     `json:"info"`
	Servers           []ServerEntry                   `json:"servers,omitempty"`
	Paths             map[string]map[string]*OpenAPIOperation `json:"paths"`
	Components        OpenAPIComponents               `json:"components,omitempty"`
}

// OperationSummary summarizes a registered typed contract operation for introspection.
type OperationSummary struct {
	OperationID   string   `json:"operation_id"`
	Method        string   `json:"method"`
	Pattern       string   `json:"pattern"`
	OpenAPIPath   string   `json:"openapi_path"`
	Summary       string   `json:"summary,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	SuccessStatus int      `json:"success_status"`
}

type registeredContractOp struct {
	spec       OperationSpec
	openAPIPath string
	op         *OpenAPIOperation
	inputType  reflect.Type
	outputType reflect.Type
}

type compiledSpecSnapshot struct {
	doc      *OpenAPIDocument
	rawJSON  []byte
	etag     string
	builtAt  time.Time
	mcpTools []MCPToolDefinition
}

// ContractRegistry stores typed HTTP route contracts and serves AOT-compiled OpenAPI 3.1 documents.
// Read-heavy spec/tool queries run lock-free over an immutable atomic snapshot.
type ContractRegistry struct {
	mu      sync.RWMutex
	cfg     ContractConfig
	ops     []registeredContractOp
	schemas map[string]*JSONSchema
	typeMap map[reflect.Type]string
	snap    atomic.Pointer[compiledSpecSnapshot]
}

// NewContractRegistry constructs a new ContractRegistry with safe defaults.
func NewContractRegistry(cfg ContractConfig) *ContractRegistry {
	if strings.TrimSpace(cfg.Title) == "" {
		cfg.Title = "RawGo HTTP API"
	}
	if strings.TrimSpace(cfg.Version) == "" {
		cfg.Version = "1.0.0"
	}
	if cfg.DefaultMaxBodyBytes <= 0 {
		cfg.DefaultMaxBodyBytes = DefaultMaxJSONBytes
	}
	reg := &ContractRegistry{
		cfg:     cfg,
		schemas: make(map[string]*JSONSchema),
		typeMap: make(map[reflect.Type]string),
	}
	reg.schemas["ProblemDetails"] = problemDetailsSchema()
	return reg
}

func problemDetailsSchema() *JSONSchema {
	return &JSONSchema{
		Type:        "object",
		Description: "RFC 9457 Problem Details error envelope.",
		Required:    []string{"type", "title", "status"},
		Properties: map[string]*JSONSchema{
			"type":       {Type: "string", Description: "URI reference identifying the problem type."},
			"title":      {Type: "string", Description: "Short human-readable summary of the problem type."},
			"status":     {Type: "integer", Description: "HTTP status code generated by the origin server."},
			"detail":     {Type: "string", Description: "Human-readable explanation specific to this occurrence."},
			"instance":   {Type: "string", Description: "URI reference identifying the specific occurrence."},
			"request_id": {Type: "string", Description: "Correlation request identifier."},
			"code":       {Type: "string", Description: "Machine-readable application error code."},
			"errors": {
				Type:        "object",
				Description: "Field-keyed validation errors.",
				AdditionalProperties: &JSONSchema{
					Type:  "array",
					Items: &JSONSchema{Type: "string"},
				},
			},
		},
		AdditionalProperties: false,
	}
}

// Operations returns a snapshot list of registered contract operations in registration order.
func (r *ContractRegistry) Operations() []OperationSummary {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]OperationSummary, len(r.ops))
	for i, entry := range r.ops {
		out[i] = OperationSummary{
			OperationID:   entry.op.OperationID,
			Method:        entry.spec.Method,
			Pattern:       entry.spec.Pattern,
			OpenAPIPath:   entry.openAPIPath,
			Summary:       entry.spec.Summary,
			Tags:          slices.Clone(entry.spec.Tags),
			SuccessStatus: entry.spec.SuccessStatus,
		}
	}
	return out
}

func (r *ContractRegistry) loadOrBuildSnapshot() (*compiledSpecSnapshot, error) {
	if s := r.snap.Load(); s != nil {
		return s, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.snap.Load(); s != nil {
		return s, nil
	}

	paths := make(map[string]map[string]*OpenAPIOperation, len(r.ops))
	for _, entry := range r.ops {
		methodKey := strings.ToLower(entry.spec.Method)
		methodMap := paths[entry.openAPIPath]
		if methodMap == nil {
			methodMap = make(map[string]*OpenAPIOperation)
			paths[entry.openAPIPath] = methodMap
		}
		methodMap[methodKey] = entry.op
	}

	schemasCopy := make(map[string]*JSONSchema, len(r.schemas))
	for k, v := range r.schemas {
		schemasCopy[k] = v
	}
	var secSchemes map[string]SecurityScheme
	if len(r.cfg.SecuritySchemes) > 0 {
		secSchemes = make(map[string]SecurityScheme, len(r.cfg.SecuritySchemes))
		for k, v := range r.cfg.SecuritySchemes {
			secSchemes[k] = v
		}
	}

	doc := &OpenAPIDocument{
		OpenAPI:           OpenAPIVersion31,
		JSONSchemaDialect: JSONSchemaDialect202012,
		Info: OpenAPIInfo{
			Title:       r.cfg.Title,
			Version:     r.cfg.Version,
			Description: r.cfg.Description,
		},
		Servers: slices.Clone(r.cfg.Servers),
		Paths:   paths,
		Components: OpenAPIComponents{
			Schemas:         schemasCopy,
			SecuritySchemes: secSchemes,
		},
	}

	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("rawhttp: marshal openapi document: %w", err)
	}
	raw = append(raw, '\n')
	snap := &compiledSpecSnapshot{
		doc:      doc,
		rawJSON:  raw,
		etag:     ComputeETag(raw, false),
		builtAt:  time.Now().UTC(),
		mcpTools: buildMCPToolsLocked(r.ops, schemasCopy),
	}
	r.snap.Store(snap)
	return snap, nil
}

// Spec returns the compiled OpenAPI 3.1.0 document structure.
func (r *ContractRegistry) Spec() (*OpenAPIDocument, error) {
	if r == nil {
		return nil, fmt.Errorf("rawhttp: nil ContractRegistry")
	}
	snap, err := r.loadOrBuildSnapshot()
	if err != nil {
		return nil, err
	}
	return snap.doc, nil
}

// SpecJSON returns the canonical indented OpenAPI 3.1.0 JSON bytes and strong SHA-256 ETag.
func (r *ContractRegistry) SpecJSON() ([]byte, string, error) {
	if r == nil {
		return nil, "", fmt.Errorf("rawhttp: nil ContractRegistry")
	}
	snap, err := r.loadOrBuildSnapshot()
	if err != nil {
		return nil, "", err
	}
	out := make([]byte, len(snap.rawJSON))
	copy(out, snap.rawJSON)
	return out, snap.etag, nil
}

// SpecHandler returns a lock-free net/http Handler serving the OpenAPI 3.1.0 JSON document
// with strong SHA-256 ETag and RFC 9110 conditional 304 Not Modified support.
func (r *ContractRegistry) SpecHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			_ = WriteProblem(w, req, ProblemDetails{
				Status: http.StatusMethodNotAllowed,
				Title:  "Method Not Allowed",
				Code:   "method_not_allowed",
				Detail: "OpenAPI specification endpoint supports GET and HEAD only.",
			})
			return
		}
		snap, err := r.loadOrBuildSnapshot()
		if err != nil {
			_ = WriteError(w, req, err)
			return
		}
		SetCacheControl(w, "public", "max-age=0", "must-revalidate")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if CheckConditional(w, req, snap.etag, snap.builtAt) {
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if req.Method == http.MethodGet {
			_, _ = w.Write(snap.rawJSON)
		}
	})
}

// RegisterTyped compiles the [In, Out] HTTP contract at registration time, records its OpenAPI 3.1
// schema in reg (if non-nil), mounts the handler onto router (if non-nil), and returns the http.Handler.
func RegisterTyped[In, Out any](
	reg *ContractRegistry,
	router *Router,
	spec OperationSpec,
	fn TypedHandlerFunc[In, Out],
) http.Handler {
	h := MountTypedHandler[In, Out](reg, spec, fn)
	if router != nil {
		method := strings.ToUpper(strings.TrimSpace(spec.Method))
		if method == "" {
			method = http.MethodGet
		}
		router.Handle(method, spec.Pattern, h)
	}
	return h
}

// MountTypedHandler compiles the [In, Out] HTTP contract once at registration time and returns a
// standard http.Handler usable with rawhttp.Router, net/http.ServeMux, mvc/core, or middleware chains.
func MountTypedHandler[In, Out any](
	reg *ContractRegistry,
	spec OperationSpec,
	fn TypedHandlerFunc[In, Out],
) http.Handler {
	if fn == nil {
		panic("rawhttp: MountTypedHandler called with nil handler function")
	}
	spec = normalizeOperationSpec[Out](spec)
	openAPIPath := normalizeOpenAPIPath(spec.Pattern)

	inType := reflect.TypeFor[In]()
	outType := reflect.TypeFor[Out]()
	outBaseType := outType
	for outBaseType.Kind() == reflect.Pointer {
		outBaseType = outBaseType.Elem()
	}
	if inType.Kind() != reflect.Struct {
		panic(fmt.Sprintf("rawhttp: input contract type %v must be a struct", inType))
	}
	if outBaseType.Kind() != reflect.Struct && outBaseType.Kind() != reflect.Slice && outBaseType.Kind() != reflect.Map {
		panic(fmt.Sprintf("rawhttp: output contract type %v must be a struct, pointer to struct, slice, or map", outType))
	}

	maxBody := spec.MaxBodyBytes
	allowUnknown := false
	if reg != nil {
		if maxBody <= 0 {
			maxBody = reg.cfg.DefaultMaxBodyBytes
		}
		allowUnknown = reg.cfg.AllowUnknownFields
	}
	if maxBody <= 0 {
		maxBody = DefaultMaxJSONBytes
	}
	if spec.AllowUnknownFields != nil {
		allowUnknown = *spec.AllowUnknownFields
	}

	inPlan := compileInputPlan(inType, spec.Method)
	outPlan := compileOutputPlan(outType, spec.SuccessStatus)

	if reg != nil {
		reg.registerOperation(spec, openAPIPath, inType, outType, inPlan, outPlan)
	}

	var decodeOpts []JSONDecodeOption
	decodeOpts = append(decodeOpts,
		WithMaxJSONBytes(maxBody),
		func(o *JSONDecodeOptions) { o.DisableAutoValidate = true },
	)
	if allowUnknown {
		decodeOpts = append(decodeOpts, WithAllowUnknownFields())
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in In
		inVal := reflect.ValueOf(&in).Elem()

		var fieldErrs map[string][]string
		addErr := func(key, msg string) {
			if fieldErrs == nil {
				fieldErrs = make(map[string][]string, 4)
			}
			fieldErrs[key] = append(fieldErrs[key], msg)
		}

		// 1. Decode JSON body first (when operation expects/allows a body) so path/query/header/cookie
		// parameters bound in step 2 can never be overwritten by untrusted JSON keys.
		if inPlan.hasBody {
			bodyPresent := r != nil && r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0
			if bodyPresent || inPlan.bodyRequired {
				var target any
				if inPlan.hasExplicitBodyField {
					bodyField := inVal.FieldByIndex(inPlan.bodyFieldIndex)
					if bodyField.Kind() == reflect.Pointer {
						if bodyField.IsNil() {
							bodyField.Set(reflect.New(bodyField.Type().Elem()))
						}
						target = bodyField.Interface()
					} else {
						target = bodyField.Addr().Interface()
					}
				} else {
					target = &in
				}
				if err := BindJSON(w, r, target, decodeOpts...); err != nil {
					_ = WriteError(w, r, err)
					return
				}
			}
			// Apply precompiled defaults and constraints on body fields.
			if inPlan.bodyValidator != nil {
				var bodyTarget reflect.Value
				if inPlan.hasExplicitBodyField {
					bodyTarget = inVal.FieldByIndex(inPlan.bodyFieldIndex)
				} else {
					bodyTarget = inVal
				}
				if bodyPresent || inPlan.bodyRequired {
					inPlan.bodyValidator.applyDefaultsAndValidate(bodyTarget, "body", addErr)
				}
			}
		}

		// 2. Bind and validate path, query, header, and cookie parameters using AOT extractors.
		var parsedQuery url.Values
		queryLoaded := false
		getQuery := func() url.Values {
			if !queryLoaded {
				if r != nil && r.URL != nil {
					parsedQuery = r.URL.Query()
				}
				queryLoaded = true
			}
			return parsedQuery
		}

		for i := range inPlan.params {
			p := &inPlan.params[i]
			p.bindAndValidate(r, getQuery, inVal, addErr)
		}

		// 3. Run Normalize / Validate / ValidateContext hooks after all sources and defaults are populated.
		if inPlan.hasBody && inPlan.hasExplicitBodyField {
			bodyField := inVal.FieldByIndex(inPlan.bodyFieldIndex)
			var bodyPtr any
			if bodyField.Kind() == reflect.Pointer {
				if !bodyField.IsNil() {
					bodyPtr = bodyField.Interface()
				}
			} else if bodyField.CanAddr() {
				bodyPtr = bodyField.Addr().Interface()
			}
			if bodyPtr != nil {
				if norm, ok := bodyPtr.(Normalizer); ok {
					norm.Normalize()
				}
				if cv, ok := bodyPtr.(ContextValidator); ok {
					if err := cv.ValidateContext(r.Context()); err != nil {
						addErr("body", err.Error())
					}
				} else if v, ok := bodyPtr.(Validator); ok {
					if err := v.Validate(); err != nil {
						addErr("body", err.Error())
					}
				}
			}
		}
		if norm, ok := any(&in).(Normalizer); ok {
			norm.Normalize()
		}
		if cv, ok := any(&in).(ContextValidator); ok {
			if err := cv.ValidateContext(r.Context()); err != nil {
				addErr("request", err.Error())
			}
		} else if v, ok := any(&in).(Validator); ok {
			if err := v.Validate(); err != nil {
				addErr("request", err.Error())
			}
		}

		if len(fieldErrs) > 0 {
			_ = WriteProblem(w, r, ProblemDetails{
				Type:   "https://datatracker.ietf.org/doc/html/rfc9457",
				Title:  "Validation Failed",
				Status: http.StatusUnprocessableEntity,
				Code:   "validation_failed",
				Detail: "One or more request inputs failed contract validation.",
				Errors: fieldErrs,
			})
			return
		}

		// 4. Invoke synchronous typed business handler.
		out, err := fn(r.Context(), in)
		if err != nil {
			if pc, ok := err.(ProblemCarrier); ok {
				_ = WriteProblem(w, r, pc.Problem())
				return
			}
			_ = WriteError(w, r, err)
			return
		}

		// 5. Emit typed response headers and JSON/204 payload.
		outVal := reflect.ValueOf(out)
		for outVal.Kind() == reflect.Pointer {
			if outVal.IsNil() {
				outVal = reflect.Zero(outBaseType)
				break
			}
			outVal = outVal.Elem()
		}
		for i := range outPlan.headers {
			hdr := &outPlan.headers[i]
			if s := formatScalarValue(outVal.FieldByIndex(hdr.fieldIndex)); s != "" {
				w.Header().Set(hdr.name, SanitizeHeaderValue(s))
			}
		}

		if outPlan.noContent {
			w.WriteHeader(outPlan.status)
			return
		}

		var payload any
		if outPlan.hasExplicitBodyField {
			payload = outVal.FieldByIndex(outPlan.bodyFieldIndex).Interface()
		} else if len(outPlan.headers) > 0 && outBaseType.Kind() == reflect.Struct {
			// Project non-header struct fields cleanly into a map only when response headers coexist on a flat struct.
			m := make(map[string]any, len(outPlan.flatBodyFields))
			for _, bf := range outPlan.flatBodyFields {
				fv := outVal.FieldByIndex(bf.fieldIndex)
				if bf.omitEmpty && fv.IsZero() {
					continue
				}
				m[bf.jsonName] = fv.Interface()
			}
			payload = m
		} else {
			payload = outVal.Interface()
		}
		if err := JSON(w, outPlan.status, payload); err != nil {
			_ = WriteError(w, r, err)
		}
	})
}

func normalizeOperationSpec[Out any](spec OperationSpec) OperationSpec {
	spec.Method = strings.ToUpper(strings.TrimSpace(spec.Method))
	if spec.Method == "" {
		spec.Method = http.MethodGet
	}
	if strings.TrimSpace(spec.Pattern) == "" {
		spec.Pattern = "/"
	}
	outType := reflect.TypeFor[Out]()
	isNoContentType := outType == reflect.TypeFor[NoContentOutput]()
	if spec.SuccessStatus <= 0 {
		if isNoContentType {
			spec.SuccessStatus = http.StatusNoContent
		} else {
			spec.SuccessStatus = http.StatusOK
		}
	}
	if strings.TrimSpace(spec.OperationID) == "" {
		spec.OperationID = deriveOperationID(spec.Method, spec.Pattern)
	}
	return spec
}

func deriveOperationID(method, pattern string) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(method))
	for _, seg := range strings.Split(pattern, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		seg = strings.TrimPrefix(seg, ":")
		seg = strings.TrimPrefix(seg, "{")
		seg = strings.TrimSuffix(seg, "}")
		seg = strings.TrimSuffix(seg, "...")
		var clean strings.Builder
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
				clean.WriteByte(c)
			} else {
				clean.WriteByte('_')
			}
		}
		if clean.Len() > 0 {
			b.WriteByte('_')
			b.WriteString(strings.ToLower(clean.String()))
		}
	}
	return b.String()
}

func normalizeOpenAPIPath(pattern string) string {
	if pattern == "" || pattern == "/" {
		return "/"
	}
	parts := strings.Split(pattern, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, ":") && len(p) > 1 {
			parts[i] = "{" + p[1:] + "}"
		} else if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "...}") {
			name := strings.TrimSuffix(strings.TrimPrefix(p, "{"), "...}")
			if name != "" {
				parts[i] = "{" + name + "}"
			}
		}
	}
	return strings.Join(parts, "/")
}

// --- AOT Registration-Time Input & Constraint Compiler ---

var timeType = reflect.TypeFor[time.Time]()

type paramLocation uint8

const (
	locPath paramLocation = iota + 1
	locQuery
	locHeader
	locCookie
)

func (l paramLocation) String() string {
	switch l {
	case locPath:
		return "path"
	case locQuery:
		return "query"
	case locHeader:
		return "header"
	case locCookie:
		return "cookie"
	default:
		return "param"
	}
}

type fieldConstraints struct {
	required    bool
	hasDefault  bool
	defaultRaw  string
	description string
	exampleRaw  string
	deprecated  bool
	format      string
	enumRaw     []string
	enumSet     map[string]struct{}
	patternRaw  string
	patternRe   *regexp.Regexp
	min         *float64
	max         *float64
	minLength   *int
	maxLength   *int
	minItems    *int
	maxItems    *int
}

type compiledParam struct {
	name        string
	loc         paramLocation
	fieldIndex  []int
	fieldType   reflect.Type
	constraints fieldConstraints
}

type compiledValidatorNode struct {
	fieldType   reflect.Type
	constraints fieldConstraints
	// For struct nodes:
	fields []compiledStructFieldValidator
	// For slice/array nodes:
	elemNode *compiledValidatorNode
}

type compiledStructFieldValidator struct {
	jsonName   string
	fieldIndex []int
	node       *compiledValidatorNode
}

type compiledInputPlan struct {
	params               []compiledParam
	hasBody              bool
	bodyRequired         bool
	hasExplicitBodyField bool
	bodyFieldIndex       []int
	bodyType             reflect.Type
	bodyDescription      string
	bodyValidator        *compiledValidatorNode
}

type compiledOutputHeader struct {
	name        string
	description string
	fieldIndex  []int
	fieldType   reflect.Type
}

type flatBodyField struct {
	jsonName   string
	omitEmpty  bool
	fieldIndex []int
	field      reflect.StructField
}

type compiledOutputPlan struct {
	status               int
	noContent            bool
	headers              []compiledOutputHeader
	hasExplicitBodyField bool
	bodyFieldIndex       []int
	bodyType             reflect.Type
	flatBodyFields       []flatBodyField
}

func parseFieldConstraints(sf reflect.StructField, forceRequired bool) fieldConstraints {
	var c fieldConstraints
	c.required = forceRequired
	if v := strings.TrimSpace(sf.Tag.Get("required")); strings.EqualFold(v, "true") || v == "1" {
		c.required = true
	}
	if def, ok := sf.Tag.Lookup("default"); ok {
		c.hasDefault = true
		c.defaultRaw = def
	}
	c.description = strings.TrimSpace(sf.Tag.Get("doc"))
	if c.description == "" {
		c.description = strings.TrimSpace(sf.Tag.Get("description"))
	}
	c.exampleRaw = strings.TrimSpace(sf.Tag.Get("example"))
	if dep := strings.TrimSpace(sf.Tag.Get("deprecated")); strings.EqualFold(dep, "true") || dep == "1" {
		c.deprecated = true
	}
	c.format = strings.TrimSpace(sf.Tag.Get("format"))

	if enumStr := strings.TrimSpace(sf.Tag.Get("enum")); enumStr != "" {
		c.enumSet = make(map[string]struct{})
		for _, item := range strings.Split(enumStr, ",") {
			val := strings.TrimSpace(item)
			if val != "" {
				c.enumRaw = append(c.enumRaw, val)
				c.enumSet[val] = struct{}{}
			}
		}
	}
	if pat := sf.Tag.Get("pattern"); pat != "" {
		c.patternRaw = pat
		c.patternRe = regexp.MustCompile(pat)
	}
	if v := strings.TrimSpace(sf.Tag.Get("min")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			c.min = &f
		}
	}
	if v := strings.TrimSpace(sf.Tag.Get("max")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			c.max = &f
		}
	}
	if v := strings.TrimSpace(sf.Tag.Get("minLength")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.minLength = &n
		}
	}
	if v := strings.TrimSpace(sf.Tag.Get("maxLength")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.maxLength = &n
		}
	}
	if v := strings.TrimSpace(sf.Tag.Get("minItems")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.minItems = &n
		}
	}
	if v := strings.TrimSpace(sf.Tag.Get("maxItems")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.maxItems = &n
		}
	}

	// Support concise comma-separated validate:"required,min=1,max=100,email" tags as well.
	if valTag := strings.TrimSpace(sf.Tag.Get("validate")); valTag != "" {
		for _, rule := range strings.Split(valTag, ",") {
			rule = strings.TrimSpace(rule)
			if rule == "" {
				continue
			}
			k, v, hasEq := strings.Cut(rule, "=")
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			switch k {
			case "required":
				c.required = true
			case "email", "uuid", "uri", "date-time", "date", "ipv4", "hostname":
				if c.format == "" {
					c.format = k
				}
			case "min":
				if hasEq {
					if f, err := strconv.ParseFloat(v, 64); err == nil {
						c.min = &f
					}
				}
			case "max":
				if hasEq {
					if f, err := strconv.ParseFloat(v, 64); err == nil {
						c.max = &f
					}
				}
			case "minLength", "minlen":
				if hasEq {
					if n, err := strconv.Atoi(v); err == nil {
						c.minLength = &n
					}
				}
			case "maxLength", "maxlen":
				if hasEq {
					if n, err := strconv.Atoi(v); err == nil {
						c.maxLength = &n
					}
				}
			}
		}
	}
	return c
}

func compileInputPlan(inType reflect.Type, method string) compiledInputPlan {
	var plan compiledInputPlan
	var flatJSONFields []reflect.StructField

	for i := 0; i < inType.NumField(); i++ {
		sf := inType.Field(i)
		if !sf.IsExported() {
			continue
		}
		if name := strings.TrimSpace(sf.Tag.Get("path")); name != "" && name != "-" {
			plan.params = append(plan.params, compiledParam{
				name:        name,
				loc:         locPath,
				fieldIndex:  sf.Index,
				fieldType:   sf.Type,
				constraints: parseFieldConstraints(sf, true),
			})
			continue
		}
		if name := strings.TrimSpace(sf.Tag.Get("query")); name != "" && name != "-" {
			plan.params = append(plan.params, compiledParam{
				name:        name,
				loc:         locQuery,
				fieldIndex:  sf.Index,
				fieldType:   sf.Type,
				constraints: parseFieldConstraints(sf, false),
			})
			continue
		}
		if name := strings.TrimSpace(sf.Tag.Get("header")); name != "" && name != "-" {
			plan.params = append(plan.params, compiledParam{
				name:        name,
				loc:         locHeader,
				fieldIndex:  sf.Index,
				fieldType:   sf.Type,
				constraints: parseFieldConstraints(sf, false),
			})
			continue
		}
		if name := strings.TrimSpace(sf.Tag.Get("cookie")); name != "" && name != "-" {
			plan.params = append(plan.params, compiledParam{
				name:        name,
				loc:         locCookie,
				fieldIndex:  sf.Index,
				fieldType:   sf.Type,
				constraints: parseFieldConstraints(sf, false),
			})
			continue
		}

		if sf.Name == "Body" || sf.Tag.Get("rawhttp") == "body" {
			plan.hasBody = true
			plan.hasExplicitBodyField = true
			plan.bodyFieldIndex = sf.Index
			plan.bodyType = sf.Type
			bc := parseFieldConstraints(sf, method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch)
			if v, ok := sf.Tag.Lookup("required"); ok && (strings.EqualFold(v, "false") || v == "0") {
				bc.required = false
			}
			plan.bodyRequired = bc.required
			plan.bodyDescription = bc.description
			plan.bodyValidator = compileValidatorTree(sf.Type, bc, make(map[reflect.Type]bool))
			continue
		}

		jsonName, _, skip := parseJSONTag(sf)
		if !skip && jsonName != "" {
			flatJSONFields = append(flatJSONFields, sf)
		}
	}

	if !plan.hasExplicitBodyField && len(flatJSONFields) > 0 && method != http.MethodGet && method != http.MethodHead {
		plan.hasBody = true
		plan.bodyRequired = method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch
		plan.bodyType = inType
		plan.bodyValidator = compileFlatBodyValidator(flatJSONFields)
	}

	return plan
}

func compileFlatBodyValidator(fields []reflect.StructField) *compiledValidatorNode {
	root := &compiledValidatorNode{
		fields: make([]compiledStructFieldValidator, 0, len(fields)),
	}
	visiting := make(map[reflect.Type]bool)
	for _, sf := range fields {
		jsonName, _, skip := parseJSONTag(sf)
		if skip {
			continue
		}
		fc := parseFieldConstraints(sf, false)
		child := compileValidatorTree(sf.Type, fc, visiting)
		root.fields = append(root.fields, compiledStructFieldValidator{
			jsonName:   jsonName,
			fieldIndex: sf.Index,
			node:       child,
		})
	}
	return root
}

func compileValidatorTree(t reflect.Type, c fieldConstraints, visiting map[reflect.Type]bool) *compiledValidatorNode {
	node := &compiledValidatorNode{
		fieldType:   t,
		constraints: c,
	}
	deref := t
	for deref.Kind() == reflect.Pointer {
		deref = deref.Elem()
	}
	if deref == timeType {
		return node
	}
	switch deref.Kind() {
	case reflect.Struct:
		if visiting[deref] {
			return node
		}
		visiting[deref] = true
		defer delete(visiting, deref)
		for i := 0; i < deref.NumField(); i++ {
			sf := deref.Field(i)
			if !sf.IsExported() {
				continue
			}
			if sf.Tag.Get("path") != "" || sf.Tag.Get("query") != "" || sf.Tag.Get("header") != "" || sf.Tag.Get("cookie") != "" {
				continue
			}
			jsonName, _, skip := parseJSONTag(sf)
			if skip {
				continue
			}
			fc := parseFieldConstraints(sf, false)
			node.fields = append(node.fields, compiledStructFieldValidator{
				jsonName:   jsonName,
				fieldIndex: sf.Index,
				node:       compileValidatorTree(sf.Type, fc, visiting),
			})
		}
	case reflect.Slice, reflect.Array:
		if deref.Elem().Kind() != reflect.Uint8 {
			node.elemNode = compileValidatorTree(deref.Elem(), fieldConstraints{}, visiting)
		}
	}
	return node
}

func compileOutputPlan(outType reflect.Type, status int) compiledOutputPlan {
	deref := outType
	for deref.Kind() == reflect.Pointer {
		deref = deref.Elem()
	}
	plan := compiledOutputPlan{
		status:    status,
		noContent: status == http.StatusNoContent || deref == reflect.TypeFor[NoContentOutput](),
		bodyType:  deref,
	}
	if deref.Kind() != reflect.Struct || plan.noContent {
		return plan
	}
	for i := 0; i < deref.NumField(); i++ {
		sf := deref.Field(i)
		if !sf.IsExported() {
			continue
		}
		if hdr := strings.TrimSpace(sf.Tag.Get("header")); hdr != "" && hdr != "-" {
			desc := strings.TrimSpace(sf.Tag.Get("doc"))
			if desc == "" {
				desc = strings.TrimSpace(sf.Tag.Get("description"))
			}
			plan.headers = append(plan.headers, compiledOutputHeader{
				name:        hdr,
				description: desc,
				fieldIndex:  sf.Index,
				fieldType:   sf.Type,
			})
			continue
		}
		if sf.Name == "Body" || sf.Tag.Get("rawhttp") == "body" {
			plan.hasExplicitBodyField = true
			plan.bodyFieldIndex = sf.Index
			plan.bodyType = sf.Type
			continue
		}
		jsonName, omitEmpty, skip := parseJSONTag(sf)
		if !skip {
			plan.flatBodyFields = append(plan.flatBodyFields, flatBodyField{
				jsonName:   jsonName,
				omitEmpty:  omitEmpty,
				fieldIndex: sf.Index,
				field:      sf,
			})
		}
	}
	return plan
}

func parseJSONTag(sf reflect.StructField) (name string, omitEmpty bool, skip bool) {
	tag := sf.Tag.Get("json")
	if tag == "-" {
		return "", false, true
	}
	if tag == "" {
		return sf.Name, false, false
	}
	parts := strings.Split(tag, ",")
	name = strings.TrimSpace(parts[0])
	if name == "" {
		name = sf.Name
	}
	for _, opt := range parts[1:] {
		if strings.TrimSpace(opt) == "omitempty" || strings.TrimSpace(opt) == "omitzero" {
			omitEmpty = true
		}
	}
	return name, omitEmpty, false
}

func (p *compiledParam) bindAndValidate(
	r *http.Request,
	getQuery func() url.Values,
	inVal reflect.Value,
	addErr func(key, msg string),
) {
	errKey := p.loc.String() + "." + p.name
	fv := inVal.FieldByIndex(p.fieldIndex)

	// Slice query/header handling
	if fv.Kind() == reflect.Slice && fv.Type().Elem().Kind() != reflect.Uint8 {
		var rawVals []string
		switch p.loc {
		case locQuery:
			if q := getQuery(); q != nil {
				for _, item := range q[p.name] {
					for _, part := range strings.Split(item, ",") {
						if trimmed := strings.TrimSpace(part); trimmed != "" {
							rawVals = append(rawVals, trimmed)
						}
					}
				}
			}
		case locHeader:
			rawVals = HeaderValues(r, p.name)
		}
		if len(rawVals) == 0 && p.constraints.hasDefault {
			for _, part := range strings.Split(p.constraints.defaultRaw, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					rawVals = append(rawVals, trimmed)
				}
			}
		}
		if len(rawVals) == 0 {
			if p.constraints.required {
				addErr(errKey, "parameter is required")
			}
			return
		}
		sliceVal := reflect.MakeSlice(fv.Type(), len(rawVals), len(rawVals))
		for idx, item := range rawVals {
			if err := setScalarFromString(sliceVal.Index(idx), item); err != nil {
				addErr(errKey, fmt.Sprintf("invalid element %q: %v", item, err))
				return
			}
		}
		fv.Set(sliceVal)
		validateScalarOrCollection(fv, p.constraints, errKey, addErr)
		return
	}

	var raw string
	var present bool
	switch p.loc {
	case locPath:
		raw = Param(r, p.name)
		present = raw != ""
	case locQuery:
		if q := getQuery(); q != nil {
			vals, ok := q[p.name]
			if ok && len(vals) > 0 && vals[0] != "" {
				raw = vals[0]
				present = true
			}
		}
	case locHeader:
		raw = Header(r, p.name)
		present = raw != ""
	case locCookie:
		raw, present = CookieValue(r, p.name)
	}

	if !present {
		if p.constraints.hasDefault {
			raw = p.constraints.defaultRaw
			present = true
		} else {
			if p.constraints.required {
				addErr(errKey, "parameter is required")
			}
			return
		}
	}

	if err := setScalarFromString(fv, raw); err != nil {
		addErr(errKey, err.Error())
		return
	}
	validateScalarOrCollection(fv, p.constraints, errKey, addErr)
}

func (n *compiledValidatorNode) applyDefaultsAndValidate(v reflect.Value, path string, addErr func(key, msg string)) {
	if !v.IsValid() {
		return
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			if n.constraints.hasDefault && v.CanSet() {
				elem := reflect.New(v.Type().Elem())
				if err := setScalarFromString(elem.Elem(), n.constraints.defaultRaw); err == nil {
					v.Set(elem)
				}
			} else {
				if n.constraints.required {
					addErr(path, "field is required")
				}
				return
			}
		}
		v = v.Elem()
	} else {
		if v.IsZero() && n.constraints.hasDefault && v.CanSet() {
			_ = setScalarFromString(v, n.constraints.defaultRaw)
		}
		if v.IsZero() && n.constraints.required {
			// Note: non-pointer structs apply defaults and validate child fields below; only time.Time zero is missing.
			if v.Kind() == reflect.String || v.Kind() == reflect.Slice || v.Kind() == reflect.Map || v.Type() == timeType {
				addErr(path, "field is required")
				return
			}
		}
	}

	validateScalarOrCollection(v, n.constraints, path, addErr)

	if v.Type() == timeType {
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := range n.fields {
			sf := &n.fields[i]
			childPath := sf.jsonName
			if path != "" {
				childPath = path + "." + sf.jsonName
			}
			sf.node.applyDefaultsAndValidate(v.FieldByIndex(sf.fieldIndex), childPath, addErr)
		}
	case reflect.Slice, reflect.Array:
		if n.elemNode != nil {
			for i := 0; i < v.Len(); i++ {
				elemPath := fmt.Sprintf("%s[%d]", path, i)
				n.elemNode.applyDefaultsAndValidate(v.Index(i), elemPath, addErr)
			}
		}
	}
}

func validateScalarOrCollection(v reflect.Value, c fieldConstraints, path string, addErr func(key, msg string)) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}

	switch v.Kind() {
	case reflect.String:
		s := v.String()
		if s == "" && !c.required {
			return
		}
		runeLen := utf8.RuneCountInString(s)
		if c.minLength != nil && runeLen < *c.minLength {
			addErr(path, fmt.Sprintf("length must be >= %d characters", *c.minLength))
		}
		if c.maxLength != nil && runeLen > *c.maxLength {
			addErr(path, fmt.Sprintf("length must be <= %d characters", *c.maxLength))
		}
		if len(c.enumSet) > 0 {
			if _, ok := c.enumSet[s]; !ok {
				addErr(path, fmt.Sprintf("must be one of [%s]", strings.Join(c.enumRaw, ", ")))
			}
		}
		if c.patternRe != nil && !c.patternRe.MatchString(s) {
			addErr(path, fmt.Sprintf("must match pattern %s", c.patternRaw))
		}
		if c.format != "" && !checkStringFormat(s, c.format) {
			addErr(path, fmt.Sprintf("must be a valid %s", c.format))
		}

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		val := float64(v.Int())
		if c.min != nil && val < *c.min {
			addErr(path, fmt.Sprintf("must be >= %v", *c.min))
		}
		if c.max != nil && val > *c.max {
			addErr(path, fmt.Sprintf("must be <= %v", *c.max))
		}
		if len(c.enumSet) > 0 {
			s := strconv.FormatInt(v.Int(), 10)
			if _, ok := c.enumSet[s]; !ok {
				addErr(path, fmt.Sprintf("must be one of [%s]", strings.Join(c.enumRaw, ", ")))
			}
		}

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		val := float64(v.Uint())
		if c.min != nil && val < *c.min {
			addErr(path, fmt.Sprintf("must be >= %v", *c.min))
		}
		if c.max != nil && val > *c.max {
			addErr(path, fmt.Sprintf("must be <= %v", *c.max))
		}
		if len(c.enumSet) > 0 {
			s := strconv.FormatUint(v.Uint(), 10)
			if _, ok := c.enumSet[s]; !ok {
				addErr(path, fmt.Sprintf("must be one of [%s]", strings.Join(c.enumRaw, ", ")))
			}
		}

	case reflect.Float32, reflect.Float64:
		val := v.Float()
		if c.min != nil && val < *c.min {
			addErr(path, fmt.Sprintf("must be >= %v", *c.min))
		}
		if c.max != nil && val > *c.max {
			addErr(path, fmt.Sprintf("must be <= %v", *c.max))
		}

	case reflect.Slice, reflect.Array:
		n := v.Len()
		if c.minItems != nil && n < *c.minItems {
			addErr(path, fmt.Sprintf("must contain at least %d items", *c.minItems))
		}
		if c.maxItems != nil && n > *c.maxItems {
			addErr(path, fmt.Sprintf("must contain at most %d items", *c.maxItems))
		}
	}
}

func checkStringFormat(s, format string) bool {
	switch format {
	case "uuid":
		return isUUIDString(s)
	case "email":
		addr, err := mail.ParseAddress(s)
		return err == nil && addr != nil && addr.Address == s && strings.Contains(s, "@")
	case "uri", "url":
		u, err := url.ParseRequestURI(s)
		return err == nil && u != nil && u.Scheme != "" && u.Host != ""
	case "date-time":
		_, err := time.Parse(time.RFC3339, s)
		return err == nil
	case "date":
		_, err := time.Parse("2006-01-02", s)
		return err == nil
	case "ipv4":
		ip, err := netip.ParseAddr(s)
		return err == nil && ip.Is4()
	case "ipv6":
		ip, err := netip.ParseAddr(s)
		return err == nil && ip.Is6()
	case "hostname":
		return isRFC1123Hostname(s)
	default:
		return true
	}
}

func isRFC1123Hostname(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

func setScalarFromString(fv reflect.Value, raw string) error {
	if fv.Kind() == reflect.Pointer {
		elem := reflect.New(fv.Type().Elem())
		if err := setScalarFromString(elem.Elem(), raw); err != nil {
			return err
		}
		fv.Set(elem)
		return nil
	}
	if fv.Type() == timeType {
		tm, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return fmt.Errorf("expected RFC3339 timestamp")
		}
		fv.Set(reflect.ValueOf(tm))
		return nil
	}
	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
		return nil
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("expected boolean")
		}
		fv.SetBool(b)
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		bits := fv.Type().Bits()
		n, err := strconv.ParseInt(raw, 10, bits)
		if err != nil {
			return fmt.Errorf("expected integer")
		}
		fv.SetInt(n)
		return nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		bits := fv.Type().Bits()
		n, err := strconv.ParseUint(raw, 10, bits)
		if err != nil {
			return fmt.Errorf("expected unsigned integer")
		}
		fv.SetUint(n)
		return nil
	case reflect.Float32, reflect.Float64:
		bits := fv.Type().Bits()
		f, err := strconv.ParseFloat(raw, bits)
		if err != nil {
			return fmt.Errorf("expected number")
		}
		fv.SetFloat(f)
		return nil
	default:
		return fmt.Errorf("unsupported parameter kind %s", fv.Kind())
	}
}

func formatScalarValue(v reflect.Value) string {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return ""
		}
		v = v.Elem()
	}
	if !v.IsValid() {
		return ""
	}
	if v.Type() == timeType {
		tm := v.Interface().(time.Time)
		if tm.IsZero() {
			return ""
		}
		return tm.UTC().Format(time.RFC3339)
	}
	switch v.Kind() {
	case reflect.String:
		return v.String()
	case reflect.Bool:
		return strconv.FormatBool(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(v.Float(), 'f', -1, 64)
	default:
		return fmt.Sprint(v.Interface())
	}
}

// --- Cycle-Safe OpenAPI 3.1.0 + JSON Schema 2020-12 Synthesizer ---

func (r *ContractRegistry) registerOperation(
	spec OperationSpec,
	openAPIPath string,
	inType, outType reflect.Type,
	inPlan compiledInputPlan,
	outPlan compiledOutputPlan,
) {
	r.mu.Lock()
	defer r.mu.Unlock()

	op := &OpenAPIOperation{
		OperationID: spec.OperationID,
		Summary:     spec.Summary,
		Description: spec.Description,
		Tags:        slices.Clone(spec.Tags),
		Deprecated:  spec.Deprecated,
		Security:    slices.Clone(spec.Security),
		Responses:   make(map[string]OpenAPIResponse),
	}

	// Parameters
	for _, p := range inPlan.params {
		paramSchema := r.buildSchemaLocked(p.fieldType, p.constraints, true)
		op.Parameters = append(op.Parameters, OpenAPIParameter{
			Name:        p.name,
			In:          p.loc.String(),
			Description: p.constraints.description,
			Required:    p.constraints.required,
			Deprecated:  p.constraints.deprecated,
			Schema:      paramSchema,
		})
	}

	// Request Body
	if inPlan.hasBody {
		var bodySchema *JSONSchema
		if inPlan.hasExplicitBodyField {
			bodySchema = r.buildSchemaLocked(inPlan.bodyType, fieldConstraints{}, false)
		} else {
			bodySchema = r.buildFlatStructBodySchemaLocked(inType)
		}
		op.RequestBody = &OpenAPIRequestBody{
			Description: inPlan.bodyDescription,
			Required:    inPlan.bodyRequired,
			Content: map[string]OpenAPIMediaType{
				"application/json": {Schema: bodySchema},
			},
		}
	}

	// Success Response
	statusCodeKey := strconv.Itoa(outPlan.status)
	resp := OpenAPIResponse{
		Description: http.StatusText(outPlan.status),
	}
	if resp.Description == "" {
		resp.Description = "Success"
	}
	if len(outPlan.headers) > 0 {
		resp.Headers = make(map[string]OpenAPIHeader, len(outPlan.headers))
		for _, hdr := range outPlan.headers {
			resp.Headers[hdr.name] = OpenAPIHeader{
				Description: hdr.description,
				Schema:      r.buildSchemaLocked(hdr.fieldType, fieldConstraints{}, true),
			}
		}
	}
	if !outPlan.noContent {
		var outSchema *JSONSchema
		if outPlan.hasExplicitBodyField {
			outSchema = r.buildSchemaLocked(outPlan.bodyType, fieldConstraints{}, false)
		} else if len(outPlan.headers) > 0 && outPlan.bodyType.Kind() == reflect.Struct {
			outSchema = r.buildFlatOutputSchemaLocked(outPlan.flatBodyFields)
		} else {
			outSchema = r.buildSchemaLocked(outPlan.bodyType, fieldConstraints{}, false)
		}
		resp.Content = map[string]OpenAPIMediaType{
			"application/json": {Schema: outSchema},
		}
	}
	op.Responses[statusCodeKey] = resp

	// Standard RFC 9457 ProblemDetails error responses
	probMedia := map[string]OpenAPIMediaType{
		"application/problem+json": {
			Schema: &JSONSchema{Ref: "#/components/schemas/ProblemDetails"},
		},
	}
	if inPlan.hasBody {
		op.Responses["400"] = OpenAPIResponse{
			Description: "Bad Request (malformed JSON or unknown field)",
			Content:     probMedia,
		}
	}
	if len(inPlan.params) > 0 || inPlan.hasBody {
		op.Responses["422"] = OpenAPIResponse{
			Description: "Unprocessable Entity (contract validation failed)",
			Content:     probMedia,
		}
	}
	op.Responses["default"] = OpenAPIResponse{
		Description: "RFC 9457 Problem Details error response",
		Content:     probMedia,
	}

	// Replace existing operation if re-registered with identical method + path
	replaced := false
	for i := range r.ops {
		if r.ops[i].spec.Method == spec.Method && r.ops[i].openAPIPath == openAPIPath {
			r.ops[i] = registeredContractOp{
				spec:        spec,
				openAPIPath: openAPIPath,
				op:          op,
				inputType:   inType,
				outputType:  outType,
			}
			replaced = true
			break
		}
	}
	if !replaced {
		r.ops = append(r.ops, registeredContractOp{
			spec:        spec,
			openAPIPath: openAPIPath,
			op:          op,
			inputType:   inType,
			outputType:  outType,
		})
	}
	r.snap.Store(nil)
}

func (r *ContractRegistry) buildFlatStructBodySchemaLocked(t reflect.Type) *JSONSchema {
	s := &JSONSchema{
		Type:                 "object",
		Properties:           make(map[string]*JSONSchema),
		AdditionalProperties: r.cfg.AllowUnknownFields,
	}
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		if sf.Tag.Get("path") != "" || sf.Tag.Get("query") != "" || sf.Tag.Get("header") != "" || sf.Tag.Get("cookie") != "" {
			continue
		}
		jsonName, omitEmpty, skip := parseJSONTag(sf)
		if skip {
			continue
		}
		fc := parseFieldConstraints(sf, false)
		s.Properties[jsonName] = r.buildSchemaLocked(sf.Type, fc, false)
		if fc.required || (!omitEmpty && sf.Type.Kind() != reflect.Pointer && !fc.hasDefault && fc.required) {
			s.Required = append(s.Required, jsonName)
		}
	}
	return s
}

func (r *ContractRegistry) buildFlatOutputSchemaLocked(fields []flatBodyField) *JSONSchema {
	s := &JSONSchema{
		Type:       "object",
		Properties: make(map[string]*JSONSchema, len(fields)),
	}
	for _, bf := range fields {
		fc := parseFieldConstraints(bf.field, false)
		s.Properties[bf.jsonName] = r.buildSchemaLocked(bf.field.Type, fc, false)
		if !bf.omitEmpty && bf.field.Type.Kind() != reflect.Pointer {
			s.Required = append(s.Required, bf.jsonName)
		}
	}
	return s
}

func (r *ContractRegistry) allocateSchemaNameLocked(t reflect.Type) string {
	if existing, ok := r.typeMap[t]; ok {
		return existing
	}
	base := t.Name()
	// Strip generic type brackets for clean OpenAPI component identifiers
	if idx := strings.IndexByte(base, '['); idx > 0 {
		clean := strings.NewReplacer("[", "_", "]", "", ",", "_", "/", "_", ".", "_", " ", "").Replace(base)
		base = clean
	}
	candidate := base
	if _, taken := r.schemas[candidate]; taken {
		pkgParts := strings.Split(t.PkgPath(), "/")
		prefix := pkgParts[len(pkgParts)-1]
		if prefix != "" {
			candidate = strings.ToUpper(prefix[:1]) + prefix[1:] + base
		}
		for n := 2; ; n++ {
			if _, stillTaken := r.schemas[candidate]; !stillTaken {
				break
			}
			candidate = fmt.Sprintf("%s_%d", base, n)
		}
	}
	r.typeMap[t] = candidate
	return candidate
}

func (r *ContractRegistry) buildSchemaLocked(t reflect.Type, c fieldConstraints, inlineParam bool) *JSONSchema {
	nullable := false
	for t.Kind() == reflect.Pointer {
		nullable = true
		t = t.Elem()
	}

	// Special-case time.Time and []byte before generic struct/slice handling
	if t == timeType {
		s := &JSONSchema{
			Type:   schemaType("string", nullable && !inlineParam),
			Format: "date-time",
		}
		applySchemaMetadata(s, t, c)
		return s
	}
	if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
		s := &JSONSchema{
			Type:            schemaType("string", nullable && !inlineParam),
			ContentEncoding: "base64",
		}
		applySchemaMetadata(s, t, c)
		return s
	}

	switch t.Kind() {
	case reflect.String:
		s := &JSONSchema{Type: schemaType("string", nullable && !inlineParam)}
		applySchemaMetadata(s, t, c)
		return s

	case reflect.Bool:
		s := &JSONSchema{Type: schemaType("boolean", nullable && !inlineParam)}
		applySchemaMetadata(s, t, c)
		return s

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		s := &JSONSchema{Type: schemaType("integer", nullable && !inlineParam)}
		if t.Kind() == reflect.Int64 {
			s.Format = "int64"
		} else if t.Kind() == reflect.Int32 {
			s.Format = "int32"
		}
		applySchemaMetadata(s, t, c)
		return s

	case reflect.Float32, reflect.Float64:
		s := &JSONSchema{Type: schemaType("number", nullable && !inlineParam)}
		if t.Kind() == reflect.Float64 {
			s.Format = "double"
		} else {
			s.Format = "float"
		}
		applySchemaMetadata(s, t, c)
		return s

	case reflect.Slice, reflect.Array:
		s := &JSONSchema{
			Type:  schemaType("array", nullable && !inlineParam),
			Items: r.buildSchemaLocked(t.Elem(), fieldConstraints{}, false),
		}
		applySchemaMetadata(s, t, c)
		return s

	case reflect.Map:
		s := &JSONSchema{
			Type:                 schemaType("object", nullable && !inlineParam),
			AdditionalProperties: r.buildSchemaLocked(t.Elem(), fieldConstraints{}, false),
		}
		applySchemaMetadata(s, t, c)
		return s

	case reflect.Struct:
		// Named structs are hoisted into #/components/schemas/<Name> with cycle protection.
		if t.Name() != "" && t != reflect.TypeFor[ProblemDetails]() {
			compName := r.allocateSchemaNameLocked(t)
			if _, exists := r.schemas[compName]; !exists {
				// Insert placeholder immediately to break recursive struct cycles!
				placeholder := &JSONSchema{
					Type:       "object",
					Properties: make(map[string]*JSONSchema),
				}
				r.schemas[compName] = placeholder
				r.populateStructSchemaLocked(placeholder, t)
			}
			refSchema := &JSONSchema{Ref: "#/components/schemas/" + compName}
			if nullable && !inlineParam {
				return &JSONSchema{
					Description: c.description,
					Deprecated:  c.deprecated,
					OneOf: []*JSONSchema{
						refSchema,
						{Type: "null"},
					},
				}
			}
			return refSchema
		}
		if t == reflect.TypeFor[ProblemDetails]() {
			return &JSONSchema{Ref: "#/components/schemas/ProblemDetails"}
		}

		// Anonymous inline struct
		inline := &JSONSchema{
			Type:       schemaType("object", nullable && !inlineParam),
			Properties: make(map[string]*JSONSchema),
		}
		r.populateStructSchemaLocked(inline, t)
		applySchemaMetadata(inline, t, c)
		return inline

	default:
		return &JSONSchema{Description: c.description}
	}
}

func (r *ContractRegistry) populateStructSchemaLocked(dst *JSONSchema, t reflect.Type) {
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		if sf.Tag.Get("path") != "" || sf.Tag.Get("query") != "" || sf.Tag.Get("header") != "" || sf.Tag.Get("cookie") != "" {
			continue
		}
		jsonName, omitEmpty, skip := parseJSONTag(sf)
		if skip {
			continue
		}
		fc := parseFieldConstraints(sf, false)
		dst.Properties[jsonName] = r.buildSchemaLocked(sf.Type, fc, false)
		if fc.required || (!omitEmpty && sf.Type.Kind() != reflect.Pointer && !fc.hasDefault && isOutputRequiredCandidate(fc)) {
			if !slices.Contains(dst.Required, jsonName) {
				dst.Required = append(dst.Required, jsonName)
			}
		}
	}
}

func isOutputRequiredCandidate(fc fieldConstraints) bool {
	return fc.required
}

func schemaType(primary string, nullable bool) any {
	if nullable {
		return []string{primary, "null"}
	}
	return primary
}

func applySchemaMetadata(s *JSONSchema, t reflect.Type, c fieldConstraints) {
	if c.description != "" {
		s.Description = c.description
	}
	if c.deprecated {
		s.Deprecated = true
	}
	if c.format != "" {
		s.Format = c.format
	}
	if c.patternRaw != "" {
		s.Pattern = c.patternRaw
	}
	if c.min != nil {
		s.Minimum = c.min
	}
	if c.max != nil {
		s.Maximum = c.max
	}
	if c.minLength != nil {
		s.MinLength = c.minLength
	}
	if c.maxLength != nil {
		s.MaxLength = c.maxLength
	}
	if c.minItems != nil {
		s.MinItems = c.minItems
	}
	if c.maxItems != nil {
		s.MaxItems = c.maxItems
	}
	if c.hasDefault {
		s.Default = coerceTagLiteral(t, c.defaultRaw)
	}
	if c.exampleRaw != "" {
		s.Example = coerceTagLiteral(t, c.exampleRaw)
	}
	if len(c.enumRaw) > 0 {
		s.Enum = make([]any, len(c.enumRaw))
		for i, raw := range c.enumRaw {
			s.Enum[i] = coerceTagLiteral(t, raw)
		}
	}
}

func coerceTagLiteral(t reflect.Type, raw string) any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Bool:
		if b, err := strconv.ParseBool(raw); err == nil {
			return b
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return n
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if n, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return n
		}
	case reflect.Float32, reflect.Float64:
		if f, err := strconv.ParseFloat(raw, 64); err == nil {
			return f
		}
	}
	return raw
}
