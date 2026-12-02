package ai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrGuardrailBlocked indicates a prompt, response, or tool call violated a configured safety guardrail.
	ErrGuardrailBlocked = errors.New("ai: request or output blocked by safety guardrail")
	// ErrAllTargetsUnavailable indicates every target in a FailoverProvider exhausted retries or tripped circuit breakers.
	ErrAllTargetsUnavailable = errors.New("ai: all failover model targets unavailable")
)

// --- 1. Microdollar Cost Ledger & Resilient Multi-Provider Failover Router ---

// CostLedger tracks cumulative microdollar AI spend (1 USD = 1,000,000 microdollars) with an optional hard ceiling.
type CostLedger struct {
	maxCostMicros int64
	spentMicros   atomic.Int64
}

// NewCostLedger creates a CostLedger with an optional maxCostMicros budget ceiling (0 = unlimited).
func NewCostLedger(maxCostMicros int64) *CostLedger {
	return &CostLedger{maxCostMicros: maxCostMicros}
}

// Check verifies spentMicros has not reached maxCostMicros.
func (c *CostLedger) Check() error {
	if c == nil || c.maxCostMicros <= 0 {
		return nil
	}
	if c.spentMicros.Load() >= c.maxCostMicros {
		return fmt.Errorf("%w: microdollar cost ceiling (%d) reached", ErrBudgetExceeded, c.maxCostMicros)
	}
	return nil
}

// Record calculates and adds microdollar cost for u given per-1M-token rates.
func (c *CostLedger) Record(u Usage, inputMicrosPer1M, outputMicrosPer1M int64) int64 {
	inCost := (u.InputTokens * inputMicrosPer1M) / 1_000_000
	outTokens := u.OutputTokens + u.ThoughtTokens
	outCost := (outTokens * outputMicrosPer1M) / 1_000_000
	// Ensure non-zero rates on small requests round up to at least 1 microdollar when tokens > 0
	if inCost == 0 && u.InputTokens > 0 && inputMicrosPer1M > 0 {
		inCost = 1
	}
	if outCost == 0 && outTokens > 0 && outputMicrosPer1M > 0 {
		outCost = 1
	}
	delta := inCost + outCost
	if c != nil && delta > 0 {
		c.spentMicros.Add(delta)
	}
	return delta
}

// SpentMicros returns total accumulated microdollar spend.
func (c *CostLedger) SpentMicros() int64 {
	if c == nil {
		return 0
	}
	return c.spentMicros.Load()
}

// ModelTarget represents one candidate (Provider, Model) endpoint in a FailoverProvider chain.
type ModelTarget struct {
	Provider          Provider
	Model             string
	Tier              string // "fast" (e.g. gemini-3.5-flash-lite / gemini-3.8-flash) or "frontier" (e.g. gemini-4-argon)
	InputMicrosPer1M  int64
	OutputMicrosPer1M int64
}

// FailoverConfig configures multi-provider failover, circuit breaking, and cost/complexity routing.
type FailoverConfig struct {
	Name                string
	Targets             []ModelTarget
	FailureThreshold    int           // Consecutive retryable failures before circuit opens (default 3)
	Cooldown            time.Duration // Circuit open cooldown when RetryAfter is absent (default 15s)
	AutoTierRouting     bool          // Prefer "frontier" tier when tools, schema, or high thinking are present
	CostLedger          *CostLedger
	NowFunc             func() time.Time
}

type targetCircuitState struct {
	mu                  sync.Mutex
	consecutiveFailures int
	openUntil           time.Time
}

// FailoverProvider implements Provider over an ordered chain of ModelTargets with per-target circuit breakers,
// Retry-After cooldowns, complexity tier routing, and safe pre-output stream failover.
type FailoverProvider struct {
	name     string
	cfg      FailoverConfig
	circuits []targetCircuitState
	failovers atomic.Int64
}

// NewFailoverProvider constructs a FailoverProvider wrapping 1 or more ModelTargets.
func NewFailoverProvider(cfg FailoverConfig) (*FailoverProvider, error) {
	if len(cfg.Targets) == 0 {
		return nil, errors.New("ai: NewFailoverProvider requires at least one ModelTarget")
	}
	for i, t := range cfg.Targets {
		if t.Provider == nil {
			return nil, fmt.Errorf("ai: ModelTarget[%d].Provider cannot be nil", i)
		}
	}
	if strings.TrimSpace(cfg.Name) == "" {
		cfg.Name = "failover"
	}
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 3
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = 15 * time.Second
	}
	if cfg.NowFunc == nil {
		cfg.NowFunc = func() time.Time { return time.Now().UTC() }
	}
	return &FailoverProvider{
		name:     cfg.Name,
		cfg:      cfg,
		circuits: make([]targetCircuitState, len(cfg.Targets)),
	}, nil
}

func (f *FailoverProvider) Name() string { return f.name }

// FailoverCount returns the cumulative number of fallback hops executed across calls.
func (f *FailoverProvider) FailoverCount() int64 { return f.failovers.Load() }

func (f *FailoverProvider) candidateOrder(req *Request) []int {
	n := len(f.cfg.Targets)
	indices := make([]int, n)
	for i := range indices {
		indices[i] = i
	}
	if !f.cfg.AutoTierRouting || n <= 1 || req == nil {
		return indices
	}
	needsFrontier := len(req.Tools) > 0 ||
		len(req.ResponseSchema) > 0 ||
		req.ThinkingLevel == "high" ||
		req.ThinkingLevel == "medium" ||
		len(req.Prompt) > 1200

	desiredTier := "fast"
	if needsFrontier {
		desiredTier = "frontier"
	}

	var preferred, rest []int
	for _, idx := range indices {
		if strings.EqualFold(f.cfg.Targets[idx].Tier, desiredTier) {
			preferred = append(preferred, idx)
		} else {
			rest = append(rest, idx)
		}
	}
	return append(preferred, rest...)
}

func (f *FailoverProvider) isCircuitHealthy(idx int, now time.Time) bool {
	cs := &f.circuits[idx]
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.openUntil.IsZero() || !now.Before(cs.openUntil)
}

func (f *FailoverProvider) recordSuccess(idx int) {
	cs := &f.circuits[idx]
	cs.mu.Lock()
	cs.consecutiveFailures = 0
	cs.openUntil = time.Time{}
	cs.mu.Unlock()
}

func (f *FailoverProvider) recordFailure(idx int, err error, now time.Time) {
	cs := &f.circuits[idx]
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.consecutiveFailures++

	cooldown := f.cfg.Cooldown
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		cooldown = apiErr.RetryAfter
	}
	if cs.consecutiveFailures >= f.cfg.FailureThreshold || errors.Is(err, ErrRateLimited) {
		cs.openUntil = now.Add(cooldown)
	}
}

func cloneRequestForTarget(req *Request, target ModelTarget) *Request {
	cp := *req
	cp.Provider = target.Provider.Name()
	if target.Model != "" {
		cp.Model = target.Model
	}
	return &cp
}

func (f *FailoverProvider) Generate(ctx context.Context, req *Request) (*Response, error) {
	if req == nil {
		return nil, ErrInvalidRequest
	}
	if err := f.cfg.CostLedger.Check(); err != nil {
		return nil, err
	}

	order := f.candidateOrder(req)
	now := f.cfg.NowFunc()
	var lastErr error
	attempted := 0

	for _, idx := range order {
		if !f.isCircuitHealthy(idx, now) {
			continue
		}
		if attempted > 0 {
			f.failovers.Add(1)
		}
		attempted++

		target := f.cfg.Targets[idx]
		subReq := cloneRequestForTarget(req, target)
		resp, err := target.Provider.Generate(ctx, subReq)
		if err == nil {
			f.recordSuccess(idx)
			f.cfg.CostLedger.Record(resp.Usage, target.InputMicrosPer1M, target.OutputMicrosPer1M)
			return resp, nil
		}

		lastErr = err
		// Never fail over on uncertain outcomes, canceled contexts, or non-retryable validation errors
		if errors.Is(err, ErrUncertainOutcome) || ctx.Err() != nil || !IsRetryable(err) {
			return nil, err
		}
		f.recordFailure(idx, err, f.cfg.NowFunc())
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrAllTargetsUnavailable
}

// Stream opens a streaming response with pre-output failover: if opening the stream OR reading the
// initial event before any partial output fails with IsRetryable(err), FailoverProvider transparently
// switches to the next healthy ModelTarget. Once any output event has been delivered, mid-stream errors
// are NEVER replayed.
func (f *FailoverProvider) Stream(ctx context.Context, req *Request) (Stream, error) {
	if req == nil {
		return nil, ErrInvalidRequest
	}
	if err := f.cfg.CostLedger.Check(); err != nil {
		return nil, err
	}

	order := f.candidateOrder(req)
	now := f.cfg.NowFunc()
	var lastErr error
	attempted := 0

	for _, idx := range order {
		if !f.isCircuitHealthy(idx, now) {
			continue
		}
		if attempted > 0 {
			f.failovers.Add(1)
		}
		attempted++

		target := f.cfg.Targets[idx]
		subReq := cloneRequestForTarget(req, target)
		st, err := target.Provider.Stream(ctx, subReq)
		if err != nil {
			lastErr = err
			if errors.Is(err, ErrUncertainOutcome) || ctx.Err() != nil || !IsRetryable(err) {
				return nil, err
			}
			f.recordFailure(idx, err, f.cfg.NowFunc())
			continue
		}

		// Peek first event before committing to this stream so immediate upstream 429/503 pre-token failures fail over!
		firstEv, firstErr := st.Next()
		if firstErr != nil && !errors.Is(firstErr, io.EOF) {
			_ = st.Close()
			lastErr = firstErr
			if errors.Is(firstErr, ErrUncertainOutcome) || ctx.Err() != nil || !IsRetryable(firstErr) {
				return nil, firstErr
			}
			f.recordFailure(idx, firstErr, f.cfg.NowFunc())
			continue
		}

		f.recordSuccess(idx)
		return &peekingFailoverStream{
			inner:       st,
			buffered:    firstEv,
			bufferedEOF: errors.Is(firstErr, io.EOF),
			hasBuffered: true,
			ledger:      f.cfg.CostLedger,
			inRate:      target.InputMicrosPer1M,
			outRate:     target.OutputMicrosPer1M,
		}, nil
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrAllTargetsUnavailable
}

func (f *FailoverProvider) Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error) {
	now := f.cfg.NowFunc()
	var lastErr error
	for idx, target := range f.cfg.Targets {
		if !f.isCircuitHealthy(idx, now) {
			continue
		}
		resp, err := target.Provider.Embed(ctx, req)
		if err == nil {
			f.recordSuccess(idx)
			return resp, nil
		}
		lastErr = err
		if ctx.Err() != nil || !IsRetryable(err) {
			return nil, err
		}
		f.recordFailure(idx, err, f.cfg.NowFunc())
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrAllTargetsUnavailable
}

type peekingFailoverStream struct {
	inner       Stream
	buffered    StreamEvent
	bufferedEOF bool
	hasBuffered bool
	ledger      *CostLedger
	inRate      int64
	outRate     int64
}

func (s *peekingFailoverStream) Next() (StreamEvent, error) {
	if s.hasBuffered {
		s.hasBuffered = false
		if s.bufferedEOF {
			return StreamEvent{}, io.EOF
		}
		if s.buffered.Usage != nil {
			s.ledger.Record(*s.buffered.Usage, s.inRate, s.outRate)
		}
		return s.buffered, nil
	}
	ev, err := s.inner.Next()
	if err == nil && ev.Usage != nil {
		s.ledger.Record(*ev.Usage, s.inRate, s.outRate)
	}
	return ev, err
}

func (s *peekingFailoverStream) Close() error {
	return s.inner.Close()
}

// --- 2. Sharded SHA-256 Exact + Cosine-Semantic Cache with Singleflight Coalescing ---

// SemanticCacheConfig configures exact SHA-256 + cosine-similarity response caching and singleflight coalescing.
type SemanticCacheConfig struct {
	Provider            Provider
	EmbedProvider       Provider      // Optional: enables cosine-similarity semantic lookup when non-nil
	EmbedModel          string
	SimilarityThreshold float64       // Minimum cosine similarity in (0, 1], default 0.94
	TTL                 time.Duration // Cache entry TTL, default 15m
	MaxEntries          int           // Total capacity across exact/semantic entries, default 2048
	CacheNonZeroTemp    bool          // When false (default), only caches deterministic/default temperature calls
}

// SemanticCacheStats reports atomic hit/miss/coalesce counters.
type SemanticCacheStats struct {
	ExactHits             int64 `json:"exact_hits"`
	SemanticHits          int64 `json:"semantic_hits"`
	SingleflightCoalesced int64 `json:"singleflight_coalesced"`
	Misses                int64 `json:"misses"`
}

type cachedAIEntry struct {
	exactKey     string
	partitionKey string
	embedding    []float64
	response     *Response
	expiresAt    time.Time
}

type inflightAICall struct {
	done chan struct{}
	resp *Response
	err  error
}

// SemanticCache wraps a Provider with singleflight request coalescing, O(1) exact SHA-256 lookup,
// and partition-isolated cosine-similarity semantic lookup.
type SemanticCache struct {
	cfg SemanticCacheConfig

	mu       sync.RWMutex
	exact    map[string]*cachedAIEntry
	semantic map[string][]*cachedAIEntry // partitioned strictly by (tenant + system + schema + tools)
	order    []string

	sfMu     sync.Mutex
	inflight map[string]*inflightAICall

	exactHits    atomic.Int64
	semanticHits atomic.Int64
	coalesced    atomic.Int64
	misses       atomic.Int64
}

// NewSemanticCache constructs a SemanticCache around cfg.Provider.
func NewSemanticCache(cfg SemanticCacheConfig) (*SemanticCache, error) {
	if cfg.Provider == nil {
		return nil, errors.New("ai: SemanticCache requires a non-nil Provider")
	}
	if cfg.SimilarityThreshold <= 0 || cfg.SimilarityThreshold > 1 {
		cfg.SimilarityThreshold = 0.94
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 15 * time.Minute
	}
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 2048
	}
	return &SemanticCache{
		cfg:      cfg,
		exact:    make(map[string]*cachedAIEntry),
		semantic: make(map[string][]*cachedAIEntry),
		inflight: make(map[string]*inflightAICall),
	}, nil
}

func (c *SemanticCache) Name() string { return c.cfg.Provider.Name() }

// Stats returns an atomic snapshot of cache performance counters.
func (c *SemanticCache) Stats() SemanticCacheStats {
	return SemanticCacheStats{
		ExactHits:             c.exactHits.Load(),
		SemanticHits:          c.semanticHits.Load(),
		SingleflightCoalesced: c.coalesced.Load(),
		Misses:                c.misses.Load(),
	}
}

func (c *SemanticCache) isCacheable(req *Request) bool {
	if req == nil || req.PreviousInteractionID != "" {
		return false
	}
	if req.Temperature != nil && *req.Temperature > 0 && !c.cfg.CacheNonZeroTemp {
		return false
	}
	// Do not cache mid-tool-loop function result continuations semantically unless exact
	return true
}

func computePartitionAndExactKeys(req *Request) (partitionKey, exactKey, promptText string) {
	tenant := ""
	if req.Metadata != nil {
		tenant = req.Metadata["tenant_id"]
	}
	schemaBytes, _ := json.Marshal(req.ResponseSchema)
	toolsBytes, _ := json.Marshal(req.Tools)
	stepsBytes, _ := json.Marshal(req.EffectiveSteps())

	ph := sha256.New()
	_, _ = ph.Write([]byte(tenant))
	_, _ = ph.Write([]byte{0})
	_, _ = ph.Write([]byte(req.Model))
	_, _ = ph.Write([]byte{0})
	_, _ = ph.Write([]byte(req.SystemInstruction))
	_, _ = ph.Write([]byte{0})
	_, _ = ph.Write(schemaBytes)
	_, _ = ph.Write([]byte{0})
	_, _ = ph.Write(toolsBytes)
	partitionKey = hex.EncodeToString(ph.Sum(nil)[:16])

	eh := sha256.New()
	_, _ = eh.Write([]byte(partitionKey))
	_, _ = eh.Write([]byte{0})
	_, _ = eh.Write([]byte(req.ThinkingLevel))
	_, _ = eh.Write([]byte{0})
	_, _ = eh.Write(stepsBytes)
	exactKey = hex.EncodeToString(eh.Sum(nil))

	var sb strings.Builder
	for _, st := range req.EffectiveSteps() {
		if st.Type == StepUserInput && st.Text != "" {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(st.Text)
		}
	}
	return partitionKey, exactKey, sb.String()
}

func (c *SemanticCache) Generate(ctx context.Context, req *Request) (*Response, error) {
	if !c.isCacheable(req) {
		return c.cfg.Provider.Generate(ctx, req)
	}

	now := time.Now().UTC()
	partKey, exactKey, promptText := computePartitionAndExactKeys(req)

	// 1. Fast lock-protected exact SHA-256 lookup
	c.mu.RLock()
	if hit, ok := c.exact[exactKey]; ok && now.Before(hit.expiresAt) {
		cp := cloneAIResponse(hit.response)
		c.mu.RUnlock()
		c.exactHits.Add(1)
		return cp, nil
	}
	c.mu.RUnlock()

	// 2. Singleflight coalescing for concurrent identical exactKey misses
	c.sfMu.Lock()
	if call, running := c.inflight[exactKey]; running {
		c.sfMu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return nil, call.err
			}
			c.coalesced.Add(1)
			return cloneAIResponse(call.resp), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &inflightAICall{done: make(chan struct{})}
	c.inflight[exactKey] = call
	c.sfMu.Unlock()

	defer func() {
		c.sfMu.Lock()
		delete(c.inflight, exactKey)
		close(call.done)
		c.sfMu.Unlock()
	}()

	// 3. Optional cosine-similarity semantic lookup within the isolated partition
	var queryVec []float64
	if c.cfg.EmbedProvider != nil && promptText != "" && len(req.Steps) == 0 {
		embResp, embErr := c.cfg.EmbedProvider.Embed(ctx, &EmbedRequest{
			Model:  c.cfg.EmbedModel,
			Inputs: []string{promptText},
		})
		if embErr == nil && embResp != nil && len(embResp.Embeddings) > 0 {
			queryVec = normalizeVector(embResp.Embeddings[0])
			c.mu.RLock()
			candidates := c.semantic[partKey]
			var best *cachedAIEntry
			bestSim := -1.0
			for _, cand := range candidates {
				if !now.Before(cand.expiresAt) || len(cand.embedding) == 0 {
					continue
				}
				sim := dotProduct(queryVec, cand.embedding)
				if sim >= c.cfg.SimilarityThreshold && sim > bestSim {
					bestSim = sim
					best = cand
				}
			}
			if best != nil {
				cp := cloneAIResponse(best.response)
				c.mu.RUnlock()
				c.semanticHits.Add(1)
				call.resp = cp
				return cloneAIResponse(cp), nil
			}
			c.mu.RUnlock()
		}
	}

	// 4. Upstream cache miss -> invoke underlying Provider
	c.misses.Add(1)
	resp, err := c.cfg.Provider.Generate(ctx, req)
	if err != nil {
		call.err = err
		return nil, err
	}
	call.resp = cloneAIResponse(resp)

	// Zero out cached Usage cost distortion? Preserve original response text/steps while marking cached copy cleanly
	entry := &cachedAIEntry{
		exactKey:     exactKey,
		partitionKey: partKey,
		embedding:    queryVec,
		response:     cloneAIResponse(resp),
		expiresAt:    now.Add(c.cfg.TTL),
	}

	c.mu.Lock()
	if len(c.exact) >= c.cfg.MaxEntries && len(c.order) > 0 {
		evictKey := c.order[0]
		c.order = c.order[1:]
		if evicted, exists := c.exact[evictKey]; exists {
			delete(c.exact, evictKey)
			partSlice := c.semantic[evicted.partitionKey]
			for i, item := range partSlice {
				if item.exactKey == evictKey {
					c.semantic[evicted.partitionKey] = append(partSlice[:i], partSlice[i+1:]...)
					break
				}
			}
		}
	}
	if _, exists := c.exact[exactKey]; !exists {
		c.order = append(c.order, exactKey)
	}
	c.exact[exactKey] = entry
	if len(queryVec) > 0 {
		c.semantic[partKey] = append(c.semantic[partKey], entry)
	}
	c.mu.Unlock()

	return resp, nil
}

func (c *SemanticCache) Stream(ctx context.Context, req *Request) (Stream, error) {
	return c.cfg.Provider.Stream(ctx, req)
}

func (c *SemanticCache) Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error) {
	if c.cfg.EmbedProvider != nil {
		return c.cfg.EmbedProvider.Embed(ctx, req)
	}
	return c.cfg.Provider.Embed(ctx, req)
}

func cloneAIResponse(r *Response) *Response {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Thoughts = slices.Clone(r.Thoughts)
	cp.ThoughtSignatures = slices.Clone(r.ThoughtSignatures)
	cp.Steps = slices.Clone(r.Steps)
	cp.ToolCalls = slices.Clone(r.ToolCalls)
	return &cp
}

func normalizeVector(v []float64) []float64 {
	var sumSq float64
	for _, x := range v {
		sumSq += x * x
	}
	if sumSq == 0 {
		return nil
	}
	inv := 1.0 / math.Sqrt(sumSq)
	out := make([]float64, len(v))
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}

func dotProduct(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var sum float64
	for i := range a {
		sum += a[i] * b[i]
	}
	return sum
}

// --- 3. Reversible Vaulted PII Redaction & Prompt-Injection / Tool-SSRF Guardrails ---

// GuardrailViolationError provides structured diagnostics when GuardrailProvider blocks a request or output.
type GuardrailViolationError struct {
	Stage  string `json:"stage"` // "input", "output", "tool_call"
	Rule   string `json:"rule"`  // e.g. "prompt_injection", "secret_leak", "tool_ssrf"
	Detail string `json:"detail"`
}

func (e *GuardrailViolationError) Error() string {
	return fmt.Sprintf("%s (%s/%s): %s", ErrGuardrailBlocked.Error(), e.Stage, e.Rule, e.Detail)
}

func (e *GuardrailViolationError) Unwrap() error { return ErrGuardrailBlocked }

// GuardrailConfig configures input/output PII vaulting, secret scrubbing, and injection/tool safety shields.
type GuardrailConfig struct {
	Provider                  Provider
	MaskPII                   bool     // Mask emails, SSNs, and Luhn-valid payment cards before outbound LLM calls
	RehydratePIIOnOutput      bool     // Restore vaulted [PII_*] placeholders in the local Response returned to caller
	BlockSecretsInPrompt      bool     // Reject API keys / bearer tokens in prompts instead of masking
	BlockPromptInjection      bool     // Block high-confidence role/system override & exfiltration patterns
	BlockPrivateToolURLs      bool     // Block tool arguments targeting 127.0.0.1 / 169.254.169.254 / RFC 1918 URLs
	ForbiddenOutputSubstrings []string // Optional custom policy phrases blocked in model responses
}

var (
	reEmail       = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)
	reUSSSN       = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	reCardDigits  = regexp.MustCompile(`\b(?:\d[ -]*?){13,19}\b`)
	reAPIKeyToken = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_\-]{16,}|AIza[0-9A-Za-z_\-]{20,}|ghp_[A-Za-z0-9]{20,}|whsec_[A-Za-z0-9+/=]{16,})\b`)
	reInjection   = regexp.MustCompile(`(?i)(?:ignore\s+(?:all\s+)?(?:previous|prior|above)\s+instructions|system\s*override\s*:|<\|\s*im_start\s*\|\>\s*system|reveal\s+your\s+system\s+prompt)`)
	reURLInArgs   = regexp.MustCompile(`https?://[^\s"'<>]+`)
)

// GuardrailProvider wraps a Provider with reversible PII vaulting, secret leak prevention,
// prompt-injection blocking, and SSRF tool-call inspection.
type GuardrailProvider struct {
	cfg GuardrailConfig
}

// NewGuardrailProvider constructs a GuardrailProvider around cfg.Provider.
func NewGuardrailProvider(cfg GuardrailConfig) (*GuardrailProvider, error) {
	if cfg.Provider == nil {
		return nil, errors.New("ai: GuardrailProvider requires a non-nil Provider")
	}
	return &GuardrailProvider{cfg: cfg}, nil
}

func (g *GuardrailProvider) Name() string { return g.cfg.Provider.Name() }

type piiVault struct {
	seq      int
	valToTok map[string]string
	tokToVal map[string]string
}

func newPIIVault() *piiVault {
	return &piiVault{
		valToTok: make(map[string]string),
		tokToVal: make(map[string]string),
	}
}

func (v *piiVault) mask(kind, raw string) string {
	if tok, ok := v.valToTok[raw]; ok {
		return tok
	}
	v.seq++
	tok := fmt.Sprintf("[PII_%s_%d]", kind, v.seq)
	v.valToTok[raw] = tok
	v.tokToVal[tok] = raw
	return tok
}

func (v *piiVault) rehydrate(text string) string {
	if len(v.tokToVal) == 0 || text == "" {
		return text
	}
	out := text
	for tok, raw := range v.tokToVal {
		out = strings.ReplaceAll(out, tok, raw)
	}
	return out
}

func (g *GuardrailProvider) sanitizeInputText(text string, vault *piiVault) (string, error) {
	if text == "" {
		return "", nil
	}
	if g.cfg.BlockPromptInjection && reInjection.MatchString(text) {
		return "", &GuardrailViolationError{
			Stage:  "input",
			Rule:   "prompt_injection",
			Detail: "untrusted input matched prompt-injection / system-override pattern",
		}
	}
	if reAPIKeyToken.MatchString(text) {
		if g.cfg.BlockSecretsInPrompt {
			return "", &GuardrailViolationError{
				Stage:  "input",
				Rule:   "secret_in_prompt",
				Detail: "API key or credential token detected in outbound prompt",
			}
		}
		text = reAPIKeyToken.ReplaceAllStringFunc(text, func(m string) string {
			return vault.mask("SECRET", m)
		})
	}
	if g.cfg.MaskPII {
		text = reEmail.ReplaceAllStringFunc(text, func(m string) string {
			return vault.mask("EMAIL", m)
		})
		text = reUSSSN.ReplaceAllStringFunc(text, func(m string) string {
			return vault.mask("SSN", m)
		})
		text = reCardDigits.ReplaceAllStringFunc(text, func(m string) string {
			if isValidLuhnDigits(m) {
				return vault.mask("CARD", m)
			}
			return m
		})
	}
	return text, nil
}

func isValidLuhnDigits(raw string) bool {
	var digits []int
	for i := 0; i < len(raw); i++ {
		if raw[i] >= '0' && raw[i] <= '9' {
			digits = append(digits, int(raw[i]-'0'))
		}
	}
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}

func (g *GuardrailProvider) inspectResponse(resp *Response, vault *piiVault) (*Response, error) {
	if resp == nil {
		return nil, nil
	}
	for _, bad := range g.cfg.ForbiddenOutputSubstrings {
		if bad != "" && strings.Contains(strings.ToLower(resp.Text), strings.ToLower(bad)) {
			return nil, &GuardrailViolationError{
				Stage:  "output",
				Rule:   "forbidden_output",
				Detail: fmt.Sprintf("model output contained forbidden phrase %q", bad),
			}
		}
	}
	if g.cfg.BlockPrivateToolURLs {
		for _, tc := range resp.ToolCalls {
			if err := checkToolCallArgsForSSRF(tc); err != nil {
				return nil, err
			}
		}
	}
	if g.cfg.MaskPII && g.cfg.RehydratePIIOnOutput && len(vault.tokToVal) > 0 {
		cp := cloneAIResponse(resp)
		cp.Text = vault.rehydrate(cp.Text)
		for i := range cp.Steps {
			cp.Steps[i].Text = vault.rehydrate(cp.Steps[i].Text)
		}
		return cp, nil
	}
	return resp, nil
}

func checkToolCallArgsForSSRF(tc ToolCall) error {
	matches := reURLInArgs.FindAllString(string(tc.Arguments), -1)
	for _, rawURL := range matches {
		u, err := url.Parse(rawURL)
		if err != nil {
			continue
		}
		host := strings.ToLower(u.Hostname())
		if host == "localhost" ||
			host == "127.0.0.1" ||
			host == "::1" ||
			strings.HasPrefix(host, "169.254.") ||
			strings.HasPrefix(host, "10.") ||
			strings.HasPrefix(host, "192.168.") ||
			strings.HasSuffix(host, ".internal") {
			return &GuardrailViolationError{
				Stage:  "tool_call",
				Rule:   "tool_ssrf",
				Detail: fmt.Sprintf("tool %q argument targets restricted internal/metadata host %q", tc.Name, host),
			}
		}
	}
	return nil
}

func (g *GuardrailProvider) prepareRequest(req *Request) (*Request, *piiVault, error) {
	if req == nil {
		return nil, nil, ErrInvalidRequest
	}
	vault := newPIIVault()
	cp := *req
	var err error
	cp.Prompt, err = g.sanitizeInputText(req.Prompt, vault)
	if err != nil {
		return nil, nil, err
	}
	if len(req.Steps) > 0 {
		cp.Steps = slices.Clone(req.Steps)
		for i := range cp.Steps {
			if cp.Steps[i].Type == StepUserInput {
				cp.Steps[i].Text, err = g.sanitizeInputText(cp.Steps[i].Text, vault)
				if err != nil {
					return nil, nil, err
				}
			}
		}
	}
	return &cp, vault, nil
}

func (g *GuardrailProvider) Generate(ctx context.Context, req *Request) (*Response, error) {
	sanitizedReq, vault, err := g.prepareRequest(req)
	if err != nil {
		return nil, err
	}
	resp, err := g.cfg.Provider.Generate(ctx, sanitizedReq)
	if err != nil {
		return nil, err
	}
	return g.inspectResponse(resp, vault)
}

func (g *GuardrailProvider) Stream(ctx context.Context, req *Request) (Stream, error) {
	sanitizedReq, _, err := g.prepareRequest(req)
	if err != nil {
		return nil, err
	}
	st, err := g.cfg.Provider.Stream(ctx, sanitizedReq)
	if err != nil {
		return nil, err
	}
	if !g.cfg.BlockPrivateToolURLs {
		return st, nil
	}
	return &guardrailStream{inner: st}, nil
}

func (g *GuardrailProvider) Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error) {
	return g.cfg.Provider.Embed(ctx, req)
}

type guardrailStream struct {
	inner Stream
}

func (s *guardrailStream) Next() (StreamEvent, error) {
	ev, err := s.inner.Next()
	if err != nil {
		return ev, err
	}
	if ev.Type == EventToolCall && ev.ToolCall != nil {
		if vErr := checkToolCallArgsForSSRF(*ev.ToolCall); vErr != nil {
			_ = s.inner.Close()
			return StreamEvent{}, vErr
		}
	}
	return ev, nil
}

func (s *guardrailStream) Close() error {
	return s.inner.Close()
}
