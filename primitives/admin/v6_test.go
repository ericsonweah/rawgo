package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV6BlockPatternsSiteEditorThemeJSONAndPublicSiteHandler(t *testing.T) {
	ctx := context.Background()
	adminPr := &admin.Principal{
		ID:           "usr_admin",
		Name:         "Ada Operator",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}
	panel, err := admin.New(admin.Config{
		BrandTitle: "V6 Publishing Studio",
		Prefix:     "/admin",
		SiteURL:    "https://v6.rawgo.example",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("0123456789abcdef0123456789abcdef"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Test-Admin") == "1" {
				return adminPr, nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	// 1. Built-in + Custom Block Patterns & fresh ID instantiation
	pats := panel.BlockPatterns("")
	if len(pats) < 5 {
		t.Fatalf("expected >= 5 built-in block patterns, got %d", len(pats))
	}
	b1, ok := panel.InstantiateBlockPattern("hero-editorial-callout")
	if !ok || len(b1) != 4 {
		t.Fatalf("InstantiateBlockPattern failed: ok=%v len=%d", ok, len(b1))
	}
	if err := panel.RegisterBlockPattern(admin.BlockPatternSpec{
		Slug:       "custom-announcement",
		Title:      "Custom Announcement",
		Categories: []string{"featured"},
		Blocks: []admin.ContentBlock{
			{Type: "callout", Tone: "success", Text: "Custom pattern verified."},
		},
	}); err != nil {
		t.Fatalf("RegisterBlockPattern: %v", err)
	}
	if feat := panel.BlockPatterns("featured"); len(feat) < 3 {
		t.Fatalf("expected >= 3 featured patterns, got %d", len(feat))
	}

	// 2. ThemeGlobalStyles persistence, CSS injection sanitization & WordPress v3 theme.json round-trip
	gs := panel.GetThemeGlobalStyles("", "default-editorial")
	gs.PrimaryColor = "#005a87"
	gs.ContentSize = "700px"
	gs.FooterCreditText = "Custom Sovereign Colophon"
	savedGS, err := panel.SaveThemeGlobalStyles(ctx, adminPr, gs)
	if err != nil {
		t.Fatalf("SaveThemeGlobalStyles: %v", err)
	}
	if savedGS.PrimaryColor != "#005a87" || savedGS.ContentSize != "700px" {
		t.Fatalf("unexpected saved global styles: %+v", savedGS)
	}

	// Malicious CSS injection attempt falls back to safe default token
	mal := savedGS
	mal.BackgroundColor = "red; background-image: url(https://evil.example/x)"
	sanitized, err := panel.SaveThemeGlobalStyles(ctx, adminPr, mal)
	if err != nil {
		t.Fatalf("SaveThemeGlobalStyles sanitize: %v", err)
	}
	if strings.Contains(sanitized.BackgroundColor, "url(") || sanitized.BackgroundColor != "#ffffff" {
		t.Fatalf("expected unsafe CSS token to be rejected to default #ffffff, got %q", sanitized.BackgroundColor)
	}

	rawThemeJSON, err := panel.ExportThemeJSON("", "default-editorial")
	if err != nil {
		t.Fatalf("ExportThemeJSON: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rawThemeJSON, &parsed); err != nil || parsed["version"] != float64(3) {
		t.Fatalf("expected valid theme.json v3, got err=%v doc=%v", err, parsed)
	}
	if _, err := panel.ImportThemeJSON(ctx, adminPr, "warm-paper", rawThemeJSON); err != nil {
		t.Fatalf("ImportThemeJSON: %v", err)
	}
	if wpStyles := panel.GetThemeGlobalStyles("", "warm-paper"); wpStyles.ContentSize != "700px" {
		t.Fatalf("expected imported content_size 700px on warm-paper, got %q", wpStyles.ContentSize)
	}

	// 3. /admin/site-editor HTML & strict CSP (zero inline style attributes)
	seReq := httptest.NewRequest(http.MethodGet, "/admin/site-editor?theme=default-editorial&template=single", nil)
	seReq.Header.Set("X-Test-Admin", "1")
	seRec := httptest.NewRecorder()
	panel.ServeHTTP(seRec, seReq)
	seHTML := seRec.Body.String()
	if seRec.Code != http.StatusOK || !strings.Contains(seHTML, `data-rg-site-editor="true"`) || strings.Contains(seHTML, ` style="`) {
		t.Fatalf("GET /admin/site-editor failed (%d) or emitted inline style", seRec.Code)
	}

	// 4. Turnkey PublicSiteHandler: Blog Index, Single Post, Taxonomy Archive, Password Post, Comments, Reading Front Page, & Front-End #wpadminbar
	cat, _ := panel.CreateTerm(ctx, adminPr, "category", "Architecture", "architecture", "", "Systems")
	stickyTrue := true
	post, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:    "Block Theme Engine Deep Dive",
		Slug:     "block-theme-engine",
		Excerpt:  "Clean-room theme.json and zero-inline-CSP rendering.",
		AuthorID: adminPr.ID,
		Sticky:   &stickyTrue,
		TermIDs:  []string{cat.ID},
		Blocks:   b1,
	})
	if err != nil {
		t.Fatalf("SaveContent: %v", err)
	}
	_, _ = panel.TransitionContent(ctx, adminPr, "post", post.ID, admin.StatusPublished, nil)

	pwPost, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:      "Embargoed Release Briefing",
		Slug:       "embargoed-briefing",
		Visibility: "password",
		Password:   "embargo-2026",
		Blocks:     []admin.ContentBlock{{Type: "paragraph", Text: "Top secret kernel roadmap."}},
	})
	if err != nil {
		t.Fatalf("SaveContent pwPost: %v", err)
	}
	_, _ = panel.TransitionContent(ctx, adminPr, "post", pwPost.ID, admin.StatusPublished, nil)

	pub := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL:   "https://v6.rawgo.example",
		LogoutURL: "/logout",
	})

	// Anonymous blog index: NO #wpadminbar
	anonHome := httptest.NewRecorder()
	pub.ServeHTTP(anonHome, httptest.NewRequest(http.MethodGet, "/", nil))
	if anonHome.Code != http.StatusOK || !strings.Contains(anonHome.Body.String(), "Block Theme Engine Deep Dive") {
		t.Fatalf("GET / anon failed (%d)", anonHome.Code)
	}
	if strings.Contains(anonHome.Body.String(), `id="wpadminbar"`) {
		t.Fatalf("anonymous visitor must NOT see #wpadminbar")
	}

	// Authenticated single post: renders #wpadminbar with contextual Edit Post & Edit Site links, zero inline styles
	authSingleReq := httptest.NewRequest(http.MethodGet, "/posts/block-theme-engine", nil)
	authSingleReq.Header.Set("X-Test-Admin", "1")
	authSingle := httptest.NewRecorder()
	pub.ServeHTTP(authSingle, authSingleReq)
	singleHTML := authSingle.Body.String()
	if authSingle.Code != http.StatusOK ||
		!strings.Contains(singleHTML, `id="wpadminbar"`) ||
		!strings.Contains(singleHTML, "Edit Post") ||
		!strings.Contains(singleHTML, "Edit Site") ||
		strings.Contains(singleHTML, ` style="`) {
		t.Fatalf("authenticated single post missing contextual #wpadminbar or violated strict CSP:\n%s", singleHTML)
	}

	// Category archive /category/architecture
	catRec := httptest.NewRecorder()
	pub.ServeHTTP(catRec, httptest.NewRequest(http.MethodGet, "/category/architecture", nil))
	if catRec.Code != http.StatusOK || !strings.Contains(catRec.Body.String(), "Category: Architecture") {
		t.Fatalf("GET /category/architecture failed (%d)", catRec.Code)
	}

	// Password-protected post locked until unlocked with valid password cookie
	lockedRec := httptest.NewRecorder()
	pub.ServeHTTP(lockedRec, httptest.NewRequest(http.MethodGet, "/posts/embargoed-briefing", nil))
	if strings.Contains(lockedRec.Body.String(), "Top secret kernel roadmap.") {
		t.Fatalf("password-protected post leaked body before unlock!")
	}
	unlockForm := url.Values{"post_password": {"embargo-2026"}}
	unlockReq := httptest.NewRequest(http.MethodPost, "/posts/embargoed-briefing/unlock", strings.NewReader(unlockForm.Encode()))
	unlockReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	unlockRec := httptest.NewRecorder()
	pub.ServeHTTP(unlockRec, unlockReq)
	if unlockRec.Code != http.StatusSeeOther || len(unlockRec.Result().Cookies()) == 0 {
		t.Fatalf("expected 303 + unlock cookie, got %d", unlockRec.Code)
	}
	unlockedGet := httptest.NewRequest(http.MethodGet, "/posts/embargoed-briefing", nil)
	unlockedGet.AddCookie(unlockRec.Result().Cookies()[0])
	unlockedRec := httptest.NewRecorder()
	pub.ServeHTTP(unlockedRec, unlockedGet)
	if !strings.Contains(unlockedRec.Body.String(), "Top secret kernel roadmap.") {
		t.Fatalf("expected unlocked post body after valid password cookie")
	}

	// Compiled external theme.css endpoint
	cssRec := httptest.NewRecorder()
	pub.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if cssRec.Code != http.StatusOK || !strings.Contains(cssRec.Body.String(), "--wp--preset--color--primary: #005a87") {
		t.Fatalf("GET /assets/theme.css failed (%d): %s", cssRec.Code, cssRec.Body.String())
	}
}
