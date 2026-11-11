package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// WorkspaceDocument represents an authoritative, tenant- and owner-scoped editable resource
// with optimistic concurrency versioning.
type WorkspaceDocument struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenantId"`
	OwnerID   string    `json:"ownerId"`
	Private   bool      `json:"private,omitempty"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`   // "draft", "in_review", "published", "resolved"
	Severity  string    `json:"severity"` // "low", "medium", "high", "critical"
	Summary   string    `json:"summary"`
	Notes     string    `json:"notes"`
	Version   uint64    `json:"version"`
	SaveCount int       `json:"saveCount"`
	UpdatedBy string    `json:"updatedBy"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// DocumentRepository defines the durable persistence contract for WorkspaceEditorComponent.
// Standalone applications can use DurableDocumentStore (file-backed atomic JSON or in-memory),
// while MVC applications can compose primitives/store (store.DB), primitives/cache, and primitives/event.
type DocumentRepository interface {
	LoadDocument(ctx context.Context, tenantID, docID string) (WorkspaceDocument, bool, error)
	SaveDocument(ctx context.Context, doc WorkspaceDocument, expectedVersion uint64) (WorkspaceDocument, error)
}

type durableStoreDiskImage struct {
	Documents map[string]WorkspaceDocument `json:"documents"`
	States    map[string]SnapshotPayload   `json:"states"`
	Outcomes  map[string]ActionOutcome     `json:"outcomes"`
}

// DurableDocumentStore implements DocumentRepository, StateStore, and ActionRecordStore
// using only the Go standard library. When filePath is non-empty, every mutation and action
// deduplication record is committed atomically to disk via write-temp + fsync + rename so
// both resource state and replay-safe deduplication survive full server restarts.
type DurableDocumentStore struct {
	mu       sync.RWMutex
	filePath string
	docs     map[string]WorkspaceDocument
	states   map[string]SnapshotPayload
	outcomes map[string]ActionOutcome
}

// NewDurableDocumentStore creates an in-memory or file-backed DurableDocumentStore.
func NewDurableDocumentStore(filePath string) (*DurableDocumentStore, error) {
	s := &DurableDocumentStore{
		filePath: strings.TrimSpace(filePath),
		docs:     make(map[string]WorkspaceDocument),
		states:   make(map[string]SnapshotPayload),
		outcomes: make(map[string]ActionOutcome),
	}
	if s.filePath != "" {
		if err := s.loadFromDisk(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func docCompositeKey(tenantID, docID string) string {
	return strings.TrimSpace(tenantID) + "::" + strings.TrimSpace(docID)
}

func outcomeCompositeKey(scopeKey, actionID string) string {
	return scopeKey + "##" + actionID
}

func (s *DurableDocumentStore) loadFromDisk() error {
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(raw) == 0 {
		return nil
	}
	var img durableStoreDiskImage
	if err := json.Unmarshal(raw, &img); err != nil {
		return err
	}
	if img.Documents != nil {
		s.docs = img.Documents
	}
	if img.States != nil {
		s.states = img.States
	}
	if img.Outcomes != nil {
		s.outcomes = img.Outcomes
	}
	return nil
}

func (s *DurableDocumentStore) flushToDiskLocked() error {
	if s.filePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.filePath), 0o755); err != nil {
		return err
	}
	img := durableStoreDiskImage{
		Documents: s.docs,
		States:    s.states,
		Outcomes:  s.outcomes,
	}
	encoded, err := json.Marshal(img)
	if err != nil {
		return err
	}
	tmpPath := s.filePath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(encoded); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, s.filePath)
}

// SeedDocument inserts a document if it does not already exist in the store.
func (s *DurableDocumentStore) SeedDocument(doc WorkspaceDocument) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := docCompositeKey(doc.TenantID, doc.ID)
	if _, exists := s.docs[key]; exists {
		return nil
	}
	if doc.Version == 0 {
		doc.Version = 1
	}
	if doc.UpdatedAt.IsZero() {
		doc.UpdatedAt = time.Now().UTC()
	}
	s.docs[key] = doc
	return s.flushToDiskLocked()
}

// LoadDocument loads a tenant-scoped WorkspaceDocument.
func (s *DurableDocumentStore) LoadDocument(_ context.Context, tenantID, docID string) (WorkspaceDocument, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	doc, ok := s.docs[docCompositeKey(tenantID, docID)]
	return doc, ok, nil
}

// SaveDocument atomically checks expectedVersion, increments Version, and commits both
// the document mutation and any active ActionCommitInfo deduplication record to durable storage.
func (s *DurableDocumentStore) SaveDocument(ctx context.Context, doc WorkspaceDocument, expectedVersion uint64) (WorkspaceDocument, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := docCompositeKey(doc.TenantID, doc.ID)
	existing, exists := s.docs[key]
	if exists {
		if existing.TenantID != doc.TenantID {
			return existing, ErrUnauthorizedAction
		}
		if expectedVersion > 0 && existing.Version != expectedVersion {
			return existing, NewConflictError(
				fmt.Sprintf("Conflict detected: %s already saved version v%d (your edit was based on v%d). Latest state has been synchronized.", existing.UpdatedBy, existing.Version, expectedVersion),
				expectedVersion,
				existing.Version,
			)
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
	s.docs[key] = doc

	// If an ActionCommitInfo is present in ctx, pre-record the deduplication entry in the same atomic flush!
	if info, ok := ActionCommitInfoFromContext(ctx); ok && info.ActionID != "" {
		oKey := outcomeCompositeKey(info.ScopeKey, info.ActionID)
		if _, has := s.outcomes[oKey]; !has {
			s.outcomes[oKey] = ActionOutcome{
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
		}
	}

	if err := s.flushToDiskLocked(); err != nil {
		return doc, err
	}
	return doc, nil
}

// Save implements StateStore.
func (s *DurableDocumentStore) Save(_ context.Context, componentID string, payload SnapshotPayload, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states[componentID] = payload
	return s.flushToDiskLocked()
}

// Load implements StateStore.
func (s *DurableDocumentStore) Load(_ context.Context, componentID string) (SnapshotPayload, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.states[componentID]
	return st, ok, nil
}

// Delete implements StateStore.
func (s *DurableDocumentStore) Delete(_ context.Context, componentID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.states, componentID)
	return s.flushToDiskLocked()
}

// LookupActionOutcome implements ActionRecordStore.
func (s *DurableDocumentStore) LookupActionOutcome(_ context.Context, scopeKey, actionID string) (*ActionOutcome, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out, ok := s.outcomes[outcomeCompositeKey(scopeKey, actionID)]
	if !ok {
		return nil, false, nil
	}
	cp := out
	return &cp, true, nil
}

// SaveActionOutcome implements ActionRecordStore.
func (s *DurableDocumentStore) SaveActionOutcome(_ context.Context, scopeKey string, outcome ActionOutcome, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomes[outcomeCompositeKey(scopeKey, outcome.ActionID)] = outcome
	return s.flushToDiskLocked()
}

// WorkspaceEditorComponent is a full-stack, server-authoritative Live component for editing
// an authenticated, tenant-isolated WorkspaceDocument. The exact same WorkspaceEditorComponent
// implementation works in standalone Go applications and in MVC applications.
type WorkspaceEditorComponent struct {
	ComponentBase `live:"-"`
	Repo          DocumentRepository `live:"-"`
	EngineRef     *Engine            `live:"-"`
	OnCommitted   func(ctx context.Context, doc WorkspaceDocument, p Principal) `live:"-"`

	DocID          string `live:"doc_id"`
	TenantID       string `live:"tenant_id"`
	OwnerID        string `live:"owner_id"`
	Private        bool   `live:"private"`
	Title          string `live:"title"`
	Status         string `live:"status"`
	Severity       string `live:"severity"`
	Summary        string `live:"summary"`
	Notes          string `live:"notes"`
	DocVersion     uint64 `live:"doc_version"`
	UpdatedBy      string `live:"updated_by"`
	ConflictNotice string `live:"conflict_notice"`
	FlashNotice    string `live:"flash_notice"`
	SaveCount      int    `live:"save_count"`
}

// NewWorkspaceEditor creates a WorkspaceEditorComponent bound to repo and engine.
func NewWorkspaceEditor(repo DocumentRepository, eng *Engine) *WorkspaceEditorComponent {
	return &WorkspaceEditorComponent{
		Repo:      repo,
		EngineRef: eng,
	}
}

// NewWorkspaceEditorFactory returns a Component Factory for registering "workspace-editor" on an Engine.
func NewWorkspaceEditorFactory(repo DocumentRepository, eng *Engine) Factory {
	return func() Component {
		return NewWorkspaceEditor(repo, eng)
	}
}

func (c *WorkspaceEditorComponent) Name() string { return "workspace-editor" }

func (c *WorkspaceEditorComponent) Rooms() []string {
	if c.TenantID == "" || c.DocID == "" {
		return nil
	}
	return []string{ WorkspaceRoomName(c.TenantID, c.DocID) }
}

// WorkspaceRoomName returns the canonical tenant-scoped collaboration room name for a document.
func WorkspaceRoomName(tenantID, docID string) string {
	return "tenant:" + strings.TrimSpace(tenantID) + ":doc:" + strings.TrimSpace(docID)
}

// AuthorizeWorkspaceRoom enforces tenant isolation on workspace room subscriptions.
func AuthorizeWorkspaceRoom(p Principal, room string) error {
	if strings.HasPrefix(room, "public:") {
		return nil
	}
	if strings.HasPrefix(room, "tenant:") {
		rest := strings.TrimPrefix(room, "tenant:")
		parts := strings.SplitN(rest, ":doc:", 2)
		if len(parts) == 2 && p.UserID != "" && p.TenantID != "" && parts[0] == p.TenantID {
			return nil
		}
		return ErrUnauthorizedRoom
	}
	if strings.HasPrefix(room, "user:") && p.UserID != "" && room == "user:"+p.UserID {
		return nil
	}
	if strings.HasPrefix(room, "session:") && p.SessionID != "" && room == "session:"+p.SessionID {
		return nil
	}
	return ErrUnauthorizedRoom
}

func (c *WorkspaceEditorComponent) checkAccess(p Principal, doc WorkspaceDocument) error {
	if strings.TrimSpace(p.UserID) == "" || strings.TrimSpace(p.TenantID) == "" {
		return ErrUnauthorizedAction
	}
	if doc.TenantID != "" && doc.TenantID != p.TenantID {
		return ErrUnauthorizedAction
	}
	if (doc.Private || strings.HasPrefix(doc.ID, "private:")) && doc.OwnerID != "" && doc.OwnerID != p.UserID {
		return ErrUnauthorizedAction
	}
	return nil
}

func (c *WorkspaceEditorComponent) Mount(ctx context.Context, params Params) error {
	p := c.Principal()
	if strings.TrimSpace(p.UserID) == "" || strings.TrimSpace(p.TenantID) == "" {
		return ErrUnauthorizedAction
	}
	docID := strings.TrimSpace(params.String("doc_id"))
	if docID == "" {
		docID = "doc-default"
	}
	tenantID := strings.TrimSpace(params.String("tenant_id"))
	if tenantID == "" {
		tenantID = p.TenantID
	}
	if tenantID != p.TenantID {
		return ErrUnauthorizedAction
	}

	c.DocID = docID
	c.TenantID = tenantID
	c.Private = params.Bool("private") || strings.HasPrefix(docID, "private:")

	if c.Repo != nil {
		if existing, ok, err := c.Repo.LoadDocument(ctx, tenantID, docID); err == nil && ok {
			if err := c.checkAccess(p, existing); err != nil {
				return err
			}
			c.applyDoc(existing)
			return nil
		}
	}

	initialDoc := WorkspaceDocument{
		ID:        docID,
		TenantID:  tenantID,
		OwnerID:   p.UserID,
		Private:   c.Private,
		Title:      nonEmpty(params.String("title"), "Production WebSocket Architecture Spec"),
		Status:    nonEmpty(params.String("status"), "in_review"),
		Severity:  nonEmpty(params.String("severity"), "high"),
		Summary:   nonEmpty(params.String("summary"), "Server-authoritative Live component workflow over a single unified WebSocket connection."),
		Notes:     params.String("notes"),
		Version:   1,
		UpdatedBy: p.UserID,
		UpdatedAt: time.Now().UTC(),
	}
	if c.Repo != nil {
		if saved, err := c.Repo.SaveDocument(ctx, initialDoc, 0); err == nil {
			initialDoc = saved
		}
	}
	c.applyDoc(initialDoc)
	return nil
}

func (c *WorkspaceEditorComponent) Hydrate(ctx context.Context) error {
	p := c.Principal()
	if err := c.checkAccess(p, WorkspaceDocument{
		ID:       c.DocID,
		TenantID: c.TenantID,
		OwnerID:  c.OwnerID,
		Private:  c.Private,
	}); err != nil {
		return err
	}
	if c.Repo != nil && c.TenantID != "" && c.DocID != "" {
		if latest, ok, err := c.Repo.LoadDocument(ctx, c.TenantID, c.DocID); err == nil && ok {
			if err := c.checkAccess(p, latest); err != nil {
				return err
			}
			// Synchronize component fields if the durable store has a newer committed version
			if latest.Version > c.DocVersion {
				c.applyDoc(latest)
			}
		}
	}
	return nil
}

func (c *WorkspaceEditorComponent) AuthorizeAction(_ context.Context, action string, _ map[string]any) error {
	p := c.Principal()
	if err := c.checkAccess(p, WorkspaceDocument{
		ID:       c.DocID,
		TenantID: c.TenantID,
		OwnerID:  c.OwnerID,
		Private:  c.Private,
	}); err != nil {
		return err
	}
	switch action {
	case "Save", "SaveDocument", "QuickStatus", "ReloadLatest", "AttachChunkedEvidence", "StreamAuditEvent", "StreamAISummary", "$set", "$refresh":
	default:
		return fmt.Errorf("action %q is not allowlisted", action)
	}
	if action == "Save" || action == "SaveDocument" || action == "QuickStatus" || action == "AttachChunkedEvidence" || action == "StreamAuditEvent" || action == "StreamAISummary" || action == "$set" {
		for _, r := range p.Roles {
			if r == "readonly" || r == "viewer" {
				return errors.New("viewer role cannot modify documents")
			}
		}
	}
	return nil
}

func (c *WorkspaceEditorComponent) ResolveConflict(ctx context.Context, clientRev, serverRev uint64, action string, _ map[string]any) error {
	if action == "ReloadLatest" || action == "$refresh" {
		return nil
	}
	if c.Repo != nil {
		if latest, ok, err := c.Repo.LoadDocument(ctx, c.TenantID, c.DocID); err == nil && ok {
			c.applyDoc(latest)
		}
	}
	c.ConflictNotice = fmt.Sprintf(
		"Conflict detected: client submitted revision r%d while server is at r%d (doc v%d by %s). Latest state has been synchronized.",
		clientRev, serverRev, c.DocVersion, c.UpdatedBy,
	)
	return NewConflictError(c.ConflictNotice, clientRev, serverRev)
}

func (c *WorkspaceEditorComponent) applyDoc(doc WorkspaceDocument) {
	c.DocID = doc.ID
	c.TenantID = doc.TenantID
	c.OwnerID = doc.OwnerID
	c.Private = doc.Private
	c.Title = doc.Title
	c.Status = doc.Status
	c.Severity = doc.Severity
	c.Summary = doc.Summary
	c.Notes = doc.Notes
	c.DocVersion = doc.Version
	c.SaveCount = doc.SaveCount
	c.UpdatedBy = doc.UpdatedBy
}

// SaveDocument is an alias for Save.
func (c *WorkspaceEditorComponent) SaveDocument(ctx context.Context, params map[string]any) error {
	return c.Save(ctx, params)
}

// Save validates form inputs server-side, checks optimistic concurrency against expected_version,
// persists the committed update to Repo, and broadcasts the committed change to authorized subscribers.
func (c *WorkspaceEditorComponent) Save(ctx context.Context, params map[string]any) error {
	c.ConflictNotice = ""
	c.FlashNotice = ""

	title := strings.TrimSpace(paramString(params, "title", c.Title))
	status := strings.TrimSpace(paramString(params, "status", c.Status))
	severity := strings.TrimSpace(paramString(params, "severity", c.Severity))
	summary := strings.TrimSpace(paramString(params, "summary", c.Summary))
	notes := strings.TrimSpace(paramString(params, "notes", c.Notes))

	expectedVer := c.DocVersion
	if rawVer, ok := params["expected_version"]; ok {
		if parsed, err := strconv.ParseUint(strings.TrimSpace(fmt.Sprint(rawVer)), 10, 64); err == nil && parsed > 0 {
			expectedVer = parsed
		}
	}

	c.Title = title
	c.Status = status
	c.Severity = severity
	c.Summary = summary
	c.Notes = notes

	v := c.Validate()
	v.Required("title", title, "Document title").
		MinLen("title", title, 4, "Document title").
		MaxLen("title", title, 120, "Document title").
		In("status", status, []string{"draft", "in_review", "published", "resolved"}, "Select a valid workflow status.").
		In("severity", severity, []string{"low", "medium", "high", "critical"}, "Select a valid severity level.").
		Required("summary", summary, "Executive summary").
		MinLen("summary", summary, 10, "Executive summary").
		MaxLen("summary", summary, 2000, "Executive summary")

	if v.HasErrors() {
		c.Announce("Validation failed. Please review highlighted fields.", true)
		return v.Err("Please correct the highlighted fields.")
	}

	p := c.Principal()
	nextDoc := WorkspaceDocument{
		ID:        c.DocID,
		TenantID:  c.TenantID,
		OwnerID:   c.OwnerID,
		Private:   c.Private,
		Title:     title,
		Status:    status,
		Severity:  severity,
		Summary:   summary,
		Notes:     notes,
		Version:   expectedVer,
		UpdatedBy: p.UserID,
		UpdatedAt: time.Now().UTC(),
	}

	if c.Repo != nil {
		saved, err := c.Repo.SaveDocument(ctx, nextDoc, expectedVer)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				c.applyDoc(saved)
				c.ConflictNotice = err.Error()
				c.Announce(c.ConflictNotice, true)
			}
			return err
		}
		nextDoc = saved
	} else {
		nextDoc.Version = expectedVer + 1
		nextDoc.SaveCount = c.SaveCount + 1
	}

	c.applyDoc(nextDoc)
	c.FlashNotice = fmt.Sprintf("Saved version v%d by %s", nextDoc.Version, nextDoc.UpdatedBy)
	c.Announce(c.FlashNotice, false)
	c.PushToast(Toast{
		Title:   "Changes committed",
		Message: c.FlashNotice,
		Tone:    "success",
	})

	if c.OnCommitted != nil {
		c.OnCommitted(ctx, nextDoc, p)
	}
	if c.EngineRef != nil {
		room := WorkspaceRoomName(c.TenantID, c.DocID)
		c.EngineRef.BroadcastRoomRefresh(ctx, room, c.Name())
	}
	return nil
}

// QuickStatus updates the document status in a single action and commits the new version.
func (c *WorkspaceEditorComponent) QuickStatus(ctx context.Context, status string) error {
	return c.Save(ctx, map[string]any{
		"title":            c.Title,
		"status":           status,
		"severity":         c.Severity,
		"summary":          c.Summary,
		"notes":            c.Notes,
		"expected_version": c.DocVersion,
	})
}

// ReloadLatest synchronizes the component state with the latest committed version in Repo.
func (c *WorkspaceEditorComponent) ReloadLatest(ctx context.Context) error {
	c.ConflictNotice = ""
	if c.Repo != nil {
		if latest, ok, err := c.Repo.LoadDocument(ctx, c.TenantID, c.DocID); err == nil && ok {
			c.applyDoc(latest)
			c.FlashNotice = fmt.Sprintf("Synchronized to v%d", latest.Version)
		}
	}
	return nil
}

// WorkspaceAuditEntry represents an O(1) memory-bounded audit stream item in WorkspaceEditorComponent.
type WorkspaceAuditEntry struct {
	ID      string
	Actor   string
	Summary string
}

// AttachChunkedEvidence consumes a SHA-256-verified chunked upload by reference, appends a
// memory-bounded LiveStream audit entry (#audit-log-stream), and updates FlashNotice.
func (c *WorkspaceEditorComponent) AttachChunkedEvidence(_ context.Context, uploadRef string) error {
	file, ok := c.ConsumeUpload(strings.TrimSpace(uploadRef))
	if !ok {
		return NewPublicError("Uploaded evidence reference not found or expired.")
	}
	p := c.Principal()
	auditStream := NewLiveStream(
		"#audit-log-stream",
		func(item WorkspaceAuditEntry) string { return item.ID },
		func(item WorkspaceAuditEntry) HTML {
			return HTML(fmt.Sprintf(
				`<li id=%q data-audit-entry="true" data-actor=%q>%s</li>`,
				Escape(item.ID),
				Escape(item.Actor),
				Escape(item.Summary),
			))
		},
		50,
	)
	entrySummary := fmt.Sprintf("Attached %s (%d bytes, sha256:%s)", file.OriginalName, file.Size, file.SHA256[:12])
	auditStream.Insert(&c.ComponentBase, WorkspaceAuditEntry{
		ID:      "audit-upload-" + file.Ref,
		Actor:   p.UserID,
		Summary: entrySummary,
	})
	c.FlashNotice = entrySummary
	return nil
}

// StreamAuditEvent appends or updates a keyed audit log entry in #audit-log-stream using LiveStream[T]
// without retaining the full collection in the component snapshot (O(1) server memory).
func (c *WorkspaceEditorComponent) StreamAuditEvent(_ context.Context, params map[string]any) error {
	entryID := strings.TrimSpace(paramString(params, "id", fmt.Sprintf("audit-%d", c.Revision()+1)))
	summary := strings.TrimSpace(paramString(params, "summary", "Audit checkpoint recorded"))
	limit := 50
	if rawLim, ok := params["limit"]; ok {
		if parsed, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(rawLim))); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	p := c.Principal()
	auditStream := NewLiveStream(
		"#audit-log-stream",
		func(item WorkspaceAuditEntry) string { return item.ID },
		func(item WorkspaceAuditEntry) HTML {
			return HTML(fmt.Sprintf(
				`<li id=%q data-audit-entry="true" data-actor=%q>%s</li>`,
				Escape(item.ID),
				Escape(item.Actor),
				Escape(item.Summary),
			))
		},
		limit,
	)
	auditStream.Insert(&c.ComponentBase, WorkspaceAuditEntry{
		ID:      entryID,
		Actor:   p.UserID,
		Summary: summary,
	})
	return nil
}

// StreamAISummary streams token-by-token AI summary deltas into [data-live-stream-id="ai-summary-stream"]
// and broadcasts them to the workspace collaboration room when EngineRef is configured.
func (c *WorkspaceEditorComponent) StreamAISummary(ctx context.Context, prompt string) error {
	tokens := []string{
		"Executive ",
		"synthesis: ",
		nonEmpty(prompt, c.Title),
		" verified.",
	}
	room := WorkspaceRoomName(c.TenantID, c.DocID)
	for i, tok := range tokens {
		done := i == len(tokens)-1
		meta := map[string]any{"doc_id": c.DocID}
		if done {
			meta["citations"] = "2"
		}
		c.PushTokenDelta(`[data-live-stream-id="ai-summary-stream"]`, "ai-summary-stream", tok, done, meta)
		if c.EngineRef != nil {
			c.EngineRef.BroadcastTokenDelta(ctx, room, c.ID(), `[data-live-stream-id="ai-summary-stream"]`, "ai-summary-stream", tok, done, meta)
		}
	}
	return nil
}

func (c *WorkspaceEditorComponent) Render(ctx context.Context) (HTML, error) {
	p := c.Principal()
	viewData := map[string]any{
		"ID":             c.ID(),
		"DocID":          c.DocID,
		"TenantID":       c.TenantID,
		"OwnerID":        c.OwnerID,
		"Private":        c.Private,
		"Title":          c.Title,
		"Status":         c.Status,
		"Severity":       c.Severity,
		"Summary":        c.Summary,
		"Notes":          c.Notes,
		"DocVersion":     c.DocVersion,
		"UpdatedBy":      c.UpdatedBy,
		"ConflictNotice": c.ConflictNotice,
		"FlashNotice":    c.FlashNotice,
		"SaveCount":      c.SaveCount,
		"ViewerUser":     p.UserID,
		"ViewerSession":  p.SessionID,
		"TitleError":     c.Errors().First("title"),
		"StatusError":    c.Errors().First("status"),
		"SeverityError":  c.Errors().First("severity"),
		"SummaryError":   c.Errors().First("summary"),
		"FallbackInputs": c.FallbackInputs("Save", ""),
	}
	return c.RenderView(ctx, "workspace_editor", viewData, defaultWorkspaceEditorTemplate)
}

const defaultWorkspaceEditorTemplate = `<section class="live-card workspace-editor" data-live-local='{"inspectorOpen":false,"localDraftNote":""}' aria-labelledby="editor-heading-{{.DocID}}">
  <header class="editor-header" style="display:flex;justify-content:space-between;align-items:center;gap:1rem;flex-wrap:wrap;">
    <div>
      <h2 id="editor-heading-{{.DocID}}" style="margin:0;">{{.Title}}</h2>
      <p class="live-muted" style="margin:0.25rem 0 0 0;font-size:0.875rem;">
        Document <code data-doc-id="{{.DocID}}">{{.DocID}}</code> · Tenant <strong data-tenant-id="{{.TenantID}}">{{.TenantID}}</strong> ·
        Committed Version <strong data-committed-version="{{.DocVersion}}" data-doc-version="{{.DocVersion}}">v{{.DocVersion}}</strong> ·
        Last saved by <span data-updated-by="{{.UpdatedBy}}">{{.UpdatedBy}}</span> ·
        Viewing as <span data-viewer-user="{{.ViewerUser}}">{{.ViewerUser}}</span>
      </p>
    </div>
    <div style="display:flex;gap:0.5rem;align-items:center;">
      <span class="live-badge" data-status-badge="{{.Status}}">{{.Status}}</span>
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

  {{if .ConflictNotice}}
  <div class="live-alert live-alert-conflict" role="alert" data-testid="conflict-banner" style="margin-top:0.75rem;padding:0.75rem;border:1px solid #dc2626;background:#fef2f2;color:#991b1b;border-radius:0.5rem;">
    <strong>Concurrent Edit Conflict:</strong> <span data-conflict-text>{{.ConflictNotice}}</span>
  </div>
  {{end}}

  {{if .FlashNotice}}
  <div class="live-alert live-alert-success" role="status" data-testid="flash-banner" style="margin-top:0.75rem;padding:0.75rem;border:1px solid #16a34a;background:#f0fdf4;color:#166534;border-radius:0.5rem;">
    <span data-flash-text>{{.FlashNotice}}</span>
  </div>
  {{end}}

  <form method="POST" action="/_live/action" live:submit="Save" style="margin-top:1rem;display:grid;gap:0.875rem;" novalidate>
    {{.FallbackInputs}}
    <input type="hidden" name="expected_version" value="{{.DocVersion}}" data-live-force-sync="true">

    <div class="live-field">
      <label for="doc-title-input">Title</label>
      <input
        id="doc-title-input"
        name="title"
        type="text"
        value="{{.Title}}"
        required
        minlength="4"
        maxlength="120"
        {{if .TitleError}}aria-invalid="true" aria-describedby="live-err-title"{{end}}
      >
      {{if .TitleError}}
      <p id="live-err-title" class="live-error" role="alert" data-error-for="title">{{.TitleError}}</p>
      {{end}}
    </div>

    <div style="display:grid;grid-template-columns:1fr 1fr;gap:0.875rem;">
      <div class="live-field">
        <label for="field-status-{{.DocID}}">Workflow Status</label>
        <select
          id="field-status-{{.DocID}}"
          name="status"
          {{if .StatusError}}aria-invalid="true" aria-describedby="err-status-{{.DocID}}"{{end}}
        >
          <option value="draft" {{if eq .Status "draft"}}selected{{end}}>Draft</option>
          <option value="in_review" {{if eq .Status "in_review"}}selected{{end}}>In Review</option>
          <option value="published" {{if eq .Status "published"}}selected{{end}}>Published</option>
          <option value="resolved" {{if eq .Status "resolved"}}selected{{end}}>Resolved</option>
        </select>
        {{if .StatusError}}
        <p id="err-status-{{.DocID}}" class="live-error" role="alert" data-error-for="status">{{.StatusError}}</p>
        {{end}}
      </div>

      <div class="live-field">
        <label for="field-severity-{{.DocID}}">Severity</label>
        <select
          id="field-severity-{{.DocID}}"
          name="severity"
          {{if .SeverityError}}aria-invalid="true" aria-describedby="err-severity-{{.DocID}}"{{end}}
        >
          <option value="low" {{if eq .Severity "low"}}selected{{end}}>Low</option>
          <option value="medium" {{if eq .Severity "medium"}}selected{{end}}>Medium</option>
          <option value="high" {{if eq .Severity "high"}}selected{{end}}>High</option>
          <option value="critical" {{if eq .Severity "critical"}}selected{{end}}>Critical</option>
        </select>
        {{if .SeverityError}}
        <p id="err-severity-{{.DocID}}" class="live-error" role="alert" data-error-for="severity">{{.SeverityError}}</p>
        {{end}}
      </div>
    </div>

    <div class="live-field">
      <label for="field-summary-{{.DocID}}">Executive Summary</label>
      <textarea
        id="field-summary-{{.DocID}}"
        name="summary"
        rows="3"
        required
        minlength="10"
        maxlength="2000"
        {{if .SummaryError}}aria-invalid="true" aria-describedby="err-summary-{{.DocID}}"{{end}}
      >{{.Summary}}</textarea>
      {{if .SummaryError}}
      <p id="err-summary-{{.DocID}}" class="live-error" role="alert" data-error-for="summary">{{.SummaryError}}</p>
      {{end}}
    </div>

    <div class="live-field">
      <label for="field-notes-{{.DocID}}">Scratch / Operator Notes (Unrelated pending input test field)</label>
      <input
        id="field-notes-{{.DocID}}"
        name="notes"
        type="text"
        value="{{.Notes}}"
        placeholder="Type pending input here while receiving live broadcasts"
      >
    </div>

    <div style="display:flex;gap:0.75rem;align-items:center;">
      <button type="submit" class="live-btn live-btn-primary" data-live-loading data-live-optimistic-text="Saving...">
        Save Changes (v{{.DocVersion}})
      </button>
      <button type="button" class="live-btn" live:click="QuickStatus('published')" data-testid="quick-publish">
        Publish Immediately
      </button>
      <span class="live-muted" data-save-count="{{.SaveCount}}">Commits in session: {{.SaveCount}}</span>
    </div>
  </form>
  <section class="live-streams-panel" style="margin-top:1rem;display:grid;gap:0.5rem;">
    <div data-live-stream-id="ai-summary-stream" data-testid="ai-summary-stream" class="live-ai-stream"></div>
    <ul id="audit-log-stream" data-live-stream="audit_log" data-testid="audit-log-stream" style="margin:0;padding-left:1.25rem;"></ul>
  </section>
</section>`

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func paramString(m map[string]any, key, fallback string) string {
	if m == nil {
		return fallback
	}
	v, ok := m[key]
	if !ok || v == nil {
		return fallback
	}
	return fmt.Sprint(v)
}
