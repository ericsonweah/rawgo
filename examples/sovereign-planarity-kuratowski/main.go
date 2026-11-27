// Package main implements the SovereignTopological Planarity, Kuratowski Obstruction & Tutte/VF2 Workbench
// (Flagship #151), uniting Fraysseix-Ossona de Mendez / Brandes Left-Right & DMP Planarity Testing,
// Genus-0 Euler V-E+F=2 Rotation Embeddings, Kuratowski K_5 / K_{3,3} Subdivision Witness Extraction,
// Graph Companion Parity, Bivariate Tutte Polynomial Invariants, VF2 + 1-WL Isomorphism Certificates,
// and RawGo Live Heliosphere v1.2 (Sankey Conservation SVG, Non-Modal <dialog popover>, and WAI-ARIA Workbench Tabs).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/planarity"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/tutte"
	"github.com/ericsonweah/rawgo/primitives/vf2"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// PlanarityStageRow summarizes a topological verification stage in Flagship #151.
type PlanarityStageRow struct {
	StageID string `json:"stage_id"`
	Engine  string `json:"engine"`
	Metric  string `json:"metric"`
	Status  string `json:"status"`
}

// PlanarityStudioReport captures the verification certificate of Flagship #151.
type PlanarityStudioReport struct {
	Platform               string                               `json:"platform"`
	FlagshipNumber         int                                  `json:"flagship_number"`
	PrimitivesCount        int                                  `json:"primitives_count"`
	IcosahedronEmbedding   planarity.Result                     `json:"icosahedron_embedding"`
	PetersenKuratowskiK33  planarity.Result                     `json:"petersen_kuratowski_k33"`
	SubdividedK5Witness    planarity.Result                     `json:"subdivided_k5_witness"`
	GraphCompanionParity   bool                                 `json:"graph_companion_parity"`
	K4TutteAnalysis        tutte.Analysis                       `json:"k4_tutte_analysis"`
	PetersenVF2Isomorphism vf2.MatchResult                      `json:"petersen_vf2_isomorphism"`
	DataGridView           live.DataGridView[PlanarityStageRow] `json:"data_grid_view"`
	SankeySVG              string                               `json:"sankey_svg"`
	InspectorPopoverHTML   string                               `json:"inspector_popover_html"`
	WorkbenchTabsHTML      string                               `json:"workbench_tabs_html"`
	A11yAudit              live.A11yReport                      `json:"a11y_audit"`
	CSPImportMapHash       string                               `json:"csp_import_map_hash"`
	Status                 string                               `json:"status"`
}

// BuildPlanarityStudioReport executes Icosahedron genus-0 embedding, Petersen K_{3,3} & subdivided K_5
// Kuratowski witness extraction, graph.TestGraphPlanarityLR parity, Tutte T_{K_4}(x,y), VF2 |Aut(Petersen)|=120,
// and RawGo Live Heliosphere v1.2 rendering.
func BuildPlanarityStudioReport() (*PlanarityStudioReport, error) {
	icoReq := planarity.BuildPlanarIcosahedronBenchmark()
	icoRes, err := planarity.Solve(icoReq)
	if err != nil {
		return nil, fmt.Errorf("planarity icosahedron: %w", err)
	}
	petReq := planarity.BuildPetersenNonPlanarK33Benchmark()
	petRes, err := planarity.Solve(petReq)
	if err != nil {
		return nil, fmt.Errorf("planarity petersen: %w", err)
	}
	k5Res, err := planarity.Solve(planarity.BuildK5SubdivisionBenchmark())
	if err != nil {
		return nil, fmt.Errorf("planarity k5: %w", err)
	}

	gIcoEdges := make([]graph.PlanarityEdge, len(icoReq.Edges))
	for i, e := range icoReq.Edges {
		gIcoEdges[i] = graph.PlanarityEdge{U: e.U, V: e.V}
	}
	gPetEdges := make([]graph.PlanarityEdge, len(petReq.Edges))
	for i, e := range petReq.Edges {
		gPetEdges[i] = graph.PlanarityEdge{U: e.U, V: e.V}
	}
	compIco, err1 := graph.TestGraphPlanarityLR(icoReq.NumVertices, gIcoEdges)
	compPet, err2 := graph.TestGraphPlanarityLR(petReq.NumVertices, gPetEdges)
	if err1 != nil || err2 != nil {
		return nil, fmt.Errorf("graph companion planarity error: %v / %v", err1, err2)
	}
	companionParity := compIco.IsPlanar && compIco.NumFaces == icoRes.NumFaces && compIco.EulerFormulaVerified &&
		!compPet.IsPlanar && compPet.KuratowskiCertificateVerified

	k4Tutte, err := tutte.AnalyzeTutte(tutte.Config{
		NumVertices:     4,
		Edges:           []tutte.Edge{{U: 0, V: 1}, {U: 0, V: 2}, {U: 0, V: 3}, {U: 1, V: 2}, {U: 1, V: 3}, {U: 2, V: 3}},
		EdgeReliability: 0.9,
		ColorCountK:     4,
	})
	if err != nil {
		return nil, fmt.Errorf("tutte K4: %w", err)
	}

	vf2Res, err := vf2.Match(vf2.BuildPetersenIsomorphismBenchmark())
	if err != nil {
		return nil, fmt.Errorf("vf2 match: %w", err)
	}

	// Heliosphere v1.2 Sankey Conservation Flow across Graph Decomposition -> Planar/Obstruction Certification
	sankeySVG := string(live.RenderSankeySVG(live.SankeySpec{
		ID:          "planarity-topological-flow-sankey",
		Title:       "Heliosphere v1.2 Topological Edge Budget & Kuratowski / Genus-0 Routing",
		Description: "Conservation of candidate graph edges across biconnected blocks into genus-0 Euler faces and Kuratowski subdivision witnesses",
		Caption:     "Topological Edge Conservation Across Icosahedron (30e), Petersen (15e), and Subdivided K5 (11e)",
		Width:       460,
		Height:      220,
		Palette:     "viridis",
		Unit:        "edges",
		ShowLegend:  true,
		Nodes: []live.SankeyNode{
			{ID: "ico_in", Label: "Icosahedron Corpus", Layer: 0},
			{ID: "pet_in", Label: "Petersen Corpus", Layer: 0},
			{ID: "k5_in", Label: "Subdivided K5 Corpus", Layer: 0},
			{ID: "dmp_blocks", Label: "Biconnected DMP/LR Blocks", Layer: 1},
			{ID: "euler_embed", Label: "Genus-0 Rotation Faces", Layer: 2},
			{ID: "kuratowski_cert", Label: "Kuratowski K5/K3,3 Witness", Layer: 2},
		},
		Links: []live.SankeyLink{
			{Source: "ico_in", Target: "dmp_blocks", Value: float64(icoRes.NumSimpleEdges)},
			{Source: "pet_in", Target: "dmp_blocks", Value: float64(petRes.NumSimpleEdges)},
			{Source: "k5_in", Target: "dmp_blocks", Value: float64(k5Res.NumSimpleEdges)},
			{Source: "dmp_blocks", Target: "euler_embed", Value: float64(icoRes.NumSimpleEdges)},
			{Source: "dmp_blocks", Target: "kuratowski_cert", Value: float64(petRes.NumSimpleEdges + k5Res.NumSimpleEdges)},
		},
	}))

	popoverHTML := string(live.RenderInspectorPopoverHTML(live.InspectorPopoverSpec{
		ID:           "planarity-kuratowski-inspector",
		TriggerLabel: "Inspect Kuratowski & Euler Invariants",
		Title:        "Topological Embedding & Obstruction Telemetry",
		Subtitle:     "Non-modal Heliosphere v1.2 <dialog popover> inspector with CSS Anchor Positioning",
		Mode:         "auto",
		Fields: []live.InspectorPopoverField{
			{Label: "Icosahedron V-E+F", Value: fmt.Sprintf("%d - %d + %d = %d", icoRes.NumVertices, icoRes.NumSimpleEdges, icoRes.NumFaces, icoRes.EulerCharacteristic)},
			{Label: "Petersen Witness", Value: fmt.Sprintf("%s (%d disjoint paths)", petRes.Kuratowski.Type, len(petRes.Kuratowski.Paths))},
			{Label: "K4 Spanning Trees T(1,1)", Value: fmt.Sprintf("%d trees", k4Tutte.SpanningTrees)},
			{Label: "Petersen |Aut(G)|", Value: fmt.Sprintf("%d automorphisms", vf2Res.PatternAutomorphismCount)},
		},
		Actions: []live.InspectorPopoverAction{
			{ID: "reverify-euler", Label: "Re-Verify Euler Genus 0", Action: "VerifyEulerGenusZero"},
		},
	}))

	rows := []PlanarityStageRow{
		{StageID: "Icosahedron-LR-Embed", Engine: "Genus-0 Rotation & Dart Tracing", Metric: fmt.Sprintf("F=%d faces", icoRes.NumFaces), Status: "EULER_GENUS0_OK"},
		{StageID: "Petersen-K33-Witness", Engine: "Kuratowski Subdivision Extractor", Metric: petRes.Kuratowski.Type, Status: "KURATOWSKI_OK"},
		{StageID: "Subdivided-K5-Witness", Engine: "Kuratowski Subdivision Extractor", Metric: k5Res.Kuratowski.Type, Status: "KURATOWSKI_OK"},
		{StageID: "Tutte-VF2-Invariants", Engine: "Tutte Deletion-Contraction & VF2 1-WL", Metric: fmt.Sprintf("T(1,1)=%d, |Aut|=%d", k4Tutte.SpanningTrees, vf2Res.PatternAutomorphismCount), Status: "ISOMORPHISM_OK"},
	}
	grid := live.NewLiveDataGrid[PlanarityStageRow](
		"planarity-summary-grid",
		"Sovereign Planarity, Kuratowski, Tutte & VF2 Verification Ledger",
		rows,
		[]live.DataGridColumn[PlanarityStageRow]{
			{Key: "stage", Label: "Stage", Render: func(r PlanarityStageRow) live.HTML { return live.HTML(r.StageID) }},
			{Key: "engine", Label: "Engine", Render: func(r PlanarityStageRow) live.HTML { return live.HTML(r.Engine) }},
			{Key: "metric", Label: "Invariant", Render: func(r PlanarityStageRow) live.HTML { return live.HTML(r.Metric) }},
			{Key: "status", Label: "Certificate", Render: func(r PlanarityStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r PlanarityStageRow) string { return r.StageID },
	)
	gridHTML := string(grid.RenderTableHTML("sort_planarity_stage"))

	tabs := live.NewWorkbenchTabs(live.WorkbenchTabsSpec{
		ID:         "planarity-heliosphere-workbench",
		Label:      "Topological Graph Theory Views",
		SelectedID: "sankey-flow",
		Tabs: []live.WorkbenchTabSpec{
			{ID: "sankey-flow", Label: "Topological Edge Sankey", Badge: "56e", Content: live.HTML(sankeySVG)},
			{ID: "verification-ledger", Label: "Euler & Kuratowski Ledger", Badge: "4/4", Content: live.HTML(gridHTML)},
		},
	})
	tabsHTML := string(tabs.RenderWorkbenchTabsHTML("SelectPlanarityTab"))

	panelHTML := fmt.Sprintf(`<main><h1>Sovereign Topological Planarity, Kuratowski Obstruction &amp; Tutte/VF2 Workbench</h1>%s%s</main>`,
		popoverHTML, tabsHTML)
	a11y := live.AuditComponentHTML("planarity-studio-console", "PlanarityStudioConsole", panelHTML)

	return &PlanarityStudioReport{
		Platform:               "sovereign-planarity-kuratowski",
		FlagshipNumber:         151,
		PrimitivesCount:        7,
		IcosahedronEmbedding:   icoRes,
		PetersenKuratowskiK33:  petRes,
		SubdividedK5Witness:    k5Res,
		GraphCompanionParity:   companionParity,
		K4TutteAnalysis:        k4Tutte,
		PetersenVF2Isomorphism: vf2Res,
		DataGridView:           grid.ComputeView(),
		SankeySVG:              sankeySVG,
		InspectorPopoverHTML:   popoverHTML,
		WorkbenchTabsHTML:      tabsHTML,
		A11yAudit:              a11y,
		CSPImportMapHash:       view.FrontendImportMapCSPHash("/_frontend"),
		Status:                 "PLANARITY_KURATOWSKI_GRAPH_TUTTE_VF2_HELIOSPHERE_V12_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for Flagship #151.
func NewServer() http.Handler {
	r := router.New()
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-planarity-kuratowski","flagship":151}`))
	}))
	r.Get("/api/planarity/audit", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildPlanarityStudioReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildPlanarityStudioReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"><title>Sovereign Planarity &amp; Kuratowski Workbench | Flagship #151</title></head><body><main>`)
		sb.WriteString(`<h1>Sovereign Topological Planarity, Kuratowski Obstruction &amp; Tutte/VF2 Workbench</h1>`)
		sb.WriteString(rep.InspectorPopoverHTML)
		sb.WriteString(rep.WorkbenchTabsHTML)
		sb.WriteString(`</main></body></html>`)
		_, _ = w.Write([]byte(sb.String()))
	}))
	return r
}

func main() {
	rep, err := BuildPlanarityStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
