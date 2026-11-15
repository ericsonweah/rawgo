package main

import (
	"bytes"
	"context"
	"crypto/hpke"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
)

func cmdPQCORAMInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pqc-oram-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run FIPS 204/205 PQC + MLDSA65-Ed25519/PQ-DPoP/HPKE + RecursivePathORAM + Rényi DP self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "pqc-oram-inspect: pass --self-test to run PQC + Auth PQ-DPoP/HPKE + RecursivePathORAM + Rényi DP certification")
		return 2
	}

	// 1. PQC v0.2.0: ML-DSA-44/65/87 + SLH-DSA-SHA2-128s/128f.
	var seed32 [32]byte
	for i := range seed32 {
		seed32[i] = byte(0x91 ^ (i * 5))
	}
	msg := []byte("rawgo-v1.7.0-pqc-oram-inspect-message")
	ctxStr := "rawgo/cli/pqc-oram-inspect"
	for _, lv := range []pqc.MLDSALevel{pqc.MLDSA44, pqc.MLDSA65, pqc.MLDSA87} {
		kp, err := pqc.DeriveMLDSAKeyPairFromSeed(lv, seed32)
		if err != nil {
			fmt.Fprintf(stderr, "pqc-oram-inspect %s keygen FAILED: %v\n", lv, err)
			return 1
		}
		sig, err := pqc.SignMLDSA(kp, msg, ctxStr, true)
		if err != nil || pqc.VerifyMLDSA(lv, kp.PublicKeyBytes, msg, sig, ctxStr) != nil {
			fmt.Fprintf(stderr, "pqc-oram-inspect %s sign/verify FAILED: %v\n", lv, err)
			return 1
		}
	}
	seed48 := make([]byte, 48)
	for i := range seed48 {
		seed48[i] = byte(0x47 ^ (i * 11))
	}
	for _, ps := range []pqc.SLHDSAParamSet{pqc.SLHDSASHA2_128s, pqc.SLHDSASHA2_128f} {
		skp, err := pqc.GenerateSLHDSAKeyPairFromSeed(ps, seed48)
		if err != nil {
			fmt.Fprintf(stderr, "pqc-oram-inspect %s keygen FAILED: %v\n", ps, err)
			return 1
		}
		ssig, err := pqc.SignSLHDSA(skp, msg, ctxStr, true)
		if err != nil || pqc.VerifySLHDSA(ps, skp.PublicKeyBytes, msg, ssig, ctxStr) != nil {
			fmt.Fprintf(stderr, "pqc-oram-inspect %s sign/verify FAILED: %v\n", ps, err)
			return 1
		}
	}

	// 2. Auth v0.13.0: MLDSA65-Ed25519 Composite JWT + PQ-DPoP + HPKE (MLKEM768-X25519).
	var issSeed, holdSeed [auth.CompositePQSeedSize]byte
	for i := range issSeed {
		issSeed[i] = byte(i + 1)
		holdSeed[i] = byte(200 - i)
	}
	issuerKP, err := auth.DeriveCompositePQKeyPair(issSeed[:])
	if err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect DeriveCompositePQKeyPair FAILED: %v\n", err)
		return 1
	}
	holderKP, err := auth.DeriveCompositePQKeyPair(holdSeed[:])
	if err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect holder DeriveCompositePQKeyPair FAILED: %v\n", err)
		return 1
	}
	now := time.Now().UTC()
	claims := map[string]any{
		"iss": "https://auth.rawgo.local",
		"sub": "cli_pq_inspector",
		"aud": "https://api.rawgo.local",
		"iat": now.Unix(),
		"exp": now.Add(10 * time.Minute).Unix(),
	}
	holderJKT, err := auth.BindCompositePQConfirmationJKT(claims, holderKP)
	if err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect BindCompositePQConfirmationJKT FAILED: %v\n", err)
		return 1
	}
	tok, err := auth.SignCompositePQJWT(issuerKP, claims, &auth.CompositePQSignOptions{Typ: "at+jwt", Deterministic: true})
	if err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect SignCompositePQJWT FAILED: %v\n", err)
		return 1
	}
	if _, err := auth.VerifyCompositePQJWT(tok, issuerKP.PublicKey(), auth.CompositePQVerifyOptions{
		ExpectedIssuer:   "https://auth.rawgo.local",
		ExpectedAudience: "https://api.rawgo.local",
		Now:              func() time.Time { return now.Add(time.Second) },
	}); err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect VerifyCompositePQJWT FAILED: %v\n", err)
		return 1
	}
	nonceSecret := []byte("0123456789abcdef0123456789abcdef")
	srvNonce, _ := auth.IssueDPoPNonce(nonceSecret, now)
	dpopProof, err := auth.CreatePQDPoPProof(holderKP, auth.PQDPoPProofOptions{
		Method:      http.MethodPost,
		TargetURI:   "https://api.rawgo.local/v1/vault",
		AccessToken: tok,
		Nonce:       srvNonce,
		IssuedAt:    now,
	})
	if err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect CreatePQDPoPProof FAILED: %v\n", err)
		return 1
	}
	httpReq := httptest.NewRequest(http.MethodPost, "https://api.rawgo.local/v1/vault", nil)
	httpReq.Header.Set("DPoP", dpopProof)
	if _, err := auth.VerifyPQDPoPProof(httpReq, auth.PQDPoPVerifyOptions{
		ExpectedAccessToken: tok,
		ExpectedJKT:         holderJKT,
		ExpectedTokenClaims: claims,
		RequireNonce:        true,
		NonceSecret:         nonceSecret,
		ReplayCache:         auth.NewDPoPReplayCache(32),
		Now:                 func() time.Time { return now.Add(2 * time.Second) },
	}); err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect VerifyPQDPoPProof FAILED: %v\n", err)
		return 1
	}

	hpkePub, hpkePriv, err := auth.DeriveHPKERecipientKeyPair(hpke.MLKEM768X25519(), bytes.Repeat([]byte{0x33}, 64))
	if err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect DeriveHPKERecipientKeyPair FAILED: %v\n", err)
		return 1
	}
	hpkeCtx := auth.HPKETokenContext{Issuer: "https://auth.rawgo.local", Audience: "https://api.rawgo.local", Purpose: "cli-inspect"}
	secretPayload := []byte(`{"sub":"cli_pq_inspector","level":"TS"}`)
	env, err := auth.SealHPKETokenEnvelope(hpkePub, secretPayload, hpkeCtx, &auth.HPKESealOptions{
		KID: "cli-hpke-1", KDF: hpke.HKDFSHA256(), AEAD: hpke.AES256GCM(),
	})
	if err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect SealHPKETokenEnvelope FAILED: %v\n", err)
		return 1
	}
	compactEnv, err := env.EncodeCompact()
	if err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect EncodeCompact FAILED: %v\n", err)
		return 1
	}
	decEnv, err := auth.DecodeHPKETokenEnvelopeCompact(compactEnv)
	if err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect DecodeHPKETokenEnvelopeCompact FAILED: %v\n", err)
		return 1
	}
	opened, err := auth.OpenHPKETokenEnvelope(hpkePriv, decEnv, hpkeCtx)
	if err != nil || !bytes.Equal(opened, secretPayload) {
		fmt.Fprintf(stderr, "pqc-oram-inspect OpenHPKETokenEnvelope FAILED: %v\n", err)
		return 1
	}

	// 3. ORAM v0.2.0: RecursivePathORAM + Indistinguishability Audit.
	roram, err := oram.NewRecursivePathORAM(64, 48, 4, 4, 4, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect NewRecursivePathORAM FAILED: %v\n", err)
		return 1
	}
	blk := make([]byte, 48)
	copy(blk, []byte("oblivious-cli-secret-block-payload"))
	if _, err := roram.Write(11, blk); err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect roram.Write FAILED: %v\n", err)
		return 1
	}
	gotBlk, _, err := roram.Read(11)
	if err != nil || !bytes.Equal(gotBlk, blk) {
		fmt.Fprintf(stderr, "pqc-oram-inspect roram.Read FAILED: %v\n", err)
		return 1
	}
	oramAudit, err := oram.AuditORAMIndistinguishability(32, 400, 0.25)
	if err != nil || !oramAudit.Indistinguishable {
		fmt.Fprintf(stderr, "pqc-oram-inspect AuditORAMIndistinguishability FAILED: %+v %v\n", oramAudit, err)
		return 1
	}

	// 4. Privacy v0.2.0: RDPAccountant + Discrete Gaussian (Canonne-Kamath-Steinke).
	rdp := privacy.NewRDPAccountant()
	if err := rdp.RecordSubsampledGaussian(0.02, 4.0, 12); err != nil {
		fmt.Fprintf(stderr, "pqc-oram-inspect RecordSubsampledGaussian FAILED: %v\n", err)
		return 1
	}
	eps, optAlpha := rdp.ConvertToApproxDP(1e-6)
	dgSample, err := privacy.SampleDiscreteGaussian(5, 1)
	if err != nil || eps <= 0 || optAlpha <= 1.0 {
		fmt.Fprintf(stderr, "pqc-oram-inspect privacy FAILED: eps=%v alpha=%v err=%v\n", eps, optAlpha, err)
		return 1
	}

	payload := map[string]any{
		"status":                    "ok",
		"pqc_version":               pqc.Version,
		"auth_version":              auth.Version,
		"oram_version":              oram.Version,
		"privacy_version":           privacy.Version,
		"mldsa_levels_verified":     []string{"ML-DSA-44", "ML-DSA-65", "ML-DSA-87"},
		"slh_dsa_sets_verified":     []string{"SLH-DSA-SHA2-128s", "SLH-DSA-SHA2-128f"},
		"pq_dpop_verified":          true,
		"pq_hpke_verified":          true,
		"oram_recursion_depth":      roram.RecursionDepth(),
		"oram_indistinguishable":    oramAudit.Indistinguishable,
		"rdp_epsilon":               eps,
		"rdp_optimal_alpha":         optAlpha,
		"discrete_gaussian_sample":  dgSample,
		"all_certified":             true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "pqc-oram-inspect self-test OK: ML-DSA=44/65/87 SLH-DSA=128s/128f PQ-DPoP=PASS HPKE=PASS ORAM_TVD=%.4f RDP_eps=%.4f\n",
		oramAudit.TotalVariationDistance, eps)
	return 0
}

func cmdEGraphDatalogInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("egraph-datalog-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Analyzed E-Graph DAG + Stratified Datalog/N[X]/Magic Sets + NexosJS nxrs1 + Cauchy/LRC Erasure self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "egraph-datalog-inspect: pass --self-test to run E-Graph + Datalog + NexosJS + Erasure certification")
		return 2
	}

	ctx := context.Background()
	aiRep, err := aipack.VerifyEGraphDatalogAndHomotopyPushout(ctx)
	if err != nil || !aiRep.AllCertified {
		fmt.Fprintf(stderr, "egraph-datalog-inspect AI suite FAILED: %v\n", err)
		return 1
	}

	dataRep, err := datapack.ProbeSQLiteV014ParquetRoaringAndLRC(ctx, nil)
	if err != nil || !dataRep.AllCertified {
		fmt.Fprintf(stderr, "egraph-datalog-inspect Erasure suite FAILED: %v\n", err)
		return 1
	}

	// NexosJS v0.2.0: nxrs1 snapshot + selective hydration + view transitions.
	codec, err := nexosjs.NewResumableSnapshotCodec(nexosjs.ResumableSnapshotCodecOptions{
		ActiveKID:  "cli-nxrs1-k1",
		Keys:       map[string][]byte{"cli-nxrs1-k1": []byte("0123456789abcdef_cli_nxrs1_key!!")},
		DefaultTTL: 15 * time.Minute,
	})
	if err != nil {
		fmt.Fprintf(stderr, "egraph-datalog-inspect NewResumableSnapshotCodec FAILED: %v\n", err)
		return 1
	}
	sealedSnap, snapPayload, err := codec.MarshalResumableSnapshot(nexosjs.ResumableSnapshotInput{
		IslandID:   "query-workbench",
		ModuleURL:  "/assets/islands/workbench.js",
		ExportName: "resumeWorkbench",
		RoutePath:  "/studio/datalog",
		Strategy:   nexosjs.HydrationStrategyInteraction,
		Events:     []string{"click", "keydown"},
		Scope:      map[string]any{"strata": aiRep.DatalogStrataCount, "api_key": "redact-me"},
	})
	if err != nil || !strings.HasPrefix(sealedSnap, "nxrs1.") || len(snapPayload.RedactedFields) != 1 {
		fmt.Fprintf(stderr, "egraph-datalog-inspect MarshalResumableSnapshot FAILED: err=%v\n", err)
		return 1
	}
	if _, err := codec.VerifyAndUnmarshalResumableSnapshot(sealedSnap, "/studio/datalog"); err != nil {
		fmt.Fprintf(stderr, "egraph-datalog-inspect VerifyAndUnmarshalResumableSnapshot FAILED: %v\n", err)
		return 1
	}
	hydPlan := nexosjs.PlanSelectiveHydration([]nexosjs.HydrationIslandInput{
		{ID: "critical-header", ModuleURL: "/js/hdr.js", Strategy: nexosjs.HydrationStrategyEager, JSBytes: 7000, Priority: 10, Critical: true},
		{ID: "promo-card", ModuleURL: "/js/promo.js", Strategy: nexosjs.HydrationStrategyEager, JSBytes: 6000, Priority: 2, Events: []string{"click"}},
	}, 9000)
	vtManifest, err := nexosjs.BuildViewTransitionManifest("/studio", "/studio/datalog", []nexosjs.SharedTransitionElement{
		{Name: "Studio Card:1", FromSelector: ".card-1", ToSelector: "#studio-hero"},
	}, []nexosjs.DOMPatchOp{
		{Op: "replace", TargetSelector: "#main", HTML: "<section id=\"studio-hero\">Datalog</section>"},
	})
	if err != nil || hydPlan.DemotedCount != 1 || vtManifest.Direction != "forward" {
		fmt.Fprintf(stderr, "egraph-datalog-inspect NexosJS hydration/transition FAILED: err=%v\n", err)
		return 1
	}

	payload := map[string]any{
		"status":                         "ok",
		"egraph_version":                 aiRep.EGraphVersion,
		"datalog_version":                aiRep.DatalogVersion,
		"nexosjs_version":                nexosjs.Version,
		"erasure_version":                dataRep.ErasureVersion,
		"egraph_dag_shared_classes":      aiRep.EGraphDAGSharedClasses,
		"egraph_zero_guard_sound":        aiRep.EGraphZeroGuardSound,
		"datalog_strata_count":           aiRep.DatalogStrataCount,
		"datalog_minimal_witnesses":      len(aiRep.DatalogWhyProvenance.MinimalWitnessSets),
		"datalog_magic_matched_tuples":   aiRep.DatalogMagicMatchedTuples,
		"nexos_snapshot_verified":        true,
		"nexos_demoted_islands":          hydPlan.DemotedCount,
		"cauchy_rs_blind_syndrome_ok":    dataRep.CauchyRSBlindSyndromeRepaired,
		"lrc_blind_syndrome_ok":          dataRep.LRCBlindSyndromeRepaired,
		"all_certified":                  true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "egraph-datalog-inspect self-test OK: EGraph_DAG=%d Datalog_strata=%d Magic=%d NexosJS=nxrs1 Erasure_LRC=PASS\n",
		aiRep.EGraphDAGSharedClasses, aiRep.DatalogStrataCount, aiRep.DatalogMagicMatchedTuples)
	return 0
}

func cmdPushoutTTInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pushout-tt-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Homotopy Pushout Torus + Timed Automata ExtraLUPlus + 3D FMM + ETDRK4 PIDE + 6D TT-ALS self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "pushout-tt-inspect: pass --self-test to run Gentzen Pushout + TimedAuto + 3D FMM + ETDRK4 + 6D TT-ALS certification")
		return 2
	}

	pushoutRep, err := gentzen.VerifyHomotopyPushoutTorusSuite()
	if err != nil || !pushoutRep.AllChecksPassed {
		fmt.Fprintf(stderr, "pushout-tt-inspect VerifyHomotopyPushoutTorusSuite FAILED: %v\n", err)
		return 1
	}

	slaRep, err := timedauto.VerifySettlementSLATimedSuite()
	if err != nil || !slaRep.AllChecksPassed || !slaRep.ExtraLUPlusStrictlyCoarser {
		fmt.Fprintf(stderr, "pushout-tt-inspect VerifySettlementSLATimedSuite FAILED: %v\n", err)
		return 1
	}

	sciRep, err := scicomppack.ExecuteFMM3DETDRK4AndTTALSSuite(context.Background())
	if err != nil || !sciRep.AllCertified {
		fmt.Fprintf(stderr, "pushout-tt-inspect ExecuteFMM3DETDRK4AndTTALSSuite FAILED: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"status":                        "ok",
		"gentzen_version":               gentzen.Version,
		"timedauto_version":             timedauto.Version,
		"fmm_version":                   sciRep.FMMVersion,
		"etdrk4_version":                sciRep.ETDRK4Version,
		"tucker_version":                sciRep.TuckerVersion,
		"homotopy_pushout_all_passed":   pushoutRep.AllChecksPassed,
		"torus_betti":                   pushoutRep.MayerVietorisTorusBetti,
		"timedauto_extra_lu_coarser":    slaRep.ExtraLUPlusStrictlyCoarser,
		"laplace_fmm_rel_l2_error":      sciRep.LaplacePotentialRelL2Error,
		"yukawa_fmm_rel_l2_error":       sciRep.YukawaPotentialRelL2Error,
		"merton_pide_cross_validated":   sciRep.MertonCrossValidated,
		"tt_6d_grid_points":             sciRep.TTGridPoints,
		"tt_6d_compression_ratio":       sciRep.TTCompressionRatio,
		"tt_6d_rel_frobenius_error":     sciRep.TTRelativeFrobeniusError,
		"all_certified":                 true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "pushout-tt-inspect self-test OK: Torus_Betti=%v TimedAuto_ExtraLU=PASS FMM_err=%.2e Merton_err=%.2e TT6D_comp=%.1fx\n",
		pushoutRep.MayerVietorisTorusBetti, sciRep.LaplacePotentialRelL2Error, sciRep.MertonAbsError, sciRep.TTCompressionRatio)
	return 0
}

func cmdOrderBookIRRBBInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("orderbook-irrbb-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run L3 OrderBook + FBA/Treasury/VCG + Basel IRRBB/LCR/NSFR/pacs.009.001.10 + Parquet/Roaring64 self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "orderbook-irrbb-inspect: pass --self-test to run OrderBook + Auction + IRRBB/LCR/NSFR + Parquet + Roaring64 certification")
		return 2
	}

	ctx := context.Background()
	quantRep, err := commercepack.EvaluateOrderBookFBAIRRBBAndLCRSuite(ctx)
	if err != nil || !quantRep.AllCertified {
		fmt.Fprintf(stderr, "orderbook-irrbb-inspect quant suite FAILED: %v\n", err)
		return 1
	}

	lakeRep, err := datapack.ProbeSQLiteV014ParquetRoaringAndLRC(ctx, nil)
	if err != nil || !lakeRep.AllCertified || math.IsNaN(lakeRep.Roaring64Jaccard) {
		fmt.Fprintf(stderr, "orderbook-irrbb-inspect parquet/roaring suite FAILED: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"status":                      "ok",
		"orderbook_version":           quantRep.OrderBookVersion,
		"parquet_version":             lakeRep.ParquetVersion,
		"roaring_version":             lakeRep.RoaringVersion,
		"iceberg_replenished":         quantRep.IcebergReplenished,
		"stp_prevented_self_trade":    quantRep.STPPreventedSelfTrade,
		"fba_matched_volume":          quantRep.FBAOutcome.MatchedVolume,
		"treasury_awarded_quantity":   quantRep.TreasuryOutcome.TotalAwardedQuantity,
		"vcg_incentive_compatible":    quantRep.VCGVerification.IncentiveCompatible,
		"irrbb_max_eve_loss_minor":    quantRep.IRRBB.MaxEVELossMinor,
		"lcr_bps":                     quantRep.LCR.LCRBps,
		"nsfr_bps":                    quantRep.NSFR.NSFRBps,
		"pacs009_v10_cover_verified":  quantRep.Pacs009V10CoverVerified,
		"parquet_bloom_pruned":        lakeRep.ParquetBloomPruned,
		"roaring64_round_trip_ok":     lakeRep.Roaring64RoundTripVerified,
		"all_certified":               true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "orderbook-irrbb-inspect self-test OK: L3_STP=PASS FBA=%d LCR=%dbps NSFR=%dbps Parquet_Bloom=%d Roaring64=PASS\n",
		quantRep.FBAOutcome.MatchedVolume, quantRep.LCR.LCRBps, quantRep.NSFR.NSFRBps, lakeRep.ParquetBloomPruned)
	return 0
}
