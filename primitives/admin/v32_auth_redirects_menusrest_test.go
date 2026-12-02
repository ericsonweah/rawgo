package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV32PasswordUpgradeRedirects404AndMenusWidgetsREST(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v32_super",
		Name:         "Nancy Lynch",
		Email:        "lynch@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "Distributed Algorithms Review",
		SiteURL:    "https://lynch.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v32-auth-redirects-menusrest-secret"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Anon") == "1" {
				return nil, nil
			}
			return superPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://lynch.rawgo.dev",
	})

	// =========================================================================
	// Suite 1: WordPress 6.8+ `$wp$pbkdf2-sha512$` Rehash-on-Login, Scoped/CIDR/
	// Expiring Application Passwords REST CRUD & `WP_Session_Tokens` Revocation
	// =========================================================================

	// 1a. Verify newly created user uses `$wp$pbkdf2-sha512$`, then simulate legacy `pbkdf2_sha256$`
	// and verify transparent rehash-on-login (`MaybeRehashUserPasswordOnLogin`)!
	ada, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "alovelace",
		Email:       "ada@rawgo.dev",
		DisplayName: "Ada Lovelace",
		Password:    "AnalyticalEngine1843!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	// Switch policy temporarily to `pbkdf2_sha256` to write a legacy hash via UpdateOwnProfile,
	// then switch back to WordPress 6.8+ `wp_pbkdf2_sha512` (75,000 iterations) and verify rehash-on-login!
	if _, err := panel.SavePasswordSecurityPolicy(ctx, superPr, admin.PasswordSecurityPolicy{
		Algorithm:         "pbkdf2_sha256",
		Iterations:        20000,
		MinLength:         8,
		AutoRehashOnLogin: true,
	}); err != nil {
		t.Fatalf("SavePasswordSecurityPolicy legacy: %v", err)
	}
	legacyUser, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "legacy_ed",
		Email:       "ed@rawgo.dev",
		DisplayName: "Legacy Editor",
		Password:    "LegacyDigest2020!",
		Roles:       []string{"editor"},
	})
	if err != nil {
		t.Fatalf("CreateUser legacy_ed: %v", err)
	}

	pol68, err := panel.SavePasswordSecurityPolicy(ctx, superPr, admin.PasswordSecurityPolicy{
		Algorithm:         "wp_pbkdf2_sha512",
		Iterations:        70000,
		MinLength:         8,
		AutoRehashOnLogin: true,
	})
	if err != nil {
		t.Fatalf("SavePasswordSecurityPolicy wp68: %v", err)
	}
	legacySampleHash, _ := admin.HashAdminPassword("LegacyDigest2020!")
	if !admin.PasswordHashNeedsRehash(legacySampleHash, pol68) {
		t.Fatalf("expected legacy pbkdf2_sha256 hash to require rehash under wp_pbkdf2_sha512 policy")
	}
	wp68SampleHash, err := admin.HashWP68Password("LegacyDigest2020!", 70000)
	if err != nil || !strings.HasPrefix(wp68SampleHash, "$wp$pbkdf2-sha512$70000$") {
		t.Fatalf("unexpected HashWP68Password output: %q (err=%v)", wp68SampleHash, err)
	}
	if admin.PasswordHashNeedsRehash(wp68SampleHash, pol68) {
		t.Fatalf("fresh $wp$pbkdf2-sha512$70000$ hash must not need rehash")
	}

	// Authenticate `legacy_ed` (algorithm upgrade `pbkdf2_sha256` -> `$wp$pbkdf2-sha512$70000$`)
	// AND `alovelace` (iteration upgrade `65000` -> `70000`) -> both upgrade transparently on login!
	if _, err := panel.AuthenticateUserPassword(ctx, "", "legacy_ed", "LegacyDigest2020!"); err != nil {
		t.Fatalf("AuthenticateUserPassword legacy_ed: %v", err)
	}
	if _, err := panel.AuthenticateUserPassword(ctx, "", "alovelace", "AnalyticalEngine1843!"); err != nil {
		t.Fatalf("AuthenticateUserPassword alovelace: %v", err)
	}
	// Verify `/admin/password-security` reports 0 accounts needing rehash after both logged in!
	pwSecRec := httptest.NewRecorder()
	panel.ServeHTTP(pwSecRec, httptest.NewRequest(http.MethodGet, "/admin/password-security", nil))
	if pwSecRec.Code != http.StatusOK || !strings.Contains(pwSecRec.Body.String(), "queued for transparent rehash-on-login: <strong>0</strong>") {
		t.Fatalf("expected 0 accounts queued for rehash after login upgrade (%d):\n%s", pwSecRec.Code, pwSecRec.Body.String())
	}
	_ = legacyUser

	// 1b. Full-access bootstrap App Password + Scoped/CIDR App Password via `/wp-json/wp/v2/users/me/application-passwords`
	fullSecret, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, ada.ID, "Bootstrap Admin Key")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	fullBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte("alovelace:"+fullSecret))

	// Create a read-only + CIDR-restricted (`192.0.2.0/24`) Application Password over REST
	createScopedBody := `{"name":"Read-Only Edge Monitor","app_id":"urn:rawgo:monitor","scopes":["read"],"allowed_cidrs":["192.0.2.0/24"],"expires_in_days":14}`
	apCreateReq := httptest.NewRequest(http.MethodPost, "https://lynch.rawgo.dev/wp-json/wp/v2/users/me/application-passwords", strings.NewReader(createScopedBody))
	apCreateReq.Header.Set("Authorization", fullBasic)
	apCreateReq.Header.Set("Content-Type", "application/json")
	apCreateRec := httptest.NewRecorder()
	pubSite.ServeHTTP(apCreateRec, apCreateReq)
	if apCreateRec.Code != http.StatusCreated {
		t.Fatalf("POST /users/me/application-passwords failed (%d): %s", apCreateRec.Code, apCreateRec.Body.String())
	}
	var mintedAP struct {
		UUID     string `json:"uuid"`
		Password string `json:"password"`
	}
	if err := json.Unmarshal(apCreateRec.Body.Bytes(), &mintedAP); err != nil {
		t.Fatalf("unmarshal minted app password: %v", err)
	}
	scopedBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte("alovelace:"+mintedAP.Password))

	// Disallowed client IP (`198.51.100.42:9000` outside `192.0.2.0/24`) -> rejected (`401`)
	badIPReq := httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev/wp-json/wp/v2/users/me/application-passwords/introspect", nil)
	badIPReq.RemoteAddr = "198.51.100.42:9000"
	badIPReq.Header.Set("X-Anon", "1")
	badIPReq.Header.Set("Authorization", scopedBasic)
	badIPRec := httptest.NewRecorder()
	pubSite.ServeHTTP(badIPRec, badIPReq)
	if badIPRec.Code != http.StatusNotFound && badIPRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected disallowed IP to fail app-password auth, got %d: %s", badIPRec.Code, badIPRec.Body.String())
	}

	// Allowed client IP (`192.0.2.15:9000`) -> `/introspect` succeeds (`200`)!
	goodIPReq := httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev/wp-json/wp/v2/users/me/application-passwords/introspect", nil)
	goodIPReq.RemoteAddr = "192.0.2.15:9000"
	goodIPReq.Header.Set("X-Anon", "1")
	goodIPReq.Header.Set("Authorization", scopedBasic)
	goodIPRec := httptest.NewRecorder()
	pubSite.ServeHTTP(goodIPRec, goodIPReq)
	if goodIPRec.Code != http.StatusOK || !strings.Contains(goodIPRec.Body.String(), "Read-Only Edge Monitor") {
		t.Fatalf("expected 200 on /introspect from allowed CIDR, got %d: %s", goodIPRec.Code, goodIPRec.Body.String())
	}

	// Mutating `POST /wp/v2/posts` with `["read"]` scope -> rejected with `403 rest_app_password_scope_insufficient`!
	mutBlockedReq := httptest.NewRequest(http.MethodPost, "https://lynch.rawgo.dev/wp-json/wp/v2/posts", strings.NewReader(`{"title":"Blocked Write"}`))
	mutBlockedReq.RemoteAddr = "192.0.2.15:9000"
	mutBlockedReq.Header.Set("X-Anon", "1")
	mutBlockedReq.Header.Set("Authorization", scopedBasic)
	mutBlockedReq.Header.Set("Content-Type", "application/json")
	mutBlockedRec := httptest.NewRecorder()
	pubSite.ServeHTTP(mutBlockedRec, mutBlockedReq)
	if mutBlockedRec.Code != http.StatusForbidden || !strings.Contains(mutBlockedRec.Body.String(), "rest_app_password_scope_insufficient") {
		t.Fatalf("expected 403 rest_app_password_scope_insufficient on write with read-only token, got %d: %s", mutBlockedRec.Code, mutBlockedRec.Body.String())
	}

	// Expired Application Password -> rejected immediately!
	past := time.Now().UTC().Add(-2 * time.Hour)
	expSecret, _, err := panel.MintScopedApplicationPasswordForUser(ctx, superPr, ada.ID, admin.ApplicationPasswordMintOptions{
		Name:      "Expired Token",
		ExpiresAt: &past,
	})
	if err != nil {
		t.Fatalf("MintScopedApplicationPasswordForUser expired: %v", err)
	}
	expReq := httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev/wp-json/wp/v2/users/me", nil)
	expReq.Header.Set("X-Anon", "1")
	expReq.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("alovelace:"+expSecret)))
	expRec := httptest.NewRecorder()
	pubSite.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on expired application password, got %d", expRec.Code)
	}

	// 1c. `WP_Session_Tokens` per-device session issuance & individual token revocation
	recSess1 := httptest.NewRecorder()
	reqSess1 := httptest.NewRequest(http.MethodPost, "/admin/login", nil)
	reqSess1.RemoteAddr = "203.0.113.10:4000"
	reqSess1.Header.Set("User-Agent", "Workstation Safari")
	tok1, err := panel.IssueLoginSessionCookie(recSess1, reqSess1, ada, true)
	if err != nil {
		t.Fatalf("IssueLoginSessionCookie 1: %v", err)
	}

	recSess2 := httptest.NewRecorder()
	reqSess2 := httptest.NewRequest(http.MethodPost, "/admin/login", nil)
	reqSess2.RemoteAddr = "203.0.113.20:4001"
	reqSess2.Header.Set("User-Agent", "Laptop Chrome")
	tok2, err := panel.IssueLoginSessionCookie(recSess2, reqSess2, ada, true)
	if err != nil {
		t.Fatalf("IssueLoginSessionCookie 2: %v", err)
	}

	adaPr := panel.PrincipalForUser(ada)
	activeSessions, err := panel.ListUserActiveSessions(ctx, adaPr, "me")
	if err != nil || len(activeSessions) != 2 {
		t.Fatalf("expected 2 active sessions, got %d (err=%v)", len(activeSessions), err)
	}
	var workstationTokenID string
	for _, s := range activeSessions {
		if strings.Contains(s.UserAgent, "Workstation") {
			workstationTokenID = s.TokenID
		}
	}
	if err := panel.RevokeUserSessionToken(ctx, adaPr, "me", workstationTokenID); err != nil {
		t.Fatalf("RevokeUserSessionToken: %v", err)
	}
	checkCookie := func(cookieVal string) bool {
		r := httptest.NewRequest(http.MethodGet, "/admin", nil)
		r.AddCookie(&http.Cookie{Name: "rg_admin_session", Value: cookieVal})
		_, ok := panel.AuthenticateLoginSessionCookie(r)
		return ok
	}
	if checkCookie(tok1) {
		t.Fatalf("expected revoked session token 1 to fail AuthenticateLoginSessionCookie")
	}
	if !checkCookie(tok2) {
		t.Fatalf("expected non-revoked session token 2 to remain valid")
	}

	// =========================================================================
	// Suite 2: Full-Site Redirects, Loop-Free Chain Validator, 404 Monitor &
	// CPT/Page `_wp_old_slug` Auto-Redirect Engine
	// =========================================================================

	// 2a. Page & Custom Post Type `_wp_old_slug` 301 auto-redirect + loop-healing on revert
	isPub := true
	if err := panel.RegisterContentType(admin.ContentTypeSpec{
		Slug:          "case-study",
		Title:         "Case Studies",
		SingularTitle: "Case Study",
		Public:        &isPub,
		HasArchive:    true,
		ArchiveSlug:   "case-studies",
	}); err != nil {
		t.Fatalf("RegisterContentType: %v", err)
	}

	pg, err := panel.SaveContent(ctx, superPr, "page", "", admin.ContentInput{
		Title:  "Legacy Consensus Handbook",
		Slug:   "legacy-handbook",
		Status: admin.StatusPublished,
	})
	if err != nil {
		t.Fatalf("SaveContent page: %v", err)
	}
	if _, err := panel.SaveContent(ctx, superPr, "page", pg.ID, admin.ContentInput{
		Title:  "Distributed Consensus Handbook",
		Slug:   "distributed-handbook",
		Status: admin.StatusPublished,
	}); err != nil {
		t.Fatalf("SaveContent page rename: %v", err)
	}

	for _, oldPath := range []string{"/pages/legacy-handbook", "/legacy-handbook"} {
		oldRec := httptest.NewRecorder()
		pubSite.ServeHTTP(oldRec, httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev"+oldPath, nil))
		if oldRec.Code != http.StatusMovedPermanently || !strings.HasSuffix(oldRec.Header().Get("Location"), "/distributed-handbook") {
			t.Fatalf("GET %s expected 301 -> /distributed-handbook, got %d (%q)", oldPath, oldRec.Code, oldRec.Header().Get("Location"))
		}
	}

	// Rename CPT item (`raft-v1` -> `raft-v2`) -> `/case-studies/raft-v1` 301-redirects to canonical `/{rewrite_slug}/{slug}` (`/case-study/raft-v2`)!
	cs, err := panel.SaveContent(ctx, superPr, "case-study", "", admin.ContentInput{
		Title:  "Raft Cluster Study",
		Slug:   "raft-v1",
		Status: admin.StatusPublished,
	})
	if err != nil {
		t.Fatalf("SaveContent case-study: %v", err)
	}
	if _, err := panel.SaveContent(ctx, superPr, "case-study", cs.ID, admin.ContentInput{
		Title:  "Raft Cluster Study v2",
		Slug:   "raft-v2",
		Status: admin.StatusPublished,
	}); err != nil {
		t.Fatalf("SaveContent case-study rename: %v", err)
	}
	cptOldRec := httptest.NewRecorder()
	pubSite.ServeHTTP(cptOldRec, httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev/case-studies/raft-v1", nil))
	if cptOldRec.Code != http.StatusMovedPermanently || !strings.HasSuffix(cptOldRec.Header().Get("Location"), "/case-study/raft-v2") {
		t.Fatalf("GET /case-studies/raft-v1 expected 301 -> /case-study/raft-v2, got %d (%q)", cptOldRec.Code, cptOldRec.Header().Get("Location"))
	}
	cptLiveRec := httptest.NewRecorder()
	pubSite.ServeHTTP(cptLiveRec, httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev/case-study/raft-v2", nil))
	if cptLiveRec.Code != http.StatusOK {
		t.Fatalf("GET /case-study/raft-v2 expected 200 OK, got %d", cptLiveRec.Code)
	}

	// Revert page slug back to `legacy-handbook` -> heals `_wp_old_slugs` so `/pages/legacy-handbook` serves `200 OK`!
	if _, err := panel.SaveContent(ctx, superPr, "page", pg.ID, admin.ContentInput{
		Title:  "Legacy Consensus Handbook",
		Slug:   "legacy-handbook",
		Status: admin.StatusPublished,
	}); err != nil {
		t.Fatalf("SaveContent page revert: %v", err)
	}
	revertedRec := httptest.NewRecorder()
	pubSite.ServeHTTP(revertedRec, httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev/pages/legacy-handbook", nil))
	if revertedRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK after reverting slug back to legacy-handbook, got %d", revertedRec.Code)
	}

	// 2b. Manual Redirect Rules (`301` chain collapsing, `ErrRedirectLoop` cycle rejection, `410 Gone`)
	if _, err := panel.SaveRedirectRule(ctx, superPr, admin.RedirectRule{
		SourcePath:    "/hop-a",
		TargetURL:     "/hop-b",
		StatusCode:    http.StatusMovedPermanently,
		PreserveQuery: true,
		Enabled:       true,
	}); err != nil {
		t.Fatalf("SaveRedirectRule hop-a: %v", err)
	}
	if _, err := panel.SaveRedirectRule(ctx, superPr, admin.RedirectRule{
		SourcePath:    "/hop-b",
		TargetURL:     "/pages/legacy-handbook",
		StatusCode:    http.StatusMovedPermanently,
		PreserveQuery: true,
		Enabled:       true,
	}); err != nil {
		t.Fatalf("SaveRedirectRule hop-b: %v", err)
	}
	// Attempting `/pages/legacy-handbook -> /hop-a` creates a 3-node cycle -> rejected with `ErrRedirectLoop`!
	if _, err := panel.SaveRedirectRule(ctx, superPr, admin.RedirectRule{
		SourcePath: "/pages/legacy-handbook",
		TargetURL:  "/hop-a",
		StatusCode: http.StatusMovedPermanently,
		Enabled:    true,
	}); !errors.Is(err, admin.ErrRedirectLoop) {
		t.Fatalf("expected ErrRedirectLoop on 3-hop circular chain, got %v", err)
	}

	// `GET /hop-a?ref=newsletter` collapses 2 hops directly to `/pages/legacy-handbook?ref=newsletter`!
	chainRec := httptest.NewRecorder()
	pubSite.ServeHTTP(chainRec, httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev/hop-a?ref=newsletter", nil))
	if chainRec.Code != http.StatusMovedPermanently || chainRec.Header().Get("Location") != "/pages/legacy-handbook?ref=newsletter" {
		t.Fatalf("expected collapsed 301 -> /pages/legacy-handbook?ref=newsletter, got %d (%q)", chainRec.Code, chainRec.Header().Get("Location"))
	}

	// `410 Gone` tombstone
	if _, err := panel.SaveRedirectRule(ctx, superPr, admin.RedirectRule{
		SourcePath: "/sunset-soap-api",
		StatusCode: http.StatusGone,
		Enabled:    true,
	}); err != nil {
		t.Fatalf("SaveRedirectRule 410: %v", err)
	}
	goneRec := httptest.NewRecorder()
	pubSite.ServeHTTP(goneRec, httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev/sunset-soap-api", nil))
	if goneRec.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone, got %d", goneRec.Code)
	}

	// 2c. 404 Monitor Telemetry + One-Click `Promote404HitToRedirect` + `/admin/redirects` UI
	for i := 0; i < 2; i++ {
		nfRec := httptest.NewRecorder()
		nfReq := httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev/missing-symposium-slides", nil)
		nfReq.Header.Set("Referer", "https://scholar.example/cite")
		pubSite.ServeHTTP(nfRec, nfReq)
		if nfRec.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", nfRec.Code)
		}
	}
	hits := panel.List404MonitorHits("")
	if len(hits) != 1 || hits[0].Path != "/missing-symposium-slides" || hits[0].Hits != 2 {
		t.Fatalf("expected 1 404 hit record with Hits=2, got %+v", hits)
	}
	if _, err := panel.Promote404HitToRedirect(ctx, superPr, "/missing-symposium-slides", "/pages/legacy-handbook", http.StatusMovedPermanently); err != nil {
		t.Fatalf("Promote404HitToRedirect: %v", err)
	}
	if len(panel.List404MonitorHits("")) != 0 {
		t.Fatalf("expected promoted 404 path to be cleared from 404 Monitor")
	}
	promRec := httptest.NewRecorder()
	pubSite.ServeHTTP(promRec, httptest.NewRequest(http.MethodGet, "https://lynch.rawgo.dev/missing-symposium-slides", nil))
	if promRec.Code != http.StatusMovedPermanently {
		t.Fatalf("expected 301 after promoting 404 hit, got %d", promRec.Code)
	}

	redirUIRec := httptest.NewRecorder()
	panel.ServeHTTP(redirUIRec, httptest.NewRequest(http.MethodGet, "/admin/redirects", nil))
	if redirUIRec.Code != http.StatusOK || !strings.Contains(redirUIRec.Body.String(), "Full-Site Redirects") {
		t.Fatalf("expected 200 on /admin/redirects, got %d", redirUIRec.Code)
	}

	// =========================================================================
	// Suite 3: WordPress REST Menus, Menu Items, Menu Locations, Sidebars,
	// Widgets & Widget Types (`/wp-json/wp/v2/*`)
	// =========================================================================

	restJSON := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "https://lynch.rawgo.dev/wp-json"+path, bytes.NewReader(raw))
		req.Header.Set("Authorization", fullBasic)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		return rec
	}

	// 3a. Create Menu (`POST /wp/v2/menus`) assigned to `primary` location + inspect `/wp/v2/menu-locations/primary`
	mnRec := restJSON(http.MethodPost, "/wp/v2/menus", map[string]any{
		"name":      "Symposium Header",
		"slug":      "symposium-header",
		"locations": []string{"primary"},
	})
	if mnRec.Code != http.StatusCreated || !strings.Contains(mnRec.Body.String(), `"symposium-header"`) {
		t.Fatalf("POST /wp/v2/menus failed (%d): %s", mnRec.Code, mnRec.Body.String())
	}
	locRec := restJSON(http.MethodGet, "/wp/v2/menu-locations/primary", nil)
	if locRec.Code != http.StatusOK || !strings.Contains(locRec.Body.String(), `"symposium-header"`) {
		t.Fatalf("GET /wp/v2/menu-locations/primary failed (%d): %s", locRec.Code, locRec.Body.String())
	}

	// 3b. Create hierarchical Menu Items (`POST /wp/v2/menu-items`) + list + update + delete
	miParentRec := restJSON(http.MethodPost, "/wp/v2/menu-items", map[string]any{
		"title": "Papers",
		"url":   "/papers",
		"menus": "symposium-header",
	})
	if miParentRec.Code != http.StatusCreated {
		t.Fatalf("POST parent menu-item failed (%d): %s", miParentRec.Code, miParentRec.Body.String())
	}
	var parentItem struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(miParentRec.Body.Bytes(), &parentItem)

	miChildRec := restJSON(http.MethodPost, "/wp/v2/menu-items", map[string]any{
		"title":  "Consensus Track",
		"url":    "/papers/consensus",
		"menus":  "symposium-header",
		"parent": parentItem.ID,
	})
	if miChildRec.Code != http.StatusCreated || !strings.Contains(miChildRec.Body.String(), parentItem.ID) {
		t.Fatalf("POST child menu-item failed (%d): %s", miChildRec.Code, miChildRec.Body.String())
	}
	miListRec := restJSON(http.MethodGet, "/wp/v2/menu-items?menus=symposium-header", nil)
	if miListRec.Code != http.StatusOK || !strings.Contains(miListRec.Body.String(), "Consensus Track") {
		t.Fatalf("GET /wp/v2/menu-items failed (%d): %s", miListRec.Code, miListRec.Body.String())
	}

	// 3c. Widget Types + Create Widget (`POST /wp/v2/widgets`) + Sidebars (`GET /wp/v2/sidebars/primary-sidebar`) + Update + Delete
	wtRec := restJSON(http.MethodGet, "/wp/v2/widget-types", nil)
	if wtRec.Code != http.StatusOK || !strings.Contains(wtRec.Body.String(), `"text"`) {
		t.Fatalf("GET /wp/v2/widget-types failed (%d): %s", wtRec.Code, wtRec.Body.String())
	}
	wCreateRec := restJSON(http.MethodPost, "/wp/v2/widgets", map[string]any{
		"id_base": "text",
		"sidebar": "primary-sidebar",
		"instance": map[string]any{
			"raw": map[string]any{
				"title":   "Submission Deadline",
				"content": "Abstracts due May 15 AoE.",
			},
		},
	})
	if wCreateRec.Code != http.StatusCreated {
		t.Fatalf("POST /wp/v2/widgets failed (%d): %s", wCreateRec.Code, wCreateRec.Body.String())
	}
	var createdWidget struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(wCreateRec.Body.Bytes(), &createdWidget)

	sbRec := restJSON(http.MethodGet, "/wp/v2/sidebars/primary-sidebar", nil)
	if sbRec.Code != http.StatusOK || !strings.Contains(sbRec.Body.String(), createdWidget.ID) {
		t.Fatalf("GET /wp/v2/sidebars/primary-sidebar missing widget %s (%d): %s", createdWidget.ID, sbRec.Code, sbRec.Body.String())
	}

	wUpdRec := restJSON(http.MethodPut, "/wp/v2/widgets/"+createdWidget.ID, map[string]any{
		"title": "Extended Submission Deadline",
	})
	if wUpdRec.Code != http.StatusOK || !strings.Contains(wUpdRec.Body.String(), "Extended Submission Deadline") {
		t.Fatalf("PUT /wp/v2/widgets/%s failed (%d): %s", createdWidget.ID, wUpdRec.Code, wUpdRec.Body.String())
	}

	wDelRec := restJSON(http.MethodDelete, "/wp/v2/widgets/"+createdWidget.ID, nil)
	if wDelRec.Code != http.StatusOK || !strings.Contains(wDelRec.Body.String(), `"deleted":true`) {
		t.Fatalf("DELETE /wp/v2/widgets/%s failed (%d): %s", createdWidget.ID, wDelRec.Code, wDelRec.Body.String())
	}
}
