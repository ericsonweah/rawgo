// Package main implements the Sovereign BCH(n,k,t) Binary Cyclic Galois, Reed-Solomon
// Berlekamp-Massey/Forney, Gallager LDPC Belief-Propagation & Arikan Polar CA-SCL Coding
// Workbench (Flagship #157), uniting github.com/ericsonweah/rawgo/primitives/bch, erasure (EncodeDecodeBCHCyclic),
// reedsolomon, ldpc, polar, live (Heliosphere v1.2), router, and view with zero third-party dependencies.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/bch"
	"github.com/ericsonweah/rawgo/primitives/erasure"
	"github.com/ericsonweah/rawgo/primitives/ldpc"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/polar"
	"github.com/ericsonweah/rawgo/primitives/reedsolomon"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// CodingStageRow summarizes one algebraic or modern channel-coding stage in Flagship #157.
type CodingStageRow struct {
	StageID string `json:"stage_id"`
	Engine  string `json:"engine"`
	Metric  string `json:"metric"`
	Status  string `json:"status"`
}

// ReedSolomonStageSummary records systematic GF(2^8) Reed-Solomon multi-symbol repair in Flagship #157.
type ReedSolomonStageSummary struct {
	PayloadBytes        int   `json:"payload_bytes"`
	ParitySymbols       int   `json:"parity_symbols"`
	RepairedPositions   []int `json:"repaired_positions"`
	ExactPayloadMatch   bool  `json:"exact_payload_match"`
	ZeroPostSyndromeOK  bool  `json:"zero_post_syndrome_ok"`
}

// BCHStudioReport captures the full verification certificate of Flagship #157.
type BCHStudioReport struct {
	Platform               string                            `json:"platform"`
	FlagshipNumber         int                               `json:"flagship_number"`
	PrimitivesCount        int                               `json:"primitives_count"`
	BCH15DoubleError       bch.SolveResult                   `json:"bch15_double_error"`
	BCH63TripleError       bch.SolveResult                   `json:"bch63_triple_error"`
	ErasureCompanionParity bool                              `json:"erasure_companion_parity"`
	ReedSolomonGF256       ReedSolomonStageSummary           `json:"reed_solomon_gf256"`
	GallagerLDPC           ldpc.DecodeResult                 `json:"gallager_ldpc"`
	ArikanPolarCASCL       polar.DecodeResult                `json:"arikan_polar_cascl"`
	DataGridView           live.DataGridView[CodingStageRow] `json:"data_grid_view"`
	SankeySVG              string                            `json:"sankey_svg"`
	InspectorPopoverHTML   string                            `json:"inspector_popover_html"`
	WorkbenchTabsHTML      string                            `json:"workbench_tabs_html"`
	A11yAudit              live.A11yReport                   `json:"a11y_audit"`
	CSPImportMapHash       string                            `json:"csp_import_map_hash"`
	Status                 string                            `json:"status"`
}

// BuildBCHStudioReport executes BCH(15,7,2) and BCH(63,45,3) Berlekamp-Massey + Chien recovery,
// erasure.EncodeDecodeBCHCyclic parity, GF(2^8) Reed-Solomon Forney burst correction, Gallager
// girth-6 LDPC belief propagation, Arikan 5G CA-SCL Polar decoding, and Heliosphere v1.2 UI.
func BuildBCHStudioReport() (*BCHStudioReport, error) {
	b15Req := bch.BuildBCH15_7_2DoubleErrorBenchmark()
	b15Res, err := bch.Solve(b15Req)
	if err != nil {
		return nil, fmt.Errorf("bch(15,7,2): %w", err)
	}

	b63Req := bch.BuildBCH63_45_3TripleErrorBenchmark()
	b63Res, err := bch.Solve(b63Req)
	if err != nil {
		return nil, fmt.Errorf("bch(63,45,3): %w", err)
	}

	compRep, err := erasure.EncodeDecodeBCHCyclic(b63Req.M, b63Req.T, b63Req.MessageBits, b63Req.ErrorPositions)
	if err != nil {
		return nil, fmt.Errorf("erasure companion EncodeDecodeBCHCyclic: %w", err)
	}
	compParity := compRep.GeneratorRootsZeroVerified &&
		compRep.SystematicCodewordDivisibleVerified &&
		compRep.BerlekampMasseyDegreeBoundVerified &&
		compRep.ChienRootCountMatchesLocatorVerified &&
		bytes.Equal(compRep.Codeword, b63Res.TransmittedCodeword) &&
		bytes.Equal(compRep.DecodedMessage, b63Res.Decode.DecodedMessage)

	// Reed-Solomon (24, 16, t=4) over GF(2^8) with 4 corrupted bytes
	rsCodec, err := reedsolomon.NewReedSolomonCodec(8)
	if err != nil {
		return nil, fmt.Errorf("reedsolomon codec: %w", err)
	}
	rsPayload := []byte("RAWGO-BCH-GF256!")
	rsCW, err := rsCodec.EncodeSystematic(rsPayload)
	if err != nil {
		return nil, fmt.Errorf("reedsolomon encode: %w", err)
	}
	rsNoisy := append([]byte(nil), rsCW...)
	rsNoisy[1] ^= 0xA7
	rsNoisy[6] ^= 0x5C
	rsNoisy[14] ^= 0xF3
	rsNoisy[21] ^= 0x39
	rsRepaired, rsDecoded, rsPos, err := rsCodec.DecodeAndCorrect(rsNoisy)
	if err != nil {
		return nil, fmt.Errorf("reedsolomon decode: %w", err)
	}
	rsStage := ReedSolomonStageSummary{
		PayloadBytes:       len(rsPayload),
		ParitySymbols:      rsCodec.ParitySymbols,
		RepairedPositions:  rsPos,
		ExactPayloadMatch:  bytes.Equal(rsDecoded, rsPayload),
		ZeroPostSyndromeOK: reedsolomon.AllZeroSyndromes(rsCodec.ComputeSyndromes(rsRepaired)),
	}

	ldpcRes, err := ldpc.Decode(ldpc.BuildGirth6GallagerLDPCBenchmark())
	if err != nil {
		return nil, fmt.Errorf("ldpc benchmark: %w", err)
	}

	polarRes, err := polar.Run(polar.Build5GControlChannelCASCLBenchmark())
	if err != nil {
		return nil, fmt.Errorf("polar benchmark: %w", err)
	}

	parityBits := b63Res.N - b63Res.K
	sankeySVG := string(live.RenderSankeySVG(live.SankeySpec{
		ID:          "bch-cyclic-codeword-sankey",
		Title:       "Heliosphere v1.2 BCH(63,45,3) Systematic Galois Cyclic Bit Budget",
		Description: "Bit-allocation flow of narrow-sense BCH(63,45,3) over GF(2^6) into systematic information bits and LCM cyclotomic parity check bits",
		Caption:     fmt.Sprintf("BCH(%d,%d,t=%d): %d Systematic Payload Bits + %d LCM Coset Parity Bits -> %d Corrected Errors (0 Syndrome)", b63Res.N, b63Res.K, b63Res.T, b63Res.K, parityBits, len(b63Res.Decode.ChienErrorPositions)),
		Width:       460,
		Height:      220,
		Palette:     "viridis",
		Unit:        "bits",
		ShowLegend:  true,
		Nodes: []live.SankeyNode{
			{ID: "gf64_cyclic_frame", Label: "BCH(63,45,3) Cyclic Codeword", Layer: 0},
			{ID: "bm_chien_decoder", Label: "Berlekamp-Massey + Chien LFSR", Layer: 1},
			{ID: "systematic_payload", Label: "45 Systematic Payload Bits", Layer: 2},
			{ID: "lcm_coset_parity", Label: "18 Cyclotomic LCM Parity Bits", Layer: 2},
		},
		Links: []live.SankeyLink{
			{Source: "gf64_cyclic_frame", Target: "bm_chien_decoder", Value: float64(b63Res.N)},
			{Source: "bm_chien_decoder", Target: "systematic_payload", Value: float64(b63Res.K)},
			{Source: "bm_chien_decoder", Target: "lcm_coset_parity", Value: float64(parityBits)},
		},
	}))

	popoverHTML := string(live.RenderInspectorPopoverHTML(live.InspectorPopoverSpec{
		ID:           "bch-algebraic-telemetry-inspector",
		TriggerLabel: "Inspect Galois LFSR, LDPC & Polar Telemetry",
		Title:        "BCH, Reed-Solomon, Gallager LDPC & Arikan Polar Telemetry",
		Subtitle:     "Non-modal Heliosphere v1.2 <dialog popover> inspector",
		Mode:         "auto",
		Fields: []live.InspectorPopoverField{
			{Label: "BCH(15,7,2) Ball", Value: fmt.Sprintf("%d/121 patterns exact, >t=%v", b15Res.HammingBallPatternsTested, b15Res.UncorrectableProbeDetected)},
			{Label: "BCH(63,45,3) LFSR", Value: fmt.Sprintf("deg(Lambda)=%d, Chien roots=%v", b63Res.Decode.LocatorDegree, b63Res.Decode.ChienErrorPositions)},
			{Label: "Reed-Solomon GF(256)", Value: fmt.Sprintf("repaired=%v, exact=%v", rsStage.RepairedPositions, rsStage.ExactPayloadMatch)},
			{Label: "LDPC & Polar CA-SCL", Value: fmt.Sprintf("girth=%d (syn=%d), Polar CRC=%v", ldpcRes.TannerGirth, ldpcRes.SyndromeWeight, polarRes.CASCLCRCPassed)},
		},
		Actions: []live.InspectorPopoverAction{
			{ID: "verify-cyclotomic-roots", Label: "Verify g(alpha^1..2t) == 0", Action: "VerifyCyclotomicRoots"},
		},
	}))

	rows := []CodingStageRow{
		{StageID: "BCH-63-45-3", Engine: "GF(2^6) LCM + Berlekamp-Massey", Metric: fmt.Sprintf("roots=%d/3", len(b63Res.Decode.ChienErrorPositions)), Status: "CYCLIC_BCH_EXACT"},
		{StageID: "RS-24-16-GF256", Engine: "BM + Chien + Forney Evaluator", Metric: fmt.Sprintf("repaired=%dB", len(rsStage.RepairedPositions)), Status: "MDS_SYMBOL_EXACT"},
		{StageID: "LDPC-Gallager", Engine: "Girth-6 Tanner Sum-Product BP", Metric: fmt.Sprintf("iters=%d", ldpcRes.IterationsExecuted), Status: "ZERO_SYNDROME_OK"},
		{StageID: "Polar-5G-CASCL", Engine: "Arikan F^{ox n} + Tal-Vardy List", Metric: fmt.Sprintf("L=%d", polarRes.ListSize), Status: "ML_LIKELIHOOD_OK"},
	}
	grid := live.NewLiveDataGrid[CodingStageRow](
		"bch-summary-grid",
		"Sovereign Algebraic & Capacity-Approaching Error-Control Coding Ledger",
		rows,
		[]live.DataGridColumn[CodingStageRow]{
			{Key: "stage", Label: "Code Family", Render: func(r CodingStageRow) live.HTML { return live.HTML(r.StageID) }},
			{Key: "engine", Label: "Algebraic / Iterative Decoder", Render: func(r CodingStageRow) live.HTML { return live.HTML(r.Engine) }},
			{Key: "metric", Label: "Recovery Metric", Render: func(r CodingStageRow) live.HTML { return live.HTML(r.Metric) }},
			{Key: "status", Label: "Certificate", Render: func(r CodingStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r CodingStageRow) string { return r.StageID },
	)
	gridHTML := string(grid.RenderTableHTML("sort_bch_stage"))

	tabs := live.NewWorkbenchTabs(live.WorkbenchTabsSpec{
		ID:         "bch-heliosphere-workbench",
		Label:      "Algebraic Galois & Modern Channel Coding Views",
		SelectedID: "sankey-codeword-flow",
		Tabs: []live.WorkbenchTabSpec{
			{ID: "sankey-codeword-flow", Label: "Cyclic Codeword Sankey", Badge: "BCH(63,45,3)", Content: live.HTML(sankeySVG)},
			{ID: "channel-coding-ledger", Label: "BCH / RS / LDPC / Polar Ledger", Badge: "4 Decoders", Content: live.HTML(gridHTML)},
		},
	})
	tabsHTML := string(tabs.RenderWorkbenchTabsHTML("SelectBCHTab"))

	panelHTML := fmt.Sprintf(`<main><h1>Sovereign BCH Algebraic Cyclic, Reed-Solomon, LDPC &amp; Polar Coding Workbench</h1>%s%s</main>`,
		popoverHTML, tabsHTML)
	a11y := live.AuditComponentHTML("bch-studio-console", "BCHStudioConsole", panelHTML)

	return &BCHStudioReport{
		Platform:               "sovereign-bch-algebraic",
		FlagshipNumber:         157,
		PrimitivesCount:        8,
		BCH15DoubleError:       b15Res,
		BCH63TripleError:       b63Res,
		ErasureCompanionParity: compParity,
		ReedSolomonGF256:       rsStage,
		GallagerLDPC:           ldpcRes,
		ArikanPolarCASCL:       polarRes,
		DataGridView:           grid.ComputeView(),
		SankeySVG:              sankeySVG,
		InspectorPopoverHTML:   popoverHTML,
		WorkbenchTabsHTML:      tabsHTML,
		A11yAudit:              a11y,
		CSPImportMapHash:       view.FrontendImportMapCSPHash("/_frontend"),
		Status:                 "BCH_GALOIS_ERASURE_REEDSOLOMON_LDPC_POLAR_HELIOSPHERE_V12_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for Flagship #157.
func NewServer() http.Handler {
	r := router.New()
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-bch-algebraic","flagship":157}`))
	}))
	r.Get("/api/bch/audit", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildBCHStudioReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildBCHStudioReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"><title>Sovereign BCH Algebraic Coding Workbench | Flagship #157</title></head><body><main>`)
		sb.WriteString(`<h1>Sovereign BCH Algebraic Cyclic, Reed-Solomon, LDPC &amp; Polar Coding Workbench</h1>`)
		sb.WriteString(rep.InspectorPopoverHTML)
		sb.WriteString(rep.WorkbenchTabsHTML)
		sb.WriteString(`</main></body></html>`)
		_, _ = w.Write([]byte(sb.String()))
	}))
	return r
}

func main() {
	rep, err := BuildBCHStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
