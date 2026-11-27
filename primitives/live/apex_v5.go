package live

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"strings"
	"sync"
)

// ============================================================================
// Apex v0.5 Frontier 1: Offline-First Durable Client Mutation Queue & Outbox Sync
// ============================================================================

// OutboxItem represents a single client action queued while offline or disconnected
// and replayed in causal order upon reconnection via "sync_outbox" or POST <endpoint>/outbox.
type OutboxItem struct {
	ActionID     string         `json:"actionId"`
	ComponentID  string         `json:"id"`
	Component    string         `json:"component,omitempty"`
	Action       string         `json:"action"`
	BaseRevision uint64         `json:"baseRevision,omitempty"`
	Snapshot     string         `json:"snapshot,omitempty"`
	Params       map[string]any `json:"params,omitempty"`
	QueuedAtMs   int64          `json:"queuedAtMs,omitempty"`
}

// OutboxItemResult reports the per-item outcome of an offline outbox replay batch.
type OutboxItemResult struct {
	ActionID  string            `json:"actionId"`
	ID        string            `json:"id"`
	Action    string            `json:"action"`
	Status    string            `json:"status"` // "ok" / "applied", "duplicate_ignored", "error"
	Revision  uint64            `json:"revision"`
	HTML      string            `json:"html,omitempty"`
	Snapshot  string            `json:"snapshot,omitempty"`
	Errors    map[string]string `json:"errors,omitempty"`
	Error     string            `json:"error,omitempty"`
	ErrorCode string            `json:"errorCode,omitempty"`
}

func (e *Engine) executeSessionOutboxSync(sess *clientSession, items []OutboxItem) []Envelope {
	if len(items) == 0 {
		return []Envelope{{
			Version: ProtocolVersion,
			Type:    "outbox_ack",
			Status:  "ok",
		}}
	}

	var results []OutboxItemResult
	var patchesByComp = make(map[string]Envelope)
	var compOrder []string

	for _, item := range items {
		compID := strings.TrimSpace(item.ComponentID)
		actID := strings.TrimSpace(item.ActionID)
		if compID == "" || item.Action == "" {
			results = append(results, OutboxItemResult{
				ActionID:  actID,
				ID:        compID,
				Action:    item.Action,
				Status:    "error",
				ErrorCode: "bad_request",
				Error:     "Component ID and action name are required.",
			})
			continue
		}

		// Execute through the session's standard replay-safe action pipeline
		resEnvs := e.executeSessionAction(sess, Envelope{
			Version:   ProtocolVersion,
			Type:      "action",
			ID:        compID,
			Component: item.Component,
			Action:    item.Action,
			ActionID:  actID,
			Revision:  item.BaseRevision,
			Snapshot:  item.Snapshot,
			Params:    item.Params,
		})
		if len(resEnvs) == 0 {
			// Connection closed by AfterActionCommit post-commit hook before ACK
			return nil
		}

		itemRes := OutboxItemResult{
			ActionID: actID,
			ID:       compID,
			Action:   item.Action,
			Status:   "applied",
		}
		for _, env := range resEnvs {
			if env.Type == "patch" {
				if _, seen := patchesByComp[compID]; !seen {
					compOrder = append(compOrder, compID)
				}
				patchesByComp[compID] = env
				itemRes.Revision = env.Revision
				itemRes.HTML = env.HTML
				itemRes.Snapshot = env.Snapshot
			}
			if env.Type == "ack" {
				if env.Revision > 0 {
					itemRes.Revision = env.Revision
				}
				if env.HTML != "" {
					itemRes.HTML = env.HTML
				}
				if env.Snapshot != "" {
					itemRes.Snapshot = env.Snapshot
				}
				switch env.Status {
				case "ok":
					itemRes.Status = "applied"
				case "duplicate_ignored":
					itemRes.Status = "duplicate_ignored"
				default:
					itemRes.Status = env.Status
					itemRes.Errors = env.Errors
					itemRes.Error = env.Error
					itemRes.ErrorCode = env.ErrorCode
				}
			}
		}
		results = append(results, itemRes)
	}

	out := make([]Envelope, 0, len(compOrder)+1)
	for _, cid := range compOrder {
		out = append(out, patchesByComp[cid])
	}
	out = append(out, Envelope{
		Version:       ProtocolVersion,
		Type:          "outbox_ack",
		Status:        "ok",
		Sequence:      e.seqCounter.Add(1),
		OutboxResults: results,
	})
	return out
}

func (e *Engine) resolveActiveSessionSnapshot(p Principal, compID string) string {
	if compID == "" || p.SessionID == "" {
		return ""
	}
	e.sessMu.RLock()
	var candidates []*clientSession
	for _, s := range e.sessions {
		if s.principal.SessionID == p.SessionID {
			candidates = append(candidates, s)
		}
	}
	e.sessMu.RUnlock()
	for _, s := range candidates {
		s.mu.RLock()
		inst := s.components[compID]
		s.mu.RUnlock()
		if inst != nil {
			inst.mu.Lock()
			snap := inst.lastSnap
			inst.mu.Unlock()
			if snap != "" {
				return snap
			}
		}
	}
	return ""
}

func (e *Engine) handleHTTPOutbox(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !ValidateOrigin(r, e.cfg.AllowedOrigins) {
		e.recordSecurityReject("http_outbox_origin", ErrOriginRejected, r)
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	p := e.ResolvePrincipal(w, r)
	if err := e.validatePrincipalSession(r.Context(), p); err != nil {
		e.sessionExpiredTotal.Add(1)
		e.recordSecurityReject("http_outbox_session_expired", err, r)
		code, msg := SanitizeError(ErrSessionExpired)
		writeJSONEnvelope(w, http.StatusUnauthorized, Envelope{
			Version:   ProtocolVersion,
			Type:      "outbox_ack",
			Status:    "error",
			ErrorCode: code,
			Error:     msg,
		})
		return
	}
	allowed, _ := e.limiter.Allow(p.SessionID, e.now())
	if !allowed {
		e.rateLimitedCount.Add(1)
		code, msg := SanitizeError(ErrRateLimited)
		writeJSONEnvelope(w, http.StatusTooManyRequests, Envelope{
			Version:   ProtocolVersion,
			Type:      "outbox_ack",
			Status:    "error",
			ErrorCode: code,
			Error:     msg,
		})
		return
	}
	var req struct {
		CSRF      string            `json:"csrf"`
		Items     []OutboxItem      `json:"items"`
		Outbox    []OutboxItem      `json:"outbox"`
		Snapshots map[string]string `json:"snapshots"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, e.cfg.MaxMessageBytes)).Decode(&req); err != nil {
		http.Error(w, "invalid outbox JSON payload", http.StatusBadRequest)
		return
	}
	csrfTok := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
	if csrfTok == "" {
		csrfTok = strings.TrimSpace(req.CSRF)
	}
	if e.requireCSRF() && !e.verifyRequestCSRF(r, p, csrfTok) {
		e.recordSecurityReject("http_outbox_csrf", ErrCSRFRejected, r)
		http.Error(w, "invalid csrf token", http.StatusForbidden)
		return
	}

	items := req.Items
	if len(items) == 0 && len(req.Outbox) > 0 {
		items = req.Outbox
	}

	results := make([]OutboxItemResult, 0, len(items))
	latestSnapshots := make(map[string]string, len(req.Snapshots))
	for k, v := range req.Snapshots {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			latestSnapshots[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}

	for _, item := range items {
		compID := strings.TrimSpace(item.ComponentID)
		actID := strings.TrimSpace(item.ActionID)
		if compID == "" || strings.TrimSpace(item.Action) == "" {
			results = append(results, OutboxItemResult{
				ActionID:  actID,
				ID:        compID,
				Action:    item.Action,
				Status:    "error",
				ErrorCode: "bad_request",
				Error:     "Component ID and action name are required.",
			})
			continue
		}

		snap := strings.TrimSpace(item.Snapshot)
		if latest, ok := latestSnapshots[compID]; ok && latest != "" {
			snap = latest
		}
		if snap == "" {
			snap = e.resolveActiveSessionSnapshot(p, compID)
		}

		resEnvs := e.executeStatelessHTTPAction(r.Context(), p, Envelope{
			Version:   ProtocolVersion,
			Type:      "action",
			ID:        compID,
			Component: strings.TrimSpace(item.Component),
			Action:    strings.TrimSpace(item.Action),
			ActionID:  actID,
			Revision:  item.BaseRevision,
			Snapshot:  snap,
			Params:    item.Params,
		})
		if len(resEnvs) == 0 {
			// Post-commit disconnect simulated via AfterActionCommit before client receives ACK.
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, hErr := hj.Hijack(); hErr == nil {
					_ = conn.Close()
					return
				}
			}
			w.WriteHeader(http.StatusBadGateway)
			return
		}

		itemRes := OutboxItemResult{
			ActionID: actID,
			ID:       compID,
			Action:   item.Action,
			Status:   "ok",
		}
		for _, env := range resEnvs {
			if env.Type == "patch" {
				itemRes.Revision = env.Revision
				itemRes.HTML = env.HTML
				itemRes.Snapshot = env.Snapshot
			}
			if env.Type == "ack" {
				if env.Revision > 0 {
					itemRes.Revision = env.Revision
				}
				if env.HTML != "" {
					itemRes.HTML = env.HTML
				}
				if env.Snapshot != "" {
					itemRes.Snapshot = env.Snapshot
				}
				switch env.Status {
				case "ok":
					itemRes.Status = "ok"
					if itemRes.Snapshot != "" {
						latestSnapshots[compID] = itemRes.Snapshot
					}
				case "duplicate_ignored":
					itemRes.Status = "duplicate_ignored"
					if itemRes.Snapshot != "" {
						latestSnapshots[compID] = itemRes.Snapshot
					}
				case "validation_failed":
					itemRes.Status = "error"
					itemRes.ErrorCode = env.ErrorCode
					if itemRes.ErrorCode == "" {
						itemRes.ErrorCode = "validation_failed"
					}
					itemRes.Errors = env.Errors
					itemRes.Error = env.Error
					if itemRes.Error == "" {
						itemRes.Error = "Validation failed."
					}
				default:
					itemRes.Status = "error"
					itemRes.ErrorCode = env.ErrorCode
					itemRes.Errors = env.Errors
					itemRes.Error = env.Error
					if itemRes.ErrorCode == "revision_conflict" && itemRes.Snapshot != "" {
						latestSnapshots[compID] = itemRes.Snapshot
					}
				}
			}
		}
		results = append(results, itemRes)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"v":             ProtocolVersion,
		"type":          "outbox_ack",
		"ok":            true,
		"status":        "ok",
		"received":      len(items),
		"sequence":      e.seqCounter.Add(1),
		"results":       results,
		"outboxResults": results,
	})
}

// ============================================================================
// Apex v0.5 Frontier 2: Named Component Slots & DOM Portal Teleportation
// ============================================================================

// SlotMap holds named HTML fragments passed from a parent component into a child or layout.
type SlotMap map[string]HTML

// Get returns the named slot HTML or fallback if the slot is empty/absent.
func (s SlotMap) Get(name string, fallback ...HTML) HTML {
	if s != nil {
		if v, ok := s[name]; ok && v != "" {
			return v
		}
	}
	if len(fallback) > 0 {
		return fallback[0]
	}
	return ""
}

// Has reports whether a non-empty slot is registered under name.
func (s SlotMap) Has(name string) bool {
	if s == nil {
		return false
	}
	return s[name] != ""
}

// TeleportEffect instructs the browser runtime to project rendered HTML into an
// external DOM container outside the component's own subtree (e.g. "#modal-portal" or "body")
// while preserving data-live-owner so actions inside the portal dispatch back to this component.
type TeleportEffect struct {
	Target   string `json:"target"`
	PortalID string `json:"portalId"`
	Mode     string `json:"mode"` // "replace", "append", "remove"
	OwnerID  string `json:"ownerId,omitempty"`
	HTML     string `json:"html,omitempty"`
}

// Teleport projects rendered HTML into targetSelector (e.g., "#live-portal-root" or "body")
// identified by portalID, tagging the teleported container with data-live-owner="<compID>"
// so any live:click / live:submit directives inside the teleported DOM still route to this component.
func (b *ComponentBase) Teleport(targetSelector, portalID string, content HTML) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.effects.Teleports = append(b.effects.Teleports, TeleportEffect{
		Target:   strings.TrimSpace(targetSelector),
		PortalID: strings.TrimSpace(portalID),
		Mode:     "replace",
		OwnerID:  b.id,
		HTML:     string(content),
	})
}

// RemoveTeleport removes a previously teleported portal by portalID from targetSelector.
func (b *ComponentBase) RemoveTeleport(targetSelector, portalID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.effects.Teleports = append(b.effects.Teleports, TeleportEffect{
		Target:   strings.TrimSpace(targetSelector),
		PortalID: strings.TrimSpace(portalID),
		Mode:     "remove",
		OwnerID:  b.id,
	})
}

// ============================================================================
// Apex v0.5 Frontier 3: Server-Authoritative Multi-Step Live Wizard State Machine
// ============================================================================

// WizardStepSpec defines a single step in a server-authoritative LiveWizard.
type WizardStepSpec[T any] struct {
	ID          string
	Title       string
	Description string
	Validate    func(ctx context.Context, state *T, bag *ErrorBag) error
}

// LiveWizard manages a multi-step validated form workflow with step-history checkpoints
// and accessible ARIA stepper rendering.
type LiveWizard[T any] struct {
	mu          sync.Mutex
	steps       []WizardStepSpec[T]
	currentIdx  int
	maxReached  int
	completed   bool
	checkpoints map[int]T
}

// NewLiveWizard creates a new multi-step wizard state machine.
func NewLiveWizard[T any](steps ...WizardStepSpec[T]) *LiveWizard[T] {
	return &LiveWizard[T]{
		steps:       steps,
		currentIdx:  0,
		maxReached:  0,
		checkpoints: make(map[int]T),
	}
}

// CurrentIndex returns the 0-based active step index.
func (w *LiveWizard[T]) CurrentIndex() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.currentIdx
}

// SetCurrentIndex restores the 0-based active step index (clamped to valid bounds).
func (w *LiveWizard[T]) SetCurrentIndex(idx int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if idx < 0 {
		idx = 0
	}
	if len(w.steps) > 0 && idx >= len(w.steps) {
		idx = len(w.steps) - 1
	}
	w.currentIdx = idx
	if idx > w.maxReached {
		w.maxReached = idx
	}
}

// CurrentStep returns the active WizardStepSpec.
func (w *LiveWizard[T]) CurrentStep() WizardStepSpec[T] {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.steps) == 0 {
		return WizardStepSpec[T]{}
	}
	return w.steps[w.currentIdx]
}

// Completed reports whether the final step has been validated and completed.
func (w *LiveWizard[T]) Completed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.completed
}

// ProgressPercent returns an integer completion percentage (0..100).
func (w *LiveWizard[T]) ProgressPercent() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.completed {
		return 100
	}
	if len(w.steps) <= 1 {
		return 0
	}
	return (w.currentIdx * 100) / len(w.steps)
}

// Next validates the current step using its configured Validate callback; if valid, saves a
// state checkpoint and advances to the next step (or marks the wizard completed on the last step).
func (w *LiveWizard[T]) Next(ctx context.Context, state *T, bag *ErrorBag) error {
	w.mu.Lock()
	if len(w.steps) == 0 {
		w.mu.Unlock()
		return nil
	}
	cur := w.steps[w.currentIdx]
	w.mu.Unlock()

	if cur.Validate != nil {
		if err := cur.Validate(ctx, state, bag); err != nil {
			if bag != nil && bag.Any() {
				return &ValidationError{
					Message: err.Error(),
					Fields:  bag.All(),
				}
			}
			return err
		}
	}
	if bag != nil && bag.Any() {
		return &ValidationError{
			Message: "Please complete all required fields for " + cur.Title + ".",
			Fields:  bag.All(),
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if state != nil {
		w.checkpoints[w.currentIdx] = *state
	}
	if w.currentIdx+1 < len(w.steps) {
		w.currentIdx++
		if w.currentIdx > w.maxReached {
			w.maxReached = w.currentIdx
		}
	} else {
		w.completed = true
	}
	return nil
}

// Prev moves back one step without losing state.
func (w *LiveWizard[T]) Prev() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.completed {
		w.completed = false
		return
	}
	if w.currentIdx > 0 {
		w.currentIdx--
	}
}

// Checkpoint returns the saved state snapshot for stepIdx, if any.
func (w *LiveWizard[T]) Checkpoint(stepIdx int) (T, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	v, ok := w.checkpoints[stepIdx]
	return v, ok
}

// RenderStepperHTML renders an accessible WCAG 2.2 AA `<nav aria-label="Wizard progress">`
// with `aria-current="step"` on the active step.
func (w *LiveWizard[T]) RenderStepperHTML() HTML {
	w.mu.Lock()
	defer w.mu.Unlock()
	var b strings.Builder
	b.WriteString(`<nav aria-label="Wizard progress" class="live-wizard-stepper"><ol style="display:flex;gap:0.75rem;list-style:none;padding:0;margin:0 0 1rem 0;flex-wrap:wrap;">`)
	for i, st := range w.steps {
		isCurrent := i == w.currentIdx && !w.completed
		isDone := i < w.currentIdx || w.completed
		b.WriteString(`<li data-wizard-step="`)
		b.WriteString(html.EscapeString(st.ID))
		b.WriteString(`"`)
		if isCurrent {
			b.WriteString(` aria-current="step"`)
		}
		b.WriteString(` style="padding:0.35rem 0.75rem;border-radius:999px;font-size:0.85rem;border:1px solid #cbd5e1;`)
		if isCurrent {
			b.WriteString(`background:#0f766e;color:#fff;font-weight:600;`)
		} else if isDone {
			b.WriteString(`background:#f0fdf4;color:#166534;border-color:#86efac;`)
		} else {
			b.WriteString(`background:#f8fafc;color:#64748b;`)
		}
		b.WriteString(`">`)
		b.WriteString(fmt.Sprintf("%d. %s", i+1, html.EscapeString(st.Title)))
		if isDone {
			b.WriteString(` ✓`)
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ol></nav>`)
	return HTML(b.String())
}

// ============================================================================
// Apex v0.5 Frontier 4: Prometheus / OpenMetrics Operational Exporter
// ============================================================================

// PrometheusMetrics formats the Engine's operational telemetry, FlightRecorder depth,
// and active CollaboratorCursor counts in standard Prometheus / OpenMetrics text exposition format.
func (e *Engine) PrometheusMetrics() string {
	st := e.Stats()
	flightRecords := 0
	if e.flightRecorder != nil {
		flightRecords = len(e.flightRecorder.Entries(""))
	}

	var b strings.Builder
	writeMetric := func(name, mType, help string, val any) {
		b.WriteString("# HELP " + name + " " + help + "\n")
		b.WriteString("# TYPE " + name + " " + mType + "\n")
		b.WriteString(fmt.Sprintf("%s %v\n", name, val))
	}

	writeMetric("rawgo_live_active_connections", "gauge", "Current number of open WebSocket/SSE/TCP Live connections.", st.ActiveConnections)
	writeMetric("rawgo_live_active_components", "gauge", "Current number of hydrated Live component instances across active connections.", st.ActiveComponents)
	writeMetric("rawgo_live_mounts_total", "counter", "Total number of SSR and WebSocket component mounts.", st.TotalMounts)
	writeMetric("rawgo_live_actions_processed_total", "counter", "Total number of Live actions processed.", st.ActionsProcessed)
	writeMetric("rawgo_live_action_errors_total", "counter", "Total number of Live actions returning validation or runtime errors.", st.ActionErrorsTotal)
	writeMetric("rawgo_live_action_latency_avg_ns", "gauge", "Average server action execution latency in nanoseconds.", st.ActionLatencyAvgNs)
	writeMetric("rawgo_live_action_latency_max_ns", "gauge", "Maximum server action execution latency in nanoseconds.", st.ActionLatencyMaxNs)
	writeMetric("rawgo_live_patches_sent_total", "counter", "Total number of DOM patch frames transmitted.", st.PatchesSent)
	writeMetric("rawgo_live_broadcasts_sent_total", "counter", "Total number of room broadcast frames transmitted.", st.BroadcastsSent)
	writeMetric("rawgo_live_reconnects_total", "counter", "Total number of client recovery_sync reconnections.", st.ReconnectsTotal)
	writeMetric("rawgo_live_resyncs_total", "counter", "Total number of component snapshot resynchronizations.", st.ResyncsTotal)
	writeMetric("rawgo_live_conflicts_total", "counter", "Total number of optimistic concurrency revision conflicts.", st.ConflictsTotal)
	writeMetric("rawgo_live_duplicates_ignored_total", "counter", "Total number of replay-safe duplicate action IDs deduplicated.", st.DuplicateActions)
	writeMetric("rawgo_live_security_rejections_total", "counter", "Total number of rejected origins, CSRF tokens, or tampered snapshots.", st.SecurityRejections)
	writeMetric("rawgo_live_flight_recorder_entries", "gauge", "Current number of historical state transitions in the FlightRecorder ring buffer.", flightRecords)
	return b.String()
}

func (e *Engine) handleHTTPMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(e.PrometheusMetrics()))
}
