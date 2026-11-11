package live

import (
	"strings"
	"testing"
)

func TestHeliosphereV12SankeyConservationFlowSVGAndA11y(t *testing.T) {
	fig := string(RenderSankeySVG(SankeySpec{
		ID:          "helio-sankey-test",
		Title:       "Heliosphere Conservation Flow",
		Description: "Multi-stage sovereign packet conservation across ingress, solver, and storage",
		Width:       440,
		Height:      210,
		Palette:     "ocean",
		Unit:        "Gbps",
		AutoLayer:   true,
		ShowLegend:  true,
		Nodes: []SankeyNode{
			{ID: "ingress-us", Label: "US Ingress"},
			{ID: "ingress-eu", Label: "EU Ingress"},
			{ID: "core-router", Label: "Core Mesh"},
			{ID: "wal-sink", Label: "Durable WAL"},
			{ID: "edge-cache", Label: "Edge Cache"},
		},
		Links: []SankeyLink{
			{Source: "ingress-us", Target: "core-router", Value: 64.0},
			{Source: "ingress-eu", Target: "core-router", Value: 36.0},
			{Source: "core-router", Target: "wal-sink", Value: 58.0},
			{Source: "core-router", Target: "edge-cache", Value: 42.0},
		},
	}))

	for _, want := range []string{
		`<figure id="helio-sankey-test-figure"`,
		`<svg id="helio-sankey-test" role="img" aria-labelledby="helio-sankey-test-title helio-sankey-test-desc"`,
		`data-live-chart="sankey-flow"`,
		`data-sankey-nodes="5"`,
		`data-sankey-links="4"`,
		`stroke-dasharray="5,2"`,
		`<figcaption id="helio-sankey-test-figcaption"`,
		`<table class="live-sr-only">`,
		`<th scope="col">Source Stage</th>`,
		`3 stages · 4 conservation ribbons`,
	} {
		if !strings.Contains(fig, want) {
			t.Fatalf("expected Sankey figure HTML to contain %q, got:\n%s", want, fig)
		}
	}

	audit := AuditComponentHTML("comp-sankey", "sankey-demo", fig)
	if !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on RenderSankeySVG, got %+v", audit)
	}
}

func TestHeliosphereV12InspectorPopoverDialogAndAnchorRules(t *testing.T) {
	popHTML := string(RenderInspectorPopoverHTML(InspectorPopoverSpec{
		ID:           "helio-node-inspector",
		TriggerLabel: "Inspect Quorum Shard",
		Title:        "Shard Telemetry Inspector",
		Subtitle:     "Non-modal top-layer inspector; background page stays interactive.",
		Mode:         "auto",
		Fields: []InspectorPopoverField{
			{Label: "Raft Term", Value: "42"},
			{Label: "Commit Lag", Value: "0.38 ms"},
		},
		Actions: []InspectorPopoverAction{
			{ID: "compact-wal", Label: "Compact WAL", Action: "CompactShardWAL"},
		},
	}))

	for _, want := range []string{
		`<button type="button" popovertarget="helio-node-inspector"`,
		`<dialog id="helio-node-inspector" popover="auto" class="live-inspector-popover"`,
		`aria-labelledby="helio-node-inspector-title"`,
		`popovertargetaction="hide"`,
		`live:click="CompactShardWAL"`,
	} {
		if !strings.Contains(popHTML, want) {
			t.Fatalf("expected InspectorPopover HTML to contain %q, got:\n%s", want, popHTML)
		}
	}

	// Must NOT combine popovertarget and commandfor, must NOT set aria-haspopup, and must NOT add redundant role="dialog"/aria-modal
	for _, forbidden := range []string{
		`commandfor=`,
		`aria-haspopup=`,
		`role="dialog"`,
		`aria-modal=`,
	} {
		if strings.Contains(popHTML, forbidden) {
			t.Fatalf("expected InspectorPopover HTML to omit %q, got:\n%s", forbidden, popHTML)
		}
	}

	audit := AuditComponentHTML("comp-popover", "popover-demo", popHTML)
	if !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on RenderInspectorPopoverHTML, got %+v", audit)
	}
}

func TestHeliosphereV12WorkbenchTabsUntilFoundAndClientHooks(t *testing.T) {
	wt := NewWorkbenchTabs(WorkbenchTabsSpec{
		ID:             "helio-workbench",
		Label:          "Heliosphere Telemetry Views",
		SelectedID:     "flow",
		ActivationMode: "auto",
		Tabs: []WorkbenchTabSpec{
			{ID: "flow", Label: "Conservation Flow", Badge: "LIVE", Content: `<p>Active Sankey view</p>`},
			{ID: "topology", Label: "Planar Topology", Badge: "O(V)", Content: `<p>Searchable hidden topology details</p>`},
			{ID: "spectra", Label: "SDP Eigen-Cone", Badge: "PSD", Content: `<p>Semidefinite dual slack summary</p>`},
		},
	})

	initial := string(wt.RenderWorkbenchTabsHTML("SelectWorkbenchTab"))
	for _, want := range []string{
		`role="tablist" focusgroup="tablist nomemory" aria-label="Heliosphere Telemetry Views"`,
		`id="helio-workbench-tab-flow"`,
		`aria-selected="true" tabindex="0" focusgroupstart`,
		`id="helio-workbench-panel-flow" class="live-tabpanel" data-live-tabpanel="flow" aria-labelledby="helio-workbench-tab-flow" tabindex="0"`,
		`hidden="until-found"`,
		`<div class="live-tabpanel-inner">`,
	} {
		if !strings.Contains(initial, want) {
			t.Fatalf("expected WorkbenchTabs HTML to contain %q, got:\n%s", want, initial)
		}
	}

	// Must NOT emit unused aria-controls on [role="tab"]
	if strings.Contains(initial, `aria-controls=`) {
		t.Fatalf("expected [role=\"tab\"] to omit aria-controls, got:\n%s", initial)
	}
	if got := strings.Count(initial, `hidden="until-found"`); got != 2 {
		t.Fatalf("expected 2 inactive panels with hidden=\"until-found\", got %d", got)
	}

	if !wt.SelectTab("spectra") || wt.ActiveTabID() != "spectra" {
		t.Fatalf("expected SelectTab(spectra) to succeed")
	}
	switched := string(wt.RenderWorkbenchTabsHTML("SelectWorkbenchTab"))
	if !strings.Contains(switched, `data-live-tab-id="spectra" data-live-panel-id="helio-workbench-panel-spectra" aria-selected="true" tabindex="0" focusgroupstart`) {
		t.Fatalf("expected spectra tab to become active with focusgroupstart, got:\n%s", switched)
	}

	audit := AuditComponentHTML("comp-tabs", "tabs-demo", switched)
	if !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on RenderWorkbenchTabsHTML, got %+v", audit)
	}

	// Verify ClientCSS & ClientJS carry Heliosphere v1.2 platform rules
	for _, cssWant := range []string{
		`@property --live-tab-fade-start`,
		`dialog.live-inspector-popover:is(:popover-open, .\:popover-open)`,
		`@supports (position-area: block-end)`,
		`position-try-fallbacks: flip-block, flip-inline, flip-block flip-inline`,
		`interpolate-size: allow-keywords`,
		`.live-tabpanel-inner`,
	} {
		if !strings.Contains(ClientCSS, cssWant) {
			t.Fatalf("expected ClientCSS to contain %q", cssWant)
		}
	}
	for _, jsWant := range []string{
		`Object.hasOwn(HTMLElement.prototype, "popover")`,
		`Object.hasOwn(HTMLElement.prototype, "focusGroup")`,
		`beforematch`,
		`activateWorkbenchTab`,
		`until-found`,
	} {
		if !strings.Contains(ClientJS, jsWant) {
			t.Fatalf("expected ClientJS to contain %q", jsWant)
		}
	}
}
