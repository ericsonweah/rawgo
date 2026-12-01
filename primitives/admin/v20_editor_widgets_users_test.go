package admin_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV20EditorScreenOptionsWidgetsLivePreviewAndUserAuthorArchives(t *testing.T) {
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
	// 1. Post Editor Classic & Gutenberg Screen Options + Sticky Publish Box + Custom Fields
	// -------------------------------------------------------------------------
	post, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:  "Zero-Dependency Scheduler Internals",
		Slug:   "scheduler-internals",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Work-stealing runqueues in Go."}},
	})
	if err != nil {
		t.Fatalf("SaveContent post: %v", err)
	}

	for _, editorRoute := range []string{
		"/admin/cms/post/new",
		"/admin/cms/post/new?classic=1",
		"/admin/cms/post/" + post.ID,
		"/admin/cms/post/" + post.ID + "?classic=1",
		"/admin/cms/page/new?classic=1",
	} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, editorRoute, nil))
		assertStrictCSPAndAccessibleHTML(t, editorRoute, rec)
	}

	classicRec := httptest.NewRecorder()
	panel.ServeHTTP(classicRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID+"?classic=1", nil))
	classicHTML := classicRec.Body.String()
	for _, needle := range []string{
		`id="edit-slug-box"`,
		`id="editable-post-name"`,
		`scheduler-internals`,
		`id="submitdiv"`,
		`id="post-visibility-select"`,
		`Stick this post to the front page`,
		`id="postcustom"`,
		`id="commentstatusdiv"`,
		`id="slugdiv"`,
	} {
		if !strings.Contains(classicHTML, needle) {
			t.Fatalf("Classic Editor missing %q", needle)
		}
	}

	// Submit Classic Editor form with Sticky=true, Custom Field (`new_meta_key` / `new_meta_value`), and comma-separated `new_tag_names`
	saveClassicForm := url.Values{
		"_csrf":           {csrf},
		"_intent":         {"publish"},
		"title":           {"Zero-Dependency Scheduler Internals"},
		"slug":            {"zero-dep-scheduler"},
		"visibility":      {"public"},
		"sticky":          {"true"},
		"comment_status":  {"open"},
		"blocks_json":     {`[{"type":"paragraph","text":"Work-stealing runqueues in Go."}]`},
		"new_meta_key":    {"editorial_badge"},
		"new_meta_value":  {"Featured Deep Dive"},
		"new_tag_names":   {"Runtime, Concurrency"},
	}
	saveReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post/"+post.ID, strings.NewReader(saveClassicForm.Encode()))
	saveReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	saveRec := httptest.NewRecorder()
	panel.ServeHTTP(saveRec, saveReq)
	if saveRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/cms/post/{id} expected 303, got %d body=%s", saveRec.Code, saveRec.Body.String())
	}

	updatedPost, _, err := panel.GetContent("", "post", post.ID)
	if err != nil {
		t.Fatalf("GetContent updatedPost: %v", err)
	}
	if !updatedPost.Sticky || updatedPost.Slug != "zero-dep-scheduler" || updatedPost.Status != admin.StatusPublished {
		t.Fatalf("expected published sticky post with updated slug, got %+v", updatedPost)
	}
	if gotBadge := updatedPost.Fields["editorial_badge"]; gotBadge != "Featured Deep Dive" {
		t.Fatalf("expected postcustom field editorial_badge='Featured Deep Dive', got %#v", gotBadge)
	}
	if len(updatedPost.TermIDs) < 2 {
		t.Fatalf("expected auto-created comma-separated tags attached, got TermIDs=%v", updatedPost.TermIDs)
	}

	// Delete the ad-hoc custom field via `custom_meta_delete`
	delMetaForm := url.Values{
		"_csrf":              {csrf},
		"_intent":            {"publish"},
		"title":              {updatedPost.Title},
		"slug":               {updatedPost.Slug},
		"visibility":         {"public"},
		"sticky":             {"true"},
		"blocks_json":        {`[{"type":"paragraph","text":"Work-stealing runqueues in Go."}]`},
		"custom_meta_key":    {"editorial_badge"},
		"custom_meta_value":  {"Featured Deep Dive"},
		"custom_meta_delete": {"editorial_badge"},
	}
	delMetaReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post/"+post.ID, strings.NewReader(delMetaForm.Encode()))
	delMetaReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	delMetaRec := httptest.NewRecorder()
	panel.ServeHTTP(delMetaRec, delMetaReq)
	if delMetaRec.Code != http.StatusSeeOther {
		t.Fatalf("POST custom_meta_delete expected 303, got %d", delMetaRec.Code)
	}
	afterDelPost, _, _ := panel.GetContent("", "post", post.ID)
	if _, stillExists := afterDelPost.Fields["editorial_badge"]; stillExists {
		t.Fatalf("expected custom_meta_delete to remove editorial_badge, got %+v", afterDelPost.Fields)
	}

	// Toggle Screen Options (`POST /admin/preferences`) to hide `postcustom` and `slugdiv` on `cms:post`
	prefForm := url.Values{
		"_csrf":             {csrf},
		"screen_key":        {"cms:post"},
		"all_metaboxes":     {"slugdiv", "postexcerpt", "postcustom", "commentstatusdiv", "revisionsdiv"},
		"visible_metaboxes": {"postexcerpt", "commentstatusdiv", "revisionsdiv"},
		"return_to":         {"/admin/cms/post/" + post.ID + "?classic=1"},
	}
	prefReq := httptest.NewRequest(http.MethodPost, "/admin/preferences", strings.NewReader(prefForm.Encode()))
	prefReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	prefRec := httptest.NewRecorder()
	panel.ServeHTTP(prefRec, prefReq)
	if prefRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/preferences expected 303, got %d", prefRec.Code)
	}

	classicHiddenRec := httptest.NewRecorder()
	panel.ServeHTTP(classicHiddenRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID+"?classic=1", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post/"+post.ID+"?classic=1", classicHiddenRec)
	if strings.Contains(classicHiddenRec.Body.String(), `id="postcustom"`) || strings.Contains(classicHiddenRec.Body.String(), `id="slugdiv"`) {
		t.Fatalf("expected Screen Options hidden metaboxes postcustom & slugdiv to be omitted")
	}

	// -------------------------------------------------------------------------
	// 2. Appearance -> Widgets Inactive Shelf, Sidebar Chooser & Live Preview
	// -------------------------------------------------------------------------
	wdgGetRec := httptest.NewRecorder()
	panel.ServeHTTP(wdgGetRec, httptest.NewRequest(http.MethodGet, "/admin/widgets", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/widgets", wdgGetRec)
	for _, needle := range []string{
		`class="widgets-chooser"`,
		`Assign to Sidebar`,
		`id="wp_inactive_widgets"`,
		`class="rg-widget-area-live-preview"`,
		`Preview Rendered Area Output`,
	} {
		if !strings.Contains(wdgGetRec.Body.String(), needle) {
			t.Fatalf("/admin/widgets missing %q", needle)
		}
	}

	// Add widget at TOP of primary-sidebar via chooser (`position=top`)
	addTopForm := url.Values{
		"_csrf":    {csrf},
		"_intent":  {"add_widget"},
		"kind":     {"text"},
		"area_id":  {"primary-sidebar"},
		"title":    {"Pinned Editorial Notice"},
		"content":  {"Zero third-party dependencies."},
		"position": {"top"},
	}
	addTopReq := httptest.NewRequest(http.MethodPost, "/admin/widgets", strings.NewReader(addTopForm.Encode()))
	addTopReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	addTopRec := httptest.NewRecorder()
	panel.ServeHTTP(addTopRec, addTopReq)
	if addTopRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/widgets add top expected 303, got %d", addTopRec.Code)
	}

	var pinnedWidget admin.WidgetInstance
	for _, w := range panel.GetWidgetsState("").Widgets {
		if w.AreaID == "primary-sidebar" && w.Title == "Pinned Editorial Notice" {
			pinnedWidget = w
			break
		}
	}
	if pinnedWidget.ID == "" || pinnedWidget.Order != 1 {
		t.Fatalf("expected Pinned Editorial Notice at Order=1 in primary-sidebar, got %+v", pinnedWidget)
	}

	// Deactivate to Inactive Widgets -> edit settings while parked -> restore to footer-1
	if err := panel.MoveWidgetInstance(ctx, adminPr, pinnedWidget.ID, "inactive", 0); err != nil {
		t.Fatalf("MoveWidgetInstance to inactive: %v", err)
	}
	updInactiveForm := url.Values{
		"_csrf":     {csrf},
		"_intent":   {"update_widget"},
		"widget_id": {pinnedWidget.ID},
		"area_id":   {"inactive"},
		"title":     {"Pinned Colophon Notice"},
		"content":   {"Updated safely while parked in Inactive Widgets."},
	}
	updInactiveReq := httptest.NewRequest(http.MethodPost, "/admin/widgets", strings.NewReader(updInactiveForm.Encode()))
	updInactiveReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	updInactiveRec := httptest.NewRecorder()
	panel.ServeHTTP(updInactiveRec, updInactiveReq)
	if updInactiveRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/widgets update inactive expected 303, got %d", updInactiveRec.Code)
	}
	if err := panel.MoveWidgetInstance(ctx, adminPr, pinnedWidget.ID, "footer-1", 0); err != nil {
		t.Fatalf("Restore widget to footer-1: %v", err)
	}
	var restoredWidget admin.WidgetInstance
	for _, w := range panel.GetWidgetsState("").Widgets {
		if w.ID == pinnedWidget.ID {
			restoredWidget = w
			break
		}
	}
	if restoredWidget.AreaID != "footer-1" || restoredWidget.Title != "Pinned Colophon Notice" || !strings.Contains(restoredWidget.Content, "Updated safely while parked") {
		t.Fatalf("expected inactive widget settings preserved on restore, got %+v", restoredWidget)
	}

	// -------------------------------------------------------------------------
	// 3. Users -> Add New User (`user-new.php`) & Extended Author Archives (`/author/{nicename}`)
	// -------------------------------------------------------------------------
	genPW, err := admin.GenerateStrongAdminPassword(20)
	if err != nil || len(genPW) != 20 {
		t.Fatalf("GenerateStrongAdminPassword failed: pw=%q err=%v", genPW, err)
	}
	if st := admin.EvaluatePasswordStrength(genPW, "grace_hopper", "grace@rawgo.dev"); st.Slug != "strong" {
		t.Fatalf("expected generated 20-char password to score strong, got %+v", st)
	}
	if weakSt := admin.EvaluatePasswordStrength("grace123", "grace", "grace@rawgo.dev"); weakSt.Slug != "weak" && weakSt.Slug != "very-weak" {
		t.Fatalf("expected username-containing short password to score weak, got %+v", weakSt)
	}

	for _, userRoute := range []string{"/admin/users/new", "/admin/user-new", "/admin/profile"} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, userRoute, nil))
		assertStrictCSPAndAccessibleHTML(t, userRoute, rec)
	}
	userNewRec := httptest.NewRecorder()
	panel.ServeHTTP(userNewRec, httptest.NewRequest(http.MethodGet, "/admin/user-new", nil))
	userNewHTML := userNewRec.Body.String()
	for _, needle := range []string{
		`id="createuser"`,
		`autocomplete="username"`,
		`autocomplete="new-password"`,
		`data-rg-generate-pw="user_pass"`,
		`id="pass-strength-result"`,
		`id="send_user_notification"`,
	} {
		if !strings.Contains(userNewHTML, needle) {
			t.Fatalf("/admin/user-new missing %q", needle)
		}
	}

	// Create Author "grace_hopper" via POST /admin/users
	createUserForm := url.Values{
		"_csrf":                  {csrf},
		"username":               {"grace_hopper"},
		"email":                  {"grace@rawgo.dev"},
		"first_name":             {"Grace"},
		"last_name":              {"Hopper"},
		"website":                {"https://compiler.example.org"},
		"bio":                    {"Pioneer of machine-independent programming languages and A-0 compiler architecture."},
		"password":               {genPW},
		"send_user_notification": {"1"},
		"role":                   {"author"},
	}
	createUserReq := httptest.NewRequest(http.MethodPost, "/admin/users", strings.NewReader(createUserForm.Encode()))
	createUserReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	createUserRec := httptest.NewRecorder()
	panel.ServeHTTP(createUserRec, createUserReq)
	if createUserRec.Code != http.StatusSeeOther || !strings.Contains(createUserRec.Header().Get("Location"), "welcome+notification") {
		t.Fatalf("POST /admin/users expected 303 with welcome notification flash, got %d Location=%q", createUserRec.Code, createUserRec.Header().Get("Location"))
	}

	graceAcct, ok := panel.ResolveAuthorArchiveUser("", "grace_hopper")
	if !ok || graceAcct.DisplayName != "Grace Hopper" || graceAcct.FirstName != "Grace" || graceAcct.LastName != "Hopper" {
		t.Fatalf("expected resolved Grace Hopper account, got ok=%v acct=%+v", ok, graceAcct)
	}

	// Edit User screen strict CSP check
	editGraceRec := httptest.NewRecorder()
	panel.ServeHTTP(editGraceRec, httptest.NewRequest(http.MethodGet, "/admin/users/"+graceAcct.ID, nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/users/"+graceAcct.ID, editGraceRec)

	// Publish a post authored by Grace Hopper and inspect PublicSiteHandler GET /author/grace_hopper
	if _, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:    "Flow-Matic Type Checking",
		Slug:     "flow-matic-type-checking",
		Status:   admin.StatusPublished,
		AuthorID: graceAcct.ID,
		Blocks:   []admin.ContentBlock{{Type: "paragraph", Text: "English-like data processing specifications."}},
	}); err != nil {
		t.Fatalf("SaveContent by Grace: %v", err)
	}

	pubHandler := panel.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://journal.rawgo.dev"})
	authorRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(authorRec, httptest.NewRequest(http.MethodGet, "/author/grace_hopper", nil))
	if authorRec.Code != http.StatusOK {
		t.Fatalf("GET /author/grace_hopper status=%d", authorRec.Code)
	}
	authorHTML := authorRec.Body.String()
	for _, needle := range []string{
		`class="wp-author-archive-header"`,
		`<h1 class="wp-block-query-title">Grace Hopper</h1>`,
		`@grace-hopper`,
		`1 published post`,
		`https://compiler.example.org`,
		`Pioneer of machine-independent programming languages`,
		`Flow-Matic Type Checking`,
	} {
		if !strings.Contains(authorHTML, needle) {
			t.Fatalf("GET /author/grace_hopper missing %q in HTML:\n%s", needle, authorHTML)
		}
	}
	if strings.Count(authorHTML, "<h1") != 1 {
		t.Fatalf("expected exactly one <h1> on /author/grace_hopper, got %d", strings.Count(authorHTML, "<h1"))
	}
}
