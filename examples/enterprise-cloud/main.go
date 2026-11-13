package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/bft"
	"github.com/ericsonweah/rawgo/primitives/cicd"
	"github.com/ericsonweah/rawgo/primitives/compliance"
	"github.com/ericsonweah/rawgo/primitives/disruptor"
	"github.com/ericsonweah/rawgo/primitives/geodb"
	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/schemareg"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawtest "github.com/ericsonweah/rawgo/primitives/test"
	"github.com/ericsonweah/rawgo/primitives/vector"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// EnterpriseControlPlane is the flagship multi-tenant reference application combining:
//  1. NexosJS v0.2.0 SSR, Nested Layouts, Parallel Slots, Out-of-Order Suspense, Flight Wire & R1.49 Epoch Recovery
//  2. Passkeys/Auth + Enterprise IAM SCIM 2.0 & SAML 2.0 JIT Federation
//  3. Immutable Compliance PII/PHI Classifier, Lineage DAG & GDPR Art. 17 Crypto-Shredding
//  4. Supply-Chain SPDX 2.3 / CycloneDX 1.5 SBOM & SLSA v1.0 DSSE Admission Gate
//  5. LMAX Disruptor Lock-Free Order-Book & Instant Double-Entry Ledger Settlement
//  6. Schema Registry + CDC WAL Miner & Multi-Region GeoDB Sovereignty Router
//  7. Hybrid BM25 + HNSW Vector Reciprocal Rank Fusion (RRF) Incident RAG
//  8. 3f+1 PBFT + Raft Quorum Consensus, BPF/CRS WAF, Chaos/Jepsen Linearizability & Live Telemetry Flamegraphs
type EnterpriseControlPlane struct {
	mu             sync.Mutex
	Nexos          *nexosjs.Server
	SCIM           *iam.SCIMDirectory
	SAML           *iam.SAMLServiceProvider
	SAMLSigningKey ed25519.PrivateKey
	AuthStore      auth.Store
	AuthJIT        *auth.JITProvisioner
	Compliance     *compliance.Engine
	SBOMInventory  sbom.Inventory
	SBOMPubKey     ed25519.PublicKey
	SBOMPrivKey    ed25519.PrivateKey
	CICDBridge     *cicd.SupplyChainAdmissionGate
	MatchingEngine *disruptor.DisruptorMatchingEngine
	LedgerEngine   *ledger.Engine
	SchemaReg      *schemareg.SchemaRegistry
	SchemaMigrator *schemareg.SchemaMigrator
	CDCMiner       *schemareg.CDCLogMiner
	GeoRouter      *geodb.GeoRouter
	Search         *search.Engine
	Vectors        *vector.Index
	BFT            *bft.Engine
	RaftGuard      *raft.BFTQuorumGuard
	WAF            *waf.Shield
	Chaos          *resilience.ChaosEngine
	Profiler       *telemetry.ContinuousProfiler

	baselineProfileID string
	currentProfileID  string
	orderCount        int
}

func NewEnterpriseControlPlane() (*EnterpriseControlPlane, error) {
	ctx := context.Background()

	// 1. IAM SCIM 2.0 + SAML 2.0 + Auth JIT Bridge
	samlPub, samlPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	scimDir := iam.NewSCIMDirectory("/scim/v2")
	scimDir.AddRoleMappingRule(iam.RoleMappingRule{
		ID:         "scim-sre-admin",
		MatchGroup: "sre-principals",
		GrantRoles: []string{"security.admin", "compliance.officer"},
	})
	authStore := auth.NewMemoryStore()
	authJIT := auth.NewJITProvisioner(authStore)
	scimDir.OnLifecycleEvent(func(event string, u *iam.SCIMUser, _ *iam.SCIMGroup) {
		if u == nil {
			return
		}
		if event == "user.created" || event == "user.updated" {
			_, _, _ = authJIT.ProvisionFederatedAccount(ctx, auth.FederatedIdentityClaims{
				TenantID:    "acme",
				ProviderKey: "scim:" + u.ID,
				Email:       u.PrimaryEmail(),
				Username:    u.UserName,
				DisplayName: u.DisplayName,
				Roles:       u.Roles,
				Active:      u.Active,
			}, auth.MethodSCIM)
		}
	})
	_, err = scimDir.CreateUser(iam.SCIMUser{
		ExternalID:  "ext-op-01",
		UserName:    "elena.vance@acme.example",
		DisplayName: "Elena Vance",
		Active:      true,
		Emails:      []iam.SCIMEmail{{Value: "elena.vance@acme.example", Type: "work", Primary: true}},
		Groups:      []string{"sre-principals"},
	})
	if err != nil {
		return nil, err
	}

	samlSP := iam.NewSAMLServiceProvider(
		"https://enterprise.rawgo.local/saml/metadata",
		"https://enterprise.rawgo.local/api/iam/saml/acs",
		[]string{"https://idp.enterprise.rawgo.local"},
		[]byte("enterprise-cloud-saml-hmac-secret"),
		samlPub,
	)
	samlSP.RoleRules = []iam.RoleMappingRule{
		{ID: "saml-sre-admin", MatchGroup: "sre-principals", GrantRoles: []string{"security.admin", "compliance.officer"}},
	}

	// 2. Compliance Engine, PII/PHI Classifier & Lineage DAG
	compEng, err := compliance.NewEngine("rawgo-enterprise-cloud")
	if err != nil {
		return nil, err
	}
	compEng.Lineage().RegisterNode(compliance.LineageNode{
		ID:               "cloud.http.ingress",
		Kind:             compliance.NodeIngress,
		Name:             "POST /tenants/acme",
		MaxSensitivity:   compliance.SensitivityCriticalPCI,
		EncryptionAtRest: true,
	})
	compEng.Lineage().RegisterNode(compliance.LineageNode{
		ID:               "cloud.geodb.eu",
		Kind:             compliance.NodeStorageSink,
		Name:             "eu_sovereign_customers",
		MaxSensitivity:   compliance.SensitivityCriticalPCI,
		EncryptionAtRest: true,
	})

	// 3. SBOM & SLSA v1.0 DSSE Supply-Chain Gate
	sbomPub, sbomPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte("github.com/ericsonweah/rawgo/primitives/nexosjs@v0.2.0"))
	inv := sbom.Inventory{
		DocumentName: "RawGo-Enterprise-Cloud",
		Namespace:    "https://rawgo.local/spdxdocs/enterprise-cloud",
		CreatedAt:    time.Now().UTC(),
		CreatorTool:  "RawGo-SBOM-Engine-1.0",
		Components: []sbom.Component{
			{
				ID:                 "SPDXRef-Go-nexosjs",
				Name:               "github.com/ericsonweah/rawgo/primitives/nexosjs",
				Version:            "v0.2.0",
				Kind:               sbom.KindGoModule,
				PURL:               "pkg:golang/github.com/ericsonweah/rawgo/primitives/nexosjs@v0.2.0",
				License:            "Apache-2.0",
				Supplier:           "Organization: RawGo First-Party",
				SHA256:             hex.EncodeToString(sum[:]),
				ZeroThirdPartyDeps: true,
			},
		},
	}
	cicdGate := cicd.NewSupplyChainAdmissionGate()

	// 4. LMAX Disruptor LOB + Double-Entry Ledger Settlement
	matchEng, err := disruptor.NewDisruptorMatchingEngine("BTC-USD", 1024, disruptor.ProducerSingle)
	if err != nil {
		return nil, err
	}
	ledEng := ledger.NewEngine()
	_, _ = ledEng.Mint("mint-maker", "liquidity-maker", 50_000_000)
	_, _ = ledEng.Mint("mint-buyer", "treasury-buyer", 50_000_000)

	// 5. Schema Registry + CDC Miner & GeoDB Sovereignty Router
	reg := schemareg.NewSchemaRegistry(schemareg.CompatFullTransitive)
	migrator := schemareg.NewSchemaMigrator(reg)
	cdcMiner := schemareg.NewCDCLogMiner(reg, migrator)

	geoRouter := geodb.NewGeoRouter("cloud-geodb-coord")
	geoRouter.RegisterNode(geodb.RegionNode{
		NodeID: "eu-frankfurt-primary", Region: "eu-central-1", Zone: geodb.ZoneEUOnly,
		Role: geodb.RolePrimary, Healthy: true, LatencyMs: 2.0, AppliedLSN: 100,
	})
	geoRouter.RegisterNode(geodb.RegionNode{
		NodeID: "eu-dublin-replica", Region: "eu-west-1", Zone: geodb.ZoneEUOnly,
		Role: geodb.RoleReplica, Healthy: true, LatencyMs: 4.0, AppliedLSN: 100,
	})
	geoRouter.SetTablePolicy(geodb.TableResidencyPolicy{
		Table:                      "eu_sovereign_customers",
		RequiredZone:               geodb.ZoneEUOnly,
		AllowCrossZoneReadReplicas: false,
	})

	// 6. Hybrid BM25 + HNSW Vector Incident RAG
	searchEng := search.NewMemory(search.Options{DefaultHighlightFields: []string{"title", "summary", "body"}})
	vecIdx := vector.NewMemory(vector.Options{Metric: vector.MetricCosine, M: 16, EfConstruction: 64, EfSearch: 32})
	runbooks := []struct {
		id, title, body string
	}{
		{
			id:    "runbook-epoch-recovery",
			title: "NexosJS R1.49 Operational Epoch Recovery & Rollback",
			body:  "When a snapshot restore advances x-nexos-epoch, stale client mutations receive 409 Conflict NEXOS_RECOVERY_EPOCH_MISMATCH and useOptimistic automatically rolls back pending projections.",
		},
		{
			id:    "runbook-bft-quorum",
			title: "PBFT 3f+1 Quorum Certificate & Equivocation Slashing",
			body:  "Requires 2f+1 validator signatures across PRE_PREPARE, PREPARE, and COMMIT phases before Raft log commitment.",
		},
	}
	for _, rb := range runbooks {
		_ = searchEng.Index(ctx, search.Document{
			ID:     rb.id,
			Fields: map[string]string{"title": rb.title, "body": rb.body},
		})
		_ = vecIdx.UpsertText(ctx, rb.id, rb.title+" "+rb.body, map[string]string{"title": rb.title})
	}

	// 7. 3f+1 PBFT + Raft Consensus, WAF, Chaos/Jepsen & Telemetry Profiler
	validators := []string{"val-eu-0", "val-eu-1", "val-us-2", "val-ap-3"}
	bftEng, err := bft.NewEngine(validators, "enterprise-cloud-bft-secret")
	if err != nil {
		return nil, err
	}
	raftGuard, err := raft.NewBFTQuorumGuard(validators, "enterprise-cloud-raft-secret")
	if err != nil {
		return nil, err
	}
	wafShield := waf.NewShield(waf.ShieldOptions{
		BlockScoreThreshold:     50,
		TarpitScoreThreshold:    30,
		ChallengeScoreThreshold: 20,
		RateBucketCapacity:      100,
		RateRefillPerSecond:     25,
	})
	chaosEng := resilience.NewChaosEngine(2026)
	profiler := telemetry.NewContinuousProfiler(32)
	baseSnap := profiler.CaptureSnapshot(telemetry.ProfileCPU, map[string]int64{
		"runtime.main;nexosjs.RenderRoute;geodb.Route": 120,
		"runtime.main;disruptor.OrderBook.Submit":      40,
	})
	currSnap := profiler.CaptureSnapshot(telemetry.ProfileCPU, map[string]int64{
		"runtime.main;nexosjs.RenderRoute;geodb.Route": 95,
		"runtime.main;disruptor.OrderBook.Submit":      18,
		"runtime.main;search.SearchHybrid":             32,
	})

	cp := &EnterpriseControlPlane{
		SCIM:              scimDir,
		SAML:              samlSP,
		SAMLSigningKey:    samlPriv,
		AuthStore:         authStore,
		AuthJIT:           authJIT,
		Compliance:        compEng,
		SBOMInventory:     inv,
		SBOMPubKey:        sbomPub,
		SBOMPrivKey:       sbomPriv,
		CICDBridge:        cicdGate,
		MatchingEngine:    matchEng,
		LedgerEngine:      ledEng,
		SchemaReg:         reg,
		SchemaMigrator:    migrator,
		CDCMiner:          cdcMiner,
		GeoRouter:         geoRouter,
		Search:            searchEng,
		Vectors:           vecIdx,
		BFT:               bftEng,
		RaftGuard:         raftGuard,
		WAF:               wafShield,
		Chaos:             chaosEng,
		Profiler:          profiler,
		baselineProfileID: baseSnap.ID,
		currentProfileID:  currSnap.ID,
	}

	if err := cp.initNexosServer(); err != nil {
		return nil, err
	}
	return cp, nil
}

func (cp *EnterpriseControlPlane) initNexosServer() error {
	plan, err := nexosjs.NewApplicationCompiler(nexosjs.CompilerOptions{
		Name:    "rawgo-enterprise-cloud",
		Profile: "production",
		Routes: []nexosjs.RouteSpec{
			{
				ID:         "tenant-overview",
				Path:       "/tenants/:tenantId/overview",
				RenderMode: nexosjs.RenderModeStream,
				Islands: []nexosjs.IslandSpec{
					{
						ID:         "tenant-nav-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountNav",
						Selector:   `[data-nexos-island="tenant-nav-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
					{
						ID:         "telemetry-flamegraph-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountFlamegraph",
						Selector:   `[data-nexos-island="telemetry-flamegraph-island"]`,
						Policy:     nexosjs.HydrationVisible,
					},
				},
			},
			{
				ID:         "tenant-governance",
				Path:       "/tenants/:tenantId/governance",
				RenderMode: nexosjs.RenderModeServer,
				Islands: []nexosjs.IslandSpec{
					{
						ID:         "tenant-nav-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountNav",
						Selector:   `[data-nexos-island="tenant-nav-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
					{
						ID:         "compliance-shred-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountCompliance",
						Selector:   `[data-nexos-island="compliance-shred-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
				},
			},
			{
				ID:         "tenant-trading",
				Path:       "/tenants/:tenantId/trading",
				RenderMode: nexosjs.RenderModeServer,
				Islands: []nexosjs.IslandSpec{
					{
						ID:         "tenant-nav-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountNav",
						Selector:   `[data-nexos-island="tenant-nav-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
					{
						ID:         "orderbook-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountOrderBook",
						Selector:   `[data-nexos-island="orderbook-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
				},
				Actions: map[string]nexosjs.ActionPolicy{
					"submitOrder": {
						Guard:          "public",
						Ability:        "public",
						Schema:         map[string]any{"required": []string{"priceTicks", "quantity"}},
						ResponseSchema: map[string]any{"required": []string{"orderCount"}},
					},
				},
			},
		},
	}).Compile()
	if err != nil {
		return err
	}

	srv, err := nexosjs.NewServer(nexosjs.ServerOptions{
		Manifest:   &plan.Manifest,
		CSRFSecret: []byte("enterprise-cloud-nexos-csrf-secret-key-2026"),
		PrincipalResolver: func(r *http.Request) *nexosjs.Principal {
			return &nexosjs.Principal{
				ID:        "elena.vance@acme.example",
				TenantID:  "acme",
				Guards:    map[string]bool{"public": true, "session": true},
				Abilities: map[string]bool{"public": true, "*": true},
			}
		},
	})
	if err != nil {
		return err
	}

	sharedLayouts := []nexosjs.LayoutRuntimeBinding{
		{
			ID:             "root",
			SegmentKey:     "root",
			OutletSelector: `[data-nexos-layout-outlet="root"]`,
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				return fmt.Sprintf(`<div data-nexos-layout="root" class="enterprise-cloud-shell"><div data-nexos-layout-outlet="root">%s</div></div>`, childHTML), nil
			},
		},
		{
			ID:             "tenant-shell",
			SegmentKey:     "tenants/:tenantId",
			OutletSelector: `[data-nexos-layout-outlet="tenant-shell"]`,
			Islands: []nexosjs.IslandSpec{
				{
					ID:         "tenant-nav-island",
					Module:     "/__nexos/runtime/index.js",
					ExportName: "mountNav",
					Selector:   `[data-nexos-island="tenant-nav-island"]`,
					Policy:     nexosjs.HydrationImmediate,
				},
			},
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				tid := nexosjs.EscapeAttribute(ctx.Params["tenantId"])
				return fmt.Sprintf(
					`<section data-nexos-layout="tenant-shell" data-tenant-id="%s">`+
						`<header data-nexos-island="tenant-nav-island">Tenant Control Plane: %s (Epoch %s)</header>`+
						`<aside data-nexos-slot="@sidebar"></aside>`+
						`<aside data-nexos-slot="@inspector"></aside>`+
						`<div data-nexos-layout-outlet="tenant-shell">%s</div>`+
						`</section>`,
					tid, tid, nexosjs.EscapeHTML(ctx.Generation.Epoch), childHTML,
				), nil
			},
		},
	}

	// Route 1: /tenants/:tenantId/overview (Out-of-Order Streaming Suspense + Hybrid RAG + PBFT Quorum)
	srv.BindRoute("tenant-overview", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			return map[string]any{
				"tenantId": ctx.Params["tenantId"],
				"section":  "overview",
				"epoch":    srv.Recovery().Current().Epoch,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			b1 := nexosjs.SuspensePlaceholderHTML("B1", `<span>Synthesizing Hybrid BM25+HNSW Incident Runbooks...</span>`)
			b2 := nexosjs.SuspensePlaceholderHTML("B2", `<span>Verifying 3f+1 PBFT Consensus Quorum...</span>`)
			return fmt.Sprintf(
				`<article data-page="tenant-overview" data-tenant="%s">`+
					`<h2>Multi-Tenant Operator Overview</h2>`+
					`<div data-nexos-island="telemetry-flamegraph-island">Live Differential CPU Flamegraph</div>`+
					`%s%s</article>`,
				nexosjs.EscapeAttribute(ctx.Params["tenantId"]), b1, b2,
			), nil
		},
		ParallelSlots: map[string]nexosjs.PageRendererFunc{
			"@sidebar": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<nav data-slot-view="overview">Overview | Governance | Trading</nav>`, nil
			},
			"@inspector": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<div data-inspector-view="overview">WAF: ACTIVE | GeoDB: EU-ONLY</div>`, nil
			},
		},
		SuspenseBoundaries: []nexosjs.SuspenseBoundarySpec{
			{
				ID:           "B1",
				FallbackHTML: `<span>Synthesizing Hybrid BM25+HNSW Incident Runbooks...</span>`,
				Loader: func(ctx *nexosjs.RenderContext) (string, error) {
					time.Sleep(25 * time.Millisecond)
					vHits, _ := cp.Vectors.SearchText(ctx.Context, "epoch recovery rollback", 5, nil)
					cands := make([]search.VectorCandidate, 0, len(vHits))
					for _, vh := range vHits {
						cands = append(cands, search.VectorCandidate{ID: vh.ID, Score: float64(vh.Score), Metadata: vh.Metadata})
					}
					res, err := cp.Search.SearchHybrid(ctx.Context, search.HybridSearchRequest{
						Query:      "epoch recovery rollback",
						VectorHits: cands,
						Limit:      3,
					})
					topDoc := "runbook-epoch-recovery"
					if err == nil && res != nil && len(res.Hits) > 0 {
						topDoc = res.Hits[0].ID
					}
					return fmt.Sprintf(`<section data-resolved-boundary="B1">Hybrid RRF Top Runbook: <strong>%s</strong></section>`, nexosjs.EscapeHTML(topDoc)), nil
				},
			},
			{
				ID:           "B2",
				FallbackHTML: `<span>Verifying 3f+1 PBFT Consensus Quorum...</span>`,
				Loader: func(ctx *nexosjs.RenderContext) (string, error) {
					time.Sleep(4 * time.Millisecond)
					return fmt.Sprintf(`<section data-resolved-boundary="B2">PBFT Quorum Size: <strong>%d</strong> (Leader: %s)</section>`, cp.BFT.QuorumSize(), nexosjs.EscapeHTML(cp.BFT.CurrentLeader())), nil
				},
			},
		},
	})

	// Route 2: /tenants/:tenantId/governance (SCIM/SAML IAM, Compliance Crypto-Shredding, SBOM/SLSA, GeoDB EU-ONLY)
	srv.BindRoute("tenant-governance", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			return map[string]any{
				"tenantId":      ctx.Params["tenantId"],
				"section":       "governance",
				"residencyZone": string(geodb.ZoneEUOnly),
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article data-page="tenant-governance" data-tenant="%s">`+
					`<h2>Sovereign Governance, IAM, Compliance &amp; Supply Chain</h2>`+
					`<div data-nexos-island="compliance-shred-island">GDPR Art. 17 Crypto-Shredding Ready (Zone: EU-ONLY)</div>`+
					`</article>`,
				nexosjs.EscapeAttribute(ctx.Params["tenantId"]),
			), nil
		},
		ParallelSlots: map[string]nexosjs.PageRendererFunc{
			"@sidebar": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<nav data-slot-view="governance">SCIM 2.0 | SAML 2.0 | GDPR Shred | SLSA v1.0</nav>`, nil
			},
			"@inspector": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<div data-inspector-view="governance">Compliance Vault: Ed25519 Signed</div>`, nil
			},
		},
	})

	// Route 3: /tenants/:tenantId/trading (LMAX Disruptor LOB + Double-Entry Ledger Settlement + Optimistic Action)
	srv.BindRoute("tenant-trading", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			cp.mu.Lock()
			cnt := cp.orderCount
			cp.mu.Unlock()
			return map[string]any{
				"tenantId":   ctx.Params["tenantId"],
				"section":    "trading",
				"orderCount": cnt,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article data-page="tenant-trading" data-tenant="%s">`+
					`<h2>LMAX Disruptor Order-Book &amp; Instant Double-Entry Ledger Settlement</h2>`+
					`<div data-nexos-island="orderbook-island">Symbol: BTC-USD</div>`+
					`</article>`,
				nexosjs.EscapeAttribute(ctx.Params["tenantId"]),
			), nil
		},
		ParallelSlots: map[string]nexosjs.PageRendererFunc{
			"@sidebar": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<nav data-slot-view="trading">BTC-USD LOB | Ledger | CDC WAL</nav>`, nil
			},
			"@inspector": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<div data-inspector-view="trading">RingBuffer: Lock-Free 0-Alloc</div>`, nil
			},
		},
		Actions: map[string]nexosjs.ActionHandlerFunc{
			"submitOrder": func(ctx *nexosjs.ActionInvocationContext) (map[string]any, error) {
				cp.mu.Lock()
				cp.orderCount++
				cnt := cp.orderCount
				cp.mu.Unlock()
				return map[string]any{
					"orderCount": cnt,
					"symbol":     "BTC-USD",
					"epoch":      srv.Recovery().Current().Epoch,
				}, nil
			},
		},
	})

	cp.Nexos = srv
	return nil
}

// ExecuteControlPlaneVerification runs an end-to-end diagnostic across all 10 enterprise subsystems
// and returns a structured verification report.
func (cp *EnterpriseControlPlane) ExecuteControlPlaneVerification(ctx context.Context) (map[string]any, error) {
	// 1. IAM SCIM 2.0 + SAML 2.0 Assertion + JIT Session Token
	now := time.Now().UTC()
	samlXML, err := iam.BuildSignedSAMLResponse(
		"resp-cloud-01",
		"https://idp.enterprise.rawgo.local",
		"https://enterprise.rawgo.local/api/iam/saml/acs",
		"req-cloud-01",
		iam.SAMLAssertion{
			ID:                "assert-cloud-01",
			IssueInstant:      now.Format(time.RFC3339),
			Issuer:            "https://idp.enterprise.rawgo.local",
			SubjectNameID:     "elena.vance@acme.example",
			NotBefore:         now.Add(-1 * time.Minute).Format(time.RFC3339),
			NotOnOrAfter:      now.Add(5 * time.Minute).Format(time.RFC3339),
			Audience:          "https://enterprise.rawgo.local/saml/metadata",
			AuthnContextClass: "urn:oasis:names:tc:SAML:2.0:ac:classes:PasswordProtectedTransport",
			Attributes: []iam.SAMLAttribute{
				{Name: "groups", Values: []string{"sre-principals"}},
			},
		},
		nil,
		cp.SAMLSigningKey,
	)
	if err != nil {
		return nil, err
	}
	validatedSAML, err := cp.SAML.ValidateSAMLResponse(samlXML, now)
	if err != nil {
		return nil, err
	}
	acct, principal, err := cp.AuthJIT.ProvisionFederatedAccount(ctx, auth.FederatedIdentityClaims{
		TenantID:    "acme",
		ProviderKey: "saml:" + validatedSAML.Issuer + "|" + validatedSAML.SubjectEmail,
		Email:       validatedSAML.SubjectEmail,
		DisplayName: "Elena Vance",
		Roles:       validatedSAML.GrantedRoles,
		Active:      true,
	}, auth.MethodSAML2)
	if err != nil {
		return nil, err
	}

	// 2. Compliance PII Classification + GDPR Art. 17 Crypto-Shredding + Signed Evidence Bundle
	piiRep := compliance.ClassifyPayload(map[string]any{
		"email": "elena.vance@acme.example",
		"ssn":   "123-45-6789",
	})
	encEnv, err := cp.Compliance.EncryptSubjectData("subj-cloud-01", "customer.ssn", []byte("123-45-6789"))
	if err != nil {
		return nil, err
	}
	shredCert, err := cp.Compliance.CryptoShredSubject("subj-cloud-01", "GDPR-Art17-Request", "dpo@acme.example")
	if err != nil {
		return nil, err
	}
	_, decAfterShredErr := cp.Compliance.DecryptSubjectData(encEnv)
	evidenceBundle := cp.Compliance.GenerateEvidenceBundle()
	if err := compliance.VerifyEvidenceBundle(evidenceBundle); err != nil {
		return nil, err
	}

	// 3. SBOM SPDX 2.3 / CycloneDX 1.5 + SLSA v1.0 DSSE Admission Gate
	dsseEnv, _, err := sbom.BuildAndSignSLSAProvenance(
		[]sbom.InTotoSubject{{Name: "rawgo-enterprise-cloud", Digest: map[string]string{"sha256": strings.Repeat("b", 64)}}},
		"https://rawgo.local/cicd/isolated-build@v1",
		"https://ci.rawgo.local/builders/release-v1",
		"inv-cloud-001",
		strings.Repeat("c", 40),
		"key-enterprise-cloud-01",
		cp.SBOMPrivKey,
	)
	if err != nil {
		return nil, err
	}
	verdict, err := sbom.VerifyReleaseAdmission(sbom.AdmissionPolicy{
		TrustedPublicKey:          cp.SBOMPubKey,
		RequireZeroThirdPartyDeps: true,
	}, dsseEnv, cp.SBOMInventory, map[string]string{"rawgo-enterprise-cloud": strings.Repeat("b", 64)})
	if err != nil {
		return nil, err
	}
	gateRec := cp.CICDBridge.RecordAdmission("enterprise-cloud-release", "v0.2.0", verdict.BuilderID, verdict.ComponentCount, verdict.ZeroThirdPartyOK, verdict.Admitted)

	// 4. LMAX Disruptor LOB + Double-Entry Ledger Settlement
	cp.MatchingEngine.PublishCommand(disruptor.OrderCommand{
		Command:      disruptor.CmdPlaceOrder,
		OrderID:      "ord-maker-1",
		AccountID:    "liquidity-maker",
		Symbol:       "BTC-USD",
		Side:         disruptor.SideSell,
		Type:         disruptor.OrderLimit,
		PriceTicks:   60_000,
		QuantityLots: 2,
	})
	cp.MatchingEngine.PublishCommand(disruptor.OrderCommand{
		Command:      disruptor.CmdPlaceOrder,
		OrderID:      "ord-buyer-1",
		AccountID:    "treasury-buyer",
		Symbol:       "BTC-USD",
		Side:         disruptor.SideBuy,
		Type:         disruptor.OrderLimit,
		PriceTicks:   60_000,
		QuantityLots: 2,
	})
	_, _ = cp.MatchingEngine.DrainAvailable()
	if len(cp.MatchingEngine.Fills) == 0 {
		return nil, fmt.Errorf("expected disruptor fill")
	}
	fill := cp.MatchingEngine.Fills[len(cp.MatchingEngine.Fills)-1]
	settleReceipt, err := cp.LedgerEngine.SettleTradeFill(ledger.OrderSettlementFill{
		MatchSequence:  fill.MatchSequence,
		Symbol:         fill.Symbol,
		MakerOrderID:   fill.MakerOrderID,
		MakerAccountID: fill.MakerAccountID,
		TakerOrderID:   fill.TakerOrderID,
		TakerAccountID: fill.TakerAccountID,
		TakerSide:      string(fill.TakerSide),
		PriceTicks:     fill.PriceTicks,
		QuantityLots:   fill.QuantityLots,
		NotionalCents:  fill.NotionalCents,
	}, ledger.SettlementFeePolicy{
		MakerFeeBps:        10,
		TakerFeeBps:        20,
		FeeTreasuryAccount: "exchange_fee_treasury",
	})
	if err != nil {
		return nil, err
	}

	// 5. GeoDB EU-ONLY Sovereignty Router & Causal Read-Your-Own-Writes
	writePlan, err := cp.GeoRouter.CompileAndRoute(geodb.QueryIntent{
		Table:        "eu_sovereign_customers",
		PartitionKey: "acme-eu-01",
		SQL:          "INSERT INTO eu_sovereign_customers (id) VALUES ('acme-eu-01')",
		RequiredZone: geodb.ZoneEUOnly,
	})
	if err != nil {
		return nil, err
	}
	_, causalTok, _ := cp.GeoRouter.RecordWriteCommit(writePlan.SelectedNode.NodeID, "acme-eu-01", 101, time.Now().UTC().UnixMilli())
	readPlan, err := cp.GeoRouter.CompileAndRoute(geodb.QueryIntent{
		Table:        "eu_sovereign_customers",
		PartitionKey: "acme-eu-01",
		SQL:          "SELECT * FROM eu_sovereign_customers WHERE id = 'acme-eu-01'",
		RequiredZone: geodb.ZoneEUOnly,
		CausalToken:  causalTok,
	})
	if err != nil {
		return nil, err
	}

	// 6. 3f+1 PBFT + Raft Consensus Quorum
	leader := cp.BFT.CurrentLeader()
	prop, err := cp.BFT.ProposeBlock(leader, []byte("cloud-config-epoch-v2"))
	if err != nil {
		return nil, err
	}
	for _, val := range []string{"val-eu-0", "val-eu-1", "val-us-2"} {
		_, _, _ = cp.BFT.CastVote(val, bft.PhasePrepare, prop.View, prop.Height, prop.BlockHash)
	}
	var commitQC *bft.QuorumCertificate
	for _, val := range []string{"val-eu-0", "val-eu-1", "val-us-2"} {
		qc, _, err := cp.BFT.CastVote(val, bft.PhaseCommit, prop.View, prop.Height, prop.BlockHash)
		if err != nil {
			return nil, err
		}
		if qc != nil {
			commitQC = qc
		}
	}

	// 7. WAF SQLi/XSS Inspection + Chaos/Jepsen Linearizability Check
	wafEvent := cp.WAF.Inspect(waf.RequestPacket{
		ClientIP: "198.51.100.42",
		Method:   http.MethodGet,
		Path:     "/tenants/acme/governance",
		RawQuery: "filter=1'%20OR%20'1'='1",
	}, nil)
	linRes := rawtest.CheckLinearizability([]rawtest.HistoryOp{
		{ID: 1, ClientID: "c1", OpType: "write", Input: "epoch-v2", InvokeTime: 1, CompleteTime: 2},
		{ID: 2, ClientID: "c2", OpType: "read", Output: "epoch-v2", InvokeTime: 3, CompleteTime: 4},
	}, rawtest.RegisterModel(""))

	// 8. Live Telemetry Differential Flamegraph SVG
	diff, err := cp.Profiler.DiffSnapshots(cp.baselineProfileID, cp.currentProfileID)
	if err != nil {
		return nil, err
	}
	svg := telemetry.RenderDiffFlamegraphSVG(diff, 960)

	return map[string]any{
		"ok": true,
		"iam": map[string]any{
			"samlSubject":  validatedSAML.SubjectEmail,
			"jitAccountID": acct.ID,
			"jitRoles":     principal.Roles,
		},
		"compliance": map[string]any{
			"piiDetected":        len(piiRep.Findings),
			"shredCertificateID": shredCert.CertificateID,
			"unrecoverableAfter": decAfterShredErr != nil,
			"evidenceVerified":   true,
		},
		"sbomAndSLSA": map[string]any{
			"admitted":   gateRec.Admitted,
			"components": verdict.ComponentCount,
		},
		"disruptorAndLedger": map[string]any{
			"fillsMatched":  len(cp.MatchingEngine.Fills),
			"settledAmount": settleReceipt.NotionalCents,
		},
		"geoDB": map[string]any{
			"writePrimary": writePlan.SelectedNode.NodeID,
			"readReplica":  readPlan.SelectedNode.NodeID,
			"zone":         writePlan.EnforcedZone,
		},
		"consensus": map[string]any{
			"blockHash":  prop.BlockHash,
			"quorumSize": commitQC.QuorumSize,
		},
		"wafAndChaos": map[string]any{
			"wafAttackVerdict": wafEvent.Verdict,
			"linearizable":     linRes.Linearizable,
		},
		"telemetry": map[string]any{
			"flamegraphBytes": len(svg),
		},
	}, nil
}

func (cp *EnterpriseControlPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/cloud/summary" && r.Method == http.MethodGet:
		report, err := cp.ExecuteControlPlaneVerification(r.Context())
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(report)
		return

	case r.URL.Path == "/api/cloud/recovery/advance-epoch" && r.Method == http.MethodPost:
		var req struct {
			Epoch  string `json:"epoch"`
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Epoch == "" {
			req.Epoch = "r1-49-restored"
		}
		if req.Reason == "" {
			req.Reason = "operator-snapshot-restore"
		}
		nextGen, cleanedCount, err := cp.Nexos.Recovery().AdvanceEpoch(req.Epoch, "", req.Reason)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":           true,
			"generation":   nextGen,
			"cleanedCount": cleanedCount,
		})
		return

	case r.URL.Path == "/api/cloud/telemetry/flamegraph.svg" && r.Method == http.MethodGet:
		diff, err := cp.Profiler.DiffSnapshots(cp.baselineProfileID, cp.currentProfileID)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		svg := telemetry.RenderDiffFlamegraphSVG(diff, 960)
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		_, _ = w.Write([]byte(svg))
		return
	}

	cp.Nexos.ServeHTTP(w, r)
}

func main() {
	cp, err := NewEnterpriseControlPlane()
	if err != nil {
		panic(err)
	}
	summary, err := cp.ExecuteControlPlaneVerification(context.Background())
	if err != nil {
		panic(err)
	}
	raw, _ := json.MarshalIndent(summary, "", "  ")
	fmt.Printf("RawGo Enterprise Multi-Tenant Control Plane Reference Application Verified:\n%s\n", string(raw))
}
