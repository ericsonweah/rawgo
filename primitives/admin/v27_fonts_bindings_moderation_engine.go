package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// ============================================================================
// 1. WordPress 6.5+ Font Library (`wp_font_family` & `wp_font_face`) Engine
//    Zero external Google Fonts CDN requests — 100% local `@font-face` hosting.
// ============================================================================

// FontFace models a single local `@font-face` variant (`wp_font_face`) within a FontFamily.
type FontFace struct {
	ID           string    `json:"id"`
	FontFamilyID string    `json:"font_family_id"`
	FontFamily   string    `json:"fontFamily"`
	FontStyle    string    `json:"fontStyle"`            // normal | italic | oblique
	FontWeight   string    `json:"fontWeight"`           // e.g. "400", "700", "100 900"
	FontDisplay  string    `json:"fontDisplay"`          // swap (default) | optional | fallback | block
	SizeAdjust   string    `json:"sizeAdjust,omitempty"` // optional @font-face size-adjust (e.g. "100%")
	UnicodeRange string    `json:"unicodeRange,omitempty"`
	Format       string    `json:"format"`    // woff2 | woff | truetype | opentype
	Extension    string    `json:"extension"` // woff2 | woff | ttf | otf
	MIMEType     string    `json:"mime_type"`
	SrcURL       string    `json:"src"`
	Filename     string    `json:"filename"`
	SizeBytes    int       `json:"size_bytes"`
	SHA256       string    `json:"sha256"`
	MediaID      string    `json:"media_id,omitempty"`
	InlineB64    string    `json:"inline_b64,omitempty"` // fallback binary storage if media store is nil
	CreatedAt    time.Time `json:"created_at"`
}

// FontFamily models a WordPress 6.5+ `wp_font_family` entry in Appearance -> Fonts.
type FontFamily struct {
	ID           string          `json:"id"`
	TenantID     string          `json:"tenant_id,omitempty"`
	Slug         string          `json:"slug"`
	Name         string          `json:"name"`
	FontFamily   string          `json:"fontFamily"` // CSS font-family stack, e.g. `"Inter Local", system-ui, sans-serif`
	Category     string          `json:"category"`   // sans-serif | serif | monospace | display
	Preview      string          `json:"preview,omitempty"`
	Enabled      bool            `json:"enabled"`
	ActiveThemes map[string]bool `json:"active_themes,omitempty"` // empty = enabled across all themes when Enabled=true
	FontFaces    []FontFace      `json:"font_faces"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

// FontFamilyInput carries parameters for `SaveFontFamily`.
type FontFamilyInput struct {
	ID         string `json:"id,omitempty"`
	Slug       string `json:"slug,omitempty"`
	Name       string `json:"name"`
	FontFamily string `json:"fontFamily,omitempty"`
	Category   string `json:"category,omitempty"`
	Preview    string `json:"preview,omitempty"`
	Enabled    *bool  `json:"enabled,omitempty"`
}

// FontFaceUploadInput carries parameters and binary font bytes for `UploadFontFace`.
type FontFaceUploadInput struct {
	FontFamilyID string
	Filename     string
	FontStyle    string
	FontWeight   string
	FontDisplay  string
	SizeAdjust   string
	UnicodeRange string
	Data         []byte
}

func v27FontLibrarySettingsKey(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return "__wp_font_library__"
	}
	return "__wp_font_library__:" + tid
}

func detectFontBinaryFormat(filename string, raw []byte) (format, ext, mimeType string, err error) {
	if len(raw) < 4 {
		return "", "", "", errors.New("admin: font file is empty or truncated (minimum 4 bytes)")
	}
	if len(raw) > 12<<20 {
		return "", "", "", errors.New("admin: font file exceeds 12 MiB limit")
	}
	switch {
	case bytes.Equal(raw[:4], []byte("wOF2")):
		return "woff2", "woff2", "font/woff2", nil
	case bytes.Equal(raw[:4], []byte("wOFF")):
		return "woff", "woff", "font/woff", nil
	case bytes.Equal(raw[:4], []byte{0x00, 0x01, 0x00, 0x00}) || bytes.Equal(raw[:4], []byte("true")):
		return "truetype", "ttf", "font/ttf", nil
	case bytes.Equal(raw[:4], []byte("OTTO")):
		return "opentype", "otf", "font/otf", nil
	default:
		return "", "", "", fmt.Errorf("admin: unsupported or invalid font binary signature for %q (expected WOFF2, WOFF, TTF, or OTF)", filename)
	}
}

var (
	safeFontWeightRe  = regexp.MustCompile(`^[0-9]{3}(?:\s+[0-9]{3})?$|^(?:normal|bold|lighter|bolder)$`)
	safeSizeAdjustRe  = regexp.MustCompile(`^[0-9]{1,3}(?:\.[0-9]{1,2})?%$`)
	safeUnicodeRngRe  = regexp.MustCompile(`^[U0-9A-Fa-f+,\-\?\s]+$`)
	unsafeCSSFontChar = regexp.MustCompile(`[;{}<>\\]`)
)

func sanitizeFontFamilyCSSName(primaryName, category string) string {
	clean := unsafeCSSFontChar.ReplaceAllString(strings.TrimSpace(primaryName), "")
	clean = strings.ReplaceAll(clean, `"`, "")
	clean = strings.ReplaceAll(clean, `'`, "")
	if clean == "" {
		clean = "Custom Font"
	}
	generic := "sans-serif"
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "serif":
		generic = "serif"
	case "monospace", "mono":
		generic = "monospace"
	case "display", "system-ui":
		generic = "system-ui, sans-serif"
	}
	return fmt.Sprintf(`"%s", %s`, clean, generic)
}

func extractPrimaryFontFamilyName(stack, fallback string) string {
	first := strings.Split(stack, ",")[0]
	first = strings.Trim(strings.TrimSpace(first), `"'`)
	first = unsafeCSSFontChar.ReplaceAllString(first, "")
	if first == "" {
		return strings.Trim(unsafeCSSFontChar.ReplaceAllString(fallback, ""), `"'`)
	}
	return first
}

func (p *Panel) loadFontFamiliesMap(tenantID string) map[string]FontFamily {
	out := make(map[string]FontFamily)
	if p == nil || p.cms == nil {
		return out
	}
	key := v27FontLibrarySettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["families_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (p *Panel) saveFontFamiliesMap(tenantID string, m map[string]FontFamily) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	key := v27FontLibrarySettingsKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"families_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// ListFontFamilies returns all registered `wp_font_family` entries for tenantID sorted alphabetically by Name.
func (p *Panel) ListFontFamilies(tenantID string) []FontFamily {
	m := p.loadFontFamiliesMap(tenantID)
	out := make([]FontFamily, 0, len(m))
	for _, fam := range m {
		cp := fam
		cp.FontFaces = slices.Clone(fam.FontFaces)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// GetFontFamily retrieves a `wp_font_family` by ID or slug.
func (p *Panel) GetFontFamily(tenantID, idOrSlug string) (FontFamily, bool) {
	tok := strings.TrimSpace(idOrSlug)
	if tok == "" {
		return FontFamily{}, false
	}
	m := p.loadFontFamiliesMap(tenantID)
	if fam, ok := m[tok]; ok {
		return fam, true
	}
	wantSlug := Slugify(tok)
	for _, fam := range m {
		if fam.Slug == wantSlug {
			return fam, true
		}
	}
	return FontFamily{}, false
}

// SaveFontFamily creates or updates a local `wp_font_family` without external font CDN dependencies.
func (p *Panel) SaveFontFamily(ctx context.Context, pr *Principal, in FontFamilyInput) (FontFamily, error) {
	if err := p.checkCapability(ctx, pr, "fonts.manage", "fonts", "edit_theme_options"); err != nil {
		return FontFamily{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		ve := &ValidationError{}
		ve.Add("name", "Font family name is required")
		return FontFamily{}, ve
	}
	slug := Slugify(in.Slug)
	if slug == "" {
		slug = Slugify(name)
	}
	if slug == "" {
		slug = "custom-font"
	}
	cat := strings.ToLower(strings.TrimSpace(in.Category))
	switch cat {
	case "serif", "monospace", "display", "sans-serif":
	default:
		cat = "sans-serif"
	}

	cssStack := strings.TrimSpace(in.FontFamily)
	if cssStack == "" || unsafeCSSFontChar.MatchString(cssStack) {
		cssStack = sanitizeFontFamilyCSSName(name, cat)
	}

	tid := effectiveTenantID(pr, true)
	m := p.loadFontFamiliesMap(tid)
	now := time.Now().UTC()

	var existing *FontFamily
	if cleanID := strings.TrimSpace(in.ID); cleanID != "" {
		if ex, ok := m[cleanID]; ok {
			existing = &ex
		}
	}
	if existing == nil {
		for _, cand := range m {
			if cand.Slug == slug {
				cp := cand
				existing = &cp
				break
			}
		}
	}

	enabled := true
	if existing != nil {
		enabled = existing.Enabled
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}

	var out FontFamily
	if existing != nil {
		out = *existing
		out.Name = name
		out.Slug = slug
		out.FontFamily = cssStack
		out.Category = cat
		if in.Preview != "" {
			out.Preview = strings.TrimSpace(in.Preview)
		}
		out.Enabled = enabled
		out.UpdatedAt = now
	} else {
		out = FontFamily{
			ID:         newRandomID("ffam"),
			TenantID:   tid,
			Slug:       slug,
			Name:       name,
			FontFamily: cssStack,
			Category:   cat,
			Preview:    strings.TrimSpace(in.Preview),
			Enabled:    enabled,
			FontFaces:  []FontFace{},
			CreatedAt:  now,
			UpdatedAt:  now,
		}
	}
	m[out.ID] = out
	if err := p.saveFontFamiliesMap(tid, m); err != nil {
		return FontFamily{}, err
	}
	p.invalidateTenantThemeSnapshots(tid, "")
	p.v10InvalidateTags(ctx, []string{"site", "theme:active"})
	_ = p.recordAudit(ctx, pr, "font_family.saved", "fonts", out.ID, fmt.Sprintf("Saved font family %q (%s)", out.Name, out.Slug), nil)
	return out, nil
}

// DeleteFontFamily removes a `wp_font_family` and all its `wp_font_face` variants.
func (p *Panel) DeleteFontFamily(ctx context.Context, pr *Principal, familyID string) error {
	if err := p.checkCapability(ctx, pr, "fonts.delete", "fonts", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	fam, ok := p.GetFontFamily(tid, familyID)
	if !ok {
		return ErrNotFound
	}
	m := p.loadFontFamiliesMap(tid)
	delete(m, fam.ID)
	if err := p.saveFontFamiliesMap(tid, m); err != nil {
		return err
	}
	p.invalidateTenantThemeSnapshots(tid, "")
	p.v10InvalidateTags(ctx, []string{"site", "theme:active"})
	return p.recordAudit(ctx, pr, "font_family.deleted", "fonts", fam.ID, fmt.Sprintf("Deleted font family %q", fam.Name), nil)
}

// UploadFontFace validates magic bytes (`.woff2`, `.woff`, `.ttf`, `.otf`), stores the local font asset,
// and attaches the `wp_font_face` variant to its parent `wp_font_family`.
func (p *Panel) UploadFontFace(ctx context.Context, pr *Principal, in FontFaceUploadInput) (FontFace, error) {
	if err := p.checkCapability(ctx, pr, "fonts.upload", "fonts", "edit_theme_options"); err != nil {
		return FontFace{}, err
	}
	tid := effectiveTenantID(pr, true)
	fam, ok := p.GetFontFamily(tid, in.FontFamilyID)
	if !ok {
		return FontFace{}, ErrNotFound
	}
	format, ext, mimeType, err := detectFontBinaryFormat(in.Filename, in.Data)
	if err != nil {
		return FontFace{}, err
	}

	style := strings.ToLower(strings.TrimSpace(in.FontStyle))
	if style != "italic" && style != "oblique" {
		style = "normal"
	}
	weight := strings.TrimSpace(in.FontWeight)
	if weight == "" || !safeFontWeightRe.MatchString(weight) {
		weight = "400"
	}
	display := strings.ToLower(strings.TrimSpace(in.FontDisplay))
	switch display {
	case "swap", "optional", "fallback", "block":
	default:
		display = "swap"
	}
	sizeAdj := strings.TrimSpace(in.SizeAdjust)
	if sizeAdj != "" && !safeSizeAdjustRe.MatchString(sizeAdj) {
		sizeAdj = ""
	}
	uRange := strings.TrimSpace(in.UnicodeRange)
	if uRange != "" && !safeUnicodeRngRe.MatchString(uRange) {
		uRange = ""
	}

	faceID := newRandomID("fface")
	sum := sha256.Sum256(in.Data)
	shaHex := hex.EncodeToString(sum[:])
	cleanFilename := firstNonEmpty(strings.TrimSpace(in.Filename), fam.Slug+"-"+weight+"-"+style+"."+ext)

	var mediaID, inlineB64 string
	if p.media != nil {
		actor := "system"
		if pr != nil && pr.ID != "" {
			actor = pr.ID
		}
		if savedMedia, mErr := p.media.Put(ctx, tid, cleanFilename, fam.Name+" "+weight+" "+style, "Font Face", actor, in.Data); mErr == nil {
			mediaID = savedMedia.ID
		}
	}
	if mediaID == "" {
		inlineB64 = base64.StdEncoding.EncodeToString(in.Data)
	}

	face := FontFace{
		ID:           faceID,
		FontFamilyID: fam.ID,
		FontFamily:   extractPrimaryFontFamilyName(fam.FontFamily, fam.Name),
		FontStyle:    style,
		FontWeight:   weight,
		FontDisplay:  display,
		SizeAdjust:   sizeAdj,
		UnicodeRange: uRange,
		Format:       format,
		Extension:    ext,
		MIMEType:     mimeType,
		SrcURL:       fmt.Sprintf("/assets/fonts/%s.%s", faceID, ext),
		Filename:     cleanFilename,
		SizeBytes:    len(in.Data),
		SHA256:       shaHex,
		MediaID:      mediaID,
		InlineB64:    inlineB64,
		CreatedAt:    time.Now().UTC(),
	}

	m := p.loadFontFamiliesMap(tid)
	cur := m[fam.ID]
	// Replace existing identical (weight, style) face or append
	replaced := false
	for i := range cur.FontFaces {
		if cur.FontFaces[i].FontWeight == face.FontWeight && cur.FontFaces[i].FontStyle == face.FontStyle {
			cur.FontFaces[i] = face
			replaced = true
			break
		}
	}
	if !replaced {
		cur.FontFaces = append(cur.FontFaces, face)
	}
	cur.UpdatedAt = time.Now().UTC()
	m[fam.ID] = cur
	if err := p.saveFontFamiliesMap(tid, m); err != nil {
		return FontFace{}, err
	}
	p.invalidateTenantThemeSnapshots(tid, "")
	p.v10InvalidateTags(ctx, []string{"site", "theme:active"})
	_ = p.recordAudit(ctx, pr, "font_face.uploaded", "fonts", face.ID, fmt.Sprintf("Uploaded %s (%s %s) for %q", face.Filename, face.FontWeight, face.FontStyle, fam.Name), nil)
	return face, nil
}

// DeleteFontFace removes a single `wp_font_face` from a `wp_font_family`.
func (p *Panel) DeleteFontFace(ctx context.Context, pr *Principal, familyID, faceID string) error {
	if err := p.checkCapability(ctx, pr, "fonts.delete", "fonts", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	fam, ok := p.GetFontFamily(tid, familyID)
	if !ok {
		return ErrNotFound
	}
	m := p.loadFontFamiliesMap(tid)
	cur := m[fam.ID]
	idx := slices.IndexFunc(cur.FontFaces, func(f FontFace) bool { return f.ID == strings.TrimSpace(faceID) })
	if idx < 0 {
		return ErrNotFound
	}
	cur.FontFaces = slices.Delete(cur.FontFaces, idx, idx+1)
	cur.UpdatedAt = time.Now().UTC()
	m[fam.ID] = cur
	if err := p.saveFontFamiliesMap(tid, m); err != nil {
		return err
	}
	p.invalidateTenantThemeSnapshots(tid, "")
	p.v10InvalidateTags(ctx, []string{"site", "theme:active"})
	return p.recordAudit(ctx, pr, "font_face.deleted", "fonts", faceID, fmt.Sprintf("Deleted font face %s from %q", faceID, fam.Name), nil)
}

// SetFontFamilyThemeActivation toggles whether a FontFamily is active for a specific theme (or globally when themeID == "").
func (p *Panel) SetFontFamilyThemeActivation(ctx context.Context, pr *Principal, familyID, themeID string, active bool) (FontFamily, error) {
	if err := p.checkCapability(ctx, pr, "fonts.toggle", "fonts", "edit_theme_options"); err != nil {
		return FontFamily{}, err
	}
	tid := effectiveTenantID(pr, true)
	fam, ok := p.GetFontFamily(tid, familyID)
	if !ok {
		return FontFamily{}, ErrNotFound
	}
	m := p.loadFontFamiliesMap(tid)
	cur := m[fam.ID]
	th := Slugify(themeID)
	if th == "" {
		cur.Enabled = active
	} else {
		if cur.ActiveThemes == nil {
			cur.ActiveThemes = make(map[string]bool)
		}
		cur.ActiveThemes[th] = active
	}
	cur.UpdatedAt = time.Now().UTC()
	m[fam.ID] = cur
	if err := p.saveFontFamiliesMap(tid, m); err != nil {
		return FontFamily{}, err
	}
	p.invalidateTenantThemeSnapshots(tid, "")
	p.v10InvalidateTags(ctx, []string{"site", "theme:active"})
	return cur, nil
}

// ApplyFontFamilyToThemeSlot binds an uploaded FontFamily's stack to `body`, `heading`, or `mono` in the active theme's `theme.json` styles.
func (p *Panel) ApplyFontFamilyToThemeSlot(ctx context.Context, pr *Principal, familyID, themeID, slot string) (ThemeGlobalStyles, error) {
	if err := p.checkCapability(ctx, pr, "fonts.apply", "fonts", "edit_theme_options"); err != nil {
		return ThemeGlobalStyles{}, err
	}
	tid := effectiveTenantID(pr, true)
	fam, ok := p.GetFontFamily(tid, familyID)
	if !ok {
		return ThemeGlobalStyles{}, ErrNotFound
	}
	th := Slugify(themeID)
	if th == "" {
		th = p.ActiveThemeForTenant(tid).ID
	}
	cur := p.GetThemeGlobalStyles(tid, th)
	cur.ThemeID = th
	switch strings.ToLower(strings.TrimSpace(slot)) {
	case "heading", "headings":
		cur.FontFamilyHeading = fam.FontFamily
	case "mono", "monospace", "code":
		cur.FontFamilyMono = fam.FontFamily
	default:
		cur.FontFamilyBody = fam.FontFamily
	}
	return p.SaveThemeGlobalStyles(ctx, pr, cur)
}

// ResolveFontFaceBinary resolves the raw font bytes, MIME type, and SHA-256 ETag for `/assets/fonts/{face_id}.{ext}`.
func (p *Panel) ResolveFontFaceBinary(ctx context.Context, tenantID, assetFile string) ([]byte, string, string, bool) {
	clean := strings.TrimSpace(strings.TrimPrefix(assetFile, "/"))
	dot := strings.LastIndexByte(clean, '.')
	if dot > 0 {
		clean = clean[:dot]
	}
	if clean == "" {
		return nil, "", "", false
	}
	for _, fam := range p.ListFontFamilies(tenantID) {
		for _, face := range fam.FontFaces {
			if face.ID != clean {
				continue
			}
			if face.MediaID != "" && p.media != nil {
				if _, data, err := p.media.Get(ctx, tenantID, face.MediaID); err == nil && len(data) > 0 {
					return data, face.MIMEType, `"sha256-` + face.SHA256[:12] + `"`, true
				}
			}
			if face.InlineB64 != "" {
				if data, err := base64.StdEncoding.DecodeString(face.InlineB64); err == nil && len(data) > 0 {
					return data, face.MIMEType, `"sha256-` + face.SHA256[:12] + `"`, true
				}
			}
		}
	}
	return nil, "", "", false
}

// ServeHostedFontAssetHTTP serves `/assets/fonts/{face_id}.{ext}` with immutable caching, ETag, and `nosniff`.
func (p *Panel) ServeHostedFontAssetHTTP(w http.ResponseWriter, r *http.Request, tenantID, relFontFile string) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	data, mimeType, etag, ok := p.ResolveFontFaceBinary(r.Context(), tenantID, relFontFile)
	if !ok {
		http.NotFound(w, r)
		return true
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("ETag", etag)
	if adminETagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
	return true
}

// CompileFontLibraryCSS compiles `@font-face` declarations, `--wp--preset--font-family--<slug>` custom properties,
// and `font-size-adjust: from-font` fallback-stability rules for active fonts in `(tenantID, themeID)`.
func (p *Panel) CompileFontLibraryCSS(tenantID, themeID, assetPrefix string) string {
	families := p.ListFontFamilies(tenantID)
	if len(families) == 0 {
		return ""
	}
	th := Slugify(themeID)
	prefix := strings.TrimRight(strings.TrimSpace(assetPrefix), "/")

	var facesBuf, varsBuf strings.Builder
	activeCount := 0
	for _, fam := range families {
		if !fam.Enabled {
			continue
		}
		if len(fam.ActiveThemes) > 0 && th != "" {
			if active, specified := fam.ActiveThemes[th]; specified && !active {
				continue
			}
		}
		activeCount++
		fmt.Fprintf(&varsBuf, "  --wp--preset--font-family--%s: %s;\n", fam.Slug, fam.FontFamily)
		primaryName := extractPrimaryFontFamilyName(fam.FontFamily, fam.Name)
		for _, fc := range fam.FontFaces {
			srcPath := fc.SrcURL
			if prefix != "" && strings.HasPrefix(srcPath, "/") {
				srcPath = prefix + srcPath
			}
			facesBuf.WriteString("  @font-face {\n")
			fmt.Fprintf(&facesBuf, "    font-family: %q;\n", primaryName)
			fmt.Fprintf(&facesBuf, "    font-style: %s;\n", fc.FontStyle)
			fmt.Fprintf(&facesBuf, "    font-weight: %s;\n", fc.FontWeight)
			fmt.Fprintf(&facesBuf, "    font-display: %s;\n", firstNonEmpty(fc.FontDisplay, "swap"))
			if fc.SizeAdjust != "" {
				fmt.Fprintf(&facesBuf, "    size-adjust: %s;\n", fc.SizeAdjust)
			}
			if fc.UnicodeRange != "" {
				fmt.Fprintf(&facesBuf, "    unicode-range: %s;\n", fc.UnicodeRange)
			}
			fmt.Fprintf(&facesBuf, "    src: url(%q) format(%q);\n", srcPath, fc.Format)
			facesBuf.WriteString("  }\n")
		}
	}
	if activeCount == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("\n@layer base {\n")
	out.WriteString(facesBuf.String())
	out.WriteString("  :root {\n")
	out.WriteString(varsBuf.String())
	out.WriteString("  }\n")
	out.WriteString("  body.wp-block-theme-body {\n    font-size-adjust: from-font;\n  }\n")
	out.WriteString("}\n")
	return out.String()
}

// ============================================================================
// 2. WordPress 6.5+ Block Bindings (`wp:metadata` `core/post-meta`) &
//    WordPress 6.3+ Footnotes (`<!-- wp:footnotes -->`) Engine
// ============================================================================

// BlockBindingContext provides post, site, and redaction context to registered BlockBindingSourceResolvers.
type BlockBindingContext struct {
	TenantID   string
	SiteURL    string
	Item       *ContentItem
	Restricted map[string]bool
}

// BlockBindingSourceResolver resolves a single bound value (e.g. `core/post-meta` key `"price"`).
type BlockBindingSourceResolver func(ctx context.Context, p *Panel, bctx BlockBindingContext, args map[string]string) (string, bool)

// BlockBindingSourceSpec models a WordPress 6.5+ `register_block_bindings_source` entry.
type BlockBindingSourceSpec struct {
	Name    string                     `json:"name"`
	Label   string                     `json:"label"`
	Resolve BlockBindingSourceResolver `json:"-"`
}

// RegisterBlockBindingSource registers a custom WordPress 6.5+ Block Bindings source (e.g. `"my-plugin/crm-field"`).
func (p *Panel) RegisterBlockBindingSource(spec BlockBindingSourceSpec) error {
	name := strings.ToLower(strings.TrimSpace(spec.Name))
	if name == "" || !strings.Contains(name, "/") || spec.Resolve == nil {
		return errors.New("admin: block binding source name ('namespace/slug') and Resolve callback are required")
	}
	if spec.Label == "" {
		spec.Label = name
	}
	p.mu.Lock()
	if p.blockBindingSources == nil {
		p.blockBindingSources = make(map[string]BlockBindingSourceSpec)
	}
	p.blockBindingSources[name] = spec
	p.mu.Unlock()
	return nil
}

// BlockBindingSources returns all registered Block Bindings sources sorted by name.
func (p *Panel) BlockBindingSources() []BlockBindingSourceSpec {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]BlockBindingSourceSpec, 0, len(p.blockBindingSources))
	for _, s := range p.blockBindingSources {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (p *Panel) registerDefaultV27BlockBindingsAndFootnotes() {
	// 1. `core/post-meta`: binds block attributes directly to post custom fields / ACF fields (respecting ViewRoles).
	_ = p.RegisterBlockBindingSource(BlockBindingSourceSpec{
		Name:  "core/post-meta",
		Label: "Post Meta & Custom Fields",
		Resolve: func(_ context.Context, _ *Panel, bctx BlockBindingContext, args map[string]string) (string, bool) {
			if bctx.Item == nil || len(bctx.Item.Fields) == 0 {
				return "", false
			}
			key := strings.TrimSpace(firstNonEmpty(args["key"], args["field"]))
			if key == "" || bctx.Restricted[key] || bctx.Restricted[normalizeFieldName(key)] {
				return "", false
			}
			raw, ok := bctx.Item.Fields[key]
			if !ok {
				raw, ok = bctx.Item.Fields[normalizeFieldName(key)]
			}
			if !ok || raw == nil {
				return "", false
			}
			val := strings.TrimSpace(fmt.Sprint(raw))
			if val == "" || val == "<nil>" {
				return "", false
			}
			return val, true
		},
	})

	// 2. `core/post-data`: binds to core post fields (`title`, `slug`, `excerpt`, `date`, `modified`, `permalink`).
	_ = p.RegisterBlockBindingSource(BlockBindingSourceSpec{
		Name:  "core/post-data",
		Label: "Post Data",
		Resolve: func(_ context.Context, pnl *Panel, bctx BlockBindingContext, args map[string]string) (string, bool) {
			if bctx.Item == nil {
				return "", false
			}
			switch strings.ToLower(strings.TrimSpace(firstNonEmpty(args["key"], args["field"]))) {
			case "title":
				return bctx.Item.Title, bctx.Item.Title != ""
			case "slug":
				return bctx.Item.Slug, bctx.Item.Slug != ""
			case "excerpt":
				return bctx.Item.Excerpt, bctx.Item.Excerpt != ""
			case "date":
				return bctx.Item.CreatedAt.UTC().Format("2006-01-02"), true
			case "modified":
				return bctx.Item.UpdatedAt.UTC().Format("2006-01-02"), true
			case "permalink", "link", "url":
				if pnl != nil {
					u := pnl.ContentPermalinkURL(bctx.SiteURL, bctx.TenantID, *bctx.Item)
					return u, u != ""
				}
			}
			return "", false
		},
	})

	// 3. `rawgo/site-data`: binds to site identity (`title`, `tagline`, `url`) or options page (`page` + `key`).
	_ = p.RegisterBlockBindingSource(BlockBindingSourceSpec{
		Name:  "rawgo/site-data",
		Label: "Site Identity & Options",
		Resolve: func(_ context.Context, pnl *Panel, bctx BlockBindingContext, args map[string]string) (string, bool) {
			if pnl == nil {
				return "", false
			}
			if optPage := Slugify(args["page"]); optPage != "" {
				key := strings.TrimSpace(args["key"])
				rootField := normalizeFieldName(key)
				for _, fg := range pnl.MatchFieldGroups(FieldGroupMatchContext{TenantID: bctx.TenantID, OptionsPage: optPage}) {
					for _, f := range fg.Fields {
						if f.Name == rootField && len(f.ViewRoles) > 0 {
							return "", false
						}
					}
				}
				vals := pnl.GetOptionsValues(bctx.TenantID, optPage)
				if v, ok := vals[key]; ok && v != nil {
					s := strings.TrimSpace(fmt.Sprint(v))
					return s, s != ""
				}
				return "", false
			}
			siteTitle, tagline := pnl.resolveSiteIdentity(bctx.TenantID)
			switch strings.ToLower(strings.TrimSpace(args["key"])) {
			case "title", "name":
				return siteTitle, siteTitle != ""
			case "tagline", "description":
				return tagline, tagline != ""
			case "url", "home":
				return bctx.SiteURL, bctx.SiteURL != ""
			}
			return "", false
		},
	})

	// 4. `footnotes` CustomBlockSpec for explicit placement of `<ol class="wp-block-footnotes">` in Block Studio.
	_ = p.RegisterCustomBlock(CustomBlockSpec{
		Type:        "footnotes",
		Label:       "Footnotes (wp:footnotes)",
		Description: "Outputs the numbered footnotes list for all inline footnotes in this post or page.",
		Render: func(_ context.Context, _ ContentBlock) (string, error) {
			return `[footnotes]`, nil
		},
	})
}

func (p *Panel) buildRestrictedPostFieldsSet(tenantID string, item ContentItem) map[string]bool {
	restricted := make(map[string]bool)
	if p == nil {
		return restricted
	}
	groups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:   tenantID,
		PostType:   item.Type,
		PostStatus: string(item.Status),
		TermIDs:    item.TermIDs,
	})
	for _, fg := range groups {
		for _, f := range fg.Fields {
			if len(f.ViewRoles) > 0 {
				restricted[f.Name] = true
			}
		}
	}
	return restricted
}

type wpBlockAttrBindingSpec struct {
	Source string            `json:"source"`
	Args   map[string]string `json:"args"`
}

func (p *Panel) resolveSingleBlockBinding(ctx context.Context, bctx BlockBindingContext, source string, args map[string]string) (string, bool) {
	src := strings.ToLower(strings.TrimSpace(source))
	if src == "" {
		src = "core/post-meta"
	}
	p.mu.RLock()
	spec, ok := p.blockBindingSources[src]
	p.mu.RUnlock()
	if !ok || spec.Resolve == nil {
		return "", false
	}
	return spec.Resolve(ctx, p, bctx, args)
}

func parseShorthandBindingExpr(expr string) (string, map[string]string) {
	trimmed := strings.TrimSpace(expr)
	if strings.HasPrefix(trimmed, "post-data:") {
		return "core/post-data", map[string]string{"key": strings.TrimPrefix(trimmed, "post-data:")}
	}
	if strings.HasPrefix(trimmed, "site:") {
		return "rawgo/site-data", map[string]string{"key": strings.TrimPrefix(trimmed, "site:")}
	}
	if strings.HasPrefix(trimmed, "options:") {
		rest := strings.TrimPrefix(trimmed, "options:")
		if dot := strings.IndexByte(rest, '.'); dot > 0 {
			return "rawgo/site-data", map[string]string{"page": rest[:dot], "key": rest[dot+1:]}
		}
	}
	return "core/post-meta", map[string]string{"key": strings.TrimPrefix(trimmed, "post-meta:")}
}

// ResolveContentBlocksBindings returns a copy of `item.Blocks` with WordPress 6.5+ Block Bindings
// (`Attrs["bindings"]` JSON or `Attrs["bind:text|content|url|alt|caption"]`) resolved against `item.Fields`
// and registered binding sources, honoring `ViewRoles` redaction and URL scheme validation.
func (p *Panel) ResolveContentBlocksBindings(ctx context.Context, tenantID, siteURL string, item ContentItem) ([]ContentBlock, bool) {
	if len(item.Blocks) == 0 {
		return nil, false
	}
	bctx := BlockBindingContext{
		TenantID:   tenantID,
		SiteURL:    siteURL,
		Item:       &item,
		Restricted: p.buildRestrictedPostFieldsSet(tenantID, item),
	}

	out := make([]ContentBlock, len(item.Blocks))
	anyBound := false

	applyAttr := func(blk *ContentBlock, attrName, val string) {
		switch strings.ToLower(strings.TrimSpace(attrName)) {
		case "content", "text", "title":
			blk.Text = val
			anyBound = true
		case "url", "href", "src":
			if IsSafeHrefOrSrc(val) {
				blk.URL = val
				anyBound = true
			}
		case "alt":
			blk.Alt = val
			anyBound = true
		case "caption":
			blk.Caption = val
			anyBound = true
		}
	}

	for i, orig := range item.Blocks {
		blk := orig
		if len(orig.Attrs) > 0 {
			rawJSON := firstNonEmpty(orig.Attrs["bindings"], orig.Attrs["metadata_bindings"])
			if strings.TrimSpace(rawJSON) != "" {
				var bindingMap map[string]wpBlockAttrBindingSpec
				if json.Unmarshal([]byte(rawJSON), &bindingMap) == nil {
					for targetAttr, bSpec := range bindingMap {
						if resolved, ok := p.resolveSingleBlockBinding(ctx, bctx, bSpec.Source, bSpec.Args); ok {
							applyAttr(&blk, targetAttr, resolved)
						}
					}
				}
			}
			for _, attrKey := range []string{"text", "content", "url", "alt", "caption"} {
				if expr := strings.TrimSpace(orig.Attrs["bind:"+attrKey]); expr != "" {
					src, args := parseShorthandBindingExpr(expr)
					if resolved, ok := p.resolveSingleBlockBinding(ctx, bctx, src, args); ok {
						applyAttr(&blk, attrKey, resolved)
					}
				}
			}
		}
		out[i] = blk
	}
	return out, anyBound
}

var wpCommentBlockBindingRe = regexp.MustCompile(`(?is)<!--\s*wp:([a-z0-9_-]+)\s+(\{.*?\})\s*-->(.*?)<!--\s*/wp:[a-z0-9_-]+\s*-->`)

// RenderItemBodyWithBlockBindings evaluates structured `ContentBlock` bindings AND serialized `<!-- wp:... {"metadata":{"bindings":...}} -->`
// block comments against `item`, producing sanitized HTML ready for shortcode & footnote expansion.
func (p *Panel) RenderItemBodyWithBlockBindings(ctx context.Context, tenantID, siteURL string, item ContentItem) string {
	rendered := item.RenderedHTML
	resolvedBlocks, changed := p.ResolveContentBlocksBindings(ctx, tenantID, siteURL, item)
	if !changed {
		resolvedBlocks = item.Blocks
	}
	enrichedBlocks := p.EnrichContentBlocksWithMediaSrcset(ctx, tenantID, siteURL, resolvedBlocks)
	// V39: block-type hooks that opt into "post_content" (`core/post-content` container).
	if hooked, ok := p.ApplyBlockTypeHooks(BlockHookContext{TenantID: tenantID, Kind: "post_content", TargetKey: "post:" + item.ID, Container: "core/post-content"}, enrichedBlocks); ok {
		enrichedBlocks = hooked
		changed = true
	}
	hasMediaImg := false
	for i := range enrichedBlocks {
		if enrichedBlocks[i].Type == "image" && len(enrichedBlocks[i].Attrs) > 0 && enrichedBlocks[i].Attrs["srcset"] != "" {
			hasMediaImg = true
			break
		}
	}
	if changed || hasMediaImg {
		p.mu.RLock()
		customSpecs := make(map[string]CustomBlockSpec, len(p.customBlocks))
		for k, v := range p.customBlocks {
			customSpecs[k] = v
		}
		p.mu.RUnlock()
		if freshHTML, err := RenderBlocksHTMLWithCustom(ctx, enrichedBlocks, customSpecs); err == nil {
			rendered = freshHTML
		}
	} else if rendered == "" && len(item.Blocks) > 0 {
		rendered = RenderBlocksHTML(item.Blocks)
	}

	if !strings.Contains(rendered, "bindings") || !strings.Contains(rendered, "wp:") {
		return rendered
	}
	bctx := BlockBindingContext{
		TenantID:   tenantID,
		SiteURL:    siteURL,
		Item:       &item,
		Restricted: p.buildRestrictedPostFieldsSet(tenantID, item),
	}
	return wpCommentBlockBindingRe.ReplaceAllStringFunc(rendered, func(full string) string {
		sub := wpCommentBlockBindingRe.FindStringSubmatch(full)
		if len(sub) < 4 {
			return full
		}
		blockName := strings.ToLower(sub[1])
		var metaEnv struct {
			Metadata struct {
				Bindings map[string]wpBlockAttrBindingSpec `json:"bindings"`
			} `json:"metadata"`
		}
		if json.Unmarshal([]byte(sub[2]), &metaEnv) != nil || len(metaEnv.Metadata.Bindings) == 0 {
			return full
		}
		inner := sub[3]
		if cSpec, hasContent := metaEnv.Metadata.Bindings["content"]; hasContent {
			if val, ok := p.resolveSingleBlockBinding(ctx, bctx, cSpec.Source, cSpec.Args); ok {
				switch blockName {
				case "heading":
					return fmt.Sprintf(`<h2 class="wp-block-heading">%s</h2>`, html.EscapeString(val))
				default:
					return fmt.Sprintf(`<p>%s</p>`, html.EscapeString(val))
				}
			}
		}
		if uSpec, hasURL := metaEnv.Metadata.Bindings["url"]; hasURL {
			if uVal, ok := p.resolveSingleBlockBinding(ctx, bctx, uSpec.Source, uSpec.Args); ok && IsSafeHrefOrSrc(uVal) {
				lbl := uVal
				if tSpec, hasTxt := metaEnv.Metadata.Bindings["text"]; hasTxt {
					if tVal, okT := p.resolveSingleBlockBinding(ctx, bctx, tSpec.Source, tSpec.Args); okT {
						lbl = tVal
					}
				}
				if blockName == "image" {
					alt := ""
					if aSpec, hasAlt := metaEnv.Metadata.Bindings["alt"]; hasAlt {
						alt, _ = p.resolveSingleBlockBinding(ctx, bctx, aSpec.Source, aSpec.Args)
					}
					return fmt.Sprintf(`<figure class="wp-block-image"><img src=%q alt=%q loading="lazy"></figure>`, html.EscapeString(uVal), html.EscapeString(alt))
				}
				return fmt.Sprintf(`<p><a class="rg-btn rg-btn-primary" href=%q>%s</a></p>`, html.EscapeString(uVal), html.EscapeString(lbl))
			}
		}
		return inner
	})
}

// FootnoteEntry models an entry in WordPress 6.3+ `footnotes` post meta JSON array (`[{"id":"...","content":"..."}]`).
type FootnoteEntry struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

var (
	inlineFootnoteShortcodeRe = regexp.MustCompile(`(?is)\[(?:footnote|fn)\](.*?)\[/(?:footnote|fn)\]`)
	inlineDoubleParenFnRe     = regexp.MustCompile(`\(\(([^()\n]{2,600})\)\)`)
	wpFootnotesPlaceholderRe  = regexp.MustCompile(`(?is)(?:<!--\s*wp:footnotes\s*/-->|<p>\s*\[footnotes\s*/?\]\s*</p>|\[footnotes\s*/?\])`)
	wpSupDataFnRe             = regexp.MustCompile(`(?is)<sup[^>]*\bdata-fn="([a-zA-Z0-9_-]+)"[^>]*>.*?</sup>`)
)

// ExpandFootnotesHTML expands WordPress 6.3+ `footnotes` post meta (`<sup data-fn="...">` + `item.Fields["footnotes"]`)
// as well as inline `[footnote]...[/footnote]` / `[fn]...[/fn]` / `((...))` markers into numbered superscript
// links and an accessible `<ol class="wp-block-footnotes">` list with `↩︎` back-reference links.
func (p *Panel) ExpandFootnotesHTML(item ContentItem, rawHTML string) string {
	hasInline := strings.Contains(rawHTML, "[footnote]") || strings.Contains(rawHTML, "[fn]") ||
		strings.Contains(rawHTML, "((") || strings.Contains(rawHTML, "data-fn=")
	var metaNotes []FootnoteEntry
	if item.Fields != nil {
		if rawFn, ok := item.Fields["footnotes"]; ok && rawFn != nil {
			switch val := rawFn.(type) {
			case string:
				_ = json.Unmarshal([]byte(val), &metaNotes)
			default:
				if b, err := json.Marshal(val); err == nil {
					_ = json.Unmarshal(b, &metaNotes)
				}
			}
		}
	}
	if !hasInline && len(metaNotes) == 0 {
		return wpFootnotesPlaceholderRe.ReplaceAllString(rawHTML, "")
	}

	metaByID := make(map[string]string, len(metaNotes))
	for _, mn := range metaNotes {
		if strings.TrimSpace(mn.ID) != "" && strings.TrimSpace(mn.Content) != "" {
			metaByID[strings.TrimSpace(mn.ID)] = strings.TrimSpace(mn.Content)
		}
	}

	var ordered []FootnoteEntry
	addNote := func(idHint, content string) string {
		n := len(ordered) + 1
		id := Slugify(idHint)
		if id == "" {
			id = fmt.Sprintf("%s-%d", firstNonEmpty(Slugify(item.ID), "post"), n)
		}
		ordered = append(ordered, FootnoteEntry{ID: id, Content: content})
		return fmt.Sprintf(`<sup id="fn-ref-%s" class="fn"><a href="#fn-%s" role="doc-noteref" aria-label="Footnote %d">%d</a></sup>`,
			html.EscapeString(id), html.EscapeString(id), n, n)
	}

	// 1. WordPress `<sup data-fn="uuid">...</sup>` markers backed by `footnotes` post meta
	working := wpSupDataFnRe.ReplaceAllStringFunc(rawHTML, func(full string) string {
		sub := wpSupDataFnRe.FindStringSubmatch(full)
		if len(sub) < 2 {
			return full
		}
		noteText, ok := metaByID[sub[1]]
		if !ok {
			return full
		}
		delete(metaByID, sub[1])
		return addNote(sub[1], noteText)
	})

	// 2. `[footnote]...[/footnote]` & `[fn]...[/fn]`
	working = inlineFootnoteShortcodeRe.ReplaceAllStringFunc(working, func(full string) string {
		sub := inlineFootnoteShortcodeRe.FindStringSubmatch(full)
		if len(sub) < 2 || strings.TrimSpace(sub[1]) == "" {
			return ""
		}
		return addNote("", html.UnescapeString(strings.TrimSpace(sub[1])))
	})

	// 3. `((citation text))` outside `<pre>` / `<code>` blocks
	if strings.Contains(working, "((") {
		working = replaceOutsideCodeBlocks(working, func(seg string) string {
			return inlineDoubleParenFnRe.ReplaceAllStringFunc(seg, func(full string) string {
				sub := inlineDoubleParenFnRe.FindStringSubmatch(full)
				if len(sub) < 2 || strings.TrimSpace(sub[1]) == "" {
					return full
				}
				return addNote("", html.UnescapeString(strings.TrimSpace(sub[1])))
			})
		})
	}

	// Any remaining `footnotes` meta entries not yet referenced inline are appended in order
	for _, mn := range metaNotes {
		if txt, stillUnused := metaByID[strings.TrimSpace(mn.ID)]; stillUnused {
			_ = addNote(mn.ID, txt)
			delete(metaByID, strings.TrimSpace(mn.ID))
		}
	}

	if len(ordered) == 0 {
		return wpFootnotesPlaceholderRe.ReplaceAllString(working, "")
	}

	var listBuf strings.Builder
	listBuf.WriteString(`<ol class="wp-block-footnotes" role="doc-endnotes">`)
	for idx, fn := range ordered {
		num := idx + 1
		fmt.Fprintf(&listBuf, `<li id="fn-%s">%s <a href="#fn-ref-%s" class="wp-block-footnotes-backlink" role="doc-backlink" aria-label="Jump back to footnote %d in the text">&#8617;&#xfe0e;</a></li>`,
			html.EscapeString(fn.ID), renderSafeInlineMarkdown(fn.Content), html.EscapeString(fn.ID), num)
	}
	listBuf.WriteString(`</ol>`)
	footnotesHTML := listBuf.String()

	if wpFootnotesPlaceholderRe.MatchString(working) {
		return wpFootnotesPlaceholderRe.ReplaceAllString(working, footnotesHTML)
	}
	return working + "\n" + footnotesHTML
}

var htmlPreOrCodeSegmentRe = regexp.MustCompile(`(?is)<(?:pre|code)\b[^>]*>.*?</(?:pre|code)>`)

func replaceOutsideCodeBlocks(src string, fn func(string) string) string {
	locs := htmlPreOrCodeSegmentRe.FindAllStringIndex(src, -1)
	if len(locs) == 0 {
		return fn(src)
	}
	var b strings.Builder
	last := 0
	for _, loc := range locs {
		if loc[0] > last {
			b.WriteString(fn(src[last:loc[0]]))
		}
		b.WriteString(src[loc[0]:loc[1]])
		last = loc[1]
	}
	if last < len(src) {
		b.WriteString(fn(src[last:]))
	}
	return b.String()
}

// ============================================================================
// 3. Comment Disallowed Keys, Moderation Hold Queue & Local Heuristic Scorer
// ============================================================================

// CommentModerationDecision captures the deterministic outcome of WordPress Discussion rules + Local Heuristic Spam Scorer.
type CommentModerationDecision struct {
	Status       string   `json:"status"` // approved | pending | spam | trash
	Score        int      `json:"score"`  // 0..100 heuristic spam score
	LinkCount    int      `json:"link_count"`
	MatchedRule  string   `json:"matched_rule"` // e.g. "disallowed_keys", "moderation_keys", "max_links", "previously_approved", "heuristic_spam", "approved"
	Reasons      []string `json:"reasons"`
	TrustedPrior bool     `json:"trusted_prior"`
}

var bbcodeOrRawAnchorRe = regexp.MustCompile(`(?is)(?:\[\s*url\s*=|<\s*a\s+href\s*=|\[\s*link\s*=)`)

func hasRepeatedRuneRun(s string, minRun int) bool {
	var prev rune
	run := 0
	for _, r := range s {
		if unicode.IsSpace(r) {
			run = 0
			prev = 0
			continue
		}
		if r == prev {
			run++
			if run >= minRun {
				return true
			}
		} else {
			prev = r
			run = 1
		}
	}
	return false
}

// ScoreCommentSpamHeuristics runs a zero-dependency Akismet-style local heuristic spam scorer (0..100).
func ScoreCommentSpamHeuristics(in CommentInput, linkCount int, hasPriorApproved bool) (int, []string) {
	score := 0
	var reasons []string

	if strings.TrimSpace(in.HoneypotValue) != "" {
		return 100, []string{"honeypot_triggered"}
	}

	body := strings.TrimSpace(in.Body)
	authorName := strings.TrimSpace(in.AuthorName)
	lowName := strings.ToLower(authorName)

	// 1. BBCode / raw HTML anchor tag injection in plain-text comment body
	if bbcodeOrRawAnchorRe.MatchString(body) {
		score += 55
		reasons = append(reasons, "markup_link_injection")
	}

	// 2. Link flood & URL-to-prose density
	if linkCount >= 5 {
		score += 50
		reasons = append(reasons, fmt.Sprintf("link_flood:%d", linkCount))
	} else if linkCount >= 3 {
		score += 25
		reasons = append(reasons, fmt.Sprintf("multiple_links:%d", linkCount))
	}
	urlChars := 0
	for _, u := range commentURLCountRe.FindAllString(body, -1) {
		urlChars += len(u)
	}
	if len(body) > 0 && urlChars > 0 && float64(urlChars)/float64(len(body)) > 0.55 {
		score += 35
		reasons = append(reasons, "url_heavy_body")
	}

	// 3. URL stuffed into author display name
	if strings.Contains(lowName, "http://") || strings.Contains(lowName, "https://") || strings.Contains(lowName, "www.") {
		score += 35
		reasons = append(reasons, "url_in_author_name")
	}

	// 4. Shouting (all-caps ratio > 70% over >= 20 letters)
	letters, uppers := 0, 0
	for _, r := range body {
		if unicode.IsLetter(r) {
			letters++
			if unicode.IsUpper(r) {
				uppers++
			}
		}
	}
	if letters >= 20 && float64(uppers)/float64(letters) > 0.70 {
		score += 20
		reasons = append(reasons, "excessive_uppercase")
	}

	// 5. Repeated character / repeated token flood
	if hasRepeatedRuneRun(body, 12) {
		score += 25
		reasons = append(reasons, "repeated_char_run")
	}
	words := strings.Fields(strings.ToLower(body))
	if len(words) >= 8 {
		freq := make(map[string]int, len(words))
		maxFreq := 0
		for _, w := range words {
			if len(w) >= 4 {
				freq[w]++
				if freq[w] > maxFreq {
					maxFreq = freq[w]
				}
			}
		}
		if maxFreq >= 5 && float64(maxFreq)/float64(len(words)) >= 0.35 {
			score += 30
			reasons = append(reasons, "repeated_keyword_stuffing")
		}
	}

	// 6. Trust signal discount for known previously-approved authors or signed-in accounts
	if hasPriorApproved {
		score -= 25
	}
	if strings.TrimSpace(in.AuthorID) != "" {
		score -= 30
	}
	return max(0, min(100, score)), reasons
}

func firstMatchedKeyword(haystackLower string, keywords []string) (string, bool) {
	for _, kw := range keywords {
		if kw != "" && strings.Contains(haystackLower, kw) {
			return kw, true
		}
	}
	return "", false
}

// EvaluateCommentModeration evaluates WordPress `Settings -> Discussion` rules (`disallowed_keys`, `moderation_keys`,
// `comment_max_links`, `comment_moderation`, `comment_previously_approved`) AND the Local Heuristic Spam Scorer
// across `author_name`, `author_email`, `author_url`, `author_ip`, `user_agent`, and `body`.
func (p *Panel) EvaluateCommentModeration(tenantID string, in CommentInput) CommentModerationDecision {
	dc := p.GetDiscussionSettings(tenantID)

	authorEmail := strings.ToLower(strings.TrimSpace(in.AuthorEmail))
	hasPriorApproved := false
	if authorEmail != "" && p != nil && p.cms != nil {
		p.cms.mu.RLock()
		for _, existing := range p.cms.Comments {
			if (tenantID == "" || existing.TenantID == "" || existing.TenantID == tenantID) &&
				existing.Status == "approved" && strings.EqualFold(existing.AuthorEmail, authorEmail) {
				hasPriorApproved = true
				break
			}
		}
		p.cms.mu.RUnlock()
	}

	linkCount := len(commentURLCountRe.FindAllString(in.Body, -1))
	if strings.TrimSpace(in.AuthorURL) != "" {
		linkCount++
	}

	score, reasons := ScoreCommentSpamHeuristics(in, linkCount, hasPriorApproved)

	// V35 Local Naive Bayes fusion when tenant corpus has both spam and ham training examples
	if dc.EnableHeuristicSpamScorer {
		if bayesProb, topSpamToks, trained := p.ComputeCommentBayesSpamProb(tenantID, in); trained {
			bayesScore := int(bayesProb*100.0 + 0.5)
			if bayesProb >= 0.72 {
				score = max(score, bayesScore)
				tokHint := "bayes_spam_classifier"
				if len(topSpamToks) > 0 {
					tokHint = "bayes_spam:" + strings.Join(topSpamToks, "+")
				}
				reasons = append(slices.Clone(reasons), tokHint)
			} else if bayesProb <= 0.25 && score < 70 {
				score = max(0, score-15)
			}
		}
	}

	// 1. Honeypot trap
	if strings.TrimSpace(in.HoneypotValue) != "" {
		return CommentModerationDecision{
			Status:       "spam",
			Score:        100,
			LinkCount:    linkCount,
			MatchedRule:  "honeypot",
			Reasons:      reasons,
			TrustedPrior: hasPriorApproved,
		}
	}

	// WordPress `wp_check_comment_disallowed_list` & `check_comment` inspect author, email, URL, body, IP, AND User-Agent!
	haystack := strings.ToLower(strings.Join([]string{
		strings.TrimSpace(in.AuthorName),
		authorEmail,
		strings.TrimSpace(in.AuthorURL),
		strings.TrimSpace(in.AuthorIP),
		strings.TrimSpace(in.UserAgent),
		strings.TrimSpace(in.Body),
	}, "\n"))

	// 2. Disallowed Comment Keys (`disallowed_keys` + CIDR subnet support) -> `trash` or `spam`
	disallowed := splitModerationKeywords(dc.DisallowedKeys)
	if kw, matched := matchesKeywordOrCIDR(haystack, in.AuthorIP, disallowed); matched {
		targetStatus := "spam"
		if dc.DisallowedAction == "trash" {
			targetStatus = "trash"
		}
		return CommentModerationDecision{
			Status:       targetStatus,
			Score:        max(score, 95),
			LinkCount:    linkCount,
			MatchedRule:  "disallowed_keys:" + kw,
			Reasons:      append(slices.Clone(reasons), "disallowed_key:"+kw),
			TrustedPrior: hasPriorApproved,
		}
	}

	// 3. Local Heuristic + Bayes Spam Scorer high-confidence quarantine (`EnableHeuristicSpamScorer`)
	spamThreshold := dc.SpamAutoQuarantineScore
	if spamThreshold <= 0 {
		spamThreshold = 70
	}
	if dc.EnableHeuristicSpamScorer && score >= spamThreshold {
		return CommentModerationDecision{
			Status:       "spam",
			Score:        score,
			LinkCount:    linkCount,
			MatchedRule:  "heuristic_spam",
			Reasons:      reasons,
			TrustedPrior: hasPriorApproved,
		}
	}

	// 4. Manual moderation (`comment_moderation`)
	if dc.CommentModeration {
		return CommentModerationDecision{
			Status:       "pending",
			Score:        score,
			LinkCount:    linkCount,
			MatchedRule:  "comment_moderation",
			Reasons:      append(slices.Clone(reasons), "manual_moderation_required"),
			TrustedPrior: hasPriorApproved,
		}
	}

	// 5. Max hyperlinks hold threshold (`comment_max_links`, WordPress default = 2; 0 disables link check unless >0 configured)
	if dc.CommentMaxLinks > 0 && linkCount >= dc.CommentMaxLinks {
		return CommentModerationDecision{
			Status:       "pending",
			Score:        score,
			LinkCount:    linkCount,
			MatchedRule:  "comment_max_links",
			Reasons:      append(slices.Clone(reasons), fmt.Sprintf("links_%d_gte_%d", linkCount, dc.CommentMaxLinks)),
			TrustedPrior: hasPriorApproved,
		}
	}

	// 6. Comment Moderation Keys (`moderation_keys` + CIDR subnet support)
	modKeys := splitModerationKeywords(dc.ModerationKeys)
	if kw, matched := matchesKeywordOrCIDR(haystack, in.AuthorIP, modKeys); matched {
		return CommentModerationDecision{
			Status:       "pending",
			Score:        score,
			LinkCount:    linkCount,
			MatchedRule:  "moderation_keys:" + kw,
			Reasons:      append(slices.Clone(reasons), "moderation_key:"+kw),
			TrustedPrior: hasPriorApproved,
		}
	}

	// 7. Medium heuristic suspicion (`score >= 45`) holds in moderation queue when heuristic scorer is enabled
	if dc.EnableHeuristicSpamScorer && score >= 45 {
		return CommentModerationDecision{
			Status:       "pending",
			Score:        score,
			LinkCount:    linkCount,
			MatchedRule:  "heuristic_hold",
			Reasons:      reasons,
			TrustedPrior: hasPriorApproved,
		}
	}

	// 8. Previously-approved commenter check (`comment_previously_approved`)
	if dc.CommentPreviouslyApproved && !hasPriorApproved {
		return CommentModerationDecision{
			Status:       "pending",
			Score:        score,
			LinkCount:    linkCount,
			MatchedRule:  "comment_previously_approved",
			Reasons:      append(slices.Clone(reasons), "first_time_commenter"),
			TrustedPrior: false,
		}
	}

	return CommentModerationDecision{
		Status:       "approved",
		Score:        score,
		LinkCount:    linkCount,
		MatchedRule:  "approved",
		Reasons:      reasons,
		TrustedPrior: hasPriorApproved,
	}
}
