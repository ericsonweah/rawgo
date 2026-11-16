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
	"github.com/ericsonweah/rawgo/primitives/pdf"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

var csrfInputRegex = regexp.MustCompile(`name="_csrf"\s+value="([^"]+)"`)

func newTestCloud(t *testing.T, enableHTTP3 bool) *CloudApp {
	t.Helper()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawCloud Test Control Plane")
	cfg.Set("APP_SECRET", "rawcloud-test-super-secret-value-2026")

	cloud, err := NewCloudApp(CloudOptions{
		Config:          cfg,
		DataDir:         t.TempDir(),
		EnableHTTP3:     enableHTTP3,
		EnableLocalACME: true,
	})
	if err != nil {
		t.Fatalf("NewCloudApp: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(func() {
		_ = cloud.Shutdown(context.Background())
		cancel()
	})
	if err := cloud.Start(ctx); err != nil {
		t.Fatalf("cloud.Start: %v", err)
	}
	return cloud
}

func newTestBrowser(t *testing.T, followRedirects bool) *http.Client {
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

func mustExtractCSRF(t *testing.T, htmlBody string) string {
	t.Helper()
	m := csrfInputRegex.FindStringSubmatch(htmlBody)
	if len(m) < 2 || m[1] == "" {
		t.Fatalf("missing _csrf hidden input in HTML:\n%s", htmlBody)
	}
	return m[1]
}

func loginConsoleSession(t *testing.T, baseURL string, cli *http.Client, email, password string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, baseURL+RouteAuthLoginPage(), nil)
	req.Header.Set("Accept", "text/html")
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatalf("GET /login: %v", err)
	}
	loginBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /login status = %d", resp.StatusCode)
	}
	csrfTok := mustExtractCSRF(t, string(loginBytes))

	postResp, err := cli.PostForm(baseURL+RouteAuthLoginSubmit(), url.Values{
		"_csrf":    {csrfTok},
		"email":    {email},
		"password": {password},
	})
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusSeeOther && postResp.StatusCode != http.StatusOK {
		t.Fatalf("login %s failed with status %d", email, postResp.StatusCode)
	}

	consoleReq, _ := http.NewRequest(http.MethodGet, baseURL+RouteCloudConsole(), nil)
	consoleReq.Header.Set("Accept", "text/html")
	consoleResp, err := cli.Do(consoleReq)
	if err != nil {
		t.Fatalf("GET / console: %v", err)
	}
	consoleBytes, _ := io.ReadAll(consoleResp.Body)
	_ = consoleResp.Body.Close()
	if consoleResp.StatusCode != http.StatusOK {
		t.Fatalf("GET / console status = %d", consoleResp.StatusCode)
	}
	return string(consoleBytes)
}

func TestRawCloudAllSixPacksModernWebAndRBAC(t *testing.T) {
	cloud := newTestCloud(t, false)

	// 1. Verify all 6 domain packs active = 127 unique active primitives (20 core + 22 data + 19 ai + 12 protocol + 28 ops + 3 observability + 24 commerce, with mehrotra shared).
	if got := len(cloud.Core.ActivePrimitives()); got != 127 {
		t.Fatalf("ActivePrimitives count = %d, want 127", got)
	}
	if got := strings.Join(cloud.Core.ExtensionNames(), ","); got != "data,ai,protocol,ops,observability,commerce" {
		t.Fatalf("ExtensionNames = %q, want %q", got, "data,ai,protocol,ops,observability,commerce")
	}

	ts := httptest.NewServer(cloud.Handler())
	defer ts.Close()

	// 2. Unauthenticated GET / redirects (303 /login); API GET /api/secrets returns 401; POST /login without CSRF returns 403.
	noRedir := newTestBrowser(t, false)
	unauthReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/", nil)
	unauthReq.Header.Set("Accept", "text/html")
	unauthResp, err := noRedir.Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth GET /: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusSeeOther || unauthResp.Header.Get("Location") != "/login" {
		t.Fatalf("expected 303 /login, got status=%d loc=%q", unauthResp.StatusCode, unauthResp.Header.Get("Location"))
	}

	unauthAPI, err := noRedir.Get(ts.URL + RouteApiSecretsList())
	if err != nil {
		t.Fatalf("unauth GET /api/secrets: %v", err)
	}
	_ = unauthAPI.Body.Close()
	if unauthAPI.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /api/secrets, got %d", unauthAPI.StatusCode)
	}

	csrfFail, err := noRedir.PostForm(ts.URL+RouteAuthLoginSubmit(), url.Values{
		"email":    {DemoSREEmail},
		"password": {DemoSREPass},
	})
	if err != nil {
		t.Fatalf("POST /login without CSRF: %v", err)
	}
	_ = csrfFail.Body.Close()
	if csrfFail.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF rejection, got %d", csrfFail.StatusCode)
	}

	// 3. Auditor session: verify strict CSP, modern HTML markers, allowed read/search/PDF, and 403 on secret.rotate & rollout.advance.
	audClient := newTestBrowser(t, false)
	audHTML := loginConsoleSession(t, ts.URL, audClient, DemoAuditorEmail, DemoAuditorPass)

	checkResp, err := audClient.Get(ts.URL + RouteCloudConsole())
	if err != nil {
		t.Fatalf("auditor GET /: %v", err)
	}
	csp := checkResp.Header.Get("Content-Security-Policy")
	_ = checkResp.Body.Close()
	if !strings.Contains(csp, "script-src 'self';") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("expected strict CSP script-src 'self' without unsafe-inline, got %q", csp)
	}

	for _, marker := range []string{
		`<meta name="color-scheme" content="light dark">`,
		`<script src="/static/theme-init.js"></script>`,
		`<script type="module" src="/static/rawcloud.js"></script>`,
		`closedby="any"`,
		`commandfor="console-settings-dialog"`,
		`command="show-modal"`,
		`focusgroup="tablist nomemory"`,
		`hidden="until-found"`,
		`aria-live="polite"`,
		`role="region"`,
		`data-error="secret-name-error"`,
	} {
		if !strings.Contains(audHTML, marker) {
			t.Fatalf("console HTML missing modern-web marker %q", marker)
		}
	}
	if strings.Contains(audHTML, "<script>") {
		t.Fatal("console HTML must not contain inline <script> blocks under script-src 'self'")
	}

	// Auditor CAN search runbooks and download compliance PDF 1.7 attestation
	searchResp, err := audClient.Get(ts.URL + RouteApiRunbooksSearch() + "?q=vault+rotation")
	if err != nil {
		t.Fatalf("auditor search runbooks: %v", err)
	}
	searchBytes, _ := io.ReadAll(searchResp.Body)
	_ = searchResp.Body.Close()
	if searchResp.StatusCode != http.StatusOK || !strings.Contains(string(searchBytes), "RB-VAULT-01") {
		t.Fatalf("expected auditor search 200 with RB-VAULT-01, got status=%d body=%s", searchResp.StatusCode, string(searchBytes))
	}

	pdfResp, err := audClient.Get(ts.URL + RouteComplianceAttestationPdf())
	if err != nil {
		t.Fatalf("auditor download attestation.pdf: %v", err)
	}
	pdfBytes, _ := io.ReadAll(pdfResp.Body)
	_ = pdfResp.Body.Close()
	if pdfResp.StatusCode != http.StatusOK || !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.7")) {
		t.Fatalf("expected auditor PDF 1.7 download 200, got status=%d len=%d", pdfResp.StatusCode, len(pdfBytes))
	}

	// Auditor MUST receive 403 Forbidden on secret.rotate and rollout.advance
	audCSRF := mustExtractCSRF(t, audHTML)
	forbidRotate, err := audClient.PostForm(ts.URL+RouteSecretsRotate("prod-postgres-dsn"), url.Values{"_csrf": {audCSRF}})
	if err != nil {
		t.Fatalf("auditor rotate secret: %v", err)
	}
	_ = forbidRotate.Body.Close()
	if forbidRotate.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when auditor calls secret.rotate, got %d", forbidRotate.StatusCode)
	}

	forbidAdvance, err := audClient.PostForm(ts.URL+RouteRolloutsAdvance("edge-gateway"), url.Values{"_csrf": {audCSRF}})
	if err != nil {
		t.Fatalf("auditor advance rollout: %v", err)
	}
	_ = forbidAdvance.Body.Close()
	if forbidAdvance.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when auditor calls rollout.advance, got %d", forbidAdvance.StatusCode)
	}

	// 4. SRE Admin succeeds on secret.create, secret.rotate, rollout.advance, runbook.create, and compliance.snapshot!
	sreClient := newTestBrowser(t, false)
	sreHTML := loginConsoleSession(t, ts.URL, sreClient, DemoSREEmail, DemoSREPass)
	if !strings.Contains(sreHTML, `commandfor="new-secret-dialog"`) {
		t.Fatal("expected SRE admin console to render + Seal Secret invoker button")
	}
	sreCSRF := mustExtractCSRF(t, sreHTML)

	secCreateResp, err := sreClient.PostForm(ts.URL+RouteSecretsCreate(), url.Values{
		"_csrf":     {sreCSRF},
		"name":      {"zero-trust-jwt-ed25519"},
		"plaintext": {"ed25519-private-seed-material-2026"},
	})
	if err != nil {
		t.Fatalf("sre create secret: %v", err)
	}
	_ = secCreateResp.Body.Close()
	if secCreateResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 on SRE secret.create, got %d", secCreateResp.StatusCode)
	}

	secRotResp, err := sreClient.PostForm(ts.URL+RouteSecretsRotate("zero-trust-jwt-ed25519"), url.Values{"_csrf": {sreCSRF}})
	if err != nil {
		t.Fatalf("sre rotate secret: %v", err)
	}
	_ = secRotResp.Body.Close()
	if secRotResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 on SRE secret.rotate, got %d", secRotResp.StatusCode)
	}

	advResp, err := sreClient.PostForm(ts.URL+RouteRolloutsAdvance("edge-gateway"), url.Values{"_csrf": {sreCSRF}})
	if err != nil {
		t.Fatalf("sre advance rollout: %v", err)
	}
	_ = advResp.Body.Close()
	if advResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 on SRE rollout.advance, got %d", advResp.StatusCode)
	}

	snapResp, err := sreClient.PostForm(ts.URL+RouteComplianceSnapshot(), url.Values{"_csrf": {sreCSRF}})
	if err != nil {
		t.Fatalf("sre snapshot compliance: %v", err)
	}
	_ = snapResp.Body.Close()
	if snapResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 on SRE compliance.snapshot, got %d", snapResp.StatusCode)
	}
}

func TestRawCloudSQLiteV030TriggersFTS5AndAttachColdVault(t *testing.T) {
	cloud := newTestCloud(t, false)
	ctx := context.Background()

	// 1. Verify BEFORE DELETE and BEFORE UPDATE triggers block mutations on compliance_events!
	_, delErr := cloud.Data.SQLiteDB.ExecContext(ctx, `DELETE FROM compliance_events WHERE id = 1`)
	if delErr == nil || !strings.Contains(delErr.Error(), "compliance_events ledger is append-only immutable") {
		t.Fatalf("expected trg_compliance_immutable_delete to abort with immutability message, got %v", delErr)
	}
	_, updErr := cloud.Data.SQLiteDB.ExecContext(ctx, `UPDATE compliance_events SET detail = 'tampered' WHERE id = 1`)
	if updErr == nil || !strings.Contains(updErr.Error(), "compliance_events ledger is append-only immutable") {
		t.Fatalf("expected trg_compliance_immutable_update to abort with immutability message, got %v", updErr)
	}

	// 2. Verify secret.rotate advances Vault KEK, re-wraps ciphertext, preserves decryptable plaintext,
	// and fires SQLite AFTER UPDATE trigger trg_secrets_rotation_audit to append SECRET_ROTATED!
	beforeSec, err := cloud.getSecretByName(ctx, "prod-postgres-dsn")
	if err != nil {
		t.Fatalf("getSecretByName before rotate: %v", err)
	}
	rotOut, err := ExecSecretRotate(ctx, cloud.Core, map[string]any{
		"name":  "prod-postgres-dsn",
		"actor": DemoSREEmail,
	})
	if err != nil {
		t.Fatalf("ExecSecretRotate: %v", err)
	}
	afterSec, _ := rotOut.(ManagedSecretRecord)
	if afterSec.KeyVersion <= beforeSec.KeyVersion || afterSec.CiphertextB64 == beforeSec.CiphertextB64 {
		t.Fatalf("expected incremented KeyVersion and re-wrapped ciphertext: before=%+v after=%+v", beforeSec, afterSec)
	}

	decOut, err := ExecSecretDecrypt(ctx, cloud.Core, map[string]any{"name": "prod-postgres-dsn"})
	if err != nil {
		t.Fatalf("ExecSecretDecrypt after rotation: %v", err)
	}
	decView, _ := decOut.(DecryptedSecretView)
	if !strings.Contains(decView.Plaintext, "postgres://cloud_rw:") || decView.KeyVersion != afterSec.KeyVersion {
		t.Fatalf("unexpected decrypted secret after KEK rotation: %+v", decView)
	}

	var trigAuditCount int
	if err := cloud.Data.SQLiteDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM compliance_events WHERE event_kind = 'SECRET_ROTATED' AND target = 'prod-postgres-dsn' AND detail = 'Rotated key version'`,
	).Scan(&trigAuditCount); err != nil || trigAuditCount != 1 {
		t.Fatalf("expected trg_secrets_rotation_audit to insert 1 SECRET_ROTATED row, got count=%d err=%v", trigAuditCount, err)
	}

	// 3. Publish a new runbook (fires trg_runbooks_fts_sync) and verify FTS5 MATCH + bm25 + <mark> snippet + HNSW vector fusion!
	_, err = ExecRunbookCreate(ctx, cloud.Core, map[string]any{
		"code":        "RB-ACME-05",
		"title":       "ACME HTTP-01 Challenge & Zero-Downtime Certificate Reload",
		"severity":    "high",
		"summary":     "Recover failed automated TLS certificate renewals in Ops.ACME.",
		"remediation": "Verify /.well-known/acme-challenge/ reachability through edge WAF and rotate pinned TLS certificates without dropping QUIC connections.",
		"actor":       DemoSREEmail,
	})
	if err != nil {
		t.Fatalf("ExecRunbookCreate: %v", err)
	}

	rawHits, err := ExecRunbookSearch(ctx, cloud.Core, map[string]any{
		"query": "certificates challenge",
		"limit": 4,
	})
	if err != nil {
		t.Fatalf("ExecRunbookSearch: %v", err)
	}
	hits, _ := rawHits.([]HybridRunbookHit)
	if len(hits) == 0 || hits[0].Code != "RB-ACME-05" {
		t.Fatalf("expected RB-ACME-05 ranked #1 via Porter-stemmed FTS5 + HNSW, got %+v", hits)
	}
	if !strings.Contains(hits[0].Snippet, "<mark>") || !strings.Contains(hits[0].Snippet, "</mark>") {
		t.Fatalf("expected FTS5 snippet() <mark>...</mark> highlight in %q", hits[0].Snippet)
	}
	if hits[0].FTSRank != 1 || hits[0].FTSBM25 == 0 {
		t.Fatalf("expected non-zero FTS5 bm25 score and FTSRank=1, got %+v", hits[0])
	}

	// 4. Execute ATTACH DATABASE cold compliance vault snapshot + cross-DB JOIN parity check + DETACH!
	snapRaw, err := ExecComplianceSnapshotCold(ctx, cloud.Core, map[string]any{"actor": DemoSREEmail})
	if err != nil {
		t.Fatalf("ExecComplianceSnapshotCold: %v", err)
	}
	snapRep, _ := snapRaw.(ColdComplianceSnapshotReport)
	if !snapRep.ParityVerified || snapRep.ColdArchivedCount < 3 || snapRep.JoinedParityCount != snapRep.MainEventCount {
		t.Fatalf("unexpected ColdComplianceSnapshotReport: %+v", snapRep)
	}

	// Verify cold_compliance was cleanly detached from the connection pool
	if _, err := cloud.Data.SQLiteDB.QueryContext(ctx, `SELECT COUNT(*) FROM cold_compliance.immutable_archive`); err == nil {
		t.Fatal("expected cold_compliance database to be detached after snapshot operation")
	}

	// Shutdown cleanly and verify both SQLite files via sqlite.InspectFile and /usr/bin/sqlite3!
	mainDBPath := cloud.Data.SQLitePath
	coldDBPath := cloud.ColdDBPath
	if err := cloud.Shutdown(ctx); err != nil {
		t.Fatalf("cloud.Shutdown: %v", err)
	}

	mainRep, err := sqlite.InspectFile(mainDBPath)
	if err != nil {
		t.Fatalf("sqlite.InspectFile(main): %v", err)
	}
	if !mainRep.IntegrityOK || len(mainRep.Triggers) < 4 || len(mainRep.VirtualTables) < 1 {
		t.Fatalf("unexpected main FileReport: IntegrityOK=%v Triggers=%d VirtualTables=%d",
			mainRep.IntegrityOK, len(mainRep.Triggers), len(mainRep.VirtualTables))
	}

	coldRep, err := sqlite.InspectFile(coldDBPath)
	if err != nil || !coldRep.IntegrityOK {
		t.Fatalf("unexpected cold FileReport: err=%v rep=%+v", err, coldRep)
	}

	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		for _, dbFile := range []string{mainDBPath, coldDBPath} {
			out, cmdErr := exec.CommandContext(ctx, sqliteBin, dbFile, "PRAGMA integrity_check;").CombinedOutput()
			if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
				t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check on %s failed: err=%v out=%q", dbFile, cmdErr, string(out))
			}
		}
	}
}

func TestRawCloudWAFOTLPPDFMCPAndHTTP3WebTransport(t *testing.T) {
	cloud := newTestCloud(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ts := httptest.NewServer(cloud.Handler())
	defer ts.Close()

	// 1. Edge eBPF WAF blocks GET /.git/config and GET /.env with 403 Forbidden
	for _, blockedPath := range []string{"/.git/config", "/.env"} {
		resp, err := http.Get(ts.URL + blockedPath)
		if err != nil {
			t.Fatalf("GET %s: %v", blockedPath, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 WAF block on %s, got %d", blockedPath, resp.StatusCode)
		}
	}

	// 2. Valid requests emit W3C traceparent, populate OTLP JSON spans, and expose /_packs/ops/status + SLO metrics
	opsResp, err := http.Get(ts.URL + "/_packs/ops/status")
	if err != nil {
		t.Fatalf("GET /_packs/ops/status: %v", err)
	}
	var opsPayload map[string]any
	_ = json.NewDecoder(opsResp.Body).Decode(&opsPayload)
	_ = opsResp.Body.Close()
	if opsResp.StatusCode != http.StatusOK || opsPayload["vault_initialized"] != true || opsPayload["acme_configured"] != true {
		t.Fatalf("unexpected /_packs/ops/status: status=%d body=%v", opsResp.StatusCode, opsPayload)
	}
	if tp := opsResp.Header.Get("traceparent"); !strings.HasPrefix(tp, "00-") {
		t.Fatalf("expected W3C traceparent response header, got %q", tp)
	}

	otlpResp, err := http.Get(ts.URL + "/_packs/observability/traces/otlp")
	if err != nil {
		t.Fatalf("GET /_packs/observability/traces/otlp: %v", err)
	}
	otlpBytes, _ := io.ReadAll(otlpResp.Body)
	_ = otlpResp.Body.Close()
	if otlpResp.StatusCode != http.StatusOK || !strings.Contains(string(otlpBytes), "resourceSpans") {
		t.Fatalf("expected OTLP JSON resourceSpans, got status=%d body=%s", otlpResp.StatusCode, string(otlpBytes))
	}

	if sloSt, ok := cloud.Observability.Monitor.SLOs.Status("http_availability"); !ok || sloSt.TotalEvents < 1 {
		t.Fatalf("expected http_availability SLO events recorded, got ok=%v st=%+v", ok, sloSt)
	}

	// 3. Verify downloadable ISO 32000-1 %PDF-1.7 Zero-Trust Compliance Attestation
	sreBrowser := newTestBrowser(t, false)
	_ = loginConsoleSession(t, ts.URL, sreBrowser, DemoSREEmail, DemoSREPass)
	pdfResp, err := sreBrowser.Get(ts.URL + RouteComplianceAttestationPdf())
	if err != nil {
		t.Fatalf("GET /compliance/attestation.pdf: %v", err)
	}
	pdfBytes, _ := io.ReadAll(pdfResp.Body)
	_ = pdfResp.Body.Close()
	if pdfResp.StatusCode != http.StatusOK || !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.7")) {
		t.Fatalf("expected 200 %%PDF-1.7 attestation, got status=%d", pdfResp.StatusCode)
	}
	inspectedPDF, err := pdf.InspectPDF(pdfBytes)
	if err != nil || inspectedPDF.Version != "1.7" || inspectedPDF.PageCount < 1 {
		t.Fatalf("pdf.InspectPDF failed: err=%v inspection=%+v", err, inspectedPDF)
	}

	// 4. Connect TLS 1.3 HTTP/3 + Extended CONNECT WebTransport /wt/events BEFORE invoking MCP tools
	// so we prove live real-time control-plane event delivery over WebTransport!
	h3Addr := cloud.Protocol.HTTP3Addr()
	if h3Addr == "" {
		t.Fatal("expected active UDP HTTP/3 address when EnableHTTP3=true")
	}
	h3Tr := quic.NewHTTP3Transport(cloud.ClientTLS)
	defer h3Tr.Close()
	h3Client := &http.Client{Transport: h3Tr, Timeout: 5 * time.Second}

	h3StatsResp, err := h3Client.Get("https://" + h3Addr + RouteApiCloudStats())
	if err != nil {
		t.Fatalf("HTTP/3 GET /api/stats: %v", err)
	}
	h3StatsBody, _ := io.ReadAll(h3StatsResp.Body)
	_ = h3StatsResp.Body.Close()
	if h3StatsResp.Proto != "HTTP/3.0" || !strings.Contains(string(h3StatsBody), `"active_primitives":127`) {
		t.Fatalf("unexpected HTTP/3 stats response: proto=%s body=%s", h3StatsResp.Proto, string(h3StatsBody))
	}

	wtSess, err := quic.DialWebTransport(ctx, "https://"+h3Addr+"/wt/events", cloud.ClientTLS)
	if err != nil {
		t.Fatalf("DialWebTransport /wt/events: %v", err)
	}
	defer wtSess.Close()

	// Accept the server-pushed WebTransport telemetry stream and verify initial wt.connected frame
	wtLiveStream, err := wtSess.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("WebTransport AcceptStream: %v", err)
	}
	streamLines := make(chan LiveCloudEvent, 8)
	go func() {
		sc := bufio.NewScanner(wtLiveStream)
		for sc.Scan() {
			var ev LiveCloudEvent
			if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Kind != "" {
				streamLines <- ev
			}
		}
	}()

	select {
	case firstEv := <-streamLines:
		if firstEv.Kind != "wt.connected" {
			t.Fatalf("expected wt.connected initial stream event, got %+v", firstEv)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for wt.connected frame on /wt/events stream")
	}

	// 5. Invoke SRE MCP tools over /_mcp and verify live WebTransport stream + datagram delivery!
	mcpCli, err := mcp.DialHTTP(ctx, ts.URL+"/_mcp", mcp.HTTPClientConfig{})
	if err != nil {
		t.Fatalf("mcp.DialHTTP: %v", err)
	}
	defer mcpCli.Close()

	toolsList, err := mcpCli.ListTools(ctx, "")
	if err != nil {
		t.Fatalf("mcp ListTools: %v", err)
	}
	haveTool := make(map[string]bool, len(toolsList.Tools))
	for _, tl := range toolsList.Tools {
		haveTool[tl.Name] = true
	}
	for _, want := range []string{
		"core.execute_operation",
		"cloud.rotate_secret",
		"cloud.advance_rollout",
		"cloud.search_runbooks",
		"cloud.snapshot_compliance",
	} {
		if !haveTool[want] {
			t.Fatalf("missing expected MCP tool %q in %+v", want, haveTool)
		}
	}

	rotToolRes, err := mcpCli.CallTool(ctx, "cloud.rotate_secret", map[string]any{"name": "edge-mtls-root-pin"})
	if err != nil || rotToolRes.IsError {
		t.Fatalf("MCP cloud.rotate_secret failed: err=%v res=%+v", err, rotToolRes)
	}

	// Verify the secret.rotated event arrives live over WebTransport stream AND datagram!
	var gotRotatedStream bool
	deadline := time.After(3 * time.Second)
	for !gotRotatedStream {
		select {
		case ev := <-streamLines:
			if ev.Kind == "secret.rotated" && ev.Target == "edge-mtls-root-pin" {
				gotRotatedStream = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for live secret.rotated event over HTTP/3 WebTransport /wt/events")
		}
	}

	wtDgram, err := wtSess.ReceiveDatagram(ctx)
	if err != nil || !strings.Contains(string(wtDgram), `"secret.rotated"`) {
		t.Fatalf("expected live secret.rotated WebTransport datagram, got %q (err=%v)", string(wtDgram), err)
	}

	advToolRes, err := mcpCli.CallTool(ctx, "cloud.advance_rollout", map[string]any{"service_name": "edge-gateway"})
	if err != nil || advToolRes.IsError {
		t.Fatalf("MCP cloud.advance_rollout failed: err=%v res=%+v", err, advToolRes)
	}
	srchToolRes, err := mcpCli.CallTool(ctx, "cloud.search_runbooks", map[string]any{"query": "canary rollback slo", "limit": 2})
	if err != nil || srchToolRes.IsError || len(srchToolRes.Content) == 0 {
		t.Fatalf("MCP cloud.search_runbooks failed: err=%v res=%+v", err, srchToolRes)
	}
	srchTxt, _ := srchToolRes.Content[0].(mcp.TextContent)
	if !strings.Contains(srchTxt.Text, "RB-CANARY-02") {
		t.Fatalf("expected RB-CANARY-02 in MCP runbook search, got %s", srchTxt.Text)
	}
	snapToolRes, err := mcpCli.CallTool(ctx, "cloud.snapshot_compliance", map[string]any{})
	if err != nil || snapToolRes.IsError {
		t.Fatalf("MCP cloud.snapshot_compliance failed: err=%v res=%+v", err, snapToolRes)
	}

	// 6. Verify typed RPC over /_rpc
	rpcCli, err := rpc.NewClient(rpc.DefaultClientConfig(ts.URL + "/_rpc"))
	if err != nil {
		t.Fatalf("rpc.NewClient: %v", err)
	}
	defer rpcCli.Close()
	rpcStats, err := rpc.CallTyped[rpcStatsRequest, CloudStats](ctx, rpcCli, "cloud.ControlPlane", "GetStats", rpcStatsRequest{IncludeCold: true})
	if err != nil || rpcStats.ActivePrimitives != 127 || rpcStats.WAFBlockedEvents < 2 {
		t.Fatalf("unexpected RPC GetStats response: err=%v stats=%+v", err, rpcStats)
	}
}

func TestRawCloudLSPDiagnosticsDefinitionTypegenAndCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Verify primitives/lsp reports 0 diagnostics on console.rawgo.html, login.rawgo.html, and .env.example,
	// and resolves route Go-to-Definition directly to http.go!
	srv := lsp.NewServer()
	cli, stopLSP := lsp.ConnectPipe(ctx, srv)
	defer func() { _ = stopLSP() }()

	rootURI := lsp.PathToURI(wd)
	if _, err := cli.Initialize(ctx, lsp.InitializeParams{RootURI: rootURI}); err != nil {
		t.Fatalf("lsp Initialize: %v", err)
	}
	_ = cli.Initialized(ctx)

	for _, viewRel := range []string{
		filepath.Join("resources", "views", "console.rawgo.html"),
		filepath.Join("resources", "views", "login.rawgo.html"),
	} {
		viewPath := filepath.Join(wd, viewRel)
		viewBytes, rErr := os.ReadFile(viewPath)
		if rErr != nil {
			t.Fatalf("read %s: %v", viewRel, rErr)
		}
		viewURI := lsp.PathToURI(viewPath)
		if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
			URI:        viewURI,
			LanguageID: "rawgo-html",
			Version:    1,
			Text:       string(viewBytes),
		}); err != nil {
			t.Fatalf("DidOpen %s: %v", viewRel, err)
		}
		diag, dErr := cli.PullDiagnostics(ctx, viewURI)
		if dErr != nil || len(diag.Items) != 0 {
			t.Fatalf("expected 0 LSP diagnostics on %s, got items=%+v err=%v", viewRel, diag.Items, dErr)
		}
	}

	consolePath := filepath.Join(wd, "resources", "views", "console.rawgo.html")
	consoleBytes, _ := os.ReadFile(consolePath)
	consoleURI := lsp.PathToURI(consolePath)
	needle := `route "secrets.create"`
	idx := strings.Index(string(consoleBytes), needle)
	if idx < 0 {
		t.Fatalf("missing %q in console.rawgo.html", needle)
	}
	pos := lsp.ByteOffsetToPosition(string(consoleBytes), idx+len(`route "`)+3)
	defs, err := cli.Definition(ctx, consoleURI, pos)
	if err != nil || len(defs) == 0 || !strings.HasSuffix(string(defs[0].URI), "/http.go") {
		t.Fatalf("expected Go-to-Definition on secrets.create to jump to http.go, got defs=%+v err=%v", defs, err)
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

	// 2. Verify rawgo typegen -strict passes cleanly into temporary output paths
	tmpOut := t.TempDir()
	mvcDir := filepath.Clean(filepath.Join(wd, "..", "..", "mvc"))
	typegenCmd := exec.CommandContext(ctx, "go", "run", "./cmd/rawgo", "typegen",
		"-dir", wd,
		"-pkg", "main",
		"-out-go", filepath.Join(tmpOut, "contracts.gen.go"),
		"-out-js", filepath.Join(tmpOut, "rawcloud-contracts.gen.js"),
		"-strict",
	)
	typegenCmd.Dir = mvcDir
	if out, tErr := typegenCmd.CombinedOutput(); tErr != nil || !strings.Contains(string(out), "diagnostics=0") {
		t.Fatalf("rawgo typegen -strict failed: err=%v out=%s", tErr, string(out))
	}

	// 3. Verify CLI subcommands: selfcheck --json, rotate-secret, snapshot-compliance, and stats -json
	var outBuf, errBuf bytes.Buffer
	if code := runCLI([]string{"selfcheck", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("CLI selfcheck --json exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), `"status": "PASS"`) || !strings.Contains(outBuf.String(), `"active_primitives": 127`) {
		t.Fatalf("unexpected CLI selfcheck output: %s", outBuf.String())
	}

	cliDataDir := t.TempDir()
	outBuf.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"rotate-secret", "-data-dir", cliDataDir, "-name", "prod-postgres-dsn"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("CLI rotate-secret exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), `"key_version": 2`) {
		t.Fatalf("expected key_version 2 from CLI rotate-secret, got %s", outBuf.String())
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"snapshot-compliance", "-data-dir", cliDataDir}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("CLI snapshot-compliance exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), `"parity_verified": true`) {
		t.Fatalf("expected parity_verified=true from CLI snapshot-compliance, got %s", outBuf.String())
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"stats", "-data-dir", cliDataDir, "-json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("CLI stats -json exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), `"active_primitives": 127`) || !strings.Contains(outBuf.String(), `"latest_kek_version": 2`) {
		t.Fatalf("unexpected CLI stats output: %s", outBuf.String())
	}
}
