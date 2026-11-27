package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

func cmdMCPVectorInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp-vector-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run MCP v0.2.0 capability/elicitation/structured-output + Vector v0.2.0 IVFPQ/RaBitQ/RRF + CRDT v0.3.0 Peritext/MoveTree self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "mcp-vector-inspect: pass --self-test to run MCP v0.2.0 + Vector v0.2.0 + CRDT v0.3.0 certification")
		return 2
	}

	ctx := context.Background()
	aiRep, err := aipack.VerifyDirectedHoTTOctagonBuchiAndRAG(ctx)
	if err != nil || !aiRep.AllCertified {
		fmt.Fprintf(stderr, "mcp-vector-inspect FAILED (MCP/Vector): %v\n", err)
		return 1
	}

	dataRep, err := datapack.ProbeSQLiteV013VectorizedCDCAndPeritext(ctx, nil)
	if err != nil || !dataRep.PeritextConverged || !dataRep.MoveTreeCycleFreeConverged {
		fmt.Fprintf(stderr, "mcp-vector-inspect FAILED (CRDT Peritext/MoveTree): %v\n", err)
		return 1
	}

	payload := map[string]any{
		"status":                         "ok",
		"mcp_version":                    mcp.Version,
		"vector_version":                 vector.Version,
		"crdt_version":                   "v" + strings.TrimPrefix(crdt.Version, "v"),
		"mcp_capability_attenuated":      aiRep.MCPCapabilityAttenuated,
		"mcp_escalation_rejected":        aiRep.MCPEscalationRejected,
		"mcp_forbidden_tool_denied":      aiRep.MCPForbiddenToolDenied,
		"mcp_elicitation_accepted":       aiRep.MCPElicitationAccepted,
		"mcp_structured_output_verified": aiRep.MCPStructuredOutputVerified,
		"ivfpq_compression_ratio":        aiRep.IVFPQCompressionRatio,
		"rabitq_orthogonality_max_err":   aiRep.RaBitQOrthogonalityMaxErr,
		"hybrid_rrf_top_document_id":     aiRep.HybridRRFTopDocumentID,
		"hybrid_rrf_result_count":        aiRep.HybridRRFResultCount,
		"peritext_converged_text":        dataRep.PeritextConvergedText,
		"peritext_span_count":            dataRep.PeritextSpanCount,
		"peritext_converged":             dataRep.PeritextConverged,
		"move_tree_cycle_rejected":       dataRep.MoveTreeCycleRejected,
		"move_tree_cycle_free_converged": dataRep.MoveTreeCycleFreeConverged,
		"all_certified":                  true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "mcp-vector-inspect self-test OK: MCP=cap+elicit+schema Vector_RRF=%s(%.2fx) Peritext=%q MoveTree_cycles_rejected=%d\n",
		aiRep.HybridRRFTopDocumentID, aiRep.IVFPQCompressionRatio, dataRep.PeritextConvergedText, dataRep.MoveTreeCycleRejected)
	return 0
}
