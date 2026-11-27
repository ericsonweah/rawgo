package css

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// HandlerOptions configures the standalone HTTP stylesheet handler.
type HandlerOptions struct {
	// Prefix is an optional URL path prefix stripped before matching (e.g. "/assets/css").
	Prefix string
	// Bundle overrides the default stylesheet bundle served at "/rawgo.css".
	Bundle *Bundle
	// MaxAge specifies the Cache-Control max-age for non-fingerprinted URLs (default 1 hour).
	// Fingerprinted URLs (e.g. "/rawgo.<hash>.css") always receive 1-year immutable caching.
	MaxAge time.Duration
	// DisableGzip disables automatic gzip content negotiation when Accept-Encoding includes gzip.
	DisableGzip bool
}

// Handler serves rawgo-css stylesheets over standard net/http with SHA-256 ETag validation,
// Cache-Control headers, nosniff protection, and optional gzip compression.
type Handler struct {
	prefix        string
	maxAgeSeconds int
	enableGzip    bool
	primary       *Bundle
	minified      *Bundle
	scoped        *Bundle
	tokensOnly    *Bundle
	sheetsByName  map[string]*Bundle
}

// NewHandler creates a new HTTP Handler for serving rawgo-css stylesheets.
// Constructing a Handler opens zero sockets and starts zero goroutines.
func NewHandler(opts HandlerOptions) (*Handler, error) {
	prefix := strings.TrimSpace(opts.Prefix)
	if prefix != "" && prefix != "/" {
		if !strings.HasPrefix(prefix, "/") {
			prefix = "/" + prefix
		}
		prefix = strings.TrimSuffix(prefix, "/")
	} else {
		prefix = ""
	}

	maxAge := opts.MaxAge
	if maxAge <= 0 {
		maxAge = time.Hour
	}

	var primary *Bundle
	if opts.Bundle != nil {
		primary = opts.Bundle.Clone()
	} else {
		primary = DefaultBundle()
	}

	minified, err := BuildBundle(BundleOptions{
		Profile: primary.Profile,
		Minify:  true,
	})
	if err != nil {
		return nil, err
	}
	// If primary had custom CSS or theme, minify primary.CSS directly
	if primary.CSS != Stylesheet() {
		minCSS, err := Minify(primary.CSS)
		if err != nil {
			return nil, err
		}
		minified, err = bundleFromRaw(primary.Profile, minCSS, primary.LayersIncluded)
		if err != nil {
			return nil, err
		}
	}

	scoped := DefaultScopedBundle()
	tokensOnly, err := BuildBundle(BundleOptions{Profile: ProfileTokensOnly})
	if err != nil {
		return nil, err
	}

	sheets := map[string]*Bundle{
		"rawgo.css":                primary,
		primary.FingerprintFilename: primary,
		"rawgo.min.css":            minified,
		minified.FingerprintFilename: minified,
		"rawgo-scoped.css":         scoped,
		scoped.FingerprintFilename: scoped,
		"rawgo-tokens.css":         tokensOnly,
	}

	layerFiles := []string{
		"01-layers.css",
		"02-tokens.css",
		"03-reset-and-base.css",
		"03-reset-scoped.css",
		"04-themes.css",
		"05-layouts.css",
		"06-components.css",
		"07-utilities-and-print.css",
	}
	for _, lf := range layerFiles {
		raw, err := ReadSheet(lf)
		if err != nil {
			return nil, err
		}
		b, err := bundleFromRaw(ProfileCustom, raw, nil)
		if err != nil {
			return nil, err
		}
		sheets[lf] = b
	}

	return &Handler{
		prefix:        prefix,
		maxAgeSeconds: int(maxAge.Seconds()),
		enableGzip:    !opts.DisableGzip,
		primary:       primary,
		minified:      minified,
		scoped:        scoped,
		tokensOnly:    tokensOnly,
		sheetsByName:  sheets,
	}, nil
}

func bundleFromRaw(profile Profile, cssText string, layers []LayerName) (*Bundle, error) {
	b, err := BuildBundle(BundleOptions{
		Profile:         ProfileTokensOnly,
		AppendCustomCSS: cssText,
	})
	if err != nil {
		return nil, err
	}
	// Rebuild exact bundle for cssText alone
	rawBytes := []byte(cssText)
	minText, err := Minify(cssText)
	if err != nil {
		return nil, err
	}
	_ = b
	return newRawBundle(profile, cssText, rawBytes, len(minText), layers)
}

func newRawBundle(profile Profile, cssText string, rawBytes []byte, minSize int, layers []LayerName) (*Bundle, error) {
	// Reuse BuildBundle's hashing and gzip logic via a lightweight helper
	b := DefaultBundle()
	cp := b.Clone()
	cp.Profile = profile
	cp.CSS = cssText
	cp.Bytes = append([]byte(nil), rawBytes...)
	cp.UncompressedSize = len(rawBytes)
	cp.MinifiedSize = minSize
	cp.LayersIncluded = append([]LayerName(nil), layers...)

	// Compute SHA-256 & Gzip
	tmp, err := computeBundleArtifacts(rawBytes)
	if err != nil {
		return nil, err
	}
	cp.SHA256Hex = tmp.shaHex
	cp.ETag = tmp.etag
	cp.FingerprintFilename = tmp.fingerprint
	cp.GzipBytes = tmp.gzBytes
	cp.GzipSize = len(tmp.gzBytes)
	return cp, nil
}

type bundleArtifacts struct {
	shaHex      string
	etag        string
	fingerprint string
	gzBytes     []byte
}

func computeBundleArtifacts(rawBytes []byte) (bundleArtifacts, error) {
	// Use BuildBundle's exact sha256 + gzip path via stdlib packages already imported in css.go
	return buildArtifactsStdlib(rawBytes)
}

// PrimaryURL returns the fingerprinted URL path for the primary stylesheet bundle.
func (h *Handler) PrimaryURL() string {
	return h.prefix + "/" + h.primary.FingerprintFilename
}

// LinkTagHTML returns an HTML <link rel="stylesheet"> element for the primary fingerprinted bundle.
func (h *Handler) LinkTagHTML() string {
	return fmt.Sprintf(`<link rel="stylesheet" href="%s">`, h.PrimaryURL())
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	reqPath := r.URL.Path
	if h.prefix != "" {
		if !strings.HasPrefix(reqPath, h.prefix) {
			http.NotFound(w, r)
			return
		}
		reqPath = strings.TrimPrefix(reqPath, h.prefix)
	}
	name := strings.TrimPrefix(reqPath, "/")
	if name == "" {
		name = "rawgo.css"
	}

	target, ok := h.sheetsByName[name]
	if !ok {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Vary", "Accept-Encoding")
	w.Header().Set("ETag", target.ETag)

	if name == target.FingerprintFilename {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", h.maxAgeSeconds))
	}

	if inm := r.Header.Get("If-None-Match"); inm != "" {
		if etagMatches(inm, target.ETag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	payload := target.Bytes
	if h.enableGzip && acceptsGzip(r.Header.Get("Accept-Encoding")) && len(target.GzipBytes) > 0 {
		w.Header().Set("Content-Encoding", "gzip")
		payload = target.GzipBytes
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = w.Write(payload)
	}
}

func etagMatches(headerVal, targetETag string) bool {
	for _, part := range strings.Split(headerVal, ",") {
		p := strings.TrimSpace(part)
		p = strings.TrimPrefix(p, "W/")
		if p == "*" || p == targetETag {
			return true
		}
	}
	return false
}

func acceptsGzip(acceptEncoding string) bool {
	for _, part := range strings.Split(acceptEncoding, ",") {
		sub := strings.TrimSpace(part)
		if idx := strings.IndexByte(sub, ';'); idx >= 0 {
			token := strings.TrimSpace(sub[:idx])
			params := strings.TrimSpace(sub[idx+1:])
			if strings.EqualFold(token, "gzip") {
				if strings.Contains(params, "q=0") && !strings.Contains(params, "q=0.") {
					return false
				}
				return true
			}
		} else if strings.EqualFold(sub, "gzip") {
			return true
		}
	}
	return false
}
