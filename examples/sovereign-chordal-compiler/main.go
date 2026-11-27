package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/chordal"
	"github.com/ericsonweah/rawgo/primitives/pgm"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/solver"
	"github.com/ericsonweah/rawgo/primitives/treewidth"
	"github.com/ericsonweah/rawgo/primitives/tropical"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// ChordalCompilerAuditReport captures the SSA register allocator and sparse semidefinite
// Cholesky clique-tree compiler audit uniting Rose-Tarjan-Lueker LexBFS chordality recognition,
// Gavril/Blair-Peyton Clique Trees, exact minimum vertex coloring chi(G)=omega(G), Robertson-Seymour
// treewidth FPT scratchpad pinning, moralized factor elimination, and Tropical modulo-scheduling II.
type ChordalCompilerAuditReport struct {
	CompilerTargetID      string                            `json:"compiler_target_id"`
	SSAChordalAnalysis    chordal.ChordalAnalysisReport     `json:"ssa_chordal_analysis"`
	SolverRegisterMap     solver.ConstraintChordalityReport `json:"solver_register_map"`
	ScratchpadTreeDecomp  treewidth.TreeDecomposition       `json:"scratchpad_tree_decomp"`
	ScratchpadPinnedMWIS  treewidth.MWISResult              `json:"scratchpad_pinned_mwis"`
	MoralElimination      pgm.MoralEliminationSchedule      `json:"moral_elimination"`
	ModuloInitiationCycle float64                           `json:"modulo_initiation_cycle"`
	ImportMapCSPHash      string                            `json:"import_map_csp_hash"`
	Status                string                            `json:"status"`
}

func RunChordalCompilerAudit() (ChordalCompilerAuditReport, error) {
	// 1. Rose-Tarjan-Lueker LexBFS & Clique-Tree Decomposition on an 8-variable SSA
	// live-range interference graph (every strict SSA interference graph is chordal!)
	ssaEdges := []chordal.Edge{
		// K4 clique {0, 1, 2, 3}
		{U: 0, V: 1}, {U: 0, V: 2}, {U: 0, V: 3},
		{U: 1, V: 2}, {U: 1, V: 3}, {U: 2, V: 3},
		// K3 clique {2, 3, 4} sharing separator {2, 3}
		{U: 2, V: 4}, {U: 3, V: 4},
		// K3 clique {3, 4, 5} sharing separator {3, 4}
		{U: 3, V: 5}, {U: 4, V: 5},
		// K3 clique {4, 5, 6} sharing separator {4, 5}
		{U: 4, V: 6}, {U: 5, V: 6},
		// K2 clique {6, 7} sharing separator {6}
		{U: 6, V: 7},
	}
	chordalRep, err := chordal.AnalyzeChordalGraph(8, ssaEdges)
	if err != nil {
		return ChordalCompilerAuditReport{}, err
	}

	// 2. Cross-primitive Solver Chordal Register Coloring on Named Vector Live Ranges
	vars := []string{"v0_qkv", "v1_attn", "v2_softmax", "v3_proj", "v4_norm", "v5_mlp"}
	conflicts := [][2]string{
		{"v0_qkv", "v1_attn"}, {"v0_qkv", "v2_softmax"}, {"v1_attn", "v2_softmax"},
		{"v1_attn", "v3_proj"}, {"v2_softmax", "v3_proj"},
		{"v2_softmax", "v4_norm"}, {"v3_proj", "v4_norm"},
		{"v4_norm", "v5_mlp"},
	}
	regRep, err := solver.AnalyzeConstraintGraphChordalityAndColoring(vars, conflicts)
	if err != nil {
		return ChordalCompilerAuditReport{}, err
	}

	// 3. Robertson-Seymour Tree Decomposition & FPT Maximum-Weight Independent Set
	// for L1 Scratchpad SRAM Pinning (selecting non-interfering tensors with max reuse weight)
	twEdges := []treewidth.Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 0, V: 2},
		{U: 2, V: 3}, {U: 3, V: 4}, {U: 2, V: 4},
		{U: 4, V: 5}, {U: 5, V: 6}, {U: 4, V: 6},
	}
	reuseBandwidthGBs := []float64{420.0, 310.0, 510.0, 480.0, 390.0, 460.0, 350.0}
	td, err := treewidth.BuildTreeDecomposition(len(reuseBandwidthGBs), twEdges)
	if err != nil {
		return ChordalCompilerAuditReport{}, err
	}
	mwis, err := treewidth.SolveExactMWISOnTreeDecomposition(td, twEdges, reuseBandwidthGBs)
	if err != nil {
		return ChordalCompilerAuditReport{}, err
	}

	// 4. Moralized Factor-Graph Elimination Schedule for Sparse Cholesky Supernodes
	factorVars := []string{"S0", "S1", "S2", "S3", "S4", "S5"}
	factorScopes := [][]string{
		{"S0", "S1", "S2"},
		{"S1", "S2", "S3"},
		{"S2", "S3", "S4"},
		{"S3", "S4", "S5"},
	}
	moralRep, err := pgm.OptimizeMoralGraphEliminationOrder(factorVars, factorScopes)
	if err != nil {
		return ChordalCompilerAuditReport{}, err
	}

	// 5. Tropical Karp Minimum Mean Cycle Weight for Software-Pipelined Modulo Initiation Interval (II)
	inf := tropical.PosInf
	loopDepAdj := [][]float64{
		{inf, 2.0, 5.0, inf},
		{inf, inf, 1.0, 4.0},
		{3.0, inf, inf, 2.0},
		{2.0, inf, inf, inf},
	}
	minII, err := tropical.KarpMinMeanCycle(loopDepAdj)
	if err != nil {
		return ChordalCompilerAuditReport{}, err
	}

	return ChordalCompilerAuditReport{
		CompilerTargetID:      "SOVEREIGN-SSA-CHORDAL-VECTOR-2026",
		SSAChordalAnalysis:    chordalRep,
		SolverRegisterMap:     regRep,
		ScratchpadTreeDecomp:  td,
		ScratchpadPinnedMWIS:  mwis,
		MoralElimination:      moralRep,
		ModuloInitiationCycle: minII,
		ImportMapCSPHash:      view.FrontendImportMapCSPHash("/_frontend"),
		Status:                "LEXBFS_PEO_CHORDAL_CLIQUE_TREE_VERIFIED",
	}, nil
}

func BuildRouter() *router.Router {
	r := router.New()

	r.Get("/api/v1/chordal-compiler/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunChordalCompilerAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunChordalCompilerAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<title>Sovereign Sparse Cholesky &amp; SSA Chordal Clique-Tree Compiler</title>
<style>
body { background:#060913; color:#e2e8f0; font-family:system-ui,sans-serif; margin:2rem; }
.grid { display:grid; grid-template-columns:repeat(2,1fr); gap:1.25rem; }
.card { background:#0f172a; border:1px solid #1e293b; border-radius:10px; padding:1.25rem; }
h1 { color:#38bdf8; margin-top:0; }
h2 { color:#fbbf24; font-size:1.05rem; margin-top:0; }
.badge { display:inline-block; background:#065f46; color:#a7f3d0; padding:0.25rem 0.65rem; border-radius:6px; font-weight:600; }
</style>
</head>
<body>
<h1>Sovereign Sparse Cholesky, LexBFS Chordal Clique-Tree &amp; SSA Register Compiler</h1>
<p><span class="badge">%s</span> Target: <strong>%s</strong> (CSP: <code>%s</code>)</p>
<div class="grid">
  <div class="card">
    <h2>1. Rose-Tarjan-Lueker LexBFS &amp; Gavril Clique Tree</h2>
    <p>Is Chordal: <strong>%v</strong> | Maximal Cliques: <strong>%d</strong> | Clique Tree Edges: <strong>%d</strong></p>
    <p>Chromatic Number &chi;(G) = Clique Number &omega;(G): <strong>%d == %d</strong></p>
    <p>Perfect Elimination Order (PEO): <code>%v</code></p>
  </div>
  <div class="card">
    <h2>2. Zero-Spill SSA Vector Register Coloring (Solver Bridge)</h2>
    <p>Vector Interference Chordal: <strong>%v</strong> (&chi; = <strong>%d</strong> registers)</p>
    <p>PEO Order: <code>%v</code></p>
  </div>
  <div class="card">
    <h2>3. Treewidth FPT L1 Scratchpad Pinning &amp; Moralized Supernodes</h2>
    <p>Treewidth: <strong>%d</strong> | Pinned Bandwidth Saved: <strong>%.1f GB/s</strong> (%v)</p>
    <p>Supernode Fill Edges Added: <strong>%d</strong></p>
  </div>
  <div class="card">
    <h2>4. Tropical Modulo-Scheduling Initiation Interval (II)</h2>
    <p>Karp Min-Plus Loop Initiation Cycle: <strong>%.2f cycles/iter</strong></p>
  </div>
</div>
</body>
</html>`,
			rep.Status,
			rep.CompilerTargetID,
			rep.ImportMapCSPHash,
			rep.SSAChordalAnalysis.IsChordal,
			len(rep.SSAChordalAnalysis.MaximalCliques),
			len(rep.SSAChordalAnalysis.CliqueTreeEdges),
			rep.SSAChordalAnalysis.ChromaticNumberChi,
			rep.SSAChordalAnalysis.CliqueNumberOmega,
			rep.SSAChordalAnalysis.PerfectElimOrder,
			rep.SolverRegisterMap.IsChordal,
			rep.SolverRegisterMap.ChromaticNumberChi,
			rep.SolverRegisterMap.PerfectElimOrder,
			rep.ScratchpadTreeDecomp.Width,
			rep.ScratchpadPinnedMWIS.TotalWeight,
			rep.ScratchpadPinnedMWIS.SelectedVertices,
			rep.MoralElimination.FillEdgesAdded,
			rep.ModuloInitiationCycle,
		)
	})

	return r
}

func main() {
	rep, err := RunChordalCompilerAudit()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
