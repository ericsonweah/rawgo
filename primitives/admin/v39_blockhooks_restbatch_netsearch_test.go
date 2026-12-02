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

func TestV39BlockHooksRESTTransportAndNetworkSearchReplace(t *testing.T) {
	ctx := context.Background()

	var currentPr *admin.Principal
	panel, err := admin.New(admin.Config{
		Prefix:      "/admin",
		BrandTitle:  "V39 Network Desk",
		SiteURL:     "https://v39.acme.test",
		CSRFSecret:  []byte("v39-secret-key-32-bytes-minimum!!"),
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
	superPr := &admin.Principal{ID: "usr_v39_super", Name: "Leslie Lamport", Email: "lamport@acme.test", Roles: []string{"administrator"}, IsSuperAdmin: true}
	editorPr := &admin.Principal{ID: "usr_v39_editor", Name: "Desk Editor", Email: "editor@acme.test", Roles: []string{"editor"}}
	currentPr = superPr

	pubHandler := panel.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://v39.acme.test"})
	doREST := func(as *admin.Principal, method, targetURL string, body any, headers map[string]string) *httptest.ResponseRecorder {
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
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		pubHandler.ServeHTTP(rec, req)
		return rec
	}
	adminPost := func(path string, form url.Values) *httptest.ResponseRecorder {
		currentPr = superPr
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, req)
		return rec
	}
	adminGet := func(path string) *httptest.ResponseRecorder {
		currentPr = superPr
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	publish := func(title, slug string, blocks []admin.ContentBlock, fields map[string]any) admin.ContentItem {
		t.Helper()
		it, sErr := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{Title: title, Slug: slug, Status: admin.StatusPublished, Blocks: blocks, Fields: fields})
		if sErr != nil {
			t.Fatalf("SaveContent(%s): %v", slug, sErr)
		}
		return it
	}

	// =========================================================================
	// Suite 1: Block Hooks API — block-type anchors, filters, ignoredHookedBlocks,
	// materialization, `/wp/v2/block-types` `block_hooks` & `/admin/block-hooks`
	// =========================================================================
	if err := panel.RegisterBlockHook(admin.BlockHookSpec{
		ID:          "newsletter-after-heading",
		BlockType:   "core/callout",
		AnchorBlock: "core/heading",
		Position:    "after",
		Contexts:    []string{"pattern", "post_content"},
		Block:       admin.ContentBlock{Type: "callout", Tone: "info", Text: "Subscribe to the dispatch"},
		Mutate: func(blk admin.ContentBlock, hc admin.BlockHookContext) (admin.ContentBlock, bool) {
			if hc.TargetKey == "post:suppressed" {
				return blk, false
			}
			blk.Text += " [" + hc.Kind + "]"
			return blk, true
		},
	}); err != nil {
		t.Fatalf("RegisterBlockHook: %v", err)
	}
	if err := panel.RegisterBlockHook(admin.BlockHookSpec{
		ID:          "part-badge",
		BlockType:   "core/paragraph",
		AnchorBlock: "core/template-part",
		Position:    "firstChild",
		Block:       admin.ContentBlock{Text: "Part badge"},
	}); err != nil {
		t.Fatalf("RegisterBlockHook(part-badge): %v", err)
	}
	partBlocks, changed := panel.ApplyBlockTypeHooks(admin.BlockHookContext{Kind: "template_part", TargetKey: "template_part:footer", Container: "core/template-part"},
		[]admin.ContentBlock{{Type: "paragraph", Text: "Footer copy"}})
	if !changed || len(partBlocks) != 2 || partBlocks[0].Text != "Part badge" {
		t.Fatalf("expected firstChild hook inside template part, got %+v", partBlocks)
	}
	if _, changedPost := panel.ApplyBlockTypeHooks(admin.BlockHookContext{Kind: "post_content", TargetKey: "post:x", Container: "core/template-part"},
		[]admin.ContentBlock{{Type: "paragraph", Text: "x"}}); changedPost {
		t.Fatalf("default contexts must not apply template-part hooks to post content")
	}

	postA := publish("Release Notes", "release-notes", []admin.ContentBlock{
		{Type: "heading", Level: 2, Text: "What shipped"},
		{Type: "paragraph", Text: "Body of the release."},
	}, nil)
	pageA := doREST(nil, http.MethodGet, "https://v39.acme.test/posts/release-notes", nil, nil).Body.String()
	iHead, iHook, iBody := strings.Index(pageA, "What shipped"), strings.Index(pageA, "Subscribe to the dispatch [post_content]"), strings.Index(pageA, "Body of the release.")
	if iHead < 0 || iHook < 0 || iBody < 0 || !(iHead < iHook && iHook < iBody) {
		t.Fatalf("expected hooked callout after heading and before body (%d,%d,%d): %s", iHead, iHook, iBody, pageA)
	}

	// Operator hook via strict-CSP `/admin/block-hooks`: lastChild of core/post-content (opt-in post_content)
	regRec := adminPost("/admin/block-hooks", url.Values{
		"_intent": {"register_block_hook"}, "hooked_block": {"core/paragraph"}, "anchor_block": {"core/post-content"},
		"position": {"last_child"}, "contexts": {"post_content"}, "block_text": {"Thanks for reading."}, "hook_id": {"thanks-footer"},
	})
	if regRec.Code != http.StatusSeeOther || strings.Contains(regRec.Header().Get("Location"), "err=") {
		t.Fatalf("register_block_hook = %d (%s)", regRec.Code, regRec.Header().Get("Location"))
	}
	pageA = doREST(nil, http.MethodGet, "https://v39.acme.test/posts/release-notes", nil, nil).Body.String()
	if strings.Index(pageA, "Thanks for reading.") < strings.Index(pageA, "Body of the release.") {
		t.Fatalf("expected lastChild operator hook after body: %s", pageA)
	}

	// `hooked_block_types` filter adds a separator before headings in post content only.
	panel.SetHookedBlockTypesFilter(func(types []string, position, anchor string, hc admin.BlockHookContext) []string {
		if anchor == "core/heading" && position == "before" && hc.Kind == "post_content" {
			return append(types, "core/separator")
		}
		return types
	})
	pageA = doREST(nil, http.MethodGet, "https://v39.acme.test/posts/release-notes", nil, nil).Body.String()
	if iHr := strings.Index(pageA, "<hr>"); iHr < 0 || iHr > strings.Index(pageA, "What shipped") {
		t.Fatalf("expected filter-added separator before heading: %s", pageA)
	}

	// REST `/wp/v2/block-types` exposes `block_hooks` on hooked block types
	btRec := doREST(superPr, http.MethodGet, "https://v39.acme.test/wp-json/wp/v2/block-types", nil, nil)
	var btList []map[string]any
	if err := json.Unmarshal(btRec.Body.Bytes(), &btList); err != nil {
		t.Fatalf("decode block-types: %v (%s)", err, btRec.Body.String())
	}
	foundCallout, foundPara := false, false
	for _, bt := range btList {
		hooks, _ := bt["block_hooks"].(map[string]any)
		switch bt["name"] {
		case "core/callout":
			foundCallout = hooks["core/heading"] == "after"
		case "core/paragraph":
			foundPara = hooks["core/post-content"] == "lastChild" && hooks["core/template-part"] == "firstChild"
		}
	}
	if !foundCallout || !foundPara {
		t.Fatalf("expected block_hooks on core/callout and core/paragraph in /wp/v2/block-types")
	}

	// Anchor-level `metadata.ignoredHookedBlocks` and target-level ignore
	postB := publish("Quiet Notes", "quiet-notes", []admin.ContentBlock{
		{Type: "heading", Level: 2, Text: "No promo here", Attrs: map[string]string{"metadata_ignoredHookedBlocks": `["core/callout"]`}},
		{Type: "paragraph", Text: "Quiet body."},
	}, nil)
	pageB := doREST(nil, http.MethodGet, "https://v39.acme.test/posts/quiet-notes", nil, nil).Body.String()
	if strings.Contains(pageB, "Subscribe to the dispatch") || !strings.Contains(pageB, "Thanks for reading.") {
		t.Fatalf("anchor ignoredHookedBlocks must suppress only the callout: %s", pageB)
	}
	ignRec := adminPost("/admin/block-hooks", url.Values{"_intent": {"toggle_hook_ignore"}, "target_key": {"post:" + postB.ID}, "hook_ref": {"thanks-footer"}, "ignored": {"1"}})
	if ignRec.Code != http.StatusSeeOther || strings.Contains(ignRec.Header().Get("Location"), "err=") {
		t.Fatalf("toggle_hook_ignore = %d (%s)", ignRec.Code, ignRec.Header().Get("Location"))
	}
	pageB = doREST(nil, http.MethodGet, "https://v39.acme.test/posts/quiet-notes", nil, nil).Body.String()
	if strings.Contains(pageB, "Thanks for reading.") {
		t.Fatalf("target-level ignore must suppress the lastChild hook on %s", postB.ID)
	}

	// Synced patterns are a default hook context (`core/block` container)
	if _, err := panel.SaveSyncedBlock(ctx, superPr, admin.SyncedBlockInput{Title: "Promo", Slug: "promo", SyncStatus: "synced",
		Blocks: []admin.ContentBlock{{Type: "heading", Level: 3, Text: "Pattern heading"}}}); err != nil {
		t.Fatalf("SaveSyncedBlock: %v", err)
	}
	publish("Pattern Host", "pattern-host", []admin.ContentBlock{{Type: "paragraph", Text: `[wp_block id="promo"]`}}, nil)
	pagePat := doREST(nil, http.MethodGet, "https://v39.acme.test/posts/pattern-host", nil, nil).Body.String()
	if !strings.Contains(pagePat, "Subscribe to the dispatch [pattern]") {
		t.Fatalf("expected hooked callout inside synced pattern: %s", pagePat)
	}

	// Save-time materialization is idempotent: hooked blocks render exactly once afterwards.
	_, inserted, err := panel.MaterializeBlockTypeHooksIntoContent(ctx, superPr, "post", postA.ID)
	if err != nil || inserted != 3 {
		t.Fatalf("MaterializeBlockTypeHooksIntoContent = %d, %v (want 3 inserted)", inserted, err)
	}
	stored, _, _ := panel.GetContent("", "post", postA.ID)
	if len(stored.Blocks) != 5 || !strings.Contains(stored.Blocks[1].Attrs["metadata_ignoredHookedBlocks"], "core/callout") {
		t.Fatalf("expected materialized blocks + ignoredHookedBlocks on anchor, got %+v", stored.Blocks)
	}
	pageA = doREST(nil, http.MethodGet, "https://v39.acme.test/posts/release-notes", nil, nil).Body.String()
	if strings.Count(pageA, "Subscribe to the dispatch") != 1 || strings.Count(pageA, "Thanks for reading.") != 1 || strings.Count(pageA, "<hr>") != 1 {
		t.Fatalf("materialized hooks must not duplicate on re-render: %s", pageA)
	}
	panel.SetHookedBlockTypesFilter(nil)

	hooksUI := adminGet("/admin/block-hooks")
	if hooksUI.Code != http.StatusOK || !strings.Contains(hooksUI.Body.String(), `command="--toggle-all"`) || !strings.Contains(hooksUI.Body.String(), "<details><summary><code>core/heading</code>") || strings.Contains(hooksUI.Body.String(), `style="`) {
		t.Fatalf("GET /admin/block-hooks failed or violated CSP (%d)", hooksUI.Code)
	}

	// =========================================================================
	// Suite 2: REST transport — ETag/304, `_envelope`, `_method` override,
	// `/batch/v1` allow_batch, `require-all-valid` & Strict policy
	// =========================================================================
	listRec := doREST(superPr, http.MethodGet, "https://v39.acme.test/wp-json/wp/v2/posts", nil, nil)
	etag := listRec.Header().Get("ETag")
	if listRec.Code != http.StatusOK || etag == "" {
		t.Fatalf("expected 200 + ETag on GET /wp/v2/posts, got %d etag=%q", listRec.Code, etag)
	}
	notMod := doREST(superPr, http.MethodGet, "https://v39.acme.test/wp-json/wp/v2/posts", nil, map[string]string{"If-None-Match": `"other", W/` + etag})
	if notMod.Code != http.StatusNotModified || notMod.Body.Len() != 0 {
		t.Fatalf("expected 304 with empty body for matching If-None-Match, got %d (%d bytes)", notMod.Code, notMod.Body.Len())
	}
	if miss := doREST(superPr, http.MethodGet, "https://v39.acme.test/wp-json/wp/v2/posts", nil, map[string]string{"If-None-Match": `"stale"`}); miss.Code != http.StatusOK {
		t.Fatalf("expected 200 for stale If-None-Match, got %d", miss.Code)
	}

	envRec := doREST(superPr, http.MethodGet, "https://v39.acme.test/wp-json/wp/v2/posts/does-not-exist?_envelope=1", nil, nil)
	var env struct {
		Status int            `json:"status"`
		Body   map[string]any `json:"body"`
	}
	if envRec.Code != http.StatusOK || json.Unmarshal(envRec.Body.Bytes(), &env) != nil || env.Status != http.StatusNotFound || env.Body["code"] == nil {
		t.Fatalf("expected enveloped 404 inside HTTP 200, got %d: %s", envRec.Code, envRec.Body.String())
	}

	ovRec := doREST(superPr, http.MethodPost, "https://v39.acme.test/wp-json/wp/v2/posts/"+postB.ID, map[string]any{"title": "Overridden Title"}, map[string]string{"X-HTTP-Method-Override": "PATCH"})
	if ovRec.Code != http.StatusOK || !strings.Contains(ovRec.Body.String(), "Overridden Title") {
		t.Fatalf("X-HTTP-Method-Override PATCH = %d: %s", ovRec.Code, ovRec.Body.String())
	}

	minOne := 1.0
	if err := panel.RegisterMeta(admin.RegisteredMetaSpec{ObjectType: "post", ObjectSubtype: "post", MetaKey: "difficulty", Type: "string", ShowInREST: true,
		Schema: admin.MetaValueSchema{Enum: []string{"easy", "hard"}, Minimum: &minOne}}); err != nil {
		t.Fatalf("RegisterMeta: %v", err)
	}
	type batchResp struct {
		Failed    any               `json:"failed"`
		Responses []json.RawMessage `json:"responses"`
	}
	doBatch := func(payload map[string]any) (*httptest.ResponseRecorder, batchResp) {
		rec := doREST(superPr, http.MethodPost, "https://v39.acme.test/wp-json/batch/v1", payload, nil)
		var br batchResp
		_ = json.Unmarshal(rec.Body.Bytes(), &br)
		return rec, br
	}
	allValidRec, allValid := doBatch(map[string]any{
		"validation": "require-all-valid",
		"requests": []map[string]any{
			{"method": "POST", "path": "/wp/v2/posts", "body": map[string]any{"title": "Batch Should Not Exist", "status": "draft"}},
			{"method": "POST", "path": "/wp/v2/posts", "body": map[string]any{"title": "Bad", "status": "launched"}},
			{"method": "POST", "path": "/wp/v2/posts", "body": map[string]any{"title": "Bad Meta", "meta": map[string]any{"difficulty": "extreme"}}},
		},
	})
	if allValidRec.Code != http.StatusMultiStatus || allValid.Failed != "validation" || len(allValid.Responses) != 3 ||
		string(allValid.Responses[0]) != "null" || !strings.Contains(string(allValid.Responses[1]), "rest_invalid_param") || !strings.Contains(string(allValid.Responses[2]), "rest_invalid_param") {
		t.Fatalf("require-all-valid must fail validation without executing: %d %s", allValidRec.Code, allValidRec.Body.String())
	}
	for _, it := range panel.ListContent("", "post", "", "") {
		if it.Title == "Batch Should Not Exist" {
			t.Fatalf("require-all-valid executed a sub-request despite validation failure")
		}
	}
	normRec, norm := doBatch(map[string]any{
		"requests": []map[string]any{
			{"method": "POST", "path": "/wp/v2/posts", "body": map[string]any{"title": "Batch Created", "status": "draft"}},
			{"method": "POST", "path": "/wp/v2/settings", "body": map[string]any{"title": "Hijacked"}},
			{"method": "GET", "path": "/wp/v2/types"},
		},
	})
	if normRec.Code != http.StatusMultiStatus || len(norm.Responses) != 3 || !strings.Contains(string(norm.Responses[1]), "rest_batch_not_allowed") ||
		!strings.Contains(string(norm.Responses[0]), "Batch Created") || !strings.Contains(string(norm.Responses[2]), `"status":200`) {
		t.Fatalf("expected allow_batch to block /wp/v2/settings only: %s", normRec.Body.String())
	}
	if badVal, _ := doBatch(map[string]any{"validation": "sometimes", "requests": []map[string]any{{"method": "POST", "path": "/wp/v2/posts"}}}); badVal.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown validation mode, got %d", badVal.Code)
	}
	panel.SetWPRESTBatchPolicy(admin.WPRESTBatchPolicy{Strict: true})
	if strictRec, _ := doBatch(map[string]any{"requests": []map[string]any{{"method": "GET", "path": "/wp/v2/types"}}}); strictRec.Code != http.StatusBadRequest || !strings.Contains(strictRec.Body.String(), "is not one of POST, PUT, PATCH, and DELETE") {
		t.Fatalf("Strict policy must reject GET sub-requests, got %d: %s", strictRec.Code, strictRec.Body.String())
	}
	panel.SetWPRESTBatchPolicy(admin.WPRESTBatchPolicy{})

	// =========================================================================
	// Suite 3: WithSwitchedSite, network search-replace, syndication & UI
	// =========================================================================
	for _, in := range []admin.NetworkSiteInput{
		{Slug: "tokyo", Title: "Tokyo Desk", Domain: "tokyo.acme.test", AdminEmail: "tokyo@acme.test"},
		{Slug: "lisbon", Title: "Lisbon Desk", AdminEmail: "lisbon@acme.test"},
	} {
		if _, err := panel.CreateNetworkSite(ctx, superPr, in); err != nil {
			t.Fatalf("CreateNetworkSite(%s): %v", in.Slug, err)
		}
	}
	if s, ok := panel.ResolveNetworkSiteRef("https://tokyo.acme.test/"); !ok || s.Slug != "tokyo" {
		t.Fatalf("ResolveNetworkSiteRef by URL = %+v, %v", s, ok)
	}

	const oldHost, newHost = "http://old.acme.test", "https://cdn.acme.test"
	mainPost := publish("Main Story", "main-story", []admin.ContentBlock{
		{Type: "paragraph", Text: "Assets live at " + oldHost + "/img.png"},
		{Type: "button", Text: "Buy", URL: oldHost + "/buy"},
	}, map[string]any{
		"cta":    map[string]any{"href": oldHost + "/cta", "weight": 3},
		"config": `{"endpoint":"` + oldHost + `/api","retries":2}`,
	})

	var tokyoPostID, tokyoTermID string
	err = panel.WithSwitchedSite(ctx, superPr, "tokyo", func(sctx context.Context, spr *admin.Principal, site admin.NetworkSite) error {
		if !admin.IsSwitchedSite(sctx) || spr.TenantID != "tokyo" || site.Slug != "tokyo" {
			t.Fatalf("expected switched tokyo scope, got tenant=%q site=%q", spr.TenantID, site.Slug)
		}
		if err := panel.WithSwitchedSite(sctx, spr, "lisbon", func(inner context.Context, lpr *admin.Principal, _ admin.NetworkSite) error {
			if len(admin.SwitchedSiteStack(inner)) != 2 || lpr.TenantID != "lisbon" {
				t.Fatalf("expected nested switch stack depth 2 on lisbon")
			}
			return nil
		}); err != nil {
			return err
		}
		it, err := panel.SaveContent(sctx, spr, "post", "", admin.ContentInput{Title: "Tokyo mirror " + oldHost, Slug: "tokyo-mirror", Status: admin.StatusPublished,
			Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Tokyo-only-marker " + oldHost + "/tokyo"}}})
		if err != nil {
			return err
		}
		tokyoPostID = it.ID
		tm, err := panel.CreateTerm(sctx, spr, "category", "Regional", "regional", "", "Mirrors "+oldHost)
		if err != nil {
			return err
		}
		tokyoTermID = tm.ID
		return nil
	})
	if err != nil {
		t.Fatalf("WithSwitchedSite(tokyo): %v", err)
	}
	if admin.IsSwitchedSite(ctx) {
		t.Fatalf("switch scope must not leak outside the callback")
	}

	if _, err := panel.SearchReplaceNetwork(ctx, editorPr, admin.NetworkSearchReplaceOptions{Old: oldHost, New: newHost, Network: true, DryRun: true}); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-super-admin --network, got %v", err)
	}
	if rootOnly, err := panel.SearchReplaceNetwork(ctx, superPr, admin.NetworkSearchReplaceOptions{Old: "Tokyo-only-marker", New: "x", Sites: []string{"root"}, DryRun: true}); err != nil || rootOnly.TotalReplacements != 0 {
		t.Fatalf("root-site run must not touch tokyo rows: %+v, %v", rootOnly, err)
	}
	dry, err := panel.SearchReplaceNetwork(ctx, superPr, admin.NetworkSearchReplaceOptions{Old: oldHost, New: newHost, Network: true, DryRun: true})
	if err != nil || dry.TotalReplacements < 7 || len(dry.Preview) == 0 || len(dry.Preview[0].BeforeRanges) == 0 {
		t.Fatalf("network dry run = %+v, %v", dry, err)
	}
	if again, _, _ := panel.GetContent("", "post", mainPost.ID); !strings.Contains(again.Blocks[0].Text, oldHost) {
		t.Fatalf("dry run must not mutate content")
	}

	var cliOut, cliErr bytes.Buffer
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "search-replace", oldHost, newHost, "--network", "--skip-columns=guid"}, &cliOut, &cliErr); code != 0 || !strings.Contains(cliOut.String(), "Success: Made") {
		t.Fatalf("wp search-replace --network failed (%d): %s %s", code, cliOut.String(), cliErr.String())
	}
	updated, _, _ := panel.GetContent("", "post", mainPost.ID)
	var cta map[string]any
	switch v := updated.Fields["cta"].(type) {
	case map[string]any:
		cta = v
	case admin.Record:
		cta = v
	}
	var cfg map[string]any
	if !strings.Contains(updated.Blocks[0].Text, newHost) || updated.Blocks[1].URL != newHost+"/buy" || cta["href"] != newHost+"/cta" ||
		json.Unmarshal([]byte(updated.Fields["config"].(string)), &cfg) != nil || cfg["endpoint"] != newHost+"/api" {
		t.Fatalf("expected structural replacement across blocks, nested meta & JSON-in-string, got blocks=%+v fields=%+v", updated.Blocks, updated.Fields)
	}
	tokyoPost, _, _ := panel.GetContent("tokyo", "post", tokyoPostID)
	if !strings.Contains(tokyoPost.Title, newHost) || !strings.Contains(tokyoPost.Blocks[0].Text, newHost) {
		t.Fatalf("expected tokyo post rewritten, got %+v", tokyoPost)
	}
	for _, tm := range panel.ListTerms("tokyo", "category") {
		if tm.ID == tokyoTermID && !strings.Contains(tm.Description, newHost) {
			t.Fatalf("expected tokyo term description rewritten, got %q", tm.Description)
		}
	}

	cliOut.Reset()
	cliErr.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "search-replace", `cdn\.acme\.test/(\w+)`, `assets.acme.test/\1`, "--regex", "--url=tokyo.acme.test", "--dry-run", "--format=json"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp search-replace --regex --url failed (%d): %s", code, cliErr.String())
	}
	var rx admin.NetworkSearchReplaceReport
	if err := json.Unmarshal(cliOut.Bytes(), &rx); err != nil || rx.TotalReplacements == 0 || len(rx.Sites) != 1 || rx.Sites[0] != "tokyo" ||
		len(rx.Preview) == 0 || !strings.Contains(rx.Preview[0].After, "assets.acme.test/") {
		t.Fatalf("expected tokyo-only regex dry run with backreference expansion: %s (%v)", cliOut.String(), err)
	}

	syn, err := panel.SyndicateContentToSites(ctx, superPr, "root", "post", mainPost.ID, []string{"lisbon"}, admin.StatusPublished)
	if err != nil || len(syn) != 1 || !syn[0].Created {
		t.Fatalf("SyndicateContentToSites = %+v, %v", syn, err)
	}
	syn2, err := panel.SyndicateContentToSites(ctx, superPr, "root", "post", mainPost.ID, []string{"lisbon"}, admin.StatusPublished)
	if err != nil || syn2[0].Created || syn2[0].ContentID != syn[0].ContentID {
		t.Fatalf("re-syndication must update in place: %+v, %v", syn2, err)
	}
	lisbonSite := panel.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://v39.acme.test/lisbon", TenantID: "lisbon"})
	lisRec := httptest.NewRecorder()
	lisbonSite.ServeHTTP(lisRec, httptest.NewRequest(http.MethodGet, "https://v39.acme.test/posts/main-story", nil))
	if lisRec.Code != http.StatusOK || !strings.Contains(lisRec.Body.String(), `rel="canonical" href="`+syn[0].CanonicalURL+`"`) || !strings.HasPrefix(syn[0].CanonicalURL, "https://v39.acme.test/") {
		t.Fatalf("expected syndicated copy with canonical to source (%d, %s): %s", lisRec.Code, syn[0].CanonicalURL, lisRec.Body.String())
	}

	srUI := adminGet("/admin/network-search-replace")
	if srUI.Code != http.StatusOK || strings.Contains(srUI.Body.String(), `style="`) {
		t.Fatalf("GET /admin/network-search-replace failed or violated CSP (%d)", srUI.Code)
	}
	dryUI := adminPost("/admin/network-search-replace", url.Values{"_intent": {"dry_run"}, "search": {newHost}, "replace": {"https://edge.acme.test"}, "scope": {"network"}})
	body := dryUI.Body.String()
	if dryUI.Code != http.StatusOK || !strings.Contains(body, `data-rg-sr-ranges="`) || !strings.Contains(body, `command="show-modal" commandfor="rg-v39-sr-confirm"`) ||
		!strings.Contains(body, `<dialog id="rg-v39-sr-confirm"`) || !strings.Contains(body, `autofocus commandfor="rg-v39-sr-confirm" command="close"`) {
		t.Fatalf("dry-run UI missing highlight ranges or confirmation dialog (%d)", dryUI.Code)
	}
	liveUI := adminPost("/admin/network-search-replace", url.Values{"_intent": {"live_run"}, "search": {newHost}, "replace": {"https://edge.acme.test"}, "scope": {"sites"}, "sites": {"lisbon"}})
	if liveUI.Code != http.StatusSeeOther || !strings.Contains(liveUI.Header().Get("Location"), "flash=") {
		t.Fatalf("live_run = %d (%s)", liveUI.Code, liveUI.Header().Get("Location"))
	}
	if lis, _, _ := panel.GetContent("lisbon", "post", syn[0].ContentID); !strings.Contains(lis.Blocks[0].Text, "https://edge.acme.test") {
		t.Fatalf("expected lisbon-only live replacement, got %+v", lis.Blocks)
	}
	if main, _, _ := panel.GetContent("", "post", mainPost.ID); strings.Contains(main.Blocks[0].Text, "edge.acme.test") {
		t.Fatalf("lisbon-scoped live run leaked into the main site")
	}
}
