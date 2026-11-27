package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/billing"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/primitives/auth"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sdspa"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
)

type pageData struct {
	PageTitle                 string
	View                      string
	Nav                       string
	CurrentPath               string
	CSRFToken                 string
	SDSPAHead                 template.HTML
	FlashSuccess              string
	FlashError                string
	FormDraft                 map[string]string
	User                      *domain.User
	UserOrgs                  []domain.Organization
	ActiveOrg                 domain.Organization
	ActiveMembership          domain.Membership
	Permissions               uiPermissions
	SetupFlow                 setupFlowState
	CurrentEnvironmentLabel   string
	CurrentEnvironmentTone    string
	OnlineServerCount         int
	HealthyEnvironmentCount   int
	Memberships               []domain.Membership
	Projects                  []domain.Project
	Services                  []domain.Service
	Environments              []domain.Environment
	Servers                   []domain.Server
	Repositories              []domain.RepositoryConnection
	Secrets                   []domain.SecretMetadata
	Operations                []domain.Operation
	OperationRows             []operationSummaryRow
	SelectedOperation         *domain.Operation
	SelectedOpRow             *operationSummaryRow
	SelectedOpEnvStatus       *environmentReleaseStatus
	SelectedOpLogs            []domain.OperationLogEntry
	LastLogSeq                int
	WatchOperationID          string
	Releases                  []domain.Release
	ReleaseRows               []releaseHistoryRow
	EnvironmentStatuses       []environmentReleaseStatus
	Backups                   []domain.BackupRecord
	AuditEvents               []domain.AuditEventRecord
	FrameworkRows             []frameworkMatrixRow
	QualifiedFrameworkCount   int
	SelectableProfileCount    int
	DeclaredProfileScopeCount int
	TargetQualifiedCount      int
	EvaluatedTargetLabel      string
	ProfileTargetOptions      []string
	ProfileDetail             *profileDetailView
	ActiveBYOSKit             *byosKitView
	CommercialCatalog         billing.CommercialCatalog
	ActivePlan                billing.PlanSpec
	TotalAuditCount           int
	DeniedAuditCount          int
	SucceededOpCount          int
	FailedOpCount             int
	AuditQuery                string
	AuditOutcomeFilter        string
	DomainsTLS                []domain.DomainTLSRecord
	Workers                   []domain.SupervisedWorkerSpec
	Schedules                 []domain.ScheduledTaskSpec
	EnvNames                  map[string]string
	PreviewEnvironments       []domain.Environment
	HostTelemetry             []HostTelemetrySnapshot
	AlertWebhooks             []domain.AlertWebhookRecord
	APITokens                 []domain.APITokenRecord
	MintedAPITokenRaw         string
	MintedAPITokenName        string
	MintedAPITokenRole        string
	MFAPendingEmail           string
	MFARecoveryMode           bool
	TOTPSetup                 *TOTPSetupView
	MFARecoveryCodes          []string
	OwnerCount                int
	LiveEnvLogs               *liveEnvLogsView
	BackingServices           []backingServiceView
	SMTPConfig                domain.OutboundSMTPConfig
	OutboundEmails            []domain.OutboundEmailRecord
	BillingGateway            domain.BillingGatewayConfig
	ProviderConnections       []domain.ProviderConnection
	S3Target                  domain.S3BackupTargetConfig
	PasskeyMgmt               auth.PasskeyManagementPayloadJSON
	EdgeShieldPolicies        []domain.EdgeShieldPolicyRecord
	L4Routes                  []domain.L4StreamRouteRecord
	ReleaseTasks              []domain.ReleaseTaskRecord
	UptimeProbes              []domain.UptimeProbeRecord
	MetricsTokens             []domain.MetricsScrapeTokenRecord
	MintedMetricsTokenRaw     string
	MintedMetricsTokenName    string
	OpenMetricsScrapeURL      string
	PublicSSOProviders        []PublicSSOProviderSummary
	SSOConfigs                []domain.OIDCSSOConfigRecord
	SSOCallbackURL            string
	ReleaseAttestations       []domain.ReleaseAttestationRecord
	StatusPageConfig          domain.StatusPageConfigRecord
	PublicStatusURL           string
	RetentionPolicy           domain.BackupRetentionPolicyRecord
	CanaryPolicies            []domain.CanaryPolicyRecord
	CanaryByEnv               map[string]domain.CanaryPolicyRecord
	SecretRotationPolicies    []domain.SecretRotationPolicyRecord
	EdgeCachePolicies         []domain.EdgeCachePolicyRecord
	AuditChainSummary         AuditChainVerificationSummary
	FeatureFlags              []domain.FeatureFlagRecord
	GuardrailPolicies         []domain.GuardrailPolicyRecord
	ApprovalRequests          []domain.ApprovalRequestRecord
	TelemetryAnomalies        []domain.TelemetryAnomalyRecord
	TSDBSeriesCount           int
	TSDBSamplesTotal          uint64
	ShadowMirrors             []domain.ShadowMirrorPolicyRecord
	WorkloadCronJobs          []domain.WorkloadCronJobRecord
	MeshIdentities            []domain.MeshIdentityRecord
	FinOpsBudget              domain.FinOpsBudgetRecord
	FinOpsReport              payment.FinOpsBurnReport
	EdgeWAFPolicies           []domain.EdgeWAFPolicyRecord
	ResiliencePolicies        []domain.ResiliencePolicyRecord
	SchemaMigrations          []domain.SchemaMigrationLedgerRecord
	JITGrants                 []domain.JITAccessGrantRecord
	TracePolicies             []domain.TracePolicyRecord
	WasmPlugins               []domain.WasmEdgePluginRecord
	DriftRuns                 []domain.DriftReconcileRunRecord
	PQCAttestations           []domain.PQCAttestationRecord
	RaftClusters              []domain.RaftQuorumClusterRecord
	ChaosGameDays             []domain.ChaosGameDayRecord
	EgressPolicies            []domain.EgressFirewallPolicyRecord
	ProfileSnapshots          []domain.RuntimeProfileSnapshotRecord
	GeoDNSPolicies            []domain.GeoDNSPolicyRecord
	EnclaveAttestations       []domain.EnclaveAttestationRecord
	CDCStream                 domain.CDCStreamLedgerRecord
	AutoscalerPolicies        []domain.AutoscalerPolicyRecord
	PrivacyPipeline           domain.PrivacyPipelinePolicyRecord
	AdmissionPolicy           domain.AdmissionPolicyBundleRecord
	CRDTMeshes                []domain.CRDTMeshStateRecord
	SandboxProfiles           []domain.BehavioralSandboxProfileRecord
	ZKPAudits                 []domain.ZKPSolvencyAuditRecord
	ThresholdCeremonies       []domain.BFTThresholdCeremonyRecord
	WorkflowSagas             []domain.WorkflowSagaRunRecord
	OLAPLakehouse             domain.OLAPLakehouseSummaryRecord
	FHEBlindLedger            domain.FHEBlindMeteringLedgerRecord
	WasmComponents            []domain.WasmComponentSandboxRecord
	CausalIncidents           []domain.CausalIncidentReportRecord
	DualControlQuorums        []domain.DualControlQuorumRecord
	ErasureVaults             []domain.ErasureBackupVaultRecord
	BuchiSafetyChecks         []domain.BuchiSafetyCheckRecord
	PIRScreenings             []domain.PIRScreeningReceiptRecord
	SpotAuctions              []domain.SpotAuctionRoundRecord
	TransparencyGossipAudits  []domain.TransparencyGossipAuditRecord
	PSICohortQueries          []domain.PSICohortAnalyticsRecord
	DigitalTwinRuns           []domain.DigitalTwinRunRecord
	ReproducibilityReceipts   []domain.ReproducibilityReceiptRecord
	SMTReachabilityProofs     []domain.SMTReachabilityProofRecord
	ORAMSecretReceipts        []domain.ORAMSecretReceiptRecord
	WassersteinCanaryGates    []domain.WassersteinCanaryGateRecord
	PetriRunbookCerts         []domain.PetriRunbookCertRecord
	AbsInterpGuardrailProofs  []domain.AbsInterpGuardrailProofRecord
	GarbledSLAAuctions        []domain.GarbledSLAAuctionRecord
	SketchDDoSTelemetry       []domain.SketchDDoSTelemetryRecord
	DatalogAuthzProofs        []domain.DatalogAuthzProofRecord
	EGraphRoutingPlans        []domain.EGraphRoutingPlanRecord
	TimedAutoLeaseCerts       []domain.TimedAutoLeaseCertRecord
	TDAPhaseAnomalies         []domain.TDAPhaseAnomalyRecord
	SessionProtocolChecks     []domain.SessionProtocolCheckRecord
	KATPacketProofs           []domain.KATPacketProofRecord
	DDLHybridProofs           []domain.DDLHybridProofRecord
	MatrixProfileDiscords     []domain.MatrixProfileDiscordRecord
	SepLogicFrameProofs       []domain.SepLogicFrameProofRecord
	CICDependentProofs        []domain.CICDependentProofRecord
	CBFSafetyFilters          []domain.CBFSafetyFilterRecord
	KoopmanForecasts          []domain.KoopmanForecastRecord
	RelyGuaranteeProofs       []domain.RelyGuaranteeProofRecord
	HoTTPushoutProofs         []domain.HoTTPushoutProofRecord
	RHMPCPlans                []domain.RHMPCPlanRecord
	WaveletRGScans            []domain.WaveletRGScanRecord
	ChoreographyProofs        []domain.ChoreographyProofRecord
	LinearLogicProofs         []domain.LinearLogicProofRecord
	HInfinitySyntheses        []domain.HInfinitySynthesisRecord
	SheafCohomologyProofs     []domain.SheafCohomologyProofRecord
	HyperPropProofs           []domain.HyperPropProofRecord
	RelAlgProofs              []domain.RelAlgProofRecord
	HJIReachProofs            []domain.HJIReachProofRecord
	RoughPathScans            []domain.RoughPathScanRecord
	VCGMechClearings          []domain.VCGMechClearingRecord
	ByzQuorumProofs           []domain.ByzQuorumProofRecord
	DPORProofs                []domain.DPORConcurrencyProofRecord
	ConformalScans            []domain.ConformalSLAScanRecord
	FarkasProofs              []domain.FarkasDualProofRecord
	RamadgeProofs             []domain.RamadgeSupervisorProofRecord
	SOSProofs                 []domain.SOSBarrierProofRecord
	EProcessGates             []domain.EProcessMartingaleRecord
	CoalitionAllocations      []domain.CoreCoalitionAllocationRecord
	PRISMMDPProofs            []domain.PRISMMDPProofRecord
	STLRobustScans            []domain.STLRobustScanRecord
	HawkesScans               []domain.HawkesCascadeScanRecord
	GaleShapleyMatches        []domain.GaleShapleyMatchRecord
	MeanFieldProofs           []domain.MeanFieldProofRecord
	SNCBoundsProofs           []domain.SNCBoundsProofRecord
	BeliefPropScans           []domain.BeliefPropScanRecord
	CVaRCapacityPlans         []domain.CVaRCapacityPlanRecord
	ZonotopeProofs            []domain.ZonotopeProofRecord
	POMDPPlans                []domain.POMDPCanaryPlanRecord
	WassersteinDROPlans       []domain.WassersteinDROPlanRecord
	SubmodularPlacements      []domain.SubmodularPlacementRecord
	MaxPlusProofs             []domain.MaxPlusProofRecord
	CMDPPlans                 []domain.CMDPPlanRecord
	CEGARProofs               []domain.CEGARProofRecord
	MirrorProxPlans           []domain.MirrorProxPlanRecord
	DriftPenaltyPlans         []domain.DriftPenaltyPlanRecord
	ParityGameProofs          []domain.ParityGameProofRecord
	CFRRegretProofs           []domain.CFRRegretProofRecord
	SDFDataflowPlans          []domain.SDFDataflowPlanRecord
	MeanPayoffProofs          []domain.MeanPayoffProofRecord
	IntervalODEProofs         []domain.IntervalODEProofRecord
	BlackwellPlans            []domain.BlackwellPlanRecord
	ConvexHullScans           []domain.ConvexHullScanRecord
	DantzigWolfePlans         []domain.DantzigWolfePlanRecord
	AumannCEPProofs           []domain.AumannCEPProofRecord
	KellyCriterionPlans       []domain.KellyCriterionPlanRecord
	SinkhornBaryScans         []domain.SinkhornBaryScanRecord
	BranchBoundPlans          []domain.BranchBoundPlanRecord
	PontryaginProofs          []domain.PontryaginProofRecord
	SteinVariationalPlans     []domain.SteinVariationalPlanRecord
	ViterbiHMMScans           []domain.ViterbiHMMScanRecord
	GittinsIndexSchedules     []domain.GittinsIndexScheduleRecord
	BirkhoffVonProofs         []domain.BirkhoffSwitchProofRecord
	WaldSequentialGates       []domain.WaldSequentialGateRecord
	KalmanUKFPlans            []domain.KalmanUKFPlanRecord
	HungarianPlans            []domain.HungarianPlanRecord
	LagrangianDualProofs      []domain.LagrangianDualProofRecord
	IsotonicRegScans          []domain.IsotonicRegScanRecord
	ThompsonSampPlans         []domain.ThompsonSampPlanRecord
	ADMMConvexPlans           []domain.ADMMConvexPlanRecord
	EdmondsKarpProofs         []domain.EdmondsKarpProofRecord
	BendersDecompPlans        []domain.BendersDecompPlanRecord
	DualAveragingPlans        []domain.DualAveragingPlanRecord
	BellmanFordProofs         []domain.BellmanFordProofRecord
	TarjanSCCProofs           []domain.TarjanSCCProofRecord
	EllipsoidProofs           []domain.EllipsoidProofRecord
	KaczmarzScans             []domain.KaczmarzScanRecord
	FloydWarshallProofs       []domain.FloydWarshallProofRecord
	BoruvkaProofs             []domain.BoruvkaProofRecord
	SinkhornKnoppPlans        []domain.SinkhornKnoppPlanRecord
	GomoryCutPlans            []domain.GomoryCutPlanRecord
	AStarProofs               []domain.AStarProofRecord
	KruskalProofs             []domain.KruskalProofRecord
	ConjugateGradScans        []domain.ConjugateGradScanRecord
	KarmarkarPlans            []domain.KarmarkarPlanRecord
	DijkstraProofs            []domain.DijkstraProofRecord
	PrimProofs                []domain.PrimProofRecord
	GMRESScans                []domain.GMRESScanRecord
	ProximalGradPlans         []domain.ProximalGradPlanRecord
	SimplexProofs             []domain.SimplexProofRecord
	PageRankProofs            []domain.PageRankProofRecord
	QRHouseholderScans        []domain.QRHouseholderScanRecord
	NelderMeadPlans           []domain.NelderMeadPlanRecord
	CholeskyProofs            []domain.CholeskyProofRecord
	FordFulkersonProofs       []domain.FordFulkersonProofRecord
	LevinsonScans             []domain.LevinsonScanRecord
	SubgradientPlans          []domain.SubgradientPlanRecord
	EdmondsBlossomProofs      []domain.EdmondsBlossomProofRecord
	JohnsonsAPSPProofs        []domain.JohnsonsAPSPProofRecord
	MINRESScans               []domain.MINRESScanRecord
	BrentPlans                []domain.BrentPlanRecord
	KuhnMunkresProofs         []domain.KuhnMunkresProofRecord
	GrahamScanProofs          []domain.GrahamScanProofRecord
	ConjugateResidualScans    []domain.ConjugateResidualScanRecord
	FrankWolfeLPPlans         []domain.FrankWolfeLPPlanRecord
	TarjanBridgeProofs        []domain.TarjanBridgeProofRecord
	KargerMinCutProofs        []domain.KargerMinCutProofRecord
	SYMMLQScans               []domain.SYMMLQScanRecord
	GoldenSectionPlans        []domain.GoldenSectionPlanRecord
	KosarajuSCCProofs         []domain.KosarajuSCCProofRecord
	JarvisMarchProofs         []domain.JarvisMarchProofRecord
	TFQMRScans                []domain.TFQMRScanRecord
	ShubertPiyavskiiPlans     []domain.ShubertPiyavskiiPlanRecord
	EdmondsBranchingProofs    []domain.EdmondsBranchingProofRecord
	MonotoneChainProofs       []domain.MonotoneChainProofRecord
	CGSScans                  []domain.CGSScanRecord
	MullerRootPlans           []domain.MullerRootPlanRecord
	GabowSCCProofs            []domain.GabowSCCProofRecord
	ChanHullProofs            []domain.ChanHullProofRecord
	QMRScans                  []domain.QMRScanRecord
	HalleyRootPlans           []domain.HalleyRootPlanRecord
	TarjanLCAProofs           []domain.TarjanLCAProofRecord
	KirkpatrickSeidelProofs   []domain.KirkpatrickSeidelProofRecord
	IDRSScans                 []domain.IDRSScanRecord
	RidderRootPlans           []domain.RidderRootPlanRecord
	BiconnectedProofs         []domain.BiconnectedProofRecord
	QuickhullProofs           []domain.QuickhullProofRecord
	BiCGScans                 []domain.BiCGScanRecord
	DekkerRootPlans           []domain.DekkerRootPlanRecord
	EulerianProofs            []domain.EulerianProofRecord
	SPFAProofs                []domain.SPFAProofRecord
	LSQRScans                 []domain.LSQRScanRecord
	SteffensenPlans           []domain.SteffensenPlanRecord
	FloydCycleProofs          []domain.FloydCycleProofRecord
	DialShortestProofs        []domain.DialShortestProofRecord
	LSMRScans                 []domain.LSMRScanRecord
	IllinoisRootPlans         []domain.IllinoisRootPlanRecord
	AhoCorasickProofs         []domain.AhoCorasickProofRecord
	SplayTreeProofs           []domain.SplayTreeProofRecord
	GCRScans                  []domain.GCRScanRecord
	AitkenPlans               []domain.AitkenPlanRecord
	KMPProofs                 []domain.KMPProofRecord
	TreapProofs               []domain.TreapProofRecord
	BoyerMooreScans           []domain.BoyerMooreScanRecord
	RombergPlans              []domain.RombergPlanRecord
	RabinKarpProofs           []domain.RabinKarpProofRecord
	SkipListProofs            []domain.SkipListProofRecord
	ZAlgorithmScans           []domain.ZAlgorithmScanRecord
	SimpsonQuadPlans          []domain.SimpsonQuadPlanRecord
	HorspoolProofs            []domain.HorspoolProofRecord
	AVLTreeProofs             []domain.AVLTreeProofRecord
	SuffixAutomatonScans      []domain.SuffixAutomatonScanRecord
	GaussKronrodPlans         []domain.GaussKronrodPlanRecord
	SundaySearchProofs        []domain.SundaySearchProofRecord
	RedBlackProofs            []domain.RedBlackProofRecord
	TwoWayScans               []domain.TwoWayScanRecord
	ClenshawCurtisPlans       []domain.ClenshawCurtisPlanRecord
	ShiftOrProofs             []domain.ShiftOrProofRecord
	PatriciaTrieProofs        []domain.PatriciaTrieProofRecord
	BPlusTreeScans            []domain.BPlusTreeScanRecord
	TanhSinhPlans             []domain.TanhSinhPlanRecord
	BNDMProofs                []domain.BNDMProofRecord
	AATreeProofs              []domain.AATreeProofRecord
	KasaiScans                []domain.KasaiScanRecord
	GaussLobattoPlans         []domain.GaussLobattoPlanRecord
	GalilSeiferasProofs       []domain.GalilSeiferasProofRecord
	ScapegoatTreeProofs       []domain.ScapegoatTreeProofRecord
	UkkonenLCPScans           []domain.UkkonenLCPScanRecord
	GaussRadauPlans           []domain.GaussRadauPlanRecord
	ApostolicoProofs          []domain.ApostolicoProofRecord
	WBTreeProofs              []domain.WBTreeProofRecord
	DC3SkewScans              []domain.DC3SkewScanRecord
	FilonQuadPlans            []domain.FilonQuadPlanRecord
	ColussiProofs             []domain.ColussiProofRecord
	LinkCutTreeProofs         []domain.LinkCutProofRecord
	LarssonSadakaneScans      []domain.LarssonSadakaneScanRecord
	GaussLaguerrePlans        []domain.GaussLaguerrePlanRecord
	CrochemorePerrinProofs    []domain.CrochemorePerrinProofRecord
	EulerTourTreeProofs       []domain.EulerTourProofRecord
	ManberMyersScans          []domain.ManberMyersScanRecord
	GaussHermitePlans         []domain.GaussHermitePlanRecord
	SimonStringsProofs        []domain.SimonProofRecord
	HeavyEdgePathProofs       []domain.HeavyEdgeProofRecord
	KarkkainenSandersScans    []domain.KarkkainenSandersScanRecord
	GaussJacobiPlans          []domain.GaussJacobiPlanRecord
	GalilGiancarloProofs      []domain.GalilGiancarloProofRecord
	TarjanVishkinProofs       []domain.TarjanVishkinProofRecord
	InducedSAScans            []domain.InducedSAScanRecord
	GaussChebyshevPlans       []domain.GaussChebyshevPlanRecord
	TurboBMProofs             []domain.TurboBMProofRecord
	NagamochiProofs           []domain.NagamochiProofRecord
	DuvalScans                []domain.DuvalScanRecord
	FejerPlans                []domain.FejerPlanRecord
	RaitaProofs               []domain.RaitaProofRecord
	HaoOrlinProofs            []domain.HaoOrlinProofRecord
	MainLorentzScans          []domain.MainLorentzScanRecord
	NewtonCotesPlans          []domain.NewtonCotesPlanRecord
	BarycentricPlans          []domain.BarycentricPlanRecord
	SmithSearchProofs         []domain.SmithSearchProofRecord
	KargerSteinProofs         []domain.KargerSteinProofRecord
	CrochemoreRepScans        []domain.CrochemoreRepScanRecord
	RemezPlans                []domain.RemezPlanRecord
	BerryRavindranProofs      []domain.BerryRavindranProofRecord
	GusfieldProofs            []domain.GusfieldProofRecord
	KolpakovKucherovScans     []domain.KolpakovKucherovScanRecord
	FloaterHormannPlans       []domain.FloaterHormannPlanRecord
	ZhuTakaokaProofs          []domain.ZhuTakaokaProofRecord
	GoldbergTarjanProofs      []domain.GoldbergTarjanProofRecord
	BannaiScans               []domain.BannaiScanRecord
	AAAPlans                  []domain.AAAPlanRecord
	FJSProofs                 []domain.FJSProofRecord
	NagamochiIbarakiProofs    []domain.NagamochiIbarakiProofRecord
	BoothScans                []domain.BoothScanRecord
	ThielePlans               []domain.ThielePlanRecord
	ReverseColussiProofs      []domain.ReverseColussiProofRecord
	MatulaProofs              []domain.MatulaProofRecord
	ShiloachVishkinScans      []domain.ShiloachVishkinScanRecord
	BulirschStoerPlans        []domain.BulirschStoerPlanRecord
	TunedBMProofs             []domain.TunedBMProofRecord
	GabowMinCutProofs         []domain.GabowMinCutProofRecord
	JeuringScans              []domain.JeuringScanRecord
	WynnEpsilonPlans          []domain.WynnEpsilonPlanRecord
	ApostolicoGiancarloProofs []domain.ApostolicoGiancarloProofRecord
	PadbergRaoProofs          []domain.PadbergRaoProofRecord
	KMRScans                  []domain.KarpMillerRosenbergScanRecord
	LevinUPlans               []domain.LevinUPlanRecord
	BCMProofs                 []domain.BreslauerColussiMignosiProofRecord
	GoldbergRaoProofs         []domain.GoldbergRaoProofRecord
	GusfieldTandemScans       []domain.GusfieldTandemScanRecord
	WenigerPlans              []domain.WenigerPlanRecord
	ColussiGalilProofs        []domain.ColussiGalilProofRecord
	CherkasskyGoldbergProofs  []domain.CherkasskyGoldbergProofRecord
	SmythRunScans             []domain.SmythRunScanRecord
	BorweinPlans              []domain.BorweinPlanRecord
	CrochemoreRipostaProofs   []domain.CrochemoreRipostaProofRecord
	OrlinMaxFlowProofs        []domain.OrlinMaxFlowProofRecord
	FranekSmythScans          []domain.FranekSmythScanRecord
	HomeierPlans              []domain.HomeierPlanRecord
	TwoAlphabetProofs         []domain.TwoAlphabetProofRecord
	KingRaoProofs             []domain.KingRaoProofRecord
	DeolindaLyndonScans       []domain.DeolindaLyndonScanRecord
	SidiWPlans                []domain.SidiWPlanRecord
	CrochemoreRytterProofs    []domain.CrochemoreRytterProofRecord
	PreflowPushProofs         []domain.PreflowPushProofRecord
	BannaiStirlingScans       []domain.BannaiStirlingScanRecord
	LevinUTransformPlans      []domain.LevinUTransformPlanRecord
	GalilAmirProofs           []domain.GalilAmirProofRecord
	MKMFlowProofs             []domain.MKMFlowProofRecord
	KolpakovRunsScans         []domain.KolpakovRunsScanRecord
	BrezinShanksPlans         []domain.BrezinShanksPlanRecord
	VishkinWitnessProofs      []domain.VishkinWitnessProofRecord
	KarzanovFlowProofs        []domain.KarzanovFlowProofRecord
	MainLorentzRunsScans      []domain.MainLorentzRunsScanRecord
	LubkinWPlans              []domain.LubkinWPlanRecord
	ColeDuelProofs            []domain.ColeDuelProofRecord
	CheriyanFlowProofs        []domain.CheriyanFlowProofRecord
	CrochemoreIliopoulosScans []domain.CrochemoreIliopoulosScanRecord
	WynnRhoPlans              []domain.WynnRhoPlanRecord
	BreslauerDuelProofs       []domain.BreslauerDuelProofRecord
	AhujaOrlinFlowProofs      []domain.AhujaOrlinFlowProofRecord
	BannaiKubicaScans         []domain.BannaiKubicaScanRecord
	LevinUTransPlans          []domain.LevinUTransPlanRecord
	GalilParkProofs           []domain.GalilParkProofRecord
	GabowScalingProofs        []domain.GabowScalingProofRecord
	BadkobehRunsScans         []domain.BadkobehRunsScanRecord
	SidiDTransPlans           []domain.SidiDTransPlanRecord
	CrochemoreGalilProofs     []domain.CrochemoreGalilProofRecord
	SleatorTarjanFlowProofs   []domain.SleatorTarjanFlowProofRecord
	IliopoulosRunsScans       []domain.IliopoulosRunsScanRecord
	BrezinskiThielePlans      []domain.BrezinskiThielePlanRecord
	GasieniecGalilProofs      []domain.GasieniecGalilProofRecord
	GoldbergBlockingProofs    []domain.GoldbergBlockingProofRecord
	RadoszewskiRunsScans      []domain.RadoszewskiRunsScanRecord
	BrezinskiEpsilonPlans     []domain.BrezinskiEpsilonPlanRecord
	KarpPrattProofs           []domain.KarpPrattProofRecord
	CherkasskyBlockingProofs  []domain.CherkasskyBlockingProofRecord
	KubicaRunsScans           []domain.KubicaRunsScanRecord
	GraggBulirschPlans        []domain.GraggBulirschPlanRecord
	SimonAutomatonProofs      []domain.SimonAutomatonProofRecord
	OrlinScalingProofs        []domain.OrlinScalingProofRecord
	FraenkelSquaresScans      []domain.FraenkelSquaresScanRecord
	StoerNevillePlans         []domain.StoerNevillePlanRecord
	CrochemoreLecroqProofs      []domain.CrochemoreLecroqProofRecord
	AhujaOrlinRadixProofs       []domain.AhujaOrlinRadixProofRecord
	BannaiTandemScans           []domain.BannaiTandemScanRecord
	LevinWenigerPlans           []domain.LevinWenigerPlanRecord
	ColussiHancartProofs        []domain.ColussiHancartProofRecord
	GoldbergTarjanRadixProofs   []domain.GoldbergTarjanRadixProofRecord
	MainLorentzSquaresScans     []domain.MainLorentzSquaresScanRecord
	BrezinskiLevinPlans         []domain.BrezinskiLevinPlanRecord
	ReverseFactorProofs         []domain.ReverseFactorProofRecord
	OrlinLinMinCostProofs       []domain.OrlinLinMinCostProofRecord
	ApostolicoPreparataScans    []domain.ApostolicoPreparataScanRecord
	FordSidiPlans               []domain.FordSidiPlanRecord
	AllauzenRaffinotProofs      []domain.AllauzenRaffinotProofRecord
	TardosMinCostProofs         []domain.TardosMinCostProofRecord
	StoyeGusfieldScans          []domain.StoyeGusfieldScanRecord
	BrezinskiThetaPlans         []domain.BrezinskiThetaPlanRecord
	WuManberProofs              []domain.WuManberProofRecord
	OutOfKilterProofs           []domain.OutOfKilterProofRecord
	ApostolicoBreslauerScans    []domain.ApostolicoBreslauerScanRecord
	OverholtProcessPlans        []domain.OverholtProcessPlanRecord
	CommentzWalterProofs        []domain.CommentzWalterProofRecord
	KleinCycleCancelingProofs   []domain.KleinCycleCancelingProofRecord
	CrochemoreRoutineScans      []domain.CrochemoreRoutineScanRecord
	LevinVTransPlans            []domain.LevinVTransPlanRecord
	BaezaYatesGonnetProofs      []domain.BaezaYatesGonnetProofRecord
	BarahonaTardosProofs        []domain.BarahonaTardosProofRecord
	MainLorentzMaxScans         []domain.MainLorentzMaxScanRecord
	DrummondLevinPlans          []domain.DrummondLevinPlanRecord
	MyersBitVectorProofs        []domain.MyersBitVectorProofRecord
	WeintraubCycleProofs        []domain.WeintraubCycleProofRecord
	FraenkelSimpsonScans        []domain.FraenkelSimpsonScanRecord
	HomeierJTransPlans          []domain.HomeierJTransPlanRecord
}

func (s *Service) registerRoutes() error {
	funcMap := template.FuncMap{
		"div100": func(minor int64) string {
			return fmt.Sprintf("%.2f", float64(minor)/100.0)
		},
		"fmtCentsU64": func(minor uint64) string {
			return fmt.Sprintf("$%.2f", float64(minor)/100.0)
		},
		"ringValueStyle": func(pct int) template.CSS {
			clamped := max(0, min(100, pct))
			return template.CSS(fmt.Sprintf("--rf-ring-value: %d", clamped))
		},
		"fmtGeoEndpointsCSV": func(eps []domain.GeoEndpointItem) string {
			if len(eps) == 0 {
				return "us-east=iad.anycast.local=100=11, eu-central=fra.anycast.local=100=14, ap-northeast=nrt.anycast.local=100=18"
			}
			parts := make([]string, 0, len(eps))
			for _, ep := range eps {
				parts = append(parts, fmt.Sprintf("%s=%s=%d=%d", ep.Region, ep.TargetHost, ep.Weight, ep.ObservedLatencyMS))
			}
			return strings.Join(parts, ", ")
		},
		"waterfallBarStyle": func(offsetPct, widthPct float64) template.CSS {
			off := max(0.0, min(98.0, offsetPct))
			w := max(2.0, min(100.0-off, widthPct))
			return template.CSS(fmt.Sprintf("--span-offset-pct: %.1f%%; --span-width-pct: %.1f%%", off, w))
		},
		"flameBarStyle": func(offsetPct, widthPct float64, depth int) template.CSS {
			off := max(0.0, min(97.0, offsetPct))
			w := max(3.0, min(100.0-off, widthPct))
			return template.CSS(fmt.Sprintf("--flame-offset-pct: %.1f%%; --flame-width-pct: %.1f%%; --flame-depth: %d", off, w, max(0, depth)))
		},
		"groupFlameDepths": func(frames []domain.FlamegraphFrameItem) [][]domain.FlamegraphFrameItem {
			maxD := -1
			for _, f := range frames {
				if f.Depth > maxD {
					maxD = f.Depth
				}
			}
			if maxD < 0 {
				return nil
			}
			rows := make([][]domain.FlamegraphFrameItem, 0, maxD+1)
			byDepth := make([][]domain.FlamegraphFrameItem, maxD+1)
			for _, f := range frames {
				if f.Depth >= 0 && f.Depth <= maxD {
					byDepth[f.Depth] = append(byDepth[f.Depth], f)
				}
			}
			for _, r := range byDepth {
				if len(r) > 0 {
					rows = append(rows, r)
				}
			}
			return rows
		},
		"joinPorts": func(vals []int) string {
			if len(vals) == 0 {
				return "80, 443"
			}
			parts := make([]string, len(vals))
			for i, v := range vals {
				parts[i] = strconv.Itoa(v)
			}
			return strings.Join(parts, ", ")
		},
		"isTailTrace": func(t domain.TraceWaterfallItem) bool {
			return t.StatusCode >= 500 || t.TailReason == "error_5xx" || t.TailReason == "slow_tail"
		},
		"countTailTraces": func(items []domain.TraceWaterfallItem) int {
			n := 0
			for _, t := range items {
				if t.StatusCode >= 500 || t.TailReason == "error_5xx" || t.TailReason == "slow_tail" {
					n++
				}
			}
			return n
		},
		"clampPct": func(v float64) int {
			n := int(v + 0.5)
			if n < 0 {
				return 0
			}
			if n > 100 {
				return 100
			}
			return n
		},
		"envLabel": func(m map[string]string, envID string) string {
			if m != nil {
				if v, ok := m[envID]; ok && v != "" {
					return v
				}
			}
			return envID
		},
		"planTitle": func(raw string) string {
			base := strings.TrimSpace(strings.SplitN(raw, "(", 2)[0])
			if base == "" {
				return raw
			}
			return base
		},
		"shortSHA":         shortSHA,
		"cipherPreviewStr": cipherPreview,
		"fmtTime":          formatTimestamp,
		"capWord":  capitalizeWord,
		"joinStrings": func(items []string, sep string) string {
			return strings.Join(items, sep)
		},
		"draft": func(draft map[string]string, key, fallback string) string {
			if draft != nil {
				if v, ok := draft[key]; ok && v != "" {
					return v
				}
			}
			return fallback
		},
		"cleanURL": sanitizeDisplayURL,
		"fmtEpochMS": func(ms int64) string {
			if ms <= 0 {
				return "Never"
			}
			return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 UTC")
		},
		"fmtFloat1": func(v float64) string {
			return fmt.Sprintf("%.1f", v)
		},
		"fmtFloat2": func(v float64) string {
			return fmt.Sprintf("%.2f", v)
		},
		"fmtFloat4": func(v float64) string {
			return fmt.Sprintf("%.4f", v)
		},
		"fmtSci": func(v float64) string {
			return fmt.Sprintf("%.2e", v)
		},
		"fmtDollarsFloat": func(cents float64) string {
			return fmt.Sprintf("%.2f", cents/100.0)
		},
		"joinCSV": func(vals []string) string {
			return strings.Join(vals, ", ")
		},
		"mul100": func(v float64) string {
			return fmt.Sprintf("%.1f", v*100.0)
		},
		"joinInts": func(vals []int, sep string) string {
			if len(vals) == 0 {
				return "10, 50, 100"
			}
			parts := make([]string, len(vals))
			for i, v := range vals {
				parts[i] = strconv.Itoa(v)
			}
			return strings.Join(parts, sep)
		},
		"fmtGroupMap": func(m map[string]string) string {
			if len(m) == 0 {
				return ""
			}
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, k+"="+m[k])
			}
			return strings.Join(parts, ", ")
		},
		"piePctStyle": func(pct int) template.CSS {
			clamped := max(0, min(100, pct))
			return template.CSS(fmt.Sprintf("--rf-pie-pct: %d%%", clamped))
		},
		"midEllipsisHead": func(s string) string {
			clean := strings.TrimSpace(s)
			if len(clean) <= 10 {
				return clean
			}
			return clean[:len(clean)-8]
		},
		"midEllipsisTail": func(s string) string {
			clean := strings.TrimSpace(s)
			if len(clean) <= 10 {
				return ""
			}
			return clean[len(clean)-8:]
		},
	}
	authPath := filepath.Join(s.AppRoot, "web", "views", "auth.html")
	appPath := filepath.Join(s.AppRoot, "web", "views", "app.html")
	statusPath := filepath.Join(s.AppRoot, "web", "views", "status.html")
	authTmpl, err := template.New("auth.html").Funcs(funcMap).ParseFiles(authPath)
	if err != nil {
		return err
	}
	appTmpl, err := template.New("app.html").Funcs(funcMap).ParseFiles(appPath)
	if err != nil {
		return err
	}
	statusTmpl, err := template.New("status.html").Funcs(funcMap).ParseFiles(statusPath)
	if err != nil {
		return err
	}
	var tmplMu sync.Mutex
	var authMod, appMod, statusMod time.Time
	if st, serr := os.Stat(authPath); serr == nil {
		authMod = st.ModTime()
	}
	if st, serr := os.Stat(appPath); serr == nil {
		appMod = st.ModTime()
	}
	if st, serr := os.Stat(statusPath); serr == nil {
		statusMod = st.ModTime()
	}
	getAuthTmpl := func() *template.Template {
		tmplMu.Lock()
		defer tmplMu.Unlock()
		if st, serr := os.Stat(authPath); serr == nil && !st.ModTime().Equal(authMod) {
			if parsed, perr := template.New("auth.html").Funcs(funcMap).ParseFiles(authPath); perr == nil {
				authTmpl = parsed
				authMod = st.ModTime()
			}
		}
		return authTmpl
	}
	getAppTmpl := func() *template.Template {
		tmplMu.Lock()
		defer tmplMu.Unlock()
		if st, serr := os.Stat(appPath); serr == nil && !st.ModTime().Equal(appMod) {
			if parsed, perr := template.New("app.html").Funcs(funcMap).ParseFiles(appPath); perr == nil {
				appTmpl = parsed
				appMod = st.ModTime()
			}
		}
		return appTmpl
	}
	getStatusTmpl := func() *template.Template {
		tmplMu.Lock()
		defer tmplMu.Unlock()
		if st, serr := os.Stat(statusPath); serr == nil && !st.ModTime().Equal(statusMod) {
			if parsed, perr := template.New("status.html").Funcs(funcMap).ParseFiles(statusPath); perr == nil {
				statusTmpl = parsed
				statusMod = st.ModTime()
			}
		}
		return statusTmpl
	}

	rt := s.Core.Router

	// Mount first-party RawGo SDSPA progressive-enhancement assets (/_sdspa/client.js, /_sdspa/client.css, /_sdspa/health)
	if s.SDSPA != nil {
		rt.Mount("/_sdspa", s.SDSPA)
	}

	// Scoped static serving for inventoried Vuexy assets and first-party Forge CSS/JS
	vuexyFS := http.StripPrefix("/vendor/vuexy/assets/", http.FileServer(http.Dir(filepath.Join(s.AppRoot, "web", "vendor", "vuexy", "assets"))))
	rt.Mount("/vendor/vuexy/assets", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "..") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		vuexyFS.ServeHTTP(w, r)
	}))

	forgeFS := http.StripPrefix("/forge/", http.FileServer(http.Dir(filepath.Join(s.AppRoot, "web", "forge"))))
	rt.Mount("/forge", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "..") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-cache")
		forgeFS.ServeHTTP(w, r)
	}))

	// -------------------------------------------------------------------------
	// Authentication & Secure One-Time Bootstrap Routes (UI)
	// -------------------------------------------------------------------------
	rt.Get("/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		if !s.NeedsBootstrap(r.Context()) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if sdspa.IsSPARequest(r) {
			w.Header().Set(sdspa.HeaderReload, "auth")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = getAuthTmpl().Execute(w, pageData{
			PageTitle:  "Admin Bootstrap",
			View:       "bootstrap",
			CSRFToken:  security.MaskedCSRFTokenFromContext(r.Context()),
			FlashError: sanitizeDisplayURL(r.URL.Query().Get("err")),
			FormDraft:  popSafeFormDraft(r),
		})
	})

	rt.Post("/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		u, org, berr := s.BootstrapFirstAdmin(
			r.Context(),
			r.FormValue("setup_token"),
			r.FormValue("email"),
			r.FormValue("display_name"),
			r.FormValue("password"),
			r.FormValue("org_name"),
		)
		if berr != nil {
			saveSafeFormDraft(r)
			cleanErr := formatUserFacingError(s, "", "", r.Form, berr)
			http.Redirect(w, r, "/bootstrap?err="+url.QueryEscape(cleanErr), http.StatusSeeOther)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Regenerate(r.Context())
			sess.SetUserID(u.UserID)
			sess.Set("security_epoch", strconv.FormatUint(max(uint64(1), u.SecurityEpoch), 10))
			sess.Set("active_org_id", org.OrgID)
		}
		http.Redirect(w, r, "/?org_id="+url.QueryEscape(org.OrgID)+"&ok="+url.QueryEscape("Platform bootstrap completed."), http.StatusSeeOther)
	})

	rt.Get("/login", func(w http.ResponseWriter, r *http.Request) {
		if s.NeedsBootstrap(r.Context()) {
			http.Redirect(w, r, "/bootstrap", http.StatusSeeOther)
			return
		}
		if u := s.currentUser(r); u != nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if sdspa.IsSPARequest(r) {
			w.Header().Set(sdspa.HeaderReload, "auth")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = getAuthTmpl().Execute(w, pageData{
			PageTitle:          "Sign In",
			View:               "login",
			CSRFToken:          security.MaskedCSRFTokenFromContext(r.Context()),
			FlashError:         sanitizeDisplayURL(r.URL.Query().Get("err")),
			FlashSuccess:       r.URL.Query().Get("ok"),
			FormDraft:          popSafeFormDraft(r),
			PublicSSOProviders: s.ListAllPublicEnabledSSOProviders(r.Context()),
		})
	})

	rt.Get("/auth/sso/start", func(w http.ResponseWriter, r *http.Request) {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		cbURL := scheme + "://" + defaultStr(r.Host, "127.0.0.1:8090") + "/auth/sso/callback"
		orgParam := strings.TrimSpace(r.URL.Query().Get("org"))
		provParam := strings.TrimSpace(r.URL.Query().Get("provider"))
		returnTo := strings.TrimSpace(r.URL.Query().Get("return_to"))
		authReq, _, err := s.BeginOrgOIDCSSOLogin(r.Context(), orgParam, provParam, cbURL, returnTo)
		if err != nil {
			if strings.Contains(r.Header.Get("Accept"), "application/json") {
				writeAPIError(w, mapStatus(err), err)
				return
			}
			http.Redirect(w, r, "/login?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		if strings.Contains(r.Header.Get("Accept"), "application/json") || r.URL.Query().Get("format") == "json" {
			_ = rawhttp.JSON(w, http.StatusOK, authReq)
			return
		}
		http.Redirect(w, r, authReq.AuthorizationURL, http.StatusFound)
	})

	rt.Get("/auth/sso/callback", func(w http.ResponseWriter, r *http.Request) {
		u, mem, jwtTok, retURL, err := s.CompleteOrgOIDCSSOCallback(r.Context(), r.URL.Query().Get("state"), r.URL.Query().Get("code"))
		if err != nil {
			if strings.Contains(r.Header.Get("Accept"), "application/json") {
				writeAPIError(w, mapStatus(err), err)
				return
			}
			http.Redirect(w, r, "/login?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Regenerate(r.Context())
			sess.SetUserID(u.UserID)
			sess.Set("security_epoch", strconv.FormatUint(max(uint64(1), u.SecurityEpoch), 10))
			sess.Set("active_org_id", mem.OrgID)
		}
		if strings.Contains(r.Header.Get("Accept"), "application/json") || r.URL.Query().Get("format") == "json" {
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":         true,
				"user":       u,
				"membership": mem,
				"token":      jwtTok,
				"return_url": retURL,
			})
			return
		}
		target := retURL
		if !strings.HasPrefix(target, "/") {
			target = "/?org_id=" + url.QueryEscape(mem.OrgID)
		}
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		http.Redirect(w, r, target+sep+"org_id="+url.QueryEscape(mem.OrgID)+"&ok="+url.QueryEscape("Signed in via Enterprise OIDC SSO ("+mem.Role+")."), http.StatusSeeOther)
	})

	rt.Post("/login", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		u, lerr := s.VerifyPasswordCredentials(r.Context(), r.FormValue("email"), r.FormValue("password"))
		if lerr != nil {
			saveSafeFormDraft(r)
			http.Redirect(w, r, "/login?err="+url.QueryEscape("Invalid email or password."), http.StatusSeeOther)
			return
		}
		if u.MFAEnabled {
			if sess := session.FromContext(r.Context()); sess != nil {
				_ = sess.Regenerate(r.Context())
				sess.SetUserID("")
				sess.Set("mfa_pending_user_id", u.UserID)
				sess.Set("mfa_pending_email", u.Email)
				sess.Set("mfa_pending_exp", strconv.FormatInt(time.Now().UTC().Add(5*time.Minute).Unix(), 10))
			}
			http.Redirect(w, r, "/login/mfa", http.StatusSeeOther)
			return
		}
		u.LastLoginAt = time.Now().UTC()
		_ = s.persistUserRecord(r.Context(), u)
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Regenerate(r.Context())
			sess.SetUserID(u.UserID)
			sess.Set("security_epoch", strconv.FormatUint(max(uint64(1), u.SecurityEpoch), 10))
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})

	rt.Get("/login/mfa", func(w http.ResponseWriter, r *http.Request) {
		if u := s.currentUser(r); u != nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		sess := session.FromContext(r.Context())
		var pendingUID, pendingEmail string
		var expUnix int64
		if sess != nil {
			pendingUID = strings.TrimSpace(sess.Get("mfa_pending_user_id"))
			pendingEmail = sess.Get("mfa_pending_email")
			expUnix, _ = strconv.ParseInt(sess.Get("mfa_pending_exp"), 10, 64)
		}
		if pendingUID == "" || time.Now().UTC().Unix() > expUnix {
			http.Redirect(w, r, "/login?err="+url.QueryEscape("Your sign-in verification step expired. Please enter your password again."), http.StatusSeeOther)
			return
		}
		if sdspa.IsSPARequest(r) {
			w.Header().Set(sdspa.HeaderReload, "auth")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = getAuthTmpl().Execute(w, pageData{
			PageTitle:       "Two-Factor Verification",
			View:            "mfa_verify",
			CSRFToken:       security.MaskedCSRFTokenFromContext(r.Context()),
			FlashError:      sanitizeDisplayURL(r.URL.Query().Get("err")),
			FlashSuccess:    r.URL.Query().Get("ok"),
			MFAPendingEmail: pendingEmail,
			MFARecoveryMode: r.URL.Query().Get("mode") == "recovery",
		})
	})

	rt.Post("/login/mfa", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		sess := session.FromContext(r.Context())
		var pendingUID string
		var expUnix int64
		if sess != nil {
			pendingUID = strings.TrimSpace(sess.Get("mfa_pending_user_id"))
			expUnix, _ = strconv.ParseInt(sess.Get("mfa_pending_exp"), 10, 64)
		}
		if pendingUID == "" || time.Now().UTC().Unix() > expUnix {
			http.Redirect(w, r, "/login?err="+url.QueryEscape("Your sign-in verification step expired. Please sign in again."), http.StatusSeeOther)
			return
		}
		u, _, verr := s.VerifyUserMFA(r.Context(), pendingUID, r.FormValue("code"))
		if verr != nil {
			modeQ := ""
			if r.FormValue("mode") == "recovery" {
				modeQ = "&mode=recovery"
			}
			http.Redirect(w, r, "/login/mfa?err="+url.QueryEscape("Invalid or already-used verification code.")+modeQ, http.StatusSeeOther)
			return
		}
		if sess != nil {
			sess.Set("mfa_pending_user_id", "")
			sess.Set("mfa_pending_email", "")
			sess.Set("mfa_pending_exp", "")
			_ = sess.Regenerate(r.Context())
			sess.SetUserID(u.UserID)
			sess.Set("security_epoch", strconv.FormatUint(max(uint64(1), u.SecurityEpoch), 10))
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})

	rt.Post("/logout", func(w http.ResponseWriter, r *http.Request) {
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Destroy(r.Context())
		}
		http.Redirect(w, r, "/login?ok="+url.QueryEscape("Signed out cleanly."), http.StatusSeeOther)
	})

	// -------------------------------------------------------------------------
	// Vuexy Vertical-Menu SSR + Progressive SDSPA Application Screens
	// -------------------------------------------------------------------------
	wrapSDSPA := func(h http.HandlerFunc) http.HandlerFunc {
		if s.SDSPA == nil {
			return h
		}
		wrapped := s.SDSPA.Wrap(h)
		return func(w http.ResponseWriter, r *http.Request) {
			wrapped.ServeHTTP(w, r)
		}
	}

	renderScreen := func(nav, title string) http.HandlerFunc {
		return wrapSDSPA(func(w http.ResponseWriter, r *http.Request) {
			pd, ok := s.buildUIPageData(w, r, nav, title, "")
			if !ok {
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = getAppTmpl().Execute(w, pd)
		})
	}

	rt.Get("/", renderScreen("dashboard", "Dashboard"))
	rt.Get("/organizations", renderScreen("organizations", "Organizations & Access"))
	rt.Get("/projects", renderScreen("projects", "Projects & Environments"))
	rt.Get("/servers", renderScreen("servers", "Servers & Git Sources"))
	rt.Get("/profiles", renderScreen("profiles", "Profiles & Vault Secrets"))
	rt.Get("/profiles/:framework", wrapSDSPA(func(w http.ResponseWriter, r *http.Request) {
		fw := router.Param(r, "framework")
		pd, ok := s.buildUIPageData(w, r, "profiles", "Profile Qualification Detail", fw)
		if !ok {
			return
		}
		if pd.ProfileDetail == nil {
			http.Error(w, "404 unknown deployment profile", http.StatusNotFound)
			return
		}
		pd.View = "profile_detail"
		pd.PageTitle = pd.ProfileDetail.Row.Contract.DisplayName + " (" + pd.ProfileDetail.Row.Contract.BaseProfile.Name + ")"
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = getAppTmpl().Execute(w, pd)
	}))
	rt.Get("/deployments", renderScreen("deployments", "Deployments & Releases"))
	rt.Get("/operations/:id", wrapSDSPA(func(w http.ResponseWriter, r *http.Request) {
		pd, ok := s.buildUIPageData(w, r, "deployments", "Operation Detail", "")
		if !ok {
			return
		}
		opID := router.Param(r, "id")
		op, err := getScopedByID[domain.Operation](r.Context(), s.Core.DB, domain.TableOperations, opID, pd.ActiveOrg.OrgID)
		if err != nil {
			http.Error(w, "403 cross-tenant or unknown operation", http.StatusForbidden)
			return
		}
		pd.View = "operation_detail"
		pd.PageTitle = "Operation " + op.OperationID
		pd.SelectedOperation = &op
		pd.WatchOperationID = op.OperationID
		for i := range pd.OperationRows {
			if pd.OperationRows[i].Operation.OperationID == op.OperationID {
				cp := pd.OperationRows[i]
				pd.SelectedOpRow = &cp
				break
			}
		}
		pd.SelectedOpEnvStatus = findEnvStatusByID(pd.EnvironmentStatuses, op.EnvID)
		if pd.SelectedOpEnvStatus != nil {
			pd.CurrentEnvironmentLabel = fmt.Sprintf("%s (%s)", pd.SelectedOpEnvStatus.Env.Name, defaultStr(pd.SelectedOpEnvStatus.Env.Kind, "staging"))
			if pd.SelectedOpEnvStatus.Env.ActiveReleaseID != "" && pd.SelectedOpEnvStatus.Env.ObservedState == "healthy" && !pd.SelectedOpEnvStatus.IsStale {
				pd.CurrentEnvironmentTone = "online"
			} else {
				pd.CurrentEnvironmentTone = "warning"
			}
		}

		allLogs := queryByOrg[domain.OperationLogEntry](r.Context(), s.Core.DB, domain.TableOperationLogs, pd.ActiveOrg.OrgID)
		var opLogs []domain.OperationLogEntry
		for _, l := range allLogs {
			if l.OperationID == op.OperationID {
				opLogs = append(opLogs, l)
				if l.Seq > pd.LastLogSeq {
					pd.LastLogSeq = l.Seq
				}
			}
		}
		pd.SelectedOpLogs = sortOperationLogs(opLogs, 0)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = getAppTmpl().Execute(w, pd)
	}))
	rt.Get("/networking", renderScreen("networking", "TLS, Workers & Backups"))
	rt.Get("/observability", renderScreen("observability", "Observability & Audit"))
	rt.Get("/billing", renderScreen("billing", "Billing & Offboarding"))
	rt.Get("/help", renderScreen("help", "Operational Runbook"))

	// UI Form POST Handlers (PRG Pattern with CSRF Protection & Safe Input Retention)
	rt.Post("/organizations", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		org, oerr := s.CreateOrganization(r.Context(), u, r.FormValue("name"), r.FormValue("billing_email"), r.FormValue("plan_code"))
		if oerr != nil {
			s.redirectWithSafeFlash(w, r, "/organizations", r.URL.Query().Get("org_id"), "", "", oerr)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("active_org_id", org.OrgID)
		}
		http.Redirect(w, r, "/?org_id="+url.QueryEscape(org.OrgID)+"&ok="+url.QueryEscape("Created organization "+org.Name), http.StatusSeeOther)
	})

	rt.Post("/organizations/members", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		_, merr := s.AddMember(r.Context(), u, orgID, r.FormValue("email"), r.FormValue("role"))
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Granted member access.", merr)
	})

	rt.Post("/projects", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		p, perr := s.CreateProject(r.Context(), u, orgID, r.FormValue("name"), r.FormValue("description"))
		if perr == nil {
			recordCreatedResourceInSetup(r.Context(), r, orgID, func(sc *setupContext) {
				sc.ProjectID = p.ProjectID
				sc.ServiceID = ""
				sc.EnvID = ""
			})
		}
		s.redirectWithSafeFlash(w, r, "/projects", orgID, "", "Created project "+p.Name, perr)
	})

	rt.Post("/services", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		sv, serr := s.CreateService(r.Context(), u, domain.Service{
			OrgID:           orgID,
			ProjectID:       r.FormValue("project_id"),
			Name:            r.FormValue("name"),
			Framework:       r.FormValue("framework"),
			CompositionMode: r.FormValue("composition_mode"),
			RepoID:          r.FormValue("repo_id"),
			Branch:          r.FormValue("branch"),
		})
		if serr == nil {
			recordCreatedResourceInSetup(r.Context(), r, orgID, func(sc *setupContext) {
				sc.ProjectID = sv.ProjectID
				sc.ServiceID = sv.ServiceID
				if sv.RepoID != "" {
					sc.RepoID = sv.RepoID
				}
			})
		}
		s.redirectWithSafeFlash(w, r, "/projects", orgID, "", "Added service "+sv.Name, serr)
	})

	rt.Post("/environments", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		name := r.FormValue("name")
		ev, eerr := s.CreateEnvironment(r.Context(), u, domain.Environment{
			OrgID:       orgID,
			ServiceID:   r.FormValue("service_id"),
			ServerID:    r.FormValue("server_id"),
			Name:        name,
			Kind:        inferEnvironmentKind(name, r.FormValue("kind")),
			Domain:      r.FormValue("domain"),
			RuntimeUser: strings.TrimSpace(r.FormValue("runtime_user")),
		})
		if eerr == nil {
			recordCreatedResourceInSetup(r.Context(), r, orgID, func(sc *setupContext) {
				sc.ProjectID = ev.ProjectID
				sc.ServiceID = ev.ServiceID
				sc.EnvID = ev.EnvID
				if ev.ServerID != "" {
					sc.ServerID = ev.ServerID
				}
			})
		}
		s.redirectWithSafeFlash(w, r, "/projects", orgID, ev.EnvID, "Created environment "+ev.Name, eerr)
	})

	rt.Post("/servers/enroll", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		srv, serr := s.EnrollBYOSServer(
			r.Context(),
			u,
			orgID,
			r.FormValue("name"),
			defaultStr(r.FormValue("region"), "customer-dc"),
			r.FormValue("rpc_addr"),
			r.FormValue("raw_token"),
			r.FormValue("cert_pem"),
		)
		if serr == nil {
			recordCreatedResourceInSetup(r.Context(), r, orgID, func(sc *setupContext) {
				sc.ServerID = srv.ServerID
			})
		}
		msg := "Enrolled server " + srv.Name
		if serr == nil && srv.State == domain.ServerPendingEnrollment {
			msg = fmt.Sprintf("Registered server %s (pending agent verification over TLS RPC).", srv.Name)
		} else if serr == nil && srv.State == domain.ServerOnline {
			msg = fmt.Sprintf("Enrolled and verified server %s (%s) — ready to receive deployments.", srv.Name, profiles.FormatTarget(srv.OSName, srv.Arch))
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, serr)
	})

	rt.Post("/servers/:id/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		srv, verr := s.VerifyOrUpdateServer(
			r.Context(),
			u,
			orgID,
			router.Param(r, "id"),
			r.FormValue("rpc_addr"),
			r.FormValue("raw_token"),
			r.FormValue("cert_pem"),
		)
		if verr == nil {
			recordCreatedResourceInSetup(r.Context(), r, orgID, func(sc *setupContext) {
				sc.ServerID = srv.ServerID
			})
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", fmt.Sprintf("Verified server %s (%s) online.", srv.Name, profiles.FormatTarget(srv.OSName, srv.Arch)), verr)
	})

	rt.Post("/servers/:id/revoke", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		serr := s.RevokeServerToken(r.Context(), u, orgID, router.Param(r, "id"))
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", "Revoked server token immediately.", serr)
	})

	rt.Post("/servers/:id/detach", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		res, derr := s.DetachServer(r.Context(), u, orgID, router.Param(r, "id"), r.FormValue("reason"))
		msg := ""
		if derr == nil {
			if res.AlreadyDetached {
				msg = fmt.Sprintf("Host %s is already detached; running customer workloads remain untouched.", res.Server.Name)
			} else {
				msg = fmt.Sprintf("Detached host %s from RawXForge management (%d workload(s) preserved running on customer server).", res.Server.Name, len(res.PreservedWorkloads))
			}
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, derr)
	})

	rt.Post("/servers/providers", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		pc, perr := s.ConnectProvider(
			r.Context(),
			u,
			orgID,
			r.FormValue("provider_type"),
			r.FormValue("display_name"),
			r.FormValue("api_base_url"),
			r.FormValue("api_token"),
		)
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", fmt.Sprintf("Connected %s provider %s.", pc.ProviderType, pc.DisplayName), perr)
	})

	rt.Post("/servers/provision-cloud", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		srv, _, serr := s.ProvisionCloudServer(
			r.Context(),
			u,
			orgID,
			r.FormValue("provider_conn_id"),
			r.FormValue("name"),
			r.FormValue("region"),
			r.FormValue("size_slug"),
			r.FormValue("image_slug"),
		)
		if serr == nil {
			recordCreatedResourceInSetup(r.Context(), r, orgID, func(sc *setupContext) {
				sc.ServerID = srv.ServerID
			})
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", fmt.Sprintf("Provisioned %s VPS %s (%s, IP %s).", srv.ProviderType, srv.Name, srv.Region, srv.PublicIP), serr)
	})

	rt.Post("/projects/services/preview-policy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		sv, perr := s.ConfigureServicePRPreviewPolicy(
			r.Context(),
			u,
			orgID,
			r.FormValue("service_id"),
			r.FormValue("enabled") == "1" || r.FormValue("enabled") == "true",
			r.FormValue("domain_template"),
			r.FormValue("auto_tls") == "1" || r.FormValue("auto_tls") == "true",
			r.FormValue("copy_env_vars") == "1" || r.FormValue("copy_env_vars") == "true",
		)
		s.redirectWithSafeFlash(w, r, "/projects", orgID, "", "Updated PR preview policy for "+sv.Name, perr)
	})

	rt.Post("/servers/bootstrap-kit", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		rpcPort, _ := strconv.Atoi(defaultStr(r.FormValue("rpc_port"), "9443"))
		httpPort, _ := strconv.Atoi(defaultStr(r.FormValue("http_port"), "80"))
		httpsPort, _ := strconv.Atoi(defaultStr(r.FormValue("https_port"), "443"))
		srv, _, kerr := s.PrepareBYOSServerKit(r.Context(), u, orgID, BYOSKitSpec{
			Name:       r.FormValue("name"),
			TargetArch: r.FormValue("target_arch"),
			RPCPort:    rpcPort,
			HTTPPort:   httpPort,
			HTTPSPort:  httpsPort,
			EnableUFW:  r.FormValue("enable_ufw") == "true",
		})
		if kerr != nil {
			s.redirectWithSafeFlash(w, r, "/servers", orgID, "", "", kerr)
			return
		}
		recordCreatedResourceInSetup(r.Context(), r, orgID, func(sc *setupContext) {
			sc.ServerID = srv.ServerID
		})
		dest := "/servers?org_id=" + url.QueryEscape(orgID) + "&kit_server_id=" + url.QueryEscape(srv.ServerID) +
			"&ok=" + url.QueryEscape("Prepared BYOS Linux bootstrap kit for "+srv.Name+". Download the agent binary and run the script on your VPS, or push it over SSH below.") +
			"#byos-kit-ready"
		http.Redirect(w, r, dest, http.StatusSeeOther)
	})

	handleSSHProvision := func(w http.ResponseWriter, r *http.Request, existingServerID string) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		sshPort, _ := strconv.Atoi(defaultStr(r.FormValue("ssh_port"), "22"))
		rpcPort, _ := strconv.Atoi(defaultStr(r.FormValue("rpc_port"), "9443"))
		httpPort, _ := strconv.Atoi(defaultStr(r.FormValue("http_port"), "80"))
		httpsPort, _ := strconv.Atoi(defaultStr(r.FormValue("https_port"), "443"))
		srv, serr := s.ProvisionBYOSServerViaSSH(r.Context(), u, orgID, SSHProvisionSpec{
			ExistingServerID: existingServerID,
			Name:             r.FormValue("name"),
			SSHTarget:        r.FormValue("ssh_target"),
			SSHPort:          sshPort,
			IdentityFile:     r.FormValue("identity_file"),
			TargetArch:       r.FormValue("target_arch"),
			RPCPort:          rpcPort,
			HTTPPort:         httpPort,
			HTTPSPort:        httpsPort,
			EnableUFW:        r.FormValue("enable_ufw") == "true",
			RPCAddrOverride:  r.FormValue("rpc_addr_override"),
			HTTPAddrOverride: r.FormValue("http_addr_override"),
		})
		if serr == nil {
			recordCreatedResourceInSetup(r.Context(), r, orgID, func(sc *setupContext) {
				sc.ServerID = srv.ServerID
			})
		}
		okMsg := ""
		if serr == nil {
			okMsg = fmt.Sprintf("Provisioned and verified %s (%s) over SSH — ready to receive deployments.", srv.Name, profiles.FormatTarget(srv.OSName, srv.Arch))
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", okMsg, serr)
	}

	rt.Post("/servers/ssh-provision", func(w http.ResponseWriter, r *http.Request) {
		handleSSHProvision(w, r, "")
	})

	rt.Post("/servers/:id/ssh-provision", func(w http.ResponseWriter, r *http.Request) {
		handleSSHProvision(w, r, router.Param(r, "id"))
	})

	rt.Get("/servers/:id/bootstrap.sh", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		script, srv, err := s.RenderBYOSBootstrapScript(r.Context(), u, orgID, router.Param(r, "id"))
		if err != nil {
			http.Error(w, err.Error(), mapStatus(err))
			return
		}
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"bootstrap-%s.sh\"", srv.ServerID))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, script)
	})

	rt.Get("/servers/:id/agent-binary", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleAdmin, "server.agent_binary"); err != nil {
			http.Error(w, err.Error(), mapStatus(err))
			return
		}
		srv, err := getScopedByID[domain.Server](r.Context(), s.Core.DB, domain.TableServers, router.Param(r, "id"), orgID)
		if err != nil {
			http.Error(w, "server not found", http.StatusNotFound)
			return
		}
		arch := defaultStr(strings.TrimSpace(r.URL.Query().Get("arch")), srv.Arch)
		if arch != "arm64" {
			arch = "amd64"
		}
		binPath, shaHex, berr := s.BuildLinuxAgentBinary(r.Context(), arch)
		if berr != nil {
			http.Error(w, berr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"rawxforge-agent-linux-%s\"", arch))
		w.Header().Set("X-Checksum-SHA256", shaHex)
		http.ServeFile(w, r, binPath)
	})

	rt.Post("/repositories", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		cloneURL := strings.TrimSpace(r.FormValue("clone_url"))
		provider := strings.ToLower(strings.TrimSpace(r.FormValue("provider")))
		if provider == "" {
			provider = "github"
			if strings.HasPrefix(cloneURL, "/") || strings.HasPrefix(cloneURL, "file://") || strings.Contains(cloneURL, "127.0.0.1") || strings.Contains(cloneURL, "localhost") {
				provider = "local_git"
			} else if strings.Contains(strings.ToLower(cloneURL), "gitlab") {
				provider = "gitlab"
			} else if strings.Contains(strings.ToLower(cloneURL), "gitea") || strings.Contains(strings.ToLower(cloneURL), "forgejo") {
				provider = "gitea"
			}
		}
		rc, rerr := s.ConnectRepository(
			r.Context(),
			u,
			orgID,
			provider,
			r.FormValue("repo_full_name"),
			r.FormValue("repo_full_name"),
			cloneURL,
			r.FormValue("default_branch"),
			r.FormValue("access_token"),
			r.FormValue("webhook_secret"),
			r.FormValue("auto_deploy") == "true",
		)
		if rerr == nil {
			recordCreatedResourceInSetup(r.Context(), r, orgID, func(sc *setupContext) {
				sc.RepoID = rc.RepoID
				sc.Framework = inferFrameworkFromRepo(rc)
			})
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", fmt.Sprintf("Connected Git source %s (branch %s).", rc.RepoFullName, rc.DefaultBranch), rerr)
	})

	rt.Post("/repositories/:id/push-test", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		del, perr := s.TriggerRepositoryPushTest(
			r.Context(),
			u,
			orgID,
			router.Param(r, "id"),
			r.FormValue("branch"),
			r.FormValue("commit_sha"),
		)
		if perr != nil {
			s.redirectWithSafeFlash(w, r, "/servers", orgID, "", "", perr)
			return
		}
		if del.OperationID != "" {
			http.Redirect(w, r, "/operations/"+url.PathEscape(del.OperationID)+"?org_id="+url.QueryEscape(orgID), http.StatusSeeOther)
			return
		}
		msg := fmt.Sprintf("Verified signed push webhook %s on branch %s (%s).", del.DeliveryID, del.Branch, del.Outcome)
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, nil)
	})

	rt.Post("/secrets", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		meta, serr := s.PutEnvSecret(r.Context(), u, orgID, envID, r.FormValue("key"), r.FormValue("value"))
		if serr == nil && r.FormValue("redeploy_now") == "true" {
			op, derr := s.TriggerDeployment(r.Context(), u, TriggerDeployInput{
				OrgID: orgID,
				EnvID: envID,
			})
			if derr == nil {
				http.Redirect(w, r, "/operations/"+url.PathEscape(op.OperationID)+"?org_id="+url.QueryEscape(orgID), http.StatusSeeOther)
				return
			}
		}
		s.redirectWithSafeFlash(w, r, "/profiles", orgID, envID, fmt.Sprintf("Sealed secret %s (v%d) in Vault.", meta.Key, meta.Version), serr)
	})

	rt.Post("/deployments/promote", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		targetEnvID := r.FormValue("target_env_id")
		op, perr := s.PromoteRelease(r.Context(), u, orgID, r.FormValue("source_release_id"), targetEnvID)
		if perr != nil {
			s.redirectWithSafeFlash(w, r, "/deployments", orgID, targetEnvID, "", perr)
			return
		}
		http.Redirect(w, r, "/operations/"+url.PathEscape(op.OperationID)+"?org_id="+url.QueryEscape(orgID), http.StatusSeeOther)
	})

	rt.Post("/deployments/trigger", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		canaryWeight, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("canary_weight_pct")))
		op, derr := s.TriggerDeployment(r.Context(), u, TriggerDeployInput{
			OrgID:            orgID,
			EnvID:            envID,
			Branch:           r.FormValue("branch"),
			CommitSHA:        r.FormValue("commit_sha"),
			CanaryWeightPct:  canaryWeight,
			BreakGlass:       r.FormValue("break_glass") == "true" || r.FormValue("break_glass") == "on",
			BreakGlassReason: r.FormValue("break_glass_reason"),
		})
		if derr != nil {
			if errors.Is(derr, ErrPeerApprovalRequired) {
				s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, "Deployment queued for two-person (4-eyes) peer approval.", nil)
				return
			}
			s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, "", derr)
			return
		}
		recordCreatedResourceInSetup(r.Context(), r, orgID, func(sc *setupContext) {
			sc.EnvID = envID
		})
		http.Redirect(w, r, "/operations/"+url.PathEscape(op.OperationID)+"?org_id="+url.QueryEscape(orgID), http.StatusSeeOther)
	})

	rt.Post("/deployments/canary/weight", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		pct, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("weight_pct")))
		ev, cerr := s.UpdateCanaryWeight(r.Context(), u, orgID, envID, pct)
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID,
			fmt.Sprintf("Updated canary traffic weight to %d%% on %s.", pct, ev.Name), cerr)
	})

	rt.Post("/deployments/canary/promote", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		ev, perr := s.PromoteCanaryRelease(r.Context(), u, orgID, envID)
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID,
			fmt.Sprintf("Promoted canary release %s to 100%% live serving on %s.", ev.ActiveReleaseID, ev.Name), perr)
	})

	rt.Post("/deployments/canary/abort", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		ev, aerr := s.AbortCanaryRelease(r.Context(), u, orgID, envID)
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID,
			fmt.Sprintf("Aborted canary rollout and restored 100%% traffic to %s on %s.", ev.ActiveReleaseID, ev.Name), aerr)
	})

	rt.Post("/environments/:id/vars", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := router.Param(r, "id")
		restartNow := r.FormValue("restart_now") == "true"
		ev, restartResp, verr := s.UpsertEnvironmentVar(r.Context(), u, orgID, envID, r.FormValue("key"), r.FormValue("value"), restartNow)
		msg := fmt.Sprintf("Saved config variable %s on %s.", strings.TrimSpace(r.FormValue("key")), ev.Name)
		if restartResp != nil {
			msg = fmt.Sprintf("Saved %s and restarted %s cleanly in %d ms.", strings.TrimSpace(r.FormValue("key")), ev.Name, restartResp.ElapsedMillis)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, verr)
	})

	rt.Post("/environments/:id/vars/delete", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := router.Param(r, "id")
		restartNow := r.FormValue("restart_now") == "true"
		ev, _, derr := s.DeleteEnvironmentVar(r.Context(), u, orgID, envID, r.FormValue("key"), restartNow)
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID,
			fmt.Sprintf("Removed config variable %s from %s.", strings.TrimSpace(r.FormValue("key")), ev.Name), derr)
	})

	rt.Post("/environments/:id/restart", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		envID := router.Param(r, "id")
		res, rerr := s.RestartEnvironment(r.Context(), u, orgID, envID)
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID,
			fmt.Sprintf("Graceful restart completed for %s in %d ms (%s).", res.ActiveReleaseID, res.ElapsedMillis, res.HealthSummary), rerr)
	})

	rt.Post("/deployments/rollback", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		op, rerr := s.TriggerRollback(r.Context(), u, orgID, envID, r.FormValue("target_release_id"))
		if rerr != nil {
			s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, "", rerr)
			return
		}
		http.Redirect(w, r, "/operations/"+url.PathEscape(op.OperationID)+"?org_id="+url.QueryEscape(orgID), http.StatusSeeOther)
	})

	rt.Post("/operations/:id/cancel", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		opID := router.Param(r, "id")
		_, cerr := s.CancelOperation(r.Context(), u, orgID, opID)
		s.redirectWithSafeFlash(w, r, "/operations/"+url.PathEscape(opID), orgID, "", "Cancellation requested.", cerr)
	})

	rt.Post("/networking/tls", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		autoRenew := r.FormValue("auto_renew") != "false" && r.FormValue("auto_renew") != "0"
		rec, terr := s.IssueDomainTLSWithOptions(r.Context(), u, IssueDomainTLSInput{
			OrgID:         orgID,
			EnvID:         envID,
			Domain:        r.FormValue("domain"),
			IssuerMode:    r.FormValue("issuer_mode"),
			DirectoryURL:  r.FormValue("directory_url"),
			ChallengeType: r.FormValue("challenge_type"),
			ContactEmail:  r.FormValue("contact_email"),
			AutoRenew:     &autoRenew,
			ForceRenew:    r.FormValue("force_renew") == "1" || r.FormValue("force_renew") == "true",
		})
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, fmt.Sprintf("Issued X.509 certificate for %s (%s · %s)", rec.Domain, rec.IssuerMode, rec.ChallengeType), terr)
	})

	rt.Post("/networking/tls/renew-due", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		withinH, _ := strconv.Atoi(defaultStr(r.FormValue("within_hours"), "720"))
		if withinH <= 0 {
			withinH = 720
		}
		renewed, rerr := s.RenewDueDomainTLS(r.Context(), u, orgID, time.Duration(withinH)*time.Hour)
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", fmt.Sprintf("Checked ACME auto-renewals (%d certificate(s) renewed).", len(renewed)), rerr)
	})

	rt.Post("/networking/s3-target", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		cfg, serr := s.ConfigureS3BackupTarget(r.Context(), u, ConfigureS3TargetInput{
			OrgID:                 orgID,
			Enabled:               r.FormValue("enabled") == "1" || r.FormValue("enabled") == "true",
			Provider:              r.FormValue("provider"),
			Endpoint:              r.FormValue("endpoint"),
			Region:                r.FormValue("region"),
			Bucket:                r.FormValue("bucket"),
			Prefix:                r.FormValue("prefix"),
			AccessKeyID:           r.FormValue("access_key_id"),
			SecretAccessKey:       r.FormValue("secret_access_key"),
			UseVirtualHostedStyle: r.FormValue("use_virtual_hosted_style") == "1" || r.FormValue("use_virtual_hosted_style") == "true",
			AutoReplicate:         r.FormValue("auto_replicate") == "1" || r.FormValue("auto_replicate") == "true",
		})
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", fmt.Sprintf("Saved S3 replication target s3://%s/%s (%s).", cfg.Bucket, cfg.Prefix, cfg.LastStatus), serr)
	})

	rt.Post("/networking/s3-target/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		cfg, verr := s.VerifyS3BackupTarget(r.Context(), u, orgID)
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", fmt.Sprintf("Verified S3 bucket s3://%s/%s (%s).", cfg.Bucket, cfg.Prefix, cfg.LastStatus), verr)
	})

	rt.Post("/networking/backups/:id/replicate-s3", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		bk, rerr := s.ReplicateBackupToS3(r.Context(), u, orgID, router.Param(r, "id"))
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", fmt.Sprintf("Replicated backup %s to s3://%s/%s.", bk.BackupID, bk.S3Bucket, bk.S3ObjectKey), rerr)
	})

	rt.Post("/networking/workers", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		var args []string
		if a := strings.TrimSpace(r.FormValue("arg")); a != "" {
			args = []string{a}
		}
		wk, werr := s.UpsertWorker(r.Context(), u, orgID, envID, r.FormValue("name"), r.FormValue("command"), args)
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, "Started supervised worker "+wk.Name, werr)
	})

	rt.Post("/networking/backups", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		bk, berr := s.CreateVerifiedBackup(r.Context(), u, orgID, envID)
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, "Verified backup "+bk.BackupID+" via disposable restore.", berr)
	})

	rt.Post("/networking/backups/:id/restore", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		targetEnvID := r.FormValue("target_env_id")
		bkID := router.Param(r, "id")
		res, rerr := s.RestoreBackupToEnvironment(r.Context(), u, orgID, bkID, targetEnvID)
		s.redirectWithSafeFlash(w, r, "/networking", orgID, targetEnvID,
			fmt.Sprintf("Restored backup %s (%d files, schema v%d).", bkID, res.RestoredFiles, res.CurrentSchemaVer), rerr)
	})

	rt.Post("/networking/workers/:id/delete", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		derr := s.StopOrDeleteWorker(r.Context(), u, orgID, router.Param(r, "id"))
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", "Stopped and removed supervised worker.", derr)
	})

	rt.Post("/networking/schedules", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		var args []string
		if rawArgs := strings.TrimSpace(r.FormValue("args")); rawArgs != "" {
			args = strings.Fields(rawArgs)
		}
		tsk, serr := s.UpsertSchedule(r.Context(), u, orgID, envID, r.FormValue("name"), r.FormValue("cron_expr"), r.FormValue("command"), args)
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, "Saved cron schedule "+tsk.Name+" ("+tsk.CronExpr+").", serr)
	})

	rt.Post("/networking/schedules/:id/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		tsk, rerr := s.RunScheduleNow(r.Context(), u, orgID, router.Param(r, "id"))
		s.redirectWithSafeFlash(w, r, "/networking", orgID, tsk.EnvID, "Executed scheduled task "+tsk.Name+" ("+tsk.LastStatus+").", rerr)
	})

	rt.Post("/networking/schedules/:id/delete", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		derr := s.DeleteSchedule(r.Context(), u, orgID, router.Param(r, "id"))
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", "Removed cron schedule.", derr)
	})

	rt.Post("/projects/previews", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		prNum, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("pr_number")))
		_, op, perr := s.LaunchPRPreviewEnvironment(
			r.Context(),
			u,
			orgID,
			r.FormValue("service_id"),
			prNum,
			r.FormValue("branch"),
			r.FormValue("commit_sha"),
			r.FormValue("title"),
		)
		if perr != nil {
			s.redirectWithSafeFlash(w, r, "/projects", orgID, "", "", perr)
			return
		}
		http.Redirect(w, r, "/operations/"+url.PathEscape(op.OperationID)+"?org_id="+url.QueryEscape(orgID), http.StatusSeeOther)
	})

	rt.Post("/environments/:id/teardown", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		terr := s.TeardownPreviewEnvironment(r.Context(), u, orgID, router.Param(r, "id"))
		s.redirectWithSafeFlash(w, r, "/projects", orgID, "", "Tore down ephemeral PR preview environment.", terr)
	})

	rt.Post("/observability/probe", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		res, perr := s.ProbeEnvironmentHealth(r.Context(), u, orgID, envID)
		s.redirectWithSafeFlash(w, r, "/observability", orgID, envID, "Health probe completed: "+res.Summary, perr)
	})

	rt.Post("/observability/webhooks", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		rec, werr := s.CreateAlertWebhook(r.Context(), u, orgID, r.FormValue("name"), r.FormValue("target_url"), r.FormValue("signing_secret"), nil)
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", "Registered signed incident webhook "+rec.Name+".", werr)
	})

	rt.Post("/observability/webhooks/:id/test", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		rec, terr := s.TestAlertWebhook(r.Context(), u, orgID, router.Param(r, "id"))
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", "Delivered signed test alert to "+rec.Name+" ("+rec.LastStatus+").", terr)
	})

	rt.Post("/observability/webhooks/:id/delete", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		derr := s.DeleteAlertWebhook(r.Context(), u, orgID, router.Param(r, "id"))
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", "Removed incident webhook.", derr)
	})

	rt.Post("/organizations/tokens", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		ttlDays, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("ttl_days")))
		rec, rawTok, merr := s.MintAPIToken(r.Context(), u, orgID, r.FormValue("name"), r.FormValue("scoped_role"), ttlDays)
		if merr == nil {
			if sess := session.FromContext(r.Context()); sess != nil {
				sess.Set("minted_api_token_org", orgID)
				sess.Set("minted_api_token_raw", rawTok)
				sess.Set("minted_api_token_name", rec.Name)
				sess.Set("minted_api_token_role", rec.ScopedRole)
			}
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Minted scoped API token "+rec.Name+". Copy the secret value now; it will not be shown again.", merr)
	})

	rt.Post("/organizations/tokens/:id/revoke", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		rerr := s.RevokeAPIToken(r.Context(), u, orgID, router.Param(r, "id"))
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Revoked API token.", rerr)
	})

	rt.Post("/organizations/members/:id/role", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		mem, merr := s.UpdateMemberRole(r.Context(), u, orgID, router.Param(r, "id"), r.FormValue("role"))
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "",
			fmt.Sprintf("Updated %s role to %s.", mem.UserEmail, mem.Role), merr)
	})

	rt.Post("/organizations/members/:id/remove", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		rerr := s.RemoveMember(r.Context(), u, orgID, router.Param(r, "id"))
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Removed organization member.", rerr)
	})

	rt.Post("/account/mfa/begin", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		ticket, merr := s.BeginTOTPSetup(r.Context(), u)
		if merr == nil {
			if sess := session.FromContext(r.Context()); sess != nil {
				if raw, jerr := json.Marshal(ticket); jerr == nil {
					sess.Set("mfa_setup_ticket", string(raw))
				}
			}
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Scan the QR code below with your authenticator app and enter a 6-digit verification code.", merr)
	})

	rt.Post("/account/mfa/cancel", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("mfa_setup_ticket", "")
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Cancelled two-factor setup.", nil)
	})

	rt.Post("/account/mfa/confirm", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		codes, cerr := s.ConfirmTOTPSetup(r.Context(), u, r.FormValue("code"))
		if cerr == nil {
			if sess := session.FromContext(r.Context()); sess != nil {
				sess.Set("mfa_setup_ticket", "")
				if raw, jerr := json.Marshal(codes); jerr == nil {
					sess.Set("mfa_recovery_codes", string(raw))
				}
			}
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Two-factor authentication enabled. Save your 8 single-use recovery codes now.", cerr)
	})

	rt.Post("/account/mfa/disable", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		derr := s.DisableTOTP(r.Context(), u, r.FormValue("code"))
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Disabled two-factor authentication.", derr)
	})

	rt.Post("/account/sessions/revoke", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		updated, rerr := s.RevokeOtherSessions(r.Context(), u)
		if rerr == nil {
			if sess := session.FromContext(r.Context()); sess != nil {
				sess.Set("security_epoch", strconv.FormatUint(max(uint64(1), updated.SecurityEpoch), 10))
			}
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Revoked all other active sessions and previously issued JWTs.", rerr)
	})

	rt.Get("/billing/self-host-kit", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		dom := strings.TrimSpace(r.URL.Query().Get("domain"))
		tarBytes, shaHex, err := GenerateSelfHostKit(SelfHostKitOptions{Domain: dom})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", `attachment; filename="rawxforge-self-host-kit.tar.gz"`)
		w.Header().Set("X-Archive-SHA256", shaHex)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(tarBytes)
	})

	rt.Post("/billing/dr-snapshot", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		snapBytes, shaHex, err := s.ExportControlPlaneSnapshot(r.Context(), u, r.FormValue("passphrase"))
		if err != nil {
			s.redirectWithSafeFlash(w, r, "/billing", orgID, "", "", err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="rawxforge-control-plane.rfdr"`)
		w.Header().Set("X-Snapshot-SHA256", shaHex)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(snapBytes)
	})

	rt.Post("/billing/subscribe", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		org, _, aerr := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleBilling, "billing.subscribe")
		if aerr != nil {
			s.redirectWithSafeFlash(w, r, "/billing", orgID, "", "", aerr)
			return
		}
		planCode := r.FormValue("plan_code")
		sub, _, serr := s.Billing.SubscribeSandbox(r.Context(), org, planCode, "pm_tok_sandbox_visa", "")
		if serr == nil {
			org.PlanCode = sub.PlanCode
			org.EntitlementState = domain.EntitlementSandbox
			org.UpdatedAt = time.Now().UTC()
			s.saveOrg(r, org)
			s.RecordAudit(r.Context(), org.OrgID, u.UserID, u.Email, "organization", org.OrgID, "billing.subscribe", "allow", "updated sandbox subscription plan to "+sub.PlanCode)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", "Updated sandbox subscription plan to "+planCode, serr)
	})

	rt.Post("/networking/backing", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		rec, err := s.ProvisionBackingService(r.Context(), u, ProvisionBackingServiceInput{
			OrgID:       orgID,
			LinkedEnvID: r.FormValue("linked_env_id"),
			ServerID:    r.FormValue("server_id"),
			Name:        r.FormValue("name"),
			Engine:      r.FormValue("engine"),
		})
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", fmt.Sprintf("Provisioned managed %s backing service %s (%s).", rec.Engine, rec.Name, rec.EndpointAddr), err)
	})

	rt.Post("/networking/backing/snapshot", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		rec, bkp, err := s.SnapshotBackingService(r.Context(), u, orgID, r.FormValue("backing_id"))
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", fmt.Sprintf("Captured SHA-256 snapshot for %s (%d bytes).", rec.Name, bkp.SizeBytes), err)
	})

	rt.Post("/networking/backing/rotate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		restartNow := r.FormValue("restart_linked_env") == "1" || r.FormValue("restart_linked_env") == "on"
		rec, err := s.RotateBackingServiceCredentials(r.Context(), u, orgID, r.FormValue("backing_id"), restartNow)
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", fmt.Sprintf("Rotated credentials for %s to version v%d.", rec.Name, rec.CredentialVersion), err)
	})

	rt.Post("/projects/environments/cluster", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		batchSz, _ := strconv.Atoi(r.FormValue("rolling_batch_size"))
		env, err := s.UpdateEnvironmentClusterPool(r.Context(), u, orgID, envID, r.Form["cluster_server_ids"], batchSz)
		s.redirectWithSafeFlash(w, r, "/projects", orgID, envID, fmt.Sprintf("Updated cluster pool for %s (%d host(s), batch size %d).", env.Name, len(env.EffectiveServerIDs()), env.RollingBatchSize), err)
	})

	rt.Post("/deployments/cluster-probe", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		envID := r.FormValue("env_id")
		env, err := s.ProbeEnvironmentCluster(r.Context(), u, orgID, envID)
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, fmt.Sprintf("Probed %d-host cluster pool on %s (%s).", len(env.EffectiveServerIDs()), env.Name, env.ObservedState), err)
	})

	rt.Post("/organizations/smtp", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		port, _ := strconv.Atoi(r.FormValue("port"))
		cfg, err := s.ConfigureOutboundSMTP(r.Context(), u, ConfigureOutboundSMTPInput{
			OrgID:       orgID,
			Enabled:     r.FormValue("enabled") == "1" || r.FormValue("enabled") == "on",
			Mode:        r.FormValue("mode"),
			Host:        r.FormValue("host"),
			Port:        port,
			TLSPolicy:   r.FormValue("tls_policy"),
			Username:    r.FormValue("username"),
			Password:    r.FormValue("password"),
			FromAddress: r.FormValue("from_address"),
			FromName:    r.FormValue("from_name"),
		})
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", fmt.Sprintf("Saved outbound mail settings (mode: %s).", cfg.Mode), err)
	})

	rt.Post("/organizations/smtp/test", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		rec, err := s.SendTestSMTPEmail(r.Context(), u, orgID, r.FormValue("to_email"))
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", fmt.Sprintf("Sent verification email to %s (%s).", rec.ToAddress, rec.Status), err)
	})

	rt.Post("/billing/gateway", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.URL.Query().Get("org_id")
		mode := "sandbox"
		if r.FormValue("live_mode") == "1" || r.FormValue("live_mode") == "on" || r.FormValue("mode") == "live" {
			mode = "live"
		}
		cfg, err := s.ConfigureBillingGateway(r.Context(), u, orgID, r.FormValue("provider"), mode, r.FormValue("webhook_secret"))
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", fmt.Sprintf("Updated billing webhook adapter (%s · %s mode).", cfg.Provider, cfg.Mode), err)
	})

	// -------------------------------------------------------------------------
	// JSON REST API v1 (/api/v1/...) + Live SSE + Resumable Logs + Export
	// -------------------------------------------------------------------------
	rt.Post("/api/v1/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			SetupToken  string `json:"setup_token"`
			Email       string `json:"email"`
			DisplayName string `json:"display_name"`
			Password    string `json:"password"`
			OrgName     string `json:"org_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		u, org, berr := s.BootstrapFirstAdmin(r.Context(), in.SetupToken, in.Email, in.DisplayName, in.Password, in.OrgName)
		if berr != nil {
			writeAPIError(w, mapStatus(berr), berr)
			return
		}
		_, tok, _ := s.AuthenticatePassword(r.Context(), in.Email, in.Password)
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"user": u, "organization": org, "access_token": tok})
	})

	rt.Post("/api/v1/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Email    string `json:"email"`
			Password string `json:"password"`
			Code     string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		u, tok, lerr := s.AuthenticateWithMFA(r.Context(), in.Email, in.Password, in.Code)
		if lerr != nil {
			if errors.Is(lerr, ErrMFARequired) {
				_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{
					"ok":           false,
					"mfa_required": true,
					"error":        lerr.Error(),
				})
				return
			}
			writeAPIError(w, http.StatusUnauthorized, lerr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"user": u, "access_token": tok})
	})

	rt.Get("/api/v1/profiles", func(w http.ResponseWriter, r *http.Request) {
		if s.requireAPIUser(w, r) == nil {
			return
		}
		enabled := s.EnabledProfilesCatalog()
		manifest := s.QualificationManifest()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"profiles":               profiles.Catalog(),
			"selectable_profiles":    enabled,
			"selectable_count":       len(enabled),
			"declared_scope_count":   profiles.DeclaredScopeCount(),
			"qualification_manifest": manifest,
			"host_environment":       s.hostReport,
		})
	})

	rt.Get("/api/v1/organizations", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"organizations": s.ListUserOrganizations(r.Context(), u.UserID)})
	})

	rt.Get("/api/v1/projects", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.projects.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"projects":     queryByOrg[domain.Project](r.Context(), s.Core.DB, domain.TableProjects, orgID),
			"services":     queryByOrg[domain.Service](r.Context(), s.Core.DB, domain.TableServices, orgID),
			"environments": queryByOrg[domain.Environment](r.Context(), s.Core.DB, domain.TableEnvironments, orgID),
		})
	})

	rt.Get("/api/v1/secrets", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.secrets.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"secrets": queryByOrg[domain.SecretMetadata](r.Context(), s.Core.DB, domain.TableSecrets, orgID),
		})
	})

	rt.Post("/api/v1/deployments", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in TriggerDeployInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		op, derr := s.TriggerDeployment(r.Context(), u, in)
		if derr != nil {
			writeAPIError(w, mapStatus(derr), derr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusAccepted, op)
	})

	rt.Post("/api/v1/rollbacks", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID           string `json:"org_id"`
			EnvID           string `json:"env_id"`
			TargetReleaseID string `json:"target_release_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		op, rerr := s.TriggerRollback(r.Context(), u, in.OrgID, in.EnvID, in.TargetReleaseID)
		if rerr != nil {
			writeAPIError(w, mapStatus(rerr), rerr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusAccepted, op)
	})

	rt.Get("/api/v1/backups", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.backups.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		bks := queryByOrg[domain.BackupRecord](r.Context(), s.Core.DB, domain.TableBackups, orgID)
		sort.Slice(bks, func(i, j int) bool { return bks[i].CreatedAt.After(bks[j].CreatedAt) })
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"backups": bks})
	})

	rt.Post("/api/v1/backups", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID string `json:"org_id"`
			EnvID string `json:"env_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		bk, berr := s.CreateVerifiedBackup(r.Context(), u, in.OrgID, in.EnvID)
		if berr != nil {
			writeAPIError(w, mapStatus(berr), berr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, bk)
	})

	rt.Post("/api/v1/backups/:id/restore", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID       string `json:"org_id"`
			TargetEnvID string `json:"target_env_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		res, rerr := s.RestoreBackupToEnvironment(r.Context(), u, in.OrgID, router.Param(r, "id"), in.TargetEnvID)
		if rerr != nil {
			writeAPIError(w, mapStatus(rerr), rerr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	rt.Post("/api/v1/previews", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID     string `json:"org_id"`
			ServiceID string `json:"service_id"`
			PRNumber  int    `json:"pr_number"`
			Branch    string `json:"branch"`
			CommitSHA string `json:"commit_sha"`
			Title     string `json:"title"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		env, op, perr := s.LaunchPRPreviewEnvironment(r.Context(), u, in.OrgID, in.ServiceID, in.PRNumber, in.Branch, in.CommitSHA, in.Title)
		if perr != nil {
			writeAPIError(w, mapStatus(perr), perr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusAccepted, map[string]any{"environment": env, "operation": op})
	})

	rt.Delete("/api/v1/previews/:id", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if err := s.TeardownPreviewEnvironment(r.Context(), u, orgID, router.Param(r, "id")); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	rt.Get("/api/v1/tokens", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		toks, err := s.ListAPITokens(r.Context(), u, orgID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"tokens": toks})
	})

	rt.Post("/api/v1/tokens", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID      string `json:"org_id"`
			Name       string `json:"name"`
			ScopedRole string `json:"scoped_role"`
			TTLDays    int    `json:"ttl_days"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, rawTok, err := s.MintAPIToken(r.Context(), u, in.OrgID, in.Name, in.ScopedRole, in.TTLDays)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"token": rec, "raw_token": rawTok})
	})

	rt.Delete("/api/v1/tokens/:id", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if err := s.RevokeAPIToken(r.Context(), u, orgID, router.Param(r, "id")); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	rt.Get("/api/v1/telemetry", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.telemetry.get"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		srvs := queryByOrg[domain.Server](r.Context(), s.Core.DB, domain.TableServers, orgID)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"hosts": s.CollectOrgHostTelemetry(r.Context(), orgID, srvs)})
	})

	rt.Post("/api/v1/environments/:id/probe", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		res, err := s.ProbeEnvironmentHealth(r.Context(), u, orgID, router.Param(r, "id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	rt.Post("/api/v1/environments/:id/vars", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID      string `json:"org_id"`
			Key        string `json:"key"`
			Value      string `json:"value"`
			RestartNow bool   `json:"restart_now"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		env, restartResp, err := s.UpsertEnvironmentVar(r.Context(), u, in.OrgID, router.Param(r, "id"), in.Key, in.Value, in.RestartNow)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"environment": env, "restart": restartResp})
	})

	rt.Delete("/api/v1/environments/:id/vars", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		key := r.URL.Query().Get("key")
		restartNow := r.URL.Query().Get("restart_now") == "true"
		env, restartResp, err := s.DeleteEnvironmentVar(r.Context(), u, orgID, router.Param(r, "id"), key, restartNow)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"environment": env, "restart": restartResp})
	})

	rt.Post("/api/v1/environments/:id/restart", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		orgID := defaultStr(in.OrgID, r.URL.Query().Get("org_id"))
		res, err := s.RestartEnvironment(r.Context(), u, orgID, router.Param(r, "id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	rt.Get("/api/v1/environments/:id/logs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))
		res, err := s.InspectLiveEnvironment(r.Context(), u, orgID, router.Param(r, "id"), lines)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	rt.Post("/api/v1/environments/:id/canary", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID     string `json:"org_id"`
			Action    string `json:"action"` // "weight", "promote", "abort"
			WeightPct int    `json:"weight_pct"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		envID := router.Param(r, "id")
		var env domain.Environment
		var err error
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "promote":
			env, err = s.PromoteCanaryRelease(r.Context(), u, in.OrgID, envID)
		case "abort":
			env, err = s.AbortCanaryRelease(r.Context(), u, in.OrgID, envID)
		default:
			env, err = s.UpdateCanaryWeight(r.Context(), u, in.OrgID, envID, in.WeightPct)
		}
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "environment": env})
	})

	rt.Get("/api/v1/self-host-kit", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		tarBytes, shaHex, err := GenerateSelfHostKit(SelfHostKitOptions{
			Domain:     r.URL.Query().Get("domain"),
			ListenAddr: r.URL.Query().Get("listen_addr"),
		})
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", `attachment; filename="rawxforge-self-host-kit.tar.gz"`)
		w.Header().Set("X-Archive-SHA256", shaHex)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(tarBytes)
	})

	rt.Post("/api/v1/platform/snapshot", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			Passphrase string `json:"passphrase"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		snapBytes, shaHex, err := s.ExportControlPlaneSnapshot(r.Context(), u, in.Passphrase)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Snapshot-SHA256", shaHex)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(snapBytes)
	})

	rt.Get("/api/v1/backing-services", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.backing.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"backing_services": s.ListBackingServices(r.Context(), orgID)})
	})

	rt.Post("/api/v1/backing-services", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ProvisionBackingServiceInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ProvisionBackingService(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	rt.Post("/api/v1/backing-services/:id/snapshot", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		orgID := defaultStr(in.OrgID, r.URL.Query().Get("org_id"))
		rec, bkp, err := s.SnapshotBackingService(r.Context(), u, orgID, router.Param(r, "id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"backing_service": rec, "backup": bkp})
	})

	rt.Post("/api/v1/backing-services/:id/rotate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID            string `json:"org_id"`
			RestartLinkedEnv bool   `json:"restart_linked_env"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		orgID := defaultStr(in.OrgID, r.URL.Query().Get("org_id"))
		rec, err := s.RotateBackingServiceCredentials(r.Context(), u, orgID, router.Param(r, "id"), in.RestartLinkedEnv)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/environments/:id/cluster", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID            string   `json:"org_id"`
			ClusterServerIDs []string `json:"cluster_server_ids"`
			RollingBatchSize int      `json:"rolling_batch_size"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		env, err := s.UpdateEnvironmentClusterPool(r.Context(), u, in.OrgID, router.Param(r, "id"), in.ClusterServerIDs, in.RollingBatchSize)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, env)
	})

	rt.Post("/api/v1/environments/:id/cluster-probe", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		orgID := defaultStr(in.OrgID, r.URL.Query().Get("org_id"))
		env, err := s.ProbeEnvironmentCluster(r.Context(), u, orgID, router.Param(r, "id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, env)
	})

	rt.Get("/api/v1/smtp", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.smtp.get"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"config": s.GetOutboundSMTPConfig(r.Context(), orgID),
			"outbox": s.ListOutboundEmails(r.Context(), orgID),
		})
	})

	rt.Post("/api/v1/smtp", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureOutboundSMTPInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		cfg, err := s.ConfigureOutboundSMTP(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, cfg)
	})

	rt.Post("/api/v1/smtp/test", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID   string `json:"org_id"`
			ToEmail string `json:"to_email"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.SendTestSMTPEmail(r.Context(), u, in.OrgID, in.ToEmail)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Get("/api/v1/billing/gateway", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleBilling, "api.billing.gateway"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, s.GetBillingGatewayConfig(r.Context(), orgID))
	})

	rt.Post("/api/v1/billing/gateway", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID         string `json:"org_id"`
			Provider      string `json:"provider"`
			Mode          string `json:"mode"`
			WebhookSecret string `json:"webhook_secret"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		cfg, err := s.ConfigureBillingGateway(r.Context(), u, in.OrgID, in.Provider, in.Mode, in.WebhookSecret)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, cfg)
	})

	rt.Get("/api/v1/providers", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.providers.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"providers": s.ListProviderConnections(r.Context(), orgID)})
	})

	rt.Post("/api/v1/providers", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID        string `json:"org_id"`
			ProviderType string `json:"provider_type"`
			DisplayName  string `json:"display_name"`
			APIBaseURL   string `json:"api_base_url"`
			APIToken     string `json:"api_token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		pc, perr := s.ConnectProvider(r.Context(), u, in.OrgID, in.ProviderType, in.DisplayName, in.APIBaseURL, in.APIToken)
		if perr != nil {
			writeAPIError(w, mapStatus(perr), perr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, pc)
	})

	rt.Post("/api/v1/servers/provision", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID          string `json:"org_id"`
			ProviderConnID string `json:"provider_conn_id"`
			Name           string `json:"name"`
			Region         string `json:"region"`
			SizeSlug       string `json:"size_slug"`
			ImageSlug      string `json:"image_slug"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		srv, cloudInit, serr := s.ProvisionCloudServer(r.Context(), u, in.OrgID, in.ProviderConnID, in.Name, in.Region, in.SizeSlug, in.ImageSlug)
		if serr != nil {
			writeAPIError(w, mapStatus(serr), serr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"server": srv, "cloud_init": cloudInit})
	})

	rt.Get("/api/v1/servers/:id/detach-preview", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		prev, err := s.PreviewServerDetach(r.Context(), u, orgID, router.Param(r, "id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, prev)
	})

	rt.Post("/api/v1/servers/:id/detach", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID  string `json:"org_id"`
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in)
		orgID := defaultStr(strings.TrimSpace(in.OrgID), strings.TrimSpace(r.URL.Query().Get("org_id")))
		res, err := s.DetachServer(r.Context(), u, orgID, router.Param(r, "id"), in.Reason)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	rt.Post("/api/v1/servers/:id/rotate-token", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID       string `json:"org_id"`
			GraceTTLSec int    `json:"grace_ttl_sec"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in)
		orgID := defaultStr(strings.TrimSpace(in.OrgID), strings.TrimSpace(r.URL.Query().Get("org_id")))
		grace := 15 * time.Minute
		if in.GraceTTLSec > 0 {
			grace = time.Duration(in.GraceTTLSec) * time.Second
		}
		cred, prevHash, err := s.RotateServerToken(r.Context(), u, orgID, router.Param(r, "id"), grace)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"credential":   cred,
			"prev_sha256":  prevHash,
			"grace_ttl_ms": grace.Milliseconds(),
		})
	})

	rt.Post("/api/v1/servers/:id/revoke-token", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in)
		orgID := defaultStr(strings.TrimSpace(in.OrgID), strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err := s.RevokeServerToken(r.Context(), u, orgID, router.Param(r, "id")); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	rt.Post("/api/v1/tls", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in IssueDomainTLSInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, terr := s.IssueDomainTLSWithOptions(r.Context(), u, in)
		if terr != nil {
			writeAPIError(w, mapStatus(terr), terr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/tls/renew-due", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID       string `json:"org_id"`
			WithinHours int    `json:"within_hours"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		if in.WithinHours <= 0 {
			in.WithinHours = 720
		}
		renewed, rerr := s.RenewDueDomainTLS(r.Context(), u, in.OrgID, time.Duration(in.WithinHours)*time.Hour)
		if rerr != nil {
			writeAPIError(w, mapStatus(rerr), rerr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"renewed_count": len(renewed), "records": renewed})
	})

	rt.Get("/api/v1/s3-target", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.s3_target.get"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, s.GetS3BackupTargetConfig(r.Context(), orgID))
	})

	rt.Post("/api/v1/s3-target", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureS3TargetInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		cfg, serr := s.ConfigureS3BackupTarget(r.Context(), u, in)
		if serr != nil {
			writeAPIError(w, mapStatus(serr), serr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, cfg)
	})

	rt.Post("/api/v1/s3-target/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.OrgID == "" {
			in.OrgID = r.URL.Query().Get("org_id")
		}
		cfg, verr := s.VerifyS3BackupTarget(r.Context(), u, in.OrgID)
		if verr != nil {
			writeAPIError(w, mapStatus(verr), verr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, cfg)
	})

	rt.Post("/api/v1/backups/:id/replicate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.OrgID == "" {
			in.OrgID = r.URL.Query().Get("org_id")
		}
		bk, rerr := s.ReplicateBackupToS3(r.Context(), u, in.OrgID, router.Param(r, "id"))
		if rerr != nil {
			writeAPIError(w, mapStatus(rerr), rerr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, bk)
	})

	rt.Post("/api/v1/platform/snapshot-s3", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID      string `json:"org_id"`
			Passphrase string `json:"passphrase"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		key, shaHex, rerr := s.ReplicateControlPlaneDRToS3(r.Context(), u, in.OrgID, in.Passphrase)
		if rerr != nil {
			writeAPIError(w, mapStatus(rerr), rerr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"s3_object_key": key, "sha256": shaHex})
	})

	rt.Post("/api/v1/services/:id/preview-policy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID          string `json:"org_id"`
			Enabled        bool   `json:"enabled"`
			DomainTemplate string `json:"domain_template"`
			AutoTLS        bool   `json:"auto_tls"`
			CopyEnvVars    bool   `json:"copy_env_vars"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		sv, serr := s.ConfigureServicePRPreviewPolicy(r.Context(), u, in.OrgID, router.Param(r, "id"), in.Enabled, in.DomainTemplate, in.AutoTLS, in.CopyEnvVars)
		if serr != nil {
			writeAPIError(w, mapStatus(serr), serr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, sv)
	})

	rt.Get("/api/v1/operations/:id", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.operations.get"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		op, err := getScopedByID[domain.Operation](r.Context(), s.Core.DB, domain.TableOperations, router.Param(r, "id"), orgID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, op)
	})

	rt.Get("/api/v1/operations/:id/logs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.operations.logs"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		opID := router.Param(r, "id")
		if _, err := getScopedByID[domain.Operation](r.Context(), s.Core.DB, domain.TableOperations, opID, orgID); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		afterSeq, _ := strconv.Atoi(r.URL.Query().Get("after_seq"))
		all := queryByOrg[domain.OperationLogEntry](r.Context(), s.Core.DB, domain.TableOperationLogs, orgID)
		var matching []domain.OperationLogEntry
		for _, l := range all {
			if l.OperationID == opID {
				matching = append(matching, l)
			}
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"logs": sortOperationLogs(matching, afterSeq)})
	})

	// Tenant-scoped Server-Sent Events (SSE) stream
	rt.Get("/api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "api.events.sse"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Now().Add(45 * time.Second))
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		if _, werr := io.WriteString(w, ": rawxforge-sse-connected\n\n"); werr != nil {
			return
		}
		flusher.Flush()

		_, ch, cancel := s.Events.Subscribe(orgID)
		defer cancel()

		keepAlive := time.NewTicker(15 * time.Second)
		defer keepAlive.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-keepAlive.C:
				_ = rc.SetWriteDeadline(time.Now().Add(45 * time.Second))
				if _, werr := io.WriteString(w, ": heartbeat\n\n"); werr != nil {
					return
				}
				flusher.Flush()
			case ev, open := <-ch:
				if !open {
					return
				}
				_ = rc.SetWriteDeadline(time.Now().Add(45 * time.Second))
				b, _ := json.Marshal(ev)
				if _, werr := fmt.Fprintf(w, "id: %s\ndata: %s\n\n", ev.EventID, string(b)); werr != nil {
					return
				}
				flusher.Flush()
			}
		}
	})

	// Zero-Lock-In Standalone Offboarding Export (.tar.gz)
	rt.Get("/api/v1/export", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := r.URL.Query().Get("org_id")
		tarBytes, shaHex, err := s.ExportOrganizationBundle(r.Context(), u, orgID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"rawxforge-export-%s.tar.gz\"", orgID))
		w.Header().Set("X-Archive-SHA256", shaHex)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(tarBytes)
	})

	// -------------------------------------------------------------------------
	// Signed External Webhook Endpoints (HMAC-SHA256 Verified Over Raw Body)
	// -------------------------------------------------------------------------
	handleMultiGitWebhook := func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		repoID := router.Param(r, "repo_id")
		if repoID == "" {
			repoID = r.URL.Query().Get("repo_id")
		}
		res, werr := s.HandleGitWebhook(r.Context(), repoID, r.Header, rawBody)
		if werr != nil {
			writeAPIError(w, mapStatus(werr), werr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}
	rt.Post("/webhooks/git", handleMultiGitWebhook)
	rt.Post("/webhooks/git/:repo_id", handleMultiGitWebhook)
	rt.Post("/webhooks/gitlab/:repo_id", handleMultiGitWebhook)
	rt.Post("/webhooks/gitea/:repo_id", handleMultiGitWebhook)

	rt.Post("/webhooks/github/:repo_id", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		res, werr := s.HandleGitHubWebhookWithHeaders(
			r.Context(),
			router.Param(r, "repo_id"),
			r.Header,
			rawBody,
		)
		if werr != nil {
			writeAPIError(w, mapStatus(werr), werr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	handleBillingWebhookHTTP := func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		res, berr := s.HandleBillingWebhookForOrg(r.Context(), r.URL.Query().Get("org_id"), rawBody, r.Header)
		if berr != nil {
			writeAPIError(w, mapStatus(berr), berr)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}
	rt.Post("/webhooks/billing", handleBillingWebhookHTTP)
	rt.Post("/api/v1/webhooks/billing", handleBillingWebhookHTTP)

	// -------------------------------------------------------------------------
	// Wave 4: Passkeys (WebAuthn), Edge Shield & L4 Streams, Release Tasks,
	// Synthetic Uptime Probes & Bearer-Authenticated OpenMetrics Exporter
	// -------------------------------------------------------------------------
	openMetricsHandler := s.OpenMetricsHTTPHandler()
	rt.Get("/metrics/openmetrics", openMetricsHandler.ServeHTTP)
	rt.Get("/api/v1/metrics/openmetrics", openMetricsHandler.ServeHTTP)

	// Unauthenticated WebAuthn Passkey Sign-In (Conditional UI & Explicit Button)
	handlePasskeyLoginOptions := func(w http.ResponseWriter, r *http.Request) {
		cond := r.URL.Query().Get("conditional") == "1" || r.URL.Query().Get("conditional") == "true"
		rpID := ResolveWebAuthnRPID(r)
		opts, err := s.BeginUserPasskeyLogin(r.Context(), rpID, cond)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, opts)
	}
	rt.Get("/api/v1/auth/passkeys/login/options", handlePasskeyLoginOptions)
	rt.Post("/api/v1/auth/passkeys/login/options", handlePasskeyLoginOptions)

	rt.Post("/api/v1/auth/passkeys/login/verify", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 128*1024))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		u, verr := s.FinishUserPasskeyLogin(r.Context(), rawBody, r.RemoteAddr, r.UserAgent())
		if verr != nil {
			if isPasskeyNotFoundError(verr) {
				// Clean HTTP 404 so client invokes PublicKeyCredential.signalUnknownCredential
				writeAPIError(w, http.StatusNotFound, verr)
				return
			}
			writeAPIError(w, http.StatusUnauthorized, verr)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Regenerate(r.Context())
			sess.SetUserID(u.UserID)
			sess.Set("security_epoch", strconv.FormatUint(max(uint64(1), u.SecurityEpoch), 10))
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"user_id":  u.UserID,
			"email":    u.Email,
			"redirect": "/",
		})
	})

	// Authenticated WebAuthn Passkey Registration, Management & Signal API Sync
	rt.Get("/api/v1/auth/passkeys", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		mgmt, err := s.ListUserPasskeysManagement(r.Context(), u, ResolveWebAuthnRPID(r))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, mgmt)
	})

	rt.Post("/api/v1/auth/passkeys/register/options", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			Label     string `json:"label"`
			Promotion bool   `json:"promotion"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		opts, err := s.BeginUserPasskeyRegistration(r.Context(), u, ResolveWebAuthnRPID(r), body.Label, body.Promotion)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, opts)
	})

	rt.Post("/api/v1/auth/passkeys/register/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 128*1024))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		label := strings.TrimSpace(r.URL.Query().Get("label"))
		rec, rerr := s.FinishUserPasskeyRegistration(r.Context(), u, orgID, rawBody, label)
		if rerr != nil {
			writeAPIError(w, http.StatusBadRequest, rerr)
			return
		}
		mgmt, _ := s.ListUserPasskeysManagement(r.Context(), u, ResolveWebAuthnRPID(r))
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"ok":         true,
			"credential": rec,
			"management": mgmt,
		})
	})

	rt.Put("/api/v1/auth/passkeys/:credential_id", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			Name  string `json:"name"`
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		rec, err := s.RenameUserPasskey(r.Context(), u, body.OrgID, router.Param(r, "credential_id"), body.Name)
		if err != nil {
			if isPasskeyNotFoundError(err) {
				writeAPIError(w, http.StatusNotFound, err)
				return
			}
			writeAPIError(w, mapStatus(err), err)
			return
		}
		mgmt, _ := s.ListUserPasskeysManagement(r.Context(), u, ResolveWebAuthnRPID(r))
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"credential": rec,
			"management": mgmt,
		})
	})

	rt.Delete("/api/v1/auth/passkeys/:credential_id", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if err := s.DeleteUserPasskey(r.Context(), u, orgID, router.Param(r, "credential_id")); err != nil {
			if isPasskeyNotFoundError(err) {
				writeAPIError(w, http.StatusNotFound, err)
				return
			}
			writeAPIError(w, mapStatus(err), err)
			return
		}
		mgmt, _ := s.ListUserPasskeysManagement(r.Context(), u, ResolveWebAuthnRPID(r))
		_ = rawhttp.JSON(w, http.StatusOK, mgmt)
	})

	rt.Put("/api/v1/auth/profile", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			DisplayName string `json:"displayName"`
			OrgID       string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		out, err := s.UpdateUserProfileDetails(r.Context(), u, body.OrgID, body.DisplayName, ResolveWebAuthnRPID(r))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, out)
	})

	rt.Post("/organizations/profile", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		_, err := s.UpdateUserProfileDetails(r.Context(), u, orgID, r.FormValue("display_name"), ResolveWebAuthnRPID(r))
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Account display name updated.", err)
	})

	rt.Post("/organizations/passkeys/:credential_id/rename", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		_, err := s.RenameUserPasskey(r.Context(), u, orgID, router.Param(r, "credential_id"), r.FormValue("name"))
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Passkey nickname updated.", err)
	})

	rt.Post("/organizations/passkeys/:credential_id/delete", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		err := s.DeleteUserPasskey(r.Context(), u, orgID, router.Param(r, "credential_id"))
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Passkey removed from account.", err)
	})

	// Edge Shield & L4 TCP/UDP Stream Forwarding (UI + REST)
	rt.Post("/edge-shield/configure", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		rps, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("requests_per_sec")), 64)
		burst, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("burst")))
		maxMB, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("max_body_mb")), 10, 64)
		var maxBytes int64
		if maxMB > 0 {
			maxBytes = maxMB * 1024 * 1024
		}
		_, err := s.ConfigureEnvironmentEdgeShield(r.Context(), u, ConfigureEdgeShieldInput{
			OrgID:                       orgID,
			EnvID:                       envID,
			Enabled:                     r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			RequestsPerSec:              rps,
			Burst:                       burst,
			AllowedCIDRs:                []string{r.FormValue("allowed_cidrs")},
			DeniedCIDRs:                 []string{r.FormValue("denied_cidrs")},
			MaxBodyBytes:                maxBytes,
			BlockSQLiXSS:                r.FormValue("block_sqli_xss") == "true" || r.FormValue("block_sqli_xss") == "on",
			PreserveExistingMaintenance: true,
		})
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, "HTTP Edge Shield policy pushed to customer host(s).", err)
	})

	rt.Get("/api/v1/edge-shield", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "edge_shield.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"policies": s.ListOrgEdgeShieldPolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/edge-shield", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureEdgeShieldInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvironmentEdgeShield(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/l4-routes", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		rec, err := s.UpsertL4StreamRoute(r.Context(), u, UpsertL4StreamRouteInput{
			OrgID:      orgID,
			EnvID:      envID,
			ServerID:   r.FormValue("server_id"),
			Name:       r.FormValue("name"),
			Protocol:   r.FormValue("protocol"),
			ListenAddr: r.FormValue("listen_addr"),
			TargetAddr: r.FormValue("target_addr"),
		})
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, fmt.Sprintf("L4 %s stream bound at %s.", strings.ToUpper(rec.Protocol), rec.BoundAddr), err)
	})

	rt.Post("/l4-routes/:route_id/delete", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		err := s.DeleteL4StreamRoute(r.Context(), u, orgID, router.Param(r, "route_id"))
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", "L4 stream listener removed.", err)
	})

	rt.Get("/api/v1/l4-routes", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "l4_route.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"routes": s.ListOrgL4StreamRoutes(r.Context(), orgID)})
	})

	rt.Post("/api/v1/l4-routes", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in UpsertL4StreamRouteInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.UpsertL4StreamRoute(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	rt.Delete("/api/v1/l4-routes/:route_id", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if err := s.DeleteL4StreamRoute(r.Context(), u, orgID, router.Param(r, "route_id")); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// Audited One-Off Release Tasks (UI + REST)
	rt.Post("/deployments/tasks/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		timeoutSec, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("timeout_sec")))
		rec, err := s.RunOneOffReleaseTask(r.Context(), u, RunReleaseTaskInput{
			OrgID:      orgID,
			EnvID:      envID,
			Command:    r.FormValue("command"),
			Args:       ParseTaskArgsLine(r.FormValue("args")),
			TimeoutSec: timeoutSec,
		})
		msg := fmt.Sprintf("Release task %s completed (%s, exit %d in %d ms).", rec.TaskExecID, rec.Status, rec.ExitCode, rec.DurationMS)
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/release-tasks", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "release_task.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"tasks": s.ListOrgReleaseTasks(r.Context(), orgID)})
	})

	rt.Post("/api/v1/environments/:env_id/tasks", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunReleaseTaskInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		in.EnvID = router.Param(r, "env_id")
		if in.OrgID == "" {
			in.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		rec, err := s.RunOneOffReleaseTask(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	// Synthetic Uptime Probes & Scoped OpenMetrics Scrape Tokens (UI + REST)
	rt.Post("/observability/probes", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		minSt, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("expected_status_min")))
		maxSt, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("expected_status_max")))
		warnDays, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("tls_warn_days")))
		rec, err := s.CreateUptimeProbe(r.Context(), u, CreateUptimeProbeInput{
			OrgID:             orgID,
			EnvID:             r.FormValue("env_id"),
			Name:              r.FormValue("name"),
			Kind:              r.FormValue("kind"),
			Target:            r.FormValue("target"),
			ServerName:        r.FormValue("server_name"),
			ExpectedStatusMin: minSt,
			ExpectedStatusMax: maxSt,
			ExpectSubstring:   r.FormValue("expect_substring"),
			TLSWarnDays:       warnDays,
		})
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", fmt.Sprintf("Synthetic probe %q created (healthy=%v).", rec.Name, rec.LastHealthy), err)
	})

	rt.Post("/observability/probes/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		out, err := s.RunOrgUptimeProbes(r.Context(), u, orgID)
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", fmt.Sprintf("Executed %d synthetic probe(s).", len(out)), err)
	})

	rt.Post("/observability/probes/:probe_id/delete", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		err := s.DeleteUptimeProbe(r.Context(), u, orgID, router.Param(r, "probe_id"))
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", "Synthetic probe removed.", err)
	})

	rt.Post("/observability/metrics-tokens", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		rec, rawTok, err := s.MintMetricsScrapeToken(r.Context(), u, orgID, r.FormValue("name"))
		if err == nil {
			if sess := session.FromContext(r.Context()); sess != nil {
				sess.Set("minted_metrics_token_org", orgID)
				sess.Set("minted_metrics_token_raw", rawTok)
				sess.Set("minted_metrics_token_name", rec.Name)
			}
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", "Scoped OpenMetrics scrape token minted. Copy it now.", err)
	})

	rt.Post("/observability/metrics-tokens/:token_id/revoke", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		err := s.RevokeMetricsScrapeToken(r.Context(), u, orgID, router.Param(r, "token_id"))
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", "OpenMetrics scrape token revoked.", err)
	})

	rt.Get("/api/v1/probes", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "probe.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"probes": s.ListOrgUptimeProbes(r.Context(), orgID)})
	})

	rt.Post("/api/v1/probes", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in CreateUptimeProbeInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.CreateUptimeProbe(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	rt.Post("/api/v1/probes/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		if body.OrgID == "" {
			body.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		out, err := s.RunOrgUptimeProbes(r.Context(), u, body.OrgID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"probes": out})
	})

	rt.Delete("/api/v1/probes/:probe_id", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if err := s.DeleteUptimeProbe(r.Context(), u, orgID, router.Param(r, "probe_id")); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	rt.Post("/api/v1/metrics-tokens", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
			Name  string `json:"name"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		rec, rawTok, err := s.MintMetricsScrapeToken(r.Context(), u, body.OrgID, body.Name)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"token":     rec,
			"raw_token": rawTok,
		})
	})

	rt.Delete("/api/v1/metrics-tokens/:token_id", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if err := s.RevokeMetricsScrapeToken(r.Context(), u, orgID, router.Param(r, "token_id")); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// =========================================================================
	// Wave 5 UI & REST Routes: Enterprise OIDC SSO, Release SBOM/SLSA,
	// Edge Maintenance Curtain, Public Status Pages & Backup Retention Sweeps
	// =========================================================================

	// 1. Enterprise OIDC / OAuth 2.0 SSO & JIT Provisioning
	rt.Post("/organizations/sso", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		_, err := s.ConfigureOrgOIDCSSO(r.Context(), u, UpsertOIDCSSOConfigInput{
			OrgID:               orgID,
			SSOConfigID:         r.FormValue("sso_config_id"),
			Slug:                r.FormValue("slug"),
			DisplayName:         r.FormValue("display_name"),
			IssuerURL:           r.FormValue("issuer_url"),
			ClientID:            r.FormValue("client_id"),
			ClientSecret:        r.FormValue("client_secret"),
			AllowedEmailDomains: []string{r.FormValue("allowed_email_domains")},
			GroupRoleMap:        parseGroupRoleMapText(r.FormValue("group_role_map")),
			DefaultRole:         r.FormValue("default_role"),
			AllowEmailAutoLink:  r.FormValue("allow_email_auto_link") == "true" || r.FormValue("allow_email_auto_link") == "on",
			Enabled:             r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
		})
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Enterprise OIDC SSO configuration saved.", err)
	})

	rt.Post("/organizations/sso/:sso_id/delete", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		if orgID == "" {
			orgID = r.URL.Query().Get("org_id")
		}
		err := s.DeleteOrgOIDCSSOConfig(r.Context(), u, orgID, router.Param(r, "sso_id"))
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", "Enterprise OIDC SSO provider removed.", err)
	})

	rt.Get("/api/v1/sso", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "sso.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"providers": s.ListOrgOIDCSSOConfigs(r.Context(), orgID)})
	})

	rt.Post("/api/v1/sso", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in UpsertOIDCSSOConfigInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureOrgOIDCSSO(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Delete("/api/v1/sso/:sso_id", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if err := s.DeleteOrgOIDCSSOConfig(r.Context(), u, orgID, router.Param(r, "sso_id")); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// 2. Release SBOM & Signed SLSA v1.0 Provenance Policy Gate
	rt.Post("/environments/supply-chain-policy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		reqSigned := r.FormValue("require_signed_sbom") == "true" || r.FormValue("require_signed_sbom") == "on"
		reqZero := r.FormValue("require_zero_third_party") == "true" || r.FormValue("require_zero_third_party") == "on"
		_, err := s.ConfigureEnvSupplyChainPolicy(r.Context(), u, orgID, envID, reqSigned, reqZero)
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, "Environment supply-chain SBOM & SLSA provenance gate updated.", err)
	})

	rt.Post("/api/v1/environments/:env_id/supply-chain-policy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID                    string `json:"org_id"`
			RequireSignedSBOM        bool   `json:"require_signed_sbom"`
			RequireZeroThirdPartyDep bool   `json:"require_zero_third_party"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		env, err := s.ConfigureEnvSupplyChainPolicy(r.Context(), u, body.OrgID, router.Param(r, "env_id"), body.RequireSignedSBOM, body.RequireZeroThirdPartyDep)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, env)
	})

	serveReleaseSBOMDownload := func(w http.ResponseWriter, r *http.Request, u *domain.User) {
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		relID := router.Param(r, "release_id")
		format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
		rec, verdict, err := s.GetReleaseAttestation(r.Context(), u, orgID, relID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		switch format {
		case "cyclonedx", "cdx":
			w.Header().Set("Content-Type", "application/vnd.cyclonedx+json; charset=utf-8")
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", relID+".cyclonedx.json"))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(rec.CycloneDXJSON))
		case "spdx":
			w.Header().Set("Content-Type", "application/spdx+json; charset=utf-8")
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", relID+".spdx.json"))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(rec.SPDXJSON))
		case "dsse", "slsa", "provenance":
			w.Header().Set("Content-Type", "application/vnd.in-toto+json; charset=utf-8")
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", relID+".slsa.dsse.json"))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(rec.DSSEEnvelopeJSON))
		default:
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"attestation": rec,
				"verdict":     verdict,
			})
		}
	}

	rt.Get("/releases/:release_id/sbom", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		serveReleaseSBOMDownload(w, r, u)
	})

	rt.Get("/api/v1/releases/:release_id/attestation", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		serveReleaseSBOMDownload(w, r, u)
	})

	// 3. Edge Maintenance Curtain & Public Status Pages (/status/:org_slug)
	rt.Post("/networking/maintenance", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		retrySec, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("retry_after_sec")))
		enabled := r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on"
		_, err := s.SetEnvironmentMaintenanceMode(r.Context(), u, SetMaintenanceModeInput{
			OrgID:         orgID,
			EnvID:         envID,
			Enabled:       enabled,
			Title:         r.FormValue("title"),
			Message:       r.FormValue("message"),
			RetryAfterSec: retrySec,
			BypassCIDRs:   []string{r.FormValue("bypass_cidrs")},
			StatusURL:     r.FormValue("status_url"),
		})
		msg := "Maintenance curtain disabled; live traffic restored."
		if enabled {
			msg = "Maintenance curtain enabled (HTTP 503 for public traffic; operator CIDRs bypass)."
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Post("/api/v1/maintenance", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in SetMaintenanceModeInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.SetEnvironmentMaintenanceMode(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/observability/status-page", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		_, err := s.ConfigureOrgStatusPage(r.Context(), u, UpsertStatusPageConfigInput{
			OrgID:              orgID,
			Enabled:            r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			Title:              r.FormValue("title"),
			Subtitle:           r.FormValue("subtitle"),
			SupportURL:         r.FormValue("support_url"),
			ShowProbeLatency:   r.FormValue("show_probe_latency") == "true" || r.FormValue("show_probe_latency") == "on",
			CustomAnnouncement: r.FormValue("custom_announcement"),
			IncidentState:      r.FormValue("incident_state"),
		})
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", "Public status page settings saved.", err)
	})

	rt.Get("/api/v1/status-page", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "status_page.read"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, s.GetOrgStatusPageConfig(r.Context(), orgID))
	})

	rt.Post("/api/v1/status-page", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in UpsertStatusPageConfigInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureOrgStatusPage(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Get("/status/:org_slug/summary.json", func(w http.ResponseWriter, r *http.Request) {
		sum, err := s.BuildPublicStatusSummary(r.Context(), router.Param(r, "org_slug"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		_ = rawhttp.JSON(w, http.StatusOK, sum)
	})

	rt.Get("/status/:org_slug", func(w http.ResponseWriter, r *http.Request) {
		sum, err := s.BuildPublicStatusSummary(r.Context(), router.Param(r, "org_slug"))
		if err != nil {
			http.Error(w, "404 Not Found: Public status page not enabled", http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if strings.Contains(r.Header.Get("Accept"), "application/json") && !strings.Contains(r.Header.Get("Accept"), "text/html") {
			_ = rawhttp.JSON(w, http.StatusOK, sum)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = getStatusTmpl().Execute(w, sum)
	})

	// 4. Automated Backup Retention, S3 Pruning & Background Sweeps
	rt.Post("/networking/retention", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		keepLast, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("keep_last_n")))
		maxAge, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_age_days")))
		minHealthy, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("min_healthy_keep")))
		autoHours, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("auto_backup_interval_hours")))
		_, err := s.ConfigureBackupRetentionPolicy(r.Context(), u, ConfigureBackupRetentionPolicyInput{
			OrgID:                   orgID,
			Enabled:                 r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			KeepLastN:               keepLast,
			MaxAgeDays:              maxAge,
			MinHealthyKeep:          minHealthy,
			PruneS3Replicas:         r.FormValue("prune_s3_replicas") == "true" || r.FormValue("prune_s3_replicas") == "on",
			AutoBackupIntervalHours: autoHours,
			AutoRenewTLS:            r.FormValue("auto_renew_tls") == "true" || r.FormValue("auto_renew_tls") == "on",
			AutoProbeSweep:          r.FormValue("auto_probe_sweep") == "true" || r.FormValue("auto_probe_sweep") == "on",
		})
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", "Backup retention & background scheduler policy saved.", err)
	})

	rt.Post("/networking/retention/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		forceSnap := r.FormValue("force_auto_backup") == "true" || r.FormValue("force_auto_backup") == "on"
		rep, err := s.RunOrgRetentionAndMaintenanceSweep(r.Context(), u, orgID, forceSnap)
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", "Retention sweep completed ("+rep.Summary+").", err)
	})

	rt.Get("/api/v1/retention", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "retention.read"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, s.GetBackupRetentionPolicy(r.Context(), orgID))
	})

	rt.Post("/api/v1/retention", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureBackupRetentionPolicyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureBackupRetentionPolicy(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/retention/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID           string `json:"org_id"`
			ForceAutoBackup bool   `json:"force_auto_backup"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		rep, err := s.RunOrgRetentionAndMaintenanceSweep(r.Context(), u, body.OrgID, body.ForceAutoBackup)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	// =========================================================================
	// Wave 6 UI & REST Routes: Progressive Canary SLO Gates, Scheduled Vault
	// Secret Rotation, Edge Microcaching & Purge, and Audit Chain Compliance Packs
	// =========================================================================

	// 1. Automated Progressive Canary Analysis & Auto-Rollback
	rt.Post("/deployments/canary-policy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		minSamples, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("min_sample_count")))
		maxErrPct, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("max_error_pct")), 64)
		maxP95, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("max_p95_latency_ms")), 64)
		rec, err := s.ConfigureEnvironmentCanaryPolicy(r.Context(), u, ConfigureCanaryPolicyInput{
			OrgID:           orgID,
			EnvID:           envID,
			Enabled:         r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			StepsCSV:        r.FormValue("steps_csv"),
			MinSampleCount:  minSamples,
			MaxErrorRate:    maxErrPct / 100.0,
			MaxP95LatencyMS: maxP95,
			AutoRollback:    r.FormValue("auto_rollback") == "true" || r.FormValue("auto_rollback") == "on",
		})
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID,
			fmt.Sprintf("Progressive canary SLO policy saved (steps=%v, max error %.1f%%, p95 %.0f ms).", rec.Steps, rec.MaxErrorRate*100, rec.MaxP95LatencyMS), err)
	})

	rt.Post("/deployments/canary-evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		res, err := s.EvaluateEnvironmentCanary(r.Context(), u, EvaluateCanaryInput{
			OrgID: orgID,
			EnvID: envID,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Canary SLO gate %s (%d%% -> %d%%): %s", res.ExecutedAction, res.Decision.CurrentWeightPct, res.Decision.NextWeightPct, res.Decision.Reason)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/canary-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "canary_policy.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"policies": s.ListOrgCanaryPolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/canary-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureCanaryPolicyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvironmentCanaryPolicy(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/environments/:env_id/canary/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in EvaluateCanaryInput
		_ = json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in)
		in.EnvID = router.Param(r, "env_id")
		if in.OrgID == "" {
			in.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		res, err := s.EvaluateEnvironmentCanary(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	// 2. Scheduled Vault Secret Rotation & Zero-Downtime Reload
	rt.Post("/secrets/rotation-policy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		intervalDays, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("interval_days")))
		graceMin, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("grace_minutes")))
		lenBytes, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("length_bytes")))
		rec, err := s.ConfigureSecretRotationPolicy(r.Context(), u, ConfigureSecretRotationInput{
			OrgID:          orgID,
			EnvID:          envID,
			Key:            r.FormValue("key"),
			Enabled:        r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			IntervalDays:   intervalDays,
			GraceMinutes:   graceMin,
			Prefix:         r.FormValue("prefix"),
			LengthBytes:    lenBytes,
			AutoRestartEnv: r.FormValue("auto_restart_env") == "true" || r.FormValue("auto_restart_env") == "on",
		})
		s.redirectWithSafeFlash(w, r, "/profiles", orgID, envID,
			fmt.Sprintf("Rotation policy saved for %s (every %dd, %dm dual-version grace).", rec.Key, rec.IntervalDays, rec.GraceMinutes), err)
	})

	rt.Post("/secrets/rotate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		graceMin, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("grace_minutes")))
		lenBytes, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("length_bytes")))
		restart := r.FormValue("restart_env") == "true" || r.FormValue("restart_env") == "on"
		res, err := s.RotateEnvironmentSecretWithGrace(r.Context(), u, RotateSecretInput{
			OrgID:        orgID,
			EnvID:        envID,
			Key:          r.FormValue("key"),
			GraceMinutes: graceMin,
			Prefix:       r.FormValue("prefix"),
			LengthBytes:  lenBytes,
			RestartEnv:   &restart,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Secret %s rotated to v%d (dual-version grace=%v, zero-downtime reload=%v).",
				res.Secret.Key, res.Rotation.Version, res.Rotation.DualActive, res.Restarted)
		}
		s.redirectWithSafeFlash(w, r, "/profiles", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/secrets/rotation-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "secret.rotation_list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"policies": s.ListOrgSecretRotationPolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/secrets/rotation-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureSecretRotationInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureSecretRotationPolicy(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/secrets/rotate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RotateSecretInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		res, err := s.RotateEnvironmentSecretWithGrace(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	// 3. Edge Microcaching, Origin Shield & Instant Release Purge
	rt.Post("/networking/edge-cache", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		freshTTL, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("fresh_ttl_sec")))
		swrSec, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("stale_while_revalidate_sec")))
		sieSec, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("stale_if_error_sec")))
		rec, err := s.ConfigureEnvironmentEdgeCache(r.Context(), u, ConfigureEdgeCacheInput{
			OrgID:                   orgID,
			EnvID:                   envID,
			Enabled:                 r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			FreshTTLSec:             freshTTL,
			StaleWhileRevalidateSec: swrSec,
			StaleIfErrorSec:         sieSec,
			PathPrefixes:            []string{r.FormValue("path_prefixes")},
			PurgeOnCutover:          r.FormValue("purge_on_cutover") == "true" || r.FormValue("purge_on_cutover") == "on",
		})
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID,
			fmt.Sprintf("Edge microcache saved (enabled=%v, TTL=%ds, SWR=%ds, stale-if-error=%ds).",
				rec.Enabled, rec.FreshTTLSec, rec.StaleWhileRevalidateSec, rec.StaleIfErrorSec), err)
	})

	rt.Post("/networking/edge-cache/purge", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		evicted, err := s.PurgeEnvironmentEdgeCache(r.Context(), u, orgID, envID, r.FormValue("path_prefix"))
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID,
			fmt.Sprintf("Purged %d cached HTTP edge response(s).", evicted), err)
	})

	rt.Get("/api/v1/edge-cache", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "edge_cache.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"policies": s.ListOrgEdgeCachePolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/edge-cache", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureEdgeCacheInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvironmentEdgeCache(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/edge-cache/purge", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID      string `json:"org_id"`
			EnvID      string `json:"env_id"`
			PathPrefix string `json:"path_prefix,omitempty"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		evicted, err := s.PurgeEnvironmentEdgeCache(r.Context(), u, body.OrgID, body.EnvID, body.PathPrefix)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "evicted_count": evicted})
	})

	// 4. Tamper-Evident Audit Hash Chain & Signed Compliance Evidence Packs
	rt.Post("/observability/audit-chain/checkpoint", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		cp, err := s.SignOrgAuditCheckpoint(r.Context(), u, orgID)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Signed Ed25519 RFC 9162 Merkle audit checkpoint %s through seq #%d.", cp.CheckpointID, cp.ThroughSeq)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/observability/compliance-pack", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		pack, err := s.ExportSignedComplianceEvidencePack(r.Context(), u, orgID)
		if err != nil {
			s.redirectWithSafeFlash(w, r, "/observability", orgID, "", "", err)
			return
		}
		raw, _ := json.MarshalIndent(pack, "", "  ")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"rawxforge-compliance-%s.json\"", pack.OrgSlug))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	})

	rt.Get("/api/v1/audit-chain/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "audit_chain.verify"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, s.VerifyOrgAuditChain(r.Context(), orgID))
	})

	rt.Post("/api/v1/audit-chain/checkpoint", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		if body.OrgID == "" {
			body.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		cp, err := s.SignOrgAuditCheckpoint(r.Context(), u, body.OrgID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, cp)
	})

	rt.Get("/api/v1/compliance/export", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		pack, err := s.ExportSignedComplianceEvidencePack(r.Context(), u, orgID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, pack)
	})

	// =========================================================================
	// Wave 7 UI & REST Routes: Deterministic Feature Flags, Change-Freeze &
	// 4-Eyes Guardrails, Zero-Drop Host Drain, and TSDB EWMA/MAD Anomalies
	// =========================================================================

	// 1. Deterministic Feature Flags, Rollouts & Instant Kill-Switches
	rt.Post("/projects/feature-flags", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		pct, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("rollout_pct")))
		rec, err := s.UpsertEnvironmentFeatureFlag(r.Context(), u, UpsertFeatureFlagInput{
			OrgID:              orgID,
			EnvID:              envID,
			Key:                r.FormValue("key"),
			Description:        r.FormValue("description"),
			Enabled:            r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			KillSwitch:         r.FormValue("kill_switch") == "true" || r.FormValue("kill_switch") == "on",
			RolloutPct:         pct,
			TargetingAttribute: r.FormValue("targeting_attribute"),
			TargetingValues:    []string{r.FormValue("targeting_values")},
			ServeVariant:       r.FormValue("serve_variant"),
			DefaultVariant:     r.FormValue("default_variant"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Feature flag %s saved (rev #%d, rollout %d%%, kill_switch=%v).", rec.Key, rec.Revision, rec.RolloutPct, rec.KillSwitch)
		}
		s.redirectWithSafeFlash(w, r, "/projects", orgID, envID, msg, err)
	})

	rt.Post("/projects/feature-flags/:flag_id/kill-switch", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		kill := r.FormValue("kill_switch") == "true" || r.FormValue("kill_switch") == "on"
		rec, err := s.ToggleFeatureFlagKillSwitch(r.Context(), u, orgID, router.Param(r, "flag_id"), kill, nil)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Feature flag %s kill-switch set to %v (rev #%d).", rec.Key, rec.KillSwitch, rec.Revision)
		}
		s.redirectWithSafeFlash(w, r, "/projects", orgID, rec.EnvID, msg, err)
	})

	rt.Get("/api/v1/feature-flags", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "feature_flag.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"flags": s.ListOrgFeatureFlags(r.Context(), orgID)})
	})

	rt.Post("/api/v1/feature-flags", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in UpsertFeatureFlagInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.UpsertEnvironmentFeatureFlag(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/feature-flags/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in EvaluateFeatureFlagsInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		evals, err := s.EvaluateEnvironmentFeatureFlags(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"evaluations": evals})
	})

	// 2. Production Change-Freeze Windows & Two-Person (4-Eyes) Approvals
	rt.Post("/deployments/guardrail-policy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		startH, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("freeze_start_hour_utc")))
		endH, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("freeze_end_hour_utc")))
		reqApp, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("required_approvals")))
		ttlMin, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("approval_ttl_minutes")))
		rec, err := s.ConfigureEnvironmentGuardrailPolicy(r.Context(), u, ConfigureGuardrailPolicyInput{
			OrgID:               orgID,
			EnvID:               envID,
			Enabled:             r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			FreezeActive:        r.FormValue("freeze_active") == "true" || r.FormValue("freeze_active") == "on",
			FreezeReason:        r.FormValue("freeze_reason"),
			FreezeDays:          []string{r.FormValue("freeze_days")},
			FreezeStartHourUTC:  startH,
			FreezeEndHourUTC:    endH,
			AllowBreakGlass:     r.FormValue("allow_break_glass") == "true" || r.FormValue("allow_break_glass") == "on",
			RequirePeerApproval: r.FormValue("require_peer_approval") == "true" || r.FormValue("require_peer_approval") == "on",
			RequiredApprovals:   reqApp,
			ApprovalTTLMinutes:  ttlMin,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Guardrail policy saved (freeze=%v, 4-eyes=%v, quorum=%d).", rec.FreezeActive, rec.RequirePeerApproval, rec.RequiredApprovals)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Post("/deployments/approvals/:approval_id/decide", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		rec, err := s.DecideApprovalRequest(r.Context(), u, DecideApprovalRequestInput{
			OrgID:      orgID,
			ApprovalID: router.Param(r, "approval_id"),
			Decision:   r.FormValue("decision"),
			Reason:     r.FormValue("reason"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Approval request %s updated (%s).", rec.ApprovalID, rec.Status)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, rec.EnvID, msg, err)
	})

	rt.Get("/api/v1/guardrail-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "guardrail.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"policies": s.ListOrgGuardrailPolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/guardrail-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureGuardrailPolicyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvironmentGuardrailPolicy(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Get("/api/v1/approvals", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "guardrail.approval_list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"approvals": s.ListOrgApprovalRequests(r.Context(), orgID)})
	})

	rt.Post("/api/v1/approvals/:approval_id/decide", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in DecideApprovalRequestInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		in.ApprovalID = router.Param(r, "approval_id")
		if in.OrgID == "" {
			in.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		rec, err := s.DecideApprovalRequest(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// 3. Zero-Drop Host Cordoning & Drain Evacuation
	rt.Post("/servers/:server_id/drain", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		cordoned := r.FormValue("cordoned") == "true" || r.FormValue("cordoned") == "on"
		waitMS, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("wait_drain_ms")))
		res, err := s.SetServerDrainMode(r.Context(), u, orgID, router.Param(r, "server_id"), cordoned, r.FormValue("reason"), waitMS)
		msg := ""
		if err == nil {
			if cordoned {
				msg = fmt.Sprintf("Host %s cordoned & drained (in-flight=%d, failover=%v).", res.Server.Name, res.ActiveInFlight, res.FailoverSwitchedEnvs)
			} else {
				msg = fmt.Sprintf("Host %s uncordoned and restored to active pool traffic.", res.Server.Name)
			}
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Post("/api/v1/servers/:server_id/drain", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID       string `json:"org_id"`
			Cordoned    bool   `json:"cordoned"`
			Reason      string `json:"reason,omitempty"`
			WaitDrainMS int    `json:"wait_drain_ms,omitempty"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		if body.OrgID == "" {
			body.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		res, err := s.SetServerDrainMode(r.Context(), u, body.OrgID, router.Param(r, "server_id"), body.Cordoned, body.Reason, body.WaitDrainMS)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	// 4. Time-Series Telemetry Rollups & Streaming EWMA/MAD Anomaly Scan
	rt.Post("/observability/anomalies/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		zWarn, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("z_warn")), 64)
		zCrit, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("z_crit")), 64)
		rep, err := s.ScanOrgTelemetryAnomalies(r.Context(), u, orgID, zWarn, zCrit)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Scanned %d Gorilla TSDB series; detected %d anomaly alert(s).", rep.SeriesScanned, len(rep.DetectedAlerts))
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Post("/api/v1/telemetry/samples", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RecordTelemetrySampleInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		if err := s.RecordTelemetrySample(r.Context(), u, in); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"ok": true})
	})

	rt.Post("/api/v1/telemetry/anomalies/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string  `json:"org_id"`
			ZWarn float64 `json:"z_warn,omitempty"`
			ZCrit float64 `json:"z_crit,omitempty"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		if body.OrgID == "" {
			body.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		rep, err := s.ScanOrgTelemetryAnomalies(r.Context(), u, body.OrgID, body.ZWarn, body.ZCrit)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Get("/api/v1/telemetry/anomalies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "telemetry.anomalies_list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"anomalies": s.ListOrgTelemetryAnomalies(r.Context(), orgID)})
	})

	// =========================================================================
	// Wave 8 UI & REST Routes: Shadow Mirroring, Leased Cron, SPIFFE mTLS, FinOps
	// =========================================================================
	rt.Post("/deployments/shadow-mirror", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := defaultStr(r.FormValue("org_id"), r.URL.Query().Get("org_id"))
		envID := r.FormValue("env_id")
		samplePct, _ := strconv.Atoi(r.FormValue("sample_pct"))
		warnMS, _ := strconv.ParseFloat(r.FormValue("latency_delta_warn_ms"), 64)
		rec, err := s.ConfigureEnvShadowMirror(r.Context(), u, ConfigureShadowMirrorInput{
			OrgID:              orgID,
			EnvID:              envID,
			Enabled:            r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			ShadowReleaseID:    r.FormValue("shadow_release_id"),
			TargetURL:          r.FormValue("target_url"),
			SamplePct:          samplePct,
			SafeMethodsOnly:    r.FormValue("safe_methods_only") == "true" || r.FormValue("safe_methods_only") == "on",
			RedactCredentials:  r.FormValue("redact_credentials") == "true" || r.FormValue("redact_credentials") == "on",
			LatencyDeltaWarnMS: warnMS,
		})
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID,
			fmt.Sprintf("Saved dark-traffic shadow mirror (%d%% sample · target %s).", rec.SamplePct, defaultStr(rec.ShadowReleaseID, rec.TargetURL)), err)
	})

	rt.Post("/deployments/cron-jobs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := defaultStr(r.FormValue("org_id"), r.URL.Query().Get("org_id"))
		envID := r.FormValue("env_id")
		timeoutSec, _ := strconv.Atoi(r.FormValue("timeout_sec"))
		rec, err := s.UpsertWorkloadCronJob(r.Context(), u, UpsertWorkloadCronJobInput{
			OrgID:      orgID,
			EnvID:      envID,
			Name:       r.FormValue("name"),
			Expression: r.FormValue("expression"),
			TimeZone:   r.FormValue("time_zone"),
			Command:    r.FormValue("command"),
			Args:       ParseTaskArgsLine(r.FormValue("args")),
			TimeoutSec: timeoutSec,
			Enabled:    r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
		})
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID,
			fmt.Sprintf("Saved leased workload cron job %s (%s %s).", rec.Name, rec.Expression, rec.TimeZone), err)
	})

	rt.Post("/deployments/cron-jobs/:id/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := defaultStr(r.FormValue("org_id"), r.URL.Query().Get("org_id"))
		jobID := router.Param(r, "id")
		rec, err := s.TriggerWorkloadCronJob(r.Context(), u, orgID, jobID, time.Now().UTC())
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, rec.EnvID,
			fmt.Sprintf("Executed cron job %s on %s (fence #%d · %s).", rec.Name, rec.LastHostName, rec.LastFencingToken, rec.LastStatus), err)
	})

	rt.Post("/deployments/cron-jobs/:id/delete", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := defaultStr(r.FormValue("org_id"), r.URL.Query().Get("org_id"))
		jobID := router.Param(r, "id")
		err := s.DeleteWorkloadCronJob(r.Context(), u, orgID, jobID)
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, "", "Removed workload cron job.", err)
	})

	rt.Post("/networking/mesh-identities", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := defaultStr(r.FormValue("org_id"), r.URL.Query().Get("org_id"))
		envID := r.FormValue("env_id")
		ttlHours, _ := strconv.Atoi(r.FormValue("ttl_hours"))
		rec, err := s.IssueOrRotateEnvMeshIdentity(r.Context(), u, IssueMeshIdentityInput{
			OrgID:    orgID,
			EnvID:    envID,
			TTLHours: ttlHours,
		})
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID,
			fmt.Sprintf("Provisioned SPIFFE SVID %s (rotation #%d · mTLS verified=%v).", rec.SPIFFEID, rec.RotationCount, rec.HostVerifiedmTLS), err)
	})

	rt.Post("/billing/finops-budget", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := defaultStr(r.FormValue("org_id"), r.URL.Query().Get("org_id"))
		budgetUSD, _ := strconv.ParseFloat(r.FormValue("monthly_budget_usd"), 64)
		threshPct, _ := strconv.Atoi(r.FormValue("alert_threshold_pct"))
		compMinor, _ := strconv.ParseInt(r.FormValue("compute_hour_minor"), 10, 64)
		memMinor, _ := strconv.ParseInt(r.FormValue("memory_gib_hour_minor"), 10, 64)
		egressMinor, _ := strconv.ParseInt(r.FormValue("egress_gib_minor"), 10, 64)
		storageMinor, _ := strconv.ParseInt(r.FormValue("backup_storage_gib_minor"), 10, 64)
		rec, rep, err := s.ConfigureOrgFinOpsBudget(r.Context(), u, ConfigureFinOpsBudgetInput{
			OrgID:                 orgID,
			Currency:              "USD",
			MonthlyBudgetMinor:    int64(budgetUSD*100.0 + 0.5),
			AlertThresholdPct:     threshPct,
			ComputeHourMinor:      compMinor,
			MemoryGiBHourMinor:    memMinor,
			EgressGiBMinor:        egressMinor,
			BackupStorageGiBMinor: storageMinor,
		})
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "",
			fmt.Sprintf("Saved FinOps monthly budget ($%.2f · alert at %d%% · status: %s).", float64(rec.MonthlyBudgetMinor)/100.0, rec.AlertThresholdPct, rep.BurnStatus), err)
	})

	rt.Get("/api/v1/shadow-mirrors", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "shadow_mirror.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"shadow_mirrors": s.ListOrgShadowMirrors(r.Context(), orgID)})
	})

	rt.Post("/api/v1/shadow-mirrors", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureShadowMirrorInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvShadowMirror(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Get("/api/v1/cron-jobs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "cron_job.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"cron_jobs": s.ListOrgWorkloadCronJobs(r.Context(), orgID)})
	})

	rt.Post("/api/v1/cron-jobs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in UpsertWorkloadCronJobInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.UpsertWorkloadCronJob(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	rt.Post("/api/v1/cron-jobs/:id/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&body)
		if body.OrgID == "" {
			body.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		rec, err := s.TriggerWorkloadCronJob(r.Context(), u, body.OrgID, router.Param(r, "id"), time.Now().UTC())
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Delete("/api/v1/cron-jobs/:id", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if err := s.DeleteWorkloadCronJob(r.Context(), u, orgID, router.Param(r, "id")); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	rt.Get("/api/v1/mesh-identities", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "mesh_identity.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"mesh_identities": s.ListOrgMeshIdentities(r.Context(), orgID)})
	})

	rt.Post("/api/v1/mesh-identities", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in IssueMeshIdentityInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.IssueOrRotateEnvMeshIdentity(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Get("/api/v1/finops/report", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		rep, err := s.EvaluateOrgFinOpsShowback(r.Context(), u, orgID, false)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"budget": s.GetOrgFinOpsBudget(r.Context(), orgID),
			"report": rep,
		})
	})

	rt.Post("/api/v1/finops/budget", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureFinOpsBudgetInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, rep, err := s.ConfigureOrgFinOpsBudget(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"budget": rec, "report": rep})
	})

	// =========================================================================
	// Wave 9 UI & REST Routes: Edge OWASP-Core WAF, Adaptive Resilience Guards,
	// Fenced Pre-Cutover Schema Migrations, and Ephemeral JIT Access Leases
	// =========================================================================

	splitCSV := func(raw string) []string {
		var out []string
		for _, p := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(p); t != "" {
				out = append(out, t)
			}
		}
		return out
	}

	rt.Post("/networking/edge-waf", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		thresh, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("paranoia_score_threshold")))
		excl := append([]string{}, r.Form["excluded_categories"]...)
		if csv := strings.TrimSpace(r.FormValue("excluded_categories_csv")); csv != "" {
			excl = append(excl, splitCSV(csv)...)
		}
		rec, err := s.ConfigureEnvEdgeWAF(r.Context(), u, ConfigureEdgeWAFInput{
			OrgID:                  orgID,
			EnvID:                  envID,
			Enabled:                r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			Mode:                   r.FormValue("mode"),
			ParanoiaScoreThreshold: thresh,
			BlockCloudMetadataSSRF: r.FormValue("block_cloud_metadata_ssrf") == "true" || r.FormValue("block_cloud_metadata_ssrf") == "on",
			ExcludedCategories:     excl,
			AllowlistIPs:           splitCSV(r.FormValue("allowlist_ips")),
			BypassPathPrefixes:     splitCSV(r.FormValue("bypass_path_prefixes")),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Edge OWASP WAF policy saved (mode=%s, score_threshold=%d, enabled=%t).", rec.Mode, rec.ParanoiaScoreThreshold, rec.Enabled)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/waf-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "edge_waf.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"waf_policies": s.ListOrgEdgeWAFPolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/waf-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureEdgeWAFInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvEdgeWAF(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/networking/resilience-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		maxInFlight, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_in_flight")))
		maxWaiters, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_waiters")))
		consecFail, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("consecutive_failures")))
		cooldownMS, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("open_cooldown_ms")))
		outlier5xx, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("outlier_consecutive_5xx")))
		retryAfter, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("retry_after_seconds")))
		rec, err := s.ConfigureEnvResiliencePolicy(r.Context(), u, ConfigureResiliencePolicyInput{
			OrgID:                 orgID,
			EnvID:                 envID,
			Enabled:               r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			MaxInFlight:           maxInFlight,
			MaxWaiters:            maxWaiters,
			ConsecutiveFailures:   consecFail,
			OpenCooldownMS:        cooldownMS,
			OutlierConsecutive5xx: outlier5xx,
			RetryAfterSeconds:     retryAfter,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Edge Resilience Guard configured (bulkhead=%d, trip=%d 5xx, state=%s).", rec.MaxInFlight, rec.ConsecutiveFailures, rec.BreakerState)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/resilience-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "resilience.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"resilience_policies": s.ListOrgResiliencePolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/resilience-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureResiliencePolicyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvResiliencePolicy(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/deployments/schema-migrations", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		var args []string
		if rawArgs := strings.TrimSpace(r.FormValue("args")); rawArgs != "" {
			args = strings.Fields(rawArgs)
		}
		rec, _, err := s.RegisterOrRunSchemaMigration(r.Context(), u, RegisterSchemaMigrationInput{
			OrgID:            orgID,
			EnvID:            envID,
			Version:          r.FormValue("version"),
			Name:             r.FormValue("name"),
			UpSQL:            r.FormValue("up_sql"),
			DownSQL:          r.FormValue("down_sql"),
			AllowDestructive: r.FormValue("allow_destructive") == "true" || r.FormValue("allow_destructive") == "on",
			Command:          r.FormValue("command"),
			Args:             args,
			ExecuteNow:       r.FormValue("execute_now") == "true" || r.FormValue("execute_now") == "on",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Schema migration %s (%s) recorded (%s).", rec.Version, rec.Name, rec.State)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Post("/deployments/schema-migrations/:id/execute", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		rec, err := s.ExecuteSchemaMigration(r.Context(), u, orgID, router.Param(r, "id"))
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Applied schema migration %s on %s (fence #%d).", rec.Version, rec.ExecutedHost, rec.FencingToken)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, rec.EnvID, msg, err)
	})

	rt.Get("/api/v1/schema-migrations", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "schema_migration.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"schema_migrations": s.ListOrgSchemaMigrations(r.Context(), orgID)})
	})

	rt.Post("/api/v1/schema-migrations", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RegisterSchemaMigrationInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, gate, err := s.RegisterOrRunSchemaMigration(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"migration": rec, "gate": gate})
	})

	rt.Post("/api/v1/schema-migrations/:id/execute", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&body)
		if body.OrgID == "" {
			body.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		rec, err := s.ExecuteSchemaMigration(r.Context(), u, body.OrgID, router.Param(r, "id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/organizations/jit-grants", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		ttlMin, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("ttl_minutes")))
		rec, err := s.RequestJITAccessGrant(r.Context(), u, RequestJITGrantInput{
			OrgID:         orgID,
			EnvironmentID: r.FormValue("environment_id"),
			ElevatedRole:  r.FormValue("elevated_role"),
			TicketRef:     r.FormValue("ticket_ref"),
			Justification: r.FormValue("justification"),
			TTLMinutes:    ttlMin,
			BreakGlass:    r.FormValue("break_glass") == "true" || r.FormValue("break_glass") == "on",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("JIT %s lease %s (%d min · status: %s).", rec.ElevatedRole, rec.GrantID, rec.TTLMinutes, rec.Status)
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Post("/organizations/jit-grants/:id/approve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		rec, err := s.ApproveJITAccessGrant(r.Context(), u, orgID, router.Param(r, "id"))
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Approved JIT %s lease for %s (%d min).", rec.ElevatedRole, rec.SubjectEmail, rec.TTLMinutes)
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Post("/organizations/jit-grants/:id/revoke", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		rec, err := s.RevokeJITAccessGrant(r.Context(), u, orgID, router.Param(r, "id"))
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Revoked JIT lease %s (%s).", rec.GrantID, rec.SubjectEmail)
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Get("/api/v1/jit-grants", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "jit_access.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"jit_grants": s.ListOrgJITGrants(r.Context(), orgID)})
	})

	rt.Post("/api/v1/jit-grants", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RequestJITGrantInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RequestJITAccessGrant(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		// Mask raw HMAC token in API JSON response as well (fingerprint only)
		rec.SignedToken = ""
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	rt.Post("/api/v1/jit-grants/:id/approve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&body)
		if body.OrgID == "" {
			body.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		rec, err := s.ApproveJITAccessGrant(r.Context(), u, body.OrgID, router.Param(r, "id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		rec.SignedToken = ""
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/jit-grants/:id/revoke", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&body)
		if body.OrgID == "" {
			body.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		rec, err := s.RevokeJITAccessGrant(r.Context(), u, body.OrgID, router.Param(r, "id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// Wave 10 UI & REST Routes: W3C Trace Waterfalls, Fuel-Metered Wasm Plugins,
	// Desired-State Drift Reconciliation, and Hybrid Post-Quantum Attestations
	// =========================================================================

	rt.Post("/observability/trace-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		rate, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("sample_rate_pct")))
		slowMS, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("slow_threshold_ms")), 64)
		rec, err := s.ConfigureEnvTracePolicy(r.Context(), u, ConfigureTracePolicyInput{
			OrgID:              orgID,
			EnvID:              envID,
			Enabled:            r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			SampleRatePct:      rate,
			AlwaysSampleErrors: r.FormValue("always_sample_errors") == "true" || r.FormValue("always_sample_errors") == "on",
			SlowThresholdMS:    slowMS,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("W3C distributed tracing configured (sample %d%% · slow tail %.0fms).", rec.SampleRatePct, rec.SlowThresholdMS)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/trace-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "trace_policy.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"trace_policies": s.ListOrgTracePolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/trace-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureTracePolicyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvTracePolicy(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/networking/wasm-plugins", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		fuel, _ := strconv.ParseUint(strings.TrimSpace(r.FormValue("max_fuel")), 10, 64)
		pages, _ := strconv.ParseUint(strings.TrimSpace(r.FormValue("max_memory_pages")), 10, 32)
		respHeaders := make(map[string]string)
		if hk := strings.TrimSpace(r.FormValue("response_header_name")); hk != "" {
			respHeaders[hk] = strings.TrimSpace(r.FormValue("response_header_value"))
		}
		rec, err := s.DeployEnvWasmPlugin(r.Context(), u, DeployEdgeWasmPluginInput{
			OrgID:            orgID,
			EnvID:            envID,
			Enabled:          r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			PluginName:       r.FormValue("plugin_name"),
			Preset:           r.FormValue("preset"),
			WasmBase64:       r.FormValue("wasm_base64"),
			MaxFuel:          fuel,
			MaxMemoryPages:   uint32(pages),
			FailOpen:         r.FormValue("fail_open") == "true" || r.FormValue("fail_open") == "on",
			GateHeaderName:   r.FormValue("gate_header_name"),
			GateHeaderValue:  r.FormValue("gate_header_value"),
			ResponseHeaders:  respHeaders,
			RedirectLocation: r.FormValue("redirect_location"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Deployed fuel-metered Wasm plugin %s (sha256 %s · %d fuel).", rec.PluginName, shortSHA(rec.ModuleSHA256), rec.MaxFuel)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/wasm-plugins", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "wasm_plugin.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"wasm_plugins": s.ListOrgWasmPlugins(r.Context(), orgID)})
	})

	rt.Post("/api/v1/wasm-plugins", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in DeployEdgeWasmPluginInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 512*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.DeployEnvWasmPlugin(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	rt.Post("/servers/drift-reconcile", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		selfHeal := r.FormValue("self_heal") == "true" || r.FormValue("self_heal") == "on"
		rec, err := s.RunOrgDriftReconciliation(r.Context(), u, orgID, selfHeal)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Drift %s completed: %d checked, %d drifted, %d healed (%s).", rec.Mode, rec.CheckedResources, rec.DriftedCount, rec.HealedCount, rec.Status)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/drift-runs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "reconcile.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"drift_runs": s.ListOrgDriftRuns(r.Context(), orgID)})
	})

	rt.Post("/api/v1/drift-runs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID    string `json:"org_id"`
			SelfHeal bool   `json:"self_heal"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgDriftReconciliation(r.Context(), u, body.OrgID, body.SelfHeal)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/deployments/pqc-attest", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		relID := r.FormValue("release_id")
		rotateKey := r.FormValue("rotate_key") == "true" || r.FormValue("rotate_key") == "on"
		rec, err := s.AttestReleaseHybridPQC(r.Context(), u, orgID, relID, rotateKey)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Dual-signed release %s with Ed25519 + %s (host verified=%t).", rec.ReleaseID, rec.Level, rec.HostVerifiedPQC)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, rec.EnvID, msg, err)
	})

	rt.Get("/api/v1/pqc-attestations", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "pqc.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"pqc_attestations": s.ListOrgPQCAttestations(r.Context(), orgID)})
	})

	rt.Post("/api/v1/pqc-attestations", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID     string `json:"org_id"`
			ReleaseID string `json:"release_id"`
			RotateKey bool   `json:"rotate_key"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.AttestReleaseHybridPQC(r.Context(), u, body.OrgID, body.ReleaseID, body.RotateKey)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	// =========================================================================
	// Wave 11 Pillar 1: Raft Consensus Multi-Node Control-Plane HA & Leader Election
	// =========================================================================

	rt.Post("/servers/raft-clusters", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		rec, err := s.BootstrapOrUpdateRaftCluster(r.Context(), u, ConfigureRaftClusterInput{
			OrgID:         orgID,
			Name:          r.FormValue("name"),
			VoterSpecsCSV: r.FormValue("voter_specs_csv"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Configured %d-voter Raft HA quorum %q (leader=%s, term=%d).", len(rec.VoterIDs), rec.Name, rec.LeaderID, rec.Term)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Post("/servers/raft-clusters/action", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		rec, fence, err := s.ExecuteRaftClusterAction(r.Context(), u, orgID, RaftClusterActionInput{
			Action:       r.FormValue("action"),
			TargetNodeID: r.FormValue("target_node_id"),
			Resource:     r.FormValue("resource"),
			Summary:      r.FormValue("summary"),
		})
		msg := ""
		if err == nil {
			if fence > 0 {
				msg = fmt.Sprintf("Committed fenced Raft operation (fence #%d, leader=%s, commit=%d).", fence, rec.LeaderID, rec.CommitIndex)
			} else {
				msg = fmt.Sprintf("Executed Raft cluster action %s (leader=%s, term=%d, healthy=%d/%d).", r.FormValue("action"), rec.LeaderID, rec.Term, rec.HealthyVoters, len(rec.VoterIDs))
			}
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/raft-clusters", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "raft_cluster.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"raft_clusters": s.ListOrgRaftClusters(r.Context(), orgID)})
	})

	rt.Post("/api/v1/raft-clusters", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureRaftClusterInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.BootstrapOrUpdateRaftCluster(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	rt.Post("/api/v1/raft-clusters/action", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
			RaftClusterActionInput
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, fence, err := s.ExecuteRaftClusterAction(r.Context(), u, body.OrgID, body.RaftClusterActionInput)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"cluster": rec, "fencing_token": fence})
	})

	// =========================================================================
	// Wave 11 Pillar 2: Deterministic Chaos Fault-Injection & Latency GameDays
	// =========================================================================

	rt.Post("/deployments/chaos-gamedays", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		seed, _ := strconv.ParseUint(strings.TrimSpace(r.FormValue("seed")), 10, 64)
		prob, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("probability")), 64)
		latMS, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("latency_ms")), 10, 64)
		jitMS, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("jitter_ms")), 10, 64)
		httpSt, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("http_status")))
		durSec, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("duration_seconds")))
		maxFaults, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("max_injected_faults")), 10, 64)
		rec, err := s.StartEnvChaosGameDay(r.Context(), u, StartChaosGameDayInput{
			OrgID:             orgID,
			EnvID:             envID,
			Name:              r.FormValue("name"),
			Seed:              seed,
			FaultType:         r.FormValue("fault_type"),
			RoutePattern:      r.FormValue("route_pattern"),
			Probability:       prob,
			LatencyMS:         latMS,
			JitterMS:          jitMS,
			HTTPStatus:        httpSt,
			DurationSeconds:   durSec,
			MaxInjectedFaults: maxFaults,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Started Chaos GameDay %q (%s, seed=%d, safety-cap=%d).", rec.Name, rec.FaultType, rec.Seed, rec.MaxInjectedFaults)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Post("/deployments/chaos-gamedays/:id/abort", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		rec, err := s.AbortEnvChaosGameDay(r.Context(), u, orgID, router.Param(r, "id"))
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Aborted Chaos GameDay %q via kill-switch.", rec.Name)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, rec.EnvID, msg, err)
	})

	rt.Get("/api/v1/chaos-gamedays", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "chaos_gameday.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"chaos_gamedays": s.ListOrgChaosGameDays(r.Context(), orgID)})
	})

	rt.Post("/api/v1/chaos-gamedays", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in StartChaosGameDayInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.StartEnvChaosGameDay(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	rt.Post("/api/v1/chaos-gamedays/:id/abort", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&body)
		if body.OrgID == "" {
			body.OrgID = strings.TrimSpace(r.URL.Query().Get("org_id"))
		}
		rec, err := s.AbortEnvChaosGameDay(r.Context(), u, body.OrgID, router.Param(r, "id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// Wave 11 Pillar 3: Zero-Trust Outbound Egress Firewall & DNS Allowlisting
	// =========================================================================

	rt.Post("/networking/egress-firewall", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		rec, err := s.ConfigureEnvEgressFirewall(r.Context(), u, ConfigureEgressFirewallInput{
			OrgID:                orgID,
			EnvID:                envID,
			Enabled:              r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			Mode:                 r.FormValue("mode"),
			AllowedDomains:       []string{r.FormValue("allowed_domains_csv")},
			AllowedPortsCSV:      r.FormValue("allowed_ports_csv"),
			AllowedCIDRs:         []string{r.FormValue("allowed_cidrs_csv")},
			DeniedCIDRs:          []string{r.FormValue("denied_cidrs_csv")},
			BlockPrivateMetadata: r.FormValue("block_private_metadata") == "true" || r.FormValue("block_private_metadata") == "on",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Saved Zero-Trust Egress Firewall (%s, %d allowlisted domains).", rec.Mode, len(rec.AllowedDomains))
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Post("/networking/egress-firewall/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		targetURL := r.FormValue("target_url")
		resolveDNS := r.FormValue("resolve_dns") == "true" || r.FormValue("resolve_dns") == "on"
		dec, _, err := s.VerifyEnvEgressDestination(r.Context(), u, orgID, envID, targetURL, resolveDNS)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Egress verdict for %s -> %s (%s).", dec.TargetURL, strings.ToUpper(dec.Action), dec.MatchedRule)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/egress-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "egress_firewall.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"egress_policies": s.ListOrgEgressPolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/egress-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureEgressFirewallInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvEgressFirewall(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/egress-policies/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID      string `json:"org_id"`
			EnvID      string `json:"env_id"`
			TargetURL  string `json:"target_url"`
			ResolveDNS bool   `json:"resolve_dns"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		dec, pol, err := s.VerifyEnvEgressDestination(r.Context(), u, body.OrgID, body.EnvID, body.TargetURL, body.ResolveDNS)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"decision": dec, "policy": pol})
	})

	// =========================================================================
	// Wave 11 Pillar 4: Live Continuous CPU/Heap Flamegraph & Goroutine Inspector
	// =========================================================================

	rt.Post("/observability/profiles/capture", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		cpuMS, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("cpu_sample_ms")))
		maxDepth, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_depth")))
		rec, err := s.CaptureServerRuntimeProfile(r.Context(), u, CaptureRuntimeProfileInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			Focus:       r.FormValue("focus"),
			CPUSampleMS: cpuMS,
			MaxDepth:    maxDepth,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Captured %s flamegraph on %s (%d goroutines, %.2f MB heap, %d folded frames).", rec.Focus, rec.ServerName, rec.NumGoroutine, rec.HeapAllocMB, len(rec.Frames))
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/runtime-profiles", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "profiler.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"runtime_profiles": s.ListOrgProfileSnapshots(r.Context(), orgID)})
	})

	rt.Post("/api/v1/runtime-profiles", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in CaptureRuntimeProfileInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.CaptureServerRuntimeProfile(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	// =========================================================================
	// Wave 12 Pillar 1: Multi-Region Geo-DNS & Latency-Weighted Anycast Failover
	// =========================================================================

	rt.Post("/networking/geodns", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		bias, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("latency_bias_pct")))
		autoEvac, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("auto_evacuate_errors")))
		ttlSec, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("failover_ttl_seconds")))
		rec, err := s.ConfigureEnvGeoDNSPolicy(r.Context(), u, ConfigureGeoDNSPolicyInput{
			OrgID:              orgID,
			EnvID:              envID,
			Enabled:            r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			LatencyBiasPct:     bias,
			AutoEvacuateErrors: autoEvac,
			FailoverTTLSeconds: ttlSec,
			EndpointsCSV:       r.FormValue("endpoints_csv"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Saved %d-region Geo-DNS Anycast pool for %s (latency bias %d%%).", len(rec.Endpoints), rec.Domain, rec.LatencyBiasPct)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Post("/networking/geodns/simulate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		clientReg := r.FormValue("client_region")
		sim, _, err := s.SimulateEnvGeoDNSRoute(r.Context(), u, orgID, envID, clientReg)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Geo-DNS client %s routed to %s (%s, %dms effective RTT, failover=%t).", sim.ClientRegion, sim.SelectedRegion, sim.SelectedTargetHost, sim.EffectiveLatencyMS, sim.FailoverTriggered)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Post("/networking/geodns/evacuate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		reg := r.FormValue("region")
		evacuated := r.FormValue("evacuated") == "true" || r.FormValue("evacuated") == "on"
		rec, err := s.EvacuateEnvGeoDNSRegion(r.Context(), u, orgID, envID, reg, r.FormValue("reason"), evacuated)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Updated region %s evacuation=%t (pool health %d%%).", reg, evacuated, rec.PoolHealthPct)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/geodns-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "geodns.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"geodns_policies": s.ListOrgGeoDNSPolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/geodns-policies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureGeoDNSPolicyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvGeoDNSPolicy(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/geodns-policies/simulate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID        string `json:"org_id"`
			EnvID        string `json:"env_id"`
			ClientRegion string `json:"client_region"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		sim, pol, err := s.SimulateEnvGeoDNSRoute(r.Context(), u, body.OrgID, body.EnvID, body.ClientRegion)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"simulation": sim, "policy": pol})
	})

	rt.Post("/api/v1/geodns-policies/evacuate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID     string `json:"org_id"`
			EnvID     string `json:"env_id"`
			Region    string `json:"region"`
			Reason    string `json:"reason"`
			Evacuated bool   `json:"evacuated"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.EvacuateEnvGeoDNSRegion(r.Context(), u, body.OrgID, body.EnvID, body.Region, body.Reason, body.Evacuated)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// Wave 12 Pillar 2: Confidential Computing & TPM/Enclave Host Attestation
	// =========================================================================

	rt.Post("/servers/enclave-attest", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		rec, err := s.AttestAndSealServerEnclave(r.Context(), u, AttestServerEnclaveInput{
			OrgID:          orgID,
			ServerID:       r.FormValue("server_id"),
			EnclaveProfile: r.FormValue("enclave_profile"),
			PinNewBaseline: r.FormValue("pin_new_baseline") == "true" || r.FormValue("pin_new_baseline") == "on",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Verified %s PCR quote on %s and unsealed %d PCR-bound Vault secret(s).", rec.EnclaveProfile, rec.ServerName, rec.SealedSecretsCount)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/enclave-attestations", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "enclave.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"enclave_attestations": s.ListOrgEnclaveAttestations(r.Context(), orgID)})
	})

	rt.Post("/api/v1/enclave-attestations", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in AttestServerEnclaveInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.AttestAndSealServerEnclave(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, rec)
	})

	// =========================================================================
	// Wave 12 Pillar 3: Immutable Change-Data-Capture (CDC) Streaming & Replay
	// =========================================================================

	rt.Post("/observability/cdc-stream", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		enabled := r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on"
		fanOut := r.FormValue("webhook_fan_out") == "true" || r.FormValue("webhook_fan_out") == "on"
		rec, err := s.ConfigureOrgCDCStream(r.Context(), u, orgID, enabled, fanOut)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Updated immutable CDC stream (enabled=%t, webhook_fan_out=%t, head_seq=%d).", rec.Enabled, rec.WebhookFanOut, rec.HeadSeq)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Post("/observability/cdc-stream/checkpoint", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		ackSeq, _ := strconv.ParseUint(strings.TrimSpace(r.FormValue("ack_seq")), 10, 64)
		cp, _, err := s.AdvanceOrgCDCCheckpoint(r.Context(), u, orgID, r.FormValue("consumer_id"), ackSeq)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Advanced CDC consumer %q checkpoint to seq #%d (%d lag events).", cp.ConsumerID, cp.LastAckedSeq, cp.LagEvents)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Post("/observability/cdc-stream/replay", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		upToSeq, _ := strconv.ParseUint(strings.TrimSpace(r.FormValue("up_to_seq")), 10, 64)
		proj, _, err := s.ReplayOrgCDCState(r.Context(), u, orgID, r.FormValue("entity_type"), upToSeq)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Replayed %d CDC event(s) up to seq #%d (%d active entities, digest %s).", proj.AppliedEvents, proj.TargetSeq, proj.ActiveEntityCount, shortSHA(proj.StateDigestSHA256))
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/cdc-stream", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "cdc.read"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, s.GetOrgCDCStream(r.Context(), orgID))
	})

	rt.Post("/api/v1/cdc-stream", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID         string `json:"org_id"`
			Enabled       bool   `json:"enabled"`
			WebhookFanOut bool   `json:"webhook_fan_out"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureOrgCDCStream(r.Context(), u, body.OrgID, body.Enabled, body.WebhookFanOut)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/cdc-stream/emit", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID      string         `json:"org_id"`
			EntityType string         `json:"entity_type"`
			EntityID   string         `json:"entity_id"`
			Operation  string         `json:"operation"`
			Payload    map[string]any `json:"payload"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		ev, streamRec, err := s.EmitOrgCDCMutation(r.Context(), u, body.OrgID, body.EntityType, body.EntityID, body.Operation, body.Payload)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"event": ev, "stream": streamRec})
	})

	rt.Post("/api/v1/cdc-stream/checkpoint", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID      string `json:"org_id"`
			ConsumerID string `json:"consumer_id"`
			AckSeq     uint64 `json:"ack_seq"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		cp, streamRec, err := s.AdvanceOrgCDCCheckpoint(r.Context(), u, body.OrgID, body.ConsumerID, body.AckSeq)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"checkpoint": cp, "stream": streamRec})
	})

	rt.Post("/api/v1/cdc-stream/replay", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID      string `json:"org_id"`
			EntityType string `json:"entity_type"`
			UpToSeq    uint64 `json:"up_to_seq"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		proj, streamRec, err := s.ReplayOrgCDCState(r.Context(), u, body.OrgID, body.EntityType, body.UpToSeq)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"projection": proj, "stream": streamRec})
	})

	// =========================================================================
	// Wave 12 Pillar 4: Adaptive Autoscaling & Queue-Lag Replica Autopilot
	// =========================================================================

	rt.Post("/deployments/autoscalers", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		minRep, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("min_replicas")))
		maxRep, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_replicas")))
		targetP95, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("target_p95_latency_ms")), 64)
		targetInf, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("target_in_flight_per_replica")), 64)
		targetLag, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("target_queue_lag")), 64)
		upCD, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("scale_up_cooldown_sec")))
		downCD, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("scale_down_cooldown_sec")))
		rec, err := s.ConfigureEnvAutoscaler(r.Context(), u, ConfigureAutoscalerInput{
			OrgID:                    orgID,
			EnvID:                    envID,
			Enabled:                  r.FormValue("enabled") == "true" || r.FormValue("enabled") == "on",
			MinReplicas:              minRep,
			MaxReplicas:              maxRep,
			TargetP95LatencyMS:       targetP95,
			TargetInFlightPerReplica: targetInf,
			TargetQueueLag:           targetLag,
			ScaleUpCooldownSec:       upCD,
			ScaleDownCooldownSec:     downCD,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Saved PID Horizontal Replica Autopilot (%d..%d replicas, target p95 %.0fms).", rec.MinReplicas, rec.MaxReplicas, rec.TargetP95LatencyMS)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Post("/deployments/autoscalers/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := r.FormValue("org_id")
		envID := r.FormValue("env_id")
		p95, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("observed_p95_ms")), 64)
		inf, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("observed_in_flight")), 10, 64)
		lag, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("observed_queue_lag")), 10, 64)
		rec, err := s.EvaluateEnvAutoscaler(r.Context(), u, EvaluateAutoscalerInput{
			OrgID:            orgID,
			EnvID:            envID,
			ObservedP95MS:    p95,
			ObservedInFlight: inf,
			ObservedQueueLag: lag,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Evaluated PID autoscaler -> %s (%d/%d replicas, load %d%%).", rec.LastAction, rec.CurrentReplicas, rec.MaxReplicas, rec.CompositeLoadPct)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/autoscalers", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		if _, _, err := s.AuthorizeOrg(r.Context(), u, orgID, domain.RoleViewer, "autoscaler.list"); err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"autoscalers": s.ListOrgAutoscalerPolicies(r.Context(), orgID)})
	})

	rt.Post("/api/v1/autoscalers", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureAutoscalerInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureEnvAutoscaler(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/autoscalers/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in EvaluateAutoscalerInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.EvaluateEnvAutoscaler(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	s.registerWave13Routes(rt)
	s.registerWave14Routes(rt)
	s.registerWave15Routes(rt)
	s.registerWave16Routes(rt)
	s.registerWave17Routes(rt)
	s.registerWave18Routes(rt)
	s.registerWave19Routes(rt)
	s.registerWave20Routes(rt)
	s.registerWave21Routes(rt)
	s.registerWave22Routes(rt)
	s.registerWave23Routes(rt)
	s.registerWave24Routes(rt)
	s.registerWave25Routes(rt)
	s.registerWave26Routes(rt)
	s.registerWave27Routes(rt)
	s.registerWave28Routes(rt)
	s.registerWave29Routes(rt)
	s.registerWave30Routes(rt)
	s.registerWave31Routes(rt)
	s.registerWave32Routes(rt)
	s.registerWave33Routes(rt)
	s.registerWave34Routes(rt)
	s.registerWave35Routes(rt)
	s.registerWave36Routes(rt)
	s.registerWave37Routes(rt)
	s.registerWave38Routes(rt)
	s.registerWave39Routes(rt)
	s.registerWave40Routes(rt)
	s.registerWave41Routes(rt)
	s.registerWave42Routes(rt)
	s.registerWave43Routes(rt)
	s.registerWave44Routes(rt)
	s.registerWave45Routes(rt)
	s.registerWave46Routes(rt)
	s.registerWave47Routes(rt)
	s.registerWave48Routes(rt)
	s.registerWave49Routes(rt)
	s.registerWave50Routes(rt)
	s.registerWave51Routes(rt)
	s.registerWave52Routes(rt)
	s.registerWave53Routes(rt)
	s.registerWave54Routes(rt)
	s.registerWave55Routes(rt)
	s.registerWave56Routes(rt)
	s.registerWave57Routes(rt)
	s.registerWave58Routes(rt)
	s.registerWave59Routes(rt)
	s.registerWave60Routes(rt)
	s.registerWave61Routes(rt)
	s.registerWave62Routes(rt)
	s.registerWave63Routes(rt)
	s.registerWave64Routes(rt)
	s.registerWave65Routes(rt)
	s.registerWave66Routes(rt)
	s.registerWave67Routes(rt)
	s.registerWave68Routes(rt)
	s.registerWave69Routes(rt)
	s.registerWave70Routes(rt)
	s.registerWave71Routes(rt)
	s.registerWave72Routes(rt)
	s.registerWave73Routes(rt)
	s.registerWave74Routes(rt)
	s.registerWave75Routes(rt)
	s.registerWave76Routes(rt)
	s.registerWave77Routes(rt)
	s.registerWave78Routes(rt)
	s.registerWave79Routes(rt)
	s.registerWave80Routes(rt)
	s.registerWave81Routes(rt)
	s.registerWave82Routes(rt)
	s.registerWave83Routes(rt)
	s.registerWave84Routes(rt)
	s.registerWave85Routes(rt)
	s.registerWave86Routes(rt)
	s.registerWave87Routes(rt)
	s.registerWave88Routes(rt)
	s.registerWave89Routes(rt)
	s.registerWave90Routes(rt)
	s.registerWave91Routes(rt)
	s.registerWave92Routes(rt)
	s.registerWave93Routes(rt)
	s.registerWave94Routes(rt)
	s.registerWave95Routes(rt)
	s.registerWave96Routes(rt)
	s.registerWave97Routes(rt)
	s.registerWave98Routes(rt)

	return nil
}

func (s *Service) currentUser(r *http.Request) *domain.User {
	if p, ok := security.PrincipalFromContext(r.Context()); ok && p != nil {
		if u, err := s.getUserByID(r.Context(), p.ID); err == nil && isContextSecurityEpochValid(r.Context(), u) {
			return u
		}
	}
	if sess := session.FromContext(r.Context()); sess != nil && sess.UserID() != "" {
		if u, err := s.getUserByID(r.Context(), sess.UserID()); err == nil && isContextSecurityEpochValid(r.Context(), u) {
			return u
		}
	}
	return nil
}

func (s *Service) requireUIUser(w http.ResponseWriter, r *http.Request) *domain.User {
	if s.NeedsBootstrap(r.Context()) {
		if sdspa.IsSPARequest(r) {
			w.Header().Set(sdspa.HeaderLocation, "/bootstrap")
			w.Header().Set(sdspa.HeaderReload, "auth")
			w.Header().Set(sdspa.HeaderCache, string(sdspa.CacheNoStore))
			w.WriteHeader(http.StatusOK)
			return nil
		}
		http.Redirect(w, r, "/bootstrap", http.StatusSeeOther)
		return nil
	}
	u := s.currentUser(r)
	if u == nil {
		if sdspa.IsSPARequest(r) {
			w.Header().Set(sdspa.HeaderLocation, "/login")
			w.Header().Set(sdspa.HeaderReload, "auth")
			w.Header().Set(sdspa.HeaderCache, string(sdspa.CacheNoStore))
			w.WriteHeader(http.StatusOK)
			return nil
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return nil
	}
	return u
}

func (s *Service) requireAPIUser(w http.ResponseWriter, r *http.Request) *domain.User {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if authHeader != "" {
		if !strings.HasPrefix(authHeader, "Bearer ") {
			writeAPIError(w, http.StatusUnauthorized, ErrUnauthenticated)
			return nil
		}
		rawTok := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		if strings.HasPrefix(rawTok, "rft_") {
			u, tokRec, err := s.AuthenticateAPITokenWithRequest(r.Context(), rawTok, r)
			if err != nil || u == nil || tokRec == nil {
				if errors.Is(err, ErrAPITokenCIDRDenied) {
					writeAPIError(w, http.StatusForbidden, err)
					return nil
				}
				writeAPIError(w, http.StatusUnauthorized, ErrUnauthenticated)
				return nil
			}
			*r = *r.WithContext(WithAPITokenScope(r.Context(), tokRec))
			return u
		}
		if p, ok := security.PrincipalFromContext(r.Context()); ok && p != nil {
			if u, err := s.getUserByID(r.Context(), p.ID); err == nil && u != nil && isContextSecurityEpochValid(r.Context(), u) {
				return u
			}
		}
		writeAPIError(w, http.StatusUnauthorized, ErrUnauthenticated)
		return nil
	}
	// Session-cookie browser request (e.g., EventSource /api/v1/events or GET /api/v1/export):
	// enforce CSRF protection on any non-safe HTTP method.
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
		csrfOK := false
		if s.Core != nil && s.Core.CSRF != nil {
			s.Core.CSRF.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				csrfOK = true
			})).ServeHTTP(w, r)
		}
		if !csrfOK {
			return nil
		}
	}
	u := s.currentUser(r)
	if u == nil {
		writeAPIError(w, http.StatusUnauthorized, ErrUnauthenticated)
		return nil
	}
	return u
}

func (s *Service) buildUIPageData(w http.ResponseWriter, r *http.Request, nav, title, selectedFramework string) (pageData, bool) {
	u := s.requireUIUser(w, r)
	if u == nil {
		return pageData{}, false
	}
	userOrgs := s.ListUserOrganizations(r.Context(), u.UserID)
	reqOrgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
	if reqOrgID == "" {
		if sess := session.FromContext(r.Context()); sess != nil {
			reqOrgID = sess.Get("active_org_id")
		}
	}
	if reqOrgID == "" && len(userOrgs) > 0 {
		reqOrgID = userOrgs[0].OrgID
	}

	activeOrg, activeMem, err := s.AuthorizeOrg(r.Context(), u, reqOrgID, domain.RoleViewer, "ui."+nav)
	if err != nil {
		// Explicit 403 when an operator tries ?org_id= of another tenant!
		http.Error(w, "403 Forbidden: Cross-tenant access denied", http.StatusForbidden)
		return pageData{}, false
	}
	if sess := session.FromContext(r.Context()); sess != nil {
		sess.Set("active_org_id", activeOrg.OrgID)
	}

	orgID := activeOrg.OrgID
	projects := queryByOrg[domain.Project](r.Context(), s.Core.DB, domain.TableProjects, orgID)
	services := queryByOrg[domain.Service](r.Context(), s.Core.DB, domain.TableServices, orgID)
	envs := queryByOrg[domain.Environment](r.Context(), s.Core.DB, domain.TableEnvironments, orgID)
	servers := queryByOrg[domain.Server](r.Context(), s.Core.DB, domain.TableServers, orgID)
	repos := queryByOrg[domain.RepositoryConnection](r.Context(), s.Core.DB, domain.TableRepos, orgID)
	secrets := queryByOrg[domain.SecretMetadata](r.Context(), s.Core.DB, domain.TableSecrets, orgID)
	ops := queryByOrg[domain.Operation](r.Context(), s.Core.DB, domain.TableOperations, orgID)
	sort.Slice(ops, func(i, j int) bool { return ops[i].CreatedAt.After(ops[j].CreatedAt) })
	rels := queryByOrg[domain.Release](r.Context(), s.Core.DB, domain.TableReleases, orgID)
	sort.Slice(rels, func(i, j int) bool { return rels[i].CreatedAt.After(rels[j].CreatedAt) })
	audits := queryByOrg[domain.AuditEventRecord](r.Context(), s.Core.DB, domain.TableAuditEvents, orgID)
	sort.Slice(audits, func(i, j int) bool { return audits[i].CreatedAt.After(audits[j].CreatedAt) })

	perms := computeUIPermissions(s, activeOrg, activeMem)
	flow := buildSetupFlowState(r, activeOrg, perms, servers, repos, projects, services, envs, ops, rels)
	fwRows, selCnt, scopeCnt, qualCnt, evalTarget, targetOpts, profDetail := buildFrameworkRowsAndDetail(s, r, orgID, selectedFramework, servers, envs, rels, flow)
	envStatuses, relRows, opRows := buildReleaseAndOperationViews(s, orgID, perms, projects, services, envs, servers, ops, rels)

	curEnvLabel := "No environment yet"
	curEnvTone := "neutral"
	var refEnv *domain.Environment
	if flow.SelectedEnv != nil {
		refEnv = flow.SelectedEnv
	} else if len(envStatuses) > 0 {
		refEnv = &envStatuses[0].Env
	}
	if refEnv != nil {
		curEnvLabel = fmt.Sprintf("%s (%s)", refEnv.Name, defaultStr(refEnv.Kind, "staging"))
		if refEnv.ActiveReleaseID != "" && refEnv.ObservedState == "healthy" {
			curEnvTone = "online"
		} else {
			curEnvTone = "warning"
		}
	}

	var activeKit *byosKitView
	if nav == "servers" && perms.CanEnrollServer {
		if kitID := strings.TrimSpace(r.URL.Query().Get("kit_server_id")); kitID != "" {
			if script, kSrv, kerr := s.RenderBYOSBootstrapScript(r.Context(), u, orgID, kitID); kerr == nil {
				arch := defaultStr(kSrv.Arch, "amd64")
				altArch := "arm64"
				if arch == "arm64" {
					altArch = "amd64"
				}
				orgQ := "org_id=" + url.QueryEscape(orgID)
				activeKit = &byosKitView{
					Server:             kSrv,
					TargetArch:         arch,
					Script:             script,
					ScriptDownloadHref: "/servers/" + url.PathEscape(kSrv.ServerID) + "/bootstrap.sh?" + orgQ,
					BinaryDownloadHref: "/servers/" + url.PathEscape(kSrv.ServerID) + "/agent-binary?" + orgQ + "&arch=" + url.QueryEscape(arch),
					AltArch:            altArch,
					AltBinaryHref:      "/servers/" + url.PathEscape(kSrv.ServerID) + "/agent-binary?" + orgQ + "&arch=" + url.QueryEscape(altArch),
				}
			}
		}
	}

	var sdspaHead template.HTML
	if s.SDSPA != nil {
		sdspaHead = s.SDSPA.HeadHTMLForRequest(r, "")
	}

	var succeededOps, failedOps int
	for _, op := range ops {
		switch op.State {
		case domain.OpSucceeded:
			succeededOps++
		case domain.OpFailed, domain.OpUncertain:
			failedOps++
		}
	}
	totalAudits := len(audits)
	var deniedAudits int
	for _, ae := range audits {
		if ae.Outcome != "allow" {
			deniedAudits++
		}
	}
	auditQ := strings.TrimSpace(r.URL.Query().Get("audit_q"))
	outcomeFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("outcome")))
	if outcomeFilter != "allow" && outcomeFilter != "deny" {
		outcomeFilter = "all"
	}
	filteredAudits := audits
	if auditQ != "" || outcomeFilter != "all" {
		qLow := strings.ToLower(auditQ)
		filteredAudits = make([]domain.AuditEventRecord, 0, len(audits))
		for _, ae := range audits {
			if outcomeFilter == "allow" && ae.Outcome != "allow" {
				continue
			}
			if outcomeFilter == "deny" && ae.Outcome == "allow" {
				continue
			}
			if qLow != "" {
				haystack := strings.ToLower(ae.Action + " " + ae.ActorEmail + " " + ae.ActorID + " " + ae.Summary + " " + ae.ScopeType + " " + ae.ScopeID)
				if !strings.Contains(haystack, qLow) {
					continue
				}
			}
			filteredAudits = append(filteredAudits, ae)
		}
	}

	catalog := s.Billing.Catalog()
	var activePlan billing.PlanSpec
	if resolved, perr := s.Billing.ResolvePlan(activeOrg.PlanCode); perr == nil {
		activePlan = resolved
	} else if len(catalog.Plans) > 0 {
		activePlan = catalog.Plans[0]
	}

	projByID := make(map[string]string, len(projects))
	for _, p := range projects {
		projByID[p.ProjectID] = p.Name
	}
	svcByID := make(map[string]string, len(services))
	for _, sv := range services {
		svcByID[sv.ServiceID] = sv.Name
	}
	envNames := make(map[string]string, len(envs))
	activeEnvsBySrv := make(map[string][]string)
	var previewEnvs []domain.Environment
	for _, ev := range envs {
		lbl := ev.Name
		if svName := svcByID[ev.ServiceID]; svName != "" {
			if pName := projByID[ev.ProjectID]; pName != "" {
				lbl = pName + " / " + svName + " — " + ev.Name
			} else {
				lbl = svName + " — " + ev.Name
			}
		}
		envNames[ev.EnvID] = lbl
		if ev.Kind == "preview" {
			previewEnvs = append(previewEnvs, ev)
		}
		if ev.ActiveReleaseID != "" {
			for _, sid := range ev.EffectiveServerIDs() {
				activeEnvsBySrv[sid] = append(activeEnvsBySrv[sid], ev.Name)
			}
		}
	}
	for i := range servers {
		if names := activeEnvsBySrv[servers[i].ServerID]; len(names) > 0 {
			sort.Strings(names)
			servers[i].ActiveEnvs = names
			if servers[i].ManagedProcessCnt < len(names) {
				servers[i].ManagedProcessCnt = len(names)
			}
		}
	}

	domainsTLS := queryByOrg[domain.DomainTLSRecord](r.Context(), s.Core.DB, domain.TableDomainsTLS, orgID)
	sort.Slice(domainsTLS, func(i, j int) bool { return domainsTLS[i].CreatedAt.After(domainsTLS[j].CreatedAt) })
	workers := queryByOrg[domain.SupervisedWorkerSpec](r.Context(), s.Core.DB, domain.TableWorkers, orgID)
	sort.Slice(workers, func(i, j int) bool { return workers[i].CreatedAt.After(workers[j].CreatedAt) })
	schedules := queryByOrg[domain.ScheduledTaskSpec](r.Context(), s.Core.DB, domain.TableSchedules, orgID)
	sort.Slice(schedules, func(i, j int) bool { return schedules[i].CreatedAt.After(schedules[j].CreatedAt) })
	backups := queryByOrg[domain.BackupRecord](r.Context(), s.Core.DB, domain.TableBackups, orgID)
	sort.Slice(backups, func(i, j int) bool { return backups[i].CreatedAt.After(backups[j].CreatedAt) })
	alertHooks := queryByOrg[domain.AlertWebhookRecord](r.Context(), s.Core.DB, domain.TableAlertWebhooks, orgID)
	sort.Slice(alertHooks, func(i, j int) bool { return alertHooks[i].CreatedAt.After(alertHooks[j].CreatedAt) })
	apiTokens := queryByOrg[domain.APITokenRecord](r.Context(), s.Core.DB, domain.TableAPITokens, orgID)
	sort.Slice(apiTokens, func(i, j int) bool { return apiTokens[i].CreatedAt.After(apiTokens[j].CreatedAt) })

	var hostTelemetry []HostTelemetrySnapshot
	if nav == "observability" {
		hostTelemetry = s.CollectOrgHostTelemetry(r.Context(), orgID, servers)
	}

	var mintedTokRaw, mintedTokName, mintedTokRole string
	var totpSetup *TOTPSetupView
	var mfaRecoveryCodes []string
	if nav == "organizations" {
		if sess := session.FromContext(r.Context()); sess != nil {
			if sess.Get("minted_api_token_org") == orgID && sess.Get("minted_api_token_raw") != "" {
				mintedTokRaw = sess.Get("minted_api_token_raw")
				mintedTokName = sess.Get("minted_api_token_name")
				mintedTokRole = sess.Get("minted_api_token_role")
				sess.Set("minted_api_token_org", "")
				sess.Set("minted_api_token_raw", "")
				sess.Set("minted_api_token_name", "")
				sess.Set("minted_api_token_role", "")
			}
			if rawTicket := sess.Get("mfa_setup_ticket"); rawTicket != "" {
				var t TOTPSetupView
				if json.Unmarshal([]byte(rawTicket), &t) == nil && strings.HasPrefix(t.QRDataURI, "data:image/svg+xml;base64,") {
					t.QRImageSrc = template.URL(t.QRDataURI)
					totpSetup = &t
				}
			}
			if rawCodes := sess.Get("mfa_recovery_codes"); rawCodes != "" {
				_ = json.Unmarshal([]byte(rawCodes), &mfaRecoveryCodes)
				sess.Set("mfa_recovery_codes", "")
			}
		}
	}

	memberships := queryByOrg[domain.Membership](r.Context(), s.Core.DB, domain.TableMemberships, orgID)
	sort.Slice(memberships, func(i, j int) bool { return memberships[i].CreatedAt.Before(memberships[j].CreatedAt) })
	ownerCount := 0
	for _, m := range memberships {
		if m.Role == domain.RoleOwner {
			ownerCount++
		}
	}

	var liveLogs *liveEnvLogsView
	if nav == "deployments" {
		if logsEnvID := strings.TrimSpace(r.URL.Query().Get("logs_env_id")); logsEnvID != "" {
			if targetEnv, eerr := getScopedByID[domain.Environment](r.Context(), s.Core.DB, domain.TableEnvironments, logsEnvID, orgID); eerr == nil {
				insp, _ := s.InspectLiveEnvironment(r.Context(), u, orgID, logsEnvID, 80)
				liveLogs = &liveEnvLogsView{
					EnvID:           targetEnv.EnvID,
					EnvName:         targetEnv.Name,
					Domain:          targetEnv.Domain,
					ActiveReleaseID: defaultStr(insp.ActiveReleaseID, targetEnv.ActiveReleaseID),
					CanaryReleaseID: defaultStr(insp.CanaryReleaseID, targetEnv.CanaryReleaseID),
					CanaryWeightPct: max(insp.CanaryWeightPct, targetEnv.CanaryWeightPct),
					LiveHealthy:     insp.LiveHealthy,
					Lines:           insp.RecentLogs,
				}
			}
		}
	}

	srvNameByID := make(map[string]string, len(servers))
	for _, sv := range servers {
		srvNameByID[sv.ServerID] = sv.Name
	}
	rawBacking := s.ListBackingServices(r.Context(), orgID)
	backingViews := make([]backingServiceView, 0, len(rawBacking))
	for _, b := range rawBacking {
		snapAt := "—"
		if b.LastSnapshotAt != nil {
			snapAt = formatTimestamp(*b.LastSnapshotAt)
		}
		backingViews = append(backingViews, backingServiceView{
			Record:                b,
			ServerName:            defaultStr(srvNameByID[b.ServerID], b.ServerID),
			LinkedEnvName:         defaultStr(envNames[b.LinkedEnvID], b.LinkedEnvID),
			LastSnapshotShort:     shortSHA(b.LastSnapshotSHA),
			LastSnapshotAtDisplay: snapAt,
		})
	}
	smtpCfg := s.GetOutboundSMTPConfig(r.Context(), orgID)
	var outboundEmails []domain.OutboundEmailRecord
	if nav == "organizations" {
		outboundEmails = s.ListOutboundEmails(r.Context(), orgID)
		if len(outboundEmails) > 10 {
			outboundEmails = outboundEmails[:10]
		}
	}
	billingGateway := s.GetBillingGatewayConfig(r.Context(), orgID)
	provConns := s.ListProviderConnections(r.Context(), orgID)
	s3Target := s.GetS3BackupTargetConfig(r.Context(), orgID)

	var passkeyMgmt auth.PasskeyManagementPayloadJSON
	if nav == "organizations" {
		passkeyMgmt, _ = s.ListUserPasskeysManagement(r.Context(), u, ResolveWebAuthnRPID(r))
	}
	var shieldPolicies []domain.EdgeShieldPolicyRecord
	var l4Routes []domain.L4StreamRouteRecord
	if nav == "networking" {
		shieldPolicies = s.ListOrgEdgeShieldPolicies(r.Context(), orgID)
		l4Routes = s.ListOrgL4StreamRoutes(r.Context(), orgID)
	}
	var releaseTasks []domain.ReleaseTaskRecord
	if nav == "deployments" {
		releaseTasks = s.ListOrgReleaseTasks(r.Context(), orgID)
		if len(releaseTasks) > 12 {
			releaseTasks = releaseTasks[:12]
		}
	}
	var uptimeProbes []domain.UptimeProbeRecord
	var metricsTokens []domain.MetricsScrapeTokenRecord
	var mintedMetricsRaw, mintedMetricsName string
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	baseHostURL := scheme + "://" + defaultStr(r.Host, "127.0.0.1:8090")
	scrapeURL := baseHostURL + "/metrics/openmetrics"
	ssoCallbackURL := baseHostURL + "/auth/sso/callback"
	pubStatusURL := baseHostURL + "/status/" + activeOrg.Slug

	var ssoConfigs []domain.OIDCSSOConfigRecord
	var jitGrants []domain.JITAccessGrantRecord
	var admissionPolicy domain.AdmissionPolicyBundleRecord
	var dualControlQuorums []domain.DualControlQuorumRecord
	var datalogAuthzProofs []domain.DatalogAuthzProofRecord
	var cicDependentProofs []domain.CICDependentProofRecord
	var hyperPropProofs []domain.HyperPropProofRecord
	var farkasProofs []domain.FarkasDualProofRecord
	var cegarProofs []domain.CEGARProofRecord
	var cfrRegretProofs []domain.CFRRegretProofRecord
	if nav == "organizations" {
		ssoConfigs = s.ListOrgOIDCSSOConfigs(r.Context(), orgID)
		jitGrants = s.ListOrgJITGrants(r.Context(), orgID)
		admissionPolicy, _ = s.GetOrgAdmissionPolicy(r.Context(), u, orgID)
		dualControlQuorums, _ = s.ListOrgDualControlQuorums(r.Context(), u, orgID)
		datalogAuthzProofs, _ = s.ListOrgDatalogAuthzProofs(r.Context(), u, orgID)
		cicDependentProofs, _ = s.ListOrgCICDependentProofs(r.Context(), u, orgID)
		hyperPropProofs, _ = s.ListOrgHyperPropProofs(r.Context(), u, orgID)
		farkasProofs, _ = s.ListOrgFarkasProofs(r.Context(), u, orgID)
		cegarProofs, _ = s.ListOrgCEGARProofs(r.Context(), u, orgID)
		cfrRegretProofs, _ = s.ListOrgCFRRegretProofs(r.Context(), u, orgID)
	}
	var releaseAttestations []domain.ReleaseAttestationRecord
	if nav == "deployments" {
		releaseAttestations = s.ListOrgReleaseAttestations(r.Context(), orgID)
		if len(releaseAttestations) > 12 {
			releaseAttestations = releaseAttestations[:12]
		}
	}
	var retentionPol domain.BackupRetentionPolicyRecord
	var edgeCachePolicies []domain.EdgeCachePolicyRecord
	var meshIdentities []domain.MeshIdentityRecord
	var edgeWAFPolicies []domain.EdgeWAFPolicyRecord
	var resiliencePolicies []domain.ResiliencePolicyRecord
	var wasmPlugins []domain.WasmEdgePluginRecord
	var egressPolicies []domain.EgressFirewallPolicyRecord
	var geoDNSPolicies []domain.GeoDNSPolicyRecord
	var crdtMeshes []domain.CRDTMeshStateRecord
	var erasureVaults []domain.ErasureBackupVaultRecord
	var smtReachabilityProofs []domain.SMTReachabilityProofRecord
	var sketchDDoSTelemetry []domain.SketchDDoSTelemetryRecord
	var egraphRoutingPlans []domain.EGraphRoutingPlanRecord
	var katPacketProofs []domain.KATPacketProofRecord
	var sheafCohomologyProofs []domain.SheafCohomologyProofRecord
	var dporProofs []domain.DPORConcurrencyProofRecord
	var hawkesScans []domain.HawkesCascadeScanRecord
	var sncBoundsProofs []domain.SNCBoundsProofRecord
	var mirrorProxPlans []domain.MirrorProxPlanRecord
	var aumannCEPProofs []domain.AumannCEPProofRecord
	var birkhoffVonProofs []domain.BirkhoffSwitchProofRecord
	var lagrangianDualProofs []domain.LagrangianDualProofRecord
	var edmondsKarpProofs []domain.EdmondsKarpProofRecord
	var bellmanFordProofs []domain.BellmanFordProofRecord
	var floydWarshallProofs []domain.FloydWarshallProofRecord
	var aStarProofs []domain.AStarProofRecord
	var dijkstraProofs []domain.DijkstraProofRecord
	var pageRankProofs []domain.PageRankProofRecord
	var fordFulkersonProofs []domain.FordFulkersonProofRecord
	var johnsonsAPSPProofs []domain.JohnsonsAPSPProofRecord
	var grahamScanProofs []domain.GrahamScanProofRecord
	var kargerMinCutProofs []domain.KargerMinCutProofRecord
	var jarvisMarchProofs []domain.JarvisMarchProofRecord
	var monotoneChainProofs []domain.MonotoneChainProofRecord
	var chanHullProofs []domain.ChanHullProofRecord
	var kirkpatrickSeidelProofs []domain.KirkpatrickSeidelProofRecord
	var quickhullProofs []domain.QuickhullProofRecord
	var spfaProofs []domain.SPFAProofRecord
	var dialShortestProofs []domain.DialShortestProofRecord
	var splayTreeProofs []domain.SplayTreeProofRecord
	var treapProofs []domain.TreapProofRecord
	var skipListProofs []domain.SkipListProofRecord
	var avlTreeProofs []domain.AVLTreeProofRecord
	var redBlackProofs []domain.RedBlackProofRecord
	var patriciaTrieProofs []domain.PatriciaTrieProofRecord
	var aaTreeProofs []domain.AATreeProofRecord
	var scapegoatTreeProofs []domain.ScapegoatTreeProofRecord
	var wbTreeProofs []domain.WBTreeProofRecord
	var linkCutTreeProofs []domain.LinkCutProofRecord
	var eulerTourTreeProofs []domain.EulerTourProofRecord
	var heavyEdgePathProofs []domain.HeavyEdgeProofRecord
	var tarjanVishkinProofs []domain.TarjanVishkinProofRecord
	var nagamochiProofs []domain.NagamochiProofRecord
	var haoOrlinProofs []domain.HaoOrlinProofRecord
	var kargerSteinProofs []domain.KargerSteinProofRecord
	var gusfieldProofs []domain.GusfieldProofRecord
	var goldbergTarjanProofs []domain.GoldbergTarjanProofRecord
	var nagamochiIbarakiProofs []domain.NagamochiIbarakiProofRecord
	var matulaProofs []domain.MatulaProofRecord
	var gabowMinCutProofs []domain.GabowMinCutProofRecord
	var padbergRaoProofs []domain.PadbergRaoProofRecord
	var goldbergRaoProofs []domain.GoldbergRaoProofRecord
	var cherkasskyGoldbergProofs []domain.CherkasskyGoldbergProofRecord
	var orlinMaxFlowProofs []domain.OrlinMaxFlowProofRecord
	var kingRaoProofs []domain.KingRaoProofRecord
	var preflowPushProofs []domain.PreflowPushProofRecord
	var mkmFlowProofs []domain.MKMFlowProofRecord
	var karzanovFlowProofs []domain.KarzanovFlowProofRecord
	var cheriyanFlowProofs []domain.CheriyanFlowProofRecord
	var ahujaOrlinFlowProofs []domain.AhujaOrlinFlowProofRecord
	var gabowScalingProofs []domain.GabowScalingProofRecord
	var sleatorTarjanFlowProofs []domain.SleatorTarjanFlowProofRecord
	var goldbergBlockingProofs []domain.GoldbergBlockingProofRecord
	var cherkasskyBlockingProofs []domain.CherkasskyBlockingProofRecord
	var orlinScalingProofs []domain.OrlinScalingProofRecord
	var ahujaOrlinRadixProofs []domain.AhujaOrlinRadixProofRecord
	var goldbergTarjanRadixProofs []domain.GoldbergTarjanRadixProofRecord
	var orlinLinMinCostProofs []domain.OrlinLinMinCostProofRecord
	var tardosMinCostProofs []domain.TardosMinCostProofRecord
	var outOfKilterProofs []domain.OutOfKilterProofRecord
	var kleinCycleCancelingProofs []domain.KleinCycleCancelingProofRecord
	var barahonaTardosProofs []domain.BarahonaTardosProofRecord
	var weintraubCycleProofs []domain.WeintraubCycleProofRecord
	if nav == "networking" {
		retentionPol = s.GetBackupRetentionPolicy(r.Context(), orgID)
		edgeCachePolicies = s.ListOrgEdgeCachePolicies(r.Context(), orgID)
		meshIdentities = s.ListOrgMeshIdentities(r.Context(), orgID)
		edgeWAFPolicies = s.ListOrgEdgeWAFPolicies(r.Context(), orgID)
		resiliencePolicies = s.ListOrgResiliencePolicies(r.Context(), orgID)
		wasmPlugins = s.ListOrgWasmPlugins(r.Context(), orgID)
		egressPolicies = s.ListOrgEgressPolicies(r.Context(), orgID)
		geoDNSPolicies = s.ListOrgGeoDNSPolicies(r.Context(), orgID)
		crdtMeshes, _ = s.ListOrgCRDTMeshes(r.Context(), u, orgID)
		erasureVaults, _ = s.ListOrgErasureVaults(r.Context(), u, orgID)
		smtReachabilityProofs, _ = s.ListOrgSMTReachabilityProofs(r.Context(), u, orgID)
		sketchDDoSTelemetry, _ = s.ListOrgSketchDDoSTelemetry(r.Context(), u, orgID)
		egraphRoutingPlans, _ = s.ListOrgEGraphRoutingPlans(r.Context(), u, orgID)
		katPacketProofs, _ = s.ListOrgKATPacketProofs(r.Context(), u, orgID)
		sheafCohomologyProofs, _ = s.ListOrgSheafCohomologyProofs(r.Context(), u, orgID)
		dporProofs, _ = s.ListOrgDPORProofs(r.Context(), u, orgID)
		hawkesScans, _ = s.ListOrgHawkesScans(r.Context(), u, orgID)
		sncBoundsProofs, _ = s.ListOrgSNCBoundsProofs(r.Context(), u, orgID)
		mirrorProxPlans, _ = s.ListOrgMirrorProxPlans(r.Context(), u, orgID)
		aumannCEPProofs, _ = s.ListOrgAumannCEPProofs(r.Context(), u, orgID)
		birkhoffVonProofs, _ = s.ListOrgBirkhoffSwitchProofs(r.Context(), u, orgID)
		lagrangianDualProofs, _ = s.ListOrgLagrangianDualProofs(r.Context(), u, orgID)
		edmondsKarpProofs, _ = s.ListOrgEdmondsKarpProofs(r.Context(), u, orgID)
		bellmanFordProofs, _ = s.ListOrgBellmanFordProofs(r.Context(), u, orgID)
		floydWarshallProofs, _ = s.ListOrgFloydWarshallProofs(r.Context(), u, orgID)
		aStarProofs, _ = s.ListOrgAStarProofs(r.Context(), u, orgID)
		dijkstraProofs, _ = s.ListOrgDijkstraProofs(r.Context(), u, orgID)
		pageRankProofs, _ = s.ListOrgPageRankProofs(r.Context(), u, orgID)
		fordFulkersonProofs, _ = s.ListOrgFordFulkersonProofs(r.Context(), u, orgID)
		johnsonsAPSPProofs, _ = s.ListOrgJohnsonsAPSPProofs(r.Context(), u, orgID)
		grahamScanProofs, _ = s.ListOrgGrahamScanProofs(r.Context(), u, orgID)
		kargerMinCutProofs, _ = s.ListOrgKargerMinCutProofs(r.Context(), u, orgID)
		jarvisMarchProofs, _ = s.ListOrgJarvisMarchProofs(r.Context(), u, orgID)
		monotoneChainProofs, _ = s.ListOrgMonotoneChainProofs(r.Context(), u, orgID)
		chanHullProofs, _ = s.ListOrgChanHullProofs(r.Context(), u, orgID)
		kirkpatrickSeidelProofs, _ = s.ListOrgKirkpatrickSeidelProofs(r.Context(), u, orgID)
		quickhullProofs, _ = s.ListOrgQuickhullProofs(r.Context(), u, orgID)
		spfaProofs, _ = s.ListOrgSPFAProofs(r.Context(), u, orgID)
		dialShortestProofs, _ = s.ListOrgDialShortestProofs(r.Context(), u, orgID)
		splayTreeProofs, _ = s.ListOrgSplayTreeProofs(r.Context(), u, orgID)
		treapProofs, _ = s.ListOrgTreapProofs(r.Context(), u, orgID)
		skipListProofs, _ = s.ListOrgSkipListProofs(r.Context(), u, orgID)
		avlTreeProofs, _ = s.ListOrgAVLTreeProofs(r.Context(), u, orgID)
		redBlackProofs, _ = s.ListOrgRedBlackProofs(r.Context(), u, orgID)
		patriciaTrieProofs, _ = s.ListOrgPatriciaTrieProofs(r.Context(), u, orgID)
		aaTreeProofs, _ = s.ListOrgAATreeProofs(r.Context(), u, orgID)
		scapegoatTreeProofs, _ = s.ListOrgScapegoatTreeProofs(r.Context(), u, orgID)
		wbTreeProofs, _ = s.ListOrgWBTreeProofs(r.Context(), u, orgID)
		linkCutTreeProofs, _ = s.ListOrgLinkCutTreeProofs(r.Context(), u, orgID)
		eulerTourTreeProofs, _ = s.ListOrgEulerTourTreeProofs(r.Context(), u, orgID)
		heavyEdgePathProofs, _ = s.ListOrgHeavyEdgePathProofs(r.Context(), u, orgID)
		tarjanVishkinProofs, _ = s.ListOrgTarjanVishkinProofs(r.Context(), u, orgID)
		nagamochiProofs, _ = s.ListOrgNagamochiProofs(r.Context(), u, orgID)
		haoOrlinProofs, _ = s.ListOrgHaoOrlinProofs(r.Context(), u, orgID)
		kargerSteinProofs, _ = s.ListOrgKargerSteinProofs(r.Context(), u, orgID)
		gusfieldProofs, _ = s.ListOrgGusfieldProofs(r.Context(), u, orgID)
		goldbergTarjanProofs, _ = s.ListOrgGoldbergTarjanProofs(r.Context(), u, orgID)
		nagamochiIbarakiProofs, _ = s.ListOrgNagamochiIbarakiProofs(r.Context(), u, orgID)
		matulaProofs, _ = s.ListOrgMatulaProofs(r.Context(), u, orgID)
		gabowMinCutProofs, _ = s.ListOrgGabowMinCutProofs(r.Context(), u, orgID)
		padbergRaoProofs, _ = s.ListOrgPadbergRaoProofs(r.Context(), u, orgID)
		goldbergRaoProofs, _ = s.ListOrgGoldbergRaoProofs(r.Context(), u, orgID)
		cherkasskyGoldbergProofs, _ = s.ListOrgCherkasskyGoldbergProofs(r.Context(), u, orgID)
		orlinMaxFlowProofs, _ = s.ListOrgOrlinMaxFlowProofs(r.Context(), u, orgID)
		kingRaoProofs, _ = s.ListOrgKingRaoProofs(r.Context(), u, orgID)
		preflowPushProofs, _ = s.ListOrgPreflowPushProofs(r.Context(), u, orgID)
		mkmFlowProofs, _ = s.ListOrgMKMFlowProofs(r.Context(), u, orgID)
		karzanovFlowProofs, _ = s.ListOrgKarzanovFlowProofs(r.Context(), u, orgID)
		cheriyanFlowProofs, _ = s.ListOrgCheriyanFlowProofs(r.Context(), u, orgID)
		ahujaOrlinFlowProofs, _ = s.ListOrgAhujaOrlinFlowProofs(r.Context(), u, orgID)
		gabowScalingProofs, _ = s.ListOrgGabowScalingProofs(r.Context(), u, orgID)
		sleatorTarjanFlowProofs, _ = s.ListOrgSleatorTarjanFlowProofs(r.Context(), u, orgID)
		goldbergBlockingProofs, _ = s.ListOrgGoldbergBlockingProofs(r.Context(), u, orgID)
		cherkasskyBlockingProofs, _ = s.ListOrgCherkasskyBlockingProofs(r.Context(), u, orgID)
		orlinScalingProofs, _ = s.ListOrgOrlinScalingProofs(r.Context(), u, orgID)
		ahujaOrlinRadixProofs, _ = s.ListOrgAhujaOrlinRadixProofs(r.Context(), u, orgID)
		goldbergTarjanRadixProofs, _ = s.ListOrgGoldbergTarjanRadixProofs(r.Context(), u, orgID)
		orlinLinMinCostProofs, _ = s.ListOrgOrlinLinMinCostProofs(r.Context(), u, orgID)
		tardosMinCostProofs, _ = s.ListOrgTardosMinCostProofs(r.Context(), u, orgID)
		outOfKilterProofs, _ = s.ListOrgOutOfKilterProofs(r.Context(), u, orgID)
		kleinCycleCancelingProofs, _ = s.ListOrgKleinCycleCancelingProofs(r.Context(), u, orgID)
		barahonaTardosProofs, _ = s.ListOrgBarahonaTardosProofs(r.Context(), u, orgID)
		weintraubCycleProofs, _ = s.ListOrgWeintraubCycleProofs(r.Context(), u, orgID)
	}
	var driftRuns []domain.DriftReconcileRunRecord
	var raftClusters []domain.RaftQuorumClusterRecord
	var enclaveAttestations []domain.EnclaveAttestationRecord
	var sandboxProfiles []domain.BehavioralSandboxProfileRecord
	var spotAuctions []domain.SpotAuctionRoundRecord
	var reproReceipts []domain.ReproducibilityReceiptRecord
	var garbledSLAAuctions []domain.GarbledSLAAuctionRecord
	var ddlHybridProofs []domain.DDLHybridProofRecord
	var cbfSafetyFilters []domain.CBFSafetyFilterRecord
	var rhmpcPlans []domain.RHMPCPlanRecord
	var hInfinitySyntheses []domain.HInfinitySynthesisRecord
	var byzQuorumProofs []domain.ByzQuorumProofRecord
	var sosProofs []domain.SOSBarrierProofRecord
	var galeShapleyMatches []domain.GaleShapleyMatchRecord
	var zonotopeProofs []domain.ZonotopeProofRecord
	var cmdpPlans []domain.CMDPPlanRecord
	var driftPenaltyPlans []domain.DriftPenaltyPlanRecord
	var intervalODEProofs []domain.IntervalODEProofRecord
	var dantzigWolfePlans []domain.DantzigWolfePlanRecord
	var branchBoundPlans []domain.BranchBoundPlanRecord
	var hungarianPlans []domain.HungarianPlanRecord
	var admmConvexPlans []domain.ADMMConvexPlanRecord
	var ellipsoidProofs []domain.EllipsoidProofRecord
	var boruvkaProofs []domain.BoruvkaProofRecord
	var kruskalProofs []domain.KruskalProofRecord
	var primProofs []domain.PrimProofRecord
	var simplexProofs []domain.SimplexProofRecord
	var choleskyProofs []domain.CholeskyProofRecord
	var edmondsBlossomProofs []domain.EdmondsBlossomProofRecord
	var kuhnMunkresProofs []domain.KuhnMunkresProofRecord
	var tarjanBridgeProofs []domain.TarjanBridgeProofRecord
	var kosarajuSCCProofs []domain.KosarajuSCCProofRecord
	var edmondsBranchingProofs []domain.EdmondsBranchingProofRecord
	var gabowSCCProofs []domain.GabowSCCProofRecord
	var tarjanLCAProofs []domain.TarjanLCAProofRecord
	var biconnectedProofs []domain.BiconnectedProofRecord
	var eulerianProofs []domain.EulerianProofRecord
	var floydCycleProofs []domain.FloydCycleProofRecord
	var ahoCorasickProofs []domain.AhoCorasickProofRecord
	var kmpProofs []domain.KMPProofRecord
	var rabinKarpProofs []domain.RabinKarpProofRecord
	var horspoolProofs []domain.HorspoolProofRecord
	var sundaySearchProofs []domain.SundaySearchProofRecord
	var shiftOrProofs []domain.ShiftOrProofRecord
	var bndmProofs []domain.BNDMProofRecord
	var galilSeiferasProofs []domain.GalilSeiferasProofRecord
	var apostolicoProofs []domain.ApostolicoProofRecord
	var colussiProofs []domain.ColussiProofRecord
	var crochemorePerrinProofs []domain.CrochemorePerrinProofRecord
	var simonStringsProofs []domain.SimonProofRecord
	var galilGiancarloProofs []domain.GalilGiancarloProofRecord
	var turboBMProofs []domain.TurboBMProofRecord
	var raitaProofs []domain.RaitaProofRecord
	var smithSearchProofs []domain.SmithSearchProofRecord
	var berryRavindranProofs []domain.BerryRavindranProofRecord
	var zhuTakaokaProofs []domain.ZhuTakaokaProofRecord
	var fjsProofs []domain.FJSProofRecord
	var reverseColussiProofs []domain.ReverseColussiProofRecord
	var tunedBMProofs []domain.TunedBMProofRecord
	var apostolicoGiancarloProofs []domain.ApostolicoGiancarloProofRecord
	var bcmProofs []domain.BreslauerColussiMignosiProofRecord
	var colussiGalilProofs []domain.ColussiGalilProofRecord
	var crochemoreRipostaProofs []domain.CrochemoreRipostaProofRecord
	var twoAlphabetProofs []domain.TwoAlphabetProofRecord
	var crochemoreRytterProofs []domain.CrochemoreRytterProofRecord
	var galilAmirProofs []domain.GalilAmirProofRecord
	var vishkinWitnessProofs []domain.VishkinWitnessProofRecord
	var coleDuelProofs []domain.ColeDuelProofRecord
	var breslauerDuelProofs []domain.BreslauerDuelProofRecord
	var galilParkProofs []domain.GalilParkProofRecord
	var crochemoreGalilProofs []domain.CrochemoreGalilProofRecord
	var gasieniecGalilProofs []domain.GasieniecGalilProofRecord
	var karpPrattProofs []domain.KarpPrattProofRecord
	var simonAutomatonProofs []domain.SimonAutomatonProofRecord
	var crochemoreLecroqProofs []domain.CrochemoreLecroqProofRecord
	var colussiHancartProofs []domain.ColussiHancartProofRecord
	var reverseFactorProofs []domain.ReverseFactorProofRecord
	var allauzenRaffinotProofs []domain.AllauzenRaffinotProofRecord
	var wuManberProofs []domain.WuManberProofRecord
	var commentzWalterProofs []domain.CommentzWalterProofRecord
	var baezaYatesGonnetProofs []domain.BaezaYatesGonnetProofRecord
	var myersBitVectorProofs []domain.MyersBitVectorProofRecord
	if nav == "servers" {
		driftRuns = s.ListOrgDriftRuns(r.Context(), orgID)
		raftClusters = s.ListOrgRaftClusters(r.Context(), orgID)
		enclaveAttestations = s.ListOrgEnclaveAttestations(r.Context(), orgID)
		sandboxProfiles, _ = s.ListOrgSandboxProfiles(r.Context(), u, orgID)
		spotAuctions, _ = s.ListOrgSpotAuctions(r.Context(), u, orgID)
		reproReceipts, _ = s.ListOrgReproducibilityReceipts(r.Context(), u, orgID)
		garbledSLAAuctions, _ = s.ListOrgGarbledSLAAuctions(r.Context(), u, orgID)
		ddlHybridProofs, _ = s.ListOrgDDLHybridProofs(r.Context(), u, orgID)
		cbfSafetyFilters, _ = s.ListOrgCBFSafetyFilters(r.Context(), u, orgID)
		rhmpcPlans, _ = s.ListOrgRHMPCPlans(r.Context(), u, orgID)
		hInfinitySyntheses, _ = s.ListOrgHInfinitySyntheses(r.Context(), u, orgID)
		byzQuorumProofs, _ = s.ListOrgByzQuorumProofs(r.Context(), u, orgID)
		sosProofs, _ = s.ListOrgSOSProofs(r.Context(), u, orgID)
		galeShapleyMatches, _ = s.ListOrgGaleShapleyMatches(r.Context(), u, orgID)
		zonotopeProofs, _ = s.ListOrgZonotopeProofs(r.Context(), u, orgID)
		cmdpPlans, _ = s.ListOrgCMDPPlans(r.Context(), u, orgID)
		driftPenaltyPlans, _ = s.ListOrgDriftPenaltyPlans(r.Context(), u, orgID)
		intervalODEProofs, _ = s.ListOrgIntervalODEProofs(r.Context(), u, orgID)
		dantzigWolfePlans, _ = s.ListOrgDantzigWolfePlans(r.Context(), u, orgID)
		branchBoundPlans, _ = s.ListOrgBranchBoundPlans(r.Context(), u, orgID)
		hungarianPlans, _ = s.ListOrgHungarianPlans(r.Context(), u, orgID)
		admmConvexPlans, _ = s.ListOrgADMMConvexPlans(r.Context(), u, orgID)
		ellipsoidProofs, _ = s.ListOrgEllipsoidProofs(r.Context(), u, orgID)
		boruvkaProofs, _ = s.ListOrgBoruvkaProofs(r.Context(), u, orgID)
		kruskalProofs, _ = s.ListOrgKruskalProofs(r.Context(), u, orgID)
		primProofs, _ = s.ListOrgPrimProofs(r.Context(), u, orgID)
		simplexProofs, _ = s.ListOrgSimplexProofs(r.Context(), u, orgID)
		choleskyProofs, _ = s.ListOrgCholeskyProofs(r.Context(), u, orgID)
		edmondsBlossomProofs, _ = s.ListOrgEdmondsBlossomProofs(r.Context(), u, orgID)
		kuhnMunkresProofs, _ = s.ListOrgKuhnMunkresProofs(r.Context(), u, orgID)
		tarjanBridgeProofs, _ = s.ListOrgTarjanBridgeProofs(r.Context(), u, orgID)
		kosarajuSCCProofs, _ = s.ListOrgKosarajuSCCProofs(r.Context(), u, orgID)
		edmondsBranchingProofs, _ = s.ListOrgEdmondsBranchingProofs(r.Context(), u, orgID)
		gabowSCCProofs, _ = s.ListOrgGabowSCCProofs(r.Context(), u, orgID)
		tarjanLCAProofs, _ = s.ListOrgTarjanLCAProofs(r.Context(), u, orgID)
		biconnectedProofs, _ = s.ListOrgBiconnectedProofs(r.Context(), u, orgID)
		eulerianProofs, _ = s.ListOrgEulerianProofs(r.Context(), u, orgID)
		floydCycleProofs, _ = s.ListOrgFloydCycleProofs(r.Context(), u, orgID)
		ahoCorasickProofs, _ = s.ListOrgAhoCorasickProofs(r.Context(), u, orgID)
		kmpProofs, _ = s.ListOrgKMPProofs(r.Context(), u, orgID)
		rabinKarpProofs, _ = s.ListOrgRabinKarpProofs(r.Context(), u, orgID)
		horspoolProofs, _ = s.ListOrgHorspoolProofs(r.Context(), u, orgID)
		sundaySearchProofs, _ = s.ListOrgSundaySearchProofs(r.Context(), u, orgID)
		shiftOrProofs, _ = s.ListOrgShiftOrProofs(r.Context(), u, orgID)
		bndmProofs, _ = s.ListOrgBNDMProofs(r.Context(), u, orgID)
		galilSeiferasProofs, _ = s.ListOrgGalilSeiferasProofs(r.Context(), u, orgID)
		apostolicoProofs, _ = s.ListOrgApostolicoProofs(r.Context(), u, orgID)
		colussiProofs, _ = s.ListOrgColussiProofs(r.Context(), u, orgID)
		crochemorePerrinProofs, _ = s.ListOrgCrochemorePerrinProofs(r.Context(), u, orgID)
		simonStringsProofs, _ = s.ListOrgSimonStringsProofs(r.Context(), u, orgID)
		galilGiancarloProofs, _ = s.ListOrgGalilGiancarloProofs(r.Context(), u, orgID)
		turboBMProofs, _ = s.ListOrgTurboBMProofs(r.Context(), u, orgID)
		raitaProofs, _ = s.ListOrgRaitaProofs(r.Context(), u, orgID)
		smithSearchProofs, _ = s.ListOrgSmithSearchProofs(r.Context(), u, orgID)
		berryRavindranProofs, _ = s.ListOrgBerryRavindranProofs(r.Context(), u, orgID)
		zhuTakaokaProofs, _ = s.ListOrgZhuTakaokaProofs(r.Context(), u, orgID)
		fjsProofs, _ = s.ListOrgFJSProofs(r.Context(), u, orgID)
		reverseColussiProofs, _ = s.ListOrgReverseColussiProofs(r.Context(), u, orgID)
		tunedBMProofs, _ = s.ListOrgTunedBMProofs(r.Context(), u, orgID)
		apostolicoGiancarloProofs, _ = s.ListOrgApostolicoGiancarloProofs(r.Context(), u, orgID)
		bcmProofs, _ = s.ListOrgBCMProofs(r.Context(), u, orgID)
		colussiGalilProofs, _ = s.ListOrgColussiGalilProofs(r.Context(), u, orgID)
		crochemoreRipostaProofs, _ = s.ListOrgCrochemoreRipostaProofs(r.Context(), u, orgID)
		twoAlphabetProofs, _ = s.ListOrgTwoAlphabetProofs(r.Context(), u, orgID)
		crochemoreRytterProofs, _ = s.ListOrgCrochemoreRytterProofs(r.Context(), u, orgID)
		galilAmirProofs, _ = s.ListOrgGalilAmirProofs(r.Context(), u, orgID)
		vishkinWitnessProofs, _ = s.ListOrgVishkinWitnessProofs(r.Context(), u, orgID)
		coleDuelProofs, _ = s.ListOrgColeDuelProofs(r.Context(), u, orgID)
		breslauerDuelProofs, _ = s.ListOrgBreslauerDuelProofs(r.Context(), u, orgID)
		galilParkProofs, _ = s.ListOrgGalilParkProofs(r.Context(), u, orgID)
		crochemoreGalilProofs, _ = s.ListOrgCrochemoreGalilProofs(r.Context(), u, orgID)
		gasieniecGalilProofs, _ = s.ListOrgGasieniecGalilProofs(r.Context(), u, orgID)
		karpPrattProofs, _ = s.ListOrgKarpPrattProofs(r.Context(), u, orgID)
		simonAutomatonProofs, _ = s.ListOrgSimonAutomatonProofs(r.Context(), u, orgID)
		crochemoreLecroqProofs, _ = s.ListOrgCrochemoreLecroqProofs(r.Context(), u, orgID)
		colussiHancartProofs, _ = s.ListOrgColussiHancartProofs(r.Context(), u, orgID)
		reverseFactorProofs, _ = s.ListOrgReverseFactorProofs(r.Context(), u, orgID)
		allauzenRaffinotProofs, _ = s.ListOrgAllauzenRaffinotProofs(r.Context(), u, orgID)
		wuManberProofs, _ = s.ListOrgWuManberProofs(r.Context(), u, orgID)
		commentzWalterProofs, _ = s.ListOrgCommentzWalterProofs(r.Context(), u, orgID)
		baezaYatesGonnetProofs, _ = s.ListOrgBaezaYatesGonnetProofs(r.Context(), u, orgID)
		myersBitVectorProofs, _ = s.ListOrgMyersBitVectorProofs(r.Context(), u, orgID)
	}
	var canaryPolicies []domain.CanaryPolicyRecord
	var guardrailPolicies []domain.GuardrailPolicyRecord
	var approvalRequests []domain.ApprovalRequestRecord
	var shadowMirrors []domain.ShadowMirrorPolicyRecord
	var workloadCronJobs []domain.WorkloadCronJobRecord
	var schemaMigrations []domain.SchemaMigrationLedgerRecord
	var pqcAttestations []domain.PQCAttestationRecord
	var chaosGameDays []domain.ChaosGameDayRecord
	var autoscalerPolicies []domain.AutoscalerPolicyRecord
	var workflowSagas []domain.WorkflowSagaRunRecord
	var wasmComponents []domain.WasmComponentSandboxRecord
	var buchiSafetyChecks []domain.BuchiSafetyCheckRecord
	var digitalTwinRuns []domain.DigitalTwinRunRecord
	var wassersteinCanaryGates []domain.WassersteinCanaryGateRecord
	var absInterpGuardrailProofs []domain.AbsInterpGuardrailProofRecord
	var sessionProtocolChecks []domain.SessionProtocolCheckRecord
	var sepLogicFrameProofs []domain.SepLogicFrameProofRecord
	var relyGuaranteeProofs []domain.RelyGuaranteeProofRecord
	var choreographyProofs []domain.ChoreographyProofRecord
	var hjiReachProofs []domain.HJIReachProofRecord
	var ramadgeProofs []domain.RamadgeSupervisorProofRecord
	var prismMDPProofs []domain.PRISMMDPProofRecord
	var meanFieldProofs []domain.MeanFieldProofRecord
	var pomdpPlans []domain.POMDPCanaryPlanRecord
	var maxPlusProofs []domain.MaxPlusProofRecord
	var parityGameProofs []domain.ParityGameProofRecord
	var meanPayoffProofs []domain.MeanPayoffProofRecord
	var pontryaginProofs []domain.PontryaginProofRecord
	var gittinsIndexSchedules []domain.GittinsIndexScheduleRecord
	var bendersDecompPlans []domain.BendersDecompPlanRecord
	var tarjanSCCProofs []domain.TarjanSCCProofRecord
	var sinkhornKnoppPlans []domain.SinkhornKnoppPlanRecord
	canaryByEnv := make(map[string]domain.CanaryPolicyRecord)
	if nav == "deployments" {
		canaryPolicies = s.ListOrgCanaryPolicies(r.Context(), orgID)
		for _, cp := range canaryPolicies {
			canaryByEnv[cp.EnvID] = cp
		}
		guardrailPolicies = s.ListOrgGuardrailPolicies(r.Context(), orgID)
		approvalRequests = s.ListOrgApprovalRequests(r.Context(), orgID)
		shadowMirrors = s.ListOrgShadowMirrors(r.Context(), orgID)
		workloadCronJobs = s.ListOrgWorkloadCronJobs(r.Context(), orgID)
		schemaMigrations = s.ListOrgSchemaMigrations(r.Context(), orgID)
		pqcAttestations = s.ListOrgPQCAttestations(r.Context(), orgID)
		chaosGameDays = s.ListOrgChaosGameDays(r.Context(), orgID)
		autoscalerPolicies = s.ListOrgAutoscalerPolicies(r.Context(), orgID)
		workflowSagas, _ = s.ListOrgWorkflowSagas(r.Context(), u, orgID)
		wasmComponents, _ = s.ListOrgWasmComponents(r.Context(), u, orgID)
		buchiSafetyChecks, _ = s.ListOrgBuchiSafetyChecks(r.Context(), u, orgID)
		digitalTwinRuns, _ = s.ListOrgCutoverDigitalTwins(r.Context(), u, orgID)
		wassersteinCanaryGates, _ = s.ListOrgWassersteinCanaryGates(r.Context(), u, orgID)
		absInterpGuardrailProofs, _ = s.ListOrgAbsInterpGuardrailProofs(r.Context(), u, orgID)
		sessionProtocolChecks, _ = s.ListOrgSessionProtocolChecks(r.Context(), u, orgID)
		sepLogicFrameProofs, _ = s.ListOrgSepLogicFrameProofs(r.Context(), u, orgID)
		relyGuaranteeProofs, _ = s.ListOrgRelyGuaranteeProofs(r.Context(), u, orgID)
		choreographyProofs, _ = s.ListOrgChoreographyProofs(r.Context(), u, orgID)
		hjiReachProofs, _ = s.ListOrgHJIReachProofs(r.Context(), u, orgID)
		ramadgeProofs, _ = s.ListOrgRamadgeProofs(r.Context(), u, orgID)
		prismMDPProofs, _ = s.ListOrgPRISMMDPProofs(r.Context(), u, orgID)
		meanFieldProofs, _ = s.ListOrgMeanFieldProofs(r.Context(), u, orgID)
		pomdpPlans, _ = s.ListOrgPOMDPPlans(r.Context(), u, orgID)
		maxPlusProofs, _ = s.ListOrgMaxPlusProofs(r.Context(), u, orgID)
		parityGameProofs, _ = s.ListOrgParityGameProofs(r.Context(), u, orgID)
		meanPayoffProofs, _ = s.ListOrgMeanPayoffProofs(r.Context(), u, orgID)
		pontryaginProofs, _ = s.ListOrgPontryaginProofs(r.Context(), u, orgID)
		gittinsIndexSchedules, _ = s.ListOrgGittinsIndexSchedules(r.Context(), u, orgID)
		bendersDecompPlans, _ = s.ListOrgBendersDecompPlans(r.Context(), u, orgID)
		tarjanSCCProofs, _ = s.ListOrgTarjanSCCProofs(r.Context(), u, orgID)
		sinkhornKnoppPlans, _ = s.ListOrgSinkhornKnoppPlans(r.Context(), u, orgID)
	}
	var finOpsBudget domain.FinOpsBudgetRecord
	var finOpsReport payment.FinOpsBurnReport
	var zkpAudits []domain.ZKPSolvencyAuditRecord
	var fheBlindLedger domain.FHEBlindMeteringLedgerRecord
	var psiCohortQueries []domain.PSICohortAnalyticsRecord
	var vcgMechClearings []domain.VCGMechClearingRecord
	var coalitionAllocations []domain.CoreCoalitionAllocationRecord
	var cvarCapacityPlans []domain.CVaRCapacityPlanRecord
	var wassersteinDROPlans []domain.WassersteinDROPlanRecord
	var blackwellPlans []domain.BlackwellPlanRecord
	var kellyCriterionPlans []domain.KellyCriterionPlanRecord
	var steinVariationalPlans []domain.SteinVariationalPlanRecord
	var kalmanUKFPlans []domain.KalmanUKFPlanRecord
	var thompsonSampPlans []domain.ThompsonSampPlanRecord
	var dualAveragingPlans []domain.DualAveragingPlanRecord
	var gomoryCutPlans []domain.GomoryCutPlanRecord
	var karmarkarPlans []domain.KarmarkarPlanRecord
	var proximalGradPlans []domain.ProximalGradPlanRecord
	var nelderMeadPlans []domain.NelderMeadPlanRecord
	var subgradientPlans []domain.SubgradientPlanRecord
	var brentPlans []domain.BrentPlanRecord
	var frankWolfeLPPlans []domain.FrankWolfeLPPlanRecord
	var goldenSectionPlans []domain.GoldenSectionPlanRecord
	var shubertPiyavskiiPlans []domain.ShubertPiyavskiiPlanRecord
	var mullerRootPlans []domain.MullerRootPlanRecord
	var halleyRootPlans []domain.HalleyRootPlanRecord
	var ridderRootPlans []domain.RidderRootPlanRecord
	var dekkerRootPlans []domain.DekkerRootPlanRecord
	var steffensenPlans []domain.SteffensenPlanRecord
	var illinoisRootPlans []domain.IllinoisRootPlanRecord
	var aitkenPlans []domain.AitkenPlanRecord
	var rombergPlans []domain.RombergPlanRecord
	var simpsonQuadPlans []domain.SimpsonQuadPlanRecord
	var gaussKronrodPlans []domain.GaussKronrodPlanRecord
	var clenshawCurtisPlans []domain.ClenshawCurtisPlanRecord
	var tanhSinhPlans []domain.TanhSinhPlanRecord
	var gaussLobattoPlans []domain.GaussLobattoPlanRecord
	var gaussRadauPlans []domain.GaussRadauPlanRecord
	var filonQuadPlans []domain.FilonQuadPlanRecord
	var gaussLaguerrePlans []domain.GaussLaguerrePlanRecord
	var gaussHermitePlans []domain.GaussHermitePlanRecord
	var gaussJacobiPlans []domain.GaussJacobiPlanRecord
	var gaussChebyshevPlans []domain.GaussChebyshevPlanRecord
	var fejerPlans []domain.FejerPlanRecord
	var newtonCotesPlans []domain.NewtonCotesPlanRecord
	var barycentricPlans []domain.BarycentricPlanRecord
	var remezPlans []domain.RemezPlanRecord
	var floaterHormannPlans []domain.FloaterHormannPlanRecord
	var aaaPlans []domain.AAAPlanRecord
	var thielePlans []domain.ThielePlanRecord
	var bulirschStoerPlans []domain.BulirschStoerPlanRecord
	var wynnEpsilonPlans []domain.WynnEpsilonPlanRecord
	var levinUPlans []domain.LevinUPlanRecord
	var wenigerPlans []domain.WenigerPlanRecord
	var borweinPlans []domain.BorweinPlanRecord
	var homeierPlans []domain.HomeierPlanRecord
	var sidiWPlans []domain.SidiWPlanRecord
	var levinUTransformPlans []domain.LevinUTransformPlanRecord
	var brezinShanksPlans []domain.BrezinShanksPlanRecord
	var lubkinWPlans []domain.LubkinWPlanRecord
	var wynnRhoPlans []domain.WynnRhoPlanRecord
	var levinUTransPlans []domain.LevinUTransPlanRecord
	var sidiDTransPlans []domain.SidiDTransPlanRecord
	var brezinskiThielePlans []domain.BrezinskiThielePlanRecord
	var brezinskiEpsilonPlans []domain.BrezinskiEpsilonPlanRecord
	var graggBulirschPlans []domain.GraggBulirschPlanRecord
	var stoerNevillePlans []domain.StoerNevillePlanRecord
	var levinWenigerPlans []domain.LevinWenigerPlanRecord
	var brezinskiLevinPlans []domain.BrezinskiLevinPlanRecord
	var fordSidiPlans []domain.FordSidiPlanRecord
	var brezinskiThetaPlans []domain.BrezinskiThetaPlanRecord
	var overholtProcessPlans []domain.OverholtProcessPlanRecord
	var levinVTransPlans []domain.LevinVTransPlanRecord
	var drummondLevinPlans []domain.DrummondLevinPlanRecord
	var homeierJTransPlans []domain.HomeierJTransPlanRecord
	if nav == "billing" {
		finOpsBudget = s.GetOrgFinOpsBudget(r.Context(), orgID)
		finOpsReport, _ = s.EvaluateOrgFinOpsShowback(r.Context(), u, orgID, false)
		zkpAudits, _ = s.ListOrgZKPSolvencyAudits(r.Context(), u, orgID)
		fheBlindLedger, _ = s.GetOrgFHEBlindLedger(r.Context(), u, orgID)
		psiCohortQueries, _ = s.ListOrgPSICohortAnalytics(r.Context(), u, orgID)
		vcgMechClearings, _ = s.ListOrgVCGMechClearings(r.Context(), u, orgID)
		coalitionAllocations, _ = s.ListOrgCoalitionAllocations(r.Context(), u, orgID)
		cvarCapacityPlans, _ = s.ListOrgCVaRCapacityPlans(r.Context(), u, orgID)
		wassersteinDROPlans, _ = s.ListOrgWassersteinDROPlans(r.Context(), u, orgID)
		blackwellPlans, _ = s.ListOrgBlackwellPlans(r.Context(), u, orgID)
		kellyCriterionPlans, _ = s.ListOrgKellyCriterionPlans(r.Context(), u, orgID)
		steinVariationalPlans, _ = s.ListOrgSteinVariationalPlans(r.Context(), u, orgID)
		kalmanUKFPlans, _ = s.ListOrgKalmanUKFPlans(r.Context(), u, orgID)
		thompsonSampPlans, _ = s.ListOrgThompsonSampPlans(r.Context(), u, orgID)
		dualAveragingPlans, _ = s.ListOrgDualAveragingPlans(r.Context(), u, orgID)
		gomoryCutPlans, _ = s.ListOrgGomoryCutPlans(r.Context(), u, orgID)
		karmarkarPlans, _ = s.ListOrgKarmarkarPlans(r.Context(), u, orgID)
		proximalGradPlans, _ = s.ListOrgProximalGradPlans(r.Context(), u, orgID)
		nelderMeadPlans, _ = s.ListOrgNelderMeadPlans(r.Context(), u, orgID)
		subgradientPlans, _ = s.ListOrgSubgradientPlans(r.Context(), u, orgID)
		brentPlans, _ = s.ListOrgBrentPlans(r.Context(), u, orgID)
		frankWolfeLPPlans, _ = s.ListOrgFrankWolfeLPPlans(r.Context(), u, orgID)
		goldenSectionPlans, _ = s.ListOrgGoldenSectionPlans(r.Context(), u, orgID)
		shubertPiyavskiiPlans, _ = s.ListOrgShubertPiyavskiiPlans(r.Context(), u, orgID)
		mullerRootPlans, _ = s.ListOrgMullerRootPlans(r.Context(), u, orgID)
		halleyRootPlans, _ = s.ListOrgHalleyRootPlans(r.Context(), u, orgID)
		ridderRootPlans, _ = s.ListOrgRidderRootPlans(r.Context(), u, orgID)
		dekkerRootPlans, _ = s.ListOrgDekkerRootPlans(r.Context(), u, orgID)
		steffensenPlans, _ = s.ListOrgSteffensenPlans(r.Context(), u, orgID)
		illinoisRootPlans, _ = s.ListOrgIllinoisRootPlans(r.Context(), u, orgID)
		aitkenPlans, _ = s.ListOrgAitkenPlans(r.Context(), u, orgID)
		rombergPlans, _ = s.ListOrgRombergPlans(r.Context(), u, orgID)
		simpsonQuadPlans, _ = s.ListOrgSimpsonQuadPlans(r.Context(), u, orgID)
		gaussKronrodPlans, _ = s.ListOrgGaussKronrodPlans(r.Context(), u, orgID)
		clenshawCurtisPlans, _ = s.ListOrgClenshawCurtisPlans(r.Context(), u, orgID)
		tanhSinhPlans, _ = s.ListOrgTanhSinhPlans(r.Context(), u, orgID)
		gaussLobattoPlans, _ = s.ListOrgGaussLobattoPlans(r.Context(), u, orgID)
		gaussRadauPlans, _ = s.ListOrgGaussRadauPlans(r.Context(), u, orgID)
		filonQuadPlans, _ = s.ListOrgFilonQuadPlans(r.Context(), u, orgID)
		gaussLaguerrePlans, _ = s.ListOrgGaussLaguerrePlans(r.Context(), u, orgID)
		gaussHermitePlans, _ = s.ListOrgGaussHermitePlans(r.Context(), u, orgID)
		gaussJacobiPlans, _ = s.ListOrgGaussJacobiPlans(r.Context(), u, orgID)
		gaussChebyshevPlans, _ = s.ListOrgGaussChebyshevPlans(r.Context(), u, orgID)
		fejerPlans, _ = s.ListOrgFejerPlans(r.Context(), u, orgID)
		newtonCotesPlans, _ = s.ListOrgNewtonCotesPlans(r.Context(), u, orgID)
		barycentricPlans, _ = s.ListOrgBarycentricPlans(r.Context(), u, orgID)
		remezPlans, _ = s.ListOrgRemezPlans(r.Context(), u, orgID)
		floaterHormannPlans, _ = s.ListOrgFloaterHormannPlans(r.Context(), u, orgID)
		aaaPlans, _ = s.ListOrgAAAPlans(r.Context(), u, orgID)
		thielePlans, _ = s.ListOrgThielePlans(r.Context(), u, orgID)
		bulirschStoerPlans, _ = s.ListOrgBulirschStoerPlans(r.Context(), u, orgID)
		wynnEpsilonPlans, _ = s.ListOrgWynnEpsilonPlans(r.Context(), u, orgID)
		levinUPlans, _ = s.ListOrgLevinUPlans(r.Context(), u, orgID)
		wenigerPlans, _ = s.ListOrgWenigerPlans(r.Context(), u, orgID)
		borweinPlans, _ = s.ListOrgBorweinPlans(r.Context(), u, orgID)
		homeierPlans, _ = s.ListOrgHomeierPlans(r.Context(), u, orgID)
		sidiWPlans, _ = s.ListOrgSidiWPlans(r.Context(), u, orgID)
		levinUTransformPlans, _ = s.ListOrgLevinUTransformPlans(r.Context(), u, orgID)
		brezinShanksPlans, _ = s.ListOrgBrezinShanksPlans(r.Context(), u, orgID)
		lubkinWPlans, _ = s.ListOrgLubkinWPlans(r.Context(), u, orgID)
		wynnRhoPlans, _ = s.ListOrgWynnRhoPlans(r.Context(), u, orgID)
		levinUTransPlans, _ = s.ListOrgLevinUTransPlans(r.Context(), u, orgID)
		sidiDTransPlans, _ = s.ListOrgSidiDTransPlans(r.Context(), u, orgID)
		brezinskiThielePlans, _ = s.ListOrgBrezinskiThielePlans(r.Context(), u, orgID)
		brezinskiEpsilonPlans, _ = s.ListOrgBrezinskiEpsilonPlans(r.Context(), u, orgID)
		graggBulirschPlans, _ = s.ListOrgGraggBulirschPlans(r.Context(), u, orgID)
		stoerNevillePlans, _ = s.ListOrgStoerNevillePlans(r.Context(), u, orgID)
		levinWenigerPlans, _ = s.ListOrgLevinWenigerPlans(r.Context(), u, orgID)
		brezinskiLevinPlans, _ = s.ListOrgBrezinskiLevinPlans(r.Context(), u, orgID)
		fordSidiPlans, _ = s.ListOrgFordSidiPlans(r.Context(), u, orgID)
		brezinskiThetaPlans, _ = s.ListOrgBrezinskiThetaPlans(r.Context(), u, orgID)
		overholtProcessPlans, _ = s.ListOrgOverholtProcessPlans(r.Context(), u, orgID)
		levinVTransPlans, _ = s.ListOrgLevinVTransPlans(r.Context(), u, orgID)
		drummondLevinPlans, _ = s.ListOrgDrummondLevinPlans(r.Context(), u, orgID)
		homeierJTransPlans, _ = s.ListOrgHomeierJTransPlans(r.Context(), u, orgID)
	}
	var featureFlags []domain.FeatureFlagRecord
	var petriRunbookCerts []domain.PetriRunbookCertRecord
	var timedAutoLeaseCerts []domain.TimedAutoLeaseCertRecord
	var hottPushoutProofs []domain.HoTTPushoutProofRecord
	var relAlgProofs []domain.RelAlgProofRecord
	if nav == "projects" {
		featureFlags = s.ListOrgFeatureFlags(r.Context(), orgID)
		petriRunbookCerts, _ = s.ListOrgPetriRunbookCerts(r.Context(), u, orgID)
		timedAutoLeaseCerts, _ = s.ListOrgTimedAutoLeaseCerts(r.Context(), u, orgID)
		hottPushoutProofs, _ = s.ListOrgHoTTPushoutProofs(r.Context(), u, orgID)
		relAlgProofs, _ = s.ListOrgRelAlgProofs(r.Context(), u, orgID)
	}
	var secretRotPolicies []domain.SecretRotationPolicyRecord
	var thresholdCeremonies []domain.BFTThresholdCeremonyRecord
	var pirScreenings []domain.PIRScreeningReceiptRecord
	var oramSecretReceipts []domain.ORAMSecretReceiptRecord
	var linearLogicProofs []domain.LinearLogicProofRecord
	if nav == "profiles" {
		secretRotPolicies = s.ListOrgSecretRotationPolicies(r.Context(), orgID)
		thresholdCeremonies, _ = s.ListOrgThresholdCeremonies(r.Context(), u, orgID)
		pirScreenings, _ = s.ListOrgPIRScreenings(r.Context(), u, orgID)
		oramSecretReceipts, _ = s.ListOrgORAMReceipts(r.Context(), u, orgID)
		linearLogicProofs, _ = s.ListOrgLinearLogicProofs(r.Context(), u, orgID)
	}
	var statusPageCfg domain.StatusPageConfigRecord
	var auditChainSum AuditChainVerificationSummary
	var telemetryAnomalies []domain.TelemetryAnomalyRecord
	var tracePolicies []domain.TracePolicyRecord
	var profileSnapshots []domain.RuntimeProfileSnapshotRecord
	var cdcStream domain.CDCStreamLedgerRecord
	var privacyPipeline domain.PrivacyPipelinePolicyRecord
	var olapLakehouse domain.OLAPLakehouseSummaryRecord
	var causalIncidents []domain.CausalIncidentReportRecord
	var transparencyGossipAudits []domain.TransparencyGossipAuditRecord
	var tdaPhaseAnomalies []domain.TDAPhaseAnomalyRecord
	var matrixProfileDiscords []domain.MatrixProfileDiscordRecord
	var koopmanForecasts []domain.KoopmanForecastRecord
	var waveletRGScans []domain.WaveletRGScanRecord
	var roughPathScans []domain.RoughPathScanRecord
	var conformalScans []domain.ConformalSLAScanRecord
	var eProcessGates []domain.EProcessMartingaleRecord
	var stlRobustScans []domain.STLRobustScanRecord
	var beliefPropScans []domain.BeliefPropScanRecord
	var submodularPlacements []domain.SubmodularPlacementRecord
	var sdfDataflowPlans []domain.SDFDataflowPlanRecord
	var convexHullScans []domain.ConvexHullScanRecord
	var sinkhornBaryScans []domain.SinkhornBaryScanRecord
	var viterbiHMMScans []domain.ViterbiHMMScanRecord
	var waldSequentialGates []domain.WaldSequentialGateRecord
	var isotonicRegScans []domain.IsotonicRegScanRecord
	var kaczmarzScans []domain.KaczmarzScanRecord
	var conjugateGradScans []domain.ConjugateGradScanRecord
	var gmresScans []domain.GMRESScanRecord
	var qrHouseholderScans []domain.QRHouseholderScanRecord
	var levinsonScans []domain.LevinsonScanRecord
	var minresScans []domain.MINRESScanRecord
	var conjugateResidualScans []domain.ConjugateResidualScanRecord
	var symmlqScans []domain.SYMMLQScanRecord
	var tfqmrScans []domain.TFQMRScanRecord
	var cgsScans []domain.CGSScanRecord
	var qmrScans []domain.QMRScanRecord
	var idrsScans []domain.IDRSScanRecord
	var bicgScans []domain.BiCGScanRecord
	var lsqrScans []domain.LSQRScanRecord
	var lsmrScans []domain.LSMRScanRecord
	var gcrScans []domain.GCRScanRecord
	var boyerMooreScans []domain.BoyerMooreScanRecord
	var zAlgorithmScans []domain.ZAlgorithmScanRecord
	var suffixAutomatonScans []domain.SuffixAutomatonScanRecord
	var twoWayScans []domain.TwoWayScanRecord
	var bPlusTreeScans []domain.BPlusTreeScanRecord
	var kasaiScans []domain.KasaiScanRecord
	var ukkonenLCPScans []domain.UkkonenLCPScanRecord
	var dc3SkewScans []domain.DC3SkewScanRecord
	var larssonSadakaneScans []domain.LarssonSadakaneScanRecord
	var manberMyersScans []domain.ManberMyersScanRecord
	var karkkainenSandersScans []domain.KarkkainenSandersScanRecord
	var inducedSAScans []domain.InducedSAScanRecord
	var duvalScans []domain.DuvalScanRecord
	var mainLorentzScans []domain.MainLorentzScanRecord
	var crochemoreRepScans []domain.CrochemoreRepScanRecord
	var kolpakovKucherovScans []domain.KolpakovKucherovScanRecord
	var bannaiScans []domain.BannaiScanRecord
	var boothScans []domain.BoothScanRecord
	var shiloachVishkinScans []domain.ShiloachVishkinScanRecord
	var jeuringScans []domain.JeuringScanRecord
	var kmrScans []domain.KarpMillerRosenbergScanRecord
	var gusfieldTandemScans []domain.GusfieldTandemScanRecord
	var smythRunScans []domain.SmythRunScanRecord
	var franekSmythScans []domain.FranekSmythScanRecord
	var deolindaLyndonScans []domain.DeolindaLyndonScanRecord
	var bannaiStirlingScans []domain.BannaiStirlingScanRecord
	var kolpakovRunsScans []domain.KolpakovRunsScanRecord
	var mainLorentzRunsScans []domain.MainLorentzRunsScanRecord
	var crochemoreIliopoulosScans []domain.CrochemoreIliopoulosScanRecord
	var bannaiKubicaScans []domain.BannaiKubicaScanRecord
	var badkobehRunsScans []domain.BadkobehRunsScanRecord
	var iliopoulosRunsScans []domain.IliopoulosRunsScanRecord
	var radoszewskiRunsScans []domain.RadoszewskiRunsScanRecord
	var kubicaRunsScans []domain.KubicaRunsScanRecord
	var fraenkelSquaresScans []domain.FraenkelSquaresScanRecord
	var bannaiTandemScans []domain.BannaiTandemScanRecord
	var mainLorentzSquaresScans []domain.MainLorentzSquaresScanRecord
	var apostolicoPreparataScans []domain.ApostolicoPreparataScanRecord
	var stoyeGusfieldScans []domain.StoyeGusfieldScanRecord
	var apostolicoBreslauerScans []domain.ApostolicoBreslauerScanRecord
	var crochemoreRoutineScans []domain.CrochemoreRoutineScanRecord
	var mainLorentzMaxScans []domain.MainLorentzMaxScanRecord
	var fraenkelSimpsonScans []domain.FraenkelSimpsonScanRecord
	var tsSeriesCnt int
	var tsSamplesTot uint64
	if nav == "observability" {
		statusPageCfg = s.GetOrgStatusPageConfig(r.Context(), orgID)
		auditChainSum = s.VerifyOrgAuditChain(r.Context(), orgID)
		telemetryAnomalies = s.ListOrgTelemetryAnomalies(r.Context(), orgID)
		tracePolicies = s.ListOrgTracePolicies(r.Context(), orgID)
		profileSnapshots = s.ListOrgProfileSnapshots(r.Context(), orgID)
		cdcStream = s.GetOrgCDCStream(r.Context(), orgID)
		privacyPipeline, _ = s.GetOrgPrivacyPipeline(r.Context(), u, orgID)
		olapLakehouse, _ = s.GetOrgOLAPLakehouse(r.Context(), u, orgID)
		causalIncidents, _ = s.ListOrgCausalIncidents(r.Context(), u, orgID)
		transparencyGossipAudits, _ = s.ListOrgTransparencyGossipAudits(r.Context(), u, orgID)
		tdaPhaseAnomalies, _ = s.ListOrgTDAPhaseAnomalies(r.Context(), u, orgID)
		matrixProfileDiscords, _ = s.ListOrgMatrixProfileDiscords(r.Context(), u, orgID)
		koopmanForecasts, _ = s.ListOrgKoopmanForecasts(r.Context(), u, orgID)
		waveletRGScans, _ = s.ListOrgWaveletRGScans(r.Context(), u, orgID)
		roughPathScans, _ = s.ListOrgRoughPathScans(r.Context(), u, orgID)
		conformalScans, _ = s.ListOrgConformalScans(r.Context(), u, orgID)
		eProcessGates, _ = s.ListOrgEProcessGates(r.Context(), u, orgID)
		stlRobustScans, _ = s.ListOrgSTLScans(r.Context(), u, orgID)
		beliefPropScans, _ = s.ListOrgBeliefPropScans(r.Context(), u, orgID)
		submodularPlacements, _ = s.ListOrgSubmodularPlacements(r.Context(), u, orgID)
		sdfDataflowPlans, _ = s.ListOrgSDFDataflowPlans(r.Context(), u, orgID)
		convexHullScans, _ = s.ListOrgConvexHullScans(r.Context(), u, orgID)
		sinkhornBaryScans, _ = s.ListOrgSinkhornBaryScans(r.Context(), u, orgID)
		viterbiHMMScans, _ = s.ListOrgViterbiHMMScans(r.Context(), u, orgID)
		waldSequentialGates, _ = s.ListOrgWaldSequentialGates(r.Context(), u, orgID)
		isotonicRegScans, _ = s.ListOrgIsotonicRegScans(r.Context(), u, orgID)
		kaczmarzScans, _ = s.ListOrgKaczmarzScans(r.Context(), u, orgID)
		conjugateGradScans, _ = s.ListOrgConjugateGradScans(r.Context(), u, orgID)
		gmresScans, _ = s.ListOrgGMRESScans(r.Context(), u, orgID)
		qrHouseholderScans, _ = s.ListOrgQRHouseholderScans(r.Context(), u, orgID)
		levinsonScans, _ = s.ListOrgLevinsonScans(r.Context(), u, orgID)
		minresScans, _ = s.ListOrgMINRESScans(r.Context(), u, orgID)
		conjugateResidualScans, _ = s.ListOrgConjugateResidualScans(r.Context(), u, orgID)
		symmlqScans, _ = s.ListOrgSYMMLQScans(r.Context(), u, orgID)
		tfqmrScans, _ = s.ListOrgTFQMRScans(r.Context(), u, orgID)
		cgsScans, _ = s.ListOrgCGSScans(r.Context(), u, orgID)
		qmrScans, _ = s.ListOrgQMRScans(r.Context(), u, orgID)
		idrsScans, _ = s.ListOrgIDRSScans(r.Context(), u, orgID)
		bicgScans, _ = s.ListOrgBiCGScans(r.Context(), u, orgID)
		lsqrScans, _ = s.ListOrgLSQRScans(r.Context(), u, orgID)
		lsmrScans, _ = s.ListOrgLSMRScans(r.Context(), u, orgID)
		gcrScans, _ = s.ListOrgGCRScans(r.Context(), u, orgID)
		boyerMooreScans, _ = s.ListOrgBoyerMooreScans(r.Context(), u, orgID)
		zAlgorithmScans, _ = s.ListOrgZAlgorithmScans(r.Context(), u, orgID)
		suffixAutomatonScans, _ = s.ListOrgSuffixAutomatonScans(r.Context(), u, orgID)
		twoWayScans, _ = s.ListOrgTwoWayScans(r.Context(), u, orgID)
		bPlusTreeScans, _ = s.ListOrgBPlusTreeScans(r.Context(), u, orgID)
		kasaiScans, _ = s.ListOrgKasaiScans(r.Context(), u, orgID)
		ukkonenLCPScans, _ = s.ListOrgUkkonenLCPScans(r.Context(), u, orgID)
		dc3SkewScans, _ = s.ListOrgDC3SkewScans(r.Context(), u, orgID)
		larssonSadakaneScans, _ = s.ListOrgLarssonSadakaneScans(r.Context(), u, orgID)
		manberMyersScans, _ = s.ListOrgManberMyersScans(r.Context(), u, orgID)
		karkkainenSandersScans, _ = s.ListOrgKarkkainenSandersScans(r.Context(), u, orgID)
		inducedSAScans, _ = s.ListOrgInducedSAScans(r.Context(), u, orgID)
		duvalScans, _ = s.ListOrgDuvalScans(r.Context(), u, orgID)
		mainLorentzScans, _ = s.ListOrgMainLorentzScans(r.Context(), u, orgID)
		crochemoreRepScans, _ = s.ListOrgCrochemoreRepScans(r.Context(), u, orgID)
		kolpakovKucherovScans, _ = s.ListOrgKolpakovKucherovScans(r.Context(), u, orgID)
		bannaiScans, _ = s.ListOrgBannaiScans(r.Context(), u, orgID)
		boothScans, _ = s.ListOrgBoothScans(r.Context(), u, orgID)
		shiloachVishkinScans, _ = s.ListOrgShiloachVishkinScans(r.Context(), u, orgID)
		jeuringScans, _ = s.ListOrgJeuringScans(r.Context(), u, orgID)
		kmrScans, _ = s.ListOrgKMRScans(r.Context(), u, orgID)
		gusfieldTandemScans, _ = s.ListOrgGusfieldTandemScans(r.Context(), u, orgID)
		smythRunScans, _ = s.ListOrgSmythRunScans(r.Context(), u, orgID)
		franekSmythScans, _ = s.ListOrgFranekSmythScans(r.Context(), u, orgID)
		deolindaLyndonScans, _ = s.ListOrgDeolindaLyndonScans(r.Context(), u, orgID)
		bannaiStirlingScans, _ = s.ListOrgBannaiStirlingScans(r.Context(), u, orgID)
		kolpakovRunsScans, _ = s.ListOrgKolpakovRunsScans(r.Context(), u, orgID)
		mainLorentzRunsScans, _ = s.ListOrgMainLorentzRunsScans(r.Context(), u, orgID)
		crochemoreIliopoulosScans, _ = s.ListOrgCrochemoreIliopoulosScans(r.Context(), u, orgID)
		bannaiKubicaScans, _ = s.ListOrgBannaiKubicaScans(r.Context(), u, orgID)
		badkobehRunsScans, _ = s.ListOrgBadkobehRunsScans(r.Context(), u, orgID)
		iliopoulosRunsScans, _ = s.ListOrgIliopoulosRunsScans(r.Context(), u, orgID)
		radoszewskiRunsScans, _ = s.ListOrgRadoszewskiRunsScans(r.Context(), u, orgID)
		kubicaRunsScans, _ = s.ListOrgKubicaRunsScans(r.Context(), u, orgID)
		fraenkelSquaresScans, _ = s.ListOrgFraenkelSquaresScans(r.Context(), u, orgID)
		bannaiTandemScans, _ = s.ListOrgBannaiTandemScans(r.Context(), u, orgID)
		mainLorentzSquaresScans, _ = s.ListOrgMainLorentzSquaresScans(r.Context(), u, orgID)
		apostolicoPreparataScans, _ = s.ListOrgApostolicoPreparataScans(r.Context(), u, orgID)
		stoyeGusfieldScans, _ = s.ListOrgStoyeGusfieldScans(r.Context(), u, orgID)
		apostolicoBreslauerScans, _ = s.ListOrgApostolicoBreslauerScans(r.Context(), u, orgID)
		crochemoreRoutineScans, _ = s.ListOrgCrochemoreRoutineScans(r.Context(), u, orgID)
		mainLorentzMaxScans, _ = s.ListOrgMainLorentzMaxScans(r.Context(), u, orgID)
		fraenkelSimpsonScans, _ = s.ListOrgFraenkelSimpsonScans(r.Context(), u, orgID)
		if len(telemetryAnomalies) > 12 {
			telemetryAnomalies = telemetryAnomalies[:12]
		}
		if s.TSDB != nil {
			st := s.TSDB.DetailedStats()
			tsSeriesCnt = st.SeriesCount
			tsSamplesTot = st.SamplesIngested
		}
		uptimeProbes = s.ListOrgUptimeProbes(r.Context(), orgID)
		metricsTokens = s.ListOrgMetricsScrapeTokens(r.Context(), orgID)
		if sess := session.FromContext(r.Context()); sess != nil {
			if sess.Get("minted_metrics_token_org") == orgID && sess.Get("minted_metrics_token_raw") != "" {
				mintedMetricsRaw = sess.Get("minted_metrics_token_raw")
				mintedMetricsName = sess.Get("minted_metrics_token_name")
				sess.Set("minted_metrics_token_org", "")
				sess.Set("minted_metrics_token_raw", "")
				sess.Set("minted_metrics_token_name", "")
			}
		}
	}

	return pageData{
		PageTitle:                 title,
		Nav:                       nav,
		CurrentPath:               r.URL.Path,
		CSRFToken:                 security.MaskedCSRFTokenFromContext(r.Context()),
		SDSPAHead:                 sdspaHead,
		FlashSuccess:              r.URL.Query().Get("ok"),
		FlashError:                s.scrubKnownSecrets(orgID, "", sanitizeDisplayURL(r.URL.Query().Get("err"))),
		FormDraft:                 popSafeFormDraft(r),
		User:                      u,
		UserOrgs:                  userOrgs,
		ActiveOrg:                 activeOrg,
		ActiveMembership:          activeMem,
		Permissions:               perms,
		SetupFlow:                 flow,
		CurrentEnvironmentLabel:   curEnvLabel,
		CurrentEnvironmentTone:    curEnvTone,
		OnlineServerCount:         countOnlineServers(servers),
		HealthyEnvironmentCount:   countHealthyEnvs(envs),
		Memberships:               memberships,
		Projects:                  projects,
		Services:                  services,
		Environments:              envs,
		Servers:                   servers,
		Repositories:              repos,
		Secrets:                   secrets,
		Operations:                ops,
		OperationRows:             opRows,
		Releases:                  rels,
		ReleaseRows:               relRows,
		EnvironmentStatuses:       envStatuses,
		Backups:                   backups,
		AuditEvents:               filteredAudits,
		FrameworkRows:             fwRows,
		QualifiedFrameworkCount:   qualCnt,
		SelectableProfileCount:    selCnt,
		DeclaredProfileScopeCount: scopeCnt,
		TargetQualifiedCount:      qualCnt,
		EvaluatedTargetLabel:      evalTarget,
		ProfileTargetOptions:      targetOpts,
		ProfileDetail:             profDetail,
		ActiveBYOSKit:             activeKit,
		CommercialCatalog:         catalog,
		ActivePlan:                activePlan,
		TotalAuditCount:           totalAudits,
		DeniedAuditCount:          deniedAudits,
		SucceededOpCount:          succeededOps,
		FailedOpCount:             failedOps,
		AuditQuery:                auditQ,
		AuditOutcomeFilter:        outcomeFilter,
		DomainsTLS:                domainsTLS,
		Workers:                   workers,
		Schedules:                 schedules,
		EnvNames:                  envNames,
		PreviewEnvironments:       previewEnvs,
		HostTelemetry:             hostTelemetry,
		AlertWebhooks:             alertHooks,
		APITokens:                 apiTokens,
		MintedAPITokenRaw:         mintedTokRaw,
		MintedAPITokenName:        mintedTokName,
		MintedAPITokenRole:        mintedTokRole,
		TOTPSetup:                 totpSetup,
		MFARecoveryCodes:          mfaRecoveryCodes,
		OwnerCount:                ownerCount,
		LiveEnvLogs:               liveLogs,
		BackingServices:           backingViews,
		SMTPConfig:                smtpCfg,
		OutboundEmails:            outboundEmails,
		BillingGateway:            billingGateway,
		ProviderConnections:       provConns,
		S3Target:                  s3Target,
		PasskeyMgmt:               passkeyMgmt,
		EdgeShieldPolicies:        shieldPolicies,
		L4Routes:                  l4Routes,
		ReleaseTasks:              releaseTasks,
		UptimeProbes:              uptimeProbes,
		MetricsTokens:             metricsTokens,
		MintedMetricsTokenRaw:     mintedMetricsRaw,
		MintedMetricsTokenName:    mintedMetricsName,
		OpenMetricsScrapeURL:      scrapeURL,
		SSOConfigs:                ssoConfigs,
		SSOCallbackURL:            ssoCallbackURL,
		ReleaseAttestations:       releaseAttestations,
		StatusPageConfig:          statusPageCfg,
		PublicStatusURL:           pubStatusURL,
		RetentionPolicy:           retentionPol,
		CanaryPolicies:            canaryPolicies,
		CanaryByEnv:               canaryByEnv,
		SecretRotationPolicies:    secretRotPolicies,
		EdgeCachePolicies:         edgeCachePolicies,
		AuditChainSummary:         auditChainSum,
		FeatureFlags:              featureFlags,
		GuardrailPolicies:         guardrailPolicies,
		ApprovalRequests:          approvalRequests,
		TelemetryAnomalies:        telemetryAnomalies,
		TSDBSeriesCount:           tsSeriesCnt,
		TSDBSamplesTotal:          tsSamplesTot,
		ShadowMirrors:             shadowMirrors,
		WorkloadCronJobs:          workloadCronJobs,
		MeshIdentities:            meshIdentities,
		FinOpsBudget:              finOpsBudget,
		FinOpsReport:              finOpsReport,
		EdgeWAFPolicies:           edgeWAFPolicies,
		ResiliencePolicies:        resiliencePolicies,
		SchemaMigrations:          schemaMigrations,
		JITGrants:                 jitGrants,
		TracePolicies:             tracePolicies,
		WasmPlugins:               wasmPlugins,
		DriftRuns:                 driftRuns,
		PQCAttestations:           pqcAttestations,
		RaftClusters:              raftClusters,
		ChaosGameDays:             chaosGameDays,
		EgressPolicies:            egressPolicies,
		ProfileSnapshots:          profileSnapshots,
		GeoDNSPolicies:            geoDNSPolicies,
		EnclaveAttestations:       enclaveAttestations,
		CDCStream:                 cdcStream,
		AutoscalerPolicies:        autoscalerPolicies,
		PrivacyPipeline:           privacyPipeline,
		AdmissionPolicy:           admissionPolicy,
		CRDTMeshes:                crdtMeshes,
		SandboxProfiles:           sandboxProfiles,
		ZKPAudits:                 zkpAudits,
		ThresholdCeremonies:       thresholdCeremonies,
		WorkflowSagas:             workflowSagas,
		OLAPLakehouse:             olapLakehouse,
		FHEBlindLedger:            fheBlindLedger,
		WasmComponents:            wasmComponents,
		CausalIncidents:           causalIncidents,
		DualControlQuorums:        dualControlQuorums,
		ErasureVaults:             erasureVaults,
		BuchiSafetyChecks:         buchiSafetyChecks,
		PIRScreenings:             pirScreenings,
		SpotAuctions:              spotAuctions,
		TransparencyGossipAudits:  transparencyGossipAudits,
		PSICohortQueries:          psiCohortQueries,
		DigitalTwinRuns:           digitalTwinRuns,
		ReproducibilityReceipts:   reproReceipts,
		SMTReachabilityProofs:     smtReachabilityProofs,
		ORAMSecretReceipts:        oramSecretReceipts,
		WassersteinCanaryGates:    wassersteinCanaryGates,
		PetriRunbookCerts:         petriRunbookCerts,
		AbsInterpGuardrailProofs:  absInterpGuardrailProofs,
		GarbledSLAAuctions:        garbledSLAAuctions,
		SketchDDoSTelemetry:       sketchDDoSTelemetry,
		DatalogAuthzProofs:        datalogAuthzProofs,
		EGraphRoutingPlans:        egraphRoutingPlans,
		TimedAutoLeaseCerts:       timedAutoLeaseCerts,
		TDAPhaseAnomalies:         tdaPhaseAnomalies,
		SessionProtocolChecks:     sessionProtocolChecks,
		KATPacketProofs:           katPacketProofs,
		DDLHybridProofs:           ddlHybridProofs,
		MatrixProfileDiscords:     matrixProfileDiscords,
		SepLogicFrameProofs:       sepLogicFrameProofs,
		CICDependentProofs:        cicDependentProofs,
		CBFSafetyFilters:          cbfSafetyFilters,
		KoopmanForecasts:          koopmanForecasts,
		RelyGuaranteeProofs:       relyGuaranteeProofs,
		HoTTPushoutProofs:         hottPushoutProofs,
		RHMPCPlans:                rhmpcPlans,
		WaveletRGScans:            waveletRGScans,
		ChoreographyProofs:        choreographyProofs,
		LinearLogicProofs:         linearLogicProofs,
		HInfinitySyntheses:        hInfinitySyntheses,
		SheafCohomologyProofs:     sheafCohomologyProofs,
		HyperPropProofs:           hyperPropProofs,
		RelAlgProofs:              relAlgProofs,
		HJIReachProofs:            hjiReachProofs,
		RoughPathScans:            roughPathScans,
		VCGMechClearings:          vcgMechClearings,
		ByzQuorumProofs:           byzQuorumProofs,
		DPORProofs:                dporProofs,
		ConformalScans:            conformalScans,
		FarkasProofs:              farkasProofs,
		RamadgeProofs:             ramadgeProofs,
		SOSProofs:                 sosProofs,
		EProcessGates:             eProcessGates,
		CoalitionAllocations:      coalitionAllocations,
		PRISMMDPProofs:            prismMDPProofs,
		STLRobustScans:            stlRobustScans,
		HawkesScans:               hawkesScans,
		GaleShapleyMatches:        galeShapleyMatches,
		MeanFieldProofs:           meanFieldProofs,
		SNCBoundsProofs:           sncBoundsProofs,
		BeliefPropScans:           beliefPropScans,
		CVaRCapacityPlans:         cvarCapacityPlans,
		ZonotopeProofs:            zonotopeProofs,
		POMDPPlans:                pomdpPlans,
		WassersteinDROPlans:       wassersteinDROPlans,
		SubmodularPlacements:      submodularPlacements,
		MaxPlusProofs:             maxPlusProofs,
		CMDPPlans:                 cmdpPlans,
		CEGARProofs:               cegarProofs,
		MirrorProxPlans:           mirrorProxPlans,
		DriftPenaltyPlans:         driftPenaltyPlans,
		ParityGameProofs:          parityGameProofs,
		CFRRegretProofs:           cfrRegretProofs,
		SDFDataflowPlans:          sdfDataflowPlans,
		MeanPayoffProofs:          meanPayoffProofs,
		IntervalODEProofs:         intervalODEProofs,
		BlackwellPlans:            blackwellPlans,
		ConvexHullScans:           convexHullScans,
		DantzigWolfePlans:         dantzigWolfePlans,
		AumannCEPProofs:           aumannCEPProofs,
		KellyCriterionPlans:       kellyCriterionPlans,
		SinkhornBaryScans:         sinkhornBaryScans,
		BranchBoundPlans:          branchBoundPlans,
		PontryaginProofs:          pontryaginProofs,
		SteinVariationalPlans:     steinVariationalPlans,
		ViterbiHMMScans:           viterbiHMMScans,
		GittinsIndexSchedules:     gittinsIndexSchedules,
		BirkhoffVonProofs:         birkhoffVonProofs,
		WaldSequentialGates:       waldSequentialGates,
		KalmanUKFPlans:            kalmanUKFPlans,
		HungarianPlans:            hungarianPlans,
		LagrangianDualProofs:      lagrangianDualProofs,
		IsotonicRegScans:          isotonicRegScans,
		ThompsonSampPlans:         thompsonSampPlans,
		ADMMConvexPlans:           admmConvexPlans,
		EdmondsKarpProofs:         edmondsKarpProofs,
		BendersDecompPlans:        bendersDecompPlans,
		DualAveragingPlans:        dualAveragingPlans,
		BellmanFordProofs:         bellmanFordProofs,
		TarjanSCCProofs:           tarjanSCCProofs,
		EllipsoidProofs:           ellipsoidProofs,
		KaczmarzScans:             kaczmarzScans,
		FloydWarshallProofs:       floydWarshallProofs,
		BoruvkaProofs:             boruvkaProofs,
		SinkhornKnoppPlans:        sinkhornKnoppPlans,
		GomoryCutPlans:            gomoryCutPlans,
		AStarProofs:               aStarProofs,
		KruskalProofs:             kruskalProofs,
		ConjugateGradScans:        conjugateGradScans,
		KarmarkarPlans:            karmarkarPlans,
		DijkstraProofs:            dijkstraProofs,
		PrimProofs:                primProofs,
		GMRESScans:                gmresScans,
		ProximalGradPlans:         proximalGradPlans,
		SimplexProofs:             simplexProofs,
		PageRankProofs:            pageRankProofs,
		QRHouseholderScans:        qrHouseholderScans,
		NelderMeadPlans:           nelderMeadPlans,
		CholeskyProofs:            choleskyProofs,
		FordFulkersonProofs:       fordFulkersonProofs,
		LevinsonScans:             levinsonScans,
		SubgradientPlans:          subgradientPlans,
		EdmondsBlossomProofs:      edmondsBlossomProofs,
		JohnsonsAPSPProofs:        johnsonsAPSPProofs,
		MINRESScans:               minresScans,
		BrentPlans:                brentPlans,
		KuhnMunkresProofs:         kuhnMunkresProofs,
		GrahamScanProofs:          grahamScanProofs,
		ConjugateResidualScans:    conjugateResidualScans,
		FrankWolfeLPPlans:         frankWolfeLPPlans,
		TarjanBridgeProofs:        tarjanBridgeProofs,
		KargerMinCutProofs:        kargerMinCutProofs,
		SYMMLQScans:               symmlqScans,
		GoldenSectionPlans:        goldenSectionPlans,
		KosarajuSCCProofs:         kosarajuSCCProofs,
		JarvisMarchProofs:         jarvisMarchProofs,
		TFQMRScans:                tfqmrScans,
		ShubertPiyavskiiPlans:     shubertPiyavskiiPlans,
		EdmondsBranchingProofs:    edmondsBranchingProofs,
		MonotoneChainProofs:       monotoneChainProofs,
		CGSScans:                  cgsScans,
		MullerRootPlans:           mullerRootPlans,
		GabowSCCProofs:            gabowSCCProofs,
		ChanHullProofs:            chanHullProofs,
		QMRScans:                  qmrScans,
		HalleyRootPlans:           halleyRootPlans,
		TarjanLCAProofs:           tarjanLCAProofs,
		KirkpatrickSeidelProofs:   kirkpatrickSeidelProofs,
		IDRSScans:                 idrsScans,
		RidderRootPlans:           ridderRootPlans,
		BiconnectedProofs:         biconnectedProofs,
		QuickhullProofs:           quickhullProofs,
		BiCGScans:                 bicgScans,
		DekkerRootPlans:           dekkerRootPlans,
		EulerianProofs:            eulerianProofs,
		SPFAProofs:                spfaProofs,
		LSQRScans:                 lsqrScans,
		SteffensenPlans:           steffensenPlans,
		FloydCycleProofs:          floydCycleProofs,
		DialShortestProofs:        dialShortestProofs,
		LSMRScans:                 lsmrScans,
		IllinoisRootPlans:         illinoisRootPlans,
		AhoCorasickProofs:         ahoCorasickProofs,
		SplayTreeProofs:           splayTreeProofs,
		GCRScans:                  gcrScans,
		AitkenPlans:               aitkenPlans,
		KMPProofs:                 kmpProofs,
		TreapProofs:               treapProofs,
		BoyerMooreScans:           boyerMooreScans,
		RombergPlans:              rombergPlans,
		RabinKarpProofs:           rabinKarpProofs,
		SkipListProofs:            skipListProofs,
		ZAlgorithmScans:           zAlgorithmScans,
		SimpsonQuadPlans:          simpsonQuadPlans,
		HorspoolProofs:            horspoolProofs,
		AVLTreeProofs:             avlTreeProofs,
		SuffixAutomatonScans:      suffixAutomatonScans,
		GaussKronrodPlans:         gaussKronrodPlans,
		SundaySearchProofs:        sundaySearchProofs,
		RedBlackProofs:            redBlackProofs,
		TwoWayScans:               twoWayScans,
		ClenshawCurtisPlans:       clenshawCurtisPlans,
		ShiftOrProofs:             shiftOrProofs,
		PatriciaTrieProofs:        patriciaTrieProofs,
		BPlusTreeScans:            bPlusTreeScans,
		TanhSinhPlans:             tanhSinhPlans,
		BNDMProofs:                bndmProofs,
		AATreeProofs:              aaTreeProofs,
		KasaiScans:                kasaiScans,
		GaussLobattoPlans:         gaussLobattoPlans,
		GalilSeiferasProofs:       galilSeiferasProofs,
		ScapegoatTreeProofs:       scapegoatTreeProofs,
		UkkonenLCPScans:           ukkonenLCPScans,
		GaussRadauPlans:           gaussRadauPlans,
		ApostolicoProofs:          apostolicoProofs,
		WBTreeProofs:              wbTreeProofs,
		DC3SkewScans:              dc3SkewScans,
		FilonQuadPlans:            filonQuadPlans,
		ColussiProofs:             colussiProofs,
		LinkCutTreeProofs:         linkCutTreeProofs,
		LarssonSadakaneScans:      larssonSadakaneScans,
		GaussLaguerrePlans:        gaussLaguerrePlans,
		CrochemorePerrinProofs:    crochemorePerrinProofs,
		EulerTourTreeProofs:       eulerTourTreeProofs,
		ManberMyersScans:          manberMyersScans,
		GaussHermitePlans:         gaussHermitePlans,
		SimonStringsProofs:        simonStringsProofs,
		HeavyEdgePathProofs:       heavyEdgePathProofs,
		KarkkainenSandersScans:    karkkainenSandersScans,
		GaussJacobiPlans:          gaussJacobiPlans,
		GalilGiancarloProofs:      galilGiancarloProofs,
		TarjanVishkinProofs:       tarjanVishkinProofs,
		InducedSAScans:            inducedSAScans,
		GaussChebyshevPlans:       gaussChebyshevPlans,
		TurboBMProofs:             turboBMProofs,
		NagamochiProofs:           nagamochiProofs,
		DuvalScans:                duvalScans,
		FejerPlans:                fejerPlans,
		RaitaProofs:               raitaProofs,
		HaoOrlinProofs:            haoOrlinProofs,
		MainLorentzScans:          mainLorentzScans,
		NewtonCotesPlans:          newtonCotesPlans,
		BarycentricPlans:          barycentricPlans,
		SmithSearchProofs:         smithSearchProofs,
		KargerSteinProofs:         kargerSteinProofs,
		CrochemoreRepScans:        crochemoreRepScans,
		RemezPlans:                remezPlans,
		BerryRavindranProofs:      berryRavindranProofs,
		GusfieldProofs:            gusfieldProofs,
		KolpakovKucherovScans:     kolpakovKucherovScans,
		FloaterHormannPlans:       floaterHormannPlans,
		ZhuTakaokaProofs:          zhuTakaokaProofs,
		GoldbergTarjanProofs:      goldbergTarjanProofs,
		BannaiScans:               bannaiScans,
		AAAPlans:                  aaaPlans,
		FJSProofs:                 fjsProofs,
		NagamochiIbarakiProofs:    nagamochiIbarakiProofs,
		BoothScans:                boothScans,
		ThielePlans:               thielePlans,
		ReverseColussiProofs:      reverseColussiProofs,
		MatulaProofs:              matulaProofs,
		ShiloachVishkinScans:      shiloachVishkinScans,
		BulirschStoerPlans:        bulirschStoerPlans,
		TunedBMProofs:             tunedBMProofs,
		GabowMinCutProofs:         gabowMinCutProofs,
		JeuringScans:              jeuringScans,
		WynnEpsilonPlans:          wynnEpsilonPlans,
		ApostolicoGiancarloProofs: apostolicoGiancarloProofs,
		PadbergRaoProofs:          padbergRaoProofs,
		KMRScans:                  kmrScans,
		LevinUPlans:               levinUPlans,
		BCMProofs:                 bcmProofs,
		GoldbergRaoProofs:         goldbergRaoProofs,
		GusfieldTandemScans:       gusfieldTandemScans,
		WenigerPlans:              wenigerPlans,
		ColussiGalilProofs:        colussiGalilProofs,
		CherkasskyGoldbergProofs:  cherkasskyGoldbergProofs,
		SmythRunScans:             smythRunScans,
		BorweinPlans:              borweinPlans,
		CrochemoreRipostaProofs:   crochemoreRipostaProofs,
		OrlinMaxFlowProofs:        orlinMaxFlowProofs,
		FranekSmythScans:          franekSmythScans,
		HomeierPlans:              homeierPlans,
		TwoAlphabetProofs:         twoAlphabetProofs,
		KingRaoProofs:             kingRaoProofs,
		DeolindaLyndonScans:       deolindaLyndonScans,
		SidiWPlans:                sidiWPlans,
		CrochemoreRytterProofs:    crochemoreRytterProofs,
		PreflowPushProofs:         preflowPushProofs,
		BannaiStirlingScans:       bannaiStirlingScans,
		LevinUTransformPlans:      levinUTransformPlans,
		GalilAmirProofs:           galilAmirProofs,
		MKMFlowProofs:             mkmFlowProofs,
		KolpakovRunsScans:         kolpakovRunsScans,
		BrezinShanksPlans:         brezinShanksPlans,
		VishkinWitnessProofs:      vishkinWitnessProofs,
		KarzanovFlowProofs:        karzanovFlowProofs,
		MainLorentzRunsScans:      mainLorentzRunsScans,
		LubkinWPlans:              lubkinWPlans,
		ColeDuelProofs:            coleDuelProofs,
		CheriyanFlowProofs:        cheriyanFlowProofs,
		CrochemoreIliopoulosScans: crochemoreIliopoulosScans,
		WynnRhoPlans:              wynnRhoPlans,
		BreslauerDuelProofs:       breslauerDuelProofs,
		AhujaOrlinFlowProofs:      ahujaOrlinFlowProofs,
		BannaiKubicaScans:         bannaiKubicaScans,
		LevinUTransPlans:          levinUTransPlans,
		GalilParkProofs:           galilParkProofs,
		GabowScalingProofs:        gabowScalingProofs,
		BadkobehRunsScans:         badkobehRunsScans,
		SidiDTransPlans:           sidiDTransPlans,
		CrochemoreGalilProofs:     crochemoreGalilProofs,
		SleatorTarjanFlowProofs:   sleatorTarjanFlowProofs,
		IliopoulosRunsScans:       iliopoulosRunsScans,
		BrezinskiThielePlans:      brezinskiThielePlans,
		GasieniecGalilProofs:      gasieniecGalilProofs,
		GoldbergBlockingProofs:    goldbergBlockingProofs,
		RadoszewskiRunsScans:      radoszewskiRunsScans,
		BrezinskiEpsilonPlans:     brezinskiEpsilonPlans,
		KarpPrattProofs:           karpPrattProofs,
		CherkasskyBlockingProofs:  cherkasskyBlockingProofs,
		KubicaRunsScans:           kubicaRunsScans,
		GraggBulirschPlans:        graggBulirschPlans,
		SimonAutomatonProofs:      simonAutomatonProofs,
		OrlinScalingProofs:        orlinScalingProofs,
		FraenkelSquaresScans:      fraenkelSquaresScans,
		StoerNevillePlans:         stoerNevillePlans,
		CrochemoreLecroqProofs:    crochemoreLecroqProofs,
		AhujaOrlinRadixProofs:     ahujaOrlinRadixProofs,
		BannaiTandemScans:         bannaiTandemScans,
		LevinWenigerPlans:         levinWenigerPlans,
		ColussiHancartProofs:      colussiHancartProofs,
		GoldbergTarjanRadixProofs: goldbergTarjanRadixProofs,
		MainLorentzSquaresScans:   mainLorentzSquaresScans,
		BrezinskiLevinPlans:       brezinskiLevinPlans,
		ReverseFactorProofs:       reverseFactorProofs,
		OrlinLinMinCostProofs:     orlinLinMinCostProofs,
		ApostolicoPreparataScans:  apostolicoPreparataScans,
		FordSidiPlans:             fordSidiPlans,
		AllauzenRaffinotProofs:    allauzenRaffinotProofs,
		TardosMinCostProofs:       tardosMinCostProofs,
		StoyeGusfieldScans:        stoyeGusfieldScans,
		BrezinskiThetaPlans:       brezinskiThetaPlans,
		WuManberProofs:            wuManberProofs,
		OutOfKilterProofs:         outOfKilterProofs,
		ApostolicoBreslauerScans:  apostolicoBreslauerScans,
		OverholtProcessPlans:      overholtProcessPlans,
		CommentzWalterProofs:      commentzWalterProofs,
		KleinCycleCancelingProofs: kleinCycleCancelingProofs,
		CrochemoreRoutineScans:    crochemoreRoutineScans,
		LevinVTransPlans:          levinVTransPlans,
		BaezaYatesGonnetProofs:    baezaYatesGonnetProofs,
		BarahonaTardosProofs:      barahonaTardosProofs,
		MainLorentzMaxScans:       mainLorentzMaxScans,
		DrummondLevinPlans:        drummondLevinPlans,
		MyersBitVectorProofs:      myersBitVectorProofs,
		WeintraubCycleProofs:      weintraubCycleProofs,
		FraenkelSimpsonScans:      fraenkelSimpsonScans,
		HomeierJTransPlans:        homeierJTransPlans,
	}, true
}

func (s *Service) saveOrg(r *http.Request, org domain.Organization) {
	raw, _ := json.Marshal(org)
	_ = upsertRow(r.Context(), s.Core.DB, domain.TableOrgs, org.OrgID, map[string]string{
		"slug":        org.Slug,
		"record_json": string(raw),
	})
}

func (s *Service) redirectWithSafeFlash(w http.ResponseWriter, r *http.Request, basePath, orgID, envID, okMsg string, err error) {
	q := url.Values{}
	if orgID != "" {
		q.Set("org_id", orgID)
	}
	if err != nil {
		saveSafeFormDraft(r)
		q.Set("err", formatUserFacingError(s, orgID, envID, r.Form, err))
	} else if okMsg != "" {
		q.Set("ok", s.scrubKnownSecrets(orgID, envID, sanitizeDisplayURL(okMsg)))
	}
	http.Redirect(w, r, basePath+"?"+q.Encode(), http.StatusSeeOther)
}

func writeAPIError(w http.ResponseWriter, status int, err error) {
	_ = rawhttp.JSON(w, status, map[string]any{
		"ok":    false,
		"error": err.Error(),
	})
}

func mapStatus(err error) int {
	switch {
	case errors.Is(err, ErrUnauthenticated), errors.Is(err, ErrMFARequired), errors.Is(err, ErrInvalidMFACode):
		return http.StatusUnauthorized
	case errors.Is(err, ErrCrossTenantDenied), errors.Is(err, ErrInsufficientRole), errors.Is(err, ErrBootstrapTokenInvalid),
		errors.Is(err, auth.ErrSudoCredentialOwnerMismatch):
		return http.StatusForbidden
	case errors.Is(err, billing.ErrEntitlementExpired), errors.Is(err, billing.ErrPlanLimitReached):
		return http.StatusPaymentRequired
	case errors.Is(err, vcs.ErrWebhookSignatureBad), errors.Is(err, vcs.ErrSSRFDenied), errors.Is(err, ErrWebhookReplayWindowExpired), errors.Is(err, ErrAPITokenCIDRDenied):
		return http.StatusForbidden
	case errors.Is(err, queue.ErrConflictingJob), errors.Is(err, ErrBootstrapAlreadyDone), errors.Is(err, ErrIdempotencyConflict),
		errors.Is(err, ErrChangeFreezeActive), errors.Is(err, ErrPeerApprovalRequired), errors.Is(err, ErrQuorumUnavailable),
		errors.Is(err, ErrEnclaveAttestationBlocked), errors.Is(err, auth.ErrDualControlDistinctApproverRequired),
		errors.Is(err, ErrServerDetached), errors.Is(err, ErrServerRevoked):
		return http.StatusConflict
	case errors.Is(err, ErrNotFound), errors.Is(err, auth.ErrSudoUnknownCredential):
		return http.StatusNotFound
	default:
		return http.StatusBadRequest
	}
}
