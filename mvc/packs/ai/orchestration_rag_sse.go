package ai

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawai "github.com/ericsonweah/rawgo/primitives/ai"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// Sentinel errors for AI pack capability gating and concurrent run admission.
var (
	ErrOperationNotAllowed = errors.New("ai pack: operation is not in AllowedMCPOperations")
	ErrRunCapacityExceeded = errors.New("ai pack: concurrent agent run limit exceeded")
	ErrRunNotFound         = errors.New("ai pack: agent run not found")
)

const (
	defaultMaxConcurrentMCPTools = 32
	defaultMCPToolTimeout        = 30 * time.Second
	defaultMaxConcurrentRuns     = 16
	defaultMaxTrackedRuns        = 256
	defaultToolConcurrency       = 4
	defaultSynthesisReserve      = 150 * time.Millisecond
)

// RAGUpsertRequest indexes a passage into the pack's hybrid BM25 + HNSW vector index.
type RAGUpsertRequest struct {
	ID       string            `json:"id" mcp:"required,description=Unique document identifier"`
	Text     string            `json:"text" mcp:"required,description=Document passage text"`
	Tenant   string            `json:"tenant,omitempty" mcp:"description=Optional tenant isolation key"`
	Metadata map[string]string `json:"metadata,omitempty" mcp:"description=Optional document metadata"`
}

// RAGUpsertResult confirms hybrid BM25 + HNSW document indexing.
type RAGUpsertResult struct {
	ID         string `json:"id" mcp:"required"`
	Tenant     string `json:"tenant,omitempty"`
	IndexCount int    `json:"index_count" mcp:"required"`
}

// RAGSearchRequest queries the pack's hybrid BM25 + HNSW Reciprocal Rank Fusion (RRF) index.
type RAGSearchRequest struct {
	Query      string            `json:"query" mcp:"required,description=Natural language or keyword query"`
	TopK       int               `json:"top_k,omitempty" mcp:"description=Maximum hits to return (default 5)"`
	CandidateK int               `json:"candidate_k,omitempty" mcp:"description=Per-branch candidate depth"`
	RRFK       float64           `json:"rrf_k,omitempty" mcp:"description=Reciprocal Rank Fusion constant"`
	Tenant     string            `json:"tenant,omitempty" mcp:"description=Optional tenant isolation key"`
	Filter     map[string]string `json:"filter,omitempty" mcp:"description=Exact metadata filter"`
}

// RAGSearchResult returns ranked hybrid BM25 + HNSW RRF hits.
type RAGSearchResult struct {
	Hits  []vector.Hit `json:"hits" mcp:"required"`
	Count int          `json:"count" mcp:"required"`
}

// MintCapabilityRequest mints a scoped HMAC-SHA256 MCP capability token for an agent or worker.
type MintCapabilityRequest struct {
	TokenID                    string   `json:"token_id,omitempty"`
	Principal                  string   `json:"principal,omitempty"`
	AllowedTools               []string `json:"allowed_tools"`
	AllowedResourceURIPrefixes []string `json:"allowed_resource_uri_prefixes,omitempty"`
	MaxCalls                   int      `json:"max_calls"`
	TTLSeconds                 int64    `json:"ttl_seconds,omitempty"`
}

// MintCapabilityResult returns the signed MCP capability token and its encoded bearer/meta form.
type MintCapabilityResult struct {
	TokenID       string   `json:"token_id"`
	Principal     string   `json:"principal,omitempty"`
	ExpiresAtUnix int64    `json:"expires_at_unix"`
	AllowedTools  []string `json:"allowed_tools"`
	MaxCalls      int      `json:"max_calls"`
	Encoded       string   `json:"encoded"`
}

// AgentRunRequest launches a concurrent, deadline-budgeted agent tool loop backed by a high-fanout SSE hub.
type AgentRunRequest struct {
	RunID             string   `json:"run_id,omitempty"`
	Prompt            string   `json:"prompt" mcp:"required,description=User prompt for the agent"`
	System            string   `json:"system,omitempty" mcp:"description=Optional system instruction"`
	AllowedOperations []string `json:"allowed_operations,omitempty" mcp:"description=Core operations exposed as tools"`
	IncludeRAGTool    bool     `json:"include_rag_tool,omitempty" mcp:"description=Expose ai.rag.search inside the tool loop"`
	Tenant            string   `json:"tenant,omitempty" mcp:"description=Tenant scope enforced on RAG tool calls"`
	MaxTurns          int      `json:"max_turns,omitempty"`
	MaxConcurrency    int      `json:"max_concurrency,omitempty"`
	TimeoutMillis     int64    `json:"timeout_millis,omitempty"`
}

// AgentRunStatus reports the live or terminal state of a streaming agent run.
type AgentRunStatus struct {
	RunID         string      `json:"run_id"`
	Status        string      `json:"status"` // "running", "completed", "failed"
	EventsURL     string      `json:"events_url"`
	Text          string      `json:"text,omitempty"`
	Error         string      `json:"error,omitempty"`
	Usage         rawai.Usage `json:"usage"`
	Subscribers   int         `json:"subscribers"`
	StartedUnixMs int64       `json:"started_unix_ms"`
}

// AgentRunHandle tracks a background or completed streaming agent run and its SSE broadcast hub.
type AgentRunHandle struct {
	ID            string
	Hub           *rawai.StreamBroadcastHub
	StartedAt     time.Time
	done          chan struct{}
	mu            sync.RWMutex
	status        string
	finalText     string
	finalErr      error
	finalUsage    rawai.Usage
	publishedDone bool
}

// Wait blocks until the agent run finishes or ctx is cancelled, returning the terminal status snapshot.
func (h *AgentRunHandle) Wait(ctx context.Context) (AgentRunStatus, error) {
	select {
	case <-h.done:
		return h.Snapshot(), h.Err()
	case <-ctx.Done():
		return h.Snapshot(), ctx.Err()
	}
}

// Err returns the terminal error of the run, if any.
func (h *AgentRunHandle) Err() error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.finalErr
}

// Snapshot returns a concurrency-safe status snapshot of the run.
func (h *AgentRunHandle) Snapshot() AgentRunStatus {
	h.mu.RLock()
	st := h.status
	txt := h.finalText
	err := h.finalErr
	usage := h.finalUsage
	h.mu.RUnlock()

	var errStr string
	if err != nil {
		errStr = err.Error()
	}
	subs := 0
	if h.Hub != nil {
		subs = h.Hub.Stats().ActiveSubscribers
	}
	return AgentRunStatus{
		RunID:         h.ID,
		Status:        st,
		EventsURL:     "/_packs/ai/runs/" + h.ID + "/events",
		Text:          txt,
		Error:         errStr,
		Usage:         usage,
		Subscribers:   subs,
		StartedUnixMs: h.StartedAt.UnixMilli(),
	}
}

func derivePackCapabilitySecret(explicit []byte, appSecret string) []byte {
	if len(explicit) > 0 {
		return slices.Clone(explicit)
	}
	mac := hmac.New(sha256.New, []byte(appSecret))
	_, _ = mac.Write([]byte("rawgo:mvc:packs:ai:mcp-cap:v1"))
	return mac.Sum(nil)
}

func (p *Pack) isOperationAllowed(opName string) bool {
	opName = strings.TrimSpace(opName)
	if opName == "" {
		return false
	}
	if len(p.allowedOps) == 0 {
		return true
	}
	_, ok := p.allowedOps[opName]
	return ok
}

// MintCapabilityToken signs a root HMAC-SHA256 MCP capability token using the pack's capability key.
func (p *Pack) MintCapabilityToken(req MintCapabilityRequest) (*mcp.CapabilityToken, string, error) {
	ttl := time.Duration(req.TTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	maxCalls := req.MaxCalls
	if maxCalls <= 0 {
		maxCalls = 16
	}
	now := time.Now()
	tok, err := mcp.NewCapabilityToken(p.capSecret, mcp.CapabilityToken{
		TokenID:                    req.TokenID,
		Principal:                  req.Principal,
		IssuedAtUnix:               now.Unix(),
		ExpiresAtUnix:              now.Add(ttl).Unix(),
		AllowedTools:               req.AllowedTools,
		AllowedResourceURIPrefixes: req.AllowedResourceURIPrefixes,
		MaxCalls:                   maxCalls,
	})
	if err != nil {
		return nil, "", err
	}
	enc, err := tok.Encode()
	if err != nil {
		return nil, "", err
	}
	return tok, enc, nil
}

// AttenuateCapabilityToken derives a strictly narrower child MCP capability token from parent.
func (p *Pack) AttenuateCapabilityToken(parent *mcp.CapabilityToken, narrower mcp.CapabilityToken) (*mcp.CapabilityToken, string, error) {
	child, err := mcp.AttenuateCapabilityToken(p.capSecret, parent, narrower)
	if err != nil {
		return nil, "", err
	}
	enc, err := child.Encode()
	if err != nil {
		return nil, "", err
	}
	return child, enc, nil
}

// RevokeCapabilityToken immediately revokes tokenID (and any attenuated child tokens in its lineage).
func (p *Pack) RevokeCapabilityToken(tokenID string) {
	if p.CapabilityGuard != nil {
		p.CapabilityGuard.RevokeToken(tokenID)
	}
}

// UpsertRAGDocument indexes a passage into both BM25 lexical postings and the HNSW dense vector graph.
func (p *Pack) UpsertRAGDocument(ctx context.Context, req RAGUpsertRequest) (*RAGUpsertResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return nil, errors.New("ai pack: rag document id must not be empty")
	}
	meta := make(map[string]string, len(req.Metadata)+1)
	maps.Copy(meta, req.Metadata)
	tenant := strings.TrimSpace(req.Tenant)
	if tenant != "" {
		meta["_tenant"] = tenant
	}
	if err := p.Vectors.UpsertText(ctx, id, req.Text, meta); err != nil {
		return nil, err
	}
	return &RAGUpsertResult{
		ID:         id,
		Tenant:     tenant,
		IndexCount: p.Vectors.Stats().Count,
	}, nil
}

// HybridSearchRAG executes low-allocation BM25 + HNSW Reciprocal Rank Fusion retrieval with tenant isolation.
func (p *Pack) HybridSearchRAG(ctx context.Context, req RAGSearchRequest) (*RAGSearchResult, error) {
	topK := req.TopK
	if topK <= 0 {
		topK = 5
	}
	var filter map[string]string
	tenant := strings.TrimSpace(req.Tenant)
	if len(req.Filter) > 0 || tenant != "" {
		filter = make(map[string]string, len(req.Filter)+1)
		maps.Copy(filter, req.Filter)
		if tenant != "" {
			filter["_tenant"] = tenant
		}
	}
	hits, err := p.Vectors.HybridSearch(ctx, vector.HybridSearchRequest{
		Query:      req.Query,
		TopK:       topK,
		CandidateK: req.CandidateK,
		RRFK:       req.RRFK,
		Filter:     filter,
	})
	if err != nil {
		return nil, err
	}
	if hits == nil {
		hits = []vector.Hit{}
	}
	return &RAGSearchResult{
		Hits:  hits,
		Count: len(hits),
	}, nil
}

// GetAgentRun retrieves a tracked streaming agent run by ID.
func (p *Pack) GetAgentRun(runID string) (*AgentRunHandle, bool) {
	p.runMu.RLock()
	h, ok := p.runs[strings.TrimSpace(runID)]
	p.runMu.RUnlock()
	return h, ok
}

// StartAgentRun admits and launches a concurrent, deadline-budgeted tool-loop run streaming to a Replay-capable SSE hub.
func (p *Pack) StartAgentRun(ctx context.Context, req AgentRunRequest) (*AgentRunHandle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, rawai.ErrInvalidRequest
	}
	for _, opName := range req.AllowedOperations {
		if !p.isOperationAllowed(opName) {
			return nil, fmt.Errorf("%w: %q", ErrOperationNotAllowed, opName)
		}
	}

	select {
	case p.runSem <- struct{}{}:
	default:
		return nil, ErrRunCapacityExceeded
	}

	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		seq := p.runSeq.Add(1)
		runID = "run-" + strconv.FormatUint(seq, 10)
	}

	hub := rawai.NewStreamBroadcastHub(rawai.StreamHubOptions{
		ReplayCapacity:   128,
		SubscriberBuffer: 64,
		MaxSubscribers:   128,
	})
	handle := &AgentRunHandle{
		ID:        runID,
		Hub:       hub,
		StartedAt: time.Now(),
		done:      make(chan struct{}),
		status:    "running",
	}

	p.storeRunHandle(handle)

	p.runWG.Add(1)
	go func() {
		defer p.runWG.Done()
		defer func() { <-p.runSem }()
		p.executeStreamingRun(handle, req)
	}()

	return handle, nil
}

func (p *Pack) storeRunHandle(h *AgentRunHandle) {
	maxKeep := p.opts.MaxTrackedRuns
	if maxKeep <= 0 {
		maxKeep = defaultMaxTrackedRuns
	}
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if _, exists := p.runs[h.ID]; !exists {
		p.runOrder = append(p.runOrder, h.ID)
	}
	p.runs[h.ID] = h
	if len(p.runOrder) > maxKeep {
		// Evict oldest completed runs first so active runs remain addressable.
		kept := p.runOrder[:0]
		for _, id := range p.runOrder {
			cand := p.runs[id]
			if len(p.runs) > maxKeep && cand != nil && cand != h {
				select {
				case <-cand.done:
					if cand.Hub != nil {
						_ = cand.Hub.Close()
					}
					delete(p.runs, id)
					continue
				default:
				}
			}
			kept = append(kept, id)
		}
		p.runOrder = kept
	}
}

func (p *Pack) executeStreamingRun(handle *AgentRunHandle, req AgentRunRequest) {
	defer close(handle.done)

	timeout := 30 * time.Second
	if req.TimeoutMillis > 0 {
		timeout = time.Duration(req.TimeoutMillis) * time.Millisecond
	}
	runCtx, cancel := context.WithTimeout(p.packCtx, timeout)
	defer cancel()

	_, _ = handle.Hub.Publish(rawai.StreamEvent{
		Type:          rawai.EventCreated,
		InteractionID: handle.ID,
	})

	reg := rawai.NewToolRegistry()
	for _, rawOp := range req.AllowedOperations {
		opName := strings.TrimSpace(rawOp)
		if opName == "" {
			continue
		}
		toolName := opName
		reg.Register(rawai.ToolSpec{
			Name:        toolName,
			Description: "Executes registered application operation " + opName,
			Parameters:  map[string]any{"type": "object"},
		}, func(toolCtx context.Context, rawArgs json.RawMessage) (any, error) {
			in := map[string]any{}
			if len(rawArgs) > 0 && string(rawArgs) != "null" {
				if err := json.Unmarshal(rawArgs, &in); err != nil {
					return nil, err
				}
			}
			_, _ = handle.Hub.Publish(rawai.StreamEvent{
				Type:          rawai.EventToolCall,
				InteractionID: handle.ID,
				ToolCall: &rawai.ToolCall{
					Name:      toolName,
					Arguments: rawArgs,
				},
			})
			return p.app.ExecuteOperation(toolCtx, opName, in)
		})
	}

	if req.IncludeRAGTool {
		tenantScope := req.Tenant
		reg.Register(rawai.ToolSpec{
			Name:        "ai.rag.search",
			Description: "Hybrid BM25 + HNSW semantic and lexical search",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string"},
					"top_k": map[string]any{"type": "integer"},
				},
				"required": []string{"query"},
			},
		}, func(toolCtx context.Context, rawArgs json.RawMessage) (any, error) {
			var q RAGSearchRequest
			if err := json.Unmarshal(rawArgs, &q); err != nil {
				return nil, err
			}
			if tenantScope != "" {
				q.Tenant = tenantScope
			}
			_, _ = handle.Hub.Publish(rawai.StreamEvent{
				Type:          rawai.EventToolCall,
				InteractionID: handle.ID,
				ToolCall: &rawai.ToolCall{
					Name:      "ai.rag.search",
					Arguments: rawArgs,
				},
			})
			return p.HybridSearchRAG(toolCtx, q)
		})
	}

	maxTurns := req.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 6
	}
	maxConc := req.MaxConcurrency
	if maxConc <= 0 {
		maxConc = p.opts.DefaultToolConcurrency
		if maxConc <= 0 {
			maxConc = defaultToolConcurrency
		}
	}
	reserve := p.opts.SynthesisDeadlineReserve
	if reserve <= 0 {
		reserve = defaultSynthesisReserve
	}
	if timeout < reserve*2 {
		reserve = 0
	}

	aiReq := &rawai.Request{
		SystemInstruction: req.System,
		Prompt:            req.Prompt,
	}

	var (
		resp *rawai.Response
		err  error
	)
	if len(reg.Specs()) > 0 {
		resp, err = rawai.RunToolLoop(runCtx, p.Client, aiReq, reg, rawai.ToolLoopOptions{
			MaxTurns:        maxTurns,
			MaxConcurrency:  maxConc,
			DeadlineReserve: reserve,
		})
	} else {
		resp, err = p.Client.Generate(runCtx, aiReq)
	}

	handle.mu.Lock()
	if err != nil {
		handle.status = "failed"
		handle.finalErr = err
		handle.mu.Unlock()
		handle.Hub.Complete(err)
		return
	}

	handle.status = "completed"
	handle.finalText = resp.Text
	handle.finalUsage = resp.Usage
	handle.publishedDone = true
	handle.mu.Unlock()

	if resp.Text != "" {
		_, _ = handle.Hub.Publish(rawai.StreamEvent{
			Type:          rawai.EventTextDelta,
			InteractionID: handle.ID,
			Delta:         resp.Text,
		})
	}
	u := resp.Usage
	_, _ = handle.Hub.Publish(rawai.StreamEvent{
		Type:          rawai.EventCompleted,
		InteractionID: handle.ID,
		Usage:         &u,
	})
	handle.Hub.Complete(nil)
}

func (p *Pack) registerOrchestrationAndRAGRoutes(app *core.App) {
	// 1. Transport-agnostic Core Operations
	app.RegisterOperation("ai.rag.upsert", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		var req RAGUpsertRequest
		if err := decodeMapInto(input, &req); err != nil {
			return nil, err
		}
		return p.UpsertRAGDocument(ctx, req)
	})
	app.RegisterOperation("ai.rag.search", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		var req RAGSearchRequest
		if err := decodeMapInto(input, &req); err != nil {
			return nil, err
		}
		return p.HybridSearchRAG(ctx, req)
	})
	app.RegisterOperation("ai.mcp.mint_token", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		var req MintCapabilityRequest
		if err := decodeMapInto(input, &req); err != nil {
			return nil, err
		}
		tok, enc, err := p.MintCapabilityToken(req)
		if err != nil {
			return nil, err
		}
		return &MintCapabilityResult{
			TokenID:       tok.TokenID,
			Principal:     tok.Principal,
			ExpiresAtUnix: tok.ExpiresAtUnix,
			AllowedTools:  tok.AllowedTools,
			MaxCalls:      tok.MaxCalls,
			Encoded:       enc,
		}, nil
	})
	app.RegisterOperation("ai.mcp.revoke_token", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		tokenID, _ := input["token_id"].(string)
		if strings.TrimSpace(tokenID) == "" {
			return nil, errors.New("ai pack: token_id is required")
		}
		p.RevokeCapabilityToken(tokenID)
		return map[string]any{"revoked": true, "token_id": tokenID}, nil
	})
	app.RegisterOperation("ai.agent.start_run", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		var req AgentRunRequest
		if err := decodeMapInto(input, &req); err != nil {
			return nil, err
		}
		h, err := p.StartAgentRun(ctx, req)
		if err != nil {
			return nil, err
		}
		return h.Snapshot(), nil
	})

	// 2. Strongly-typed MCP Tools on p.MCPServer
	_ = mcp.RegisterTypedTool(p.MCPServer, mcp.ToolSpec{
		Name:        "ai.rag.upsert",
		Description: "Indexes a document passage into the hybrid BM25 + HNSW vector index",
	}, func(ctx context.Context, _ *mcp.CallContext, in RAGUpsertRequest) (*RAGUpsertResult, error) {
		return p.UpsertRAGDocument(ctx, in)
	})
	_ = mcp.RegisterTypedTool(p.MCPServer, mcp.ToolSpec{
		Name:        "ai.rag.search",
		Description: "Executes hybrid Okapi BM25 + HNSW Reciprocal Rank Fusion retrieval",
	}, func(ctx context.Context, _ *mcp.CallContext, in RAGSearchRequest) (*RAGSearchResult, error) {
		return p.HybridSearchRAG(ctx, in)
	})
	_ = mcp.RegisterTypedTool(p.MCPServer, mcp.ToolSpec{
		Name:        "ai.agent.run",
		Description: "Runs a concurrent deadline-budgeted agent tool loop and awaits completion",
	}, func(ctx context.Context, _ *mcp.CallContext, in AgentRunRequest) (AgentRunStatus, error) {
		h, err := p.StartAgentRun(ctx, in)
		if err != nil {
			return AgentRunStatus{}, err
		}
		return h.Wait(ctx)
	})

	// 3. HTTP Endpoints (Hybrid RAG + Streaming Agent Runs + SSE Replay)
	app.Router.Handle(http.MethodPost, "/_packs/ai/rag/upsert", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req RAGUpsertRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := p.UpsertRAGDocument(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/ai/rag/search", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req RAGSearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := p.HybridSearchRAG(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/ai/runs", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req AgentRunRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		h, err := p.StartAgentRun(r.Context(), req)
		if err != nil {
			code := http.StatusUnprocessableEntity
			if errors.Is(err, ErrRunCapacityExceeded) {
				code = http.StatusTooManyRequests
				w.Header().Set("Retry-After", "1")
			} else if errors.Is(err, ErrOperationNotAllowed) {
				code = http.StatusForbidden
			}
			_ = rawhttp.JSON(w, code, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusAccepted, h.Snapshot())
	}))

	app.Router.Handle(http.MethodGet, "/_packs/ai/runs/:id", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, ok := p.GetAgentRun(router.Param(r, "id"))
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": ErrRunNotFound.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, h.Snapshot())
	}))

	app.Router.Handle(http.MethodGet, "/_packs/ai/runs/:id/events", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, ok := p.GetAgentRun(router.Param(r, "id"))
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": ErrRunNotFound.Error()})
			return
		}
		_ = h.Hub.ServeSSE(w, r)
	}))
}

func decodeMapInto(input map[string]any, dst any) error {
	if len(input) == 0 {
		return nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}
