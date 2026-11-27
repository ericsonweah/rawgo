package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/editor"
)

func (app *App) configureEditorIntegration(cfg *editor.ServerConfig) error {
	reg := editor.NewExtensionRegistry()
	var store editor.DocumentStore
	if cfg != nil && cfg.Store != nil {
		store = cfg.Store
	} else if strings.TrimSpace(app.DataDir) != "" {
		fs, err := editor.NewFileStore(filepath.Join(app.DataDir, "editor_documents"), 2*1024*1024)
		if err != nil {
			return err
		}
		store = fs
	} else {
		store = editor.NewMemoryStore(2 * 1024 * 1024)
	}

	prefix := "/api/editor"
	var maxBytes int64 = 2 * 1024 * 1024
	var authFn func(r *http.Request, action, documentID string) error
	var csrfFn func(r *http.Request) error
	if cfg != nil {
		if strings.TrimSpace(cfg.Prefix) != "" {
			prefix = cfg.Prefix
		}
		if cfg.Registry != nil {
			reg = cfg.Registry
		}
		if cfg.MaxRequestBytes > 0 {
			maxBytes = cfg.MaxRequestBytes
		}
		authFn = cfg.Authorizer
		csrfFn = cfg.CSRFValidator
	}

	srv := editor.NewServer(editor.ServerConfig{
		Prefix:          prefix,
		Store:           store,
		Registry:        reg,
		MaxRequestBytes: maxBytes,
		Authorizer:      authFn,
		CSRFValidator:   csrfFn,
	})

	app.EditorServer = srv
	app.EditorStore = store
	app.EditorRegistry = reg

	// Mount editor endpoints onto the MVC router under /api/editor
	if app.Router != nil {
		app.Router.Get(prefix+"/assets/rawgo-editor.js", srv.ServeHTTP)
		app.Router.Get(prefix+"/assets/rawgo-editor.css", srv.ServeHTTP)
		app.Router.Get(prefix+"/completions", srv.ServeHTTP)
		app.Router.Get(prefix+"/definitions", srv.ServeHTTP)
		app.Router.Get(prefix+"/definitions/{id}", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Post(prefix+"/preview", srv.ServeHTTP)
		app.Router.Post(prefix+"/sanitize", srv.ServeHTTP)
		app.Router.Get(prefix+"/documents", srv.ServeHTTP)
		app.Router.Get(prefix+"/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Get(prefix+"/documents/{id}/history", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Post(prefix+"/documents/{id}/ops", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Put(prefix+"/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Post(prefix+"/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Delete(prefix+"/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Get(prefix+"/{id}", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Put(prefix+"/{id}", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Post(prefix+"/{id}", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Delete(prefix+"/{id}", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
		app.Router.Post(prefix+"/{id}/ops", func(w http.ResponseWriter, r *http.Request) {
			srv.ServeHTTP(w, r)
		})
	}

	// Register reusable MVC business operations for HTTP controllers, CLI commands, and queue jobs
	app.RegisterOperation("editor.document.save", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		id, _ := input["id"].(string)
		title, _ := input["title"].(string)
		modeStr, _ := input["mode"].(string)
		lang, _ := input["language"].(string)
		content, _ := input["content"].(string)
		actor, _ := input["actor_id"].(string)
		var baseRev int64
		switch v := input["base_revision"].(type) {
		case int:
			baseRev = int64(v)
		case int64:
			baseRev = v
		case float64:
			baseRev = int64(v)
		}
		force, _ := input["force_overwrite"].(bool)
		return a.EditorStore.Save(ctx, editor.SaveRequest{
			ID:             id,
			Title:          title,
			Mode:           editor.Mode(modeStr),
			Language:       lang,
			Content:        content,
			BaseRevision:   baseRev,
			ForceOverwrite: force,
			ActorID:        actor,
		})
	})

	app.RegisterOperation("editor.document.load", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		id, _ := input["id"].(string)
		return a.EditorStore.Load(ctx, id)
	})

	app.RegisterOperation("editor.markdown.render", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		content, _ := input["content"].(string)
		return editor.RenderMarkdown(content), nil
	})

	app.RegisterOperation("editor.html.sanitize", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		rawHTML, _ := input["html"].(string)
		return editor.SanitizeHTML(rawHTML)
	})

	app.RegisterOperation("editor.document.apply_op", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		docID, _ := input["id"].(string)
		if docID == "" {
			docID, _ = input["documentId"].(string)
		}
		raw, err := json.Marshal(input["operation"])
		if err != nil {
			return nil, err
		}
		var op editor.BlockOperation
		if err := json.Unmarshal(raw, &op); err != nil {
			return nil, err
		}
		return editor.ApplyBlockOperation(ctx, a.EditorStore, docID, op)
	})

	app.RegisterOperation("editor.definition.get", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		defID, _ := input["id"].(string)
		defs := editor.DefaultDefinitions()
		if defID == "" {
			return defs, nil
		}
		def, ok := defs[defID]
		if !ok {
			return nil, errors.New("editor definition not found")
		}
		return def, nil
	})

	return nil
}

// RenderEditorWidget renders a progressively enhanced <textarea> form widget configured for this MVC App.
func (app *App) RenderEditorWidget(cfg editor.TextareaWidgetConfig) string {
	if cfg.Endpoint == "" && cfg.DocumentID != "" && app.EditorServer != nil {
		cfg.Endpoint = app.EditorServer.Prefix() + "/documents/" + cfg.DocumentID
	}
	return editor.RenderTextareaWidget(cfg)
}
