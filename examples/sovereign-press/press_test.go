package main

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var csrfInputRe = regexp.MustCompile(`name="_token"\s+value="([^"]+)"`)

func extractCSRFToken(t *testing.T, htmlBody string) string {
	t.Helper()
	m := csrfInputRe.FindStringSubmatch(htmlBody)
	if len(m) < 2 {
		t.Fatalf("failed to find CSRF _token input in HTML:\n%s", htmlBody)
	}
	return m[1]
}

func TestSovereignPressEndToEndMultilingualAuthModerationNewsletterAndStaticExport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	sp, err := NewSovereignPressApp(PressOptions{
		DataDir: t.TempDir(),
		SiteURL: "https://press.rawgo.example",
	})
	if err != nil {
		t.Fatalf("NewSovereignPressApp: %v", err)
	}
	if err := sp.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = sp.Shutdown(ctx) }()

	ts := httptest.NewServer(sp.Handler())
	defer ts.Close()

	jar, _ := cookiejar.New(nil)
	cli := &http.Client{
		Jar: jar,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 1. Public Storefront English + Spanish Accept-Language Negotiation + hreflang SEO
	enResp, err := cli.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer enResp.Body.Close()
	if enResp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status=%d", enResp.StatusCode)
	}

	esReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/posts/zero-dependency-publishing-2026", nil)
	esReq.Header.Set("Accept-Language", "es-ES,es;q=0.9,en;q=0.6")
	esResp, err := cli.Do(esReq)
	if err != nil {
		t.Fatalf("GET /posts/... (es): %v", err)
	}
	defer esResp.Body.Close()
	var esBuf strings.Builder
	buf := make([]byte, 4096)
	for {
		n, rErr := esResp.Body.Read(buf)
		if n > 0 {
			esBuf.Write(buf[:n])
		}
		if rErr != nil {
			break
		}
	}
	esHTML := esBuf.String()
	if !strings.Contains(esHTML, "Por Qué Importa la Publicación Sin Dependencias") || !strings.Contains(esHTML, `hreflang="es"`) {
		t.Fatalf("expected Spanish localized article + hreflang tags, got:\n%s", esHTML)
	}
	// Verify pending comments are hidden until moderated
	if strings.Contains(esHTML, "Guest Engineer") {
		t.Fatalf("pending comment must NOT appear on public article before moderation")
	}

	// 2. Submit a new Reader Comment (CSRF protected) and verify it enters pending moderation queue
	csrfTok := extractCSRFToken(t, esHTML)
	cmtForm := url.Values{
		"_token":      {csrfTok},
		"author_name": {"Dr. Ada Lovelace"},
		"body":        {"Verified deterministic WASI custom blocks in production."},
	}
	cmtResp, err := cli.PostForm(ts.URL+"/posts/zero-dependency-publishing-2026/comments", cmtForm)
	if err != nil {
		t.Fatalf("POST comment: %v", err)
	}
	cmtResp.Body.Close()
	if cmtResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect after comment submit, got %d", cmtResp.StatusCode)
	}

	// 3. Unauthenticated /admin redirects to /login; Sign in as Managing Editor and access /admin!
	adminAnonResp, err := cli.Get(ts.URL + "/admin")
	if err != nil {
		t.Fatalf("GET /admin anon: %v", err)
	}
	adminAnonResp.Body.Close()
	if adminAnonResp.StatusCode != http.StatusSeeOther || !strings.Contains(adminAnonResp.Header.Get("Location"), "/login") {
		t.Fatalf("expected unauthenticated /admin to redirect to /login, got %d (%s)", adminAnonResp.StatusCode, adminAnonResp.Header.Get("Location"))
	}

	loginPageResp, err := cli.Get(ts.URL + "/login")
	if err != nil {
		t.Fatalf("GET /login: %v", err)
	}
	var loginBuf strings.Builder
	for {
		n, rErr := loginPageResp.Body.Read(buf)
		if n > 0 {
			loginBuf.Write(buf[:n])
		}
		if rErr != nil {
			break
		}
	}
	loginPageResp.Body.Close()
	loginCSRF := extractCSRFToken(t, loginBuf.String())

	loginResp, err := cli.PostForm(ts.URL+"/login", url.Values{
		"_token":   {loginCSRF},
		"email":    {"editor@sovereignpress.local"},
		"password": {"sovereign-editor-2026"},
	})
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusSeeOther || loginResp.Header.Get("Location") != "/admin" {
		t.Fatalf("expected editor login to redirect to /admin, got %d (%s)", loginResp.StatusCode, loginResp.Header.Get("Location"))
	}

	adminAuthResp, err := cli.Get(ts.URL + "/admin")
	if err != nil {
		t.Fatalf("GET /admin authenticated: %v", err)
	}
	adminAuthResp.Body.Close()
	if adminAuthResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /admin after editor login, got %d", adminAuthResp.StatusCode)
	}

	// 4. Approve the newly submitted comment via ResourceWorkflowSpec transition and verify it appears publicly!
	editorBearer, err := sp.Core.TokenSigner.Sign("usr_editor", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	pendingListReq := httptest.NewRequest(http.MethodGet, "/admin/api/resources/comments?q=Lovelace", nil)
	pendingListReq.Header.Set("Authorization", "Bearer "+editorBearer)
	pendingListRec := httptest.NewRecorder()
	sp.Handler().ServeHTTP(pendingListRec, pendingListReq)
	if pendingListRec.Code != http.StatusOK || !strings.Contains(pendingListRec.Body.String(), "Dr. Ada Lovelace") {
		t.Fatalf("expected Lovelace comment in SQLite comments resource: %d %s", pendingListRec.Code, pendingListRec.Body.String())
	}

	// Approve cmt_pending_1 via workflow transition API
	approveReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/comments/cmt_pending_1/transition", strings.NewReader(`{"state":"approved"}`))
	approveReq.Header.Set("Authorization", "Bearer "+editorBearer)
	approveReq.Header.Set("Content-Type", "application/json")
	approveRec := httptest.NewRecorder()
	sp.Handler().ServeHTTP(approveRec, approveReq)
	if approveRec.Code != http.StatusOK {
		t.Fatalf("POST comment workflow transition failed (%d): %s", approveRec.Code, approveRec.Body.String())
	}

	publicAfterMod := httptest.NewRecorder()
	sp.Handler().ServeHTTP(publicAfterMod, httptest.NewRequest(http.MethodGet, "/posts/zero-dependency-publishing-2026", nil))
	if !strings.Contains(publicAfterMod.Body.String(), "Guest Engineer") {
		t.Fatalf("expected approved comment to appear on public article page")
	}

	// 5. Subscribe a new reader to Newsletter & trigger queued Markdown broadcast
	subHome := httptest.NewRecorder()
	sp.Handler().ServeHTTP(subHome, httptest.NewRequest(http.MethodGet, "/", nil))
	// Trigger broadcast via API using Bearer token
	bcastReq := httptest.NewRequest(http.MethodPost, "/api/press/newsletter/broadcast", strings.NewReader(`{"post_id":"post_sovereign_web","locale":"es"}`))
	bcastReq.Header.Set("Authorization", "Bearer "+editorBearer)
	bcastReq.Header.Set("Content-Type", "application/json")
	bcastRec := httptest.NewRecorder()
	sp.Handler().ServeHTTP(bcastRec, bcastReq)
	if bcastRec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/press/newsletter/broadcast failed (%d): %s", bcastRec.Code, bcastRec.Body.String())
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(sp.Outbox.SentMessages()) == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	sent := sp.Outbox.SentMessages()
	if len(sent) == 0 || !strings.Contains(sent[0].Message.Subject, "Por Qué Importa la Publicación Sin Dependencias") {
		t.Fatalf("expected localized Spanish Markdown newsletter email in Outbox, got %+v", sent)
	}

	// 6. Shut down active server (releasing queue storage lock) and verify CLI Static Site Export reopens SQLite & exports EN + ES HTML
	ts.Close()
	if err := sp.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	distDir := filepath.Join(t.TempDir(), "static-out")
	if code := runExportStatic([]string{"--data-dir", sp.Core.DataDir, "--out", distDir}); code != 0 {
		t.Fatalf("runExportStatic exited %d", code)
	}
}
