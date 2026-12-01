package admin_test

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func assertPublicStrictCSP(t *testing.T, label string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%s expected 200 OK, got %d", label, rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	body := rec.Body.String()
	if !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "style-src 'self'") {
		t.Fatalf("%s missing strict CSP header: %q", label, csp)
	}
	if strings.Contains(body, " style=") || strings.Contains(body, " onclick=") {
		t.Fatalf("%s contains inline style= or onclick= violating strict CSP", label)
	}
}

func TestV22ThreadedCommentsWXRRoundTripScopedFeedsAndHighlightedSearch(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "RawGo Systems Journal",
		SiteURL:    "https://systems.rawgo.dev",
		DataDir:    dataDir,
		CSRFSecret: []byte("v22-super-secret-signing-key-32b!!"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Test-Admin") == "1" {
				return &admin.Principal{
					ID:    "u_admin",
					Name:  "Chief Editor",
					Email: "chief@rawgo.dev",
					Roles: []string{"administrator"},
				}, nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	adminPr := &admin.Principal{
		ID:    "u_admin",
		Name:  "Chief Editor",
		Email: "chief@rawgo.dev",
		Roles: []string{"administrator"},
	}

	// Create a dedicated author user for author feeds & WXR author round-trip
	adaUser, err := panel.CreateUser(ctx, adminPr, admin.UserInput{
		Username:    "ada-lovelace",
		Email:       "ada@rawgo.dev",
		DisplayName: "Ada Lovelace",
		FirstName:   "Ada",
		LastName:    "Lovelace",
		Bio:         "Analytical Engine & zero-dependency systems pioneer.",
		Password:    "AdaStrongPass!2026#99",
		Roles:       []string{"author"},
		Status:      "active",
	})
	if err != nil {
		t.Fatalf("CreateUser ada: %v", err)
	}

	// Hierarchical Categories: Systems -> Compilers, plus Tag `zero-deps`
	catSystems, err := panel.CreateTerm(ctx, adminPr, "category", "Systems", "systems", "", "Low-level systems engineering.")
	if err != nil {
		t.Fatalf("CreateTerm Systems: %v", err)
	}
	catCompilers, err := panel.CreateTerm(ctx, adminPr, "category", "Compilers", "compilers", catSystems.ID, "SSA & code generation.")
	if err != nil {
		t.Fatalf("CreateTerm Compilers: %v", err)
	}
	tagZeroDeps, err := panel.CreateTerm(ctx, adminPr, "tag", "Zero Deps", "zero-deps", "", "")
	if err != nil {
		t.Fatalf("CreateTerm Zero Deps: %v", err)
	}

	// Hierarchical Pages: Documentation -> Getting Started
	docParentPage, err := panel.SaveContent(ctx, adminPr, "page", "", admin.ContentInput{
		Title:  "Documentation",
		Slug:   "documentation",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Root documentation hub."}},
	})
	if err != nil {
		t.Fatalf("SaveContent parent page: %v", err)
	}
	docChildPage, err := panel.SaveContent(ctx, adminPr, "page", "", admin.ContentInput{
		Title:    "Getting Started",
		Slug:     "getting-started",
		ParentID: docParentPage.ID,
		Status:   admin.StatusPublished,
		Blocks:   []admin.ContentBlock{{Type: "paragraph", Text: "Step-by-step compiler bootstrap guide."}},
	})
	if err != nil {
		t.Fatalf("SaveContent child page: %v", err)
	}

	tNov := time.Date(2026, time.November, 18, 15, 0, 0, 0, time.UTC)
	tOct := time.Date(2026, time.October, 5, 10, 0, 0, 0, time.UTC)

	mainPost, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:    "Zero-Allocation SSA Register Allocator",
		Slug:     "ssa-register-allocator",
		Status:   admin.StatusPublished,
		AuthorID: adaUser.ID,
		PublishAt: &tNov,
		Excerpt:  "Designing a linear-scan SSA register allocator in pure Go.",
		TermIDs:  []string{catCompilers.ID, tagZeroDeps.ID},
		Fields: map[string]any{
			"reading_difficulty": "advanced",
			"benchmark_ns":       "42",
		},
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Our compiler backend eliminates heap allocations during register coalescing and spill slot assignment."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent mainPost: %v", err)
	}

	secondPost, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:     "Deterministic Arena Allocator Notes",
		Slug:      "arena-allocator-notes",
		Status:    admin.StatusPublished,
		AuthorID:  adminPr.ID,
		PublishAt: &tOct,
		Excerpt:   "Slab arena lifecycles for HTTP request scratch buffers.",
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Scratch arenas amortize allocator pressure under bursty concurrency <script>alert(1)</script>."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent secondPost: %v", err)
	}
	_ = secondPost

	// Save hierarchical Navigation Menu (`primary`) referencing docParentPage + nested child link
	if _, err := panel.SaveMenu(ctx, adminPr, "primary", "Primary Header Menu", []admin.MenuItem{
		{
			ID:         "mi_docs",
			Label:      "Docs Hub",
			URL:        "/pages/" + docParentPage.Slug,
			ContentID:  docParentPage.ID,
			Type:       "page",
			ObjectSlug: "page",
			Children: []admin.MenuItem{
				{
					ID:         "mi_getting_started",
					Label:      "Quickstart Child",
					URL:        "/pages/" + docChildPage.Slug,
					ContentID:  docChildPage.ID,
					Type:       "page",
					ObjectSlug: "page",
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveMenu primary: %v", err)
	}

	// -------------------------------------------------------------------------
	// 1. Threaded Public Comments, Reply-to-Comment & Discussion Enforcement
	// -------------------------------------------------------------------------
	if _, err := panel.SaveDiscussionSettings(ctx, adminPr, admin.DiscussionSettings{
		DefaultCommentStatus:     "open",
		RequireNameEmail:         true,
		ShowCommentsCookiesOptIn: true,
		ThreadComments:           true,
		ThreadCommentsDepth:      3,
		PageComments:             true,
		CommentsPerPage:          2,
		DefaultCommentsPage:      "newest",
		CommentOrder:             "asc",
		CommentMaxLinks:          5,
		CommentRateLimitPerMin:   50,
		ShowAvatars:              true,
		AvatarRating:             "G",
		AvatarDefault:            "identicon",
	}); err != nil {
		t.Fatalf("SaveDiscussionSettings: %v", err)
	}

	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://systems.rawgo.dev"})

	// Submit Root Comment 1 via native WordPress `/wp-comments-post.php` with cookie opt-in!
	cmtForm := url.Values{
		"comment_post_ID":            {mainPost.ID},
		"author":                     {"Linus Reader"},
		"email":                      {"linus@example.org"},
		"url":                        {"https://kernel.example.org"},
		"comment":                    {"Root thread question on register pressure."},
		"wp-comment-cookies-consent": {"yes"},
	}
	postCmtReq := httptest.NewRequest(http.MethodPost, "/wp-comments-post.php", strings.NewReader(cmtForm.Encode()))
	postCmtReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postCmtRec := httptest.NewRecorder()
	pubSite.ServeHTTP(postCmtRec, postCmtReq)
	if postCmtRec.Code != http.StatusSeeOther || !strings.Contains(postCmtRec.Header().Get("Location"), "#comment-") {
		t.Fatalf("expected 303 redirect to #comment-..., got %d loc=%q", postCmtRec.Code, postCmtRec.Header().Get("Location"))
	}
	var hasAuthorCookie bool
	for _, ck := range postCmtRec.Result().Cookies() {
		if ck.Name == "rg_comment_author" && strings.Contains(ck.Value, "Linus") {
			hasAuthorCookie = true
		}
	}
	if !hasAuthorCookie {
		t.Fatalf("expected rg_comment_author cookie to be set when wp-comment-cookies-consent=yes")
	}

	approvedList := panel.ListApprovedCommentsForContent("", mainPost.ID)
	if len(approvedList) != 1 {
		t.Fatalf("expected 1 approved comment, got %d", len(approvedList))
	}
	rootCmt1 := approvedList[0]

	// Create depth-2 reply, depth-3 reply, and verify depth-4 reply clamps cleanly to depth-3 parent!
	replyDepth2, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   mainPost.ID,
		ParentID:    rootCmt1.ID,
		AuthorName:  "Ken Thompson",
		AuthorEmail: "ken@example.org",
		Body:        "Depth 2 reply about live intervals.",
	})
	if err != nil {
		t.Fatalf("SubmitComment depth2: %v", err)
	}
	replyDepth3, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   mainPost.ID,
		ParentID:    replyDepth2.ID,
		AuthorName:  "Rob Pike",
		AuthorEmail: "rob@example.org",
		Body:        "Depth 3 nested reply at max depth.",
	})
	if err != nil {
		t.Fatalf("SubmitComment depth3: %v", err)
	}
	replyDepth4Clamped, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   mainPost.ID,
		ParentID:    replyDepth3.ID,
		AuthorName:  " Brian Kernighan ",
		AuthorEmail: "bwk@example.org",
		Body:        "Attempted depth 4 reply clamped to depth 3.",
	})
	if err != nil {
		t.Fatalf("SubmitComment depth4: %v", err)
	}
	if replyDepth4Clamped.ParentID != replyDepth2.ID {
		t.Fatalf("expected depth-4 reply ParentID to clamp to depth-2 comment %q (ThreadCommentsDepth=3), got %q", replyDepth2.ID, replyDepth4Clamped.ParentID)
	}

	// Add 2 more root comments so TotalRoots = 3 (> CommentsPerPage = 2) -> triggers 2 comment pages!
	for i := 2; i <= 3; i++ {
		if _, err := panel.SubmitComment(ctx, "", admin.CommentInput{
			ContentID:   mainPost.ID,
			AuthorName:  "Reader Root",
			AuthorEmail: "reader@example.org",
			Body:        "Top-level comment thread #" + string(rune('0'+i)),
		}); err != nil {
			t.Fatalf("SubmitComment root %d: %v", i, err)
		}
	}

	// Default GET /posts/ssa-register-allocator defaults to newest page (cpage=2) and shows pagination!
	defaultPostRec := httptest.NewRecorder()
	pubSite.ServeHTTP(defaultPostRec, httptest.NewRequest(http.MethodGet, "/posts/"+mainPost.Slug, nil))
	assertPublicStrictCSP(t, "GET /posts/ssa-register-allocator", defaultPostRec)
	defaultPostHTML := defaultPostRec.Body.String()
	for _, needle := range []string{
		`6 Response(s)`,
		`aria-label="Comments pagination"`,
		`<span class="page-numbers current" aria-current="page">2</span>`,
		`Top-level comment thread #3`,
		`href="/posts/ssa-register-allocator/feed.xml"`,
	} {
		if !strings.Contains(defaultPostHTML, needle) {
			t.Fatalf("single post default page missing %q", needle)
		}
	}

	// GET ?cpage=1&replytocom={rootCmt1.ID} shows nested <ol class="children">, identicon <svg>, Reply link, and Cancel reply!
	cpage1Rec := httptest.NewRecorder()
	pubSite.ServeHTTP(cpage1Rec, httptest.NewRequest(http.MethodGet, "/posts/"+mainPost.Slug+"?cpage=1&replytocom="+url.QueryEscape(rootCmt1.ID), nil))
	assertPublicStrictCSP(t, "GET /posts/ssa-register-allocator?cpage=1&replytocom", cpage1Rec)
	cpage1HTML := cpage1Rec.Body.String()
	for _, needle := range []string{
		`<ol class="wp-comment-list">`,
		`<ol class="children">`,
		`class="wp-comment-avatar"`,
		`?replytocom=` + url.QueryEscape(rootCmt1.ID) + `#respond`,
		`Leave a Reply to Linus Reader`,
		`id="cancel-comment-reply-link"`,
		`<input type="hidden" name="parent_id" value="` + rootCmt1.ID + `">`,
	} {
		if !strings.Contains(cpage1HTML, needle) {
			t.Fatalf("cpage=1 replytocom view missing %q", needle)
		}
	}
	// Max-depth comment (replyDepth3 at depth 3 == ThreadCommentsDepth) must NOT render a Reply link!
	if strings.Contains(cpage1HTML, `?replytocom=`+url.QueryEscape(replyDepth3.ID)+`#respond`) {
		t.Fatalf("expected depth-3 comment at ThreadCommentsDepth=3 not to render a Reply link")
	}

	// Toggle CommentRegistration=true & ShowAvatars=false -> verify avatars hidden & must-log-in prompt shown!
	if _, err := panel.SaveDiscussionSettings(ctx, adminPr, admin.DiscussionSettings{
		DefaultCommentStatus:   "open",
		RequireNameEmail:       true,
		CommentRegistration:    true,
		ThreadComments:         true,
		ThreadCommentsDepth:    3,
		CommentOrder:           "asc",
		CommentRateLimitPerMin: 50,
		ShowAvatars:            false,
	}); err != nil {
		t.Fatalf("SaveDiscussionSettings registration: %v", err)
	}
	mustLoginRec := httptest.NewRecorder()
	pubSite.ServeHTTP(mustLoginRec, httptest.NewRequest(http.MethodGet, "/posts/"+mainPost.Slug, nil))
	mustLoginHTML := mustLoginRec.Body.String()
	if strings.Contains(mustLoginHTML, `class="wp-comment-avatar"`) {
		t.Fatalf("expected ShowAvatars=false to omit .wp-comment-avatar")
	}
	if !strings.Contains(mustLoginHTML, `class="must-log-in"`) || !strings.Contains(mustLoginHTML, `/admin/login?redirect_to=`) {
		t.Fatalf("expected CommentRegistration=true to render must-log-in link")
	}

	// Toggle CloseCommentsForOldPosts=true (7 days) -> secondPost (Oct 2026, >30 days old) shows "Comments are closed." when it has an approved comment
	if _, err := panel.SaveDiscussionSettings(ctx, adminPr, admin.DiscussionSettings{
		DefaultCommentStatus:   "open",
		CommentRateLimitPerMin: 50,
	}); err != nil {
		t.Fatalf("reset DiscussionSettings: %v", err)
	}
	if _, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   secondPost.ID,
		AuthorName:  "Early Reader",
		AuthorEmail: "early@example.org",
		Body:        "Comment posted while thread was open.",
	}); err != nil {
		t.Fatalf("SubmitComment on secondPost: %v", err)
	}
	if _, err := panel.SaveDiscussionSettings(ctx, adminPr, admin.DiscussionSettings{
		DefaultCommentStatus:     "open",
		CloseCommentsForOldPosts: true,
		CloseCommentsDaysOld:     7,
		ThreadComments:           true,
		ThreadCommentsDepth:      3,
		CommentRateLimitPerMin:   50,
	}); err != nil {
		t.Fatalf("SaveDiscussionSettings close old: %v", err)
	}
	closedPostRec := httptest.NewRecorder()
	pubSite.ServeHTTP(closedPostRec, httptest.NewRequest(http.MethodGet, "/posts/"+secondPost.Slug, nil))
	closedHTML := closedPostRec.Body.String()
	if !strings.Contains(closedHTML, "Comment posted while thread was open.") || !strings.Contains(closedHTML, `<p class="no-comments">Comments are closed.</p>`) {
		t.Fatalf("expected old post to display approved comments + Comments are closed notice")
	}

	// -------------------------------------------------------------------------
	// 2. Full WXR 1.2 XML Export & Importer Round-Trip (`Tools -> Export / Import`)
	// -------------------------------------------------------------------------
	expReq := httptest.NewRequest(http.MethodGet, "/admin/api/tools/export?format=wxr", nil)
	expReq.Header.Set("X-Test-Admin", "1")
	expRec := httptest.NewRecorder()
	panel.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on WXR export, got %d: %s", expRec.Code, expRec.Body.String())
	}
	wxrBytes := expRec.Body.Bytes()
	wxrStr := string(wxrBytes)
	for _, needle := range []string{
		`<wp:wxr_version>1.2</wp:wxr_version>`,
		`<wp:author_login><![CDATA[ada-lovelace]]></wp:author_login>`,
		`<wp:category_parent>systems</wp:category_parent>`,
		`<wp:term_taxonomy>nav_menu</wp:term_taxonomy>`,
		`<wp:post_type>nav_menu_item</wp:post_type>`,
		`<wp:post_parent>`,
		`<wp:comment_parent>`,
	} {
		if !strings.Contains(wxrStr, needle) {
			t.Fatalf("exported WXR 1.2 XML missing %q", needle)
		}
	}

	// Verify filtered export (`category_slug=compilers&start_date=2026-11&end_date=2026-11`) excludes October post!
	fltExpReq := httptest.NewRequest(http.MethodGet, "/admin/api/tools/export?format=wxr&category_slug=compilers&start_date=2026-11&end_date=2026-11", nil)
	fltExpReq.Header.Set("X-Test-Admin", "1")
	fltExpRec := httptest.NewRecorder()
	panel.ServeHTTP(fltExpRec, fltExpReq)
	if !strings.Contains(fltExpRec.Body.String(), "Zero-Allocation SSA Register Allocator") ||
		strings.Contains(fltExpRec.Body.String(), "Deterministic Arena Allocator Notes") {
		t.Fatalf("filtered WXR export did not honor category_slug + start_date/end_date")
	}

	// Upload WXR 1.2 XML into a brand-new Panel via `POST /admin/tools/import` (`create_missing_authors=true`)!
	destPanel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "Imported Destination Site",
		SiteURL:    "https://dest.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v22-dest-secret-signing-key-32b!"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			return adminPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("destPanel New: %v", err)
	}
	impTokenRec := httptest.NewRecorder()
	destPanel.ServeHTTP(impTokenRec, httptest.NewRequest(http.MethodGet, "/admin/tools/import?importer=wxr", nil))
	assertStrictCSPAndAccessibleHTML(t, "GET /admin/tools/import?importer=wxr", impTokenRec)
	impCSRF := destPanel.IssueCSRFToken(adminPr)

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("_csrf", impCSRF)
	_ = mw.WriteField("format", "wxr")
	_ = mw.WriteField("create_missing_authors", "true")
	fw, err := mw.CreateFormFile("file", "rawgo-export.wxr.xml")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write(wxrBytes)
	_ = mw.Close()

	impPostReq := httptest.NewRequest(http.MethodPost, "/admin/tools/import", &mpBuf)
	impPostReq.Header.Set("Content-Type", mw.FormDataContentType())
	impPostRec := httptest.NewRecorder()
	destPanel.ServeHTTP(impPostRec, impPostReq)
	assertStrictCSPAndAccessibleHTML(t, "POST /admin/tools/import", impPostRec)
	if !strings.Contains(impPostRec.Body.String(), "All done (wxr, dry_run=false)") || !strings.Contains(impPostRec.Body.String(), "+2 authors") {
		t.Fatalf("unexpected import response HTML:\n%s", impPostRec.Body.String())
	}

	// Verify auto-created author `ada-lovelace`
	importedAda, okAda := destPanel.ResolveAuthorArchiveUser("", "ada-lovelace")
	if !okAda || importedAda.DisplayName != "Ada Lovelace" {
		t.Fatalf("expected auto-created author Ada Lovelace, got ok=%v user=%+v", okAda, importedAda)
	}

	// Verify hierarchical category `compilers` has ParentID pointing to imported `systems`
	destCats := destPanel.ListTerms("", "category")
	catMap := make(map[string]admin.Term)
	for _, c := range destCats {
		catMap[c.Slug] = c
	}
	if catMap["compilers"].ParentID == "" || catMap["compilers"].ParentID != catMap["systems"].ID {
		t.Fatalf("expected imported compilers ParentID=%q, got %q", catMap["systems"].ID, catMap["compilers"].ParentID)
	}

	// Verify hierarchical page `getting-started` has ParentID pointing to imported `documentation`
	destPages := destPanel.ListContent("", "page", "", "")
	pageMap := make(map[string]admin.ContentItem)
	for _, pg := range destPages {
		pageMap[pg.Slug] = pg
	}
	if pageMap["getting-started"].ParentID == "" || pageMap["getting-started"].ParentID != pageMap["documentation"].ID {
		t.Fatalf("expected imported getting-started ParentID=%q, got %q", pageMap["documentation"].ID, pageMap["getting-started"].ParentID)
	}

	// Verify imported post custom fields, author assignment, and 3-level threaded comments!
	destPosts := destPanel.ListContent("", "post", "", "")
	var impMainPost *admin.ContentItem
	for _, pt := range destPosts {
		if pt.Slug == "ssa-register-allocator" {
			cp := pt
			impMainPost = &cp
			break
		}
	}
	if impMainPost == nil || impMainPost.AuthorID != importedAda.ID || impMainPost.Fields["reading_difficulty"] != "advanced" {
		t.Fatalf("unexpected imported post: %+v", impMainPost)
	}
	impCmts := destPanel.ListApprovedCommentsForContent("", impMainPost.ID)
	if len(impCmts) != 6 {
		t.Fatalf("expected 6 imported comments on ssa-register-allocator, got %d", len(impCmts))
	}
	cmtByAuthor := make(map[string]admin.Comment)
	for _, cm := range impCmts {
		cmtByAuthor[cm.AuthorName] = cm
	}
	if cmtByAuthor["Ken Thompson"].ParentID != cmtByAuthor["Linus Reader"].ID ||
		cmtByAuthor["Rob Pike"].ParentID != cmtByAuthor["Ken Thompson"].ID {
		t.Fatalf("expected 3-level comment ParentID hierarchy to survive WXR round-trip")
	}

	// Verify imported Primary NavigationMenu has nested child item AND remapped ContentID!
	impMenu, okMenu := destPanel.GetMenu("", "primary")
	if !okMenu || len(impMenu.Items) != 1 || len(impMenu.Items[0].Children) != 1 {
		t.Fatalf("expected imported primary menu with 1 root + 1 nested child, got ok=%v menu=%+v", okMenu, impMenu)
	}
	if impMenu.Items[0].ContentID != pageMap["documentation"].ID ||
		impMenu.Items[0].Children[0].ContentID != pageMap["getting-started"].ID {
		t.Fatalf("expected menu item ContentIDs to remap to imported pages: root=%q child=%q",
			impMenu.Items[0].ContentID, impMenu.Items[0].Children[0].ContentID)
	}

	// -------------------------------------------------------------------------
	// 3. Per-Taxonomy / Per-Author Syndication Feeds & Highlighted Public Search
	// -------------------------------------------------------------------------
	// Parent category `/category/systems/feed.xml` includes posts from child category `Compilers`!
	catFeedRec := httptest.NewRecorder()
	pubSite.ServeHTTP(catFeedRec, httptest.NewRequest(http.MethodGet, "/category/systems/feed.xml", nil))
	if catFeedRec.Code != http.StatusOK ||
		!strings.Contains(catFeedRec.Body.String(), "Systems – RawGo Systems Journal") ||
		!strings.Contains(catFeedRec.Body.String(), "Zero-Allocation SSA Register Allocator") ||
		strings.Contains(catFeedRec.Body.String(), "Deterministic Arena Allocator Notes") {
		t.Fatalf("unexpected /category/systems/feed.xml:\n%s", catFeedRec.Body.String())
	}

	// Tag JSON Feed `/tag/zero-deps/feed.json`
	tagJSONRec := httptest.NewRecorder()
	pubSite.ServeHTTP(tagJSONRec, httptest.NewRequest(http.MethodGet, "/tag/zero-deps/feed.json", nil))
	if tagJSONRec.Code != http.StatusOK || !strings.Contains(tagJSONRec.Body.String(), "Zero Deps – RawGo Systems Journal") {
		t.Fatalf("unexpected /tag/zero-deps/feed.json:\n%s", tagJSONRec.Body.String())
	}

	// Author RSS & Atom feeds `/author/ada-lovelace/feed.xml` & `/author/ada-lovelace/atom.xml`
	authFeedRec := httptest.NewRecorder()
	pubSite.ServeHTTP(authFeedRec, httptest.NewRequest(http.MethodGet, "/author/ada-lovelace/feed.xml", nil))
	if authFeedRec.Code != http.StatusOK ||
		!strings.Contains(authFeedRec.Body.String(), "Ada Lovelace – RawGo Systems Journal") ||
		!strings.Contains(authFeedRec.Body.String(), "Zero-Allocation SSA Register Allocator") ||
		strings.Contains(authFeedRec.Body.String(), "Deterministic Arena Allocator Notes") {
		t.Fatalf("unexpected /author/ada-lovelace/feed.xml:\n%s", authFeedRec.Body.String())
	}

	// Per-post & sitewide comments RSS feeds (`/posts/{slug}/feed.xml`, `/comments/feed.xml`)
	cmtFeedRec := httptest.NewRecorder()
	pubSite.ServeHTTP(cmtFeedRec, httptest.NewRequest(http.MethodGet, "/posts/"+mainPost.Slug+"/feed.xml", nil))
	if cmtFeedRec.Code != http.StatusOK || !strings.Contains(cmtFeedRec.Body.String(), "Comment on Zero-Allocation SSA Register Allocator by Linus Reader") {
		t.Fatalf("unexpected post comments feed:\n%s", cmtFeedRec.Body.String())
	}

	// Category & Author HTML archives emit `<link rel="alternate" type="application/rss+xml"` discovery links!
	catHTMLRec := httptest.NewRecorder()
	pubSite.ServeHTTP(catHTMLRec, httptest.NewRequest(http.MethodGet, "/category/systems", nil))
	if !strings.Contains(catHTMLRec.Body.String(), `href="/category/systems/feed.xml"`) {
		t.Fatalf("category archive HTML missing feed discovery link")
	}
	authHTMLRec := httptest.NewRecorder()
	pubSite.ServeHTTP(authHTMLRec, httptest.NewRequest(http.MethodGet, "/author/ada-lovelace", nil))
	if !strings.Contains(authHTMLRec.Body.String(), `href="/author/ada-lovelace/feed.xml"`) {
		t.Fatalf("author archive HTML missing feed discovery link")
	}

	// Configure PostsPerPage=1 to verify highlighted search results + `?paged=2` pagination!
	if _, err := panel.SaveReadingSettings(ctx, adminPr, admin.ReadingSettings{
		ShowOnFront:   "posts",
		PostsPerPage:  1,
		PostsPerRSS:   10,
		RSSUseExcerpt: true,
	}); err != nil {
		t.Fatalf("SaveReadingSettings: %v", err)
	}

	searchP1Rec := httptest.NewRecorder()
	pubSite.ServeHTTP(searchP1Rec, httptest.NewRequest(http.MethodGet, "/?s=allocator", nil))
	assertPublicStrictCSP(t, "GET /?s=allocator", searchP1Rec)
	searchP1HTML := searchP1Rec.Body.String()
	for _, needle := range []string{
		`<search><form class="wp-site-search-form"`,
		`2 matching entry(s)`,
		`<mark class="wp-search-highlight">Allocator</mark>`,
		`<mark class="wp-search-highlight">allocator</mark>`,
		`aria-label="Search results pagination"`,
		`href="/?s=allocator&amp;paged=2"`,
	} {
		if !strings.Contains(searchP1HTML, needle) {
			t.Fatalf("search page 1 missing %q:\n%s", needle, searchP1HTML)
		}
	}

	searchP2Rec := httptest.NewRecorder()
	pubSite.ServeHTTP(searchP2Rec, httptest.NewRequest(http.MethodGet, "/?s=allocator&paged=2", nil))
	assertPublicStrictCSP(t, "GET /?s=allocator&paged=2", searchP2Rec)
	searchP2HTML := searchP2Rec.Body.String()
	if !strings.Contains(searchP2HTML, `<span class="page-numbers current" aria-current="page">2</span>`) ||
		!strings.Contains(searchP2HTML, `<mark class="wp-search-highlight">Allocator</mark>`) {
		t.Fatalf("search page 2 missing pagination state or highlight:\n%s", searchP2HTML)
	}
	if strings.Contains(searchP2HTML, "<script>alert(1)</script>") {
		t.Fatalf("unescaped HTML leaked into search snippet!")
	}
}
