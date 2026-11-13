// Command isomorphic-studio is RawGo's flagship full-stack isomorphic reference
// application demonstrating:
//   - Shared Backend & Frontend Universal Views (UniversalViewDescriptor + UniversalViewRuntime.js with SHA-256 state verification)
//   - Bundler-free ES Module Import Maps (/reactive/* and /_frontend/*) under strict CSP
//   - Shared Isomorphic Validation Schemas (primitives/validation <-> SchemaValidator.js & LiveFormController.js)
//   - Embeddable Browser & Server Editing Studio (primitives/editor <-> RawGoEditor & Studio block operations)
//   - Universal Event Fabric v3 (primitives/event <-> BrowserEventFabric.js & WebEventCrypto.js HMAC-SHA256)
//   - Unified SQL + NoSQL Isomorphic Persistence (store ACID WAL + database/sql + rawmongo BSON collections)
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/validation"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// ArticleProposalInput defines a single authoritative Go validation contract that is
// compiled once on the server and exported isomorphically to SchemaValidator.js and HTML5 attributes.
type ArticleProposalInput struct {
	Title       string `json:"title" validate:"required,min=4,max=80"`
	Slug        string `json:"slug" validate:"required,slug,min=3,max=48"`
	AuthorEmail string `json:"authorEmail" validate:"required,email"`
	Category    string `json:"category" validate:"required,oneof=architecture|primitives|frontend|persistence"`
	Priority    int    `json:"priority" validate:"required,between=1..5"`
	Backend     string `json:"backend"`
}

// StudioApp wraps an mvc.App configured for the Isomorphic Studio showcase.
type StudioApp struct {
	App            *mvc.App
	ProposalSchema *validation.IsomorphicSchema

	mu             sync.RWMutex
	receivedEvents []event.Event
}

// NewStudioApp constructs and seeds a complete Isomorphic Studio application instance.
func NewStudioApp(ctx context.Context, dataDir string, mongoURI string) (*StudioApp, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-isomorphic-studio")
	cfg.Set("APP_SECRET", "rawgo-isomorphic-studio-secret-key-32-bytes")
	if strings.TrimSpace(mongoURI) != "" {
		cfg.Set("MONGO_URI", strings.TrimSpace(mongoURI))
	}

	app, err := mvc.New(mvc.Options{
		Config:        cfg,
		DataDir:       dataDir,
		MongoDatabase: "studio_db",
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			if userID == "" {
				userID = "architect-studio"
			}
			return &security.Principal{
				ID:    userID,
				Roles: []string{"editor", "admin"},
				Attributes: map[string]string{
					"tenant_id": "default",
				},
			}, nil
		},
	})
	if err != nil {
		return nil, err
	}

	// Seed initial server-authoritative Live WorkspaceDocument in app.LiveStore
	if err := app.LiveStore.SeedDocument(ctx, live.WorkspaceDocument{
		ID:       "studio-doc-1",
		TenantID: "default",
		OwnerID:  "architect-studio",
		Title:    "Live Sovereign Runbook",
		Summary:  "Initial server-authoritative summary rendered by rawgo-view Blade.",
		Status:   "draft",
		Severity: "medium",
		Notes:    "Initial scratch note",
	}); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("seed live workspace document: %w", err)
	}

	isoSchema, err := app.ExportStructValidationSchema(ArticleProposalInput{})
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("export validation schema: %w", err)
	}

	studio := &StudioApp{
		App:            app,
		ProposalSchema: isoSchema,
	}

	// Subscribe to browser-originated UniversalEventEnvelope v3 events and Live commits on Go app.Events
	app.Events.Subscribe("studio.**", func(_ context.Context, ev event.Event) error {
		studio.mu.Lock()
		studio.receivedEvents = append(studio.receivedEvents, ev)
		studio.mu.Unlock()
		return nil
	})
	app.Events.Subscribe("live.document.committed", func(_ context.Context, ev event.Event) error {
		studio.mu.Lock()
		studio.receivedEvents = append(studio.receivedEvents, ev)
		studio.mu.Unlock()
		return nil
	})

	// Seed initial unified records across "store", "sql", and (when configured) "mongo"
	backends := []string{"store", "sql"}
	if app.MongoDB != nil {
		backends = append(backends, "mongo")
	}
	for _, backend := range backends {
		_, err := app.ExecuteIsomorphicMutation(ctx, mvc.IsomorphicMutationSpec{
			Backend:    backend,
			Collection: "studio_articles_" + backend,
			Action:     "insert",
			ID:         "art-" + backend + "-1",
			Record: map[string]any{
				"id":          "art-" + backend + "-1",
				"title":       "Sovereign Full-Stack " + strings.ToUpper(backend),
				"slug":        "sovereign-fullstack-" + backend,
				"authorEmail": "architect@rawgo.dev",
				"category":    "architecture",
				"priority":    1,
				"status":      "published",
			},
		})
		if err != nil {
			_ = app.Shutdown(ctx)
			return nil, fmt.Errorf("seed %s failed: %w", backend, err)
		}
	}

	// Register the zero-eval, CSP-compliant browser studio client script under /assets/studio-client.js
	app.Assets.Register("studio-client.js", "application/javascript; charset=utf-8", []byte(studioClientJS))

	studio.registerRoutes()
	return studio, nil
}

// ReceivedStudioEvents returns a snapshot of browser/studio events ingested into app.Events.
func (s *StudioApp) ReceivedStudioEvents() []event.Event {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]event.Event, len(s.receivedEvents))
	copy(out, s.receivedEvents)
	return out
}

func (s *StudioApp) registerRoutes() {
	app := s.App

	// 1. Unified SQL + NoSQL Isomorphic Query endpoint
	app.Router.Get("/api/studio/records", func(w http.ResponseWriter, r *http.Request) {
		backend := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("backend")))
		if backend == "" {
			backend = "store"
		}
		res, err := app.ExecuteIsomorphicQuery(r.Context(), mvc.IsomorphicQuerySpec{
			Backend:    backend,
			Collection: "studio_articles_" + backend,
			SortField:  "id",
			Page:       1,
			PerPage:    25,
		})
		if err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})

	// 2. Shared Isomorphic Validation + Unified Persistence Mutation endpoint
	app.Router.Post("/api/studio/proposals", func(w http.ResponseWriter, r *http.Request) {
		input, _, ok := mvc.BindAndValidateJSON[ArticleProposalInput](app, w, r)
		if !ok {
			return
		}
		backend := strings.ToLower(strings.TrimSpace(input.Backend))
		if backend == "" {
			backend = "store"
		}
		mutRes, err := app.ExecuteIsomorphicMutation(r.Context(), mvc.IsomorphicMutationSpec{
			Backend:    backend,
			Collection: "studio_articles_" + backend,
			Action:     "upsert",
			ID:         "art-" + backend + "-" + input.Slug,
			Record: map[string]any{
				"id":          "art-" + backend + "-" + input.Slug,
				"title":       input.Title,
				"slug":        input.Slug,
				"authorEmail": input.AuthorEmail,
				"category":    input.Category,
				"priority":    input.Priority,
				"status":      "published",
			},
		})
		if err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(mutRes)
	})

	// 3. Universal Event Fabric handshake & latest server-signed envelope endpoint
	app.Router.Get("/api/studio/fabric-handshake", func(w http.ResponseWriter, r *http.Request) {
		serverEv := event.Event{
			ID:             "evt_server_welcome_1",
			Name:           "studio.workspace.ready",
			Source:         "rawgo-isomorphic-studio",
			Broadcast:      true,
			BroadcastTopic: "studio.workspace",
			Payload: map[string]any{
				"studio":  "RawGo Isomorphic Studio",
				"version": "1.0.0",
			},
		}
		signedEnv, err := app.ExportUniversalEventEnvelope(serverEv)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keyId":          "events-primary",
			"secretHex":      hex.EncodeToString(app.EventFabricSecret),
			"serverEnvelope": signedEnv,
			"ingestedCount":  len(s.ReceivedStudioEvents()),
		})
	})

	// 4. Server-Rendered Universal View HTML Baseline + Progressive Isomorphic Hydration (GET /)
	app.Router.Get("/", func(w http.ResponseWriter, r *http.Request) {
		if sess, sErr := app.LoginSession(r, "architect-studio", "IsomorphicStudioBrowser"); sErr == nil && sess != nil {
			sess.Set("tenant_id", "default")
		}
		ctx := security.WithPrincipal(r.Context(), &security.Principal{
			ID:    "architect-studio",
			Roles: []string{"editor", "admin"},
			Attributes: map[string]string{
				"tenant_id": "default",
			},
		})
		r = r.WithContext(ctx)
		storeQ, _ := app.ExecuteIsomorphicQuery(ctx, mvc.IsomorphicQuerySpec{
			Backend:    "store",
			Collection: "studio_articles_store",
			SortField:  "id",
		})
		sqlQ, _ := app.ExecuteIsomorphicQuery(ctx, mvc.IsomorphicQuerySpec{
			Backend:    "sql",
			Collection: "studio_articles_sql",
			SortField:  "id",
		})
		var mongoQ *mvc.IsomorphicQueryResult
		if app.MongoDB != nil {
			mongoQ, _ = app.ExecuteIsomorphicQuery(ctx, mvc.IsomorphicQuerySpec{
				Backend:    "mongo",
				Collection: "studio_articles_mongo",
				SortField:  "id",
			})
		}

		pubState := map[string]any{
			"studioTitle":      "RawGo Isomorphic Studio",
			"activeDocumentId": "welcome",
			"storeQuery":       storeQ,
			"sqlQuery":         sqlQ,
			"mongoQuery":       mongoQ,
			"validationSchema": s.ProposalSchema,
		}
		uvScriptsHTML, err := view.RenderUniversalViewScripts(view.UniversalViewDescriptor{
			ID:           "uv-isomorphic-studio",
			View:         "studio.index",
			RootSelector: `[data-rawgo-view-root="uv-isomorphic-studio"]`,
			BuildID:      "studio-v1",
		}, pubState)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		schemaJSON, _ := s.ProposalSchema.JSON()
		liveFormsAttr, _ := s.ProposalSchema.LiveFormsAttributeJSON("proposalForm")

		liveBootHead := app.LiveEngine.BootHeadHTML(w, r)
		liveMount, err := app.LiveEngine.Mount(ctx, w, r, "workspace-editor", "studio-live-doc-1", live.Params{
			"doc_id":    "studio-doc-1",
			"tenant_id": "default",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>RawGo Isomorphic Studio</title>
  %s
  %s
  <link rel="stylesheet" href="%s">
  <link rel="stylesheet" href="/api/editor/assets/rawgo-editor.css">
</head>
<body data-studio-ready="ssr">
  <main id="studio-root" data-rawgo-view-root="uv-isomorphic-studio" data-rn-view-root="uv-isomorphic-studio">
    <header>
      <h1>%s</h1>
      <p id="hydration-badge" data-uv-verified="false">SSR Functional Baseline Active</p>
    </header>

    <section id="persistence-section" aria-label="Unified SQL and NoSQL Persistence">
      <h2>Unified SQL + NoSQL Isomorphic Persistence</h2>
      <ul>
        <li id="backend-store-summary" data-backend="store" data-state-sha256="%s">store: %d record(s)</li>
        <li id="backend-sql-summary" data-backend="sql" data-state-sha256="%s">sql: %d record(s)</li>
        <li id="backend-mongo-summary" data-backend="mongo" data-state-sha256="%s">mongo: %d record(s)</li>
      </ul>
    </section>

    <section id="validation-section" aria-label="Shared Isomorphic Form Validation">
      <h2>Shared Isomorphic Schema Validation</h2>
      <script id="proposal-validation-schema" type="application/json">%s</script>
      <form id="proposal-form" action="/api/studio/proposals" method="POST" data-live-forms="%s">
        <div>
          <label for="field-title">Title</label>
          <input id="field-title" %s>
        </div>
        <div>
          <label for="field-slug">Slug</label>
          <input id="field-slug" %s>
        </div>
        <div>
          <label for="field-email">Author Email</label>
          <input id="field-email" %s>
        </div>
        <div>
          <label for="field-category">Category</label>
          <input id="field-category" %s>
        </div>
        <div>
          <label for="field-priority">Priority (1-5)</label>
          <input id="field-priority" %s>
        </div>
        <button type="submit">Submit Proposal</button>
      </form>
    </section>

    <section id="editor-section" aria-label="Embeddable Browser and Server Editor Studio">
      <h2>RawGo Editor &amp; Studio Bridge</h2>
      <textarea id="studio-code-editor" data-rawgo-editor="true" data-mode="markdown" data-language="markdown" data-document-id="welcome"># Welcome to RawGo Isomorphic Studio</textarea>
    </section>

    <section id="live-workspace-section" aria-label="Server-Authoritative Live Workspace Editor">
      %s
    </section>

    <pre id="studio-verification-log">SSR_BASELINE_RENDERED</pre>
  </main>

  %s
  <script src="/api/editor/assets/rawgo-editor.js"></script>
  <script type="module" src="%s"></script>
</body>
</html>`,
			view.FrontendImportMap("/_frontend"),
			liveBootHead,
			app.Assets.Path("rawgo.css"),
			view.UniversalMarkerText(1, "RawGo Isomorphic Studio"),
			safeStateSHA(storeQ), safeTotal(storeQ),
			safeStateSHA(sqlQ), safeTotal(sqlQ),
			safeStateSHA(mongoQ), safeTotal(mongoQ),
			strings.ReplaceAll(schemaJSON, "</", `<\/`),
			template.HTMLEscapeString(liveFormsAttr),
			s.ProposalSchema.HTMLAttributesString("title"),
			s.ProposalSchema.HTMLAttributesString("slug"),
			s.ProposalSchema.HTMLAttributesString("authorEmail"),
			s.ProposalSchema.HTMLAttributesString("category"),
			s.ProposalSchema.HTMLAttributesString("priority"),
			liveMount.HTML,
			uvScriptsHTML,
			app.Assets.Path("studio-client.js"),
		)
	})
}

func safeStateSHA(q *mvc.IsomorphicQueryResult) string {
	if q == nil {
		return ""
	}
	return q.StateSHA256
}

func safeTotal(q *mvc.IsomorphicQueryResult) int {
	if q == nil {
		return 0
	}
	return q.Total
}

const studioClientJS = `
(async function bootIsomorphicStudio() {
  const keepAlive = setInterval(() => {}, 40);
  const logEl = document.getElementById('studio-verification-log');
  const assert = (cond, msg) => {
    if (!cond) throw new Error('Studio assertion failed: ' + msg);
  };

  try {
    const { UniversalViewRuntime } = await import('@rawgo/view/universal');
    const { createSchemaValidator } = await import('@rawgo/reactive');
    const { BrowserEventFabric, UniversalEventEnvelope, WebEventCrypto } = await import('@rawgo/events');

    // 1. Verify Universal View Descriptor & Public State SHA-256 Digest
    const uvRuntime = new UniversalViewRuntime({ strictIntegrity: true });
    const descScript = document.querySelector('script[data-rawgo-universal-view]');
    assert(descScript !== null, 'Missing data-rawgo-universal-view descriptor script');
    const descriptor = JSON.parse(descScript.textContent);
    await uvRuntime.verifyDescriptor(descriptor);
    const verifiedState = await uvRuntime.readState(descriptor, document);
    assert(verifiedState.studioTitle === 'RawGo Isomorphic Studio', 'Unexpected studioTitle in verified state');

    const badge = document.getElementById('hydration-badge');
    badge.dataset.uvVerified = 'true';
    badge.textContent = 'Universal View Verified (' + descriptor.publicState.sha256.slice(0, 12) + ')';

    // 2. Verify Shared Isomorphic Validation Schema Parity in Browser (SchemaValidator.js)
    const schemaScript = document.getElementById('proposal-validation-schema');
    const exportedSchema = JSON.parse(schemaScript.textContent);
    const validator = createSchemaValidator(exportedSchema);

    const invalidCheck = validator.validateAll({
      title: 'ab',
      slug: 'INVALID SLUG!',
      authorEmail: 'not-an-email',
      category: 'unknown',
      priority: 99,
    });
    assert(invalidCheck.valid === false, 'Expected client SchemaValidator to reject invalid proposal');
    assert(invalidCheck.errors.title && invalidCheck.errors.slug && invalidCheck.errors.authorEmail, 'Expected field errors on title, slug, authorEmail');

    const validProposal = {
      title: 'Universal Isomorphic Architecture',
      slug: 'universal-isomorphic-arch',
      authorEmail: 'ada@rawgo.dev',
      category: 'architecture',
      priority: 5,
      backend: 'store',
    };
    const validCheck = validator.validateAll(validProposal);
    assert(validCheck.valid === true, 'Expected client SchemaValidator to accept validProposal: ' + JSON.stringify(validCheck.errors));

    // Submit valid proposal to server and verify 201 Created + signed UniversalEventEnvelope v3
    const propResp = await fetch('/api/studio/proposals', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'XMLHttpRequest',
      },
      body: JSON.stringify(validProposal),
    });
    assert(propResp.status === 201, 'Expected 201 Created from POST /api/studio/proposals, got ' + propResp.status);
    const propResult = await propResp.json();
    assert(propResult.stateSha256 && propResult.envelope && propResult.envelope.security?.signature, 'Expected signed mutation envelope');

    // 3. Enhance RawGoEditor and apply a Studio Block Operation to /api/editor/welcome/ops
    const editors = window.RawGoEditor ? window.RawGoEditor.enhanceAll() : [];
    assert(editors.length === 1, 'Expected 1 enhanced RawGoEditor instance');
    editors[0].applyEdit({
      from: editors[0].getValue().length,
      to: editors[0].getValue().length,
      insert: '\n\nEdited live in Headless Chrome!',
      origin: 'input',
      forceNewGroup: true,
    });

    const opResp = await fetch('/api/editor/welcome/ops', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'XMLHttpRequest',
      },
      body: JSON.stringify({
        operation: {
          type: 'insert_block',
          index: 1,
          block: {
            id: 'blk-chrome-1',
            type: 'paragraph',
            children: [{ text: 'Block committed from Headless Chrome Studio' }],
          },
        },
      }),
    });
    assert(opResp.status === 200, 'Expected 200 OK from POST /api/editor/welcome/ops');

    // 4. Verify UniversalEventFabric bidirectional HMAC-SHA256 with WebCrypto (crypto.subtle)
    const hsResp = await fetch('/api/studio/fabric-handshake');
    const hs = await hsResp.json();
    const secretBytes = new Uint8Array(hs.secretHex.match(/.{1,2}/g).map((b) => parseInt(b, 16)));
    const cryptoProvider = new WebEventCrypto({
      keyId: hs.keyId,
      secret: secretBytes,
    });

    const fabric = new BrowserEventFabric({
      profile: 'strict',
      cryptoProvider,
      compatibilityOverrides: {
        allowUnknownEvents: true,
        requireRemoteAuthentication: false,
      },
    });
    fabric.channel('studio.workspace', () => ({ allowed: true }));
    fabric.channel('data.studio_articles_store', () => ({ allowed: true }));
    await fabric.start();

    let serverEventVerified = false;
    fabric.dispatcher.on('studio.workspace.ready', (payload) => {
      if (payload && payload.studio === 'RawGo Isomorphic Studio') {
        serverEventVerified = true;
      }
    });
    const inRes = await fabric.inbound(hs.serverEnvelope, { remote: true });
    assert(inRes.accepted === true && serverEventVerified === true, 'BrowserEventFabric failed to verify server envelope');

    // Also verify the mutation envelope emitted by POST /api/studio/proposals
    const mutInRes = await fabric.inbound(propResult.envelope, { remote: true });
    assert(mutInRes.accepted === true, 'BrowserEventFabric failed to verify proposal mutation envelope');

    // Emit and sign a client-originated UniversalEventEnvelope v3 and POST to /api/events/fabric
    const clientEnvelope = await UniversalEventEnvelope.create({
      id: 'evt_chrome_studio_publish_1',
      name: 'studio.article.published',
      version: 1,
      channel: 'studio.workspace',
      audience: 'broadcast',
      payload: {
        slug: validProposal.slug,
        verifiedBy: 'headless-chrome',
      },
    }, {
      cryptoProvider,
      sign: true,
      application: 'rawgo-isomorphic-studio',
    });
    await fabric.close();

    const ingestResp = await fetch('/api/events/fabric', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'XMLHttpRequest',
      },
      body: JSON.stringify(clientEnvelope),
    });
    assert(ingestResp.status === 202, 'Expected 202 Accepted from POST /api/events/fabric, got ' + ingestResp.status);

    // 5. Verify NexosJS R1.49 Browser Runtime (@rawgo/nexos) & Studio Overview
    const { NEXOS_VERSION, safeData, sanitizeUntrustedHtml } = await import('@rawgo/nexos');
    assert(NEXOS_VERSION === '0.2.0-r1.49', 'Unexpected NEXOS_VERSION: ' + NEXOS_VERSION);
    const cleanedHtml = sanitizeUntrustedHtml('<p onclick="evil()">Safe<b>Text</b><script>alert(1)<\/script></p>');
    assert(cleanedHtml.includes('<b>Text</b>') && !cleanedHtml.includes('<script') && !cleanedHtml.includes('onclick'), 'Unexpected sanitizeUntrustedHtml output: ' + cleanedHtml);
    const nexosResp = await fetch('/_nexos/studio?area=overview');
    assert(nexosResp.status === 200, 'Expected 200 OK from GET /_nexos/studio?area=overview');
    const nexosSnap = await nexosResp.json();
    assert(nexosSnap && nexosSnap.value && nexosSnap.value.buildId, 'Expected NexosJS Studio overview buildId');

    // 6. Verify Server-Authoritative RawGo Live Protocol v2 (WebSocket + Reactive Local State + Dirty Input Reconciliation)
    let liveWait = 0;
    while (!window.RawGoLive && liveWait < 50) {
      await new Promise((r) => setTimeout(r, 20));
      liveWait += 1;
    }
    assert(window.RawGoLive && window.RawGoLive.version === 2, 'Expected window.RawGoLive Protocol v2');

    const liveRoot = document.querySelector('[data-live-id="studio-live-doc-1"]');
    assert(liveRoot !== null, 'Expected [data-live-id="studio-live-doc-1"] container');

    // Toggle browser-local reactive inspector and update r-model scratchpad
    const toggleBtn = liveRoot.querySelector('[data-testid="toggle-inspector"]');
    assert(toggleBtn !== null, 'Expected [data-testid="toggle-inspector"]');
    toggleBtn.click();
    const inspectorEl = liveRoot.querySelector('[data-testid="local-inspector"]');
    assert(inspectorEl && !inspectorEl.hidden, 'Expected local inspector to become visible after toggle');

    const scratchInput = liveRoot.querySelector('#local-scratchpad-input');
    scratchInput.value = 'Chrome tab-local note';
    scratchInput.dispatchEvent(new Event('input', { bubbles: true }));
    const notePreview = liveRoot.querySelector('[data-testid="local-note-preview"]');
    assert(notePreview && notePreview.textContent === 'Chrome tab-local note', 'Expected r-text local note preview to update');

    // Focus unrelated operator notes input, enter dirty pending text, and set cursor selection [8, 13]
    const dirtyNotes = liveRoot.querySelector('#field-notes-studio-doc-1');
    assert(dirtyNotes !== null, 'Expected #field-notes-studio-doc-1');
    dirtyNotes.focus();
    dirtyNotes.value = 'Unsaved dirty operator note';
    dirtyNotes.setSelectionRange(8, 13);
    dirtyNotes.dispatchEvent(new Event('input', { bubbles: true }));

    // Trigger QuickStatus('published') over Live and wait for server patch (revision >= 2)
    let lastLiveFinish = null;
    document.addEventListener('live:action:finish', (ev) => {
      lastLiveFinish = ev.detail;
    });
    const quickPubBtn = liveRoot.querySelector('[data-testid="quick-publish"]');
    assert(quickPubBtn !== null, 'Expected [data-testid="quick-publish"]');
    quickPubBtn.click();

    let patchWait = 0;
    while (Number(liveRoot.getAttribute('data-live-rev') || '1') < 2 && patchWait < 40) {
      await fetch('/healthz');
      await new Promise((r) => setTimeout(r, 15));
      patchWait += 1;
    }
    assert(Number(liveRoot.getAttribute('data-live-rev') || '1') >= 2, 'Expected Live revision >= 2 after QuickStatus, finish=' + JSON.stringify(lastLiveFinish));
    const statusBadge = liveRoot.querySelector('[data-status-badge]');
    assert(statusBadge && statusBadge.getAttribute('data-status-badge') === 'published', 'Expected status badge to update to published');

    // Verify dirty pending input value, focus, cursor selection, and local reactive scratchpad survived server DOM morph!
    const notesAfter = liveRoot.querySelector('#field-notes-studio-doc-1');
    assert(notesAfter.value === 'Unsaved dirty operator note', 'Expected dirty input value to survive server patch, got: ' + notesAfter.value);
    assert(document.activeElement === notesAfter, 'Expected focus on #field-notes-studio-doc-1 to survive server patch');
    assert(notesAfter.selectionStart === 8 && notesAfter.selectionEnd === 13, 'Expected selection range [8, 13] to survive server patch');
    const previewAfter = liveRoot.querySelector('[data-testid="local-note-preview"]');
    assert(previewAfter && previewAfter.textContent === 'Chrome tab-local note', 'Expected local reactive scratchpad to survive server patch');

    logEl.textContent = 'ISOMORPHIC_STUDIO_ALL_CHECKS_PASSED';
    document.body.dataset.studioReady = 'PASS';
  } catch (err) {
    logEl.textContent = 'FAIL: ' + (err && err.stack ? err.stack : String(err));
    document.body.dataset.studioReady = 'FAIL';
  } finally {
    clearInterval(keepAlive);
  }
})();
`

func main() {
	ctx := context.Background()
	miniMongo, err := rawmongo.StartMiniMongo()
	if err != nil {
		log.Fatalf("StartMiniMongo: %v", err)
	}
	defer miniMongo.Close()

	dataDir, err := os.MkdirTemp("", "rawgo-isomorphic-studio-*")
	if err != nil {
		log.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(dataDir)

	studio, err := NewStudioApp(ctx, dataDir, miniMongo.URI())
	if err != nil {
		log.Fatalf("NewStudioApp: %v", err)
	}
	if err := studio.App.Start(ctx); err != nil {
		log.Fatalf("Start: %v", err)
	}
	defer func() { _ = studio.App.Shutdown(ctx) }()

	addr := "127.0.0.1:8095"
	if envAddr := strings.TrimSpace(os.Getenv("PORT")); envAddr != "" {
		addr = "127.0.0.1:" + envAddr
	}
	log.Printf("RawGo Isomorphic Studio listening on http://%s", addr)
	if err := http.ListenAndServe(addr, studio.App.Router); err != nil {
		log.Fatal(err)
	}
}
