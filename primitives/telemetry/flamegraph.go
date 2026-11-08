package telemetry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strings"
	"time"
)

// WaterfallSpan represents a single span positioned inside a hierarchical TraceWaterfall.
type WaterfallSpan struct {
	SpanData
	Depth          int     `json:"depth"`
	StartOffsetMs  float64 `json:"start_offset_ms"`
	OffsetPct      float64 `json:"offset_pct"`
	WidthPct       float64 `json:"width_pct"`
	SelfDurationMs float64 `json:"self_duration_ms"`
	OnCriticalPath bool    `json:"on_critical_path"`
	ChildrenCount  int     `json:"children_count"`
	CrossNodeHop   bool    `json:"cross_node_hop"`
}

// TraceWaterfall represents a complete, ordered distributed trace waterfall across cluster nodes and protocols.
type TraceWaterfall struct {
	TraceID             string             `json:"trace_id"`
	RootSpanID          string             `json:"root_span_id"`
	RootName            string             `json:"root_name"`
	RootService         string             `json:"root_service"`
	RootNodeID          string             `json:"root_node_id"`
	StartTime           time.Time          `json:"start_time"`
	EndTime             time.Time          `json:"end_time"`
	TotalDurationNano   int64              `json:"total_duration_nano"`
	TotalDurationMs     float64            `json:"total_duration_ms"`
	SpanCount           int                `json:"span_count"`
	ErrorCount          int                `json:"error_count"`
	MaxDepth            int                `json:"max_depth"`
	CrossNodeHops       int                `json:"cross_node_hops"`
	Nodes               []string           `json:"nodes"`
	Services            []string           `json:"services"`
	Transports          []string           `json:"transports"`
	CriticalPathSpanIDs []string           `json:"critical_path_span_ids"`
	NodeBreakdownMs     map[string]float64 `json:"node_breakdown_ms"`
	TransportBreakdownMs map[string]float64 `json:"transport_breakdown_ms"`
	Spans               []WaterfallSpan    `json:"spans"`
}

// BuildWaterfall constructs a hierarchical TraceWaterfall for traceID from the Tracer's span store.
func (t *Tracer) BuildWaterfall(traceID string) (*TraceWaterfall, bool) {
	if t == nil {
		return nil, false
	}
	spans := t.TraceSpans(traceID)
	if len(spans) == 0 {
		return nil, false
	}
	return BuildWaterfallFromSpans(traceID, spans)
}

// BuildWaterfallFromSpans constructs a hierarchical TraceWaterfall from an arbitrary slice of SpanData
// (for example, merged spans gathered across multiple ClusterMesh nodes).
func BuildWaterfallFromSpans(traceID string, rawSpans []SpanData) (*TraceWaterfall, bool) {
	if len(rawSpans) == 0 {
		return nil, false
	}
	// Deduplicate by SpanID while preserving chronological order.
	dedup := make(map[string]SpanData, len(rawSpans))
	for _, sp := range rawSpans {
		if existing, ok := dedup[sp.SpanID]; !ok || sp.EndUnixNano > existing.EndUnixNano {
			dedup[sp.SpanID] = sp.Clone()
		}
	}
	spans := make([]SpanData, 0, len(dedup))
	for _, sp := range dedup {
		if sp.DurationNano <= 0 && sp.EndUnixNano > sp.StartUnixNano {
			sp.DurationNano = sp.EndUnixNano - sp.StartUnixNano
		}
		if sp.DurationMs <= 0 && sp.DurationNano > 0 {
			sp.DurationMs = float64(sp.DurationNano) / 1e6
		}
		spans = append(spans, sp)
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].StartUnixNano != spans[j].StartUnixNano {
			return spans[i].StartUnixNano < spans[j].StartUnixNano
		}
		return spans[i].SpanID < spans[j].SpanID
	})

	byID := make(map[string]SpanData, len(spans))
	children := make(map[string][]string, len(spans))
	for _, sp := range spans {
		byID[sp.SpanID] = sp
	}

	var roots []string
	for _, sp := range spans {
		if sp.ParentSpanID == "" || sp.ParentSpanID == sp.SpanID {
			roots = append(roots, sp.SpanID)
			continue
		}
		if _, hasParent := byID[sp.ParentSpanID]; hasParent {
			children[sp.ParentSpanID] = append(children[sp.ParentSpanID], sp.SpanID)
		} else {
			roots = append(roots, sp.SpanID)
		}
	}
	if len(roots) == 0 {
		roots = append(roots, spans[0].SpanID)
	}

	minStart := spans[0].StartUnixNano
	maxEnd := spans[0].EndUnixNano
	for _, sp := range spans {
		if sp.StartUnixNano < minStart {
			minStart = sp.StartUnixNano
		}
		if sp.EndUnixNano > maxEnd {
			maxEnd = sp.EndUnixNano
		}
	}
	totalNano := maxEnd - minStart
	if totalNano <= 0 {
		for _, sp := range spans {
			if sp.DurationNano > totalNano {
				totalNano = sp.DurationNano
			}
		}
	}
	if totalNano <= 0 {
		totalNano = 1000 // 1µs floor to avoid division by zero
	}
	totalMs := float64(totalNano) / 1e6

	// Compute critical path: longest cumulative subtree path from each root.
	critSet := make(map[string]bool)
	var critList []string
	var longestSubtree func(spanID string, visited map[string]bool) (int64, []string)
	longestSubtree = func(spanID string, visited map[string]bool) (int64, []string) {
		if visited[spanID] {
			return 0, nil
		}
		visited[spanID] = true
		sp := byID[spanID]
		bestChildScore := int64(0)
		var bestChildPath []string
		for _, cid := range children[spanID] {
			score, path := longestSubtree(cid, visited)
			if score > bestChildScore {
				bestChildScore = score
				bestChildPath = path
			}
		}
		own := sp.DurationNano
		if own <= 0 {
			own = 1
		}
		return own + bestChildScore, append([]string{spanID}, bestChildPath...)
	}

	bestRootScore := int64(-1)
	for _, rid := range roots {
		score, path := longestSubtree(rid, make(map[string]bool))
		if score > bestRootScore {
			bestRootScore = score
			critList = path
		}
	}
	for _, id := range critList {
		critSet[id] = true
	}

	// Depth-first traversal in chronological order to produce WaterfallSpan list.
	ordered := make([]WaterfallSpan, 0, len(spans))
	visitedDFS := make(map[string]bool, len(spans))
	maxDepth := 0
	errCount := 0
	crossNodeHops := 0
	nodeSet := make(map[string]bool)
	serviceSet := make(map[string]bool)
	transportSet := make(map[string]bool)
	nodeBreakdown := make(map[string]float64)
	transportBreakdown := make(map[string]float64)

	var visit func(spanID string, depth int)
	visit = func(spanID string, depth int) {
		if visitedDFS[spanID] {
			return
		}
		visitedDFS[spanID] = true
		sp := byID[spanID]
		if depth > maxDepth {
			maxDepth = depth
		}
		if sp.Status == StatusError {
			errCount++
		}
		if sp.NodeID != "" {
			nodeSet[sp.NodeID] = true
		}
		if sp.ServiceName != "" {
			serviceSet[sp.ServiceName] = true
		}
		if sp.Transport != "" {
			transportSet[sp.Transport] = true
		}

		cids := children[spanID]
		sort.Slice(cids, func(i, j int) bool {
			a, b := byID[cids[i]], byID[cids[j]]
			if a.StartUnixNano != b.StartUnixNano {
				return a.StartUnixNano < b.StartUnixNano
			}
			return a.SpanID < b.SpanID
		})

		childDurNano := int64(0)
		for _, cid := range cids {
			childDurNano += byID[cid].DurationNano
		}
		selfNano := sp.DurationNano - childDurNano
		if selfNano < 0 {
			selfNano = 0
		}
		selfMs := float64(selfNano) / 1e6

		if sp.NodeID != "" {
			nodeBreakdown[sp.NodeID] += selfMs
		}
		trKey := sp.Transport
		if trKey == "" {
			trKey = "internal"
		}
		transportBreakdown[trKey] += selfMs

		crossHop := false
		if sp.ParentSpanID != "" {
			if parent, ok := byID[sp.ParentSpanID]; ok && parent.NodeID != "" && sp.NodeID != "" && parent.NodeID != sp.NodeID {
				crossHop = true
			} else if sp.ParentNodeID != "" && sp.NodeID != "" && sp.ParentNodeID != sp.NodeID {
				crossHop = true
			}
		}
		if crossHop {
			crossNodeHops++
		}

		offsetNano := sp.StartUnixNano - minStart
		if offsetNano < 0 {
			offsetNano = 0
		}
		offsetMs := float64(offsetNano) / 1e6
		offsetPct := (float64(offsetNano) / float64(totalNano)) * 100.0
		if offsetPct < 0 {
			offsetPct = 0
		}
		if offsetPct > 99.5 {
			offsetPct = 99.5
		}
		widthPct := (float64(sp.DurationNano) / float64(totalNano)) * 100.0
		if widthPct < 0.5 {
			widthPct = 0.5
		}
		if offsetPct+widthPct > 100.0 {
			widthPct = 100.0 - offsetPct
		}

		ordered = append(ordered, WaterfallSpan{
			SpanData:       sp,
			Depth:          depth,
			StartOffsetMs:  offsetMs,
			OffsetPct:      offsetPct,
			WidthPct:       widthPct,
			SelfDurationMs: selfMs,
			OnCriticalPath: critSet[spanID],
			ChildrenCount:  len(cids),
			CrossNodeHop:   crossHop,
		})

		for _, cid := range cids {
			visit(cid, depth+1)
		}
	}

	for _, rid := range roots {
		visit(rid, 0)
	}
	// Visit any remaining unvisited spans (e.g. if a cycle existed).
	for _, sp := range spans {
		if !visitedDFS[sp.SpanID] {
			visit(sp.SpanID, 0)
		}
	}

	nodes := sortedKeys(nodeSet)
	services := sortedKeys(serviceSet)
	transports := sortedKeys(transportSet)

	rootSpan := byID[roots[0]]
	if traceID == "" {
		traceID = rootSpan.TraceID
	}

	return &TraceWaterfall{
		TraceID:              traceID,
		RootSpanID:           rootSpan.SpanID,
		RootName:             rootSpan.Name,
		RootService:          rootSpan.ServiceName,
		RootNodeID:           rootSpan.NodeID,
		StartTime:            time.Unix(0, minStart).UTC(),
		EndTime:              time.Unix(0, maxEnd).UTC(),
		TotalDurationNano:    totalNano,
		TotalDurationMs:      totalMs,
		SpanCount:            len(ordered),
		ErrorCount:           errCount,
		MaxDepth:             maxDepth,
		CrossNodeHops:        crossNodeHops,
		Nodes:                nodes,
		Services:             services,
		Transports:           transports,
		CriticalPathSpanIDs:  critList,
		NodeBreakdownMs:      nodeBreakdown,
		TransportBreakdownMs: transportBreakdown,
		Spans:                ordered,
	}, true
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// =============================================================================
// Cluster Flamegraph Aggregation Engine
// =============================================================================

// FlamegraphOptions configures how spans are filtered and folded into a FlamegraphReport.
type FlamegraphOptions struct {
	TraceID           string
	NodeID            string
	Transport         string
	Since             time.Time
	IncludeNodePrefix bool
}

// FlamegraphNode represents a single frame in a hierarchical call-stack flamegraph tree.
type FlamegraphNode struct {
	Name        string            `json:"name"`
	FullName    string            `json:"full_name"`
	ServiceName string            `json:"service_name,omitempty"`
	NodeID      string            `json:"node_id,omitempty"`
	Transport   string            `json:"transport,omitempty"`
	TotalMicros int64             `json:"total_micros"`
	SelfMicros  int64             `json:"self_micros"`
	TotalMs     float64           `json:"total_ms"`
	SelfMs      float64           `json:"self_ms"`
	Percent     float64           `json:"percent"`
	Calls       int               `json:"calls"`
	Errors      int               `json:"errors"`
	Children    []*FlamegraphNode `json:"children,omitempty"`
}

// FlamegraphReport contains a complete folded call-stack flamegraph across one trace or the entire cluster.
type FlamegraphReport struct {
	GeneratedAt  time.Time       `json:"generated_at"`
	TraceID      string          `json:"trace_id,omitempty"`
	TraceCount   int             `json:"trace_count"`
	SpanCount    int             `json:"span_count"`
	Nodes        []string        `json:"nodes"`
	Transports   []string        `json:"transports"`
	TotalMicros  int64           `json:"total_micros"`
	TotalMs      float64         `json:"total_ms"`
	Root         *FlamegraphNode `json:"root"`
	FoldedStacks []string        `json:"folded_stacks"`
}

// BuildFlamegraph aggregates spans stored in the Tracer into a FlamegraphReport.
func (t *Tracer) BuildFlamegraph(opts FlamegraphOptions) *FlamegraphReport {
	if t == nil {
		return BuildFlamegraphFromSpans(nil, opts)
	}
	var spans []SpanData
	if strings.TrimSpace(opts.TraceID) != "" {
		spans = t.TraceSpans(opts.TraceID)
	} else {
		spans = t.AllSpans()
	}
	return BuildFlamegraphFromSpans(spans, opts)
}

// BuildFlamegraphFromSpans folds a slice of SpanData (across one or more traces and cluster nodes)
// into a hierarchical FlamegraphReport and Brendan Gregg `.folded` stack lines.
func BuildFlamegraphFromSpans(rawSpans []SpanData, opts FlamegraphOptions) *FlamegraphReport {
	root := &FlamegraphNode{
		Name:     "cluster:root",
		FullName: "cluster:root",
	}
	report := &FlamegraphReport{
		GeneratedAt: time.Now().UTC(),
		TraceID:     strings.TrimSpace(opts.TraceID),
		Root:        root,
	}
	if len(rawSpans) == 0 {
		return report
	}

	// Group spans by TraceID after deduplication.
	byTrace := make(map[string]map[string]SpanData)
	var traceOrder []string
	nodeSet := make(map[string]bool)
	transportSet := make(map[string]bool)
	validSpans := 0

	filterTrace := strings.ToLower(strings.TrimSpace(opts.TraceID))
	filterNode := strings.TrimSpace(opts.NodeID)
	filterTransport := strings.ToLower(strings.TrimSpace(opts.Transport))

	for _, sp := range rawSpans {
		if filterTrace != "" && strings.ToLower(sp.TraceID) != filterTrace {
			continue
		}
		if !opts.Since.IsZero() && sp.StartTime.Before(opts.Since) {
			continue
		}
		tMap, exists := byTrace[sp.TraceID]
		if !exists {
			tMap = make(map[string]SpanData)
			byTrace[sp.TraceID] = tMap
			traceOrder = append(traceOrder, sp.TraceID)
		}
		if prev, dup := tMap[sp.SpanID]; !dup || sp.EndUnixNano > prev.EndUnixNano {
			tMap[sp.SpanID] = sp.Clone()
		}
	}

	foldedCounts := make(map[string]int64)

	for _, tid := range traceOrder {
		spanMap := byTrace[tid]
		childrenMap := make(map[string][]string, len(spanMap))
		for _, sp := range spanMap {
			if sp.ParentSpanID != "" && sp.ParentSpanID != sp.SpanID {
				if _, ok := spanMap[sp.ParentSpanID]; ok {
					childrenMap[sp.ParentSpanID] = append(childrenMap[sp.ParentSpanID], sp.SpanID)
				}
			}
		}

		for _, sp := range spanMap {
			if filterNode != "" && sp.NodeID != filterNode {
				continue
			}
			if filterTransport != "" && strings.ToLower(sp.Transport) != filterTransport {
				continue
			}
			validSpans++
			if sp.NodeID != "" {
				nodeSet[sp.NodeID] = true
			}
			if sp.Transport != "" {
				transportSet[sp.Transport] = true
			}

			// Reconstruct ancestor chain from root down to sp.
			chain := buildAncestorChain(sp.SpanID, spanMap)
			durMicros := sp.DurationNano / 1000
			if durMicros <= 0 {
				durMicros = 1
			}
			childMicros := int64(0)
			for _, cid := range childrenMap[sp.SpanID] {
				cDur := spanMap[cid].DurationNano / 1000
				if cDur <= 0 {
					cDur = 1
				}
				childMicros += cDur
			}
			selfMicros := durMicros - childMicros
			if selfMicros < 0 {
				// In async or clock-skewed spans where children exceed parent wall time,
				// attribute at least 1µs self time so every span frame is visible.
				selfMicros = 1
			}

			// Walk/insert into FlamegraphNode tree along chain.
			cur := root
			cur.Calls++
			stackLabels := make([]string, 0, len(chain))
			for idx, ancestor := range chain {
				label := formatFlameFrameLabel(ancestor, opts.IncludeNodePrefix)
				stackLabels = append(stackLabels, label)
				child := findOrCreateFlameChild(cur, label, ancestor)
				if idx == len(chain)-1 {
					child.Calls++
					child.SelfMicros += selfMicros
					if ancestor.Status == StatusError {
						child.Errors++
					}
				}
				cur = child
			}

			if selfMicros > 0 && len(stackLabels) > 0 {
				foldedKey := strings.Join(stackLabels, ";")
				foldedCounts[foldedKey] += selfMicros
			}
		}
	}

	// Compute TotalMicros bottom-up so parent TotalMicros == SelfMicros + sum(children.TotalMicros).
	computeFlameTotals(root)
	totalMicros := root.TotalMicros
	if totalMicros <= 0 {
		totalMicros = 1
	}
	populateFlamePercentages(root, totalMicros)

	foldedKeys := make([]string, 0, len(foldedCounts))
	for k := range foldedCounts {
		foldedKeys = append(foldedKeys, k)
	}
	sort.Strings(foldedKeys)
	foldedLines := make([]string, 0, len(foldedKeys))
	for _, k := range foldedKeys {
		foldedLines = append(foldedLines, fmt.Sprintf("%s %d", k, foldedCounts[k]))
	}

	report.TraceCount = len(traceOrder)
	report.SpanCount = validSpans
	report.Nodes = sortedKeys(nodeSet)
	report.Transports = sortedKeys(transportSet)
	report.TotalMicros = root.TotalMicros
	report.TotalMs = root.TotalMs
	report.FoldedStacks = foldedLines
	return report
}

func buildAncestorChain(spanID string, spanMap map[string]SpanData) []SpanData {
	var rev []SpanData
	visited := make(map[string]bool)
	curID := spanID
	for curID != "" && !visited[curID] {
		visited[curID] = true
		sp, ok := spanMap[curID]
		if !ok {
			break
		}
		rev = append(rev, sp)
		if sp.ParentSpanID == "" || sp.ParentSpanID == curID {
			break
		}
		curID = sp.ParentSpanID
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func formatFlameFrameLabel(sp SpanData, includeNodePrefix bool) string {
	tr := sp.Transport
	if tr == "" {
		tr = strings.ToLower(string(sp.Kind))
	}
	if includeNodePrefix && sp.NodeID != "" {
		return fmt.Sprintf("[%s|%s] %s", sp.NodeID, tr, sp.Name)
	}
	if tr != "" {
		return fmt.Sprintf("[%s] %s", tr, sp.Name)
	}
	return sp.Name
}

func findOrCreateFlameChild(parent *FlamegraphNode, label string, sp SpanData) *FlamegraphNode {
	for _, ch := range parent.Children {
		if ch.FullName == label {
			return ch
		}
	}
	ch := &FlamegraphNode{
		Name:        sp.Name,
		FullName:    label,
		ServiceName: sp.ServiceName,
		NodeID:      sp.NodeID,
		Transport:   sp.Transport,
	}
	parent.Children = append(parent.Children, ch)
	return ch
}

func computeFlameTotals(node *FlamegraphNode) int64 {
	if node == nil {
		return 0
	}
	childrenSum := int64(0)
	for _, ch := range node.Children {
		childrenSum += computeFlameTotals(ch)
	}
	sort.Slice(node.Children, func(i, j int) bool {
		if node.Children[i].TotalMicros != node.Children[j].TotalMicros {
			return node.Children[i].TotalMicros > node.Children[j].TotalMicros
		}
		return node.Children[i].FullName < node.Children[j].FullName
	})
	node.TotalMicros = node.SelfMicros + childrenSum
	node.TotalMs = float64(node.TotalMicros) / 1000.0
	node.SelfMs = float64(node.SelfMicros) / 1000.0
	return node.TotalMicros
}

func populateFlamePercentages(node *FlamegraphNode, rootTotalMicros int64) {
	if node == nil || rootTotalMicros <= 0 {
		return
	}
	node.Percent = (float64(node.TotalMicros) / float64(rootTotalMicros)) * 100.0
	for _, ch := range node.Children {
		populateFlamePercentages(ch, rootTotalMicros)
	}
}

// RenderFlamegraphSVG renders a standalone, interactive SVG flamegraph from a FlamegraphReport.
func RenderFlamegraphSVG(report *FlamegraphReport, width int) string {
	if width <= 0 {
		width = 1100
	}
	if report == nil || report.Root == nil {
		return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1100 80"><text x="20" y="45" fill="#94a3b8" font-family="monospace">No spans recorded yet</text></svg>`
	}
	maxDepth := flameMaxDepth(report.Root, 0)
	rowHeight := 26
	headerHeight := 36
	totalHeight := headerHeight + (maxDepth+1)*(rowHeight+2) + 20

	var buf bytes.Buffer
	fmt.Fprintf(&buf, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="100%%" class="rawgo-flamegraph-svg" style="background:#0f172a;border-radius:8px;font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:11px;">`, width, totalHeight)
	fmt.Fprintf(&buf, `<text x="14" y="23" fill="#e2e8f0" font-size="13" font-weight="bold">Cluster Flamegraph (%d traces, %d spans, %.2f ms total across %s)</text>`,
		report.TraceCount, report.SpanCount, report.TotalMs, strings.Join(report.Nodes, ", "))

	totalMicros := report.Root.TotalMicros
	if totalMicros <= 0 {
		totalMicros = 1
	}

	var renderNode func(n *FlamegraphNode, depth int, xOffset float64, availWidth float64)
	renderNode = func(n *FlamegraphNode, depth int, xOffset float64, availWidth float64) {
		if n == nil || availWidth < 1.5 {
			return
		}
		y := headerHeight + depth*(rowHeight+2)
		color := flameColorForNode(n)
		label := n.FullName
		if n.Name == "cluster:root" {
			label = fmt.Sprintf("cluster:root (100%%, %.2f ms)", n.TotalMs)
		} else {
			label = fmt.Sprintf("%s (%.1f%%, %.2fms, %dx)", n.FullName, n.Percent, n.TotalMs, n.Calls)
		}

		fmt.Fprintf(&buf, `<g class="flame-frame" data-name="%s" data-node="%s" data-transport="%s" data-total-ms="%.3f" data-calls="%d">`,
			html.EscapeString(n.FullName), html.EscapeString(n.NodeID), html.EscapeString(n.Transport), n.TotalMs, n.Calls)
		fmt.Fprintf(&buf, `<title>%s | Node: %s | Transport: %s | Total: %.2f ms (%.1f%%) | Self: %.2f ms | Calls: %d | Errors: %d</title>`,
			html.EscapeString(n.FullName), html.EscapeString(n.NodeID), html.EscapeString(n.Transport),
			n.TotalMs, n.Percent, n.SelfMs, n.Calls, n.Errors)
		fmt.Fprintf(&buf, `<rect x="%.2f" y="%d" width="%.2f" height="%d" rx="3" fill="%s" stroke="#0f172a" stroke-width="1"/>`,
			xOffset, y, availWidth, rowHeight, color)

		maxChars := int((availWidth - 8) / 6.8)
		if maxChars > 3 {
			display := label
			if len(display) > maxChars {
				display = display[:maxChars-2] + ".."
			}
			fmt.Fprintf(&buf, `<text x="%.2f" y="%d" fill="#f8fafc" pointer-events="none">%s</text>`,
				xOffset+5, y+17, html.EscapeString(display))
		}
		buf.WriteString(`</g>`)

		childX := xOffset
		for _, ch := range n.Children {
			chFraction := float64(ch.TotalMicros) / float64(n.TotalMicros)
			chWidth := availWidth * chFraction
			renderNode(ch, depth+1, childX, chWidth)
			childX += chWidth
		}
	}

	usableWidth := float64(width - 20)
	renderNode(report.Root, 0, 10, usableWidth)
	buf.WriteString(`</svg>`)
	return buf.String()
}

func flameMaxDepth(n *FlamegraphNode, cur int) int {
	if n == nil {
		return cur
	}
	best := cur
	for _, ch := range n.Children {
		d := flameMaxDepth(ch, cur+1)
		if d > best {
			best = d
		}
	}
	return best
}

func flameColorForNode(n *FlamegraphNode) string {
	if n == nil {
		return "#334155"
	}
	if n.Errors > 0 {
		return "#dc2626"
	}
	switch strings.ToLower(n.Transport) {
	case "http":
		return "#2563eb"
	case "ws":
		return "#7c3aed"
	case "tcp":
		return "#0891b2"
	case "udp":
		return "#0d9488"
	case "db":
		return "#d97706"
	case "queue":
		return "#db2777"
	case "cluster":
		return "#4f46e5"
	default:
		if n.Name == "cluster:root" {
			return "#334155"
		}
		return "#ea580c"
	}
}

// =============================================================================
// Live Trace Waterfall & Cluster Flamegraph HTTP Inspector
// =============================================================================

// ServeHTTP implements http.Handler on Tracer so it can be mounted directly at "/_telemetry".
func (t *Tracer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if t == nil {
		http.Error(w, "telemetry tracer not initialized", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	view := strings.ToLower(strings.TrimSpace(q.Get("view")))
	traceID := strings.TrimSpace(q.Get("trace_id"))

	if format == "otlp" || view == "otlp" {
		raw, err := t.ExportOTLPJSON(traceID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)
		return
	}

	if format == "svg" || view == "svg" {
		fg := t.BuildFlamegraph(FlamegraphOptions{
			TraceID:           traceID,
			NodeID:            q.Get("node_id"),
			Transport:         q.Get("transport"),
			IncludeNodePrefix: true,
		})
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		_, _ = w.Write([]byte(RenderFlamegraphSVG(fg, 1100)))
		return
	}

	if format == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		var wf *TraceWaterfall
		if traceID != "" {
			wf, _ = t.BuildWaterfall(traceID)
		} else {
			recent := t.RecentTraces(1)
			if len(recent) > 0 {
				wf, _ = t.BuildWaterfall(recent[0].TraceID)
			}
		}
		fg := t.BuildFlamegraph(FlamegraphOptions{
			TraceID:           traceID,
			NodeID:            q.Get("node_id"),
			Transport:         q.Get("transport"),
			IncludeNodePrefix: true,
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"stats":      t.Stats(),
			"traces":     t.RecentTraces(25),
			"waterfall":  wf,
			"flamegraph": fg,
		})
		return
	}

	htmlDoc := t.RenderInspectorHTML(traceID)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(htmlDoc))
}

// RenderInspectorHTML renders a complete, zero-dependency interactive Distributed Trace Waterfall
// and Cluster Flamegraph HTML5 inspector page.
func (t *Tracer) RenderInspectorHTML(selectedTraceID string) string {
	if t == nil {
		return "<html><body>No Tracer</body></html>"
	}
	traces := t.RecentTraces(30)
	if selectedTraceID == "" && len(traces) > 0 {
		selectedTraceID = traces[0].TraceID
	}
	var wf *TraceWaterfall
	if selectedTraceID != "" {
		wf, _ = t.BuildWaterfall(selectedTraceID)
	}
	fg := t.BuildFlamegraph(FlamegraphOptions{
		TraceID:           selectedTraceID,
		IncludeNodePrefix: true,
	})
	return RenderInspectorHTMLFromData(t.Stats(), traces, wf, fg)
}

// RenderInspectorHTMLFromData renders the interactive HTML/SVG Waterfall + Flamegraph inspector
// from pre-computed cluster-wide traces, waterfall, and flamegraph data.
func RenderInspectorHTMLFromData(stats TracerStats, traces []TraceSummary, wf *TraceWaterfall, fg *FlamegraphReport) string {
	var b bytes.Buffer
	b.WriteString(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>RawGo Distributed Tracing &amp; Cluster Flamegraph Inspector</title>
<style>
  :root {
    --bg: #0b0f19;
    --panel: #111827;
    --border: #1e293b;
    --text: #f1f5f9;
    --muted: #94a3b8;
    --accent: #38bdf8;
    --crit: #f59e0b;
    --err: #ef4444;
  }
  * { box-sizing: border-box; }
  body {
    margin: 0; padding: 20px;
    background: var(--bg); color: var(--text);
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
    font-size: 13px;
  }
  header {
    display: flex; justify-content: space-between; align-items: center;
    padding: 14px 18px; background: var(--panel); border: 1px solid var(--border);
    border-radius: 10px; margin-bottom: 16px;
  }
  .title-group h1 { margin: 0; font-size: 17px; color: #f8fafc; }
  .title-group p { margin: 4px 0 0; color: var(--muted); font-size: 12px; }
  .stat-badges { display: flex; gap: 10px; flex-wrap: wrap; }
  .stat-badge {
    background: #1e293b; padding: 6px 12px; border-radius: 6px;
    font-family: ui-monospace, monospace; font-size: 12px; color: #cbd5e1;
  }
  .stat-badge strong { color: var(--accent); }
  .grid { display: grid; grid-template-columns: 340px 1fr; gap: 16px; }
  .panel {
    background: var(--panel); border: 1px solid var(--border);
    border-radius: 10px; padding: 14px; overflow: hidden;
  }
  .panel h2 {
    margin: 0 0 12px; font-size: 14px; color: #e2e8f0;
    display: flex; justify-content: space-between; align-items: center;
  }
  .trace-item {
    display: block; padding: 10px; border: 1px solid var(--border);
    border-radius: 7px; margin-bottom: 8px; text-decoration: none;
    color: var(--text); background: #0f172a; transition: border-color 0.15s;
  }
  .trace-item:hover, .trace-item.active { border-color: var(--accent); }
  .trace-item-top { display: flex; justify-content: space-between; font-weight: 600; margin-bottom: 4px; }
  .trace-item-meta { display: flex; gap: 6px; flex-wrap: wrap; font-size: 11px; color: var(--muted); }
  .pill {
    display: inline-block; padding: 2px 6px; border-radius: 4px;
    font-family: ui-monospace, monospace; font-size: 10px; font-weight: 600;
    text-transform: uppercase;
  }
  .pill-http { background: #1d4ed8; color: #fff; }
  .pill-ws { background: #6d28d9; color: #fff; }
  .pill-tcp { background: #0e7490; color: #fff; }
  .pill-udp { background: #0f766e; color: #fff; }
  .pill-db { background: #b45309; color: #fff; }
  .pill-queue { background: #be185d; color: #fff; }
  .pill-cluster { background: #4338ca; color: #fff; }
  .pill-node { background: #334155; color: #e2e8f0; }
  .pill-hop { background: #f59e0b; color: #0f172a; }
  .waterfall-row {
    display: grid; grid-template-columns: 360px 1fr 90px;
    align-items: center; gap: 10px; padding: 6px 8px;
    border-bottom: 1px solid #1e293b; font-family: ui-monospace, monospace; font-size: 12px;
  }
  .waterfall-row:hover { background: #1e293b; }
  .wf-label { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .wf-track { position: relative; height: 18px; background: #0f172a; border-radius: 4px; overflow: hidden; }
  .wf-bar {
    position: absolute; top: 2px; height: 14px; border-radius: 3px;
    background: #38bdf8; min-width: 3px;
  }
  .wf-bar.crit { outline: 1px solid var(--crit); box-shadow: 0 0 6px rgba(245,158,11,0.5); }
  .wf-bar.err { background: var(--err); }
  .wf-dur { text-align: right; color: #cbd5e1; }
</style>
</head>
<body>
<header>
  <div class="title-group">
    <h1>RawGo OpenTelemetry Distributed Tracing &amp; Cluster Flamegraph Inspector</h1>
    <p>W3C traceparent + Envelope v1 Propagation across HTTP, WebSocket, TCP, UDP, Eloquent ORM, Queue Jobs &amp; ClusterMesh</p>
  </div>
  <div class="stat-badges">`)
	fmt.Fprintf(&b, `<div class="stat-badge">Node: <strong>%s</strong></div>`, html.EscapeString(stats.NodeID))
	fmt.Fprintf(&b, `<div class="stat-badge">Traces: <strong>%d</strong></div>`, stats.StoredTraces)
	fmt.Fprintf(&b, `<div class="stat-badge">Spans: <strong>%d</strong></div>`, stats.StoredSpans)
	fmt.Fprintf(&b, `<div class="stat-badge">Cluster Nodes: <strong>%s</strong></div>`, html.EscapeString(strings.Join(stats.KnownNodes, ", ")))
	b.WriteString(`</div>
</header>
<div class="grid">
  <div class="panel">
    <h2>Recent Distributed Traces</h2>`)
	if len(traces) == 0 {
		b.WriteString(`<p style="color:var(--muted)">No distributed traces recorded yet.</p>`)
	}
	for _, tr := range traces {
		active := ""
		if wf != nil && tr.TraceID == wf.TraceID {
			active = " active"
		}
		fmt.Fprintf(&b, `<a class="trace-item%s" href="?trace_id=%s">`, active, html.EscapeString(tr.TraceID))
		fmt.Fprintf(&b, `<div class="trace-item-top"><span>%s</span><span>%.2f ms</span></div>`,
			html.EscapeString(tr.RootName), tr.DurationMs)
		fmt.Fprintf(&b, `<div class="trace-item-meta"><span>trace: %s..</span><span>%d spans</span><span>%d nodes</span>`,
			html.EscapeString(tr.TraceID[:12]), tr.SpanCount, len(tr.Nodes))
		if tr.CrossNodeHops > 0 {
			fmt.Fprintf(&b, `<span class="pill pill-hop">%d cross-node hops</span>`, tr.CrossNodeHops)
		}
		for _, tp := range tr.Transports {
			fmt.Fprintf(&b, `<span class="pill pill-%s">%s</span>`, html.EscapeString(tp), html.EscapeString(tp))
		}
		b.WriteString(`</div></a>`)
	}
	b.WriteString(`</div>
  <div>
    <div class="panel" style="margin-bottom:16px;">`)
	if wf != nil {
		fmt.Fprintf(&b, `<h2><span>Distributed Trace Waterfall — <code>%s</code></span><span>%.2f ms (%d spans across %s)</span></h2>`,
			html.EscapeString(wf.TraceID), wf.TotalDurationMs, wf.SpanCount, html.EscapeString(strings.Join(wf.Nodes, ", ")))
		for _, sp := range wf.Spans {
			indent := sp.Depth * 16
			tr := sp.Transport
			if tr == "" {
				tr = "internal"
			}
			critClass := ""
			if sp.OnCriticalPath {
				critClass = " crit"
			}
			if sp.Status == StatusError {
				critClass += " err"
			}
			hopBadge := ""
			if sp.CrossNodeHop {
				hopBadge = `<span class="pill pill-hop" title="Cross-Node RPC/Job Hop">HOP</span> `
			}
			fmt.Fprintf(&b, `<div class="waterfall-row" data-span-id="%s" data-node-id="%s" data-transport="%s">`,
				html.EscapeString(sp.SpanID), html.EscapeString(sp.NodeID), html.EscapeString(tr))
			fmt.Fprintf(&b, `<div class="wf-label" style="padding-left:%dpx;"><span class="pill pill-node">%s</span> <span class="pill pill-%s">%s</span> %s%s</div>`,
				indent, html.EscapeString(sp.NodeID), html.EscapeString(tr), html.EscapeString(tr), hopBadge, html.EscapeString(sp.Name))
			fmt.Fprintf(&b, `<div class="wf-track"><div class="wf-bar%s" style="left:%.2f%%;width:%.2f%%;background:%s;"></div></div>`,
				critClass, sp.OffsetPct, sp.WidthPct, flameColorForNode(&FlamegraphNode{Transport: tr, Errors: boolToInt(sp.Status == StatusError)}))
			fmt.Fprintf(&b, `<div class="wf-dur">+%.2fms (%.2fms)</div>`, sp.StartOffsetMs, sp.DurationMs)
			b.WriteString(`</div>`)
		}
	} else {
		b.WriteString(`<h2>Distributed Trace Waterfall</h2><p style="color:var(--muted)">Select a trace to inspect its multi-node waterfall.</p>`)
	}
	b.WriteString(`</div>
    <div class="panel">
      <h2><span>Cluster Flamegraph</span><span>Folded Call Stacks</span></h2>`)
	b.WriteString(RenderFlamegraphSVG(fg, 1060))
	b.WriteString(`</div>
  </div>
</div>
</body>
</html>`)
	return b.String()
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
