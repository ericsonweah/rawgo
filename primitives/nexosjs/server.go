package nexosjs

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

//go:embed browser/*
var embeddedBrowserFS embed.FS

// BrowserAsset holds an embedded browser ESM module and its SHA-256 digests.
type BrowserAsset struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Content []byte `json:"-"`
	SHA256  string `json:"sha256"`
	SRI     string `json:"sri"`
	Bytes   int    `json:"bytes"`
}

var (
	browserAssetsOnce sync.Once
	browserAssetsMap  map[string]BrowserAsset
)

// EmbeddedBrowserAssets returns the map of first-party NexosJS browser runtime ESM modules embedded in this primitive.
func EmbeddedBrowserAssets() map[string]BrowserAsset {
	browserAssetsOnce.Do(func() {
		browserAssetsMap = make(map[string]BrowserAsset)
		entries, err := embeddedBrowserFS.ReadDir("browser")
		if err != nil {
			return
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			content, err := embeddedBrowserFS.ReadFile("browser/" + name)
			if err != nil {
				continue
			}
			browserAssetsMap[name] = BrowserAsset{
				Name:    name,
				Path:    "browser/" + name,
				Content: content,
				SHA256:  SHA256Hex(string(content)),
				SRI:     SRISHA256(content),
				Bytes:   len(content),
			}
		}
		// Add synthesized bootstrap.mjs and stream-complete.mjs
		bootstrapSrc := []byte("import { NexosBrowserRuntime } from './BrowserRuntime.js';\nglobalThis.__nexosRuntime = new NexosBrowserRuntime();\nexport default globalThis.__nexosRuntime;\n")
		browserAssetsMap["bootstrap.mjs"] = BrowserAsset{
			Name:    "bootstrap.mjs",
			Path:    "browser/bootstrap.mjs",
			Content: bootstrapSrc,
			SHA256:  SHA256Hex(string(bootstrapSrc)),
			SRI:     SRISHA256(bootstrapSrc),
			Bytes:   len(bootstrapSrc),
		}
		streamCompleteSrc := []byte("document.documentElement.setAttribute('data-nexos-stream-complete', 'true');\n")
		browserAssetsMap["stream-complete.mjs"] = BrowserAsset{
			Name:    "stream-complete.mjs",
			Path:    "browser/stream-complete.mjs",
			Content: streamCompleteSrc,
			SHA256:  SHA256Hex(string(streamCompleteSrc)),
			SRI:     SRISHA256(streamCompleteSrc),
			Bytes:   len(streamCompleteSrc),
		}
	})
	out := make(map[string]BrowserAsset, len(browserAssetsMap))
	for k, v := range browserAssetsMap {
		out[k] = v
	}
	return out
}

// ServerOptions configures a standalone or MVC-integrated NexosJS HTTP Server.
type ServerOptions struct {
	Manifest          *AggregateManifest
	Recovery          *ClientRecoveryBoundary
	Limits            RenderLimits
	SensitiveStrings  []string
	CSRFSecret        []byte
	AllowedOrigins    []string
	ManagementToken   string
	ManagementBase    string
	ExposeHealth      bool
	PrincipalResolver func(r *http.Request) *Principal
	NonceGenerator    func(r *http.Request) string
	TransactionFactory func(r *http.Request) (TransactionHandle, error)
	CacheInvalidator  func(tags ...string) error
	AuditSink         func(event map[string]any)
}

// Server is the complete, self-contained net/http bridge for NexosJS:
// - Serves SSR, Static, Stream, and Client routes with CSP nonces and #nexos-state SHA-256 envelopes
// - Serves navigation (application/vnd.nexos.page+json) and loading (application/vnd.nexos.loading+json) projections
// - Serves CSRF bootstrap (GET <actionPath>/csrf) and fail-closed named route actions (POST /__nexos/mutations/actions/...)
// - Enforces R1.49 ClientRecoveryBoundary across reads, navigation, actions, and protocols
// - Serves immutable build-scoped browser runtime assets (/ __nexos/build/<buildId>/browser/*) with SHA-256 SRI
// - Serves token-protected read-only ManagementPlane (/internal/nexos/* and /health/*)
type Server struct {
	manifest          *AggregateManifest
	recovery          *ClientRecoveryBoundary
	renderer          *Renderer
	actions           *ActionExecutor
	protocols         *ProtocolDispatcher
	metrics           *BoundedMetricsRegistry
	studio            *AggregateStudio
	management        *ManagementPlane
	ledger            *ConformanceLedger
	releaseGate       *ReleaseGate
	principalResolver func(r *http.Request) *Principal
	nonceGenerator    func(r *http.Request) string

	mu            sync.RWMutex
	actionHandlers map[string]ActionHandlerFunc
	actionByPath   map[string]CompiledActionContract
	customAssets   map[string][]byte
}

// NewServer creates and wires a complete NexosJS Server from ServerOptions.
func NewServer(opts ServerOptions) (*Server, error) {
	if opts.Manifest == nil {
		return nil, NewError("NEXOS_MANIFEST_REQUIRED", "NewServer requires a compiled AggregateManifest.", http.StatusBadRequest, nil)
	}
	limits := opts.Limits.withDefaults()
	recovery := opts.Recovery
	if recovery == nil {
		var err error
		recovery, err = NewClientRecoveryBoundary(RecoveryGeneration{
			BuildID: opts.Manifest.BuildID(),
			Epoch:   "r1-49",
		})
		if err != nil {
			return nil, err
		}
	}

	renderer := NewRenderer(opts.Manifest, recovery, limits, opts.SensitiveStrings)
	actions := NewActionExecutor(ActionExecutorOptions{
		Recovery:         recovery,
		Limits:           limits,
		CSRFSecret:       opts.CSRFSecret,
		AllowedOrigins:   opts.AllowedOrigins,
		CacheInvalidator: opts.CacheInvalidator,
		AuditSink:        opts.AuditSink,
	})

	var protoSpecs []ProtocolContractSpec
	if pc, ok := opts.Manifest.ProtocolContracts["httpReads"].(map[string]any); ok {
		if list, ok := pc["contracts"].([]ProtocolContractSpec); ok {
			protoSpecs = append(protoSpecs, list...)
		}
	}
	protocols := NewProtocolDispatcher(protoSpecs, recovery, limits)
	metrics := NewBoundedMetricsRegistry("nexos", 128, 2048, 256)
	ledger := NewConformanceLedger()
	PopulateDefaultPassingLedger(ledger)
	releaseGate := NewReleaseGate(NexosVersion, "NX-022")
	releaseReport := releaseGate.Evaluate(opts.Manifest.BuildID(), ledger, nil)
	studio := NewAggregateStudio(opts.Manifest, metrics, recovery, releaseReport)
	exposeHealth := true
	if !opts.ExposeHealth && opts.ManagementToken == "" {
		exposeHealth = true
	}
	management := NewManagementPlane(studio, opts.ManagementToken, opts.ManagementBase, exposeHealth)

	actionByPath := make(map[string]CompiledActionContract)
	for _, route := range opts.Manifest.Routes {
		for _, ac := range route.CompiledActions {
			actionByPath[ac.Path] = ac
		}
	}

	return &Server{
		manifest:          opts.Manifest,
		recovery:          recovery,
		renderer:          renderer,
		actions:           actions,
		protocols:         protocols,
		metrics:           metrics,
		studio:            studio,
		management:        management,
		ledger:            ledger,
		releaseGate:       releaseGate,
		principalResolver: opts.PrincipalResolver,
		nonceGenerator:    opts.NonceGenerator,
		actionHandlers:    make(map[string]ActionHandlerFunc),
		actionByPath:      actionByPath,
		customAssets:      make(map[string][]byte),
	}, nil
}

// Manifest returns the compiled AggregateManifest.
func (s *Server) Manifest() *AggregateManifest { return s.manifest }

// Recovery returns the active ClientRecoveryBoundary.
func (s *Server) Recovery() *ClientRecoveryBoundary { return s.recovery }

// Renderer returns the route Renderer.
func (s *Server) Renderer() *Renderer { return s.renderer }

// Actions returns the fail-closed ActionExecutor.
func (s *Server) Actions() *ActionExecutor { return s.actions }

// Protocols returns the ProtocolDispatcher.
func (s *Server) Protocols() *ProtocolDispatcher { return s.protocols }

// Metrics returns the BoundedMetricsRegistry.
func (s *Server) Metrics() *BoundedMetricsRegistry { return s.metrics }

// Studio returns the AggregateStudio.
func (s *Server) Studio() *AggregateStudio { return s.studio }

// ReleaseGate returns the Article XXI ReleaseGate and ConformanceLedger.
func (s *Server) ReleaseGate() (*ReleaseGate, *ConformanceLedger) { return s.releaseGate, s.ledger }

// BindRoute registers the runtime rendering, loader, and action handlers for routeID.
func (s *Server) BindRoute(routeID string, binding RouteRuntimeBinding) {
	s.renderer.BindRoute(routeID, binding)
	if len(binding.Actions) > 0 {
		s.mu.Lock()
		for name, fn := range binding.Actions {
			s.actionHandlers[routeID+":"+name] = fn
		}
		s.mu.Unlock()
	}
}

// RegisterClientAsset registers an immutable client JS/MJS module under /__nexos/build/<buildId>/<relPath>.
func (s *Server) RegisterClientAsset(relPath string, content []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.customAssets[ strings.TrimPrefix(relPath, "/")] = content
}

// ServeHTTP implements net/http.Handler for the complete NexosJS server bridge.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cleanPath := normalizeCleanPath(r.URL.Path)
	_, _ = s.metrics.Increment("http_requests_total", 1, map[string]string{"method": r.Method})

	// 1. Management Plane & Health Probes
	if s.management.Matches(cleanPath) {
		s.management.ServeHTTP(w, r)
		return
	}

	// 2. Immutable Build Assets & Embedded Browser Runtime
	buildPrefix := "/__nexos/build/" + s.manifest.BuildID() + "/"
	if strings.HasPrefix(cleanPath, buildPrefix) {
		rel := strings.TrimPrefix(cleanPath, buildPrefix)
		s.serveBuildAsset(w, r, rel)
		return
	}
	if strings.HasPrefix(cleanPath, "/__nexos/runtime/") {
		rel := "browser/" + strings.TrimPrefix(cleanPath, "/__nexos/runtime/")
		s.serveBuildAsset(w, r, rel)
		return
	}

	// 3. Named Route Action CSRF Bootstrap & Mutation Execution
	if strings.HasPrefix(cleanPath, "/__nexos/mutations/actions/") {
		s.serveActionEndpoint(w, r, cleanPath)
		return
	}

	// 4. Route Rendering (HTML, Streaming, Navigation JSON, Loading JSON)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		s.writeJSONError(w, NewError("NEXOS_METHOD_NOT_ALLOWED", "Page routes only accept GET or HEAD.", http.StatusMethodNotAllowed, nil))
		return
	}

	accept := r.Header.Get("Accept")
	isNavJSON := strings.Contains(accept, "application/vnd.nexos.page+json")
	isLoadingJSON := strings.Contains(accept, "application/vnd.nexos.loading+json")
	isFlight := strings.Contains(accept, MimeNexosFlight)
	isLayoutDiff := strings.Contains(accept, MimeNexosLayoutDiff)
	fromPath := strings.TrimSpace(r.Header.Get(HeaderNexosFromPath))

	_, admitErr := s.recovery.Admit(r, RecoveryAdmissionOptions{
		Operation:          "render",
		BootstrapProtected: !isNavJSON && !isLoadingJSON && !isFlight && !isLayoutDiff,
		Method:             r.Method,
		Accept:             accept,
	})
	if admitErr != nil {
		s.writeJSONError(w, admitErr)
		return
	}

	s.recovery.StampHeaders(w)
	nonce := "nexos-nonce-default"
	if s.nonceGenerator != nil {
		if n := s.nonceGenerator(r); n != "" {
			nonce = n
		}
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'self'; script-src 'self' 'nonce-%s'; object-src 'none'; base-uri 'self'", nonce))

	if isLoadingJSON {
		payload, err := s.renderer.RenderLoadingFragment(r.Context(), cleanPath)
		if err != nil {
			s.writeJSONError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.nexos.loading+json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		raw, _ := StableJSON(payload)
		_, _ = w.Write([]byte(raw))
		return
	}

	principal := s.resolvePrincipal(r)
	query := flattenQuery(r)

	if isFlight {
		w.Header().Set("Content-Type", MimeNexosFlight+"; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		flusher, _ := w.(http.Flusher)
		if _, err := s.renderer.RenderFlightStream(r.Context(), w, flusher, fromPath, cleanPath, query, principal, nonce); err != nil {
			return
		}
		return
	}

	if isLayoutDiff {
		diff, err := s.renderer.RenderPartialNavigation(r.Context(), fromPath, cleanPath, query, principal, nonce)
		if err != nil {
			s.writeJSONError(w, err)
			return
		}
		w.Header().Set("Content-Type", MimeNexosLayoutDiff+"; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		raw, _ := StableJSON(diff)
		_, _ = w.Write([]byte(raw))
		return
	}

	route, _, matched := s.renderer.MatchRoute(cleanPath)
	if matched && route.RenderMode == RenderModeStream && !isNavJSON {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		flusher, _ := w.(http.Flusher)
		if _, err := s.renderer.RenderStream(r.Context(), w, flusher, cleanPath, query, principal, nonce); err != nil {
			// If headers weren't flushed yet we could write error, otherwise stream closes cleanly
			return
		}
		return
	}

	res, err := s.renderer.RenderRoute(r.Context(), cleanPath, query, principal, nonce)
	if err != nil {
		s.writeJSONError(w, err)
		return
	}

	if loc, isRedirect := res.Headers["Location"]; isRedirect {
		if isNavJSON {
			w.Header().Set("x-nexos-redirect", loc)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Location", loc)
		w.WriteHeader(res.Status)
		return
	}

	if isNavJSON {
		navPayload := map[string]any{
			"kind":       "nexos.navigation-response",
			"buildId":    s.manifest.BuildID(),
			"routeId":    res.State.RouteID,
			"status":     res.Status,
			"outletHtml": res.OutletHTML,
			"headHtml":   res.HeadHTML,
			"state":      res.State,
		}
		if fromPath != "" {
			if diff, dErr := s.renderer.RenderPartialNavigation(r.Context(), fromPath, cleanPath, query, principal, nonce); dErr == nil {
				navPayload["layoutDiff"] = diff
			}
		}
		w.Header().Set("Content-Type", "application/vnd.nexos.page+json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(res.Status)
		raw, _ := StableJSON(navPayload)
		_, _ = w.Write([]byte(raw))
		return
	}

	for k, v := range res.Headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(res.Status)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, res.HTML)
	}
}

func (s *Server) serveBuildAsset(w http.ResponseWriter, r *http.Request, rel string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	s.mu.RLock()
	custom, hasCustom := s.customAssets[rel]
	s.mu.RUnlock()
	if hasCustom {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Nexos-SRI", SRISHA256(custom))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(custom)
		}
		return
	}
	if strings.HasPrefix(rel, "browser/") {
		name := strings.TrimPrefix(rel, "browser/")
		assets := EmbeddedBrowserAssets()
		if asset, ok := assets[name]; ok {
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Nexos-SRI", asset.SRI)
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(asset.Content)
			}
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
}

func (s *Server) serveActionEndpoint(w http.ResponseWriter, r *http.Request, cleanPath string) {
	gen, err := s.recovery.Admit(r, RecoveryAdmissionOptions{
		Operation:          "action",
		BootstrapProtected: false,
		Method:             r.Method,
		Accept:             r.Header.Get("Accept"),
	})
	if err != nil {
		s.writeJSONError(w, err)
		return
	}
	s.recovery.StampHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")

	principal := s.resolvePrincipal(r)

	// Check if CSRF bootstrap endpoint: GET <actionPath>/csrf
	if strings.HasSuffix(cleanPath, "/csrf") && r.Method == http.MethodGet {
		actionPath := strings.TrimSuffix(cleanPath, "/csrf")
		contract, _, ok := s.matchActionContract(actionPath)
		if !ok {
			s.writeJSONError(w, NewError("NEXOS_ACTION_NOT_FOUND", "Action contract not found.", http.StatusNotFound, nil))
			return
		}
		token := s.actions.BootstrapCSRF(principal.ID, contract.ID, gen)
		w.WriteHeader(http.StatusOK)
		raw, _ := StableJSON(map[string]any{
			"ok":        true,
			"actionId":  contract.ID,
			"csrfToken": token,
		})
		_, _ = w.Write([]byte(raw))
		return
	}

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		s.writeJSONError(w, NewError("NEXOS_METHOD_NOT_ALLOWED", "Action mutations require POST.", http.StatusMethodNotAllowed, nil))
		return
	}

	contract, params, ok := s.matchActionContract(cleanPath)
	if !ok {
		s.writeJSONError(w, NewError("NEXOS_ACTION_NOT_FOUND", "Action contract not found.", http.StatusNotFound, nil))
		return
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, int64(contract.Policy.MaxResponseBytes)+1024))
	if err != nil {
		s.writeJSONError(w, NewError("NEXOS_ACTION_BODY_INVALID", "Failed to read action body.", http.StatusBadRequest, nil))
		return
	}
	bodyMap := map[string]any{}
	if len(strings.TrimSpace(string(bodyBytes))) > 0 {
		if err := json.Unmarshal(bodyBytes, &bodyMap); err != nil {
			s.writeJSONError(w, NewError("NEXOS_ACTION_JSON_INVALID", "Action body must be a valid JSON object.", http.StatusBadRequest, nil))
			return
		}
	}

	s.mu.RLock()
	handler := s.actionHandlers[contract.RouteID+":"+contract.ActionName]
	s.mu.RUnlock()

	res, execErr := s.actions.Execute(r.Context(), contract, handler, ActionExecuteRequest{
		Params:         params,
		Body:           bodyMap,
		Principal:      principal,
		CSRFToken:      r.Header.Get("X-Csrf-Token"),
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
		StepUpToken:    r.Header.Get("X-Nexos-Step-Up"),
		Origin:         r.Header.Get("Origin"),
		Headers:        r.Header,
		ExpectedGen:    &gen,
	})
	if execErr != nil {
		st := ErrorStatus(execErr, http.StatusInternalServerError)
		if res != nil && res.Status > 0 {
			st = res.Status
		}
		w.WriteHeader(st)
		raw, _ := StableJSON(map[string]any{
			"ok":               false,
			"replayed":         res != nil && res.Replayed,
			"uncertainOutcome": res != nil && res.UncertainOutcome,
			"error": map[string]any{
				"code":    ErrorCode(execErr, "NEXOS_ACTION_FAILED"),
				"message": execErr.Error(),
			},
		})
		_, _ = w.Write([]byte(raw))
		return
	}

	w.WriteHeader(res.Status)
	raw, _ := StableJSON(map[string]any{
		"ok":             true,
		"data":           res.Data,
		"replayed":       res.Replayed,
		"effectsPending": res.EffectsPending,
		"idempotencyKey": res.IdempotencyKey,
	})
	_, _ = w.Write([]byte(raw))
}

func (s *Server) matchActionContract(actionPath string) (CompiledActionContract, map[string]string, bool) {
	if c, ok := s.actionByPath[actionPath]; ok {
		return c, map[string]string{}, true
	}
	for pattern, c := range s.actionByPath {
		if params, ok := matchRoutePattern(pattern, actionPath); ok {
			return c, params, true
		}
	}
	return CompiledActionContract{}, nil, false
}

func (s *Server) resolvePrincipal(r *http.Request) *Principal {
	if s.principalResolver != nil {
		if p := s.principalResolver(r); p != nil {
			return p
		}
	}
	return &Principal{
		ID:        "anonymous",
		TenantID:  "default",
		Guards:    map[string]bool{"public": true},
		Abilities: map[string]bool{"public": true},
	}
}

func (s *Server) writeJSONError(w http.ResponseWriter, err error) {
	s.recovery.StampHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	status := ErrorStatus(err, http.StatusInternalServerError)
	w.WriteHeader(status)
	raw, _ := StableJSON(map[string]any{
		"ok": false,
		"error": map[string]any{
			"code":    ErrorCode(err, "NEXOS_ERROR"),
			"message": err.Error(),
		},
	})
	_, _ = w.Write([]byte(raw))
}

func flattenQuery(r *http.Request) map[string]string {
	q := r.URL.Query()
	out := make(map[string]string, len(q))
	for k, vals := range q {
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out
}
