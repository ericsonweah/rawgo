package nexosjs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// HeaderNexosFromPath carries the current browser pathname during client-side navigation
	// so the server can compute a minimal partial nested-layout diff.
	HeaderNexosFromPath = "X-Nexos-From-Path"

	// MimeNexosFlight is the RSC-style Universal Server Components wire protocol content-type.
	MimeNexosFlight = "application/vnd.nexos.flight+x-ndjson"

	// MimeNexosLayoutDiff is the content-type for standalone partial layout diff responses.
	MimeNexosLayoutDiff = "application/vnd.nexos.layout-diff+json"
)

// SuspenseBoundarySpec defines an out-of-order streaming suspense boundary on a route.
type SuspenseBoundarySpec struct {
	ID            string                                        `json:"id"`
	FallbackHTML  string                                        `json:"fallbackHtml"`
	Loader        func(ctx *RenderContext) (string, error)      `json:"-"`
	ErrorFallback func(ctx *RenderContext, err error) string    `json:"-"`
}

// SuspensePlaceholderHTML returns the immediate shell placeholder markup for a suspense boundary.
func SuspensePlaceholderHTML(id, fallbackHTML string) string {
	escID := EscapeAttribute(id)
	if fallbackHTML == "" {
		fallbackHTML = `<span data-nexos-suspense-fallback="true">Loading...</span>`
	}
	return fmt.Sprintf(`<div id="nexos-suspense-%s" data-nexos-suspense="%s" data-nexos-suspense-resolved="false">%s</div>`, escID, escID, fallbackHTML)
}

// SuspenseResolvedChunkHTML builds the out-of-order `<template data-nexos-boundary="...">` + CSP-nonced swap script.
func SuspenseResolvedChunkHTML(id, resolvedHTML, nonce string) string {
	escID := EscapeAttribute(id)
	escNonce := EscapeAttribute(nonce)
	jsID, _ := json.Marshal(id)
	script := fmt.Sprintf(
		`(function(){var id=%s,t=document.querySelector('template[data-nexos-boundary="'+id+'"]'),d=document.querySelector('[data-nexos-suspense="'+id+'"]');if(t&&d){if(t.content){d.replaceChildren(t.content.cloneNode(true));}else{d.innerHTML=t.innerHTML;}d.setAttribute('data-nexos-suspense-resolved','true');if(t.remove){t.remove();}}})();`,
		string(jsID),
	)
	return fmt.Sprintf(
		`<template data-nexos-boundary="%s">%s</template><script nonce="%s" data-nexos-boundary-swap="%s">%s</script>`,
		escID, resolvedHTML, escNonce, escID, script,
	)
}

// LayoutSegmentNode represents one level in a route's nested layout hierarchy with optional parallel slots.
type LayoutSegmentNode struct {
	ID             string            `json:"id"`
	SegmentKey     string            `json:"segmentKey"`
	OutletSelector string            `json:"outletSelector"`
	Slots          map[string]string `json:"slots,omitempty"`
	Islands        []IslandSpec      `json:"islands,omitempty"`
}

// LayoutDiffResult describes a route-level partial layout diff between two nested routes.
type LayoutDiffResult struct {
	Kind                 string            `json:"kind"`
	BuildID              string            `json:"buildId"`
	FromPath             string            `json:"fromPath"`
	ToPath               string            `json:"toPath"`
	FromRouteID          string            `json:"fromRouteId"`
	ToRouteID            string            `json:"toRouteId"`
	PreservedLayoutIDs   []string          `json:"preservedLayoutIds"`
	PivotLayoutID        string            `json:"pivotLayoutId"`
	TargetOutletSelector string            `json:"targetOutletSelector"`
	SwappedLeafHTML      string            `json:"swappedLeafHtml"`
	UpdatedSlots         map[string]string `json:"updatedSlots,omitempty"`
	PreservedIslands     []string          `json:"preservedIslands"`
	LeafIslands          []IslandSpec      `json:"leafIslands"`
	HeadHTML             string            `json:"headHtml"`
	State                StateEnvelope     `json:"state"`
}

// ComputeLayoutDiff compares the layout chains of fromChain and toChain (including parameterized segment keys
// such as "projects/1" vs "projects/2") and returns the deepest shared pivot layout, preserved layout IDs,
// preserved island IDs, updated parallel slots, and the leaf HTML to swap into the pivot outlet.
func ComputeLayoutDiff(
	fromChain, toChain []LayoutSegmentNode,
	fromPath, toPath, fromRouteID, toRouteID string,
	swappedLeafHTML string,
	updatedSlots map[string]string,
	state StateEnvelope,
	headHTML string,
) LayoutDiffResult {
	preservedLayouts := make([]string, 0)
	preservedIslandSet := make(map[string]bool)
	pivotLayoutID := ""
	targetSelector := "[data-nexos-outlet]"

	maxCommon := len(fromChain)
	if len(toChain) < maxCommon {
		maxCommon = len(toChain)
	}

	for i := 0; i < maxCommon; i++ {
		fromNode := fromChain[i]
		toNode := toChain[i]
		if fromNode.ID == "" || fromNode.ID != toNode.ID {
			break
		}
		if fromNode.SegmentKey != toNode.SegmentKey {
			break
		}
		preservedLayouts = append(preservedLayouts, toNode.ID)
		pivotLayoutID = toNode.ID
		if toNode.OutletSelector != "" {
			targetSelector = toNode.OutletSelector
		} else {
			targetSelector = fmt.Sprintf(`[data-nexos-layout-outlet="%s"]`, toNode.ID)
		}
		for _, isl := range toNode.Islands {
			preservedIslandSet[isl.ID] = true
		}
	}

	preservedIslands := make([]string, 0, len(preservedIslandSet))
	for id := range preservedIslandSet {
		preservedIslands = append(preservedIslands, id)
	}
	sort.Strings(preservedIslands)

	leafIslands := make([]IslandSpec, 0)
	for _, isl := range state.Islands {
		if !preservedIslandSet[isl.ID] {
			leafIslands = append(leafIslands, isl)
		}
	}

	slotsCopy := make(map[string]string, len(updatedSlots))
	for k, v := range updatedSlots {
		slotsCopy[k] = v
	}

	return LayoutDiffResult{
		Kind:                 "nexos.layout-diff",
		BuildID:              state.BuildID,
		FromPath:             fromPath,
		ToPath:               toPath,
		FromRouteID:          fromRouteID,
		ToRouteID:            toRouteID,
		PreservedLayoutIDs:   preservedLayouts,
		PivotLayoutID:        pivotLayoutID,
		TargetOutletSelector: targetSelector,
		SwappedLeafHTML:      swappedLeafHTML,
		UpdatedSlots:         slotsCopy,
		PreservedIslands:     preservedIslands,
		LeafIslands:          leafIslands,
		HeadHTML:             headHTML,
		State:                state,
	}
}

func buildLayoutSegmentChain(binding RouteRuntimeBinding, params map[string]string) []LayoutSegmentNode {
	chain := make([]LayoutSegmentNode, 0, len(binding.Layouts))
	for _, l := range binding.Layouts {
		segKey := l.SegmentKey
		if segKey == "" {
			segKey = l.ID
		}
		// Substitute any :param tokens in SegmentKey with concrete request params
		for k, v := range params {
			segKey = strings.ReplaceAll(segKey, ":"+k, v)
		}
		selector := l.OutletSelector
		if selector == "" && l.ID != "" {
			selector = fmt.Sprintf(`[data-nexos-layout-outlet="%s"]`, l.ID)
		}
		chain = append(chain, LayoutSegmentNode{
			ID:             l.ID,
			SegmentKey:     segKey,
			OutletSelector: selector,
			Islands:        cloneIslands(l.Islands),
		})
	}
	return chain
}

// RenderPartialNavigation computes a route-level partial layout diff when navigating from fromPath to toPath.
// Only layouts below the deepest preserved pivot layout are wrapped around the leaf page, preserving parent
// layout DOM state and islands on the client.
func (r *Renderer) RenderPartialNavigation(
	ctx context.Context,
	fromPath, toPath string,
	query map[string]string,
	principal *Principal,
	nonce string,
) (*LayoutDiffResult, error) {
	cleanTo := normalizeCleanPath(toPath)
	toRoute, toParams, matchedTo := r.MatchRoute(cleanTo)
	if !matchedTo {
		return nil, NewError("NEXOS_ROUTE_NOT_FOUND", "Target route not found.", http.StatusNotFound, map[string]any{"pathname": cleanTo})
	}

	fullRes, err := r.RenderRoute(ctx, cleanTo, query, principal, nonce)
	if err != nil {
		return nil, err
	}

	r.mu.RLock()
	toBinding := r.bindings[toRoute.ID]
	r.mu.RUnlock()

	toChain := buildLayoutSegmentChain(toBinding, toParams)

	var fromChain []LayoutSegmentNode
	fromRouteID := ""
	cleanFrom := ""
	if strings.TrimSpace(fromPath) != "" {
		cleanFrom = normalizeCleanPath(fromPath)
		if fromRoute, fromParams, matchedFrom := r.MatchRoute(cleanFrom); matchedFrom {
			fromRouteID = fromRoute.ID
			r.mu.RLock()
			fromBinding := r.bindings[fromRoute.ID]
			r.mu.RUnlock()
			fromChain = buildLayoutSegmentChain(fromBinding, fromParams)
		}
	}

	// Determine how many outer layouts are preserved
	preservedCount := 0
	maxCommon := len(fromChain)
	if len(toChain) < maxCommon {
		maxCommon = len(toChain)
	}
	for i := 0; i < maxCommon; i++ {
		if fromChain[i].ID != "" && fromChain[i].ID == toChain[i].ID && fromChain[i].SegmentKey == toChain[i].SegmentKey {
			preservedCount++
		} else {
			break
		}
	}

	loaderDataMap := map[string]any{}
	if m, ok := fullRes.State.LoaderData.(map[string]any); ok {
		loaderDataMap = m
	}
	rctx := &RenderContext{
		Context:    ctx,
		BuildID:    r.manifest.BuildID(),
		Route:      *toRoute,
		Pathname:   cleanTo,
		Params:     toParams,
		Query:      query,
		LoaderData: loaderDataMap,
		Head:       fullRes.State.Head,
		Islands:    fullRes.State.Islands,
		Nonce:      nonce,
		Generation: fullRes.Generation,
	}

	// Render leaf page HTML
	leafHTML := fmt.Sprintf(`<section data-nexos-page="%s"><h1>%s</h1></section>`, EscapeAttribute(toRoute.ID), EscapeHTML(fullRes.State.Head.Title))
	if toBinding.RenderPage != nil {
		renderedPage, pErr := toBinding.RenderPage(rctx)
		if pErr != nil {
			return nil, pErr
		}
		leafHTML = renderedPage
	}

	// Wrap only the non-preserved inner layouts (from inner to preservedCount)
	swappedHTML := leafHTML
	for i := len(toBinding.Layouts) - 1; i >= preservedCount; i-- {
		if toBinding.Layouts[i].Render != nil {
			wrapped, lErr := toBinding.Layouts[i].Render(rctx, swappedHTML)
			if lErr != nil {
				return nil, lErr
			}
			swappedHTML = wrapped
		}
	}

	// Render parallel slots (@sidebar, @inspector, @main, etc.) if defined on the route binding
	updatedSlots := make(map[string]string)
	if len(toBinding.ParallelSlots) > 0 {
		slotNames := make([]string, 0, len(toBinding.ParallelSlots))
		for name := range toBinding.ParallelSlots {
			slotNames = append(slotNames, name)
		}
		sort.Strings(slotNames)
		for _, slotName := range slotNames {
			slotFn := toBinding.ParallelSlots[slotName]
			if slotFn == nil {
				continue
			}
			slotHTML, sErr := slotFn(rctx)
			if sErr != nil {
				return nil, sErr
			}
			if err := AssertNoSensitiveCanaries(slotHTML, r.sensitiveStrings, "parallel-slot:"+slotName); err != nil {
				return nil, err
			}
			updatedSlots[slotName] = slotHTML
		}
	}

	diff := ComputeLayoutDiff(
		fromChain,
		toChain,
		cleanFrom,
		cleanTo,
		fromRouteID,
		toRoute.ID,
		swappedHTML,
		updatedSlots,
		fullRes.State,
		fullRes.HeadHTML,
	)
	return &diff, nil
}

// FlightRow represents a single row in the NexosJS RSC-style Flight wire stream (`<RowID>:<Kind>:<JSON>\n`).
// Supported Kind values:
//   - "G": Generation & route envelope metadata
//   - "M": Client island / module reference
//   - "L": Partial layout diff & parallel slots
//   - "H": Server component HTML shell
//   - "S": Out-of-order resolved suspense boundary chunk
//   - "E": Boundary error payload
type FlightRow struct {
	RowID   int            `json:"rowId"`
	Kind    string         `json:"kind"`
	Payload map[string]any `json:"payload"`
}

// EncodeFlightRow formats a FlightRow into canonical `<RowID>:<Kind>:<StableJSON>\n` wire syntax.
func EncodeFlightRow(row FlightRow) (string, error) {
	if row.RowID < 0 {
		return "", NewError("NEXOS_FLIGHT_ROW_INVALID", "Flight rowId must be non-negative.", http.StatusBadRequest, nil)
	}
	switch row.Kind {
	case "G", "M", "L", "H", "S", "E":
	default:
		return "", NewError("NEXOS_FLIGHT_KIND_INVALID", fmt.Sprintf("Unsupported Flight row kind '%s'.", row.Kind), http.StatusBadRequest, nil)
	}
	rawJSON, err := StableJSON(row.Payload)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%s:%s\n", row.RowID, row.Kind, rawJSON), nil
}

// EncodeFlightStream encodes a slice of FlightRows into a complete RSC Flight stream.
func EncodeFlightStream(rows []FlightRow) (string, error) {
	var b strings.Builder
	for _, row := range rows {
		line, err := EncodeFlightRow(row)
		if err != nil {
			return "", err
		}
		b.WriteString(line)
	}
	return b.String(), nil
}

// ParseFlightStream parses a `<RowID>:<Kind>:<JSON>\n` Flight stream back into structured FlightRows.
func ParseFlightStream(stream string) ([]FlightRow, error) {
	lines := strings.Split(strings.TrimSpace(stream), "\n")
	rows := make([]FlightRow, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		firstColon := strings.IndexByte(line, ':')
		if firstColon <= 0 {
			return nil, NewError("NEXOS_FLIGHT_PARSE_ERROR", "Missing rowId delimiter in Flight row.", http.StatusBadRequest, nil)
		}
		rest := line[firstColon+1:]
		secondColon := strings.IndexByte(rest, ':')
		if secondColon <= 0 {
			return nil, NewError("NEXOS_FLIGHT_PARSE_ERROR", "Missing kind delimiter in Flight row.", http.StatusBadRequest, nil)
		}
		rowID, err := strconv.Atoi(line[:firstColon])
		if err != nil || rowID < 0 {
			return nil, NewError("NEXOS_FLIGHT_PARSE_ERROR", "Invalid numeric rowId in Flight row.", http.StatusBadRequest, nil)
		}
		kind := rest[:secondColon]
		jsonStr := rest[secondColon+1:]
		var payload map[string]any
		if err := json.Unmarshal([]byte(jsonStr), &payload); err != nil {
			return nil, NewError("NEXOS_FLIGHT_PARSE_ERROR", "Invalid JSON payload in Flight row.", http.StatusBadRequest, nil)
		}
		rows = append(rows, FlightRow{
			RowID:   rowID,
			Kind:    kind,
			Payload: payload,
		})
	}
	return rows, nil
}

// RenderOutOfOrderSuspenseStream flushes the immediate HTML document shell (with `<div data-nexos-suspense="B1">`
// placeholders) and concurrently resolves all `SuspenseBoundarySpec` loaders in parallel goroutines, flushing
// `<template data-nexos-boundary="B1">` + swap script chunks out-of-order as each loader completes.
func (r *Renderer) RenderOutOfOrderSuspenseStream(
	ctx context.Context,
	w io.Writer,
	flusher http.Flusher,
	pathname string,
	query map[string]string,
	principal *Principal,
	nonce string,
) (*RenderDocumentResult, error) {
	release, err := r.streamGate.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	baseRes, err := r.RenderRoute(ctx, pathname, query, principal, nonce)
	if err != nil {
		return nil, err
	}
	route, _, _ := r.MatchRoute(pathname)
	r.mu.RLock()
	binding := r.bindings[route.ID]
	r.mu.RUnlock()

	// 1. Immediately flush the initial HTML shell
	if _, err := io.WriteString(w, baseRes.HTML); err != nil {
		return nil, err
	}
	if flusher != nil {
		flusher.Flush()
	}

	loaderDataMap := map[string]any{}
	if m, ok := baseRes.State.LoaderData.(map[string]any); ok {
		loaderDataMap = m
	}

	// 2. Launch all SuspenseBoundaries concurrently and flush out-of-order as each resolves
	if len(binding.SuspenseBoundaries) > 0 {
		type suspenseResult struct {
			id   string
			html string
			err  error
		}
		resCh := make(chan suspenseResult, len(binding.SuspenseBoundaries))
		var wg sync.WaitGroup

		for _, sb := range binding.SuspenseBoundaries {
			sb := sb
			wg.Add(1)
			go func() {
				defer wg.Done()
				bctx := &RenderContext{
					Context:    ctx,
					BuildID:    r.manifest.BuildID(),
					Route:      *route,
					Pathname:   baseRes.State.Pathname,
					Params:     baseRes.State.Params,
					Query:      query,
					LoaderData: loaderDataMap,
					Head:       baseRes.State.Head,
					Islands:    baseRes.State.Islands,
					Nonce:      nonce,
					Generation: baseRes.Generation,
				}
				if sb.Loader == nil {
					resCh <- suspenseResult{id: sb.ID, html: sb.FallbackHTML}
					return
				}
				resolvedHTML, lErr := sb.Loader(bctx)
				if lErr != nil {
					if sb.ErrorFallback != nil {
						resCh <- suspenseResult{id: sb.ID, html: sb.ErrorFallback(bctx, lErr)}
						return
					}
					resCh <- suspenseResult{id: sb.ID, err: lErr}
					return
				}
				resCh <- suspenseResult{id: sb.ID, html: resolvedHTML}
			}()
		}

		go func() {
			wg.Wait()
			close(resCh)
		}()

		totalBytes := 0
		for item := range resCh {
			if item.err != nil {
				return nil, item.err
			}
			if err := AssertNoSensitiveCanaries(item.html, r.sensitiveStrings, "suspense:"+item.id); err != nil {
				return nil, err
			}
			chunk := SuspenseResolvedChunkHTML(item.id, item.html, nonce)
			totalBytes += len(chunk)
			if totalBytes > r.limits.MaxStreamBytes {
				return nil, NewError("NEXOS_STREAM_BUDGET_EXCEEDED", "Out-of-order suspense stream exceeded byte budget.", http.StatusUnprocessableEntity, nil)
			}
			if _, wErr := io.WriteString(w, chunk); wErr != nil {
				return nil, wErr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}

	// 3. Also execute ordered StreamProducer if bound
	if binding.StreamProducer != nil {
		rctx := &RenderContext{
			Context:    ctx,
			BuildID:    r.manifest.BuildID(),
			Route:      *route,
			Pathname:   baseRes.State.Pathname,
			Params:     baseRes.State.Params,
			Query:      query,
			LoaderData: loaderDataMap,
			Head:       baseRes.State.Head,
			Islands:    baseRes.State.Islands,
			Nonce:      nonce,
			Generation: baseRes.Generation,
		}
		err := binding.StreamProducer(rctx, func(chunk StreamChunk) error {
			if err := AssertNoSensitiveCanaries(chunk.HTML, r.sensitiveStrings, "stream-chunk:"+chunk.ID); err != nil {
				return err
			}
			fragment := fmt.Sprintf(`<template data-nexos-stream-chunk="%s">%s</template>`, EscapeAttribute(chunk.ID), chunk.HTML)
			if _, wErr := io.WriteString(w, fragment); wErr != nil {
				return wErr
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	completeTag := fmt.Sprintf(`<script type="module" nonce="%s" id="nexos-stream-complete" src="/__nexos/build/%s/browser/stream-complete.mjs"></script>`, EscapeAttribute(nonce), EscapeAttribute(r.manifest.BuildID()))
	if _, err := io.WriteString(w, completeTag); err != nil {
		return nil, err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return baseRes, nil
}

// RenderFlightStream streams the RSC-style Flight wire protocol (`application/vnd.nexos.flight+x-ndjson`),
// flushing generation ("G"), client module refs ("M"), partial layout diff ("L"), and out-of-order
// resolved suspense boundaries ("S") over a single HTTP response.
func (r *Renderer) RenderFlightStream(
	ctx context.Context,
	w io.Writer,
	flusher http.Flusher,
	fromPath, toPath string,
	query map[string]string,
	principal *Principal,
	nonce string,
) (*LayoutDiffResult, error) {
	diff, err := r.RenderPartialNavigation(ctx, fromPath, toPath, query, principal, nonce)
	if err != nil {
		return nil, err
	}
	route, _, _ := r.MatchRoute(toPath)
	r.mu.RLock()
	binding := r.bindings[route.ID]
	r.mu.RUnlock()

	rowCounter := 0
	writeRow := func(kind string, payload map[string]any) error {
		line, encErr := EncodeFlightRow(FlightRow{
			RowID:   rowCounter,
			Kind:    kind,
			Payload: payload,
		})
		rowCounter++
		if encErr != nil {
			return encErr
		}
		if _, wErr := io.WriteString(w, line); wErr != nil {
			return wErr
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	// Row 0: Generation & state envelope metadata ("G")
	gen := r.recovery.Current()
	if err := writeRow("G", map[string]any{
		"buildId":   diff.BuildID,
		"runtimeId": gen.RuntimeID,
		"epoch":     gen.Epoch,
		"routeId":   diff.ToRouteID,
		"pathname":  diff.ToPath,
		"stateHash": diff.State.Hash,
	}); err != nil {
		return nil, err
	}

	// Client module / island rows ("M") for leaf islands
	for _, isl := range diff.LeafIslands {
		if err := writeRow("M", map[string]any{
			"id":         isl.ID,
			"module":     isl.Module,
			"exportName": isl.ExportName,
			"selector":   isl.Selector,
			"policy":     isl.Policy,
			"props":      isl.Props,
		}); err != nil {
			return nil, err
		}
	}

	// Layout diff & parallel slots row ("L")
	if err := writeRow("L", map[string]any{
		"fromPath":             diff.FromPath,
		"toPath":               diff.ToPath,
		"fromRouteId":          diff.FromRouteID,
		"toRouteId":            diff.ToRouteID,
		"preservedLayoutIds":   diff.PreservedLayoutIDs,
		"pivotLayoutId":        diff.PivotLayoutID,
		"targetOutletSelector": diff.TargetOutletSelector,
		"swappedLeafHtml":      diff.SwappedLeafHTML,
		"updatedSlots":         diff.UpdatedSlots,
		"preservedIslands":     diff.PreservedIslands,
		"headHtml":             diff.HeadHTML,
		"state":                diff.State,
	}); err != nil {
		return nil, err
	}

	// Out-of-order Suspense rows ("S")
	if len(binding.SuspenseBoundaries) > 0 {
		loaderDataMap := map[string]any{}
		if m, ok := diff.State.LoaderData.(map[string]any); ok {
			loaderDataMap = m
		}
		type flightSuspense struct {
			id         string
			html       string
			durationMs int64
			err        error
		}
		ch := make(chan flightSuspense, len(binding.SuspenseBoundaries))
		var wg sync.WaitGroup
		for _, sb := range binding.SuspenseBoundaries {
			sb := sb
			wg.Add(1)
			go func() {
				defer wg.Done()
				started := time.Now()
				bctx := &RenderContext{
					Context:    ctx,
					BuildID:    r.manifest.BuildID(),
					Route:      *route,
					Pathname:   diff.ToPath,
					Params:     diff.State.Params,
					Query:      query,
					LoaderData: loaderDataMap,
					Head:       diff.State.Head,
					Islands:    diff.State.Islands,
					Nonce:      nonce,
					Generation: gen,
				}
				if sb.Loader == nil {
					ch <- flightSuspense{id: sb.ID, html: sb.FallbackHTML, durationMs: time.Since(started).Milliseconds()}
					return
				}
				htmlStr, lErr := sb.Loader(bctx)
				if lErr != nil && sb.ErrorFallback != nil {
					htmlStr = sb.ErrorFallback(bctx, lErr)
					lErr = nil
				}
				ch <- flightSuspense{
					id:         sb.ID,
					html:       htmlStr,
					durationMs: time.Since(started).Milliseconds(),
					err:        lErr,
				}
			}()
		}
		go func() {
			wg.Wait()
			close(ch)
		}()

		for item := range ch {
			if item.err != nil {
				_ = writeRow("E", map[string]any{
					"boundaryId": item.id,
					"code":       ErrorCode(item.err, "NEXOS_SUSPENSE_FAILED"),
					"message":    item.err.Error(),
				})
				continue
			}
			if err := AssertNoSensitiveCanaries(item.html, r.sensitiveStrings, "flight-suspense:"+item.id); err != nil {
				return nil, err
			}
			if err := writeRow("S", map[string]any{
				"boundaryId": item.id,
				"html":       item.html,
				"durationMs": item.durationMs,
			}); err != nil {
				return nil, err
			}
		}
	}

	return diff, nil
}
