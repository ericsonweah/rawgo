package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"time"
)

// Sentinel errors for MCP server operations.
var (
	ErrSessionClosed    = errors.New("mcp: session closed")
	ErrRequestCancelled = errors.New("mcp: request cancelled by peer")
	ErrResourceNotFound = errors.New("mcp: resource not found")
	ErrNoSamplingClient = errors.New("mcp: connected client does not support sampling")
	ErrNoRootsClient    = errors.New("mcp: connected client does not support roots")
)

// AuthInfo carries verified caller identity established by an HTTP Authenticator.
type AuthInfo struct {
	Principal string
	Scopes    []string
	Claims    map[string]any
}

// CallContext provides request-scoped metadata and bidirectional server-to-client
// operations (`CreateMessage`, `CreateSamplingMessage`, `Elicit`, `ListRoots`,
// `ReportProgress`) to tool, resource, template, and prompt handlers.
type CallContext struct {
	session         *serverSession
	requestID       ID
	progressToken   any
	capabilityToken string
	auth            *AuthInfo
	rawArgs         json.RawMessage
}

// SessionID returns the session's identifier.
func (cc *CallContext) SessionID() string {
	if cc == nil || cc.session == nil {
		return ""
	}
	return cc.session.id
}

// RequestID returns the JSON-RPC ID of the active client request.
func (cc *CallContext) RequestID() ID {
	if cc == nil {
		return ID{}
	}
	return cc.requestID
}

// ProgressToken returns `_meta.progressToken` supplied by the caller, or nil if absent.
func (cc *CallContext) ProgressToken() any {
	if cc == nil {
		return nil
	}
	return cc.progressToken
}

// ProtocolVersion returns the MCP protocol version negotiated on this session.
func (cc *CallContext) ProtocolVersion() string {
	if cc == nil || cc.session == nil {
		return ""
	}
	return cc.session.NegotiatedVersion()
}

// ClientInfo returns the client implementation metadata supplied during `initialize`.
func (cc *CallContext) ClientInfo() Implementation {
	if cc == nil || cc.session == nil {
		return Implementation{}
	}
	return cc.session.ClientInfo()
}

// ClientCapabilities returns the capabilities advertised by the client during `initialize`.
func (cc *CallContext) ClientCapabilities() ClientCapabilities {
	if cc == nil || cc.session == nil {
		return ClientCapabilities{}
	}
	return cc.session.ClientCapabilities()
}

// AuthInfo returns the verified authentication identity when running over an authenticated transport.
func (cc *CallContext) AuthInfo() *AuthInfo {
	if cc == nil {
		return nil
	}
	return cc.auth
}

// RawArguments returns a copy of the raw JSON tool arguments, if applicable.
func (cc *CallContext) RawArguments() json.RawMessage {
	if cc == nil || len(cc.rawArgs) == 0 {
		return nil
	}
	cp := make(json.RawMessage, len(cc.rawArgs))
	copy(cp, cc.rawArgs)
	return cp
}

// ReportProgress sends a `notifications/progress` notification to the client if the
// in-flight request supplied a `_meta.progressToken`. When no progress token was
// provided by the caller, ReportProgress is a safe no-op returning nil.
func (cc *CallContext) ReportProgress(progress, total float64, message string) error {
	if cc == nil || cc.session == nil || cc.progressToken == nil {
		return nil
	}
	notif, err := NewNotification(NotificationProgress, ProgressNotification{
		ProgressToken: cc.progressToken,
		Progress:      progress,
		Total:         total,
		Message:       message,
	})
	if err != nil {
		return err
	}
	raw, err := json.Marshal(notif)
	if err != nil {
		return err
	}
	return cc.session.sendOutbound(cc.requestID, raw)
}

// CreateMessage sends a bidirectional `sampling/createMessage` request from the server
// to the connected client and awaits the sampled assistant message.
func (cc *CallContext) CreateMessage(ctx context.Context, req SamplingRequest) (*SamplingResult, error) {
	if cc == nil || cc.session == nil {
		return nil, ErrSessionClosed
	}
	caps := cc.session.ClientCapabilities()
	if caps.Sampling == nil {
		return nil, ErrNoSamplingClient
	}
	var out SamplingResult
	if err := cc.session.callClient(ctx, cc.requestID, MethodSamplingCreateMessage, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListRoots sends a bidirectional `roots/list` request from the server to the connected
// client to inspect client-exposed workspace roots.
func (cc *CallContext) ListRoots(ctx context.Context) ([]Root, error) {
	if cc == nil || cc.session == nil {
		return nil, ErrSessionClosed
	}
	caps := cc.session.ClientCapabilities()
	if caps.Roots == nil {
		return nil, ErrNoRootsClient
	}
	var out ListRootsResult
	if err := cc.session.callClient(ctx, cc.requestID, MethodRootsList, struct{}{}, &out); err != nil {
		return nil, err
	}
	return out.Roots, nil
}

// TypedToolHandler handles strongly-typed MCP tool invocations registered via RegisterTypedTool.
type TypedToolHandler[In, Out any] func(ctx context.Context, cc *CallContext, input In) (Out, error)

// ToolHandler handles dynamically-registered MCP tool invocations.
type ToolHandler func(ctx context.Context, cc *CallContext, args map[string]any) (*CallToolResult, error)

// ResourceReader reads a static MCP resource identified by uri.
type ResourceReader func(ctx context.Context, cc *CallContext, uri string) ([]ResourceContents, error)

// TemplateReader reads a dynamic URI-templated MCP resource with extracted parameters.
type TemplateReader func(ctx context.Context, cc *CallContext, uri string, params map[string]string) ([]ResourceContents, error)

// PromptHandler renders an MCP prompt template with validated string arguments.
type PromptHandler func(ctx context.Context, cc *CallContext, args map[string]string) (*GetPromptResult, error)

// Default server batching and concurrency limits.
const (
	DefaultMaxBatchSize            = 128
	DefaultMaxConcurrentBatchCalls = 16
)

// ServerConfig configures an MCP Server instance.
type ServerConfig struct {
	Name                    string
	Version                 string
	Instructions            string
	PageSize                int
	MaxMessageBytes         int
	MaxBatchSize            int
	MaxConcurrentBatchCalls int
	MaxConcurrentToolCalls  int           // Optional server-wide tools/call concurrency bulkhead (<= 0 means unlimited).
	FailFastOnToolBulkhead  bool          // When true, immediately return CodeServerBusy (-32005) if MaxConcurrentToolCalls is full.
	DefaultToolTimeout      time.Duration // Optional per-tools/call deadline applied when > 0.
	SubscriberBufferSize    int
	AllowUninitialized      bool
}

type registeredTool struct {
	tool    Tool
	handler ToolHandler
}

type registeredResource struct {
	resource Resource
	reader   ResourceReader
}

type registeredTemplate struct {
	template ResourceTemplate
	compiled *CompiledURITemplate
	reader   TemplateReader
}

type registeredPrompt struct {
	prompt  Prompt
	handler PromptHandler
}

// Server is a concurrency-safe, transport-agnostic Model Context Protocol server.
// Constructing a Server starts zero background goroutines and opens zero sockets.
type Server struct {
	cfg ServerConfig

	mu            sync.RWMutex
	toolOrder     []string
	tools         map[string]registeredTool
	resourceOrder []string
	resources     map[string]registeredResource
	templates     []registeredTemplate
	promptOrder   []string
	prompts       map[string]registeredPrompt

	sessMu   sync.RWMutex
	sessions map[string]*serverSession
	sessSeq  atomic.Uint64

	toolSem       chan struct{}
	inFlightTools atomic.Int64

	subReg   *SubscriptionRegistry
	capMu    sync.RWMutex
	capGuard *CapabilityGuard
}

// NewServer creates a new MCP Server from cfg without starting any goroutines or listeners.
func NewServer(cfg ServerConfig) *Server {
	if cfg.Name == "" {
		cfg.Name = "rawgo-mcp-server"
	}
	if cfg.Version == "" {
		cfg.Version = "1.0.0"
	}
	if cfg.MaxMessageBytes <= 0 {
		cfg.MaxMessageBytes = DefaultMaxMessageBytes
	}
	var toolSem chan struct{}
	if cfg.MaxConcurrentToolCalls > 0 {
		toolSem = make(chan struct{}, cfg.MaxConcurrentToolCalls)
	}
	return &Server{
		cfg:       cfg,
		tools:     make(map[string]registeredTool),
		resources: make(map[string]registeredResource),
		prompts:   make(map[string]registeredPrompt),
		sessions:  make(map[string]*serverSession),
		toolSem:   toolSem,
		subReg:    newSubscriptionRegistry(cfg.SubscriberBufferSize),
	}
}

// InFlightToolCalls returns the live count of currently executing tools/call handlers.
func (s *Server) InFlightToolCalls() int64 {
	if s == nil {
		return 0
	}
	return s.inFlightTools.Load()
}

// MaxMessageBytes returns the server's configured maximum JSON-RPC payload size.
func (s *Server) MaxMessageBytes() int {
	if s.cfg.MaxMessageBytes <= 0 {
		return DefaultMaxMessageBytes
	}
	return s.cfg.MaxMessageBytes
}

// MaxBatchSize returns the server's configured maximum JSON-RPC batch length.
func (s *Server) MaxBatchSize() int {
	if s.cfg.MaxBatchSize <= 0 {
		return DefaultMaxBatchSize
	}
	return s.cfg.MaxBatchSize
}

// MaxConcurrentBatchCalls returns the server's bounded concurrency limit per JSON-RPC batch.
func (s *Server) MaxConcurrentBatchCalls() int {
	if s.cfg.MaxConcurrentBatchCalls <= 0 {
		return DefaultMaxConcurrentBatchCalls
	}
	return s.cfg.MaxConcurrentBatchCalls
}

// RegisteredTools returns a snapshot of all registered tools in registration order.
func (s *Server) RegisteredTools() []Tool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Tool, 0, len(s.toolOrder))
	for _, name := range s.toolOrder {
		if rt, ok := s.tools[name]; ok {
			out = append(out, rt.tool)
		}
	}
	return out
}

// RegisteredResources returns a snapshot of all registered static resources in registration order.
func (s *Server) RegisteredResources() []Resource {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Resource, 0, len(s.resourceOrder))
	for _, uri := range s.resourceOrder {
		if rr, ok := s.resources[uri]; ok {
			out = append(out, rr.resource)
		}
	}
	return out
}

// RegisteredPrompts returns a snapshot of all registered prompts in registration order.
func (s *Server) RegisteredPrompts() []Prompt {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Prompt, 0, len(s.promptOrder))
	for _, name := range s.promptOrder {
		if rp, ok := s.prompts[name]; ok {
			out = append(out, rp.prompt)
		}
	}
	return out
}

// RegisterTool registers or replaces a dynamic/map-based tool on s.
func (s *Server) RegisterTool(tool Tool, handler ToolHandler) error {
	if tool.Name == "" {
		return errors.New("mcp: tool name must not be empty")
	}
	if handler == nil {
		return errors.New("mcp: tool handler must not be nil")
	}
	if tool.InputSchema == nil {
		tool.InputSchema = &Schema{
			Type:       "object",
			Properties: map[string]*Schema{},
		}
	}
	s.mu.Lock()
	if _, exists := s.tools[tool.Name]; !exists {
		s.toolOrder = append(s.toolOrder, tool.Name)
	}
	s.tools[tool.Name] = registeredTool{tool: tool, handler: handler}
	s.mu.Unlock()
	return nil
}

// UnregisterTool removes a tool by name and reports whether it existed.
func (s *Server) UnregisterTool(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tools[name]; !exists {
		return false
	}
	delete(s.tools, name)
	for i, n := range s.toolOrder {
		if n == name {
			s.toolOrder = append(s.toolOrder[:i], s.toolOrder[i+1:]...)
			break
		}
	}
	return true
}

// RegisterTypedTool registers a strongly-typed tool handler on srv, automatically
// deriving the input JSON Schema from In (and output JSON Schema from Out when structured)
// and validating incoming JSON arguments before invoking handler.
func RegisterTypedTool[In, Out any](srv *Server, spec ToolSpec, handler TypedToolHandler[In, Out]) error {
	if srv == nil {
		return errors.New("mcp: server must not be nil")
	}
	if spec.Name == "" {
		return errors.New("mcp: tool name must not be empty")
	}
	if handler == nil {
		return errors.New("mcp: typed tool handler must not be nil")
	}

	inType := reflect.TypeFor[In]()
	baseIn := inType
	for baseIn.Kind() == reflect.Pointer {
		baseIn = baseIn.Elem()
	}
	if baseIn.Kind() != reflect.Struct && baseIn.Kind() != reflect.Map {
		return fmt.Errorf("mcp: typed tool input type %s must be a struct or map[string]T", inType)
	}
	inputSchema, err := SchemaFromType(inType)
	if err != nil {
		return fmt.Errorf("mcp: derive input schema for tool %q: %w", spec.Name, err)
	}

	var outputSchema *Schema
	if spec.OutputSchema != nil {
		outputSchema = spec.OutputSchema
	} else {
		outType := reflect.TypeFor[Out]()
		baseOut := outType
		for baseOut.Kind() == reflect.Pointer {
			baseOut = baseOut.Elem()
		}
		callResType := reflect.TypeFor[CallToolResult]()
		if baseOut != callResType && baseOut.Kind() == reflect.Struct {
			if os, err := SchemaFromType(outType); err == nil {
				outputSchema = os
			}
		}
	}

	tool := Tool{
		Name:         spec.Name,
		Description:  spec.Description,
		InputSchema:  inputSchema,
		OutputSchema: outputSchema,
		Annotations:  spec.Annotations,
	}

	wrapped := func(ctx context.Context, cc *CallContext, _ map[string]any) (*CallToolResult, error) {
		raw := cc.RawArguments()
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			trimmed = []byte("{}")
		}
		var inVal In
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		if inputSchema.AdditionalProperties == false {
			dec.DisallowUnknownFields()
		}
		if err := dec.Decode(&inVal); err != nil {
			return nil, NewError(CodeInvalidParams, fmt.Sprintf("invalid arguments for tool %q: %v", spec.Name, err))
		}

		outVal, err := handler(ctx, cc, inVal)
		if err != nil {
			if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				return nil, err
			}
			var rpcErr *Error
			if errors.As(err, &rpcErr) {
				return nil, rpcErr
			}
			return NewErrorResult(err.Error()), nil
		}

		switch v := any(outVal).(type) {
		case *CallToolResult:
			if v == nil {
				return NewTextResult(""), nil
			}
			return v, nil
		case CallToolResult:
			return &v, nil
		case string:
			return NewTextResult(v), nil
		default:
			encoded, err := json.Marshal(outVal)
			if err != nil {
				return nil, NewError(CodeInternalError, fmt.Sprintf("marshal output for tool %q: %v", spec.Name, err))
			}
			return &CallToolResult{
				Content:           []Content{TextContent{Type: "text", Text: string(encoded)}},
				StructuredContent: outVal,
			}, nil
		}
	}

	return srv.RegisterTool(tool, wrapped)
}

// RegisterResource registers or replaces a static resource on s.
func (s *Server) RegisterResource(res Resource, reader ResourceReader) error {
	if res.URI == "" {
		return errors.New("mcp: resource uri must not be empty")
	}
	if res.Name == "" {
		return errors.New("mcp: resource name must not be empty")
	}
	if reader == nil {
		return errors.New("mcp: resource reader must not be nil")
	}
	s.mu.Lock()
	if _, exists := s.resources[res.URI]; !exists {
		s.resourceOrder = append(s.resourceOrder, res.URI)
	}
	s.resources[res.URI] = registeredResource{resource: res, reader: reader}
	s.mu.Unlock()
	return nil
}

// RegisterResourceTemplate compiles and registers a dynamic URI-templated resource on s.
func (s *Server) RegisterResourceTemplate(tmpl ResourceTemplate, reader TemplateReader) error {
	if tmpl.Name == "" {
		return errors.New("mcp: resource template name must not be empty")
	}
	if reader == nil {
		return errors.New("mcp: template reader must not be nil")
	}
	compiled, err := CompileURITemplate(tmpl.URITemplate)
	if err != nil {
		return err
	}
	s.mu.Lock()
	replaced := false
	for i := range s.templates {
		if s.templates[i].template.URITemplate == tmpl.URITemplate {
			s.templates[i] = registeredTemplate{template: tmpl, compiled: compiled, reader: reader}
			replaced = true
			break
		}
	}
	if !replaced {
		s.templates = append(s.templates, registeredTemplate{template: tmpl, compiled: compiled, reader: reader})
	}
	s.mu.Unlock()
	return nil
}

// RegisterPrompt registers or replaces a prompt template on s.
func (s *Server) RegisterPrompt(prompt Prompt, handler PromptHandler) error {
	if prompt.Name == "" {
		return errors.New("mcp: prompt name must not be empty")
	}
	if handler == nil {
		return errors.New("mcp: prompt handler must not be nil")
	}
	s.mu.Lock()
	if _, exists := s.prompts[prompt.Name]; !exists {
		s.promptOrder = append(s.promptOrder, prompt.Name)
	}
	s.prompts[prompt.Name] = registeredPrompt{prompt: prompt, handler: handler}
	s.mu.Unlock()
	return nil
}

// NotifyToolsChanged broadcasts `notifications/tools/list_changed` to all initialized sessions.
func (s *Server) NotifyToolsChanged() {
	s.broadcastNotification(NotificationToolsListChanged, nil)
}

// NotifyResourcesChanged broadcasts `notifications/resources/list_changed` to all initialized sessions.
func (s *Server) NotifyResourcesChanged() {
	s.broadcastNotification(NotificationResourcesChanged, nil)
}

// NotifyPromptsChanged broadcasts `notifications/prompts/list_changed` to all initialized sessions.
func (s *Server) NotifyPromptsChanged() {
	s.broadcastNotification(NotificationPromptsListChanged, nil)
}

// NotifyResourceUpdated sends `notifications/resources/updated` to every initialized
// session currently subscribed to uri via `resources/subscribe`, using bounded
// non-blocking subscriber delivery.
func (s *Server) NotifyResourceUpdated(uri string) {
	s.publishResourceUpdated(uri)
}

func (s *Server) broadcastNotification(method string, params any) {
	notif, err := NewNotification(method, params)
	if err != nil {
		return
	}
	raw, err := json.Marshal(notif)
	if err != nil {
		return
	}
	if method == NotificationResourcesChanged && s.subReg != nil {
		s.subReg.notifyListChanged()
	}
	s.sessMu.RLock()
	sessions := make([]*serverSession, 0, len(s.sessions))
	for _, sess := range s.sessions {
		if sess.isInitialized() {
			sessions = append(sessions, sess)
		}
	}
	s.sessMu.RUnlock()

	for _, sess := range sessions {
		sess.enqueueNotification(raw)
	}
}

func (s *Server) capabilities() ServerCapabilities {
	return ServerCapabilities{
		Tools: &ToolsCapability{
			ListChanged: true,
		},
		Resources: &ResourcesCapability{
			Subscribe:   true,
			ListChanged: true,
		},
		Prompts: &PromptsCapability{
			ListChanged: true,
		},
		Logging: &LoggingCapability{},
	}
}

func (s *Server) registerSession(sess *serverSession) {
	s.sessMu.Lock()
	s.sessions[sess.id] = sess
	s.sessMu.Unlock()
}

func (s *Server) unregisterSession(id string) {
	if s.subReg != nil {
		s.subReg.removeSession(id)
	}
	s.sessMu.Lock()
	sess, ok := s.sessions[id]
	if ok {
		delete(s.sessions, id)
	}
	s.sessMu.Unlock()
	if ok {
		sess.close()
	}
}

type outboundSender func(originReqID ID, rawJSON []byte) error

type serverSession struct {
	id     string
	server *Server
	sendFn outboundSender

	mu              sync.RWMutex
	initialized     bool
	clientReady     bool
	protocolVersion string
	clientInfo      Implementation
	clientCaps      ClientCapabilities
	auth            *AuthInfo
	subscriptions   map[string]struct{}

	inflightMu    sync.Mutex
	inflight      map[string]context.CancelCauseFunc
	preCancelled  map[string]string
	preCancelRing []string

	pendingMu sync.Mutex
	pending   map[string]chan *Response
	nextSeq   atomic.Uint64

	notifMu      sync.Mutex
	notifStarted bool
	notifClosed  bool
	notifQueue   chan []byte
	notifWG      sync.WaitGroup

	closeOnce sync.Once
	done      chan struct{}
}

func newServerSession(srv *Server, id string, sendFn outboundSender) *serverSession {
	if id == "" {
		id = fmt.Sprintf("sess-%d", srv.sessSeq.Add(1))
	}
	bufCap := defaultSubscriberBufferSize
	if srv != nil && srv.cfg.SubscriberBufferSize > 0 {
		bufCap = srv.cfg.SubscriberBufferSize
	}
	return &serverSession{
		id:            id,
		server:        srv,
		sendFn:        sendFn,
		subscriptions: make(map[string]struct{}),
		inflight:      make(map[string]context.CancelCauseFunc),
		preCancelled:  make(map[string]string),
		pending:       make(map[string]chan *Response),
		notifQueue:    make(chan []byte, bufCap),
		done:          make(chan struct{}),
	}
}

func (ss *serverSession) close() {
	ss.closeOnce.Do(func() {
		ss.notifMu.Lock()
		ss.notifClosed = true
		close(ss.done)
		ss.notifMu.Unlock()

		ss.mu.Lock()
		for k := range ss.subscriptions {
			delete(ss.subscriptions, k)
		}
		ss.mu.Unlock()

		ss.inflightMu.Lock()
		cancels := make([]context.CancelCauseFunc, 0, len(ss.inflight))
		for k, fn := range ss.inflight {
			cancels = append(cancels, fn)
			delete(ss.inflight, k)
		}
		ss.inflightMu.Unlock()
		for _, fn := range cancels {
			fn(ErrSessionClosed)
		}

		ss.pendingMu.Lock()
		for k := range ss.pending {
			delete(ss.pending, k)
		}
		ss.pendingMu.Unlock()

		ss.notifWG.Wait()
	})
}

func (ss *serverSession) isInitialized() bool {
	ss.mu.RLock()
	init := ss.initialized || ss.server.cfg.AllowUninitialized
	ss.mu.RUnlock()
	return init
}

func (ss *serverSession) NegotiatedVersion() string {
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	if ss.protocolVersion == "" {
		return LatestProtocolVersion
	}
	return ss.protocolVersion
}

func (ss *serverSession) ClientInfo() Implementation {
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	return ss.clientInfo
}

func (ss *serverSession) ClientCapabilities() ClientCapabilities {
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	return ss.clientCaps
}

func (ss *serverSession) setAuth(info *AuthInfo) {
	if info == nil {
		return
	}
	ss.mu.Lock()
	ss.auth = info
	ss.mu.Unlock()
}

func (ss *serverSession) getAuth() *AuthInfo {
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	return ss.auth
}

func (ss *serverSession) isSubscribed(uri string) bool {
	ss.mu.RLock()
	_, ok := ss.subscriptions[uri]
	ss.mu.RUnlock()
	return ok
}

func (ss *serverSession) sendOutbound(originReqID ID, rawJSON []byte) error {
	select {
	case <-ss.done:
		return ErrSessionClosed
	default:
	}
	if ss.sendFn == nil {
		return ErrSessionClosed
	}
	return ss.sendFn(originReqID, rawJSON)
}

func (ss *serverSession) callClient(ctx context.Context, originReqID ID, method string, params any, out any) error {
	reqID := StringID(fmt.Sprintf("srv-%d", ss.nextSeq.Add(1)))
	req, err := NewRequest(reqID, method, params)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}

	respCh := make(chan *Response, 1)
	key := reqID.Key()
	ss.pendingMu.Lock()
	ss.pending[key] = respCh
	ss.pendingMu.Unlock()

	defer func() {
		ss.pendingMu.Lock()
		delete(ss.pending, key)
		ss.pendingMu.Unlock()
	}()

	if err := ss.sendOutbound(originReqID, raw); err != nil {
		return err
	}

	select {
	case resp := <-respCh:
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("mcp: decode client %s response: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		// Best-effort cancellation notification to client.
		if notif, nErr := NewNotification(NotificationCancelled, CancelledNotification{
			RequestID: reqID,
			Reason:    ctx.Err().Error(),
		}); nErr == nil {
			if nb, mErr := json.Marshal(notif); mErr == nil {
				_ = ss.sendOutbound(originReqID, nb)
			}
		}
		return ctx.Err()
	case <-ss.done:
		return ErrSessionClosed
	}
}

func (ss *serverSession) deliverResponse(resp *Response) {
	if resp == nil || !resp.ID.IsValidRequestID() {
		return
	}
	key := resp.ID.Key()
	ss.pendingMu.Lock()
	ch, ok := ss.pending[key]
	if ok {
		delete(ss.pending, key)
	}
	ss.pendingMu.Unlock()
	if ok {
		select {
		case ch <- resp:
		default:
		}
	}
}

func (ss *serverSession) trackInflight(parent context.Context, id ID) (context.Context, func()) {
	reqCtx, cancel := context.WithCancelCause(parent)
	key := id.Key()

	ss.inflightMu.Lock()
	if reason, pre := ss.preCancelled[key]; pre {
		delete(ss.preCancelled, key)
		ss.inflightMu.Unlock()
		cancel(fmt.Errorf("%w: %s", ErrRequestCancelled, reason))
		return reqCtx, func() {}
	}
	ss.inflight[key] = cancel
	ss.inflightMu.Unlock()

	cleanup := func() {
		ss.inflightMu.Lock()
		delete(ss.inflight, key)
		ss.inflightMu.Unlock()
		cancel(nil)
	}
	return reqCtx, cleanup
}

func (ss *serverSession) cancelInflight(id ID, reason string) {
	if !id.IsValidRequestID() {
		return
	}
	key := id.Key()
	cause := ErrRequestCancelled
	if reason != "" {
		cause = fmt.Errorf("%w: %s", ErrRequestCancelled, reason)
	}

	ss.inflightMu.Lock()
	cancel, ok := ss.inflight[key]
	if ok {
		delete(ss.inflight, key)
	} else {
		// Record briefly in case notifications/cancelled arrived slightly ahead of dispatch.
		if len(ss.preCancelRing) >= 64 {
			oldest := ss.preCancelRing[0]
			ss.preCancelRing = ss.preCancelRing[1:]
			delete(ss.preCancelled, oldest)
		}
		ss.preCancelled[key] = reason
		ss.preCancelRing = append(ss.preCancelRing, key)
	}
	ss.inflightMu.Unlock()

	if ok {
		cancel(cause)
	}
}

func (ss *serverSession) handleNotification(notif *Notification) {
	if notif == nil {
		return
	}
	switch notif.Method {
	case NotificationInitialized:
		ss.mu.Lock()
		ss.clientReady = true
		ss.mu.Unlock()
	case NotificationCancelled:
		var params CancelledNotification
		if len(notif.Params) > 0 && json.Unmarshal(notif.Params, &params) == nil {
			ss.cancelInflight(params.RequestID, params.Reason)
		}
	case NotificationRootsListChanged:
		// Client roots changed; handlers calling ListRoots will fetch the updated list.
	}
}

// handleRequest executes a single JSON-RPC Request on ss.
// When peerCancelled is true, the request was aborted via `notifications/cancelled`
// and transports should suppress emitting a stale JSON-RPC response per MCP spec.
func (ss *serverSession) handleRequest(ctx context.Context, req *Request, reqAuth *AuthInfo) (resp *Response, peerCancelled bool) {
	reqCtx, cleanup := ss.trackInflight(ctx, req.ID)
	defer cleanup()

	if errors.Is(context.Cause(reqCtx), ErrRequestCancelled) {
		return nil, true
	}

	auth := reqAuth
	if auth == nil {
		auth = ss.getAuth()
	}

	// Lifecycle guard: only `initialize` and `ping` are permitted prior to initialization
	// unless ServerConfig.AllowUninitialized is explicitly enabled.
	if req.Method != MethodInitialize && req.Method != MethodPing && !ss.isInitialized() {
		return NewErrorResponse(req.ID, NewError(CodeNotInitialized, "mcp: server session is not initialized; call initialize first")), false
	}

	progressToken, capToken := extractRequestMeta(req.Params)
	cc := &CallContext{
		session:         ss,
		requestID:       req.ID,
		progressToken:   progressToken,
		capabilityToken: capToken,
		auth:            auth,
	}
	reqCtx = withCallContext(reqCtx, cc)

	result, rpcErr := ss.dispatchMethod(reqCtx, cc, req)
	if errors.Is(context.Cause(reqCtx), ErrRequestCancelled) {
		return nil, true
	}
	if rpcErr != nil {
		return NewErrorResponse(req.ID, rpcErr), false
	}
	r, err := NewResultResponse(req.ID, result)
	if err != nil {
		return NewErrorResponse(req.ID, NewError(CodeInternalError, err.Error())), false
	}
	return r, false
}

func extractRequestMeta(rawParams json.RawMessage) (any, string) {
	if len(rawParams) == 0 {
		return nil, ""
	}
	var probe struct {
		Meta *RequestMeta `json:"_meta"`
	}
	if err := json.Unmarshal(rawParams, &probe); err != nil || probe.Meta == nil {
		return nil, ""
	}
	return probe.Meta.ProgressToken, probe.Meta.CapabilityToken
}

func negotiateProtocolVersion(requested string) string {
	for _, supported := range SupportedProtocolVersions {
		if requested == supported {
			return supported
		}
	}
	return LatestProtocolVersion
}

func (ss *serverSession) dispatchMethod(ctx context.Context, cc *CallContext, req *Request) (any, *Error) {
	srv := ss.server

	switch req.Method {
	case MethodPing:
		return struct{}{}, nil

	case MethodInitialize:
		ss.mu.Lock()
		if ss.initialized {
			ss.mu.Unlock()
			return nil, NewError(CodeInvalidRequest, "mcp: session is already initialized")
		}
		var params InitializeParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				ss.mu.Unlock()
				return nil, NewError(CodeInvalidParams, "invalid initialize params: "+err.Error())
			}
		}
		if params.ProtocolVersion == "" {
			ss.mu.Unlock()
			return nil, NewError(CodeInvalidParams, "initialize requires protocolVersion")
		}
		negotiated := negotiateProtocolVersion(params.ProtocolVersion)
		ss.protocolVersion = negotiated
		ss.clientInfo = params.ClientInfo
		ss.clientCaps = params.Capabilities
		ss.initialized = true
		ss.mu.Unlock()

		return InitializeResult{
			ProtocolVersion: negotiated,
			Capabilities:    srv.capabilities(),
			ServerInfo: Implementation{
				Name:    srv.cfg.Name,
				Version: srv.cfg.Version,
			},
			Instructions: srv.cfg.Instructions,
		}, nil

	case MethodLoggingSetLevel:
		return struct{}{}, nil

	case MethodToolsList:
		var params ListParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return nil, NewError(CodeInvalidParams, "invalid tools/list params: "+err.Error())
			}
		}
		var capTok *CapabilityToken
		if guard := srv.capabilityGuard(); guard != nil {
			tok, gErr := guard.verifyContextToken(cc)
			if gErr != nil {
				return nil, gErr
			}
			capTok = tok
		}
		srv.mu.RLock()
		all := make([]Tool, 0, len(srv.toolOrder))
		for _, name := range srv.toolOrder {
			if rt, ok := srv.tools[name]; ok {
				if capTok != nil && !capTok.AllowsTool(name) {
					continue
				}
				all = append(all, rt.tool)
			}
		}
		srv.mu.RUnlock()

		page, next, err := paginateSlice(all, params.Cursor, srv.cfg.PageSize)
		if err != nil {
			return nil, NewError(CodeInvalidParams, err.Error())
		}
		return ListToolsResult{Tools: page, NextCursor: next}, nil

	case MethodToolsCall:
		var params CallToolParams
		if len(req.Params) == 0 {
			return nil, NewError(CodeInvalidParams, "tools/call requires params")
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, NewError(CodeInvalidParams, "invalid tools/call params: "+err.Error())
		}
		if params.Name == "" {
			return nil, NewError(CodeInvalidParams, "tools/call requires non-empty tool name")
		}
		if guard := srv.capabilityGuard(); guard != nil {
			if gErr := guard.authorizeToolCall(cc, params.Name); gErr != nil {
				return nil, gErr
			}
		}

		srv.mu.RLock()
		rt, exists := srv.tools[params.Name]
		srv.mu.RUnlock()
		if !exists {
			return nil, NewError(CodeInvalidParams, fmt.Sprintf("unknown tool %q", params.Name))
		}

		if rt.tool.InputSchema != nil {
			if err := ValidateArguments(rt.tool.InputSchema, params.Arguments); err != nil {
				return nil, NewError(CodeInvalidParams, fmt.Sprintf("invalid arguments for tool %q: %v", params.Name, err))
			}
		}

		argsMap := make(map[string]any)
		trimmedArgs := bytes.TrimSpace(params.Arguments)
		if len(trimmedArgs) > 0 && !bytes.Equal(trimmedArgs, []byte("null")) {
			if err := json.Unmarshal(trimmedArgs, &argsMap); err != nil {
				return nil, NewError(CodeInvalidParams, fmt.Sprintf("arguments for tool %q must be a JSON object: %v", params.Name, err))
			}
		}
		cc.rawArgs = trimmedArgs

		if srv.toolSem != nil {
			if srv.cfg.FailFastOnToolBulkhead {
				select {
				case srv.toolSem <- struct{}{}:
				default:
					return nil, NewError(CodeServerBusy, ErrToolConcurrencyLimit.Error())
				}
			} else {
				select {
				case srv.toolSem <- struct{}{}:
				case <-ctx.Done():
					return nil, NewError(CodeInternalError, ctx.Err().Error())
				}
			}
			defer func() { <-srv.toolSem }()
		}
		srv.inFlightTools.Add(1)
		defer srv.inFlightTools.Add(-1)

		toolCtx := ctx
		var cancelTool context.CancelFunc
		if srv.cfg.DefaultToolTimeout > 0 {
			toolCtx, cancelTool = context.WithTimeout(ctx, srv.cfg.DefaultToolTimeout)
			defer cancelTool()
		}

		res, err := rt.handler(toolCtx, cc, argsMap)
		if err != nil {
			if toolCtx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				return nil, NewError(CodeInternalError, err.Error())
			}
			var rpcErr *Error
			if errors.As(err, &rpcErr) {
				return nil, rpcErr
			}
			return NewErrorResult(err.Error()), nil
		}
		if res == nil {
			res = NewTextResult("")
		}
		if vErr := finalizeStructuredToolResult(params.Name, rt.tool.OutputSchema, res); vErr != nil {
			return nil, vErr
		}
		return res, nil

	case MethodResourcesList:
		var params ListParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return nil, NewError(CodeInvalidParams, "invalid resources/list params: "+err.Error())
			}
		}
		var capTok *CapabilityToken
		if guard := srv.capabilityGuard(); guard != nil {
			tok, gErr := guard.verifyContextToken(cc)
			if gErr != nil {
				return nil, gErr
			}
			capTok = tok
		}
		srv.mu.RLock()
		all := make([]Resource, 0, len(srv.resourceOrder))
		for _, uri := range srv.resourceOrder {
			if rr, ok := srv.resources[uri]; ok {
				if capTok != nil && !capTok.AllowsResourceURI(uri) {
					continue
				}
				all = append(all, rr.resource)
			}
		}
		srv.mu.RUnlock()

		page, next, err := paginateSlice(all, params.Cursor, srv.cfg.PageSize)
		if err != nil {
			return nil, NewError(CodeInvalidParams, err.Error())
		}
		return ListResourcesResult{Resources: page, NextCursor: next}, nil

	case MethodResourcesTemplatesList:
		var params ListParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return nil, NewError(CodeInvalidParams, "invalid resources/templates/list params: "+err.Error())
			}
		}
		if guard := srv.capabilityGuard(); guard != nil {
			if _, gErr := guard.verifyContextToken(cc); gErr != nil {
				return nil, gErr
			}
		}
		srv.mu.RLock()
		all := make([]ResourceTemplate, 0, len(srv.templates))
		for _, rt := range srv.templates {
			all = append(all, rt.template)
		}
		srv.mu.RUnlock()

		page, next, err := paginateSlice(all, params.Cursor, srv.cfg.PageSize)
		if err != nil {
			return nil, NewError(CodeInvalidParams, err.Error())
		}
		return ListResourceTemplatesResult{ResourceTemplates: page, NextCursor: next}, nil

	case MethodResourcesRead:
		var params ReadResourceParams
		if len(req.Params) == 0 {
			return nil, NewError(CodeInvalidParams, "resources/read requires params")
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, NewError(CodeInvalidParams, "invalid resources/read params: "+err.Error())
		}
		if params.URI == "" {
			return nil, NewError(CodeInvalidParams, "resources/read requires non-empty uri")
		}
		if guard := srv.capabilityGuard(); guard != nil {
			if gErr := guard.authorizeResourceURI(cc, params.URI); gErr != nil {
				return nil, gErr
			}
		}

		srv.mu.RLock()
		staticRes, hasStatic := srv.resources[params.URI]
		var matchedTmpl *registeredTemplate
		var matchedParams map[string]string
		if !hasStatic {
			for i := range srv.templates {
				if extracted, ok := srv.templates[i].compiled.Match(params.URI); ok {
					cp := srv.templates[i]
					matchedTmpl = &cp
					matchedParams = extracted
					break
				}
			}
		}
		srv.mu.RUnlock()

		var contents []ResourceContents
		var err error
		if hasStatic {
			contents, err = staticRes.reader(ctx, cc, params.URI)
		} else if matchedTmpl != nil {
			contents, err = matchedTmpl.reader(ctx, cc, params.URI, matchedParams)
		} else {
			return nil, NewError(CodeResourceNotFound, fmt.Sprintf("resource not found: %s", params.URI), map[string]any{"uri": params.URI})
		}

		if err != nil {
			var rpcErr *Error
			if errors.As(err, &rpcErr) {
				return nil, rpcErr
			}
			if errors.Is(err, ErrResourceNotFound) {
				return nil, NewError(CodeResourceNotFound, err.Error(), map[string]any{"uri": params.URI})
			}
			return nil, NewError(CodeInternalError, err.Error())
		}
		if contents == nil {
			contents = []ResourceContents{}
		}
		return ReadResourceResult{Contents: contents}, nil

	case MethodResourcesSubscribe:
		var params SubscribeParams
		if len(req.Params) == 0 {
			return nil, NewError(CodeInvalidParams, "resources/subscribe requires params")
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.URI == "" {
			return nil, NewError(CodeInvalidParams, "resources/subscribe requires valid uri")
		}
		if guard := srv.capabilityGuard(); guard != nil {
			if gErr := guard.authorizeResourceURI(cc, params.URI); gErr != nil {
				return nil, gErr
			}
		}
		ss.mu.Lock()
		ss.subscriptions[params.URI] = struct{}{}
		ss.mu.Unlock()
		if srv.subReg != nil {
			srv.subReg.subscribeSession(ss, params.URI)
		}
		return struct{}{}, nil

	case MethodResourcesUnsubscribe:
		var params UnsubscribeParams
		if len(req.Params) == 0 {
			return nil, NewError(CodeInvalidParams, "resources/unsubscribe requires params")
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.URI == "" {
			return nil, NewError(CodeInvalidParams, "resources/unsubscribe requires valid uri")
		}
		ss.mu.Lock()
		delete(ss.subscriptions, params.URI)
		ss.mu.Unlock()
		if srv.subReg != nil {
			srv.subReg.unsubscribeSession(ss.id, params.URI)
		}
		return struct{}{}, nil

	case MethodPromptsList:
		var params ListParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return nil, NewError(CodeInvalidParams, "invalid prompts/list params: "+err.Error())
			}
		}
		srv.mu.RLock()
		all := make([]Prompt, 0, len(srv.promptOrder))
		for _, name := range srv.promptOrder {
			if rp, ok := srv.prompts[name]; ok {
				all = append(all, rp.prompt)
			}
		}
		srv.mu.RUnlock()

		page, next, err := paginateSlice(all, params.Cursor, srv.cfg.PageSize)
		if err != nil {
			return nil, NewError(CodeInvalidParams, err.Error())
		}
		return ListPromptsResult{Prompts: page, NextCursor: next}, nil

	case MethodPromptsGet:
		var params GetPromptParams
		if len(req.Params) == 0 {
			return nil, NewError(CodeInvalidParams, "prompts/get requires params")
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, NewError(CodeInvalidParams, "invalid prompts/get params: "+err.Error())
		}
		if params.Name == "" {
			return nil, NewError(CodeInvalidParams, "prompts/get requires non-empty name")
		}

		srv.mu.RLock()
		rp, exists := srv.prompts[params.Name]
		srv.mu.RUnlock()
		if !exists {
			return nil, NewError(CodeInvalidParams, fmt.Sprintf("unknown prompt %q", params.Name))
		}

		args := params.Arguments
		if args == nil {
			args = make(map[string]string)
		}
		for _, argSpec := range rp.prompt.Arguments {
			if argSpec.Required {
				val, ok := args[argSpec.Name]
				if !ok || val == "" {
					return nil, NewError(CodeInvalidParams, fmt.Sprintf("prompt %q missing required argument %q", params.Name, argSpec.Name))
				}
			}
		}

		res, err := rp.handler(ctx, cc, args)
		if err != nil {
			var rpcErr *Error
			if errors.As(err, &rpcErr) {
				return nil, rpcErr
			}
			return nil, NewError(CodeInternalError, err.Error())
		}
		if res == nil {
			res = &GetPromptResult{Messages: []PromptMessage{}}
		}
		return res, nil

	default:
		return nil, NewError(CodeMethodNotFound, fmt.Sprintf("method not found: %s", req.Method))
	}
}
