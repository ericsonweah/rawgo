package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV24AppPasswordsWPRESTRevisionsHeartbeatOEmbedAndTrackbacks(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v24_super",
		Name:         "Grace Hopper",
		Email:        "grace@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "RawGo Publish",
		SiteURL:    "https://publish.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v24-rest-heartbeat-oembed-secret!"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Anon") == "1" {
				return nil, nil
			}
			if r.Header.Get("X-Editor") == "1" {
				return &admin.Principal{
					ID:    "u_v24_editor",
					Name:  "Ken Thompson",
					Email: "ken@rawgo.dev",
					Roles: []string{"editor"},
				}, nil
			}
			return superPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	editorUser, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "kthompson",
		Email:       "ken@rawgo.dev",
		DisplayName: "Ken Thompson",
		Roles:       []string{"editor"},
		Password:    "CorrectHorseBatteryStaple!99",
	})
	if err != nil {
		t.Fatalf("CreateUser kthompson: %v", err)
	}

	csrf := panel.IssueCSRFToken(superPr)
	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://publish.rawgo.dev",
	})

	// =========================================================================
	// 1. Application Passwords (`user-edit.php`) & Native WP REST API v2 (`/wp-json/wp/v2/*`)
	// =========================================================================
	homeReq := httptest.NewRequest(http.MethodGet, "/", nil)
	homeReq.Header.Set("X-Anon", "1")
	homeRec := httptest.NewRecorder()
	pubSite.ServeHTTP(homeRec, homeReq)
	assertPublicStrictCSP(t, "GET / (REST discovery)", homeRec)
	if !strings.Contains(homeRec.Header().Get("Link"), `<https://publish.rawgo.dev/wp-json/>; rel="https://api.w.org/"`) {
		t.Fatalf("expected HTTP Link rel=https://api.w.org/ header, got %q", homeRec.Header().Get("Link"))
	}
	if !strings.Contains(homeRec.Body.String(), `<link rel="https://api.w.org/" href="/wp-json/">`) {
		t.Fatalf("expected <head> link rel=https://api.w.org/ tag")
	}

	// Root index discovery on `/wp-json` and `/?rest_route=/`
	for _, rootPath := range []string{"/wp-json", "/?rest_route=/"} {
		req := httptest.NewRequest(http.MethodGet, rootPath, nil)
		req.Header.Set("X-Anon", "1")
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", rootPath, rec.Code)
		}
		var idx map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &idx); err != nil {
			t.Fatalf("decode %s JSON: %v", rootPath, err)
		}
		if !strings.Contains(rec.Body.String(), `"wp/v2"`) || !strings.Contains(rec.Body.String(), `"oembed/1.0"`) {
			t.Fatalf("GET %s missing wp/v2 or oembed/1.0 namespace: %s", rootPath, rec.Body.String())
		}
	}

	// Delegate Application Password for `kthompson` via `POST /admin/users/{id}/app-passwords` (`user-edit.php`)
	mintForm := url.Values{
		"_csrf":                         {csrf},
		"_intent":                       {"create"},
		"new_application_password_name": {"Headless CLI Publisher"},
	}
	mintReq := httptest.NewRequest(http.MethodPost, "/admin/users/"+editorUser.ID+"/app-passwords", strings.NewReader(mintForm.Encode()))
	mintReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mintRec := httptest.NewRecorder()
	panel.ServeHTTP(mintRec, mintReq)
	assertStrictCSPAndAccessibleHTML(t, "POST /admin/users/{id}/app-passwords", mintRec)
	mintHTML := mintRec.Body.String()
	for _, needle := range []string{
		`id="application-passwords-section"`,
		`command="--copy"`,
		`class="rg-copy-tip" role="status"`,
		`tabindex="0" role="region"`,
		`Headless CLI Publisher`,
	} {
		if !strings.Contains(mintHTML, needle) {
			t.Fatalf("user-edit.php Application Passwords output missing %q", needle)
		}
	}

	// Mint a second Application Password programmatically to capture the secret for HTTP Basic REST calls
	editorPr := &admin.Principal{ID: editorUser.ID, Name: editorUser.DisplayName, Email: editorUser.Email, Roles: editorUser.Roles}
	appSecret, appRec, err := panel.MintApplicationPasswordForUser(ctx, superPr, editorUser.ID, "REST Test Client")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("kthompson:"+appSecret))

	// Unauthenticated POST /wp-json/wp/v2/posts -> 401; session cookie without X-WP-Nonce -> 403
	unauthPostReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/posts", strings.NewReader(`{"title":"Nope"}`))
	unauthPostReq.Header.Set("X-Anon", "1")
	unauthPostRec := httptest.NewRecorder()
	pubSite.ServeHTTP(unauthPostRec, unauthPostReq)
	if unauthPostRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated POST /wp-json/wp/v2/posts, got %d", unauthPostRec.Code)
	}

	noNonceReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/posts", strings.NewReader(`{"title":"Missing Nonce"}`))
	noNonceRec := httptest.NewRecorder()
	pubSite.ServeHTTP(noNonceRec, noNonceReq)
	if noNonceRec.Code != http.StatusForbidden || !strings.Contains(noNonceRec.Body.String(), "rest_cookie_invalid_nonce") {
		t.Fatalf("expected 403 rest_cookie_invalid_nonce without X-WP-Nonce, got %d %s", noNonceRec.Code, noNonceRec.Body.String())
	}

	// Create Category via `/wp-json/wp/v2/categories` using Basic Application Password!
	catReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/categories", strings.NewReader(`{"name":"Systems Engineering","slug":"systems-engineering"}`))
	catReq.Header.Set("Authorization", basicHeader)
	catReq.Header.Set("X-Anon", "1")
	catRec := httptest.NewRecorder()
	pubSite.ServeHTTP(catRec, catReq)
	if catRec.Code != http.StatusCreated {
		t.Fatalf("POST /wp-json/wp/v2/categories failed: %d %s", catRec.Code, catRec.Body.String())
	}
	var createdCat map[string]any
	_ = json.Unmarshal(catRec.Body.Bytes(), &createdCat)
	catID := createdCat["id"].(string)

	// Upload Media via `/wp-json/wp/v2/media` using `Content-Disposition: attachment; filename="thumb.png"`!
	onePxPNG, _ := hex.DecodeString("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000a49444154789c63000100000500010d0a2db40000000049454e44ae426082")
	medReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/media", bytes.NewReader(onePxPNG))
	medReq.Header.Set("Authorization", basicHeader)
	medReq.Header.Set("X-Anon", "1")
	medReq.Header.Set("Content-Type", "image/png")
	medReq.Header.Set("Content-Disposition", `attachment; filename="systems-thumb.png"`)
	medRec := httptest.NewRecorder()
	pubSite.ServeHTTP(medRec, medReq)
	if medRec.Code != http.StatusCreated {
		t.Fatalf("POST /wp-json/wp/v2/media failed: %d %s", medRec.Code, medRec.Body.String())
	}
	var createdMed map[string]any
	_ = json.Unmarshal(medRec.Body.Bytes(), &createdMed)
	mediaID := createdMed["id"].(string)

	// Create Published Post via `/wp-json/wp/v2/posts` using Basic Application Password!
	createPostBody, _ := json.Marshal(map[string]any{
		"title":          "Unix Philosophy in Go",
		"slug":           "unix-philosophy-in-go",
		"excerpt":        "Small sharp zero-dependency primitives.",
		"content":        "Write programs that do one thing and do it well.\n\nCompose primitives cleanly over io.Reader and io.Writer.",
		"status":         "publish",
		"format":         "aside",
		"featured_media": mediaID,
		"categories":     []string{catID},
		"ping_status":    "open",
	})
	postCreateReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/posts", bytes.NewReader(createPostBody))
	postCreateReq.Header.Set("Authorization", basicHeader)
	postCreateReq.Header.Set("X-Anon", "1")
	postCreateRec := httptest.NewRecorder()
	pubSite.ServeHTTP(postCreateRec, postCreateReq)
	if postCreateRec.Code != http.StatusCreated {
		t.Fatalf("POST /wp-json/wp/v2/posts failed: %d %s", postCreateRec.Code, postCreateRec.Body.String())
	}
	var createdPost map[string]any
	_ = json.Unmarshal(postCreateRec.Body.Bytes(), &createdPost)
	postID := createdPost["id"].(string)

	// Update Post via PATCH `/wp-json/wp/v2/posts/{id}` (creates Revision v2!)
	patchPostReq := httptest.NewRequest(http.MethodPatch, "/wp-json/wp/v2/posts/"+postID, strings.NewReader(`{"title":"Unix Philosophy in Go (2nd Edition)","content":"Write programs that do one thing well.\n\nStream text and typed structs without external bloat."}`))
	patchPostReq.Header.Set("Authorization", basicHeader)
	patchPostReq.Header.Set("X-Anon", "1")
	patchPostRec := httptest.NewRecorder()
	pubSite.ServeHTTP(patchPostRec, patchPostReq)
	if patchPostRec.Code != http.StatusOK {
		t.Fatalf("PATCH /wp-json/wp/v2/posts/%s failed: %d %s", postID, patchPostRec.Code, patchPostRec.Body.String())
	}

	// Public GET `/wp-json/wp/v2/posts?_embed=1` returns X-WP-Total + _embedded author, featuredmedia & wp:term!
	listPostsReq := httptest.NewRequest(http.MethodGet, "/wp-json/wp/v2/posts?_embed=1&per_page=5", nil)
	listPostsReq.Header.Set("X-Anon", "1")
	listPostsRec := httptest.NewRecorder()
	pubSite.ServeHTTP(listPostsRec, listPostsReq)
	if listPostsRec.Code != http.StatusOK || listPostsRec.Header().Get("X-WP-Total") != "1" || listPostsRec.Header().Get("X-WP-TotalPages") != "1" {
		t.Fatalf("unexpected pagination headers on GET /wp-json/wp/v2/posts: code=%d total=%q pages=%q",
			listPostsRec.Code, listPostsRec.Header().Get("X-WP-Total"), listPostsRec.Header().Get("X-WP-TotalPages"))
	}
	for _, needle := range []string{`"wp:featuredmedia"`, `"wp:term"`, `"Systems Engineering"`, `"Unix Philosophy in Go (2nd Edition)"`} {
		if !strings.Contains(listPostsRec.Body.String(), needle) {
			t.Fatalf("GET /wp-json/wp/v2/posts?_embed=1 missing %q: %s", needle, listPostsRec.Body.String())
		}
	}

	// Verify `/wp-json/wp/v2/users/me`, `/wp-json/wp/v2/types`, `/wp-json/wp/v2/taxonomies`, and `/wp-json/wp/v2/settings` (with X-WP-Nonce!)
	meReq := httptest.NewRequest(http.MethodGet, "/wp-json/wp/v2/users/me", nil)
	meReq.Header.Set("Authorization", basicHeader)
	meReq.Header.Set("X-Anon", "1")
	meRec := httptest.NewRecorder()
	pubSite.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK || !strings.Contains(meRec.Body.String(), `"kthompson"`) {
		t.Fatalf("GET /wp-json/wp/v2/users/me failed: %d %s", meRec.Code, meRec.Body.String())
	}

	for _, ep := range []string{"/wp-json/wp/v2/types", "/wp-json/wp/v2/taxonomies"} {
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		req.Header.Set("X-Anon", "1")
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d", ep, rec.Code)
		}
	}

	settingsReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/settings", strings.NewReader(`{"title":"RawGo Systems Journal"}`))
	settingsReq.Header.Set("X-WP-Nonce", csrf)
	settingsRec := httptest.NewRecorder()
	pubSite.ServeHTTP(settingsRec, settingsReq)
	if settingsRec.Code != http.StatusOK || !strings.Contains(settingsRec.Body.String(), `"RawGo Systems Journal"`) {
		t.Fatalf("POST /wp-json/wp/v2/settings failed: %d %s", settingsRec.Code, settingsRec.Body.String())
	}

	// Revoke Application Password via REST DELETE -> subsequent Basic Auth fails!
	revReq := httptest.NewRequest(http.MethodDelete, "/wp-json/wp/v2/users/me/application-passwords/"+appRec.UUID, nil)
	revReq.Header.Set("Authorization", basicHeader)
	revReq.Header.Set("X-Anon", "1")
	revRec := httptest.NewRecorder()
	pubSite.ServeHTTP(revRec, revReq)
	if revRec.Code != http.StatusOK {
		t.Fatalf("DELETE /wp-json/wp/v2/users/me/application-passwords/%s failed: %d %s", appRec.UUID, revRec.Code, revRec.Body.String())
	}
	afterRevReq := httptest.NewRequest(http.MethodGet, "/wp-json/wp/v2/users/me", nil)
	afterRevReq.Header.Set("Authorization", basicHeader)
	afterRevReq.Header.Set("X-Anon", "1")
	afterRevRec := httptest.NewRecorder()
	pubSite.ServeHTTP(afterRevRec, afterRevReq)
	if afterRevRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected revoked Application Password to return 401, got %d", afterRevRec.Code)
	}
	_ = editorPr

	// =========================================================================
	// 2. Revisions Diff Viewer (`revision.php`), Unified/Autosave Diff & Heartbeat API
	// =========================================================================
	hbBody, _ := json.Marshal(admin.HeartbeatRequest{
		ScreenID: "cms:post",
		Autosave: &admin.HeartbeatAutosavePayload{
			PostID:       postID,
			PostType:     "post",
			BaseRevision: 2,
			Title:        "Unix Philosophy in Go (Autosaved 3rd Draft)",
			Content:      "Write programs that do one thing well.\n\nHeartbeat autosave preserved every keystroke before crash.",
		},
		RefreshPostLock: &admin.HeartbeatLockRefreshPayload{
			PostID:   postID,
			PostType: "post",
		},
	})
	hbReq := httptest.NewRequest(http.MethodPost, "/admin/api/heartbeat", bytes.NewReader(hbBody))
	hbReq.Header.Set("Content-Type", "application/json")
	hbReq.Header.Set("X-CSRF-Token", csrf)
	hbRec := httptest.NewRecorder()
	panel.ServeHTTP(hbRec, hbReq)
	if hbRec.Code != http.StatusOK {
		t.Fatalf("POST /admin/api/heartbeat failed: %d %s", hbRec.Code, hbRec.Body.String())
	}
	var hbResp admin.HeartbeatResponse
	if err := json.Unmarshal(hbRec.Body.Bytes(), &hbResp); err != nil {
		t.Fatalf("decode HeartbeatResponse: %v", err)
	}
	if !hbResp.WPAuthCheck || hbResp.Autosave["success"] != true || hbResp.RefreshPostLock["new_lock"] == "" {
		t.Fatalf("unexpected HeartbeatResponse: %+v", hbResp)
	}

	// Second user (`X-Editor: 1`) hitting Heartbeat sees lock_error because `u_v24_super` holds the post lock!
	editorCSRF := panel.IssueCSRFToken(&admin.Principal{ID: "u_v24_editor", Roles: []string{"editor"}})
	hbConflictBody, _ := json.Marshal(admin.HeartbeatRequest{
		RefreshPostLock:      &admin.HeartbeatLockRefreshPayload{PostID: postID, PostType: "post"},
		CheckLockedPosts:     []string{"post-" + postID},
		CheckLockedType:      "post",
	})
	hbConflictReq := httptest.NewRequest(http.MethodPost, "/admin/api/heartbeat", bytes.NewReader(hbConflictBody))
	hbConflictReq.Header.Set("X-Editor", "1")
	hbConflictReq.Header.Set("Content-Type", "application/json")
	hbConflictReq.Header.Set("X-CSRF-Token", editorCSRF)
	hbConflictRec := httptest.NewRecorder()
	panel.ServeHTTP(hbConflictRec, hbConflictReq)
	if hbConflictRec.Code != http.StatusOK || !strings.Contains(hbConflictRec.Body.String(), `"lock_error"`) || !strings.Contains(hbConflictRec.Body.String(), `"Grace Hopper"`) {
		t.Fatalf("expected Heartbeat lock conflict for concurrent editor, got %d %s", hbConflictRec.Code, hbConflictRec.Body.String())
	}

	// Both Block Editor & Classic Editor show the Autosave Recovery Banner with "View the autosave"
	for _, edURL := range []string{"/admin/cms/post/" + postID, "/admin/cms/post/" + postID + "?editor=classic"} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, edURL, nil))
		assertStrictCSPAndAccessibleHTML(t, "GET "+edURL, rec)
		if !strings.Contains(rec.Body.String(), "View the autosave") {
			t.Fatalf("%s missing 'View the autosave' recovery link", edURL)
		}
	}

	// Verify Canonical `/admin/revisions?revision={id}`, Unified mode (`?mode=unified`), and Autosave Diff (`?autosave=1`)
	for _, revURL := range []string{
		"/admin/revisions?revision=" + postID,
		"/admin/cms/post/" + postID + "/revisions?mode=unified",
		"/admin/cms/post/" + postID + "/revisions?autosave=1",
	} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, revURL, nil))
		assertStrictCSPAndAccessibleHTML(t, "GET "+revURL, rec)
		if !strings.Contains(rec.Body.String(), `class="rg-responsive-table-wrap"`) {
			t.Fatalf("%s missing responsive diff table wrapper", revURL)
		}
	}
	asDiffRec := httptest.NewRecorder()
	panel.ServeHTTP(asDiffRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+postID+"/revisions?autosave=1", nil))
	asDiffHTML := asDiffRec.Body.String()
	if !strings.Contains(asDiffHTML, `<ins>(Autosaved</ins>`) || !strings.Contains(asDiffHTML, `<del>(2nd</del>`) || !strings.Contains(asDiffHTML, `Restore This Autosave`) {
		t.Fatalf("autosave diff screen missing inline word diff or Restore This Autosave CTA:\n%s", asDiffHTML)
	}

	// Execute 1-click Restore This Autosave (`POST /admin/cms/post/{id}/autosave/restore`) -> promotes to revision v3!
	restoreASForm := url.Values{"_csrf": {csrf}}
	restoreASReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post/"+postID+"/autosave/restore", strings.NewReader(restoreASForm.Encode()))
	restoreASReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	restoreASRec := httptest.NewRecorder()
	panel.ServeHTTP(restoreASRec, restoreASReq)
	if restoreASRec.Code != http.StatusSeeOther {
		t.Fatalf("POST autosave/restore expected 303, got %d", restoreASRec.Code)
	}
	restoredItem, _, err := panel.GetContent("", "post", postID)
	if err != nil || restoredItem.CurrentRevision != 3 || !strings.Contains(restoredItem.Title, "Autosaved 3rd Draft") {
		t.Fatalf("expected restored autosave at revision v3, got rev=%d title=%q err=%v", restoredItem.CurrentRevision, restoredItem.Title, err)
	}

	// =========================================================================
	// 3. Self-Hosted oEmbed 1.0 Provider, `[embed]` Shortcodes, & Trackbacks/Pingbacks
	// =========================================================================
	embedPost, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Embed Showcase Post",
		Slug:   "embed-showcase-post",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: `[embed]https://publish.rawgo.dev/posts/unix-philosophy-in-go[/embed]`},
			{Type: "paragraph", Text: `[embed width="640" height="360"]/media/demo-reel.mp4[/embed]`},
			{Type: "paragraph", Text: `[embed title="Go Concurrency Talk"]https://www.youtube.com/watch?v=f6kdp27TYZs[/embed]`},
		},
		Fields: map[string]any{"ping_status": "open"},
	})
	if err != nil {
		t.Fatalf("SaveContent embed-showcase-post: %v", err)
	}
	_ = embedPost

	// Verify single post `<head>` has oEmbed JSON/XML discovery + `<link rel="pingback">` + expanded `[embed]` cards!
	singleRec := httptest.NewRecorder()
	singleReq := httptest.NewRequest(http.MethodGet, "/posts/embed-showcase-post", nil)
	singleReq.Header.Set("X-Anon", "1")
	pubSite.ServeHTTP(singleRec, singleReq)
	assertPublicStrictCSP(t, "GET /posts/embed-showcase-post", singleRec)
	singleHTML := singleRec.Body.String()
	for _, needle := range []string{
		`type="application/json+oembed"`,
		`type="text/xml+oembed"`,
		`<link rel="pingback" href="https://publish.rawgo.dev/xmlrpc.php">`,
		`class="wp-block-embed is-type-wp-embed wp-embed-card"`,
		`Unix Philosophy in Go (Autosaved 3rd Draft)`,
		`<video controls width="640" height="360"`,
		`<span class="wp-embed-provider-badge">YouTube</span>`,
		`Go Concurrency Talk`,
	} {
		if !strings.Contains(singleHTML, needle) {
			t.Fatalf("single post with [embed] shortcodes missing %q:\n%s", needle, singleHTML)
		}
	}

	// Verify oEmbed 1.0 Provider JSON & XML endpoints (`/wp-json/oembed/1.0/embed`)
	oembedURL := "/wp-json/oembed/1.0/embed?url=" + url.QueryEscape("https://publish.rawgo.dev/posts/unix-philosophy-in-go") + "&maxwidth=560"
	oeJSONReq := httptest.NewRequest(http.MethodGet, oembedURL, nil)
	oeJSONReq.Header.Set("X-Anon", "1")
	oeJSONRec := httptest.NewRecorder()
	pubSite.ServeHTTP(oeJSONRec, oeJSONReq)
	if oeJSONRec.Code != http.StatusOK {
		t.Fatalf("GET %s failed: %d %s", oembedURL, oeJSONRec.Code, oeJSONRec.Body.String())
	}
	var oePayload admin.OEmbedResponse
	if err := json.Unmarshal(oeJSONRec.Body.Bytes(), &oePayload); err != nil {
		t.Fatalf("decode OEmbedResponse: %v", err)
	}
	if oePayload.Version != "1.0" || oePayload.Type != "rich" || oePayload.Width != 560 || oePayload.ThumbnailURL == "" || !strings.Contains(oePayload.HTML, `<iframe sandbox="allow-scripts"`) {
		t.Fatalf("unexpected OEmbedResponse: %+v", oePayload)
	}

	oeXMLReq := httptest.NewRequest(http.MethodGet, oembedURL+"&format=xml", nil)
	oeXMLReq.Header.Set("X-Anon", "1")
	oeXMLRec := httptest.NewRecorder()
	pubSite.ServeHTTP(oeXMLRec, oeXMLReq)
	if oeXMLRec.Code != http.StatusOK || !strings.Contains(oeXMLRec.Header().Get("Content-Type"), "text/xml") || !strings.Contains(oeXMLRec.Body.String(), "<oembed>") {
		t.Fatalf("GET %s&format=xml failed: %d %s", oembedURL, oeXMLRec.Code, oeXMLRec.Body.String())
	}

	// Verify Public Embed Card (`GET /embed/{slug}` & `GET /posts/{slug}?embed=true`) allows iframe framing while keeping strict script/style CSP!
	for _, cardPath := range []string{"/embed/unix-philosophy-in-go", "/posts/unix-philosophy-in-go?embed=true"} {
		req := httptest.NewRequest(http.MethodGet, cardPath, nil)
		req.Header.Set("X-Anon", "1")
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", cardPath, rec.Code)
		}
		if rec.Header().Get("X-Frame-Options") != "" || strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors") {
			t.Fatalf("GET %s must omit X-Frame-Options and frame-ancestors so public oEmbed iframes can render", cardPath)
		}
		if rec.Header().Get("Cross-Origin-Resource-Policy") != "cross-origin" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "script-src 'self'") {
			t.Fatalf("GET %s missing CORP cross-origin or strict script-src CSP", cardPath)
		}
		if !strings.Contains(rec.Body.String(), `class="wp-embed"`) || !strings.Contains(rec.Body.String(), `Unix Philosophy in Go (Autosaved 3rd Draft)`) {
			t.Fatalf("GET %s missing .wp-embed card body", cardPath)
		}
	}

	// Verify Trackback (`POST /posts/{slug}/trackback`) & XML-RPC Pingback (`POST /xmlrpc.php`) + closed ping_status enforcement!
	tbForm := url.Values{
		"url":       {"https://peerblog.example.org/notes/go-unix"},
		"blog_name": {"Peer Systems Blog"},
		"title":     {"Reading Notes"},
		"excerpt":   {"Great breakdown of zero-dependency Go streams."},
	}
	tbReq := httptest.NewRequest(http.MethodPost, "/posts/unix-philosophy-in-go/trackback", strings.NewReader(tbForm.Encode()))
	tbReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tbReq.Header.Set("X-Anon", "1")
	tbRec := httptest.NewRecorder()
	pubSite.ServeHTTP(tbRec, tbReq)
	if tbRec.Code != http.StatusOK || !strings.Contains(tbRec.Body.String(), "<error>0</error>") {
		t.Fatalf("POST trackback expected <error>0</error>, got %d %s", tbRec.Code, tbRec.Body.String())
	}

	pingXML := `<?xml version="1.0"?><methodCall><methodName>pingback.ping</methodName><params>` +
		`<param><value><string>https://kernelnotes.example.org/2026/streams</string></value></param>` +
		`<param><value><string>https://publish.rawgo.dev/posts/unix-philosophy-in-go</string></value></param>` +
		`</params></methodCall>`
	pbReq := httptest.NewRequest(http.MethodPost, "/xmlrpc.php", strings.NewReader(pingXML))
	pbReq.Header.Set("Content-Type", "text/xml")
	pbReq.Header.Set("X-Anon", "1")
	pbRec := httptest.NewRecorder()
	pubSite.ServeHTTP(pbRec, pbReq)
	if pbRec.Code != http.StatusOK || !strings.Contains(pbRec.Body.String(), "Pingback registered.") {
		t.Fatalf("POST /xmlrpc.php pingback.ping failed: %d %s", pbRec.Code, pbRec.Body.String())
	}

	// Duplicate pingback from the same source URL -> faultCode 48!
	dupPbReq := httptest.NewRequest(http.MethodPost, "/xmlrpc.php", strings.NewReader(pingXML))
	dupPbReq.Header.Set("Content-Type", "text/xml")
	dupPbReq.Header.Set("X-Anon", "1")
	dupPbRec := httptest.NewRecorder()
	pubSite.ServeHTTP(dupPbRec, dupPbReq)
	if !strings.Contains(dupPbRec.Body.String(), "<int>48</int>") {
		t.Fatalf("expected XML-RPC fault 48 on duplicate pingback, got %s", dupPbRec.Body.String())
	}

	// Close `ping_status` on a post -> XML-RPC pingback returns faultCode 33!
	closedPingPost, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Closed Pingbacks Post",
		Slug:   "closed-pingbacks-post",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "No linkbacks here."}},
		Fields: map[string]any{"ping_status": "closed"},
	})
	if err != nil {
		t.Fatalf("SaveContent closed-pingbacks-post: %v", err)
	}
	_ = closedPingPost
	closedXML := `<?xml version="1.0"?><methodCall><methodName>pingback.ping</methodName><params>` +
		`<param><value><string>https://other.example.org/post</string></value></param>` +
		`<param><value><string>https://publish.rawgo.dev/posts/closed-pingbacks-post</string></value></param>` +
		`</params></methodCall>`
	closedPbReq := httptest.NewRequest(http.MethodPost, "/xmlrpc.php", strings.NewReader(closedXML))
	closedPbReq.Header.Set("Content-Type", "text/xml")
	closedPbReq.Header.Set("X-Anon", "1")
	closedPbRec := httptest.NewRecorder()
	pubSite.ServeHTTP(closedPbRec, closedPbReq)
	if !strings.Contains(closedPbRec.Body.String(), "<int>33</int>") {
		t.Fatalf("expected XML-RPC fault 33 when ping_status=closed, got %s", closedPbRec.Body.String())
	}
}
