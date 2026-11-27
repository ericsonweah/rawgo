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
	"github.com/ericsonweah/rawgo/primitives/quic"
)

var csrfHiddenInputRe = regexp.MustCompile(`name="_csrf"\s+value="([^"]+)"`)

func newTestDesk(t *testing.T, enableHTTP3 bool) *DeskApp {
	t.Helper()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawDesk Test Workspace")
	cfg.Set("APP_SECRET", "rawdesk-test-super-secret-value-2026")

	desk, err := NewDeskApp(DeskOptions{
		Config:      cfg,
		DataDir:     t.TempDir(),
		EnableHTTP3: enableHTTP3,
	})
	if err != nil {
		t.Fatalf("NewDeskApp: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	t.Cleanup(func() {
		_ = desk.Shutdown(context.Background())
		cancel()
	})
	if err := desk.Start(ctx); err != nil {
		t.Fatalf("desk.Start: %v", err)
	}
	return desk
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

	wsReq, _ := http.NewRequest(http.MethodGet, baseURL+RouteDeskWorkspace(), nil)
	wsReq.Header.Set("Accept", "text/html")
	wsResp, err := cli.Do(wsReq)
	if err != nil {
		t.Fatalf("GET / after login: %v", err)
	}
	wsBody, _ := io.ReadAll(wsResp.Body)
	_ = wsResp.Body.Close()
	if wsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d", wsResp.StatusCode)
	}
	return string(wsBody)
}

func TestRawDeskCoreArchitectureModernWebAndRBAC(t *testing.T) {
	desk := newTestDesk(t, false)

	// 1. Verify lean mvc/core + 3 domain packs = 73 active primitives (20 core + 22 data + 19 ai + 12 protocol).
	if got := len(desk.Core.ActivePrimitives()); got != 73 {
		t.Fatalf("ActivePrimitives count = %d, want 73", got)
	}
	if got := strings.Join(desk.Core.ExtensionNames(), ","); got != "data,ai,protocol" {
		t.Fatalf("ExtensionNames = %q, want %q", got, "data,ai,protocol")
	}

	ts := httptest.NewServer(desk.Core.Handler())
	defer ts.Close()

	// 2. Unauthenticated browser GET / redirects to /login; API GET /api/tickets returns 401.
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

	apiResp, err := noRedir.Get(ts.URL + RouteApiTicketsList())
	if err != nil {
		t.Fatalf("unauth GET /api/tickets: %v", err)
	}
	_ = apiResp.Body.Close()
	if apiResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /api/tickets, got %d", apiResp.StatusCode)
	}

	// 3. POST /login without _csrf is rejected with 403 Forbidden.
	csrfFailResp, err := noRedir.PostForm(ts.URL+RouteAuthLoginSubmit(), url.Values{
		"email":    {DemoAdminEmail},
		"password": {DemoAdminPass},
	})
	if err != nil {
		t.Fatalf("POST /login without CSRF: %v", err)
	}
	_ = csrfFailResp.Body.Close()
	if csrfFailResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF rejection, got %d", csrfFailResp.StatusCode)
	}

	// 4. Requester login: verify strict CSP (script-src 'self', zero inline scripts), modern HTML markers, and RBAC 403 on resolve/kb.create.
	reqClient := newBrowserClient(t, false)
	reqWorkspaceHTML := loginSession(t, ts.URL, reqClient, DemoRequesterEmail, DemoRequesterPass)

	loginCheckResp, err := reqClient.Get(ts.URL + RouteDeskWorkspace())
	if err != nil {
		t.Fatalf("GET / workspace: %v", err)
	}
	csp := loginCheckResp.Header.Get("Content-Security-Policy")
	_ = loginCheckResp.Body.Close()
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("unexpected CSP header: %q", csp)
	}

	for _, marker := range []string{
		`<meta name="color-scheme" content="light dark">`,
		`<script src="/static/theme-init.js"></script>`,
		`<script type="module" src="/static/rawdesk.js"></script>`,
		`closedby="any"`,
		`commandfor="new-ticket-dialog"`,
		`command="show-modal"`,
		`focusgroup="tablist nomemory"`,
		`hidden="until-found"`,
		`role="region"`,
		`data-error="ticket-title-error"`,
		`aria-live="polite"`,
	} {
		if !strings.Contains(reqWorkspaceHTML, marker) {
			t.Fatalf("workspace HTML missing modern-web marker %q", marker)
		}
	}
	if strings.Contains(reqWorkspaceHTML, "<script>") {
		t.Fatal("workspace HTML must not contain inline <script> blocks under script-src 'self'")
	}

	reqCSRF := extractCSRFToken(t, reqWorkspaceHTML)
	forbidResolve, err := reqClient.PostForm(ts.URL+RouteTicketsResolve("DESK-101"), url.Values{"_csrf": {reqCSRF}})
	if err != nil {
		t.Fatalf("requester resolve: %v", err)
	}
	_ = forbidResolve.Body.Close()
	if forbidResolve.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when requester resolves ticket, got %d", forbidResolve.StatusCode)
	}

	forbidKB, err := reqClient.PostForm(ts.URL+RouteKbCreate(), url.Values{
		"_csrf":    {reqCSRF},
		"code":     {"KB-REQ-99"},
		"title":    {"Unauthorized KB"},
		"category": {"security"},
		"tags":     {"forbidden"},
		"summary":  {"Should be blocked by Gate RBAC"},
		"body":     {"Requesters do not hold kb.create permission."},
	})
	if err != nil {
		t.Fatalf("requester kb.create: %v", err)
	}
	_ = forbidKB.Body.Close()
	if forbidKB.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when requester creates KB runbook, got %d", forbidKB.StatusCode)
	}

	// 5. Admin login: publish new KB runbook and resolve DESK-102.
	adminClient := newBrowserClient(t, false)
	adminHTML := loginSession(t, ts.URL, adminClient, DemoAdminEmail, DemoAdminPass)
	adminCSRF := extractCSRFToken(t, adminHTML)

	kbResp, err := adminClient.PostForm(ts.URL+RouteKbCreate(), url.Values{
		"_csrf":    {adminCSRF},
		"code":     {"KB-MCP-04"},
		"title":    {"MCP Streamable HTTP Session & SSE Backpressure Runbook"},
		"category": {"ai"},
		"tags":     {"mcp jsonrpc sse streamable-http tools"},
		"summary":  {"Inspect Mcp-Session-Id lifecycle and progress token notifications on /_mcp."},
		"body":     {"Confirm POST /_mcp negotiates protocolVersion 2025-06-18 and SSE listeners close cleanly via MCPHandler.Close()."},
	})
	if err != nil {
		t.Fatalf("admin kb.create: %v", err)
	}
	_ = kbResp.Body.Close()
	if kbResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 after admin kb.create, got %d", kbResp.StatusCode)
	}

	resResp, err := adminClient.PostForm(ts.URL+RouteTicketsResolve("DESK-102"), url.Values{"_csrf": {adminCSRF}})
	if err != nil {
		t.Fatalf("admin resolve DESK-102: %v", err)
	}
	_ = resResp.Body.Close()
	if resResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 after admin resolve, got %d", resResp.StatusCode)
	}

	updated, err := desk.getTicketByCode(context.Background(), "DESK-102")
	if err != nil || updated.Status != "resolved" {
		t.Fatalf("expected DESK-102 resolved in SQLite, got %+v (err=%v)", updated, err)
	}
}

func TestRawDeskAsyncQueueHybridRAGAndLiveSSE(t *testing.T) {
	desk := newTestDesk(t, false)
	ts := httptest.NewServer(desk.Core.Handler())
	defer ts.Close()

	cli := newBrowserClient(t, false)
	wsHTML := loginSession(t, ts.URL, cli, DemoRequesterEmail, DemoRequesterPass)
	csrfTok := extractCSRFToken(t, wsHTML)

	// Connect live SSE listener before creating ticket so we capture real-time queue completion!
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer sseCancel()

	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+RouteEventsStream(), nil)
	sseResp, err := cli.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /events/stream: %v", err)
	}
	defer sseResp.Body.Close()

	sseEvents := make(chan LiveDeskEvent, 8)
	sseReady := make(chan struct{})
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		readyClosed := false
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "event: connected") && !readyClosed {
				readyClosed = true
				close(sseReady)
			}
			if strings.HasPrefix(line, "data: ") {
				payload := strings.TrimPrefix(line, "data: ")
				var ev LiveDeskEvent
				if json.Unmarshal([]byte(payload), &ev) == nil && ev.Kind != "" {
					sseEvents <- ev
				}
			}
		}
	}()

	select {
	case <-sseReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE connected frame")
	}

	// Submit new ticket whose symptoms match KB-SQLITE-02 via BM25F + HNSW RRF.
	createResp, err := cli.PostForm(ts.URL+RouteTicketsCreate(), url.Values{
		"_csrf":       {csrfTok},
		"title":       {"SQLite B-Tree page lock contention and hot journal on restart"},
		"severity":    {"high"},
		"component":   {"persistence"},
		"description": {"Database restart encountered a rollback journal lock and needs PRAGMA integrity_check verification."},
	})
	if err != nil {
		t.Fatalf("POST /tickets: %v", err)
	}
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /tickets status = %d, want 303", createResp.StatusCode)
	}

	// Await live `ticket.triaged` SSE broadcast emitted by background core.Queue worker!
	var triagedEvent *LiveDeskEvent
	timeout := time.After(4 * time.Second)
	for triagedEvent == nil {
		select {
		case ev := <-sseEvents:
			if ev.Code == "DESK-104" && ev.Kind == "ticket.triaged" {
				evCopy := ev
				triagedEvent = &evCopy
			}
		case <-timeout:
			t.Fatal("timed out waiting for async ticket.triaged SSE event from core.Queue")
		}
	}

	if triagedEvent.KBCode != "KB-SQLITE-02" || triagedEvent.Status != "triaged" {
		t.Fatalf("unexpected async RAG triage SSE event: %+v", triagedEvent)
	}

	persisted, err := desk.getTicketByCode(context.Background(), "DESK-104")
	if err != nil {
		t.Fatalf("getTicketByCode DESK-104: %v", err)
	}
	if persisted.SuggestedKBCode != "KB-SQLITE-02" || persisted.RecommendedPrio != "P1" || persisted.Status != "triaged" {
		t.Fatalf("unexpected persisted SQLite triage state: %+v", persisted)
	}
}

func TestRawDeskMCPHTTP3WebTransportAndSQLiteCLIInterop(t *testing.T) {
	desk := newTestDesk(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	ts := httptest.NewServer(desk.Core.Handler())
	defer ts.Close()

	// 1. Live MCP Streamable HTTP client against /_mcp
	mcpCli, err := mcp.DialHTTP(ctx, ts.URL+"/_mcp", mcp.HTTPClientConfig{})
	if err != nil {
		t.Fatalf("mcp.DialHTTP: %v", err)
	}
	defer mcpCli.Close()

	tools, err := mcpCli.ListTools(ctx, "")
	if err != nil {
		t.Fatalf("mcp ListTools: %v", err)
	}
	toolNames := make(map[string]bool, len(tools.Tools))
	for _, tl := range tools.Tools {
		toolNames[tl.Name] = true
	}
	for _, want := range []string{"core.execute_operation", "desk.search_kb", "desk.create_ticket", "desk.triage_ticket", "desk.list_tickets"} {
		if !toolNames[want] {
			t.Fatalf("missing MCP tool %q in %+v", want, toolNames)
		}
	}

	searchRes, err := mcpCli.CallTool(ctx, "desk.search_kb", map[string]any{
		"query": "CSRF 403 script-src self",
		"limit": 3,
	})
	if err != nil || searchRes.IsError || len(searchRes.Content) == 0 {
		t.Fatalf("desk.search_kb failed: err=%v res=%+v", err, searchRes)
	}
	searchText, _ := searchRes.Content[0].(mcp.TextContent)
	if !strings.Contains(searchText.Text, "KB-SEC-03") {
		t.Fatalf("expected KB-SEC-03 in hybrid search result, got %s", searchText.Text)
	}

	ticketResource, err := mcpCli.ReadResource(ctx, "rawdesk://tickets/DESK-101")
	if err != nil || len(ticketResource) == 0 || !strings.Contains(ticketResource[0].Text, `"KB-QUIC-01"`) {
		t.Fatalf("ReadResource rawdesk://tickets/DESK-101 unexpected: err=%v res=%+v", err, ticketResource)
	}

	kbResource, err := mcpCli.ReadResource(ctx, "rawdesk://kb/KB-QUIC-01")
	if err != nil || len(kbResource) == 0 || !strings.Contains(kbResource[0].Text, "WebTransport") {
		t.Fatalf("ReadResource rawdesk://kb/KB-QUIC-01 unexpected: err=%v res=%+v", err, kbResource)
	}

	promptRes, err := mcpCli.GetPrompt(ctx, "triage-incident", map[string]string{"code": "DESK-101"})
	if err != nil || len(promptRes.Messages) == 0 {
		t.Fatalf("GetPrompt triage-incident failed: err=%v res=%+v", err, promptRes)
	}

	// 2. Wire-standard TLS 1.3 QUIC HTTP/3 + Extended CONNECT WebTransport UDP datagrams
	h3Addr := desk.Protocol.HTTP3Addr()
	if h3Addr == "" {
		t.Fatal("expected active UDP HTTP/3 bind address")
	}
	h3Tr := quic.NewHTTP3Transport(desk.ClientTLS)
	defer h3Tr.Close()
	h3Client := &http.Client{Transport: h3Tr, Timeout: 5 * time.Second}

	h3Resp, err := h3Client.Get("https://" + h3Addr + RouteApiDeskStats())
	if err != nil {
		t.Fatalf("HTTP/3 GET /api/stats: %v", err)
	}
	h3Body, _ := io.ReadAll(h3Resp.Body)
	_ = h3Resp.Body.Close()
	if h3Resp.Proto != "HTTP/3.0" || !strings.Contains(string(h3Body), `"active_primitives":73`) {
		t.Fatalf("unexpected HTTP/3 response: proto=%s body=%s", h3Resp.Proto, string(h3Body))
	}

	wtSess, err := quic.DialWebTransport(ctx, "https://"+h3Addr+"/wt/live", desk.ClientTLS)
	if err != nil {
		t.Fatalf("DialWebTransport /wt/live: %v", err)
	}
	defer wtSess.Close()

	if err := wtSess.SendDatagram([]byte("ping")); err != nil {
		t.Fatalf("WebTransport SendDatagram: %v", err)
	}
	dgram, err := wtSess.ReceiveDatagram(ctx)
	if err != nil || !strings.HasPrefix(string(dgram), "rawdesk-wt:ping:") {
		t.Fatalf("WebTransport ReceiveDatagram = %q (err=%v)", string(dgram), err)
	}

	// 3. Shutdown app cleanly and verify binary file-format 3 compatibility with host /usr/bin/sqlite3
	sqlitePath := desk.Data.SQLitePath
	_ = wtSess.Close()
	_ = mcpCli.Close()
	ts.Close()
	if err := desk.Shutdown(ctx); err != nil {
		t.Fatalf("desk.Shutdown: %v", err)
	}

	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.CommandContext(ctx, sqliteBin, sqlitePath, "PRAGMA integrity_check; SELECT COUNT(*) FROM tickets;").CombinedOutput()
		if cmdErr != nil {
			t.Fatalf("system sqlite3 verification failed: %v\n%s", cmdErr, string(out))
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) < 2 || strings.TrimSpace(lines[0]) != "ok" || strings.TrimSpace(lines[1]) != "3" {
			t.Fatalf("unexpected system sqlite3 output: %q", string(out))
		}
	}
}

func TestRawDeskLSPDiagnosticsDefinitionAndCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	// 1. Verify primitives/lsp indexes examples/rawdesk with zero template/.env diagnostics and resolves route Go-to-Definition!
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	srv := lsp.NewServer()
	cli, stopLSP := lsp.ConnectPipe(ctx, srv)
	defer func() { _ = stopLSP() }()

	rootURI := lsp.PathToURI(wd)
	if _, err := cli.Initialize(ctx, lsp.InitializeParams{RootURI: rootURI}); err != nil {
		t.Fatalf("lsp Initialize: %v", err)
	}
	_ = cli.Initialized(ctx)

	wsViewPath := filepath.Join(wd, "resources", "views", "workspace.rawgo.html")
	wsViewBytes, err := os.ReadFile(wsViewPath)
	if err != nil {
		t.Fatalf("read workspace.rawgo.html: %v", err)
	}
	wsViewURI := lsp.PathToURI(wsViewPath)
	if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        wsViewURI,
		LanguageID: "rawgo-html",
		Version:    1,
		Text:       string(wsViewBytes),
	}); err != nil {
		t.Fatalf("DidOpen workspace.rawgo.html: %v", err)
	}

	viewDiag, err := cli.PullDiagnostics(ctx, wsViewURI)
	if err != nil {
		t.Fatalf("PullDiagnostics workspace.rawgo.html: %v", err)
	}
	if len(viewDiag.Items) != 0 {
		t.Fatalf("expected 0 LSP diagnostics on workspace.rawgo.html, got %+v", viewDiag.Items)
	}

	// Find cursor position inside `route "tickets.create"` and verify Go-to-Definition jumps to http.go!
	targetNeedle := `route "tickets.create"`
	needleIdx := strings.Index(string(wsViewBytes), targetNeedle)
	if needleIdx < 0 {
		t.Fatalf("could not find %q in workspace.rawgo.html", targetNeedle)
	}
	routePos := lsp.ByteOffsetToPosition(string(wsViewBytes), needleIdx+len(`route "`)+3)
	defs, err := cli.Definition(ctx, wsViewURI, routePos)
	if err != nil || len(defs) == 0 || !strings.HasSuffix(string(defs[0].URI), "/http.go") {
		t.Fatalf("expected Go-to-Definition on tickets.create to jump to http.go, got defs=%+v err=%v", defs, err)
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

	// 2. Verify CLI subcommands (selfcheck --json, stats --json, create-ticket, search-kb)
	var out, errBuf bytes.Buffer
	if code := runCLI([]string{"selfcheck", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("CLI selfcheck --json exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"status": "PASS"`) {
		t.Fatalf("unexpected CLI selfcheck output: %s", out.String())
	}

	cliDataDir := t.TempDir()
	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{
		"create-ticket",
		"-data-dir", cliDataDir,
		"-title", "QUIC UDP 8443 handshake blocked in staging",
		"-severity", "critical",
		"-component", "protocol",
		"-description", "Extended CONNECT WebTransport datagrams time out before h3 ALPN finishes.",
	}, &out, &errBuf); code != 0 {
		t.Fatalf("CLI create-ticket exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"KB-QUIC-01"`) {
		t.Fatalf("expected CLI create-ticket to triage against KB-QUIC-01, got: %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"stats", "-data-dir", cliDataDir, "-json"}, &out, &errBuf); code != 0 {
		t.Fatalf("CLI stats exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"triaged_tickets": 3`) {
		t.Fatalf("expected 3 triaged tickets in CLI stats, got: %s", out.String())
	}
}
