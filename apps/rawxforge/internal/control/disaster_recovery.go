package control

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
)

const (
	drSnapshotMagic = "RFDR1\n"
	drSnapshotAAD   = "rawxforge-control-plane-snapshot/v1"
)

type drEnvelopeHeader struct {
	Version       int    `json:"version"`
	KeyGeneration int    `json:"key_generation,omitempty"`
	KDF           string `json:"kdf"`
	SaltHex       string `json:"salt_hex"`
	NonceHex      string `json:"nonce_hex"`
	InnerSHA256   string `json:"inner_sha256"`
	CreatedAt     string `json:"created_at"`
}

// SnapshotRewrapReport summarizes a zero-downtime cross-key envelope re-wrap of a `.rfdr` DR archive.
type SnapshotRewrapReport struct {
	PreviousOuterSHA256 string `json:"previous_outer_sha256"`
	NewOuterSHA256      string `json:"new_outer_sha256"`
	InnerSHA256         string `json:"inner_sha256"`
	InnerSHA256Preserved bool  `json:"inner_sha256_preserved"`
	PreviousGeneration  int    `json:"previous_generation"`
	NewGeneration       int    `json:"new_generation"`
	SchemaVersion       int    `json:"schema_version"`
	RewrappedBytes      int    `json:"rewrapped_bytes"`
	RewrappedAt         string `json:"rewrapped_at"`
}

type drSnapshotManifest struct {
	Version             int            `json:"version"`
	CreatedAt           string         `json:"created_at"`
	SchemaVersion       int            `json:"schema_version"`
	BuilderPublicKeyHex string         `json:"builder_public_key_hex"`
	TableRowCounts      map[string]int `json:"table_row_counts"`
}

// SnapshotRestoreReport summarizes a verified control-plane disaster-recovery restore.
type SnapshotRestoreReport struct {
	TargetDataDir       string         `json:"target_data_dir"`
	RestoredFiles       int            `json:"restored_files"`
	RestoredTables      int            `json:"restored_tables"`
	RestoredRows        int            `json:"restored_rows"`
	BuilderPublicKeyHex string         `json:"builder_public_key_hex"`
	InnerSHA256         string         `json:"inner_sha256"`
	TableRowCounts      map[string]int `json:"table_row_counts"`
}

func allDomainTables() []string {
	return []string{
		domain.TableUsers,
		domain.TableOrgs,
		domain.TableMemberships,
		domain.TableProjects,
		domain.TableServices,
		domain.TableEnvironments,
		domain.TableProviders,
		domain.TableServers,
		domain.TableRepos,
		domain.TableWebhooks,
		domain.TableArtifacts,
		domain.TableReleases,
		domain.TableOperations,
		domain.TableOperationLogs,
		domain.TableSecrets,
		domain.TableDomainsTLS,
		domain.TableWorkers,
		domain.TableSchedules,
		domain.TableBackups,
		domain.TableAuditEvents,
		domain.TableSubscriptions,
		domain.TableBillingEvents,
		domain.TableIdempotency,
		domain.TableAPITokens,
		domain.TableAlertWebhooks,
		domain.TableBackingServices,
		domain.TableOutboundEmails,
		domain.TableS3Targets,
		domain.TablePasskeys,
		domain.TableEdgePolicies,
		domain.TableL4Routes,
		domain.TableReleaseTasks,
		domain.TableUptimeProbes,
		domain.TableMetricsTokens,
		domain.TableSSOConfigs,
		domain.TableReleaseAttestations,
		domain.TableStatusPages,
		domain.TableRetentionPolicies,
		domain.TableCanaryPolicies,
		domain.TableSecretRotationPolicies,
		domain.TableEdgeCachePolicies,
		domain.TableAuditChain,
		domain.TableAuditCheckpoints,
		domain.TableFeatureFlags,
		domain.TableGuardrailPolicies,
		domain.TableApprovalRequests,
		domain.TableTelemetryAnomalies,
		domain.TableShadowMirrors,
		domain.TableWorkloadCronJobs,
		domain.TableMeshIdentities,
		domain.TableFinOpsBudgets,
		domain.TableEdgeWAFPolicies,
		domain.TableResiliencePolicies,
		domain.TableSchemaMigrations,
		domain.TableJITGrants,
		domain.TableTracePolicies,
		domain.TableWasmPlugins,
		domain.TableDriftReconciliations,
		domain.TablePQCAttestations,
		domain.TableRaftClusters,
		domain.TableChaosGameDays,
		domain.TableEgressPolicies,
		domain.TableProfileSnapshots,
		domain.TableGeoDNSPolicies,
		domain.TableEnclaveAttestations,
		domain.TableCDCStreams,
		domain.TableAutoscalerPolicies,
		domain.TablePrivacyPipelines,
		domain.TableAdmissionPolicies,
		domain.TableCRDTMeshes,
		domain.TableSandboxProfiles,
		domain.TableZKPAudits,
		domain.TableThresholdCeremonies,
		domain.TableWorkflowSagas,
		domain.TableOLAPLakehouses,
		domain.TableFHEBlindLedgers,
		domain.TableWasmComponents,
		domain.TableCausalIncidents,
		domain.TableDualControlQuorums,
		domain.TableErasureVaults,
		domain.TableBuchiSafetyChecks,
		domain.TablePIRScreenings,
		domain.TableSpotAuctions,
		domain.TableTransparencyGossipAudits,
		domain.TablePSICohortAnalytics,
		domain.TableDigitalTwinRuns,
		domain.TableReproducibilityReceipts,
		domain.TableSMTReachabilityProofs,
		domain.TableORAMSecretReceipts,
		domain.TableWassersteinCanaryGates,
		domain.TablePetriRunbookCerts,
		domain.TableAbsInterpGuardrailProofs,
		domain.TableGarbledSLAAuctions,
		domain.TableSketchDDoSTelemetry,
		domain.TableDatalogAuthzProofs,
		domain.TableEGraphRoutingPlans,
		domain.TableTimedAutoLeaseCerts,
		domain.TableTDAPhaseAnomalies,
		domain.TableSessionProtocolChecks,
		domain.TableKATPacketProofs,
		domain.TableDDLHybridProofs,
		domain.TableMatrixProfileDiscords,
		domain.TableSepLogicFrameProofs,
		domain.TableCICDependentProofs,
		domain.TableCBFSafetyFilters,
		domain.TableKoopmanForecasts,
		domain.TableRelyGuaranteeProofs,
		domain.TableHoTTPushoutProofs,
		domain.TableRHMPCPlans,
		domain.TableWaveletRGScans,
		domain.TableChoreographyProofs,
		domain.TableLinearLogicProofs,
		domain.TableHInfinitySyntheses,
		domain.TableSheafCohomologyProofs,
		domain.TableHyperPropProofs,
		domain.TableRelAlgProofs,
		domain.TableHJIReachProofs,
		domain.TableRoughPathScans,
		domain.TableVCGMechClearings,
		domain.TableByzQuorumProofs,
		domain.TableDPORConcurrencyProofs,
		domain.TableConformalSLAScans,
		domain.TableFarkasDualProofs,
		domain.TableRamadgeSupervisorProofs,
		domain.TableSOSBarrierProofs,
		domain.TableEProcessMartingales,
		domain.TableCoreCoalitionAllocations,
		domain.TablePRISMMDPProofs,
		domain.TableSTLRobustScans,
		domain.TableHawkesCascadeScans,
		domain.TableGaleShapleyMatches,
		domain.TableMeanFieldProofs,
		domain.TableSNCBoundsProofs,
		domain.TableBeliefPropScans,
		domain.TableCVaRCapacityPlans,
		domain.TableZonotopeProofs,
		domain.TablePOMDPCanaryPlans,
		domain.TableWassersteinDROPlans,
		domain.TableSubmodularPlacements,
		domain.TableMaxPlusProofs,
		domain.TableCMDPPlans,
		domain.TableCEGARProofs,
		domain.TableMirrorProxPlans,
		domain.TableDriftPenaltyPlans,
		domain.TableParityGameProofs,
		domain.TableCFRRegretProofs,
		domain.TableSDFDataflowPlans,
		domain.TableMeanPayoffProofs,
		domain.TableIntervalODEProofs,
		domain.TableBlackwellPlans,
		domain.TableConvexHullScans,
		domain.TableDantzigWolfePlans,
		domain.TableAumannCEPProofs,
		domain.TableKellyCriterionPlans,
		domain.TableSinkhornBaryScans,
		domain.TableBranchBoundPlans,
		domain.TablePontryaginProofs,
		domain.TableSteinVariationalPlans,
		domain.TableViterbiHMMScans,
		domain.TableGittinsIndexSchedules,
		domain.TableBirkhoffVonProofs,
		domain.TableWaldSequentialGates,
		domain.TableKalmanUKFPlans,
		domain.TableHungarianPlans,
		domain.TableLagrangianDualProofs,
		domain.TableIsotonicRegScans,
		domain.TableThompsonSampPlans,
		domain.TableADMMConvexPlans,
		domain.TableEdmondsKarpProofs,
		domain.TableBendersDecompPlans,
		domain.TableDualAveragingPlans,
		domain.TableBellmanFordProofs,
		domain.TableTarjanSCCProofs,
		domain.TableEllipsoidProofs,
		domain.TableKaczmarzScans,
		domain.TableFloydWarshallProofs,
		domain.TableBoruvkaProofs,
		domain.TableSinkhornKnoppPlans,
		domain.TableGomoryCutPlans,
		domain.TableAStarProofs,
		domain.TableKruskalProofs,
		domain.TableConjugateGradScans,
		domain.TableKarmarkarPlans,
		domain.TableDijkstraProofs,
		domain.TablePrimProofs,
		domain.TableGMRESScans,
		domain.TableProximalGradPlans,
		domain.TableSimplexProofs,
		domain.TablePageRankProofs,
		domain.TableQRHouseholderScans,
		domain.TableNelderMeadPlans,
		domain.TableCholeskyProofs,
		domain.TableFordFulkersonProofs,
		domain.TableLevinsonScans,
		domain.TableSubgradientPlans,
		domain.TableEdmondsBlossomProofs,
		domain.TableJohnsonsAPSPProofs,
		domain.TableMINRESScans,
		domain.TableBrentPlans,
		domain.TableKuhnMunkresProofs,
		domain.TableGrahamScanProofs,
		domain.TableConjugateResidualScans,
		domain.TableFrankWolfeLPPlans,
		domain.TableTarjanBridgeProofs,
		domain.TableKargerMinCutProofs,
		domain.TableSYMMLQScans,
		domain.TableGoldenSectionPlans,
		domain.TableKosarajuSCCProofs,
		domain.TableJarvisMarchProofs,
		domain.TableTFQMRScans,
		domain.TableShubertPiyavskiiPlans,
		domain.TableEdmondsBranchingProofs,
		domain.TableMonotoneChainProofs,
		domain.TableCGSScans,
		domain.TableMullerRootPlans,
		domain.TableGabowSCCProofs,
		domain.TableChanHullProofs,
		domain.TableQMRScans,
		domain.TableHalleyRootPlans,
		domain.TableTarjanLCAProofs,
		domain.TableKirkpatrickSeidelProofs,
		domain.TableIDRSScans,
		domain.TableRidderRootPlans,
		domain.TableBiconnectedProofs,
		domain.TableQuickhullProofs,
		domain.TableBiCGScans,
		domain.TableDekkerRootPlans,
		domain.TableEulerianProofs,
		domain.TableSPFAProofs,
		domain.TableLSQRScans,
		domain.TableSteffensenPlans,
		domain.TableFloydCycleProofs,
		domain.TableDialShortestProofs,
		domain.TableLSMRScans,
		domain.TableIllinoisRootPlans,
		domain.TableAhoCorasickProofs,
		domain.TableSplayTreeProofs,
		domain.TableGCRScans,
		domain.TableAitkenPlans,
		domain.TableKMPProofs,
		domain.TableTreapProofs,
		domain.TableBoyerMooreScans,
		domain.TableRombergPlans,
		domain.TableRabinKarpProofs,
		domain.TableSkipListProofs,
		domain.TableZAlgorithmScans,
		domain.TableSimpsonQuadPlans,
		domain.TableHorspoolProofs,
		domain.TableAVLTreeProofs,
		domain.TableSuffixAutomatonScans,
		domain.TableGaussKronrodPlans,
		domain.TableSundaySearchProofs,
		domain.TableRedBlackProofs,
		domain.TableTwoWayScans,
		domain.TableClenshawCurtisPlans,
		domain.TableShiftOrProofs,
		domain.TablePatriciaTrieProofs,
		domain.TableBPlusTreeScans,
		domain.TableTanhSinhPlans,
		domain.TableBNDMProofs,
		domain.TableAATreeProofs,
		domain.TableKasaiScans,
		domain.TableGaussLobattoPlans,
		domain.TableGalilSeiferasProofs,
		domain.TableScapegoatTreeProofs,
		domain.TableUkkonenLCPScans,
		domain.TableGaussRadauPlans,
		domain.TableApostolicoProofs,
		domain.TableWBTreeProofs,
		domain.TableDC3SkewScans,
		domain.TableFilonQuadPlans,
		domain.TableColussiProofs,
		domain.TableLinkCutProofs,
		domain.TableLarssonSadakaneScans,
		domain.TableGaussLaguerrePlans,
		domain.TableCrochemorePerrinProofs,
		domain.TableEulerTourProofs,
		domain.TableManberMyersScans,
		domain.TableGaussHermitePlans,
		domain.TableSimonProofs,
		domain.TableHeavyEdgeProofs,
		domain.TableKarkkainenSandersScans,
		domain.TableGaussJacobiPlans,
		domain.TableGalilGiancarloProofs,
		domain.TableTarjanVishkinProofs,
		domain.TableInducedSAScans,
		domain.TableGaussChebyshevPlans,
		domain.TableTurboBMProofs,
		domain.TableNagamochiProofs,
		domain.TableDuvalScans,
		domain.TableFejerPlans,
		domain.TableRaitaProofs,
		domain.TableHaoOrlinProofs,
		domain.TableMainLorentzScans,
		domain.TableNewtonCotesPlans,
		domain.TableBarycentricPlans,
		domain.TableSmithSearchProofs,
		domain.TableKargerSteinProofs,
		domain.TableCrochemoreRepScans,
		domain.TableRemezPlans,
		domain.TableBerryRavindranProofs,
		domain.TableGusfieldProofs,
		domain.TableKolpakovKucherovScans,
		domain.TableFloaterHormannPlans,
		domain.TableZhuTakaokaProofs,
		domain.TableGoldbergTarjanProofs,
		domain.TableBannaiScans,
		domain.TableAAAPlans,
		domain.TableFJSProofs,
		domain.TableNagamochiIbarakiProofs,
		domain.TableBoothScans,
		domain.TableThielePlans,
		domain.TableReverseColussiProofs,
		domain.TableMatulaProofs,
		domain.TableShiloachVishkinScans,
		domain.TableBulirschStoerPlans,
		domain.TableTunedBMProofs,
		domain.TableGabowMinCutProofs,
		domain.TableJeuringScans,
		domain.TableWynnEpsilonPlans,
		domain.TableApostolicoGiancarloProofs,
		domain.TablePadbergRaoProofs,
		domain.TableKMRScans,
		domain.TableLevinUPlans,
		domain.TableBCMProofs,
		domain.TableGoldbergRaoProofs,
		domain.TableGusfieldTandemScans,
		domain.TableWenigerPlans,
		domain.TableColussiGalilProofs,
		domain.TableCherkasskyGoldbergProofs,
		domain.TableSmythRunScans,
		domain.TableBorweinPlans,
		domain.TableCrochemoreRipostaProofs,
		domain.TableOrlinMaxFlowProofs,
		domain.TableFranekSmythScans,
		domain.TableHomeierPlans,
		domain.TableTwoAlphabetProofs,
		domain.TableKingRaoProofs,
		domain.TableDeolindaLyndonScans,
		domain.TableSidiWPlans,
		domain.TableCrochemoreRytterProofs,
		domain.TablePreflowPushProofs,
		domain.TableBannaiStirlingScans,
		domain.TableLevinUTransformPlans,
		domain.TableGalilAmirProofs,
		domain.TableMKMFlowProofs,
		domain.TableKolpakovRunsScans,
		domain.TableBrezinShanksPlans,
		domain.TableVishkinWitnessProofs,
		domain.TableKarzanovFlowProofs,
		domain.TableMainLorentzRunsScans,
		domain.TableLubkinWPlans,
		domain.TableColeDuelProofs,
		domain.TableCheriyanFlowProofs,
		domain.TableCrochemoreIliopoulosScans,
		domain.TableWynnRhoPlans,
		domain.TableBreslauerDuelProofs,
		domain.TableAhujaOrlinFlowProofs,
		domain.TableBannaiKubicaScans,
		domain.TableLevinUTransPlans,
		domain.TableGalilParkProofs,
		domain.TableGabowScalingProofs,
		domain.TableBadkobehRunsScans,
		domain.TableSidiDTransPlans,
		domain.TableCrochemoreGalilProofs,
		domain.TableSleatorTarjanFlowProofs,
		domain.TableIliopoulosRunsScans,
		domain.TableBrezinskiThielePlans,
		domain.TableGasieniecGalilProofs,
		domain.TableGoldbergBlockingProofs,
		domain.TableRadoszewskiRunsScans,
		domain.TableBrezinskiEpsilonPlans,
		domain.TableKarpPrattProofs,
		domain.TableCherkasskyBlockingProofs,
		domain.TableKubicaRunsScans,
		domain.TableGraggBulirschPlans,
		domain.TableSimonAutomatonProofs,
		domain.TableOrlinScalingProofs,
		domain.TableFraenkelSquaresScans,
		domain.TableStoerNevillePlans,
		domain.TableCrochemoreLecroqProofs,
		domain.TableAhujaOrlinRadixProofs,
		domain.TableBannaiTandemScans,
		domain.TableLevinWenigerPlans,
		domain.TableColussiHancartProofs,
		domain.TableGoldbergTarjanRadixProofs,
		domain.TableMainLorentzSquaresScans,
		domain.TableBrezinskiLevinPlans,
		domain.TableReverseFactorProofs,
		domain.TableOrlinLinMinCostProofs,
		domain.TableApostolicoPreparataScans,
		domain.TableFordSidiPlans,
		domain.TableAllauzenRaffinotProofs,
		domain.TableTardosMinCostProofs,
		domain.TableStoyeGusfieldScans,
		domain.TableBrezinskiThetaPlans,
		domain.TableWuManberProofs,
		domain.TableOutOfKilterProofs,
		domain.TableApostolicoBreslauerScans,
		domain.TableOverholtProcessPlans,
		domain.TableCommentzWalterProofs,
		domain.TableKleinCycleCancelingProofs,
		domain.TableCrochemoreRoutineScans,
		domain.TableLevinVTransPlans,
		domain.TableBaezaYatesGonnetProofs,
		domain.TableBarahonaTardosProofs,
		domain.TableMainLorentzMaxScans,
		domain.TableDrummondLevinPlans,
		domain.TableMyersBitVectorProofs,
		domain.TableWeintraubCycleProofs,
		domain.TableFraenkelSimpsonScans,
		domain.TableHomeierJTransPlans,
	}
}

func deriveDRSnapshotKey(passphrase string, salt []byte) ([]byte, error) {
	if len(strings.TrimSpace(passphrase)) < 12 {
		return nil, fmt.Errorf("%w: snapshot encryption passphrase must be at least 12 characters", ErrInvalidInput)
	}
	// Multi-round SHA-256 stretching + HKDF-SHA256 domain separation (100% stdlib/RawGo)
	acc := sha256.Sum256(append(append([]byte("rawxforge-dr-kdf-v1:"), salt...), []byte(passphrase)...))
	for i := 0; i < 65536; i++ {
		var roundBuf [64]byte
		copy(roundBuf[:32], acc[:])
		copy(roundBuf[32:], salt[:min(32, len(salt))])
		roundBuf[0] ^= byte(i)
		roundBuf[1] ^= byte(i >> 8)
		acc = sha256.Sum256(roundBuf[:])
	}
	return security.DeriveKey(acc[:], "rawxforge-dr-snapshot-aes256-gcm", 32)
}

// ExportControlPlaneSnapshot captures a consistent, AES-256-GCM encrypted disaster-recovery snapshot
// of the entire RawXForge control plane (`store.DB` tables, `Vault` sealed state + shares, Ed25519 builder key,
// ACME certificates, OCI artifact layers, and environment backups). Requires Platform Admin privileges when actor != nil.
func (s *Service) ExportControlPlaneSnapshot(ctx context.Context, actor *domain.User, passphrase string) ([]byte, string, error) {
	if actor != nil && !actor.IsPlatformAdmin {
		s.RecordAudit(ctx, "platform", actor.UserID, actor.Email, "platform", "snapshot", "platform.snapshot_export", "deny", "platform admin required")
		return nil, "", fmt.Errorf("%w: exporting a full control-plane snapshot requires platform administrator privileges", ErrInsufficientRole)
	}
	if len(strings.TrimSpace(passphrase)) < 12 {
		return nil, "", fmt.Errorf("%w: snapshot passphrase must be at least 12 characters", ErrInvalidInput)
	}

	tableDump := make(map[string][]store.Record)
	rowCounts := make(map[string]int)
	if err := s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		for _, tbl := range allDomainTables() {
			recs, err := txAll(tx, tbl)
			if err != nil {
				continue
			}
			sort.Slice(recs, func(i, j int) bool { return recs[i].String("id") < recs[j].String("id") })
			tableDump[tbl] = recs
			rowCounts[tbl] = len(recs)
		}
		return nil
	}); err != nil {
		return nil, "", err
	}

	files := make(map[string][]byte)
	storeBytes, err := json.Marshal(tableDump)
	if err != nil {
		return nil, "", err
	}
	files["store_tables.json"] = storeBytes

	latestSchemaVer := 98
	if migs := domain.Migrations(); len(migs) > 0 {
		latestSchemaVer = migs[len(migs)-1].Version
	}
	manifest := drSnapshotManifest{
		Version:             1,
		CreatedAt:           time.Now().UTC().Format(time.RFC3339),
		SchemaVersion:       latestSchemaVer,
		BuilderPublicKeyHex: hex.EncodeToString(s.builderPub),
		TableRowCounts:      rowCounts,
	}
	manBytes, _ := json.MarshalIndent(manifest, "", "  ")
	files["manifest.json"] = manBytes

	// Capture control-plane secret/key/vault/acme/artifact/backup files
	for _, singleFile := range []string{"app.secret", "builder_ed25519.enc"} {
		full := filepath.Join(s.DataDir, singleFile)
		if raw, rerr := os.ReadFile(full); rerr == nil {
			files["files/"+singleFile] = raw
		}
	}
	if _, ok := files["files/app.secret"]; !ok && len(s.appSecretBytes) > 0 {
		files["files/app.secret"] = append([]byte(nil), s.appSecretBytes...)
	}

	for _, subDir := range []string{"vault", "acme", "artifacts", "backups"} {
		root := filepath.Join(s.DataDir, subDir)
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d == nil || d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			rel, rerr := filepath.Rel(s.DataDir, p)
			if rerr != nil || strings.HasSuffix(rel, ".lock") || strings.HasSuffix(rel, ".tmp") {
				return nil
			}
			if raw, ferr := os.ReadFile(p); ferr == nil {
				files["files/"+filepath.ToSlash(rel)] = raw
			}
			return nil
		})
	}

	innerTarGz, innerSHA, err := profiles.CreateDeterministicTarGz(files)
	if err != nil {
		return nil, "", err
	}

	var salt [32]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return nil, "", err
	}
	key32, err := deriveDRSnapshotKey(passphrase, salt[:])
	if err != nil {
		return nil, "", err
	}
	blk, err := aes.NewCipher(key32)
	if err != nil {
		return nil, "", err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, "", err
	}

	hdr := drEnvelopeHeader{
		Version:       1,
		KeyGeneration: 1,
		KDF:           "sha256-65536+hkdf-sha256",
		SaltHex:       hex.EncodeToString(salt[:]),
		NonceHex:      hex.EncodeToString(nonce),
		InnerSHA256:   innerSHA,
		CreatedAt:     manifest.CreatedAt,
	}
	hdrJSON, _ := json.Marshal(hdr)
	aad := append([]byte(drSnapshotAAD+":"), hdrJSON...)
	ciphertext := gcm.Seal(nil, nonce, innerTarGz, aad)

	var out bytes.Buffer
	out.WriteString(drSnapshotMagic)
	out.Write(hdrJSON)
	out.WriteByte('\n')
	out.Write(ciphertext)

	outerBytes := out.Bytes()
	outerSum := sha256.Sum256(outerBytes)
	outerSHA := hex.EncodeToString(outerSum[:])

	if actor != nil {
		s.RecordAudit(ctx, "platform", actor.UserID, actor.Email, "platform", "snapshot", "platform.snapshot_export", "allow",
			fmt.Sprintf("exported AES-256-GCM control-plane snapshot (%d bytes, sha256=%s)", len(outerBytes), outerSHA[:12]))
	}
	return outerBytes, outerSHA, nil
}

// RewrapControlPlaneSnapshotPassphrase authenticates and decrypts an AES-256-GCM `.rfdr` disaster-recovery
// archive under oldPassphrase, verifies the inner SHA-256 and manifest without mutating inner tar.gz bytes,
// and re-seals it under a fresh 256-bit salt, 96-bit GCM nonce, AAD-bound header, and newPassphrase.
func RewrapControlPlaneSnapshotPassphrase(encryptedBytes []byte, oldPassphrase, newPassphrase string) ([]byte, SnapshotRewrapReport, error) {
	if len(strings.TrimSpace(newPassphrase)) < 12 {
		return nil, SnapshotRewrapReport{}, fmt.Errorf("%w: new snapshot passphrase must be at least 12 characters", ErrInvalidInput)
	}
	if strings.TrimSpace(oldPassphrase) == strings.TrimSpace(newPassphrase) {
		return nil, SnapshotRewrapReport{}, fmt.Errorf("%w: new snapshot passphrase must differ from old passphrase", ErrInvalidInput)
	}
	if !bytes.HasPrefix(encryptedBytes, []byte(drSnapshotMagic)) {
		return nil, SnapshotRewrapReport{}, fmt.Errorf("%w: unrecognized snapshot header (expected RFDR1)", ErrInvalidInput)
	}
	prevOuterSum := sha256.Sum256(encryptedBytes)
	prevOuterSHA := hex.EncodeToString(prevOuterSum[:])

	rest := encryptedBytes[len(drSnapshotMagic):]
	nlIdx := bytes.IndexByte(rest, '\n')
	if nlIdx <= 0 {
		return nil, SnapshotRewrapReport{}, fmt.Errorf("%w: malformed snapshot envelope header", ErrInvalidInput)
	}
	hdrJSON := rest[:nlIdx]
	ciphertext := rest[nlIdx+1:]

	var hdr drEnvelopeHeader
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil || hdr.Version != 1 {
		return nil, SnapshotRewrapReport{}, fmt.Errorf("%w: invalid snapshot header metadata", ErrInvalidInput)
	}
	salt, err1 := hex.DecodeString(hdr.SaltHex)
	nonce, err2 := hex.DecodeString(hdr.NonceHex)
	if err1 != nil || err2 != nil || len(salt) != 32 {
		return nil, SnapshotRewrapReport{}, fmt.Errorf("%w: invalid salt or nonce in snapshot header", ErrInvalidInput)
	}

	oldKey32, err := deriveDRSnapshotKey(oldPassphrase, salt)
	if err != nil {
		return nil, SnapshotRewrapReport{}, err
	}
	oldBlk, err := aes.NewCipher(oldKey32)
	if err != nil {
		return nil, SnapshotRewrapReport{}, err
	}
	oldGCM, err := cipher.NewGCM(oldBlk)
	if err != nil || len(nonce) != oldGCM.NonceSize() {
		return nil, SnapshotRewrapReport{}, fmt.Errorf("%w: invalid AES-GCM nonce length", ErrInvalidInput)
	}
	oldAAD := append([]byte(drSnapshotAAD+":"), hdrJSON...)
	innerTarGz, err := oldGCM.Open(nil, nonce, ciphertext, oldAAD)
	if err != nil {
		return nil, SnapshotRewrapReport{}, fmt.Errorf("%w: snapshot envelope authentication failed during re-wrap (wrong old passphrase or tampered tag/AAD)", ErrUnauthenticated)
	}
	innerSum := sha256.Sum256(innerTarGz)
	gotInnerSHA := hex.EncodeToString(innerSum[:])
	if !strings.EqualFold(gotInnerSHA, hdr.InnerSHA256) {
		return nil, SnapshotRewrapReport{}, fmt.Errorf("%w: snapshot inner digest mismatch during re-wrap", ErrUnauthenticated)
	}

	// Verify inner archive extracts manifest.json cleanly without modifying innerTarGz.
	tmpStage, err := os.MkdirTemp("", "rf-dr-rewrap-verify-*")
	if err != nil {
		return nil, SnapshotRewrapReport{}, err
	}
	defer func() { _ = os.RemoveAll(tmpStage) }()
	if _, err := profiles.ExtractVerifiedTarGz(innerTarGz, hdr.InnerSHA256, tmpStage); err != nil {
		return nil, SnapshotRewrapReport{}, fmt.Errorf("%w: inner archive verification failed: %v", ErrUnauthenticated, err)
	}
	var man drSnapshotManifest
	if manRaw, rErr := os.ReadFile(filepath.Join(tmpStage, "manifest.json")); rErr == nil {
		_ = json.Unmarshal(manRaw, &man)
	}

	var newSalt [32]byte
	if _, err := rand.Read(newSalt[:]); err != nil {
		return nil, SnapshotRewrapReport{}, err
	}
	newKey32, err := deriveDRSnapshotKey(newPassphrase, newSalt[:])
	if err != nil {
		return nil, SnapshotRewrapReport{}, err
	}
	newBlk, err := aes.NewCipher(newKey32)
	if err != nil {
		return nil, SnapshotRewrapReport{}, err
	}
	newGCM, err := cipher.NewGCM(newBlk)
	if err != nil {
		return nil, SnapshotRewrapReport{}, err
	}
	newNonce := make([]byte, newGCM.NonceSize())
	if _, err := rand.Read(newNonce); err != nil {
		return nil, SnapshotRewrapReport{}, err
	}

	prevGen := hdr.KeyGeneration
	if prevGen < 1 {
		prevGen = 1
	}
	newGen := prevGen + 1
	nowStr := time.Now().UTC().Format(time.RFC3339)
	newHdr := drEnvelopeHeader{
		Version:       1,
		KeyGeneration: newGen,
		KDF:           "sha256-65536+hkdf-sha256",
		SaltHex:       hex.EncodeToString(newSalt[:]),
		NonceHex:      hex.EncodeToString(newNonce),
		InnerSHA256:   hdr.InnerSHA256,
		CreatedAt:     nowStr,
	}
	newHdrJSON, _ := json.Marshal(newHdr)
	newAAD := append([]byte(drSnapshotAAD+":"), newHdrJSON...)
	newCiphertext := newGCM.Seal(nil, newNonce, innerTarGz, newAAD)

	var out bytes.Buffer
	out.WriteString(drSnapshotMagic)
	out.Write(newHdrJSON)
	out.WriteByte('\n')
	out.Write(newCiphertext)
	newOuterBytes := out.Bytes()
	newOuterSum := sha256.Sum256(newOuterBytes)
	newOuterSHA := hex.EncodeToString(newOuterSum[:])

	return newOuterBytes, SnapshotRewrapReport{
		PreviousOuterSHA256:  prevOuterSHA,
		NewOuterSHA256:       newOuterSHA,
		InnerSHA256:          hdr.InnerSHA256,
		InnerSHA256Preserved: gotInnerSHA == hdr.InnerSHA256,
		PreviousGeneration:   prevGen,
		NewGeneration:        newGen,
		SchemaVersion:        man.SchemaVersion,
		RewrappedBytes:       len(newOuterBytes),
		RewrappedAt:          nowStr,
	}, nil
}

// RestoreControlPlaneSnapshot verifies and decrypts an AES-256-GCM control-plane snapshot archive
// and restores `store.DB`, `Vault`, Ed25519 builder keys, ACME certs, and artifacts into targetDataDir.
func RestoreControlPlaneSnapshot(ctx context.Context, targetDataDir string, encryptedBytes []byte, passphrase string) (SnapshotRestoreReport, error) {
	cleanTarget := filepath.Clean(strings.TrimSpace(targetDataDir))
	if cleanTarget == "" {
		return SnapshotRestoreReport{}, errors.New("control: targetDataDir is required")
	}
	if !bytes.HasPrefix(encryptedBytes, []byte(drSnapshotMagic)) {
		return SnapshotRestoreReport{}, fmt.Errorf("%w: unrecognized snapshot header (expected RFDR1)", ErrInvalidInput)
	}
	rest := encryptedBytes[len(drSnapshotMagic):]
	nlIdx := bytes.IndexByte(rest, '\n')
	if nlIdx <= 0 {
		return SnapshotRestoreReport{}, fmt.Errorf("%w: malformed snapshot envelope header", ErrInvalidInput)
	}
	hdrJSON := rest[:nlIdx]
	ciphertext := rest[nlIdx+1:]

	var hdr drEnvelopeHeader
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil || hdr.Version != 1 {
		return SnapshotRestoreReport{}, fmt.Errorf("%w: invalid snapshot header metadata", ErrInvalidInput)
	}
	salt, err1 := hex.DecodeString(hdr.SaltHex)
	nonce, err2 := hex.DecodeString(hdr.NonceHex)
	if err1 != nil || err2 != nil || len(salt) != 32 {
		return SnapshotRestoreReport{}, fmt.Errorf("%w: invalid salt or nonce in snapshot header", ErrInvalidInput)
	}

	key32, err := deriveDRSnapshotKey(passphrase, salt)
	if err != nil {
		return SnapshotRestoreReport{}, err
	}
	blk, err := aes.NewCipher(key32)
	if err != nil {
		return SnapshotRestoreReport{}, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil || len(nonce) != gcm.NonceSize() {
		return SnapshotRestoreReport{}, fmt.Errorf("%w: invalid AES-GCM nonce length", ErrInvalidInput)
	}
	aad := append([]byte(drSnapshotAAD+":"), hdrJSON...)
	innerTarGz, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return SnapshotRestoreReport{}, fmt.Errorf("%w: snapshot decryption or integrity verification failed (wrong passphrase or tampered archive)", ErrUnauthenticated)
	}

	parentDir := filepath.Dir(cleanTarget)
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return SnapshotRestoreReport{}, err
	}
	stageExtract, err := os.MkdirTemp(parentDir, "rf-dr-extract-*")
	if err != nil {
		return SnapshotRestoreReport{}, err
	}
	defer func() { _ = os.RemoveAll(stageExtract) }()

	extractedCnt, err := profiles.ExtractVerifiedTarGz(innerTarGz, hdr.InnerSHA256, stageExtract)
	if err != nil {
		return SnapshotRestoreReport{}, fmt.Errorf("snapshot inner archive verification failed: %w", err)
	}

	manBytes, err := os.ReadFile(filepath.Join(stageExtract, "manifest.json"))
	if err != nil {
		return SnapshotRestoreReport{}, fmt.Errorf("snapshot missing manifest.json: %w", err)
	}
	var man drSnapshotManifest
	if err := json.Unmarshal(manBytes, &man); err != nil {
		return SnapshotRestoreReport{}, err
	}
	storeBytes, err := os.ReadFile(filepath.Join(stageExtract, "store_tables.json"))
	if err != nil {
		return SnapshotRestoreReport{}, fmt.Errorf("snapshot missing store_tables.json: %w", err)
	}
	var tableDump map[string][]store.Record
	if err := json.Unmarshal(storeBytes, &tableDump); err != nil {
		return SnapshotRestoreReport{}, err
	}

	// Build restored data directory in a clean staging tree first so targetDataDir is never left half-written
	stageDataDir, err := os.MkdirTemp(parentDir, "rf-dr-datadir-*")
	if err != nil {
		return SnapshotRestoreReport{}, err
	}
	defer func() { _ = os.RemoveAll(stageDataDir) }()

	filesRoot := filepath.Join(stageExtract, "files")
	if st, serr := os.Stat(filesRoot); serr == nil && st.IsDir() {
		err = filepath.WalkDir(filesRoot, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d == nil {
				return werr
			}
			rel, rerr := filepath.Rel(filesRoot, p)
			if rerr != nil || rel == "." {
				return nil
			}
			dest := filepath.Join(stageDataDir, rel)
			if d.IsDir() {
				return os.MkdirAll(dest, 0o700)
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
				return err
			}
			raw, ferr := os.ReadFile(p)
			if ferr != nil {
				return ferr
			}
			return os.WriteFile(dest, raw, 0o600)
		})
		if err != nil {
			return SnapshotRestoreReport{}, err
		}
	}

	appSecretRaw, err := os.ReadFile(filepath.Join(stageDataDir, "app.secret"))
	if err != nil || len(strings.TrimSpace(string(appSecretRaw))) < 16 {
		return SnapshotRestoreReport{}, errors.New("restored snapshot missing valid app.secret")
	}
	secretBytes := []byte(strings.TrimSpace(string(appSecretRaw)))

	// Reconstruct store.DB encrypted under the restored app.secret
	db, err := store.Open(filepath.Join(stageDataDir, "db"))
	if err != nil {
		return SnapshotRestoreReport{}, err
	}
	if storeAES, derr := security.DeriveKey(secretBytes, "rawgo-core-store-aes256", 32); derr == nil {
		db.SetEncryptionKey(storeAES)
	}
	mig, err := store.NewMigrator(db, domain.Migrations()...)
	if err != nil {
		_ = db.Close()
		return SnapshotRestoreReport{}, err
	}
	if _, err := mig.Up(ctx); err != nil {
		_ = db.Close()
		return SnapshotRestoreReport{}, err
	}

	restoredTables := 0
	restoredRows := 0
	if err := db.WithTx(ctx, func(tx *store.Tx) error {
		for _, tbl := range allDomainTables() {
			rows := tableDump[tbl]
			if len(rows) == 0 {
				continue
			}
			restoredTables++
			for _, rec := range rows {
				if _, uerr := tx.Upsert(tbl, rec); uerr != nil {
					return fmt.Errorf("restore table %s row %s: %w", tbl, rec.String("id"), uerr)
				}
				restoredRows++
			}
		}
		return nil
	}); err != nil {
		_ = db.Close()
		return SnapshotRestoreReport{}, err
	}
	if err := db.Close(); err != nil {
		return SnapshotRestoreReport{}, err
	}

	// Verify restored Vault opens and unseals cleanly with restored app.secret
	vlt, err := openAndUnsealVault(filepath.Join(stageDataDir, "vault"), secretBytes)
	if err != nil {
		return SnapshotRestoreReport{}, fmt.Errorf("restored Vault verification failed: %w", err)
	}
	vlt.Seal()

	// Remove bootstrap.token if users were restored so bootstrap cannot be re-run
	if len(tableDump[domain.TableUsers]) > 0 {
		_ = os.Remove(filepath.Join(stageDataDir, "bootstrap.token"))
	}

	_ = os.RemoveAll(cleanTarget)
	if err := os.Rename(stageDataDir, cleanTarget); err != nil {
		return SnapshotRestoreReport{}, err
	}

	return SnapshotRestoreReport{
		TargetDataDir:       cleanTarget,
		RestoredFiles:       extractedCnt,
		RestoredTables:      restoredTables,
		RestoredRows:        restoredRows,
		BuilderPublicKeyHex: man.BuilderPublicKeyHex,
		InnerSHA256:         hdr.InnerSHA256,
		TableRowCounts:      man.TableRowCounts,
	}, nil
}

// SelfHostKitOptions configures the turnkey production RawXForge Control Plane self-hosting kit.
type SelfHostKitOptions struct {
	Domain     string
	ListenAddr string
	DataDir    string
}

// GenerateSelfHostKit produces a deterministic `.tar.gz` archive containing hardened Linux `systemd` service units,
// TLS 1.3 `Caddyfile` reverse proxy config, automated encrypted DR backup cron script, and operator runbook.
func GenerateSelfHostKit(opts SelfHostKitOptions) ([]byte, string, error) {
	dom := strings.ToLower(strings.TrimSpace(opts.Domain))
	if dom == "" {
		dom = "forge.example.com"
	}
	listen := strings.TrimSpace(opts.ListenAddr)
	if listen == "" {
		listen = "127.0.0.1:8090"
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = "/var/lib/rawxforge"
	}

	systemdUnit := fmt.Sprintf(`[Unit]
Description=RawXForge Management Control Plane (FIRST PRINCIPLE LAB, LLC)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=rawxforge
Group=rawxforge
WorkingDirectory=/opt/rawxforge
EnvironmentFile=-/etc/rawxforge/rawxforge.env
ExecStart=/usr/local/bin/rawxforge serve --app-root /opt/rawxforge --data-dir %s --http-addr %s
Restart=on-failure
RestartSec=3
LimitNOFILE=65535
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=%s

[Install]
WantedBy=multi-user.target
`, dataDir, listen, dataDir)

	caddyfile := fmt.Sprintf(`# RawXForge Production TLS 1.3 Reverse Proxy (Caddy v2)
%s {
	encode zstd gzip

	# Stream real-time tenant SSE operation events without proxy buffering
	@sse path /api/v1/events*
	handle @sse {
		reverse_proxy %s {
			flush_interval -1
		}
	}

	handle {
		reverse_proxy %s
	}
}
`, dom, listen, listen)

	envExample := fmt.Sprintf(`# /etc/rawxforge/rawxforge.env (chmod 0600, owned by root:rawxforge)
RAWXFORGE_URL=https://%s
# Optional: restrict selectable profiles to a comma-separated subset
# RAWXFORGE_ENABLED_PROFILES=nexosjs,rawnode,rawgo,rawpy,rawphp,rawpress,rawrust,rawcpp
`, dom)

	installScript := fmt.Sprintf(`#!/usr/bin/env bash
# Turnkey RawXForge Control Plane Self-Hosting Installer (Ubuntu 22.04/24.04 & Debian 12)
set -euo pipefail

DOMAIN="${1:-%s}"
DATA_DIR="%s"

if [ "$(id -u)" -ne 0 ]; then
  echo "Run as root: sudo bash scripts/install-control-plane.sh ${DOMAIN}" >&2
  exit 1
fi

id -u rawxforge >/dev/null 2>&1 || useradd --system --home-dir "${DATA_DIR}" --shell /usr/sbin/nologin rawxforge
install -d -m 0700 -o rawxforge -g rawxforge "${DATA_DIR}"
install -d -m 0750 -o root -g rawxforge /etc/rawxforge
install -d -m 0755 /opt/rawxforge

if [ ! -f /etc/rawxforge/rawxforge.env ]; then
  install -m 0640 -o root -g rawxforge config/rawxforge.env.example /etc/rawxforge/rawxforge.env
fi

install -m 0644 systemd/rawxforge.service /etc/systemd/system/rawxforge.service
systemctl daemon-reload
systemctl enable --now rawxforge.service

echo "RawXForge service active on %s."
echo "Read one-time setup token from: ${DATA_DIR}/bootstrap.token"
echo "Apply caddy/Caddyfile to expose https://${DOMAIN} with automatic TLS."
`, dom, dataDir, listen)

	drCronScript := fmt.Sprintf(`#!/usr/bin/env bash
# Daily Encrypted Control-Plane Disaster-Recovery Snapshot
set -euo pipefail

: "${RAWXFORGE_SNAPSHOT_PASSPHRASE:?Set RAWXFORGE_SNAPSHOT_PASSPHRASE (>= 12 chars) in /etc/rawxforge/dr.env}"
OUT_DIR="${1:-/var/backups/rawxforge}"
install -d -m 0700 "${OUT_DIR}"
STAMP="$(date -u +%%Y%%m%%dT%%H%%M%%SZ)"

/usr/local/bin/rawxforge snapshot \
  --data-dir "%s" \
  --passphrase "${RAWXFORGE_SNAPSHOT_PASSPHRASE}" \
  --out "${OUT_DIR}/rawxforge-cp-${STAMP}.rfdr"

find "${OUT_DIR}" -name 'rawxforge-cp-*.rfdr' -mtime +14 -delete
`, dataDir)

	readme := fmt.Sprintf(`# RawXForge Self-Hosting & Disaster Recovery Kit

Target Domain: https://%s
Local Control Listener: http://%s
Durable State Directory: %s

## Included Files
- systemd/rawxforge.service — Hardened Linux systemd service unit (NoNewPrivileges, ProtectSystem=strict)
- caddy/Caddyfile — Production HTTPS/TLS 1.3 reverse proxy with unbuffered SSE streaming
- config/rawxforge.env.example — 0600 environment configuration template
- scripts/install-control-plane.sh — Idempotent Ubuntu/Debian setup script
- scripts/daily-dr-snapshot.sh — Automated AES-256-GCM control-plane snapshot & 14-day retention script

## Disaster Recovery Commands
1. Create encrypted snapshot:
   rawxforge snapshot --data-dir %s --passphrase "<min-12-char-passphrase>" --out ./rawxforge.rfdr

2. Restore onto a fresh host:
   systemctl stop rawxforge || true
   rawxforge snapshot-restore --in ./rawxforge.rfdr --target-data-dir %s --passphrase "<min-12-char-passphrase>"
   chown -R rawxforge:rawxforge %s
   systemctl start rawxforge
`, dom, listen, dataDir, dataDir, dataDir, dataDir)

	files := map[string][]byte{
		"systemd/rawxforge.service":        []byte(systemdUnit),
		"caddy/Caddyfile":                  []byte(caddyfile),
		"config/rawxforge.env.example":     []byte(envExample),
		"scripts/install-control-plane.sh": []byte(installScript),
		"scripts/daily-dr-snapshot.sh":     []byte(drCronScript),
		"README.md":                        []byte(readme),
	}
	return profiles.CreateDeterministicTarGz(files)
}
