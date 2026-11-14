package view

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
