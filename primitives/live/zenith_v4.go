package live

import (
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// ============================================================================
// Zenith v0.4 Frontier 1: Collaborative Cursor & Selection Synchronization
// ============================================================================

var collaboratorPalette = []string{
	"#0f766e", // teal-700
	"#2563eb", // blue-600
	"#7c3aed", // violet-600
	"#c2410c", // orange-700
	"#be123c", // rose-700
	"#0369a1", // sky-700
}

// CollaboratorCursor represents a live user's field focus, caret/selection range,
// and typing activity inside a collaborative room or component.
type CollaboratorCursor struct {
	ConnectionID   string `json:"connectionId"`
	UserID         string `json:"userId"`
	DisplayName    string `json:"displayName,omitempty"`
	Color          string `json:"color"`
	ComponentID    string `json:"componentId,omitempty"`
	Field          string `json:"field"`
	SelectionStart int    `json:"selectionStart"`
	SelectionEnd   int    `json:"selectionEnd"`
	Typing         bool   `json:"typing"`
	UpdatedAt      int64  `json:"updatedAt"`
}

// CursorDiff is broadcast to room subscribers whenever a collaborator moves their caret,
// changes field focus, or disconnects.
type CursorDiff struct {
	Room    string               `json:"room"`
	Updated *CollaboratorCursor  `json:"updated,omitempty"`
	Removed string               `json:"removedConnectionId,omitempty"`
	Cursors []CollaboratorCursor `json:"cursors"`
}

// CursorTracker manages thread-safe real-time cursor and selection state across rooms.
type CursorTracker struct {
	mu    sync.RWMutex
	rooms map[string]map[string]CollaboratorCursor // room -> connectionID -> cursor
}

// NewCursorTracker creates an initialized CursorTracker.
func NewCursorTracker() *CursorTracker {
	return &CursorTracker{
		rooms: make(map[string]map[string]CollaboratorCursor),
	}
}

func assignCollaboratorColor(userID string) string {
	var h uint32 = 2166136261
	for i := 0; i < len(userID); i++ {
		h ^= uint32(userID[i])
		h *= 16777619
	}
	return collaboratorPalette[int(h)%len(collaboratorPalette)]
}

// Update records a collaborator's latest cursor position in room and returns the resulting CursorDiff.
func (ct *CursorTracker) Update(room string, c CollaboratorCursor) CursorDiff {
	ct.mu.Lock()
	defer ct.mu.Unlock()

	if c.Color == "" {
		c.Color = assignCollaboratorColor(c.UserID)
	}
	if c.DisplayName == "" {
		c.DisplayName = c.UserID
	}
	byConn, ok := ct.rooms[room]
	if !ok {
		byConn = make(map[string]CollaboratorCursor)
		ct.rooms[room] = byConn
	}
	byConn[c.ConnectionID] = c
	cp := c
	return CursorDiff{
		Room:    room,
		Updated: &cp,
		Cursors: ct.listRoomLocked(room),
	}
}

// Remove deletes a connection's cursor from a single room.
func (ct *CursorTracker) Remove(room, connID string) (CursorDiff, bool) {
	ct.mu.Lock()
	defer ct.mu.Unlock()

	byConn, ok := ct.rooms[room]
	if !ok {
		return CursorDiff{}, false
	}
	if _, exists := byConn[connID]; !exists {
		return CursorDiff{}, false
	}
	delete(byConn, connID)
	if len(byConn) == 0 {
		delete(ct.rooms, room)
	}
	return CursorDiff{
		Room:    room,
		Removed: connID,
		Cursors: ct.listRoomLocked(room),
	}, true
}

// UntrackAll removes connID from all rooms and returns diffs for each affected room.
func (ct *CursorTracker) UntrackAll(connID string) []CursorDiff {
	ct.mu.Lock()
	defer ct.mu.Unlock()

	var diffs []CursorDiff
	for room, byConn := range ct.rooms {
		if _, exists := byConn[connID]; exists {
			delete(byConn, connID)
			if len(byConn) == 0 {
				delete(ct.rooms, room)
			}
			diffs = append(diffs, CursorDiff{
				Room:    room,
				Removed: connID,
				Cursors: ct.listRoomLocked(room),
			})
		}
	}
	return diffs
}

// List returns the active collaborator cursors in room sorted deterministically by UserID + ConnectionID.
func (ct *CursorTracker) List(room string) []CollaboratorCursor {
	ct.mu.RLock()
	defer ct.mu.RUnlock()
	return ct.listRoomLocked(room)
}

func (ct *CursorTracker) listRoomLocked(room string) []CollaboratorCursor {
	byConn := ct.rooms[room]
	if len(byConn) == 0 {
		return nil
	}
	out := make([]CollaboratorCursor, 0, len(byConn))
	for _, c := range byConn {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UserID != out[j].UserID {
			return out[i].UserID < out[j].UserID
		}
		return out[i].ConnectionID < out[j].ConnectionID
	})
	return out
}

// Cursors returns the Engine's real-time CollaboratorCursor tracker.
func (e *Engine) Cursors() *CursorTracker {
	return e.cursors
}

func intParam(v any, def int) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return int(n)
		}
	}
	return def
}

// ============================================================================
// Zenith v0.4 Frontier 2: Declarative Optimistic UI & Automatic Rollback
// ============================================================================

// OptimisticSpec defines declarative client-side optimistic mutations applied immediately
// when an action is dispatched and automatically rolled back if the server rejects the action.
type OptimisticSpec struct {
	TargetSelector string            `json:"target,omitempty"`
	Text           string            `json:"text,omitempty"`
	AddClass       string            `json:"addClass,omitempty"`
	RemoveClass    string            `json:"removeClass,omitempty"`
	SetAttrs       map[string]string `json:"setAttrs,omitempty"`
}

// OptimisticAttrs renders HTML attributes that instruct RawGoLive's browser runtime
// to apply optimistic DOM updates immediately on action dispatch and roll them back automatically
// if the server returns validation_failed, revision_conflict, or error.
func OptimisticAttrs(spec OptimisticSpec) template.HTMLAttr {
	raw, err := json.Marshal(spec)
	if err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(`data-live-optimistic="`)
	b.WriteString(html.EscapeString(string(raw)))
	b.WriteString(`"`)
	if spec.Text != "" {
		b.WriteString(` data-live-optimistic-text="`)
		b.WriteString(html.EscapeString(spec.Text))
		b.WriteString(`"`)
	}
	if spec.AddClass != "" {
		b.WriteString(` data-live-optimistic-class="`)
		b.WriteString(html.EscapeString(spec.AddClass))
		b.WriteString(`"`)
	}
	return template.HTMLAttr(b.String())
}

// ============================================================================
// Zenith v0.4 Frontier 3: Server-Driven Live Navigation & URL Patching
// ============================================================================

// IsLiveNavigateRequest reports whether r was initiated by RawGoLive's SPA-like
// live:navigate router over a persistent WebSocket session.
func IsLiveNavigateRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	return strings.TrimSpace(r.Header.Get("X-RawGo-Live-Navigate")) == "1"
}

// PatchURL queues a client-side history.pushState (or history.replaceState when replace is true)
// update without triggering a full page navigation.
func (b *ComponentBase) PatchURL(urlPath string, replace bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.effects.PatchURL = strings.TrimSpace(urlPath)
	b.effects.ReplaceURL = replace
}

// ============================================================================
// Zenith v0.4 Frontier 4: Automated WCAG 2.2 AA Accessibility Inspector
// ============================================================================

// A11yViolation describes a single accessibility conformance issue detected in rendered Live HTML.
type A11yViolation struct {
	Rule        string `json:"rule"`
	Severity    string `json:"severity"` // "error" or "warning"
	Element     string `json:"element"`
	Description string `json:"description"`
	Remediation string `json:"remediation"`
}

// A11yReport summarizes the automated accessibility audit of a Live component's rendered HTML.
type A11yReport struct {
	ComponentID string          `json:"componentId"`
	Component   string          `json:"component"`
	Passed      bool            `json:"passed"`
	Score       int             `json:"score"`
	Violations  []A11yViolation `json:"violations,omitempty"`
}

var (
	reA11yRawText  = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>|<style\b[^>]*>.*?</style>|<!--.*?-->`)
	reA11yControl  = regexp.MustCompile(`(?is)<(input|select|textarea)\b([^>]*)>`)
	reA11yLabelFor = regexp.MustCompile(`(?is)<label\b[^>]*\bfor\s*=\s*["']([^"']+)["']`)
	reA11yImg      = regexp.MustCompile(`(?is)<img\b([^>]*)>`)
	reA11yDialog   = regexp.MustCompile(`(?is)<dialog\b([^>]*)>`)
	reA11yAttr     = regexp.MustCompile(`(?is)\b([a-zA-Z0-9_:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

func parseTagAttrs(attrBlob string) map[string]string {
	out := make(map[string]string)
	matches := reA11yAttr.FindAllStringSubmatch(attrBlob, -1)
	for _, m := range matches {
		k := strings.ToLower(strings.TrimSpace(m[1]))
		val := m[2]
		if val == "" && m[3] != "" {
			val = m[3]
		}
		out[k] = val
	}
	return out
}

// AuditComponentHTML performs a zero-dependency WCAG 2.2 AA structural accessibility audit
// on rendered component HTML, checking form control labeling, image alt text, dialog naming,
// and aria-invalid error association while ignoring HTML5 raw-text (<script>/<style>) and comments.
func AuditComponentHTML(componentID, componentName, renderedHTML string) A11yReport {
	renderedHTML = reA11yRawText.ReplaceAllString(renderedHTML, "")
	labels := make(map[string]bool)
	for _, m := range reA11yLabelFor.FindAllStringSubmatch(renderedHTML, -1) {
		if len(m) >= 2 && strings.TrimSpace(m[1]) != "" {
			labels[strings.TrimSpace(m[1])] = true
		}
	}

	var violations []A11yViolation

	// 1. Check all form controls (<input>, <select>, <textarea>)
	for _, m := range reA11yControl.FindAllStringSubmatch(renderedHTML, -1) {
		tag := strings.ToLower(m[1])
		attrs := parseTagAttrs(m[2])
		inputType := strings.ToLower(attrs["type"])
		if tag == "input" && (inputType == "hidden" || inputType == "submit" || inputType == "button" || inputType == "reset") {
			continue
		}
		id := strings.TrimSpace(attrs["id"])
		hasLabel := (id != "" && labels[id]) ||
			strings.TrimSpace(attrs["aria-label"]) != "" ||
			strings.TrimSpace(attrs["aria-labelledby"]) != ""
		if !hasLabel {
			violations = append(violations, A11yViolation{
				Rule:        "wcag22-form-control-label",
				Severity:    "error",
				Element:     fmt.Sprintf("<%s id=%q name=%q>", tag, id, attrs["name"]),
				Description: "Form control is missing an associated <label for=\"...\">, aria-label, or aria-labelledby attribute.",
				Remediation: "Add an explicit <label for=\"ID\"> or aria-label attribute to the control.",
			})
		}
		if attrs["aria-invalid"] == "true" && strings.TrimSpace(attrs["aria-describedby"]) == "" {
			violations = append(violations, A11yViolation{
				Rule:        "wcag22-invalid-error-association",
				Severity:    "warning",
				Element:     fmt.Sprintf("<%s id=%q name=%q aria-invalid=\"true\">", tag, id, attrs["name"]),
				Description: "Control marked aria-invalid=\"true\" does not reference an error message via aria-describedby.",
				Remediation: "Add aria-describedby=\"error-id\" pointing to the inline field error element.",
			})
		}
	}

	// 2. Check all <img> tags for alt attribute
	for _, m := range reA11yImg.FindAllStringSubmatch(renderedHTML, -1) {
		attrs := parseTagAttrs(m[1])
		if _, hasAlt := attrs["alt"]; !hasAlt && attrs["role"] != "presentation" && attrs["aria-hidden"] != "true" {
			violations = append(violations, A11yViolation{
				Rule:        "wcag22-image-alt",
				Severity:    "error",
				Element:     fmt.Sprintf("<img src=%q>", attrs["src"]),
				Description: "Image element is missing an alt attribute.",
				Remediation: "Provide descriptive alt text or alt=\"\" for decorative images.",
			})
		}
	}

	// 3. Check all <dialog> elements for accessible title
	for _, m := range reA11yDialog.FindAllStringSubmatch(renderedHTML, -1) {
		attrs := parseTagAttrs(m[1])
		if strings.TrimSpace(attrs["aria-labelledby"]) == "" && strings.TrimSpace(attrs["aria-label"]) == "" {
			violations = append(violations, A11yViolation{
				Rule:        "wcag22-dialog-name",
				Severity:    "error",
				Element:     fmt.Sprintf("<dialog id=%q>", attrs["id"]),
				Description: "Dialog element is missing aria-labelledby or aria-label.",
				Remediation: "Add aria-labelledby pointing to the dialog heading element.",
			})
		}
	}

	score := 100
	hasError := false
	for _, v := range violations {
		if v.Severity == "error" {
			hasError = true
			score -= 20
		} else {
			score -= 5
		}
	}
	if score < 0 {
		score = 0
	}
	return A11yReport{
		ComponentID: componentID,
		Component:   componentName,
		Passed:      !hasError,
		Score:       score,
		Violations:  violations,
	}
}

// AuditComponent runs a WCAG 2.2 AA accessibility check against the latest rendered HTML
// of componentID (from active sessions or the FlightRecorder).
func (e *Engine) AuditComponent(componentID string) (A11yReport, bool) {
	e.sessMu.RLock()
	for _, s := range e.sessions {
		s.mu.RLock()
		inst := s.components[componentID]
		s.mu.RUnlock()
		if inst != nil {
			inst.mu.Lock()
			htmlStr := inst.lastHTML
			compName := inst.name
			inst.mu.Unlock()
			if htmlStr != "" {
				e.sessMu.RUnlock()
				return AuditComponentHTML(componentID, compName, htmlStr), true
			}
		}
	}
	e.sessMu.RUnlock()

	if e.flightRecorder != nil {
		records := e.flightRecorder.Entries(componentID)
		if len(records) > 0 {
			last := records[len(records)-1]
			return AuditComponentHTML(componentID, last.Component, last.HTML), true
		}
	}
	return A11yReport{}, false
}

func (e *Engine) handleHTTPA11y(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	compID := strings.TrimSpace(r.URL.Query().Get("componentId"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if compID != "" {
		rep, ok := e.AuditComponent(compID)
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":    false,
				"error": fmt.Sprintf("component %q not found in active sessions or flight recorder", compID),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":     true,
			"report": rep,
		})
		return
	}

	var reports []A11yReport
	seen := make(map[string]bool)
	if e.flightRecorder != nil {
		for _, rec := range e.flightRecorder.Entries("") {
			if rec.ComponentID != "" && !seen[rec.ComponentID] {
				seen[rec.ComponentID] = true
				if rep, ok := e.AuditComponent(rec.ComponentID); ok {
					reports = append(reports, rep)
				}
			}
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":      true,
		"reports": reports,
	})
}
