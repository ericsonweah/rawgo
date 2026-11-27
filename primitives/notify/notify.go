package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Options configures a notification Dispatcher (preserved for 100% backward compatibility with v0.1.0).
type Options struct {
	StoragePath  string
	MaxAttempts  int
	RetryBackoff time.Duration
	MaxInbox     int
	InboxStore   InboxStore
}

// Config configures a notification Dispatcher with full policy, preference, admission,
// retry, fallback, idempotency, frequency-cap, outbox, inbox, rate-limiting, and observability controls.
type Config struct {
	StoragePath                 string
	DefaultChannels             []string
	DefaultTimeZone             string
	RetryPolicy                 RetryPolicy
	FallbackPolicy              FallbackPolicy
	QuietHours                  *QuietHoursPolicy
	FrequencyCap                *FrequencyCapPolicy
	CoalesceWindow              time.Duration
	IdempotencyTTL              time.Duration
	MaxRecipientsPerBatch       int
	MaxChannelsPerNotification  int
	MaxPayloadBytes             int
	MaxMetadataEntries          int
	MaxMetadataKeyBytes         int
	MaxMetadataValueBytes       int
	MaxConcurrentHandlers       int
	OverloadPolicy              OverloadPolicy
	MaxInboxItems               int
	HistoryLimit                int
	StoreInInboxByDefault       bool
	DeduplicateDestinations     bool
	IncludeSensitiveDiagnostics bool
	PreferenceProvider          PreferenceProvider
	DestinationResolver         DestinationResolver
	AudienceResolver            AudienceResolver
	ContentRenderer             ContentRenderer
	EmergencyAuthorizer         EmergencyAuthorizer
	IdempotencyStore            IdempotencyStore
	FrequencyCapStore           FrequencyCapStore
	OutboxStore                 OutboxStore
	InboxStore                  InboxStore
	ChannelRateLimiter          *ChannelRateLimiter
	ChannelRateLimits           map[string]ChannelRateLimit
	Hooks                       ObservationHooks
}

// DefaultConfig returns production-grade, bounded defaults for Dispatcher.
func DefaultConfig() Config {
	return Config{
		DefaultChannels:            []string{"in_app"},
		DefaultTimeZone:            "UTC",
		RetryPolicy:                DefaultRetryPolicy(),
		FallbackPolicy:             FallbackPolicy{Mode: FallbackNone},
		IdempotencyTTL:             24 * time.Hour,
		MaxRecipientsPerBatch:      1000,
		MaxChannelsPerNotification: 16,
		MaxPayloadBytes:            256 * 1024,
		MaxMetadataEntries:         64,
		MaxMetadataKeyBytes:        128,
		MaxMetadataValueBytes:      4096,
		MaxConcurrentHandlers:      32,
		OverloadPolicy:             OverloadReject,
		MaxInboxItems:              10000,
		HistoryLimit:               512,
		StoreInInboxByDefault:      false,
	}
}

// AsyncConfig configures the optional, explicitly started background worker pool.
type AsyncConfig struct {
	Workers        int
	QueueCapacity  int
	OverloadPolicy OverloadPolicy
}

// AsyncReceipt represents an accepted asynchronous notification dispatch.
type AsyncReceipt struct {
	ReceiptID string
	done      chan struct{}
	report    DispatchReport
	err       error
}

// Wait blocks until the asynchronous dispatch completes or ctx is canceled.
func (ar *AsyncReceipt) Wait(ctx context.Context) (DispatchReport, error) {
	if ar == nil {
		return DispatchReport{}, errors.New("notify: nil async receipt")
	}
	select {
	case <-ar.done:
		return ar.report, ar.err
	case <-ctx.Done():
		return DispatchReport{}, ctx.Err()
	}
}

type asyncTask struct {
	ctx     context.Context
	req     Request
	receipt *AsyncReceipt
}

type registrySnapshot struct {
	channels     map[string]ChannelConfig
	categories   map[string]CategoryPolicy
	tenants      map[string]TenantPolicy
	hooks        ObservationHooks
	prefs        PreferenceProvider
	destinations DestinationResolver
	audiences    AudienceResolver
	renderer     ContentRenderer
	emergency    EmergencyAuthorizer
	outbox       OutboxStore
}

func (s *registrySnapshot) clone() *registrySnapshot {
	next := &registrySnapshot{
		channels:     make(map[string]ChannelConfig, len(s.channels)),
		categories:   make(map[string]CategoryPolicy, len(s.categories)),
		tenants:      make(map[string]TenantPolicy, len(s.tenants)),
		hooks:        s.hooks,
		prefs:        s.prefs,
		destinations: s.destinations,
		audiences:    s.audiences,
		renderer:     s.renderer,
		emergency:    s.emergency,
		outbox:       s.outbox,
	}
	for k, v := range s.channels {
		next.channels[k] = v
	}
	for k, v := range s.categories {
		next.categories[k] = v.Clone()
	}
	for k, v := range s.tenants {
		next.tenants[k] = v.Clone()
	}
	return next
}

type reentrantMarkerKey struct{}

type reentrantCtx struct {
	context.Context
}

func (r *reentrantCtx) Value(key any) any {
	if _, ok := key.(reentrantMarkerKey); ok {
		return true
	}
	return r.Context.Value(key)
}

var reentrantCtxPool = sync.Pool{
	New: func() any {
		return &reentrantCtx{}
	},
}

// Dispatcher manages notification recipient resolution, preference and quiet-hour evaluation,
// channel selection, fallback, bounded retries, durable outbox handoff, and the recipient-isolated
// in-app notification inbox.
type Dispatcher struct {
	cfg      Config
	cfgMu    sync.RWMutex
	snap     atomic.Pointer[registrySnapshot]
	idPrefix string
	idSeq    atomic.Uint64

	idempStore IdempotencyStore
	freqStore  FrequencyCapStore

	// Bounded concurrency semaphore for handler execution
	sem chan struct{}

	// Pluggable recipient-isolated in-app inbox & per-channel outbound rate limiter
	inboxStore  InboxStore
	rateLimiter *ChannelRateLimiter

	// Bounded circular flight-recorder history of channel outcomes
	histMu   sync.RWMutex
	history  []ChannelOutcome
	histHead int
	histSize int

	// Optional explicitly started async worker pool
	asyncMu      sync.Mutex
	asyncStarted bool
	asyncQueue   chan asyncTask
	asyncStop    chan struct{}
	asyncWg      sync.WaitGroup
	asyncWorkers int
	asyncPolicy  OverloadPolicy

	// Lifecycle & atomic telemetry counters
	closed               atomic.Bool
	inFlight             atomic.Int64
	plansTotal           atomic.Uint64
	dispatchesTotal      atomic.Uint64
	acceptedTotal        atomic.Uint64
	confirmedTotal       atomic.Uint64
	suppressedTotal      atomic.Uint64
	deferredTotal        atomic.Uint64
	rejectedTotal        atomic.Uint64
	failedTransientTotal atomic.Uint64
	failedPermanentTotal atomic.Uint64
	uncertainTotal       atomic.Uint64
	retriesTotal         atomic.Uint64
	fallbacksTotal       atomic.Uint64
	overloadsTotal       atomic.Uint64
	handlerPanicsTotal   atomic.Uint64
	observerPanicsTotal  atomic.Uint64
}

func normalizeConfig(cfg Config) (Config, error) {
	def := DefaultConfig()
	if len(cfg.DefaultChannels) == 0 {
		cfg.DefaultChannels = def.DefaultChannels
	}
	if strings.TrimSpace(cfg.DefaultTimeZone) == "" {
		cfg.DefaultTimeZone = def.DefaultTimeZone
	}
	if cfg.RetryPolicy.MaxAttempts <= 0 {
		cfg.RetryPolicy.MaxAttempts = def.RetryPolicy.MaxAttempts
	}
	if cfg.RetryPolicy.InitialBackoff <= 0 {
		cfg.RetryPolicy.InitialBackoff = def.RetryPolicy.InitialBackoff
	}
	if cfg.RetryPolicy.MaxBackoff <= 0 {
		cfg.RetryPolicy.MaxBackoff = def.RetryPolicy.MaxBackoff
	}
	if cfg.RetryPolicy.BackoffMultiplier <= 0 {
		cfg.RetryPolicy.BackoffMultiplier = def.RetryPolicy.BackoffMultiplier
	}
	if cfg.IdempotencyTTL <= 0 {
		cfg.IdempotencyTTL = def.IdempotencyTTL
	}
	if cfg.MaxRecipientsPerBatch <= 0 {
		cfg.MaxRecipientsPerBatch = def.MaxRecipientsPerBatch
	}
	if cfg.MaxChannelsPerNotification <= 0 {
		cfg.MaxChannelsPerNotification = def.MaxChannelsPerNotification
	}
	if cfg.MaxPayloadBytes <= 0 {
		cfg.MaxPayloadBytes = def.MaxPayloadBytes
	}
	if cfg.MaxMetadataEntries <= 0 {
		cfg.MaxMetadataEntries = def.MaxMetadataEntries
	}
	if cfg.MaxMetadataKeyBytes <= 0 {
		cfg.MaxMetadataKeyBytes = def.MaxMetadataKeyBytes
	}
	if cfg.MaxMetadataValueBytes <= 0 {
		cfg.MaxMetadataValueBytes = def.MaxMetadataValueBytes
	}
	if cfg.MaxConcurrentHandlers <= 0 {
		cfg.MaxConcurrentHandlers = def.MaxConcurrentHandlers
	}
	if cfg.OverloadPolicy == "" {
		cfg.OverloadPolicy = def.OverloadPolicy
	}
	if cfg.MaxInboxItems <= 0 {
		cfg.MaxInboxItems = def.MaxInboxItems
	}
	if cfg.HistoryLimit < 0 {
		cfg.HistoryLimit = 0
	} else if cfg.HistoryLimit == 0 {
		cfg.HistoryLimit = def.HistoryLimit
	}
	return cfg, nil
}

// New creates a new Dispatcher with the provided Config.
// Constructing a Dispatcher starts zero background goroutines and opens zero network sockets.
func New(cfg Config) (*Dispatcher, error) {
	normCfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	prefix := hex.EncodeToString(rnd[:])

	idemp := normCfg.IdempotencyStore
	if idemp == nil {
		idemp = NewMemoryIdempotencyStore(10000)
	}
	freq := normCfg.FrequencyCapStore
	if freq == nil {
		freq = NewMemoryFrequencyCapStore(10000)
	}

	inbox := normCfg.InboxStore
	if inbox == nil {
		if normCfg.StoragePath != "" {
			fs, err := NewFileInboxStore(normCfg.StoragePath, normCfg.MaxInboxItems)
			if err != nil {
				return nil, err
			}
			inbox = fs
		} else {
			inbox = NewMemoryInboxStore(normCfg.MaxInboxItems)
		}
	}

	limiter := normCfg.ChannelRateLimiter
	if limiter == nil && len(normCfg.ChannelRateLimits) > 0 {
		limiter = NewChannelRateLimiter(normCfg.ChannelRateLimits)
	}

	d := &Dispatcher{
		cfg:         normCfg,
		idPrefix:    prefix,
		idempStore:  idemp,
		freqStore:   freq,
		sem:         make(chan struct{}, normCfg.MaxConcurrentHandlers),
		inboxStore:  inbox,
		rateLimiter: limiter,
	}
	if normCfg.HistoryLimit > 0 {
		d.history = make([]ChannelOutcome, normCfg.HistoryLimit)
	}

	initialSnap := &registrySnapshot{
		channels:     make(map[string]ChannelConfig),
		categories:   make(map[string]CategoryPolicy),
		tenants:      make(map[string]TenantPolicy),
		hooks:        normCfg.Hooks,
		prefs:        normCfg.PreferenceProvider,
		destinations: normCfg.DestinationResolver,
		audiences:    normCfg.AudienceResolver,
		renderer:     normCfg.ContentRenderer,
		emergency:    normCfg.EmergencyAuthorizer,
		outbox:       normCfg.OutboxStore,
	}
	// Built-in "in_app" channel handler succeeds and records in-app inbox delivery
	initialSnap.channels["in_app"] = ChannelConfig{
		Name:               "in_app",
		Enabled:            true,
		RequireDestination: false,
		Handler: HandlerFunc{
			ChannelName: "in_app",
			Fn: func(_ context.Context, _ DeliveryEnvelope) (HandlerResult, error) {
				return HandlerResult{Confirmed: true}, nil
			},
		},
	}
	d.snap.Store(initialSnap)

	return d, nil
}

// MustNew creates a new Dispatcher or panics if cfg is invalid.
func MustNew(cfg Config) *Dispatcher {
	d, err := New(cfg)
	if err != nil {
		panic(err)
	}
	return d
}

// NewDispatcher creates a notification Dispatcher using v0.1.0 Options.
func NewDispatcher(opts Options) (*Dispatcher, error) {
	cfg := DefaultConfig()
	cfg.StoragePath = opts.StoragePath
	cfg.StoreInInboxByDefault = true
	if opts.MaxAttempts > 0 {
		cfg.RetryPolicy.MaxAttempts = opts.MaxAttempts
	}
	if opts.RetryBackoff > 0 {
		cfg.RetryPolicy.InitialBackoff = opts.RetryBackoff
	}
	cfg.RetryPolicy.JitterRatio = 0 // Preserve deterministic linear/exponential backoff in v0.1 tests
	if opts.MaxInbox > 0 {
		cfg.MaxInboxItems = opts.MaxInbox
	}
	if opts.InboxStore != nil {
		cfg.InboxStore = opts.InboxStore
	}
	return New(cfg)
}

func (d *Dispatcher) nextID(prefix string) string {
	seq := d.idSeq.Add(1)
	var buf [64]byte
	b := append(buf[:0], prefix...)
	b = append(b, '_')
	b = append(b, d.idPrefix...)
	b = append(b, '_')
	b = strconv.AppendUint(b, seq, 36)
	return string(b)
}

func (d *Dispatcher) storeInboxNotification(n Notification) {
	if d.inboxStore != nil {
		_ = d.inboxStore.StoreInbox(n)
	}
}

// RegisterChannel registers or replaces a delivery Channel by name (compatible with v0.1.0).
func (d *Dispatcher) RegisterChannel(ch Channel) {
	if ch == nil {
		return
	}
	name := strings.TrimSpace(ch.Name())
	if name == "" {
		return
	}
	_ = d.upsertChannelConfig(ChannelConfig{
		Name:               name,
		LegacyChannel:      ch,
		Enabled:            true,
		RequireDestination: false,
	}, true)
}

// RegisterHandler registers a rich DeliveryHandler by name, returning an error if the channel
// name is invalid, handler is nil, or the channel name is already registered.
func (d *Dispatcher) RegisterHandler(cfg ChannelConfig) error {
	return d.upsertChannelConfig(cfg, false)
}

// ReplaceHandler registers or updates a ChannelConfig by name.
func (d *Dispatcher) ReplaceHandler(cfg ChannelConfig) error {
	return d.upsertChannelConfig(cfg, true)
}

func (d *Dispatcher) upsertChannelConfig(cfg ChannelConfig, allowOverwrite bool) error {
	name := strings.TrimSpace(cfg.Name)
	if name == "" && cfg.Handler != nil {
		name = strings.TrimSpace(cfg.Handler.Name())
	}
	if name == "" && cfg.LegacyChannel != nil {
		name = strings.TrimSpace(cfg.LegacyChannel.Name())
	}
	if name == "" || strings.ContainsAny(name, " \t\r\n\x00") {
		return ErrInvalidChannel
	}
	if cfg.Handler == nil && cfg.LegacyChannel == nil {
		return ErrInvalidHandler
	}
	cfg.Name = name
	if cfg.Handler == nil && cfg.LegacyChannel != nil {
		legacy := cfg.LegacyChannel
		cfg.Handler = HandlerFunc{
			ChannelName: name,
			Fn: func(ctx context.Context, env DeliveryEnvelope) (HandlerResult, error) {
				n := Notification{
					ID:               env.NotificationID,
					TenantID:         env.TenantID,
					CorrelationID:    env.CorrelationID,
					IdempotencyKey:   env.IdempotencyKey,
					RecipientID:      env.RecipientID,
					RecipientAddress: env.Destination,
					Locale:           env.Locale,
					Title:            env.Title,
					Body:             env.Body,
					Category:         env.Category,
					Priority:         env.Priority,
					ActionURL:        env.ActionURL,
					Payload:          env.Payload,
					Channels:         []string{env.Channel},
					Metadata:         env.Metadata,
					CreatedAt:        env.DispatchedAt,
					ExpiresAt:        env.ExpiresAt,
				}
				err := legacy.Send(ctx, n)
				return HandlerResult{}, err
			},
		}
	}

	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	cur := d.snap.Load()
	if !allowOverwrite {
		if _, exists := cur.channels[name]; exists && name != "in_app" {
			return fmt.Errorf("%w: %s", ErrDuplicateChannel, name)
		}
	}
	next := cur.clone()
	next.channels[name] = cfg
	d.snap.Store(next)
	return nil
}

// SetChannelEnabled enables or disables a registered channel at runtime.
func (d *Dispatcher) SetChannelEnabled(name string, enabled bool) error {
	name = strings.TrimSpace(name)
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	cur := d.snap.Load()
	chCfg, ok := cur.channels[name]
	if !ok {
		return fmt.Errorf("%w: %s", ErrChannelNotRegistered, name)
	}
	chCfg.Enabled = enabled
	next := cur.clone()
	next.channels[name] = chCfg
	d.snap.Store(next)
	return nil
}

// RegisterCategoryPolicy registers or updates a CategoryPolicy.
func (d *Dispatcher) RegisterCategoryPolicy(policy CategoryPolicy) error {
	cat := strings.TrimSpace(policy.Category)
	if cat == "" {
		return fmt.Errorf("%w: category name cannot be empty", ErrInvalidConfig)
	}
	policy.Category = cat
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	next := d.snap.Load().clone()
	next.categories[cat] = policy.Clone()
	d.snap.Store(next)
	return nil
}

// RegisterTenantPolicy registers or updates a TenantPolicy.
func (d *Dispatcher) RegisterTenantPolicy(policy TenantPolicy) error {
	tid := strings.TrimSpace(policy.TenantID)
	if tid == "" {
		return fmt.Errorf("%w: tenant_id cannot be empty", ErrInvalidConfig)
	}
	policy.TenantID = tid
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	next := d.snap.Load().clone()
	next.tenants[tid] = policy.Clone()
	d.snap.Store(next)
	return nil
}

// SetPreferenceProvider updates the PreferenceProvider used by the Dispatcher.
func (d *Dispatcher) SetPreferenceProvider(p PreferenceProvider) {
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	next := d.snap.Load().clone()
	next.prefs = p
	d.snap.Store(next)
}

// SetDestinationResolver updates the DestinationResolver used by the Dispatcher.
func (d *Dispatcher) SetDestinationResolver(r DestinationResolver) {
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	next := d.snap.Load().clone()
	next.destinations = r
	d.snap.Store(next)
}

// SetAudienceResolver updates the AudienceResolver used by the Dispatcher.
func (d *Dispatcher) SetAudienceResolver(r AudienceResolver) {
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	next := d.snap.Load().clone()
	next.audiences = r
	d.snap.Store(next)
}

// SetContentRenderer updates the ContentRenderer used by the Dispatcher.
func (d *Dispatcher) SetContentRenderer(r ContentRenderer) {
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	next := d.snap.Load().clone()
	next.renderer = r
	d.snap.Store(next)
}

// SetEmergencyAuthorizer updates the EmergencyAuthorizer used by the Dispatcher.
func (d *Dispatcher) SetEmergencyAuthorizer(a EmergencyAuthorizer) {
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	next := d.snap.Load().clone()
	next.emergency = a
	d.snap.Store(next)
}

// SetOutboxStore updates the OutboxStore used by the Dispatcher.
func (d *Dispatcher) SetOutboxStore(s OutboxStore) {
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	next := d.snap.Load().clone()
	next.outbox = s
	d.snap.Store(next)
}

// SetHooks updates the ObservationHooks on the Dispatcher.
func (d *Dispatcher) SetHooks(hooks ObservationHooks) {
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	next := d.snap.Load().clone()
	next.hooks = hooks
	d.snap.Store(next)
}

func (d *Dispatcher) safeObserve(fn func()) {
	if fn == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			d.observerPanicsTotal.Add(1)
		}
	}()
	fn()
}

func (d *Dispatcher) recordOutcomeHistory(out ChannelOutcome) {
	switch out.Outcome {
	case OutcomeAccepted:
		d.acceptedTotal.Add(1)
	case OutcomeConfirmed:
		d.confirmedTotal.Add(1)
	case OutcomeSuppressed:
		d.suppressedTotal.Add(1)
	case OutcomeDeferred:
		d.deferredTotal.Add(1)
	case OutcomeRejected:
		d.rejectedTotal.Add(1)
	case OutcomeFailedTransient:
		d.failedTransientTotal.Add(1)
	case OutcomeFailedPermanent:
		d.failedPermanentTotal.Add(1)
	case OutcomeUncertain:
		d.uncertainTotal.Add(1)
	}

	if len(d.history) == 0 {
		return
	}
	cp := out
	if !d.cfg.IncludeSensitiveDiagnostics {
		cp.RawDestination = ""
		cp.Metadata = RedactMetadata(cp.Metadata)
	}
	d.histMu.Lock()
	d.history[d.histHead] = cp
	d.histHead = (d.histHead + 1) % len(d.history)
	if d.histSize < len(d.history) {
		d.histSize++
	}
	d.histMu.Unlock()
}

// RecentOutcomes returns up to limit recent ChannelOutcomes in reverse chronological order.
func (d *Dispatcher) RecentOutcomes(limit int) []ChannelOutcome {
	d.histMu.RLock()
	defer d.histMu.RUnlock()
	if d.histSize == 0 {
		return nil
	}
	if limit <= 0 || limit > d.histSize {
		limit = d.histSize
	}
	out := make([]ChannelOutcome, 0, limit)
	capLen := len(d.history)
	for i := 0; i < limit; i++ {
		idx := (d.histHead - 1 - i + capLen) % capLen
		out = append(out, d.history[idx])
	}
	return out
}

// Stats returns a point-in-time snapshot of Dispatcher telemetry counters.
func (d *Dispatcher) Stats() DispatcherStats {
	snap := d.snap.Load()
	inboxLen := 0
	if d.inboxStore != nil {
		inboxLen = d.inboxStore.Count()
	}

	d.asyncMu.Lock()
	workers := d.asyncWorkers
	queued := 0
	if d.asyncQueue != nil {
		queued = len(d.asyncQueue)
	}
	d.asyncMu.Unlock()

	return DispatcherStats{
		RegisteredChannels:   len(snap.channels),
		InboxCount:           inboxLen,
		AsyncWorkers:         workers,
		AsyncQueued:          queued,
		InFlightHandlers:     d.inFlight.Load(),
		PlansTotal:           d.plansTotal.Load(),
		DispatchesTotal:      d.dispatchesTotal.Load(),
		AcceptedTotal:        d.acceptedTotal.Load(),
		ConfirmedTotal:       d.confirmedTotal.Load(),
		SuppressedTotal:      d.suppressedTotal.Load(),
		DeferredTotal:        d.deferredTotal.Load(),
		RejectedTotal:        d.rejectedTotal.Load(),
		FailedTransientTotal: d.failedTransientTotal.Load(),
		FailedPermanentTotal: d.failedPermanentTotal.Load(),
		UncertainTotal:       d.uncertainTotal.Load(),
		RetriesTotal:         d.retriesTotal.Load(),
		FallbacksTotal:       d.fallbacksTotal.Load(),
		OverloadsTotal:       d.overloadsTotal.Load(),
		HandlerPanicsTotal:   d.handlerPanicsTotal.Load(),
		ObserverPanicsTotal:  d.observerPanicsTotal.Load(),
	}
}

func (d *Dispatcher) validateRequestEnvelope(req Request) error {
	if len(req.Channels) > d.cfg.MaxChannelsPerNotification ||
		len(req.AllowedChannels) > d.cfg.MaxChannelsPerNotification ||
		len(req.FallbackChannels) > d.cfg.MaxChannelsPerNotification {
		return ErrTooManyChannels
	}
	if len(req.Metadata) > d.cfg.MaxMetadataEntries {
		return ErrMetadataLimitExceeded
	}
	for k, v := range req.Metadata {
		if len(k) > d.cfg.MaxMetadataKeyBytes || len(v) > d.cfg.MaxMetadataValueBytes {
			return ErrMetadataLimitExceeded
		}
	}
	if estimatePayloadBytes(req.Title, req.Body+req.MarkdownBody, req.Payload) > d.cfg.MaxPayloadBytes {
		return ErrPayloadTooLarge
	}
	if strings.TrimSpace(req.Title) == "" && strings.TrimSpace(req.TemplateID) == "" && strings.TrimSpace(req.MarkdownBody) == "" {
		return ErrInvalidNotification
	}
	return nil
}

func (d *Dispatcher) resolveRecipients(ctx context.Context, snap *registrySnapshot, req Request) ([]RecipientTarget, error) {
	var targets []RecipientTarget
	if strings.TrimSpace(req.RecipientID) != "" || len(req.Recipients) == 0 && strings.TrimSpace(req.AudienceID) == "" {
		targets = append(targets, RecipientTarget{
			RecipientID:      strings.TrimSpace(req.RecipientID),
			RecipientAddress: strings.TrimSpace(req.RecipientAddress),
			Destinations:     cloneStringMap(req.Destinations),
			Locale:           strings.TrimSpace(req.Locale),
			TimeZone:         strings.TrimSpace(req.TimeZone),
		})
	}
	for _, rt := range req.Recipients {
		targets = append(targets, rt.Clone())
	}
	if audID := strings.TrimSpace(req.AudienceID); audID != "" {
		if snap.audiences == nil {
			return nil, fmt.Errorf("%w: no AudienceResolver configured for audience %q", ErrAudienceResolutionFailed, audID)
		}
		var resolved []RecipientTarget
		var audErr error
		func() {
			defer func() {
				if r := recover(); r != nil {
					audErr = &HandlerPanicError{Component: "AudienceResolver", Channel: audID, Value: r}
				}
			}()
			resolved, audErr = snap.audiences.ResolveAudience(ctx, req.TenantID, audID)
		}()
		if audErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrAudienceResolutionFailed, audErr)
		}
		for _, rt := range resolved {
			targets = append(targets, rt.Clone())
		}
	}
	if len(targets) == 0 {
		return nil, ErrInvalidNotification
	}
	if len(targets) > d.cfg.MaxRecipientsPerBatch {
		return nil, fmt.Errorf("%w: got %d recipients (max %d)", ErrTooManyRecipients, len(targets), d.cfg.MaxRecipientsPerBatch)
	}
	return targets, nil
}

// Plan evaluates recipient resolution, preferences, consent, channel selection, fallback chains,
// destination normalization, quiet hours, expiry, idempotency, and frequency caps without invoking
// any channel handlers or mutating delivery state.
func (d *Dispatcher) Plan(ctx context.Context, req Request) (*DispatchPlan, error) {
	if d.closed.Load() {
		return nil, ErrDispatcherClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.plansTotal.Add(1)
	snap := d.snap.Load()
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	if err := d.validateRequestEnvelope(req); err != nil {
		return nil, err
	}
	targets, err := d.resolveRecipients(ctx, snap, req)
	if err != nil {
		return nil, err
	}

	plan := &DispatchPlan{
		PlanID:     d.nextID("pln"),
		Request:    req.Clone(),
		PlannedAt:  now,
		Recipients: make([]PlannedRecipient, 0, len(targets)),
	}
	if plan.Request.ID == "" {
		plan.Request.ID = d.nextID("ntf")
	}

	var seenRecipients map[string]bool
	var seenDestinations map[string]bool
	if len(targets) > 1 {
		seenRecipients = make(map[string]bool, len(targets))
		if d.cfg.DeduplicateDestinations {
			seenDestinations = make(map[string]bool, len(targets))
		}
	}

	for i, target := range targets {
		ntfID := plan.Request.ID
		if len(targets) > 1 {
			ntfID = fmt.Sprintf("%s_%d", plan.Request.ID, i+1)
		}
		rep, _ := d.evaluateAndExecuteRecipient(ctx, snap, plan.Request, target, ntfID, now, true, nil, seenRecipients, seenDestinations)
		pr := PlannedRecipient{
			NotificationID:  rep.NotificationID,
			TenantID:        rep.TenantID,
			RecipientID:     rep.RecipientID,
			PreferenceState: rep.PreferenceState,
			SelectionSource: rep.SelectionSource,
			Decisions:       rep.Outcomes,
		}
		for _, dec := range rep.Outcomes {
			switch dec.Outcome {
			case OutcomePlanned:
				plan.EligibleCount++
			case OutcomeSuppressed:
				plan.Suppressed++
			case OutcomeDeferred:
				plan.Deferred++
			case OutcomeRejected:
				plan.Rejected++
			}
		}
		plan.Recipients = append(plan.Recipients, pr)
	}

	d.safeObserve(func() {
		if snap.hooks.OnPlan != nil {
			snap.hooks.OnPlan(plan)
		}
	})
	return plan, nil
}

// ExecutePlan executes a previously generated DispatchPlan while re-evaluating expiry,
// recipient preferences (detecting post-plan opt-outs), channel availability, and quiet hours
// immediately before invoking handlers so a stale preview never bypasses consent or expiry.
func (d *Dispatcher) ExecutePlan(ctx context.Context, plan *DispatchPlan) (DispatchReport, error) {
	if plan == nil {
		return DispatchReport{}, ErrInvalidNotification
	}
	plannedEligible := make(map[string][]string, len(plan.Recipients))
	for _, r := range plan.Recipients {
		for _, dec := range r.Decisions {
			if dec.Outcome == OutcomePlanned {
				plannedEligible[r.RecipientID] = append(plannedEligible[r.RecipientID], dec.Channel)
			}
		}
	}
	req := plan.Request.Clone()
	req.Now = time.Time{} // Always evaluate against current clock at execution time
	return d.dispatchRequestInternal(ctx, req, plannedEligible)
}

// Send dispatches a notification Request through the full preference, policy, quiet-hours,
// retry, and fallback pipeline and returns a detailed DispatchReport.
func (d *Dispatcher) Send(ctx context.Context, req Request) (DispatchReport, error) {
	return d.dispatchRequestInternal(ctx, req, nil)
}

// DispatchRequest is an alias for Send.
func (d *Dispatcher) DispatchRequest(ctx context.Context, req Request) (DispatchReport, error) {
	return d.dispatchRequestInternal(ctx, req, nil)
}

// DispatchBatch executes a bounded batch of notification Requests with controlled concurrency.
// One request or target's failure never erases other targets' outcomes.
func (d *Dispatcher) DispatchBatch(ctx context.Context, batch BatchRequest) (BatchReport, error) {
	if d.closed.Load() {
		return BatchReport{}, ErrDispatcherClosed
	}
	if err := ctx.Err(); err != nil {
		return BatchReport{}, err
	}
	if len(batch.Requests) == 0 {
		return BatchReport{}, ErrInvalidNotification
	}
	if len(batch.Requests) > d.cfg.MaxRecipientsPerBatch {
		return BatchReport{}, fmt.Errorf("%w: batch has %d requests (max %d)", ErrTooManyRecipients, len(batch.Requests), d.cfg.MaxRecipientsPerBatch)
	}

	started := time.Now().UTC()
	batchID := strings.TrimSpace(batch.BatchID)
	if batchID == "" {
		batchID = d.nextID("bat")
	}

	reports := make([]DispatchReport, len(batch.Requests))
	errs := make([]error, len(batch.Requests))

	maxConc := batch.MaxConcurrency
	if maxConc <= 0 || maxConc > d.cfg.MaxConcurrentHandlers {
		maxConc = d.cfg.MaxConcurrentHandlers
	}

	if maxConc <= 1 || len(batch.Requests) == 1 {
		for i, r := range batch.Requests {
			if r.TenantID == "" {
				r.TenantID = batch.TenantID
			}
			if r.CorrelationID == "" {
				r.CorrelationID = batch.CorrelationID
			}
			rep, err := d.Send(ctx, r)
			reports[i] = rep
			errs[i] = err
		}
	} else {
		workerCount := maxConc
		if len(batch.Requests) < workerCount {
			workerCount = len(batch.Requests)
		}
		idxCh := make(chan int, len(batch.Requests))
		for i := range batch.Requests {
			idxCh <- i
		}
		close(idxCh)

		var wg sync.WaitGroup
		wg.Add(workerCount)
		for w := 0; w < workerCount; w++ {
			go func() {
				defer wg.Done()
				for i := range idxCh {
					r := batch.Requests[i]
					if r.TenantID == "" {
						r.TenantID = batch.TenantID
					}
					if r.CorrelationID == "" {
						r.CorrelationID = batch.CorrelationID
					}
					rep, err := d.Send(ctx, r)
					reports[i] = rep
					errs[i] = err
				}
			}()
		}
		wg.Wait()
	}

	completed := time.Now().UTC()
	out := BatchReport{
		BatchID:       batchID,
		TenantID:      batch.TenantID,
		CorrelationID: batch.CorrelationID,
		StartedAt:     started,
		CompletedAt:   completed,
		Duration:      completed.Sub(started),
		Reports:       reports,
	}
	var joinedErrs []error
	for i, rep := range reports {
		out.AcceptedCount += rep.AcceptedCount
		out.ConfirmedCount += rep.ConfirmedCount
		out.SuppressedCount += rep.SuppressedCount
		out.DeferredCount += rep.DeferredCount
		out.RejectedCount += rep.RejectedCount
		out.FailedCount += rep.FailedCount
		out.UncertainCount += rep.UncertainCount
		if errs[i] != nil {
			joinedErrs = append(joinedErrs, errs[i])
		}
	}
	if len(joinedErrs) > 0 {
		return out, &DispatchError{Causes: joinedErrs}
	}
	return out, nil
}

// Dispatch delivers a single-recipient Notification and stores it in the recipient's inbox
// (preserving 100% backward compatibility with v0.1.0 callers while running through the
// unified policy, retry, and telemetry engine).
func (d *Dispatcher) Dispatch(ctx context.Context, n Notification) (Notification, error) {
	storeTrue := true
	req := Request{
		ID:               n.ID,
		TenantID:         n.TenantID,
		CorrelationID:    n.CorrelationID,
		IdempotencyKey:   n.IdempotencyKey,
		CoalesceKey:      n.CoalesceKey,
		Category:         n.Category,
		Priority:         n.Priority,
		RecipientID:      n.RecipientID,
		RecipientAddress: n.RecipientAddress,
		Destinations:     n.Destinations,
		Locale:           n.Locale,
		TimeZone:         n.TimeZone,
		Channels:         n.Channels,
		AllowedChannels:  n.AllowedChannels,
		ExcludedChannels: n.ExcludedChannels,
		Title:            n.Title,
		Body:             n.Body,
		MarkdownBody:     n.MarkdownBody,
		ActionURL:        n.ActionURL,
		TemplateID:       n.TemplateID,
		Payload:          n.Payload,
		Metadata:         n.Metadata,
		ExpiresAt:        n.ExpiresAt,
		StoreInInbox:     &storeTrue,
	}
	rep, err := d.dispatchRequestInternal(ctx, req, nil)
	if len(rep.StoredNotifications) > 0 {
		return rep.StoredNotifications[0].Clone(), err
	}
	return Notification{}, err
}

func (d *Dispatcher) dispatchRequestInternal(ctx context.Context, req Request, plannedEligible map[string][]string) (DispatchReport, error) {
	if d.closed.Load() {
		return DispatchReport{}, ErrDispatcherClosed
	}
	if err := ctx.Err(); err != nil {
		return DispatchReport{}, err
	}
	d.dispatchesTotal.Add(1)
	snap := d.snap.Load()
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	reqID := strings.TrimSpace(req.ID)
	if reqID == "" {
		reqID = d.nextID("ntf")
	}
	req.ID = reqID
	if req.CorrelationID == "" {
		req.CorrelationID = reqID
	}

	if err := d.validateRequestEnvelope(req); err != nil {
		d.rejectedTotal.Add(1)
		return DispatchReport{
			RequestID:     reqID,
			TenantID:      req.TenantID,
			CorrelationID: req.CorrelationID,
			Category:      req.Category,
			StartedAt:     now,
			CompletedAt:   now,
			RejectedCount: 1,
		}, err
	}

	targets, err := d.resolveRecipients(ctx, snap, req)
	if err != nil {
		d.rejectedTotal.Add(1)
		return DispatchReport{
			RequestID:     reqID,
			TenantID:      req.TenantID,
			CorrelationID: req.CorrelationID,
			Category:      req.Category,
			StartedAt:     now,
			CompletedAt:   now,
			RejectedCount: 1,
		}, err
	}

	report := DispatchReport{
		RequestID:     reqID,
		TenantID:      req.TenantID,
		CorrelationID: req.CorrelationID,
		Category:      req.Category,
		StartedAt:     now,
		Recipients:    make([]RecipientReport, 0, len(targets)),
	}

	var seenRecipients map[string]bool
	var seenDestinations map[string]bool
	if len(targets) > 1 {
		seenRecipients = make(map[string]bool, len(targets))
		if d.cfg.DeduplicateDestinations {
			seenDestinations = make(map[string]bool, len(targets))
		}
	}
	var allErrors []error

	storeInbox := d.cfg.StoreInInboxByDefault
	if req.StoreInInbox != nil {
		storeInbox = *req.StoreInInbox
	}

	for i, target := range targets {
		ntfID := reqID
		if len(targets) > 1 {
			ntfID = fmt.Sprintf("%s_%d", reqID, i+1)
		}
		recRep, recErrs := d.evaluateAndExecuteRecipient(ctx, snap, req, target, ntfID, now, false, plannedEligible, seenRecipients, seenDestinations)
		report.Recipients = append(report.Recipients, recRep)
		allErrors = append(allErrors, recErrs...)

				hasInApp := false
		inAppDelivered := false
		for _, out := range recRep.Outcomes {
			report.TotalAttempts += out.Attempts
			if isInAppChannelName(out.Channel) {
				hasInApp = true
				if out.Outcome == OutcomeAccepted || out.Outcome == OutcomeConfirmed {
					inAppDelivered = true
				}
			}
			switch out.Outcome {
			case OutcomeAccepted:
				report.AcceptedCount++
			case OutcomeConfirmed:
				report.ConfirmedCount++
			case OutcomeSuppressed:
				report.SuppressedCount++
			case OutcomeDeferred:
				report.DeferredCount++
			case OutcomeRejected:
				report.RejectedCount++
			case OutcomeFailedTransient, OutcomeFailedPermanent:
				report.FailedCount++
			case OutcomeUncertain:
				report.UncertainCount++
			}
		}

		// Do NOT store a notification in the recipient's inbox when GlobalOptOut, CategoryOptOut,
		// missing explicit consent, request expiration, or in_app channel suppression blocked delivery.
		shouldStore := false
		if !recRep.preChannelBlocked && !recRep.inAppOptedOut && strings.TrimSpace(target.RecipientID) != "" {
			if inAppDelivered {
				shouldStore = true
			} else if storeInbox && !hasInApp {
				shouldStore = true
			}
		}
		if shouldStore {
			stored := buildNotificationFromOutcomes(req, target, ntfID, now, recRep.Outcomes)
			if recRep.renderedInApp != nil {
				if recRep.renderedInApp.Title != "" {
					stored.Title = recRep.renderedInApp.Title
				}
				if recRep.renderedInApp.Body != "" {
					stored.Body = recRep.renderedInApp.Body
				}
				stored.HTMLBody = recRep.renderedInApp.HTMLBody
				stored.MarkdownBody = recRep.renderedInApp.MarkdownBody
				if recRep.renderedInApp.ActionURL != "" || req.ActionURL != "" {
					stored.ActionURL = recRep.renderedInApp.ActionURL
				}
			} else if req.MarkdownBody != "" {
				fmtInApp := FormatMarkdownForChannel(ChannelInApp, stored.Title, req.MarkdownBody, stored.ActionURL)
				if stored.Body == "" {
					stored.Body = fmtInApp.TextBody
				}
				stored.HTMLBody = fmtInApp.HTMLBody
				stored.MarkdownBody = fmtInApp.MarkdownBody
				stored.ActionURL = fmtInApp.ActionURL
			}
			d.storeInboxNotification(stored)
			report.StoredNotifications = append(report.StoredNotifications, stored)
		}
	}

	report.CompletedAt = time.Now().UTC()
	report.Duration = report.CompletedAt.Sub(report.StartedAt)

	if len(allErrors) > 0 {
		return report, &DispatchError{Causes: allErrors}
	}
	return report, nil
}

func buildNotificationFromOutcomes(req Request, target RecipientTarget, ntfID string, now time.Time, outcomes []ChannelOutcome) Notification {
	deliveries := make(map[string]DeliveryReceipt, len(outcomes))
	channels := make([]string, 0, len(outcomes))
	for _, out := range outcomes {
		channels = append(channels, out.Channel)
		legacyStatus := "failed"
		switch out.Outcome {
		case OutcomeAccepted, OutcomeConfirmed:
			legacyStatus = "delivered"
		case OutcomeSuppressed:
			legacyStatus = "suppressed"
		case OutcomeDeferred:
			legacyStatus = "deferred"
		case OutcomeUncertain:
			legacyStatus = "uncertain"
		case OutcomeRejected:
			legacyStatus = "rejected"
		}
		deliveries[out.Channel] = DeliveryReceipt{
			Channel:           out.Channel,
			Status:            legacyStatus,
			Outcome:           out.Outcome,
			Reason:            out.Reason,
			Attempts:          out.Attempts,
			AttemptID:         out.AttemptID,
			ProviderMessageID: out.ProviderMessageID,
			MaskedDestination: out.MaskedDestination,
			NextEligibleAt:    out.NextEligibleAt,
			Error:             out.Error,
			UpdatedAt:         out.DecidedAt,
		}
	}
	var mergedMeta map[string]string
	if len(req.Metadata) > 0 || len(target.Metadata) > 0 {
		mergedMeta = make(map[string]string, len(req.Metadata)+len(target.Metadata))
		for k, v := range req.Metadata {
			mergedMeta[k] = v
		}
		for k, v := range target.Metadata {
			mergedMeta[k] = v
		}
	}
	return Notification{
		ID:               ntfID,
		TenantID:         req.TenantID,
		CorrelationID:    req.CorrelationID,
		IdempotencyKey:   req.IdempotencyKey,
		CoalesceKey:      req.CoalesceKey,
		RecipientID:      strings.TrimSpace(target.RecipientID),
		RecipientAddress: strings.TrimSpace(target.RecipientAddress),
		Destinations:     cloneStringMap(target.Destinations),
		Locale:           target.Locale,
		TimeZone:         target.TimeZone,
		Title:            req.Title,
		Body:             req.Body,
		Category:         req.Category,
		Priority:         req.Priority,
		ActionURL:        req.ActionURL,
		TemplateID:       req.TemplateID,
		Payload:          cloneAnyPayload(req.Payload),
		Channels:         channels,
		Metadata:         mergedMeta,
		CreatedAt:        now,
		ExpiresAt:        req.ExpiresAt,
		Deliveries:       deliveries,
	}
}

func (d *Dispatcher) evaluateAndExecuteRecipient(
	ctx context.Context,
	snap *registrySnapshot,
	req Request,
	target RecipientTarget,
	ntfID string,
	now time.Time,
	dryRun bool,
	plannedEligible map[string][]string,
	seenRecipients map[string]bool,
	seenDestinations map[string]bool,
) (RecipientReport, []error) {
	recipientID := strings.TrimSpace(target.RecipientID)
	tenantID := strings.TrimSpace(req.TenantID)
	rep := RecipientReport{
		NotificationID:    ntfID,
		TenantID:          tenantID,
		RecipientID:       recipientID,
		PreferenceState:   PreferenceStateAbsent,
		preChannelBlocked: true,
	}
	var errs []error

	emitOutcome := func(out ChannelOutcome, err error) {
		if !dryRun {
			d.recordOutcomeHistory(out)
		}
		d.safeObserve(func() {
			if snap.hooks.OnDecision != nil {
				snap.hooks.OnDecision(out)
			}
			if out.Outcome == OutcomeSuppressed && snap.hooks.OnSuppressed != nil {
				snap.hooks.OnSuppressed(out)
			}
			if out.Outcome == OutcomeDeferred && snap.hooks.OnDeferred != nil {
				snap.hooks.OnDeferred(out)
			}
		})
		rep.Outcomes = append(rep.Outcomes, out)
		switch out.Outcome {
		case OutcomeAccepted, OutcomeConfirmed:
			rep.Delivered = true
		case OutcomeSuppressed:
			rep.Suppressed = true
		case OutcomeDeferred:
			rep.Deferred = true
		case OutcomeRejected:
			rep.Rejected = true
		case OutcomeUncertain:
			rep.Uncertain = true
		case OutcomeFailedTransient, OutcomeFailedPermanent:
			rep.Failed = true
		}
		if err != nil {
			errs = append(errs, err)
		}
	}

	// 1. Context cancellation check before starting recipient evaluation
	if err := ctx.Err(); err != nil {
		emitOutcome(ChannelOutcome{
			NotificationID: ntfID,
			CorrelationID:  req.CorrelationID,
			TenantID:       tenantID,
			RecipientID:    recipientID,
			Outcome:        OutcomeRejected,
			Reason:         ReasonContextCanceledBeforeStart,
			FailureKind:    FailureValidation,
			Error:          err.Error(),
			Explanation:    "context canceled before recipient evaluation started",
			DecidedAt:      now,
		}, err)
		return rep, errs
	}

	// 2. Recipient ID validation
	if recipientID == "" || strings.ContainsAny(recipientID, "\r\n\x00") {
		err := fmt.Errorf("%w: empty or malformed recipient_id", ErrInvalidNotification)
		emitOutcome(ChannelOutcome{
			NotificationID: ntfID,
			CorrelationID:  req.CorrelationID,
			TenantID:       tenantID,
			RecipientID:    recipientID,
			Outcome:        OutcomeRejected,
			Reason:         ReasonInvalidInput,
			FailureKind:    FailureValidation,
			Error:          err.Error(),
			Explanation:    "recipient_id is required",
			DecidedAt:      now,
		}, err)
		return rep, errs
	}

	// 3. Expiry check
	if req.ExpiresAt != nil && !now.Before(*req.ExpiresAt) {
		err := fmt.Errorf("%w: expired at %s", ErrNotificationExpired, req.ExpiresAt.UTC().Format(time.RFC3339))
		emitOutcome(ChannelOutcome{
			NotificationID: ntfID,
			CorrelationID:  req.CorrelationID,
			TenantID:       tenantID,
			RecipientID:    recipientID,
			Outcome:        OutcomeRejected,
			Reason:         ReasonExpired,
			FailureKind:    FailureValidation,
			Error:          err.Error(),
			Explanation:    "notification expired prior to delivery evaluation",
			DecidedAt:      now,
		}, err)
		return rep, errs
	}

	// 4. Duplicate recipient detection within the same Request
	if seenRecipients != nil {
		recipKey := tenantID + "\x00" + recipientID
		if seenRecipients[recipKey] {
			emitOutcome(ChannelOutcome{
				NotificationID: ntfID,
				CorrelationID:  req.CorrelationID,
				TenantID:       tenantID,
				RecipientID:    recipientID,
				Outcome:        OutcomeSuppressed,
				Reason:         ReasonDuplicateRecipient,
				Explanation:    "duplicate recipient within the same request suppressed",
				DecidedAt:      now,
			}, nil)
			return rep, nil
		}
		seenRecipients[recipKey] = true
	}

	catName := strings.TrimSpace(req.Category)
	catPolicy, hasCatPolicy := snap.categories[catName]
	tenantPolicy, hasTenantPolicy := snap.tenants[tenantID]

	if hasTenantPolicy && tenantPolicy.Suspended {
		emitOutcome(ChannelOutcome{
			NotificationID: ntfID,
			CorrelationID:  req.CorrelationID,
			TenantID:       tenantID,
			RecipientID:    recipientID,
			Outcome:        OutcomeSuppressed,
			Reason:         ReasonTenantChannelDisabled,
			Explanation:    "tenant notifications are suspended by policy",
			DecidedAt:      now,
		}, nil)
		return rep, nil
	}

	// 5. Emergency / Mandatory Override check
	// Requires BOTH CategoryPolicy{Mandatory: true} registered on Dispatcher AND EmergencyAuthorizer grant.
	isEmergency := false
	if hasCatPolicy && catPolicy.Mandatory && snap.emergency != nil {
		var authOK bool
		var authErr error
		func() {
			defer func() {
				if r := recover(); r != nil {
					authErr = &HandlerPanicError{Component: "EmergencyAuthorizer", Channel: catName, Value: r}
				}
			}()
			authOK, authErr = snap.emergency.AuthorizeEmergency(ctx, EmergencyAuthRequest{
				TenantID:       tenantID,
				Category:       catName,
				RecipientID:    recipientID,
				NotificationID: ntfID,
				Priority:       req.Priority,
			})
		}()
		if authErr == nil && authOK {
			isEmergency = true
			rep.PreferenceState = PreferenceStateBypassedEmergency
		}
	}

	// 6. Recipient Preference Lookup
	var prefs *RecipientPreferences
	if snap.prefs != nil {
		var found bool
		var prefErr error
		func() {
			defer func() {
				if r := recover(); r != nil {
					prefErr = &HandlerPanicError{Component: "PreferenceProvider", Channel: recipientID, Value: r}
				}
			}()
			prefs, found, prefErr = snap.prefs.LookupPreferences(ctx, tenantID, recipientID)
		}()
		if prefErr != nil {
			rep.PreferenceState = PreferenceStateFailed
			err := fmt.Errorf("%w: %w", ErrPreferenceLookupFailed, prefErr)
			emitOutcome(ChannelOutcome{
				NotificationID: ntfID,
				CorrelationID:  req.CorrelationID,
				TenantID:       tenantID,
				RecipientID:    recipientID,
				Outcome:        OutcomeRejected,
				Reason:         ReasonPreferenceLookupFailed,
				FailureKind:    FailureLookup,
				Error:          err.Error(),
				Explanation:    "failed to look up recipient preferences; failing closed to protect consent",
				DecidedAt:      now,
			}, err)
			return rep, errs
		}
		if found && prefs != nil {
			if prefs.TenantID != "" && tenantID != "" && prefs.TenantID != tenantID {
				err := fmt.Errorf("%w: preference tenant %q does not match request tenant %q", ErrCrossTenantAccess, prefs.TenantID, tenantID)
				emitOutcome(ChannelOutcome{
					NotificationID: ntfID,
					CorrelationID:  req.CorrelationID,
					TenantID:       tenantID,
					RecipientID:    recipientID,
					Outcome:        OutcomeRejected,
					Reason:         ReasonCrossTenant,
					FailureKind:    FailureValidation,
					Error:          err.Error(),
					Explanation:    "cross-tenant preference record rejected",
					DecidedAt:      now,
				}, err)
				return rep, errs
			}
			if !isEmergency {
				rep.PreferenceState = PreferenceStateLoaded
			}
		}
	}

	// 7. Recipient-level Opt-Out & Consent Evaluation (unless authorized emergency)
	if !isEmergency {
		if prefs != nil && prefs.GlobalOptOut {
			reason := ReasonGlobalOptOut
			if len(plannedEligible) > 0 {
				reason = ReasonOptedOutAfterPlan
			}
			emitOutcome(ChannelOutcome{
				NotificationID: ntfID,
				CorrelationID:  req.CorrelationID,
				TenantID:       tenantID,
				RecipientID:    recipientID,
				Outcome:        OutcomeSuppressed,
				Reason:         reason,
				Explanation:    "recipient has globally opted out of notifications",
				DecidedAt:      now,
			}, nil)
			return rep, nil
		}
		if prefs != nil && catName != "" && prefs.CategoryOptOut[catName] {
			reason := ReasonCategoryOptOut
			if len(plannedEligible) > 0 {
				reason = ReasonOptedOutAfterPlan
			}
			emitOutcome(ChannelOutcome{
				NotificationID: ntfID,
				CorrelationID:  req.CorrelationID,
				TenantID:       tenantID,
				RecipientID:    recipientID,
				Outcome:        OutcomeSuppressed,
				Reason:         reason,
				Explanation:    fmt.Sprintf("recipient opted out of category %q", catName),
				DecidedAt:      now,
			}, nil)
			return rep, nil
		}
		if hasCatPolicy && catPolicy.RequireExplicitOptIn {
			if prefs == nil || !prefs.CategoryOptIn[catName] {
				emitOutcome(ChannelOutcome{
					NotificationID: ntfID,
					CorrelationID:  req.CorrelationID,
					TenantID:       tenantID,
					RecipientID:    recipientID,
					Outcome:        OutcomeSuppressed,
					Reason:         ReasonMissingExplicitConsent,
					Explanation:    fmt.Sprintf("category %q requires explicit recipient opt-in", catName),
					DecidedAt:      now,
				}, nil)
				return rep, nil
			}
		}
	}

	// 8. Candidate Channel Selection Precedence
	rep.preChannelBlocked = false
	rep.isEmergency = isEmergency
	if !isEmergency && prefs != nil && (prefs.ChannelOptOut["in_app"] || prefs.ChannelOptOut["inapp"]) {
		rep.inAppOptedOut = true
	}
	var primaryChannels []string
	var selSource SelectionSource
	switch {
	case len(plannedEligible[recipientID]) > 0:
		primaryChannels = deduplicateChannelNames(plannedEligible[recipientID])
		selSource = SelectionSourcePerSendRequest
	case len(req.Channels) > 0:
		primaryChannels = deduplicateChannelNames(req.Channels)
		selSource = SelectionSourcePerSendRequest
	case prefs != nil && catName != "" && len(prefs.CategoryChannels[catName]) > 0:
		primaryChannels = deduplicateChannelNames(prefs.CategoryChannels[catName])
		selSource = SelectionSourceRecipientCategory
	case prefs != nil && len(prefs.PreferredChannels) > 0:
		primaryChannels = deduplicateChannelNames(prefs.PreferredChannels)
		selSource = SelectionSourceRecipientPreference
	case hasCatPolicy && len(catPolicy.DefaultChannels) > 0:
		primaryChannels = deduplicateChannelNames(catPolicy.DefaultChannels)
		selSource = SelectionSourceCategoryPolicy
	case hasTenantPolicy && len(tenantPolicy.DefaultChannels) > 0:
		primaryChannels = deduplicateChannelNames(tenantPolicy.DefaultChannels)
		selSource = SelectionSourceTenantPolicy
	default:
		primaryChannels = deduplicateChannelNames(d.cfg.DefaultChannels)
		selSource = SelectionSourceApplicationDefault
	}
	if isEmergency {
		selSource = SelectionSourceEmergencyOverride
	}
	rep.SelectionSource = selSource

	// Determine fallback mode and fallback channels
	fbMode := d.cfg.FallbackPolicy.Mode
	fbAllowUncertain := d.cfg.FallbackPolicy.AllowFallbackOnUncertain
	var fbChannels []string
	if hasCatPolicy && catPolicy.FallbackPolicy.Mode != "" {
		fbMode = catPolicy.FallbackPolicy.Mode
		fbAllowUncertain = catPolicy.FallbackPolicy.AllowFallbackOnUncertain
	}
	if req.FallbackMode != "" {
		fbMode = req.FallbackMode
	}
	if len(req.FallbackChannels) > 0 {
		fbChannels = deduplicateChannelNames(req.FallbackChannels)
	} else if hasCatPolicy && len(catPolicy.FallbackPolicy.FallbackChannels) > 0 {
		fbChannels = deduplicateChannelNames(catPolicy.FallbackPolicy.FallbackChannels)
	} else if len(d.cfg.FallbackPolicy.FallbackChannels) > 0 {
		fbChannels = deduplicateChannelNames(d.cfg.FallbackPolicy.FallbackChannels)
	}

	// 9. Resolve Recipient Destinations
	var resolvedDest map[string]string
	if snap.destinations != nil {
		var lookedUp map[string]string
		var destErr error
		func() {
			defer func() {
				if r := recover(); r != nil {
					destErr = &HandlerPanicError{Component: "DestinationResolver", Channel: recipientID, Value: r}
				}
			}()
			lookedUp, destErr = snap.destinations.ResolveDestinations(ctx, tenantID, recipientID)
		}()
		if destErr != nil {
			err := fmt.Errorf("%w: %w", ErrDestinationLookupFailed, destErr)
			emitOutcome(ChannelOutcome{
				NotificationID: ntfID,
				CorrelationID:  req.CorrelationID,
				TenantID:       tenantID,
				RecipientID:    recipientID,
				Outcome:        OutcomeRejected,
				Reason:         ReasonDestinationLookupFailed,
				FailureKind:    FailureLookup,
				Error:          err.Error(),
				Explanation:    "destination resolver lookup failed",
				DecidedAt:      now,
			}, err)
			return rep, errs
		}
		if len(lookedUp) > 0 {
			resolvedDest = make(map[string]string, len(lookedUp))
			for k, v := range lookedUp {
				resolvedDest[strings.ToLower(strings.TrimSpace(k))] = v
			}
		}
	}

	lookupChannelDest := func(chName, chKey string) string {
		if len(target.Destinations) > 0 {
			if v := target.Destinations[chName]; v != "" {
				return v
			}
			if v := target.Destinations[chKey]; v != "" {
				return v
			}
		}
		if len(req.Destinations) > 0 {
			if v := req.Destinations[chName]; v != "" {
				return v
			}
			if v := req.Destinations[chKey]; v != "" {
				return v
			}
		}
		if len(resolvedDest) > 0 {
			if v := resolvedDest[chKey]; v != "" {
				return v
			}
		}
		if prefs != nil && len(prefs.Destinations) > 0 {
			if v := prefs.Destinations[chName]; v != "" {
				return v
			}
			if v := prefs.Destinations[chKey]; v != "" {
				return v
			}
		}
		return ""
	}

	// Build allowed/excluded sets
	allowedSet := toLowerSet(req.AllowedChannels)
	excludedSet := toLowerSet(req.ExcludedChannels)
	tenantAllowedSet := toLowerSet(tenantPolicy.AllowedChannels)
	tenantDisabledSet := toLowerSet(tenantPolicy.DisabledChannels)

	// Helper to evaluate and (if !dryRun) execute a single channel
	processChannel := func(chName string, isFallback bool, primaryCh string) (ChannelOutcome, error) {
		chKey := strings.ToLower(strings.TrimSpace(chName))
		baseOut := ChannelOutcome{
			NotificationID:  ntfID,
			CorrelationID:   req.CorrelationID,
			TenantID:        tenantID,
			RecipientID:     recipientID,
			Channel:         chName,
			SelectionSource: selSource,
			IsFallback:      isFallback,
			PrimaryChannel:  primaryCh,
			DecidedAt:       now,
		}

		// Per-send AllowedChannels / ExcludedChannels
		if len(excludedSet) > 0 && excludedSet[chKey] {
			baseOut.Outcome = OutcomeSuppressed
			baseOut.Reason = ReasonChannelExcluded
			baseOut.Explanation = fmt.Sprintf("channel %q is in per-send ExcludedChannels", chName)
			return baseOut, nil
		}
		if len(allowedSet) > 0 && !allowedSet[chKey] {
			baseOut.Outcome = OutcomeSuppressed
			baseOut.Reason = ReasonChannelExcluded
			baseOut.Explanation = fmt.Sprintf("channel %q is not in per-send AllowedChannels", chName)
			return baseOut, nil
		}

		// Recipient per-channel opt-out (unless emergency override)
		if !isEmergency && prefs != nil && (prefs.ChannelOptOut[chName] || prefs.ChannelOptOut[chKey]) {
			baseOut.Outcome = OutcomeSuppressed
			if len(plannedEligible[recipientID]) > 0 && containsChannel(plannedEligible[recipientID], chName) {
				baseOut.Reason = ReasonOptedOutAfterPlan
			} else {
				baseOut.Reason = ReasonChannelOptOut
			}
			baseOut.Explanation = fmt.Sprintf("recipient opted out of channel %q", chName)
			return baseOut, nil
		}

		// Tenant channel restrictions
		if hasTenantPolicy {
			if tenantDisabledSet[chKey] || (len(tenantAllowedSet) > 0 && !tenantAllowedSet[chKey]) {
				baseOut.Outcome = OutcomeSuppressed
				baseOut.Reason = ReasonTenantChannelDisabled
				baseOut.Explanation = fmt.Sprintf("channel %q is disabled by tenant policy", chName)
				return baseOut, nil
			}
		}

		// Dispatcher channel registration & availability
		chCfg, regOK := snap.channels[chName]
		if !regOK {
			chCfg, regOK = snap.channels[chKey]
		}
		if !regOK {
			err := fmt.Errorf("%w: unknown channel %q", ErrDeliveryFailed, chName)
			baseOut.Outcome = OutcomeRejected
			baseOut.Reason = ReasonMissingHandler
			baseOut.FailureKind = FailureValidation
			baseOut.Attempts = 1
			baseOut.Error = fmt.Sprintf("unknown channel %q", chName)
			baseOut.Explanation = "no delivery handler is registered for channel"
			return baseOut, err
		}
		if !chCfg.Enabled {
			baseOut.Outcome = OutcomeSuppressed
			baseOut.Reason = ReasonChannelDisabled
			baseOut.Explanation = fmt.Sprintf("channel %q is administratively disabled", chName)
			return baseOut, nil
		}

		// Resolve destination for this channel
		rawDest := lookupChannelDest(chName, chKey)
		if rawDest == "" && chKey == "webhook" {
			if target.Metadata != nil && target.Metadata["webhook_url"] != "" {
				rawDest = target.Metadata["webhook_url"]
			} else if req.Metadata != nil && req.Metadata["webhook_url"] != "" {
				rawDest = req.Metadata["webhook_url"]
			}
		}
		if rawDest == "" {
			if target.RecipientAddress != "" {
				rawDest = target.RecipientAddress
			} else if req.RecipientAddress != "" {
				rawDest = req.RecipientAddress
			}
		}

		if chCfg.RequireDestination && strings.TrimSpace(rawDest) == "" {
			err := fmt.Errorf("%w: missing destination for channel %q", ErrInvalidDestination, chName)
			baseOut.Outcome = OutcomeRejected
			baseOut.Reason = ReasonMissingDestination
			baseOut.FailureKind = FailureValidation
			baseOut.Error = err.Error()
			baseOut.Explanation = "channel requires a destination address/token"
			return baseOut, err
		}

		normDest := strings.TrimSpace(rawDest)
		if chCfg.DestinationNormalizer != nil {
			var normErr error
			normDest, normErr = chCfg.DestinationNormalizer(chName, rawDest)
			if normErr != nil {
				err := fmt.Errorf("%w (%s): %w", ErrInvalidDestination, chName, normErr)
				baseOut.Outcome = OutcomeRejected
				baseOut.Reason = ReasonInvalidDestination
				baseOut.FailureKind = FailureValidation
				baseOut.Error = err.Error()
				baseOut.Explanation = "destination failed channel normalizer validation"
				return baseOut, err
			}
		} else if normDest != "" {
			if nd, normErr := DefaultNormalizeDestination(chName, normDest); normErr == nil {
				normDest = nd
			} else if chCfg.RequireDestination {
				err := fmt.Errorf("%w (%s): %w", ErrInvalidDestination, chName, normErr)
				baseOut.Outcome = OutcomeRejected
				baseOut.Reason = ReasonInvalidDestination
				baseOut.FailureKind = FailureValidation
				baseOut.Error = err.Error()
				baseOut.Explanation = "destination failed syntax validation"
				return baseOut, err
			}
		}

		baseOut.MaskedDestination = MaskDestination(chName, normDest)
		if d.cfg.IncludeSensitiveDiagnostics {
			baseOut.RawDestination = normDest
		}

		// Optional per-batch destination deduplication
		if seenDestinations != nil && d.cfg.DeduplicateDestinations && normDest != "" {
			destKey := chKey + "\x00" + normDest
			if seenDestinations[destKey] {
				baseOut.Outcome = OutcomeSuppressed
				baseOut.Reason = ReasonDuplicateRecipient
				baseOut.Explanation = "duplicate normalized channel destination in batch suppressed"
				return baseOut, nil
			}
			seenDestinations[destKey] = true
		}

		// Quiet-hours evaluation (unless authorized emergency)
		if !isEmergency {
			var qh *QuietHoursPolicy
			if prefs != nil && prefs.QuietHours != nil {
				qh = prefs.QuietHours
			} else if hasCatPolicy && catPolicy.QuietHours != nil {
				qh = catPolicy.QuietHours
			} else if hasTenantPolicy && tenantPolicy.QuietHours != nil {
				qh = tenantPolicy.QuietHours
			} else if d.cfg.QuietHours != nil {
				qh = d.cfg.QuietHours
			}
			if qh != nil && qh.Enabled {
				recipZone := strings.TrimSpace(target.TimeZone)
				if recipZone == "" {
					recipZone = strings.TrimSpace(req.TimeZone)
				}
				if recipZone == "" && prefs != nil {
					recipZone = strings.TrimSpace(prefs.TimeZone)
				}
				defZone := d.cfg.DefaultTimeZone
				if hasTenantPolicy && tenantPolicy.DefaultTimeZone != "" {
					defZone = tenantPolicy.DefaultTimeZone
				}
				qhDec := EvaluateQuietHours(now, *qh, chName, recipZone, defZone)
				if qhDec.Rejected {
					err := fmt.Errorf("%w: %s", ErrInvalidNotification, qhDec.Explanation)
					baseOut.Outcome = OutcomeRejected
					baseOut.Reason = qhDec.Reason
					baseOut.FailureKind = FailureValidation
					baseOut.Error = err.Error()
					baseOut.Explanation = qhDec.Explanation
					return baseOut, err
				}
				if qhDec.Deferred {
					baseOut.Outcome = OutcomeDeferred
					baseOut.Reason = qhDec.Reason
					baseOut.NextEligibleAt = qhDec.NextEligibleAt
					baseOut.Explanation = qhDec.Explanation
					return baseOut, nil
				}
			}
		}

		// Coalescing check
		coalesceWin := d.cfg.CoalesceWindow
		if hasCatPolicy && catPolicy.CoalesceWindow > 0 {
			coalesceWin = catPolicy.CoalesceWindow
		}
		if coalesceWin > 0 && strings.TrimSpace(req.CoalesceKey) != "" {
			cKey := BuildCoalesceKey(tenantID, recipientID, chName, req.CoalesceKey)
			coalesced, cErr := d.freqStore.CheckCoalesce(ctx, cKey, coalesceWin, now, !dryRun)
			if cErr != nil {
				baseOut.Outcome = OutcomeRejected
				baseOut.Reason = ReasonContextCanceledBeforeStart
				baseOut.Error = cErr.Error()
				return baseOut, cErr
			}
			if coalesced {
				baseOut.Outcome = OutcomeSuppressed
				baseOut.Reason = ReasonCoalesced
				baseOut.Explanation = "suppressed within burst coalescing window"
				return baseOut, nil
			}
		}

		// Frequency cap check
		var fcPolicy *FrequencyCapPolicy
		if prefs != nil && prefs.FrequencyCap != nil {
			fcPolicy = prefs.FrequencyCap
		} else if hasCatPolicy && catPolicy.FrequencyCap != nil {
			fcPolicy = catPolicy.FrequencyCap
		} else if hasTenantPolicy && tenantPolicy.FrequencyCap != nil {
			fcPolicy = tenantPolicy.FrequencyCap
		} else if d.cfg.FrequencyCap != nil {
			fcPolicy = d.cfg.FrequencyCap
		}
		if fcPolicy != nil && fcPolicy.MaxDeliveries > 0 && fcPolicy.Window > 0 {
			fKey := BuildFrequencyCapKey(tenantID, recipientID, chName, catName, *fcPolicy)
			allowed, nextAt, fErr := d.freqStore.CheckFrequencyCap(ctx, fKey, *fcPolicy, now, !dryRun)
			if fErr != nil {
				baseOut.Outcome = OutcomeRejected
				baseOut.Reason = ReasonContextCanceledBeforeStart
				baseOut.Error = fErr.Error()
				return baseOut, fErr
			}
			if !allowed {
				baseOut.NextEligibleAt = nextAt
				baseOut.Reason = ReasonFrequencyCapExceeded
				baseOut.Explanation = fmt.Sprintf("frequency cap exceeded (%d per %s)", fcPolicy.MaxDeliveries, fcPolicy.Window)
				if fcPolicy.DeferOnCap {
					baseOut.Outcome = OutcomeDeferred
				} else {
					baseOut.Outcome = OutcomeSuppressed
				}
				return baseOut, nil
			}
		}

		// Content Rendering / Localization & Per-Channel Safe Markdown Formatting
		locale := strings.TrimSpace(target.Locale)
		if locale == "" {
			locale = strings.TrimSpace(req.Locale)
		}
		if locale == "" && prefs != nil {
			locale = strings.TrimSpace(prefs.Locale)
		}
		title := req.Title
		body := req.Body
		mdSource := req.MarkdownBody
		htmlBody := ""
		markdownBody := ""
		contentType := ""
		multipartAlt := false
		actionURL := req.ActionURL
		mergedMeta := cloneStringMap(req.Metadata)
		for k, v := range target.Metadata {
			if mergedMeta == nil {
				mergedMeta = make(map[string]string)
			}
			mergedMeta[k] = v
		}

		if snap.renderer != nil {
			var rendered RenderedContent
			var rendErr error
			func() {
				defer func() {
					if r := recover(); r != nil {
						rendErr = &HandlerPanicError{Component: "ContentRenderer", Channel: chName, Value: r}
					}
				}()
				rendered, rendErr = snap.renderer.RenderContent(ctx, RenderRequest{
					TenantID:     tenantID,
					RecipientID:  recipientID,
					Channel:      chName,
					Category:     catName,
					Locale:       locale,
					TemplateID:   req.TemplateID,
					Title:        title,
					Body:         body,
					MarkdownBody: mdSource,
					ActionURL:    actionURL,
					Payload:      cloneAnyPayload(req.Payload),
					Metadata:     cloneStringMap(mergedMeta),
				})
			}()
			if rendErr != nil {
				err := fmt.Errorf("%w (%s): %w", ErrRenderFailed, chName, rendErr)
				baseOut.Outcome = OutcomeRejected
				baseOut.Reason = ReasonRenderFailed
				baseOut.FailureKind = FailureRender
				baseOut.Error = err.Error()
				baseOut.Explanation = "content rendering failed; refusing to send incomplete content"
				return baseOut, err
			}
			if strings.TrimSpace(rendered.Title) == "" && strings.TrimSpace(rendered.Body) == "" &&
				strings.TrimSpace(rendered.HTMLBody) == "" && strings.TrimSpace(rendered.MarkdownBody) == "" {
				err := fmt.Errorf("%w (%s): renderer returned empty title and body", ErrRenderFailed, chName)
				baseOut.Outcome = OutcomeRejected
				baseOut.Reason = ReasonRenderFailed
				baseOut.FailureKind = FailureRender
				baseOut.Error = err.Error()
				baseOut.Explanation = "renderer returned empty content"
				return baseOut, err
			}
			if rendered.Title != "" {
				title = rendered.Title
			}
			if rendered.Body != "" {
				body = rendered.Body
			}
			htmlBody = rendered.HTMLBody
			markdownBody = rendered.MarkdownBody
			contentType = rendered.ContentType
			multipartAlt = rendered.MultipartAlternative
			if rendered.ActionURL != "" {
				actionURL = rendered.ActionURL
			}
			for k, v := range rendered.Metadata {
				if mergedMeta == nil {
					mergedMeta = make(map[string]string)
				}
				mergedMeta[k] = v
			}
		} else if strings.TrimSpace(mdSource) != "" {
			formatted := FormatMarkdownForChannel(chName, title, mdSource, actionURL)
			title = formatted.Title
			if body == "" {
				body = formatted.TextBody
			}
			htmlBody = formatted.HTMLBody
			markdownBody = formatted.MarkdownBody
			actionURL = formatted.ActionURL
			contentType = formatted.ContentType
			multipartAlt = formatted.MultipartAlternative
		}

		if isInAppChannelName(chName) {
			rcCopy := RenderedContent{
				Title:                title,
				Body:                 body,
				HTMLBody:             htmlBody,
				MarkdownBody:         markdownBody,
				ActionURL:            actionURL,
				ContentType:          contentType,
				MultipartAlternative: multipartAlt,
			}
			rep.renderedInApp = &rcCopy
		}

		// Per-channel outbound token-bucket rate limiter (evaluated per channel without blocking sibling channels)
		d.cfgMu.RLock()
		rl := d.rateLimiter
		d.cfgMu.RUnlock()
		if rl != nil && !dryRun {
			allowed, retryAfter := rl.Reserve(chName, now)
			if !allowed {
				baseOut.Reason = ReasonChannelRateLimited
				baseOut.Explanation = fmt.Sprintf("outbound rate limit exceeded for channel %q", chName)
				if retryAfter > 0 {
					nextAt := now.Add(retryAfter)
					baseOut.NextEligibleAt = &nextAt
					baseOut.Outcome = OutcomeDeferred
				} else {
					baseOut.Outcome = OutcomeSuppressed
				}
				return baseOut, nil
			}
		}

		// Idempotency check / reservation
		var scopedIdempKey string
		if strings.TrimSpace(req.IdempotencyKey) != "" {
			scopedIdempKey = BuildIdempotencyKey(tenantID, recipientID, chName, req.IdempotencyKey)
			if dryRun {
				rec, exists, iErr := d.idempStore.Check(ctx, scopedIdempKey, now)
				if iErr != nil {
					baseOut.Outcome = OutcomeRejected
					baseOut.Reason = ReasonContextCanceledBeforeStart
					baseOut.Error = iErr.Error()
					return baseOut, iErr
				}
				if exists {
					if rec.InFlight {
						baseOut.Outcome = OutcomeSuppressed
						baseOut.Reason = ReasonIdempotencyInFlight
						baseOut.Explanation = "idempotency key is currently in flight"
						return baseOut, nil
					}
					if rec.Status == OutcomeAccepted || rec.Status == OutcomeConfirmed {
						baseOut.Outcome = OutcomeSuppressed
						baseOut.Reason = ReasonDuplicateIdempotencyKey
						baseOut.AttemptID = rec.AttemptID
						baseOut.ProviderMessageID = rec.ProviderMessageID
						baseOut.Explanation = "idempotency key already completed"
						return baseOut, nil
					}
					if rec.Status == OutcomeUncertain && !req.ForceRetryUncertain {
						baseOut.Outcome = OutcomeUncertain
						baseOut.Reason = ReasonIdempotencyUncertainPrior
						baseOut.AttemptID = rec.AttemptID
						baseOut.Explanation = "prior attempt with this idempotency key had an uncertain outcome"
						return baseOut, ErrUncertainDelivery
					}
				}
			} else {
				status, rec, iErr := d.idempStore.Reserve(ctx, scopedIdempKey, now, d.cfg.IdempotencyTTL, req.ForceRetryUncertain)
				if iErr != nil {
					baseOut.Outcome = OutcomeRejected
					baseOut.Reason = ReasonContextCanceledBeforeStart
					baseOut.Error = iErr.Error()
					return baseOut, iErr
				}
				switch status {
				case IdempotencyAlreadyCompleted:
					baseOut.Outcome = OutcomeSuppressed
					baseOut.Reason = ReasonDuplicateIdempotencyKey
					baseOut.AttemptID = rec.AttemptID
					baseOut.ProviderMessageID = rec.ProviderMessageID
					baseOut.Explanation = "duplicate idempotency key suppressed"
					return baseOut, nil
				case IdempotencyInFlight:
					baseOut.Outcome = OutcomeSuppressed
					baseOut.Reason = ReasonIdempotencyInFlight
					baseOut.Explanation = "concurrent attempt with same idempotency key is already in flight"
					return baseOut, nil
				case IdempotencyUncertainPrior:
					baseOut.Outcome = OutcomeUncertain
					baseOut.Reason = ReasonIdempotencyUncertainPrior
					baseOut.AttemptID = rec.AttemptID
					baseOut.FailureKind = FailureUncertain
					baseOut.Error = ErrUncertainDelivery.Error()
					baseOut.Explanation = "prior attempt with same idempotency key left an uncertain outcome; refusing automatic resend"
					return baseOut, ErrUncertainDelivery
				}
			}
		}

		if dryRun {
			baseOut.Outcome = OutcomePlanned
			baseOut.Reason = ReasonEligible
			baseOut.Explanation = "eligible for delivery"
			return baseOut, nil
		}

		// Execute channel handler with bounded admission and retries
		out, execErr := d.executeChannelWithRetry(
			ctx, snap, chCfg, hasCatPolicy, catPolicy, req, recipientID, ntfID, normDest, locale,
			RenderedContent{
				Title:                title,
				Body:                 body,
				HTMLBody:             htmlBody,
				MarkdownBody:         markdownBody,
				ActionURL:            actionURL,
				ContentType:          contentType,
				MultipartAlternative: multipartAlt,
			},
			mergedMeta, baseOut,
		)
		if scopedIdempKey != "" {
			switch out.Outcome {
			case OutcomeAccepted, OutcomeConfirmed, OutcomeUncertain:
				_ = d.idempStore.Commit(ctx, scopedIdempKey, out.Outcome, out.AttemptID, out.ProviderMessageID, time.Now().UTC(), d.cfg.IdempotencyTTL)
			default:
				_ = d.idempStore.Release(ctx, scopedIdempKey)
			}
		}
		return out, execErr
	}

	// Execute primary channels and apply explicit fallback policy if configured
	if fbMode == FallbackNone || len(fbChannels) == 0 {
		for _, chName := range primaryChannels {
			out, err := processChannel(chName, false, "")
			emitOutcome(out, err)
		}
		return rep, errs
	}

	// Fallback-enabled execution: build ordered chain of primary + fallback channels
	chain := append([]string(nil), primaryChannels...)
	primaryName := chain[0]
	for _, fbCh := range fbChannels {
		if !containsChannel(chain, fbCh) {
			chain = append(chain, fbCh)
		}
	}

	for idx, chName := range chain {
		isFB := idx > 0
		pName := ""
		if isFB {
			pName = primaryName
		}
		out, err := processChannel(chName, isFB, pName)
		if dryRun {
			emitOutcome(out, err)
			if out.Outcome == OutcomePlanned || out.Outcome == OutcomeDeferred {
				break
			}
			if !shouldTriggerFallback(fbMode, fbAllowUncertain, out) {
				break
			}
			continue
		}

		if out.Outcome == OutcomeAccepted || out.Outcome == OutcomeConfirmed || out.Outcome == OutcomeDeferred {
			emitOutcome(out, nil)
			break
		}

		canFallback := idx+1 < len(chain) && shouldTriggerFallback(fbMode, fbAllowUncertain, out)
		if canFallback {
			// Record primary outcome without failing the overall recipient if a fallback channel succeeds
			emitOutcome(out, nil)
			nextCh := chain[idx+1]
			d.fallbacksTotal.Add(1)
			d.safeObserve(func() {
				if snap.hooks.OnFallback != nil {
					snap.hooks.OnFallback(tenantID, recipientID, chName, nextCh, out.Reason)
				}
			})
			continue
		}

		emitOutcome(out, err)
		break
	}

	return rep, errs
}

func shouldTriggerFallback(mode FallbackMode, allowUncertain bool, out ChannelOutcome) bool {
	if out.Outcome == OutcomeUncertain {
		return allowUncertain
	}
	switch mode {
	case FallbackOnPolicyOrPreHandoff:
		return out.Outcome == OutcomeSuppressed || out.Outcome == OutcomeRejected
	case FallbackOnPermanentFailure:
		return out.Outcome == OutcomeSuppressed || out.Outcome == OutcomeRejected || out.Outcome == OutcomeFailedPermanent
	case FallbackOnTransientExhausted:
		return out.Outcome == OutcomeSuppressed || out.Outcome == OutcomeRejected || out.Outcome == OutcomeFailedPermanent || out.Outcome == OutcomeFailedTransient
	default:
		return false
	}
}

func (d *Dispatcher) acquireHandlerSlot(ctx context.Context, snap *registrySnapshot, tenantID, category string) error {
	select {
	case d.sem <- struct{}{}:
		return nil
	default:
	}

	if d.cfg.OverloadPolicy == OverloadWait {
		select {
		case d.sem <- struct{}{}:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	d.overloadsTotal.Add(1)
	d.safeObserve(func() {
		if snap.hooks.OnOverload != nil {
			snap.hooks.OnOverload(tenantID, category, d.cfg.OverloadPolicy)
		}
	})
	return ErrOverloaded
}

func (d *Dispatcher) releaseHandlerSlot() {
	<-d.sem
}

func (d *Dispatcher) executeChannelWithRetry(
	ctx context.Context,
	snap *registrySnapshot,
	chCfg ChannelConfig,
	hasCatPolicy bool,
	catPolicy CategoryPolicy,
	req Request,
	recipientID string,
	ntfID string,
	normDest string,
	locale string,
	rendered RenderedContent,
	metadata map[string]string,
	baseOut ChannelOutcome,
) (ChannelOutcome, error) {
	if err := d.acquireHandlerSlot(ctx, snap, req.TenantID, req.Category); err != nil {
		if errors.Is(err, ErrOverloaded) && d.cfg.OverloadPolicy == OverloadHandOff && snap.outbox != nil {
			stageErr := snap.outbox.Stage(ctx, OutboxRecord{
				SchemaVersion: OutboxSchemaVersion,
				OutboxID:      d.nextID("obx"),
				TenantID:      req.TenantID,
				CorrelationID: req.CorrelationID,
				State:         OutboxStatePersisted,
				Request:       req.Clone(),
				StagedAt:      time.Now().UTC(),
			})
			if stageErr == nil {
				baseOut.Outcome = OutcomeDeferred
				baseOut.Reason = ReasonOverloaded
				baseOut.Explanation = "dispatcher concurrency saturated; handed off to OutboxStore"
				return baseOut, nil
			}
		}
		baseOut.Outcome = OutcomeRejected
		if errors.Is(err, ErrOverloaded) {
			baseOut.Reason = ReasonOverloaded
		} else {
			baseOut.Reason = ReasonContextCanceledBeforeStart
		}
		baseOut.FailureKind = FailureValidation
		baseOut.Error = err.Error()
		baseOut.Explanation = "failed to acquire bounded handler concurrency slot"
		return baseOut, err
	}
	defer d.releaseHandlerSlot()

	d.inFlight.Add(1)
	defer d.inFlight.Add(-1)

	retryPol := d.cfg.RetryPolicy
	if hasCatPolicy && catPolicy.RetryPolicy != nil {
		retryPol = *catPolicy.RetryPolicy
	}
	if chCfg.RetryPolicy != nil {
		retryPol = *chCfg.RetryPolicy
	}
	maxAttempts := retryPol.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}

	startedAt := time.Now().UTC()
	attemptID := d.nextID("att")
	baseOut.AttemptID = attemptID

	var lastErr error
	var lastRes HandlerResult
	var lastKind FailureKind
	var panicked bool

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		nowAttempt := time.Now().UTC()

		// Check cancellation before starting attempt
		if err := ctx.Err(); err != nil {
			if attempt == 1 {
				baseOut.Outcome = OutcomeRejected
				baseOut.Reason = ReasonContextCanceledBeforeStart
				baseOut.FailureKind = FailureValidation
				baseOut.Error = err.Error()
				baseOut.DecidedAt = nowAttempt
				return baseOut, err
			}
			lastErr = err
			break
		}

		// Check notification expiry before starting attempt
		if req.ExpiresAt != nil && !nowAttempt.Before(*req.ExpiresAt) {
			if attempt == 1 {
				err := fmt.Errorf("%w: expired before handler attempt", ErrNotificationExpired)
				baseOut.Outcome = OutcomeRejected
				baseOut.Reason = ReasonExpired
				baseOut.FailureKind = FailureValidation
				baseOut.Error = err.Error()
				baseOut.DecidedAt = nowAttempt
				return baseOut, err
			}
			lastErr = ErrNotificationExpired
			break
		}

		baseOut.Attempts = attempt

		// Construct an isolated DeliveryEnvelope deep copy for this attempt
		env := DeliveryEnvelope{
			NotificationID:       ntfID,
			AttemptID:            attemptID,
			CorrelationID:        req.CorrelationID,
			IdempotencyKey:       req.IdempotencyKey,
			TenantID:             req.TenantID,
			RecipientID:          recipientID,
			Channel:              chCfg.Name,
			Destination:          normDest,
			Category:             req.Category,
			Priority:             req.Priority,
			Locale:               locale,
			Title:                rendered.Title,
			Body:                 rendered.Body,
			HTMLBody:             rendered.HTMLBody,
			MarkdownBody:         rendered.MarkdownBody,
			ActionURL:            rendered.ActionURL,
			ContentType:          rendered.ContentType,
			MultipartAlternative: rendered.MultipartAlternative,
			Payload:              cloneAnyPayload(req.Payload),
			Metadata:             cloneStringMap(metadata),
			AttemptNumber:        attempt,
			MaxAttempts:          maxAttempts,
			DispatchedAt:         nowAttempt,
			ExpiresAt:            req.ExpiresAt,
		}

		d.safeObserve(func() {
			if snap.hooks.OnAttemptStart != nil {
				obsEnv := env
				if !d.cfg.IncludeSensitiveDiagnostics {
					obsEnv.Destination = baseOut.MaskedDestination
					obsEnv.Metadata = RedactMetadata(obsEnv.Metadata)
				}
				snap.hooks.OnAttemptStart(obsEnv)
			}
		})

		pooledCtx := reentrantCtxPool.Get().(*reentrantCtx)
		pooledCtx.Context = ctx
		var attemptCtx context.Context = pooledCtx
		var cancelAttempt context.CancelFunc
		if retryPol.AttemptTimeout > 0 {
			attemptCtx, cancelAttempt = context.WithTimeout(pooledCtx, retryPol.AttemptTimeout)
		}

		var res HandlerResult
		var hErr error
		panicked = false
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
					d.handlerPanicsTotal.Add(1)
					hErr = &HandlerPanicError{
						Component: "DeliveryHandler",
						Channel:   chCfg.Name,
						Value:     r,
					}
				}
			}()
			res, hErr = chCfg.Handler.Deliver(attemptCtx, env)
		}()

		attemptCtxErr := attemptCtx.Err()
		if cancelAttempt != nil {
			cancelAttempt()
		}
		pooledCtx.Context = nil
		reentrantCtxPool.Put(pooledCtx)

		if hErr == nil {
			lastRes = res
			lastErr = nil
			break
		}

		lastRes = res
		lastErr = hErr
		lastKind, _ = classifyHandlerError(hErr, res, attemptCtxErr, panicked)

		// Never retry permanent failures, panics, or uncertain outcomes (unless RetryOnUncertain is explicitly enabled)
		if lastKind == FailurePermanent || (lastKind == FailureUncertain && !retryPol.RetryOnUncertain) {
			break
		}

		if attempt < maxAttempts {
			_, retryAfter := classifyHandlerError(hErr, res, attemptCtxErr, panicked)
			delay := retryPol.ComputeBackoff(attempt, retryAfter, uint64(attempt)+d.idSeq.Load())

			// Check elapsed-time budget, notification expiry, and context deadline before sleeping
			elapsed := time.Since(startedAt)
			if retryPol.MaxElapsedTime > 0 && elapsed+delay > retryPol.MaxElapsedTime {
				break
			}
			if req.ExpiresAt != nil && time.Now().UTC().Add(delay).After(*req.ExpiresAt) {
				break
			}
			if dl, ok := ctx.Deadline(); ok && time.Now().Add(delay).After(dl) {
				break
			}

			d.retriesTotal.Add(1)
			d.safeObserve(func() {
				if snap.hooks.OnRetry != nil {
					obsEnv := env
					if !d.cfg.IncludeSensitiveDiagnostics {
						obsEnv.Destination = baseOut.MaskedDestination
						obsEnv.Metadata = RedactMetadata(obsEnv.Metadata)
					}
					snap.hooks.OnRetry(obsEnv, delay, hErr)
				}
			})

			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				// Cancellation during backoff sleep (between attempts) leaves the previous transient error
				// rather than mid-handler uncertainty.
				attempt = maxAttempts
			case <-timer.C:
			}
		}
	}

	finishedAt := time.Now().UTC()
	baseOut.Duration = finishedAt.Sub(startedAt)
	baseOut.DecidedAt = finishedAt
	baseOut.ProviderMessageID = lastRes.ProviderMessageID
	baseOut.Panicked = panicked

	if lastErr == nil {
		if lastRes.Confirmed {
			baseOut.Outcome = OutcomeConfirmed
			baseOut.Reason = ReasonHandlerConfirmed
			baseOut.Explanation = "handler confirmed delivery"
		} else {
			baseOut.Outcome = OutcomeAccepted
			baseOut.Reason = ReasonHandlerAccepted
			baseOut.Explanation = "handler accepted notification for delivery"
		}
		d.safeObserve(func() {
			if snap.hooks.OnAttemptComplete != nil {
				snap.hooks.OnAttemptComplete(baseOut)
			}
		})
		return baseOut, nil
	}

	baseOut.FailureKind = lastKind
	baseOut.Error = lastErr.Error()
	var retErr error

	switch lastKind {
	case FailureUncertain:
		baseOut.Outcome = OutcomeUncertain
		if panicked {
			baseOut.Reason = ReasonHandlerPanicked
			baseOut.Explanation = "handler panicked during execution; downstream delivery state is uncertain"
		} else if errors.Is(lastErr, context.DeadlineExceeded) || errors.Is(lastErr, context.Canceled) {
			baseOut.Reason = ReasonHandlerTimeoutOrCanceled
			baseOut.Explanation = "context canceled or timed out during handler execution; delivery state is uncertain"
		} else {
			baseOut.Reason = ReasonHandlerUncertain
			baseOut.Explanation = "handler reported uncertain delivery outcome"
		}
		retErr = fmt.Errorf("%w (%s): %w", ErrUncertainDelivery, chCfg.Name, lastErr)
	case FailurePermanent:
		baseOut.Outcome = OutcomeFailedPermanent
		baseOut.Reason = ReasonHandlerPermanentFailure
		baseOut.Explanation = "non-retryable permanent handler failure"
		retErr = fmt.Errorf("%w (%s): %w", ErrDeliveryFailed, chCfg.Name, lastErr)
	default:
		baseOut.Outcome = OutcomeFailedTransient
		baseOut.Reason = ReasonHandlerTransientFailure
		baseOut.Explanation = "transient handler failure exhausted retry policy"
		retErr = fmt.Errorf("%w (%s): %w", ErrDeliveryFailed, chCfg.Name, lastErr)
	}

	d.safeObserve(func() {
		if snap.hooks.OnAttemptComplete != nil {
			snap.hooks.OnAttemptComplete(baseOut)
		}
	})
	return baseOut, retErr
}

func classifyHandlerError(err error, res HandlerResult, attemptCtxErr error, panicked bool) (FailureKind, time.Duration) {
	if panicked {
		return FailureUncertain, 0
	}
	if errors.Is(err, ErrUncertainDelivery) {
		return FailureUncertain, 0
	}
	var hfe *HandlerFailureError
	if errors.As(err, &hfe) {
		ra := hfe.RetryAfter
		if res.RetryAfter > 0 {
			ra = res.RetryAfter
		}
		return hfe.Kind, ra
	}
	// If the attempt context was canceled or timed out while the handler was running,
	// downstream state is uncertain!
	if attemptCtxErr != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return FailureUncertain, 0
	}
	if res.Retryable != nil {
		if *res.Retryable {
			return FailureTransient, res.RetryAfter
		}
		return FailurePermanent, 0
	}
	return FailureTransient, res.RetryAfter
}

// StartAsync explicitly starts the bounded background worker pool for EnqueueAsync.
func (d *Dispatcher) StartAsync(cfg AsyncConfig) error {
	if d.closed.Load() {
		return ErrDispatcherClosed
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 2
	}
	if cfg.QueueCapacity <= 0 {
		cfg.QueueCapacity = 128
	}
	if cfg.OverloadPolicy == "" {
		cfg.OverloadPolicy = d.cfg.OverloadPolicy
	}

	d.asyncMu.Lock()
	defer d.asyncMu.Unlock()
	if d.asyncStarted {
		return nil
	}
	d.asyncQueue = make(chan asyncTask, cfg.QueueCapacity)
	d.asyncStop = make(chan struct{})
	d.asyncWorkers = cfg.Workers
	d.asyncPolicy = cfg.OverloadPolicy
	d.asyncStarted = true

	for i := 0; i < cfg.Workers; i++ {
		d.asyncWg.Add(1)
		go d.runAsyncWorker(d.asyncQueue, d.asyncStop)
	}
	return nil
}

func (d *Dispatcher) runAsyncWorker(q <-chan asyncTask, stop <-chan struct{}) {
	defer d.asyncWg.Done()
	for {
		select {
		case task, ok := <-q:
			if !ok {
				return
			}
			wCtx := context.WithValue(task.ctx, reentrantMarkerKey{}, true)
			rep, err := d.Send(wCtx, task.req)
			task.receipt.report = rep
			task.receipt.err = err
			close(task.receipt.done)
		case <-stop:
			// Drain remaining queued tasks before exiting
			for {
				select {
				case task, ok := <-q:
					if !ok {
						return
					}
					wCtx := context.WithValue(task.ctx, reentrantMarkerKey{}, true)
					rep, err := d.Send(wCtx, task.req)
					task.receipt.report = rep
					task.receipt.err = err
					close(task.receipt.done)
				default:
					return
				}
			}
		}
	}
}

// EnqueueAsync admits a Request to the explicitly started bounded async worker pool.
func (d *Dispatcher) EnqueueAsync(ctx context.Context, req Request) (*AsyncReceipt, error) {
	if d.closed.Load() {
		return nil, ErrDispatcherClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := d.validateRequestEnvelope(req); err != nil {
		return nil, err
	}

	d.asyncMu.Lock()
	started := d.asyncStarted
	q := d.asyncQueue
	pol := d.asyncPolicy
	d.asyncMu.Unlock()

	if !started || q == nil {
		return nil, ErrAsyncNotStarted
	}

	receipt := &AsyncReceipt{
		ReceiptID: d.nextID("asy"),
		done:      make(chan struct{}),
	}
	task := asyncTask{
		ctx:     ctx,
		req:     req.Clone(),
		receipt: receipt,
	}

	select {
	case q <- task:
		return receipt, nil
	default:
	}

	if pol == OverloadWait {
		if ctx.Value(reentrantMarkerKey{}) != nil {
			return nil, ErrOverloaded
		}
		select {
		case q <- task:
			return receipt, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	snap := d.snap.Load()
	d.overloadsTotal.Add(1)
	d.safeObserve(func() {
		if snap.hooks.OnOverload != nil {
			snap.hooks.OnOverload(req.TenantID, req.Category, pol)
		}
	})

	if pol == OverloadHandOff && snap.outbox != nil {
		err := snap.outbox.Stage(ctx, OutboxRecord{
			SchemaVersion: OutboxSchemaVersion,
			OutboxID:      receipt.ReceiptID,
			TenantID:      req.TenantID,
			CorrelationID: req.CorrelationID,
			State:         OutboxStatePersisted,
			Request:       req.Clone(),
			StagedAt:      time.Now().UTC(),
		})
		if err != nil {
			return nil, err
		}
		close(receipt.done)
		return receipt, nil
	}

	return nil, ErrOverloaded
}

// ProcessOutboxPending claims up to limit pending records from the configured OutboxStore,
// marks each OutboxStateAttempted BEFORE handler invocation (so crashes leave an auditable
// OutboxStateUncertain record rather than silently re-sending), re-evaluates fresh preferences,
// expiry, and quiet hours, and records the final state.
func (d *Dispatcher) ProcessOutboxPending(ctx context.Context, limit int) (int, error) {
	if d.closed.Load() {
		return 0, ErrDispatcherClosed
	}
	snap := d.snap.Load()
	if snap.outbox == nil {
		return 0, errors.New("notify: no OutboxStore configured")
	}
	now := time.Now().UTC()
	records, err := snap.outbox.ClaimPending(ctx, limit, now)
	if err != nil {
		return 0, err
	}
	processed := 0
	var errs []error
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if err := snap.outbox.MarkAttempted(ctx, rec.OutboxID, time.Now().UTC()); err != nil {
			errs = append(errs, err)
			continue
		}
		req := rec.Request.Clone()
		req.Now = time.Time{} // Force fresh time evaluation for expiry and quiet hours
		rep, sendErr := d.Send(ctx, req)
		state := OutboxStateCompleted
		errStr := ""
		if sendErr != nil {
			errStr = sendErr.Error()
		}
		switch {
		case rep.UncertainCount > 0 || errors.Is(sendErr, ErrUncertainDelivery):
			state = OutboxStateUncertain
		case rep.AcceptedCount > 0 || rep.ConfirmedCount > 0:
			state = OutboxStateCompleted
		case rep.DeferredCount > 0:
			state = OutboxStateDeferred
		case rep.SuppressedCount > 0 && rep.FailedCount == 0 && rep.RejectedCount == 0:
			state = OutboxStateSuppressed
		default:
			state = OutboxStateFailed
		}
		if cErr := snap.outbox.Complete(ctx, rec.OutboxID, state, &rep, errStr, time.Now().UTC()); cErr != nil {
			errs = append(errs, cErr)
		}
		processed++
	}
	return processed, errors.Join(errs...)
}

// Shutdown gracefully stops accepting new dispatches and waits for in-flight handlers and
// async workers to drain up to ctx.Done(). Repeated calls are safe and idempotent.
func (d *Dispatcher) Shutdown(ctx context.Context) error {
	if ctx != nil && ctx.Value(reentrantMarkerKey{}) != nil {
		return ErrReentrantShutdown
	}
	if ctx == nil {
		ctx = context.Background()
	}
	wasAlreadyClosed := d.closed.Swap(true)

	d.asyncMu.Lock()
	if d.asyncStarted && d.asyncStop != nil {
		select {
		case <-d.asyncStop:
		default:
			close(d.asyncStop)
		}
	}
	d.asyncMu.Unlock()

	done := make(chan struct{})
	go func() {
		d.asyncWg.Wait()
		for d.inFlight.Load() > 0 {
			time.Sleep(1 * time.Millisecond)
		}
		close(done)
	}()

	var err error
	select {
	case <-done:
	case <-ctx.Done():
		err = ctx.Err()
	}

	if !wasAlreadyClosed {
		snap := d.snap.Load()
		d.safeObserve(func() {
			if snap.hooks.OnShutdown != nil {
				snap.hooks.OnShutdown(d.Stats())
			}
		})
	}
	return err
}

// Close is an alias for Shutdown.
func (d *Dispatcher) Close(ctx context.Context) error {
	return d.Shutdown(ctx)
}

// InboxStore returns the active InboxStore used by the Dispatcher.
func (d *Dispatcher) InboxStore() InboxStore {
	return d.inboxStore
}

// ChannelRateLimiter returns the per-channel outbound rate limiter, if configured.
func (d *Dispatcher) ChannelRateLimiter() *ChannelRateLimiter {
	d.cfgMu.RLock()
	rl := d.rateLimiter
	d.cfgMu.RUnlock()
	return rl
}

// SetChannelRateLimiter sets or replaces the per-channel outbound token-bucket rate limiter.
func (d *Dispatcher) SetChannelRateLimiter(rl *ChannelRateLimiter) {
	d.cfgMu.Lock()
	d.rateLimiter = rl
	d.cfgMu.Unlock()
}

// ListInboxPage returns a paginated, tenant-isolated slice of notifications for (tenantID, recipientID).
func (d *Dispatcher) ListInboxPage(tenantID, recipientID string, opts InboxPageOptions) (InboxPage, error) {
	if d.inboxStore == nil {
		return InboxPage{}, nil
	}
	return d.inboxStore.ListInboxPage(tenantID, recipientID, opts)
}

// UnreadCount returns the active unread notification count for (tenantID, recipientID).
func (d *Dispatcher) UnreadCount(tenantID, recipientID string) int {
	if d.inboxStore == nil {
		return 0
	}
	n, err := d.inboxStore.UnreadCount(tenantID, recipientID)
	if err != nil {
		return 0
	}
	return n
}

// MarkUnread marks notificationID as unread for (tenantID, recipientID).
func (d *Dispatcher) MarkUnread(tenantID, recipientID, notificationID string) bool {
	if d.inboxStore == nil {
		return false
	}
	ok, err := d.inboxStore.MarkUnread(tenantID, recipientID, notificationID)
	return err == nil && ok
}

// MarkAllRead marks all active unread notifications for (tenantID, recipientID) as read, returning the updated count.
func (d *Dispatcher) MarkAllRead(tenantID, recipientID string) int {
	if d.inboxStore == nil {
		return 0
	}
	n, err := d.inboxStore.MarkAllRead(tenantID, recipientID, time.Now().UTC())
	if err != nil {
		return 0
	}
	return n
}

// Dismiss marks notificationID as dismissed for (tenantID, recipientID).
func (d *Dispatcher) Dismiss(tenantID, recipientID, notificationID string) bool {
	if d.inboxStore == nil {
		return false
	}
	ok, err := d.inboxStore.Dismiss(tenantID, recipientID, notificationID)
	return err == nil && ok
}

// PruneExpiredInbox removes expired notifications at or before now, returning the pruned count.
func (d *Dispatcher) PruneExpiredInbox(now time.Time) int {
	if d.inboxStore == nil {
		return 0
	}
	n, err := d.inboxStore.PruneExpired(now)
	if err != nil {
		return 0
	}
	return n
}

// ListForRecipient returns notifications belonging exclusively to recipientID, newest first.
func (d *Dispatcher) ListForRecipient(recipientID string, unreadOnly bool) []Notification {
	return d.ListForTenantRecipient("", recipientID, unreadOnly)
}

// ListForTenantRecipient returns notifications belonging exclusively to (tenantID, recipientID), newest first.
func (d *Dispatcher) ListForTenantRecipient(tenantID, recipientID string, unreadOnly bool) []Notification {
	if d.inboxStore == nil {
		return nil
	}
	if !unreadOnly {
		items, err := d.inboxStore.ListInbox(tenantID, recipientID)
		if err != nil {
			return nil
		}
		return items
	}
	var all []Notification
	cursor := ""
	for {
		page, err := d.inboxStore.ListInboxPage(tenantID, recipientID, InboxPageOptions{
			Limit:      500,
			Cursor:     cursor,
			UnreadOnly: true,
		})
		if err != nil {
			break
		}
		all = append(all, page.Items...)
		if !page.HasMore || page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return all
}

// GetForRecipient retrieves a single notification if and only if it belongs to recipientID.
func (d *Dispatcher) GetForRecipient(recipientID, notificationID string) (Notification, error) {
	return d.GetForTenantRecipient("", recipientID, notificationID)
}

// GetForTenantRecipient retrieves a single notification enforcing both tenant and recipient isolation.
func (d *Dispatcher) GetForTenantRecipient(tenantID, recipientID, notificationID string) (Notification, error) {
	if d.inboxStore == nil {
		return Notification{}, ErrNotFound
	}
	if det, ok := d.inboxStore.(inboxDetailAccessor); ok {
		return det.getDetailed(tenantID, recipientID, notificationID)
	}
	items, err := d.inboxStore.ListInbox(tenantID, recipientID)
	if err != nil {
		return Notification{}, err
	}
	for _, it := range items {
		if it.ID == notificationID {
			return it, nil
		}
	}
	return Notification{}, ErrNotFound
}

// MarkReadForRecipient marks notificationID as read if and only if it belongs to recipientID.
func (d *Dispatcher) MarkReadForRecipient(recipientID, notificationID string) (Notification, error) {
	return d.MarkReadForTenantRecipient("", recipientID, notificationID)
}

// MarkReadForTenantRecipient marks notificationID as read enforcing both tenant and recipient isolation.
func (d *Dispatcher) MarkReadForTenantRecipient(tenantID, recipientID, notificationID string) (Notification, error) {
	if d.inboxStore == nil {
		return Notification{}, ErrNotFound
	}
	now := time.Now().UTC()
	if det, ok := d.inboxStore.(inboxDetailAccessor); ok {
		return det.markReadDetailed(tenantID, recipientID, notificationID, now)
	}
	ok, err := d.inboxStore.MarkRead(tenantID, recipientID, notificationID, now)
	if err != nil {
		return Notification{}, err
	}
	if !ok {
		return Notification{}, ErrNotFound
	}
	return d.GetForTenantRecipient(tenantID, recipientID, notificationID)
}

// WebhookChannel delivers notifications via outgoing HTTP POST JSON requests signed with
// HMAC-SHA256 (`X-RawGo-Signature-256: t=<unix>,v1=<hex>`).
type WebhookChannel struct {
	secret []byte
	client *http.Client
}

// NewWebhookChannel creates a WebhookChannel ("webhook") with the given HMAC signing secret and HTTP timeout.
func NewWebhookChannel(secret []byte, timeout time.Duration) *WebhookChannel {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &WebhookChannel{
		secret: append([]byte(nil), secret...),
		client: &http.Client{Timeout: timeout},
	}
}

// Name returns "webhook".
func (wc *WebhookChannel) Name() string { return "webhook" }

// Send serializes n as JSON, signs it with HMAC-SHA256, and POSTs it to n.Metadata["webhook_url"]
// (or n.RecipientAddress if it is an http/https URL).
// HTTP 4xx responses (except 408/429) are classified as PermanentError; 5xx/429 responses are
// classified as RetryableError (parsing Retry-After seconds when present).
func (wc *WebhookChannel) Send(ctx context.Context, n Notification) error {
	targetURL := ""
	if n.Metadata != nil {
		targetURL = strings.TrimSpace(n.Metadata["webhook_url"])
	}
	if targetURL == "" && (strings.HasPrefix(n.RecipientAddress, "http://") || strings.HasPrefix(n.RecipientAddress, "https://")) {
		targetURL = strings.TrimSpace(n.RecipientAddress)
	}
	if targetURL == "" {
		return PermanentError(errors.New("notify: webhook_url metadata or http(s) RecipientAddress is required for webhook channel"))
	}

	payload, err := json.Marshal(n)
	if err != nil {
		return PermanentError(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return PermanentError(err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "RawGo-Webhook/1.0")
	req.Header.Set("X-RawGo-Notification-ID", n.ID)

	if len(wc.secret) > 0 {
		ts := strconv.FormatInt(time.Now().UTC().Unix(), 10)
		mac := hmac.New(sha256.New, wc.secret)
		_, _ = mac.Write([]byte(ts + "."))
		_, _ = mac.Write(payload)
		sigHex := hex.EncodeToString(mac.Sum(nil))
		req.Header.Set("X-RawGo-Signature-256", fmt.Sprintf("t=%s,v1=%s", ts, sigHex))
	}

	resp, err := wc.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	var retryAfter time.Duration
	if raHdr := strings.TrimSpace(resp.Header.Get("Retry-After")); raHdr != "" {
		if secs, sErr := strconv.Atoi(raHdr); sErr == nil && secs > 0 {
			retryAfter = time.Duration(secs) * time.Second
		}
	}
	statusErr := fmt.Errorf("notify: webhook endpoint returned HTTP %d", resp.StatusCode)
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500 {
		return RetryableError(statusErr, retryAfter)
	}
	return PermanentError(statusErr)
}

// VerifyWebhookSignature verifies an `X-RawGo-Signature-256: t=<unix>,v1=<hex>` header against payload and secret
// in constant time, enforcing maxSkew if maxSkew > 0.
func VerifyWebhookSignature(payload []byte, signatureHeader string, secret []byte, maxSkew time.Duration) bool {
	if len(secret) == 0 || signatureHeader == "" {
		return false
	}
	var tsStr, sigHex string
	for _, part := range strings.Split(signatureHeader, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			tsStr = kv[1]
		case "v1":
			sigHex = kv[1]
		}
	}
	if tsStr == "" || sigHex == "" {
		return false
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return false
	}
	if maxSkew > 0 {
		diff := time.Since(time.Unix(ts, 0))
		if diff < 0 {
			diff = -diff
		}
		if diff > maxSkew {
			return false
		}
	}
	gotSig, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(tsStr + "."))
	_, _ = mac.Write(payload)
	return hmac.Equal(gotSig, mac.Sum(nil))
}

func deduplicateChannelNames(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	if len(in) == 1 {
		trimmed := strings.TrimSpace(in[0])
		if trimmed == "" {
			return nil
		}
		return []string{trimmed}
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, ch := range in {
		trimmed := strings.TrimSpace(ch)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if !seen[lower] {
			seen[lower] = true
			out = append(out, trimmed)
		}
	}
	return out
}

func toLowerSet(in []string) map[string]bool {
	if len(in) == 0 {
		return nil
	}
	m := make(map[string]bool, len(in))
	for _, s := range in {
		trimmed := strings.ToLower(strings.TrimSpace(s))
		if trimmed != "" {
			m[trimmed] = true
		}
	}
	return m
}

func containsChannel(list []string, target string) bool {
	t := strings.ToLower(strings.TrimSpace(target))
	for _, item := range list {
		if strings.ToLower(strings.TrimSpace(item)) == t {
			return true
		}
	}
	return false
}
