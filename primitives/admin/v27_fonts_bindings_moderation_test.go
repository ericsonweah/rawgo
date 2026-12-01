package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV27FontLibraryBlockBindingsFootnotesAndCommentModeration(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v27_super",
		Name:         "Ada Lovelace",
		Email:        "ada@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "Analytical Engine Press",
		SiteURL:    "https://ada.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v27-fonts-bindings-moderation-secret"),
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
		SiteURL: "https://ada.rawgo.dev",
	})

	createdUser, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "lovelace",
		Email:       "ada@rawgo.dev",
		DisplayName: "Ada Lovelace",
		Password:    "AnalyticalEngine1843!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	rawAppPW, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, createdUser.ID, "Font Library & REST Client")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("lovelace:"+rawAppPW))

	// =========================================================================
	// 1. WordPress 6.5+ Font Library (`Appearance -> Fonts`, `/wp/v2/font-families`, local `.woff2` & `@font-face` CSS)
	// =========================================================================
	famReqBody, _ := json.Marshal(map[string]any{
		"font_family_settings": map[string]any{
			"name":       "Babbage Sans",
			"slug":       "babbage-sans",
			"fontFamily": `"Babbage Sans", system-ui, sans-serif`,
			"category":   "sans-serif",
		},
	})
	famPost := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/font-families", bytes.NewReader(famReqBody))
	famPost.Header.Set("Authorization", basicHeader)
	famPost.Header.Set("Content-Type", "application/json")
	famRR := httptest.NewRecorder()
	pubSite.ServeHTTP(famRR, famPost)
	if famRR.Code != http.StatusCreated {
		t.Fatalf("POST /wp-json/wp/v2/font-families expected 201, got %d: %s", famRR.Code, famRR.Body.String())
	}
	var famCreated map[string]any
	_ = json.Unmarshal(famRR.Body.Bytes(), &famCreated)
	famID, _ := famCreated["id"].(string)
	if famID == "" {
		t.Fatalf("expected font family ID in REST response: %s", famRR.Body.String())
	}

	// Reject non-font binary signature
	if _, badErr := panel.UploadFontFace(ctx, superPr, admin.FontFaceUploadInput{
		FontFamilyID: famID,
		Filename:     "not-a-font.woff2",
		Data:         []byte("<html>not woff2</html>"),
	}); badErr == nil {
		t.Fatalf("expected invalid font signature to be rejected")
	}

	// Upload valid WOFF2 binary ("wOF2" magic header + synthetic table bytes) via REST `/wp/v2/font-families/{id}/font-faces`
	var mpBuf bytes.Buffer
	mpW := multipart.NewWriter(&mpBuf)
	_ = mpW.WriteField("font_face_settings", `{"fontFamily":"Babbage Sans","fontWeight":"100 900","fontStyle":"normal","fontDisplay":"swap"}`)
	fw, _ := mpW.CreateFormFile("file", "babbage-sans-var.woff2")
	fakeWOFF2 := append([]byte("wOF2"), bytes.Repeat([]byte{0x01, 0x02, 0x03, 0x04}, 16)...)
	_, _ = fw.Write(fakeWOFF2)
	_ = mpW.Close()

	facePost := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/font-families/"+famID+"/font-faces", &mpBuf)
	facePost.Header.Set("Authorization", basicHeader)
	facePost.Header.Set("Content-Type", mpW.FormDataContentType())
	faceRR := httptest.NewRecorder()
	pubSite.ServeHTTP(faceRR, facePost)
	if faceRR.Code != http.StatusCreated {
		t.Fatalf("POST font-faces expected 201, got %d: %s", faceRR.Code, faceRR.Body.String())
	}

	famLoaded, ok := panel.GetFontFamily("", famID)
	if !ok || len(famLoaded.FontFaces) != 1 {
		t.Fatalf("expected 1 uploaded FontFace on family %s", famID)
	}
	faceSrc := famLoaded.FontFaces[0].SrcURL

	// Verify hosted `/assets/fonts/{face_id}.woff2` serves `font/woff2`, immutable Cache-Control, and 304 ETag
	fontGet := httptest.NewRequest(http.MethodGet, faceSrc, nil)
	fontGet.Header.Set("X-Anon", "1")
	fontRR := httptest.NewRecorder()
	pubSite.ServeHTTP(fontRR, fontGet)
	if fontRR.Code != http.StatusOK || fontRR.Header().Get("Content-Type") != "font/woff2" || !bytes.Equal(fontRR.Body.Bytes(), fakeWOFF2) {
		t.Fatalf("GET %s failed: code=%d ct=%q", faceSrc, fontRR.Code, fontRR.Header().Get("Content-Type"))
	}
	font304 := httptest.NewRequest(http.MethodGet, faceSrc, nil)
	font304.Header.Set("If-None-Match", fontRR.Header().Get("ETag"))
	font304RR := httptest.NewRecorder()
	pubSite.ServeHTTP(font304RR, font304)
	if font304RR.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified for hosted font ETag, got %d", font304RR.Code)
	}

	// Apply Babbage Sans to Heading slot via `/admin/fonts` UI POST & verify `/assets/theme.css` compiles `@font-face` + `font-size-adjust: from-font`
	slotForm := url.Values{
		"_csrf":          {csrf},
		"form_action":    {"apply_slot"},
		"font_family_id": {famID},
		"slot":           {"heading"},
	}
	slotPost := httptest.NewRequest(http.MethodPost, "/admin/fonts", strings.NewReader(slotForm.Encode()))
	slotPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	slotRR := httptest.NewRecorder()
	panel.ServeHTTP(slotRR, slotPost)
	if slotRR.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/fonts apply_slot expected 303, got %d", slotRR.Code)
	}

	cssReq := httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil)
	cssReq.Header.Set("X-Anon", "1")
	cssRR := httptest.NewRecorder()
	pubSite.ServeHTTP(cssRR, cssReq)
	cssText := cssRR.Body.String()
	if !strings.Contains(cssText, "@font-face") ||
		!strings.Contains(cssText, `"Babbage Sans"`) ||
		!strings.Contains(cssText, "--wp--preset--font-family--babbage-sans:") ||
		!strings.Contains(cssText, "font-size-adjust: from-font") ||
		strings.Contains(cssText, "fonts.googleapis.com") {
		t.Fatalf("expected local @font-face + font-size-adjust in theme.css without external CDN, got:\n%s", cssText)
	}

	fontsUIRR := httptest.NewRecorder()
	panel.ServeHTTP(fontsUIRR, httptest.NewRequest(http.MethodGet, "/admin/fonts", nil))
	if fontsUIRR.Code != http.StatusOK || !strings.Contains(fontsUIRR.Body.String(), "Babbage Sans") {
		t.Fatalf("GET /admin/fonts expected 200 with Babbage Sans, got %d", fontsUIRR.Code)
	}

	// =========================================================================
	// 2. WordPress 6.5+ Block Bindings (`core/post-meta` + ViewRoles redaction) & Footnotes (`wp:footnotes`)
	// =========================================================================
	if _, err := panel.SaveFieldGroup(ctx, superPr, admin.FieldGroupSpec{
		Slug:   "analytical-specs",
		Title:  "Analytical Engine Specs",
		Active: true,
		LocationGroups: [][]admin.ACFLocationRule{{{
			Param:    "post_type",
			Operator: "==",
			Value:    "post",
		}}},
		Fields: []admin.ACFFieldSpec{
			{Name: "engine_model", Label: "Engine Model", Type: admin.ACFText},
			{Name: "spec_sheet_url", Label: "Spec Sheet URL", Type: admin.ACFURL},
			{Name: "classified_notes", Label: "Classified Notes", Type: admin.ACFText, ViewRoles: []string{"administrator"}},
		},
	}, "v27 test"); err != nil {
		t.Fatalf("SaveFieldGroup: %v", err)
	}

	boundPost, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Notes on the Analytical Engine",
		Slug:   "notes-analytical-engine",
		Status: admin.StatusPublished,
		Fields: map[string]any{
			"engine_model":     "Difference Engine No. 2",
			"spec_sheet_url":   "https://ada.rawgo.dev/specs/de2",
			"classified_notes": "TOP-SECRET-BERNOULLI-KEY",
			"footnotes":        `[{"id":"note-babbage","content":"Designed by Charles Babbage in London."}]`,
		},
		Blocks: []admin.ContentBlock{
			{
				Type: "heading",
				Text: "Placeholder Heading",
				Attrs: map[string]string{
					"bindings": `{"content":{"source":"core/post-meta","args":{"key":"engine_model"}}}`,
				},
			},
			{
				Type: "button",
				Text: "Download Blueprint",
				URL:  "/fallback",
				Attrs: map[string]string{
					"bind:url": "spec_sheet_url",
				},
			},
			{
				Type: "paragraph",
				Text: "Public Fallback Preserved",
				Attrs: map[string]string{
					"bind:text": "classified_notes",
				},
			},
			{
				Type: "paragraph",
				Text: "The mill computes Bernoulli numbers[footnote]Note G algorithm, 1843.[/footnote] using punched cards ((Jacquard loom punch-card store)).",
			},
			{
				Type: "footnotes",
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent boundPost: %v", err)
	}

	for _, checkPath := range []string{"/notes-analytical-engine", "/wp-json/wp/v2/posts/" + boundPost.ID} {
		req := httptest.NewRequest(http.MethodGet, checkPath, nil)
		req.Header.Set("X-Anon", "1")
		rr := httptest.NewRecorder()
		pubSite.ServeHTTP(rr, req)
		body := rr.Body.String()
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", checkPath, rr.Code)
		}
		if !strings.Contains(body, "Difference Engine No. 2") || !strings.Contains(body, "https://ada.rawgo.dev/specs/de2") {
			t.Fatalf("GET %s missing bound post-meta values: %s", checkPath, body)
		}
		if strings.Contains(body, "TOP-SECRET-BERNOULLI-KEY") || !strings.Contains(body, "Public Fallback Preserved") {
			t.Fatalf("GET %s leaked ViewRoles-restricted post-meta field! body=%s", checkPath, body)
		}
		if !strings.Contains(body, "wp-block-footnotes") ||
			!strings.Contains(body, "Note G algorithm, 1843.") ||
			!strings.Contains(body, "Jacquard loom punch-card store") ||
			!strings.Contains(body, "Designed by Charles Babbage in London.") {
			t.Fatalf("GET %s missing expanded wp-block-footnotes: %s", checkPath, body)
		}
	}

	// =========================================================================
	// 3. Comment Disallowed Keys, Moderation Queue & Local Heuristic Spam Scorer
	// =========================================================================
	discCfg := panel.GetDiscussionSettings("")
	discCfg.CommentModeration = false
	discCfg.CommentPreviouslyApproved = true
	discCfg.CommentMaxLinks = 2
	discCfg.ModerationKeys = "embargoed\nreview-hold"
	discCfg.DisallowedKeys = "casino-spam.example\n203.0.113.99"
	discCfg.DisallowedAction = "trash"
	discCfg.EnableHeuristicSpamScorer = true
	discCfg.SpamAutoQuarantineScore = 70
	if _, err := panel.SaveDiscussionSettings(ctx, superPr, discCfg); err != nil {
		t.Fatalf("SaveDiscussionSettings: %v", err)
	}

	// 3a. First-time clean commenter -> held in `"pending"` (`comment_previously_approved`)
	c1, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   boundPost.ID,
		AuthorName:  "Charles Babbage",
		AuthorEmail: "babbage@royal-society.org",
		AuthorIP:    "198.51.100.10",
		Body:        "Splendid treatment of the Bernoulli sequence!",
	})
	if err != nil || c1.Status != "pending" {
		t.Fatalf("expected first-time commenter to be held in pending, err=%v status=%q", err, c1.Status)
	}

	// Approve Charles -> next clean comment from `babbage@royal-society.org` auto-approves!
	if _, err := panel.ModerateComment(ctx, superPr, c1.ID, "approved"); err != nil {
		t.Fatalf("ModerateComment: %v", err)
	}
	c2, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   boundPost.ID,
		AuthorName:  "Charles Babbage",
		AuthorEmail: "babbage@royal-society.org",
		AuthorIP:    "198.51.100.11",
		Body:        "Follow-up note on the store column gears.",
	})
	if err != nil || c2.Status != "approved" {
		t.Fatalf("expected previously-approved commenter to auto-approve, err=%v status=%q", err, c2.Status)
	}

	// 3b. Comment exceeding `comment_max_links` (2 links) -> held in `"pending"` even for previously-approved author
	cLinks, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   boundPost.ID,
		AuthorName:  "Charles Babbage",
		AuthorEmail: "babbage@royal-society.org",
		AuthorIP:    "198.51.100.12",
		Body:        "See https://ada.rawgo.dev/note-a and https://ada.rawgo.dev/note-b for diagrams.",
	})
	if err != nil || cLinks.Status != "pending" {
		t.Fatalf("expected comment with >=2 links to be held in pending, err=%v status=%q", err, cLinks.Status)
	}

	// 3c. Comment matching `moderation_keys` -> held in `"pending"`
	cModKey, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   boundPost.ID,
		AuthorName:  "Charles Babbage",
		AuthorEmail: "babbage@royal-society.org",
		AuthorIP:    "198.51.100.13",
		Body:        "This section references an embargoed appendix.",
	})
	if err != nil || cModKey.Status != "pending" {
		t.Fatalf("expected moderation_keys match to be held in pending, err=%v status=%q", err, cModKey.Status)
	}

	// 3d. REST `/wp-json/wp/v2/comments` from disallowed IP `203.0.113.99:54321` -> routed to `"trash"` (`DisallowedAction = "trash"`)
	restCmtPayload, _ := json.Marshal(map[string]any{
		"post":         boundPost.ID,
		"author_name":  "Blocked Bot",
		"author_email": "bot@example.org",
		"content":      "Innocent looking text from a disallowed IP.",
	})
	restCmtReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/comments", bytes.NewReader(restCmtPayload))
	restCmtReq.Header.Set("X-Anon", "1")
	restCmtReq.Header.Set("Content-Type", "application/json")
	restCmtReq.RemoteAddr = "203.0.113.99:54321"
	restCmtRR := httptest.NewRecorder()
	pubSite.ServeHTTP(restCmtRR, restCmtReq)
	if restCmtRR.Code != http.StatusCreated || !strings.Contains(restCmtRR.Body.String(), `"status":"trash"`) {
		t.Fatalf("expected disallowed IP comment to route to trash, code=%d body=%s", restCmtRR.Code, restCmtRR.Body.String())
	}

	// 3e. Local Heuristic Spam Scorer catches BBCode link-stuffing + URL-in-name spam -> `"spam"`
	cHeuristicSpam, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   boundPost.ID,
		AuthorName:  "www.cheap-watches-promo.example",
		AuthorEmail: "promo@example.net",
		AuthorIP:    "198.51.100.77",
		Body:        "BUY NOW AMAZING DEALS [url=http://spam1.example]CLICK HERE[/url] https://s1.example https://s2.example https://s3.example",
	})
	if err != nil || cHeuristicSpam.Status != "spam" {
		t.Fatalf("expected Local Heuristic Spam Scorer to quarantine BBCode/link-stuffed comment as spam, err=%v status=%q", err, cHeuristicSpam.Status)
	}

	// Verify `/admin/comments?status=spam` displays the heuristic rule & spam score pill
	cmtAdminRR := httptest.NewRecorder()
	panel.ServeHTTP(cmtAdminRR, httptest.NewRequest(http.MethodGet, "/admin/comments?status=spam", nil))
	if cmtAdminRR.Code != http.StatusOK || !strings.Contains(cmtAdminRR.Body.String(), "heuristic_spam") {
		t.Fatalf("expected /admin/comments?status=spam to render heuristic_spam badge, code=%d", cmtAdminRR.Code)
	}
}
