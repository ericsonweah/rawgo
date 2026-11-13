package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/ai"
)

func (app *App) configureAIIntegration(customCfg *ai.ClientConfig) error {
	var budget *ai.BudgetTracker
	if customCfg != nil && customCfg.Budget != nil {
		budget = customCfg.Budget
	} else {
		maxReqs, _ := app.Config.Int64("AI_MAX_REQUESTS", 0)
		maxTokens, _ := app.Config.Int64("AI_MAX_TOTAL_TOKENS", 0)
		budget = ai.NewBudgetTracker(ai.BudgetConfig{
			MaxRequests:    maxReqs,
			MaxTotalTokens: maxTokens,
		})
	}

	providers := make([]ai.Provider, 0, 4)
	if customCfg != nil && len(customCfg.Providers) > 0 {
		providers = append(providers, customCfg.Providers...)
	}

	if geminiKey := strings.TrimSpace(app.Config.Secret("GEMINI_API_KEY").Expose()); geminiKey != "" {
		providers = append(providers, ai.NewGeminiProvider(ai.GeminiConfig{
			APIKey:       geminiKey,
			BaseURL:      app.Config.String("GEMINI_BASE_URL", ""),
			DefaultModel: app.Config.String("GEMINI_MODEL", ai.DefaultGeminiModel),
		}))
	}
	if openAIKey := strings.TrimSpace(app.Config.Secret("OPENAI_API_KEY").Expose()); openAIKey != "" {
		providers = append(providers, ai.NewOpenAIProvider(ai.OpenAIConfig{
			APIKey:       openAIKey,
			BaseURL:      app.Config.String("OPENAI_BASE_URL", ""),
			DefaultModel: app.Config.String("OPENAI_MODEL", ""),
		}))
	}
	if anthropicKey := strings.TrimSpace(app.Config.Secret("ANTHROPIC_API_KEY").Expose()); anthropicKey != "" {
		providers = append(providers, ai.NewAnthropicProvider(ai.AnthropicConfig{
			APIKey:       anthropicKey,
			BaseURL:      app.Config.String("ANTHROPIC_BASE_URL", ""),
			DefaultModel: app.Config.String("ANTHROPIC_MODEL", ""),
		}))
	}

	// Always include a deterministic offline fallback provider ("mock") without opening sockets.
	hasMock := false
	for _, p := range providers {
		if p != nil && strings.EqualFold(p.Name(), "mock") {
			hasMock = true
			break
		}
	}
	if !hasMock {
		providers = append(providers, ai.NewDeterministicProvider("mock"))
	}

	defaultProv := app.Config.String("AI_DEFAULT_PROVIDER", "")
	if customCfg != nil && strings.TrimSpace(customCfg.DefaultProvider) != "" {
		defaultProv = customCfg.DefaultProvider
	}
	if strings.TrimSpace(defaultProv) == "" {
		if customCfg != nil && len(customCfg.Providers) > 0 && customCfg.Providers[0] != nil {
			defaultProv = customCfg.Providers[0].Name()
		} else {
			defaultProv = "mock"
		}
	}

	var userHook func(ai.InteractionTelemetry)
	if customCfg != nil {
		userHook = customCfg.OnInteraction
	}

	client, err := ai.NewClient(ai.ClientConfig{
		DefaultProvider: defaultProv,
		Providers:       providers,
		Budget:          budget,
		OnInteraction: func(ev ai.InteractionTelemetry) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_ai_requests_total").Inc()
				if ev.Err != nil {
					app.Metrics.Counter("rawgo_ai_errors_total").Inc()
				}
				if ev.Usage.TotalTokens > 0 {
					app.Metrics.Counter("rawgo_ai_tokens_total").Add(ev.Usage.TotalTokens)
				}
			}
			if userHook != nil {
				userHook(ev)
			}
		},
	})
	if err != nil {
		return err
	}

	app.AI = client
	app.AIBudget = budget

	// Reusable MVC business operations usable from HTTP controllers, CLI commands, and queue jobs.
	app.RegisterOperation("ai.generate", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		prompt, _ := input["prompt"].(string)
		provider, _ := input["provider"].(string)
		model, _ := input["model"].(string)
		system, _ := input["system_instruction"].(string)
		return a.AI.Generate(ctx, &ai.Request{
			Provider:          provider,
			Model:             model,
			SystemInstruction: system,
			Prompt:            prompt,
		})
	})

	app.RegisterOperation("ai.embed", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		provider, _ := input["provider"].(string)
		model, _ := input["model"].(string)
		var texts []string
		switch v := input["inputs"].(type) {
		case []string:
			texts = v
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok {
					texts = append(texts, s)
				}
			}
		case string:
			if strings.TrimSpace(v) != "" {
				texts = []string{v}
			}
		}
		return a.AI.Embed(ctx, &ai.EmbedRequest{
			Provider: provider,
			Model:    model,
			Inputs:   texts,
		})
	})

	app.configureAgentWorkflowIntegration()

	return nil
}

// MountAIRoutes mounts JSON generation, SSE streaming (`/stream`), embedding, and budget status
// routes onto app.Router under prefix (default `/api/ai`).
func (app *App) MountAIRoutes(prefix string) {
	if app.Router == nil || app.AI == nil {
		return
	}
	clean := strings.TrimRight(strings.TrimSpace(prefix), "/")
	if clean == "" {
		clean = "/api/ai"
	}

	app.Router.Post(clean+"/generate", func(w http.ResponseWriter, r *http.Request) {
		var req ai.Request
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeAIJSONError(w, http.StatusBadRequest, err)
			return
		}
		resp, err := app.AI.Generate(r.Context(), &req)
		if err != nil {
			writeAIJSONError(w, aiHTTPStatus(err), err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(resp)
	})

	app.Router.Post(clean+"/stream", func(w http.ResponseWriter, r *http.Request) {
		var req ai.Request
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeAIJSONError(w, http.StatusBadRequest, err)
			return
		}
		stream, err := app.AI.Stream(r.Context(), &req)
		if err != nil {
			writeAIJSONError(w, aiHTTPStatus(err), err)
			return
		}
		_ = ai.WriteSSEResponse(w, r, stream)
	})

	app.Router.Post(clean+"/embed", func(w http.ResponseWriter, r *http.Request) {
		var req ai.EmbedRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeAIJSONError(w, http.StatusBadRequest, err)
			return
		}
		resp, err := app.AI.Embed(r.Context(), &req)
		if err != nil {
			writeAIJSONError(w, aiHTTPStatus(err), err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(resp)
	})

	app.Router.Get(clean+"/budget", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"providers": app.AI.ProviderNames(),
			"budget":    app.AIBudget.Snapshot(),
		})
	})
}

func aiHTTPStatus(err error) int {
	switch {
	case errors.Is(err, ai.ErrInvalidRequest), errors.Is(err, ai.ErrDeprecatedModel):
		return http.StatusBadRequest
	case errors.Is(err, ai.ErrAuthenticationFailed):
		return http.StatusUnauthorized
	case errors.Is(err, ai.ErrRateLimited), errors.Is(err, ai.ErrBudgetExceeded):
		return http.StatusTooManyRequests
	case errors.Is(err, ai.ErrProviderNotConfigured):
		return http.StatusNotFound
	default:
		return http.StatusBadGateway
	}
}

func writeAIJSONError(w http.ResponseWriter, status int, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
}
