package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/lsp"
)

// LSPManager integrates github.com/ericsonweah/rawgo/primitives/lsp into mvc.App, synchronizing live
// MVC routes, operations, and DefaultSchema() environment keys into the LSP WorkspaceIndex.
type LSPManager struct {
	app    *App
	server *lsp.Server
}

func (app *App) configureLSPIntegration() error {
	srv := lsp.NewServer(lsp.ServerOptions{
		Name:    "rawgo-mvc-lsp",
		Version: "0.1.0",
	})
	mgr := &LSPManager{
		app:    app,
		server: srv,
	}
	app.LSP = mgr
	mgr.registerRoutes()
	return nil
}

// Server returns the underlying *lsp.Server.
func (m *LSPManager) Server() *lsp.Server {
	return m.server
}

// SyncAppSymbols synchronizes all currently registered MVC routes, operations, and DefaultSchema()
// environment keys into the LSP WorkspaceIndex via its public APIs.
func (m *LSPManager) SyncAppSymbols() {
	if m == nil || m.app == nil || m.server == nil {
		return
	}
	idx := m.server.Index()

	var envKeys []lsp.EnvKeySymbol
	for _, rule := range DefaultSchema() {
		envKeys = append(envKeys, lsp.EnvKeySymbol{
			Key:          rule.Key,
			DefaultValue: rule.Default,
			Required:     rule.Required,
			URI:          "file:///__rawgo_mvc__/.env.example",
		})
	}
	idx.RegisterEnvSchemaKeys(envKeys...)

	var buf bytes.Buffer
	buf.WriteString("package mvcruntime\n\nfunc syncRuntime(r any) {\n")
	if m.app.Router != nil {
		for _, rt := range m.app.Router.Routes() {
			methodFn := "Get"
			switch strings.ToUpper(rt.Method) {
			case "POST":
				methodFn = "Post"
			case "PUT":
				methodFn = "Put"
			case "PATCH":
				methodFn = "Patch"
			case "DELETE":
				methodFn = "Delete"
			}
			if rt.Name != "" {
				fmt.Fprintf(&buf, "\tr.%s(%q, nil).Name(%q)\n", methodFn, rt.Pattern, rt.Name)
			}
		}
	}
	m.app.operationsMu.RLock()
	opNames := make([]string, 0, len(m.app.operations))
	for name := range m.app.operations {
		opNames = append(opNames, name)
	}
	m.app.operationsMu.RUnlock()
	sort.Strings(opNames)
	for _, op := range opNames {
		fmt.Fprintf(&buf, "\tRegisterOperation(%q, nil)\n", op)
	}
	buf.WriteString("}\n")

	_ = idx.IndexFile("file:///__rawgo_mvc__/runtime_routes.go", buf.String())
}

// AnalyzeTemplate opens or updates a template in the LSP DocumentStore and returns LSP 3.17 diagnostics.
func (m *LSPManager) AnalyzeTemplate(ctx context.Context, logicalName, content string) []lsp.Diagnostic {
	m.SyncAppSymbols()
	clean := strings.TrimPrefix(strings.TrimSpace(logicalName), "/")
	if clean == "" {
		clean = "inline.blade.html"
	}
	if !strings.HasSuffix(clean, ".html") {
		clean += ".blade.html"
	}
	uri := lsp.DocumentURI("file:///__rawgo_mvc__/views/" + clean)
	doc := m.server.Documents().Open(lsp.TextDocumentItem{
		URI:        uri,
		LanguageID: "blade",
		Version:    1,
		Text:       content,
	})
	diags, _ := m.server.AnalyzeDocument(ctx, doc)
	return diags
}

func (m *LSPManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}
	m.app.Router.Get("/_rawgo/lsp/status", func(w http.ResponseWriter, _ *http.Request) {
		m.SyncAppSymbols()
		idx := m.server.Index()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"server":            "rawgo-mvc-lsp",
			"protocol_version":  "3.17",
			"position_encoding": "utf-16",
			"routes_indexed":    len(idx.Routes()),
			"ops_indexed":       len(idx.Operations()),
			"live_components":   len(idx.LiveComponents()),
		})
	})

	m.app.Router.Post("/api/lsp/analyze", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name    string `json:"name"`
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		diags := m.AnalyzeTemplate(r.Context(), req.Name, req.Content)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"name":        req.Name,
			"diagnostics": diags,
		})
	})
}
