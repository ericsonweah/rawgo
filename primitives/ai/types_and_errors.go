package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// Sentinel errors returned by rawgo-ai operations.
var (
	// ErrProviderNotConfigured indicates the requested provider name is not registered on Client.
	ErrProviderNotConfigured = errors.New("ai: provider is not configured")

	// ErrInvalidRequest indicates a Request or EmbedRequest is nil or missing required input.
	ErrInvalidRequest = errors.New("ai: invalid or empty AI request")

	// ErrDeprecatedModel indicates a retired model identifier (e.g. gemini-2.5-*, gemini-2.0-*, gemini-1.5-*) was rejected.
	ErrDeprecatedModel = errors.New("ai: deprecated or retired model identifier rejected")

	// ErrRateLimited indicates the upstream AI provider returned HTTP 429 Too Many Requests.
	ErrRateLimited = errors.New("ai: upstream provider rate limit exceeded")

	// ErrAuthenticationFailed indicates the upstream AI provider rejected credentials (HTTP 401/403).
	ErrAuthenticationFailed = errors.New("ai: upstream provider authentication failed")

	// ErrBudgetExceeded indicates the configured token or request BudgetTracker limit was reached.
	ErrBudgetExceeded = errors.New("ai: configured token or request budget exceeded")

	// ErrUncertainOutcome indicates a streaming response disconnected after emitting partial output
	// without reaching a terminal completion frame; blind automatic replay is unsafe.
	ErrUncertainOutcome = errors.New("ai: uncertain streaming outcome after partial output")

	// ErrStructuredOutputInvalid indicates model output failed JSON Schema decoding.
	ErrStructuredOutputInvalid = errors.New("ai: structured JSON output failed decoding or validation")

	// ErrToolNotFound indicates the model invoked an unregistered function tool.
	ErrToolNotFound = errors.New("ai: invoked tool is not registered")

	// ErrToolLoopMaxTurns indicates RunToolLoop exceeded MaxTurns without reaching a final text response.
	ErrToolLoopMaxTurns = errors.New("ai: tool execution loop exceeded maximum turns")
)

// APIError represents a classified HTTP or protocol error from an upstream AI provider.
// Sensitive API keys are always scrubbed before constructing Message.
type APIError struct {
	Provider   string
	StatusCode int
	RetryAfter time.Duration
	Retryable  bool
	Message    string
	Err        error
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("ai (%s) status %d: %s", e.Provider, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("ai (%s): %s", e.Provider, e.Message)
}

func (e *APIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// IsRetryable reports whether err is safe to retry (pre-output HTTP 429 or 502/503/504, never ErrUncertainOutcome).
func IsRetryable(err error) bool {
	if err == nil || errors.Is(err, ErrUncertainOutcome) {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Retryable
	}
	return errors.Is(err, ErrRateLimited)
}

// UncertainStreamOutcomeError wraps a mid-stream failure after partial tokens or tool calls were emitted.
type UncertainStreamOutcomeError struct {
	Provider      string
	InteractionID string
	EmittedEvents int
	Cause         error
}

func (e *UncertainStreamOutcomeError) Error() string {
	return fmt.Sprintf("%s (provider=%s interaction=%q emitted_events=%d): %v",
		ErrUncertainOutcome.Error(), e.Provider, e.InteractionID, e.EmittedEvents, e.Cause)
}

func (e *UncertainStreamOutcomeError) Unwrap() error {
	return ErrUncertainOutcome
}

// RedactSecrets replaces any non-empty secret strings inside s with "[REDACTED]".
func RedactSecrets(s string, secrets ...string) string {
	out := s
	for _, sec := range secrets {
		trimmed := strings.TrimSpace(sec)
		if len(trimmed) >= 4 {
			out = strings.ReplaceAll(out, trimmed, "[REDACTED]")
		}
	}
	return out
}

// StepType identifies an entry in a multi-turn interaction timeline.
type StepType string

const (
	StepUserInput      StepType = "user_input"
	StepModelOutput    StepType = "model_output"
	StepThought        StepType = "thought"
	StepFunctionCall   StepType = "function_call"
	StepFunctionResult StepType = "function_result"
)

// ToolCall represents a structured function invocation requested by the model.
type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ToolResult represents the execution output returned to the model for a ToolCall.
type ToolResult struct {
	CallID  string          `json:"call_id"`
	Name    string          `json:"name"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error,omitempty"`
}

// Step represents one chronological step in a stateless or stateful interaction timeline.
// Thought steps preserve Opaque Signature values across multi-turn Gemini/Anthropic tool loops.
type Step struct {
	Type           StepType    `json:"type"`
	Text           string      `json:"text,omitempty"`
	ThoughtSummary string      `json:"thought_summary,omitempty"`
	Signature      string      `json:"signature,omitempty"`
	FunctionCall   *ToolCall   `json:"function_call,omitempty"`
	FunctionResult *ToolResult `json:"function_result,omitempty"`
}

// ToolSpec declares a callable function tool exposed to an AI model.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

// Request describes a provider-agnostic generation or streaming call.
type Request struct {
	Provider              string            `json:"provider,omitempty"`
	Model                 string            `json:"model,omitempty"`
	SystemInstruction     string            `json:"system_instruction,omitempty"`
	Prompt                string            `json:"prompt,omitempty"`
	Steps                 []Step            `json:"steps,omitempty"`
	PreviousInteractionID string            `json:"previous_interaction_id,omitempty"`
	Store                 *bool             `json:"store,omitempty"`
	Temperature           *float64          `json:"temperature,omitempty"`
	MaxOutputTokens       int               `json:"max_output_tokens,omitempty"`
	ThinkingLevel         string            `json:"thinking_level,omitempty"` // "minimal", "low", "medium", "high"
	ResponseSchema        map[string]any    `json:"response_schema,omitempty"`
	Tools                 []ToolSpec        `json:"tools,omitempty"`
	Metadata              map[string]string `json:"metadata,omitempty"`
}

// EffectiveSteps returns r.Steps plus a trailing StepUserInput if r.Prompt is non-empty.
func (r *Request) EffectiveSteps() []Step {
	if r == nil {
		return nil
	}
	out := make([]Step, 0, len(r.Steps)+1)
	out = append(out, r.Steps...)
	if strings.TrimSpace(r.Prompt) != "" {
		out = append(out, Step{
			Type: StepUserInput,
			Text: r.Prompt,
		})
	}
	return out
}

// Usage reports token consumption for an interaction.
type Usage struct {
	InputTokens   int64 `json:"input_tokens"`
	OutputTokens  int64 `json:"output_tokens"`
	ThoughtTokens int64 `json:"thought_tokens,omitempty"`
	TotalTokens   int64 `json:"total_tokens"`
}

// Response holds the normalized result of a synchronous or aggregated AI generation.
type Response struct {
	ID                string     `json:"id"`
	Provider          string     `json:"provider"`
	Model             string     `json:"model"`
	Text              string     `json:"text"`
	Thoughts          []string   `json:"thoughts,omitempty"`
	ThoughtSignatures []string   `json:"thought_signatures,omitempty"`
	Steps             []Step     `json:"steps,omitempty"`
	ToolCalls         []ToolCall `json:"tool_calls,omitempty"`
	Usage             Usage      `json:"usage"`
	FinishReason      string     `json:"finish_reason,omitempty"`
}

// StreamEventType classifies incremental streaming events.
type StreamEventType string

const (
	EventCreated          StreamEventType = "interaction.created"
	EventTextDelta        StreamEventType = "text.delta"
	EventThoughtDelta     StreamEventType = "thought.delta"
	EventThoughtSignature StreamEventType = "thought.signature"
	EventToolCall         StreamEventType = "tool.call"
	EventCompleted        StreamEventType = "interaction.completed"
)

// StreamEvent represents one incremental event emitted by a Stream.
type StreamEvent struct {
	Type          StreamEventType `json:"type"`
	InteractionID string          `json:"interaction_id,omitempty"`
	Model         string          `json:"model,omitempty"`
	Delta         string          `json:"delta,omitempty"`
	Signature     string          `json:"signature,omitempty"`
	ToolCall      *ToolCall       `json:"tool_call,omitempty"`
	Usage         *Usage          `json:"usage,omitempty"`
}

// Stream provides pull-based incremental consumption of streaming AI responses.
type Stream interface {
	// Next returns the next StreamEvent, or io.EOF when the stream finishes cleanly.
	Next() (StreamEvent, error)
	// Close releases underlying network resources immediately.
	Close() error
}

// EmbedRequest describes an embedding vector generation request.
type EmbedRequest struct {
	Provider             string   `json:"provider,omitempty"`
	Model                string   `json:"model,omitempty"`
	Inputs               []string `json:"inputs"`
	TaskType             string   `json:"task_type,omitempty"`
	OutputDimensionality int      `json:"output_dimensionality,omitempty"`
}

// EmbedResponse returns normalized float64 embedding vectors.
type EmbedResponse struct {
	Provider   string      `json:"provider"`
	Model      string      `json:"model"`
	Embeddings [][]float64 `json:"embeddings"`
	Usage      Usage       `json:"usage"`
}

// Provider is the pluggable interface implemented by GeminiInteractionsProvider,
// OpenAIResponsesProvider, AnthropicMessagesProvider, and local/mock drivers.
type Provider interface {
	Name() string
	Generate(ctx context.Context, req *Request) (*Response, error)
	Stream(ctx context.Context, req *Request) (Stream, error)
	Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error)
}

// BudgetConfig configures request and token ceilings on a BudgetTracker.
type BudgetConfig struct {
	MaxRequests    int64
	MaxTotalTokens int64
}

// BudgetSnapshot summarizes cumulative AI usage against configured limits.
type BudgetSnapshot struct {
	RequestsUsed    int64 `json:"requests_used"`
	MaxRequests     int64 `json:"max_requests"`
	TotalTokensUsed int64 `json:"total_tokens_used"`
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	MaxTotalTokens  int64 `json:"max_total_tokens"`
}

// BudgetTracker enforces atomic request and token ceilings across concurrent AI operations.
type BudgetTracker struct {
	cfg          BudgetConfig
	requestsUsed atomic.Int64
	inputTokens  atomic.Int64
	outputTokens atomic.Int64
	totalTokens  atomic.Int64
}

// NewBudgetTracker constructs a BudgetTracker (0 limits mean unlimited).
func NewBudgetTracker(cfg BudgetConfig) *BudgetTracker {
	return &BudgetTracker{cfg: cfg}
}

// CheckAndReserve verifies that neither MaxTotalTokens nor MaxRequests has been exhausted,
// atomically reserving 1 request slot.
func (b *BudgetTracker) CheckAndReserve() error {
	if b == nil {
		return nil
	}
	if b.cfg.MaxTotalTokens > 0 && b.totalTokens.Load() >= b.cfg.MaxTotalTokens {
		return ErrBudgetExceeded
	}
	nextReq := b.requestsUsed.Add(1)
	if b.cfg.MaxRequests > 0 && nextReq > b.cfg.MaxRequests {
		b.requestsUsed.Add(-1)
		return ErrBudgetExceeded
	}
	return nil
}

// RecordUsage records token usage reported by an AI call.
func (b *BudgetTracker) RecordUsage(u Usage) {
	if b == nil {
		return
	}
	b.inputTokens.Add(u.InputTokens)
	b.outputTokens.Add(u.OutputTokens)
	tot := u.TotalTokens
	if tot == 0 && (u.InputTokens > 0 || u.OutputTokens > 0 || u.ThoughtTokens > 0) {
		tot = u.InputTokens + u.OutputTokens + u.ThoughtTokens
	}
	b.totalTokens.Add(tot)
}

// Snapshot returns an atomic point-in-time BudgetSnapshot.
func (b *BudgetTracker) Snapshot() BudgetSnapshot {
	if b == nil {
		return BudgetSnapshot{}
	}
	return BudgetSnapshot{
		RequestsUsed:    b.requestsUsed.Load(),
		MaxRequests:     b.cfg.MaxRequests,
		TotalTokensUsed: b.totalTokens.Load(),
		InputTokens:     b.inputTokens.Load(),
		OutputTokens:    b.outputTokens.Load(),
		MaxTotalTokens:  b.cfg.MaxTotalTokens,
	}
}
