package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
)

func (c *CommerceApp) registerHTTPRoutes() error {
	rt := c.Core.Router
	requireAuth := security.RequireAuthMiddleware("/login")
	requireProductCreate := c.Core.Gate.RequirePermissionMiddleware("product.create")
	requireOrderManage := c.Core.Gate.RequirePermissionMiddleware("order.manage")
	requireLedgerArchive := c.Core.Gate.RequirePermissionMiddleware("ledger.archive_settled")
	requireFlagToggle := c.Core.Gate.RequirePermissionMiddleware("flag.toggle")

	staticSub, err := fs.Sub(EmbeddedAssets, "static")
	if err != nil {
		return err
	}
	rt.Mount("/static", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, "/static/")
		rel = strings.TrimPrefix(path.Clean("/"+rel), "/")
		if rel == "" || strings.Contains(rel, "..") {
			http.NotFound(w, r)
			return
		}
		raw, rerr := fs.ReadFile(staticSub, rel)
		if rerr != nil {
			http.NotFound(w, r)
			return
		}
		ct := mime.TypeByExtension(path.Ext(rel))
		switch path.Ext(rel) {
		case ".js", ".mjs":
			ct = "text/javascript; charset=utf-8"
		case ".css":
			ct = "text/css; charset=utf-8"
		}
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(raw)
		}
	}))

	// Authentication routes
	rt.Get("/login", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := security.PrincipalFromContext(r.Context()); ok {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		c.renderLoginPage(w, r, http.StatusOK, "", "")
	}).Name("auth.login.page")

	rt.Post("/login", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		in := LoginInput{
			Email:    strings.TrimSpace(r.FormValue("email")),
			Password: r.FormValue("password"),
		}
		if res, verr := c.Core.Validator.ValidateContext(r.Context(), in); verr != nil || !res.Valid() {
			c.renderLoginPage(w, r, http.StatusUnprocessableEntity, in.Email, "Enter a valid storefront email and password (minimum 8 characters).")
			return
		}
		principal, authErr := c.authenticateCredentials(r.Context(), in.Email, in.Password)
		if authErr != nil {
			c.renderLoginPage(w, r, http.StatusUnauthorized, in.Email, "Invalid email or password. Use one of the seeded demo accounts below.")
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Regenerate(r.Context())
			sess.SetUserID(principal.Email)
			sess.Set("flash", "Signed in as "+principal.Username)
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}).Name("auth.login.submit")

	rt.Post("/logout", func(w http.ResponseWriter, r *http.Request) {
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Destroy(r.Context())
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}, requireAuth).Name("auth.logout")

	// Main server-rendered Storefront & Merchant Ledger Console
	rt.Get("/", func(w http.ResponseWriter, r *http.Request) {
		c.renderStorefrontPage(w, r, http.StatusOK, "")
	}, requireAuth).Name("commerce.storefront")

	// Admin catalog SKU creation
	rt.Post("/products", func(w http.ResponseWriter, r *http.Request) {
		in, err := decodeMapOrForm(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, opErr := c.Core.ExecuteOperation(r.Context(), "product.create", in)
		if opErr != nil {
			if wantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderStorefrontPage(w, r, http.StatusUnprocessableEntity, opErr.Error())
			return
		}
		prod, _ := res.(ProductRecord)
		if wantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusCreated, prod)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", fmt.Sprintf("Added SKU %s (%s) and indexed into SQLite FTS5.", prod.SKU, prod.Title))
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}, requireAuth, requireProductCreate).Name("products.create")

	// Customer multi-currency checkout (SQLite stock guard trigger + feature rebate + payment capture + ledger trigger)
	rt.Post("/orders/checkout", func(w http.ResponseWriter, r *http.Request) {
		in, err := decodeMapOrForm(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if p, ok := security.PrincipalFromContext(r.Context()); ok && strings.TrimSpace(anyToString(in["buyer_email"])) == "" {
			in["buyer_email"] = p.Email
		}
		if strings.TrimSpace(anyToString(in["locale"])) == "" {
			in["locale"] = c.activeRequestLocale(r)
		}
		res, opErr := c.Core.ExecuteOperation(r.Context(), "order.checkout", in)
		if opErr != nil {
			status := http.StatusUnprocessableEntity
			if strings.Contains(opErr.Error(), "insufficient inventory stock") {
				status = http.StatusConflict
			}
			if wantsJSON(r) {
				_ = rawhttp.JSON(w, status, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderStorefrontPage(w, r, status, opErr.Error())
			return
		}
		ord, _ := res.(OrderRecord)
		if wantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusCreated, ord)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", fmt.Sprintf("Captured order %s (%s) — PDF 1.7 invoice ready.", ord.Code, ord.FormattedTotal))
		}
		http.Redirect(w, r, "/?tab=orders&locale="+ord.Locale, http.StatusSeeOther)
	}, requireAuth).Name("orders.checkout")

	// Admin order fulfillment
	rt.Post("/orders/{code}/fulfill", func(w http.ResponseWriter, r *http.Request) {
		code := r.PathValue("code")
		res, opErr := c.Core.ExecuteOperation(r.Context(), "order.fulfill", map[string]any{"code": code})
		if opErr != nil {
			if wantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderStorefrontPage(w, r, http.StatusUnprocessableEntity, opErr.Error())
			return
		}
		if wantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusOK, res)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", "Marked order "+strings.ToUpper(code)+" fulfilled.")
		}
		http.Redirect(w, r, "/?tab=orders", http.StatusSeeOther)
	}, requireAuth, requireOrderManage).Name("orders.fulfill")

	// Admin order refund
	rt.Post("/orders/{code}/refund", func(w http.ResponseWriter, r *http.Request) {
		code := r.PathValue("code")
		in, _ := decodeMapOrForm(r)
		in["code"] = code
		res, opErr := c.Core.ExecuteOperation(r.Context(), "order.refund", in)
		if opErr != nil {
			if wantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderStorefrontPage(w, r, http.StatusUnprocessableEntity, opErr.Error())
			return
		}
		if wantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusOK, res)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", "Refunded order "+strings.ToUpper(code)+" and recorded ledger audit entry.")
		}
		http.Redirect(w, r, "/?tab=orders", http.StatusSeeOther)
	}, requireAuth, requireOrderManage).Name("orders.refund")

	// Localized ISO 32000-1 PDF 1.7 invoice download
	rt.Get("/orders/{code}/invoice.pdf", func(w http.ResponseWriter, r *http.Request) {
		code := r.PathValue("code")
		ord, err := c.getOrderByCode(r.Context(), code)
		if err != nil {
			http.Error(w, "Order not found", http.StatusNotFound)
			return
		}
		locale := strings.TrimSpace(r.URL.Query().Get("locale"))
		if locale == "" {
			locale = ord.Locale
		}
		locale = c.normalizeLocale(locale)

		var prodTitle string
		_ = c.Data.SQLiteDB.QueryRowContext(r.Context(), `SELECT title FROM products WHERE sku = ?`, ord.SKU).Scan(&prodTitle)
		if prodTitle == "" {
			prodTitle = ord.SKU
		}
		lines := []commercepack.InvoiceLine{{
			Description: fmt.Sprintf("%s (%s)", prodTitle, ord.SKU),
			Quantity:    ord.Qty,
			UnitMinor:   ord.UnitMinor,
		}}
		if ord.DiscountMinor > 0 {
			lines = append(lines, commercepack.InvoiceLine{
				Description: "VIP Instant Rebate (10%)",
				Quantity:    1,
				UnitMinor:   -ord.DiscountMinor,
			})
		}

		pdfRes, err := c.Commerce.RenderInvoicePDF(ord.Code, locale, ord.Currency, lines)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="invoice-%s.pdf"`, ord.Code))
		w.Header().Set("Content-Length", strconv.Itoa(len(pdfRes.Bytes)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pdfRes.Bytes)
	}, requireAuth).Name("orders.invoice.pdf")

	// Admin ATTACH DATABASE settlement archive export & cross-DB reconciliation
	rt.Post("/ledger/archive", func(w http.ResponseWriter, r *http.Request) {
		res, opErr := c.Core.ExecuteOperation(r.Context(), "ledger.archive_settled", nil)
		if opErr != nil {
			if wantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderStorefrontPage(w, r, http.StatusInternalServerError, opErr.Error())
			return
		}
		sum, _ := res.(SettlementArchiveSummary)
		if wantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusOK, sum)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", fmt.Sprintf("Settlement archive verified: %d paid orders exported, %d reconciled via ATTACH DATABASE JOIN.", sum.ArchivedCount, sum.ReconciledCount))
		}
		http.Redirect(w, r, "/?tab=ledger", http.StatusSeeOther)
	}, requireAuth, requireLedgerArchive).Name("ledger.archive")

	// Admin progressive feature flag toggle
	rt.Post("/flags/toggle", func(w http.ResponseWriter, r *http.Request) {
		in, err := decodeMapOrForm(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(anyToString(in["key"])) == "" {
			in["key"] = FlagVIPInstantRebate
		}
		res, opErr := c.Core.ExecuteOperation(r.Context(), "flag.toggle", in)
		if opErr != nil {
			if wantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderStorefrontPage(w, r, http.StatusUnprocessableEntity, opErr.Error())
			return
		}
		if wantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusOK, res)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", "Updated feature rollout flag "+anyToString(in["key"])+".")
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}, requireAuth, requireFlagToggle).Name("flags.toggle")

	// HMAC-SHA256 signed payment webhook (also dispatched pre-CSRF in CommerceApp.Handler)
	rt.Post("/webhooks/payment", c.handlePaymentWebhook).Name("webhooks.payment")

	// JSON APIs
	rt.Get("/api/catalog/search", func(w http.ResponseWriter, r *http.Request) {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		locale := c.activeRequestLocale(r)
		limit := 20
		if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
			if n, err := strconv.Atoi(rawLim); err == nil && n > 0 && n <= 100 {
				limit = n
			}
		}
		res, err := c.Core.ExecuteOperation(r.Context(), "catalog.search", map[string]any{
			"query":  q,
			"locale": locale,
			"limit":  limit,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		hits, _ := res.([]CatalogSearchHit)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"query":  q,
			"locale": locale,
			"count":  len(hits),
			"hits":   hits,
		})
	}, requireAuth).Name("api.catalog.search")

	rt.Get("/api/orders", func(w http.ResponseWriter, r *http.Request) {
		orders, err := c.listOrders(r.Context(), c.activeRequestLocale(r))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"count":  len(orders),
			"orders": orders,
		})
	}, requireAuth).Name("api.orders.list")

	rt.Get("/api/ledger", func(w http.ResponseWriter, r *http.Request) {
		entries, err := c.listLedgerAudit(r.Context(), c.activeRequestLocale(r), 40)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"count":   len(entries),
			"entries": entries,
		})
	}, requireAuth).Name("api.ledger.list")

	rt.Get("/api/i18n/bundle", func(w http.ResponseWriter, r *http.Request) {
		loc := c.activeRequestLocale(r)
		raw, err := c.Commerce.I18n.MarshalBrowserBundleJSON(loc)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	}).Name("api.i18n.bundle")

	rt.Get("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		st, err := c.computeStats(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, st)
	}, requireAuth).Name("api.stats")

	// Server-Sent Events live order & ledger feed
	rt.Get("/events/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := unwrapFlusher(w)
		if !ok {
			http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)

		readyPayload, _ := json.Marshal(LiveCommerceEvent{
			Kind:      "stream.ready",
			Summary:   "Connected to RawCommerce SSE live order & ledger feed",
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		})
		_, _ = fmt.Fprintf(w, "event: commerce\ndata: %s\n\n", readyPayload)
		flusher.Flush()

		ch, unsub := c.hub.subscribe()
		defer unsub()

		heartbeat := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case <-heartbeat.C:
				_, _ = fmt.Fprintf(w, ": heartbeat\n\n")
				flusher.Flush()
			case ev := <-ch:
				raw, _ := json.Marshal(ev)
				_, _ = fmt.Fprintf(w, "event: commerce\ndata: %s\n\n", raw)
				flusher.Flush()
			}
		}
	}, requireAuth).Name("events.stream")

	return nil
}

func (c *CommerceApp) handlePaymentWebhook(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": "unable to read webhook payload"})
		return
	}
	res, err := c.Commerce.Payments.ProcessWebhook(r.Context(), commercepack.DefaultMerchantID, rawBody, r.Header)
	if err != nil {
		code := http.StatusUnprocessableEntity
		if errors.Is(err, payment.ErrWebhookVerificationFailed) {
			code = http.StatusUnauthorized
		} else if errors.Is(err, payment.ErrNotFound) {
			code = http.StatusNotFound
		}
		_ = rawhttp.JSON(w, code, map[string]any{"error": err.Error()})
		return
	}

	if !res.Duplicate && !res.OutOfOrderIgnored && res.PaymentID != "" {
		if ord, oerr := c.getOrderByPaymentID(r.Context(), res.PaymentID); oerr == nil && ord != nil {
			switch res.ResultingStatus {
			case payment.StatusRefunded, payment.StatusPartiallyRefunded:
				_, _ = c.transitionOrderStatus(r.Context(), ord.Code, "refunded", fmt.Sprintf("Webhook %s marked %s refunded", res.EventID, ord.Code))
			case payment.StatusDisputed:
				_, _ = c.transitionOrderStatus(r.Context(), ord.Code, "disputed", fmt.Sprintf("Webhook %s opened dispute on %s", res.EventID, ord.Code))
			}
		}
	}

	_ = rawhttp.JSON(w, http.StatusOK, res)
}

func (c *CommerceApp) activeRequestLocale(r *http.Request) string {
	if qLoc := strings.TrimSpace(r.URL.Query().Get("locale")); qLoc != "" {
		return c.normalizeLocale(qLoc)
	}
	if p, ok := security.PrincipalFromContext(r.Context()); ok && p != nil {
		if uLoc := strings.TrimSpace(p.Attributes["locale"]); uLoc != "" {
			return c.normalizeLocale(uLoc)
		}
	}
	return c.normalizeLocale("")
}

func (c *CommerceApp) renderLoginPage(w http.ResponseWriter, r *http.Request, status int, emailPrefill, errBanner string) {
	data := map[string]any{
		"Title":             c.Core.Config.String("APP_NAME", "RawCommerce"),
		"CSRFToken":         security.MaskedCSRFTokenFromContext(r.Context()),
		"EmailPrefill":      emailPrefill,
		"ErrorBanner":       errBanner,
		"DemoMerchantEmail": DemoMerchantEmail,
		"DemoMerchantPass":  DemoMerchantPass,
		"DemoBuyerEmail":    DemoBuyerEmail,
		"DemoBuyerPass":     DemoBuyerPass,
	}
	if err := c.Core.Views.Render(w, r, status, "login", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (c *CommerceApp) renderStorefrontPage(w http.ResponseWriter, r *http.Request, status int, errBanner string) {
	ctx := r.Context()
	p, _ := security.PrincipalFromContext(ctx)

	flash := ""
	if sess := session.FromContext(ctx); sess != nil {
		flash = sess.Pull("flash")
	}

	locale := c.activeRequestLocale(r)
	searchQuery := strings.TrimSpace(r.URL.Query().Get("q"))
	activeTab := strings.TrimSpace(r.URL.Query().Get("tab"))
	switch activeTab {
	case "orders", "ledger":
	default:
		activeTab = "catalog"
	}

	var catalogHits []CatalogSearchHit
	if rawHits, err := c.Core.ExecuteOperation(ctx, "catalog.search", map[string]any{
		"query":  searchQuery,
		"locale": locale,
		"limit":  20,
	}); err == nil {
		catalogHits, _ = rawHits.([]CatalogSearchHit)
	}

	products, _ := c.listProducts(ctx, locale)
	orders, _ := c.listOrders(ctx, locale)
	ledgerEntries, _ := c.listLedgerAudit(ctx, locale, 25)
	stats, _ := c.computeStats(ctx)

	userEmail := DemoBuyerEmail
	userName := ""
	userRoles := ""
	if p != nil {
		userEmail = p.Email
		userName = p.Username
		userRoles = strings.Join(p.Roles, ", ")
	}

	canManageCatalog := c.Core.Gate.Allows(ctx, p, "product.create", nil)
	canManageOrders := c.Core.Gate.Allows(ctx, p, "order.manage", nil)
	canArchiveLedger := c.Core.Gate.Allows(ctx, p, "ledger.archive_settled", nil)
	canToggleFlags := c.Core.Gate.Allows(ctx, p, "flag.toggle", nil)
	rebateActive := c.isVIPRebateEnabled(userEmail)

	rebateBadgeKey := "rebate.inactive"
	if rebateActive {
		rebateBadgeKey = "rebate.active"
	}

	data := map[string]any{
		"Title":            c.Core.Config.String("APP_NAME", "RawCommerce"),
		"StoreTitle":       c.translate(locale, "store.title", "Sovereign Multi-Currency Commerce & Ledger"),
		"StoreSubtitle":    c.translate(locale, "store.subtitle", "SQLite v0.3.0 FTS5 Search, Triggers, PDF 1.7 Invoices & Settlement Archives"),
		"CheckoutCTA":      c.translate(locale, "store.checkout", "Instant Checkout"),
		"SearchLabel":      c.translate(locale, "store.search", "Search Catalog (FTS5 Porter + BM25)"),
		"ArchiveCTA":       c.translate(locale, "ledger.archive", "Export Paid Orders to Settlement Archive"),
		"RebateLabel":      c.translate(locale, rebateBadgeKey, "VIP 10% Instant Rebate"),
		"Locale":           locale,
		"IsLocaleEN":       locale == "en-US",
		"IsLocaleFR":       locale == "fr-FR",
		"IsLocaleES":       locale == "es-ES",
		"CSRFToken":        security.MaskedCSRFTokenFromContext(ctx),
		"FlashMessage":     flash,
		"ErrorBanner":      errBanner,
		"UserEmail":        userEmail,
		"UserName":         userName,
		"UserRoles":        userRoles,
		"CanManageCatalog": canManageCatalog,
		"CanManageOrders":  canManageOrders,
		"CanArchiveLedger": canArchiveLedger,
		"CanToggleFlags":   canToggleFlags,
		"RebateActive":     rebateActive,
		"NextRebateState":  !rebateActive,
		"FlagKey":          FlagVIPInstantRebate,
		"ActiveTab":        activeTab,
		"TabCatalog":       activeTab == "catalog",
		"TabOrders":        activeTab == "orders",
		"TabLedger":        activeTab == "ledger",
		"SearchQuery":      searchQuery,
		"HasSearch":        searchQuery != "",
		"CatalogHits":      catalogHits,
		"Products":         products,
		"Orders":           orders,
		"LedgerEntries":    ledgerEntries,
		"Stats":            stats,
		"MCPEndpoint":      "/_mcp",
		"OTLPEndpoint":     "/_packs/observability/traces/otlp",
	}
	if err := c.Core.Views.Render(w, r, status, "storefront", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func decodeMapOrForm(r *http.Request) (map[string]any, error) {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var payload map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&payload); err != nil {
			return nil, err
		}
		if payload == nil {
			payload = map[string]any{}
		}
		return payload, nil
	}
	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(r.Form))
	for k, vals := range r.Form {
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out, nil
}

func wantsJSON(r *http.Request) bool {
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "application/json") || strings.TrimSpace(r.Header.Get("X-Requested-With")) != ""
}

func unwrapFlusher(w http.ResponseWriter) (http.Flusher, bool) {
	cur := w
	for cur != nil {
		if f, ok := cur.(http.Flusher); ok {
			return f, true
		}
		u, ok := cur.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		cur = u.Unwrap()
	}
	return nil, false
}
