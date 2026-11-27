package graphql

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// HandlerConfig configures the GraphQL HTTP Handler.
type HandlerConfig struct {
	Schema           *Schema
	EnablePlayground bool
	MaxBodyBytes     int64
}

// Handler implements http.Handler for serving GraphQL queries, mutations, and an interactive Playground UI.
type Handler struct {
	schema           *Schema
	enablePlayground bool
	maxBodyBytes     int64
}

// NewHandler constructs a new GraphQL HTTP Handler.
func NewHandler(cfg HandlerConfig) *Handler {
	maxBytes := cfg.MaxBodyBytes
	if maxBytes <= 0 {
		maxBytes = 2 << 20 // 2 MiB default
	}
	return &Handler{
		schema:           cfg.Schema,
		enablePlayground: cfg.EnablePlayground,
		maxBodyBytes:     maxBytes,
	}
}

// ServeHTTP handles HTTP GET and POST requests per the GraphQL over HTTP specification.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.schema == nil {
		writeJSONResponse(w, http.StatusInternalServerError, Response{
			Errors: []GraphQLError{{Message: "graphql handler schema is not configured"}},
		})
		return
	}

	var req Request
	switch r.Method {
	case http.MethodGet:
		q := strings.TrimSpace(r.URL.Query().Get("query"))
		if q == "" {
			if h.enablePlayground && strings.Contains(r.Header.Get("Accept"), "text/html") {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(playgroundHTML))
				return
			}
			writeJSONResponse(w, http.StatusBadRequest, Response{
				Errors: []GraphQLError{{Message: "missing query parameter"}},
			})
			return
		}
		req.Query = q
		req.OperationName = strings.TrimSpace(r.URL.Query().Get("operationName"))
		if rawVars := strings.TrimSpace(r.URL.Query().Get("variables")); rawVars != "" {
			var vars map[string]any
			if err := json.Unmarshal([]byte(rawVars), &vars); err != nil {
				writeJSONResponse(w, http.StatusBadRequest, Response{
					Errors: []GraphQLError{{Message: "invalid variables JSON in query parameter"}},
				})
				return
			}
			req.Variables = vars
		}
		// Per GraphQL over HTTP specification: GET requests MUST only execute read-only query operations!
		if doc, err := Parse(req.Query); err == nil {
			if op, gErr := selectOperation(doc, req.OperationName); gErr == nil && op.Operation != OperationQuery {
				writeJSONResponse(w, http.StatusMethodNotAllowed, Response{
					Errors: []GraphQLError{{Message: "only query operations are allowed over HTTP GET"}},
				})
				return
			}
		}

	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, h.maxBodyBytes))
		if err != nil {
			writeJSONResponse(w, http.StatusBadRequest, Response{
				Errors: []GraphQLError{{Message: "failed to read request body"}},
			})
			return
		}
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.HasPrefix(ct, "application/graphql") {
			req.Query = string(body)
		} else {
			if err := json.Unmarshal(body, &req); err != nil {
				writeJSONResponse(w, http.StatusBadRequest, Response{
					Errors: []GraphQLError{{Message: "invalid GraphQL JSON request body"}},
				})
				return
			}
		}

	default:
		w.Header().Set("Allow", "GET, POST")
		writeJSONResponse(w, http.StatusMethodNotAllowed, Response{
			Errors: []GraphQLError{{Message: "method not allowed"}},
		})
		return
	}

	resp := h.schema.Execute(r.Context(), req)
	writeJSONResponse(w, http.StatusOK, resp)
}

func writeJSONResponse(w http.ResponseWriter, status int, resp Response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

const playgroundHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>RawGo GraphQL Playground</title>
<style>
  body { margin: 0; font-family: system-ui, -apple-system, sans-serif; background: #0f172a; color: #f8fafc; display: flex; flex-direction: column; height: 100vh; }
  header { padding: 12px 20px; background: #1e293b; border-bottom: 1px solid #334155; display: flex; align-items: center; justify-content: space-between; }
  main { flex: 1; display: grid; grid-template-columns: 1fr 1fr; gap: 12px; padding: 12px; }
  textarea, pre { width: 100%; height: 100%; box-sizing: border-box; background: #1e293b; color: #e2e8f0; border: 1px solid #334155; border-radius: 8px; padding: 12px; font-family: ui-monospace, monospace; font-size: 13px; margin: 0; overflow: auto; }
  button { background: #3b82f6; color: white; border: none; border-radius: 6px; padding: 8px 16px; font-weight: 600; cursor: pointer; }
</style>
</head>
<body>
<header>
  <strong>RawGo Zero-Dependency GraphQL Playground</strong>
  <button id="runBtn" type="button">Execute (Ctrl+Enter)</button>
</header>
<main>
  <textarea id="queryInput">{ __schema { queryType { name } types { name kind } } }</textarea>
  <pre id="resultOutput">// Click Execute to run your GraphQL query</pre>
</main>
<script>
const runBtn = document.getElementById('runBtn');
const queryInput = document.getElementById('queryInput');
const resultOutput = document.getElementById('resultOutput');
async function executeQuery() {
  const res = await fetch(window.location.pathname, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ query: queryInput.value })
  });
  const data = await res.json();
  resultOutput.textContent = JSON.stringify(data, null, 2);
}
runBtn.addEventListener('click', executeQuery);
</script>
</body>
</html>`
