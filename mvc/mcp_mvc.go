package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/mcp"
)

// MCPManager integrates github.com/ericsonweah/rawgo/primitives/mcp into mvc.App, exposing a Streamable
// HTTP + SSE Model Context Protocol server at /_mcp and bridging registered MVC business
// operations, routes, and redacted config snapshots as native MCP tools and resources.
type MCPManager struct {
	app     *App
	server  *mcp.Server
	handler *mcp.HTTPHandler
}

func (app *App) configureMCPIntegration() error {
	srv := mcp.NewServer(mcp.ServerConfig{
		Name:         app.Config.String("APP_NAME", "rawgo-mvc-mcp"),
		Version:      "0.1.0",
		Instructions: "RawGo MVC Model Context Protocol server exposing registered operations and system resources.",
	})

	// Built-in resource: live MVC route table
	_ = srv.RegisterResource(mcp.Resource{
		URI:         "rawgo://mvc/routes",
		Name:        "MVC Route Table",
		Description: "Registered HTTP routes on this RawGo MVC App",
		MIMEType:    "application/json",
	}, func(_ context.Context, _ *mcp.CallContext, _ string) ([]mcp.ResourceContents, error) {
		var routes []map[string]string
		if app.Router != nil {
			for _, rt := range app.Router.Routes() {
				routes = append(routes, map[string]string{
					"method":  rt.Method,
					"pattern": rt.Pattern,
					"name":    rt.Name,
				})
			}
		}
		b, _ := json.Marshal(routes)
		return []mcp.ResourceContents{{
			URI:      "rawgo://mvc/routes",
			MIMEType: "application/json",
			Text:     string(b),
		}}, nil
	})

	// Built-in resource: redacted configuration snapshot
	_ = srv.RegisterResource(mcp.Resource{
		URI:         "rawgo://mvc/config",
		Name:        "Redacted MVC Configuration",
		Description: "Sensitive-redacted configuration snapshot",
		MIMEType:    "application/json",
	}, func(_ context.Context, _ *mcp.CallContext, _ string) ([]mcp.ResourceContents, error) {
		b, _ := json.Marshal(app.Config.RedactedSnapshot())
		return []mcp.ResourceContents{{
			URI:      "rawgo://mvc/config",
			MIMEType: "application/json",
			Text:     string(b),
		}}, nil
	})

	// Built-in tool: execute any registered MVC OperationFunc by name
	_ = srv.RegisterTool(mcp.Tool{
		Name:        "mvc.execute_operation",
		Description: "Executes a registered RawGo MVC business operation by name",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"operation": {Type: "string", Description: "Registered MVC operation name"},
				"input":     {Type: "object", Description: "Operation input map"},
			},
			Required: []string{"operation"},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		opName, _ := args["operation"].(string)
		inMap, _ := args["input"].(map[string]any)
		if inMap == nil {
			inMap = map[string]any{}
		}
		res, err := app.ExecuteOperation(ctx, opName, inMap)
		if err != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{mcp.TextContent{Text: err.Error()}},
			}, nil
		}
		raw, _ := json.Marshal(res)
		return mcp.NewTextResult(string(raw)), nil
	})

	httpHandler := mcp.NewHTTPHandler(srv, mcp.HTTPConfig{})
	mgr := &MCPManager{
		app:     app,
		server:  srv,
		handler: httpHandler,
	}
	app.MCP = mgr
	mgr.registerRoutes()
	return nil
}

// Server returns the underlying *mcp.Server.
func (m *MCPManager) Server() *mcp.Server {
	return m.server
}

// HTTPHandler returns the Streamable HTTP + SSE *mcp.HTTPHandler.
func (m *MCPManager) HTTPHandler() *mcp.HTTPHandler {
	return m.handler
}

// ExposeOperationAsTool registers a named MVC OperationFunc as a dedicated first-class MCP tool.
func (m *MCPManager) ExposeOperationAsTool(opName, description string) error {
	clean := strings.TrimSpace(opName)
	if description == "" {
		description = fmt.Sprintf("Executes RawGo MVC operation %q", clean)
	}
	return m.server.RegisterTool(mcp.Tool{
		Name:        clean,
		Description: description,
		InputSchema: &mcp.Schema{Type: "object"},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		if args == nil {
			args = map[string]any{}
		}
		res, err := m.app.ExecuteOperation(ctx, clean, args)
		if err != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{mcp.TextContent{Text: err.Error()}},
			}, nil
		}
		raw, _ := json.Marshal(res)
		return mcp.NewTextResult(string(raw)), nil
	})
}

// Close closes active MCP HTTP/SSE sessions.
func (m *MCPManager) Close() error {
	if m == nil || m.handler == nil {
		return nil
	}
	return m.handler.Close()
}

func (m *MCPManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}
	m.app.Router.Mount("/_mcp", m.handler)
	m.app.Router.Get("/_rawgo/mcp/status", func(w http.ResponseWriter, _ *http.Request) {
		m.app.operationsMu.RLock()
		ops := make([]string, 0, len(m.app.operations))
		for k := range m.app.operations {
			ops = append(ops, k)
		}
		m.app.operationsMu.RUnlock()
		sort.Strings(ops)

		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"protocol_versions": []string{mcp.LatestProtocolVersion, mcp.ProtocolVersion20241105},
			"endpoint":          "/_mcp",
			"mvc_operations":    ops,
		})
	})
}
