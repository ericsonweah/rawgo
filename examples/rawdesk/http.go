package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
)

func (d *DeskApp) registerHTTPRoutes() error {
	rt := d.Core.Router
	requireAuth := security.RequireAuthMiddleware("/login")
	requireResolve := d.Core.Gate.RequirePermissionMiddleware("ticket.resolve")
	requireKBCreate := d.Core.Gate.RequirePermissionMiddleware("kb.create")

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
		d.renderLoginPage(w, r, http.StatusOK, "", "")
	}).Name("auth.login.page")

	rt.Post("/login", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		in := LoginInput{
			Email:    strings.TrimSpace(r.FormValue("email")),
			Password: r.FormValue("password"),
		}
		if res, verr := d.Core.Validator.ValidateContext(r.Context(), in); verr != nil || !res.Valid() {
			d.renderLoginPage(w, r, http.StatusUnprocessableEntity, in.Email, "Enter a valid workspace email and password (minimum 8 characters).")
			return
		}
		principal, authErr := d.authenticateCredentials(r.Context(), in.Email, in.Password)
		if authErr != nil {
			d.renderLoginPage(w, r, http.StatusUnauthorized, in.Email, "Invalid email or password. Try one of the seeded demo accounts below.")
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Regenerate(r.Context())
			sess.SetUserID(principal.Email)
			sess.Set("flash", "Signed in as "+principal.Username)
		}
		d.recordAudit(r.Context(), principal.Email, "auth.login", principal.Email, "Interactive session established")
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}).Name("auth.login.submit")

	rt.Post("/logout", func(w http.ResponseWriter, r *http.Request) {
		if p, ok := security.PrincipalFromContext(r.Context()); ok {
			d.recordAudit(r.Context(), p.Email, "auth.logout", p.Email, "Interactive session ended")
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Destroy(r.Context())
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}, requireAuth).Name("auth.logout")

	// Main server-rendered workspace
	rt.Get("/", func(w http.ResponseWriter, r *http.Request) {
		d.renderWorkspacePage(w, r, http.StatusOK, "")
	}, requireAuth).Name("desk.workspace")

	// HTML + Progressive-enhancement form endpoints
	rt.Post("/tickets", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		p, _ := security.PrincipalFromContext(r.Context())
		reporter := DemoRequesterEmail
		if p != nil {
			reporter = p.Email
		}
		res, opErr := d.Core.ExecuteOperation(r.Context(), "ticket.create", map[string]any{
			"title":          r.FormValue("title"),
			"severity":       r.FormValue("severity"),
			"component":      r.FormValue("component"),
			"description":    r.FormValue("description"),
			"reporter_email": reporter,
		})
		if opErr != nil {
			if wantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": opErr.Error()})
				return
			}
			d.renderWorkspacePage(w, r, http.StatusUnprocessableEntity, opErr.Error())
			return
		}
		rec, _ := res.(TicketRecord)
		if wantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusCreated, rec)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", "Created "+rec.Code+" and queued async AI hybrid-RAG triage.")
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}, requireAuth).Name("tickets.create")

	rt.Post("/tickets/{code}/triage", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		if err := d.Core.Gate.Authorize(r.Context(), p, "ticket.triage", nil); err != nil {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		code := r.PathValue("code")
		res, opErr := d.Core.ExecuteOperation(r.Context(), "ticket.ai_triage", map[string]any{
			"code":  code,
			"actor": p.Email,
		})
		if opErr != nil {
			http.Error(w, opErr.Error(), http.StatusBadRequest)
			return
		}
		if wantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusOK, res)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", "Re-ran AI hybrid-RAG triage for "+strings.ToUpper(code)+".")
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}, requireAuth).Name("tickets.triage")

	rt.Post("/tickets/{code}/resolve", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		code := r.PathValue("code")
		res, opErr := d.Core.ExecuteOperation(r.Context(), "ticket.resolve", map[string]any{
			"code":  code,
			"actor": p.Email,
		})
		if opErr != nil {
			http.Error(w, opErr.Error(), http.StatusBadRequest)
			return
		}
		if wantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusOK, res)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", "Marked "+strings.ToUpper(code)+" resolved.")
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}, requireAuth, requireResolve).Name("tickets.resolve")

	rt.Post("/kb", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		p, _ := security.PrincipalFromContext(r.Context())
		res, opErr := d.Core.ExecuteOperation(r.Context(), "kb.create", map[string]any{
			"code":     r.FormValue("code"),
			"title":    r.FormValue("title"),
			"category": r.FormValue("category"),
			"tags":     r.FormValue("tags"),
			"summary":  r.FormValue("summary"),
			"body":     r.FormValue("body"),
			"actor":    p.Email,
		})
		if opErr != nil {
			if wantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": opErr.Error()})
				return
			}
			d.renderWorkspacePage(w, r, http.StatusUnprocessableEntity, opErr.Error())
			return
		}
		art, _ := res.(ArticleRecord)
		if wantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusCreated, art)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", "Published runbook "+art.Code+" to SQLite, BM25F, and HNSW vector index.")
		}
		http.Redirect(w, r, "/?tab=kb", http.StatusSeeOther)
	}, requireAuth, requireKBCreate).Name("kb.create")

	// JSON APIs (served identically over HTTP/1.1 TCP and TLS 1.3 HTTP/3 UDP!)
	rt.Get("/api/tickets", func(w http.ResponseWriter, r *http.Request) {
		status := r.URL.Query().Get("status")
		tickets, err := d.listTickets(r.Context(), status)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"proto":   r.Proto,
			"count":   len(tickets),
			"tickets": tickets,
		})
	}, requireAuth).Name("api.tickets.list")

	rt.Get("/api/kb/search", func(w http.ResponseWriter, r *http.Request) {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		cat := strings.TrimSpace(r.URL.Query().Get("category"))
		if len(q) < 2 {
			articles, err := d.listArticles(r.Context())
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"query": q, "articles": articles})
			return
		}
		res, err := d.Core.ExecuteOperation(r.Context(), "kb.hybrid_search", map[string]any{
			"query":    q,
			"category": cat,
			"limit":    6,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"query": q,
			"hits":  res,
		})
	}, requireAuth).Name("api.kb.search")

	rt.Get("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		st, err := d.computeStats(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, st)
	}).Name("api.desk.stats")

	// Live Server-Sent Events stream for real-time background queue triage updates
	rt.Get("/events/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := unwrapFlusher(w)
		if !ok {
			http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: connected\ndata: {\"status\":\"ready\"}\n\n")
		flusher.Flush()

		ch, unsub := d.hub.subscribe()
		defer unsub()

		keepAlive := time.NewTicker(15 * time.Second)
		defer keepAlive.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case <-keepAlive.C:
				_, _ = fmt.Fprintf(w, ": ping\n\n")
				flusher.Flush()
			case ev := <-ch:
				raw, _ := json.Marshal(ev)
				_, _ = fmt.Fprintf(w, "event: desk\ndata: %s\n\n", string(raw))
				flusher.Flush()
			}
		}
	}, requireAuth).Name("events.stream")

	// HTTP/3 Extended CONNECT WebTransport live datagram endpoint
	rt.Handle(http.MethodConnect, "/wt/live", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, uerr := quic.UpgradeWebTransport(w, r)
		if uerr != nil {
			return
		}
		defer sess.Close()
		msg, rerr := sess.ReceiveDatagram(r.Context())
		if rerr != nil {
			return
		}
		st, _ := d.computeStats(r.Context())
		reply := fmt.Sprintf("rawdesk-wt:%s:open=%d:triaged=%d", string(msg), st.OpenTickets, st.TriagedTickets)
		_ = sess.SendDatagram([]byte(reply))
	}))

	return nil
}

func (d *DeskApp) renderLoginPage(w http.ResponseWriter, r *http.Request, status int, emailPrefill, errBanner string) {
	data := map[string]any{
		"Title":              d.Core.Config.String("APP_NAME", "RawDesk"),
		"CSRFToken":          security.MaskedCSRFTokenFromContext(r.Context()),
		"EmailPrefill":       emailPrefill,
		"ErrorBanner":        errBanner,
		"DemoAdminEmail":     DemoAdminEmail,
		"DemoAdminPass":      DemoAdminPass,
		"DemoRequesterEmail": DemoRequesterEmail,
		"DemoRequesterPass":  DemoRequesterPass,
	}
	if err := d.Core.Views.Render(w, r, status, "login", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (d *DeskApp) renderWorkspacePage(w http.ResponseWriter, r *http.Request, status int, errBanner string) {
	ctx := r.Context()
	p, _ := security.PrincipalFromContext(ctx)

	flash := ""
	if sess := session.FromContext(ctx); sess != nil {
		flash = sess.Pull("flash")
	}

	searchQuery := strings.TrimSpace(r.URL.Query().Get("q"))
	activeTab := strings.TrimSpace(r.URL.Query().Get("tab"))
	switch activeTab {
	case "kb", "audit":
	default:
		activeTab = "issues"
	}
	if searchQuery != "" && r.URL.Query().Get("tab") == "" {
		activeTab = "kb"
	}

	tickets, _ := d.listTickets(ctx, "")
	articles, _ := d.listArticles(ctx)
	audits, _ := d.listRecentAuditEvents(ctx, 12)
	stats, _ := d.computeStats(ctx)

	var searchHits []HybridKBHit
	if len(searchQuery) >= 2 {
		if rawHits, err := d.Core.ExecuteOperation(ctx, "kb.hybrid_search", map[string]any{
			"query": searchQuery,
			"limit": 6,
		}); err == nil {
			searchHits, _ = rawHits.([]HybridKBHit)
		}
	}

	canResolve := d.Core.Gate.Allows(ctx, p, "ticket.resolve", nil)
	canCreateKB := d.Core.Gate.Allows(ctx, p, "kb.create", nil)

	userEmail := ""
	userName := ""
	userRoles := ""
	if p != nil {
		userEmail = p.Email
		userName = p.Username
		userRoles = strings.Join(p.Roles, ", ")
	}

	data := map[string]any{
		"Title":         d.Core.Config.String("APP_NAME", "RawDesk"),
		"CSRFToken":     security.MaskedCSRFTokenFromContext(ctx),
		"FlashMessage":  flash,
		"ErrorBanner":   errBanner,
		"UserEmail":     userEmail,
		"UserName":      userName,
		"UserRoles":     userRoles,
		"CanResolve":    canResolve,
		"CanCreateKB":   canCreateKB,
		"ActiveTab":     activeTab,
		"TabIssues":     activeTab == "issues",
		"TabKB":         activeTab == "kb",
		"TabAudit":      activeTab == "audit",
		"SearchQuery":   searchQuery,
		"HasSearch":     len(searchQuery) >= 2,
		"SearchHits":    searchHits,
		"Tickets":       tickets,
		"Articles":      articles,
		"AuditEvents":   audits,
		"Stats":         stats,
		"MCPEndpoint":   "/_mcp",
		"RPCEndpoint":   "/_rpc",
		"HTTP3Endpoint": stats.HTTP3Addr,
	}
	if err := d.Core.Views.Render(w, r, status, "workspace", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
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
