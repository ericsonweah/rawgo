package mvc

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

// WasmEngine integrates the standalone primitives/wasm WebAssembly bytecode runtime
// into RawGo MVC with hot-swappable HTTP middleware, CDC Outbox webhook transformation,
// Complex Event Processing (CEP) UDF evaluation, and multiprotocol management.
type WasmEngine struct {
	app            *App
	Runtime        *wasm.Runtime
	DefaultSandbox wasm.SandboxConfig
}

func (app *App) configureWasmIntegration() error {
	rt := wasm.NewRuntime()
	rt.SetHTTPFetcher(func(ctx context.Context, urlStr string) (int, []byte, error) {
		client := app.SSRFSafeClient
		if client == nil {
			client = &http.Client{Timeout: 5 * time.Second}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
		if err != nil {
			return 0, nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		if err != nil {
			return resp.StatusCode, nil, err
		}
		return resp.StatusCode, body, nil
	})

	eng := &WasmEngine{
		app:            app,
		Runtime:        rt,
		DefaultSandbox: wasm.DefaultSandboxConfig(),
	}
	app.Wasm = eng
	app.registerWasmRoutes()
	return nil
}

// Deploy compiles and hot-swaps a WebAssembly binary plugin by name.
func (we *WasmEngine) Deploy(name string, bytecode []byte) (wasm.PluginInfo, error) {
	if we == nil || we.Runtime == nil {
		return wasm.PluginInfo{}, errors.New("mvc: wasm engine is not initialized")
	}
	info, err := we.Runtime.Deploy(wasm.PluginSpec{
		Name:      name,
		Kind:      wasm.PluginEdgeFunction,
		WasmBytes: bytecode,
		Sandbox:   we.DefaultSandbox,
	})
	if err != nil {
		return wasm.PluginInfo{}, err
	}
	if we.app != nil && we.app.Live != nil {
		_, _ = we.app.PublishLiveEnvelope(context.Background(), "wasm:plugins", "wasm.plugin.deployed", info.Name, info)
	}
	return info, nil
}

// Invoke calls an exported Wasm function on a named plugin.
func (we *WasmEngine) Invoke(ctx context.Context, pluginName, exportName string, args ...uint64) (wasm.ExecutionResult, error) {
	if we == nil || we.Runtime == nil {
		return wasm.ExecutionResult{}, errors.New("mvc: wasm engine is not initialized")
	}
	res, err := we.Runtime.Invoke(ctx, pluginName, exportName, args...)
	we.forwardLogs(pluginName, res)
	return res, err
}

// InvokeWithPayload writes payload into linear memory, executes exportName(ptr, len),
// and returns the ExecutionResult.
func (we *WasmEngine) InvokeWithPayload(ctx context.Context, pluginName, exportName string, input []byte) (wasm.ExecutionResult, error) {
	if we == nil || we.Runtime == nil {
		return wasm.ExecutionResult{}, errors.New("mvc: wasm engine is not initialized")
	}
	res, err := we.Runtime.InvokeWithBytes(ctx, pluginName, exportName, input)
	we.forwardLogs(pluginName, res)
	return res, err
}

func (we *WasmEngine) forwardLogs(pluginName string, res wasm.ExecutionResult) {
	if we == nil || we.app == nil || len(res.Logs) == 0 {
		return
	}
	for _, msg := range res.Logs {
		if we.app.StructuredLogger != nil {
			we.app.StructuredLogger.Info("wasm.host.log", "plugin", pluginName, "message", msg)
		}
	}
}

// Middleware returns a hot-swappable HTTP middleware powered by a named Wasm plugin.
// The Wasm export receives `(ptr, len)` of the request path and if it returns
// an HTTP status code >= 400 (e.g. 401, 403, 429), the request is rejected with that status;
// otherwise the request proceeds with `X-RawGo-Wasm-Plugin` and `X-RawGo-Wasm-Fuel` headers attached.
func (we *WasmEngine) Middleware(pluginName, exportName string) func(http.Handler) http.Handler {
	if strings.TrimSpace(exportName) == "" {
		exportName = "middleware_check"
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if we == nil || we.Runtime == nil {
				next.ServeHTTP(w, r)
				return
			}
			res, err := we.InvokeWithPayload(r.Context(), pluginName, exportName, []byte(r.URL.Path))
			if err != nil {
				http.Error(w, "wasm middleware error: "+err.Error(), http.StatusInternalServerError)
				return
			}
			var retCode uint32 = 200
			if len(res.Results) > 0 {
				retCode = uint32(res.Results[0])
			}
			w.Header().Set("X-RawGo-Wasm-Plugin", pluginName)
			w.Header().Set("X-RawGo-Wasm-Fuel", fmt.Sprintf("%d", res.FuelConsumed))
			if retCode >= 400 && retCode < 600 {
				http.Error(w, fmt.Sprintf("blocked by wasm plugin %s (status %d)", pluginName, retCode), int(retCode))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// TransformWebhookPayload runs a sandboxed Wasm plugin over a webhook payload buffer.
func (we *WasmEngine) TransformWebhookPayload(ctx context.Context, pluginName, exportName string, payload []byte) (wasm.ExecutionResult, error) {
	if strings.TrimSpace(exportName) == "" {
		exportName = "transform"
	}
	return we.InvokeWithPayload(ctx, pluginName, exportName, payload)
}

// EvalCEPUDF evaluates a sandboxed Wasm User-Defined Function (UDF) for Complex Event Processing streams.
func (we *WasmEngine) EvalCEPUDF(ctx context.Context, pluginName, exportName string, args ...int64) (int64, wasm.ExecutionResult, error) {
	if strings.TrimSpace(exportName) == "" {
		exportName = "udf"
	}
	uargs := make([]uint64, len(args))
	for i, a := range args {
		uargs[i] = uint64(uint32(a))
	}
	res, err := we.Invoke(ctx, pluginName, exportName, uargs...)
	if err != nil {
		return 0, res, err
	}
	if len(res.Results) == 0 {
		return 0, res, nil
	}
	return int64(int32(uint32(res.Results[0]))), res, nil
}

func decodeWasmBytecodeInput(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("wasm: empty bytecode string")
	}
	if b, err := base64.StdEncoding.DecodeString(raw); err == nil && len(b) >= 8 && b[0] == 0x00 && b[1] == 0x61 {
		return b, nil
	}
	if b, err := hex.DecodeString(raw); err == nil && len(b) >= 8 && b[0] == 0x00 && b[1] == 0x61 {
		return b, nil
	}
	return base64.StdEncoding.DecodeString(raw)
}

func (app *App) registerWasmRoutes() {
	if app.Router == nil || app.Wasm == nil {
		return
	}

	handleList := func(w http.ResponseWriter, r *http.Request) {
		plugins := app.Wasm.Runtime.ListPlugins()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"count":   len(plugins),
			"plugins": plugins,
		})
	}

	handleDeploy := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name     string `json:"name"`
			Bytecode string `json:"bytecode"` // base64 or hex encoded .wasm
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		bc, err := decodeWasmBytecodeInput(req.Bytecode)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid bytecode encoding: " + err.Error()})
			return
		}
		meta, err := app.Wasm.Deploy(req.Name, bc)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"plugin": meta,
		})
	}

	handleInvoke := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Plugin  string   `json:"plugin"`
			Export  string   `json:"export"`
			Args    []uint64 `json:"args"`
			Payload string   `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if req.Payload != "" {
			res, err := app.Wasm.InvokeWithPayload(r.Context(), req.Plugin, req.Export, []byte(req.Payload))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "result": res})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":      true,
				"plugin":  req.Plugin,
				"export":  req.Export,
				"results": res.Results,
				"stdout":  res.Stdout,
				"logs":    res.Logs,
				"result":  res,
			})
			return
		}
		res, err := app.Wasm.Invoke(r.Context(), req.Plugin, req.Export, req.Args...)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "result": res})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"plugin":  req.Plugin,
			"export":  req.Export,
			"results": res.Results,
			"result":  res,
		})
	}

	handleCEPUDF := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Plugin string  `json:"plugin"`
			Export string  `json:"export"`
			Args   []int64 `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		val, res, err := app.Wasm.EvalCEPUDF(r.Context(), req.Plugin, req.Export, req.Args...)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"result":    val,
			"execution": res,
		})
	}

	app.Router.Get("/api/wasm/plugins", handleList)
	app.Router.Get("/_rawgo/wasm/plugins", handleList)
	app.Router.Post("/api/wasm/deploy", handleDeploy)
	app.Router.Post("/_rawgo/wasm/deploy", handleDeploy)
	app.Router.Post("/api/wasm/invoke", handleInvoke)
	app.Router.Post("/_rawgo/wasm/invoke", handleInvoke)
	app.Router.Post("/api/wasm/cep-udf", handleCEPUDF)
	app.Router.Post("/_rawgo/wasm/cep-udf", handleCEPUDF)

	app.RegisterOperation("wasm.list", func(ctx context.Context, a *App, req map[string]any) (any, error) {
		plugins := a.Wasm.Runtime.ListPlugins()
		return map[string]any{"ok": true, "count": len(plugins), "plugins": plugins}, nil
	})
	app.RegisterOperation("wasm.deploy", func(ctx context.Context, a *App, req map[string]any) (any, error) {
		name, _ := req["name"].(string)
		bcStr, _ := req["bytecode"].(string)
		bc, err := decodeWasmBytecodeInput(bcStr)
		if err != nil {
			return nil, err
		}
		meta, err := a.Wasm.Deploy(name, bc)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "plugin": meta}, nil
	})
	app.RegisterOperation("wasm.invoke", func(ctx context.Context, a *App, req map[string]any) (any, error) {
		plugin, _ := req["plugin"].(string)
		exportName, _ := req["export"].(string)
		var args []uint64
		if rawArgs, ok := req["args"].([]any); ok {
			for _, v := range rawArgs {
				switch n := v.(type) {
				case float64:
					args = append(args, uint64(n))
				case int:
					args = append(args, uint64(n))
				case int64:
					args = append(args, uint64(n))
				}
			}
		}
		res, err := a.Wasm.Invoke(ctx, plugin, exportName, args...)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "results": res.Results, "execution": res}, nil
	})

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("wasm.list", func(c *rawunified.WSContext) error {
			plugins := app.Wasm.Runtime.ListPlugins()
			return c.Reply(200, map[string]any{"ok": true, "count": len(plugins), "plugins": plugins})
		})
		app.UnifiedServer.TCP().Route("WASM.LIST", func(c *rawunified.TCPContext) error {
			plugins := app.Wasm.Runtime.ListPlugins()
			return c.ReplyJSON(200, map[string]any{"ok": true, "count": len(plugins), "plugins": plugins})
		})
		app.UnifiedServer.UDP().Route("WASM.LIST", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			plugins := app.Wasm.Runtime.ListPlugins()
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "count": len(plugins), "plugins": plugins})
		})
	}
}
