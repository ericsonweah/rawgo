package ai

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// DirectedHoTTOctagonBuchiRAGReport summarizes the Wave 6 formal-verification & agentic RAG pipeline:
//   - gentzen v0.7.0 Riehl-Shulman Directed / Simplicial Type Theory (Delta^1, Segal, Rezk, covariant Yoneda)
//   - absinterp v0.2.0 Mine (2006) Relational Octagon Abstract Domain conservation certification
//   - buchi v0.2.0 LTL -> GBA -> BA + Courcoubetis-Vardi-Wolper-Yannakakis NDFS lasso counterexample synthesis
//   - mcp v0.2.0 HMAC-SHA256 capability token attenuation, server->client elicitation, & 2025-06-18 structured tool output
//   - vector v0.2.0 IVF-PQ + RaBitQ 1-bit POPCNT quantization + Reciprocal Rank Fusion (RRF)
type DirectedHoTTOctagonBuchiRAGReport struct {
	DirectedHoTT                  gentzen.DirectedHoTTReport       `json:"directed_hott"`
	OctagonConservation           absinterp.ConservationLoopReport `json:"octagon_conservation"`
	SettlementLiveness            buchi.SettlementLivenessReport   `json:"settlement_liveness"`
	MCPCapabilityAttenuated       bool                             `json:"mcp_capability_attenuated"`
	MCPEscalationRejected         bool                             `json:"mcp_escalation_rejected"`
	MCPForbiddenToolDenied        bool                             `json:"mcp_forbidden_tool_denied"`
	MCPElicitationAccepted        bool                             `json:"mcp_elicitation_accepted"`
	MCPStructuredOutputVerified   bool                             `json:"mcp_structured_output_verified"`
	IVFPQCompressionRatio         float64                          `json:"ivfpq_compression_ratio"`
	RaBitQOrthogonalityMaxErr     float64                          `json:"rabitq_orthogonality_max_err"`
	HybridRRFTopDocumentID        string                           `json:"hybrid_rrf_top_document_id"`
	HybridRRFResultCount          int                              `json:"hybrid_rrf_result_count"`
	AllCertified                  bool                             `json:"all_certified"`
}

type wave6RAGStructuredOut struct {
	Approved bool   `json:"approved"`
	Reviewer string `json:"reviewer"`
	TopDoc   string `json:"top_doc"`
	RRFHits  int    `json:"rrf_hits"`
}

// VerifyDirectedHoTTOctagonBuchiAndRAG executes the full Wave 6 formal verification, MCP v0.2.0 capability
// sandbox + elicitation + structured output, and Vector v0.2.0 IVF-PQ / RaBitQ / RRF hybrid retrieval suite.
func VerifyDirectedHoTTOctagonBuchiAndRAG(ctx context.Context) (*DirectedHoTTOctagonBuchiRAGReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. Gentzen v0.7.0: Riehl-Shulman Directed / Simplicial HoTT (Delta^1, Segal inner-horn filler, Rezk, Yoneda).
	dhott, err := gentzen.VerifyDirectedHoTTSuite()
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: VerifyDirectedHoTTSuite: %w", err)
	}
	if !dhott.AllChecksPassed {
		return nil, errors.New("ai/wave6: DirectedHoTTSuite checks did not all pass")
	}

	// 2. AbsInterp v0.2.0: Mine Relational Octagon Domain proving total conservation x + y == 1000 across loop widening.
	octRep, err := absinterp.VerifyConservationLoopOctagon(1000, 10, 25)
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: VerifyConservationLoopOctagon: %w", err)
	}
	if !octRep.OctagonConservationCertified || !octRep.OctagonAccountBoundsCertified || octRep.IntervalConservationCertified {
		return nil, fmt.Errorf("ai/wave6: unexpected octagon conservation report: %+v", octRep)
	}

	// 3. Buchi v0.2.0: LTL -> Buchi + NDFS certifying fair settlement liveness & synthesizing unfair starvation lasso.
	livRep, err := buchi.VerifySettlementLivenessSuite()
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: VerifySettlementLivenessSuite: %w", err)
	}
	if !livRep.AllChecksPassed || livRep.UnfairStarvationLasso == nil {
		return nil, fmt.Errorf("ai/wave6: unexpected settlement liveness report: %+v", livRep)
	}

	// 4. Vector v0.2.0: IVF-PQ + RaBitQ 1-bit POPCNT + Reciprocal Rank Fusion (RRF).
	const dim = 16
	corpus := make([]vector.Record, 0, 12)
	docNames := []string{
		"doc-directed-hott",
		"doc-octagon-conservation",
		"doc-buchi-liveness",
		"doc-mcp-capabilities",
		"doc-rabitq-popcnt",
		"doc-ivfpq-adc",
		"doc-frost-schnorr",
		"doc-bfv-simd",
		"doc-halo-ipa",
		"doc-frtb-pillar1",
		"doc-nodal-dg",
		"doc-mgrit-parareal",
	}
	for i, id := range docNames {
		vec := make([]float32, dim)
		vec[i%dim] = 1.0
		vec[(i+3)%dim] = 0.35
		vec[(i+7)%dim] = -0.20
		corpus = append(corpus, vector.Record{
			ID:       id,
			Vector:   vec,
			Metadata: map[string]string{"topic": id},
		})
	}
	queryVec := make([]float32, dim)
	copy(queryVec, corpus[0].Vector)

	ivfIdx, err := vector.NewIVFPQIndex(vector.IVFPQConfig{
		Dimension:   dim,
		Metric:      vector.MetricCosine,
		NList:       4,
		M:           4,
		KSub:        8,
		KMeansIters: 12,
		Seed:        20261115,
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: NewIVFPQIndex: %w", err)
	}
	if err := ivfIdx.TrainAndAdd(corpus); err != nil {
		return nil, fmt.Errorf("ai/wave6: IVFPQ TrainAndAdd: %w", err)
	}
	ivfHits, err := ivfIdx.SearchADC(queryVec, 4, 5, nil)
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: IVFPQ SearchADC: %w", err)
	}
	compStats := ivfIdx.CompressionStats()

	rabitqIdx, err := vector.NewRaBitQIndex(vector.RaBitQConfig{
		Dimension:        dim,
		Metric:           vector.MetricCosine,
		Seed:             20261115,
		QueryBits:        4,
		KeepExactVectors: true,
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: NewRaBitQIndex: %w", err)
	}
	if err := rabitqIdx.Build(corpus); err != nil {
		return nil, fmt.Errorf("ai/wave6: RaBitQ Build: %w", err)
	}
	rabitqHits, err := rabitqIdx.Search(queryVec, 5, 2, nil)
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: RaBitQ Search: %w", err)
	}
	orthoErr := rabitqIdx.MaxOrthogonalityError()

	rrfFused := vector.FuseReciprocalRank(60, ivfHits, rabitqHits)
	if len(rrfFused) == 0 || rrfFused[0].ID != "doc-directed-hott" {
		return nil, fmt.Errorf("ai/wave6: unexpected RRF top result: %+v", rrfFused)
	}

	// 5. MCP v0.2.0: HMAC-SHA256 CapabilityToken attenuation, server->client Elicitation, & Structured Tool Output.
	capSecret := []byte("rawgo-wave6-ai-mcp-capability-secret-32b!")
	now := time.Now()
	rootCap, err := mcp.NewCapabilityToken(capSecret, mcp.CapabilityToken{
		Principal:                  "agent-orchestrator",
		IssuedAtUnix:               now.Add(-time.Minute).Unix(),
		ExpiresAtUnix:              now.Add(10 * time.Minute).Unix(),
		AllowedTools:               []string{"rag.hybrid_verify", "rag.read_status"},
		AllowedResourceURIPrefixes: []string{"rawgo://formal/"},
		MaxCalls:                   4,
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: NewCapabilityToken: %w", err)
	}
	childCap, err := mcp.AttenuateCapabilityToken(capSecret, rootCap, mcp.CapabilityToken{
		Principal:                  "agent-verifier-worker",
		ExpiresAtUnix:              now.Add(5 * time.Minute).Unix(),
		AllowedTools:               []string{"rag.hybrid_verify"},
		AllowedResourceURIPrefixes: []string{"rawgo://formal/proofs/"},
		MaxCalls:                   2,
	})
	if err != nil {
		return nil, fmt.Errorf("ai/wave6: AttenuateCapabilityToken: %w", err)
	}
	_, escErr := mcp.AttenuateCapabilityToken(capSecret, childCap, mcp.CapabilityToken{
		ExpiresAtUnix: now.Add(5 * time.Minute).Unix(),
		AllowedTools:  []string{"admin.drop_index"},
		MaxCalls:      1,
	})
	escalationRejected := errors.Is(escErr, mcp.ErrCapabilityEscalation)
	if !escalationRejected {
		return nil, fmt.Errorf("ai/wave6: expected ErrCapabilityEscalation, got %v", escErr)
	}

	mcpSrv := mcp.NewServer(mcp.ServerConfig{
		Name:    "rawgo-ai-wave6-mcp",
		Version: "0.2.0",
	})
	mcp.WithCapabilityGuard(mcpSrv, capSecret)

	outSchema := &mcp.Schema{
		Type: "object",
		Properties: map[string]*mcp.Schema{
			"approved": {Type: "boolean"},
			"reviewer": {Type: "string"},
			"top_doc":  {Type: "string"},
			"rrf_hits": {Type: "integer"},
		},
		Required: []string{"approved", "reviewer", "top_doc", "rrf_hits"},
	}
	if err := mcpSrv.RegisterTool(mcp.Tool{
		Name:         "rag.hybrid_verify",
		Description:  "Executes capability-guarded formal RAG verification with user elicitation",
		InputSchema:  &mcp.Schema{Type: "object"},
		OutputSchema: outSchema,
	}, func(toolCtx context.Context, cc *mcp.CallContext, _ map[string]any) (*mcp.CallToolResult, error) {
		elicitRes, eErr := cc.Elicit(toolCtx, mcp.ElicitationRequest{
			Message: "Approve formal Directed-HoTT + Octagon + Buchi verification certificate?",
			RequestedSchema: &mcp.Schema{
				Type: "object",
				Properties: map[string]*mcp.Schema{
					"approved": {Type: "boolean"},
					"reviewer": {Type: "string"},
				},
				Required: []string{"approved", "reviewer"},
			},
		})
		if eErr != nil {
			return nil, eErr
		}
		approved, _ := elicitRes.Content["approved"].(bool)
		reviewer, _ := elicitRes.Content["reviewer"].(string)
		return mcp.NewStructuredResult(wave6RAGStructuredOut{
			Approved: approved && elicitRes.Action == mcp.ElicitationAccept,
			Reviewer: reviewer,
			TopDoc:   rrfFused[0].ID,
			RRFHits:  len(rrfFused),
		})
	}); err != nil {
		return nil, fmt.Errorf("ai/wave6: RegisterTool rag.hybrid_verify: %w", err)
	}
	_ = mcpSrv.RegisterTool(mcp.Tool{
		Name:        "admin.drop_index",
		Description: "Privileged tool denied to attenuated worker token",
		InputSchema: &mcp.Schema{Type: "object"},
	}, func(_ context.Context, _ *mcp.CallContext, _ map[string]any) (*mcp.CallToolResult, error) {
		return mcp.NewTextResult("dropped"), nil
	})

	cliPipe, srvPipe := mcp.NewMemoryPipePair()
	srvCtx, srvCancel := context.WithCancel(ctx)
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = mcpSrv.ServeIO(srvCtx, srvPipe, srvPipe)
	}()

	elicitAccepted := false
	mcpCli, err := mcp.DialIO(ctx, cliPipe, cliPipe, mcp.ClientConfig{
		ElicitationHandler: func(_ context.Context, req mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
			if req.Message == "" {
				return nil, errors.New("empty elicitation message")
			}
			elicitAccepted = true
			return &mcp.ElicitationResult{
				Action: mcp.ElicitationAccept,
				Content: map[string]any{
					"approved": true,
					"reviewer": "secops-formal-auditor",
				},
			}, nil
		},
	})
	if err != nil {
		_ = cliPipe.Close()
		_ = srvPipe.Close()
		srvCancel()
		<-srvDone
		return nil, fmt.Errorf("ai/wave6: mcp.DialIO: %w", err)
	}

	guardedCtx := mcp.WithCapabilityToken(ctx, childCap)
	toolRes, callErr := mcpCli.CallTool(guardedCtx, "rag.hybrid_verify", map[string]any{})
	_, forbiddenErr := mcpCli.CallTool(guardedCtx, "admin.drop_index", map[string]any{})

	_ = mcpCli.Close()
	_ = srvPipe.Close()
	srvCancel()
	<-srvDone

	if callErr != nil {
		return nil, fmt.Errorf("ai/wave6: CallTool(rag.hybrid_verify) failed: %w", callErr)
	}
	if err := mcp.ValidateStructuredOutput(outSchema, toolRes.StructuredContent); err != nil {
		return nil, fmt.Errorf("ai/wave6: structured output schema validation failed: %w", err)
	}
	forbiddenDenied := forbiddenErr != nil

	return &DirectedHoTTOctagonBuchiRAGReport{
		DirectedHoTT:                dhott,
		OctagonConservation:         octRep,
		SettlementLiveness:          livRep,
		MCPCapabilityAttenuated:     childCap.ParentID == rootCap.TokenID,
		MCPEscalationRejected:       escalationRejected,
		MCPForbiddenToolDenied:      forbiddenDenied,
		MCPElicitationAccepted:      elicitAccepted,
		MCPStructuredOutputVerified: toolRes.StructuredContent != nil,
		IVFPQCompressionRatio:       compStats.CompressionRatio,
		RaBitQOrthogonalityMaxErr:   orthoErr,
		HybridRRFTopDocumentID:      rrfFused[0].ID,
		HybridRRFResultCount:        len(rrfFused),
		AllCertified: dhott.AllChecksPassed &&
			octRep.OctagonConservationCertified &&
			livRep.AllChecksPassed &&
			escalationRejected &&
			forbiddenDenied &&
			elicitAccepted &&
			toolRes.StructuredContent != nil &&
			rrfFused[0].ID == "doc-directed-hott",
	}, nil
}
