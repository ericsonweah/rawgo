package live

import (
	"fmt"
	"html"
	"math"
	"strings"
	"sync"
)

// ============================================================================
// Magnetosphere v1.1 Frontier 1: Marching-Squares 2D Contour / Isoline SVG Plot
// ============================================================================

// ContourLevel specifies an explicit scalar threshold and optional label for an isoline.
type ContourLevel struct {
	Value float64 `json:"value"`
	Label string  `json:"label,omitempty"`
}

// ContourSpec configures a server-driven, WCAG 2.2 AA accessible (`role="img"`, `<title>`, `<desc>`)
// 2D Marching-Squares contour / isoline SVG plot whose level paths morph smoothly in-place via `data-live-key`.
type ContourSpec struct {
	ID           string
	Title        string
	Description  string
	Width        int
	Height       int
	Palette      string // "viridis" (default), "plasma", or "ocean"
	Grid         [][]float64
	XMin         float64
	XMax         float64
	YMin         float64
	YMax         float64
	Levels       []ContourLevel
	NumLevels    int
	ShowGridFill bool
	ShowLegend   bool
}

type contourSegment struct {
	x1, y1 float64
	x2, y2 float64
}

// RenderContourSVG computes exact bilinear Marching-Squares isolines (with asymptotic-decider
// center disambiguation on saddle cases 5 and 10) over a 2D scalar grid and renders an accessible
// inline SVG (`role="img"`, `<title>`, `<desc>`, `display:block;inline-size:100%;`).
// Scalar elevation is dual-encoded via both palette color and stroke-dasharray / stroke-width / badge labels
// so contour levels are never conveyed by color alone.
func RenderContourSVG(spec ContourSpec) HTML {
	w := spec.Width
	if w <= 0 {
		w = 340
	}
	h := spec.Height
	if h <= 0 {
		h = 180
	}
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-contour-plot"
	}
	titleID := id + "-title"
	descID := id + "-desc"
	titleText := strings.TrimSpace(spec.Title)
	if titleText == "" {
		titleText = "2D Scalar Field Contour Isoline Plot"
	}
	descText := strings.TrimSpace(spec.Description)
	if descText == "" {
		descText = "Marching-squares contour isolines with dual-encoded dash patterns and scalar level badges"
	}

	rows := len(spec.Grid)
	cols := 0
	for _, r := range spec.Grid {
		if len(r) > cols {
			cols = len(r)
		}
	}

	minVal, maxVal := math.Inf(1), math.Inf(-1)
	for r := 0; r < rows; r++ {
		for c := 0; c < len(spec.Grid[r]); c++ {
			v := spec.Grid[r][c]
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
		minVal, maxVal = 0.0, 1.0
	}
	spanVal := maxVal - minVal
	if math.Abs(spanVal) < 1e-12 {
		spanVal = 1.0
	}

	levels := append([]ContourLevel(nil), spec.Levels...)
	if len(levels) == 0 {
		n := spec.NumLevels
		if n <= 0 {
			n = 5
		}
		if n > 16 {
			n = 16
		}
		levels = make([]ContourLevel, n)
		for i := 0; i < n; i++ {
			frac := float64(i+1) / float64(n+1)
			lv := minVal + frac*(maxVal-minVal)
			if math.Abs(maxVal-minVal) < 1e-12 {
				lv = minVal
			}
			levels[i] = ContourLevel{
				Value: lv,
				Label: fmt.Sprintf("%.2f", lv),
			}
		}
	}

	padLeft := 18.0
	padRight := 18.0
	padTop := 14.0
	padBottom := 14.0
	if spec.ShowLegend {
		padBottom = 30.0
	}
	plotW := math.Max(36.0, float64(w)-padLeft-padRight)
	plotH := math.Max(36.0, float64(h)-padTop-padBottom)

	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<svg id=%q role="img" aria-labelledby="%s %s" viewBox="0 0 %d %d" width="100%%" height="%d" data-live-chart="contour-isoline" data-min-val="%.4f" data-max-val="%.4f" data-contour-levels="%d" style="display:block;inline-size:100%%;overflow:visible;">`,
		html.EscapeString(id),
		html.EscapeString(titleID),
		html.EscapeString(descID),
		w, h, h,
		minVal, maxVal, len(levels),
	))
	b.WriteString(fmt.Sprintf(`<title id=%q>%s</title>`, html.EscapeString(titleID), html.EscapeString(titleText)))
	b.WriteString(fmt.Sprintf(
		`<desc id=%q>%s (%dx%d grid, %d contour levels from %.3f to %.3f)</desc>`,
		html.EscapeString(descID),
		html.EscapeString(descText),
		rows, cols, len(levels), minVal, maxVal,
	))

	// Plot backdrop frame
	b.WriteString(fmt.Sprintf(
		`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4" fill="#0f172a" stroke="#334155" stroke-width="0.9" />`,
		padLeft-4.0, padTop-4.0, plotW+8.0, plotH+8.0,
	))

	cellVal := func(r, c int) float64 {
		if r < 0 || r >= rows || c < 0 || c >= len(spec.Grid[r]) {
			return minVal
		}
		v := spec.Grid[r][c]
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return minVal
		}
		return v
	}

	if rows >= 2 && cols >= 2 {
		dx := plotW / float64(cols-1)
		dy := plotH / float64(rows-1)

		if spec.ShowGridFill {
			for r := 0; r < rows-1; r++ {
				for c := 0; c < cols-1; c++ {
					avg := 0.25 * (cellVal(r, c) + cellVal(r, c+1) + cellVal(r+1, c+1) + cellVal(r+1, c))
					norm := clampUnit((avg - minVal) / spanVal)
					fillCol := interpolateHeatmapColor(spec.Palette, norm)
					px := padLeft + float64(c)*dx
					py := padTop + float64(r)*dy
					b.WriteString(fmt.Sprintf(
						`<rect data-live-key="%s-fill-%d-%d" x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill=%q fill-opacity="0.24" />`,
						html.EscapeString(id), r, c, px, py, dx+0.4, dy+0.4, fillCol,
					))
				}
			}
		}

		dashPatterns := []string{
			"",
			"6,2",
			"3,2",
			"8,2,2,2",
			"1.8,2.2",
		}

		for li, lv := range levels {
			segs := marchSquaresGrid(rows, cols, cellVal, lv.Value, padLeft, padTop, dx, dy)
			norm := clampUnit((lv.Value - minVal) / spanVal)
			if len(levels) == 1 {
				norm = 0.72
			}
			strokeCol := interpolateHeatmapColor(spec.Palette, 0.22+0.78*norm)
			strokeW := 1.25 + 1.15*norm
			dash := dashPatterns[li%len(dashPatterns)]
			lbl := strings.TrimSpace(lv.Label)
			if lbl == "" {
				lbl = fmt.Sprintf("%.2f", lv.Value)
			}

			var pathBuf strings.Builder
			for si, seg := range segs {
				if si > 0 {
					pathBuf.WriteByte(' ')
				}
				pathBuf.WriteString(fmt.Sprintf("M%.2f,%.2f L%.2f,%.2f", seg.x1, seg.y1, seg.x2, seg.y2))
			}

			dashAttr := ""
			if dash != "" {
				dashAttr = fmt.Sprintf(` stroke-dasharray=%q`, dash)
			}

			b.WriteString(fmt.Sprintf(
				`<g data-live-key="%s-iso-%d" data-contour-value="%.4f"><title>Isoline %s (level %.4f, %d segments)</title>`,
				html.EscapeString(id), li, lv.Value, html.EscapeString(lbl), lv.Value, len(segs),
			))
			if pathBuf.Len() > 0 {
				b.WriteString(fmt.Sprintf(
					`<path d=%q fill="none" stroke=%q stroke-width="%.2f" stroke-linecap="round"%s />`,
					pathBuf.String(), strokeCol, strokeW, dashAttr,
				))
				mid := segs[len(segs)/2]
				mx := 0.5 * (mid.x1 + mid.x2)
				my := 0.5 * (mid.y1 + mid.y2)
				b.WriteString(fmt.Sprintf(
					`<text x="%.1f" y="%.1f" font-size="8" font-family="monospace" fill="#f8fafc" stroke="#0f172a" stroke-width="2.2" paint-order="stroke" text-anchor="middle">%s</text>`,
					mx, my-2.0, html.EscapeString(lbl),
				))
			}
			b.WriteString(`</g>`)
		}
	}

	if spec.ShowLegend {
		legY := padTop + plotH + 9.0
		steps := 12
		segW := plotW / float64(steps)
		for i := 0; i < steps; i++ {
			t := float64(i) / float64(steps-1)
			col := interpolateHeatmapColor(spec.Palette, t)
			b.WriteString(fmt.Sprintf(
				`<rect data-live-key="%s-cleg-%d" x="%.1f" y="%.1f" width="%.1f" height="5.5" fill=%q />`,
				html.EscapeString(id), i, padLeft+float64(i)*segW, legY, segW+0.5, col,
			))
		}
		b.WriteString(fmt.Sprintf(
			`<text x="%.1f" y="%.1f" font-size="8.5" fill="#475569" text-anchor="start">min %.2f</text>`,
			padLeft, legY+14.5, minVal,
		))
		b.WriteString(fmt.Sprintf(
			`<text x="%.1f" y="%.1f" font-size="8.5" fill="#475569" text-anchor="end">max %.2f (%d isolines)</text>`,
			padLeft+plotW, legY+14.5, maxVal, len(levels),
		))
	}

	b.WriteString(`</svg>`)
	return HTML(b.String())
}

func clampUnit(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func interpIso(a, b, iso float64) float64 {
	denom := b - a
	if math.Abs(denom) < 1e-12 {
		return 0.5
	}
	t := (iso - a) / denom
	if t < 0 {
		return 0
	}
	if t > 1 {
		return 1
	}
	return t
}

func marchSquaresGrid(rows, cols int, valFn func(r, c int) float64, iso, padLeft, padTop, dx, dy float64) []contourSegment {
	var out []contourSegment
	for r := 0; r < rows-1; r++ {
		yTop := padTop + float64(r)*dy
		yBot := padTop + float64(r+1)*dy
		for c := 0; c < cols-1; c++ {
			xLeft := padLeft + float64(c)*dx
			xRight := padLeft + float64(c+1)*dx

			// Corner values: vTL (top-left, bit 3), vTR (top-right, bit 2), vBR (bottom-right, bit 1), vBL (bottom-left, bit 0)
			vTL := valFn(r, c)
			vTR := valFn(r, c+1)
			vBR := valFn(r+1, c+1)
			vBL := valFn(r+1, c)

			mask := 0
			if vBL >= iso {
				mask |= 1
			}
			if vBR >= iso {
				mask |= 2
			}
			if vTR >= iso {
				mask |= 4
			}
			if vTL >= iso {
				mask |= 8
			}
			if mask == 0 || mask == 15 {
				continue
			}

			// Edge crossing coordinates:
			// top: (xLeft..xRight, yTop), right: (xRight, yTop..yBot), bottom: (xLeft..xRight, yBot), left: (xLeft, yTop..yBot)
			topX, topY := xLeft+interpIso(vTL, vTR, iso)*dx, yTop
			rightX, rightY := xRight, yTop+interpIso(vTR, vBR, iso)*dy
			botX, botY := xLeft+interpIso(vBL, vBR, iso)*dx, yBot
			leftX, leftY := xLeft, yTop+interpIso(vTL, vBL, iso)*dy

			center := 0.25 * (vTL + vTR + vBR + vBL)

			switch mask {
			case 1, 14:
				out = append(out, contourSegment{leftX, leftY, botX, botY})
			case 2, 13:
				out = append(out, contourSegment{botX, botY, rightX, rightY})
			case 3, 12:
				out = append(out, contourSegment{leftX, leftY, rightX, rightY})
			case 4, 11:
				out = append(out, contourSegment{topX, topY, rightX, rightY})
			case 5:
				// Saddle: BL & TR inside
				if center >= iso {
					out = append(out,
						contourSegment{leftX, leftY, topX, topY},
						contourSegment{botX, botY, rightX, rightY},
					)
				} else {
					out = append(out,
						contourSegment{leftX, leftY, botX, botY},
						contourSegment{topX, topY, rightX, rightY},
					)
				}
			case 6, 9:
				out = append(out, contourSegment{topX, topY, botX, botY})
			case 7, 8:
				out = append(out, contourSegment{leftX, leftY, topX, topY})
			case 10:
				// Saddle: TL & BR inside
				if center >= iso {
					out = append(out,
						contourSegment{leftX, leftY, botX, botY},
						contourSegment{topX, topY, rightX, rightY},
					)
				} else {
					out = append(out,
						contourSegment{leftX, leftY, topX, topY},
						contourSegment{botX, botY, rightX, rightY},
					)
				}
			}
		}
	}
	return out
}

// ============================================================================
// Magnetosphere v1.1 Frontier 2: Accessible WAI-ARIA `treegrid` Inspector
// ============================================================================

// TreeGridColumn defines a column header in an accessible hierarchical WAI-ARIA treegrid.
type TreeGridColumn struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Align string `json:"align,omitempty"` // "start" (default), "end", or "center"
}

// TreeGridRowSpec defines a hierarchical row in a WAI-ARIA treegrid.
// Cells[0] is rendered as the primary `<th scope="row" role="rowheader">` cell;
// subsequent entries are rendered as `<td role="gridcell" data-label="...">`.
type TreeGridRowSpec struct {
	ID       string            `json:"id"`
	Cells    []string          `json:"cells"`
	Badge    string            `json:"badge,omitempty"`
	Expanded bool              `json:"expanded"`
	Children []TreeGridRowSpec `json:"children,omitempty"`
}

// TreeGridSpec configures a server-authoritative WAI-ARIA `treegrid` multi-column inspector.
type TreeGridSpec struct {
	ID               string
	Caption          string
	Columns          []TreeGridColumn
	Rows             []TreeGridRowSpec
	SelectedRowID    string
	SelectedColIndex int
}

// TreeGridInspector manages 2D roving-tabindex focus `(SelectedRowID, SelectedColIndex)`
// and hierarchical row expansion for a multi-column WAI-ARIA `treegrid`.
type TreeGridInspector struct {
	mu               sync.RWMutex
	ID               string            `json:"id"`
	Caption          string            `json:"caption"`
	Columns          []TreeGridColumn  `json:"columns"`
	Rows             []TreeGridRowSpec `json:"rows"`
	SelectedRowID    string            `json:"selectedRowId"`
	SelectedColIndex int               `json:"selectedColIndex"`
}

// NewTreeGridInspector constructs a TreeGridInspector and initializes its single-tab-stop
// roving coordinate `(SelectedRowID, SelectedColIndex)` to the first visible row/column.
func NewTreeGridInspector(spec TreeGridSpec) *TreeGridInspector {
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-treegrid"
	}
	caption := strings.TrimSpace(spec.Caption)
	if caption == "" {
		caption = "Hierarchical Multi-Column Telemetry TreeGrid"
	}
	cols := append([]TreeGridColumn(nil), spec.Columns...)
	if len(cols) == 0 {
		cols = []TreeGridColumn{
			{Key: "node", Label: "Subsystem"},
			{Key: "metric", Label: "Metric"},
			{Key: "status", Label: "Status"},
		}
	}
	for i := range cols {
		cols[i].Key = sanitizeDOMID(cols[i].Key)
		if cols[i].Key == "" {
			cols[i].Key = fmt.Sprintf("col-%d", i+1)
		}
		if strings.TrimSpace(cols[i].Label) == "" {
			cols[i].Label = fmt.Sprintf("Column %d", i+1)
		}
	}
	rows := cloneTreeGridRows(spec.Rows)
	selRow := sanitizeDOMID(spec.SelectedRowID)
	if !treeGridRowVisible(rows, selRow) && len(rows) > 0 {
		selRow = rows[0].ID
	}
	selCol := spec.SelectedColIndex
	if selCol < 0 || selCol >= len(cols) {
		selCol = 0
	}
	return &TreeGridInspector{
		ID:               id,
		Caption:          caption,
		Columns:          cols,
		Rows:             rows,
		SelectedRowID:    selRow,
		SelectedColIndex: selCol,
	}
}

func cloneTreeGridRows(in []TreeGridRowSpec) []TreeGridRowSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]TreeGridRowSpec, len(in))
	for i, r := range in {
		r.ID = sanitizeDOMID(r.ID)
		if r.ID == "" {
			r.ID = fmt.Sprintf("row-%d", i+1)
		}
		r.Cells = append([]string(nil), r.Cells...)
		r.Children = cloneTreeGridRows(r.Children)
		out[i] = r
	}
	return out
}

func treeGridRowVisible(rows []TreeGridRowSpec, target string) bool {
	if target == "" {
		return false
	}
	for _, r := range rows {
		if r.ID == target {
			return true
		}
		if r.Expanded && treeGridRowVisible(r.Children, target) {
			return true
		}
	}
	return false
}

// SelectCell updates the active 2D roving-tabindex cell `(rowID, colIndex)` if `rowID` is visible.
func (tg *TreeGridInspector) SelectCell(rowID string, colIndex int) bool {
	if tg == nil {
		return false
	}
	cleanRow := sanitizeDOMID(rowID)
	tg.mu.Lock()
	defer tg.mu.Unlock()
	if !treeGridRowVisible(tg.Rows, cleanRow) {
		return false
	}
	if colIndex < 0 {
		colIndex = 0
	}
	if len(tg.Columns) > 0 && colIndex >= len(tg.Columns) {
		colIndex = len(tg.Columns) - 1
	}
	tg.SelectedRowID = cleanRow
	tg.SelectedColIndex = colIndex
	return true
}

// ToggleExpand flips the Expanded state of `rowID` if it owns child rows, focusing its rowheader.
func (tg *TreeGridInspector) ToggleExpand(rowID string) (bool, bool) {
	if tg == nil {
		return false, false
	}
	cleanRow := sanitizeDOMID(rowID)
	tg.mu.Lock()
	defer tg.mu.Unlock()
	exp, ok := toggleTreeGridSlice(tg.Rows, cleanRow)
	if ok {
		tg.SelectedRowID = cleanRow
		if !treeGridRowVisible(tg.Rows, tg.SelectedRowID) && len(tg.Rows) > 0 {
			tg.SelectedRowID = tg.Rows[0].ID
		}
	}
	return exp, ok
}

func toggleTreeGridSlice(rows []TreeGridRowSpec, target string) (bool, bool) {
	for i := range rows {
		if rows[i].ID == target {
			if len(rows[i].Children) == 0 {
				return false, false
			}
			rows[i].Expanded = !rows[i].Expanded
			return rows[i].Expanded, true
		}
		if exp, ok := toggleTreeGridSlice(rows[i].Children, target); ok {
			return exp, true
		}
	}
	return false, false
}

// RenderTreeGridHTML renders a responsive, scrollable `<div tabindex="0" role="region" aria-labelledby="...">`
// wrapping a `<table role="treegrid">` with `<caption>`, sticky `<th scope="col" role="columnheader">` headers,
// hierarchical `<tr role="row" aria-level="..." aria-expanded="...">` rows, `<th scope="row" role="rowheader">`,
// `<td role="gridcell" data-label="...">`, and a single `tabindex="0"` roving focus stop across the 2D grid.
func (tg *TreeGridInspector) RenderTreeGridHTML(selectAction, toggleAction string) HTML {
	if tg == nil {
		tg = NewTreeGridInspector(TreeGridSpec{})
	}
	tg.mu.RLock()
	defer tg.mu.RUnlock()

	selAct := strings.TrimSpace(selectAction)
	if selAct == "" {
		selAct = "SelectTreeGridCell"
	}
	togAct := strings.TrimSpace(toggleAction)
	if togAct == "" {
		togAct = "ToggleTreeGridRow"
	}

	activeRow := tg.SelectedRowID
	if !treeGridRowVisible(tg.Rows, activeRow) && len(tg.Rows) > 0 {
		activeRow = tg.Rows[0].ID
	}
	activeCol := tg.SelectedColIndex
	if activeCol < 0 || activeCol >= len(tg.Columns) {
		activeCol = 0
	}

	captionID := tg.ID + "-caption"
	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<div id=%q class="live-table-wrapper live-treegrid-wrapper" tabindex="0" role="region" aria-labelledby=%q data-live-treegrid-region=%q>`,
		html.EscapeString(tg.ID+"-region"),
		html.EscapeString(captionID),
		html.EscapeString(tg.ID),
	))
	b.WriteString(fmt.Sprintf(
		`<table id=%q role="treegrid" aria-labelledby=%q data-live-treegrid=%q data-live-treegrid-select=%q data-live-treegrid-toggle=%q>`,
		html.EscapeString(tg.ID),
		html.EscapeString(captionID),
		html.EscapeString(tg.ID),
		html.EscapeString(selAct),
		html.EscapeString(togAct),
	))
	b.WriteString(fmt.Sprintf(
		`<caption id=%q style="text-align:start;font-weight:700;padding:0.45rem 0.65rem;color:#0f172a;">%s</caption>`,
		html.EscapeString(captionID),
		html.EscapeString(tg.Caption),
	))
	b.WriteString(`<thead><tr role="row">`)
	for _, col := range tg.Columns {
		align := normalizeCellAlign(col.Align)
		b.WriteString(fmt.Sprintf(
			`<th scope="col" role="columnheader" style="text-align:%s;">%s</th>`,
			align,
			html.EscapeString(col.Label),
		))
	}
	b.WriteString(`</tr></thead><tbody>`)
	renderTreeGridRows(&b, tg.ID, tg.Columns, tg.Rows, 1, activeRow, activeCol, togAct)
	b.WriteString(`</tbody></table></div>`)
	return HTML(b.String())
}

func normalizeCellAlign(align string) string {
	switch strings.ToLower(strings.TrimSpace(align)) {
	case "end", "right":
		return "end"
	case "center":
		return "center"
	default:
		return "start"
	}
}

func renderTreeGridRows(
	b *strings.Builder,
	gridID string,
	cols []TreeGridColumn,
	rows []TreeGridRowSpec,
	level int,
	activeRow string,
	activeCol int,
	toggleAction string,
) {
	setSize := len(rows)
	for idx, row := range rows {
		hasChildren := len(row.Children) > 0
		expAttr := ""
		if hasChildren {
			if row.Expanded {
				expAttr = ` aria-expanded="true"`
			} else {
				expAttr = ` aria-expanded="false"`
			}
		}
		rowSelected := "false"
		if row.ID == activeRow {
			rowSelected = "true"
		}
		b.WriteString(fmt.Sprintf(
			`<tr id="%s-row-%s" data-live-key="%s-row-%s" role="row" aria-level="%d" aria-posinset="%d" aria-setsize="%d" aria-selected=%q%s>`,
			html.EscapeString(gridID),
			html.EscapeString(row.ID),
			html.EscapeString(gridID),
			html.EscapeString(row.ID),
			level,
			idx+1,
			setSize,
			rowSelected,
			expAttr,
		))

		for ci, col := range cols {
			cellText := ""
			if ci < len(row.Cells) {
				cellText = row.Cells[ci]
			}
			isActive := row.ID == activeRow && ci == activeCol
			tabIdx := "-1"
			cellSel := "false"
			if isActive {
				tabIdx = "0"
				cellSel = "true"
			}
			cellID := fmt.Sprintf("%s-cell-%s-%d", gridID, row.ID, ci)
			align := normalizeCellAlign(col.Align)

			if ci == 0 {
				indentRem := float64(level-1) * 1.1
				glyph := "•"
				if hasChildren {
					if row.Expanded {
						glyph = "▾"
					} else {
						glyph = "▸"
					}
				}
				clickAttrs := ""
				if hasChildren {
					clickAttrs = fmt.Sprintf(
						` live:click=%q data-live-param-rowid=%q`,
						html.EscapeString(toggleAction),
						html.EscapeString(row.ID),
					)
				}
				badgeHTML := ""
				if strings.TrimSpace(row.Badge) != "" {
					badgeHTML = fmt.Sprintf(
						` <span style="font-size:0.72rem;padding:0.08rem 0.36rem;border-radius:999px;background:#e0f2fe;color:#075985;font-family:monospace;">%s</span>`,
						html.EscapeString(strings.TrimSpace(row.Badge)),
					)
				}
				b.WriteString(fmt.Sprintf(
					`<th id=%q scope="row" role="rowheader" tabindex=%q aria-selected=%q data-live-treegrid-cell="true" data-live-row-id=%q data-live-col-index="0"%s style="text-align:%s;padding-inline-start:calc(0.75rem + %.2frem);cursor:pointer;"><span aria-hidden="true" style="display:inline-block;inline-size:1rem;color:#0f766e;">%s</span>%s%s</th>`,
					html.EscapeString(cellID),
					tabIdx,
					cellSel,
					html.EscapeString(row.ID),
					clickAttrs,
					align,
					indentRem,
					glyph,
					html.EscapeString(cellText),
					badgeHTML,
				))
			} else {
				b.WriteString(fmt.Sprintf(
					`<td id=%q role="gridcell" tabindex=%q aria-selected=%q data-label=%q data-live-treegrid-cell="true" data-live-row-id=%q data-live-col-index="%d" style="text-align:%s;font-variant-numeric:tabular-nums;">%s</td>`,
					html.EscapeString(cellID),
					tabIdx,
					cellSel,
					html.EscapeString(col.Label),
					html.EscapeString(row.ID),
					ci,
					align,
					html.EscapeString(cellText),
				))
			}
		}
		b.WriteString(`</tr>`)

		if hasChildren && row.Expanded {
			renderTreeGridRows(b, gridID, cols, row.Children, level+1, activeRow, activeCol, toggleAction)
		}
	}
}

// ============================================================================
// Magnetosphere v1.1 Frontier 3: Native Declarative Command-Palette <dialog>
// ============================================================================

// CommandPaletteItem defines an executable command entry inside a native modal `<dialog>`.
type CommandPaletteItem struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Shortcut    string `json:"shortcut,omitempty"`
	Description string `json:"description,omitempty"`
}

// CommandDialogSpec configures a WCAG 2.2 AA accessible native `<dialog closedby="any">`
// command palette invoked declaratively via `command="show-modal"` / `commandfor` (and `Mod+K`).
// Per Modern Web Guidance, native `<dialog>` elements omit redundant `role="dialog"` and `aria-modal`.
type CommandDialogSpec struct {
	ID            string
	TriggerLabel  string
	Title         string
	Description   string
	FilterLabel   string
	FilterQuery   string
	FilterAction  string
	ExecuteAction string
	Items         []CommandPaletteItem
}

// RenderCommandDialogHTML renders a declarative invoker trigger button (`command="show-modal" commandfor="..."`)
// paired with a native `<dialog id="..." class="live-dialog" closedby="any" aria-labelledby="...">` modal
// containing a labeled search input, executable command items, and declarative `<form method="dialog">` / `command="close"` dismissal.
func RenderCommandDialogHTML(spec CommandDialogSpec) HTML {
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-command-dialog"
	}
	triggerLbl := strings.TrimSpace(spec.TriggerLabel)
	if triggerLbl == "" {
		triggerLbl = "Open Command Palette (⌘K)"
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = "Sovereign Command Palette"
	}
	desc := strings.TrimSpace(spec.Description)
	if desc == "" {
		desc = "Execute server-verified actions or press Escape / click outside to dismiss."
	}
	filterLbl := strings.TrimSpace(spec.FilterLabel)
	if filterLbl == "" {
		filterLbl = "Filter available commands"
	}
	execAct := strings.TrimSpace(spec.ExecuteAction)
	if execAct == "" {
		execAct = "ExecutePaletteCommand"
	}
	queryLower := strings.ToLower(strings.TrimSpace(spec.FilterQuery))

	titleID := id + "-title"
	descID := id + "-desc"
	filterID := id + "-filter"

	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<div data-live-key="%s-wrap" style="display:inline-flex;align-items:center;gap:0.5rem;">`,
		html.EscapeString(id),
	))
	b.WriteString(fmt.Sprintf(
		`<button type="button" command="show-modal" commandfor=%q data-testid="%s-trigger" style="padding:0.38rem 0.75rem;border-radius:0.4rem;border:1px solid #0f766e;background:#0f766e;color:#ffffff;font-weight:600;cursor:pointer;">%s</button>`,
		html.EscapeString(id),
		html.EscapeString(id),
		html.EscapeString(triggerLbl),
	))
	// Native <dialog closedby="any" aria-labelledby="..."> — no role="dialog" or aria-modal needed
	b.WriteString(fmt.Sprintf(
		`<dialog id=%q class="live-dialog" closedby="any" aria-labelledby=%q aria-describedby=%q data-live-command-palette=%q>`,
		html.EscapeString(id),
		html.EscapeString(titleID),
		html.EscapeString(descID),
		html.EscapeString(id),
	))
	b.WriteString(`<div style="display:flex;justify-content:space-between;align-items:start;gap:0.75rem;">`)
	b.WriteString(fmt.Sprintf(
		`<div><h3 id=%q style="margin:0;font-size:1.05rem;">%s</h3><p id=%q style="margin:0.25rem 0 0 0;font-size:0.84rem;color:#475569;">%s</p></div>`,
		html.EscapeString(titleID),
		html.EscapeString(title),
		html.EscapeString(descID),
		html.EscapeString(desc),
	))
	b.WriteString(fmt.Sprintf(
		`<button type="button" command="close" commandfor=%q aria-label="Close command palette" style="padding:0.25rem 0.55rem;border-radius:0.375rem;border:1px solid #cbd5e1;background:transparent;cursor:pointer;">✕</button>`,
		html.EscapeString(id),
	))
	b.WriteString(`</div>`)

	filterDir := ""
	if strings.TrimSpace(spec.FilterAction) != "" {
		filterDir = fmt.Sprintf(` live:input.debounce.150ms=%q`, html.EscapeString(strings.TrimSpace(spec.FilterAction)))
	}
	b.WriteString(`<div style="margin-block:0.75rem;">`)
	b.WriteString(fmt.Sprintf(
		`<label for=%q style="display:block;font-size:0.82rem;font-weight:600;margin-block-end:0.25rem;">%s</label>`,
		html.EscapeString(filterID),
		html.EscapeString(filterLbl),
	))
	b.WriteString(fmt.Sprintf(
		`<input id=%q name="paletteFilter" type="search" value=%q placeholder="Type a command keyword..."%s style="inline-size:100%%;padding:0.45rem 0.6rem;border:1px solid #cbd5e1;border-radius:0.375rem;" />`,
		html.EscapeString(filterID),
		html.EscapeString(spec.FilterQuery),
		filterDir,
	))
	b.WriteString(`</div>`)

	b.WriteString(`<ul role="list" aria-label="Executable commands" style="list-style:none;margin:0;padding:0;display:grid;gap:0.4rem;">`)
	matched := 0
	for i, item := range spec.Items {
		cmdID := sanitizeDOMID(item.ID)
		if cmdID == "" {
			cmdID = fmt.Sprintf("cmd-%d", i+1)
		}
		haystack := strings.ToLower(item.Label + " " + item.Description + " " + cmdID)
		if queryLower != "" && !strings.Contains(haystack, queryLower) {
			continue
		}
		matched++
		shortcutBadge := ""
		if strings.TrimSpace(item.Shortcut) != "" {
			shortcutBadge = fmt.Sprintf(
				`<kbd style="font-size:0.75rem;padding:0.1rem 0.38rem;border:1px solid #cbd5e1;border-radius:0.25rem;font-family:monospace;">%s</kbd>`,
				html.EscapeString(strings.TrimSpace(item.Shortcut)),
			)
		}
		descSpan := ""
		if strings.TrimSpace(item.Description) != "" {
			descSpan = fmt.Sprintf(
				`<span style="display:block;font-size:0.78rem;color:#475569;font-weight:400;">%s</span>`,
				html.EscapeString(strings.TrimSpace(item.Description)),
			)
		}
		b.WriteString(fmt.Sprintf(
			`<li data-live-key="%s-cmd-%s"><button type="button" live:click=%q data-live-param-command=%q command="close" commandfor=%q style="inline-size:100%%;display:flex;justify-content:space-between;align-items:center;gap:0.65rem;text-align:start;padding:0.5rem 0.65rem;border:1px solid #cbd5e1;border-radius:0.4rem;background:#f8fafc;color:#0f172a;font-weight:600;cursor:pointer;"><span>%s%s</span>%s</button></li>`,
			html.EscapeString(id),
			html.EscapeString(cmdID),
			html.EscapeString(execAct),
			html.EscapeString(cmdID),
			html.EscapeString(id),
			html.EscapeString(item.Label),
			descSpan,
			shortcutBadge,
		))
	}
	if matched == 0 {
		b.WriteString(`<li style="padding:0.5rem;font-size:0.85rem;color:#64748b;">No matching commands found.</li>`)
	}
	b.WriteString(`</ul>`)

	b.WriteString(`<form method="dialog" style="margin-block-start:0.85rem;display:flex;justify-content:flex-end;">`)
	b.WriteString(`<button type="submit" value="cancel" style="padding:0.35rem 0.75rem;border-radius:0.375rem;border:1px solid #cbd5e1;background:transparent;cursor:pointer;">Done</button>`)
	b.WriteString(`</form></dialog></div>`)
	return HTML(b.String())
}
