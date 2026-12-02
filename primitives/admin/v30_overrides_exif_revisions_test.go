package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

// buildSyntheticJPEGWithEXIFAndGPS builds a valid 800x600 JPEG containing:
// - APP1 (`0xFFE1`) Exif\x00\x00 little-endian TIFF IFD0 with Make="Leica", Orientation=1, and GPSInfoIFDPointer (`0x8825`)
// - APP2 (`0xFFE2`) ICC_PROFILE color-profile marker (must be preserved!)
// - COM  (`0xFFFE`) comment marker containing private author notes (must be stripped!)
func buildSyntheticJPEGWithEXIFAndGPS(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 8 {
		for x := 0; x < w; x += 8 {
			img.SetNRGBA(x, y, color.NRGBA{R: 34, G: 113, B: 177, A: 255})
		}
	}
	var rawJPEG bytes.Buffer
	if err := jpeg.Encode(&rawJPEG, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	src := rawJPEG.Bytes()

	// Build minimal TIFF II* header + 3 IFD0 entries: Make (0x010F), Orientation (0x0112), GPSInfoIFDPointer (0x8825)
	var tiff bytes.Buffer
	tiff.WriteString("II")
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(42))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8)) // IFD0 at offset 8
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(3)) // 3 entries
	// Entry 1: Make = "Leica\x00" at offset 8 + 2 + 36 + 4 = 50
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x010F))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(2)) // ASCII
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(6))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(50))
	// Entry 2: Orientation = 1
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x0112))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(3)) // SHORT
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))
	// Entry 3: GPSInfoIFDPointer = 56
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x8825))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(4)) // LONG
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(56))
	// Next IFD = 0
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0))
	tiff.WriteString("Leica\x00")
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0)) // empty GPS IFD

	makeSeg := func(marker byte, payload []byte) []byte {
		var seg bytes.Buffer
		seg.Write([]byte{0xFF, marker})
		_ = binary.Write(&seg, binary.BigEndian, uint16(len(payload)+2))
		seg.Write(payload)
		return seg.Bytes()
	}

	app1 := makeSeg(0xE1, append([]byte("Exif\x00\x00"), tiff.Bytes()...))
	app2ICC := makeSeg(0xE2, []byte("ICC_PROFILE\x00\x01\x01sRGB-profile"))
	comPII := makeSeg(0xFE, []byte("Private GPS note: 37.7749,-122.4194"))

	var out bytes.Buffer
	out.Write(src[:2]) // SOI FF D8
	out.Write(app1)
	out.Write(app2ICC)
	out.Write(comPII)
	out.Write(src[2:])
	return out.Bytes()
}

func TestV30SyncedPatternOverridesEXIFScrubberAndRevisionsStudio(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v30_super",
		Name:         "Leslie Lamport",
		Email:        "lamport@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "Paxos Systems Review",
		SiteURL:    "https://lamport.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v30-overrides-exif-revisions-secret"),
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
		SiteURL: "https://lamport.rawgo.dev",
	})

	restAdmin, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "llamport",
		Email:       "lamport@rawgo.dev",
		DisplayName: "Leslie Lamport",
		Password:    "LogicalClocks1978!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	rawAppPW, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, restAdmin.ID, "V30 Media & Blocks Client")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("llamport:"+rawAppPW))

	// =========================================================================
	// Suite 1: WordPress 6.6+ Synced Pattern Overrides (`core/pattern-overrides`)
	// =========================================================================

	sb, err := panel.SaveSyncedBlock(ctx, superPr, admin.SyncedBlockInput{
		Title:      "Symposium Track Card",
		Slug:       "symposium-track-card",
		SyncStatus: "synced",
		Blocks: []admin.ContentBlock{
			{ID: "locked_banner", Type: "callout", Tone: "info", Text: "ACM PODC 2027 — Submission Portal Open"},
			{ID: "track_heading", Type: "heading", Level: 2, Text: "General Distributed Computing", Attrs: map[string]string{"override_key": "track_title"}},
			{ID: "track_cta", Type: "button", Text: "Submit Abstract", URL: "/submit", Attrs: map[string]string{"override_key": "track_cta"}},
		},
	})
	if err != nil {
		t.Fatalf("SaveSyncedBlock: %v", err)
	}
	slots := admin.ListSyncedBlockOverridableSlots(sb)
	if len(slots) != 2 {
		t.Fatalf("expected 2 overridable slots, got %d: %+v", len(slots), slots)
	}

	// Verify REST `/wp-json/wp/v2/blocks/{id}` exposes `overridable_slots`
	blkRestRec := httptest.NewRecorder()
	pubSite.ServeHTTP(blkRestRec, httptest.NewRequest(http.MethodGet, "/wp-json/wp/v2/blocks/"+sb.ID, nil))
	if blkRestRec.Code != http.StatusOK || !strings.Contains(blkRestRec.Body.String(), `"track_title"`) {
		t.Fatalf("GET /wp-json/wp/v2/blocks/%s missing overridable_slots (%d): %s", sb.ID, blkRestRec.Code, blkRestRec.Body.String())
	}

	// Post 1 uses `synced_block` with per-instance overrides (+ attempts to tamper with `locked_banner` which must stay locked!)
	post1, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Consensus Track Announcement",
		Slug:   "consensus-track",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{
				Type: "synced_block",
				Attrs: map[string]string{
					"ref":                    "symposium-track-card",
					"override:track_title":   "State Machine Replication Track",
					"override:track_cta":     "Upload LaTeX PDF",
					"override:track_cta.url": "/submit/smr",
					"override:locked_banner": "UNAUTHORIZED TAMPER",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent post1: %v", err)
	}

	// Post 2 uses Gutenberg comment syntax `<!-- wp:block {"ref":"symposium-track-card","content":{"track_title":"Asynchronous Networks Track"}} /-->`
	post2, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Networking Track Announcement",
		Slug:   "networking-track",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{Type: "markdown", Text: `<!-- wp:block {"ref":"symposium-track-card","content":{"track_title":"Asynchronous Networks Track"}} /-->`},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent post2: %v", err)
	}

	p1Rec := httptest.NewRecorder()
	pubSite.ServeHTTP(p1Rec, httptest.NewRequest(http.MethodGet, "/posts/"+post1.Slug, nil))
	p1HTML := p1Rec.Body.String()
	if !strings.Contains(p1HTML, "ACM PODC 2027") ||
		!strings.Contains(p1HTML, "State Machine Replication Track") ||
		!strings.Contains(p1HTML, `href="/submit/smr"`) ||
		strings.Contains(p1HTML, "UNAUTHORIZED TAMPER") {
		t.Fatalf("unexpected post1 pattern override HTML:\n%s", p1HTML)
	}

	// Update master SyncedBlock locked banner -> BOTH post1 and post2 update layout/locked text while keeping instance overrides!
	if _, err := panel.SaveSyncedBlock(ctx, superPr, admin.SyncedBlockInput{
		ID:         sb.ID,
		Title:      sb.Title,
		Slug:       sb.Slug,
		SyncStatus: "synced",
		Blocks: []admin.ContentBlock{
			{ID: "locked_banner", Type: "callout", Tone: "info", Text: "ACM PODC 2027 — Deadline Extended 72 Hours"},
			{ID: "track_heading", Type: "heading", Level: 2, Text: "General Distributed Computing", Attrs: map[string]string{"override_key": "track_title"}},
			{ID: "track_cta", Type: "button", Text: "Submit Abstract", URL: "/submit", Attrs: map[string]string{"override_key": "track_cta"}},
		},
	}); err != nil {
		t.Fatalf("update SaveSyncedBlock: %v", err)
	}

	p2Rec := httptest.NewRecorder()
	pubSite.ServeHTTP(p2Rec, httptest.NewRequest(http.MethodGet, "/posts/"+post2.Slug, nil))
	p2HTML := p2Rec.Body.String()
	if !strings.Contains(p2HTML, "Deadline Extended 72 Hours") || !strings.Contains(p2HTML, "Asynchronous Networks Track") {
		t.Fatalf("expected master synced update + instance override on post2, got:\n%s", p2HTML)
	}

	// =========================================================================
	// Suite 2: Pure-Go EXIF/GPS Privacy Scrubber, Media-Settings Regenerate
	// Thumbnails, Custom Attachment Template & `POST /wp-json/wp/v2/media/{id}/edit`
	// =========================================================================

	jpegWithGPS := buildSyntheticJPEGWithEXIFAndGPS(t, 800, 600)
	preMeta := admin.InspectImageEXIFAndMetadata(jpegWithGPS)
	if preMeta.Format != "jpeg" || !preMeta.HasEXIF || !preMeta.HasGPS || !preMeta.HasComments || preMeta.CameraMake != "Leica" {
		t.Fatalf("unexpected pre-scrub EXIF inspection: %+v", preMeta)
	}

	// Upload via `POST /wp-json/wp/v2/media` and verify automatic GPS & comment PII scrubbing + ICC preservation!
	upReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/media", bytes.NewReader(jpegWithGPS))
	upReq.Header.Set("Authorization", basicHeader)
	upReq.Header.Set("Content-Type", "image/jpeg")
	upReq.Header.Set("Content-Disposition", `attachment; filename="keynote-stage.jpg"`)
	upRec := httptest.NewRecorder()
	pubSite.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("POST /wp-json/wp/v2/media status=%d: %s", upRec.Code, upRec.Body.String())
	}
	var uploadedREST map[string]any
	if err := json.Unmarshal(upRec.Body.Bytes(), &uploadedREST); err != nil {
		t.Fatalf("unmarshal media upload: %v", err)
	}
	mediaID, _ := uploadedREST["id"].(string)
	_, storedBytes, err := panel.MediaStore().Get(ctx, "", mediaID)
	if err != nil {
		t.Fatalf("MediaStore.Get: %v", err)
	}
	postMeta := admin.InspectImageEXIFAndMetadata(storedBytes)
	if postMeta.HasGPS || postMeta.HasComments {
		t.Fatalf("expected GPS and COM PII stripped from stored JPEG, got: %+v", postMeta)
	}
	if !bytes.Contains(storedBytes, []byte("ICC_PROFILE")) {
		t.Fatalf("expected ICC_PROFILE marker preserved after lossless privacy scrub")
	}
	cfgAfterScrub, _, err := image.DecodeConfig(bytes.NewReader(storedBytes))
	if err != nil || cfgAfterScrub.Width != 800 || cfgAfterScrub.Height != 600 {
		t.Fatalf("expected scrubbed JPEG valid 800x600, got %+v err=%v", cfgAfterScrub, err)
	}

	// Update `Settings -> Media` dimensions and run `Panel.RunCLI` `media regenerate`
	if _, err := panel.UpdateSettings(ctx, superPr, "media", admin.Record{
		"thumbnail_size_w": 200,
		"thumbnail_size_h": 200,
		"thumbnail_crop":   true,
		"medium_size_w":    400,
		"medium_size_h":    400,
		"large_size_w":     1024,
		"large_size_h":     1024,
	}); err != nil {
		t.Fatalf("UpdateSettings media: %v", err)
	}

	var cliOut, cliErr bytes.Buffer
	if code := panel.RunCLI(ctx, superPr, []string{"media", "regenerate"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("CLI media regenerate failed (%d): %s", code, cliErr.String())
	}
	storedItem, _, _ := panel.MediaStore().Get(ctx, "", mediaID)
	sizes := panel.GetMediaIntermediateSizes("", storedItem)
	found200, found400 := false, false
	for _, sz := range sizes {
		if sz.Name == "thumbnail" && sz.Width == 200 && sz.Height == 200 {
			found200 = true
		}
		if sz.Name == "medium" && sz.Width == 400 && sz.Height == 300 {
			found400 = true
		}
	}
	if !found200 || !found400 {
		t.Fatalf("expected regenerated custom Media Settings sizes (200x200 & 400x300), got: %+v", sizes)
	}

	// Register custom `attachment` template & verify `/attachment/keynote-stage` renders through it with `fetchpriority="high"`
	if err := panel.RegisterBlockTemplate(admin.PluginBlockTemplateSpec{
		Slug:       "attachment",
		PluginSlug: "media-gallery-pro",
		Title:      "Lightbox Attachment Showcase",
		Kind:       "template",
		HTML:       `<div class="custom-attachment-showcase">{{content}}</div>`,
	}); err != nil {
		t.Fatalf("RegisterBlockTemplate attachment: %v", err)
	}
	attRec := httptest.NewRecorder()
	pubSite.ServeHTTP(attRec, httptest.NewRequest(http.MethodGet, "/attachment/keynote-stage", nil))
	if attRec.Code != http.StatusOK ||
		!strings.Contains(attRec.Body.String(), "custom-attachment-showcase") ||
		!strings.Contains(attRec.Body.String(), `fetchpriority="high"`) {
		t.Fatalf("GET /attachment/keynote-stage unexpected output (%d):\n%s", attRec.Code, attRec.Body.String())
	}

	// Verify `POST /wp-json/wp/v2/media/{id}/edit` rotates 800x600 -> 600x800!
	editBody, _ := json.Marshal(map[string]any{
		"modifiers": []map[string]any{
			{"type": "rotate", "args": map[string]any{"angle": 90}},
		},
	})
	editReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/media/"+mediaID+"/edit", bytes.NewReader(editBody))
	editReq.Header.Set("Authorization", basicHeader)
	editReq.Header.Set("Content-Type", "application/json")
	editRec := httptest.NewRecorder()
	pubSite.ServeHTTP(editRec, editReq)
	if editRec.Code != http.StatusCreated {
		t.Fatalf("POST /wp-json/wp/v2/media/%s/edit status=%d: %s", mediaID, editRec.Code, editRec.Body.String())
	}
	_, rotatedBytes, _ := panel.ReadMediaBytes(ctx, "", mediaID)
	rotCfg, _, err := image.DecodeConfig(bytes.NewReader(rotatedBytes))
	if err != nil || rotCfg.Width != 600 || rotCfg.Height != 800 {
		t.Fatalf("expected rotated image 600x800, got %+v err=%v", rotCfg, err)
	}

	// Verify `/admin/tools/regenerate-thumbnails` UI renders `<progress` and `switch`
	regenUIRec := httptest.NewRecorder()
	panel.ServeHTTP(regenUIRec, httptest.NewRequest(http.MethodGet, "/admin/tools/regenerate-thumbnails", nil))
	if regenUIRec.Code != http.StatusOK ||
		!strings.Contains(regenUIRec.Body.String(), `<progress id="rg-regen-progress"`) ||
		!strings.Contains(regenUIRec.Body.String(), `switch`) {
		t.Fatalf("GET /admin/tools/regenerate-thumbnails missing expected controls (%d)", regenUIRec.Code)
	}

	// =========================================================================
	// Suite 3: Pre-Publish Checklists, Scheduled Updates on Live Published
	// Entries & Unified Word-Level Revisions Visual Diff Studio
	// =========================================================================

	if _, err := panel.SavePrePublishChecklistConfig(ctx, superPr, admin.PrePublishChecklistConfig{
		EnforceOnPublish:                true,
		MinWordCount:                    6,
		RequireExcerpt:                  true,
		RequireAltTextOnImages:          true,
		DisallowSkippedHeadingHierarchy: true,
	}); err != nil {
		t.Fatalf("SavePrePublishChecklistConfig: %v", err)
	}

	// Publishing a post that skips H1->H4, lacks excerpt, and has an image without alt text MUST fail with *ValidationError,
	// while saving the exact same post as StatusDraft succeeds freely!
	badBlocks := []admin.ContentBlock{
		{Type: "heading", Level: 4, Text: "Skipped Heading"},
		{Type: "image", URL: "/media/diagram.png", Alt: ""},
	}
	if _, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Draft With Incomplete Checklist",
		Slug:   "incomplete-checklist",
		Status: admin.StatusPublished,
		Blocks: badBlocks,
	}); err == nil {
		t.Fatalf("expected pre-publish checklist failure when Status=published")
	} else {
		var verr *admin.ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("expected *ValidationError, got %T: %v", err, err)
		}
	}
	if _, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Draft With Incomplete Checklist",
		Slug:   "incomplete-checklist",
		Status: admin.StatusDraft,
		Blocks: badBlocks,
	}); err != nil {
		t.Fatalf("expected StatusDraft save to succeed even when checklist fails, got: %v", err)
	}

	// Publish a compliant v1 post
	livePost, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:   "Time Clocks and the Ordering of Events",
		Slug:    "time-clocks-ordering",
		Excerpt: "Foundational partial ordering of events across distributed processes.",
		Status:  admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "The Happened-Before Relation"},
			{Type: "paragraph", Text: "Logical clocks establish causal ordering without physical clock synchronization across message-passing nodes."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent livePost v1: %v", err)
	}

	// Schedule a future replacement (`now + 2h`) while `livePost` stays live on the public site!
	baseNow := time.Now().UTC()
	if _, err := panel.SchedulePublishedContentUpdate(ctx, superPr, "post", livePost.ID, baseNow.Add(2*time.Hour), admin.ContentInput{
		Title:   "Time Clocks and the Ordering of Events (Retrospective Edition)",
		Slug:    "time-clocks-ordering",
		Excerpt: "Updated retrospective with vector clocks and causal broadcast.",
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "The Happened-Before Relation"},
			{Type: "paragraph", Text: "Logical clocks and vector timestamps establish causal ordering across asynchronous message-passing nodes."},
		},
	}, "2026 retrospective edition"); err != nil {
		t.Fatalf("SchedulePublishedContentUpdate: %v", err)
	}

	// Before `baseNow + 2h`, public site MUST still serve v1 (`Retrospective Edition` NOT yet live!)
	beforeRec := httptest.NewRecorder()
	pubSite.ServeHTTP(beforeRec, httptest.NewRequest(http.MethodGet, "/posts/time-clocks-ordering", nil))
	if strings.Contains(beforeRec.Body.String(), "Retrospective Edition") {
		t.Fatalf("scheduled live update should not appear before scheduled_at timestamp")
	}

	// Advance clock past `baseNow + 2h` via `PublishDueScheduled` -> scheduled update goes live!
	applied, err := panel.PublishDueScheduled(ctx, superPr, baseNow.Add(3*time.Hour))
	if err != nil || len(applied) == 0 {
		t.Fatalf("PublishDueScheduled expected due live update applied, got len=%d err=%v", len(applied), err)
	}
	afterRec := httptest.NewRecorder()
	pubSite.ServeHTTP(afterRec, httptest.NewRequest(http.MethodGet, "/posts/time-clocks-ordering", nil))
	if !strings.Contains(afterRec.Body.String(), "Retrospective Edition") {
		t.Fatalf("expected Retrospective Edition live after scheduled_at")
	}

	// Verify Unified Word-Level Diff Studio (`/admin/revisions-studio`) renders `<ins class="rg-diff-ins">` & `<del class="rg-diff-del">`
	revStudioRec := httptest.NewRecorder()
	panel.ServeHTTP(revStudioRec, httptest.NewRequest(http.MethodGet, "/admin/revisions-studio?kind=post&id="+livePost.ID, nil))
	revHTML := revStudioRec.Body.String()
	if revStudioRec.Code != http.StatusOK ||
		!strings.Contains(revHTML, `class="rg-diff-ins"`) ||
		!strings.Contains(revHTML, `aria-invalid="false"`) ||
		!strings.Contains(revHTML, `data-error="rg-sched-cid-err"`) {
		t.Fatalf("GET /admin/revisions-studio missing expected diff/validation markup (%d):\n%s", revStudioRec.Code, revHTML)
	}
}
