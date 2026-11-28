package css_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/css"
)

func TestEmbeddedStylesheetsMatchModularConcatenation(t *testing.T) {
	fullParts := []string{
		"01-layers.css",
		"02-tokens.css",
		"03-reset-and-base.css",
		"04-themes.css",
		"05-layouts.css",
		"06-components.css",
		"07-utilities-and-print.css",
	}
	var wantFull strings.Builder
	for _, p := range fullParts {
		s, err := css.ReadSheet(p)
		if err != nil {
			t.Fatalf("ReadSheet(%q) failed: %v", p, err)
		}
		wantFull.WriteString(s)
	}
	if got := css.Stylesheet(); got != wantFull.String() {
		t.Fatalf("rawgo.css does not match concatenation of modular files (got %d bytes, want %d bytes)", len(got), wantFull.Len())
	}

	scopedParts := []string{
		"01-layers.css",
		"02-tokens.css",
		"03-reset-scoped.css",
		"04-themes.css",
		"05-layouts.css",
		"06-components.css",
		"07-utilities-and-print.css",
	}
	var wantScoped strings.Builder
	for _, p := range scopedParts {
		s, err := css.ReadSheet(p)
		if err != nil {
			t.Fatalf("ReadSheet(%q) failed: %v", p, err)
		}
		wantScoped.WriteString(s)
	}
	if got := css.ScopedStylesheet(); got != wantScoped.String() {
		t.Fatalf("rawgo-scoped.css does not match concatenation of modular scoped files (got %d bytes, want %d bytes)", len(got), wantScoped.Len())
	}

	var buf bytes.Buffer
	n, err := css.WriteTo(&buf)
	if err != nil {
		t.Fatalf("WriteTo failed: %v", err)
	}
	if int(n) != len(css.Stylesheet()) || buf.String() != css.Stylesheet() {
		t.Fatalf("WriteTo byte count mismatch: got %d, want %d", n, len(css.Stylesheet()))
	}

	readBytes, err := io.ReadAll(css.Reader())
	if err != nil || string(readBytes) != css.Stylesheet() {
		t.Fatalf("Reader() content mismatch: err=%v", err)
	}
}

func TestAnalyzeStylesheetAndTokenIntegrity(t *testing.T) {
	sheet := css.Stylesheet()
	stats, err := css.Analyze(sheet)
	if err != nil {
		t.Fatalf("Analyze(Stylesheet()) failed: %v", err)
	}
	if len(stats.UndefinedRawReferences) > 0 {
		t.Fatalf("found undefined --raw-* token references in rawgo.css: %v", stats.UndefinedRawReferences)
	}
	if len(stats.DefinedTokens) < 60 {
		t.Fatalf("expected at least 60 defined --raw-* tokens, got %d", len(stats.DefinedTokens))
	}
	if stats.LayerStatements < 8 {
		t.Fatalf("expected at least 8 @layer statements (header + 7 blocks), got %d", stats.LayerStatements)
	}
	if stats.ContainerQueries < 1 {
		t.Fatalf("expected @container query for responsive tables, got %d", stats.ContainerQueries)
	}
	if stats.SupportsQueries < 2 {
		t.Fatalf("expected @supports queries for light-dark() and :scope, got %d", stats.SupportsQueries)
	}
	if stats.ScopeBlocks < 2 {
		t.Fatalf("expected @scope blocks for nested theme islands, got %d", stats.ScopeBlocks)
	}
	if stats.MinifiedByteLength >= stats.ByteLength {
		t.Fatalf("expected minified size (%d) < uncompressed size (%d)", stats.MinifiedByteLength, stats.ByteLength)
	}

	// Verify modern web guidance requirements in stylesheet text
	requiredConstructs := []string{
		"@layer reset, tokens, base, themes, layouts, components, utilities;",
		"color-scheme: light dark;",
		"light-dark(",
		":hover:not(:disabled)",
		":focus-visible",
		":user-invalid",
		":user-valid",
		".user-invalid-fallback",
		"@container (width < 600px)",
		"@media (prefers-reduced-motion: reduce)",
		"@media (forced-colors: active)",
		"@media (pointer: coarse)",
		"@media print",
	}
	for _, req := range requiredConstructs {
		if !strings.Contains(sheet, req) {
			t.Errorf("Stylesheet() missing required modern CSS construct %q", req)
		}
	}
}

func TestDefaultTokenWCAGContrast(t *testing.T) {
	audit, err := css.VerifyDefaultTokenContrast()
	if err != nil {
		t.Fatalf("VerifyDefaultTokenContrast failed: %v", err)
	}
	if len(audit) == 0 {
		t.Fatal("expected non-empty contrast audit")
	}
	for _, item := range audit {
		if !item.Passes {
			t.Errorf("WCAG contrast check failed for %s mode %s (%s) on %s (%s): ratio %.2f < %.2f",
				item.Mode, item.ForegroundName, item.ForegroundHex, item.BackgroundName, item.BackgroundHex, item.Ratio, item.MinRequired)
		}
	}
}

func TestProfileAndSelectiveLayerBundles(t *testing.T) {
	profiles := []css.Profile{
		css.ProfileFull,
		css.ProfileScopedCoexistence,
		css.ProfileTokensOnly,
		css.ProfileCore,
	}
	for _, prof := range profiles {
		b, err := css.BuildBundle(css.BundleOptions{
			Profile: prof,
			Minify:  true,
		})
		if err != nil {
			t.Fatalf("BuildBundle(%q) failed: %v", prof, err)
		}
		stats, err := css.Analyze(b.CSS)
		if err != nil {
			t.Fatalf("Analyze(%q) failed: %v", prof, err)
		}
		if len(stats.UndefinedRawReferences) > 0 {
			t.Fatalf("profile %q has undefined token references: %v", prof, stats.UndefinedRawReferences)
		}
		if b.GzipSize <= 0 || b.GzipSize >= b.UncompressedSize {
			t.Fatalf("profile %q invalid gzip size %d (uncompressed %d)", prof, b.GzipSize, b.UncompressedSize)
		}
	}

	// Custom profile with only components must automatically include tokens so variables resolve
	customBundle, err := css.BuildBundle(css.BundleOptions{
		Profile:       css.ProfileCustom,
		IncludeLayers: []css.LayerName{css.LayerComponents},
	})
	if err != nil {
		t.Fatalf("BuildBundle(ProfileCustom) failed: %v", err)
	}
	stats, err := css.Analyze(customBundle.CSS)
	if err != nil {
		t.Fatalf("Analyze(customBundle) failed: %v", err)
	}
	if len(stats.UndefinedRawReferences) > 0 {
		t.Fatalf("ProfileCustom with LayerComponents had undefined references: %v", stats.UndefinedRawReferences)
	}
}

func TestBuildThemeCSSAndSecurityValidation(t *testing.T) {
	themeCSS, err := css.BuildThemeCSS(css.ThemeConfig{
		Selector: "[data-brand=\"acme\"]",
		SharedTokens: map[string]string{
			"--raw-radius-md": "0.625rem",
		},
		LightTokens: map[string]string{
			"--raw-primary":       "#0f766e",
			"--raw-primary-hover": "#115e59",
		},
		DarkTokens: map[string]string{
			"--raw-primary":       "#2dd4bf",
			"--raw-primary-hover": "#5eead4",
		},
	})
	if err != nil {
		t.Fatalf("BuildThemeCSS failed on valid input: %v", err)
	}
	if !strings.Contains(themeCSS, "--raw-primary-light: #0f766e;") ||
		!strings.Contains(themeCSS, "--raw-primary-dark: #2dd4bf;") ||
		!strings.Contains(themeCSS, "light-dark(var(--raw-primary-light), var(--raw-primary-dark))") {
		t.Fatalf("unexpected BuildThemeCSS output:\n%s", themeCSS)
	}

	// Negative tests: CSS injection attempts in token names, values, and selectors
	badNames := []string{
		"color",
		"--other-var",
		"--raw-UPPERCASE",
		"--raw-bad;name",
		"--raw-trailing-",
		"--raw--double",
	}
	for _, bn := range badNames {
		if err := css.ValidateTokenName(bn); !errors.Is(err, css.ErrInvalidTokenName) {
			t.Errorf("ValidateTokenName(%q) = %v, want ErrInvalidTokenName", bn, err)
		}
	}

	badValues := []string{
		"",
		"#fff; background: url(https://evil.example/x)",
		"#fff } body { display: none }",
		"url(javascript:alert(1))",
		"expression(alert(1))",
		"var(--raw-bg) /* comment */",
		"@import 'evil.css'",
		"\\0065",
		"rgb(255, 0, 0))",
		"\"unterminated font",
		"#fff\nbody { color: red }",
	}
	for _, bv := range badValues {
		if err := css.ValidateTokenValue(bv); !errors.Is(err, css.ErrUnsafeTokenValue) {
			t.Errorf("ValidateTokenValue(%q) = %v, want ErrUnsafeTokenValue", bv, err)
		}
	}

	badSelectors := []string{
		"",
		":root } body { display: none",
		"[data-theme=\"dark\"]; @import 'x'",
		":root /* comment */",
		"[data-theme=\"unclosed]",
	}
	for _, bs := range badSelectors {
		if err := css.ValidateScopeSelector(bs); !errors.Is(err, css.ErrInvalidSelector) {
			t.Errorf("ValidateScopeSelector(%q) = %v, want ErrInvalidSelector", bs, err)
		}
	}
}

func TestMinifyPreservesSemanticsAndRejectsInvalidCSS(t *testing.T) {
	src := `
/* Header comment */
@layer reset, tokens, components;
@layer components {
  .raw-scope :where(a) {
    width: calc(100% - 2 * var(--raw-space-4));
    content: "! ; { } /* keep */";
    --raw-empty: ;
  }
}
`
	min, err := css.Minify(src)
	if err != nil {
		t.Fatalf("Minify failed: %v", err)
	}
	// Verify descendant combinator before :where(a) is preserved
	if !strings.Contains(min, ".raw-scope :where(a)") {
		t.Fatalf("Minify stripped descendant combinator space before :where(a): %s", min)
	}
	// Verify calc() spaces around - and * are preserved
	if !strings.Contains(min, "calc(100% - 2 * var(--raw-space-4))") {
		t.Fatalf("Minify corrupted calc() operator spaces: %s", min)
	}
	// Verify string literal contents are preserved intact
	if !strings.Contains(min, `"! ; { } /* keep */"`) {
		t.Fatalf("Minify corrupted string literal: %s", min)
	}
	// Verify empty custom property keeps single space
	if !strings.Contains(min, "--raw-empty: }") && !strings.Contains(min, "--raw-empty: ;") {
		t.Fatalf("Minify corrupted empty custom property: %s", min)
	}

	invalidInputs := []string{
		".unclosed {",
		".extra-close }",
		".bad-paren { width: calc(100% - 1rem; }",
		".unclosed-comment { /* oops }",
		".unclosed-string { content: \"hello\nworld\"; }",
		".nul-byte { color: red\x00; }",
	}
	for _, inv := range invalidInputs {
		if _, err := css.Minify(inv); !errors.Is(err, css.ErrSyntaxError) {
			t.Errorf("Minify(%q) = %v, want ErrSyntaxError", inv, err)
		}
	}
}

func TestHTTPHandlerETagGzipAndFingerprinting(t *testing.T) {
	h, err := css.NewHandler(css.HandlerOptions{
		Prefix: "/assets/css",
	})
	if err != nil {
		t.Fatalf("NewHandler failed: %v", err)
	}

	// 1. Standard GET /assets/css/rawgo.css
	req := httptest.NewRequest(http.MethodGet, "/assets/css/rawgo.css", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /assets/css/rawgo.css status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/css; charset=utf-8", ct)
	}
	if nosniff := rec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected non-empty ETag header")
	}
	if rec.Body.String() != css.Stylesheet() {
		t.Fatal("response body does not match Stylesheet()")
	}

	// 2. Conditional GET with If-None-Match -> 304 Not Modified
	req304 := httptest.NewRequest(http.MethodGet, "/assets/css/rawgo.css", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match status = %d, want 304", rec304.Code)
	}
	if rec304.Body.Len() != 0 {
		t.Fatalf("expected empty 304 body, got %d bytes", rec304.Body.Len())
	}

	// 3. Fingerprinted URL with Accept-Encoding: gzip -> immutable Cache-Control + gzip body
	fpURL := h.PrimaryURL()
	reqGz := httptest.NewRequest(http.MethodGet, fpURL, nil)
	reqGz.Header.Set("Accept-Encoding", "br, gzip;q=1.0")
	recGz := httptest.NewRecorder()
	h.ServeHTTP(recGz, reqGz)
	if recGz.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", fpURL, recGz.Code)
	}
	if cc := recGz.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("fingerprinted Cache-Control = %q, want immutable", cc)
	}
	if ce := recGz.Header().Get("Content-Encoding"); ce != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", ce)
	}
	gzReader, err := gzip.NewReader(recGz.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader failed: %v", err)
	}
	unzipped, err := io.ReadAll(gzReader)
	_ = gzReader.Close()
	if err != nil || string(unzipped) != css.Stylesheet() {
		t.Fatalf("gunzipped response mismatch (err=%v)", err)
	}

	// 4. Disallowed HTTP method -> 405
	reqPost := httptest.NewRequest(http.MethodPost, "/assets/css/rawgo.css", nil)
	recPost := httptest.NewRecorder()
	h.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", recPost.Code)
	}
}

func TestHeadlessChromeComputedStylesAndCoexistence(t *testing.T) {
	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(chromeBin); err != nil {
		t.Skipf("skipping headless Chrome verification: %s not present (%v)", chromeBin, err)
	}

	tmpDir := t.TempDir()
	htmlPath := filepath.Join(tmpDir, "verify.html")

	htmlDoc := `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="text-scale" content="scale">
  <title>rawgo-css Browser Verification</title>
  <style>
    /* Legacy host application stylesheet loaded BEFORE rawgo.css */
    #legacy-widget {
      font-family: Georgia, serif;
      background-color: rgb(254, 249, 195);
      color: rgb(113, 63, 18);
      padding: 13px;
    }
    #legacy-link {
      color: rgb(147, 51, 234);
      text-decoration: none;
    }
  </style>
  <style>` + css.Stylesheet() + `</style>
</head>
<body data-raw-coexist="scoped">
  <!-- Unscoped Legacy Host Elements -->
  <div id="legacy-widget">
    <a id="legacy-link" href="#legacy">Legacy Host Link</a>
  </div>

  <!-- Scoped RawGo Light Island -->
  <section id="light-island" class="raw-scope raw-theme-light">
    <button id="primary-btn" class="raw-btn" type="button">Save Changes</button>
    <button id="disabled-btn" class="raw-btn" type="button" disabled>Disabled</button>
    <div class="raw-field">
      <label for="email-input">Email</label>
      <p class="raw-hint">Must be a corporate address</p>
      <input id="email-input" class="raw-input" type="email" aria-invalid="true" value="bad">
      <span id="email-error" class="raw-error">Enter a valid corporate email.</span>
    </div>
    <div id="alert-ltr" class="raw-alert raw-alert-info" dir="ltr">LTR Alert</div>
    <div id="alert-rtl" class="raw-alert raw-alert-info" dir="rtl">RTL Alert</div>

    <!-- Narrow container (< 600px) for responsive table -->
    <div id="narrow-table-wrap" class="raw-table-wrapper" style="width: 360px;" tabindex="0" role="region" aria-label="Narrow Table">
      <table class="raw-table" style="--label-1: 'Service'; --label-2: 'Status';">
        <thead id="narrow-thead"><tr><th>Service</th><th>Status</th></tr></thead>
        <tbody><tr id="narrow-tr"><td id="narrow-td">API</td><td>Online</td></tr></tbody>
      </table>
    </div>

    <!-- Wide container (800px) for responsive table -->
    <div id="wide-table-wrap" class="raw-table-wrapper" style="width: 800px;" tabindex="0" role="region" aria-label="Wide Table">
      <table class="raw-table">
        <thead id="wide-thead"><tr><th>Service</th><th>Status</th></tr></thead>
        <tbody><tr id="wide-tr"><td>API</td><td>Online</td></tr></tbody>
      </table>
    </div>
  </section>

  <!-- Scoped RawGo Dark Island on the same page -->
  <section id="dark-island" class="raw-scope raw-theme-dark">
    <div id="dark-card" class="raw-card">Dark Mode Card</div>
  </section>

  <pre id="verification-json"></pre>
  <script>
    window.addEventListener("DOMContentLoaded", () => {
      const cs = (id) => window.getComputedStyle(document.getElementById(id));
      const report = {
        legacyBg: cs("legacy-widget").backgroundColor,
        legacyColor: cs("legacy-widget").color,
        legacyPaddingTop: cs("legacy-widget").paddingTop,
        legacyLinkColor: cs("legacy-link").color,
        lightIslandBg: cs("light-island").backgroundColor,
        lightIslandColor: cs("light-island").color,
        darkIslandBg: cs("dark-island").backgroundColor,
        darkIslandColor: cs("dark-island").color,
        darkCardBg: cs("dark-card").backgroundColor,
        btnMinHeight: cs("primary-btn").minHeight,
        disabledOpacity: cs("disabled-btn").opacity,
        errorDisplay: cs("email-error").display,
        invalidBorderWidth: cs("email-input").borderTopWidth,
        ltrBorderLeft: cs("alert-ltr").borderLeftWidth,
        rtlBorderRight: cs("alert-rtl").borderRightWidth,
        narrowTheadDisplay: cs("narrow-thead").display,
        narrowTrDisplay: cs("narrow-tr").display,
        narrowTrDirection: cs("narrow-tr").flexDirection,
        wideTheadDisplay: cs("wide-thead").display,
      };
      document.getElementById("verification-json").textContent = JSON.stringify(report);
    });
  </script>
</body>
</html>`

	if err := os.WriteFile(htmlPath, []byte(htmlDoc), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, chromeBin,
		"--headless=new",
		"--user-data-dir="+t.TempDir(),
		"--disable-gpu",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-background-networking",
		"--dump-dom",
		"file://"+htmlPath,
	)
	cmd.Env = append(os.Environ(), "DBUS_SESSION_BUS_ADDRESS=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("headless Chrome execution failed: %v\n%s", err, string(out))
	}

	dom := string(out)
	startIdx := strings.Index(dom, `<pre id="verification-json">`)
	if startIdx < 0 {
		t.Fatalf("could not find #verification-json in dumped DOM:\n%s", dom)
	}
	jsonPart := dom[startIdx+len(`<pre id="verification-json">`):]
	endIdx := strings.Index(jsonPart, `</pre>`)
	if endIdx < 0 {
		t.Fatalf("could not find closing </pre> in dumped DOM")
	}
	rawJSON := strings.TrimSpace(jsonPart[:endIdx])

	var res map[string]string
	if err := json.Unmarshal([]byte(rawJSON), &res); err != nil {
		t.Fatalf("failed to parse computed style JSON %q: %v", rawJSON, err)
	}

	// 1. Verify legacy host widget outside .raw-scope was NOT restyled
	if res["legacyBg"] != "rgb(254, 249, 195)" || res["legacyPaddingTop"] != "13px" || res["legacyLinkColor"] != "rgb(147, 51, 234)" {
		t.Fatalf("legacy host styles were mutated by rawgo.css in coexistence mode: %+v", res)
	}

	// 2. Verify light and dark theme scopes coexist simultaneously on the same page
	if res["lightIslandBg"] != "rgb(248, 250, 252)" || res["lightIslandColor"] != "rgb(15, 23, 42)" {
		t.Fatalf("unexpected light island computed colors: %+v", res)
	}
	if res["darkIslandBg"] != "rgb(11, 15, 25)" || res["darkIslandColor"] != "rgb(248, 250, 252)" || res["darkCardBg"] != "rgb(17, 24, 39)" {
		t.Fatalf("unexpected dark island computed colors: %+v", res)
	}

	// 3. Verify accessible touch target minimum height (48px / 3rem) and disabled opacity
	if res["btnMinHeight"] != "48px" {
		t.Fatalf("expected button min-block-size 48px, got %q", res["btnMinHeight"])
	}
	if res["disabledOpacity"] != "0.55" {
		t.Fatalf("expected disabled button opacity 0.55, got %q", res["disabledOpacity"])
	}

	// 4. Verify validation error message visibility and non-color 2px border indicator
	if res["errorDisplay"] != "block" || res["invalidBorderWidth"] != "2px" {
		t.Fatalf("expected visible validation error and 2px border, got display=%q border=%q", res["errorDisplay"], res["invalidBorderWidth"])
	}

	// 5. Verify RTL logical properties (border-inline-start-width: 4px)
	if res["ltrBorderLeft"] != "4px" || res["rtlBorderRight"] != "4px" {
		t.Fatalf("expected logical border-inline-start-width to map to 4px left in LTR (%q) and 4px right in RTL (%q)", res["ltrBorderLeft"], res["rtlBorderRight"])
	}

	// 6. Verify @container (width < 600px) responsive table layout vs 800px table layout
	if res["narrowTheadDisplay"] != "none" || res["narrowTrDisplay"] != "flex" || res["narrowTrDirection"] != "column" {
		t.Fatalf("expected narrow @container (<600px) table to stack rows as flex column and hide thead, got: %+v", res)
	}
	if res["wideTheadDisplay"] != "table-header-group" {
		t.Fatalf("expected wide (800px) table thead to remain table-header-group, got %q", res["wideTheadDisplay"])
	}
}
