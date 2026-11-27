// Command rawxforge is the management control plane and operator CLI for RawXForge
// (FIRST PRINCIPLE LAB, LLC).
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/boundary"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	sub := os.Args[1]
	args := os.Args[2:]

	switch sub {
	case "serve":
		runServe(args)
	case "bootstrap-admin":
		runBootstrapAdmin(args)
	case "doctor":
		runDoctor(args)
	case "verify-boundaries":
		runVerifyBoundaries(args)
	case "mint-agent-token":
		runMintAgentToken(args)
	case "reconcile":
		runReconcile(args)
	case "export":
		runExport(args)
	case "qualify":
		runQualify(args)
	case "build-agent":
		runBuildAgent(args)
	case "bootstrap-kit":
		runBootstrapKit(args)
	case "pilot-kit":
		runPilotKit(args)
	case "pilot-preflight":
		runPilotPreflight(args)
	case "ssh-provision":
		runSSHProvision(args)
	case "token-mint":
		runTokenMint(args)
	case "deploy":
		runRemoteDeploy(args)
	case "rollback":
		runRemoteRollback(args)
	case "logs":
		runRemoteLogs(args)
	case "backup":
		runRemoteBackup(args)
	case "restore":
		runRemoteRestore(args)
	case "env-set":
		runRemoteEnvSet(args)
	case "restart":
		runRemoteRestart(args)
	case "app-logs":
		runRemoteAppLogs(args)
	case "canary":
		runRemoteCanary(args)
	case "snapshot":
		runControlPlaneSnapshot(args)
	case "snapshot-rewrap":
		runControlPlaneSnapshotRewrap(args)
	case "snapshot-restore":
		runControlPlaneSnapshotRestore(args)
	case "self-host-kit":
		runSelfHostKit(args)
	case "backing-create":
		runRemoteBackingCreate(args)
	case "backing-snapshot":
		runRemoteBackingSnapshot(args)
	case "backing-rotate":
		runRemoteBackingRotate(args)
	case "cluster-pool":
		runRemoteClusterPool(args)
	case "cluster-probe":
		runRemoteClusterProbe(args)
	case "smtp-config":
		runRemoteSMTPConfig(args)
	case "smtp-test":
		runRemoteSMTPTest(args)
	case "billing-gateway":
		runRemoteBillingGateway(args)
	case "acme-issue":
		runRemoteACMEIssue(args)
	case "acme-renew-due":
		runRemoteACMERenewDue(args)
	case "s3-config":
		runRemoteS3Config(args)
	case "s3-replicate":
		runRemoteS3Replicate(args)
	case "preview-policy":
		runRemotePreviewPolicy(args)
	case "provider-connect":
		runRemoteProviderConnect(args)
	case "server-provision":
		runRemoteServerProvision(args)
	case "edge-shield":
		runRemoteEdgeShield(args)
	case "l4-route-add":
		runRemoteL4RouteAdd(args)
	case "run-task":
		runRemoteRunTask(args)
	case "probe-add":
		runRemoteProbeAdd(args)
	case "probe-run":
		runRemoteProbeRun(args)
	case "metrics-token-mint":
		runRemoteMetricsTokenMint(args)
	case "sso-config":
		runRemoteSSOConfig(args)
	case "sbom-export":
		runRemoteSBOMExport(args)
	case "maintenance":
		runRemoteMaintenance(args)
	case "status-page":
		runRemoteStatusPage(args)
	case "retention-config":
		runRemoteRetentionConfig(args)
	case "retention-run":
		runRemoteRetentionRun(args)
	case "canary-policy":
		runRemoteCanaryPolicy(args)
	case "canary-evaluate":
		runRemoteCanaryEvaluate(args)
	case "secret-rotate":
		runRemoteSecretRotate(args)
	case "edge-cache":
		runRemoteEdgeCache(args)
	case "cache-purge":
		runRemoteCachePurge(args)
	case "compliance-export":
		runRemoteComplianceExport(args)
	case "flag-set":
		runRemoteFlagSet(args)
	case "flag-eval":
		runRemoteFlagEval(args)
	case "guardrail-policy":
		runRemoteGuardrailPolicy(args)
	case "approval-decide":
		runRemoteApprovalDecide(args)
	case "server-drain":
		runRemoteServerDrain(args)
	case "server-uncordon":
		runRemoteServerUncordon(args)
	case "server-detach-preview":
		runRemoteServerDetachPreview(args)
	case "server-detach":
		runRemoteServerDetach(args)
	case "anomaly-scan":
		runRemoteAnomalyScan(args)
	case "shadow-mirror":
		runRemoteShadowMirror(args)
	case "cron-add":
		runRemoteCronAdd(args)
	case "cron-run":
		runRemoteCronRun(args)
	case "mesh-cert-issue":
		runRemoteMeshCertIssue(args)
	case "finops-budget":
		runRemoteFinOpsBudget(args)
	case "finops-report":
		runRemoteFinOpsReport(args)
	case "waf-policy":
		runRemoteWAFPolicy(args)
	case "waf-events":
		runRemoteWAFEvents(args)
	case "resilience-policy":
		runRemoteResiliencePolicy(args)
	case "db-migrate":
		runRemoteDBMigrate(args)
	case "db-migrations":
		runRemoteDBMigrations(args)
	case "jit-request":
		runRemoteJITRequest(args)
	case "jit-approve":
		runRemoteJITApprove(args)
	case "jit-revoke":
		runRemoteJITRevoke(args)
	case "trace-policy":
		runRemoteTracePolicy(args)
	case "trace-list":
		runRemoteTraceList(args)
	case "wasm-plugin":
		runRemoteWasmPlugin(args)
	case "drift-scan":
		runRemoteDriftScan(args)
	case "drift-heal":
		runRemoteDriftHeal(args)
	case "pqc-attest":
		runRemotePQCAttest(args)
	case "pqc-list":
		runRemotePQCList(args)
	case "raft-init":
		runRemoteRaftInit(args)
	case "raft-action":
		runRemoteRaftAction(args)
	case "raft-status":
		runRemoteRaftStatus(args)
	case "chaos-start":
		runRemoteChaosStart(args)
	case "chaos-abort":
		runRemoteChaosAbort(args)
	case "chaos-list":
		runRemoteChaosList(args)
	case "egress-policy":
		runRemoteEgressPolicy(args)
	case "egress-verify":
		runRemoteEgressVerify(args)
	case "profile-capture":
		runRemoteProfileCapture(args)
	case "profile-list":
		runRemoteProfileList(args)
	case "geodns-policy":
		runRemoteGeoDNSPolicy(args)
	case "geodns-simulate":
		runRemoteGeoDNSSimulate(args)
	case "geodns-evacuate":
		runRemoteGeoDNSEvacuate(args)
	case "enclave-attest":
		runRemoteEnclaveAttest(args)
	case "enclave-list":
		runRemoteEnclaveList(args)
	case "cdc-config":
		runRemoteCDCConfig(args)
	case "cdc-emit":
		runRemoteCDCEmit(args)
	case "cdc-checkpoint":
		runRemoteCDCCheckpoint(args)
	case "cdc-replay":
		runRemoteCDCReplay(args)
	case "cdc-status":
		runRemoteCDCStatus(args)
	case "autoscaler-policy":
		runRemoteAutoscalerPolicy(args)
	case "autoscaler-eval":
		runRemoteAutoscalerEval(args)
	case "autoscaler-list":
		runRemoteAutoscalerList(args)
	case "privacy-policy":
		runRemotePrivacyPolicy(args)
	case "privacy-scrub":
		runRemotePrivacyScrub(args)
	case "privacy-status":
		runRemotePrivacyStatus(args)
	case "policy-bundle":
		runRemotePolicyBundle(args)
	case "policy-eval":
		runRemotePolicyEval(args)
	case "policy-status":
		runRemotePolicyStatus(args)
	case "crdt-mutate":
		runRemoteCRDTMutate(args)
	case "crdt-sync":
		runRemoteCRDTSync(args)
	case "crdt-list":
		runRemoteCRDTList(args)
	case "sandbox-profile":
		runRemoteSandboxProfile(args)
	case "sandbox-audit":
		runRemoteSandboxAudit(args)
	case "sandbox-list":
		runRemoteSandboxList(args)
	case "zkp-audit":
		runRemoteZKPAudit(args)
	case "zkp-verify":
		runRemoteZKPVerify(args)
	case "zkp-list":
		runRemoteZKPList(args)
	case "ceremony-start":
		runRemoteCeremonyStart(args)
	case "ceremony-contribute":
		runRemoteCeremonyContribute(args)
	case "ceremony-list":
		runRemoteCeremonyList(args)
	case "saga-execute":
		runRemoteSagaExecute(args)
	case "saga-replay":
		runRemoteSagaReplay(args)
	case "saga-list":
		runRemoteSagaList(args)
	case "olap-ingest":
		runRemoteOLAPIngest(args)
	case "olap-query":
		runRemoteOLAPQuery(args)
	case "olap-status":
		runRemoteOLAPStatus(args)
	case "fhe-meter":
		runRemoteFHEMeter(args)
	case "fhe-unseal":
		runRemoteFHEUnseal(args)
	case "fhe-status":
		runRemoteFHEStatus(args)
	case "wasm-component-deploy":
		runRemoteWasmComponentDeploy(args)
	case "wasm-component-invoke":
		runRemoteWasmComponentInvoke(args)
	case "wasm-component-list":
		runRemoteWasmComponentList(args)
	case "causal-correlate":
		runRemoteCausalCorrelate(args)
	case "causal-list":
		runRemoteCausalList(args)
	case "sudo-key-enroll":
		runRemoteSudoKeyEnroll(args)
	case "sudo-quorum-request":
		runRemoteSudoQuorumRequest(args)
	case "sudo-quorum-approve":
		runRemoteSudoQuorumApprove(args)
	case "sudo-quorum-list":
		runRemoteSudoQuorumList(args)
	case "erasure-encode":
		runRemoteErasureEncode(args)
	case "erasure-fault":
		runRemoteErasureFault(args)
	case "erasure-heal":
		runRemoteErasureHeal(args)
	case "erasure-list":
		runRemoteErasureList(args)
	case "ltl-check":
		runRemoteLTLCheck(args)
	case "ltl-list":
		runRemoteLTLList(args)
	case "pir-screen":
		runRemotePIRScreen(args)
	case "pir-add-breach":
		runRemotePIRAddBreach(args)
	case "pir-list":
		runRemotePIRList(args)
	case "spot-auction-run":
		runRemoteSpotAuctionRun(args)
	case "spot-auction-verify":
		runRemoteSpotAuctionVerify(args)
	case "spot-auction-list":
		runRemoteSpotAuctionList(args)
	case "tlog-append":
		runRemoteTLogAppend(args)
	case "tlog-prove":
		runRemoteTLogProve(args)
	case "tlog-gossip-audit":
		runRemoteTLogGossipAudit(args)
	case "tlog-list":
		runRemoteTLogList(args)
	case "psi-analyze":
		runRemotePSIAnalyze(args)
	case "psi-list":
		runRemotePSIList(args)
	case "twin-simulate":
		runRemoteTwinSimulate(args)
	case "twin-compare":
		runRemoteTwinCompare(args)
	case "twin-list":
		runRemoteTwinList(args)
	case "repro-verify":
		runRemoteReproVerify(args)
	case "repro-drift-test":
		runRemoteReproDriftTest(args)
	case "repro-list":
		runRemoteReproList(args)
	case "smt-prove":
		runRemoteSMTProve(args)
	case "smt-list":
		runRemoteSMTList(args)
	case "oram-put":
		runRemoteORAMPut(args)
	case "oram-read":
		runRemoteORAMRead(args)
	case "oram-benchmark":
		runRemoteORAMBenchmark(args)
	case "oram-list":
		runRemoteORAMList(args)
	case "wasserstein-gate":
		runRemoteWassersteinGate(args)
	case "wasserstein-list":
		runRemoteWassersteinList(args)
	case "petri-verify":
		runRemotePetriVerify(args)
	case "petri-deadlock-drill":
		runRemotePetriDeadlockDrill(args)
	case "petri-leak-drill":
		runRemotePetriLeakDrill(args)
	case "petri-list":
		runRemotePetriList(args)
	case "absinterp-verify":
		runRemoteAbsInterpVerify(args)
	case "absinterp-list":
		runRemoteAbsInterpList(args)
	case "garbled-auction":
		runRemoteGarbledAuction(args)
	case "garbled-tamper-drill":
		runRemoteGarbledTamperDrill(args)
	case "garbled-list":
		runRemoteGarbledList(args)
	case "sketch-ddos-scan":
		runRemoteSketchDDoSScan(args)
	case "sketch-flood-drill":
		runRemoteSketchFloodDrill(args)
	case "sketch-carpet-drill":
		runRemoteSketchCarpetDrill(args)
	case "sketch-list":
		runRemoteSketchList(args)
	case "datalog-prove":
		runRemoteDatalogProve(args)
	case "datalog-deny-drill":
		runRemoteDatalogDenyDrill(args)
	case "datalog-list":
		runRemoteDatalogList(args)
	case "egraph-optimize":
		runRemoteEGraphOptimize(args)
	case "egraph-list":
		runRemoteEGraphList(args)
	case "timedauto-verify":
		runRemoteTimedAutoVerify(args)
	case "timedauto-skew-drill":
		runRemoteTimedAutoSkewDrill(args)
	case "timedauto-list":
		runRemoteTimedAutoList(args)
	case "tda-detect":
		runRemoteTDADetect(args)
	case "tda-loop-drill":
		runRemoteTDALoopDrill(args)
	case "tda-list":
		runRemoteTDAList(args)
	case "sessiontype-verify":
		runRemoteSessionTypeVerify(args)
	case "sessiontype-desync-drill":
		runRemoteSessionTypeDesyncDrill(args)
	case "sessiontype-projection-drill":
		runRemoteSessionTypeProjectionDrill(args)
	case "sessiontype-list":
		runRemoteSessionTypeList(args)
	case "kat-verify":
		runRemoteKATVerify(args)
	case "kat-bypass-drill":
		runRemoteKATBypassDrill(args)
	case "kat-loop-drill":
		runRemoteKATLoopDrill(args)
	case "kat-list":
		runRemoteKATList(args)
	case "ddl-verify":
		runRemoteDDLVerify(args)
	case "ddl-overshoot-drill":
		runRemoteDDLOvershootDrill(args)
	case "ddl-list":
		runRemoteDDLList(args)
	case "matrixprofile-detect":
		runRemoteMatrixProfileDetect(args)
	case "matrixprofile-discord-drill":
		runRemoteMatrixProfileDiscordDrill(args)
	case "matrixprofile-list":
		runRemoteMatrixProfileList(args)
	case "seplogic-verify":
		runRemoteSepLogicVerify(args)
	case "seplogic-alias-drill":
		runRemoteSepLogicAliasDrill(args)
	case "seplogic-list":
		runRemoteSepLogicList(args)
	case "cic-verify":
		runRemoteCICVerify(args)
	case "cic-forgery-drill":
		runRemoteCICForgeryDrill(args)
	case "cic-paradox-drill":
		runRemoteCICParadoxDrill(args)
	case "cic-list":
		runRemoteCICList(args)
	case "cbf-filter":
		runRemoteCBFFilter(args)
	case "cbf-infeasible-drill":
		runRemoteCBFInfeasibleDrill(args)
	case "cbf-list":
		runRemoteCBFList(args)
	case "koopman-forecast":
		runRemoteKoopmanForecast(args)
	case "koopman-flutter-drill":
		runRemoteKoopmanFlutterDrill(args)
	case "koopman-list":
		runRemoteKoopmanList(args)
	case "rg-verify":
		runRemoteRGVerify(args)
	case "rg-interference-drill":
		runRemoteRGInterferenceDrill(args)
	case "rg-list":
		runRemoteRGList(args)
	case "hott-verify":
		runRemoteHoTTVerify(args)
	case "hott-obstruction-drill":
		runRemoteHoTTObstructionDrill(args)
	case "hott-holonomy-drill":
		runRemoteHoTTHolonomyDrill(args)
	case "hott-list":
		runRemoteHoTTList(args)
	case "mpc-optimize":
		runRemoteMPCOptimize(args)
	case "mpc-breach-drill":
		runRemoteMPCBreachDrill(args)
	case "mpc-list":
		runRemoteMPCList(args)
	case "waveletrg-scan":
		runRemoteWaveletRGScan(args)
	case "waveletrg-cascade-drill":
		runRemoteWaveletRGCascadeDrill(args)
	case "waveletrg-list":
		runRemoteWaveletRGList(args)
	case "mpst-compile":
		runRemoteMPSTCompile(args)
	case "mpst-blind-drill":
		runRemoteMPSTBlindDrill(args)
	case "mpst-orphan-drill":
		runRemoteMPSTOrphanDrill(args)
	case "mpst-list":
		runRemoteMPSTList(args)
	case "linearlogic-verify":
		runRemoteLinearLogicVerify(args)
	case "linearlogic-double-drill":
		runRemoteLinearLogicDoubleDrill(args)
	case "linearlogic-leak-drill":
		runRemoteLinearLogicLeakDrill(args)
	case "linearlogic-list":
		runRemoteLinearLogicList(args)
	case "hinf-synthesize":
		runRemoteHInfSynthesize(args)
	case "hinf-breach-drill":
		runRemoteHInfBreachDrill(args)
	case "hinf-list":
		runRemoteHInfList(args)
	case "sheaf-verify":
		runRemoteSheafVerify(args)
	case "sheaf-mtu-drill":
		runRemoteSheafMTUDrill(args)
	case "sheaf-h1-drill":
		runRemoteSheafH1Drill(args)
	case "sheaf-list":
		runRemoteSheafList(args)
	case "hyperprop-verify":
		runRemoteHyperPropVerify(args)
	case "hyperprop-timing-drill":
		runRemoteHyperPropTimingDrill(args)
	case "hyperprop-oracle-drill":
		runRemoteHyperPropOracleDrill(args)
	case "hyperprop-list":
		runRemoteHyperPropList(args)
	case "relalg-verify":
		runRemoteRelAlgVerify(args)
	case "relalg-projection-drill":
		runRemoteRelAlgProjectionDrill(args)
	case "relalg-cartesian-drill":
		runRemoteRelAlgCartesianDrill(args)
	case "relalg-list":
		runRemoteRelAlgList(args)
	case "hjireach-verify":
		runRemoteHJIReachVerify(args)
	case "hjireach-saddle-drill":
		runRemoteHJIReachSaddleDrill(args)
	case "hjireach-breach-drill":
		runRemoteHJIReachBreachDrill(args)
	case "hjireach-list":
		runRemoteHJIReachList(args)
	case "roughpath-scan":
		runRemoteRoughPathScan(args)
	case "roughpath-levy-drill":
		runRemoteRoughPathLevyDrill(args)
	case "roughpath-break-drill":
		runRemoteRoughPathBreakDrill(args)
	case "roughpath-list":
		runRemoteRoughPathList(args)
	case "vcgmech-clear":
		runRemoteVCGMechClear(args)
	case "vcgmech-shade-drill":
		runRemoteVCGMechShadeDrill(args)
	case "vcgmech-deficit-drill":
		runRemoteVCGMechDeficitDrill(args)
	case "vcgmech-list":
		runRemoteVCGMechList(args)
	case "byzquorum-verify":
		runRemoteByzQuorumVerify(args)
	case "byzquorum-fragile-drill":
		runRemoteByzQuorumFragileDrill(args)
	case "byzquorum-split-drill":
		runRemoteByzQuorumSplitDrill(args)
	case "byzquorum-list":
		runRemoteByzQuorumList(args)
	case "dpor-verify":
		runRemoteDPORVerify(args)
	case "dpor-race-drill":
		runRemoteDPORRaceDrill(args)
	case "dpor-stale-drill":
		runRemoteDPORStaleDrill(args)
	case "dpor-list":
		runRemoteDPORList(args)
	case "conformal-scan":
		runRemoteConformalScan(args)
	case "conformal-drift-drill":
		runRemoteConformalDriftDrill(args)
	case "conformal-collapse-drill":
		runRemoteConformalCollapseDrill(args)
	case "conformal-list":
		runRemoteConformalList(args)
	case "farkas-certify":
		runRemoteFarkasCertify(args)
	case "farkas-infeasible-drill":
		runRemoteFarkasInfeasibleDrill(args)
	case "farkas-unbounded-drill":
		runRemoteFarkasUnboundedDrill(args)
	case "farkas-list":
		runRemoteFarkasList(args)
	case "ramadge-synthesize":
		runRemoteRamadgeSynthesize(args)
	case "ramadge-trim-drill":
		runRemoteRamadgeTrimDrill(args)
	case "ramadge-unctrl-drill":
		runRemoteRamadgeUnctrlDrill(args)
	case "ramadge-list":
		runRemoteRamadgeList(args)
	case "sos-certify":
		runRemoteSOSCertify(args)
	case "sos-singular-drill":
		runRemoteSOSSingularDrill(args)
	case "sos-counterexample-drill":
		runRemoteSOSCounterexampleDrill(args)
	case "sos-list":
		runRemoteSOSList(args)
	case "eprocess-gate":
		runRemoteEProcessGate(args)
	case "eprocess-drift-drill":
		runRemoteEProcessDriftDrill(args)
	case "eprocess-reject-drill":
		runRemoteEProcessRejectDrill(args)
	case "eprocess-list":
		runRemoteEProcessList(args)
	case "coalition-solve":
		runRemoteCoalitionSolve(args)
	case "coalition-leastcore-drill":
		runRemoteCoalitionLeastCoreDrill(args)
	case "coalition-defect-drill":
		runRemoteCoalitionDefectDrill(args)
	case "coalition-list":
		runRemoteCoalitionList(args)
	case "prismmdp-verify":
		runRemotePRISMMDPVerify(args)
	case "prismmdp-adversary-drill":
		runRemotePRISMMDPAdversaryDrill(args)
	case "prismmdp-violate-drill":
		runRemotePRISMMDPViolateDrill(args)
	case "prismmdp-list":
		runRemotePRISMMDPList(args)
	case "stl-verify":
		runRemoteSTLVerify(args)
	case "stl-graze-drill":
		runRemoteSTLGrazeDrill(args)
	case "stl-violate-drill":
		runRemoteSTLViolateDrill(args)
	case "stl-list":
		runRemoteSTLList(args)
	case "hawkes-analyze":
		runRemoteHawkesAnalyze(args)
	case "hawkes-near-drill":
		runRemoteHawkesNearDrill(args)
	case "hawkes-storm-drill":
		runRemoteHawkesStormDrill(args)
	case "hawkes-list":
		runRemoteHawkesList(args)
	case "galeshapley-match":
		runRemoteGaleShapleyMatch(args)
	case "galeshapley-shortfall-drill":
		runRemoteGaleShapleyShortfallDrill(args)
	case "galeshapley-blocking-drill":
		runRemoteGaleShapleyBlockingDrill(args)
	case "galeshapley-list":
		runRemoteGaleShapleyList(args)
	case "meanfield-solve":
		runRemoteMeanFieldSolve(args)
	case "meanfield-congest-drill":
		runRemoteMeanFieldCongestDrill(args)
	case "meanfield-herd-drill":
		runRemoteMeanFieldHerdDrill(args)
	case "meanfield-list":
		runRemoteMeanFieldList(args)
	case "snc-certify":
		runRemoteSNCCertify(args)
	case "snc-tight-drill":
		runRemoteSNCTightDrill(args)
	case "snc-overflow-drill":
		runRemoteSNCOverflowDrill(args)
	case "snc-list":
		runRemoteSNCList(args)
	case "beliefprop-localize":
		runRemoteBeliefPropLocalize(args)
	case "beliefprop-cycle-drill":
		runRemoteBeliefPropCycleDrill(args)
	case "beliefprop-cascade-drill":
		runRemoteBeliefPropCascadeDrill(args)
	case "beliefprop-list":
		runRemoteBeliefPropList(args)
	case "cvar-optimize":
		runRemoteCVaROptimize(args)
	case "cvar-nearcap-drill":
		runRemoteCVaRNearCapDrill(args)
	case "cvar-breach-drill":
		runRemoteCVaRBreachDrill(args)
	case "cvar-list":
		runRemoteCVaRList(args)
	case "zonotope-verify":
		runRemoteZonotopeVerify(args)
	case "zonotope-graze-drill":
		runRemoteZonotopeGrazeDrill(args)
	case "zonotope-breach-drill":
		runRemoteZonotopeBreachDrill(args)
	case "zonotope-list":
		runRemoteZonotopeList(args)
	case "pomdp-plan":
		runRemotePOMDPPlan(args)
	case "pomdp-probe-drill":
		runRemotePOMDPProbeDrill(args)
	case "pomdp-rollback-drill":
		runRemotePOMDPRollbackDrill(args)
	case "pomdp-list":
		runRemotePOMDPList(args)
	case "dro-optimize":
		runRemoteDROOptimize(args)
	case "dro-radius-drill":
		runRemoteDRORadiusDrill(args)
	case "dro-breach-drill":
		runRemoteDROBreachDrill(args)
	case "dro-list":
		runRemoteDROList(args)
	case "submodular-place":
		runRemoteSubmodularPlace(args)
	case "submodular-tight-drill":
		runRemoteSubmodularTightDrill(args)
	case "submodular-blind-drill":
		runRemoteSubmodularBlindDrill(args)
	case "submodular-list":
		runRemoteSubmodularList(args)
	case "maxplus-analyze":
		runRemoteMaxPlusAnalyze(args)
	case "maxplus-graze-drill":
		runRemoteMaxPlusGrazeDrill(args)
	case "maxplus-breach-drill":
		runRemoteMaxPlusBreachDrill(args)
	case "maxplus-list":
		runRemoteMaxPlusList(args)
	case "cmdp-solve":
		runRemoteCMDPSolve(args)
	case "cmdp-mixing-drill":
		runRemoteCMDPMixingDrill(args)
	case "cmdp-infeasible-drill":
		runRemoteCMDPInfeasibleDrill(args)
	case "cmdp-list":
		runRemoteCMDPList(args)
	case "cegar-verify":
		runRemoteCEGARVerify(args)
	case "cegar-deep-drill":
		runRemoteCEGARDeepDrill(args)
	case "cegar-attack-drill":
		runRemoteCEGARAttackDrill(args)
	case "cegar-list":
		runRemoteCEGARList(args)
	case "mirrorprox-optimize":
		runRemoteMirrorProxOptimize(args)
	case "mirrorprox-graze-drill":
		runRemoteMirrorProxGrazeDrill(args)
	case "mirrorprox-breach-drill":
		runRemoteMirrorProxBreachDrill(args)
	case "mirrorprox-list":
		runRemoteMirrorProxList(args)
	case "drift-evaluate":
		runRemoteDriftEvaluate(args)
	case "drift-highv-drill":
		runRemoteDriftHighVDrill(args)
	case "drift-unstable-drill":
		runRemoteDriftUnstableDrill(args)
	case "drift-list":
		runRemoteDriftList(args)
	case "parity-synthesize":
		runRemoteParitySynthesize(args)
	case "parity-deep-drill":
		runRemoteParityDeepDrill(args)
	case "parity-trap-drill":
		runRemoteParityTrapDrill(args)
	case "parity-list":
		runRemoteParityList(args)
	case "cfr-solve":
		runRemoteCFRSolve(args)
	case "cfr-alias-drill":
		runRemoteCFRAliasDrill(args)
	case "cfr-breach-drill":
		runRemoteCFRBreachDrill(args)
	case "cfr-list":
		runRemoteCFRList(args)
	case "sdf-analyze":
		runRemoteSDFAnalyze(args)
	case "sdf-swell-drill":
		runRemoteSDFSwellDrill(args)
	case "sdf-deadlock-drill":
		runRemoteSDFDeadlockDrill(args)
	case "sdf-list":
		runRemoteSDFList(args)
	case "meanpayoff-synthesize":
		runRemoteMeanPayoffSynthesize(args)
	case "meanpayoff-tight-drill":
		runRemoteMeanPayoffTightDrill(args)
	case "meanpayoff-starve-drill":
		runRemoteMeanPayoffStarveDrill(args)
	case "meanpayoff-list":
		runRemoteMeanPayoffList(args)
	case "intervalode-verify":
		runRemoteIntervalODEVerify(args)
	case "intervalode-graze-drill":
		runRemoteIntervalODEGrazeDrill(args)
	case "intervalode-breach-drill":
		runRemoteIntervalODEBreachDrill(args)
	case "intervalode-list":
		runRemoteIntervalODEList(args)
	case "blackwell-steer":
		runRemoteBlackwellSteer(args)
	case "blackwell-graze-drill":
		runRemoteBlackwellGrazeDrill(args)
	case "blackwell-infeasible-drill":
		runRemoteBlackwellInfeasibleDrill(args)
	case "blackwell-list":
		runRemoteBlackwellList(args)
	case "convexhull-scan":
		runRemoteConvexHullScan(args)
	case "convexhull-skin-drill":
		runRemoteConvexHullSkinDrill(args)
	case "convexhull-excursion-drill":
		runRemoteConvexHullExcursionDrill(args)
	case "convexhull-list":
		runRemoteConvexHullList(args)
	case "dantzig-pack":
		runRemoteDantzigPack(args)
	case "dantzig-tight-drill":
		runRemoteDantzigTightDrill(args)
	case "dantzig-overflow-drill":
		runRemoteDantzigOverflowDrill(args)
	case "dantzig-list":
		runRemoteDantzigList(args)
	case "aumann-coordinate":
		runRemoteAumannCoordinate(args)
	case "aumann-tight-drill":
		runRemoteAumannTightDrill(args)
	case "aumann-breach-drill":
		runRemoteAumannBreachDrill(args)
	case "aumann-list":
		runRemoteAumannList(args)
	case "kelly-allocate":
		runRemoteKellyAllocate(args)
	case "kelly-dampen-drill":
		runRemoteKellyDampenDrill(args)
	case "kelly-ruin-drill":
		runRemoteKellyRuinDrill(args)
	case "kelly-list":
		runRemoteKellyList(args)
	case "barycenter-aggregate":
		runRemoteBarycenterAggregate(args)
	case "barycenter-skew-drill":
		runRemoteBarycenterSkewDrill(args)
	case "barycenter-breach-drill":
		runRemoteBarycenterBreachDrill(args)
	case "barycenter-list":
		runRemoteBarycenterList(args)
	case "branchbound-solve":
		runRemoteBranchBoundSolve(args)
	case "branchbound-symmetry-drill":
		runRemoteBranchBoundSymmetryDrill(args)
	case "branchbound-infeasible-drill":
		runRemoteBranchBoundInfeasibleDrill(args)
	case "branchbound-list":
		runRemoteBranchBoundList(args)
	case "pontryagin-synthesize":
		runRemotePontryaginSynthesize(args)
	case "pontryagin-clamp-drill":
		runRemotePontryaginClampDrill(args)
	case "pontryagin-breach-drill":
		runRemotePontryaginBreachDrill(args)
	case "pontryagin-list":
		runRemotePontryaginList(args)
	case "svgd-infer":
		runRemoteSVGDInfer(args)
	case "svgd-bimodal-drill":
		runRemoteSVGDBimodalDrill(args)
	case "svgd-breach-drill":
		runRemoteSVGDBreachDrill(args)
	case "svgd-list":
		runRemoteSVGDList(args)
	case "viterbi-decode":
		runRemoteViterbiDecode(args)
	case "viterbi-drift-drill":
		runRemoteViterbiDriftDrill(args)
	case "viterbi-brownout-drill":
		runRemoteViterbiBrownoutDrill(args)
	case "viterbi-list":
		runRemoteViterbiList(args)
	case "gittins-schedule":
		runRemoteGittinsSchedule(args)
	case "gittins-contention-drill":
		runRemoteGittinsContentionDrill(args)
	case "gittins-starvation-drill":
		runRemoteGittinsStarvationDrill(args)
	case "gittins-list":
		runRemoteGittinsList(args)
	case "birkhoff-decompose":
		runRemoteBirkhoffDecompose(args)
	case "birkhoff-guard-drill":
		runRemoteBirkhoffGuardDrill(args)
	case "birkhoff-incast-drill":
		runRemoteBirkhoffIncastDrill(args)
	case "birkhoff-list":
		runRemoteBirkhoffList(args)
	case "wald-evaluate":
		runRemoteWaldEvaluate(args)
	case "wald-drift-drill":
		runRemoteWaldDriftDrill(args)
	case "wald-halt-drill":
		runRemoteWaldHaltDrill(args)
	case "wald-list":
		runRemoteWaldList(args)
	case "ukf-estimate":
		runRemoteUKFEstimate(args)
	case "ukf-knee-drill":
		runRemoteUKFKneeDrill(args)
	case "ukf-breach-drill":
		runRemoteUKFBreachDrill(args)
	case "ukf-list":
		runRemoteUKFList(args)
	case "hungarian-solve":
		runRemoteHungarianSolve(args)
	case "hungarian-tight-drill":
		runRemoteHungarianTightDrill(args)
	case "hungarian-breach-drill":
		runRemoteHungarianBreachDrill(args)
	case "hungarian-list":
		runRemoteHungarianList(args)
	case "lagrangian-optimize":
		runRemoteLagrangianOptimize(args)
	case "lagrangian-shadow-drill":
		runRemoteLagrangianShadowDrill(args)
	case "lagrangian-breach-drill":
		runRemoteLagrangianBreachDrill(args)
	case "lagrangian-list":
		runRemoteLagrangianList(args)
	case "isotonic-calibrate":
		runRemoteIsotonicCalibrate(args)
	case "isotonic-tail-drill":
		runRemoteIsotonicTailDrill(args)
	case "isotonic-breach-drill":
		runRemoteIsotonicBreachDrill(args)
	case "isotonic-list":
		runRemoteIsotonicList(args)
	case "thompson-allocate":
		runRemoteThompsonAllocate(args)
	case "thompson-volatile-drill":
		runRemoteThompsonVolatileDrill(args)
	case "thompson-breach-drill":
		runRemoteThompsonBreachDrill(args)
	case "thompson-list":
		runRemoteThompsonList(args)
	case "admm-solve":
		runRemoteADMMSolve(args)
	case "admm-thermal-drill":
		runRemoteADMMThermalDrill(args)
	case "admm-breach-drill":
		runRemoteADMMBreachDrill(args)
	case "admm-list":
		runRemoteADMMList(args)
	case "edmondskarp-certify":
		runRemoteEdmondsKarpCertify(args)
	case "edmondskarp-bottleneck-drill":
		runRemoteEdmondsKarpBottleneckDrill(args)
	case "edmondskarp-deficit-drill":
		runRemoteEdmondsKarpDeficitDrill(args)
	case "edmondskarp-list":
		runRemoteEdmondsKarpList(args)
	case "benders-plan":
		runRemoteBendersPlan(args)
	case "benders-surge-drill":
		runRemoteBendersSurgeDrill(args)
	case "benders-farkas-drill":
		runRemoteBendersFarkasDrill(args)
	case "benders-list":
		runRemoteBendersList(args)
	case "dualavg-optimize":
		runRemoteDualAvgOptimize(args)
	case "dualavg-hinge-drill":
		runRemoteDualAvgHingeDrill(args)
	case "dualavg-breach-drill":
		runRemoteDualAvgBreachDrill(args)
	case "dualavg-list":
		runRemoteDualAvgList(args)
	case "bellmanford-detect":
		runRemoteBellmanFordDetect(args)
	case "bellmanford-slack-drill":
		runRemoteBellmanFordSlackDrill(args)
	case "bellmanford-cycle-drill":
		runRemoteBellmanFordCycleDrill(args)
	case "bellmanford-list":
		runRemoteBellmanFordList(args)
	case "tarjanscc-condense":
		runRemoteTarjanSCCCondense(args)
	case "tarjanscc-lockstep-drill":
		runRemoteTarjanSCCLockstepDrill(args)
	case "tarjanscc-unsat-drill":
		runRemoteTarjanSCCUnsatDrill(args)
	case "tarjanscc-list":
		runRemoteTarjanSCCList(args)
	case "ellipsoid-certify":
		runRemoteEllipsoidCertify(args)
	case "ellipsoid-thin-drill":
		runRemoteEllipsoidThinDrill(args)
	case "ellipsoid-empty-drill":
		runRemoteEllipsoidEmptyDrill(args)
	case "ellipsoid-list":
		runRemoteEllipsoidList(args)
	case "kaczmarz-reconstruct":
		runRemoteKaczmarzReconstruct(args)
	case "kaczmarz-bottleneck-drill":
		runRemoteKaczmarzBottleneckDrill(args)
	case "kaczmarz-gray-drill":
		runRemoteKaczmarzGrayDrill(args)
	case "kaczmarz-list":
		runRemoteKaczmarzList(args)
	case "floydwarshall-compute":
		runRemoteFloydWarshallCompute(args)
	case "floydwarshall-graze-drill":
		runRemoteFloydWarshallGrazeDrill(args)
	case "floydwarshall-trace-drill":
		runRemoteFloydWarshallTraceDrill(args)
	case "floydwarshall-list":
		runRemoteFloydWarshallList(args)
	case "boruvka-synthesize":
		runRemoteBoruvkaSynthesize(args)
	case "boruvka-bridge-drill":
		runRemoteBoruvkaBridgeDrill(args)
	case "boruvka-partition-drill":
		runRemoteBoruvkaPartitionDrill(args)
	case "boruvka-list":
		runRemoteBoruvkaList(args)
	case "sinkhornknopp-balance":
		runRemoteSinkhornKnoppBalance(args)
	case "sinkhornknopp-spill-drill":
		runRemoteSinkhornKnoppSpillDrill(args)
	case "sinkhornknopp-hall-drill":
		runRemoteSinkhornKnoppHallDrill(args)
	case "sinkhornknopp-list":
		runRemoteSinkhornKnoppList(args)
	case "gomorycut-solve":
		runRemoteGomoryCutSolve(args)
	case "gomorycut-gap-drill":
		runRemoteGomoryCutGapDrill(args)
	case "gomorycut-empty-drill":
		runRemoteGomoryCutEmptyDrill(args)
	case "gomorycut-list":
		runRemoteGomoryCutList(args)
	case "astar-plan":
		runRemoteAStarPlan(args)
	case "astar-graze-drill":
		runRemoteAStarGrazeDrill(args)
	case "astar-inconsistent-drill":
		runRemoteAStarInconsistentDrill(args)
	case "astar-list":
		runRemoteAStarList(args)
	case "kruskal-certify":
		runRemoteKruskalCertify(args)
	case "kruskal-sparse-drill":
		runRemoteKruskalSparseDrill(args)
	case "kruskal-split-drill":
		runRemoteKruskalSplitDrill(args)
	case "kruskal-list":
		runRemoteKruskalList(args)
	case "pcg-solve":
		runRemotePCGSolve(args)
	case "pcg-stiff-drill":
		runRemotePCGStiffDrill(args)
	case "pcg-indefinite-drill":
		runRemotePCGIndefiniteDrill(args)
	case "pcg-list":
		runRemotePCGList(args)
	case "karmarkar-allocate":
		runRemoteKarmarkarAllocate(args)
	case "karmarkar-graze-drill":
		runRemoteKarmarkarGrazeDrill(args)
	case "karmarkar-infeasible-drill":
		runRemoteKarmarkarInfeasibleDrill(args)
	case "karmarkar-list":
		runRemoteKarmarkarList(args)
	case "dijkstra-certify":
		runRemoteDijkstraCertify(args)
	case "dijkstra-graze-drill":
		runRemoteDijkstraGrazeDrill(args)
	case "dijkstra-negative-drill":
		runRemoteDijkstraNegativeDrill(args)
	case "dijkstra-list":
		runRemoteDijkstraList(args)
	case "prim-synthesize":
		runRemotePrimSynthesize(args)
	case "prim-ceiling-drill":
		runRemotePrimCeilingDrill(args)
	case "prim-partition-drill":
		runRemotePrimPartitionDrill(args)
	case "prim-list":
		runRemotePrimList(args)
	case "gmres-solve":
		runRemoteGMRESSolve(args)
	case "gmres-restart-drill":
		runRemoteGMRESRestartDrill(args)
	case "gmres-stagnate-drill":
		runRemoteGMRESStagnateDrill(args)
	case "gmres-list":
		runRemoteGMRESList(args)
	case "fista-prune":
		runRemoteFISTAPrune(args)
	case "fista-dense-drill":
		runRemoteFISTADenseDrill(args)
	case "fista-breach-drill":
		runRemoteFISTABreachDrill(args)
	case "fista-list":
		runRemoteFISTAList(args)
	case "simplex-certify":
		runRemoteSimplexCertify(args)
	case "simplex-degenerate-drill":
		runRemoteSimplexDegenerateDrill(args)
	case "simplex-farkas-drill":
		runRemoteSimplexFarkasDrill(args)
	case "simplex-list":
		runRemoteSimplexList(args)
	case "pagerank-audit":
		runRemotePageRankAudit(args)
	case "pagerank-hub-drill":
		runRemotePageRankHubDrill(args)
	case "pagerank-chokepoint-drill":
		runRemotePageRankChokepointDrill(args)
	case "pagerank-list":
		runRemotePageRankList(args)
	case "qrhouseholder-factorize":
		runRemoteQRHouseholderFactorize(args)
	case "qrhouseholder-collinear-drill":
		runRemoteQRHouseholderCollinearDrill(args)
	case "qrhouseholder-corrupt-drill":
		runRemoteQRHouseholderCorruptDrill(args)
	case "qrhouseholder-list":
		runRemoteQRHouseholderList(args)
	case "neldermead-tune":
		runRemoteNelderMeadTune(args)
	case "neldermead-valley-drill":
		runRemoteNelderMeadValleyDrill(args)
	case "neldermead-cliff-drill":
		runRemoteNelderMeadCliffDrill(args)
	case "neldermead-list":
		runRemoteNelderMeadList(args)
	case "cholesky-certify":
		runRemoteCholeskyCertify(args)
	case "cholesky-kappa-drill":
		runRemoteCholeskyKappaDrill(args)
	case "cholesky-indefinite-drill":
		runRemoteCholeskyIndefiniteDrill(args)
	case "cholesky-list":
		runRemoteCholeskyList(args)
	case "fordfulkerson-certify":
		runRemoteFordFulkersonCertify(args)
	case "fordfulkerson-headroom-drill":
		runRemoteFordFulkersonHeadroomDrill(args)
	case "fordfulkerson-deficit-drill":
		runRemoteFordFulkersonDeficitDrill(args)
	case "fordfulkerson-list":
		runRemoteFordFulkersonList(args)
	case "levinson-scan":
		runRemoteLevinsonScan(args)
	case "levinson-ring-drill":
		runRemoteLevinsonRingDrill(args)
	case "levinson-unstable-drill":
		runRemoteLevinsonUnstableDrill(args)
	case "levinson-list":
		runRemoteLevinsonList(args)
	case "subgradient-optimize":
		runRemoteSubgradientOptimize(args)
	case "subgradient-kink-drill":
		runRemoteSubgradientKinkDrill(args)
	case "subgradient-breach-drill":
		runRemoteSubgradientBreachDrill(args)
	case "subgradient-list":
		runRemoteSubgradientList(args)
	case "edmondsblossom-certify":
		runRemoteEdmondsBlossomCertify(args)
	case "edmondsblossom-exposed-drill":
		runRemoteEdmondsBlossomExposedDrill(args)
	case "edmondsblossom-deficiency-drill":
		runRemoteEdmondsBlossomDeficiencyDrill(args)
	case "edmondsblossom-list":
		runRemoteEdmondsBlossomList(args)
	case "johnsonsapsp-certify":
		runRemoteJohnsonsAPSPCertify(args)
	case "johnsonsapsp-detour-drill":
		runRemoteJohnsonsAPSPDetourDrill(args)
	case "johnsonsapsp-cycle-drill":
		runRemoteJohnsonsAPSPCycleDrill(args)
	case "johnsonsapsp-list":
		runRemoteJohnsonsAPSPList(args)
	case "minres-scan":
		runRemoteMINRESScan(args)
	case "minres-kappa-drill":
		runRemoteMINRESKappaDrill(args)
	case "minres-singular-drill":
		runRemoteMINRESSingularDrill(args)
	case "minres-list":
		runRemoteMINRESList(args)
	case "brent-solve":
		runRemoteBrentSolve(args)
	case "brent-cusp-drill":
		runRemoteBrentCuspDrill(args)
	case "brent-surge-drill":
		runRemoteBrentSurgeDrill(args)
	case "brent-list":
		runRemoteBrentList(args)
	case "kuhnmunkres-certify":
		runRemoteKuhnMunkresCertify(args)
	case "kuhnmunkres-degenerate-drill":
		runRemoteKuhnMunkresDegenerateDrill(args)
	case "kuhnmunkres-forbidden-drill":
		runRemoteKuhnMunkresForbiddenDrill(args)
	case "kuhnmunkres-list":
		runRemoteKuhnMunkresList(args)
	case "grahamscan-certify":
		runRemoteGrahamScanCertify(args)
	case "grahamscan-collinear-drill":
		runRemoteGrahamScanCollinearDrill(args)
	case "grahamscan-degenerate-drill":
		runRemoteGrahamScanDegenerateDrill(args)
	case "grahamscan-list":
		runRemoteGrahamScanList(args)
	case "conjugateresidual-scan":
		runRemoteConjugateResidualScan(args)
	case "conjugateresidual-kappa-drill":
		runRemoteConjugateResidualKappaDrill(args)
	case "conjugateresidual-singular-drill":
		runRemoteConjugateResidualSingularDrill(args)
	case "conjugateresidual-list":
		runRemoteConjugateResidualList(args)
	case "frankwolfelp-solve":
		runRemoteFrankWolfeLPSolve(args)
	case "frankwolfelp-facet-drill":
		runRemoteFrankWolfeLPFacetDrill(args)
	case "frankwolfelp-surge-drill":
		runRemoteFrankWolfeLPSurgeDrill(args)
	case "frankwolfelp-list":
		runRemoteFrankWolfeLPList(args)
	case "tarjanbridge-certify":
		runRemoteTarjanBridgeCertify(args)
	case "tarjanbridge-leaf-drill":
		runRemoteTarjanBridgeLeafDrill(args)
	case "tarjanbridge-isthmus-drill":
		runRemoteTarjanBridgeIsthmusDrill(args)
	case "tarjanbridge-list":
		runRemoteTarjanBridgeList(args)
	case "kargermincut-certify":
		runRemoteKargerMinCutCertify(args)
	case "kargermincut-bottleneck-drill":
		runRemoteKargerMinCutBottleneckDrill(args)
	case "kargermincut-breach-drill":
		runRemoteKargerMinCutBreachDrill(args)
	case "kargermincut-list":
		runRemoteKargerMinCutList(args)
	case "symmlq-scan":
		runRemoteSYMMLQScan(args)
	case "symmlq-pivot-drill":
		runRemoteSYMMLQPivotDrill(args)
	case "symmlq-singular-drill":
		runRemoteSYMMLQSingularDrill(args)
	case "symmlq-list":
		runRemoteSYMMLQList(args)
	case "goldensection-solve":
		runRemoteGoldenSectionSolve(args)
	case "goldensection-kink-drill":
		runRemoteGoldenSectionKinkDrill(args)
	case "goldensection-surge-drill":
		runRemoteGoldenSectionSurgeDrill(args)
	case "goldensection-list":
		runRemoteGoldenSectionList(args)
	case "kosarajuscc-certify":
		runRemoteKosarajuSCCCertify(args)
	case "kosarajuscc-twin-drill":
		runRemoteKosarajuSCCTwinDrill(args)
	case "kosarajuscc-deadlock-drill":
		runRemoteKosarajuSCCDeadlockDrill(args)
	case "kosarajuscc-list":
		runRemoteKosarajuSCCList(args)
	case "jarvismarch-certify":
		runRemoteJarvisMarchCertify(args)
	case "jarvismarch-flare-drill":
		runRemoteJarvisMarchFlareDrill(args)
	case "jarvismarch-spike-drill":
		runRemoteJarvisMarchSpikeDrill(args)
	case "jarvismarch-list":
		runRemoteJarvisMarchList(args)
	case "tfqmr-scan":
		runRemoteTFQMRScan(args)
	case "tfqmr-peclet-drill":
		runRemoteTFQMRPecletDrill(args)
	case "tfqmr-singular-drill":
		runRemoteTFQMRSingularDrill(args)
	case "tfqmr-list":
		runRemoteTFQMRList(args)
	case "shubertpiyavskii-solve":
		runRemoteShubertPiyavskiiSolve(args)
	case "shubertpiyavskii-oscillation-drill":
		runRemoteShubertPiyavskiiOscillationDrill(args)
	case "shubertpiyavskii-surge-drill":
		runRemoteShubertPiyavskiiSurgeDrill(args)
	case "shubertpiyavskii-list":
		runRemoteShubertPiyavskiiList(args)
	case "edmondsbranching-certify":
		runRemoteEdmondsBranchingCertify(args)
	case "edmondsbranching-cycle-drill":
		runRemoteEdmondsBranchingCycleDrill(args)
	case "edmondsbranching-breach-drill":
		runRemoteEdmondsBranchingBreachDrill(args)
	case "edmondsbranching-list":
		runRemoteEdmondsBranchingList(args)
	case "monotonechain-certify":
		runRemoteMonotoneChainCertify(args)
	case "monotonechain-ridge-drill":
		runRemoteMonotoneChainRidgeDrill(args)
	case "monotonechain-breach-drill":
		runRemoteMonotoneChainBreachDrill(args)
	case "monotonechain-list":
		runRemoteMonotoneChainList(args)
	case "cgs-scan":
		runRemoteCGSScan(args)
	case "cgs-spike-drill":
		runRemoteCGSSpikeDrill(args)
	case "cgs-singular-drill":
		runRemoteCGSSingularDrill(args)
	case "cgs-list":
		runRemoteCGSList(args)
	case "mullerroot-solve":
		runRemoteMullerRootSolve(args)
	case "mullerroot-steep-drill":
		runRemoteMullerRootSteepDrill(args)
	case "mullerroot-surge-drill":
		runRemoteMullerRootSurgeDrill(args)
	case "mullerroot-list":
		runRemoteMullerRootList(args)
	case "gabowscc-certify":
		runRemoteGabowSCCCertify(args)
	case "gabowscc-spine-drill":
		runRemoteGabowSCCSpineDrill(args)
	case "gabowscc-livelock-drill":
		runRemoteGabowSCCLivelockDrill(args)
	case "gabowscc-list":
		runRemoteGabowSCCList(args)
	case "chanhull-certify":
		runRemoteChanHullCertify(args)
	case "chanhull-flare-drill":
		runRemoteChanHullFlareDrill(args)
	case "chanhull-burst-drill":
		runRemoteChanHullBurstDrill(args)
	case "chanhull-list":
		runRemoteChanHullList(args)
	case "qmr-scan":
		runRemoteQMRScan(args)
	case "qmr-skew-drill":
		runRemoteQMRSkewDrill(args)
	case "qmr-breakdown-drill":
		runRemoteQMRBreakdownDrill(args)
	case "qmr-list":
		runRemoteQMRList(args)
	case "halleyroot-solve":
		runRemoteHalleyRootSolve(args)
	case "halleyroot-jerk-drill":
		runRemoteHalleyRootJerkDrill(args)
	case "halleyroot-surge-drill":
		runRemoteHalleyRootSurgeDrill(args)
	case "halleyroot-list":
		runRemoteHalleyRootList(args)
	case "tarjanlca-certify":
		runRemoteTarjanLCACertify(args)
	case "tarjanlca-hub-drill":
		runRemoteTarjanLCAHubDrill(args)
	case "tarjanlca-root-drill":
		runRemoteTarjanLCARootDrill(args)
	case "tarjanlca-list":
		runRemoteTarjanLCAList(args)
	case "kirkpatrickseidel-certify":
		runRemoteKirkpatrickSeidelCertify(args)
	case "kirkpatrickseidel-flare-drill":
		runRemoteKirkpatrickSeidelFlareDrill(args)
	case "kirkpatrickseidel-burst-drill":
		runRemoteKirkpatrickSeidelBurstDrill(args)
	case "kirkpatrickseidel-list":
		runRemoteKirkpatrickSeidelList(args)
	case "idrs-scan":
		runRemoteIDRSScan(args)
	case "idrs-skew-drill":
		runRemoteIDRSSkewDrill(args)
	case "idrs-stagnation-drill":
		runRemoteIDRSStagnationDrill(args)
	case "idrs-list":
		runRemoteIDRSList(args)
	case "ridderroot-solve":
		runRemoteRidderRootSolve(args)
	case "ridderroot-steep-drill":
		runRemoteRidderRootSteepDrill(args)
	case "ridderroot-surge-drill":
		runRemoteRidderRootSurgeDrill(args)
	case "ridderroot-list":
		runRemoteRidderRootList(args)
	case "biconnected-certify":
		runRemoteBiconnectedCertify(args)
	case "biconnected-leaf-drill":
		runRemoteBiconnectedLeafDrill(args)
	case "biconnected-spof-drill":
		runRemoteBiconnectedSPOFDrill(args)
	case "biconnected-list":
		runRemoteBiconnectedList(args)
	case "quickhull-certify":
		runRemoteQuickhullCertify(args)
	case "quickhull-flare-drill":
		runRemoteQuickhullFlareDrill(args)
	case "quickhull-burst-drill":
		runRemoteQuickhullBurstDrill(args)
	case "quickhull-list":
		runRemoteQuickhullList(args)
	case "bicg-scan":
		runRemoteBiCGScan(args)
	case "bicg-skew-drill":
		runRemoteBiCGSkewDrill(args)
	case "bicg-breakdown-drill":
		runRemoteBiCGBreakdownDrill(args)
	case "bicg-list":
		runRemoteBiCGList(args)
	case "dekkerroot-solve":
		runRemoteDekkerRootSolve(args)
	case "dekkerroot-stall-drill":
		runRemoteDekkerRootStallDrill(args)
	case "dekkerroot-surge-drill":
		runRemoteDekkerRootSurgeDrill(args)
	case "dekkerroot-list":
		runRemoteDekkerRootList(args)
	case "eulerian-certify":
		runRemoteEulerianCertify(args)
	case "eulerian-trail-drill":
		runRemoteEulerianTrailDrill(args)
	case "eulerian-imbalance-drill":
		runRemoteEulerianImbalanceDrill(args)
	case "eulerian-list":
		runRemoteEulerianList(args)
	case "spfa-certify":
		runRemoteSPFACertify(args)
	case "spfa-churn-drill":
		runRemoteSPFAChurnDrill(args)
	case "spfa-negcycle-drill":
		runRemoteSPFANegCycleDrill(args)
	case "spfa-list":
		runRemoteSPFAList(args)
	case "lsqr-scan":
		runRemoteLSQRScan(args)
	case "lsqr-collinear-drill":
		runRemoteLSQRCollinearDrill(args)
	case "lsqr-rankdef-drill":
		runRemoteLSQRRankDefDrill(args)
	case "lsqr-list":
		runRemoteLSQRList(args)
	case "steffensen-solve":
		runRemoteSteffensenSolve(args)
	case "steffensen-safeguard-drill":
		runRemoteSteffensenSafeguardDrill(args)
	case "steffensen-surge-drill":
		runRemoteSteffensenSurgeDrill(args)
	case "steffensen-list":
		runRemoteSteffensenList(args)
	case "floydcycle-certify":
		runRemoteFloydCycleCertify(args)
	case "floydcycle-warmup-drill":
		runRemoteFloydCycleWarmupDrill(args)
	case "floydcycle-livelock-drill":
		runRemoteFloydCycleLivelockDrill(args)
	case "floydcycle-list":
		runRemoteFloydCycleList(args)
	case "dialshortest-certify":
		runRemoteDialShortestCertify(args)
	case "dialshortest-horizon-drill":
		runRemoteDialShortestHorizonDrill(args)
	case "dialshortest-breach-drill":
		runRemoteDialShortestBreachDrill(args)
	case "dialshortest-list":
		runRemoteDialShortestList(args)
	case "lsmr-scan":
		runRemoteLSMRScan(args)
	case "lsmr-collinear-drill":
		runRemoteLSMRCollinearDrill(args)
	case "lsmr-rankdef-drill":
		runRemoteLSMRRankDefDrill(args)
	case "lsmr-list":
		runRemoteLSMRList(args)
	case "illinoisroot-solve":
		runRemoteIllinoisRootSolve(args)
	case "illinoisroot-convex-drill":
		runRemoteIllinoisRootConvexDrill(args)
	case "illinoisroot-surge-drill":
		runRemoteIllinoisRootSurgeDrill(args)
	case "illinoisroot-list":
		runRemoteIllinoisRootList(args)
	case "ahocorasick-certify":
		runRemoteAhoCorasickCertify(args)
	case "ahocorasick-probe-drill":
		runRemoteAhoCorasickProbeDrill(args)
	case "ahocorasick-ioc-drill":
		runRemoteAhoCorasickIOCDrill(args)
	case "ahocorasick-list":
		runRemoteAhoCorasickList(args)
	case "splaytree-certify":
		runRemoteSplayTreeCertify(args)
	case "splaytree-churn-drill":
		runRemoteSplayTreeChurnDrill(args)
	case "splaytree-comb-drill":
		runRemoteSplayTreeCombDrill(args)
	case "splaytree-list":
		runRemoteSplayTreeList(args)
	case "gcr-scan":
		runRemoteGCRScan(args)
	case "gcr-skew-drill":
		runRemoteGCRSkewDrill(args)
	case "gcr-stagnation-drill":
		runRemoteGCRStagnationDrill(args)
	case "gcr-list":
		runRemoteGCRList(args)
	case "aitken-solve":
		runRemoteAitkenSolve(args)
	case "aitken-slow-drill":
		runRemoteAitkenSlowDrill(args)
	case "aitken-surge-drill":
		runRemoteAitkenSurgeDrill(args)
	case "aitken-list":
		runRemoteAitkenList(args)
	case "kmp-certify":
		runRemoteKMPCertify(args)
	case "kmp-fallback-drill":
		runRemoteKMPFallbackDrill(args)
	case "kmp-desync-drill":
		runRemoteKMPDesyncDrill(args)
	case "kmp-list":
		runRemoteKMPList(args)
	case "treap-certify":
		runRemoteTreapCertify(args)
	case "treap-skew-drill":
		runRemoteTreapSkewDrill(args)
	case "treap-spine-drill":
		runRemoteTreapSpineDrill(args)
	case "treap-list":
		runRemoteTreapList(args)
	case "boyermoore-scan":
		runRemoteBoyerMooreScan(args)
	case "boyermoore-periodic-drill":
		runRemoteBoyerMoorePeriodicDrill(args)
	case "boyermoore-breach-drill":
		runRemoteBoyerMooreBreachDrill(args)
	case "boyermoore-list":
		runRemoteBoyerMooreList(args)
	case "romberg-solve":
		runRemoteRombergSolve(args)
	case "romberg-oscillatory-drill":
		runRemoteRombergOscillatoryDrill(args)
	case "romberg-surge-drill":
		runRemoteRombergSurgeDrill(args)
	case "romberg-list":
		runRemoteRombergList(args)
	case "rabinkarp-certify":
		runRemoteRabinKarpCertify(args)
	case "rabinkarp-collision-drill":
		runRemoteRabinKarpCollisionDrill(args)
	case "rabinkarp-tamper-drill":
		runRemoteRabinKarpTamperDrill(args)
	case "rabinkarp-list":
		runRemoteRabinKarpList(args)
	case "skiplist-certify":
		runRemoteSkipListCertify(args)
	case "skiplist-skew-drill":
		runRemoteSkipListSkewDrill(args)
	case "skiplist-chain-drill":
		runRemoteSkipListChainDrill(args)
	case "skiplist-list":
		runRemoteSkipListList(args)
	case "zalgorithm-scan":
		runRemoteZAlgorithmScan(args)
	case "zalgorithm-tandem-drill":
		runRemoteZAlgorithmTandemDrill(args)
	case "zalgorithm-cascade-drill":
		runRemoteZAlgorithmCascadeDrill(args)
	case "zalgorithm-list":
		runRemoteZAlgorithmList(args)
	case "simpsonquad-solve":
		runRemoteSimpsonQuadSolve(args)
	case "simpsonquad-spike-drill":
		runRemoteSimpsonQuadSpikeDrill(args)
	case "simpsonquad-surge-drill":
		runRemoteSimpsonQuadSurgeDrill(args)
	case "simpsonquad-list":
		runRemoteSimpsonQuadList(args)
	case "horspool-certify":
		runRemoteHorspoolCertify(args)
	case "horspool-shift-drill":
		runRemoteHorspoolShiftDrill(args)
	case "horspool-tamper-drill":
		runRemoteHorspoolTamperDrill(args)
	case "horspool-list":
		runRemoteHorspoolList(args)
	case "avltree-certify":
		runRemoteAVLTreeCertify(args)
	case "avltree-churn-drill":
		runRemoteAVLTreeChurnDrill(args)
	case "avltree-breach-drill":
		runRemoteAVLTreeBreachDrill(args)
	case "avltree-list":
		runRemoteAVLTreeList(args)
	case "suffixautomaton-scan":
		runRemoteSuffixAutomatonScan(args)
	case "suffixautomaton-repeat-drill":
		runRemoteSuffixAutomatonRepeatDrill(args)
	case "suffixautomaton-cascade-drill":
		runRemoteSuffixAutomatonCascadeDrill(args)
	case "suffixautomaton-list":
		runRemoteSuffixAutomatonList(args)
	case "gausskronrod-solve":
		runRemoteGaussKronrodSolve(args)
	case "gausskronrod-gradient-drill":
		runRemoteGaussKronrodGradientDrill(args)
	case "gausskronrod-breach-drill":
		runRemoteGaussKronrodBreachDrill(args)
	case "gausskronrod-list":
		runRemoteGaussKronrodList(args)
	case "sundaysearch-certify":
		runRemoteSundaySearchCertify(args)
	case "sundaysearch-shift-drill":
		runRemoteSundaySearchShiftDrill(args)
	case "sundaysearch-tamper-drill":
		runRemoteSundaySearchTamperDrill(args)
	case "sundaysearch-list":
		runRemoteSundaySearchList(args)
	case "redblack-certify":
		runRemoteRedBlackCertify(args)
	case "redblack-churn-drill":
		runRemoteRedBlackChurnDrill(args)
	case "redblack-breach-drill":
		runRemoteRedBlackBreachDrill(args)
	case "redblack-list":
		runRemoteRedBlackList(args)
	case "twoway-scan":
		runRemoteTwoWayScan(args)
	case "twoway-periodic-drill":
		runRemoteTwoWayPeriodicDrill(args)
	case "twoway-cascade-drill":
		runRemoteTwoWayCascadeDrill(args)
	case "twoway-list":
		runRemoteTwoWayList(args)
	case "clenshawcurtis-solve":
		runRemoteClenshawCurtisSolve(args)
	case "clenshawcurtis-harmonic-drill":
		runRemoteClenshawCurtisHarmonicDrill(args)
	case "clenshawcurtis-breach-drill":
		runRemoteClenshawCurtisBreachDrill(args)
	case "clenshawcurtis-list":
		runRemoteClenshawCurtisList(args)
	case "shiftor-certify":
		runRemoteShiftOrCertify(args)
	case "shiftor-drift-drill":
		runRemoteShiftOrDriftDrill(args)
	case "shiftor-tamper-drill":
		runRemoteShiftOrTamperDrill(args)
	case "shiftor-list":
		runRemoteShiftOrList(args)
	case "patriciatrie-certify":
		runRemotePatriciaTrieCertify(args)
	case "patriciatrie-depth-drill":
		runRemotePatriciaTrieDepthDrill(args)
	case "patriciatrie-breach-drill":
		runRemotePatriciaTrieBreachDrill(args)
	case "patriciatrie-list":
		runRemotePatriciaTrieList(args)
	case "bplustree-scan":
		runRemoteBPlusTreeScan(args)
	case "bplustree-split-drill":
		runRemoteBPlusTreeSplitDrill(args)
	case "bplustree-breach-drill":
		runRemoteBPlusTreeBreachDrill(args)
	case "bplustree-list":
		runRemoteBPlusTreeList(args)
	case "tanhsinh-solve":
		runRemoteTanhSinhSolve(args)
	case "tanhsinh-singularity-drill":
		runRemoteTanhSinhSingularityDrill(args)
	case "tanhsinh-breach-drill":
		runRemoteTanhSinhBreachDrill(args)
	case "tanhsinh-list":
		runRemoteTanhSinhList(args)
	case "bndm-certify":
		runRemoteBNDMCertify(args)
	case "bndm-leap-drill":
		runRemoteBNDMLeapDrill(args)
	case "bndm-tamper-drill":
		runRemoteBNDMTamperDrill(args)
	case "bndm-list":
		runRemoteBNDMList(args)
	case "aatree-certify":
		runRemoteAATreeCertify(args)
	case "aatree-split-drill":
		runRemoteAATreeSplitDrill(args)
	case "aatree-breach-drill":
		runRemoteAATreeBreachDrill(args)
	case "aatree-list":
		runRemoteAATreeList(args)
	case "kasai-scan":
		runRemoteKasaiScan(args)
	case "kasai-repeat-drill":
		runRemoteKasaiRepeatDrill(args)
	case "kasai-cascade-drill":
		runRemoteKasaiCascadeDrill(args)
	case "kasai-list":
		runRemoteKasaiList(args)
	case "gausslobatto-solve":
		runRemoteGaussLobattoSolve(args)
	case "gausslobatto-ramp-drill":
		runRemoteGaussLobattoRampDrill(args)
	case "gausslobatto-breach-drill":
		runRemoteGaussLobattoBreachDrill(args)
	case "gausslobatto-list":
		runRemoteGaussLobattoList(args)
	case "galilseiferas-certify":
		runRemoteGalilSeiferasCertify(args)
	case "galilseiferas-periodic-drill":
		runRemoteGalilSeiferasPeriodicDrill(args)
	case "galilseiferas-tamper-drill":
		runRemoteGalilSeiferasTamperDrill(args)
	case "galilseiferas-list":
		runRemoteGalilSeiferasList(args)
	case "scapegoattree-certify":
		runRemoteScapegoatTreeCertify(args)
	case "scapegoattree-rebuild-drill":
		runRemoteScapegoatTreeRebuildDrill(args)
	case "scapegoattree-breach-drill":
		runRemoteScapegoatTreeBreachDrill(args)
	case "scapegoattree-list":
		runRemoteScapegoatTreeList(args)
	case "ukkonenlcp-scan":
		runRemoteUkkonenLCPScan(args)
	case "ukkonenlcp-repeat-drill":
		runRemoteUkkonenLCPRepeatDrill(args)
	case "ukkonenlcp-cascade-drill":
		runRemoteUkkonenLCPCascadeDrill(args)
	case "ukkonenlcp-list":
		runRemoteUkkonenLCPList(args)
	case "gaussradau-solve":
		runRemoteGaussRadauSolve(args)
	case "gaussradau-surge-drill":
		runRemoteGaussRadauSurgeDrill(args)
	case "gaussradau-breach-drill":
		runRemoteGaussRadauBreachDrill(args)
	case "gaussradau-list":
		runRemoteGaussRadauList(args)
	case "apostolico-certify":
		runRemoteApostolicoCertify(args)
	case "apostolico-border-drill":
		runRemoteApostolicoBorderDrill(args)
	case "apostolico-tamper-drill":
		runRemoteApostolicoTamperDrill(args)
	case "apostolico-list":
		runRemoteApostolicoList(args)
	case "wbtree-certify":
		runRemoteWBTreeCertify(args)
	case "wbtree-rotation-drill":
		runRemoteWBTreeRotationDrill(args)
	case "wbtree-breach-drill":
		runRemoteWBTreeBreachDrill(args)
	case "wbtree-list":
		runRemoteWBTreeList(args)
	case "dc3skew-scan":
		runRemoteDC3SkewScan(args)
	case "dc3skew-mod3-drill":
		runRemoteDC3SkewMod3Drill(args)
	case "dc3skew-cascade-drill":
		runRemoteDC3SkewCascadeDrill(args)
	case "dc3skew-list":
		runRemoteDC3SkewList(args)
	case "filonquad-solve":
		runRemoteFilonQuadSolve(args)
	case "filonquad-harmonic-drill":
		runRemoteFilonQuadHarmonicDrill(args)
	case "filonquad-breach-drill":
		runRemoteFilonQuadBreachDrill(args)
	case "filonquad-list":
		runRemoteFilonQuadList(args)
	case "colussi-certify":
		runRemoteColussiCertify(args)
	case "colussi-hole-drill":
		runRemoteColussiHoleDrill(args)
	case "colussi-tamper-drill":
		runRemoteColussiTamperDrill(args)
	case "colussi-list":
		runRemoteColussiList(args)
	case "linkcuttree-certify":
		runRemoteLinkCutTreeCertify(args)
	case "linkcuttree-rotation-drill":
		runRemoteLinkCutTreeRotationDrill(args)
	case "linkcuttree-breach-drill":
		runRemoteLinkCutTreeBreachDrill(args)
	case "linkcuttree-list":
		runRemoteLinkCutTreeList(args)
	case "larssonsadakane-scan":
		runRemoteLarssonSadakaneScan(args)
	case "larssonsadakane-ties-drill":
		runRemoteLarssonSadakaneTiesDrill(args)
	case "larssonsadakane-cascade-drill":
		runRemoteLarssonSadakaneCascadeDrill(args)
	case "larssonsadakane-list":
		runRemoteLarssonSadakaneList(args)
	case "gausslaguerre-solve":
		runRemoteGaussLaguerreSolve(args)
	case "gausslaguerre-tail-drill":
		runRemoteGaussLaguerreTailDrill(args)
	case "gausslaguerre-breach-drill":
		runRemoteGaussLaguerreBreachDrill(args)
	case "gausslaguerre-list":
		runRemoteGaussLaguerreList(args)
	case "crochemoreperrin-certify":
		runRemoteCrochemorePerrinCertify(args)
	case "crochemoreperrin-shift-drill":
		runRemoteCrochemorePerrinShiftDrill(args)
	case "crochemoreperrin-tamper-drill":
		runRemoteCrochemorePerrinTamperDrill(args)
	case "crochemoreperrin-list":
		runRemoteCrochemorePerrinList(args)
	case "eulertourtree-certify":
		runRemoteEulerTourTreeCertify(args)
	case "eulertourtree-rejoin-drill":
		runRemoteEulerTourTreeRejoinDrill(args)
	case "eulertourtree-breach-drill":
		runRemoteEulerTourTreeBreachDrill(args)
	case "eulertourtree-list":
		runRemoteEulerTourTreeList(args)
	case "manbermyers-scan":
		runRemoteManberMyersScan(args)
	case "manbermyers-promotion-drill":
		runRemoteManberMyersPromotionDrill(args)
	case "manbermyers-storm-drill":
		runRemoteManberMyersStormDrill(args)
	case "manbermyers-list":
		runRemoteManberMyersList(args)
	case "gausshermite-solve":
		runRemoteGaussHermiteSolve(args)
	case "gausshermite-volatility-drill":
		runRemoteGaussHermiteVolatilityDrill(args)
	case "gausshermite-breach-drill":
		runRemoteGaussHermiteBreachDrill(args)
	case "gausshermite-list":
		runRemoteGaussHermiteList(args)
	case "simonstrings-certify":
		runRemoteSimonStringsCertify(args)
	case "simonstrings-backedge-drill":
		runRemoteSimonStringsBackEdgeDrill(args)
	case "simonstrings-tamper-drill":
		runRemoteSimonStringsTamperDrill(args)
	case "simonstrings-list":
		runRemoteSimonStringsList(args)
	case "heavyedgepath-certify":
		runRemoteHeavyEdgePathCertify(args)
	case "heavyedgepath-chain-drill":
		runRemoteHeavyEdgePathChainDrill(args)
	case "heavyedgepath-breach-drill":
		runRemoteHeavyEdgePathBreachDrill(args)
	case "heavyedgepath-list":
		runRemoteHeavyEdgePathList(args)
	case "karkkainensanders-scan":
		runRemoteKarkkainenSandersScan(args)
	case "karkkainensanders-tie-drill":
		runRemoteKarkkainenSandersTieDrill(args)
	case "karkkainensanders-storm-drill":
		runRemoteKarkkainenSandersStormDrill(args)
	case "karkkainensanders-list":
		runRemoteKarkkainenSandersList(args)
	case "gaussjacobi-solve":
		runRemoteGaussJacobiSolve(args)
	case "gaussjacobi-singularity-drill":
		runRemoteGaussJacobiSingularityDrill(args)
	case "gaussjacobi-breach-drill":
		runRemoteGaussJacobiBreachDrill(args)
	case "gaussjacobi-list":
		runRemoteGaussJacobiList(args)
	case "galilgiancarlo-certify":
		runRemoteGalilGiancarloCertify(args)
	case "galilgiancarlo-leadrun-drill":
		runRemoteGalilGiancarloLeadRunDrill(args)
	case "galilgiancarlo-tamper-drill":
		runRemoteGalilGiancarloTamperDrill(args)
	case "galilgiancarlo-list":
		runRemoteGalilGiancarloList(args)
	case "tarjanvishkin-certify":
		runRemoteTarjanVishkinCertify(args)
	case "tarjanvishkin-stretch-drill":
		runRemoteTarjanVishkinStretchDrill(args)
	case "tarjanvishkin-breach-drill":
		runRemoteTarjanVishkinBreachDrill(args)
	case "tarjanvishkin-list":
		runRemoteTarjanVishkinList(args)
	case "inducedsa-scan":
		runRemoteInducedSAScan(args)
	case "inducedsa-lmstie-drill":
		runRemoteInducedSALMSTieDrill(args)
	case "inducedsa-storm-drill":
		runRemoteInducedSAStormDrill(args)
	case "inducedsa-list":
		runRemoteInducedSAList(args)
	case "gausschebyshev-solve":
		runRemoteGaussChebyshevSolve(args)
	case "gausschebyshev-surge-drill":
		runRemoteGaussChebyshevSurgeDrill(args)
	case "gausschebyshev-breach-drill":
		runRemoteGaussChebyshevBreachDrill(args)
	case "gausschebyshev-list":
		runRemoteGaussChebyshevList(args)
	case "turbobm-certify":
		runRemoteTurboBMCertify(args)
	case "turbobm-shift-drill":
		runRemoteTurboBMShiftDrill(args)
	case "turbobm-tamper-drill":
		runRemoteTurboBMTamperDrill(args)
	case "turbobm-list":
		runRemoteTurboBMList(args)
	case "nagamochi-certify":
		runRemoteNagamochiCertify(args)
	case "nagamochi-diameter-drill":
		runRemoteNagamochiDiameterDrill(args)
	case "nagamochi-breach-drill":
		runRemoteNagamochiBreachDrill(args)
	case "nagamochi-list":
		runRemoteNagamochiList(args)
	case "duval-scan":
		runRemoteDuvalScan(args)
	case "duval-tie-drill":
		runRemoteDuvalTieDrill(args)
	case "duval-storm-drill":
		runRemoteDuvalStormDrill(args)
	case "duval-list":
		runRemoteDuvalList(args)
	case "fejer-solve":
		runRemoteFejerSolve(args)
	case "fejer-surge-drill":
		runRemoteFejerSurgeDrill(args)
	case "fejer-breach-drill":
		runRemoteFejerBreachDrill(args)
	case "fejer-list":
		runRemoteFejerList(args)
	case "ssh-upgrade-agent":
		runRemoteSSHUpgradeAgent(args)
	case "raita-certify":
		runRemoteRaitaCertify(args)
	case "raita-guard-drill":
		runRemoteRaitaGuardDrill(args)
	case "raita-breach-drill":
		runRemoteRaitaBreachDrill(args)
	case "raita-list":
		runRemoteRaitaList(args)
	case "haoorlin-certify":
		runRemoteHaoOrlinCertify(args)
	case "haoorlin-asymmetric-drill":
		runRemoteHaoOrlinAsymmetricDrill(args)
	case "haoorlin-bottleneck-drill":
		runRemoteHaoOrlinBottleneckDrill(args)
	case "haoorlin-list":
		runRemoteHaoOrlinList(args)
	case "mainlorentz-scan":
		runRemoteMainLorentzScan(args)
	case "mainlorentz-tandem-drill":
		runRemoteMainLorentzTandemDrill(args)
	case "mainlorentz-storm-drill":
		runRemoteMainLorentzStormDrill(args)
	case "mainlorentz-list":
		runRemoteMainLorentzList(args)
	case "newtoncotes-solve":
		runRemoteNewtonCotesSolve(args)
	case "newtoncotes-margin-drill":
		runRemoteNewtonCotesMarginDrill(args)
	case "newtoncotes-overcap-drill":
		runRemoteNewtonCotesOvercapDrill(args)
	case "newtoncotes-list":
		runRemoteNewtonCotesList(args)
	case "barycentric-solve":
		runRemoteBarycentricSolve(args)
	case "barycentric-elasticity-drill":
		runRemoteBarycentricElasticityDrill(args)
	case "barycentric-runge-drill":
		runRemoteBarycentricRungeDrill(args)
	case "barycentric-list":
		runRemoteBarycentricList(args)
	case "smithsearch-certify":
		runRemoteSmithSearchCertify(args)
	case "smithsearch-stride-drill":
		runRemoteSmithSearchStrideDrill(args)
	case "smithsearch-breach-drill":
		runRemoteSmithSearchBreachDrill(args)
	case "smithsearch-list":
		runRemoteSmithSearchList(args)
	case "kargerstein-certify":
		runRemoteKargerSteinCertify(args)
	case "kargerstein-margin-drill":
		runRemoteKargerSteinMarginDrill(args)
	case "kargerstein-choke-drill":
		runRemoteKargerSteinChokeDrill(args)
	case "kargerstein-list":
		runRemoteKargerSteinList(args)
	case "crochemore-scan":
		runRemoteCrochemoreScan(args)
	case "crochemore-repeat-drill":
		runRemoteCrochemoreRepeatDrill(args)
	case "crochemore-storm-drill":
		runRemoteCrochemoreStormDrill(args)
	case "crochemore-list":
		runRemoteCrochemoreList(args)
	case "remez-solve":
		runRemoteRemezSolve(args)
	case "remez-margin-drill":
		runRemoteRemezMarginDrill(args)
	case "remez-overcap-drill":
		runRemoteRemezOvercapDrill(args)
	case "remez-list":
		runRemoteRemezList(args)
	case "berryravindran-certify":
		runRemoteBerryRavindranCertify(args)
	case "berryravindran-warn-drill":
		runRemoteBerryRavindranWarnDrill(args)
	case "berryravindran-breach-drill":
		runRemoteBerryRavindranBreachDrill(args)
	case "berryravindran-list":
		runRemoteBerryRavindranList(args)
	case "gusfield-certify":
		runRemoteGusfieldCertify(args)
	case "gusfield-margin-drill":
		runRemoteGusfieldMarginDrill(args)
	case "gusfield-choke-drill":
		runRemoteGusfieldChokeDrill(args)
	case "gusfield-list":
		runRemoteGusfieldList(args)
	case "kolpakov-scan":
		runRemoteKolpakovScan(args)
	case "kolpakov-fractional-drill":
		runRemoteKolpakovFractionalDrill(args)
	case "kolpakov-storm-drill":
		runRemoteKolpakovStormDrill(args)
	case "kolpakov-list":
		runRemoteKolpakovList(args)
	case "floaterhormann-solve":
		runRemoteFloaterHormannSolve(args)
	case "floaterhormann-margin-drill":
		runRemoteFloaterHormannMarginDrill(args)
	case "floaterhormann-overcap-drill":
		runRemoteFloaterHormannOvercapDrill(args)
	case "floaterhormann-list":
		runRemoteFloaterHormannList(args)
	case "zhutakaoka-certify":
		runRemoteZhuTakaokaCertify(args)
	case "zhutakaoka-warn-drill":
		runRemoteZhuTakaokaWarnDrill(args)
	case "zhutakaoka-breach-drill":
		runRemoteZhuTakaokaBreachDrill(args)
	case "zhutakaoka-list":
		runRemoteZhuTakaokaList(args)
	case "goldbergtarjan-certify":
		runRemoteGoldbergTarjanCertify(args)
	case "goldbergtarjan-margin-drill":
		runRemoteGoldbergTarjanMarginDrill(args)
	case "goldbergtarjan-choke-drill":
		runRemoteGoldbergTarjanChokeDrill(args)
	case "goldbergtarjan-list":
		runRemoteGoldbergTarjanList(args)
	case "bannai-scan":
		runRemoteBannaiScan(args)
	case "bannai-burst-drill":
		runRemoteBannaiBurstDrill(args)
	case "bannai-storm-drill":
		runRemoteBannaiStormDrill(args)
	case "bannai-list":
		runRemoteBannaiList(args)
	case "aaa-solve":
		runRemoteAAASolve(args)
	case "aaa-margin-drill":
		runRemoteAAAMarginDrill(args)
	case "aaa-overcap-drill":
		runRemoteAAAOvercapDrill(args)
	case "aaa-list":
		runRemoteAAAList(args)
	case "fjs-certify":
		runRemoteFJSCertify(args)
	case "fjs-warn-drill":
		runRemoteFJSWarnDrill(args)
	case "fjs-breach-drill":
		runRemoteFJSBreachDrill(args)
	case "fjs-list":
		runRemoteFJSList(args)
	case "nagamochiibaraki-certify":
		runRemoteNagamochiIbarakiCertify(args)
	case "nagamochiibaraki-margin-drill":
		runRemoteNagamochiIbarakiMarginDrill(args)
	case "nagamochiibaraki-choke-drill":
		runRemoteNagamochiIbarakiChokeDrill(args)
	case "nagamochiibaraki-list":
		runRemoteNagamochiIbarakiList(args)
	case "booth-scan":
		runRemoteBoothScan(args)
	case "booth-drift-drill":
		runRemoteBoothDriftDrill(args)
	case "booth-storm-drill":
		runRemoteBoothStormDrill(args)
	case "booth-list":
		runRemoteBoothList(args)
	case "thiele-solve":
		runRemoteThieleSolve(args)
	case "thiele-margin-drill":
		runRemoteThieleMarginDrill(args)
	case "thiele-overcap-drill":
		runRemoteThieleOvercapDrill(args)
	case "thiele-list":
		runRemoteThieleList(args)
	case "reversecolussi-certify":
		runRemoteReverseColussiCertify(args)
	case "reversecolussi-warn-drill":
		runRemoteReverseColussiWarnDrill(args)
	case "reversecolussi-breach-drill":
		runRemoteReverseColussiBreachDrill(args)
	case "reversecolussi-list":
		runRemoteReverseColussiList(args)
	case "matula-certify":
		runRemoteMatulaCertify(args)
	case "matula-margin-drill":
		runRemoteMatulaMarginDrill(args)
	case "matula-choke-drill":
		runRemoteMatulaChokeDrill(args)
	case "matula-list":
		runRemoteMatulaList(args)
	case "shiloachvishkin-scan":
		runRemoteShiloachVishkinScan(args)
	case "shiloachvishkin-drift-drill":
		runRemoteShiloachVishkinDriftDrill(args)
	case "shiloachvishkin-storm-drill":
		runRemoteShiloachVishkinStormDrill(args)
	case "shiloachvishkin-list":
		runRemoteShiloachVishkinList(args)
	case "bulirschstoer-solve":
		runRemoteBulirschStoerSolve(args)
	case "bulirschstoer-margin-drill":
		runRemoteBulirschStoerMarginDrill(args)
	case "bulirschstoer-overcap-drill":
		runRemoteBulirschStoerOvercapDrill(args)
	case "bulirschstoer-list":
		runRemoteBulirschStoerList(args)
	case "tunedbm-certify":
		runRemoteTunedBMCertify(args)
	case "tunedbm-warn-drill":
		runRemoteTunedBMWarnDrill(args)
	case "tunedbm-breach-drill":
		runRemoteTunedBMBreachDrill(args)
	case "tunedbm-list":
		runRemoteTunedBMList(args)
	case "gabowmincut-certify":
		runRemoteGabowMinCutCertify(args)
	case "gabowmincut-margin-drill":
		runRemoteGabowMinCutMarginDrill(args)
	case "gabowmincut-choke-drill":
		runRemoteGabowMinCutChokeDrill(args)
	case "gabowmincut-list":
		runRemoteGabowMinCutList(args)
	case "jeuring-scan":
		runRemoteJeuringScan(args)
	case "jeuring-drift-drill":
		runRemoteJeuringDriftDrill(args)
	case "jeuring-storm-drill":
		runRemoteJeuringStormDrill(args)
	case "jeuring-list":
		runRemoteJeuringList(args)
	case "wynnepsilon-solve":
		runRemoteWynnEpsilonSolve(args)
	case "wynnepsilon-margin-drill":
		runRemoteWynnEpsilonMarginDrill(args)
	case "wynnepsilon-overcap-drill":
		runRemoteWynnEpsilonOvercapDrill(args)
	case "wynnepsilon-list":
		runRemoteWynnEpsilonList(args)
	case "apostolicogiancarlo-certify":
		runRemoteApostolicoGiancarloCertify(args)
	case "apostolicogiancarlo-warn-drill":
		runRemoteApostolicoGiancarloWarnDrill(args)
	case "apostolicogiancarlo-breach-drill":
		runRemoteApostolicoGiancarloBreachDrill(args)
	case "apostolicogiancarlo-list":
		runRemoteApostolicoGiancarloList(args)
	case "padbergrao-certify":
		runRemotePadbergRaoCertify(args)
	case "padbergrao-margin-drill":
		runRemotePadbergRaoMarginDrill(args)
	case "padbergrao-choke-drill":
		runRemotePadbergRaoChokeDrill(args)
	case "padbergrao-list":
		runRemotePadbergRaoList(args)
	case "karpmillerrosenberg-scan":
		runRemoteKMRScan(args)
	case "karpmillerrosenberg-drift-drill":
		runRemoteKMRDriftDrill(args)
	case "karpmillerrosenberg-storm-drill":
		runRemoteKMRStormDrill(args)
	case "karpmillerrosenberg-list":
		runRemoteKMRList(args)
	case "levinu-solve":
		runRemoteLevinUSolve(args)
	case "levinu-margin-drill":
		runRemoteLevinUMarginDrill(args)
	case "levinu-overcap-drill":
		runRemoteLevinUOvercapDrill(args)
	case "levinu-list":
		runRemoteLevinUList(args)
	case "breslauercolussimignosi-certify":
		runRemoteBCMCertify(args)
	case "breslauercolussimignosi-warn-drill":
		runRemoteBCMWarnDrill(args)
	case "breslauercolussimignosi-breach-drill":
		runRemoteBCMBreachDrill(args)
	case "breslauercolussimignosi-list":
		runRemoteBCMList(args)
	case "goldbergrao-certify":
		runRemoteGoldbergRaoCertify(args)
	case "goldbergrao-margin-drill":
		runRemoteGoldbergRaoMarginDrill(args)
	case "goldbergrao-choke-drill":
		runRemoteGoldbergRaoChokeDrill(args)
	case "goldbergrao-list":
		runRemoteGoldbergRaoList(args)
	case "gusfieldtandem-scan":
		runRemoteGusfieldTandemScan(args)
	case "gusfieldtandem-drift-drill":
		runRemoteGusfieldTandemDriftDrill(args)
	case "gusfieldtandem-storm-drill":
		runRemoteGusfieldTandemStormDrill(args)
	case "gusfieldtandem-list":
		runRemoteGusfieldTandemList(args)
	case "weniger-solve":
		runRemoteWenigerSolve(args)
	case "weniger-margin-drill":
		runRemoteWenigerMarginDrill(args)
	case "weniger-overcap-drill":
		runRemoteWenigerOvercapDrill(args)
	case "weniger-list":
		runRemoteWenigerList(args)
	case "colussigalil-certify":
		runRemoteColussiGalilCertify(args)
	case "colussigalil-warn-drill":
		runRemoteColussiGalilWarnDrill(args)
	case "colussigalil-breach-drill":
		runRemoteColussiGalilBreachDrill(args)
	case "colussigalil-list":
		runRemoteColussiGalilList(args)
	case "cherkasskygoldberg-certify":
		runRemoteCherkasskyGoldbergCertify(args)
	case "cherkasskygoldberg-margin-drill":
		runRemoteCherkasskyGoldbergMarginDrill(args)
	case "cherkasskygoldberg-choke-drill":
		runRemoteCherkasskyGoldbergChokeDrill(args)
	case "cherkasskygoldberg-list":
		runRemoteCherkasskyGoldbergList(args)
	case "smythrun-scan":
		runRemoteSmythRunScan(args)
	case "smythrun-drift-drill":
		runRemoteSmythRunDriftDrill(args)
	case "smythrun-storm-drill":
		runRemoteSmythRunStormDrill(args)
	case "smythrun-list":
		runRemoteSmythRunList(args)
	case "borwein-solve":
		runRemoteBorweinSolve(args)
	case "borwein-margin-drill":
		runRemoteBorweinMarginDrill(args)
	case "borwein-overcap-drill":
		runRemoteBorweinOvercapDrill(args)
	case "borwein-list":
		runRemoteBorweinList(args)
	case "crochemoreriposta-certify":
		runRemoteCrochemoreRipostaCertify(args)
	case "crochemoreriposta-warn-drill":
		runRemoteCrochemoreRipostaWarnDrill(args)
	case "crochemoreriposta-breach-drill":
		runRemoteCrochemoreRipostaBreachDrill(args)
	case "crochemoreriposta-list":
		runRemoteCrochemoreRipostaList(args)
	case "orlinmaxflow-certify":
		runRemoteOrlinMaxFlowCertify(args)
	case "orlinmaxflow-margin-drill":
		runRemoteOrlinMaxFlowMarginDrill(args)
	case "orlinmaxflow-choke-drill":
		runRemoteOrlinMaxFlowChokeDrill(args)
	case "orlinmaxflow-list":
		runRemoteOrlinMaxFlowList(args)
	case "franeksmyth-scan":
		runRemoteFranekSmythScan(args)
	case "franeksmyth-drift-drill":
		runRemoteFranekSmythDriftDrill(args)
	case "franeksmyth-storm-drill":
		runRemoteFranekSmythStormDrill(args)
	case "franeksmyth-list":
		runRemoteFranekSmythList(args)
	case "homeier-solve":
		runRemoteHomeierSolve(args)
	case "homeier-margin-drill":
		runRemoteHomeierMarginDrill(args)
	case "homeier-overcap-drill":
		runRemoteHomeierOvercapDrill(args)
	case "homeier-list":
		runRemoteHomeierList(args)
	case "twoalphabet-certify":
		runRemoteTwoAlphabetCertify(args)
	case "twoalphabet-warn-drill":
		runRemoteTwoAlphabetWarnDrill(args)
	case "twoalphabet-breach-drill":
		runRemoteTwoAlphabetBreachDrill(args)
	case "twoalphabet-list":
		runRemoteTwoAlphabetList(args)
	case "kingrao-certify":
		runRemoteKingRaoCertify(args)
	case "kingrao-margin-drill":
		runRemoteKingRaoMarginDrill(args)
	case "kingrao-choke-drill":
		runRemoteKingRaoChokeDrill(args)
	case "kingrao-list":
		runRemoteKingRaoList(args)
	case "deolindalyndon-scan":
		runRemoteDeolindaLyndonScan(args)
	case "deolindalyndon-drift-drill":
		runRemoteDeolindaLyndonDriftDrill(args)
	case "deolindalyndon-storm-drill":
		runRemoteDeolindaLyndonStormDrill(args)
	case "deolindalyndon-list":
		runRemoteDeolindaLyndonList(args)
	case "sidiw-solve":
		runRemoteSidiWSolve(args)
	case "sidiw-margin-drill":
		runRemoteSidiWMarginDrill(args)
	case "sidiw-overcap-drill":
		runRemoteSidiWOvercapDrill(args)
	case "sidiw-list":
		runRemoteSidiWList(args)
	case "crochemorerytter-certify":
		runRemoteCrochemoreRytterCertify(args)
	case "crochemorerytter-warn-drill":
		runRemoteCrochemoreRytterWarnDrill(args)
	case "crochemorerytter-breach-drill":
		runRemoteCrochemoreRytterBreachDrill(args)
	case "crochemorerytter-list":
		runRemoteCrochemoreRytterList(args)
	case "preflowpush-certify":
		runRemotePreflowPushCertify(args)
	case "preflowpush-margin-drill":
		runRemotePreflowPushMarginDrill(args)
	case "preflowpush-choke-drill":
		runRemotePreflowPushChokeDrill(args)
	case "preflowpush-list":
		runRemotePreflowPushList(args)
	case "bannaistirling-scan":
		runRemoteBannaiStirlingScan(args)
	case "bannaistirling-drift-drill":
		runRemoteBannaiStirlingDriftDrill(args)
	case "bannaistirling-storm-drill":
		runRemoteBannaiStirlingStormDrill(args)
	case "bannaistirling-list":
		runRemoteBannaiStirlingList(args)
	case "levinutransform-solve":
		runRemoteLevinUTransformSolve(args)
	case "levinutransform-margin-drill":
		runRemoteLevinUTransformMarginDrill(args)
	case "levinutransform-overcap-drill":
		runRemoteLevinUTransformOvercapDrill(args)
	case "levinutransform-list":
		runRemoteLevinUTransformList(args)
	case "galilamir-certify":
		runRemoteGalilAmirCertify(args)
	case "galilamir-warn-drill":
		runRemoteGalilAmirWarnDrill(args)
	case "galilamir-breach-drill":
		runRemoteGalilAmirBreachDrill(args)
	case "galilamir-list":
		runRemoteGalilAmirList(args)
	case "mkmflow-certify":
		runRemoteMKMFlowCertify(args)
	case "mkmflow-margin-drill":
		runRemoteMKMFlowMarginDrill(args)
	case "mkmflow-choke-drill":
		runRemoteMKMFlowChokeDrill(args)
	case "mkmflow-list":
		runRemoteMKMFlowList(args)
	case "kolpakovruns-scan":
		runRemoteKolpakovRunsScan(args)
	case "kolpakovruns-drift-drill":
		runRemoteKolpakovRunsDriftDrill(args)
	case "kolpakovruns-storm-drill":
		runRemoteKolpakovRunsStormDrill(args)
	case "kolpakovruns-list":
		runRemoteKolpakovRunsList(args)
	case "brezinshanks-solve":
		runRemoteBrezinShanksSolve(args)
	case "brezinshanks-margin-drill":
		runRemoteBrezinShanksMarginDrill(args)
	case "brezinshanks-overcap-drill":
		runRemoteBrezinShanksOvercapDrill(args)
	case "brezinshanks-list":
		runRemoteBrezinShanksList(args)
	case "vishkinwitness-certify":
		runRemoteVishkinWitnessCertify(args)
	case "vishkinwitness-warn-drill":
		runRemoteVishkinWitnessWarnDrill(args)
	case "vishkinwitness-breach-drill":
		runRemoteVishkinWitnessBreachDrill(args)
	case "vishkinwitness-list":
		runRemoteVishkinWitnessList(args)
	case "karzanovflow-certify":
		runRemoteKarzanovFlowCertify(args)
	case "karzanovflow-margin-drill":
		runRemoteKarzanovFlowMarginDrill(args)
	case "karzanovflow-choke-drill":
		runRemoteKarzanovFlowChokeDrill(args)
	case "karzanovflow-list":
		runRemoteKarzanovFlowList(args)
	case "mainlorentzruns-scan":
		runRemoteMainLorentzRunsScan(args)
	case "mainlorentzruns-drift-drill":
		runRemoteMainLorentzRunsDriftDrill(args)
	case "mainlorentzruns-storm-drill":
		runRemoteMainLorentzRunsStormDrill(args)
	case "mainlorentzruns-list":
		runRemoteMainLorentzRunsList(args)
	case "lubkinw-solve":
		runRemoteLubkinWSolve(args)
	case "lubkinw-margin-drill":
		runRemoteLubkinWMarginDrill(args)
	case "lubkinw-overcap-drill":
		runRemoteLubkinWOvercapDrill(args)
	case "lubkinw-list":
		runRemoteLubkinWList(args)
	case "coleduel-certify":
		runRemoteColeDuelCertify(args)
	case "coleduel-warn-drill":
		runRemoteColeDuelWarnDrill(args)
	case "coleduel-breach-drill":
		runRemoteColeDuelBreachDrill(args)
	case "coleduel-list":
		runRemoteColeDuelList(args)
	case "cheriyanflow-certify":
		runRemoteCheriyanFlowCertify(args)
	case "cheriyanflow-margin-drill":
		runRemoteCheriyanFlowMarginDrill(args)
	case "cheriyanflow-choke-drill":
		runRemoteCheriyanFlowChokeDrill(args)
	case "cheriyanflow-list":
		runRemoteCheriyanFlowList(args)
	case "crochemoreiliopoulos-scan":
		runRemoteCrochemoreIliopoulosScan(args)
	case "crochemoreiliopoulos-drift-drill":
		runRemoteCrochemoreIliopoulosDriftDrill(args)
	case "crochemoreiliopoulos-storm-drill":
		runRemoteCrochemoreIliopoulosStormDrill(args)
	case "crochemoreiliopoulos-list":
		runRemoteCrochemoreIliopoulosList(args)
	case "wynnrho-solve":
		runRemoteWynnRhoSolve(args)
	case "wynnrho-margin-drill":
		runRemoteWynnRhoMarginDrill(args)
	case "wynnrho-overcap-drill":
		runRemoteWynnRhoOvercapDrill(args)
	case "wynnrho-list":
		runRemoteWynnRhoList(args)
	case "breslauerduel-certify":
		runRemoteBreslauerDuelCertify(args)
	case "breslauerduel-warn-drill":
		runRemoteBreslauerDuelWarnDrill(args)
	case "breslauerduel-breach-drill":
		runRemoteBreslauerDuelBreachDrill(args)
	case "breslauerduel-list":
		runRemoteBreslauerDuelList(args)
	case "ahujaorlinflow-certify":
		runRemoteAhujaOrlinFlowCertify(args)
	case "ahujaorlinflow-margin-drill":
		runRemoteAhujaOrlinFlowMarginDrill(args)
	case "ahujaorlinflow-choke-drill":
		runRemoteAhujaOrlinFlowChokeDrill(args)
	case "ahujaorlinflow-list":
		runRemoteAhujaOrlinFlowList(args)
	case "bannaikubica-scan":
		runRemoteBannaiKubicaScan(args)
	case "bannaikubica-drift-drill":
		runRemoteBannaiKubicaDriftDrill(args)
	case "bannaikubica-storm-drill":
		runRemoteBannaiKubicaStormDrill(args)
	case "bannaikubica-list":
		runRemoteBannaiKubicaList(args)
	case "levinutrans-solve":
		runRemoteLevinUTransSolve(args)
	case "levinutrans-margin-drill":
		runRemoteLevinUTransMarginDrill(args)
	case "levinutrans-overcap-drill":
		runRemoteLevinUTransOvercapDrill(args)
	case "levinutrans-list":
		runRemoteLevinUTransList(args)
	case "galilpark-certify":
		runRemoteGalilParkCertify(args)
	case "galilpark-warn-drill":
		runRemoteGalilParkWarnDrill(args)
	case "galilpark-breach-drill":
		runRemoteGalilParkBreachDrill(args)
	case "galilpark-list":
		runRemoteGalilParkList(args)
	case "gabowscaling-certify":
		runRemoteGabowScalingCertify(args)
	case "gabowscaling-margin-drill":
		runRemoteGabowScalingMarginDrill(args)
	case "gabowscaling-choke-drill":
		runRemoteGabowScalingChokeDrill(args)
	case "gabowscaling-list":
		runRemoteGabowScalingList(args)
	case "badkobehruns-scan":
		runRemoteBadkobehRunsScan(args)
	case "badkobehruns-drift-drill":
		runRemoteBadkobehRunsDriftDrill(args)
	case "badkobehruns-storm-drill":
		runRemoteBadkobehRunsStormDrill(args)
	case "badkobehruns-list":
		runRemoteBadkobehRunsList(args)
	case "sididtrans-solve":
		runRemoteSidiDTransSolve(args)
	case "sididtrans-margin-drill":
		runRemoteSidiDTransMarginDrill(args)
	case "sididtrans-overcap-drill":
		runRemoteSidiDTransOvercapDrill(args)
	case "sididtrans-list":
		runRemoteSidiDTransList(args)
	case "crochemoregalil-certify":
		runRemoteCrochemoreGalilCertify(args)
	case "crochemoregalil-warn-drill":
		runRemoteCrochemoreGalilWarnDrill(args)
	case "crochemoregalil-breach-drill":
		runRemoteCrochemoreGalilBreachDrill(args)
	case "crochemoregalil-list":
		runRemoteCrochemoreGalilList(args)
	case "sleatortarjanflow-certify":
		runRemoteSleatorTarjanFlowCertify(args)
	case "sleatortarjanflow-margin-drill":
		runRemoteSleatorTarjanFlowMarginDrill(args)
	case "sleatortarjanflow-choke-drill":
		runRemoteSleatorTarjanFlowChokeDrill(args)
	case "sleatortarjanflow-list":
		runRemoteSleatorTarjanFlowList(args)
	case "iliopoulosruns-scan":
		runRemoteIliopoulosRunsScan(args)
	case "iliopoulosruns-drift-drill":
		runRemoteIliopoulosRunsDriftDrill(args)
	case "iliopoulosruns-storm-drill":
		runRemoteIliopoulosRunsStormDrill(args)
	case "iliopoulosruns-list":
		runRemoteIliopoulosRunsList(args)
	case "brezinskithiele-solve":
		runRemoteBrezinskiThieleSolve(args)
	case "brezinskithiele-margin-drill":
		runRemoteBrezinskiThieleMarginDrill(args)
	case "brezinskithiele-overcap-drill":
		runRemoteBrezinskiThieleOvercapDrill(args)
	case "brezinskithiele-list":
		runRemoteBrezinskiThieleList(args)
	case "gasieniecgalil-certify":
		runRemoteGasieniecGalilCertify(args)
	case "gasieniecgalil-warn-drill":
		runRemoteGasieniecGalilWarnDrill(args)
	case "gasieniecgalil-breach-drill":
		runRemoteGasieniecGalilBreachDrill(args)
	case "gasieniecgalil-list":
		runRemoteGasieniecGalilList(args)
	case "goldbergblocking-certify":
		runRemoteGoldbergBlockingCertify(args)
	case "goldbergblocking-margin-drill":
		runRemoteGoldbergBlockingMarginDrill(args)
	case "goldbergblocking-choke-drill":
		runRemoteGoldbergBlockingChokeDrill(args)
	case "goldbergblocking-list":
		runRemoteGoldbergBlockingList(args)
	case "radoszewskiruns-scan":
		runRemoteRadoszewskiRunsScan(args)
	case "radoszewskiruns-drift-drill":
		runRemoteRadoszewskiRunsDriftDrill(args)
	case "radoszewskiruns-storm-drill":
		runRemoteRadoszewskiRunsStormDrill(args)
	case "radoszewskiruns-list":
		runRemoteRadoszewskiRunsList(args)
	case "brezinskiepsilon-solve":
		runRemoteBrezinskiEpsilonSolve(args)
	case "brezinskiepsilon-margin-drill":
		runRemoteBrezinskiEpsilonMarginDrill(args)
	case "brezinskiepsilon-overcap-drill":
		runRemoteBrezinskiEpsilonOvercapDrill(args)
	case "brezinskiepsilon-list":
		runRemoteBrezinskiEpsilonList(args)
	case "karppratt-certify":
		runRemoteKarpPrattCertify(args)
	case "karppratt-warn-drill":
		runRemoteKarpPrattWarnDrill(args)
	case "karppratt-breach-drill":
		runRemoteKarpPrattBreachDrill(args)
	case "karppratt-list":
		runRemoteKarpPrattList(args)
	case "cherkasskyblocking-certify":
		runRemoteCherkasskyBlockingCertify(args)
	case "cherkasskyblocking-margin-drill":
		runRemoteCherkasskyBlockingMarginDrill(args)
	case "cherkasskyblocking-choke-drill":
		runRemoteCherkasskyBlockingChokeDrill(args)
	case "cherkasskyblocking-list":
		runRemoteCherkasskyBlockingList(args)
	case "kubicaruns-scan":
		runRemoteKubicaRunsScan(args)
	case "kubicaruns-drift-drill":
		runRemoteKubicaRunsDriftDrill(args)
	case "kubicaruns-storm-drill":
		runRemoteKubicaRunsStormDrill(args)
	case "kubicaruns-list":
		runRemoteKubicaRunsList(args)
	case "graggbulirsch-solve":
		runRemoteGraggBulirschSolve(args)
	case "graggbulirsch-margin-drill":
		runRemoteGraggBulirschMarginDrill(args)
	case "graggbulirsch-overcap-drill":
		runRemoteGraggBulirschOvercapDrill(args)
	case "graggbulirsch-list":
		runRemoteGraggBulirschList(args)
	case "simonautomaton-certify":
		runRemoteSimonAutomatonCertify(args)
	case "simonautomaton-warn-drill":
		runRemoteSimonAutomatonWarnDrill(args)
	case "simonautomaton-breach-drill":
		runRemoteSimonAutomatonBreachDrill(args)
	case "simonautomaton-list":
		runRemoteSimonAutomatonList(args)
	case "orlinscaling-certify":
		runRemoteOrlinScalingCertify(args)
	case "orlinscaling-margin-drill":
		runRemoteOrlinScalingMarginDrill(args)
	case "orlinscaling-choke-drill":
		runRemoteOrlinScalingChokeDrill(args)
	case "orlinscaling-list":
		runRemoteOrlinScalingList(args)
	case "fraenkelsquares-scan":
		runRemoteFraenkelSquaresScan(args)
	case "fraenkelsquares-drift-drill":
		runRemoteFraenkelSquaresDriftDrill(args)
	case "fraenkelsquares-storm-drill":
		runRemoteFraenkelSquaresStormDrill(args)
	case "fraenkelsquares-list":
		runRemoteFraenkelSquaresList(args)
	case "stoerneville-solve":
		runRemoteStoerNevilleSolve(args)
	case "stoerneville-margin-drill":
		runRemoteStoerNevilleMarginDrill(args)
	case "stoerneville-overcap-drill":
		runRemoteStoerNevilleOvercapDrill(args)
	case "stoerneville-list":
		runRemoteStoerNevilleList(args)
	case "crochemorelecroq-certify":
		runRemoteCrochemoreLecroqCertify(args)
	case "crochemorelecroq-warn-drill":
		runRemoteCrochemoreLecroqWarnDrill(args)
	case "crochemorelecroq-breach-drill":
		runRemoteCrochemoreLecroqBreachDrill(args)
	case "crochemorelecroq-list":
		runRemoteCrochemoreLecroqList(args)
	case "ahujaorlinradix-certify":
		runRemoteAhujaOrlinRadixCertify(args)
	case "ahujaorlinradix-margin-drill":
		runRemoteAhujaOrlinRadixMarginDrill(args)
	case "ahujaorlinradix-choke-drill":
		runRemoteAhujaOrlinRadixChokeDrill(args)
	case "ahujaorlinradix-list":
		runRemoteAhujaOrlinRadixList(args)
	case "bannaitandem-scan":
		runRemoteBannaiTandemScan(args)
	case "bannaitandem-drift-drill":
		runRemoteBannaiTandemDriftDrill(args)
	case "bannaitandem-storm-drill":
		runRemoteBannaiTandemStormDrill(args)
	case "bannaitandem-list":
		runRemoteBannaiTandemList(args)
	case "levinweniger-solve":
		runRemoteLevinWenigerSolve(args)
	case "levinweniger-margin-drill":
		runRemoteLevinWenigerMarginDrill(args)
	case "levinweniger-overcap-drill":
		runRemoteLevinWenigerOvercapDrill(args)
	case "levinweniger-list":
		runRemoteLevinWenigerList(args)
	case "colussihancart-certify":
		runRemoteColussiHancartCertify(args)
	case "colussihancart-warn-drill":
		runRemoteColussiHancartWarnDrill(args)
	case "colussihancart-breach-drill":
		runRemoteColussiHancartBreachDrill(args)
	case "colussihancart-list":
		runRemoteColussiHancartList(args)
	case "goldbergtarjanradix-certify":
		runRemoteGoldbergTarjanRadixCertify(args)
	case "goldbergtarjanradix-margin-drill":
		runRemoteGoldbergTarjanRadixMarginDrill(args)
	case "goldbergtarjanradix-choke-drill":
		runRemoteGoldbergTarjanRadixChokeDrill(args)
	case "goldbergtarjanradix-list":
		runRemoteGoldbergTarjanRadixList(args)
	case "mainlorentzsquares-scan":
		runRemoteMainLorentzSquaresScan(args)
	case "mainlorentzsquares-drift-drill":
		runRemoteMainLorentzSquaresDriftDrill(args)
	case "mainlorentzsquares-storm-drill":
		runRemoteMainLorentzSquaresStormDrill(args)
	case "mainlorentzsquares-list":
		runRemoteMainLorentzSquaresList(args)
	case "brezinskilevin-solve":
		runRemoteBrezinskiLevinSolve(args)
	case "brezinskilevin-margin-drill":
		runRemoteBrezinskiLevinMarginDrill(args)
	case "brezinskilevin-overcap-drill":
		runRemoteBrezinskiLevinOvercapDrill(args)
	case "brezinskilevin-list":
		runRemoteBrezinskiLevinList(args)
	case "reversefactor-certify":
		runRemoteReverseFactorCertify(args)
	case "reversefactor-warn-drill":
		runRemoteReverseFactorWarnDrill(args)
	case "reversefactor-breach-drill":
		runRemoteReverseFactorBreachDrill(args)
	case "reversefactor-list":
		runRemoteReverseFactorList(args)
	case "orlinlinmincost-certify":
		runRemoteOrlinLinMinCostCertify(args)
	case "orlinlinmincost-margin-drill":
		runRemoteOrlinLinMinCostMarginDrill(args)
	case "orlinlinmincost-choke-drill":
		runRemoteOrlinLinMinCostChokeDrill(args)
	case "orlinlinmincost-list":
		runRemoteOrlinLinMinCostList(args)
	case "apostolicopreparata-scan":
		runRemoteApostolicoPreparataScan(args)
	case "apostolicopreparata-drift-drill":
		runRemoteApostolicoPreparataDriftDrill(args)
	case "apostolicopreparata-storm-drill":
		runRemoteApostolicoPreparataStormDrill(args)
	case "apostolicopreparata-list":
		runRemoteApostolicoPreparataList(args)
	case "fordsidi-solve":
		runRemoteFordSidiSolve(args)
	case "fordsidi-margin-drill":
		runRemoteFordSidiMarginDrill(args)
	case "fordsidi-overcap-drill":
		runRemoteFordSidiOvercapDrill(args)
	case "fordsidi-list":
		runRemoteFordSidiList(args)
	case "allauzenraffinot-certify":
		runRemoteAllauzenRaffinotCertify(args)
	case "allauzenraffinot-warn-drill":
		runRemoteAllauzenRaffinotWarnDrill(args)
	case "allauzenraffinot-breach-drill":
		runRemoteAllauzenRaffinotBreachDrill(args)
	case "allauzenraffinot-list":
		runRemoteAllauzenRaffinotList(args)
	case "tardosmincost-certify":
		runRemoteTardosMinCostCertify(args)
	case "tardosmincost-margin-drill":
		runRemoteTardosMinCostMarginDrill(args)
	case "tardosmincost-choke-drill":
		runRemoteTardosMinCostChokeDrill(args)
	case "tardosmincost-list":
		runRemoteTardosMinCostList(args)
	case "stoyegusfield-scan":
		runRemoteStoyeGusfieldScan(args)
	case "stoyegusfield-drift-drill":
		runRemoteStoyeGusfieldDriftDrill(args)
	case "stoyegusfield-storm-drill":
		runRemoteStoyeGusfieldStormDrill(args)
	case "stoyegusfield-list":
		runRemoteStoyeGusfieldList(args)
	case "brezinskitheta-solve":
		runRemoteBrezinskiThetaSolve(args)
	case "brezinskitheta-margin-drill":
		runRemoteBrezinskiThetaMarginDrill(args)
	case "brezinskitheta-overcap-drill":
		runRemoteBrezinskiThetaOvercapDrill(args)
	case "brezinskitheta-list":
		runRemoteBrezinskiThetaList(args)
	case "wumanber-certify":
		runRemoteWuManberCertify(args)
	case "wumanber-warn-drill":
		runRemoteWuManberWarnDrill(args)
	case "wumanber-breach-drill":
		runRemoteWuManberBreachDrill(args)
	case "wumanber-list":
		runRemoteWuManberList(args)
	case "outofkilter-certify":
		runRemoteOutOfKilterCertify(args)
	case "outofkilter-margin-drill":
		runRemoteOutOfKilterMarginDrill(args)
	case "outofkilter-choke-drill":
		runRemoteOutOfKilterChokeDrill(args)
	case "outofkilter-list":
		runRemoteOutOfKilterList(args)
	case "apostolicobreslauer-scan":
		runRemoteApostolicoBreslauerScan(args)
	case "apostolicobreslauer-drift-drill":
		runRemoteApostolicoBreslauerDriftDrill(args)
	case "apostolicobreslauer-storm-drill":
		runRemoteApostolicoBreslauerStormDrill(args)
	case "apostolicobreslauer-list":
		runRemoteApostolicoBreslauerList(args)
	case "overholtprocess-solve":
		runRemoteOverholtProcessSolve(args)
	case "overholtprocess-margin-drill":
		runRemoteOverholtProcessMarginDrill(args)
	case "overholtprocess-overcap-drill":
		runRemoteOverholtProcessOvercapDrill(args)
	case "overholtprocess-list":
		runRemoteOverholtProcessList(args)
	case "commentzwalter-certify":
		runRemoteCommentzWalterCertify(args)
	case "commentzwalter-warn-drill":
		runRemoteCommentzWalterWarnDrill(args)
	case "commentzwalter-breach-drill":
		runRemoteCommentzWalterBreachDrill(args)
	case "commentzwalter-list":
		runRemoteCommentzWalterList(args)
	case "kleincyclecanceling-certify":
		runRemoteKleinCycleCancelingCertify(args)
	case "kleincyclecanceling-margin-drill":
		runRemoteKleinCycleCancelingMarginDrill(args)
	case "kleincyclecanceling-choke-drill":
		runRemoteKleinCycleCancelingChokeDrill(args)
	case "kleincyclecanceling-list":
		runRemoteKleinCycleCancelingList(args)
	case "crochemoreroutine-scan":
		runRemoteCrochemoreRoutineScan(args)
	case "crochemoreroutine-drift-drill":
		runRemoteCrochemoreRoutineDriftDrill(args)
	case "crochemoreroutine-storm-drill":
		runRemoteCrochemoreRoutineStormDrill(args)
	case "crochemoreroutine-list":
		runRemoteCrochemoreRoutineList(args)
	case "levinvtrans-solve":
		runRemoteLevinVTransSolve(args)
	case "levinvtrans-margin-drill":
		runRemoteLevinVTransMarginDrill(args)
	case "levinvtrans-overcap-drill":
		runRemoteLevinVTransOvercapDrill(args)
	case "levinvtrans-list":
		runRemoteLevinVTransList(args)
	case "baezayatesgonnet-certify":
		runRemoteBaezaYatesGonnetCertify(args)
	case "baezayatesgonnet-warn-drill":
		runRemoteBaezaYatesGonnetWarnDrill(args)
	case "baezayatesgonnet-breach-drill":
		runRemoteBaezaYatesGonnetBreachDrill(args)
	case "baezayatesgonnet-list":
		runRemoteBaezaYatesGonnetList(args)
	case "barahonatardos-certify":
		runRemoteBarahonaTardosCertify(args)
	case "barahonatardos-margin-drill":
		runRemoteBarahonaTardosMarginDrill(args)
	case "barahonatardos-choke-drill":
		runRemoteBarahonaTardosChokeDrill(args)
	case "barahonatardos-list":
		runRemoteBarahonaTardosList(args)
	case "mainlorentzmax-scan":
		runRemoteMainLorentzMaxScan(args)
	case "mainlorentzmax-drift-drill":
		runRemoteMainLorentzMaxDriftDrill(args)
	case "mainlorentzmax-storm-drill":
		runRemoteMainLorentzMaxStormDrill(args)
	case "mainlorentzmax-list":
		runRemoteMainLorentzMaxList(args)
	case "drummondlevin-solve":
		runRemoteDrummondLevinSolve(args)
	case "drummondlevin-margin-drill":
		runRemoteDrummondLevinMarginDrill(args)
	case "drummondlevin-overcap-drill":
		runRemoteDrummondLevinOvercapDrill(args)
	case "drummondlevin-list":
		runRemoteDrummondLevinList(args)
	case "myersbitvector-certify":
		runRemoteMyersBitVectorCertify(args)
	case "myersbitvector-warn-drill":
		runRemoteMyersBitVectorWarnDrill(args)
	case "myersbitvector-breach-drill":
		runRemoteMyersBitVectorBreachDrill(args)
	case "myersbitvector-list":
		runRemoteMyersBitVectorList(args)
	case "weintraubcyclecanceling-certify":
		runRemoteWeintraubCycleCertify(args)
	case "weintraubcyclecanceling-margin-drill":
		runRemoteWeintraubCycleMarginDrill(args)
	case "weintraubcyclecanceling-choke-drill":
		runRemoteWeintraubCycleChokeDrill(args)
	case "weintraubcyclecanceling-list":
		runRemoteWeintraubCycleList(args)
	case "fraenkelsimpson-scan":
		runRemoteFraenkelSimpsonScan(args)
	case "fraenkelsimpson-drift-drill":
		runRemoteFraenkelSimpsonDriftDrill(args)
	case "fraenkelsimpson-storm-drill":
		runRemoteFraenkelSimpsonStormDrill(args)
	case "fraenkelsimpson-list":
		runRemoteFraenkelSimpsonList(args)
	case "homeierjtrans-solve":
		runRemoteHomeierJTransSolve(args)
	case "homeierjtrans-margin-drill":
		runRemoteHomeierJTransMarginDrill(args)
	case "homeierjtrans-overcap-drill":
		runRemoteHomeierJTransOvercapDrill(args)
	case "homeierjtrans-list":
		runRemoteHomeierJTransList(args)
	case "-h", "--help", "help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n", sub)
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `RawXForge Control Plane CLI (FIRST PRINCIPLE LAB, LLC)
Usage:
  rawxforge serve [--data-dir ./var/rawxforge] [--http-addr 127.0.0.1:8080] [--addr 127.0.0.1:8080] [--allow-local-fixtures]
  rawxforge bootstrap-admin --data-dir DIR --setup-token TOK --email EMAIL --password PW [--name NAME] [--org ORG]
  rawxforge doctor [--rawgo-root ../..]
  rawxforge verify-boundaries [--rawgo-root ../..] [--app-root .]
  rawxforge mint-agent-token [--server-id srv_prod_01]
  rawxforge reconcile --data-dir DIR
  rawxforge export --data-dir DIR --org-id ORG_ID --email USER_EMAIL --password PW --out export.tar.gz
  rawxforge qualify [--frameworks nexosjs,rawnode] [--rpc-addr HOST:PORT --raw-token TOK --cert-file PEM] [--merge-into config/qualification_evidence.v1.json]
  rawxforge build-agent [--arch amd64|arm64] [--out ./bin/rawxforge-agent-linux-amd64]
  rawxforge bootstrap-kit [--server-id srv_vps_01] [--name hostinger-vps] [--arch amd64|arm64] --token-sha256 HEX [--builder-pub-hex HEX]
  rawxforge ssh-provision --data-dir DIR --org-id ORG_ID --email EMAIL --password PW --ssh USER@HOST [--ssh-port 22] [--identity-file KEY] [--arch auto|amd64|arm64]
  rawxforge token-mint [--server URL | --data-dir DIR] --org-id ORG_ID --email EMAIL --password PW [--code OTP] --name NAME [--role operator] [--ttl-days 30]
  rawxforge deploy --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--branch main] [--commit SHA] [--canary 25] [--wait]
  rawxforge canary --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--weight 50 | --promote | --abort]
  rawxforge env-set --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --key KEY --value VAL [--restart]
  rawxforge restart --server URL --token TOK --org-id ORG_ID --env-id ENV_ID
  rawxforge app-logs --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--lines 80]
  rawxforge rollback --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--target-release-id REL_ID] [--wait]
  rawxforge logs --server URL --token TOK --org-id ORG_ID --op-id OP_ID [--follow]
  rawxforge backup --server URL --token TOK --org-id ORG_ID --env-id ENV_ID
  rawxforge restore --server URL --token TOK --org-id ORG_ID --backup-id BKP_ID --env-id ENV_ID
  rawxforge snapshot --data-dir DIR --passphrase PASS --out rawxforge.rfdr
  rawxforge snapshot-restore --in rawxforge.rfdr --target-data-dir DIR --passphrase PASS
  rawxforge self-host-kit [--domain forge.example.com] [--listen-addr 127.0.0.1:8090] --out rawxforge-self-host-kit.tar.gz
  rawxforge backing-create --server URL --token TOK --org-id ORG_ID --server-id SRV_ID --name NAME --engine redis|sqlite [--env-id ENV_ID]
  rawxforge backing-snapshot --server URL --token TOK --org-id ORG_ID --backing-id BVC_ID
  rawxforge backing-rotate --server URL --token TOK --org-id ORG_ID --backing-id BVC_ID [--restart]
  rawxforge cluster-pool --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --servers SRV_2,SRV_3 [--batch-size 1]
  rawxforge cluster-probe --server URL --token TOK --org-id ORG_ID --env-id ENV_ID
  rawxforge smtp-config --server URL --token TOK --org-id ORG_ID --mode smtp|capture [--host HOST --port 587 --tls starttls_required --username USER --password PW --from EMAIL]
  rawxforge smtp-test --server URL --token TOK --org-id ORG_ID [--to EMAIL]
  rawxforge billing-gateway --server URL --token TOK --org-id ORG_ID --provider stripe|lemonsqueezy|deterministic --mode sandbox|live [--secret WHSEC]
  rawxforge acme-issue --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --domain DOM [--issuer acme_local_ca|acme_directory] [--challenge http-01|tls-alpn-01|dns-01] [--directory-url URL]
  rawxforge acme-renew-due --server URL --token TOK --org-id ORG_ID [--within-hours 720]
  rawxforge s3-config --server URL --token TOK --org-id ORG_ID --provider s3|r2|minio|b2|spaces --endpoint URL --bucket BUCKET --access-key AK --secret-key SK [--vhost] [--auto-replicate]
  rawxforge s3-replicate --server URL --token TOK --org-id ORG_ID --backup-id BKP_ID
  rawxforge preview-policy --server URL --token TOK --org-id ORG_ID --service-id SVC_ID [--enabled=true] [--domain-template pr-{number}.{base_domain}] [--auto-tls] [--copy-vars]
  rawxforge provider-connect --server URL --token TOK --org-id ORG_ID --type digitalocean|hetzner|vultr --name NAME --api-token TOK [--api-url URL]
  rawxforge server-provision --server URL --token TOK --org-id ORG_ID --provider-conn-id PRV_ID --name NAME [--region nbg1] [--size cx22] [--image ubuntu-24-04-x64]
  rawxforge edge-shield --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--rps 50] [--burst 100] [--allow-cidrs CIDR,...] [--deny-cidrs CIDR,...] [--max-body-mb 16] [--waf]
  rawxforge l4-route-add --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --proto tcp|udp [--listen 127.0.0.1:0] [--target HOST:PORT] [--name NAME]
  rawxforge run-task --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --cmd BIN [--args "arg1 arg2"] [--timeout 30]
  rawxforge probe-add --server URL --token TOK --org-id ORG_ID --name NAME --target URL_OR_ADDR [--kind http|https|tcp] [--expect SUBSTR] [--warn-days 14]
  rawxforge probe-run --server URL --token TOK --org-id ORG_ID
  rawxforge metrics-token-mint --server URL --token TOK --org-id ORG_ID [--name "Prometheus Scraper"]
  rawxforge sso-config --server URL --token TOK --org-id ORG_ID --slug okta --issuer URL --client-id ID [--client-secret SEC] [--domains example.com] [--groups "admins=admin,devs=operator"] [--default-role viewer]
  rawxforge sbom-export --server URL --token TOK --org-id ORG_ID --release-id REL_ID [--format cyclonedx|spdx|dsse|summary]
  rawxforge maintenance --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--title TITLE] [--message MSG] [--retry-after 60] [--bypass-cidrs CIDR,...]
  rawxforge status-page --server URL --token TOK --org-id ORG_ID [--enabled=true] [--title TITLE] [--announcement MSG] [--state operational|maintenance|degraded]
  rawxforge retention-config --server URL --token TOK --org-id ORG_ID [--enabled=true] [--keep-last 7] [--max-age-days 30] [--prune-s3=true] [--auto-backup-hours 24]
  rawxforge retention-run --server URL --token TOK --org-id ORG_ID [--force-backup]
  rawxforge canary-policy --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--steps 10,50,100] [--min-samples 5] [--max-error-rate 0.05] [--max-p95-ms 500] [--auto-rollback=true]
  rawxforge canary-evaluate --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--samples 6]
  rawxforge secret-rotate --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --key KEY [--grace-minutes 60] [--prefix pfx_] [--restart=true]
  rawxforge edge-cache --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--ttl 30] [--swr 60] [--stale-if-error 300] [--paths /,/assets] [--purge-on-cutover=true]
  rawxforge cache-purge --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--prefix /assets]
  rawxforge compliance-export --server URL --token TOK --org-id ORG_ID [--out compliance-pack.json]
  rawxforge flag-set --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --key KEY [--enabled=true] [--kill-switch=false] [--rollout 100] [--attr tier --values enterprise]
  rawxforge flag-eval --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--subject usr_1] [--attrs tier=enterprise] [--keys KEY1,KEY2]
  rawxforge guardrail-policy --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--freeze=false] [--require-approval=true] [--approvals 1]
  rawxforge approval-decide --server URL --token TOK --org-id ORG_ID --approval-id APR_ID --decision approve|reject [--reason MSG]
  rawxforge server-drain --server URL --token TOK --org-id ORG_ID --server-id SRV_ID [--reason MSG] [--wait-ms 1500]
  rawxforge server-uncordon --server URL --token TOK --org-id ORG_ID --server-id SRV_ID
  rawxforge anomaly-scan --server URL --token TOK --org-id ORG_ID [--z-warn 3.0] [--z-crit 4.5]
  rawxforge shadow-mirror --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--shadow-release REL_ID] [--target-url URL] [--sample-pct 25]
  rawxforge cron-add --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --name NAME --expr "*/15 * * * *" --cmd CMD [--args "..."] [--tz UTC]
  rawxforge cron-run --server URL --token TOK --org-id ORG_ID --cron-id CRN_ID
  rawxforge mesh-cert-issue --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--ttl-hours 24]
  rawxforge finops-budget --server URL --token TOK --org-id ORG_ID --budget-minor 5000 [--alert-pct 80] [--bonus-compute-hours 0]
  rawxforge finops-report --server URL --token TOK --org-id ORG_ID
  rawxforge waf-policy --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--mode enforce|monitor] [--threshold 40] [--exclude XSS,SQLI] [--allow-ips CIDR,...]
  rawxforge waf-events --server URL --token TOK --org-id ORG_ID
  rawxforge resilience-policy --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--max-in-flight 64] [--consecutive-failures 5] [--cooldown-ms 10000]
  rawxforge db-migrate --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --version VER --name NAME --up-sql SQL [--cmd CMD] [--allow-destructive] [--execute-now]
  rawxforge db-migrations --server URL --token TOK --org-id ORG_ID
  rawxforge jit-request --server URL --token TOK --org-id ORG_ID --role admin|operator --ticket INC-1 --reason "..." [--ttl-min 30] [--break-glass]
  rawxforge jit-approve --server URL --token TOK --org-id ORG_ID --grant-id JIT_ID
  rawxforge jit-revoke --server URL --token TOK --org-id ORG_ID --grant-id JIT_ID
  rawxforge trace-policy --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--sample-pct 25] [--slow-ms 120] [--always-errors=true]
  rawxforge trace-list --server URL --token TOK --org-id ORG_ID
  rawxforge wasm-plugin --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--name NAME] [--preset header_stamp|require_gate_header|canary_redirect] [--max-fuel 50000]
  rawxforge drift-scan --server URL --token TOK --org-id ORG_ID
  rawxforge drift-heal --server URL --token TOK --org-id ORG_ID
  rawxforge pqc-attest --server URL --token TOK --org-id ORG_ID --release-id REL_ID [--rotate-key]
  rawxforge pqc-list --server URL --token TOK --org-id ORG_ID
  rawxforge raft-init --server URL --token TOK --org-id ORG_ID [--name NAME] [--voters cp-iad-1=us-east,cp-ewr-2=us-northeast,cp-sfo-3=us-west]
  rawxforge raft-action --server URL --token TOK --org-id ORG_ID --action elect_leader|isolate_peer|reconnect_peer|propose_fenced_op|compact_snapshot [--target NODE_ID] [--resource RES] [--summary MSG]
  rawxforge raft-status --server URL --token TOK --org-id ORG_ID
  rawxforge chaos-start --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--name NAME] [--fault latency|http_status|packet_loss] [--seed 42] [--prob 0.5] [--latency-ms 85] [--http-status 503] [--duration-sec 300] [--max-faults 25]
  rawxforge chaos-abort --server URL --token TOK --org-id ORG_ID --gameday-id GD_ID
  rawxforge chaos-list --server URL --token TOK --org-id ORG_ID
  rawxforge egress-policy --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--mode enforce|audit_only] [--domains api.stripe.com,*.github.com] [--ports 80,443] [--block-metadata=true]
  rawxforge egress-verify --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --target URL [--resolve-dns]
  rawxforge profile-capture --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--focus goroutine|heap|cpu] [--cpu-ms 80] [--max-depth 12]
  rawxforge profile-list --server URL --token TOK --org-id ORG_ID
  rawxforge geodns-policy --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--latency-bias 85] [--endpoints "us-east=iad.edge.local=100=11,eu-central=fra.edge.local=100=14,ap-northeast=nrt.edge.local=100=18"]
  rawxforge geodns-simulate --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --client-region eu-central
  rawxforge geodns-evacuate --server URL --token TOK --org-id ORG_ID --env-id ENV_ID --region eu-central [--evacuated=true] [--reason MSG]
  rawxforge enclave-attest --server URL --token TOK --org-id ORG_ID --server-id SRV_ID [--profile tpm2-quote|sev-snp|tdx] [--pin-baseline]
  rawxforge enclave-list --server URL --token TOK --org-id ORG_ID
  rawxforge cdc-config --server URL --token TOK --org-id ORG_ID [--enabled=true] [--webhook-fanout=true]
  rawxforge cdc-emit --server URL --token TOK --org-id ORG_ID --entity-type TYPE --entity-id ID [--op INSERT|UPDATE|DELETE] [--summary MSG]
  rawxforge cdc-checkpoint --server URL --token TOK --org-id ORG_ID --consumer ID --ack-seq SEQ
  rawxforge cdc-replay --server URL --token TOK --org-id ORG_ID [--entity-type TYPE] [--up-to-seq SEQ]
  rawxforge cdc-status --server URL --token TOK --org-id ORG_ID
  rawxforge autoscaler-policy --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--enabled=true] [--min 2] [--max 8] [--target-p95 100] [--target-inflight 12] [--target-lag 20]
  rawxforge autoscaler-eval --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--p95-ms 240] [--inflight 36] [--queue-lag 90]
  rawxforge autoscaler-list --server URL --token TOK --org-id ORG_ID
  rawxforge privacy-policy --server URL --token TOK --org-id ORG_ID [--enabled=true] [--mode tokenize_hmac|mask] [--k 5] [--max-eps 4.0] [--per-eps 0.25]
  rawxforge privacy-scrub --server URL --token TOK --org-id ORG_ID --payload TEXT [--raw-metric 100] [--cohort 12] [--server-id SRV_ID]
  rawxforge privacy-status --server URL --token TOK --org-id ORG_ID
  rawxforge policy-bundle --server URL --token TOK --org-id ORG_ID [--bundle-id ID] [--version v1.0.0] [--source DATALOG] [--enabled=true]
  rawxforge policy-eval --server URL --token TOK --org-id ORG_ID [--action deploy] [--resource env:production/api] [--role admin] [--env-kind production] [--pqc] [--enclave] [--egress] [--public-cidr]
  rawxforge policy-status --server URL --token TOK --org-id ORG_ID
  rawxforge crdt-mutate --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--replica ID] [--kind set_register|add_set|remove_set|inc_counter|toggle_partition] [--key KEY] [--value VAL] [--delta 1] [--partitioned=false]
  rawxforge crdt-sync --server URL --token TOK --org-id ORG_ID --env-id ENV_ID
  rawxforge crdt-list --server URL --token TOK --org-id ORG_ID
  rawxforge sandbox-profile --server URL --token TOK --org-id ORG_ID --server-id SRV_ID [--enabled=true] [--mode enforce|audit_only] [--auto-quarantine=true] [--release-quarantine]
  rawxforge sandbox-audit --server URL --token TOK --org-id ORG_ID --server-id SRV_ID [--workload app-worker] [--category syscall|exec|file_write|net_connect] [--syscall ptrace] [--path /etc/shadow] [--port 443]
  rawxforge sandbox-list --server URL --token TOK --org-id ORG_ID
  rawxforge zkp-audit --server URL --token TOK --org-id ORG_ID [--min-buffer 25000] [--range-bits 22]
  rawxforge zkp-verify --server URL --token TOK --org-id ORG_ID --audit-id ZKP_ID
  rawxforge zkp-list --server URL --token TOK --org-id ORG_ID
  rawxforge ceremony-start --server URL --token TOK --org-id ORG_ID [--name NAME] [--threshold 3] [--total 4] [--custodians ID1,ID2,ID3,ID4]
  rawxforge ceremony-contribute --server URL --token TOK --org-id ORG_ID --ceremony-id CER_ID [--custodian ID|quorum_auto] [--simulate-equivocator ID]
  rawxforge ceremony-list --server URL --token TOK --org-id ORG_ID
  rawxforge saga-execute --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--name NAME] [--fail-step STEP_ID]
  rawxforge saga-replay --server URL --token TOK --org-id ORG_ID --saga-id SAGA_ID
  rawxforge saga-list --server URL --token TOK --org-id ORG_ID
  rawxforge olap-ingest --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--count 480]
  rawxforge olap-query --server URL --token TOK --org-id ORG_ID [--group-by service|region|route|status_code] [--service SVC] [--region REG] [--min-latency-ms 0]
  rawxforge olap-status --server URL --token TOK --org-id ORG_ID
  rawxforge fhe-meter --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--epoch ID] [--compute-min 180] [--egress-gb 14] [--reqs-10k 65]
  rawxforge fhe-unseal --server URL --token TOK --org-id ORG_ID
  rawxforge fhe-status --server URL --token TOK --org-id ORG_ID
  rawxforge wasm-component-deploy --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--name NAME] [--preset wit_header_guard|wit_kv_rate_gate|wit_unauthorized_net] [--caps CSV] [--max-fuel 25000] [--deterministic-restore=true]
  rawxforge wasm-component-invoke --server URL --token TOK --org-id ORG_ID --env-id ENV_ID [--path /api/v1/orders] [--header-token TOK] [--probe-fs PATH]
  rawxforge wasm-component-list --server URL --token TOK --org-id ORG_ID
  rawxforge causal-correlate --server URL --token TOK --org-id ORG_ID [--service NAME] [--scenario db_migration_lock|bad_canary_release|waf_false_positive] [--slo 99.9] [--fast-errors 230] [--p95-ms 345]
  rawxforge causal-list --server URL --token TOK --org-id ORG_ID
  rawxforge sudo-key-enroll --server URL --token TOK --org-id ORG_ID [--label "YubiKey 5 FIPS"]
  rawxforge sudo-quorum-request --server URL --token TOK --org-id ORG_ID [--action vault.master.rotate] [--target env:production] [--reason MSG] [--required 2] [--hardware-sign=true]
  rawxforge sudo-quorum-approve --server URL --token TOK --org-id ORG_ID --request-id DCR_ID [--hardware-sign=true]
  rawxforge sudo-quorum-list --server URL --token TOK --org-id ORG_ID
  rawxforge erasure-encode --server URL --token TOK --org-id ORG_ID [--label NAME] [--k 4] [--m 2] [--payload TEXT]
  rawxforge erasure-fault --server URL --token TOK --org-id ORG_ID --vault-id ERS_ID [--shards 0,4] [--mode bitrot|outage]
  rawxforge erasure-heal --server URL --token TOK --org-id ORG_ID --vault-id ERS_ID
  rawxforge erasure-list --server URL --token TOK --org-id ORG_ID
  rawxforge ltl-check --server URL --token TOK --org-id ORG_ID [--env-id ENV_ID] [--release NAME] [--preset safe_fenced_canary|unauthenticated_public_route|unfenced_dual_leader|unbounded_retry_starvation]
  rawxforge ltl-list --server URL --token TOK --org-id ORG_ID
  rawxforge pir-screen --server URL --token TOK --org-id ORG_ID [--secret-id SEC_ID | --candidate PW] [--label NAME] [--mode xor_2server_it_pir|paillier_1server_he_pir]
  rawxforge pir-add-breach --server URL --token TOK --org-id ORG_ID [--digest-hex SHA256 | --sample PW]
  rawxforge pir-list --server URL --token TOK --org-id ORG_ID
  rawxforge spot-auction-run --server URL --token TOK --org-id ORG_ID [--label NAME] [--workload NAME --valuation 3.80 --slots 2 --anti-affinity=true]
  rawxforge spot-auction-verify --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge spot-auction-list --server URL --token TOK --org-id ORG_ID
  rawxforge tlog-append --server URL --token TOK --org-id ORG_ID [--domain release.attestation] [--subject ID] [--payload TEXT]
  rawxforge tlog-prove --server URL --token TOK --org-id ORG_ID [--first-size N] [--second-size M]
  rawxforge tlog-gossip-audit --server URL --token TOK --org-id ORG_ID [--quorum 2] [--inject-split-view=false]
  rawxforge tlog-list --server URL --token TOK --org-id ORG_ID
  rawxforge psi-analyze --server URL --token TOK --org-id ORG_ID [--preset marketplace_attribution_join|k_anonymity_singleton_guard] [--min-k 3]
  rawxforge psi-list --server URL --token TOK --org-id ORG_ID
  rawxforge twin-simulate --server URL --token TOK --org-id ORG_ID [--label NAME] [--rps 220] [--replicas 4] [--partition=false] [--seed 424242]
  rawxforge twin-compare --server URL --token TOK --org-id ORG_ID [--rps 240] [--seed 424242]
  rawxforge twin-list --server URL --token TOK --org-id ORG_ID
  rawxforge repro-verify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--label NAME] [--require-stripped=false]
  rawxforge repro-drift-test --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--label NAME]
  rawxforge repro-list --server URL --token TOK --org-id ORG_ID
  rawxforge smt-prove --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset zero_trust_hardened|shadowed_public_db_ingress|wildcard_iam_escalation]
  rawxforge smt-list --server URL --token TOK --org-id ORG_ID
  rawxforge oram-put --server URL --token TOK --org-id ORG_ID [--secret-id SEC_ID | --value TEXT] [--label NAME]
  rawxforge oram-read --server URL --token TOK --org-id ORG_ID --label NAME
  rawxforge oram-benchmark --server URL --token TOK --org-id ORG_ID [--slots 32] [--trials 640]
  rawxforge oram-list --server URL --token TOK --org-id ORG_ID
  rawxforge wasserstein-gate --server URL --token TOK --org-id ORG_ID [--release NAME] [--preset healthy_canary_shift|bimodal_lock_convoy_regression] [--budget-ms 35]
  rawxforge wasserstein-list --server URL --token TOK --org-id ORG_ID
  rawxforge petri-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset ordered_db_cache_app_cutover]
  rawxforge petri-deadlock-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge petri-leak-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge petri-list --server URL --token TOK --org-id ORG_ID
  rawxforge absinterp-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset clamped_hysteresis_autoscaler|unclamped_zero_divisor_autoscaler|oscillating_gain_instability]
  rawxforge absinterp-list --server URL --token TOK --org-id ORG_ID
  rawxforge garbled-auction --server URL --token TOK --org-id ORG_ID [--label NAME] [--preset competitive_baremetal_reserve_clear|sub_reserve_collusion_reject]
  rawxforge garbled-tamper-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge garbled-list --server URL --token TOK --org-id ORG_ID
  rawxforge sketch-ddos-scan --server URL --token TOK --org-id ORG_ID [--label NAME] [--preset organic_multi_tenant_traffic]
  rawxforge sketch-flood-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge sketch-carpet-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge sketch-list --server URL --token TOK --org-id ORG_ID
  rawxforge datalog-prove --server URL --token TOK --org-id ORG_ID [--label NAME] [--preset transitive_jit_delegation_allow]
  rawxforge datalog-deny-drill --server URL --token TOK --org-id ORG_ID [--preset suspended_principal_stratified_deny|sod_toxic_combination_block]
  rawxforge datalog-list --server URL --token TOK --org-id ORG_ID
  rawxforge egraph-optimize --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset redundant_waf_regex_and_route_chain|multi_region_header_canary_router|already_minimal_fastpath]
  rawxforge egraph-list --server URL --token TOK --org-id ORG_ID
  rawxforge timedauto-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset fenced_grace_disjoint_lease]
  rawxforge timedauto-skew-drill --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset premature_failover_clock_skew_overlap|grace_drain_sla_breach]
  rawxforge timedauto-list --server URL --token TOK --org-id ORG_ID
  rawxforge tda-detect --server URL --token TOK --org-id ORG_ID [--label NAME] [--preset steady_contractible_cloud]
  rawxforge tda-loop-drill --server URL --token TOK --org-id ORG_ID [--label NAME] [--preset phase_coupled_limit_cycle_oscillation|bimodal_cluster_bifurcation]
  rawxforge tda-list --server URL --token TOK --org-id ORG_ID
  rawxforge sessiontype-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset well_typed_three_party_cutover]
  rawxforge sessiontype-desync-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sessiontype-projection-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sessiontype-list --server URL --token TOK --org-id ORG_ID
  rawxforge kat-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset equivalent_zero_trust_vlan_refactoring]
  rawxforge kat-bypass-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kat-loop-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kat-list --server URL --token TOK --org-id ORG_ID
  rawxforge ddl-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--setpoint-c 76]
  rawxforge ddl-overshoot-drill --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset delayed_polling_thermal_overshoot|rack_breaker_inrush_cascade]
  rawxforge ddl-list --server URL --token TOK --org-id ORG_ID
  rawxforge matrixprofile-detect --server URL --token TOK --org-id ORG_ID [--label NAME] [--window-m 20]
  rawxforge matrixprofile-discord-drill --server URL --token TOK --org-id ORG_ID [--label NAME] [--preset amplitude_masked_gc_stall_discord|microburst_retry_harmonic_shift]
  rawxforge matrixprofile-list --server URL --token TOK --org-id ORG_ID
  rawxforge seplogic-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset disjoint_co_located_tenant_frames]
  rawxforge seplogic-alias-drill --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset aliased_shm_and_socket_double_claim|dangling_volume_handle_after_decommission]
  rawxforge seplogic-list --server URL --token TOK --org-id ORG_ID
  rawxforge cic-verify --server URL --token TOK --org-id ORG_ID [--label NAME] [--preset certified_dependent_quorum_witness]
  rawxforge cic-forgery-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge cic-paradox-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge cic-list --server URL --token TOK --org-id ORG_ID
  rawxforge cbf-filter --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset boundary_oom_minimally_invasive_clamp|nominal_interior_pass_through]
  rawxforge cbf-infeasible-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cbf-list --server URL --token TOK --org-id ORG_ID
  rawxforge koopman-forecast --server URL --token TOK --org-id ORG_ID [--label NAME] [--preset damped_attractor_stable_spectrum|supercritical_hopf_queue_runaway]
  rawxforge koopman-flutter-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge koopman-list --server URL --token TOK --org-id ORG_ID
  rawxforge rg-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset expand_contract_fenced_non_interference]
  rawxforge rg-interference-drill --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset destructive_column_drop_mid_cutover|unstabilized_autoscaler_scale_to_zero]
  rawxforge rg-list --server URL --token TOK --org-id ORG_ID
  rawxforge hott-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset commuting_cubical_pushout_diamond]
  rawxforge hott-obstruction-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hott-holonomy-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hott-list --server URL --token TOK --org-id ORG_ID
  rawxforge mpc-optimize --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset anticipation_spike_smooth_prewarm|tight_slew_thermal_corridor_clamp]
  rawxforge mpc-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge mpc-list --server URL --token TOK --org-id ORG_ID
  rawxforge waveletrg-scan --server URL --token TOK --org-id ORG_ID [--label NAME] [--preset ergodic_poisson_short_range_flow|long_range_hurst_syn_flood_persistence]
  rawxforge waveletrg-cascade-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge waveletrg-list --server URL --token TOK --org-id ORG_ID
  rawxforge mpst-compile --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset realizable_three_party_canary_cutover]
  rawxforge mpst-blind-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge mpst-orphan-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge mpst-list --server URL --token TOK --org-id ORG_ID
  rawxforge linearlogic-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--preset certified_linear_rotation_handoff]
  rawxforge linearlogic-double-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge linearlogic-leak-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge linearlogic-list --server URL --token TOK --org-id ORG_ID
  rawxforge hinf-synthesize --server URL --token TOK --org-id ORG_ID [--name NAME] [--gamma-budget 1.35]
  rawxforge hinf-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hinf-list --server URL --token TOK --org-id ORG_ID
  rawxforge sheaf-verify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sheaf-mtu-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sheaf-h1-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sheaf-list --server URL --token TOK --org-id ORG_ID
  rawxforge hyperprop-verify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hyperprop-timing-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hyperprop-oracle-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hyperprop-list --server URL --token TOK --org-id ORG_ID
  rawxforge relalg-verify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge relalg-projection-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge relalg-cartesian-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge relalg-list --server URL --token TOK --org-id ORG_ID
  rawxforge hjireach-verify --server URL --token TOK --org-id ORG_ID [--name NAME] [--disturb-d 0.22]
  rawxforge hjireach-saddle-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hjireach-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hjireach-list --server URL --token TOK --org-id ORG_ID
  rawxforge roughpath-scan --server URL --token TOK --org-id ORG_ID [--label NAME] [--regime-cap 0.55]
  rawxforge roughpath-levy-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge roughpath-break-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge roughpath-list --server URL --token TOK --org-id ORG_ID
  rawxforge vcgmech-clear --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge vcgmech-shade-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge vcgmech-deficit-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge vcgmech-list --server URL --token TOK --org-id ORG_ID
  rawxforge byzquorum-verify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge byzquorum-fragile-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge byzquorum-split-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge byzquorum-list --server URL --token TOK --org-id ORG_ID
  rawxforge dpor-verify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge dpor-race-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge dpor-stale-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge dpor-list --server URL --token TOK --org-id ORG_ID
  rawxforge conformal-scan --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge conformal-drift-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge conformal-collapse-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge conformal-list --server URL --token TOK --org-id ORG_ID
  rawxforge farkas-certify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge farkas-infeasible-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge farkas-unbounded-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge farkas-list --server URL --token TOK --org-id ORG_ID
  rawxforge ramadge-synthesize --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge ramadge-trim-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge ramadge-unctrl-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge ramadge-list --server URL --token TOK --org-id ORG_ID
  rawxforge sos-certify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sos-singular-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sos-counterexample-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sos-list --server URL --token TOK --org-id ORG_ID
  rawxforge eprocess-gate --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge eprocess-drift-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge eprocess-reject-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge eprocess-list --server URL --token TOK --org-id ORG_ID
  rawxforge coalition-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge coalition-leastcore-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge coalition-defect-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge coalition-list --server URL --token TOK --org-id ORG_ID
  rawxforge prismmdp-verify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge prismmdp-adversary-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge prismmdp-violate-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge prismmdp-list --server URL --token TOK --org-id ORG_ID
  rawxforge stl-verify --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge stl-graze-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge stl-violate-drill --server URL --token TOK --org-id ORG_ID [--label NAME]
  rawxforge stl-list --server URL --token TOK --org-id ORG_ID
  rawxforge hawkes-analyze --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hawkes-near-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hawkes-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge hawkes-list --server URL --token TOK --org-id ORG_ID
  rawxforge galeshapley-match --server URL --token TOK --org-id ORG_ID [--name NAME] [--host-proposing=false]
  rawxforge galeshapley-shortfall-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge galeshapley-blocking-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge galeshapley-list --server URL --token TOK --org-id ORG_ID
  rawxforge meanfield-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge meanfield-congest-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge meanfield-herd-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge meanfield-list --server URL --token TOK --org-id ORG_ID
  rawxforge snc-certify --server URL --token TOK --org-id ORG_ID [--name NAME] [--delay-ms 5.0]
  rawxforge snc-tight-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge snc-overflow-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge snc-list --server URL --token TOK --org-id ORG_ID
  rawxforge beliefprop-localize --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge beliefprop-cycle-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge beliefprop-cascade-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge beliefprop-list --server URL --token TOK --org-id ORG_ID
  rawxforge cvar-optimize --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cvar-nearcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cvar-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cvar-list --server URL --token TOK --org-id ORG_ID
  rawxforge zonotope-verify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge zonotope-graze-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge zonotope-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge zonotope-list --server URL --token TOK --org-id ORG_ID
  rawxforge pomdp-plan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge pomdp-probe-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge pomdp-rollback-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge pomdp-list --server URL --token TOK --org-id ORG_ID
  rawxforge dro-optimize --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge dro-radius-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge dro-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge dro-list --server URL --token TOK --org-id ORG_ID
  rawxforge submodular-place --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge submodular-tight-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge submodular-blind-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge submodular-list --server URL --token TOK --org-id ORG_ID
  rawxforge maxplus-analyze --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge maxplus-graze-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge maxplus-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge maxplus-list --server URL --token TOK --org-id ORG_ID
  rawxforge cmdp-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cmdp-mixing-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cmdp-infeasible-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cmdp-list --server URL --token TOK --org-id ORG_ID
  rawxforge cegar-verify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cegar-deep-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cegar-attack-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cegar-list --server URL --token TOK --org-id ORG_ID
  rawxforge mirrorprox-optimize --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge mirrorprox-graze-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge mirrorprox-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge mirrorprox-list --server URL --token TOK --org-id ORG_ID
  rawxforge drift-evaluate --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge drift-highv-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge drift-unstable-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge drift-list --server URL --token TOK --org-id ORG_ID
  rawxforge parity-synthesize --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge parity-deep-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge parity-trap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge parity-list --server URL --token TOK --org-id ORG_ID
  rawxforge cfr-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cfr-alias-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cfr-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge cfr-list --server URL --token TOK --org-id ORG_ID
  rawxforge sdf-analyze --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sdf-swell-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sdf-deadlock-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sdf-list --server URL --token TOK --org-id ORG_ID
  rawxforge meanpayoff-synthesize --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge meanpayoff-tight-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge meanpayoff-starve-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge meanpayoff-list --server URL --token TOK --org-id ORG_ID
  rawxforge intervalode-verify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge intervalode-graze-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge intervalode-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge intervalode-list --server URL --token TOK --org-id ORG_ID
  rawxforge blackwell-steer --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge blackwell-graze-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge blackwell-infeasible-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge blackwell-list --server URL --token TOK --org-id ORG_ID
  rawxforge convexhull-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge convexhull-skin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge convexhull-excursion-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge convexhull-list --server URL --token TOK --org-id ORG_ID
  rawxforge dantzig-pack --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge dantzig-tight-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge dantzig-overflow-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge dantzig-list --server URL --token TOK --org-id ORG_ID
  rawxforge aumann-coordinate --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge aumann-tight-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge aumann-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge aumann-list --server URL --token TOK --org-id ORG_ID
  rawxforge kelly-allocate --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kelly-dampen-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kelly-ruin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kelly-list --server URL --token TOK --org-id ORG_ID
  rawxforge barycenter-aggregate --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge barycenter-skew-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge barycenter-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge barycenter-list --server URL --token TOK --org-id ORG_ID
  rawxforge branchbound-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge branchbound-symmetry-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge branchbound-infeasible-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge branchbound-list --server URL --token TOK --org-id ORG_ID
  rawxforge pontryagin-synthesize --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge pontryagin-clamp-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge pontryagin-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge pontryagin-list --server URL --token TOK --org-id ORG_ID
  rawxforge svgd-infer --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge svgd-bimodal-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge svgd-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge svgd-list --server URL --token TOK --org-id ORG_ID
  rawxforge viterbi-decode --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge viterbi-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge viterbi-brownout-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge viterbi-list --server URL --token TOK --org-id ORG_ID
  rawxforge ahocorasick-certify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge ahocorasick-probe-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge ahocorasick-ioc-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge ahocorasick-list --server URL --token TOK --org-id ORG_ID
  rawxforge splaytree-certify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge splaytree-churn-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge splaytree-comb-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge splaytree-list --server URL --token TOK --org-id ORG_ID
  rawxforge gcr-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge gcr-skew-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge gcr-stagnation-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge gcr-list --server URL --token TOK --org-id ORG_ID
  rawxforge aitken-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge aitken-slow-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge aitken-surge-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge aitken-list --server URL --token TOK --org-id ORG_ID
  rawxforge kmp-certify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kmp-fallback-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kmp-desync-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kmp-list --server URL --token TOK --org-id ORG_ID
  rawxforge treap-certify --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge treap-skew-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge treap-spine-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge treap-list --server URL --token TOK --org-id ORG_ID
  rawxforge boyermoore-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge boyermoore-periodic-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge boyermoore-breach-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge boyermoore-list --server URL --token TOK --org-id ORG_ID
  rawxforge romberg-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge romberg-oscillatory-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge romberg-surge-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge romberg-list --server URL --token TOK --org-id ORG_ID
  rawxforge berryravindran-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge berryravindran-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge berryravindran-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge berryravindran-list --server URL --token TOK --org-id ORG_ID
  rawxforge gusfield-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge gusfield-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge gusfield-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge gusfield-list --server URL --token TOK --org-id ORG_ID
  rawxforge kolpakov-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kolpakov-fractional-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kolpakov-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge kolpakov-list --server URL --token TOK --org-id ORG_ID
  rawxforge floaterhormann-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge floaterhormann-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge floaterhormann-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge floaterhormann-list --server URL --token TOK --org-id ORG_ID
  rawxforge zhutakaoka-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge zhutakaoka-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge zhutakaoka-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge zhutakaoka-list --server URL --token TOK --org-id ORG_ID
  rawxforge goldbergtarjan-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge goldbergtarjan-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge goldbergtarjan-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge goldbergtarjan-list --server URL --token TOK --org-id ORG_ID
  rawxforge bannai-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bannai-burst-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bannai-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bannai-list --server URL --token TOK --org-id ORG_ID
  rawxforge aaa-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge aaa-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge aaa-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge aaa-list --server URL --token TOK --org-id ORG_ID
  rawxforge fjs-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge fjs-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge fjs-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge fjs-list --server URL --token TOK --org-id ORG_ID
  rawxforge nagamochiibaraki-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge nagamochiibaraki-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge nagamochiibaraki-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge nagamochiibaraki-list --server URL --token TOK --org-id ORG_ID
  rawxforge booth-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge booth-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge booth-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge booth-list --server URL --token TOK --org-id ORG_ID
  rawxforge thiele-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge thiele-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge thiele-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge thiele-list --server URL --token TOK --org-id ORG_ID
  rawxforge reversecolussi-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge reversecolussi-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge reversecolussi-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge reversecolussi-list --server URL --token TOK --org-id ORG_ID
  rawxforge matula-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge matula-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge matula-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge matula-list --server URL --token TOK --org-id ORG_ID
  rawxforge shiloachvishkin-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge shiloachvishkin-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge shiloachvishkin-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge shiloachvishkin-list --server URL --token TOK --org-id ORG_ID
  rawxforge bulirschstoer-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bulirschstoer-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bulirschstoer-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bulirschstoer-list --server URL --token TOK --org-id ORG_ID
  rawxforge tunedbm-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge tunedbm-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge tunedbm-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge tunedbm-list --server URL --token TOK --org-id ORG_ID
  rawxforge gabowmincut-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge gabowmincut-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge gabowmincut-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge gabowmincut-list --server URL --token TOK --org-id ORG_ID
  rawxforge jeuring-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge jeuring-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge jeuring-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge jeuring-list --server URL --token TOK --org-id ORG_ID
  rawxforge wynnepsilon-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge wynnepsilon-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge wynnepsilon-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge wynnepsilon-list --server URL --token TOK --org-id ORG_ID
  rawxforge apostolicogiancarlo-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge apostolicogiancarlo-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge apostolicogiancarlo-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge apostolicogiancarlo-list --server URL --token TOK --org-id ORG_ID
  rawxforge padbergrao-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge padbergrao-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge padbergrao-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge padbergrao-list --server URL --token TOK --org-id ORG_ID
  rawxforge karpmillerrosenberg-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge karpmillerrosenberg-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge karpmillerrosenberg-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge karpmillerrosenberg-list --server URL --token TOK --org-id ORG_ID
  rawxforge levinu-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge levinu-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge levinu-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge levinu-list --server URL --token TOK --org-id ORG_ID
  rawxforge breslauercolussimignosi-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge breslauercolussimignosi-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge breslauercolussimignosi-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge breslauercolussimignosi-list --server URL --token TOK --org-id ORG_ID
  rawxforge goldbergrao-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge goldbergrao-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge goldbergrao-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge goldbergrao-list --server URL --token TOK --org-id ORG_ID
  rawxforge gusfieldtandem-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge gusfieldtandem-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge gusfieldtandem-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge gusfieldtandem-list --server URL --token TOK --org-id ORG_ID
  rawxforge weniger-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge weniger-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge weniger-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge weniger-list --server URL --token TOK --org-id ORG_ID
  rawxforge colussigalil-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge colussigalil-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge colussigalil-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge colussigalil-list --server URL --token TOK --org-id ORG_ID
  rawxforge cherkasskygoldberg-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge cherkasskygoldberg-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge cherkasskygoldberg-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge cherkasskygoldberg-list --server URL --token TOK --org-id ORG_ID
  rawxforge smythrun-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge smythrun-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge smythrun-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge smythrun-list --server URL --token TOK --org-id ORG_ID
  rawxforge borwein-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge borwein-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge borwein-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge borwein-list --server URL --token TOK --org-id ORG_ID
  rawxforge crochemoreriposta-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge crochemoreriposta-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge crochemoreriposta-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge crochemoreriposta-list --server URL --token TOK --org-id ORG_ID
  rawxforge orlinmaxflow-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge orlinmaxflow-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge orlinmaxflow-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge orlinmaxflow-list --server URL --token TOK --org-id ORG_ID
  rawxforge franeksmyth-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge franeksmyth-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge franeksmyth-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge franeksmyth-list --server URL --token TOK --org-id ORG_ID
  rawxforge homeier-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge homeier-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge homeier-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge homeier-list --server URL --token TOK --org-id ORG_ID
  rawxforge twoalphabet-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge twoalphabet-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge twoalphabet-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge twoalphabet-list --server URL --token TOK --org-id ORG_ID
  rawxforge kingrao-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge kingrao-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge kingrao-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge kingrao-list --server URL --token TOK --org-id ORG_ID
  rawxforge deolindalyndon-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge deolindalyndon-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge deolindalyndon-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge deolindalyndon-list --server URL --token TOK --org-id ORG_ID
  rawxforge sidiw-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sidiw-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sidiw-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge sidiw-list --server URL --token TOK --org-id ORG_ID
  rawxforge crochemorerytter-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge crochemorerytter-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge crochemorerytter-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge crochemorerytter-list --server URL --token TOK --org-id ORG_ID
  rawxforge preflowpush-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge preflowpush-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge preflowpush-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge preflowpush-list --server URL --token TOK --org-id ORG_ID
  rawxforge bannaistirling-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bannaistirling-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bannaistirling-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bannaistirling-list --server URL --token TOK --org-id ORG_ID
  rawxforge levinutransform-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge levinutransform-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge levinutransform-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge levinutransform-list --server URL --token TOK --org-id ORG_ID
  rawxforge server-detach-preview --server URL --token TOK --org-id ORG_ID --server-id SRV_ID
  rawxforge server-detach --server URL --token TOK --org-id ORG_ID --server-id SRV_ID [--reason MSG]
  rawxforge simonautomaton-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge simonautomaton-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge simonautomaton-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge simonautomaton-list --server URL --token TOK --org-id ORG_ID
  rawxforge orlinscaling-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge orlinscaling-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge orlinscaling-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge orlinscaling-list --server URL --token TOK --org-id ORG_ID
  rawxforge fraenkelsquares-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge fraenkelsquares-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge fraenkelsquares-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge fraenkelsquares-list --server URL --token TOK --org-id ORG_ID
  rawxforge stoerneville-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge stoerneville-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge stoerneville-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge stoerneville-list --server URL --token TOK --org-id ORG_ID
  rawxforge crochemorelecroq-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge crochemorelecroq-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge crochemorelecroq-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge crochemorelecroq-list --server URL --token TOK --org-id ORG_ID
  rawxforge ahujaorlinradix-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge ahujaorlinradix-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge ahujaorlinradix-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge ahujaorlinradix-list --server URL --token TOK --org-id ORG_ID
  rawxforge bannaitandem-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bannaitandem-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bannaitandem-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge bannaitandem-list --server URL --token TOK --org-id ORG_ID
  rawxforge levinweniger-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge levinweniger-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge levinweniger-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge levinweniger-list --server URL --token TOK --org-id ORG_ID
  rawxforge colussihancart-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge colussihancart-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge colussihancart-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge colussihancart-list --server URL --token TOK --org-id ORG_ID
  rawxforge goldbergtarjanradix-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge goldbergtarjanradix-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge goldbergtarjanradix-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge goldbergtarjanradix-list --server URL --token TOK --org-id ORG_ID
  rawxforge mainlorentzsquares-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge mainlorentzsquares-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge mainlorentzsquares-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge mainlorentzsquares-list --server URL --token TOK --org-id ORG_ID
  rawxforge brezinskilevin-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge brezinskilevin-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge brezinskilevin-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge brezinskilevin-list --server URL --token TOK --org-id ORG_ID
  rawxforge reversefactor-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge reversefactor-warn-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge reversefactor-breach-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge reversefactor-list --server URL --token TOK --org-id ORG_ID
  rawxforge orlinlinmincost-certify --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge orlinlinmincost-margin-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge orlinlinmincost-choke-drill --server URL --token TOK --org-id ORG_ID [--server-id SRV_ID] [--name NAME]
  rawxforge orlinlinmincost-list --server URL --token TOK --org-id ORG_ID
  rawxforge apostolicopreparata-scan --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge apostolicopreparata-drift-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge apostolicopreparata-storm-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge apostolicopreparata-list --server URL --token TOK --org-id ORG_ID
  rawxforge fordsidi-solve --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge fordsidi-margin-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge fordsidi-overcap-drill --server URL --token TOK --org-id ORG_ID [--name NAME]
  rawxforge fordsidi-list --server URL --token TOK --org-id ORG_ID`)
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./var/rawxforge", "Durable control-plane state directory")
	httpAddr := fs.String("http-addr", "127.0.0.1:8080", "HTTP listen address")
	addrAlias := fs.String("addr", "", "HTTP listen address alias")
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge root")
	rawgoRoot := fs.String("rawgo-root", "../..", "Path to RawGo workspace root")
	allowLocal := fs.Bool("allow-local-fixtures", false, "Allow local Git/HTTP fixtures for offline qualification")
	qualFile := fs.String("qualification-file", "", "Optional path to qualification_evidence.v1.json")
	enabledProfilesFlag := fs.String("enabled-profiles", "", "Optional comma-separated list of enabled deployment profiles")
	_ = fs.Parse(args)
	listenAddr := *httpAddr
	if strings.TrimSpace(*addrAlias) != "" {
		listenAddr = strings.TrimSpace(*addrAlias)
	}
	enProfs, restrictProfs := profiles.ParseEnabledProfilesEnv(*enabledProfilesFlag)

	svc, err := control.New(control.Options{
		AppRoot:                 *appRoot,
		RawGoRoot:               *rawgoRoot,
		DataDir:                 *dataDir,
		HTTPAddr:                listenAddr,
		AllowLocalFixtures:      *allowLocal,
		QualificationPath:       *qualFile,
		EnabledProfiles:         enProfs,
		RestrictEnabledProfiles: restrictProfs,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "rawxforge serve init error: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := svc.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "rawxforge serve start error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("RawXForge listening on http://%s (builder_ed25519_pub=%x)\n", svc.Addr(), svc.BuilderPublicKey())
	if svc.NeedsBootstrap(ctx) {
		fmt.Printf("Bootstrap required: read one-time setup token from %s and visit http://%s/bootstrap\n", svc.BootstrapTokenPath(), svc.Addr())
	}

	<-ctx.Done()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = svc.Shutdown(shutCtx)
}

func runBootstrapAdmin(args []string) {
	fs := flag.NewFlagSet("bootstrap-admin", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./var/rawxforge", "Durable control-plane state directory")
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge")
	setupTok := fs.String("setup-token", "", "One-time setup token from bootstrap.token")
	email := fs.String("email", "", "Admin email")
	name := fs.String("name", "Platform Administrator", "Admin display name")
	password := fs.String("password", "", "Admin password (min 12 chars)")
	orgName := fs.String("org", "First Principle Lab Ops", "Initial organization name")
	_ = fs.Parse(args)

	svc, err := control.New(control.Options{
		AppRoot: *appRoot,
		DataDir: *dataDir,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "init error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	u, org, err := svc.BootstrapFirstAdmin(context.Background(), *setupTok, *email, *name, *password, *orgName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bootstrap-admin failed: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(map[string]any{"ok": true, "user": u, "organization": org}, "", "  ")
	fmt.Println(string(out))
}

func runDoctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	rawgoRoot := fs.String("rawgo-root", "../..", "Path to RawGo workspace root")
	_ = fs.Parse(args)

	rep := profiles.DiscoverHostEnvironment(context.Background(), *rawgoRoot)
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}

func runVerifyBoundaries(args []string) {
	fs := flag.NewFlagSet("verify-boundaries", flag.ExitOnError)
	rawgoRoot := fs.String("rawgo-root", "../..", "Path to RawGo workspace root")
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge root")
	_ = fs.Parse(args)

	rep, err := boundary.VerifyAll(*rawgoRoot, *appRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "verify-boundaries error: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
	if !rep.OK {
		os.Exit(1)
	}
}

func runMintAgentToken(args []string) {
	fs := flag.NewFlagSet("mint-agent-token", flag.ExitOnError)
	serverID := fs.String("server-id", "srv_local1", "Target server/host identifier")
	hostID := fs.String("host-id", "", "Alias for --server-id")
	_ = fs.Parse(args)
	id := strings.TrimSpace(*serverID)
	if strings.TrimSpace(*hostID) != "" {
		id = strings.TrimSpace(*hostID)
	}
	cred, err := providers.MintScopedAgentCredential(id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mint-agent-token error: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(cred, "", "  ")
	fmt.Println(string(out))
}

func runReconcile(args []string) {
	fs := flag.NewFlagSet("reconcile", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./var/rawxforge", "Durable control-plane state directory")
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge")
	_ = fs.Parse(args)

	svc, err := control.New(control.Options{AppRoot: *appRoot, DataDir: *dataDir})
	if err != nil {
		fmt.Fprintf(os.Stderr, "init error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	opsRec, err := svc.ReconcileUncertainOperations(context.Background())
	if err != nil {
		fmt.Fprintf(os.Stderr, "reconcile error: %v\n", err)
		os.Exit(1)
	}
	payRec, _ := svc.Billing.ReconcileUncertain(context.Background())
	out, _ := json.MarshalIndent(map[string]any{"ok": true, "reconciled_operations": opsRec, "reconciled_payments": payRec}, "", "  ")
	fmt.Println(string(out))
}

func runExport(args []string) {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./var/rawxforge", "Durable control-plane state directory")
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge")
	orgID := fs.String("org-id", "", "Organization ID")
	email := fs.String("email", "", "Operator email")
	password := fs.String("password", "", "Operator password")
	outPath := fs.String("out", "rawxforge-offboard-export.tar.gz", "Output tar.gz path")
	_ = fs.Parse(args)

	svc, err := control.New(control.Options{AppRoot: *appRoot, DataDir: *dataDir})
	if err != nil {
		fmt.Fprintf(os.Stderr, "init error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	u, _, err := svc.AuthenticatePassword(context.Background(), strings.TrimSpace(*email), *password)
	if err != nil {
		fmt.Fprintf(os.Stderr, "authentication failed: %v\n", err)
		os.Exit(1)
	}
	tarBytes, shaHex, err := svc.ExportOrganizationBundle(context.Background(), u, *orgID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "export failed: %v\n", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o750); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir error: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*outPath, tarBytes, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "write error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Wrote standalone offboarding bundle %s (%d bytes, sha256=%s)\n", *outPath, len(tarBytes), shaHex)
}

func runQualify(args []string) {
	fs := flag.NewFlagSet("qualify", flag.ExitOnError)
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge root")
	rawgoRoot := fs.String("rawgo-root", "../..", "Path to RawGo workspace root")
	fwList := fs.String("frameworks", "", "Optional comma-separated list of frameworks to qualify (defaults to all 8)")
	rpcAddr := fs.String("rpc-addr", "", "Optional remote/container rawxforge-agent TLS RPC address")
	rawTok := fs.String("raw-token", "", "Scoped raw bearer token when dialing --rpc-addr")
	certFile := fs.String("cert-file", "", "Path to agent_cert.pem when dialing --rpc-addr")
	httpOverride := fs.String("http-edge-override", "", "Optional host:port override when probing forwarded HTTP edge")
	mergePath := fs.String("merge-into", "", "Optional path to qualification_evidence.v1.json to upsert records")
	suiteName := fs.String("suite-name", "", "Optional verification suite label")
	gitRev := fs.String("git-rev", "", "Optional Git revision label")
	_ = fs.Parse(args)

	var frameworks []string
	for _, item := range strings.Split(*fwList, ",") {
		if clean := strings.TrimSpace(item); clean != "" {
			frameworks = append(frameworks, clean)
		}
	}
	var certPEM string
	if strings.TrimSpace(*certFile) != "" {
		raw, err := os.ReadFile(strings.TrimSpace(*certFile))
		if err != nil {
			fmt.Fprintf(os.Stderr, "qualify read --cert-file error: %v\n", err)
			os.Exit(1)
		}
		certPEM = string(raw)
	}

	records, err := control.RunTargetQualification(context.Background(), control.QualifyOptions{
		AppRoot:          *appRoot,
		RawGoRoot:        *rawgoRoot,
		Frameworks:       frameworks,
		RPCAddr:          *rpcAddr,
		RawToken:         *rawTok,
		CertPEM:          certPEM,
		HTTPEdgeOverride: *httpOverride,
		SuiteName:        *suiteName,
		GitRevision:      *gitRev,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "qualify failed: %v\n", err)
		os.Exit(1)
	}
	if strings.TrimSpace(*mergePath) != "" {
		if merr := control.UpsertQualificationManifest(strings.TrimSpace(*mergePath), "docs/VERIFICATION_REPORT.md", records); merr != nil {
			fmt.Fprintf(os.Stderr, "qualify merge error: %v\n", merr)
			os.Exit(1)
		}
	}
	out, _ := json.MarshalIndent(map[string]any{
		"ok":       true,
		"count":    len(records),
		"merged":   strings.TrimSpace(*mergePath),
		"records":  records,
	}, "", "  ")
	fmt.Println(string(out))
}

func runBuildAgent(args []string) {
	fs := flag.NewFlagSet("build-agent", flag.ExitOnError)
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge")
	dataDir := fs.String("data-dir", "./var/rawxforge", "Working state directory")
	arch := fs.String("arch", "amd64", "Target Linux CPU architecture (amd64 or arm64)")
	outPath := fs.String("out", "", "Optional output path for compiled Linux agent binary")
	_ = fs.Parse(args)

	svc, err := control.New(control.Options{AppRoot: *appRoot, DataDir: *dataDir})
	if err != nil {
		fmt.Fprintf(os.Stderr, "init error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	binPath, shaHex, err := svc.BuildLinuxAgentBinary(context.Background(), *arch)
	if err != nil {
		fmt.Fprintf(os.Stderr, "build-agent error: %v\n", err)
		os.Exit(1)
	}
	finalPath := binPath
	if cleanOut := strings.TrimSpace(*outPath); cleanOut != "" {
		raw, rerr := os.ReadFile(binPath)
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "read error: %v\n", rerr)
			os.Exit(1)
		}
		if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "mkdir error: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(cleanOut, raw, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "write error: %v\n", err)
			os.Exit(1)
		}
		finalPath = cleanOut
	}
	out, _ := json.MarshalIndent(map[string]any{
		"ok":         true,
		"os":         "linux",
		"arch":       strings.ToLower(strings.TrimSpace(*arch)),
		"path":       finalPath,
		"sha256":     shaHex,
	}, "", "  ")
	fmt.Println(string(out))
}

func runBootstrapKit(args []string) {
	fs := flag.NewFlagSet("bootstrap-kit", flag.ExitOnError)
	serverID := fs.String("server-id", "srv_vps_01", "Server/host identifier")
	name := fs.String("name", "hostinger-vps-01", "Server display label")
	arch := fs.String("arch", "amd64", "Target Linux architecture (amd64 or arm64)")
	rpcPort := fs.Int("rpc-port", 9443, "Agent TLS RPC listen port")
	httpPort := fs.Int("http-port", 80, "Customer HTTP edge port")
	httpsPort := fs.Int("https-port", 443, "Customer HTTPS edge port")
	ufw := fs.Bool("ufw", true, "Configure UFW firewall rules when UFW is installed")
	tokSHA := fs.String("token-sha256", "", "SHA-256 hex digest of scoped agent token")
	builderPub := fs.String("builder-pub-hex", "", "Trusted builder Ed25519 public key hex")
	_ = fs.Parse(args)

	if strings.TrimSpace(*tokSHA) == "" {
		fmt.Fprintln(os.Stderr, "bootstrap-kit requires --token-sha256 (mint via `rawxforge mint-agent-token`)")
		os.Exit(2)
	}
	script := providers.GenerateBYOSInstallScript(providers.BYOSKitOptions{
		ServerID:      *serverID,
		ServerName:    *name,
		TargetArch:    *arch,
		RPCPort:       *rpcPort,
		HTTPPort:      *httpPort,
		HTTPSPort:     *httpsPort,
		EnableUFW:     *ufw,
		TokenSHA256:   *tokSHA,
		BuilderPubHex: *builderPub,
	})
	fmt.Print(script)
}

func runPilotKit(args []string) {
	fs := flag.NewFlagSet("pilot-kit", flag.ExitOnError)
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge")
	dataDir := fs.String("data-dir", "", "Optional durable control-plane state directory (defaults to temporary builder key dir)")
	outDir := fs.String("out", "../../dist/hostinger-pilot-kit", "Output directory for unpublished Hostinger VPS private-pilot staging kit")
	serverID := fs.String("server-id", "srv_hostinger_pilot_01", "Target Hostinger VPS server ID")
	name := fs.String("name", "hostinger-pilot-01", "Target Hostinger VPS display label")
	arch := fs.String("arch", "amd64", "Target Linux CPU architecture (amd64 or arm64)")
	pilotDomain := fs.String("pilot-domain", "pilot.firstprinciplelab.internal", "Base domain for staging-first pilot drills")
	rpcPort := fs.Int("rpc-port", 9443, "Agent TLS RPC listen port")
	httpPort := fs.Int("http-port", 80, "Customer HTTP edge port")
	httpsPort := fs.Int("https-port", 443, "Customer HTTPS edge port")
	_ = fs.Parse(args)

	workDataDir := strings.TrimSpace(*dataDir)
	cleanupTmp := func() {}
	if workDataDir == "" {
		tmp, terr := os.MkdirTemp("", "rawxforge-pilot-kit-*")
		if terr != nil {
			fmt.Fprintf(os.Stderr, "pilot-kit mktemp error: %v\n", terr)
			os.Exit(1)
		}
		workDataDir = tmp
		cleanupTmp = func() { _ = os.RemoveAll(tmp) }
	}
	defer cleanupTmp()

	svc, err := control.New(control.Options{AppRoot: *appRoot, DataDir: workDataDir})
	if err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit init error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	targetArch := strings.ToLower(strings.TrimSpace(*arch))
	binPath, agentSHA, err := svc.BuildLinuxAgentBinary(context.Background(), targetArch)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit build-agent error: %v\n", err)
		os.Exit(1)
	}
	agentRaw, err := os.ReadFile(binPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit read agent error: %v\n", err)
		os.Exit(1)
	}

	cred, err := providers.MintScopedAgentCredential(strings.TrimSpace(*serverID))
	if err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit mint credential error: %v\n", err)
		os.Exit(1)
	}
	builderPubHex := hex.EncodeToString(svc.BuilderPublicKey())

	cleanOut, err := filepath.Abs(strings.TrimSpace(*outDir))
	if err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit resolve --out error: %v\n", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(cleanOut, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit mkdir error: %v\n", err)
		os.Exit(1)
	}

	agentName := fmt.Sprintf("rawxforge-agent-linux-%s", targetArch)
	agentDst := filepath.Join(cleanOut, agentName)
	if err := os.WriteFile(agentDst, agentRaw, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit write agent error: %v\n", err)
		os.Exit(1)
	}

	bootstrapScript := providers.GenerateBYOSInstallScript(providers.BYOSKitOptions{
		ServerID:      strings.TrimSpace(*serverID),
		ServerName:    strings.TrimSpace(*name),
		TargetArch:    targetArch,
		RPCPort:       *rpcPort,
		HTTPPort:      *httpPort,
		HTTPSPort:     *httpsPort,
		EnableUFW:     true,
		TokenSHA256:   cred.TokenSHA256,
		BuilderPubHex: builderPubHex,
	})
	bootstrapDst := filepath.Join(cleanOut, "bootstrap.sh")
	if err := os.WriteFile(bootstrapDst, []byte(bootstrapScript), 0o750); err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit write bootstrap.sh error: %v\n", err)
		os.Exit(1)
	}

	checklist := fmt.Sprintf(`# Hostinger VPS Private-Pilot Pre-Flight Staging Checklist

- **Server ID / Label**: %s (%s)
- **Target OS / Arch**: Ubuntu 24.04 LTS or Debian 12 (linux/%s)
- **Staging Base Domain**: staging.%s
- **Safety Posture**: Local unpublished kit — zero remote SSH/DNS/CA/billing calls executed automatically.

## 1. Host Preparation & Non-Root Workload User
1. Take a Hostinger KVM snapshot before enrollment.
2. Create the dedicated unprivileged workload user:
   useradd -m -s /bin/sh rawxapp
3. Copy %s and bootstrap.sh to the VPS and execute:
   bash bootstrap.sh && cat /var/lib/rawxforge/agent_cert.pem
4. Restrict TCP %d in UFW/Hostinger firewall to the RawXForge control-plane IP; keep %d/%d open for edge HTTP/HTTPS.

## 2. Control-Plane Enrollment & Staging-First Qualification
1. Enroll %s on /servers using operator-enrollment-secret.json (0600) and the pinned agent_cert.pem.
2. Create Staging environment (AllowRootFixture=false, RuntimeUser="rawxapp", domain=staging.%s) for nexosjs/v1 and rawnode/v1.
3. Execute mandatory pre-production drills on Staging before any Production cutover:
   - Pin-commit v1 deploy -> verify /healthz (euid > 0, release_dir_writable=false)
   - Unhealthy candidate rejection drill (503 /healthz -> health_rejected while v1 stays live)
   - Verified rollback drill + isolated backup/restore drill

## 3. Emergency Revocation, Supported Detach & Portable Handoff
1. Download the self-contained offboarding archive (GET /api/v1/export).
2. Preview and execute supported detach (rawxforge server-detach --server-id %s) to wipe tokens.json on the VPS while leaving live customer traffic uninterrupted.
`, strings.TrimSpace(*serverID), strings.TrimSpace(*name), targetArch, strings.TrimSpace(*pilotDomain),
		agentName, *rpcPort, *httpPort, *httpsPort, strings.TrimSpace(*name), strings.TrimSpace(*pilotDomain), strings.TrimSpace(*serverID))

	checklistDst := filepath.Join(cleanOut, "staging-preflight-checklist.md")
	if err := os.WriteFile(checklistDst, []byte(checklist), 0o640); err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit write checklist error: %v\n", err)
		os.Exit(1)
	}

	cutoverRunner := fmt.Sprintf(`#!/usr/bin/env bash
# ==============================================================================
# Authorized Live Hostinger VPS Staging Cutover Runner (Operator-Gated)
# Refuses to run unless HOSTINGER_VPS_SSH="user@<VPS_IP>" is explicitly supplied.
# ==============================================================================
set -euo pipefail

if [[ -z "${HOSTINGER_VPS_SSH:-}" ]]; then
  echo "BLOCKED: Set HOSTINGER_VPS_SSH='root@<HOSTINGER_VPS_IP>' (and optional HOSTINGER_SSH_KEY, HOSTINGER_STAGING_DOMAIN) to authorize live SSH cutover." >&2
  exit 2
fi

SSH_PORT="${HOSTINGER_SSH_PORT:-22}"
SSH_ARGS=(-p "$SSH_PORT" -o BatchMode=yes -o StrictHostKeyChecking=accept-new)
if [[ -n "${HOSTINGER_KNOWN_HOSTS:-}" ]]; then
  SSH_ARGS+=(-o UserKnownHostsFile="$HOSTINGER_KNOWN_HOSTS")
fi
if [[ -n "${HOSTINGER_SSH_KEY:-}" ]]; then
  SSH_ARGS+=(-o IdentitiesOnly=yes -i "$HOSTINGER_SSH_KEY")
fi
AGENT_DST="${RAWXFORGE_AGENT_DST:-/usr/local/bin/rawxforge-agent}"

echo "[1/3] Ensuring dedicated unprivileged rawxapp workload user on ${HOSTINGER_VPS_SSH}..."
ssh "${SSH_ARGS[@]}" -- "$HOSTINGER_VPS_SSH" 'id -u rawxapp >/dev/null 2>&1 || useradd -m -s /bin/sh rawxapp'

echo "[2/3] Streaming rawxforge-agent-linux-%s + bootstrap.sh and capturing TLS certificate..."
KIT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REMOTE_DST_QUOTED="$(printf '%%q' "$AGENT_DST")"
tar -czf - -C "$KIT_DIR" %s bootstrap.sh | ssh "${SSH_ARGS[@]}" -- "$HOSTINGER_VPS_SSH" '
  set -euo pipefail
  umask 077
  tmp_dir="$(mktemp -d /tmp/rawxforge-live-kit.XXXXXX)"
  trap "rm -rf \"$tmp_dir\"" EXIT
  tar -xzf - -C "$tmp_dir"
  chmod 0755 "$tmp_dir/%s" "$tmp_dir/bootstrap.sh"
  (cd "$tmp_dir" && RAWXFORGE_AGENT_DST='"$REMOTE_DST_QUOTED"' bash ./bootstrap.sh >/dev/null)
  cat /var/lib/rawxforge/agent_cert.pem
' > "$KIT_DIR/pinned-agent-cert.pem"
chmod 0600 "$KIT_DIR/pinned-agent-cert.pem"

echo "[3/3] Hostinger VPS agent enrolled and TLS cert saved to $KIT_DIR/pinned-agent-cert.pem."
echo "Next: enroll %s (%s) on /servers using operator-enrollment-secret.json and pinned-agent-cert.pem."
`, targetArch, agentName, agentName, strings.TrimSpace(*name), strings.TrimSpace(*serverID))
	cutoverDst := filepath.Join(cleanOut, "run-authorized-hostinger-cutover.sh")
	if err := os.WriteFile(cutoverDst, []byte(cutoverRunner), 0o750); err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit write cutover runner error: %v\n", err)
		os.Exit(1)
	}

	secretPayload, _ := json.MarshalIndent(map[string]any{
		"warning":             "SENSITIVE OPERATOR CREDENTIAL — DO NOT COMMIT OR PUBLISH",
		"server_id":           strings.TrimSpace(*serverID),
		"server_name":         strings.TrimSpace(*name),
		"raw_bearer_token":    cred.RawToken,
		"token_sha256":        cred.TokenSHA256,
		"builder_ed25519_pub": builderPubHex,
	}, "", "  ")
	secretDst := filepath.Join(cleanOut, "operator-enrollment-secret.json")
	if err := os.WriteFile(secretDst, secretPayload, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit write secret error: %v\n", err)
		os.Exit(1)
	}

	shaHexOf := func(b []byte) string {
		s := sha256.Sum256(b)
		return hex.EncodeToString(s[:])
	}
	manifest := map[string]any{
		"schema":              "rawx.pilot-kit/v1",
		"generated_at":        time.Now().UTC().Format(time.RFC3339),
		"unpublished_local":   true,
		"server_id":           strings.TrimSpace(*serverID),
		"server_name":         strings.TrimSpace(*name),
		"target_os":           "linux",
		"target_arch":         targetArch,
		"pilot_domain":        strings.TrimSpace(*pilotDomain),
		"rpc_port":            *rpcPort,
		"http_port":           *httpPort,
		"https_port":          *httpsPort,
		"ufw_enabled":         true,
		"non_root_user":       "rawxapp",
		"token_sha256":        cred.TokenSHA256,
		"builder_ed25519_pub": builderPubHex,
		"files": map[string]string{
			agentName:                             agentSHA,
			"bootstrap.sh":                        shaHexOf([]byte(bootstrapScript)),
			"staging-preflight-checklist.md":      shaHexOf([]byte(checklist)),
			"run-authorized-hostinger-cutover.sh": shaHexOf([]byte(cutoverRunner)),
		},
	}
	manifestBytes, _ := json.MarshalIndent(manifest, "", "  ")
	manifestDst := filepath.Join(cleanOut, "pilot-kit-manifest.json")
	if err := os.WriteFile(manifestDst, manifestBytes, 0o640); err != nil {
		fmt.Fprintf(os.Stderr, "pilot-kit write manifest error: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(string(manifestBytes))
}

func runPilotPreflight(args []string) {
	fs := flag.NewFlagSet("pilot-preflight", flag.ExitOnError)
	kitDir := fs.String("kit", "../../dist/hostinger-pilot-kit", "Path to generated Hostinger pilot-kit directory")
	_ = fs.Parse(args)

	cleanKit, err := filepath.Abs(strings.TrimSpace(*kitDir))
	if err != nil {
		fmt.Fprintf(os.Stderr, "pilot-preflight resolve --kit error: %v\n", err)
		os.Exit(1)
	}

	manifestRaw, err := os.ReadFile(filepath.Join(cleanKit, "pilot-kit-manifest.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "pilot-preflight read manifest error: %v\n", err)
		os.Exit(1)
	}
	var manifest struct {
		Schema           string            `json:"schema"`
		UnpublishedLocal bool              `json:"unpublished_local"`
		ServerID         string            `json:"server_id"`
		ServerName       string            `json:"server_name"`
		TargetArch       string            `json:"target_arch"`
		NonRootUser      string            `json:"non_root_user"`
		TokenSHA256      string            `json:"token_sha256"`
		Files            map[string]string `json:"files"`
	}
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		fmt.Fprintf(os.Stderr, "pilot-preflight parse manifest error: %v\n", err)
		os.Exit(1)
	}

	secretPath := filepath.Join(cleanKit, "operator-enrollment-secret.json")
	secretStat, err := os.Stat(secretPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pilot-preflight stat secret error: %v\n", err)
		os.Exit(1)
	}
	secretRaw, err := os.ReadFile(secretPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pilot-preflight read secret error: %v\n", err)
		os.Exit(1)
	}
	var secretDoc struct {
		RawBearerToken string `json:"raw_bearer_token"`
		TokenSHA256    string `json:"token_sha256"`
	}
	if err := json.Unmarshal(secretRaw, &secretDoc); err != nil {
		fmt.Fprintf(os.Stderr, "pilot-preflight parse secret error: %v\n", err)
		os.Exit(1)
	}

	secretMode0600 := secretStat.Mode().Perm() == 0o600
	tokenSHAMatch := secretDoc.TokenSHA256 != "" && secretDoc.TokenSHA256 == manifest.TokenSHA256
	digestsOK := len(manifest.Files) >= 4
	zeroRawTokenLeak := !strings.Contains(string(manifestRaw), secretDoc.RawBearerToken)
	elfBinaryOK := false

	for relName, wantSHA := range manifest.Files {
		full := filepath.Join(cleanKit, relName)
		raw, rerr := os.ReadFile(full)
		if rerr != nil {
			digestsOK = false
			break
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != wantSHA {
			digestsOK = false
		}
		if strings.HasPrefix(relName, "rawxforge-agent-linux-") {
			elfBinaryOK = len(raw) > 64 && raw[0] == 0x7f && raw[1] == 'E' && raw[2] == 'L' && raw[3] == 'F'
		} else if secretDoc.RawBearerToken != "" && strings.Contains(string(raw), secretDoc.RawBearerToken) {
			zeroRawTokenLeak = false
		}
	}

	kitVerified := manifest.Schema == "rawx.pilot-kit/v1" &&
		manifest.UnpublishedLocal &&
		manifest.NonRootUser == "rawxapp" &&
		secretMode0600 &&
		tokenSHAMatch &&
		digestsOK &&
		zeroRawTokenLeak &&
		elfBinaryOK

	liveSSHTarget := strings.TrimSpace(os.Getenv("HOSTINGER_VPS_SSH"))
	liveAuthorized := liveSSHTarget != ""
	blocker := ""
	clearingCmd := ""
	if !liveAuthorized {
		blocker = "HOSTINGER_VPS_SSH is unset; outbound SSH cutover to a live non-disposable Hostinger VPS remains operator-gated."
		clearingCmd = fmt.Sprintf("HOSTINGER_VPS_SSH='root@<HOSTINGER_VPS_IP>' HOSTINGER_SSH_KEY='<PATH_TO_KEY>' bash %s",
			filepath.Join(cleanKit, "run-authorized-hostinger-cutover.sh"))
	}

	out, _ := json.MarshalIndent(map[string]any{
		"ok":                          kitVerified,
		"kit_dir":                     cleanKit,
		"server_id":                   manifest.ServerID,
		"server_name":                 manifest.ServerName,
		"target_arch":                 manifest.TargetArch,
		"non_root_user":               manifest.NonRootUser,
		"secret_permissions_0600_ok":  secretMode0600,
		"manifest_sha256_digests_ok":  digestsOK,
		"elf64_agent_binary_ok":       elfBinaryOK,
		"zero_raw_token_leak_ok":      zeroRawTokenLeak,
		"live_ssh_target_configured":  liveAuthorized,
		"live_cutover_blocker":        blocker,
		"exact_clearing_command":      clearingCmd,
	}, "", "  ")
	fmt.Println(string(out))
	if !kitVerified {
		os.Exit(1)
	}
}

func runSSHProvision(args []string) {
	fs := flag.NewFlagSet("ssh-provision", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./var/rawxforge", "Durable control-plane state directory")
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge")
	allowLocal := fs.Bool("allow-local-fixtures", false, "Allow loopback SSH targets for local container testing")
	orgID := fs.String("org-id", "", "Organization ID")
	email := fs.String("email", "", "Admin email")
	password := fs.String("password", "", "Admin password")
	serverID := fs.String("server-id", "", "Optional existing pending BYOS kit server ID")
	name := fs.String("name", "hostinger-vps-01", "Server display label")
	sshTarget := fs.String("ssh", "", "SSH user@host target (required)")
	sshPort := fs.Int("ssh-port", 22, "SSH port")
	idFile := fs.String("identity-file", "", "Optional SSH private key file path")
	arch := fs.String("arch", "auto", "Target Linux architecture (auto, amd64, or arm64)")
	rpcPort := fs.Int("rpc-port", 9443, "Agent TLS RPC listen port")
	httpPort := fs.Int("http-port", 80, "Customer HTTP edge port")
	httpsPort := fs.Int("https-port", 443, "Customer HTTPS edge port")
	ufw := fs.Bool("ufw", true, "Configure UFW firewall rules when UFW is installed")
	rpcOverride := fs.String("rpc-addr-override", "", "Optional host:port override when dialing agent RPC")
	httpOverride := fs.String("http-addr-override", "", "Optional host:port override for forwarded HTTP edge")
	_ = fs.Parse(args)

	svc, err := control.New(control.Options{
		AppRoot:            *appRoot,
		DataDir:            *dataDir,
		AllowLocalFixtures: *allowLocal,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "init error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	u, _, err := svc.AuthenticatePassword(context.Background(), strings.TrimSpace(*email), *password)
	if err != nil {
		fmt.Fprintf(os.Stderr, "authentication failed: %v\n", err)
		os.Exit(1)
	}
	srv, err := svc.ProvisionBYOSServerViaSSH(context.Background(), u, strings.TrimSpace(*orgID), control.SSHProvisionSpec{
		ExistingServerID: *serverID,
		Name:             *name,
		SSHTarget:        *sshTarget,
		SSHPort:          *sshPort,
		IdentityFile:     *idFile,
		TargetArch:       *arch,
		RPCPort:          *rpcPort,
		HTTPPort:         *httpPort,
		HTTPSPort:        *httpsPort,
		EnableUFW:        *ufw,
		RPCAddrOverride:  *rpcOverride,
		HTTPAddrOverride: *httpOverride,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ssh-provision failed: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(map[string]any{"ok": true, "server": srv}, "", "  ")
	fmt.Println(string(out))
}
