package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const devBrowserReloadSnippet = `<script src="/_rawgo/dev/client.js" defer data-rawgo-dev-reload></script>`

const devBrowserReloadClientJS = `(() => {
  if (typeof EventSource === "undefined") return;
  const reloadStylesheets = () => {
    for (const link of document.querySelectorAll('link[rel="stylesheet"]')) {
      const u = new URL(link.href, location.origin);
      u.searchParams.set("_rawgo_hmr", String(Date.now()));
      link.href = u.toString();
    }
    for (const id of ["rg-customize-preview-iframe", "rg-customizer-iframe"]) {
      const iframe = document.getElementById(id);
      if (iframe && iframe.contentWindow) {
        iframe.contentWindow.postMessage({ type: "rawgo:css-reload" }, location.origin);
      }
    }
  };
  window.addEventListener("message", (ev) => {
    if (ev.origin === location.origin && ev.data && ev.data.type === "rawgo:css-reload") {
      reloadStylesheets();
    }
  });
  const es = new EventSource("/_rawgo/dev/events");
  es.addEventListener("css-reload", reloadStylesheets);
  es.addEventListener("full-reload", () => location.reload());
})();
`

func shouldSkipWatchDir(name string, isRoot bool) bool {
	if isRoot {
		return false
	}
	return strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "tmp"
}

func isWatchedSourceFile(path string) bool {
	if strings.HasSuffix(path, "_test.go") {
		return false
	}
	for _, ext := range []string{".go", ".html", ".css", ".js", ".mjs", ".json", ".env"} {
		if strings.HasSuffix(path, ext) {
			return true
		}
	}
	return false
}

func snapshotModTimes(root string) map[string]time.Time {
	m := make(map[string]time.Time)
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if shouldSkipWatchDir(d.Name(), path == root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !isWatchedSourceFile(path) {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			m[path] = info.ModTime()
		}
		return nil
	})
	return m
}

type devSSEHub struct {
	mu      sync.Mutex
	clients map[chan string]struct{}
}

func newDevSSEHub() *devSSEHub {
	return &devSSEHub{clients: make(map[chan string]struct{})}
}

func (h *devSSEHub) Broadcast(eventType, payload string) {
	msg := fmt.Sprintf("event: %s\ndata: %s\n\n", eventType, payload)
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.clients {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (h *devSSEHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan string, 16)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, ch)
		h.mu.Unlock()
	}()

	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			_, _ = io.WriteString(w, msg)
			flusher.Flush()
		}
	}
}

// DevRunner supervises native file watching, Go binary compilation, child process swapping, and SSE live reload.
type DevRunner struct {
	Dir       string
	EntryPkg  string
	ProxyAddr string
	LogWriter io.Writer

	watcher *nativeFileWatcher
	hub     *devSSEHub
	ln      net.Listener
	httpSrv *http.Server
	workTmp string
	binSeq  int

	mu        sync.RWMutex
	childCmd  *exec.Cmd
	childAddr string
	lastErr   string
}

func NewDevRunner(dir, entryPkg, proxyAddr string, logOut io.Writer) (*DevRunner, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(entryPkg) == "" {
		entryPkg = "."
	}
	if strings.TrimSpace(proxyAddr) == "" {
		proxyAddr = "127.0.0.1:3000"
	}
	if logOut == nil {
		logOut = io.Discard
	}
	workTmp, err := os.MkdirTemp("", "rawgo-dev-bin-*")
	if err != nil {
		return nil, err
	}
	w, err := newNativeFileWatcher(absDir)
	if err != nil {
		_ = os.RemoveAll(workTmp)
		return nil, err
	}
	return &DevRunner{
		Dir:       absDir,
		EntryPkg:  entryPkg,
		ProxyAddr: proxyAddr,
		LogWriter: logOut,
		watcher:   w,
		hub:       newDevSSEHub(),
		workTmp:   workTmp,
	}, nil
}

func (d *DevRunner) Addr() string {
	if d.ln == nil {
		return d.ProxyAddr
	}
	return d.ln.Addr().String()
}

func (d *DevRunner) WatcherBackend() string {
	return d.watcher.watcherBackend()
}

func allocateFreeLoopbackAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr, nil
}

func (d *DevRunner) buildAndSwapChild(ctx context.Context) error {
	d.binSeq++
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	binPath := filepath.Join(d.workTmp, fmt.Sprintf("app-%d%s", d.binSeq, ext))
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", binPath, d.EntryPkg)
	buildCmd.Dir = d.Dir
	out, err := buildCmd.CombinedOutput()
	if err != nil {
		d.mu.Lock()
		d.lastErr = string(out)
		d.mu.Unlock()
		return fmt.Errorf("go build failed: %w\n%s", err, string(out))
	}

	targetAddr, err := allocateFreeLoopbackAddr()
	if err != nil {
		return err
	}
	_, portStr, _ := net.SplitHostPort(targetAddr)

	child := exec.Command(binPath)
	child.Dir = d.Dir
	child.Env = append(os.Environ(),
		"HTTP_ADDR="+targetAddr,
		"PORT="+portStr,
		"APP_ENV=development",
	)
	child.Stdout = d.LogWriter
	child.Stderr = d.LogWriter
	if err := child.Start(); err != nil {
		return err
	}

	// Wait up to 3s for child TCP listener to accept connections
	deadline := time.Now().Add(3 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		conn, cerr := net.DialTimeout("tcp", targetAddr, 80*time.Millisecond)
		if cerr == nil {
			_ = conn.Close()
			ready = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		_ = child.Process.Kill()
		_ = child.Wait()
		return fmt.Errorf("child app did not bind HTTP_ADDR=%s within 3s", targetAddr)
	}

	d.mu.Lock()
	prev := d.childCmd
	d.childCmd = child
	d.childAddr = targetAddr
	d.lastErr = ""
	d.mu.Unlock()

	if prev != nil && prev.Process != nil {
		_ = prev.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func(c *exec.Cmd) {
			_ = c.Wait()
			close(done)
		}(prev)
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
			_ = prev.Process.Kill()
		}
	}
	return nil
}

func (d *DevRunner) proxyHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/_rawgo/dev/events", d.hub)
	mux.HandleFunc("/_rawgo/dev/client.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, devBrowserReloadClientJS)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		d.mu.RLock()
		addr := d.childAddr
		lastErr := d.lastErr
		d.mu.RUnlock()

		if lastErr != "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprintf(w, "<!doctype html><html><body><pre>%s</pre>%s</body></html>", lastErr, devBrowserReloadSnippet)
			return
		}
		if addr == "" {
			http.Error(w, "rawgo dev: child server starting", http.StatusServiceUnavailable)
			return
		}

		u, _ := url.Parse("http://" + addr)
		rp := httputil.NewSingleHostReverseProxy(u)
		rp.ModifyResponse = func(resp *http.Response) error {
			ct := strings.ToLower(resp.Header.Get("Content-Type"))
			if !strings.Contains(ct, "text/html") || resp.Body == nil {
				return nil
			}
			bodyBytes, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				return err
			}
			if bytes.Contains(bodyBytes, []byte("</body>")) {
				bodyBytes = bytes.Replace(bodyBytes, []byte("</body>"), []byte(devBrowserReloadSnippet+"</body>"), 1)
			} else {
				bodyBytes = append(bodyBytes, []byte(devBrowserReloadSnippet)...)
			}
			resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			resp.ContentLength = int64(len(bodyBytes))
			resp.Header.Set("Content-Length", strconv.Itoa(len(bodyBytes)))
			return nil
		}
		rp.ServeHTTP(w, r)
	})
	return mux
}

func (d *DevRunner) Start(ctx context.Context) error {
	if err := d.buildAndSwapChild(ctx); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", d.ProxyAddr)
	if err != nil {
		return err
	}
	d.ln = ln
	d.httpSrv = &http.Server{Handler: d.proxyHandler()}
	go func() {
		_ = d.httpSrv.Serve(ln)
	}()

	changeCh := make(chan string, 64)
	go d.watcher.Watch(ctx, changeCh)
	go d.debounceLoop(ctx, changeCh)
	return nil
}

func (d *DevRunner) debounceLoop(ctx context.Context, changeCh <-chan string) {
	var timer *time.Timer
	var timerC <-chan time.Time
	onlyCSS := true
	pending := false

	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case path := <-changeCh:
			isHotStyleOrToken := strings.HasSuffix(path, ".css") ||
				strings.HasSuffix(path, "theme.json") ||
				strings.HasSuffix(path, ".theme.json")
			if !isHotStyleOrToken {
				onlyCSS = false
			}
			pending = true
			if timer == nil {
				timer = time.NewTimer(90 * time.Millisecond)
				timerC = timer.C
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(90 * time.Millisecond)
			}
		case <-timerC:
			if !pending {
				continue
			}
			cssOnlyBatch := onlyCSS
			pending = false
			onlyCSS = true
			timerC = nil
			timer = nil

			if cssOnlyBatch {
				d.hub.Broadcast("css-reload", `{"kind":"css"}`)
				continue
			}
			_ = d.buildAndSwapChild(ctx)
			d.hub.Broadcast("full-reload", `{"kind":"full"}`)
		}
	}
}

func (d *DevRunner) Close() error {
	_ = d.watcher.Close()
	if d.httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = d.httpSrv.Shutdown(ctx)
		cancel()
	}
	d.mu.Lock()
	child := d.childCmd
	d.childCmd = nil
	d.mu.Unlock()
	if child != nil && child.Process != nil {
		_ = child.Process.Kill()
		_ = child.Wait()
	}
	if d.workTmp != "" {
		_ = os.RemoveAll(d.workTmp)
	}
	return nil
}

func cmdDev(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dev", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "Application directory to watch and build")
	pkg := fs.String("pkg", ".", "Main Go package to build")
	addr := fs.String("addr", "127.0.0.1:3000", "Dev proxy & SSE live-reload bind address")
	asJSON := fs.Bool("json", false, "Emit self-test output as JSON")
	selfTest := fs.Bool("self-test", false, "Run end-to-end kqueue/watcher + live-rebuild + SSE hot-reload self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		return runDevSelfTest(stdout, stderr, *asJSON)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runner, err := NewDevRunner(*dir, *pkg, *addr, stdout)
	if err != nil {
		fmt.Fprintf(stderr, "dev FAILED: %v\n", err)
		return 1
	}
	defer runner.Close()

	if err := runner.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "dev initial build FAILED: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "rawgo dev listening on http://%s (watcher=%s dir=%s)\n", runner.Addr(), runner.WatcherBackend(), runner.Dir)
	<-ctx.Done()
	return 0
}

func runDevSelfTest(stdout, stderr io.Writer, asJSON bool) int {
	tmpDir, err := os.MkdirTemp("", "rawgo-dev-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "dev self-test FAILED mkdir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	goMod := "module sample.local/devapp\n\ngo 1.24.0\n"
	mainV1 := `package main

import (
	"net/http"
	"os"
)

func main() {
	addr := os.Getenv("HTTP_ADDR")
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body><h1>v1-ready</h1></body></html>"))
	})
	_ = http.ListenAndServe(addr, nil)
}
`
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte(goMod), 0o644); err != nil {
		fmt.Fprintf(stderr, "dev self-test FAILED: %v\n", err)
		return 1
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "app.css"), []byte("body { color: #111; }\n"), 0o644); err != nil {
		fmt.Fprintf(stderr, "dev self-test FAILED: %v\n", err)
		return 1
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte(mainV1), 0o644); err != nil {
		fmt.Fprintf(stderr, "dev self-test FAILED: %v\n", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	runner, err := NewDevRunner(tmpDir, ".", "127.0.0.1:0", io.Discard)
	if err != nil {
		fmt.Fprintf(stderr, "dev self-test NewDevRunner FAILED: %v\n", err)
		return 1
	}
	defer runner.Close()

	if err := runner.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "dev self-test Start FAILED: %v\n", err)
		return 1
	}
	baseURL := "http://" + runner.Addr()

	// 1. Verify initial v1 HTML response + injected SSE reload script
	resp1, err := http.Get(baseURL + "/")
	if err != nil {
		fmt.Fprintf(stderr, "dev self-test GET v1 FAILED: %v\n", err)
		return 1
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if !strings.Contains(string(body1), "v1-ready") || !strings.Contains(string(body1), "data-rawgo-dev-reload") || strings.Contains(string(body1), "new EventSource") {
		fmt.Fprintf(stderr, "dev self-test unexpected v1 body: %s\n", string(body1))
		return 1
	}
	clientJSResp, err := http.Get(baseURL + "/_rawgo/dev/client.js")
	if err != nil || clientJSResp.StatusCode != http.StatusOK {
		fmt.Fprintf(stderr, "dev self-test GET /_rawgo/dev/client.js FAILED: err=%v\n", err)
		return 1
	}
	_ = clientJSResp.Body.Close()

	// 2. Connect SSE client to /_rawgo/dev/events
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/_rawgo/dev/events", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		fmt.Fprintf(stderr, "dev self-test SSE connect FAILED: %v\n", err)
		return 1
	}
	defer sseResp.Body.Close()

	sseEvents := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event: ") {
				sseEvents <- strings.TrimPrefix(line, "event: ")
			}
		}
	}()

	time.Sleep(80 * time.Millisecond)

	// 3. Edit CSS -> expect css-reload without rebuilding Go binary
	if err := os.WriteFile(filepath.Join(tmpDir, "app.css"), []byte("body { color: #0a58ca; }\n"), 0o644); err != nil {
		fmt.Fprintf(stderr, "dev self-test write css FAILED: %v\n", err)
		return 1
	}
	select {
	case ev := <-sseEvents:
		if ev != "css-reload" {
			fmt.Fprintf(stderr, "dev self-test expected css-reload, got %q\n", ev)
			return 1
		}
	case <-time.After(4 * time.Second):
		fmt.Fprintf(stderr, "dev self-test timed out waiting for css-reload SSE event\n")
		return 1
	}

	// 4. Edit main.go -> expect automatic go build + process swap + full-reload SSE event + v2-live response!
	mainV2 := strings.ReplaceAll(mainV1, "v1-ready", "v2-live-reloaded")
	if err := os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte(mainV2), 0o644); err != nil {
		fmt.Fprintf(stderr, "dev self-test write main.go FAILED: %v\n", err)
		return 1
	}
	select {
	case ev := <-sseEvents:
		if ev != "full-reload" {
			fmt.Fprintf(stderr, "dev self-test expected full-reload, got %q\n", ev)
			return 1
		}
	case <-time.After(8 * time.Second):
		fmt.Fprintf(stderr, "dev self-test timed out waiting for full-reload SSE event\n")
		return 1
	}

	resp2, err := http.Get(baseURL + "/")
	if err != nil {
		fmt.Fprintf(stderr, "dev self-test GET v2 FAILED: %v\n", err)
		return 1
	}
	body2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if !strings.Contains(string(body2), "v2-live-reloaded") {
		fmt.Fprintf(stderr, "dev self-test expected v2-live-reloaded body, got: %s\n", string(body2))
		return 1
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":          "ok",
			"watcher_backend": runner.WatcherBackend(),
			"css_hmr":         true,
			"go_hot_swap":     true,
		})
		return 0
	}
	fmt.Fprintf(stdout, "dev self-test OK: watcher=%s css_hmr=PASS go_hot_swap=PASS\n", runner.WatcherBackend())
	return 0
}
