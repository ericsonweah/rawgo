package live

import (
	"fmt"
	"html"
	"math"
	"sort"
	"strings"
)

// ============================================================================
// Stratosphere v0.7 Frontier 1: Zero-JS SVG Reactive Charting & Sparkline Engine
// ============================================================================

// ChartPoint represents a single labeled numeric data point in a reactive SVG chart.
type ChartPoint struct {
	Key   string  `json:"key"`
	Label string  `json:"label"`
	Value float64 `json:"value"`
	Color string  `json:"color,omitempty"`
}

// SparklineSpec configures an accessible, server-rendered SVG line + area sparkline
// whose `<polyline>`, `<polygon>`, and `<circle>` nodes morph smoothly in-place.
type SparklineSpec struct {
	ID          string
	Title       string
	Description string
	Width       int
	Height      int
	StrokeColor string
	FillColor   string
	Points      []ChartPoint
}

// RenderSparklineSVG renders a WCAG 2.2 AA accessible (`role="img"`, `<title>`, `<desc>`)
// SVG sparkline with keyed data points (`data-live-key`) for 60fps DOM morphing.
func RenderSparklineSVG(spec SparklineSpec) HTML {
	w := spec.Width
	if w <= 0 {
		w = 280
	}
	h := spec.Height
	if h <= 0 {
		h = 72
	}
	stroke := strings.TrimSpace(spec.StrokeColor)
	if stroke == "" {
		stroke = "#0f766e"
	}
	fill := strings.TrimSpace(spec.FillColor)
	if fill == "" {
		fill = "rgba(15, 118, 110, 0.14)"
	}
	id := sanitizeDOMID(spec.ID)
	if id == "" {
		id = "live-sparkline"
	}
	titleID := id + "-title"
	descID := id + "-desc"

	minVal, maxVal := 0.0, 1.0
	if len(spec.Points) > 0 {
		minVal = spec.Points[0].Value
		maxVal = spec.Points[0].Value
		for _, pt := range spec.Points[1:] {
			if pt.Value < minVal {
				minVal = pt.Value
			}
			if pt.Value > maxVal {
				maxVal = pt.Value
			}
		}
	}
	span := maxVal - minVal
	if math.Abs(span) < 1e-9 {
		span = 1.0
	}

	padX := 8.0
	padY := 8.0
	usableW := float64(w) - 2*padX
	usableH := float64(h) - 2*padY

	var polyCoords []string
	type renderedDot struct {
		key   string
		label string
		val   float64
		cx    float64
		cy    float64
	}
	dots := make([]renderedDot, 0, len(spec.Points))

	for i, pt := range spec.Points {
		var x float64
		if len(spec.Points) == 1 {
			x = float64(w) / 2.0
		} else {
			x = padX + (float64(i)/float64(len(spec.Points)-1))*usableW
		}
		norm := (pt.Value - minVal) / span
		y := padY + (1.0-norm)*usableH
		polyCoords = append(polyCoords, fmt.Sprintf("%.1f,%.1f", x, y))
		k := pt.Key
		if k == "" {
			k = fmt.Sprintf("pt-%d", i)
		}
		dots = append(dots, renderedDot{
			key:   k,
			label: pt.Label,
			val:   pt.Value,
			cx:    x,
			cy:    y,
		})
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<svg id=%q role="img" aria-labelledby="%s %s" viewBox="0 0 %d %d" width="100%%" height="%d" data-live-chart="sparkline" style="display:block;overflow:visible;">`,
		html.EscapeString(id),
		html.EscapeString(titleID),
		html.EscapeString(descID),
		w, h, h,
	))
	b.WriteString(fmt.Sprintf(`<title id=%q>%s</title>`, html.EscapeString(titleID), html.EscapeString(spec.Title)))
	b.WriteString(fmt.Sprintf(`<desc id=%q>%s</desc>`, html.EscapeString(descID), html.EscapeString(spec.Description)))

	if len(polyCoords) > 0 {
		firstX := dots[0].cx
		lastX := dots[len(dots)-1].cx
		baseY := float64(h) - padY
		areaPoints := fmt.Sprintf("%.1f,%.1f %s %.1f,%.1f", firstX, baseY, strings.Join(polyCoords, " "), lastX, baseY)
		b.WriteString(fmt.Sprintf(
			`<polygon data-live-key="%s-area" points=%q fill=%q />`,
			html.EscapeString(id), areaPoints, html.EscapeString(fill),
		))
		b.WriteString(fmt.Sprintf(
			`<polyline data-live-key="%s-line" fill="none" stroke=%q stroke-width="2.25" stroke-linecap="round" stroke-linejoin="round" points=%q />`,
			html.EscapeString(id), html.EscapeString(stroke), strings.Join(polyCoords, " "),
		))
		for _, d := range dots {
			b.WriteString(fmt.Sprintf(
				`<circle data-live-key="%s-dot-%s" cx="%.1f" cy="%.1f" r="3" fill=%q><title>%s: %.2f</title></circle>`,
				html.EscapeString(id),
				html.EscapeString(d.key),
				d.cx, d.cy,
				html.EscapeString(stroke),
				html.EscapeString(d.label),
				d.val,
			))
		}
	}
	b.WriteString(`</svg>`)
	return HTML(b.String())
}

// ============================================================================
// Stratosphere v0.7 Frontier 2: Declarative Drag-and-Drop & Kanban Reordering
// ============================================================================

// SortableLane holds an ordered list of items belonging to a single board column/lane.
type SortableLane[T any] struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Items []T    `json:"items"`
}

// SortableBoard coordinates deterministic drag-and-drop and keyboard reordering
// across one or more lanes.
type SortableBoard[T any] struct {
	Lanes  []SortableLane[T]
	KeyOf  func(item T) string
}

// NewSortableBoard constructs a server-authoritative SortableBoard.
func NewSortableBoard[T any](keyOf func(item T) string, lanes ...SortableLane[T]) *SortableBoard[T] {
	copied := make([]SortableLane[T], len(lanes))
	for i, l := range lanes {
		items := make([]T, len(l.Items))
		copy(items, l.Items)
		copied[i] = SortableLane[T]{
			ID:    l.ID,
			Title: l.Title,
			Items: items,
		}
	}
	return &SortableBoard[T]{
		Lanes: copied,
		KeyOf: keyOf,
	}
}

// MoveItem moves the item identified by itemID from its current lane to targetLaneID
// at targetIndex (0-based, clamped to lane bounds).
func (sb *SortableBoard[T]) MoveItem(itemID, targetLaneID string, targetIndex int) bool {
	if sb == nil || sb.KeyOf == nil || itemID == "" {
		return false
	}
	srcLaneIdx := -1
	srcItemIdx := -1
	var movingItem T

	for li := range sb.Lanes {
		for ii, it := range sb.Lanes[li].Items {
			if sb.KeyOf(it) == itemID {
				srcLaneIdx = li
				srcItemIdx = ii
				movingItem = it
				break
			}
		}
		if srcLaneIdx >= 0 {
			break
		}
	}
	if srcLaneIdx < 0 {
		return false
	}

	dstLaneIdx := srcLaneIdx
	if targetLaneID != "" {
		for li := range sb.Lanes {
			if sb.Lanes[li].ID == targetLaneID {
				dstLaneIdx = li
				break
			}
		}
	}

	// Remove from source lane
	srcItems := sb.Lanes[srcLaneIdx].Items
	sb.Lanes[srcLaneIdx].Items = append(srcItems[:srcItemIdx], srcItems[srcItemIdx+1:]...)

	// Clamp targetIndex into destination lane
	dstItems := sb.Lanes[dstLaneIdx].Items
	if targetIndex < 0 {
		targetIndex = 0
	}
	if targetIndex > len(dstItems) {
		targetIndex = len(dstItems)
	}

	updated := make([]T, 0, len(dstItems)+1)
	updated = append(updated, dstItems[:targetIndex]...)
	updated = append(updated, movingItem)
	updated = append(updated, dstItems[targetIndex:]...)
	sb.Lanes[dstLaneIdx].Items = updated
	return true
}

// RenderKanbanHTML renders an accessible multi-lane drag-and-drop board with
// `data-live-dropzone`, `data-live-sortable`, and keyed items (`data-live-key`).
func (sb *SortableBoard[T]) RenderKanbanHTML(boardID, moveAction string, renderCard func(item T) HTML) HTML {
	if moveAction == "" {
		moveAction = "MoveBoardItem"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<div id=%q role="region" aria-label="Sortable Kanban Board" data-live-kanban=%q data-live-move-action=%q style="display:grid;grid-template-columns:repeat(auto-fit,minmax(14rem,1fr));gap:0.75rem;">`,
		html.EscapeString(boardID),
		html.EscapeString(boardID),
		html.EscapeString(moveAction),
	))
	for _, lane := range sb.Lanes {
		b.WriteString(fmt.Sprintf(
			`<section aria-label=%q data-live-dropzone=%q data-live-key="lane-%s" style="background:#f1f5f9;border:1px solid #cbd5e1;border-radius:0.5rem;padding:0.65rem;">`,
			html.EscapeString(lane.Title),
			html.EscapeString(lane.ID),
			html.EscapeString(lane.ID),
		))
		b.WriteString(fmt.Sprintf(
			`<header style="font-weight:600;font-size:0.85rem;margin-bottom:0.5rem;display:flex;justify-content:space-between;"><span>%s</span><span class="badge">%d</span></header>`,
			html.EscapeString(lane.Title),
			len(lane.Items),
		))
		b.WriteString(`<ul style="list-style:none;padding:0;margin:0;display:flex;flex-direction:column;gap:0.4rem;min-height:2.5rem;">`)
		for idx, item := range lane.Items {
			key := ""
			if sb.KeyOf != nil {
				key = sb.KeyOf(item)
			}
			b.WriteString(fmt.Sprintf(
				`<li draggable="true" data-live-sortable=%q data-live-lane=%q data-live-index="%d" data-live-key="card-%s" style="background:#fff;border:1px solid #e2e8f0;border-radius:0.375rem;padding:0.5rem;cursor:grab;">`,
				html.EscapeString(key),
				html.EscapeString(lane.ID),
				idx,
				html.EscapeString(key),
			))
			if renderCard != nil {
				b.WriteString(string(renderCard(item)))
			}
			b.WriteString(`</li>`)
		}
		b.WriteString(`</ul></section>`)
	}
	b.WriteString(`</div>`)
	return HTML(b.String())
}

// ============================================================================
// Stratosphere v0.7 Frontier 3: Reactive Server-Driven DataGrid
// ============================================================================

// DataGridColumn defines a sortable, renderable column in a LiveDataGrid.
type DataGridColumn[T any] struct {
	Key    string
	Label  string
	Less   func(a, b T) bool
	Render func(row T) HTML
}

// DataGridView holds the filtered, sorted, and paginated slice of a LiveDataGrid.
type DataGridView[T any] struct {
	Rows          []T            `json:"rows"`
	TotalFiltered int            `json:"totalFiltered"`
	TotalAll      int            `json:"totalAll"`
	Page          int            `json:"page"`
	PageSize      int            `json:"pageSize"`
	TotalPages    int            `json:"totalPages"`
	SortCol       string         `json:"sortCol"`
	SortDesc      bool           `json:"sortDesc"`
	FilterQuery   string         `json:"filterQuery"`
	Facets        map[string]int `json:"facets,omitempty"`
}

// LiveDataGrid provides server-authoritative sorting, text filtering, facet counting,
// and pagination with WCAG 2.2 AA `aria-sort` table markup.
type LiveDataGrid[T any] struct {
	ID          string
	Caption     string
	AllRows     []T
	Columns     []DataGridColumn[T]
	RowKey      func(row T) string
	MatchFilter func(row T, query string) bool
	FacetOf     func(row T) string
	SortCol     string
	SortDesc    bool
	FilterQuery string
	Page        int
	PageSize    int
}

// NewLiveDataGrid creates a new LiveDataGrid with sensible pagination defaults.
func NewLiveDataGrid[T any](id, caption string, rows []T, cols []DataGridColumn[T], rowKey func(T) string) *LiveDataGrid[T] {
	return &LiveDataGrid[T]{
		ID:       id,
		Caption:  caption,
		AllRows:  rows,
		Columns:  cols,
		RowKey:   rowKey,
		Page:     1,
		PageSize: 10,
	}
}

// ToggleSort sorts by colKey (toggling ascending/descending if already sorted by colKey).
func (dg *LiveDataGrid[T]) ToggleSort(colKey string) {
	if dg.SortCol == colKey {
		dg.SortDesc = !dg.SortDesc
	} else {
		dg.SortCol = colKey
		dg.SortDesc = false
	}
	dg.Page = 1
}

// SetFilter updates the active search query and resets pagination to page 1.
func (dg *LiveDataGrid[T]) SetFilter(q string) {
	dg.FilterQuery = strings.TrimSpace(q)
	dg.Page = 1
}

// SetPage navigates to the 1-based page number.
func (dg *LiveDataGrid[T]) SetPage(page int) {
	if page < 1 {
		page = 1
	}
	dg.Page = page
}

// ComputeView applies filtering, facet aggregation, sorting, and pagination.
func (dg *LiveDataGrid[T]) ComputeView() DataGridView[T] {
	q := strings.ToLower(strings.TrimSpace(dg.FilterQuery))
	filtered := make([]T, 0, len(dg.AllRows))
	facets := make(map[string]int)

	for _, r := range dg.AllRows {
		if dg.FacetOf != nil {
			if fk := dg.FacetOf(r); fk != "" {
				facets[fk]++
			}
		}
		if q != "" && dg.MatchFilter != nil && !dg.MatchFilter(r, q) {
			continue
		}
		filtered = append(filtered, r)
	}

	if dg.SortCol != "" {
		for _, col := range dg.Columns {
			if col.Key == dg.SortCol && col.Less != nil {
				lessFn := col.Less
				desc := dg.SortDesc
				sort.SliceStable(filtered, func(i, j int) bool {
					if desc {
						return lessFn(filtered[j], filtered[i])
					}
					return lessFn(filtered[i], filtered[j])
				})
				break
			}
		}
	}

	pageSize := dg.PageSize
	if pageSize <= 0 {
		pageSize = 10
	}
	totalPages := (len(filtered) + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	page := dg.Page
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * pageSize
	end := start + pageSize
	if start > len(filtered) {
		start = len(filtered)
	}
	if end > len(filtered) {
		end = len(filtered)
	}

	return DataGridView[T]{
		Rows:          filtered[start:end],
		TotalFiltered: len(filtered),
		TotalAll:      len(dg.AllRows),
		Page:          page,
		PageSize:      pageSize,
		TotalPages:    totalPages,
		SortCol:       dg.SortCol,
		SortDesc:      dg.SortDesc,
		FilterQuery:   dg.FilterQuery,
		Facets:        facets,
	}
}

// RenderTableHTML renders a WCAG 2.2 AA accessible `<table>` with `aria-sort` headers
// and keyed `<tbody>` rows (`data-live-key`).
func (dg *LiveDataGrid[T]) RenderTableHTML(sortAction string) HTML {
	if sortAction == "" {
		sortAction = "SortGrid"
	}
	v := dg.ComputeView()
	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<table id=%q data-live-datagrid=%q style="width:100%%;border-collapse:collapse;font-size:0.875rem;">`,
		html.EscapeString(dg.ID),
		html.EscapeString(dg.ID),
	))
	if dg.Caption != "" {
		b.WriteString(fmt.Sprintf(`<caption style="text-align:left;font-weight:600;margin-bottom:0.4rem;">%s (%d/%d rows)</caption>`, html.EscapeString(dg.Caption), v.TotalFiltered, v.TotalAll))
	}
	b.WriteString(`<thead><tr>`)
	for _, col := range dg.Columns {
		ariaSort := "none"
		if v.SortCol == col.Key {
			if v.SortDesc {
				ariaSort = "descending"
			} else {
				ariaSort = "ascending"
			}
		}
		b.WriteString(fmt.Sprintf(
			`<th scope="col" aria-sort=%q style="text-align:left;padding:0.45rem 0.6rem;border-bottom:2px solid #cbd5e1;"><button type="button" live:click="%s('%s')" style="background:none;border:none;font:inherit;font-weight:600;cursor:pointer;padding:0;">%s</button></th>`,
			ariaSort,
			html.EscapeString(sortAction),
			html.EscapeString(col.Key),
			html.EscapeString(col.Label),
		))
	}
	b.WriteString(`</tr></thead><tbody>`)
	for i, row := range v.Rows {
		rk := fmt.Sprintf("r-%d", i)
		if dg.RowKey != nil {
			if k := dg.RowKey(row); k != "" {
				rk = k
			}
		}
		b.WriteString(fmt.Sprintf(`<tr data-live-key="dg-%s" style="border-bottom:1px solid #e2e8f0;">`, html.EscapeString(rk)))
		for _, col := range dg.Columns {
			b.WriteString(`<td style="padding:0.45rem 0.6rem;">`)
			if col.Render != nil {
				b.WriteString(string(col.Render(row)))
			}
			b.WriteString(`</td>`)
		}
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody></table>`)
	return HTML(b.String())
}

// ============================================================================
// Stratosphere v0.7 Frontier 4: Hot-Reloadable Component State Schema Migration
// ============================================================================

const stateSchemaVersionKey = "__schemaVersion"

// VersionedStateComponent may be implemented by any Live Component whose state
// schema evolves across rolling deployments. When a snapshot sealed under an older
// schema version is opened, MigrateState upgrades the raw state map before field restoration.
type VersionedStateComponent interface {
	Component
	StateSchemaVersion() int
	MigrateState(fromVersion int, state map[string]any) (map[string]any, error)
}

func extractSchemaVersionedState(c Component, out map[string]any) map[string]any {
	vsc, ok := c.(VersionedStateComponent)
	if !ok {
		return out
	}
	ver := vsc.StateSchemaVersion()
	if ver <= 0 {
		ver = 1
	}
	if out == nil {
		out = make(map[string]any, 1)
	}
	out[stateSchemaVersionKey] = ver
	return out
}

func maybeMigrateComponentState(c Component, state map[string]any) (map[string]any, error) {
	vsc, ok := c.(VersionedStateComponent)
	if !ok || len(state) == 0 {
		return state, nil
	}
	targetVer := vsc.StateSchemaVersion()
	if targetVer <= 0 {
		targetVer = 1
	}
	fromVer := 1
	if rawVer, exists := state[stateSchemaVersionKey]; exists {
		switch v := rawVer.(type) {
		case int:
			fromVer = v
		case int64:
			fromVer = int(v)
		case float64:
			fromVer = int(v)
		}
	}
	if fromVer >= targetVer {
		return state, nil
	}
	cloned := make(map[string]any, len(state))
	for k, v := range state {
		cloned[k] = v
	}
	migrated, err := vsc.MigrateState(fromVer, cloned)
	if err != nil {
		return nil, err
	}
	if migrated == nil {
		migrated = cloned
	}
	migrated[stateSchemaVersionKey] = targetVer
	return migrated, nil
}
