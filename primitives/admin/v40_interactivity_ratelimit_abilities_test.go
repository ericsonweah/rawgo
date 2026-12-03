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
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV40InteractivityRateLimitsAndAbilities(t *testing.T) {
	ctx := context.Background()

	var currentPr *admin.Principal
	panel, err := admin.New(admin.Config{
		Prefix:      "/admin",
		BrandTitle:  "V40 Agentic Desk",
		SiteURL:     "https://v40.acme.test",
		CSRFSecret:  []byte("v40-secret-key-32-bytes-minimum!!"),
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
	superPr := &admin.Principal{ID: "usr_v40_super", Name: "Grace Hopper", Email: "hopper@acme.test", Roles: []string{"administrator"}, IsSuperAdmin: true}
	editorPr := &admin.Principal{ID: "usr_v40_editor", Name: "Desk Editor", Email: "editor@acme.test", Roles: []string{"editor"}}
	subPr := &admin.Principal{ID: "usr_v40_sub", Name: "Reader", Email: "reader@acme.test", Roles: []string{"subscriber"}}
	currentPr = superPr

	pub := panel.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://v40.acme.test"})
	do := func(as *admin.Principal, method, target string, body any, headers map[string]string, remote string) *httptest.ResponseRecorder {
		prev := currentPr
		currentPr = as
		defer func() { currentPr = prev }()
		var rdr *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, target, rdr)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if remote != "" {
			req.RemoteAddr = remote
		}
		rec := httptest.NewRecorder()
		pub.ServeHTTP(rec, req)
		return rec
	}

	// =========================================================================
	// Suite 1: Interactivity API server-side directives + hydration
	// =========================================================================
	src := `<div data-wp-interactive="acme/cart" data-wp-context='{"open":false,"label":"Cart"}'>` +
		`<button type="button" data-wp-on--click="actions.toggle" data-wp-bind--aria-expanded="context.open">Toggle</button>` +
		`<span class="badge" data-wp-text="state.count">0</span>` +
		`<p class="panel" data-wp-class--is-empty="!state.count" data-wp-bind--hidden="context.open">Panel</p>` +
		`<a data-wp-bind--href="state.link">x</a>` +
		`<ul><template data-wp-each--product="state.products"><li data-wp-text="context.product.name"></li></template></ul>` +
		`<strong data-wp-text="state.total">-</strong>` +
		`</div><div class="untouched" title='a'>keep &amp; stay</div>`
	out, used := admin.ProcessInteractivityDirectives(src, map[string]map[string]any{
		"acme/cart": {
			"count":    3,
			"link":     "javascript:alert(1)",
			"products": []any{map[string]any{"name": "Mug"}, map[string]any{"name": "Tee & Co"}},
			"total":    func() any { return "€42" },
		},
	})
	for _, want := range []string{
		`aria-expanded="false"`,
		`<span class="badge" data-wp-text="state.count">3</span>`,
		`<p class="panel" data-wp-class--is-empty="!state.count" data-wp-bind--hidden="context.open">Panel</p>`,
		`<a data-wp-bind--href="state.link">x</a>`,
		`<template data-wp-each--product="state.products"><li data-wp-text="context.product.name"></li></template><li data-wp-text="context.product.name" data-wp-each-child>Mug</li><li data-wp-text="context.product.name" data-wp-each-child>Tee &amp; Co</li>`,
		`<strong data-wp-text="state.total">€42</strong>`,
		`<div class="untouched" title='a'>keep &amp; stay</div>`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("directive output missing %q:\n%s", want, out)
		}
	}
	if len(used) != 1 || used[0] != "acme/cart" {
		t.Fatalf("expected used namespaces [acme/cart], got %v", used)
	}

	if err := panel.RegisterCustomBlock(admin.CustomBlockSpec{
		Type: "acme_counter", Label: "Counter", Interactive: true,
		Render: func(context.Context, admin.ContentBlock) (string, error) {
			return `<div data-wp-interactive="acme/counter" data-wp-context="{&quot;step&quot;:1}"><span data-wp-text="state.clicks">0</span>` +
				`<button data-wp-on--click="actions.increment" onclick="evil()" style="color:red">Add</button><script>steal()</script></div>`, nil
		},
	}); err != nil {
		t.Fatalf("RegisterCustomBlock: %v", err)
	}
	panel.SetInteractivityState("acme/counter", map[string]any{"clicks": 7, "secret": func() any { return "server-only" }})
	panel.SetInteractivityConfig("acme/counter", map[string]any{"maxClicks": 10})
	if _, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{Title: "Counter", Slug: "counter", Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{Type: "acme_counter"}}}); err != nil {
		t.Fatalf("SaveContent: %v", err)
	}
	page := do(nil, http.MethodGet, "https://v40.acme.test/posts/counter", nil, nil, "").Body.String()
	if !strings.Contains(page, `<span data-wp-text="state.clicks">7</span>`) || !strings.Contains(page, `<button data-wp-on--click="actions.increment" type="button">Add</button>`) ||
		strings.Contains(page, "onclick") || strings.Contains(page, "steal()") || strings.Contains(page, `style="color`) {
		t.Fatalf("interactive block must keep directives, drop scripts/handlers/styles and server-render state: %s", page)
	}
	hydStart := strings.Index(page, `<script type="application/json" id="wp-script-module-data-@wordpress/interactivity">`)
	if hydStart < 0 {
		t.Fatalf("expected hydration data block: %s", page)
	}
	hydJSON := page[hydStart+len(`<script type="application/json" id="wp-script-module-data-@wordpress/interactivity">`):]
	hydJSON = hydJSON[:strings.Index(hydJSON, "</script>")]
	var hyd struct {
		State  map[string]map[string]any `json:"state"`
		Config map[string]map[string]any `json:"config"`
	}
	if err := json.Unmarshal([]byte(hydJSON), &hyd); err != nil || hyd.State["acme/counter"]["clicks"] != float64(7) || hyd.Config["acme/counter"]["maxClicks"] != float64(10) {
		t.Fatalf("unexpected hydration payload %s (%v)", hydJSON, err)
	}
	if _, leaked := hyd.State["acme/counter"]["secret"]; leaked {
		t.Fatalf("derived server-only state must not be serialized")
	}

	// =========================================================================
	// Suite 3 (before rate limits): Abilities API registry, REST, CLI & UI
	// =========================================================================
	if err := panel.RegisterAbilityCategory(admin.AbilityCategorySpec{Slug: "content", Label: "Content", Description: "Editorial helpers."}); err != nil {
		t.Fatalf("RegisterAbilityCategory: %v", err)
	}
	must := func(spec admin.AbilitySpec) {
		t.Helper()
		if err := panel.RegisterAbility(spec); err != nil {
			t.Fatalf("RegisterAbility(%s): %v", spec.Name, err)
		}
	}
	must(admin.AbilitySpec{
		Name: "acme/word-count", Label: "Word Count", Description: "Counts words or characters.", Category: "content", ShowInREST: true,
		Annotations: admin.AbilityAnnotations{ReadOnly: true, Idempotent: true},
		InputSchema: map[string]any{"type": "object", "required": []any{"text"}, "additionalProperties": false, "properties": map[string]any{
			"text": map[string]any{"type": "string", "minLength": 1},
			"unit": map[string]any{"type": "string", "enum": []any{"words", "chars"}, "default": "words"},
		}},
		OutputSchema: map[string]any{"type": "object", "required": []any{"count"}, "properties": map[string]any{"count": map[string]any{"type": "integer"}, "unit": map[string]any{"type": "string"}}},
		Execute: func(_ context.Context, _ *admin.Principal, input any) (any, error) {
			in := input.(map[string]any)
			text, unit := in["text"].(string), in["unit"].(string)
			if unit == "chars" {
				return map[string]any{"count": len([]rune(text)), "unit": unit}, nil
			}
			return map[string]any{"count": len(strings.Fields(text)), "unit": unit}, nil
		},
	})
	must(admin.AbilitySpec{
		Name: "acme/publish-draft", Label: "Publish Draft", Description: "Publishes a draft by ID.", Category: "content", ShowInREST: true,
		Capability:  "publish_posts",
		InputSchema: map[string]any{"type": "object", "required": []any{"id"}, "properties": map[string]any{"id": map[string]any{"type": "string"}}},
		Execute: func(_ context.Context, _ *admin.Principal, input any) (any, error) {
			return map[string]any{"published": input.(map[string]any)["id"]}, nil
		},
	})
	must(admin.AbilitySpec{
		Name: "acme/purge-cache", Label: "Purge Cache", Description: "Purges the page cache.", Category: "content", ShowInREST: true,
		Capability: "manage_options", Annotations: admin.AbilityAnnotations{Destructive: true, Idempotent: true},
		Execute: func(context.Context, *admin.Principal, any) (any, error) { return map[string]any{"purged": true}, nil },
	})
	must(admin.AbilitySpec{
		Name: "acme/slow", Label: "Slow", Description: "Honors its deadline.", Category: "content", ShowInREST: true, Timeout: 20 * time.Millisecond,
		Execute: func(ctx context.Context, _ *admin.Principal, _ any) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	must(admin.AbilitySpec{
		Name: "acme/bad-output", Label: "Bad Output", Description: "Violates its output schema.", Category: "content", ShowInREST: true,
		OutputSchema: map[string]any{"type": "integer"},
		Execute:      func(context.Context, *admin.Principal, any) (any, error) { return "not-a-number", nil },
	})
	must(admin.AbilitySpec{
		Name: "acme/panics", Label: "Panics", Description: "Panics during execution.", Category: "content", ShowInREST: true,
		Execute: func(context.Context, *admin.Principal, any) (any, error) { panic("boom") },
	})
	for _, bad := range []admin.AbilitySpec{
		{Name: "Bad Name", Label: "x", Description: "x", Category: "content", Execute: func(context.Context, *admin.Principal, any) (any, error) { return nil, nil }},
		{Name: "acme/orphan", Label: "x", Description: "x", Category: "missing", Execute: func(context.Context, *admin.Principal, any) (any, error) { return nil, nil }},
		{Name: "acme/word-count", Label: "x", Description: "x", Category: "content", Execute: func(context.Context, *admin.Principal, any) (any, error) { return nil, nil }},
	} {
		if err := panel.RegisterAbility(bad); err == nil {
			t.Fatalf("expected RegisterAbility(%q) to fail", bad.Name)
		}
	}

	base := "https://v40.acme.test/wp-json/wp-abilities/v1"
	if rec := do(nil, http.MethodGet, base+"/abilities", nil, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous abilities listing must be 401, got %d", rec.Code)
	}
	listRec := do(superPr, http.MethodGet, base+"/abilities?category=content", nil, nil, "")
	var list []map[string]any
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil || len(list) != 6 || list[0]["category"] != "content" {
		t.Fatalf("expected 6 content abilities, got %d: %s", len(list), listRec.Body.String())
	}
	if all := do(superPr, http.MethodGet, base+"/abilities", nil, nil, "").Body.String(); !strings.Contains(all, `"core/get-site-info"`) || !strings.Contains(all, `"core/get-environment-info"`) {
		t.Fatalf("expected core abilities in listing: %s", all)
	}
	one := do(superPr, http.MethodGet, base+"/abilities/acme/word-count", nil, nil, "").Body.String()
	if !strings.Contains(one, `"readonly":true`) || !strings.Contains(one, `"input_schema"`) || !strings.Contains(one, `/wp-abilities/v1/abilities/acme/word-count/run`) {
		t.Fatalf("unexpected ability document: %s", one)
	}
	runRec := do(editorPr, http.MethodGet, base+"/abilities/acme/word-count/run?input="+url.QueryEscape(`{"text":"hello brave new world"}`), nil, nil, "")
	if runRec.Code != http.StatusOK || strings.TrimSpace(runRec.Body.String()) != `{"count":4,"unit":"words"}` {
		t.Fatalf("readonly GET run = %d %s", runRec.Code, runRec.Body.String())
	}
	if rec := do(editorPr, http.MethodPost, base+"/abilities/acme/word-count/run", map[string]any{"input": map[string]any{"text": "x"}}, nil, ""); rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("readonly ability must reject POST with 405 + Allow: GET, got %d", rec.Code)
	}
	if rec := do(editorPr, http.MethodGet, base+"/abilities/acme/word-count/run?input="+url.QueryEscape(`{"text":"","extra":1}`), nil, nil, ""); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "ability_invalid_input") {
		t.Fatalf("expected 400 ability_invalid_input, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(subPr, http.MethodPost, base+"/abilities/acme/publish-draft/run", map[string]any{"input": map[string]any{"id": "p1"}}, nil, ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "rest_ability_cannot_execute") {
		t.Fatalf("subscriber must be forbidden, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(editorPr, http.MethodPost, base+"/abilities/acme/publish-draft/run", map[string]any{"input": map[string]any{"id": "p1"}}, nil, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"published":"p1"`) {
		t.Fatalf("editor publish-draft = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(superPr, http.MethodDelete, base+"/abilities/acme/purge-cache/run", nil, nil, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"purged":true`) {
		t.Fatalf("destructive+idempotent ability must run via DELETE, got %d %s", rec.Code, rec.Body.String())
	}
	for name, want := range map[string]string{"acme/slow": "ability_timeout", "acme/bad-output": "ability_invalid_output", "acme/panics": "ability_execution_failed"} {
		rec := do(superPr, http.MethodPost, base+"/abilities/"+name+"/run", nil, nil, "")
		if !strings.Contains(rec.Body.String(), want) || rec.Code < 500 {
			t.Fatalf("%s: expected %s (5xx), got %d %s", name, want, rec.Code, rec.Body.String())
		}
	}
	if rec := do(editorPr, http.MethodGet, base+"/abilities/core/get-user-info/run", nil, nil, ""); !strings.Contains(rec.Body.String(), `"id":"usr_v40_editor"`) {
		t.Fatalf("core/get-user-info = %s", rec.Body.String())
	}
	if rec := do(editorPr, http.MethodGet, base+"/abilities/core/get-environment-info/run", nil, nil, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("core/get-environment-info must require manage_options, got %d", rec.Code)
	}
	if _, err := panel.ExecuteAbility(ctx, superPr, "acme/missing", nil); err == nil {
		t.Fatalf("expected not-found error")
	} else {
		var ae *admin.AbilityError
		if !errors.As(err, &ae) || ae.Status != http.StatusNotFound {
			t.Fatalf("expected *AbilityError 404, got %v", err)
		}
	}
	if root := do(nil, http.MethodGet, "https://v40.acme.test/wp-json/", nil, nil, "").Body.String(); !strings.Contains(root, `"wp-abilities/v1"`) {
		t.Fatalf("REST index must advertise wp-abilities/v1")
	}

	var cliOut, cliErr bytes.Buffer
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "ability", "run", "acme/word-count", `--input={"text":"héllo wörld","unit":"chars"}`}, &cliOut, &cliErr); code != 0 || !strings.Contains(cliOut.String(), `"count": 11`) {
		t.Fatalf("wp ability run = %d %s %s", code, cliOut.String(), cliErr.String())
	}
	cliOut.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"wp", "ability", "list", "--format=json"}, &cliOut, &cliErr); code != 0 || !strings.Contains(cliOut.String(), "acme/purge-cache") {
		t.Fatalf("wp ability list = %d %s", code, cliOut.String())
	}

	adminDo := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		currentPr = superPr
		var req *http.Request
		if form != nil {
			req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			req = httptest.NewRequest(method, path, nil)
		}
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, req)
		return rec
	}
	abUI := adminDo(http.MethodGet, "/admin/abilities", nil)
	if abUI.Code != http.StatusOK || !strings.Contains(abUI.Body.String(), "<details><summary><code>acme/word-count</code>") || strings.Contains(abUI.Body.String(), `style="`) {
		t.Fatalf("GET /admin/abilities failed or violated CSP (%d)", abUI.Code)
	}
	runUI := adminDo(http.MethodPost, "/admin/abilities", url.Values{"ability": {"acme/word-count"}, "input": {`{"text":"one two three"}`}})
	if !strings.Contains(runUI.Body.String(), `role="status"`) || !strings.Contains(runUI.Body.String(), "&#34;count&#34;: 3") {
		t.Fatalf("UI run must render output region: %s", runUI.Body.String())
	}
	if destructive := adminDo(http.MethodPost, "/admin/abilities", url.Values{"ability": {"acme/purge-cache"}}); !strings.Contains(destructive.Body.String(), `role="alert"`) {
		t.Fatalf("destructive ability without confirmation must be refused")
	}

	// =========================================================================
	// Suite 2: Per-route REST rate limits (run last; it throttles the API)
	// =========================================================================
	if err := panel.ConfigureWPRESTRateLimits(admin.WPRESTRateLimitPolicy{
		Enabled:           true,
		TrustedProxyCIDRs: []string{"10.0.0.0/8"},
		Rules: []admin.RESTRateLimitRule{
			{Name: "api-reads", Route: "/wp/v2/*", Methods: []string{"GET"}, Limit: 3, WindowSeconds: 60, ExemptCapability: "manage_options"},
			{Name: "comment-writes", Route: "/wp/v2/comments", Methods: []string{"POST"}, Limit: 2, WindowSeconds: 60, KeyBy: "ip"},
			{Name: "batch", Route: "/batch/v1", Limit: 5, WindowSeconds: 60},
		},
	}); err != nil {
		t.Fatalf("ConfigureWPRESTRateLimits: %v", err)
	}
	if err := panel.ConfigureWPRESTRateLimits(admin.WPRESTRateLimitPolicy{Enabled: true, Rules: []admin.RESTRateLimitRule{{Name: "x", Route: "/", Limit: 0, WindowSeconds: 60}}}); err == nil {
		t.Fatalf("expected validation error for limit 0")
	}
	for i := 0; i < 3; i++ {
		rec := do(editorPr, http.MethodGet, "https://v40.acme.test/wp-json/wp/v2/posts", nil, nil, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("RateLimit"), `"api-reads";r=`+string(rune('2'-i))) {
			t.Fatalf("read %d: expected 200 with RateLimit r=%d, got %d %q", i+1, 2-i, rec.Code, rec.Header().Get("RateLimit"))
		}
	}
	limited := do(editorPr, http.MethodGet, "https://v40.acme.test/wp-json/wp/v2/posts", nil, nil, "")
	if limited.Code != http.StatusTooManyRequests || limited.Header().Get("Retry-After") == "" ||
		!strings.Contains(limited.Body.String(), "rest_too_many_requests") || !strings.Contains(limited.Header().Get("RateLimit-Policy"), `"api-reads";q=3;w=60`) {
		t.Fatalf("expected 429 + Retry-After + RateLimit-Policy, got %d %v %s", limited.Code, limited.Header(), limited.Body.String())
	}
	for i := 0; i < 5; i++ {
		if rec := do(superPr, http.MethodGet, "https://v40.acme.test/wp-json/wp/v2/posts", nil, nil, ""); rec.Code != http.StatusOK {
			t.Fatalf("manage_options principals are exempt, got %d", rec.Code)
		}
	}
	if rec := do(nil, http.MethodGet, "https://v40.acme.test/wp-json/wp/v2/posts", nil, nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("anonymous callers get their own IP bucket, got %d", rec.Code)
	}
	postComment := func(xff string) int {
		return do(nil, http.MethodPost, "https://v40.acme.test/wp-json/wp/v2/comments", map[string]any{"post": "x", "content": "hi"}, map[string]string{"X-Forwarded-For": xff}, "10.1.2.3:4444").Code
	}
	if postComment("203.0.113.9") == http.StatusTooManyRequests || postComment("203.0.113.9") == http.StatusTooManyRequests {
		t.Fatalf("first two comment POSTs from a client must not be throttled")
	}
	if code := postComment("203.0.113.9"); code != http.StatusTooManyRequests {
		t.Fatalf("third comment POST from the same forwarded client must be 429, got %d", code)
	}
	if code := postComment("198.51.100.7"); code == http.StatusTooManyRequests {
		t.Fatalf("a different client behind the trusted proxy must have its own bucket")
	}

	subReqs := make([]map[string]any, 4)
	for i := range subReqs {
		subReqs[i] = map[string]any{"method": "GET", "path": "/wp/v2/types"}
	}
	firstBatch := do(editorPr, http.MethodPost, "https://v40.acme.test/wp-json/batch/v1", map[string]any{"requests": subReqs}, nil, "")
	if firstBatch.Code != http.StatusMultiStatus || strings.Contains(firstBatch.Body.String(), "rest_too_many_requests") {
		t.Fatalf("batch sub-requests must not be re-throttled individually: %d %s", firstBatch.Code, firstBatch.Body.String())
	}
	if second := do(editorPr, http.MethodPost, "https://v40.acme.test/wp-json/batch/v1", map[string]any{"requests": subReqs[:3]}, nil, ""); second.Code != http.StatusTooManyRequests {
		t.Fatalf("batch must cost one token per sub-request (expected 429 on the second batch), got %d", second.Code)
	}
	if usage := panel.RESTRateLimitUsage(10); len(usage) == 0 {
		t.Fatalf("expected live bucket usage")
	}

	rlUI := adminDo(http.MethodGet, "/admin/rest-rate-limits", nil)
	if rlUI.Code != http.StatusOK || !strings.Contains(rlUI.Body.String(), "<meter ") || strings.Contains(rlUI.Body.String(), `style="`) {
		t.Fatalf("GET /admin/rest-rate-limits failed or violated CSP (%d)", rlUI.Code)
	}
	addRule := adminDo(http.MethodPost, "/admin/rest-rate-limits", url.Values{"_intent": {"add_rule"}, "name": {"search"}, "route": {"/wp/v2/search"}, "limit": {"30"}, "window_seconds": {"60"}, "key_by": {"ip"}})
	if addRule.Code != http.StatusSeeOther || strings.Contains(addRule.Header().Get("Location"), "err=") {
		t.Fatalf("add_rule = %d %s", addRule.Code, addRule.Header().Get("Location"))
	}
	if pol := panel.GetWPRESTRateLimitPolicy(); len(pol.Rules) != 4 || !pol.Enabled {
		t.Fatalf("expected persisted policy with 4 rules, got %+v", pol)
	}
}
