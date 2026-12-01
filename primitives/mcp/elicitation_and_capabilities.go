package mcp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MCP v0.2.0+ error codes and sentinels.
const (
	CodeCapabilityDenied = -32004
	CodeServerBusy       = -32005

	DefaultMaxTrackedCapabilityTokens = 16384
	defaultSubscriberBufferSize       = 128
)

var (
	ErrNoElicitationClient        = errors.New("mcp: connected client does not support elicitation")
	ErrInvalidElicitationResponse = errors.New("mcp: invalid client elicitation response")
	ErrCapabilityMissing          = errors.New("mcp: missing capability token")
	ErrCapabilityInvalidSignature = errors.New("mcp: invalid capability token HMAC-SHA256 signature")
	ErrCapabilityExpired          = errors.New("mcp: capability token has expired")
	ErrCapabilityRevoked          = errors.New("mcp: capability token has been revoked")
	ErrCapabilityEscalation       = errors.New("mcp: capability delegation privilege escalation rejected")
	ErrCapabilityToolDenied       = errors.New("mcp: tool not permitted by capability token")
	ErrCapabilityResourceDenied   = errors.New("mcp: resource URI not permitted by capability token")
	ErrCapabilityMaxCallsExceeded = errors.New("mcp: capability token MaxCalls budget exhausted")
	ErrCapabilityTrackerFull      = errors.New("mcp: capability tracker capacity exhausted")
	ErrToolConcurrencyLimit       = errors.New("mcp: tool concurrency bulkhead saturated")
)

type callContextKey struct{}
type capabilityTokenCtxKey struct{}

func withCallContext(ctx context.Context, cc *CallContext) context.Context {
	return context.WithValue(ctx, callContextKey{}, cc)
}

// CallContextFromContext retrieves the active server *CallContext from ctx when inside a handler.
func CallContextFromContext(ctx context.Context) (*CallContext, bool) {
	if ctx == nil {
		return nil, false
	}
	cc, ok := ctx.Value(callContextKey{}).(*CallContext)
	return cc, ok && cc != nil
}

// ============================================================================
// 1. MCP 2025-06-18 Structured Tool Outputs (outputSchema + structuredContent)
// ============================================================================

// NewStructuredResult constructs a CallToolResult carrying both structuredContent
// and a JSON-serialized TextContent fallback block for backwards compatibility.
func NewStructuredResult(structured any) (*CallToolResult, error) {
	if structured == nil {
		return nil, errors.New("mcp: structuredContent must not be nil")
	}
	encoded, err := json.Marshal(structured)
	if err != nil {
		return nil, fmt.Errorf("mcp: marshal structuredContent: %w", err)
	}
	var normalized any
	dec := json.NewDecoder(bytes.NewReader(encoded))
	dec.UseNumber()
	if err := dec.Decode(&normalized); err != nil {
		return nil, fmt.Errorf("mcp: decode structuredContent: %w", err)
	}
	return &CallToolResult{
		Content:           []Content{TextContent{Type: "text", Text: string(encoded)}},
		StructuredContent: structured,
	}, nil
}

// MustStructuredResult constructs a CallToolResult from structured or panics if marshaling fails.
func MustStructuredResult(structured any) *CallToolResult {
	res, err := NewStructuredResult(structured)
	if err != nil {
		panic(err)
	}
	return res
}

// ValidateStructuredOutput validates a structured output value (struct, map, or raw JSON)
// against an MCP Tool OutputSchema or Elicitation RequestedSchema.
func ValidateStructuredOutput(schema *Schema, structured any) error {
	if schema == nil {
		return nil
	}
	if structured == nil {
		return errors.New("structured content is nil")
	}
	var raw []byte
	switch v := structured.(type) {
	case json.RawMessage:
		raw = v
	case []byte:
		raw = v
	default:
		b, err := json.Marshal(structured)
		if err != nil {
			return fmt.Errorf("marshal structured content: %w", err)
		}
		raw = b
	}
	return validateRawJSONAgainstSchema(schema, raw)
}

func validateRawJSONAgainstSchema(schema *Schema, raw []byte) error {
	if schema == nil {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errors.New("empty structured JSON payload")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return fmt.Errorf("invalid structured JSON: %w", err)
	}
	if dec.More() {
		return errors.New("unexpected trailing tokens in structured JSON")
	}
	return validateValue(schema, "$", val)
}

func finalizeStructuredToolResult(toolName string, outputSchema *Schema, res *CallToolResult) *Error {
	if res == nil || res.IsError {
		return nil
	}
	if res.StructuredContent == nil {
		if outputSchema != nil {
			return NewError(CodeInternalError, fmt.Sprintf("tool %q declared outputSchema but returned nil structuredContent", toolName))
		}
		return nil
	}

	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		return NewError(CodeInternalError, fmt.Sprintf("marshal structuredContent for tool %q: %v", toolName, err))
	}
	if outputSchema != nil {
		if err := validateRawJSONAgainstSchema(outputSchema, raw); err != nil {
			return NewError(CodeInternalError, fmt.Sprintf("invalid structuredContent for tool %q: %v", toolName, err))
		}
	}
	if len(res.Content) == 0 {
		res.Content = []Content{TextContent{Type: "text", Text: string(raw)}}
	}
	return nil
}

// ============================================================================
// 2. Bidirectional Server-to-Client Elicitation, Sampling & Roots (2025-06-18)
// ============================================================================

// ElicitationAction represents the user's response action in `elicitation/create`.
type ElicitationAction string

const (
	ElicitationAccept  ElicitationAction = "accept"
	ElicitationDecline ElicitationAction = "decline"
	ElicitationCancel  ElicitationAction = "cancel"
)

// ElicitationRequest represents `elicitation/create` parameters sent from server to client.
type ElicitationRequest struct {
	Message         string       `json:"message"`
	RequestedSchema *Schema      `json:"requestedSchema,omitempty"`
	Meta            *RequestMeta `json:"_meta,omitempty"`
}

// ElicitationResult is returned by the client from `elicitation/create`.
type ElicitationResult struct {
	Action  ElicitationAction `json:"action"`
	Content map[string]any    `json:"content,omitempty"`
}

// ElicitationHandler processes server-initiated `elicitation/create` requests on a Client.
type ElicitationHandler func(ctx context.Context, req ElicitationRequest) (*ElicitationResult, error)

// Elicit sends a bidirectional `elicitation/create` request from the server handler to the
// connected client and validates `accept` (against RequestedSchema), `decline`, and `cancel`.
func (cc *CallContext) Elicit(ctx context.Context, req ElicitationRequest) (*ElicitationResult, error) {
	if cc == nil || cc.session == nil {
		return nil, ErrSessionClosed
	}
	return cc.session.elicitClient(ctx, cc.requestID, req)
}

// CreateSamplingMessage sends a bidirectional `sampling/createMessage` request from the server
// handler to the connected client (companion alias to CreateMessage).
func (cc *CallContext) CreateSamplingMessage(ctx context.Context, req SamplingRequest) (*SamplingResult, error) {
	return cc.CreateMessage(ctx, req)
}

// Elicit invokes `elicitation/create` using the active *CallContext carried in ctx.
func Elicit(ctx context.Context, req ElicitationRequest) (*ElicitationResult, error) {
	cc, ok := CallContextFromContext(ctx)
	if !ok {
		return nil, ErrSessionClosed
	}
	return cc.Elicit(ctx, req)
}

// ListRoots invokes `roots/list` using the active *CallContext carried in ctx.
func ListRoots(ctx context.Context) ([]Root, error) {
	cc, ok := CallContextFromContext(ctx)
	if !ok {
		return nil, ErrSessionClosed
	}
	return cc.ListRoots(ctx)
}

// CreateSamplingMessage invokes `sampling/createMessage` using the active *CallContext carried in ctx.
func CreateSamplingMessage(ctx context.Context, req SamplingRequest) (*SamplingResult, error) {
	cc, ok := CallContextFromContext(ctx)
	if !ok {
		return nil, ErrSessionClosed
	}
	return cc.CreateSamplingMessage(ctx, req)
}

// ActiveSessionIDs returns sorted IDs of all initialized sessions currently attached to s.
func (s *Server) ActiveSessionIDs() []string {
	s.sessMu.RLock()
	ids := make([]string, 0, len(s.sessions))
	for id, sess := range s.sessions {
		if sess.isInitialized() {
			ids = append(ids, id)
		}
	}
	s.sessMu.RUnlock()
	sort.Strings(ids)
	return ids
}

func (s *Server) lookupInitializedSession(sessionID string) (*serverSession, error) {
	s.sessMu.RLock()
	sess, ok := s.sessions[sessionID]
	s.sessMu.RUnlock()
	if !ok || sess == nil || !sess.isInitialized() {
		return nil, ErrSessionClosed
	}
	return sess, nil
}

// ElicitSession invokes `elicitation/create` over an active initialized session (stdio, memory, or HTTP SSE).
func (s *Server) ElicitSession(ctx context.Context, sessionID string, req ElicitationRequest) (*ElicitationResult, error) {
	sess, err := s.lookupInitializedSession(sessionID)
	if err != nil {
		return nil, err
	}
	return sess.elicitClient(ctx, ID{}, req)
}

// ListSessionRoots invokes `roots/list` over an active initialized session.
func (s *Server) ListSessionRoots(ctx context.Context, sessionID string) ([]Root, error) {
	sess, err := s.lookupInitializedSession(sessionID)
	if err != nil {
		return nil, err
	}
	if sess.ClientCapabilities().Roots == nil {
		return nil, ErrNoRootsClient
	}
	var out ListRootsResult
	if err := sess.callClient(ctx, ID{}, MethodRootsList, struct{}{}, &out); err != nil {
		return nil, err
	}
	return out.Roots, nil
}

// CreateSessionSamplingMessage invokes `sampling/createMessage` over an active initialized session.
func (s *Server) CreateSessionSamplingMessage(ctx context.Context, sessionID string, req SamplingRequest) (*SamplingResult, error) {
	sess, err := s.lookupInitializedSession(sessionID)
	if err != nil {
		return nil, err
	}
	if sess.ClientCapabilities().Sampling == nil {
		return nil, ErrNoSamplingClient
	}
	var out SamplingResult
	if err := sess.callClient(ctx, ID{}, MethodSamplingCreateMessage, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (ss *serverSession) elicitClient(ctx context.Context, originReqID ID, req ElicitationRequest) (*ElicitationResult, error) {
	if strings.TrimSpace(req.Message) == "" {
		return nil, errors.New("mcp: elicitation message must not be empty")
	}
	caps := ss.ClientCapabilities()
	if caps.Elicitation == nil {
		return nil, ErrNoElicitationClient
	}
	var rawResp json.RawMessage
	if err := ss.callClient(ctx, originReqID, MethodElicitationCreate, req, &rawResp); err != nil {
		return nil, err
	}
	return decodeAndValidateElicitationResult(req.RequestedSchema, rawResp)
}

func decodeAndValidateElicitationResult(requestedSchema *Schema, rawResp []byte) (*ElicitationResult, error) {
	var wire struct {
		Action  ElicitationAction `json:"action"`
		Content json.RawMessage   `json:"content,omitempty"`
	}
	if err := json.Unmarshal(rawResp, &wire); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidElicitationResponse, err)
	}
	switch wire.Action {
	case ElicitationAccept:
		var contentMap map[string]any
		trimmed := bytes.TrimSpace(wire.Content)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			if err := json.Unmarshal(trimmed, &contentMap); err != nil {
				return nil, fmt.Errorf("%w: accept content must be a JSON object: %v", ErrInvalidElicitationResponse, err)
			}
		}
		if requestedSchema != nil {
			if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
				return nil, fmt.Errorf("%w: accept action missing content for requestedSchema", ErrInvalidElicitationResponse)
			}
			if err := validateRawJSONAgainstSchema(requestedSchema, trimmed); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidElicitationResponse, err)
			}
		}
		return &ElicitationResult{
			Action:  ElicitationAccept,
			Content: contentMap,
		}, nil

	case ElicitationDecline, ElicitationCancel:
		return &ElicitationResult{
			Action: wire.Action,
		}, nil

	default:
		return nil, fmt.Errorf("%w: unsupported elicitation action %q", ErrInvalidElicitationResponse, wire.Action)
	}
}

func (c *Client) executeElicitationRequest(ctx context.Context, req *Request) *Response {
	if c.cfg.ElicitationHandler == nil {
		return NewErrorResponse(req.ID, NewError(CodeMethodNotFound, "client does not support elicitation/create"))
	}
	var er ElicitationRequest
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &er); err != nil {
			return NewErrorResponse(req.ID, NewError(CodeInvalidParams, "invalid elicitation/create params: "+err.Error()))
		}
	}
	if strings.TrimSpace(er.Message) == "" {
		return NewErrorResponse(req.ID, NewError(CodeInvalidParams, "elicitation/create requires non-empty message"))
	}

	res, err := c.cfg.ElicitationHandler(ctx, er)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		var rpcErr *Error
		if errors.As(err, &rpcErr) {
			return NewErrorResponse(req.ID, rpcErr)
		}
		return NewErrorResponse(req.ID, NewError(CodeInternalError, err.Error()))
	}
	if res == nil {
		return NewErrorResponse(req.ID, NewError(CodeInternalError, "elicitation handler returned nil result"))
	}
	switch res.Action {
	case ElicitationAccept:
		if er.RequestedSchema != nil {
			if res.Content == nil {
				return NewErrorResponse(req.ID, NewError(CodeInvalidParams, "elicitation accept requires content matching requestedSchema"))
			}
			if err := ValidateStructuredOutput(er.RequestedSchema, res.Content); err != nil {
				return NewErrorResponse(req.ID, NewError(CodeInvalidParams, "elicitation content failed requestedSchema validation: "+err.Error()))
			}
		}
	case ElicitationDecline, ElicitationCancel:
		// Valid terminal user rejection/cancellation states.
	default:
		return NewErrorResponse(req.ID, NewError(CodeInvalidParams, fmt.Sprintf("invalid elicitation action %q", res.Action)))
	}

	r, err := NewResultResponse(req.ID, res)
	if err != nil {
		return NewErrorResponse(req.ID, NewError(CodeInternalError, err.Error()))
	}
	return r
}

// ============================================================================
// 3. Live Resource Subscription Registry & Bounded Non-Blocking Delivery
// ============================================================================

// ResourceEvent represents a server-side resource lifecycle notification emitted
// to local Go watchers and subscribed MCP client sessions.
type ResourceEvent struct {
	Method string
	URI    string
}

// SubscriptionRegistry manages thread-safe resource URI subscriptions across MCP
// sessions and local watchers with bounded, non-blocking notification fan-out.
type SubscriptionRegistry struct {
	bufCap  int
	mu      sync.RWMutex
	byURI   map[string]map[string]*serverSession
	bySess  map[string]map[string]struct{}
	localID uint64
	locals  map[uint64]chan ResourceEvent

	delivered atomic.Uint64
	dropped   atomic.Uint64
}

func newSubscriptionRegistry(bufCap int) *SubscriptionRegistry {
	if bufCap <= 0 {
		bufCap = defaultSubscriberBufferSize
	}
	return &SubscriptionRegistry{
		bufCap: bufCap,
		byURI:  make(map[string]map[string]*serverSession),
		bySess: make(map[string]map[string]struct{}),
		locals: make(map[uint64]chan ResourceEvent),
	}
}

func (r *SubscriptionRegistry) subscribeSession(ss *serverSession, uri string) {
	if ss == nil || uri == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-ss.done:
		return
	default:
	}
	subs := r.byURI[uri]
	if subs == nil {
		subs = make(map[string]*serverSession)
		r.byURI[uri] = subs
	}
	subs[ss.id] = ss

	uris := r.bySess[ss.id]
	if uris == nil {
		uris = make(map[string]struct{})
		r.bySess[ss.id] = uris
	}
	uris[uri] = struct{}{}
}

func (r *SubscriptionRegistry) unsubscribeSession(sessionID, uri string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if subs, ok := r.byURI[uri]; ok {
		delete(subs, sessionID)
		if len(subs) == 0 {
			delete(r.byURI, uri)
		}
	}
	if uris, ok := r.bySess[sessionID]; ok {
		delete(uris, uri)
		if len(uris) == 0 {
			delete(r.bySess, sessionID)
		}
	}
}

func (r *SubscriptionRegistry) removeSession(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	uris, ok := r.bySess[sessionID]
	if !ok {
		return
	}
	for uri := range uris {
		if subs, exists := r.byURI[uri]; exists {
			delete(subs, sessionID)
			if len(subs) == 0 {
				delete(r.byURI, uri)
			}
		}
	}
	delete(r.bySess, sessionID)
}

func (r *SubscriptionRegistry) subscribersForURI(uri string) ([]*serverSession, []chan ResourceEvent) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var sessions []*serverSession
	if subs, ok := r.byURI[uri]; ok && len(subs) > 0 {
		sessions = make([]*serverSession, 0, len(subs))
		for _, ss := range subs {
			if ss.isInitialized() {
				sessions = append(sessions, ss)
			}
		}
	}
	var locals []chan ResourceEvent
	if len(r.locals) > 0 {
		locals = make([]chan ResourceEvent, 0, len(r.locals))
		for _, ch := range r.locals {
			locals = append(locals, ch)
		}
	}
	return sessions, locals
}

func (r *SubscriptionRegistry) notifyListChanged() {
	r.mu.RLock()
	locals := make([]chan ResourceEvent, 0, len(r.locals))
	for _, ch := range r.locals {
		locals = append(locals, ch)
	}
	r.mu.RUnlock()
	ev := ResourceEvent{Method: NotificationResourcesChanged}
	for _, ch := range locals {
		select {
		case ch <- ev:
			r.delivered.Add(1)
		default:
			r.dropped.Add(1)
		}
	}
}

// SubscriberCount returns the number of active sessions subscribed to uri.
func (r *SubscriptionRegistry) SubscriberCount(uri string) int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.byURI[uri])
}

// SubscribedURIs returns a sorted snapshot of all resource URIs with >= 1 active subscriber.
func (r *SubscriptionRegistry) SubscribedURIs() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	uris := make([]string, 0, len(r.byURI))
	for uri, subs := range r.byURI {
		if len(subs) > 0 {
			uris = append(uris, uri)
		}
	}
	r.mu.RUnlock()
	sort.Strings(uris)
	return uris
}

// SessionURIs returns a sorted snapshot of all resource URIs subscribed by sessionID.
func (r *SubscriptionRegistry) SessionURIs(sessionID string) []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	set := r.bySess[sessionID]
	uris := make([]string, 0, len(set))
	for uri := range set {
		uris = append(uris, uri)
	}
	r.mu.RUnlock()
	sort.Strings(uris)
	return uris
}

// DeliveredCount returns the total number of resource notifications enqueued without dropping.
func (r *SubscriptionRegistry) DeliveredCount() uint64 {
	if r == nil {
		return 0
	}
	return r.delivered.Load()
}

// DroppedCount returns the total number of notifications dropped due to full subscriber buffers.
func (r *SubscriptionRegistry) DroppedCount() uint64 {
	if r == nil {
		return 0
	}
	return r.dropped.Load()
}

// Watch registers a bounded non-blocking local event listener for resource updates and list changes.
func (r *SubscriptionRegistry) Watch(buffer int) (<-chan ResourceEvent, func()) {
	if buffer <= 0 {
		buffer = r.bufCap
	}
	ch := make(chan ResourceEvent, buffer)
	r.mu.Lock()
	r.localID++
	id := r.localID
	r.locals[id] = ch
	r.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.locals, id)
			r.mu.Unlock()
		})
	}
	return ch, unsub
}

// Subscriptions returns the server's thread-safe SubscriptionRegistry.
func (s *Server) Subscriptions() *SubscriptionRegistry {
	return s.subReg
}

// ResourceSubscriberCount returns the number of active sessions subscribed to uri.
func (s *Server) ResourceSubscriberCount(uri string) int {
	return s.subReg.SubscriberCount(uri)
}

// UnregisterResource removes a static resource by URI and broadcasts `notifications/resources/list_changed`
// when it existed.
func (s *Server) UnregisterResource(uri string) bool {
	s.mu.Lock()
	_, exists := s.resources[uri]
	if exists {
		delete(s.resources, uri)
		for i, u := range s.resourceOrder {
			if u == uri {
				s.resourceOrder = append(s.resourceOrder[:i], s.resourceOrder[i+1:]...)
				break
			}
		}
	}
	s.mu.Unlock()
	if exists {
		s.NotifyResourcesChanged()
	}
	return exists
}

func (s *Server) publishResourceUpdated(uri string) {
	if uri == "" || s.subReg == nil {
		return
	}
	notif, err := NewNotification(NotificationResourceUpdated, ResourceUpdatedNotification{URI: uri})
	if err != nil {
		return
	}
	raw, err := json.Marshal(notif)
	if err != nil {
		return
	}
	sessions, locals := s.subReg.subscribersForURI(uri)
	for _, sess := range sessions {
		if sess.enqueueNotification(raw) {
			s.subReg.delivered.Add(1)
		} else {
			s.subReg.dropped.Add(1)
		}
	}
	ev := ResourceEvent{Method: NotificationResourceUpdated, URI: uri}
	for _, ch := range locals {
		select {
		case ch <- ev:
			s.subReg.delivered.Add(1)
		default:
			s.subReg.dropped.Add(1)
		}
	}
}

func (ss *serverSession) enqueueNotification(raw []byte) bool {
	cp := make([]byte, len(raw))
	copy(cp, raw)

	ss.notifMu.Lock()
	if ss.notifClosed {
		ss.notifMu.Unlock()
		return false
	}
	if !ss.notifStarted {
		ss.notifStarted = true
		ss.notifWG.Add(1)
		go ss.runNotificationPump()
	}
	ss.notifMu.Unlock()

	select {
	case <-ss.done:
		return false
	case ss.notifQueue <- cp:
		return true
	default:
		return false
	}
}

func (ss *serverSession) runNotificationPump() {
	defer ss.notifWG.Done()
	for {
		select {
		case <-ss.done:
			return
		case msg := <-ss.notifQueue:
			select {
			case <-ss.done:
				return
			default:
			}
			_ = ss.sendOutbound(ID{}, msg)
		}
	}
}

// ============================================================================
// 4. Cryptographic Capability-Attenuated Tool Sandbox (HMAC-SHA256)
// ============================================================================

// CapabilityBudgetHop records an ancestor token's call limit inside an attenuated
// CapabilityToken so delegating multiple child tokens cannot bypass parent MaxCalls.
type CapabilityBudgetHop struct {
	TokenID  string `json:"tokenId"`
	MaxCalls int    `json:"maxCalls"`
}

// CapabilityToken is an HMAC-SHA256 signed capability token attenuating tool invocations,
// resource URI prefixes, call budgets, and expiration timestamps.
type CapabilityToken struct {
	TokenID                    string                `json:"tokenId"`
	ParentID                   string                `json:"parentId,omitempty"`
	Principal                  string                `json:"principal,omitempty"`
	IssuedAtUnix               int64                 `json:"issuedAtUnix"`
	ExpiresAtUnix              int64                 `json:"expiresAtUnix"`
	AllowedTools               []string              `json:"allowedTools"`
	AllowedResourceURIPrefixes []string              `json:"allowedResourceURIPrefixes"`
	MaxCalls                   int                   `json:"maxCalls"`
	Lineage                    []CapabilityBudgetHop `json:"lineage,omitempty"`
	ParentSignature            string                `json:"parentSignature,omitempty"`
	Signature                  string                `json:"signature"`
}

// NewCapabilityToken mints and HMAC-SHA256 signs a root CapabilityToken.
func NewCapabilityToken(secret []byte, spec CapabilityToken) (*CapabilityToken, error) {
	if len(secret) == 0 {
		return nil, errors.New("mcp: capability signing secret must not be empty")
	}
	if spec.ExpiresAtUnix <= 0 {
		return nil, errors.New("mcp: capability token ExpiresAtUnix must be positive")
	}
	if spec.MaxCalls < 0 {
		return nil, errors.New("mcp: capability token MaxCalls must be >= 0")
	}
	for _, pfx := range spec.AllowedResourceURIPrefixes {
		if containsDotDotSegment(pfx) || strings.TrimSpace(pfx) == "" {
			return nil, fmt.Errorf("mcp: invalid AllowedResourceURIPrefix %q", pfx)
		}
	}

	tokID := strings.TrimSpace(spec.TokenID)
	if tokID == "" {
		var rnd [16]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, err
		}
		tokID = "cap-" + hex.EncodeToString(rnd[:])
	}
	issued := spec.IssuedAtUnix
	if issued <= 0 {
		issued = time.Now().Unix()
	}

	tools := slices.Clone(spec.AllowedTools)
	if tools == nil {
		tools = []string{}
	}
	prefixes := slices.Clone(spec.AllowedResourceURIPrefixes)
	if prefixes == nil {
		prefixes = []string{}
	}

	tok := &CapabilityToken{
		TokenID:                    tokID,
		Principal:                  spec.Principal,
		IssuedAtUnix:               issued,
		ExpiresAtUnix:              spec.ExpiresAtUnix,
		AllowedTools:               tools,
		AllowedResourceURIPrefixes: prefixes,
		MaxCalls:                   spec.MaxCalls,
	}
	tok.Signature = computeCapabilityHMAC(secret, tok)
	return tok, nil
}

// MintCapabilityToken is an alias for NewCapabilityToken.
func MintCapabilityToken(secret []byte, spec CapabilityToken) (*CapabilityToken, error) {
	return NewCapabilityToken(secret, spec)
}

// AttenuateCapabilityToken derives a cryptographically signed child CapabilityToken from parent,
// strictly enforcing monotonic narrowing across AllowedTools, AllowedResourceURIPrefixes,
// MaxCalls, and ExpiresAtUnix, and rejecting any privilege escalation attempt.
func AttenuateCapabilityToken(secret []byte, parent *CapabilityToken, narrower CapabilityToken) (*CapabilityToken, error) {
	if len(secret) == 0 {
		return nil, errors.New("mcp: capability signing secret must not be empty")
	}
	if parent == nil {
		return nil, fmt.Errorf("%w: nil parent capability token", ErrCapabilityInvalidSignature)
	}
	if err := verifyCapabilitySignatureOnly(secret, parent); err != nil {
		return nil, err
	}

	// 1. Expiration attenuation: child must have positive ExpiresAtUnix <= parent.ExpiresAtUnix.
	if narrower.ExpiresAtUnix <= 0 || narrower.ExpiresAtUnix > parent.ExpiresAtUnix {
		return nil, fmt.Errorf("%w: ExpiresAtUnix %d exceeds parent %d", ErrCapabilityEscalation, narrower.ExpiresAtUnix, parent.ExpiresAtUnix)
	}

	// 2. MaxCalls attenuation: child must have 0 <= MaxCalls <= parent.MaxCalls.
	if narrower.MaxCalls < 0 || narrower.MaxCalls > parent.MaxCalls {
		return nil, fmt.Errorf("%w: MaxCalls %d exceeds parent %d", ErrCapabilityEscalation, narrower.MaxCalls, parent.MaxCalls)
	}

	// 3. AllowedTools subset attenuation.
	for _, t := range narrower.AllowedTools {
		if t == "*" {
			if !slices.Contains(parent.AllowedTools, "*") {
				return nil, fmt.Errorf("%w: wildcard tool '*' not permitted by parent", ErrCapabilityEscalation)
			}
			continue
		}
		if !parent.AllowsTool(t) {
			return nil, fmt.Errorf("%w: tool %q not permitted by parent %v", ErrCapabilityEscalation, t, parent.AllowedTools)
		}
	}

	// 4. AllowedResourceURIPrefixes sub-prefix attenuation.
	for _, childPfx := range narrower.AllowedResourceURIPrefixes {
		if strings.TrimSpace(childPfx) == "" || containsDotDotSegment(childPfx) {
			return nil, fmt.Errorf("%w: invalid resource URI prefix %q", ErrCapabilityEscalation, childPfx)
		}
		if !parent.AllowsResourcePrefix(childPfx) {
			return nil, fmt.Errorf("%w: resource prefix %q widens parent prefixes %v", ErrCapabilityEscalation, childPfx, parent.AllowedResourceURIPrefixes)
		}
	}

	tokID := strings.TrimSpace(narrower.TokenID)
	if tokID == "" || tokID == parent.TokenID {
		var rnd [16]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, err
		}
		tokID = "cap-" + hex.EncodeToString(rnd[:])
	}
	issued := narrower.IssuedAtUnix
	if issued <= 0 {
		issued = time.Now().Unix()
	}
	principal := narrower.Principal
	if principal == "" {
		principal = parent.Principal
	}

	lineage := make([]CapabilityBudgetHop, 0, len(parent.Lineage)+1)
	lineage = append(lineage, parent.Lineage...)
	lineage = append(lineage, CapabilityBudgetHop{
		TokenID:  parent.TokenID,
		MaxCalls: parent.MaxCalls,
	})

	tools := slices.Clone(narrower.AllowedTools)
	if tools == nil {
		tools = []string{}
	}
	prefixes := slices.Clone(narrower.AllowedResourceURIPrefixes)
	if prefixes == nil {
		prefixes = []string{}
	}

	child := &CapabilityToken{
		TokenID:                    tokID,
		ParentID:                   parent.TokenID,
		Principal:                  principal,
		IssuedAtUnix:               issued,
		ExpiresAtUnix:              narrower.ExpiresAtUnix,
		AllowedTools:               tools,
		AllowedResourceURIPrefixes: prefixes,
		MaxCalls:                   narrower.MaxCalls,
		Lineage:                    lineage,
		ParentSignature:            parent.Signature,
	}
	child.Signature = computeCapabilityHMAC(secret, child)
	return child, nil
}

// VerifyCapabilityToken checks the HMAC-SHA256 signature and expiration timestamp of tok.
func VerifyCapabilityToken(secret []byte, tok *CapabilityToken, now time.Time) error {
	if err := verifyCapabilitySignatureOnly(secret, tok); err != nil {
		return err
	}
	if tok.ExpiresAtUnix <= 0 || now.Unix() > tok.ExpiresAtUnix {
		return ErrCapabilityExpired
	}
	return nil
}

func verifyCapabilitySignatureOnly(secret []byte, tok *CapabilityToken) error {
	if len(secret) == 0 || tok == nil || tok.TokenID == "" || len(tok.Signature) != sha256.Size*2 {
		return ErrCapabilityInvalidSignature
	}
	var hexSig [sha256.Size * 2]byte
	copy(hexSig[:], tok.Signature)
	var gotSig [sha256.Size]byte
	if n, err := hex.Decode(gotSig[:], hexSig[:]); err != nil || n != sha256.Size {
		return ErrCapabilityInvalidSignature
	}
	wantSig := computeCapabilityHMACSum(secret, tok)
	if !hmac.Equal(gotSig[:], wantSig[:]) {
		return ErrCapabilityInvalidSignature
	}
	return nil
}

func computeCapabilityHMAC(secret []byte, tok *CapabilityToken) string {
	sum := computeCapabilityHMACSum(secret, tok)
	return hex.EncodeToString(sum[:])
}

func computeCapabilityHMACSum(secret []byte, tok *CapabilityToken) [sha256.Size]byte {
	mac := hmac.New(sha256.New, secret)
	var scratch [8]byte
	writeStr := func(s string) {
		binary.BigEndian.PutUint32(scratch[:4], uint32(len(s)))
		_, _ = mac.Write(scratch[:4])
		_, _ = io.WriteString(mac, s)
	}
	writeInt64 := func(v int64) {
		binary.BigEndian.PutUint64(scratch[:], uint64(v))
		_, _ = mac.Write(scratch[:])
	}

	writeStr("RAWGO-MCP-CAP-V1")
	writeStr(tok.TokenID)
	writeStr(tok.ParentID)
	writeStr(tok.Principal)
	writeInt64(tok.IssuedAtUnix)
	writeInt64(tok.ExpiresAtUnix)
	writeInt64(int64(tok.MaxCalls))

	writeInt64(int64(len(tok.AllowedTools)))
	for _, t := range tok.AllowedTools {
		writeStr(t)
	}
	writeInt64(int64(len(tok.AllowedResourceURIPrefixes)))
	for _, p := range tok.AllowedResourceURIPrefixes {
		writeStr(p)
	}
	writeInt64(int64(len(tok.Lineage)))
	for _, hop := range tok.Lineage {
		writeStr(hop.TokenID)
		writeInt64(int64(hop.MaxCalls))
	}
	writeStr(tok.ParentSignature)

	var out [sha256.Size]byte
	mac.Sum(out[:0])
	return out
}

// AllowsTool reports whether toolName is permitted by t.AllowedTools.
func (t *CapabilityToken) AllowsTool(toolName string) bool {
	if t == nil || toolName == "" {
		return false
	}
	for _, allowed := range t.AllowedTools {
		if allowed == "*" || allowed == toolName {
			return true
		}
	}
	return false
}

// AllowsResourcePrefix reports whether candidatePrefix is covered by at least one prefix in t.AllowedResourceURIPrefixes.
func (t *CapabilityToken) AllowsResourcePrefix(candidatePrefix string) bool {
	if t == nil || candidatePrefix == "" || containsDotDotSegment(candidatePrefix) {
		return false
	}
	for _, pfx := range t.AllowedResourceURIPrefixes {
		if pfx == "*" || strings.HasPrefix(candidatePrefix, pfx) {
			return true
		}
	}
	return false
}

// AllowsResourceURI reports whether uri is permitted by t.AllowedResourceURIPrefixes.
func (t *CapabilityToken) AllowsResourceURI(uri string) bool {
	return t.AllowsResourcePrefix(uri)
}

// Encode serializes t into a compact URL-safe base64 token string suitable for headers or `_meta`.
func (t *CapabilityToken) Encode() (string, error) {
	if t == nil {
		return "", errors.New("mcp: nil capability token")
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeCapabilityToken decodes a CapabilityToken produced by Encode() or raw JSON.
func DecodeCapabilityToken(encoded string) (*CapabilityToken, error) {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return nil, ErrCapabilityMissing
	}
	var raw []byte
	if trimmed[0] == '{' {
		raw = []byte(trimmed)
	} else {
		decoded, err := base64.RawURLEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("%w: malformed token encoding", ErrCapabilityInvalidSignature)
		}
		raw = decoded
	}
	var tok CapabilityToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, fmt.Errorf("%w: invalid token JSON", ErrCapabilityInvalidSignature)
	}
	return &tok, nil
}

func containsDotDotSegment(uri string) bool {
	if strings.Contains(uri, "..") {
		for _, seg := range strings.FieldsFunc(uri, func(r rune) bool { return r == '/' || r == '\\' }) {
			if seg == ".." {
				return true
			}
		}
	}
	return false
}

// WithCapabilityToken attaches a CapabilityToken (or encoded token string) to ctx so Client
// requests (`CallTool`, `ListTools`, `ReadResource`, `SubscribeResource`, etc.) automatically
// carry it over stdio, memory, or HTTP transports.
func WithCapabilityToken(ctx context.Context, token any) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	var encoded string
	switch v := token.(type) {
	case string:
		encoded = v
	case *CapabilityToken:
		if v != nil {
			encoded, _ = v.Encode()
		}
	case CapabilityToken:
		encoded, _ = v.Encode()
	}
	return context.WithValue(ctx, capabilityTokenCtxKey{}, encoded)
}

func capabilityTokenFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	s, _ := ctx.Value(capabilityTokenCtxKey{}).(string)
	return s
}

func attachCapabilityTokenToParams(params any, capToken string) (json.RawMessage, error) {
	if capToken == "" {
		return marshalOptionalParams(params)
	}
	if params == nil {
		return json.Marshal(struct {
			Meta RequestMeta `json:"_meta"`
		}{
			Meta: RequestMeta{CapabilityToken: capToken},
		})
	}
	raw, err := marshalOptionalParams(params)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return json.Marshal(struct {
			Meta RequestMeta `json:"_meta"`
		}{
			Meta: RequestMeta{CapabilityToken: capToken},
		})
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return raw, nil
	}
	var meta map[string]any
	if existingMeta, ok := obj["_meta"]; ok && len(existingMeta) > 0 {
		_ = json.Unmarshal(existingMeta, &meta)
	}
	if meta == nil {
		meta = make(map[string]any, 1)
	}
	if _, exists := meta["capabilityToken"]; !exists || meta["capabilityToken"] == "" {
		meta["capabilityToken"] = capToken
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	obj["_meta"] = metaBytes
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CapabilityAuthenticator returns an HTTP Authenticator that verifies Bearer CapabilityTokens
// and binds the verified token into AuthInfo so HTTP and CapabilityGuard compose seamlessly.
func CapabilityAuthenticator(secret []byte, nowFn ...func() time.Time) Authenticator {
	secretCopy := slices.Clone(secret)
	clock := time.Now
	if len(nowFn) > 0 && nowFn[0] != nil {
		clock = nowFn[0]
	}
	return func(_ context.Context, _ *http.Request, bearerToken string) (*AuthInfo, error) {
		tok, err := DecodeCapabilityToken(bearerToken)
		if err != nil {
			return nil, err
		}
		if err := VerifyCapabilityToken(secretCopy, tok, clock()); err != nil {
			return nil, err
		}
		p := tok.Principal
		if p == "" {
			p = tok.TokenID
		}
		return &AuthInfo{
			Principal: p,
			Scopes:    slices.Clone(tok.AllowedTools),
			Claims: map[string]any{
				"capabilityToken": bearerToken,
				"tokenID":         tok.TokenID,
			},
		}, nil
	}
}

// CapabilityGuardOption customizes a CapabilityGuard attached via WithCapabilityGuard.
type CapabilityGuardOption func(*CapabilityGuard)

// WithCapabilityClock overrides the wall clock used to evaluate ExpiresAtUnix (useful in tests).
func WithCapabilityClock(nowFn func() time.Time) CapabilityGuardOption {
	return func(g *CapabilityGuard) {
		if nowFn != nil {
			g.nowFn = nowFn
		}
	}
}

// WithMaxTrackedTokens bounds the number of simultaneously active capability tokens tracked
// in memory for call-budget accounting. Expired tokens are swept automatically before capacity
// checks; active unexpired tokens are never silently evicted (preventing MaxCalls budget resets).
func WithMaxTrackedTokens(max int) CapabilityGuardOption {
	return func(g *CapabilityGuard) {
		if max > 0 {
			g.maxTracked = max
		}
	}
}

const maxVerifiedCapabilityCache = 512

type trackedTokenBudget struct {
	calls         int
	expiresAtUnix int64
}

// CapabilityGuard enforces HMAC-SHA256 signed CapabilityToken permissions, lineage revocation,
// and bounded-memory atomic call budgets on a Server.
type CapabilityGuard struct {
	secret     []byte
	nowFn      func() time.Time
	maxTracked int

	cacheMu  sync.RWMutex
	verified map[string]*CapabilityToken

	hasRevocations atomic.Bool

	mu      sync.Mutex
	calls   map[string]trackedTokenBudget
	revoked map[string]int64 // tokenID -> expiresAtUnix (0 = permanent)
}

// WithCapabilityGuard attaches a cryptographic capability sandbox to srv and returns the active CapabilityGuard.
func WithCapabilityGuard(srv *Server, secret []byte, opts ...CapabilityGuardOption) *CapabilityGuard {
	g := &CapabilityGuard{
		secret:     slices.Clone(secret),
		nowFn:      time.Now,
		maxTracked: DefaultMaxTrackedCapabilityTokens,
		verified:   make(map[string]*CapabilityToken),
		calls:      make(map[string]trackedTokenBudget),
		revoked:    make(map[string]int64),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}
	if g.maxTracked <= 0 {
		g.maxTracked = DefaultMaxTrackedCapabilityTokens
	}
	if srv != nil {
		srv.capMu.Lock()
		srv.capGuard = g
		srv.capMu.Unlock()
	}
	return g
}

func (s *Server) capabilityGuard() *CapabilityGuard {
	s.capMu.RLock()
	g := s.capGuard
	s.capMu.RUnlock()
	return g
}

// RevokeToken permanently revokes tokenID (and any attenuated child tokens carrying tokenID in their Lineage).
func (g *CapabilityGuard) RevokeToken(tokenID string) {
	g.RevokeTokenUntil(tokenID, 0)
}

// RevokeTokenUntil revokes tokenID until expiresAtUnix (0 = permanent).
func (g *CapabilityGuard) RevokeTokenUntil(tokenID string, expiresAtUnix int64) {
	if g == nil {
		return
	}
	tokenID = strings.TrimSpace(tokenID)
	if tokenID == "" {
		return
	}
	nowUnix := g.nowFn().Unix()
	g.mu.Lock()
	if len(g.revoked) >= g.maxTracked {
		g.sweepExpiredLocked(nowUnix)
	}
	g.revoked[tokenID] = expiresAtUnix
	g.hasRevocations.Store(true)
	g.mu.Unlock()
}

// IsRevoked reports whether tokenID is currently revoked on g.
func (g *CapabilityGuard) IsRevoked(tokenID string) bool {
	if g == nil || tokenID == "" || !g.hasRevocations.Load() {
		return false
	}
	nowUnix := g.nowFn().Unix()
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.isRevokedLocked(tokenID, nowUnix)
}

func (g *CapabilityGuard) isRevokedLocked(tokenID string, nowUnix int64) bool {
	exp, ok := g.revoked[tokenID]
	if !ok {
		return false
	}
	if exp > 0 && nowUnix > exp {
		delete(g.revoked, tokenID)
		if len(g.revoked) == 0 {
			g.hasRevocations.Store(false)
		}
		return false
	}
	return true
}

func (g *CapabilityGuard) isTokenOrLineageRevoked(tok *CapabilityToken, nowUnix int64) (string, bool) {
	if !g.hasRevocations.Load() {
		return "", false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.revoked) == 0 {
		g.hasRevocations.Store(false)
		return "", false
	}
	if g.isRevokedLocked(tok.TokenID, nowUnix) {
		return tok.TokenID, true
	}
	for _, hop := range tok.Lineage {
		if g.isRevokedLocked(hop.TokenID, nowUnix) {
			return hop.TokenID, true
		}
	}
	return "", false
}

func (g *CapabilityGuard) sweepExpiredLocked(nowUnix int64) {
	for id, st := range g.calls {
		if st.expiresAtUnix > 0 && nowUnix > st.expiresAtUnix {
			delete(g.calls, id)
		}
	}
	for id, exp := range g.revoked {
		if exp > 0 && nowUnix > exp {
			delete(g.revoked, id)
		}
	}
	if len(g.revoked) == 0 {
		g.hasRevocations.Store(false)
	}
}

// Authenticator returns an HTTP Authenticator backed by g that verifies HMAC-SHA256 signatures,
// expiration timestamps, and instant token/lineage revocation.
func (g *CapabilityGuard) Authenticator() Authenticator {
	return func(_ context.Context, _ *http.Request, bearerToken string) (*AuthInfo, error) {
		if g == nil {
			return nil, ErrCapabilityMissing
		}
		tok, err := DecodeCapabilityToken(bearerToken)
		if err != nil {
			return nil, err
		}
		now := g.nowFn()
		if err := VerifyCapabilityToken(g.secret, tok, now); err != nil {
			return nil, err
		}
		if revID, revoked := g.isTokenOrLineageRevoked(tok, now.Unix()); revoked {
			return nil, fmt.Errorf("%w (%s)", ErrCapabilityRevoked, revID)
		}
		p := tok.Principal
		if p == "" {
			p = tok.TokenID
		}
		return &AuthInfo{
			Principal: p,
			Scopes:    slices.Clone(tok.AllowedTools),
			Claims: map[string]any{
				"capabilityToken": bearerToken,
				"tokenID":         tok.TokenID,
			},
		}, nil
	}
}

// CallCount returns the number of tool calls consumed so far against tokenID.
func (g *CapabilityGuard) CallCount(tokenID string) int {
	if g == nil {
		return 0
	}
	nowUnix := g.nowFn().Unix()
	g.mu.Lock()
	defer g.mu.Unlock()
	st, ok := g.calls[tokenID]
	if !ok {
		return 0
	}
	if st.expiresAtUnix > 0 && nowUnix > st.expiresAtUnix {
		delete(g.calls, tokenID)
		return 0
	}
	return st.calls
}

// TrackedTokenCount sweeps expired token counters and returns the active tracked token count.
func (g *CapabilityGuard) TrackedTokenCount() int {
	if g == nil {
		return 0
	}
	nowUnix := g.nowFn().Unix()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepExpiredLocked(nowUnix)
	return len(g.calls)
}

func (g *CapabilityGuard) extractRawToken(cc *CallContext) string {
	if cc == nil {
		return ""
	}
	if cc.capabilityToken != "" {
		return cc.capabilityToken
	}
	if cc.auth != nil && cc.auth.Claims != nil {
		if s, ok := cc.auth.Claims["capabilityToken"].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func (g *CapabilityGuard) verifyContextToken(cc *CallContext) (*CapabilityToken, *Error) {
	raw := g.extractRawToken(cc)
	if raw == "" {
		return nil, NewError(CodeCapabilityDenied, ErrCapabilityMissing.Error())
	}

	g.cacheMu.RLock()
	tok, cached := g.verified[raw]
	g.cacheMu.RUnlock()

	if !cached {
		decoded, err := DecodeCapabilityToken(raw)
		if err != nil {
			return nil, NewError(CodeCapabilityDenied, err.Error())
		}
		if err := verifyCapabilitySignatureOnly(g.secret, decoded); err != nil {
			return nil, NewError(CodeCapabilityDenied, err.Error())
		}
		tok = decoded
		g.cacheMu.Lock()
		if len(g.verified) >= maxVerifiedCapabilityCache {
			clear(g.verified)
		}
		g.verified[raw] = tok
		g.cacheMu.Unlock()
	}

	nowUnix := g.nowFn().Unix()
	if tok.ExpiresAtUnix <= 0 || nowUnix > tok.ExpiresAtUnix {
		return nil, NewError(CodeCapabilityDenied, ErrCapabilityExpired.Error())
	}
	if revID, revoked := g.isTokenOrLineageRevoked(tok, nowUnix); revoked {
		return nil, NewError(CodeCapabilityDenied, fmt.Sprintf("%s (%s)", ErrCapabilityRevoked.Error(), revID))
	}
	return tok, nil
}

func (g *CapabilityGuard) authorizeToolCall(cc *CallContext, toolName string) *Error {
	tok, rpcErr := g.verifyContextToken(cc)
	if rpcErr != nil {
		return rpcErr
	}
	if !tok.AllowsTool(toolName) {
		return NewError(CodeCapabilityDenied, fmt.Sprintf("%s: %q", ErrCapabilityToolDenied.Error(), toolName))
	}

	nowUnix := g.nowFn().Unix()
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.calls[tok.TokenID].calls >= tok.MaxCalls {
		return NewError(CodeCapabilityDenied, fmt.Sprintf("%s (token %s limit %d)", ErrCapabilityMaxCallsExceeded.Error(), tok.TokenID, tok.MaxCalls))
	}
	for _, hop := range tok.Lineage {
		if g.calls[hop.TokenID].calls >= hop.MaxCalls {
			return NewError(CodeCapabilityDenied, fmt.Sprintf("%s (ancestor %s limit %d)", ErrCapabilityMaxCallsExceeded.Error(), hop.TokenID, hop.MaxCalls))
		}
	}

	neededNew := 0
	if _, exists := g.calls[tok.TokenID]; !exists {
		neededNew++
	}
	for _, hop := range tok.Lineage {
		if _, exists := g.calls[hop.TokenID]; !exists {
			neededNew++
		}
	}
	if neededNew > 0 && len(g.calls)+neededNew > g.maxTracked {
		g.sweepExpiredLocked(nowUnix)
		neededNew = 0
		if _, exists := g.calls[tok.TokenID]; !exists {
			neededNew++
		}
		for _, hop := range tok.Lineage {
			if _, exists := g.calls[hop.TokenID]; !exists {
				neededNew++
			}
		}
		if len(g.calls)+neededNew > g.maxTracked {
			return NewError(CodeServerBusy, ErrCapabilityTrackerFull.Error())
		}
	}

	cur := g.calls[tok.TokenID]
	cur.calls++
	if tok.ExpiresAtUnix > cur.expiresAtUnix {
		cur.expiresAtUnix = tok.ExpiresAtUnix
	}
	g.calls[tok.TokenID] = cur

	for _, hop := range tok.Lineage {
		hc := g.calls[hop.TokenID]
		hc.calls++
		if tok.ExpiresAtUnix > hc.expiresAtUnix {
			hc.expiresAtUnix = tok.ExpiresAtUnix
		}
		g.calls[hop.TokenID] = hc
	}
	return nil
}

func (g *CapabilityGuard) authorizeResourceURI(cc *CallContext, uri string) *Error {
	tok, rpcErr := g.verifyContextToken(cc)
	if rpcErr != nil {
		return rpcErr
	}
	if !tok.AllowsResourceURI(uri) {
		return NewError(CodeCapabilityDenied, fmt.Sprintf("%s: %q", ErrCapabilityResourceDenied.Error(), uri))
	}
	return nil
}
