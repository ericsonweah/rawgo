package admin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func makeTestPNGBytes(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: uint8((x * 13) % 255), G: uint8((y * 17) % 255), B: 195, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func assertStrictCSPAndAccessibleHTML(t *testing.T, route string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%s returned status %d, want 200; body=%s", route, rec.Code, rec.Body.String())
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "style-src 'self'") {
		t.Fatalf("%s missing strict CSP header: %q", route, csp)
	}
	body := rec.Body.String()
	if strings.Contains(body, " style=") || strings.Contains(body, " onclick=") {
		t.Fatalf("%s violated strict CSP zero-inline-style/onclick invariant", route)
	}
	if strings.Contains(body, `role="dialog"`) || strings.Contains(body, `aria-modal="true"`) {
		t.Fatalf("%s emitted redundant role=dialog or aria-modal=true on native <dialog>", route)
	}
	if !strings.Contains(body, `id="rg-mobile-nav"`) || !strings.Contains(body, `closedby="any"`) {
		t.Fatalf("%s missing responsive <dialog id=\"rg-mobile-nav\" closedby=\"any\"> drawer", route)
	}
	if !strings.Contains(body, `class="rg-skip-link"`) || !strings.Contains(body, `<search>`) {
		t.Fatalf("%s missing skip link or <search> landmark", route)
	}
}

// Scenario 1: Create draft, upload & select media, preview (authenticated & unauthorized checks),
// publish, edit, inspect diff, and restore a prior revision.
func TestV5Scenario1EditorialDraftMediaPreviewPublishAndRevisionRestore(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	principals := map[string]*admin.Principal{
		"admin":         {ID: "u_admin", Name: "Ada Admin", Roles: []string{"administrator"}, IsSuperAdmin: true},
		"author":        {ID: "u_author", Name: "Alex Author", Roles: []string{"author"}},
		"other_contrib": {ID: "u_contrib2", Name: "Other Contrib", Roles: []string{"contributor"}},
		"subscriber":    {ID: "u_sub", Name: "Sam Subscriber", Roles: []string{"subscriber"}},
	}

	panel, err := admin.New(admin.Config{
		BrandTitle: "WordPress Parity Studio",
		Prefix:     "/admin",
		LoginURL:   "/login",
		DataDir:    dataDir,
		CSRFSecret: []byte("v5-scenario1-csrf-secret-key-2026"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if k := r.Header.Get("X-Test-Actor"); k != "" {
				return principals[k], nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	authorPr := principals["author"]
	authorCSRF := panel.IssueCSRFToken(authorPr)

	// 1. Upload PNG media via multipart API & enrich attachment details (alt, caption, description)
	pngRaw := makeTestPNGBytes(64, 48)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("alt_text", "Architecture diagram")
	fw, _ := mw.CreateFormFile("file", "diagram.png")
	_, _ = fw.Write(pngRaw)
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/admin/api/media", &mpBuf)
	upReq.Header.Set("X-Test-Actor", "author")
	upReq.Header.Set("X-CSRF-Token", authorCSRF)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	panel.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("media upload expected 201, got %d: %s", upRec.Code, upRec.Body.String())
	}
	var upOut struct {
		Item admin.MediaItem `json:"item"`
	}
	if err := json.Unmarshal(upRec.Body.Bytes(), &upOut); err != nil {
		t.Fatalf("decode upload item: %v", err)
	}

	updatedMedia, err := panel.UpdateMediaDetails(ctx, authorPr, upOut.Item.ID,
		"System Topology Diagram", "Accessible topology alt text", "Figure 1: Native Go Topology", "Detailed architecture overview")
	if err != nil || updatedMedia.Caption != "Figure 1: Native Go Topology" {
		t.Fatalf("UpdateMediaDetails failed: err=%v media=%+v", err, updatedMedia)
	}

	// 2. Create draft post using V5 structured blocks (heading, paragraph, image, table, button, columns, markdown)
	draft, err := panel.SaveContent(ctx, authorPr, "post", "", admin.ContentInput{
		Title:           "WordPress-Familiar Editorial Workflow in Go",
		Excerpt:         "Draft lifecycle with media, previews, and revisions.",
		FeaturedMediaID: updatedMedia.ID,
		Blocks: []admin.ContentBlock{
			{ID: "b_h2", Type: "heading", Level: 2, Text: "Editorial Ergonomics"},
			{ID: "b_p1", Type: "paragraph", Text: "Initial draft paragraph v1."},
			{ID: "b_img", Type: "image", URL: "/admin/media/raw/" + updatedMedia.ID, Alt: updatedMedia.AltText, Caption: updatedMedia.Caption},
			{ID: "b_tbl", Type: "table", Headers: []string{"Stage", "State"}, Rows: [][]string{{"Draft", "Ready"}, {"Preview", "Verified"}}},
			{ID: "b_btn", Type: "button", Text: "Explore Docs", URL: "/docs", Tone: "primary"},
			{ID: "b_col", Type: "columns", Items: []string{"Left column summary.", "Right column checklist."}},
			{ID: "b_md", Type: "markdown", Text: "### Markdown Block\n\n- Zero dependencies\n- Strict CSP"},
		},
		ChangeNote: "Initial draft with V5 blocks",
	})
	if err != nil {
		t.Fatalf("SaveContent draft: %v", err)
	}
	if draft.Status != admin.StatusDraft || draft.CurrentRevision != 1 {
		t.Fatalf("unexpected draft state: %+v", draft)
	}
	if !strings.Contains(draft.RenderedHTML, "<table") || !strings.Contains(draft.RenderedHTML, "Markdown Block") {
		t.Fatalf("expected rendered HTML to include V5 table and markdown blocks, got: %s", draft.RenderedHTML)
	}

	// Verify Media Usage tracking detects both FeaturedMediaID and image block reference
	usage := panel.FindMediaUsage("", updatedMedia.ID)
	if len(usage) == 0 {
		t.Fatalf("expected FindMediaUsage to report draft referencing uploaded media")
	}

	// 3. Preview authorization checks:
	// - Unauthenticated HTML request redirects to /login (303)
	unauthPrev := httptest.NewRecorder()
	panel.ServeHTTP(unauthPrev, httptest.NewRequest(http.MethodGet, "/admin/preview?type=post&id="+draft.ID, nil))
	if unauthPrev.Code != http.StatusSeeOther {
		t.Fatalf("expected unauthenticated draft preview to redirect 303, got %d", unauthPrev.Code)
	}
	// - Unrelated contributor or subscriber cannot preview another author's unpublished draft (403)
	for _, actor := range []string{"other_contrib", "subscriber"} {
		forbReq := httptest.NewRequest(http.MethodGet, "/admin/preview?type=post&id="+draft.ID, nil)
		forbReq.Header.Set("X-Test-Actor", actor)
		forbRec := httptest.NewRecorder()
		panel.ServeHTTP(forbRec, forbReq)
		if forbRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 previewing another author's draft as %s, got %d", actor, forbRec.Code)
		}
	}
	// - Owning author previews draft via session (200 OK)
	ownPrevReq := httptest.NewRequest(http.MethodGet, "/admin/preview?type=post&id="+draft.ID, nil)
	ownPrevReq.Header.Set("X-Test-Actor", "author")
	ownPrevRec := httptest.NewRecorder()
	panel.ServeHTTP(ownPrevRec, ownPrevReq)
	if ownPrevRec.Code != http.StatusOK || !strings.Contains(ownPrevRec.Body.String(), "Initial draft paragraph v1.") {
		t.Fatalf("expected 200 session preview for owning author, got %d: %s", ownPrevRec.Code, ownPrevRec.Body.String())
	}

	// 4. Publish post (rev 2), edit post (rev 3), inspect diff, and restore rev 1 (creating rev 4)
	pubItem, err := panel.TransitionContent(ctx, authorPr, "post", draft.ID, admin.StatusPublished, nil)
	if err != nil || pubItem.Status != admin.StatusPublished || pubItem.CurrentRevision != 2 {
		t.Fatalf("TransitionContent published failed: err=%v item=%+v", err, pubItem)
	}

	editedBlocks := append([]admin.ContentBlock(nil), pubItem.Blocks...)
	editedBlocks[1].Text = "Edited published paragraph v2."
	rev3Item, err := panel.SaveContent(ctx, authorPr, "post", draft.ID, admin.ContentInput{
		Title:           "WordPress-Familiar Editorial Workflow in Go (Updated)",
		Slug:            pubItem.Slug,
		Excerpt:         pubItem.Excerpt,
		FeaturedMediaID: updatedMedia.ID,
		Blocks:          editedBlocks,
		BaseRevision:    pubItem.CurrentRevision,
		ChangeNote:      "Second pass copy edit",
	})
	if err != nil || rev3Item.CurrentRevision != 3 {
		t.Fatalf("SaveContent edit failed: err=%v item=%+v", err, rev3Item)
	}

	diffReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/admin/cms/post/%s?diff_from=1&diff_to=3", draft.ID), nil)
	diffReq.Header.Set("X-Test-Actor", "author")
	diffRec := httptest.NewRecorder()
	panel.ServeHTTP(diffRec, diffReq)
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post/{id}?diff_from=1&diff_to=3", diffRec)

	restored, err := panel.RollbackContent(ctx, authorPr, "post", draft.ID, 1)
	if err != nil {
		t.Fatalf("RollbackContent to rev 1: %v", err)
	}
	if restored.CurrentRevision != 4 || restored.Title != "WordPress-Familiar Editorial Workflow in Go" {
		t.Fatalf("unexpected restored state: %+v", restored)
	}
	if !strings.Contains(restored.RenderedHTML, "Initial draft paragraph v1.") {
		t.Fatalf("expected restored revision HTML to contain original v1 text, got: %s", restored.RenderedHTML)
	}
}

// Scenario 2: Schedule publication, verify non-early behavior, simulate restart from DataDir,
// and verify automatic catch-up recovery via StartScheduler.
func TestV5Scenario2ScheduledPublicationExecutionAndRestartRecovery(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	adminPr := &admin.Principal{ID: "u_admin", Name: "Scheduler Admin", Roles: []string{"administrator"}, IsSuperAdmin: true}

	panel1, err := admin.New(admin.Config{
		DataDir:              dataDir,
		AllowUnauthenticated: true,
	})
	if err != nil {
		t.Fatalf("panel1 New: %v", err)
	}

	item, err := panel1.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:  "Scheduled Embargo Release",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Embargoed announcement payload."}},
	})
	if err != nil {
		t.Fatalf("SaveContent: %v", err)
	}

	future := time.Now().UTC().Add(180 * time.Millisecond)
	schedItem, err := panel1.TransitionContent(ctx, adminPr, "post", item.ID, admin.StatusScheduled, &future)
	if err != nil || schedItem.Status != admin.StatusScheduled {
		t.Fatalf("TransitionContent scheduled: err=%v item=%+v", err, schedItem)
	}

	// Verify NOT published before PublishAt and NOT visible in RSS feed
	earlyPub, err := panel1.PublishDueScheduled(ctx, adminPr, time.Now().UTC())
	if err != nil || len(earlyPub) != 0 {
		t.Fatalf("expected 0 early publications, got %d (err=%v)", len(earlyPub), err)
	}
	rssBefore := panel1.RenderRSS20Feed("https://example.org", "")
	if strings.Contains(rssBefore, "Scheduled Embargo Release") {
		t.Fatalf("scheduled post leaked into RSS feed prior to PublishAt")
	}

	// Wait until PublishAt is due, then simulate a process restart on the persisted DataDir!
	time.Sleep(220 * time.Millisecond)

	panel2, err := admin.New(admin.Config{
		DataDir:              dataDir,
		AllowUnauthenticated: true,
	})
	if err != nil {
		t.Fatalf("panel2 cold restart New: %v", err)
	}

	schedCtx, schedCancel := context.WithCancel(ctx)
	doneCh := panel2.StartScheduler(schedCtx, 40*time.Millisecond)

	deadline := time.Now().Add(2 * time.Second)
	publishedAfterRestart := false
	for time.Now().Before(deadline) {
		got, _, gErr := panel2.GetContent("", "post", item.ID)
		if gErr == nil && got.Status == admin.StatusPublished {
			publishedAfterRestart = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	schedCancel()
	<-doneCh

	if !publishedAfterRestart {
		t.Fatalf("expected StartScheduler startup recovery to publish overdue scheduled post after restart")
	}
	rssAfter := panel2.RenderRSS20Feed("https://example.org", "")
	if !strings.Contains(rssAfter, "Scheduled Embargo Release") {
		t.Fatalf("expected published post in RSS feed after scheduler recovery")
	}
}

// Scenario 3: Search, discrete filters, sortable columns, Quick Edit, Bulk Edit, Trash, Undo/Restore,
// Empty Trash, and non-leakage of trashed/private/password posts in feeds/sitemaps/delivery/static export.
func TestV5Scenario3ListSearchFilterQuickEditBulkEditTrashAndLeakGuards(t *testing.T) {
	ctx := context.Background()
	adminPr := &admin.Principal{ID: "u_admin", Name: "Chief Editor", Roles: []string{"administrator"}, IsSuperAdmin: true}
	panel, err := admin.New(admin.Config{
		DataDir:              t.TempDir(),
		CSRFSecret:           []byte("v5-scenario3-csrf-secret-key-2026"),
		AllowUnauthenticated: false,
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return adminPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	catGo, err := panel.CreateTerm(ctx, adminPr, "category", "Go Runtime", "go-runtime", "", "Runtime internals")
	if err != nil {
		t.Fatalf("CreateTerm category: %v", err)
	}
	catOps, err := panel.CreateTerm(ctx, adminPr, "category", "Operations", "operations", "", "SRE & Ops")
	if err != nil {
		t.Fatalf("CreateTerm category 2: %v", err)
	}
	if _, err := panel.UpdateTerm(ctx, adminPr, catOps.ID, "Cloud Operations", "cloud-operations", "", "Updated ops category"); err != nil {
		t.Fatalf("UpdateTerm: %v", err)
	}

	pAlpha, _ := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:   "Alpha Goroutine Scheduler",
		TermIDs: []string{catGo.ID},
		Blocks:  []admin.ContentBlock{{Type: "paragraph", Text: "Scheduler deep dive."}},
	})
	_, _ = panel.TransitionContent(ctx, adminPr, "post", pAlpha.ID, admin.StatusPublished, nil)

	pBeta, _ := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:   "Beta Zero-Allocation Networking",
		TermIDs: []string{catGo.ID},
		Blocks:  []admin.ContentBlock{{Type: "paragraph", Text: "Epoll and kqueue loops."}},
	})
	_, _ = panel.TransitionContent(ctx, adminPr, "post", pBeta.ID, admin.StatusPublished, nil)

	pPriv, _ := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:      "Confidential Runbook",
		Visibility: "private",
		Blocks:     []admin.ContentBlock{{Type: "paragraph", Text: "Internal eyes only."}},
	})
	_, _ = panel.TransitionContent(ctx, adminPr, "post", pPriv.ID, admin.StatusPublished, nil)

	pPass, _ := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:      "Embargoed Subscriber Briefing",
		Visibility: "password",
		Password:   "secret-passcode",
		Blocks:     []admin.ContentBlock{{Type: "paragraph", Text: "Password gated body."}},
	})
	_, _ = panel.TransitionContent(ctx, adminPr, "post", pPass.ID, admin.StatusPublished, nil)

	// 1. Search, category filter, and sortable column HTML check (aria-sort only on sorted column)
	listReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/admin/cms/post?q=Alpha&term=%s&sort=title&dir=asc", catGo.ID), nil)
	listRec := httptest.NewRecorder()
	panel.ServeHTTP(listRec, listReq)
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post", listRec)
	listBody := listRec.Body.String()
	if !strings.Contains(listBody, "Alpha Goroutine Scheduler") || strings.Contains(listBody, "Beta Zero-Allocation Networking") {
		t.Fatalf("search + term filter mismatch on /admin/cms/post")
	}
	if strings.Count(listBody, `aria-sort=`) != 1 || !strings.Contains(listBody, `aria-sort="ascending"`) {
		t.Fatalf("expected aria-sort=\"ascending\" on active column only, got count=%d", strings.Count(listBody, `aria-sort=`))
	}

	// 2. Quick Edit inline update (sticky + comment_status + title)
	stickyTrue := true
	qeUpdated, err := panel.QuickUpdateContent(ctx, adminPr, "post", pAlpha.ID, admin.QuickEditInput{
		Title:         "Alpha Goroutine Scheduler (Pinned)",
		Slug:          "alpha-goroutine-scheduler",
		Status:        "published",
		Sticky:        &stickyTrue,
		CommentStatus: "closed",
	})
	if err != nil || !qeUpdated.Sticky || qeUpdated.CommentStatus != "closed" {
		t.Fatalf("QuickUpdateContent failed: err=%v item=%+v", err, qeUpdated)
	}

	// 3. Bulk Edit across pAlpha and pBeta to add Cloud Operations category
	affected, err := panel.BulkContentAction(ctx, adminPr, "post", admin.BulkEditInput{
		IDs:        []string{pAlpha.ID, pBeta.ID},
		Action:     "bulk_edit",
		AddTermIDs: []string{catOps.ID},
	}, false)
	if err != nil || affected != 2 {
		t.Fatalf("BulkContentAction bulk_edit expected 2 affected, got %d (err=%v)", affected, err)
	}

	// 4. Trash pBeta via HTML route -> verify Undo link in redirect -> Verify non-leakage in feeds/sitemaps/delivery/static!
	csrf := panel.IssueCSRFToken(adminPr)
	trashForm := url.Values{"_csrf": {csrf}}
	trashReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post/"+pBeta.ID+"/trash", strings.NewReader(trashForm.Encode()))
	trashReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	trashRec := httptest.NewRecorder()
	panel.ServeHTTP(trashRec, trashReq)
	if trashRec.Code != http.StatusSeeOther || !strings.Contains(trashRec.Header().Get("Location"), "undo=") {
		t.Fatalf("expected 303 redirect with Undo parameter after trashing post, got %d (%s)", trashRec.Code, trashRec.Header().Get("Location"))
	}

	// Verify trashed pBeta, private pPriv, and password-protected pPass NEVER leak into public syndication, delivery, or static export
	rssXML := panel.RenderRSS20Feed("https://example.org", "")
	sitemapXML := panel.RenderXMLSitemap("https://example.org", "")
	for _, forbiddenTitle := range []string{"Beta Zero-Allocation Networking", "Confidential Runbook", "Embargoed Subscriber Briefing", "Internal eyes only", "Password gated body"} {
		if strings.Contains(rssXML, forbiddenTitle) {
			t.Fatalf("non-public or trashed content %q leaked into RSS feed!", forbiddenTitle)
		}
	}
	if strings.Contains(sitemapXML, pBeta.Slug) || strings.Contains(sitemapXML, pPriv.Slug) || strings.Contains(sitemapXML, pPass.Slug) {
		t.Fatalf("trashed/private/password slug leaked into XML sitemap: %s", sitemapXML)
	}

	dlvTok, _ := panel.IssueDeliveryToken(adminPr, "public-reader", []string{"post"}, time.Hour)
	dlvReq := httptest.NewRequest(http.MethodGet, "/admin/delivery/content/post", nil)
	dlvReq.Header.Set("Authorization", "Bearer "+dlvTok)
	dlvRec := httptest.NewRecorder()
	panel.ServeHTTP(dlvRec, dlvReq)
	if strings.Contains(dlvRec.Body.String(), "Confidential Runbook") || strings.Contains(dlvRec.Body.String(), "Embargoed Subscriber Briefing") || strings.Contains(dlvRec.Body.String(), "Beta Zero-Allocation") {
		t.Fatalf("trashed/private/password post leaked into Headless Delivery API: %s", dlvRec.Body.String())
	}

	staticMan, err := panel.ExportStaticSite(ctx, adminPr, admin.StaticExportOptions{
		SiteURL:   "https://example.org",
		OutputDir: t.TempDir(),
	})
	if err != nil || staticMan.PublishedCount != 1 {
		t.Fatalf("expected only 1 public non-trashed post in static export, got %+v (err=%v)", staticMan, err)
	}

	// 5. Restore pBeta from Trash (WordPress 5.6+ safe-untrash restores to StatusDraft so editors review before re-publishing),
	// then trash a temporary post and run EmptyTrash.
	restoredBeta, err := panel.RestoreContent(ctx, adminPr, "post", pBeta.ID)
	if err != nil || restoredBeta.Status != admin.StatusDraft {
		t.Fatalf("RestoreContent expected safe restoration to StatusDraft, got err=%v status=%s", err, restoredBeta.Status)
	}

	pTemp, _ := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{Title: "Disposable Draft"})
	_, _ = panel.TrashContent(ctx, adminPr, "post", pTemp.ID)
	purged, err := panel.EmptyTrash(ctx, adminPr, "post")
	if err != nil || purged != 1 {
		t.Fatalf("EmptyTrash expected 1 purged item, got %d (err=%v)", purged, err)
	}
	if _, _, err := panel.GetContent("", "post", pTemp.ID); !errors.Is(err, admin.ErrNotFound) {
		t.Fatalf("expected purged post to return ErrNotFound, got %v", err)
	}
}

// Scenario 4: Users, Profiles, Roles & Strict Server-Side Capability + Ownership Authorization.
func TestV5Scenario4UsersRolesProfilesAndStrictAuthorizationMatrix(t *testing.T) {
	ctx := context.Background()
	rootPr := &admin.Principal{ID: "u_root", Name: "Root Admin", Roles: []string{"administrator"}, IsSuperAdmin: true}

	var activePr *admin.Principal
	panel, err := admin.New(admin.Config{
		DataDir:    t.TempDir(),
		LoginURL:   "/login",
		CSRFSecret: []byte("v5-scenario4-csrf-secret-key-2026"),
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return activePr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	// 1. Create persisted users for Administrator, Editor, Author, Contributor, and Subscriber + authenticate PBKDF2 password
	uAdmin, err := panel.CreateUser(ctx, rootPr, admin.UserInput{
		ID: "u_admin_1", Username: "ada", Email: "ada@example.org", DisplayName: "Ada Admin",
		Roles: []string{"administrator"}, Password: "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatalf("CreateUser admin: %v", err)
	}
	uEditor, _ := panel.CreateUser(ctx, rootPr, admin.UserInput{
		ID: "u_editor_1", Username: "maya", Email: "maya@example.org", DisplayName: "Maya Editor",
		Roles: []string{"editor"}, Password: "editor-secure-password",
	})
	uAuthor, _ := panel.CreateUser(ctx, rootPr, admin.UserInput{
		ID: "u_author_1", Username: "jordan", Email: "jordan@example.org", DisplayName: "Jordan Author",
		Roles: []string{"author"}, Password: "author-secure-password",
	})
	uContrib, _ := panel.CreateUser(ctx, rootPr, admin.UserInput{
		ID: "u_contrib_1", Username: "casey", Email: "casey@example.org", DisplayName: "Casey Contributor",
		Roles: []string{"contributor"}, Password: "contrib-secure-password",
	})
	uSub, _ := panel.CreateUser(ctx, rootPr, admin.UserInput{
		ID: "u_sub_1", Username: "sam", Email: "sam@example.org", DisplayName: "Sam Subscriber",
		Roles: []string{"subscriber"}, Password: "subscriber-secure-password",
	})

	if _, err := panel.AuthenticateUserPassword(ctx, "", "jordan", "wrong-password"); !errors.Is(err, admin.ErrUnauthenticated) {
		t.Fatalf("expected wrong password to fail with ErrUnauthenticated, got %v", err)
	}
	authorPr, err := panel.AuthenticateUserPassword(ctx, "", "jordan@example.org", "author-secure-password")
	if err != nil || authorPr.ID != uAuthor.ID {
		t.Fatalf("AuthenticateUserPassword failed: err=%v pr=%+v", err, authorPr)
	}
	adminPr := panel.PrincipalForUser(uAdmin)
	editorPr := panel.PrincipalForUser(uEditor)
	contribPr := panel.PrincipalForUser(uContrib)
	subPr := panel.PrincipalForUser(uSub)

	// 2. Custom Role creation
	if _, err := panel.SaveRole(ctx, adminPr, admin.RoleSpec{
		Slug:         "copy_reviewer",
		Title:        "Copy Reviewer",
		Capabilities: []string{"read", "edit_posts", "edit_others_posts"},
	}); err != nil {
		t.Fatalf("SaveRole custom: %v", err)
	}

	// 3. Subscriber restrictions: can view /admin & update own profile, 403 on posts, media, comments, users, settings, import
	activePr = subPr
	for _, deniedPath := range []string{"/admin/cms/post", "/admin/media", "/admin/comments", "/admin/users", "/admin/settings", "/admin/tools/import"} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, deniedPath, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("Subscriber GET %s expected 403, got %d", deniedPath, rec.Code)
		}
	}
	if _, err := panel.UpdateOwnProfile(ctx, subPr, admin.ProfileInput{DisplayName: "Sam Reader"}); err != nil {
		t.Fatalf("Subscriber UpdateOwnProfile should succeed: %v", err)
	}
	if _, err := panel.UpdateUser(ctx, subPr, uSub.ID, admin.UserInput{Roles: []string{"administrator"}}); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("Subscriber must not escalate own role via UpdateUser: %v", err)
	}

	// 4. Contributor restrictions: can save own draft, CANNOT publish, CANNOT upload media, CANNOT edit Author's post
	contribDraft, err := panel.SaveContent(ctx, contribPr, "post", "", admin.ContentInput{
		Title:  "Contributor Pitch Draft",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Ready for editor review."}},
	})
	if err != nil {
		t.Fatalf("Contributor SaveContent own draft failed: %v", err)
	}
	if _, err := panel.TransitionContent(ctx, contribPr, "post", contribDraft.ID, admin.StatusPublished, nil); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("Contributor publish must fail with ErrForbidden, got %v", err)
	}
	if _, err := panel.InitMediaUploadSession(ctx, contribPr, "photo.png", "", "", "", "", 128); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("Contributor upload must fail with ErrForbidden, got %v", err)
	}

	// 5. Author restrictions: can publish own post, CANNOT edit/trash Contributor's draft, CANNOT edit Pages, Settings, or Users
	authorPost, err := panel.SaveContent(ctx, authorPr, "post", "", admin.ContentInput{
		Title:  "Author Own Post",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Authored by Jordan."}},
	})
	if err != nil {
		t.Fatalf("Author SaveContent own post: %v", err)
	}
	if _, err := panel.TransitionContent(ctx, authorPr, "post", authorPost.ID, admin.StatusPublished, nil); err != nil {
		t.Fatalf("Author publishing own post should succeed: %v", err)
	}
	if _, err := panel.SaveContent(ctx, authorPr, "post", contribDraft.ID, admin.ContentInput{Title: "Hijack"}); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("Author editing another user's post must fail with ErrForbidden, got %v", err)
	}
	if _, err := panel.TrashContent(ctx, authorPr, "post", contribDraft.ID); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("Author trashing another user's post must fail with ErrForbidden, got %v", err)
	}
	if _, err := panel.SaveContent(ctx, authorPr, "page", "", admin.ContentInput{Title: "Unauthorized Page"}); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("Author creating page must fail with ErrForbidden, got %v", err)
	}

	// 6. Editor capabilities & limits: CAN publish Contributor's draft and create Pages, CANNOT manage Users, Settings, or Import
	if _, err := panel.TransitionContent(ctx, editorPr, "post", contribDraft.ID, admin.StatusPublished, nil); err != nil {
		t.Fatalf("Editor publishing contributor draft should succeed: %v", err)
	}
	// Once published, Contributor can no longer edit their own now-published post!
	if _, err := panel.SaveContent(ctx, contribPr, "post", contribDraft.ID, admin.ContentInput{Title: "Post-publish tamper"}); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("Contributor editing already-published post must fail with ErrForbidden, got %v", err)
	}
	if _, err := panel.CreateUser(ctx, editorPr, admin.UserInput{Username: "rogue", Email: "r@example.org", Password: "password1234"}); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("Editor CreateUser must fail with ErrForbidden, got %v", err)
	}
	if _, err := panel.UpdateSettings(ctx, editorPr, "general", map[string]any{"site_title": "Rogue"}); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("Editor UpdateSettings must fail with ErrForbidden, got %v", err)
	}

	// 7. Session revocation epoch, self-deletion guard, and user deletion with content reassignment
	staleAuthorPr := authorPr // carries session_epoch="1"
	if _, err := panel.RevokeUserSessions(ctx, adminPr, uAuthor.ID); err != nil {
		t.Fatalf("RevokeUserSessions: %v", err)
	}
	if _, err := panel.SaveContent(ctx, staleAuthorPr, "post", "", admin.ContentInput{Title: "Revoked Session Write"}); !errors.Is(err, admin.ErrUnauthenticated) {
		t.Fatalf("expected stale session_epoch Principal to fail with ErrUnauthenticated, got %v", err)
	}
	if _, err := panel.DeleteUser(ctx, adminPr, uAdmin.ID, "", true); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("expected self-deletion to fail with ErrConflict, got %v", err)
	}
	reassigned, err := panel.DeleteUser(ctx, adminPr, uAuthor.ID, uEditor.ID, true)
	if err != nil || reassigned != 1 {
		t.Fatalf("DeleteUser with reassignment expected 1 reassigned post, got %d (err=%v)", reassigned, err)
	}
	reassignedPost, _, _ := panel.GetContent("", "post", authorPost.ID)
	if reassignedPost.AuthorID != uEditor.ID {
		t.Fatalf("expected post AuthorID reassigned to %s, got %s", uEditor.ID, reassignedPost.AuthorID)
	}
}

// Scenario 5: Autosave recovery, concurrent stale-update conflict detection without silent data loss,
// interrupted resumable chunked media upload recovery, and referenced-media safe deletion guard.
func TestV5Scenario5AutosaveConflictResolutionAndResumableMediaUploads(t *testing.T) {
	ctx := context.Background()
	alice := &admin.Principal{ID: "u_alice", Name: "Alice Editor", Roles: []string{"editor"}}
	bob := &admin.Principal{ID: "u_bob", Name: "Bob Editor", Roles: []string{"editor"}}

	var currentActor = alice
	panel, err := admin.New(admin.Config{
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v5-scenario5-csrf-secret-key-2026"),
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return currentActor, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	// 1. Create post at revision 1, save an autosave for Alice, verify editor banner, and restore autosave
	post, err := panel.SaveContent(ctx, alice, "post", "", admin.ContentInput{
		Title:  "Shared Release Notes",
		Blocks: []admin.ContentBlock{{ID: "b1", Type: "paragraph", Text: "Baseline revision 1."}},
	})
	if err != nil || post.CurrentRevision != 1 {
		t.Fatalf("SaveContent rev 1: %v", err)
	}

	aliceCSRF := panel.IssueCSRFToken(alice)
	asReq := httptest.NewRequest(http.MethodPost, "/admin/api/cms/post/"+post.ID+"/autosave",
		strings.NewReader(`{"title":"Shared Release Notes (Alice Autosave)","blocks":[{"id":"b1","type":"paragraph","text":"Alice unsaved draft work."}],"base_revision":1}`))
	asReq.Header.Set("X-CSRF-Token", aliceCSRF)
	asReq.Header.Set("Content-Type", "application/json")
	asRec := httptest.NewRecorder()
	panel.ServeHTTP(asRec, asReq)
	if asRec.Code != http.StatusOK {
		t.Fatalf("POST autosave failed (%d): %s", asRec.Code, asRec.Body.String())
	}

	editStudioRec := httptest.NewRecorder()
	panel.ServeHTTP(editStudioRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID, nil))
	if !strings.Contains(editStudioRec.Body.String(), "newer autosave") {
		t.Fatalf("expected studio HTML to surface newer autosave recovery banner")
	}

	restoredFromAS, err := panel.RestoreAutosave(ctx, alice, "post", post.ID)
	if err != nil || restoredFromAS.CurrentRevision != 2 || restoredFromAS.Title != "Shared Release Notes (Alice Autosave)" {
		t.Fatalf("RestoreAutosave failed: err=%v item=%+v", err, restoredFromAS)
	}

	// 2. Concurrent editing conflict:
	// Both Alice and Bob opened revision 2 (`base_revision: 2`).
	// Alice saves revision 3 first. Bob submits stale `base_revision: 2` -> HTTP 409 EDIT_CONFLICT,
	// Alice's revision 3 remains intact, AND Bob's submitted text is preserved in Bob's autosave!
	_, err = panel.SaveContent(ctx, alice, "post", post.ID, admin.ContentInput{
		Title:        "Shared Release Notes — Alice Final",
		Blocks:       []admin.ContentBlock{{ID: "b1", Type: "paragraph", Text: "Alice committed revision 3."}},
		BaseRevision: 2,
	})
	if err != nil {
		t.Fatalf("Alice rev 3 save: %v", err)
	}

	currentActor = bob
	bobCSRF := panel.IssueCSRFToken(bob)
	stalePut := httptest.NewRequest(http.MethodPut, "/admin/api/cms/post/"+post.ID,
		strings.NewReader(`{"title":"Bob Concurrent Edit","blocks":[{"id":"b1","type":"paragraph","text":"Bob precious paragraph that must not be lost."}],"base_revision":2}`))
	stalePut.Header.Set("X-CSRF-Token", bobCSRF)
	stalePut.Header.Set("Content-Type", "application/json")
	staleRec := httptest.NewRecorder()
	panel.ServeHTTP(staleRec, stalePut)
	if staleRec.Code != http.StatusConflict || !strings.Contains(staleRec.Body.String(), "EDIT_CONFLICT") {
		t.Fatalf("expected 409 EDIT_CONFLICT on stale base_revision, got %d: %s", staleRec.Code, staleRec.Body.String())
	}

	// Verify Alice's rev 3 was NOT overwritten AND Bob's work was safely captured in Bob's autosave!
	livePost, _, _ := panel.GetContent("", "post", post.ID)
	if livePost.CurrentRevision != 3 || livePost.Title != "Shared Release Notes — Alice Final" {
		t.Fatalf("stale save overwrote live revision: %+v", livePost)
	}
	bobAutosave, hasBobAS := panel.GetAutosave("", "post", post.ID, bob.ID)
	if !hasBobAS || bobAutosave.Title != "Bob Concurrent Edit" || !strings.Contains(bobAutosave.Blocks[0].Text, "must not be lost") {
		t.Fatalf("expected Bob's conflicting submission preserved in autosave, got has=%v as=%+v", hasBobAS, bobAutosave)
	}

	// Also verify HTML form submission with stale base_revision renders 409 conflict resolution UI without data loss
	htmlForm := url.Values{
		"_csrf":         {bobCSRF},
		"title":         {"Bob HTML Stale Submit"},
		"base_revision": {"2"},
		"blocks_json":   {`[{"id":"b1","type":"paragraph","text":"Bob HTML work preserved."}]`},
	}
	htmlConflictReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post/"+post.ID, strings.NewReader(htmlForm.Encode()))
	htmlConflictReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	htmlConflictRec := httptest.NewRecorder()
	panel.ServeHTTP(htmlConflictRec, htmlConflictReq)
	if htmlConflictRec.Code != http.StatusConflict || !strings.Contains(htmlConflictRec.Body.String(), "Edit Conflict Detected") {
		t.Fatalf("expected HTML 409 Edit Conflict screen, got %d", htmlConflictRec.Code)
	}

	// Resolve conflict via explicit force_overwrite=1 -> creates revision 4 cleanly
	htmlForm.Set("force_overwrite", "1")
	resolveReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post/"+post.ID, strings.NewReader(htmlForm.Encode()))
	resolveReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resolveRec := httptest.NewRecorder()
	panel.ServeHTTP(resolveRec, resolveReq)
	if resolveRec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 after force_overwrite conflict resolution, got %d", resolveRec.Code)
	}
	resolvedPost, _, _ := panel.GetContent("", "post", post.ID)
	if resolvedPost.CurrentRevision != 4 || resolvedPost.Title != "Bob HTML Stale Submit" {
		t.Fatalf("expected revision 4 after explicit conflict overwrite, got %+v", resolvedPost)
	}

	// 3. Interrupted resumable chunked upload over HTTP + SafeDeleteMedia reference guard
	currentActor = alice
	fullPNG := makeTestPNGBytes(96, 96)
	splitAt := len(fullPNG) / 2

	initBody := fmt.Sprintf(`{"filename":"resumable-banner.png","title":"Resumable Banner","alt_text":"Banner alt","total_bytes":%d}`, len(fullPNG))
	initReq := httptest.NewRequest(http.MethodPost, "/admin/api/media/uploads", strings.NewReader(initBody))
	initReq.Header.Set("X-CSRF-Token", aliceCSRF)
	initReq.Header.Set("Content-Type", "application/json")
	initRec := httptest.NewRecorder()
	panel.ServeHTTP(initRec, initReq)
	if initRec.Code != http.StatusCreated {
		t.Fatalf("upload session init expected 201, got %d: %s", initRec.Code, initRec.Body.String())
	}
	var initOut struct {
		Session admin.MediaUploadSession `json:"session"`
	}
	_ = json.Unmarshal(initRec.Body.Bytes(), &initOut)
	sid := initOut.Session.ID

	// Upload chunk 1 (0..splitAt)
	c1Req := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/admin/api/media/uploads/%s/chunk?offset=0", sid), bytes.NewReader(fullPNG[:splitAt]))
	c1Req.Header.Set("X-CSRF-Token", aliceCSRF)
	c1Rec := httptest.NewRecorder()
	panel.ServeHTTP(c1Rec, c1Req)
	if c1Rec.Code != http.StatusOK {
		t.Fatalf("chunk 1 expected 200, got %d: %s", c1Rec.Code, c1Rec.Body.String())
	}

	// Simulate reconnect: query server offset via GET /admin/api/media/uploads/{sid} and verify wrong offset returns 409
	wrongReq := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/admin/api/media/uploads/%s/chunk?offset=0", sid), bytes.NewReader(fullPNG[:16]))
	wrongReq.Header.Set("X-CSRF-Token", aliceCSRF)
	wrongRec := httptest.NewRecorder()
	panel.ServeHTTP(wrongRec, wrongReq)
	if wrongRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 OFFSET_CONFLICT on mismatched offset, got %d", wrongRec.Code)
	}

	statRec := httptest.NewRecorder()
	panel.ServeHTTP(statRec, httptest.NewRequest(http.MethodGet, "/admin/api/media/uploads/"+sid, nil))
	var statOut struct {
		Session admin.MediaUploadSession `json:"session"`
	}
	_ = json.Unmarshal(statRec.Body.Bytes(), &statOut)
	if statOut.Session.ReceivedBytes != int64(splitAt) {
		t.Fatalf("expected ReceivedBytes=%d, got %d", splitAt, statOut.Session.ReceivedBytes)
	}

	// Resume remaining bytes from ReceivedBytes and finalize
	c2Req := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/admin/api/media/uploads/%s/chunk?offset=%d", sid, statOut.Session.ReceivedBytes), bytes.NewReader(fullPNG[splitAt:]))
	c2Req.Header.Set("X-CSRF-Token", aliceCSRF)
	c2Rec := httptest.NewRecorder()
	panel.ServeHTTP(c2Rec, c2Req)
	if c2Rec.Code != http.StatusOK {
		t.Fatalf("chunk 2 expected 200, got %d: %s", c2Rec.Code, c2Rec.Body.String())
	}

	compReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/admin/api/media/uploads/%s/complete", sid), nil)
	compReq.Header.Set("X-CSRF-Token", aliceCSRF)
	compRec := httptest.NewRecorder()
	panel.ServeHTTP(compRec, compReq)
	if compRec.Code != http.StatusCreated {
		t.Fatalf("complete upload expected 201, got %d: %s", compRec.Code, compRec.Body.String())
	}
	var compOut struct {
		Item admin.MediaItem `json:"item"`
	}
	_ = json.Unmarshal(compRec.Body.Bytes(), &compOut)
	if compOut.Item.Width != 96 || compOut.Item.Height != 96 {
		t.Fatalf("expected 96x96 decoded PNG metadata after resumable upload, got %+v", compOut.Item)
	}

	// Reference compOut.Item in post and verify SafeDeleteMedia blocks unforced deletion (ErrConflict)
	_, err = panel.SaveContent(ctx, alice, "post", post.ID, admin.ContentInput{
		Title:           "Post With Resumed Banner",
		FeaturedMediaID: compOut.Item.ID,
		Blocks:          []admin.ContentBlock{{Type: "paragraph", Text: "Media attached."}},
	})
	if err != nil {
		t.Fatalf("SaveContent attaching media: %v", err)
	}
	adminPr := &admin.Principal{ID: "u_admin", Roles: []string{"administrator"}, IsSuperAdmin: true}
	if _, err := panel.SafeDeleteMedia(ctx, adminPr, compOut.Item.ID, true, false); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("expected SafeDeleteMedia without force to block deletion of referenced asset with ErrConflict, got %v", err)
	}
	if refs, err := panel.SafeDeleteMedia(ctx, adminPr, compOut.Item.ID, true, true); err != nil || len(refs) == 0 {
		t.Fatalf("SafeDeleteMedia with forceDetach=true should detach and delete cleanly: err=%v refs=%v", err, refs)
	}
}

// Scenario 6: Screen Options, Comments Moderation & Anti-Abuse, WordPress WXR 1.2 Import/Export,
// Site Health, Full V5 HTML Route CSP/Accessibility Scan, and Benchmarks.
func TestV5Scenario6ScreenOptionsCommentsWXRImportSiteHealthAndAccessibilityScan(t *testing.T) {
	ctx := context.Background()
	adminPr := &admin.Principal{ID: "u_admin", Name: "Ops Lead", Roles: []string{"administrator"}, IsSuperAdmin: true}

	panel, err := admin.New(admin.Config{
		BrandTitle: "Sovereign Press V5",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v5-scenario6-csrf-secret-key-2026"),
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return adminPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	// 1. Seed post + categories/tags + Discussion anti-abuse rules
	cat, _ := panel.CreateTerm(ctx, adminPr, "category", "Engineering", "engineering", "", "")
	tag, _ := panel.CreateTerm(ctx, adminPr, "tag", "GoLang", "golang", "", "")
	post, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:   "Comments & Portability Verification",
		Excerpt: "Verifying threaded moderation and WXR 1.2.",
		TermIDs: []string{cat.ID, tag.ID},
		Blocks:  []admin.ContentBlock{{Type: "paragraph", Text: "Clean server-rendered article."}},
	})
	if err != nil {
		t.Fatalf("SaveContent: %v", err)
	}
	_, _ = panel.TransitionContent(ctx, adminPr, "post", post.ID, admin.StatusPublished, nil)

	_, err = panel.UpdateSettings(ctx, adminPr, "discussion", map[string]any{
		"default_comment_status": "open",
		"require_name_email":     true,
		"comment_moderation":     false,
		"comment_max_links":      2,
		"moderation_keys":        "review-hold",
		"disallowed_keys":        "buy-crypto-spam",
	})
	if err != nil {
		t.Fatalf("UpdateSettings discussion: %v", err)
	}

	// 2. Comments anti-abuse & threaded moderation
	// - Disallowed keyword -> auto-marked spam
	spamCmt, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID: post.ID, AuthorName: "Bot", AuthorEmail: "bot@example.org", AuthorIP: "198.51.100.10",
		Body: "Check out buy-crypto-spam right now!",
	})
	if err != nil || spamCmt.Status != "spam" {
		t.Fatalf("expected disallowed keyword comment to be marked spam, got err=%v status=%s", err, spamCmt.Status)
	}
	// - Link flood (>= comment_max_links=2) -> held as pending
	linkCmt, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID: post.ID, AuthorName: "Linker", AuthorEmail: "link@example.org", AuthorIP: "198.51.100.11",
		Body: "Visit https://a.example and https://b.example for details.",
	})
	if err != nil || linkCmt.Status != "pending" {
		t.Fatalf("expected >=2 links comment to be held as pending, got err=%v status=%s", err, linkCmt.Status)
	}
	// - Clean comment -> approved + admin threaded reply
	cleanCmt, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID: post.ID, AuthorName: "Reader", AuthorEmail: "reader@example.org", AuthorIP: "198.51.100.12",
		Body: "Thoughtful engineering architecture!",
	})
	if err != nil || cleanCmt.Status != "approved" {
		t.Fatalf("expected clean comment approved when comment_moderation=false, got err=%v status=%s", err, cleanCmt.Status)
	}
	replyCmt, err := panel.CreateAdminCommentReply(ctx, adminPr, post.ID, cleanCmt.ID, "Thank you for reading!")
	if err != nil || replyCmt.ParentID != cleanCmt.ID || replyCmt.Status != "approved" {
		t.Fatalf("CreateAdminCommentReply failed: err=%v reply=%+v", err, replyCmt)
	}
	purgedSpam, err := panel.EmptySpamOrTrashComments(ctx, adminPr, "spam")
	if err != nil || purgedSpam != 1 {
		t.Fatalf("EmptySpamOrTrashComments expected 1 purged spam comment, got %d (err=%v)", purgedSpam, err)
	}

	// 3. Per-user Screen Options persistence (folded sidebar, compact density, hidden columns/widgets)
	folded := true
	prefs, err := panel.SaveScreenPreferences(ctx, adminPr, "cms:post", 15, []string{"tags"}, nil, "compact", &folded)
	if err != nil || !prefs.SidebarFolded || prefs.ListDensity != "compact" || prefs.Screens["cms:post"].PerPage != 15 {
		t.Fatalf("SaveScreenPreferences failed: err=%v prefs=%+v", err, prefs)
	}

	// 4. WordPress WXR 1.2 XML Export + Malicious Script Sanitization on WXR Import into fresh Panel
	wxrXML, err := panel.ExportWXR12XML(ctx, adminPr, admin.PortableExportFilter{})
	if err != nil || !strings.Contains(string(wxrXML), "<wp:wxr_version>1.2</wp:wxr_version>") {
		t.Fatalf("ExportWXR12XML failed: err=%v xml=%s", err, string(wxrXML))
	}

	// Inject an untrusted <script> tag into an exported WXR item to verify ImportWXR12XML strips XSS payloads
	injectedWXR := strings.Replace(string(wxrXML),
		"Clean server-rendered article.",
		"Clean server-rendered article.</p><script>alert('xss')</script><p onclick=\"evil()\">Safe paragraph.",
		1)

	freshPanel, err := admin.New(admin.Config{DataDir: t.TempDir(), AllowUnauthenticated: true})
	if err != nil {
		t.Fatalf("freshPanel New: %v", err)
	}
	dryRep, err := freshPanel.ImportWXR12XML(ctx, adminPr, []byte(injectedWXR), admin.ImportOptions{DryRun: true})
	if err != nil || !dryRep.DryRun || dryRep.ContentImported == 0 {
		t.Fatalf("ImportWXR12XML dry-run failed: err=%v rep=%+v", err, dryRep)
	}
	if len(freshPanel.ListContent("", "post", "", "")) != 0 {
		t.Fatalf("DryRun WXR import must not mutate target CMS state")
	}

	liveRep, err := freshPanel.ImportWXR12XML(ctx, adminPr, []byte(injectedWXR), admin.ImportOptions{})
	if err != nil || liveRep.ContentImported == 0 || liveRep.TermsImported < 2 || liveRep.CommentsImported == 0 {
		t.Fatalf("ImportWXR12XML live import failed: err=%v rep=%+v", err, liveRep)
	}
	importedPosts := freshPanel.ListContent("", "post", "", "")
	if len(importedPosts) != 1 || strings.Contains(importedPosts[0].RenderedHTML, "<script") || strings.Contains(importedPosts[0].RenderedHTML, "onclick=") {
		t.Fatalf("imported WXR post failed XSS sanitization: %+v", importedPosts)
	}

	// 5. Site Health report check
	health, err := panel.RunSiteHealthReport(ctx, adminPr)
	if err != nil || health.PassedCount <= 0 || health.InfoText == "" || len(health.Checks) < 5 {
		t.Fatalf("RunSiteHealthReport failed: err=%v health=%+v", err, health)
	}

	// 6. Comprehensive HTML route scan across every V5 screen for strict CSP, zero inline style/onclick,
	// mobile navigation drawer, and accessible landmarks!
	v5Routes := []string{
		"/admin",
		"/admin/cms/post",
		"/admin/cms/post/new",
		"/admin/cms/post/" + post.ID,
		"/admin/cms/page",
		"/admin/taxonomies?taxonomy=category",
		"/admin/media",
		"/admin/media?mode=list",
		"/admin/comments",
		"/admin/menus",
		"/admin/themes",
		"/admin/users",
		"/admin/users/new",
		"/admin/profile",
		"/admin/roles",
		"/admin/settings?group=general",
		"/admin/settings?group=discussion",
		"/admin/settings?group=permalinks",
		"/admin/tools",
		"/admin/tools/import",
		"/admin/tools/export",
		"/admin/tools/site-health",
		"/admin/audit",
	}
	for _, route := range v5Routes {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		assertStrictCSPAndAccessibleHTML(t, route, rec)
	}
}

func TestWordPressVisualParityInvariantsAndCSP(t *testing.T) {
	ctx := context.Background()
	adminPr := &admin.Principal{ID: "u_admin", Name: "Ada Operator", Roles: []string{"administrator"}, IsSuperAdmin: true}

	panel, err := admin.New(admin.Config{
		BrandTitle: "RawGo Studio & Ops",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("wp-parity-invariants-csrf-secret-2026"),
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return adminPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	if err := panel.RegisterResource(admin.ResourceSpec{
		Slug:          "subscribers",
		Title:         "Subscribers",
		SingularTitle: "Subscriber",
		Fields: []admin.FieldSpec{
			{Name: "email", Label: "Email", Type: admin.FieldEmail, Required: true, Sortable: true},
			{Name: "verified", Label: "Verified", Type: admin.FieldBoolean},
		},
	}); err != nil {
		t.Fatalf("RegisterResource: %v", err)
	}
	_, _ = panel.CreateRecord(ctx, adminPr, "subscribers", admin.Record{"email": "ada@rawgo.dev", "verified": true})
	post, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:  "Parity Structural Invariants",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "WordPress 1:1 anatomy check."}},
	})
	if err != nil {
		t.Fatalf("SaveContent: %v", err)
	}

	// 1. Standalone wp-login.php Sign-In HTML (default + #login_error validation state, zero inline styles/handlers)
	loginHTML := admin.RenderLoginPageHTML(admin.LoginViewOptions{
		BrandTitle:       "RawGo Studio & Ops",
		SiteURL:          "/",
		AssetsPrefix:     "/admin",
		ActionURL:        "/login",
		Username:         "admin",
		ErrorMessage:     "Incorrect password.",
		ShowDemoPersonas: true,
	})
	for _, want := range []string{`class="login wp-core-ui"`, `id="login"`, `id="login_error"`, `id="loginform"`, `id="user_login"`, `id="user_pass"`, `id="wp-submit"`} {
		if !strings.Contains(loginHTML, want) {
			t.Fatalf("RenderLoginPageHTML missing %s", want)
		}
	}
	if strings.Contains(loginHTML, " style=") || strings.Contains(loginHTML, "<style") || strings.Contains(loginHTML, " onclick=") {
		t.Fatalf("RenderLoginPageHTML violated strict CSP cleanliness")
	}

	// 2. Dashboard wp-admin chrome & .postbox anatomy (no SaaS .rg-topbar or uppercase sidebar headers)
	dashRec := httptest.NewRecorder()
	panel.ServeHTTP(dashRec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin", dashRec)
	dashHTML := dashRec.Body.String()
	for _, want := range []string{
		`id="wpadminbar"`,
		`id="adminmenuwrap"`,
		`id="adminmenu"`,
		`class="wp-menu-separator"`,
		`id="screen-meta-links"`,
		`id="show-settings-link"`,
		`id="contextual-help-link"`,
		`class="metabox-holder"`,
		`class="postbox"`,
		`id="rg-confirm-dialog"`,
	} {
		if !strings.Contains(dashHTML, want) {
			t.Fatalf("/admin missing expected wp-admin anatomy %s", want)
		}
	}
	if strings.Contains(dashHTML, `class="rg-topbar"`) || strings.Contains(dashHTML, "EDITORIAL &amp; CONTENT") {
		t.Fatalf("/admin retained legacy SaaS topbar or uppercase sidebar section header")
	}

	// 3. Posts List (.subsubsub, .tablenav, .wp-list-table, tr.inline-edit-row, .toggle-row)
	postsRec := httptest.NewRecorder()
	panel.ServeHTTP(postsRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post", postsRec)
	postsHTML := postsRec.Body.String()
	for _, want := range []string{
		`class="wp-heading-inline"`,
		`class="page-title-action"`,
		`class="subsubsub"`,
		`class="tablenav top"`,
		`wp-list-table widefat fixed striped`,
		`class="inline-edit-row"`,
		`QUICK EDIT`,
		`class="toggle-row"`,
	} {
		if !strings.Contains(postsHTML, want) {
			t.Fatalf("/admin/cms/post missing %s", want)
		}
	}

	// 4. Block Editor Fullscreen, Non-Fullscreen (?fullscreen=0), and Classic Mode (?classic=1)
	edFullRec := httptest.NewRecorder()
	panel.ServeHTTP(edFullRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID, nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post/{id}", edFullRec)
	edFullHTML := edFullRec.Body.String()
	for _, want := range []string{
		`is-fullscreen-mode`,
		`class="rg-gutenberg-shell"`,
		`class="rg-gb-header"`,
		`class="rg-gb-back-tile"`,
		`id="rg-gb-secondary-sidebar"`,
		`id="rg-gb-contextual-toolbar"`,
		`id="rg-gb-inspector"`,
		`id="rg-gb-prepublish-panel"`,
	} {
		if !strings.Contains(edFullHTML, want) {
			t.Fatalf("Fullscreen Block Editor missing %s", want)
		}
	}

	edNonFullRec := httptest.NewRecorder()
	panel.ServeHTTP(edNonFullRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID+"?fullscreen=0", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post/{id}?fullscreen=0", edNonFullRec)
	if strings.Contains(edNonFullRec.Body.String(), `is-fullscreen-mode`) {
		t.Fatalf("expected ?fullscreen=0 to omit is-fullscreen-mode body class")
	}

	edClassicRec := httptest.NewRecorder()
	panel.ServeHTTP(edClassicRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID+"?classic=1", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post/{id}?classic=1", edClassicRec)
	for _, want := range []string{`id="poststuff"`, `id="titlediv"`, `class="quicktags-toolbar"`, `id="submitdiv"`} {
		if !strings.Contains(edClassicRec.Body.String(), want) {
			t.Fatalf("Classic Editor (?classic=1) missing %s", want)
		}
	}

	// 5. Nova-Style Generic Resource rendered in 100% authentic .wp-list-table & .form-table
	resListRec := httptest.NewRecorder()
	panel.ServeHTTP(resListRec, httptest.NewRequest(http.MethodGet, "/admin/resources/subscribers", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/resources/subscribers", resListRec)
	if !strings.Contains(resListRec.Body.String(), `wp-list-table widefat fixed striped`) || !strings.Contains(resListRec.Body.String(), `class="rg-wp-status"`) {
		t.Fatalf("generic resource list missing wp-list-table or native rg-wp-status")
	}
	resNewRec := httptest.NewRecorder()
	panel.ServeHTTP(resNewRec, httptest.NewRequest(http.MethodGet, "/admin/resources/subscribers/new", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/resources/subscribers/new", resNewRec)
	if !strings.Contains(resNewRec.Body.String(), `class="form-table"`) {
		t.Fatalf("generic resource form missing .form-table")
	}
}

func BenchmarkQueryContentV5(b *testing.B) {
	ctx := context.Background()
	pr := &admin.Principal{ID: "bench_admin", Roles: []string{"administrator"}, IsSuperAdmin: true}
	panel, err := admin.New(admin.Config{AllowUnauthenticated: true})
	if err != nil {
		b.Fatalf("admin.New: %v", err)
	}
	cat, _ := panel.CreateTerm(ctx, pr, "category", "Benchmarks", "benchmarks", "", "")
	for i := range 120 {
		it, _ := panel.SaveContent(ctx, pr, "post", "", admin.ContentInput{
			Title:   fmt.Sprintf("Benchmark Article %03d", i),
			TermIDs: []string{cat.ID},
			Blocks:  []admin.ContentBlock{{Type: "paragraph", Text: "Throughput and allocation measurement."}},
		})
		if i%2 == 0 {
			_, _ = panel.TransitionContent(ctx, pr, "post", it.ID, admin.StatusPublished, nil)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		res := panel.QueryContent(pr, admin.ContentListQuery{
			ContentType: "post",
			Status:      "published",
			Search:      "Article",
			TermID:      cat.ID,
			SortField:   "title",
			Page:        1,
			PerPage:     20,
		})
		if res.Total == 0 {
			b.Fatal("expected non-empty QueryContent result")
		}
	}
}

func BenchmarkDashboardRenderV5(b *testing.B) {
	pr := &admin.Principal{ID: "bench_admin", Name: "Bench Operator", Roles: []string{"administrator"}, IsSuperAdmin: true}
	panel, err := admin.New(admin.Config{
		CSRFSecret: []byte("bench-dashboard-v5-csrf-secret-key"),
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return pr, nil
		}),
	})
	if err != nil {
		b.Fatalf("admin.New: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status %d", rec.Code)
		}
	}
}
