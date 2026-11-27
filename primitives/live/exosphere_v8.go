package live

import (
	"fmt"
	"html"
	"html/template"
	"strings"
)

// ============================================================================
// Exosphere v0.8 Frontier 1: CSS View Transitions API & Shared-Element Morphing
// ============================================================================

// ViewTransitionEffect instructs the browser runtime to wrap the incoming DOM
// patch in `document.startViewTransition(...)` (respecting `prefers-reduced-motion`).
type ViewTransitionEffect struct {
	Name  string `json:"name,omitempty"`
	Class string `json:"class,omitempty"`
}

// WithViewTransition marks the current component render turn to animate via the
// browser View Transitions API (`document.startViewTransition`).
func (b *ComponentBase) WithViewTransition(name, transitionClass string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.effects.ViewTransition = &ViewTransitionEffect{
		Name:  strings.TrimSpace(name),
		Class: strings.TrimSpace(transitionClass),
	}
}

// ViewTransitionAttrs returns a safe `template.HTMLAttr` binding `view-transition-name`
// and `data-live-vt` on any HTML element so shared elements morph smoothly across states.
func ViewTransitionAttrs(transitionName string) template.HTMLAttr {
	clean := sanitizeDOMID(strings.TrimSpace(transitionName))
	if clean == "" {
		return ""
	}
	return template.HTMLAttr(fmt.Sprintf(
		`data-live-vt=%q style="view-transition-name:%s;"`,
		html.EscapeString(clean),
		html.EscapeString(clean),
	))
}

// ============================================================================
// Exosphere v0.8 Frontier 2: Server-Authoritative Undo / Redo Command History
// ============================================================================

// HistoryEntry records a labeled state snapshot in a LiveHistory stack.
type HistoryEntry[T any] struct {
	Label string `json:"label"`
	State T      `json:"state"`
}

// LiveHistory manages a bounded, server-authoritative undo/redo history stack
// for any value type T.
type LiveHistory[T any] struct {
	MaxDepth int               `json:"maxDepth"`
	Past     []HistoryEntry[T] `json:"past"`
	Present  HistoryEntry[T]   `json:"present"`
	Future   []HistoryEntry[T] `json:"future"`
}

// NewLiveHistory creates a new LiveHistory initialized with initialState.
func NewLiveHistory[T any](label string, initialState T, maxDepth int) *LiveHistory[T] {
	if maxDepth <= 0 {
		maxDepth = 32
	}
	return &LiveHistory[T]{
		MaxDepth: maxDepth,
		Present: HistoryEntry[T]{
			Label: label,
			State: initialState,
		},
	}
}

// Push records a new state transition, clearing the redo stack and bounding Past to MaxDepth.
func (h *LiveHistory[T]) Push(label string, nextState T) {
	if h.MaxDepth <= 0 {
		h.MaxDepth = 32
	}
	h.Past = append(h.Past, h.Present)
	if len(h.Past) > h.MaxDepth {
		h.Past = append([]HistoryEntry[T](nil), h.Past[len(h.Past)-h.MaxDepth:]...)
	}
	h.Present = HistoryEntry[T]{
		Label: label,
		State: nextState,
	}
	h.Future = nil
}

// CanUndo reports whether at least one prior state is available.
func (h *LiveHistory[T]) CanUndo() bool {
	return len(h.Past) > 0
}

// CanRedo reports whether at least one undone state is available to redo.
func (h *LiveHistory[T]) CanRedo() bool {
	return len(h.Future) > 0
}

// Undo steps back one entry in the history stack and returns the restored state.
func (h *LiveHistory[T]) Undo() (T, bool) {
	if len(h.Past) == 0 {
		return h.Present.State, false
	}
	lastIdx := len(h.Past) - 1
	prev := h.Past[lastIdx]
	h.Past = h.Past[:lastIdx]
	h.Future = append([]HistoryEntry[T]{h.Present}, h.Future...)
	h.Present = prev
	return h.Present.State, true
}

// Redo steps forward one entry in the redo stack and returns the restored state.
func (h *LiveHistory[T]) Redo() (T, bool) {
	if len(h.Future) == 0 {
		return h.Present.State, false
	}
	next := h.Future[0]
	h.Future = h.Future[1:]
	h.Past = append(h.Past, h.Present)
	h.Present = next
	return h.Present.State, true
}

// Current returns the active state and its label.
func (h *LiveHistory[T]) Current() (string, T) {
	return h.Present.Label, h.Present.State
}

// ============================================================================
// Exosphere v0.8 Frontier 3: Reactive IntersectionObserver Viewport Triggers
// ============================================================================

// IntersectSpec configures a declarative IntersectionObserver trigger on an element.
type IntersectSpec struct {
	Action     string
	Once       bool
	RootMargin string
	Threshold  float64
}

// IntersectAttrs renders safe HTML attributes (`data-live-intersect`, `data-live-intersect-once`,
// `data-live-intersect-margin`) that trigger a server component action when the element scrolls into view.
func IntersectAttrs(spec IntersectSpec) template.HTMLAttr {
	act := strings.TrimSpace(spec.Action)
	if act == "" {
		return ""
	}
	var parts []string
	parts = append(parts, fmt.Sprintf(`data-live-intersect=%q`, html.EscapeString(act)))
	if spec.Once {
		parts = append(parts, `data-live-intersect-once="true"`)
	}
	if m := strings.TrimSpace(spec.RootMargin); m != "" {
		parts = append(parts, fmt.Sprintf(`data-live-intersect-margin=%q`, html.EscapeString(m)))
	}
	if spec.Threshold > 0 && spec.Threshold <= 1.0 {
		parts = append(parts, fmt.Sprintf(`data-live-intersect-threshold="%.2f"`, spec.Threshold))
	}
	return template.HTMLAttr(strings.Join(parts, " "))
}

// ============================================================================
// Exosphere v0.8 Frontier 4: Multi-Tenant & Per-Component Render Quota Policy
// ============================================================================

// ComponentQuotaPolicy enforces per-component render payload budgets to protect
// multi-tenant clusters from noisy-neighbor DOM bloat.
type ComponentQuotaPolicy struct {
	Enabled       bool
	MaxPatchBytes int
}

// SetQuotaPolicy installs or clears a ComponentQuotaPolicy on the Engine atomically.
func (e *Engine) SetQuotaPolicy(policy ComponentQuotaPolicy) {
	cp := policy
	e.quotaPolicy.Store(&cp)
}

// QuotaPolicy returns the active ComponentQuotaPolicy on the Engine.
func (e *Engine) QuotaPolicy() ComponentQuotaPolicy {
	if p := e.quotaPolicy.Load(); p != nil {
		return *p
	}
	return ComponentQuotaPolicy{}
}
