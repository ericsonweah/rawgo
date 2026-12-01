package admin_test

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV16QuickBulkEditMediaGridListAndUsersReassignmentParity(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	adminPr := &admin.Principal{
		ID:           "admin",
		Name:         "Ada Operator",
		Email:        "ada@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}
	var customActors = map[string]*admin.Principal{}

	panel, err := admin.New(admin.Config{
		DataDir: dataDir,
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if actorKey := r.Header.Get("X-Test-Actor"); actorKey != "" {
				if pActor, ok := customActors[actorKey]; ok {
					return pActor, nil
				}
			}
			return adminPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	csrf := panel.IssueCSRFToken(adminPr)

	// -------------------------------------------------------------------------
	// 1. Inline Quick Edit & Bulk Edit (Posts + Hierarchical Pages)
	// -------------------------------------------------------------------------
	newsCat, err := panel.CreateTerm(ctx, adminPr, "category", "Engineering", "engineering", "", "")
	if err != nil {
		t.Fatalf("CreateTerm category: %v", err)
	}
	postA, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:         "Zero Dependency HTTP Router",
		Slug:          "zero-dep-router",
		CommentStatus: "open",
		TermIDs:       []string{newsCat.ID},
		Blocks:        []admin.ContentBlock{{Type: "paragraph", Text: "Routing in pure Go."}},
	})
	if err != nil {
		t.Fatalf("SaveContent postA: %v", err)
	}
	if _, err := panel.TransitionContent(ctx, adminPr, "post", postA.ID, admin.StatusPublished, nil); err != nil {
		t.Fatalf("Publish postA: %v", err)
	}
	postB, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:         "Structured Concurrency Patterns",
		Slug:          "structured-concurrency",
		CommentStatus: "open",
		Blocks:        []admin.ContentBlock{{Type: "paragraph", Text: "Bounded worker pools."}},
	})
	if err != nil {
		t.Fatalf("SaveContent postB: %v", err)
	}

	parentPage, err := panel.SaveContent(ctx, adminPr, "page", "", admin.ContentInput{
		Title:  "Documentation Hub",
		Slug:   "docs-hub",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Parent docs page."}},
	})
	if err != nil {
		t.Fatalf("SaveContent parentPage: %v", err)
	}
	childPage, err := panel.SaveContent(ctx, adminPr, "page", "", admin.ContentInput{
		Title:  "CLI Guide",
		Slug:   "cli-guide",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Child docs page."}},
	})
	if err != nil {
		t.Fatalf("SaveContent childPage: %v", err)
	}

	for _, route := range []string{"/admin/cms/post", "/admin/cms/page"} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		assertStrictCSPAndAccessibleHTML(t, route, rec)
	}

	postsListRec := httptest.NewRecorder()
	panel.ServeHTTP(postsListRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post", nil))
	postsListHTML := postsListRec.Body.String()
	for _, want := range []string{
		`id="bulk-titles-list"`,
		`name="publish_date"`,
		`name="post_password"`,
		`name="tag_names"`,
		`id="bulk-action-selector-bottom"`,
		`id="doaction2"`,
	} {
		if !strings.Contains(postsListHTML, want) {
			t.Fatalf("/admin/cms/post missing V16 Quick/Bulk Edit landmark %s", want)
		}
	}

	pagesListRec := httptest.NewRecorder()
	panel.ServeHTTP(pagesListRec, httptest.NewRequest(http.MethodGet, "/admin/cms/page", nil))
	pagesListHTML := pagesListRec.Body.String()
	for _, want := range []string{
		`name="parent_id"`,
		`name="page_template"`,
		`name="bulk_parent_id"`,
		`name="bulk_page_template"`,
	} {
		if !strings.Contains(pagesListHTML, want) {
			t.Fatalf("/admin/cms/page missing V16 Page Quick/Bulk Edit landmark %s", want)
		}
	}

	// Quick Edit POST on postA: update title, date, password visibility, uncheck comments (omitted checkbox + has_comment_box=1), and comma-separated tags
	qePostForm := url.Values{
		"_csrf":           {csrf},
		"replace_terms":   {"true"},
		"has_comment_box": {"1"},
		"has_tag_names":   {"1"},
		"title":           {"Zero-Dep HTTP Router v2"},
		"slug":            {"zero-dep-router-v2"},
		"publish_date":    {"2026-08-14T09:30"},
		"status":          {"published"},
		"visibility":      {"password"},
		"post_password":   {"supersecret12"},
		"term_ids":        {newsCat.ID},
		"tag_names":       {"golang, zero-deps"},
	}
	qeReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post/"+postA.ID+"/quick-edit", strings.NewReader(qePostForm.Encode()))
	qeReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	qeRec := httptest.NewRecorder()
	panel.ServeHTTP(qeRec, qeReq)
	if qeRec.Code != http.StatusSeeOther {
		t.Fatalf("Quick Edit POST expected 303, got %d: %s", qeRec.Code, qeRec.Body.String())
	}

	updatedPostA, _, err := panel.GetContent("", "post", postA.ID)
	if err != nil {
		t.Fatalf("GetContent postA: %v", err)
	}
	if updatedPostA.Title != "Zero-Dep HTTP Router v2" || updatedPostA.Slug != "zero-dep-router-v2" {
		t.Fatalf("unexpected Quick Edit title/slug: %+v", updatedPostA)
	}
	if updatedPostA.CommentStatus != "closed" {
		t.Fatalf("expected unchecking Allow Comments in Quick Edit to set CommentStatus='closed', got %q", updatedPostA.CommentStatus)
	}
	if updatedPostA.Visibility != "password" || updatedPostA.PasswordHash == "" {
		t.Fatalf("expected password visibility + hash on postA, got vis=%q hash_len=%d", updatedPostA.Visibility, len(updatedPostA.PasswordHash))
	}
	if updatedPostA.PublishedAt == nil || updatedPostA.PublishedAt.Format("2006-01-02T15:04") != "2026-08-14T09:30" {
		t.Fatalf("expected PublishedAt=2026-08-14T09:30, got %v", updatedPostA.PublishedAt)
	}
	if len(updatedPostA.TermIDs) != 3 {
		t.Fatalf("expected 1 category + 2 auto-created tags (3 TermIDs), got %v", updatedPostA.TermIDs)
	}

	// Quick Edit POST on childPage: set parentPage + Landing Page template, then verify cycle rejection
	qePageForm := url.Values{
		"_csrf":         {csrf},
		"title":         {"CLI Reference Guide"},
		"slug":          {"cli-guide"},
		"status":        {"published"},
		"parent_id":     {parentPage.ID},
		"page_template": {"landing"},
		"menu_order":    {"3"},
	}
	qePageReq := httptest.NewRequest(http.MethodPost, "/admin/cms/page/"+childPage.ID+"/quick-edit", strings.NewReader(qePageForm.Encode()))
	qePageReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	qePageRec := httptest.NewRecorder()
	panel.ServeHTTP(qePageRec, qePageReq)
	if qePageRec.Code != http.StatusSeeOther {
		t.Fatalf("Page Quick Edit POST expected 303, got %d", qePageRec.Code)
	}
	updatedChild, _, _ := panel.GetContent("", "page", childPage.ID)
	if updatedChild.ParentID != parentPage.ID || updatedChild.Fields["page_template"] != "landing" || updatedChild.MenuOrder != 3 {
		t.Fatalf("expected parent=%q template='landing' order=3, got parent=%q fields=%+v order=%d",
			parentPage.ID, updatedChild.ParentID, updatedChild.Fields, updatedChild.MenuOrder)
	}
	// Attempting to make parentPage a child of childPage must fail with ValidationError (cycle guard)
	badParent := childPage.ID
	if _, cycleErr := panel.QuickUpdateContent(ctx, adminPr, "page", parentPage.ID, admin.QuickEditInput{ParentID: &badParent}); cycleErr == nil {
		t.Fatal("expected parent cycle in QuickUpdateContent to be rejected")
	}

	// Bulk Edit POST via bottom selector (action2=edit): mark both posts Private + add bulk tag "featured"
	bulkPostForm := url.Values{
		"_csrf":          {csrf},
		"action2":        {"edit"},
		"ids":            {postA.ID, postB.ID},
		"bulk_status":    {"private"},
		"bulk_tag_names": {"featured"},
		"bulk_sticky":    {"true"},
	}
	bulkReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post/bulk", strings.NewReader(bulkPostForm.Encode()))
	bulkReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	bulkRec := httptest.NewRecorder()
	panel.ServeHTTP(bulkReqRecorderAdapter(bulkRec), bulkReq)
	if bulkRec.Code != http.StatusSeeOther {
		t.Fatalf("Bulk Edit POST expected 303, got %d: %s", bulkRec.Code, bulkRec.Body.String())
	}
	afterBulkB, _, _ := panel.GetContent("", "post", postB.ID)
	if afterBulkB.Visibility != "private" || afterBulkB.Status != admin.StatusPublished || !afterBulkB.Sticky || len(afterBulkB.TermIDs) != 1 {
		t.Fatalf("expected postB Private+Published+Sticky+1 tag after Bulk Edit, got %+v", afterBulkB)
	}

	// -------------------------------------------------------------------------
	// 2. Media Library Grid & List Switcher, Attach/Detach & Prev/Next Modal
	// -------------------------------------------------------------------------
	pngBytes := buildV15TestPNG(t, 96, 64)
	media1 := uploadMultipartPNG(t, panel, csrf, "hero-grid.png", pngBytes)
	media2 := uploadMultipartPNG(t, panel, csrf, "diagram-list.png", pngBytes)

	// Default GET /admin/media renders Grid view with Bulk Select button & form
	gridRec := httptest.NewRecorder()
	panel.ServeHTTP(gridRec, httptest.NewRequest(http.MethodGet, "/admin/media", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/media", gridRec)
	gridHTML := gridRec.Body.String()
	for _, want := range []string{
		`data-rg-media-bulk-toggle="true"`,
		`id="rg-media-grid-bulk-form"`,
		`<option value="unattached">Unattached</option>`,
		`<option value="mine">Mine</option>`,
	} {
		if !strings.Contains(gridHTML, want) {
			t.Fatalf("/admin/media grid missing %s", want)
		}
	}

	// Switch to ?mode=list -> persists ViewMode="list" on subsequent GET /admin/media without ?mode=
	listRec := httptest.NewRecorder()
	reqList := httptest.NewRequest(http.MethodGet, "/admin/media?mode=list", nil)
	panel.ServeHTTP(listRec, reqList)
	assertStrictCSPAndAccessibleHTML(t, "/admin/media?mode=list", listRec)
	listHTML := listRec.Body.String()
	for _, want := range []string{
		`table-view-list media`,
		`class="media-icon image-icon"`,
		`command="--copy"`,
		`Download file`,
		`(Unattached)`,
		`id="rg-media-attach-modal"`,
	} {
		if !strings.Contains(listHTML, want) {
			t.Fatalf("/admin/media?mode=list missing %s", want)
		}
	}
	rememberedListRec := httptest.NewRecorder()
	panel.ServeHTTP(rememberedListRec, httptest.NewRequest(http.MethodGet, "/admin/media", nil))
	if !strings.Contains(rememberedListRec.Body.String(), `table-view-list media`) {
		t.Fatal("expected /admin/media without ?mode= to remember operator's persisted list view mode")
	}

	// Attach media1 to postA via POST /admin/media/attach
	attachForm := url.Values{
		"_csrf":       {csrf},
		"return_mode": {"list"},
		"media_id":    {media1},
		"content_id":  {postA.ID},
	}
	attachReq := httptest.NewRequest(http.MethodPost, "/admin/media/attach", strings.NewReader(attachForm.Encode()))
	attachReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachRec := httptest.NewRecorder()
	panel.ServeHTTP(attachRec, attachReq)
	if attachRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/media/attach expected 303, got %d", attachRec.Code)
	}

	listAfterAttach := httptest.NewRecorder()
	panel.ServeHTTP(listAfterAttach, httptest.NewRequest(http.MethodGet, "/admin/media?mode=list", nil))
	if !strings.Contains(listAfterAttach.Body.String(), "Zero-Dep HTTP Router v2") || !strings.Contains(listAfterAttach.Body.String(), "/detach") {
		t.Fatal("expected Uploaded to column to show attached post title and Detach button")
	}

	// Unattached filter should now exclude media1 and include media2
	unattachedRes, err := panel.QueryMedia(ctx, adminPr, admin.MediaQuery{MIMEFilter: "unattached"})
	if err != nil || unattachedRes.Total != 1 || unattachedRes.Items[0].ID != media2 {
		t.Fatalf("expected unattached filter to return only media2 (%s), got %+v (err=%v)", media2, unattachedRes, err)
	}

	// Attachment Details Modal Prev/Next navigation links
	modal1Rec := httptest.NewRecorder()
	panel.ServeHTTP(modal1Rec, httptest.NewRequest(http.MethodGet, "/admin/media?mode=grid&item="+url.QueryEscape(media2), nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/media?mode=grid&item=media2", modal1Rec)
	modal1HTML := modal1Rec.Body.String()
	if !strings.Contains(modal1HTML, `aria-labelledby="rg-attachment-modal-title"`) ||
		(!strings.Contains(modal1HTML, `data-rg-att-next="true"`) && !strings.Contains(modal1HTML, `data-rg-att-prev="true"`)) {
		t.Fatal("expected Attachment Details modal to render aria-labelledby and prev/next navigation control")
	}

	// Detach media1 via POST /admin/media/{id}/detach
	detachForm := url.Values{"_csrf": {csrf}, "return_mode": {"list"}}
	detachReq := httptest.NewRequest(http.MethodPost, "/admin/media/"+url.PathEscape(media1)+"/detach", strings.NewReader(detachForm.Encode()))
	detachReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	detachRec := httptest.NewRecorder()
	panel.ServeHTTP(detachRec, detachReq)
	if detachRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/media/{id}/detach expected 303, got %d", detachRec.Code)
	}
	if refs := panel.FindMediaUsage("", media1); len(refs) != 0 {
		t.Fatalf("expected 0 refs after DetachMediaFromContent, got %+v", refs)
	}

	// -------------------------------------------------------------------------
	// 3. Users Bulk Role Change & Multi-User Deletion Content Reassignment
	// -------------------------------------------------------------------------
	uAlice, err := panel.CreateUser(ctx, adminPr, admin.UserInput{
		Username:    "alice_writer",
		Email:       "alice@rawgo.dev",
		DisplayName: "Alice Writer",
		Roles:       []string{"author"},
		Password:    "correct-horse-battery-1",
	})
	if err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}
	uBob, err := panel.CreateUser(ctx, adminPr, admin.UserInput{
		Username:    "bob_contrib",
		Email:       "bob@rawgo.dev",
		DisplayName: "Bob Contributor",
		Roles:       []string{"contributor"},
		Password:    "correct-horse-battery-2",
	})
	if err != nil {
		t.Fatalf("CreateUser bob: %v", err)
	}
	uClara, err := panel.CreateUser(ctx, adminPr, admin.UserInput{
		Username:    "clara_editor",
		Email:       "clara@rawgo.dev",
		DisplayName: "Clara Editor",
		Roles:       []string{" subscriber"},
		Password:    "correct-horse-battery-3",
	})
	if err != nil {
		t.Fatalf("CreateUser clara: %v", err)
	}

	alicePr := panel.PrincipalForUser(uAlice)
	customActors["alice"] = alicePr
	alicePost, err := panel.SaveContent(ctx, alicePr, "post", "", admin.ContentInput{
		Title:  "Alice's Systems Essay",
		Slug:   "alice-systems-essay",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Authored by Alice."}},
	})
	if err != nil {
		t.Fatalf("SaveContent alicePost: %v", err)
	}
	aliceMediaID := uploadMultipartPNGAsActor(t, panel, alicePr, "alice", "alice-chart.png", pngBytes)

	bobPr := panel.PrincipalForUser(uBob)
	bobPost, err := panel.SaveContent(ctx, bobPr, "post", "", admin.ContentInput{
		Title:  "Bob's Draft Note",
		Slug:   "bob-draft-note",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Authored by Bob."}},
	})
	if err != nil {
		t.Fatalf("SaveContent bobPost: %v", err)
	}

	usersListRec := httptest.NewRecorder()
	panel.ServeHTTP(usersListRec, httptest.NewRequest(http.MethodGet, "/admin/users", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/users", usersListRec)
	usersHTML := usersListRec.Body.String()
	for _, want := range []string{
		`id="rg-users-bulk-form"`,
		`id="new_role"`,
		`id="changeit"`,
		`id="new_role2"`,
		`id="changeit2"`,
	} {
		if !strings.Contains(usersHTML, want) {
			t.Fatalf("/admin/users missing Native WordPress bulk role/delete control %s", want)
		}
	}

	// Bulk Role Change via POST /admin/users/bulk (changeit=1, new_role=editor on Alice & Clara)
	roleBulkForm := url.Values{
		"_csrf":    {csrf},
		"changeit": {"1"},
		"new_role": {"editor"},
		"users":    {uAlice.ID, uClara.ID},
	}
	roleBulkReq := httptest.NewRequest(http.MethodPost, "/admin/users/bulk", strings.NewReader(roleBulkForm.Encode()))
	roleBulkReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	roleBulkRec := httptest.NewRecorder()
	panel.ServeHTTP(roleBulkRec, roleBulkReq)
	if roleBulkRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/users/bulk changeit expected 303, got %d", roleBulkRec.Code)
	}
	claraUpdated, _ := panel.GetUser(ctx, adminPr, uClara.ID)
	if !slices.Equal(claraUpdated.Roles, []string{"editor"}) {
		t.Fatalf("expected Clara role updated to ['editor'], got %v", claraUpdated.Roles)
	}

	// Ensure admin cannot demote their own administrator account via BulkChangeUserRole
	_, _ = panel.EnsurePrincipalUserAccount(adminPr), adminPr
	if _, selfDemoteErr := panel.BulkChangeUserRole(ctx, adminPr, []string{"admin"}, "subscriber"); !errors.Is(selfDemoteErr, admin.ErrConflict) {
		t.Fatalf("expected self-demotion in BulkChangeUserRole to return ErrConflict, got %v", selfDemoteErr)
	}

	// Bulk Delete initiation including current user ("admin") + Alice -> redirects to /admin/users/delete?users=...
	delInitForm := url.Values{
		"_csrf":  {csrf},
		"action": {"delete"},
		"users":  {"admin", uAlice.ID},
	}
	delInitReq := httptest.NewRequest(http.MethodPost, "/admin/users/bulk", strings.NewReader(delInitForm.Encode()))
	delInitReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	delInitRec := httptest.NewRecorder()
	panel.ServeHTTP(delInitRec, delInitReq)
	if delInitRec.Code != http.StatusSeeOther || !strings.Contains(delInitRec.Header().Get("Location"), "/admin/users/delete?users=") {
		t.Fatalf("expected redirect to /admin/users/delete, got %d Location=%q", delInitRec.Code, delInitRec.Header().Get("Location"))
	}

	delConfirmRec := httptest.NewRecorder()
	panel.ServeHTTP(delConfirmRec, httptest.NewRequest(http.MethodGet, delInitRec.Header().Get("Location"), nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/users/delete", delConfirmRec)
	delConfirmHTML := delConfirmRec.Body.String()
	for _, want := range []string{
		`excluded from deletion`,
		`id="delete_option0"`,
		`Delete all content.`,
		`id="delete_option1"`,
		`Attribute all content to:`,
		`id="reassign_user"`,
	} {
		if !strings.Contains(delConfirmHTML, want) {
			t.Fatalf("/admin/users/delete confirmation missing %s", want)
		}
	}

	// Confirm deletion of Alice with delete_option=reassign -> Clara Editor receives Alice's post AND media!
	delExecForm := url.Values{
		"_csrf":         {csrf},
		"confirm":       {"true"},
		"users":         {uAlice.ID},
		"delete_option": {"reassign"},
		"reassign_to":   {uClara.ID},
	}
	delExecReq := httptest.NewRequest(http.MethodPost, "/admin/users/delete", strings.NewReader(delExecForm.Encode()))
	delExecReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	delExecRec := httptest.NewRecorder()
	panel.ServeHTTP(delExecRec, delExecReq)
	if delExecRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/users/delete expected 303, got %d", delExecRec.Code)
	}
	reassignedPost, _, err := panel.GetContent("", "post", alicePost.ID)
	if err != nil || reassignedPost.AuthorID != uClara.ID || reassignedPost.AuthorName != "Clara Editor" {
		t.Fatalf("expected Alice's post reassigned to Clara (%s), got %+v (err=%v)", uClara.ID, reassignedPost, err)
	}
	reassignedMedia, err := panel.GetMediaItem(ctx, "", aliceMediaID)
	if err != nil || reassignedMedia.UploadedBy != uClara.ID {
		t.Fatalf("expected Alice's media UploadedBy reassigned to Clara (%s), got %+v (err=%v)", uClara.ID, reassignedMedia, err)
	}

	// Delete Bob with delete_option=delete -> Bob's authored content is deleted!
	delBobForm := url.Values{
		"_csrf":         {csrf},
		"confirm":       {"true"},
		"delete_option": {"delete"},
	}
	delBobReq := httptest.NewRequest(http.MethodPost, "/admin/users/"+url.PathEscape(uBob.ID)+"/delete", strings.NewReader(delBobForm.Encode()))
	delBobReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	delBobRec := httptest.NewRecorder()
	panel.ServeHTTP(delBobRec, delBobReq)
	if delBobRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/users/{bob}/delete expected 303, got %d", delBobRec.Code)
	}
	if _, _, bobPostErr := panel.GetContent("", "post", bobPost.ID); !errors.Is(bobPostErr, admin.ErrNotFound) {
		t.Fatalf("expected Bob's post to be deleted when delete_option='delete', got err=%v", bobPostErr)
	}

	// Cold reload persistence check
	reloaded, err := admin.New(admin.Config{
		DataDir:              dataDir,
		AllowUnauthenticated: true,
	})
	if err != nil {
		t.Fatalf("reload admin.New: %v", err)
	}
	persistedPost, _, err := reloaded.GetContent("", "post", alicePost.ID)
	if err != nil || persistedPost.AuthorID != uClara.ID {
		t.Fatalf("expected reassigned author to persist across restart, got %+v (err=%v)", persistedPost, err)
	}
}

func bulkReqRecorderAdapter(rec *httptest.ResponseRecorder) http.ResponseWriter {
	return rec
}

func uploadMultipartPNGAsActor(t *testing.T, panel *admin.Panel, pr *admin.Principal, actorKey, filename string, pngBytes []byte) string {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("_csrf", panel.IssueCSRFToken(pr))
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write(pngBytes)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/admin/media", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Test-Actor", actorKey)
	rec := httptest.NewRecorder()
	panel.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("uploadMultipartPNGAsActor expected 303, got %d: %s", rec.Code, rec.Body.String())
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	return loc.Query().Get("item")
}
