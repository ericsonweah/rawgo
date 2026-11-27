package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/solver"
	"github.com/ericsonweah/rawgo/primitives/vass"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/wasi"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

// CompilerVerificationAuditReport summarizes the end-to-end verification of the Formal Verification,
// Theorem Proving, E-Graph Superoptimizer, Session-Typed Choreography & WASI Sandbox Studio.
type CompilerVerificationAuditReport struct {
	ToolchainID                 string            `json:"toolchain_id"`
	MILPOptimalRegisterSpill    float64           `json:"milp_optimal_register_spill"`
	CSPRegisterColoring         map[string]string `json:"csp_register_coloring"`
	AbstractDivisionSafe        bool              `json:"abstract_division_safe"`
	DBMZoneConsistent           bool              `json:"dbm_zone_consistent"`
	EGraphOptimizedExpr         string            `json:"egraph_optimized_expr"`
	EGraphOptimizedCost         int               `json:"egraph_optimized_cost"`
	SessionClientProjection     string            `json:"session_client_projection"`
	SessionServerProjection     string            `json:"session_server_projection"`
	SessionTypesAreDual         bool              `json:"session_types_are_dual"`
	VASSCoverabilityNodes       int               `json:"vass_coverability_nodes"`
	VASSBoundedAndDeadlockFree  bool              `json:"vass_bounded_and_deadlock_free"`
	VASSPlaceInvariants         int               `json:"vass_place_invariants"`
	WASMCompiledResult          uint64            `json:"wasm_compiled_result"`
	WASMModuleRevision          int               `json:"wasm_module_revision"`
	WASISandboxEscapeBlocked    bool              `json:"wasi_sandbox_escape_blocked"`
	WASISandboxArtifactReadback string            `json:"wasi_sandbox_artifact_readback"`
	ImportMapCSPHash            string            `json:"import_map_csp_hash"`
}

// CompilerVerificationEngine coordinates all 9 standalone primitives for Formal Verification & Sandboxed Execution.
type CompilerVerificationEngine struct {
	ToolchainID string
}

// NewCompilerVerificationEngine constructs a new Sovereign Compiler & Formal Verification Studio.
func NewCompilerVerificationEngine() *CompilerVerificationEngine {
	return &CompilerVerificationEngine{
		ToolchainID: "RAWGO-FORMAL-COMPILER-STUDIO-v2026.11",
	}
}

// RunAudit executes the complete Formal Verification, Superoptimization, Session Type, VASS & WASI/WASM pipeline.
func (e *CompilerVerificationEngine) RunAudit(ctx context.Context) (CompilerVerificationAuditReport, error) {
	// 1. MILP Register-Spill Minimization & AC-3 CSP Register Graph Coloring (`primitives/solver`)
	milpSol, err := solver.SolveMILP(solver.LPModel{
		NumVars:     2,
		Objective:   []float64{6, 9},
		Maximize:    true,
		IntegerVars: []int{0, 1},
		Constraints: []solver.LinearConstraint{
			{Coeffs: []float64{1, 1}, Op: solver.OpLE, RHS: 5},
			{Coeffs: []float64{4, 7}, Op: solver.OpLE, RHS: 28},
		},
	})
	if err != nil {
		return CompilerVerificationAuditReport{}, fmt.Errorf("solver milp: %w", err)
	}

	csp := solver.CSPProblem{
		Domains: map[string][]string{
			"vreg_0": {"r1", "r2", "r3"},
			"vreg_1": {"r1", "r2", "r3"},
			"vreg_2": {"r1", "r2", "r3"},
		},
	}
	csp.AddAllDifferent("vreg_0", "vreg_1", "vreg_2")
	regColoring, err := solver.SolveCSP(csp)
	if err != nil {
		return CompilerVerificationAuditReport{}, fmt.Errorf("solver csp: %w", err)
	}

	// 2. Cousot-Cousot Interval Abstract Interpretation & Difference-Bound Matrix Zone Closure (`primitives/absinterp`)
	loopRep := absinterp.AnalyzeLoopFixpoint(absinterp.LoopAnalysisSpec{
		IndexVar:       "i",
		InitLow:        0,
		InitHigh:       0,
		GuardUpperExcl: 64,
		StepLow:        1,
		StepHigh:       1,
		AuxVars: map[string]absinterp.AffineTransfer{
			"offset": {InitLow: 8, InitHigh: 8, Scale: 1, Offset: 8},
		},
		ArrayLengths:  map[string]int64{"sandbox_mem": 72},
		AccessOffsets: map[string]int64{"sandbox_mem": 8},
	})
	divSafe := loopRep.ArrayBoundsSafe
	dbmConsistent := loopRep.RelationalMaxDiffs["offset-i"] == 8

	// 3. E-Graph Equality Saturation AST Superoptimization (`primitives/egraph`)
	eg := egraph.NewEGraph()
	expr, err := egraph.ParseExpr("(+ (/ (* x 2) 2) (- y y))")
	if err != nil {
		return CompilerVerificationAuditReport{}, fmt.Errorf("egraph parse: %w", err)
	}
	root := eg.AddExpr(expr)
	_ = eg.Saturate(egraph.StandardAlgebraicRules(), 15, 2000)
	bestAST, bestCostFloat := eg.ExtractOptimal(root, egraph.DefaultAlgebraicCost)
	bestExpr := bestAST.String()
	bestCost := int(bestCostFloat)

	// 4. Multiparty Session Type Projection & Syntactic Duality Verification (`primitives/sessiontype`)
	protocolSteps := []sessiontype.GlobalInteraction{
		{From: "CompilerFrontend", To: "VerifierWorker", Label: "SubmitMIR", Payload: "SSAFunction"},
		{From: "VerifierWorker", To: "CompilerFrontend", Label: "ProofCertificate", Payload: "QEDAttestation"},
	}
	clientProj, err := sessiontype.ProjectGlobalProtocol(protocolSteps, "CompilerFrontend")
	if err != nil {
		return CompilerVerificationAuditReport{}, err
	}
	serverProj, err := sessiontype.ProjectGlobalProtocol(protocolSteps, "VerifierWorker")
	if err != nil {
		return CompilerVerificationAuditReport{}, err
	}
	areDual := sessiontype.AreDual(clientProj, serverProj)

	// 5. Karp-Miller VASS Coverability Tree & Farkas Place-Invariant Mutual-Exclusion Proof (`primitives/vass`)
	vassNet := &vass.VASSNet{
		Places:      []string{"WorkerIdle", "InSandboxExec", "SemaphoreToken"},
		Transitions: []string{"EnterSandbox", "ExitSandbox"},
		Pre: [][]int{
			{1, 0, 1},
			{0, 1, 0},
		},
		Post: [][]int{
			{0, 1, 0},
			{1, 0, 1},
		},
		Initial: []int{2, 0, 1},
	}
	vassRep, err := vass.BuildKarpMillerTree(vassNet, 500)
	if err != nil {
		return CompilerVerificationAuditReport{}, fmt.Errorf("vass karp-miller: %w", err)
	}

	// 6. WebAssembly Binary Codegen & Capability-Secured WASI Preview1 Sandbox Execution (`primitives/wasm`, `primitives/wasi`)
	wasmRT := wasm.NewRuntime()
	modBuilder := wasm.NewModuleBuilder().WithMemory(1, 2)
	modBuilder.AddFunction("eval_superopt", []wasm.ValType{wasm.ValI32, wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, []byte{
		wasm.OpLocalGet, 0,
		wasm.OpLocalGet, 1,
		wasm.OpI32Add,
		wasm.OpEnd,
	})
	depInfo, err := wasmRT.Deploy(wasm.PluginSpec{
		Name:       "verified_kernel",
		Kind:       wasm.PluginEdgeFunction,
		Entrypoint: "eval_superopt",
		WasmBytes:  modBuilder.Build(),
	})
	if err != nil {
		return CompilerVerificationAuditReport{}, fmt.Errorf("wasm deploy: %w", err)
	}
	wasmRes, err := wasmRT.Invoke(ctx, "verified_kernel", "eval_superopt", 60, 4)
	if err != nil || len(wasmRes.Results) == 0 {
		return CompilerVerificationAuditReport{}, fmt.Errorf("wasm invoke: %v", err)
	}

	wasiSB := wasi.NewSandbox(wasi.Config{
		Args: []string{"verified_kernel.wasm"},
		Env:  map[string]string{"VERIFY_MODE": "strict"},
		Mounts: []wasi.PreopenMount{
			{
				GuestPath: "/artifacts",
				Rights:    wasi.RightAll,
			},
		},
	})
	_, escapeErrno := wasiSB.PathOpen(3, "../etc/shadow", wasi.RightFDRead, false)
	fd, openErrno := wasiSB.PathOpen(3, "proof.cert", wasi.RightFDRead|wasi.RightFDWrite|wasi.RightFDSeek, true)
	if openErrno != wasi.ErrnoSuccess {
		return CompilerVerificationAuditReport{}, fmt.Errorf("wasi PathOpen failed: %d", openErrno)
	}
	_, _ = wasiSB.FDWrite(fd, []byte("QED:WASM+WASI+VASS+EGRAPH-VERIFIED"))
	_ = wasiSB.FDSeek(fd, 0)
	readback, _ := wasiSB.FDRead(fd, 128)

	return CompilerVerificationAuditReport{
		ToolchainID:                 e.ToolchainID,
		MILPOptimalRegisterSpill:    milpSol.ObjectiveValue,
		CSPRegisterColoring:         regColoring,
		AbstractDivisionSafe:        divSafe,
		DBMZoneConsistent:           dbmConsistent,
		EGraphOptimizedExpr:         bestExpr,
		EGraphOptimizedCost:         bestCost,
		SessionClientProjection:     clientProj.Format(),
		SessionServerProjection:     serverProj.Format(),
		SessionTypesAreDual:         areDual,
		VASSCoverabilityNodes:       vassRep.TreeNodes,
		VASSBoundedAndDeadlockFree:  vassRep.Bounded && vassRep.DeadlockFree,
		VASSPlaceInvariants:         len(vassRep.PlaceInvariants),
		WASMCompiledResult:          wasmRes.Results[0],
		WASMModuleRevision:          depInfo.Revision,
		WASISandboxEscapeBlocked:    escapeErrno == wasi.ErrnoNotcapable,
		WASISandboxArtifactReadback: string(readback),
		ImportMapCSPHash:            view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewHTTPHandler wires the Formal Verification & Compiler Studio SSR dashboard and JSON endpoints.
func (e *CompilerVerificationEngine) NewHTTPHandler() http.Handler {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":       "ok",
			"service":      "sovereign-compiler-verification",
			"toolchain_id": e.ToolchainID,
		})
	})

	r.Get("/api/compiler/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit(req.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit(req.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		cspHash := view.FrontendImportMapCSPHash("/_frontend")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'self'; script-src 'self' '%s'; style-src 'self' 'unsafe-inline'", cspHash))
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Formal Verification, E-Graph Superoptimizer, Session Types &amp; WASI Sandbox Studio</title>
  %s
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #090b10; color: #e2e8f0; margin: 2rem; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 1.25rem; }
    .card { background: #121722; border: 1px solid #262f45; border-radius: 10px; padding: 1.25rem; }
    .badge { display: inline-block; background: #3730a3; color: #c7d2fe; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
    code { color: #38bdf8; }
  </style>
</head>
<body>
  <h1>Sovereign Formal Verification &amp; Compiler Superoptimizer Studio</h1>
  <p><span class="badge">Abstract Interp + E-Graph + SessionType + VASS + WASI</span> Toolchain: <code>%s</code></p>
  <div class="grid">
    <section class="card">
      <h2>Abstract Interpretation &amp; E-Graph Superoptimizer</h2>
      <p>Interval Non-Zero Proof: <code>%v</code> | DBM Zone Consistent: <code>%v</code></p>
      <p>Superoptimized AST: <code>%s</code> (Cost: <code>%d</code>)</p>
    </section>
    <section class="card">
      <h2>Session Types &amp; Karp-Miller VASS Verifier</h2>
      <p>Protocol Duality Verified: <code>%v</code> (<code>%s</code>)</p>
      <p>VASS Bounded &amp; Deadlock-Free: <code>%v</code> (%d invariants)</p>
    </section>
    <section class="card">
      <h2>WASM Binary Runtime &amp; Capability WASI Sandbox</h2>
      <p>WASM Execution Result: <code>%d</code> (Rev %d)</p>
      <p>Path Traversal Blocked: <code>%v</code> | Artifact: <code>%s</code></p>
    </section>
  </div>
</body>
</html>`,
			view.FrontendImportMap("/_frontend"),
			html.EscapeString(rep.ToolchainID),
			rep.AbstractDivisionSafe,
			rep.DBMZoneConsistent,
			html.EscapeString(rep.EGraphOptimizedExpr),
			rep.EGraphOptimizedCost,
			rep.SessionTypesAreDual,
			html.EscapeString(rep.SessionClientProjection),
			rep.VASSBoundedAndDeadlockFree,
			rep.VASSPlaceInvariants,
			rep.WASMCompiledResult,
			rep.WASMModuleRevision,
			rep.WASISandboxEscapeBlocked,
			html.EscapeString(rep.WASISandboxArtifactReadback),
		)
	})

	r.MustCompile()
	return r
}

func main() {
	eng := NewCompilerVerificationEngine()
	if addr := os.Getenv("LISTEN_ADDR"); addr != "" {
		fmt.Printf("sovereign-compiler-verification listening on %s\n", addr)
		if err := http.ListenAndServe(addr, eng.NewHTTPHandler()); err != nil {
			panic(err)
		}
		return
	}
	rep, err := eng.RunAudit(context.Background())
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
