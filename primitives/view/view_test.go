package view_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/view"
)

func TestViewEngineEscapingLayoutsFragmentsAndFingerprintedAssets(t *testing.T) {
	assets := view.NewAssetManager("/assets")
	eng := view.NewEngine(assets, nil)

	eng.SetLayout(`<!DOCTYPE html>
<html lang="en">
<head>
  <title>{{.Title}}</title>
  <link rel="stylesheet" href="{{asset "rawgo.css"}}">
</head>
<body>
  <main>{{template "content" .}}</main>
  <script src="{{asset "rawgo.js"}}" defer></script>
</body>
</html>`)

	eng.RegisterPartial("alert_badge", `<span class="badge">{{.}}</span>`)

	err := eng.RegisterPage("incidents/new", `
<form method="POST" action="/incidents">
  {{csrfField .CSRFToken}}
  {{methodField "POST"}}
  <div class="field">
    <label for="title">Incident Title</label>
    <input type="text" id="title" name="title" value="{{oldValue .Old "title" ""}}" {{ariaInvalid .Errors "title"}}>
    {{if hasError .Errors "title"}}
      <div class="error-msg server-error">{{fieldError .Errors "title"}}</div>
    {{end}}
  </div>
  {{block "summary_fragment" .}}
    <div id="summary">{{template "alert_badge" .Title}}</div>
  {{end}}
</form>`)
	if err != nil {
		t.Fatalf("RegisterPage: %v", err)
	}

	// 1. Full page render escapes XSS payloads in Title, CSRFToken, and Old input
	pd := view.PageData{
		Title:     `<script>alert("xss")</script>`,
		CSRFToken: `tok"><script>evil()</script>`,
		Errors:    map[string][]string{"title": {"Incident Title is required."}},
		Old:       map[string]string{"title": `"><img src=x onerror=alert(1)>`},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/incidents/new", nil)
	if err := eng.Render(rec, req, http.StatusUnprocessableEntity, "incidents/new", pd); err != nil {
		t.Fatalf("Render: %v", err)
	}
	body := rec.Body.String()
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422", rec.Code)
	}
	if strings.Contains(body, `<script>alert("xss")</script>`) || strings.Contains(body, `<img src=x`) {
		t.Fatalf("XSS payload was not escaped in rendered HTML:\n%s", body)
	}
	if !strings.Contains(body, `aria-invalid="true"`) || !strings.Contains(body, "Incident Title is required.") {
		t.Errorf("missing error message or aria-invalid in body:\n%s", body)
	}

	// 2. Fragment render via X-RawGo-Fragment renders only the requested block
	fragReq := httptest.NewRequest(http.MethodGet, "/incidents/new", nil)
	fragReq.Header.Set("X-RawGo-Fragment", "summary_fragment")
	fragRec := httptest.NewRecorder()
	if err := eng.Render(fragRec, fragReq, http.StatusOK, "incidents/new", pd); err != nil {
		t.Fatalf("Render fragment: %v", err)
	}
	if strings.Contains(fragRec.Body.String(), "<!DOCTYPE html>") || !strings.Contains(fragRec.Body.String(), `<div id="summary">`) {
		t.Errorf("unexpected fragment output: %s", fragRec.Body.String())
	}

	// 3. Fingerprinted asset serving + ETag 304 + path traversal rejection
	cssPath := assets.Path("rawgo.css")
	if !strings.HasPrefix(cssPath, "/assets/rawgo.") || !strings.HasSuffix(cssPath, ".css") {
		t.Fatalf("unexpected fingerprinted css path: %s", cssPath)
	}
	cssRec := httptest.NewRecorder()
	assets.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, cssPath, nil))
	if cssRec.Code != http.StatusOK || !strings.Contains(cssRec.Body.String(), ":user-invalid") {
		t.Fatalf("asset GET status=%d", cssRec.Code)
	}
	etag := cssRec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header on asset response")
	}

	// Conditional GET with If-None-Match returns 304
	condReq := httptest.NewRequest(http.MethodGet, cssPath, nil)
	condReq.Header.Set("If-None-Match", etag)
	condRec := httptest.NewRecorder()
	assets.ServeHTTP(condRec, condReq)
	if condRec.Code != http.StatusNotModified {
		t.Errorf("If-None-Match status = %d, want 304", condRec.Code)
	}

	// Path traversal on asset server is rejected
	travRec := httptest.NewRecorder()
	assets.ServeHTTP(travRec, httptest.NewRequest(http.MethodGet, "/assets/../go.mod", nil))
	if travRec.Code != http.StatusForbidden && travRec.Code != http.StatusNotFound {
		t.Errorf("traversal status = %d, want 403 or 404", travRec.Code)
	}

	// Built-in JS includes progressive fragment swap and View Transitions support
	jsPath := assets.Path("rawgo.js")
	jsRec := httptest.NewRecorder()
	assets.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, jsPath, nil))
	if jsRec.Code != http.StatusOK || !strings.Contains(jsRec.Body.String(), "startViewTransition") || !strings.Contains(jsRec.Body.String(), "data-raw-form") {
		t.Errorf("rawgo.js missing progressive fragment swap runtime")
	}
}

func TestReactiveIsomorphicStateImportMapAndModuleDirHandler(t *testing.T) {
	// 1. StateSerializer contract: escapes <, U+2028, U+2029 and strips prototype-pollution keys
	scriptHTML, err := view.ReactiveStateScript(
		map[string]any{
			"xss":       "</script><script>alert(1)</script>",
			"__proto__": "polluted",
		},
		map[string]any{
			"totalIncidents":    3,
			"criticalIncidents": 1,
		},
		[]view.HydrationBoundary{
			{
				ID:     "incident-table-island",
				Policy: "visible",
				Props:  map[string]any{"pageSize": 20},
			},
		},
		"rawgo-test-v1",
	)
	if err != nil {
		t.Fatalf("ReactiveStateScript: %v", err)
	}
	str := string(scriptHTML)
	if strings.Contains(str, "</script><script>") {
		t.Fatalf("ReactiveStateScript failed to escape </script>: %s", str)
	}
	if !strings.Contains(str, `id="__RAWNODE_STATE__"`) || !strings.Contains(str, `"totalIncidents":3`) || !strings.Contains(str, `"incident-table-island"`) {
		t.Errorf("unexpected ReactiveStateScript output: %s", str)
	}
	if strings.Contains(str, "__proto__") {
		t.Errorf("expected __proto__ key to be stripped: %s", str)
	}

	// 2. ImportMap & CSP SHA-256 hash
	im := string(view.ReactiveImportMap("/reactive"))
	if !strings.Contains(im, `"@rawgo/reactive":"/reactive/index.js"`) || !strings.Contains(im, `"@rawgo/reactive/reactivity":"/reactive/libs/reactivity.js"`) {
		t.Errorf("unexpected importmap: %s", im)
	}
	cspHash := view.ReactiveImportMapCSPHash("/reactive")
	if !strings.HasPrefix(cspHash, "'sha256-") {
		t.Errorf("unexpected CSP hash: %s", cspHash)
	}

	// 3. NewModuleDirHandler serves .js with ETag/304 and blocks path traversal & hidden files
	modDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(modDir, "index.js"), []byte("export const version = '2.1.0';\n"), 0o600)
	_ = os.WriteFile(filepath.Join(modDir, ".secret.js"), []byte("secret"), 0o600)

	h := view.NewModuleDirHandler(modDir, "/reactive")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/reactive/index.js", nil))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("GET /reactive/index.js status=%d content-type=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Conditional ETag 304
	condReq := httptest.NewRequest(http.MethodGet, "/reactive/index.js", nil)
	condReq.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	condRec := httptest.NewRecorder()
	h.ServeHTTP(condRec, condReq)
	if condRec.Code != http.StatusNotModified {
		t.Errorf("expected 304 Not Modified, got %d", condRec.Code)
	}

	// Traversal & dotfile blocked with 403
	for _, bad := range []string{"/reactive/../index.js", "/reactive/.secret.js"} {
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, bad, nil))
		if badRec.Code != http.StatusForbidden {
			t.Errorf("GET %s status=%d, want 403", bad, badRec.Code)
		}
	}
}

func TestIsomorphicBladeEngineGrammarDirectivesComponentsAndLayouts(t *testing.T) {
	assets := view.NewAssetManager("/assets")
	eng := view.NewEngine(assets, nil)

	// Custom directive matching VanillaBlade.directive('upper', ...)
	eng.Directive("upper", func(args string, eval func(expr string) (any, error)) (string, error) {
		v, err := eval(args)
		if err != nil {
			return "", err
		}
		return strings.ToUpper(strings.TrimSpace(v.(string))), nil
	})

	// 1. Quotes & braces inside interpolation, raw {!! !!}, comments {{-- --}}, escapes @@ and @{{
	ctx := map[string]any{
		"name":  "Blade",
		"user":  map[string]any{"isAdmin": true, "name": "O'Conner"},
		"items": []string{"A", "B", "C"},
		"empty": []string{},
		"html":  "<strong>Bold</strong>",
		"count": 5,
		"role":  "editor",
	}

	out, err := eng.RenderBladeString(`{{-- comment --}}Hello {{ $name }} | {{ "{ }" }} | {!! $html !!} | @@admin | @{{ raw }} | alice@ops.rawgo.local | @upper($name)`, ctx)
	if err != nil {
		t.Fatalf("RenderBladeString basic: %v", err)
	}
	if !strings.Contains(out, "Hello Blade") ||
		!strings.Contains(out, "| { } |") ||
		!strings.Contains(out, "| <strong>Bold</strong> |") ||
		!strings.Contains(out, "| @admin |") ||
		!strings.Contains(out, "| {{ raw }} |") ||
		!strings.Contains(out, "alice@ops.rawgo.local") ||
		!strings.Contains(out, "| BLADE") ||
		strings.Contains(out, "comment") {
		t.Fatalf("unexpected basic Blade output: %s", out)
	}

	// Default interpolation escapes HTML
	escapedOut, err := eng.RenderBladeString(`{{ $html }}`, ctx)
	if err != nil {
		t.Fatalf("RenderBladeString escape: %v", err)
	}
	if escapedOut != "&lt;strong&gt;Bold&lt;/strong&gt;" {
		t.Fatalf("expected escaped HTML, got %q", escapedOut)
	}

	// 2. Control structures: @if/@elseif/@else, @unless, @isset, @empty, @switch/@case, @foreach ($loop), @forelse
	ctrlTpl := `
@if(user->isAdmin && count > 2) Admin @else Guest @endif
|@unless(count > 10) UnderTen @endunless
|@isset($user.name) HasName @endisset
|@empty($empty) IsEmpty @endempty
|@switch($role)@case('admin') RoleAdmin @break@case('editor') RoleEditor @break@default RoleOther @endswitch
|@foreach($items as $idx => $item){{ $loop.iteration }}:{{ $idx }}={{ $item }}{{ $loop.last ? '' : ',' }}@endforeach
|@forelse($empty as $x){{ $x }}@empty NoItems @endforelse`

	ctrlOut, err := eng.RenderBladeString(ctrlTpl, ctx)
	if err != nil {
		t.Fatalf("RenderBladeString control flow: %v", err)
	}
	compact := strings.ReplaceAll(strings.ReplaceAll(ctrlOut, "\n", ""), " ", "")
	wantCompact := "Admin|UnderTen|HasName|IsEmpty|RoleEditor|1:0=A,2:1=B,3:2=C|NoItems"
	if compact != wantCompact {
		t.Fatalf("control flow output = %q, want %q", compact, wantCompact)
	}

	// 3. Components (<x-alert>, <x-slot>), @props, $attributes.merge, @class, @style, @island, @once, @verbatim, @macro/@call
	eng.RegisterComponent("alert", `
@props(['type' => 'info', 'dismissible' => false])
<div {{ $attributes->merge(['class' => 'alert alert-' + $type]) }}>
  @hasslot('title')<h4>{{ $title }}</h4>@endhasslot
  <div class="body">{{ $slot }}</div>
</div>`)

	compTpl := `
<x-alert type="danger" id="main-alert" class="mb-4">
  <x-slot name="title">Critical Alert</x-slot>
  Database replica lag detected.
</x-alert>
<span @class(['badge', 'badge-danger' => user.isAdmin, 'hidden' => false]) @style(['font-weight: bold' => true, 'display: none' => false])>Tag</span>
@island('metrics-widget').fallback('<span>Loading...</span>')
@macro('pill', '$label')<em class="pill">{{ $label }}</em>@endmacro
@call(pill('P1'))
@verbatim{{ untouched }}@endverbatim`

	compOut, err := eng.RenderBladeString(compTpl, ctx)
	if err != nil {
		t.Fatalf("RenderBladeString components: %v", err)
	}
	for _, snippet := range []string{
		`class="alert alert-danger mb-4"`,
		`id="main-alert"`,
		`<h4>Critical Alert</h4>`,
		`<div class="body">Database replica lag detected.</div>`,
		`class="badge badge-danger"`,
		`style="font-weight: bold"`,
		`<div data-rn-island="metrics-widget"><span>Loading...</span></div>`,
		`<em class="pill">P1</em>`,
		`{{ untouched }}`,
	} {
		if !strings.Contains(compOut, snippet) {
			t.Errorf("missing expected snippet %q in component output:\n%s", snippet, compOut)
		}
	}

	// 4. Layouts (@extends, @section, @yield, @parent, @push, @stack) + Forms (@csrf, @method, @error) + X-RawGo-Fragment
	eng.RegisterLayout("layouts.app", `<!DOCTYPE html>
<html>
<head>
  <title>@yield('title', 'Default Title')</title>
  @stack('head')
</head>
<body>
  <aside>@section('sidebar')ParentSidebar@show</aside>
  <main>@yield('content')</main>
</body>
</html>`)

	err = eng.RegisterPage("blade/incidents", `
@extends('layouts.app')
@section('title', $Title)
@push('head')
<meta name="x-blade" content="ready">
@endpush
@section('sidebar')
@parent + ChildSidebar
@endsection
@section('content')
<form method="POST" action="/incidents">
  @csrf
  @method('PATCH')
  <input type="text" name="title" value="{{ old('title', '') }}" {{ ariaInvalid('title') }}>
  @error('title')
    <span class="err">{{ $message }}</span>
  @enderror
  @fragment('TableFragment')
    <div id="only-frag">Fragment Payload: {{ $Title }}</div>
  @endfragment
</form>
@endsection`)
	if err != nil {
		t.Fatalf("RegisterPage blade/incidents: %v", err)
	}

	pd := view.PageData{
		Title:     "OpsBoard <Blade>",
		CSRFToken: "tok-123",
		Errors:    map[string][]string{"title": {"Title is too short"}},
		Old:       map[string]string{"title": "Bad"},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/blade/incidents", nil)
	if err := eng.Render(rec, req, http.StatusOK, "blade/incidents", pd); err != nil {
		t.Fatalf("Render blade/incidents: %v", err)
	}
	fullHTML := rec.Body.String()
	for _, want := range []string{
		`<title>OpsBoard &lt;Blade&gt;</title>`,
		`<meta name="x-blade" content="ready">`,
		`ParentSidebar + ChildSidebar`,
		`<input type="hidden" name="_csrf" value="tok-123">`,
		`<input type="hidden" name="_method" value="PATCH">`,
		`value="Bad"`,
		`aria-invalid="true"`,
		`<span class="err">Title is too short</span>`,
	} {
		if !strings.Contains(fullHTML, want) {
			t.Errorf("missing %q in rendered Blade layout page:\n%s", want, fullHTML)
		}
	}

	// Fragment swap via X-RawGo-Fragment
	fragReq := httptest.NewRequest(http.MethodGet, "/blade/incidents", nil)
	fragReq.Header.Set("X-RawGo-Fragment", "TableFragment")
	fragRec := httptest.NewRecorder()
	if err := eng.Render(fragRec, fragReq, http.StatusOK, "blade/incidents", pd); err != nil {
		t.Fatalf("Render Blade fragment: %v", err)
	}
	if strings.Contains(fragRec.Body.String(), "<!DOCTYPE html>") || !strings.Contains(fragRec.Body.String(), `<div id="only-frag">Fragment Payload: OpsBoard &lt;Blade&gt;</div>`) {
		t.Errorf("unexpected Blade fragment output: %s", fragRec.Body.String())
	}
}

func TestBladeLiveDirectivesAndFragmentRender(t *testing.T) {
	assets := view.NewAssetManager("/assets")
	eng := view.NewEngine(assets, nil)
	eng.RegisterPartial("layouts/app", `<!DOCTYPE html><html><body>@yield('content')</body></html>`)
	eng.RegisterPartial("live/counter", `<div class="counter-box">Count: <strong>{{ $count }}</strong></div>`)

	eng.SetLiveMounter(func(ctx context.Context, name string, props map[string]any) (string, error) {
		count := 0
		if v, ok := props["start"].(int); ok {
			count = v
		}
		frag, err := eng.RenderBladeFragment("live/counter", map[string]any{"count": count})
		if err != nil {
			return "", err
		}
		return `<div raw-live="` + name + `" data-rn-component-id="lw-1" raw-snapshot="{}" raw-signature="sig-1">` + frag + `</div>`, nil
	})

	if err := eng.RegisterPage("blade/live-demo", `
@extends('layouts.app')
@section('content')
@live('counter', ['start' => 7])
@livewire('counter', ['start' => 9])
<x-live:counter :start="11" />
<span @entangle('severityFilter')></span>
<span @entangle('liveCount', true)></span>
@endsection
`); err != nil {
		t.Fatalf("RegisterPage blade/live-demo: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/blade/live-demo", nil)
	if err := eng.Render(rec, req, http.StatusOK, "blade/live-demo", view.PageData{Title: "Live Demo"}); err != nil {
		t.Fatalf("Render blade/live-demo: %v", err)
	}
	out := rec.Body.String()
	for _, want := range []string{
		`raw-live="counter"`,
		`Count: <strong>7</strong>`,
		`Count: <strong>9</strong>`,
		`Count: <strong>11</strong>`,
		`raw:entangle="severityFilter" data-rn-signal="severityFilter"`,
		`raw:entangle.live="liveCount" data-rn-signal="liveCount"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in @live rendered output:\n%s", want, out)
		}
	}
}

func TestBladeSDSPAModeAndPersistDirectives(t *testing.T) {
	assets := view.NewAssetManager("/assets")
	eng := view.NewEngine(assets, nil)
	eng.SetLayout(`<!DOCTYPE html>
<html lang="en" @sdspa>
<body>
  @persist('global-nav')
    <nav><a href="/dashboard" @navigate('hover')>Dashboard</a></nav>
  @endpersist
  <main @spaOutlet>@yield('content')</main>
</body>
</html>`)

	if err := eng.RegisterPage("spa/home", `
@section('content')
  <h1>{{ $Title }}</h1>
  <a href="/incidents/new" @navigate>New Incident</a>
  <a href="/incidents?tab=open" @navigate('replace') @prefetch>Open Tab</a>
@endsection
`); err != nil {
		t.Fatalf("RegisterPage spa/home: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/dashboard?filter=active", nil)
	req.Header.Set("X-RawGo-SPA", "1")
	rec := httptest.NewRecorder()
	if err := eng.Render(rec, req, http.StatusOK, "spa/home", view.PageData{Title: "SDSPA Control Center"}); err != nil {
		t.Fatalf("Render spa/home: %v", err)
	}

	if gotURL := rec.Header().Get("X-RawGo-SPA-URL"); gotURL != "/dashboard?filter=active" {
		t.Fatalf("expected X-RawGo-SPA-URL=/dashboard?filter=active, got %q", gotURL)
	}
	if gotTitle := rec.Header().Get("X-RawGo-SPA-Title"); gotTitle != "SDSPA Control Center" {
		t.Fatalf("expected X-RawGo-SPA-Title=SDSPA Control Center, got %q", gotTitle)
	}
	if gotVary := rec.Header().Get("Vary"); !strings.Contains(gotVary, "X-RawGo-SPA") {
		t.Fatalf("expected Vary header to include X-RawGo-SPA, got %q", gotVary)
	}

	out := rec.Body.String()
	for _, want := range []string{
		`data-raw-spa="true" data-rawgo-live-ws="/ws/live"`,
		`<div id="raw-persist-global-nav" data-rn-key="raw-persist-global-nav" data-rn-permanent="global-nav" raw:permanent="global-nav">`,
		`<a href="/dashboard" raw:navigate.hover>Dashboard</a>`,
		`<main data-raw-spa-outlet="main">`,
		`<h1>SDSPA Control Center</h1>`,
		`<a href="/incidents/new" raw:navigate>New Incident</a>`,
		`<a href="/incidents?tab=open" raw:navigate.replace raw:prefetch>Open Tab</a>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in SDSPA rendered output:\n%s", want, out)
		}
	}
}

func TestUniversalViewBundleAndFrontendImportMap(t *testing.T) {
	importMap := string(view.FrontendImportMap("/_frontend"))
	for _, want := range []string{
		`"@rawgo/frontend":"/_frontend/index.js"`,
		`"@rawgo/reactive":"/_frontend/reactive/index.js"`,
		`"@rawgo/view":"/_frontend/view/universal/index.js"`,
		`"@rawgo/live":"/_frontend/live/browser/index.js"`,
		`"@rawgo/events":"/_frontend/events/browser/index.js"`,
		`"@rawgo/editor":"/_frontend/editor/index.js"`,
		`"@rawgo/highlighter":"/_frontend/highlighter/index.js"`,
		`"@rawgo/ws-client":"/_frontend/ws-client/index.js"`,
		`"#ws":"/_frontend/ws-client/index.js"`,
		`"#reactivity":"/_frontend/reactive/libs/reactivity.js"`,
		`"#directives":"/_frontend/reactive/directives/directives.js"`,
		`"#create-cache":"/_frontend/reactive/libs/create-cache.js"`,
		`"#cache-observer":"/_frontend/reactive/libs/cache-observer.js"`,
		`"#offline-queue":"/_frontend/reactive/libs/offline-queue.js"`,
		`"#persistenceidb":"/_frontend/reactive/libs/persistenceidb.js"`,
		`"#reactive-live-dom":"/_frontend/reactive/live/rawnode-live-dom.js"`,
	} {
		if !strings.Contains(importMap, want) {
			t.Fatalf("FrontendImportMap missing %s in %s", want, importMap)
		}
	}
	if hash := view.FrontendImportMapCSPHash("/_frontend"); !strings.HasPrefix(hash, "'sha256-") {
		t.Fatalf("unexpected FrontendImportMapCSPHash: %s", hash)
	}

	scripts, err := view.RenderUniversalViewScripts(view.UniversalViewDescriptor{
		ID:           "ops-summary",
		View:         "dashboard/ops-summary",
		RootSelector: "#ops-summary-root",
		BuildID:      "rawgo-build-1",
		Islands: []view.UniversalIslandDeclaration{
			{
				Name:     "metrics-counter",
				Module:   "/_frontend/islands/metrics.js",
				Strategy: "visible",
			},
		},
	}, map[string]any{
		"count":  42,
		"status": "<healthy>",
	})
	if err != nil {
		t.Fatalf("RenderUniversalViewScripts failed: %v", err)
	}
	rendered := string(scripts)
	for _, want := range []string{
		`data-rn-universal-state="ops-summary"`,
		`data-rawgo-universal-state="ops-summary"`,
		`data-rn-universal-view="ops-summary"`,
		`data-rawgo-universal-view="ops-summary"`,
		`\u003chealthy>`,
		`"integrity":{"descriptor":"`,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected %q in rendered UniversalViewScripts:\n%s", want, rendered)
		}
	}

	textMarker := string(view.UniversalMarkerText(0, "42 <active>"))
	if textMarker != "<!--rv:t:0-->42 &lt;active&gt;<!--/rv:t:0-->" {
		t.Fatalf("unexpected UniversalMarkerText: %s", textMarker)
	}
}

func TestBladeLiveQueryDirectivesAndComponentTags(t *testing.T) {
	eng := view.NewEngine(nil, nil)
	var mountedCalls []struct {
		name  string
		props map[string]any
	}
	eng.SetLiveMounter(func(_ context.Context, name string, props map[string]any) (string, error) {
		copied := make(map[string]any, len(props))
		for k, v := range props {
			copied[k] = v
		}
		mountedCalls = append(mountedCalls, struct {
			name  string
			props map[string]any
		}{name: name, props: copied})
		viewName, _ := props["view"].(string)
		table, _ := props["table"].(string)
		return `<div raw-live="live-query" data-view="` + viewName + `" data-table="` + table + `">mounted</div>`, nil
	})

	src := strings.Join([]string{
		`@liveQuery('partials.active-workspaces', ['table' => 'workspaces', 'order_by' => 'name'])`,
		`<x-live-query view="partials.tickets" table="tickets" order-by="priority" :limit="10" />`,
		`<x-live:query view="partials.audit" table="audit_logs" />`,
	}, "\n")
	out, err := eng.RenderBladeFragment(src, map[string]any{})
	if err != nil {
		t.Fatalf("RenderBladeFragment failed: %v", err)
	}
	if len(mountedCalls) != 3 {
		t.Fatalf("expected 3 live-query mount calls, got %d (%+v)", len(mountedCalls), mountedCalls)
	}
	if mountedCalls[0].name != "live-query" || mountedCalls[0].props["view"] != "partials.active-workspaces" || mountedCalls[0].props["table"] != "workspaces" {
		t.Fatalf("unexpected first liveQuery mount call: %+v", mountedCalls[0])
	}
	if mountedCalls[1].name != "live-query" || mountedCalls[1].props["view"] != "partials.tickets" || mountedCalls[1].props["table"] != "tickets" || mountedCalls[1].props["order-by"] != "priority" {
		t.Fatalf("unexpected second <x-live-query> mount call: %+v", mountedCalls[1])
	}
	if mountedCalls[2].name != "live-query" || mountedCalls[2].props["view"] != "partials.audit" || mountedCalls[2].props["table"] != "audit_logs" {
		t.Fatalf("unexpected third <x-live:query> mount call: %+v", mountedCalls[2])
	}
	if !strings.Contains(out, `data-view="partials.active-workspaces"`) || !strings.Contains(out, `data-table="tickets"`) {
		t.Fatalf("unexpected rendered output:\n%s", out)
	}
	if !strings.Contains(view.BuiltinReactiveBootJS, "raw:live:query-delta") {
		t.Fatalf("expected BuiltinReactiveBootJS to dispatch raw:live:query-delta on liveQueryDelta patches")
	}
}

func TestBladePresenceAndCRDTDirectivesInlineBlockAndComponents(t *testing.T) {
	eng := view.NewEngine(nil, nil)
	var mountedCalls []struct {
		name  string
		props map[string]any
	}
	eng.SetLiveMounter(func(_ context.Context, name string, props map[string]any) (string, error) {
		copied := make(map[string]any, len(props))
		for k, v := range props {
			copied[k] = v
		}
		mountedCalls = append(mountedCalls, struct {
			name  string
			props map[string]any
		}{name: name, props: copied})
		ch, _ := props["channel"].(string)
		doc, _ := props["doc"].(string)
		return `<div raw-live="` + name + `" data-channel="` + ch + `" data-doc="` + doc + `">mounted</div>`, nil
	})

	src := strings.Join([]string{
		`@presence('design-room', ['name' => 'Alice', 'role' => 'architect'])`,
		`@presence('ops-room')`,
		`  <div class="custom-presence">{{ $online_count }} online</div>`,
		`@endpresence`,
		`@crdt('design-room', 'spec-v1', ['type' => 'counter', 'name' => 'Bob'])`,
		`@crdt('ops-room', 'runbook-v2')`,
		`  <section class="custom-crdt">{{ $doc }}</section>`,
		`@endcrdt`,
		`<x-presence channel="qa-room" name="Charlie" />`,
		`<x-crdt channel="qa-room" doc="checklist">{{ $doc_counter }}</x-crdt>`,
	}, "\n")

	out, err := eng.RenderBladeFragment(src, map[string]any{})
	if err != nil {
		t.Fatalf("RenderBladeFragment failed: %v", err)
	}
	if len(mountedCalls) != 6 {
		t.Fatalf("expected 6 live mount calls, got %d (%+v)", len(mountedCalls), mountedCalls)
	}

	// 1. Inline @presence('design-room', [...])
	if mountedCalls[0].name != "presence" || mountedCalls[0].props["channel"] != "design-room" || mountedCalls[0].props["name"] != "Alice" {
		t.Fatalf("unexpected inline @presence call: %+v", mountedCalls[0])
	}
	// 2. Block @presence('ops-room') ... @endpresence preserves raw inner Blade template
	if mountedCalls[1].name != "presence" || mountedCalls[1].props["channel"] != "ops-room" || mountedCalls[1].props["template"] != `<div class="custom-presence">{{ $online_count }} online</div>` {
		t.Fatalf("unexpected block @presence call: %+v", mountedCalls[1])
	}
	// 3. Inline @crdt('design-room', 'spec-v1', [...])
	if mountedCalls[2].name != "crdt" || mountedCalls[2].props["channel"] != "design-room" || mountedCalls[2].props["doc"] != "spec-v1" || mountedCalls[2].props["type"] != "counter" {
		t.Fatalf("unexpected inline @crdt call: %+v", mountedCalls[2])
	}
	// 4. Block @crdt('ops-room', 'runbook-v2') ... @endcrdt preserves raw inner Blade template
	if mountedCalls[3].name != "crdt" || mountedCalls[3].props["channel"] != "ops-room" || mountedCalls[3].props["doc"] != "runbook-v2" || mountedCalls[3].props["template"] != `<section class="custom-crdt">{{ $doc }}</section>` {
		t.Fatalf("unexpected block @crdt call: %+v", mountedCalls[3])
	}
	// 5. <x-presence channel="qa-room" name="Charlie" />
	if mountedCalls[4].name != "presence" || mountedCalls[4].props["channel"] != "qa-room" || mountedCalls[4].props["name"] != "Charlie" {
		t.Fatalf("unexpected <x-presence> call: %+v", mountedCalls[4])
	}
	// 6. <x-crdt channel="qa-room" doc="checklist">{{ $doc_counter }}</x-crdt>
	if mountedCalls[5].name != "crdt" || mountedCalls[5].props["channel"] != "qa-room" || mountedCalls[5].props["doc"] != "checklist" || mountedCalls[5].props["template"] != `{{ $doc_counter }}` {
		t.Fatalf("unexpected <x-crdt> call: %+v", mountedCalls[5])
	}

	if !strings.Contains(out, `data-channel="design-room"`) || !strings.Contains(out, `data-doc="spec-v1"`) {
		t.Fatalf("unexpected rendered output:\n%s", out)
	}
	if !strings.Contains(view.BuiltinReactiveBootJS, "raw:live:presence-delta") || !strings.Contains(view.BuiltinCSS, ".raw-presence-widget") {
		t.Fatalf("expected BuiltinReactiveBootJS and BuiltinCSS to include presence/CRDT support")
	}
}

func TestBladeDevToolbarDirectiveAndComponent(t *testing.T) {
	eng := view.NewEngine(nil, nil)

	// Default standalone built-in toolbar via @devtoolbar and <x-dev-toolbar />
	out1, err := eng.RenderBladeFragment(`<div>@devtoolbar</div>`, nil)
	if err != nil {
		t.Fatalf("RenderBladeFragment(@devtoolbar) failed: %v", err)
	}
	if !strings.Contains(out1, `id="rawgo-dev-toolbar"`) || !strings.Contains(out1, `commandfor="rawgo-dev-drawer"`) {
		t.Fatalf("expected @devtoolbar to render toolbar HTML, got:\n%s", out1)
	}

	out2, err := eng.RenderBladeFragment(`<x-dev-toolbar consolePath="/_custom/inspector" wsPath="/ws/custom" />`, nil)
	if err != nil {
		t.Fatalf("RenderBladeFragment(<x-dev-toolbar />) failed: %v", err)
	}
	if !strings.Contains(out2, `data-console-path="/_custom/inspector"`) || !strings.Contains(out2, `data-ws-path="/ws/custom"`) {
		t.Fatalf("expected <x-dev-toolbar /> props to configure paths, got:\n%s", out2)
	}

	// Custom DevToolbarRenderer hook
	eng.SetDevToolbarRenderer(func(ctx context.Context, props map[string]any) string {
		return `<aside id="rawgo-dev-toolbar" data-custom="true">Custom Inspector Toolbar</aside>`
	})
	out3, err := eng.RenderBladeFragment(`@rawgoDevToolbar`, nil)
	if err != nil {
		t.Fatalf("RenderBladeFragment(@rawgoDevToolbar) failed: %v", err)
	}
	if !strings.Contains(out3, `data-custom="true"`) {
		t.Fatalf("expected custom dev toolbar renderer output, got:\n%s", out3)
	}
}

func TestViewEngineDevToolbarAutoInjectAndHotReloadRevision(t *testing.T) {
	eng := view.NewEngine(nil, nil)
	eng.SetAutoInjectDevToolbar(true)

	var observedRev uint64
	eng.SetObserver(func(ctx context.Context, eventName string, meta map[string]any) {
		if eventName == "view.hot_reload" {
			if r, ok := meta["revision"].(uint64); ok {
				observedRev = r
			}
		}
	})

	rev := eng.BumpReloadRevision()
	if rev != 1 || eng.ReloadRevision() != 1 || observedRev != 1 {
		t.Fatalf("unexpected reload revision: rev=%d engine=%d observed=%d", rev, eng.ReloadRevision(), observedRev)
	}

	if err := eng.RegisterPage("dashboard", `<!doctype html><html><body><main><h1>Ops</h1></main></body></html>`); err != nil {
		t.Fatalf("RegisterPage: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	if err := eng.Render(rec, req, http.StatusOK, "dashboard", nil); err != nil {
		t.Fatalf("Render: %v", err)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="rawgo-dev-toolbar"`) || !strings.Contains(body, `data-hot-reload-rev="1"`) {
		t.Fatalf("expected auto-injected dev toolbar with revision 1 before </body>, got:\n%s", body)
	}
}

func TestBladeScriptContextAttributesAndASTCacheEdgeCases(t *testing.T) {
	eng := view.NewEngine(nil, nil)

	// 1. Mixed-case <SCRIPT>, quoted '>' in attributes, self-closing <script />, and <scripting> non-script tag
	tpl := `<SCRIPT data-gt=">">const msg = {{ $xss }};</SCRIPT>` +
		`<script src="/app.js" /><span>{{ $xss }}</span>` +
		`<scripting>{{ $xss }}</scripting>` +
		`<script data-val="{{ $xss }}">const ok = 1;</script>`
	out, err := eng.RenderBladeString(tpl, map[string]any{"xss": `</script><img onerror=1>`})
	if err != nil {
		t.Fatalf("RenderBladeString script edge cases: %v", err)
	}
	if strings.Contains(out, `<img onerror=1>`) {
		t.Fatalf("unescaped XSS survived script/HTML interpolation: %s", out)
	}
	if !strings.Contains(out, `\u003c/script\u003e`) {
		t.Fatalf("expected JSON-safe script body escaping inside <SCRIPT>, got: %s", out)
	}

	// 2. AttributesBag edge cases (nil/empty, invalid attribute names, boolean true/false)
	var nilBag *view.AttributesBag
	if nilBag.String() != "" {
		t.Fatalf("expected empty string for nil AttributesBag")
	}
	bag := view.NewAttributesBag(map[string]any{
		"data-ok_1:x.y": `a"b`,
		"disabled":      true,
		"hidden":        false,
		"nil_attr":      nil,
		"1invalid":      "nope",
		"bad\"name":     "nope",
		"bad space":     "nope",
		"":              "nope",
	})
	bagStr := bag.String()
	if bagStr != `data-ok_1:x.y="a&#34;b" disabled` {
		t.Fatalf("unexpected AttributesBag.String(): %q", bagStr)
	}

	// 3. Bounded Blade AST cache (>512 templates) & negative disk lookup invalidation on SetDevReload(true)
	for i := 0; i < 530; i++ {
		s, rerr := eng.RenderBladeString("<div>item-"+strconv.Itoa(i)+": {{ $v }}</div>", map[string]any{"v": i})
		if rerr != nil || !strings.Contains(s, strconv.Itoa(i)) {
			t.Fatalf("AST cache boundary iteration %d failed: err=%v out=%q", i, rerr, s)
		}
	}

	root := t.TempDir()
	if err := eng.SetRoot(root); err != nil {
		t.Fatal(err)
	}
	eng.SetDevReload(false)
	// First render when component does not exist on disk populates negative cache ("__MISS__")
	missOut, err := eng.RenderBladeString(`<x-late-comp />`, nil)
	if err != nil || strings.TrimSpace(missOut) != "" {
		t.Fatalf("expected empty render for missing component, err=%v out=%q", err, missOut)
	}
	if err := os.MkdirAll(filepath.Join(root, "components"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "components", "late-comp.blade.html"), []byte(`<b>loaded</b>`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Enabling DevReload clears negative cache so the newly added file is picked up
	eng.SetDevReload(true)
	hitOut, err := eng.RenderBladeString(`<x-late-comp />`, nil)
	if err != nil || strings.TrimSpace(hitOut) != "<b>loaded</b>" {
		t.Fatalf("expected late-comp after SetDevReload(true), err=%v out=%q", err, hitOut)
	}
}

func TestViewNegativeCacheInvalidationHeaderIsolationAndCRLF(t *testing.T) {
	eng := view.NewEngine(nil, nil)
	root := t.TempDir()
	if err := eng.SetRoot(root); err != nil {
		t.Fatal(err)
	}
	eng.SetDevReload(false)

	// 1. Trigger negative disk cache ("__MISS__") for "promo", then RegisterPage("promo", ...) in memory!
	recMiss := httptest.NewRecorder()
	_ = eng.Render(recMiss, httptest.NewRequest(http.MethodGet, "/promo", nil), http.StatusOK, "promo", nil)
	if err := eng.RegisterPage("promo", `@if(true)<h1>{{ $headline }}</h1>@endif`); err != nil {
		t.Fatalf("RegisterPage promo: %v", err)
	}
	recHit := httptest.NewRecorder()
	if err := eng.Render(recHit, httptest.NewRequest(http.MethodGet, "/promo", nil), http.StatusOK, "promo", map[string]any{"headline": "Flash Sale"}); err != nil {
		t.Fatalf("Render promo after RegisterPage failed: %v", err)
	}
	if !strings.Contains(recHit.Body.String(), "Flash Sale") {
		t.Fatalf("unexpected promo body: %q", recHit.Body.String())
	}

	// 2. Trigger negative disk cache for <x-hot-banner />, create file, and call BumpReloadRevision() while DevReload==false!
	if out, err := eng.RenderBladeString(`<x-hot-banner />`, nil); err != nil || strings.TrimSpace(out) != "" {
		t.Fatalf("expected empty miss for hot-banner, got %q (%v)", out, err)
	}
	if err := os.MkdirAll(filepath.Join(root, "components"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "components", "hot-banner.blade.html"), []byte(`<em>reloaded</em>`), 0o644); err != nil {
		t.Fatal(err)
	}
	eng.BumpReloadRevision()
	if out, err := eng.RenderBladeString(`<x-hot-banner />`, nil); err != nil || strings.TrimSpace(out) != "<em>reloaded</em>" {
		t.Fatalf("expected BumpReloadRevision to clear negative cache even when DevReload=false, got %q (%v)", out, err)
	}

	// 3. CRLF sanitization on X-RawGo-SPA-Title & X-RawGo-SPA-URL + header slice isolation under concurrent mutation
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				req := httptest.NewRequest(http.MethodGet, "/promo", nil)
				req.Header.Set("X-RawGo-SPA", "1")
				rec := httptest.NewRecorder()
				_ = eng.Render(rec, req, http.StatusOK, "promo", view.PageData{
					Title: "Hello\r\nX-Injected: bad",
					Data:  map[string]any{"headline": "Safe"},
				})
				if strings.ContainsAny(rec.Header().Get("X-RawGo-SPA-Title"), "\r\n") {
					t.Errorf("unsanitized CRLF in X-RawGo-SPA-Title: %q", rec.Header().Get("X-RawGo-SPA-Title"))
				}
				rec.Header()["Content-Type"][0] = "mutated/type"
				rec.Header()["Vary"][0] = "Mutated-Vary"
			}
		}()
	}
	wg.Wait()

	cleanRec := httptest.NewRecorder()
	if err := eng.Render(cleanRec, httptest.NewRequest(http.MethodGet, "/promo", nil), http.StatusOK, "promo", map[string]any{"headline": "Clean"}); err != nil {
		t.Fatal(err)
	}
	if got := cleanRec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("global view Content-Type slice was poisoned: %q", got)
	}
	if got := cleanRec.Header().Get("Vary"); got != "X-RawGo-SPA, X-RawNode-SPA, X-RawGo-Fragment" {
		t.Fatalf("global view Vary slice was poisoned: %q", got)
	}
}
