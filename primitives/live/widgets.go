package live

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ErrorBag collects per-field validation errors and exposes accessible ARIA helpers.
type ErrorBag struct {
	mu     sync.RWMutex
	fields map[string][]string
}

// NewErrorBag initializes an empty ErrorBag.
func NewErrorBag() *ErrorBag {
	return &ErrorBag{fields: make(map[string][]string)}
}

// Add records a validation error message for field.
func (b *ErrorBag) Add(field, message string) {
	if b == nil || field == "" || message == "" {
		return
	}
	b.mu.Lock()
	b.fields[field] = append(b.fields[field], message)
	b.mu.Unlock()
}

// Set replaces all validation errors for field.
func (b *ErrorBag) Set(field string, messages ...string) {
	if b == nil || field == "" {
		return
	}
	b.mu.Lock()
	if len(messages) == 0 {
		delete(b.fields, field)
	} else {
		cp := make([]string, len(messages))
		copy(cp, messages)
		b.fields[field] = cp
	}
	b.mu.Unlock()
}

// ClearField clears validation errors for a single field.
func (b *ErrorBag) ClearField(field string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	delete(b.fields, field)
	b.mu.Unlock()
}

// Clear removes all validation errors.
func (b *ErrorBag) Clear() {
	if b == nil {
		return
	}
	b.mu.Lock()
	clear(b.fields)
	b.mu.Unlock()
}

// First returns the first error message for field, or "".
func (b *ErrorBag) First(field string) string {
	if b == nil {
		return ""
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	msgs := b.fields[field]
	if len(msgs) == 0 {
		return ""
	}
	return msgs[0]
}

// Has reports whether field currently has any validation error.
func (b *ErrorBag) Has(field string) bool {
	return b.First(field) != ""
}

// Any reports whether any field has a validation error.
func (b *ErrorBag) Any() bool {
	if b == nil {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.fields) > 0
}

// All returns a shallow copy of field -> first error message for wire serialization.
func (b *ErrorBag) All() map[string]string {
	if b == nil {
		return nil
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.fields) == 0 {
		return nil
	}
	out := make(map[string]string, len(b.fields))
	for k, msgs := range b.fields {
		if len(msgs) > 0 {
			out[k] = msgs[0]
		}
	}
	return out
}

// AriaInvalid returns "true" when field has an error, or "" otherwise.
func (b *ErrorBag) AriaInvalid(field string) string {
	if b.Has(field) {
		return "true"
	}
	return ""
}

// ValidationError signals structured field validation failure during an action or field update.
type ValidationError struct {
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields"`
}

func (e *ValidationError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "validation failed"
}

// Validator provides fluent, zero-dependency form validation directly populating an ErrorBag.
type Validator struct {
	bag *ErrorBag
}

// NewValidator wraps an ErrorBag (or allocates one) for fluent field validation.
func NewValidator(bag *ErrorBag) *Validator {
	if bag == nil {
		bag = NewErrorBag()
	}
	return &Validator{bag: bag}
}

func (v *Validator) Required(field, value, label string) *Validator {
	if strings.TrimSpace(value) == "" {
		v.bag.Add(field, fmt.Sprintf("%s is required.", label))
	}
	return v
}

func (v *Validator) MinLen(field, value string, minRunes int, label string) *Validator {
	if strings.TrimSpace(value) != "" && utf8.RuneCountInString(value) < minRunes {
		v.bag.Add(field, fmt.Sprintf("%s must be at least %d characters.", label, minRunes))
	}
	return v
}

func (v *Validator) MaxLen(field, value string, maxRunes int, label string) *Validator {
	if utf8.RuneCountInString(value) > maxRunes {
		v.bag.Add(field, fmt.Sprintf("%s must be %d characters or fewer.", label, maxRunes))
	}
	return v
}

func (v *Validator) Email(field, value, label string) *Validator {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return v
	}
	at := strings.IndexByte(trimmed, '@')
	dot := strings.LastIndexByte(trimmed, '.')
	if at <= 0 || dot <= at+1 || dot >= len(trimmed)-1 || strings.ContainsAny(trimmed, " \t\r\n") {
		v.bag.Add(field, fmt.Sprintf("%s must be a valid email address.", label))
	}
	return v
}

func (v *Validator) OneOf(field, value string, allowed []string, label string) *Validator {
	if value != "" && !slices.Contains(allowed, value) {
		v.bag.Add(field, fmt.Sprintf("%s must be one of: %s.", label, strings.Join(allowed, ", ")))
	}
	return v
}

func (v *Validator) In(field, value string, allowed []string, message string) *Validator {
	if !slices.Contains(allowed, value) {
		if message == "" {
			message = fmt.Sprintf("%s must be one of: %s.", field, strings.Join(allowed, ", "))
		}
		v.bag.Add(field, message)
	}
	return v
}

func (v *Validator) HasErrors() bool {
	return v != nil && v.bag != nil && v.bag.Any()
}

func (v *Validator) RangeInt(field string, value, minVal, maxVal int, label string) *Validator {
	if value < minVal || value > maxVal {
		v.bag.Add(field, fmt.Sprintf("%s must be between %d and %d.", label, minVal, maxVal))
	}
	return v
}

func (v *Validator) Check(field string, ok bool, message string) *Validator {
	if !ok {
		v.bag.Add(field, message)
	}
	return v
}

func (v *Validator) Err(summary string) error {
	if !v.bag.Any() {
		return nil
	}
	if summary == "" {
		summary = "Please correct the highlighted fields."
	}
	return &ValidationError{
		Message: summary,
		Fields:  v.bag.All(),
	}
}

// DataTableState manages sorting, filtering, search, and pagination for interactive Live tables.
type DataTableState struct {
	Query      string            `json:"query"`
	SortBy     string            `json:"sortBy"`
	SortDir    string            `json:"sortDir"` // "asc" or "desc"
	Page       int               `json:"page"`
	PageSize   int               `json:"pageSize"`
	Filters    map[string]string `json:"filters,omitempty"`
	TotalItems int               `json:"totalItems"`
}

// Normalize clamps Page and PageSize to safe bounds.
func (t *DataTableState) Normalize(defaultSort string, defaultPageSize int) {
	if t.PageSize <= 0 {
		if defaultPageSize <= 0 {
			defaultPageSize = 10
		}
		t.PageSize = defaultPageSize
	}
	if t.PageSize > 200 {
		t.PageSize = 200
	}
	if t.Page <= 0 {
		t.Page = 1
	}
	if t.SortBy == "" {
		t.SortBy = defaultSort
	}
	if t.SortDir != "desc" {
		t.SortDir = "asc"
	}
	if t.Filters == nil {
		t.Filters = make(map[string]string)
	}
}

// ToggleSort flips direction if already sorted by col, or switches to col ascending.
func (t *DataTableState) ToggleSort(col string) {
	if col == "" {
		return
	}
	if t.SortBy == col {
		if t.SortDir == "asc" {
			t.SortDir = "desc"
		} else {
			t.SortDir = "asc"
		}
	} else {
		t.SortBy = col
		t.SortDir = "asc"
	}
	t.Page = 1
}

// AriaSort returns the WAI-ARIA aria-sort attribute value ("ascending", "descending", or "none").
func (t DataTableState) AriaSort(col string) string {
	if t.SortBy != col {
		return "none"
	}
	if t.SortDir == "desc" {
		return "descending"
	}
	return "ascending"
}

// TotalPages computes total 1-based pages for TotalItems.
func (t DataTableState) TotalPages() int {
	if t.PageSize <= 0 || t.TotalItems <= 0 {
		return 1
	}
	return (t.TotalItems + t.PageSize - 1) / t.PageSize
}

// TablePage holds the sliced page items and computed metadata.
type TablePage[T any] struct {
	Items      []T `json:"items"`
	Page       int `json:"page"`
	PageSize   int `json:"pageSize"`
	TotalItems int `json:"totalItems"`
	TotalPages int `json:"totalPages"`
	StartIndex int `json:"startIndex"`
	EndIndex   int `json:"endIndex"`
}

// QueryTable filters, sorts, and paginates an in-memory slice deterministically.
func QueryTable[T any](
	items []T,
	state *DataTableState,
	match func(item T, st DataTableState) bool,
	compare func(a, b T, sortBy string) int,
) TablePage[T] {
	state.Normalize(state.SortBy, state.PageSize)

	filtered := make([]T, 0, len(items))
	for _, item := range items {
		if match == nil || match(item, *state) {
			filtered = append(filtered, item)
		}
	}

	if compare != nil && state.SortBy != "" {
		dir := 1
		if state.SortDir == "desc" {
			dir = -1
		}
		slices.SortStableFunc(filtered, func(a, b T) int {
			return dir * compare(a, b, state.SortBy)
		})
	}

	state.TotalItems = len(filtered)
	totalPages := state.TotalPages()
	if state.Page > totalPages {
		state.Page = totalPages
	}
	start := (state.Page - 1) * state.PageSize
	if start < 0 {
		start = 0
	}
	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + state.PageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	return TablePage[T]{
		Items:      filtered[start:end],
		Page:       state.Page,
		PageSize:   state.PageSize,
		TotalItems: len(filtered),
		TotalPages: totalPages,
		StartIndex: start,
		EndIndex:   end,
	}
}

// UploadConfig bounds resource usage and acceptable MIME types for live file uploads.
type UploadConfig struct {
	MaxFileSize   int64
	MaxFiles      int
	MaxTotalBytes int64
	AllowedMIMEs  []string
}

// UploadedFile holds metadata and bounded bytes for a validated live upload.
type UploadedFile struct {
	Ref          string    `json:"ref"`
	OriginalName string    `json:"originalName"`
	SafeName     string    `json:"safeName"`
	ContentType  string    `json:"contentType"`
	Size         int64     `json:"size"`
	SHA256       string    `json:"sha256"`
	UploadedAt   time.Time `json:"uploadedAt"`
	data         []byte
}

// Bytes returns a copy of the uploaded file payload when retained in the upload manager.
func (f UploadedFile) Bytes() []byte {
	cp := make([]byte, len(f.data))
	copy(cp, f.data)
	return cp
}

// UploadRegistry manages short-lived, session-bound uploaded files with strict memory bounds.
type UploadRegistry struct {
	mu            sync.Mutex
	maxFileSize   int64
	maxFiles      int
	maxTotalBytes int64
	allowedMIMEs  []string
	totalBytes    int64
	entries       map[string]sessionUploadEntry
}

type sessionUploadEntry struct {
	sessionID string
	file      UploadedFile
	expiresAt time.Time
}

// NewUploadRegistry creates a bounded live upload store.
func NewUploadRegistry(cfg UploadConfig) *UploadRegistry {
	if cfg.MaxFileSize <= 0 {
		cfg.MaxFileSize = 5 << 20 // 5 MiB per file default
	}
	if cfg.MaxFiles <= 0 {
		cfg.MaxFiles = 10
	}
	if cfg.MaxTotalBytes <= 0 {
		cfg.MaxTotalBytes = 32 << 20 // 32 MiB total in-flight default
	}
	return &UploadRegistry{
		maxFileSize:   cfg.MaxFileSize,
		maxFiles:      cfg.MaxFiles,
		maxTotalBytes: cfg.MaxTotalBytes,
		allowedMIMEs:  cfg.AllowedMIMEs,
		entries:       make(map[string]sessionUploadEntry),
	}
}

// IngestMultipartFile validates and stores a single multipart file bounded by MaxFileSize.
func (u *UploadRegistry) IngestMultipartFile(sessionID string, fh *multipart.FileHeader, ttl time.Duration, now time.Time) (UploadedFile, error) {
	if fh.Size > u.maxFileSize {
		return UploadedFile{}, ErrPayloadTooLarge
	}
	src, err := fh.Open()
	if err != nil {
		return UploadedFile{}, err
	}
	defer src.Close()

	limited := io.LimitReader(src, u.maxFileSize+1)
	buf, err := io.ReadAll(limited)
	if err != nil {
		return UploadedFile{}, err
	}
	if int64(len(buf)) > u.maxFileSize {
		return UploadedFile{}, ErrPayloadTooLarge
	}

	sniffed := http.DetectContentType(buf)
	if mediaBase := strings.Split(sniffed, ";")[0]; mediaBase != "" {
		sniffed = strings.TrimSpace(mediaBase)
	}
	if sniffed == "application/octet-stream" || strings.HasPrefix(sniffed, "text/plain") {
		if extMime := mimeByExtension(fh.Filename); extMime != "" {
			sniffed = extMime
		}
	}

	if len(u.allowedMIMEs) > 0 && !mimeAllowed(sniffed, u.allowedMIMEs) {
		return UploadedFile{}, NewPublicError(fmt.Sprintf("File type %q is not permitted.", sniffed))
	}

	sum := sha256.Sum256(buf)
	safe := sanitizeUploadFilename(fh.Filename)
	ref := hex.EncodeToString(sum[:16]) + "-" + fmt.Sprintf("%d", now.UnixNano())
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}

	uf := UploadedFile{
		Ref:          ref,
		OriginalName: fh.Filename,
		SafeName:     safe,
		ContentType:  sniffed,
		Size:         int64(len(buf)),
		SHA256:       hex.EncodeToString(sum[:]),
		UploadedAt:   now,
		data:         buf,
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	u.sweepLocked(now)

	sessionCount := 0
	for _, e := range u.entries {
		if e.sessionID == sessionID {
			sessionCount++
		}
	}
	if sessionCount >= u.maxFiles {
		return UploadedFile{}, NewPublicError(fmt.Sprintf("Maximum of %d uploaded files reached.", u.maxFiles))
	}
	if u.totalBytes+uf.Size > u.maxTotalBytes {
		return UploadedFile{}, ErrPayloadTooLarge
	}
	u.entries[ref] = sessionUploadEntry{
		sessionID: sessionID,
		file:      uf,
		expiresAt: now.Add(ttl),
	}
	u.totalBytes += uf.Size
	return uf, nil
}

// Consume retrieves and removes a session-bound uploaded file so memory is reclaimed promptly.
func (u *UploadRegistry) Consume(sessionID, ref string) (UploadedFile, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	e, ok := u.entries[ref]
	if !ok || (e.sessionID != "" && sessionID != "" && e.sessionID != sessionID) {
		return UploadedFile{}, false
	}
	delete(u.entries, ref)
	u.totalBytes -= e.file.Size
	return e.file, true
}

// Peek inspects a session-bound uploaded file without removing it.
func (u *UploadRegistry) Peek(sessionID, ref string) (UploadedFile, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	e, ok := u.entries[ref]
	if !ok || (e.sessionID != "" && sessionID != "" && e.sessionID != sessionID) {
		return UploadedFile{}, false
	}
	return e.file, true
}

// Sweep removes expired uploads and releases their backing memory.
func (u *UploadRegistry) Sweep(now time.Time) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.sweepLocked(now)
}

func (u *UploadRegistry) sweepLocked(now time.Time) int {
	removed := 0
	for k, e := range u.entries {
		if now.After(e.expiresAt) {
			u.totalBytes -= e.file.Size
			delete(u.entries, k)
			removed++
		}
	}
	return removed
}

func sanitizeUploadFilename(name string) string {
	base := filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._")
	if out == "" {
		return "upload.bin"
	}
	if len(out) > 120 {
		out = out[len(out)-120:]
	}
	return out
}

func mimeByExtension(filename string) string {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".csv":
		return "text/csv"
	case ".json":
		return "application/json"
	case ".txt", ".md":
		return "text/plain"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	default:
		return ""
	}
}

func mimeAllowed(actual string, allowed []string) bool {
	for _, pattern := range allowed {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		actualLower := strings.ToLower(actual)
		if pattern == "*/*" || pattern == actualLower {
			return true
		}
		if strings.HasSuffix(pattern, "/*") {
			prefix := strings.TrimSuffix(pattern, "*")
			if strings.HasPrefix(actualLower, prefix) {
				return true
			}
		}
	}
	return false
}

// PresenceMember describes an active participant tracked inside a room.
type PresenceMember struct {
	ConnectionID string            `json:"connectionId"`
	UserID       string            `json:"userId,omitempty"`
	SessionID    string            `json:"sessionId,omitempty"`
	DisplayName  string            `json:"displayName,omitempty"`
	Status       string            `json:"status,omitempty"`
	Meta         map[string]string `json:"meta,omitempty"`
	JoinedAt     int64             `json:"joinedAt"`
}

// PresenceDiff describes joins and leaves within a room.
type PresenceDiff struct {
	Room   string           `json:"room"`
	Joins  []PresenceMember `json:"joins,omitempty"`
	Leaves []PresenceMember `json:"leaves,omitempty"`
	List   []PresenceMember `json:"list"`
}

// PresenceTracker tracks active room presence across connections with automatic disconnect cleanup.
type PresenceTracker struct {
	mu    sync.RWMutex
	rooms map[string]map[string]PresenceMember // room -> connID -> member
}

// NewPresenceTracker initializes a room presence tracker.
func NewPresenceTracker() *PresenceTracker {
	return &PresenceTracker{
		rooms: make(map[string]map[string]PresenceMember),
	}
}

// Track registers or updates a member in room and returns the resulting PresenceDiff.
func (pt *PresenceTracker) Track(room string, member PresenceMember) PresenceDiff {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	if pt.rooms[room] == nil {
		pt.rooms[room] = make(map[string]PresenceMember)
	}
	if member.JoinedAt == 0 {
		member.JoinedAt = time.Now().UnixMilli()
	}
	pt.rooms[room][member.ConnectionID] = member
	list := pt.listLocked(room)
	return PresenceDiff{
		Room:  room,
		Joins: []PresenceMember{member},
		List:  list,
	}
}

// Untrack removes connID from room and returns the PresenceDiff if present.
func (pt *PresenceTracker) Untrack(room, connID string) (PresenceDiff, bool) {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	members := pt.rooms[room]
	if members == nil {
		return PresenceDiff{}, false
	}
	prev, ok := members[connID]
	if !ok {
		return PresenceDiff{}, false
	}
	delete(members, connID)
	if len(members) == 0 {
		delete(pt.rooms, room)
	}
	return PresenceDiff{
		Room:   room,
		Leaves: []PresenceMember{prev},
		List:   pt.listLocked(room),
	}, true
}

// UntrackAll removes connID from every room (e.g. on socket disconnect) and returns all diffs.
func (pt *PresenceTracker) UntrackAll(connID string) []PresenceDiff {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	var diffs []PresenceDiff
	for room, members := range pt.rooms {
		prev, ok := members[connID]
		if !ok {
			continue
		}
		delete(members, connID)
		if len(members) == 0 {
			delete(pt.rooms, room)
		}
		diffs = append(diffs, PresenceDiff{
			Room:   room,
			Leaves: []PresenceMember{prev},
			List:   pt.listLocked(room),
		})
	}
	return diffs
}

// List returns a sorted snapshot of members currently tracked in room.
func (pt *PresenceTracker) List(room string) []PresenceMember {
	pt.mu.RLock()
	defer pt.mu.RUnlock()
	return pt.listLocked(room)
}

func (pt *PresenceTracker) listLocked(room string) []PresenceMember {
	members := pt.rooms[room]
	if len(members) == 0 {
		return nil
	}
	out := make([]PresenceMember, 0, len(members))
	for _, m := range members {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b PresenceMember) int {
		if a.JoinedAt != b.JoinedAt {
			if a.JoinedAt < b.JoinedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ConnectionID, b.ConnectionID)
	})
	return out
}

// Toast describes an accessible popover="manual" notification pushed from Go to the browser.
type Toast struct {
	ID          string `json:"id,omitempty"`
	Title       string `json:"title,omitempty"`
	Message     string `json:"message"`
	Tone        string `json:"tone,omitempty"`        // "info", "success", "warning", "danger"
	DismissMs   int    `json:"dismissMs,omitempty"`   // 0 = persistent until dismissed
	Assertive   bool   `json:"assertive,omitempty"`   // true for critical errors only
}
