package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawai "github.com/ericsonweah/rawgo/primitives/ai"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

func (p *Pack) wrapConfiguredGatewayPipeline(aiCfg *rawai.ClientConfig) error {
	p.CostLedger = rawai.NewCostLedger(p.opts.MaxCostMicros)

	var active rawai.Provider
	if len(p.opts.FailoverTargets) > 0 {
		fp, err := rawai.NewFailoverProvider(rawai.FailoverConfig{
			Name:            "gateway",
			Targets:         p.opts.FailoverTargets,
			AutoTierRouting: p.opts.AutoTierRouting,
			CostLedger:      p.CostLedger,
		})
		if err != nil {
			return err
		}
		p.FailoverProvider = fp
		active = fp
	} else {
		// Locate default provider in aiCfg.Providers
		defName := strings.ToLower(strings.TrimSpace(aiCfg.DefaultProvider))
		for _, cand := range aiCfg.Providers {
			if strings.ToLower(cand.Name()) == defName {
				active = cand
				break
			}
		}
		if active == nil && len(aiCfg.Providers) > 0 {
			active = aiCfg.Providers[0]
		}
	}

	if active == nil {
		return nil
	}

	// Compose GuardrailProvider innermost (so PII is vaulted before semantic embedding/outbound call)
	if p.opts.EnableGuardrails {
		gp, err := rawai.NewGuardrailProvider(rawai.GuardrailConfig{
			Provider:             active,
			MaskPII:              true,
			RehydratePIIOnOutput: true,
			BlockSecretsInPrompt: true,
			BlockPromptInjection: true,
			BlockPrivateToolURLs: true,
		})
		if err != nil {
			return err
		}
		p.Guardrails = gp
		active = gp
	}

	// Compose SemanticCache outermost (so singleflight & exact/cosine hits return immediately)
	if p.opts.EnableSemanticCache {
		sc, err := rawai.NewSemanticCache(rawai.SemanticCacheConfig{
			Provider:            active,
			EmbedProvider:       active,
			SimilarityThreshold: p.opts.SemanticSimilarityMin,
		})
		if err != nil {
			return err
		}
		p.SemanticCache = sc
		active = sc
	}

	replaced := false
	for i, existing := range aiCfg.Providers {
		if strings.EqualFold(existing.Name(), active.Name()) {
			aiCfg.Providers[i] = active
			replaced = true
			break
		}
	}
	if !replaced {
		aiCfg.Providers = append(aiCfg.Providers, active)
	}
	aiCfg.DefaultProvider = active.Name()
	return nil
}

type evalRunHTTPRequest struct {
	SuiteName      string           `json:"suite_name"`
	Cases          []rawai.EvalCase `json:"cases"`
	MaxConcurrency int              `json:"max_concurrency,omitempty"`
}

func (p *Pack) registerGatewayAndEvalRoutes(app *core.App) {
	gatewayStats := func() map[string]any {
		var cacheStats rawai.SemanticCacheStats
		if p.SemanticCache != nil {
			cacheStats = p.SemanticCache.Stats()
		}
		var failovers int64
		if p.FailoverProvider != nil {
			failovers = p.FailoverProvider.FailoverCount()
		}
		var budgetSnap rawai.BudgetSnapshot
		if p.Client != nil && p.Client.Budget() != nil {
			budgetSnap = p.Client.Budget().Snapshot()
		}
		return map[string]any{
			"cost_spent_micros": p.CostLedger.SpentMicros(),
			"failover_count":    failovers,
			"semantic_cache":    cacheStats,
			"budget":            budgetSnap,
		}
	}

	app.RegisterOperation("ai.gateway.stats", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return gatewayStats(), nil
	})

	app.RegisterOperation("ai.eval.run", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		rawBytes, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req evalRunHTTPRequest
		if err := json.Unmarshal(rawBytes, &req); err != nil {
			return nil, fmt.Errorf("ai.eval.run: %w", err)
		}
		return rawai.RunEvalSuite(ctx, rawai.EvalSuiteConfig{
			SuiteName:      req.SuiteName,
			Client:         p.Client,
			Cases:          req.Cases,
			MaxConcurrency: req.MaxConcurrency,
		})
	})

	app.Router.Handle(http.MethodGet, "/_packs/ai/gateway-stats", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, gatewayStats())
	}))

	app.Router.Handle(http.MethodPost, "/_packs/ai/eval", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req evalRunHTTPRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep, err := rawai.RunEvalSuite(r.Context(), rawai.EvalSuiteConfig{
			SuiteName:      req.SuiteName,
			Client:         p.Client,
			Cases:          req.Cases,
			MaxConcurrency: req.MaxConcurrency,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))
}
