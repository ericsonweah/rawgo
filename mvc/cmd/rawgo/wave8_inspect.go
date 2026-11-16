package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/ledger"
)

func cmdOLAPSuccinctInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("olap-succinct-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run SQLite v0.15.0 MERGE/Morsel/PGQ + OLAP CUBE/HLL++/DDSketch/LateMat + Wavelet/Bidi FM-Index + Succinct Rank/RMQ/LOUDS self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "olap-succinct-inspect: pass --self-test to run SQLite v0.15.0 + OLAP + FM-Index + Succinct certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	rep, err := datapack.ProbeSQLiteV015OLAPFMIndexAndSuccinct(ctx, nil)
	if err != nil || !rep.AllCertified {
		fmt.Fprintf(stderr, "olap-succinct-inspect FAILED: rep=%+v err=%v\n", rep, err)
		return 1
	}

	payload := map[string]any{
		"status":                            "ok",
		"sqlite_version":                    rep.SQLiteVersion,
		"olap_version":                      rep.OLAPVersion,
		"fmindex_version":                   rep.FMIndexVersion,
		"succinct_version":                  rep.SuccinctVersion,
		"merge_returning_rows":              rep.MergeReturningRows,
		"morsel_parity_verified":            rep.MorselParityVerified,
		"pgq_matched_paths":                 rep.PGQMatchedPaths,
		"cube_cuboid_count":                 rep.CubeCuboidCount,
		"hll_distinct_estimate":             rep.HLLDistinctEstimate,
		"ddsketch_p99":                      rep.DDSketchP99,
		"late_mat_selected_rows":            rep.LateMatSelectedRows,
		"wavelet_fm_lossless_extract_ok":    rep.WaveletFMLosslessExtractVerified,
		"bidi_fm_1mismatch_hits":            rep.BidiFM1MismatchHits,
		"compact_rank_select_bijection_ok":  rep.CompactRankSelectBijectionOK,
		"succinct_rmq_verified":             rep.SuccinctRMQVerified,
		"louds_lca_verified":                rep.LOUDSLCAVerified,
		"all_certified":                     rep.AllCertified,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "olap-succinct-inspect self-test OK: SQLite=%s OLAP_cuboids=%d HLL=%d FMIndex=PASS Succinct_LOUDS=%d\n",
		rep.SQLiteVersion, rep.CubeCuboidCount, rep.HLLDistinctEstimate, rep.LOUDSNodeCount)
	return 0
}

func cmdVaultPolicySBOMInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vault-policy-sbom-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Vault Transit/Rekey/LeaseTree + Cedar ROBDD Diff + ZDD/CTL BDD + PQ SBOM/VEX + Petri + Auth v0.14.0 PRF/RAR/CAEP/Merkle self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "vault-policy-sbom-inspect: pass --self-test to run Vault + Policy + BDD + SBOM + Petri + Auth v0.14.0 certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	opsRep, err := opspack.VerifyVaultCedarBDDSBOMAndPetri(ctx, opspack.VaultCedarBDDSBOMPetriRequest{})
	if err != nil || !opsRep.AllCertified {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect Ops suite FAILED: rep=%+v err=%v\n", opsRep, err)
		return 1
	}

	// Also exercise Auth v0.14.0 WebAuthn PRF + RAR PQ-DPoP + CAEP + Salted Merkle selective disclosure.
	var issSeed, holdSeed [auth.CompositePQSeedSize]byte
	for i := range issSeed {
		issSeed[i] = byte(0x21 + i)
		holdSeed[i] = byte(0xD4 - i)
	}
	issuerKP, err := auth.DeriveCompositePQKeyPair(issSeed[:])
	if err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect DeriveCompositePQKeyPair FAILED: %v\n", err)
		return 1
	}
	holderKP, err := auth.DeriveCompositePQKeyPair(holdSeed[:])
	if err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect holder DeriveCompositePQKeyPair FAILED: %v\n", err)
		return 1
	}

	prf1 := bytes.Repeat([]byte{0x11}, 32)
	prf2 := bytes.Repeat([]byte{0x22}, 32)
	prf3 := bytes.Repeat([]byte{0x33}, 32)
	dek := bytes.Repeat([]byte{0x55}, 32)
	ks1, err := auth.DeriveWebAuthnPRFVaultKeySet("cli.rawgo.local", "cred-1", prf1, prf2, 1)
	if err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect DeriveWebAuthnPRFVaultKeySet(1) FAILED: %v\n", err)
		return 1
	}
	defer ks1.Zeroize()
	ks2, err := auth.DeriveWebAuthnPRFVaultKeySet("cli.rawgo.local", "cred-1", prf2, prf3, 2)
	if err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect DeriveWebAuthnPRFVaultKeySet(2) FAILED: %v\n", err)
		return 1
	}
	defer ks2.Zeroize()
	wrappedEnv, err := auth.WrapDEKWithWebAuthnPRF(ks1, "vault:cli", dek)
	if err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect WrapDEKWithWebAuthnPRF FAILED: %v\n", err)
		return 1
	}
	rotEnv, err := auth.RotateWebAuthnPRFEnvelope(ks1, ks2, wrappedEnv, "vault:cli")
	if err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect RotateWebAuthnPRFEnvelope FAILED: %v\n", err)
		return 1
	}
	unwrappedDEK, err := auth.UnwrapDEKWithWebAuthnPRF(ks2, rotEnv, "vault:cli")
	if err != nil || !bytes.Equal(unwrappedDEK, dek) {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect UnwrapDEKWithWebAuthnPRF FAILED: %v\n", err)
		return 1
	}

	now := time.Now().UTC()
	txDetail := auth.FinancialRARTxDetail{
		Type:                  auth.RARTypeFXSettlement,
		InstructedAmountMinor: 5_000_000_00,
		Currency:              "USD",
		CreditorBIC:           "CHASUS33XXX",
		UETR:                  ledger.DeterministicUETR("cli-wave8-rar-uetr"),
	}
	rarBundle, err := auth.IssueRARBoundPQToken(issuerKP, auth.RARBoundTokenIssueOptions{
		Issuer:        "https://auth.rawgo.local",
		Subject:       "cli_wave8_auditor",
		Audience:      "https://api.rawgo.local",
		ACR:           "urn:rawgo:acr:phr-fido2-pq",
		AuthTime:      now,
		IssuedAt:      now,
		TTL:           10 * time.Minute,
		HolderKey:     holderKP.PublicKey(),
		TxDetails:     []auth.FinancialRARTxDetail{txDetail},
		Deterministic: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect IssueRARBoundPQToken FAILED: %v\n", err)
		return 1
	}
	rarDPoP, err := auth.CreateRARBoundPQDPoPProof(holderKP, auth.RARBoundPQDPoPOptions{
		Method:        http.MethodPost,
		TargetURI:     "https://api.rawgo.local/v1/settle",
		AccessToken:   rarBundle.AccessToken,
		TxDetails:     []auth.FinancialRARTxDetail{txDetail},
		IssuedAt:      now,
		Deterministic: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect CreateRARBoundPQDPoPProof FAILED: %v\n", err)
		return 1
	}
	rarBundle.DPoPProof = rarDPoP
	if _, err := auth.VerifyRARBoundPQTransaction(*rarBundle, auth.RARBoundTransactionVerifyOptions{
		IssuerPublicKey:      issuerKP.PublicKey(),
		ExpectedIssuer:       "https://auth.rawgo.local",
		ExpectedAudience:     "https://api.rawgo.local",
		ExpectedMethod:       http.MethodPost,
		ExpectedHTU:          "https://api.rawgo.local/v1/settle",
		ReplayCache:          auth.NewDPoPReplayCache(16),
		EnforceUETRSingleUse: true,
		Now:                  func() time.Time { return now.Add(time.Second) },
	}); err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect VerifyRARBoundPQTransaction FAILED: %v\n", err)
		return 1
	}

	merkleCred, err := auth.IssueSelectiveMerkleCredential(issuerKP, auth.SelectiveMerkleIssueOptions{
		CredentialID:  "vc-cli-wave8",
		Issuer:        "https://auth.rawgo.local",
		Subject:       "cli_wave8_auditor",
		VCT:           "urn:rawgo:vc:auditor",
		Claims:        map[string]any{"role": "chief-auditor", "clearance": 5, "secret_badge": "HIDDEN"},
		DecoyLeaves:   2,
		HolderKey:     holderKP.PublicKey(),
		IssuedAt:      now,
		TTL:           time.Hour,
		Deterministic: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect IssueSelectiveMerkleCredential FAILED: %v\n", err)
		return 1
	}
	merklePres, err := auth.DeriveSelectiveMerklePresentation(merkleCred, []string{"role"}, auth.SelectivePresentationOptions{
		HolderKeyPair: holderKP,
		Audience:      "https://api.rawgo.local",
		Nonce:         "cli-merkle-nonce",
		IssuedAt:      now.Add(time.Second),
		Deterministic: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect DeriveSelectiveMerklePresentation FAILED: %v\n", err)
		return 1
	}
	verifiedPres, err := auth.VerifySelectiveMerklePresentation(merklePres, issuerKP.PublicKey(), auth.SelectiveVerifyOptions{
		ExpectedIssuer:       "https://auth.rawgo.local",
		ExpectedVCT:          "urn:rawgo:vc:auditor",
		ExpectedAudience:     "https://api.rawgo.local",
		ExpectedNonce:        "cli-merkle-nonce",
		RequireHolderBinding: true,
		RequiredClaims:       []string{"role"},
		Now:                  func() time.Time { return now.Add(2 * time.Second) },
	})
	if err != nil || verifiedPres.DisclosedClaims["role"] != "chief-auditor" {
		fmt.Fprintf(stderr, "vault-policy-sbom-inspect VerifySelectiveMerklePresentation FAILED: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"status":                         "ok",
		"vault_version":                  opsRep.VaultVersion,
		"policy_version":                 opsRep.PolicyVersion,
		"bdd_version":                    opsRep.BDDVersion,
		"sbom_version":                   opsRep.SBOMVersion,
		"petri_version":                  opsRep.PetriVersion,
		"auth_version":                   auth.Version,
		"transit_dual_pq_verified":       opsRep.TransitDualPQVerified,
		"vault_rekey_completed":          opsRep.VaultRekeyCompleted,
		"cedar_symbolic_cross_verified":  opsRep.CedarSymbolicCrossVerified,
		"zdd_minimal_hitting_sets_count": opsRep.ZDDMinimalHittingSetsCount,
		"ctl_ag_af_holds":                opsRep.CTLAGAFHolds,
		"vex_gate_admitted":              opsRep.VEXGateAdmitted,
		"petri_atomic_settlement_ok":     opsRep.PetriAtomicSettlementCertified,
		"auth_prf_rar_merkle_verified":   true,
		"all_certified":                  true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "vault-policy-sbom-inspect self-test OK: Vault=%s Cedar=PASS BDD_CTL=PASS SBOM_VEX=PASS Petri=PASS Auth=%s\n",
		opsRep.VaultVersion, auth.Version)
	return 0
}

func cmdDisruptorFountainCDCLInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("disruptor-fountain-cdcl-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Systematic Raptor FEC + Disruptor Diamond/WorkPool + TL2 STM + CDCL DRAT + LSP Rope/Rename + SA-CVA/SMA/MinCostFlow/camt.053.001.10 self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "disruptor-fountain-cdcl-inspect: pass --self-test to run Protocol + CDCL/LSP + Treasury Netting certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	protoRep, err := protocolpack.ProbeRaptorDisruptorAndSTMSuite(ctx)
	if err != nil || !protoRep.AllCertified {
		fmt.Fprintf(stderr, "disruptor-fountain-cdcl-inspect Protocol suite FAILED: rep=%+v err=%v\n", protoRep, err)
		return 1
	}

	aiRep, err := aipack.VerifyHopfSpectralCDCLGrobnerAndLSP(ctx)
	if err != nil || !aiRep.AllCertified {
		fmt.Fprintf(stderr, "disruptor-fountain-cdcl-inspect CDCL/LSP suite FAILED: rep=%+v err=%v\n", aiRep, err)
		return 1
	}

	commRep, err := commercepack.EvaluateSACVASMAMinCostFlowAndCamt053Suite(ctx, commercepack.SACVASMAMinCostFlowCamt053Request{})
	if err != nil || !commRep.AllCertified {
		fmt.Fprintf(stderr, "disruptor-fountain-cdcl-inspect Commerce/Netting suite FAILED: rep=%+v err=%v\n", commRep, err)
		return 1
	}

	payload := map[string]any{
		"status":                            "ok",
		"fountain_version":                  protoRep.FountainVersion,
		"disruptor_version":                 protoRep.DisruptorVersion,
		"stm_version":                       protoRep.STMVersion,
		"cdcl_version":                      aiRep.CDCLVersion,
		"lsp_version":                       aiRep.LSPVersion,
		"mincostflow_version":               commRep.MinCostFlowVersion,
		"ledger_version":                    commRep.LedgerVersion,
		"raptor_recovered_exact":            protoRep.RaptorRecoveredExact,
		"diamond_stage_ordering_verified":   protoRep.DiamondStageOrderingVerified,
		"stm_always_invariant_enforced":     protoRep.STMAlwaysInvariantEnforced,
		"cdcl_drat_certificate_verified":    aiRep.CDCLDRATCertificateVerified,
		"lsp_cross_layer_rename_files":      aiRep.LSPCrossLayerRenameFilesEdited,
		"multilateral_netting_compression":  commRep.NettingPlan.CompressionBps,
		"sacva_hedge_relief_verified":       commRep.SACVAHedgeReliefVerified,
		"camt053_v10_three_way_reconciled":  commRep.Camt053V10Reconciliation.ThreeWayReconciled,
		"all_certified":                     true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "disruptor-fountain-cdcl-inspect self-test OK: Raptor=PASS Disruptor=%d STM=PASS CDCL_DRAT=%d LSP_Rename=%d Netting_bps=%d camt053v10=PASS\n",
		protoRep.DiamondBatchEventsPublished, aiRep.CDCLDRATProofSteps, aiRep.LSPCrossLayerRenameFilesEdited, commRep.NettingPlan.CompressionBps)
	return 0
}

func cmdHopfAMGWENOInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hopf-amg-weno-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Gentzen v0.9.0 Hopf/James/Serre Spectral + Faugere F4 Gröbner + Ruge-Stuben AMG/FMG + 5th-Order WENO-Z 1D Euler Sod self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "hopf-amg-weno-inspect: pass --self-test to run Hopf/Serre + Gröbner F4 + AMG/FMG + WENO-Z Euler certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	hopfSuite, err := gentzen.VerifyHopfJamesSpectralSuite()
	if err != nil || !hopfSuite.AllChecksPassed {
		fmt.Fprintf(stderr, "hopf-amg-weno-inspect VerifyHopfJamesSpectralSuite FAILED: suite=%+v err=%v\n", hopfSuite, err)
		return 1
	}

	aiRep, err := aipack.VerifyHopfSpectralCDCLGrobnerAndLSP(ctx)
	if err != nil || !aiRep.AllCertified {
		fmt.Fprintf(stderr, "hopf-amg-weno-inspect AI Hopf/Gröbner suite FAILED: rep=%+v err=%v\n", aiRep, err)
		return 1
	}

	sciRep, err := scicomppack.ExecuteAMGFMGAndWENOZEulerSuite(ctx)
	if err != nil || !sciRep.AllCertified {
		fmt.Fprintf(stderr, "hopf-amg-weno-inspect SciComp AMG/FMG/WENO-Z suite FAILED: rep=%+v err=%v\n", sciRep, err)
		return 1
	}

	payload := map[string]any{
		"status":                            "ok",
		"gentzen_version":                   aiRep.GentzenVersion,
		"grobner_version":                   aiRep.GrobnerVersion,
		"multigrid_version":                 sciRep.MultigridVersion,
		"weno_version":                      sciRep.WENOVersion,
		"hopf_eta_invariant":                aiRep.HopfEtaInvariant,
		"hopf_serre_total_betti":            aiRep.HopfSerreTotalBetti,
		"trivial_serre_total_betti":         aiRep.TrivialSerreTotalBetti,
		"s3_separated_from_s2_x_s1":         aiRep.S3SeparatedFromS2xS1,
		"grobner_f4_quotient_dimension":     aiRep.GrobnerQuotientDimension,
		"grobner_radical_exponent":          aiRep.GrobnerRadicalExponent,
		"amgcg_iterations":                  sciRep.AMGCGIterations,
		"amgcg_relative_residual":           sciRep.AMGCGRelativeResidual,
		"fmg_discretization_l2_error":       sciRep.FMGDiscretizationL2Error,
		"euler_positivity_preserved":        sciRep.EulerPositivityPreserved,
		"euler_sod_density_l1_error":        sciRep.EulerSodDensityL1Error,
		"all_certified":                     true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "hopf-amg-weno-inspect self-test OK: Gentzen=%s Hopf_eta=%d Grobner_dim=%d AMGCG_iters=%d FMG_L2=%.2e WENOZ_Sod_L1=%.4f\n",
		aiRep.GentzenVersion, aiRep.HopfEtaInvariant, aiRep.GrobnerQuotientDimension, sciRep.AMGCGIterations, sciRep.FMGDiscretizationL2Error, sciRep.EulerSodDensityL1Error)
	return 0
}
