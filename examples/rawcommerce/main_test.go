package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/lsp"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/pdf"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

var (
	csrfHiddenInputRe = regexp.MustCompile(`name="_csrf"\s+value="([^"]+)"`)
	scriptTagRe       = regexp.MustCompile(`(?is)<script\b[^>]*>`)
)

func newTestCommerce(t *testing.T) (*CommerceApp, string) {
	t.Helper()
	dataDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawCommerce Test Storefront")
	cfg.Set("APP_SECRET", "rawcommerce-test-super-secret-value-2026")

	app, err := NewCommerceApp(CommerceOptions{
		Config:  cfg,
		DataDir: dataDir,
	})
	if err != nil {
		t.Fatalf("NewCommerceApp: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(func() {
		_ = app.Shutdown(context.Background())
		cancel()
	})
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	return app, dataDir
}

func newBrowserClient(t *testing.T, followRedirects bool) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	cli := &http.Client{
		Jar:     jar,
		Timeout: 6 * time.Second,
	}
	if !followRedirects {
		cli.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return cli
}

func extractCSRFToken(t *testing.T, htmlBody string) string {
	t.Helper()
	m := csrfHiddenInputRe.FindStringSubmatch(htmlBody)
	if len(m) < 2 || m[1] == "" {
		t.Fatalf("missing _csrf hidden input in HTML:\n%s", htmlBody)
	}
	return m[1]
}

func loginSession(t *testing.T, baseURL string, cli *http.Client, email, password string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, baseURL+RouteAuthLoginPage(), nil)
	req.Header.Set("Accept", "text/html")
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatalf("GET /login: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /login status = %d", resp.StatusCode)
	}
	csrfTok := extractCSRFToken(t, string(bodyBytes))

	form := url.Values{
		"_csrf":    {csrfTok},
		"email":    {email},
		"password": {password},
	}
	postResp, err := cli.PostForm(baseURL+RouteAuthLoginSubmit(), form)
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusSeeOther && postResp.StatusCode != http.StatusOK {
		t.Fatalf("login %s failed with status %d", email, postResp.StatusCode)
	}

	sfReq, _ := http.NewRequest(http.MethodGet, baseURL+RouteCommerceStorefront(), nil)
	sfReq.Header.Set("Accept", "text/html")
	sfResp, err := cli.Do(sfReq)
	if err != nil {
		t.Fatalf("GET / after login: %v", err)
	}
	sfBody, _ := io.ReadAll(sfResp.Body)
	_ = sfResp.Body.Close()
	if sfResp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d", sfResp.StatusCode)
	}
	return string(sfBody)
}

func TestRawCommerceCoreArchitectureModernWebAndRBAC(t *testing.T) {
	app, _ := newTestCommerce(t)

	// 1. Verify lean mvc/core + 4 domain packs = 72 active primitives (20 core + 11 data + 22 commerce + 3 observability + 16 ai).
	if got := len(app.Core.ActivePrimitives()); got != 72 {
		t.Fatalf("ActivePrimitives count = %d, want 72", got)
	}
	if got := strings.Join(app.Core.ExtensionNames(), ","); got != "data,commerce,observability,ai" {
		t.Fatalf("ExtensionNames = %q, want %q", got, "data,commerce,observability,ai")
	}

	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 2. Unauthenticated browser GET / redirects 303 to /login; API GET /api/orders returns 401.
	noRedir := newBrowserClient(t, false)
	unauthHTML, _ := http.NewRequest(http.MethodGet, ts.URL+"/", nil)
	unauthHTML.Header.Set("Accept", "text/html")
	resp, err := noRedir.Do(unauthHTML)
	if err != nil {
		t.Fatalf("unauth GET /: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("expected 303 redirect to /login, got status=%d loc=%q", resp.StatusCode, resp.Header.Get("Location"))
	}

	apiResp, err := noRedir.Get(ts.URL + RouteApiOrdersList())
	if err != nil {
		t.Fatalf("unauth GET /api/orders: %v", err)
	}
	_ = apiResp.Body.Close()
	if apiResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /api/orders, got %d", apiResp.StatusCode)
	}

	// 3. POST /login without _csrf is rejected with 403 Forbidden.
	csrfRejectClient := newBrowserClient(t, false)
	badPost, err := csrfRejectClient.PostForm(ts.URL+RouteAuthLoginSubmit(), url.Values{
		"email":    {DemoMerchantEmail},
		"password": {DemoMerchantPass},
	})
	if err != nil {
		t.Fatalf("POST /login without csrf: %v", err)
	}
	_ = badPost.Body.Close()
	if badPost.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF rejection, got %d", badPost.StatusCode)
	}

	// 4. Sign in as merchant admin and verify strict CSP + zero inline scripts/styles + modern HTML5 baseline markers.
	merchantCli := newBrowserClient(t, true)
	storeHTML := loginSession(t, ts.URL, merchantCli, DemoMerchantEmail, DemoMerchantPass)

	sfCheckReq, _ := http.NewRequest(http.MethodGet, ts.URL+RouteCommerceStorefront(), nil)
	sfCheckReq.Header.Set("Accept", "text/html")
	sfCheckResp, err := merchantCli.Do(sfCheckReq)
	if err != nil {
		t.Fatalf("GET / check headers: %v", err)
	}
	_ = sfCheckResp.Body.Close()
	csp := sfCheckResp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("expected strict CSP with script-src 'self', got %q", csp)
	}

	for _, tag := range scriptTagRe.FindAllString(storeHTML, -1) {
		if !strings.Contains(tag, `src="/static/`) {
			t.Fatalf("found non-external script tag violating script-src 'self': %s", tag)
		}
	}
	if strings.Contains(storeHTML, "<style") || strings.Contains(storeHTML, `style="`) {
		t.Fatalf("expected zero inline <style> or style=\"...\" attributes in storefront HTML")
	}

	requiredMarkers := []string{
		`<meta name="color-scheme" content="light dark">`,
		`<script src="/static/theme-init.js"></script>`,
		`<script type="module" src="/static/rawcommerce.js"></script>`,
		`<dialog id="new-product-dialog" closedby="any"`,
		`commandfor="new-product-dialog"`,
		`command="show-modal"`,
		`focusgroup="tablist nomemory"`,
		`hidden="until-found"`,
		`aria-live="polite"`,
		`role="region"`,
		`data-error="`,
	}
	for _, marker := range requiredMarkers {
		if !strings.Contains(storeHTML, marker) {
			t.Fatalf("missing modern web marker %q in storefront HTML", marker)
		}
	}

	// 5. RBAC enforcement: buyer gets 403 on admin-only product.create and ledger.archive_settled; admin succeeds.
	buyerCli := newBrowserClient(t, false)
	buyerHTML := loginSession(t, ts.URL, newBrowserClient(t, true), DemoBuyerEmail, DemoBuyerPass)
	_ = buyerHTML
	// Sign in buyerCli (non-redirecting after session established)
	_ = loginSession(t, ts.URL, buyerCli, DemoBuyerEmail, DemoBuyerPass)
	buyerStoreResp, _ := buyerCli.Get(ts.URL + RouteCommerceStorefront())
	buyerStoreBytes, _ := io.ReadAll(buyerStoreResp.Body)
	_ = buyerStoreResp.Body.Close()
	buyerCSRF := extractCSRFToken(t, string(buyerStoreBytes))

	buyerProdResp, err := buyerCli.PostForm(ts.URL+RouteProductsCreate(), url.Values{
		"_csrf":       {buyerCSRF},
		"sku":         {"SKU-FORBID-01"},
		"title":       {"Unauthorized Product"},
		"category":    {"security"},
		"description": {"Buyer should not be permitted to register merchant SKUs."},
		"price_minor": {"9900"},
		"currency":    {"USD"},
		"stock_qty":   {"5"},
	})
	if err != nil {
		t.Fatalf("buyer POST /products: %v", err)
	}
	_ = buyerProdResp.Body.Close()
	if buyerProdResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for buyer on POST /products, got %d", buyerProdResp.StatusCode)
	}

	buyerArchResp, err := buyerCli.PostForm(ts.URL+RouteLedgerArchive(), url.Values{
		"_csrf": {buyerCSRF},
	})
	if err != nil {
		t.Fatalf("buyer POST /ledger/archive: %v", err)
	}
	_ = buyerArchResp.Body.Close()
	if buyerArchResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for buyer on POST /ledger/archive, got %d", buyerArchResp.StatusCode)
	}

	// Admin succeeds on POST /products
	merchantCSRF := extractCSRFToken(t, storeHTML)
	adminProdReq, _ := http.NewRequest(http.MethodPost, ts.URL+RouteProductsCreate(), strings.NewReader(url.Values{
		"_csrf":       {merchantCSRF},
		"sku":         {"SKU-VAULT-09"},
		"title":       {"Cold Storage Multisig Vault"},
		"category":    {"security"},
		"description": {"Air-gapped institutional multisignature custody vault for sovereign reserves."},
		"price_minor": {"39900"},
		"currency":    {"USD"},
		"stock_qty":   {"6"},
	}.Encode()))
	adminProdReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	adminProdReq.Header.Set("Accept", "application/json")
	adminProdResp, err := merchantCli.Do(adminProdReq)
	if err != nil {
		t.Fatalf("merchant POST /products: %v", err)
	}
	_ = adminProdResp.Body.Close()
	if adminProdResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created for merchant admin on POST /products, got %d", adminProdResp.StatusCode)
	}
}

func TestRawCommerceSQLiteV030FTSTriggersAndAttachArchive(t *testing.T) {
	app, dataDir := newTestCommerce(t)
	ctx := context.Background()

	// 1. FTS5 catalog.search: Porter stemming, prefix, phrase, boolean, bm25 ranking, and <mark> snippet highlighting.
	assertSearchSKU := func(query, wantSKU string, requireMark bool) []CatalogSearchHit {
		t.Helper()
		raw, err := ExecCatalogSearch(ctx, app.Core, map[string]any{
			"query":  query,
			"locale": "en-US",
			"limit":  10,
		})
		if err != nil {
			t.Fatalf("catalog.search(%q) error: %v", query, err)
		}
		hits, ok := raw.([]CatalogSearchHit)
		if !ok || len(hits) == 0 {
			t.Fatalf("catalog.search(%q) returned 0 hits", query)
		}
		found := false
		for _, h := range hits {
			if h.SKU == wantSKU {
				found = true
				if h.BM25Score == 0 {
					t.Fatalf("expected non-zero BM25Score for %s on query %q", h.SKU, query)
				}
				if requireMark && (!strings.Contains(h.Snippet, "<mark>") || !strings.Contains(h.Snippet, "</mark>")) {
					t.Fatalf("expected <mark>...</mark> snippet for %s on query %q, got %q", h.SKU, query, h.Snippet)
				}
			}
		}
		if !found {
			t.Fatalf("catalog.search(%q) hits=%+v did not include %s", query, hits, wantSKU)
		}
		return hits
	}

	// Porter stemmer: "vault" matches "vaults" in description (col index 2 -> <mark>highlighted</mark>)
	assertSearchSKU("vault", "SKU-HSM-01", true)
	// Prefix query: "telemet*" matches "telemetry" in SKU-POS-02 description
	assertSearchSKU("telemet*", "SKU-POS-02", true)
	// Exact phrase query: `"offline settlement"` matches SKU-HSM-01 description
	assertSearchSKU(`"offline settlement"`, "SKU-HSM-01", true)
	// Boolean query: `treasury AND reconciliation` matches SKU-GW-03; `security NOT passkey` excludes SKU-KEY-04
	assertSearchSKU("treasury AND reconciliation", "SKU-GW-03", true)
	boolHits := assertSearchSKU("security NOT passkey", "SKU-HSM-01", false)
	for _, h := range boolHits {
		if h.SKU == "SKU-KEY-04" {
			t.Fatalf("expected NOT operator to exclude SKU-KEY-04, got %+v", boolHits)
		}
	}

	// Trigger trg_products_fts_sync: inserting a new product automatically indexes it in catalog_fts!
	_, err := ExecProductCreate(ctx, app.Core, map[string]any{
		"sku":         "SKU-QKD-05",
		"title":       "Photonic QKD Settlement Link",
		"category":    "infrastructure",
		"description": "Quantum photonic transceivers securing interbank clearing channels.",
		"price_minor": 89900,
		"currency":    "USD",
		"stock_qty":   4,
	})
	if err != nil {
		t.Fatalf("ExecProductCreate: %v", err)
	}
	// Query singular "transceiver" -> Porter stemmer matches plural "transceivers" in description!
	assertSearchSKU("transceiver", "SKU-QKD-05", true)

	// 2. Trigger trg_products_stock_guard: oversell (qty > stock_qty) aborts with "insufficient inventory stock" and leaves state untouched!
	var beforeOrders, beforeLedger, beforeStock int
	_ = app.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders`).Scan(&beforeOrders)
	_ = app.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM ledger_audit`).Scan(&beforeLedger)
	_ = app.Data.SQLiteDB.QueryRowContext(ctx, `SELECT stock_qty FROM products WHERE sku = 'SKU-KEY-04'`).Scan(&beforeStock)
	if beforeStock != 3 {
		t.Fatalf("expected initial SKU-KEY-04 stock_qty = 3, got %d", beforeStock)
	}

	_, oversellErr := ExecOrderCheckout(ctx, app.Core, map[string]any{
		"sku":         "SKU-KEY-04",
		"qty":         10,
		"currency":    "USD",
		"buyer_email": DemoBuyerEmail,
		"locale":      "en-US",
	})
	if oversellErr == nil || !strings.Contains(oversellErr.Error(), "insufficient inventory stock") {
		t.Fatalf("expected trg_products_stock_guard error containing 'insufficient inventory stock', got %v", oversellErr)
	}

	var afterOversellOrders, afterOversellLedger, afterOversellStock int
	_ = app.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders`).Scan(&afterOversellOrders)
	_ = app.Data.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM ledger_audit`).Scan(&afterOversellLedger)
	_ = app.Data.SQLiteDB.QueryRowContext(ctx, `SELECT stock_qty FROM products WHERE sku = 'SKU-KEY-04'`).Scan(&afterOversellStock)
	if afterOversellStock != beforeStock || afterOversellOrders != beforeOrders || afterOversellLedger != beforeLedger {
		t.Fatalf("oversell mutated state: stock=%d(want %d) orders=%d(want %d) ledger=%d(want %d)",
			afterOversellStock, beforeStock, afterOversellOrders, beforeOrders, afterOversellLedger, beforeLedger)
	}

	// 3. Triggers trg_orders_ledger_insert & trg_orders_ledger_update on valid checkout + fulfillment.
	coRaw, err := ExecOrderCheckout(ctx, app.Core, map[string]any{
		"sku":         "SKU-KEY-04",
		"qty":         2,
		"currency":    "USD",
		"buyer_email": DemoBuyerEmail,
		"locale":      "en-US",
	})
	if err != nil {
		t.Fatalf("valid checkout failed: %v", err)
	}
	ord := coRaw.(OrderRecord)

	var remStock int
	_ = app.Data.SQLiteDB.QueryRowContext(ctx, `SELECT stock_qty FROM products WHERE sku = 'SKU-KEY-04'`).Scan(&remStock)
	if remStock != 1 {
		t.Fatalf("expected remaining stock 1 after buying 2 of 3, got %d", remStock)
	}

	var insertAuditCount int
	_ = app.Data.SQLiteDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ledger_audit WHERE order_code = ? AND event_type = 'ORDER_PAID'`,
		ord.Code,
	).Scan(&insertAuditCount)
	if insertAuditCount != 1 {
		t.Fatalf("expected trg_orders_ledger_insert to write 1 ORDER_PAID row for %s, got %d", ord.Code, insertAuditCount)
	}

	// Create a second paid order so we have multiple paid orders for ATTACH DATABASE archiving, then fulfill the first one.
	co2Raw, err := ExecOrderCheckout(ctx, app.Core, map[string]any{
		"sku":         "SKU-HSM-01",
		"qty":         1,
		"currency":    "EUR",
		"buyer_email": DemoBuyerEmail,
		"locale":      "fr-FR",
	})
	if err != nil {
		t.Fatalf("second valid checkout failed: %v", err)
	}
	ord2 := co2Raw.(OrderRecord)

	if _, err := ExecOrderFulfill(ctx, app.Core, map[string]any{"code": ord.Code}); err != nil {
		t.Fatalf("ExecOrderFulfill: %v", err)
	}
	var fulfillAuditCount int
	_ = app.Data.SQLiteDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ledger_audit WHERE order_code = ? AND event_type = 'STATUS_fulfilled'`,
		ord.Code,
	).Scan(&fulfillAuditCount)
	if fulfillAuditCount != 1 {
		t.Fatalf("expected trg_orders_ledger_update to write STATUS_fulfilled for %s, got %d", ord.Code, fulfillAuditCount)
	}

	// 4. ATTACH DATABASE settlement archive + cross-DB JOIN reconciliation + InspectFile + /usr/bin/sqlite3 PRAGMA integrity_check.
	archRaw, err := ExecLedgerArchiveSettled(ctx, app.Core, nil)
	if err != nil {
		t.Fatalf("ExecLedgerArchiveSettled: %v", err)
	}
	archSum := archRaw.(SettlementArchiveSummary)
	if archSum.ArchivedCount < 2 || archSum.ReconciledCount < 2 {
		t.Fatalf("expected at least 2 paid orders archived & reconciled (ORD-1001 and %s), got %+v", ord2.Code, archSum)
	}

	mainDBPath := app.Data.SQLitePath
	archiveDBPath := archSum.ArchivePath
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown before InspectFile: %v", err)
	}

	mainReport, err := sqlite.InspectFile(mainDBPath)
	if err != nil {
		t.Fatalf("sqlite.InspectFile(main): %v", err)
	}
	if !mainReport.IntegrityOK {
		t.Fatalf("main DB IntegrityOK = false: %+v", mainReport.IntegrityMessages)
	}
	if len(mainReport.Triggers) == 0 {
		t.Fatalf("expected mainReport.Triggers > 0, got 0")
	}
	if len(mainReport.VirtualTables) == 0 {
		t.Fatalf("expected mainReport.VirtualTables > 0, got 0")
	}

	archReport, err := sqlite.InspectFile(archiveDBPath)
	if err != nil {
		t.Fatalf("sqlite.InspectFile(archive): %v", err)
	}
	if !archReport.IntegrityOK {
		t.Fatalf("archive DB IntegrityOK = false: %+v", archReport.IntegrityMessages)
	}

	if sqliteBin, lookErr := exec.LookPath("/usr/bin/sqlite3"); lookErr == nil {
		for _, dbFile := range []string{mainDBPath, archiveDBPath} {
			out, cmdErr := exec.Command(sqliteBin, dbFile, "PRAGMA integrity_check;").CombinedOutput()
			if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
				t.Fatalf("/usr/bin/sqlite3 %s PRAGMA integrity_check = %q (err=%v, dir=%s)", dbFile, string(out), cmdErr, dataDir)
			}
		}
	}
}

func TestRawCommercePackPaymentsPDFWebhooksI18nWAFAndMCP(t *testing.T) {
	app, _ := newTestCommerce(t)
	ctx := context.Background()
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. Observability WAF blocks GET /.env and SQLi queries with 403; legitimate requests emit W3C traceparent + OTLP spans.
	envResp, err := http.Get(ts.URL + "/.env")
	if err != nil {
		t.Fatalf("GET /.env: %v", err)
	}
	_ = envResp.Body.Close()
	if envResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected WAF 403 on GET /.env, got %d", envResp.StatusCode)
	}

	sqliResp, err := http.Get(ts.URL + "/login?probe=%27%20UNION%20SELECT%20password_hash%20FROM%20users--")
	if err != nil {
		t.Fatalf("GET SQLi probe: %v", err)
	}
	_ = sqliResp.Body.Close()
	if sqliResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected WAF 403 on SQLi query probe, got %d", sqliResp.StatusCode)
	}

	merchantCli := newBrowserClient(t, true)
	_ = loginSession(t, ts.URL, merchantCli, DemoMerchantEmail, DemoMerchantPass)

	frResp, err := merchantCli.Get(ts.URL + RouteCommerceStorefront() + "?locale=fr-FR")
	if err != nil {
		t.Fatalf("GET /?locale=fr-FR: %v", err)
	}
	frBytes, _ := io.ReadAll(frResp.Body)
	_ = frResp.Body.Close()
	if frResp.Header.Get("Traceparent") == "" {
		t.Fatalf("expected W3C traceparent response header on GET /")
	}
	if !strings.Contains(string(frBytes), "Boutique Souveraine Multi-Devises") {
		t.Fatalf("expected French storefront title on ?locale=fr-FR")
	}

	esResp, err := merchantCli.Get(ts.URL + RouteCommerceStorefront() + "?locale=es-ES")
	if err != nil {
		t.Fatalf("GET /?locale=es-ES: %v", err)
	}
	esBytes, _ := io.ReadAll(esResp.Body)
	_ = esResp.Body.Close()
	if !strings.Contains(string(esBytes), "Comercio Soberano Multidivisa") {
		t.Fatalf("expected Spanish storefront title on ?locale=es-ES")
	}

	bundleResp, err := merchantCli.Get(ts.URL + RouteApiI18nBundle() + "?locale=fr-FR")
	if err != nil {
		t.Fatalf("GET /api/i18n/bundle: %v", err)
	}
	bundleBytes, _ := io.ReadAll(bundleResp.Body)
	_ = bundleResp.Body.Close()
	if !strings.Contains(string(bundleBytes), "Paiement Instantane") {
		t.Fatalf("expected French i18n bundle payload, got %s", string(bundleBytes))
	}

	otlpResp, err := merchantCli.Get(ts.URL + "/_packs/observability/traces/otlp")
	if err != nil {
		t.Fatalf("GET OTLP traces: %v", err)
	}
	otlpBytes, _ := io.ReadAll(otlpResp.Body)
	_ = otlpResp.Body.Close()
	if otlpResp.StatusCode != http.StatusOK || !strings.Contains(string(otlpBytes), "resourceSpans") {
		t.Fatalf("expected OTLP trace export JSON, got status=%d body=%s", otlpResp.StatusCode, string(otlpBytes))
	}

	// 2. Open SSE /events/stream, checkout with VIP 10% rebate, download PDF 1.7 invoice, then toggle flag off and compare!
	sseCtx, cancelSSE := context.WithCancel(ctx)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+RouteEventsStream(), nil)
	sseResp, err := merchantCli.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /events/stream: %v", err)
	}
	defer sseResp.Body.Close()
	sseReader := bufio.NewReader(sseResp.Body)

	coRebateRaw, err := ExecOrderCheckout(ctx, app.Core, map[string]any{
		"sku":         "SKU-POS-02",
		"qty":         1,
		"currency":    "USD",
		"buyer_email": DemoBuyerEmail,
		"locale":      "fr-FR",
	})
	if err != nil {
		t.Fatalf("checkout with rebate: %v", err)
	}
	ordRebate := coRebateRaw.(OrderRecord)
	if ordRebate.DiscountMinor != 1890 || ordRebate.TotalMinor != 17010 {
		t.Fatalf("expected 10%% VIP rebate (discount=1890, total=17010), got %+v", ordRebate)
	}

	// Read SSE stream until we observe the live order.paid frame
	gotOrderSSE := false
	for i := 0; i < 12; i++ {
		line, rerr := sseReader.ReadString('\n')
		if rerr != nil {
			break
		}
		if strings.Contains(line, ordRebate.Code) {
			gotOrderSSE = true
			break
		}
	}
	if !gotOrderSSE {
		t.Fatalf("expected SSE /events/stream to broadcast order %s", ordRebate.Code)
	}
	cancelSSE()

	// Download localized PDF 1.7 invoice
	pdfResp, err := merchantCli.Get(ts.URL + RouteOrdersInvoicePdf(ordRebate.Code) + "?locale=fr-FR")
	if err != nil {
		t.Fatalf("GET invoice.pdf: %v", err)
	}
	pdfBytes, _ := io.ReadAll(pdfResp.Body)
	_ = pdfResp.Body.Close()
	if pdfResp.StatusCode != http.StatusOK || !strings.HasPrefix(pdfResp.Header.Get("Content-Type"), "application/pdf") {
		t.Fatalf("unexpected PDF response status=%d ct=%q", pdfResp.StatusCode, pdfResp.Header.Get("Content-Type"))
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.7")) {
		t.Fatalf("expected %%PDF-1.7 header, got %q", string(pdfBytes[:min(16, len(pdfBytes))]))
	}
	pdfInfo, err := pdf.InspectPDF(pdfBytes)
	if err != nil || pdfInfo.Version != "1.7" || pdfInfo.PageCount < 1 {
		t.Fatalf("pdf.InspectPDF failed: info=%+v err=%v", pdfInfo, err)
	}

	// Disable vip-instant-rebate flag and verify full-price checkout
	if _, err := ExecFlagToggle(ctx, app.Core, map[string]any{
		"key":     FlagVIPInstantRebate,
		"enabled": false,
	}); err != nil {
		t.Fatalf("ExecFlagToggle(false): %v", err)
	}
	coFullRaw, err := ExecOrderCheckout(ctx, app.Core, map[string]any{
		"sku":         "SKU-POS-02",
		"qty":         1,
		"currency":    "USD",
		"buyer_email": DemoBuyerEmail,
		"locale":      "en-US",
	})
	if err != nil {
		t.Fatalf("checkout without rebate: %v", err)
	}
	ordFull := coFullRaw.(OrderRecord)
	if ordFull.DiscountMinor != 0 || ordFull.TotalMinor != 18900 {
		t.Fatalf("expected 0 rebate after disabling flag (total=18900), got %+v", ordFull)
	}

	// 3. HMAC-SHA256 Webhook verification on POST /webhooks/payment (tampered -> 401; valid -> 200 + SQLite trigger audit!).
	whEvent := payment.ProviderWebhookEvent{
		EventID:        "evt_refund_" + ordFull.Code,
		EventType:      "payment.refunded",
		LocalPaymentID: ordFull.PaymentID,
		NewStatus:      payment.StatusRefunded,
		Amount:         payment.Money{Amount: ordFull.TotalMinor, Currency: payment.Currency("USD")},
		Reason:         "customer_return",
		OccurredAt:     time.Now().UTC(),
	}
	whBody, _ := json.Marshal(whEvent)

	badWHReq, _ := http.NewRequest(http.MethodPost, ts.URL+RouteWebhooksPayment(), bytes.NewReader(whBody))
	badWHReq.Header.Set("Content-Type", "application/json")
	badWHReq.Header.Set("X-Payment-Signature", "t=1700000000,v1=deadbeef")
	badWHResp, err := http.DefaultClient.Do(badWHReq)
	if err != nil {
		t.Fatalf("POST tampered webhook: %v", err)
	}
	_ = badWHResp.Body.Close()
	if badWHResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on invalid webhook HMAC, got %d", badWHResp.StatusCode)
	}

	goodSig := app.SignWebhookPayload(time.Now(), whBody)
	goodWHReq, _ := http.NewRequest(http.MethodPost, ts.URL+RouteWebhooksPayment(), bytes.NewReader(whBody))
	goodWHReq.Header.Set("Content-Type", "application/json")
	goodWHReq.Header.Set("X-Payment-Signature", goodSig)
	goodWHResp, err := http.DefaultClient.Do(goodWHReq)
	if err != nil {
		t.Fatalf("POST valid webhook: %v", err)
	}
	goodWHBytes, _ := io.ReadAll(goodWHResp.Body)
	_ = goodWHResp.Body.Close()
	if goodWHResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on valid signed webhook, got %d: %s", goodWHResp.StatusCode, string(goodWHBytes))
	}

	updatedOrd, err := app.getOrderByCode(ctx, ordFull.Code)
	if err != nil || updatedOrd.Status != "refunded" {
		t.Fatalf("expected webhook to transition %s to refunded, got ord=%+v err=%v", ordFull.Code, updatedOrd, err)
	}
	var whLedgerCount int
	_ = app.Data.SQLiteDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ledger_audit WHERE order_code = ? AND event_type = 'STATUS_refunded'`,
		ordFull.Code,
	).Scan(&whLedgerCount)
	if whLedgerCount != 1 {
		t.Fatalf("expected trg_orders_ledger_update to record STATUS_refunded for %s, got %d", ordFull.Code, whLedgerCount)
	}

	// 4. AI Pack MCP tools over /_mcp
	mcpCli, err := mcp.DialHTTP(ctx, ts.URL+"/_mcp", mcp.HTTPClientConfig{})
	if err != nil {
		t.Fatalf("mcp.DialHTTP: %v", err)
	}
	defer mcpCli.Close()

	tools, err := mcpCli.ListTools(ctx, "")
	if err != nil || len(tools.Tools) < 4 {
		t.Fatalf("mcp ListTools = %+v, err = %v", tools, err)
	}
	mcpSearch, err := mcpCli.CallTool(ctx, "commerce.search_catalog", map[string]any{"query": "signing"})
	if err != nil || mcpSearch.IsError {
		t.Fatalf("mcp commerce.search_catalog failed: %+v err=%v", mcpSearch, err)
	}
	mcpStats, err := mcpCli.CallTool(ctx, "commerce.stats", map[string]any{})
	if err != nil || mcpStats.IsError {
		t.Fatalf("mcp commerce.stats failed: %+v err=%v", mcpStats, err)
	}
	mcpArch, err := mcpCli.CallTool(ctx, "commerce.archive_settled", map[string]any{})
	if err != nil || mcpArch.IsError {
		t.Fatalf("mcp commerce.archive_settled failed: %+v err=%v", mcpArch, err)
	}
	resContents, err := mcpCli.ReadResource(ctx, "rawcommerce://orders/ORD-1001")
	if err != nil || len(resContents) == 0 || !strings.Contains(resContents[0].Text, "ORD-1001") {
		t.Fatalf("mcp ReadResource failed: %+v err=%v", resContents, err)
	}
}

func TestRawCommerceTypegenLSPDiagnosticsDefinitionAndCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Verify generated ESM contracts exist and export Routes + Operations
	jsContracts, err := os.ReadFile(filepath.Join(wd, "static", "rawcommerce-contracts.gen.js"))
	if err != nil {
		t.Fatalf("read rawcommerce-contracts.gen.js: %v", err)
	}
	if !strings.Contains(string(jsContracts), `"orders.checkout"`) || !strings.Contains(string(jsContracts), `"ledger.archive_settled"`) {
		t.Fatalf("unexpected rawcommerce-contracts.gen.js contents:\n%s", string(jsContracts))
	}

	// 2. Verify primitives/lsp reports 0 diagnostics on storefront.rawgo.html, login.rawgo.html, and .env.example,
	//    and resolves Go-to-Definition on `route "orders.checkout"` directly to http.go!
	srv := lsp.NewServer()
	cli, stopLSP := lsp.ConnectPipe(ctx, srv)
	defer func() { _ = stopLSP() }()

	rootURI := lsp.PathToURI(wd)
	if _, err := cli.Initialize(ctx, lsp.InitializeParams{RootURI: rootURI}); err != nil {
		t.Fatalf("lsp Initialize: %v", err)
	}
	_ = cli.Initialized(ctx)

	for _, tplName := range []string{"storefront.rawgo.html", "login.rawgo.html"} {
		tplPath := filepath.Join(wd, "resources", "views", tplName)
		tplBytes, err := os.ReadFile(tplPath)
		if err != nil {
			t.Fatalf("read %s: %v", tplName, err)
		}
		tplURI := lsp.PathToURI(tplPath)
		if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
			URI:        tplURI,
			LanguageID: "rawgo-html",
			Version:    1,
			Text:       string(tplBytes),
		}); err != nil {
			t.Fatalf("DidOpen %s: %v", tplName, err)
		}
		diag, err := cli.PullDiagnostics(ctx, tplURI)
		if err != nil || len(diag.Items) != 0 {
			t.Fatalf("expected 0 LSP diagnostics on %s, got items=%+v err=%v", tplName, diag.Items, err)
		}
		if tplName == "storefront.rawgo.html" {
			needle := `route "orders.checkout"`
			idx := strings.Index(string(tplBytes), needle)
			if idx < 0 {
				t.Fatalf("missing %q in storefront.rawgo.html", needle)
			}
			pos := lsp.ByteOffsetToPosition(string(tplBytes), idx+len(`route "`)+3)
			defs, err := cli.Definition(ctx, tplURI, pos)
			if err != nil || len(defs) == 0 || !strings.HasSuffix(string(defs[0].URI), "/http.go") {
				t.Fatalf("expected Go-to-Definition on orders.checkout to jump to http.go, got defs=%+v err=%v", defs, err)
			}
		}
	}

	envPath := filepath.Join(wd, ".env.example")
	envBytes, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read .env.example: %v", err)
	}
	envURI := lsp.PathToURI(envPath)
	_ = cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        envURI,
		LanguageID: "dotenv",
		Version:    1,
		Text:       string(envBytes),
	})
	envDiag, err := cli.PullDiagnostics(ctx, envURI)
	if err != nil || len(envDiag.Items) != 0 {
		t.Fatalf("expected 0 LSP diagnostics on .env.example, got items=%+v err=%v", envDiag.Items, err)
	}
	_ = cli.Shutdown(ctx)
	_ = cli.Exit(ctx)

	// 3. Verify CLI subcommands: selfcheck --json, checkout, archive-settled, and stats -json
	var out, errBuf bytes.Buffer
	if code := runCLI([]string{"selfcheck", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("CLI selfcheck --json exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"status": "PASS"`) || !strings.Contains(out.String(), `"active_primitives": 72`) {
		t.Fatalf("unexpected CLI selfcheck output: %s", out.String())
	}

	cliDataDir := t.TempDir()
	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{
		"checkout",
		"-data-dir", cliDataDir,
		"-sku", "SKU-HSM-01",
		"-qty", "1",
		"-currency", "EUR",
	}, &out, &errBuf); code != 0 {
		t.Fatalf("CLI checkout exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"ORD-1002"`) {
		t.Fatalf("expected CLI checkout to create ORD-1002, got: %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"archive-settled", "-data-dir", cliDataDir}, &out, &errBuf); code != 0 {
		t.Fatalf("CLI archive-settled exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"reconciled_count": 2`) {
		t.Fatalf("expected CLI archive-settled reconciled_count=2, got: %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"stats", "-data-dir", cliDataDir, "-json"}, &out, &errBuf); code != 0 {
		t.Fatalf("CLI stats -json exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"paid_orders": 2`) || !strings.Contains(out.String(), `"active_primitives": 72`) {
		t.Fatalf("unexpected CLI stats output: %s", out.String())
	}
}
