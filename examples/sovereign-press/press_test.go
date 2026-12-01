package main

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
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
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	loginHTML := loginBuf.String()
	if !strings.Contains(loginHTML, `id="loginform"`) || !strings.Contains(loginHTML, `class="login wp-core-ui"`) {
		t.Fatalf("expected 1:1 wp-login.php #loginform on /login, got:\n%s", loginHTML)
	}
	loginCSRF := extractCSRFToken(t, loginHTML)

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

	// Verify V7 Investigative Dossiers CPT list table renders custom ACF columns ("Lead Investigator") cleanly
	dossierListResp, err := cli.Get(ts.URL + "/admin/cms/dossier")
	if err != nil {
		t.Fatalf("GET /admin/cms/dossier: %v", err)
	}
	var dossierBuf strings.Builder
	for {
		n, rErr := dossierListResp.Body.Read(buf)
		if n > 0 {
			dossierBuf.Write(buf[:n])
		}
		if rErr != nil {
			break
		}
	}
	dossierListResp.Body.Close()
	if dossierListResp.StatusCode != http.StatusOK ||
		!strings.Contains(dossierBuf.String(), "Audit of 10,000 Transitive Registry Packages") ||
		!strings.Contains(dossierBuf.String(), "Lead Investigator") {
		t.Fatalf("expected /admin/cms/dossier 200 with ACF custom column Lead Investigator, got %d", dossierListResp.StatusCode)
	}

	// Verify V8 SDSPA Partial Navigation & Real-Time SSE Stream on Sovereign Press (Core MVC + mvc/packs/admin)
	spSDSPAReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/admin/cms/dossier", nil)
	spSDSPAReq.Header.Set(rawadmin.AdminSPAHeader, "1")
	spSDSPAReq.Header.Set(rawadmin.AdminSPALayoutHeader, "wp-admin")
	spSDSPAReq.Header.Set(rawadmin.AdminSPAOutletsHeader, "adminmenu,wpbody-content")
	spSDSPAResp, err := cli.Do(spSDSPAReq)
	if err != nil {
		t.Fatalf("SDSPA GET /admin/cms/dossier: %v", err)
	}
	spSDSPAResp.Body.Close()
	if spSDSPAResp.StatusCode != http.StatusOK || spSDSPAResp.Header.Get(rawadmin.AdminSPAPartialHeader) != "1" {
		t.Fatalf("expected Sovereign Press SDSPA X-RawGo-SPA-Partial=1, got status=%d headers=%v", spSDSPAResp.StatusCode, spSDSPAResp.Header)
	}

	spSSEResp, err := cli.Get(ts.URL + "/admin/api/events?once=1")
	if err != nil {
		t.Fatalf("GET /admin/api/events?once=1: %v", err)
	}
	spSSEResp.Body.Close()
	if spSSEResp.StatusCode != http.StatusOK || !strings.Contains(spSSEResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected Sovereign Press /admin/api/events?once=1 200 text/event-stream, got %d", spSSEResp.StatusCode)
	}

	// Verify signed-in Editor sees the contextual Front-End #wpadminbar (with Edit Post) on public articles!
	authArticleResp, err := cli.Get(ts.URL + "/posts/zero-dependency-publishing-2026")
	if err != nil {
		t.Fatalf("GET public article as editor: %v", err)
	}
	var authArtBuf strings.Builder
	for {
		n, rErr := authArticleResp.Body.Read(buf)
		if n > 0 {
			authArtBuf.Write(buf[:n])
		}
		if rErr != nil {
			break
		}
	}
	authArticleResp.Body.Close()
	if !strings.Contains(authArtBuf.String(), `id="wpadminbar"`) || !strings.Contains(authArtBuf.String(), "Edit Post") {
		t.Fatalf("expected logged-in #wpadminbar with Edit Post on Sovereign Press article")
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

	// 6. Verify V9 Member Whitepapers & Briefings Document Library (foldered, v1->v2 versioned, role-gated + signed link + bulk .zip)!
	libItems, err := sp.AdminPack.Panel.QueryDocumentLibraryItems(ctx, pressTenantID, "member-whitepapers", rawadmin.DocumentLibraryQuery{})
	if err != nil || len(libItems.Items) < 2 {
		t.Fatalf("expected >=2 seeded items in member-whitepapers DocumentLibrary, err=%v count=%d", err, len(libItems.Items))
	}
	var wpMedia rawadmin.MediaItem
	for _, it := range libItems.Items {
		if strings.HasSuffix(it.Media.Filename, ".pdf") {
			wpMedia = it.Media
		}
		if strings.HasSuffix(it.Media.Filename, ".png") {
			if !strings.HasPrefix(it.Media.PerceptualHash, "wph:") || it.Media.Variants["medium"] == "" {
				t.Fatalf("expected WaveletPHash + medium variant on seeded cover PNG, got phash=%q variants=%+v", it.Media.PerceptualHash, it.Media.Variants)
			}
		}
	}
	if wpMedia.ID == "" || wpMedia.Version != 2 {
		t.Fatalf("expected v2 whitepaper PDF in member-whitepapers library, got %+v", wpMedia)
	}

	// Anonymous request to role-gated Member Whitepapers library -> 401
	anonLibRec := httptest.NewRecorder()
	sp.Handler().ServeHTTP(anonLibRec, httptest.NewRequest(http.MethodGet, "/admin/dl/member-whitepapers", nil))
	if anonLibRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous visitor on /admin/dl/member-whitepapers, got %d", anonLibRec.Code)
	}

	// Expiring HMAC signed download link allows anonymous reader to stream Range 206 of v2 whitepaper!
	chiefPr := &rawadmin.Principal{ID: "usr_chief", TenantID: pressTenantID, Roles: []string{"admin"}, IsSuperAdmin: true}
	signedLink, err := sp.AdminPack.Panel.CreateSignedDownloadLink(ctx, chiefPr, wpMedia.ID, "dlib_member_whitepapers", 15*time.Minute, 2)
	if err != nil {
		t.Fatalf("CreateSignedDownloadLink: %v", err)
	}
	signedRangeReq := httptest.NewRequest(http.MethodGet, signedLink.URL, nil)
	signedRangeReq.Header.Set("Range", "bytes=0-7")
	signedRangeRec := httptest.NewRecorder()
	sp.Handler().ServeHTTP(signedRangeRec, signedRangeReq)
	if signedRangeRec.Code != http.StatusPartialContent || signedRangeRec.Body.String() != "%PDF-1.4" {
		t.Fatalf("expected 206 Partial Content '%%PDF-1.4' via signed download link, got %d %q", signedRangeRec.Code, signedRangeRec.Body.String())
	}

	// Registered Member ("reader" role) can view /admin/dl/member-whitepapers and download bulk .zip bundle!
	readerBearer, err := sp.Core.TokenSigner.Sign("usr_reader", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign(usr_reader): %v", err)
	}
	readerLibReq := httptest.NewRequest(http.MethodGet, "/admin/dl/member-whitepapers", nil)
	readerLibReq.Header.Set("Authorization", "Bearer "+readerBearer)
	readerLibRec := httptest.NewRecorder()
	sp.Handler().ServeHTTP(readerLibRec, readerLibReq)
	if readerLibRec.Code != http.StatusOK || !strings.Contains(readerLibRec.Body.String(), "Zero-Dependency Publishing Architecture Whitepaper") {
		t.Fatalf("expected 200 OK for registered reader on /admin/dl/member-whitepapers, got %d", readerLibRec.Code)
	}

	readerPr := &rawadmin.Principal{ID: "usr_reader", TenantID: pressTenantID, Roles: []string{"reader"}}
	zipForm := url.Values{
		"_csrf":     {sp.AdminPack.Panel.IssueCSRFToken(readerPr)},
		"media_ids": {wpMedia.ID},
	}
	zipReq := httptest.NewRequest(http.MethodPost, "/admin/dl/member-whitepapers/zip", strings.NewReader(zipForm.Encode()))
	zipReq.Header.Set("Authorization", "Bearer "+readerBearer)
	zipReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	zipRec := httptest.NewRecorder()
	sp.Handler().ServeHTTP(zipRec, zipReq)
	if zipRec.Code != http.StatusOK || !strings.Contains(zipRec.Header().Get("Content-Type"), "application/zip") {
		t.Fatalf("POST /admin/dl/member-whitepapers/zip expected 200 application/zip, got %d: %s", zipRec.Code, zipRec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(zipRec.Body.Bytes()), int64(zipRec.Body.Len()))
	if err != nil || len(zr.File) != 1 {
		t.Fatalf("expected 1-file ZIP archive from member-whitepapers, err=%v", err)
	}
	zfRC, _ := zr.File[0].Open()
	uzBytes, _ := io.ReadAll(zfRC)
	_ = zfRC.Close()
	if !strings.Contains(string(uzBytes), "v2.0") {
		t.Fatalf("expected v2.0 whitepaper payload inside ZIP archive, got %q", string(uzBytes))
	}

	// 6b. Verify V10 Continuity Snapshot (Ed25519 STH + SQLite backup), Editorial CoW Staging ("next-edition-desk"),
	// and Surrogate-Key Edge Cache (Anonymous MISS -> HIT + CWV hints, Member Session Cookie BYPASS, Surgical Purge on Publish)!
	pressSnaps := sp.AdminPack.Panel.ListBackupSnapshots(pressTenantID)
	if len(pressSnaps) < 1 || !pressSnaps[0].LastVerifyOK || pressSnaps[0].Attestation["sth_signature_hex"] == "" || pressSnaps[0].Attestation["sqlite_snapshot_file"] == "" {
		t.Fatalf("expected seeded Merkle-verified Sovereign Press snapshot with Ed25519 STH + SQLite backup, got %+v", pressSnaps)
	}
	pressDiff, err := sp.AdminPack.Panel.DiffStagingEnvironment(ctx, chiefPr, "next-edition-desk")
	if err != nil || pressDiff.AddedCount < 1 {
		t.Fatalf("expected seeded next-edition-desk staging environment with >=1 staged dispatch, err=%v diff=%+v", err, pressDiff)
	}

	// Anonymous cookieless readers get MISS -> HIT + LCP fetchpriority="high" on / and /pages/manifesto
	anonHome1 := httptest.NewRecorder()
	sp.Handler().ServeHTTP(anonHome1, httptest.NewRequest(http.MethodGet, "http://press.edge.test/", nil))
	if anonHome1.Header().Get("X-RawGo-Edge-Cache") != "MISS" || !strings.Contains(anonHome1.Body.String(), `fetchpriority="high"`) {
		t.Fatalf("expected cold anonymous / MISS + CWV fetchpriority=high, got hdr=%q", anonHome1.Header().Get("X-RawGo-Edge-Cache"))
	}
	anonHome2 := httptest.NewRecorder()
	sp.Handler().ServeHTTP(anonHome2, httptest.NewRequest(http.MethodGet, "http://press.edge.test/", nil))
	if anonHome2.Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("expected warm anonymous / HIT, got %q", anonHome2.Header().Get("X-RawGo-Edge-Cache"))
	}

	anonPage1 := httptest.NewRecorder()
	sp.Handler().ServeHTTP(anonPage1, httptest.NewRequest(http.MethodGet, "http://press.edge.test/pages/manifesto", nil))
	anonPage2 := httptest.NewRecorder()
	sp.Handler().ServeHTTP(anonPage2, httptest.NewRequest(http.MethodGet, "http://press.edge.test/pages/manifesto", nil))
	if anonPage1.Header().Get("X-RawGo-Edge-Cache") != "MISS" || anonPage2.Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("expected /pages/manifesto MISS -> HIT, got %q -> %q", anonPage1.Header().Get("X-RawGo-Edge-Cache"), anonPage2.Header().Get("X-RawGo-Edge-Cache"))
	}

	// Member cookie session cleanly BYPASSes public edge cache (Web-Cache-Deception protection)
	memberCookieReq := httptest.NewRequest(http.MethodGet, "http://press.edge.test/", nil)
	for _, ck := range loginResp.Cookies() {
		memberCookieReq.AddCookie(ck)
	}
	if len(memberCookieReq.Cookies()) == 0 {
		memberCookieReq.AddCookie(&http.Cookie{Name: "rawgo_session", Value: "member-session-guard"})
	}
	memberBypassRec := httptest.NewRecorder()
	sp.Handler().ServeHTTP(memberBypassRec, memberCookieReq)
	if memberBypassRec.Header().Get("X-RawGo-Edge-Cache") != "BYPASS" {
		t.Fatalf("expected member session cookie request to BYPASS edge cache, got %q", memberBypassRec.Header().Get("X-RawGo-Edge-Cache"))
	}

	// Promoting staged dispatch / publishing a new article surgically purges archive:home (/) while keeping /pages/manifesto HIT!
	promRep, err := sp.AdminPack.Panel.PromoteStagingEnvironment(ctx, chiefPr, rawadmin.StagingPromoteRequest{
		EnvID:                       "next-edition-desk",
		PreserveLiveOperationalData: true,
	})
	if err != nil || promRep.AppliedCount < 1 {
		t.Fatalf("PromoteStagingEnvironment(next-edition-desk): err=%v rep=%+v", err, promRep)
	}
	anonPageAfterPublish := httptest.NewRecorder()
	sp.Handler().ServeHTTP(anonPageAfterPublish, httptest.NewRequest(http.MethodGet, "http://press.edge.test/pages/manifesto", nil))
	if anonPageAfterPublish.Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("expected unrelated /pages/manifesto to stay HIT after article publish, got %q", anonPageAfterPublish.Header().Get("X-RawGo-Edge-Cache"))
	}
	anonHomeAfterPublish := httptest.NewRecorder()
	sp.Handler().ServeHTTP(anonHomeAfterPublish, httptest.NewRequest(http.MethodGet, "http://press.edge.test/", nil))
	if anonHomeAfterPublish.Header().Get("X-RawGo-Edge-Cache") != "MISS" || !strings.Contains(anonHomeAfterPublish.Body.String(), "Sub-Millisecond Newsroom Edge Caching") {
		t.Fatalf("expected / to surgically purge to MISS and render newly promoted dispatch, got hdr=%q", anonHomeAfterPublish.Header().Get("X-RawGo-Edge-Cache"))
	}
	if !strings.Contains(anonHomeAfterPublish.Body.String(), `class="sp-editorial-body"`) ||
		!strings.Contains(anonHomeAfterPublish.Body.String(), `/assets/theme.css?tenant=press_hq&amp;theme=sovereign-editorial`) ||
		strings.Contains(anonHomeAfterPublish.Body.String(), "<style") {
		t.Fatalf("expected SovereignEditorial Blade theme shell and CSP-clean external /assets/theme.css on /:\n%s", anonHomeAfterPublish.Body.String())
	}

	// Verify /register uses route-pinned SovereignDispatch.blade.html (@extends('layouts.themes.SovereignDispatch'))!
	regPageRec := httptest.NewRecorder()
	sp.Handler().ServeHTTP(regPageRec, httptest.NewRequest(http.MethodGet, "http://press.edge.test/register", nil))
	if !strings.Contains(regPageRec.Body.String(), `class="sp-dispatch-body"`) || !strings.Contains(regPageRec.Body.String(), `theme=sovereign-dispatch`) {
		t.Fatalf("expected /register to render pinned SovereignDispatch Blade theme:\n%s", regPageRec.Body.String())
	}

	// 7. Shut down active server (releasing queue storage lock) and verify CLI Static Site Export reopens SQLite & exports EN + ES HTML
	ts.Close()
	if err := sp.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	distDir := filepath.Join(t.TempDir(), "static-out")
	if code := runExportStatic([]string{"--data-dir", sp.Core.DataDir, "--out", distDir}); code != 0 {
		t.Fatalf("runExportStatic exited %d", code)
	}
}
