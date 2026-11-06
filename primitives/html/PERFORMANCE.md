# `rawgo-html` Performance & Allocation Report

## 1. Benchmark Environment

- **Toolchain**: `go version go1.27.3 darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical cores)
- **OS / Arch**: `darwin / amd64`
- **Command**:
  ```bash
  cd primitives/html
  GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem -benchtime=250ms .
  ```

---

## 2. Recorded Comparative Benchmarks

| Benchmark | Workload / Output Size | Latency (`ns/op`) | Throughput (`MB/s`) | Bytes / Op (`B/op`) | Allocs / Op (`allocs/op`) |
| :--- | :--- | ---: | ---: | ---: | ---: |
| `BenchmarkSmallPage_RawGoHTML_EndToEnd-12` | Construct + render 306-byte HTML5 document with escaped `<title>`, `<h1>`, `<p>` | `10,367 ns/op` | `29.52 MB/s` | `7,792 B/op` | `52 allocs/op` |
| `BenchmarkSmallPage_RawGoHTML_RenderOnly-12` | Render pre-constructed 306-byte HTML5 `Node` tree | `3,720 ns/op` | `82.26 MB/s` | `224 B/op` | `2 allocs/op` |
| `BenchmarkSmallPage_HTMLTemplate-12` | `html/template.Execute` on identical 306-byte HTML5 document | `3,922 ns/op` | `78.02 MB/s` | `584 B/op` | `21 allocs/op` |
| `BenchmarkSmallPage_StringsBuilder-12` | Manual `strings.Builder` + `template.HTMLEscapeString` (306 bytes, no AST/security validation) | `1,134 ns/op` | `269.76 MB/s` | `848 B/op` | `13 allocs/op` |
| `BenchmarkLargeTable100Rows_RawGoHTML_EndToEnd-12` | Construct + render 13,009-byte 100-row semantic `<table>` (`Each` + escaped cells) | `435,824 ns/op` | `29.85 MB/s` | `395,425 B/op` | `2,376 allocs/op` |
| `BenchmarkLargeTable100Rows_HTMLTemplate-12` | `html/template.Execute` on identical 13,009-byte 100-row table | `421,473 ns/op` | `30.87 MB/s` | `47,997 B/op` | `2,004 allocs/op` |
| `BenchmarkAccessibleForm_RawGoHTML-12` | Construct + render 923-byte accessible `Form` (`FormField` + `SelectField` + ARIA errors) | `32,845 ns/op` | `28.10 MB/s` | `28,040 B/op` | `181 allocs/op` |
| `BenchmarkConcurrentRender_RawGoHTML-12` | 12-goroutine parallel `RunParallel` rendering of shared immutable `Node` tree | `753.9 ns/op` | — | `224 B/op` | `2 allocs/op` |

---

## 3. Architectural Optimizations Applied

1. **Stack-Allocated Attribute Resolution (`attrStack [8]resolvedAttr` & `classStack [8]string`)**: Elements with `<= 8` attributes and `<= 8` class tokens resolve duplicate attributes (last-write-wins) and deduplicate CSS classes entirely on the stack without allocating `map[string]int` or `map[string]bool`.
2. **Closure-Free Attribute Sorting**: When `RenderOptions{SortAttributes: true}` is enabled, attributes are sorted with an in-place insertion sort rather than `sort.Slice`, preventing Go escape analysis from moving `attrStack` to the heap.
3. **Zero-Allocation Tag & Attribute Lexical Validation**: `ValidateTagName` and `ValidateAttrName` inspect bytes in-place and avoid `strings.ToLower` allocations when names are already lowercase ASCII.
4. **Direct `io.StringWriter` Fast Path & Pooled Buffers**: `checkedWriter` caches the `io.StringWriter` interface assertion once per `RenderWithOptions` call and writes single-byte delimiters (`<`, `>`, ` `, `"`) as static string constants. `RenderString`, `RenderBytes`, and `WriteHTTP` reuse buffers from `sync.Pool` with a strict `64 KiB` cap (`maxPooledBufferCap`) so oversized pages never pin memory permanently.
