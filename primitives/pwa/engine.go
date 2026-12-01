package pwa

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var validNamespaceRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,48}$`)

// DiagnosticEvent represents a structured observability event emitted by either the Go server
// components or the browser runtime (via POST <Endpoint>/diagnostics).
type DiagnosticEvent struct {
	Timestamp time.Time         `json:"timestamp"`
	Category  string            `json:"category"` // "manifest", "sw", "cache", "outbox", "push", "security"
	Type      string            `json:"type"`
	Message   string            `json:"message"`
	Version   string            `json:"version,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// Redacted returns a copy of DiagnosticEvent with any sensitive metadata keys masked.
func (e DiagnosticEvent) Redacted() DiagnosticEvent {
	cp := e
	if len(e.Metadata) > 0 {
		cp.Metadata = make(map[string]string, len(e.Metadata))
		for k, v := range e.Metadata {
			lk := strings.ToLower(k)
			if strings.Contains(lk, "secret") || strings.Contains(lk, "private") ||
				strings.Contains(lk, "token") || strings.Contains(lk, "auth") ||
				strings.Contains(lk, "password") || strings.Contains(lk, "p256dh") {
				cp.Metadata[k] = "[REDACTED]"
			} else {
				cp.Metadata[k] = v
			}
		}
	}
	return cp
}

// InstrumentationHooks allows applications or MVC to observe PWA lifecycle and security events.
type InstrumentationHooks struct {
	OnDiagnostic func(event DiagnosticEvent)
}

// CustomIcon represents an application-supplied icon asset served under <Endpoint>/icons/<Name>.
type CustomIcon struct {
	ContentType string
	Data        []byte
}

// ServiceWorkerConfig configures Service Worker script generation, caching rules, and recovery.
type ServiceWorkerConfig struct {
	Enabled                     bool             `json:"enabled"`
	ActivationPolicy            ActivationPolicy `json:"activation_policy"`
	ClaimClients                bool             `json:"claim_clients"`
	KillSwitch                  bool             `json:"kill_switch"`
	AllowReplaceUnrelatedWorker bool             `json:"allow_replace_unrelated_worker"`
	InstallCooldownMS           int64            `json:"install_cooldown_ms"`
	SensitiveExclusions         []string         `json:"sensitive_exclusions,omitempty"`
	Precache                    []PrecacheEntry  `json:"precache,omitempty"`
	Rules                       []CacheRule      `json:"rules,omitempty"`
	Budget                      CacheBudget      `json:"budget"`
}

// Config configures a standalone RawGo PWA Engine instance.
type Config struct {
	Namespace        string                `json:"namespace"`
	AppVersion       string                `json:"app_version"`
	Endpoint         string                `json:"endpoint"`
	Manifest         Manifest              `json:"manifest"`
	IconPrimaryColor string                `json:"icon_primary_color,omitempty"`
	IconAccentColor  string                `json:"icon_accent_color,omitempty"`
	IconMonogram     string                `json:"icon_monogram,omitempty"`
	CustomIcons      map[string]CustomIcon `json:"-"`
	ServiceWorker    ServiceWorkerConfig   `json:"service_worker"`
	Outbox           OutboxConfig          `json:"outbox"`
	Push             PushConfig            `json:"push"`

	// Optional request hooks for principal identity, session epoch, and CSRF coordination.
	ExtractPrincipal func(r *http.Request) string `json:"-"`
	ExtractEpoch     func(r *http.Request) string `json:"-"`
	ExtractCSRFToken func(r *http.Request) string `json:"-"`
	VerifyCSRF       func(r *http.Request) bool   `json:"-"`
	Hooks            InstrumentationHooks         `json:"-"`
}

// EngineStats provides a point-in-time snapshot of PWA engine metrics and state.
type EngineStats struct {
	Namespace               string `json:"namespace"`
	AppVersion              string `json:"app_version"`
	BuildHash               string `json:"build_hash"`
	Scope                   string `json:"scope"`
	Endpoint                string `json:"endpoint"`
	KillSwitchActive        bool   `json:"kill_switch_active"`
	OutboxEnabled           bool   `json:"outbox_enabled"`
	PushEnabled             bool   `json:"push_enabled"`
	ManifestRequests        int64  `json:"manifest_requests"`
	SWRequests              int64  `json:"sw_requests"`
	ClientAssetRequests     int64  `json:"client_asset_requests"`
	OfflineFallbackRequests int64  `json:"offline_fallback_requests"`
	OutboxDeduplicatedHits  int64  `json:"outbox_deduplicated_hits"`
	OutboxConfirmedTotal    int64  `json:"outbox_confirmed_total"`
	OutboxConflictsTotal    int64  `json:"outbox_conflicts_total"`
	ActivePushSubscriptions int    `json:"active_push_subscriptions"`
	DiagnosticEventsTotal   int64  `json:"diagnostic_events_total"`
}

// Engine coordinates Web App Manifests, Service Worker lifecycles, bounded offline caching,
// outbox synchronization, and RFC 8291/8292 Web Push notifications.
type Engine struct {
	cfg                Config
	manifest           Manifest
	manifestBytes      []byte
	manifestETag       string
	buildHash          string
	swNormalBytes      []byte
	swRecoverBytes     []byte
	clientJSBytes      []byte
	clientJSETag       string
	clientCSSBytes     []byte
	clientCSSETag      string
	offlineHTML        []byte
	versionHeaderSlice []string
	icons              map[string]CustomIcon

	Outbox *OutboxCoordinator
	Push   *PushManager

	killSwitch atomic.Bool

	manifestReqs   atomic.Int64
	swReqs         atomic.Int64
	assetReqs      atomic.Int64
	offlineReqs    atomic.Int64
	diagTotal      atomic.Int64
	diagMu         sync.Mutex
	recentDiag     []DiagnosticEvent
	maxDiagnostics int
}

// NewEngine validates cfg, generates deterministic icons and browser scripts, and returns
// a ready-to-serve Engine. Constructing an Engine starts zero background goroutines and opens
// zero network connections.
func NewEngine(cfg Config) (*Engine, error) {
	if strings.TrimSpace(cfg.Namespace) == "" {
		cfg.Namespace = "rawgo-app"
	}
	if !validNamespaceRe.MatchString(cfg.Namespace) {
		return nil, fmt.Errorf("pwa: invalid namespace %q (must be 1..48 alphanumeric, '-', or '_' chars)", cfg.Namespace)
	}
	if strings.TrimSpace(cfg.AppVersion) == "" {
		cfg.AppVersion = "v0.1.0"
	}
	if strings.TrimSpace(cfg.Endpoint) == "" {
		cfg.Endpoint = "/_pwa"
	}
	cfg.Endpoint = strings.TrimRight(cfg.Endpoint, "/")
	if !strings.HasPrefix(cfg.Endpoint, "/") {
		return nil, fmt.Errorf("pwa: endpoint %q must start with '/'", cfg.Endpoint)
	}

	manifest, err := NormalizeAndDefaultManifest(cfg.Manifest, cfg.Manifest.Scope, cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	cfg.Endpoint = normalizeEndpointPrefix(manifest.Scope, cfg.Endpoint)

	manifestBytes, manifestETag, err := MarshalManifest(manifest)
	if err != nil {
		return nil, fmt.Errorf("pwa: failed to marshal manifest: %w", err)
	}

	// Build deterministic self-contained icons
	primaryHex := cfg.IconPrimaryColor
	if primaryHex == "" {
		primaryHex = manifest.BackgroundColor
	}
	accentHex := cfg.IconAccentColor
	if accentHex == "" {
		accentHex = manifest.ThemeColor
	}
	monogram := cfg.IconMonogram
	if monogram == "" {
		monogram = manifest.ShortName
	}

	icon192, err := GenerateDefaultIconPNG(192, primaryHex, accentHex, false)
	if err != nil {
		return nil, fmt.Errorf("pwa: failed to generate 192x192 PNG icon: %w", err)
	}
	icon512, err := GenerateDefaultIconPNG(512, primaryHex, accentHex, false)
	if err != nil {
		return nil, fmt.Errorf("pwa: failed to generate 512x512 PNG icon: %w", err)
	}
	iconMask512, err := GenerateDefaultIconPNG(512, primaryHex, accentHex, true)
	if err != nil {
		return nil, fmt.Errorf("pwa: failed to generate maskable 512x512 PNG icon: %w", err)
	}
	iconSVG := GenerateDefaultIconSVG(monogram, accentHex, primaryHex)

	icons := map[string]CustomIcon{
		"icon-192.png":          {ContentType: "image/png", Data: icon192},
		"icon-512.png":          {ContentType: "image/png", Data: icon512},
		"icon-maskable-512.png": {ContentType: "image/png", Data: iconMask512},
		"icon.svg":              {ContentType: "image/svg+xml; charset=utf-8", Data: iconSVG},
	}
	for k, v := range cfg.CustomIcons {
		cleanName := path.Base(strings.TrimSpace(k))
		if cleanName != "" && cleanName != "." && cleanName != "/" && len(v.Data) > 0 {
			ct := v.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			icons[cleanName] = CustomIcon{ContentType: ct, Data: v.Data}
		}
	}

	// Normalize Service Worker & Cache configuration
	if cfg.ServiceWorker.ActivationPolicy == "" {
		cfg.ServiceWorker.ActivationPolicy = ActivationPrompt
	}
	if cfg.ServiceWorker.ActivationPolicy != ActivationPrompt && cfg.ServiceWorker.ActivationPolicy != ActivationImmediate {
		return nil, fmt.Errorf("pwa: invalid service worker activation_policy %q", cfg.ServiceWorker.ActivationPolicy)
	}
	if cfg.ServiceWorker.InstallCooldownMS <= 0 {
		cfg.ServiceWorker.InstallCooldownMS = 7 * 24 * 60 * 60 * 1000
	}

	budget := NormalizeCacheBudget(cfg.ServiceWorker.Budget)
	cfg.ServiceWorker.Budget = budget

	exclusions := DefaultSensitiveExclusions()
	for _, ex := range cfg.ServiceWorker.SensitiveExclusions {
		trimmed := strings.TrimSpace(ex)
		if trimmed != "" {
			exclusions = append(exclusions, trimmed)
		}
	}
	cfg.ServiceWorker.SensitiveExclusions = exclusions

	rules := cfg.ServiceWorker.Rules
	if len(rules) == 0 {
		rules = DefaultCacheRules(manifest.Scope, cfg.Endpoint)
	}
	normalizedRules, err := ValidateAndNormalizeCacheRules(rules, manifest.Scope)
	if err != nil {
		return nil, err
	}
	cfg.ServiceWorker.Rules = normalizedRules

	precache, err := ValidatePrecacheEntries(cfg.ServiceWorker.Precache, exclusions...)
	if err != nil {
		return nil, err
	}
	cfg.ServiceWorker.Precache = precache

	outboxCfg, err := ValidateAndNormalizeOutboxConfig(cfg.Outbox)
	if err != nil {
		return nil, err
	}
	cfg.Outbox = outboxCfg

	// Compute coordinated build hash across version, manifest, precache, and cache rules
	hasher := sha256.New()
	_, _ = hasher.Write([]byte(cfg.Namespace + "|" + cfg.AppVersion + "|"))
	_, _ = hasher.Write(manifestBytes)
	if rulesBytes, err := json.Marshal(normalizedRules); err == nil {
		_, _ = hasher.Write(rulesBytes)
	}
	if precacheBytes, err := json.Marshal(precache); err == nil {
		_, _ = hasher.Write(precacheBytes)
	}
	buildHash := hex.EncodeToString(hasher.Sum(nil))[:12]

	eng := &Engine{
		cfg:            cfg,
		manifest:       manifest,
		manifestBytes:  manifestBytes,
		manifestETag:   manifestETag,
		buildHash:      buildHash,
		icons:          icons,
		maxDiagnostics: 128,
	}
	eng.killSwitch.Store(cfg.ServiceWorker.KillSwitch)

	outboxCoord, err := NewOutboxCoordinator(outboxCfg, cfg.ExtractPrincipal, eng.recordDiagnostic)
	if err != nil {
		return nil, err
	}
	eng.Outbox = outboxCoord

	if cfg.Push.Enabled {
		pm, err := NewPushManager(cfg.Push, cfg.ExtractPrincipal, eng.recordDiagnostic)
		if err != nil {
			return nil, err
		}
		eng.Push = pm
	}

	swRuntimeCfg := ServiceWorkerRuntimeConfig{
		Namespace:           cfg.Namespace,
		AppVersion:          cfg.AppVersion,
		BuildHash:           buildHash,
		Scope:               manifest.Scope,
		Endpoint:            cfg.Endpoint,
		OfflineFallbackURL:  cfg.Endpoint + "/offline.html",
		DefaultIconURL:      cfg.Endpoint + "/icons/icon-192.png",
		ActivationPolicy:    cfg.ServiceWorker.ActivationPolicy,
		ClaimClients:        cfg.ServiceWorker.ClaimClients,
		SensitiveExclusions: exclusions,
		Precache:            precache,
		Rules:               normalizedRules,
		Budget:              budget,
		OutboxEnabled:       outboxCfg.Enabled,
		PushEnabled:         cfg.Push.Enabled,
	}
	swNormal, err := RenderServiceWorkerJS(swRuntimeCfg)
	if err != nil {
		return nil, err
	}
	swRecover, err := RenderRecoveryWorkerJS(cfg.Namespace, cfg.AppVersion)
	if err != nil {
		return nil, err
	}
	eng.swNormalBytes = swNormal
	eng.swRecoverBytes = swRecover

	vapidPub := ""
	if eng.Push != nil {
		vapidPub = eng.Push.PublicKey()
	}
	clientCfg := ClientRuntimeConfig{
		Namespace:                   cfg.Namespace,
		AppName:                     manifest.Name,
		AppVersion:                  cfg.AppVersion,
		BuildHash:                   buildHash,
		Scope:                       manifest.Scope,
		Endpoint:                    cfg.Endpoint,
		SWURL:                       cfg.Endpoint + "/sw.js",
		ManifestURL:                 cfg.Endpoint + "/manifest.webmanifest",
		ActivationPolicy:            cfg.ServiceWorker.ActivationPolicy,
		AllowReplaceUnrelatedWorker: cfg.ServiceWorker.AllowReplaceUnrelatedWorker,
		InstallCooldownMS:           cfg.ServiceWorker.InstallCooldownMS,
		OutboxEnabled:               outboxCfg.Enabled,
		Outbox:                      outboxCfg,
		PushEnabled:                 cfg.Push.Enabled,
		VAPIDPublicKey:              vapidPub,
	}
	clientJS, err := RenderClientJS(clientCfg)
	if err != nil {
		return nil, err
	}
	clientCSS := RenderClientCSS()
	eng.clientJSBytes = clientJS
	eng.clientJSETag = computeETag(clientJS)
	eng.clientCSSBytes = clientCSS
	eng.clientCSSETag = computeETag(clientCSS)
	eng.offlineHTML = RenderOfflineHTML(manifest.Name, manifest.Scope, cfg.Endpoint, cfg.AppVersion, manifest.ThemeColor)
	eng.versionHeaderSlice = []string{sanitizePWAHeaderVal(cfg.AppVersion)}[:1:1]

	return eng, nil
}

func (e *Engine) recordDiagnostic(ev DiagnosticEvent) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if ev.Version == "" {
		ev.Version = e.cfg.AppVersion
	}
	safeEv := ev.Redacted()
	e.diagTotal.Add(1)
	e.diagMu.Lock()
	if len(e.recentDiag) >= e.maxDiagnostics {
		copy(e.recentDiag, e.recentDiag[1:])
		e.recentDiag[len(e.recentDiag)-1] = safeEv
	} else {
		e.recentDiag = append(e.recentDiag, safeEv)
	}
	e.diagMu.Unlock()

	if e.cfg.Hooks.OnDiagnostic != nil {
		e.cfg.Hooks.OnDiagnostic(safeEv)
	}
}

// SetKillSwitch dynamically toggles recovery worker mode at runtime. When active, requests to
// `<Endpoint>/sw.js` serve the self-cleaning recovery worker that purges owned caches and unregisters itself.
func (e *Engine) SetKillSwitch(active bool) {
	e.killSwitch.Store(active)
	e.recordDiagnostic(DiagnosticEvent{
		Category: "sw",
		Type:     "kill_switch_toggled",
		Message:  fmt.Sprintf("kill_switch=%v", active),
	})
}

// IsKillSwitchActive reports whether the Service Worker recovery kill-switch is currently active.
func (e *Engine) IsKillSwitchActive() bool {
	return e.killSwitch.Load()
}

// Manifest returns the normalized and validated Web App Manifest.
func (e *Engine) Manifest() Manifest {
	return e.manifest
}

// BuildHash returns the coordinated build hash for the current Engine configuration.
func (e *Engine) BuildHash() string {
	return e.buildHash
}

// HeadHTML returns the HTML `<head>` tags needed to link the Web App Manifest, theme color,
// icons, client stylesheet, and deferred client runtime script.
func (e *Engine) HeadHTML(nonce string) string {
	ep := html.EscapeString(e.cfg.Endpoint)
	theme := html.EscapeString(e.manifest.ThemeColor)
	ver := html.EscapeString(e.buildHash)
	nonceAttr := ""
	if strings.TrimSpace(nonce) != "" {
		nonceAttr = fmt.Sprintf(` nonce="%s"`, html.EscapeString(nonce))
	}
	return fmt.Sprintf(
		`<link rel="manifest" href="%s/manifest.webmanifest">`+"\n"+
			`<meta name="theme-color" content="%s">`+"\n"+
			`<link rel="icon" type="image/svg+xml" href="%s/icons/icon.svg">`+"\n"+
			`<link rel="apple-touch-icon" href="%s/icons/icon-192.png">`+"\n"+
			`<link rel="stylesheet" href="%s/client.css?v=%s"%s>`+"\n"+
			`<script defer src="%s/client.js?v=%s"%s></script>`,
		ep, theme, ep, ep, ep, ver, nonceAttr, ep, ver, nonceAttr,
	)
}

// StatusWidgetHTML returns an accessible status bar and install button snippet that binds
// automatically to the client runtime (`data-pwa-status-badge`, `data-pwa-install-btn`).
func (e *Engine) StatusWidgetHTML() string {
	return `<div class="rawgo-pwa-status-bar" role="region" aria-label="Application connectivity and installation status">` +
		`<span data-pwa-status-badge data-pwa-state="online">Online</span>` +
		`<button type="button" class="rawgo-pwa-btn rawgo-pwa-btn-primary" data-pwa-install-btn>Install App</button>` +
		`</div>`
}

func sanitizePWAHeaderVal(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' || s[i] == '\n' || s[i] == 0 {
			var b strings.Builder
			b.Grow(len(s))
			for j := 0; j < len(s); j++ {
				if s[j] != '\r' && s[j] != '\n' && s[j] != 0 {
					b.WriteByte(s[j])
				}
			}
			return b.String()
		}
	}
	return s
}

// Wrap wraps an application `http.Handler` with PWA version/epoch response headers and,
// when Outbox is enabled, the server-side `OutboxCoordinator` idempotency and conflict middleware.
func (e *Engine) Wrap(next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	wrapped := next
	if e.Outbox != nil && e.cfg.Outbox.Enabled {
		wrapped = e.Outbox.Middleware(next)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, e.cfg.Endpoint+"/") || r.URL.Path == e.cfg.Endpoint {
			e.ServeHTTP(w, r)
			return
		}
		var slots [2]string
		slots[0] = e.versionHeaderSlice[0]
		slots[1] = sanitizePWAHeaderVal(e.extractEpoch(r))
		wHdr := w.Header()
		wHdr["X-Rawgo-Pwa-Version"] = slots[0:1:1]
		wHdr["X-Rawgo-Pwa-Epoch"] = slots[1:2:2]
		wrapped.ServeHTTP(w, r)
	})
}

// ServeHTTP serves all endpoints under `<Config.Endpoint>/...`.
func (e *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, e.cfg.Endpoint)
	if rel == "" {
		rel = "/"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set(HeaderPWAVersion, e.cfg.AppVersion)

	switch {
	case rel == "/manifest.webmanifest" || rel == "/manifest.json":
		e.serveManifest(w, r)
	case rel == "/sw.js":
		e.serveServiceWorker(w, r)
	case rel == "/client.js":
		e.serveStaticAsset(w, r, "application/javascript; charset=utf-8", e.clientJSBytes, e.clientJSETag)
	case rel == "/client.css":
		e.serveStaticAsset(w, r, "text/css; charset=utf-8", e.clientCSSBytes, e.clientCSSETag)
	case rel == "/offline.html":
		e.serveOfflineFallback(w, r)
	case strings.HasPrefix(rel, "/icons/"):
		e.serveIcon(w, r, strings.TrimPrefix(rel, "/icons/"))
	case rel == "/session-context":
		e.serveSessionContext(w, r)
	case rel == "/outbox/status":
		if e.Outbox == nil {
			writeJSONError(w, http.StatusNotFound, "outbox_disabled", "Offline outbox is not enabled")
			return
		}
		e.Outbox.ServeStatusCheck(w, r)
	case rel == "/push/vapid-public-key":
		e.serveVAPIDPublicKey(w, r)
	case rel == "/push/subscribe":
		e.servePushSubscribe(w, r)
	case rel == "/push/unsubscribe":
		e.servePushUnsubscribe(w, r)
	case rel == "/diagnostics":
		e.serveDiagnosticsIngest(w, r)
	case rel == "/recover":
		e.serveRecoverEndpoint(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (e *Engine) serveManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	e.manifestReqs.Add(1)
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300, must-revalidate")
	w.Header().Set("ETag", e.manifestETag)
	if r.Header.Get("If-None-Match") == e.manifestETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(e.manifestBytes)
}

func (e *Engine) serveServiceWorker(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	e.swReqs.Add(1)
	// Critical: Service Worker script must NEVER be cached immutably by HTTP caches so browser
	// update checks and recovery kill-switches always receive the latest worker script.
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate, max-age=0")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.Header().Set("Service-Worker-Allowed", e.manifest.Scope)

	payload := e.swNormalBytes
	if e.killSwitch.Load() || !e.cfg.ServiceWorker.Enabled {
		payload = e.swRecoverBytes
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(payload)
}

func (e *Engine) serveStaticAsset(w http.ResponseWriter, r *http.Request, contentType string, data []byte, etag string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	e.assetReqs.Add(1)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=3600, must-revalidate")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(data)
}

func (e *Engine) serveOfflineFallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	e.offlineReqs.Add(1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300, must-revalidate")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(e.offlineHTML)
}

func (e *Engine) serveIcon(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	clean := path.Base(strings.TrimSpace(name))
	icon, ok := e.icons[clean]
	if !ok {
		http.NotFound(w, r)
		return
	}
	e.assetReqs.Add(1)
	etag := computeETag(icon.Data)
	w.Header().Set("Content-Type", icon.ContentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(icon.Data)
}

func (e *Engine) serveSessionContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isSameOriginFetch(r) {
		writeJSONError(w, http.StatusForbidden, "cross_site_forbidden", "Cross-site requests are not permitted")
		return
	}
	principal := e.extractPrincipal(r)
	epoch := e.extractEpoch(r)
	csrf := ""
	if e.cfg.ExtractCSRFToken != nil {
		csrf = e.cfg.ExtractCSRFToken(r)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, private")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"authenticated": principal != "" && principal != "anon",
		"epoch":         epoch,
		"csrf_token":    csrf,
		"version":       e.cfg.AppVersion,
		"build_hash":    e.buildHash,
	})
}

func (e *Engine) serveVAPIDPublicKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if e.Push == nil || !e.cfg.Push.Enabled {
		writeJSONError(w, http.StatusNotFound, "push_disabled", "Web Push is not enabled")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"publicKey": e.Push.PublicKey(),
	})
}

func (e *Engine) servePushSubscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if e.Push == nil || !e.cfg.Push.Enabled {
		writeJSONError(w, http.StatusNotFound, "push_disabled", "Web Push is not enabled")
		return
	}
	if !isSameOriginFetch(r) {
		writeJSONError(w, http.StatusForbidden, "cross_site_forbidden", "Cross-site requests are not permitted")
		return
	}
	if e.cfg.VerifyCSRF != nil && !e.cfg.VerifyCSRF(r) {
		writeJSONError(w, http.StatusForbidden, "csrf_invalid", "Invalid or missing CSRF token")
		return
	}

	principal := e.extractPrincipal(r)
	if principal == "" || principal == "anon" {
		writeJSONError(w, http.StatusUnauthorized, "auth_required", "Authenticated session required to register push subscription")
		return
	}

	var sub PushSubscription
	dec := json.NewDecoder(io.LimitReader(r.Body, 16384))
	if err := dec.Decode(&sub); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_subscription_json", "Invalid PushSubscription JSON payload")
		return
	}

	sub.UserAgent = r.UserAgent()
	registered, err := e.Push.RegisterSubscription(principal, sub)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "subscription_rejected", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":       "subscribed",
		"subscription": registered.Redacted(),
	})
}

func (e *Engine) servePushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if e.Push == nil || !e.cfg.Push.Enabled {
		writeJSONError(w, http.StatusNotFound, "push_disabled", "Web Push is not enabled")
		return
	}
	if !isSameOriginFetch(r) {
		writeJSONError(w, http.StatusForbidden, "cross_site_forbidden", "Cross-site requests are not permitted")
		return
	}
	if e.cfg.VerifyCSRF != nil && !e.cfg.VerifyCSRF(r) {
		writeJSONError(w, http.StatusForbidden, "csrf_invalid", "Invalid or missing CSRF token")
		return
	}

	principal := e.extractPrincipal(r)
	var body struct {
		Endpoint string `json:"endpoint"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body)
	if err := e.Push.Unsubscribe(principal, body.Endpoint); err != nil {
		if errors.Is(err, ErrPushForbidden) {
			writeJSONError(w, http.StatusForbidden, "unsubscribe_forbidden", err.Error())
			return
		}
		writeJSONError(w, http.StatusBadRequest, "unsubscribe_failed", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  "unsubscribed",
		"removed": true,
	})
}

func (e *Engine) serveDiagnosticsIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isSameOriginFetch(r) {
		writeJSONError(w, http.StatusForbidden, "cross_site_forbidden", "Cross-site requests are not permitted")
		return
	}
	var payload struct {
		Category string            `json:"category"`
		Type     string            `json:"type"`
		Message  string            `json:"message"`
		Version  string            `json:"version"`
		Metadata map[string]string `json:"metadata"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_diagnostic", "Malformed diagnostic payload")
		return
	}
	e.recordDiagnostic(DiagnosticEvent{
		Timestamp: time.Now().UTC(),
		Category:  truncateString(payload.Category, 32),
		Type:      truncateString(payload.Type, 64),
		Message:   truncateString(payload.Message, 240),
		Version:   truncateString(payload.Version, 32),
		Metadata:  payload.Metadata,
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"status":"accepted"}`))
}

func (e *Engine) serveRecoverEndpoint(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isSameOriginFetch(r) {
		writeJSONError(w, http.StatusForbidden, "cross_site_forbidden", "Cross-site requests are not permitted")
		return
	}
	if r.URL.Query().Get("clear_site_data") == "1" {
		w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	}
	e.recordDiagnostic(DiagnosticEvent{
		Category: "sw",
		Type:     "client_recovery_requested",
		Message:  "Client triggered recovery endpoint",
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":             "recovery_ready",
		"kill_switch_active": e.killSwitch.Load(),
		"sw_url":             e.cfg.Endpoint + "/sw.js",
	})
}

func (e *Engine) extractPrincipal(r *http.Request) string {
	if e.cfg.ExtractPrincipal != nil {
		if p := strings.TrimSpace(e.cfg.ExtractPrincipal(r)); p != "" {
			return p
		}
	}
	return "anon"
}

func (e *Engine) extractEpoch(r *http.Request) string {
	if e.cfg.ExtractEpoch != nil {
		if ep := strings.TrimSpace(e.cfg.ExtractEpoch(r)); ep != "" {
			return ep
		}
	}
	p := e.extractPrincipal(r)
	if p == "" || p == "anon" {
		return "guest"
	}
	sum := sha256.Sum256([]byte(e.cfg.Namespace + ":" + p))
	return "ep_" + hex.EncodeToString(sum[:8])
}

// Stats returns a snapshot of operational metrics for the Engine.
func (e *Engine) Stats() EngineStats {
	var dedupHits, confirmed, conflicts int64
	if e.Outbox != nil {
		dedupHits, confirmed, conflicts = e.Outbox.Stats()
	}
	activeSubs := 0
	if e.Push != nil {
		activeSubs = e.Push.TotalSubscriptions()
	}
	return EngineStats{
		Namespace:               e.cfg.Namespace,
		AppVersion:              e.cfg.AppVersion,
		BuildHash:               e.buildHash,
		Scope:                   e.manifest.Scope,
		Endpoint:                e.cfg.Endpoint,
		KillSwitchActive:        e.killSwitch.Load(),
		OutboxEnabled:           e.cfg.Outbox.Enabled,
		PushEnabled:             e.cfg.Push.Enabled,
		ManifestRequests:        e.manifestReqs.Load(),
		SWRequests:              e.swReqs.Load(),
		ClientAssetRequests:     e.assetReqs.Load(),
		OfflineFallbackRequests: e.offlineReqs.Load(),
		OutboxDeduplicatedHits:  dedupHits,
		OutboxConfirmedTotal:    confirmed,
		OutboxConflictsTotal:    conflicts,
		ActivePushSubscriptions: activeSubs,
		DiagnosticEventsTotal:   e.diagTotal.Load(),
	}
}

// RecentDiagnostics returns a copy of the bounded ring buffer of recent diagnostic events.
func (e *Engine) RecentDiagnostics() []DiagnosticEvent {
	e.diagMu.Lock()
	defer e.diagMu.Unlock()
	out := make([]DiagnosticEvent, len(e.recentDiag))
	copy(out, e.recentDiag)
	return out
}

// Shutdown cleanly closes any idle outbound Web Push connections and flushes state.
func (e *Engine) Shutdown(ctx context.Context) error {
	if e.Push != nil {
		e.Push.CloseIdleConnections()
	}
	return nil
}

// FS returns an in-memory standard library `io/fs.FS` containing all generated browser assets
// (`manifest.webmanifest`, `sw.js`, `recovery-sw.js`, `client.js`, `client.css`, `offline.html`,
// and `icons/*`) so applications can embed, export, or inspect them without running an HTTP server.
func (e *Engine) FS() (fs.FS, error) {
	files := map[string][]byte{
		"manifest.webmanifest": e.manifestBytes,
		"sw.js":                e.swNormalBytes,
		"recovery-sw.js":       e.swRecoverBytes,
		"client.js":            e.clientJSBytes,
		"client.css":           e.clientCSSBytes,
		"offline.html":         e.offlineHTML,
	}
	for name, icon := range e.icons {
		files["icons/"+name] = icon.Data
	}
	return &memoryFS{files: files, modTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}, nil
}

func computeETag(b []byte) string {
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:12]) + `"`
}

func isSameOriginFetch(r *http.Request) bool {
	sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if sfs != "" && sfs != "same-origin" && sfs != "none" {
		return false
	}
	return true
}

func truncateString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":   code,
		"message": message,
		"status":  status,
	})
}

// memoryFS implements io/fs.FS and io/fs.ReadFileFS without importing testing/fstest in production builds.
type memoryFS struct {
	files   map[string][]byte
	modTime time.Time
}

func (m *memoryFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		return &memoryDir{name: ".", entries: m.dirEntries(""), modTime: m.modTime}, nil
	}
	if data, ok := m.files[name]; ok {
		return &memoryFile{
			name:    path.Base(name),
			reader:  bytes.NewReader(data),
			size:    int64(len(data)),
			modTime: m.modTime,
		}, nil
	}
	prefix := name + "/"
	entries := m.dirEntries(prefix)
	if len(entries) > 0 {
		return &memoryDir{name: path.Base(name), entries: entries, modTime: m.modTime}, nil
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

func (m *memoryFS) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrInvalid}
	}
	data, ok := m.files[name]
	if !ok {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	return cp, nil
}

func (m *memoryFS) dirEntries(prefix string) []fs.DirEntry {
	seen := make(map[string]fs.DirEntry)
	for k, v := range m.files {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		if rest == "" {
			continue
		}
		parts := strings.SplitN(rest, "/", 2)
		entryName := parts[0]
		if len(parts) == 1 {
			seen[entryName] = &memoryFileInfo{
				name:    entryName,
				size:    int64(len(v)),
				modTime: m.modTime,
				isDir:   false,
			}
		} else {
			seen[entryName] = &memoryFileInfo{
				name:    entryName,
				size:    0,
				modTime: m.modTime,
				isDir:   true,
			}
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]fs.DirEntry, 0, len(names))
	for _, name := range names {
		out = append(out, seen[name])
	}
	return out
}

type memoryFile struct {
	name    string
	reader  *bytes.Reader
	size    int64
	modTime time.Time
}

func (f *memoryFile) Stat() (fs.FileInfo, error) {
	return &memoryFileInfo{name: f.name, size: f.size, modTime: f.modTime, isDir: false}, nil
}
func (f *memoryFile) Read(b []byte) (int, error) { return f.reader.Read(b) }
func (f *memoryFile) Close() error               { return nil }

type memoryDir struct {
	name    string
	entries []fs.DirEntry
	offset  int
	modTime time.Time
}

func (d *memoryDir) Stat() (fs.FileInfo, error) {
	return &memoryFileInfo{name: d.name, size: 0, modTime: d.modTime, isDir: true}, nil
}
func (d *memoryDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.name, Err: errors.New("is a directory")}
}
func (d *memoryDir) Close() error { return nil }
func (d *memoryDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if n <= 0 {
		rem := d.entries[d.offset:]
		d.offset = len(d.entries)
		return rem, nil
	}
	if d.offset >= len(d.entries) {
		return nil, io.EOF
	}
	end := d.offset + n
	if end > len(d.entries) {
		end = len(d.entries)
	}
	res := d.entries[d.offset:end]
	d.offset = end
	return res, nil
}

type memoryFileInfo struct {
	name    string
	size    int64
	modTime time.Time
	isDir   bool
}

func (fi *memoryFileInfo) Name() string { return fi.name }
func (fi *memoryFileInfo) Size() int64  { return fi.size }
func (fi *memoryFileInfo) Mode() fs.FileMode {
	if fi.isDir {
		return fs.ModeDir | 0555
	}
	return 0444
}
func (fi *memoryFileInfo) ModTime() time.Time         { return fi.modTime }
func (fi *memoryFileInfo) IsDir() bool                { return fi.isDir }
func (fi *memoryFileInfo) Sys() any                   { return nil }
func (fi *memoryFileInfo) Type() fs.FileMode          { return fi.Mode().Type() }
func (fi *memoryFileInfo) Info() (fs.FileInfo, error) { return fi, nil }
