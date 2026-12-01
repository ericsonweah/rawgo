package admin_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV18RevisionsDiffCommentsQuickEditAndSettingsParity(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	adminPr := &admin.Principal{
		ID:           "admin",
		Name:         "Ada Operator",
		Email:        "ada@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}
	panel, err := admin.New(admin.Config{
		DataDir: dataDir,
		SiteURL: "https://journal.rawgo.dev",
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return adminPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	csrf := panel.IssueCSRFToken(adminPr)

	// -------------------------------------------------------------------------
	// 1. Revisions Side-by-Side Diff Viewer (revision.php)
	// -------------------------------------------------------------------------
	post, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:      "Compiler Pipeline Draft",
		Slug:       "compiler-pipeline",
		Blocks:     []admin.ContentBlock{{Type: "paragraph", Text: "First pass lexer and parser overview."}},
		ChangeNote: "Initial draft",
	})
	if err != nil {
		t.Fatalf("SaveContent v1: %v", err)
	}
	// Revision v2: modify title and paragraph words
	post, err = panel.SaveContent(ctx, adminPr, "post", post.ID, admin.ContentInput{
		Title:      "Compiler Pipeline Architecture",
		Slug:       "compiler-pipeline",
		Blocks:     []admin.ContentBlock{{Type: "paragraph", Text: "Second pass streaming lexer and SSA parser overview."}},
		ChangeNote: "Expanded SSA notes",
	})
	if err != nil {
		t.Fatalf("SaveContent v2: %v", err)
	}
	// Revision v3: publish + add code block
	post, err = panel.SaveContent(ctx, adminPr, "post", post.ID, admin.ContentInput{
		Title:  "Compiler Pipeline Architecture",
		Slug:   "compiler-pipeline",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Second pass streaming lexer and SSA parser overview."},
			{Type: "code", Language: "go", Text: "go build ./..."},
		},
		ChangeNote: "Added Go build snippet",
	})
	if err != nil {
		t.Fatalf("SaveContent v3: %v", err)
	}

	// Editor screen links to /revisions
	edRec := httptest.NewRecorder()
	panel.ServeHTTP(edRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID, nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post/{id}", edRec)
	if !strings.Contains(edRec.Body.String(), "/revisions\">Browse Revisions</a>") {
		t.Fatal("expected editor Revisions accordion to link to /revisions")
	}

	// Default Revisions Diff screen (compares v2 -> v3)
	revRec := httptest.NewRecorder()
	panel.ServeHTTP(revRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID+"/revisions", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post/{id}/revisions", revRec)
	revHTML := revRec.Body.String()
	for _, want := range []string{
		`Compare Revisions of`,
		`id="rg-revision-slider"`,
		`data-rg-rev-compare-two=`,
		`class="diff"`,
		`class="diff-addedline"`,
		`<ins>`,
		`Current Revision`,
		`Restore This Revision`,
	} {
		if !strings.Contains(revHTML, want) {
			t.Fatalf("revisions screen missing %s", want)
		}
	}

	// Compare any two revisions (?from=1&to=3&compare_two=1): word-level <del>First</del> -> <ins>Second</ins>
	cmpTwoRec := httptest.NewRecorder()
	panel.ServeHTTP(cmpTwoRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID+"/revisions?from=1&to=2&compare_two=1", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post/{id}/revisions?compare_two=1", cmpTwoRec)
	cmpTwoHTML := cmpTwoRec.Body.String()
	for _, want := range []string{
		`<del>First</del>`,
		`<ins>Second`,
		`id="rev-from-sel"`,
		`id="rev-to-sel"`,
	} {
		if !strings.Contains(cmpTwoHTML, want) {
			t.Fatalf("compare-two revisions screen missing %s", want)
		}
	}

	// Restore revision v1 via POST /admin/cms/post/{id}/rollback
	rbForm := url.Values{"_csrf": {csrf}, "revision": {"1"}}
	rbReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post/"+post.ID+"/rollback", strings.NewReader(rbForm.Encode()))
	rbReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rbRec := httptest.NewRecorder()
	panel.ServeHTTP(rbRec, rbReq)
	if rbRec.Code != http.StatusSeeOther {
		t.Fatalf("POST rollback expected 303, got %d", rbRec.Code)
	}
	afterRB, _, _ := panel.GetContent("", "post", post.ID)
	if afterRB.Title != "Compiler Pipeline Draft" || afterRB.CurrentRevision != 4 {
		t.Fatalf("expected restored v1 title as v4, got title=%q rev=%d", afterRB.Title, afterRB.CurrentRevision)
	}
	_, _ = panel.TransitionContent(ctx, adminPr, "post", post.ID, admin.StatusPublished, nil)

	// -------------------------------------------------------------------------
	// 2. Comments Inline Quick Edit, Threaded Reply & Bulk Delete (edit-comments.php)
	// -------------------------------------------------------------------------
	readerCmt, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   post.ID,
		AuthorName:  "Linus Reader",
		AuthorEmail: "linus@example.org",
		AuthorURL:   "https://linus.example.org",
		AuthorIP:    "203.0.113.42",
		Body:        "Does the lexer allocate per token?",
	})
	if err != nil {
		t.Fatalf("SubmitComment: %v", err)
	}
	// Hold comment as pending first to verify Approve-and-Reply flow
	if _, err := panel.ModerateComment(ctx, adminPr, readerCmt.ID, "unapprove"); err != nil {
		t.Fatalf("ModerateComment unapprove: %v", err)
	}

	cmtListRec := httptest.NewRecorder()
	panel.ServeHTTP(cmtListRec, httptest.NewRequest(http.MethodGet, "/admin/comments", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/comments", cmtListRec)
	cmtListHTML := cmtListRec.Body.String()
	for _, want := range []string{
		`id="qe-cmt-` + readerCmt.ID + `"`,
		`id="reply-` + readerCmt.ID + `"`,
		`Quick&nbsp;Edit`,
		`Approve and Reply`,
		`id="bulk-action-selector-bottom"`,
		`id="doaction2"`,
	} {
		if !strings.Contains(cmtListHTML, want) {
			t.Fatalf("/admin/comments missing V18 inline Quick Edit / Reply landmark %s", want)
		}
	}

	// Inline Quick Edit POST /admin/comments/{id}/quick-edit (preserves "pending" status!)
	qeCmtForm := url.Values{
		"_csrf":        {csrf},
		"author_name":  {"Linus Kernel Reader"},
		"author_email": {"linus@kernel.example"},
		"author_url":   {"https://kernel.example"},
		"body":         {"Does the streaming lexer allocate zero heap bytes per token?"},
	}
	qeCmtReq := httptest.NewRequest(http.MethodPost, "/admin/comments/"+readerCmt.ID+"/quick-edit", strings.NewReader(qeCmtForm.Encode()))
	qeCmtReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	qeCmtRec := httptest.NewRecorder()
	panel.ServeHTTP(qeCmtRec, qeCmtReq)
	if qeCmtRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/comments/{id}/quick-edit expected 303, got %d", qeCmtRec.Code)
	}
	qRes := panel.QueryComments(adminPr, admin.CommentQuery{Status: "pending"})
	if len(qRes.Items) != 1 || qRes.Items[0].AuthorName != "Linus Kernel Reader" || !strings.Contains(qRes.Items[0].Body, "zero heap bytes") {
		t.Fatalf("expected Quick Edited comment to stay pending with updated author & body, got %+v", qRes.Items)
	}

	// In-Place Reply POST /admin/comments/{id}/reply -> approves parent + creates threaded reply
	replyForm := url.Values{
		"_csrf":      {csrf},
		"content_id": {post.ID},
		"body":       {"Zero heap allocations on the hot path — slices reference the input buffer."},
	}
	replyReq := httptest.NewRequest(http.MethodPost, "/admin/comments/"+readerCmt.ID+"/reply", strings.NewReader(replyForm.Encode()))
	replyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	replyRec := httptest.NewRecorder()
	panel.ServeHTTP(replyRec, replyReq)
	if replyRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/comments/{id}/reply expected 303, got %d", replyRec.Code)
	}
	afterReplyList := httptest.NewRecorder()
	panel.ServeHTTP(afterReplyList, httptest.NewRequest(http.MethodGet, "/admin/comments", nil))
	if !strings.Contains(afterReplyList.Body.String(), "In reply to <strong>Linus Kernel Reader</strong>") {
		t.Fatal("expected /admin/comments to show threaded 'In reply to Linus Kernel Reader' indicator")
	}

	// -------------------------------------------------------------------------
	// 3. Settings -> Writing, Reading & Discussion Parity + PublicSiteHandler
	// -------------------------------------------------------------------------
	for _, route := range []string{
		"/admin/settings?group=reading",
		"/admin/settings?group=writing",
		"/admin/settings?group=discussion",
		"/admin/options-reading",
		"/admin/options-writing",
		"/admin/options-discussion",
	} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		assertStrictCSPAndAccessibleHTML(t, route, rec)
	}

	// 3a. Settings -> Writing: set Default Post Category = "dispatches" -> new post inherits it automatically
	dispCat, err := panel.CreateTerm(ctx, adminPr, "category", "Dispatches", "dispatches", "", "")
	if err != nil {
		t.Fatalf("CreateTerm Dispatches: %v", err)
	}
	wrForm := url.Values{
		"_csrf":                     {csrf},
		"default_post_category":     {"dispatches"},
		"default_post_format":       {"aside"},
		"default_editor":            {"block"},
		"allow_editor_switch":       {"1"},
		"default_post_status":       {"draft"},
		"autosave_interval_seconds": {"45"},
		"mailserver_url":            {"imap.rawgo.dev"},
		"mailserver_port":           {"993"},
		"mailserver_login":          {"post@rawgo.dev"},
		"default_email_category":    {"dispatches"},
		"ping_sites":                {"https://ping.rawgo.dev/rpc"},
	}
	wrReq := httptest.NewRequest(http.MethodPost, "/admin/settings/writing", strings.NewReader(wrForm.Encode()))
	wrReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wrRec := httptest.NewRecorder()
	panel.ServeHTTP(wrRec, wrReq)
	if wrRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/settings/writing expected 303, got %d", wrRec.Code)
	}
	autoCatPost, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:  "Uncategorized Input Post",
		Slug:   "uncategorized-input-post",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Inherits default category."}},
	})
	if err != nil {
		t.Fatalf("SaveContent autoCatPost: %v", err)
	}
	if !slices.Contains(autoCatPost.TermIDs, dispCat.ID) {
		t.Fatalf("expected new post to inherit default_post_category %q, got %v", dispCat.ID, autoCatPost.TermIDs)
	}

	// 3b. Settings -> Reading: Static Homepage + Posts Page + Search Engine Visibility (noindex + /robots.txt)
	homePage, err := panel.SaveContent(ctx, adminPr, "page", "", admin.ContentInput{
		Title:  "Welcome Front Door",
		Slug:   "welcome-front-door",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Custom static homepage hero copy."}},
	})
	if err != nil {
		t.Fatalf("SaveContent homePage: %v", err)
	}
	postsIndexPage, err := panel.SaveContent(ctx, adminPr, "page", "", admin.ContentInput{
		Title:  "Engineering Journal",
		Slug:   "engineering-journal",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Placeholder replaced by blog index."}},
	})
	if err != nil {
		t.Fatalf("SaveContent postsIndexPage: %v", err)
	}
	_ = homePage
	_ = postsIndexPage

	// Reject assigning the exact same page to Homepage and Posts page (422)
	dupRdForm := url.Values{
		"_csrf":          {csrf},
		"show_on_front":  {"page"},
		"page_on_front":  {"welcome-front-door"},
		"page_for_posts": {"welcome-front-door"},
		"posts_per_page": {"5"},
		"posts_per_rss":  {"10"},
	}
	dupRdReq := httptest.NewRequest(http.MethodPost, "/admin/settings/reading", strings.NewReader(dupRdForm.Encode()))
	dupRdReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	dupRdRec := httptest.NewRecorder()
	panel.ServeHTTP(dupRdRec, dupRdReq)
	if dupRdRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 when Homepage == Posts page, got %d", dupRdRec.Code)
	}

	// Save valid static Homepage + Posts page + Discourage search engines
	rdForm := url.Values{
		"_csrf":                     {csrf},
		"show_on_front":             {"page"},
		"page_on_front":             {"welcome-front-door"},
		"page_for_posts":            {"engineering-journal"},
		"posts_per_page":            {"5"},
		"posts_per_rss":             {"12"},
		"rss_use_excerpt":           {"1"},
		"discourage_search_engines": {"1"},
	}
	rdReq := httptest.NewRequest(http.MethodPost, "/admin/settings/reading", strings.NewReader(rdForm.Encode()))
	rdReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rdRec := httptest.NewRecorder()
	panel.ServeHTTP(rdRec, rdReq)
	if rdRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/settings/reading expected 303, got %d", rdRec.Code)
	}

	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://journal.rawgo.dev"})

	// GET / serves Static Homepage ("Custom static homepage hero copy.") + <meta name="robots" content="noindex, nofollow">
	pubHomeRec := httptest.NewRecorder()
	pubSite.ServeHTTP(pubHomeRec, httptest.NewRequest(http.MethodGet, "/", nil))
	pubHomeHTML := pubHomeRec.Body.String()
	if !strings.Contains(pubHomeHTML, "Custom static homepage hero copy.") || !strings.Contains(pubHomeHTML, `content="noindex, nofollow"`) {
		t.Fatalf("expected / to render static homepage with noindex meta, got:\n%s", pubHomeHTML)
	}

	// GET /pages/engineering-journal serves the paginated Blog Index listing Compiler Pipeline Draft!
	pubPostsIdxRec := httptest.NewRecorder()
	pubSite.ServeHTTP(pubPostsIdxRec, httptest.NewRequest(http.MethodGet, "/pages/engineering-journal", nil))
	if !strings.Contains(pubPostsIdxRec.Body.String(), "Compiler Pipeline Draft") {
		t.Fatalf("expected /pages/engineering-journal to render blog index posts, got:\n%s", pubPostsIdxRec.Body.String())
	}

	// GET /robots.txt emits Disallow: /
	robotsRec := httptest.NewRecorder()
	pubSite.ServeHTTP(robotsRec, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))
	if !strings.Contains(robotsRec.Body.String(), "Disallow: /") {
		t.Fatalf("expected /robots.txt to contain Disallow: / when discourage_search_engines=true, got %q", robotsRec.Body.String())
	}

	// 3c. Settings -> Discussion: enable auto-close comments on posts older than 7 days
	dcForm := url.Values{
		"_csrf":                        {csrf},
		"default_pingback_flag":        {"1"},
		"default_ping_status":          {"open"},
		"default_comment_status":       {"open"},
		"require_name_email":           {"1"},
		"close_comments_for_old_posts": {"1"},
		"close_comments_days_old":      {"7"},
		"show_comments_cookies_opt_in": {"1"},
		"thread_comments":              {"1"},
		"thread_comments_depth":        {"4"},
		"comments_per_page":            {"25"},
		"default_comments_page":        {"newest"},
		"comment_order":                {"asc"},
		"comments_notify":              {"1"},
		"moderation_notify":            {"1"},
		"comment_max_links":            {"3"},
		"show_avatars":                 {"1"},
		"avatar_rating":                {"PG"},
		"avatar_default":               {"identicon"},
	}
	dcReq := httptest.NewRequest(http.MethodPost, "/admin/settings/discussion", strings.NewReader(dcForm.Encode()))
	dcReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	dcRec := httptest.NewRecorder()
	panel.ServeHTTP(dcRec, dcReq)
	if dcRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/settings/discussion expected 303, got %d", dcRec.Code)
	}

	// Backdate post to 30 days ago via QuickUpdateContent -> SubmitComment must reject with ErrForbidden!
	oldDate := time.Now().UTC().Add(-30 * 24 * time.Hour).Format("2006-01-02T15:04")
	if _, err := panel.QuickUpdateContent(ctx, adminPr, "post", post.ID, admin.QuickEditInput{Date: oldDate}); err != nil {
		t.Fatalf("QuickUpdateContent backdate: %v", err)
	}
	if _, oldCmtErr := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   post.ID,
		AuthorName:  "Late Visitor",
		AuthorEmail: "late@example.org",
		Body:        "Commenting after window closed.",
	}); !errors.Is(oldCmtErr, admin.ErrForbidden) {
		t.Fatalf("expected SubmitComment on 30-day-old post to return ErrForbidden, got %v", oldCmtErr)
	}

	// Cold reload persistence check
	reloaded, err := admin.New(admin.Config{
		DataDir:              dataDir,
		AllowUnauthenticated: true,
	})
	if err != nil {
		t.Fatalf("reload admin.New: %v", err)
	}
	if rdPersisted := reloaded.GetReadingSettings(""); rdPersisted.PageForPosts != "engineering-journal" || !rdPersisted.DiscourageSearchEngines {
		t.Fatalf("expected ReadingSettings to persist across restart, got %+v", rdPersisted)
	}
	if dcPersisted := reloaded.GetDiscussionSettings(""); dcPersisted.AvatarDefault != "identicon" || dcPersisted.ThreadCommentsDepth != 4 {
		t.Fatalf("expected DiscussionSettings to persist across restart, got %+v", dcPersisted)
	}
}
