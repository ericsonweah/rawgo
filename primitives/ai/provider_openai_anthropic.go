package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAIConfig configures an OpenAIResponsesProvider (compatible with OpenAI /v1/responses and local OpenAI-compatible gateways).
type OpenAIConfig struct {
	Name           string // Optional custom provider slug (defaults to "openai")
	APIKey         string
	BaseURL        string
	DefaultModel   string
	EmbeddingModel string
	HTTPClient     *http.Client
}

func (c OpenAIConfig) String() string {
	return fmt.Sprintf("OpenAIConfig{BaseURL:%q, DefaultModel:%q, APIKey:\"[REDACTED]\"}", c.BaseURL, c.DefaultModel)
}

func (c OpenAIConfig) GoString() string { return c.String() }

// OpenAIResponsesProvider implements Provider against POST /v1/responses and POST /v1/embeddings.
type OpenAIResponsesProvider struct {
	name       string
	cfg        OpenAIConfig
	baseURL    string
	httpClient *http.Client
}

// NewOpenAIProvider constructs an OpenAIResponsesProvider.
func NewOpenAIProvider(cfg OpenAIConfig) *OpenAIResponsesProvider {
	name := strings.ToLower(strings.TrimSpace(cfg.Name))
	if name == "" {
		name = "openai"
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.openai.com"
	}
	if strings.TrimSpace(cfg.DefaultModel) == "" {
		cfg.DefaultModel = "gpt-5-mini"
	}
	if strings.TrimSpace(cfg.EmbeddingModel) == "" {
		cfg.EmbeddingModel = "text-embedding-3-small"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	return &OpenAIResponsesProvider{name: name, cfg: cfg, baseURL: base, httpClient: hc}
}

func (p *OpenAIResponsesProvider) Name() string { return p.name }

func (p *OpenAIResponsesProvider) buildResponsesBody(req *Request, stream bool) ([]byte, string, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = p.cfg.DefaultModel
	}
	items := make([]map[string]any, 0, len(req.Steps)+1)
	for _, st := range req.EffectiveSteps() {
		switch st.Type {
		case StepUserInput:
			items = append(items, map[string]any{"role": "user", "content": st.Text})
		case StepModelOutput:
			items = append(items, map[string]any{"role": "assistant", "content": st.Text})
		case StepFunctionCall:
			if st.FunctionCall != nil {
				items = append(items, map[string]any{
					"type":      "function_call",
					"call_id":   st.FunctionCall.ID,
					"name":      st.FunctionCall.Name,
					"arguments": string(st.FunctionCall.Arguments),
				})
			}
		case StepFunctionResult:
			if st.FunctionResult != nil {
				items = append(items, map[string]any{
					"type":    "function_call_output",
					"call_id": st.FunctionResult.CallID,
					"output":  string(st.FunctionResult.Content),
				})
			}
		}
	}
	payload := map[string]any{
		"model":  model,
		"input":  items,
		"stream": stream,
	}
	if req.SystemInstruction != "" {
		payload["instructions"] = req.SystemInstruction
	}
	if req.PreviousInteractionID != "" {
		payload["previous_response_id"] = req.PreviousInteractionID
	}
	if req.Store != nil {
		payload["store"] = *req.Store
	}
	if req.MaxOutputTokens > 0 {
		payload["max_output_tokens"] = req.MaxOutputTokens
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if len(req.ResponseSchema) > 0 {
		payload["text"] = map[string]any{
			"format": map[string]any{
				"type":   "json_schema",
				"name":   "structured_output",
				"strict": true,
				"schema": req.ResponseSchema,
			},
		}
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"type":        "function",
				"name":        t.Name,
				"description": t.Description,
				"parameters":  t.Parameters,
			})
		}
		payload["tools"] = tools
	}
	raw, err := json.Marshal(payload)
	return raw, model, err
}

func (p *OpenAIResponsesProvider) Generate(ctx context.Context, req *Request) (*Response, error) {
	raw, model, err := p.buildResponsesBody(req, false)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/responses", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	}
	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, &APIError{Provider: p.name, Retryable: true, Message: RedactSecrets(err.Error(), p.cfg.APIKey), Err: err}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, classifyHTTPError(p.name, resp, body, p.cfg.APIKey)
	}
	var wire struct {
		ID     string `json:"id"`
		Model  string `json:"model"`
		Output []struct {
			Type      string `json:"type"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Content   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
			TotalTokens  int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, err
	}
	if wire.Model != "" {
		model = wire.Model
	}
	out := &Response{
		ID:       wire.ID,
		Provider: p.name,
		Model:    model,
		Usage: Usage{
			InputTokens:  wire.Usage.InputTokens,
			OutputTokens: wire.Usage.OutputTokens,
			TotalTokens:  wire.Usage.TotalTokens,
		},
	}
	var b strings.Builder
	for _, item := range wire.Output {
		switch item.Type {
		case "function_call":
			args := json.RawMessage(item.Arguments)
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			tc := ToolCall{ID: item.CallID, Name: item.Name, Arguments: args}
			out.ToolCalls = append(out.ToolCalls, tc)
			out.Steps = append(out.Steps, Step{Type: StepFunctionCall, FunctionCall: &tc})
		case "message", "":
			for _, c := range item.Content {
				b.WriteString(c.Text)
			}
		}
	}
	out.Text = b.String()
	if out.Text != "" {
		out.Steps = append(out.Steps, Step{Type: StepModelOutput, Text: out.Text})
	}
	return out, nil
}

func (p *OpenAIResponsesProvider) Stream(ctx context.Context, req *Request) (Stream, error) {
	raw, model, err := p.buildResponsesBody(req, true)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/responses", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if p.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	}
	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, &APIError{Provider: p.name, Retryable: true, Message: RedactSecrets(err.Error(), p.cfg.APIKey), Err: err}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, classifyHTTPError(p.name, resp, errBody, p.cfg.APIKey)
	}
	return &openAISSEStream{provider: p.name, body: resp.Body, dec: newSSEDecoder(resp.Body), model: model}, nil
}

type openAISSEStream struct {
	provider  string
	body      io.ReadCloser
	dec       *sseDecoder
	model     string
	respID    string
	emitted   int
	completed bool
}

func (s *openAISSEStream) Next() (StreamEvent, error) {
	for {
		frame, err := s.dec.nextFrame()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if s.completed {
					return StreamEvent{}, io.EOF
				}
				if s.emitted > 0 {
					return StreamEvent{}, &UncertainStreamOutcomeError{
						Provider:      s.provider,
						InteractionID: s.respID,
						EmittedEvents: s.emitted,
						Cause:         io.ErrUnexpectedEOF,
					}
				}
				return StreamEvent{}, io.ErrUnexpectedEOF
			}
			if s.emitted > 0 && !s.completed {
				return StreamEvent{}, &UncertainStreamOutcomeError{
					Provider:      s.provider,
					InteractionID: s.respID,
					EmittedEvents: s.emitted,
					Cause:         err,
				}
			}
			return StreamEvent{}, err
		}
		if frame.Data == "[DONE]" {
			s.completed = true
			return StreamEvent{}, io.EOF
		}
		var env struct {
			Type     string `json:"type"`
			Delta    string `json:"delta"`
			Response struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage *struct {
					InputTokens  int64 `json:"input_tokens"`
					OutputTokens int64 `json:"output_tokens"`
					TotalTokens  int64 `json:"total_tokens"`
				} `json:"usage"`
			} `json:"response"`
		}
		if err := json.Unmarshal([]byte(frame.Data), &env); err != nil {
			return StreamEvent{}, err
		}
		evType := env.Type
		if evType == "" {
			evType = frame.Event
		}
		switch evType {
		case "response.created":
			s.respID = env.Response.ID
			if env.Response.Model != "" {
				s.model = env.Response.Model
			}
			return StreamEvent{Type: EventCreated, InteractionID: s.respID, Model: s.model}, nil
		case "response.output_text.delta":
			s.emitted++
			return StreamEvent{Type: EventTextDelta, InteractionID: s.respID, Model: s.model, Delta: env.Delta}, nil
		case "response.completed":
			s.completed = true
			var u *Usage
			if env.Response.Usage != nil {
				u = &Usage{
					InputTokens:  env.Response.Usage.InputTokens,
					OutputTokens: env.Response.Usage.OutputTokens,
					TotalTokens:  env.Response.Usage.TotalTokens,
				}
			}
			return StreamEvent{Type: EventCompleted, InteractionID: s.respID, Model: s.model, Usage: u}, nil
		}
	}
}

func (s *openAISSEStream) Close() error { return s.body.Close() }

func (p *OpenAIResponsesProvider) Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = p.cfg.EmbeddingModel
	}
	bodyMap := map[string]any{"model": model, "input": req.Inputs}
	if req.OutputDimensionality > 0 {
		bodyMap["dimensions"] = req.OutputDimensionality
	}
	raw, _ := json.Marshal(bodyMap)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/embeddings", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	}
	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, &APIError{Provider: p.name, Retryable: true, Message: RedactSecrets(err.Error(), p.cfg.APIKey), Err: err}
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, classifyHTTPError(p.name, resp, respBytes, p.cfg.APIKey)
	}
	var parsed struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int64 `json:"prompt_tokens"`
			TotalTokens  int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, err
	}
	vecs := make([][]float64, 0, len(parsed.Data))
	for _, d := range parsed.Data {
		vecs = append(vecs, d.Embedding)
	}
	return &EmbedResponse{
		Provider:   p.name,
		Model:      model,
		Embeddings: vecs,
		Usage:      Usage{InputTokens: parsed.Usage.PromptTokens, TotalTokens: parsed.Usage.TotalTokens},
	}, nil
}

// AnthropicConfig configures an AnthropicMessagesProvider.
type AnthropicConfig struct {
	APIKey       string
	BaseURL      string
	DefaultModel string
	HTTPClient   *http.Client
}

func (c AnthropicConfig) String() string {
	return fmt.Sprintf("AnthropicConfig{BaseURL:%q, DefaultModel:%q, APIKey:\"[REDACTED]\"}", c.BaseURL, c.DefaultModel)
}

func (c AnthropicConfig) GoString() string { return c.String() }

// AnthropicMessagesProvider implements Provider against POST /v1/messages (anthropic-version: 2023-06-01).
type AnthropicMessagesProvider struct {
	cfg        AnthropicConfig
	baseURL    string
	httpClient *http.Client
}

// NewAnthropicProvider constructs an AnthropicMessagesProvider.
func NewAnthropicProvider(cfg AnthropicConfig) *AnthropicMessagesProvider {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	if strings.TrimSpace(cfg.DefaultModel) == "" {
		cfg.DefaultModel = "claude-sonnet-4-6"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	return &AnthropicMessagesProvider{cfg: cfg, baseURL: base, httpClient: hc}
}

func (p *AnthropicMessagesProvider) Name() string { return "anthropic" }

func (p *AnthropicMessagesProvider) buildMessagesBody(req *Request, stream bool) ([]byte, string, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = p.cfg.DefaultModel
	}
	maxToks := req.MaxOutputTokens
	if maxToks <= 0 {
		maxToks = 2048
	}
	msgs := make([]map[string]any, 0, len(req.Steps)+1)
	for _, st := range req.EffectiveSteps() {
		switch st.Type {
		case StepUserInput:
			msgs = append(msgs, map[string]any{"role": "user", "content": st.Text})
		case StepModelOutput:
			msgs = append(msgs, map[string]any{"role": "assistant", "content": st.Text})
		case StepFunctionCall:
			if st.FunctionCall != nil {
				var input any = map[string]any{}
				_ = json.Unmarshal(st.FunctionCall.Arguments, &input)
				msgs = append(msgs, map[string]any{
					"role": "assistant",
					"content": []map[string]any{{
						"type":  "tool_use",
						"id":    st.FunctionCall.ID,
						"name":  st.FunctionCall.Name,
						"input": input,
					}},
				})
			}
		case StepFunctionResult:
			if st.FunctionResult != nil {
				msgs = append(msgs, map[string]any{
					"role": "user",
					"content": []map[string]any{{
						"type":        "tool_result",
						"tool_use_id": st.FunctionResult.CallID,
						"content":     string(st.FunctionResult.Content),
						"is_error":    st.FunctionResult.IsError,
					}},
				})
			}
		}
	}
	payload := map[string]any{
		"model":      model,
		"max_tokens": maxToks,
		"messages":   msgs,
		"stream":     stream,
	}
	if req.SystemInstruction != "" {
		payload["system"] = req.SystemInstruction
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"name":         t.Name,
				"description":  t.Description,
				"input_schema": t.Parameters,
			})
		}
		payload["tools"] = tools
	}
	raw, err := json.Marshal(payload)
	return raw, model, err
}

func (p *AnthropicMessagesProvider) Generate(ctx context.Context, req *Request) (*Response, error) {
	raw, model, err := p.buildMessagesBody(req, false)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	if p.cfg.APIKey != "" {
		httpReq.Header.Set("x-api-key", p.cfg.APIKey)
	}
	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, &APIError{Provider: "anthropic", Retryable: true, Message: RedactSecrets(err.Error(), p.cfg.APIKey), Err: err}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, classifyHTTPError("anthropic", resp, body, p.cfg.APIKey)
	}
	var wire struct {
		ID         string `json:"id"`
		Model      string `json:"model"`
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Thinking  string          `json:"thinking"`
			Signature string          `json:"signature"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
		} `json:"content"`
		Usage struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, err
	}
	if wire.Model != "" {
		model = wire.Model
	}
	out := &Response{
		ID:           wire.ID,
		Provider:     "anthropic",
		Model:        model,
		FinishReason: wire.StopReason,
		Usage: Usage{
			InputTokens:  wire.Usage.InputTokens,
			OutputTokens: wire.Usage.OutputTokens,
			TotalTokens:  wire.Usage.InputTokens + wire.Usage.OutputTokens,
		},
	}
	var b strings.Builder
	for _, blk := range wire.Content {
		switch blk.Type {
		case "thinking":
			out.Thoughts = append(out.Thoughts, blk.Thinking)
			out.ThoughtSignatures = append(out.ThoughtSignatures, blk.Signature)
			out.Steps = append(out.Steps, Step{Type: StepThought, ThoughtSummary: blk.Thinking, Signature: blk.Signature})
		case "tool_use":
			in := blk.Input
			if len(in) == 0 {
				in = json.RawMessage(`{}`)
			}
			tc := ToolCall{ID: blk.ID, Name: blk.Name, Arguments: in}
			out.ToolCalls = append(out.ToolCalls, tc)
			out.Steps = append(out.Steps, Step{Type: StepFunctionCall, FunctionCall: &tc})
		case "text":
			b.WriteString(blk.Text)
			out.Steps = append(out.Steps, Step{Type: StepModelOutput, Text: blk.Text})
		}
	}
	out.Text = b.String()
	return out, nil
}

func (p *AnthropicMessagesProvider) Stream(ctx context.Context, req *Request) (Stream, error) {
	raw, model, err := p.buildMessagesBody(req, true)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	if p.cfg.APIKey != "" {
		httpReq.Header.Set("x-api-key", p.cfg.APIKey)
	}
	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, &APIError{Provider: "anthropic", Retryable: true, Message: RedactSecrets(err.Error(), p.cfg.APIKey), Err: err}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, classifyHTTPError("anthropic", resp, errBody, p.cfg.APIKey)
	}
	return &anthropicSSEStream{body: resp.Body, dec: newSSEDecoder(resp.Body), model: model}, nil
}

type anthropicSSEStream struct {
	body      io.ReadCloser
	dec       *sseDecoder
	model     string
	msgID     string
	usage     Usage
	emitted   int
	completed bool
}

func (s *anthropicSSEStream) Next() (StreamEvent, error) {
	for {
		frame, err := s.dec.nextFrame()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if s.completed {
					return StreamEvent{}, io.EOF
				}
				if s.emitted > 0 {
					return StreamEvent{}, &UncertainStreamOutcomeError{
						Provider:      "anthropic",
						InteractionID: s.msgID,
						EmittedEvents: s.emitted,
						Cause:         io.ErrUnexpectedEOF,
					}
				}
				return StreamEvent{}, io.ErrUnexpectedEOF
			}
			if s.emitted > 0 && !s.completed {
				return StreamEvent{}, &UncertainStreamOutcomeError{
					Provider:      "anthropic",
					InteractionID: s.msgID,
					EmittedEvents: s.emitted,
					Cause:         err,
				}
			}
			return StreamEvent{}, err
		}
		var env struct {
			Type    string `json:"type"`
			Message struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage struct {
					InputTokens  int64 `json:"input_tokens"`
					OutputTokens int64 `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
			Delta struct {
				Type      string `json:"type"`
				Text      string `json:"text"`
				Thinking  string `json:"thinking"`
				Signature string `json:"signature"`
			} `json:"delta"`
			Usage struct {
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(frame.Data), &env); err != nil {
			return StreamEvent{}, err
		}
		evType := env.Type
		if evType == "" {
			evType = frame.Event
		}
		switch evType {
		case "message_start":
			s.msgID = env.Message.ID
			if env.Message.Model != "" {
				s.model = env.Message.Model
			}
			s.usage.InputTokens = env.Message.Usage.InputTokens
			return StreamEvent{Type: EventCreated, InteractionID: s.msgID, Model: s.model}, nil
		case "content_block_delta":
			switch env.Delta.Type {
			case "text_delta":
				s.emitted++
				return StreamEvent{Type: EventTextDelta, InteractionID: s.msgID, Model: s.model, Delta: env.Delta.Text}, nil
			case "thinking_delta":
				s.emitted++
				return StreamEvent{Type: EventThoughtDelta, InteractionID: s.msgID, Model: s.model, Delta: env.Delta.Thinking}, nil
			case "signature_delta":
				s.emitted++
				return StreamEvent{Type: EventThoughtSignature, InteractionID: s.msgID, Model: s.model, Signature: env.Delta.Signature}, nil
			}
		case "message_delta":
			if env.Usage.OutputTokens > 0 {
				s.usage.OutputTokens = env.Usage.OutputTokens
				s.usage.TotalTokens = s.usage.InputTokens + s.usage.OutputTokens
			}
		case "message_stop":
			s.completed = true
			u := s.usage
			if u.TotalTokens == 0 {
				u.TotalTokens = u.InputTokens + u.OutputTokens
			}
			return StreamEvent{Type: EventCompleted, InteractionID: s.msgID, Model: s.model, Usage: &u}, nil
		}
	}
}

func (s *anthropicSSEStream) Close() error { return s.body.Close() }

func (p *AnthropicMessagesProvider) Embed(_ context.Context, _ *EmbedRequest) (*EmbedResponse, error) {
	return nil, &APIError{
		Provider:  "anthropic",
		Retryable: false,
		Message:   "Anthropic Messages API does not expose a native embeddings endpoint; route Embed requests to gemini or openai",
	}
}
