package live

import (
	"math"
	"strings"
	"testing"
)

func TestMagnetosphereV11ContourSVGMarchingSquaresAndA11y(t *testing.T) {
	// Construct a 9x9 analytical paraboloid + saddle ridge scalar field
	rows, cols := 9, 9
	grid := make([][]float64, rows)
	for r := 0; r < rows; r++ {
		grid[r] = make([]float64, cols)
		y := -1.0 + 2.0*float64(r)/float64(rows-1)
		for c := 0; c < cols; c++ {
			x := -1.0 + 2.0*float64(c)/float64(cols-1)
			grid[r][c] = math.Exp(-(x*x + y*y)) + 0.25*x*y
		}
	}

	svg := string(RenderContourSVG(ContourSpec{
		ID:           "mag-contour-test",
		Title:        "Magnetosphere Scalar Potential Isolines",
		Description:  "2D Marching-Squares contour plot of scalar field potential",
		Width:        360,
		Height:       190,
		Palette:      "plasma",
		Grid:         grid,
		NumLevels:    5,
		ShowGridFill: true,
		ShowLegend:   true,
	}))

	for _, want := range []string{
		`id="mag-contour-test"`,
		`role="img"`,
		`aria-labelledby="mag-contour-test-title mag-contour-test-desc"`,
		`data-live-chart="contour-isoline"`,
		`data-contour-levels="5"`,
		`stroke-dasharray="6,2"`,
		`<path d="M`,
		`5 isolines`,
	} {
		if !strings.Contains(svg, want) {
			t.Fatalf("expected contour SVG to contain %q, got:\n%s", want, svg)
		}
	}

	// Verify saddle-case disambiguation (cases 5 and 10) produces 2 disjoint segments per cell
	saddleGrid := [][]float64{
		{1.0, 0.0},
		{0.0, 1.0},
	}
	saddleSegs := marchSquaresGrid(2, 2, func(r, c int) float64 { return saddleGrid[r][c] }, 0.4, 0, 0, 10, 10)
	if len(saddleSegs) != 2 {
		t.Fatalf("expected 2 disambiguated saddle segments, got %d", len(saddleSegs))
	}

	audit := AuditComponentHTML("comp-contour", "contour-demo", svg)
	if !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on RenderContourSVG, got %+v", audit)
	}
}

func TestMagnetosphereV11TreeGridInspector2DRovingTabindex(t *testing.T) {
	tg := NewTreeGridInspector(TreeGridSpec{
		ID:      "mag-treegrid",
		Caption: "Sovereign Solver Convergence Hierarchy",
		Columns: []TreeGridColumn{
			{Key: "subsystem", Label: "Subsystem"},
			{Key: "residual", Label: "Residual Norm", Align: "end"},
			{Key: "verdict", Label: "Certificate", Align: "center"},
		},
		Rows: []TreeGridRowSpec{
			{
				ID:       "outer-newton",
				Cells:    []string{"Quasi-Newton Outer Loop", "1.42e-13", "VERIFIED"},
				Badge:    "SUPERLINEAR",
				Expanded: true,
				Children: []TreeGridRowSpec{
					{
						ID:       "inner-krylov",
						Cells:    []string{"Krylov Subspace Step", "3.10e-14", "EXACT"},
						Expanded: false,
						Children: []TreeGridRowSpec{
							{ID: "precond-ilu", Cells: []string{"ILU(0) Preconditioner", "0.00e+00", "READY"}},
						},
					},
				},
			},
		},
	})

	htmlInitial := string(tg.RenderTreeGridHTML("SelectTreeGridCell", "ToggleTreeGridRow"))
	for _, want := range []string{
		`role="region"`,
		`role="treegrid"`,
		`<caption id="mag-treegrid-caption"`,
		`scope="col" role="columnheader"`,
		`scope="row" role="rowheader"`,
		`role="gridcell"`,
		`data-label="Residual Norm"`,
	} {
		if !strings.Contains(htmlInitial, want) {
			t.Fatalf("expected TreeGrid HTML to contain %q, got:\n%s", want, htmlInitial)
		}
	}

	// Collapsed grandchild row must not be rendered into visible DOM
	if strings.Contains(htmlInitial, "precond-ilu") {
		t.Fatalf("expected collapsed child row precond-ilu to be omitted while inner-krylov is collapsed")
	}

	// Exactly two tabindex="0" attributes: 1 on the scrollable region wrapper + 1 active roving cell
	if got := strings.Count(htmlInitial, `tabindex="0"`); got != 2 {
		t.Fatalf("expected exactly 2 tabindex=\"0\" (region + 1 active roving cell), got %d in:\n%s", got, htmlInitial)
	}

	// Select cell (inner-krylov, col 2) and expand inner-krylov
	if !tg.SelectCell("inner-krylov", 2) {
		t.Fatalf("expected SelectCell(inner-krylov, 2) to succeed")
	}
	exp, ok := tg.ToggleExpand("inner-krylov")
	if !ok || !exp {
		t.Fatalf("expected ToggleExpand(inner-krylov) -> (true, true), got (%v, %v)", exp, ok)
	}
	htmlExpanded := string(tg.RenderTreeGridHTML("SelectTreeGridCell", "ToggleTreeGridRow"))
	if !strings.Contains(htmlExpanded, "precond-ilu") {
		t.Fatalf("expected expanded child row precond-ilu to appear after ToggleExpand")
	}
	if got := strings.Count(htmlExpanded, `tabindex="0"`); got != 2 {
		t.Fatalf("expected single active roving cell tabindex=\"0\" after expansion, got %d", got)
	}

	audit := AuditComponentHTML("comp-treegrid", "treegrid-demo", htmlExpanded)
	if !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on RenderTreeGridHTML, got %+v", audit)
	}
}

func TestMagnetosphereV11NativeCommandDialogAndClientRuntime(t *testing.T) {
	dlgHTML := string(RenderCommandDialogHTML(CommandDialogSpec{
		ID:            "mag-cmd-palette",
		TriggerLabel:  "Command Palette (⌘K)",
		Title:         "Magnetosphere Flight Actions",
		Description:   "Run verified control-plane operations.",
		FilterLabel:   "Search flight commands",
		FilterAction:  "FilterCommands",
		ExecuteAction: "RunCommand",
		Items: []CommandPaletteItem{
			{ID: "rebalance-mesh", Label: "Rebalance Quorum Shards", Shortcut: "Alt+R", Description: "Trigger zero-downtime Raft rebalance"},
			{ID: "snapshot-export", Label: "Export Signed Snapshot", Shortcut: "Alt+S", Description: "Download deterministic state archive"},
		},
	}))

	for _, want := range []string{
		`command="show-modal"`,
		`commandfor="mag-cmd-palette"`,
		`<dialog id="mag-cmd-palette" class="live-dialog" closedby="any" aria-labelledby="mag-cmd-palette-title"`,
		`<label for="mag-cmd-palette-filter"`,
		`method="dialog"`,
		`command="close"`,
	} {
		if !strings.Contains(dlgHTML, want) {
			t.Fatalf("expected CommandDialog HTML to contain %q, got:\n%s", want, dlgHTML)
		}
	}

	// Native <dialog> must NOT carry redundant role="dialog" or aria-modal
	if strings.Contains(dlgHTML, `role="dialog"`) || strings.Contains(dlgHTML, `aria-modal=`) {
		t.Fatalf("expected native <dialog> to omit redundant role=\"dialog\" and aria-modal, got:\n%s", dlgHTML)
	}

	audit := AuditComponentHTML("comp-cmd-dlg", "cmd-dialog-demo", dlgHTML)
	if !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on RenderCommandDialogHTML, got %+v", audit)
	}

	// Verify ClientCSS & ClientJS carry Magnetosphere v1.1 platform enhancements
	for _, cssWant := range []string{
		`dialog.live-dialog[open]`,
		`dialog.live-dialog:modal`,
		`overscroll-behavior: contain`,
		`.live-treegrid-wrapper`,
	} {
		if !strings.Contains(ClientCSS, cssWant) {
			t.Fatalf("expected ClientCSS to contain %q", cssWant)
		}
	}
	for _, jsWant := range []string{
		`commandForElement`,
		`isOutsideDialogBounds`,
		`dialog.returnValue = ""`,
		`data-live-treegrid-cell`,
		`getBoundingClientRect`,
	} {
		if !strings.Contains(ClientJS, jsWant) {
			t.Fatalf("expected ClientJS to contain %q", jsWant)
		}
	}
}
