package live_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/live"
)

func TestExobaseFrontier1VectorFieldSVGAndA11y(t *testing.T) {
	svg := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "exo-vortex-quiver",
		Title:       "2D incompressible Biot-Savart velocity field",
		Description: "Rotational velocity vectors dual-encoded by shaft length and plasma palette",
		Width:       340,
		Height:      180,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors: []live.VectorSample{
			{Key: "q00", Label: "NW", X: -1, Y: 1, U: 1.0, V: 0.5},
			{Key: "q01", Label: "NE", X: 1, Y: 1, U: 0.5, V: -1.0},
			{Key: "q10", Label: "SW", X: -1, Y: -1, U: 0.5, V: 1.0},
			{Key: "q11", Label: "SE", X: 1, Y: -1, U: -1.0, V: -0.5},
		},
	}))

	for _, want := range []string{
		`role="img"`,
		`aria-labelledby="exo-vortex-quiver-title exo-vortex-quiver-desc"`,
		`data-live-chart="vector-field"`,
		`data-live-key="exo-vortex-quiver-q00"`,
		`data-live-key="exo-vortex-quiver-vleg-0"`,
		`<polygon points=`,
	} {
		if !strings.Contains(svg, want) {
			t.Fatalf("expected vector field SVG to contain %q, got:\n%s", want, svg)
		}
	}

	audit := live.AuditComponentHTML("exo-vf-1", "VectorFieldCard", `<section aria-label="Vector Field">`+svg+`</section>`)
	if !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on vector field SVG, got %+v", audit)
	}
}

func TestExobaseFrontier2WAIARIATreeDAGInspectorAndRovingTabindex(t *testing.T) {
	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "exo-arborescence-tree",
		Label: "Rooted Chu-Liu Spanning Arborescence and DAG Cross Edges",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "root-0",
				Label:    "Gateway r=0",
				Badge:    "root",
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{
						ID:       "node-1",
						Label:    "Relay v=1",
						Badge:    "cost=4.0",
						Expanded: true,
						Children: []live.TreeNodeSpec{
							{ID: "node-3", Label: "Edge Leaf v=3", Badge: "cost=2.0"},
						},
					},
					{
						ID:       "node-2",
						Label:    "Relay v=2",
						Badge:    "cost=3.0",
						Expanded: false,
						Children: []live.TreeNodeSpec{
							{ID: "node-4", Label: "Collapsed Leaf v=4", Badge: "cost=5.0"},
						},
					},
				},
			},
		},
		CrossEdges: []live.DAGEdgeSpec{
			{From: "v=3", To: "v=2", Label: "zero-slack cycle chord"},
		},
	})

	html1 := string(tree.RenderTreeInspectorHTML("SelectArbNode", "ToggleArbNode"))
	if count := strings.Count(html1, `tabindex="0"`); count != 1 {
		t.Fatalf("roving tabindex requires exactly 1 tabindex=\"0\" item, got %d in:\n%s", count, html1)
	}
	for _, want := range []string{
		`role="tree"`,
		`role="treeitem"`,
		`role="group"`,
		`aria-expanded="true"`,
		`aria-expanded="false"`,
		`role="list" aria-label="DAG cross and back edges"`,
		`v=3 → v=2 (zero-slack cycle chord)`,
	} {
		if !strings.Contains(html1, want) {
			t.Fatalf("expected tree inspector HTML to contain %q, got:\n%s", want, html1)
		}
	}

	// Concurrent ToggleExpand + Select + Render under -race
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(k int) {
			defer wg.Done()
			if k%2 == 0 {
				tree.ToggleExpand("node-2")
			} else {
				tree.Select("node-3")
			}
			_ = tree.RenderTreeInspectorHTML("SelectArbNode", "ToggleArbNode")
		}(i)
	}
	wg.Wait()

	if !tree.Select("node-3") {
		t.Fatalf("expected Select(node-3) to succeed")
	}
	html2 := string(tree.RenderTreeInspectorHTML("SelectArbNode", "ToggleArbNode"))
	if count := strings.Count(html2, `tabindex="0"`); count != 1 {
		t.Fatalf("expected exactly 1 tabindex=\"0\" after Select(node-3), got %d", count)
	}
	if !strings.Contains(html2, `id="exo-arborescence-tree-item-node-3" role="treeitem" tabindex="0"`) {
		t.Fatalf("expected node-3 to hold roving tabindex=0, got:\n%s", html2)
	}

	audit := live.AuditComponentHTML("exo-tree-1", "TreeInspector", html2)
	if !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on tree inspector HTML, got %+v", audit)
	}
}

func TestExobaseFrontier3PresenceBarAndClientRuntimeHooks(t *testing.T) {
	eng, err := live.NewEngine(live.Config{
		Secret:   []byte("exobase-v10-presence-test-secret!"),
		Endpoint: "/_live",
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	eng.Cursors().Update("room:mission-1", live.CollaboratorCursor{
		ConnectionID:   "conn-alice",
		UserID:         "alice-chen",
		DisplayName:    "Alice Chen",
		Field:          "ltl_formula",
		SelectionStart: 2,
		SelectionEnd:   14,
		Typing:         true,
	})
	eng.Cursors().Update("room:mission-1", live.CollaboratorCursor{
		ConnectionID: "conn-bob",
		UserID:       "bob-kumar",
		DisplayName:  "Bob Kumar",
		Field:        "ldpc_girth",
		Typing:       false,
	})

	barHTML := string(eng.RenderRoomPresenceHTML("mission-presence", "room:mission-1", "Mission Control Collaborators"))
	for _, want := range []string{
		`aria-live="polite" aria-atomic="true"`,
		`Mission Control Collaborators: 2 online`,
		`role="list"`,
		`Alice Chen`,
		`ltl_formula[2:14] · typing`,
		`Bob Kumar`,
		`ldpc_girth · viewing`,
	} {
		if !strings.Contains(barHTML, want) {
			t.Fatalf("expected presence bar HTML to contain %q, got:\n%s", want, barHTML)
		}
	}

	audit := live.AuditComponentHTML("exo-pres-1", "PresenceBar", barHTML)
	if !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on presence bar HTML, got %+v", audit)
	}

	js := live.ClientJS
	for _, wantJS := range []string{
		`Exobase v1.0: WAI-ARIA Tree / DAG Inspector roving-tabindex navigation`,
		`checkVisibility`,
		`composedPath`,
		`scrollIntoView({ block: "nearest", inline: "nearest" })`,
	} {
		if !strings.Contains(js, wantJS) {
			t.Fatalf("expected ClientScript to contain %q", wantJS)
		}
	}
}
