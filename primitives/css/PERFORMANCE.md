# `rawgo-css` — Performance & Payload Report

## 1. Stylesheet Payload Sizes (`v0.1.0`)

Measured across built-in profiles in `github.com/ericsonweah/rawgo/primitives/css`:

| Profile | Uncompressed Bytes | Minified Bytes (`css.Minify`) | Gzip Bytes (`gzip.BestCompression`) |
| :--- | ---: | ---: | ---: |
| `ProfileFull` (`rawgo.css`) | ~44.0 KiB | ~31.9 KiB | ~5.8 KiB |
| `ProfileScopedCoexistence` (`rawgo-scoped.css`) | ~42.5 KiB | ~30.6 KiB | ~5.7 KiB |
| `ProfileCore` (layers + tokens + reset + themes + layouts) | ~20.1 KiB | ~14.2 KiB | ~2.9 KiB |
| `ProfileTokensOnly` (layers + tokens + themes) | ~12.5 KiB | ~8.8 KiB | ~1.9 KiB |

## 2. Go API Benchmarks (`darwin/amd64`, Go 1.27)

Reproduce with:
```bash
cd primitives/css
CGO_ENABLED=0 GOWORK=off GOPROXY=off go test -run=^$ -bench=. -benchmem ./...
```

Measured output:
```text
goos: darwin
goarch: amd64
pkg: github.com/ericsonweah/rawgo/primitives/css
cpu: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz
BenchmarkMinifyFullStylesheet-12    	    2736	    434966 ns/op	 103.57 MB/s	   81922 B/op	       2 allocs/op
BenchmarkBuildThemeCSS-12           	  322119	      4298 ns/op	    2016 B/op	      12 allocs/op
BenchmarkHTTPHandlerServeGzip-12    	  352084	      3635 ns/op	    9348 B/op	      17 allocs/op
```

## 3. Browser Rendering Efficiency

- **Low-Specificity Selector Matching**: Element resets and base rules use `:where(...)` inside `@layer reset` and `@layer base`, avoiding deep descendant chains or universal `*` selector specificity conflicts.
- **Zero Layout Shift on Theme Switch**: Theme changes toggle custom properties and `color-scheme` without altering box-model dimensions.
- **Reduced Motion**: `@media (prefers-reduced-motion: reduce)` collapses transition and keyframe durations to `0.01ms` for motion-sensitive users.
