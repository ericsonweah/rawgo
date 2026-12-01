package admin_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func encodeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 34, G: 113, B: 177, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestV25WPCronPermalinksOldSlugRedirectsMediaTrashAndAttachmentPages(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v25_super",
		Name:         "Donald Knuth",
		Email:        "knuth@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "RawGo Literate Web",
		SiteURL:    "https://cron.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v25-cron-permalinks-media-secret"),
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

	csrf := panel.IssueCSRFToken(superPr)
	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://cron.rawgo.dev",
	})

	// =========================================================================
	// 1. WP-Cron Scheduled Events Manager & Background Hook Inspector (`/admin/tools/cron`)
	// =========================================================================
	if err := panel.RegisterCronSchedule("ten_minutes", "Every 10 Minutes", 10*time.Minute); err != nil {
		t.Fatalf("RegisterCronSchedule: %v", err)
	}
	var hookCalls atomic.Int32
	var lastBatchArg int
	panel.RegisterCronHook("app_rebuild_search_index", "Rebuilds inverted full-text search index.", func(ctx context.Context, tenantID string, args map[string]any) (string, error) {
		hookCalls.Add(1)
		if b, ok := args["batch"].(float64); ok {
			lastBatchArg = int(b)
		}
		return "Indexed 42 documents", nil
	})

	cronGetRec := httptest.NewRecorder()
	panel.ServeHTTP(cronGetRec, httptest.NewRequest(http.MethodGet, "/admin/tools/cron", nil))
	assertStrictCSPAndAccessibleHTML(t, "GET /admin/tools/cron", cronGetRec)
	for _, needle := range []string{
		`WP-Cron Scheduled Events`,
		`wp_scheduled_publish`,
		`wp_scheduled_trash_delete`,
		`id="rg-add-cron-form"`,
		`ten_minutes`,
	} {
		if !strings.Contains(cronGetRec.Body.String(), needle) {
			t.Fatalf("GET /admin/tools/cron missing %q", needle)
		}
	}

	// Schedule custom recurring cron event via `POST /admin/tools/cron`
	schedForm := url.Values{
		"_csrf":       {csrf},
		"_intent":     {"schedule"},
		"hook":        {"app_rebuild_search_index"},
		"schedule":    {"ten_minutes"},
		"next_run_at": {time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)},
		"args_json":   {`{"batch": 250}`},
	}
	schedReq := httptest.NewRequest(http.MethodPost, "/admin/tools/cron", strings.NewReader(schedForm.Encode()))
	schedReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	schedRec := httptest.NewRecorder()
	panel.ServeHTTP(schedRec, schedReq)
	if schedRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/tools/cron (schedule) expected 303, got %d", schedRec.Code)
	}

	var customEventID string
	for _, ev := range panel.ListCronEvents("", "all") {
		if ev.Hook == "app_rebuild_search_index" {
			customEventID = ev.ID
		}
	}
	if customEventID == "" {
		t.Fatalf("expected custom cron event app_rebuild_search_index in ListCronEvents")
	}

	// Trigger `Run Now` (`_intent=run_now`) -> invokes Go handler with parsed JSON args!
	runForm := url.Values{
		"_csrf":    {csrf},
		"_intent":  {"run_now"},
		"event_id": {customEventID},
	}
	runReq := httptest.NewRequest(http.MethodPost, "/admin/tools/cron", strings.NewReader(runForm.Encode()))
	runReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	runRec := httptest.NewRecorder()
	panel.ServeHTTP(runRec, runReq)
	if runRec.Code != http.StatusSeeOther || hookCalls.Load() != 1 || lastBatchArg != 250 {
		t.Fatalf("expected Run Now to invoke hook once with batch=250, got code=%d calls=%d batch=%d", runRec.Code, hookCalls.Load(), lastBatchArg)
	}

	// Pause & Resume via `POST /admin/tools/cron`
	for _, intent := range []string{"pause", "resume"} {
		f := url.Values{"_csrf": {csrf}, "_intent": {intent}, "event_id": {customEventID}}
		rq := httptest.NewRequest(http.MethodPost, "/admin/tools/cron", strings.NewReader(f.Encode()))
		rq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rc := httptest.NewRecorder()
		panel.ServeHTTP(rc, rq)
		if rc.Code != http.StatusSeeOther {
			t.Fatalf("POST /admin/tools/cron (%s) failed: %d", intent, rc.Code)
		}
	}

	// Verify `StartScheduler` startup catch-up runs overdue one-off cron events cleanly and stops on ctx cancel!
	var bootHookRan atomic.Bool
	panel.RegisterCronHook("app_boot_catchup", "Boot catch-up job", func(ctx context.Context, tenantID string, args map[string]any) (string, error) {
		bootHookRan.Store(true)
		return "Caught up", nil
	})
	if _, err := panel.ScheduleCronEvent(ctx, superPr, "app_boot_catchup", "once", time.Now().UTC().Add(-1*time.Minute), nil); err != nil {
		t.Fatalf("ScheduleCronEvent app_boot_catchup: %v", err)
	}
	schedCtx, cancelSched := context.WithCancel(ctx)
	doneCh := panel.StartScheduler(schedCtx, 50*time.Millisecond)
	cancelSched()
	<-doneCh
	if !bootHookRan.Load() {
		t.Fatalf("expected StartScheduler startup catch-up to execute overdue app_boot_catchup cron event")
	}

	// =========================================================================
	// 2. Permalinks Rewrite Dispatcher & Canonical `301` Old-Slug (`_wp_old_slugs`) Redirects
	// =========================================================================
	compCat, err := panel.CreateTerm(ctx, superPr, "category", "Compilers", "compilers", "", "Compiler passes")
	if err != nil {
		t.Fatalf("CreateTerm compilers: %v", err)
	}
	llvmTag, err := panel.CreateTerm(ctx, superPr, "tag", "LLVM", "llvm", "", "IR & codegen")
	if err != nil {
		t.Fatalf("CreateTerm llvm: %v", err)
	}

	// Upload a 1200x800 hero PNG so we can also test Attachment Pages + Regenerate Thumbnails in Section 3!
	heroPNG := encodeTestPNG(t, 1200, 800)
	heroMedia, err := panel.MediaStore().Put(ctx, "", "literate-graph.png", "Dominance tree diagram", "Figure 1: Dominance Tree", superPr.ID, heroPNG)
	if err != nil {
		t.Fatalf("MediaStore.Put heroPNG: %v", err)
	}

	pubTimestamp := time.Date(2026, 5, 14, 15, 30, 0, 0, time.UTC)
	post, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:           "SSA Pass Design",
		Slug:            "ssa-pass-design",
		Status:          admin.StatusPublished,
		PublishAt:       &pubTimestamp,
		TermIDs:         []string{compCat.ID, llvmTag.ID},
		FeaturedMediaID: heroMedia.ID,
		Blocks:          []admin.ContentBlock{{Type: "paragraph", Text: "Dominance frontiers in linear time."}},
	})
	if err != nil {
		t.Fatalf("SaveContent ssa-pass-design: %v", err)
	}

	// Verify Month and name (`/%year%/%monthnum%/%postname%/`), Day and name, Numeric (`/archives/%post_id%`), and Custom (`/%category%/%postname%/`)!
	for _, tc := range []struct {
		mode       string
		custom     string
		catBase    string
		tagBase    string
		expectPath string
	}{
		{"month_and_name", "", "category", "tag", "/2026/05/ssa-pass-design"},
		{"day_and_name", "", "category", "tag", "/2026/05/14/ssa-pass-design"},
		{"numeric", "", "category", "tag", "/archives/" + post.ID},
		{"custom", "/%category%/%postname%/", "topics", "keywords", "/compilers/ssa-pass-design"},
	} {
		if _, err := panel.SavePermalinkSettings(ctx, superPr, tc.mode, tc.custom, tc.catBase, tc.tagBase); err != nil {
			t.Fatalf("SavePermalinkSettings(%s): %v", tc.mode, err)
		}
		gotPerm := panel.ContentPermalinkURL("https://cron.rawgo.dev", "", post)
		if gotPerm != "https://cron.rawgo.dev"+tc.expectPath {
			t.Fatalf("mode %s: expected permalink %q, got %q", tc.mode, "https://cron.rawgo.dev"+tc.expectPath, gotPerm)
		}
		req := httptest.NewRequest(http.MethodGet, tc.expectPath, nil)
		req.Header.Set("X-Anon", "1")
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		assertPublicStrictCSP(t, "GET "+tc.expectPath, rec)
		if !strings.Contains(rec.Body.String(), "SSA Pass Design") {
			t.Fatalf("GET %s missing post title", tc.expectPath)
		}
	}

	// Verify Custom `CategoryBase` (`/topics/compilers`) and `TagBase` (`/keywords/llvm`) archives!
	for _, taxPath := range []string{"/topics/compilers", "/keywords/llvm"} {
		req := httptest.NewRequest(http.MethodGet, taxPath, nil)
		req.Header.Set("X-Anon", "1")
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		assertPublicStrictCSP(t, "GET "+taxPath, rec)
		if !strings.Contains(rec.Body.String(), "SSA Pass Design") {
			t.Fatalf("custom taxonomy base archive %s missing post", taxPath)
		}
	}

	// Rename published post slug (`ssa-pass-design` -> `modern-ssa-pass-design`) -> old URLs redirect with 301!
	renamed, err := panel.SaveContent(ctx, superPr, "post", post.ID, admin.ContentInput{
		Title:           "Modern SSA Pass Design",
		Slug:            "modern-ssa-pass-design",
		Status:          admin.StatusPublished,
		PublishAt:       &pubTimestamp,
		TermIDs:         []string{compCat.ID, llvmTag.ID},
		FeaturedMediaID: heroMedia.ID,
		Blocks:          []admin.ContentBlock{{Type: "paragraph", Text: "Dominance frontiers in linear time."}},
		ForceOverwrite:  true,
	})
	if err != nil {
		t.Fatalf("SaveContent rename slug: %v", err)
	}
	_ = renamed

	for _, legacyPath := range []string{
		"/posts/ssa-pass-design",
		"/2026/05/ssa-pass-design",
		"/compilers/ssa-pass-design",
	} {
		req := httptest.NewRequest(http.MethodGet, legacyPath, nil)
		req.Header.Set("X-Anon", "1")
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/compilers/modern-ssa-pass-design" {
			t.Fatalf("expected 301 redirect from %s to /compilers/modern-ssa-pass-design, got %d Location=%q",
				legacyPath, rec.Code, rec.Header().Get("Location"))
		}
	}

	// =========================================================================
	// 3. Media Trash (`MEDIA_TRASH`), Attachment Pages (`attachment.php`) & Regenerate Thumbnails
	// =========================================================================
	regenForm := url.Values{"_csrf": {csrf}, "return_mode": {"grid"}}
	regenReq := httptest.NewRequest(http.MethodPost, "/admin/media/regenerate-thumbnails", strings.NewReader(regenForm.Encode()))
	regenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	regenRec := httptest.NewRecorder()
	panel.ServeHTTP(regenRec, regenReq)
	if regenRec.Code != http.StatusSeeOther || !strings.Contains(regenRec.Header().Get("Location"), "Regenerated+thumbnails") {
		t.Fatalf("POST /admin/media/regenerate-thumbnails failed: %d %q", regenRec.Code, regenRec.Header().Get("Location"))
	}

	sizes := panel.GetMediaIntermediateSizes("", heroMedia)
	if len(sizes) < 3 {
		t.Fatalf("expected >= 3 intermediate sizes for 1200x800 PNG (thumbnail, medium, medium_large, large), got %+v", sizes)
	}

	// Verify Public Single Attachment Page (`GET /attachment/literate-graph` & `GET /?attachment_id={id}`)
	for _, attURL := range []string{"/attachment/literate-graph", "/?attachment_id=" + heroMedia.ID} {
		req := httptest.NewRequest(http.MethodGet, attURL, nil)
		req.Header.Set("X-Anon", "1")
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		assertPublicStrictCSP(t, "GET "+attURL, rec)
		attHTML := rec.Body.String()
		for _, needle := range []string{
			`class="wp-attachment-hero-img"`,
			`fetchpriority="high"`,
			`1200 &times; 800 px`,
			`<figcaption class="wp-caption-text">Figure 1: Dominance Tree</figcaption>`,
			`Modern SSA Pass Design`,
		} {
			if !strings.Contains(attHTML, needle) {
				t.Fatalf("GET %s attachment.php output missing %q:\n%s", attURL, needle, attHTML)
			}
		}
		if strings.Contains(attHTML, `class="wp-attachment-hero-img"`+` loading="lazy"`) {
			t.Fatalf("LCP attachment hero image must not combine fetchpriority=high with loading=lazy")
		}
	}

	// Move `heroMedia` to Media Trash (`POST /admin/media/{id}/trash`) -> hidden from active list & 404 on `/attachment/literate-graph`!
	trashForm := url.Values{"_csrf": {csrf}, "return_mode": {"grid"}}
	trashReq := httptest.NewRequest(http.MethodPost, "/admin/media/"+heroMedia.ID+"/trash", strings.NewReader(trashForm.Encode()))
	trashReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	trashRec := httptest.NewRecorder()
	panel.ServeHTTP(trashRec, trashReq)
	if trashRec.Code != http.StatusSeeOther || !panel.IsMediaTrashed("", heroMedia.ID) {
		t.Fatalf("expected attachment to be in Media Trash after POST /admin/media/%s/trash", heroMedia.ID)
	}

	trashedPubReq := httptest.NewRequest(http.MethodGet, "/attachment/literate-graph", nil)
	trashedPubReq.Header.Set("X-Anon", "1")
	trashedPubRec := httptest.NewRecorder()
	pubSite.ServeHTTP(trashedPubRec, trashedPubReq)
	if trashedPubRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on trashed attachment page, got %d", trashedPubRec.Code)
	}

	mediaTrashScreen := httptest.NewRecorder()
	panel.ServeHTTP(mediaTrashScreen, httptest.NewRequest(http.MethodGet, "/admin/media?mime=trash", nil))
	assertStrictCSPAndAccessibleHTML(t, "GET /admin/media?mime=trash", mediaTrashScreen)
	if !strings.Contains(mediaTrashScreen.Body.String(), "literate-graph.png") || !strings.Contains(mediaTrashScreen.Body.String(), "Empty Trash") {
		t.Fatalf("GET /admin/media?mime=trash missing trashed attachment or Empty Trash button")
	}

	// Restore `heroMedia` from Media Trash (`POST /admin/media/{id}/restore`) -> public attachment page returns 200 OK again!
	restoreReq := httptest.NewRequest(http.MethodPost, "/admin/media/"+heroMedia.ID+"/restore", strings.NewReader(trashForm.Encode()))
	restoreReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	restoreRec := httptest.NewRecorder()
	panel.ServeHTTP(restoreRec, restoreReq)
	if restoreRec.Code != http.StatusSeeOther || panel.IsMediaTrashed("", heroMedia.ID) {
		t.Fatalf("expected attachment to be restored from Media Trash")
	}

	// Trash a disposable second attachment and verify `POST /admin/media/empty-trash` permanently purges it!
	tempMedia, err := panel.MediaStore().Put(ctx, "", "scratch-thumb.png", "temp", "", superPr.ID, encodeTestPNG(t, 64, 64))
	if err != nil {
		t.Fatalf("Put scratch-thumb.png: %v", err)
	}
	if _, err := panel.TrashMedia(ctx, superPr, tempMedia.ID); err != nil {
		t.Fatalf("TrashMedia scratch-thumb: %v", err)
	}
	emptyReq := httptest.NewRequest(http.MethodPost, "/admin/media/empty-trash", strings.NewReader(trashForm.Encode()))
	emptyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	emptyRec := httptest.NewRecorder()
	panel.ServeHTTP(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusSeeOther || panel.CountTrashedMedia(ctx, "") != 0 {
		t.Fatalf("expected Empty Trash to purge trashed attachments, remaining=%d", panel.CountTrashedMedia(ctx, ""))
	}
}
