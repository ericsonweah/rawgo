package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
)

func (c *CloudApp) registerHTTPRoutes() error {
	rt := c.Core.Router

	requireAuth := security.RequireAuthMiddleware("/login")
	requireSecretCreate := c.Core.Gate.RequirePermissionMiddleware("secret.create")
	requireSecretRotate := c.Core.Gate.RequirePermissionMiddleware("secret.rotate")
	requireSecretDecrypt := c.Core.Gate.RequirePermissionMiddleware("secret.decrypt")
	requireRolloutStart := c.Core.Gate.RequirePermissionMiddleware("rollout.start")
	requireRolloutAdvance := c.Core.Gate.RequirePermissionMiddleware("rollout.advance")
	requireRolloutRollback := c.Core.Gate.RequirePermissionMiddleware("rollout.rollback")
	requireRunbookCreate := c.Core.Gate.RequirePermissionMiddleware("runbook.create")
	requireRunbookSearch := c.Core.Gate.RequirePermissionMiddleware("runbook.search")
	requireComplianceSnapshot := c.Core.Gate.RequirePermissionMiddleware("compliance.snapshot")
	requireCompliancePDF := c.Core.Gate.RequirePermissionMiddleware("compliance.pdf")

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
			c.renderLoginPage(w, r, http.StatusUnprocessableEntity, in.Email, "Enter a valid sovereign operator email and password (minimum 8 characters).")
			return
		}
		principal, authErr := c.authenticateCredentials(r.Context(), in.Email, in.Password)
		if authErr != nil {
			c.renderLoginPage(w, r, http.StatusUnauthorized, in.Email, "Invalid email or password. Select one of the seeded Zero-Trust accounts below.")
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Regenerate(r.Context())
			sess.SetUserID(principal.Email)
			sess.Set("flash", "Authenticated as "+principal.Username)
		}
		_ = c.appendComplianceEvent(r.Context(), principal.Email, "AUTH_LOGIN", principal.Email, "Established authenticated Zero-Trust session")
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}).Name("auth.login.submit")

	rt.Post("/logout", func(w http.ResponseWriter, r *http.Request) {
		if p, ok := security.PrincipalFromContext(r.Context()); ok {
			_ = c.appendComplianceEvent(r.Context(), p.Email, "AUTH_LOGOUT", p.Email, "Terminated Zero-Trust session")
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Destroy(r.Context())
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}, requireAuth).Name("auth.logout")

	// Main server-rendered Sovereign Control Plane Console
	rt.Get("/", func(w http.ResponseWriter, r *http.Request) {
		c.renderConsolePage(w, r, http.StatusOK, "")
	}, requireAuth).Name("cloud.console")

	// Vault KMS secret creation & envelope encryption (HTML form + JSON API)
	rt.Post("/secrets", func(w http.ResponseWriter, r *http.Request) {
		fields := parseFormOrJSON(r)
		p, _ := security.PrincipalFromContext(r.Context())
		actor := DemoSREEmail
		if p != nil {
			actor = p.Email
		}
		res, opErr := c.Core.ExecuteOperation(r.Context(), "secret.create", map[string]any{
			"name":      fields["name"],
			"plaintext": fields["plaintext"],
			"actor":     actor,
		})
		if opErr != nil {
			if cloudWantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderConsolePage(w, r, http.StatusUnprocessableEntity, opErr.Error())
			return
		}
		rec, _ := res.(ManagedSecretRecord)
		if cloudWantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusCreated, rec)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", fmt.Sprintf("Encrypted secret %s under %s@v%d.", rec.Name, rec.KEKName, rec.KeyVersion))
		}
		http.Redirect(w, r, "/?tab=vault", http.StatusSeeOther)
	}, requireAuth, requireSecretCreate).Name("secrets.create")

	// Vault KMS KEK rotation & envelope re-wrap (triggers trg_secrets_rotation_audit in SQLite!)
	rt.Post("/secrets/{name}/rotate", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		actor := DemoSREEmail
		if p != nil {
			actor = p.Email
		}
		name := r.PathValue("name")
		res, opErr := c.Core.ExecuteOperation(r.Context(), "secret.rotate", map[string]any{
			"name":  name,
			"actor": actor,
		})
		if opErr != nil {
			if cloudWantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderConsolePage(w, r, http.StatusBadRequest, opErr.Error())
			return
		}
		rec, _ := res.(ManagedSecretRecord)
		if cloudWantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusOK, rec)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", fmt.Sprintf("Rotated %s to KEK v%d and appended immutable SQLite audit event.", rec.Name, rec.KeyVersion))
		}
		http.Redirect(w, r, "/?tab=vault", http.StatusSeeOther)
	}, requireAuth, requireSecretRotate).Name("secrets.rotate")

	rt.Get("/api/secrets", func(w http.ResponseWriter, r *http.Request) {
		secrets, lErr := c.listSecrets(r.Context())
		if lErr != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": lErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"proto":   r.Proto,
			"count":   len(secrets),
			"secrets": secrets,
		})
	}, requireAuth).Name("api.secrets.list")

	rt.Get("/api/secrets/{name}/decrypt", func(w http.ResponseWriter, r *http.Request) {
		res, opErr := c.Core.ExecuteOperation(r.Context(), "secret.decrypt", map[string]any{
			"name": r.PathValue("name"),
		})
		if opErr != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": opErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}, requireAuth, requireSecretDecrypt).Name("api.secrets.decrypt")

	// Progressive Canary & Blue-Green Rollout routes
	rt.Post("/rollouts", func(w http.ResponseWriter, r *http.Request) {
		fields := parseFormOrJSON(r)
		p, _ := security.PrincipalFromContext(r.Context())
		actor := DemoSREEmail
		if p != nil {
			actor = p.Email
		}
		res, opErr := c.Core.ExecuteOperation(r.Context(), "rollout.start", map[string]any{
			"service_name": fields["service_name"],
			"version_tag":  fields["version_tag"],
			"actor":        actor,
		})
		if opErr != nil {
			if cloudWantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderConsolePage(w, r, http.StatusUnprocessableEntity, opErr.Error())
			return
		}
		ro, _ := res.(ServiceRolloutRecord)
		if cloudWantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusCreated, ro)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", fmt.Sprintf("Started progressive canary rollout for %s (%s) at %d%%.", ro.ServiceName, ro.VersionTag, ro.CanaryWeight))
		}
		http.Redirect(w, r, "/?tab=rollouts", http.StatusSeeOther)
	}, requireAuth, requireRolloutStart).Name("rollouts.start")

	rt.Post("/rollouts/{service}/advance", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		actor := DemoSREEmail
		if p != nil {
			actor = p.Email
		}
		svc := r.PathValue("service")
		res, opErr := c.Core.ExecuteOperation(r.Context(), "rollout.advance", map[string]any{
			"service_name": svc,
			"actor":        actor,
		})
		if opErr != nil {
			if cloudWantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderConsolePage(w, r, http.StatusBadRequest, opErr.Error())
			return
		}
		ro, _ := res.(ServiceRolloutRecord)
		if cloudWantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusOK, ro)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", fmt.Sprintf("Advanced %s to %d%% (%s).", ro.ServiceName, ro.CanaryWeight, ro.Phase))
		}
		http.Redirect(w, r, "/?tab=rollouts", http.StatusSeeOther)
	}, requireAuth, requireRolloutAdvance).Name("rollouts.advance")

	rt.Post("/rollouts/{service}/rollback", func(w http.ResponseWriter, r *http.Request) {
		fields := parseFormOrJSON(r)
		p, _ := security.PrincipalFromContext(r.Context())
		actor := DemoSREEmail
		if p != nil {
			actor = p.Email
		}
		svc := r.PathValue("service")
		reason := fields["reason"]
		if strings.TrimSpace(reason) == "" {
			reason = "Operator SLO burn-rate emergency rollback"
		}
		res, opErr := c.Core.ExecuteOperation(r.Context(), "rollout.rollback", map[string]any{
			"service_name": svc,
			"reason":       reason,
			"actor":        actor,
		})
		if opErr != nil {
			if cloudWantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderConsolePage(w, r, http.StatusBadRequest, opErr.Error())
			return
		}
		ro, _ := res.(ServiceRolloutRecord)
		if cloudWantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusOK, ro)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", fmt.Sprintf("Rolled back %s to 100%% stable slot.", ro.ServiceName))
		}
		http.Redirect(w, r, "/?tab=rollouts", http.StatusSeeOther)
	}, requireAuth, requireRolloutRollback).Name("rollouts.rollback")

	// Incident Runbook authoring & FTS5 + HNSW hybrid search
	rt.Post("/runbooks", func(w http.ResponseWriter, r *http.Request) {
		fields := parseFormOrJSON(r)
		p, _ := security.PrincipalFromContext(r.Context())
		actor := DemoSREEmail
		if p != nil {
			actor = p.Email
		}
		res, opErr := c.Core.ExecuteOperation(r.Context(), "runbook.create", map[string]any{
			"code":        fields["code"],
			"title":       fields["title"],
			"severity":    fields["severity"],
			"summary":     fields["summary"],
			"remediation": fields["remediation"],
			"actor":       actor,
		})
		if opErr != nil {
			if cloudWantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderConsolePage(w, r, http.StatusUnprocessableEntity, opErr.Error())
			return
		}
		rb, _ := res.(RunbookRecord)
		if cloudWantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusCreated, rb)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", fmt.Sprintf("Published runbook %s to SQLite FTS5 & HNSW vector index.", rb.Code))
		}
		http.Redirect(w, r, "/?tab=runbooks", http.StatusSeeOther)
	}, requireAuth, requireRunbookCreate).Name("runbooks.create")

	rt.Get("/api/runbooks/search", func(w http.ResponseWriter, r *http.Request) {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		limit := 6
		if limStr := strings.TrimSpace(r.URL.Query().Get("limit")); limStr != "" {
			if parsed, pErr := strconv.Atoi(limStr); pErr == nil && parsed > 0 {
				limit = parsed
			}
		}
		if len(q) < 2 {
			list, lErr := c.listRunbooks(r.Context())
			if lErr != nil {
				_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": lErr.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"query": q, "runbooks": list})
			return
		}
		res, sErr := c.Core.ExecuteOperation(r.Context(), "runbook.search", map[string]any{
			"query": q,
			"limit": limit,
		})
		if sErr != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": sErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"query": q,
			"hits":  res,
		})
	}, requireAuth, requireRunbookSearch).Name("api.runbooks.search")

	// Cold Compliance Vault ATTACH DATABASE snapshot & downloadable SOC2 PDF 1.7 Attestation
	rt.Post("/compliance/snapshot", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		actor := DemoSREEmail
		if p != nil {
			actor = p.Email
		}
		res, opErr := c.Core.ExecuteOperation(r.Context(), "compliance.snapshot_cold", map[string]any{
			"actor": actor,
		})
		if opErr != nil {
			if cloudWantsJSON(r) {
				_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": opErr.Error()})
				return
			}
			c.renderConsolePage(w, r, http.StatusInternalServerError, opErr.Error())
			return
		}
		rep, _ := res.(ColdComplianceSnapshotReport)
		if cloudWantsJSON(r) {
			_ = rawhttp.JSON(w, http.StatusOK, rep)
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("flash", fmt.Sprintf("Archived %d immutable compliance events into cold_compliance.sqlite (parity=%v).", rep.ColdArchivedCount, rep.ParityVerified))
		}
		http.Redirect(w, r, "/?tab=compliance", http.StatusSeeOther)
	}, requireAuth, requireComplianceSnapshot).Name("compliance.snapshot")

	rt.Get("/compliance/attestation.pdf", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		actor := "anonymous"
		if p != nil {
			actor = p.Email
		}
		pdfRes, pErr := c.renderComplianceAttestationPDF(r.Context(), actor)
		if pErr != nil {
			http.Error(w, pErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `attachment; filename="rawcloud-zero-trust-attestation.pdf"`)
		w.Header().Set("X-Attestation-SHA256", pdfRes.SHA256)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pdfRes.Bytes)
	}, requireAuth, requireCompliancePDF).Name("compliance.attestation.pdf")

	// Live telemetry JSON API (served identically over TCP HTTP/1.1 and UDP TLS 1.3 HTTP/3!)
	rt.Get("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		st, sErr := c.computeStats(r.Context())
		if sErr != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": sErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, st)
	}).Name("api.cloud.stats")

	// Server-Sent Events live control-plane stream
	rt.Get("/events/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := cloudUnwrapFlusher(w)
		if !ok {
			http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: connected\ndata: {\"status\":\"ready\",\"primitives\":41}\n\n")
		flusher.Flush()

		ch, unsub := c.hub.subscribe()
		defer unsub()

		keepAlive := time.NewTicker(15 * time.Second)
		defer keepAlive.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case <-c.stopCh:
				return
			case <-keepAlive.C:
				_, _ = fmt.Fprintf(w, ": ping\n\n")
				flusher.Flush()
			case ev := <-ch:
				raw, _ := json.Marshal(ev)
				_, _ = fmt.Fprintf(w, "event: cloud\ndata: %s\n\n", string(raw))
				flusher.Flush()
			}
		}
	}, requireAuth).Name("events.stream")

	// HTTP/3 Extended CONNECT WebTransport live control-plane telemetry stream & datagrams (/wt/events)
	rt.Handle(http.MethodConnect, "/wt/events", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, uerr := quic.UpgradeWebTransport(w, r)
		if uerr != nil {
			return
		}
		defer sess.Close()

		wtCtx, wtCancel := context.WithCancel(r.Context())
		defer wtCancel()
		go func() {
			select {
			case <-c.stopCh:
				wtCancel()
				_ = sess.Close()
			case <-wtCtx.Done():
			}
		}()

		ch, unsub := c.hub.subscribe()
		defer unsub()

		// Open server-pushed bidirectional telemetry stream so stream consumers receive newline-delimited JSON immediately
		liveStream, sErr := sess.OpenStream()
		if sErr == nil {
			initFrame, _ := json.Marshal(LiveCloudEvent{
				Kind:      "wt.connected",
				Target:    "rawcloud",
				Phase:     "ready",
				Detail:    "TLS 1.3 HTTP/3 WebTransport telemetry active",
				Timestamp: time.Now().UTC().Format(time.RFC3339),
			})
			_, _ = liveStream.Write(append(initFrame, '\n'))
			defer func() { _ = liveStream.Close() }()
		}

		// Handle low-latency client datagram probes concurrently
		go func() {
			for {
				msg, rErr := sess.ReceiveDatagram(wtCtx)
				if rErr != nil {
					return
				}
				st, _ := c.computeStats(wtCtx)
				secretsCount := 0
				eventsCount := 0
				if st != nil {
					secretsCount = st.ManagedSecrets
					eventsCount = st.ComplianceEvents
				}
				reply := fmt.Sprintf("rawcloud-wt:%s:primitives=%d:secrets=%d:events=%d", string(msg), len(c.Core.ActivePrimitives()), secretsCount, eventsCount)
				_ = sess.SendDatagram([]byte(reply))
			}
		}()

		// Handle client-initiated bidirectional streams concurrently
		go func() {
			for {
				bidi, aErr := sess.AcceptStream(wtCtx)
				if aErr != nil {
					return
				}
				go func(st *quic.Stream) {
					defer func() { _ = st.Close() }()
					buf := make([]byte, 2048)
					n, _ := st.Read(buf)
					stats, _ := c.computeStats(wtCtx)
					payload, _ := json.Marshal(map[string]any{
						"ack":   strings.TrimSpace(string(buf[:n])),
						"stats": stats,
					})
					_, _ = st.Write(append(payload, '\n'))
				}(bidi)
			}
		}()

		// Push real-time LiveCloudEvent notifications over both WebTransport datagrams and the live stream!
		for {
			select {
			case <-wtCtx.Done():
				return
			case ev := <-ch:
				raw, _ := json.Marshal(ev)
				_ = sess.SendDatagram(raw)
				if liveStream != nil {
					_, _ = liveStream.Write(append(raw, '\n'))
				}
			}
		}
	}))

	return nil
}

func (c *CloudApp) renderLoginPage(w http.ResponseWriter, r *http.Request, status int, emailPrefill, errBanner string) {
	data := map[string]any{
		"Title":            c.Core.Config.String("APP_NAME", "RawCloud"),
		"CSRFToken":        security.MaskedCSRFTokenFromContext(r.Context()),
		"EmailPrefill":     emailPrefill,
		"ErrorBanner":      errBanner,
		"DemoSREEmail":     DemoSREEmail,
		"DemoSREPass":      DemoSREPass,
		"DemoAuditorEmail": DemoAuditorEmail,
		"DemoAuditorPass":  DemoAuditorPass,
	}
	if err := c.Core.Views.Render(w, r, status, "login", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (c *CloudApp) renderConsolePage(w http.ResponseWriter, r *http.Request, status int, errBanner string) {
	ctx := r.Context()
	p, _ := security.PrincipalFromContext(ctx)

	flash := ""
	if sess := session.FromContext(ctx); sess != nil {
		flash = sess.Pull("flash")
	}

	searchQuery := strings.TrimSpace(r.URL.Query().Get("q"))
	activeTab := strings.TrimSpace(r.URL.Query().Get("tab"))
	switch activeTab {
	case "vault", "rollouts", "runbooks", "compliance":
	default:
		activeTab = "vault"
	}
	if searchQuery != "" && r.URL.Query().Get("tab") == "" {
		activeTab = "runbooks"
	}

	secrets, _ := c.listSecrets(ctx)
	rollouts, _ := c.listRollouts(ctx)
	runbooks, _ := c.listRunbooks(ctx)
	events, _ := c.listComplianceEvents(ctx, 20)
	stats, _ := c.computeStats(ctx)

	var searchHits []HybridRunbookHit
	if len(searchQuery) >= 2 {
		if rawHits, err := c.Core.ExecuteOperation(ctx, "runbook.search", map[string]any{
			"query": searchQuery,
			"limit": 6,
		}); err == nil {
			searchHits, _ = rawHits.([]HybridRunbookHit)
		}
	}

	canManageSecrets := c.Core.Gate.Allows(ctx, p, "secret.rotate", nil)
	canManageRollouts := c.Core.Gate.Allows(ctx, p, "rollout.advance", nil)
	canCreateRunbook := c.Core.Gate.Allows(ctx, p, "runbook.create", nil)
	canSnapshotCold := c.Core.Gate.Allows(ctx, p, "compliance.snapshot", nil)

	userEmail := ""
	userName := ""
	userRoles := ""
	if p != nil {
		userEmail = p.Email
		userName = p.Username
		userRoles = strings.Join(p.Roles, ", ")
	}

	data := map[string]any{
		"Title":             c.Core.Config.String("APP_NAME", "RawCloud"),
		"CSRFToken":         security.MaskedCSRFTokenFromContext(ctx),
		"FlashMessage":      flash,
		"ErrorBanner":       errBanner,
		"UserEmail":         userEmail,
		"UserName":          userName,
		"UserRoles":         userRoles,
		"CanManageSecrets":  canManageSecrets,
		"CanManageRollouts": canManageRollouts,
		"CanCreateRunbook":  canCreateRunbook,
		"CanSnapshotCold":   canSnapshotCold,
		"ActiveTab":         activeTab,
		"TabVault":          activeTab == "vault",
		"TabRollouts":       activeTab == "rollouts",
		"TabRunbooks":       activeTab == "runbooks",
		"TabCompliance":     activeTab == "compliance",
		"SearchQuery":       searchQuery,
		"HasSearch":         len(searchQuery) >= 2,
		"SearchHits":        searchHits,
		"Secrets":           secrets,
		"Rollouts":          rollouts,
		"Runbooks":          runbooks,
		"ComplianceEvents":  events,
		"Stats":             stats,
		"MCPEndpoint":       "/_mcp",
		"RPCEndpoint":       "/_rpc",
		"OTLPEndpoint":      "/_packs/observability/traces/otlp",
		"HTTP3Endpoint":     stats.HTTP3Addr,
	}
	if err := c.Core.Views.Render(w, r, status, "console", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func parseFormOrJSON(r *http.Request) map[string]string {
	out := make(map[string]string)
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var raw map[string]any
		if json.NewDecoder(r.Body).Decode(&raw) == nil {
			for k, v := range raw {
				out[k] = fmt.Sprintf("%v", v)
			}
		}
		return out
	}
	_ = r.ParseForm()
	for k, vals := range r.Form {
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out
}

func cloudWantsJSON(r *http.Request) bool {
	accept := strings.ToLower(r.Header.Get("Accept"))
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	return strings.Contains(accept, "application/json") || strings.Contains(ct, "application/json") || strings.TrimSpace(r.Header.Get("X-Requested-With")) != ""
}

func cloudUnwrapFlusher(w http.ResponseWriter) (http.Flusher, bool) {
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
