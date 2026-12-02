// Package ai provides an opt-in AI, Model Context Protocol (MCP), and Vector RAG
// domain composition pack for RawGo's lean Core MVC Kernel (github.com/ericsonweah/rawgo/mvc/core).
package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawai "github.com/ericsonweah/rawgo/primitives/ai"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// Options configures the AI, Capability-Scoped MCP, Hybrid RAG & Streaming Agent Extension pack.
type Options struct {
	AIConfig                 *rawai.ClientConfig
	MCPHTTPConfig            mcp.HTTPConfig
	VectorOptions            *vector.Options
	AllowedMCPOperations     []string      // Optional allowlist gating core.execute_operation & agent runs (empty = unrestricted).
	RequireMCPCapabilities   bool          // When true, enforces HMAC-SHA256 CapabilityGuard & Bearer token auth on /_mcp.
	CapabilitySecret         []byte        // Optional HMAC-SHA256 key; derived from APP_SECRET when empty.
	MaxConcurrentMCPTools    int           // Server-wide tools/call concurrency bulkhead (default 32).
	DefaultMCPToolTimeout    time.Duration // Per-tool timeout on MCPServer (default 30s).
	MaxConcurrentRuns        int           // Concurrent background agent run bulkhead (default 16).
	MaxTrackedRuns           int           // Maximum retained run handles for SSE replay (default 256).
	DefaultToolConcurrency   int                    // Parallel tool execution limit inside RunToolLoop (default 4).
	SynthesisDeadlineReserve time.Duration          // Minimum ctx budget reserved for final LLM synthesis (default 150ms).
	FailoverTargets          []rawai.ModelTarget    // Optional ordered failover/tier chain wrapped around p.Client.
	AutoTierRouting          bool                   // Route lightweight vs. tool/deep-thinking requests by tier.
	MaxCostMicros            int64                  // Optional microdollar spend ceiling enforced on FailoverProvider.
	EnableSemanticCache      bool                   // Wrap default provider in exact + cosine-similarity SemanticCache.
	SemanticSimilarityMin    float64                // Cosine threshold for SemanticCache (default 0.94).
	EnableGuardrails         bool                   // Wrap default provider in reversible PII + injection/SSRF GuardrailProvider.
}

// Pack attaches rawgo-ai, rawgo-mcp, and rawgo-vector onto a core.App instance.
type Pack struct {
	opts             Options
	app              *core.App
	Client           *rawai.Client
	CostLedger       *rawai.CostLedger
	FailoverProvider *rawai.FailoverProvider
	SemanticCache    *rawai.SemanticCache
	Guardrails       *rawai.GuardrailProvider
	MCPServer        *mcp.Server
	MCPHandler      *mcp.HTTPHandler
	CapabilityGuard *mcp.CapabilityGuard
	Vectors         *vector.Index

	capSecret  []byte
	allowedOps map[string]struct{}

	packCtx    context.Context
	packCancel context.CancelFunc
	runSem     chan struct{}
	runMu      sync.RWMutex
	runs       map[string]*AgentRunHandle
	runOrder   []string
	runSeq     atomic.Uint64
	runWG      sync.WaitGroup
}

// New creates an opt-in AI + MCP + Vector Extension pack for core.App.
func New(opts ...Options) *Pack {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	return &Pack{opts: cfg}
}

func (p *Pack) Name() string { return "ai" }

func (p *Pack) Primitives() []core.PrimitiveRef {
	return []core.PrimitiveRef{
		{Name: "ai", ModulePath: "github.com/ericsonweah/rawgo/primitives/ai", Version: "v0.1.0"},
		{Name: "mcp", ModulePath: "github.com/ericsonweah/rawgo/primitives/mcp", Version: "v0.2.0"},
		{Name: "vector", ModulePath: "github.com/ericsonweah/rawgo/primitives/vector", Version: "v0.2.0"},
		{Name: "smt", ModulePath: "github.com/ericsonweah/rawgo/primitives/smt", Version: "v0.3.1"},
		{Name: "kripke", ModulePath: "github.com/ericsonweah/rawgo/primitives/kripke", Version: "v0.5.0"},
		{Name: "belief", ModulePath: "github.com/ericsonweah/rawgo/primitives/belief", Version: "v0.2.0"},
		{Name: "causal", ModulePath: "github.com/ericsonweah/rawgo/primitives/causal", Version: "v0.2.1"},
		{Name: "gentzen", ModulePath: "github.com/ericsonweah/rawgo/primitives/gentzen", Version: "v0.11.0"},
		{Name: "lattice", ModulePath: "github.com/ericsonweah/rawgo/primitives/lattice", Version: "v0.2.0"},
		{Name: "egraph", ModulePath: "github.com/ericsonweah/rawgo/primitives/egraph", Version: "v0.3.1"},
		{Name: "absinterp", ModulePath: "github.com/ericsonweah/rawgo/primitives/absinterp", Version: "v0.2.1"},
		{Name: "buchi", ModulePath: "github.com/ericsonweah/rawgo/primitives/buchi", Version: "v0.2.1"},
		{Name: "datalog", ModulePath: "github.com/ericsonweah/rawgo/primitives/datalog", Version: "v0.2.1"},
		{Name: "cdcl", ModulePath: "github.com/ericsonweah/rawgo/primitives/cdcl", Version: "v0.2.0"},
		{Name: "grobner", ModulePath: "github.com/ericsonweah/rawgo/primitives/grobner", Version: "v0.2.0"},
		{Name: "lsp", ModulePath: "github.com/ericsonweah/rawgo/primitives/lsp", Version: "v0.2.1"},
		{Name: "knuthbendix", ModulePath: "github.com/ericsonweah/rawgo/primitives/knuthbendix", Version: "v0.2.0"},
		{Name: "lr1", ModulePath: "github.com/ericsonweah/rawgo/primitives/lr1", Version: "v0.2.0"},
		{Name: "angluin", ModulePath: "github.com/ericsonweah/rawgo/primitives/angluin", Version: "v0.2.0"},
		{Name: "beliefprop", ModulePath: "github.com/ericsonweah/rawgo/primitives/beliefprop", Version: "v0.1.0"},
		{Name: "cfrregret", ModulePath: "github.com/ericsonweah/rawgo/primitives/cfrregret", Version: "v0.1.0"},
		{Name: "cic", ModulePath: "github.com/ericsonweah/rawgo/primitives/cic", Version: "v0.1.0"},
		{Name: "cmdp", ModulePath: "github.com/ericsonweah/rawgo/primitives/cmdp", Version: "v0.1.0"},
		{Name: "gittinsindex", ModulePath: "github.com/ericsonweah/rawgo/primitives/gittinsindex", Version: "v0.1.0"},
		{Name: "hott", ModulePath: "github.com/ericsonweah/rawgo/primitives/hott", Version: "v0.1.0"},
		{Name: "isotonicreg", ModulePath: "github.com/ericsonweah/rawgo/primitives/isotonicreg", Version: "v0.1.0"},
		{Name: "kalmanukf", ModulePath: "github.com/ericsonweah/rawgo/primitives/kalmanukf", Version: "v0.1.0"},
		{Name: "meanpayoff", ModulePath: "github.com/ericsonweah/rawgo/primitives/meanpayoff", Version: "v0.1.1"},
		{Name: "paritygame", ModulePath: "github.com/ericsonweah/rawgo/primitives/paritygame", Version: "v0.1.0"},
		{Name: "pomdp", ModulePath: "github.com/ericsonweah/rawgo/primitives/pomdp", Version: "v0.1.0"},
		{Name: "prismmdp", ModulePath: "github.com/ericsonweah/rawgo/primitives/prismmdp", Version: "v0.1.0"},
		{Name: "steinvariational", ModulePath: "github.com/ericsonweah/rawgo/primitives/steinvariational", Version: "v0.1.0"},
		{Name: "thompsonsamp", ModulePath: "github.com/ericsonweah/rawgo/primitives/thompsonsamp", Version: "v0.1.0"},
		{Name: "viterbihmm", ModulePath: "github.com/ericsonweah/rawgo/primitives/viterbihmm", Version: "v0.1.0"},
		{Name: "waldsequential", ModulePath: "github.com/ericsonweah/rawgo/primitives/waldsequential", Version: "v0.1.0"},
	}
}

func (p *Pack) Attach(app *core.App) error {
	p.app = app
	p.packCtx, p.packCancel = context.WithCancel(context.Background())

	maxRuns := p.opts.MaxConcurrentRuns
	if maxRuns <= 0 {
		maxRuns = defaultMaxConcurrentRuns
	}
	p.runSem = make(chan struct{}, maxRuns)
	p.runs = make(map[string]*AgentRunHandle)

	if len(p.opts.AllowedMCPOperations) > 0 {
		p.allowedOps = make(map[string]struct{}, len(p.opts.AllowedMCPOperations))
		for _, op := range p.opts.AllowedMCPOperations {
			trimmed := strings.TrimSpace(op)
			if trimmed != "" {
				p.allowedOps[trimmed] = struct{}{}
			}
		}
	}

	var aiCfg rawai.ClientConfig
	if p.opts.AIConfig != nil {
		aiCfg = *p.opts.AIConfig
	}
	if len(aiCfg.Providers) == 0 {
		aiCfg.Providers = []rawai.Provider{rawai.NewDeterministicProvider("mock")}
	}
	if aiCfg.DefaultProvider == "" {
		aiCfg.DefaultProvider = aiCfg.Providers[0].Name()
	}
	if err := p.wrapConfiguredGatewayPipeline(&aiCfg); err != nil {
		return err
	}
	cli, err := rawai.NewClient(aiCfg)
	if err != nil {
		return err
	}
	p.Client = cli

	vOpts := vector.Options{
		Metric:         vector.MetricCosine,
		M:              16,
		EfConstruction: 64,
		EfSearch:       32,
	}
	if p.opts.VectorOptions != nil {
		vOpts = *p.opts.VectorOptions
	}
	p.Vectors = vector.NewMemory(vOpts)

	maxMCPTools := p.opts.MaxConcurrentMCPTools
	if maxMCPTools <= 0 {
		maxMCPTools = defaultMaxConcurrentMCPTools
	}
	mcpTimeout := p.opts.DefaultMCPToolTimeout
	if mcpTimeout <= 0 {
		mcpTimeout = defaultMCPToolTimeout
	}

	mcpSrv := mcp.NewServer(mcp.ServerConfig{
		Name:                   app.Config.String("APP_NAME", "rawgo-core") + "-mcp",
		Version:                "0.2.0",
		MaxConcurrentToolCalls: maxMCPTools,
		DefaultToolTimeout:     mcpTimeout,
	})

	p.capSecret = derivePackCapabilitySecret(p.opts.CapabilitySecret, app.Config.String("APP_SECRET", "rawgo-ai-pack-default-secret"))
	httpCfg := p.opts.MCPHTTPConfig
	if p.opts.RequireMCPCapabilities {
		p.CapabilityGuard = mcp.WithCapabilityGuard(mcpSrv, p.capSecret)
		if httpCfg.Authenticator == nil {
			httpCfg.Authenticator = p.CapabilityGuard.Authenticator()
		}
	} else {
		// Initialize an unattached guard so MintCapabilityToken/RevokeCapabilityToken remain usable on demand.
		p.CapabilityGuard = mcp.WithCapabilityGuard(nil, p.capSecret)
	}

	_ = mcpSrv.RegisterTool(mcp.Tool{
		Name:        "core.execute_operation",
		Description: "Executes a registered core.App business operation by name",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"operation": {Type: "string", Description: "Registered operation name"},
				"input":     {Type: "object", Description: "Operation input map"},
			},
			Required: []string{"operation"},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		op, _ := args["operation"].(string)
		if !p.isOperationAllowed(op) {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{mcp.TextContent{Text: fmt.Sprintf("%s: %q", ErrOperationNotAllowed.Error(), op)}},
			}, nil
		}
		in, _ := args["input"].(map[string]any)
		if in == nil {
			in = map[string]any{}
		}
		res, opErr := app.ExecuteOperation(ctx, op, in)
		if opErr != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{mcp.TextContent{Text: opErr.Error()}},
			}, nil
		}
		raw, _ := json.Marshal(res)
		return mcp.NewTextResult(string(raw)), nil
	})
	p.MCPServer = mcpSrv
	p.MCPHandler = mcp.NewHTTPHandler(mcpSrv, httpCfg)
	p.registerOrchestrationAndRAGRoutes(app)
	p.registerGatewayAndEvalRoutes(app)

	app.Router.Mount("/_mcp", p.MCPHandler)
	app.Router.Handle(http.MethodPost, "/_packs/ai/constructive-witness", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ConstructivePolicyWitnessRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep, wErr := VerifyConstructivePolicyWitness(req.BudgetCap, req.ProposedSpend)
		if wErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": wErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))
	app.Router.Handle(http.MethodPost, "/_packs/ai/cubical-categorical", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CubicalCategoricalRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, cErr := VerifyCubicalAndCategoricalPipeline(req)
		if cErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": cErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))
	app.Router.Handle(http.MethodPost, "/_packs/ai/univalence-justification", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req UnivalenceJustificationRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, uErr := VerifyUnivalenceAndJustificationPipeline(req)
		if uErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": uErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))
	app.Router.Handle(http.MethodPost, "/_packs/ai/cohesive-del", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CohesiveDELRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, dErr := VerifyCohesiveModalAndDELPipeline(req)
		if dErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": dErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))
	app.RegisterOperation("ai.real_cohesive_pdel", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req RealCohesivePDELUFLRARequest
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
		}
		return VerifyRealCohesivePDELAndUFLRAGuard(req)
	})
	realCohesiveHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req RealCohesivePDELUFLRARequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, rcErr := VerifyRealCohesivePDELAndUFLRAGuard(req)
		if rcErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": rcErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ai/real-cohesive-pdel", realCohesiveHandler)
	app.Router.Handle(http.MethodPost, "/api/ai/real-cohesive-pdel", realCohesiveHandler)

	app.RegisterOperation("ai.directed_octagon_buchi", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return VerifyDirectedHoTTOctagonBuchiAndRAG(opCtx)
	})
	directedOctagonHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, w6Err := VerifyDirectedHoTTOctagonBuchiAndRAG(r.Context())
		if w6Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w6Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ai/directed-octagon-buchi", directedOctagonHandler)
	app.Router.Handle(http.MethodPost, "/api/ai/directed-octagon-buchi", directedOctagonHandler)

	app.RegisterOperation("ai.wave7.egraph_datalog_pushout", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return VerifyEGraphDatalogAndHomotopyPushout(opCtx)
	})
	wave7PushoutHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, w7Err := VerifyEGraphDatalogAndHomotopyPushout(r.Context())
		if w7Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w7Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ai/egraph-datalog-pushout", wave7PushoutHandler)
	app.Router.Handle(http.MethodPost, "/api/ai/egraph-datalog-pushout", wave7PushoutHandler)

	app.RegisterOperation("ai.wave8.hopf_spectral_cdcl_grobner", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return VerifyHopfSpectralCDCLGrobnerAndLSP(opCtx)
	})
	wave8HopfHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, w8Err := VerifyHopfSpectralCDCLGrobnerAndLSP(r.Context())
		if w8Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w8Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ai/hopf-spectral-cdcl-grobner", wave8HopfHandler)
	app.Router.Handle(http.MethodPost, "/api/ai/hopf-spectral-cdcl-grobner", wave8HopfHandler)

	app.RegisterOperation("ai.wave9.freudenthal_knuthbendix_lr1", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return VerifyFreudenthalCupRingKnuthBendixAndLR1(opCtx)
	})
	wave9FreudHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, w9Err := VerifyFreudenthalCupRingKnuthBendixAndLR1(r.Context())
		if w9Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w9Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ai/freudenthal-knuthbendix-lr1", wave9FreudHandler)
	app.Router.Handle(http.MethodPost, "/api/ai/freudenthal-knuthbendix-lr1", wave9FreudHandler)

	app.RegisterOperation("ai.wave10.poincare_postnikov_angluin", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return VerifyPoincareDualityPostnikovWhiteheadAndAngluin(opCtx)
	})
	wave10PoincareHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, w10Err := VerifyPoincareDualityPostnikovWhiteheadAndAngluin(r.Context())
		if w10Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w10Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ai/poincare-postnikov-angluin", wave10PoincareHandler)
	app.Router.Handle(http.MethodPost, "/api/ai/poincare-postnikov-angluin", wave10PoincareHandler)

	app.Router.Handle(http.MethodGet, "/_packs/ai/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"pack":                      "ai",
			"mcp_endpoint":              "/_mcp",
			"mcp_capabilities_required": p.opts.RequireMCPCapabilities,
			"semantic_cache_enabled":    p.SemanticCache != nil,
			"guardrails_enabled":        p.Guardrails != nil,
			"failover_enabled":          p.FailoverProvider != nil,
			"vector_documents":          p.Vectors.Stats().Count,
			"operations":                app.OperationNames(),
		})
	}))
	return nil
}

func (p *Pack) Start(_ context.Context) error { return nil }

func (p *Pack) Shutdown(ctx context.Context) error {
	if p.packCancel != nil {
		p.packCancel()
	}
	p.runMu.RLock()
	handles := make([]*AgentRunHandle, 0, len(p.runs))
	for _, h := range p.runs {
		handles = append(handles, h)
	}
	p.runMu.RUnlock()
	for _, h := range handles {
		if h != nil && h.Hub != nil {
			h.Hub.Close()
		}
	}

	doneCh := make(chan struct{})
	go func() {
		p.runWG.Wait()
		close(doneCh)
	}()

	var waitErr error
	if ctx != nil {
		select {
		case <-doneCh:
		case <-ctx.Done():
			waitErr = ctx.Err()
		}
	} else {
		<-doneCh
	}

	if p.MCPHandler != nil {
		if err := p.MCPHandler.Close(); err != nil && waitErr == nil {
			waitErr = err
		}
	}
	if p.Vectors != nil {
		if err := p.Vectors.Close(); err != nil && waitErr == nil {
			waitErr = err
		}
	}
	return waitErr
}
