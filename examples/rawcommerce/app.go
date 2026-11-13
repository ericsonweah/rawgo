package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/feature"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/i18n"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/security"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// CommerceOptions configures a self-contained RawCommerce application instance on mvc/core.
type CommerceOptions struct {
	Config      *config.Config
	DotEnvDir   string
	DataDir     string
	DatabaseDSN string
}

// sqliteBuilderDialect implements rawsql.Dialect for ?-placeholder SQLite statements
// without importing root github.com/ericsonweah/rawgo/mvc (preserving mvc/core's lean dependency graph).
type sqliteBuilderDialect struct{}

func (sqliteBuilderDialect) Name() string { return "sqlite" }
func (sqliteBuilderDialect) PlaceholderStyle() rawsql.PlaceholderStyle {
	return rawsql.PlaceholderQuestion
}
func (sqliteBuilderDialect) Placeholder(_ int) string { return "?" }
func (sqliteBuilderDialect) QuoteIdent(ident string) (string, error) {
	trimmed := strings.TrimSpace(ident)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", errors.New("rawcommerce: invalid SQL identifier")
	}
	parts := strings.Split(trimmed, ".")
	quoted := make([]string, len(parts))
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return "", errors.New("rawcommerce: empty SQL identifier segment")
		}
		if p == "*" {
			quoted[i] = "*"
			continue
		}
		quoted[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return strings.Join(quoted, "."), nil
}
func (sqliteBuilderDialect) Capabilities() rawsql.DialectCapabilities {
	return rawsql.DialectCapabilities{
		SupportsReturning:        true,
		SupportsSavepoints:       true,
		SupportsTransactionalDDL: true,
		SupportsOnConflictTarget: true,
		LiveServerVerified:       true,
	}
}
func (sqliteBuilderDialect) SupportsIsolation(level sql.IsolationLevel, _ bool) error {
	switch level {
	case sql.LevelDefault, sql.LevelSerializable, sql.LevelReadCommitted:
		return nil
	default:
		return fmt.Errorf("rawcommerce: unsupported isolation level %v", level)
	}
}

var commerceSQLiteDialect rawsql.Dialect = sqliteBuilderDialect{}

// liveHub fans out real-time commerce and ledger notifications to SSE clients.
type liveHub struct {
	mu      sync.RWMutex
	nextID  uint64
	clients map[uint64]chan LiveCommerceEvent
}

func newLiveHub() *liveHub {
	return &liveHub{
		clients: make(map[uint64]chan LiveCommerceEvent),
	}
}

func (h *liveHub) subscribe() (<-chan LiveCommerceEvent, func()) {
	ch := make(chan LiveCommerceEvent, 16)
	h.mu.Lock()
	h.nextID++
	id := h.nextID
	h.clients[id] = ch
	h.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.clients, id)
			h.mu.Unlock()
		})
	}
	return ch, unsub
}

func (h *liveHub) publish(ev LiveCommerceEvent) {
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, ch := range h.clients {
		select {
		case ch <- ev:
		default:
		}
	}
}

// CommerceApp composes mvc/core with mvc/packs/{data,commerce,observability,ai} (33 active primitives).
type CommerceApp struct {
	Core          *core.App
	Data          *datapack.Pack
	Commerce      *commercepack.Pack
	Observability *obspack.Pack
	AI            *aipack.Pack

	hub      *liveHub
	orderSeq atomic.Int64
}

// NewCommerceApp wires mvc/core + data/commerce/observability/ai packs, views, operations, MCP tools, and HTTP routes.
func NewCommerceApp(opts CommerceOptions) (*CommerceApp, error) {
	cfg := opts.Config
	if cfg == nil {
		cfg = config.New()
	}
	if opts.DotEnvDir == "" {
		if _, ok := cfg.Get("APP_NAME"); !ok {
			cfg.Set("APP_NAME", "RawCommerce Sovereign Multi-Currency Storefront")
		}
		if _, ok := cfg.Get("APP_SECRET"); !ok {
			cfg.Set("APP_SECRET", "rawcommerce-default-dev-secret-2026")
		}
	}

	c := &CommerceApp{
		hub: newLiveHub(),
	}

	var dbPath string
	if opts.DatabaseDSN != "" {
		dbPath = opts.DatabaseDSN
	} else if opts.DataDir != "" {
		dbPath = filepath.Join(opts.DataDir, "sqlite", "rawcommerce.sqlite")
	} else {
		baseData := strings.TrimSpace(cfg.String("DATA_DIR", "./var/rawcommerce"))
		dbPath = filepath.Join(baseData, "sqlite", "rawcommerce.sqlite")
	}

	defaultLocale := strings.TrimSpace(cfg.String("DEFAULT_LOCALE", "en-US"))
	if defaultLocale == "" {
		defaultLocale = "en-US"
	}

	dp := datapack.New(datapack.Options{
		DatabaseFile: dbPath,
	})
	cp := commercepack.New(commercepack.Options{
		DefaultLocale:   defaultLocale,
		PersistentFlags: true,
	})
	op := obspack.New(obspack.Options{
		NodeID:   "rawcommerce-edge-1",
		MaxSpans: 4096,
		WAFOptions: &waf.ShieldOptions{
			BlockScoreThreshold:     50,
			TarpitScoreThreshold:    30,
			ChallengeScoreThreshold: 20,
			RateBucketCapacity:      500,
			RateRefillPerSecond:     200,
		},
	})
	ap := aipack.New()

	c.Data = dp
	c.Commerce = cp
	c.Observability = op
	c.AI = ap

	app, err := core.New(core.Options{
		Config:            cfg,
		DotEnvDir:         opts.DotEnvDir,
		DataDir:           opts.DataDir,
		PrincipalResolver: c.resolvePrincipal,
		Extensions:        []core.Extension{dp, cp, op, ap},
	})
	if err != nil {
		return nil, err
	}
	c.Core = app

	// Serialize on-disk WAL + ATTACH DATABASE sessions on a single SQLite writer connection.
	if c.Data.SQLiteDB != nil {
		c.Data.SQLiteDB.SetMaxOpenConns(1)
	}

	// Configure RBAC permissions on app.Gate ("admin" is superAdminRole).
	app.Gate.GrantRolePermissions("buyer", "catalog.search", "order.checkout")

	c.seedI18nCatalog()
	if err := c.seedFeatureFlags(); err != nil {
		_ = app.Shutdown(context.Background())
		return nil, err
	}
	if err := c.registerEmbeddedViews(); err != nil {
		_ = app.Shutdown(context.Background())
		return nil, err
	}

	c.registerOperations()
	if err := c.registerMCPSurface(); err != nil {
		_ = app.Shutdown(context.Background())
		return nil, err
	}
	if err := c.registerHTTPRoutes(); err != nil {
		_ = app.Shutdown(context.Background())
		return nil, err
	}

	httpCfg := rawhttp.DefaultServerConfig()
	httpCfg.Addr = app.Config.String("HTTP_ADDR", "127.0.0.1:8090")
	httpSrv, err := rawhttp.NewServer(httpCfg, c.Handler())
	if err != nil {
		_ = app.Shutdown(context.Background())
		return nil, err
	}
	app.HTTPServer = httpSrv

	return c, nil
}

// Handler wraps core.Router with Observability WAF + W3C traceparent middleware and HMAC webhook dispatch.
func (c *CommerceApp) Handler() http.Handler {
	webhookChain := security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{})(
		http.HandlerFunc(c.handlePaymentWebhook),
	)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origRef := r.Header.Get("X-RawGo-SameOrigin-Referer"); origRef != "" {
			r.Header.Del("X-RawGo-SameOrigin-Referer")
			r.Header.Set("Referer", origRef)
		}
		if r.Method == http.MethodPost && r.URL.Path == "/webhooks/payment" {
			webhookChain.ServeHTTP(w, r)
			return
		}
		c.Core.Handler().ServeHTTP(w, r)
	})
	obsWrapped := c.Observability.Middleware(inner)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origRef := r.Header.Get("Referer"); origRef != "" {
			if u, err := url.Parse(origRef); err == nil && strings.EqualFold(u.Host, r.Host) {
				cloned := r.Clone(r.Context())
				cloned.Header.Del("Referer")
				cloned.Header.Set("X-RawGo-SameOrigin-Referer", origRef)
				obsWrapped.ServeHTTP(w, cloned)
				return
			}
		}
		obsWrapped.ServeHTTP(w, r)
	})
}

// Start initializes the pure-Go SQLite v0.3.0 schema, FTS5 virtual table, triggers, and seed data, then starts core.App.
func (c *CommerceApp) Start(ctx context.Context) error {
	if err := c.initSchemaAndSeed(ctx); err != nil {
		return err
	}
	return c.Core.Start(ctx)
}

// Shutdown cleanly drains observability monitors, feature flag storage, MCP sessions, queue workers, and SQLite.
func (c *CommerceApp) Shutdown(ctx context.Context) error {
	return c.Core.Shutdown(ctx)
}

// WebhookSecret returns the derived 32-byte HMAC-SHA256 webhook verification key for DefaultMerchantID.
func (c *CommerceApp) WebhookSecret() []byte {
	secret := c.Core.Config.String("APP_SECRET", "rawgo-core-commerce-default-secret")
	whKey, err := security.DeriveKey([]byte(secret), "rawgo-core-commerce-webhook", 32)
	if err != nil {
		return []byte("rawgo-core-commerce-fallback-key")
	}
	return whKey
}

// SignWebhookPayload computes a constant-time-verifiable t=<unix>,v1=<hex> signature header for rawBody.
func (c *CommerceApp) SignWebhookPayload(ts time.Time, rawBody []byte) string {
	return payment.ComputeHMACWebhookHeader(c.WebhookSecret(), ts, rawBody)
}

func (c *CommerceApp) seedI18nCatalog() {
	c.Commerce.I18n.SetMessages("en-US", map[string]string{
		"store.title":       "Sovereign Multi-Currency Commerce & Ledger",
		"store.subtitle":    "SQLite v0.3.0 FTS5 Search, B-Tree Stock Guard Triggers, PDF 1.7 Invoices & Settlement Archives",
		"store.checkout":    "Instant Checkout",
		"store.search":      "Search Catalog (FTS5 Porter + BM25)",
		"invoice.heading":   "Official Settlement Invoice",
		"rebate.active":     "VIP 10% Instant Rebate Active",
		"rebate.inactive":   "VIP 10% Instant Rebate Disabled",
		"ledger.archive":    "Export Paid Orders to Settlement Archive",
	})
	c.Commerce.I18n.SetMessages("fr-FR", map[string]string{
		"store.title":       "Boutique Souveraine Multi-Devises et Grand Livre",
		"store.subtitle":    "Recherche SQLite v0.3.0 FTS5, Declencheurs de Stock, Factures PDF 1.7 et Archives de Reglement",
		"store.checkout":    "Paiement Instantane",
		"store.search":      "Rechercher au Catalogue (FTS5 Porter + BM25)",
		"invoice.heading":   "Facture Officielle de Reglement",
		"rebate.active":     "Remise Instantanee VIP 10% Active",
		"rebate.inactive":   "Remise Instantanee VIP 10% Desactivee",
		"ledger.archive":    "Archiver les Commandes Reglees",
	})
	c.Commerce.I18n.SetMessages("es-ES", map[string]string{
		"store.title":       "Comercio Soberano Multidivisa y Libro Mayor",
		"store.subtitle":    "Busqueda SQLite v0.3.0 FTS5, Disparadores de Inventario, Facturas PDF 1.7 y Archivo de Liquidacion",
		"store.checkout":    "Pago Instantaneo",
		"store.search":      "Buscar en el Catalogo (FTS5 Porter + BM25)",
		"invoice.heading":   "Factura Oficial de Liquidacion",
		"rebate.active":     "Reembolso Instantaneo VIP 10% Activo",
		"rebate.inactive":   "Reembolso Instantaneo VIP 10% Inactivo",
		"ledger.archive":    "Exportar Pedidos Pagados al Archivo",
	})
}

func (c *CommerceApp) seedFeatureFlags() error {
	if _, ok := c.Commerce.Features.Get(FlagVIPInstantRebate); ok {
		return nil
	}
	return c.Commerce.Features.Upsert(feature.Flag{
		Key:                FlagVIPInstantRebate,
		Description:        "Applies an automatic 10% instant rebate during checkout when enabled",
		Enabled:            true,
		RolloutBasisPoints: 10000,
		Salt:               "rawcommerce-vip-rebate-v1",
	})
}

func (c *CommerceApp) isVIPRebateEnabled(subjectEmail string) bool {
	if strings.TrimSpace(subjectEmail) == "" {
		subjectEmail = DemoBuyerEmail
	}
	res := c.Commerce.Features.Evaluate(FlagVIPInstantRebate, feature.EvalContext{
		SubjectKey: strings.ToLower(strings.TrimSpace(subjectEmail)),
	})
	return res.Enabled
}

func (c *CommerceApp) normalizeLocale(loc string) string {
	switch strings.TrimSpace(loc) {
	case "fr-FR":
		return "fr-FR"
	case "es-ES":
		return "es-ES"
	case "en-US":
		return "en-US"
	default:
		def := c.Commerce.I18n.DefaultLocale()
		if def == "fr-FR" || def == "es-ES" {
			return def
		}
		return "en-US"
	}
}

func (c *CommerceApp) translate(locale, key, fallback string) string {
	msg, err := c.Commerce.I18n.Format(c.normalizeLocale(locale), key, nil)
	if err != nil || strings.TrimSpace(msg) == "" {
		return fallback
	}
	return msg
}

func (c *CommerceApp) registerEmbeddedViews() error {
	c.Core.Views.SetRoot("")
	for _, name := range []string{"login", "storefront"} {
		raw, err := fs.ReadFile(EmbeddedAssets, "resources/views/"+name+".rawgo.html")
		if err != nil {
			return fmt.Errorf("rawcommerce: read embedded view %s: %w", name, err)
		}
		if err := c.Core.Views.RegisterPage(name, string(raw)); err != nil {
			return fmt.Errorf("rawcommerce: compile view %s: %w", name, err)
		}
	}
	return nil
}

func (c *CommerceApp) resolvePrincipal(ctx context.Context, userID string) (*security.Principal, error) {
	if c.Data == nil || c.Data.SQLiteDB == nil {
		return nil, nil
	}
	q, args, err := rawsql.Select("id", "email", "display_name", "roles", "locale").
		From("users").
		WhereEq("email", strings.ToLower(strings.TrimSpace(userID))).
		Limit(1).
		Build(commerceSQLiteDialect)
	if err != nil {
		return nil, err
	}
	var id int64
	var email, displayName, rolesCSV, locale string
	err = c.Data.SQLiteDB.QueryRowContext(ctx, q, args...).Scan(&id, &email, &displayName, &rolesCSV, &locale)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var roles []string
	for _, r := range strings.Split(rolesCSV, ",") {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			roles = append(roles, trimmed)
		}
	}
	return &security.Principal{
		ID:       email,
		Username: displayName,
		Email:    email,
		Roles:    roles,
		Attributes: map[string]string{
			"uid":    fmt.Sprintf("%d", id),
			"locale": locale,
		},
	}, nil
}

func (c *CommerceApp) authenticateCredentials(ctx context.Context, email, password string) (*security.Principal, error) {
	cleanEmail := strings.ToLower(strings.TrimSpace(email))
	if cleanEmail == "" || password == "" {
		return nil, security.ErrUnauthenticated
	}
	var pwHash string
	err := c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE email = ?`, cleanEmail).Scan(&pwHash)
	if err != nil {
		return nil, security.ErrUnauthenticated
	}
	ok, err := c.Core.Passwords.Verify(pwHash, password)
	if err != nil || !ok {
		return nil, security.ErrUnauthenticated
	}
	p, err := c.resolvePrincipal(ctx, cleanEmail)
	if err != nil || p == nil {
		return nil, security.ErrUnauthenticated
	}
	return p, nil
}

func (c *CommerceApp) initSchemaAndSeed(ctx context.Context) error {
	pragmasAndDDL := []string{
		`PRAGMA journal_mode = WAL;`,
		`PRAGMA foreign_keys = ON;`,
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			email TEXT NOT NULL UNIQUE,
			display_name TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			roles TEXT NOT NULL,
			locale TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS products (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sku TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			category TEXT NOT NULL,
			description TEXT NOT NULL,
			price_minor INTEGER NOT NULL,
			currency TEXT NOT NULL,
			stock_qty INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			buyer_email TEXT NOT NULL,
			sku TEXT NOT NULL,
			qty INTEGER NOT NULL,
			unit_minor INTEGER NOT NULL,
			discount_minor INTEGER NOT NULL,
			total_minor INTEGER NOT NULL,
			currency TEXT NOT NULL,
			payment_id TEXT NOT NULL,
			status TEXT NOT NULL,
			locale TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ledger_audit (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			order_code TEXT NOT NULL,
			event_type TEXT NOT NULL,
			amount_minor INTEGER NOT NULL,
			currency TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS catalog_fts USING fts5(sku, title, description, category, tokenize = 'porter')`,
		`CREATE TRIGGER IF NOT EXISTS trg_products_stock_guard
		BEFORE UPDATE OF stock_qty ON products
		WHEN NEW.stock_qty < 0
		BEGIN
			SELECT RAISE(ABORT, 'insufficient inventory stock');
		END;`,
		`CREATE TRIGGER IF NOT EXISTS trg_products_fts_sync
		AFTER INSERT ON products
		BEGIN
			INSERT INTO catalog_fts(rowid, sku, title, description, category)
			VALUES (NEW.id, NEW.sku, NEW.title, NEW.description, NEW.category);
		END;`,
		`CREATE TRIGGER IF NOT EXISTS trg_orders_ledger_insert
		AFTER INSERT ON orders
		BEGIN
			INSERT INTO ledger_audit(order_code, event_type, amount_minor, currency, created_at)
			VALUES (NEW.code, 'ORDER_PAID', NEW.total_minor, NEW.currency, NEW.created_at);
		END;`,
		`CREATE TRIGGER IF NOT EXISTS trg_orders_ledger_update
		AFTER UPDATE OF status ON orders
		WHEN NEW.status != OLD.status
		BEGIN
			INSERT INTO ledger_audit(order_code, event_type, amount_minor, currency, created_at)
			VALUES (NEW.code, 'STATUS_' || NEW.status, NEW.total_minor, NEW.currency, NEW.created_at);
		END;`,
	}

	for _, stmt := range pragmasAndDDL {
		if _, err := c.Data.SQLiteDB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("rawcommerce: schema init failed on %q: %w", stmt, err)
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)

	var userCount int
	if err := c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&userCount); err != nil {
		return err
	}
	if userCount == 0 {
		merchantHash, err := c.Core.Passwords.Hash(DemoMerchantPass)
		if err != nil {
			return err
		}
		buyerHash, err := c.Core.Passwords.Hash(DemoBuyerPass)
		if err != nil {
			return err
		}
		seedUsers := []struct {
			email, name, hash, roles, locale string
		}{
			{DemoMerchantEmail, "Clara Vance (Merchant Admin)", merchantHash, "admin", "en-US"},
			{DemoBuyerEmail, "Mateo Silva (Global Buyer)", buyerHash, "buyer", "en-US"},
		}
		for _, u := range seedUsers {
			if _, err := c.Data.SQLiteDB.ExecContext(ctx,
				`INSERT INTO users (email, display_name, password_hash, roles, locale, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
				u.email, u.name, u.hash, u.roles, u.locale, now,
			); err != nil {
				return err
			}
		}
	}

	var prodCount int
	if err := c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM products`).Scan(&prodCount); err != nil {
		return err
	}
	if prodCount == 0 {
		seedProducts := []ProductRecord{
			{
				SKU:         "SKU-HSM-01",
				Title:       "Quantum Ledger Hardware Signer",
				Category:    "security",
				Description: "FIPS-grade multi-currency cryptographic signing appliance with tamper-evident vaults and offline settlement keys.",
				PriceMinor:  24900,
				Currency:    "USD",
				StockQty:    8,
			},
			{
				SKU:         "SKU-POS-02",
				Title:       "Contactless NFC Terminal Pro",
				Category:    "hardware",
				Description: "Instant tap-to-pay merchant terminal supporting multi-currency EMV cards, QR receipts, and encrypted telemetry.",
				PriceMinor:  18900,
				Currency:    "USD",
				StockQty:    12,
			},
			{
				SKU:         "SKU-GW-03",
				Title:       "Sovereign FX Settlement Gateway",
				Category:    "infrastructure",
				Description: "Automated cross-border treasury reconciliation gateway with real-time foreign exchange routing and ISO 20022 payouts.",
				PriceMinor:  49900,
				Currency:    "USD",
				StockQty:    5,
			},
			{
				SKU:         "SKU-KEY-04",
				Title:       "Biometric Passkey Security Key",
				Category:    "security",
				Description: "Zero-trust FIDO2 hardware authenticator for merchant operators approving high-value refunds and ledger exports.",
				PriceMinor:  7900,
				Currency:    "USD",
				StockQty:    3,
			},
		}
		for _, p := range seedProducts {
			// Inserting into products automatically fires trg_products_fts_sync -> populates catalog_fts!
			if _, err := c.Data.SQLiteDB.ExecContext(ctx,
				`INSERT INTO products (sku, title, category, description, price_minor, currency, stock_qty) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				p.SKU, p.Title, p.Category, p.Description, p.PriceMinor, p.Currency, p.StockQty,
			); err != nil {
				return err
			}
		}
	}

	var maxOrderID int64
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM orders`).Scan(&maxOrderID)
	if maxOrderID == 0 {
		payRec, err := c.Commerce.Payments.CreatePayment(ctx, payment.CreatePaymentInput{
			MerchantID:         commercepack.DefaultMerchantID,
			TenantID:           "default",
			PaymentMethodRef:   "pm_tok_visa_seed",
			PaymentMethodType:  payment.MethodCard,
			Amount:             payment.Money{Amount: 17010, Currency: payment.Currency("USD")},
			ConfirmImmediately: true,
			Description:        "Seed Order ORD-1001 (1 x SKU-POS-02)",
			IdempotencyKey:     "seed:ORD-1001",
		})
		if err != nil {
			return err
		}
		// Inserting into orders automatically fires trg_orders_ledger_insert -> populates ledger_audit!
		if _, err := c.Data.SQLiteDB.ExecContext(ctx,
			`INSERT INTO orders (code, buyer_email, sku, qty, unit_minor, discount_minor, total_minor, currency, payment_id, status, locale, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'paid', ?, ?)`,
			"ORD-1001", DemoBuyerEmail, "SKU-POS-02", 1, 18900, 1890, 17010, "USD", payRec.ID, "en-US", now,
		); err != nil {
			return err
		}
		maxOrderID = 1
	}
	c.orderSeq.Store(1000 + maxOrderID)

	return nil
}

func (c *CommerceApp) registerOperations() {
	c.Core.RegisterOperation("catalog.search", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		query, _ := input["query"].(string)
		locale, _ := input["locale"].(string)
		limit := anyToInt(input["limit"], 20)
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		return c.searchCatalog(ctx, query, c.normalizeLocale(locale), limit)
	})

	c.Core.RegisterOperation("product.create", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		in := CreateProductInput{
			SKU:         strings.ToUpper(strings.TrimSpace(anyToString(input["sku"]))),
			Title:       strings.TrimSpace(anyToString(input["title"])),
			Category:    strings.ToLower(strings.TrimSpace(anyToString(input["category"]))),
			Description: strings.TrimSpace(anyToString(input["description"])),
			PriceMinor:  anyToInt64(input["price_minor"], 0),
			Currency:    strings.ToUpper(strings.TrimSpace(anyToString(input["currency"]))),
			StockQty:    anyToInt(input["stock_qty"], 0),
		}
		if in.Currency == "" {
			in.Currency = "USD"
		}
		if res, err := c.Core.Validator.ValidateContext(ctx, in); err != nil || !res.Valid() {
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		execRes, err := c.Data.SQLiteDB.ExecContext(ctx,
			`INSERT INTO products (sku, title, category, description, price_minor, currency, stock_qty) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			in.SKU, in.Title, in.Category, in.Description, in.PriceMinor, in.Currency, in.StockQty,
		)
		if err != nil {
			return nil, err
		}
		id, _ := execRes.LastInsertId()
		rec := ProductRecord{
			ID:             id,
			SKU:            in.SKU,
			Title:          in.Title,
			Category:       in.Category,
			Description:    in.Description,
			PriceMinor:     in.PriceMinor,
			Currency:       in.Currency,
			StockQty:       in.StockQty,
			FormattedPrice: i18n.FormatCurrency("en-US", float64(in.PriceMinor)/100.0, in.Currency),
		}
		c.hub.publish(LiveCommerceEvent{
			Kind:     "product.created",
			Currency: rec.Currency,
			Summary:  fmt.Sprintf("Catalog SKU %s (%s) added with %d units", rec.SKU, rec.Title, rec.StockQty),
		})
		return rec, nil
	})

	c.Core.RegisterOperation("order.checkout", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		in := CheckoutOrderInput{
			SKU:              strings.ToUpper(strings.TrimSpace(anyToString(input["sku"]))),
			Qty:              anyToInt(input["qty"], 0),
			Currency:         strings.ToUpper(strings.TrimSpace(anyToString(input["currency"]))),
			BuyerEmail:       strings.ToLower(strings.TrimSpace(anyToString(input["buyer_email"]))),
			Locale:           c.normalizeLocale(anyToString(input["locale"])),
			PaymentMethodRef: strings.TrimSpace(anyToString(input["payment_method_ref"])),
			IdempotencyKey:   strings.TrimSpace(anyToString(input["idempotency_key"])),
		}
		if in.Currency == "" {
			in.Currency = "USD"
		}
		if in.BuyerEmail == "" {
			in.BuyerEmail = DemoBuyerEmail
		}
		if in.PaymentMethodRef == "" {
			in.PaymentMethodRef = "pm_tok_visa_4242"
		}
		if res, err := c.Core.Validator.ValidateContext(ctx, in); err != nil || !res.Valid() {
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		return c.checkoutOrder(ctx, in)
	})

	c.Core.RegisterOperation("order.fulfill", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		code := strings.ToUpper(strings.TrimSpace(anyToString(input["code"])))
		if code == "" {
			return nil, errors.New("order code is required")
		}
		return c.transitionOrderStatus(ctx, code, "fulfilled", "")
	})

	c.Core.RegisterOperation("order.refund", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		code := strings.ToUpper(strings.TrimSpace(anyToString(input["code"])))
		reason := strings.TrimSpace(anyToString(input["reason"]))
		if code == "" {
			return nil, errors.New("order code is required")
		}
		if reason == "" {
			reason = "merchant_initiated_refund"
		}
		return c.refundOrder(ctx, code, reason)
	})

	c.Core.RegisterOperation("ledger.archive_settled", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return c.archiveSettledOrders(ctx)
	})

	c.Core.RegisterOperation("flag.toggle", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		key := strings.TrimSpace(anyToString(input["key"]))
		if key == "" {
			key = FlagVIPInstantRebate
		}
		enabled := anyToBool(input["enabled"])
		in := ToggleFlagInput{Key: key, Enabled: enabled}
		if res, err := c.Core.Validator.ValidateContext(ctx, in); err != nil || !res.Valid() {
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("validation failed: %s", res.Error())
		}
		existing, ok := c.Commerce.Features.Get(in.Key)
		if !ok {
			existing = feature.Flag{
				Key:                in.Key,
				Description:        "Progressive feature flag managed by RawCommerce",
				RolloutBasisPoints: 10000,
				Salt:               "rawcommerce-flag",
			}
		}
		existing.Enabled = in.Enabled
		if existing.Enabled && existing.RolloutBasisPoints == 0 {
			existing.RolloutBasisPoints = 10000
		}
		if err := c.Commerce.Features.Upsert(existing); err != nil {
			return nil, err
		}
		c.hub.publish(LiveCommerceEvent{
			Kind:    "flag.toggled",
			Summary: fmt.Sprintf("Feature flag %s set to enabled=%v", existing.Key, existing.Enabled),
		})
		return existing, nil
	})

	c.Core.RegisterOperation("commerce.stats", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return c.computeStats(ctx)
	})
}

func (c *CommerceApp) searchCatalog(ctx context.Context, query, locale string, limit int) ([]CatalogSearchHit, error) {
	loc := c.normalizeLocale(locale)
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		prods, err := c.listProducts(ctx, loc)
		if err != nil {
			return nil, err
		}
		if limit > 0 && len(prods) > limit {
			prods = prods[:limit]
		}
		hits := make([]CatalogSearchHit, len(prods))
		for i, p := range prods {
			hits[i] = CatalogSearchHit{
				ID:             p.ID,
				SKU:            p.SKU,
				Title:          p.Title,
				Category:       p.Category,
				Description:    p.Description,
				PriceMinor:     p.PriceMinor,
				Currency:       p.Currency,
				StockQty:       p.StockQty,
				BM25Score:      0,
				Snippet:        p.Description,
				FormattedPrice: p.FormattedPrice,
			}
		}
		return hits, nil
	}

	rows, err := c.Data.SQLiteDB.QueryContext(ctx,
		`SELECT p.id, p.sku, p.title, p.category, p.description, p.price_minor, p.currency, p.stock_qty,
		        bm25(catalog_fts),
		        snippet(catalog_fts, 2, '<mark>', '</mark>', '...', 12)
		   FROM catalog_fts
		   JOIN products p ON p.id = catalog_fts.rowid
		  WHERE catalog_fts MATCH ?
		  ORDER BY bm25(catalog_fts) ASC, p.id ASC
		  LIMIT ?`,
		trimmed, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var hits []CatalogSearchHit
	for rows.Next() {
		var h CatalogSearchHit
		if err := rows.Scan(
			&h.ID, &h.SKU, &h.Title, &h.Category, &h.Description,
			&h.PriceMinor, &h.Currency, &h.StockQty,
			&h.BM25Score, &h.Snippet,
		); err != nil {
			return nil, err
		}
		h.FormattedPrice = i18n.FormatCurrency(loc, float64(h.PriceMinor)/100.0, h.Currency)
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

func (c *CommerceApp) convertMinorCurrency(amountUSDMinor int64, targetCurrency string) int64 {
	switch strings.ToUpper(strings.TrimSpace(targetCurrency)) {
	case "EUR":
		return (amountUSDMinor * 92) / 100
	case "GBP":
		return (amountUSDMinor * 79) / 100
	default:
		return amountUSDMinor
	}
}

func (c *CommerceApp) checkoutOrder(ctx context.Context, in CheckoutOrderInput) (OrderRecord, error) {
	tx, err := c.Data.SQLiteDB.BeginTx(ctx, nil)
	if err != nil {
		return OrderRecord{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var prod ProductRecord
	err = tx.QueryRowContext(ctx,
		`SELECT id, sku, title, category, description, price_minor, currency, stock_qty FROM products WHERE sku = ?`,
		in.SKU,
	).Scan(&prod.ID, &prod.SKU, &prod.Title, &prod.Category, &prod.Description, &prod.PriceMinor, &prod.Currency, &prod.StockQty)
	if errors.Is(err, sql.ErrNoRows) {
		return OrderRecord{}, fmt.Errorf("unknown catalog SKU %q", in.SKU)
	}
	if err != nil {
		return OrderRecord{}, err
	}

	// Decrement inventory inside the SQLite transaction.
	// If in.Qty > prod.StockQty, trg_products_stock_guard executes RAISE(ABORT, 'insufficient inventory stock')!
	if _, err := tx.ExecContext(ctx,
		`UPDATE products SET stock_qty = stock_qty - ? WHERE sku = ?`,
		in.Qty, in.SKU,
	); err != nil {
		return OrderRecord{}, err
	}

	unitMinor := prod.PriceMinor
	if !strings.EqualFold(prod.Currency, in.Currency) {
		unitMinor = c.convertMinorCurrency(prod.PriceMinor, in.Currency)
	}
	grossMinor := unitMinor * int64(in.Qty)
	var discountMinor int64
	if c.isVIPRebateEnabled(in.BuyerEmail) {
		discountMinor = (grossMinor * 10) / 100
	}
	totalMinor := grossMinor - discountMinor

	seq := c.orderSeq.Add(1)
	orderCode := fmt.Sprintf("ORD-%d", seq)
	idemKey := in.IdempotencyKey
	if idemKey == "" {
		idemKey = "checkout:" + orderCode
	}

	payRec, err := c.Commerce.Payments.CreatePayment(ctx, payment.CreatePaymentInput{
		MerchantID:        commercepack.DefaultMerchantID,
		TenantID:          "default",
		PaymentMethodRef:  in.PaymentMethodRef,
		PaymentMethodType: payment.MethodCard,
		Amount:            payment.Money{Amount: totalMinor, Currency: payment.Currency(in.Currency)},
		LineItems: []payment.LineItem{{
			SKU:       prod.SKU,
			Name:      prod.Title,
			Quantity:  int64(in.Qty),
			UnitPrice: payment.Money{Amount: unitMinor, Currency: payment.Currency(in.Currency)},
		}},
		Discount:           payment.Money{Amount: discountMinor, Currency: payment.Currency(in.Currency)},
		ConfirmImmediately: true,
		Description:        fmt.Sprintf("Order %s (%d x %s)", orderCode, in.Qty, prod.SKU),
		IdempotencyKey:     idemKey,
	})
	if err != nil {
		return OrderRecord{}, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	// Inserting into orders fires trg_orders_ledger_insert -> inserts ORDER_PAID into ledger_audit!
	execRes, err := tx.ExecContext(ctx,
		`INSERT INTO orders (code, buyer_email, sku, qty, unit_minor, discount_minor, total_minor, currency, payment_id, status, locale, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'paid', ?, ?)`,
		orderCode, in.BuyerEmail, prod.SKU, in.Qty, unitMinor, discountMinor, totalMinor, in.Currency, payRec.ID, in.Locale, now,
	)
	if err != nil {
		return OrderRecord{}, err
	}
	orderID, _ := execRes.LastInsertId()

	if err := tx.Commit(); err != nil {
		return OrderRecord{}, err
	}
	committed = true

	rec := OrderRecord{
		ID:                orderID,
		Code:              orderCode,
		BuyerEmail:        in.BuyerEmail,
		SKU:               prod.SKU,
		Qty:               in.Qty,
		UnitMinor:         unitMinor,
		DiscountMinor:     discountMinor,
		TotalMinor:        totalMinor,
		Currency:          in.Currency,
		PaymentID:         payRec.ID,
		Status:            "paid",
		Locale:            in.Locale,
		CreatedAt:         now,
		FormattedTotal:    i18n.FormatCurrency(in.Locale, float64(totalMinor)/100.0, in.Currency),
		FormattedDiscount: i18n.FormatCurrency(in.Locale, float64(discountMinor)/100.0, in.Currency),
	}

	c.hub.publish(LiveCommerceEvent{
		Kind:       "order.paid",
		OrderCode:  rec.Code,
		Status:     rec.Status,
		TotalMinor: rec.TotalMinor,
		Currency:   rec.Currency,
		Summary:    fmt.Sprintf("Order %s captured (%d x %s = %s)", rec.Code, rec.Qty, rec.SKU, rec.FormattedTotal),
	})
	return rec, nil
}

func (c *CommerceApp) transitionOrderStatus(ctx context.Context, code, newStatus, summary string) (OrderRecord, error) {
	ord, err := c.getOrderByCode(ctx, code)
	if err != nil {
		return OrderRecord{}, err
	}
	if ord.Status != newStatus {
		// Updating orders.status fires trg_orders_ledger_update -> appends STATUS_<newStatus> into ledger_audit!
		if _, err := c.Data.SQLiteDB.ExecContext(ctx,
			`UPDATE orders SET status = ? WHERE code = ?`,
			newStatus, ord.Code,
		); err != nil {
			return OrderRecord{}, err
		}
		ord.Status = newStatus
	}
	if summary == "" {
		summary = fmt.Sprintf("Order %s transitioned to %s", ord.Code, ord.Status)
	}
	c.hub.publish(LiveCommerceEvent{
		Kind:       "order." + newStatus,
		OrderCode:  ord.Code,
		Status:     ord.Status,
		TotalMinor: ord.TotalMinor,
		Currency:   ord.Currency,
		Summary:    summary,
	})
	return *ord, nil
}

func (c *CommerceApp) refundOrder(ctx context.Context, code, reason string) (OrderRecord, error) {
	ord, err := c.getOrderByCode(ctx, code)
	if err != nil {
		return OrderRecord{}, err
	}
	if ord.Status == "refunded" {
		return *ord, nil
	}
	if ord.PaymentID != "" {
		_, err := c.Commerce.Payments.RefundPayment(ctx, payment.RefundPaymentInput{
			MerchantID:     commercepack.DefaultMerchantID,
			TenantID:       "default",
			PaymentID:      ord.PaymentID,
			Reason:         reason,
			IdempotencyKey: "refund:" + ord.Code,
		})
		if err != nil && !errors.Is(err, payment.ErrNotFound) {
			return OrderRecord{}, err
		}
	}
	return c.transitionOrderStatus(ctx, ord.Code, "refunded", fmt.Sprintf("Order %s refunded (%s)", ord.Code, reason))
}

func (c *CommerceApp) archiveSettledOrders(ctx context.Context) (SettlementArchiveSummary, error) {
	archivePath := filepath.Join(c.Core.DataDir, "sqlite", "settlement_archive.sqlite")
	if err := os.MkdirAll(filepath.Dir(archivePath), 0o755); err != nil {
		return SettlementArchiveSummary{}, err
	}

	conn, err := c.Data.SQLiteDB.Conn(ctx)
	if err != nil {
		return SettlementArchiveSummary{}, err
	}
	defer conn.Close()

	attached := false
	defer func() {
		if attached {
			_, _ = conn.ExecContext(context.Background(), `DETACH DATABASE settlement_archive`)
		}
	}()

	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS settlement_archive`, archivePath); err != nil {
		return SettlementArchiveSummary{}, fmt.Errorf("rawcommerce: attach settlement_archive: %w", err)
	}
	attached = true

	if _, err := conn.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS settlement_archive.settled_orders (
			order_code TEXT PRIMARY KEY,
			buyer_email TEXT,
			total_minor INTEGER,
			currency TEXT,
			payment_id TEXT,
			archived_at TEXT
		)`,
	); err != nil {
		return SettlementArchiveSummary{}, fmt.Errorf("rawcommerce: create archive table: %w", err)
	}

	archivedAt := time.Now().UTC().Format(time.RFC3339)
	execRes, err := conn.ExecContext(ctx,
		`INSERT OR REPLACE INTO settlement_archive.settled_orders (order_code, buyer_email, total_minor, currency, payment_id, archived_at)
		 SELECT code, buyer_email, total_minor, currency, payment_id, ?
		   FROM main.orders
		  WHERE status = 'paid'`,
		archivedAt,
	)
	if err != nil {
		return SettlementArchiveSummary{}, fmt.Errorf("rawcommerce: cross-db insert settled orders: %w", err)
	}
	affected, _ := execRes.RowsAffected()

	joinRows, err := conn.QueryContext(ctx,
		`SELECT m.code, a.archived_at
		   FROM main.orders m
		   JOIN settlement_archive.settled_orders a ON m.code = a.order_code
		  ORDER BY m.id ASC`,
	)
	if err != nil {
		return SettlementArchiveSummary{}, fmt.Errorf("rawcommerce: cross-db reconciliation join: %w", err)
	}
	var codes []string
	for joinRows.Next() {
		var code, ts string
		if err := joinRows.Scan(&code, &ts); err != nil {
			_ = joinRows.Close()
			return SettlementArchiveSummary{}, err
		}
		codes = append(codes, code)
	}
	if err := joinRows.Close(); err != nil {
		return SettlementArchiveSummary{}, err
	}

	if _, err := conn.ExecContext(ctx, `DETACH DATABASE settlement_archive`); err != nil {
		return SettlementArchiveSummary{}, fmt.Errorf("rawcommerce: detach settlement_archive: %w", err)
	}
	attached = false

	summary := SettlementArchiveSummary{
		ArchivePath:     archivePath,
		ArchivedCount:   int(affected),
		ReconciledCount: len(codes),
		OrderCodes:      codes,
		ArchivedAt:      archivedAt,
	}
	c.hub.publish(LiveCommerceEvent{
		Kind:    "ledger.archived",
		Summary: fmt.Sprintf("Archived %d paid orders (%d reconciled across attached database)", summary.ArchivedCount, summary.ReconciledCount),
	})
	return summary, nil
}

func (c *CommerceApp) listProducts(ctx context.Context, locale string) ([]ProductRecord, error) {
	loc := c.normalizeLocale(locale)
	rows, err := c.Data.SQLiteDB.QueryContext(ctx,
		`SELECT id, sku, title, category, description, price_minor, currency, stock_qty FROM products ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ProductRecord
	for rows.Next() {
		var p ProductRecord
		if err := rows.Scan(&p.ID, &p.SKU, &p.Title, &p.Category, &p.Description, &p.PriceMinor, &p.Currency, &p.StockQty); err != nil {
			return nil, err
		}
		p.FormattedPrice = i18n.FormatCurrency(loc, float64(p.PriceMinor)/100.0, p.Currency)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (c *CommerceApp) listOrders(ctx context.Context, locale string) ([]OrderRecord, error) {
	loc := c.normalizeLocale(locale)
	rows, err := c.Data.SQLiteDB.QueryContext(ctx,
		`SELECT id, code, buyer_email, sku, qty, unit_minor, discount_minor, total_minor, currency, payment_id, status, locale, created_at
		   FROM orders
		  ORDER BY id DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []OrderRecord
	for rows.Next() {
		var o OrderRecord
		if err := rows.Scan(
			&o.ID, &o.Code, &o.BuyerEmail, &o.SKU, &o.Qty,
			&o.UnitMinor, &o.DiscountMinor, &o.TotalMinor,
			&o.Currency, &o.PaymentID, &o.Status, &o.Locale, &o.CreatedAt,
		); err != nil {
			return nil, err
		}
		fmtLoc := loc
		if fmtLoc == "" {
			fmtLoc = c.normalizeLocale(o.Locale)
		}
		o.FormattedTotal = i18n.FormatCurrency(fmtLoc, float64(o.TotalMinor)/100.0, o.Currency)
		o.FormattedDiscount = i18n.FormatCurrency(fmtLoc, float64(o.DiscountMinor)/100.0, o.Currency)
		out = append(out, o)
	}
	return out, rows.Err()
}

func (c *CommerceApp) getOrderByCode(ctx context.Context, code string) (*OrderRecord, error) {
	var o OrderRecord
	err := c.Data.SQLiteDB.QueryRowContext(ctx,
		`SELECT id, code, buyer_email, sku, qty, unit_minor, discount_minor, total_minor, currency, payment_id, status, locale, created_at
		   FROM orders
		  WHERE code = ?`,
		strings.ToUpper(strings.TrimSpace(code)),
	).Scan(
		&o.ID, &o.Code, &o.BuyerEmail, &o.SKU, &o.Qty,
		&o.UnitMinor, &o.DiscountMinor, &o.TotalMinor,
		&o.Currency, &o.PaymentID, &o.Status, &o.Locale, &o.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	loc := c.normalizeLocale(o.Locale)
	o.FormattedTotal = i18n.FormatCurrency(loc, float64(o.TotalMinor)/100.0, o.Currency)
	o.FormattedDiscount = i18n.FormatCurrency(loc, float64(o.DiscountMinor)/100.0, o.Currency)
	return &o, nil
}

func (c *CommerceApp) getOrderByPaymentID(ctx context.Context, paymentID string) (*OrderRecord, error) {
	var code string
	err := c.Data.SQLiteDB.QueryRowContext(ctx,
		`SELECT code FROM orders WHERE payment_id = ? LIMIT 1`,
		strings.TrimSpace(paymentID),
	).Scan(&code)
	if err != nil {
		return nil, err
	}
	return c.getOrderByCode(ctx, code)
}

func (c *CommerceApp) listLedgerAudit(ctx context.Context, locale string, limit int) ([]LedgerAuditRecord, error) {
	loc := c.normalizeLocale(locale)
	if limit <= 0 {
		limit = 25
	}
	rows, err := c.Data.SQLiteDB.QueryContext(ctx,
		`SELECT id, order_code, event_type, amount_minor, currency, created_at
		   FROM ledger_audit
		  ORDER BY id DESC
		  LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LedgerAuditRecord
	for rows.Next() {
		var a LedgerAuditRecord
		if err := rows.Scan(&a.ID, &a.OrderCode, &a.EventType, &a.AmountMinor, &a.Currency, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.FormattedAmount = i18n.FormatCurrency(loc, float64(a.AmountMinor)/100.0, a.Currency)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (c *CommerceApp) computeStats(ctx context.Context) (CommerceStats, error) {
	tStats := c.Observability.Tracer.Stats()
	st := CommerceStats{
		AppName:          c.Core.Config.String("APP_NAME", "RawCommerce"),
		Kernel:           "github.com/ericsonweah/rawgo/mvc/core",
		ActivePrimitives: len(c.Core.ActivePrimitives()),
		Extensions:       c.Core.ExtensionNames(),
		VIPRebateEnabled: c.isVIPRebateEnabled(DemoBuyerEmail),
		StoredSpans:      tStats.StoredSpans,
		WAFBlockedEvents: len(c.Observability.Shield.RecentAttackEvents()),
	}
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM products`).Scan(&st.ProductsCount)
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE status = 'paid'`).Scan(&st.PaidOrders)
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE status = 'fulfilled'`).Scan(&st.FulfilledOrders)
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE status = 'refunded'`).Scan(&st.RefundedOrders)
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM ledger_audit`).Scan(&st.LedgerEvents)
	_ = c.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COALESCE(SUM(total_minor), 0) FROM orders WHERE status IN ('paid', 'fulfilled')`).Scan(&st.GrossVolumeMinor)
	return st, nil
}

func (c *CommerceApp) registerMCPSurface() error {
	srv := c.AI.MCPServer

	type mcpSearchOut struct {
		Hits []CatalogSearchHit `json:"hits"`
	}
	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "commerce.search_catalog",
		Description: "Searches the SQLite v0.3.0 FTS5 product catalog using Porter stemming, BM25 ranking, and highlighted snippets",
	}, func(ctx context.Context, _ *mcp.CallContext, in SearchCatalogInput) (mcpSearchOut, error) {
		res, err := c.Core.ExecuteOperation(ctx, "catalog.search", map[string]any{
			"query": in.Query,
			"limit": in.Limit,
		})
		if err != nil {
			return mcpSearchOut{}, err
		}
		hits, _ := res.([]CatalogSearchHit)
		return mcpSearchOut{Hits: hits}, nil
	}); err != nil {
		return err
	}

	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "commerce.checkout",
		Description: "Executes an atomic SQLite + payment checkout with zero-oversell B-Tree trigger protection and VIP rebate evaluation",
	}, func(ctx context.Context, _ *mcp.CallContext, in CheckoutOrderInput) (OrderRecord, error) {
		buyer := in.BuyerEmail
		if strings.TrimSpace(buyer) == "" {
			buyer = DemoBuyerEmail
		}
		curr := in.Currency
		if strings.TrimSpace(curr) == "" {
			curr = "USD"
		}
		loc := in.Locale
		if strings.TrimSpace(loc) == "" {
			loc = "en-US"
		}
		res, err := c.Core.ExecuteOperation(ctx, "order.checkout", map[string]any{
			"sku":                in.SKU,
			"qty":                in.Qty,
			"currency":           curr,
			"buyer_email":        buyer,
			"locale":             loc,
			"payment_method_ref": in.PaymentMethodRef,
			"idempotency_key":    in.IdempotencyKey,
		})
		if err != nil {
			return OrderRecord{}, err
		}
		rec, _ := res.(OrderRecord)
		return rec, nil
	}); err != nil {
		return err
	}

	type emptyIn struct{}
	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "commerce.archive_settled",
		Description: "Attaches settlement_archive.sqlite via ATTACH DATABASE, exports paid orders, verifies cross-DB JOIN reconciliation, and detaches",
	}, func(ctx context.Context, _ *mcp.CallContext, _ emptyIn) (SettlementArchiveSummary, error) {
		res, err := c.Core.ExecuteOperation(ctx, "ledger.archive_settled", nil)
		if err != nil {
			return SettlementArchiveSummary{}, err
		}
		sum, _ := res.(SettlementArchiveSummary)
		return sum, nil
	}); err != nil {
		return err
	}

	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "commerce.stats",
		Description: "Returns live operational counts across SQLite v0.3.0, Commerce payments/flags, Observability OTLP/WAF, and Core MVC",
	}, func(ctx context.Context, _ *mcp.CallContext, _ emptyIn) (CommerceStats, error) {
		return c.computeStats(ctx)
	}); err != nil {
		return err
	}

	if err := srv.RegisterResourceTemplate(mcp.ResourceTemplate{
		URITemplate: "rawcommerce://orders/{code}",
		Name:        "RawCommerce Order Record",
		Description: "Reads a live SQLite order record by order code (e.g. ORD-1001)",
		MIMEType:    "application/json",
	}, func(ctx context.Context, _ *mcp.CallContext, uri string, params map[string]string) ([]mcp.ResourceContents, error) {
		ord, err := c.getOrderByCode(ctx, params["code"])
		if err != nil {
			return nil, mcp.ErrResourceNotFound
		}
		raw, _ := json.MarshalIndent(ord, "", "  ")
		return []mcp.ResourceContents{{
			URI:      uri,
			MIMEType: "application/json",
			Text:     string(raw),
		}}, nil
	}); err != nil {
		return err
	}

	return nil
}

func anyToString(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case fmt.Stringer:
		return val.String()
	default:
		if v == nil {
			return ""
		}
		return fmt.Sprintf("%v", v)
	}
}

func anyToInt(v any, fallback int) int {
	switch val := v.(type) {
	case int:
		return val
	case int64:
		return int(val)
	case float64:
		return int(val)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
			return n
		}
	}
	return fallback
}

func anyToInt64(v any, fallback int64) int64 {
	switch val := v.(type) {
	case int64:
		return val
	case int:
		return int64(val)
	case float64:
		return int64(val)
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64); err == nil {
			return n
		}
	}
	return fallback
}

func anyToBool(v any) bool {
	switch val := v.(type) {
	case bool:
		return val
	case string:
		s := strings.ToLower(strings.TrimSpace(val))
		return s == "1" || s == "true" || s == "yes" || s == "on"
	case int:
		return val != 0
	case float64:
		return val != 0
	default:
		return false
	}
}
