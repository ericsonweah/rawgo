package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/dkg"
	"github.com/ericsonweah/rawgo/primitives/entropy"
	"github.com/ericsonweah/rawgo/primitives/fountain"
	"github.com/ericsonweah/rawgo/primitives/netcalc"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/succinct"
)

// ObliviousCloudReport summarizes a full verification cycle across all 9 Oblivious Cloud & Formal primitives.
type ObliviousCloudReport struct {
	EnclaveID                string  `json:"enclave_id"`
	PathORAMVerified         bool    `json:"path_oram_verified"`
	TwoServerPIRBlock        string  `json:"two_server_pir_block"`
	SSEMatchedDocs           int     `json:"sse_matched_docs"`
	DKGQualifiedDealers      int     `json:"dkg_qualified_dealers"`
	DKGDisqualifiedNode      int     `json:"dkg_disqualified_node"`
	ThresholdSchnorrValid    bool    `json:"threshold_schnorr_valid"`
	SessionTypesDual         bool    `json:"session_types_dual"`
	StrongBisimulationValid  bool    `json:"strong_bisimulation_valid"`
	CSPFailuresRefined       bool    `json:"csp_failures_refined"`
	DBMClosureConsistent     bool    `json:"dbm_closure_consistent"`
	LoopBoundsSafe           bool    `json:"loop_bounds_safe"`
	PBOOEndToEndDelaySec     float64 `json:"pboo_end_to_end_delay_sec"`
	PBOOReductionPct         float64 `json:"pboo_reduction_pct"`
	WFQFirstPacketID         string  `json:"wfq_first_packet_id"`
	FountainRecoveredExact   bool    `json:"fountain_recovered_exact"`
	Hamming74CorrectedNibble uint8   `json:"hamming74_corrected_nibble"`
	RANSCompressionRatio     float64 `json:"rans_compression_ratio"`
	EliasFanoNextGEQ         uint64  `json:"elias_fano_next_geq"`
	WaveletTreeQuantileMed   int     `json:"wavelet_tree_quantile_med"`
	NexosEpoch               string  `json:"nexos_epoch"`
}

// ObliviousCloudPlatform coordinates the 9 RawGo primitives for zero-knowledge oblivious storage & formal protocols.
type ObliviousCloudPlatform struct {
	mu          sync.RWMutex
	enclaveID   string
	nexosSrv    *nexosjs.Server
	lastReport  ObliviousCloudReport
	rotations   int
}

// NewObliviousCloudPlatform initializes the Zero-Knowledge Oblivious Cloud & Formal Protocol Mesh.
func NewObliviousCloudPlatform() (*ObliviousCloudPlatform, error) {
	oc := &ObliviousCloudPlatform{
		enclaveID: "SOVEREIGN-OBLIVIOUS-ENCLAVE-01",
	}
	if err := oc.setupNexosRoutes(); err != nil {
		return nil, err
	}
	if _, err := oc.ExecuteObliviousCycle(context.Background()); err != nil {
		return nil, err
	}
	return oc, nil
}

// ExecuteObliviousCycle runs an end-to-end verification across all 9 Oblivious Cloud & Formal primitives.
func (oc *ObliviousCloudPlatform) ExecuteObliviousCycle(ctx context.Context) (ObliviousCloudReport, error) {
	oc.mu.Lock()
	defer oc.mu.Unlock()
	oc.rotations++

	// 1. Stefanov Path ORAM, 2-Server XOR PIR & Curtmola Trapdoor SSE (primitives/oram)
	tree := oram.NewPathORAM(4, 4, 16, 32)
	secretPayload := []byte("enclave-key-0007")
	_, traceW, err := tree.Access(true, 7, secretPayload)
	if err != nil {
		return ObliviousCloudReport{}, fmt.Errorf("path oram write: %w", err)
	}
	readBack, traceR, err := tree.Access(false, 7, nil)
	if err != nil {
		return ObliviousCloudReport{}, fmt.Errorf("path oram read: %w", err)
	}
	oramOK := bytes.Equal(readBack, secretPayload) && traceR.AccessedLeaf == traceW.NewLeaf

	pirDB := [][]byte{
		[]byte("shard-0-alpha-00"),
		[]byte("shard-1-bravo-11"),
		[]byte("shard-2-charlie2"),
		[]byte("shard-3-delta-33"),
	}
	q0, q1, err := oram.GenerateTwoServerPIRQueries(len(pirDB), 2)
	if err != nil {
		return ObliviousCloudReport{}, fmt.Errorf("pir queries: %w", err)
	}
	pirBlock := oram.ReconstructPIRBlock(oram.AnswerPIRQuery(pirDB, q0), oram.AnswerPIRQuery(pirDB, q1))

	sse := oram.NewSSEIndex()
	td := oram.DeriveSSETrapdoor([]byte("0123456789abcdef0123456789abcdef"), "classification:sovereign")
	sse.AddEncryptedPosting(td, "vault-doc-101")
	sse.AddEncryptedPosting(td, "vault-doc-202")
	sseDocs := sse.SearchTrapdoor(td)

	// 2. Dealerless Joint-Feldman DKG & 3-of-5 Threshold Schnorr Signatures (primitives/dkg)
	grp := dkg.DefaultSafePrimeGroup()
	dkgRes, err := dkg.RunJointFeldmanDKG(grp, 3, 5, map[int]bool{4: true})
	if err != nil {
		return ObliviousCloudReport{}, fmt.Errorf("joint feldman dkg: %w", err)
	}
	subset := []dkg.DKGParticipantShare{
		dkgRes.ParticipantShares[0],
		dkgRes.ParticipantShares[2],
		dkgRes.ParticipantShares[4],
	}
	msg := []byte("RawGo-Oblivious-Enclave-Attestation-2026")
	schnorrSig, err := dkg.ThresholdSignSchnorr(grp, dkgRes.JointPublicKey, 3, subset, msg)
	if err != nil {
		return ObliviousCloudReport{}, fmt.Errorf("threshold schnorr sign: %w", err)
	}
	schnorrValid := dkg.VerifySchnorrSignature(grp, dkgRes.JointPublicKey, msg, schnorrSig)

	// 3. Multiparty Session Types, Strong Bisimulation & Hoare CSP Refinement (primitives/sessiontype)
	steps := []sessiontype.GlobalInteraction{
		{From: "Client", To: "Enclave", Label: "ORAMRequest", Payload: "EncryptedPath"},
		{From: "Enclave", To: "Client", Label: "ORAMResponse", Payload: "ReRandomizedStash"},
	}
	clientST, _ := sessiontype.ProjectGlobalProtocol(steps, "Client")
	enclaveST, _ := sessiontype.ProjectGlobalProtocol(steps, "Enclave")
	stDual := sessiontype.AreDual(clientST, enclaveST)

	ltsSpec := &sessiontype.LTS{
		Initial: "p0",
		Transitions: []sessiontype.Transition{
			{From: "p0", Action: "attest", To: "p1"},
			{From: "p1", Action: "read", To: "p2"},
			{From: "p1", Action: "write", To: "p3"},
		},
	}
	ltsImpl := &sessiontype.LTS{
		Initial: "q0",
		Transitions: []sessiontype.Transition{
			{From: "q0", Action: "attest", To: "q1"},
			{From: "q1", Action: "read", To: "q2"},
			{From: "q1", Action: "write", To: "q3"},
		},
	}
	bisimOK := sessiontype.AreStronglyBisimilar(ltsSpec, ltsImpl)
	cspRep := sessiontype.CheckCSPRefinement(ltsSpec, ltsImpl, 4)

	// 4. Abstract Interpretation: Relational DBM Zone Closure & Widening/Narrowing Fixpoint (primitives/absinterp)
	dbm := absinterp.NewDBM([]string{"i", "j", "k"})
	dbm.SetIntervalBounds("i", absinterp.NewInterval(0, 10))
	dbm.AddDiffConstraint("j", "i", 3)
	dbm.AddDiffConstraint("i", "j", -1)
	dbm.AddDiffConstraint("k", "j", 2)
	dbm.AddDiffConstraint("j", "k", -2)
	dbmOK := dbm.CloseFloydWarshall()

	loopRep := absinterp.AnalyzeLoopFixpoint(absinterp.LoopAnalysisSpec{
		IndexVar:       "i",
		InitLow:        0,
		InitHigh:       0,
		GuardUpperExcl: 64,
		StepLow:        1,
		StepHigh:       1,
		ArrayLengths:   map[string]int64{"oram_stash": 68},
		AccessOffsets:  map[string]int64{"oram_stash": 4},
	})

	// 5. Network Calculus: Min-Plus Pay-Bursts-Only-Once & Parekh-Gallager WFQ (primitives/netcalc)
	arrival := netcalc.ArrivalCurve{BurstSigma: 100_000, RateRho: 2_000_000}
	hops := []netcalc.ServiceCurve{
		{RateR: 10_000_000, LatencyT: 0.002},
		{RateR: 10_000_000, LatencyT: 0.002},
		{RateR: 10_000_000, LatencyT: 0.002},
		{RateR: 10_000_000, LatencyT: 0.002},
	}
	pbooCmp, err := netcalc.ComparePayBurstsOnlyOnce(arrival, hops)
	if err != nil {
		return ObliviousCloudReport{}, fmt.Errorf("netcalc pboo: %w", err)
	}
	wfq := netcalc.NewWFQScheduler()
	wfq.RegisterFlow("bulk-sync", 1.0)
	wfq.RegisterFlow("enclave-rpc", 4.0)
	wfq.Enqueue("bulk-pkt-1", "bulk-sync", 1000, 0.0)
	wfq.Enqueue("enclave-pkt-1", "enclave-rpc", 400, 0.0)
	firstPkt, _ := wfq.Dequeue()

	// 6. Rateless Luby Transform Fountain Codes & Hamming(7,4) Syndrome Decoder (primitives/fountain)
	fountainPayload := bytes.Repeat([]byte("RawGo-Oblivious-Cloud-Rateless-LT-2026!"), 12)
	ltEnc, err := fountain.NewLTEncoder(fountainPayload, 32, 0.1, 0.05)
	if err != nil {
		return ObliviousCloudReport{}, fmt.Errorf("lt encoder: %w", err)
	}
	ltDec, err := fountain.NewLTDecoder(ltEnc.K, ltEnc.BlockSize, ltEnc.OrigLen)
	if err != nil {
		return ObliviousCloudReport{}, fmt.Errorf("lt decoder: %w", err)
	}
	for step := 1; step <= ltEnc.K*4; step++ {
		drop := ltEnc.NextDroplet(uint64(step) * 1337)
		if step%4 == 0 {
			continue
		}
		if ltDec.Absorb(drop) {
			break
		}
	}
	ltRecovered, err := ltDec.Reconstruct()
	if err != nil {
		return ObliviousCloudReport{}, fmt.Errorf("lt reconstruct: %w", err)
	}
	cw := fountain.Hamming74Encode(11)
	corrNib, _, _ := fountain.Hamming74DecodeWithSyndrome(cw ^ (1 << 3))

	// 7. Information-Theoretic LZ77 + rANS Entropy Coding & Succinct Elias-Fano / Wavelet Trees (primitives/entropy, primitives/succinct)
	rawTelemetry := []byte(strings.Repeat("rawgo-oblivious-cloud-rans-succinct-stream|", 24))
	cascaded := entropy.RANSEncode(entropy.LZ77Compress(rawTelemetry))
	compRatio := float64(len(rawTelemetry)) / float64(len(cascaded))

	ef := succinct.EncodeEliasFano([]uint64{3, 7, 19, 42, 105, 512, 1024, 4096})
	geqVal, _, _ := ef.NextGEQ(500)
	wt := succinct.BuildWaveletTree([]int{9, 1, 7, 3, 7, 2, 8, 5, 7, 4})
	medQuantile := wt.RangeQuantile(2, 8, 2)

	report := ObliviousCloudReport{
		EnclaveID:                oc.enclaveID,
		PathORAMVerified:         oramOK,
		TwoServerPIRBlock:        string(pirBlock),
		SSEMatchedDocs:           len(sseDocs),
		DKGQualifiedDealers:      len(dkgRes.QualifiedDealers),
		DKGDisqualifiedNode:      dkgRes.DisqualifiedNodes[0],
		ThresholdSchnorrValid:    schnorrValid,
		SessionTypesDual:         stDual,
		StrongBisimulationValid:  bisimOK,
		CSPFailuresRefined:       cspRep.FailuresRefined,
		DBMClosureConsistent:     dbmOK,
		LoopBoundsSafe:           loopRep.ArrayBoundsSafe,
		PBOOEndToEndDelaySec:     pbooCmp.PBOOEndToEndDelay,
		PBOOReductionPct:         pbooCmp.DelayReductionPct,
		WFQFirstPacketID:         firstPkt.PacketID,
		FountainRecoveredExact:   bytes.Equal(ltRecovered, fountainPayload),
		Hamming74CorrectedNibble: corrNib,
		RANSCompressionRatio:     compRatio,
		EliasFanoNextGEQ:         geqVal,
		WaveletTreeQuantileMed:   medQuantile,
		NexosEpoch:               oc.nexosSrv.Recovery().Current().Epoch,
	}
	oc.lastReport = report
	return report, nil
}

func (oc *ObliviousCloudPlatform) setupNexosRoutes() error {
	plan, err := nexosjs.NewApplicationCompiler(nexosjs.CompilerOptions{
		Name:    "rawgo-sovereign-oblivious-cloud",
		Profile: "production",
		Routes: []nexosjs.RouteSpec{
			{
				ID:         "enclave-oblivious-ram",
				Path:       "/enclaves/:enclaveId/oblivious-ram",
				RenderMode: nexosjs.RenderModeServer,
				Actions: map[string]nexosjs.ActionPolicy{
					"rotateORAMStash": {
						Guard:          "public",
						Ability:        "public",
						Schema:         map[string]any{"required": []string{}},
						ResponseSchema: map[string]any{"required": []string{"rotations"}},
					},
				},
			},
			{
				ID:         "enclave-threshold-dkg",
				Path:       "/enclaves/:enclaveId/threshold-dkg",
				RenderMode: nexosjs.RenderModeServer,
			},
			{
				ID:         "enclave-formal-session",
				Path:       "/enclaves/:enclaveId/formal-session",
				RenderMode: nexosjs.RenderModeServer,
			},
		},
	}).Compile()
	if err != nil {
		return err
	}

	srv, err := nexosjs.NewServer(nexosjs.ServerOptions{
		Manifest:   &plan.Manifest,
		CSRFSecret: []byte("sovereign-oblivious-cloud-nexos-csrf-secret-2026"),
		PrincipalResolver: func(r *http.Request) *nexosjs.Principal {
			return &nexosjs.Principal{
				ID:        "custodian.enclave@rawgo.local",
				TenantID:  "enclave-01",
				Guards:    map[string]bool{"public": true, "session": true},
				Abilities: map[string]bool{"public": true, "*": true},
			}
		},
	})
	if err != nil {
		return err
	}

	sharedLayouts := []nexosjs.LayoutRuntimeBinding{
		{
			ID:             "root",
			SegmentKey:     "root",
			OutletSelector: `[data-nexos-layout-outlet="root"]`,
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				return fmt.Sprintf(`<div data-nexos-layout="root" class="sovereign-oblivious-root"><div data-nexos-layout-outlet="root">%s</div></div>`, childHTML), nil
			},
		},
		{
			ID:             "enclave-shell",
			SegmentKey:     "enclaves/:enclaveId",
			OutletSelector: `[data-nexos-layout-outlet="enclave-shell"]`,
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				enclaveID := nexosjs.EscapeAttribute(ctx.Params["enclaveId"])
				return fmt.Sprintf(
					`<section data-nexos-layout="enclave-shell" data-enclave-id="%s">`+
						`<header>Zero-Knowledge Oblivious Cloud &amp; Formal Protocol Mesh [%s] — Epoch %s</header>`+
						`<div data-nexos-layout-outlet="enclave-shell">%s</div>`+
						`</section>`,
					enclaveID, enclaveID, nexosjs.EscapeHTML(ctx.Generation.Epoch), childHTML,
				), nil
			},
		},
	}

	srv.BindRoute("enclave-oblivious-ram", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			oc.mu.RLock()
			rep := oc.lastReport
			oc.mu.RUnlock()
			return map[string]any{
				"oramOK":   rep.PathORAMVerified,
				"pirBlock": rep.TwoServerPIRBlock,
				"sseCount": rep.SSEMatchedDocs,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="oblivious-ram"><h2>Path ORAM, 2-Server XOR PIR &amp; Trapdoor SSE</h2><p>ORAM Verified: %v | PIR Block: %v | SSE Hits: %v</p></article>`,
				ctx.LoaderData["oramOK"], ctx.LoaderData["pirBlock"], ctx.LoaderData["sseCount"],
			), nil
		},
		Actions: map[string]nexosjs.ActionHandlerFunc{
			"rotateORAMStash": func(ctx *nexosjs.ActionInvocationContext) (map[string]any, error) {
				oc.mu.Lock()
				oc.rotations++
				rot := oc.rotations
				oc.mu.Unlock()
				return map[string]any{"rotations": rot}, nil
			},
		},
	})

	srv.BindRoute("enclave-threshold-dkg", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			oc.mu.RLock()
			rep := oc.lastReport
			oc.mu.RUnlock()
			return map[string]any{
				"qualified": rep.DKGQualifiedDealers,
				"schnorr":   rep.ThresholdSchnorrValid,
				"fountain":  rep.FountainRecoveredExact,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="threshold-dkg"><h2>Joint-Feldman DKG, Threshold Schnorr &amp; Luby Fountain</h2><p>Qualified Dealers: %v | Schnorr Valid: %v | LT Fountain Exact: %v</p></article>`,
				ctx.LoaderData["qualified"], ctx.LoaderData["schnorr"], ctx.LoaderData["fountain"],
			), nil
		},
	})

	srv.BindRoute("enclave-formal-session", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			oc.mu.RLock()
			rep := oc.lastReport
			oc.mu.RUnlock()
			return map[string]any{
				"dual":   rep.SessionTypesDual,
				"bounds": rep.LoopBoundsSafe,
				"pboo":   rep.PBOOEndToEndDelaySec,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="formal-session"><h2>Session-Type Duality, DBM Abstract Interp &amp; Min-Plus NetCalc</h2><p>Dual: %v | Bounds Safe: %v | PBOO Delay: %vs</p></article>`,
				ctx.LoaderData["dual"], ctx.LoaderData["bounds"], ctx.LoaderData["pboo"],
			), nil
		},
	})

	oc.nexosSrv = srv
	return nil
}

// Handler returns the HTTP multiplexer for the Zero-Knowledge Oblivious Cloud platform.
func (oc *ObliviousCloudPlatform) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/oblivious-cloud/status", func(w http.ResponseWriter, r *http.Request) {
		oc.mu.RLock()
		rep := oc.lastReport
		oc.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})
	mux.Handle("/", oc.nexosSrv)
	return mux
}

func main() {
	oc, err := NewObliviousCloudPlatform()
	if err != nil {
		panic(err)
	}
	r := oc.lastReport
	fmt.Printf("=== RawGo Zero-Knowledge Oblivious Cloud, Threshold Crypto & Formal Protocol Mesh (%s) ===\n", r.EnclaveID)
	fmt.Printf("[ORAM/PIR/DKG] Path ORAM: %v | PIR: %q | Joint-Feldman DKG: %d/5 (Disq #%d) | Schnorr: %v\n",
		r.PathORAMVerified, r.TwoServerPIRBlock, r.DKGQualifiedDealers, r.DKGDisqualifiedNode, r.ThresholdSchnorrValid)
	fmt.Printf("[Formal/Abs]   Session-Type Dual: %v | Bisimulation: %v | DBM Closure: %v | Loop Bounds Safe: %v\n",
		r.SessionTypesDual, r.StrongBisimulationValid, r.DBMClosureConsistent, r.LoopBoundsSafe)
	fmt.Printf("[Net/Fountain] PBOO Delay: %.3fs (-%.1f%%) | WFQ First: %s | LT Fountain: %v | rANS Ratio: %.2fx\n",
		r.PBOOEndToEndDelaySec, r.PBOOReductionPct, r.WFQFirstPacketID, r.FountainRecoveredExact, r.RANSCompressionRatio)
}
