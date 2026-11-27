package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
)

func TestStandaloneShowcase_EndToEndBrowserAPIAndMFAWorkflows(t *testing.T) {
	srv, err := NewShowcaseServer(auth.TestPasswordHasher())
	if err != nil {
		t.Fatalf("NewShowcaseServer: %v", err)
	}
	handler := srv.Handler()

	// 1. Register a new admin account in tenant "acme"
	regBody, _ := json.Marshal(map[string]any{
		"tenant_id": "acme",
		"email":     "admin@acme.example",
		"password":  "StandaloneAdminPass!2026",
		"roles":     []string{"admin"},
	})
	reqReg := httptest.NewRequest(http.MethodPost, "/register", bytes.NewReader(regBody))
	wReg := httptest.NewRecorder()
	handler.ServeHTTP(wReg, reqReg)
	if wReg.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created on /register, got %d %s", wReg.Code, wReg.Body.String())
	}

	// 2. Retrieve verification challenge from inbox and verify email
	notif, ok := srv.Inbox.LastForTarget("admin@acme.example", auth.PurposeEmailVerification)
	if !ok {
		t.Fatalf("expected verification challenge in inbox")
	}
	verBody, _ := json.Marshal(map[string]any{"token": notif.RawToken})
	reqVer := httptest.NewRequest(http.MethodPost, "/verify-email", bytes.NewReader(verBody))
	wVer := httptest.NewRecorder()
	handler.ServeHTTP(wVer, reqVer)
	if wVer.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /verify-email, got %d %s", wVer.Code, wVer.Body.String())
	}

	// 3. Login with unsafe open-redirect return_to must be rejected (400)
	badLogin, _ := json.Marshal(map[string]any{
		"tenant_id":  "acme",
		"identifier": "admin@acme.example",
		"password":   "StandaloneAdminPass!2026",
		"return_to":  "//evil.example.com/phish",
	})
	reqBadLogin := httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(badLogin))
	wBadLogin := httptest.NewRecorder()
	handler.ServeHTTP(wBadLogin, reqBadLogin)
	if wBadLogin.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unsafe return_to, got %d", wBadLogin.Code)
	}

	// 4. Valid login establishes session cookie
	goodLogin, _ := json.Marshal(map[string]any{
		"tenant_id":  "acme",
		"identifier": "admin@acme.example",
		"password":   "StandaloneAdminPass!2026",
		"return_to":  "/projects",
	})
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(goodLogin))
	wLogin := httptest.NewRecorder()
	handler.ServeHTTP(wLogin, reqLogin)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /login, got %d %s", wLogin.Code, wLogin.Body.String())
	}
	sessionCookie := wLogin.Result().Cookies()[0]

	// 5. Access /admin/audit before MFA (AAL1) -> rejected with 403 Forbidden
	reqAuditAAL1 := httptest.NewRequest(http.MethodGet, "/admin/audit", nil)
	reqAuditAAL1.AddCookie(sessionCookie)
	wAuditAAL1 := httptest.NewRecorder()
	handler.ServeHTTP(wAuditAAL1, reqAuditAAL1)
	if wAuditAAL1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /admin/audit before MFA, got %d", wAuditAAL1.Code)
	}

	// 6. Enroll & Confirm MFA -> elevates session to AAL2
	reqEnroll := httptest.NewRequest(http.MethodPost, "/mfa/enroll", nil)
	reqEnroll.AddCookie(sessionCookie)
	wEnroll := httptest.NewRecorder()
	handler.ServeHTTP(wEnroll, reqEnroll)
	if wEnroll.Code != http.StatusOK {
		t.Fatalf("expected 200 on /mfa/enroll, got %d", wEnroll.Code)
	}
	var ticket auth.MFAEnrollmentTicket
	_ = json.Unmarshal(wEnroll.Body.Bytes(), &ticket)

	totpCode, _, _ := auth.GenerateTOTPCode(ticket.Secret, time.Now().UTC(), ticket.Period, ticket.Digits)
	confirmBody, _ := json.Marshal(map[string]any{"code": totpCode})
	reqConfirm := httptest.NewRequest(http.MethodPost, "/mfa/confirm", bytes.NewReader(confirmBody))
	reqConfirm.AddCookie(sessionCookie)
	wConfirm := httptest.NewRecorder()
	handler.ServeHTTP(wConfirm, reqConfirm)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("expected 200 on /mfa/confirm, got %d %s", wConfirm.Code, wConfirm.Body.String())
	}
	aal2Cookie := wConfirm.Result().Cookies()[0]

	// Now /admin/audit succeeds with 200 OK!
	reqAuditAAL2 := httptest.NewRequest(http.MethodGet, "/admin/audit", nil)
	reqAuditAAL2.AddCookie(aal2Cookie)
	wAuditAAL2 := httptest.NewRecorder()
	handler.ServeHTTP(wAuditAAL2, reqAuditAAL2)
	if wAuditAAL2.Code != http.StatusOK {
		t.Fatalf("expected 200 on /admin/audit with AAL2 session, got %d %s", wAuditAAL2.Code, wAuditAAL2.Body.String())
	}

	// 7. Issue scoped API key and call /api/projects with Bearer header
	keyBody, _ := json.Marshal(map[string]any{
		"name":   "ci-reader",
		"scopes": []string{"projects.read"},
	})
	reqKey := httptest.NewRequest(http.MethodPost, "/api/keys", bytes.NewReader(keyBody))
	reqKey.AddCookie(aal2Cookie)
	wKey := httptest.NewRecorder()
	handler.ServeHTTP(wKey, reqKey)
	if wKey.Code != http.StatusCreated {
		t.Fatalf("expected 201 on /api/keys, got %d", wKey.Code)
	}
	var issued auth.IssuedAPIKey
	_ = json.Unmarshal(wKey.Body.Bytes(), &issued)

	// Same tenant ("acme") succeeds
	reqProj := httptest.NewRequest(http.MethodGet, "/api/projects?tenant_id=acme", nil)
	reqProj.Header.Set("Authorization", "Bearer "+issued.RawKey)
	wProj := httptest.NewRecorder()
	handler.ServeHTTP(wProj, reqProj)
	if wProj.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/projects with Bearer key, got %d %s", wProj.Code, wProj.Body.String())
	}

	// Cross-tenant ("globex") is denied with 403 Forbidden
	reqCross := httptest.NewRequest(http.MethodGet, "/api/projects?tenant_id=globex", nil)
	reqCross.Header.Set("Authorization", "Bearer "+issued.RawKey)
	wCross := httptest.NewRecorder()
	handler.ServeHTTP(wCross, reqCross)
	if wCross.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-tenant /api/projects request, got %d", wCross.Code)
	}
}

func TestStandaloneShowcase_PasskeysOAuth2AndHeadlessChromeWebAuthn(t *testing.T) {
	srv, err := NewShowcaseServer(auth.TestPasswordHasher())
	if err != nil {
		t.Fatalf("NewShowcaseServer: %v", err)
	}

	// Verify OAuth2 providers JSON discovery endpoint
	wProv := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wProv, httptest.NewRequest(http.MethodGet, "/auth/oauth/providers", nil))
	if wProv.Code != http.StatusOK || !strings.Contains(wProv.Body.String(), `"github"`) || !strings.Contains(wProv.Body.String(), `"google"`) {
		t.Fatalf("expected github and google OAuth2 providers, got %d %s", wProv.Code, wProv.Body.String())
	}

	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(chromeBin); err != nil {
		t.Skip("Headless Chrome not installed on this host; skipping real browser CDP WebAuthn test")
	}

	// Bind showcase server on localhost:<ephemeralPort> so RPID="localhost" is valid in Chrome WebAuthn.
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("net.Listen localhost:0: %v", err)
	}
	httpSrv := &http.Server{Handler: srv.Handler()}
	go func() { _ = httpSrv.Serve(ln) }()
	defer func() { _ = httpSrv.Close() }()

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	baseURL := "http://localhost:" + port

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	userDataDir := t.TempDir()
	cmd := exec.CommandContext(ctx, chromeBin,
		"--headless=new",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--user-data-dir="+userDataDir,
		"--remote-debugging-port=0",
		"about:blank",
	)
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("StderrPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start headless Chrome: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	cdpHostPort := ""
	scanner := bufio.NewScanner(stderrPipe)
	wsReady := make(chan string, 1)
	go func() {
		for scanner.Scan() {
			line := scanner.Text()
			if idx := strings.Index(line, "ws://127.0.0.1:"); idx >= 0 {
				u, err := url.Parse(strings.TrimSpace(line[idx:]))
				if err == nil && u.Host != "" {
					select {
					case wsReady <- u.Host:
					default:
					}
					return
				}
			}
		}
	}()

	select {
	case cdpHostPort = <-wsReady:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Headless Chrome DevTools WebSocket port")
	}

	// Query /json/list to get the page target WebSocket URL
	var pageWSURL string
	for i := 0; i < 30; i++ {
		resp, err := http.Get("http://" + cdpHostPort + "/json/list")
		if err == nil {
			var targets []struct {
				Type                 string `json:"type"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&targets)
			_ = resp.Body.Close()
			for _, tgt := range targets {
				if tgt.Type == "page" && tgt.WebSocketDebuggerURL != "" {
					pageWSURL = tgt.WebSocketDebuggerURL
					break
				}
			}
			if pageWSURL != "" {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if pageWSURL == "" {
		t.Fatal("failed to locate page target in Chrome /json/list")
	}

	cdp, err := dialMinimalCDPWebSocket(pageWSURL)
	if err != nil {
		t.Fatalf("dialMinimalCDPWebSocket: %v", err)
	}
	defer cdp.Close()

	if _, err := cdp.Call(1, "Page.enable", map[string]any{}); err != nil {
		t.Fatalf("Page.enable: %v", err)
	}
	if _, err := cdp.Call(2, "WebAuthn.enable", map[string]any{"enableUI": false}); err != nil {
		t.Fatalf("WebAuthn.enable: %v", err)
	}
	if _, err := cdp.Call(3, "WebAuthn.addVirtualAuthenticator", map[string]any{
		"options": map[string]any{
			"protocol":                    "ctap2",
			"transport":                   "internal",
			"hasResidentKey":              true,
			"hasUserVerification":         true,
			"isUserVerified":              true,
			"automaticPresenceSimulation": true,
		},
	}); err != nil {
		t.Fatalf("WebAuthn.addVirtualAuthenticator: %v", err)
	}
	if _, err := cdp.Call(4, "Page.navigate", map[string]any{"url": baseURL + "/login"}); err != nil {
		t.Fatalf("Page.navigate: %v", err)
	}

	// Pre-create & verify account via srv.Authn so browser script can sign in, register passkey, sign out, and passkey-login!
	if _, err := srv.Authn.Register(ctx, auth.RegisterInput{
		TenantID:   "acme",
		Email:      "passkey-browser@acme.example",
		Password:   "BrowserPasskey!2026",
		Roles:      []string{"admin"},
		AutoVerify: true,
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	jsExpr := `(async () => {
		for (let i = 0; i < 50 && !window.__rawgoPasskeyClient; i++) {
			await new Promise(r => setTimeout(r, 50));
		}
		if (!window.__rawgoPasskeyClient) throw new Error('PasskeyClient module failed to load');
		const caps = await window.__rawgoPasskeyCapsPromise;

		// 1. Authenticate with password to establish initial session
		const loginRes = await fetch('/login', {
			method: 'POST',
			credentials: 'same-origin',
			headers: {'Content-Type': 'application/json'},
			body: JSON.stringify({
				tenant_id: 'acme',
				identifier: 'passkey-browser@acme.example',
				password: 'BrowserPasskey!2026',
				return_to: '/projects'
			})
		});
		if (!loginRes.ok) throw new Error('password login failed: ' + loginRes.status);

		// 2. Register real CTAP2 P-256 passkey via navigator.credentials.create + Go CBOR/COSE verifier!
		const regOut = await window.__rawgoPasskeyClient.registerPasskey({
			promotion: true,
			label: 'Chrome 156 Virtual Touch ID'
		});

		// 3. Log out to destroy session cookie
		await fetch('/logout', { method: 'POST', credentials: 'same-origin' });

		// 4. Sign back in passwordlessly using navigator.credentials.get!
		const pkLogin = await window.__rawgoPasskeyClient.signInWithPasskey({ tenantId: 'acme' });

		// 5. Access AAL2-gated /admin/audit endpoint using the passkey-established session!
		const auditRes = await fetch('/admin/audit', { credentials: 'same-origin' });
		const auditBody = await auditRes.json();

		return JSON.stringify({
			supported: caps.supported,
			credLabel: regOut.passkey.label,
			coseAlg: regOut.passkey.cose_alg,
			loginMethod: pkLogin.principal.method,
			assurance: pkLogin.principal.assurance,
			auditStatus: auditRes.status,
			auditOk: auditBody.audit_ok
		});
	})()`

	evalRes, err := cdp.Call(5, "Runtime.evaluate", map[string]any{
		"expression":    jsExpr,
		"awaitPromise":  true,
		"returnByValue": true,
	})
	if err != nil {
		t.Fatalf("Runtime.evaluate: %v", err)
	}

	var evalEnvelope struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails any `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(evalRes, &evalEnvelope); err != nil {
		t.Fatalf("unmarshal Runtime.evaluate result: %v (%s)", err, string(evalRes))
	}
	if evalEnvelope.ExceptionDetails != nil {
		t.Fatalf("Chrome JS exception during WebAuthn ceremony: %s", string(evalRes))
	}

	var outcomeJSON string
	if err := json.Unmarshal(evalEnvelope.Result.Value, &outcomeJSON); err != nil {
		t.Fatalf("unmarshal browser string value: %v (%s)", err, string(evalEnvelope.Result.Value))
	}
	var outcome struct {
		Supported   bool   `json:"supported"`
		CredLabel   string `json:"credLabel"`
		COSEAlg     int64  `json:"coseAlg"`
		LoginMethod string `json:"loginMethod"`
		Assurance   string `json:"assurance"`
		AuditStatus int    `json:"auditStatus"`
		AuditOk     bool   `json:"auditOk"`
	}
	if err := json.Unmarshal([]byte(outcomeJSON), &outcome); err != nil {
		t.Fatalf("unmarshal browser outcome JSON: %v (%s)", err, outcomeJSON)
	}
	if !outcome.Supported || outcome.CredLabel != "Chrome 156 Virtual Touch ID" || outcome.COSEAlg != -7 || outcome.LoginMethod != "passkey" || outcome.Assurance != "aal2" || outcome.AuditStatus != 200 || !outcome.AuditOk {
		t.Fatalf("unexpected Chrome WebAuthn end-to-end outcome: %+v", outcome)
	}
}

type minimalCDPConn struct {
	conn net.Conn
	br   *bufio.Reader
}

func dialMinimalCDPWebSocket(rawWSURL string) (*minimalCDPConn, error) {
	u, err := url.Parse(rawWSURL)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("tcp", u.Host, 5*time.Second)
	if err != nil {
		return nil, err
	}
	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		u.RequestURI(), u.Host, secKey)
	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		_ = conn.Close()
		return nil, fmt.Errorf("cdp ws upgrade failed: %q (%v)", statusLine, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		if line == "\r\n" {
			break
		}
	}
	h := sha1.Sum([]byte(secKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_ = h
	return &minimalCDPConn{conn: conn, br: br}, nil
}

func (c *minimalCDPConn) Close() {
	_ = c.conn.Close()
}

func (c *minimalCDPConn) Call(id int, method string, params map[string]any) (json.RawMessage, error) {
	_ = c.conn.SetDeadline(time.Now().Add(15 * time.Second))
	payload, err := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	if err != nil {
		return nil, err
	}
	if err := c.writeMaskedTextFrame(payload); err != nil {
		return nil, err
	}
	for {
		msg, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		var env struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(msg, &env); err != nil {
			continue
		}
		if env.ID == id {
			if env.Error != nil {
				return nil, fmt.Errorf("cdp error %d: %s", env.Error.Code, env.Error.Message)
			}
			return env.Result, nil
		}
	}
}

func (c *minimalCDPConn) writeMaskedTextFrame(data []byte) error {
	var header []byte
	header = append(header, 0x81) // FIN + text frame
	n := len(data)
	switch {
	case n < 126:
		header = append(header, 0x80|byte(n))
	case n <= 65535:
		header = append(header, 0x80|126, byte(n>>8), byte(n))
	default:
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		header = append(header, 0x80|127)
		header = append(header, b[:]...)
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	header = append(header, mask[:]...)
	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = data[i] ^ mask[i%4]
	}
	if _, err := c.conn.Write(header); err != nil {
		return err
	}
	_, err := c.conn.Write(masked)
	return err
}

func (c *minimalCDPConn) readFrame() ([]byte, error) {
	var b0b1 [2]byte
	if _, err := io.ReadFull(c.br, b0b1[:]); err != nil {
		return nil, err
	}
	length := uint64(b0b1[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	masked := (b0b1[1] & 0x80) != 0
	if masked {
		if _, err := io.ReadFull(c.br, mask[:]); err != nil {
			return nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return payload, nil
}
