package editor

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed assets/rawgo-editor.js assets/rawgo-editor.css
var embeddedAssets embed.FS

// AssetsFS returns the embedded filesystem containing rawgo-editor.js and rawgo-editor.css.
func AssetsFS() embed.FS {
	return embeddedAssets
}

// ValidateDocumentID verifies that id is a safe, non-empty identifier free of path traversal,
// directory separators, NUL bytes, or leading dots.
func ValidateDocumentID(id string) error {
	if len(id) == 0 || len(id) > 128 {
		return fmt.Errorf("%w: length must be 1..128 bytes", ErrInvalidDocumentID)
	}
	if id == "." || id == ".." || strings.HasPrefix(id, ".") {
		return fmt.Errorf("%w: %q cannot start with '.'", ErrInvalidDocumentID, id)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '-' && c != '_' && c != '.' {
			return fmt.Errorf("%w: illegal character %q in %q", ErrInvalidDocumentID, c, id)
		}
	}
	if strings.Contains(id, "..") {
		return fmt.Errorf("%w: '..' sequence not allowed in %q", ErrInvalidDocumentID, id)
	}
	return nil
}

// Document represents a persisted, revision-tracked editor document.
type Document struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Mode        Mode              `json:"mode"`
	Language    string            `json:"language,omitempty"`
	Content     string            `json:"content"`
	RichContent *RichDocument     `json:"richContent,omitempty"`
	Blocks      []StudioBlock     `json:"blocks,omitempty"`
	Revision    int64             `json:"revision"`
	Version     int64             `json:"version,omitempty"`
	ETag        string            `json:"etag"`
	UpdatedAt   time.Time         `json:"updatedAt"`
	UpdatedBy   string            `json:"updatedBy,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// Clone returns a deep copy of Document.
func (d Document) Clone() Document {
	cp := d
	if d.RichContent != nil {
		raw, err := json.Marshal(d.RichContent)
		if err == nil {
			var rd RichDocument
			if json.Unmarshal(raw, &rd) == nil {
				cp.RichContent = &rd
			}
		}
	}
	if len(d.Blocks) > 0 {
		raw, err := json.Marshal(d.Blocks)
		if err == nil {
			var blks []StudioBlock
			if json.Unmarshal(raw, &blks) == nil {
				cp.Blocks = blks
			}
		}
	}
	if d.Metadata != nil {
		cp.Metadata = make(map[string]string, len(d.Metadata))
		for k, v := range d.Metadata {
			cp.Metadata[k] = v
		}
	}
	return cp
}

// ComputeETag computes a deterministic SHA-256 ETag for a document state.
func ComputeETag(mode Mode, revision int64, content string, rich *RichDocument) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s:%d:", mode, revision)
	_, _ = h.Write([]byte(content))
	if rich != nil {
		if raw, err := json.Marshal(rich); err == nil {
			_, _ = h.Write(raw)
		}
	}
	return `"` + hex.EncodeToString(h.Sum(nil))[:24] + `"`
}

// DiffLineKind classifies a line in a conflict diff.
type DiffLineKind string

const (
	DiffContext DiffLineKind = "context"
	DiffDelete  DiffLineKind = "delete"
	DiffInsert  DiffLineKind = "insert"
)

// DiffLine represents a single line in a line-by-line comparison between server and client content.
type DiffLine struct {
	Kind       DiffLineKind `json:"kind"`
	ServerLine int          `json:"serverLine,omitempty"`
	ClientLine int          `json:"clientLine,omitempty"`
	Text       string       `json:"text"`
}

// ConflictReport provides structured details when a save fails due to an optimistic concurrency conflict.
type ConflictReport struct {
	DocumentID           string        `json:"documentId"`
	BaseRevision         int64         `json:"baseRevision"`
	CurrentRevision      int64         `json:"currentRevision"`
	CurrentDocument      Document      `json:"currentDocument"`
	AttemptedContent     string        `json:"attemptedContent"`
	AttemptedRichContent *RichDocument `json:"attemptedRichContent,omitempty"`
	Diff                 []DiffLine    `json:"diff"`
}

// ComputeLineDiff computes a line-level LCS diff transforming serverContent into clientContent.
func ComputeLineDiff(serverContent, clientContent string) []DiffLine {
	sLines := strings.Split(NormalizeNewlines(serverContent), "\n")
	cLines := strings.Split(NormalizeNewlines(clientContent), "\n")
	// Bound LCS matrix size for very large documents to avoid quadratic blowup
	if len(sLines)*len(cLines) > 250_000 {
		return []DiffLine{
			{Kind: DiffDelete, ServerLine: 1, Text: fmt.Sprintf("(%d lines on server)", len(sLines))},
			{Kind: DiffInsert, ClientLine: 1, Text: fmt.Sprintf("(%d lines on client)", len(cLines))},
		}
	}
	m, n := len(sLines), len(cLines)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if sLines[i] == cLines[j] {
				dp[i][j] = 1 + dp[i+1][j+1]
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	var out []DiffLine
	i, j := 0, 0
	for i < m && j < n {
		if sLines[i] == cLines[j] {
			out = append(out, DiffLine{Kind: DiffContext, ServerLine: i + 1, ClientLine: j + 1, Text: sLines[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			out = append(out, DiffLine{Kind: DiffDelete, ServerLine: i + 1, Text: sLines[i]})
			i++
		} else {
			out = append(out, DiffLine{Kind: DiffInsert, ClientLine: j + 1, Text: cLines[j]})
			j++
		}
	}
	for i < m {
		out = append(out, DiffLine{Kind: DiffDelete, ServerLine: i + 1, Text: sLines[i]})
		i++
	}
	for j < n {
		out = append(out, DiffLine{Kind: DiffInsert, ClientLine: j + 1, Text: cLines[j]})
		j++
	}
	return out
}

// SaveRequest describes an explicit save or autosave request against a DocumentStore.
type SaveRequest struct {
	ID             string            `json:"id"`
	Title          string            `json:"title,omitempty"`
	Mode           Mode              `json:"mode,omitempty"`
	Language       string            `json:"language,omitempty"`
	Content        string            `json:"content"`
	RichContent    *RichDocument     `json:"richContent,omitempty"`
	BaseRevision   int64             `json:"baseRevision"`
	ForceOverwrite bool              `json:"forceOverwrite,omitempty"`
	ClientSaveSeq  int64             `json:"clientSaveSeq,omitempty"`
	ActorID        string            `json:"actorId,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// SaveResult returns the committed Document and echoes the ClientSaveSeq so the client
// can correlate out-of-order autosave responses without marking newer unsaved edits clean.
type SaveResult struct {
	Document      Document        `json:"document"`
	ClientSaveSeq int64           `json:"clientSaveSeq"`
	Conflict      *ConflictReport `json:"conflict,omitempty"`
}

// DocumentStore defines the persistence contract for revisioned editor documents.
type DocumentStore interface {
	Load(ctx context.Context, id string) (Document, error)
	Save(ctx context.Context, req SaveRequest) (SaveResult, error)
	List(ctx context.Context) ([]Document, error)
	History(ctx context.Context, id string) ([]Document, error)
	Delete(ctx context.Context, id string) error
}

// MemoryStore is a concurrency-safe in-memory DocumentStore with bounded per-document revision history.
type MemoryStore struct {
	mu         sync.RWMutex
	docs       map[string]Document
	history    map[string][]Document
	maxBytes   int
	maxHistory int
}

// NewMemoryStore creates a MemoryStore enforcing maxBytes per document (default 2 MiB).
func NewMemoryStore(maxBytes int) *MemoryStore {
	if maxBytes <= 0 {
		maxBytes = 2 * 1024 * 1024
	}
	return &MemoryStore{
		docs:       make(map[string]Document),
		history:    make(map[string][]Document),
		maxBytes:   maxBytes,
		maxHistory: 50,
	}
}

// Load retrieves a document by ID.
func (s *MemoryStore) Load(ctx context.Context, id string) (Document, error) {
	if err := ctx.Err(); err != nil {
		return Document{}, err
	}
	if err := ValidateDocumentID(id); err != nil {
		return Document{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	doc, ok := s.docs[id]
	if !ok {
		return Document{}, ErrDocumentNotFound
	}
	return doc.Clone(), nil
}

// Save validates and commits req, enforcing optimistic concurrency against BaseRevision unless ForceOverwrite is true.
func (s *MemoryStore) Save(ctx context.Context, req SaveRequest) (SaveResult, error) {
	if err := ctx.Err(); err != nil {
		return SaveResult{}, err
	}
	if err := ValidateDocumentID(req.ID); err != nil {
		return SaveResult{}, err
	}
	if !utf8.ValidString(req.Content) || !utf8.ValidString(req.Title) {
		return SaveResult{}, ErrInvalidUTF8
	}
	normContent := NormalizeNewlines(req.Content)
	if len(normContent) > s.maxBytes {
		return SaveResult{}, fmt.Errorf("%w: %d > %d", ErrDocumentTooLarge, len(normContent), s.maxBytes)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, exists := s.docs[req.ID]
	mode := req.Mode
	if mode == "" {
		if exists {
			mode = existing.Mode
		} else {
			mode = ModeCode
		}
	}
	if !ValidMode(mode) {
		return SaveResult{}, fmt.Errorf("%w: %q", ErrInvalidMode, mode)
	}

	var normRich *RichDocument
	if mode == ModeRichText {
		if req.RichContent != nil {
			cp := *req.RichContent
			if err := cp.ValidateAndNormalize(); err != nil {
				return SaveResult{}, err
			}
			normRich = &cp
			if normContent == "" {
				normContent, _ = RichToMarkdown(normRich)
			}
		} else if strings.TrimSpace(normContent) != "" && strings.HasPrefix(strings.TrimSpace(normContent), "{") {
			parsed, err := ParseRichDocument([]byte(normContent))
			if err != nil {
				return SaveResult{}, err
			}
			normRich = parsed
		} else {
			imported, err := ImportRichHTML("<p>" + html.EscapeString(normContent) + "</p>")
			if err != nil {
				return SaveResult{}, err
			}
			normRich = imported
		}
		rawRich, err := json.Marshal(normRich)
		if err != nil {
			return SaveResult{}, err
		}
		if len(rawRich) > s.maxBytes {
			return SaveResult{}, fmt.Errorf("%w: rich document %d > %d", ErrDocumentTooLarge, len(rawRich), s.maxBytes)
		}
	}

	if exists && !req.ForceOverwrite && req.BaseRevision != existing.Revision {
		serverCompare := existing.Content
		clientCompare := normContent
		if mode == ModeRichText && existing.RichContent != nil && normRich != nil {
			sBytes, _ := json.MarshalIndent(existing.RichContent, "", "  ")
			cBytes, _ := json.MarshalIndent(normRich, "", "  ")
			serverCompare = string(sBytes)
			clientCompare = string(cBytes)
		}
		conflict := &ConflictReport{
			DocumentID:           req.ID,
			BaseRevision:         req.BaseRevision,
			CurrentRevision:      existing.Revision,
			CurrentDocument:      existing.Clone(),
			AttemptedContent:     normContent,
			AttemptedRichContent: normRich,
			Diff:                 ComputeLineDiff(serverCompare, clientCompare),
		}
		return SaveResult{
			Document:      existing.Clone(),
			ClientSaveSeq: req.ClientSaveSeq,
			Conflict:      conflict,
		}, ErrRevisionConflict
	}

	nextRev := int64(1)
	if exists {
		nextRev = existing.Revision + 1
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		if exists && existing.Title != "" {
			title = existing.Title
		} else {
			title = req.ID
		}
	}
	lang := strings.TrimSpace(req.Language)
	if lang == "" && exists {
		lang = existing.Language
	}
	meta := make(map[string]string)
	if exists && existing.Metadata != nil {
		for k, v := range existing.Metadata {
			meta[k] = v
		}
	}
	for k, v := range req.Metadata {
		meta[k] = v
	}

	now := time.Now().UTC()
	committed := Document{
		ID:          req.ID,
		Title:       title,
		Mode:        mode,
		Language:    lang,
		Content:     normContent,
		RichContent: normRich,
		Revision:    nextRev,
		Version:     nextRev,
		ETag:        ComputeETag(mode, nextRev, normContent, normRich),
		UpdatedAt:   now,
		UpdatedBy:   req.ActorID,
		Metadata:    meta,
	}
	PopulateStudioFields(&committed)
	s.docs[req.ID] = committed.Clone()
	hist := append(s.history[req.ID], committed.Clone())
	if len(hist) > s.maxHistory {
		hist = append([]Document(nil), hist[len(hist)-s.maxHistory:]...)
	}
	s.history[req.ID] = hist

	return SaveResult{
		Document:      committed.Clone(),
		ClientSaveSeq: req.ClientSaveSeq,
	}, nil
}

// List returns all stored documents ordered by ID.
func (s *MemoryStore) List(ctx context.Context) ([]Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Document, 0, len(s.docs))
	for _, doc := range s.docs {
		out = append(out, doc.Clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// History returns the revision snapshots for id in chronological order.
func (s *MemoryStore) History(ctx context.Context, id string) ([]Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ValidateDocumentID(id); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list, ok := s.history[id]
	if !ok {
		return nil, ErrDocumentNotFound
	}
	out := make([]Document, len(list))
	for i, d := range list {
		out[i] = d.Clone()
	}
	return out, nil
}

// Delete removes a document by ID.
func (s *MemoryStore) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ValidateDocumentID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.docs[id]; !ok {
		return ErrDocumentNotFound
	}
	delete(s.docs, id)
	delete(s.history, id)
	return nil
}

// FileStore persists revisioned editor documents as atomic JSON files inside a bounded root directory.
type FileStore struct {
	mu      sync.Mutex
	rootDir string
	mem     *MemoryStore
}

// NewFileStore creates or opens a FileStore rooted at rootDir.
func NewFileStore(rootDir string, maxBytes int) (*FileStore, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absRoot, 0o750); err != nil {
		return nil, err
	}
	fs := &FileStore{
		rootDir: absRoot,
		mem:     NewMemoryStore(maxBytes),
	}
	entries, err := os.ReadDir(absRoot)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if ValidateDocumentID(id) != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(absRoot, entry.Name()))
		if err != nil {
			continue
		}
		var doc Document
		if json.Unmarshal(data, &doc) == nil && ValidateDocumentID(doc.ID) == nil {
			fs.mem.docs[doc.ID] = doc.Clone()
			fs.mem.history[doc.ID] = []Document{doc.Clone()}
		}
	}
	return fs, nil
}

func (f *FileStore) safePath(id string) (string, error) {
	if err := ValidateDocumentID(id); err != nil {
		return "", err
	}
	clean := filepath.Clean(filepath.Join(f.rootDir, id+".json"))
	rel, err := filepath.Rel(f.rootDir, clean)
	if err != nil || strings.HasPrefix(rel, "..") || strings.ContainsRune(rel, filepath.Separator) {
		return "", ErrInvalidDocumentID
	}
	return clean, nil
}

// Load retrieves a document from FileStore.
func (f *FileStore) Load(ctx context.Context, id string) (Document, error) {
	return f.mem.Load(ctx, id)
}

// Save commits req to memory and atomically writes the JSON snapshot to disk.
func (f *FileStore) Save(ctx context.Context, req SaveRequest) (SaveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	targetPath, err := f.safePath(req.ID)
	if err != nil {
		return SaveResult{}, err
	}
	res, err := f.mem.Save(ctx, req)
	if err != nil {
		return res, err
	}
	raw, err := json.MarshalIndent(res.Document, "", "  ")
	if err != nil {
		return SaveResult{}, err
	}
	tmpPath := targetPath + ".tmp"
	if err := os.WriteFile(tmpPath, raw, 0o640); err != nil {
		return SaveResult{}, err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return SaveResult{}, err
	}
	return res, nil
}

// List returns all documents in FileStore.
func (f *FileStore) List(ctx context.Context) ([]Document, error) {
	return f.mem.List(ctx)
}

// History returns the in-session revision history for id.
func (f *FileStore) History(ctx context.Context, id string) ([]Document, error) {
	return f.mem.History(ctx, id)
}

// Delete removes a document from memory and disk.
func (f *FileStore) Delete(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	targetPath, err := f.safePath(id)
	if err != nil {
		return err
	}
	if err := f.mem.Delete(ctx, id); err != nil {
		return err
	}
	_ = os.Remove(targetPath)
	return nil
}

// ServerConfig configures the HTTP Handler for rawgo-editor.
type ServerConfig struct {
	// Prefix is the URL route prefix (e.g. "/editor"). Defaults to "/editor".
	Prefix string
	// Store is the backing DocumentStore. Defaults to NewMemoryStore(2 MiB).
	Store DocumentStore
	// Registry is the ExtensionRegistry. Defaults to DefaultRegistry().
	Registry *ExtensionRegistry
	// MaxRequestBytes bounds incoming JSON request bodies (default 2 MiB).
	MaxRequestBytes int64
	// Authorizer optionally validates authentication/authorization for requests.
	Authorizer func(r *http.Request, action, documentID string) error
	// CSRFValidator optionally validates CSRF tokens on mutating requests (POST, PUT, DELETE).
	CSRFValidator func(r *http.Request) error
}

// Server implements http.Handler to serve rawgo-editor's embedded frontend assets,
// document load/save/conflict endpoints, safe Markdown/Rich-Text previews, and paste sanitization.
type Server struct {
	prefix        string
	store         DocumentStore
	registry      *ExtensionRegistry
	maxReqBytes   int64
	authorizer    func(r *http.Request, action, documentID string) error
	csrfValidator func(r *http.Request) error
}

// NewServer creates a configured editor HTTP Server.
func NewServer(cfg ServerConfig) *Server {
	prefix := strings.TrimRight(strings.TrimSpace(cfg.Prefix), "/")
	if prefix == "" {
		prefix = "/editor"
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	store := cfg.Store
	if store == nil {
		store = NewMemoryStore(2 * 1024 * 1024)
	}
	reg := cfg.Registry
	if reg == nil {
		reg = DefaultRegistry()
	}
	maxBytes := cfg.MaxRequestBytes
	if maxBytes <= 0 {
		maxBytes = 2 * 1024 * 1024
	}
	return &Server{
		prefix:        prefix,
		store:         store,
		registry:      reg,
		maxReqBytes:   maxBytes,
		authorizer:    cfg.Authorizer,
		csrfValidator: cfg.CSRFValidator,
	}
}

// Store returns the Server's underlying DocumentStore.
func (s *Server) Store() DocumentStore {
	return s.store
}

// Prefix returns the Server's normalized route prefix.
func (s *Server) Prefix() string {
	return s.prefix
}

// ServeHTTP dispatches editor asset and API requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")

	rel := strings.TrimPrefix(r.URL.Path, s.prefix)
	if rel == "" {
		rel = "/"
	}

	// 1. Static embedded assets
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		switch rel {
		case "/assets/rawgo-editor.js":
			data, _ := embeddedAssets.ReadFile("assets/rawgo-editor.js")
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=300")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(data)
			}
			return
		case "/assets/rawgo-editor.css":
			data, _ := embeddedAssets.ReadFile("assets/rawgo-editor.css")
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=300")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(data)
			}
			return
		}
	}

	// CSRF verification on state-mutating methods
	if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
		if s.csrfValidator != nil {
			if err := s.csrfValidator(r); err != nil {
				writeJSON(w, http.StatusForbidden, map[string]any{
					"ok":    false,
					"error": map[string]any{"code": "CSRF_FORBIDDEN", "message": err.Error()},
				})
				return
			}
		}
	}

	// 2. Preview endpoint (POST <prefix>/preview)
	if rel == "/preview" && r.Method == http.MethodPost {
		s.handlePreview(w, r)
		return
	}

	// 3. Sanitize / Import endpoint (POST <prefix>/sanitize)
	if rel == "/sanitize" && r.Method == http.MethodPost {
		s.handleSanitize(w, r)
		return
	}

	// 4. Completions & Diagnostics endpoint (GET <prefix>/completions)
	if rel == "/completions" && r.Method == http.MethodGet {
		lang := r.URL.Query().Get("language")
		prefix := r.URL.Query().Get("prefix")
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"completions": LexicalCompletions(lang, prefix),
		})
		return
	}

	// 4b. Studio Definitions endpoint (GET <prefix>/definitions and GET <prefix>/definitions/{id})
	if rel == "/definitions" && r.Method == http.MethodGet {
		s.handleDefinitions(w, r, "")
		return
	}
	if strings.HasPrefix(rel, "/definitions/") && r.Method == http.MethodGet {
		defID := strings.TrimPrefix(rel, "/definitions/")
		s.handleDefinitions(w, r, defID)
		return
	}

	// 5. Document collection & item endpoints (<prefix>/documents and <prefix>/documents/{id})
	if rel == "/documents" && r.Method == http.MethodGet {
		if s.authorizer != nil {
			if err := s.authorizer(r, "list", ""); err != nil {
				writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": map[string]any{"code": "FORBIDDEN", "message": err.Error()}})
				return
			}
		}
		docs, err := s.store.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": map[string]any{"code": "STORE_ERROR", "message": err.Error()}})
			return
		}
		for i := range docs {
			PopulateStudioFields(&docs[i])
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "documents": docs})
		return
	}

	if strings.HasPrefix(rel, "/documents/") {
		rest := strings.TrimPrefix(rel, "/documents/")
		parts := strings.Split(rest, "/")
		docID := parts[0]
		if err := ValidateDocumentID(docID); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":    false,
				"error": map[string]any{"code": "INVALID_DOCUMENT_ID", "message": err.Error()},
			})
			return
		}

		if len(parts) == 2 && parts[1] == "history" && r.Method == http.MethodGet {
			if s.authorizer != nil {
				if err := s.authorizer(r, "read", docID); err != nil {
					writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": map[string]any{"code": "FORBIDDEN", "message": err.Error()}})
					return
				}
			}
			hist, err := s.store.History(r.Context(), docID)
			if err != nil {
				status := http.StatusInternalServerError
				if errors.Is(err, ErrDocumentNotFound) {
					status = http.StatusNotFound
				}
				writeJSON(w, status, map[string]any{"ok": false, "error": map[string]any{"code": "HISTORY_ERROR", "message": err.Error()}})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "history": hist})
			return
		}

		if len(parts) == 2 && parts[1] == "ops" && r.Method == http.MethodPost {
			s.handleDocumentOps(w, r, docID)
			return
		}

		if len(parts) == 1 {
			switch r.Method {
			case http.MethodGet:
				s.handleDocumentGet(w, r, docID)
				return
			case http.MethodPut, http.MethodPost:
				s.handleDocumentSave(w, r, docID)
				return
			case http.MethodDelete:
				s.handleDocumentDelete(w, r, docID)
				return
			}
		}
	}

	// 6. Studio shorthand endpoints (<prefix>/{id} and <prefix>/{id}/ops)
	if rel != "/" && strings.HasPrefix(rel, "/") {
		parts := strings.Split(strings.TrimPrefix(rel, "/"), "/")
		if len(parts) >= 1 && ValidateDocumentID(parts[0]) == nil {
			docID := parts[0]
			if len(parts) == 2 && parts[1] == "ops" && r.Method == http.MethodPost {
				s.handleDocumentOps(w, r, docID)
				return
			}
			if len(parts) == 1 {
				switch r.Method {
				case http.MethodGet:
					s.handleDocumentGet(w, r, docID)
					return
				case http.MethodPut, http.MethodPost:
					s.handleDocumentSave(w, r, docID)
					return
				case http.MethodDelete:
					s.handleDocumentDelete(w, r, docID)
					return
				}
			}
		}
	}

	writeJSON(w, http.StatusNotFound, map[string]any{
		"ok":    false,
		"error": map[string]any{"code": "NOT_FOUND", "message": "editor endpoint not found"},
	})
}

func (s *Server) handleDocumentGet(w http.ResponseWriter, r *http.Request, docID string) {
	if s.authorizer != nil {
		if err := s.authorizer(r, "read", docID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": map[string]any{"code": "FORBIDDEN", "message": err.Error()}})
			return
		}
	}
	doc, err := s.store.Load(r.Context(), docID)
	if err != nil {
		status := http.StatusInternalServerError
		code := "LOAD_FAILED"
		if errors.Is(err, ErrDocumentNotFound) {
			status = http.StatusNotFound
			code = "DOCUMENT_NOT_FOUND"
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": map[string]any{"code": code, "message": err.Error()}})
		return
	}
	PopulateStudioFields(&doc)
	w.Header().Set("ETag", doc.ETag)
	previewHTML := ""
	switch doc.Mode {
	case ModeMarkdown:
		previewHTML = RenderMarkdown(doc.Content)
	case ModeRichText:
		if doc.RichContent != nil {
			previewHTML, _ = RenderRichHTML(doc.RichContent)
		}
	case ModeCode:
		previewHTML = HighlightCode(doc.Language, doc.Content)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"document":    doc,
		"previewHtml": previewHTML,
		"diagnostics": AnalyzeDiagnosticsWithRegistry(s.registry, doc.Language, doc.Content),
	})
}

func (s *Server) handleDocumentSave(w http.ResponseWriter, r *http.Request, docID string) {
	if s.authorizer != nil {
		if err := s.authorizer(r, "write", docID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": map[string]any{"code": "FORBIDDEN", "message": err.Error()}})
			return
		}
	}
	body, ok := s.readBoundedBody(w, r)
	if !ok {
		return
	}
	var req SaveRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"error": map[string]any{"code": "INVALID_JSON", "message": err.Error()},
		})
		return
	}
	req.ID = docID
	res, err := s.store.Save(r.Context(), req)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"ok":            false,
				"clientSaveSeq": res.ClientSaveSeq,
				"conflict":      res.Conflict,
				"error": map[string]any{
					"code":    "REVISION_CONFLICT",
					"message": err.Error(),
				},
			})
			return
		}
		status := http.StatusBadRequest
		if errors.Is(err, ErrDocumentTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeJSON(w, status, map[string]any{
			"ok":            false,
			"clientSaveSeq": req.ClientSaveSeq,
			"error": map[string]any{
				"code":    "SAVE_FAILED",
				"message": err.Error(),
			},
		})
		return
	}
	PopulateStudioFields(&res.Document)
	w.Header().Set("ETag", res.Document.ETag)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"document":      res.Document,
		"clientSaveSeq": res.ClientSaveSeq,
	})
}

func (s *Server) handleDocumentDelete(w http.ResponseWriter, r *http.Request, docID string) {
	if s.authorizer != nil {
		if err := s.authorizer(r, "delete", docID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": map[string]any{"code": "FORBIDDEN", "message": err.Error()}})
			return
		}
	}
	if err := s.store.Delete(r.Context(), docID); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, ErrDocumentNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": map[string]any{"code": "DELETE_FAILED", "message": err.Error()}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	body, ok := s.readBoundedBody(w, r)
	if !ok {
		return
	}
	var payload struct {
		Mode        Mode          `json:"mode"`
		Language    string        `json:"language"`
		Content     string        `json:"content"`
		RichContent *RichDocument `json:"richContent,omitempty"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "INVALID_JSON", "message": err.Error()}})
		return
	}
	if payload.Mode == "" {
		payload.Mode = ModeMarkdown
	}
	var (
		renderedHTML string
		markdownOut  string
		diags        []Diagnostic
		err          error
	)
	switch payload.Mode {
	case ModeMarkdown:
		renderedHTML = RenderMarkdown(payload.Content)
	case ModeRichText:
		doc := payload.RichContent
		if doc == nil {
			doc, err = ParseRichDocument([]byte(payload.Content))
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "INVALID_RICH_DOCUMENT", "message": err.Error()}})
			return
		}
		renderedHTML, err = RenderRichHTML(doc)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "INVALID_RICH_DOCUMENT", "message": err.Error()}})
			return
		}
		markdownOut, _ = RichToMarkdown(doc)
	case ModeCode, ModePlainText:
		renderedHTML = HighlightCode(payload.Language, payload.Content)
		diags = AnalyzeDiagnosticsWithRegistry(s.registry, payload.Language, payload.Content)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "INVALID_MODE", "message": ErrInvalidMode.Error()}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"html":        renderedHTML,
		"markdown":    markdownOut,
		"diagnostics": diags,
	})
}

func (s *Server) handleSanitize(w http.ResponseWriter, r *http.Request) {
	body, ok := s.readBoundedBody(w, r)
	if !ok {
		return
	}
	var payload struct {
		HTML string `json:"html"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "INVALID_JSON", "message": err.Error()}})
		return
	}
	doc, err := ImportRichHTML(payload.HTML)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "SANITIZE_FAILED", "message": err.Error()}})
		return
	}
	safeHTML, _ := RenderRichHTML(doc)
	md, _ := RichToMarkdown(doc)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"richDocument": doc,
		"html":         safeHTML,
		"markdown":     md,
	})
}

func (s *Server) readBoundedBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	limited := io.LimitReader(r.Body, s.maxReqBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "READ_ERROR", "message": err.Error()}})
		return nil, false
	}
	if int64(len(data)) > s.maxReqBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"ok":    false,
			"error": map[string]any{"code": "PAYLOAD_TOO_LARGE", "message": ErrDocumentTooLarge.Error()},
		})
		return nil, false
	}
	return data, true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// TextareaWidgetConfig configures server-side rendering of a progressively enhanced <textarea> form field.
type TextareaWidgetConfig struct {
	ID            string
	Name          string
	Label         string
	Value         string
	Mode          Mode
	Language      string
	DocumentID    string
	Endpoint      string
	ReadOnly      bool
	AutosaveMs    int
	StorageScope  string
	DisableDrafts bool
	Rows          int
}

// RenderTextareaWidget renders a semantic, accessible HTML <label> + <textarea> baseline
// annotated with `data-rawgo-editor` attributes so the page functions natively as a standard HTML form
// control even without JavaScript, and progressively upgrades into a full RawGoEditor instance when JS loads.
func RenderTextareaWidget(cfg TextareaWidgetConfig) string {
	id := sanitizeTokenIdent(cfg.ID)
	if id == "" {
		id = "rawgo-editor-field"
	}
	name := cfg.Name
	if name == "" {
		name = "content"
	}
	label := cfg.Label
	if label == "" {
		label = "Document Content"
	}
	mode := cfg.Mode
	if !ValidMode(mode) {
		mode = ModeMarkdown
	}
	rows := cfg.Rows
	if rows <= 0 {
		rows = 12
	}
	var sb strings.Builder
	sb.WriteString(`<div class="rge-form-field">`)
	sb.WriteString(`<label class="rge-form-label" for="`)
	sb.WriteString(html.EscapeString(id))
	sb.WriteString(`">`)
	sb.WriteString(html.EscapeString(label))
	sb.WriteString(`</label>`)
	sb.WriteString(`<textarea id="`)
	sb.WriteString(html.EscapeString(id))
	sb.WriteString(`" name="`)
	sb.WriteString(html.EscapeString(name))
	sb.WriteString(`" rows="`)
	sb.WriteString(fmt.Sprintf("%d", rows))
	sb.WriteString(`" data-rawgo-editor="true" data-mode="`)
	sb.WriteString(html.EscapeString(string(mode)))
	sb.WriteString(`"`)
	if cfg.Language != "" {
		sb.WriteString(` data-language="`)
		sb.WriteString(html.EscapeString(cfg.Language))
		sb.WriteString(`"`)
	}
	if cfg.DocumentID != "" {
		sb.WriteString(` data-document-id="`)
		sb.WriteString(html.EscapeString(cfg.DocumentID))
		sb.WriteString(`"`)
	}
	if cfg.Endpoint != "" {
		sb.WriteString(` data-endpoint="`)
		sb.WriteString(html.EscapeString(cfg.Endpoint))
		sb.WriteString(`"`)
	}
	if cfg.AutosaveMs > 0 {
		sb.WriteString(fmt.Sprintf(` data-autosave-ms="%d"`, cfg.AutosaveMs))
	}
	if cfg.StorageScope != "" {
		sb.WriteString(` data-storage-scope="`)
		sb.WriteString(html.EscapeString(cfg.StorageScope))
		sb.WriteString(`"`)
	}
	if cfg.DisableDrafts {
		sb.WriteString(` data-recover-draft="false"`)
	}
	if cfg.ReadOnly {
		sb.WriteString(` readonly`)
	}
	sb.WriteString(`>`)
	sb.WriteString(html.EscapeString(cfg.Value))
	sb.WriteString(`</textarea></div>`)
	return sb.String()
}
