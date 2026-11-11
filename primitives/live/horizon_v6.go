package live

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// Horizon v0.6 Frontier 1: Server-Driven Virtualized Viewport (100,000+ Rows)
// ============================================================================

// VirtualSlice holds the computed window geometry and visible items for a
// server-driven virtualized viewport.
type VirtualSlice[T any] struct {
	TotalRows      int   `json:"totalRows"`
	RowHeightPx    int   `json:"rowHeightPx"`
	StartIndex     int   `json:"startIndex"`
	EndIndex       int   `json:"endIndex"`
	TopSpacerPx    int   `json:"topSpacerPx"`
	BottomSpacerPx int   `json:"bottomSpacerPx"`
	TotalHeightPx  int   `json:"totalHeightPx"`
	ViewportPx     int   `json:"viewportPx"`
	Items          []T   `json:"items"`
	RowIndices     []int `json:"rowIndices"` // 1-based ARIA row indices
}

// LiveVirtualViewport manages O(visibleRows) DOM virtualization over arbitrarily
// large server-side datasets (e.g., 100,000+ rows).
type LiveVirtualViewport[T any] struct {
	TotalRows    int
	RowHeightPx  int
	VisibleRows  int
	OverscanRows int
	FetchSlice   func(start, count int) []T
}

// NewLiveVirtualViewport creates a server-driven virtualized viewport calculator.
func NewLiveVirtualViewport[T any](totalRows, rowHeightPx, visibleRows, overscanRows int, fetchFn func(start, count int) []T) *LiveVirtualViewport[T] {
	if rowHeightPx <= 0 {
		rowHeightPx = 36
	}
	if visibleRows <= 0 {
		visibleRows = 12
	}
	if overscanRows < 0 {
		overscanRows = 4
	}
	return &LiveVirtualViewport[T]{
		TotalRows:    totalRows,
		RowHeightPx:  rowHeightPx,
		VisibleRows:  visibleRows,
		OverscanRows: overscanRows,
		FetchSlice:   fetchFn,
	}
}

// ComputeSlice calculates the exact visible + overscan window starting around firstVisibleRow
// and invokes FetchSlice for only that bounded range.
func (vp *LiveVirtualViewport[T]) ComputeSlice(firstVisibleRow int) VirtualSlice[T] {
	if firstVisibleRow < 0 {
		firstVisibleRow = 0
	}
	if vp.TotalRows <= 0 {
		return VirtualSlice[T]{
			RowHeightPx: vp.RowHeightPx,
			ViewportPx:  vp.VisibleRows * vp.RowHeightPx,
		}
	}
	if firstVisibleRow >= vp.TotalRows {
		firstVisibleRow = vp.TotalRows - vp.VisibleRows
		if firstVisibleRow < 0 {
			firstVisibleRow = 0
		}
	}

	start := firstVisibleRow - vp.OverscanRows
	if start < 0 {
		start = 0
	}
	end := firstVisibleRow + vp.VisibleRows + vp.OverscanRows
	if end > vp.TotalRows {
		end = vp.TotalRows
	}
	count := end - start

	var items []T
	if vp.FetchSlice != nil && count > 0 {
		items = vp.FetchSlice(start, count)
	}
	indices := make([]int, len(items))
	for i := range items {
		indices[i] = start + i + 1 // 1-based for aria-rowindex
	}

	topSpacer := start * vp.RowHeightPx
	bottomSpacer := (vp.TotalRows - end) * vp.RowHeightPx
	if bottomSpacer < 0 {
		bottomSpacer = 0
	}

	return VirtualSlice[T]{
		TotalRows:      vp.TotalRows,
		RowHeightPx:    vp.RowHeightPx,
		StartIndex:     start,
		EndIndex:       end,
		TopSpacerPx:    topSpacer,
		BottomSpacerPx: bottomSpacer,
		TotalHeightPx:  vp.TotalRows * vp.RowHeightPx,
		ViewportPx:     vp.VisibleRows * vp.RowHeightPx,
		Items:          items,
		RowIndices:     indices,
	}
}

// RenderGridHTML renders an accessible WCAG 2.2 AA `role="grid"` virtualized container
// with `aria-rowcount`, `data-live-viewport`, top/bottom spacer rows, and keyed visible rows.
func (vp *LiveVirtualViewport[T]) RenderGridHTML(viewportID, label string, firstVisibleRow int, renderRow func(rowIndex1Based int, item T) HTML) HTML {
	slice := vp.ComputeSlice(firstVisibleRow)
	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<div id=%q role="grid" aria-label=%q aria-rowcount="%d" data-live-viewport=%q data-row-height="%d" data-visible-rows="%d" style="height:%dpx;overflow-y:auto;border:1px solid #cbd5e1;border-radius:0.5rem;background:#fff;">`,
		html.EscapeString(viewportID),
		html.EscapeString(label),
		slice.TotalRows,
		html.EscapeString(viewportID),
		slice.RowHeightPx,
		vp.VisibleRows,
		slice.ViewportPx,
	))
	if slice.TopSpacerPx > 0 {
		b.WriteString(fmt.Sprintf(`<div role="presentation" data-virtual-spacer="top" style="height:%dpx;"></div>`, slice.TopSpacerPx))
	}
	for i, item := range slice.Items {
		rowIdx := slice.RowIndices[i]
		b.WriteString(fmt.Sprintf(
			`<div role="row" aria-rowindex="%d" data-live-key="vrow-%d" style="height:%dpx;display:flex;align-items:center;padding:0 0.75rem;border-bottom:1px solid #f1f5f9;box-sizing:border-box;">`,
			rowIdx, rowIdx, slice.RowHeightPx,
		))
		if renderRow != nil {
			b.WriteString(string(renderRow(rowIdx, item)))
		}
		b.WriteString(`</div>`)
	}
	if slice.BottomSpacerPx > 0 {
		b.WriteString(fmt.Sprintf(`<div role="presentation" data-virtual-spacer="bottom" style="height:%dpx;"></div>`, slice.BottomSpacerPx))
	}
	b.WriteString(`</div>`)
	return HTML(b.String())
}

// ============================================================================
// Horizon v0.6 Frontier 2: Server-Authoritative Global Command Palette (Cmd+K)
// ============================================================================

// CommandSpec defines a single searchable, permission-aware command in a LiveCommandPalette.
type CommandSpec struct {
	ID           string
	Title        string
	Category     string
	Shortcut     string
	Keywords     []string
	RequiredRole string
	Handler      func(ctx context.Context, p Principal) error
}

// LiveCommandPalette provides a server-authoritative, role-filtered Cmd+K / Ctrl+K
// command registry and fuzzy matcher.
type LiveCommandPalette struct {
	mu       sync.RWMutex
	commands []CommandSpec
}

// NewLiveCommandPalette creates a new LiveCommandPalette with the provided commands.
func NewLiveCommandPalette(cmds ...CommandSpec) *LiveCommandPalette {
	cp := make([]CommandSpec, len(cmds))
	copy(cp, cmds)
	return &LiveCommandPalette{commands: cp}
}

func principalHasCommandAccess(p Principal, requiredRole string) bool {
	if requiredRole == "" {
		return true
	}
	for _, r := range p.Roles {
		if strings.EqualFold(strings.TrimSpace(r), requiredRole) || strings.EqualFold(strings.TrimSpace(r), "admin") {
			return true
		}
	}
	return false
}

// Search filters and ranks commands authorized for p matching query.
func (cp *LiveCommandPalette) Search(query string, p Principal) []CommandSpec {
	cp.mu.RLock()
	defer cp.mu.RUnlock()

	q := strings.ToLower(strings.TrimSpace(query))
	var out []CommandSpec
	for _, cmd := range cp.commands {
		if !principalHasCommandAccess(p, cmd.RequiredRole) {
			continue
		}
		if q == "" {
			out = append(out, cmd)
			continue
		}
		hay := strings.ToLower(cmd.Title + " " + cmd.Category + " " + cmd.ID + " " + strings.Join(cmd.Keywords, " "))
		if strings.Contains(hay, q) {
			out = append(out, cmd)
		}
	}
	return out
}

// Execute authorizes and runs the command identified by commandID for principal p.
func (cp *LiveCommandPalette) Execute(ctx context.Context, commandID string, p Principal) (CommandSpec, error) {
	cp.mu.RLock()
	var found *CommandSpec
	for i := range cp.commands {
		if cp.commands[i].ID == commandID {
			c := cp.commands[i]
			found = &c
			break
		}
	}
	cp.mu.RUnlock()

	if found == nil {
		return CommandSpec{}, NewPublicError(fmt.Sprintf("Unknown command %q.", commandID))
	}
	if !principalHasCommandAccess(p, found.RequiredRole) {
		return CommandSpec{}, fmt.Errorf("%w: role %q required for command %q", ErrUnauthorizedAction, found.RequiredRole, commandID)
	}
	if found.Handler != nil {
		if err := found.Handler(ctx, p); err != nil {
			return *found, err
		}
	}
	return *found, nil
}

// ============================================================================
// Horizon v0.6 Frontier 3: Cryptographically Signed Ephemeral Downloads
// ============================================================================

// DownloadEffect instructs the browser runtime to trigger a signed file download.
type DownloadEffect struct {
	URL         string `json:"url"`
	Filename    string `json:"filename"`
	ContentType string `json:"contentType"`
	Size        int    `json:"size"`
}

type signedDownloadEntry struct {
	id          string
	filename    string
	contentType string
	data        []byte
	sessionID   string
	userID      string
	expiresAt   time.Time
	oneTime     bool
}

// DownloadRegistry manages short-lived, HMAC-SHA256-authenticated ephemeral file downloads.
type DownloadRegistry struct {
	mu      sync.Mutex
	secret  []byte
	ttl     time.Duration
	entries map[string]signedDownloadEntry
}

// NewDownloadRegistry creates a new DownloadRegistry.
func NewDownloadRegistry(secret []byte, ttl time.Duration) *DownloadRegistry {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &DownloadRegistry{
		secret:  append([]byte(nil), secret...),
		ttl:     ttl,
		entries: make(map[string]signedDownloadEntry),
	}
}

func (dr *DownloadRegistry) signToken(id, sessionID, userID string, expUnix int64) string {
	mac := hmac.New(sha256.New, dr.secret)
	_, _ = fmt.Fprintf(mac, "%s|%s|%s|%d", id, sessionID, userID, expUnix)
	return hex.EncodeToString(mac.Sum(nil))
}

func sanitizeDownloadFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "export.bin"
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "export.bin"
	}
	return b.String()
}

// Register stores an ephemeral download payload and returns a signed token (`<id>.<exp>.<sig>`).
func (dr *DownloadRegistry) Register(filename, contentType string, data []byte, p Principal, oneTime bool, now time.Time) string {
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	exp := now.Add(dr.ttl)

	dr.mu.Lock()
	// Opportunistic sweep of expired downloads
	for k, e := range dr.entries {
		if now.After(e.expiresAt) {
			delete(dr.entries, k)
		}
	}
	dr.entries[id] = signedDownloadEntry{
		id:          id,
		filename:    sanitizeDownloadFilename(filename),
		contentType: contentType,
		data:        append([]byte(nil), data...),
		sessionID:   p.SessionID,
		userID:      p.UserID,
		expiresAt:   exp,
		oneTime:     oneTime,
	}
	dr.mu.Unlock()

	sig := dr.signToken(id, p.SessionID, p.UserID, exp.Unix())
	return fmt.Sprintf("%s.%d.%s", id, exp.Unix(), sig)
}

// Consume verifies the signed token and principal binding, returning the file metadata and bytes.
func (dr *DownloadRegistry) Consume(token string, p Principal, now time.Time) (string, string, []byte, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return "", "", nil, NewPublicError("Malformed download token.")
	}
	id := parts[0]

	dr.mu.Lock()
	defer dr.mu.Unlock()
	entry, ok := dr.entries[id]
	if !ok {
		return "", "", nil, NewPublicError("Download token not found or already consumed.")
	}
	if now.After(entry.expiresAt) {
		delete(dr.entries, id)
		return "", "", nil, NewPublicError("Download token has expired.")
	}
	expectedSig := dr.signToken(entry.id, entry.sessionID, entry.userID, entry.expiresAt.Unix())
	if !hmac.Equal([]byte(parts[2]), []byte(expectedSig)) {
		return "", "", nil, NewPublicError("Invalid download token signature.")
	}
	if entry.userID != "" && p.UserID != "" && entry.userID != p.UserID {
		return "", "", nil, ErrUnauthorizedAction
	}
	if entry.oneTime {
		delete(dr.entries, id)
	}
	return entry.filename, entry.contentType, entry.data, nil
}

// TriggerDownload registers an ephemeral signed download and queues a DownloadEffect
// so the browser immediately starts downloading filename without leaving the Live page.
func (b *ComponentBase) TriggerDownload(filename, contentType string, data []byte) string {
	b.mu.Lock()
	eng := b.engine
	p := b.principal
	b.mu.Unlock()
	if eng == nil || eng.downloads == nil {
		return ""
	}
	tok := eng.downloads.Register(filename, contentType, data, p, false, eng.now())
	dlURL := eng.endpoint + "/download?token=" + tok
	b.mu.Lock()
	b.effects.Downloads = append(b.effects.Downloads, DownloadEffect{
		URL:         dlURL,
		Filename:    sanitizeDownloadFilename(filename),
		ContentType: contentType,
		Size:        len(data),
	})
	b.mu.Unlock()
	return dlURL
}

func (e *Engine) handleHTTPDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	p := e.ResolvePrincipal(w, r)
	filename, contentType, data, err := e.downloads.Consume(tok, p, e.now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// ============================================================================
// Horizon v0.6 Frontier 4: Deterministic Chaos & Fault-Injection Policy
// ============================================================================

// ChaosPolicy configures deterministic fault injection on a Live Engine for resilience testing.
type ChaosPolicy struct {
	Enabled              bool
	ActionLatency        time.Duration
	DropEveryNthAction   uint64
	ForceConflictOnAction string
}

// SetChaosPolicy installs or clears a deterministic ChaosPolicy on the Engine.
func (e *Engine) SetChaosPolicy(policy ChaosPolicy) {
	cp := policy
	e.chaosPolicy.Store(&cp)
}

// ChaosPolicy returns the currently active ChaosPolicy, if any.
func (e *Engine) ChaosPolicy() ChaosPolicy {
	if p := e.chaosPolicy.Load(); p != nil {
		return *p
	}
	return ChaosPolicy{}
}
