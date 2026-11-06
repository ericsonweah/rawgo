// Package pwa provides RawGo's zero-dependency, production-grade Progressive Web
// Application (PWA) primitive.
//
// It delivers standards-based W3C Web App Manifests, deterministic icon generation,
// safe Service Worker registration and coordinated update lifecycles, bounded and
// resource-aware offline caching, an opt-in persistent IndexedDB outbox with
// server-side idempotency deduplication, uncertain-outcome reconciliation, and
// conflict resolution, plus standards-based Web Push (RFC 8030, RFC 8291 aes128gcm,
// RFC 8292 VAPID ES256)—using only the Go standard library and native vanilla
// browser APIs.
//
// Importing this package never starts goroutines, opens network connections, or
// mutates global application state.
package pwa

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// DisplayMode represents a W3C Web App Manifest display mode.
type DisplayMode string

const (
	DisplayStandalone DisplayMode = "standalone"
	DisplayMinimalUI  DisplayMode = "minimal-ui"
	DisplayFullscreen DisplayMode = "fullscreen"
	DisplayBrowser    DisplayMode = "browser"
)

// TextDirection represents the manifest text direction ("ltr", "rtl", "auto").
type TextDirection string

const (
	DirLTR  TextDirection = "ltr"
	DirRTL  TextDirection = "rtl"
	DirAuto TextDirection = "auto"
)

// Manifest validation and security errors.
var (
	ErrInvalidManifest       = errors.New("pwa: invalid web app manifest")
	ErrOutOfScopeURL         = errors.New("pwa: URL is outside manifest scope or cross-origin")
	ErrUnsafeURL             = errors.New("pwa: unsafe or malformed URL")
	ErrInvalidColor          = errors.New("pwa: invalid CSS color token")
	ErrInvalidIcon           = errors.New("pwa: invalid manifest icon definition")
	ErrInvalidServiceWorker  = errors.New("pwa: invalid service worker configuration")
	ErrInvalidCacheRule      = errors.New("pwa: invalid offline cache rule")
	ErrOutboxRejected        = errors.New("pwa: offline outbox operation rejected")
	ErrIdempotencyMismatch   = errors.New("pwa: idempotency key reused with different request payload")
	ErrVersionConflict       = errors.New("pwa: optimistic concurrency version conflict")
	ErrPushInvalidEndpoint   = errors.New("pwa: invalid or disallowed web push endpoint")
	ErrPushPayloadTooLarge   = errors.New("pwa: web push payload exceeds maximum size")
	ErrPushSubscriptionGone  = errors.New("pwa: web push subscription expired or unsubscribed (404/410)")
	ErrPushForbidden         = errors.New("pwa: unauthorized push subscription access")
	ErrEngineClosed          = errors.New("pwa: engine is shut down")
)

// Icon represents an image resource in a Web App Manifest.
type Icon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes,omitempty"`
	Type    string `json:"type,omitempty"`
	Purpose string `json:"purpose,omitempty"` // "any", "maskable", "monochrome", or space-separated combination
}

// ShortcutItem represents an application shortcut in a Web App Manifest.
type ShortcutItem struct {
	Name        string `json:"name"`
	ShortName   string `json:"short_name,omitempty"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url"`
	Icons       []Icon `json:"icons,omitempty"`
}

// Screenshot represents a promotional/install screenshot in a Web App Manifest.
type Screenshot struct {
	Src        string `json:"src"`
	Sizes      string `json:"sizes,omitempty"`
	Type       string `json:"type,omitempty"`
	FormFactor string `json:"form_factor,omitempty"` // "wide" or "narrow"
	Label      string `json:"label,omitempty"`
}

// ShareTargetFile describes an accepted file field in a Web Share Target.
type ShareTargetFile struct {
	Name   string   `json:"name"`
	Accept []string `json:"accept"`
}

// ShareTargetParams describes the query/form parameter mapping for a Web Share Target.
type ShareTargetParams struct {
	Title string            `json:"title,omitempty"`
	Text  string            `json:"text,omitempty"`
	URL   string            `json:"url,omitempty"`
	Files []ShareTargetFile `json:"files,omitempty"`
}

// ShareTarget configures the Web Share Target API integration in the manifest.
type ShareTarget struct {
	Action  string            `json:"action"`
	Method  string            `json:"method,omitempty"`  // "GET" or "POST"
	Enctype string            `json:"enctype,omitempty"` // "application/x-www-form-urlencoded" or "multipart/form-data"
	Params  ShareTargetParams `json:"params"`
}

// ProtocolHandler registers a custom URL protocol handler (`web+...` or standard permitted scheme).
type ProtocolHandler struct {
	Protocol string `json:"protocol"`
	URL      string `json:"url"`
}

// RelatedApplication identifies a native platform application related to the web app.
type RelatedApplication struct {
	Platform string `json:"platform"`
	URL      string `json:"url,omitempty"`
	ID       string `json:"id,omitempty"`
}

// LaunchHandler configures how the PWA handles launches when a window is already open.
type LaunchHandler struct {
	ClientMode string `json:"client_mode"` // "auto", "navigate-new", "navigate-existing", "focus-existing"
}

// Manifest represents a standards-compliant W3C Web Application Manifest.
type Manifest struct {
	ID                        string               `json:"id,omitempty"`
	Name                      string               `json:"name"`
	ShortName                 string               `json:"short_name,omitempty"`
	Description               string               `json:"description,omitempty"`
	StartURL                  string               `json:"start_url"`
	Scope                     string               `json:"scope"`
	Display                   DisplayMode          `json:"display"`
	DisplayOverride           []string             `json:"display_override,omitempty"`
	Orientation               string               `json:"orientation,omitempty"`
	ThemeColor                string               `json:"theme_color,omitempty"`
	BackgroundColor           string               `json:"background_color,omitempty"`
	Lang                      string               `json:"lang,omitempty"`
	Dir                       TextDirection        `json:"dir,omitempty"`
	Categories                []string             `json:"categories,omitempty"`
	Icons                     []Icon               `json:"icons"`
	Shortcuts                 []ShortcutItem       `json:"shortcuts,omitempty"`
	Screenshots               []Screenshot         `json:"screenshots,omitempty"`
	ShareTarget               *ShareTarget         `json:"share_target,omitempty"`
	ProtocolHandlers          []ProtocolHandler    `json:"protocol_handlers,omitempty"`
	PreferRelatedApplications bool                 `json:"prefer_related_applications,omitempty"`
	RelatedApplications       []RelatedApplication `json:"related_applications,omitempty"`
	LaunchHandler             *LaunchHandler       `json:"launch_handler,omitempty"`
}

var (
	hexColorRe  = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	iconSizeRe  = regexp.MustCompile(`^(?:any|[1-9][0-9]*x[1-9][0-9]*(?:\s+[1-9][0-9]*x[1-9][0-9]*)*)$`)
	safeColorNames = map[string]bool{
		"black": true, "white": true, "transparent": true, "navy": true,
		"slate": true, "royalblue": true, "midnightblue": true, "teal": true,
		"indigo": true, "crimson": true, "darkgreen": true, "darkslategray": true,
	}
	validOrientations = map[string]bool{
		"": true, "any": true, "natural": true, "landscape": true, "portrait": true,
		"portrait-primary": true, "portrait-secondary": true,
		"landscape-primary": true, "landscape-secondary": true,
	}
	validDisplayOverrides = map[string]bool{
		"standalone": true, "minimal-ui": true, "fullscreen": true, "browser": true,
		"window-controls-overlay": true, "tabbed": true, "borderless": true,
	}
	validLaunchClientModes = map[string]bool{
		"auto": true, "navigate-new": true, "navigate-existing": true, "focus-existing": true,
	}
)

// NormalizeAndDefaultManifest applies sensible defaults and normalizes subpath-aware URLs
// before running strict validation.
func NormalizeAndDefaultManifest(m Manifest, basePath, endpointPrefix string) (Manifest, error) {
	normBase := normalizeBasePath(basePath)
	normEndpoint := normalizeEndpointPrefix(normBase, endpointPrefix)

	m.Name = strings.TrimSpace(m.Name)
	m.ShortName = strings.TrimSpace(m.ShortName)
	if m.Name == "" && m.ShortName != "" {
		m.Name = m.ShortName
	}
	if m.ShortName == "" && m.Name != "" {
		if len(m.Name) <= 15 {
			m.ShortName = m.Name
		} else {
			m.ShortName = strings.TrimSpace(m.Name[:12])
		}
	}
	if m.Scope == "" {
		m.Scope = normBase
	}
	if m.StartURL == "" {
		m.StartURL = m.Scope
	}
	if m.ID == "" {
		m.ID = m.StartURL
	}
	if m.Display == "" {
		m.Display = DisplayStandalone
	}
	if m.Dir == "" {
		m.Dir = DirLTR
	}
	if m.Lang == "" {
		m.Lang = "en"
	}
	if m.ThemeColor == "" {
		m.ThemeColor = "#0f172a"
	}
	if m.BackgroundColor == "" {
		m.BackgroundColor = "#ffffff"
	}
	if len(m.Icons) == 0 {
		m.Icons = DefaultManifestIcons(normEndpoint)
	}
	return m, ValidateManifest(m)
}

// DefaultManifestIcons returns the built-in self-contained icon descriptors served by rawgo-pwa.
func DefaultManifestIcons(endpointPrefix string) []Icon {
	ep := strings.TrimRight(endpointPrefix, "/")
	return []Icon{
		{
			Src:     ep + "/icons/icon-192.png",
			Sizes:   "192x192",
			Type:    "image/png",
			Purpose: "any",
		},
		{
			Src:     ep + "/icons/icon-512.png",
			Sizes:   "512x512",
			Type:    "image/png",
			Purpose: "any",
		},
		{
			Src:     ep + "/icons/icon-maskable-512.png",
			Sizes:   "512x512",
			Type:    "image/png",
			Purpose: "maskable",
		},
		{
			Src:     ep + "/icons/icon.svg",
			Sizes:   "any",
			Type:    "image/svg+xml",
			Purpose: "any",
		},
	}
}

// ValidateManifest validates a Web App Manifest against W3C and browser security requirements:
//   - Non-empty Name/ShortName
//   - Safe same-origin relative StartURL, Scope, and ID
//   - StartURL must reside within Scope
//   - Valid Display, DisplayOverride, Orientation, Dir, and LaunchHandler tokens
//   - Valid CSS color tokens for ThemeColor and BackgroundColor
//   - Valid Icons (with safe URLs, sizes, MIME types, and purpose tokens)
//   - Valid Shortcuts, ShareTarget, and ProtocolHandlers constrained within Scope
func ValidateManifest(m Manifest) error {
	if strings.TrimSpace(m.Name) == "" && strings.TrimSpace(m.ShortName) == "" {
		return fmt.Errorf("%w: name or short_name is required", ErrInvalidManifest)
	}
	if containsControlChars(m.Name) || containsControlChars(m.ShortName) || containsControlChars(m.Description) {
		return fmt.Errorf("%w: manifest text fields must not contain control characters", ErrInvalidManifest)
	}

	scopePath, err := validateSameOriginPath(m.Scope)
	if err != nil {
		return fmt.Errorf("%w: invalid scope %q: %v", ErrInvalidManifest, m.Scope, err)
	}
	startPath, err := validateSameOriginPath(m.StartURL)
	if err != nil {
		return fmt.Errorf("%w: invalid start_url %q: %v", ErrInvalidManifest, m.StartURL, err)
	}
	if !isPathWithinScope(startPath, scopePath) {
		return fmt.Errorf("%w: start_url %q is outside manifest scope %q", ErrOutOfScopeURL, m.StartURL, m.Scope)
	}

	if m.ID != "" {
		if _, err := validateSameOriginPath(m.ID); err != nil {
			return fmt.Errorf("%w: invalid id %q: %v", ErrInvalidManifest, m.ID, err)
		}
	}

	switch m.Display {
	case DisplayStandalone, DisplayMinimalUI, DisplayFullscreen, DisplayBrowser:
	default:
		return fmt.Errorf("%w: unsupported display mode %q", ErrInvalidManifest, m.Display)
	}

	for _, do := range m.DisplayOverride {
		if !validDisplayOverrides[strings.TrimSpace(do)] {
			return fmt.Errorf("%w: unsupported display_override value %q", ErrInvalidManifest, do)
		}
	}

	if !validOrientations[strings.TrimSpace(m.Orientation)] {
		return fmt.Errorf("%w: unsupported orientation %q", ErrInvalidManifest, m.Orientation)
	}

	switch m.Dir {
	case "", DirLTR, DirRTL, DirAuto:
	default:
		return fmt.Errorf("%w: unsupported dir %q", ErrInvalidManifest, m.Dir)
	}

	if m.ThemeColor != "" && !isValidCSSColor(m.ThemeColor) {
		return fmt.Errorf("%w: invalid theme_color %q", ErrInvalidColor, m.ThemeColor)
	}
	if m.BackgroundColor != "" && !isValidCSSColor(m.BackgroundColor) {
		return fmt.Errorf("%w: invalid background_color %q", ErrInvalidColor, m.BackgroundColor)
	}

	if len(m.Icons) == 0 {
		return fmt.Errorf("%w: at least one icon is required", ErrInvalidIcon)
	}
	for i, ic := range m.Icons {
		if err := validateIcon(ic); err != nil {
			return fmt.Errorf("icon[%d]: %w", i, err)
		}
	}

	for i, sc := range m.Shortcuts {
		if strings.TrimSpace(sc.Name) == "" {
			return fmt.Errorf("%w: shortcut[%d] name is required", ErrInvalidManifest, i)
		}
		scPath, err := validateSameOriginPath(sc.URL)
		if err != nil {
			return fmt.Errorf("%w: shortcut[%d] invalid url %q: %v", ErrInvalidManifest, i, sc.URL, err)
		}
		if !isPathWithinScope(scPath, scopePath) {
			return fmt.Errorf("%w: shortcut[%d] url %q is outside scope %q", ErrOutOfScopeURL, i, sc.URL, m.Scope)
		}
		for j, ic := range sc.Icons {
			if err := validateIcon(ic); err != nil {
				return fmt.Errorf("shortcut[%d].icons[%d]: %w", i, j, err)
			}
		}
	}

	for i, ss := range m.Screenshots {
		if _, err := validateSameOriginPath(ss.Src); err != nil {
			return fmt.Errorf("%w: screenshot[%d] invalid src %q: %v", ErrInvalidManifest, i, ss.Src, err)
		}
		if ss.Sizes != "" && !iconSizeRe.MatchString(ss.Sizes) {
			return fmt.Errorf("%w: screenshot[%d] invalid sizes %q", ErrInvalidManifest, i, ss.Sizes)
		}
		if ss.FormFactor != "" && ss.FormFactor != "wide" && ss.FormFactor != "narrow" {
			return fmt.Errorf("%w: screenshot[%d] invalid form_factor %q", ErrInvalidManifest, i, ss.FormFactor)
		}
	}

	if m.ShareTarget != nil {
		stPath, err := validateSameOriginPath(m.ShareTarget.Action)
		if err != nil {
			return fmt.Errorf("%w: share_target.action %q: %v", ErrInvalidManifest, m.ShareTarget.Action, err)
		}
		if !isPathWithinScope(stPath, scopePath) {
			return fmt.Errorf("%w: share_target.action %q is outside scope %q", ErrOutOfScopeURL, m.ShareTarget.Action, m.Scope)
		}
		method := strings.ToUpper(strings.TrimSpace(m.ShareTarget.Method))
		if method != "" && method != http.MethodGet && method != http.MethodPost {
			return fmt.Errorf("%w: share_target.method must be GET or POST", ErrInvalidManifest)
		}
		enc := strings.ToLower(strings.TrimSpace(m.ShareTarget.Enctype))
		if enc != "" && enc != "application/x-www-form-urlencoded" && enc != "multipart/form-data" {
			return fmt.Errorf("%w: share_target.enctype %q is invalid", ErrInvalidManifest, m.ShareTarget.Enctype)
		}
		if len(m.ShareTarget.Params.Files) > 0 && (method != http.MethodPost || enc != "multipart/form-data") {
			return fmt.Errorf("%w: share_target with files requires POST and multipart/form-data", ErrInvalidManifest)
		}
	}

	for i, ph := range m.ProtocolHandlers {
		proto := strings.ToLower(strings.TrimSpace(ph.Protocol))
		if proto == "" || (!strings.HasPrefix(proto, "web+") && proto != "mailto" && proto != "irc" && proto != "urn") {
			return fmt.Errorf("%w: protocol_handler[%d] protocol %q must start with web+ or be a safelisted scheme", ErrInvalidManifest, i, ph.Protocol)
		}
		if !strings.Contains(ph.URL, "%s") {
			return fmt.Errorf("%w: protocol_handler[%d] url %q must contain %%s placeholder", ErrInvalidManifest, i, ph.URL)
		}
		testURL := strings.ReplaceAll(ph.URL, "%s", "test")
		phPath, err := validateSameOriginPath(testURL)
		if err != nil {
			return fmt.Errorf("%w: protocol_handler[%d] invalid url %q: %v", ErrInvalidManifest, i, ph.URL, err)
		}
		if !isPathWithinScope(phPath, scopePath) {
			return fmt.Errorf("%w: protocol_handler[%d] url %q is outside scope %q", ErrOutOfScopeURL, i, ph.URL, m.Scope)
		}
	}

	if m.LaunchHandler != nil {
		if !validLaunchClientModes[strings.TrimSpace(m.LaunchHandler.ClientMode)] {
			return fmt.Errorf("%w: unsupported launch_handler.client_mode %q", ErrInvalidManifest, m.LaunchHandler.ClientMode)
		}
	}

	return nil
}

func validateIcon(ic Icon) error {
	if _, err := validateSameOriginPath(ic.Src); err != nil {
		return fmt.Errorf("%w: src %q: %v", ErrInvalidIcon, ic.Src, err)
	}
	if ic.Sizes != "" && !iconSizeRe.MatchString(strings.TrimSpace(ic.Sizes)) {
		return fmt.Errorf("%w: invalid sizes %q (expected WxH or 'any')", ErrInvalidIcon, ic.Sizes)
	}
	if ic.Type != "" {
		t := strings.ToLower(strings.TrimSpace(ic.Type))
		if t != "image/png" && t != "image/svg+xml" && t != "image/webp" && t != "image/x-icon" && t != "image/vnd.microsoft.icon" {
			return fmt.Errorf("%w: unsupported icon MIME type %q", ErrInvalidIcon, ic.Type)
		}
	}
	if ic.Purpose != "" {
		for _, p := range strings.Fields(ic.Purpose) {
			if p != "any" && p != "maskable" && p != "monochrome" {
				return fmt.Errorf("%w: invalid icon purpose token %q", ErrInvalidIcon, p)
			}
		}
	}
	return nil
}

// InstallabilityReport summarizes whether a Manifest meets browser installation criteria
// (such as Chromium's 192x192 + 512x512 icon checks and display mode requirements).
type InstallabilityReport struct {
	Valid              bool     `json:"valid"`
	HasRequiredDisplay bool     `json:"has_required_display"`
	Has192Icon         bool     `json:"has_192_icon"`
	Has512Icon         bool     `json:"has_512_icon"`
	HasMaskableIcon    bool     `json:"has_maskable_icon"`
	Warnings           []string `json:"warnings,omitempty"`
}

// AuditInstallability evaluates a Manifest for practical cross-browser installability criteria.
func AuditInstallability(m Manifest) InstallabilityReport {
	var rep InstallabilityReport
	if err := ValidateManifest(m); err != nil {
		rep.Warnings = append(rep.Warnings, err.Error())
		return rep
	}
	rep.Valid = true
	rep.HasRequiredDisplay = m.Display == DisplayStandalone || m.Display == DisplayMinimalUI || m.Display == DisplayFullscreen
	if !rep.HasRequiredDisplay {
		rep.Warnings = append(rep.Warnings, "display mode 'browser' does not trigger native standalone installation")
	}

	for _, ic := range m.Icons {
		for _, sz := range strings.Fields(ic.Sizes) {
			if sz == "192x192" || sz == "any" {
				rep.Has192Icon = true
			}
			if sz == "512x512" || sz == "any" {
				rep.Has512Icon = true
			}
		}
		for _, p := range strings.Fields(ic.Purpose) {
			if p == "maskable" {
				rep.HasMaskableIcon = true
			}
		}
	}
	if !rep.Has192Icon {
		rep.Warnings = append(rep.Warnings, "missing 192x192 (or 'any') icon recommended for Android/Chromium home screen")
	}
	if !rep.Has512Icon {
		rep.Warnings = append(rep.Warnings, "missing 512x512 (or 'any') icon recommended for splash screens and install prompts")
	}
	return rep
}

// MarshalManifest serializes a validated Manifest into canonical JSON bytes and computes its ETag.
func MarshalManifest(m Manifest) (jsonBytes []byte, etag string, err error) {
	if err := ValidateManifest(m); err != nil {
		return nil, "", err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	etag = `"` + hex.EncodeToString(sum[:12]) + `"`
	return raw, etag, nil
}

func isValidCSSColor(s string) bool {
	trimmed := strings.TrimSpace(s)
	if hexColorRe.MatchString(trimmed) {
		return true
	}
	return safeColorNames[strings.ToLower(trimmed)]
}

func validateSameOriginPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrUnsafeURL
	}
	if containsControlChars(trimmed) {
		return "", ErrUnsafeURL
	}
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, `/\`) || strings.HasPrefix(trimmed, `\`) {
		return "", ErrUnsafeURL
	}
	if !strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("%w: must be an absolute same-origin path starting with '/'", ErrUnsafeURL)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "", ErrUnsafeURL
	}
	if strings.Contains(u.Path, "..") {
		return "", fmt.Errorf("%w: path traversal '..' is forbidden", ErrUnsafeURL)
	}
	if u.Path == "" {
		return "/", nil
	}
	return u.Path, nil
}

// IsPathWithinScope reports whether targetPath is within scopePath under W3C Manifest & Service Worker prefix rules.
func IsPathWithinScope(targetPath, scopePath string) bool {
	t, err := validateSameOriginPath(targetPath)
	if err != nil {
		return false
	}
	s, err := validateSameOriginPath(scopePath)
	if err != nil {
		return false
	}
	return isPathWithinScope(t, s)
}

func isPathWithinScope(targetPath, scopePath string) bool {
	if scopePath == "/" {
		return strings.HasPrefix(targetPath, "/")
	}
	if targetPath == scopePath {
		return true
	}
	scopePrefix := scopePath
	if !strings.HasSuffix(scopePrefix, "/") {
		// In W3C Manifest & Service Worker specs, scope "/app" matches "/app" and "/app/..."
		// whereas scope "/app/" requires the trailing slash unless targetPath == "/app" is normalized.
		return strings.HasPrefix(targetPath, scopePrefix+"/") || strings.HasPrefix(targetPath, scopePrefix)
	}
	return strings.HasPrefix(targetPath, scopePrefix)
}

func normalizeBasePath(basePath string) string {
	b := strings.TrimSpace(basePath)
	if b == "" || b == "/" {
		return "/"
	}
	b = "/" + strings.Trim(b, "/") + "/"
	return b
}

func normalizeEndpointPrefix(basePath, endpoint string) string {
	ep := strings.TrimSpace(endpoint)
	if ep == "" {
		ep = "/_pwa"
	}
	if !strings.HasPrefix(ep, "/") {
		ep = "/" + ep
	}
	ep = "/" + strings.Trim(ep, "/")
	if basePath != "/" && !strings.HasPrefix(ep, strings.TrimRight(basePath, "/")+"/") {
		ep = strings.TrimRight(basePath, "/") + ep
	}
	return ep
}

func containsControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func parseHexColor(hexStr string, fallback [4]uint8) [4]uint8 {
	s := strings.TrimPrefix(strings.TrimSpace(hexStr), "#")
	switch len(s) {
	case 3:
		r, err1 := strconv.ParseUint(strings.Repeat(string(s[0]), 2), 16, 8)
		g, err2 := strconv.ParseUint(strings.Repeat(string(s[1]), 2), 16, 8)
		b, err3 := strconv.ParseUint(strings.Repeat(string(s[2]), 2), 16, 8)
		if err1 == nil && err2 == nil && err3 == nil {
			return [4]uint8{uint8(r), uint8(g), uint8(b), 255}
		}
	case 6:
		r, err1 := strconv.ParseUint(s[0:2], 16, 8)
		g, err2 := strconv.ParseUint(s[2:4], 16, 8)
		b, err3 := strconv.ParseUint(s[4:6], 16, 8)
		if err1 == nil && err2 == nil && err3 == nil {
			return [4]uint8{uint8(r), uint8(g), uint8(b), 255}
		}
	}
	return fallback
}
