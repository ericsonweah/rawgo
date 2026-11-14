package live

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ProtocolVersion is the wire protocol version spoken by RawGo Live (wire-compatible with LiveProtocol v2).
const ProtocolVersion = 2

// BackpressurePolicy controls how the Engine handles slow clients whose outbound send queue fills up.
type BackpressurePolicy uint8

const (
	// BackpressureDropNewest drops outbound frames when a client's send buffer is full so broadcasters never block.
	BackpressureDropNewest BackpressurePolicy = iota
	// BackpressureDisconnect immediately disconnects a stalled consumer when its send buffer overflows.
	BackpressureDisconnect
)

// PubSubAdapter is an optional extension point for horizontal multi-node broadcast fan-out.
// Standalone single-node deployments leave this nil and require zero external infrastructure.
type PubSubAdapter interface {
	Publish(ctx context.Context, channel string, payload []byte) error
	Subscribe(ctx context.Context, handler func(channel string, payload []byte)) (unsubscribe func() error, err error)
}

// StateStore is an optional extension point for server-side component state persistence across nodes.
type StateStore interface {
	Save(ctx context.Context, componentID string, payload SnapshotPayload, ttl time.Duration) error
	Load(ctx context.Context, componentID string) (SnapshotPayload, bool, error)
	Delete(ctx context.Context, componentID string) error
}

// InstrumentationHooks provides structured lifecycle, performance, and security telemetry callbacks.
// All fields passed to hooks use safe operational identifiers (connection IDs, component IDs,
// principal IDs, durations, and queue depths) and never include raw tokens or secret payloads.
type InstrumentationHooks struct {
	OnConnect        func(connID string, transport string, p Principal)
	OnDisconnect     func(connID string, transport string, p Principal, dur time.Duration)
	OnMount          func(compName, compID string, p Principal, dur time.Duration)
	OnAction         func(compName, compID, action string, p Principal, dur time.Duration, err error)
	OnBroadcast      func(scope, target string, recipients int)
	OnBackpressure   func(connID string, policy BackpressurePolicy)
	OnQueuePressure  func(ctx context.Context, p Principal, queued, capacity int)
	OnReconnect      func(ctx context.Context, p Principal, componentCount int)
	OnResync         func(ctx context.Context, compID, compName string, clientRev, serverRev uint64, reason string)
	OnSecurityReject func(reason string, err error, r *http.Request)
	OnError          func(where string, err error)
}

// EngineStats reports live operational counters in O(1) via atomic reads.
type EngineStats struct {
	ActiveConnections    int64  `json:"activeConnections"`
	ActiveComponents     int64  `json:"activeComponents"`
	TotalMounts          uint64 `json:"totalMounts"`
	ActionsProcessed     uint64 `json:"actionsProcessed"`
	ActionErrorsTotal    uint64 `json:"actionErrorsTotal"`
	ActionLatencyTotalNs uint64 `json:"actionLatencyTotalNs"`
	ActionLatencyMaxNs   uint64 `json:"actionLatencyMaxNs"`
	ActionLatencyAvgNs   uint64 `json:"actionLatencyAvgNs"`
	PatchesSent          uint64 `json:"patchesSent"`
	BroadcastsSent       uint64 `json:"broadcastsSent"`
	ReconnectsTotal      uint64 `json:"reconnectsTotal"`
	ResyncsTotal         uint64 `json:"resyncsTotal"`
	ConflictsTotal       uint64 `json:"conflictsTotal"`
	SessionExpiredTotal  uint64 `json:"sessionExpiredTotal"`
	QueuePressureEvents  uint64 `json:"queuePressureEvents"`
	DroppedFrames        uint64 `json:"droppedFrames"`
	SecurityRejections   uint64 `json:"securityRejections"`
	RateLimitedCount     uint64 `json:"rateLimitedCount"`
	DuplicateActions     uint64 `json:"duplicateActions"`
}

// Config configures a standalone or MVC-integrated RawGo Live Engine.
type Config struct {
	// Secret signs component snapshots, session cookies, and CSRF tokens (>= 16 bytes).
	Secret []byte
	// PreviousSecrets allows zero-downtime secret rotation during verification.
	PreviousSecrets [][]byte
	// Endpoint is the URL prefix where Engine.Handler() is mounted (default "/_live").
	Endpoint string
	// EncryptSnapshots enables AES-256-GCM authenticated encryption of component state snapshots.
	EncryptSnapshots bool
	// RequireSecureWS requires secure WebSocket connections (wss:// via TLS or X-Forwarded-Proto: https)
	// for production deployments, rejecting unencrypted ws:// upgrade handshakes.
	RequireSecureWS bool
	// SnapshotMaxAge bounds how long a sealed snapshot remains valid (default 24h).
	SnapshotMaxAge time.Duration
	// BindSession binds snapshots to Principal.SessionID to block cross-session replay (default true).
	BindSession *bool
	// BindUser binds snapshots to Principal.UserID and TenantID when non-empty (default true).
	BindUser *bool
	// RequireCSRF enforces CSRF token verification on HTTP POST actions, uploads, and form fallbacks (default true).
	RequireCSRF *bool
	// AllowedOrigins restricts cross-origin requests; empty enforces strict Same-Origin.
	AllowedOrigins []string
	// MaxMessageBytes bounds incoming WebSocket frames and JSON action bodies (default 256 KiB).
	MaxMessageBytes int64
	// MaxConnections caps simultaneous persistent WebSocket + SSE connections (default 10,000).
	MaxConnections int
	// SendQueueSize sets the per-connection bounded outbound buffer capacity (default 64).
	SendQueueSize int
	// Backpressure selects slow-consumer behavior when SendQueueSize is full.
	Backpressure BackpressurePolicy
	// ReadTimeout bounds idle reads on WebSocket connections (default 90s).
	ReadTimeout time.Duration
	// WriteTimeout bounds per-frame writes so stalled TCP peers cannot hang writers (default 10s).
	WriteTimeout time.Duration
	// HeartbeatInterval sends periodic keepalives over WebSocket and SSE (default 30s).
	HeartbeatInterval time.Duration
	// SessionIdleTTL expires idle server-side component states (default 30m).
	SessionIdleTTL time.Duration
	// IdempotencyWindow bounds how long committed action IDs are retained for replay-safe deduplication (default 15m).
	IdempotencyWindow time.Duration
	// IdempotencyCapacity bounds the number of committed action outcomes retained in memory per scope (default 256).
	IdempotencyCapacity int
	// RateLimitPerSec sets sustained actions/sec allowed per session (default 40).
	RateLimitPerSec float64
	// RateLimitBurst sets burst actions allowed per session (default 80).
	RateLimitBurst int
	// MaxComponentsPerConnection bounds components mounted on a single socket (default 64).
	MaxComponentsPerConnection int
	// MaxAsyncTasksPerComponent bounds concurrent StartTask goroutines per component (default 4).
	MaxAsyncTasksPerComponent int
	// CompatRawAttrs emits raw:live / raw:snapshot aliases alongside data-live-* for @rawgo/reactive compatibility (default true).
	CompatRawAttrs *bool
	// Uploads configures bounded live file upload limits.
	Uploads UploadConfig
	// PrincipalExtractor extracts the caller's session/user/tenant Principal from an HTTP request.
	PrincipalExtractor func(r *http.Request) Principal
	// SessionValidator validates whether an active socket's session/principal remains valid and unrevoked.
	// If it returns a non-nil error, the open socket is notified with session_expired and closed.
	SessionValidator func(ctx context.Context, p Principal) error
	// CSRFTokenProvider allows plugging in an external CSRF token issuer (such as MVC's security.CSRFTokenFromContext).
	CSRFTokenProvider func(w http.ResponseWriter, r *http.Request) string
	// CSRFVerifier allows plugging in an external CSRF verifier (such as MVC's security.CSRFProtector).
	CSRFVerifier func(r *http.Request, token string) bool
	// RoomAuthorizer authorizes room join requests and presence subscriptions.
	// If nil, rooms prefixed with "public:" are allowed and all other rooms require explicit authorization.
	RoomAuthorizer func(ctx context.Context, p Principal, room string) error
	// ViewRenderer renders named shared templates (such as rawgo-view Blade templates) for ComponentBase.RenderView.
	ViewRenderer func(ctx context.Context, name string, data any) (HTML, error)
	// FallbackPageRenderer wraps non-JavaScript HTML <form> POST responses in the host application's layout.
	FallbackPageRenderer func(w http.ResponseWriter, r *http.Request, componentHTML HTML, status int) error
	// PubSub provides optional horizontal multi-node broadcast synchronization.
	PubSub PubSubAdapter
	// StateStore provides optional external component state storage.
	StateStore StateStore
	// ActionStore provides optional durable persistence of committed ActionOutcome records across server restarts.
	ActionStore ActionRecordStore
	// AfterActionCommit is an optional hook invoked after an action's state mutation and deduplication
	// record have been committed, immediately before sending the patch/ack frames to the client socket.
	// Returning false drops the connection before the client receives its acknowledgment (used to
	// deterministically verify post-commit pre-ack disconnect & idempotent retry).
	AfterActionCommit func(ctx context.Context, env Envelope, outcome ActionOutcome) bool
	// Hooks receives structured lifecycle, security, and diagnostic events.
	Hooks InstrumentationHooks
	// Now overrides the clock for deterministic expiration testing.
	Now func() time.Time
}

// Envelope is the canonical Protocol v2 wire message exchanged over WebSocket, SSE, and HTTP JSON fallback.
type Envelope struct {
	Version      int               `json:"v"`
	Type         string            `json:"type"`
	ID           string            `json:"id,omitempty"`
	Component    string            `json:"component,omitempty"`
	Action       string            `json:"action,omitempty"`
	ActionID     string            `json:"actionId,omitempty"`
	RenderID     uint64            `json:"renderId,omitempty"`
	Revision     uint64            `json:"revision,omitempty"`
	Sequence     uint64            `json:"sequence,omitempty"`
	Snapshot     string            `json:"snapshot,omitempty"`
	HTML         string            `json:"html,omitempty"`
	Targets      []string          `json:"targets,omitempty"`
	Params       map[string]any    `json:"params,omitempty"`
	Errors       map[string]string `json:"errors,omitempty"`
	FocusInvalid bool              `json:"focusInvalid,omitempty"`
	Effects      *SideEffects      `json:"effects,omitempty"`
	Stream       *StreamEffect     `json:"stream,omitempty"`
	Room         string            `json:"room,omitempty"`
	Event        string            `json:"event,omitempty"`
	Payload      any               `json:"payload,omitempty"`
	Presence     *PresenceDiff     `json:"presence,omitempty"`
	Cursor       *CursorDiff       `json:"cursor,omitempty"`
	Status       string            `json:"status,omitempty"`
	Error        string            `json:"error,omitempty"`
	ErrorCode    string            `json:"errorCode,omitempty"`
	Components    []RecoveryItem     `json:"components,omitempty"`
	Outbox        []OutboxItem       `json:"outbox,omitempty"`
	OutboxResults []OutboxItemResult `json:"outboxResults,omitempty"`
	CSRF          string             `json:"csrf,omitempty"`
	Meta         map[string]string `json:"meta,omitempty"`
}

// RecoveryItem carries client-side component state during reconnection recovery_sync.
type RecoveryItem struct {
	ID        string `json:"id"`
	Component string `json:"component"`
	Snapshot  string `json:"snapshot"`
	Revision  uint64 `json:"revision"`
}

type principalContextKey struct{}
type activeInstanceContextKey struct{}

// ContextWithPrincipal returns a derived context carrying p.
func ContextWithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext retrieves the Principal bound to ctx, if any.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}

// Engine is the standalone RawGo Live component hub, multi-transport HTTP handler,
// state sealer, room broadcaster, and presence coordinator.
type Engine struct {
	cfg         Config
	endpoint    string
	codec       *SnapshotCodec
	limiter        *RateLimiter
	actionWindows  *actionWindowTracker
	uploads        *UploadRegistry
	chunkUploads   *ChunkedUploadRegistry
	downloads      *DownloadRegistry
	flightRecorder *FlightRecorder
	presence       *PresenceTracker
	cursors        *CursorTracker
	sseReplay   *sseReplayRing
	revocations *RevocationRegistry

	regMu     sync.RWMutex
	factories map[string]Factory

	sessMu   sync.RWMutex
	sessions map[string]*clientSession // connID -> *clientSession

	dedupMu   sync.Mutex
	httpDedup map[string]*dedupScopeEntry // scopeKey -> bounded ring entry for replay-safe action deduplication

	pubsubClose          func() error
	hooksPtr             atomic.Pointer[InstrumentationHooks]
	chaosPolicy          atomic.Pointer[ChaosPolicy]
	chaosActionSeq       atomic.Uint64
	quotaPolicy          atomic.Pointer[ComponentQuotaPolicy]
	actionRatePolicy     atomic.Pointer[ActionRatePolicy]
	afterActionCommitPtr atomic.Pointer[func(ctx context.Context, env Envelope, outcome ActionOutcome) bool]
	shutdownMu           sync.Mutex
	closed      atomic.Bool
	closeCh     chan struct{}

	activeConns          atomic.Int64
	activeComps          atomic.Int64
	totalMounts          atomic.Uint64
	actionsProcessed     atomic.Uint64
	actionErrorsTotal    atomic.Uint64
	actionLatencyTotalNs atomic.Uint64
	actionLatencyMaxNs   atomic.Uint64
	patchesSent          atomic.Uint64
	broadcastsSent       atomic.Uint64
	reconnectsTotal      atomic.Uint64
	resyncsTotal         atomic.Uint64
	conflictsTotal       atomic.Uint64
	sessionExpiredTotal  atomic.Uint64
	queuePressureEvents  atomic.Uint64
	droppedFrames        atomic.Uint64
	securityRejects      atomic.Uint64
	rateLimitedCount     atomic.Uint64
	duplicateActions     atomic.Uint64
	seqCounter           atomic.Uint64
}

// NewEngine constructs a ready-to-use RawGo Live Engine with explicit configuration and zero global state.
func NewEngine(cfg Config) (*Engine, error) {
	if len(cfg.Secret) < 16 {
		return nil, ErrMissingSecret
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = "/_live"
	}
	endpoint = "/" + strings.Trim(endpoint, "/")

	if cfg.SnapshotMaxAge <= 0 {
		cfg.SnapshotMaxAge = 24 * time.Hour
	}
	if cfg.MaxMessageBytes <= 0 {
		cfg.MaxMessageBytes = 256 << 10 // 256 KiB
	}
	if cfg.MaxConnections <= 0 {
		cfg.MaxConnections = 10000
	}
	if cfg.SendQueueSize <= 0 {
		cfg.SendQueueSize = 64
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 90 * time.Second
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 10 * time.Second
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 30 * time.Second
	}
	if cfg.SessionIdleTTL <= 0 {
		cfg.SessionIdleTTL = 30 * time.Minute
	}
	if cfg.IdempotencyWindow <= 0 {
		cfg.IdempotencyWindow = 15 * time.Minute
	}
	if cfg.IdempotencyCapacity <= 0 {
		cfg.IdempotencyCapacity = 256
	}
	if cfg.RateLimitPerSec <= 0 {
		cfg.RateLimitPerSec = 40
	}
	if cfg.RateLimitBurst <= 0 {
		cfg.RateLimitBurst = 80
	}
	if cfg.MaxComponentsPerConnection <= 0 {
		cfg.MaxComponentsPerConnection = 64
	}
	if cfg.MaxAsyncTasksPerComponent <= 0 {
		cfg.MaxAsyncTasksPerComponent = 4
	}

	bindSession := true
	if cfg.BindSession != nil {
		bindSession = *cfg.BindSession
	}
	bindUser := true
	if cfg.BindUser != nil {
		bindUser = *cfg.BindUser
	}

	codec := &SnapshotCodec{
		Secret:          cfg.Secret,
		PreviousSecrets: cfg.PreviousSecrets,
		MaxAge:          cfg.SnapshotMaxAge,
		Encrypt:         cfg.EncryptSnapshots,
		BindSession:     bindSession,
		BindUser:        bindUser,
		Now:             cfg.Now,
	}

	eng := &Engine{
		cfg:         cfg,
		endpoint:    endpoint,
		codec:       codec,
		limiter:        NewRateLimiter(cfg.RateLimitPerSec, cfg.RateLimitBurst),
		actionWindows:  newActionWindowTracker(),
		uploads:        NewUploadRegistry(cfg.Uploads),
		chunkUploads:   NewChunkedUploadRegistry(cfg.Uploads),
		downloads:      NewDownloadRegistry(cfg.Secret, 5*time.Minute),
		flightRecorder: NewFlightRecorder(DefaultFlightRecorderCapacity),
		presence:       NewPresenceTracker(),
		cursors:        NewCursorTracker(),
		sseReplay:   newSSEReplayRing(256),
		revocations: newRevocationRegistry(),
		factories:   make(map[string]Factory),
		sessions:    make(map[string]*clientSession),
		httpDedup:   make(map[string]*dedupScopeEntry),
		closeCh:     make(chan struct{}),
	}
	initialHooks := cfg.Hooks
	eng.hooksPtr.Store(&initialHooks)
	if cfg.AfterActionCommit != nil {
		fn := cfg.AfterActionCommit
		eng.afterActionCommitPtr.Store(&fn)
	}

	if cfg.PubSub != nil {
		unsub, err := cfg.PubSub.Subscribe(context.Background(), eng.handlePubSubMessage)
		if err != nil {
			return nil, err
		}
		eng.pubsubClose = unsub
	}

	return eng, nil
}

// MustNewEngine constructs a NewEngine and panics only if Config is invalid (e.g., missing Secret).
func MustNewEngine(cfg Config) *Engine {
	eng, err := NewEngine(cfg)
	if err != nil {
		panic(err)
	}
	return eng
}

func (e *Engine) now() time.Time {
	if e.cfg.Now != nil {
		return e.cfg.Now()
	}
	return time.Now()
}

func (e *Engine) requireCSRF() bool {
	if e.cfg.RequireCSRF != nil {
		return *e.cfg.RequireCSRF
	}
	return true
}

func (e *Engine) compatRawAttrs() bool {
	if e.cfg.CompatRawAttrs != nil {
		return *e.cfg.CompatRawAttrs
	}
	return true
}

// Endpoint returns the configured mount prefix (e.g., "/_live").
func (e *Engine) Endpoint() string { return e.endpoint }

// Presence returns the Engine's room PresenceTracker.
func (e *Engine) Presence() *PresenceTracker { return e.presence }

// SetHooks installs or updates structured instrumentation hooks on the Engine atomically.
func (e *Engine) SetHooks(h InstrumentationHooks) {
	cp := h
	e.hooksPtr.Store(&cp)
}

func (e *Engine) hooks() InstrumentationHooks {
	if p := e.hooksPtr.Load(); p != nil {
		return *p
	}
	return InstrumentationHooks{}
}

// SetAfterActionCommit installs or updates the post-commit pre-ack hook atomically.
func (e *Engine) SetAfterActionCommit(fn func(ctx context.Context, env Envelope, outcome ActionOutcome) bool) {
	if fn == nil {
		e.afterActionCommitPtr.Store(nil)
		return
	}
	cp := fn
	e.afterActionCommitPtr.Store(&cp)
}

func (e *Engine) afterActionCommit() func(ctx context.Context, env Envelope, outcome ActionOutcome) bool {
	if p := e.afterActionCommitPtr.Load(); p != nil {
		return *p
	}
	return nil
}

// Uploads returns the Engine's bounded UploadRegistry.
func (e *Engine) Uploads() *UploadRegistry { return e.uploads }

// Stats returns an atomic point-in-time snapshot of operational counters.
func (e *Engine) Stats() EngineStats {
	actions := e.actionsProcessed.Load()
	totalLat := e.actionLatencyTotalNs.Load()
	var avgLat uint64
	if actions > 0 {
		avgLat = totalLat / actions
	}
	return EngineStats{
		ActiveConnections:    e.activeConns.Load(),
		ActiveComponents:     e.activeComps.Load(),
		TotalMounts:          e.totalMounts.Load(),
		ActionsProcessed:     actions,
		ActionErrorsTotal:    e.actionErrorsTotal.Load(),
		ActionLatencyTotalNs: totalLat,
		ActionLatencyMaxNs:   e.actionLatencyMaxNs.Load(),
		ActionLatencyAvgNs:   avgLat,
		PatchesSent:          e.patchesSent.Load(),
		BroadcastsSent:       e.broadcastsSent.Load(),
		ReconnectsTotal:      e.reconnectsTotal.Load(),
		ResyncsTotal:         e.resyncsTotal.Load(),
		ConflictsTotal:       e.conflictsTotal.Load(),
		SessionExpiredTotal:  e.sessionExpiredTotal.Load(),
		QueuePressureEvents:  e.queuePressureEvents.Load(),
		DroppedFrames:        e.droppedFrames.Load(),
		SecurityRejections:   e.securityRejects.Load(),
		RateLimitedCount:     e.rateLimitedCount.Load(),
		DuplicateActions:     e.duplicateActions.Load(),
	}
}

func (e *Engine) recordActionLatency(dur time.Duration) {
	if dur < 0 {
		dur = 0
	}
	ns := uint64(dur.Nanoseconds())
	e.actionLatencyTotalNs.Add(ns)
	for {
		cur := e.actionLatencyMaxNs.Load()
		if ns <= cur || e.actionLatencyMaxNs.CompareAndSwap(cur, ns) {
			break
		}
	}
}

// Register binds a component type name to its constructor Factory.
func (e *Engine) Register(name string, factory Factory) {
	if name == "" || factory == nil {
		return
	}
	e.regMu.Lock()
	e.factories[name] = factory
	e.regMu.Unlock()
}

// HasComponent reports whether a component factory is registered under name.
func (e *Engine) HasComponent(name string) bool {
	_, ok := e.lookupFactory(name)
	return ok
}

func (e *Engine) lookupFactory(name string) (Factory, bool) {
	e.regMu.RLock()
	f, ok := e.factories[name]
	e.regMu.RUnlock()
	return f, ok
}

// Handler returns the Engine as a standard net/http.Handler.
func (e *Engine) Handler() http.Handler {
	return e
}

// Shutdown gracefully terminates all active WebSocket & SSE connections, cancels
// in-flight component background tasks, unmounts active components, and unsubscribes adapters.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.shutdownMu.Lock()
	if e.closed.Swap(true) {
		e.shutdownMu.Unlock()
		return nil
	}
	close(e.closeCh)
	psClose := e.pubsubClose
	e.shutdownMu.Unlock()

	if psClose != nil {
		_ = psClose()
	}

	e.sessMu.RLock()
	list := make([]*clientSession, 0, len(e.sessions))
	for _, s := range e.sessions {
		list = append(list, s)
	}
	e.sessMu.RUnlock()

	done := make(chan struct{})
	go func() {
		for _, s := range list {
			s.closeSession("server_shutdown")
		}
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Sweep evicts expired uploads and idle rate-limiter buckets. Call periodically or via a timer if desired.
func (e *Engine) Sweep() {
	now := e.now()
	e.uploads.Sweep(now)
	e.limiter.Sweep(now, e.cfg.SessionIdleTTL)
	if e.actionWindows != nil {
		e.actionWindows.sweep(now, e.cfg.SessionIdleTTL)
	}
	e.sweepHTTPDedup(now)
}

// ResolvePrincipal resolves the caller's Principal from r, falling back to a signed
// HttpOnly session cookie (_live_sid) so standalone net/http apps get automatic session isolation.
func (e *Engine) ResolvePrincipal(w http.ResponseWriter, r *http.Request) Principal {
	var p Principal
	if fromCtx, ok := PrincipalFromContext(r.Context()); ok {
		p = fromCtx
	} else if e.cfg.PrincipalExtractor != nil {
		p = e.cfg.PrincipalExtractor(r)
	}
	if p.SessionID == "" {
		p.SessionID = e.ensureSignedSessionCookie(w, r)
	}
	return p
}

const liveSessionCookieName = "_live_sid"

func (e *Engine) ensureSignedSessionCookie(w http.ResponseWriter, r *http.Request) string {
	if r != nil {
		if c, err := r.Cookie(liveSessionCookieName); err == nil && c.Value != "" {
			if sid, ok := e.verifyCookieSID(c.Value); ok {
				return sid
			}
		}
	}
	// Reuse session cookie already issued earlier during the same multi-component SSR response
	if w != nil {
		prefix := liveSessionCookieName + "="
		for _, setCookie := range w.Header().Values("Set-Cookie") {
			if strings.HasPrefix(setCookie, prefix) {
				rest := setCookie[len(prefix):]
				if semi := strings.IndexByte(rest, ';'); semi >= 0 {
					rest = rest[:semi]
				}
				if sid, ok := e.verifyCookieSID(rest); ok {
					return sid
				}
			}
		}
	}
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	sid := hex.EncodeToString(raw[:])
	signed := e.signCookieSID(sid)
	if w != nil {
		http.SetCookie(w, &http.Cookie{
			Name:     liveSessionCookieName,
			Value:    signed,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   r != nil && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")),
		})
	}
	return sid
}

func (e *Engine) signCookieSID(sid string) string {
	key := deriveSubkey(e.cfg.Secret, "cookie-sid")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(sid))
	return sid + "." + hex.EncodeToString(mac.Sum(nil)[:16])
}

func (e *Engine) verifyCookieSID(val string) (string, bool) {
	parts := strings.Split(val, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	check := func(sec []byte) bool {
		key := deriveSubkey(sec, "cookie-sid")
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(parts[0]))
		want := hex.EncodeToString(mac.Sum(nil)[:16])
		return subtle.ConstantTimeCompare([]byte(want), []byte(parts[1])) == 1
	}
	if check(e.cfg.Secret) {
		return parts[0], true
	}
	for _, prev := range e.cfg.PreviousSecrets {
		if len(prev) >= 16 && check(prev) {
			return parts[0], true
		}
	}
	return "", false
}

// CSRFToken generates or retrieves a session-bound CSRF token for embedding in <meta> or <form> tags.
func (e *Engine) CSRFToken(w http.ResponseWriter, r *http.Request) string {
	if e.cfg.CSRFTokenProvider != nil && r != nil {
		if tok := e.cfg.CSRFTokenProvider(w, r); tok != "" {
			return tok
		}
	}
	p := e.ResolvePrincipal(w, r)
	return GenerateCSRF(e.cfg.Secret, p.SessionID, e.now())
}

func (e *Engine) verifyRequestCSRF(r *http.Request, p Principal, explicitToken string) bool {
	if !e.requireCSRF() {
		return true
	}
	tok := strings.TrimSpace(explicitToken)
	if tok == "" {
		tok = strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
	}
	if tok == "" {
		tok = strings.TrimSpace(r.URL.Query().Get("csrf"))
	}
	if e.cfg.CSRFVerifier != nil && e.cfg.CSRFVerifier(r, tok) {
		return true
	}
	return VerifyCSRF(e.cfg.Secret, e.cfg.PreviousSecrets, p.SessionID, tok, e.cfg.SnapshotMaxAge, e.now())
}

// BootHeadHTML returns the <link>, <meta>, and <script defer> tags needed to activate
// RawGo Live on any standard server-rendered HTML page.
func (e *Engine) BootHeadHTML(w http.ResponseWriter, r *http.Request) HTML {
	csrf := e.CSRFToken(w, r)
	reqWSS := ""
	if e.cfg.RequireSecureWS {
		reqWSS = `<meta name="live-require-wss" content="true">` + "\n"
	}
	return HTML(fmt.Sprintf(
		`<link rel="stylesheet" href="%s/client.css">`+"\n"+
			`<meta name="live-endpoint" content="%s">`+"\n"+
			`<meta name="live-csrf" content="%s">`+"\n"+
			"%s"+
			`<script defer src="%s/client.js"></script>`,
		Escape(e.endpoint),
		Escape(e.endpoint),
		Escape(csrf),
		reqWSS,
		Escape(e.endpoint),
	))
}

// MountResult holds both the rendered progressive-enhancement HTML and the sealed snapshot
// for embedding non-JS fallback hidden inputs or custom wrappers.
type MountResult struct {
	ID       string
	Name     string
	Snapshot string
	Revision uint64
	CSRF     string
	HTML     HTML
}

// FormFallbackInputs returns hidden <input> fields that enable any standard HTML <form>
// inside a Live component to submit cleanly via POST <endpoint>/action when JavaScript is disabled.
func (e *Engine) FormFallbackInputs(m MountResult, action, returnTo string) HTML {
	return HTML(fmt.Sprintf(
		`<input type="hidden" name="_live_component" value="%s">`+
			`<input type="hidden" name="_live_id" value="%s">`+
			`<input type="hidden" name="_live_action" value="%s">`+
			`<input type="hidden" name="_live_snapshot" value="%s">`+
			`<input type="hidden" name="_csrf" value="%s">`+
			`<input type="hidden" name="_return_to" value="%s">`,
		Escape(m.Name),
		Escape(m.ID),
		Escape(action),
		Escape(m.Snapshot),
		Escape(m.CSRF),
		Escape(returnTo),
	))
}

// Mount executes initial SSR mounting of a registered Live component, seals its context-bound
// state snapshot, and wraps its rendered markup in a hydratable Live container with zero duplicate render.
func (e *Engine) Mount(ctx context.Context, w http.ResponseWriter, r *http.Request, name, instanceID string, params Params) (MountResult, error) {
	start := time.Now()
	factory, ok := e.lookupFactory(name)
	if !ok {
		return MountResult{}, fmt.Errorf("live: unregistered component %q", name)
	}
	if strings.TrimSpace(instanceID) == "" {
		var rnd [8]byte
		_, _ = rand.Read(rnd[:])
		instanceID = name + "-" + hex.EncodeToString(rnd[:])
	}

	var p Principal
	var csrf string
	if r != nil {
		p = e.ResolvePrincipal(w, r)
		csrf = e.CSRFToken(w, r)
	} else if fromCtx, ok := PrincipalFromContext(ctx); ok {
		p = fromCtx
		csrf = GenerateCSRF(e.cfg.Secret, p.SessionID, e.now())
	}
	if csrf != "" {
		if p.Meta == nil {
			p.Meta = make(map[string]string, 1)
		}
		p.Meta["csrf"] = csrf
	}
	ctx = ContextWithPrincipal(ctx, p)

	comp := factory()
	if acc, ok := comp.(baseAccessor); ok {
		acc.liveBase().bindRuntime(e, nil, comp, instanceID, 1, p, params, nil)
	}

	if m, ok := comp.(Mounter); ok {
		if err := m.Mount(ctx, params); err != nil {
			return MountResult{}, err
		}
	}

	innerHTML, err := comp.Render(ctx)
	if err != nil {
		return MountResult{}, err
	}

	if d, ok := comp.(Dehydrater); ok {
		if err := d.Dehydrate(ctx); err != nil {
			return MountResult{}, err
		}
	}

	stateless := false
	if sc, ok := comp.(StatelessComponent); ok && sc.Stateless() {
		stateless = true
	}

	var snapToken string
	if !stateless {
		var children map[string]string
		if acc, ok := comp.(baseAccessor); ok {
			children = acc.liveBase().copyChildren()
		}
		payload := SnapshotPayload{
			ID:       instanceID,
			Name:     name,
			Revision: 1,
			State:    extractStateMap(comp),
			Props:    params,
			Children: children,
		}
		snapToken, err = e.codec.Seal(payload, p)
		if err != nil {
			return MountResult{}, err
		}
		if e.cfg.StateStore != nil {
			_ = e.cfg.StateStore.Save(ctx, instanceID, payload, e.cfg.SessionIdleTTL)
		}
	}

	wrapped := e.wrapComponentContainer(name, instanceID, snapToken, 1, innerHTML)
	e.totalMounts.Add(1)
	if e.flightRecorder != nil {
		e.flightRecorder.RecordMount(instanceID, name, p, 1, extractStateMap(comp), snapToken, string(wrapped), time.Since(start))
	}
	if e.hooks().OnMount != nil {
		e.hooks().OnMount(name, instanceID, p, time.Since(start))
	}
	return MountResult{
		ID:       instanceID,
		Name:     name,
		Snapshot: snapToken,
		Revision: 1,
		CSRF:     csrf,
		HTML:     wrapped,
	}, nil
}

// MountHTML is a convenience wrapper around Mount returning only the hydratable HTML fragment.
func (e *Engine) MountHTML(ctx context.Context, w http.ResponseWriter, r *http.Request, name, instanceID string, params Params) (HTML, error) {
	res, err := e.Mount(ctx, w, r, name, instanceID, params)
	if err != nil {
		return "", err
	}
	return res.HTML, nil
}

func (e *Engine) wrapComponentContainer(name, id, snapshot string, rev uint64, inner HTML) HTML {
	domID := "live-" + sanitizeDOMID(id)
	var attrs strings.Builder
	fmt.Fprintf(&attrs, `id="%s" data-live-component="%s" data-live-id="%s" data-live-endpoint="%s" data-live-rev="%d"`,
		Escape(domID), Escape(name), Escape(id), Escape(e.endpoint), rev)
	if snapshot != "" {
		fmt.Fprintf(&attrs, ` data-live-snapshot="%s"`, Escape(snapshot))
	}
	if e.compatRawAttrs() {
		fmt.Fprintf(&attrs, ` raw:live="%s" raw:id="%s"`, Escape(name), Escape(id))
		if snapshot != "" {
			fmt.Fprintf(&attrs, ` raw:snapshot="%s"`, Escape(snapshot))
		}
	}
	return HTML(fmt.Sprintf(`<div %s>%s</div>`, attrs.String(), string(inner)))
}

func (e *Engine) renderNestedChild(ctx context.Context, sess *clientSession, p Principal, childName, childID, existingSnap string, props Params) (HTML, string, error) {
	factory, ok := e.lookupFactory(childName)
	if !ok {
		return "", "", fmt.Errorf("live: unregistered child component %q", childName)
	}
	comp := factory()
	rev := uint64(1)
	var grandChildren map[string]string

	if existingSnap != "" {
		snap, err := e.codec.Open(existingSnap, p)
		if err == nil && snap.Name == childName {
			_ = restoreStateMap(comp, snap.State)
			rev = snap.Revision
			grandChildren = snap.Children
		}
	}

	if acc, ok := comp.(baseAccessor); ok {
		acc.liveBase().bindRuntime(e, sess, comp, childID, rev, p, props, grandChildren)
	}

	if existingSnap == "" {
		if m, ok := comp.(Mounter); ok {
			if err := m.Mount(ctx, props); err != nil {
				return "", "", err
			}
		}
	} else {
		if h, ok := comp.(Hydrater); ok {
			if err := h.Hydrate(ctx); err != nil {
				return "", "", err
			}
		}
	}

	inner, err := comp.Render(ctx)
	if err != nil {
		return "", "", err
	}
	if d, ok := comp.(Dehydrater); ok {
		if err := d.Dehydrate(ctx); err != nil {
			return "", "", err
		}
	}

	var nextChildren map[string]string
	if acc, ok := comp.(baseAccessor); ok {
		nextChildren = acc.liveBase().copyChildren()
	}
	snapToken, err := e.codec.Seal(SnapshotPayload{
		ID:       childID,
		Name:     childName,
		Revision: rev,
		State:    extractStateMap(comp),
		Props:    props,
		Children: nextChildren,
	}, p)
	if err != nil {
		return "", "", err
	}

	if sess != nil {
		sess.registerMountedChild(childID, childName, comp, props, rev, snapToken)
	}

	return e.wrapComponentContainer(childName, childID, snapToken, rev, inner), snapToken, nil
}

// ServeHTTP dispatches WebSocket upgrades, SSE streams, HTTP action/form fallbacks,
// bounded file uploads, operational stats, and embedded client JS/CSS assets.
func (e *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if e.closed.Load() {
		http.Error(w, "live engine shutting down", http.StatusServiceUnavailable)
		return
	}

	sub := strings.TrimPrefix(r.URL.Path, e.endpoint)
	sub = "/" + strings.TrimPrefix(sub, "/")

	switch sub {
	case "/client.js":
		serveStaticAsset(w, r, "application/javascript; charset=utf-8", clientJSETag, ClientJS)
		return
	case "/client.css":
		serveStaticAsset(w, r, "text/css; charset=utf-8", clientCSSETag, ClientCSS)
		return
	case "/stats":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(e.Stats())
		return
	case "/sse":
		e.handleSSE(w, r)
		return
	case "/action":
		e.handleHTTPAction(w, r)
		return
	case "/upload":
		e.handleHTTPUpload(w, r)
		return
	case "/upload/chunk":
		e.handleHTTPChunkedUpload(w, r)
		return
	case "/devtools":
		e.handleHTTPDevTools(w, r)
		return
	case "/a11y":
		e.handleHTTPA11y(w, r)
		return
	case "/outbox":
		e.handleHTTPOutbox(w, r)
		return
	case "/download":
		e.handleHTTPDownload(w, r)
		return
	case "/metrics":
		e.handleHTTPMetrics(w, r)
		return
	case "/":
		if headerContainsToken(r.Header, "Upgrade", "websocket") {
			e.handleWebSocket(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":   "rawgo-live",
			"protocol": ProtocolVersion,
			"status":   "ok",
			"stats":    e.Stats(),
		})
		return
	default:
		http.NotFound(w, r)
	}
}

// RevokeSession marks sessionID as revoked and immediately notifies and closes all
// active WebSocket / SSE connections bound to that sessionID.
func (e *Engine) RevokeSession(sessionID string) int {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0
	}
	e.revocations.RevokeSession(sessionID, e.now())
	e.sessMu.RLock()
	var targets []*clientSession
	for _, s := range e.sessions {
		if s.principal.SessionID == sessionID {
			targets = append(targets, s)
		}
	}
	e.sessMu.RUnlock()

	code, msg := SanitizeError(ErrSessionExpired)
	expiredEnv := Envelope{
		Version:   ProtocolVersion,
		Type:      "event",
		Event:     "session_expired",
		Status:    "error",
		ErrorCode: code,
		Error:     msg,
	}
	for _, s := range targets {
		e.sessionExpiredTotal.Add(1)
		s.mu.RLock()
		revokeFn := s.onRevoke
		s.mu.RUnlock()
		if s.ws != nil {
			_ = s.ws.WriteJSON(expiredEnv)
		} else if revokeFn != nil {
			revokeFn(expiredEnv)
		}
		s.closeSessionWithCode(4401, "session_expired")
	}
	return len(targets)
}

// RevokeUser marks userID as revoked and immediately notifies and closes all
// active WebSocket / SSE connections bound to that userID.
func (e *Engine) RevokeUser(userID string) int {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return 0
	}
	e.revocations.RevokeUser(userID, e.now())
	e.sessMu.RLock()
	var targets []*clientSession
	for _, s := range e.sessions {
		if s.principal.UserID == userID {
			targets = append(targets, s)
		}
	}
	e.sessMu.RUnlock()

	code, msg := SanitizeError(ErrSessionExpired)
	expiredEnv := Envelope{
		Version:   ProtocolVersion,
		Type:      "event",
		Event:     "session_expired",
		Status:    "error",
		ErrorCode: code,
		Error:     msg,
	}
	for _, s := range targets {
		e.sessionExpiredTotal.Add(1)
		s.mu.RLock()
		revokeFn := s.onRevoke
		s.mu.RUnlock()
		if s.ws != nil {
			_ = s.ws.WriteJSON(expiredEnv)
		} else if revokeFn != nil {
			revokeFn(expiredEnv)
		}
		s.closeSessionWithCode(4401, "session_expired")
	}
	return len(targets)
}

// ClearRevocation removes a prior revocation entry for sessionID and/or userID.
func (e *Engine) ClearRevocation(sessionID, userID string) {
	e.revocations.Clear(strings.TrimSpace(sessionID), strings.TrimSpace(userID))
}

func (e *Engine) validatePrincipalSession(ctx context.Context, p Principal) error {
	if e.revocations.IsRevoked(p) {
		return ErrSessionExpired
	}
	if e.cfg.SessionValidator != nil {
		if err := e.cfg.SessionValidator(ctx, p); err != nil {
			return fmt.Errorf("%w: %v", ErrSessionExpired, err)
		}
	}
	return nil
}

func (e *Engine) isSecureRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if comma := strings.IndexByte(proto, ','); comma >= 0 {
		proto = strings.TrimSpace(proto[:comma])
	}
	return strings.EqualFold(proto, "https") || strings.EqualFold(proto, "wss")
}

// DedupScopeKey returns the principal- and component-scoped key used for replay-safe action deduplication.
func (e *Engine) DedupScopeKey(p Principal, compID string) string {
	switch {
	case p.UserID != "":
		return "tid:" + p.TenantID + "|uid:" + p.UserID + "|cid:" + compID
	case p.SessionID != "":
		return "sid:" + p.SessionID + "|cid:" + compID
	default:
		return "cid:" + compID
	}
}

// LookupActionOutcome checks the Engine's in-memory deduplication ring and optional durable
// ActionStore for a previously committed ActionOutcome within the retention window.
func (e *Engine) LookupActionOutcome(ctx context.Context, scopeKey, actionID string) (ActionOutcome, bool) {
	if actionID == "" {
		return ActionOutcome{}, false
	}
	ring := e.sessionDedupRing(scopeKey)
	if cached, ok := ring.LookupWithTTL(actionID, e.now(), e.cfg.IdempotencyWindow); ok {
		return ActionOutcome{
			ActionID:  actionID,
			ScopeKey:  scopeKey,
			Revision:  cached.revision,
			Sequence:  cached.sequence,
			Snapshot:  cached.snapshot,
			HTML:      cached.html,
			CreatedAt: cached.storedAt,
		}, true
	}
	if e.cfg.ActionStore != nil {
		if out, ok, err := e.cfg.ActionStore.LookupActionOutcome(ctx, scopeKey, actionID); err == nil && ok && out != nil {
			if e.cfg.IdempotencyWindow <= 0 || out.CreatedAt.IsZero() || e.now().Sub(out.CreatedAt) <= e.cfg.IdempotencyWindow {
				ring.Store(actionID, cachedActionAck{
					revision: out.Revision,
					sequence: out.Sequence,
					snapshot: out.Snapshot,
					html:     out.HTML,
					storedAt: out.CreatedAt,
				})
				return *out, true
			}
		}
	}
	return ActionOutcome{}, false
}

// RecordActionOutcome stores a committed ActionOutcome in both the Engine's in-memory ring
// and the optional durable ActionStore.
func (e *Engine) RecordActionOutcome(ctx context.Context, scopeKey string, outcome ActionOutcome) error {
	if outcome.ActionID == "" {
		return nil
	}
	if outcome.CreatedAt.IsZero() {
		outcome.CreatedAt = e.now()
	}
	outcome.ScopeKey = scopeKey
	e.sessionDedupRing(scopeKey).Store(outcome.ActionID, cachedActionAck{
		revision: outcome.Revision,
		sequence: outcome.Sequence,
		snapshot: outcome.Snapshot,
		html:     outcome.HTML,
		storedAt: outcome.CreatedAt,
	})
	if e.cfg.ActionStore != nil {
		return e.cfg.ActionStore.SaveActionOutcome(ctx, scopeKey, outcome, e.cfg.IdempotencyWindow)
	}
	return nil
}

// --- Persistent Session (WebSocket & SSE) ---

type mountedInstance struct {
	mu          sync.Mutex
	id          string
	name        string
	comp        Component
	props       Params
	rooms       []string
	revision    uint64
	lastSnap    string
	lastHTML    string
	activeTasks atomic.Int32
}

type clientSession struct {
	id         string
	transport  string // "ws", "sse", or "tcp"
	engine     *Engine
	principal  Principal
	ws         *WSConn
	onRevoke   func(Envelope)
	rawClose   func(code uint16, reason string)
	sendCh     chan Envelope
	dedup      *IdempotencyRing
	connected  time.Time

	mu         sync.RWMutex
	components map[string]*mountedInstance
	rooms      map[string]bool

	ctx        context.Context
	cancel     context.CancelFunc
	closeOnce  sync.Once
	closedCh   chan struct{}
}

func (e *Engine) newClientSession(transport string, p Principal, ws *WSConn) (*clientSession, error) {
	if int(e.activeConns.Load()) >= e.cfg.MaxConnections {
		return nil, errors.New("max live connections reached")
	}
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	connID := transport + "-" + hex.EncodeToString(raw[:])
	ctx, cancel := context.WithCancel(ContextWithPrincipal(context.Background(), p))

	s := &clientSession{
		id:         connID,
		transport:  transport,
		engine:     e,
		principal:  p,
		ws:         ws,
		sendCh:     make(chan Envelope, e.cfg.SendQueueSize),
		dedup:      NewIdempotencyRing(e.cfg.IdempotencyCapacity),
		connected:  e.now(),
		components: make(map[string]*mountedInstance),
		rooms:      make(map[string]bool),
		ctx:        ctx,
		cancel:     cancel,
		closedCh:   make(chan struct{}),
	}

	e.sessMu.Lock()
	e.sessions[connID] = s
	e.sessMu.Unlock()
	e.activeConns.Add(1)

	if e.hooks().OnConnect != nil {
		e.hooks().OnConnect(connID, transport, p)
	}
	return s, nil
}

func (s *clientSession) enqueue(env Envelope) bool {
	env.Version = ProtocolVersion
	select {
	case <-s.closedCh:
		return false
	default:
	}

	capCh := cap(s.sendCh)
	lenCh := len(s.sendCh)
	if capCh > 0 && lenCh*4 >= capCh*3 {
		s.engine.queuePressureEvents.Add(1)
		if s.engine.hooks().OnQueuePressure != nil {
			s.engine.hooks().OnQueuePressure(s.ctx, s.principal, lenCh, capCh)
		}
	}

	select {
	case s.sendCh <- env:
		return true
	default:
		s.engine.droppedFrames.Add(1)
		s.engine.queuePressureEvents.Add(1)
		if s.engine.hooks().OnBackpressure != nil {
			s.engine.hooks().OnBackpressure(s.id, s.engine.cfg.Backpressure)
		}
		if s.engine.cfg.Backpressure == BackpressureDisconnect {
			go s.closeSession("slow_consumer_backpressure")
		}
		return false
	}
}

func (s *clientSession) closeSession(reason string) {
	s.closeSessionWithCode(1000, reason)
}

func (s *clientSession) closeSessionWithCode(code uint16, reason string) {
	s.closeOnce.Do(func() {
		close(s.closedCh)
		s.cancel()

		s.engine.sessMu.Lock()
		delete(s.engine.sessions, s.id)
		s.engine.sessMu.Unlock()
		s.engine.activeConns.Add(-1)

		// Clean up room presence and broadcast presence_diff to remaining members
		diffs := s.engine.presence.UntrackAll(s.id)
		for _, diff := range diffs {
			s.engine.broadcastRoomEnvelope(diff.Room, Envelope{
				Type:     "presence_diff",
				Room:     diff.Room,
				Presence: &diff,
			})
		}
		if s.engine.cursors != nil {
			cDiffs := s.engine.cursors.UntrackAll(s.id)
			for _, cd := range cDiffs {
				cp := cd
				s.engine.broadcastRoomEnvelope(cd.Room, Envelope{
					Type:   "cursor_diff",
					Room:   cd.Room,
					Cursor: &cp,
				})
			}
		}

		s.mu.Lock()
		comps := make([]*mountedInstance, 0, len(s.components))
		for _, inst := range s.components {
			comps = append(comps, inst)
		}
		clear(s.components)
		clear(s.rooms)
		s.mu.Unlock()

		s.engine.activeComps.Add(-int64(len(comps)))
		unmountCtx, cancel := context.WithTimeout(ContextWithPrincipal(context.Background(), s.principal), 2*time.Second)
		for _, inst := range comps {
			inst.mu.Lock()
			if u, ok := inst.comp.(Unmounter); ok {
				u.Unmount(unmountCtx)
			}
			inst.mu.Unlock()
		}
		cancel()

		if s.ws != nil {
			_ = s.ws.WriteClose(code, reason)
		}
		if s.rawClose != nil {
			s.rawClose(code, reason)
		}
		if s.engine.hooks().OnDisconnect != nil {
			s.engine.hooks().OnDisconnect(s.id, s.transport, s.principal, s.engine.now().Sub(s.connected))
		}
	})
}

func (s *clientSession) registerMountedChild(childID, childName string, comp Component, props Params, rev uint64, snap string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.components[childID]; !exists {
		if len(s.components) >= s.engine.cfg.MaxComponentsPerConnection {
			return
		}
		s.engine.activeComps.Add(1)
	}
	s.components[childID] = &mountedInstance{
		id:       childID,
		name:     childName,
		comp:     comp,
		props:    props,
		revision: rev,
		lastSnap: snap,
	}
}

func (s *clientSession) mutateComponentState(compID string, fn func()) {
	s.mu.RLock()
	inst, ok := s.components[compID]
	s.mu.RUnlock()
	if !ok {
		return
	}
	inst.mu.Lock()
	defer inst.mu.Unlock()
	fn()
}

func (s *clientSession) startComponentTask(compID, taskName string, fn func(ctx context.Context) error) error {
	s.mu.RLock()
	inst, ok := s.components[compID]
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("live: component %q not mounted", compID)
	}
	if int(inst.activeTasks.Load()) >= s.engine.cfg.MaxAsyncTasksPerComponent {
		return NewPublicError("Maximum concurrent background operations reached for this component.")
	}
	inst.activeTasks.Add(1)

	go func() {
		defer inst.activeTasks.Add(-1)
		err := fn(s.ctx)
		if s.ctx.Err() != nil {
			return
		}
		if err != nil && s.engine.hooks().OnError != nil {
			s.engine.hooks().OnError("async_task:"+taskName, err)
		}
		// Safely re-render and push updated state after async work completes
		if patch, pErr := s.refreshInstance(s.ctx, inst); pErr == nil {
			s.enqueue(patch)
		}
	}()
	return nil
}

func (s *clientSession) refreshInstance(ctx context.Context, inst *mountedInstance) (Envelope, error) {
	inst.mu.Lock()
	defer inst.mu.Unlock()

	if acc, ok := inst.comp.(baseAccessor); ok {
		acc.liveBase().bindRuntime(s.engine, s, inst.comp, inst.id, inst.revision+1, s.principal, inst.props, nil)
	}
	if h, ok := inst.comp.(Hydrater); ok {
		if err := h.Hydrate(ctx); err != nil {
			return Envelope{}, err
		}
	}
	rendered, err := inst.comp.Render(ctx)
	if err != nil {
		return Envelope{}, err
	}
	if d, ok := inst.comp.(Dehydrater); ok {
		if err := d.Dehydrate(ctx); err != nil {
			return Envelope{}, err
		}
	}
	inst.revision++
	var children map[string]string
	var effects SideEffects
	if acc, ok := inst.comp.(baseAccessor); ok {
		children = acc.liveBase().copyChildren()
		effects = acc.liveBase().drainEffects()
	}
	snapPayload := SnapshotPayload{
		ID:       inst.id,
		Name:     inst.name,
		Revision: inst.revision,
		State:    extractStateMap(inst.comp),
		Props:    inst.props,
		Children: children,
	}
	snap, err := s.engine.codec.Seal(snapPayload, s.principal)
	if err != nil {
		return Envelope{}, err
	}
	inst.lastSnap = snap
	if s.engine.cfg.StateStore != nil {
		_ = s.engine.cfg.StateStore.Save(ctx, inst.id, snapPayload, s.engine.cfg.SessionIdleTTL)
	}
	wrapped := s.engine.wrapComponentContainer(inst.name, inst.id, snap, inst.revision, rendered)
	inst.lastHTML = string(wrapped)
	seq := s.engine.seqCounter.Add(1)
	s.engine.patchesSent.Add(1)
	env := Envelope{
		Type:      "patch",
		ID:        inst.id,
		Component: inst.name,
		Revision:  inst.revision,
		Sequence:  seq,
		Snapshot:  snap,
		HTML:      string(wrapped),
		Targets:   effects.Targets,
	}
	if hasVisibleEffects(effects) {
		env.Effects = &effects
	}
	return env, nil
}

// --- WebSocket Transport ---

func (e *Engine) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	if e.cfg.RequireSecureWS && !e.isSecureRequest(r) {
		e.recordSecurityReject("ws_insecure_transport", ErrInsecureWebSocket, r)
		w.Header().Set("Upgrade", "websocket")
		writeJSONEnvelope(w, http.StatusUpgradeRequired, Envelope{
			Version:   ProtocolVersion,
			Type:      "ack",
			Status:    "error",
			ErrorCode: "insecure_websocket",
			Error:     "Secure WebSocket (wss://) connection is required in production.",
		})
		return
	}
	if !ValidateOrigin(r, e.cfg.AllowedOrigins) {
		e.recordSecurityReject("ws_origin", ErrOriginRejected, r)
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	p := e.ResolvePrincipal(nil, r)
	if err := e.validatePrincipalSession(r.Context(), p); err != nil {
		e.sessionExpiredTotal.Add(1)
		e.recordSecurityReject("ws_session_expired", err, r)
		code, msg := SanitizeError(ErrSessionExpired)
		writeJSONEnvelope(w, http.StatusUnauthorized, Envelope{
			Version:   ProtocolVersion,
			Type:      "ack",
			Status:    "error",
			ErrorCode: code,
			Error:     msg,
		})
		return
	}
	if e.requireCSRF() && r.URL.Query().Get("csrf") != "" {
		if !e.verifyRequestCSRF(r, p, r.URL.Query().Get("csrf")) {
			e.recordSecurityReject("ws_csrf", ErrCSRFRejected, r)
			http.Error(w, "invalid csrf token", http.StatusForbidden)
			return
		}
	}

	upgrader := WSUpgrader{
		MaxMessageSize: e.cfg.MaxMessageBytes,
		ReadTimeout:    e.cfg.ReadTimeout,
		WriteTimeout:   e.cfg.WriteTimeout,
		CheckOrigin: func(req *http.Request) bool {
			return ValidateOrigin(req, e.cfg.AllowedOrigins)
		},
	}
	wsConn, err := upgrader.Upgrade(w, r)
	if err != nil {
		return
	}

	sess, err := e.newClientSession("ws", p, wsConn)
	if err != nil {
		_ = wsConn.WriteClose(1013, "server busy")
		return
	}
	defer sess.closeSession("client_disconnected")

	// Dedicated non-blocking writer + heartbeat goroutine
	go func() {
		ticker := time.NewTicker(e.cfg.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sess.closedCh:
				return
			case env := <-sess.sendCh:
				if err := wsConn.WriteJSON(env); err != nil {
					sess.closeSession("write_error")
					return
				}
			case <-ticker.C:
				if err := e.validatePrincipalSession(sess.ctx, sess.principal); err != nil {
					e.sessionExpiredTotal.Add(1)
					code, msg := SanitizeError(ErrSessionExpired)
					_ = wsConn.WriteJSON(Envelope{
						Version:   ProtocolVersion,
						Type:      "event",
						Event:     "session_expired",
						Status:    "error",
						ErrorCode: code,
						Error:     msg,
					})
					sess.closeSessionWithCode(4401, "session_expired")
					return
				}
				if err := wsConn.WritePing([]byte("hb")); err != nil {
					sess.closeSession("heartbeat_timeout")
					return
				}
			}
		}
	}()

	for {
		_, raw, err := wsConn.ReadMessage()
		if err != nil {
			return
		}
		var env Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			sess.enqueue(Envelope{
				Type:      "ack",
				Status:    "error",
				ErrorCode: "malformed_json",
				Error:     "Malformed protocol frame.",
			})
			continue
		}
		e.dispatchSocketEnvelope(sess, r, env)
	}
}

func (e *Engine) dispatchSocketEnvelope(sess *clientSession, r *http.Request, env Envelope) {
	if err := e.validatePrincipalSession(sess.ctx, sess.principal); err != nil {
		e.sessionExpiredTotal.Add(1)
		e.recordSecurityReject("ws_session_expired", err, r)
		code, msg := SanitizeError(ErrSessionExpired)
		expiredEnv := Envelope{
			Version:   ProtocolVersion,
			Type:      "ack",
			ID:        env.ID,
			ActionID:  env.ActionID,
			Status:    "error",
			ErrorCode: code,
			Error:     msg,
		}
		sess.mu.RLock()
		revokeFn := sess.onRevoke
		sess.mu.RUnlock()
		if sess.ws != nil {
			_ = sess.ws.WriteJSON(expiredEnv)
		} else if revokeFn != nil {
			revokeFn(expiredEnv)
		}
		sess.closeSessionWithCode(4401, "session_expired")
		return
	}

	switch env.Type {
	case "ping":
		sess.enqueue(Envelope{Type: "pong", Sequence: e.seqCounter.Add(1)})

	case "mount":
		if err := e.mountInSession(sess, env.ID, env.Component, env.Snapshot); err != nil {
			code, msg := SanitizeError(err)
			if errors.Is(err, ErrInvalidSnapshot) || errors.Is(err, ErrSnapshotMismatch) || errors.Is(err, ErrExpiredSnapshot) {
				e.recordSecurityReject("ws_mount_snapshot", err, r)
			}
			sess.enqueue(Envelope{
				Type:      "ack",
				ID:        env.ID,
				Status:    "error",
				ErrorCode: code,
				Error:     msg,
			})
			return
		}
		sess.mu.RLock()
		inst := sess.components[env.ID]
		var rev uint64
		var snap string
		if inst != nil {
			inst.mu.Lock()
			rev = inst.revision
			snap = inst.lastSnap
			inst.mu.Unlock()
		}
		sess.mu.RUnlock()
		sess.enqueue(Envelope{
			Type:     "ack",
			ID:       env.ID,
			Revision: rev,
			Snapshot: snap,
			Status:   "mounted",
			Sequence: e.seqCounter.Add(1),
		})

	case "unmount":
		compID := strings.TrimSpace(env.ID)
		if compID == "" {
			sess.enqueue(Envelope{
				Type:      "ack",
				Status:    "error",
				ErrorCode: "bad_request",
				Error:     "Component ID is required for unmount.",
			})
			return
		}
		var inst *mountedInstance
		var orphanedRooms []string
		sess.mu.Lock()
		inst = sess.components[compID]
		if inst != nil {
			delete(sess.components, compID)
			stillUsed := make(map[string]bool)
			for _, rem := range sess.components {
				for _, rm := range rem.rooms {
					stillUsed[rm] = true
				}
			}
			candidates := append([]string{"comp:" + compID}, inst.rooms...)
			for _, rm := range candidates {
				if rm != "" && !stillUsed[rm] && sess.rooms[rm] {
					delete(sess.rooms, rm)
					orphanedRooms = append(orphanedRooms, rm)
				}
			}
		}
		sess.mu.Unlock()

		if inst != nil {
			e.activeComps.Add(-1)
			for _, rm := range orphanedRooms {
				if diff, ok := e.presence.Untrack(rm, sess.id); ok {
					e.broadcastRoomEnvelope(rm, Envelope{
						Type:     "presence_diff",
						Room:     rm,
						Presence: &diff,
					})
				}
				if e.cursors != nil {
					if cd, ok := e.cursors.Remove(rm, sess.id); ok {
						e.broadcastRoomEnvelope(rm, Envelope{
							Type:   "cursor_diff",
							Room:   rm,
							Cursor: &cd,
						})
					}
				}
			}
			if e.cursors != nil {
				if cd, ok := e.cursors.Remove("comp:"+compID, sess.id); ok {
					e.broadcastRoomEnvelope("comp:"+compID, Envelope{
						Type:   "cursor_diff",
						Room:   "comp:" + compID,
						Cursor: &cd,
					})
				}
			}
			unmountCtx, cancel := context.WithTimeout(ContextWithPrincipal(context.Background(), sess.principal), 2*time.Second)
			inst.mu.Lock()
			if u, ok := inst.comp.(Unmounter); ok {
				u.Unmount(unmountCtx)
			}
			inst.mu.Unlock()
			cancel()
		}
		sess.enqueue(Envelope{
			Type:     "ack",
			ID:       compID,
			ActionID: env.ActionID,
			Status:   "unmounted",
			Sequence: e.seqCounter.Add(1),
		})

	case "recovery_sync":
		e.reconnectsTotal.Add(1)
		if e.hooks().OnReconnect != nil {
			e.hooks().OnReconnect(sess.ctx, sess.principal, len(env.Components))
		}
		for _, item := range env.Components {
			mountErr := e.mountInSession(sess, item.ID, item.Component, item.Snapshot)
			if mountErr != nil && (errors.Is(mountErr, ErrExpiredSnapshot) || item.Snapshot == "") {
				// Client cannot resume from its expired/missing snapshot; reauthorize and mount a fresh current snapshot.
				mountErr = e.mountFreshInSession(sess, item.ID, item.Component)
			}
			if mountErr != nil {
				code, msg := SanitizeError(mountErr)
				sess.enqueue(Envelope{
					Type:      "ack",
					ID:        item.ID,
					Status:    "error",
					ErrorCode: code,
					Error:     msg,
				})
				continue
			}
			sess.mu.RLock()
			inst := sess.components[item.ID]
			sess.mu.RUnlock()
			if inst != nil {
				if patch, pErr := sess.refreshInstance(sess.ctx, inst); pErr == nil {
					e.resyncsTotal.Add(1)
					if e.hooks().OnResync != nil {
						e.hooks().OnResync(sess.ctx, item.ID, item.Component, item.Revision, patch.Revision, "recovery_sync")
					}
					sess.enqueue(patch)
				}
			}
		}
		sess.enqueue(Envelope{Type: "ack", Status: "recovered", Sequence: e.seqCounter.Add(1)})

	case "join":
		room := strings.TrimSpace(env.Room)
		if room == "" {
			return
		}
		if err := e.authorizeRoom(sess.ctx, sess.principal, room); err != nil {
			e.recordSecurityReject("room_join", err, r)
			code, msg := SanitizeError(err)
			sess.enqueue(Envelope{Type: "ack", Room: room, Status: "error", ErrorCode: code, Error: msg})
			return
		}
		sess.mu.Lock()
		sess.rooms[room] = true
		sess.mu.Unlock()
		displayName := ""
		if env.Meta != nil {
			displayName = env.Meta["displayName"]
		}
		diff := e.presence.Track(room, PresenceMember{
			ConnectionID: sess.id,
			UserID:       sess.principal.UserID,
			SessionID:    sess.principal.SessionID,
			DisplayName:  displayName,
			Status:       "online",
			Meta:         env.Meta,
			JoinedAt:     e.now().UnixMilli(),
		})
		e.broadcastRoomEnvelope(room, Envelope{
			Type:     "presence_diff",
			Room:     room,
			Presence: &diff,
		})
		sess.enqueue(Envelope{Type: "ack", Room: room, Status: "joined", Presence: &diff})

	case "leave":
		room := strings.TrimSpace(env.Room)
		sess.mu.Lock()
		delete(sess.rooms, room)
		sess.mu.Unlock()
		if diff, ok := e.presence.Untrack(room, sess.id); ok {
			e.broadcastRoomEnvelope(room, Envelope{
				Type:     "presence_diff",
				Room:     room,
				Presence: &diff,
			})
		}
		if e.cursors != nil {
			if cd, ok := e.cursors.Remove(room, sess.id); ok {
				e.broadcastRoomEnvelope(room, Envelope{
					Type:   "cursor_diff",
					Room:   room,
					Cursor: &cd,
				})
			}
		}
		sess.enqueue(Envelope{Type: "ack", Room: room, Status: "left"})

	case "cursor_move":
		room := strings.TrimSpace(env.Room)
		if room == "" {
			room = "comp:" + strings.TrimSpace(env.ID)
		}
		sess.mu.RLock()
		inRoom := sess.rooms[room]
		_, hasComp := sess.components[env.ID]
		sess.mu.RUnlock()
		if !inRoom && !hasComp {
			if err := e.authorizeRoom(sess.ctx, sess.principal, room); err != nil {
				e.recordSecurityReject("cursor_move_room", err, r)
				code, msg := SanitizeError(err)
				sess.enqueue(Envelope{Type: "ack", Room: room, Status: "error", ErrorCode: code, Error: msg})
				return
			}
		}
		field, _ := env.Params["field"].(string)
		selStart := intParam(env.Params["selectionStart"], 0)
		selEnd := intParam(env.Params["selectionEnd"], selStart)
		typing, _ := env.Params["typing"].(bool)
		displayName := sess.principal.UserID
		if env.Meta != nil && env.Meta["displayName"] != "" {
			displayName = env.Meta["displayName"]
		}
		cDiff := e.cursors.Update(room, CollaboratorCursor{
			ConnectionID:   sess.id,
			UserID:         sess.principal.UserID,
			DisplayName:    displayName,
			ComponentID:    env.ID,
			Field:          field,
			SelectionStart: selStart,
			SelectionEnd:   selEnd,
			Typing:         typing,
			UpdatedAt:      e.now().UnixMilli(),
		})
		e.broadcastRoomEnvelope(room, Envelope{
			Type:   "cursor_diff",
			Room:   room,
			ID:     env.ID,
			Cursor: &cDiff,
		})
		sess.enqueue(Envelope{
			Type:   "ack",
			Room:   room,
			ID:     env.ID,
			Status: "ok",
			Cursor: &cDiff,
		})

	case "action":
		now := e.now()
		allowed, _ := e.limiter.Allow(sess.principal.SessionID, now)
		if !allowed || !e.allowActionByPolicy(sess.principal.SessionID, env.ID, env.Action, now) {
			e.rateLimitedCount.Add(1)
			code, msg := SanitizeError(ErrRateLimited)
			sess.enqueue(Envelope{
				Type:      "ack",
				ID:        env.ID,
				ActionID:  env.ActionID,
				Status:    "error",
				ErrorCode: code,
				Error:     msg,
			})
			return
		}
		responses := e.executeSessionAction(sess, env)
		for _, out := range responses {
			sess.enqueue(out)
		}

	case "sync_outbox":
		responses := e.executeSessionOutboxSync(sess, env.Outbox)
		for _, out := range responses {
			sess.enqueue(out)
		}
	}
}

func (e *Engine) mountFreshInSession(sess *clientSession, id, compName string) error {
	if id == "" || compName == "" {
		return ErrInvalidSnapshot
	}
	factory, ok := e.lookupFactory(compName)
	if !ok {
		return fmt.Errorf("unregistered component %q", compName)
	}
	comp := factory()
	var rev uint64 = 1
	var props Params
	var children map[string]string
	loadedFromStore := false
	if e.cfg.StateStore != nil {
		if loaded, ok, err := e.cfg.StateStore.Load(sess.ctx, id); err == nil && ok && loaded.Name == compName {
			_ = restoreStateMap(comp, loaded.State)
			rev = loaded.Revision
			props = loaded.Props
			children = loaded.Children
			loadedFromStore = true
		}
	}
	if acc, ok := comp.(baseAccessor); ok {
		acc.liveBase().bindRuntime(e, sess, comp, id, rev, sess.principal, props, children)
	}
	if !loadedFromStore {
		if m, ok := comp.(Mounter); ok {
			if err := m.Mount(sess.ctx, Params{}); err != nil {
				return err
			}
		}
	}
	if h, ok := comp.(Hydrater); ok {
		if err := h.Hydrate(sess.ctx); err != nil {
			return err
		}
	}
	var compRooms []string
	if rs, ok := comp.(RoomSubscriber); ok {
		for _, room := range rs.Rooms() {
			if e.authorizeRoom(sess.ctx, sess.principal, room) == nil {
				compRooms = append(compRooms, room)
				sess.mu.Lock()
				sess.rooms[room] = true
				sess.mu.Unlock()
			}
		}
	}
	snap, err := e.codec.Seal(SnapshotPayload{
		ID:       id,
		Name:     compName,
		Revision: rev,
		State:    extractStateMap(comp),
		Props:    props,
		Children: children,
	}, sess.principal)
	if err != nil {
		return err
	}
	sess.mu.Lock()
	_, already := sess.components[id]
	if !already && len(sess.components) >= e.cfg.MaxComponentsPerConnection {
		sess.mu.Unlock()
		return NewPublicError("Maximum components per connection exceeded.")
	}
	sess.components[id] = &mountedInstance{
		id:       id,
		name:     compName,
		comp:     comp,
		props:    props,
		rooms:    compRooms,
		revision: rev,
		lastSnap: snap,
	}
	sess.mu.Unlock()
	if !already {
		e.activeComps.Add(1)
	}
	return nil
}

func (e *Engine) mountInSession(sess *clientSession, id, compName, snapshot string) error {
	if id == "" || compName == "" {
		return ErrInvalidSnapshot
	}
	factory, ok := e.lookupFactory(compName)
	if !ok {
		return fmt.Errorf("unregistered component %q", compName)
	}

	var restored SnapshotPayload
	if snapshot != "" {
		var err error
		restored, err = e.codec.Open(snapshot, sess.principal)
		if err != nil {
			return err
		}
		if restored.ID != id || restored.Name != compName {
			return ErrInvalidSnapshot
		}
		if e.cfg.StateStore != nil {
			if loaded, ok, err := e.cfg.StateStore.Load(sess.ctx, id); err == nil && ok && loaded.Name == compName && loaded.Revision > restored.Revision {
				restored = loaded
				if sealed, sErr := e.codec.Seal(restored, sess.principal); sErr == nil {
					snapshot = sealed
				}
			}
		}
	} else if e.cfg.StateStore != nil {
		if loaded, ok, err := e.cfg.StateStore.Load(sess.ctx, id); err == nil && ok {
			restored = loaded
		}
	}

	comp := factory()
	rev := restored.Revision
	if rev == 0 {
		rev = 1
	}
	if err := restoreStateMap(comp, restored.State); err != nil {
		return err
	}
	if acc, ok := comp.(baseAccessor); ok {
		acc.liveBase().bindRuntime(e, sess, comp, id, rev, sess.principal, restored.Props, restored.Children)
	}
	if h, ok := comp.(Hydrater); ok {
		if err := h.Hydrate(sess.ctx); err != nil {
			return err
		}
	}

	// Subscribe declared component rooms if authorized
	var compRooms []string
	if rs, ok := comp.(RoomSubscriber); ok {
		for _, room := range rs.Rooms() {
			if e.authorizeRoom(sess.ctx, sess.principal, room) == nil {
				compRooms = append(compRooms, room)
				sess.mu.Lock()
				sess.rooms[room] = true
				sess.mu.Unlock()
			}
		}
	}

	sess.mu.Lock()
	_, already := sess.components[id]
	if !already && len(sess.components) >= e.cfg.MaxComponentsPerConnection {
		sess.mu.Unlock()
		return NewPublicError("Maximum components per connection exceeded.")
	}
	sess.components[id] = &mountedInstance{
		id:       id,
		name:     compName,
		comp:     comp,
		props:    restored.Props,
		rooms:    compRooms,
		revision: rev,
		lastSnap: snapshot,
	}
	sess.mu.Unlock()

	if !already {
		e.activeComps.Add(1)
	}
	return nil
}

func (e *Engine) executeSessionAction(sess *clientSession, env Envelope) []Envelope {
	start := time.Now()
	if cp := e.ChaosPolicy(); cp.Enabled {
		seqNum := e.chaosActionSeq.Add(1)
		if cp.ActionLatency > 0 {
			time.Sleep(cp.ActionLatency)
		}
		if cp.DropEveryNthAction > 0 && seqNum%cp.DropEveryNthAction == 0 {
			e.droppedFrames.Add(1)
			return nil
		}
		if cp.ForceConflictOnAction != "" && cp.ForceConflictOnAction == env.Action {
			e.conflictsTotal.Add(1)
			code, msg := SanitizeError(ErrRevisionConflict)
			return []Envelope{{
				Type:      "ack",
				ID:        env.ID,
				ActionID:  env.ActionID,
				RenderID:  env.RenderID,
				Status:    "error",
				ErrorCode: code,
				Error:     msg,
			}}
		}
	}
	scopeKey := e.DedupScopeKey(sess.principal, env.ID)
	if env.ActionID != "" {
		if cached, dup := e.LookupActionOutcome(sess.ctx, scopeKey, env.ActionID); dup {
			e.duplicateActions.Add(1)
			// Ensure the session's mounted instance is converged to at least cached.Revision
			sess.mu.RLock()
			inst := sess.components[env.ID]
			sess.mu.RUnlock()
			compName := env.Component
			if compName == "" && inst != nil {
				compName = inst.name
			}
			if compName != "" && (inst == nil || (cached.Snapshot != "" && inst.revision < cached.Revision)) {
				switch {
				case cached.Snapshot != "":
					_ = e.mountInSession(sess, env.ID, compName, cached.Snapshot)
				case env.Snapshot != "":
					_ = e.mountInSession(sess, env.ID, compName, env.Snapshot)
				default:
					_ = e.mountFreshInSession(sess, env.ID, compName)
				}
				sess.mu.RLock()
				inst = sess.components[env.ID]
				sess.mu.RUnlock()
			}
			rev := cached.Revision
			snap := cached.Snapshot
			htmlStr := cached.HTML
			if inst != nil {
				inst.mu.Lock()
				if inst.revision >= rev && inst.lastSnap != "" {
					rev = inst.revision
					snap = inst.lastSnap
					if inst.lastHTML != "" {
						htmlStr = inst.lastHTML
					}
				}
				needRefresh := htmlStr == "" || snap == "" || inst.revision < cached.Revision
				inst.mu.Unlock()
				if needRefresh {
					if patch, err := sess.refreshInstance(sess.ctx, inst); err == nil {
						rev = patch.Revision
						snap = patch.Snapshot
						htmlStr = patch.HTML
					}
				}
			}
			return []Envelope{{
				Type:     "ack",
				ID:       env.ID,
				ActionID: env.ActionID,
				RenderID: env.RenderID,
				Revision: rev,
				Sequence: cached.Sequence,
				Snapshot: snap,
				HTML:     htmlStr,
				Status:   "duplicate_ignored",
			}}
		}
	}

	sess.mu.RLock()
	inst, ok := sess.components[env.ID]
	sess.mu.RUnlock()
	if !ok && env.Snapshot != "" && env.Component != "" {
		if err := e.mountInSession(sess, env.ID, env.Component, env.Snapshot); err != nil {
			code, msg := SanitizeError(err)
			return []Envelope{{Type: "ack", ID: env.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
		}
		sess.mu.RLock()
		inst = sess.components[env.ID]
		sess.mu.RUnlock()
	}
	if inst == nil {
		return []Envelope{{
			Type:      "ack",
			ID:        env.ID,
			ActionID:  env.ActionID,
			Status:    "error",
			ErrorCode: "not_mounted",
			Error:     "Component is not mounted.",
		}}
	}

	inst.mu.Lock()
	var relays []ComponentRelay
	var pendingTasks []asyncTaskSpec
	var committedOutcome *ActionOutcome
	outEnvs, actionErr := func() ([]Envelope, error) {
		defer inst.mu.Unlock()

		// Optimistic concurrency conflict check when client supplies Revision > 0
		if env.Revision > 0 && inst.revision > 0 && env.Revision != inst.revision {
			if cr, hasResolver := inst.comp.(ConflictResolver); hasResolver {
				if cErr := cr.ResolveConflict(sess.ctx, env.Revision, inst.revision, env.Action, env.Params); cErr != nil {
					return nil, cErr
				}
			} else {
				return nil, NewConflictError("", env.Revision, inst.revision)
			}
		}

		var base *ComponentBase
		if acc, ok := inst.comp.(baseAccessor); ok {
			base = acc.liveBase()
			base.bindRuntime(e, sess, inst.comp, inst.id, inst.revision, sess.principal, inst.props, base.copyChildren())
			base.ClearErrors()
		}

		cleanParams, focusInvalid := cleanActionParams(env.Params)

		actionCtx := context.WithValue(sess.ctx, activeInstanceContextKey{}, inst)
		if env.ActionID != "" {
			actionCtx = ContextWithActionCommitInfo(actionCtx, ActionCommitInfo{
				ActionID:    env.ActionID,
				ScopeKey:    scopeKey,
				ComponentID: inst.id,
				Component:   inst.name,
				Action:      env.Action,
				Revision:    inst.revision + 1,
				Principal:   sess.principal,
			})
		}
		if authz, ok := inst.comp.(ActionAuthorizer); ok {
			if err := authz.AuthorizeAction(actionCtx, env.Action, cleanParams); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrUnauthorizedAction, err)
			}
		}

		callErr := invokeActionMethod(actionCtx, inst.comp, env.Action, cleanParams)
		var valErr *ValidationError
		isValErr := errors.As(callErr, &valErr)
		if callErr != nil && !isValErr {
			if e.hooks().OnError != nil && !errors.Is(callErr, ErrUnauthorizedAction) && !errors.Is(callErr, ErrRevisionConflict) {
				e.hooks().OnError("component_action:"+inst.name+"."+env.Action, callErr)
			}
			return nil, callErr
		}

		var effects SideEffects
		var errMap map[string]string
		if base != nil {
			effects = base.drainEffects()
			errMap = base.Errors().All()
			relays = effects.Relays
			pendingTasks = effects.Tasks
		}
		if isValErr && len(errMap) == 0 && len(valErr.Fields) > 0 {
			errMap = valErr.Fields
		}

		inst.revision++
		if base != nil {
			base.mu.Lock()
			base.revision = inst.revision
			base.mu.Unlock()
		}

		var wrapped HTML
		if !effects.SkipRender {
			rendered, rErr := inst.comp.Render(sess.ctx)
			if rErr != nil {
				return nil, rErr
			}
			if d, ok := inst.comp.(Dehydrater); ok {
				if dErr := d.Dehydrate(sess.ctx); dErr != nil {
					return nil, dErr
				}
			}
			var children map[string]string
			if base != nil {
				children = base.copyChildren()
			}
			snapPayload := SnapshotPayload{
				ID:       inst.id,
				Name:     inst.name,
				Revision: inst.revision,
				State:    extractStateMap(inst.comp),
				Props:    inst.props,
				Children: children,
			}
			snap, sErr := e.codec.Seal(snapPayload, sess.principal)
			if sErr != nil {
				return nil, sErr
			}
			inst.lastSnap = snap
			if e.cfg.StateStore != nil {
				_ = e.cfg.StateStore.Save(sess.ctx, inst.id, snapPayload, e.cfg.SessionIdleTTL)
			}
			wrapped = e.wrapComponentContainer(inst.name, inst.id, snap, inst.revision, rendered)
			if qp := e.QuotaPolicy(); qp.Enabled && qp.MaxPatchBytes > 0 && len(wrapped) > qp.MaxPatchBytes {
				return nil, ErrPayloadTooLarge
			}
			inst.lastHTML = string(wrapped)
		}

		seq := e.seqCounter.Add(1)
		e.actionsProcessed.Add(1)
		if e.flightRecorder != nil {
			e.flightRecorder.RecordAction(inst.id, inst.name, env.Action, env.ActionID, sess.principal, inst.revision, extractStateMap(inst.comp), inst.lastSnap, inst.lastHTML, time.Since(start))
		}
		if env.ActionID != "" && len(errMap) == 0 {
			outcome := ActionOutcome{
				ActionID:    env.ActionID,
				ScopeKey:    scopeKey,
				SessionID:   sess.principal.SessionID,
				UserID:      sess.principal.UserID,
				TenantID:    sess.principal.TenantID,
				ComponentID: inst.id,
				Component:   inst.name,
				Action:      env.Action,
				Revision:    inst.revision,
				Sequence:    seq,
				Snapshot:    inst.lastSnap,
				HTML:        string(wrapped),
				CreatedAt:   e.now(),
			}
			_ = e.RecordActionOutcome(sess.ctx, scopeKey, outcome)
			committedOutcome = &outcome
		}

		var results []Envelope
		if !effects.SkipRender {
			e.patchesSent.Add(1)
			patchEnv := Envelope{
				Type:         "patch",
				ID:           inst.id,
				Component:    inst.name,
				ActionID:     env.ActionID,
				RenderID:     env.RenderID,
				Revision:     inst.revision,
				Sequence:     seq,
				Snapshot:     inst.lastSnap,
				HTML:         string(wrapped),
				Targets:      effects.Targets,
				Errors:       errMap,
				FocusInvalid: focusInvalid && len(errMap) > 0,
			}
			if hasVisibleEffects(effects) {
				patchEnv.Effects = &effects
			}
			results = append(results, patchEnv)
		} else if hasVisibleEffects(effects) {
			results = append(results, Envelope{
				Type:     "ack",
				ID:       inst.id,
				ActionID: env.ActionID,
				RenderID: env.RenderID,
				Revision: inst.revision,
				Sequence: seq,
				Snapshot: inst.lastSnap,
				Status:   "ok",
				Effects:  &effects,
			})
			return results, nil
		}

		ackStatus := "ok"
		if len(errMap) > 0 {
			ackStatus = "validation_failed"
		}
		results = append(results, Envelope{
			Type:     "ack",
			ID:       inst.id,
			ActionID: env.ActionID,
			RenderID: env.RenderID,
			Revision: inst.revision,
			Sequence: seq,
			Snapshot: inst.lastSnap,
			Status:   ackStatus,
			Errors:   errMap,
		})
		return results, nil
	}()

	dur := time.Since(start)
	e.recordActionLatency(dur)
	if e.hooks().OnAction != nil {
		e.hooks().OnAction(inst.name, inst.id, env.Action, sess.principal, dur, actionErr)
	}

	if actionErr != nil {
		e.actionErrorsTotal.Add(1)
		code, msg := SanitizeError(actionErr)
		if errors.Is(actionErr, ErrRevisionConflict) {
			e.conflictsTotal.Add(1)
			e.resyncsTotal.Add(1)
			if patch, pErr := sess.refreshInstance(sess.ctx, inst); pErr == nil {
				patch.ActionID = env.ActionID
				patch.RenderID = env.RenderID
				if e.hooks().OnResync != nil {
					e.hooks().OnResync(sess.ctx, inst.id, inst.name, env.Revision, patch.Revision, "revision_conflict")
				}
				return []Envelope{
					patch,
					{
						Type:      "ack",
						ID:        env.ID,
						ActionID:  env.ActionID,
						RenderID:  env.RenderID,
						Revision:  patch.Revision,
						Snapshot:  patch.Snapshot,
						Status:    "error",
						ErrorCode: code,
						Error:     msg,
					},
				}
			}
		}
		return []Envelope{{
			Type:      "ack",
			ID:        env.ID,
			ActionID:  env.ActionID,
			RenderID:  env.RenderID,
			Status:    "error",
			ErrorCode: code,
			Error:     msg,
		}}
	}

	if committedOutcome != nil {
		if afterFn := e.afterActionCommit(); afterFn != nil {
			if !afterFn(sess.ctx, env, *committedOutcome) {
				if sess.ws != nil {
					_ = sess.ws.Close()
				}
				sess.closeSession("after_action_commit_drop")
				return nil
			}
		}
	}

	// Launch queued StartTask background goroutines strictly after inst.mu.Unlock()
	for _, tSpec := range pendingTasks {
		_ = sess.startComponentTask(inst.id, tSpec.name, tSpec.fn)
	}

	// Process component-to-component EmitTo relays within the same session
	for _, relay := range relays {
		relayEnvs := e.executeSessionAction(sess, Envelope{
			Type:   "action",
			ID:     relay.TargetID,
			Action: relay.Action,
			Params: relay.Params,
		})
		outEnvs = append(outEnvs, relayEnvs...)
	}

	return outEnvs
}

// --- Server-Sent Events (SSE) Push Transport ---

type sseReplayEntry struct {
	id   uint64
	room string
	uid  string
	sid  string
	env  Envelope
}

type sseReplayRing struct {
	mu      sync.Mutex
	entries []sseReplayEntry
	cursor  int
}

func newSSEReplayRing(size int) *sseReplayRing {
	return &sseReplayRing{entries: make([]sseReplayEntry, size)}
}

func (r *sseReplayRing) append(entry sseReplayEntry) {
	r.mu.Lock()
	r.entries[r.cursor] = entry
	r.cursor = (r.cursor + 1) % len(r.entries)
	r.mu.Unlock()
}

func (r *sseReplayRing) since(lastID uint64, p Principal, rooms map[string]bool) []sseReplayEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []sseReplayEntry
	for i := 0; i < len(r.entries); i++ {
		idx := (r.cursor + i) % len(r.entries)
		e := r.entries[idx]
		if e.id <= lastID || e.id == 0 {
			continue
		}
		if e.room != "" && !rooms[e.room] {
			continue
		}
		if e.uid != "" && e.uid != p.UserID {
			continue
		}
		if e.sid != "" && e.sid != p.SessionID {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (e *Engine) handleSSE(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !ValidateOrigin(r, e.cfg.AllowedOrigins) {
		e.recordSecurityReject("sse_origin", ErrOriginRejected, r)
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	p := e.ResolvePrincipal(w, r)
	if err := e.validatePrincipalSession(r.Context(), p); err != nil {
		e.sessionExpiredTotal.Add(1)
		e.recordSecurityReject("sse_session_expired", err, r)
		code, msg := SanitizeError(ErrSessionExpired)
		writeJSONEnvelope(w, http.StatusUnauthorized, Envelope{
			Version:   ProtocolVersion,
			Type:      "ack",
			Status:    "error",
			ErrorCode: code,
			Error:     msg,
		})
		return
	}

	sess, err := e.newClientSession("sse", p, nil)
	if err != nil {
		http.Error(w, "server busy", http.StatusServiceUnavailable)
		return
	}
	defer sess.closeSession("sse_closed")

	revokeCh := make(chan Envelope, 1)
	revokeFlushed := make(chan struct{})
	var revokeFlushOnce sync.Once
	markRevokeFlushed := func() {
		revokeFlushOnce.Do(func() {
			close(revokeFlushed)
		})
	}
	defer markRevokeFlushed()

	sess.mu.Lock()
	sess.onRevoke = func(expiredEnv Envelope) {
		select {
		case revokeCh <- expiredEnv:
		default:
		}
		select {
		case <-revokeFlushed:
		case <-r.Context().Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
	sess.mu.Unlock()

	// Authorize requested room query subscriptions
	for _, rm := range strings.Split(r.URL.Query().Get("rooms"), ",") {
		rm = strings.TrimSpace(rm)
		if rm != "" && e.authorizeRoom(r.Context(), p, rm) == nil {
			sess.mu.Lock()
			sess.rooms[rm] = true
			sess.mu.Unlock()
		}
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, ": connected %s\n\n", sess.id)
	flusher.Flush()

	writeSSESessionExpired := func(expiredEnv Envelope) {
		b, mErr := json.Marshal(expiredEnv)
		if mErr == nil {
			_, _ = fmt.Fprintf(w, "event: session_expired\ndata: %s\n\n", string(b))
			flusher.Flush()
		}
		markRevokeFlushed()
	}

	// Replay missed events if Last-Event-ID is supplied
	if lastStr := strings.TrimSpace(r.Header.Get("Last-Event-ID")); lastStr != "" {
		var lastID uint64
		_, _ = fmt.Sscanf(lastStr, "%d", &lastID)
		if lastID > 0 {
			sess.mu.RLock()
			roomsCopy := make(map[string]bool, len(sess.rooms))
			for k, v := range sess.rooms {
				roomsCopy[k] = v
			}
			sess.mu.RUnlock()
			for _, missed := range e.sseReplay.since(lastID, p, roomsCopy) {
				b, _ := json.Marshal(missed.env)
				_, _ = fmt.Fprintf(w, "id: %d\nevent: live\ndata: %s\n\n", missed.id, string(b))
			}
			flusher.Flush()
		}
	}

	ticker := time.NewTicker(e.cfg.HeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case expiredEnv := <-revokeCh:
			writeSSESessionExpired(expiredEnv)
			return
		case <-sess.closedCh:
			select {
			case expiredEnv := <-revokeCh:
				writeSSESessionExpired(expiredEnv)
			default:
			}
			return
		case env := <-sess.sendCh:
			b, err := json.Marshal(env)
			if err != nil {
				continue
			}
			id := env.Sequence
			if id == 0 {
				id = e.seqCounter.Add(1)
			}
			if _, err := fmt.Fprintf(w, "id: %d\nevent: live\ndata: %s\n\n", id, string(b)); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if err := e.validatePrincipalSession(r.Context(), p); err != nil {
				e.sessionExpiredTotal.Add(1)
				e.recordSecurityReject("sse_session_expired", err, r)
				code, msg := SanitizeError(ErrSessionExpired)
				writeSSESessionExpired(Envelope{
					Version:   ProtocolVersion,
					Type:      "event",
					Event:     "session_expired",
					Status:    "error",
					ErrorCode: code,
					Error:     msg,
				})
				sess.closeSessionWithCode(4401, "session_expired")
				return
			}
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// --- HTTP JSON Action & Non-JavaScript Progressive Enhancement Form Fallback ---

func (e *Engine) handleHTTPAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !ValidateOrigin(r, e.cfg.AllowedOrigins) {
		e.recordSecurityReject("http_action_origin", ErrOriginRejected, r)
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}

	p := e.ResolvePrincipal(w, r)
	allowed, _ := e.limiter.Allow(p.SessionID, e.now())
	if !allowed {
		e.rateLimitedCount.Add(1)
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, e.cfg.MaxMessageBytes)
	ct := strings.ToLower(r.Header.Get("Content-Type"))

	if strings.Contains(ct, "application/json") {
		var env Envelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeJSONEnvelope(w, http.StatusRequestEntityTooLarge, Envelope{
					Version: ProtocolVersion, Type: "ack", Status: "error", ErrorCode: "payload_too_large", Error: "Payload exceeds limit.",
				})
				return
			}
			writeJSONEnvelope(w, http.StatusBadRequest, Envelope{
				Version: ProtocolVersion, Type: "ack", Status: "error", ErrorCode: "malformed_json", Error: "Invalid JSON body.",
			})
			return
		}
		if !e.verifyRequestCSRF(r, p, env.CSRF) {
			e.recordSecurityReject("http_action_csrf", ErrCSRFRejected, r)
			code, msg := SanitizeError(ErrCSRFRejected)
			writeJSONEnvelope(w, http.StatusForbidden, Envelope{
				Version: ProtocolVersion, Type: "ack", ID: env.ID, Status: "error", ErrorCode: code, Error: msg,
			})
			return
		}
		out := e.executeStatelessHTTPAction(r.Context(), p, env)
		if len(out) == 0 {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, hErr := hj.Hijack(); hErr == nil {
					_ = conn.Close()
					return
				}
			}
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(out)
		return
	}

	// Standard HTML <form> Progressive Enhancement Fallback (works with JavaScript disabled!)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form submission", http.StatusBadRequest)
		return
	}
	csrfTok := r.FormValue("_live_csrf")
	if csrfTok == "" {
		csrfTok = r.FormValue("_csrf")
	}
	if !e.verifyRequestCSRF(r, p, csrfTok) {
		e.recordSecurityReject("form_fallback_csrf", ErrCSRFRejected, r)
		http.Error(w, "CSRF verification failed", http.StatusForbidden)
		return
	}

	compName := r.FormValue("_live_component")
	compID := r.FormValue("_live_id")
	actionName := r.FormValue("_live_action")
	snapshot := r.FormValue("_live_snapshot")
	returnTo := r.FormValue("_return_to")

	params := make(map[string]any, len(r.PostForm))
	for k, vals := range r.PostForm {
		if strings.HasPrefix(k, "_live_") || k == "_csrf" || k == "_return_to" {
			continue
		}
		if len(vals) == 1 {
			params[k] = vals[0]
		} else {
			params[k] = vals
		}
	}

	envs := e.executeStatelessHTTPAction(r.Context(), p, Envelope{
		Type:      "action",
		ID:        compID,
		Component: compName,
		Action:    actionName,
		Snapshot:  snapshot,
		Params:    params,
	})

	var patchEnv *Envelope
	var ackEnv *Envelope
	for i := range envs {
		switch envs[i].Type {
		case "patch":
			patchEnv = &envs[i]
		case "ack":
			ackEnv = &envs[i]
		}
	}
	if ackEnv != nil && ackEnv.Status == "error" {
		http.Error(w, ackEnv.Error, http.StatusForbidden)
		return
	}

	hasValidationErrors := patchEnv != nil && len(patchEnv.Errors) > 0
	if !hasValidationErrors && returnTo != "" && strings.HasPrefix(returnTo, "/") && !strings.HasPrefix(returnTo, "//") {
		if patchEnv != nil && patchEnv.Effects != nil && patchEnv.Effects.NavigateURL != "" {
			http.Redirect(w, r, patchEnv.Effects.NavigateURL, http.StatusSeeOther)
			return
		}
	}

	status := http.StatusOK
	if hasValidationErrors {
		status = http.StatusUnprocessableEntity
	}
	var frag HTML
	if patchEnv != nil {
		frag = HTML(patchEnv.HTML)
	}
	if e.cfg.FallbackPageRenderer != nil {
		_ = e.cfg.FallbackPageRenderer(w, r, frag, status)
		return
	}
	WriteStandalonePage(w, r, e, compName, frag, status)
}

func (e *Engine) executeStatelessHTTPAction(ctx context.Context, p Principal, env Envelope) []Envelope {
	start := time.Now()
	ctx = ContextWithPrincipal(ctx, p)

	if err := e.validatePrincipalSession(ctx, p); err != nil {
		e.sessionExpiredTotal.Add(1)
		code, msg := SanitizeError(ErrSessionExpired)
		return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: env.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
	}

	if !e.allowActionByPolicy(p.SessionID, env.ID, env.Action, e.now()) {
		e.rateLimitedCount.Add(1)
		code, msg := SanitizeError(ErrRateLimited)
		return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: env.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
	}

	scopeKey := e.DedupScopeKey(p, env.ID)
	if env.ActionID != "" {
		if cached, dup := e.LookupActionOutcome(ctx, scopeKey, env.ActionID); dup {
			e.duplicateActions.Add(1)
			return []Envelope{{
				Version:  ProtocolVersion,
				Type:     "ack",
				ID:       env.ID,
				ActionID: env.ActionID,
				Revision: cached.Revision,
				Sequence: cached.Sequence,
				Snapshot: cached.Snapshot,
				HTML:     cached.HTML,
				Status:   "duplicate_ignored",
			}}
		}
	}

	var snap SnapshotPayload
	if strings.TrimSpace(env.Snapshot) != "" {
		var err error
		snap, err = e.codec.Open(env.Snapshot, p)
		if err != nil {
			code, msg := SanitizeError(err)
			return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: env.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
		}
		if (env.ID != "" && snap.ID != env.ID) || (env.Component != "" && snap.Name != env.Component) {
			code, msg := SanitizeError(ErrInvalidSnapshot)
			return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: env.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
		}
		if e.cfg.StateStore != nil {
			if loaded, ok, lErr := e.cfg.StateStore.Load(ctx, snap.ID); lErr == nil && ok && loaded.Name == snap.Name && loaded.Revision > snap.Revision {
				snap = loaded
			}
		}
	} else if e.cfg.StateStore != nil && strings.TrimSpace(env.ID) != "" {
		loaded, ok, lErr := e.cfg.StateStore.Load(ctx, strings.TrimSpace(env.ID))
		if lErr != nil || !ok || (env.Component != "" && loaded.Name != env.Component) {
			code, msg := SanitizeError(ErrInvalidSnapshot)
			return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: env.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
		}
		snap = loaded
	} else {
		code, msg := SanitizeError(ErrInvalidSnapshot)
		return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: env.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
	}

	factory, ok := e.lookupFactory(snap.Name)
	if !ok {
		return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: snap.ID, ActionID: env.ActionID, Status: "error", ErrorCode: "unregistered", Error: "Unknown component."}}
	}

	comp := factory()
	if err := restoreStateMap(comp, snap.State); err != nil {
		code, msg := SanitizeError(err)
		return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: snap.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
	}

	var base *ComponentBase
	if acc, ok := comp.(baseAccessor); ok {
		base = acc.liveBase()
		base.bindRuntime(e, nil, comp, snap.ID, snap.Revision, p, snap.Props, snap.Children)
	}
	if h, ok := comp.(Hydrater); ok {
		if err := h.Hydrate(ctx); err != nil {
			code, msg := SanitizeError(err)
			return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: snap.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
		}
	}

	cleanParams, focusInvalid := cleanActionParams(env.Params)

	stateRevision := snap.Revision
	if base != nil && base.Revision() > stateRevision {
		stateRevision = base.Revision()
	}
	if env.Revision > 0 && stateRevision > 0 && env.Revision != stateRevision {
		var conflictErr error
		if cr, hasResolver := comp.(ConflictResolver); hasResolver {
			conflictErr = cr.ResolveConflict(ctx, env.Revision, stateRevision, env.Action, env.Params)
		} else {
			conflictErr = NewConflictError("", env.Revision, stateRevision)
		}
		if conflictErr != nil {
			e.actionErrorsTotal.Add(1)
			if e.hooks().OnAction != nil {
				e.hooks().OnAction(snap.Name, snap.ID, env.Action, p, time.Since(start), conflictErr)
			}
			if errors.Is(conflictErr, ErrRevisionConflict) {
				return e.buildStatelessConflictResync(ctx, p, factory, snap, stateRevision, env, conflictErr)
			}
			code, msg := SanitizeError(conflictErr)
			return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: snap.ID, ActionID: env.ActionID, RenderID: env.RenderID, Status: "error", ErrorCode: code, Error: msg}}
		}
	}

	if env.ActionID != "" {
		ctx = ContextWithActionCommitInfo(ctx, ActionCommitInfo{
			ActionID:    env.ActionID,
			ScopeKey:    scopeKey,
			ComponentID: snap.ID,
			Component:   snap.Name,
			Action:      env.Action,
			Revision:    stateRevision + 1,
			Principal:   p,
		})
	}

	if authz, ok := comp.(ActionAuthorizer); ok {
		if err := authz.AuthorizeAction(ctx, env.Action, cleanParams); err != nil {
			authErr := fmt.Errorf("%w: %v", ErrUnauthorizedAction, err)
			e.actionErrorsTotal.Add(1)
			if e.hooks().OnAction != nil {
				e.hooks().OnAction(snap.Name, snap.ID, env.Action, p, time.Since(start), authErr)
			}
			code, msg := SanitizeError(authErr)
			return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: snap.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
		}
	}

	callErr := invokeActionMethod(ctx, comp, env.Action, cleanParams)
	var valErr *ValidationError
	isValErr := errors.As(callErr, &valErr)
	if callErr != nil && !isValErr {
		e.actionErrorsTotal.Add(1)
		if e.hooks().OnAction != nil {
			e.hooks().OnAction(snap.Name, snap.ID, env.Action, p, time.Since(start), callErr)
		}
		if errors.Is(callErr, ErrRevisionConflict) {
			return e.buildStatelessConflictResync(ctx, p, factory, snap, stateRevision, env, callErr)
		}
		code, msg := SanitizeError(callErr)
		return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: snap.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
	}

	var effects SideEffects
	var errMap map[string]string
	if base != nil {
		effects = base.drainEffects()
		errMap = base.Errors().All()
	}
	if isValErr && len(errMap) == 0 && len(valErr.Fields) > 0 {
		errMap = valErr.Fields
	}

	nextRev := stateRevision + 1
	if base != nil {
		base.mu.Lock()
		base.revision = nextRev
		base.mu.Unlock()
	}

	rendered, err := comp.Render(ctx)
	if err != nil {
		code, msg := SanitizeError(err)
		return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: snap.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
	}
	if d, ok := comp.(Dehydrater); ok {
		_ = d.Dehydrate(ctx)
	}

	var children map[string]string
	if base != nil {
		children = base.copyChildren()
	}
	nextPayload := SnapshotPayload{
		ID:       snap.ID,
		Name:     snap.Name,
		Revision: nextRev,
		State:    extractStateMap(comp),
		Props:    snap.Props,
		Children: children,
	}
	nextSnap, err := e.codec.Seal(nextPayload, p)
	if err != nil {
		code, msg := SanitizeError(err)
		return []Envelope{{Version: ProtocolVersion, Type: "ack", ID: snap.ID, ActionID: env.ActionID, Status: "error", ErrorCode: code, Error: msg}}
	}
	if e.cfg.StateStore != nil && len(errMap) == 0 {
		_ = e.cfg.StateStore.Save(ctx, snap.ID, nextPayload, e.cfg.SessionIdleTTL)
	}

	seq := e.seqCounter.Add(1)
	e.actionsProcessed.Add(1)
	e.patchesSent.Add(1)
	dur := time.Since(start)
	e.recordActionLatency(dur)

	wrapped := e.wrapComponentContainer(snap.Name, snap.ID, nextSnap, nextRev, rendered)
	if e.flightRecorder != nil {
		e.flightRecorder.RecordAction(snap.ID, snap.Name, env.Action, env.ActionID, p, nextRev, extractStateMap(comp), nextSnap, string(wrapped), dur)
	}
	var committedOutcome *ActionOutcome
	if env.ActionID != "" && len(errMap) == 0 {
		outcome := ActionOutcome{
			ActionID:    env.ActionID,
			ScopeKey:    scopeKey,
			SessionID:   p.SessionID,
			UserID:      p.UserID,
			TenantID:    p.TenantID,
			ComponentID: snap.ID,
			Component:   snap.Name,
			Action:      env.Action,
			Revision:    nextRev,
			Sequence:    seq,
			Snapshot:    nextSnap,
			HTML:        string(wrapped),
			CreatedAt:   e.now(),
		}
		_ = e.RecordActionOutcome(ctx, scopeKey, outcome)
		committedOutcome = &outcome
	}
	if e.hooks().OnAction != nil {
		e.hooks().OnAction(snap.Name, snap.ID, env.Action, p, dur, callErr)
	}
	if committedOutcome != nil {
		if afterFn := e.afterActionCommit(); afterFn != nil {
			if !afterFn(ctx, env, *committedOutcome) {
				return nil
			}
		}
	}
	patch := Envelope{
		Version:      ProtocolVersion,
		Type:         "patch",
		ID:           snap.ID,
		Component:    snap.Name,
		ActionID:     env.ActionID,
		RenderID:     env.RenderID,
		Revision:     nextRev,
		Sequence:     seq,
		Snapshot:     nextSnap,
		HTML:         string(wrapped),
		Targets:      effects.Targets,
		Errors:       errMap,
		FocusInvalid: focusInvalid && len(errMap) > 0,
	}
	if hasVisibleEffects(effects) {
		patch.Effects = &effects
	}
	ackStatus := "ok"
	if len(errMap) > 0 {
		ackStatus = "validation_failed"
	}
	ack := Envelope{
		Version:  ProtocolVersion,
		Type:     "ack",
		ID:       snap.ID,
		ActionID: env.ActionID,
		RenderID: env.RenderID,
		Revision: nextRev,
		Sequence: seq,
		Snapshot: nextSnap,
		HTML:     string(wrapped),
		Status:   ackStatus,
		Errors:   errMap,
	}
	return []Envelope{patch, ack}
}

func (e *Engine) buildStatelessConflictResync(ctx context.Context, p Principal, factory Factory, snap SnapshotPayload, authoritativeRev uint64, env Envelope, conflictErr error) []Envelope {
	e.conflictsTotal.Add(1)
	e.resyncsTotal.Add(1)
	code, msg := SanitizeError(conflictErr)

	freshComp := factory()
	_ = restoreStateMap(freshComp, snap.State)
	resyncRev := authoritativeRev
	if resyncRev == 0 {
		resyncRev = 1
	}
	var freshBase *ComponentBase
	if acc, ok := freshComp.(baseAccessor); ok {
		freshBase = acc.liveBase()
		freshBase.bindRuntime(e, nil, freshComp, snap.ID, resyncRev, p, snap.Props, snap.Children)
	}
	if h, ok := freshComp.(Hydrater); ok {
		_ = h.Hydrate(ctx)
	}
	if freshBase != nil && freshBase.Revision() > resyncRev {
		resyncRev = freshBase.Revision()
	}

	rendered, rErr := freshComp.Render(ctx)
	if rErr != nil {
		return []Envelope{{
			Version:   ProtocolVersion,
			Type:      "ack",
			ID:        snap.ID,
			ActionID:  env.ActionID,
			RenderID:  env.RenderID,
			Revision:  resyncRev,
			Status:    "error",
			ErrorCode: code,
			Error:     msg,
		}}
	}
	if d, ok := freshComp.(Dehydrater); ok {
		_ = d.Dehydrate(ctx)
	}
	var children map[string]string
	if freshBase != nil {
		children = freshBase.copyChildren()
	}
	resyncPayload := SnapshotPayload{
		ID:       snap.ID,
		Name:     snap.Name,
		Revision: resyncRev,
		State:    extractStateMap(freshComp),
		Props:    snap.Props,
		Children: children,
	}
	resyncSnap, sErr := e.codec.Seal(resyncPayload, p)
	if sErr != nil {
		return []Envelope{{
			Version:   ProtocolVersion,
			Type:      "ack",
			ID:        snap.ID,
			ActionID:  env.ActionID,
			RenderID:  env.RenderID,
			Revision:  resyncRev,
			Status:    "error",
			ErrorCode: code,
			Error:     msg,
		}}
	}
	wrapped := e.wrapComponentContainer(snap.Name, snap.ID, resyncSnap, resyncRev, rendered)
	seq := e.seqCounter.Add(1)
	e.patchesSent.Add(1)
	if e.hooks().OnResync != nil {
		e.hooks().OnResync(ctx, snap.ID, snap.Name, env.Revision, resyncRev, "revision_conflict")
	}
	patchEnv := Envelope{
		Version:   ProtocolVersion,
		Type:      "patch",
		ID:        snap.ID,
		Component: snap.Name,
		ActionID:  env.ActionID,
		RenderID:  env.RenderID,
		Revision:  resyncRev,
		Sequence:  seq,
		Snapshot:  resyncSnap,
		HTML:      string(wrapped),
	}
	ackEnv := Envelope{
		Version:   ProtocolVersion,
		Type:      "ack",
		ID:        snap.ID,
		ActionID:  env.ActionID,
		RenderID:  env.RenderID,
		Revision:  resyncRev,
		Sequence:  seq,
		Snapshot:  resyncSnap,
		HTML:      string(wrapped),
		Status:    "error",
		ErrorCode: code,
		Error:     msg,
	}
	return []Envelope{patchEnv, ackEnv}
}

func (e *Engine) handleHTTPUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !ValidateOrigin(r, e.cfg.AllowedOrigins) {
		e.recordSecurityReject("upload_origin", ErrOriginRejected, r)
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	p := e.ResolvePrincipal(w, r)
	if !e.verifyRequestCSRF(r, p, "") {
		e.recordSecurityReject("upload_csrf", ErrCSRFRejected, r)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "CSRF verification failed."})
		return
	}
	allowed, _ := e.limiter.Allow(p.SessionID, e.now())
	if !allowed {
		e.rateLimitedCount.Add(1)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Too many upload requests."})
		return
	}

	maxTotal := e.uploads.maxFileSize*int64(e.uploads.maxFiles) + (64 << 10)
	r.Body = http.MaxBytesReader(w, r.Body, maxTotal)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Uploaded file exceeds size limit."})
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	headers := r.MultipartForm.File["files"]
	if len(headers) == 0 {
		for _, fhList := range r.MultipartForm.File {
			headers = append(headers, fhList...)
		}
	}

	uploaded := make([]UploadedFile, 0, len(headers))
	for _, fh := range headers {
		uf, err := e.uploads.IngestMultipartFile(p.SessionID, fh, e.cfg.SessionIdleTTL, e.now())
		if err != nil {
			_, msg := SanitizeError(err)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
			return
		}
		uploaded = append(uploaded, uf)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "files": uploaded})
}

// --- Scoped Broadcasting & Multi-Client Synchronization ---

// BroadcastRoom pushes a scoped real-time event to every authorized connection subscribed to room.
func (e *Engine) BroadcastRoom(ctx context.Context, room, event string, payload any) int {
	seq := e.seqCounter.Add(1)
	env := Envelope{
		Version:  ProtocolVersion,
		Type:     "event",
		Room:     room,
		Event:    event,
		Payload:  payload,
		Sequence: seq,
	}
	e.sseReplay.append(sseReplayEntry{id: seq, room: room, env: env})
	sent := e.broadcastRoomEnvelope(room, env)
	e.publishDistributed(ctx, "room:"+room, env)
	return sent
}

func (e *Engine) broadcastRoomEnvelope(room string, env Envelope) int {
	if env.Sequence == 0 {
		env.Sequence = e.seqCounter.Add(1)
	}
	e.sessMu.RLock()
	targets := make([]*clientSession, 0)
	for _, s := range e.sessions {
		s.mu.RLock()
		inRoom := s.rooms[room]
		s.mu.RUnlock()
		if inRoom {
			targets = append(targets, s)
		}
	}
	e.sessMu.RUnlock()

	sent := 0
	for _, s := range targets {
		if s.enqueue(env) {
			sent++
		}
	}
	e.broadcastsSent.Add(1)
	if e.hooks().OnBroadcast != nil {
		e.hooks().OnBroadcast("room", room, sent)
	}
	return sent
}

// BroadcastUser pushes a scoped event exclusively to connections authenticated as userID.
func (e *Engine) BroadcastUser(ctx context.Context, userID, event string, payload any) int {
	if userID == "" {
		return 0
	}
	seq := e.seqCounter.Add(1)
	env := Envelope{
		Version:  ProtocolVersion,
		Type:     "event",
		Event:    event,
		Payload:  payload,
		Sequence: seq,
	}
	e.sseReplay.append(sseReplayEntry{id: seq, uid: userID, env: env})

	e.sessMu.RLock()
	var targets []*clientSession
	for _, s := range e.sessions {
		if s.principal.UserID == userID {
			targets = append(targets, s)
		}
	}
	e.sessMu.RUnlock()

	sent := 0
	for _, s := range targets {
		if s.enqueue(env) {
			sent++
		}
	}
	e.broadcastsSent.Add(1)
	if e.hooks().OnBroadcast != nil {
		e.hooks().OnBroadcast("user", userID, sent)
	}
	e.publishDistributed(ctx, "user:"+userID, env)
	return sent
}

// BroadcastSession pushes an event across all browser tabs sharing sessionID.
func (e *Engine) BroadcastSession(ctx context.Context, sessionID, event string, payload any) int {
	if sessionID == "" {
		return 0
	}
	seq := e.seqCounter.Add(1)
	env := Envelope{
		Version:  ProtocolVersion,
		Type:     "event",
		Event:    event,
		Payload:  payload,
		Sequence: seq,
	}
	e.sseReplay.append(sseReplayEntry{id: seq, sid: sessionID, env: env})

	e.sessMu.RLock()
	var targets []*clientSession
	for _, s := range e.sessions {
		if s.principal.SessionID == sessionID {
			targets = append(targets, s)
		}
	}
	e.sessMu.RUnlock()

	sent := 0
	for _, s := range targets {
		if s.enqueue(env) {
			sent++
		}
	}
	e.broadcastsSent.Add(1)
	return sent
}

// BroadcastComponentRefresh re-renders every active instance of componentName (or all components if "")
// and pushes personalized, context-sealed DOM patches to each connected client.
// If called from within an active component action, the caller instance is skipped because its own
// action turn will emit its updated patch upon completion.
func (e *Engine) BroadcastComponentRefresh(ctx context.Context, componentName string) int {
	var callerInst *mountedInstance
	if ctx != nil {
		callerInst, _ = ctx.Value(activeInstanceContextKey{}).(*mountedInstance)
	}
	e.sessMu.RLock()
	sessions := make([]*clientSession, 0, len(e.sessions))
	for _, s := range e.sessions {
		sessions = append(sessions, s)
	}
	e.sessMu.RUnlock()

	sent := 0
	for _, s := range sessions {
		s.mu.RLock()
		var matches []*mountedInstance
		for _, inst := range s.components {
			if inst == callerInst {
				continue
			}
			if componentName == "" || inst.name == componentName {
				matches = append(matches, inst)
			}
		}
		s.mu.RUnlock()

		for _, inst := range matches {
			if patch, err := s.refreshInstance(ctx, inst); err == nil {
				if s.enqueue(patch) {
					sent++
				}
			}
		}
	}
	e.broadcastsSent.Add(1)
	if e.hooks().OnBroadcast != nil {
		e.hooks().OnBroadcast("component_refresh", componentName, sent)
	}
	if e.cfg.PubSub != nil {
		e.publishDistributed(ctx, "refresh:"+componentName, Envelope{Type: "refresh", Component: componentName})
	}
	return sent
}

// BroadcastRoomRefresh re-renders every component of componentName inside sessions subscribed to room.
// If called from within an active component action, the caller instance is skipped to avoid
// redundant double-rendering and re-entrant locking.
func (e *Engine) BroadcastRoomRefresh(ctx context.Context, room, componentName string) int {
	var callerInst *mountedInstance
	if ctx != nil {
		callerInst, _ = ctx.Value(activeInstanceContextKey{}).(*mountedInstance)
	}
	e.sessMu.RLock()
	var sessions []*clientSession
	for _, s := range e.sessions {
		s.mu.RLock()
		inRoom := s.rooms[room]
		s.mu.RUnlock()
		if inRoom {
			sessions = append(sessions, s)
		}
	}
	e.sessMu.RUnlock()

	sent := 0
	for _, s := range sessions {
		s.mu.RLock()
		var matches []*mountedInstance
		for _, inst := range s.components {
			if inst == callerInst {
				continue
			}
			if componentName == "" || inst.name == componentName {
				matches = append(matches, inst)
			}
		}
		s.mu.RUnlock()
		for _, inst := range matches {
			if patch, err := s.refreshInstance(ctx, inst); err == nil {
				if s.enqueue(patch) {
					sent++
				}
			}
		}
	}
	e.broadcastsSent.Add(1)
	if e.cfg.PubSub != nil {
		e.publishDistributed(ctx, "room_refresh:"+room, Envelope{Type: "refresh", Room: room, Component: componentName})
	}
	return sent
}

func (e *Engine) publishDistributed(ctx context.Context, topic string, env Envelope) {
	if e.cfg.PubSub == nil {
		return
	}
	b, err := json.Marshal(env)
	if err == nil {
		_ = e.cfg.PubSub.Publish(ctx, topic, b)
	}
}

func (e *Engine) handlePubSubMessage(topic string, payload []byte) {
	var env Envelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return
	}
	switch {
	case strings.HasPrefix(topic, "room:"):
		e.broadcastRoomEnvelope(strings.TrimPrefix(topic, "room:"), env)
	case strings.HasPrefix(topic, "user:"):
		uid := strings.TrimPrefix(topic, "user:")
		e.sessMu.RLock()
		for _, s := range e.sessions {
			if s.principal.UserID == uid {
				s.enqueue(env)
			}
		}
		e.sessMu.RUnlock()
	case strings.HasPrefix(topic, "room_refresh:"):
		room := strings.TrimPrefix(topic, "room_refresh:")
		e.sessMu.RLock()
		var sessions []*clientSession
		for _, s := range e.sessions {
			s.mu.RLock()
			inRoom := s.rooms[room]
			s.mu.RUnlock()
			if inRoom {
				sessions = append(sessions, s)
			}
		}
		e.sessMu.RUnlock()
		for _, s := range sessions {
			s.mu.RLock()
			var matches []*mountedInstance
			for _, inst := range s.components {
				if env.Component == "" || inst.name == env.Component {
					matches = append(matches, inst)
				}
			}
			s.mu.RUnlock()
			for _, inst := range matches {
				if patch, err := s.refreshInstance(context.Background(), inst); err == nil {
					s.enqueue(patch)
				}
			}
		}
	case strings.HasPrefix(topic, "refresh:"):
		compName := strings.TrimPrefix(topic, "refresh:")
		e.sessMu.RLock()
		sessions := make([]*clientSession, 0, len(e.sessions))
		for _, s := range e.sessions {
			sessions = append(sessions, s)
		}
		e.sessMu.RUnlock()
		for _, s := range sessions {
			s.mu.RLock()
			var matches []*mountedInstance
			for _, inst := range s.components {
				if compName == "" || inst.name == compName {
					matches = append(matches, inst)
				}
			}
			s.mu.RUnlock()
			for _, inst := range matches {
				if patch, err := s.refreshInstance(context.Background(), inst); err == nil {
					s.enqueue(patch)
				}
			}
		}
	}
}

func (e *Engine) authorizeRoom(ctx context.Context, p Principal, room string) error {
	if e.cfg.RoomAuthorizer != nil {
		if err := e.cfg.RoomAuthorizer(ctx, p, room); err != nil {
			return fmt.Errorf("%w: %v", ErrUnauthorizedRoom, err)
		}
		return nil
	}
	if strings.HasPrefix(room, "public:") {
		return nil
	}
	if strings.HasPrefix(room, "user:") && p.UserID != "" && room == "user:"+p.UserID {
		return nil
	}
	if strings.HasPrefix(room, "session:") && p.SessionID != "" && room == "session:"+p.SessionID {
		return nil
	}
	return ErrUnauthorizedRoom
}

const maxHTTPDedupScopes = 4096

type dedupScopeEntry struct {
	ring     *IdempotencyRing
	lastUsed time.Time
}

func (e *Engine) sweepHTTPDedup(now time.Time) {
	if e.cfg.IdempotencyWindow <= 0 {
		return
	}
	e.dedupMu.Lock()
	defer e.dedupMu.Unlock()
	for k, entry := range e.httpDedup {
		if now.Sub(entry.lastUsed) > e.cfg.IdempotencyWindow {
			delete(e.httpDedup, k)
		}
	}
}

func (e *Engine) sessionDedupRing(scopeKey string) *IdempotencyRing {
	now := e.now()
	e.dedupMu.Lock()
	defer e.dedupMu.Unlock()
	if entry, ok := e.httpDedup[scopeKey]; ok {
		entry.lastUsed = now
		return entry.ring
	}
	if len(e.httpDedup) >= maxHTTPDedupScopes {
		// 1. Evict scopes older than IdempotencyWindow first so active scopes remain intact.
		if e.cfg.IdempotencyWindow > 0 {
			for k, entry := range e.httpDedup {
				if now.Sub(entry.lastUsed) > e.cfg.IdempotencyWindow {
					delete(e.httpDedup, k)
				}
			}
		}
		// 2. If still at capacity, evict only the oldest-touched scope entries (up to 64) rather than wiping the map.
		targetCap := maxHTTPDedupScopes - 64
		for len(e.httpDedup) > targetCap {
			var oldestKey string
			var oldestTime time.Time
			first := true
			for k, entry := range e.httpDedup {
				if first || entry.lastUsed.Before(oldestTime) {
					oldestKey = k
					oldestTime = entry.lastUsed
					first = false
				}
			}
			if first {
				break
			}
			delete(e.httpDedup, oldestKey)
		}
	}
	ring := NewIdempotencyRing(e.cfg.IdempotencyCapacity)
	e.httpDedup[scopeKey] = &dedupScopeEntry{
		ring:     ring,
		lastUsed: now,
	}
	return ring
}

func (e *Engine) recordSecurityReject(reason string, err error, r *http.Request) {
	e.securityRejects.Add(1)
	if e.hooks().OnSecurityReject != nil {
		e.hooks().OnSecurityReject(reason, err, r)
	}
}

func cleanActionParams(raw map[string]any) (map[string]any, bool) {
	if len(raw) == 0 {
		return map[string]any{}, false
	}
	out := make(map[string]any, len(raw))
	focusInvalid := false
	for k, v := range raw {
		if k == "__focusInvalid" || k == "__live_form_submit" {
			if b, ok := v.(bool); ok && b {
				focusInvalid = true
			}
			continue
		}
		out[k] = v
	}
	return out, focusInvalid
}

func hasVisibleEffects(eff SideEffects) bool {
	return len(eff.Events) > 0 ||
		eff.NavigateURL != "" ||
		eff.PatchURL != "" ||
		len(eff.Modals) > 0 ||
		len(eff.Toasts) > 0 ||
		eff.Announce != nil ||
		len(eff.Streams) > 0 ||
		len(eff.Teleports) > 0 ||
		len(eff.Downloads) > 0 ||
		eff.ViewTransition != nil
}

func sanitizeDOMID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func writeJSONEnvelope(w http.ResponseWriter, status int, env Envelope) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(env)
}

var standalonePageTmpl = template.Must(template.New("standalone").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Title}}</title>
  {{.Head}}
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; margin: 0; padding: 1.5rem; background: var(--live-surface); color: var(--live-text); line-height: 1.5; }
    main { max-inline-size: 64rem; margin-inline: auto; }
  </style>
</head>
<body>
  <main>{{.Body}}</main>
</body>
</html>`))

// WriteStandalonePage renders a complete, accessible HTML5 page with RawGo Live boot assets.
func WriteStandalonePage(w http.ResponseWriter, r *http.Request, eng *Engine, title string, body HTML, status int) {
	if status <= 0 {
		status = http.StatusOK
	}
	head := eng.BootHeadHTML(w, r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = standalonePageTmpl.Execute(w, map[string]any{
		"Title": title,
		"Head":  head,
		"Body":  body,
	})
}
