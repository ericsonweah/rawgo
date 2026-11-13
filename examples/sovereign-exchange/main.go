package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/bft"
	"github.com/ericsonweah/rawgo/primitives/compliance"
	"github.com/ericsonweah/rawgo/primitives/disruptor"
	"github.com/ericsonweah/rawgo/primitives/geodb"
	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/schemareg"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/primitives/waf"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

// SovereignExchangePlatform is a flagship FinTech Exchange, Clearinghouse & Treasury Platform built on RawGo:
//  1. Multi-Symbol LMAX Disruptor Lock-Free Limit-Order Book (BTC-USD, ETH-USD) & VWAP Engine (`primitives/disruptor`)
//  2. Instant Double-Entry Clearinghouse, Escrow Margin & Merkle-Patricia StateRoot (`primitives/ledger`)
//  3. Beaver-Triple MPC Dark-Pool Block Crossing & R1CS/QAP Zero-Knowledge Proof-of-Solvency (`primitives/mpc`, `primitives/zkp`, `primitives/vault`)
//  4. Multi-Region MiCA (EU-ONLY) & SEC/CFTC (US-ONLY) GeoDB Sovereignty Router with Causal RYOW (`primitives/geodb`)
//  5. FULL_TRANSITIVE Schema Registry, v1->v2 Upcaster & Transactional Settlement CDC WAL Miner (`primitives/schemareg`)
//  6. Institutional SCIM 2.0 / SAML 2.0 Onboarding, KYC Crypto-Shredding & 3f+1 PBFT Clearing Finality (`primitives/iam`, `primitives/auth`, `primitives/compliance`, `primitives/bft`, `primitives/waf`)
//  7. NexosJS v0.2.0 Live Trading Terminal with Nested Layouts, Parallel Slots, Out-of-Order Suspense, Flight Wire & R1.49 Circuit-Breaker Epoch Recovery (`primitives/nexosjs`)
type SovereignExchangePlatform struct {
	mu               sync.Mutex
	Nexos            *nexosjs.Server
	Books            map[string]*disruptor.DisruptorMatchingEngine
	Ledger           *ledger.Engine
	FeePolicy        ledger.SettlementFeePolicy
	Receipts         []ledger.SettlementReceipt
	GeoRouter        *geodb.GeoRouter
	SchemaReg        *schemareg.SchemaRegistry
	SchemaMigrator   *schemareg.SchemaMigrator
	CDCMiner         *schemareg.CDCLogMiner
	SCIM             *iam.SCIMDirectory
	SAML             *iam.SAMLServiceProvider
	SAMLSigningKey   ed25519.PrivateKey
	AuthStore        auth.Store
	AuthJIT          *auth.JITProvisioner
	Compliance       *compliance.Engine
	BFT              *bft.Engine
	WAF              *waf.Shield
	Profiler         *telemetry.ContinuousProfiler
	baseProfileID    string
	currentProfileID string
	walSeq           uint64
}

func NewSovereignExchangePlatform() (*SovereignExchangePlatform, error) {
	ctx := context.Background()

	// 1. Initialize LMAX Disruptor Lock-Free Matching Engines & Double-Entry Clearinghouse Ledger
	btcEng, err := disruptor.NewDisruptorMatchingEngine("BTC-USD", 1024, disruptor.ProducerSingle)
	if err != nil {
		return nil, err
	}
	ethEng, err := disruptor.NewDisruptorMatchingEngine("ETH-USD", 1024, disruptor.ProducerSingle)
	if err != nil {
		return nil, err
	}

	led := ledger.NewEngine()
	// Mint initial institutional liquidity in cents ($10,000,000.00 = 1,000,000,000 cents)
	_, _ = led.Mint("mint-citadel", "mm-citadel-eu", 1_000_000_000)
	_, _ = led.Mint("mint-blackrock", "inst-blackrock-eu", 1_000_000_000)
	_, _ = led.Mint("mint-jane-street", "mm-janestreet-us", 1_000_000_000)

	// Seed resting BTC-USD L2 liquidity
	btcEng.PublishCommand(disruptor.OrderCommand{
		Command:      disruptor.CmdPlaceOrder,
		OrderID:      "seed-ask-1",
		AccountID:    "mm-citadel-eu",
		Symbol:       "BTC-USD",
		Side:         disruptor.SideSell,
		Type:         disruptor.OrderLimit,
		PriceTicks:   65_000_00,
		QuantityLots: 5,
	})
	btcEng.PublishCommand(disruptor.OrderCommand{
		Command:      disruptor.CmdPlaceOrder,
		OrderID:      "seed-bid-1",
		AccountID:    "inst-blackrock-eu",
		Symbol:       "BTC-USD",
		Side:         disruptor.SideBuy,
		Type:         disruptor.OrderLimit,
		PriceTicks:   64_900_00,
		QuantityLots: 5,
	})
	_, _ = btcEng.DrainAvailable()

	// 2. Multi-Region Sovereign GeoDB Router (MiCA EU-ONLY & SEC/CFTC US-ONLY)
	geoRouter := geodb.NewGeoRouter("sovereign-exchange-geodb")
	geoRouter.RegisterNode(geodb.RegionNode{
		NodeID: "eu-frankfurt-primary", Region: "eu-central-1", Zone: geodb.ZoneEUOnly,
		Role: geodb.RolePrimary, Healthy: true, LatencyMs: 1.8, AppliedLSN: 500,
	})
	geoRouter.RegisterNode(geodb.RegionNode{
		NodeID: "eu-dublin-replica", Region: "eu-west-1", Zone: geodb.ZoneEUOnly,
		Role: geodb.RoleReplica, Healthy: true, LatencyMs: 3.4, AppliedLSN: 500,
	})
	geoRouter.RegisterNode(geodb.RegionNode{
		NodeID: "us-virginia-primary", Region: "us-east-1", Zone: geodb.ZoneUSOnly,
		Role: geodb.RolePrimary, Healthy: true, LatencyMs: 1.5, AppliedLSN: 800,
	})
	geoRouter.SetTablePolicy(geodb.TableResidencyPolicy{
		Table:                      "mica_eu_settlement_ledger",
		RequiredZone:               geodb.ZoneEUOnly,
		AllowCrossZoneReadReplicas: false,
	})
	geoRouter.SetTablePolicy(geodb.TableResidencyPolicy{
		Table:                      "cftc_us_settlement_ledger",
		RequiredZone:               geodb.ZoneUSOnly,
		AllowCrossZoneReadReplicas: false,
	})

	// 3. FULL_TRANSITIVE Schema Registry & Settlement v1->v2 Upcaster Pipeline
	reg := schemareg.NewSchemaRegistry(schemareg.CompatFullTransitive)
	_, err = reg.Register("exchange.settlement", schemareg.SchemaDef{
		Name:   "SettlementReceipt",
		Format: schemareg.FormatJSON,
		Fields: []schemareg.FieldDef{
			{Name: "receipt_id", Type: schemareg.TypeString, Required: true},
			{Name: "symbol", Type: schemareg.TypeString, Required: true},
			{Name: "notional_cents", Type: schemareg.TypeInt64, Required: true},
		},
	})
	if err != nil {
		return nil, err
	}
	_, err = reg.Register("exchange.settlement", schemareg.SchemaDef{
		Name:   "SettlementReceipt",
		Format: schemareg.FormatJSON,
		Fields: []schemareg.FieldDef{
			{Name: "receipt_id", Type: schemareg.TypeString, Required: true},
			{Name: "symbol", Type: schemareg.TypeString, Required: true},
			{Name: "notional_cents", Type: schemareg.TypeInt64, Required: true},
			{Name: "clearing_jurisdiction", Type: schemareg.TypeString, Required: false, HasDefault: true, DefaultValue: "MiCA-EU-ONLY"},
		},
	})
	if err != nil {
		return nil, err
	}
	migrator := schemareg.NewSchemaMigrator(reg)
	migrator.RegisterStep("exchange.settlement", 1, 2, func(in map[string]any) (map[string]any, error) {
		if _, ok := in["clearing_jurisdiction"]; !ok {
			in["clearing_jurisdiction"] = "MiCA-EU-ONLY"
		}
		return in, nil
	})
	migrator.RegisterStep("exchange.settlement", 2, 1, func(in map[string]any) (map[string]any, error) {
		delete(in, "clearing_jurisdiction")
		return in, nil
	})
	cdcMiner := schemareg.NewCDCLogMiner(reg, migrator)
	cdcMiner.RegisterRoute(schemareg.OutboxRoute{
		Subject:             "exchange.settlement",
		Topic:               "cdc.exchange.settlements.v2",
		TargetSchemaVersion: 2,
	})

	// 4. Institutional IAM (SCIM 2.0 + SAML 2.0), KYC Compliance Crypto-Shredding, 3f+1 PBFT & WAF
	samlPub, samlPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	scimDir := iam.NewSCIMDirectory("/scim/v2")
	scimDir.AddRoleMappingRule(iam.RoleMappingRule{
		ID:         "scim-prime-dealer",
		MatchGroup: "Prime-Institutional-Dealers",
		GrantRoles: []string{"dealer.prime", "clearing.member", "treasury.auditor"},
	})
	authStore := auth.NewMemoryStore()
	authJIT := auth.NewJITProvisioner(authStore)
	scimDir.OnLifecycleEvent(func(event string, u *iam.SCIMUser, _ *iam.SCIMGroup) {
		if u != nil && (event == "user.created" || event == "user.updated") {
			_, _, _ = authJIT.ProvisionFederatedAccount(ctx, auth.FederatedIdentityClaims{
				TenantID:    "eu-desk",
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
		ExternalID:  "dealer-001",
		UserName:    "henrik.lindqvist@nordic-bank.eu",
		DisplayName: "Henrik Lindqvist",
		Active:      true,
		Emails:      []iam.SCIMEmail{{Value: "henrik.lindqvist@nordic-bank.eu", Primary: true}},
		Groups:      []string{"Prime-Institutional-Dealers"},
	})
	if err != nil {
		return nil, err
	}
	samlSP := iam.NewSAMLServiceProvider(
		"https://exchange.rawgo.local/saml/metadata",
		"https://exchange.rawgo.local/api/iam/saml/acs",
		[]string{"https://idp.nordic-bank.eu"},
		[]byte("sovereign-exchange-saml-secret"),
		samlPub,
	)
	samlSP.RoleRules = []iam.RoleMappingRule{
		{ID: "saml-prime-dealer", MatchGroup: "Prime-Institutional-Dealers", GrantRoles: []string{"dealer.prime", "clearing.member"}},
	}

	compEng, err := compliance.NewEngine("rawgo-sovereign-exchange")
	if err != nil {
		return nil, err
	}
	compEng.Lineage().RegisterNode(compliance.LineageNode{
		ID:               "exchange.fix.ingress",
		Kind:             compliance.NodeIngress,
		Name:             "Institutional Order & KYC Ingress",
		MaxSensitivity:   compliance.SensitivityCriticalPCI,
		EncryptionAtRest: true,
	})
	compEng.Lineage().RegisterNode(compliance.LineageNode{
		ID:               "exchange.geodb.mica_eu",
		Kind:             compliance.NodeStorageSink,
		Name:             "mica_eu_settlement_ledger (AES-256-GCM)",
		MaxSensitivity:   compliance.SensitivityCriticalPCI,
		EncryptionAtRest: true,
	})

	bftEng, err := bft.NewEngine([]string{"clearing-fra-0", "clearing-dub-1", "clearing-zur-2", "clearing-par-3"}, "sovereign-exchange-bft-secret")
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
	profiler := telemetry.NewContinuousProfiler(32)
	bSnap := profiler.CaptureSnapshot(telemetry.ProfileCPU, map[string]int64{
		"disruptor.OrderBook.Match":     14,
		"ledger.Engine.SettleTradeFill": 28,
		"zkp.Circuit.Prove":             52,
	})
	cSnap := profiler.CaptureSnapshot(telemetry.ProfileCPU, map[string]int64{
		"disruptor.OrderBook.Match":     9,
		"ledger.Engine.SettleTradeFill": 19,
		"zkp.Circuit.Prove":             41,
	})

	ex := &SovereignExchangePlatform{
		Books: map[string]*disruptor.DisruptorMatchingEngine{
			"BTC-USD": btcEng,
			"ETH-USD": ethEng,
		},
		Ledger: led,
		FeePolicy: ledger.SettlementFeePolicy{
			MakerFeeBps:        10,
			TakerFeeBps:        20,
			FeeTreasuryAccount: "exchange_fee_treasury",
		},
		GeoRouter:        geoRouter,
		SchemaReg:        reg,
		SchemaMigrator:   migrator,
		CDCMiner:         cdcMiner,
		SCIM:             scimDir,
		SAML:             samlSP,
		SAMLSigningKey:   samlPriv,
		AuthStore:        authStore,
		AuthJIT:          authJIT,
		Compliance:       compEng,
		BFT:              bftEng,
		WAF:              wafShield,
		Profiler:         profiler,
		baseProfileID:    bSnap.ID,
		currentProfileID: cSnap.ID,
	}

	if err := ex.initNexosTradingTerminal(); err != nil {
		return nil, err
	}
	return ex, nil
}

func (ex *SovereignExchangePlatform) initNexosTradingTerminal() error {
	plan, err := nexosjs.NewApplicationCompiler(nexosjs.CompilerOptions{
		Name:    "rawgo-sovereign-exchange",
		Profile: "production",
		Routes: []nexosjs.RouteSpec{
			{
				ID:         "desk-orderbook",
				Path:       "/desks/:deskId/orderbook",
				RenderMode: nexosjs.RenderModeStream,
				Islands: []nexosjs.IslandSpec{
					{
						ID:         "ticker-tape-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountTicker",
						Selector:   `[data-nexos-island="ticker-tape-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
					{
						ID:         "order-ticket-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountOrderTicket",
						Selector:   `[data-nexos-island="order-ticket-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
				},
				Actions: map[string]nexosjs.ActionPolicy{
					"placeOrder": {
						Guard:          "public",
						Ability:        "public",
						Schema:         map[string]any{"required": []string{"symbol", "side", "priceTicks", "quantityLots"}},
						ResponseSchema: map[string]any{"required": []string{"sequence"}},
					},
				},
			},
			{
				ID:         "desk-clearing",
				Path:       "/desks/:deskId/clearing",
				RenderMode: nexosjs.RenderModeServer,
				Islands: []nexosjs.IslandSpec{
					{
						ID:         "ticker-tape-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountTicker",
						Selector:   `[data-nexos-island="ticker-tape-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
					{
						ID:         "clearing-blotter-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountClearingBlotter",
						Selector:   `[data-nexos-island="clearing-blotter-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
				},
			},
			{
				ID:         "desk-treasury",
				Path:       "/desks/:deskId/treasury",
				RenderMode: nexosjs.RenderModeServer,
				Islands: []nexosjs.IslandSpec{
					{
						ID:         "ticker-tape-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountTicker",
						Selector:   `[data-nexos-island="ticker-tape-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
					{
						ID:         "zkp-solvency-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountZKPSolvency",
						Selector:   `[data-nexos-island="zkp-solvency-island"]`,
						Policy:     nexosjs.HydrationImmediate,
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
		CSRFSecret: []byte("sovereign-exchange-nexos-csrf-secret-2026"),
		PrincipalResolver: func(r *http.Request) *nexosjs.Principal {
			return &nexosjs.Principal{
				ID:        "henrik.lindqvist@nordic-bank.eu",
				TenantID:  "eu-desk",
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
				return fmt.Sprintf(`<div data-nexos-layout="root" class="sovereign-exchange-root"><div data-nexos-layout-outlet="root">%s</div></div>`, childHTML), nil
			},
		},
		{
			ID:             "desk-shell",
			SegmentKey:     "desks/:deskId",
			OutletSelector: `[data-nexos-layout-outlet="desk-shell"]`,
			Islands: []nexosjs.IslandSpec{
				{
					ID:         "ticker-tape-island",
					Module:     "/__nexos/runtime/index.js",
					ExportName: "mountTicker",
					Selector:   `[data-nexos-island="ticker-tape-island"]`,
					Policy:     nexosjs.HydrationImmediate,
				},
			},
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				deskID := nexosjs.EscapeAttribute(ctx.Params["deskId"])
				return fmt.Sprintf(
					`<section data-nexos-layout="desk-shell" data-desk-id="%s">`+
						`<header data-nexos-island="ticker-tape-island">Sovereign Desk: %s | BTC-USD | Epoch %s</header>`+
						`<aside data-nexos-slot="@sidebar"></aside>`+
						`<aside data-nexos-slot="@risk-inspector"></aside>`+
						`<div data-nexos-layout-outlet="desk-shell">%s</div>`+
						`</section>`,
					deskID, deskID, nexosjs.EscapeHTML(ctx.Generation.Epoch), childHTML,
				), nil
			},
		},
	}

	// Route 1: /desks/:deskId/orderbook (Out-of-Order Streaming Suspense: B2 L2 Book + VWAP flushes before B1 ZKP/MPC Solvency Audit)
	srv.BindRoute("desk-orderbook", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			return map[string]any{
				"deskId": ctx.Params["deskId"],
				"symbol": "BTC-USD",
				"view":   "orderbook",
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			b1 := nexosjs.SuspensePlaceholderHTML("B1", `<span>Proving Zero-Knowledge R1CS/QAP Reserve Solvency &amp; MPC Dark-Pool State...</span>`)
			b2 := nexosjs.SuspensePlaceholderHTML("B2", `<span>Streaming LMAX Disruptor L2 Depth &amp; VWAP...</span>`)
			return fmt.Sprintf(
				`<article data-page="desk-orderbook" data-desk="%s">`+
					`<h2>LMAX Disruptor Limit-Order Book (BTC-USD)</h2>`+
					`<div data-nexos-island="order-ticket-island">Order Ticket</div>`+
					`%s%s</article>`,
				nexosjs.EscapeAttribute(ctx.Params["deskId"]), b1, b2,
			), nil
		},
		ParallelSlots: map[string]nexosjs.PageRendererFunc{
			"@sidebar": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<nav data-slot-active="orderbook">Order Book | Clearing Blotter | ZKP Treasury</nav>`, nil
			},
			"@risk-inspector": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<div data-risk-panel="orderbook">Pre-Trade Escrow Margin: ACTIVE | Residency: MiCA EU-ONLY</div>`, nil
			},
		},
		SuspenseBoundaries: []nexosjs.SuspenseBoundarySpec{
			{
				ID:           "B1",
				FallbackHTML: `<span>Proving Zero-Knowledge R1CS/QAP Reserve Solvency &amp; MPC Dark-Pool State...</span>`,
				Loader: func(ctx *nexosjs.RenderContext) (string, error) {
					time.Sleep(25 * time.Millisecond)
					pf, err := ex.ProveInstitutionalSolvency(65_000_000, 10, 6_500_000)
					if err != nil {
						return "", err
					}
					return fmt.Sprintf(`<section data-resolved="B1">ZKP Solvency Proof Verified (Tau=%d, Constraints=1)</section>`, pf.Tau), nil
				},
			},
			{
				ID:           "B2",
				FallbackHTML: `<span>Streaming LMAX Disruptor L2 Depth &amp; VWAP...</span>`,
				Loader: func(ctx *nexosjs.RenderContext) (string, error) {
					time.Sleep(3 * time.Millisecond)
					ex.mu.Lock()
					vwap, filled := ex.Books["BTC-USD"].Book.ComputeVWAP(disruptor.SideBuy, 3)
					ex.mu.Unlock()
					return fmt.Sprintf(`<section data-resolved="B2">L2 Best Ask VWAP (3 BTC): %d ticks (%d lots available)</section>`, vwap, filled), nil
				},
			},
		},
		Actions: map[string]nexosjs.ActionHandlerFunc{
			"placeOrder": func(ctx *nexosjs.ActionInvocationContext) (map[string]any, error) {
				symbol, _ := ctx.Body["symbol"].(string)
				if symbol == "" {
					symbol = "BTC-USD"
				}
				sideStr, _ := ctx.Body["side"].(string)
				side := disruptor.SideBuy
				if sideStr == "SELL" {
					side = disruptor.SideSell
				}
				priceF, _ := ctx.Body["priceTicks"].(float64)
				qtyF, _ := ctx.Body["quantityLots"].(float64)
				rec, err := ex.SubmitAndSettleOrder(ctx.Context, disruptor.OrderCommand{
					OrderID:      fmt.Sprintf("ord-%s", ctx.IdempotencyKey),
					AccountID:    "inst-blackrock-eu",
					Symbol:       symbol,
					Side:         side,
					Type:         disruptor.OrderLimit,
					PriceTicks:   int64(priceF),
					QuantityLots: int64(qtyF),
				})
				if err != nil {
					return nil, err
				}
				return rec, nil
			},
		},
	})

	// Route 2: /desks/:deskId/clearing (Double-Entry Ledger Clearing, CDC WAL Outbox & PBFT Finality)
	srv.BindRoute("desk-clearing", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			ex.mu.Lock()
			settledCount := len(ex.Receipts)
			ex.mu.Unlock()
			return map[string]any{
				"deskId":       ctx.Params["deskId"],
				"view":         "clearing",
				"settledCount": settledCount,
				"stateRoot":    ex.currentStateRoot(),
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article data-page="desk-clearing" data-desk="%s">`+
					`<h2>Double-Entry Clearinghouse &amp; PBFT Finality</h2>`+
					`<div data-nexos-island="clearing-blotter-island">Merkle StateRoot: %s</div>`+
					`</article>`,
				nexosjs.EscapeAttribute(ctx.Params["deskId"]),
				nexosjs.EscapeHTML(ex.currentStateRoot()),
			), nil
		},
		ParallelSlots: map[string]nexosjs.PageRendererFunc{
			"@sidebar": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<nav data-slot-active="clearing">Double-Entry Blotter | SchemaReg CDC | PBFT Quorum</nav>`, nil
			},
			"@risk-inspector": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<div data-risk-panel="clearing">Maker Fee: 10 bps | Taker Fee: 20 bps</div>`, nil
			},
		},
	})

	// Route 3: /desks/:deskId/treasury (MPC Dark-Pool, ZKP Proof-of-Solvency & GDPR Art. 17 Crypto-Shredding)
	srv.BindRoute("desk-treasury", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			return map[string]any{
				"deskId":          ctx.Params["deskId"],
				"view":            "treasury",
				"treasuryBalance": ex.Ledger.Balance("exchange_fee_treasury"),
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article data-page="desk-treasury" data-desk="%s">`+
					`<h2>Sovereign Treasury, ZKP Proof-of-Solvency &amp; MPC Dark Pool</h2>`+
					`<div data-nexos-island="zkp-solvency-island">R1CS/QAP Verifier Ready</div>`+
					`</article>`,
				nexosjs.EscapeAttribute(ctx.Params["deskId"]),
			), nil
		},
		ParallelSlots: map[string]nexosjs.PageRendererFunc{
			"@sidebar": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<nav data-slot-active="treasury">ZKP Solvency | MPC Dark Pool | KYC Shredding</nav>`, nil
			},
			"@risk-inspector": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<div data-risk-panel="treasury">Sovereignty: MiCA EU-ONLY &amp; SEC/CFTC US-ONLY</div>`, nil
			},
		},
	})

	ex.Nexos = srv
	return nil
}

// SubmitAndSettleOrder publishes an order into the LMAX Disruptor RingBuffer, drains fills,
// settles any matched trades into the double-entry Ledger, and mines a v1->v2 CDC settlement envelope.
func (ex *SovereignExchangePlatform) SubmitAndSettleOrder(ctx context.Context, cmd disruptor.OrderCommand) (map[string]any, error) {
	ex.mu.Lock()
	defer ex.mu.Unlock()

	if cmd.Symbol == "" {
		cmd.Symbol = "BTC-USD"
	}
	eng, ok := ex.Books[cmd.Symbol]
	if !ok {
		return nil, fmt.Errorf("unknown orderbook symbol %q", cmd.Symbol)
	}
	if cmd.Command == 0 {
		cmd.Command = disruptor.CmdPlaceOrder
	}
	prevFills := len(eng.Fills)
	seq := eng.PublishCommand(cmd)
	_, _ = eng.DrainAvailable()

	newFills := eng.Fills[prevFills:]
	var settledReceipts []ledger.SettlementReceipt
	var cdcEnvelopes []schemareg.RoutedStreamEnvelope

	for _, f := range newFills {
		receipt, err := ex.Ledger.SettleTradeFill(ledger.OrderSettlementFill{
			MatchSequence:  f.MatchSequence,
			Symbol:         f.Symbol,
			MakerOrderID:   f.MakerOrderID,
			MakerAccountID: f.MakerAccountID,
			TakerOrderID:   f.TakerOrderID,
			TakerAccountID: f.TakerAccountID,
			TakerSide:      string(f.TakerSide),
			PriceTicks:     f.PriceTicks,
			QuantityLots:   f.QuantityLots,
			NotionalCents:  f.NotionalCents,
		}, ex.FeePolicy)
		if err != nil {
			return nil, err
		}
		ex.Receipts = append(ex.Receipts, receipt)
		settledReceipts = append(settledReceipts, receipt)

		// Emit a v1 settlement WAL event and mine + upcast it to v2 via SchemaReg CDCLogMiner
		ex.walSeq++
		routed, err := ex.CDCMiner.MineBatch([]schemareg.WALChangeEvent{
			{
				LSN:           ex.walSeq,
				TxID:          fmt.Sprintf("tx-settle-%d", f.MatchSequence),
				Committed:     true,
				Subject:       "exchange.settlement",
				SchemaVersion: 1,
				Operation:     "INSERT",
				Key:           receipt.TxID,
				After: map[string]any{
					"receipt_id":     receipt.TxID,
					"symbol":         f.Symbol,
					"notional_cents": receipt.NotionalCents,
				},
			},
		})
		if err != nil {
			return nil, err
		}
		cdcEnvelopes = append(cdcEnvelopes, routed...)
	}

	return map[string]any{
		"sequence":        seq,
		"fillsMatched":    len(newFills),
		"settledReceipts": settledReceipts,
		"cdcEnvelopes":    cdcEnvelopes,
		"ledgerStateRoot": ex.currentStateRoot(),
	}, nil
}

func (ex *SovereignExchangePlatform) currentStateRoot() string {
	return ex.Ledger.ProveAccount("treasury_genesis").RootHash
}

// ExecuteMPCDarkPoolCross computes the confidential settlement notional (price * quantity)
// across 3 custodial MPC parties using Beaver triples without revealing cleartext price or quantity to individual nodes.
func (ex *SovereignExchangePlatform) ExecuteMPCDarkPoolCross(priceTicks, quantityLots uint64) (uint64, *vault.CustodialBeaverTriple, error) {
	const parties = 3
	pShares, err := mpc.ShareSecret(priceTicks, parties)
	if err != nil {
		return 0, nil, err
	}
	qShares, err := mpc.ShareSecret(quantityLots, parties)
	if err != nil {
		return 0, nil, err
	}
	triple, err := mpc.GenerateBeaverTriple(parties)
	if err != nil {
		return 0, nil, err
	}
	custodialTriple, err := vault.DealCustodialBeaverTriple(parties)
	if err != nil {
		return 0, nil, err
	}
	productShares, err := mpc.MultiplyWithBeaverTriple(pShares, qShares, triple)
	if err != nil {
		return 0, nil, err
	}
	return mpc.ReconstructSecret(productShares), custodialTriple, nil
}

// ProveInstitutionalSolvency constructs a 1-constraint R1CS/QAP arithmetic circuit (`units * unitPrice = totalReserve`),
// generates a succinct Zero-Knowledge Proof, and verifies it through both `zkp.Circuit.Verify` and `vault.VerifyQAPAttestation`.
func (ex *SovereignExchangePlatform) ProveInstitutionalSolvency(totalReserve, secretUnits, secretUnitPrice uint64) (zkp.Proof, error) {
	c := zkp.NewCircuit()
	wReserve := c.AllocPublic() // wire 1
	wUnits := c.AllocSecret()   // wire 2
	wPrice := c.AllocSecret()   // wire 3
	c.AddConstraint(map[int]uint64{wUnits: 1}, map[int]uint64{wPrice: 1}, map[int]uint64{wReserve: 1})

	pf, err := c.Prove([]uint64{1, totalReserve, secretUnits, secretUnitPrice})
	if err != nil {
		return zkp.Proof{}, err
	}
	if err := c.Verify(pf); err != nil {
		return zkp.Proof{}, err
	}
	if err := vault.VerifyQAPAttestation(vault.QAPAttestation{
		Tau:            pf.Tau,
		NumConstraints: len(c.Constraints),
		ATau:           pf.ATau,
		BTau:           pf.BTau,
		CTau:           pf.CTau,
		HTau:           pf.HTau,
	}); err != nil {
		return zkp.Proof{}, err
	}
	return pf, nil
}

// RunFullExchangeAudit executes a comprehensive end-to-end trade, clearing, MPC dark-pool, ZKP solvency,
// GeoDB MiCA/CFTC sovereignty, KYC crypto-shredding, and PBFT finality audit.
func (ex *SovereignExchangePlatform) RunFullExchangeAudit(ctx context.Context) (map[string]any, error) {
	// 1. Match & Settle an institutional crossing order on BTC-USD (5 lots @ $65,000.00 = 325,000,000 cents notional)
	tradeRes, err := ex.SubmitAndSettleOrder(ctx, disruptor.OrderCommand{
		OrderID:      "audit-buy-1",
		AccountID:    "inst-blackrock-eu",
		Symbol:       "BTC-USD",
		Side:         disruptor.SideBuy,
		Type:         disruptor.OrderLimit,
		PriceTicks:   65_000_00,
		QuantityLots: 5,
	})
	if err != nil {
		return nil, err
	}

	// 2. Execute MPC Dark-Pool Block Cross (12 lots @ 65,000_00 ticks = 78,000,000 cents notional)
	darkNotional, custodialTriple, err := ex.ExecuteMPCDarkPoolCross(6_500_000, 12)
	if err != nil || darkNotional != 78_000_000 {
		return nil, fmt.Errorf("mpc dark pool cross failed: notional=%d err=%v", darkNotional, err)
	}

	// 3. Prove Zero-Knowledge R1CS/QAP Institutional Solvency (10 BTC * 6,500,000 cents = 65,000,000 cents)
	zkProof, err := ex.ProveInstitutionalSolvency(65_000_000, 10, 6_500_000)
	if err != nil {
		return nil, fmt.Errorf("zkp solvency proof failed: %v", err)
	}

	// 4. Verify MiCA EU-ONLY Sovereignty Routing & Causal Read-Your-Own-Writes
	euWritePlan, err := ex.GeoRouter.CompileAndRoute(geodb.QueryIntent{
		Table:        "mica_eu_settlement_ledger",
		PartitionKey: "inst-blackrock-eu",
		SQL:          "INSERT INTO mica_eu_settlement_ledger (account_id, net_cents) VALUES ('inst-blackrock-eu', 32500000)",
		RequiredZone: geodb.ZoneEUOnly,
	})
	if err != nil {
		return nil, err
	}
	_, causalTok, _ := ex.GeoRouter.RecordWriteCommit(euWritePlan.SelectedNode.NodeID, "inst-blackrock-eu", 501, time.Now().UTC().UnixMilli())
	euReadPlan, err := ex.GeoRouter.CompileAndRoute(geodb.QueryIntent{
		Table:        "mica_eu_settlement_ledger",
		PartitionKey: "inst-blackrock-eu",
		SQL:          "SELECT net_cents FROM mica_eu_settlement_ledger WHERE account_id = 'inst-blackrock-eu'",
		RequiredZone: geodb.ZoneEUOnly,
		CausalToken:  causalTok,
	})
	if err != nil {
		return nil, err
	}

	// 5. Verify KYC PII Classification, Per-Trader AES-256-GCM Seal & GDPR Art. 17 Crypto-Shredding
	piiRep := compliance.ClassifyPayload(map[string]any{
		"email": "henrik.lindqvist@nordic-bank.eu",
		"iban":  "DE89370400440532013000",
		"ssn":   "123-45-6789",
	})
	sealedKYC, err := ex.Compliance.EncryptSubjectData("trader-kyc-99", "tax.tin", []byte("SE-990102-4411"))
	if err != nil {
		return nil, err
	}
	shredCert, err := ex.Compliance.CryptoShredSubject("trader-kyc-99", "GDPR-Art17-Offboarding", "compliance@exchange.rawgo.local")
	if err != nil {
		return nil, err
	}
	_, decAfterShredErr := ex.Compliance.DecryptSubjectData(sealedKYC)
	evidence := ex.Compliance.GenerateEvidenceBundle()
	if err := compliance.VerifyEvidenceBundle(evidence); err != nil {
		return nil, err
	}

	// 6. Commit Clearing Epoch StateRoot via 3f+1 PBFT Consensus Quorum
	leader := ex.BFT.CurrentLeader()
	prop, err := ex.BFT.ProposeBlock(leader, []byte("stateRoot:"+ex.currentStateRoot()))
	if err != nil {
		return nil, err
	}
	for _, val := range []string{"clearing-fra-0", "clearing-dub-1", "clearing-zur-2"} {
		_, _, _ = ex.BFT.CastVote(val, bft.PhasePrepare, prop.View, prop.Height, prop.BlockHash)
	}
	var commitQC *bft.QuorumCertificate
	for _, val := range []string{"clearing-fra-0", "clearing-dub-1", "clearing-zur-2"} {
		qc, _, err := ex.BFT.CastVote(val, bft.PhaseCommit, prop.View, prop.Height, prop.BlockHash)
		if err != nil {
			return nil, err
		}
		if qc != nil {
			commitQC = qc
		}
	}

	return map[string]any{
		"ok":    true,
		"trade": tradeRes,
		"mpcDarkPool": map[string]any{
			"clearedNotionalCents": darkNotional,
			"custodialParties":     len(custodialTriple.AShares),
		},
		"zkpSolvency": map[string]any{
			"verified": true,
			"tau":      zkProof.Tau,
			"hTau":     zkProof.HTau,
		},
		"sovereignGeoDB": map[string]any{
			"writeNode":             euWritePlan.SelectedNode.NodeID,
			"readNodeAfterRYOW":     euReadPlan.SelectedNode.NodeID,
			"fencedLaggingReplicas": euReadPlan.FencedStaleReplicas,
			"enforcedZone":          euWritePlan.EnforcedZone,
		},
		"compliance": map[string]any{
			"piiFindings":        len(piiRep.Findings),
			"shredCertificateID": shredCert.CertificateID,
			"unrecoverable":      decAfterShredErr != nil,
			"evidenceVerified":   true,
		},
		"pbftClearingFinality": map[string]any{
			"blockHash":  prop.BlockHash,
			"quorumSize": commitQC.QuorumSize,
		},
		"feeTreasuryBalanceCents": ex.Ledger.Balance("exchange_fee_treasury"),
	}, nil
}

func (ex *SovereignExchangePlatform) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/exchange/audit" && r.Method == http.MethodGet:
		res, err := ex.RunFullExchangeAudit(r.Context())
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
		return

	case r.URL.Path == "/api/exchange/orders" && r.Method == http.MethodPost:
		var cmd disruptor.OrderCommand
		if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		res, err := ex.SubmitAndSettleOrder(r.Context(), cmd)
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
		return

	case r.URL.Path == "/api/exchange/halt-and-rewind-epoch" && r.Method == http.MethodPost:
		var req struct {
			Epoch  string `json:"epoch"`
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Epoch == "" {
			req.Epoch = "r1-49-circuit-breaker-e2"
		}
		if req.Reason == "" {
			req.Reason = "market-volatility-circuit-breaker"
		}
		nextGen, cleaned, err := ex.Nexos.Recovery().AdvanceEpoch(req.Epoch, "", req.Reason)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":           true,
			"generation":   nextGen,
			"cleanedCount": cleaned,
		})
		return
	}

	ex.Nexos.ServeHTTP(w, r)
}

func main() {
	ex, err := NewSovereignExchangePlatform()
	if err != nil {
		panic(err)
	}
	audit, err := ex.RunFullExchangeAudit(context.Background())
	if err != nil {
		panic(err)
	}
	raw, _ := json.MarshalIndent(audit, "", "  ")
	fmt.Printf("RawGo Sovereign FinTech Exchange, Clearinghouse & Treasury Platform Verified:\n%s\n", string(raw))
}
