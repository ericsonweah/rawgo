package js

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type browserTestResult struct {
	Name       string  `json:"name"`
	Status     string  `json:"status"`
	DurationMs float64 `json:"durationMs"`
	Error      string  `json:"error,omitempty"`
}

type browserSuiteReport struct {
	Version    string                 `json:"version"`
	UserAgent  string                 `json:"userAgent"`
	Passed     int                    `json:"passed"`
	Failed     int                    `json:"failed"`
	Total      int                    `json:"total"`
	Results    []browserTestResult    `json:"results"`
	Benchmarks map[string]interface{} `json:"benchmarks"`
}

func findHeadlessBrowser() string {
	candidates := []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	for _, bin := range []string{"google-chrome", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(bin); err == nil {
			return p
		}
	}
	return ""
}

func TestBrowserHarnessInHeadlessChrome(t *testing.T) {
	chromeBin := findHeadlessBrowser()
	if chromeBin == "" {
		t.Skip("no headless Chromium/Chrome binary found on host; skipping real-browser execution")
	}

	assetFS, err := FS()
	if err != nil {
		t.Fatalf("FS() failed: %v", err)
	}

	reportCh := make(chan []byte, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/__report", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err == nil {
			select {
			case reportCh <- body:
			default:
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "test-runner.html"
		}
		raw, err := fs.ReadFile(assetFS, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, ".html") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		} else if strings.HasSuffix(name, ".mjs") || strings.HasSuffix(name, ".js") {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	userDataDir := t.TempDir()
	cmd := exec.CommandContext(
		ctx,
		chromeBin,
		"--headless=new",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--user-data-dir="+userDataDir,
		srv.URL+"/test-runner.html",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start headless Chrome: %v", err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()

	var rawJSON []byte
	select {
	case rawJSON = <-reportCh:
		cancel()
	case <-ctx.Done():
		t.Fatalf("timed out waiting for browser test suite report from headless Chrome")
	}

	var report browserSuiteReport
	if err := json.Unmarshal(rawJSON, &report); err != nil {
		t.Fatalf("failed to unmarshal browser test report JSON (%v):\n%s", err, string(rawJSON))
	}

	t.Logf("Browser Suite (v%s) on %s: %d/%d passed", report.Version, report.UserAgent, report.Passed, report.Total)
	for _, res := range report.Results {
		t.Logf("  [%s] %s (%.3f ms)", res.Status, res.Name, res.DurationMs)
		if res.Status != "PASS" {
			t.Errorf("browser test failed: %s\n%s", res.Name, res.Error)
		}
	}
	bmBytes, _ := json.MarshalIndent(report.Benchmarks, "  ", "  ")
	t.Logf("Browser Benchmarks:\n  %s", string(bmBytes))

	if report.Failed != 0 || report.Passed != report.Total || report.Total < 11 {
		t.Fatalf("expected all >=11 browser tests to pass, got passed=%d failed=%d total=%d", report.Passed, report.Failed, report.Total)
	}
}
