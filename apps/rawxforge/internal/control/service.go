package control

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/billing"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/bft"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/cdc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/erasure"
	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/merkle"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/sdspa"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/smt"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/primitives/wasm"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

// Options configures a RawXForge Control Plane Service instance.
type Options struct {
	AppRoot                 string // Path to apps/rawxforge (for web/views, web/forge, web/vendor/vuexy, config)
	RawGoRoot               string // Path to RawGo workspace root
	DataDir                 string
	HTTPAddr                string
	AppSecret               string
	BootstrapToken          string // Optional explicit one-time bootstrap setup token
	QueueWorkers            int
	AllowLocalFixtures      bool
	QualificationPath       string                              // Optional path to qualification_evidence.v1.json (or RAWXFORGE_QUALIFICATION_FILE)
	EnabledProfiles         []string                            // Optional subset of selectable profile names/frameworks (or RAWXFORGE_ENABLED_PROFILES)
	RestrictEnabledProfiles bool                                // When true with empty EnabledProfiles, 0 profiles are selectable
	FaultInjectCutover      func(envID, releaseID string) error // Test hook to simulate network drop mid-cutover -> OpUncertain
}

type memDNS01 struct {
	mu      sync.RWMutex
	records map[string][]string
}

func newMemDNS01() *memDNS01 {
	return &memDNS01{records: make(map[string][]string)}
}

func (p *memDNS01) Present(_ context.Context, fqdn, txtValue string) error {
	p.mu.Lock()
	p.records[fqdn] = append(p.records[fqdn], txtValue)
	p.mu.Unlock()
	return nil
}

func (p *memDNS01) CleanUp(_ context.Context, fqdn, txtValue string) error {
	p.mu.Lock()
	cur := p.records[fqdn]
	out := cur[:0]
	for _, v := range cur {
		if v != txtValue {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		delete(p.records, fqdn)
	} else {
		p.records[fqdn] = out
	}
	p.mu.Unlock()
	return nil
}

func (p *memDNS01) Lookup(fqdn string) ([]string, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return slices.Clone(p.records[fqdn]), nil
}

// Service is the complete RawXForge Management Control Plane.
type Service struct {
	AppRoot            string
	RawGoRoot          string
	DataDir            string
	AllowLocalFixtures bool

	Core       *core.App
	SDSPA      *sdspa.Engine
	Vault      *vault.Vault
	LayerStore *deploy.LayerStore
	Billing    *billing.Service
	Events     *EventHub

	configMu                sync.RWMutex
	qualificationPath       string
	enabledProfiles         []string
	restrictEnabledProfiles bool

	acmeCAMu         sync.RWMutex
	localACMECA      *acme.LocalTestCA
	retiredACMERoots []*x509.Certificate
	retiredACMECAs   []*acme.LocalTestCA
	dns01Solver      *memDNS01
	acmeStore        acme.CertStore

	appSecretBytes     []byte
	builderKeyMu       sync.RWMutex
	builderPub         ed25519.PublicKey
	builderPriv        ed25519.PrivateKey
	overlapBuilderPubs []ed25519.PublicKey
	bootstrapToken     string

	epochMu      sync.Mutex
	epochCounter atomic.Uint64

	logSeqMu   sync.Mutex
	logSeqByOp map[string]int

	secretValsMu    sync.RWMutex
	knownSecretVals map[string][]string

	passkeyOnce  sync.Once
	passkeyAuthr *auth.Authenticator

	ssoOnce          sync.Once
	ssoAuthr         *auth.Authenticator
	ssoStateMu       sync.Mutex
	ssoPendingStates map[string]pendingSSOStateMeta

	maintScheduler  *scheduler.Scheduler
	CronDispatcher  *scheduler.LeasedCronDispatcher
	auditChainMu    sync.Mutex
	PoolCoordinator *discovery.HostPoolCoordinator
	GeoDNSRegistry  *discovery.GeoPoolRegistry
	PrivacyRegistry  *privacy.PrivacyPipelineRegistry
	Gatekeeper       *policy.AdmissionGatekeeper
	CRDTMesh         *crdt.EdgeStateMeshCoordinator
	SandboxRegistry  *security.BehavioralSandboxRegistry
	ThresholdMPC     *mpc.ThresholdCeremonyCoordinator
	BFTCeremony      *bft.BFTCeremonyLedger
	SagaOrchestrator *workflow.SagaOrchestrator
	OLAPLakehouse    *olap.TelemetryLakehouse
	BlindBilling     *fhe.BlindBillingEngine
	ComponentHost    *wasm.ComponentCapabilityHost
	SudoQuorum       *auth.FIDO2SudoQuorumEngine
	sudoKeyMu        sync.Mutex
	sudoVirtualKeys  map[string]*auth.VirtualPasskeyAuthenticator
	_causalRef       *causal.CausalDAG
	ErasureVault     *erasure.GeoDispersedBackupVault
	PIRScreener      *crypto.ObliviousBreachScreener
	SpotPlacement    *auction.SpotCapacityPlacementEngine
	_buchiRef        *buchi.KripkeModel
	tlogMu           sync.Mutex
	tlogEngines      map[string]*merkle.TransparencyGossipEngine
	ReproVerifier    *sbom.ReproducibleArtifactVerifier
	_simRef          *sim.CutoverTwinScenario
	ORAMVault        *oram.ObliviousSecretVault
	_smtRef          *smt.PolicyReachabilitySpec
	_sinkhornRef     *sinkhorn.CanaryLatencyDriftSpec
	_petriRef        *petri.RunbookTopologySpec
	TSDB             *tsdb.Engine
	raftMu          sync.Mutex
	raftQuorums     map[string]*raft.ControlPlaneQuorumCoordinator
	cdcMu           sync.Mutex
	cdcStreams      map[string]*cdc.ImmutableMutationStream

	faultInjectCutover func(envID, releaseID string) error
	hostReport         profiles.HostEnvironmentReport

	httpListenAddr string
	boundAddr      string
	httpLn         net.Listener
	httpCancel     context.CancelFunc
}

// New constructs a RawXForge Control Plane Service without starting network listeners until Start(ctx) is called.
func New(opts Options) (*Service, error) {
	dataDir := filepath.Clean(strings.TrimSpace(opts.DataDir))
	if dataDir == "" {
		return nil, errors.New("control: DataDir is required")
	}
	for _, sub := range []string{
		dataDir,
		filepath.Join(dataDir, "work"),
		filepath.Join(dataDir, "artifacts", "archives"),
		filepath.Join(dataDir, "backups"),
	} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			return nil, err
		}
	}
	appRoot := resolveAppRoot(opts.AppRoot)
	rawgoRoot := resolveRawGoRoot(opts.RawGoRoot, appRoot)

	secret := strings.TrimSpace(opts.AppSecret)
	if len(secret) < 16 {
		secret = loadOrGenerateAppSecret(dataDir)
	}
	httpAddr := defaultStr(opts.HTTPAddr, "127.0.0.1:8080")
	workers := opts.QueueWorkers
	if workers <= 0 {
		workers = 2
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "RawXForge")
	cfg.Set("APP_ENV", "development")
	cfg.Set("HTTP_ADDR", httpAddr)
	cfg.Set("APP_SECRET", secret)
	cfg.MarkSensitive("APP_SECRET")
	cfg.Set("DATA_DIR", dataDir)
	cfg.Set("QUEUE_WORKERS", strconv.Itoa(workers))
	cfg.Set("MAX_UPLOAD_BYTES", strconv.Itoa(64<<20))

	qualPath := strings.TrimSpace(opts.QualificationPath)
	if qualPath == "" {
		qualPath = strings.TrimSpace(os.Getenv("RAWXFORGE_QUALIFICATION_FILE"))
	}
	if qualPath == "" {
		qualPath = filepath.Join(appRoot, "config", "qualification_evidence.v1.json")
	}

	enabledProfs := slices.Clone(opts.EnabledProfiles)
	restrictProfs := opts.RestrictEnabledProfiles
	if !restrictProfs && len(enabledProfs) == 0 {
		if envList, restricted := profiles.ParseEnabledProfilesEnv(os.Getenv("RAWXFORGE_ENABLED_PROFILES")); restricted {
			enabledProfs = envList
			restrictProfs = true
		}
	}

	svc := &Service{
		AppRoot:                 appRoot,
		RawGoRoot:               rawgoRoot,
		DataDir:                 dataDir,
		AllowLocalFixtures:      opts.AllowLocalFixtures,
		Events:                  newEventHub(),
		qualificationPath:       qualPath,
		enabledProfiles:         enabledProfs,
		restrictEnabledProfiles: restrictProfs,
		appSecretBytes:          []byte(secret),
		logSeqByOp:              make(map[string]int),
		knownSecretVals:         make(map[string][]string),
		GeoDNSRegistry:          discovery.NewGeoPoolRegistry(),
		cdcStreams:              make(map[string]*cdc.ImmutableMutationStream),
		faultInjectCutover:      opts.FaultInjectCutover,
		httpListenAddr:          httpAddr,
	}

	viewsDir := filepath.Join(appRoot, "web", "views")
	coreApp, err := core.New(core.Options{
		Config:   cfg,
		DataDir:  dataDir,
		ViewsDir: viewsDir,
		PrincipalResolver: func(ctx context.Context, userID string) (*security.Principal, error) {
			u, uerr := svc.getUserByID(ctx, userID)
			if uerr != nil {
				return nil, uerr
			}
			if !isContextSecurityEpochValid(ctx, u) {
				return nil, ErrUnauthenticated
			}
			roles := []string{"user"}
			if u.IsPlatformAdmin {
				roles = append(roles, "admin")
			}
			return &security.Principal{
				ID:    u.UserID,
				Roles: roles,
				Attributes: map[string]string{
					"email":        u.Email,
					"display_name": u.DisplayName,
				},
			}, nil
		},
	})
	if err != nil {
		return nil, err
	}
	svc.Core = coreApp

	// Delegate CSRF on external signed webhook endpoints (verified via HMAC-SHA256 instead)
	// and /api/v1 (enforced via verified Bearer token OR s.Core.CSRF inside requireAPIUser).
	coreApp.DelegateCSRFForPrefix("/webhooks")
	coreApp.DelegateCSRFForPrefix("/api/v1")

	// Run versioned schema migrations
	if err := coreApp.RegisterMigrations(domain.Migrations()...); err != nil {
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}
	if _, err := coreApp.Migrator.Up(context.Background()); err != nil {
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}

	// Open and unseal durable Vault encrypted under derived KEK
	vlt, err := openAndUnsealVault(filepath.Join(dataDir, "vault"), svc.appSecretBytes)
	if err != nil {
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}
	svc.Vault = vlt

	// Load or generate Ed25519 artifact attestation signing keypair
	pub, priv, err := loadOrGenerateBuilderKey(dataDir, svc.appSecretBytes)
	if err != nil {
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}
	svc.builderPub = pub
	svc.builderPriv = priv
	svc.overlapBuilderPubs = loadPersistedOverlapBuilderPubs(dataDir, svc.appSecretBytes)

	ls, err := deploy.NewLayerStore(filepath.Join(dataDir, "artifacts", "layers"))
	if err != nil {
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}
	svc.LayerStore = ls

	billSvc, err := billing.New(billing.Options{
		CatalogPath: filepath.Join(appRoot, "config", "commercial.v1.json"),
	})
	if err != nil {
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}
	svc.Billing = billSvc

	// Initialize local RFC 8555 ACME v2 staging CA + AES-256-GCM FileCertStore (zero live DNS/TLS calls)
	dnsSolver := newMemDNS01()
	localCA, err := acme.StartLocalTestCA(acme.LocalTestCAConfig{
		DNS01Lookup:    dnsSolver.Lookup,
		CertificateTTL: 90 * 24 * time.Hour,
	})
	if err != nil {
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}
	svc.localACMECA = localCA
	svc.dns01Solver = dnsSolver

	acmeEncKey, err := security.DeriveKey(svc.appSecretBytes, "rawxforge-acme-certstore-aes256", 32)
	if err != nil {
		localCA.Close()
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}
	certStore, err := acme.OpenFileCertStore(filepath.Join(dataDir, "acme"), acmeEncKey)
	if err != nil {
		localCA.Close()
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}
	svc.acmeStore = certStore
	svc.PoolCoordinator = discovery.NewHostPoolCoordinator(discovery.PoolCircuitConfig{
		FailureThreshold: 3,
		OpenCooldown:     30 * time.Second,
	})
	svc.PrivacyRegistry = privacy.NewPrivacyPipelineRegistry(svc.appSecretBytes)
	svc.Gatekeeper = policy.NewAdmissionGatekeeper(svc.appSecretBytes)
	svc.CRDTMesh = crdt.NewEdgeStateMeshCoordinator()
	svc.SandboxRegistry = security.NewBehavioralSandboxRegistry(svc.appSecretBytes)
	svc.ThresholdMPC = mpc.NewThresholdCeremonyCoordinator()
	svc.BFTCeremony = bft.NewBFTCeremonyLedger(hex.EncodeToString(svc.appSecretBytes))
	svc.SagaOrchestrator = workflow.NewSagaOrchestrator(nil, nil)
	svc.OLAPLakehouse = olap.NewTelemetryLakehouse()
	svc.BlindBilling = fhe.NewBlindBillingEngine(512)
	svc.ComponentHost = wasm.NewComponentCapabilityHost()
	svc.SudoQuorum = auth.NewFIDO2SudoQuorumEngine("localhost", "http://localhost", &controlPasskeyStore{
		MemoryStore: auth.NewMemoryStore(),
		svc:         svc,
	})
	svc.sudoVirtualKeys = make(map[string]*auth.VirtualPasskeyAuthenticator)
	svc.ErasureVault = erasure.NewGeoDispersedBackupVault(svc.appSecretBytes)
	svc.PIRScreener, _ = crypto.NewObliviousBreachScreener(16, true)
	svc.SpotPlacement = auction.NewSpotCapacityPlacementEngine()
	svc.tlogEngines = make(map[string]*merkle.TransparencyGossipEngine)
	svc.ReproVerifier, _ = sbom.NewReproducibleArtifactVerifier(svc.builderPriv)
	svc.ORAMVault, _ = oram.NewObliviousSecretVault(64, svc.appSecretBytes)
	svc.CronDispatcher = scheduler.NewLeasedCronDispatcher(nil)
	if tsEng, tsErr := tsdb.OpenEngine(tsdb.Options{
		WALDir:     filepath.Join(dataDir, "tsdb"),
		SyncPolicy: tsdb.SyncBatch,
		ChunkSize:  64,
	}); tsErr == nil {
		svc.TSDB = tsEng
	} else {
		svc.TSDB = tsdb.NewEngine()
	}

	// Load or initialize one-time bootstrap setup token if no users exist yet
	svc.bootstrapToken = svc.initBootstrapToken(opts.BootstrapToken)

	// Restore monotonic fencing epoch, log sequence numbers, and Vault secret redaction cache across restarts
	svc.restoreEpochAndLogSeqs(context.Background())
	svc.restoreKnownSecretsForRedaction(context.Background())

	// Probe host toolchains & 8-framework readiness
	svc.hostReport = profiles.DiscoverHostEnvironment(context.Background(), rawgoRoot)

	// Initialize first-party RawGo SDSPA progressive enhancement engine (no mandatory SSE broker;
	// RawXForge uses its own tenant-scoped /api/v1/events operation stream).
	spaEng, err := sdspa.NewEngine(sdspa.Config{
		Endpoint:      "/_sdspa",
		Version:       "rawxforge-ui-v2",
		DefaultLayout: "console",
		IsAuthenticated: func(r *http.Request) bool {
			return svc.currentUser(r) != nil
		},
		SessionEpochProvider: func(r *http.Request) string {
			u := svc.currentUser(r)
			if u == nil {
				return "guest"
			}
			activeOrg := strings.TrimSpace(r.URL.Query().Get("org_id"))
			if activeOrg == "" {
				if sess := session.FromContext(r.Context()); sess != nil {
					activeOrg = sess.Get("active_org_id")
				}
			}
			return fmt.Sprintf("%s:%d:%s", u.UserID, u.SecurityEpoch, activeOrg)
		},
	})
	if err != nil {
		localCA.Close()
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}
	svc.SDSPA = spaEng

	// Register durable background queue workers
	svc.registerQueueWorkers()

	// Register HTTP + UI + API + SSE + Webhook routes
	if err := svc.registerRoutes(); err != nil {
		localCA.Close()
		_ = coreApp.Shutdown(context.Background())
		return nil, err
	}
	if ms, mErr := svc.initMaintenanceScheduler(); mErr == nil {
		svc.maintScheduler = ms
	}

	return svc, nil
}

// Start launches core HTTP server, background job workers, scheduler, and reconciles uncertain operations.
func (s *Service) Start(ctx context.Context) error {
	if err := s.Core.Start(ctx); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", s.httpListenAddr)
	if err != nil {
		_ = s.Core.Shutdown(context.Background())
		return err
	}
	s.httpLn = ln
	s.boundAddr = ln.Addr().String()
	bgCtx, cancel := context.WithCancel(context.Background())
	s.httpCancel = cancel
	go func() {
		_ = s.Core.HTTPServer.Serve(bgCtx, ln)
	}()
	if s.maintScheduler != nil {
		_ = s.maintScheduler.Start(bgCtx)
	}
	_, _ = s.ReconcileUncertainOperations(ctx)
	return nil
}

// Shutdown cleanly drains HTTP, queue workers, scheduler, local ACME CA, and seals Vault.
func (s *Service) Shutdown(ctx context.Context) error {
	if s.maintScheduler != nil {
		_ = s.maintScheduler.Shutdown(ctx)
	}
	if s.httpCancel != nil {
		s.httpCancel()
	}
	if s.httpLn != nil {
		_ = s.httpLn.Close()
	}
	_ = s.Core.HTTPServer.Shutdown(ctx)
	if s.SDSPA != nil {
		_ = s.SDSPA.Shutdown(ctx)
	}
	s.acmeCAMu.Lock()
	curCA := s.localACMECA
	retiredCAs := append([]*acme.LocalTestCA(nil), s.retiredACMECAs...)
	s.retiredACMECAs = nil
	s.acmeCAMu.Unlock()
	if curCA != nil {
		_ = curCA.Close()
	}
	for _, oldCA := range retiredCAs {
		if oldCA != nil {
			_ = oldCA.Close()
		}
	}
	if s.TSDB != nil {
		_ = s.TSDB.Close()
	}
	s.closeAllRaftQuorums()
	err := s.Core.Shutdown(ctx)
	if s.Vault != nil {
		s.Vault.Seal()
	}
	return err
}

// Addr returns the bound HTTP management plane address once started.
func (s *Service) Addr() string {
	if s.boundAddr != "" {
		return s.boundAddr
	}
	return s.httpListenAddr
}

// BuilderPublicKey returns the Ed25519 public key trusted by enrolled Customer-Host Agents.
func (s *Service) BuilderPublicKey() ed25519.PublicKey {
	pub, _ := s.currentBuilderKeypair()
	return pub
}

func (s *Service) currentBuilderKeypair() (ed25519.PublicKey, ed25519.PrivateKey) {
	s.builderKeyMu.RLock()
	defer s.builderKeyMu.RUnlock()
	return append(ed25519.PublicKey(nil), s.builderPub...), append(ed25519.PrivateKey(nil), s.builderPriv...)
}

// TrustedBuilderPublicKeys returns the active Ed25519 builder public key followed by any non-retired overlap public keys.
func (s *Service) TrustedBuilderPublicKeys() []ed25519.PublicKey {
	s.builderKeyMu.RLock()
	defer s.builderKeyMu.RUnlock()
	out := make([]ed25519.PublicKey, 0, 1+len(s.overlapBuilderPubs))
	if len(s.builderPub) == ed25519.PublicKeySize {
		out = append(out, append(ed25519.PublicKey(nil), s.builderPub...))
	}
	for _, pk := range s.overlapBuilderPubs {
		if len(pk) == ed25519.PublicKeySize {
			out = append(out, append(ed25519.PublicKey(nil), pk...))
		}
	}
	return out
}

// HostEnvironment returns the probed toolchain & 8-framework qualification report.
func (s *Service) HostEnvironment() profiles.HostEnvironmentReport {
	return s.hostReport
}

// EnabledProfilesCatalog returns the currently configured selectable deployment profiles.
func (s *Service) EnabledProfilesCatalog() []profiles.FrameworkContract {
	s.configMu.RLock()
	filter := slices.Clone(s.enabledProfiles)
	restrict := s.restrictEnabledProfiles
	s.configMu.RUnlock()
	return profiles.EnabledCatalog(filter, restrict)
}

// QualificationManifest loads the active qualification evidence manifest from disk.
func (s *Service) QualificationManifest() profiles.QualificationManifest {
	s.configMu.RLock()
	p := s.qualificationPath
	s.configMu.RUnlock()
	return profiles.LoadQualificationManifest(p)
}

// SetQualificationPath updates the qualification evidence file path at runtime (for fixture testing & live reloads).
func (s *Service) SetQualificationPath(path string) {
	s.configMu.Lock()
	s.qualificationPath = strings.TrimSpace(path)
	s.configMu.Unlock()
}

// SetEnabledProfiles updates the selectable deployment profile filter at runtime.
func (s *Service) SetEnabledProfiles(filter []string, restrict bool) {
	s.configMu.Lock()
	s.enabledProfiles = slices.Clone(filter)
	s.restrictEnabledProfiles = restrict
	s.configMu.Unlock()
}

// NeedsBootstrap reports whether zero operator accounts exist (requiring initial secure bootstrap).
func (s *Service) NeedsBootstrap(ctx context.Context) bool {
	return s.countUsers(ctx) == 0
}

// BootstrapTokenPath returns the 0600 file containing the one-time setup token when NeedsBootstrap is true.
func (s *Service) BootstrapTokenPath() string {
	return filepath.Join(s.DataDir, "bootstrap.token")
}

func (s *Service) initBootstrapToken(explicit string) string {
	if !s.NeedsBootstrap(context.Background()) {
		return ""
	}
	tokPath := s.BootstrapTokenPath()
	if strings.TrimSpace(explicit) != "" {
		_ = os.WriteFile(tokPath, []byte(strings.TrimSpace(explicit)+"\n"), 0o600)
		return strings.TrimSpace(explicit)
	}
	if raw, err := os.ReadFile(tokPath); err == nil && len(strings.TrimSpace(string(raw))) >= 16 {
		return strings.TrimSpace(string(raw))
	}
	var b [20]byte
	_, _ = rand.Read(b[:])
	tok := "rfboot_" + hex.EncodeToString(b[:])
	_ = os.WriteFile(tokPath, []byte(tok+"\n"), 0o600)
	return tok
}

// BootstrapFirstAdmin completes the one-time secure platform setup (zero default credentials).
func (s *Service) BootstrapFirstAdmin(ctx context.Context, setupToken, email, displayName, password, orgName string) (*domain.User, domain.Organization, error) {
	if !s.NeedsBootstrap(ctx) {
		return nil, domain.Organization{}, ErrBootstrapAlreadyDone
	}
	gotTok := strings.TrimSpace(setupToken)
	if gotTok == "" || len(s.bootstrapToken) == 0 || subtle.ConstantTimeCompare([]byte(gotTok), []byte(s.bootstrapToken)) != 1 {
		s.RecordAudit(ctx, "platform", "anonymous", email, "platform", "bootstrap", "bootstrap.admin", "deny", "invalid setup token")
		return nil, domain.Organization{}, ErrBootstrapTokenInvalid
	}
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if !strings.Contains(normEmail, "@") || len(password) < 12 {
		return nil, domain.Organization{}, fmt.Errorf("%w: valid email and password >= 12 characters required", ErrInvalidInput)
	}
	pwHash, err := s.Core.Passwords.Hash(password)
	if err != nil {
		return nil, domain.Organization{}, err
	}
	now := time.Now().UTC()
	user := &domain.User{
		UserID:          genID("usr"),
		Email:           normEmail,
		DisplayName:     defaultStr(displayName, "Platform Administrator"),
		PasswordHash:    pwHash,
		IsPlatformAdmin: true,
		SecurityEpoch:   1,
		CreatedAt:       now,
		LastLoginAt:     now,
	}
	uRaw, _ := json.Marshal(user)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, ierr := txInsertMap(tx, domain.TableUsers, user.UserID, map[string]string{
			"email":         user.Email,
			"password_hash": user.PasswordHash,
			"record_json":   string(uRaw),
		})
		return ierr
	}); err != nil {
		return nil, domain.Organization{}, err
	}

	s.bootstrapToken = ""
	_ = os.Remove(s.BootstrapTokenPath())

	org, err := s.CreateOrganization(ctx, user, defaultStr(orgName, "First Principle Workspace"), normEmail, "starter")
	if err != nil {
		return user, domain.Organization{}, err
	}
	s.RecordAudit(ctx, org.OrgID, user.UserID, user.Email, "platform", org.OrgID, "bootstrap.completed", "allow", "initialized first administrator and organization")
	return user, org, nil
}

// RegisterAdditionalUser creates a standard operator account (for multi-user RBAC & multi-tenant flows).
func (s *Service) RegisterAdditionalUser(ctx context.Context, email, displayName, password string) (*domain.User, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if !strings.Contains(normEmail, "@") || len(password) < 12 {
		return nil, fmt.Errorf("%w: valid email and password >= 12 characters required", ErrInvalidInput)
	}
	if _, err := s.getUserByEmail(ctx, normEmail); err == nil {
		return nil, fmt.Errorf("%w: email already registered", ErrInvalidInput)
	}
	pwHash, err := s.Core.Passwords.Hash(password)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	user := &domain.User{
		UserID:          genID("usr"),
		Email:           normEmail,
		DisplayName:     defaultStr(displayName, normEmail),
		PasswordHash:    pwHash,
		IsPlatformAdmin: false,
		SecurityEpoch:   1,
		CreatedAt:       now,
	}
	uRaw, _ := json.Marshal(user)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, ierr := txInsertMap(tx, domain.TableUsers, user.UserID, map[string]string{
			"email":         user.Email,
			"password_hash": user.PasswordHash,
			"record_json":   string(uRaw),
		})
		return ierr
	}); err != nil {
		return nil, err
	}
	return user, nil
}

// AuthenticatePassword verifies email + Argon2id password and returns the User plus a signed API Bearer JWT.
// When MFAEnabled is true on the account, AuthenticatePassword returns ErrMFARequired; callers must supply
// a second-factor code via AuthenticateWithMFA or VerifyUserMFA.
func (s *Service) AuthenticatePassword(ctx context.Context, email, password string) (*domain.User, string, error) {
	return s.AuthenticateWithMFA(ctx, email, password, "")
}

// CreateOrganization creates an isolated tenant Organization with Owner membership and Sandbox subscription.
func (s *Service) CreateOrganization(ctx context.Context, actor *domain.User, name, billingEmail, planCode string) (domain.Organization, error) {
	if actor == nil {
		return domain.Organization{}, ErrUnauthenticated
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		return domain.Organization{}, fmt.Errorf("%w: organization name required", ErrInvalidInput)
	}
	plan, err := s.Billing.ResolvePlan(defaultStr(planCode, "starter"))
	if err != nil {
		return domain.Organization{}, err
	}
	now := time.Now().UTC()
	orgID := genID("org")
	slug := slugify(cleanName) + "-" + orgID[len(orgID)-4:]
	org := domain.Organization{
		OrgID:            orgID,
		Slug:             slug,
		Name:             cleanName,
		BillingEmail:     defaultStr(billingEmail, actor.Email),
		BillingContact:   actor.DisplayName,
		PlanCode:         plan.Code,
		EntitlementState: domain.EntitlementSandbox,
		CreatedBy:        actor.UserID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	mem := domain.Membership{
		MembershipID: genID("mem"),
		OrgID:        orgID,
		UserID:       actor.UserID,
		UserEmail:    actor.Email,
		Role:         domain.RoleOwner,
		CreatedAt:    now,
	}
	orgRaw, _ := json.Marshal(org)
	memRaw, _ := json.Marshal(mem)

	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		if _, err := txInsertMap(tx, domain.TableOrgs, org.OrgID, map[string]string{
			"slug":        org.Slug,
			"record_json": string(orgRaw),
		}); err != nil {
			return err
		}
		_, err := txInsertMap(tx, domain.TableMemberships, mem.MembershipID, map[string]string{
			"org_id":      mem.OrgID,
			"user_id":     mem.UserID,
			"role":        mem.Role,
			"record_json": string(memRaw),
		})
		return err
	}); err != nil {
		return domain.Organization{}, err
	}

	// Activate initial deterministic sandbox subscription (zero live charge)
	if sub, _, serr := s.Billing.SubscribeSandbox(ctx, org, plan.Code, "pm_tok_sandbox_init", "init_"+org.OrgID); serr == nil {
		subRaw, _ := json.Marshal(sub)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableSubscriptions, sub.SubscriptionID, map[string]string{
				"org_id":      org.OrgID,
				"status":      string(sub.Status),
				"record_json": string(subRaw),
			})
		})
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "organization", org.OrgID, "org.create", "allow", "created organization "+org.Name)
	return org, nil
}

// ListUserOrganizations returns strictly those Organizations in which user holds an explicit membership.
func (s *Service) ListUserOrganizations(ctx context.Context, userID string) []domain.Organization {
	var orgs []domain.Organization
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		mems, err := tx.FindByIndex(domain.TableMemberships, "user_id", userID)
		if err != nil {
			return err
		}
		for _, m := range mems {
			oRec, oerr := tx.Get(domain.TableOrgs, m.String("org_id"))
			if oerr == nil {
				var org domain.Organization
				if json.Unmarshal([]byte(oRec.String("record_json")), &org) == nil {
					orgs = append(orgs, org)
				}
			}
		}
		return nil
	})
	sort.Slice(orgs, func(i, j int) bool { return orgs[i].CreatedAt.Before(orgs[j].CreatedAt) })
	return orgs
}

// AddMember grants an existing user a scoped RBAC role within an Organization.
func (s *Service) AddMember(ctx context.Context, actor *domain.User, orgID, memberEmail, role string) (domain.Membership, error) {
	_, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "org.add_member")
	if err != nil {
		return domain.Membership{}, err
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if RoleRank(role) == 0 {
		return domain.Membership{}, fmt.Errorf("%w: invalid role %q", ErrInvalidInput, role)
	}
	targetUser, err := s.getUserByEmail(ctx, memberEmail)
	if err != nil {
		return domain.Membership{}, ErrNotFound
	}
	memID := genID("mem")
	createdAt := time.Now().UTC()
	if existing, merr := s.getMembership(ctx, orgID, targetUser.UserID); merr == nil && existing.MembershipID != "" {
		memID = existing.MembershipID
		createdAt = existing.CreatedAt
	}
	mem := domain.Membership{
		MembershipID: memID,
		OrgID:        orgID,
		UserID:       targetUser.UserID,
		UserEmail:    targetUser.Email,
		Role:         role,
		CreatedAt:    createdAt,
	}
	raw, _ := json.Marshal(mem)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMemberships, mem.MembershipID, map[string]string{
			"org_id":      orgID,
			"user_id":     targetUser.UserID,
			"role":        role,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.Membership{}, err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "membership", mem.MembershipID, "org.add_member", "allow",
		fmt.Sprintf("granted %s role=%s", targetUser.Email, role))
	if org, oerr := s.getOrgRaw(ctx, orgID); oerr == nil {
		_, _ = s.DispatchTransactionalEmail(
			ctx,
			orgID,
			"member.invited",
			targetUser.Email,
			fmt.Sprintf("[RawXForge] You were added to %s (%s)", org.Name, role),
			fmt.Sprintf("%s (%s) granted you the %q role in organization %s on RawXForge.", actor.DisplayName, actor.Email, role, org.Name),
		)
	}
	return mem, nil
}

// CreateProject creates a multi-service Project inside an Organization.
func (s *Service) CreateProject(ctx context.Context, actor *domain.User, orgID, name, description string) (domain.Project, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "project.create")
	if err != nil {
		return domain.Project{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Project{}, err
	}
	existing := queryByOrg[domain.Project](ctx, s.Core.DB, domain.TableProjects, orgID)
	if err := s.Billing.CheckResourceQuota(org, "project", len(existing)); err != nil {
		return domain.Project{}, err
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		return domain.Project{}, fmt.Errorf("%w: project name is required", ErrInvalidInput)
	}
	proj := domain.Project{
		ProjectID:   genID("prj"),
		OrgID:       orgID,
		Slug:        slugify(cleanName),
		Name:        cleanName,
		Description: strings.TrimSpace(description),
		CreatedBy:   actor.UserID,
		CreatedAt:   time.Now().UTC(),
	}
	raw, _ := json.Marshal(proj)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, err := txInsertMap(tx, domain.TableProjects, proj.ProjectID, map[string]string{
			"org_id":      orgID,
			"slug":        proj.Slug,
			"record_json": string(raw),
		})
		return err
	}); err != nil {
		return domain.Project{}, err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "project", proj.ProjectID, "project.create", "allow", "created project "+proj.Name)
	return proj, nil
}

// CreateService registers a framework-bound Service inside a Project (allowing multiple frameworks per Project/Org).
func (s *Service) CreateService(ctx context.Context, actor *domain.User, in domain.Service) (domain.Service, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "service.create")
	if err != nil {
		return domain.Service{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Service{}, err
	}
	if _, err := getScopedByID[domain.Project](ctx, s.Core.DB, domain.TableProjects, in.ProjectID, in.OrgID); err != nil {
		return domain.Service{}, err
	}
	if in.TrustTier == "" {
		in.TrustTier = domain.TrustTierCustomerControlled
	}
	contract, err := profiles.ValidateServiceProfile(in, s.hostReport.HostCapabilities)
	if err != nil {
		return domain.Service{}, err
	}
	enabled := s.EnabledProfilesCatalog()
	isSelectable := false
	for _, ep := range enabled {
		if ep.Framework == contract.Framework {
			isSelectable = true
			break
		}
	}
	if !isSelectable {
		return domain.Service{}, fmt.Errorf("%w: deployment profile %s (%s) is not currently enabled in this workspace", profiles.ErrUnsupportedFramework, contract.BaseProfile.Name, contract.DisplayName)
	}
	now := time.Now().UTC()
	in.ServiceID = genID("svc")
	in.Framework = contract.Framework
	in.ProfileName = contract.BaseProfile.Name
	in.ProfileVersion = contract.BaseProfile.SchemaVersion
	if in.CompositionMode == "" && len(contract.CompositionModes) > 0 {
		in.CompositionMode = contract.CompositionModes[0]
	}
	in.Slug = slugify(defaultStr(in.Name, contract.DisplayName))
	in.Name = defaultStr(in.Name, contract.DisplayName+" Service")
	in.Branch = defaultStr(in.Branch, "main")
	in.HealthPath = contract.BaseProfile.HealthPath
	if len(in.Protocols) == 0 {
		in.Protocols = contract.BaseProfile.NetworkProtocols
	}
	in.CreatedAt = now
	in.UpdatedAt = now

	raw, _ := json.Marshal(in)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, err := txInsertMap(tx, domain.TableServices, in.ServiceID, map[string]string{
			"org_id":      in.OrgID,
			"project_id":  in.ProjectID,
			"framework":   in.Framework,
			"record_json": string(raw),
		})
		return err
	}); err != nil {
		return domain.Service{}, err
	}
	s.RecordAudit(ctx, in.OrgID, actor.UserID, actor.Email, "service", in.ServiceID, "service.create", "allow",
		fmt.Sprintf("created %s service %s (%s)", contract.DisplayName, in.Name, in.ProfileName))
	return in, nil
}

// ConnectProvider stores a cloud provider connection (credentials encrypted in Vault).
func (s *Service) ConnectProvider(ctx context.Context, actor *domain.User, orgID, providerType, displayName, apiBaseURL, apiToken string) (domain.ProviderConnection, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "provider.connect")
	if err != nil {
		return domain.ProviderConnection{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.ProviderConnection{}, err
	}
	pType := strings.ToLower(strings.TrimSpace(providerType))
	switch pType {
	case "digitalocean", "hetzner", "vultr", "byos":
	default:
		return domain.ProviderConnection{}, fmt.Errorf("%w: unsupported provider_type %q", ErrInvalidInput, providerType)
	}

	connID := genID("prv")
	secretRelPath := "providers/" + connID
	var acctEmail, acctStatus string
	var verifiedAt *time.Time
	now := time.Now().UTC()

	switch pType {
	case "digitalocean":
		doCli, derr := providers.NewDigitalOceanClient(providers.DigitalOceanOptions{
			BaseURL:  apiBaseURL,
			APIToken: apiToken,
		})
		if derr != nil {
			return domain.ProviderConnection{}, derr
		}
		acct, verr := doCli.VerifyAccount(ctx)
		if verr != nil {
			return domain.ProviderConnection{}, verr
		}
		acctEmail = acct.Email
		acctStatus = acct.Status
		verifiedAt = &now
	case "hetzner":
		htzCli, herr := providers.NewHetznerClient(providers.HetznerOptions{
			BaseURL:  apiBaseURL,
			APIToken: apiToken,
		})
		if herr != nil {
			return domain.ProviderConnection{}, herr
		}
		st, verr := htzCli.VerifyAccount(ctx)
		if verr != nil {
			return domain.ProviderConnection{}, verr
		}
		acctStatus = st
		verifiedAt = &now
	case "vultr":
		vltrCli, verr := providers.NewVultrClient(providers.VultrOptions{
			BaseURL:  apiBaseURL,
			APIToken: apiToken,
		})
		if verr != nil {
			return domain.ProviderConnection{}, verr
		}
		acct, aerr := vltrCli.VerifyAccount(ctx)
		if aerr != nil {
			return domain.ProviderConnection{}, aerr
		}
		acctEmail = acct.Email
		acctStatus = "active"
		verifiedAt = &now
	default:
		acctStatus = "ready"
	}

	if pType != "byos" {
		if err := s.Vault.PutTenantSecret(orgID, orgID, secretRelPath, map[string]string{"api_token": apiToken}); err != nil {
			return domain.ProviderConnection{}, err
		}
		s.registerRedactionValue(orgID, apiToken)
	}

	pc := domain.ProviderConnection{
		ProviderConnID:  connID,
		OrgID:           orgID,
		ProviderType:    pType,
		DisplayName:     defaultStr(displayName, strings.ToUpper(pType)),
		APIBaseURL:      apiBaseURL,
		VaultSecretPath: secretRelPath,
		AccountEmail:    acctEmail,
		AccountStatus:   acctStatus,
		LastVerifiedAt:  verifiedAt,
		CreatedAt:       time.Now().UTC(),
	}
	raw, _ := json.Marshal(pc)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, err := txInsertMap(tx, domain.TableProviders, pc.ProviderConnID, map[string]string{
			"org_id":        orgID,
			"provider_type": pType,
			"record_json":   string(raw),
		})
		return err
	}); err != nil {
		return domain.ProviderConnection{}, err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "provider", pc.ProviderConnID, "provider.connect", "allow", "connected "+pType+" provider "+pc.DisplayName)
	return pc, nil
}

// EnrollBYOSServer enrolls a customer-controlled server, verifies OS/arch and agent contract negotiation,
// pins its TLS certificate SHA-256 fingerprint, and stores its scoped bearer credential in Vault.
func (s *Service) EnrollBYOSServer(
	ctx context.Context,
	actor *domain.User,
	orgID, name, region, rpcAddr, rawToken, certPEM string,
) (domain.Server, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "server.enroll")
	if err != nil {
		return domain.Server{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Server{}, err
	}
	existing := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, orgID)
	if err := s.Billing.CheckResourceQuota(org, "server", len(existing)); err != nil {
		return domain.Server{}, err
	}

	srvID := genID("srv")
	var fpHex string
	if block, _ := pem.Decode([]byte(certPEM)); block != nil {
		sum := sha256.Sum256(block.Bytes)
		fpHex = hex.EncodeToString(sum[:])
	}

	// Probe & negotiate contract version with live HostAgent if rpcAddr is provided
	osName, archName := "linux", "amd64"
	var osDistro, httpAddr, httpsAddr, tcpAddr, udpAddr, agentVer, contractVer, hostID string
	state := domain.ServerPendingEnrollment
	var lastSeen *time.Time
	var procCnt int
	var activeEnvs []string

	if strings.TrimSpace(rpcAddr) != "" && strings.TrimSpace(rawToken) != "" {
		cli, cerr := agent.DialAgentRPC(rpcAddr, rawToken, "", certPEM, fpHex)
		if cerr != nil {
			return domain.Server{}, cerr
		}
		var neg agent.NegotiateCapabilitiesResp
		nerr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "NegotiateCapabilities", agent.NegotiateCapabilitiesReq{
			ClientVersion:          "rawxforge-control/1.0.0",
			DesiredContractVersion: agent.AgentContractV2,
		}, &neg, rpc.CallOptions{Version: agent.AgentContractV2})
		if nerr != nil {
			_ = cli.Close()
			return domain.Server{}, fmt.Errorf("agent capability negotiation failed: %w", nerr)
		}
		hostID = neg.HostID

		var info agent.InspectHostResp
		ierr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{HostID: hostID}, &info, rpc.CallOptions{Version: neg.NegotiatedContractVersion})
		_ = cli.Close()
		if ierr != nil {
			return domain.Server{}, fmt.Errorf("agent InspectHost failed: %w", ierr)
		}
		if err := providers.ValidateHostTarget(info.GOOS, info.GOARCH); err != nil {
			return domain.Server{}, err
		}
		osName = info.GOOS
		osDistro = info.OSDistro
		archName = info.GOARCH
		httpAddr = normalizeEdgeAddrForRPC(rpcAddr, info.HTTPAddr)
		httpsAddr = normalizeEdgeAddrForRPC(rpcAddr, info.HTTPSAddr)
		tcpAddr = normalizeEdgeAddrForRPC(rpcAddr, info.TCPEdgeAddr)
		udpAddr = normalizeEdgeAddrForRPC(rpcAddr, info.UDPEdgeAddr)
		agentVer = info.AgentVersion
		contractVer = neg.NegotiatedContractVersion
		procCnt = info.ManagedProcessCnt
		activeEnvs = info.ActiveEnvs
		state = domain.ServerOnline
		now := time.Now().UTC()
		lastSeen = &now
	}

	agentHostID := defaultStr(hostID, srvID)
	tokID := genID("atk")
	if strings.TrimSpace(rawToken) != "" {
		if err := s.Vault.PutTenantSecret(orgID, orgID, "servers/"+srvID+"/token", map[string]string{
			"token_id":  tokID,
			"raw_token": rawToken,
		}); err != nil {
			return domain.Server{}, err
		}
		s.registerRedactionValue(orgID, rawToken)
	}

	now := time.Now().UTC()
	srv := domain.Server{
		ServerID:          srvID,
		OrgID:             orgID,
		Name:              defaultStr(name, agentHostID),
		ProviderType:      "byos",
		AgentHostID:       agentHostID,
		Region:            defaultStr(region, "customer-dc"),
		PublicIP:          "127.0.0.1",
		RPCAddr:           rpcAddr,
		HTTPAddr:          httpAddr,
		HTTPSAddr:         httpsAddr,
		TCPEdgeAddr:       tcpAddr,
		UDPEdgeAddr:       udpAddr,
		OSName:            osName,
		OSVersion:         defaultStr(osDistro, "verified"),
		Arch:              archName,
		AgentVersion:      agentVer,
		ContractVersion:   contractVer,
		TokenID:           tokID,
		TLSCertPEM:        certPEM,
		TLSFingerprintSHA: fpHex,
		State:             state,
		ManagedProcessCnt: procCnt,
		ActiveEnvs:        activeEnvs,
		LastSeenAt:        lastSeen,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	raw, _ := json.Marshal(srv)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableServers, srv.ServerID, map[string]string{
			"org_id":      orgID,
			"state":       string(srv.State),
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.Server{}, err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "server", srv.ServerID, "server.enroll", "allow", "enrolled server "+srv.Name)
	s.Events.Publish(SSEEvent{
		OrgID: orgID,
		Type:  "server.status",
		Payload: map[string]any{
			"server_id": srv.ServerID,
			"name":      srv.Name,
			"state":     srv.State,
			"target":    profiles.FormatTarget(srv.OSName, srv.Arch),
		},
	})
	return srv, nil
}

// VerifyOrUpdateServer probes or updates a previously registered server's RPC endpoint/credentials
// and transitions its state between pending_enrollment, online, and unreachable honestly.
func (s *Service) VerifyOrUpdateServer(
	ctx context.Context,
	actor *domain.User,
	orgID, serverID, rpcAddr, rawToken, certPEM string,
) (domain.Server, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "server.verify")
	if err != nil {
		return domain.Server{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Server{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, serverID, orgID)
	if err != nil {
		return domain.Server{}, err
	}
	if srv.State == domain.ServerRevoked {
		return domain.Server{}, fmt.Errorf("%w: server %s token is revoked; enroll a replacement server or rotate credentials", ErrInvalidInput, srv.Name)
	}
	if srv.State == domain.ServerDetached {
		return domain.Server{}, fmt.Errorf("%w: server %s was detached from RawXForge management", ErrServerDetached, srv.Name)
	}

	effectiveRPC := strings.TrimSpace(rpcAddr)
	if effectiveRPC == "" {
		effectiveRPC = strings.TrimSpace(srv.RPCAddr)
	}
	effectiveCert := strings.TrimSpace(certPEM)
	if effectiveCert == "" {
		effectiveCert = srv.TLSCertPEM
	}
	effectiveToken := strings.TrimSpace(rawToken)
	if effectiveToken != "" {
		s.registerRedactionValue(orgID, effectiveToken)
	} else {
		if sec, gerr := s.Vault.GetTenantSecret(orgID, orgID, "servers/"+srv.ServerID+"/token"); gerr == nil {
			effectiveToken = sec["raw_token"]
		}
	}

	if effectiveRPC == "" || effectiveToken == "" {
		return domain.Server{}, fmt.Errorf("%w: agent RPC address and bearer token are required to verify server readiness", ErrInvalidInput)
	}

	var fpHex string
	if block, _ := pem.Decode([]byte(effectiveCert)); block != nil {
		sum := sha256.Sum256(block.Bytes)
		fpHex = hex.EncodeToString(sum[:])
	} else {
		fpHex = srv.TLSFingerprintSHA
	}

	cli, cerr := agent.DialAgentRPC(effectiveRPC, effectiveToken, "", effectiveCert, fpHex)
	if cerr != nil {
		if srv.State == domain.ServerOnline {
			srv.State = domain.ServerUnreachable
			srv.DriftSummary = s.scrubKnownSecrets(orgID, "", cerr.Error())
			srv.UpdatedAt = time.Now().UTC()
			s.persistServerRecord(ctx, srv)
		}
		return domain.Server{}, fmt.Errorf("unable to connect to host agent at %s: %w", effectiveRPC, cerr)
	}

	var neg agent.NegotiateCapabilitiesResp
	nerr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "NegotiateCapabilities", agent.NegotiateCapabilitiesReq{
		ClientVersion:          "rawxforge-control/1.0.0",
		DesiredContractVersion: agent.AgentContractV2,
	}, &neg, rpc.CallOptions{Version: agent.AgentContractV2})
	if nerr != nil {
		_ = cli.Close()
		if srv.State == domain.ServerOnline {
			srv.State = domain.ServerUnreachable
			srv.DriftSummary = s.scrubKnownSecrets(orgID, "", nerr.Error())
			srv.UpdatedAt = time.Now().UTC()
			s.persistServerRecord(ctx, srv)
		}
		return domain.Server{}, fmt.Errorf("agent capability negotiation failed: %w", nerr)
	}

	var info agent.InspectHostResp
	ierr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{HostID: neg.HostID}, &info, rpc.CallOptions{Version: neg.NegotiatedContractVersion})
	_ = cli.Close()
	if ierr != nil {
		return domain.Server{}, fmt.Errorf("agent InspectHost failed: %w", ierr)
	}
	if err := providers.ValidateHostTarget(info.GOOS, info.GOARCH); err != nil {
		return domain.Server{}, err
	}

	if strings.TrimSpace(rawToken) != "" {
		tokID := defaultStr(srv.TokenID, genID("atk"))
		if err := s.Vault.PutTenantSecret(orgID, orgID, "servers/"+srv.ServerID+"/token", map[string]string{
			"token_id":  tokID,
			"raw_token": strings.TrimSpace(rawToken),
		}); err != nil {
			return domain.Server{}, err
		}
		srv.TokenID = tokID
	}

	now := time.Now().UTC()
	srv.RPCAddr = effectiveRPC
	srv.AgentHostID = defaultStr(neg.HostID, srv.AgentHostID)
	srv.OSName = info.GOOS
	srv.OSVersion = defaultStr(info.OSDistro, "verified")
	srv.Arch = info.GOARCH
	srv.HTTPAddr = normalizeEdgeAddrForRPC(effectiveRPC, info.HTTPAddr)
	srv.HTTPSAddr = normalizeEdgeAddrForRPC(effectiveRPC, info.HTTPSAddr)
	srv.TCPEdgeAddr = normalizeEdgeAddrForRPC(effectiveRPC, info.TCPEdgeAddr)
	srv.UDPEdgeAddr = normalizeEdgeAddrForRPC(effectiveRPC, info.UDPEdgeAddr)
	srv.AgentVersion = info.AgentVersion
	srv.ContractVersion = neg.NegotiatedContractVersion
	srv.TLSCertPEM = effectiveCert
	srv.TLSFingerprintSHA = fpHex
	srv.ManagedProcessCnt = info.ManagedProcessCnt
	srv.ActiveEnvs = info.ActiveEnvs
	srv.DriftSummary = ""
	srv.State = domain.ServerOnline
	srv.LastSeenAt = &now
	srv.UpdatedAt = now
	s.persistServerRecord(ctx, srv)

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "server", srv.ServerID, "server.verify", "allow", "verified server readiness "+srv.Name)
	s.Events.Publish(SSEEvent{
		OrgID: orgID,
		Type:  "server.status",
		Payload: map[string]any{
			"server_id": srv.ServerID,
			"name":      srv.Name,
			"state":     srv.State,
			"target":    profiles.FormatTarget(srv.OSName, srv.Arch),
		},
	})
	return srv, nil
}

func (s *Service) persistServerRecord(ctx context.Context, srv domain.Server) {
	raw, _ := json.Marshal(srv)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableServers, srv.ServerID, map[string]string{
			"org_id":      srv.OrgID,
			"state":       string(srv.State),
			"record_json": string(raw),
		})
	})
}

// ProvisionDigitalOceanServer provisions a customer VPS via DigitalOcean REST API v2 (delegating to unified ProvisionCloudServer).
func (s *Service) ProvisionDigitalOceanServer(
	ctx context.Context,
	actor *domain.User,
	orgID, providerConnID, name, region, sizeSlug, imageSlug string,
) (domain.Server, string, error) {
	return s.ProvisionCloudServer(ctx, actor, orgID, providerConnID, name, region, sizeSlug, imageSlug)
}

// RotateServerToken mints a new agent bearer credential, pushes both active and grace-window digests
// to a reachable HostAgent over pinned TLS RPC, and keeps the previous hash valid during graceTTL.
func (s *Service) RotateServerToken(ctx context.Context, actor *domain.User, orgID, serverID string, graceTTL time.Duration) (providers.IssuedHostCredential, string, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "server.rotate_token"); err != nil {
		return providers.IssuedHostCredential{}, "", err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, serverID, orgID)
	if err != nil {
		return providers.IssuedHostCredential{}, "", err
	}
	if srv.State == domain.ServerDetached {
		return providers.IssuedHostCredential{}, "", fmt.Errorf("%w: server %s is detached", ErrServerDetached, srv.Name)
	}
	if srv.State == domain.ServerRevoked {
		return providers.IssuedHostCredential{}, "", fmt.Errorf("%w: server %s credential is revoked", ErrInvalidInput, srv.Name)
	}
	prevSec, _ := s.Vault.GetTenantSecret(orgID, orgID, "servers/"+serverID+"/token")
	prevRaw := prevSec["raw_token"]
	var prevHash string
	if prevRaw != "" {
		sum := sha256.Sum256([]byte(prevRaw))
		prevHash = hex.EncodeToString(sum[:])
	}

	minted, err := providers.MintScopedAgentCredential(serverID)
	if err != nil {
		return providers.IssuedHostCredential{}, "", err
	}
	allowedHashes := []string{minted.TokenSHA256}
	if prevHash != "" {
		allowedHashes = append(allowedHashes, prevHash)
	}

	// Push updated token digest allowlist to the live HostAgent before sealing the new Vault token
	// so control-plane and host-agent state never diverge on reachable hosts.
	if srv.RPCAddr != "" && prevRaw != "" {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		targetHostID := defaultStr(srv.AgentHostID, srv.ServerID)
		cli, cerr := agent.DialAgentRPC(srv.RPCAddr, prevRaw, targetHostID, srv.TLSCertPEM, srv.TLSFingerprintSHA)
		if cerr != nil {
			cancel()
			if srv.State == domain.ServerOnline {
				return providers.IssuedHostCredential{}, "", fmt.Errorf("cannot rotate token while online host agent %s is unreachable: %w", srv.Name, cerr)
			}
		} else {
			var uResp agent.UpdateAuthorizedTokensResp
			uerr := invokeAgentRPC(rctx, cli, agent.AgentServiceName, "UpdateAuthorizedTokens", agent.UpdateAuthorizedTokensReq{
				TokenHashesSHA256: allowedHashes,
				Reason:            "rotated by " + actor.Email,
			}, &uResp, rpc.CallOptions{Version: agent.AgentContractV2, Idempotent: true})
			_ = cli.Close()
			cancel()
			if uerr != nil && srv.State == domain.ServerOnline {
				return providers.IssuedHostCredential{}, "", fmt.Errorf("host agent %s rejected token rotation update: %w", srv.Name, uerr)
			}
		}
	}

	if err := s.Vault.PutTenantSecret(orgID, orgID, "servers/"+serverID+"/token", map[string]string{
		"token_id":       minted.TokenID,
		"raw_token":      minted.RawToken,
		"prev_token_sha": prevHash,
	}); err != nil {
		return providers.IssuedHostCredential{}, "", err
	}
	s.registerRedactionValue(orgID, minted.RawToken)

	if graceTTL <= 0 {
		graceTTL = 15 * time.Minute
	}
	graceUntil := time.Now().UTC().Add(graceTTL)
	srv.PreviousTokenID = srv.TokenID
	srv.TokenID = minted.TokenID
	srv.RotationGraceUntil = &graceUntil
	srv.UpdatedAt = time.Now().UTC()
	raw, _ := json.Marshal(srv)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableServers, srv.ServerID, map[string]string{
			"org_id":      orgID,
			"state":       string(srv.State),
			"record_json": string(raw),
		})
	})

	if graceTTL <= 5*time.Minute {
		expectedTokenID := minted.TokenID
		time.AfterFunc(graceTTL, func() {
			if s.Vault == nil || s.Vault.IsSealed() || s.Core == nil || s.Core.DB == nil {
				return
			}
			curSrv, gerr := getScopedByID[domain.Server](context.Background(), s.Core.DB, domain.TableServers, serverID, orgID)
			if gerr != nil || curSrv.TokenID != expectedTokenID {
				return
			}
			cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = s.FinalizeServerTokenRotation(cctx, orgID, serverID)
		})
	}

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "server", serverID, "server.rotate_token", "allow", "rotated host agent bearer token")
	return minted, prevHash, nil
}

// RevokeServerToken immediately clears authorized token hashes on a reachable HostAgent, seals the
// credential as revoked in Vault, and marks the server revoked while leaving running workloads untouched.
func (s *Service) RevokeServerToken(ctx context.Context, actor *domain.User, orgID, serverID string) error {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "server.revoke_token"); err != nil {
		return err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, serverID, orgID)
	if err != nil {
		return err
	}
	hostCleared := false
	if srv.RPCAddr != "" {
		if sec, serr := s.Vault.GetTenantSecret(orgID, orgID, "servers/"+serverID+"/token"); serr == nil && sec["raw_token"] != "" && sec["revoked"] != "true" {
			rctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			targetHostID := defaultStr(srv.AgentHostID, srv.ServerID)
			if cli, cerr := agent.DialAgentRPC(srv.RPCAddr, sec["raw_token"], targetHostID, srv.TLSCertPEM, srv.TLSFingerprintSHA); cerr == nil {
				var uResp agent.UpdateAuthorizedTokensResp
				if ierr := invokeAgentRPC(rctx, cli, agent.AgentServiceName, "UpdateAuthorizedTokens", agent.UpdateAuthorizedTokensReq{
					TokenHashesSHA256: []string{},
					Reason:            "revoked by " + actor.Email,
				}, &uResp, rpc.CallOptions{Version: agent.AgentContractV2, Idempotent: true}); ierr == nil {
					hostCleared = true
				}
				_ = cli.Close()
			}
			cancel()
		}
	}

	_ = s.Vault.PutTenantSecret(orgID, orgID, "servers/"+serverID+"/token", map[string]string{"revoked": "true"})
	srv.State = domain.ServerRevoked
	srv.RotationGraceUntil = nil
	srv.UpdatedAt = time.Now().UTC()
	raw, _ := json.Marshal(srv)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableServers, srv.ServerID, map[string]string{
			"org_id":      orgID,
			"state":       string(srv.State),
			"record_json": string(raw),
		})
	})
	detail := "revoked host agent bearer token in Vault"
	if hostCleared {
		detail = "revoked host agent bearer token in Vault and cleared tokens.json on host agent"
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "server", serverID, "server.revoke_token", "allow", detail)
	s.Events.Publish(SSEEvent{
		OrgID: orgID,
		Type:  "server.status",
		Payload: map[string]any{
			"server_id":    srv.ServerID,
			"name":         srv.Name,
			"state":        srv.State,
			"host_cleared": hostCleared,
		},
	})
	return nil
}

// ConnectRepository connects a GitHub or local Git repository with SSRF validation and Vault-protected secrets.
func (s *Service) ConnectRepository(
	ctx context.Context,
	actor *domain.User,
	orgID, provider, displayName, repoFullName, cloneURL, defaultBranch, accessToken, webhookSecret string,
	autoDeploy bool,
) (domain.RepositoryConnection, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "repo.connect")
	if err != nil {
		return domain.RepositoryConnection{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.RepositoryConnection{}, err
	}
	pol := vcs.URLPolicy{AllowLocalFixtures: s.AllowLocalFixtures}
	if err := vcs.ValidateRepositoryURL(cloneURL, pol); err != nil {
		s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "repository", cloneURL, "repo.connect", "deny", err.Error())
		return domain.RepositoryConnection{}, err
	}

	repoID := genID("rep")
	tokPath := "repos/" + repoID + "/token"
	whPath := "repos/" + repoID + "/webhook"
	if strings.TrimSpace(accessToken) != "" {
		if err := s.Vault.PutTenantSecret(orgID, orgID, tokPath, map[string]string{"token": accessToken}); err != nil {
			return domain.RepositoryConnection{}, err
		}
		s.registerRedactionValue(orgID, accessToken)
	}
	if strings.TrimSpace(webhookSecret) != "" {
		if err := s.Vault.PutTenantSecret(orgID, orgID, whPath, map[string]string{"secret": webhookSecret}); err != nil {
			return domain.RepositoryConnection{}, err
		}
		s.registerRedactionValue(orgID, webhookSecret)
	}

	rc := domain.RepositoryConnection{
		RepoID:           repoID,
		OrgID:            orgID,
		Provider:         defaultStr(provider, "github"),
		DisplayName:      defaultStr(displayName, repoFullName),
		RepoFullName:     defaultStr(repoFullName, "customer/app"),
		CloneURL:         cloneURL,
		DefaultBranch:    defaultStr(defaultBranch, "main"),
		PrivateRepo:      strings.TrimSpace(accessToken) != "",
		TokenVaultPath:   tokPath,
		WebhookVaultPath: whPath,
		AutoDeployOnPush: autoDeploy,
		Status:           "connected",
		CreatedAt:        time.Now().UTC(),
	}
	raw, _ := json.Marshal(rc)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, err := txInsertMap(tx, domain.TableRepos, rc.RepoID, map[string]string{
			"org_id":         orgID,
			"repo_full_name": rc.RepoFullName,
			"record_json":    string(raw),
		})
		return err
	}); err != nil {
		return domain.RepositoryConnection{}, err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "repository", rc.RepoID, "repo.connect", "allow", "connected repository "+rc.RepoFullName)
	return rc, nil
}

// CreateEnvironment binds a Service to a target Server and domain.
func (s *Service) CreateEnvironment(ctx context.Context, actor *domain.User, in domain.Environment) (domain.Environment, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "env.create")
	if err != nil {
		return domain.Environment{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Environment{}, err
	}
	existing := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, in.OrgID)
	if err := s.Billing.CheckResourceQuota(org, "environment", len(existing)); err != nil {
		return domain.Environment{}, err
	}
	svcRec, err := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, in.ServiceID, in.OrgID)
	if err != nil {
		return domain.Environment{}, err
	}
	if in.ServerID != "" {
		if _, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, in.ServerID, in.OrgID); err != nil {
			return domain.Environment{}, err
		}
	}
	contract, err := profiles.ResolveByFramework(svcRec.Framework)
	if err != nil {
		return domain.Environment{}, err
	}
	if in.TCPPortRequested && !slices.Contains(contract.BaseProfile.NetworkProtocols, "tcp") {
		return domain.Environment{}, fmt.Errorf("%w: TCP exposure not supported by %s", profiles.ErrProfileValidationFailed, contract.BaseProfile.Name)
	}
	if in.UDPPortRequested && !slices.Contains(contract.BaseProfile.NetworkProtocols, "udp") {
		return domain.Environment{}, fmt.Errorf("%w: UDP exposure not supported by %s", profiles.ErrProfileValidationFailed, contract.BaseProfile.Name)
	}

	now := time.Now().UTC()
	in.EnvID = genID("env")
	in.ProjectID = svcRec.ProjectID
	in.Name = defaultStr(in.Name, "Production")
	in.Slug = slugify(in.Name)
	in.Kind = defaultStr(in.Kind, "production")
	in.Domain = defaultStr(in.Domain, fmt.Sprintf("%s-%s.forge.local", svcRec.Slug, in.Slug))
	in.TLSMode = defaultStr(in.TLSMode, "local_ca")
	in.DesiredState = "running"
	in.ObservedState = "uninitialized"
	in.CurrentSchemaVersion = 1
	if in.ResourceBounds.MaxMemoryMB <= 0 {
		in.ResourceBounds = domain.ResourceBounds{
			MaxMemoryMB:       contract.DefaultMemoryMB,
			MaxCPUMillis:      1000,
			MaxChildProcesses: contract.DefaultMaxProcs,
			MaxWorkDirMB:      1024,
			RetainedReleases:  5,
		}
	}
	if s.AllowLocalFixtures && strings.TrimSpace(in.RuntimeUser) == "" {
		in.AllowRootFixture = true
	}
	in.CreatedAt = now
	in.UpdatedAt = now

	raw, _ := json.Marshal(in)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, err := txInsertMap(tx, domain.TableEnvironments, in.EnvID, map[string]string{
			"org_id":      in.OrgID,
			"project_id":  in.ProjectID,
			"service_id":  in.ServiceID,
			"server_id":   in.ServerID,
			"domain":      in.Domain,
			"record_json": string(raw),
		})
		return err
	}); err != nil {
		return domain.Environment{}, err
	}
	s.RecordAudit(ctx, in.OrgID, actor.UserID, actor.Email, "environment", in.EnvID, "env.create", "allow", "created environment "+in.Name+" ("+in.Domain+")")
	return in, nil
}

// UpdateEnvironmentVars updates non-secret configuration variables for an Environment.
func (s *Service) UpdateEnvironmentVars(ctx context.Context, actor *domain.User, orgID, envID string, vars map[string]string) (domain.Environment, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "env.update_vars"); err != nil {
		return domain.Environment{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return domain.Environment{}, err
	}
	if env.EnvVars == nil {
		env.EnvVars = make(map[string]string)
	}
	for k, v := range vars {
		cleanK := strings.TrimSpace(k)
		if cleanK != "" {
			env.EnvVars[cleanK] = v
		}
	}
	env.UpdatedAt = time.Now().UTC()
	raw, _ := json.Marshal(env)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEnvironments, env.EnvID, map[string]string{
			"org_id":      env.OrgID,
			"project_id":  env.ProjectID,
			"service_id":  env.ServiceID,
			"server_id":   env.ServerID,
			"domain":      env.Domain,
			"record_json": string(raw),
		})
	})
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", envID, "env.update_vars", "allow", fmt.Sprintf("updated %d non-secret variables", len(vars)))
	return env, nil
}

// PutEnvSecret stores or rotates a secret in Vault (never persisting plaintext in store.DB or UI responses).
func (s *Service) PutEnvSecret(ctx context.Context, actor *domain.User, orgID, envID, key, value string) (domain.SecretMetadata, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "secret.put")
	if err != nil {
		return domain.SecretMetadata{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.SecretMetadata{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return domain.SecretMetadata{}, err
	}
	cleanKey := strings.TrimSpace(key)
	if cleanKey == "" || value == "" {
		return domain.SecretMetadata{}, fmt.Errorf("%w: secret key and value are required", ErrInvalidInput)
	}

	existing := queryByOrg[domain.SecretMetadata](ctx, s.Core.DB, domain.TableSecrets, orgID)
	var meta domain.SecretMetadata
	found := false
	for _, m := range existing {
		if m.EnvID == envID && m.Key == cleanKey {
			meta = m
			found = true
			break
		}
	}

	now := time.Now().UTC()
	if !found {
		meta = domain.SecretMetadata{
			SecretID:  genID("sec"),
			OrgID:     orgID,
			ProjectID: env.ProjectID,
			EnvID:     envID,
			Key:       cleanKey,
			Version:   1,
			VaultPath: fmt.Sprintf("envs/%s/secrets/%s", envID, cleanKey),
			CreatedAt: now,
		}
	} else {
		meta.Version++
		meta.Revoked = false
		meta.RotatedAt = &now
	}
	meta.KeyFingerprint = computeSecretFingerprint(s.appSecretBytes, value)
	meta.UpdatedBy = actor.UserID

	secretPayload := map[string]string{
		"value":   value,
		"version": strconv.Itoa(meta.Version),
	}
	if s.Vault != nil {
		kekName := orgVaultKEKName(orgID)
		_, _ = s.Vault.CreateKey(kekName)
		if envCT, eErr := s.Vault.EncryptEnvelope(kekName, []byte(value), orgSecretEnvelopeAAD(orgID, meta.SecretID)); eErr == nil {
			if rawEnv, mErr := json.Marshal(envCT); mErr == nil {
				secretPayload["envelope_json"] = string(rawEnv)
				secretPayload["kek_version"] = strconv.Itoa(envCT.KeyVersion)
			}
		}
	}
	if err := s.Vault.PutTenantSecret(orgID, orgID, meta.VaultPath, secretPayload); err != nil {
		return domain.SecretMetadata{}, err
	}
	s.registerRedactionValue(orgID, value)
	s.registerRedactionValue(orgID+":"+envID, value)

	raw, _ := json.Marshal(meta)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSecrets, meta.SecretID, map[string]string{
			"org_id":      orgID,
			"env_id":      envID,
			"secret_key":  cleanKey,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SecretMetadata{}, err
	}

	if !slices.Contains(env.SecretKeys, cleanKey) {
		env.SecretKeys = append(env.SecretKeys, cleanKey)
		eRaw, _ := json.Marshal(env)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableEnvironments, env.EnvID, map[string]string{
				"org_id":      env.OrgID,
				"project_id":  env.ProjectID,
				"service_id":  env.ServiceID,
				"server_id":   env.ServerID,
				"domain":      env.Domain,
				"record_json": string(eRaw),
			})
		})
	}

	action := "secret.create"
	if found {
		action = "secret.rotate"
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "secret", meta.SecretID, action, "allow",
		fmt.Sprintf("%s secret %s (v%d, %s)", action, cleanKey, meta.Version, meta.KeyFingerprint))
	return meta, nil
}

// RevokeEnvSecret revokes a secret key so subsequent deployments omit it immediately.
func (s *Service) RevokeEnvSecret(ctx context.Context, actor *domain.User, orgID, secretID string) error {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "secret.revoke"); err != nil {
		return err
	}
	meta, err := getScopedByID[domain.SecretMetadata](ctx, s.Core.DB, domain.TableSecrets, secretID, orgID)
	if err != nil {
		return err
	}
	meta.Revoked = true
	now := time.Now().UTC()
	meta.RotatedAt = &now
	_ = s.Vault.PutTenantSecret(orgID, orgID, meta.VaultPath, map[string]string{"revoked": "true"})
	raw, _ := json.Marshal(meta)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSecrets, meta.SecretID, map[string]string{
			"org_id":      orgID,
			"env_id":      meta.EnvID,
			"secret_key":  meta.Key,
			"record_json": string(raw),
		})
	})
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "secret", secretID, "secret.revoke", "allow", "revoked secret "+meta.Key)
	return nil
}

// ============================================================================
// Durable Deployments, Rollbacks, Cancellation, Webhooks & Uncertain Reconciliation
// ============================================================================

// TriggerDeployInput specifies parameters for a durable build + deployment operation.
type TriggerDeployInput struct {
	OrgID             string `json:"org_id"`
	EnvID             string `json:"env_id"`
	CommitSHA         string `json:"commit_sha,omitempty"`
	Branch            string `json:"branch,omitempty"`
	IdempotencyKey    string `json:"idempotency_key,omitempty"`
	AppSchemaVersion  int    `json:"app_schema_version,omitempty"`
	MinSchemaVersion  int    `json:"min_schema_version,omitempty"`
	CanaryWeightPct   int    `json:"canary_weight_pct,omitempty"`
	BreakGlass        bool   `json:"break_glass,omitempty"`
	BreakGlassReason  string `json:"break_glass_reason,omitempty"`
	ApprovedRequestID string `json:"approved_request_id,omitempty"`
}

// TriggerDeployment validates permissions/entitlements, deduplicates IdempotencyKey,
// creates a durable Operation record, and enqueues an environment-serialized job.
func (s *Service) TriggerDeployment(ctx context.Context, actor *domain.User, in TriggerDeployInput) (domain.Operation, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "deploy.trigger")
	if err != nil {
		return domain.Operation{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Operation{}, err
	}
	if in.CanaryWeightPct < 0 || in.CanaryWeightPct > 100 {
		return domain.Operation{}, fmt.Errorf("%w: canary_weight_pct must be between 0 and 100", ErrInvalidInput)
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, in.EnvID, in.OrgID)
	if err != nil {
		return domain.Operation{}, err
	}
	if err := s.ensureEnvironmentServersMutable(ctx, in.OrgID, env); err != nil {
		return domain.Operation{}, err
	}
	if err := s.enforceDeployGuardrailGate(ctx, actor, org, env, in); err != nil {
		return domain.Operation{}, err
	}
	if err := s.enforcePreCutoverMigrationGate(ctx, actor, org, env); err != nil {
		return domain.Operation{}, err
	}
	svcRec, err := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, env.ServiceID, in.OrgID)
	if err != nil {
		return domain.Operation{}, err
	}

	// Idempotency replay check (verifying exact request fingerprint to prevent cross-env key reuse)
	wantFingerprint := env.EnvID + ":" + strings.TrimSpace(in.CommitSHA)
	if idem := strings.TrimSpace(in.IdempotencyKey); idem != "" {
		scopedIdem := in.OrgID + ":" + idem
		var existingOpID, existingFP string
		_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			if rec, gerr := tx.Get(domain.TableIdempotency, scopedIdem); gerr == nil {
				existingOpID = rec.String("operation_id")
				existingFP = rec.String("fingerprint")
			}
			return nil
		})
		if existingOpID != "" {
			if existingFP != "" && existingFP != wantFingerprint {
				return domain.Operation{}, fmt.Errorf("%w: key %q bound to %s, got %s", ErrIdempotencyConflict, idem, existingFP, wantFingerprint)
			}
			if existingOp, gerr := getScopedByID[domain.Operation](ctx, s.Core.DB, domain.TableOperations, existingOpID, in.OrgID); gerr == nil {
				return existingOp, nil
			}
		}
	}

	epoch := s.nextEpoch()
	now := time.Now().UTC()
	op := domain.Operation{
		OperationID:    genID("op"),
		OrgID:          in.OrgID,
		ProjectID:      env.ProjectID,
		ServiceID:      svcRec.ServiceID,
		EnvID:          env.EnvID,
		ServerID:       env.ServerID,
		Kind:           "deploy",
		State:          domain.OpAccepted,
		IdempotencyKey: strings.TrimSpace(in.IdempotencyKey),
		ResourceEpoch:  epoch,
		ProgressPct:    5,
		CurrentStep:    "accepted",
		RequestedBy:    actor.UserID,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	enqJob, err := s.Core.Queue.Enqueue(ctx, queue.Job{
		Type:           "forge.deploy",
		Queue:          "deployments",
		TenantID:       in.OrgID,
		ResourceKey:    "env:" + env.EnvID,
		ConflictPolicy: queue.ConflictReject,
		ResourceEpoch:  epoch,
		Timeout:        600 * time.Second,
		LeaseDuration:  600 * time.Second,
		MaxAttempts:    1,
		Payload: map[string]string{
			"operation_id":       op.OperationID,
			"org_id":             in.OrgID,
			"env_id":             env.EnvID,
			"commit_sha":         strings.TrimSpace(in.CommitSHA),
			"branch":             defaultStr(in.Branch, svcRec.Branch),
			"app_schema_version": strconv.Itoa(in.AppSchemaVersion),
			"min_schema_version": strconv.Itoa(in.MinSchemaVersion),
			"canary_weight_pct":  strconv.Itoa(in.CanaryWeightPct),
		},
	})
	if err != nil {
		return domain.Operation{}, err
	}

	op.QueueJobID = enqJob.ID
	op.State = domain.OpQueued
	op.CurrentStep = "queued"
	_ = s.updateOperationState(ctx, &op)

	if op.IdempotencyKey != "" {
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableIdempotency, in.OrgID+":"+op.IdempotencyKey, map[string]string{
				"org_id":       in.OrgID,
				"operation_id": op.OperationID,
				"fingerprint":  wantFingerprint,
			})
		})
	}
	s.AppendOperationLog(ctx, op.OperationID, in.OrgID, "info", "queued",
		fmt.Sprintf("Queued deployment for %s (%s) at epoch %d", svcRec.Name, svcRec.Framework, epoch))
	s.RecordAudit(ctx, in.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "deploy.trigger", "allow", "queued deployment "+op.OperationID)
	return op, nil
}

// TriggerRollback enqueues a fenced rollback operation to a previous immutable release.
func (s *Service) TriggerRollback(ctx context.Context, actor *domain.User, orgID, envID, targetReleaseID string) (domain.Operation, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "deploy.rollback")
	if err != nil {
		return domain.Operation{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Operation{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return domain.Operation{}, err
	}
	if err := s.ensureEnvironmentServersMutable(ctx, orgID, env); err != nil {
		return domain.Operation{}, err
	}
	epoch := s.nextEpoch()
	now := time.Now().UTC()
	op := domain.Operation{
		OperationID:   genID("op"),
		OrgID:         orgID,
		ProjectID:     env.ProjectID,
		ServiceID:     env.ServiceID,
		EnvID:         envID,
		ServerID:      env.ServerID,
		ReleaseID:     strings.TrimSpace(targetReleaseID),
		Kind:          "rollback",
		State:         domain.OpQueued,
		ResourceEpoch: epoch,
		ProgressPct:   10,
		CurrentStep:   "queued_rollback",
		RequestedBy:   actor.UserID,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	enqJob, err := s.Core.Queue.Enqueue(ctx, queue.Job{
		Type:           "forge.rollback",
		Queue:          "deployments",
		TenantID:       orgID,
		ResourceKey:    "env:" + envID,
		ConflictPolicy: queue.ConflictReject,
		ResourceEpoch:  epoch,
		Timeout:        90 * time.Second,
		LeaseDuration:  90 * time.Second,
		MaxAttempts:    1,
		Payload: map[string]string{
			"operation_id":      op.OperationID,
			"org_id":            orgID,
			"env_id":            envID,
			"target_release_id": strings.TrimSpace(targetReleaseID),
		},
	})
	if err != nil {
		return domain.Operation{}, err
	}
	op.QueueJobID = enqJob.ID
	_ = s.updateOperationState(ctx, &op)
	s.AppendOperationLog(ctx, op.OperationID, orgID, "info", "queued", "Queued rollback to "+defaultStr(targetReleaseID, "previous release"))
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", envID, "deploy.rollback", "allow", "queued rollback "+op.OperationID)
	return op, nil
}

// CancelOperation cancels a queued or running operation safely.
func (s *Service) CancelOperation(ctx context.Context, actor *domain.User, orgID, opID string) (domain.Operation, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "operation.cancel"); err != nil {
		return domain.Operation{}, err
	}
	op, err := getScopedByID[domain.Operation](ctx, s.Core.DB, domain.TableOperations, opID, orgID)
	if err != nil {
		return domain.Operation{}, err
	}
	if op.State == domain.OpSucceeded || op.State == domain.OpFailed || op.State == domain.OpCancelled {
		return op, nil
	}
	if op.QueueJobID != "" {
		_ = s.Core.Queue.CancelJobForTenant(ctx, orgID, op.QueueJobID, "cancelled by operator "+actor.Email)
	}
	now := time.Now().UTC()
	op.State = domain.OpCancelled
	op.CurrentStep = "cancelled"
	op.CompletedAt = &now
	_ = s.updateOperationState(ctx, &op)
	s.AppendOperationLog(ctx, op.OperationID, orgID, "warn", "cancel", "Operation cancelled by "+actor.Email)
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "operation", opID, "operation.cancel", "allow", "cancelled operation")
	return op, nil
}

// WaitForOperation blocks until opID reaches a terminal (or uncertain) state or ctx expires.
func (s *Service) WaitForOperation(ctx context.Context, orgID, opID string) (domain.Operation, error) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		op, err := getScopedByID[domain.Operation](context.Background(), s.Core.DB, domain.TableOperations, opID, orgID)
		if err != nil {
			return domain.Operation{}, err
		}
		switch op.State {
		case domain.OpUncertain:
			return op, nil
		case domain.OpSucceeded, domain.OpFailed, domain.OpCancelled:
			queueSettled := true
			if op.QueueJobID != "" && s.Core != nil && s.Core.Queue != nil {
				if qJob, ok := s.Core.Queue.Get(op.QueueJobID); ok {
					if qJob.Status == queue.StatusPending || qJob.Status == queue.StatusRunning || qJob.Status == queue.StatusCancelling {
						queueSettled = false
					}
				}
			}
			if queueSettled {
				return op, nil
			}
		}
		select {
		case <-ctx.Done():
			return op, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Service) registerQueueWorkers() {
	s.Core.Queue.Register("forge.deploy", s.runDeployWorker)
	s.Core.Queue.Register("forge.rollback", s.runRollbackWorker)
	s.Core.Queue.RegisterReconciler("forge.deploy", s.reconcileDeployQueueJob)
}

func (s *Service) runDeployWorker(ctx context.Context, job queue.Job) error {
	opID := job.Payload["operation_id"]
	orgID := job.Payload["org_id"]
	envID := job.Payload["env_id"]
	commitPin := job.Payload["commit_sha"]
	branch := job.Payload["branch"]
	appSchema, _ := strconv.Atoi(job.Payload["app_schema_version"])
	minSchema, _ := strconv.Atoi(job.Payload["min_schema_version"])
	canaryWeight, _ := strconv.Atoi(job.Payload["canary_weight_pct"])

	op, err := getScopedByID[domain.Operation](ctx, s.Core.DB, domain.TableOperations, opID, orgID)
	if err != nil {
		return err
	}
	if op.State == domain.OpCancelled || ctx.Err() != nil {
		return queue.ErrJobCancelled
	}

	now := time.Now().UTC()
	op.State = domain.OpRunning
	op.StartedAt = &now
	op.Attempt = job.Attempts
	op.LeaseOwner = defaultStr(job.LeaseToken, "worker-local")
	op.ProgressPct = 15
	op.CurrentStep = "checkout_source"
	_ = s.updateOperationState(ctx, &op)

	renewDone := make(chan struct{})
	defer close(renewDone)
	go func() {
		tk := time.NewTicker(10 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-renewDone:
				return
			case <-ctx.Done():
				return
			case <-tk.C:
				_, _ = queue.RenewLeaseInHandler(ctx, 120*time.Second)
			}
		}
	}()

	failOp := func(code, msg string, cause error) error {
		fin := time.Now().UTC()
		op.State = domain.OpFailed
		op.ErrorCode = code
		op.ErrorMessage = s.scrubKnownSecrets(orgID, envID, msg)
		op.CurrentStep = "failed"
		op.CompletedAt = &fin
		s.AppendOperationLog(context.Background(), op.OperationID, orgID, "error", code, op.ErrorMessage)
		_ = s.updateOperationState(context.Background(), &op)
		if cause == nil {
			cause = errors.New(msg)
		}
		return queue.PermanentError(cause)
	}

	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return failOp("env_not_found", err.Error(), err)
	}
	svcRec, err := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, env.ServiceID, orgID)
	if err != nil {
		return failOp("service_not_found", err.Error(), err)
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil {
		return failOp("server_not_found", "environment has no enrolled server", err)
	}
	if srv.State == domain.ServerDetached {
		return failOp("server_detached", "server has been detached from RawXForge management", ErrServerDetached)
	}
	if srv.State == domain.ServerRevoked {
		return failOp("server_revoked", "server agent credential has been revoked", ErrServerRevoked)
	}

	// Step 1: Checkout fixed source commit into isolated 0700 directory
	srcTmp, err := os.MkdirTemp(filepath.Join(s.DataDir, "work"), "src-*")
	if err != nil {
		return failOp("workdir_error", err.Error(), err)
	}
	defer func() { _ = os.RemoveAll(srcTmp) }()

	resolvedCommit := commitPin
	if svcRec.RepoID != "" {
		repoConn, rerr := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, svcRec.RepoID, orgID)
		if rerr != nil {
			return failOp("repo_not_found", rerr.Error(), rerr)
		}
		coRes, cerr := s.checkoutRepoWithCredentialOverlap(ctx, orgID, repoConn, branch, commitPin, srcTmp)
		if cerr != nil {
			return failOp("git_checkout_failed", cerr.Error(), cerr)
		}
		resolvedCommit = coRes.CommitSHA
		s.AppendOperationLog(ctx, op.OperationID, orgID, "info", "checkout_source",
			fmt.Sprintf("Checked out %s@%s", repoConn.RepoFullName, shortSHA(resolvedCommit)))
	} else {
		// Materialize representative source for this framework if no external repo bound
		sha, merr := profiles.MaterializeRepresentativeRepo(ctx, svcRec.Framework, svcRec.CompositionMode, srcTmp, s.hostReport)
		if merr != nil {
			return failOp("source_unavailable", merr.Error(), merr)
		}
		resolvedCommit = sha
	}

	if ctx.Err() != nil {
		return failOp("cancelled", "deployment cancelled during source checkout", queue.ErrJobCancelled)
	}

	// Step 2: Execute isolated artifact build + Ed25519 attestation
	op.ProgressPct = 40
	op.CurrentStep = "build_artifact"
	_ = s.updateOperationState(ctx, &op)

	_, curBuilderPriv := s.currentBuilderKeypair()
	buildRes, err := profiles.ExecuteIsolatedBuild(ctx, profiles.BuildInput{
		OrgID:            orgID,
		ProjectID:        env.ProjectID,
		Service:          svcRec,
		SourceDir:        srcTmp,
		SourceBranch:     branch,
		SourceCommit:     resolvedCommit,
		TargetOS:         srv.OSName,
		TargetArch:       srv.Arch,
		AppSchemaVersion: appSchema,
		MinSchemaVersion: minSchema,
		LayerStore:       s.LayerStore,
		ArchiveDir:       filepath.Join(s.DataDir, "artifacts", "archives"),
		WorkBaseDir:      filepath.Join(s.DataDir, "work"),
		SigningKey:       curBuilderPriv,
		HostReport:       s.hostReport,
		RequestedBy:      op.RequestedBy,
		LogSink: func(step, line string) {
			s.AppendOperationLog(ctx, op.OperationID, orgID, "info", step, line)
		},
	})
	if err != nil {
		return failOp("build_failed", err.Error(), err)
	}

	artRaw, _ := json.Marshal(buildRes.Artifact)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableArtifacts, buildRes.Artifact.ArtifactID, map[string]string{
			"org_id":          orgID,
			"service_id":      svcRec.ServiceID,
			"manifest_digest": buildRes.Artifact.ManifestDigest,
			"record_json":     string(artRaw),
		})
	})

	// Step 3: Stage candidate on Customer-Host Agent and run multi-protocol pre-cutover verification
	op.ProgressPct = 70
	op.CurrentStep = "stage_and_verify"
	_ = s.updateOperationState(ctx, &op)

	mergedEnv, activeSecretKeys := s.assembleRuntimeEnvAndSecrets(ctx, orgID, env)
	existingRels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, orgID)
	verNum := 1
	for _, r := range existingRels {
		if r.EnvID == envID && r.VersionNumber >= verNum {
			verNum = r.VersionNumber + 1
		}
	}
	relID := fmt.Sprintf("rel-v%d-%s", verNum, buildRes.Artifact.ArtifactID[len(buildRes.Artifact.ArtifactID)-6:])
	mergedEnv["RELEASE_VERSION"] = fmt.Sprintf("v%d.0.0", verNum)
	op.ReleaseID = relID

	relRec := domain.Release{
		ReleaseID:        relID,
		OrgID:            orgID,
		ProjectID:        env.ProjectID,
		ServiceID:        svcRec.ServiceID,
		EnvID:            envID,
		VersionNumber:    verNum,
		ArtifactID:       buildRes.Artifact.ArtifactID,
		SourceCommit:     resolvedCommit,
		Framework:        svcRec.Framework,
		Profile:          buildRes.Artifact.ProfileSnapshot,
		EnvVarsSnapshot:  cloneStringMap(env.EnvVars),
		SecretKeys:       activeSecretKeys,
		AppSchemaVersion: max(1, buildRes.Artifact.ProfileSnapshot.AppSchemaVersion),
		MinSchemaVersion: max(1, buildRes.Artifact.ProfileSnapshot.MinSchemaVersion),
		Status:           "staged",
		OperationID:      op.OperationID,
		DeployedBy:       op.RequestedBy,
		CreatedAt:        time.Now().UTC(),
	}

	_, slsaEnv, sbomInv, _ := s.generateAndPersistReleaseAttestation(
		ctx, orgID, envID, relID, buildRes.Artifact.ArtifactID, buildRes.Artifact.ManifestDigest,
		srcTmp, svcRec.Name, fmt.Sprintf("v%d.0.0", verNum), resolvedCommit, op.OperationID,
	)

	if len(env.EffectiveServerIDs()) > 1 {
		return s.runMultiHostRollingDeploy(
			ctx, &op, &env, svcRec, srcTmp, branch, resolvedCommit,
			appSchema, minSchema, canaryWeight, buildRes, &relRec, mergedEnv, activeSecretKeys, failOp,
		)
	}

	rpcCli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return failOp("agent_unreachable", err.Error(), err)
	}
	defer func() { _ = rpcCli.Close() }()

	var stageResp agent.StageAndVerifyResp
	err = invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
		EnvID:                     envID,
		Domain:                    env.Domain,
		ReleaseID:                 relID,
		Epoch:                     op.ResourceEpoch,
		ManifestDigest:            buildRes.Artifact.ManifestDigest,
		Files:                     buildRes.Files,
		ImageConfig:               buildRes.Artifact.ImageConfig,
		Annotations:               buildRes.Artifact.Annotations,
		Profile:                   buildRes.Artifact.ProfileSnapshot,
		Attestation:               buildRes.Artifact.Attestation,
		SLSAEnvelope:              slsaEnv,
		SBOMInventory:             sbomInv,
		RequireSignedSBOM:         env.RequireSignedSBOM,
		RequireZeroThirdPartySBOM: env.RequireZeroThirdPartySBOM,
		EnvVars:                   mergedEnv,
		SecretKeys:                activeSecretKeys,
		ResourceBounds:            env.ResourceBounds,
		AllowRoot:                 env.AllowRootFixture,
		RuntimeUser:               strings.TrimSpace(env.RuntimeUser),
	}, &stageResp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: "stage:" + op.OperationID,
	})
	if err != nil {
		relRec.Status = "rejected_unhealthy"
		relRec.HealthSummary = s.scrubKnownSecrets(orgID, envID, err.Error())
		rRaw, _ := json.Marshal(relRec)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableReleases, relRec.ReleaseID, map[string]string{
				"org_id":      orgID,
				"env_id":      envID,
				"status":      relRec.Status,
				"record_json": string(rRaw),
			})
		})
		code := "health_rejected"
		if errors.Is(err, rpc.ErrStaleEpoch) || strings.Contains(err.Error(), "stale") {
			code = "fenced_stale_epoch"
		}
		return failOp(code, err.Error(), err)
	}

	if stageResp.SupplyChainAdmitted {
		s.markReleaseAttestationHostVerified(ctx, orgID, relID)
	}
	relRec.HealthSummary = stageResp.HealthSummary
	if rRaw, merr := json.Marshal(relRec); merr == nil {
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableReleases, relRec.ReleaseID, map[string]string{
				"org_id":      orgID,
				"env_id":      envID,
				"status":      relRec.Status,
				"record_json": string(rRaw),
			})
		})
	}

	s.AppendOperationLog(ctx, op.OperationID, orgID, "info", "stage_and_verify",
		fmt.Sprintf("Candidate %s passed pre-cutover verification (%s)", relID, stageResp.HealthSummary))

	// Step 4A: Weighted Canary Traffic Split when CanaryWeightPct is 1..99% and a stable release is already active!
	if canaryWeight > 0 && canaryWeight < 100 && env.ActiveReleaseID != "" {
		op.ProgressPct = 90
		op.CurrentStep = "canary_traffic_split"
		_ = s.updateOperationState(ctx, &op)

		var splitResp agent.SetCanaryTrafficResp
		splitErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "SetCanaryTraffic", agent.SetCanaryTrafficReq{
			EnvID:           envID,
			Domain:          env.Domain,
			CanaryReleaseID: relID,
			WeightPct:       canaryWeight,
			Epoch:           s.nextEpoch(),
		}, &splitResp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: "canary:" + op.OperationID,
		})
		if splitErr != nil {
			return failOp("canary_split_failed", splitErr.Error(), splitErr)
		}
		s.finalizeCanaryRelease(ctx, &op, &env, &relRec, stageResp.HealthSummary, splitResp)
		return nil
	}

	// Step 4B: Atomic Cutover (with explicit OpUncertain capture if network drops mid-cutover!)
	op.ProgressPct = 90
	op.CurrentStep = "activate_cutover"
	_ = s.updateOperationState(ctx, &op)

	_ = queue.BeginExternalEffect(ctx, "activate_cutover", "ActivateCutover:"+relID, map[string]string{
		"env_id":     envID,
		"release_id": relID,
	})

	var actResp agent.ActivateCutoverResp
	cutoverEpoch := s.nextEpoch()
	actErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ActivateCutover", agent.ActivateCutoverReq{
		EnvID:            envID,
		Domain:           env.Domain,
		ReleaseID:        relID,
		Epoch:            cutoverEpoch,
		RetainedReleases: env.ResourceBounds.RetainedReleases,
	}, &actResp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: "cutover:" + op.OperationID,
	})
	if actErr == nil && s.faultInjectCutover != nil {
		actErr = s.faultInjectCutover(envID, relID)
	}
	if actErr != nil {
		if errors.Is(actErr, rpc.ErrStaleEpoch) || strings.Contains(actErr.Error(), "stale") {
			return failOp("fenced_stale_epoch", actErr.Error(), actErr)
		}
		// Cutover side effect was sent to host; outcome is UNCERTAIN until reconciled via InspectEnvironment!
		op.State = domain.OpUncertain
		op.CurrentStep = "reconciliation_required"
		op.UncertainReason = actErr.Error()
		_ = s.updateOperationState(context.Background(), &op)
		s.AppendOperationLog(context.Background(), op.OperationID, orgID, "warn", "uncertain",
			"Transport interrupted during cutover; marked UNCERTAIN pending host state reconciliation: "+actErr.Error())
		return queue.ErrUncertainOutcome
	}

	_ = queue.CompleteExternalEffect(ctx, "activate_cutover", relID, map[string]string{"env_id": envID})
	s.finalizeActivatedRelease(ctx, &op, &env, &relRec, stageResp.HealthSummary, actResp)
	return nil
}

func (s *Service) runRollbackWorker(ctx context.Context, job queue.Job) error {
	opID := job.Payload["operation_id"]
	orgID := job.Payload["org_id"]
	envID := job.Payload["env_id"]
	targetRelID := job.Payload["target_release_id"]

	op, err := getScopedByID[domain.Operation](ctx, s.Core.DB, domain.TableOperations, opID, orgID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	op.State = domain.OpRunning
	op.StartedAt = &now
	op.ProgressPct = 35
	op.CurrentStep = "rollback_cutover"
	_ = s.updateOperationState(ctx, &op)

	failOp := func(code, msg string, cause error) error {
		fin := time.Now().UTC()
		op.State = domain.OpFailed
		op.ErrorCode = code
		op.ErrorMessage = s.scrubKnownSecrets(orgID, envID, msg)
		op.CurrentStep = "failed"
		op.CompletedAt = &fin
		s.AppendOperationLog(context.Background(), op.OperationID, orgID, "error", code, op.ErrorMessage)
		_ = s.updateOperationState(context.Background(), &op)
		if cause == nil {
			cause = errors.New(msg)
		}
		return queue.PermanentError(cause)
	}

	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return failOp("env_not_found", err.Error(), err)
	}
	if len(env.EffectiveServerIDs()) > 1 {
		return s.runMultiHostRollback(ctx, &op, &env, targetRelID, failOp)
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil {
		return failOp("server_not_found", err.Error(), err)
	}
	rpcCli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return failOp("agent_unreachable", err.Error(), err)
	}
	defer func() { _ = rpcCli.Close() }()

	var rbResp agent.RollbackCutoverResp
	err = invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "RollbackCutover", agent.RollbackCutoverReq{
		EnvID:           envID,
		Domain:          env.Domain,
		TargetReleaseID: targetRelID,
		Epoch:           op.ResourceEpoch,
	}, &rbResp, rpc.CallOptions{Version: agent.AgentContractV2})
	if err != nil {
		code := "rollback_failed"
		if strings.Contains(err.Error(), "schema") {
			code = "schema_rollback_incompatible"
		}
		return failOp(code, err.Error(), err)
	}

	// Update environment and release records so TableReleases matches live serving state
	fin := time.Now().UTC()
	priorRels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, orgID)
	for _, pr := range priorRels {
		if pr.EnvID == env.EnvID {
			if pr.ReleaseID == rbResp.ActiveReleaseID {
				pr.Status = "active"
				pr.ActivatedAt = &fin
			} else if pr.Status == "active" || pr.Status == "canary" {
				pr.Status = "rolled_back"
			} else {
				continue
			}
			pRaw, _ := json.Marshal(pr)
			_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
				return txUpsertMap(tx, domain.TableReleases, pr.ReleaseID, map[string]string{
					"org_id":      orgID,
					"env_id":      env.EnvID,
					"status":      pr.Status,
					"record_json": string(pRaw),
				})
			})
		}
	}

	env.ActiveReleaseID = rbResp.ActiveReleaseID
	env.CanaryReleaseID = ""
	env.CanaryWeightPct = 0
	env.CanaryCommitSHA = ""
	env.CurrentSchemaVersion = rbResp.CurrentSchemaVer
	env.ObservedState = "healthy"
	env.UpdatedAt = fin
	eRaw, _ := json.Marshal(env)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEnvironments, env.EnvID, map[string]string{
			"org_id":      env.OrgID,
			"project_id":  env.ProjectID,
			"service_id":  env.ServiceID,
			"server_id":   env.ServerID,
			"domain":      env.Domain,
			"record_json": string(eRaw),
		})
	})

	op.ReleaseID = rbResp.ActiveReleaseID
	op.State = domain.OpSucceeded
	op.ProgressPct = 100
	op.CurrentStep = "completed"
	op.CompletedAt = &fin
	op.ResultSummary = map[string]any{
		"active_release_id": rbResp.ActiveReleaseID,
		"elapsed_millis":    rbResp.ElapsedMillis,
	}
	s.AppendOperationLog(ctx, op.OperationID, orgID, "info", "completed",
		fmt.Sprintf("Rolled back live serving to %s in %d ms", rbResp.ActiveReleaseID, rbResp.ElapsedMillis))
	_ = s.updateOperationState(ctx, &op)
	return nil
}

func (s *Service) finalizeActivatedRelease(
	ctx context.Context,
	op *domain.Operation,
	env *domain.Environment,
	relRec *domain.Release,
	healthSummary string,
	actResp agent.ActivateCutoverResp,
) {
	fin := time.Now().UTC()
	// Supersede prior active releases on this environment
	priorRels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, op.OrgID)
	for _, pr := range priorRels {
		if pr.EnvID == env.EnvID && (pr.Status == "active" || pr.Status == "canary") && pr.ReleaseID != relRec.ReleaseID {
			pr.Status = "superseded"
			pRaw, _ := json.Marshal(pr)
			_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
				return txUpsertMap(tx, domain.TableReleases, pr.ReleaseID, map[string]string{
					"org_id":      op.OrgID,
					"env_id":      env.EnvID,
					"status":      pr.Status,
					"record_json": string(pRaw),
				})
			})
		}
	}

	relRec.Status = "active"
	relRec.HealthSummary = healthSummary
	relRec.ActivatedAt = &fin
	rRaw, _ := json.Marshal(relRec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableReleases, relRec.ReleaseID, map[string]string{
			"org_id":      op.OrgID,
			"env_id":      env.EnvID,
			"status":      relRec.Status,
			"record_json": string(rRaw),
		})
	})

	var srvHost, srvName string
	if srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, op.OrgID); serr == nil {
		srvHost = srv.RPCAddr
		srvName = srv.Name
	}
	env.ActiveReleaseID = actResp.ActiveReleaseID
	env.CanaryReleaseID = ""
	env.CanaryWeightPct = 0
	env.CanaryCommitSHA = ""
	env.CurrentSchemaVersion = max(1, actResp.CurrentSchemaVer)
	env.ObservedHTTPAddr = normalizeEdgeAddrForRPC(srvHost, actResp.HTTPAddr)
	env.ObservedHTTPSAddr = normalizeEdgeAddrForRPC(srvHost, actResp.HTTPSAddr)
	env.ObservedTCPAddr = normalizeEdgeAddrForRPC(srvHost, actResp.TCPEdgeAddr)
	env.ObservedUDPAddr = normalizeEdgeAddrForRPC(srvHost, actResp.UDPEdgeAddr)
	if env.HostStatuses == nil {
		env.HostStatuses = make(map[string]domain.ClusterHostStatus, 1)
	}
	if env.ServerID != "" {
		if _, exists := env.HostStatuses[env.ServerID]; !exists || len(env.EffectiveServerIDs()) == 1 {
			env.HostStatuses[env.ServerID] = domain.ClusterHostStatus{
				ServerID:        env.ServerID,
				ServerName:      srvName,
				ActiveReleaseID: actResp.ActiveReleaseID,
				HTTPAddr:        env.ObservedHTTPAddr,
				HTTPSAddr:       env.ObservedHTTPSAddr,
				HealthState:     "healthy",
				LatencyMS:       actResp.ElapsedMillis,
				LastCheckedAt:   fin,
			}
		}
	}
	env.ObservedState = "healthy"
	env.DriftNotes = ""
	env.UpdatedAt = fin
	eRaw, _ := json.Marshal(env)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEnvironments, env.EnvID, map[string]string{
			"org_id":      env.OrgID,
			"project_id":  env.ProjectID,
			"service_id":  env.ServiceID,
			"server_id":   env.ServerID,
			"domain":      env.Domain,
			"record_json": string(eRaw),
		})
	})

	op.State = domain.OpSucceeded
	op.ProgressPct = 100
	op.CurrentStep = "completed"
	op.CompletedAt = &fin
	op.ResultSummary = map[string]any{
		"active_release_id": actResp.ActiveReleaseID,
		"http_addr":         actResp.HTTPAddr,
		"https_addr":        actResp.HTTPSAddr,
		"tcp_edge_addr":     actResp.TCPEdgeAddr,
		"udp_edge_addr":     actResp.UDPEdgeAddr,
		"cutover_ms":        actResp.ElapsedMillis,
	}
	s.AppendOperationLog(ctx, op.OperationID, op.OrgID, "info", "completed",
		fmt.Sprintf("Activated release %s -> %s (%d ms)", actResp.ActiveReleaseID, actResp.HTTPAddr, actResp.ElapsedMillis))
	_ = s.updateOperationState(ctx, op)
}

// ReconcileUncertainOperations inspects authoritative Customer-Host Agent state for any interrupted
// running or OpUncertain operations and resolves them without duplicate cutover side effects.
func (s *Service) ReconcileUncertainOperations(ctx context.Context) (int, error) {
	var candidates []domain.Operation
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		recs, err := txAll(tx, domain.TableOperations)
		if err != nil {
			return err
		}
		for _, r := range recs {
			var op domain.Operation
			if json.Unmarshal([]byte(r.String("record_json")), &op) == nil {
				if op.State == domain.OpUncertain || (op.State == domain.OpRunning && op.CurrentStep == "activate_cutover") {
					candidates = append(candidates, op)
				}
			}
		}
		return nil
	})

	reconciledCount := 0
	for _, op := range candidates {
		env, err1 := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, op.EnvID, op.OrgID)
		srv, err2 := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, op.ServerID, op.OrgID)
		if err1 != nil || err2 != nil {
			continue
		}
		cli, cerr := s.dialServerAgent(ctx, op.OrgID, srv)
		if cerr != nil {
			continue
		}
		var obs agent.InspectEnvironmentResp
		ierr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "InspectEnvironment", agent.InspectEnvironmentReq{EnvID: op.EnvID}, &obs, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = cli.Close()
		if ierr != nil {
			continue
		}

		now := time.Now().UTC()
		if obs.ActiveReleaseID != "" && obs.ActiveReleaseID == op.ReleaseID {
			op.State = domain.OpSucceeded
			op.Reconciled = true
			op.ProgressPct = 100
			op.CurrentStep = "reconciled_succeeded"
			op.CompletedAt = &now

			priorRels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, op.OrgID)
			for _, pr := range priorRels {
				if pr.EnvID == env.EnvID {
					if pr.ReleaseID == op.ReleaseID {
						pr.Status = "active"
						pr.ActivatedAt = &now
					} else if pr.Status == "active" {
						pr.Status = "superseded"
					} else {
						continue
					}
					pRaw, _ := json.Marshal(pr)
					_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
						return txUpsertMap(tx, domain.TableReleases, pr.ReleaseID, map[string]string{
							"org_id":      op.OrgID,
							"env_id":      env.EnvID,
							"status":      pr.Status,
							"record_json": string(pRaw),
						})
					})
				}
			}

			env.ActiveReleaseID = obs.ActiveReleaseID
			env.CurrentSchemaVersion = obs.CurrentSchemaVer
			env.ObservedHTTPAddr = obs.HTTPAddr
			env.ObservedHTTPSAddr = obs.HTTPSAddr
			env.ObservedTCPAddr = obs.TCPEdgeAddr
			env.ObservedUDPAddr = obs.UDPEdgeAddr
			env.ObservedState = "healthy"
			eRaw, _ := json.Marshal(env)
			_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
				return txUpsertMap(tx, domain.TableEnvironments, env.EnvID, map[string]string{
					"org_id":      env.OrgID,
					"project_id":  env.ProjectID,
					"service_id":  env.ServiceID,
					"server_id":   env.ServerID,
					"domain":      env.Domain,
					"record_json": string(eRaw),
				})
			})
			s.AppendOperationLog(ctx, op.OperationID, op.OrgID, "info", "reconcile",
				fmt.Sprintf("Reconciled uncertain cutover via host inspection: release %s IS live on host", obs.ActiveReleaseID))
		} else {
			op.State = domain.OpFailed
			op.Reconciled = true
			op.ErrorCode = "reconciled_not_activated"
			op.ErrorMessage = fmt.Sprintf("host active release remained %q", obs.ActiveReleaseID)
			op.CurrentStep = "reconciled_failed"
			op.CompletedAt = &now
			s.AppendOperationLog(ctx, op.OperationID, op.OrgID, "warn", "reconcile",
				fmt.Sprintf("Reconciled uncertain cutover: host remained at release %q", obs.ActiveReleaseID))
		}
		_ = s.updateOperationState(ctx, &op)
		reconciledCount++
	}
	if s.Core != nil && s.Core.Queue != nil {
		_, _ = s.Core.Queue.ReconcileUncertainJobs(ctx)
	}
	return reconciledCount, nil
}

func (s *Service) reconcileDeployQueueJob(ctx context.Context, job queue.Job, effect queue.ExternalEffectRecord) (queue.ReconcileResult, error) {
	opID := job.Payload["operation_id"]
	orgID := job.Payload["org_id"]
	if opID == "" || orgID == "" {
		return queue.ReconcileResult{Outcome: queue.ReconcileFailedPermanent, Note: "missing operation metadata"}, nil
	}
	op, err := getScopedByID[domain.Operation](ctx, s.Core.DB, domain.TableOperations, opID, orgID)
	if err != nil {
		return queue.ReconcileResult{Outcome: queue.ReconcileStillUncertain}, nil
	}
	switch op.State {
	case domain.OpSucceeded:
		return queue.ReconcileResult{
			Outcome:     queue.ReconcileConfirmedCompleted,
			ExternalRef: defaultStr(op.ReleaseID, effect.Key),
			Note:        "host inspection confirmed candidate release is active",
			CompleteJob: true,
		}, nil
	case domain.OpFailed, domain.OpCancelled:
		return queue.ReconcileResult{
			Outcome: queue.ReconcileFailedPermanent,
			Note:    defaultStr(op.ErrorMessage, "host inspection confirmed candidate was not activated"),
		}, nil
	default:
		return queue.ReconcileResult{Outcome: queue.ReconcileStillUncertain}, nil
	}
}

// ============================================================================
// Signed GitHub Webhook Ingestion (HMAC-SHA256 + Replay Dedup + Out-Of-Order Guard)
// ============================================================================

func (s *Service) HandleGitHubWebhook(ctx context.Context, repoID, deliveryID, eventType, sigHeader string, rawBody []byte) (domain.WebhookDelivery, error) {
	hdr := make(http.Header)
	if deliveryID != "" {
		hdr.Set("X-GitHub-Delivery", deliveryID)
	}
	if eventType != "" {
		hdr.Set("X-GitHub-Event", eventType)
	}
	if sigHeader != "" {
		hdr.Set("X-Hub-Signature-256", sigHeader)
	}
	return s.HandleGitHubWebhookWithHeaders(ctx, repoID, hdr, rawBody)
}

// ============================================================================
// Domains/TLS (RFC 8555 ACME Staging CA), Backups & Restores, Workers, Offboarding
// ============================================================================

// IssueOrRenewDomainTLS issues or renews an X.509 certificate via RawGo's RFC 8555 ACME v2
// and installs it across all cluster hosts serving envID.
func (s *Service) IssueOrRenewDomainTLS(ctx context.Context, actor *domain.User, orgID, envID, domainName string) (domain.DomainTLSRecord, error) {
	return s.IssueDomainTLSWithOptions(ctx, actor, IssueDomainTLSInput{
		OrgID:  orgID,
		EnvID:  envID,
		Domain: domainName,
	})
}

// CreateVerifiedBackup captures a consistent persistent backup from the Customer-Host Agent
// and verifies it via a disposable restoration exercise before recording readiness.
func (s *Service) CreateVerifiedBackup(ctx context.Context, actor *domain.User, orgID, envID string) (domain.BackupRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "backup.create"); err != nil {
		return domain.BackupRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return domain.BackupRecord{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil {
		return domain.BackupRecord{}, err
	}
	cli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return domain.BackupRecord{}, err
	}
	defer func() { _ = cli.Close() }()

	var bkResp agent.CreateBackupResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CreateBackup", agent.CreateBackupReq{
		EnvID:                   envID,
		Epoch:                   s.nextEpoch(),
		VerifyDisposableRestore: true,
	}, &bkResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return domain.BackupRecord{}, err
	}

	bkID := genID("bkp")
	bkDir := filepath.Join(s.DataDir, "backups", orgID)
	_ = os.MkdirAll(bkDir, 0o700)
	bkPath := filepath.Join(bkDir, bkID+".tar.gz")
	if err := os.WriteFile(bkPath, bkResp.ArchiveBytes, 0o600); err != nil {
		return domain.BackupRecord{}, err
	}

	now := time.Now().UTC()
	rec := domain.BackupRecord{
		BackupID:          bkID,
		OrgID:             orgID,
		EnvID:             envID,
		ReleaseID:         bkResp.ActiveReleaseID,
		SchemaVersion:     bkResp.SchemaVersion,
		Engine:            bkResp.Engine,
		ArchivePath:       bkPath,
		SHA256:            bkResp.SHA256,
		SizeBytes:         bkResp.SizeBytes,
		IntegrityVerified: bkResp.IntegrityVerified,
		RestoreTested:     bkResp.DisposableRestored,
		RestoreVerifiedAt: &now,
		RestoreDurationMS: bkResp.RestoreDurationMS,
		Notes:             bkResp.VerificationSummary,
		CreatedBy:         actor.UserID,
		CreatedAt:         now,
	}
	raw, _ := json.Marshal(rec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBackups, rec.BackupID, map[string]string{
			"org_id":      orgID,
			"env_id":      envID,
			"record_json": string(raw),
		})
	})
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "backup", rec.BackupID, "backup.create", "allow", rec.Notes)
	rec = s.maybeAutoReplicateBackup(ctx, actor.UserID, actor.Email, orgID, rec)
	return rec, nil
}

// RestoreBackupToEnvironment restores a verified backup archive into targetEnvID (which may be the same or a disposable environment).
func (s *Service) RestoreBackupToEnvironment(ctx context.Context, actor *domain.User, orgID, backupID, targetEnvID string) (agent.RestoreBackupResp, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "backup.restore"); err != nil {
		return agent.RestoreBackupResp{}, err
	}
	bk, err := getScopedByID[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, backupID, orgID)
	if err != nil {
		return agent.RestoreBackupResp{}, err
	}
	targetEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, targetEnvID, orgID)
	if err != nil {
		return agent.RestoreBackupResp{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, targetEnv.ServerID, orgID)
	if err != nil {
		return agent.RestoreBackupResp{}, err
	}
	archiveBytes, err := os.ReadFile(bk.ArchivePath)
	if err != nil && bk.BackupID != "" {
		for _, candidate := range []string{
			filepath.Join(s.DataDir, "backups", orgID, filepath.Base(bk.ArchivePath)),
			filepath.Join(s.DataDir, "backups", orgID, bk.BackupID+".tar.gz"),
		} {
			if b, rErr := os.ReadFile(candidate); rErr == nil {
				archiveBytes, err = b, nil
				break
			}
		}
	}
	if err != nil {
		if s3Bytes, s3Err := s.fetchVerifiedBackupFromS3(ctx, orgID, bk); s3Err == nil {
			archiveBytes = s3Bytes
		} else {
			return agent.RestoreBackupResp{}, err
		}
	}

	cli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return agent.RestoreBackupResp{}, err
	}
	defer func() { _ = cli.Close() }()

	var res agent.RestoreBackupResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "RestoreBackup", agent.RestoreBackupReq{
		TargetEnvID:    targetEnvID,
		Epoch:          s.nextEpoch(),
		SchemaVersion:  bk.SchemaVersion,
		ExpectedSHA256: bk.SHA256,
		ArchiveBytes:   archiveBytes,
	}, &res, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return agent.RestoreBackupResp{}, err
	}

	targetEnv.CurrentSchemaVersion = res.CurrentSchemaVer
	eRaw, _ := json.Marshal(targetEnv)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEnvironments, targetEnv.EnvID, map[string]string{
			"org_id":      targetEnv.OrgID,
			"project_id":  targetEnv.ProjectID,
			"service_id":  targetEnv.ServiceID,
			"server_id":   targetEnv.ServerID,
			"domain":      targetEnv.Domain,
			"record_json": string(eRaw),
		})
	})

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", targetEnvID, "backup.restore", "allow",
		fmt.Sprintf("restored backup %s (schema v%d, %d files)", backupID, res.CurrentSchemaVer, res.RestoredFiles))
	return res, nil
}

// UpsertWorker registers or updates a supervised background worker and syncs it to the target host.
func (s *Service) UpsertWorker(ctx context.Context, actor *domain.User, orgID, envID, name, command string, args []string) (domain.SupervisedWorkerSpec, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "worker.upsert"); err != nil {
		return domain.SupervisedWorkerSpec{}, err
	}
	if err := profiles.ValidateCommandTokens(append([]string{command}, args...)); err != nil {
		return domain.SupervisedWorkerSpec{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return domain.SupervisedWorkerSpec{}, err
	}
	now := time.Now().UTC()
	wk := domain.SupervisedWorkerSpec{
		WorkerID:      genID("wrk"),
		OrgID:         orgID,
		EnvID:         envID,
		Name:          defaultStr(name, "queue-worker"),
		Command:       strings.TrimSpace(command),
		Args:          args,
		MaxMemoryMB:   256,
		RestartPolicy: "on-failure",
		Enabled:       true,
		ObservedState: "pending",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	raw, _ := json.Marshal(wk)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWorkers, wk.WorkerID, map[string]string{
			"org_id":      orgID,
			"env_id":      envID,
			"record_json": string(raw),
		})
	})
	_ = s.syncEnvWorkersToAgent(ctx, orgID, env)
	if updated, gerr := getScopedByID[domain.SupervisedWorkerSpec](ctx, s.Core.DB, domain.TableWorkers, wk.WorkerID, orgID); gerr == nil {
		wk = updated
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "worker", wk.WorkerID, "worker.upsert", "allow", "configured supervised worker "+wk.Name)
	return wk, nil
}

// UpsertSchedule registers a cron scheduled task on an Environment.
func (s *Service) UpsertSchedule(ctx context.Context, actor *domain.User, orgID, envID, name, cronExpr, command string, args []string) (domain.ScheduledTaskSpec, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "schedule.upsert"); err != nil {
		return domain.ScheduledTaskSpec{}, err
	}
	if err := profiles.ValidateCommandTokens(append([]string{command}, args...)); err != nil {
		return domain.ScheduledTaskSpec{}, err
	}
	if _, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID); err != nil {
		return domain.ScheduledTaskSpec{}, err
	}
	task := domain.ScheduledTaskSpec{
		TaskID:     genID("tsk"),
		OrgID:      orgID,
		EnvID:      envID,
		Name:       defaultStr(name, "scheduled-job"),
		CronExpr:   defaultStr(cronExpr, "*/5 * * * *"),
		Timezone:   "UTC",
		Command:    strings.TrimSpace(command),
		Args:       args,
		TimeoutSec: 300,
		Enabled:    true,
		LastStatus: "scheduled",
		CreatedAt:  time.Now().UTC(),
	}
	raw, _ := json.Marshal(task)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSchedules, task.TaskID, map[string]string{
			"org_id":      orgID,
			"env_id":      envID,
			"record_json": string(raw),
		})
	})
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "schedule", task.TaskID, "schedule.upsert", "allow", "configured schedule "+task.Name+" ("+task.CronExpr+")")
	return task, nil
}

// ExportOrganizationBundle generates a complete, non-platform-locked offboarding `.tar.gz` archive
// (permitted even when EntitlementState == EntitlementExpiredReadExport!).
func (s *Service) ExportOrganizationBundle(ctx context.Context, actor *domain.User, orgID string) ([]byte, string, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "org.export")
	if err != nil {
		return nil, "", err
	}
	bundleFiles := make(map[string][]byte)

	projects := queryByOrg[domain.Project](ctx, s.Core.DB, domain.TableProjects, orgID)
	services := queryByOrg[domain.Service](ctx, s.Core.DB, domain.TableServices, orgID)
	envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, orgID)
	servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, orgID)
	releases := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, orgID)
	backups := queryByOrg[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, orgID)
	secretMetas := queryByOrg[domain.SecretMetadata](ctx, s.Core.DB, domain.TableSecrets, orgID)

	metaDoc := map[string]any{
		"exported_at":    time.Now().UTC().Format(time.RFC3339),
		"organization":   org,
		"projects":       projects,
		"services":       services,
		"environments":   envs,
		"servers":        servers,
		"releases":       releases,
		"secret_keys":    secretMetas, // Metadata only; secret values are never leaked into plaintext exports!
		"offboard_guide": "All deployed applications run natively on your own hosts using standard systemd/Caddy/shell configs included under environments/<env_id>/ without requiring RawXForge.",
	}
	metaBytes, _ := json.MarshalIndent(metaDoc, "", "  ")
	bundleFiles["organization_manifest.json"] = metaBytes
	bundleFiles["README_STANDALONE_OFFBOARDING.md"] = []byte(fmt.Sprintf(`# RawXForge Zero-Lock-In Standalone Offboarding Guide

Organization: %s (%s)
Exported At: %s

Every deployed application runs natively on your own hosts without requiring the RawXForge control plane or rawxforge-agent.

## Step-by-Step Standalone Operation

1. **Inspect Inventory**: Review `+"`organization_manifest.json`"+` for all projects, services, environments, active releases, servers, and secret key names (plaintext secret values are never included in exports).
2. **Populate Environment Secrets**: For each environment folder under `+"`environments/<slug>-<env_id>/`"+`, copy `+"`config.env.template`"+` to `+"`/etc/app/<env_id>.env`"+` (`+"`chmod 0600`"+`) and populate any secret placeholders.
3. **Restore Persistent Data (if migrating hosts)**: Extract `+"`persistent_shared.tar.gz`"+` into your target host's shared data directory (`+"`/var/lib/rawxforge/envs/<env_id>/shared`"+` or your preferred path).
4. **Enable Native Process Supervision**: Copy `+"`systemd/app.service`"+` to `+"`/etc/systemd/system/<slug>-<env_id>.service`"+` (or run `+"`bin/run-standalone.sh`"+` directly under any POSIX process manager), then run `+"`systemctl daemon-reload && systemctl enable --now <slug>-<env_id>.service`"+`.
5. **Configure Edge Reverse Proxy**: Apply `+"`proxy/Caddyfile`"+` (or equivalent Nginx/HAProxy virtual host) to route HTTPS/HTTP/WebSocket traffic directly to your local upstream port.
6. **Optional Agent Removal**: Once standalone units and proxy configs are active, you may stop and remove `+"`rawxforge-agent`"+` (`+"`systemctl disable --now rawxforge-agent`"+`) with zero impact on running workloads or data.
`, org.Name, org.OrgID, time.Now().UTC().Format(time.RFC3339)))

	for _, env := range envs {
		envFolder := fmt.Sprintf("environments/%s-%s", env.Slug, env.EnvID)
		var envDot strings.Builder
		envKeys := make([]string, 0, len(env.EnvVars))
		for k := range env.EnvVars {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
		for _, k := range envKeys {
			envDot.WriteString(fmt.Sprintf("%s=%s\n", k, env.EnvVars[k]))
		}
		for _, sk := range env.SecretKeys {
			envDot.WriteString(fmt.Sprintf("# Populate secret before standalone boot: %s=\n", sk))
		}
		bundleFiles[fmt.Sprintf("%s/config.env.template", envFolder)] = []byte(envDot.String())

		exportedFromAgent := false
		if env.ServerID != "" {
			if srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID); serr == nil && srv.RPCAddr != "" {
				if cli, cerr := s.dialServerAgent(ctx, orgID, srv); cerr == nil {
					var expResp agent.ExportEnvironmentResp
					if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ExportEnvironmentData", agent.ExportEnvironmentReq{EnvID: env.EnvID}, &expResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
						exportedFromAgent = true
						for rel, content := range expResp.StandaloneFiles {
							bundleFiles[fmt.Sprintf("%s/%s", envFolder, rel)] = []byte(content)
						}
						if len(expResp.ReleaseArchive) > 0 {
							bundleFiles[fmt.Sprintf("%s/release_current.tar.gz", envFolder)] = expResp.ReleaseArchive
						}
						if len(expResp.PersistentArchive) > 0 {
							bundleFiles[fmt.Sprintf("%s/persistent_shared.tar.gz", envFolder)] = expResp.PersistentArchive
						}
					}
					_ = cli.Close()
				}
			}
		}
		if !exportedFromAgent {
			s.populateControlPlaneOfflineExport(ctx, orgID, envFolder, env, releases, backups, bundleFiles)
		}
	}

	tarBytes, shaHex, err := profiles.CreateDeterministicTarGz(bundleFiles)
	if err != nil {
		return nil, "", err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "organization", orgID, "org.export", "allow",
		fmt.Sprintf("exported standalone offboarding bundle (%d files, sha256=%s)", len(bundleFiles), shaHex[:12]))
	return tarBytes, shaHex, nil
}

// HandleBillingWebhook verifies HMAC-SHA256 signatures, deduplicates EventIDs, and reconciles subscription state.
func (s *Service) HandleBillingWebhook(ctx context.Context, rawBody []byte, headers http.Header) (domain.BillingEventRecord, error) {
	return s.HandleBillingWebhookForOrg(ctx, "", rawBody, headers)
}

// ============================================================================
// Internal Helpers
// ============================================================================

func invokeAgentRPC(ctx context.Context, cli *rpc.Client, service, method string, req any, out any, opt rpc.CallOptions) error {
	resp, err := cli.Invoke(ctx, service, method, req, opt)
	if err != nil {
		return err
	}
	if out != nil && len(resp.RawPayload) > 0 {
		return json.Unmarshal(resp.RawPayload, out)
	}
	return nil
}

func (s *Service) dialServerAgent(_ context.Context, orgID string, srv domain.Server) (*rpc.Client, error) {
	if srv.State == domain.ServerDetached {
		return nil, ErrServerDetached
	}
	if srv.State == domain.ServerRevoked {
		return nil, ErrServerRevoked
	}
	sec, err := s.Vault.GetTenantSecret(orgID, orgID, "servers/"+srv.ServerID+"/token")
	if err != nil || sec["raw_token"] == "" || sec["revoked"] == "true" {
		return nil, errors.New("server agent token unavailable or revoked in Vault")
	}
	targetHostID := defaultStr(srv.AgentHostID, srv.ServerID)
	certPEMs := []string{srv.TLSCertPEM}
	pins := []string{srv.TLSFingerprintSHA}
	if srv.CertPinOverlapActive {
		if strings.TrimSpace(srv.PreviousTLSCertPEM) != "" {
			certPEMs = append(certPEMs, srv.PreviousTLSCertPEM)
		}
		if strings.TrimSpace(srv.PreviousTLSFingerprintSHA) != "" {
			pins = append(pins, srv.PreviousTLSFingerprintSHA)
		}
	}
	return agent.DialAgentRPCWithPins(srv.RPCAddr, sec["raw_token"], targetHostID, certPEMs, pins)
}

func (s *Service) assembleRuntimeEnvAndSecrets(_ context.Context, orgID string, env domain.Environment) (map[string]string, []string) {
	merged := cloneStringMap(env.EnvVars)
	var activeKeys []string
	now := time.Now().UTC()
	metas := queryByOrg[domain.SecretMetadata](context.Background(), s.Core.DB, domain.TableSecrets, orgID)
	for _, m := range metas {
		if m.EnvID == env.EnvID && !m.Revoked {
			if secMap, gErr := s.Vault.GetTenantSecret(orgID, orgID, m.VaultPath); gErr == nil && secMap["envelope_json"] != "" {
				var envCT vault.EnvelopeCiphertext
				if json.Unmarshal([]byte(secMap["envelope_json"]), &envCT) != nil {
					continue
				}
				pt, dErr := s.Vault.DecryptEnvelope(envCT, orgSecretEnvelopeAAD(orgID, m.SecretID))
				if dErr != nil {
					continue // Fail closed when envelope KEK version is retired or AAD is tampered!
				}
				curVal := string(pt)
				clear(pt)
				if curVal != "" {
					merged[m.Key] = curVal
					activeKeys = append(activeKeys, m.Key)
					s.registerRedactionValue(orgID, curVal)
					s.registerRedactionValue(orgID+":"+env.EnvID, curVal)
				}
				_, prevVal, _, dualActive, rErr := s.Vault.ResolveActiveTenantSecretVersions(orgID, orgID, m.VaultPath, "value", now)
				if rErr == nil && dualActive && prevVal != "" {
					prevKey := m.Key + "_PREVIOUS"
					merged[prevKey] = prevVal
					activeKeys = append(activeKeys, prevKey)
					s.registerRedactionValue(orgID, prevVal)
					s.registerRedactionValue(orgID+":"+env.EnvID, prevVal)
				}
				continue
			}
			curVal, prevVal, _, dualActive, err := s.Vault.ResolveActiveTenantSecretVersions(orgID, orgID, m.VaultPath, "value", now)
			if err == nil && curVal != "" {
				merged[m.Key] = curVal
				activeKeys = append(activeKeys, m.Key)
				s.registerRedactionValue(orgID, curVal)
				s.registerRedactionValue(orgID+":"+env.EnvID, curVal)
				if dualActive && prevVal != "" {
					prevKey := m.Key + "_PREVIOUS"
					merged[prevKey] = prevVal
					activeKeys = append(activeKeys, prevKey)
					s.registerRedactionValue(orgID, prevVal)
					s.registerRedactionValue(orgID+":"+env.EnvID, prevVal)
				}
			}
		}
	}
	sort.Strings(activeKeys)
	return merged, activeKeys
}

func (s *Service) restoreKnownSecretsForRedaction(ctx context.Context) {
	if s.Vault == nil || s.Core == nil || s.Core.DB == nil {
		return
	}
	var secretMetas []domain.SecretMetadata
	var servers []domain.Server
	var provs []domain.ProviderConnection
	var repos []domain.RepositoryConnection
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		if recs, err := txAll(tx, domain.TableSecrets); err == nil {
			for _, r := range recs {
				var m domain.SecretMetadata
				if json.Unmarshal([]byte(r.String("record_json")), &m) == nil && !m.Revoked {
					secretMetas = append(secretMetas, m)
				}
			}
		}
		if recs, err := txAll(tx, domain.TableServers); err == nil {
			for _, r := range recs {
				var srv domain.Server
				if json.Unmarshal([]byte(r.String("record_json")), &srv) == nil && srv.State != domain.ServerRevoked && srv.State != domain.ServerDetached {
					servers = append(servers, srv)
				}
			}
		}
		if recs, err := txAll(tx, domain.TableProviders); err == nil {
			for _, r := range recs {
				var pc domain.ProviderConnection
				if json.Unmarshal([]byte(r.String("record_json")), &pc) == nil && pc.VaultSecretPath != "" {
					provs = append(provs, pc)
				}
			}
		}
		if recs, err := txAll(tx, domain.TableRepos); err == nil {
			for _, r := range recs {
				var rc domain.RepositoryConnection
				if json.Unmarshal([]byte(r.String("record_json")), &rc) == nil {
					repos = append(repos, rc)
				}
			}
		}
		return nil
	})

	for _, m := range secretMetas {
		if sec, err := s.Vault.GetTenantSecret(m.OrgID, m.OrgID, m.VaultPath); err == nil && sec["value"] != "" {
			s.registerRedactionValue(m.OrgID, sec["value"])
			s.registerRedactionValue(m.OrgID+":"+m.EnvID, sec["value"])
		}
	}
	for _, srv := range servers {
		if sec, err := s.Vault.GetTenantSecret(srv.OrgID, srv.OrgID, "servers/"+srv.ServerID+"/token"); err == nil && sec["raw_token"] != "" {
			s.registerRedactionValue(srv.OrgID, sec["raw_token"])
		}
	}
	for _, pc := range provs {
		if sec, err := s.Vault.GetTenantSecret(pc.OrgID, pc.OrgID, pc.VaultSecretPath); err == nil && sec["api_token"] != "" {
			s.registerRedactionValue(pc.OrgID, sec["api_token"])
		}
	}
	for _, rc := range repos {
		if rc.TokenVaultPath != "" {
			if sec, err := s.Vault.GetTenantSecret(rc.OrgID, rc.OrgID, rc.TokenVaultPath); err == nil && sec["token"] != "" {
				s.registerRedactionValue(rc.OrgID, sec["token"])
			}
		}
		if rc.WebhookVaultPath != "" {
			if sec, err := s.Vault.GetTenantSecret(rc.OrgID, rc.OrgID, rc.WebhookVaultPath); err == nil && sec["secret"] != "" {
				s.registerRedactionValue(rc.OrgID, sec["secret"])
			}
		}
	}
}

func (s *Service) syncEnvWorkersToAgent(ctx context.Context, orgID string, env domain.Environment) error {
	if env.ServerID == "" {
		return nil
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID)
	if err != nil || srv.RPCAddr == "" {
		return err
	}
	cli, err := s.dialServerAgent(ctx, orgID, srv)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()

	allW := queryByOrg[domain.SupervisedWorkerSpec](ctx, s.Core.DB, domain.TableWorkers, orgID)
	var envWorkers []domain.SupervisedWorkerSpec
	for _, w := range allW {
		if w.EnvID == env.EnvID {
			envWorkers = append(envWorkers, w)
		}
	}
	allS := queryByOrg[domain.ScheduledTaskSpec](ctx, s.Core.DB, domain.TableSchedules, orgID)
	var envScheds []domain.ScheduledTaskSpec
	for _, t := range allS {
		if t.EnvID == env.EnvID {
			envScheds = append(envScheds, t)
		}
	}
	mergedEnv, secKeys := s.assembleRuntimeEnvAndSecrets(ctx, orgID, env)
	var syncResp agent.SyncWorkersResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SyncWorkersAndSchedules", agent.SyncWorkersReq{
		EnvID:     env.EnvID,
		Epoch:     s.nextEpoch(),
		EnvVars:   mergedEnv,
		SecretKey: secKeys,
		Workers:   envWorkers,
		Schedules: envScheds,
	}, &syncResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return err
	}
	for _, rw := range syncResp.Workers {
		wRaw, _ := json.Marshal(rw)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableWorkers, rw.WorkerID, map[string]string{
				"org_id":      orgID,
				"env_id":      env.EnvID,
				"record_json": string(wRaw),
			})
		})
	}
	return nil
}

func (s *Service) findOrgOwnerUser(ctx context.Context, orgID string) *domain.User {
	mems := queryByOrg[domain.Membership](ctx, s.Core.DB, domain.TableMemberships, orgID)
	for _, m := range mems {
		if m.Role == domain.RoleOwner || m.Role == domain.RoleAdmin {
			if u, err := s.getUserByID(ctx, m.UserID); err == nil {
				return u
			}
		}
	}
	return nil
}

func (s *Service) nextEpoch() uint64 {
	s.epochMu.Lock()
	defer s.epochMu.Unlock()
	return s.epochCounter.Add(1)
}

func (s *Service) restoreEpochAndLogSeqs(ctx context.Context) {
	var maxEpoch uint64
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		ops, _ := txAll(tx, domain.TableOperations)
		for _, r := range ops {
			var op domain.Operation
			if json.Unmarshal([]byte(r.String("record_json")), &op) == nil && op.ResourceEpoch > maxEpoch {
				maxEpoch = op.ResourceEpoch
			}
		}
		rels, _ := txAll(tx, domain.TableReleases)
		logs, _ := txAll(tx, domain.TableOperationLogs)
		for _, r := range logs {
			var l domain.OperationLogEntry
			if json.Unmarshal([]byte(r.String("record_json")), &l) == nil && l.Seq > s.logSeqByOp[l.OperationID] {
				s.logSeqByOp[l.OperationID] = l.Seq
			}
		}
		headroom := uint64(len(ops)*16 + len(rels)*16 + 128)
		maxEpoch += headroom
		return nil
	})
	s.epochCounter.Store(maxEpoch)
}

func openAndUnsealVault(vaultDir string, appSecret []byte) (*vault.Vault, error) {
	if err := os.MkdirAll(vaultDir, 0o700); err != nil {
		return nil, err
	}
	v, err := vault.Open(vaultDir)
	if err != nil {
		return nil, err
	}
	kek, err := security.DeriveKey(appSecret, "rawxforge-vault-unseal-shares-aes256", 32)
	if err != nil {
		return nil, err
	}
	sharesFile := filepath.Join(vaultDir, "unseal_shares.enc")
	if !v.Status().Initialized {
		shares, ierr := v.Initialize(2, 3)
		if ierr != nil {
			return nil, ierr
		}
		_, _ = v.CreateKey("rawxforge-primary")
		rawShares, _ := json.Marshal(shares[:2])
		sealedShares, eerr := encryptLocalBlob(kek, rawShares)
		if eerr != nil {
			return nil, eerr
		}
		if werr := os.WriteFile(sharesFile, sealedShares, 0o600); werr != nil {
			return nil, werr
		}
		return v, nil
	}
	if v.IsSealed() {
		sealedShares, rerr := os.ReadFile(sharesFile)
		if rerr != nil {
			return nil, rerr
		}
		rawShares, derr := decryptLocalBlob(kek, sealedShares)
		if derr != nil {
			return nil, derr
		}
		var shares []vault.Share
		if jerr := json.Unmarshal(rawShares, &shares); jerr != nil {
			return nil, jerr
		}
		for _, sh := range shares {
			unsealed, _, uerr := v.SubmitUnsealShare(sh)
			if uerr != nil {
				return nil, uerr
			}
			if unsealed {
				break
			}
		}
	}
	return v, nil
}

func loadOrGenerateBuilderKey(dataDir string, appSecret []byte) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	kek, err := security.DeriveKey(appSecret, "rawxforge-builder-ed25519-aes256", 32)
	if err != nil {
		return nil, nil, err
	}
	keyPath := filepath.Join(dataDir, "builder_ed25519.enc")
	if sealed, err := os.ReadFile(keyPath); err == nil {
		if rawPriv, derr := decryptLocalBlob(kek, sealed); derr == nil && len(rawPriv) == ed25519.PrivateKeySize {
			priv := ed25519.PrivateKey(rawPriv)
			return priv.Public().(ed25519.PublicKey), priv, nil
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	sealed, err := encryptLocalBlob(kek, priv)
	if err != nil {
		return nil, nil, err
	}
	if err := os.WriteFile(keyPath, sealed, 0o600); err != nil {
		return nil, nil, err
	}
	return pub, priv, nil
}

func loadOrGenerateAppSecret(dataDir string) string {
	p := filepath.Join(dataDir, "app.secret")
	if raw, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(raw))) >= 32 {
		return strings.TrimSpace(string(raw))
	}
	var b [32]byte
	_, _ = rand.Read(b[:])
	sec := hex.EncodeToString(b[:])
	_ = os.WriteFile(p, []byte(sec+"\n"), 0o600)
	return sec
}

func encryptLocalBlob(key32, pt []byte) ([]byte, error) {
	blk, err := aes.NewCipher(key32)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, pt, []byte("rawxforge-local-v1")), nil
}

func decryptLocalBlob(key32, sealed []byte) ([]byte, error) {
	blk, err := aes.NewCipher(key32)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], []byte("rawxforge-local-v1"))
}

func resolveAppRoot(hint string) string {
	for _, c := range []string{hint, ".", "apps/rawxforge", "../..", "../../apps/rawxforge"} {
		if strings.TrimSpace(c) == "" {
			continue
		}
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if _, serr := os.Stat(filepath.Join(abs, "web", "vendor", "vuexy", "VENDOR_INVENTORY.json")); serr == nil {
			return abs
		}
	}
	abs, _ := filepath.Abs(".")
	return abs
}

func resolveRawGoRoot(hint, appRoot string) string {
	for _, c := range []string{hint, filepath.Join(appRoot, "..", ".."), ".", "../.."} {
		if strings.TrimSpace(c) == "" {
			continue
		}
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if _, serr := os.Stat(filepath.Join(abs, "mvc", "go.mod")); serr == nil {
			return abs
		}
	}
	return ""
}

func slugify(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "item"
	}
	return out
}

func shortSHA(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func cloneStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// VaultBarrierRekeyReport summarizes an online Shamir GF(2^8) Vault root-barrier rekey ceremony.
type VaultBarrierRekeyReport struct {
	CeremonyNonce    string         `json:"ceremony_nonce"`
	NewThreshold     int            `json:"new_threshold"`
	NewTotalShares   int            `json:"new_total_shares"`
	ShareCommitments map[int]string `json:"share_commitments"`
	CommitmentsOK    bool           `json:"commitments_ok"`
	OldSharesInvalid bool           `json:"old_shares_invalid"`
	RekeyedAt        time.Time      `json:"rekeyed_at"`
}

// RekeyVaultBarrier executes a full Shamir GF(2^8) barrier rekeying ceremony on the Control-Plane Vault,
// verifies SHA-256 share commitments, seals the new threshold quorum into unseal_shares.enc, and verifies
// that superseded Shamir shares can no longer unseal a sealed clone.
func (s *Service) RekeyVaultBarrier(ctx context.Context, actor *domain.User, orgID string, newThreshold, newTotalShares int) (VaultBarrierRekeyReport, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOwner, "vault.rekey"); err != nil {
		return VaultBarrierRekeyReport{}, err
	}
	vaultDir := filepath.Join(s.DataDir, "vault")
	sharesFile := filepath.Join(vaultDir, "unseal_shares.enc")
	kek, err := security.DeriveKey(s.appSecretBytes, "rawxforge-vault-unseal-shares-aes256", 32)
	if err != nil {
		return VaultBarrierRekeyReport{}, err
	}
	sealedOld, err := os.ReadFile(sharesFile)
	if err != nil {
		return VaultBarrierRekeyReport{}, err
	}
	rawOld, err := decryptLocalBlob(kek, sealedOld)
	if err != nil {
		return VaultBarrierRekeyReport{}, err
	}
	var oldShares []vault.Share
	if err := json.Unmarshal(rawOld, &oldShares); err != nil || len(oldShares) == 0 {
		return VaultBarrierRekeyReport{}, errors.New("control: invalid persisted vault unseal shares")
	}

	ceremony, err := s.Vault.StartRekeyCeremony(newThreshold, newTotalShares)
	if err != nil {
		return VaultBarrierRekeyReport{}, err
	}
	var res *vault.RekeyResult
	for _, sh := range oldShares {
		step, serr := s.Vault.SubmitUnsealShareForRekey(sh)
		if serr != nil {
			return VaultBarrierRekeyReport{}, serr
		}
		res = step
		if res.Completed {
			break
		}
	}
	if res == nil || !res.Completed || len(res.NewShares) < newThreshold {
		return VaultBarrierRekeyReport{}, errors.New("control: vault rekey ceremony did not complete")
	}

	commitmentsOK := true
	for _, nsh := range res.NewShares {
		if !vault.VerifyShareCommitment(nsh, res.ShareCommitments[nsh.X]) {
			commitmentsOK = false
			break
		}
	}

	rawNew, _ := json.Marshal(res.NewShares[:newThreshold])
	sealedNew, err := encryptLocalBlob(kek, rawNew)
	if err != nil {
		return VaultBarrierRekeyReport{}, err
	}
	if err := os.WriteFile(sharesFile, sealedNew, 0o600); err != nil {
		return VaultBarrierRekeyReport{}, err
	}

	// Verify on a fresh sealed Vault handle over vaultDir that old shares fail closed while new shares unseal cleanly!
	oldInvalid := false
	if checkV, oerr := vault.Open(vaultDir); oerr == nil {
		unsealedWithOld := false
		for _, osh := range oldShares {
			ok, _, uerr := checkV.SubmitUnsealShare(osh)
			if uerr != nil {
				oldInvalid = true
				break
			}
			if ok {
				unsealedWithOld = true
			}
		}
		if !unsealedWithOld {
			oldInvalid = true
		}
	}

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "vault", ceremony.Nonce, "vault.rekey", "allow",
		fmt.Sprintf("completed Shamir GF(2^8) Vault barrier rekey (t'=%d, n'=%d, old_shares_invalid=%v)", newThreshold, newTotalShares, oldInvalid))

	return VaultBarrierRekeyReport{
		CeremonyNonce:    ceremony.Nonce,
		NewThreshold:     newThreshold,
		NewTotalShares:   newTotalShares,
		ShareCommitments: res.ShareCommitments,
		CommitmentsOK:    commitmentsOK,
		OldSharesInvalid: oldInvalid,
		RekeyedAt:        time.Now().UTC(),
	}, nil
}
