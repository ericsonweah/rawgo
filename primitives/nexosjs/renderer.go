package nexosjs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// BoundedOperationGate enforces a maximum active concurrency and bounded wait queue.
type BoundedOperationGate struct {
	maxConcurrent int
	maxQueued     int
	sem           chan struct{}
	mu            sync.Mutex
	queued        int
}

// NewBoundedOperationGate creates a new BoundedOperationGate.
func NewBoundedOperationGate(maxConcurrent, maxQueued int) *BoundedOperationGate {
	if maxConcurrent <= 0 {
		maxConcurrent = 16
	}
	if maxQueued < 0 {
		maxQueued = 32
	}
	return &BoundedOperationGate{
		maxConcurrent: maxConcurrent,
		maxQueued:     maxQueued,
		sem:           make(chan struct{}, maxConcurrent),
	}
}

// Acquire acquires an execution slot or returns NEXOS_GATE_SATURATED / context error.
func (g *BoundedOperationGate) Acquire(ctx context.Context) (func(), error) {
	select {
	case g.sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-g.sem })
		}, nil
	default:
	}

	g.mu.Lock()
	if g.queued >= g.maxQueued {
		g.mu.Unlock()
		return nil, NewError("NEXOS_GATE_SATURATED", "Operation concurrency and queue capacity exceeded.", http.StatusServiceUnavailable, map[string]any{
			"maxConcurrent": g.maxConcurrent,
			"maxQueued":     g.maxQueued,
		})
	}
	g.queued++
	g.mu.Unlock()

	select {
	case g.sem <- struct{}{}:
		g.mu.Lock()
		g.queued--
		g.mu.Unlock()
		var once sync.Once
		return func() {
			once.Do(func() { <-g.sem })
		}, nil
	case <-ctx.Done():
		g.mu.Lock()
		g.queued--
		g.mu.Unlock()
		return nil, NewError("NEXOS_OPERATION_CANCELLED", ctx.Err().Error(), http.StatusGatewayTimeout, nil)
	}
}

// RequestScopeCache provides per-request loader deduplication and tag invalidation.
type RequestScopeCache struct {
	mu      sync.Mutex
	entries map[string]any
	tags    map[string][]string
}

// NewRequestScopeCache creates a new per-request cache.
func NewRequestScopeCache() *RequestScopeCache {
	return &RequestScopeCache{
		entries: make(map[string]any),
		tags:    make(map[string][]string),
	}
}

// Load returns a cached value for key or computes and stores it under tags.
func (c *RequestScopeCache) Load(key string, tags []string, fn func() (any, error)) (any, bool, error) {
	c.mu.Lock()
	if val, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return val, true, nil
	}
	c.mu.Unlock()

	val, err := fn()
	if err != nil {
		return nil, false, err
	}
	c.mu.Lock()
	c.entries[key] = val
	for _, t := range tags {
		c.tags[t] = append(c.tags[t], key)
	}
	c.mu.Unlock()
	return val, false, nil
}

// Invalidate removes all cached entries associated with any of the given tags.
func (c *RequestScopeCache) Invalidate(tags ...string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	removed := 0
	for _, tag := range tags {
		for _, k := range c.tags[tag] {
			if _, ok := c.entries[k]; ok {
				delete(c.entries, k)
				removed++
			}
		}
		delete(c.tags, tag)
	}
	return removed
}

// Principal represents the authenticated identity and tenant context for a request.
type Principal struct {
	ID          string          `json:"id"`
	TenantID    string          `json:"tenantId"`
	Guards      map[string]bool `json:"guards"`
	Abilities   map[string]bool `json:"abilities"`
	StepUpValid bool            `json:"stepUpValid"`
}

// HasGuard checks if the principal satisfies the named authentication guard.
func (p *Principal) HasGuard(guard string) bool {
	if guard == "" || guard == "public" {
		return true
	}
	if p == nil || p.ID == "" {
		return false
	}
	return p.Guards[guard] || p.Guards["*"]
}

// HasAbility checks if the principal is granted the named authorization ability.
func (p *Principal) HasAbility(ability string) bool {
	if ability == "" || ability == "public" {
		return true
	}
	if p == nil || p.ID == "" {
		return false
	}
	return p.Abilities[ability] || p.Abilities["*"]
}

// LoaderContext carries request parameters, parent layout data, principal, and request-scoped cache into a loader stage.
type LoaderContext struct {
	Context    context.Context
	Route      RouteSpec
	Pathname   string
	Params     map[string]string
	Query      map[string]string
	ParentData map[string]any
	Principal  *Principal
	Cache      *RequestScopeCache
}

// LoaderFunc executes a single layout or page loader stage.
type LoaderFunc func(ctx *LoaderContext) (map[string]any, error)

// RenderContext carries all resolved data and metadata into layout, page, head, and boundary renderers.
type RenderContext struct {
	Context    context.Context
	BuildID    string
	Route      RouteSpec
	Pathname   string
	Params     map[string]string
	Query      map[string]string
	LoaderData map[string]any
	Head       HeadSpec
	Islands    []IslandSpec
	Nonce      string
	Generation RecoveryGeneration
	Error      error
}

// PageRendererFunc renders the inner page HTML for a route.
type PageRendererFunc func(ctx *RenderContext) (string, error)

// LayoutRendererFunc wraps child HTML in a layout shell.
type LayoutRendererFunc func(ctx *RenderContext, childHTML string) (string, error)

// BoundaryRendererFunc renders an error, not-found, or loading boundary.
type BoundaryRendererFunc func(ctx *RenderContext) (string, error)

// HeadContributorFunc computes dynamic HeadContribution metadata for a route or layout.
type HeadContributorFunc func(ctx *RenderContext) (HeadContribution, error)

// StreamChunk represents a single ordered chunk in a "stream" renderMode response.
type StreamChunk struct {
	ID   string `json:"id"`
	HTML string `json:"html"`
}

// StreamProducerFunc emits ordered stream chunks into the provided callback.
type StreamProducerFunc func(ctx *RenderContext, emit func(chunk StreamChunk) error) error

// StateProjectorFunc projects or filters the StateEnvelope before signing.
// It is forbidden from mutating island module, selector, policy, or assets.
type StateProjectorFunc func(ctx *RenderContext, env StateEnvelope) (StateEnvelope, error)

// LayoutRuntimeBinding binds optional loader, head, error, and render callbacks to a layout level.
type LayoutRuntimeBinding struct {
	ID             string
	SegmentKey     string
	OutletSelector string
	Islands        []IslandSpec
	Policy         *LoaderPolicy
	Load           LoaderFunc
	Head           HeadContributorFunc
	Render         LayoutRendererFunc
	ErrorBoundary  BoundaryRendererFunc
	NotFound       BoundaryRendererFunc
}

// RouteRuntimeBinding binds executable Go callbacks to a compiled RouteSpec.
type RouteRuntimeBinding struct {
	Layouts            []LayoutRuntimeBinding
	Load               LoaderFunc
	Head               HeadContributorFunc
	RenderPage         PageRendererFunc
	ErrorBoundary      BoundaryRendererFunc
	NotFoundBoundary   BoundaryRendererFunc
	LoadingBoundary    BoundaryRendererFunc
	StreamProducer     StreamProducerFunc
	SuspenseBoundaries []SuspenseBoundarySpec
	ParallelSlots      map[string]PageRendererFunc
	StaticPaths        func() ([]string, error)
	ProjectState       StateProjectorFunc
	Actions            map[string]ActionHandlerFunc
}

// RenderDocumentResult holds a rendered HTML document, its signed StateEnvelope, and HTTP status.
type RenderDocumentResult struct {
	Status     int                `json:"status"`
	Headers    map[string]string  `json:"headers"`
	HTML       string             `json:"html"`
	OutletHTML string             `json:"outletHtml"`
	HeadHTML   string             `json:"headHtml"`
	State      StateEnvelope      `json:"state"`
	Generation RecoveryGeneration `json:"generation"`
}

// Renderer executes NexosJS R1 server, static, stream, and client rendering with selective island hydration.
type Renderer struct {
	manifest         *AggregateManifest
	limits           RenderLimits
	recovery         *ClientRecoveryBoundary
	sensitiveStrings []string
	streamGate       *BoundedOperationGate
	mu               sync.RWMutex
	bindings         map[string]RouteRuntimeBinding
	loaderGates      map[string]*BoundedOperationGate
}

// NewRenderer creates a new NexosJS Renderer bound to a compiled AggregateManifest and ClientRecoveryBoundary.
func NewRenderer(manifest *AggregateManifest, recovery *ClientRecoveryBoundary, limits RenderLimits, sensitiveStrings []string) *Renderer {
	limits = limits.withDefaults()
	return &Renderer{
		manifest:         manifest,
		limits:           limits,
		recovery:         recovery,
		sensitiveStrings: sensitiveStrings,
		streamGate:       NewBoundedOperationGate(limits.MaxConcurrentStreams, limits.MaxConcurrentStreams),
		bindings:         make(map[string]RouteRuntimeBinding),
		loaderGates:      make(map[string]*BoundedOperationGate),
	}
}

// BindRoute registers the runtime execution callbacks for routeID.
func (r *Renderer) BindRoute(routeID string, binding RouteRuntimeBinding) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bindings[routeID] = binding
}

// MatchRoute matches an incoming pathname against the compiled routes in manifest and extracts path parameters.
func (r *Renderer) MatchRoute(pathname string) (*RouteSpec, map[string]string, bool) {
	clean := normalizeCleanPath(pathname)
	for i := range r.manifest.Routes {
		route := &r.manifest.Routes[i]
		if params, ok := matchRoutePattern(route.Path, clean); ok {
			return route, params, true
		}
	}
	return nil, nil, false
}

// ExecuteLoaderChain runs parent-to-leaf layout loaders followed by the page loader with per-stage authorization,
// bounded concurrency gates, timeouts, and request-scoped cache deduplication.
func (r *Renderer) ExecuteLoaderChain(ctx context.Context, route RouteSpec, binding RouteRuntimeBinding, pathname string, params, query map[string]string, principal *Principal, cache *RequestScopeCache) (map[string]any, error) {
	if cache == nil {
		cache = NewRequestScopeCache()
	}
	accumulated := make(map[string]any)

	// 1. Parent-to-leaf layout loaders
	for idx, layout := range binding.Layouts {
		if layout.Load == nil {
			continue
		}
		var pol LoaderPolicy
		if layout.Policy != nil {
			pol = *layout.Policy
		} else if idx < len(route.LayoutLoaders) {
			pol = route.LayoutLoaders[idx]
		} else {
			pol = LoaderPolicy{Guard: "public", Ability: "public", TimeoutMs: r.limits.MaxLoaderTimeoutMs, Concurrency: ConcurrencyLimits{Max: 16, MaxQueued: 32}}
		}
		stageData, err := r.runLoaderStage(ctx, fmt.Sprintf("%s:layout:%d", route.ID, idx), pol, route, pathname, params, query, accumulated, principal, cache, layout.Load)
		if err != nil {
			return nil, err
		}
		for k, v := range stageData {
			accumulated[k] = v
		}
	}

	// 2. Leaf page loader
	if binding.Load != nil {
		pol := LoaderPolicy{Guard: "public", Ability: "public", TimeoutMs: r.limits.MaxLoaderTimeoutMs, Concurrency: ConcurrencyLimits{Max: 16, MaxQueued: 32}}
		if route.Loader != nil {
			pol = *route.Loader
		}
		stageData, err := r.runLoaderStage(ctx, route.ID+":page", pol, route, pathname, params, query, accumulated, principal, cache, binding.Load)
		if err != nil {
			return nil, err
		}
		for k, v := range stageData {
			accumulated[k] = v
		}
	}

	normalized, err := SafeData(accumulated, r.limits)
	if err != nil {
		return nil, err
	}
	if m, ok := normalized.(map[string]any); ok {
		return m, nil
	}
	return accumulated, nil
}

func (r *Renderer) runLoaderStage(
	ctx context.Context,
	stageID string,
	policy LoaderPolicy,
	route RouteSpec,
	pathname string,
	params, query map[string]string,
	parentData map[string]any,
	principal *Principal,
	cache *RequestScopeCache,
	fn LoaderFunc,
) (map[string]any, error) {
	if !principal.HasGuard(policy.Guard) {
		return nil, NewError("NEXOS_LOADER_UNAUTHENTICATED", fmt.Sprintf("Loader stage '%s' requires guard '%s'.", stageID, policy.Guard), http.StatusUnauthorized, map[string]any{"stage": stageID, "guard": policy.Guard})
	}
	if !principal.HasAbility(policy.Ability) {
		return nil, NewError("NEXOS_LOADER_FORBIDDEN", fmt.Sprintf("Loader stage '%s' requires ability '%s'.", stageID, policy.Ability), http.StatusForbidden, map[string]any{"stage": stageID, "ability": policy.Ability})
	}

	gate := r.getLoaderGate(stageID, policy.Concurrency)
	release, err := gate.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	timeout := time.Duration(policy.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = time.Duration(r.limits.MaxLoaderTimeoutMs) * time.Millisecond
	}
	stageCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	parentCopy := make(map[string]any, len(parentData))
	for k, v := range parentData {
		parentCopy[k] = v
	}

	cacheKey := fmt.Sprintf("loader:%s:%s", stageID, pathname)
	val, _, err := cache.Load(cacheKey, policy.CacheTags, func() (any, error) {
		type res struct {
			data map[string]any
			err  error
		}
		ch := make(chan res, 1)
		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					if rErr, ok := rec.(error); ok {
						ch <- res{err: rErr}
					} else {
						ch <- res{err: fmt.Errorf("%v", rec)}
					}
				}
			}()
			d, e := fn(&LoaderContext{
				Context:    stageCtx,
				Route:      route,
				Pathname:   pathname,
				Params:     params,
				Query:      query,
				ParentData: parentCopy,
				Principal:  principal,
				Cache:      cache,
			})
			ch <- res{data: d, err: e}
		}()
		select {
		case out := <-ch:
			return out.data, out.err
		case <-stageCtx.Done():
			return nil, NewError("NEXOS_LOADER_TIMEOUT", fmt.Sprintf("Loader stage '%s' timed out.", stageID), http.StatusGatewayTimeout, map[string]any{"stage": stageID})
		}
	})
	if err != nil {
		return nil, err
	}
	if m, ok := val.(map[string]any); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

func (r *Renderer) getLoaderGate(stageID string, limits ConcurrencyLimits) *BoundedOperationGate {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g, ok := r.loaderGates[stageID]; ok {
		return g
	}
	g := NewBoundedOperationGate(limits.Max, limits.MaxQueued)
	r.loaderGates[stageID] = g
	return g
}

// RenderRoute executes the full rendering pipeline for pathname in server, static, or client mode.
func (r *Renderer) RenderRoute(ctx context.Context, pathname string, query map[string]string, principal *Principal, nonce string) (*RenderDocumentResult, error) {
	route, params, ok := r.MatchRoute(pathname)
	if !ok {
		return nil, NewError("NEXOS_ROUTE_NOT_FOUND", fmt.Sprintf("No route matched '%s'.", pathname), http.StatusNotFound, map[string]any{"pathname": pathname})
	}
	r.mu.RLock()
	binding := r.bindings[route.ID]
	r.mu.RUnlock()

	if route.RenderMode == RenderModeStatic && len(route.Parameters) > 0 {
		if binding.StaticPaths == nil {
			return nil, NewError("NEXOS_STATIC_PATH_ENUMERATION_REQUIRED", fmt.Sprintf("Static dynamic route '%s' requires a StaticPaths enumerator.", route.ID), http.StatusUnprocessableEntity, map[string]any{"routeId": route.ID})
		}
		allowedPaths, err := binding.StaticPaths()
		if err != nil {
			return nil, err
		}
		cleanPath := normalizeCleanPath(pathname)
		matchedAllowed := false
		for _, ap := range allowedPaths {
			if normalizeCleanPath(ap) == cleanPath {
				matchedAllowed = true
				break
			}
		}
		if !matchedAllowed {
			return nil, NewError("NEXOS_STATIC_PATH_NOT_ENUMERATED", fmt.Sprintf("Path '%s' is not enumerated in StaticPaths for route '%s'.", cleanPath, route.ID), http.StatusNotFound, map[string]any{"pathname": cleanPath})
		}
	}

	if route.RenderMode == RenderModeStatic {
		first, err := r.renderSinglePass(ctx, *route, binding, pathname, params, query, principal, nonce)
		if err != nil {
			return nil, err
		}
		second, err := r.renderSinglePass(ctx, *route, binding, pathname, params, query, principal, nonce)
		if err != nil {
			return nil, err
		}
		if first.HTML != second.HTML || first.State.Hash != second.State.Hash {
			return nil, NewError("NEXOS_STATIC_NONDETERMINISTIC", fmt.Sprintf("Static route '%s' failed two-pass byte-identical determinism check.", route.ID), http.StatusUnprocessableEntity, map[string]any{"routeId": route.ID})
		}
		return first, nil
	}

	return r.renderSinglePass(ctx, *route, binding, pathname, params, query, principal, nonce)
}

func (r *Renderer) renderSinglePass(
	ctx context.Context,
	route RouteSpec,
	binding RouteRuntimeBinding,
	pathname string,
	params, query map[string]string,
	principal *Principal,
	nonce string,
) (*RenderDocumentResult, error) {
	if nonce == "" {
		nonce = "nexos-default-nonce"
	}
	gen := r.recovery.Current()
	cache := NewRequestScopeCache()

	loaderData, loaderErr := r.ExecuteLoaderChain(ctx, route, binding, pathname, params, query, principal, cache)
	var rdSig *RedirectSignal
	if errors.As(loaderErr, &rdSig) {
		return &RenderDocumentResult{
			Status: rdSig.Status,
			Headers: map[string]string{
				"Location":        rdSig.Location,
				HeaderNexosBuild:   gen.BuildID,
				HeaderNexosRuntime: gen.RuntimeID,
				HeaderNexosEpoch:   gen.Epoch,
			},
			Generation: gen,
		}, nil
	}

	rctx := &RenderContext{
		Context:    ctx,
		BuildID:    r.manifest.BuildID(),
		Route:      route,
		Pathname:   normalizeCleanPath(pathname),
		Params:     params,
		Query:      query,
		LoaderData: loaderData,
		Islands:    cloneIslands(route.Islands),
		Nonce:      nonce,
		Generation: gen,
		Error:      loaderErr,
	}

	// Head contributions from outer-to-inner layouts and page
	contribs := []HeadContribution{{Title: r.manifest.Application["name"].(string), Canonical: rctx.Pathname}}
	for _, l := range binding.Layouts {
		if l.Head != nil {
			hc, err := l.Head(rctx)
			if err != nil {
				return nil, err
			}
			contribs = append(contribs, hc)
		}
	}
	if binding.Head != nil {
		hc, err := binding.Head(rctx)
		if err != nil {
			return nil, err
		}
		contribs = append(contribs, hc)
	}
	headSpec, err := NormalizeHead(contribs, r.limits)
	if err != nil {
		return nil, err
	}
	rctx.Head = headSpec
	headHTML := RenderHeadHTML(headSpec)

	status := http.StatusOK
	var innerHTML string

	if loaderErr != nil {
		handled, boundaryHTML, bStatus := r.recoverBoundary(rctx, binding, loaderErr)
		if !handled {
			return nil, loaderErr
		}
		innerHTML = boundaryHTML
		status = bStatus
	} else if route.RenderMode == RenderModeClient {
		innerHTML = `<div data-nexos-client-root="true"></div>`
	} else if binding.RenderPage != nil {
		pageHTML, pageErr := binding.RenderPage(rctx)
		if errors.As(pageErr, &rdSig) {
			return &RenderDocumentResult{
				Status: rdSig.Status,
				Headers: map[string]string{
					"Location":        rdSig.Location,
					HeaderNexosBuild:   gen.BuildID,
					HeaderNexosRuntime: gen.RuntimeID,
					HeaderNexosEpoch:   gen.Epoch,
				},
				Generation: gen,
			}, nil
		}
		if pageErr != nil {
			handled, boundaryHTML, bStatus := r.recoverBoundary(rctx, binding, pageErr)
			if !handled {
				return nil, pageErr
			}
			innerHTML = boundaryHTML
			status = bStatus
		} else {
			innerHTML = pageHTML
		}
	} else {
		innerHTML = fmt.Sprintf(`<section data-nexos-page="%s"><h1>%s</h1></section>`, EscapeAttribute(route.ID), EscapeHTML(headSpec.Title))
	}

	// Compose layouts from inner-to-outer so outer wraps inner
	outletHTML := innerHTML
	for i := len(binding.Layouts) - 1; i >= 0; i-- {
		if binding.Layouts[i].Render != nil {
			wrapped, lErr := binding.Layouts[i].Render(rctx, outletHTML)
			if lErr != nil {
				return nil, lErr
			}
			outletHTML = wrapped
		}
	}

	rawEnv := StateEnvelope{
		BuildID:    r.manifest.BuildID(),
		RouteID:    route.ID,
		Pathname:   rctx.Pathname,
		Mode:       route.RenderMode,
		Params:     params,
		LoaderData: loaderData,
		Head:       headSpec,
		ClientRoot: route.ClientRoot,
		Islands:    cloneIslands(route.Islands),
		Generation: &gen,
	}

	if binding.ProjectState != nil {
		projected, pErr := binding.ProjectState(rctx, rawEnv)
		if pErr != nil {
			return nil, pErr
		}
		if err := verifyIslandCapabilityLock(route.Islands, projected.Islands); err != nil {
			return nil, err
		}
		rawEnv = projected
	}

	signedEnv, scriptJSON, err := BuildStateEnvelope(rawEnv, r.limits)
	if err != nil {
		return nil, err
	}
	if err := AssertNoSensitiveCanaries(scriptJSON, r.sensitiveStrings, "#nexos-state"); err != nil {
		return nil, err
	}
	if err := AssertNoSensitiveCanaries(outletHTML, r.sensitiveStrings, "outletHtml"); err != nil {
		return nil, err
	}

	docHTML := buildFullDocumentHTML(headHTML, outletHTML, scriptJSON, signedEnv, nonce)
	return &RenderDocumentResult{
		Status: status,
		Headers: map[string]string{
			"Content-Type":    "text/html; charset=utf-8",
			"Cache-Control":   "no-store",
			HeaderNexosBuild:   gen.BuildID,
			HeaderNexosRuntime: gen.RuntimeID,
			HeaderNexosEpoch:   gen.Epoch,
		},
		HTML:       docHTML,
		OutletHTML: outletHTML,
		HeadHTML:   headHTML,
		State:      signedEnv,
		Generation: gen,
	}, nil
}

// RenderStream executes ordered streaming SSR with loading boundary shell, chunk backpressure, and canary scanning.
func (r *Renderer) RenderStream(ctx context.Context, w io.Writer, flusher http.Flusher, pathname string, query map[string]string, principal *Principal, nonce string) (*RenderDocumentResult, error) {
	if route, _, ok := r.MatchRoute(pathname); ok {
		r.mu.RLock()
		binding := r.bindings[route.ID]
		r.mu.RUnlock()
		if len(binding.SuspenseBoundaries) > 0 {
			return r.RenderOutOfOrderSuspenseStream(ctx, w, flusher, pathname, query, principal, nonce)
		}
	}

	release, err := r.streamGate.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	baseRes, err := r.RenderRoute(ctx, pathname, query, principal, nonce)
	if err != nil {
		return nil, err
	}
	route, _, _ := r.MatchRoute(pathname)
	r.mu.RLock()
	binding := r.bindings[route.ID]
	r.mu.RUnlock()

	if _, err := io.WriteString(w, baseRes.HTML); err != nil {
		return nil, err
	}
	if flusher != nil {
		flusher.Flush()
	}

	if binding.StreamProducer != nil {
		rctx := &RenderContext{
			Context:    ctx,
			BuildID:    r.manifest.BuildID(),
			Route:      *route,
			Pathname:   baseRes.State.Pathname,
			Params:     baseRes.State.Params,
			Query:      query,
			LoaderData: map[string]any{},
			Head:       baseRes.State.Head,
			Islands:    baseRes.State.Islands,
			Nonce:      nonce,
			Generation: baseRes.Generation,
		}
		if m, ok := baseRes.State.LoaderData.(map[string]any); ok {
			rctx.LoaderData = m
		}
		chunkCount := 0
		totalStreamBytes := 0
		err := binding.StreamProducer(rctx, func(chunk StreamChunk) error {
			chunkCount++
			if chunkCount > r.limits.MaxStreamChunks {
				return NewError("NEXOS_STREAM_CHUNK_LIMIT_EXCEEDED", "Stream exceeded maximum chunk count.", http.StatusUnprocessableEntity, nil)
			}
			if len(chunk.HTML) > r.limits.MaxStreamChunkBytes {
				return NewError("NEXOS_STREAM_CHUNK_BYTES_EXCEEDED", "Stream chunk exceeded maximum byte size.", http.StatusUnprocessableEntity, nil)
			}
			totalStreamBytes += len(chunk.HTML)
			if totalStreamBytes > r.limits.MaxStreamBytes {
				return NewError("NEXOS_STREAM_BUDGET_EXCEEDED", "Stream exceeded maximum total byte budget.", http.StatusUnprocessableEntity, nil)
			}
			if err := AssertNoSensitiveCanaries(chunk.HTML, r.sensitiveStrings, "stream-chunk:"+chunk.ID); err != nil {
				return err
			}
			fragment := fmt.Sprintf(`<template data-nexos-stream-chunk="%s">%s</template>`, EscapeAttribute(chunk.ID), chunk.HTML)
			if _, wErr := io.WriteString(w, fragment); wErr != nil {
				return wErr
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	completeTag := fmt.Sprintf(`<script type="module" nonce="%s" id="nexos-stream-complete" src="/__nexos/build/%s/browser/stream-complete.mjs"></script>`, EscapeAttribute(nonce), EscapeAttribute(r.manifest.BuildID()))
	if _, err := io.WriteString(w, completeTag); err != nil {
		return nil, err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return baseRes, nil
}

// RenderLoadingFragment renders the bounded loading boundary JSON payload for navigation prefetching.
func (r *Renderer) RenderLoadingFragment(ctx context.Context, pathname string) (map[string]any, error) {
	route, params, ok := r.MatchRoute(pathname)
	if !ok {
		return nil, NewError("NEXOS_ROUTE_NOT_FOUND", "Route not found.", http.StatusNotFound, nil)
	}
	r.mu.RLock()
	binding := r.bindings[route.ID]
	r.mu.RUnlock()

	htmlFrag := `<div data-nexos-loading="true">Loading...</div>`
	if binding.LoadingBoundary != nil {
		var err error
		htmlFrag, err = binding.LoadingBoundary(&RenderContext{
			Context:  ctx,
			BuildID:  r.manifest.BuildID(),
			Route:    *route,
			Pathname: normalizeCleanPath(pathname),
			Params:   params,
		})
		if err != nil {
			return nil, err
		}
	}
	if len(htmlFrag) > r.limits.MaxLoadingBytes {
		return nil, NewError("NEXOS_LOADING_BUDGET_EXCEEDED", "Loading boundary HTML exceeds byte budget.", http.StatusUnprocessableEntity, nil)
	}
	if err := AssertNoSensitiveCanaries(htmlFrag, r.sensitiveStrings, "loading-boundary"); err != nil {
		return nil, err
	}
	return map[string]any{
		"kind":    "nexos.loading-response",
		"buildId": r.manifest.BuildID(),
		"routeId": route.ID,
		"html":    htmlFrag,
	}, nil
}

func (r *Renderer) recoverBoundary(rctx *RenderContext, binding RouteRuntimeBinding, targetErr error) (bool, string, int) {
	rctx.Error = targetErr
	var nfSig *NotFoundSignal
	if errors.As(targetErr, &nfSig) {
		if binding.NotFoundBoundary != nil {
			htmlStr, err := binding.NotFoundBoundary(rctx)
			if err == nil {
				return true, htmlStr, http.StatusNotFound
			}
		}
		for i := len(binding.Layouts) - 1; i >= 0; i-- {
			if binding.Layouts[i].NotFound != nil {
				htmlStr, err := binding.Layouts[i].NotFound(rctx)
				if err == nil {
					return true, htmlStr, http.StatusNotFound
				}
			}
		}
		return true, `<section data-nexos-not-found="true"><h1>404 Not Found</h1></section>`, http.StatusNotFound
	}

	if binding.ErrorBoundary != nil {
		htmlStr, err := binding.ErrorBoundary(rctx)
		if err == nil {
			return true, htmlStr, ErrorStatus(targetErr, http.StatusInternalServerError)
		}
	}
	for i := len(binding.Layouts) - 1; i >= 0; i-- {
		if binding.Layouts[i].ErrorBoundary != nil {
			htmlStr, err := binding.Layouts[i].ErrorBoundary(rctx)
			if err == nil {
				return true, htmlStr, ErrorStatus(targetErr, http.StatusInternalServerError)
			}
		}
	}
	return false, "", http.StatusInternalServerError
}

func verifyIslandCapabilityLock(compiled, projected []IslandSpec) error {
	if len(compiled) != len(projected) {
		return NewError("NEXOS_STATE_CAPABILITY_ESCALATION", "Runtime state projection cannot add or remove compiled islands.", http.StatusUnprocessableEntity, nil)
	}
	for i := range compiled {
		c := compiled[i]
		p := projected[i]
		if c.ID != p.ID || c.Module != p.Module || c.Selector != p.Selector || c.Policy != p.Policy || c.ExportName != p.ExportName || len(c.Assets) != len(p.Assets) {
			return NewError("NEXOS_STATE_CAPABILITY_ESCALATION", fmt.Sprintf("Runtime state projection attempted to alter compiled island '%s' capabilities.", c.ID), http.StatusUnprocessableEntity, map[string]any{"islandId": c.ID})
		}
	}
	return nil
}

func buildFullDocumentHTML(headHTML, outletHTML, scriptJSON string, env StateEnvelope, nonce string) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html lang="en"><head>`)
	b.WriteString(headHTML)
	b.WriteString(`</head><body>`)
	b.WriteString(`<main data-nexos-outlet data-nexos-route="`)
	b.WriteString(EscapeAttribute(env.RouteID))
	b.WriteString(`">`)
	b.WriteString(outletHTML)
	b.WriteString(`</main>`)
	b.WriteString(`<script type="application/json" id="nexos-state" nonce="`)
	b.WriteString(EscapeAttribute(nonce))
	b.WriteString(`">`)
	b.WriteString(scriptJSON)
	b.WriteString(`</script>`)
	b.WriteString(`<script type="module" nonce="`)
	b.WriteString(EscapeAttribute(nonce))
	b.WriteString(`" src="/__nexos/build/`)
	b.WriteString(EscapeAttribute(env.BuildID))
	b.WriteString(`/browser/bootstrap.mjs"></script>`)
	b.WriteString(`</body></html>`)
	return b.String()
}

func cloneIslands(in []IslandSpec) []IslandSpec {
	out := make([]IslandSpec, len(in))
	for i, item := range in {
		props := make(map[string]any, len(item.Props))
		for k, v := range item.Props {
			props[k] = v
		}
		assets := make([]string, len(item.Assets))
		copy(assets, item.Assets)
		item.Props = props
		item.Assets = assets
		out[i] = item
	}
	return out
}

func normalizeCleanPath(p string) string {
	val := strings.TrimSpace(p)
	if idx := strings.IndexByte(val, '?'); idx >= 0 {
		val = val[:idx]
	}
	if val == "" || !strings.HasPrefix(val, "/") {
		val = "/" + val
	}
	if len(val) > 1 {
		val = strings.TrimSuffix(val, "/")
	}
	return val
}

func matchRoutePattern(pattern, cleanPath string) (map[string]string, bool) {
	if pattern == cleanPath {
		return map[string]string{}, true
	}
	patSegs := strings.Split(strings.Trim(pattern, "/"), "/")
	pathSegs := strings.Split(strings.Trim(cleanPath, "/"), "/")
	if pattern == "/" {
		return nil, cleanPath == "/"
	}
	params := make(map[string]string)
	for i, ps := range patSegs {
		if strings.HasPrefix(ps, ":") && strings.HasSuffix(ps, "*") {
			name := strings.TrimSuffix(strings.TrimPrefix(ps, ":"), "*")
			if i >= len(pathSegs) || pathSegs[i] == "" {
				return nil, false
			}
			params[name] = strings.Join(pathSegs[i:], "/")
			return params, true
		}
		if strings.HasPrefix(ps, "*") {
			name := strings.TrimPrefix(ps, "*")
			if i >= len(pathSegs) || pathSegs[i] == "" {
				return nil, false
			}
			params[name] = strings.Join(pathSegs[i:], "/")
			return params, true
		}
		if i >= len(pathSegs) {
			return nil, false
		}
		if strings.HasPrefix(ps, ":") {
			name := strings.TrimPrefix(ps, ":")
			if pathSegs[i] == "" || pathSegs[i] == "." || pathSegs[i] == ".." {
				return nil, false
			}
			params[name] = pathSegs[i]
			continue
		}
		if ps != pathSegs[i] {
			return nil, false
		}
	}
	if len(patSegs) != len(pathSegs) {
		return nil, false
	}
	return params, true
}
