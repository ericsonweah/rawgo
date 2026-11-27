package domain

import (
	"github.com/ericsonweah/rawgo/primitives/store"
)

// Table names in the RawXForge transactional store.DB.
const (
	TableUsers         = "rf_users"
	TableOrgs          = "rf_organizations"
	TableMemberships   = "rf_memberships"
	TableProjects      = "rf_projects"
	TableServices      = "rf_services"
	TableEnvironments  = "rf_environments"
	TableProviders     = "rf_provider_connections"
	TableServers       = "rf_servers"
	TableRepos         = "rf_repositories"
	TableWebhooks      = "rf_webhook_deliveries"
	TableArtifacts     = "rf_artifacts"
	TableReleases      = "rf_releases"
	TableOperations    = "rf_operations"
	TableOperationLogs = "rf_operation_logs"
	TableSecrets       = "rf_secrets"
	TableDomainsTLS    = "rf_domains_tls"
	TableWorkers       = "rf_supervised_workers"
	TableSchedules     = "rf_scheduled_tasks"
	TableBackups       = "rf_backups"
	TableAuditEvents   = "rf_audit_events"
	TableSubscriptions = "rf_subscriptions"
	TableBillingEvents = "rf_billing_events"
	TableIdempotency   = "rf_idempotency_keys"
	TableAPITokens       = "rf_api_tokens"
	TableAlertWebhooks   = "rf_alert_webhooks"
	TableBackingServices = "rf_backing_services"
	TableOutboundEmails  = "rf_outbound_emails"
	TableS3Targets       = "rf_s3_targets"
	TablePasskeys        = "rf_passkeys"
	TableEdgePolicies    = "rf_edge_policies"
	TableL4Routes        = "rf_l4_routes"
	TableReleaseTasks        = "rf_release_tasks"
	TableUptimeProbes        = "rf_uptime_probes"
	TableMetricsTokens       = "rf_metrics_tokens"
	TableSSOConfigs             = "rf_sso_configs"
	TableReleaseAttestations    = "rf_release_attestations"
	TableStatusPages            = "rf_status_pages"
	TableRetentionPolicies      = "rf_retention_policies"
	TableCanaryPolicies         = "rf_canary_policies"
	TableSecretRotationPolicies = "rf_secret_rotation_policies"
	TableEdgeCachePolicies      = "rf_edge_cache_policies"
	TableAuditChain             = "rf_audit_chain"
	TableAuditCheckpoints       = "rf_audit_checkpoints"
	TableFeatureFlags           = "rf_feature_flags"
	TableGuardrailPolicies      = "rf_guardrail_policies"
	TableApprovalRequests       = "rf_approval_requests"
	TableTelemetryAnomalies     = "rf_telemetry_anomalies"
	TableShadowMirrors          = "rf_shadow_mirrors"
	TableWorkloadCronJobs       = "rf_workload_cron_jobs"
	TableMeshIdentities         = "rf_mesh_identities"
	TableFinOpsBudgets          = "rf_finops_budgets"
	TableEdgeWAFPolicies        = "rf_edge_waf_policies"
	TableResiliencePolicies     = "rf_resilience_policies"
	TableSchemaMigrations       = "rf_schema_migrations"
	TableJITGrants              = "rf_jit_grants"
	TableTracePolicies          = "rf_trace_policies"
	TableWasmPlugins            = "rf_wasm_plugins"
	TableDriftReconciliations   = "rf_drift_reconciliations"
	TablePQCAttestations        = "rf_pqc_attestations"
	TableRaftClusters           = "rf_raft_clusters"
	TableChaosGameDays          = "rf_chaos_gamedays"
	TableEgressPolicies         = "rf_egress_policies"
	TableProfileSnapshots       = "rf_profile_snapshots"
	TableGeoDNSPolicies         = "rf_geodns_policies"
	TableEnclaveAttestations    = "rf_enclave_attestations"
	TableCDCStreams             = "rf_cdc_streams"
	TableAutoscalerPolicies     = "rf_autoscaler_policies"
	TablePrivacyPipelines       = "rf_privacy_pipelines"
	TableAdmissionPolicies      = "rf_admission_policies"
	TableCRDTMeshes             = "rf_crdt_meshes"
	TableSandboxProfiles        = "rf_sandbox_profiles"
	TableZKPAudits              = "rf_zkp_audits"
	TableThresholdCeremonies    = "rf_threshold_ceremonies"
	TableWorkflowSagas          = "rf_workflow_sagas"
	TableOLAPLakehouses         = "rf_olap_lakehouses"
	TableFHEBlindLedgers        = "rf_fhe_blind_ledgers"
	TableWasmComponents         = "rf_wasm_components"
	TableCausalIncidents        = "rf_causal_incidents"
	TableDualControlQuorums     = "rf_dual_control_quorums"
	TableErasureVaults          = "rf_erasure_vaults"
	TableBuchiSafetyChecks      = "rf_buchi_safety_checks"
	TablePIRScreenings          = "rf_pir_screenings"
	TableSpotAuctions           = "rf_spot_auctions"
	TableTransparencyGossipAudits = "rf_transparency_gossip_audits"
	TablePSICohortAnalytics       = "rf_psi_cohort_analytics"
	TableDigitalTwinRuns          = "rf_digital_twin_runs"
	TableReproducibilityReceipts  = "rf_reproducibility_receipts"
	TableSMTReachabilityProofs    = "rf_smt_reachability_proofs"
	TableORAMSecretReceipts       = "rf_oram_secret_receipts"
	TableWassersteinCanaryGates   = "rf_wasserstein_canary_gates"
	TablePetriRunbookCerts        = "rf_petri_runbook_certs"
	TableAbsInterpGuardrailProofs = "rf_absinterp_guardrail_proofs"
	TableGarbledSLAAuctions       = "rf_garbled_sla_auctions"
	TableSketchDDoSTelemetry      = "rf_sketch_ddos_telemetry"
	TableDatalogAuthzProofs       = "rf_datalog_authz_proofs"
	TableEGraphRoutingPlans       = "rf_egraph_routing_plans"
	TableTimedAutoLeaseCerts      = "rf_timedauto_lease_certs"
	TableTDAPhaseAnomalies        = "rf_tda_phase_anomalies"
	TableSessionProtocolChecks    = "rf_session_protocol_checks"
	TableKATPacketProofs          = "rf_kat_packet_proofs"
	TableDDLHybridProofs          = "rf_ddl_hybrid_proofs"
	TableMatrixProfileDiscords    = "rf_matrixprofile_discords"
	TableSepLogicFrameProofs      = "rf_seplogic_frame_proofs"
	TableCICDependentProofs       = "rf_cic_dependent_proofs"
	TableCBFSafetyFilters         = "rf_cbf_safety_filters"
	TableKoopmanForecasts         = "rf_koopman_forecasts"
	TableRelyGuaranteeProofs      = "rf_relyguarantee_proofs"
	TableHoTTPushoutProofs        = "rf_hott_pushout_proofs"
	TableRHMPCPlans               = "rf_rhmpc_plans"
	TableWaveletRGScans           = "rf_waveletrg_scans"
	TableChoreographyProofs       = "rf_choreography_proofs"
	TableLinearLogicProofs        = "rf_linearlogic_proofs"
	TableHInfinitySyntheses       = "rf_hinfinity_syntheses"
	TableSheafCohomologyProofs    = "rf_sheaf_cohomology_proofs"
	TableHyperPropProofs          = "rf_hyperprop_proofs"
	TableRelAlgProofs             = "rf_relalg_proofs"
	TableHJIReachProofs           = "rf_hjireach_proofs"
	TableRoughPathScans           = "rf_roughpath_scans"
	TableVCGMechClearings         = "rf_vcgmech_clearings"
	TableByzQuorumProofs          = "rf_byzquorum_proofs"
	TableDPORConcurrencyProofs    = "rf_dpor_concurrency_proofs"
	TableConformalSLAScans        = "rf_conformal_sla_scans"
	TableFarkasDualProofs         = "rf_farkasdual_proofs"
	TableRamadgeSupervisorProofs  = "rf_ramadge_supervisor_proofs"
	TableSOSBarrierProofs         = "rf_sos_barrier_proofs"
	TableEProcessMartingales      = "rf_eprocess_martingales"
	TableCoreCoalitionAllocations = "rf_corecoalition_allocations"
	TablePRISMMDPProofs           = "rf_prismmdp_proofs"
	TableSTLRobustScans           = "rf_stlrobust_scans"
	TableHawkesCascadeScans       = "rf_hawkesproc_scans"
	TableGaleShapleyMatches       = "rf_galeshapley_matches"
	TableMeanFieldProofs          = "rf_meanfield_proofs"
	TableSNCBoundsProofs          = "rf_sncbounds_proofs"
	TableBeliefPropScans          = "rf_beliefprop_scans"
	TableCVaRCapacityPlans        = "rf_cvares_plans"
	TableZonotopeProofs           = "rf_zonotope_proofs"
	TablePOMDPCanaryPlans         = "rf_pomdp_plans"
	TableWassersteinDROPlans      = "rf_wassersteindro_plans"
	TableSubmodularPlacements     = "rf_submodular_placements"
	TableMaxPlusProofs            = "rf_maxplus_proofs"
	TableCMDPPlans                = "rf_cmdp_plans"
	TableCEGARProofs              = "rf_cegar_proofs"
	TableMirrorProxPlans          = "rf_mirrorprox_plans"
	TableDriftPenaltyPlans        = "rf_driftpenalty_plans"
	TableParityGameProofs         = "rf_paritygame_proofs"
	TableCFRRegretProofs          = "rf_cfrregret_proofs"
	TableSDFDataflowPlans         = "rf_sdfdataflow_plans"
	TableMeanPayoffProofs         = "rf_meanpayoff_proofs"
	TableIntervalODEProofs        = "rf_intervalode_proofs"
	TableBlackwellPlans           = "rf_blackwell_plans"
	TableConvexHullScans          = "rf_convexhull_scans"
	TableDantzigWolfePlans        = "rf_dantzigwolfe_plans"
	TableAumannCEPProofs          = "rf_aumanncep_proofs"
	TableKellyCriterionPlans      = "rf_kellycriterion_plans"
	TableSinkhornBaryScans        = "rf_sinkhornbary_scans"
	TableBranchBoundPlans         = "rf_branchbound_plans"
	TablePontryaginProofs         = "rf_pontryagin_proofs"
	TableSteinVariationalPlans    = "rf_steinvariational_plans"
	TableViterbiHMMScans          = "rf_viterbihmm_scans"
	TableGittinsIndexSchedules    = "rf_gittinsindex_schedules"
	TableBirkhoffVonProofs        = "rf_birkhoffvon_proofs"
	TableWaldSequentialGates      = "rf_waldsequential_gates"
	TableKalmanUKFPlans           = "rf_kalmanukf_plans"
	TableHungarianPlans           = "rf_hungarian_plans"
	TableLagrangianDualProofs     = "rf_lagrangiandual_proofs"
	TableIsotonicRegScans         = "rf_isotonicreg_scans"
	TableThompsonSampPlans        = "rf_thompsonsamp_plans"
	TableADMMConvexPlans          = "rf_admmconvex_plans"
	TableEdmondsKarpProofs        = "rf_edmondskarp_proofs"
	TableBendersDecompPlans       = "rf_bendersdecomp_plans"
	TableDualAveragingPlans       = "rf_dualaveraging_plans"
	TableBellmanFordProofs        = "rf_bellmanford_proofs"
	TableTarjanSCCProofs          = "rf_tarjanscc_proofs"
	TableEllipsoidProofs          = "rf_ellipsoid_proofs"
	TableKaczmarzScans            = "rf_kaczmarz_scans"
	TableFloydWarshallProofs      = "rf_floydwarshall_proofs"
	TableBoruvkaProofs            = "rf_boruvka_proofs"
	TableSinkhornKnoppPlans       = "rf_sinkhornknopp_plans"
	TableGomoryCutPlans           = "rf_gomorycut_plans"
	TableAStarProofs              = "rf_astar_proofs"
	TableKruskalProofs            = "rf_kruskal_proofs"
	TableConjugateGradScans       = "rf_conjugategrad_scans"
	TableKarmarkarPlans           = "rf_karmarkar_plans"
	TableDijkstraProofs           = "rf_dijkstra_proofs"
	TablePrimProofs               = "rf_prim_proofs"
	TableGMRESScans               = "rf_gmres_scans"
	TableProximalGradPlans        = "rf_proximalgrad_plans"
	TableSimplexProofs            = "rf_simplex_proofs"
	TablePageRankProofs           = "rf_pagerank_proofs"
	TableQRHouseholderScans       = "rf_qrhouseholder_scans"
	TableNelderMeadPlans          = "rf_neldermead_plans"
	TableCholeskyProofs           = "rf_cholesky_proofs"
	TableFordFulkersonProofs      = "rf_fordfulkerson_proofs"
	TableLevinsonScans            = "rf_levinson_scans"
	TableSubgradientPlans         = "rf_subgradient_plans"
	TableEdmondsBlossomProofs     = "rf_edmondsblossom_proofs"
	TableJohnsonsAPSPProofs       = "rf_johnsonsapsp_proofs"
	TableMINRESScans              = "rf_minres_scans"
	TableBrentPlans               = "rf_brent_plans"
	TableKuhnMunkresProofs        = "rf_kuhnmunkres_proofs"
	TableGrahamScanProofs         = "rf_grahamscan_proofs"
	TableConjugateResidualScans   = "rf_conjugateresidual_scans"
	TableFrankWolfeLPPlans        = "rf_frankwolfelp_plans"
	TableTarjanBridgeProofs       = "rf_tarjanbridge_proofs"
	TableKargerMinCutProofs       = "rf_kargermincut_proofs"
	TableSYMMLQScans              = "rf_symmlq_scans"
	TableGoldenSectionPlans       = "rf_goldensection_plans"
	TableKosarajuSCCProofs        = "rf_kosarajuscc_proofs"
	TableJarvisMarchProofs        = "rf_jarvismarch_proofs"
	TableTFQMRScans               = "rf_tfqmr_scans"
	TableShubertPiyavskiiPlans    = "rf_shubertpiyavskii_plans"
	TableEdmondsBranchingProofs   = "rf_edmondsbranching_proofs"
	TableMonotoneChainProofs      = "rf_monotonechain_proofs"
	TableCGSScans                 = "rf_cgs_scans"
	TableMullerRootPlans          = "rf_mullerroot_plans"
	TableGabowSCCProofs           = "rf_gabowscc_proofs"
	TableChanHullProofs           = "rf_chanhull_proofs"
	TableQMRScans                 = "rf_qmr_scans"
	TableHalleyRootPlans          = "rf_halleyroot_plans"
	TableTarjanLCAProofs          = "rf_tarjanlca_proofs"
	TableKirkpatrickSeidelProofs  = "rf_kirkpatrickseidel_proofs"
	TableIDRSScans                = "rf_idrs_scans"
	TableRidderRootPlans          = "rf_ridderroot_plans"
	TableBiconnectedProofs        = "rf_biconnected_proofs"
	TableQuickhullProofs          = "rf_quickhull_proofs"
	TableBiCGScans                = "rf_bicg_scans"
	TableDekkerRootPlans          = "rf_dekkerroot_plans"
	TableEulerianProofs           = "rf_eulerian_proofs"
	TableSPFAProofs               = "rf_spfa_proofs"
	TableLSQRScans                = "rf_lsqr_scans"
	TableSteffensenPlans          = "rf_steffensen_plans"
	TableFloydCycleProofs         = "rf_floydcycle_proofs"
	TableDialShortestProofs       = "rf_dialshortest_proofs"
	TableLSMRScans                = "rf_lsmr_scans"
	TableIllinoisRootPlans        = "rf_illinoisroot_plans"
	TableAhoCorasickProofs        = "rf_ahocorasick_proofs"
	TableSplayTreeProofs          = "rf_splaytree_proofs"
	TableGCRScans                 = "rf_gcr_scans"
	TableAitkenPlans              = "rf_aitken_plans"
	TableKMPProofs                = "rf_kmp_proofs"
	TableTreapProofs              = "rf_treap_proofs"
	TableBoyerMooreScans          = "rf_boyermoore_scans"
	TableRombergPlans             = "rf_romberg_plans"
	TableRabinKarpProofs          = "rf_rabinkarp_proofs"
	TableSkipListProofs           = "rf_skiplist_proofs"
	TableZAlgorithmScans          = "rf_zalgorithm_scans"
	TableSimpsonQuadPlans         = "rf_simpsonquad_plans"
	TableHorspoolProofs           = "rf_horspool_proofs"
	TableAVLTreeProofs            = "rf_avltree_proofs"
	TableSuffixAutomatonScans     = "rf_suffixautomaton_scans"
	TableGaussKronrodPlans        = "rf_gausskronrod_plans"
	TableSundaySearchProofs       = "rf_sundaysearch_proofs"
	TableRedBlackProofs           = "rf_redblack_proofs"
	TableTwoWayScans              = "rf_twoway_scans"
	TableClenshawCurtisPlans      = "rf_clenshawcurtis_plans"
	TableShiftOrProofs            = "rf_shiftor_proofs"
	TablePatriciaTrieProofs       = "rf_patriciatrie_proofs"
	TableBPlusTreeScans           = "rf_bplustree_scans"
	TableTanhSinhPlans            = "rf_tanhsinh_plans"
	TableBNDMProofs               = "rf_bndm_proofs"
	TableAATreeProofs             = "rf_aatree_proofs"
	TableKasaiScans               = "rf_kasai_scans"
	TableGaussLobattoPlans        = "rf_gausslobatto_plans"
	TableGalilSeiferasProofs      = "rf_galilseiferas_proofs"
	TableScapegoatTreeProofs      = "rf_scapegoattree_proofs"
	TableUkkonenLCPScans          = "rf_ukkonenlcp_scans"
	TableGaussRadauPlans          = "rf_gaussradau_plans"
	TableApostolicoProofs         = "rf_apostolico_proofs"
	TableWBTreeProofs             = "rf_wbtree_proofs"
	TableDC3SkewScans             = "rf_dc3skew_scans"
	TableFilonQuadPlans           = "rf_filonquad_plans"
	TableColussiProofs            = "rf_colussi_proofs"
	TableLinkCutProofs            = "rf_linkcuttree_proofs"
	TableLarssonSadakaneScans     = "rf_larssonsadakane_scans"
	TableGaussLaguerrePlans       = "rf_gausslaguerre_plans"
	TableCrochemorePerrinProofs   = "rf_crochemoreperrin_proofs"
	TableEulerTourProofs          = "rf_eulertourtree_proofs"
	TableManberMyersScans         = "rf_manbermyers_scans"
	TableGaussHermitePlans        = "rf_gausshermite_plans"
	TableSimonProofs              = "rf_simonstrings_proofs"
	TableHeavyEdgeProofs          = "rf_heavyedgepath_proofs"
	TableKarkkainenSandersScans   = "rf_karkkainensanders_scans"
	TableGaussJacobiPlans         = "rf_gaussjacobi_plans"
	TableGalilGiancarloProofs     = "rf_galilgiancarlo_proofs"
	TableTarjanVishkinProofs      = "rf_tarjanvishkin_proofs"
	TableInducedSAScans           = "rf_inducedsa_scans"
	TableGaussChebyshevPlans      = "rf_gausschebyshev_plans"
	TableTurboBMProofs            = "rf_turbobm_proofs"
	TableNagamochiProofs          = "rf_nagamochi_proofs"
	TableDuvalScans               = "rf_duval_scans"
	TableFejerPlans               = "rf_fejer_plans"
	TableRaitaProofs              = "rf_raita_proofs"
	TableHaoOrlinProofs           = "rf_haoorlin_proofs"
	TableMainLorentzScans         = "rf_mainlorentz_scans"
	TableNewtonCotesPlans         = "rf_newtoncotes_plans"
	TableBarycentricPlans         = "rf_barycentric_plans"
	TableSmithSearchProofs        = "rf_smithsearch_proofs"
	TableKargerSteinProofs        = "rf_kargerstein_proofs"
	TableCrochemoreRepScans       = "rf_crochemore_scans"
	TableRemezPlans               = "rf_remez_plans"
	TableBerryRavindranProofs     = "rf_berryravindran_proofs"
	TableGusfieldProofs           = "rf_gusfield_proofs"
	TableKolpakovKucherovScans    = "rf_kolpakovkucherov_scans"
	TableFloaterHormannPlans      = "rf_floaterhormann_plans"
	TableZhuTakaokaProofs         = "rf_zhutakaoka_proofs"
	TableGoldbergTarjanProofs     = "rf_goldbergtarjan_proofs"
	TableBannaiScans              = "rf_bannai_scans"
	TableAAAPlans                 = "rf_aaa_plans"
	TableFJSProofs                = "rf_fjs_proofs"
	TableNagamochiIbarakiProofs   = "rf_nagamochiibaraki_proofs"
	TableBoothScans               = "rf_booth_scans"
	TableThielePlans              = "rf_thiele_plans"
	TableReverseColussiProofs     = "rf_reversecolussi_proofs"
	TableMatulaProofs             = "rf_matula_proofs"
	TableShiloachVishkinScans     = "rf_shiloachvishkin_scans"
	TableBulirschStoerPlans       = "rf_bulirschstoer_plans"
	TableTunedBMProofs            = "rf_tunedbm_proofs"
	TableGabowMinCutProofs        = "rf_gabowmincut_proofs"
	TableJeuringScans             = "rf_jeuring_scans"
	TableWynnEpsilonPlans         = "rf_wynnepsilon_plans"
	TableApostolicoGiancarloProofs = "rf_apostolicogiancarlo_proofs"
	TablePadbergRaoProofs          = "rf_padbergrao_proofs"
	TableKMRScans                  = "rf_karpmillerrosenberg_scans"
	TableLevinUPlans               = "rf_levinu_plans"
	TableBCMProofs                 = "rf_breslauercolussimignosi_proofs"
	TableGoldbergRaoProofs         = "rf_goldbergrao_proofs"
	TableGusfieldTandemScans       = "rf_gusfieldtandem_scans"
	TableWenigerPlans              = "rf_weniger_plans"
	TableColussiGalilProofs        = "rf_colussigalil_proofs"
	TableCherkasskyGoldbergProofs  = "rf_cherkasskygoldberg_proofs"
	TableSmythRunScans             = "rf_smythrun_scans"
	TableBorweinPlans              = "rf_borwein_plans"
	TableCrochemoreRipostaProofs   = "rf_crochemoreriposta_proofs"
	TableOrlinMaxFlowProofs        = "rf_orlinmaxflow_proofs"
	TableFranekSmythScans          = "rf_franeksmyth_scans"
	TableHomeierPlans              = "rf_homeier_plans"
	TableTwoAlphabetProofs         = "rf_twoalphabet_proofs"
	TableKingRaoProofs             = "rf_kingrao_proofs"
	TableDeolindaLyndonScans       = "rf_deolindalyndon_scans"
	TableSidiWPlans                = "rf_sidiw_plans"
	TableCrochemoreRytterProofs    = "rf_crochemorerytter_proofs"
	TablePreflowPushProofs         = "rf_preflowpush_proofs"
	TableBannaiStirlingScans       = "rf_bannaistirling_scans"
	TableLevinUTransformPlans      = "rf_levinutransform_plans"
	TableGalilAmirProofs           = "rf_galilamir_proofs"
	TableMKMFlowProofs             = "rf_mkmflow_proofs"
	TableKolpakovRunsScans         = "rf_kolpakovruns_scans"
	TableBrezinShanksPlans         = "rf_brezinshanks_plans"
	TableVishkinWitnessProofs      = "rf_vishkinwitness_proofs"
	TableKarzanovFlowProofs        = "rf_karzanovflow_proofs"
	TableMainLorentzRunsScans      = "rf_mainlorentzruns_scans"
	TableLubkinWPlans              = "rf_lubkinw_plans"
	TableColeDuelProofs            = "rf_coleduel_proofs"
	TableCheriyanFlowProofs        = "rf_cheriyanflow_proofs"
	TableCrochemoreIliopoulosScans = "rf_crochemoreiliopoulos_scans"
	TableWynnRhoPlans              = "rf_wynnrho_plans"
	TableBreslauerDuelProofs       = "rf_breslauerduel_proofs"
	TableAhujaOrlinFlowProofs      = "rf_ahujaorlinflow_proofs"
	TableBannaiKubicaScans         = "rf_bannaikubica_scans"
	TableLevinUTransPlans          = "rf_levinutrans_plans"
	TableGalilParkProofs           = "rf_galilpark_proofs"
	TableGabowScalingProofs        = "rf_gabowscaling_proofs"
	TableBadkobehRunsScans         = "rf_badkobehruns_scans"
	TableSidiDTransPlans           = "rf_sididtrans_plans"
	TableCrochemoreGalilProofs     = "rf_crochemoregalil_proofs"
	TableSleatorTarjanFlowProofs   = "rf_sleatortarjanflow_proofs"
	TableIliopoulosRunsScans       = "rf_iliopoulosruns_scans"
	TableBrezinskiThielePlans      = "rf_brezinskithiele_plans"
	TableGasieniecGalilProofs      = "rf_gasieniecgalil_proofs"
	TableGoldbergBlockingProofs    = "rf_goldbergblocking_proofs"
	TableRadoszewskiRunsScans      = "rf_radoszewskiruns_scans"
	TableBrezinskiEpsilonPlans     = "rf_brezinskiepsilon_plans"
	TableKarpPrattProofs           = "rf_karppratt_proofs"
	TableCherkasskyBlockingProofs  = "rf_cherkasskyblocking_proofs"
	TableKubicaRunsScans           = "rf_kubicaruns_scans"
	TableGraggBulirschPlans        = "rf_graggbulirsch_plans"
	TableSimonAutomatonProofs      = "rf_simonautomaton_proofs"
	TableOrlinScalingProofs        = "rf_orlinscaling_proofs"
	TableFraenkelSquaresScans      = "rf_fraenkelsquares_scans"
	TableStoerNevillePlans         = "rf_stoerneville_plans"
	TableCrochemoreLecroqProofs    = "rf_crochemorelecroq_proofs"
	TableAhujaOrlinRadixProofs     = "rf_ahujaorlinradix_proofs"
	TableBannaiTandemScans         = "rf_bannaitandem_scans"
	TableLevinWenigerPlans         = "rf_levinweniger_plans"
	TableColussiHancartProofs       = "rf_colussihancart_proofs"
	TableGoldbergTarjanRadixProofs  = "rf_goldbergtarjanradix_proofs"
	TableMainLorentzSquaresScans    = "rf_mainlorentzsquares_scans"
	TableBrezinskiLevinPlans        = "rf_brezinskilevin_plans"
	TableReverseFactorProofs        = "rf_reversefactor_proofs"
	TableOrlinLinMinCostProofs      = "rf_orlinlinmincost_proofs"
	TableApostolicoPreparataScans   = "rf_apostolicopreparata_scans"
	TableFordSidiPlans              = "rf_fordsidi_plans"
	TableAllauzenRaffinotProofs     = "rf_allauzenraffinot_proofs"
	TableTardosMinCostProofs        = "rf_tardosmincost_proofs"
	TableStoyeGusfieldScans         = "rf_stoyegusfield_scans"
	TableBrezinskiThetaPlans        = "rf_brezinskitheta_plans"
	TableWuManberProofs             = "rf_wumanber_proofs"
	TableOutOfKilterProofs          = "rf_outofkilter_proofs"
	TableApostolicoBreslauerScans   = "rf_apostolicobreslauer_scans"
	TableOverholtProcessPlans       = "rf_overholtprocess_plans"
	TableCommentzWalterProofs       = "rf_commentzwalter_proofs"
	TableKleinCycleCancelingProofs  = "rf_kleincyclecanceling_proofs"
	TableCrochemoreRoutineScans     = "rf_crochemoreroutine_scans"
	TableLevinVTransPlans           = "rf_levinvtrans_plans"
	TableBaezaYatesGonnetProofs     = "rf_baezayatesgonnet_proofs"
	TableBarahonaTardosProofs       = "rf_barahonatardos_proofs"
	TableMainLorentzMaxScans        = "rf_mainlorentzmax_scans"
	TableDrummondLevinPlans         = "rf_drummondlevin_plans"
	TableMyersBitVectorProofs       = "rf_myersbitvector_proofs"
	TableWeintraubCycleProofs       = "rf_weintraubcycle_proofs"
	TableFraenkelSimpsonScans       = "rf_fraenkelsimpson_scans"
	TableHomeierJTransPlans         = "rf_homeierjtrans_plans"
)

// Migrations returns the ordered versioned schema migrations for RawXForge.
func Migrations() []store.Migration {
	return []store.Migration{
		{
			Version: 1,
			Name:    "v1_identity_organizations_and_memberships",
			Up: func(tx *store.Tx) error {
				if err := tx.CreateTable(store.TableSchema{
					Name: TableUsers,
					Columns: []store.ColumnDef{
						{Name: "email", Required: true, Unique: true, Index: true},
						{Name: "password_hash", Required: true},
						{Name: "record_json", Required: true},
					},
				}); err != nil {
					return err
				}
				if err := tx.CreateTable(store.TableSchema{
					Name: TableOrgs,
					Columns: []store.ColumnDef{
						{Name: "slug", Required: true, Unique: true, Index: true},
						{Name: "record_json", Required: true},
					},
				}); err != nil {
					return err
				}
				return tx.CreateTable(store.TableSchema{
					Name: TableMemberships,
					Columns: []store.ColumnDef{
						{Name: "org_id", Required: true, Index: true},
						{Name: "user_id", Required: true, Index: true},
						{Name: "role", Required: true, Index: true},
						{Name: "record_json", Required: true},
					},
				})
			},
			Down: func(tx *store.Tx) error {
				_ = tx.DropTable(TableMemberships)
				_ = tx.DropTable(TableOrgs)
				return tx.DropTable(TableUsers)
			},
		},
		{
			Version: 2,
			Name:    "v2_projects_services_environments_servers_and_vcs",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableProjects,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "slug", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableServices,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "project_id", Required: true, Index: true},
							{Name: "framework", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableEnvironments,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "project_id", Required: true, Index: true},
							{Name: "service_id", Required: true, Index: true},
							{Name: "server_id", Index: true},
							{Name: "domain", Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableProviders,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "provider_type", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableServers,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "state", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableRepos,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "repo_full_name", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWebhooks,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "repo_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableWebhooks, TableRepos, TableServers, TableProviders,
					TableEnvironments, TableServices, TableProjects,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 3,
			Name:    "v3_artifacts_releases_operations_secrets_tls_workers_backups",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableArtifacts,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "service_id", Required: true, Index: true},
							{Name: "manifest_digest", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableReleases,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "status", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableOperations,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Index: true},
							{Name: "state", Required: true, Index: true},
							{Name: "kind", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableOperationLogs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "operation_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableIdempotency,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "operation_id", Required: true, Index: true},
							{Name: "fingerprint", Required: true},
						},
					},
					{
						Name: TableSecrets,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "secret_key", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDomainsTLS,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "domain", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWorkers,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSchedules,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBackups,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableBackups, TableSchedules, TableWorkers, TableDomainsTLS,
					TableSecrets, TableIdempotency, TableOperationLogs,
					TableOperations, TableReleases, TableArtifacts,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 4,
			Name:    "v4_security_audit_and_commercial_billing",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableAuditEvents,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "actor_id", Required: true, Index: true},
							{Name: "action", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSubscriptions,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Unique: true, Index: true},
							{Name: "status", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBillingEvents,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "provider", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				_ = tx.DropTable(TableBillingEvents)
				_ = tx.DropTable(TableSubscriptions)
				return tx.DropTable(TableAuditEvents)
			},
		},
		{
			Version: 5,
			Name:    "v5_scoped_api_tokens_and_alert_webhooks",
			Up: func(tx *store.Tx) error {
				if err := tx.CreateTable(store.TableSchema{
					Name: TableAPITokens,
					Columns: []store.ColumnDef{
						{Name: "org_id", Required: true, Index: true},
						{Name: "user_id", Required: true, Index: true},
						{Name: "token_sha256", Required: true, Unique: true, Index: true},
						{Name: "record_json", Required: true},
					},
				}); err != nil {
					return err
				}
				return tx.CreateTable(store.TableSchema{
					Name: TableAlertWebhooks,
					Columns: []store.ColumnDef{
						{Name: "org_id", Required: true, Index: true},
						{Name: "record_json", Required: true},
					},
				})
			},
			Down: func(tx *store.Tx) error {
				_ = tx.DropTable(TableAlertWebhooks)
				return tx.DropTable(TableAPITokens)
			},
		},
		{
			Version: 6,
			Name:    "v6_backing_services_and_outbound_emails",
			Up: func(tx *store.Tx) error {
				if err := tx.CreateTable(store.TableSchema{
					Name: TableBackingServices,
					Columns: []store.ColumnDef{
						{Name: "org_id", Required: true, Index: true},
						{Name: "server_id", Required: true, Index: true},
						{Name: "engine", Required: true, Index: true},
						{Name: "record_json", Required: true},
					},
				}); err != nil {
					return err
				}
				return tx.CreateTable(store.TableSchema{
					Name: TableOutboundEmails,
					Columns: []store.ColumnDef{
						{Name: "org_id", Required: true, Index: true},
						{Name: "category", Required: true, Index: true},
						{Name: "record_json", Required: true},
					},
				})
			},
			Down: func(tx *store.Tx) error {
				_ = tx.DropTable(TableOutboundEmails)
				return tx.DropTable(TableBackingServices)
			},
		},
		{
			Version: 7,
			Name:    "v7_s3_backup_replication_targets",
			Up: func(tx *store.Tx) error {
				return tx.CreateTable(store.TableSchema{
					Name: TableS3Targets,
					Columns: []store.ColumnDef{
						{Name: "org_id", Required: true, Unique: true, Index: true},
						{Name: "provider", Required: true, Index: true},
						{Name: "record_json", Required: true},
					},
				})
			},
			Down: func(tx *store.Tx) error {
				return tx.DropTable(TableS3Targets)
			},
		},
		{
			Version: 8,
			Name:    "v8_passkeys_edge_shield_l4_tasks_and_probes",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TablePasskeys,
						Columns: []store.ColumnDef{
							{Name: "credential_id", Required: true, Unique: true, Index: true},
							{Name: "user_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableEdgePolicies,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableL4Routes,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "server_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableReleaseTasks,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "status", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableUptimeProbes,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMetricsTokens,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "token_sha256", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableMetricsTokens,
					TableUptimeProbes,
					TableReleaseTasks,
					TableL4Routes,
					TableEdgePolicies,
					TablePasskeys,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 9,
			Name:    "v9_sso_configs_release_attestations_status_pages_and_retention",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableSSOConfigs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "org_slug", Required: true, Index: true},
							{Name: "slug", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableReleaseAttestations,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "artifact_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableStatusPages,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Unique: true, Index: true},
							{Name: "org_slug", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableRetentionPolicies,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableRetentionPolicies,
					TableStatusPages,
					TableReleaseAttestations,
					TableSSOConfigs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 10,
			Name:    "v10_canary_policies_secret_rotations_edge_cache_and_audit_chain",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableCanaryPolicies,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSecretRotationPolicies,
						Columns: []store.ColumnDef{
							{Name: "secret_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableEdgeCachePolicies,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAuditChain,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "event_id", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAuditCheckpoints,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableAuditCheckpoints,
					TableAuditChain,
					TableEdgeCachePolicies,
					TableSecretRotationPolicies,
					TableCanaryPolicies,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 11,
			Name:    "v11_feature_flags_guardrails_approvals_and_anomalies",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableFeatureFlags,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "flag_key", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGuardrailPolicies,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableApprovalRequests,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "status", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableTelemetryAnomalies,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "scope_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableTelemetryAnomalies,
					TableApprovalRequests,
					TableGuardrailPolicies,
					TableFeatureFlags,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 12,
			Name:    "v12_shadow_mirrors_workload_cron_mesh_identities_and_finops",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableShadowMirrors,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWorkloadCronJobs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMeshIdentities,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "spiffe_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFinOpsBudgets,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableFinOpsBudgets,
					TableMeshIdentities,
					TableWorkloadCronJobs,
					TableShadowMirrors,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 13,
			Name:    "v13_edge_waf_resilience_schema_migrations_and_jit_grants",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableEdgeWAFPolicies,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableResiliencePolicies,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSchemaMigrations,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "version", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableJITGrants,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "subject_user_id", Required: true, Index: true},
							{Name: "status", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableJITGrants,
					TableSchemaMigrations,
					TableResiliencePolicies,
					TableEdgeWAFPolicies,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 14,
			Name:    "v14_w3c_traces_wasm_plugins_drift_reconcile_and_pqc_attestations",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableTracePolicies,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWasmPlugins,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDriftReconciliations,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "status", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePQCAttestations,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "release_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TablePQCAttestations,
					TableDriftReconciliations,
					TableWasmPlugins,
					TableTracePolicies,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 15,
			Name:    "v15_raft_quorum_chaos_gamedays_egress_firewall_and_flamegraphs",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableRaftClusters,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableChaosGameDays,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableEgressPolicies,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableProfileSnapshots,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableProfileSnapshots,
					TableEgressPolicies,
					TableChaosGameDays,
					TableRaftClusters,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 16,
			Name:    "v16_geodns_enclave_attestations_cdc_streams_and_autoscalers",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableGeoDNSPolicies,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableEnclaveAttestations,
						Columns: []store.ColumnDef{
							{Name: "server_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCDCStreams,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAutoscalerPolicies,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableAutoscalerPolicies,
					TableCDCStreams,
					TableEnclaveAttestations,
					TableGeoDNSPolicies,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 17,
			Name:    "v17_privacy_redaction_admission_gatekeeper_crdt_meshes_and_sandboxes",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TablePrivacyPipelines,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAdmissionPolicies,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCRDTMeshes,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSandboxProfiles,
						Columns: []store.ColumnDef{
							{Name: "server_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSandboxProfiles,
					TableCRDTMeshes,
					TableAdmissionPolicies,
					TablePrivacyPipelines,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 18,
			Name:    "v18_zkp_solvency_audits_bft_ceremonies_workflow_sagas_and_olap_lakehouses",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableZKPAudits,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableThresholdCeremonies,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWorkflowSagas,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableOLAPLakehouses,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableOLAPLakehouses,
					TableWorkflowSagas,
					TableThresholdCeremonies,
					TableZKPAudits,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 19,
			Name:    "v19_fhe_blind_ledgers_wasm_components_causal_incidents_and_dual_control",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableFHEBlindLedgers,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWasmComponents,
						Columns: []store.ColumnDef{
							{Name: "env_id", Required: true, Unique: true, Index: true},
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCausalIncidents,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDualControlQuorums,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableDualControlQuorums,
					TableCausalIncidents,
					TableWasmComponents,
					TableFHEBlindLedgers,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 20,
			Name:    "v20_erasure_vaults_buchi_safety_checks_pir_screenings_and_spot_auctions",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableErasureVaults,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "vault_id", Required: true, Unique: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBuchiSafetyChecks,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePIRScreenings,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSpotAuctions,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSpotAuctions,
					TablePIRScreenings,
					TableBuchiSafetyChecks,
					TableErasureVaults,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 21,
			Name:    "v21_transparency_gossip_psi_cohort_sql_digital_twin_and_reproducible_builds",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableTransparencyGossipAudits,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePSICohortAnalytics,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDigitalTwinRuns,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableReproducibilityReceipts,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableReproducibilityReceipts,
					TableDigitalTwinRuns,
					TablePSICohortAnalytics,
					TableTransparencyGossipAudits,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 22,
			Name:    "v22_smt_firewall_iam_oram_vault_wasserstein_canary_and_petri_runbooks",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableSMTReachabilityProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableORAMSecretReceipts,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWassersteinCanaryGates,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePetriRunbookCerts,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "project_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TablePetriRunbookCerts,
					TableWassersteinCanaryGates,
					TableORAMSecretReceipts,
					TableSMTReachabilityProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 23,
			Name:    "v23_absinterp_guardrails_garbled_sla_auctions_sketch_ddos_and_datalog_authz",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableAbsInterpGuardrailProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGarbledSLAAuctions,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSketchDDoSTelemetry,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDatalogAuthzProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableDatalogAuthzProofs,
					TableSketchDDoSTelemetry,
					TableGarbledSLAAuctions,
					TableAbsInterpGuardrailProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 24,
			Name:    "v24_egraph_routing_timedauto_leases_tda_homology_and_session_fidelity",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableEGraphRoutingPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableTimedAutoLeaseCerts,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "project_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableTDAPhaseAnomalies,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSessionProtocolChecks,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSessionProtocolChecks,
					TableTDAPhaseAnomalies,
					TableTimedAutoLeaseCerts,
					TableEGraphRoutingPlans,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 25,
			Name:    "v25_netkat_packet_ddl_hybrid_matrixprofile_stomp_and_seplogic_frames",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableKATPacketProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDDLHybridProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMatrixProfileDiscords,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSepLogicFrameProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSepLogicFrameProofs,
					TableMatrixProfileDiscords,
					TableDDLHybridProofs,
					TableKATPacketProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 26,
			Name:    "v26_cic_dependent_kernel_cbf_qp_koopman_edmd_and_relyguarantee",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableCICDependentProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCBFSafetyFilters,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKoopmanForecasts,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableRelyGuaranteeProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableRelyGuaranteeProofs,
					TableKoopmanForecasts,
					TableCBFSafetyFilters,
					TableCICDependentProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 27,
			Name:    "v27_hott_pushout_rhmpc_horizon_waveletrg_cascade_and_choreography",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableHoTTPushoutProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableRHMPCPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWaveletRGScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableChoreographyProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableChoreographyProofs,
					TableWaveletRGScans,
					TableRHMPCPlans,
					TableHoTTPushoutProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 28,
			Name:    "v28_linearlogic_hinfinity_sheaf_and_hyperprop",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableLinearLogicProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableHInfinitySyntheses,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSheafCohomologyProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableHyperPropProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableHyperPropProofs,
					TableSheafCohomologyProofs,
					TableHInfinitySyntheses,
					TableLinearLogicProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 29,
			Name:    "v29_relalg_hjireach_roughpath_and_vcgmech",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableRelAlgProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableHJIReachProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "env_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableRoughPathScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableVCGMechClearings,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableVCGMechClearings,
					TableRoughPathScans,
					TableHJIReachProofs,
					TableRelAlgProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 30,
			Name:    "v30_byzquorum_dpor_conformal_and_farkasdual",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableByzQuorumProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDPORConcurrencyProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableConformalSLAScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFarkasDualProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableFarkasDualProofs,
					TableConformalSLAScans,
					TableDPORConcurrencyProofs,
					TableByzQuorumProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 31,
			Name:    "v31_ramadge_sosprog_eprocess_and_corecoalition",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableRamadgeSupervisorProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSOSBarrierProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableEProcessMartingales,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCoreCoalitionAllocations,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableCoreCoalitionAllocations,
					TableEProcessMartingales,
					TableSOSBarrierProofs,
					TableRamadgeSupervisorProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 32,
			Name:    "v32_prismmdp_stlrobust_hawkesproc_and_galeshapley",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TablePRISMMDPProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSTLRobustScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableHawkesCascadeScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGaleShapleyMatches,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGaleShapleyMatches,
					TableHawkesCascadeScans,
					TableSTLRobustScans,
					TablePRISMMDPProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 33,
			Name:    "v33_meanfield_sncbounds_beliefprop_and_cvares",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableMeanFieldProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSNCBoundsProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBeliefPropScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCVaRCapacityPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableCVaRCapacityPlans,
					TableBeliefPropScans,
					TableSNCBoundsProofs,
					TableMeanFieldProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 34,
			Name:    "v34_zonotope_pomdp_wassersteindro_and_submodular",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableZonotopeProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePOMDPCanaryPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWassersteinDROPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSubmodularPlacements,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSubmodularPlacements,
					TableWassersteinDROPlans,
					TablePOMDPCanaryPlans,
					TableZonotopeProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 35,
			Name:    "v35_maxplus_cmdp_cegar_and_mirrorprox",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableMaxPlusProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCMDPPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCEGARProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMirrorProxPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableMirrorProxPlans,
					TableCEGARProofs,
					TableCMDPPlans,
					TableMaxPlusProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 36,
			Name:    "v36_driftpenalty_paritygame_cfrregret_and_sdfdataflow",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableDriftPenaltyPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableParityGameProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCFRRegretProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSDFDataflowPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSDFDataflowPlans,
					TableCFRRegretProofs,
					TableParityGameProofs,
					TableDriftPenaltyPlans,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 37,
			Name:    "v37_meanpayoff_intervalode_blackwell_and_convexhull",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableMeanPayoffProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableIntervalODEProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBlackwellPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableConvexHullScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableConvexHullScans,
					TableBlackwellPlans,
					TableIntervalODEProofs,
					TableMeanPayoffProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 38,
			Name:    "v38_dantzigwolfe_aumanncep_kellycriterion_and_sinkhornbary",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableDantzigWolfePlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAumannCEPProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKellyCriterionPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSinkhornBaryScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSinkhornBaryScans,
					TableKellyCriterionPlans,
					TableAumannCEPProofs,
					TableDantzigWolfePlans,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 39,
			Name:    "v39_branchbound_pontryagin_steinvariational_and_viterbihmm",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableBranchBoundPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePontryaginProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSteinVariationalPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableViterbiHMMScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableViterbiHMMScans,
					TableSteinVariationalPlans,
					TablePontryaginProofs,
					TableBranchBoundPlans,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 40,
			Name:    "v40_gittinsindex_birkhoffvon_waldsequential_and_kalmanukf",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableGittinsIndexSchedules,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBirkhoffVonProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWaldSequentialGates,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKalmanUKFPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableKalmanUKFPlans,
					TableWaldSequentialGates,
					TableBirkhoffVonProofs,
					TableGittinsIndexSchedules,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 41,
			Name:    "v41_hungarian_lagrangiandual_isotonicreg_and_thompsonsamp",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableHungarianPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLagrangianDualProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableIsotonicRegScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableThompsonSampPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableThompsonSampPlans,
					TableIsotonicRegScans,
					TableLagrangianDualProofs,
					TableHungarianPlans,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 42,
			Name:    "v42_admmconvex_edmondskarp_bendersdecomp_and_dualaveraging",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableADMMConvexPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableEdmondsKarpProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBendersDecompPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDualAveragingPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableDualAveragingPlans,
					TableBendersDecompPlans,
					TableEdmondsKarpProofs,
					TableADMMConvexPlans,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 43,
			Name:    "v43_bellmanford_tarjanscc_ellipsoid_and_kaczmarz",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableBellmanFordProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableTarjanSCCProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableEllipsoidProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKaczmarzScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableKaczmarzScans,
					TableEllipsoidProofs,
					TableTarjanSCCProofs,
					TableBellmanFordProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 44,
			Name:    "v44_floydwarshall_boruvka_sinkhornknopp_and_gomorycut",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableFloydWarshallProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBoruvkaProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSinkhornKnoppPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGomoryCutPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGomoryCutPlans,
					TableSinkhornKnoppPlans,
					TableBoruvkaProofs,
					TableFloydWarshallProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 45,
			Name:    "v45_astar_kruskal_conjugategrad_and_karmarkar",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableAStarProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKruskalProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableConjugateGradScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKarmarkarPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableKarmarkarPlans,
					TableConjugateGradScans,
					TableKruskalProofs,
					TableAStarProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 46,
			Name:    "v46_dijkstra_prim_gmres_and_proximalgrad",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableDijkstraProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePrimProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGMRESScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableProximalGradPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableProximalGradPlans,
					TableGMRESScans,
					TablePrimProofs,
					TableDijkstraProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 47,
			Name:    "v47_simplex_pagerank_qrhouseholder_and_neldermead",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableSimplexProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePageRankProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableQRHouseholderScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableNelderMeadPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableNelderMeadPlans,
					TableQRHouseholderScans,
					TablePageRankProofs,
					TableSimplexProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 48,
			Name:    "v48_cholesky_fordfulkerson_levinson_and_subgradient",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableCholeskyProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFordFulkersonProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLevinsonScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSubgradientPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSubgradientPlans,
					TableLevinsonScans,
					TableFordFulkersonProofs,
					TableCholeskyProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 49,
			Name:    "v49_edmondsblossom_johnsonsapsp_minres_and_brent",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableEdmondsBlossomProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableJohnsonsAPSPProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMINRESScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBrentPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableBrentPlans,
					TableMINRESScans,
					TableJohnsonsAPSPProofs,
					TableEdmondsBlossomProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 50,
			Name:    "v50_kuhnmunkres_grahamscan_conjugateresidual_and_frankwolfelp",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableKuhnMunkresProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGrahamScanProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableConjugateResidualScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFrankWolfeLPPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableFrankWolfeLPPlans,
					TableConjugateResidualScans,
					TableGrahamScanProofs,
					TableKuhnMunkresProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 51,
			Name:    "v51_tarjanbridge_kargermincut_symmlq_and_goldensection",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableTarjanBridgeProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKargerMinCutProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSYMMLQScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGoldenSectionPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGoldenSectionPlans,
					TableSYMMLQScans,
					TableKargerMinCutProofs,
					TableTarjanBridgeProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 52,
			Name:    "v52_kosarajuscc_jarvismarch_tfqmr_and_shubertpiyavskii",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableKosarajuSCCProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableJarvisMarchProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableTFQMRScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableShubertPiyavskiiPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableShubertPiyavskiiPlans,
					TableTFQMRScans,
					TableJarvisMarchProofs,
					TableKosarajuSCCProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 53,
			Name:    "v53_edmondsbranching_monotonechain_cgs_and_mullerroot",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableEdmondsBranchingProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMonotoneChainProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCGSScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMullerRootPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableMullerRootPlans,
					TableCGSScans,
					TableMonotoneChainProofs,
					TableEdmondsBranchingProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 54,
			Name:    "v54_gabowscc_chanhull_qmr_and_halleyroot",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableGabowSCCProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableChanHullProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableQMRScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableHalleyRootPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableHalleyRootPlans,
					TableQMRScans,
					TableChanHullProofs,
					TableGabowSCCProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 55,
			Name:    "v55_tarjanlca_kirkpatrickseidel_idrs_and_ridderroot",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableTarjanLCAProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKirkpatrickSeidelProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableIDRSScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableRidderRootPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableRidderRootPlans,
					TableIDRSScans,
					TableKirkpatrickSeidelProofs,
					TableTarjanLCAProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 56,
			Name:    "v56_biconnected_quickhull_bicg_and_dekkerroot",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableBiconnectedProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableQuickhullProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBiCGScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDekkerRootPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableDekkerRootPlans,
					TableBiCGScans,
					TableQuickhullProofs,
					TableBiconnectedProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 57,
			Name:    "v57_eulerian_spfa_lsqr_and_steffensen",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableEulerianProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSPFAProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLSQRScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSteffensenPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSteffensenPlans,
					TableLSQRScans,
					TableSPFAProofs,
					TableEulerianProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 58,
			Name:    "v58_floydcycle_dialshortest_lsmr_and_illinoisroot",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableFloydCycleProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDialShortestProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLSMRScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableIllinoisRootPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableIllinoisRootPlans,
					TableLSMRScans,
					TableDialShortestProofs,
					TableFloydCycleProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 59,
			Name:    "v59_ahocorasick_splaytree_gcr_and_aitken",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableAhoCorasickProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSplayTreeProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGCRScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAitkenPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableAitkenPlans,
					TableGCRScans,
					TableSplayTreeProofs,
					TableAhoCorasickProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 60,
			Name:    "v60_kmp_treap_boyermoore_and_romberg",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableKMPProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableTreapProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBoyerMooreScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableRombergPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableRombergPlans,
					TableBoyerMooreScans,
					TableTreapProofs,
					TableKMPProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 61,
			Name:    "v61_rabinkarp_skiplist_zalgorithm_and_simpsonquad",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableRabinKarpProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSkipListProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableZAlgorithmScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSimpsonQuadPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSimpsonQuadPlans,
					TableZAlgorithmScans,
					TableSkipListProofs,
					TableRabinKarpProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 62,
			Name:    "v62_horspool_avltree_suffixautomaton_and_gausskronrod",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableHorspoolProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAVLTreeProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSuffixAutomatonScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGaussKronrodPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGaussKronrodPlans,
					TableSuffixAutomatonScans,
					TableAVLTreeProofs,
					TableHorspoolProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 63,
			Name:    "v63_sundaysearch_redblack_twoway_and_clenshawcurtis",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableSundaySearchProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableRedBlackProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableTwoWayScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableClenshawCurtisPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableClenshawCurtisPlans,
					TableTwoWayScans,
					TableRedBlackProofs,
					TableSundaySearchProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 64,
			Name:    "v64_shiftor_patriciatrie_bplustree_and_tanhsinh",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableShiftOrProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePatriciaTrieProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBPlusTreeScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableTanhSinhPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableTanhSinhPlans,
					TableBPlusTreeScans,
					TablePatriciaTrieProofs,
					TableShiftOrProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 65,
			Name:    "v65_bndm_aatree_kasai_and_gausslobatto",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableBNDMProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAATreeProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKasaiScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGaussLobattoPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGaussLobattoPlans,
					TableKasaiScans,
					TableAATreeProofs,
					TableBNDMProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 66,
			Name:    "v66_galilseiferas_scapegoattree_ukkonenlcp_and_gaussradau",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableGalilSeiferasProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableScapegoatTreeProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableUkkonenLCPScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGaussRadauPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGaussRadauPlans,
					TableUkkonenLCPScans,
					TableScapegoatTreeProofs,
					TableGalilSeiferasProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 67,
			Name:    "v67_apostolico_wbtree_dc3skew_and_filonquad",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableApostolicoProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWBTreeProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDC3SkewScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFilonQuadPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableFilonQuadPlans,
					TableDC3SkewScans,
					TableWBTreeProofs,
					TableApostolicoProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 68,
			Name:    "v68_colussi_linkcuttree_larssonsadakane_and_gausslaguerre",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableColussiProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLinkCutProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLarssonSadakaneScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGaussLaguerrePlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGaussLaguerrePlans,
					TableLarssonSadakaneScans,
					TableLinkCutProofs,
					TableColussiProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 69,
			Name:    "v69_crochemoreperrin_eulertourtree_manbermyers_and_gausshermite",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableCrochemorePerrinProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableEulerTourProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableManberMyersScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGaussHermitePlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGaussHermitePlans,
					TableManberMyersScans,
					TableEulerTourProofs,
					TableCrochemorePerrinProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 70,
			Name:    "v70_simonstrings_heavyedgepath_karkkainensanders_and_gaussjacobi",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableSimonProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableHeavyEdgeProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKarkkainenSandersScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGaussJacobiPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGaussJacobiPlans,
					TableKarkkainenSandersScans,
					TableHeavyEdgeProofs,
					TableSimonProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 71,
			Name:    "v71_galilgiancarlo_tarjanvishkin_inducedsa_and_gausschebyshev",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableGalilGiancarloProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableTarjanVishkinProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableInducedSAScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGaussChebyshevPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGaussChebyshevPlans,
					TableInducedSAScans,
					TableTarjanVishkinProofs,
					TableGalilGiancarloProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 72,
			Name:    "v72_turbobm_nagamochi_duval_and_fejer",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableTurboBMProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableNagamochiProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDuvalScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFejerPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableFejerPlans,
					TableDuvalScans,
					TableNagamochiProofs,
					TableTurboBMProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 73,
			Name:    "v73_raita_haoorlin_mainlorentz_newtoncotes_and_barycentric_500th",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableRaitaProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableHaoOrlinProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMainLorentzScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableNewtonCotesPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBarycentricPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableBarycentricPlans,
					TableNewtonCotesPlans,
					TableMainLorentzScans,
					TableHaoOrlinProofs,
					TableRaitaProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 74,
			Name:    "v74_smithsearch_kargerstein_crochemore_and_remez_504th",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableSmithSearchProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKargerSteinProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCrochemoreRepScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableRemezPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableRemezPlans,
					TableCrochemoreRepScans,
					TableKargerSteinProofs,
					TableSmithSearchProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 75,
			Name:    "v75_berryravindran_gusfield_kolpakovkucherov_and_floaterhormann_508th",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableBerryRavindranProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGusfieldProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKolpakovKucherovScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFloaterHormannPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableFloaterHormannPlans,
					TableKolpakovKucherovScans,
					TableGusfieldProofs,
					TableBerryRavindranProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 76,
			Name:    "v76_zhutakaoka_goldbergtarjan_bannai_and_aaa_512th",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableZhuTakaokaProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGoldbergTarjanProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBannaiScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAAAPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableAAAPlans,
					TableBannaiScans,
					TableGoldbergTarjanProofs,
					TableZhuTakaokaProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 77,
			Name:    "wave73_fjs_nagamochiibaraki_booth_and_thiele",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableFJSProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableNagamochiIbarakiProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBoothScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableThielePlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableThielePlans,
					TableBoothScans,
					TableNagamochiIbarakiProofs,
					TableFJSProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 78,
			Name:    "wave74_reversecolussi_matula_shiloachvishkin_and_bulirschstoer",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableReverseColussiProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMatulaProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableShiloachVishkinScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBulirschStoerPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableBulirschStoerPlans,
					TableShiloachVishkinScans,
					TableMatulaProofs,
					TableReverseColussiProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 79,
			Name:    "wave75_tunedbm_gabowmincut_jeuring_and_wynnepsilon",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableTunedBMProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGabowMinCutProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableJeuringScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWynnEpsilonPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableWynnEpsilonPlans,
					TableJeuringScans,
					TableGabowMinCutProofs,
					TableTunedBMProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 80,
			Name:    "wave76_apostolicogiancarlo_padbergrao_karpmillerrosenberg_and_levinu",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableApostolicoGiancarloProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePadbergRaoProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKMRScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLevinUPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableLevinUPlans,
					TableKMRScans,
					TablePadbergRaoProofs,
					TableApostolicoGiancarloProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 81,
			Name:    "wave77_breslauercolussimignosi_goldbergrao_gusfieldtandem_and_weniger",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableBCMProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGoldbergRaoProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGusfieldTandemScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWenigerPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableWenigerPlans,
					TableGusfieldTandemScans,
					TableGoldbergRaoProofs,
					TableBCMProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 82,
			Name:    "wave78_colussigalil_cherkasskygoldberg_smythrun_and_borwein",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableColussiGalilProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCherkasskyGoldbergProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSmythRunScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBorweinPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableBorweinPlans,
					TableSmythRunScans,
					TableCherkasskyGoldbergProofs,
					TableColussiGalilProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 83,
			Name:    "wave79_crochemoreriposta_orlinmaxflow_franeksmyth_and_homeier_540th_milestone",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableCrochemoreRipostaProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableOrlinMaxFlowProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFranekSmythScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableHomeierPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableHomeierPlans,
					TableFranekSmythScans,
					TableOrlinMaxFlowProofs,
					TableCrochemoreRipostaProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 84,
			Name:    "wave80_twoalphabet_kingrao_deolindalyndon_sidiw",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableTwoAlphabetProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKingRaoProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDeolindaLyndonScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSidiWPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSidiWPlans,
					TableDeolindaLyndonScans,
					TableKingRaoProofs,
					TableTwoAlphabetProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 85,
			Name:    "wave81_crochemorerytter_preflowpush_bannaistirling_levinutransform",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableCrochemoreRytterProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TablePreflowPushProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBannaiStirlingScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLevinUTransformPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableLevinUTransformPlans,
					TableBannaiStirlingScans,
					TablePreflowPushProofs,
					TableCrochemoreRytterProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 86,
			Name:    "wave82_galilamir_mkmflow550_kolpakovruns_brezinshanks",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableGalilAmirProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMKMFlowProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKolpakovRunsScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBrezinShanksPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableBrezinShanksPlans,
					TableKolpakovRunsScans,
					TableMKMFlowProofs,
					TableGalilAmirProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 87,
			Name:    "wave83_vishkinwitness_karzanovflow_mainlorentzruns_lubkinw",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableVishkinWitnessProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKarzanovFlowProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMainLorentzRunsScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLubkinWPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableLubkinWPlans,
					TableMainLorentzRunsScans,
					TableKarzanovFlowProofs,
					TableVishkinWitnessProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 88,
			Name:    "wave84_coleduel_cheriyanflow_crochemoreiliopoulos_wynnrho_560th",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableColeDuelProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCheriyanFlowProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCrochemoreIliopoulosScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWynnRhoPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableWynnRhoPlans,
					TableCrochemoreIliopoulosScans,
					TableCheriyanFlowProofs,
					TableColeDuelProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 89,
			Name:    "wave85_breslauerduel_ahujaorlinflow_bannaikubica_levinutrans",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableBreslauerDuelProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAhujaOrlinFlowProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBannaiKubicaScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLevinUTransPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableLevinUTransPlans,
					TableBannaiKubicaScans,
					TableAhujaOrlinFlowProofs,
					TableBreslauerDuelProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 90,
			Name:    "wave86_galilpark_gabowscaling_badkobehruns_sididtrans",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableGalilParkProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGabowScalingProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBadkobehRunsScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSidiDTransPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableSidiDTransPlans,
					TableBadkobehRunsScans,
					TableGabowScalingProofs,
					TableGalilParkProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 91,
			Name:    "wave87_crochemoregalil_sleatortarjanflow_iliopoulosruns_brezinskithiele",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableCrochemoreGalilProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableSleatorTarjanFlowProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableIliopoulosRunsScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBrezinskiThielePlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableBrezinskiThielePlans,
					TableIliopoulosRunsScans,
					TableSleatorTarjanFlowProofs,
					TableCrochemoreGalilProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 92,
			Name:    "wave88_gasieniecgalil_goldbergblocking_radoszewskiruns_brezinskiepsilon",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableGasieniecGalilProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGoldbergBlockingProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableRadoszewskiRunsScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBrezinskiEpsilonPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableBrezinskiEpsilonPlans,
					TableRadoszewskiRunsScans,
					TableGoldbergBlockingProofs,
					TableGasieniecGalilProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 93,
			Name:    "wave89_karppratt_cherkasskyblocking_kubicaruns_graggbulirsch",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableKarpPrattProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCherkasskyBlockingProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKubicaRunsScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGraggBulirschPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableGraggBulirschPlans,
					TableKubicaRunsScans,
					TableCherkasskyBlockingProofs,
					TableKarpPrattProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 94,
			Name:    "wave90_simonautomaton_orlinscaling_fraenkelsquares_stoerneville",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableSimonAutomatonProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableOrlinScalingProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFraenkelSquaresScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableStoerNevillePlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableStoerNevillePlans,
					TableFraenkelSquaresScans,
					TableOrlinScalingProofs,
					TableSimonAutomatonProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 95,
			Name:    "wave91_crochemorelecroq_ahujaorlinradix_bannaitandem_levinweniger",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableCrochemoreLecroqProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableAhujaOrlinRadixProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBannaiTandemScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLevinWenigerPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableLevinWenigerPlans,
					TableBannaiTandemScans,
					TableAhujaOrlinRadixProofs,
					TableCrochemoreLecroqProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 96,
			Name:    "wave92_colussihancart_goldbergtarjanradix_mainlorentzsquares_brezinskilevin",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableColussiHancartProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableGoldbergTarjanRadixProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMainLorentzSquaresScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBrezinskiLevinPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableBrezinskiLevinPlans,
					TableMainLorentzSquaresScans,
					TableGoldbergTarjanRadixProofs,
					TableColussiHancartProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 97,
			Name:    "wave93_reversefactor_orlinlinmincost_apostolicopreparata_fordsidi",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableReverseFactorProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableOrlinLinMinCostProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableApostolicoPreparataScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFordSidiPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableFordSidiPlans,
					TableApostolicoPreparataScans,
					TableOrlinLinMinCostProofs,
					TableReverseFactorProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 98,
			Name:    "wave94_allauzenraffinot_tardosmincost_stoyegusfield_brezinskitheta_600th_milestone",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableAllauzenRaffinotProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableTardosMinCostProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableStoyeGusfieldScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBrezinskiThetaPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableBrezinskiThetaPlans,
					TableStoyeGusfieldScans,
					TableTardosMinCostProofs,
					TableAllauzenRaffinotProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 99,
			Name:    "wave95_wumanber_outofkilter_apostolicobreslauer_overholtprocess",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableWuManberProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableOutOfKilterProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableApostolicoBreslauerScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableOverholtProcessPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableOverholtProcessPlans,
					TableApostolicoBreslauerScans,
					TableOutOfKilterProofs,
					TableWuManberProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 100,
			Name:    "wave96_schema_v100_milestone_commentzwalter_kleincycle_crochemoreroutine_levinvtrans",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableCommentzWalterProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableKleinCycleCancelingProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableCrochemoreRoutineScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableLevinVTransPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableLevinVTransPlans,
					TableCrochemoreRoutineScans,
					TableKleinCycleCancelingProofs,
					TableCommentzWalterProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 101,
			Name:    "wave97_schema_v101_baezayatesgonnet_barahonatardos_mainlorentzmax_drummondlevin",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableBaezaYatesGonnetProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableBarahonaTardosProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableMainLorentzMaxScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableDrummondLevinPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableDrummondLevinPlans,
					TableMainLorentzMaxScans,
					TableBarahonaTardosProofs,
					TableBaezaYatesGonnetProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
		{
			Version: 102,
			Name:    "wave98_schema_v102_myersbitvector_weintraubcyclecanceling_fraenkelsimpson_homeierjtrans",
			Up: func(tx *store.Tx) error {
				for _, schema := range []store.TableSchema{
					{
						Name: TableMyersBitVectorProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableWeintraubCycleProofs,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "server_id", Required: false, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableFraenkelSimpsonScans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
					{
						Name: TableHomeierJTransPlans,
						Columns: []store.ColumnDef{
							{Name: "org_id", Required: true, Index: true},
							{Name: "verdict", Required: true, Index: true},
							{Name: "record_json", Required: true},
						},
					},
				} {
					if err := tx.CreateTable(schema); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *store.Tx) error {
				for _, t := range []string{
					TableHomeierJTransPlans,
					TableFraenkelSimpsonScans,
					TableWeintraubCycleProofs,
					TableMyersBitVectorProofs,
				} {
					_ = tx.DropTable(t)
				}
				return nil
			},
		},
	}
}
