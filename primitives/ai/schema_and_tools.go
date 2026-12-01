package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// SchemaFor derives a strict JSON Schema draft-2020-12 object map for Go type T.
// Struct fields honor `json:"name,omitempty"` and `ai:"description=...,enum=a|b|c,required"`.
func SchemaFor[T any]() (map[string]any, error) {
	var zero T
	t := reflect.TypeOf(zero)
	if t == nil {
		t = reflect.TypeFor[T]()
	}
	return SchemaFromType(t)
}

var schemaCache sync.Map // map[reflect.Type]map[string]any

func cloneSchemaValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		return cloneSchemaMap(tv)
	case []string:
		return slices.Clone(tv)
	case []any:
		out := make([]any, len(tv))
		for i, elem := range tv {
			out[i] = cloneSchemaValue(elem)
		}
		return out
	default:
		return v
	}
}

func cloneSchemaMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = cloneSchemaValue(v)
	}
	return out
}

// SchemaFromType derives a JSON Schema map from reflect.Type t, caching reflection metadata
// across repeated calls while returning an isolated mutable map copy.
func SchemaFromType(t reflect.Type) (map[string]any, error) {
	if t == nil {
		return nil, ErrInvalidRequest
	}
	if cached, ok := schemaCache.Load(t); ok {
		return cloneSchemaMap(cached.(map[string]any)), nil
	}
	seen := make(map[reflect.Type]bool)
	built, err := buildTypeSchema(t, seen)
	if err != nil {
		return nil, err
	}
	schemaCache.Store(t, built)
	return cloneSchemaMap(built), nil
}

func buildTypeSchema(t reflect.Type, seen map[reflect.Type]bool) (map[string]any, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}, nil
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}, nil
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}, nil
	case reflect.Slice, reflect.Array:
		items, err := buildTypeSchema(t.Elem(), seen)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"type":  "array",
			"items": items,
		}, nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("ai: unsupported non-string map key %s in schema", t.Key())
		}
		valSchema, err := buildTypeSchema(t.Elem(), seen)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"type":                 "object",
			"additionalProperties": valSchema,
		}, nil
	case reflect.Struct:
		if t == reflect.TypeFor[time.Time]() {
			return map[string]any{"type": "string", "format": "date-time"}, nil
		}
		if seen[t] {
			return map[string]any{"type": "object"}, nil
		}
		seen[t] = true
		defer delete(seen, t)

		props := make(map[string]any)
		required := make([]string, 0, t.NumField())
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			jsonTag := f.Tag.Get("json")
			if jsonTag == "-" {
				continue
			}
			name, tagOpts, _ := strings.Cut(jsonTag, ",")
			if name == "" {
				name = f.Name
			}
			omitEmpty := strings.Contains(tagOpts, "omitempty")

			fieldSchema, err := buildTypeSchema(f.Type, seen)
			if err != nil {
				return nil, err
			}
			explicitReq := applyAITagMetadata(fieldSchema, f.Tag.Get("ai"))
			props[name] = fieldSchema
			if explicitReq || (!omitEmpty && f.Type.Kind() != reflect.Pointer) {
				required = append(required, name)
			}
		}
		out := map[string]any{
			"type":                 "object",
			"properties":           props,
			"additionalProperties": false,
		}
		if len(required) > 0 {
			out["required"] = required
		}
		return out, nil
	default:
		return map[string]any{"type": "string"}, nil
	}
}

func applyAITagMetadata(schema map[string]any, rawTag string) bool {
	if strings.TrimSpace(rawTag) == "" {
		return false
	}
	explicitRequired := false
	for _, part := range strings.Split(rawTag, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == "required" {
			explicitRequired = true
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "description":
			schema["description"] = strings.TrimSpace(v)
		case "enum":
			vals := strings.Split(v, "|")
			clean := make([]string, 0, len(vals))
			for _, item := range vals {
				if trimmed := strings.TrimSpace(item); trimmed != "" {
					clean = append(clean, trimmed)
				}
			}
			if len(clean) > 0 {
				schema["enum"] = clean
			}
		}
	}
	return explicitRequired
}

// ClientConfig configures a multi-provider AI Client.
type ClientConfig struct {
	DefaultProvider string
	Providers       []Provider
	Budget          *BudgetTracker
	OnInteraction   func(event InteractionTelemetry)
}

// InteractionTelemetry is emitted after completed or failed AI calls (always free of API keys).
type InteractionTelemetry struct {
	Provider string
	Model    string
	Stream   bool
	Usage    Usage
	Duration time.Duration
	Err      error
}

// Client coordinates AI providers, budget governance, structured outputs, and multi-turn tool loops.
// Importing or constructing Client starts zero background goroutines or network connections.
type Client struct {
	mu              sync.RWMutex
	defaultProvider string
	providers       map[string]Provider
	budget          *BudgetTracker
	onInteraction   func(event InteractionTelemetry)
}

// NewClient constructs a configured multi-provider AI Client.
func NewClient(cfg ClientConfig) (*Client, error) {
	c := &Client{
		defaultProvider: strings.ToLower(strings.TrimSpace(cfg.DefaultProvider)),
		providers:       make(map[string]Provider, len(cfg.Providers)),
		budget:          cfg.Budget,
		onInteraction:   cfg.OnInteraction,
	}
	for _, p := range cfg.Providers {
		if p == nil {
			continue
		}
		c.RegisterProvider(p)
	}
	return c, nil
}

// RegisterProvider adds or replaces a Provider on Client.
func (c *Client) RegisterProvider(p Provider) {
	if p == nil {
		return
	}
	name := strings.ToLower(strings.TrimSpace(p.Name()))
	if name == "" {
		return
	}
	c.mu.Lock()
	c.providers[name] = p
	if c.defaultProvider == "" {
		c.defaultProvider = name
	}
	c.mu.Unlock()
}

// ProviderNames returns all registered provider names in sorted order.
func (c *Client) ProviderNames() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	names := make([]string, 0, len(c.providers))
	for k := range c.providers {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

// Budget returns the client's configured *BudgetTracker (if any).
func (c *Client) Budget() *BudgetTracker {
	return c.budget
}

func (c *Client) resolveProvider(requested string) (Provider, error) {
	name := strings.ToLower(strings.TrimSpace(requested))
	c.mu.RLock()
	defer c.mu.RUnlock()
	if name == "" {
		name = c.defaultProvider
	}
	p, ok := c.providers[name]
	if !ok {
		return nil, ErrProviderNotConfigured
	}
	return p, nil
}

// Generate executes a synchronous generation request through the resolved Provider.
func (c *Client) Generate(ctx context.Context, req *Request) (*Response, error) {
	if req == nil || (strings.TrimSpace(req.Prompt) == "" && len(req.Steps) == 0) {
		return nil, ErrInvalidRequest
	}
	p, err := c.resolveProvider(req.Provider)
	if err != nil {
		return nil, err
	}
	if err := c.budget.CheckAndReserve(); err != nil {
		return nil, err
	}
	start := time.Now()
	resp, err := p.Generate(ctx, req)
	var usage Usage
	model := req.Model
	if resp != nil {
		usage = resp.Usage
		if resp.Model != "" {
			model = resp.Model
		}
		c.budget.RecordUsage(usage)
	}
	if c.onInteraction != nil {
		c.onInteraction(InteractionTelemetry{
			Provider: p.Name(),
			Model:    model,
			Stream:   false,
			Usage:    usage,
			Duration: time.Since(start),
			Err:      err,
		})
	}
	return resp, err
}

// Stream starts an incremental streaming interaction through the resolved Provider,
// automatically recording final token usage into BudgetTracker when EventCompleted arrives.
func (c *Client) Stream(ctx context.Context, req *Request) (Stream, error) {
	if req == nil || (strings.TrimSpace(req.Prompt) == "" && len(req.Steps) == 0) {
		return nil, ErrInvalidRequest
	}
	p, err := c.resolveProvider(req.Provider)
	if err != nil {
		return nil, err
	}
	if err := c.budget.CheckAndReserve(); err != nil {
		return nil, err
	}
	start := time.Now()
	rawStream, err := p.Stream(ctx, req)
	if err != nil {
		if c.onInteraction != nil {
			c.onInteraction(InteractionTelemetry{
				Provider: p.Name(),
				Model:    req.Model,
				Stream:   true,
				Duration: time.Since(start),
				Err:      err,
			})
		}
		return nil, err
	}
	return &meteredStream{
		inner:    rawStream,
		client:   c,
		provider: p.Name(),
		model:    req.Model,
		start:    start,
	}, nil
}

type meteredStream struct {
	inner    Stream
	client   *Client
	provider string
	model    string
	start    time.Time
	recorded bool
}

func (m *meteredStream) Next() (StreamEvent, error) {
	ev, err := m.inner.Next()
	if err == nil && ev.Type == EventCompleted && ev.Usage != nil && !m.recorded {
		m.recorded = true
		m.client.budget.RecordUsage(*ev.Usage)
		if m.client.onInteraction != nil {
			m.client.onInteraction(InteractionTelemetry{
				Provider: m.provider,
				Model:    m.model,
				Stream:   true,
				Usage:    *ev.Usage,
				Duration: time.Since(m.start),
			})
		}
	} else if err != nil && !m.recorded {
		m.recorded = true
		// io.EOF without error is normal after EventCompleted.
		if m.client.onInteraction != nil && !errors.Is(err, io.EOF) {
			m.client.onInteraction(InteractionTelemetry{
				Provider: m.provider,
				Model:    m.model,
				Stream:   true,
				Duration: time.Since(m.start),
				Err:      err,
			})
		}
	}
	return ev, err
}

func (m *meteredStream) Close() error {
	return m.inner.Close()
}

// Embed generates vector embeddings through the resolved Provider.
func (c *Client) Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error) {
	if req == nil || len(req.Inputs) == 0 {
		return nil, ErrInvalidRequest
	}
	p, err := c.resolveProvider(req.Provider)
	if err != nil {
		return nil, err
	}
	if err := c.budget.CheckAndReserve(); err != nil {
		return nil, err
	}
	resp, err := p.Embed(ctx, req)
	if resp != nil {
		c.budget.RecordUsage(resp.Usage)
	}
	return resp, err
}

// GenerateStructured derives a strict JSON Schema for T, executes req via client.Generate,
// and strictly unmarshals the JSON output into *T (rejecting unknown fields).
func GenerateStructured[T any](ctx context.Context, client *Client, req *Request) (*T, *Response, error) {
	if client == nil || req == nil {
		return nil, nil, ErrInvalidRequest
	}
	schema, err := SchemaFor[T]()
	if err != nil {
		return nil, nil, err
	}
	cloned := *req
	cloned.ResponseSchema = schema

	resp, err := client.Generate(ctx, &cloned)
	if err != nil {
		return nil, nil, err
	}
	cleanJSON := stripMarkdownJSONFence(resp.Text)
	dec := json.NewDecoder(bytes.NewReader([]byte(cleanJSON)))
	dec.DisallowUnknownFields()
	var out T
	if err := dec.Decode(&out); err != nil {
		return nil, resp, fmt.Errorf("%w: %v", ErrStructuredOutputInvalid, err)
	}
	return &out, resp, nil
}

func stripMarkdownJSONFence(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "```") {
		if nl := strings.IndexByte(trimmed, '\n'); nl >= 0 {
			trimmed = strings.TrimSpace(trimmed[nl+1:])
		}
		trimmed = strings.TrimSpace(strings.TrimSuffix(trimmed, "```"))
	}
	return trimmed
}

// ToolHandler executes a model-invoked function tool and returns a JSON-serializable result.
type ToolHandler func(ctx context.Context, args json.RawMessage) (any, error)

// ToolRegistry binds ToolSpec declarations to Go ToolHandler functions and optional approval policies.
type ToolRegistry struct {
	mu       sync.RWMutex
	specs    []ToolSpec
	handlers map[string]ToolHandler
	policies map[string]ToolApprovalPolicy
}

// NewToolRegistry creates an empty ToolRegistry with zero global state.
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{
		handlers: make(map[string]ToolHandler),
		policies: make(map[string]ToolApprovalPolicy),
	}
}

// Register adds a ToolSpec and its handler to the registry.
func (r *ToolRegistry) Register(spec ToolSpec, handler ToolHandler) {
	if strings.TrimSpace(spec.Name) == "" || handler == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.handlers[spec.Name]; !exists {
		r.specs = append(r.specs, spec)
	}
	r.handlers[spec.Name] = handler
}

// Specs returns a copy of all registered ToolSpecs.
func (r *ToolRegistry) Specs() []ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.specs)
}

// ToolLoopOptions bounds automatic multi-turn function tool execution.
type ToolLoopOptions struct {
	MaxTurns        int
	PerToolTimeout  time.Duration
	MaxConcurrency  int           // Bounded parallel tool fan-out per turn (defaults to min(len(calls), 8); set 1 for serial)
	DeadlineReserve time.Duration // Minimum parent ctx deadline budget reserved for final model synthesis
}

// RunToolLoop executes req and automatically dispatches model-requested ToolCalls against registry
// across up to opts.MaxTurns rounds, preserving StepThought signatures and chronological step order.
func RunToolLoop(ctx context.Context, client *Client, req *Request, registry *ToolRegistry, opts ToolLoopOptions) (*Response, error) {
	if client == nil || req == nil || registry == nil {
		return nil, ErrInvalidRequest
	}
	maxTurns := opts.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 8
	}
	perToolTimeout := opts.PerToolTimeout
	if perToolTimeout <= 0 {
		perToolTimeout = 15 * time.Second
	}

	steps := req.EffectiveSteps()
	tools := req.Tools
	if len(tools) == 0 {
		tools = registry.Specs()
	}

	var cumulativeUsage Usage
	for turn := 0; turn < maxTurns; turn++ {
		turnReq := *req
		turnReq.Prompt = ""
		turnReq.Steps = slices.Clone(steps)
		turnReq.Tools = tools

		resp, err := client.Generate(ctx, &turnReq)
		if err != nil {
			return nil, err
		}
		cumulativeUsage.InputTokens += resp.Usage.InputTokens
		cumulativeUsage.OutputTokens += resp.Usage.OutputTokens
		cumulativeUsage.ThoughtTokens += resp.Usage.ThoughtTokens
		cumulativeUsage.TotalTokens += resp.Usage.TotalTokens

		if len(resp.Steps) > 0 {
			steps = append(steps, resp.Steps...)
		} else {
			for i, th := range resp.Thoughts {
				sig := ""
				if i < len(resp.ThoughtSignatures) {
					sig = resp.ThoughtSignatures[i]
				}
				steps = append(steps, Step{Type: StepThought, ThoughtSummary: th, Signature: sig})
			}
			for _, tc := range resp.ToolCalls {
				tcCopy := tc
				steps = append(steps, Step{Type: StepFunctionCall, FunctionCall: &tcCopy})
			}
			if resp.Text != "" {
				steps = append(steps, Step{Type: StepModelOutput, Text: resp.Text})
			}
		}

		if len(resp.ToolCalls) == 0 {
			resp.Steps = steps
			resp.Usage = cumulativeUsage
			return resp, nil
		}

		batchSteps := registry.ExecuteBatch(ctx, resp.ToolCalls, BatchToolOptions{
			MaxConcurrency:  opts.MaxConcurrency,
			PerToolTimeout:  perToolTimeout,
			DeadlineReserve: opts.DeadlineReserve,
		})
		steps = append(steps, batchSteps...)
	}
	return nil, ErrToolLoopMaxTurns
}

func executeSingleToolSafely(ctx context.Context, registry *ToolRegistry, tc ToolCall, timeout time.Duration) Step {
	registry.mu.RLock()
	handler, ok := registry.handlers[tc.Name]
	registry.mu.RUnlock()

	if !ok {
		rawErr, _ := json.Marshal(map[string]string{"error": ErrToolNotFound.Error() + ": " + tc.Name})
		return Step{
			Type: StepFunctionResult,
			FunctionResult: &ToolResult{
				CallID:  tc.ID,
				Name:    tc.Name,
				Content: rawErr,
				IsError: true,
			},
		}
	}

	tCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var out any
	var execErr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				execErr = fmt.Errorf("tool panic recovered: %v", r)
			}
		}()
		out, execErr = handler(tCtx, tc.Arguments)
	}()

	if execErr != nil {
		rawErr, _ := json.Marshal(map[string]string{"error": execErr.Error()})
		return Step{
			Type: StepFunctionResult,
			FunctionResult: &ToolResult{
				CallID:  tc.ID,
				Name:    tc.Name,
				Content: rawErr,
				IsError: true,
			},
		}
	}

	encoded, err := json.Marshal(out)
	if err != nil {
		rawErr, _ := json.Marshal(map[string]string{"error": err.Error()})
		return Step{
			Type: StepFunctionResult,
			FunctionResult: &ToolResult{
				CallID:  tc.ID,
				Name:    tc.Name,
				Content: rawErr,
				IsError: true,
			},
		}
	}
	return Step{
		Type: StepFunctionResult,
		FunctionResult: &ToolResult{
			CallID:  tc.ID,
			Name:    tc.Name,
			Content: encoded,
		},
	}
}
