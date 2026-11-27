package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
)

func cmdFSTSAISCSAInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fst-sais-csa-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run FST v0.2.0 + SA-IS/ESA v0.2.0 + Elias-Fano CSA v0.2.0 + Jump/Maglev/Online ShardSplit v0.2.0 self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "fst-sais-csa-inspect: pass --self-test to run FST + SA-IS + CSA + Sharding certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	rep, err := datapack.ProbeSQLiteV016FSTSAISCSAAndSharding(ctx, nil)
	if err != nil || !rep.AllCertified {
		fmt.Fprintf(stderr, "fst-sais-csa-inspect FAILED: rep=%+v err=%v\n", rep, err)
		return 1
	}

	payload := map[string]any{
		"status":                         "ok",
		"sqlite_version":                 rep.SQLiteVersion,
		"fst_version":                    rep.FSTVersion,
		"sais_version":                   rep.SAISVersion,
		"csa_version":                    rep.CSAVersion,
		"sharding_version":               rep.ShardingVersion,
		"aqe_broadcast_converted":        rep.AQEBroadcastConverted,
		"aqe_skew_detected":              rep.AQESkewDetected,
		"ivm_parity_verified":            rep.IVMParityVerified,
		"fst_compiled_bytes":             rep.FSTCompiledBytes,
		"fst_fuzzy_damerau_hits":         rep.FSTFuzzyDamerauHits,
		"sais_distinct_substrings":       rep.SAISDistinctSubstrings,
		"sais_supermaximal_repeats":      rep.SAISSupermaximalRepeats,
		"sais_lce_verified":              rep.SAISLCEVerified,
		"csa_count_hits":                 rep.CSACountHits,
		"csa_space_bytes":                rep.CSASpaceBytes,
		"csa_extract_exact_ok":           rep.CSAExtractExactOK,
		"jump_consistent_monotone_ratio": rep.JumpConsistentMonotoneRatio,
		"maglev_table_size":              rep.MaglevTableSize,
		"shard_split_parity_verified":    rep.ShardSplitParityVerified,
		"all_certified":                  rep.AllCertified,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "fst-sais-csa-inspect self-test OK: FST=%s(%dB) SAIS_distinct=%d CSA_hits=%d Maglev=%d ShardSplit=PASS\n",
		rep.FSTVersion, rep.FSTCompiledBytes, rep.SAISDistinctSubstrings, rep.CSACountHits, rep.MaglevTableSize)
	return 0
}

func cmdACMEWAFProvenanceInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("acme-waf-provenance-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run ACME v0.2.0 + WAF v0.2.0 + SLSA Provenance v0.2.0 + OSCAL Compliance v0.2.0 + Auth v0.15.0 PrivacyPass/DBSC/PQ-RFC9421 self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "acme-waf-provenance-inspect: pass --self-test to run ACME + WAF + Provenance + Compliance + Auth v0.15.0 certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	opsRep, err := opspack.VerifyACMEProvenanceComplianceTwoPCAndProcessMine(ctx)
	if err != nil || !opsRep.AllCertified {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect Ops suite FAILED: rep=%+v err=%v\n", opsRep, err)
		return 1
	}

	wafRep, err := obspack.ProbeWAFLexicalAndAnomalyMiddleware()
	if err != nil || !wafRep.AllCertified {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect WAF suite FAILED: rep=%+v err=%v\n", wafRep, err)
		return 1
	}

	// Exercise Auth v0.15.0: HashToCurveP256SSWU + Privacy Pass + DBSC + PQ RFC 9421 HTTP Message Signature.
	sswuPt, err := auth.HashToCurveP256SSWU([]byte("cli-wave9-sswu"), "RAWGO-CLI-WAVE9-SSWU")
	if err != nil || len(sswuPt) != 33 {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect HashToCurveP256SSWU FAILED: %v\n", err)
		return 1
	}
	voprfSeed := bytes.Repeat([]byte{0x42}, 32)
	voprfIss, err := auth.DeriveVOPRFIssuer(voprfSeed, "cli-wave9-voprf")
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect DeriveVOPRFIssuer FAILED: %v\n", err)
		return 1
	}
	now := time.Now().UTC()
	ppIssuer, err := auth.NewPrivacyPassIssuer(auth.PrivacyPassIssuerConfig{
		IssuerName:        "auth.rawgo.local",
		DefaultOriginInfo: "api.rawgo.local",
		VOPRF:             voprfIss,
		MaxTrackedTokens:  64,
		Now:               func() time.Time { return now },
	})
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect NewPrivacyPassIssuer FAILED: %v\n", err)
		return 1
	}
	chalBytes, _, err := ppIssuer.IssueChallenge("api.rawgo.local", nil)
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect IssueChallenge FAILED: %v\n", err)
		return 1
	}
	ppState, tokReq, err := auth.PreparePrivacyPassTokenRequest(chalBytes, ppIssuer.PublicKeyBytes())
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect PreparePrivacyPassTokenRequest FAILED: %v\n", err)
		return 1
	}
	tokResp, err := ppIssuer.EvaluateTokenRequest(tokReq)
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect EvaluateTokenRequest FAILED: %v\n", err)
		return 1
	}
	ppTok, err := auth.FinalizePrivacyPassToken(ppState, tokResp)
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect FinalizePrivacyPassToken FAILED: %v\n", err)
		return 1
	}
	if _, err := auth.VerifyPrivacyPassToken(ppIssuer, ppTok.AuthorizationHeader(), nil); err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect VerifyPrivacyPassToken FAILED: %v\n", err)
		return 1
	}
	if _, err := auth.VerifyPrivacyPassToken(ppIssuer, ppTok.AuthorizationHeader(), nil); !errors.Is(err, auth.ErrPrivacyPassDoubleSpend) {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect PrivacyPass double-spend check FAILED: %v\n", err)
		return 1
	}

	dbscSrv, err := auth.NewDBSCServer(auth.DBSCServerConfig{
		Origin:                    "https://console.rawgo.local",
		CookieSecret:              bytes.Repeat([]byte{0x77}, 32),
		RegistrationPath:          "/auth/dbsc/register",
		RefreshPath:               "/auth/dbsc/refresh",
		RequireRegistrationTicket: true,
		Now:                       func() time.Time { return now },
	})
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect NewDBSCServer FAILED: %v\n", err)
		return 1
	}
	devKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x19}, ed25519.SeedSize))
	regChal, _, err := dbscSrv.IssueRegistrationTrigger(httptest.NewRecorder(), "cli_dbsc_user", "bind_cli_01")
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect IssueRegistrationTrigger FAILED: %v\n", err)
		return 1
	}
	regProof, err := auth.CreateDBSCProofJWT(devKey, regChal, "https://console.rawgo.local/auth/dbsc/register", "", "bind_cli_01", true, now)
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect CreateDBSCProofJWT FAILED: %v\n", err)
		return 1
	}
	regReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.local/auth/dbsc/register", nil)
	regReq.Header.Set(auth.DBSCHeaderResponse, regProof)
	sessReg, err := auth.StartDBSCSession(dbscSrv, httptest.NewRecorder(), regReq, "")
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect StartDBSCSession FAILED: %v\n", err)
		return 1
	}
	chalReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.local/auth/dbsc/refresh", nil)
	chalReq.Header.Set(auth.DBSCHeaderSessionID, sessReg.SessionID)
	chalRec := httptest.NewRecorder()
	_, _, _ = auth.RefreshDBSCSession(dbscSrv, chalRec, chalReq)
	chalHdr := chalRec.Header().Get(auth.DBSCHeaderChallenge)
	q1 := strings.IndexByte(chalHdr, '"')
	q2 := strings.IndexByte(chalHdr[q1+1:], '"')
	refNonce := chalHdr[q1+1 : q1+1+q2]
	refProof, err := auth.CreateDBSCProofJWT(devKey, refNonce, "https://console.rawgo.local/auth/dbsc/refresh", sessReg.SessionID, "", false, now)
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect refresh CreateDBSCProofJWT FAILED: %v\n", err)
		return 1
	}
	refReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.local/auth/dbsc/refresh", nil)
	refReq.Header.Set(auth.DBSCHeaderSessionID, sessReg.SessionID)
	refReq.Header.Set(auth.DBSCHeaderResponse, refProof)
	rotReg, _, err := auth.RefreshDBSCSession(dbscSrv, httptest.NewRecorder(), refReq)
	if err != nil || rotReg.RotationEpoch != 2 {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect RefreshDBSCSession FAILED: %v\n", err)
		return 1
	}

	var pqSeed [auth.CompositePQSeedSize]byte
	for i := range pqSeed {
		pqSeed[i] = byte(0x91 ^ i)
	}
	pqKP, err := auth.DeriveCompositePQKeyPair(pqSeed[:])
	if err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect DeriveCompositePQKeyPair FAILED: %v\n", err)
		return 1
	}
	sigReq := httptest.NewRequest(http.MethodPost, "https://api.rawgo.local/v1/audit", strings.NewReader(`{"probe":true}`))
	sigReq.Host = "api.rawgo.local"
	if err := auth.SignPQCompositeHTTPMessage(sigReq, pqKP, &auth.PQHTTPMessageSignOptions{
		Label:                "sig1",
		KeyID:                "kid-cli-pq",
		IncludeContentDigest: true,
		Created:              now,
		TTL:                  5 * time.Minute,
		Deterministic:        true,
		Now:                  func() time.Time { return now },
	}); err != nil {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect SignPQCompositeHTTPMessage FAILED: %v\n", err)
		return 1
	}
	verifiedSig, err := auth.VerifyPQCompositeHTTPMessage(sigReq, pqKP.PublicKey(), &auth.PQHTTPMessageVerifyOptions{
		Label:                "sig1",
		RequireContentDigest: true,
		RequireNonce:         true,
		Now:                  func() time.Time { return now.Add(time.Second) },
	})
	if err != nil || !verifiedSig.ContentDigestVerified {
		fmt.Fprintf(stderr, "acme-waf-provenance-inspect VerifyPQCompositeHTTPMessage FAILED: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"status":                          "ok",
		"acme_version":                    opsRep.ACMEVersion,
		"waf_version":                     wafRep.WAFVersion,
		"provenance_version":              opsRep.ProvenanceVersion,
		"compliance_version":              opsRep.ComplianceVersion,
		"auth_version":                    auth.Version,
		"tls_alpn01_dns_and_ip_verified":  opsRep.TLSALPN01DNSAndIPVerified,
		"ari_cert_id_and_handler_ok":      opsRep.ARICertIDAndHandlerVerified,
		"eab_jws_verified":                opsRep.EABJWSVerified,
		"waf_sqli_fingerprint":            wafRep.SQLiFingerprint,
		"waf_anomaly_middleware_blocked":  wafRep.AnomalyMiddlewareBlocked,
		"slsa_hermetic_level":             opsRep.SLSAHermeticLevelAchieved,
		"oscal_coverage_percent":          opsRep.OSCALOverallCoveragePercent,
		"audit_evidence_bundle_verified":  opsRep.AuditEvidenceBundleVerified,
		"privacypass_double_spend_block":  true,
		"dbsc_rotated_epoch":              rotReg.RotationEpoch,
		"pq_http_sig_alg":                 verifiedSig.Alg,
		"all_certified":                   true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "acme-waf-provenance-inspect self-test OK: ACME=%s WAF=%s(%s) SLSA_L%d OSCAL=%.1f%% Auth=%s(PrivacyPass+DBSC+PQ9421)\n",
		opsRep.ACMEVersion, wafRep.WAFVersion, wafRep.SQLiFingerprint, opsRep.SLSAHermeticLevelAchieved, opsRep.OSCALOverallCoveragePercent, auth.Version)
	return 0
}

func cmdTwoPCNetCalcLR1Inspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("twopc-netcalc-lr1-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Durable 2PC/3PC/Wound-Wait v0.2.0 + Min-Plus NetCalc PBOO v0.2.0 + WebRTC DataChannel v0.2.0 + LALR(1)/Incremental LR(1) v0.2.0 + ProcessMine v0.2.0 self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "twopc-netcalc-lr1-inspect: pass --self-test to run 2PC/3PC + NetCalc + WebRTC + LR(1) + ProcessMine certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	protoRep, err := protocolpack.ProbeNetCalcPBOOAndWebRTCDataChannelSuite(ctx)
	if err != nil || !protoRep.AllCertified {
		fmt.Fprintf(stderr, "twopc-netcalc-lr1-inspect Protocol suite FAILED: rep=%+v err=%v\n", protoRep, err)
		return 1
	}

	opsRep, err := opspack.VerifyACMEProvenanceComplianceTwoPCAndProcessMine(ctx)
	if err != nil || !opsRep.AllCertified {
		fmt.Fprintf(stderr, "twopc-netcalc-lr1-inspect Ops/2PC/ProcessMine suite FAILED: rep=%+v err=%v\n", opsRep, err)
		return 1
	}

	aiRep, err := aipack.VerifyFreudenthalCupRingKnuthBendixAndLR1(ctx)
	if err != nil || !aiRep.AllCertified {
		fmt.Fprintf(stderr, "twopc-netcalc-lr1-inspect LR1 suite FAILED: rep=%+v err=%v\n", aiRep, err)
		return 1
	}

	payload := map[string]any{
		"status":                            "ok",
		"twopc_version":                     opsRep.TwoPCVersion,
		"netcalc_version":                   protoRep.NetCalcVersion,
		"webrtc_version":                    protoRep.WebRTCVersion,
		"lr1_version":                       aiRep.LR1Version,
		"processmine_version":               opsRep.ProcessMineVersion,
		"presumed_abort_recovery_verified":  opsRep.PresumedAbortRecoveryVerified,
		"threepc_committed":                 opsRep.ThreePCCommitted,
		"wound_wait_deadlock_free_verified": opsRep.WoundWaitDeadlockFreeVerified,
		"pboo_end_to_end_delay_sec":         protoRep.PBOOEndToEndDelaySec,
		"pboo_strictly_tighter":             protoRep.PBOOStrictlyTighter,
		"udp_datachannel_delivered":         protoRep.UDPDataChannelDelivered,
		"lalr1_pager_merged_states":         aiRep.LALR1PagerMergedStates,
		"conflict_counterexample_unifying":  aiRep.ConflictCounterexampleUnifying,
		"incremental_reused_subtrees":       aiRep.IncrementalReusedSubtrees,
		"workflow_net_soundness_verified":   opsRep.WorkflowNetSoundnessVerified,
		"processmine_fitness":               opsRep.ProcessMineFitness,
		"all_certified":                     true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "twopc-netcalc-lr1-inspect self-test OK: 2PC/3PC=%s NetCalc_PBOO=%.6fs WebRTC_DC=%d LR1_reused=%d ProcessMine_fit=%.3f\n",
		opsRep.TwoPCVersion, protoRep.PBOOEndToEndDelaySec, protoRep.UDPDataChannelMessagesRecv, aiRep.IncrementalReusedSubtrees, opsRep.ProcessMineFitness)
	return 0
}

func cmdFreudenthalSDPFVMInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("freudenthal-sdp-fvm-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Gentzen v0.10.0 Freudenthal/CupRing + Knuth-Bendix v0.2.0 + SDP/SOS v0.2.0 + Restarted PDHG v0.2.0 + 2D FVM Euler/SWE v0.2.0 + Stochastic Benders/IRB/DvP self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "freudenthal-sdp-fvm-inspect: pass --self-test to run Gentzen v0.10.0 + Knuth-Bendix + SDP + PDHG + 2D FVM + Benders certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	freudSuite, err := gentzen.VerifyFreudenthalAndCupRingSuite()
	if err != nil || !freudSuite.AllChecksPassed {
		fmt.Fprintf(stderr, "freudenthal-sdp-fvm-inspect VerifyFreudenthalAndCupRingSuite FAILED: suite=%+v err=%v\n", freudSuite, err)
		return 1
	}

	aiRep, err := aipack.VerifyFreudenthalCupRingKnuthBendixAndLR1(ctx)
	if err != nil || !aiRep.AllCertified {
		fmt.Fprintf(stderr, "freudenthal-sdp-fvm-inspect AI Freudenthal/Knuth-Bendix suite FAILED: rep=%+v err=%v\n", aiRep, err)
		return 1
	}

	sciRep, err := scicomppack.ExecuteSDPPDHGAndFVM2DSuite(ctx)
	if err != nil || !sciRep.AllCertified {
		fmt.Fprintf(stderr, "freudenthal-sdp-fvm-inspect SciComp SDP/PDHG/FVM2D suite FAILED: rep=%+v err=%v\n", sciRep, err)
		return 1
	}

	commRep, err := commercepack.EvaluateIRBLEVLEXDvPAndBendersSuite(ctx, commercepack.IRBLEVLEXDvPBendersRequest{})
	if err != nil || !commRep.AllCertified {
		fmt.Fprintf(stderr, "freudenthal-sdp-fvm-inspect Commerce Benders/IRB/DvP suite FAILED: rep=%+v err=%v\n", commRep, err)
		return 1
	}

	payload := map[string]any{
		"status":                             "ok",
		"gentzen_version":                    aiRep.GentzenVersion,
		"knuthbendix_version":                aiRep.KnuthBendixVersion,
		"sdp_version":                        sciRep.SDPVersion,
		"pdhg_version":                       sciRep.PDHGVersion,
		"fvm_version":                        sciRep.FVMVersion,
		"benders_version":                    commRep.BendersVersion,
		"ledger_version":                     commRep.LedgerVersion,
		"freudenthal_stable_iso_verified":    aiRep.FreudenthalStableIsoVerified,
		"cp2_vs_wedge_separated_by_cup_ring": aiRep.CP2VsWedgeS2S4SeparatedByCupRing,
		"kb_confluence_verified":             aiRep.KBConfluenceVerified,
		"sdp_kkt_verified":                   sciRep.SDPKKTVerified,
		"corr_valid_correlation":             sciRep.CorrValidCorrelation,
		"sos_certified":                      sciRep.SOSCertified,
		"pdhg_lp_converged":                  sciRep.PDHGLPConverged,
		"pdhg_box_qp_converged":              sciRep.PDHGBoxQPConverged,
		"pdhg_tv2d_psnr_gain":                sciRep.PDHGTV2DPSNRGain,
		"euler2d_positivity_verified":        sciRep.Euler2DPositivityVerified,
		"swe2d_lake_at_rest_c_property_ok":   sciRep.SWE2DLakeAtRestCPropertyOK,
		"benders_extensive_form_verified":    commRep.BendersExtensiveFormVerified,
		"dvp_herstatt_rollback_verified":     commRep.DvPHerstattRollbackVerified,
		"all_certified":                      true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "freudenthal-sdp-fvm-inspect self-test OK: Gentzen=%s KB_rules=%d SDP_SOS=PASS rPDHG_PSNR=+%.2fdB FVM2D_steps=%d Benders_gap=%.2e\n",
		aiRep.GentzenVersion, aiRep.KBUnfailingRulesCount, sciRep.PDHGTV2DPSNRGain, sciRep.Euler2DSteps, commRep.CollateralPrimalDualOptimalityGap)
	return 0
}
