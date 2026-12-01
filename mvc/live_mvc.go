package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/view"
)

const (
	liveDocumentsTable      = "live_documents"
	liveStatesTable         = "live_states"
	liveActionOutcomesTable = "live_action_outcomes"
	liveDocumentCacheTTL    = 5 * time.Minute
)

// MVCLiveStore composes primitives/store (*store.DB ACID transactions), primitives/cache (*cache.Cache),
// and primitives/event (*event.Bus) to implement live.DocumentRepository, live.StateStore, and
// live.ActionRecordStore for RawGo MVC applications.
type MVCLiveStore struct {
	app                *App
	clusterNode        atomic.Pointer[live.ClusterNodeAdapter]
	cacheHits          atomic.Uint64
	cacheMisses        atomic.Uint64
	cacheFallbacks     atomic.Uint64
	simulateCacheError atomic.Bool
}

// NewMVCLiveStore initializes the durable store tables for Live documents, component snapshots,
// and replay-safe action deduplication records.
func NewMVCLiveStore(app *App) (*MVCLiveStore, error) {
	if app == nil || app.DB == nil {
		return nil, errors.New("mvc/live: app and app.DB are required")
	}
	ctx := context.Background()
	err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTableIfNotExists(store.TableSchema{Name: liveDocumentsTable}); err != nil {
			return err
		}
		if err := tx.CreateTableIfNotExists(store.TableSchema{Name: liveStatesTable}); err != nil {
			return err
		}
		return tx.CreateTableIfNotExists(store.TableSchema{Name: liveActionOutcomesTable})
	})
	if err != nil {
		return nil, err
	}
	return &MVCLiveStore{app: app}, nil
}

// BindLiveClusterMesh connects app.LiveEngine and app.LiveStore to an active-active live.ClusterMesh
// for multi-node PubSub fan-out, cross-node replay-safe deduplication, and seamless client failover.
func (app *App) BindLiveClusterMesh(mesh *live.ClusterMesh, nodeID string) (*live.ClusterNodeAdapter, error) {
	if app == nil || app.LiveEngine == nil || app.LiveStore == nil || mesh == nil {
		return nil, errors.New("mvc/live: app, LiveEngine, LiveStore, and mesh are required")
	}
	node := mesh.NodeAdapter(nodeID)
	app.LiveStore.clusterNode.Store(node)
	if err := app.LiveEngine.BindClusterNode(node); err != nil {
		return nil, err
	}
	return node, nil
}

// SetSimulateCacheError toggles simulated cache read/write errors for testing post-commit
// cache failure resilience.
func (s *MVCLiveStore) SetSimulateCacheError(sim bool) {
	s.simulateCacheError.Store(sim)
}

// CacheStats returns read-through cache hit, miss, and error-fallback counters.
func (s *MVCLiveStore) CacheStats() (hits, misses, fallbacks uint64) {
	return s.cacheHits.Load(), s.cacheMisses.Load(), s.cacheFallbacks.Load()
}

func mvcDocStorageKey(tenantID, docID string) string {
	return strings.TrimSpace(tenantID) + "::" + strings.TrimSpace(docID)
}

func mvcDocCacheKey(tenantID, docID string) string {
	return "live:doc:" + strings.TrimSpace(tenantID) + ":" + strings.TrimSpace(docID)
}

func mvcOutcomeStorageKey(scopeKey, actionID string) string {
	return strings.TrimSpace(scopeKey) + "##" + strings.TrimSpace(actionID)
}

// SeedDocument inserts a WorkspaceDocument if it does not already exist in the durable store.
func (s *MVCLiveStore) SeedDocument(ctx context.Context, doc live.WorkspaceDocument) error {
	if doc.TenantID == "" {
		doc.TenantID = "default"
	}
	if doc.Version == 0 {
		doc.Version = 1
	}
	if doc.UpdatedAt.IsZero() {
		doc.UpdatedAt = time.Now().UTC()
	}
	key := mvcDocStorageKey(doc.TenantID, doc.ID)
	err := s.app.DB.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTableIfNotExists(store.TableSchema{Name: liveDocumentsTable}); err != nil {
			return err
		}
		if _, err := tx.Get(liveDocumentsTable, key); err == nil {
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		var row store.Record
		if err := json.Unmarshal(raw, &row); err != nil {
			return err
		}
		row["id"] = key
		row["doc_id"] = doc.ID
		_, err = tx.Upsert(liveDocumentsTable, row)
		return err
	})
	if err == nil {
		if node := s.clusterNode.Load(); node != nil {
			node.ReplicateDocument(doc)
		}
	}
	return err
}

// LoadDocument loads a tenant-scoped WorkspaceDocument using a read-through cache in app.Cache
// backed by app.DB (and replicated across live.ClusterMesh when bound). If app.Cache fails or is
// unavailable, LoadDocument falls back cleanly to app.DB.
func (s *MVCLiveStore) LoadDocument(ctx context.Context, tenantID, docID string) (live.WorkspaceDocument, bool, error) {
	node := s.clusterNode.Load()
	var meshDoc live.WorkspaceDocument
	var hasMeshDoc bool
	if node != nil {
		meshDoc, hasMeshDoc = node.LoadReplicatedDocument(tenantID, docID)
	}

	cacheKey := mvcDocCacheKey(tenantID, docID)
	if s.app.Cache != nil && !s.simulateCacheError.Load() {
		if cached, ok, err := s.app.Cache.Get(ctx, cacheKey); err == nil && ok {
			if raw, ok := cached.([]byte); ok && len(raw) > 0 {
				var doc live.WorkspaceDocument
				if err := json.Unmarshal(raw, &doc); err == nil {
					if !hasMeshDoc || doc.Version >= meshDoc.Version {
						s.cacheHits.Add(1)
						return doc, true, nil
					}
				}
			}
		}
		s.cacheMisses.Add(1)
	} else if s.simulateCacheError.Load() {
		s.cacheFallbacks.Add(1)
	}

	var doc live.WorkspaceDocument
	var found bool
	err := s.app.DB.WithTx(ctx, func(tx *store.Tx) error {
		row, err := tx.Get(liveDocumentsTable, mvcDocStorageKey(tenantID, docID))
		if err != nil {
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrTableNotFound) {
				return nil
			}
			return err
		}
		cp := row.Clone()
		if docIDVal, ok := cp["doc_id"].(string); ok && docIDVal != "" {
			cp["id"] = docIDVal
		}
		raw, err := json.Marshal(cp)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil {
		return live.WorkspaceDocument{}, false, err
	}
	if hasMeshDoc && (!found || meshDoc.Version > doc.Version) {
		doc = meshDoc
		found = true
	}
	if !found {
		return live.WorkspaceDocument{}, false, nil
	}

	if s.app.Cache != nil && !s.simulateCacheError.Load() {
		if raw, err := json.Marshal(doc); err == nil {
			_ = s.app.Cache.Set(ctx, cacheKey, raw, liveDocumentCacheTTL, "tenant:"+strings.TrimSpace(tenantID), "live:documents")
		}
	}
	return doc, true, nil
}

// SaveDocument commits the WorkspaceDocument update and any active ActionCommitInfo deduplication
// record atomically within a single store.DB ACID transaction. After the transaction commits,
// it invalidates the scoped cache entry in app.Cache and publishes "live.document.committed" on app.Events.
func (s *MVCLiveStore) SaveDocument(ctx context.Context, doc live.WorkspaceDocument, expectedVersion uint64) (live.WorkspaceDocument, error) {
	key := mvcDocStorageKey(doc.TenantID, doc.ID)
	cacheKey := mvcDocCacheKey(doc.TenantID, doc.ID)
	var committed live.WorkspaceDocument
	var conflictDoc live.WorkspaceDocument
	var conflictErr error
	var committedOutcome *live.ActionOutcome
	var committedScopeKey string

	node := s.clusterNode.Load()

	txErr := s.app.DB.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTableIfNotExists(store.TableSchema{Name: liveDocumentsTable}); err != nil {
			return err
		}
		if err := tx.CreateTableIfNotExists(store.TableSchema{Name: liveActionOutcomesTable}); err != nil {
			return err
		}

		row, err := tx.Get(liveDocumentsTable, key)
		exists := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		var existing live.WorkspaceDocument
		if exists {
			cp := row.Clone()
			if docIDVal, ok := cp["doc_id"].(string); ok && docIDVal != "" {
				cp["id"] = docIDVal
			}
			rawExisting, err := json.Marshal(cp)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(rawExisting, &existing); err != nil {
				return err
			}
		}
		if node != nil {
			if meshDoc, ok := node.LoadReplicatedDocument(doc.TenantID, doc.ID); ok && (!exists || meshDoc.Version > existing.Version) {
				existing = meshDoc
				exists = true
			}
		}
		if exists {
			if existing.TenantID != doc.TenantID {
				return live.ErrUnauthorizedAction
			}
			if expectedVersion > 0 && existing.Version != expectedVersion {
				conflictDoc = existing
				conflictErr = live.NewConflictError(
					fmt.Sprintf("Conflict detected: %s already saved version v%d (your edit was based on v%d). Latest state has been synchronized.", existing.UpdatedBy, existing.Version, expectedVersion),
					expectedVersion,
					existing.Version,
				)
				return conflictErr
			}
			doc.Version = existing.Version + 1
			doc.SaveCount = existing.SaveCount + 1
			if doc.OwnerID == "" {
				doc.OwnerID = existing.OwnerID
			}
			doc.Private = existing.Private || doc.Private
		} else {
			doc.Version = 1
		}
		if doc.UpdatedAt.IsZero() {
			doc.UpdatedAt = time.Now().UTC()
		}

		rawDoc, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		var docMap store.Record
		if err := json.Unmarshal(rawDoc, &docMap); err != nil {
			return err
		}
		docMap["id"] = key
		docMap["doc_id"] = doc.ID
		if _, err := tx.Upsert(liveDocumentsTable, docMap); err != nil {
			return err
		}

		// Commit the action deduplication record in the exact same ACID transaction
		if info, ok := live.ActionCommitInfoFromContext(ctx); ok && info.ActionID != "" {
			oKey := mvcOutcomeStorageKey(info.ScopeKey, info.ActionID)
			outcome := live.ActionOutcome{
				ActionID:    info.ActionID,
				ScopeKey:    info.ScopeKey,
				SessionID:   info.Principal.SessionID,
				UserID:      info.Principal.UserID,
				TenantID:    info.Principal.TenantID,
				ComponentID: info.ComponentID,
				Component:   info.Component,
				Action:      info.Action,
				Revision:    info.Revision,
				CreatedAt:   doc.UpdatedAt,
			}
			rawOutcome, err := json.Marshal(outcome)
			if err != nil {
				return err
			}
			var outcomeMap store.Record
			if err := json.Unmarshal(rawOutcome, &outcomeMap); err != nil {
				return err
			}
			outcomeMap["id"] = oKey
			if _, err := tx.Upsert(liveActionOutcomesTable, outcomeMap); err != nil {
				return err
			}
			committedOutcome = &outcome
			committedScopeKey = info.ScopeKey
		}

		committed = doc
		tx.AfterCommit(func(commitCtx context.Context) {
			if node != nil {
				node.ReplicateDocument(committed)
				if committedOutcome != nil {
					_ = node.SaveActionOutcome(commitCtx, committedScopeKey, *committedOutcome, 0)
				}
			}
			if s.app.Cache != nil && !s.simulateCacheError.Load() {
				_ = s.app.Cache.Delete(commitCtx, cacheKey)
			} else if s.simulateCacheError.Load() {
				s.cacheFallbacks.Add(1)
			}
			if s.app.Events != nil {
				_ = s.app.Events.Publish(commitCtx, event.Event{
					Name:           "live.document.committed",
					Source:         "live",
					Broadcast:      true,
					BroadcastTopic: live.WorkspaceRoomName(committed.TenantID, committed.ID),
					Payload: map[string]any{
						"doc_id":     committed.ID,
						"tenant_id":  committed.TenantID,
						"version":    committed.Version,
						"save_count": committed.SaveCount,
						"updated_by": committed.UpdatedBy,
						"status":     committed.Status,
					},
				})
			}
		})
		return nil
	})
	if conflictErr != nil {
		return conflictDoc, conflictErr
	}
	if txErr != nil {
		return doc, txErr
	}
	return committed, nil
}

// Save implements live.StateStore.
func (s *MVCLiveStore) Save(ctx context.Context, componentID string, payload live.SnapshotPayload, _ time.Duration) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var row store.Record
	if err := json.Unmarshal(raw, &row); err != nil {
		return err
	}
	row["id"] = componentID
	row["comp_id"] = payload.ID
	return s.app.DB.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTableIfNotExists(store.TableSchema{Name: liveStatesTable}); err != nil {
			return err
		}
		_, err := tx.Upsert(liveStatesTable, row)
		return err
	})
}

// Load implements live.StateStore.
func (s *MVCLiveStore) Load(ctx context.Context, componentID string) (live.SnapshotPayload, bool, error) {
	var snap live.SnapshotPayload
	var found bool
	err := s.app.DB.WithTx(ctx, func(tx *store.Tx) error {
		row, err := tx.Get(liveStatesTable, componentID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrTableNotFound) {
				return nil
			}
			return err
		}
		cp := row.Clone()
		if cid, ok := cp["comp_id"].(string); ok && cid != "" {
			cp["id"] = cid
		}
		raw, err := json.Marshal(cp)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &snap); err != nil {
			return err
		}
		found = true
		return nil
	})
	return snap, found, err
}

// Delete implements live.StateStore.
func (s *MVCLiveStore) Delete(ctx context.Context, componentID string) error {
	return s.app.DB.WithTx(ctx, func(tx *store.Tx) error {
		err := tx.Delete(liveStatesTable, componentID)
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrTableNotFound) {
			return nil
		}
		return err
	})
}

// LookupActionOutcome implements live.ActionRecordStore.
func (s *MVCLiveStore) LookupActionOutcome(ctx context.Context, scopeKey, actionID string) (*live.ActionOutcome, bool, error) {
	var out live.ActionOutcome
	var found bool
	err := s.app.DB.WithTx(ctx, func(tx *store.Tx) error {
		row, err := tx.Get(liveActionOutcomesTable, mvcOutcomeStorageKey(scopeKey, actionID))
		if err != nil {
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrTableNotFound) {
				return nil
			}
			return err
		}
		raw, err := json.Marshal(row)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil || !found {
		return nil, false, err
	}
	return &out, true, nil
}

// SaveActionOutcome implements live.ActionRecordStore.
func (s *MVCLiveStore) SaveActionOutcome(ctx context.Context, scopeKey string, outcome live.ActionOutcome, _ time.Duration) error {
	raw, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	var row store.Record
	if err := json.Unmarshal(raw, &row); err != nil {
		return err
	}
	row["id"] = mvcOutcomeStorageKey(scopeKey, outcome.ActionID)
	return s.app.DB.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTableIfNotExists(store.TableSchema{Name: liveActionOutcomesTable}); err != nil {
			return err
		}
		_, err := tx.Upsert(liveActionOutcomesTable, row)
		return err
	})
}

// MVCWorkspaceEditorBladeTemplate is the shared rawgo-view Blade template used for both
// initial server-side rendering and WebSocket hydration/patches of WorkspaceEditorComponent in MVC.
const MVCWorkspaceEditorBladeTemplate = `<section class="live-card workspace-editor" data-rendered-by="rawgo-view-blade" data-live-local='{"inspectorOpen":false,"localDraftNote":""}' aria-labelledby="editor-heading-{{ $DocID }}">
  <header class="editor-header" style="display:flex;justify-content:space-between;align-items:center;gap:1rem;flex-wrap:wrap;">
    <div>
      <h2 id="editor-heading-{{ $DocID }}" style="margin:0;">{{ $Title }}</h2>
      <p class="live-muted" style="margin:0.25rem 0 0 0;font-size:0.875rem;">
        Document <code data-doc-id="{{ $DocID }}">{{ $DocID }}</code> · Tenant <strong data-tenant-id="{{ $TenantID }}">{{ $TenantID }}</strong> ·
        Committed Version <strong data-committed-version="{{ $DocVersion }}" data-doc-version="{{ $DocVersion }}">v{{ $DocVersion }}</strong> ·
        Last saved by <span data-updated-by="{{ $UpdatedBy }}">{{ $UpdatedBy }}</span> ·
        Viewing as <span data-viewer-user="{{ $ViewerUser }}">{{ $ViewerUser }}</span>
      </p>
    </div>
    <div style="display:flex;gap:0.5rem;align-items:center;">
      <span class="live-badge" data-status-badge="{{ $Status }}">{{ $Status }}</span>
      <button type="button" class="live-btn" live:local="inspectorOpen = !inspectorOpen" data-testid="toggle-inspector">
        Toggle Local Inspector
      </button>
    </div>
  </header>

  <aside r-show="inspectorOpen" data-testid="local-inspector" hidden style="margin-top:0.75rem;padding:0.75rem;border:1px solid #cbd5e1;border-radius:0.5rem;">
    <strong>Browser-Local Reactive Scratchpad (Preserved Across Server Patches)</strong>
    <div style="margin-top:0.5rem;">
      <label for="local-scratchpad-input">Tab-Local Scratch Note</label>
      <input id="local-scratchpad-input" type="text" r-model="localDraftNote" placeholder="Local-only note (never sent to server)">
      <p style="margin:0.25rem 0 0 0;font-size:0.8125rem;">Local preview: <span r-text="localDraftNote" data-testid="local-note-preview"></span></p>
    </div>
  </aside>

  @if($ConflictNotice)
  <div class="live-alert live-alert-conflict" role="alert" data-testid="conflict-banner" style="margin-top:0.75rem;padding:0.75rem;border:1px solid #dc2626;background:#fef2f2;color:#991b1b;border-radius:0.5rem;">
    <strong>Concurrent Edit Conflict:</strong> <span data-conflict-text>{{ $ConflictNotice }}</span>
  </div>
  @endif

  @if($FlashNotice)
  <div class="live-alert live-alert-success" role="status" data-testid="flash-banner" style="margin-top:0.75rem;padding:0.75rem;border:1px solid #16a34a;background:#f0fdf4;color:#166534;border-radius:0.5rem;">
    <span data-flash-text>{{ $FlashNotice }}</span>
  </div>
  @endif

  <form id="workspace-form-{{ $DocID }}" method="POST" action="/_live/action" live:submit="Save" style="margin-top:1rem;display:grid;gap:0.875rem;" novalidate>
    {!! $FallbackInputs !!}
    <input type="hidden" name="expected_version" value="{{ $DocVersion }}" data-live-force-sync="true">

    <div class="live-field">
      <label for="doc-title-input">Title</label>
      <input
        id="doc-title-input"
        name="title"
        type="text"
        value="{{ $Title }}"
        required
        minlength="4"
        maxlength="120"
        @if($TitleError) aria-invalid="true" aria-describedby="live-err-title" @endif
      >
      @if($TitleError)
      <p id="live-err-title" class="live-error" role="alert" data-error-for="title">{{ $TitleError }}</p>
      @endif
    </div>

    <div style="display:grid;grid-template-columns:1fr 1fr;gap:0.875rem;">
      <div class="live-field">
        <label for="field-status-{{ $DocID }}">Workflow Status</label>
        <select
          id="field-status-{{ $DocID }}"
          name="status"
          @if($StatusError) aria-invalid="true" aria-describedby="err-status-{{ $DocID }}" @endif
        >
          <option value="draft" @if($Status == 'draft') selected @endif>Draft</option>
          <option value="in_review" @if($Status == 'in_review') selected @endif>In Review</option>
          <option value="published" @if($Status == 'published') selected @endif>Published</option>
          <option value="resolved" @if($Status == 'resolved') selected @endif>Resolved</option>
        </select>
        @if($StatusError)
        <p id="err-status-{{ $DocID }}" class="live-error" role="alert" data-error-for="status">{{ $StatusError }}</p>
        @endif
      </div>

      <div class="live-field">
        <label for="field-severity-{{ $DocID }}">Severity</label>
        <select
          id="field-severity-{{ $DocID }}"
          name="severity"
          @if($SeverityError) aria-invalid="true" aria-describedby="err-severity-{{ $DocID }}" @endif
        >
          <option value="low" @if($Severity == 'low') selected @endif>Low</option>
          <option value="medium" @if($Severity == 'medium') selected @endif>Medium</option>
          <option value="high" @if($Severity == 'high') selected @endif>High</option>
          <option value="critical" @if($Severity == 'critical') selected @endif>Critical</option>
        </select>
        @if($SeverityError)
        <p id="err-severity-{{ $DocID }}" class="live-error" role="alert" data-error-for="severity">{{ $SeverityError }}</p>
        @endif
      </div>
    </div>

    <div class="live-field">
      <label for="field-summary-{{ $DocID }}">Executive Summary</label>
      <textarea
        id="field-summary-{{ $DocID }}"
        name="summary"
        rows="3"
        required
        minlength="10"
        maxlength="2000"
        @if($SummaryError) aria-invalid="true" aria-describedby="err-summary-{{ $DocID }}" @endif
      >{{ $Summary }}</textarea>
      @if($SummaryError)
      <p id="err-summary-{{ $DocID }}" class="live-error" role="alert" data-error-for="summary">{{ $SummaryError }}</p>
      @endif
    </div>

    <div class="live-field">
      <label for="field-notes-{{ $DocID }}">Scratch / Operator Notes (Unrelated pending input test field)</label>
      <input
        id="field-notes-{{ $DocID }}"
        name="notes"
        type="text"
        value="{{ $Notes }}"
        placeholder="Type pending input here while receiving live broadcasts"
      >
    </div>

    <div style="display:flex;gap:0.75rem;align-items:center;">
      <button type="submit" class="live-btn live-btn-primary" data-live-loading data-live-optimistic-text="Saving...">
        Save Changes (v{{ $DocVersion }})
      </button>
      <button type="button" class="live-btn" live:click="QuickStatus('published')" data-testid="quick-publish">
        Publish Immediately
      </button>
      <span class="live-muted" data-save-count="{{ $SaveCount }}">Commits in session: {{ $SaveCount }}</span>
    </div>
  </form>
  <section class="live-streams-panel" style="margin-top:1rem;display:grid;gap:0.5rem;">
    <div data-live-stream-id="ai-summary-stream" data-testid="ai-summary-stream" class="live-ai-stream"></div>
    <ul id="audit-log-stream" data-live-stream="audit_log" data-testid="audit-log-stream" style="margin:0;padding-left:1.25rem;"></ul>
  </section>
</section>`

// ExtractLivePrincipal extracts a live.Principal from an HTTP request using MVC session,
// security.Principal, and multi-tenant context/headers.
func (app *App) ExtractLivePrincipal(r *http.Request) live.Principal {
	var lp live.Principal
	lp.Meta = make(map[string]string)

	if sess := session.FromContext(r.Context()); sess != nil {
		if !sess.Has("_live") {
			sess.Set("_live", "1")
		}
		lp.SessionID = sess.ID()
		lp.UserID = sess.UserID()
		if lp.UserID != "" {
			lp.Meta["mvc_session"] = "1"
		}
		if tid := strings.TrimSpace(sess.Get("tenant_id")); tid != "" {
			lp.TenantID = tid
		}
		if ep := strings.TrimSpace(sess.Get("security_epoch")); ep != "" {
			lp.Meta["security_epoch"] = ep
		}
	}
	if ap, ok := auth.PrincipalFromContext(r.Context()); ok && ap != nil {
		if ap.AccountID != "" {
			lp.UserID = ap.AccountID
		}
		if ap.TenantID != "" && lp.TenantID == "" {
			lp.TenantID = ap.TenantID
		}
		if len(ap.Roles) > 0 && len(lp.Roles) == 0 {
			lp.Roles = append([]string(nil), ap.Roles...)
		}
		if ap.SecurityEpoch > 0 {
			lp.Meta["security_epoch"] = strconv.FormatInt(ap.SecurityEpoch, 10)
		}
	}
	if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil {
		if sp.ID != "" {
			lp.UserID = sp.ID
		}
		if len(sp.Roles) > 0 {
			lp.Roles = append([]string(nil), sp.Roles...)
		}
		if sp.Attributes != nil {
			if tid := strings.TrimSpace(sp.Attributes["tenant_id"]); tid != "" {
				lp.TenantID = tid
			}
			if ep := strings.TrimSpace(sp.Attributes["security_epoch"]); ep != "" && lp.Meta["security_epoch"] == "" {
				lp.Meta["security_epoch"] = ep
			}
		}
	}
	if tid := strings.TrimSpace(store.CurrentTenantID(r.Context())); tid != "" {
		lp.TenantID = tid
	}
	if lp.TenantID == "" {
		if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
			lp.TenantID = tid
		} else if tid := strings.TrimSpace(r.Header.Get("X-Tenant")); tid != "" {
			lp.TenantID = tid
		} else if tid := strings.TrimSpace(r.Header.Get("X-RawGo-Tenant")); tid != "" {
			lp.TenantID = tid
		}
	}
	allowTestHeaders := true
	if app != nil && app.Config != nil {
		env := strings.ToLower(strings.TrimSpace(app.Config.String("APP_ENV", "development")))
		if env == "production" || app.configBool("REQUIRE_REALTIME_AUTH", false) {
			allowTestHeaders = false
		}
	}
	// Fallback to explicit test/API headers only in non-production environments when no authenticated principal is bound
	if allowTestHeaders {
		if lp.SessionID == "" || (lp.UserID == "" && strings.TrimSpace(r.Header.Get("X-Session-ID")) != "") {
			lp.SessionID = strings.TrimSpace(r.Header.Get("X-Session-ID"))
		}
		if lp.UserID == "" {
			lp.UserID = strings.TrimSpace(r.Header.Get("X-User-ID"))
		}
		if len(lp.Roles) == 0 {
			if rawRoles := strings.TrimSpace(r.Header.Get("X-Roles")); rawRoles != "" {
				for _, role := range strings.Split(rawRoles, ",") {
					if tr := strings.TrimSpace(role); tr != "" {
						lp.Roles = append(lp.Roles, tr)
					}
				}
			}
		}
	}
	if lp.TenantID == "" && lp.UserID != "" {
		lp.TenantID = "default"
	}
	if tok := security.CSRFTokenFromContext(r.Context()); tok != "" {
		lp.Meta["csrf"] = tok
	}
	return lp
}

// ValidateLivePrincipal checks whether a Live principal's underlying MVC session and account security epoch are still active.
func (app *App) ValidateLivePrincipal(ctx context.Context, p live.Principal) error {
	if app == nil {
		return nil
	}
	if p.UserID != "" && app.Auth != nil && app.Auth.Store() != nil {
		if acct, err := app.Auth.Store().GetAccountByID(ctx, p.UserID); err == nil && acct != nil {
			if acct.Status != auth.StatusActive {
				return live.ErrSessionExpired
			}
			if p.Meta != nil && p.Meta["security_epoch"] != "" {
				if strconv.FormatInt(acct.SecurityEpoch, 10) != p.Meta["security_epoch"] {
					return live.ErrSessionExpired
				}
			}
		}
	}
	if app.Sessions == nil {
		return nil
	}
	if p.Meta != nil && p.Meta["mvc_session"] == "1" && p.UserID != "" && p.SessionID != "" {
		devices, err := app.Sessions.ListUserDeviceSessions(ctx, p.UserID, "")
		if err != nil {
			return err
		}
		for _, dev := range devices {
			if dev.SessionID == p.SessionID {
				return nil
			}
		}
		return live.ErrSessionExpired
	}
	return nil
}

func (app *App) mountLiveEngineComponentFromBlade(ctx context.Context, name string, props map[string]any) (string, error) {
	compID := name + "-default"
	var lp live.Principal
	lp.Meta = make(map[string]string)
	params := make(live.Params)

	for k, v := range props {
		switch k {
		case "id", "component_id":
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
				compID = s
			}
		case "_live_principal":
			if p, ok := v.(live.Principal); ok {
				lp = p
			}
		case "session_id":
			lp.SessionID = strings.TrimSpace(fmt.Sprint(v))
		case "user_id":
			lp.UserID = strings.TrimSpace(fmt.Sprint(v))
		case "tenant_id":
			lp.TenantID = strings.TrimSpace(fmt.Sprint(v))
			params["tenant_id"] = lp.TenantID
		case "mvc_session":
			if lp.Meta == nil {
				lp.Meta = make(map[string]string)
			}
			lp.Meta["mvc_session"] = strings.TrimSpace(fmt.Sprint(v))
		case "roles":
			switch rv := v.(type) {
			case []string:
				lp.Roles = append([]string(nil), rv...)
			case string:
				for _, r := range strings.Split(rv, ",") {
					if tr := strings.TrimSpace(r); tr != "" {
						lp.Roles = append(lp.Roles, tr)
					}
				}
			}
		default:
			params[k] = v
		}
	}
	if lp.TenantID == "" && lp.UserID != "" {
		lp.TenantID = "default"
	}
	res, err := app.LiveEngine.Mount(live.ContextWithPrincipal(ctx, lp), nil, nil, name, compID, params)
	if err != nil {
		return "", err
	}
	return string(res.HTML), nil
}

// MountLiveWorkspaceRoutes registers the authenticated Live workspace editor HTTP route at prefix
// (defaulting to "/workspace"). The route renders the initial HTML via rawgo-view Blade (@live),
// includes the Live WebSocket + Reactive client runtime, and upgrades WebSocket connections on /_live
// over the exact same host and port (including via rawgo-unified).
func (app *App) MountLiveWorkspaceRoutes(prefix string) {
	if strings.TrimSpace(prefix) == "" {
		prefix = "/workspace"
	}
	prefix = "/" + strings.Trim(prefix, "/")

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lp := app.ExtractLivePrincipal(r)
		if lp.UserID == "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		docID := strings.TrimSpace(r.URL.Query().Get("doc_id"))
		if docID == "" {
			docID = "doc-alpha"
		}
		compID := strings.TrimSpace(r.URL.Query().Get("component_id"))
		if compID == "" {
			compID = "editor-" + strings.ReplaceAll(docID, ":", "-")
		}

		mvcSessFlag := ""
		if lp.Meta != nil {
			mvcSessFlag = lp.Meta["mvc_session"]
		}
		bootHead := app.LiveEngine.BootHeadHTML(w, r)

		pageSource := `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>RawGo MVC Live Workspace — {{ $docId }}</title>
  {!! $bootHead !!}
</head>
<body data-mvc-live-page="true">
  <main style="max-width:56rem;margin:2rem auto;padding:0 1rem;">
    @live('workspace-editor', ['id' => $compId, 'doc_id' => $docId, 'tenant_id' => $tenantId, 'user_id' => $userId, 'session_id' => $sessionId, 'mvc_session' => $mvcSession, 'roles' => $roles])
  </main>
  {!! $clientScript !!}
</body>
</html>`

		rendered, err := app.Views.RenderBladeString(pageSource, map[string]any{
			"docId":        docID,
			"compId":       compID,
			"tenantId":     lp.TenantID,
			"userId":       lp.UserID,
			"sessionId":    lp.SessionID,
			"mvcSession":   mvcSessFlag,
			"roles":        strings.Join(lp.Roles, ","),
			"bootHead":     view.SafeHTML(bootHead),
			"clientScript": view.SafeHTML(`<script src="/_live/client.js" defer></script>`),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(rendered))
	})

	app.Router.Handle(http.MethodGet, prefix, handler).Name("live.workspace")
	_ = template.HTML("")
}
