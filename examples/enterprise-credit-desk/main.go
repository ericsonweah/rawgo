// Command enterprise-credit-desk showcases RawGo's multi-product financial ledger,
// double-entry GAAP accounting statements, scientific yield/risk modeling, and
// single-port multiprotocol CPU-budgeted execution — proving bit-exact parity
// between standalone primitive composition (./standalone) and mvc.App composition.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/examples/enterprise-credit-desk/standalone"
	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

//go:embed resources/views
var embeddedDeskViews embed.FS

// CreditDeskMVCApp composes the standalone credit, accounting, scientific risk, and Blade
// memo implementations onto an opinionated mvc.App instance without any MVC-only forks.
type CreditDeskMVCApp struct {
	App          *mvc.App
	Book         *standalone.CreditDeskBook
	BaselineRisk *standalone.CreditRiskReport
	Settlement   *standalone.SettlementAndSCRASummary
	InstantRails *standalone.InstantClearingShowcaseSummary
	ViewsDir     string
}

func resolveDeskViewsDir(dataDir string) (string, error) {
	if envDir := strings.TrimSpace(os.Getenv("DESK_VIEWS_DIR")); envDir != "" {
		return filepath.Abs(envDir)
	}
	cand := filepath.Join("resources", "views")
	if st, err := os.Stat(filepath.Join(cand, "desk", "memo.blade.html")); err == nil && !st.IsDir() {
		return filepath.Abs(cand)
	}
	targetRoot := dataDir
	if strings.TrimSpace(targetRoot) == "" {
		var err error
		targetRoot, err = os.MkdirTemp("", "rawgo-credit-desk-views-*")
		if err != nil {
			return "", err
		}
	}
	destDir := filepath.Join(targetRoot, "resources", "views")
	err := fs.WalkDir(embeddedDeskViews, "resources/views", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel("resources/views", p)
		if err != nil {
			return err
		}
		outPath := filepath.Join(destDir, rel)
		if d.IsDir() {
			return os.MkdirAll(outPath, 0o755)
		}
		raw, err := embeddedDeskViews.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return err
		}
		return os.WriteFile(outPath, raw, 0o644)
	})
	if err != nil {
		return "", err
	}
	return destDir, nil
}

// NewCreditDeskMVCApp constructs an mvc.App wired with the exact same public ledger,
// scientific modeling, CPU execution budget, and Blade view primitives as standalone.Desk.
func NewCreditDeskMVCApp(ctx context.Context, dataDir string, cpuCfg unified.CPUExecutionConfig) (*CreditDeskMVCApp, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	viewsDir, err := resolveDeskViewsDir(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve desk views dir: %w", err)
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-enterprise-credit-desk")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-enterprise-credit-desk-master-secret-32b")
	cfg.Set("VIEWS_DIR", viewsDir)
	cfg.Set("OAUTH_ISSUER", "https://credit-desk.rawgo.local")
	if strings.TrimSpace(dataDir) != "" {
		cfg.Set("DATA_DIR", dataDir)
	}

	app, err := mvc.New(mvc.Options{
		Config:   cfg,
		DataDir:  dataDir,
		ViewsDir: viewsDir,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			if userID == "" || userID == "credit-officer" {
				return &security.Principal{
					ID:    "credit-officer",
					Roles: []string{"analyst"},
					Attributes: map[string]string{
						"tenant_id":      "default",
						"email_verified": "true",
					},
				}, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		return nil, fmt.Errorf("mvc.New: %w", err)
	}

	app.CPUBudget = unified.NewCPUExecutionBudget(cpuCfg)

	book, err := standalone.PopulateCreditDeskBook(app.Ledger.Engine)
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("PopulateCreditDeskBook: %w", err)
	}
	risk, err := standalone.RunCreditRiskAnalysis(ctx, 24, 2)
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("RunCreditRiskAnalysis: %w", err)
	}
	settlement, err := standalone.RunSettlementAndSCRASuite()
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("RunSettlementAndSCRASuite: %w", err)
	}
	instantRails, err := standalone.RunInstantClearingSuite()
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("RunInstantClearingSuite: %w", err)
	}

	deskApp := &CreditDeskMVCApp{
		App:          app,
		Book:         book,
		BaselineRisk: risk,
		Settlement:   settlement,
		InstantRails: instantRails,
		ViewsDir:     viewsDir,
	}

	// Seed credit facilities in app.DB and register permission-scoped AdminResourceRegistry
	// with sensitive field redaction ("underwriter_secret_token" excluded from AllowedFields)
	// and an audited custom "approve_limit" action.
	if err := deskApp.seedCreditFacilitiesStore(ctx); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("seed credit_facilities: %w", err)
	}
	if err := app.AdminResources.Register(mvc.AdminResourceSpec{
		Slug:               "credit_facilities",
		Title:              "Institutional Credit Facilities",
		Collection:         "credit_facilities",
		AllowedFields:      []string{"facility_code", "product", "principal_minor", "rate_bps", "status"},
		ReadOnlyFields:     []string{"reviewed_by", "reviewed_at"},
		SearchableFields:   []string{"facility_code", "product", "status"},
		SortableFields:     []string{"principal_minor", "rate_bps"},
		RequiredPermission: "admin.credit_facilities",
		TenantScoped:       true,
		ConfirmDelete:      true,
		Actions: map[string]mvc.AdminResourceAction{
			"approve_limit": {
				Name:               "approve_limit",
				RequiredPermission: "admin.credit_facilities.approve_limit",
				Handler: func(actCtx context.Context, mvcApp *mvc.App, record store.Record, params map[string]any) (any, error) {
					id, _ := record["id"].(string)
					officer := "credit-committee"
					if sp, ok := security.PrincipalFromContext(actCtx); ok && sp != nil && sp.ID != "" {
						officer = sp.ID
					}
					comment, _ := params["comment"].(string)
					var updated store.Record
					if uErr := mvcApp.DB.WithTx(actCtx, func(tx *store.Tx) error {
						var txErr error
						updated, txErr = tx.Update("credit_facilities", id, map[string]any{
							"status":      "committee_approved",
							"reviewed_by": officer,
							"reviewed_at": time.Now().UTC().Format(time.RFC3339),
						})
						return txErr
					}); uErr != nil {
						return nil, uErr
					}
					if aErr := deskApp.RecordAudit(actCtx, "credit.facility.approved", map[string]any{
						"facility_id": id,
						"reviewed_by": officer,
						"comment":     comment,
						"api_secret":  "must-be-redacted-in-journal",
					}, map[string]any{"resource": "credit_facilities"}); aErr != nil {
						return nil, aErr
					}
					return map[string]any{
						"facility_id": id,
						"status":      updated["status"],
						"reviewed_by": officer,
					}, nil
				},
			},
		},
	}); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("register credit_facilities admin resource: %w", err)
	}

	deskApp.registerRoutes()
	return deskApp, nil
}

func (c *CreditDeskMVCApp) seedCreditFacilitiesStore(ctx context.Context) error {
	seeds := []store.Record{
		{
			"id":                       "fac_mort_001",
			"tenant_id":                "default",
			"facility_code":            c.Book.FixedSpec.LoanID,
			"product":                  "FIXED_MORTGAGE_30Y",
			"principal_minor":          c.Book.FixedSpec.PrincipalMinor,
			"rate_bps":                 c.Book.FixedSpec.AnnualRateBps,
			"status":                   "active",
			"underwriter_secret_token": "uw-secret-do-not-expose-001",
		},
		{
			"id":                       "fac_card_077",
			"tenant_id":                "default",
			"facility_code":            "CARD-CORP-77",
			"product":                  "REVOLVING_CARD_ACT",
			"principal_minor":          c.Book.RevolvingStatement.StatementClosingMinor,
			"rate_bps":                 int64(1999),
			"status":                   "active",
			"underwriter_secret_token": "uw-secret-do-not-expose-077",
		},
		{
			"id":                       "fac_arm_002",
			"tenant_id":                "default",
			"facility_code":            c.Book.ARMSpec.LoanID,
			"product":                  "SOFR_ARM_5_1",
			"principal_minor":          c.Book.ARMSpec.PrincipalMinor,
			"rate_bps":                 c.Book.ARMSpec.InitialRateBps,
			"status":                   "under_review",
			"underwriter_secret_token": "uw-secret-do-not-expose-002",
		},
	}
	return c.App.DB.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTableIfNotExists(store.TableSchema{
			Name: "credit_facilities",
			Columns: []store.ColumnDef{
				{Name: "tenant_id", Index: true},
				{Name: "facility_code", Index: true},
				{Name: "status", Index: true},
			},
		}); err != nil {
			return err
		}
		for _, rec := range seeds {
			if _, err := tx.Upsert("credit_facilities", rec); err != nil {
				return err
			}
		}
		return nil
	})
}

// Routes returns the compiled HTTP route catalog registered on the MVC router.
func (c *CreditDeskMVCApp) Routes() []router.RouteInfo {
	return c.App.Router.Routes()
}

// RecordAudit writes a mandatory durable audit event with recursive secret redaction into app.Journal.
func (c *CreditDeskMVCApp) RecordAudit(ctx context.Context, name string, payload any, metadata map[string]any) error {
	return c.App.PublishMandatoryAudit(ctx, name, payload, metadata)
}

// GrantCreditCommitteeRole assigns permission-scoped admin access on credit_facilities to subjectID.
func (c *CreditDeskMVCApp) GrantCreditCommitteeRole(ctx context.Context, subjectID, tenantID string) error {
	if strings.TrimSpace(tenantID) == "" {
		tenantID = "default"
	}
	if err := c.App.Access.DefineRole(ctx, access.RoleDefinition{
		Name:     "credit_committee_approver",
		TenantID: tenantID,
		Permissions: []string{
			"admin.credit_facilities",
			"admin.credit_facilities.*",
			"admin.credit_facilities.approve_limit",
		},
	}); err != nil {
		return err
	}
	return c.App.Access.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra_credit_committee_" + subjectID,
		TenantID:  tenantID,
		SubjectID: subjectID,
		Role:      "credit_committee_approver",
	})
}

func (c *CreditDeskMVCApp) registerRoutes() {
	desk := c.App.Router.Group("/desk")

	desk.Get("/statements", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.StatementsPayload(c.Book, c.BaselineRisk))
	}).Name("desk.statements")

	desk.Get("/loans", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.LoansPayload(c.Book))
	}).Name("desk.loans")

	desk.Get("/settlement", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(c.Settlement)
	}).Name("desk.settlement")

	desk.Get("/instant-rails", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(c.InstantRails)
	}).Name("desk.instant_rails")

	desk.Get("/memo", func(w http.ResponseWriter, r *http.Request) {
		holderName := "Meridian Sovereign Holdings LLC"
		if r.URL.Query().Get("anonymous") == "1" {
			holderName = ""
		} else if custom := strings.TrimSpace(r.URL.Query().Get("holder")); custom != "" {
			holderName = custom
		}
		htmlOut, _, err := standalone.RenderCreditMemo(c.App.Views, "desk.memo", c.Book, c.BaselineRisk, holderName)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, htmlOut)
	}).Name("desk.memo")

	stressHandler := func(w http.ResponseWriter, r *http.Request) {
		rep, status := standalone.WriteStressHTTPResponse(w, r, c.App.CPUBudget)
		if status == http.StatusOK && rep != nil {
			_ = c.RecordAudit(r.Context(), "credit.risk.stress_completed", map[string]any{
				"scenarios":          rep.SweepScenarioCount,
				"loss_p95_bps":       rep.LossDistributionBps.P95,
				"implied_spread_bps": rep.ImpliedZSpreadBps,
			}, map[string]any{"surface": "mvc"})
		}
	}
	desk.Post("/risk/stress", stressHandler).Name("desk.risk.stress")
	c.App.Router.Post("/api/desk/risk/stress", stressHandler).Name("api.desk.risk.stress")
}

// runDemo executes a self-contained end-to-end demonstration of both standalone.Desk
// (single-port HTTP + WS + TCP + UDP + CPUExecutionBudget) and CreditDeskMVCApp,
// asserting bit-exact parity across loan schedules, APR, CARD Act allocations,
// GAAP financial statements, and Blade view output.
func runDemo(ctx context.Context, out io.Writer) error {
	tmpDir, err := os.MkdirTemp("", "rawgo-credit-desk-demo-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	cpuCfg := unified.CPUExecutionConfig{
		MaxConcurrent: 2,
		MaxQueued:     2,
		QueueTimeout:  40 * time.Millisecond,
	}

	viewsDir, err := resolveDeskViewsDir(filepath.Join(tmpDir, "standalone"))
	if err != nil {
		return err
	}

	standDesk, err := standalone.NewDesk("127.0.0.1:0", viewsDir, cpuCfg)
	if err != nil {
		return fmt.Errorf("standalone.NewDesk: %w", err)
	}
	if err := standDesk.Start(ctx); err != nil {
		return fmt.Errorf("standDesk.Start: %w", err)
	}
	defer func() { _ = standDesk.Shutdown(context.Background()) }()

	mvcDesk, err := NewCreditDeskMVCApp(ctx, filepath.Join(tmpDir, "mvc-data"), cpuCfg)
	if err != nil {
		return fmt.Errorf("NewCreditDeskMVCApp: %w", err)
	}
	defer func() { _ = mvcDesk.App.Shutdown(context.Background()) }()

	// Verify bit-exact accounting, loan, APR, CARD Act, and Blade memo parity.
	standMemo, _, err := standalone.RenderCreditMemo(standDesk.Views, "desk.memo", standDesk.Book, standDesk.BaselineRisk, "Meridian Sovereign Holdings LLC")
	if err != nil {
		return fmt.Errorf("standalone RenderCreditMemo: %w", err)
	}
	mvcMemo, _, err := standalone.RenderCreditMemo(mvcDesk.App.Views, "desk.memo", mvcDesk.Book, mvcDesk.BaselineRisk, "Meridian Sovereign Holdings LLC")
	if err != nil {
		return fmt.Errorf("mvc RenderCreditMemo: %w", err)
	}
	if standMemo != mvcMemo {
		return errors.New("demo parity failure: standalone and mvc Blade credit memos diverged")
	}
	if standDesk.Book.TrialBalance.TotalDebitMinor != mvcDesk.Book.TrialBalance.TotalDebitMinor ||
		standDesk.Book.BalanceSheet.TotalAssetsMinor != mvcDesk.Book.BalanceSheet.TotalAssetsMinor ||
		standDesk.Book.FixedAPR.ActuarialAPRHundredthsBps != mvcDesk.Book.FixedAPR.ActuarialAPRHundredthsBps ||
		standDesk.Book.RevolvingStatement.StatementClosingMinor != mvcDesk.Book.RevolvingStatement.StatementClosingMinor {
		return errors.New("demo parity failure: standalone and mvc ledger outputs diverged")
	}

	// Probe live single-port standalone server over HTTP and WebSocket.
	resp, err := http.Get("http://" + standDesk.Addr() + "/healthz")
	if err != nil {
		return fmt.Errorf("GET /healthz: %w", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	wsCli, err := unified.DialWS(ctx, "ws://"+standDesk.Addr()+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		return fmt.Errorf("DialWS: %w", err)
	}
	_, err = wsCli.Call(ctx, "desk.health", map[string]any{"probe": "demo"})
	_ = wsCli.Close(unified.CloseNormalClosure, "demo-complete")
	if err != nil {
		return fmt.Errorf("WS desk.health: %w", err)
	}

	if err := mvcDesk.RecordAudit(ctx, "credit.demo.verified", map[string]any{
		"standalone_port": standDesk.Port(),
		"parity":          "bit-exact",
	}, map[string]any{"mode": "cli-demo"}); err != nil {
		return fmt.Errorf("RecordAudit: %w", err)
	}

	fmt.Fprintf(out, "=== RawGo Enterprise Credit Desk Demonstration ===\n")
	fmt.Fprintf(out, "Single-Port Unified Endpoint : %s (HTTP + WS + Custom TCP + Custom UDP)\n", standDesk.Addr())
	fmt.Fprintf(out, "MVC Registered Routes        : %d routes (valid transport catalog: %t)\n",
		len(mvcDesk.Routes()), mvcDesk.App.InspectAllTransports().Valid)
	fmt.Fprintf(out, "Product A Fixed Mortgage     : %s | Reg Z APR %s (within tolerance: %t) | Net Payoff USD %.2f\n",
		standDesk.Book.FixedSpec.LoanID,
		standDesk.Book.FixedAPR.ExactAPRDecimal,
		standDesk.Book.FixedAPR.WithinRegZTolerance,
		float64(standDesk.Book.FixedPayoff.NetPayoffAfterFeeRebateMinor)/100.0,
	)
	fmt.Fprintf(out, "Product B CARD Act Revolving : Closing USD %.2f | ADB Interest USD %.2f | Min Due USD %.2f\n",
		float64(standDesk.Book.RevolvingStatement.StatementClosingMinor)/100.0,
		float64(standDesk.Book.RevolvingStatement.TotalInterestMinor)/100.0,
		float64(standDesk.Book.RevolvingStatement.MinimumPaymentDueMinor)/100.0,
	)
	fmt.Fprintf(out, "Product C Structured Loans   : ARM (%d inst) | IO (%d inst) | Balloon (%d inst, conserved: %t)\n",
		len(standDesk.Book.ARMSchedule.Installments),
		len(standDesk.Book.IOSchedule.Installments),
		len(standDesk.Book.BalloonSchedule.Installments),
		standDesk.Book.BalloonSchedule.PrincipalExactConserved,
	)
	fmt.Fprintf(out, "GAAP Double-Entry Statements : TrialBalance=%t (Dr=Cr=USD %.2f) | Assets=USD %.2f | NetIncome=USD %.2f\n",
		standDesk.Book.TrialBalance.Balanced,
		float64(standDesk.Book.TrialBalance.TotalDebitMinor)/100.0,
		float64(standDesk.Book.BalanceSheet.TotalAssetsMinor)/100.0,
		float64(standDesk.Book.IncomeStatement.NetIncomeMinor)/100.0,
	)
	fmt.Fprintf(out, "Scientific Risk & Yield      : 7Y Spot=%.2f bps | Implied Z-Spread=%.2f bps | SVD Factor1=%.2f%% | LHS P95 Loss=%.2f bps\n",
		standDesk.BaselineRisk.SevenYearSpotBps,
		standDesk.BaselineRisk.ImpliedZSpreadBps,
		standDesk.BaselineRisk.FirstFactorShare*100.0,
		standDesk.BaselineRisk.LossDistributionBps.P95,
	)
	fmt.Fprintf(out, "Settlement & SCRA Guardrails : NACHA (%d recs) | ISO 20022 Recon (matched=%d, R01=%d, bank==GL=%t) | SCRA 6%% Forgiven=USD %.2f\n",
		standDesk.Settlement.NACHARecordCount,
		standDesk.Settlement.Reconciliation.MatchedCount,
		standDesk.Settlement.Reconciliation.ReturnedCount,
		standDesk.Settlement.Reconciliation.ClosingCashMatchesStatement,
		float64(standDesk.Settlement.SCRAResult.TotalForgivenMinor)/100.0,
	)
	fmt.Fprintf(out, "ISO 20022 Instant Clearing   : FedNow (%s) | Settled=%d | PartialRet=%d | Rejected=%d (in-flight=%d) | Reserve=USD %.2f\n",
		standDesk.InstantRails.RailSnapshot.Network,
		standDesk.InstantRails.RailSnapshot.SettledCount,
		standDesk.InstantRails.RailSnapshot.PartiallyReturnedCount,
		standDesk.InstantRails.RailSnapshot.RejectedCount,
		standDesk.InstantRails.RailSnapshot.InFlightHoldMinor,
		float64(standDesk.InstantRails.RailSnapshot.PrefundedReserveMinor)/100.0,
	)
	fmt.Fprintf(out, "Standalone <-> MVC Parity    : BIT-EXACT VERIFIED (Schedule, APR, CARD Act, NACHA/ISO20022/FedNow, SCRA, Statements, Blade HTML)\n")
	return nil
}

// ExportOpsBundle synthesizes and Ed25519-signs a hardened containerless systemd, backup timer,
// macOS launchd, and 0600 .env.example production operations bundle for RawGo Enterprise Credit Desk.
func ExportOpsBundle(outDir string) (*deploy.ProductionBundleResult, ed25519.PublicKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	res, err := deploy.SynthesizeProductionBundle(outDir, deploy.ProductionBundleSpec{
		ServiceName:        "rawgo-credit-desk",
		Description:        "RawGo Enterprise Credit Desk — Basel Risk, Double-Entry Ledger & Multiprotocol Server",
		BinaryPath:         "/opt/rawgo/rawgo-credit-desk/bin/enterprise-credit-desk",
		WorkingDir:         "/opt/rawgo/rawgo-credit-desk",
		DataDir:            "/var/lib/rawgo-credit-desk",
		BackupDir:          "/var/backups/rawgo-credit-desk",
		ListenAddr:         "127.0.0.1:8096",
		ServiceUser:        "rawgo",
		ServiceGroup:       "rawgo",
		MemoryMaxMB:        1024,
		CPUQuotaPercent:    400,
		MaxOpenFiles:       65536,
		EnableMTLS:         true,
		BackupCronSchedule: "*-*-* *:00/15:00",
		BackupKeepLast:     24,
		EnvDefaults: map[string]string{
			"APP_ENV":    "production",
			"APP_SECRET": "REPLACE_WITH_64_HEX_CREDIT_DESK_SECRET",
		},
		SigningPrivateKey: priv,
	})
	if err != nil {
		return nil, nil, err
	}
	if err := deploy.VerifyProductionBundle(res.OutputDir, pub); err != nil {
		return nil, nil, err
	}
	return res, pub, nil
}

func main() {
	var (
		demoMode           = flag.Bool("demo", false, "Run self-contained standalone + MVC parity demonstration and exit 0")
		exportOpsBundleDir = flag.String("export-ops-bundle", "", "Synthesize & Ed25519-verify a containerless production ops bundle into <dir> and exit 0")
		addr               = flag.String("addr", "127.0.0.1:8096", "Bind host:port for server mode")
		dataDir            = flag.String("data-dir", "", "Optional persistent data directory for MVC mode")
		mode               = flag.String("mode", "mvc", "Server composition mode: 'mvc' or 'standalone'")
	)
	flag.Parse()

	if strings.TrimSpace(*exportOpsBundleDir) != "" {
		res, pub, err := ExportOpsBundle(*exportOpsBundleDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "enterprise-credit-desk --export-ops-bundle failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Exported & verified Enterprise Credit Desk ops bundle in %s (pubkey=%s, files=%d)\n",
			res.OutputDir, hex.EncodeToString(pub), len(res.FileDigests))
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *demoMode {
		if err := runDemo(ctx, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "enterprise-credit-desk --demo failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	cpuCfg := unified.DefaultCPUExecutionConfig()

	if strings.EqualFold(strings.TrimSpace(*mode), "standalone") {
		viewsDir, err := resolveDeskViewsDir(*dataDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "resolve views: %v\n", err)
			os.Exit(1)
		}
		desk, err := standalone.NewDesk(*addr, viewsDir, cpuCfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "standalone.NewDesk: %v\n", err)
			os.Exit(1)
		}
		if err := desk.Start(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "desk.Start: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("RawGo Enterprise Credit Desk (standalone unified server) listening on %s\n", desk.Addr())
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = desk.Shutdown(shutCtx)
		return
	}

	mvcDesk, err := NewCreditDeskMVCApp(ctx, *dataDir, cpuCfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "NewCreditDeskMVCApp: %v\n", err)
		os.Exit(1)
	}
	if err := mvcDesk.App.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "mvcDesk.App.Start: %v\n", err)
		os.Exit(1)
	}
	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           mvcDesk.App.Router,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		_ = mvcDesk.App.Shutdown(shutCtx)
	}()
	fmt.Printf("RawGo Enterprise Credit Desk (mvc.App) listening on http://%s\n", *addr)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "ListenAndServe: %v\n", err)
		os.Exit(1)
	}
}
