package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

// ErrClientClosed indicates the programmatic LSP Client transport has closed.
var ErrClientClosed = errors.New("lsp: client session closed")

// AsyncResponse carries the result or JSON-RPC error of an asynchronous CallAsync request.
type AsyncResponse struct {
	Result json.RawMessage
	Err    error
}

type clientWireEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *ResponseError  `json:"error,omitempty"`
}

// Client is a programmatic LSP 3.17 JSON-RPC 2.0 client over Content-Length framed
// streams, designed for headless LSP driving, editor harnesses, and integration testing.
type Client struct {
	fr     *FrameReader
	fw     *FrameWriter
	closer io.Closer

	nextID atomic.Int64

	mu         sync.Mutex
	started    bool
	closed     bool
	cancelRead context.CancelFunc
	doneCh     chan struct{}
	pending    map[string]chan AsyncResponse

	diagMu      sync.Mutex
	diagByURI   map[DocumentURI]PublishDiagnosticsParams
	diagSeq     map[DocumentURI]uint64
	diagWaiters map[DocumentURI][]chan PublishDiagnosticsParams
	onDiag      func(PublishDiagnosticsParams)
}

// NewClient constructs a programmatic LSP Client over r and w without starting any goroutines.
// Call Start(ctx) to begin reading incoming responses and server notifications.
func NewClient(r io.Reader, w io.Writer) *Client {
	var c io.Closer
	if wc, ok := w.(io.Closer); ok {
		c = wc
	}
	return &Client{
		fr:          NewFrameReader(r),
		fw:          NewFrameWriter(w),
		closer:      c,
		doneCh:      make(chan struct{}),
		pending:     make(map[string]chan AsyncResponse),
		diagByURI:   make(map[DocumentURI]PublishDiagnosticsParams),
		diagSeq:     make(map[DocumentURI]uint64),
		diagWaiters: make(map[DocumentURI][]chan PublishDiagnosticsParams),
	}
}

// ConnectPipe connects a fresh programmatic Client to srv over in-memory io.Pipe
// streams using real Content-Length wire framing. Calling cleanup closes the pipes
// and waits for both Server and Client loops to stop cleanly.
func ConnectPipe(ctx context.Context, srv *Server) (client *Client, cleanup func() error) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	sessCtx, sessCancel := context.WithCancel(ctx)
	srvDone := make(chan error, 1)

	go func() {
		err := srv.Serve(sessCtx, c2sR, s2cW)
		_ = s2cW.Close()
		_ = c2sR.Close()
		srvDone <- err
	}()

	cli := NewClient(s2cR, c2sW)
	cli.Start(sessCtx)

	var once sync.Once
	var closeErr error
	stopFn := func() error {
		once.Do(func() {
			_ = c2sW.Close()
			_ = s2cR.Close()
			sessCancel()
			_ = cli.Close()
			if err := <-srvDone; err != nil && !errors.Is(err, io.ErrClosedPipe) {
				closeErr = err
			}
		})
		return closeErr
	}

	return cli, stopFn
}

// Start launches the Client's background frame reader loop under ctx.
// Calling Start more than once is a no-op.
func (c *Client) Start(ctx context.Context) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	readCtx, cancel := context.WithCancel(ctx)
	c.cancelRead = cancel
	c.mu.Unlock()

	go c.readLoop(readCtx)
}

func (c *Client) readLoop(ctx context.Context) {
	defer close(c.doneCh)
	defer c.failAllPending(ErrClientClosed)

	for {
		if ctx.Err() != nil {
			return
		}
		payload, err := c.fr.ReadFrame()
		if err != nil {
			return
		}
		var env clientWireEnvelope
		if err := json.Unmarshal(payload, &env); err != nil {
			continue
		}

		// Server -> Client Notification
		if env.Method != "" && len(env.ID) == 0 {
			if env.Method == "textDocument/publishDiagnostics" {
				var pub PublishDiagnosticsParams
				if err := json.Unmarshal(env.Params, &pub); err == nil {
					c.recordDiagnostics(pub)
				}
			}
			continue
		}

		// Server -> Client Response
		if len(env.ID) > 0 && env.Method == "" {
			var id RequestID
			if err := json.Unmarshal(env.ID, &id); err != nil {
				continue
			}
			c.mu.Lock()
			ch, ok := c.pending[id.Key()]
			if ok {
				delete(c.pending, id.Key())
			}
			c.mu.Unlock()
			if ok {
				var resp AsyncResponse
				if env.Error != nil {
					resp.Err = env.Error
				} else {
					resp.Result = env.Result
				}
				ch <- resp
				close(ch)
			}
		}
	}
}

func (c *Client) failAllPending(err error) {
	c.mu.Lock()
	c.closed = true
	pending := c.pending
	c.pending = make(map[string]chan AsyncResponse)
	c.mu.Unlock()

	for _, ch := range pending {
		ch <- AsyncResponse{Err: err}
		close(ch)
	}
}

func (c *Client) recordDiagnostics(pub PublishDiagnosticsParams) {
	c.diagMu.Lock()
	c.diagByURI[pub.URI] = pub
	c.diagSeq[pub.URI]++
	waiters := c.diagWaiters[pub.URI]
	delete(c.diagWaiters, pub.URI)
	cb := c.onDiag
	c.diagMu.Unlock()

	for _, w := range waiters {
		w <- pub
		close(w)
	}
	if cb != nil {
		cb(pub)
	}
}

// Close closes the underlying writer (if io.Closer) and waits for the reader loop to finish.
func (c *Client) Close() error {
	c.mu.Lock()
	started := c.started
	cancel := c.cancelRead
	closer := c.closer
	c.closed = true
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var err error
	if closer != nil {
		err = closer.Close()
	}
	if started {
		<-c.doneCh
	}
	return err
}

// OnPublishDiagnostics registers a callback invoked whenever `textDocument/publishDiagnostics` arrives.
func (c *Client) OnPublishDiagnostics(fn func(PublishDiagnosticsParams)) {
	c.diagMu.Lock()
	c.onDiag = fn
	c.diagMu.Unlock()
}

// Diagnostics returns the most recently pushed diagnostics for uri.
func (c *Client) Diagnostics(uri DocumentURI) []Diagnostic {
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	pub, ok := c.diagByURI[uri]
	if !ok {
		return nil
	}
	return append([]Diagnostic(nil), pub.Diagnostics...)
}

// DiagnosticsSeq returns the monotonic push counter for uri so callers can pass it
// to WaitForDiagnosticsAfter to await a fresh diagnostic publication without races.
func (c *Client) DiagnosticsSeq(uri DocumentURI) uint64 {
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	return c.diagSeq[uri]
}

// WaitForDiagnosticsAfter waits until `textDocument/publishDiagnostics` has been
// received for uri with sequence > afterSeq (or returns immediately if already received).
func (c *Client) WaitForDiagnosticsAfter(ctx context.Context, uri DocumentURI, afterSeq uint64) (PublishDiagnosticsParams, error) {
	c.diagMu.Lock()
	if c.diagSeq[uri] > afterSeq {
		pub := c.diagByURI[uri]
		c.diagMu.Unlock()
		return pub, nil
	}
	ch := make(chan PublishDiagnosticsParams, 1)
	c.diagWaiters[uri] = append(c.diagWaiters[uri], ch)
	c.diagMu.Unlock()

	select {
	case pub := <-ch:
		return pub, nil
	case <-ctx.Done():
		return PublishDiagnosticsParams{}, ctx.Err()
	case <-c.doneCh:
		return PublishDiagnosticsParams{}, ErrClientClosed
	}
}

// CallAsync sends a JSON-RPC 2.0 request with an explicit RequestID and returns
// a channel that receives the single AsyncResponse.
func (c *Client) CallAsync(ctx context.Context, id RequestID, method string, params any) (<-chan AsyncResponse, error) {
	if !id.IsValid() {
		id = IntID(c.nextID.Add(1))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ch := make(chan AsyncResponse, 1)
	key := id.Key()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, ErrClientClosed
	}
	c.pending[key] = ch
	c.mu.Unlock()

	reqBody := struct {
		JSONRPC string    `json:"jsonrpc"`
		ID      RequestID `json:"id"`
		Method  string    `json:"method"`
		Params  any       `json:"params,omitempty"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
		return nil, err
	}
	if err := c.fw.WriteFrame(payload); err != nil {
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
		return nil, err
	}
	return ch, nil
}

// CancelRequest sends the LSP `$/cancelRequest` notification for id.
func (c *Client) CancelRequest(ctx context.Context, id RequestID) error {
	return c.Notify(ctx, "$/cancelRequest", CancelParams{ID: id})
}

// Call executes a synchronous JSON-RPC 2.0 request and unmarshals the result into out (if non-nil).
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	id := IntID(c.nextID.Add(1))
	ch, err := c.CallAsync(ctx, id, method, params)
	if err != nil {
		return err
	}

	select {
	case resp := <-ch:
		if resp.Err != nil {
			return resp.Err
		}
		if out != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("lsp: decode %s response: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		_ = c.CancelRequest(context.Background(), id)
		return ctx.Err()
	}
}

// Notify sends a JSON-RPC 2.0 notification (no response expected).
func (c *Client) Notify(ctx context.Context, method string, params any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return sendRPCNotification(c.fw, method, params)
}

// Initialize sends the LSP "initialize" request.
func (c *Client) Initialize(ctx context.Context, params InitializeParams) (InitializeResult, error) {
	var res InitializeResult
	err := c.Call(ctx, "initialize", params, &res)
	return res, err
}

// Initialized sends the LSP "initialized" notification.
func (c *Client) Initialized(ctx context.Context) error {
	return c.Notify(ctx, "initialized", struct{}{})
}

// Shutdown sends the LSP "shutdown" request.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.Call(ctx, "shutdown", nil, nil)
}

// Exit sends the LSP "exit" notification.
func (c *Client) Exit(ctx context.Context) error {
	return c.Notify(ctx, "exit", nil)
}

// DidOpen sends "textDocument/didOpen".
func (c *Client) DidOpen(ctx context.Context, item TextDocumentItem) error {
	return c.Notify(ctx, "textDocument/didOpen", DidOpenTextDocumentParams{TextDocument: item})
}

// DidChange sends "textDocument/didChange".
func (c *Client) DidChange(ctx context.Context, params DidChangeTextDocumentParams) error {
	return c.Notify(ctx, "textDocument/didChange", params)
}

// DidSave sends "textDocument/didSave".
func (c *Client) DidSave(ctx context.Context, params DidSaveTextDocumentParams) error {
	return c.Notify(ctx, "textDocument/didSave", params)
}

// DidClose sends "textDocument/didClose".
func (c *Client) DidClose(ctx context.Context, uri DocumentURI) error {
	return c.Notify(ctx, "textDocument/didClose", DidCloseTextDocumentParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	})
}

// PullDiagnostics calls "textDocument/diagnostic" (LSP 3.17 pull diagnostics).
func (c *Client) PullDiagnostics(ctx context.Context, uri DocumentURI) (DocumentDiagnosticReport, error) {
	var rep DocumentDiagnosticReport
	err := c.Call(ctx, "textDocument/diagnostic", DocumentDiagnosticParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	}, &rep)
	return rep, err
}

// Completion calls "textDocument/completion".
func (c *Client) Completion(ctx context.Context, uri DocumentURI, pos Position) (CompletionList, error) {
	var list CompletionList
	err := c.Call(ctx, "textDocument/completion", CompletionParams{
		TextDocumentPositionParams: TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     pos,
		},
	}, &list)
	return list, err
}

// Hover calls "textDocument/hover".
func (c *Client) Hover(ctx context.Context, uri DocumentURI, pos Position) (*Hover, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "textDocument/hover", HoverParams{
		TextDocumentPositionParams: TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     pos,
		},
	}, &raw); err != nil {
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var hov Hover
	if err := json.Unmarshal(raw, &hov); err != nil {
		return nil, err
	}
	return &hov, nil
}

// Definition calls "textDocument/definition".
func (c *Client) Definition(ctx context.Context, uri DocumentURI, pos Position) ([]Location, error) {
	var locs []Location
	err := c.Call(ctx, "textDocument/definition", DefinitionParams{
		TextDocumentPositionParams: TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     pos,
		},
	}, &locs)
	return locs, err
}

// DocumentSymbols calls "textDocument/documentSymbol".
func (c *Client) DocumentSymbols(ctx context.Context, uri DocumentURI) ([]DocumentSymbol, error) {
	var syms []DocumentSymbol
	err := c.Call(ctx, "textDocument/documentSymbol", DocumentSymbolParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	}, &syms)
	return syms, err
}

// WorkspaceSymbols calls "workspace/symbol".
func (c *Client) WorkspaceSymbols(ctx context.Context, query string) ([]SymbolInformation, error) {
	var syms []SymbolInformation
	err := c.Call(ctx, "workspace/symbol", WorkspaceSymbolParams{Query: query}, &syms)
	return syms, err
}

// SemanticTokensFull calls "textDocument/semanticTokens/full".
func (c *Client) SemanticTokensFull(ctx context.Context, uri DocumentURI) (SemanticTokens, error) {
	var tok SemanticTokens
	err := c.Call(ctx, "textDocument/semanticTokens/full", SemanticTokensParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	}, &tok)
	return tok, err
}

// PrepareRename calls "textDocument/prepareRename".
func (c *Client) PrepareRename(ctx context.Context, uri DocumentURI, pos Position) (*PrepareRenameResult, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "textDocument/prepareRename", PrepareRenameParams{
		TextDocumentPositionParams: TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     pos,
		},
	}, &raw); err != nil {
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var res PrepareRenameResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Rename calls "textDocument/rename".
func (c *Client) Rename(ctx context.Context, uri DocumentURI, pos Position, newName string) (*WorkspaceEdit, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "textDocument/rename", RenameParams{
		TextDocumentPositionParams: TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     pos,
		},
		NewName: newName,
	}, &raw); err != nil {
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var edit WorkspaceEdit
	if err := json.Unmarshal(raw, &edit); err != nil {
		return nil, err
	}
	return &edit, nil
}

// CodeActions calls "textDocument/codeAction".
func (c *Client) CodeActions(ctx context.Context, uri DocumentURI, rng Range, diagnostics []Diagnostic) ([]CodeAction, error) {
	var actions []CodeAction
	err := c.Call(ctx, "textDocument/codeAction", CodeActionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Range:        rng,
		Context:      CodeActionContext{Diagnostics: diagnostics},
	}, &actions)
	return actions, err
}
