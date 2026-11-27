package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/schemareg"
	"github.com/ericsonweah/rawgo/primitives/vass"
)

func cmdUkkonenAhoRANSInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ukkonen-aho-rans-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run SQLite v0.17.0 QUALIFY/LATERAL/ZoneMap + Ukkonen v0.2.0 + Double-Array Aho v0.2.0 + Wu-Manber Bitap v0.2.0 + Re-Pair SLP v0.2.0 + 4-Way Interleaved rANS v0.2.0 self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "ukkonen-aho-rans-inspect: pass --self-test to run SQLite v0.17.0 + Ukkonen + Aho + Bitap + Re-Pair SLP + Interleaved rANS certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	rep, err := datapack.ProbeSQLiteV017TextCompressionAndCQRSSuite(ctx, nil)
	if err != nil || !rep.AllCertified {
		fmt.Fprintf(stderr, "ukkonen-aho-rans-inspect FAILED: rep=%+v err=%v\n", rep, err)
		return 1
	}

	payload := map[string]any{
		"status":                           "ok",
		"sqlite_version":                   rep.SQLiteVersion,
		"ukkonen_version":                  rep.UkkonenVersion,
		"aho_version":                      rep.AhoVersion,
		"bitap_version":                    rep.BitapVersion,
		"repair_version":                   rep.RePairVersion,
		"arithcode_version":                rep.ArithCodeVersion,
		"qualify_filtered_rows":            rep.QualifyFilteredRows,
		"lateral_left_join_rows":           rep.LateralLeftJoinRows,
		"lateral_null_padded_preserved":    rep.LateralNullPaddedPreserved,
		"zonemap_int64_skip_ratio":         rep.ZoneMapInt64SkipRatio,
		"zonemap_shadow_reload_verified":   rep.ZoneMapShadowReloadVerified,
		"online_suffix_distinct":           rep.OnlineSuffixDistinctSubstrings,
		"generalized_suffix_lcs":           rep.GeneralizedSuffixLCS,
		"aho_double_array_states":          rep.AhoDoubleArrayStates,
		"aho_stream_parity_verified":       rep.AhoStreamParityVerified,
		"bitap_damerau_matched":            rep.BitapDamerauTranspositionMatched,
		"repair_slp_compression_ratio":     rep.RePairSLPCompressionRatio,
		"repair_slp_substring_exact_ok":    rep.RePairSLPSubstringExactOK,
		"interleaved_rans_shannon_gap":     rep.InterleavedRANSShannonGapBits,
		"order1_beats_order0_verified":     rep.Order1BeatsOrder0Verified,
		"all_certified":                    rep.AllCertified,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "ukkonen-aho-rans-inspect self-test OK: SQLite=%s(ZoneMapSkip=%.1f%%) Ukkonen_dist=%d Aho_DFA=%d RePair_SLP=%.2fx rANS_gap=%.4fbits\n",
		rep.SQLiteVersion, rep.ZoneMapInt64SkipRatio*100.0, rep.OnlineSuffixDistinctSubstrings, rep.AhoDoubleArrayStates, rep.RePairSLPCompressionRatio, rep.InterleavedRANSShannonGapBits)
	return 0
}

func cmdCOSEMLSCQRSInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cose-mls-cqrs-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Auth v0.16.0 CWT-PoP/JARM/Passkey + JWT v0.2.0 COSE/CWT + Cache v0.3.0 W-TinyLFU/Singleflight + Crypto v0.2.0 MLS TreeKEM/Ratchet + Reconcile v0.3.0 GC + SchemaReg/EventSource CQRS self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "cose-mls-cqrs-inspect: pass --self-test to run Auth v0.16.0 + COSE/CWT + W-TinyLFU + MLS TreeKEM + K8s Reconcile GC + CQRS certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Auth v0.16.0 (CWT-PoP + JARM + Passkey Policy) + JWT v0.2.0 (COSE_Sign1/Encrypt0/CWT) + Cache v0.3.0
	now := time.Now().UTC()
	deriveEd := func(label string) ed25519.PrivateKey {
		sum := sha256.Sum256([]byte(label))
		return ed25519.NewKeyFromSeed(sum[:])
	}
	issKey := deriveEd("cli-wave10-cwt-issuer")
	holderKey := deriveEd("cli-wave10-cwt-holder")
	jarmKey := deriveEd("cli-wave10-jarm-issuer")

	issuedPoP, err := auth.IssuePoPCWT(auth.PoPCWTIssueOptions{
		Issuer:           "https://id.rawgo.local",
		Subject:          "cli_wave10_operator",
		Audience:         "https://api.rawgo.local",
		Scope:            "ops:reconcile",
		IssuedAt:         now,
		TTL:              10 * time.Minute,
		IssuerSigner:     issKey,
		HolderPublicKey:  holderKey.Public(),
		ConfirmationMode: auth.CWTConfirmationCOSEKey,
		WrapCBORTags:     true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect IssuePoPCWT FAILED: %v\n", err)
		return 1
	}
	presPoP, err := auth.CreateCWTPoPPresentation(auth.CWTPoPPresentationOptions{
		CWT:          issuedPoP.Raw,
		HolderSigner: holderKey,
		Audience:     "https://api.rawgo.local",
		Nonce:        "cli-pop-nonce-1",
		HTTPMethod:   "POST",
		TargetURI:    "https://api.rawgo.local/v1/reconcile",
		IssuedAt:     now.Add(time.Second),
	})
	if err != nil {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect CreateCWTPoPPresentation FAILED: %v\n", err)
		return 1
	}
	popCache := auth.NewCWTPoPReplayCache(32)
	popOpts := auth.CWTPoPVerifyOptions{
		TrustedIssuerKeys:   []crypto.PublicKey{issKey.Public()},
		ExpectedIssuer:      "https://id.rawgo.local",
		ExpectedCWTAudience: "https://api.rawgo.local",
		ExpectedAudience:    "https://api.rawgo.local",
		ExpectedNonce:       "cli-pop-nonce-1",
		ExpectedHTTPMethod:  "POST",
		ExpectedTargetURI:   "https://api.rawgo.local/v1/reconcile",
		ReplayCache:         popCache,
		Now:                 func() time.Time { return now.Add(2 * time.Second) },
	}
	if _, err := auth.VerifyCWTPoPPresentation(presPoP.Raw, popOpts); err != nil {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect VerifyCWTPoPPresentation FAILED: %v\n", err)
		return 1
	}
	if _, err := auth.VerifyCWTPoPPresentation(presPoP.Raw, popOpts); !errors.Is(err, auth.ErrCWTPoPReplay) {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect expected ErrCWTPoPReplay, got %v\n", err)
		return 1
	}

	jarmOut, err := auth.IssueJARMAuthorizationResponse(auth.JARMIssueOptions{
		Issuer:       "https://auth.rawgo.local",
		ClientID:     "cli-fapi-client",
		RedirectURI:  "https://rp.rawgo.local/cb",
		ResponseMode: auth.JARMResponseModeQueryJWT,
		ResponseType: "code",
		State:        "cli-jarm-state",
		Code:         "ac_cli_wave10",
		IssuedAt:     now,
		Signer:       jarmKey,
	})
	if err != nil {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect IssueJARMAuthorizationResponse FAILED: %v\n", err)
		return 1
	}
	jarmCache := auth.NewJARMReplayCache(32)
	jarmVOpts := auth.JARMVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{jarmKey.Public()},
		ExpectedIssuer:    "https://auth.rawgo.local",
		ExpectedClientID:  "cli-fapi-client",
		ExpectedState:     "cli-jarm-state",
		ReplayCache:       jarmCache,
		Now:               func() time.Time { return now.Add(time.Second) },
	}
	if _, err := auth.VerifyJARMAuthorizationResponse(jarmOut.ResponseJWT, jarmVOpts); err != nil {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect VerifyJARMAuthorizationResponse FAILED: %v\n", err)
		return 1
	}
	if _, err := auth.VerifyJARMAuthorizationResponse(jarmOut.ResponseJWT, jarmVOpts); !errors.Is(err, auth.ErrJARMReplay) {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect expected ErrJARMReplay, got %v\n", err)
		return 1
	}

	rpHash := sha256.Sum256([]byte("console.rawgo.local"))
	var hwAuthData [37]byte
	copy(hwAuthData[:32], rpHash[:])
	hwAuthData[32] = auth.AuthDataFlagUP | auth.AuthDataFlagUV
	binary.BigEndian.PutUint32(hwAuthData[33:37], 9)
	const yubiAAGUID = "2fc0579f-8113-47ea-b116-bb5a8db9202a"
	pkDec, err := auth.EvaluatePasskeyAuthenticatorPolicy(
		auth.PasskeyPolicyEvaluationInput{
			AuthenticatorData: hwAuthData[:],
			StoredCredential: &auth.PasskeyRecord{
				CredentialID: "cred_cli_hw",
				AAGUID:       yubiAAGUID,
				SignCount:    8,
			},
		},
		auth.PasskeyAuthenticatorPolicy{
			Tier:           auth.TierHighAssuranceHardwareBound,
			AllowedAAGUIDs: []string{yubiAAGUID},
			ExpectedRPID:   "console.rawgo.local",
		},
	)
	if err != nil || !pkDec.Allowed || !pkDec.IsHardwareBound {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect EvaluatePasskeyAuthenticatorPolicy FAILED: %v\n", err)
		return 1
	}

	coseKey, err := jwt.GenerateCOSEKey([]byte("cli-cose-ed"), jwt.COSEAlgEdDSA)
	if err != nil {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect GenerateCOSEKey FAILED: %v\n", err)
		return 1
	}
	cosePub, _ := coseKey.Public()
	coseSigned, err := jwt.SignCOSESign1([]byte("cli-cose-payload"), coseKey, []byte("cli-aad"))
	if err != nil || jwt.ValidateDeterministicCBOR(coseSigned) != nil {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect SignCOSESign1 FAILED: %v\n", err)
		return 1
	}
	coseVer, err := jwt.VerifyCOSESign1(coseSigned, cosePub, []byte("cli-aad"))
	if err != nil || !bytes.Equal(coseVer.Payload, []byte("cli-cose-payload")) {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect VerifyCOSESign1 FAILED: %v\n", err)
		return 1
	}

	wt := cache.NewSWRSWRWTinyLFUCache[string, int](64)
	wt.Set("k1", 101)
	vCache, okCache := wt.Get("k1")
	sf := cache.NewSingleflightGroup[string, int]()
	vSF, _, errSF := sf.Do(ctx, "sf-k1", func(context.Context) (int, error) { return 202, nil })
	if !okCache || vCache != 101 || errSF != nil || vSF != 202 {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect Cache v0.3.0 check FAILED\n")
		return 1
	}

	// 2. Ops Pack Wave 10: MLS TreeKEM + Double Ratchet + K8s Reconcile Finalizers/GC/WorkQueue
	opsRep, err := opspack.VerifyMLSTreeKEMReconcileAndVASS(ctx)
	if err != nil || !opsRep.AllCertified {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect Ops MLS/Reconcile suite FAILED: rep=%+v err=%v\n", opsRep, err)
		return 1
	}

	// 3. SchemaReg v0.2.0 FULL_TRANSITIVE/Lens + EventSource v0.2.0 Snapshot/Upcaster/Projection CQRS
	sV1 := schemareg.SchemaDef{
		Name:   "LedgerOrder",
		Format: schemareg.FormatAvro,
		Fields: []schemareg.FieldDef{
			{Name: "order_id", Tag: 1, Type: schemareg.TypeString, Required: true},
			{Name: "status", Tag: 2, Type: schemareg.TypeEnum, Required: true, EnumSymbols: []string{"NEW", "FILLED"}},
		},
	}
	sV2 := schemareg.SchemaDef{
		Name:   "LedgerOrder",
		Format: schemareg.FormatAvro,
		Fields: []schemareg.FieldDef{
			{Name: "order_id", Tag: 1, Type: schemareg.TypeString, Required: true},
			{Name: "status", Tag: 2, Type: schemareg.TypeEnum, Required: true, EnumSymbols: []string{"NEW", "FILLED"}},
			{Name: "desk", Tag: 3, Type: schemareg.TypeString, Required: true, HasDefault: true, DefaultValue: "CORE"},
		},
	}
	sV3 := schemareg.SchemaDef{
		Name:   "LedgerOrder",
		Format: schemareg.FormatAvro,
		Fields: []schemareg.FieldDef{
			{Name: "order_id", Tag: 1, Type: schemareg.TypeString, Required: true},
			{Name: "status", Tag: 2, Type: schemareg.TypeEnum, Required: true, EnumSymbols: []string{"NEW", "FILLED"}},
			{Name: "desk", Tag: 3, Type: schemareg.TypeString, Required: true, HasDefault: true, DefaultValue: "CORE"},
			{Name: "region", Tag: 4, Type: schemareg.TypeString, Required: true, HasDefault: true, DefaultValue: "US"},
		},
	}
	compatRep, err := schemareg.EvaluateCompatibility(schemareg.CompatFullTransitive, []schemareg.SchemaDef{sV1, sV2}, sV3)
	if err != nil || !compatRep.Compatible {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect EvaluateCompatibility FAILED: rep=%+v err=%v\n", compatRep, err)
		return 1
	}
	lensReg := schemareg.NewSchemaRegistry(schemareg.CompatNone)
	_, _ = lensReg.Register("orders", schemareg.SchemaDef{
		Name: "Order",
		Fields: []schemareg.FieldDef{
			{Name: "ord_id", Tag: 1, Type: schemareg.TypeString, Required: true},
			{Name: "cents", Tag: 2, Type: schemareg.TypeInt32, Required: true},
		},
	})
	_, _ = lensReg.Register("orders", schemareg.SchemaDef{
		Name: "Order",
		Fields: []schemareg.FieldDef{
			{Name: "order_id", Tag: 1, Type: schemareg.TypeString, Required: true, Aliases: []string{"ord_id"}},
			{Name: "amount_minor", Tag: 2, Type: schemareg.TypeInt64, Required: true},
			{Name: "currency", Tag: 3, Type: schemareg.TypeString, Required: true, HasDefault: true, DefaultValue: "USD"},
		},
	})
	lensSpec := schemareg.SchemaLens{
		FromVersion: 1,
		ToVersion:   2,
		Rules: []schemareg.FieldLensRule{
			{Op: schemareg.LensRename, Field: "cents", TargetField: "amount_minor"},
			{Op: schemareg.LensDefault, Field: "currency", ForwardDefault: "USD"},
		},
	}
	projV2, err := schemareg.ProjectRecordBetweenVersions(lensReg, "orders", 1, 2, map[string]any{"ord_id": "ord-1", "cents": int32(5000)}, lensSpec)
	if err != nil {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect ProjectRecordBetweenVersions(1->2) FAILED: %v\n", err)
		return 1
	}
	projV1, err := schemareg.ProjectRecordBetweenVersions(lensReg, "orders", 2, 1, projV2, lensSpec)
	if err != nil || projV1["ord_id"] != "ord-1" || projV1["cents"] != int32(5000) {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect ProjectRecordBetweenVersions(2->1) FAILED: %v\n", err)
		return 1
	}

	up12 := eventsource.NewUpcasterChain()
	_ = up12.Register("WalletCredited", 1, 2, func(p map[string]any) (map[string]any, error) {
		p["delta_balance"] = p["cents"]
		delete(p, "cents")
		return p, nil
	})
	up23 := eventsource.NewUpcasterChain()
	_ = up23.Register("WalletCredited", 2, 3, func(p map[string]any) (map[string]any, error) {
		p["rail"] = "FEDNOW"
		return p, nil
	})
	upChain, err := up12.Compose(up23)
	if err != nil {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect UpcasterChain.Compose FAILED: %v\n", err)
		return 1
	}
	evStore := eventsource.NewSnapshotEventStore(eventsource.SnapshotEventStoreConfig{SnapshotInterval: 5, Upcasters: upChain})
	for i := 0; i < 12; i++ {
		if _, err := evStore.Append("wallet-cli", i, eventsource.DomainEvent{
			EventType: "WalletCredited", SchemaVersion: 1, Payload: map[string]any{"cents": 250.0}, Timestamp: now,
		}); err != nil {
			fmt.Fprintf(stderr, "cose-mls-cqrs-inspect SnapshotEventStore.Append FAILED: %v\n", err)
			return 1
		}
	}
	snapAgg, err := evStore.LoadAggregateFromSnapshot("wallet-cli")
	if err != nil || snapAgg.DeltaEventsReplayed != 2 || snapAgg.State["balance"] != 3000.0 {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect LoadAggregateFromSnapshot FAILED: %+v err=%v\n", snapAgg, err)
		return 1
	}
	projRunner := eventsource.NewProjectionRunner(evStore, eventsource.NewMemoryCheckpointStore())
	projectedTotal := 0
	_ = projRunner.Register("wallet_total", func(_ context.Context, ev eventsource.DomainEvent) error {
		if v, ok := ev.Payload["delta_balance"].(float64); ok {
			projectedTotal += int(v)
		}
		return nil
	})
	if applied, err := projRunner.CatchUp(ctx); err != nil || applied != 12 {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect ProjectionRunner.CatchUp FAILED: applied=%d err=%v\n", applied, err)
		return 1
	}
	batch, _ := evStore.ReadGlobalFrom(0, 20)
	if dup, err := projRunner.ApplyBatch(ctx, "wallet_total", batch); err != nil || dup != 0 || projectedTotal != 3000 {
		fmt.Fprintf(stderr, "cose-mls-cqrs-inspect ProjectionRunner exact-once FAILED: dup=%d total=%d err=%v\n", dup, projectedTotal, err)
		return 1
	}

	payload := map[string]any{
		"status":                            "ok",
		"auth_version":                      "v0.16.0",
		"jwt_version":                       "v0.2.0",
		"cache_version":                     "v" + cache.Version,
		"crypto_version":                    opsRep.CryptoVersion,
		"reconcile_version":                 opsRep.ReconcileVersion,
		"schemareg_version":                 "v0.2.0",
		"eventsource_version":               "v0.2.0",
		"cwt_pop_replay_blocked":            true,
		"jarm_replay_blocked":               true,
		"passkey_hardware_bound_verified":   pkDec.IsHardwareBound,
		"cose_sign1_deterministic_cbor_ok":  true,
		"mls_log_n_ciphertexts":             opsRep.MLSLogNCiphertextCount,
		"mls_post_removal_eviction_ok":      opsRep.MLSPostRemovalEvictionVerified,
		"double_ratchet_replay_rejected":    opsRep.DoubleRatchetReplayRejected,
		"reconcile_owner_gc_cascaded_ok":    opsRep.ReconcileOwnerGCCascadedOK,
		"workqueue_dirty_processing_ok":     opsRep.WorkQueueDirtyProcessingSerializedOK,
		"schema_full_transitive_compatible": compatRep.Compatible,
		"schema_lens_roundtrip_verified":    true,
		"snapshot_delta_events_replayed":    snapAgg.DeltaEventsReplayed,
		"projection_exact_once_total":       projectedTotal,
		"all_certified":                     true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "cose-mls-cqrs-inspect self-test OK: Auth=v0.16.0(CWT-PoP+JARM+Passkey) COSE=PASS MLS_TreeKEM=O(log2(8))->%d Reconcile_GC=PASS CQRS_ExactOnce=%d\n",
		opsRep.MLSLogNCiphertextCount, projectedTotal)
	return 0
}

func cmdLDPCPolarGraphQLInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ldpc-polar-graphql-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run QC-LDPC Layered Min-Sum v0.2.0 + CA-SCL Polar v0.2.0 + GraphQL Security/APQ/@defer v0.2.0 + Ledger v0.14.0 SEC-IRBA/72.5% Floor/colr.016/semt.002 + NetworkSimplex v0.2.0 self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "ldpc-polar-graphql-inspect: pass --self-test to run QC-LDPC + CA-SCL Polar + GraphQL v0.2.0 + Ledger v0.14.0 + NetworkSimplex certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	protoRep, err := protocolpack.ProbeQCLDPCCASCLPolarAndGraphQLSuite(ctx)
	if err != nil || !protoRep.AllCertified {
		fmt.Fprintf(stderr, "ldpc-polar-graphql-inspect Protocol suite FAILED: rep=%+v err=%v\n", protoRep, err)
		return 1
	}

	commRep, err := commercepack.EvaluateSecuritizationFloorSimplexAndCustodySuite(ctx, commercepack.SecuritizationFloorSimplexCustodyRequest{})
	if err != nil || !commRep.AllCertified {
		fmt.Fprintf(stderr, "ldpc-polar-graphql-inspect Commerce/Treasury suite FAILED: rep=%+v err=%v\n", commRep, err)
		return 1
	}

	payload := map[string]any{
		"status":                            "ok",
		"ldpc_version":                      protoRep.LDPCVersion,
		"polar_version":                     protoRep.PolarVersion,
		"graphql_version":                   protoRep.GraphQLVersion,
		"ledger_version":                    commRep.LedgerVersion,
		"network_simplex_version":           commRep.NetworkSimplexVersion,
		"qc_ldpc_tanner_girth":              protoRep.QCLDPCTannerGirth,
		"qc_ldpc_layered_speedup_ratio":     protoRep.QCLDPCLayeredSpeedupRatio,
		"polar_crc_passed":                  protoRep.PolarCRCPassed,
		"polar_lazy_clones_saved":           protoRep.PolarLazyClonesSaved,
		"graphql_apq_miss_then_hit_ok":      protoRep.GraphQLAPQMissThenHitVerified,
		"graphql_defer_patch_count":         protoRep.GraphQLDeferPatchCount,
		"sec_irb_stc_relief_verified":       commRep.SecIRBSTCReliefVerified,
		"output_floor_binding":              commRep.OutputFloorBinding,
		"output_floor_floored_rwa_minor":    commRep.OutputFloorFlooredRWAMinor,
		"simplex_complementary_slackness":   commRep.SimplexComplementarySlacknessOK,
		"colr016_status":                    commRep.Colr016Status,
		"custody_break_isin_count":          commRep.CustodyBreakISINCount,
		"all_certified":                     true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "ldpc-polar-graphql-inspect self-test OK: QC-LDPC_speedup=%.2fx Polar_clones_saved=%d GraphQL_defer=%d Ledger=%s(Floor=72.5%%,colr.016=%s) Simplex=PASS\n",
		protoRep.QCLDPCLayeredSpeedupRatio, protoRep.PolarLazyClonesSaved, protoRep.GraphQLDeferPatchCount, commRep.LedgerVersion, commRep.Colr016Status)
	return 0
}

func cmdPoincareVASSSQPLBMInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("poincare-vass-sqp-lbm-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Gentzen v0.11.0 Poincare/Postnikov/Whitehead + Angluin v0.2.0 Tree/Mealy + VASS v0.2.0 Coverability/Rackoff + AA-ADMM v0.2.0 + Filter SQP v0.2.0 + D2Q9 MRT LBM v0.2.0 self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "poincare-vass-sqp-lbm-inspect: pass --self-test to run Gentzen v0.11.0 + Angluin + VASS + AA-ADMM + Filter SQP + D2Q9 MRT LBM certification")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	aiRep, err := aipack.VerifyPoincareDualityPostnikovWhiteheadAndAngluin(ctx)
	if err != nil || !aiRep.AllCertified {
		fmt.Fprintf(stderr, "poincare-vass-sqp-lbm-inspect AI/Gentzen/Angluin suite FAILED: rep=%+v err=%v\n", aiRep, err)
		return 1
	}

	doublerVASS := &vass.VASS{
		States:         []string{"PumpMode", "ReloadMode", "Committed"},
		Dimension:      3,
		Counters:       []string{"c0", "c1", "permit"},
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		Transitions: []vass.VASSTransition{
			{Name: "double_step", From: 0, To: 0, Pre: []int{1, 0, 1}, Post: []int{0, 2, 1}},
			{Name: "enter_reload", From: 0, To: 1, Pre: []int{0, 0, 1}, Post: []int{0, 0, 0}},
			{Name: "transfer_back", From: 1, To: 1, Delta: []int{1, -1, 0}},
			{Name: "exit_reload", From: 1, To: 0, Pre: []int{0, 0, 0}, Post: []int{0, 0, 1}},
			{Name: "commit", From: 0, To: 2, Pre: []int{0, 0, 1}, Post: []int{0, 0, 0}},
		},
	}
	covRep, err := vass.DecideBackwardCoverabilityVASS(vass.BackwardCoverabilityQuery{
		System: doublerVASS, InitialState: 0, InitialMarking: []int{1, 0, 1}, TargetState: 2, TargetMarking: []int{0, 6, 0},
	})
	if err != nil || !covRep.Coverable || !covRep.WitnessVerified || !covRep.AntichainVerified {
		fmt.Fprintf(stderr, "poincare-vass-sqp-lbm-inspect DecideBackwardCoverabilityVASS FAILED: rep=%+v err=%v\n", covRep, err)
		return 1
	}
	unbRep, err := vass.AnalyzeVASSBoundedness(doublerVASS, 5000)
	if err != nil || unbRep.Bounded || !unbRep.CertificateVerified || unbRep.CounterBounds[0] != vass.Omega {
		fmt.Fprintf(stderr, "poincare-vass-sqp-lbm-inspect AnalyzeVASSBoundedness FAILED: rep=%+v err=%v\n", unbRep, err)
		return 1
	}

	sciRep, err := scicomppack.New().RunADMMSQPAndLBMPipeline(ctx)
	if err != nil || !sciRep.AllCertified {
		fmt.Fprintf(stderr, "poincare-vass-sqp-lbm-inspect SciComp ADMM/SQP/LBM suite FAILED: rep=%+v err=%v\n", sciRep, err)
		return 1
	}

	payload := map[string]any{
		"status":                                "ok",
		"gentzen_version":                       aiRep.GentzenVersion,
		"angluin_version":                       aiRep.AngluinVersion,
		"vass_version":                          "v0.2.0",
		"admm_version":                          sciRep.ADMMVersion,
		"sqp_version":                           sciRep.SQPVersion,
		"lbm_version":                           sciRep.LBMVersion,
		"torus_integral_poincare_duality_ok":    aiRep.TorusIntegralPoincareDualityOK,
		"cp2_kuehnel_integral_poincare_ok":      aiRep.CP2KuehnelIntegralPoincareDualityOK,
		"klein_mod2_poincare_duality_ok":        aiRep.KleinMod2PoincareDualityOK,
		"postnikov_s2_separated_from_em":        aiRep.PostnikovS2SeparatedFromEMProduct,
		"whitehead_deg2_rational_only_verified": aiRep.WhiteheadDeg2RationalOnlyVerified,
		"angluin_rivest_schapire_savings_ok":    aiRep.AngluinRivestSchapireSavingsOK,
		"mealy_tcp_canonical_isomorphic_ok":     aiRep.MealyTCPCanonicalIsomorphicOK,
		"vass_coverable_witness_verified":       covRep.WitnessVerified,
		"vass_unbounded_omega_witness_ok":       unbRep.CertificateVerified,
		"admm_aa_speedup_ratio":                 sciRep.ADMMAASpeedupRatio,
		"sqp_hs71_kkt_certified":                sciRep.SQPHS71KKTCertified,
		"sqp_rosenbrock_kkt_certified":          sciRep.SQPRosenbrockKKTCertified,
		"lbm_poiseuille_relative_l2_error":      sciRep.LBMPoiseuilleRelativeL2Error,
		"lbm_cavity_mass_conserved":             sciRep.LBMCavityMassConserved,
		"all_certified":                         true,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "poincare-vass-sqp-lbm-inspect self-test OK: Gentzen=%s(Poincare+Postnikov+Whitehead) Angluin_MQ=%d/%d VASS=PASS AA-ADMM=%.2fx SQP_HS71=%.6f LBM_L2=%.2e\n",
		aiRep.GentzenVersion, aiRep.AngluinTreeMembershipQueries, aiRep.AngluinTableMembershipQueries, sciRep.ADMMAASpeedupRatio, sciRep.SQPHS71Objective, sciRep.LBMPoiseuilleRelativeL2Error)
	return 0
}
