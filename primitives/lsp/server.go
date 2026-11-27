package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

// RequestHandlerFunc handles a custom JSON-RPC 2.0 request registered on a Server.
type RequestHandlerFunc func(ctx context.Context, rawParams json.RawMessage) (any, error)

// NotificationHandlerFunc handles a custom JSON-RPC 2.0 notification registered on a Server.
type NotificationHandlerFunc func(ctx context.Context, rawParams json.RawMessage)

// ServerOptions configures an LSP Server instance.
type ServerOptions struct {
	// Name reported in InitializeResult.ServerInfo (defaults to "rawgo-lsp").
	Name string
	// Version reported in InitializeResult.ServerInfo (defaults to "1.0.0").
	Version string
	// MaxContentLength bounds incoming and outgoing LSP frames (defaults to 16 MiB).
	MaxContentLength int
	// MaxConcurrentRequests bounds simultaneous request worker goroutines (defaults to 64).
	MaxConcurrentRequests int
	// DisableBuiltinProviders omits the default Blade, .env, Go, and i18n providers
	// when building a standalone custom DSL language server.
	DisableBuiltinProviders bool
	// DisableAutoIndexOnInitialize disables automatic IndexWorkspace(rootURI) during "initialize".
	DisableAutoIndexOnInitialize bool
	// Index supplies an optional pre-populated WorkspaceIndex (otherwise a new one is created).
	Index *WorkspaceIndex
	// Store supplies an optional pre-populated DocumentStore (otherwise a new one is created).
	Store *DocumentStore
}

type rpcIncomingMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcOutgoingResponse struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      RequestID      `json:"id"`
	Result  any            `json:"result,omitempty"`
	Error   *ResponseError `json:"error,omitempty"`
}

// MarshalJSON ensures JSON-RPC 2.0 responses include `"result": null` when Error == nil and Result == nil
// (required by LSP 3.17 for e.g. `shutdown` and empty `hover`).
func (r rpcOutgoingResponse) MarshalJSON() ([]byte, error) {
	if r.Error != nil {
		type errShape struct {
			JSONRPC string         `json:"jsonrpc"`
			ID      RequestID      `json:"id"`
			Error   *ResponseError `json:"error"`
		}
		return json.Marshal(errShape{
			JSONRPC: r.JSONRPC,
			ID:      r.ID,
			Error:   r.Error,
		})
	}
	type okShape struct {
		JSONRPC string    `json:"jsonrpc"`
		ID      RequestID `json:"id"`
		Result  any       `json:"result"`
	}
	return json.Marshal(okShape{
		JSONRPC: r.JSONRPC,
		ID:      r.ID,
		Result:  r.Result,
	})
}

type rpcOutgoingNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// Server is a standalone LSP 3.17 language server supporting full-stack RawGo
// workspace intelligence and pluggable custom DSL providers.
type Server struct {
	opts ServerOptions

	mu                sync.RWMutex
	index             *WorkspaceIndex
	store             *DocumentStore
	analyzers         []Analyzer
	completions       []CompletionProvider
	hovers            []HoverProvider
	definitions       []DefinitionProvider
	docSymbols        []DocumentSymbolProvider
	customReqHandlers map[string]RequestHandlerFunc
	customNotif       map[string]NotificationHandlerFunc

	initialized       atomic.Bool
	shutdownRequested atomic.Bool
	exitCode          atomic.Int32

	inflightMu sync.Mutex
	inflight   map[string]context.CancelFunc
}

// NewServer constructs an LSP Server without starting any goroutines or I/O.
func NewServer(opts ...ServerOptions) *Server {
	var cfg ServerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.Name == "" {
		cfg.Name = "rawgo-lsp"
	}
	if cfg.Version == "" {
		cfg.Version = "1.0.0"
	}
	if cfg.MaxContentLength <= 0 {
		cfg.MaxContentLength = DefaultMaxContentLength
	}
	if cfg.MaxConcurrentRequests <= 0 {
		cfg.MaxConcurrentRequests = 64
	}
	idx := cfg.Index
	if idx == nil {
		idx = NewWorkspaceIndex()
	}
	store := cfg.Store
	if store == nil {
		store = NewDocumentStore()
	}

	s := &Server{
		opts:              cfg,
		index:             idx,
		store:             store,
		customReqHandlers: make(map[string]RequestHandlerFunc),
		customNotif:       make(map[string]NotificationHandlerFunc),
		inflight:          make(map[string]context.CancelFunc),
	}

	if !cfg.DisableBuiltinProviders {
		blade := NewBladeProvider()
		env := NewEnvProvider()
		goProv := NewGoSymbolProvider()
		i18nProv := NewI18nCatalogProvider()

		s.RegisterAnalyzer(blade)
		s.RegisterAnalyzer(env)
		s.RegisterAnalyzer(i18nProv)

		s.RegisterCompletionProvider(blade)
		s.RegisterCompletionProvider(env)

		s.RegisterHoverProvider(blade)
		s.RegisterHoverProvider(env)
		s.RegisterHoverProvider(goProv)

		s.RegisterDefinitionProvider(blade)
		s.RegisterDefinitionProvider(env)

		s.RegisterDocumentSymbolProvider(blade)
		s.RegisterDocumentSymbolProvider(env)
		s.RegisterDocumentSymbolProvider(goProv)
		s.RegisterDocumentSymbolProvider(i18nProv)
	}

	return s
}

// Index returns the Server's WorkspaceIndex.
func (s *Server) Index() *WorkspaceIndex {
	return s.index
}

// Documents returns the Server's open DocumentStore.
func (s *Server) Documents() *DocumentStore {
	return s.store
}

// IndexWorkspace indexes rootDir into the Server's WorkspaceIndex.
func (s *Server) IndexWorkspace(rootDir string) error {
	return s.index.IndexWorkspace(rootDir)
}

// ExitCode returns the LSP exit status recorded when the "exit" notification ran
// (0 if preceded by "shutdown", 1 if "exit" arrived without "shutdown").
func (s *Server) ExitCode() int {
	return int(s.exitCode.Load())
}

// RegisterAnalyzer registers a pluggable Analyzer on the Server.
func (s *Server) RegisterAnalyzer(a Analyzer) {
	if a == nil {
		return
	}
	s.mu.Lock()
	s.analyzers = append(s.analyzers, a)
	s.mu.Unlock()
}

// RegisterCompletionProvider registers a pluggable CompletionProvider on the Server.
func (s *Server) RegisterCompletionProvider(p CompletionProvider) {
	if p == nil {
		return
	}
	s.mu.Lock()
	s.completions = append(s.completions, p)
	s.mu.Unlock()
}

// RegisterHoverProvider registers a pluggable HoverProvider on the Server.
func (s *Server) RegisterHoverProvider(p HoverProvider) {
	if p == nil {
		return
	}
	s.mu.Lock()
	s.hovers = append(s.hovers, p)
	s.mu.Unlock()
}

// RegisterDefinitionProvider registers a pluggable DefinitionProvider on the Server.
func (s *Server) RegisterDefinitionProvider(p DefinitionProvider) {
	if p == nil {
		return
	}
	s.mu.Lock()
	s.definitions = append(s.definitions, p)
	s.mu.Unlock()
}

// RegisterDocumentSymbolProvider registers a pluggable DocumentSymbolProvider on the Server.
func (s *Server) RegisterDocumentSymbolProvider(p DocumentSymbolProvider) {
	if p == nil {
		return
	}
	s.mu.Lock()
	s.docSymbols = append(s.docSymbols, p)
	s.mu.Unlock()
}

// RegisterRequestHandler registers a custom JSON-RPC 2.0 request handler for method.
func (s *Server) RegisterRequestHandler(method string, fn RequestHandlerFunc) {
	if method == "" || fn == nil {
		return
	}
	s.mu.Lock()
	s.customReqHandlers[method] = fn
	s.mu.Unlock()
}

// RegisterNotificationHandler registers a custom JSON-RPC 2.0 notification handler for method.
func (s *Server) RegisterNotificationHandler(method string, fn NotificationHandlerFunc) {
	if method == "" || fn == nil {
		return
	}
	s.mu.Lock()
	s.customNotif[method] = fn
	s.mu.Unlock()
}

// ServeStdio runs the LSP session over os.Stdin and os.Stdout until exit, EOF, or ctx cancellation.
func (s *Server) ServeStdio(ctx context.Context) error {
	return s.Serve(ctx, os.Stdin, os.Stdout)
}

// Serve runs an LSP 3.17 JSON-RPC 2.0 session over r and w until the client sends
// "exit", r reaches EOF, or ctx is cancelled. All in-flight request contexts are
// cancelled and awaited before Serve returns.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	sessionCtx, sessionCancel := context.WithCancel(ctx)
	defer sessionCancel()

	fr := NewFrameReader(r)
	fr.MaxContentLength = s.opts.MaxContentLength
	fw := NewFrameWriter(w)
	fw.MaxContentLength = s.opts.MaxContentLength

	sem := make(chan struct{}, s.opts.MaxConcurrentRequests)
	var reqWG sync.WaitGroup
	defer func() {
		sessionCancel()
		reqWG.Wait()
	}()

	for {
		if err := sessionCtx.Err(); err != nil {
			return nil
		}

		payload, err := fr.ReadFrame()
		if err != nil {
			if errors.Is(err, io.EOF) || sessionCtx.Err() != nil {
				return nil
			}
			return err
		}

		var msg rpcIncomingMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			_ = sendRPCResponse(fw, RequestID{}, nil, &ResponseError{
				Code:    CodeParseError,
				Message: fmt.Sprintf("invalid JSON-RPC payload: %v", err),
			})
			continue
		}

		if msg.Method == "" {
			_ = sendRPCResponse(fw, RequestID{}, nil, &ResponseError{
				Code:    CodeInvalidRequest,
				Message: "missing JSON-RPC method",
			})
			continue
		}

		hasID := len(msg.ID) > 0
		if !hasID {
			if shouldExit := s.handleNotification(sessionCtx, msg.Method, msg.Params, fw); shouldExit {
				return nil
			}
			continue
		}

		var reqID RequestID
		if err := json.Unmarshal(msg.ID, &reqID); err != nil || !reqID.IsValid() {
			_ = sendRPCResponse(fw, RequestID{}, nil, &ResponseError{
				Code:    CodeInvalidRequest,
				Message: "invalid JSON-RPC request id",
			})
			continue
		}

		// Handle lifecycle requests synchronously to serialize state transitions.
		if msg.Method == "initialize" || msg.Method == "shutdown" {
			res, rpcErr := s.handleLifecycleRequest(sessionCtx, msg.Method, msg.Params)
			_ = sendRPCResponse(fw, reqID, res, rpcErr)
			continue
		}

		if !s.initialized.Load() {
			_ = sendRPCResponse(fw, reqID, nil, &ResponseError{
				Code:    CodeServerNotInitialized,
				Message: "server has not received initialize request",
			})
			continue
		}
		if s.shutdownRequested.Load() {
			_ = sendRPCResponse(fw, reqID, nil, &ResponseError{
				Code:    CodeInvalidRequest,
				Message: "server is shutting down",
			})
			continue
		}

		reqCtx, reqCancel := context.WithCancel(sessionCtx)
		idKey := reqID.Key()

		// Register in-flight cancel function BEFORE spawning the goroutine so an immediate
		// subsequent "$/cancelRequest" notification is guaranteed to find it.
		s.inflightMu.Lock()
		s.inflight[idKey] = reqCancel
		s.inflightMu.Unlock()

		reqWG.Add(1)
		go func(id RequestID, key, method string, rawParams json.RawMessage, rCtx context.Context, rCancel context.CancelFunc) {
			defer reqWG.Done()
			defer func() {
				s.inflightMu.Lock()
				delete(s.inflight, key)
				s.inflightMu.Unlock()
				rCancel()
			}()

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-rCtx.Done():
				_ = sendRPCResponse(fw, id, nil, &ResponseError{
					Code:    CodeRequestCancelled,
					Message: "request cancelled",
				})
				return
			}

			res, rpcErr := s.dispatchRequest(rCtx, method, rawParams)
			if rCtx.Err() != nil {
				_ = sendRPCResponse(fw, id, nil, &ResponseError{
					Code:    CodeRequestCancelled,
					Message: "request cancelled",
				})
				return
			}
			_ = sendRPCResponse(fw, id, res, rpcErr)
		}(reqID, idKey, msg.Method, msg.Params, reqCtx, reqCancel)
	}
}

func (s *Server) handleLifecycleRequest(_ context.Context, method string, rawParams json.RawMessage) (any, *ResponseError) {
	switch method {
	case "initialize":
		if s.initialized.Load() {
			return nil, &ResponseError{
				Code:    CodeInvalidRequest,
				Message: "initialize may only be called once",
			}
		}
		var params InitializeParams
		if len(rawParams) > 0 {
			if err := json.Unmarshal(rawParams, &params); err != nil {
				return nil, &ResponseError{
					Code:    CodeInvalidParams,
					Message: fmt.Sprintf("invalid InitializeParams: %v", err),
				}
			}
		}
		if !s.opts.DisableAutoIndexOnInitialize {
			rootDir := resolveRootDirFromInit(params)
			if rootDir != "" {
				_ = s.index.IndexWorkspace(rootDir)
			}
		}
		s.initialized.Store(true)
		return InitializeResult{
			Capabilities: ServerCapabilities{
				PositionEncoding: PositionEncodingUTF16,
				TextDocumentSync: &TextDocumentSyncOptions{
					OpenClose: true,
					Change:    TextDocumentSyncKindIncremental,
					Save:      &SaveOptions{IncludeText: true},
				},
				CompletionProvider: &CompletionOptions{
					TriggerCharacters: []string{"@", "'", "\"", ".", "=", "{", "$"},
				},
				HoverProvider:           true,
				DefinitionProvider:      true,
				DocumentSymbolProvider:  true,
				WorkspaceSymbolProvider: true,
				CodeActionProvider:      true,
				RenameProvider:          &RenameOptions{PrepareProvider: true},
				SemanticTokensProvider: &SemanticTokensOptions{
					Legend: DefaultSemanticTokensLegend(),
					Full:   true,
				},
				DiagnosticProvider: &DiagnosticOptions{
					Identifier:            s.opts.Name,
					InterFileDependencies: true,
					WorkspaceDiagnostics:  false,
				},
			},
			ServerInfo: &ServerInfo{
				Name:    s.opts.Name,
				Version: s.opts.Version,
			},
		}, nil

	case "shutdown":
		if !s.initialized.Load() {
			return nil, &ResponseError{
				Code:    CodeServerNotInitialized,
				Message: "server not initialized",
			}
		}
		s.shutdownRequested.Store(true)
		// Cancel all active requests cleanly
		s.inflightMu.Lock()
		for _, cancelFn := range s.inflight {
			cancelFn()
		}
		s.inflightMu.Unlock()
		return nil, nil
	}
	return nil, &ResponseError{Code: CodeMethodNotFound, Message: "unknown lifecycle method"}
}

func resolveRootDirFromInit(params InitializeParams) string {
	if params.RootURI != "" {
		if p, err := URIToPath(params.RootURI); err == nil {
			return p
		}
	}
	for _, wf := range params.WorkspaceFolders {
		if wf.URI != "" {
			if p, err := URIToPath(wf.URI); err == nil {
				return p
			}
		}
	}
	return strings.TrimSpace(params.RootPath)
}

func (s *Server) handleNotification(ctx context.Context, method string, rawParams json.RawMessage, fw *FrameWriter) (shouldExit bool) {
	switch method {
	case "exit":
		if s.shutdownRequested.Load() {
			s.exitCode.Store(0)
		} else {
			s.exitCode.Store(1)
		}
		return true

	case "initialized":
		return false

	case "$/cancelRequest":
		var params CancelParams
		if err := json.Unmarshal(rawParams, &params); err == nil && params.ID.IsValid() {
			s.inflightMu.Lock()
			cancelFn, ok := s.inflight[params.ID.Key()]
			s.inflightMu.Unlock()
			if ok && cancelFn != nil {
				cancelFn()
			}
		}
		return false

	case "textDocument/didOpen":
		var params DidOpenTextDocumentParams
		if err := json.Unmarshal(rawParams, &params); err == nil {
			doc := s.store.Open(params.TextDocument)
			_ = s.index.IndexFile(doc.URI, doc.Text)
			s.publishDiagnosticsForDoc(ctx, doc, fw)
			s.republishOpenDependentsIfNeeded(ctx, doc.URI, fw)
		}
		return false

	case "textDocument/didChange":
		var params DidChangeTextDocumentParams
		if err := json.Unmarshal(rawParams, &params); err == nil {
			doc, chErr := s.store.Change(params.TextDocument.URI, params.TextDocument.Version, params.ContentChanges)
			if chErr == nil {
				_ = s.index.IndexFile(doc.URI, doc.Text)
				s.publishDiagnosticsForDoc(ctx, doc, fw)
				s.republishOpenDependentsIfNeeded(ctx, doc.URI, fw)
			}
		}
		return false

	case "textDocument/didSave":
		var params DidSaveTextDocumentParams
		if err := json.Unmarshal(rawParams, &params); err == nil {
			doc, svErr := s.store.Save(params.TextDocument.URI, params.Text)
			if svErr == nil {
				_ = s.index.IndexFile(doc.URI, doc.Text)
				s.publishDiagnosticsForDoc(ctx, doc, fw)
				s.republishOpenDependentsIfNeeded(ctx, doc.URI, fw)
			}
		}
		return false

	case "textDocument/didClose":
		var params DidCloseTextDocumentParams
		if err := json.Unmarshal(rawParams, &params); err == nil {
			s.store.Close(params.TextDocument.URI)
			s.index.ReloadFileFromDisk(params.TextDocument.URI)
			_ = sendRPCNotification(fw, "textDocument/publishDiagnostics", PublishDiagnosticsParams{
				URI:         params.TextDocument.URI,
				Diagnostics: []Diagnostic{},
			})
			s.republishOpenDependentsIfNeeded(ctx, params.TextDocument.URI, fw)
		}
		return false
	}

	s.mu.RLock()
	customFn := s.customNotif[method]
	s.mu.RUnlock()
	if customFn != nil {
		customFn(ctx, rawParams)
	}
	return false
}

func (s *Server) republishOpenDependentsIfNeeded(ctx context.Context, changedURI DocumentURI, fw *FrameWriter) {
	lang := InferLanguageID(changedURI)
	if lang != "go" && lang != "json" && !isEnvExampleURI(changedURI) && !isTemplateFilename(changedURI) {
		return
	}
	for _, openDoc := range s.store.All() {
		if openDoc.URI == changedURI {
			continue
		}
		if isBladeOrHTMLDocument(openDoc) || isEnvDocument(openDoc) {
			s.publishDiagnosticsForDoc(ctx, openDoc, fw)
		}
	}
}

func (s *Server) publishDiagnosticsForDoc(ctx context.Context, doc Document, fw *FrameWriter) {
	diags, err := s.AnalyzeDocument(ctx, doc)
	if err != nil {
		return
	}
	ver := doc.Version
	_ = sendRPCNotification(fw, "textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI:         doc.URI,
		Version:     &ver,
		Diagnostics: diags,
	})
}

// AnalyzeDocument executes all matching registered Analyzers on doc.
func (s *Server) AnalyzeDocument(ctx context.Context, doc Document) ([]Diagnostic, error) {
	s.mu.RLock()
	analyzers := append([]Analyzer(nil), s.analyzers...)
	s.mu.RUnlock()

	ac := AnalysisContext{
		Document: doc,
		Index:    s.index,
		Store:    s.store,
	}

	out := make([]Diagnostic, 0)
	for _, a := range analyzers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !a.Supports(doc) {
			continue
		}
		diags, err := a.Analyze(ctx, ac)
		if err != nil {
			return nil, err
		}
		out = append(out, diags...)
	}
	return out, nil
}

func (s *Server) resolveDocumentSnapshot(uri DocumentURI) (Document, error) {
	if doc, ok := s.store.Get(uri); ok {
		return doc, nil
	}
	fsPath, err := URIToPath(uri)
	if err != nil {
		return Document{}, fmt.Errorf("%w: %s", ErrDocumentNotOpen, uri)
	}
	data, err := os.ReadFile(fsPath)
	if err != nil {
		return Document{}, fmt.Errorf("%w: %s", ErrDocumentNotOpen, uri)
	}
	return Document{
		URI:        uri,
		LanguageID: InferLanguageID(uri),
		Version:    0,
		Text:       string(data),
	}, nil
}

func (s *Server) dispatchRequest(ctx context.Context, method string, rawParams json.RawMessage) (any, *ResponseError) {
	switch method {
	case "textDocument/diagnostic":
		var params DocumentDiagnosticParams
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		doc, err := s.resolveDocumentSnapshot(params.TextDocument.URI)
		if err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		diags, err := s.AnalyzeDocument(ctx, doc)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return nil, &ResponseError{Code: CodeRequestCancelled, Message: "request cancelled"}
			}
			return nil, &ResponseError{Code: CodeInternalError, Message: err.Error()}
		}
		return DocumentDiagnosticReport{
			Kind:  "full",
			Items: diags,
		}, nil

	case "textDocument/completion":
		var params CompletionParams
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		doc, err := s.resolveDocumentSnapshot(params.TextDocument.URI)
		if err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		s.mu.RLock()
		providers := append([]CompletionProvider(nil), s.completions...)
		s.mu.RUnlock()

		ac := AnalysisContext{Document: doc, Index: s.index, Store: s.store}
		items := make([]CompletionItem, 0)
		for _, p := range providers {
			if err := ctx.Err(); err != nil {
				return nil, &ResponseError{Code: CodeRequestCancelled, Message: "request cancelled"}
			}
			if !p.Supports(doc) {
				continue
			}
			got, err := p.Complete(ctx, ac, params)
			if err != nil {
				return nil, &ResponseError{Code: CodeInternalError, Message: err.Error()}
			}
			items = append(items, got...)
		}
		return CompletionList{
			IsIncomplete: false,
			Items:        items,
		}, nil

	case "textDocument/hover":
		var params HoverParams
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		doc, err := s.resolveDocumentSnapshot(params.TextDocument.URI)
		if err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		s.mu.RLock()
		providers := append([]HoverProvider(nil), s.hovers...)
		s.mu.RUnlock()

		ac := AnalysisContext{Document: doc, Index: s.index, Store: s.store}
		for _, p := range providers {
			if err := ctx.Err(); err != nil {
				return nil, &ResponseError{Code: CodeRequestCancelled, Message: "request cancelled"}
			}
			if !p.Supports(doc) {
				continue
			}
			hov, err := p.Hover(ctx, ac, params)
			if err != nil {
				return nil, &ResponseError{Code: CodeInternalError, Message: err.Error()}
			}
			if hov != nil {
				return hov, nil
			}
		}
		return nil, nil

	case "textDocument/definition":
		var params DefinitionParams
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		doc, err := s.resolveDocumentSnapshot(params.TextDocument.URI)
		if err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		s.mu.RLock()
		providers := append([]DefinitionProvider(nil), s.definitions...)
		s.mu.RUnlock()

		ac := AnalysisContext{Document: doc, Index: s.index, Store: s.store}
		var locs []Location
		for _, p := range providers {
			if err := ctx.Err(); err != nil {
				return nil, &ResponseError{Code: CodeRequestCancelled, Message: "request cancelled"}
			}
			if !p.Supports(doc) {
				continue
			}
			got, err := p.Definition(ctx, ac, params)
			if err != nil {
				return nil, &ResponseError{Code: CodeInternalError, Message: err.Error()}
			}
			locs = append(locs, got...)
		}
		if locs == nil {
			locs = []Location{}
		}
		return locs, nil

	case "textDocument/documentSymbol":
		var params DocumentSymbolParams
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		doc, err := s.resolveDocumentSnapshot(params.TextDocument.URI)
		if err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		s.mu.RLock()
		providers := append([]DocumentSymbolProvider(nil), s.docSymbols...)
		s.mu.RUnlock()

		ac := AnalysisContext{Document: doc, Index: s.index, Store: s.store}
		syms := make([]DocumentSymbol, 0)
		for _, p := range providers {
			if err := ctx.Err(); err != nil {
				return nil, &ResponseError{Code: CodeRequestCancelled, Message: "request cancelled"}
			}
			if !p.Supports(doc) {
				continue
			}
			got, err := p.DocumentSymbols(ctx, ac)
			if err != nil {
				return nil, &ResponseError{Code: CodeInternalError, Message: err.Error()}
			}
			syms = append(syms, got...)
		}
		return syms, nil

	case "workspace/symbol":
		var params WorkspaceSymbolParams
		if len(rawParams) > 0 {
			if err := json.Unmarshal(rawParams, &params); err != nil {
				return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
			}
		}
		return s.queryWorkspaceSymbols(params.Query), nil

	case "textDocument/semanticTokens/full":
		var params SemanticTokensParams
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		doc, err := s.resolveDocumentSnapshot(params.TextDocument.URI)
		if err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		if err := ctx.Err(); err != nil {
			return nil, &ResponseError{Code: CodeRequestCancelled, Message: "request cancelled"}
		}
		return EncodeSemanticTokensFull(doc, s.index), nil

	case "textDocument/prepareRename":
		var params PrepareRenameParams
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		doc, err := s.resolveDocumentSnapshot(params.TextDocument.URI)
		if err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		res, prepErr := PrepareRenameSymbol(doc, params.Position, s.index)
		if prepErr != nil {
			return nil, &ResponseError{Code: CodeRequestFailed, Message: prepErr.Error()}
		}
		return res, nil

	case "textDocument/rename":
		var params RenameParams
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		doc, err := s.resolveDocumentSnapshot(params.TextDocument.URI)
		if err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		edit, renErr := ComputeCrossLayerRename(doc, params.Position, params.NewName, s.index, s.store)
		if renErr != nil {
			return nil, &ResponseError{Code: CodeRequestFailed, Message: renErr.Error()}
		}
		return edit, nil

	case "textDocument/codeAction":
		var params CodeActionParams
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		doc, err := s.resolveDocumentSnapshot(params.TextDocument.URI)
		if err != nil {
			return nil, &ResponseError{Code: CodeInvalidParams, Message: err.Error()}
		}
		diags := params.Context.Diagnostics
		if len(diags) == 0 {
			if computed, aErr := s.AnalyzeDocument(ctx, doc); aErr == nil {
				for _, d := range computed {
					if rangesOverlapOrTouch(d.Range, params.Range) {
						diags = append(diags, d)
					}
				}
			}
		}
		actions := ComputeDiagnosticCodeActionsWithStore(doc, diags, s.index, s.store)
		if actions == nil {
			actions = []CodeAction{}
		}
		return actions, nil
	}

	s.mu.RLock()
	customFn := s.customReqHandlers[method]
	s.mu.RUnlock()
	if customFn != nil {
		res, err := customFn(ctx, rawParams)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return nil, &ResponseError{Code: CodeRequestCancelled, Message: "request cancelled"}
			}
			var rpcErr *ResponseError
			if errors.As(err, &rpcErr) {
				return nil, rpcErr
			}
			return nil, &ResponseError{Code: CodeRequestFailed, Message: err.Error()}
		}
		return res, nil
	}

	return nil, &ResponseError{
		Code:    CodeMethodNotFound,
		Message: fmt.Sprintf("method not found: %s", method),
	}
}

func (s *Server) queryWorkspaceSymbols(query string) []SymbolInformation {
	q := strings.ToLower(strings.TrimSpace(query))
	matches := func(candidates ...string) bool {
		if q == "" {
			return true
		}
		for _, c := range candidates {
			if strings.Contains(strings.ToLower(c), q) {
				return true
			}
		}
		return false
	}

	out := make([]SymbolInformation, 0)
	for _, rt := range s.index.Routes() {
		label := rt.Name
		if label == "" {
			label = rt.Method + " " + rt.Path
		}
		if matches(label, rt.Path, rt.Method, rt.Handler) {
			out = append(out, SymbolInformation{
				Name:          label,
				Kind:          SymbolKindFunction,
				ContainerName: rt.Method + " " + rt.Path,
				Location:      Location{URI: rt.URI, Range: rt.SelectionRange},
			})
		}
	}

	for _, comp := range s.index.LiveComponents() {
		if matches(comp.Name, comp.StructName) {
			out = append(out, SymbolInformation{
				Name:          comp.Name,
				Kind:          SymbolKindStruct,
				ContainerName: comp.StructName,
				Location:      Location{URI: comp.URI, Range: comp.SelectionRange},
			})
		}
		for _, act := range comp.Actions {
			if matches(act.Name, comp.Name, comp.StructName) {
				out = append(out, SymbolInformation{
					Name:          comp.Name + "." + act.Name,
					Kind:          SymbolKindEvent,
					ContainerName: comp.StructName,
					Location:      Location{URI: act.URI, Range: act.SelectionRange},
				})
			}
		}
	}

	for _, op := range s.index.Operations() {
		if matches(op.Name) {
			out = append(out, SymbolInformation{
				Name:          op.Name,
				Kind:          SymbolKindMethod,
				ContainerName: "operation",
				Location:      Location{URI: op.URI, Range: op.SelectionRange},
			})
		}
	}

	for _, v := range s.index.Views() {
		if matches(v.DotName, v.LogicalName, v.RelPath) {
			out = append(out, SymbolInformation{
				Name:          v.DotName,
				Kind:          SymbolKindFile,
				ContainerName: "view",
				Location:      Location{URI: v.URI, Range: Range{}},
			})
		}
	}

	for _, sk := range s.index.EnvExampleKeys() {
		if sk.URI != "" && matches(sk.Key) {
			out = append(out, SymbolInformation{
				Name:          sk.Key,
				Kind:          SymbolKindConstant,
				ContainerName: ".env.example",
				Location:      Location{URI: sk.URI, Range: sk.SelectionRange},
			})
		}
	}

	return out
}

func sendRPCResponse(fw *FrameWriter, id RequestID, result any, rpcErr *ResponseError) error {
	payload, err := json.Marshal(rpcOutgoingResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
		Error:   rpcErr,
	})
	if err != nil {
		return err
	}
	return fw.WriteFrame(payload)
}

func sendRPCNotification(fw *FrameWriter, method string, params any) error {
	payload, err := json.Marshal(rpcOutgoingNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return err
	}
	return fw.WriteFrame(payload)
}
