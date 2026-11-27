package protocol

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/ldpc"
	"github.com/ericsonweah/rawgo/primitives/polar"
)

// QCLDPCCASCLPolarGraphQLWave10Report summarizes the Wave 10 Protocol verification suite across:
//   - ldpc v0.2.0: IEEE 802.11n Quasi-Cyclic LDPC (648, 324) systematic encoder, Tanner girth >= 6,
//     and TDMP / Layered Normalized Min-Sum decoding speedup over flooding belief propagation
//   - polar v0.2.0: 5G NR-grade CRC-Aided Successive Cancellation List (CA-SCL) Polar Codec (N=256, K=128, CRC-16, L=8)
//     with Gaussian Approximation channel design & Path-Cloning lazy copy-on-write
//   - graphql v0.2.0: Query Complexity / Alias / Depth / Cycle Security Analyzer, Automatic Persisted Queries (APQ v1),
//     and Incremental Delivery (@defer) streaming patches
type QCLDPCCASCLPolarGraphQLWave10Report struct {
	LDPCVersion                     string  `json:"ldpc_version"`
	PolarVersion                    string  `json:"polar_version"`
	GraphQLVersion                  string  `json:"graphql_version"`
	QCLDPCCodeLengthN               int     `json:"qc_ldpc_code_length_n"`
	QCLDPCDimensionK                int     `json:"qc_ldpc_dimension_k"`
	QCLDPCTannerGirth               int     `json:"qc_ldpc_tanner_girth"`
	QCLDPCUncodedChannelErrors      int     `json:"qc_ldpc_uncoded_channel_errors"`
	QCLDPCLayeredDecodedErrors      int     `json:"qc_ldpc_layered_decoded_errors"`
	QCLDPCLayeredSpeedupRatio       float64 `json:"qc_ldpc_layered_speedup_ratio"`
	PolarBlockLengthN               int     `json:"polar_block_length_n"`
	PolarDimensionK                 int     `json:"polar_dimension_k"`
	PolarListSizeL                  int     `json:"polar_list_size_l"`
	PolarCRCPassed                  bool    `json:"polar_crc_passed"`
	PolarLazyClonesSaved            int     `json:"polar_lazy_clones_saved"`
	PolarRecoveredExactOK           bool    `json:"polar_recovered_exact_ok"`
	GraphQLValidComplexityCost      int     `json:"graphql_valid_complexity_cost"`
	GraphQLOverBudgetBlocked        bool    `json:"graphql_over_budget_blocked"`
	GraphQLFragmentCycleBlocked     bool    `json:"graphql_fragment_cycle_blocked"`
	GraphQLAPQMissThenHitVerified   bool    `json:"graphql_apq_miss_then_hit_verified"`
	GraphQLDeferInitialHasNext      bool    `json:"graphql_defer_initial_has_next"`
	GraphQLDeferPatchCount          int     `json:"graphql_defer_patch_count"`
	AllCertified                    bool    `json:"all_certified"`
}

// ProbeQCLDPCCASCLPolarAndGraphQLSuite executes the Wave 10 Protocol verification suite.
func ProbeQCLDPCCASCLPolarAndGraphQLSuite(ctx context.Context) (*QCLDPCCASCLPolarGraphQLWave10Report, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. ldpc v0.2.0: IEEE 802.11n QC-LDPC (N=648, K=324, Z=27) Layered Normalized Min-Sum vs Flooding
	ldpcCodec, err := ldpc.NewStandardQCLDPCCodec("1/2", 27)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: NewStandardQCLDPCCodec: %w", err)
	}
	girth := ldpc.ComputeTannerGirth(ldpcCodec.ParityCheckMatrix())

	ebn0dB := 3.1
	esn0 := ldpcCodec.Rate() * math.Pow(10.0, ebn0dB/10.0)
	sigma := 1.0 / math.Sqrt(2.0*esn0)
	llrScale := 2.0 / (sigma * sigma)
	rng := rand.New(rand.NewSource(424242))

	const numFrames = 24
	uncodedErrs := 0
	layeredDecodedErrs := 0
	totalLayeredIters := 0
	totalFloodingIters := 0
	llr := make([]float64, ldpcCodec.CodeLengthN())
	msg := make([]uint8, ldpcCodec.DimensionK())

	for f := 0; f < numFrames; f++ {
		for i := range msg {
			msg[i] = uint8(rng.Intn(2))
		}
		cw, err := ldpcCodec.Encode(msg)
		if err != nil {
			return nil, fmt.Errorf("protocol/wave10: ldpc.Encode: %w", err)
		}
		if ldpcCodec.CheckSyndrome(cw) != 0 {
			return nil, fmt.Errorf("protocol/wave10: non-zero syndrome on fresh QC-LDPC codeword")
		}
		for j, bit := range cw {
			bpsk := 1.0
			if bit == 1 {
				bpsk = -1.0
			}
			y := bpsk + sigma*rng.NormFloat64()
			if (y < 0 && bit == 0) || (y >= 0 && bit == 1) {
				uncodedErrs++
			}
			llr[j] = llrScale * y
		}
		resLayered, err := ldpcCodec.DecodeLayeredMinSum(llr, 0.75, 30)
		if err != nil {
			return nil, fmt.Errorf("protocol/wave10: DecodeLayeredMinSum: %w", err)
		}
		for j := range cw {
			if resLayered.Codeword[j] != cw[j] {
				layeredDecodedErrs++
			}
		}
		resFlood, err := ldpcCodec.DecodeFloodingMinSum(llr, 0.75, 60)
		if err != nil {
			return nil, fmt.Errorf("protocol/wave10: DecodeFloodingMinSum: %w", err)
		}
		if resLayered.Converged && resFlood.Converged {
			totalLayeredIters += resLayered.Iterations
			totalFloodingIters += resFlood.Iterations
		}
	}
	speedup := 1.0
	if totalLayeredIters > 0 {
		speedup = float64(totalFloodingIters) / float64(totalLayeredIters)
	}

	// 2. polar v0.2.0: Systematic CA-SCL Polar (N=256, K=128, CRC-16, L=8, Gaussian Approximation)
	polarCodec, err := polar.NewCASCLPolarCodec(polar.CASCLPolarConfig{
		N:            256,
		K:            128,
		CRCBits:      polar.CRC16,
		Construction: polar.ConstructionGA,
		DesignSNRdB:  2.5,
		Systematic:   true,
	})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: NewCASCLPolarCodec: %w", err)
	}
	polarMsg := make([]uint8, 128)
	for i := range polarMsg {
		polarMsg[i] = uint8(rng.Intn(2))
	}
	polarCW, err := polarCodec.Encode(polarMsg)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: polar.Encode: %w", err)
	}
	polarLLR := make([]float64, 256)
	polarSigma := 0.55
	polarScale := 2.0 / (polarSigma * polarSigma)
	for j, bit := range polarCW {
		bpsk := 1.0
		if bit == 1 {
			bpsk = -1.0
		}
		polarLLR[j] = polarScale * (bpsk + polarSigma*rng.NormFloat64())
	}
	polarRes, err := polarCodec.DecodeCASCL(polarLLR, 8)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: DecodeCASCL: %w", err)
	}
	polarExactOK := polarRes.CRCPassed && bytes.Equal(polarRes.MessageBits, polarMsg) && bytes.Equal(polarRes.Codeword, polarCW)

	// 3. graphql v0.2.0: Security Analyzer + APQ v1 + Incremental @defer
	metricsType := graphql.NewObject(graphql.ObjectConfig{
		Name: "EdgeMetrics",
		Fields: graphql.FieldMap{
			"p99Micros": {Type: graphql.NewNonNull(graphql.GraphQLInt)},
			"fecGainDb": {Type: graphql.NewNonNull(graphql.GraphQLFloat)},
		},
	})
	routeType := graphql.NewObject(graphql.ObjectConfig{
		Name: "RouteNode",
		Fields: graphql.FieldMap{
			"id":     {Type: graphql.NewNonNull(graphql.GraphQLID)},
			"region": {Type: graphql.NewNonNull(graphql.GraphQLString)},
			"diagnostics": {
				Type: graphql.GraphQLString,
				Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
					src := p.Source.(map[string]any)
					return fmt.Sprintf("QUIC+QC-LDPC healthy in %v", src["region"]), nil
				},
			},
			"metrics": {
				Type: metricsType,
				Resolve: func(_ context.Context, _ graphql.ResolveParams) (any, error) {
					return map[string]any{"p99Micros": 420, "fecGainDb": 4.8}, nil
				},
			},
		},
	})
	queryType := graphql.NewObject(graphql.ObjectConfig{
		Name: "Query",
		Fields: graphql.FieldMap{
			"route": {
				Type: routeType,
				Args: graphql.ArgumentConfigMap{"id": {Type: graphql.NewNonNull(graphql.GraphQLID)}},
				Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
					return map[string]any{"id": fmt.Sprint(p.Args["id"]), "region": "us-east-va"}, nil
				},
			},
			"routes": {
				Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(routeType))),
				Args: graphql.ArgumentConfigMap{"first": {Type: graphql.GraphQLInt, DefaultValue: 4}},
				Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
					n := 2
					if f, ok := p.Args["first"].(int); ok && f > 0 && f <= 10 {
						n = f
					}
					out := make([]map[string]any, n)
					for i := 0; i < n; i++ {
						out[i] = map[string]any{"id": fmt.Sprintf("r-%d", i+1), "region": "eu-central-fra"}
					}
					return out, nil
				},
			},
		},
	})
	schema, err := graphql.NewSchema(graphql.SchemaConfig{Query: queryType, MaxDepth: 10})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: graphql.NewSchema: %w", err)
	}

	secPolicy := graphql.QuerySecurityPolicy{
		MaxDepth:           5,
		MaxAliases:         4,
		MaxDirectives:      4,
		MaxRootFields:      3,
		MaxComplexity:      120,
		DefaultFieldWeight: 1,
		FieldWeights: map[string]int{
			"Query.routes":      3,
			"RouteNode.metrics": 5,
		},
	}
	validQuery := `query ListRoutes($n: Int = 5) { primary: routes(first: $n) { id region metrics { p99Micros } } }`
	secRep, err := graphql.AnalyzeQuerySecurity(schema, validQuery, "ListRoutes", nil, secPolicy)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: AnalyzeQuerySecurity valid failed: %w", err)
	}
	_, overErr := graphql.AnalyzeQuerySecurity(schema, validQuery, "ListRoutes", map[string]any{"n": 40}, secPolicy)
	overBlocked := overErr != nil && strings.Contains(overErr.Error(), "MaxComplexity")

	cycleQuery := `query { route(id: "r1") { ...A } } fragment A on RouteNode { id ...B } fragment B on RouteNode { region ...A }`
	_, cycErr := graphql.AnalyzeQuerySecurity(schema, cycleQuery, "", nil, secPolicy)
	cycleBlocked := cycErr != nil && strings.Contains(cycErr.Error(), "within itself")

	// APQ v1: miss -> register -> hash-only hit
	apqStore := graphql.NewAPQStore(32)
	apqQuery := `query GetRoute($id: ID!) { route(id: $id) { id region } }`
	apqHash := graphql.ComputeQuerySHA256(apqQuery)
	missResp := graphql.ExecuteWithAPQ(ctx, schema, apqStore, graphql.Request{
		Variables:  map[string]any{"id": "edge-01"},
		Extensions: graphql.WithAPQExtension(apqHash),
	})
	regResp := graphql.ExecuteWithAPQ(ctx, schema, apqStore, graphql.Request{
		Query:      apqQuery,
		Variables:  map[string]any{"id": "edge-01"},
		Extensions: graphql.WithAPQExtension(apqHash),
	})
	hitResp := graphql.ExecuteWithAPQ(ctx, schema, apqStore, graphql.Request{
		Variables:  map[string]any{"id": "edge-02"},
		Extensions: graphql.WithAPQExtension(apqHash),
	})
	apqVerified := missResp.HasErrors() && !regResp.HasErrors() && !hitResp.HasErrors() && apqStore.Stats().Hits == 1

	// Incremental @defer delivery
	deferQuery := `
		query StreamEdge {
			route(id: "edge-99") {
				id
				region
				... @defer(label: "diagPatch") {
					diagnostics
				}
				... @defer(label: "metricsPatch") {
					metrics { p99Micros fecGainDb }
				}
			}
		}
	`
	initPayload, patchesCh, err := graphql.ExecuteIncrementalDefer(ctx, schema, graphql.Request{
		Query:         deferQuery,
		OperationName: "StreamEdge",
	})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: ExecuteIncrementalDefer: %w", err)
	}
	patchCount := 0
	for p := range patchesCh {
		if len(p.Errors) > 0 {
			return nil, fmt.Errorf("protocol/wave10: unexpected @defer patch error: %+v", p.Errors)
		}
		patchCount++
	}

	allOK := girth >= 6 &&
		uncodedErrs > 0 &&
		layeredDecodedErrs == 0 &&
		speedup > 1.3 &&
		polarExactOK &&
		polarRes.LazyClonesSaved > 0 &&
		overBlocked &&
		cycleBlocked &&
		apqVerified &&
		initPayload.HasNext &&
		patchCount == 2

	return &QCLDPCCASCLPolarGraphQLWave10Report{
		LDPCVersion:                   "v0.2.0",
		PolarVersion:                  "v0.2.0",
		GraphQLVersion:                "v0.3.0",
		QCLDPCCodeLengthN:             ldpcCodec.CodeLengthN(),
		QCLDPCDimensionK:              ldpcCodec.DimensionK(),
		QCLDPCTannerGirth:             girth,
		QCLDPCUncodedChannelErrors:    uncodedErrs,
		QCLDPCLayeredDecodedErrors:    layeredDecodedErrs,
		QCLDPCLayeredSpeedupRatio:     speedup,
		PolarBlockLengthN:             polarCodec.N(),
		PolarDimensionK:               polarCodec.K(),
		PolarListSizeL:                8,
		PolarCRCPassed:                polarRes.CRCPassed,
		PolarLazyClonesSaved:          polarRes.LazyClonesSaved,
		PolarRecoveredExactOK:         polarExactOK,
		GraphQLValidComplexityCost:    secRep.Complexity,
		GraphQLOverBudgetBlocked:      overBlocked,
		GraphQLFragmentCycleBlocked:   cycleBlocked,
		GraphQLAPQMissThenHitVerified: apqVerified,
		GraphQLDeferInitialHasNext:    initPayload.HasNext,
		GraphQLDeferPatchCount:        patchCount,
		AllCertified:                  allOK,
	}, nil
}
