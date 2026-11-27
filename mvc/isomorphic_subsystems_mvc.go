package mvc

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/highlight"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/push"
	"github.com/ericsonweah/rawgo/primitives/pwa"
	"github.com/ericsonweah/rawgo/primitives/sdspa"
	"github.com/ericsonweah/rawgo/primitives/validation"
	"github.com/ericsonweah/rawgo/primitives/view"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func registerIsomorphicSubsystemsTemplateFuncs(funcs template.FuncMap, appRef **App) {
	funcs["rawgoLiveControlPlaneRoot"] = func(componentID string, revision int64, state map[string]any, formsAttrJSON, innerHTML string) (template.HTML, error) {
		out, err := live.RenderControlPlaneRoot(componentID, revision, state, formsAttrJSON, innerHTML)
		return template.HTML(out), err
	}
	funcs["rawgoDocsCode"] = func(source, lang, theme, title string) template.HTML {
		return template.HTML(highlight.RenderDocsCodeElement(source, highlight.DocsCodeOptions{
			Language:    lang,
			Theme:       theme,
			Title:       title,
			LineNumbers: true,
		}))
	}
	funcs["rawgoSdspaBootstrap"] = func(cspNonce string) (template.HTML, error) {
		if appRef == nil || *appRef == nil || (*appRef).SDSPA == nil {
			return "", nil
		}
		out, err := (*appRef).SDSPA.RenderBrowserBootstrapScript(cspNonce)
		return template.HTML(out), err
	}
}

func (app *App) configureIsomorphicSubsystems() error {
	// Register reusable MVC operations for the 4 isomorphic frontend subsystems
	app.RegisterOperation("live.control_plane.reconcile", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		return a.ExecuteLiveControlPlaneReconcile(ctx, input)
	})

	app.RegisterOperation("ws.client_manifest.export", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.ExportWSClientManifest(), nil
	})

	app.RegisterOperation("pwa.client_config.export", func(_ context.Context, a *App, input map[string]any) (any, error) {
		origin, _ := input["origin"].(string)
		ownerID, _ := input["ownerId"].(string)
		return a.ExportPwaClientConfig(origin, ownerID)
	})

	app.RegisterOperation("push.browser_payload.build", func(_ context.Context, a *App, input map[string]any) (any, error) {
		id, _ := input["id"].(string)
		title, _ := input["title"].(string)
		body, _ := input["body"].(string)
		targetURL, _ := input["url"].(string)
		origin, _ := input["origin"].(string)
		if origin == "" {
			origin = "https://localhost"
		}
		prefixes := []string{"/"}
		if rawPrefixes, ok := input["allowedPathPrefixes"].([]string); ok && len(rawPrefixes) > 0 {
			prefixes = rawPrefixes
		}
		p := push.NewBrowserNotificationPayload(id, title, body, targetURL)
		if err := p.Validate(origin, prefixes); err != nil {
			return nil, err
		}
		return p, nil
	})

	app.RegisterOperation("highlight.isomorphic_tokens", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		source, _ := input["source"].(string)
		lang, _ := input["language"].(string)
		return a.ExportIsomorphicHighlightTokens(ctx, source, lang)
	})

	app.RegisterOperation("sdspa.browser_config", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.ExportSdspaBrowserConfig(), nil
	})

	// 3. Mount HTTP endpoints for the 4 isomorphic frontend subsystems
	app.Router.Post("/api/live/control-plane", app.handleLiveControlPlaneReconcileHTTP).Name("live.control_plane")
	app.Router.Post("/api/live/control-plane/reconcile", app.handleLiveControlPlaneReconcileHTTP).Name("live.control_plane.reconcile")
	app.Router.Get("/api/ws/client-manifest", app.handleWSClientManifestHTTP).Name("ws.client_manifest")
	app.Router.Post("/api/ws/tuple-dispatch", app.handleWSTupleDispatchHTTP).Name("ws.tuple_dispatch")
	app.Router.Get("/api/pwa/client-config", app.handlePwaClientConfigHTTP).Name("pwa.client_config")
	app.Router.Post("/api/pwa/worker-message", app.handlePwaWorkerMessageHTTP).Name("pwa.worker_message")
	app.Router.Get("/api/push/vapid-public-key", app.handlePushVAPIDPublicKeyHTTP).Name("push.vapid_public_key")
	app.Router.Post("/api/push/browser-payload", app.handlePushBrowserPayloadHTTP).Name("push.browser_payload")
	app.Router.Post("/api/highlight/isomorphic-tokens", app.handleHighlightIsomorphicTokensHTTP).Name("highlight.isomorphic_tokens")
	app.Router.Get("/api/sdspa/browser-config", app.handleSdspaBrowserConfigHTTP).Name("sdspa.browser_config")

	return nil
}

// ExecuteLiveControlPlaneReconcile validates an incoming LiveFormController / LiveBrowserControlPlane
// action payload and returns a structured live.ControlPlaneComponentResponse.
func (app *App) ExecuteLiveControlPlaneReconcile(ctx context.Context, input map[string]any) (*live.ControlPlaneComponentResponse, error) {
	compID, _ := input["componentId"].(string)
	if strings.TrimSpace(compID) == "" {
		compID = "live-default"
	}
	opID, _ := input["operationId"].(string)
	formName, _ := input["formName"].(string)
	if strings.TrimSpace(formName) == "" {
		formName = "form"
	}
	var rev int64 = 1
	if rFloat, ok := input["revision"].(float64); ok && rFloat > 0 {
		rev = int64(rFloat) + 1
	} else if rInt, ok := input["revision"].(int64); ok && rInt > 0 {
		rev = rInt + 1
	}

	values, _ := input["values"].(map[string]any)
	if values == nil {
		values = map[string]any{}
	}

	// Optional rule map validation via app.ValidatorEngine
	if rawRules, ok := input["rules"].(map[string]any); ok && len(rawRules) > 0 {
		ms := validation.NewMapSchema(app.ValidatorEngine)
		for field, ruleVal := range rawRules {
			if ruleStr, ok := ruleVal.(string); ok && strings.TrimSpace(ruleStr) != "" {
				_ = ms.Field(field, field, ruleStr)
			}
		}
		res, err := ms.ValidateMap(ctx, values)
		if err != nil {
			return nil, err
		}
		if !res.Valid() {
			rawErrs := res.ToErrors()
			prefixed := make(map[string][]string, len(rawErrs))
			for k, msgs := range rawErrs {
				prefixed[formName+"."+k] = msgs
			}
			return &live.ControlPlaneComponentResponse{
				ComponentID:       compID,
				OperationID:       opID,
				Status:            "validation_failed",
				Revision:          rev,
				ComponentRevision: rev,
				Data: map[string]any{
					formName: values,
				},
				ValidationErrors: prefixed,
			}, nil
		}
	}

	return &live.ControlPlaneComponentResponse{
		ComponentID:       compID,
		OperationID:       opID,
		Status:            "acknowledged",
		Revision:          rev,
		ComponentRevision: rev,
		Data: map[string]any{
			formName: values,
		},
		Snapshot: &live.ControlPlaneSnapshot{
			TreeID:            "tree-" + compID,
			RootID:            compID,
			ComponentRevision: rev,
			StateRevision:     rev,
			Data: map[string]any{
				formName: values,
			},
		},
	}, nil
}

// ExportWSClientManifest exports the application's WebSocket route manifest for ClientWsManifest.js.
func (app *App) ExportWSClientManifest() *rawws.ClientWSManifest {
	return rawws.NewClientWSManifest([]rawws.ClientWSRouteEntry{
		{
			Name:      "system.ping",
			Direction: "client-to-server",
			Namespace: "/",
			Event:     "system:ping",
			Ack:       rawws.ClientWSAckSpec{Mode: "required", TimeoutMs: 3000},
		},
		{
			Name:      "studio.mutate",
			Direction: "client-to-server",
			Namespace: "/studio",
			Event:     "studio:mutate",
			Ack:       rawws.ClientWSAckSpec{Mode: "required", TimeoutMs: 5000},
		},
		{
			Name:      "studio.broadcast",
			Direction: "server-to-client",
			Namespace: "/studio",
			Event:     "studio:broadcast",
			Ack:       rawws.ClientWSAckSpec{Mode: "none", TimeoutMs: 5000},
		},
	})
}

// ExportPwaClientConfig exports a validated pwa.PwaClientConfig for frontend/pwa/PwaClient.js.
func (app *App) ExportPwaClientConfig(origin, ownerID string) (*pwa.PwaClientConfig, error) {
	if app.PWA == nil {
		return nil, fmt.Errorf("mvc: PWA engine is not configured")
	}
	return app.PWA.ExportPwaClientConfig(origin, ownerID)
}

// ExportIsomorphicHighlightTokens tokenizes source via app.Highlighter and exports a source-conserving
// highlight.IsomorphicTokenEnvelope for frontend/highlighter/core/TokenContract.js.
func (app *App) ExportIsomorphicHighlightTokens(ctx context.Context, source, lang string) (*highlight.IsomorphicTokenEnvelope, error) {
	h := app.Highlighter
	if h == nil {
		h = highlight.NewHighlighter(nil)
	}
	res, err := h.Tokenize(ctx, source, highlight.Options{Language: lang})
	if err != nil {
		return nil, err
	}
	env := res.ExportIsomorphicTokens()
	return &env, nil
}

// ExportSdspaBrowserConfig exports the SdspaBrowserConfig for frontend/sdspa/index.js.
func (app *App) ExportSdspaBrowserConfig(outlets ...string) sdspa.SdspaBrowserConfig {
	if app.SDSPA == nil {
		return sdspa.SdspaBrowserConfig{
			Endpoint:      "/_sdspa",
			Version:       "v1",
			DefaultLayout: "default",
			Outlets:       []string{"main"},
		}
	}
	return app.SDSPA.ExportBrowserConfig(outlets...)
}

func (app *App) handleLiveControlPlaneReconcileHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 512*1024)).Decode(&body); err != nil {
		http.Error(w, `{"error":"invalid JSON"}`, http.StatusBadRequest)
		return
	}
	resp, err := app.ExecuteLiveControlPlaneReconcile(r.Context(), body)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusUnprocessableEntity)
		return
	}
	status := http.StatusOK
	if resp.Status == "validation_failed" {
		status = http.StatusUnprocessableEntity
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

func (app *App) handleWSClientManifestHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(app.ExportWSClientManifest())
}

func (app *App) handleWSTupleDispatchHTTP(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 256*1024))
	if err != nil {
		http.Error(w, `{"error":"read error"}`, http.StatusBadRequest)
		return
	}
	tuple, err := rawws.DecodeRawSocketTuple(raw)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	var payload any
	if len(tuple.Data) > 0 {
		_ = json.Unmarshal(tuple.Data, &payload)
	}
	replyData := map[string]any{
		"ok":       true,
		"event":    tuple.Event,
		"received": payload,
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if tuple.AckID != "" {
		ackBytes, _ := rawws.EncodeRawSocketAckLegacy(tuple.AckID, replyData)
		_, _ = w.Write(ackBytes)
		return
	}
	outBytes, _ := rawws.EncodeRawSocketTuple(tuple.Event+":reply", replyData, "")
	_, _ = w.Write(outBytes)
}

func (app *App) handlePwaClientConfigHTTP(w http.ResponseWriter, r *http.Request) {
	origin := strings.TrimSpace(r.URL.Query().Get("origin"))
	if origin == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		host := r.Host
		if host == "" {
			host = "127.0.0.1:8080"
		}
		origin = scheme + "://" + host
	}
	ownerID := strings.TrimSpace(r.URL.Query().Get("ownerId"))
	cfg, err := app.ExportPwaClientConfig(origin, ownerID)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(cfg)
}

func (app *App) handlePwaWorkerMessageHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Origin  string               `json:"origin"`
		OwnerID string               `json:"ownerId"`
		Message pwa.PwaWorkerMessage `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid JSON"}`, http.StatusBadRequest)
		return
	}
	cfg, err := app.ExportPwaClientConfig(req.Origin, req.OwnerID)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusInternalServerError)
		return
	}
	reply, err := pwa.BuildPwaWorkerReply(cfg, req.Message, map[string]any{
		"operation": req.Message.Operation,
		"status":    "healthy",
	})
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(reply)
}

func (app *App) handlePushVAPIDPublicKeyHTTP(w http.ResponseWriter, _ *http.Request) {
	if app.PushKeyRing == nil || app.PushKeyRing.Primary() == nil {
		http.Error(w, `{"error":"push keyring not configured"}`, http.StatusServiceUnavailable)
		return
	}
	active := app.PushKeyRing.Primary()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"keyId":              active.KeyID(),
		"publicKeyBase64Url": active.PublicKeyBase64URL(),
		"uncompressedHex":    hex.EncodeToString(active.UncompressedPublicKeyBytes()),
	})
}

func (app *App) handlePushBrowserPayloadHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID                  string   `json:"id"`
		Title               string   `json:"title"`
		Body                string   `json:"body"`
		URL                 string   `json:"url"`
		Origin              string   `json:"origin"`
		AllowedPathPrefixes []string `json:"allowedPathPrefixes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid JSON"}`, http.StatusBadRequest)
		return
	}
	if req.Origin == "" {
		req.Origin = "https://localhost"
	}
	if len(req.AllowedPathPrefixes) == 0 {
		req.AllowedPathPrefixes = []string{"/"}
	}
	p := push.NewBrowserNotificationPayload(req.ID, req.Title, req.Body, req.URL)
	if err := p.Validate(req.Origin, req.AllowedPathPrefixes); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusUnprocessableEntity)
		return
	}
	flat, err := p.MarshalFlatJSON()
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(flat)
}

func (app *App) handleHighlightIsomorphicTokensHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source   string `json:"source"`
		Language string `json:"language"`
		Theme    string `json:"theme"`
		Title    string `json:"title"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 512*1024)).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid JSON"}`, http.StatusBadRequest)
		return
	}
	env, err := app.ExportIsomorphicHighlightTokens(r.Context(), req.Source, req.Language)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusUnprocessableEntity)
		return
	}
	docsHTML := highlight.RenderDocsCodeElement(req.Source, highlight.DocsCodeOptions{
		Language:    env.Language,
		Theme:       req.Theme,
		Title:       req.Title,
		LineNumbers: true,
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"envelope":     env,
		"docsCodeHtml": docsHTML,
	})
}

func (app *App) handleSdspaBrowserConfigHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(app.ExportSdspaBrowserConfig())
}

// BuildBrowserViewArtifact delegates to app.Views.BuildBrowserViewArtifact to construct a browser-safe
// BrowserViewArtifact from the canonical view source tree with filtered hydration state and SHA-256 revision metadata.
func (app *App) BuildBrowserViewArtifact(viewName string, state any, allowedKeys ...string) (*view.BrowserViewArtifact, error) {
	if app == nil || app.Views == nil {
		return nil, fmt.Errorf("mvc: view engine is not configured")
	}
	return app.Views.BuildBrowserViewArtifact(viewName, state, allowedKeys...)
}

// RenderIsomorphicViewScripts renders the HTML-safe <script type="application/json"> artifact block for
// client-side hydration and browser rendering via @rawgo/reactive / @rawgo/frontend/view/universal.
func (app *App) RenderIsomorphicViewScripts(id, viewName string, state any, allowedKeys ...string) (template.HTML, error) {
	art, err := app.BuildBrowserViewArtifact(viewName, state, allowedKeys...)
	if err != nil {
		return "", err
	}
	return view.RenderBrowserViewArtifactScript(id, art)
}
