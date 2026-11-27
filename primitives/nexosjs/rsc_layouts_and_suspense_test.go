package nexosjs

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNexosNestedLayoutsParallelSlotsOutOfOrderSuspenseAndFlightWire(t *testing.T) {
	plan, err := NewApplicationCompiler(CompilerOptions{
		Name: "enterprise-nexos-v2",
		Routes: []RouteSpec{
			{
				ID:         "project-settings",
				Path:       "/projects/:id/settings",
				RenderMode: RenderModeServer,
				Islands: []IslandSpec{
					{
						ID:         "project-nav-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountNav",
						Selector:   `[data-nexos-island="project-nav-island"]`,
						Policy:     HydrationImmediate,
					},
					{
						ID:         "settings-form-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountSettings",
						Selector:   `[data-nexos-island="settings-form-island"]`,
						Policy:     HydrationImmediate,
					},
				},
			},
			{
				ID:         "project-metrics",
				Path:       "/projects/:id/metrics",
				RenderMode: RenderModeStream,
				Islands: []IslandSpec{
					{
						ID:         "project-nav-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountNav",
						Selector:   `[data-nexos-island="project-nav-island"]`,
						Policy:     HydrationImmediate,
					},
					{
						ID:         "metrics-chart-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountChart",
						Selector:   `[data-nexos-island="metrics-chart-island"]`,
						Policy:     HydrationVisible,
					},
				},
			},
		},
	}).Compile()
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}

	srv, err := NewServer(ServerOptions{
		Manifest: &plan.Manifest,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	sharedLayouts := []LayoutRuntimeBinding{
		{
			ID:             "root",
			SegmentKey:     "root",
			OutletSelector: `[data-nexos-layout-outlet="root"]`,
			Render: func(ctx *RenderContext, childHTML string) (string, error) {
				return fmt.Sprintf(`<div data-nexos-layout="root"><div data-nexos-layout-outlet="root">%s</div></div>`, childHTML), nil
			},
		},
		{
			ID:             "project-shell",
			SegmentKey:     "projects/:id",
			OutletSelector: `[data-nexos-layout-outlet="project-shell"]`,
			Islands: []IslandSpec{
				{
					ID:         "project-nav-island",
					Module:     "/__nexos/runtime/index.js",
					ExportName: "mountNav",
					Selector:   `[data-nexos-island="project-nav-island"]`,
					Policy:     HydrationImmediate,
				},
			},
			Render: func(ctx *RenderContext, childHTML string) (string, error) {
				return fmt.Sprintf(
					`<section data-nexos-layout="project-shell" data-project-id="%s">`+
						`<nav data-nexos-island="project-nav-island">Project %s Nav</nav>`+
						`<aside data-nexos-slot="@sidebar"></aside>`+
						`<aside data-nexos-slot="@inspector"></aside>`+
						`<div data-nexos-layout-outlet="project-shell">%s</div>`+
						`</section>`,
					EscapeAttribute(ctx.Params["id"]),
					EscapeHTML(ctx.Params["id"]),
					childHTML,
				), nil
			},
		},
	}

	srv.BindRoute("project-settings", RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *LoaderContext) (map[string]any, error) {
			return map[string]any{"projectId": ctx.Params["id"], "tab": "settings"}, nil
		},
		RenderPage: func(ctx *RenderContext) (string, error) {
			return fmt.Sprintf(`<article data-page="settings" data-project="%s"><form data-nexos-island="settings-form-island">Settings Form</form></article>`, EscapeAttribute(ctx.Params["id"])), nil
		},
		ParallelSlots: map[string]PageRendererFunc{
			"@sidebar": func(ctx *RenderContext) (string, error) {
				return `<ul data-slot-active="settings"><li>General</li><li>Security</li></ul>`, nil
			},
			"@inspector": func(ctx *RenderContext) (string, error) {
				return `<div data-inspector="settings">Audit Trail Active</div>`, nil
			},
		},
	})

	srv.BindRoute("project-metrics", RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *LoaderContext) (map[string]any, error) {
			return map[string]any{"projectId": ctx.Params["id"], "tab": "metrics"}, nil
		},
		RenderPage: func(ctx *RenderContext) (string, error) {
			b1 := SuspensePlaceholderHTML("B1", `<span>Loading slow P99 histogram...</span>`)
			b2 := SuspensePlaceholderHTML("B2", `<span>Loading fast live QPS...</span>`)
			return fmt.Sprintf(
				`<article data-page="metrics" data-project="%s"><div data-nexos-island="metrics-chart-island">Chart</div>%s%s</article>`,
				EscapeAttribute(ctx.Params["id"]), b1, b2,
			), nil
		},
		ParallelSlots: map[string]PageRendererFunc{
			"@sidebar": func(ctx *RenderContext) (string, error) {
				return `<ul data-slot-active="metrics"><li>Throughput</li><li>Latency</li></ul>`, nil
			},
			"@inspector": func(ctx *RenderContext) (string, error) {
				return `<div data-inspector="metrics">SLO Budget: 99.99%</div>`, nil
			},
		},
		SuspenseBoundaries: []SuspenseBoundarySpec{
			{
				ID:           "B1",
				FallbackHTML: `<span>Loading slow P99 histogram...</span>`,
				Loader: func(ctx *RenderContext) (string, error) {
					time.Sleep(35 * time.Millisecond)
					return `<div data-resolved="B1">P99 Latency: 1.4ms</div>`, nil
				},
			},
			{
				ID:           "B2",
				FallbackHTML: `<span>Loading fast live QPS...</span>`,
				Loader: func(ctx *RenderContext) (string, error) {
					time.Sleep(5 * time.Millisecond)
					return `<div data-resolved="B2">Live QPS: 148,200/s</div>`, nil
				},
			},
		},
	})

	gen := srv.Recovery().Current()

	// 1. Partial Layout Diff between /projects/1/settings -> /projects/1/metrics
	// Should preserve ["root", "project-shell"] and "project-nav-island", swapping only leaf into [data-nexos-layout-outlet="project-shell"]
	diffReq := httptest.NewRequest(http.MethodGet, "/projects/1/metrics", nil)
	diffReq.Header.Set("Accept", MimeNexosLayoutDiff)
	diffReq.Header.Set(HeaderNexosFromPath, "/projects/1/settings")
	diffReq.Header.Set(HeaderNexosBuild, gen.BuildID)
	diffReq.Header.Set(HeaderNexosRuntime, gen.RuntimeID)
	diffReq.Header.Set(HeaderNexosEpoch, gen.Epoch)
	diffRec := httptest.NewRecorder()
	srv.ServeHTTP(diffRec, diffReq)
	if diffRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on layout diff, got %d: %s", diffRec.Code, diffRec.Body.String())
	}

	diff, err := srv.Renderer().RenderPartialNavigation(diffReq.Context(), "/projects/1/settings", "/projects/1/metrics", nil, nil, "nonce-test")
	if err != nil {
		t.Fatalf("RenderPartialNavigation failed: %v", err)
	}
	if diff.PivotLayoutID != "project-shell" {
		t.Fatalf("expected PivotLayoutID=project-shell, got %q", diff.PivotLayoutID)
	}
	if len(diff.PreservedLayoutIDs) != 2 || diff.PreservedLayoutIDs[0] != "root" || diff.PreservedLayoutIDs[1] != "project-shell" {
		t.Fatalf("unexpected PreservedLayoutIDs: %+v", diff.PreservedLayoutIDs)
	}
	if len(diff.PreservedIslands) != 1 || diff.PreservedIslands[0] != "project-nav-island" {
		t.Fatalf("expected project-nav-island to be preserved, got %+v", diff.PreservedIslands)
	}
	if len(diff.LeafIslands) != 1 || diff.LeafIslands[0].ID != "metrics-chart-island" {
		t.Fatalf("expected only metrics-chart-island in LeafIslands, got %+v", diff.LeafIslands)
	}
	if strings.Contains(diff.SwappedLeafHTML, `data-nexos-layout="project-shell"`) {
		t.Fatalf("expected SwappedLeafHTML NOT to re-render preserved project-shell layout, got %s", diff.SwappedLeafHTML)
	}
	if !strings.Contains(diff.SwappedLeafHTML, `data-page="metrics"`) {
		t.Fatalf("expected SwappedLeafHTML to contain leaf metrics page, got %s", diff.SwappedLeafHTML)
	}
	if !strings.Contains(diff.UpdatedSlots["@sidebar"], `data-slot-active="metrics"`) || !strings.Contains(diff.UpdatedSlots["@inspector"], `SLO Budget: 99.99%`) {
		t.Fatalf("expected parallel slots @sidebar and @inspector to be rendered, got %+v", diff.UpdatedSlots)
	}

	// 2. Partial Layout Diff across different project IDs (/projects/1/settings -> /projects/2/metrics)
	// Should preserve only "root" because project-shell SegmentKey ("projects/1" vs "projects/2") changed!
	crossProjectDiff, err := srv.Renderer().RenderPartialNavigation(diffReq.Context(), "/projects/1/settings", "/projects/2/metrics", nil, nil, "nonce-test")
	if err != nil {
		t.Fatalf("cross-project RenderPartialNavigation failed: %v", err)
	}
	if crossProjectDiff.PivotLayoutID != "root" {
		t.Fatalf("expected cross-project PivotLayoutID=root, got %q", crossProjectDiff.PivotLayoutID)
	}
	if !strings.Contains(crossProjectDiff.SwappedLeafHTML, `data-project-id="2"`) {
		t.Fatalf("expected cross-project SwappedLeafHTML to re-render project-shell for project 2, got %s", crossProjectDiff.SwappedLeafHTML)
	}

	// 3. Out-of-Order Streaming Suspense Boundaries over HTML stream
	// B2 (5ms) must flush before B1 (35ms)!
	streamReq := httptest.NewRequest(http.MethodGet, "/projects/1/metrics", nil)
	streamRec := httptest.NewRecorder()
	srv.ServeHTTP(streamRec, streamReq)
	if streamRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on streaming route, got %d", streamRec.Code)
	}
	streamBody := streamRec.Body.String()
	idxShellB1 := strings.Index(streamBody, `data-nexos-suspense="B1"`)
	idxShellB2 := strings.Index(streamBody, `data-nexos-suspense="B2"`)
	idxTemplateB2 := strings.Index(streamBody, `<template data-nexos-boundary="B2">`)
	idxTemplateB1 := strings.Index(streamBody, `<template data-nexos-boundary="B1">`)
	if idxShellB1 < 0 || idxShellB2 < 0 || idxTemplateB1 < 0 || idxTemplateB2 < 0 {
		t.Fatalf("missing suspense shell or resolved template boundaries in stream body: %s", streamBody)
	}
	if !(idxShellB1 < idxTemplateB2 && idxTemplateB2 < idxTemplateB1) {
		t.Fatalf("expected out-of-order suspense B2 (5ms) to flush before B1 (35ms): shellB1=%d templateB2=%d templateB1=%d", idxShellB1, idxTemplateB2, idxTemplateB1)
	}

	// 4. RSC-Style Flight Wire Protocol (`application/vnd.nexos.flight+x-ndjson`)
	flightReq := httptest.NewRequest(http.MethodGet, "/projects/1/metrics", nil)
	flightReq.Header.Set("Accept", MimeNexosFlight)
	flightReq.Header.Set(HeaderNexosFromPath, "/projects/1/settings")
	flightReq.Header.Set(HeaderNexosBuild, gen.BuildID)
	flightReq.Header.Set(HeaderNexosRuntime, gen.RuntimeID)
	flightReq.Header.Set(HeaderNexosEpoch, gen.Epoch)
	flightRec := httptest.NewRecorder()
	srv.ServeHTTP(flightRec, flightReq)
	if flightRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on Flight stream, got %d: %s", flightRec.Code, flightRec.Body.String())
	}
	rows, err := ParseFlightStream(flightRec.Body.String())
	if err != nil {
		t.Fatalf("ParseFlightStream failed: %v", err)
	}
	if len(rows) < 5 {
		t.Fatalf("expected at least 5 Flight rows (G, M, L, S:B2, S:B1), got %d: %+v", len(rows), rows)
	}
	if rows[0].Kind != "G" {
		t.Fatalf("expected row 0 to be G, got %s", rows[0].Kind)
	}
	var suspenseOrder []string
	hasLayoutRow := false
	for _, r := range rows {
		if r.Kind == "L" && r.Payload["pivotLayoutId"] == "project-shell" {
			hasLayoutRow = true
		}
		if r.Kind == "S" {
			if bid, ok := r.Payload["boundaryId"].(string); ok {
				suspenseOrder = append(suspenseOrder, bid)
			}
		}
	}
	if !hasLayoutRow {
		t.Fatalf("expected Flight stream to include L row with pivotLayoutId=project-shell")
	}
	if len(suspenseOrder) != 2 || suspenseOrder[0] != "B2" || suspenseOrder[1] != "B1" {
		t.Fatalf("expected Flight suspense rows in out-of-order [B2, B1], got %+v", suspenseOrder)
	}
}
