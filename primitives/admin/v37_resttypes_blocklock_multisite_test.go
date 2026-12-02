package admin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV37RESTTypesCommentsBlockLocksAndMultisiteDomains(t *testing.T) {
	ctx := context.Background()

	var currentPr *admin.Principal
	panel, err := admin.New(admin.Config{
		Prefix:      "/admin",
		BrandTitle:  "Acme Sovereign Cloud",
		SiteURL:     "https://network.acme.test",
		CSRFSecret:  []byte("v37-secret-key-32-bytes-minimum!!"),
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
		ID:           "usr_super",
		Name:         "Network Super Admin",
		Email:        "super@acme.test",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}
	currentPr = superPr

	// Seed an Editor user (without `manage_options`) and an Author user for reassign testing
	editorAcct, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "editorial_lead",
		Email:       "editor@acme.test",
		DisplayName: "Editorial Lead",
		Password:    "StrongPass!V37#Editor",
		Roles:       []string{"editor"},
	})
	if err != nil {
		t.Fatalf("CreateUser(editor): %v", err)
	}
	editorPr := &admin.Principal{
		ID:    editorAcct.ID,
		Name:  editorAcct.DisplayName,
		Email: editorAcct.Email,
		Roles: []string{"editor"},
	}

	tempAuthor, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "temp_writer",
		Email:       "writer@acme.test",
		DisplayName: "Temp Writer",
		Password:    "StrongPass!V37#Writer",
		Roles:       []string{"author"},
	})
	if err != nil {
		t.Fatalf("CreateUser(author): %v", err)
	}

	// Register custom CPT, custom post status, themes, and plugins
	pubTrue := true
	if err := panel.RegisterContentType(admin.ContentTypeSpec{
		Slug:            "case_study",
		Title:           "Case Studies",
		SingularTitle:   "Case Study",
		Public:          &pubTrue,
		HasArchive:      true,
		SupportsBlocks:  true,
		SupportsExcerpt: true,
	}); err != nil {
		t.Fatalf("RegisterContentType(case_study): %v", err)
	}
	if err := panel.RegisterPostStatus(admin.PostStatusSpec{
		Slug:      "in-review",
		Name:      "In Editorial Review",
		Protected: true,
	}); err != nil {
		t.Fatalf("RegisterPostStatus(in-review): %v", err)
	}
	panel.RegisterTheme(admin.ThemeSpec{
		ID:      "aurora-press",
		Title:   "Aurora Press",
		Version: "1.2.0",
	})
	panel.RegisterTheme(admin.ThemeSpec{
		ID:      "restricted-noir",
		Title:   "Restricted Noir",
		Version: "1.0.0",
	})
	if err := panel.RegisterPlugin(admin.PluginSpec{
		PluginManifest: admin.PluginManifest{
			Slug:    "hello-rawgo",
			Name:    "Hello RawGo",
			Version: "1.0.0",
		},
	}); err != nil {
		t.Fatalf("RegisterPlugin(hello-rawgo): %v", err)
	}
	if err := panel.RegisterPlugin(admin.PluginSpec{
		PluginManifest: admin.PluginManifest{
			Slug:    "enterprise-vault",
			Name:    "Enterprise Vault",
			Version: "2.0.0",
		},
	}); err != nil {
		t.Fatalf("RegisterPlugin(enterprise-vault): %v", err)
	}

	pubHandler := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://network.acme.test",
	})

	doREST := func(as *admin.Principal, method, targetURL string, body any) *httptest.ResponseRecorder {
		prev := currentPr
		currentPr = as
		defer func() { currentPr = prev }()

		var rdr *bytes.Reader
		if body != nil {
			b, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("json.Marshal: %v", mErr)
			}
			rdr = bytes.NewReader(b)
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
	// Suite 1: `/wp/v2/types`, `/wp/v2/statuses`, `/wp/v2/comments` Full CRUD,
	// `/wp/v2/users/{id}/application-passwords` & `wp post-type` / `wp user` CLI
	// =========================================================================

	// 1a. Anonymous `/wp/v2/types` exposes public types & hides internal FSE types
	anonTypesRec := doREST(nil, http.MethodGet, "https://network.acme.test/wp-json/wp/v2/types", nil)
	if anonTypesRec.Code != http.StatusOK {
		t.Fatalf("anonymous GET /wp/v2/types = %d: %s", anonTypesRec.Code, anonTypesRec.Body.String())
	}
	var anonTypes map[string]map[string]any
	if err := json.Unmarshal(anonTypesRec.Body.Bytes(), &anonTypes); err != nil {
		t.Fatalf("decode anon /wp/v2/types: %v", err)
	}
	for _, pubSlug := range []string{"post", "page", "case-study", "attachment"} {
		if _, ok := anonTypes[pubSlug]; !ok {
			t.Fatalf("expected anonymous /wp/v2/types to include %q, got keys=%v", pubSlug, anonTypes)
		}
	}
	if _, leaked := anonTypes["wp_template"]; leaked {
		t.Fatalf("anonymous /wp/v2/types must not expose wp_template")
	}
	anonTplTypeRec := doREST(nil, http.MethodGet, "https://network.acme.test/wp-json/wp/v2/types/wp_template", nil)
	if anonTplTypeRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on anonymous GET /wp/v2/types/wp_template, got %d", anonTplTypeRec.Code)
	}
	anonEditTypesRec := doREST(nil, http.MethodGet, "https://network.acme.test/wp-json/wp/v2/types?context=edit", nil)
	if anonEditTypesRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on anonymous GET /wp/v2/types?context=edit, got %d", anonEditTypesRec.Code)
	}

	// Authenticated `context=edit` exposes FSE types + `capabilities`, `supports`, `labels`, `visibility`
	editTypesRec := doREST(superPr, http.MethodGet, "https://network.acme.test/wp-json/wp/v2/types?context=edit", nil)
	if editTypesRec.Code != http.StatusOK {
		t.Fatalf("admin GET /wp/v2/types?context=edit = %d: %s", editTypesRec.Code, editTypesRec.Body.String())
	}
	var editTypes map[string]map[string]any
	_ = json.Unmarshal(editTypesRec.Body.Bytes(), &editTypes)
	if _, ok := editTypes["wp_template"]; !ok {
		t.Fatalf("expected admin /wp/v2/types?context=edit to include wp_template")
	}
	if editTypes["case-study"]["capabilities"] == nil || editTypes["case-study"]["supports"] == nil || editTypes["case-study"]["visibility"] == nil {
		t.Fatalf("expected case-study in context=edit to include capabilities, supports, and visibility: %+v", editTypes["case-study"])
	}

	// 1b. `/wp/v2/statuses` includes custom `"in-review"` for editors/admins while hiding it from anonymous callers
	anonStRec := doREST(nil, http.MethodGet, "https://network.acme.test/wp-json/wp/v2/statuses", nil)
	if strings.Contains(anonStRec.Body.String(), "in-review") {
		t.Fatalf("anonymous /wp/v2/statuses leaked protected status in-review: %s", anonStRec.Body.String())
	}
	authStRec := doREST(editorPr, http.MethodGet, "https://network.acme.test/wp-json/wp/v2/statuses", nil)
	if authStRec.Code != http.StatusOK || !strings.Contains(authStRec.Body.String(), `"in-review"`) {
		t.Fatalf("editor /wp/v2/statuses missing custom status in-review (%d): %s", authStRec.Code, authStRec.Body.String())
	}

	// 1c. `/wp/v2/comments` & `/wp/v2/comments/{id}` Full CRUD (create, reply, edit, trash -> 410 -> force delete)
	seedPost, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Comments & REST Lifecycle Dispatch",
		Slug:   "comments-rest-dispatch",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{ID: "p1", Type: "paragraph", Text: "Open thread."}},
	})
	if err != nil {
		t.Fatalf("SaveContent(seedPost): %v", err)
	}

	cmtCreateRec := doREST(superPr, http.MethodPost, "https://network.acme.test/wp-json/wp/v2/comments", map[string]any{
		"post":         seedPost.ID,
		"author_name":  "Ada Reader",
		"author_email": "ada@example.org",
		"content":      "Great zero-dependency design!",
		"status":       "approve",
	})
	if cmtCreateRec.Code != http.StatusCreated {
		t.Fatalf("POST /wp/v2/comments = %d: %s", cmtCreateRec.Code, cmtCreateRec.Body.String())
	}
	var createdCmt map[string]any
	_ = json.Unmarshal(cmtCreateRec.Body.Bytes(), &createdCmt)
	cmtID := createdCmt["id"].(string)

	// Patch comment body
	cmtPatchRec := doREST(superPr, http.MethodPatch, "https://network.acme.test/wp-json/wp/v2/comments/"+cmtID, map[string]any{
		"content": "Great zero-dependency Go design (edited)!",
	})
	if cmtPatchRec.Code != http.StatusOK || !strings.Contains(cmtPatchRec.Body.String(), "edited") {
		t.Fatalf("PATCH /wp/v2/comments/%s = %d: %s", cmtID, cmtPatchRec.Code, cmtPatchRec.Body.String())
	}

	// DELETE without force=true moves to trash (`200 OK`); repeating without force=true returns `410 Gone` (`rest_already_trashed`)
	cmtTrashRec := doREST(superPr, http.MethodDelete, "https://network.acme.test/wp-json/wp/v2/comments/"+cmtID, nil)
	if cmtTrashRec.Code != http.StatusOK || !strings.Contains(cmtTrashRec.Body.String(), `"trash"`) {
		t.Fatalf("DELETE (trash) /wp/v2/comments/%s = %d: %s", cmtID, cmtTrashRec.Code, cmtTrashRec.Body.String())
	}
	cmtTrashAgainRec := doREST(superPr, http.MethodDelete, "https://network.acme.test/wp-json/wp/v2/comments/"+cmtID, nil)
	if cmtTrashAgainRec.Code != http.StatusGone || !strings.Contains(cmtTrashAgainRec.Body.String(), "rest_already_trashed") {
		t.Fatalf("expected 410 rest_already_trashed on second DELETE, got %d: %s", cmtTrashAgainRec.Code, cmtTrashAgainRec.Body.String())
	}
	cmtForceDelRec := doREST(superPr, http.MethodDelete, "https://network.acme.test/wp-json/wp/v2/comments/"+cmtID+"?force=true", nil)
	if cmtForceDelRec.Code != http.StatusOK || !strings.Contains(cmtForceDelRec.Body.String(), `"deleted":true`) {
		t.Fatalf("DELETE?force=true /wp/v2/comments/%s = %d: %s", cmtID, cmtForceDelRec.Code, cmtForceDelRec.Body.String())
	}

	// 1d. `wp post-type` & `wp user` CLI (`get`, `update`, `app-password`, `delete --reassign`)
	var cliOut, cliErr bytes.Buffer
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "post-type", "get", "case-study", "--format=json"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp post-type get failed (%d): %s", code, cliErr.String())
	}
	if !strings.Contains(cliOut.String(), `"case-study"`) {
		t.Fatalf("unexpected wp post-type get output: %s", cliOut.String())
	}

	cliOut.Reset()
	cliErr.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "user", "update", "editorial_lead", "--display_name=Chief Editor"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp user update failed (%d): %s", code, cliErr.String())
	}
	cliOut.Reset()
	cliErr.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "user", "app-password", "create", "editorial_lead", "CI Runner", "--porcelain"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp user app-password create failed (%d): %s", code, cliErr.String())
	}
	if len(strings.TrimSpace(cliOut.String())) < 16 {
		t.Fatalf("expected raw application password from --porcelain, got %q", cliOut.String())
	}

	// Verify REST `/wp/v2/users/{id}/application-passwords` lists the CLI-created password with `_links` & `created`
	apListRec := doREST(superPr, http.MethodGet, "https://network.acme.test/wp-json/wp/v2/users/"+editorAcct.ID+"/application-passwords", nil)
	if apListRec.Code != http.StatusOK || !strings.Contains(apListRec.Body.String(), `"CI Runner"`) || !strings.Contains(apListRec.Body.String(), `"_links"`) {
		t.Fatalf("GET /application-passwords = %d: %s", apListRec.Code, apListRec.Body.String())
	}

	// Delete `temp_writer` via CLI with `--reassign=editorial_lead`
	writerPost, err := panel.SaveContent(ctx, &admin.Principal{ID: tempAuthor.ID, Name: tempAuthor.DisplayName, Roles: []string{"author"}}, "post", "", admin.ContentInput{
		Title:  "Writer Draft",
		Slug:   "writer-draft",
		Status: admin.StatusDraft,
		Blocks: []admin.ContentBlock{{ID: "w1", Type: "paragraph", Text: "Authored by temp_writer."}},
	})
	if err != nil {
		t.Fatalf("SaveContent(writerPost): %v", err)
	}
	cliOut.Reset()
	cliErr.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "user", "delete", "temp_writer", "--reassign=editorial_lead"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp user delete --reassign failed (%d): %s", code, cliErr.String())
	}
	reassignedPost, _, err := panel.GetContent("", "post", writerPost.ID)
	if err != nil || reassignedPost.AuthorID != editorAcct.ID {
		t.Fatalf("expected writerPost reassigned to %s, got author=%q err=%v", editorAcct.ID, reassignedPost.AuthorID, err)
	}

	// =========================================================================
	// Suite 2: Block Locking (`lock`), `templateLock` (`contentOnly` / `all`),
	// Gutenberg `core/pattern-overrides` & `/admin/pattern-overrides`
	// =========================================================================

	// 2a. Gutenberg `metadata.bindings` (`core/pattern-overrides`) Synced Pattern + live upstream propagation + Detach
	heroPattern, err := panel.SaveSyncedBlock(ctx, superPr, admin.SyncedBlockInput{
		Title:      "Product Hero Callout",
		Slug:       "product-hero-callout",
		SyncStatus: "synced",
		Blocks: []admin.ContentBlock{
			admin.WithBlockLock(admin.ContentBlock{
				ID:    "blk_hero_h",
				Type:  "heading",
				Level: 2,
				Text:  "Default Hero Title",
				Attrs: map[string]string{
					"metadata": `{"name":"hero-title","bindings":{"__default":{"source":"core/pattern-overrides"}}}`,
				},
			}, admin.BlockLockSpec{Move: true, Remove: true}),
			{
				ID:   "blk_shared_note",
				Type: "paragraph",
				Text: "Shared compliance footer v1.",
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveSyncedBlock: %v", err)
	}

	overrideInstanceBlk := admin.ContentBlock{
		ID:   "inst_1",
		Type: "synced_block",
		Attrs: map[string]string{
			"ref":     heroPattern.ID,
			"content": `{"hero-title":{"text":"Custom Enterprise Headline"}}`,
		},
	}
	if _, err := panel.SaveContent(ctx, superPr, "page", "", admin.ContentInput{
		Title:  "Enterprise Landing",
		Slug:   "enterprise-landing",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{overrideInstanceBlk},
	}); err != nil {
		t.Fatalf("SaveContent(landingPage): %v", err)
	}

	pageHTMLRec := doREST(nil, http.MethodGet, "https://network.acme.test/pages/enterprise-landing", nil)
	if pageHTMLRec.Code != http.StatusOK || !strings.Contains(pageHTMLRec.Body.String(), "Custom Enterprise Headline") || !strings.Contains(pageHTMLRec.Body.String(), "Shared compliance footer v1.") {
		t.Fatalf("expected overridden headline + shared v1 paragraph on public page (%d): %s", pageHTMLRec.Code, pageHTMLRec.Body.String())
	}

	// Update master SyncedBlock's non-overridden paragraph -> automatically propagates without losing override!
	_, err = panel.SaveSyncedBlock(ctx, superPr, admin.SyncedBlockInput{
		ID:         heroPattern.ID,
		Title:      "Product Hero Callout",
		Slug:       "product-hero-callout",
		SyncStatus: "synced",
		Blocks: []admin.ContentBlock{
			heroPattern.Blocks[0],
			{ID: "blk_shared_note", Type: "paragraph", Text: "Shared compliance footer v2 (updated upstream)."},
		},
	})
	if err != nil {
		t.Fatalf("SaveSyncedBlock(update): %v", err)
	}
	pageHTMLV2Rec := doREST(nil, http.MethodGet, "https://network.acme.test/pages/enterprise-landing", nil)
	if !strings.Contains(pageHTMLV2Rec.Body.String(), "Custom Enterprise Headline") || !strings.Contains(pageHTMLV2Rec.Body.String(), "Shared compliance footer v2 (updated upstream).") {
		t.Fatalf("expected upstream v2 footer + preserved instance override, got: %s", pageHTMLV2Rec.Body.String())
	}

	detached, okDetach := panel.DetachSyncedBlockInstance("", overrideInstanceBlk)
	if !okDetach || len(detached) != 2 || detached[0].Text != "Custom Enterprise Headline" || detached[0].Attrs["metadata"] != "" {
		t.Fatalf("unexpected DetachSyncedBlockInstance output: ok=%v blocks=%+v", okDetach, detached)
	}

	// 2b. `templateLock: "contentOnly"` on `page`: Editor can edit text, but cannot insert/delete blocks or change heading level
	structuredPage, err := panel.SaveContent(ctx, superPr, "page", "", admin.ContentInput{
		Title:  "Governed Specs Page",
		Slug:   "governed-specs",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{ID: "sec_h", Type: "heading", Level: 2, Text: "Original Specs Heading"},
			{ID: "sec_p", Type: "paragraph", Text: "Original body copy."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(structuredPage): %v", err)
	}
	if _, err := panel.SavePostTypeTemplateLockPolicy(ctx, superPr, admin.PostTypeTemplateLockPolicy{
		PostType:     "page",
		TemplateLock: "contentOnly",
	}); err != nil {
		t.Fatalf("SavePostTypeTemplateLockPolicy: %v", err)
	}

	// Editor updates text only -> succeeds!
	updatedCopy, err := panel.SaveContent(ctx, editorPr, "page", structuredPage.ID, admin.ContentInput{
		Title:  "Governed Specs Page",
		Slug:   "governed-specs",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{ID: "sec_h", Type: "heading", Level: 2, Text: "Refined Specs Heading"},
			{ID: "sec_p", Type: "paragraph", Text: "Refined body copy by editor."},
		},
	})
	if err != nil || updatedCopy.Blocks[0].Text != "Refined Specs Heading" {
		t.Fatalf("expected contentOnly text edit by Editor to succeed, got err=%v", err)
	}

	// Editor tries to insert a 3rd block via REST -> `403 rest_block_locked`!
	lockedRESTRec := doREST(editorPr, http.MethodPatch, "https://network.acme.test/wp-json/wp/v2/pages/"+structuredPage.ID, map[string]any{
		"title": "Governed Specs Page",
		"blocks": []map[string]any{
			{"id": "sec_h", "type": "heading", "level": 2, "text": "Refined Specs Heading"},
			{"id": "sec_p", "type": "paragraph", "text": "Refined body copy by editor."},
			{"id": "extra", "type": "paragraph", "text": "Unauthorized structural block"},
		},
	})
	if lockedRESTRec.Code != http.StatusForbidden || !strings.Contains(lockedRESTRec.Body.String(), "rest_block_locked") {
		t.Fatalf("expected 403 rest_block_locked when Editor inserts block under contentOnly, got %d: %s", lockedRESTRec.Code, lockedRESTRec.Body.String())
	}

	// Per-block `lock.Remove` & `lock.Move` on an unlocked post
	lockedPost, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Legal Disclaimer Post",
		Slug:   "legal-disclaimer-post",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{ID: "intro_p", Type: "paragraph", Text: "Editable intro."},
			admin.WithBlockLock(admin.ContentBlock{ID: "legal_notice", Type: "callout", Tone: "warning", Text: "Mandatory regulatory disclosure."}, admin.BlockLockSpec{Remove: true, Move: true}),
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(lockedPost): %v", err)
	}
	if _, err := panel.SaveContent(ctx, editorPr, "post", lockedPost.ID, admin.ContentInput{
		Title:  "Legal Disclaimer Post",
		Slug:   "legal-disclaimer-post",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{ID: "intro_p", Type: "paragraph", Text: "Deleted legal block!"}},
	}); !errors.Is(err, admin.ErrBlockLockViolation) {
		t.Fatalf("expected ErrBlockLockViolation when Editor deletes remove-locked block, got %v", err)
	}

	// Strict-CSP UI screen `/admin/pattern-overrides`
	currentPr = superPr
	patUIRec := httptest.NewRecorder()
	panel.ServeHTTP(patUIRec, httptest.NewRequest(http.MethodGet, "/admin/pattern-overrides", nil))
	if patUIRec.Code != http.StatusOK || !strings.Contains(patUIRec.Body.String(), "rg-v37-accordion") || strings.Contains(patUIRec.Body.String(), `style="`) {
		t.Fatalf("GET /admin/pattern-overrides failed or violated CSP (%d)", patUIRec.Code)
	}
	patForm := url.Values{
		"_intent":         {"create_override_pattern"},
		"title":           {"Editorial CTA Banner"},
		"slug":            {"editorial-cta-banner"},
		"heading_slot":    {"banner-title"},
		"heading_default": {"Subscribe to Dispatches"},
		"cta_slot":        {"banner-btn"},
		"cta_url":         {"/subscribe"},
		"lock_remove":     {"true"},
	}
	patPostRec := httptest.NewRecorder()
	patPostReq := httptest.NewRequest(http.MethodPost, "/admin/pattern-overrides", strings.NewReader(patForm.Encode()))
	patPostReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	panel.ServeHTTP(patPostRec, patPostReq)
	if patPostRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/pattern-overrides expected 303, got %d", patPostRec.Code)
	}
	if _, ok := panel.GetSyncedBlock("", "editorial-cta-banner"); !ok {
		t.Fatalf("expected editorial-cta-banner created via /admin/pattern-overrides")
	}

	// =========================================================================
	// Suite 3: Multisite Domain Mapping, Canonical Alias Redirects, Per-Site
	// Quotas/Allowlists, `/wp-json/wp/v2/sites` & `wp site` CLI
	// =========================================================================

	// 3a. Non-Super-Admin forbidden on `/wp-json/wp/v2/sites`; Super-Admin provisions `"docs"` via REST
	forbidSitesRec := doREST(editorPr, http.MethodGet, "https://network.acme.test/wp-json/wp/v2/sites", nil)
	if forbidSitesRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on non-super-admin GET /wp/v2/sites, got %d", forbidSitesRec.Code)
	}

	createDocsRec := doREST(superPr, http.MethodPost, "https://network.acme.test/wp-json/wp/v2/sites", map[string]any{
		"slug":                    "docs",
		"title":                   "Acme Documentation Portal",
		"domain":                  "docs.acme.test",
		"domain_aliases":          []string{"www.docs.acme.test", "legacy-docs.acme.test"},
		"canonical_redirect":      true,
		"path":                    "/",
		"admin_email":             "docs-admin@acme.test",
		"storage_quota_mb":        1,
		"max_upload_file_size_kb": 2,
		"allowed_themes":          []string{"aurora-press"},
		"allowed_plugins":         []string{"hello-rawgo"},
	})
	if createDocsRec.Code != http.StatusCreated {
		t.Fatalf("POST /wp/v2/sites = %d: %s", createDocsRec.Code, createDocsRec.Body.String())
	}

	// Provision subdirectory sub-site `"handbook"` via `wp site create`
	cliOut.Reset()
	cliErr.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "site", "create", "--slug=handbook", "--title=Engineering Handbook", "--path=/handbook/"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp site create handbook failed (%d): %s", code, cliErr.String())
	}

	// 3b. Alias domain `GET https://www.docs.acme.test/posts/hello-network?from=alias` -> `301` canonical redirect to `https://docs.acme.test/posts/hello-network?from=alias`!
	aliasGetReq := httptest.NewRequest(http.MethodGet, "https://www.docs.acme.test/posts/hello-network?from=alias", nil)
	aliasGetRec := httptest.NewRecorder()
	currentPr = nil
	pubHandler.ServeHTTP(aliasGetRec, aliasGetReq)
	if aliasGetRec.Code != http.StatusMovedPermanently || aliasGetRec.Header().Get("Location") != "https://docs.acme.test/posts/hello-network?from=alias" {
		t.Fatalf("expected 301 canonical redirect to https://docs.acme.test/posts/hello-network?from=alias, got code=%d loc=%q", aliasGetRec.Code, aliasGetRec.Header().Get("Location"))
	}

	// Alias domain `POST` -> `308 Permanent Redirect` preserving method!
	aliasPostReq := httptest.NewRequest(http.MethodPost, "https://legacy-docs.acme.test/wp-json/webmention/1.0/endpoint", nil)
	aliasPostRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(aliasPostRec, aliasPostReq)
	if aliasPostRec.Code != http.StatusPermanentRedirect || aliasPostRec.Header().Get("Location") != "https://docs.acme.test/wp-json/webmention/1.0/endpoint" {
		t.Fatalf("expected 308 canonical redirect on POST, got code=%d loc=%q", aliasPostRec.Code, aliasPostRec.Header().Get("Location"))
	}

	// Primary custom domain `https://docs.acme.test/` and `/wp-json/wp/v2/posts` resolve directly to `"docs"` tenant!
	docsHomeRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(docsHomeRec, httptest.NewRequest(http.MethodGet, "https://docs.acme.test/", nil))
	if docsHomeRec.Code != http.StatusOK || !strings.Contains(docsHomeRec.Body.String(), "Acme Documentation Portal") {
		t.Fatalf("expected docs custom domain home to render Acme Documentation Portal (%d): %s", docsHomeRec.Code, docsHomeRec.Body.String())
	}

	// Subdirectory site `/handbook/` and `/handbook/wp-json/wp/v2/posts` resolve directly to `"handbook"` tenant!
	hbHomeRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(hbHomeRec, httptest.NewRequest(http.MethodGet, "https://network.acme.test/handbook/", nil))
	if hbHomeRec.Code != http.StatusOK || !strings.Contains(hbHomeRec.Body.String(), "Engineering Handbook") {
		t.Fatalf("expected subdirectory /handbook/ to render Engineering Handbook (%d): %s", hbHomeRec.Code, hbHomeRec.Body.String())
	}
	hbRESTRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(hbRESTRec, httptest.NewRequest(http.MethodGet, "https://network.acme.test/handbook/wp-json/wp/v2/posts", nil))
	if hbRESTRec.Code != http.StatusOK || !strings.Contains(hbRESTRec.Body.String(), "hello-network") {
		t.Fatalf("expected /handbook/wp-json/wp/v2/posts to serve handbook posts (%d): %s", hbRESTRec.Code, hbRESTRec.Body.String())
	}

	// 3c. Per-site `MaxUploadFileSizeKB` (2 KB), `AllowedThemes` (`aurora-press`), and `AllowedPlugins` (`hello-rawgo`) enforcement
	if err := panel.CheckSiteUploadQuota(ctx, "docs", 4096); !errors.Is(err, admin.ErrPayloadTooLarge) {
		t.Fatalf("expected 4 KB upload on docs (2 KB limit) to return ErrPayloadTooLarge, got %v", err)
	}
	if err := panel.CheckSiteUploadQuota(ctx, "docs", 1024); err != nil {
		t.Fatalf("expected 1 KB upload on docs to pass CheckSiteUploadQuota, got %v", err)
	}

	docsAdminPr := &admin.Principal{
		ID:       "usr_docs_admin",
		Name:     "Docs Site Admin",
		Email:    "docs-admin@acme.test",
		TenantID: "docs",
		Roles:    []string{"administrator"},
		// Note: IsSuperAdmin is false — site administrator on `"docs"` sub-site only!
	}
	if _, err := panel.ActivateThemeForTenant(ctx, docsAdminPr, "restricted-noir"); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("expected sub-site admin blocked from non-allowlisted theme restricted-noir, got %v", err)
	}
	if _, err := panel.ActivateThemeForTenant(ctx, docsAdminPr, "aurora-press"); err != nil {
		t.Fatalf("expected sub-site admin allowed to activate allowlisted theme aurora-press, got %v", err)
	}
	if _, err := panel.ActivatePlugin(ctx, docsAdminPr, "enterprise-vault"); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("expected sub-site admin blocked from non-allowlisted plugin enterprise-vault, got %v", err)
	}
	if _, err := panel.ActivatePlugin(ctx, docsAdminPr, "hello-rawgo"); err != nil {
		t.Fatalf("expected sub-site admin allowed to activate allowlisted plugin hello-rawgo, got %v", err)
	}

	// 3d. `wp site domain` CLI & strict-CSP `/admin/network-domains` screen
	cliOut.Reset()
	cliErr.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "site", "domain", "handbook", "--domain=handbook.acme.test", "--aliases=hb.acme.test", "--canonical_redirect=true"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp site domain failed (%d): %s", code, cliErr.String())
	}
	hbSite, okHB := panel.GetNetworkSite("handbook")
	if !okHB || hbSite.Domain != "handbook.acme.test" || !hbSite.CanonicalRedirect {
		t.Fatalf("unexpected handbook site state after wp site domain: %+v", hbSite)
	}

	currentPr = superPr
	netDomRec := httptest.NewRecorder()
	panel.ServeHTTP(netDomRec, httptest.NewRequest(http.MethodGet, "/admin/network-domains", nil))
	if netDomRec.Code != http.StatusOK || !strings.Contains(netDomRec.Body.String(), "rg-v37-table-wrapper") || strings.Contains(netDomRec.Body.String(), `style="`) {
		t.Fatalf("GET /admin/network-domains failed or violated CSP (%d)", netDomRec.Code)
	}
}
