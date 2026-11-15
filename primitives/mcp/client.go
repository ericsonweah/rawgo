package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
)

// SamplingHandler processes server-initiated `sampling/createMessage` requests on a Client.
type SamplingHandler func(ctx context.Context, req SamplingRequest) (*SamplingResult, error)

// ClientConfig configures an MCP Client across any transport.
type ClientConfig struct {
	ClientInfo         Implementation
	ProtocolVersion    string
	SamplingHandler    SamplingHandler
	ElicitationHandler ElicitationHandler
	Roots              []Root
	CapabilityToken    string
	OnProgress         func(ProgressNotification)
	OnToolsChanged     func()
	OnResourcesChanged func()
	OnResourceUpdated  func(uri string)
	OnPromptsChanged   func()
	MaxMessageBytes    int
	SkipHandshake      bool
}

// CallToolOptions supplies advanced per-call options such as progress callbacks or raw arguments.
type CallToolOptions struct {
	Name            string
	Arguments       any
	ProgressToken   any
	CapabilityToken string
	OnProgress      func(ProgressNotification)
}

type clientTransport interface {
	RoundTrip(ctx context.Context, req *Request) (*Response, error)
	SendNotification(ctx context.Context, notif *Notification) error
	SendResponse(ctx context.Context, resp *Response) error
	SessionID() string
	Close() error
}

// Client is a concurrency-safe Model Context Protocol client supporting multiplexed
// requests, server push notifications, progress tracking, cancellation, roots, and
// bidirectional LLM sampling.
type Client struct {
	cfg       ClientConfig
	transport clientTransport

	mu          sync.RWMutex
	initialized bool
	negotiated  string
	serverInfo  Implementation
	serverCaps  ServerCapabilities
	roots       []Root

	nextID atomic.Int64

	pendingMu sync.Mutex
	pending   map[string]chan *Response

	progressMu sync.RWMutex
	progressCb map[string]func(ProgressNotification)

	peerInflightMu sync.Mutex
	peerInflight   map[string]context.CancelFunc

	handlerWG sync.WaitGroup
	closeOnce sync.Once
	closed    chan struct{}
}

func newClient(cfg ClientConfig, tr clientTransport) *Client {
	if cfg.ClientInfo.Name == "" {
		cfg.ClientInfo.Name = "rawgo-mcp-client"
	}
	if cfg.ClientInfo.Version == "" {
		cfg.ClientInfo.Version = "1.0.0"
	}
	if cfg.ProtocolVersion == "" {
		cfg.ProtocolVersion = LatestProtocolVersion
	}
	if cfg.MaxMessageBytes <= 0 {
		cfg.MaxMessageBytes = DefaultMaxMessageBytes
	}
	rootsCopy := make([]Root, len(cfg.Roots))
	copy(rootsCopy, cfg.Roots)

	return &Client{
		cfg:          cfg,
		transport:    tr,
		roots:        rootsCopy,
		pending:      make(map[string]chan *Response),
		progressCb:   make(map[string]func(ProgressNotification)),
		peerInflight: make(map[string]context.CancelFunc),
		closed:       make(chan struct{}),
	}
}

func (c *Client) capabilities() ClientCapabilities {
	var caps ClientCapabilities
	if c.cfg.SamplingHandler != nil {
		caps.Sampling = &SamplingCapability{}
	}
	if c.cfg.ElicitationHandler != nil {
		caps.Elicitation = &ElicitationCapability{}
	}
	c.mu.RLock()
	hasRoots := c.cfg.Roots != nil || len(c.roots) > 0
	c.mu.RUnlock()
	if hasRoots {
		caps.Roots = &RootsCapability{ListChanged: true}
	}
	return caps
}

// Handshake performs the MCP `initialize` -> `notifications/initialized` lifecycle handshake.
// DialIO and DialHTTP invoke Handshake automatically unless SkipHandshake is true.
func (c *Client) Handshake(ctx context.Context) (*InitializeResult, error) {
	params := InitializeParams{
		ProtocolVersion: c.cfg.ProtocolVersion,
		Capabilities:    c.capabilities(),
		ClientInfo:      c.cfg.ClientInfo,
	}
	var initRes InitializeResult
	if err := c.call(ctx, MethodInitialize, params, &initRes); err != nil {
		return nil, err
	}
	if !slices.Contains(SupportedProtocolVersions, initRes.ProtocolVersion) {
		return nil, fmt.Errorf("mcp: server returned unsupported protocol version %q", initRes.ProtocolVersion)
	}

	c.mu.Lock()
	c.initialized = true
	c.negotiated = initRes.ProtocolVersion
	c.serverInfo = initRes.ServerInfo
	c.serverCaps = initRes.Capabilities
	c.mu.Unlock()

	notif, err := NewNotification(NotificationInitialized, nil)
	if err != nil {
		return nil, err
	}
	if err := c.transport.SendNotification(ctx, notif); err != nil {
		return nil, err
	}
	return &initRes, nil
}

// SessionID returns the active session identifier (such as `Mcp-Session-Id` over HTTP).
func (c *Client) SessionID() string {
	if c == nil || c.transport == nil {
		return ""
	}
	return c.transport.SessionID()
}

// NegotiatedProtocolVersion returns the MCP protocol version agreed during `initialize`.
func (c *Client) NegotiatedProtocolVersion() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.negotiated
}

// ServerInfo returns the server's Implementation metadata from `initialize`.
func (c *Client) ServerInfo() Implementation {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.serverInfo
}

// ServerCapabilities returns the server's advertised capabilities from `initialize`.
func (c *Client) ServerCapabilities() ServerCapabilities {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.serverCaps
}

// Ping sends a `ping` request to verify liveness.
func (c *Client) Ping(ctx context.Context) error {
	var res map[string]any
	return c.call(ctx, MethodPing, struct{}{}, &res)
}

// ListTools calls `tools/list` for a single page (pass cursor == "" for the first page).
func (c *Client) ListTools(ctx context.Context, cursor string) (*ListToolsResult, error) {
	var res ListToolsResult
	var params any
	if cursor != "" {
		params = ListParams{Cursor: cursor}
	}
	if err := c.call(ctx, MethodToolsList, params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ListAllTools iterates through all `nextCursor` pages of `tools/list`.
func (c *Client) ListAllTools(ctx context.Context) ([]Tool, error) {
	var all []Tool
	cursor := ""
	for i := 0; i < 10000; i++ {
		res, err := c.ListTools(ctx, cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			return all, nil
		}
		cursor = res.NextCursor
	}
	return nil, errors.New("mcp: pagination exceeded maximum page limit")
}

// CallTool invokes a named tool on the server with the given arguments struct or map.
func (c *Client) CallTool(ctx context.Context, name string, arguments any) (*CallToolResult, error) {
	return c.CallToolWithOptions(ctx, CallToolOptions{
		Name:      name,
		Arguments: arguments,
	})
}

// CallToolWithOptions invokes `tools/call` with optional per-request progress tracking.
func (c *Client) CallToolWithOptions(ctx context.Context, opts CallToolOptions) (*CallToolResult, error) {
	var rawArgs json.RawMessage
	if opts.Arguments != nil {
		if rm, ok := opts.Arguments.(json.RawMessage); ok {
			rawArgs = rm
		} else {
			b, err := json.Marshal(opts.Arguments)
			if err != nil {
				return nil, fmt.Errorf("mcp: marshal tool arguments: %w", err)
			}
			rawArgs = b
		}
	}

	token := opts.ProgressToken
	if opts.OnProgress != nil && token == nil {
		token = fmt.Sprintf("prog-%d", c.nextID.Add(1))
	}

	var tokenKey string
	if token != nil && opts.OnProgress != nil {
		tokenKey = progressTokenKey(token)
		c.progressMu.Lock()
		c.progressCb[tokenKey] = opts.OnProgress
		c.progressMu.Unlock()
		defer func() {
			c.progressMu.Lock()
			delete(c.progressCb, tokenKey)
			c.progressMu.Unlock()
		}()
	}

	params := CallToolParams{
		Name:      opts.Name,
		Arguments: rawArgs,
	}
	if token != nil || opts.CapabilityToken != "" {
		params.Meta = &RequestMeta{
			ProgressToken:   token,
			CapabilityToken: opts.CapabilityToken,
		}
	}

	var res CallToolResult
	if err := c.call(ctx, MethodToolsCall, params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// CallTypedTool invokes a tool and unmarshals its structured/JSON result into Out.
func CallTypedTool[Out any](ctx context.Context, client *Client, name string, arguments any) (Out, error) {
	var zero Out
	res, err := client.CallTool(ctx, name, arguments)
	if err != nil {
		return zero, err
	}
	if res.IsError {
		return zero, fmt.Errorf("mcp tool %q returned error: %s", name, FirstText(res))
	}
	if res.StructuredContent != nil {
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			return zero, err
		}
		var out Out
		if err := json.Unmarshal(b, &out); err != nil {
			return zero, err
		}
		return out, nil
	}
	txt := FirstText(res)
	var out Out
	if err := json.Unmarshal([]byte(txt), &out); err != nil {
		return zero, fmt.Errorf("mcp: decode typed tool output: %w", err)
	}
	return out, nil
}

// ListResources calls `resources/list` for a single page.
func (c *Client) ListResources(ctx context.Context, cursor string) (*ListResourcesResult, error) {
	var res ListResourcesResult
	var params any
	if cursor != "" {
		params = ListParams{Cursor: cursor}
	}
	if err := c.call(ctx, MethodResourcesList, params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ListAllResources iterates through all `nextCursor` pages of `resources/list`.
func (c *Client) ListAllResources(ctx context.Context) ([]Resource, error) {
	var all []Resource
	cursor := ""
	for i := 0; i < 10000; i++ {
		res, err := c.ListResources(ctx, cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, res.Resources...)
		if res.NextCursor == "" {
			return all, nil
		}
		cursor = res.NextCursor
	}
	return nil, errors.New("mcp: pagination exceeded maximum page limit")
}

// ListResourceTemplates calls `resources/templates/list` for a single page.
func (c *Client) ListResourceTemplates(ctx context.Context, cursor string) (*ListResourceTemplatesResult, error) {
	var res ListResourceTemplatesResult
	var params any
	if cursor != "" {
		params = ListParams{Cursor: cursor}
	}
	if err := c.call(ctx, MethodResourcesTemplatesList, params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ListAllResourceTemplates iterates through all pages of `resources/templates/list`.
func (c *Client) ListAllResourceTemplates(ctx context.Context) ([]ResourceTemplate, error) {
	var all []ResourceTemplate
	cursor := ""
	for i := 0; i < 10000; i++ {
		res, err := c.ListResourceTemplates(ctx, cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, res.ResourceTemplates...)
		if res.NextCursor == "" {
			return all, nil
		}
		cursor = res.NextCursor
	}
	return nil, errors.New("mcp: pagination exceeded maximum page limit")
}

// ReadResource reads the resource contents at uri (`resources/read`).
func (c *Client) ReadResource(ctx context.Context, uri string) ([]ResourceContents, error) {
	var res ReadResourceResult
	if err := c.call(ctx, MethodResourcesRead, ReadResourceParams{URI: uri}, &res); err != nil {
		return nil, err
	}
	return res.Contents, nil
}

// SubscribeResource subscribes this session to `notifications/resources/updated` for uri.
func (c *Client) SubscribeResource(ctx context.Context, uri string) error {
	var res map[string]any
	return c.call(ctx, MethodResourcesSubscribe, SubscribeParams{URI: uri}, &res)
}

// UnsubscribeResource removes a resource subscription for uri.
func (c *Client) UnsubscribeResource(ctx context.Context, uri string) error {
	var res map[string]any
	return c.call(ctx, MethodResourcesUnsubscribe, UnsubscribeParams{URI: uri}, &res)
}

// ListPrompts calls `prompts/list` for a single page.
func (c *Client) ListPrompts(ctx context.Context, cursor string) (*ListPromptsResult, error) {
	var res ListPromptsResult
	var params any
	if cursor != "" {
		params = ListParams{Cursor: cursor}
	}
	if err := c.call(ctx, MethodPromptsList, params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ListAllPrompts iterates through all pages of `prompts/list`.
func (c *Client) ListAllPrompts(ctx context.Context) ([]Prompt, error) {
	var all []Prompt
	cursor := ""
	for i := 0; i < 10000; i++ {
		res, err := c.ListPrompts(ctx, cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, res.Prompts...)
		if res.NextCursor == "" {
			return all, nil
		}
		cursor = res.NextCursor
	}
	return nil, errors.New("mcp: pagination exceeded maximum page limit")
}

// GetPrompt renders a named prompt on the server (`prompts/get`).
func (c *Client) GetPrompt(ctx context.Context, name string, arguments map[string]string) (*GetPromptResult, error) {
	var res GetPromptResult
	if err := c.call(ctx, MethodPromptsGet, GetPromptParams{Name: name, Arguments: arguments}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// SetRoots updates the client's workspace roots and notifies the server via `notifications/roots/list_changed`.
func (c *Client) SetRoots(ctx context.Context, roots []Root) error {
	cp := make([]Root, len(roots))
	copy(cp, roots)
	c.mu.Lock()
	c.roots = cp
	init := c.initialized
	c.mu.Unlock()
	if !init {
		return nil
	}
	notif, err := NewNotification(NotificationRootsListChanged, nil)
	if err != nil {
		return err
	}
	return c.transport.SendNotification(ctx, notif)
}

// CancelRequest sends an explicit `notifications/cancelled` notification to the server.
func (c *Client) CancelRequest(ctx context.Context, id ID, reason string) error {
	notif, err := NewNotification(NotificationCancelled, CancelledNotification{
		RequestID: id,
		Reason:    reason,
	})
	if err != nil {
		return err
	}
	return c.transport.SendNotification(ctx, notif)
}

// Close shuts down the client transport and waits for any active callback goroutines to finish.
func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.closed)
		c.peerInflightMu.Lock()
		for k, cancel := range c.peerInflight {
			cancel()
			delete(c.peerInflight, k)
		}
		c.peerInflightMu.Unlock()
		if c.transport != nil {
			err = c.transport.Close()
		}
		c.handlerWG.Wait()
	})
	return err
}

func (c *Client) call(ctx context.Context, method string, params any, out any) error {
	select {
	case <-c.closed:
		return ErrSessionClosed
	default:
	}

	if method != MethodInitialize && method != MethodPing {
		capTok := capabilityTokenFromContext(ctx)
		if capTok == "" {
			capTok = c.cfg.CapabilityToken
		}
		if capTok != "" {
			if merged, err := attachCapabilityTokenToParams(params, capTok); err == nil {
				params = merged
			}
		}
	}

	reqID := IntID(c.nextID.Add(1))
	req, err := NewRequest(reqID, method, params)
	if err != nil {
		return err
	}
	resp, err := c.transport.RoundTrip(ctx, req)
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			return fmt.Errorf("mcp: decode %s result: %w", method, err)
		}
	}
	return nil
}

func (c *Client) registerPending(id ID) (chan *Response, func()) {
	ch := make(chan *Response, 1)
	key := id.Key()
	c.pendingMu.Lock()
	c.pending[key] = ch
	c.pendingMu.Unlock()
	cleanup := func() {
		c.pendingMu.Lock()
		delete(c.pending, key)
		c.pendingMu.Unlock()
	}
	return ch, cleanup
}

func (c *Client) deliverResponse(resp *Response) bool {
	if resp == nil || !resp.ID.IsValidRequestID() {
		return false
	}
	key := resp.ID.Key()
	c.pendingMu.Lock()
	ch, ok := c.pending[key]
	if ok {
		delete(c.pending, key)
	}
	c.pendingMu.Unlock()
	if ok {
		select {
		case ch <- resp:
		default:
		}
		return true
	}
	return false
}

func (c *Client) handleIncomingItem(item decodedItem) {
	switch item.kind {
	case kindResponse:
		c.deliverResponse(item.resp)
	case kindNotification:
		c.dispatchNotification(item.notif)
	case kindRequest:
		c.dispatchServerRequest(item.req)
	}
}

func (c *Client) dispatchNotification(notif *Notification) {
	if notif == nil {
		return
	}
	switch notif.Method {
	case NotificationProgress:
		var pn ProgressNotification
		if len(notif.Params) > 0 && json.Unmarshal(notif.Params, &pn) == nil {
			key := progressTokenKey(pn.ProgressToken)
			c.progressMu.RLock()
			cb := c.progressCb[key]
			c.progressMu.RUnlock()
			if cb != nil {
				cb(pn)
			}
			if c.cfg.OnProgress != nil {
				c.cfg.OnProgress(pn)
			}
		}
	case NotificationToolsListChanged:
		if c.cfg.OnToolsChanged != nil {
			c.cfg.OnToolsChanged()
		}
	case NotificationResourcesChanged:
		if c.cfg.OnResourcesChanged != nil {
			c.cfg.OnResourcesChanged()
		}
	case NotificationResourceUpdated:
		var rn ResourceUpdatedNotification
		if len(notif.Params) > 0 && json.Unmarshal(notif.Params, &rn) == nil {
			if c.cfg.OnResourceUpdated != nil {
				c.cfg.OnResourceUpdated(rn.URI)
			}
		}
	case NotificationPromptsListChanged:
		if c.cfg.OnPromptsChanged != nil {
			c.cfg.OnPromptsChanged()
		}
	case NotificationCancelled:
		var cn CancelledNotification
		if len(notif.Params) > 0 && json.Unmarshal(notif.Params, &cn) == nil {
			key := cn.RequestID.Key()
			c.peerInflightMu.Lock()
			cancel, ok := c.peerInflight[key]
			if ok {
				delete(c.peerInflight, key)
			}
			c.peerInflightMu.Unlock()
			if ok {
				cancel()
			}
		}
	}
}

func (c *Client) dispatchServerRequest(req *Request) {
	if req == nil {
		return
	}
	select {
	case <-c.closed:
		return
	default:
	}

	c.handlerWG.Add(1)
	go func() {
		defer c.handlerWG.Done()

		reqCtx, cancel := context.WithCancel(context.Background())
		key := req.ID.Key()
		c.peerInflightMu.Lock()
		select {
		case <-c.closed:
			c.peerInflightMu.Unlock()
			cancel()
			return
		default:
			c.peerInflight[key] = cancel
		}
		c.peerInflightMu.Unlock()

		defer func() {
			c.peerInflightMu.Lock()
			delete(c.peerInflight, key)
			c.peerInflightMu.Unlock()
			cancel()
		}()

		resp := c.executeServerRequest(reqCtx, req)
		if resp == nil {
			return
		}
		_ = c.transport.SendResponse(reqCtx, resp)
	}()
}

func (c *Client) executeServerRequest(ctx context.Context, req *Request) *Response {
	switch req.Method {
	case MethodPing:
		r, _ := NewResultResponse(req.ID, struct{}{})
		return r

	case MethodRootsList:
		c.mu.RLock()
		roots := make([]Root, len(c.roots))
		copy(roots, c.roots)
		c.mu.RUnlock()
		r, err := NewResultResponse(req.ID, ListRootsResult{Roots: roots})
		if err != nil {
			return NewErrorResponse(req.ID, NewError(CodeInternalError, err.Error()))
		}
		return r

	case MethodSamplingCreateMessage:
		if c.cfg.SamplingHandler == nil {
			return NewErrorResponse(req.ID, NewError(CodeMethodNotFound, "client does not support sampling/createMessage"))
		}
		var sr SamplingRequest
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &sr); err != nil {
				return NewErrorResponse(req.ID, NewError(CodeInvalidParams, "invalid sampling/createMessage params: "+err.Error()))
			}
		}
		res, err := c.cfg.SamplingHandler(ctx, sr)
		if err != nil {
			if ctx.Err() != nil {
				return nil // peer cancelled
			}
			var rpcErr *Error
			if errors.As(err, &rpcErr) {
				return NewErrorResponse(req.ID, rpcErr)
			}
			return NewErrorResponse(req.ID, NewError(CodeInternalError, err.Error()))
		}
		if res == nil {
			return NewErrorResponse(req.ID, NewError(CodeInternalError, "sampling handler returned nil result"))
		}
		if res.Role == "" {
			res.Role = "assistant"
		}
		r, err := NewResultResponse(req.ID, res)
		if err != nil {
			return NewErrorResponse(req.ID, NewError(CodeInternalError, err.Error()))
		}
		return r

	case MethodElicitationCreate:
		return c.executeElicitationRequest(ctx, req)

	default:
		return NewErrorResponse(req.ID, NewError(CodeMethodNotFound, fmt.Sprintf("client method not found: %s", req.Method)))
	}
}

func progressTokenKey(token any) string {
	switch v := token.(type) {
	case string:
		return "s:" + v
	case float64:
		return fmt.Sprintf("n:%.0f", v)
	case int:
		return fmt.Sprintf("n:%d", v)
	case int64:
		return fmt.Sprintf("n:%d", v)
	case json.Number:
		return "n:" + v.String()
	default:
		b, _ := json.Marshal(v)
		return "j:" + string(b)
	}
}
