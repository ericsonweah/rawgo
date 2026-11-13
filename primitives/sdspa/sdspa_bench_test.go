package sdspa_test

import (
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/sdspa"
)

func buildSmallAndLargePages() (smallFull string, largeFull string, largeMainOutlet string) {
	smallFull = `<!DOCTYPE html><html lang="en" data-sdspa="true" data-sdspa-layout="app"><head><meta charset="utf-8"><title>Overview</title><link rel="stylesheet" href="/_sdspa/client.css"><script src="/_sdspa/client.js" defer></script></head><body><header><nav><a href="/">Home</a><a href="/reports">Reports</a></nav></header><main data-sdspa-outlet="main"><h1>Overview</h1><p>Active services: 12</p></main><footer>RawGo</footer></body></html>`

	var chrome strings.Builder
	chrome.WriteString(`<header id="app-header" data-sdspa-permanent="app-header"><nav aria-label="Primary"><ul>`)
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&chrome, `<li><a href="/section/%d">Workspace Navigation Section %d</a></li>`, i, i)
	}
	chrome.WriteString(`</ul></nav></header><aside id="app-sidebar" data-sdspa-permanent="app-sidebar">`)
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&chrome, `<div class="nav-group"><h4>Team Queue %d</h4><span>Healthy · 99.98%%</span></div>`, i)
	}
	chrome.WriteString(`</aside>`)

	var mainContent strings.Builder
	mainContent.WriteString(`<h1>Quarterly Service Reliability Report</h1><table><thead><tr><th>Service</th><th>SLO</th><th>Status</th></tr></thead><tbody>`)
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&mainContent, `<tr id="svc-%d"><td>service-mesh-%d</td><td>99.95%%</td><td>Operational</td></tr>`, i, i)
	}
	mainContent.WriteString(`</tbody></table>`)
	largeMainOutlet = mainContent.String()

	largeFull = fmt.Sprintf(`<!DOCTYPE html><html lang="en" data-sdspa="true" data-sdspa-layout="enterprise"><head><meta charset="utf-8"><title>Quarterly Service Reliability Report</title><link rel="stylesheet" href="/_sdspa/client.css"><script src="/_sdspa/client.js" defer></script></head><body>%s<main data-sdspa-outlet="main">%s</main><footer>Enterprise Portal · 2026</footer></body></html>`,
		chrome.String(), largeMainOutlet)
	return smallFull, largeFull, largeMainOutlet
}

// 1. Traditional full-page small server render
func BenchmarkTraditionalFullPageSmall(b *testing.B) {
	smallFull, _, _ := buildSmallAndLargePages()
	bodyBytes := []byte(smallFull)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(bodyBytes)
	})
	req := httptest.NewRequest(http.MethodGet, "/overview", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}
}

// 2. SDSPA RenderPage partial small server render (skips outer shell)
func BenchmarkSDSPARenderPagePartialSmall(b *testing.B) {
	eng, _ := sdspa.NewEngine(sdspa.Config{Version: "v1", DefaultLayout: "app"})
	req := httptest.NewRequest(http.MethodGet, "/overview", nil)
	req.Header.Set(sdspa.HeaderSPA, "1")
	req.Header.Set(sdspa.HeaderLayout, "app")
	req.Header.Set(sdspa.HeaderOutlets, "main")
	req.Header.Set(sdspa.HeaderVersion, "v1")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		_ = eng.RenderPage(rec, req, sdspa.Page{
			Title:  "Overview",
			Layout: "app",
			Outlets: map[string]string{
				"main": `<h1>Overview</h1><p>Active services: 12</p>`,
			},
		})
	}
}

// 3. Traditional full-page large (~25 KiB) server render
func BenchmarkTraditionalFullPageLarge(b *testing.B) {
	_, largeFull, _ := buildSmallAndLargePages()
	bodyBytes := []byte(largeFull)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(bodyBytes)
	})
	req := httptest.NewRequest(http.MethodGet, "/reports/q4", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}
}

// 4. SDSPA Wrap automatic HTML5 outlet extraction on large (~25 KiB -> ~4 KiB) full-page handler
func BenchmarkSDSPAWrapAutoExtractLarge(b *testing.B) {
	_, largeFull, _ := buildSmallAndLargePages()
	bodyBytes := []byte(largeFull)
	eng, _ := sdspa.NewEngine(sdspa.Config{Version: "v1"})
	wrapped := eng.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(bodyBytes)
	}))
	req := httptest.NewRequest(http.MethodGet, "/reports/q4", nil)
	req.Header.Set(sdspa.HeaderSPA, "1")
	req.Header.Set(sdspa.HeaderLayout, "enterprise")
	req.Header.Set(sdspa.HeaderOutlets, "main")
	req.Header.Set(sdspa.HeaderVersion, "v1")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		wrapped.ServeHTTP(rec, req)
	}
}

// 5. SDSPA RenderPage direct partial on large page (skips rendering 20 KiB outer shell completely)
func BenchmarkSDSPARenderPageDirectPartialLarge(b *testing.B) {
	_, largeFull, largeMainOutlet := buildSmallAndLargePages()
	eng, _ := sdspa.NewEngine(sdspa.Config{Version: "v1", DefaultLayout: "enterprise"})
	req := httptest.NewRequest(http.MethodGet, "/reports/q4", nil)
	req.Header.Set(sdspa.HeaderSPA, "1")
	req.Header.Set(sdspa.HeaderLayout, "enterprise")
	req.Header.Set(sdspa.HeaderOutlets, "main")
	req.Header.Set(sdspa.HeaderVersion, "v1")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		_ = eng.RenderPage(rec, req, sdspa.Page{
			Title:  "Quarterly Service Reliability Report",
			Layout: "enterprise",
			ShellFunc: func(_ map[string]template.HTML, _ template.HTML) (string, error) {
				return largeFull, nil
			},
			Outlets: map[string]string{"main": largeMainOutlet},
		})
	}
}

// 6. Cached (ETag 304) vs Uncached asset/navigation checks & concurrent navigation + SSE fanout
func BenchmarkClientAssetETag304Cached(b *testing.B) {
	eng, _ := sdspa.NewEngine(sdspa.Config{Version: "v1"})
	initRec := httptest.NewRecorder()
	eng.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/_sdspa/client.js?v=v1", nil))
	etag := initRec.Header().Get("ETag")

	req := httptest.NewRequest(http.MethodGet, "/_sdspa/client.js?v=v1", nil)
	req.Header.Set("If-None-Match", etag)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)
	}
}

func BenchmarkConcurrentNavigationAndSSEWorkload(b *testing.B) {
	_, _, largeMainOutlet := buildSmallAndLargePages()
	eng, _ := sdspa.NewEngine(sdspa.Config{
		Version:       "v1",
		DefaultLayout: "enterprise",
		EnableSSE:     true,
	})
	h := eng.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = eng.RenderPage(w, r, sdspa.Page{
			Title:   "Concurrent Workload",
			Layout:  "enterprise",
			Outlets: map[string]string{"main": largeMainOutlet},
		})
	}))

	var counter atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "/reports/q4", nil)
		req.Header.Set(sdspa.HeaderSPA, "1")
		req.Header.Set(sdspa.HeaderLayout, "enterprise")
		req.Header.Set(sdspa.HeaderOutlets, "main")
		req.Header.Set(sdspa.HeaderVersion, "v1")
		for pb.Next() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if counter.Add(1)%32 == 0 {
				_, _ = eng.PushOOB(sdspa.OOBSwap{
					Target: "#alert-count",
					Mode:   sdspa.SwapInner,
					HTML:   "<span>Updated</span>",
				}, "global")
			}
		}
	})
}

func TestNavigationLatencyPercentilesAndTransferSizes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping latency percentile profile in -short mode")
	}
	smallFull, largeFull, largeMainOutlet := buildSmallAndLargePages()
	eng, _ := sdspa.NewEngine(sdspa.Config{Version: "v1", DefaultLayout: "enterprise"})

	mux := http.NewServeMux()
	mux.HandleFunc("/small", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(smallFull))
	})
	mux.HandleFunc("/large-auto", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(largeFull))
	})
	mux.HandleFunc("/large-direct", func(w http.ResponseWriter, r *http.Request) {
		_ = eng.RenderPage(w, r, sdspa.Page{
			Title:  "Quarterly Service Reliability Report",
			Layout: "enterprise",
			ShellFunc: func(_ map[string]template.HTML, _ template.HTML) (string, error) {
				return largeFull, nil
			},
			Outlets: map[string]string{"main": largeMainOutlet},
		})
	})

	srv := httptest.NewServer(eng.Wrap(mux))
	defer srv.Close()

	client := &http.Client{
		Transport: &http.Transport{MaxIdleConnsPerHost: 64},
	}

	measure := func(path string, spa bool, n int) (p50, p95, p99 time.Duration, wireBytes int) {
		samples := make([]time.Duration, 0, n)
		for i := 0; i < n; i++ {
			req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
			if spa {
				req.Header.Set(sdspa.HeaderSPA, "1")
				req.Header.Set(sdspa.HeaderLayout, "enterprise")
				req.Header.Set(sdspa.HeaderOutlets, "main")
				req.Header.Set(sdspa.HeaderVersion, "v1")
			}
			t0 := time.Now()
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("GET %s: %v", path, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			samples = append(samples, time.Since(t0))
			wireBytes = len(body)
		}
		slices.Sort(samples)
		return samples[len(samples)*50/100], samples[len(samples)*95/100], samples[len(samples)*99/100], wireBytes
	}

	fullP50, fullP95, fullP99, fullBytes := measure("/large-auto", false, 300)
	autoP50, autoP95, autoP99, autoBytes := measure("/large-auto", true, 300)
	dirP50, dirP95, dirP99, dirBytes := measure("/large-direct", true, 300)

	// 32-client concurrent HTTP load
	const workers = 32
	const perWorker = 25
	latCh := make(chan time.Duration, workers*perWorker)
	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)

	startLoad := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				req, _ := http.NewRequest(http.MethodGet, srv.URL+"/large-direct", nil)
				req.Header.Set(sdspa.HeaderSPA, "1")
				req.Header.Set(sdspa.HeaderLayout, "enterprise")
				req.Header.Set(sdspa.HeaderOutlets, "main")
				req.Header.Set(sdspa.HeaderVersion, "v1")
				t0 := time.Now()
				resp, err := client.Do(req)
				if err == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					latCh <- time.Since(t0)
				}
			}
		}()
	}
	wg.Wait()
	elapsedLoad := time.Since(startLoad)
	close(latCh)
	runtime.GC()
	runtime.ReadMemStats(&mAfter)

	concSamples := make([]time.Duration, 0, workers*perWorker)
	for d := range latCh {
		concSamples = append(concSamples, d)
	}
	slices.Sort(concSamples)
	throughput := float64(len(concSamples)) / elapsedLoad.Seconds()

	t.Logf("Small Full Page Size: %d B | Large Full Page Size: %d B | Auto-Extracted Partial: %d B (%.1f%% wire reduction) | Direct RenderPage Partial: %d B",
		len(smallFull), fullBytes, autoBytes, 100.0*float64(fullBytes-autoBytes)/float64(fullBytes), dirBytes)
	t.Logf("Large Full-Page Loopback HTTP: p50=%v p95=%v p99=%v", fullP50, fullP95, fullP99)
	t.Logf("Large Auto-Extract SDSPA HTTP: p50=%v p95=%v p99=%v", autoP50, autoP95, autoP99)
	t.Logf("Large Direct-Partial SDSPA HTTP: p50=%v p95=%v p99=%v", dirP50, dirP95, dirP99)
	t.Logf("32-Client Concurrent SDSPA Load (%d navs): throughput=%.0f req/s p50=%v p95=%v p99=%v heapDelta=%d B",
		len(concSamples), throughput,
		concSamples[len(concSamples)*50/100],
		concSamples[len(concSamples)*95/100],
		concSamples[len(concSamples)*99/100],
		int64(mAfter.HeapAlloc)-int64(mBefore.HeapAlloc))
}
