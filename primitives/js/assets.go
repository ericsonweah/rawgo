package js

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"
)

// Version is the semantic version of the rawgo-js primitive module and browser assets.
const Version = "1.0.0"

//go:embed assets/*
var embeddedAssets embed.FS

// ErrAssetNotFound is returned when a requested browser asset does not exist.
var ErrAssetNotFound = errors.New("rawgo-js: browser asset not found")

var canonicalAssetOrder = []string{
	"rawgo-js.mjs",
	"reactivity.mjs",
	"dom.mjs",
	"http.mjs",
	"enhance.mjs",
	"diagnostics.mjs",
	"rawgo-js.iife.js",
}

// AssetInfo describes a browser JavaScript asset, its size, SHA-256 digest,
// Subresource Integrity (SRI) token, and immutable fingerprinted filename.
type AssetInfo struct {
	Name              string `json:"name"`
	Size              int    `json:"size"`
	SHA256Hex         string `json:"sha256Hex"`
	SRI               string `json:"sri"`
	FingerprintedName string `json:"fingerprintedName"`
	URL               string `json:"url,omitempty"`
	FingerprintedURL  string `json:"fingerprintedUrl,omitempty"`
}

type cachedAsset struct {
	data []byte
	info AssetInfo
}

var (
	catalogOnce      sync.Once
	catalogByName    map[string]cachedAsset
	catalogByPrint   map[string]string
	catalogInitError error
)

func initCatalog() {
	catalogOnce.Do(func() {
		catalogByName = make(map[string]cachedAsset, len(canonicalAssetOrder))
		catalogByPrint = make(map[string]string, len(canonicalAssetOrder))

		for _, name := range canonicalAssetOrder {
			raw, err := embeddedAssets.ReadFile("assets/" + name)
			if err != nil {
				catalogInitError = fmt.Errorf("rawgo-js: failed reading embedded asset %q: %w", name, err)
				return
			}
			sum := sha256.Sum256(raw)
			hexSum := hex.EncodeToString(sum[:])
			sri := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
			shortHash := hexSum[:12]

			var fingerprinted string
			if strings.HasSuffix(name, ".iife.js") {
				base := strings.TrimSuffix(name, ".iife.js")
				fingerprinted = fmt.Sprintf("%s.%s.iife.js", base, shortHash)
			} else {
				ext := path.Ext(name)
				base := strings.TrimSuffix(name, ext)
				fingerprinted = fmt.Sprintf("%s.%s%s", base, shortHash, ext)
			}

			info := AssetInfo{
				Name:              name,
				Size:              len(raw),
				SHA256Hex:         hexSum,
				SRI:               sri,
				FingerprintedName: fingerprinted,
			}
			catalogByName[name] = cachedAsset{
				data: raw,
				info: info,
			}
			catalogByPrint[fingerprinted] = name
		}
	})
}

// FS returns an read-only fs.FS rooted at the embedded browser assets directory.
func FS() (fs.FS, error) {
	return fs.Sub(embeddedAssets, "assets")
}

// AssetNames returns a copy of the canonical browser asset filenames.
func AssetNames() []string {
	out := make([]string, len(canonicalAssetOrder))
	copy(out, canonicalAssetOrder)
	return out
}

// GetAsset returns the raw bytes and metadata for a canonical or fingerprinted browser asset name.
func GetAsset(name string) ([]byte, AssetInfo, error) {
	initCatalog()
	if catalogInitError != nil {
		return nil, AssetInfo{}, catalogInitError
	}
	clean := strings.TrimPrefix(strings.TrimSpace(name), "/")
	if canonical, ok := catalogByPrint[clean]; ok {
		clean = canonical
	}
	entry, ok := catalogByName[clean]
	if !ok {
		return nil, AssetInfo{}, fmt.Errorf("%w: %s", ErrAssetNotFound, name)
	}
	copied := make([]byte, len(entry.data))
	copy(copied, entry.data)
	return copied, entry.info, nil
}

// AssetBytes returns the raw bytes of a canonical or fingerprinted browser asset.
func AssetBytes(name string) ([]byte, error) {
	b, _, err := GetAsset(name)
	return b, err
}

// SubresourceIntegrity returns the `sha256-...` SRI attribute value for the named asset.
func SubresourceIntegrity(name string) (string, error) {
	_, info, err := GetAsset(name)
	if err != nil {
		return "", err
	}
	return info.SRI, nil
}

func normalizeURLPrefix(urlPrefix string) string {
	trimmed := strings.TrimSpace(urlPrefix)
	if trimmed == "" {
		return "/_js"
	}
	if !strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "./") && !strings.HasPrefix(trimmed, "../") && !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		trimmed = "/" + trimmed
	}
	return strings.TrimRight(trimmed, "/")
}

// Manifest returns a map of canonical asset names to their AssetInfo populated with URLs for urlPrefix.
func Manifest(urlPrefix string) (map[string]AssetInfo, error) {
	initCatalog()
	if catalogInitError != nil {
		return nil, catalogInitError
	}
	prefix := normalizeURLPrefix(urlPrefix)
	out := make(map[string]AssetInfo, len(catalogByName))
	for name, entry := range catalogByName {
		info := entry.info
		info.URL = prefix + "/" + info.Name
		info.FingerprintedURL = prefix + "/" + info.FingerprintedName
		out[name] = info
	}
	return out, nil
}

type importMapPayload struct {
	Imports   map[string]string `json:"imports"`
	Integrity map[string]string `json:"integrity"`
}

// ImportMapJSON generates a browser `<script type="importmap">` JSON payload mapping
// bare specifiers (`"rawgo-js"`, `"rawgo-js/reactivity"`, `"rawgo-js/dom"`, `"rawgo-js/http"`,
// `"rawgo-js/enhance"`, `"rawgo-js/diagnostics"`) to their fingerprinted URLs and SRI hashes.
func ImportMapJSON(urlPrefix string) (string, error) {
	manifest, err := Manifest(urlPrefix)
	if err != nil {
		return "", err
	}
	specifiers := map[string]string{
		"rawgo-js":             "rawgo-js.mjs",
		"rawgo-js/reactivity":  "reactivity.mjs",
		"rawgo-js/dom":         "dom.mjs",
		"rawgo-js/http":        "http.mjs",
		"rawgo-js/enhance":     "enhance.mjs",
		"rawgo-js/diagnostics": "diagnostics.mjs",
	}
	payload := importMapPayload{
		Imports:   make(map[string]string, len(specifiers)+6),
		Integrity: make(map[string]string, len(specifiers)),
	}
	prefix := normalizeURLPrefix(urlPrefix)
	for spec, file := range specifiers {
		info := manifest[file]
		payload.Imports[spec] = info.FingerprintedURL
		// Also map relative sibling imports so fingerprinted entrypoints resolve their siblings deterministically
		payload.Imports[prefix+"/"+file] = info.FingerprintedURL
		payload.Integrity[info.FingerprintedURL] = info.SRI
	}
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// ImportMapHTML returns a `<script type="importmap">` HTML snippet and the corresponding
// `'sha256-...'` Content Security Policy script-src hash for the inline importmap content.
func ImportMapHTML(urlPrefix string, nonce string) (template.HTML, string, error) {
	jsonText, err := ImportMapJSON(urlPrefix)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(jsonText))
	cspHash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"

	var nonceAttr string
	if cleanNonce := strings.TrimSpace(nonce); cleanNonce != "" {
		nonceAttr = fmt.Sprintf(` nonce="%s"`, template.HTMLEscapeString(cleanNonce))
	}
	tag := fmt.Sprintf(`<script type="importmap"%s>%s</script>`, nonceAttr, jsonText)
	return template.HTML(tag), cspHash, nil
}

// ScriptTagHTML returns a `<script>` tag with Subresource Integrity (`integrity="sha256-..."`)
// and `crossorigin="anonymous"` for the specified entrypoint (defaulting to `"rawgo-js.mjs"`).
func ScriptTagHTML(urlPrefix string, entrypoint string, nonce string) (template.HTML, error) {
	if strings.TrimSpace(entrypoint) == "" {
		entrypoint = "rawgo-js.mjs"
	}
	manifest, err := Manifest(urlPrefix)
	if err != nil {
		return "", err
	}
	info, ok := manifest[entrypoint]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrAssetNotFound, entrypoint)
	}
	var nonceAttr string
	if cleanNonce := strings.TrimSpace(nonce); cleanNonce != "" {
		nonceAttr = fmt.Sprintf(` nonce="%s"`, template.HTMLEscapeString(cleanNonce))
	}
	typeAttr := ` type="module"`
	if strings.HasSuffix(info.Name, ".iife.js") {
		typeAttr = ` defer`
	}
	tag := fmt.Sprintf(
		`<script%s src="%s" integrity="%s" crossorigin="anonymous"%s></script>`,
		typeAttr,
		template.HTMLEscapeString(info.FingerprintedURL),
		template.HTMLEscapeString(info.SRI),
		nonceAttr,
	)
	return template.HTML(tag), nil
}

// NewAssetHandler returns an http.Handler that serves embedded rawgo-js browser assets
// under urlPrefix with ETag/If-None-Match conditional caching, immutable fingerprinted caching,
// strict MIME types (`text/javascript; charset=utf-8`), and `X-Content-Type-Options: nosniff`.
func NewAssetHandler(urlPrefix string) http.Handler {
	initCatalog()
	prefix := normalizeURLPrefix(urlPrefix)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if catalogInitError != nil {
			http.Error(w, "asset catalog initialization error", http.StatusInternalServerError)
			return
		}

		reqPath := r.URL.Path
		if strings.HasPrefix(reqPath, prefix+"/") {
			reqPath = strings.TrimPrefix(reqPath, prefix+"/")
		} else {
			reqPath = strings.TrimPrefix(reqPath, "/")
		}

		if reqPath == "" || strings.Contains(reqPath, "..") || strings.Contains(reqPath, "/") || strings.Contains(reqPath, `\`) {
			http.NotFound(w, r)
			return
		}

		isFingerprinted := false
		canonicalName := reqPath
		if mapped, ok := catalogByPrint[reqPath]; ok {
			canonicalName = mapped
			isFingerprinted = true
		}

		entry, ok := catalogByName[canonicalName]
		if !ok {
			http.NotFound(w, r)
			return
		}

		etag := fmt.Sprintf(`"%s"`, entry.info.SRI)
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("ETag", etag)
		if isFingerprinted {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=300, must-revalidate")
		}

		if inm := r.Header.Get("If-None-Match"); inm != "" {
			if inm == etag || inm == "*" {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}

		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(entry.data)
		}
	})
}

var (
	importBlockRE = regexp.MustCompile(`(?m)^import\s+[\s\S]*?from\s+['"]\.\/[a-zA-Z0-9_-]+\.mjs['"];?\s*\n?`)
	exportBlockRE = regexp.MustCompile(`(?m)^export\s*\{[\s\S]*?\};?\s*\n?`)
	exportDeclRE  = regexp.MustCompile(`(?m)^export\s+(const|let|var|function|async\s+function|class)\s+`)
)

// BuildIIFEBundle deterministically combines the modular ES module sources into
// the standalone classic-script IIFE bundle (`rawgo-js.iife.js`).
// Used by tests to verify that `assets/rawgo-js.iife.js` never drifts from the `.mjs` modules.
func BuildIIFEBundle() ([]byte, error) {
	moduleOrder := []string{
		"diagnostics.mjs",
		"reactivity.mjs",
		"dom.mjs",
		"http.mjs",
		"enhance.mjs",
		"rawgo-js.mjs",
	}

	var buf bytes.Buffer
	buf.WriteString("// rawgo-js v" + Version + " — Classic Script (IIFE) Bundle\n")
	buf.WriteString("// Generated deterministically from rawgo-js ES module sources. Zero third-party dependencies.\n")
	buf.WriteString("// Exposes globalThis.RawGoJS without auto-mounting unless [data-rg-auto-mount] is present on the script tag.\n")
	buf.WriteString("(function (global) {\n  'use strict';\n\n")

	for _, modName := range moduleOrder {
		raw, err := embeddedAssets.ReadFile("assets/" + modName)
		if err != nil {
			return nil, err
		}
		src := string(raw)
		src = importBlockRE.ReplaceAllString(src, "")
		src = exportBlockRE.ReplaceAllString(src, "")
		src = exportDeclRE.ReplaceAllString(src, "$1 ")

		buf.WriteString("  // --- Module: " + modName + " ---\n")
		for _, line := range strings.Split(strings.TrimSpace(src), "\n") {
			if line == "" {
				buf.WriteString("\n")
			} else {
				buf.WriteString("  " + line + "\n")
			}
		}
		buf.WriteString("\n")
	}

	buf.WriteString(`  const RawGoJS = Object.freeze({
    Version,
    SIGNAL_BRAND,
    CircularDependencyError,
    SecurityPolicyError,
    ExpressionSyntaxError,
    RequestOutcomeError,
    isSignal,
    signal,
    computed,
    effect,
    batch,
    untracked,
    createScope,
    isSafeURL,
    parseStateJSON,
    sanitizeHTML,
    setSafeHTML,
    evalExpr,
    execStatement,
    getPathValue,
    setPathValue,
    announce,
    routeFocus,
    prefersReducedMotion,
    withViewTransition,
    resolveCSRFToken,
    createRequestPool,
    bindFormValidationErrors,
    clearFormValidationErrors,
    defineBehavior,
    createReactiveState,
    mount,
    enhance,
    createApp,
    createDiagnostics,
    redactDiagnosticData,
  });

  global.RawGoJS = RawGoJS;

  if (typeof document !== 'undefined' && document.currentScript && document.currentScript.hasAttribute('data-rg-auto-mount')) {
    const selector = document.currentScript.getAttribute('data-rg-auto-mount') || '[data-rg-scope]';
    const boot = () => {
      const roots = document.querySelectorAll(selector);
      for (const root of Array.from(roots)) {
        mount(root);
      }
    };
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', boot, { once: true });
    } else {
      boot();
    }
  }
})(typeof globalThis !== 'undefined' ? globalThis : typeof window !== 'undefined' ? window : this);
`)
	return buf.Bytes(), nil
}
