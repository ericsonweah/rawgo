package realtime

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// LiveProtocolVersion is the wire protocol version shared with @rawgo/reactive/live.
const LiveProtocolVersion = 2

var (
	// ErrUnknownLiveComponent indicates a component name has not been registered on the LiveHub.
	ErrUnknownLiveComponent = errors.New("realtime/live: unknown live component")
	// ErrInvalidLiveSignature indicates a client-supplied raw-snapshot failed HMAC-SHA256 verification.
	ErrInvalidLiveSignature = errors.New("realtime/live: invalid or tampered live snapshot signature")
	// ErrForbiddenLiveAction indicates an action name is disallowed or not exported on the component.
	ErrForbiddenLiveAction = errors.New("realtime/live: action is not allowed on component")
)

// LiveComponent is the core interface implemented by server-side rawgo-live components.
// Exported struct fields become reactive component state automatically exposed to Blade
// templates and signed into tamper-proof snapshots. Exported methods become callable
// WebSocket actions.
type LiveComponent interface {
	// View returns either a registered Blade view name or inline Blade template source.
	View() string
}

// LiveMounter is an optional lifecycle hook called when a component is first mounted during SSR.
type LiveMounter interface {
	Mount(ctx context.Context, props map[string]any) error
}

// LiveUpdater is an optional lifecycle hook called when a component field is updated via $set or raw:model.
type LiveUpdater interface {
	Updated(ctx context.Context, field string, value any) error
}

// LiveActionHandler is an optional hook for custom action dispatch before reflection method lookup.
type LiveActionHandler interface {
	HandleAction(ctx context.Context, action string, params []any) (handled bool, result any, err error)
}

// LiveRoomProvider is an optional interface allowing a component to auto-join realtime rooms.
type LiveRoomProvider interface {
	Rooms() []string
}

// LiveBroadcaster is an optional interface indicating that mutations to this component should
// automatically broadcast fresh patches to other connected sessions mounting the same component name.
type LiveBroadcaster interface {
	BroadcastAfterAction(action string) bool
}

// LiveErrorProvider is an optional interface allowing a component to expose field-level
// validation errors to its Blade template (@error('field'), ariaInvalid('field')).
type LiveErrorProvider interface {
	ValidationErrors() map[string][]string
}

// LiveValidationError represents field-level validation failures returned by a LiveComponent
// action or Updated hook. Instead of rejecting the WebSocket packet, LiveHub records the
// field errors and re-renders the component so @error('field') and ariaInvalid('field') morph
// into the live DOM.
type LiveValidationError struct {
	Fields map[string][]string `json:"fields"`
}

func (e *LiveValidationError) Error() string {
	if e == nil || len(e.Fields) == 0 {
		return "validation failed"
	}
	for k, msgs := range e.Fields {
		if len(msgs) > 0 {
			return fmt.Sprintf("validation failed on %s: %s", k, msgs[0])
		}
	}
	return "validation failed"
}

// NewLiveValidationError creates a LiveValidationError for a single field and message.
func NewLiveValidationError(field, message string) *LiveValidationError {
	return &LiveValidationError{
		Fields: map[string][]string{
			strings.TrimSpace(field): {message},
		},
	}
}

// Add appends a validation error message for field.
func (e *LiveValidationError) Add(field, message string) *LiveValidationError {
	if e.Fields == nil {
		e.Fields = make(map[string][]string)
	}
	field = strings.TrimSpace(field)
	e.Fields[field] = append(e.Fields[field], message)
	return e
}

// LiveErrorBag can be embedded into any LiveComponent struct to manage per-field validation
// errors ($this->addError / $this->resetErrorBag in Livewire).
type LiveErrorBag struct {
	bag map[string][]string
}

// AddError records a validation error message for field on the component.
func (b *LiveErrorBag) AddError(field, message string) {
	field = strings.TrimSpace(field)
	if field == "" || message == "" {
		return
	}
	if b.bag == nil {
		b.bag = make(map[string][]string)
	}
	b.bag[field] = append(b.bag[field], message)
}

// ClearFieldError removes validation errors for a single field.
func (b *LiveErrorBag) ClearFieldError(field string) {
	if b.bag == nil {
		return
	}
	delete(b.bag, strings.TrimSpace(field))
}

// ClearErrors clears all validation errors on the component.
func (b *LiveErrorBag) ClearErrors() {
	b.bag = nil
}

// HasErrors reports whether any validation error is currently recorded.
func (b *LiveErrorBag) HasErrors() bool {
	return len(b.bag) > 0
}

// ValidationErrors returns a copy of the current field error map.
func (b *LiveErrorBag) ValidationErrors() map[string][]string {
	if len(b.bag) == 0 {
		return nil
	}
	out := make(map[string][]string, len(b.bag))
	for k, v := range b.bag {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// LiveDispatchedEvent represents a server-emitted browser or cross-component event.
type LiveDispatchedEvent struct {
	Event   string `json:"event"`
	Payload any    `json:"payload,omitempty"`
	To      string `json:"to,omitempty"`
}

// LiveRedirect represents a server-triggered client redirect or SPA View-Transition navigation.
type LiveRedirect struct {
	URL      string `json:"url"`
	Navigate bool   `json:"navigate,omitempty"`
}

// LiveEffects carries side-effects (dispatched events, redirects) alongside a live action response.
type LiveEffects struct {
	Dispatches []LiveDispatchedEvent `json:"dispatches,omitempty"`
	Redirect   *LiveRedirect         `json:"redirect,omitempty"`
}

type liveActionScopeKey struct{}

type liveActionScope struct {
	mu          sync.Mutex
	session     *liveSession
	componentID string
	effects     LiveEffects
	errors      map[string][]string
}

func withLiveActionScope(ctx context.Context, sess *liveSession, componentID string) (context.Context, *liveActionScope) {
	scope := &liveActionScope{
		session:     sess,
		componentID: componentID,
	}
	return context.WithValue(ctx, liveActionScopeKey{}, scope), scope
}

func currentLiveActionScope(ctx context.Context) *liveActionScope {
	if ctx == nil {
		return nil
	}
	sc, _ := ctx.Value(liveActionScopeKey{}).(*liveActionScope)
	return sc
}

// EmitLiveEvent queues a browser CustomEvent ("raw:event:<event>" and "<event>") to be dispatched
// on the client when the current LiveComponent action completes.
func EmitLiveEvent(ctx context.Context, event string, payload any) {
	EmitLiveEventTo(ctx, "", event, payload)
}

// EmitLiveEventTo queues an event targeted at a specific live component name or ID (or all if to == "").
func EmitLiveEventTo(ctx context.Context, to, event string, payload any) {
	sc := currentLiveActionScope(ctx)
	event = strings.TrimSpace(event)
	if sc == nil || event == "" {
		return
	}
	sc.mu.Lock()
	sc.effects.Dispatches = append(sc.effects.Dispatches, LiveDispatchedEvent{
		Event:   event,
		Payload: payload,
		To:      strings.TrimSpace(to),
	})
	sc.mu.Unlock()
}

// RedirectLive instructs the client to redirect (or View-Transition navigate if navigate == true)
// to url after the current LiveComponent action completes.
func RedirectLive(ctx context.Context, url string, navigate bool) {
	sc := currentLiveActionScope(ctx)
	url = strings.TrimSpace(url)
	if sc == nil || url == "" {
		return
	}
	sc.mu.Lock()
	sc.effects.Redirect = &LiveRedirect{
		URL:      url,
		Navigate: navigate,
	}
	sc.mu.Unlock()
}

// StreamLive immediately pushes a LiveProtocol v2 "stream" frame over the active WebSocket
// connection into any element matching [raw:stream="<target>"] / [wire:stream="<target>"]
// BEFORE the action finishes executing.
func StreamLive(ctx context.Context, target, content string, replace bool) error {
	sc := currentLiveActionScope(ctx)
	target = strings.TrimSpace(target)
	if sc == nil || sc.session == nil || target == "" {
		return nil
	}
	return sc.session.sendEnvelope(LiveEnvelope{
		Type:        "stream",
		ComponentID: sc.componentID,
		Payload: map[string]any{
			"componentId": sc.componentID,
			"target":      target,
			"content":     content,
			"replace":     replace,
		},
	})
}

// AddLiveError records a field-level validation error in the current LiveComponent action scope.
func AddLiveError(ctx context.Context, field, message string) {
	sc := currentLiveActionScope(ctx)
	field = strings.TrimSpace(field)
	if sc == nil || field == "" || message == "" {
		return
	}
	sc.mu.Lock()
	if sc.errors == nil {
		sc.errors = make(map[string][]string)
	}
	sc.errors[field] = append(sc.errors[field], message)
	sc.mu.Unlock()
}

// LiveComponentBase is an optional embeddable base struct for LiveComponent implementations,
// providing ergonomic methods for validation errors (AddError, ClearErrors), browser/component
// event emission (Emit, EmitTo), redirects (Redirect, Navigate), and real-time token streaming (Stream).
type LiveComponentBase struct {
	LiveErrorBag `json:"-" live:"-"`
}

// Emit dispatches a browser and cross-component event from a LiveComponent action.
func (b *LiveComponentBase) Emit(ctx context.Context, event string, payload any) {
	EmitLiveEvent(ctx, event, payload)
}

// EmitTo dispatches an event targeted at a specific LiveComponent name or ID.
func (b *LiveComponentBase) EmitTo(ctx context.Context, to, event string, payload any) {
	EmitLiveEventTo(ctx, to, event, payload)
}

// Redirect triggers a client redirect after the action finishes.
func (b *LiveComponentBase) Redirect(ctx context.Context, url string) {
	RedirectLive(ctx, url, false)
}

// Navigate triggers a SPA View-Transition navigation after the action finishes.
func (b *LiveComponentBase) Navigate(ctx context.Context, url string) {
	RedirectLive(ctx, url, true)
}

// Stream pushes an immediate streaming chunk to [raw:stream="<target>"] over the WebSocket.
func (b *LiveComponentBase) Stream(ctx context.Context, target, content string, replace bool) error {
	return StreamLive(ctx, target, content, replace)
}

// LiveComponentFactory instantiates a new zero/default instance of a LiveComponent.
type LiveComponentFactory func() LiveComponent

// TemplateRenderer renders a view name or inline Blade source with the provided data map.
type TemplateRenderer func(ctx context.Context, viewOrSource string, data map[string]any) (string, error)

// LiveEnvelope is the @rawgo/reactive LiveProtocol v2 wire envelope.
type LiveEnvelope struct {
	Version     int     `json:"version"`
	ID          string  `json:"id"`
	Type        string  `json:"type"`
	ComponentID string  `json:"componentId,omitempty"`
	Generation  *int    `json:"generation,omitempty"`
	Sequence    *uint64 `json:"sequence,omitempty"`
	AckID       string  `json:"ackId,omitempty"`
	Timestamp   int64   `json:"timestamp"`
	TraceID     string  `json:"traceId,omitempty"`
	Payload     any     `json:"payload"`
}

// LiveSnapshot represents the serialized, HMAC-SHA256 signed state of a mounted LiveComponent.
type LiveSnapshot struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	State      map[string]any `json:"state"`
	Props      map[string]any `json:"props,omitempty"`
	Generation int            `json:"generation"`
	Sequence   uint64         `json:"sequence"`
	IssuedAt   int64          `json:"issuedAt"`
	ExpiresAt  int64          `json:"expiresAt,omitempty"`
}

// LiveOptions configures a LiveHub instance.
type LiveOptions struct {
	Secret          []byte
	PreviousSecrets [][]byte
	Renderer        TemplateRenderer
	Authorize       func(r *http.Request) error
	AuthorizeRoom   func(r *http.Request, room string) error
	CheckOrigin     func(r *http.Request) bool
	MaxMessageBytes int64
	MaxAge          time.Duration
}

type mountedInstance struct {
	mu         sync.Mutex
	id         string
	name       string
	comp       LiveComponent
	props      map[string]any
	errors     map[string][]string
	generation int
	sequence   uint64
}

type liveSession struct {
	id         uint64
	conn       *WSConn
	req        *http.Request
	hub        *LiveHub
	mu         sync.RWMutex
	components map[string]*mountedInstance
	rooms      map[string]bool
}

// LiveObserverFunc receives lifecycle and telemetry notifications from a LiveHub.
type LiveObserverFunc func(ctx context.Context, eventName string, meta map[string]any)

// LiveHub manages rawgo-live component registration, SSR mounting, HMAC snapshot signing,
// and multiplexed WebSocket connections speaking @rawgo/reactive LiveProtocol v2.
type LiveHub struct {
	mu              sync.RWMutex
	secret          []byte
	previousSecrets [][]byte
	renderer        TemplateRenderer
	authorize       func(r *http.Request) error
	authorizeRoom   func(r *http.Request, room string) error
	maxAge          time.Duration
	upgrader        WSUpgrader
	observer        LiveObserverFunc

	factories map[string]LiveComponentFactory
	sessions  map[uint64]*liveSession

	nextSessionID   atomic.Uint64
	nextComponentID atomic.Uint64
	actionsTotal    atomic.Int64
	patchesTotal    atomic.Int64
}

// SetObserver installs an optional observer hook invoked when live components mount or execute actions.
func (h *LiveHub) SetObserver(fn LiveObserverFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.observer = fn
}

func (h *LiveHub) emitEvent(ctx context.Context, eventName string, meta map[string]any) {
	h.mu.RLock()
	obs := h.observer
	h.mu.RUnlock()
	if obs != nil {
		obs(ctx, eventName, meta)
	}
}

// NewLiveHub creates a new rawgo-live hub.
func NewLiveHub(opts LiveOptions) (*LiveHub, error) {
	if len(opts.Secret) < 16 {
		return nil, errors.New("realtime/live: Secret must be at least 16 bytes")
	}
	return &LiveHub{
		secret:          append([]byte(nil), opts.Secret...),
		previousSecrets: opts.PreviousSecrets,
		renderer:        opts.Renderer,
		authorize:       opts.Authorize,
		authorizeRoom:   opts.AuthorizeRoom,
		maxAge:          opts.MaxAge,
		upgrader: WSUpgrader{
			MaxMessageBytes: opts.MaxMessageBytes,
			CheckOrigin:     opts.CheckOrigin,
			RequireMask:     true,
		},
		factories: make(map[string]LiveComponentFactory),
		sessions:  make(map[uint64]*liveSession),
	}, nil
}

// SetRenderer sets or updates the TemplateRenderer used by the LiveHub.
func (h *LiveHub) SetRenderer(r TemplateRenderer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.renderer = r
}

// Register registers a named LiveComponent factory.
func (h *LiveHub) Register(name string, factory LiveComponentFactory) {
	name = strings.TrimSpace(name)
	if name == "" || factory == nil {
		return
	}
	h.mu.Lock()
	h.factories[name] = factory
	h.mu.Unlock()
}

// HasComponent reports whether name is registered as a LiveComponent.
func (h *LiveHub) HasComponent(name string) bool {
	h.mu.RLock()
	_, ok := h.factories[strings.TrimSpace(name)]
	h.mu.RUnlock()
	return ok
}

// SignSnapshot serializes snap to base64url JSON and computes its HMAC-SHA256 hex signature.
func (h *LiveHub) SignSnapshot(snap LiveSnapshot) (rawSnapshot string, rawSignature string, err error) {
	b, err := json.Marshal(snap)
	if err != nil {
		return "", "", err
	}
	rawSnapshot = base64.RawURLEncoding.EncodeToString(b)
	mac := hmac.New(sha256.New, h.secret)
	_, _ = mac.Write([]byte(rawSnapshot))
	rawSignature = hex.EncodeToString(mac.Sum(nil))
	return rawSnapshot, rawSignature, nil
}

// VerifySnapshot verifies rawSignature against rawSnapshot using the active secret key ring
// and decodes the resulting LiveSnapshot.
func (h *LiveHub) VerifySnapshot(rawSnapshot, rawSignature string) (LiveSnapshot, error) {
	var snap LiveSnapshot
	rawSnapshot = strings.TrimSpace(rawSnapshot)
	rawSignature = strings.TrimSpace(rawSignature)
	if rawSnapshot == "" || rawSignature == "" {
		return snap, ErrInvalidLiveSignature
	}
	sigBytes, err := hex.DecodeString(rawSignature)
	if err != nil {
		return snap, ErrInvalidLiveSignature
	}

	valid := verifyHMAC(rawSnapshot, sigBytes, h.secret)
	if !valid {
		for _, prev := range h.previousSecrets {
			if len(prev) >= 16 && verifyHMAC(rawSnapshot, sigBytes, prev) {
				valid = true
				break
			}
		}
	}
	if !valid {
		return snap, ErrInvalidLiveSignature
	}

	jsonBytes, err := base64.RawURLEncoding.DecodeString(rawSnapshot)
	if err != nil {
		return snap, ErrInvalidLiveSignature
	}
	if err := json.Unmarshal(jsonBytes, &snap); err != nil {
		return snap, ErrInvalidLiveSignature
	}
	if snap.ExpiresAt > 0 && time.Now().UnixMilli() > snap.ExpiresAt {
		return snap, ErrInvalidLiveSignature
	}
	return snap, nil
}

func verifyHMAC(payload string, sigBytes, secret []byte) bool {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	return hmac.Equal(sigBytes, mac.Sum(nil))
}

// MountHTML instantiates a registered LiveComponent, runs Mount(ctx, props), renders its
// Blade view, and returns the outer <div raw-live ...> HTML with a signed snapshot.
func (h *LiveHub) MountHTML(ctx context.Context, name string, props map[string]any) (string, error) {
	name = strings.TrimSpace(name)
	h.mu.RLock()
	factory, ok := h.factories[name]
	h.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownLiveComponent, name)
	}

	comp := factory()
	if props == nil {
		props = make(map[string]any)
	}
	// Apply initial props onto matching struct fields before calling Mount
	_ = applyStateMapToComponent(comp, props)
	if mounter, ok := comp.(LiveMounter); ok {
		if err := mounter.Mount(ctx, props); err != nil {
			return "", err
		}
	}

	compID := ""
	if rawID, ok := props["id"].(string); ok && strings.TrimSpace(rawID) != "" {
		compID = strings.TrimSpace(rawID)
	} else {
		seq := h.nextComponentID.Add(1)
		compID = fmt.Sprintf("live-%s-%d", sanitizeLiveID(name), seq)
	}

	inst := &mountedInstance{
		id:         compID,
		name:       name,
		comp:       comp,
		props:      props,
		generation: 1,
		sequence:   0,
	}
	htmlOut, _, _, _, err := h.renderInstance(ctx, inst)
	if err == nil {
		h.emitEvent(ctx, "live.mounted", map[string]any{
			"component_id":   compID,
			"component_name": name,
		})
	}
	return htmlOut, err
}

func (h *LiveHub) renderInstance(ctx context.Context, inst *mountedInstance) (fullHTML string, state map[string]any, rawSnap string, rawSig string, err error) {
	state = extractComponentState(inst.comp)
	snap := LiveSnapshot{
		ID:         inst.id,
		Name:       inst.name,
		State:      state,
		Props:      inst.props,
		Generation: inst.generation,
		Sequence:   inst.sequence,
		IssuedAt:   time.Now().UTC().UnixMilli(),
	}
	rawSnap, rawSig, err = h.SignSnapshot(snap)
	if err != nil {
		return "", nil, "", "", err
	}

	viewData := buildComponentViewData(inst.comp, state, inst.errors, inst.id, inst.name)
	h.mu.RLock()
	renderer := h.renderer
	h.mu.RUnlock()

	var innerHTML string
	viewSpec := inst.comp.View()
	if renderer != nil {
		innerHTML, err = renderer(ctx, viewSpec, viewData)
		if err != nil {
			return "", nil, "", "", err
		}
	} else {
		innerHTML = viewSpec
	}

	var roomsAttr string
	if rp, ok := inst.comp.(LiveRoomProvider); ok {
		if rooms := rp.Rooms(); len(rooms) > 0 {
			roomsAttr = ` data-rn-rooms="` + html.EscapeString(strings.Join(rooms, ",")) + `"`
		}
	}

	fullHTML = fmt.Sprintf(
		`<div id="%s" data-rn-component-id="%s" data-rn-cid="%s" raw-live="%s" raw-name="%s" raw-snapshot="%s" raw-signature="%s" data-rn-generation="%d" data-rn-sequence="%d"%s>%s</div>`,
		html.EscapeString(inst.id),
		html.EscapeString(inst.id),
		html.EscapeString(inst.id),
		html.EscapeString(inst.name),
		html.EscapeString(inst.name),
		html.EscapeString(rawSnap),
		html.EscapeString(rawSig),
		inst.generation,
		inst.sequence,
		roomsAttr,
		innerHTML,
	)
	return fullHTML, state, rawSnap, rawSig, nil
}

// ServeHTTP upgrades the HTTP request to a WebSocket connection and runs the LiveProtocol v2 session loop.
func (h *LiveHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.authorize != nil {
		if err := h.authorize(r); err != nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
	}

	conn, err := h.upgrader.Upgrade(w, r)
	if err != nil {
		return
	}
	defer conn.Close()

	sess := &liveSession{
		id:         h.nextSessionID.Add(1),
		conn:       conn,
		req:        r,
		hub:        h,
		components: make(map[string]*mountedInstance),
		rooms:      make(map[string]bool),
	}

	h.mu.Lock()
	h.sessions[sess.id] = sess
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.sessions, sess.id)
		h.mu.Unlock()
	}()

	for {
		_, payloadBytes, err := conn.ReadMessage()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, ErrWebSocketClosed) {
				return
			}
			return
		}

		var env LiveEnvelope
		if err := json.Unmarshal(payloadBytes, &env); err != nil || env.Type == "" {
			_ = sess.sendEnvelope(LiveEnvelope{
				Version:   LiveProtocolVersion,
				ID:        newLiveID(),
				Type:      "error",
				Timestamp: time.Now().UTC().UnixMilli(),
				Payload: map[string]any{
					"error": map[string]any{"code": "INVALID_ENVELOPE", "message": "Invalid Live protocol envelope"},
				},
			})
			continue
		}

		sess.handleEnvelope(r.Context(), env)
	}
}

func (s *liveSession) sendEnvelope(env LiveEnvelope) error {
	if env.Version == 0 {
		env.Version = LiveProtocolVersion
	}
	if env.ID == "" {
		env.ID = newLiveID()
	}
	if env.Timestamp == 0 {
		env.Timestamp = time.Now().UTC().UnixMilli()
	}
	return s.conn.WriteJSON(env)
}

func (s *liveSession) handleEnvelope(ctx context.Context, env LiveEnvelope) {
	switch env.Type {
	case "ping":
		_ = s.sendEnvelope(LiveEnvelope{
			Type:    "pong",
			AckID:   env.AckID,
			Payload: env.Payload,
		})

	case "join":
		room := extractStringField(env.Payload, "room")
		if room != "" && s.hub.authorizeRoom != nil {
			if err := s.hub.authorizeRoom(s.req, room); err != nil {
				if env.AckID != "" {
					_ = s.sendEnvelope(LiveEnvelope{
						Type:    "ack",
						AckID:   env.AckID,
						Payload: map[string]any{"joined": room, "ok": false, "error": "forbidden room"},
					})
				}
				return
			}
		}
		if room != "" {
			s.mu.Lock()
			s.rooms[room] = true
			s.mu.Unlock()
		}
		if env.AckID != "" {
			_ = s.sendEnvelope(LiveEnvelope{
				Type:    "ack",
				AckID:   env.AckID,
				Payload: map[string]any{"joined": room, "ok": true},
			})
		}

	case "leave":
		room := extractStringField(env.Payload, "room")
		if room != "" {
			s.mu.Lock()
			delete(s.rooms, room)
			s.mu.Unlock()
		}
		if env.AckID != "" {
			_ = s.sendEnvelope(LiveEnvelope{
				Type:    "ack",
				AckID:   env.AckID,
				Payload: map[string]any{"left": room, "ok": true},
			})
		}

	case "recovery_sync":
		s.handleRecoverySync(ctx, env)

	case "action":
		s.handleAction(ctx, env)

	default:
		if env.AckID != "" {
			_ = s.sendEnvelope(LiveEnvelope{
				Type:  "ack",
				AckID: env.AckID,
				Payload: map[string]any{
					"error": map[string]any{
						"code":    "UNSUPPORTED_PACKET_TYPE",
						"message": fmt.Sprintf("Unsupported live packet type %q", env.Type),
					},
				},
			})
		}
	}
}

func (s *liveSession) handleRecoverySync(ctx context.Context, env LiveEnvelope) {
	payloadMap, _ := env.Payload.(map[string]any)
	if snapshots, ok := payloadMap["snapshots"].(map[string]any); ok {
		for compID, rawEntry := range snapshots {
			entryMap, ok := rawEntry.(map[string]any)
			if !ok {
				continue
			}
			snapStr, _ := entryMap["snapshot"].(string)
			sigStr, _ := entryMap["signature"].(string)
			if snapStr != "" && sigStr != "" {
				_, _ = s.resolveOrHydrateInstance(compID, snapStr, sigStr, nil)
			}
		}
	}
	if env.AckID != "" {
		_ = s.sendEnvelope(LiveEnvelope{
			Type:    "ack",
			AckID:   env.AckID,
			Payload: map[string]any{"recovered": true},
		})
	}
}

func (s *liveSession) resolveOrHydrateInstance(compID, rawSnap, rawSig string, clientGen *int) (*mountedInstance, error) {
	compID = strings.TrimSpace(compID)

	// If client supplied a signed snapshot, verify its integrity first.
	var verifiedSnap *LiveSnapshot
	if strings.TrimSpace(rawSnap) != "" || strings.TrimSpace(rawSig) != "" {
		snap, err := s.hub.VerifySnapshot(rawSnap, rawSig)
		if err != nil {
			return nil, err
		}
		if compID == "" {
			compID = snap.ID
		}
		verifiedSnap = &snap
	}

	s.mu.RLock()
	inst, exists := s.components[compID]
	s.mu.RUnlock()

	if exists {
		if clientGen != nil && *clientGen > inst.generation {
			inst.generation = *clientGen
		}
		return inst, nil
	}

	if verifiedSnap == nil {
		return nil, fmt.Errorf("%w: component %q is not mounted in session and no signed snapshot was provided", ErrInvalidLiveSignature, compID)
	}

	s.hub.mu.RLock()
	factory, ok := s.hub.factories[verifiedSnap.Name]
	s.hub.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownLiveComponent, verifiedSnap.Name)
	}

	comp := factory()
	if err := applyStateMapToComponent(comp, verifiedSnap.State); err != nil {
		return nil, err
	}

	gen := verifiedSnap.Generation
	if gen <= 0 {
		gen = 1
	}
	if clientGen != nil && *clientGen > gen {
		gen = *clientGen
	}

	inst = &mountedInstance{
		id:         compID,
		name:       verifiedSnap.Name,
		comp:       comp,
		props:      verifiedSnap.Props,
		generation: gen,
		sequence:   verifiedSnap.Sequence,
	}

	s.mu.Lock()
	if existing, ok := s.components[compID]; ok {
		s.mu.Unlock()
		return existing, nil
	}
	s.components[compID] = inst
	if rp, ok := comp.(LiveRoomProvider); ok {
		for _, room := range rp.Rooms() {
			if strings.TrimSpace(room) != "" {
				s.rooms[strings.TrimSpace(room)] = true
			}
		}
	}
	s.mu.Unlock()
	return inst, nil
}

func (s *liveSession) handleAction(ctx context.Context, env LiveEnvelope) {
	s.hub.actionsTotal.Add(1)
	payloadMap, _ := env.Payload.(map[string]any)
	actionName := strings.TrimSpace(extractStringField(payloadMap, "action"))
	renderID := extractStringField(payloadMap, "renderId")
	rawSnap := extractStringField(payloadMap, "snapshot")
	rawSig := extractStringField(payloadMap, "signature")

	var params []any
	if rawParams, ok := payloadMap["params"].([]any); ok {
		params = rawParams
	} else if payloadMap != nil && payloadMap["params"] != nil {
		params = []any{payloadMap["params"]}
	}

	// Also allow snapshot/signature inside payload.state if passed via LiveRuntime options
	var stateInput map[string]any
	if st, ok := payloadMap["state"].(map[string]any); ok {
		stateInput = st
		if rawSnap == "" {
			rawSnap, _ = st["__snapshot"].(string)
		}
		if rawSig == "" {
			rawSig, _ = st["__signature"].(string)
		}
	}

	inst, err := s.resolveOrHydrateInstance(env.ComponentID, rawSnap, rawSig, env.Generation)
	if err != nil {
		s.sendActionError(env, renderID, "LIVE_SNAPSHOT_ERROR", 403, err.Error())
		return
	}

	inst.mu.Lock()
	var actionResult any
	var actionErr error

	actionCtx, actionScope := withLiveActionScope(ctx, s, inst.id)

	// Reset or scope validation errors before running the new action
	if clearer, ok := inst.comp.(interface{ ClearErrors() }); ok && actionName != "$set" && actionName != "set" {
		clearer.ClearErrors()
		inst.errors = nil
	} else if (actionName == "$set" || actionName == "set") && len(params) >= 1 {
		if field, ok := params[0].(string); ok {
			if fieldClearer, ok := inst.comp.(interface{ ClearFieldError(string) }); ok {
				fieldClearer.ClearFieldError(field)
			}
			if inst.errors != nil {
				delete(inst.errors, strings.TrimSpace(field))
			}
		}
	} else {
		inst.errors = nil
	}

	// Apply any client model updates sent alongside the action (e.g. form fields or raw:model)
	if models, ok := payloadMap["models"].(map[string]any); ok && len(models) > 0 {
		for field, val := range models {
			if err := setComponentField(actionCtx, inst.comp, field, val); err != nil {
				actionErr = err
				break
			}
		}
	} else if len(stateInput) > 0 {
		for field, val := range stateInput {
			if strings.HasPrefix(field, "__") {
				continue
			}
			_ = setComponentField(actionCtx, inst.comp, field, val)
		}
	}

	if actionErr == nil {
		actionResult, actionErr = invokeComponentAction(actionCtx, inst.comp, actionName, params)
	}

	// Check if actionErr is a field-level LiveValidationError (which re-renders with @error instead of failing the socket)
	var valErr *LiveValidationError
	if actionErr != nil && errors.As(actionErr, &valErr) {
		mergeValidationErrors(&inst.errors, valErr.Fields)
		actionErr = nil
	}
	if actionErr != nil {
		inst.mu.Unlock()
		s.sendActionError(env, renderID, "LIVE_ACTION_FAILED", 400, actionErr.Error())
		return
	}

	// Collect any field errors recorded via LiveErrorBag or AddLiveError(ctx, ...)
	if ep, ok := inst.comp.(LiveErrorProvider); ok {
		mergeValidationErrors(&inst.errors, ep.ValidationErrors())
	}
	actionScope.mu.Lock()
	mergeValidationErrors(&inst.errors, actionScope.errors)
	effects := actionScope.effects
	actionScope.mu.Unlock()

	inst.sequence++
	if env.Generation != nil && *env.Generation > inst.generation {
		inst.generation = *env.Generation
	}
	seq := inst.sequence
	gen := inst.generation

	fullHTML, newState, newSnap, newSig, renderErr := s.hub.renderInstance(actionCtx, inst)
	compName := inst.name
	currentErrors := copyErrorsMap(inst.errors)
	shouldBroadcast := false
	if len(currentErrors) == 0 {
		if bc, ok := inst.comp.(LiveBroadcaster); ok {
			shouldBroadcast = bc.BroadcastAfterAction(actionName)
		}
	}
	inst.mu.Unlock()

	if renderErr != nil {
		s.sendActionError(env, renderID, "LIVE_RENDER_FAILED", 500, renderErr.Error())
		return
	}

	ackID := env.AckID
	if ackID == "" {
		ackID = env.ID
	}

	ackPayload := map[string]any{
		"ok":          len(currentErrors) == 0,
		"componentId": inst.id,
		"action":      actionName,
		"renderId":    renderID,
		"result":      actionResult,
		"state":       newState,
		"snapshot":    newSnap,
		"signature":   newSig,
		"sequence":    seq,
		"generation":  gen,
	}
	patchPayload := map[string]any{
		"componentId": inst.id,
		"name":        compName,
		"html":        fullHTML,
		"state":       newState,
		"snapshot":    newSnap,
		"signature":   newSig,
		"renderId":    renderID,
		"generation":  gen,
		"sequence":    seq,
	}
	if len(currentErrors) > 0 {
		ackPayload["errors"] = currentErrors
		patchPayload["errors"] = currentErrors
	}
	if len(effects.Dispatches) > 0 || effects.Redirect != nil {
		ackPayload["effects"] = effects
		patchPayload["effects"] = effects
	}

	// 1. Send ACK envelope (note: Sequence is nil on ACK so LiveConnection sequence guard reserves Sequence for PATCH)
	_ = s.sendEnvelope(LiveEnvelope{
		Type:        "ack",
		ComponentID: inst.id,
		Generation:  &gen,
		AckID:       ackID,
		TraceID:     env.TraceID,
		Payload:     ackPayload,
	})

	// 2. Send PATCH envelope with the morphed HTML, new signed snapshot, and monotonic sequence
	s.hub.patchesTotal.Add(1)
	_ = s.sendEnvelope(LiveEnvelope{
		Type:        "patch",
		ComponentID: inst.id,
		Generation:  &gen,
		Sequence:    &seq,
		TraceID:     env.TraceID,
		Payload:     patchPayload,
	})

	// 3. If the component opts into multi-user broadcast, push fresh patches to all other connected sessions
	if shouldBroadcast {
		s.hub.BroadcastComponentRefreshExcept(ctx, compName, s.id)
	}
	s.hub.emitEvent(ctx, "live.action", map[string]any{
		"component_id":   inst.id,
		"component_name": compName,
		"action":         actionName,
		"sequence":       seq,
	})
}

func (s *liveSession) sendActionError(env LiveEnvelope, renderID, code string, status int, message string) {
	ackID := env.AckID
	if ackID == "" {
		ackID = env.ID
	}
	_ = s.sendEnvelope(LiveEnvelope{
		Type:        "ack",
		ComponentID: env.ComponentID,
		AckID:       ackID,
		TraceID:     env.TraceID,
		Payload: map[string]any{
			"renderId": renderID,
			"error": map[string]any{
				"code":    code,
				"status":  status,
				"message": message,
			},
		},
	})
}

// BroadcastComponentRefresh re-renders all mounted instances of componentName across all active
// WebSocket sessions and pushes a LiveProtocol v2 patch to each client.
func (h *LiveHub) BroadcastComponentRefresh(ctx context.Context, componentName string) int {
	return h.BroadcastComponentRefreshExcept(ctx, componentName, 0)
}

// BroadcastComponentRefreshExcept refreshes all mounted instances of componentName except excludeSessionID.
func (h *LiveHub) BroadcastComponentRefreshExcept(ctx context.Context, componentName string, excludeSessionID uint64) int {
	componentName = strings.TrimSpace(componentName)
	h.mu.RLock()
	sessions := make([]*liveSession, 0, len(h.sessions))
	for id, sess := range h.sessions {
		if id != excludeSessionID {
			sessions = append(sessions, sess)
		}
	}
	h.mu.RUnlock()

	pushed := 0
	for _, sess := range sessions {
		sess.mu.RLock()
		instances := make([]*mountedInstance, 0, len(sess.components))
		for _, inst := range sess.components {
			if inst.name == componentName {
				instances = append(instances, inst)
			}
		}
		sess.mu.RUnlock()

		for _, inst := range instances {
			inst.mu.Lock()
			// If the component implements LiveMounter, re-run Mount with its props to refresh backing store state
			if mounter, ok := inst.comp.(LiveMounter); ok {
				_ = mounter.Mount(ctx, inst.props)
			}
			inst.sequence++
			seq := inst.sequence
			gen := inst.generation
			fullHTML, newState, newSnap, newSig, err := h.renderInstance(ctx, inst)
			inst.mu.Unlock()
			if err != nil {
				continue
			}
			h.patchesTotal.Add(1)
			if err := sess.sendEnvelope(LiveEnvelope{
				Type:        "patch",
				ComponentID: inst.id,
				Generation:  &gen,
				Sequence:    &seq,
				Payload: map[string]any{
					"componentId": inst.id,
					"name":        inst.name,
					"html":        fullHTML,
					"state":       newState,
					"snapshot":    newSnap,
					"signature":   newSig,
					"generation":  gen,
					"sequence":    seq,
				},
			}); err == nil {
				pushed++
			}
		}
	}
	return pushed
}

// BroadcastRoom sends a LiveProtocol v2 packet to all WebSocket sessions subscribed to room.
func (h *LiveHub) BroadcastRoom(room, packetType string, payload any) int {
	room = strings.TrimSpace(room)
	if room == "" {
		return 0
	}
	h.mu.RLock()
	sessions := make([]*liveSession, 0, len(h.sessions))
	for _, sess := range h.sessions {
		sessions = append(sessions, sess)
	}
	h.mu.RUnlock()

	sent := 0
	for _, sess := range sessions {
		sess.mu.RLock()
		inRoom := sess.rooms[room]
		sess.mu.RUnlock()
		if !inRoom {
			continue
		}
		if err := sess.sendEnvelope(LiveEnvelope{
			Type:    packetType,
			Payload: payload,
		}); err == nil {
			sent++
		}
	}
	return sent
}

// BroadcastEvent pushes a server-driven event envelope over WebSocket to all connected
// rawgo-live sessions so client listeners (`raw:on:<eventName>`) and DOM event handlers react in real time.
func (h *LiveHub) BroadcastEvent(eventName string, payload any) int {
	eventName = strings.TrimSpace(eventName)
	if eventName == "" {
		return 0
	}
	h.mu.RLock()
	sessions := make([]*liveSession, 0, len(h.sessions))
	for _, sess := range h.sessions {
		sessions = append(sessions, sess)
	}
	h.mu.RUnlock()

	sent := 0
	for _, sess := range sessions {
		if err := sess.sendEnvelope(LiveEnvelope{
			Type: "event",
			Payload: map[string]any{
				"event":   eventName,
				"payload": payload,
			},
		}); err == nil {
			sent++
		}
	}
	return sent
}

// Shutdown closes all active WebSocket connections on the LiveHub.
func (h *LiveHub) Shutdown(ctx context.Context) error {
	h.mu.Lock()
	sessions := make([]*liveSession, 0, len(h.sessions))
	for id, sess := range h.sessions {
		sessions = append(sessions, sess)
		delete(h.sessions, id)
	}
	h.mu.Unlock()

	for _, sess := range sessions {
		_ = sess.conn.WriteClose(1001, "server shutting down")
		_ = sess.conn.Close()
	}
	return ctx.Err()
}

// LiveStats reports active WebSocket sessions, processed actions, and emitted DOM patches.
type LiveStats struct {
	ActiveSessions int   `json:"active_sessions"`
	ActionsTotal   int64 `json:"actions_total"`
	PatchesTotal   int64 `json:"patches_total"`
}

// Stats returns a snapshot of LiveHub counters.
func (h *LiveHub) Stats() LiveStats {
	h.mu.RLock()
	active := len(h.sessions)
	h.mu.RUnlock()
	return LiveStats{
		ActiveSessions: active,
		ActionsTotal:   h.actionsTotal.Load(),
		PatchesTotal:   h.patchesTotal.Load(),
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// Reflection helpers for LiveComponent state & actions
// ─────────────────────────────────────────────────────────────────────────────

func invokeComponentAction(ctx context.Context, comp LiveComponent, action string, params []any) (any, error) {
	if action == "" {
		return nil, ErrForbiddenLiveAction
	}

	// Built-in Livewire-style magic actions ($set, $toggle, $refresh, $sync)
	switch action {
	case "$refresh", "refresh":
		if mounter, ok := comp.(LiveMounter); ok {
			_ = mounter.Mount(ctx, nil)
		}
		return map[string]any{"refreshed": true}, nil
	case "$set", "set":
		if len(params) < 2 {
			return nil, errors.New("realtime/live: $set requires (field, value)")
		}
		field, _ := params[0].(string)
		if err := setComponentField(ctx, comp, field, params[1]); err != nil {
			return nil, err
		}
		return map[string]any{"field": field, "value": params[1]}, nil
	case "$toggle", "toggle":
		if len(params) < 1 {
			return nil, errors.New("realtime/live: $toggle requires (field)")
		}
		field, _ := params[0].(string)
		newVal, err := toggleComponentField(ctx, comp, field)
		if err != nil {
			return nil, err
		}
		return map[string]any{"field": field, "value": newVal}, nil
	case "$sync":
		if len(params) >= 1 {
			if m, ok := params[0].(map[string]any); ok {
				for k, v := range m {
					if err := setComponentField(ctx, comp, k, v); err != nil {
						return nil, err
					}
				}
			}
		}
		return map[string]any{"synced": true}, nil
	}

	// Check if component implements custom LiveActionHandler
	if handler, ok := comp.(LiveActionHandler); ok {
		handled, res, err := handler.HandleAction(ctx, action, params)
		if handled || err != nil {
			return res, err
		}
	}

	// Prevent calling lifecycle or internal methods as user actions
	forbidden := map[string]bool{
		"View":                 true,
		"Mount":                true,
		"Updated":              true,
		"HandleAction":         true,
		"Rooms":                true,
		"BroadcastAfterAction": true,
		"ValidationErrors":     true,
		"AddError":             true,
		"ClearErrors":          true,
		"ClearFieldError":      true,
		"HasErrors":            true,
		"Emit":                 true,
		"EmitTo":               true,
		"Redirect":             true,
		"Navigate":             true,
		"Stream":               true,
	}

	rv := reflect.ValueOf(comp)
	rt := rv.Type()
	methodName := resolveMethodName(rt, action)
	if methodName == "" || forbidden[methodName] {
		return nil, fmt.Errorf("%w: %q", ErrForbiddenLiveAction, action)
	}

	mv := rv.MethodByName(methodName)
	mt := mv.Type()

	var callArgs []reflect.Value
	paramIdx := 0
	for i := 0; i < mt.NumIn(); i++ {
		inType := mt.In(i)
		if i == 0 && inType == reflect.TypeOf((*context.Context)(nil)).Elem() {
			callArgs = append(callArgs, reflect.ValueOf(ctx))
			continue
		}
		if paramIdx < len(params) {
			coerced, err := coerceValue(params[paramIdx], inType)
			if err != nil {
				return nil, fmt.Errorf("realtime/live: invalid argument %d for %s: %w", paramIdx, methodName, err)
			}
			callArgs = append(callArgs, coerced)
			paramIdx++
		} else {
			callArgs = append(callArgs, reflect.Zero(inType))
		}
	}

	outs := mv.Call(callArgs)
	var result any
	errType := reflect.TypeOf((*error)(nil)).Elem()
	for _, out := range outs {
		if out.Type().Implements(errType) {
			if !out.IsNil() {
				return result, out.Interface().(error)
			}
		} else {
			result = out.Interface()
		}
	}
	return result, nil
}

func resolveMethodName(rt reflect.Type, action string) string {
	if _, ok := rt.MethodByName(action); ok {
		return action
	}
	// Try UpperCamelCase (e.g. "increment" -> "Increment", "cycleStatus" -> "CycleStatus")
	if len(action) > 0 {
		titled := strings.ToUpper(action[:1]) + action[1:]
		if _, ok := rt.MethodByName(titled); ok {
			return titled
		}
	}
	for i := 0; i < rt.NumMethod(); i++ {
		m := rt.Method(i)
		if strings.EqualFold(m.Name, action) {
			return m.Name
		}
	}
	return ""
}

func setComponentField(ctx context.Context, comp LiveComponent, fieldName string, val any) error {
	fieldName = strings.TrimSpace(fieldName)
	if fieldName == "" {
		return nil
	}
	rv := reflect.ValueOf(comp)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return errors.New("realtime/live: component must be a struct pointer")
	}
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		sf := rt.Field(i)
		if !sf.IsExported() || sf.Tag.Get("live") == "-" || sf.Tag.Get("json") == "-" {
			continue
		}
		jsonName := fieldJSONName(sf)
		if sf.Name == fieldName || jsonName == fieldName || strings.EqualFold(sf.Name, fieldName) {
			fv := rv.Field(i)
			if !fv.CanSet() {
				continue
			}
			coerced, err := coerceValue(val, sf.Type)
			if err != nil {
				return err
			}
			fv.Set(coerced)
			if updater, ok := comp.(LiveUpdater); ok {
				return updater.Updated(ctx, jsonName, fv.Interface())
			}
			return nil
		}
	}
	return fmt.Errorf("realtime/live: unknown or unexported state field %q", fieldName)
}

func toggleComponentField(ctx context.Context, comp LiveComponent, fieldName string) (bool, error) {
	rv := reflect.ValueOf(comp)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return false, errors.New("realtime/live: component must be a struct pointer")
	}
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		sf := rt.Field(i)
		if !sf.IsExported() || sf.Type.Kind() != reflect.Bool {
			continue
		}
		jsonName := fieldJSONName(sf)
		if sf.Name == fieldName || jsonName == fieldName || strings.EqualFold(sf.Name, fieldName) {
			fv := rv.Field(i)
			next := !fv.Bool()
			fv.SetBool(next)
			if updater, ok := comp.(LiveUpdater); ok {
				if err := updater.Updated(ctx, jsonName, next); err != nil {
					return next, err
				}
			}
			return next, nil
		}
	}
	return false, fmt.Errorf("realtime/live: boolean field %q not found", fieldName)
}

func coerceValue(val any, targetType reflect.Type) (reflect.Value, error) {
	if val == nil {
		return reflect.Zero(targetType), nil
	}
	rv := reflect.ValueOf(val)
	if rv.Type().AssignableTo(targetType) {
		return rv, nil
	}
	if rv.Type().ConvertibleTo(targetType) && targetType.Kind() != reflect.String {
		return rv.Convert(targetType), nil
	}

	switch targetType.Kind() {
	case reflect.String:
		return reflect.ValueOf(fmt.Sprint(val)), nil
	case reflect.Bool:
		switch v := val.(type) {
		case bool:
			return reflect.ValueOf(v), nil
		case string:
			s := strings.ToLower(strings.TrimSpace(v))
			return reflect.ValueOf(s == "true" || s == "1" || s == "on" || s == "yes"), nil
		case float64:
			return reflect.ValueOf(v != 0), nil
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		switch v := val.(type) {
		case float64:
			out := reflect.New(targetType).Elem()
			out.SetInt(int64(v))
			return out, nil
		case string:
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return reflect.Value{}, err
			}
			out := reflect.New(targetType).Elem()
			out.SetInt(n)
			return out, nil
		}
	case reflect.Float32, reflect.Float64:
		switch v := val.(type) {
		case float64:
			out := reflect.New(targetType).Elem()
			out.SetFloat(v)
			return out, nil
		case string:
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return reflect.Value{}, err
			}
			out := reflect.New(targetType).Elem()
			out.SetFloat(f)
			return out, nil
		}
	}

	// Fallback: JSON marshal + unmarshal into targetType
	b, err := json.Marshal(val)
	if err != nil {
		return reflect.Value{}, err
	}
	ptr := reflect.New(targetType)
	if err := json.Unmarshal(b, ptr.Interface()); err != nil {
		return reflect.Value{}, err
	}
	return ptr.Elem(), nil
}

func extractComponentState(comp LiveComponent) map[string]any {
	out := make(map[string]any)
	rv := reflect.ValueOf(comp)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return out
	}
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		sf := rt.Field(i)
		if !sf.IsExported() || sf.Tag.Get("live") == "-" || sf.Tag.Get("json") == "-" {
			continue
		}
		// Skip function, channel, or pointer-to-service fields that aren't state
		kind := sf.Type.Kind()
		if kind == reflect.Func || kind == reflect.Chan {
			continue
		}
		name := fieldJSONName(sf)
		out[name] = rv.Field(i).Interface()
	}
	return out
}

func applyStateMapToComponent(comp LiveComponent, state map[string]any) error {
	if len(state) == 0 {
		return nil
	}
	rv := reflect.ValueOf(comp)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return nil
	}
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		sf := rt.Field(i)
		if !sf.IsExported() || sf.Tag.Get("live") == "-" || sf.Tag.Get("json") == "-" {
			continue
		}
		jsonName := fieldJSONName(sf)
		val, ok := state[jsonName]
		if !ok {
			val, ok = state[sf.Name]
		}
		if !ok {
			continue
		}
		fv := rv.Field(i)
		if !fv.CanSet() {
			continue
		}
		if coerced, err := coerceValue(val, sf.Type); err == nil {
			fv.Set(coerced)
		}
	}
	return nil
}

func buildComponentViewData(comp LiveComponent, state map[string]any, compErrors map[string][]string, compID, compName string) map[string]any {
	data := make(map[string]any, len(state)*2+6)
	for k, v := range state {
		data[k] = v
	}
	// Also expose exact Go struct exported field names so both $count and $Count work in Blade
	rv := reflect.ValueOf(comp)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Struct {
		rt := rv.Type()
		for i := 0; i < rt.NumField(); i++ {
			sf := rt.Field(i)
			if sf.IsExported() && sf.Tag.Get("live") != "-" && sf.Tag.Get("json") != "-" {
				data[sf.Name] = rv.Field(i).Interface()
			}
		}
	}
	errs := copyErrorsMap(compErrors)
	if ep, ok := comp.(LiveErrorProvider); ok {
		mergeValidationErrors(&errs, ep.ValidationErrors())
	}
	if errs == nil {
		errs = make(map[string][]string)
	}
	data["Errors"] = errs
	data["errors"] = errs
	data["__liveId"] = compID
	data["__liveName"] = compName
	data["componentId"] = compID
	return data
}

func mergeValidationErrors(dst *map[string][]string, src map[string][]string) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[string][]string, len(src))
	}
	for k, msgs := range src {
		if len(msgs) == 0 {
			continue
		}
		(*dst)[k] = append((*dst)[k], msgs...)
	}
}

func copyErrorsMap(src map[string][]string) map[string][]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string][]string, len(src))
	for k, msgs := range src {
		out[k] = append([]string(nil), msgs...)
	}
	return out
}

func fieldJSONName(sf reflect.StructField) string {
	if tag := sf.Tag.Get("live"); tag != "" && tag != "-" {
		parts := strings.Split(tag, ",")
		if parts[0] != "" {
			return parts[0]
		}
	}
	if tag := sf.Tag.Get("json"); tag != "" && tag != "-" {
		parts := strings.Split(tag, ",")
		if parts[0] != "" {
			return parts[0]
		}
	}
	if len(sf.Name) == 0 {
		return sf.Name
	}
	return strings.ToLower(sf.Name[:1]) + sf.Name[1:]
}

func extractStringField(payload any, key string) string {
	m, ok := payload.(map[string]any)
	if !ok {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func newLiveID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "live_" + hex.EncodeToString(b[:])
}

func sanitizeLiveID(s string) string {
	var out strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			out.WriteRune(r)
		} else {
			out.WriteByte('-')
		}
	}
	return out.String()
}
