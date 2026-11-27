package live

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// Thermosphere v0.9 Frontier 1: Zero-JS Accessible 2D Scalar-Field SVG Heatmap
// ============================================================================

// HeatmapSpec configures a WCAG 2.2 AA accessible (`role="img"`, `<title>`, `<desc>`)
// 2D scalar-field SVG matrix heatmap whose cells morph smoothly in-place via `data-live-key`.
type HeatmapSpec struct {
	ID          string
	Title       string
	Description string
	Width       int
	Height      int
	Palette     string // "viridis" (default), "plasma", or "ocean"
	RowLabels   []string
	ColLabels   []string
	Matrix      [][]float64
	ShowLegend  bool
}

type rgbStop struct {
	r, g, b uint8
}

var (
	paletteViridis = [5]rgbStop{
		{68, 1, 84},
		{59, 82, 139},
		{33, 145, 140},
		{94, 201, 98},
		{253, 231, 37},
	}
	palettePlasma = [5]rgbStop{
		{13, 8, 135},
		{126, 3, 168},
		{204, 71, 120},
		{248, 149, 64},
		{240, 249, 33},
	}
	paletteOcean = [5]rgbStop{
		{15, 23, 42},
		{30, 64, 175},
		{13, 148, 136},
		{45, 212, 191},
		{204, 251, 241},
	}
)

func interpolateHeatmapColor(palette string, t float64) string {
	if math.IsNaN(t) || t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	stops := paletteViridis
	switch strings.ToLower(strings.TrimSpace(palette)) {
	case "plasma":
		stops = palettePlasma
	case "ocean":
		stops = paletteOcean
	}
	scaled := t * float64(len(stops)-1)
	idx := int(math.Floor(scaled))
	if idx >= len(stops)-1 {
		last := stops[len(stops)-1]
		return fmt.Sprintf("#%02x%02x%02x", last.r, last.g, last.b)
	}
	frac := scaled - float64(idx)
	a := stops[idx]
	b := stops[idx+1]
	lerp := func(x, y uint8) uint8 {
		return uint8(math.Round(float64(x) + frac*(float64(y)-float64(x))))
	}
	return fmt.Sprintf("#%02x%02x%02x", lerp(a.r, b.r), lerp(a.g, b.g), lerp(a.b, b.b))
}

// RenderHeatmapSVG renders a server-driven 2D scalar matrix as an accessible inline SVG
// (`role="img"`, `<title>`, `<desc>`, `display:block;`) with keyed `<rect>` cells.
func RenderHeatmapSVG(spec HeatmapSpec) HTML {
	w := spec.Width
	if w <= 0 {
		w = 320
	}
	h := spec.Height
	if h <= 0 {
		h = 160
	}
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-heatmap"
	}
	titleID := id + "-title"
	descID := id + "-desc"
	titleText := strings.TrimSpace(spec.Title)
	if titleText == "" {
		titleText = "Scalar Field Heatmap"
	}
	descText := strings.TrimSpace(spec.Description)
	if descText == "" {
		descText = "2D scalar matrix visualization"
	}

	rows := len(spec.Matrix)
	cols := 0
	minVal := math.Inf(1)
	maxVal := math.Inf(-1)
	for _, r := range spec.Matrix {
		if len(r) > cols {
			cols = len(r)
		}
		for _, v := range r {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				continue
			}
			if v < minVal {
				minVal = v
			}
			if v > maxVal {
				maxVal = v
			}
		}
	}
	if math.IsInf(minVal, 1) {
		minVal = 0
		maxVal = 1
	}
	span := maxVal - minVal
	if math.Abs(span) < 1e-12 {
		span = 1.0
	}

	padLeft := 10.0
	if len(spec.RowLabels) > 0 {
		padLeft = 42.0
	}
	padTop := 8.0
	padRight := 10.0
	padBottom := 12.0
	if spec.ShowLegend {
		padBottom = 26.0
	} else if len(spec.ColLabels) > 0 {
		padBottom = 20.0
	}

	gridW := math.Max(24.0, float64(w)-padLeft-padRight)
	gridH := math.Max(24.0, float64(h)-padTop-padBottom)

	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<svg id=%q role="img" aria-labelledby="%s %s" viewBox="0 0 %d %d" width="100%%" height="%d" data-live-chart="heatmap" data-min="%.4f" data-max="%.4f" style="display:block;inline-size:100%%;overflow:visible;">`,
		html.EscapeString(id),
		html.EscapeString(titleID),
		html.EscapeString(descID),
		w, h, h,
		minVal, maxVal,
	))
	b.WriteString(fmt.Sprintf(`<title id=%q>%s</title>`, html.EscapeString(titleID), html.EscapeString(titleText)))
	b.WriteString(fmt.Sprintf(`<desc id=%q>%s (range %.3f to %.3f)</desc>`, html.EscapeString(descID), html.EscapeString(descText), minVal, maxVal))

	if rows > 0 && cols > 0 {
		cellW := gridW / float64(cols)
		cellH := gridH / float64(rows)
		for rIdx := 0; rIdx < rows; rIdx++ {
			rowLabel := fmt.Sprintf("R%d", rIdx+1)
			if rIdx < len(spec.RowLabels) && strings.TrimSpace(spec.RowLabels[rIdx]) != "" {
				rowLabel = spec.RowLabels[rIdx]
			}
			if len(spec.RowLabels) > 0 {
				ly := padTop + (float64(rIdx)+0.62)*cellH
				b.WriteString(fmt.Sprintf(
					`<text x="%.1f" y="%.1f" font-size="9" fill="#475569" text-anchor="end">%s</text>`,
					padLeft-4.0, ly, html.EscapeString(rowLabel),
				))
			}
			for cIdx := 0; cIdx < cols; cIdx++ {
				val := minVal
				if cIdx < len(spec.Matrix[rIdx]) {
					val = spec.Matrix[rIdx][cIdx]
				}
				colLabel := fmt.Sprintf("C%d", cIdx+1)
				if cIdx < len(spec.ColLabels) && strings.TrimSpace(spec.ColLabels[cIdx]) != "" {
					colLabel = spec.ColLabels[cIdx]
				}
				norm := (val - minVal) / span
				color := interpolateHeatmapColor(spec.Palette, norm)
				x := padLeft + float64(cIdx)*cellW
				y := padTop + float64(rIdx)*cellH
				b.WriteString(fmt.Sprintf(
					`<rect data-live-key="%s-cell-%d-%d" x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="1.5" fill=%q stroke="rgba(255,255,255,0.22)" stroke-width="0.6"><title>%s × %s: %.4f</title></rect>`,
					html.EscapeString(id),
					rIdx, cIdx,
					x, y,
					math.Max(1.0, cellW-0.5),
					math.Max(1.0, cellH-0.5),
					color,
					html.EscapeString(rowLabel),
					html.EscapeString(colLabel),
					val,
				))
			}
		}
		if len(spec.ColLabels) > 0 && !spec.ShowLegend {
			for cIdx := 0; cIdx < cols && cIdx < len(spec.ColLabels); cIdx++ {
				lx := padLeft + (float64(cIdx)+0.5)*cellW
				b.WriteString(fmt.Sprintf(
					`<text x="%.1f" y="%.1f" font-size="9" fill="#475569" text-anchor="middle">%s</text>`,
					lx, padTop+gridH+11.0, html.EscapeString(spec.ColLabels[cIdx]),
				))
			}
		}
	}

	if spec.ShowLegend {
		legY := padTop + gridH + 6.0
		steps := 10
		segW := gridW / float64(steps)
		for i := 0; i < steps; i++ {
			t := float64(i) / float64(steps-1)
			col := interpolateHeatmapColor(spec.Palette, t)
			b.WriteString(fmt.Sprintf(
				`<rect data-live-key="%s-leg-%d" x="%.1f" y="%.1f" width="%.1f" height="6" fill=%q />`,
				html.EscapeString(id), i, padLeft+float64(i)*segW, legY, segW+0.5, col,
			))
		}
		b.WriteString(fmt.Sprintf(
			`<text x="%.1f" y="%.1f" font-size="8.5" fill="#475569" text-anchor="start">%.2f</text>`,
			padLeft, legY+15.0, minVal,
		))
		b.WriteString(fmt.Sprintf(
			`<text x="%.1f" y="%.1f" font-size="8.5" fill="#475569" text-anchor="end">%.2f</text>`,
			padLeft+gridW, legY+15.0, maxVal,
		))
	}

	b.WriteString(`</svg>`)
	return HTML(b.String())
}

// ============================================================================
// Thermosphere v0.9 Frontier 2: Server-Authoritative Accessible Split-Pane
// ============================================================================

// SplitPaneSpec configures a server-authoritative dual-pane workspace layout.
type SplitPaneSpec struct {
	ID             string
	Label          string
	Orientation    string  // "horizontal" (side-by-side panes, default) or "vertical" (stacked panes)
	InitialRatio   float64 // Percentage 10..90 (default 50)
	MinRatio       float64 // Minimum percentage (default 15)
	MaxRatio       float64 // Maximum percentage (default 85)
	PrimaryTitle   string
	SecondaryTitle string
}

// SplitPane holds serializable state for a keyboard- and pointer-resizable dual-pane layout.
type SplitPane struct {
	ID             string  `json:"id"`
	Label          string  `json:"label"`
	Orientation    string  `json:"orientation"`
	Ratio          float64 `json:"ratio"`
	MinRatio       float64 `json:"minRatio"`
	MaxRatio       float64 `json:"maxRatio"`
	Collapsed      bool    `json:"collapsed"`
	PrimaryTitle   string  `json:"primaryTitle,omitempty"`
	SecondaryTitle string  `json:"secondaryTitle,omitempty"`
}

// NewSplitPane constructs a SplitPane with validated bounds and accessible defaults.
func NewSplitPane(spec SplitPaneSpec) *SplitPane {
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-split"
	}
	label := strings.TrimSpace(spec.Label)
	if label == "" {
		label = "Resize workspace panels"
	}
	orient := strings.ToLower(strings.TrimSpace(spec.Orientation))
	if orient != "vertical" {
		orient = "horizontal"
	}
	minR := spec.MinRatio
	if minR < 5 || minR > 45 {
		minR = 15
	}
	maxR := spec.MaxRatio
	if maxR < 55 || maxR > 95 {
		maxR = 85
	}
	ratio := spec.InitialRatio
	if ratio <= 0 {
		ratio = 50
	}
	sp := &SplitPane{
		ID:             id,
		Label:          label,
		Orientation:    orient,
		Ratio:          ratio,
		MinRatio:       minR,
		MaxRatio:       maxR,
		PrimaryTitle:   strings.TrimSpace(spec.PrimaryTitle),
		SecondaryTitle: strings.TrimSpace(spec.SecondaryTitle),
	}
	sp.SetRatio(ratio)
	return sp
}

// SetRatio clamps and updates the split ratio (in percentage points MinRatio..MaxRatio).
func (sp *SplitPane) SetRatio(pct float64) float64 {
	if sp == nil {
		return 50
	}
	if sp.MinRatio <= 0 {
		sp.MinRatio = 15
	}
	if sp.MaxRatio <= sp.MinRatio {
		sp.MaxRatio = 85
	}
	if math.IsNaN(pct) {
		return sp.Ratio
	}
	if pct < sp.MinRatio {
		pct = sp.MinRatio
	}
	if pct > sp.MaxRatio {
		pct = sp.MaxRatio
	}
	sp.Ratio = math.Round(pct*10) / 10
	sp.Collapsed = false
	return sp.Ratio
}

// Step adjusts Ratio by deltaPct (e.g. -5 or +5 from keyboard arrow keys).
func (sp *SplitPane) Step(deltaPct float64) float64 {
	if sp == nil {
		return 50
	}
	return sp.SetRatio(sp.Ratio + deltaPct)
}

// ToggleCollapse collapses or restores the secondary pane.
func (sp *SplitPane) ToggleCollapse() bool {
	if sp == nil {
		return false
	}
	sp.Collapsed = !sp.Collapsed
	return sp.Collapsed
}

// RenderSplitPaneHTML renders a WCAG 2.2 AA WAI-ARIA Window Splitter (`role="separator"`,
// `tabindex="0"`, `aria-valuenow`, `aria-valuemin`, `aria-valuemax`, `aria-controls`)
// with >=24x24 CSS px target sizing, axis-scoped `touch-action`, and `min-inline-size:0` panes.
func (sp *SplitPane) RenderSplitPaneHTML(resizeAction string, primaryHTML, secondaryHTML HTML) HTML {
	if sp == nil {
		sp = NewSplitPane(SplitPaneSpec{})
	}
	act := strings.TrimSpace(resizeAction)
	if act == "" {
		act = "ResizeSplitPane"
	}
	id := sanitizeDOMID(sp.ID)
	if id == "" {
		id = "live-split"
	}
	primID := id + "-primary"
	secID := id + "-secondary"
	sepID := id + "-separator"

	isVerticalStack := sp.Orientation == "vertical"
	// Note: WAI-ARIA separator orientation is perpendicular to layout axis:
	// Side-by-side horizontal panes have a "vertical" divider bar; stacked vertical panes have a "horizontal" divider bar.
	ariaOrientation := "vertical"
	touchAction := "pan-y"
	cursor := "col-resize"
	primaryPct := sp.Ratio
	if sp.Collapsed {
		primaryPct = 100
	}
	secondaryPct := math.Max(0, 100.0-primaryPct)

	gridTemplate := fmt.Sprintf("grid-template-columns:minmax(0,%.1ffr) auto minmax(0,%.1ffr);", primaryPct, secondaryPct)
	if sp.Collapsed {
		gridTemplate = "grid-template-columns:minmax(0,1fr) auto;"
	}
	if isVerticalStack {
		ariaOrientation = "horizontal"
		touchAction = "pan-x"
		cursor = "row-resize"
		gridTemplate = fmt.Sprintf("grid-template-rows:minmax(0,%.1ffr) auto minmax(0,%.1ffr);", primaryPct, secondaryPct)
		if sp.Collapsed {
			gridTemplate = "grid-template-rows:minmax(0,1fr) auto;"
		}
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<div id=%q data-live-split=%q data-live-split-orientation=%q style="display:grid;%sgap:0.5rem;min-inline-size:0;align-items:stretch;">`,
		html.EscapeString(id),
		html.EscapeString(id),
		html.EscapeString(sp.Orientation),
		gridTemplate,
	))

	b.WriteString(fmt.Sprintf(
		`<div id=%q data-live-key="%s-primary" style="min-inline-size:0;min-block-size:0;overflow:auto;">`,
		html.EscapeString(primID),
		html.EscapeString(id),
	))
	b.WriteString(string(primaryHTML))
	b.WriteString(`</div>`)

	nowVal := int(math.Round(primaryPct))
	minVal := int(math.Round(sp.MinRatio))
	maxVal := int(math.Round(sp.MaxRatio))
	b.WriteString(fmt.Sprintf(
		`<div id=%q role="separator" tabindex="0" aria-label=%q aria-orientation=%q aria-valuenow="%d" aria-valuemin="%d" aria-valuemax="%d" aria-controls="%s %s" data-live-split-handle=%q data-live-split-action=%q style="display:flex;align-items:center;justify-content:center;min-inline-size:24px;min-block-size:24px;touch-action:%s;cursor:%s;background:#e2e8f0;border-radius:0.375rem;user-select:none;" title=%q><span aria-hidden="true" style="font-size:0.75rem;color:#475569;">⋮</span></div>`,
		html.EscapeString(sepID),
		html.EscapeString(sp.Label),
		ariaOrientation,
		nowVal, minVal, maxVal,
		html.EscapeString(primID),
		html.EscapeString(secID),
		html.EscapeString(id),
		html.EscapeString(act),
		touchAction,
		cursor,
		html.EscapeString(sp.Label),
	))

	if sp.Collapsed {
		b.WriteString(fmt.Sprintf(
			`<div id=%q data-live-key="%s-secondary" hidden style="min-inline-size:0;min-block-size:0;"></div>`,
			html.EscapeString(secID),
			html.EscapeString(id),
		))
	} else {
		b.WriteString(fmt.Sprintf(
			`<div id=%q data-live-key="%s-secondary" style="min-inline-size:0;min-block-size:0;overflow:auto;">`,
			html.EscapeString(secID),
			html.EscapeString(id),
		))
		b.WriteString(string(secondaryHTML))
		b.WriteString(`</div>`)
	}

	b.WriteString(`</div>`)
	return HTML(b.String())
}

// ============================================================================
// Thermosphere v0.9 Frontier 3: Declarative Keyboard Chord & Shortcut Registry
// ============================================================================

// ShortcutSpec defines a declarative keyboard shortcut bound to a server component action.
type ShortcutSpec struct {
	Key            string `json:"key"`            // e.g. "Mod+Z", "Mod+Shift+Z", "Alt+R", "?"
	Action         string `json:"action"`         // e.g. "UndoEdit"
	Description    string `json:"description"`    // Human-readable legend label
	AllowInInputs  bool   `json:"allowInInputs"`  // Fire even when focus is inside <input>/<textarea>
	PreventDefault bool   `json:"preventDefault"` // Call ev.preventDefault() when matched
}

func formatARIAKeyShortcuts(chord string) string {
	trimmed := strings.TrimSpace(chord)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "Mod+") || strings.Contains(trimmed, "mod+") {
		ctrlForm := strings.ReplaceAll(strings.ReplaceAll(trimmed, "Mod+", "Control+"), "mod+", "Control+")
		metaForm := strings.ReplaceAll(strings.ReplaceAll(trimmed, "Mod+", "Meta+"), "mod+", "Meta+")
		return ctrlForm + " " + metaForm
	}
	return trimmed
}

// ShortcutAttrs emits WAI-ARIA `aria-keyshortcuts` alongside `data-live-shortcut` and
// `data-live-shortcut-action` so the client runtime delegates key chords without colliding with text inputs.
func ShortcutAttrs(spec ShortcutSpec) template.HTMLAttr {
	key := strings.TrimSpace(spec.Key)
	act := strings.TrimSpace(spec.Action)
	if key == "" || act == "" {
		return ""
	}
	ariaChord := formatARIAKeyShortcuts(key)
	parts := []string{
		fmt.Sprintf(`aria-keyshortcuts=%q`, html.EscapeString(ariaChord)),
		fmt.Sprintf(`data-live-shortcut=%q`, html.EscapeString(key)),
		fmt.Sprintf(`data-live-shortcut-action=%q`, html.EscapeString(act)),
	}
	if spec.AllowInInputs {
		parts = append(parts, `data-live-shortcut-inputs="true"`)
	}
	if spec.PreventDefault {
		parts = append(parts, `data-live-shortcut-prevent="true"`)
	}
	return template.HTMLAttr(strings.Join(parts, " "))
}

// ShortcutRegistry maintains an ordered list of component keyboard shortcuts and renders an accessible legend.
type ShortcutRegistry struct {
	mu       sync.RWMutex
	bindings []ShortcutSpec
}

// NewShortcutRegistry creates a ShortcutRegistry pre-populated with optional initial bindings.
func NewShortcutRegistry(initial ...ShortcutSpec) *ShortcutRegistry {
	reg := &ShortcutRegistry{}
	for _, b := range initial {
		reg.Register(b)
	}
	return reg
}

// Register adds or updates a shortcut binding by Key.
func (r *ShortcutRegistry) Register(spec ShortcutSpec) {
	if r == nil {
		return
	}
	spec.Key = strings.TrimSpace(spec.Key)
	spec.Action = strings.TrimSpace(spec.Action)
	if spec.Key == "" || spec.Action == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.bindings {
		if strings.EqualFold(r.bindings[i].Key, spec.Key) {
			r.bindings[i] = spec
			return
		}
	}
	r.bindings = append(r.bindings, spec)
}

// Bindings returns a snapshot copy of registered ShortcutSpecs.
func (r *ShortcutRegistry) Bindings() []ShortcutSpec {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ShortcutSpec, len(r.bindings))
	copy(out, r.bindings)
	return out
}

// RenderLegendHTML renders a semantic `<dl>` cheat-sheet of registered keyboard chords.
func (r *ShortcutRegistry) RenderLegendHTML(id string) HTML {
	list := r.Bindings()
	cleanID := sanitizeDOMID(id)
	if cleanID == "" {
		cleanID = "live-shortcuts-legend"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<dl id=%q data-live-shortcut-legend="true" style="display:grid;grid-template-columns:max-content 1fr;gap:0.35rem 0.85rem;margin:0;font-size:0.82rem;">`,
		html.EscapeString(cleanID),
	))
	for _, item := range list {
		desc := item.Description
		if desc == "" {
			desc = item.Action
		}
		b.WriteString(fmt.Sprintf(
			`<dt><kbd style="background:#f1f5f9;border:1px solid #cbd5e1;border-radius:0.25rem;padding:0.1rem 0.35rem;font-family:monospace;font-size:0.78rem;">%s</kbd></dt><dd style="margin:0;color:#334155;">%s</dd>`,
			html.EscapeString(item.Key),
			html.EscapeString(desc),
		))
	}
	b.WriteString(`</dl>`)
	return HTML(b.String())
}

// ============================================================================
// Thermosphere v0.9 Frontier 4: Per-Action Server Flood Guard & Client Timing
// ============================================================================

// ActionRatePolicy configures fine-grained per-(session, component, action) sliding-window
// flood protection on top of the connection-level token bucket.
type ActionRatePolicy struct {
	Enabled       bool
	Window        time.Duration
	MaxActions    int
	ExemptActions []string
}

type actionWindowTracker struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}

func newActionWindowTracker() *actionWindowTracker {
	return &actionWindowTracker{
		buckets: make(map[string][]time.Time),
	}
}

func (t *actionWindowTracker) allow(key string, now time.Time, window time.Duration, maxActions int) bool {
	if t == nil || maxActions <= 0 || window <= 0 {
		return true
	}
	cutoff := now.Add(-window)
	t.mu.Lock()
	defer t.mu.Unlock()
	prev := t.buckets[key]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= maxActions {
		t.buckets[key] = kept
		return false
	}
	kept = append(kept, now)
	t.buckets[key] = kept
	return true
}

func (t *actionWindowTracker) sweep(now time.Time, maxWindow time.Duration) {
	if t == nil || maxWindow <= 0 {
		return
	}
	cutoff := now.Add(-maxWindow)
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, timestamps := range t.buckets {
		kept := timestamps[:0]
		for _, ts := range timestamps {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		if len(kept) == 0 {
			delete(t.buckets, k)
		} else {
			t.buckets[k] = kept
		}
	}
}

// SetActionRatePolicy installs or updates the per-action sliding-window flood policy atomically.
func (e *Engine) SetActionRatePolicy(policy ActionRatePolicy) {
	cp := policy
	if len(policy.ExemptActions) > 0 {
		cp.ExemptActions = append([]string(nil), policy.ExemptActions...)
	}
	e.actionRatePolicy.Store(&cp)
}

// ActionRatePolicy returns the active ActionRatePolicy on the Engine.
func (e *Engine) ActionRatePolicy() ActionRatePolicy {
	if p := e.actionRatePolicy.Load(); p != nil {
		return *p
	}
	return ActionRatePolicy{}
}

func (e *Engine) allowActionByPolicy(sessionID, componentID, action string, now time.Time) bool {
	pol := e.ActionRatePolicy()
	if !pol.Enabled || pol.MaxActions <= 0 || pol.Window <= 0 {
		return true
	}
	actTrim := strings.TrimSpace(action)
	for _, ex := range pol.ExemptActions {
		if strings.EqualFold(strings.TrimSpace(ex), actTrim) {
			return true
		}
	}
	if e.actionWindows == nil {
		return true
	}
	key := sessionID + "|" + componentID + "|" + strings.ToLower(actTrim)
	return e.actionWindows.allow(key, now, pol.Window, pol.MaxActions)
}

// DebounceAttrs returns `data-live-debounce="<ms>"` for declarative client-side action debouncing.
func DebounceAttrs(waitMs int) template.HTMLAttr {
	if waitMs <= 0 {
		waitMs = 200
	}
	return template.HTMLAttr(fmt.Sprintf(`data-live-debounce="%d"`, waitMs))
}

// ThrottleAttrs returns `data-live-throttle="<ms>"` for declarative client-side action throttling.
func ThrottleAttrs(waitMs int) template.HTMLAttr {
	if waitMs <= 0 {
		waitMs = 200
	}
	return template.HTMLAttr(fmt.Sprintf(`data-live-throttle="%d"`, waitMs))
}
