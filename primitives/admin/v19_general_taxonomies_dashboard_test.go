package admin_test

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV19GeneralMediaSettingsTaxonomiesQuickEditAndDashboardActivity(t *testing.T) {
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
	// 1. Settings -> General & Media Native Parity (options-general.php, options-media.php)
	// -------------------------------------------------------------------------
	// Upload a 1x1 PNG Site Icon via multipart upload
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
	mpW := multipart.NewWriter(&mpBuf)
	_ = mpW.WriteField("_csrf", csrf)
	_ = mpW.WriteField("alt_text", "RawGo Crest Icon")
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", `form-data; name="file"; filename="site-icon.png"`)
	hdr.Set("Content-Type", "image/png")
	part, err := mpW.CreatePart(hdr)
	if err != nil {
		t.Fatalf("CreatePart: %v", err)
	}
	_, _ = part.Write(onePxPNG)
	_ = mpW.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/admin/media", &mpBuf)
	upReq.Header.Set("Content-Type", mpW.FormDataContentType())
	upRec := httptest.NewRecorder()
	panel.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/media expected 303, got %d body=%s", upRec.Code, upRec.Body.String())
	}
	upLoc, _ := url.Parse(upRec.Header().Get("Location"))
	iconMediaID := upLoc.Query().Get("item")
	if iconMediaID == "" {
		t.Fatalf("expected uploaded Site Icon media item ID in redirect %q", upRec.Header().Get("Location"))
	}

	for _, settingsPath := range []string{
		"/admin/settings",
		"/admin/settings?group=general",
		"/admin/options-general",
		"/admin/settings?group=media",
		"/admin/options-media",
	} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, settingsPath, nil))
		assertStrictCSPAndAccessibleHTML(t, settingsPath, rec)
	}

	// Save General Settings with Site Icon, Membership, French locale, America/New_York TZ, and WP PHP custom formats
	genForm := url.Values{
		"_csrf":               {csrf},
		"site_title":          {"RawGo Engineering Dispatch"},
		"tagline":             {"Zero-dependency systems journal"},
		"site_icon_media_id":  {iconMediaID},
		"site_url":            {"https://journal.rawgo.dev"},
		"home_url":            {"https://rawgo.dev"},
		"admin_email":         {"editors@rawgo.dev"},
		"users_can_register":  {"1"},
		"default_role":        {"author"},
		"site_language":       {"fr_FR"},
		"timezone":            {"America/New_York"},
		"date_format":         {"__custom__"},
		"date_format_custom":  {"F j, Y"},
		"time_format":         {"__custom__"},
		"time_format_custom":  {"g:i a"},
		"start_of_week":       {"0"},
	}
	genReq := httptest.NewRequest(http.MethodPost, "/admin/settings/general", strings.NewReader(genForm.Encode()))
	genReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	genRec := httptest.NewRecorder()
	panel.ServeHTTP(genRec, genReq)
	if genRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/settings/general expected 303, got %d body=%s", genRec.Code, genRec.Body.String())
	}

	gotGen := panel.GetGeneralSettings("")
	if gotGen.SiteTitle != "RawGo Engineering Dispatch" ||
		gotGen.SiteIconMediaID != iconMediaID ||
		!gotGen.UsersCanRegister ||
		gotGen.DefaultRole != "author" ||
		gotGen.SiteLanguage != "fr_FR" ||
		gotGen.Timezone != "America/New_York" ||
		gotGen.DateFormat != "F j, Y" ||
		gotGen.TimeFormat != "g:i a" ||
		gotGen.StartOfWeek != 0 {
		t.Fatalf("unexpected GeneralSettings round-trip: %+v", gotGen)
	}

	// Verify WP PHP format token translator produces exact expected output
	fixedUTC := time.Date(2026, time.November, 30, 22, 15, 0, 0, time.UTC)
	previews := admin.FormatGeneralDateTimePreviews(fixedUTC, gotGen)
	if previews.DatePreview != "November 30, 2026" || previews.TimePreview != "5:15 pm" {
		t.Fatalf("unexpected WP PHP date/time preview in America/New_York: date=%q time=%q", previews.DatePreview, previews.TimePreview)
	}

	// Verify PublicSiteHandler emits <html lang="fr-FR">, <link rel="icon">, and <link rel="apple-touch-icon">
	pubHandler := panel.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://journal.rawgo.dev"})
	pubRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(pubRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if pubRec.Code != http.StatusOK {
		t.Fatalf("PublicSiteHandler GET / status=%d", pubRec.Code)
	}
	pubHTML := pubRec.Body.String()
	for _, needle := range []string{
		`<html lang="fr-FR"`,
		`<link rel="icon" href="/admin/api/media/` + iconMediaID + `/blob">`,
		`<link rel="apple-touch-icon" href="/admin/api/media/` + iconMediaID + `/blob">`,
	} {
		if !strings.Contains(pubHTML, needle) {
			t.Fatalf("PublicSiteHandler missing %q in HTML:\n%s", needle, pubHTML)
		}
	}

	// Save Media Settings
	mediaForm := url.Values{
		"_csrf":                         {csrf},
		"thumbnail_size_w":              {"180"},
		"thumbnail_size_h":              {"180"},
		"thumbnail_crop":                {"1"},
		"medium_size_w":                 {"480"},
		"medium_size_h":                 {"360"},
		"large_size_w":                  {"1440"},
		"large_size_h":                  {"1080"},
		"uploads_use_yearmonth_folders": {"1"},
		"require_alt_text_warning":      {"1"},
	}
	mediaReq := httptest.NewRequest(http.MethodPost, "/admin/settings/media", strings.NewReader(mediaForm.Encode()))
	mediaReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mediaRec := httptest.NewRecorder()
	panel.ServeHTTP(mediaRec, mediaReq)
	if mediaRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/settings/media expected 303, got %d", mediaRec.Code)
	}
	gotMedia := panel.GetMediaLibrarySettings("")
	if gotMedia.ThumbnailWidth != 180 || gotMedia.MediumMaxHeight != 360 || gotMedia.LargeMaxHeight != 1080 || !gotMedia.ThumbnailCrop || !gotMedia.UploadsUseYearMonthFolder {
		t.Fatalf("unexpected MediaLibrarySettings round-trip: %+v", gotMedia)
	}

	// -------------------------------------------------------------------------
	// 2. Categories, Tags & Custom Taxonomies Inline Quick Edit (edit-tags.php)
	// -------------------------------------------------------------------------
	uncatTerm, err := panel.CreateTerm(ctx, adminPr, "category", "Uncategorized", "uncategorized", "", "Default fallback category")
	if err != nil {
		t.Fatalf("CreateTerm uncategorized: %v", err)
	}
	engCat, err := panel.CreateTerm(ctx, adminPr, "category", "Engineering", "engineering", "", "Core systems engineering")
	if err != nil {
		t.Fatalf("CreateTerm engineering: %v", err)
	}
	childCat, err := panel.CreateTerm(ctx, adminPr, "category", "Distributed Systems", "distributed-systems", engCat.ID, "Consensus and replication")
	if err != nil {
		t.Fatalf("CreateTerm child category: %v", err)
	}
	legacyCat, err := panel.CreateTerm(ctx, adminPr, "category", "Legacy Notes", "legacy-notes", "", "Temporary category")
	if err != nil {
		t.Fatalf("CreateTerm legacy category: %v", err)
	}
	goTag, err := panel.CreateTerm(ctx, adminPr, "tag", "GoLang", "golang", "", "")
	if err != nil {
		t.Fatalf("CreateTerm golang tag: %v", err)
	}
	perfTag, err := panel.CreateTerm(ctx, adminPr, "tag", "Performance", "performance", "", "")
	if err != nil {
		t.Fatalf("CreateTerm performance tag: %v", err)
	}

	// Default category cannot be deleted
	if err := panel.DeleteTerm(ctx, adminPr, uncatTerm.ID); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("expected ErrConflict deleting protected default category, got %v", err)
	}

	// Create a published post assigned ONLY to legacyCat + tags, plus a scheduled post
	orphanPost, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:   "Zero-Copy Network Buffers",
		Slug:    "zero-copy-buffers",
		Status:  admin.StatusPublished,
		TermIDs: []string{legacyCat.ID, goTag.ID, perfTag.ID},
		Blocks:  []admin.ContentBlock{{Type: "paragraph", Text: "Ring-buffer batching benchmarks."}},
	})
	if err != nil {
		t.Fatalf("SaveContent orphanPost: %v", err)
	}
	futureTime := time.Now().UTC().Add(48 * time.Hour)
	if _, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:     "Upcoming Runtime Release",
		Slug:      "upcoming-runtime-release",
		Status:    admin.StatusScheduled,
		PublishAt: &futureTime,
		TermIDs:   []string{engCat.ID, goTag.ID},
		Blocks:    []admin.ContentBlock{{Type: "paragraph", Text: "Scheduled announcement."}},
	}); err != nil {
		t.Fatalf("SaveContent scheduled post: %v", err)
	}

	// Deleting legacyCat automatically reassigns orphanPost to Uncategorized (preserving its tags!)
	if err := panel.DeleteTerm(ctx, adminPr, legacyCat.ID); err != nil {
		t.Fatalf("DeleteTerm legacyCat: %v", err)
	}
	reloadedPost, _, err := panel.GetContent("", "post", orphanPost.ID)
	if err != nil {
		t.Fatalf("GetContent orphanPost: %v", err)
	}
	if !slices.Contains(reloadedPost.TermIDs, uncatTerm.ID) || !slices.Contains(reloadedPost.TermIDs, goTag.ID) {
		t.Fatalf("expected deleted category post to inherit Uncategorized while keeping tags, got TermIDs=%v", reloadedPost.TermIDs)
	}

	// Inline Quick Edit on childCat via POST /admin/taxonomies/{id}/quick-edit preserves ParentID & Description
	qeForm := url.Values{
		"_csrf":    {csrf},
		"taxonomy": {"category"},
		"name":     {"Distributed Consensus"},
		"slug":     {"distributed-consensus"},
	}
	qeReq := httptest.NewRequest(http.MethodPost, "/admin/taxonomies/"+childCat.ID+"/quick-edit", strings.NewReader(qeForm.Encode()))
	qeReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	qeRec := httptest.NewRecorder()
	panel.ServeHTTP(qeRec, qeReq)
	if qeRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/taxonomies/{id}/quick-edit expected 303, got %d", qeRec.Code)
	}

	// Verify Categories screen (hierarchical indentation + Quick Edit row + Default badge) and Tags screen (Popular Tags cloud)
	catRec := httptest.NewRecorder()
	panel.ServeHTTP(catRec, httptest.NewRequest(http.MethodGet, "/admin/taxonomies?taxonomy=category", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/taxonomies?taxonomy=category", catRec)
	catHTML := catRec.Body.String()
	for _, needle := range []string{
		`&mdash; Distributed Consensus`,
		`&mdash; Default`,
		`class="inline-edit-row inline-edit-tax"`,
		`Quick&nbsp;Edit`,
	} {
		if !strings.Contains(catHTML, needle) {
			t.Fatalf("Categories screen missing %q", needle)
		}
	}

	tagRec := httptest.NewRecorder()
	panel.ServeHTTP(tagRec, httptest.NewRequest(http.MethodGet, "/admin/taxonomies?taxonomy=tag", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/taxonomies?taxonomy=tag", tagRec)
	tagHTML := tagRec.Body.String()
	for _, needle := range []string{
		`<div class="tagcloud"><h2>Popular Tags</h2>`,
		`class="wp-tag-cloud"`,
		`GoLang`,
		`Performance`,
	} {
		if !strings.Contains(tagHTML, needle) {
			t.Fatalf("Tags screen missing Popular Tags cloud element %q", needle)
		}
	}

	// -------------------------------------------------------------------------
	// 3. Dashboard Activity & At-a-Glance Live Moderation (index.php)
	// -------------------------------------------------------------------------
	// Enable Discourage Search Engines + submit a pending reader comment
	if _, err := panel.SaveReadingSettings(ctx, adminPr, admin.ReadingSettings{
		ShowOnFront:             "posts",
		PostsPerPage:            10,
		PostsPerRSS:             20,
		DiscourageSearchEngines: true,
	}); err != nil {
		t.Fatalf("SaveReadingSettings: %v", err)
	}
	if _, err := panel.SaveDiscussionSettings(ctx, adminPr, admin.DiscussionSettings{
		DefaultCommentStatus: "open",
		CommentModeration:    true,
		ThreadComments:       true,
		ThreadCommentsDepth:  5,
		CommentsPerPage:      50,
		ShowAvatars:          true,
		AvatarRating:         "G",
		AvatarDefault:        "mystery",
	}); err != nil {
		t.Fatalf("SaveDiscussionSettings: %v", err)
	}
	pendingCmt, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   orphanPost.ID,
		AuthorName:  "Linus Reviewer",
		AuthorEmail: "linus@example.org",
		AuthorIP:    "203.0.113.42",
		Body:        "Great breakdown of ring-buffer cache locality!",
	})
	if err != nil || pendingCmt.Status != "pending" {
		t.Fatalf("SubmitComment expected pending, got status=%q err=%v", pendingCmt.Status, err)
	}

	dashRec := httptest.NewRecorder()
	panel.ServeHTTP(dashRec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin", dashRec)
	dashHTML := dashRec.Body.String()
	for _, needle := range []string{
		`id="dashboard_right_now"`,
		`class="search-engines-info"`,
		`Search engines are discouraged`,
		`id="dashboard_activity"`,
		`id="future-posts"`,
		`Publishing Soon`,
		`Upcoming Runtime Release`,
		`id="published-posts"`,
		`Recently Published`,
		`Zero-Copy Network Buffers`,
		`id="latest-comments"`,
		`Linus Reviewer`,
		`Approve and Reply`,
		`/admin/comments?status=mine`,
	} {
		if !strings.Contains(dashHTML, needle) {
			t.Fatalf("Dashboard missing expected At-a-Glance / Activity element %q", needle)
		}
	}

	// Submit inline Reply right from Dashboard Activity (with return_to=/admin)
	dashReplyForm := url.Values{
		"_csrf":      {csrf},
		"content_id": {orphanPost.ID},
		"return_to":  {"/admin"},
		"body":       {"Thanks Linus — benchmark harness link added!"},
	}
	dashReplyReq := httptest.NewRequest(http.MethodPost, "/admin/comments/"+pendingCmt.ID+"/reply", strings.NewReader(dashReplyForm.Encode()))
	dashReplyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	dashReplyRec := httptest.NewRecorder()
	panel.ServeHTTP(dashReplyRec, dashReplyReq)
	if dashReplyRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/comments/{id}/reply from dashboard expected 303, got %d", dashReplyRec.Code)
	}
	replyRedirect := dashReplyRec.Header().Get("Location")
	if !strings.HasPrefix(replyRedirect, "/admin?") {
		t.Fatalf("expected dashboard reply redirect to stay on /admin?..., got %q", replyRedirect)
	}

	// Parent comment is now approved and threaded reply is published!
	approvedList := panel.ListApprovedCommentsForContent("", orphanPost.ID)
	if len(approvedList) != 2 {
		t.Fatalf("expected 2 approved comments (parent + inline dashboard reply), got %d", len(approvedList))
	}
}
