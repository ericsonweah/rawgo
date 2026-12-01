package admin_test

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV21NativeLoginMediaMultiUploadDateArchivesPostNavAndRSSParity(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	// -------------------------------------------------------------------------
	// 1. Native Login, Registration, Single-Use Password Reset & Session Epoch (`wp-login.php`)
	// -------------------------------------------------------------------------
	authPanel, err := admin.New(admin.Config{
		DataDir:    dataDir,
		BrandTitle: "RawGo Journal",
		SiteURL:    "https://journal.rawgo.dev",
		LoginURL:   "/admin/login",
		CSRFSecret: []byte("v21-wp-login-csrf-secret-key-2026"),
	})
	if err != nil {
		t.Fatalf("admin.New authPanel: %v", err)
	}
	bootAdmin := &admin.Principal{ID: "boot", Name: "Bootstrap Admin", Roles: []string{"administrator"}, IsSuperAdmin: true}

	// Unauthenticated GET /admin redirects to /admin/login
	unauthRec := httptest.NewRecorder()
	authPanel.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if unauthRec.Code != http.StatusSeeOther || unauthRec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("expected unauthenticated GET /admin -> 303 /admin/login, got %d Location=%q", unauthRec.Code, unauthRec.Header().Get("Location"))
	}

	// Strict CSP & autofill attributes on /admin/login and /admin/login?action=lostpassword
	for _, loginPath := range []string{"/admin/login", "/admin/wp-login", "/admin/login?action=lostpassword"} {
		rec := httptest.NewRecorder()
		authPanel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, loginPath, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", loginPath, rec.Code)
		}
		csp := rec.Header().Get("Content-Security-Policy")
		body := rec.Body.String()
		if !strings.Contains(csp, "script-src 'self'") || strings.Contains(body, " style=") || strings.Contains(body, " onclick=") {
			t.Fatalf("%s failed strict CSP audit", loginPath)
		}
	}
	loginPageRec := httptest.NewRecorder()
	authPanel.ServeHTTP(loginPageRec, httptest.NewRequest(http.MethodGet, "/admin/login", nil))
	for _, needle := range []string{
		`id="loginform"`,
		`autocomplete="username"`,
		`autocomplete="current-password"`,
		`data-rg-toggle-pw="user_pass"`,
		`id="rememberme"`,
		`id="language-switcher"`,
		`Go to RawGo Journal`,
	} {
		if !strings.Contains(loginPageRec.Body.String(), needle) {
			t.Fatalf("/admin/login missing %q", needle)
		}
	}

	// Registration blocked by default when UsersCanRegister == false
	regDisabledRec := httptest.NewRecorder()
	authPanel.ServeHTTP(regDisabledRec, httptest.NewRequest(http.MethodGet, "/admin/login?action=register", nil))
	if regDisabledRec.Code != http.StatusSeeOther || !strings.Contains(regDisabledRec.Header().Get("Location"), "registration=disabled") {
		t.Fatalf("expected registration disabled redirect, got %d %q", regDisabledRec.Code, regDisabledRec.Header().Get("Location"))
	}

	// Enable Anyone can register in General Settings (with DefaultRole="author")
	genCfg := authPanel.GetGeneralSettings("")
	genCfg.UsersCanRegister = true
	genCfg.DefaultRole = "author"
	if _, err := authPanel.SaveGeneralSettings(ctx, bootAdmin, genCfg); err != nil {
		t.Fatalf("SaveGeneralSettings enable registration: %v", err)
	}

	pubCSRF := authPanel.IssuePublicAuthCSRFToken()
	regForm := url.Values{
		"_csrf":      {pubCSRF},
		"user_login": {"ken_thompson"},
		"user_email": {"ken@rawgo.dev"},
		"user_pass":  {"UnixPipe#1973!Secure"},
	}
	regReq := httptest.NewRequest(http.MethodPost, "/admin/login?action=register", strings.NewReader(regForm.Encode()))
	regReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	regRec := httptest.NewRecorder()
	authPanel.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusSeeOther || !strings.Contains(regRec.Header().Get("Location"), "registered=true") {
		t.Fatalf("POST /admin/login?action=register expected 303 registered=true, got %d body=%s", regRec.Code, regRec.Body.String())
	}

	// Sign in via POST /admin/login -> receive HttpOnly rg_admin_session cookie
	signInForm := url.Values{
		"_csrf":       {pubCSRF},
		"log":         {"ken-thompson"},
		"pwd":         {"UnixPipe#1973!Secure"},
		"rememberme":  {"forever"},
		"redirect_to": {"/admin/profile"},
	}
	signInReq := httptest.NewRequest(http.MethodPost, "/admin/login", strings.NewReader(signInForm.Encode()))
	signInReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	signInRec := httptest.NewRecorder()
	authPanel.ServeHTTP(signInRec, signInReq)
	if signInRec.Code != http.StatusSeeOther || signInRec.Header().Get("Location") != "/admin/profile" {
		t.Fatalf("POST /admin/login expected 303 /admin/profile, got %d Location=%q", signInRec.Code, signInRec.Header().Get("Location"))
	}
	var sessionCookie *http.Cookie
	for _, ck := range signInRec.Result().Cookies() {
		if ck.Name == "rg_admin_session" {
			sessionCookie = ck
			break
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly || sessionCookie.Value == "" {
		t.Fatalf("expected HttpOnly rg_admin_session cookie, got %+v", sessionCookie)
	}

	// Authenticated GET /admin/profile succeeds using ONLY rg_admin_session cookie!
	authedProfileReq := httptest.NewRequest(http.MethodGet, "/admin/profile", nil)
	authedProfileReq.AddCookie(sessionCookie)
	authedProfileRec := httptest.NewRecorder()
	authPanel.ServeHTTP(authedProfileRec, authedProfileReq)
	assertStrictCSPAndAccessibleHTML(t, "/admin/profile (cookie session)", authedProfileRec)

	// Single-use Password Reset (`?action=rp`): resets password, bumps SessionEpoch (revoking old cookie!), and rejects replay!
	resetKey, resetLogin, found, err := authPanel.IssuePasswordResetToken(ctx, "", "ken@rawgo.dev", "203.0.113.9")
	if err != nil || !found || resetKey == "" || resetLogin != "ken-thompson" {
		t.Fatalf("IssuePasswordResetToken failed: key=%q login=%q found=%v err=%v", resetKey, resetLogin, found, err)
	}
	rpGetRec := httptest.NewRecorder()
	authPanel.ServeHTTP(rpGetRec, httptest.NewRequest(http.MethodGet, "/admin/login?action=rp&login="+url.QueryEscape(resetLogin)+"&key="+url.QueryEscape(resetKey), nil))
	if rpGetRec.Code != http.StatusOK || !strings.Contains(rpGetRec.Body.String(), `id="resetpassform"`) {
		t.Fatalf("GET /admin/login?action=rp expected 200 resetpassform, got %d", rpGetRec.Code)
	}

	rpPostForm := url.Values{
		"_csrf":    {pubCSRF},
		"rp_login": {resetLogin},
		"rp_key":   {resetKey},
		"pass1":    {"Plan9FromBellLabs#2026!"},
	}
	rpPostReq := httptest.NewRequest(http.MethodPost, "/admin/login?action=rp", strings.NewReader(rpPostForm.Encode()))
	rpPostReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rpPostRec := httptest.NewRecorder()
	authPanel.ServeHTTP(rpPostRec, rpPostReq)
	if rpPostRec.Code != http.StatusSeeOther || !strings.Contains(rpPostRec.Header().Get("Location"), "reset=true") {
		t.Fatalf("POST /admin/login?action=rp expected 303 reset=true, got %d", rpPostRec.Code)
	}

	// Old session cookie is now rejected because SessionEpoch incremented on password reset!
	staleReq := httptest.NewRequest(http.MethodGet, "/admin/profile", nil)
	staleReq.AddCookie(sessionCookie)
	staleRec := httptest.NewRecorder()
	authPanel.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusSeeOther {
		t.Fatalf("expected stale pre-reset session cookie to be rejected with 303, got %d", staleRec.Code)
	}

	// Replaying the exact same reset key a second time is rejected!
	replayRec := httptest.NewRecorder()
	authPanel.ServeHTTP(replayRec, httptest.NewRequest(http.MethodGet, "/admin/login?action=rp&login="+url.QueryEscape(resetLogin)+"&key="+url.QueryEscape(resetKey), nil))
	if replayRec.Code != http.StatusSeeOther || !strings.Contains(replayRec.Header().Get("Location"), "error=invalidkey") {
		t.Fatalf("expected replayed reset key to be rejected with error=invalidkey, got %d Location=%q", replayRec.Code, replayRec.Header().Get("Location"))
	}

	// -------------------------------------------------------------------------
	// 2. Media -> Add New Media Multi-File Uploader (`media-new.php`)
	// -------------------------------------------------------------------------
	panel, err := admin.New(admin.Config{
		DataDir: t.TempDir(),
		SiteURL: "https://journal.rawgo.dev",
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return bootAdmin, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	csrf := panel.IssueCSRFToken(bootAdmin)

	for _, mPath := range []string{"/admin/media/new", "/admin/media-new", "/admin/media/new?browser-uploader=1"} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, mPath, nil))
		assertStrictCSPAndAccessibleHTML(t, mPath, rec)
	}
	mediaNewGetRec := httptest.NewRecorder()
	panel.ServeHTTP(mediaNewGetRec, httptest.NewRequest(http.MethodGet, "/admin/media/new", nil))
	for _, needle := range []string{
		`Upload New Media`,
		`id="drag-drop-area"`,
		`Drop files to upload`,
		`Maximum upload file size:`,
		`href="/admin/media/new"`,
	} {
		if !strings.Contains(mediaNewGetRec.Body.String(), needle) {
			t.Fatalf("/admin/media/new missing %q", needle)
		}
	}

	onePxPNG := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("_csrf", csrf)
	for _, fname := range []string{"diagram-alpha.png", "diagram-beta.png"} {
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Disposition", `form-data; name="files"; filename="`+fname+`"`)
		hdr.Set("Content-Type", "image/png")
		pw, cErr := mw.CreatePart(hdr)
		if cErr != nil {
			t.Fatalf("CreatePart: %v", cErr)
		}
		_, _ = pw.Write(onePxPNG)
	}
	_ = mw.Close()

	multiUpReq := httptest.NewRequest(http.MethodPost, "/admin/media/new", &mpBuf)
	multiUpReq.Header.Set("Content-Type", mw.FormDataContentType())
	multiUpRec := httptest.NewRecorder()
	panel.ServeHTTP(multiUpRec, multiUpReq)
	assertStrictCSPAndAccessibleHTML(t, "POST /admin/media/new", multiUpRec)
	multiUpHTML := multiUpRec.Body.String()
	for _, needle := range []string{
		`Uploaded 2 media file(s).`,
		`diagram-alpha.png`,
		`diagram-beta.png`,
		`Copy URL to clipboard`,
		`data-rg-copy-url=`,
	} {
		if !strings.Contains(multiUpHTML, needle) {
			t.Fatalf("multi-file upload result missing %q", needle)
		}
	}

	// -------------------------------------------------------------------------
	// 3. Public Date Archives (`/YYYY/`, `/YYYY/MM/`), Prev/Next Post Nav & Feed Settings
	// -------------------------------------------------------------------------
	t2025 := time.Date(2025, time.June, 15, 12, 0, 0, 0, time.UTC)
	tOct26 := time.Date(2026, time.October, 10, 12, 0, 0, 0, time.UTC)
	tNov26 := time.Date(2026, time.November, 20, 12, 0, 0, 0, time.UTC)
	stickyTrue := true

	post1, err := panel.SaveContent(ctx, bootAdmin, "post", "", admin.ContentInput{
		Title:       "Genesis Kernel Notes",
		Slug:        "genesis-kernel-notes",
		Status:      admin.StatusPublished,
		PublishAt:   &t2025,
		Excerpt:     "Short summary one.",
		Blocks:      []admin.ContentBlock{{Type: "paragraph", Text: "Full body paragraph of post one."}},
	})
	if err != nil {
		t.Fatalf("SaveContent post1: %v", err)
	}
	// Ensure PublishedAt matches our explicit historical timestamp for deterministic date-archive tests
	_, _ = panel.TransitionContent(ctx, bootAdmin, "post", post1.ID, admin.StatusPublished, &t2025)

	post2, err := panel.SaveContent(ctx, bootAdmin, "post", "", admin.ContentInput{
		Title:     "October Memory Allocator",
		Slug:      "october-memory-allocator",
		Status:    admin.StatusPublished,
		PublishAt: &tOct26,
		Excerpt:   "Short summary two.",
		Blocks:    []admin.ContentBlock{{Type: "paragraph", Text: "Full body paragraph of post two."}},
	})
	if err != nil {
		t.Fatalf("SaveContent post2: %v", err)
	}

	post3, err := panel.SaveContent(ctx, bootAdmin, "post", "", admin.ContentInput{
		Title:     "November Sticky Release",
		Slug:      "november-sticky-release",
		Status:    admin.StatusPublished,
		PublishAt: &tNov26,
		Sticky:    &stickyTrue,
		Excerpt:   "Short summary three.",
		Blocks:    []admin.ContentBlock{{Type: "paragraph", Text: "Full body paragraph of post three UNIQUE_FULL_BODY_MARKER."}},
	})
	if err != nil {
		t.Fatalf("SaveContent post3: %v", err)
	}
	_ = post3

	// Add Archives widget to primary-sidebar so PublicSiteHandler renders monthly archive links
	if _, err := panel.AddWidgetInstance(ctx, bootAdmin, "primary-sidebar", "archives", "Archives", "", 5, ""); err != nil {
		t.Fatalf("AddWidgetInstance archives: %v", err)
	}

	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://journal.rawgo.dev"})

	// Blog index shows Sticky badge + clean /YYYY/MM Archives widget links
	homeRec := httptest.NewRecorder()
	pubSite.ServeHTTP(homeRec, httptest.NewRequest(http.MethodGet, "/", nil))
	homeHTML := homeRec.Body.String()
	for _, needle := range []string{
		`class="wp-sticky-badge">Featured</span>`,
		`href="/2026/11"`,
		`November 2026 (1)`,
	} {
		if !strings.Contains(homeHTML, needle) {
			t.Fatalf("Public home missing %q", needle)
		}
	}

	// Year archive GET /2026 includes Oct & Nov 2026 posts in <main>, excludes 2025 post
	yrRec := httptest.NewRecorder()
	pubSite.ServeHTTP(yrRec, httptest.NewRequest(http.MethodGet, "/2026", nil))
	yrMain, _, _ := strings.Cut(yrRec.Body.String(), "</main>")
	if yrRec.Code != http.StatusOK ||
		!strings.Contains(yrMain, "2 published post(s) in 2026") ||
		!strings.Contains(yrMain, "October Memory Allocator") ||
		!strings.Contains(yrMain, "November Sticky Release") ||
		strings.Contains(yrMain, "Genesis Kernel Notes") {
		t.Fatalf("unexpected GET /2026 archive output:\n%s", yrMain)
	}

	// Month archive GET /2026/11 includes ONLY November Sticky Release in <main>
	moRec := httptest.NewRecorder()
	pubSite.ServeHTTP(moRec, httptest.NewRequest(http.MethodGet, "/2026/11", nil))
	moMain, _, _ := strings.Cut(moRec.Body.String(), "</main>")
	if moRec.Code != http.StatusOK ||
		!strings.Contains(moMain, "November Sticky Release") ||
		strings.Contains(moMain, "October Memory Allocator") {
		t.Fatalf("unexpected GET /2026/11 archive output:\n%s", moMain)
	}

	// Single Post GET /posts/october-memory-allocator renders BOTH Previous (Genesis) and Next (November) links!
	singleRec := httptest.NewRecorder()
	pubSite.ServeHTTP(singleRec, httptest.NewRequest(http.MethodGet, "/posts/"+post2.Slug, nil))
	singleHTML := singleRec.Body.String()
	for _, needle := range []string{
		`class="navigation post-navigation wp-post-navigation"`,
		`rel="prev"`,
		`Genesis Kernel Notes`,
		`rel="next"`,
		`November Sticky Release`,
	} {
		if !strings.Contains(singleHTML, needle) {
			t.Fatalf("Single post missing Prev/Next navigation %q", needle)
		}
	}

	// Feed Settings Wiring (`PostsPerRSS: 2`, `RSSUseExcerpt: true`)
	if _, err := panel.SaveReadingSettings(ctx, bootAdmin, admin.ReadingSettings{
		ShowOnFront:   "posts",
		PostsPerPage:  10,
		PostsPerRSS:   2,
		RSSUseExcerpt: true,
	}); err != nil {
		t.Fatalf("SaveReadingSettings: %v", err)
	}
	rssXML := panel.RenderRSS20Feed("https://journal.rawgo.dev", "")
	if strings.Count(rssXML, "<item>") != 2 {
		t.Fatalf("expected PostsPerRSS=2 to cap RSS <item> count at 2, got %d:\n%s", strings.Count(rssXML, "<item>"), rssXML)
	}
	if strings.Contains(rssXML, "UNIQUE_FULL_BODY_MARKER") || !strings.Contains(rssXML, "Short summary three.") {
		t.Fatalf("expected RSSUseExcerpt=true to emit excerpt and omit full body HTML:\n%s", rssXML)
	}
}
