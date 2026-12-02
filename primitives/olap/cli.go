package olap

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
)

type cliSelfTestReport struct {
	OK                 bool    `json:"ok"`
	Primitive          string  `json:"primitive"`
	Version            string  `json:"version"`
	GroupByGroups      int     `json:"group_by_groups"`
	CubeCells          int     `json:"cube_cells"`
	HLLEstimate        uint64  `json:"hll_estimate"`
	DDSketchP95        float64 `json:"ddsketch_p95"`
	LateSelectedRows   int     `json:"late_selected_rows"`
	LatePayloadCells   int     `json:"late_payload_cells"`
	Error              string  `json:"error,omitempty"`
}

// RunCLI executes the standalone rawgo-olap command-line interface without starting any web runtime.
// Exit codes: 0 = success, 1 = runtime/self-test error, 2 = invalid CLI arguments.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-olap: %v\n", err)
		return 1
	}

	if len(args) == 0 {
		printOLAPUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printOLAPUsage(stdout)
		return 0
	case "version":
		fs := flag.NewFlagSet("version", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(map[string]any{
				"ok":        true,
				"primitive": "olap",
				"version":   Version,
			})
		} else {
			fmt.Fprintf(stdout, "rawgo-olap %s\n", Version)
		}
		return 0
	case "self-test":
		fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "emit structured JSON report")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		rep, err := runOLAPSelfTest(ctx)
		if err != nil {
			rep.OK = false
			rep.Error = err.Error()
			if *asJSON {
				_ = json.NewEncoder(stdout).Encode(rep)
			} else {
				fmt.Fprintf(stderr, "rawgo-olap self-test failed: %v\n", err)
			}
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(rep)
		} else {
			fmt.Fprintf(stdout, "rawgo-olap %s self-test ok (groups=%d cube_cells=%d hll=%d p95=%.2f selected=%d)\n",
				rep.Version, rep.GroupByGroups, rep.CubeCells, rep.HLLEstimate, rep.DDSketchP95, rep.LateSelectedRows)
		}
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-olap: unknown subcommand %q\n", args[0])
		printOLAPUsage(stderr)
		return 2
	}
}

func printOLAPUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-olap <command> [flags]")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  self-test [--json]   Verify OLAP Engine GROUP BY, DataCube, HLL/DDSketch, and late materialization")
	fmt.Fprintln(w, "  version   [--json]   Print module semantic version")
	fmt.Fprintln(w, "  help                 Show this help text")
}

func runOLAPSelfTest(ctx context.Context) (cliSelfTestReport, error) {
	rep := cliSelfTestReport{
		Primitive: "olap",
		Version:   Version,
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}

	// 1. Engine GROUP BY aggregation
	eng := NewEngine()
	sampleRows := []Row{
		{"id": 1, "region": "US", "tier": "Enterprise", "amount": 250.0, "payload": "blob-1"},
		{"id": 2, "region": "US", "tier": "Enterprise", "amount": 350.0, "payload": "blob-2"},
		{"id": 3, "region": "EU", "tier": "Pro", "amount": 150.0, "payload": "blob-3"},
		{"id": 4, "region": "APAC", "tier": "Enterprise", "amount": 450.0, "payload": "blob-4"},
	}
	eng.LoadTable("sales", sampleRows)
	grouped, _, err := eng.Execute(QuerySpec{
		FromTable: "sales",
		GroupBy:   []string{"region"},
		Aggregates: []AggSpec{
			{Func: "SUM", Column: "amount", Alias: "total"},
			{Func: "COUNT", Column: "id", Alias: "cnt"},
		},
		OrderBy:   "total",
		OrderDesc: true,
	})
	if err != nil {
		return rep, fmt.Errorf("engine execute: %w", err)
	}
	if len(grouped) != 3 {
		return rep, fmt.Errorf("expected 3 region groups, got %d", len(grouped))
	}
	if top, ok := toFloat(grouped[0]["total"]); !ok || math.Abs(top-600.0) > 1e-9 {
		return rep, fmt.Errorf("expected top group total 600.0, got %v", grouped[0]["total"])
	}
	rep.GroupByGroups = len(grouped)

	if err := ctx.Err(); err != nil {
		return rep, err
	}

	// 2. BuildDataCube
	cube, err := BuildDataCube(sampleRows, DataCubeSpec{
		Dimensions:    []string{"region", "tier"},
		MeasureColumn: "amount",
		Mode:          CubeFull,
	})
	if err != nil {
		return rep, fmt.Errorf("build data cube: %w", err)
	}
	if cube.CuboidCount != 4 || len(cube.Cells) == 0 {
		return rep, fmt.Errorf("unexpected cube report: cuboids=%d cells=%d", cube.CuboidCount, len(cube.Cells))
	}
	rep.CubeCells = len(cube.Cells)

	// 3. HLLSketch + DDSketch
	hllA := NewHLLSketch(10)
	hllB := NewHLLSketch(10)
	ddA := NewDDSketch(0.01)
	ddB := NewDDSketch(0.01)
	for i := 1; i <= 500; i++ {
		s := fmt.Sprintf("user-%04d", i)
		if i%2 == 0 {
			hllA.AddString(s)
			ddA.Add(float64(i))
		} else {
			hllB.AddString(s)
			ddB.Add(float64(i))
		}
	}
	if err := hllA.Merge(hllB); err != nil {
		return rep, fmt.Errorf("hll merge: %w", err)
	}
	if err := ddA.Merge(ddB); err != nil {
		return rep, fmt.Errorf("ddsketch merge: %w", err)
	}
	est := hllA.Estimate()
	if est < 450 || est > 550 {
		return rep, fmt.Errorf("hll estimate out of expected bounds: %d", est)
	}
	p95 := ddA.Quantile(0.95)
	if math.Abs(p95-475.0)/475.0 > 0.02 {
		return rep, fmt.Errorf("ddsketch p95 out of bounds: %.4f", p95)
	}
	rep.HLLEstimate = est
	rep.DDSketchP95 = math.Round(p95*100) / 100

	// 4. FilterVectorBatchLateMaterialized
	vb := NewVectorBatch(sampleRows)
	lateRes := FilterVectorBatchLateMaterialized(
		vb,
		[]Predicate{
			{Column: "tier", Op: "=", Value: "Enterprise"},
			{Column: "amount", Op: ">=", Value: 300.0},
		},
		[]string{"id", "amount"},
	)
	if lateRes.SelectedRows != 2 || lateRes.PayloadCellsMaterialized != 4 {
		return rep, fmt.Errorf("unexpected late-materialized scan result: %+v", lateRes)
	}
	rep.LateSelectedRows = lateRes.SelectedRows
	rep.LatePayloadCells = lateRes.PayloadCellsMaterialized
	rep.OK = true
	return rep, nil
}
