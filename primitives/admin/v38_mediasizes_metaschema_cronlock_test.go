package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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

func buildSyntheticPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x % 251), G: uint8(y % 251), B: 140, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestV38MediaSubsizesRESTMetaSchemasAndCronLeaseLock(t *testing.T) {
	ctx := context.Background()

	var currentPr *admin.Principal
	panel, err := admin.New(admin.Config{
		Prefix:      "/admin",
		BrandTitle:  "V38 Sovereign Publishing",
		SiteURL:     "https://v38.acme.test",
		CSRFSecret:  []byte("v38-secret-key-32-bytes-minimum!!"),
		DisableCSRF: true,
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if currentPr != nil {
				return currentPr, nil
			}
			return nil, admin.ErrUnauthenticated
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	superPr := &admin.Principal{
		ID:           "usr_v38_super",
		Name:         "Barbara Liskov",
		Email:        "liskov@acme.test",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}
	editorPr := &admin.Principal{
		ID:    "usr_v38_editor",
		Name:  "Desk Editor",
		Email: "editor@acme.test",
		Roles: []string{"editor"},
	}
	currentPr = superPr

	pubHandler := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://v38.acme.test",
	})

	doREST := func(as *admin.Principal, method, targetURL string, body any) *httptest.ResponseRecorder {
		prev := currentPr
		currentPr = as
		defer func() { currentPr = prev }()

		var rdr *bytes.Reader
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("json.Marshal: %v", mErr)
			}
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, targetURL, rdr)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		pubHandler.ServeHTTP(rec, req)
		return rec
	}

	// =========================================================================
	// Suite 1: Custom Image Sizes, Pure-Go Subsize Resizer, `/post-process`,
	// Responsive `srcset` / LCP `fetchpriority` & `wp media` CLI
	// =========================================================================

	if err := panel.RegisterImageSize("hero-card", 640, 360, true); err != nil {
		t.Fatalf("RegisterImageSize: %v", err)
	}

	var cliOut, cliErr bytes.Buffer
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "media", "image-size", "--format=json"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp media image-size failed (%d): %s", code, cliErr.String())
	}
	if !strings.Contains(cliOut.String(), `"hero-card"`) {
		t.Fatalf("expected hero-card in wp media image-size output: %s", cliOut.String())
	}

	// Import a 1200x800 PNG via `wp media import data:image/png;base64,... --porcelain`
	png1200 := buildSyntheticPNG(t, 1200, 800)
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png1200)
	cliOut.Reset()
	cliErr.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "media", "import", dataURI, "--file_name=hero-architecture.png", "--title=Hero Architecture", "--alt=Architecture Diagram", "--porcelain"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp media import failed (%d): %s", code, cliErr.String())
	}
	mediaID := strings.TrimSpace(cliOut.String())
	if mediaID == "" {
		t.Fatalf("expected non-empty mediaID from wp media import --porcelain")
	}

	// POST `/wp-json/wp/v2/media/{id}/post-process` returns `media_details.sizes`
	ppRec := doREST(superPr, http.MethodPost, "https://v38.acme.test/wp-json/wp/v2/media/"+mediaID+"/post-process", map[string]any{})
	if ppRec.Code != http.StatusOK {
		t.Fatalf("POST /wp/v2/media/%s/post-process = %d: %s", mediaID, ppRec.Code, ppRec.Body.String())
	}
	var mediaJSON map[string]any
	if err := json.Unmarshal(ppRec.Body.Bytes(), &mediaJSON); err != nil {
		t.Fatalf("decode media JSON: %v", err)
	}
	mdDetails, _ := mediaJSON["media_details"].(map[string]any)
	sizesMap, _ := mdDetails["sizes"].(map[string]any)
	for _, wantSize := range []string{"thumbnail", "medium", "medium_large", "large", "hero-card", "full"} {
		if sizesMap[wantSize] == nil {
			t.Fatalf("expected media_details.sizes[%q] present, got sizes=%v", wantSize, sizesMap)
		}
	}

	// Fetch `/admin/api/media/{id}/blob?size=hero-card` -> verify actual decoded PNG is 640x360!
	currentPr = superPr
	blobRec := httptest.NewRecorder()
	panel.ServeHTTP(blobRec, httptest.NewRequest(http.MethodGet, "/admin/api/media/"+mediaID+"/blob?size=hero-card", nil))
	if blobRec.Code != http.StatusOK {
		t.Fatalf("GET /admin/api/media/%s/blob?size=hero-card = %d", mediaID, blobRec.Code)
	}
	cfg640, _, err := image.DecodeConfig(bytes.NewReader(blobRec.Body.Bytes()))
	if err != nil || cfg640.Width != 640 || cfg640.Height != 360 {
		t.Fatalf("expected resized 640x360 PNG from /blob?size=hero-card, got %dx%d (err=%v)", cfg640.Width, cfg640.Height, err)
	}

	// Publish a post with hero image + below-the-fold image and verify `srcset`, `fetchpriority="high"`, and `loading="lazy"` rules
	sourceURL, _ := mediaJSON["source_url"].(string)
	imgPost, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Responsive LCP Showcase",
		Slug:   "responsive-lcp-showcase",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{ID: "hero_img", Type: "image", URL: sourceURL, Alt: "Lead Hero"},
			{ID: "p_mid", Type: "paragraph", Text: "Supporting prose."},
			{ID: "footer_img", Type: "image", URL: "/static/diagram-secondary.png", Alt: "Secondary Diagram"},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(imgPost): %v", err)
	}
	_ = imgPost

	postPageRec := doREST(nil, http.MethodGet, "https://v38.acme.test/posts/responsive-lcp-showcase", nil)
	postHTML := postPageRec.Body.String()
	if postPageRec.Code != http.StatusOK || !strings.Contains(postHTML, `srcset="`) || !strings.Contains(postHTML, `fetchpriority="high"`) {
		t.Fatalf("expected responsive srcset + fetchpriority=high on hero image (%d): %s", postPageRec.Code, postHTML)
	}
	if strings.Contains(postHTML, `fetchpriority="high" loading="lazy"`) || strings.Contains(postHTML, `loading="lazy" fetchpriority="high"`) {
		t.Fatalf("LCP hero image must never combine fetchpriority=high with loading=lazy: %s", postHTML)
	}
	if !strings.Contains(postHTML, `src="/static/diagram-secondary.png" alt="Secondary Diagram" loading="lazy"`) {
		t.Fatalf("expected secondary below-the-fold image to use loading=lazy without fetchpriority=low: %s", postHTML)
	}

	// =========================================================================
	// Suite 2: `register_meta` REST JSON Schema Validation, Protected `_meta`
	// Capability Guard, Bidirectional `core/post-meta` & `/admin/post-meta-registry`
	// =========================================================================

	minOne := 1.0
	max120 := 120.0
	if err := panel.RegisterMeta(admin.RegisteredMetaSpec{
		ObjectType:    "post",
		ObjectSubtype: "post",
		MetaKey:       "reading_difficulty",
		Type:          "string",
		Default:       "intermediate",
		ShowInREST:    true,
		Schema:        admin.MetaValueSchema{Enum: []string{"beginner", "intermediate", "advanced"}},
	}); err != nil {
		t.Fatalf("RegisterMeta(reading_difficulty): %v", err)
	}
	if err := panel.RegisterMeta(admin.RegisteredMetaSpec{
		ObjectType:    "post",
		ObjectSubtype: "post",
		MetaKey:       "estimated_minutes",
		Type:          "integer",
		Default:       5,
		ShowInREST:    true,
		Schema:        admin.MetaValueSchema{Minimum: &minOne, Maximum: &max120},
	}); err != nil {
		t.Fatalf("RegisterMeta(estimated_minutes): %v", err)
	}
	if err := panel.RegisterMeta(admin.RegisteredMetaSpec{
		ObjectType:     "post",
		MetaKey:        "_embargo_code",
		Type:           "string",
		ShowInREST:     true,
		AuthCapability: "manage_options",
	}); err != nil {
		t.Fatalf("RegisterMeta(_embargo_code): %v", err)
	}
	if err := panel.RegisterMeta(admin.RegisteredMetaSpec{
		ObjectType:    "term",
		ObjectSubtype: "category",
		MetaKey:       "term_accent",
		Type:          "string",
		Default:       "#2271b1",
		ShowInREST:    true,
		Schema:        admin.MetaValueSchema{Pattern: "^#[0-9a-fA-F]{6}$"},
	}); err != nil {
		t.Fatalf("RegisterMeta(term_accent): %v", err)
	}

	// Invalid enum -> `400 rest_invalid_param`
	badEnumRec := doREST(superPr, http.MethodPost, "https://v38.acme.test/wp-json/wp/v2/posts", map[string]any{
		"title": "Bad Enum Post",
		"meta":  map[string]any{"reading_difficulty": "expert-only"},
	})
	if badEnumRec.Code != http.StatusBadRequest || !strings.Contains(badEnumRec.Body.String(), "rest_invalid_param") {
		t.Fatalf("expected 400 rest_invalid_param on invalid meta enum, got %d: %s", badEnumRec.Code, badEnumRec.Body.String())
	}

	// Out-of-range integer -> `400 rest_invalid_param`
	badRangeRec := doREST(superPr, http.MethodPost, "https://v38.acme.test/wp-json/wp/v2/posts", map[string]any{
		"title": "Bad Range Post",
		"meta":  map[string]any{"estimated_minutes": 500},
	})
	if badRangeRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on out-of-range integer meta, got %d: %s", badRangeRec.Code, badRangeRec.Body.String())
	}

	// Editor without `manage_options` writing protected `_embargo_code` -> `403 rest_cannot_update`
	forbidMetaRec := doREST(editorPr, http.MethodPost, "https://v38.acme.test/wp-json/wp/v2/posts", map[string]any{
		"title": "Editor Protected Meta Attempt",
		"meta":  map[string]any{"_embargo_code": "TOP-SECRET"},
	})
	if forbidMetaRec.Code != http.StatusForbidden || !strings.Contains(forbidMetaRec.Body.String(), "rest_cannot_update") {
		t.Fatalf("expected 403 rest_cannot_update when Editor writes _embargo_code, got %d: %s", forbidMetaRec.Code, forbidMetaRec.Body.String())
	}

	// Valid meta + `core/post-meta` Block Binding round-trip!
	validMetaRec := doREST(superPr, http.MethodPost, "https://v38.acme.test/wp-json/wp/v2/posts", map[string]any{
		"title":  "Bound Meta Article",
		"slug":   "bound-meta-article",
		"status": "publish",
		"blocks": []map[string]any{
			{"id": "b_diff", "type": "paragraph", "text": "placeholder", "attrs": map[string]string{"bind:text": "post-meta:reading_difficulty"}},
		},
		"meta": map[string]any{
			"reading_difficulty": "advanced",
			"estimated_minutes":  15,
			"_embargo_code":      "EMB-77",
		},
	})
	if validMetaRec.Code != http.StatusCreated {
		t.Fatalf("POST valid meta post = %d: %s", validMetaRec.Code, validMetaRec.Body.String())
	}
	var createdPostJSON map[string]any
	_ = json.Unmarshal(validMetaRec.Body.Bytes(), &createdPostJSON)
	boundPostID := createdPostJSON["id"].(string)
	metaOut, _ := createdPostJSON["meta"].(map[string]any)
	if metaOut["reading_difficulty"] != "advanced" || metaOut["_embargo_code"] != "EMB-77" {
		t.Fatalf("unexpected REST meta projection: %+v", metaOut)
	}

	// Verify public HTML renders `"advanced"`, then PATCH `meta.reading_difficulty = "beginner"` via REST and verify live update!
	boundHTML1 := doREST(nil, http.MethodGet, "https://v38.acme.test/posts/bound-meta-article", nil)
	if !strings.Contains(boundHTML1.Body.String(), "<p>advanced</p>") {
		t.Fatalf("expected core/post-meta binding to render <p>advanced</p>, got: %s", boundHTML1.Body.String())
	}
	patchMetaRec := doREST(editorPr, http.MethodPatch, "https://v38.acme.test/wp-json/wp/v2/posts/"+boundPostID, map[string]any{
		"meta": map[string]any{"reading_difficulty": "beginner"},
	})
	if patchMetaRec.Code != http.StatusOK {
		t.Fatalf("PATCH meta by editor = %d: %s", patchMetaRec.Code, patchMetaRec.Body.String())
	}
	boundHTML2 := doREST(nil, http.MethodGet, "https://v38.acme.test/posts/bound-meta-article", nil)
	if !strings.Contains(boundHTML2.Body.String(), "<p>beginner</p>") {
		t.Fatalf("expected updated core/post-meta binding to render <p>beginner</p>, got: %s", boundHTML2.Body.String())
	}

	// Category term meta regex validation
	badCatMeta := doREST(superPr, http.MethodPost, "https://v38.acme.test/wp-json/wp/v2/categories", map[string]any{
		"name": "Architecture",
		"meta": map[string]any{"term_accent": "not-hex"},
	})
	if badCatMeta.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid category term_accent pattern, got %d: %s", badCatMeta.Code, badCatMeta.Body.String())
	}
	goodCatMeta := doREST(superPr, http.MethodPost, "https://v38.acme.test/wp-json/wp/v2/categories", map[string]any{
		"name": "Architecture",
		"meta": map[string]any{"term_accent": "#0f766e"},
	})
	if goodCatMeta.Code != http.StatusCreated || !strings.Contains(goodCatMeta.Body.String(), `"#0f766e"`) {
		t.Fatalf("expected 201 with term_accent=#0f766e, got %d: %s", goodCatMeta.Code, goodCatMeta.Body.String())
	}
	var createdCat struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(goodCatMeta.Body.Bytes(), &createdCat)
	updatedCatMeta := doREST(superPr, http.MethodPatch, "https://v38.acme.test/wp-json/wp/v2/categories/"+createdCat.ID, map[string]any{
		"meta": map[string]any{"term_accent": "#7c3aed"},
	})
	if updatedCatMeta.Code != http.StatusOK || !strings.Contains(updatedCatMeta.Body.String(), `"#7c3aed"`) {
		t.Fatalf("expected 200 with updated term_accent=#7c3aed, got %d: %s", updatedCatMeta.Code, updatedCatMeta.Body.String())
	}

	// Strict-CSP UI screen `/admin/post-meta-registry`
	currentPr = superPr
	metaUIRec := httptest.NewRecorder()
	panel.ServeHTTP(metaUIRec, httptest.NewRequest(http.MethodGet, "/admin/post-meta-registry", nil))
	if metaUIRec.Code != http.StatusOK || !strings.Contains(metaUIRec.Body.String(), "<search class=\"rg-v38-search-bar\">") || strings.Contains(metaUIRec.Body.String(), `style="`) {
		t.Fatalf("GET /admin/post-meta-registry failed or violated CSP (%d)", metaUIRec.Code)
	}
	regForm := url.Values{
		"_intent":       {"register_rest_meta"},
		"meta_key":      {"sponsor_badge"},
		"object_type":   {"post"},
		"type":          {"string"},
		"enum_values":   {"none,partner,gold"},
		"default_value": {"none"},
		"show_in_rest":  {"true"},
	}
	regPostRec := httptest.NewRecorder()
	regPostReq := httptest.NewRequest(http.MethodPost, "/admin/post-meta-registry", strings.NewReader(regForm.Encode()))
	regPostReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	panel.ServeHTTP(regPostRec, regPostReq)
	if regPostRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/post-meta-registry expected 303, got %d", regPostRec.Code)
	}

	// =========================================================================
	// Suite 3: `WP-Cron` Lease Locking (`doing_wp_cron`), Custom Schedules,
	// Missed-Schedule Catch-Up Publisher, `/wp-json/wp/v2/cron` & `wp cron` CLI
	// =========================================================================

	if err := panel.RegisterCronSchedule("ten_minutes", "Every 10 Minutes", 10*time.Minute); err != nil {
		t.Fatalf("RegisterCronSchedule: %v", err)
	}
	var hookRuns atomic.Int32
	panel.RegisterCronHook("acme_sync_search_index", "Syncs search index incrementally", func(ctx context.Context, tenantID string, args map[string]any) (string, error) {
		hookRuns.Add(1)
		return "search index synced", nil
	})

	cliOut.Reset()
	cliErr.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "cron", "schedule", "list", "--format=json"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp cron schedule list failed (%d): %s", code, cliErr.String())
	}
	if !strings.Contains(cliOut.String(), `"ten_minutes"`) {
		t.Fatalf("expected ten_minutes in wp cron schedule list: %s", cliOut.String())
	}

	cliOut.Reset()
	cliErr.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "cron", "event", "schedule", "acme_sync_search_index", "now", "once"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp cron event schedule failed (%d): %s", code, cliErr.String())
	}

	// Hold `doing_wp_cron` lease -> concurrent REST `POST /wp/v2/cron` returns `409 rest_cron_locked` and `RunDueCronWithLease` returns `ErrCronLocked`!
	leaseTok, acquired := panel.AcquireCronLease("", "external-worker", 30*time.Second)
	if !acquired || leaseTok == "" {
		t.Fatalf("expected AcquireCronLease to succeed")
	}
	if _, err := panel.RunDueCronWithLease(ctx, "", "second-worker", time.Now().UTC()); !errors.Is(err, admin.ErrCronLocked) {
		t.Fatalf("expected ErrCronLocked while lease held, got %v", err)
	}
	lockedCronREST := doREST(superPr, http.MethodPost, "https://v38.acme.test/wp-json/wp/v2/cron", nil)
	if lockedCronREST.Code != http.StatusConflict || !strings.Contains(lockedCronREST.Body.String(), "rest_cron_locked") {
		t.Fatalf("expected 409 rest_cron_locked on POST /wp/v2/cron while locked, got %d: %s", lockedCronREST.Code, lockedCronREST.Body.String())
	}
	if hookRuns.Load() != 0 {
		t.Fatalf("expected 0 hook runs while lease locked, got %d", hookRuns.Load())
	}

	// Release lease -> `POST /wp/v2/cron` executes due hook once!
	if !panel.ReleaseCronLease("", leaseTok) {
		t.Fatalf("expected ReleaseCronLease to return true")
	}
	runCronREST := doREST(superPr, http.MethodPost, "https://v38.acme.test/wp-json/wp/v2/cron", nil)
	if runCronREST.Code != http.StatusOK || hookRuns.Load() != 1 {
		t.Fatalf("expected POST /wp/v2/cron 200 OK & hookRuns=1, got code=%d runs=%d body=%s", runCronREST.Code, hookRuns.Load(), runCronREST.Body.String())
	}

	// Missed-Schedule Post Catch-Up Publisher: schedule post 2 minutes in the past, then visit public URL directly!
	missedDraft, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Missed Schedule Dispatch",
		Slug:   "missed-schedule-dispatch",
		Status: admin.StatusDraft,
		Blocks: []admin.ContentBlock{{ID: "ms1", Type: "paragraph", Text: "Recovered automatically on public request!"}},
	})
	if err != nil {
		t.Fatalf("SaveContent(missedDraft): %v", err)
	}
	pastAt := time.Now().UTC().Add(-2 * time.Minute)
	if _, err := panel.TransitionContent(ctx, superPr, "post", missedDraft.ID, admin.StatusScheduled, &pastAt); err != nil {
		t.Fatalf("TransitionContent(StatusScheduled): %v", err)
	}

	missedPubRec := doREST(nil, http.MethodGet, "https://v38.acme.test/posts/missed-schedule-dispatch", nil)
	if missedPubRec.Code != http.StatusOK || !strings.Contains(missedPubRec.Body.String(), "Recovered automatically on public request!") {
		t.Fatalf("expected missed-schedule post auto-published on public request (%d): %s", missedPubRec.Code, missedPubRec.Body.String())
	}
}
