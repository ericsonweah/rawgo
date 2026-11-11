package live

import (
	"fmt"
	"html"
	"math"
	"strings"
	"sync"
)

// ============================================================================
// Exobase v1.0 Frontier 1: Accessible 2D Vector-Field / Quiver SVG Plot
// ============================================================================

// VectorSample represents a single 2D vector (U, V) anchored at normalized or physical coordinates (X, Y).
type VectorSample struct {
	Key   string  `json:"key"`
	Label string  `json:"label,omitempty"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	U     float64 `json:"u"`
	V     float64 `json:"v"`
}

// VectorFieldSpec configures a server-driven, WCAG 2.2 AA accessible (`role="img"`, `<title>`, `<desc>`)
// 2D vector-field / quiver SVG plot whose directional glyphs morph smoothly in-place via `data-live-key`.
type VectorFieldSpec struct {
	ID          string
	Title       string
	Description string
	Width       int
	Height      int
	Palette     string // "viridis" (default), "plasma", or "ocean"
	Vectors     []VectorSample
	ShowLegend  bool
}

// RenderVectorFieldSVG renders a 2D vector field as an accessible inline SVG (`role="img"`, `<title>`, `<desc>`,
// `display:block;inline-size:100%;`) where magnitude is dual-encoded via both shaft length/stroke-width and
// palette color (so information is never conveyed by color alone) and each glyph carries a stable `data-live-key`.
func RenderVectorFieldSVG(spec VectorFieldSpec) HTML {
	w := spec.Width
	if w <= 0 {
		w = 340
	}
	h := spec.Height
	if h <= 0 {
		h = 170
	}
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-vector-field"
	}
	titleID := id + "-title"
	descID := id + "-desc"
	titleText := strings.TrimSpace(spec.Title)
	if titleText == "" {
		titleText = "2D Vector Field Quiver Plot"
	}
	descText := strings.TrimSpace(spec.Description)
	if descText == "" {
		descText = "Directional vector field with dual-encoded shaft length and magnitude color"
	}

	minX, maxX := math.Inf(1), math.Inf(-1)
	minY, maxY := math.Inf(1), math.Inf(-1)
	minMag, maxMag := math.Inf(1), math.Inf(-1)
	for _, vec := range spec.Vectors {
		if math.IsNaN(vec.X) || math.IsNaN(vec.Y) || math.IsNaN(vec.U) || math.IsNaN(vec.V) {
			continue
		}
		if vec.X < minX {
			minX = vec.X
		}
		if vec.X > maxX {
			maxX = vec.X
		}
		if vec.Y < minY {
			minY = vec.Y
		}
		if vec.Y > maxY {
			maxY = vec.Y
		}
		mag := math.Hypot(vec.U, vec.V)
		if mag < minMag {
			minMag = mag
		}
		if mag > maxMag {
			maxMag = mag
		}
	}
	if math.IsInf(minX, 1) {
		minX, maxX = 0, 1
		minY, maxY = 0, 1
		minMag, maxMag = 0, 1
	}
	spanX := maxX - minX
	if math.Abs(spanX) < 1e-12 {
		spanX = 1.0
	}
	spanY := maxY - minY
	if math.Abs(spanY) < 1e-12 {
		spanY = 1.0
	}
	spanMag := maxMag - minMag
	if math.Abs(spanMag) < 1e-12 {
		spanMag = 1.0
	}

	padLeft := 18.0
	padRight := 18.0
	padTop := 14.0
	padBottom := 14.0
	if spec.ShowLegend {
		padBottom = 28.0
	}
	plotW := math.Max(32.0, float64(w)-padLeft-padRight)
	plotH := math.Max(32.0, float64(h)-padTop-padBottom)

	// Scale maximum arrow length cleanly relative to sample density
	density := math.Sqrt(float64(maxIntExobase(1, len(spec.Vectors))))
	maxArrowPx := math.Min(plotW, plotH) / math.Max(2.5, density*1.15)
	if maxArrowPx < 10.0 {
		maxArrowPx = 10.0
	}
	if maxArrowPx > 34.0 {
		maxArrowPx = 34.0
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<svg id=%q role="img" aria-labelledby="%s %s" viewBox="0 0 %d %d" width="100%%" height="%d" data-live-chart="vector-field" data-min-mag="%.4f" data-max-mag="%.4f" style="display:block;inline-size:100%%;overflow:visible;">`,
		html.EscapeString(id),
		html.EscapeString(titleID),
		html.EscapeString(descID),
		w, h, h,
		minMag, maxMag,
	))
	b.WriteString(fmt.Sprintf(`<title id=%q>%s</title>`, html.EscapeString(titleID), html.EscapeString(titleText)))
	b.WriteString(fmt.Sprintf(`<desc id=%q>%s (vectors: %d, magnitude %.3f to %.3f)</desc>`, html.EscapeString(descID), html.EscapeString(descText), len(spec.Vectors), minMag, maxMag))

	// Subtle plot frame (decorative)
	b.WriteString(fmt.Sprintf(
		`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4" fill="#0f172a" stroke="#334155" stroke-width="0.8" />`,
		padLeft-8.0, padTop-6.0, plotW+16.0, plotH+12.0,
	))

	for idx, vec := range spec.Vectors {
		if math.IsNaN(vec.X) || math.IsNaN(vec.Y) || math.IsNaN(vec.U) || math.IsNaN(vec.V) {
			continue
		}
		key := strings.TrimSpace(vec.Key)
		if key == "" {
			key = fmt.Sprintf("v-%d", idx)
		}
		label := strings.TrimSpace(vec.Label)
		if label == "" {
			label = fmt.Sprintf("(%.2f, %.2f)", vec.X, vec.Y)
		}
		px := padLeft + ((vec.X-minX)/spanX)*plotW
		// Invert Y so mathematical +Y points upward in SVG screen space
		py := padTop + plotH - ((vec.Y-minY)/spanY)*plotH

		mag := math.Hypot(vec.U, vec.V)
		norm := 0.5
		if maxMag > 1e-12 {
			if math.Abs(maxMag-minMag) < 1e-12 {
				norm = 0.85
			} else {
				norm = (mag - minMag) / spanMag
			}
		}
		color := interpolateHeatmapColor(spec.Palette, norm)
		lengthPx := 4.5 + norm*(maxArrowPx-4.5)
		strokeW := 1.2 + norm*1.2

		ux, uy := 1.0, 0.0
		if mag > 1e-12 {
			ux = vec.U / mag
			uy = -vec.V / mag // SVG Y-down
		}
		x1 := px - 0.35*lengthPx*ux
		y1 := py - 0.35*lengthPx*uy
		x2 := px + 0.65*lengthPx*ux
		y2 := py + 0.65*lengthPx*uy

		// Arrowhead wings
		headLen := math.Max(3.5, 0.30*lengthPx)
		headWing := 0.52 * headLen
		nx, ny := -uy, ux
		hx1 := x2 - headLen*ux + headWing*nx
		hy1 := y2 - headLen*uy + headWing*ny
		hx2 := x2 - headLen*ux - headWing*nx
		hy2 := y2 - headLen*uy - headWing*ny

		b.WriteString(fmt.Sprintf(
			`<g data-live-key="%s-%s"><title>%s: u=%.3f, v=%.3f, |F|=%.4f</title><circle cx="%.1f" cy="%.1f" r="1.5" fill=%q /><line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke=%q stroke-width="%.2f" stroke-linecap="round" /><polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f" fill=%q /></g>`,
			html.EscapeString(id),
			html.EscapeString(sanitizeDOMID(key)),
			html.EscapeString(label),
			vec.U, vec.V, mag,
			x1, y1, color,
			x1, y1, x2, y2, color, strokeW,
			x2, y2, hx1, hy1, hx2, hy2, color,
		))
	}

	if spec.ShowLegend {
		legY := padTop + plotH + 9.0
		steps := 10
		segW := plotW / float64(steps)
		for i := 0; i < steps; i++ {
			t := float64(i) / float64(steps-1)
			col := interpolateHeatmapColor(spec.Palette, t)
			b.WriteString(fmt.Sprintf(
				`<rect data-live-key="%s-vleg-%d" x="%.1f" y="%.1f" width="%.1f" height="5.5" fill=%q />`,
				html.EscapeString(id), i, padLeft+float64(i)*segW, legY, segW+0.5, col,
			))
		}
		b.WriteString(fmt.Sprintf(
			`<text x="%.1f" y="%.1f" font-size="8.5" fill="#475569" text-anchor="start">|F| min %.2f</text>`,
			padLeft, legY+14.0, minMag,
		))
		b.WriteString(fmt.Sprintf(
			`<text x="%.1f" y="%.1f" font-size="8.5" fill="#475569" text-anchor="end">|F| max %.2f</text>`,
			padLeft+plotW, legY+14.0, maxMag,
		))
	}

	b.WriteString(`</svg>`)
	return HTML(b.String())
}

func maxIntExobase(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// ============================================================================
// Exobase v1.0 Frontier 2: Accessible WAI-ARIA Tree & DAG Topology Inspector
// ============================================================================

// TreeNodeSpec describes a node inside a hierarchical WAI-ARIA Tree / DAG Inspector.
type TreeNodeSpec struct {
	ID       string         `json:"id"`
	Label    string         `json:"label"`
	Badge    string         `json:"badge,omitempty"`
	Expanded bool           `json:"expanded"`
	Children []TreeNodeSpec `json:"children,omitempty"`
}

// DAGEdgeSpec describes a non-tree cross/back/join edge in a DAG or state-graph overlay.
type DAGEdgeSpec struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
}

// TreeInspectorSpec configures a server-authoritative WAI-ARIA Tree & DAG Topology Inspector.
type TreeInspectorSpec struct {
	ID         string
	Label      string
	Roots      []TreeNodeSpec
	CrossEdges []DAGEdgeSpec
	SelectedID string
}

// TreeInspector manages roving-tabindex selection and expand/collapse state for a tree/DAG view.
type TreeInspector struct {
	mu         sync.RWMutex
	ID         string         `json:"id"`
	Label      string         `json:"label"`
	Roots      []TreeNodeSpec `json:"roots"`
	CrossEdges []DAGEdgeSpec  `json:"crossEdges,omitempty"`
	SelectedID string         `json:"selectedId"`
}

// NewTreeInspector creates a TreeInspector and defaults SelectedID to the first root so
// the Roving Tabindex pattern always exposes exactly one `tabindex="0"` stop in sequential Tab flow.
func NewTreeInspector(spec TreeInspectorSpec) *TreeInspector {
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-tree-inspector"
	}
	lbl := strings.TrimSpace(spec.Label)
	if lbl == "" {
		lbl = "Topology Inspector"
	}
	roots := cloneTreeNodes(spec.Roots)
	sel := strings.TrimSpace(spec.SelectedID)
	if sel == "" && len(roots) > 0 {
		sel = roots[0].ID
	}
	edges := append([]DAGEdgeSpec(nil), spec.CrossEdges...)
	return &TreeInspector{
		ID:         id,
		Label:      lbl,
		Roots:      roots,
		CrossEdges: edges,
		SelectedID: sel,
	}
}

func cloneTreeNodes(in []TreeNodeSpec) []TreeNodeSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]TreeNodeSpec, len(in))
	for i, n := range in {
		n.ID = sanitizeDOMID(n.ID)
		if n.ID == "" {
			n.ID = fmt.Sprintf("node-%d", i+1)
		}
		n.Children = cloneTreeNodes(n.Children)
		out[i] = n
	}
	return out
}

// Select sets the active roving-tabindex node ID if it exists in the tree.
func (ti *TreeInspector) Select(nodeID string) bool {
	if ti == nil {
		return false
	}
	clean := sanitizeDOMID(nodeID)
	ti.mu.Lock()
	defer ti.mu.Unlock()
	if treeContainsNode(ti.Roots, clean) {
		ti.SelectedID = clean
		return true
	}
	return false
}

// ToggleExpand flips the Expanded state of nodeID if it has children.
func (ti *TreeInspector) ToggleExpand(nodeID string) (bool, bool) {
	if ti == nil {
		return false, false
	}
	clean := sanitizeDOMID(nodeID)
	ti.mu.Lock()
	defer ti.mu.Unlock()
	expanded, ok := toggleTreeNodeSlice(ti.Roots, clean)
	if ok {
		ti.SelectedID = clean
	}
	return expanded, ok
}

func treeContainsNode(nodes []TreeNodeSpec, target string) bool {
	for _, n := range nodes {
		if n.ID == target {
			return true
		}
		if treeContainsNode(n.Children, target) {
			return true
		}
	}
	return false
}

func toggleTreeNodeSlice(nodes []TreeNodeSpec, target string) (bool, bool) {
	for i := range nodes {
		if nodes[i].ID == target {
			if len(nodes[i].Children) == 0 {
				return false, false
			}
			nodes[i].Expanded = !nodes[i].Expanded
			return nodes[i].Expanded, true
		}
		if exp, ok := toggleTreeNodeSlice(nodes[i].Children, target); ok {
			return exp, true
		}
	}
	return false, false
}

// RenderTreeInspectorHTML renders a WAI-ARIA `<ul role="tree">` hierarchy with Roving Tabindex
// (`tabindex="0"` on the active item, `tabindex="-1"` on all inactive items), `aria-expanded`,
// `aria-selected`, `aria-level`, `aria-setsize`, `aria-posinset`, >=24x24 CSS px target sizing,
// and an accessible `<ul role="list">` DAG cross-edge ledger when non-tree edges are present.
func (ti *TreeInspector) RenderTreeInspectorHTML(selectAction, toggleAction string) HTML {
	if ti == nil {
		ti = NewTreeInspector(TreeInspectorSpec{})
	}
	ti.mu.RLock()
	defer ti.mu.RUnlock()

	selAct := strings.TrimSpace(selectAction)
	if selAct == "" {
		selAct = "SelectTreeNode"
	}
	togAct := strings.TrimSpace(toggleAction)
	if togAct == "" {
		togAct = "ToggleTreeNode"
	}

	activeID := ti.SelectedID
	if !treeContainsNode(ti.Roots, activeID) && len(ti.Roots) > 0 {
		activeID = ti.Roots[0].ID
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<div id=%q data-live-tree-container=%q style="border:1px solid #cbd5e1;border-radius:0.5rem;padding:0.65rem;background:#ffffff;">`,
		html.EscapeString(ti.ID),
		html.EscapeString(ti.ID),
	))
	b.WriteString(fmt.Sprintf(
		`<ul role="tree" aria-label=%q data-live-tree=%q data-live-tree-select=%q data-live-tree-toggle=%q style="list-style:none;margin:0;padding:0;">`,
		html.EscapeString(ti.Label),
		html.EscapeString(ti.ID),
		html.EscapeString(selAct),
		html.EscapeString(togAct),
	))
	renderTreeLevel(&b, ti.ID, ti.Roots, 1, activeID)
	b.WriteString(`</ul>`)

	if len(ti.CrossEdges) > 0 {
		b.WriteString(fmt.Sprintf(
			`<div data-live-key="%s-dag-edges" style="margin-top:0.55rem;padding-top:0.45rem;border-top:1px dashed #cbd5e1;">`,
			html.EscapeString(ti.ID),
		))
		// Explicit role="list" restores list semantics in Safari when list-style:none + display:flex are applied.
		b.WriteString(`<ul role="list" aria-label="DAG cross and back edges" style="list-style:none;margin:0;padding:0;display:flex;flex-wrap:wrap;gap:0.4rem;">`)
		for i, e := range ti.CrossEdges {
			edgeLbl := strings.TrimSpace(e.Label)
			caption := fmt.Sprintf("%s → %s", e.From, e.To)
			if edgeLbl != "" {
				caption = fmt.Sprintf("%s → %s (%s)", e.From, e.To, edgeLbl)
			}
			b.WriteString(fmt.Sprintf(
				`<li data-live-key="%s-edge-%d" style="font-size:0.76rem;background:#f1f5f9;color:#1e293b;border:1px solid #cbd5e1;border-radius:0.25rem;padding:0.12rem 0.42rem;font-family:monospace;">%s</li>`,
				html.EscapeString(ti.ID),
				i,
				html.EscapeString(caption),
			))
		}
		b.WriteString(`</ul></div>`)
	}

	b.WriteString(`</div>`)
	return HTML(b.String())
}

func renderTreeLevel(b *strings.Builder, treeID string, nodes []TreeNodeSpec, level int, activeID string) {
	setSize := len(nodes)
	for i, n := range nodes {
		isSelected := n.ID == activeID
		tabIdx := -1
		if isSelected {
			tabIdx = 0
		}
		hasChildren := len(n.Children) > 0
		expandedAttr := ""
		glyph := "•"
		if hasChildren {
			if n.Expanded {
				expandedAttr = ` aria-expanded="true"`
				glyph = "▾"
			} else {
				expandedAttr = ` aria-expanded="false"`
				glyph = "▸"
			}
		}
		selectedStr := "false"
		bgStyle := "transparent"
		borderStyle := "1px solid transparent"
		if isSelected {
			selectedStr = "true"
			bgStyle = "#eff6ff"
			borderStyle = "1px solid #2563eb"
		}
		indentRem := float64(level-1) * 1.05
		b.WriteString(fmt.Sprintf(
			`<li id="%s-item-%s" role="treeitem" tabindex="%d" aria-level="%d" aria-setsize="%d" aria-posinset="%d" aria-selected="%s"%s data-live-key="%s-node-%s" data-live-tree-node=%q style="list-style:none;margin:0.12rem 0;padding:0.2rem 0.45rem 0.2rem %.2frem;min-block-size:24px;min-inline-size:24px;border-radius:0.35rem;background:%s;border:%s;cursor:pointer;">`,
			html.EscapeString(treeID),
			html.EscapeString(n.ID),
			tabIdx,
			level,
			setSize,
			i+1,
			selectedStr,
			expandedAttr,
			html.EscapeString(treeID),
			html.EscapeString(n.ID),
			html.EscapeString(n.ID),
			0.45+indentRem,
			bgStyle,
			borderStyle,
		))
		b.WriteString(`<div style="display:flex;align-items:center;gap:0.45rem;min-block-size:24px;">`)
		b.WriteString(fmt.Sprintf(`<span aria-hidden="true" style="font-family:monospace;font-size:0.8rem;color:#475569;min-inline-size:0.9rem;">%s</span>`, glyph))
		b.WriteString(fmt.Sprintf(`<span style="font-size:0.86rem;font-weight:500;color:#0f172a;">%s</span>`, html.EscapeString(n.Label)))
		if strings.TrimSpace(n.Badge) != "" {
			b.WriteString(fmt.Sprintf(
				`<code style="font-size:0.74rem;background:#e2e8f0;color:#0f172a;border-radius:0.25rem;padding:0.06rem 0.35rem;">%s</code>`,
				html.EscapeString(n.Badge),
			))
		}
		b.WriteString(`</div>`)
		if hasChildren {
			if n.Expanded {
				b.WriteString(`<ul role="group" style="list-style:none;margin:0;padding:0;">`)
				renderTreeLevel(b, treeID, n.Children, level+1, activeID)
				b.WriteString(`</ul>`)
			} else {
				b.WriteString(`<ul role="group" hidden style="list-style:none;margin:0;padding:0;">`)
				renderTreeLevel(b, treeID, n.Children, level+1, activeID)
				b.WriteString(`</ul>`)
			}
		}
		b.WriteString(`</li>`)
	}
}

// ============================================================================
// Exobase v1.0 Frontier 3: Accessible Multi-Session Presence & Selection Bar
// ============================================================================

// PresenceBarSpec configures a server-rendered collaborator presence and selection indicator bar.
type PresenceBarSpec struct {
	ID      string
	Room    string
	Label   string
	Cursors []CollaboratorCursor
}

// RenderPresenceBarHTML renders active room collaborators (`CollaboratorCursor`) as a WCAG 2.2 AA
// accessible `<ul role="list">` avatar + field/selection strip paired with a single centralized
// polite status summary (`role="status" aria-live="polite" aria-atomic="true"`), never relying on color alone.
func RenderPresenceBarHTML(spec PresenceBarSpec) HTML {
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-presence-bar"
	}
	room := strings.TrimSpace(spec.Room)
	if room == "" {
		room = "default"
	}
	lbl := strings.TrimSpace(spec.Label)
	if lbl == "" {
		lbl = "Active collaborators"
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<div id=%q data-live-presence-bar=%q style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:0.5rem;padding:0.4rem 0.65rem;background:#f8fafc;border:1px solid #cbd5e1;border-radius:0.5rem;">`,
		html.EscapeString(id),
		html.EscapeString(room),
	))
	b.WriteString(fmt.Sprintf(
		`<output id="%s-status" aria-live="polite" aria-atomic="true" style="font-size:0.8rem;font-weight:600;color:#334155;">%s: %d online</output>`,
		html.EscapeString(id),
		html.EscapeString(lbl),
		len(spec.Cursors),
	))

	// role="list" preserves list semantics in Safari alongside list-style:none; display:flex
	b.WriteString(fmt.Sprintf(
		`<ul role="list" aria-label=%q style="list-style:none;margin:0;padding:0;display:flex;flex-wrap:wrap;gap:0.4rem;">`,
		html.EscapeString(lbl),
	))
	for i, c := range spec.Cursors {
		name := strings.TrimSpace(c.DisplayName)
		if name == "" {
			name = strings.TrimSpace(c.UserID)
		}
		if name == "" {
			name = fmt.Sprintf("Peer-%d", i+1)
		}
		color := strings.TrimSpace(c.Color)
		if color == "" {
			color = assignCollaboratorColor(name)
		}
		initials := collaboratorInitials(name)
		var stateParts []string
		if strings.TrimSpace(c.Field) != "" {
			if c.SelectionEnd > c.SelectionStart {
				stateParts = append(stateParts, fmt.Sprintf("%s[%d:%d]", c.Field, c.SelectionStart, c.SelectionEnd))
			} else {
				stateParts = append(stateParts, c.Field)
			}
		}
		if c.Typing {
			stateParts = append(stateParts, "typing")
		} else {
			stateParts = append(stateParts, "viewing")
		}
		detail := strings.Join(stateParts, " · ")
		key := sanitizeDOMID(c.ConnectionID)
		if key == "" {
			key = fmt.Sprintf("peer-%d", i)
		}
		b.WriteString(fmt.Sprintf(
			`<li data-live-key="%s-peer-%s" style="display:inline-flex;align-items:center;gap:0.35rem;min-block-size:24px;padding:0.15rem 0.5rem;border-radius:9999px;background:#ffffff;border:1.5px solid %s;font-size:0.78rem;color:#0f172a;"><span aria-hidden="true" style="display:inline-flex;align-items:center;justify-content:center;min-inline-size:1.25rem;min-block-size:1.25rem;border-radius:9999px;background:%s;color:#ffffff;font-weight:700;font-size:0.68rem;">%s</span><strong>%s</strong><span style="color:#475569;">(%s)</span></li>`,
			html.EscapeString(id),
			html.EscapeString(key),
			html.EscapeString(color),
			html.EscapeString(color),
			html.EscapeString(initials),
			html.EscapeString(name),
			html.EscapeString(detail),
		))
	}
	b.WriteString(`</ul></div>`)
	return HTML(b.String())
}

// RenderRoomPresenceHTML snapshots active CollaboratorCursors in `room` from the Engine's
// thread-safe CursorTracker and renders an accessible Exobase v1.0 PresenceBar.
func (e *Engine) RenderRoomPresenceHTML(id, room, label string) HTML {
	var cursors []CollaboratorCursor
	if e != nil && e.cursors != nil {
		cursors = e.cursors.List(room)
	}
	return RenderPresenceBarHTML(PresenceBarSpec{
		ID:      id,
		Room:    room,
		Label:   label,
		Cursors: cursors,
	})
}

func collaboratorInitials(name string) string {
	fields := strings.FieldsFunc(name, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == '.'
	})
	if len(fields) >= 2 {
		r1 := []rune(fields[0])
		r2 := []rune(fields[1])
		if len(r1) > 0 && len(r2) > 0 {
			return strings.ToUpper(string(r1[0]) + string(r2[0]))
		}
	}
	runes := []rune(strings.TrimSpace(name))
	if len(runes) >= 2 {
		return strings.ToUpper(string(runes[:2]))
	}
	if len(runes) == 1 {
		return strings.ToUpper(string(runes[0]))
	}
	return "P"
}
