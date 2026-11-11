package live

import (
	"fmt"
	"html"
	"math"
	"sort"
	"strings"
	"sync"
)

// ============================================================================
// Heliosphere v1.2 Frontier 1: Server-Driven Sankey / Alluvial Conservation SVG
// ============================================================================

// SankeyNode defines a stage node in a conservation-flow Sankey / Alluvial diagram.
type SankeyNode struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Layer int    `json:"layer,omitempty"` // 0-based column stage; auto-derived when AutoLayer or all zero
	Badge string `json:"badge,omitempty"`
}

// SankeyLink defines a directed conservation flow between two Sankey nodes.
type SankeyLink struct {
	Key    string  `json:"key,omitempty"`
	Source string  `json:"source"`
	Target string  `json:"target"`
	Value  float64 `json:"value"`
	Label  string  `json:"label,omitempty"`
}

// SankeySpec configures a server-driven, WCAG 2.2 AA accessible (`<figure>`, `<figcaption>`,
// `<svg role="img" aria-labelledby="...">`, and semantic fallback `<table>`) Sankey flow diagram.
type SankeySpec struct {
	ID          string
	Title       string
	Description string
	Caption     string
	Width       int
	Height      int
	Palette     string // "viridis" (default), "plasma", or "ocean"
	Unit        string
	AutoLayer   bool
	ShowLegend  bool
	Nodes       []SankeyNode
	Links       []SankeyLink
}

type sankeyLayoutNode struct {
	SankeyNode
	index      int
	layer      int
	inFlow     float64
	outFlow    float64
	throughput float64
	x0, x1     float64
	y0, y1     float64
	inCursor   float64
	outCursor  float64
}

// RenderSankeySVG computes topological layer assignment, 2-pass Sugiyama barycenter crossing
// reduction, and conservation-proportional cubic Bézier ribbons, returning a semantic `<figure>`
// containing an accessible inline `<svg role="img">` and a screen-reader fallback `<table>`.
// Flow magnitude is dual-encoded via ribbon thickness, stroke dash pattern, and numeric badges.
func RenderSankeySVG(spec SankeySpec) HTML {
	w := spec.Width
	if w <= 0 {
		w = 420
	}
	h := spec.Height
	if h <= 0 {
		h = 210
	}
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-sankey-flow"
	}
	titleID := id + "-title"
	descID := id + "-desc"
	figCapID := id + "-figcaption"
	titleText := strings.TrimSpace(spec.Title)
	if titleText == "" {
		titleText = "Conservation Flow Sankey Diagram"
	}
	descText := strings.TrimSpace(spec.Description)
	if descText == "" {
		descText = "Directed multi-stage conservation ribbons dual-encoded by stroke pattern and numeric flow labels"
	}
	unit := strings.TrimSpace(spec.Unit)

	nodeMap := make(map[string]*sankeyLayoutNode, len(spec.Nodes))
	nodes := make([]*sankeyLayoutNode, 0, len(spec.Nodes))
	allZeroLayer := true
	for _, n := range spec.Nodes {
		nid := strings.TrimSpace(n.ID)
		if nid == "" {
			continue
		}
		if _, dup := nodeMap[nid]; dup {
			continue
		}
		if n.Layer > 0 {
			allZeroLayer = false
		}
		lbl := strings.TrimSpace(n.Label)
		if lbl == "" {
			lbl = nid
		}
		ln := &sankeyLayoutNode{
			SankeyNode: SankeyNode{ID: nid, Label: lbl, Layer: n.Layer, Badge: n.Badge},
			index:      len(nodes),
			layer:      max(0, n.Layer),
		}
		nodeMap[nid] = ln
		nodes = append(nodes, ln)
	}

	validLinks := make([]SankeyLink, 0, len(spec.Links))
	totalFlow := 0.0
	for i, lk := range spec.Links {
		if lk.Value <= 0 || math.IsNaN(lk.Value) || math.IsInf(lk.Value, 0) {
			continue
		}
		src, okS := nodeMap[strings.TrimSpace(lk.Source)]
		dst, okT := nodeMap[strings.TrimSpace(lk.Target)]
		if !okS || !okT || src.ID == dst.ID {
			continue
		}
		src.outFlow += lk.Value
		dst.inFlow += lk.Value
		totalFlow += lk.Value
		key := strings.TrimSpace(lk.Key)
		if key == "" {
			key = fmt.Sprintf("lk-%d-%s-%s", i, sanitizeDOMID(src.ID), sanitizeDOMID(dst.ID))
		}
		validLinks = append(validLinks, SankeyLink{
			Key:    key,
			Source: src.ID,
			Target: dst.ID,
			Value:  lk.Value,
			Label:  strings.TrimSpace(lk.Label),
		})
	}

	// Auto-compute longest-path DAG layers (bounded to len(nodes)-1 for cycle safety)
	if (spec.AutoLayer || allZeroLayer) && len(nodes) > 1 {
		for pass := 0; pass < len(nodes)-1; pass++ {
			changed := false
			for _, lk := range validLinks {
				s := nodeMap[lk.Source]
				t := nodeMap[lk.Target]
				if s.index < t.index || s.inFlow == 0 || pass == 0 {
					if t.layer < s.layer+1 && s.layer+1 < len(nodes) {
						t.layer = s.layer + 1
						changed = true
					}
				}
			}
			if !changed {
				break
			}
		}
	}

	maxLayer := 0
	for _, n := range nodes {
		n.throughput = math.Max(n.inFlow, n.outFlow)
		if n.throughput <= 0 {
			n.throughput = 1.0
		}
		if n.layer > maxLayer {
			maxLayer = n.layer
		}
	}

	layers := make([][]*sankeyLayoutNode, maxLayer+1)
	for _, n := range nodes {
		layers[n.layer] = append(layers[n.layer], n)
	}

	// 2-pass Sugiyama barycenter ordering to reduce ribbon crossings
	nodeRankInLayer := make(map[string]float64, len(nodes))
	updateRanks := func() {
		for _, col := range layers {
			for idx, n := range col {
				nodeRankInLayer[n.ID] = float64(idx)
			}
		}
	}
	updateRanks()
	for sweep := 0; sweep < 2; sweep++ {
		for l := 1; l <= maxLayer; l++ {
			col := layers[l]
			bary := make(map[string]float64, len(col))
			for _, n := range col {
				num, den := 0.0, 0.0
				for _, lk := range validLinks {
					if lk.Target == n.ID {
						num += nodeRankInLayer[lk.Source] * lk.Value
						den += lk.Value
					}
				}
				if den > 0 {
					bary[n.ID] = num / den
				} else {
					bary[n.ID] = nodeRankInLayer[n.ID]
				}
			}
			sort.SliceStable(col, func(i, j int) bool {
				return bary[col[i].ID] < bary[col[j].ID]
			})
			updateRanks()
		}
	}

	padLeft, padRight := 14.0, 14.0
	padTop, padBottom := 16.0, 26.0
	if !spec.ShowLegend {
		padBottom = 14.0
	}
	plotW := math.Max(120.0, float64(w)-padLeft-padRight)
	plotH := math.Max(70.0, float64(h)-padTop-padBottom)
	nodeWidth := 14.0
	nodeGap := 10.0

	// Determine global vertical scale so conservation flows compare truthfully across layers
	globalScale := math.Inf(1)
	for _, col := range layers {
		if len(col) == 0 {
			continue
		}
		sumT := 0.0
		for _, n := range col {
			sumT += n.throughput
		}
		availH := math.Max(24.0, plotH-float64(len(col)-1)*nodeGap)
		if sumT > 0 {
			sc := availH / sumT
			if sc < globalScale {
				globalScale = sc
			}
		}
	}
	if math.IsInf(globalScale, 1) || globalScale <= 0 {
		globalScale = 1.0
	}

	for l, col := range layers {
		if len(col) == 0 {
			continue
		}
		var x0 float64
		if maxLayer == 0 {
			x0 = padLeft + (plotW-nodeWidth)*0.5
		} else {
			x0 = padLeft + (float64(l)/float64(maxLayer))*(plotW-nodeWidth)
		}
		totalColH := float64(len(col)-1) * nodeGap
		heights := make([]float64, len(col))
		for i, n := range col {
			nh := math.Max(12.0, n.throughput*globalScale)
			heights[i] = nh
			totalColH += nh
		}
		// Compress proportionally if min-height clamping exceeded plotH
		if totalColH > plotH && totalColH > 0 {
			compress := plotH / totalColH
			yCur := padTop
			for i, n := range col {
				nh := heights[i] * compress
				n.x0, n.x1 = x0, x0+nodeWidth
				n.y0, n.y1 = yCur, yCur+nh
				n.inCursor, n.outCursor = n.y0, n.y0
				yCur += nh + nodeGap*compress
			}
		} else {
			yCur := padTop + (plotH-totalColH)*0.5
			for i, n := range col {
				nh := heights[i]
				n.x0, n.x1 = x0, x0+nodeWidth
				n.y0, n.y1 = yCur, yCur+nh
				n.inCursor, n.outCursor = n.y0, n.y0
				yCur += nh + nodeGap
			}
		}
	}

	palette := strings.ToLower(strings.TrimSpace(spec.Palette))
	strokePalette := []string{"#0f766e", "#2563eb", "#7c3aed", "#d97706", "#be123c"}
	if palette == "plasma" {
		strokePalette = []string{"#4338ca", "#7e22ce", "#be185d", "#ea580c", "#ca8a04"}
	} else if palette == "ocean" {
		strokePalette = []string{"#0369a1", "#0284c7", "#0d9488", "#059669", "#4f46e5"}
	}
	dashStyles := []string{"", "5,2", "2,2", "8,2,2,2"}

	captionText := strings.TrimSpace(spec.Caption)
	if captionText == "" {
		if unit != "" {
			captionText = fmt.Sprintf("%s — %d nodes, %d conservation links (total %.2f %s)", titleText, len(nodes), len(validLinks), totalFlow, unit)
		} else {
			captionText = fmt.Sprintf("%s — %d nodes, %d conservation links (total %.2f)", titleText, len(nodes), len(validLinks), totalFlow)
		}
	}

	var b strings.Builder
	b.Grow(2048 + len(validLinks)*260 + len(nodes)*180)
	fmt.Fprintf(&b, `<figure id="%s-figure" class="live-sankey-figure" aria-labelledby="%s" style="margin:0;">`, id, figCapID)
	fmt.Fprintf(&b, `<svg id="%s" role="img" aria-labelledby="%s %s" viewBox="0 0 %d %d" width="%d" height="%d" data-live-chart="sankey-flow" data-sankey-nodes="%d" data-sankey-links="%d" style="display:block;inline-size:100%%;max-inline-size:%dpx;block-size:auto;background:light-dark(#f8fafc,#0f172a);border:1px solid light-dark(#cbd5e1,#334155);border-radius:0.5rem;">`,
		id, titleID, descID, w, h, w, h, len(nodes), len(validLinks), w)
	fmt.Fprintf(&b, `<title id="%s">%s</title><desc id="%s">%s</desc>`,
		titleID, html.EscapeString(titleText), descID, html.EscapeString(descText))

	// Render conservation ribbons
	for i, lk := range validLinks {
		src := nodeMap[lk.Source]
		dst := nodeMap[lk.Target]
		srcSpan := math.Max(1.0, src.y1-src.y0)
		dstSpan := math.Max(1.0, dst.y1-dst.y0)
		thS := math.Max(2.0, (lk.Value/src.throughput)*srcSpan)
		thT := math.Max(2.0, (lk.Value/dst.throughput)*dstSpan)
		sy0 := math.Min(src.y1-thS, src.outCursor)
		sy1 := sy0 + thS
		src.outCursor = sy1
		ty0 := math.Min(dst.y1-thT, dst.inCursor)
		ty1 := ty0 + thT
		dst.inCursor = ty1

		x0 := src.x1
		x1 := dst.x0
		if x1 <= x0 {
			x0 = src.x0
			x1 = dst.x1
		}
		cx0 := x0 + (x1-x0)*0.45
		cx1 := x0 + (x1-x0)*0.55
		col := strokePalette[i%len(strokePalette)]
		dash := dashStyles[i%len(dashStyles)]
		dashAttr := ""
		if dash != "" {
			dashAttr = fmt.Sprintf(` stroke-dasharray="%s"`, dash)
		}
		fmt.Fprintf(&b, `<path data-live-key="%s" d="M%.2f,%.2f C%.2f,%.2f %.2f,%.2f %.2f,%.2f L%.2f,%.2f C%.2f,%.2f %.2f,%.2f %.2f,%.2f Z" fill="%s" fill-opacity="0.26" stroke="%s" stroke-width="1.2"%s/>`,
			html.EscapeString(lk.Key),
			x0, sy0, cx0, sy0, cx1, ty0, x1, ty0,
			x1, ty1, cx1, ty1, cx0, sy1, x0, sy1,
			col, col, dashAttr)
	}

	// Render stage nodes & conservation badges
	for i, n := range nodes {
		col := strokePalette[i%len(strokePalette)]
		nh := math.Max(4.0, n.y1-n.y0)
		fmt.Fprintf(&b, `<rect data-live-key="node-%s" x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="2.5" fill="%s" stroke="light-dark(#0f172a,#f8fafc)" stroke-width="1"/>`,
			html.EscapeString(sanitizeDOMID(n.ID)), n.x0, n.y0, n.x1-n.x0, nh, col)
		labelX := n.x1 + 5.0
		anchor := "start"
		if maxLayer > 0 && n.layer == maxLayer {
			labelX = n.x0 - 5.0
			anchor = "end"
		}
		valStr := fmt.Sprintf("%.1f", n.throughput)
		if unit != "" {
			valStr += " " + unit
		}
		fmt.Fprintf(&b, `<text x="%.2f" y="%.2f" text-anchor="%s" dominant-baseline="central" font-size="10" font-family="ui-monospace,monospace" fill="light-dark(#0f172a,#f8fafc)">%s (%s)</text>`,
			labelX, (n.y0+n.y1)*0.5, anchor, html.EscapeString(n.Label), html.EscapeString(valStr))
	}

	if spec.ShowLegend {
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="9.5" font-family="ui-monospace,monospace" fill="light-dark(#334155,#cbd5e1)">%d stages · %d conservation ribbons · total=%.2f%s</text>`,
			padLeft, float64(h)-7.0, maxLayer+1, len(validLinks), totalFlow,
			func() string {
				if unit == "" {
					return ""
				}
				return " " + html.EscapeString(unit)
			}())
	}
	b.WriteString(`</svg>`)
	fmt.Fprintf(&b, `<figcaption id="%s" style="font-size:0.78rem;color:light-dark(#475569,#94a3b8);margin-top:0.3rem;">%s</figcaption>`,
		figCapID, html.EscapeString(captionText))

	// Semantic fallback data table for screen-reader users
	b.WriteString(`<table class="live-sr-only">`)
	fmt.Fprintf(&b, `<caption>%s — Conservation Flow Table</caption>`, html.EscapeString(titleText))
	b.WriteString(`<thead><tr><th scope="col">Source Stage</th><th scope="col">Target Stage</th><th scope="col">Flow Magnitude</th></tr></thead><tbody>`)
	for _, lk := range validLinks {
		srcLbl := nodeMap[lk.Source].Label
		dstLbl := nodeMap[lk.Target].Label
		valCell := fmt.Sprintf("%.4g", lk.Value)
		if unit != "" {
			valCell += " " + unit
		}
		fmt.Fprintf(&b, `<tr><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(srcLbl), html.EscapeString(dstLbl), html.EscapeString(valCell))
	}
	b.WriteString(`</tbody></table></figure>`)
	return HTML(b.String())
}

// ============================================================================
// Heliosphere v1.2 Frontier 2: Declarative Non-Modal Inspector <dialog popover>
// ============================================================================

// InspectorPopoverField represents a structured key-value telemetry row inside a non-modal inspector.
type InspectorPopoverField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// InspectorPopoverAction represents an interactive Live action button inside a non-modal inspector.
type InspectorPopoverAction struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Action string `json:"action"`
}

// InspectorPopoverSpec configures a non-modal top-layer `<dialog popover>` inspector panel
// that lets operators keep interacting with the surrounding page without `inert` blocking.
type InspectorPopoverSpec struct {
	ID           string
	TriggerLabel string
	Title        string
	Subtitle     string
	Mode         string // "auto" (default light-dismiss) or "manual" (persistent side inspector)
	CloseLabel   string
	Fields       []InspectorPopoverField
	Actions      []InspectorPopoverAction
}

// RenderInspectorPopoverHTML renders a declarative `<button type="button" popovertarget="...">`
// trigger paired with a non-modal `<dialog popover="auto|manual" aria-labelledby="...">` panel,
// an explicit visible Close button (`popovertargetaction="hide"`), and CSS Anchor Positioning hooks.
func RenderInspectorPopoverHTML(spec InspectorPopoverSpec) HTML {
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-inspector-popover"
	}
	titleID := id + "-title"
	triggerLabel := strings.TrimSpace(spec.TriggerLabel)
	if triggerLabel == "" {
		triggerLabel = "Inspect Telemetry"
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = "Live Telemetry Inspector"
	}
	mode := strings.ToLower(strings.TrimSpace(spec.Mode))
	if mode != "manual" {
		mode = "auto"
	}
	closeLbl := strings.TrimSpace(spec.CloseLabel)
	if closeLbl == "" {
		closeLbl = "Close"
	}

	var b strings.Builder
	b.Grow(1024 + len(spec.Fields)*140 + len(spec.Actions)*160)
	b.WriteString(`<div class="live-inspector-popover-host" style="display:inline-block;">`)
	// Note: popovertarget alone (never combined with commandfor, and no aria-haspopup)
	fmt.Fprintf(&b, `<button type="button" popovertarget="%s" class="live-popover-trigger" data-live-popover-trigger="%s">%s</button>`,
		id, id, html.EscapeString(triggerLabel))
	// Non-modal <dialog popover>: no role="dialog", no aria-modal, never opened with showModal()
	fmt.Fprintf(&b, `<dialog id="%s" popover="%s" class="live-inspector-popover" data-live-inspector-popover="%s" aria-labelledby="%s">`,
		id, mode, mode, titleID)
	b.WriteString(`<div class="live-inspector-popover-header">`)
	fmt.Fprintf(&b, `<h3 id="%s" style="margin:0;font-size:0.95rem;">%s</h3>`, titleID, html.EscapeString(title))
	fmt.Fprintf(&b, `<button type="button" popovertarget="%s" popovertargetaction="hide" class="live-popover-close" aria-label="%s %s">%s</button>`,
		id, html.EscapeString(closeLbl), html.EscapeString(title), html.EscapeString(closeLbl))
	b.WriteString(`</div>`)
	if sub := strings.TrimSpace(spec.Subtitle); sub != "" {
		fmt.Fprintf(&b, `<p style="margin:0.35rem 0 0.5rem 0;font-size:0.82rem;color:var(--live-muted);">%s</p>`, html.EscapeString(sub))
	}
	if len(spec.Fields) > 0 {
		b.WriteString(`<dl class="live-inspector-dl">`)
		for _, f := range spec.Fields {
			fmt.Fprintf(&b, `<div class="live-inspector-dl-row"><dt>%s</dt><dd>%s</dd></div>`,
				html.EscapeString(f.Label), html.EscapeString(f.Value))
		}
		b.WriteString(`</dl>`)
	}
	if len(spec.Actions) > 0 {
		b.WriteString(`<div class="live-inspector-actions">`)
		for _, act := range spec.Actions {
			aid := sanitizeDOMID(act.ID)
			if aid == "" {
				aid = sanitizeDOMID(act.Label)
			}
			clickAttr := ""
			if strings.TrimSpace(act.Action) != "" {
				clickAttr = fmt.Sprintf(` live:click="%s" live:val-action="%s"`,
					html.EscapeString(strings.TrimSpace(act.Action)),
					html.EscapeString(aid))
			}
			fmt.Fprintf(&b, `<button type="button" class="live-inspector-action-btn"%s>%s</button>`,
				clickAttr, html.EscapeString(act.Label))
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</dialog></div>`)
	return HTML(b.String())
}

// ============================================================================
// Heliosphere v1.2 Frontier 3: WAI-ARIA tablist / tabpanel Workbench + until-found
// ============================================================================

// WorkbenchTabSpec defines a single workbench tab and its panel HTML.
type WorkbenchTabSpec struct {
	ID      string
	Label   string
	Badge   string
	Content HTML
}

// WorkbenchTabsSpec configures an accessible multi-view WAI-ARIA `tablist` / `tabpanel` workbench
// enhanced with `focusgroup="tablist nomemory"`, single-row horizontal scroll fades, and
// `hidden="until-found"` in-page search synchronization.
type WorkbenchTabsSpec struct {
	ID             string
	Label          string
	SelectedID     string
	ActivationMode string // "auto" (default: selection follows focus) or "manual"
	Tabs           []WorkbenchTabSpec
}

// WorkbenchTabs manages thread-safe server-side tab selection state for a Live component.
type WorkbenchTabs struct {
	mu             sync.RWMutex
	ID             string             `json:"id"`
	Label          string             `json:"label"`
	SelectedID     string             `json:"selectedId"`
	ActivationMode string             `json:"activationMode"`
	Tabs           []WorkbenchTabSpec `json:"-"`
}

// NewWorkbenchTabs initializes a thread-safe WAI-ARIA `tablist` / `tabpanel` workbench controller.
func NewWorkbenchTabs(spec WorkbenchTabsSpec) *WorkbenchTabs {
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-workbench-tabs"
	}
	lbl := strings.TrimSpace(spec.Label)
	if lbl == "" {
		lbl = "Workbench Views"
	}
	mode := strings.ToLower(strings.TrimSpace(spec.ActivationMode))
	if mode != "manual" {
		mode = "auto"
	}
	tabs := make([]WorkbenchTabSpec, 0, len(spec.Tabs))
	selected := strings.TrimSpace(spec.SelectedID)
	foundSelected := false
	for i, t := range spec.Tabs {
		tid := strings.TrimSpace(t.ID)
		if tid == "" {
			tid = fmt.Sprintf("tab-%d", i+1)
		}
		tlbl := strings.TrimSpace(t.Label)
		if tlbl == "" {
			tlbl = tid
		}
		if tid == selected {
			foundSelected = true
		}
		tabs = append(tabs, WorkbenchTabSpec{
			ID:      tid,
			Label:   tlbl,
			Badge:   strings.TrimSpace(t.Badge),
			Content: t.Content,
		})
	}
	if !foundSelected && len(tabs) > 0 {
		selected = tabs[0].ID
	}
	return &WorkbenchTabs{
		ID:             id,
		Label:          lbl,
		SelectedID:     selected,
		ActivationMode: mode,
		Tabs:           tabs,
	}
}

// SelectTab activates `tabID` when present and returns true when valid.
func (wt *WorkbenchTabs) SelectTab(tabID string) bool {
	wt.mu.Lock()
	defer wt.mu.Unlock()
	target := strings.TrimSpace(tabID)
	for _, t := range wt.Tabs {
		if t.ID == target {
			wt.SelectedID = target
			return true
		}
	}
	return false
}

// ActiveTabID returns the currently selected tab ID.
func (wt *WorkbenchTabs) ActiveTabID() string {
	wt.mu.RLock()
	defer wt.mu.RUnlock()
	return wt.SelectedID
}

// SetTabs refreshes the tab panel contents while preserving the active tab selection.
func (wt *WorkbenchTabs) SetTabs(tabs []WorkbenchTabSpec) {
	wt.mu.Lock()
	defer wt.mu.Unlock()
	cleaned := make([]WorkbenchTabSpec, 0, len(tabs))
	keep := false
	for i, t := range tabs {
		tid := strings.TrimSpace(t.ID)
		if tid == "" {
			tid = fmt.Sprintf("tab-%d", i+1)
		}
		tlbl := strings.TrimSpace(t.Label)
		if tlbl == "" {
			tlbl = tid
		}
		if tid == wt.SelectedID {
			keep = true
		}
		cleaned = append(cleaned, WorkbenchTabSpec{
			ID:      tid,
			Label:   tlbl,
			Badge:   strings.TrimSpace(t.Badge),
			Content: t.Content,
		})
	}
	wt.Tabs = cleaned
	if !keep && len(cleaned) > 0 {
		wt.SelectedID = cleaned[0].ID
	}
}

// RenderWorkbenchTabsHTML renders an accessible single-row `role="tablist"` (`focusgroup="tablist nomemory"`)
// and `role="tabpanel"` stack where inactive panels carry `hidden="until-found"` and visual styles live on
// `.live-tabpanel-inner` so hidden panels never leave empty layout strips.
func (wt *WorkbenchTabs) RenderWorkbenchTabsHTML(selectAction string) HTML {
	wt.mu.RLock()
	defer wt.mu.RUnlock()

	act := strings.TrimSpace(selectAction)
	var b strings.Builder
	b.Grow(1024 + len(wt.Tabs)*360)

	fmt.Fprintf(&b, `<div id="%s" class="live-workbench-tabs" data-live-tabs="%s" data-live-tab-activation="%s"`,
		wt.ID, wt.ID, wt.ActivationMode)
	if act != "" {
		fmt.Fprintf(&b, ` data-live-tab-action="%s"`, html.EscapeString(act))
	}
	b.WriteString(`>`)

	fmt.Fprintf(&b, `<div role="tablist" focusgroup="tablist nomemory" aria-label="%s" class="live-tablist">`,
		html.EscapeString(wt.Label))
	for _, t := range wt.Tabs {
		safeTID := sanitizeDOMID(t.ID)
		tabDOMID := wt.ID + "-tab-" + safeTID
		panelDOMID := wt.ID + "-panel-" + safeTID
		isSel := t.ID == wt.SelectedID
		selStr := "false"
		tabIdx := "-1"
		fgStart := ""
		if isSel {
			selStr = "true"
			tabIdx = "0"
			fgStart = " focusgroupstart"
		}
		clickAttr := ""
		if act != "" {
			clickAttr = fmt.Sprintf(` live:click="%s" live:val-tab-id="%s"`,
				html.EscapeString(act), html.EscapeString(t.ID))
		}
		// Note: Do NOT add aria-controls on [role="tab"]; aria-labelledby on [role="tabpanel"] names each panel.
		fmt.Fprintf(&b, `<button type="button" role="tab" id="%s" class="live-tab" data-live-tab-id="%s" data-live-panel-id="%s" aria-selected="%s" tabindex="%s"%s%s><span class="live-tab-label">%s</span>`,
			tabDOMID, html.EscapeString(t.ID), panelDOMID, selStr, tabIdx, fgStart, clickAttr, html.EscapeString(t.Label))
		if t.Badge != "" {
			fmt.Fprintf(&b, `<span class="live-tab-badge">%s</span>`, html.EscapeString(t.Badge))
		}
		b.WriteString(`</button>`)
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div class="live-tabpanels">`)
	for _, t := range wt.Tabs {
		safeTID := sanitizeDOMID(t.ID)
		tabDOMID := wt.ID + "-tab-" + safeTID
		panelDOMID := wt.ID + "-panel-" + safeTID
		isSel := t.ID == wt.SelectedID
		if isSel {
			fmt.Fprintf(&b, `<div role="tabpanel" id="%s" class="live-tabpanel" data-live-tabpanel="%s" aria-labelledby="%s" tabindex="0"><div class="live-tabpanel-inner">%s</div></div>`,
				panelDOMID, html.EscapeString(t.ID), tabDOMID, string(t.Content))
		} else {
			fmt.Fprintf(&b, `<div role="tabpanel" id="%s" class="live-tabpanel" data-live-tabpanel="%s" aria-labelledby="%s" hidden="until-found"><div class="live-tabpanel-inner">%s</div></div>`,
				panelDOMID, html.EscapeString(t.ID), tabDOMID, string(t.Content))
		}
	}
	b.WriteString(`</div></div>`)
	return HTML(b.String())
}
