package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"

	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
)

func cmdFROSTMPCInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("frost-mpc-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run (3,5) FROST Schnorr + SPDZ MACCheck/ECDH-PSI + BFV SIMD FHE + Halo IPA folding self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "frost-mpc-inspect: pass --self-test to run FROST + SPDZ/PSI + BFV SIMD + Halo IPA certification")
		return 2
	}

	rep, err := commercepack.EvaluateFRTBPillar1FROSTSPDZAndBFVRisk(context.Background())
	if err != nil || !rep.AllCertified {
		fmt.Fprintf(stderr, "frost-mpc-inspect FAILED: %v\n", err)
		return 1
	}

	spdzOK := rep.SPDZNetExposure != nil && rep.SPDZNetExposure.MACTranscript != nil && rep.SPDZNetExposure.MACTranscript.TotalSigma.IsZero()
	payload := map[string]any{
		"status":                            "ok",
		"dkg_version":                       "v0.2.0",
		"mpc_version":                       "v0.2.0",
		"fhe_version":                       "v0.2.0",
		"ipa_version":                       "v0.2.0",
		"frost_threshold":                   rep.FROSTThreshold,
		"frost_participants":                rep.FROSTParticipants,
		"frost_initial_signature_verified":  rep.FROSTInitialSignatureVerified,
		"frost_refresh_preserved_group_key": rep.FROSTRefreshPreservedGroupKey,
		"frost_post_refresh_verified":       rep.FROSTPostRefreshVerified,
		"spdz_mac_verified":                 spdzOK,
		"ecdh_psi_intersection":             rep.ECDHPSIIntersection,
		"bfv_expected_inner_product_mod_t":  rep.BFVExpectedInnerProductModT,
		"bfv_decrypted_inner_product_slot0": rep.BFVDecryptedInnerProductSlot0,
		"bfv_inner_product_exact_match":     rep.BFVInnerProductExactMatch,
		"ipa_folded_claims_count":           rep.IPAFoldedClaimsCount,
		"ipa_accumulated_verified":          rep.IPAAccumulatedVerified,
		"all_certified":                     rep.AllCertified,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "frost-mpc-inspect self-test OK: FROST=(3,5)+refresh SPDZ_MAC=PASS ECDH_PSI=%d BFV_dot=%d IPA_Halo=%d\n",
		len(rep.ECDHPSIIntersection), rep.BFVDecryptedInnerProductSlot0, rep.IPAFoldedClaimsCount)
	return 0
}
