package view

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

const benchUpgrade4CardComponent = `<section class="card" data-badge="{{ $badge ?? 'standard' }}">
  <header class="card-header">{{ $title }}</header>
  <div class="card-body">{{ $slot }}</div>
</section>`

const benchUpgrade4PageTemplate = `<x-card title="Operator Overview" :badge="$user->tier">
  <h2>{{ $user->name }}</h2>
  <p class="bio">{{ $user?->profile?->bio ?? 'No profile biography available.' }}</p>
  <p class="fallback-bio">{{ $missingUser?->profile?->bio ?? 'Nullsafe fallback active' }}</p>
  <ul class="ledger">
    @foreach($items as $idx => $item)
      <li data-idx="{{ $idx }}" data-seq="{{ $item->seq }}">
        <span class="sku">{{ $item->sku }}</span>:
        <strong class="amount">{{ $item->price }}</strong>
      </li>
    @endforeach
  </ul>
  @markdown
### Summary for {{ $user->name }}

- Ledger Sequence: ` + "`{{ $ledgerSeq }}`" + `
- Balance: **{{ $balance }}**
  @endmarkdown
</x-card>`

var benchUpgrade4ExprKeys = []string{
	"$badge ?? 'standard'",
	"$title",
	"$slot",
	"$user->tier",
	"$user->name",
	"$user?->profile?->bio ?? 'No profile biography available.'",
	"$missingUser?->profile?->bio ?? 'Nullsafe fallback active'",
	"$items",
	"$idx",
	"$item->seq",
	"$item->sku",
	"$item->price",
	"$ledgerSeq",
	"$balance",
}

func buildUpgrade4BenchState() map[string]any {
	return map[string]any{
		"user": map[string]any{
			"name": "Ada Lovelace",
			"tier": "enterprise",
			"profile": map[string]any{
				"bio": "Analytical Engine architect & distributed systems lead.",
			},
		},
		"ledgerSeq": int64(9007199254740993),
		"balance":   NewPortableMoney(125099, "USD", 2),
		"items": []map[string]any{
			{
				"seq":   int64(9007199254740994),
				"sku":   "COMPUTE-64",
				"price": NewPortableMoney(49900, "USD", 2),
			},
			{
				"seq":   int64(9007199254740995),
				"sku":   "STORAGE-NVME",
				"price": NewPortableMoney(25199, "USD", 2),
			},
			{
				"seq":   int64(9007199254740996),
				"sku":   "TRANSIT-EDGE",
				"price": NewPortableMoney(50000, "USD", 2),
			},
		},
	}
}

const benchUpgrade4MarkdownCorpus = `# Upgrade 4 Security & Rendering Report

Welcome to **RawGo Isomorphic Markdown** with CommonMark blocks, GFM tables, and strict URL/HTML sanitization.

- [x] Deterministic heading slugs
- [x] Safe link protocols: [Documentation](https://rawgo.dev/docs "RawGo Docs")
- [ ] Blocked XSS link: [Click Me](javascript:alert('xss'))
- [ ] Blocked data URI image: ![Bad](data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==)

| Subsystem | Mode | Latency Target |
| :--- | :---: | ---: |
| Blade AST | Isomorphic | < 1.0 ms |
| PortableMoney | Exact Decimal | 0 ulp |

> Raw HTML probes:
> <div class="callout" onclick="alert('hijack')">Safe structural block with stripped event attribute</div>
> <script>window.__pwned = true;</script>
> <iframe src="https://evil.example/frame"></iframe>

` + "```go\nfunc Verify() string {\n\treturn \"zero-third-party-dependencies\"\n}\n```\n"

// BenchmarkBladeColdCompileAndRender measures full cold Blade template validation,
// lexical tokenization, Blade AST construction, expression AST parsing (with cold expression cache),
// <x-card> component resolution, @foreach iteration, and @markdown rendering.
func BenchmarkBladeColdCompileAndRender(b *testing.B) {
	assets := NewAssetManager("/assets")
	state := buildUpgrade4BenchState()

	// Sanity check once before timing.
	checkEng := NewEngine(assets, nil)
	checkEng.RegisterComponent("card", benchUpgrade4CardComponent)
	out, err := checkEng.RenderBladeStringStrict("bench_cold", benchUpgrade4PageTemplate, state, "browser")
	if err != nil {
		b.Fatalf("cold render check failed: %v", err)
	}
	if !strings.Contains(out, "Ada Lovelace") || !strings.Contains(out, "USD 1250.99") || !strings.Contains(out, "Nullsafe fallback active") {
		b.Fatalf("unexpected cold render output: %s", out)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(out)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, exprKey := range benchUpgrade4ExprKeys {
			if _, existed := compiledExprCache.LoadAndDelete(exprKey); existed {
				compiledExprCacheSize.Add(-1)
			}
		}
		eng := NewEngine(assets, nil)
		eng.RegisterComponent("card", benchUpgrade4CardComponent)
		rendered, err := eng.RenderBladeStringStrict("bench_cold", benchUpgrade4PageTemplate, state, "browser")
		if err != nil || len(rendered) == 0 {
			b.Fatalf("RenderBladeStringStrict failed: %v", err)
		}
	}
}

// BenchmarkBladeWarmCachedRender measures warm Blade rendering via a configured Engine
// with SetDevReload(false), cached canonical view lookup, and warm compiledExprCache ASTs.
func BenchmarkBladeWarmCachedRender(b *testing.B) {
	dir := b.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "components"), 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "components", "card.blade.html"), []byte(benchUpgrade4CardComponent), 0o644); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dashboard.blade.html"), []byte(benchUpgrade4PageTemplate), 0o644); err != nil {
		b.Fatal(err)
	}

	eng := NewEngine(NewAssetManager("/assets"), nil)
	if err := eng.SetRoot(dir); err != nil {
		b.Fatal(err)
	}
	eng.SetDevReload(false)

	state := buildUpgrade4BenchState()
	// Warm file revision cache and expression AST cache.
	out, err := eng.RenderBlade("dashboard", state)
	if err != nil {
		b.Fatalf("warm render setup failed: %v", err)
	}
	if !strings.Contains(out, "Analytical Engine architect") {
		b.Fatalf("unexpected warm render output: %s", out)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(out)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rendered, err := eng.RenderBlade("dashboard", state)
		if err != nil || len(rendered) == 0 {
			b.Fatalf("RenderBlade failed: %v", err)
		}
	}
}

// BenchmarkBladeWarmPreparsedASTRender isolates pure Blade AST evaluation + root scope
// binding when both the page AST and expression AST cache are already compiled in memory.
func BenchmarkBladeWarmPreparsedASTRender(b *testing.B) {
	eng := NewEngine(NewAssetManager("/assets"), nil)
	eng.RegisterComponent("card", benchUpgrade4CardComponent)
	state := buildUpgrade4BenchState()

	// Warm expression AST cache first.
	warmupOut, err := eng.RenderBladeString(benchUpgrade4PageTemplate, state)
	if err != nil {
		b.Fatal(err)
	}
	tokens := NewBladeLexer(benchUpgrade4PageTemplate).Tokenize()
	ast := NewBladeParser(tokens).Parse()

	b.ReportAllocs()
	b.SetBytes(int64(len(warmupOut)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		env := &bladeRenderEnv{
			engine:    eng,
			sections:  make(map[string]string),
			stacks:    make(map[string][]string),
			onceSet:   make(map[string]bool),
			macros:    make(map[string]bladeMacro),
			fragments: make(map[string]string),
		}
		scope := buildRootScope(state)
		rendered, err := env.renderRoot(ast, scope)
		if err != nil || len(rendered) == 0 {
			b.Fatalf("renderRoot failed: %v", err)
		}
	}
}

// BenchmarkMarkdownRenderSanitizedUntrusted measures CommonMark parsing and HTML rendering
// with default untrusted HTML escaping and javascript:/data: URL sanitization.
func BenchmarkMarkdownRenderSanitizedUntrusted(b *testing.B) {
	opts := MarkdownOptions{Trusted: false, HeadingIDPrefix: "doc-"}
	out, err := RenderMarkdownHTML(benchUpgrade4MarkdownCorpus, opts)
	if err != nil {
		b.Fatal(err)
	}
	if strings.Contains(out, "javascript:") || strings.Contains(out, "<script>") {
		b.Fatalf("unsanitized output detected: %s", out)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(benchUpgrade4MarkdownCorpus)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rendered, err := RenderMarkdownHTML(benchUpgrade4MarkdownCorpus, opts)
		if err != nil || len(rendered) == 0 {
			b.Fatal(err)
		}
	}
}

// BenchmarkMarkdownRenderSanitizedTrusted measures CommonMark parsing and HTML rendering
// under Trusted=true policy (preserving structural tags while stripping <script>, <iframe>,
// event attributes, and dangerous URI schemes).
func BenchmarkMarkdownRenderSanitizedTrusted(b *testing.B) {
	opts := MarkdownOptions{Trusted: true, HeadingIDPrefix: "doc-"}
	out, err := RenderMarkdownHTML(benchUpgrade4MarkdownCorpus, opts)
	if err != nil {
		b.Fatal(err)
	}
	if strings.Contains(out, "javascript:") || strings.Contains(out, "<script") || strings.Contains(out, "onclick=") || strings.Contains(out, "<iframe") {
		b.Fatalf("dangerous HTML/URL survived trusted sanitizer: %s", out)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(benchUpgrade4MarkdownCorpus)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rendered, err := RenderMarkdownHTML(benchUpgrade4MarkdownCorpus, opts)
		if err != nil || len(rendered) == 0 {
			b.Fatal(err)
		}
	}
}

// BenchmarkPortableStateEncodeLossless measures canonical JSON serialization of
// unsafe 64-bit signed/unsigned integers and exact decimal PortableMoney envelopes.
func BenchmarkPortableStateEncodeLossless(b *testing.B) {
	payload := map[string]any{
		"tenant":       "acme-global",
		"highSeq":      int64(9007199254740993),
		"negSeq":       int64(-9007199254740997),
		"safeCount":    int64(42),
		"u64Max":       uint64(18446744073709551600),
		"invoiceTotal": NewPortableMoney(125099, "USD", 2),
		"fxFee":        NewPortableMoney(-450075, "EUR", 4),
		"lineItems": []map[string]any{
			{"id": int64(9007199254741001), "subtotal": NewPortableMoney(75000, "USD", 2)},
			{"id": int64(9007199254741002), "subtotal": NewPortableMoney(50099, "USD", 2)},
		},
	}
	encoded, err := EncodePortableState(payload)
	if err != nil {
		b.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"$rawgo_type":"int64"`) || !strings.Contains(string(encoded), `"$rawgo_type":"money"`) {
		b.Fatalf("expected $rawgo_type envelopes in encoded payload: %s", string(encoded))
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(encoded)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := EncodePortableState(payload)
		if err != nil || len(raw) == 0 {
			b.Fatal(err)
		}
	}
}

// BenchmarkPortableStateRoundTripLossless measures full EncodePortableState + DecodePortableState
// round-trip fidelity for 64-bit integers and PortableMoney values.
func BenchmarkPortableStateRoundTripLossless(b *testing.B) {
	payload := map[string]any{
		"highSeq":      int64(9007199254740993),
		"invoiceTotal": NewPortableMoney(125099, "USD", 2),
		"fxFee":        NewPortableMoney(-450075, "EUR", 4),
	}
	sampleBytes, err := EncodePortableState(payload)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(sampleBytes)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		encoded, err := EncodePortableState(payload)
		if err != nil {
			b.Fatal(err)
		}
		decoded, err := DecodePortableState(encoded)
		if err != nil {
			b.Fatal(err)
		}
		if decoded["highSeq"] != int64(9007199254740993) {
			b.Fatalf("int64 precision lost: got %#v", decoded["highSeq"])
		}
	}
}

// BenchmarkTemplateCacheFootprint100 measures retained heap footprint across 100 cached
// Blade templates + browser view artifacts and benchmarks cached render dispatch across the 100 views.
func BenchmarkTemplateCacheFootprint100(b *testing.B) {
	const numTemplates = 100
	dir := b.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "components"), 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "components", "card.blade.html"), []byte(benchUpgrade4CardComponent), 0o644); err != nil {
		b.Fatal(err)
	}

	viewNames := make([]string, numTemplates)
	for idx := 0; idx < numTemplates; idx++ {
		name := fmt.Sprintf("page_%03d", idx)
		viewNames[idx] = name
		tpl := strings.ReplaceAll(benchUpgrade4PageTemplate, "Operator Overview", fmt.Sprintf("Operator Overview #%03d", idx))
		tpl += fmt.Sprintf("\n<!-- template-variant-%03d -->\n<p data-slot=\"%d\">{{ $user->name }} ({{ $idx_%03d ?? %d }})</p>", idx, idx, idx, idx)
		if err := os.WriteFile(filepath.Join(dir, name+".blade.html"), []byte(tpl), 0o644); err != nil {
			b.Fatal(err)
		}
	}

	assets := NewAssetManager("/assets")
	state := buildUpgrade4BenchState()

	runtime.GC()
	runtime.GC()
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	eng := NewEngine(assets, nil)
	if err := eng.SetRoot(dir); err != nil {
		b.Fatal(err)
	}
	eng.SetDevReload(false)

	artifacts := make([]*BrowserViewArtifact, numTemplates)
	parsedASTs := make([]*BladeNode, numTemplates)
	for idx, name := range viewNames {
		art, err := eng.BuildBrowserViewArtifact(name, state)
		if err != nil {
			b.Fatalf("BuildBrowserViewArtifact(%s): %v", name, err)
		}
		artifacts[idx] = art
		toks := NewBladeLexer(art.Template).Tokenize()
		parsedASTs[idx] = NewBladeParser(toks).Parse()
		if _, err := eng.RenderBlade(name, state); err != nil {
			b.Fatalf("warm RenderBlade(%s): %v", name, err)
		}
	}

	runtime.GC()
	runtime.GC()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)

	var retainedBytes uint64
	if memAfter.HeapAlloc > memBefore.HeapAlloc {
		retainedBytes = memAfter.HeapAlloc - memBefore.HeapAlloc
	} else {
		retainedBytes = memAfter.TotalAlloc - memBefore.TotalAlloc
	}
	bytesPerTemplate := float64(retainedBytes) / float64(numTemplates)
	totalHeapKB := float64(retainedBytes) / 1024.0

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		targetView := viewNames[i%numTemplates]
		rendered, err := eng.RenderBlade(targetView, state)
		if err != nil || len(rendered) == 0 {
			b.Fatalf("cached RenderBlade(%s) failed: %v", targetView, err)
		}
	}
	b.StopTimer()

	runtime.KeepAlive(eng)
	runtime.KeepAlive(artifacts)
	runtime.KeepAlive(parsedASTs)

	b.ReportMetric(bytesPerTemplate, "heap_bytes/tpl")
	b.ReportMetric(totalHeapKB, "total_heap_kb")
}

func TestBladeForeachLoopScopeIsolationAndQuotedAsKey(t *testing.T) {
	eng := NewEngine(NewAssetManager("/assets"), nil)
	tpl := `@foreach($groups['as'] as $idx => $label)@if($idx == 0)@php($badge = 'featured')@endif[{{ $label }}:{{ $badge ?? 'none' }}]@endforeach`
	got, err := eng.RenderBladeString(tpl, map[string]any{
		"groups": map[string]any{
			"as": []string{"alpha", "beta"},
		},
	})
	if err != nil {
		t.Fatalf("RenderBladeString: %v", err)
	}
	const want = "[alpha:featured][beta:none]"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestMarkdownCacheKeyDisambiguationAndBounds(t *testing.T) {
	// 1. Disambiguate empty-string subsets for both raw BLADE_ESC and MD_BLADE_ESC tokens.
	srcLegacy := "\x00BLADE_ESC_0\x00|\x00BLADE_ESC_1\x00"
	kLegacy0, ok0 := buildMDRenderCacheKey(srcLegacy, MarkdownOptions{
		bladeEscaped: map[string]string{"\x00BLADE_ESC_0\x00": ""},
	})
	kLegacy1, ok1 := buildMDRenderCacheKey(srcLegacy, MarkdownOptions{
		bladeEscaped: map[string]string{"\x00BLADE_ESC_1\x00": ""},
	})
	if !ok0 || !ok1 {
		t.Fatalf("expected single-entry bladeEscaped maps to be cacheable (ok0=%v, ok1=%v)", ok0, ok1)
	}
	if kLegacy0 == kLegacy1 {
		t.Fatalf("cache key collision on distinct empty-value placeholders: %#v == %#v", kLegacy0, kLegacy1)
	}

	// End-to-end RenderMarkdownHTML disambiguation with real MD_BLADE_ESC sentinels.
	t0 := "\x00MD_BLADE_ESC_0\x00"
	t1 := "\x00MD_BLADE_ESC_1\x00"
	t2 := "\x00MD_BLADE_ESC_2\x00"
	t3 := "\x00MD_BLADE_ESC_3\x00"
	mdSrc := "A:" + t0 + " B:" + t1

	outOnly0Empty, err := RenderMarkdownHTML(mdSrc, MarkdownOptions{
		bladeEscaped: map[string]string{t0: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	outOnly1Empty, err := RenderMarkdownHTML(mdSrc, MarkdownOptions{
		bladeEscaped: map[string]string{t1: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	outBothEmpty, err := RenderMarkdownHTML(mdSrc, MarkdownOptions{
		bladeEscaped: map[string]string{t0: "", t1: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	outNone, err := RenderMarkdownHTML(mdSrc, MarkdownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if outOnly0Empty != "<p>A: B:"+t1+"</p>" {
		t.Fatalf("unexpected outOnly0Empty: %q", outOnly0Empty)
	}
	if outOnly1Empty != "<p>A:"+t0+" B:</p>" {
		t.Fatalf("unexpected outOnly1Empty: %q", outOnly1Empty)
	}
	if outBothEmpty != "<p>A: B:</p>" {
		t.Fatalf("unexpected outBothEmpty: %q", outBothEmpty)
	}
	if outNone != "<p>A:"+t0+" B:"+t1+"</p>" {
		t.Fatalf("unexpected outNone: %q", outNone)
	}

	outSwapA, err := RenderMarkdownHTML(mdSrc, MarkdownOptions{
		bladeEscaped: map[string]string{t0: "X", t1: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	outSwapB, err := RenderMarkdownHTML(mdSrc, MarkdownOptions{
		bladeEscaped: map[string]string{t0: "", t1: "X"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if outSwapA != "<p>A:X B:</p>" || outSwapB != "<p>A: B:X</p>" {
		t.Fatalf("swapped empty/non-empty values collided: outSwapA=%q outSwapB=%q", outSwapA, outSwapB)
	}

	// 2. Canonical ordering across 4 keys regardless of Go map iteration order.
	baseKey, okBase := buildMDRenderCacheKey("four", MarkdownOptions{
		bladeEscaped: map[string]string{t3: "d", t1: "", t0: "a", t2: "c"},
	})
	if !okBase {
		t.Fatal("expected 4-entry bladeEscaped map to be cacheable")
	}
	for iter := 0; iter < 32; iter++ {
		m := make(map[string]string, 4)
		m[t2] = "c"
		m[t0] = "a"
		m[t3] = "d"
		m[t1] = ""
		gotKey, ok := buildMDRenderCacheKey("four", MarkdownOptions{bladeEscaped: m})
		if !ok || gotKey != baseKey {
			t.Fatalf("iter %d: non-canonical 4-key cache key: got %#v (ok=%v), want %#v", iter, gotKey, ok, baseKey)
		}
	}

	// 3. Oversized inputs bypass cache cleanly while still rendering accurately.
	if _, ok := buildMDRenderCacheKey("five", MarkdownOptions{
		bladeEscaped: map[string]string{t0: "a", t1: "b", t2: "c", t3: "d", "\x00MD_BLADE_ESC_4\x00": "e"},
	}); ok {
		t.Fatal("expected >4 escaped entries to bypass cache")
	}
	hugeVal := strings.Repeat("z", maxMDRenderCacheValLen+1)
	if _, ok := buildMDRenderCacheKey(t0, MarkdownOptions{
		bladeEscaped: map[string]string{t0: hugeVal},
	}); ok {
		t.Fatal("expected oversized escaped value to bypass cache")
	}
	hugeRendered, err := RenderMarkdownHTML(t0, MarkdownOptions{
		bladeEscaped: map[string]string{t0: hugeVal},
	})
	if err != nil || hugeRendered != "<p>"+hugeVal+"</p>" {
		t.Fatalf("unexpected oversized render result: len=%d err=%v", len(hugeRendered), err)
	}
}

func TestMarkdownCacheBoundedEvictionAndConcurrency(t *testing.T) {
	mdRenderCacheMu.Lock()
	mdRenderCachePtr.Store(nil)
	mdRenderCacheHand = 0
	mdRenderCacheMu.Unlock()

	keys := make([]mdRenderCacheKey, maxMDRenderCacheEntries+16)
	for i := 0; i < len(keys); i++ {
		src := fmt.Sprintf("### Heading %04d\n\nBody paragraph %04d.", i, i)
		k, ok := buildMDRenderCacheKey(src, MarkdownOptions{})
		if !ok {
			t.Fatalf("expected key %d to be cacheable", i)
		}
		keys[i] = k
		out, err := RenderMarkdownHTML(src, MarkdownOptions{})
		if err != nil || !strings.Contains(out, fmt.Sprintf("Body paragraph %04d.", i)) {
			t.Fatalf("render %d failed: err=%v out=%q", i, err, out)
		}
		if i == maxMDRenderCacheEntries-1 {
			snap := mdRenderCachePtr.Load()
			if snap == nil || len(*snap) != maxMDRenderCacheEntries {
				t.Fatalf("at full capacity expected %d entries, got %v", maxMDRenderCacheEntries, snap)
			}
		}
	}

	// After inserting maxMDRenderCacheEntries + 16 entries, the cache must still hold
	// maxMDRenderCacheEntries entries (evicting only the oldest 16 rather than wiping all 512).
	snap := mdRenderCachePtr.Load()
	if snap == nil {
		t.Fatal("expected non-nil markdown cache after overflow")
	}
	if gotLen := len(*snap); gotLen != maxMDRenderCacheEntries {
		t.Fatalf("expected bounded cache size %d after overflow, got %d", maxMDRenderCacheEntries, gotLen)
	}
	for i := 0; i < 16; i++ {
		if _, exists := (*snap)[keys[i]]; exists {
			t.Fatalf("expected oldest key %d to be evicted", i)
		}
	}
	for i := 16; i < maxMDRenderCacheEntries+16; i++ {
		if _, exists := (*snap)[keys[i]]; !exists {
			t.Fatalf("expected recent key %d to remain cached (no full-cache wipe)", i)
		}
	}

	// Verify Engine.parseMarkdownBodyCached also evicts FIFO without wiping on overflow.
	eng := NewEngine(NewAssetManager("/assets"), nil)
	for i := 0; i < maxBladeMdBodyCacheEntries+10; i++ {
		body := fmt.Sprintf("Paragraph %04d with **{{ $label }}**", i)
		_ = eng.parseMarkdownBodyCached(body)
	}
	eng.bladeASTMu.RLock()
	mdBodyLen := len(eng.bladeMdBodyCache)
	_, oldestBodyStillCached := eng.bladeMdBodyCache["Paragraph 0000 with **{{ $label }}**"]
	_, recentBodyCached := eng.bladeMdBodyCache[fmt.Sprintf("Paragraph %04d with **{{ $label }}**", maxBladeMdBodyCacheEntries+9)]
	eng.bladeASTMu.RUnlock()
	if mdBodyLen != maxBladeMdBodyCacheEntries || oldestBodyStillCached || !recentBodyCached {
		t.Fatalf("unexpected bladeMdBodyCache state: len=%d oldest=%v recent=%v", mdBodyLen, oldestBodyStillCached, recentBodyCached)
	}

	// Verify @foreach + @markdown reuses per-block token numbering and escapes safely.
	loopTpl := "@foreach($rows as $r)\n@markdown\n- **{{ $r->name }}**: {{ $r->note }}\n@endmarkdown\n@endforeach"
	renderedLoop, err := eng.RenderBladeString(loopTpl, map[string]any{
		"rows": []map[string]any{
			{"name": "Alice", "note": "<script>x</script>"},
			{"name": "Alice", "note": "<script>x</script>"},
			{"name": "Bob", "note": ""},
			{"name": "", "note": " BobNote "},
		},
	})
	if err != nil {
		t.Fatalf("RenderBladeString loop @markdown failed: %v", err)
	}
	if strings.Contains(renderedLoop, "<script>") || !strings.Contains(renderedLoop, "&lt;script&gt;x&lt;/script&gt;") {
		t.Fatalf("expected escaped script in loop @markdown output: %q", renderedLoop)
	}
	if !strings.Contains(renderedLoop, "<strong>Alice</strong>") || !strings.Contains(renderedLoop, "<strong>Bob</strong>") {
		t.Fatalf("missing expected rendered items: %q", renderedLoop)
	}

	// Concurrent race & capacity invariant stress test.
	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for j := 0; j < 120; j++ {
				idx := (gid*37 + j) % (maxMDRenderCacheEntries + 64)
				src := fmt.Sprintf("Item **%d** \x00MD_BLADE_ESC_0\x00", idx)
				val := fmt.Sprintf("v-%d", j%3)
				if j%5 == 0 {
					val = ""
				}
				got, err := RenderMarkdownHTML(src, MarkdownOptions{
					bladeEscaped: map[string]string{"\x00MD_BLADE_ESC_0\x00": val},
				})
				if err != nil || !strings.Contains(got, fmt.Sprintf("<strong>%d</strong>", idx)) {
					t.Errorf("concurrent RenderMarkdownHTML failed: err=%v got=%q", err, got)
					return
				}
				if cur := mdRenderCachePtr.Load(); cur != nil && len(*cur) > maxMDRenderCacheEntries {
					t.Errorf("cache exceeded max capacity %d: got %d", maxMDRenderCacheEntries, len(*cur))
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestMarkdownNestedComponentsRawHTMLNullBytesAndSlugPrefix(t *testing.T) {
	eng := NewEngine(NewAssetManager("/assets"), nil)
	eng.RegisterComponent("callout", "@markdown(['trusted' => true])\n**{{ $prefix }}:** {!! $slot !!}\n@endmarkdown")
	eng.RegisterComponent("quote", "@markdown(['trusted' => true])\n> **{{ $prefix }}:** {{ $slot }}\n@endmarkdown")

	// 1. Nested @markdown inside Blade components/slots where both outer and inner contain {{ ... }}.
	nestedTpl := "@markdown(['trusted' => true])\n<x-callout prefix=\"Notice\">{{ $slotMsg }}</x-callout>\n\nOuter **{{ $author }}**\n\n<x-quote prefix=\"Warn\">{{ $quoteMsg }}</x-quote>\n@endmarkdown"
	gotNested, err := eng.RenderBladeString(nestedTpl, map[string]any{
		"slotMsg":  "Disk *90%* & <script>alert(1)</script>",
		"author":   "Alice",
		"quoteMsg": "Check *logs* <img src=x onerror=alert(2)>",
	})
	if err != nil {
		t.Fatalf("nested @markdown render failed: %v", err)
	}
	if strings.IndexByte(gotNested, 0) != -1 {
		t.Fatalf("nested @markdown leaked NUL sentinel byte: %q", gotNested)
	}
	if !strings.Contains(gotNested, "<strong>Notice:</strong> Disk *90%* &amp; &lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("nested <x-callout> corrupted or collided slot interpolation: %q", gotNested)
	}
	if !strings.Contains(gotNested, "<p>Outer <strong>Alice</strong></p>") {
		t.Fatalf("missing outer markdown paragraph: %q", gotNested)
	}
	if !strings.Contains(gotNested, "<blockquote>\n<p><strong>Warn:</strong> Check *logs* &lt;img src=x onerror=alert(2)&gt;</p>\n</blockquote>") {
		t.Fatalf("nested <x-quote> blockquote failed sentinel substitution: %q", gotNested)
	}

	// 2. Raw HTML block, inline HTML attributes, plain mode, and 4-space indented code inside @markdown.
	trustedHTMLTpl := "@markdown(['trusted' => true])\n<div class=\"banner\" title=\"{{ $quoteBreak }}\">{{ $msg }}</div>\n\nVisit <a href=\"{{ $badURL }}\">{{ $label }}</a>\n\n    indented {{ $codeVal }}\n@endmarkdown"
	gotTrustedHTML, err := eng.RenderBladeString(trustedHTMLTpl, map[string]any{
		"quoteBreak": `" onclick="alert(1)`,
		"msg":        "Hello <script>x</script>",
		"badURL":     "javascript:alert(9)",
		"label":      "Portal",
		"codeVal":    "<tag>&val",
	})
	if err != nil {
		t.Fatalf("trusted HTML @markdown failed: %v", err)
	}
	if strings.IndexByte(gotTrustedHTML, 0) != -1 {
		t.Fatalf("trusted HTML @markdown leaked NUL sentinel byte: %q", gotTrustedHTML)
	}
	if strings.Contains(gotTrustedHTML, "<script>") || strings.Contains(gotTrustedHTML, "javascript:") || strings.Contains(gotTrustedHTML, ` onclick="alert(1)"`) {
		t.Fatalf("trusted HTML @markdown failed sanitization: %q", gotTrustedHTML)
	}
	if !strings.Contains(gotTrustedHTML, "&lt;script&gt;x&lt;/script&gt;") || !strings.Contains(gotTrustedHTML, "<a>Portal</a>") || !strings.Contains(gotTrustedHTML, "<pre><code>indented &lt;tag&gt;&amp;val</code></pre>") {
		t.Fatalf("unexpected trusted HTML @markdown output: %q", gotTrustedHTML)
	}

	untrustedHTMLTpl := "@markdown\n<div class=\"banner\">{{ $msg }}</div>\n@endmarkdown"
	gotUntrustedHTML, err := eng.RenderBladeString(untrustedHTMLTpl, map[string]any{
		"msg": "<script>z</script>",
	})
	if err != nil {
		t.Fatalf("untrusted HTML @markdown failed: %v", err)
	}
	if strings.IndexByte(gotUntrustedHTML, 0) != -1 || strings.Contains(gotUntrustedHTML, "<div") || strings.Contains(gotUntrustedHTML, "<script>") || !strings.Contains(gotUntrustedHTML, "&lt;script&gt;z&lt;/script&gt;") {
		t.Fatalf("unexpected untrusted HTML @markdown output: %q", gotUntrustedHTML)
	}

	plainHTMLTpl := "@markdown(['plain' => true])\n<div class=\"banner\">{{ $msg }}</div>\n@endmarkdown"
	gotPlainHTML, err := eng.RenderBladeString(plainHTMLTpl, map[string]any{
		"msg": "Plain <script>safe</script>",
	})
	if err != nil {
		t.Fatalf("plain HTML @markdown failed: %v", err)
	}
	if strings.IndexByte(gotPlainHTML, 0) != -1 || gotPlainHTML != "Plain &lt;script&gt;safe&lt;/script&gt;" {
		t.Fatalf("unexpected plain HTML @markdown output: %q", gotPlainHTML)
	}

	// 3. Literal sentinel strings in raw markdown and NUL bytes near 4096-byte cache boundary.
	litTpl := "@markdown\nLiteral \x00MD_BLADE_ESC_0\x00 and {!! $raw !!} then {{ $safe }}\n@endmarkdown"
	gotLit, err := eng.RenderBladeString(litTpl, map[string]any{
		"raw":  "\x00MD_BLADE_ESC_1\x00",
		"safe": SafeHTML("<b>SAFE</b>"),
	})
	if err != nil {
		t.Fatalf("literal sentinel @markdown failed: %v", err)
	}
	if gotLit != "<p>Literal \x00MD_BLADE_ESC_0\x00 and \x00MD_BLADE_ESC_1\x00 then <b>SAFE</b></p>" {
		t.Fatalf("literal sentinels collided with SafeHTML interpolation: %q", gotLit)
	}

	for _, targetLen := range []int{maxMDRenderCacheSrcLen - 1, maxMDRenderCacheSrcLen, maxMDRenderCacheSrcLen + 1} {
		prefixPad := strings.Repeat("a", targetLen-4)
		srcA := prefixPad + "\x00x\x001"
		srcB := prefixPad + "\x00y\x001"
		_, okA := buildMDRenderCacheKey(srcA, MarkdownOptions{})
		wantCacheable := targetLen <= maxMDRenderCacheSrcLen
		if okA != wantCacheable {
			t.Fatalf("len=%d: cacheable=%v, want %v", targetLen, okA, wantCacheable)
		}
		outA, errA := RenderMarkdownHTML(srcA, MarkdownOptions{})
		outB, errB := RenderMarkdownHTML(srcB, MarkdownOptions{})
		if errA != nil || errB != nil || outA == outB {
			t.Fatalf("len=%d: NUL-bearing markdown collided or failed: errA=%v errB=%v", targetLen, errA, errB)
		}
	}

	// 4. HeadingIDPrefix ending with '-' on punctuation-only headings must preserve prefix + "section".
	slugDoc, err := RenderMarkdownHTML("# ???\n\n# ???", MarkdownOptions{HeadingIDPrefix: "doc-"})
	if err != nil {
		t.Fatalf("slug prefix render failed: %v", err)
	}
	if slugDoc != `<h1 id="doc-section">???</h1>`+"\n"+`<h1 id="doc-section-2">???</h1>` {
		t.Fatalf("unexpected HeadingIDPrefix fallback slug output: %q", slugDoc)
	}
	slugDashes, err := RenderMarkdownHTML("# !!!", MarkdownOptions{HeadingIDPrefix: "---"})
	if err != nil || slugDashes != `<h1 id="---section">!!!</h1>` {
		t.Fatalf("unexpected all-dash HeadingIDPrefix slug output: %q (err=%v)", slugDashes, err)
	}
}
