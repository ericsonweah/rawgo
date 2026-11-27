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

const (
	// DefaultGeminiModel is the current general-purpose multimodal and agentic Gemini model.
	DefaultGeminiModel = "gemini-3.8-flash"
	// GeminiProModel is the current complex-reasoning Gemini model.
	GeminiProModel = "gemini-4-argon"
	// GeminiFlashLiteModel is the current high-volume, low-latency Gemini model.
	GeminiFlashLiteModel = "gemini-3.5-flash-lite"
	// DefaultGeminiEmbeddingModel is the current multimodal Gemini embedding model.
	DefaultGeminiEmbeddingModel = "gemini-embedding-2"

	defaultGeminiBaseURL     = "https://generativelanguage.googleapis.com"
	geminiInteractionsAPIRev = "2026-05-20"
)

// GeminiConfig configures a GeminiInteractionsProvider.
type GeminiConfig struct {
	APIKey         string
	BaseURL        string
	DefaultModel   string
	EmbeddingModel string
	HTTPClient     *http.Client
}

// String redacts APIKey.
func (c GeminiConfig) String() string {
	return fmt.Sprintf("GeminiConfig{BaseURL:%q, DefaultModel:%q, APIKey:\"[REDACTED]\"}", c.BaseURL, c.DefaultModel)
}

// GoString redacts APIKey.
func (c GeminiConfig) GoString() string {
	return c.String()
}

// ValidateGeminiModel enforces current Gemini model identifiers and rejects retired legacy models.
func ValidateGeminiModel(model string) (string, error) {
	m := strings.TrimSpace(model)
	if m == "" {
		return DefaultGeminiModel, nil
	}
	lower := strings.ToLower(m)
	if strings.HasPrefix(lower, "gemini-2.5") ||
		strings.HasPrefix(lower, "gemini-2.0") ||
		strings.HasPrefix(lower, "gemini-1.5") ||
		strings.HasPrefix(lower, "gemini-1.0") ||
		lower == "gemini-pro" {
		return "", fmt.Errorf("%w: %q (use %q or %q)", ErrDeprecatedModel, m, DefaultGeminiModel, GeminiProModel)
	}
	return m, nil
}

// GeminiInteractionsProvider implements Provider against the modern Google Gemini Interactions API
// (POST /v1beta/interactions with Api-Revision: 2026-05-20 and May 2026+ response_format schema).
type GeminiInteractionsProvider struct {
	cfg        GeminiConfig
	baseURL    string
	httpClient *http.Client
}

// NewGeminiProvider constructs a zero-dependency GeminiInteractionsProvider.
func NewGeminiProvider(cfg GeminiConfig) *GeminiInteractionsProvider {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = defaultGeminiBaseURL
	}
	if strings.TrimSpace(cfg.DefaultModel) == "" {
		cfg.DefaultModel = DefaultGeminiModel
	}
	if strings.TrimSpace(cfg.EmbeddingModel) == "" {
		cfg.EmbeddingModel = DefaultGeminiEmbeddingModel
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	return &GeminiInteractionsProvider{
		cfg:        cfg,
		baseURL:    base,
		httpClient: hc,
	}
}

func (p *GeminiInteractionsProvider) Name() string {
	return "gemini"
}

func (p *GeminiInteractionsProvider) buildInteractionsBody(req *Request, stream bool) ([]byte, string, error) {
	modelName := req.Model
	if strings.TrimSpace(modelName) == "" {
		modelName = p.cfg.DefaultModel
	}
	validModel, err := ValidateGeminiModel(modelName)
	if err != nil {
		return nil, "", err
	}

	wireSteps := make([]map[string]any, 0, len(req.Steps)+1)
	for _, st := range req.EffectiveSteps() {
		switch st.Type {
		case StepUserInput:
			wireSteps = append(wireSteps, map[string]any{
				"type":    "user_input",
				"content": []map[string]any{{"type": "text", "text": st.Text}},
			})
		case StepModelOutput:
			wireSteps = append(wireSteps, map[string]any{
				"type":    "model_output",
				"content": []map[string]any{{"type": "text", "text": st.Text}},
			})
		case StepThought:
			stepMap := map[string]any{
				"type":    "thought",
				"summary": st.ThoughtSummary,
			}
			if st.Signature != "" {
				stepMap["signature"] = st.Signature
			}
			wireSteps = append(wireSteps, stepMap)
		case StepFunctionCall:
			if st.FunctionCall != nil {
				var args any = map[string]any{}
				if len(st.FunctionCall.Arguments) > 0 {
					_ = json.Unmarshal(st.FunctionCall.Arguments, &args)
				}
				wireSteps = append(wireSteps, map[string]any{
					"type": "function_call",
					"id":   st.FunctionCall.ID,
					"name": st.FunctionCall.Name,
					"args": args,
				})
			}
		case StepFunctionResult:
			if st.FunctionResult != nil {
				var resObj any = string(st.FunctionResult.Content)
				if len(st.FunctionResult.Content) > 0 {
					_ = json.Unmarshal(st.FunctionResult.Content, &resObj)
				}
				wireSteps = append(wireSteps, map[string]any{
					"type":     "function_result",
					"call_id":  st.FunctionResult.CallID,
					"name":     st.FunctionResult.Name,
					"result":   resObj,
					"is_error": st.FunctionResult.IsError,
				})
			}
		}
	}

	payload := map[string]any{
		"model":  validModel,
		"stream": stream,
		"input": map[string]any{
			"steps": wireSteps,
		},
	}
	if req.Store != nil {
		payload["store"] = *req.Store
	}
	if req.PreviousInteractionID != "" {
		payload["previous_interaction_id"] = req.PreviousInteractionID
	}
	if strings.TrimSpace(req.SystemInstruction) != "" {
		payload["system_instruction"] = req.SystemInstruction
	}

	genCfg := map[string]any{}
	if req.Temperature != nil {
		genCfg["temperature"] = *req.Temperature
	}
	if req.MaxOutputTokens > 0 {
		genCfg["max_output_tokens"] = req.MaxOutputTokens
	}
	if strings.TrimSpace(req.ThinkingLevel) != "" {
		genCfg["thinking_config"] = map[string]any{
			"thinking_level": strings.ToLower(strings.TrimSpace(req.ThinkingLevel)),
		}
	}
	if len(genCfg) > 0 {
		payload["generation_config"] = genCfg
	}

	// May 2026+ Gemini Interactions structured output wire contract:
	// response_format: {"type": "text", "mime_type": "application/json", "schema": {...}}
	if len(req.ResponseSchema) > 0 {
		payload["response_format"] = map[string]any{
			"type":      "text",
			"mime_type": "application/json",
			"schema":    req.ResponseSchema,
		}
	}

	if len(req.Tools) > 0 {
		wireTools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			wireTools = append(wireTools, map[string]any{
				"type":        "function",
				"name":        t.Name,
				"description": t.Description,
				"parameters":  t.Parameters,
			})
		}
		payload["tools"] = wireTools
	}

	raw, err := json.Marshal(payload)
	return raw, validModel, err
}

func (p *GeminiInteractionsProvider) Generate(ctx context.Context, req *Request) (*Response, error) {
	bodyBytes, validModel, err := p.buildInteractionsBody(req, false)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1beta/interactions", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Api-Revision", geminiInteractionsAPIRev)
	if p.cfg.APIKey != "" {
		httpReq.Header.Set("x-goog-api-key", p.cfg.APIKey)
	}

	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, &APIError{
			Provider:  "gemini",
			Retryable: true,
			Message:   RedactSecrets(err.Error(), p.cfg.APIKey),
			Err:       err,
		}
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, classifyHTTPError("gemini", resp, respBody, p.cfg.APIKey)
	}
	return parseGeminiInteractionResponse(respBody, validModel)
}

func parseGeminiInteractionResponse(raw []byte, fallbackModel string) (*Response, error) {
	var wire struct {
		ID           string `json:"id"`
		Model        string `json:"model"`
		Status       string `json:"status"`
		FinishReason string `json:"finish_reason"`
		Output       struct {
			Steps []struct {
				Type      string          `json:"type"`
				Summary   string          `json:"summary"`
				Signature string          `json:"signature"`
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Args      json.RawMessage `json:"args"`
				Content   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"steps"`
		} `json:"output"`
		Usage struct {
			InputTokens   int64 `json:"input_tokens"`
			OutputTokens  int64 `json:"output_tokens"`
			ThoughtTokens int64 `json:"thought_tokens"`
			TotalTokens   int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("ai (gemini): invalid response JSON: %w", err)
	}

	model := wire.Model
	if model == "" {
		model = fallbackModel
	}
	out := &Response{
		ID:           wire.ID,
		Provider:     "gemini",
		Model:        model,
		FinishReason: wire.FinishReason,
		Usage: Usage{
			InputTokens:   wire.Usage.InputTokens,
			OutputTokens:  wire.Usage.OutputTokens,
			ThoughtTokens: wire.Usage.ThoughtTokens,
			TotalTokens:   wire.Usage.TotalTokens,
		},
	}

	var textBuilder strings.Builder
	for _, st := range wire.Output.Steps {
		switch st.Type {
		case "thought":
			out.Thoughts = append(out.Thoughts, st.Summary)
			out.ThoughtSignatures = append(out.ThoughtSignatures, st.Signature)
			out.Steps = append(out.Steps, Step{
				Type:           StepThought,
				ThoughtSummary: st.Summary,
				Signature:      st.Signature,
			})
		case "function_call":
			callID := st.ID
			if callID == "" {
				callID = "call_" + st.Name
			}
			args := st.Args
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			tc := ToolCall{ID: callID, Name: st.Name, Arguments: args}
			out.ToolCalls = append(out.ToolCalls, tc)
			out.Steps = append(out.Steps, Step{Type: StepFunctionCall, FunctionCall: &tc})
		case "model_output", "":
			var stepText strings.Builder
			for _, part := range st.Content {
				if part.Type == "text" || part.Type == "" {
					stepText.WriteString(part.Text)
				}
			}
			txt := stepText.String()
			if txt != "" {
				textBuilder.WriteString(txt)
				out.Steps = append(out.Steps, Step{Type: StepModelOutput, Text: txt})
			}
		}
	}
	out.Text = textBuilder.String()
	return out, nil
}

func (p *GeminiInteractionsProvider) Stream(ctx context.Context, req *Request) (Stream, error) {
	bodyBytes, validModel, err := p.buildInteractionsBody(req, true)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1beta/interactions", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Api-Revision", geminiInteractionsAPIRev)
	if p.cfg.APIKey != "" {
		httpReq.Header.Set("x-goog-api-key", p.cfg.APIKey)
	}

	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, &APIError{
			Provider:  "gemini",
			Retryable: true,
			Message:   RedactSecrets(err.Error(), p.cfg.APIKey),
			Err:       err,
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, classifyHTTPError("gemini", resp, errBody, p.cfg.APIKey)
	}

	return &geminiSSEStream{
		body:  resp.Body,
		dec:   newSSEDecoder(resp.Body),
		model: validModel,
	}, nil
}

type geminiSSEStream struct {
	body          io.ReadCloser
	dec           *sseDecoder
	model         string
	interactionID string
	emitted       int
	completed     bool
}

func (s *geminiSSEStream) Next() (StreamEvent, error) {
	for {
		frame, err := s.dec.nextFrame()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if s.completed {
					return StreamEvent{}, io.EOF
				}
				if s.emitted > 0 {
					return StreamEvent{}, &UncertainStreamOutcomeError{
						Provider:      "gemini",
						InteractionID: s.interactionID,
						EmittedEvents: s.emitted,
						Cause:         io.ErrUnexpectedEOF,
					}
				}
				return StreamEvent{}, io.ErrUnexpectedEOF
			}
			if s.emitted > 0 && !s.completed {
				return StreamEvent{}, &UncertainStreamOutcomeError{
					Provider:      "gemini",
					InteractionID: s.interactionID,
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
			Type        string `json:"type"`
			Interaction struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage *Usage `json:"usage"`
			} `json:"interaction"`
			Delta struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				Summary   string          `json:"summary"`
				Signature string          `json:"signature"`
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Args      json.RawMessage `json:"args"`
			} `json:"delta"`
		}
		if err := json.Unmarshal([]byte(frame.Data), &env); err != nil {
			if s.emitted > 0 {
				return StreamEvent{}, &UncertainStreamOutcomeError{
					Provider:      "gemini",
					InteractionID: s.interactionID,
					EmittedEvents: s.emitted,
					Cause:         err,
				}
			}
			return StreamEvent{}, err
		}

		evType := env.Type
		if evType == "" {
			evType = frame.Event
		}

		switch evType {
		case "interaction.created":
			s.interactionID = env.Interaction.ID
			if env.Interaction.Model != "" {
				s.model = env.Interaction.Model
			}
			return StreamEvent{
				Type:          EventCreated,
				InteractionID: s.interactionID,
				Model:         s.model,
			}, nil

		case "step.delta":
			switch env.Delta.Type {
			case "text":
				s.emitted++
				return StreamEvent{
					Type:          EventTextDelta,
					InteractionID: s.interactionID,
					Model:         s.model,
					Delta:         env.Delta.Text,
				}, nil
			case "thought_summary":
				s.emitted++
				return StreamEvent{
					Type:          EventThoughtDelta,
					InteractionID: s.interactionID,
					Model:         s.model,
					Delta:         env.Delta.Summary,
				}, nil
			case "thought_signature":
				s.emitted++
				return StreamEvent{
					Type:          EventThoughtSignature,
					InteractionID: s.interactionID,
					Model:         s.model,
					Signature:     env.Delta.Signature,
				}, nil
			case "function_call":
				s.emitted++
				args := env.Delta.Args
				if len(args) == 0 {
					args = json.RawMessage(`{}`)
				}
				return StreamEvent{
					Type:          EventToolCall,
					InteractionID: s.interactionID,
					Model:         s.model,
					ToolCall: &ToolCall{
						ID:        env.Delta.ID,
						Name:      env.Delta.Name,
						Arguments: args,
					},
				}, nil
			}

		case "interaction.completed":
			s.completed = true
			if env.Interaction.ID != "" {
				s.interactionID = env.Interaction.ID
			}
			return StreamEvent{
				Type:          EventCompleted,
				InteractionID: s.interactionID,
				Model:         s.model,
				Usage:         env.Interaction.Usage,
			}, nil
		}
	}
}

func (s *geminiSSEStream) Close() error {
	return s.body.Close()
}

func (p *GeminiInteractionsProvider) Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = p.cfg.EmbeddingModel
	}
	vectors := make([][]float64, 0, len(req.Inputs))
	for _, input := range req.Inputs {
		bodyMap := map[string]any{
			"model": "models/" + model,
			"content": map[string]any{
				"parts": []map[string]any{{"text": input}},
			},
		}
		if req.TaskType != "" {
			bodyMap["taskType"] = req.TaskType
		}
		if req.OutputDimensionality > 0 {
			bodyMap["outputDimensionality"] = req.OutputDimensionality
		}
		rawReq, err := json.Marshal(bodyMap)
		if err != nil {
			return nil, err
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1beta/models/"+model+":embedContent", bytes.NewReader(rawReq))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if p.cfg.APIKey != "" {
			httpReq.Header.Set("x-goog-api-key", p.cfg.APIKey)
		}
		resp, err := p.httpClient.Do(httpReq)
		if err != nil {
			return nil, &APIError{Provider: "gemini", Retryable: true, Message: RedactSecrets(err.Error(), p.cfg.APIKey), Err: err}
		}
		respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, classifyHTTPError("gemini", resp, respBytes, p.cfg.APIKey)
		}
		var parsed struct {
			Embedding struct {
				Values []float64 `json:"values"`
			} `json:"embedding"`
		}
		if err := json.Unmarshal(respBytes, &parsed); err != nil {
			return nil, err
		}
		vectors = append(vectors, parsed.Embedding.Values)
	}
	return &EmbedResponse{
		Provider:   "gemini",
		Model:      model,
		Embeddings: vectors,
	}, nil
}
