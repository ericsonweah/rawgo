package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/mail"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Customizer Dedicated Additional CSS Revisions & Header/Background Media
// ============================================================================

// AdditionalCSSRevision captures a point-in-time snapshot of Customizer Additional CSS
// so operators can inspect and roll back custom CSS independently of theme tokens/templates.
type AdditionalCSSRevision struct {
	RevisionID string    `json:"revision_id"`
	ThemeID    string    `json:"theme_id"`
	TenantID   string    `json:"tenant_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	AuthorID   string    `json:"author_id,omitempty"`
	AuthorName string    `json:"author_name,omitempty"`
	CSS        string    `json:"css"`
	ByteLength int       `json:"byte_length"`
	Summary    string    `json:"summary"`
}

func v23CSSRevsSettingsKey(tid, themeID string) string {
	th := Slugify(themeID)
	if strings.TrimSpace(tid) == "" {
		return "__css_revs__:" + th
	}
	return "__css_revs__:" + strings.TrimSpace(tid) + ":" + th
}

func (p *Panel) appendAdditionalCSSRevision(tid, themeID string, pr *Principal, css, summary string) {
	if p == nil || p.cms == nil {
		return
	}
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	authorID, authorName := "system", "System"
	if pr != nil {
		if pr.ID != "" {
			authorID = pr.ID
		}
		if pr.Name != "" {
			authorName = pr.Name
		}
	}

	existing := p.ListAdditionalCSSRevisions(tid, thID)
	// Skip duplicate consecutive snapshots when CSS text is identical.
	if len(existing) > 0 && existing[0].CSS == css && strings.HasPrefix(summary, "Published") {
		return
	}

	rev := AdditionalCSSRevision{
		RevisionID: newRandomID("cssrev"),
		ThemeID:    thID,
		TenantID:   strings.TrimSpace(tid),
		CreatedAt:  time.Now().UTC(),
		AuthorID:   authorID,
		AuthorName: authorName,
		CSS:        css,
		ByteLength: len(css),
		Summary:    summary,
	}

	// Store chronological oldest -> newest (capped at 24 revisions).
	chron := make([]AdditionalCSSRevision, 0, len(existing)+1)
	for i := len(existing) - 1; i >= 0; i-- {
		chron = append(chron, existing[i])
	}
	chron = append(chron, rev)
	if len(chron) > 24 {
		chron = chron[len(chron)-24:]
	}
	rawJSON, err := json.Marshal(chron)
	if err != nil {
		return
	}

	key := v23CSSRevsSettingsKey(tid, thID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"revisions_json": string(rawJSON)}
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()
}

// ListAdditionalCSSRevisions returns saved Additional CSS revisions for (tenantID, themeID), newest first.
func (p *Panel) ListAdditionalCSSRevisions(tenantID, themeID string) []AdditionalCSSRevision {
	if p == nil || p.cms == nil {
		return nil
	}
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tenantID).ID
	}
	key := v23CSSRevsSettingsKey(tenantID, thID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var rawStr string
	if rec != nil {
		rawStr, _ = rec["revisions_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(rawStr) == "" {
		return nil
	}
	var chron []AdditionalCSSRevision
	if err := json.Unmarshal([]byte(rawStr), &chron); err != nil || len(chron) == 0 {
		return nil
	}
	out := make([]AdditionalCSSRevision, len(chron))
	for i := range chron {
		out[i] = chron[len(chron)-1-i]
	}
	return out
}

// RollbackAdditionalCSSRevision restores Customizer Additional CSS to a historical CSS revision
// without overwriting Colors, Typography, Homepage Settings, or Template overrides.
func (p *Panel) RollbackAdditionalCSSRevision(ctx context.Context, pr *Principal, themeID, cssRevisionID string) (AdditionalCSSRevision, error) {
	if err := p.checkCapability(ctx, pr, "customizer.save", "themes", "customize"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "customizer.save", "themes", "edit_theme_options"); err2 != nil {
			return AdditionalCSSRevision{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	revs := p.ListAdditionalCSSRevisions(tid, thID)
	var target *AdditionalCSSRevision
	want := strings.TrimSpace(cssRevisionID)
	for i := range revs {
		if revs[i].RevisionID == want {
			cp := revs[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return AdditionalCSSRevision{}, ErrNotFound
	}
	cleanCSS, err := SanitizeCustomStylesheetCSS(target.CSS)
	if err != nil {
		return AdditionalCSSRevision{}, err
	}

	custKey := v13TenantKey(tid, thID)
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		cur := p.cms.AppearanceCustomizer[custKey]
		cur.ThemeID = thID
		cur.TenantID = tid
		cur.Status = "published"
		cur.AdditionalCSS = cleanCSS
		if cur.DraftChangeset != nil {
			cur.DraftChangeset.AdditionalCSS = cleanCSS
		}
		cur.UpdatedAt = time.Now().UTC()
		p.cms.AppearanceCustomizer[custKey] = cur
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return AdditionalCSSRevision{}, err
		}
		p.cms.mu.Unlock()
	}

	p.appendAdditionalCSSRevision(tid, thID, pr, cleanCSS, "Rolled back CSS to "+target.RevisionID)
	p.appendThemeRevision(tid, thID, pr, "Rolled back Additional CSS to "+target.RevisionID)
	p.invalidateTenantThemeSnapshots(tid, thID)
	p.v10InvalidateTags(ctx, []string{"theme:active", "site"})
	_ = p.recordAudit(ctx, pr, "customizer.css_rollback", "themes", thID, fmt.Sprintf("Rolled back Additional CSS for %q to %s", thID, target.RevisionID), nil)
	return *target, nil
}

// RenderPublicCustomizerMediaBannerHTML renders the Customizer Header Image banner (if configured)
// using semantic <img> markup so strict CSP (`style-src 'self'; img-src 'self'`) is preserved without inline styles.
func (p *Panel) RenderPublicCustomizerMediaBannerHTML(ctx context.Context, tenantID, themeID string, includeDraft bool, pathHref func(string) string) (headerHTML string, bgImgHTML string) {
	cust := p.GetCustomizerState(tenantID, themeID, includeDraft)
	if cust.HeaderImageMediaID != "" && p.media != nil {
		if m, _, err := p.media.Get(ctx, tenantID, cust.HeaderImageMediaID); err == nil && m.URL != "" {
			hCls := "wp-custom-header wp-custom-header-" + firstNonEmpty(Slugify(cust.HeaderBannerHeight), "standard")
			wAttr, hAttr := 1200, 360
			if m.Width > 0 && m.Height > 0 {
				wAttr, hAttr = m.Width, m.Height
			}
			alt := firstNonEmpty(m.AltText, cust.SiteTitle)
			var hb strings.Builder
			fmt.Fprintf(&hb, `<div class="%s"><img class="wp-custom-header-img" src="%s" alt="%s" width="%d" height="%d" fetchpriority="high">`,
				html.EscapeString(hCls), html.EscapeString(m.URL), html.EscapeString(alt), wAttr, hAttr)
			if txt := strings.TrimSpace(cust.HeaderOverlayText); txt != "" {
				fmt.Fprintf(&hb, `<div class="wp-custom-header-caption"><span>%s</span></div>`, html.EscapeString(txt))
			}
			hb.WriteString(`</div>`)
			headerHTML = hb.String()
		}
	}
	if cust.BackgroundImageMediaID != "" && p.media != nil {
		if m, _, err := p.media.Get(ctx, tenantID, cust.BackgroundImageMediaID); err == nil && m.URL != "" {
			fitCls := "wp-custom-bg-media is-cover"
			if cust.BackgroundSize == "contain" {
				fitCls = "wp-custom-bg-media is-contain"
			}
			bgImgHTML = fmt.Sprintf(`<img class="%s" src="%s" alt="" aria-hidden="true" loading="lazy">`,
				fitCls, html.EscapeString(m.URL))
		}
	}
	return headerHTML, bgImgHTML
}

// ============================================================================
// 2. Native WordPress Post Formats & Core Shortcodes (`[gallery]`, `[caption]`, `[audio]`, `[video]`)
// ============================================================================

// PostFormatSpec defines one of the 10 standard WordPress Post Formats.
type PostFormatSpec struct {
	Slug        string `json:"slug"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// StandardPostFormats returns all 10 native WordPress Post Formats in canonical order.
func StandardPostFormats() []PostFormatSpec {
	return []PostFormatSpec{
		{Slug: "standard", Label: "Standard", Description: "Default article layout with full header and body."},
		{Slug: "aside", Label: "Aside", Description: "Brief note or update typically styled without a prominent title."},
		{Slug: "gallery", Label: "Gallery", Description: "Visual gallery of images (`[gallery]` or image blocks)."},
		{Slug: "link", Label: "Link", Description: "External link share highlighting the destination URL."},
		{Slug: "image", Label: "Image", Description: "Single photograph or illustration showcase."},
		{Slug: "quote", Label: "Quote", Description: "Quotation with prominent blockquote and attribution."},
		{Slug: "status", Label: "Status", Description: "Short microblog status update."},
		{Slug: "video", Label: "Video", Description: "Single video or embedded `[video]` presentation."},
		{Slug: "audio", Label: "Audio", Description: "Podcast episode or `[audio]` stream."},
		{Slug: "chat", Label: "Chat", Description: "Monospace dialogue or transcript."},
	}
}

// NormalizePostFormat normalizes raw into one of the 10 WordPress Post Format slugs (defaulting to "standard").
func NormalizePostFormat(raw string) string {
	s := Slugify(strings.TrimSpace(raw))
	if s == "" || s == "0" {
		return "standard"
	}
	for _, pf := range StandardPostFormats() {
		if pf.Slug == s {
			return pf.Slug
		}
	}
	return "standard"
}

// PostFormatOf extracts the normalized WordPress Post Format of a ContentItem.
func PostFormatOf(item ContentItem) string {
	if item.Fields == nil {
		return "standard"
	}
	if raw, ok := item.Fields["post_format"]; ok && raw != nil {
		return NormalizePostFormat(fmt.Sprint(raw))
	}
	return "standard"
}

// PostFormatLabel returns the human-readable WordPress label for a Post Format slug.
func PostFormatLabel(slug string) string {
	norm := NormalizePostFormat(slug)
	for _, pf := range StandardPostFormats() {
		if pf.Slug == norm {
			return pf.Label
		}
	}
	return "Standard"
}

var (
	shortcodeAttrRe    = regexp.MustCompile(`([a-zA-Z0-9_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s\]"']+))`)
	captionEnclosingRe = regexp.MustCompile(`(?is)\[caption([^\]]*)\](.*?)\[/caption\]`)
	selfShortcodeRe    = regexp.MustCompile(`(?is)\[(gallery|caption|audio|video)(\s[^\]]*)?/?\](?:.*?\[/(?:audio|video)\])?`)
	captionImgExtract  = regexp.MustCompile(`(?is)^(\s*(?:<a\b[^>]*>\s*)?<img\b[^>]*>(?:\s*</a>)?)(.*)$`)
	shortcodeUnautopRe = regexp.MustCompile(`(?is)<p>\s*(<(?:figure\b[^>]*>.*?</figure>|div\s+class="gallery\b[^>]*>.*?</div>))\s*</p>`)
)

func parseShortcodeAttrs(attrStr string) map[string]string {
	out := make(map[string]string)
	for _, m := range shortcodeAttrRe.FindAllStringSubmatch(attrStr, -1) {
		key := strings.ToLower(strings.TrimSpace(m[1]))
		val := m[2]
		if val == "" && m[3] != "" {
			val = m[3]
		} else if val == "" && m[4] != "" {
			val = m[4]
		}
		out[key] = html.UnescapeString(strings.TrimSpace(val))
	}
	return out
}

// ExpandCoreShortcodesHTML expands native WordPress `[caption]`, `[gallery]`, `[audio]`, and `[video]`
// shortcodes into strict-CSP semantic HTML (`<figure>`, `<figcaption>`, `<audio controls>`, `<video controls>`).
func (p *Panel) ExpandCoreShortcodesHTML(ctx context.Context, tenantID, rawHTML string) string {
	if !strings.Contains(rawHTML, "[") {
		return rawHTML
	}
	// Note: RenderBlocksHTML html-escapes quotes inside paragraph text (`&quot;` / `&#34;` / `&#39;`).
	// Normalize escaped quotes inside shortcode brackets before matching.
	out := normalizeEscapedShortcodeBrackets(rawHTML)

	// 1. Enclosing `[caption ...]<img ...> Caption text[/caption]`
	out = captionEnclosingRe.ReplaceAllStringFunc(out, func(full string) string {
		sub := captionEnclosingRe.FindStringSubmatch(full)
		if len(sub) < 3 {
			return full
		}
		return p.renderCaptionShortcodeHTML(ctx, tenantID, parseShortcodeAttrs(sub[1]), strings.TrimSpace(sub[2]))
	})

	// 2. Self-closing / media shortcodes: `[gallery]`, `[caption]`, `[audio]`, `[video]`
	out = selfShortcodeRe.ReplaceAllStringFunc(out, func(full string) string {
		sub := selfShortcodeRe.FindStringSubmatch(full)
		if len(sub) < 2 {
			return full
		}
		tag := strings.ToLower(sub[1])
		attrs := parseShortcodeAttrs(sub[2])

		switch tag {
		case "gallery":
			return p.renderGalleryShortcodeHTML(ctx, tenantID, attrs)
		case "caption":
			return p.renderCaptionShortcodeHTML(ctx, tenantID, attrs, "")
		case "audio":
			return renderAudioShortcodeHTML(attrs)
		case "video":
			return renderVideoShortcodeHTML(attrs)
		default:
			return full
		}
	})

	// WordPress `shortcode_unautop`: unwrap `<p>` around standalone block-level `<figure>` / `<div class="gallery">`
	out = shortcodeUnautopRe.ReplaceAllString(out, "$1")
	return out
}

func (p *Panel) renderCaptionShortcodeHTML(ctx context.Context, tenantID string, attrs map[string]string, inner string) string {
	captionText := strings.TrimSpace(attrs["caption"])
	mediaPart := inner
	if m := captionImgExtract.FindStringSubmatch(inner); len(m) == 3 {
		mediaPart = strings.TrimSpace(m[1])
		if tail := strings.TrimSpace(wxrStripTagsRe.ReplaceAllString(m[2], "")); tail != "" && captionText == "" {
			captionText = html.UnescapeString(tail)
		}
	} else if plainInner := strings.TrimSpace(html.UnescapeString(wxrStripTagsRe.ReplaceAllString(inner, ""))); plainInner != "" && captionText == "" {
		captionText = plainInner
		mediaPart = ""
	}

	safeInner := SanitizeCustomBlockHTML(mediaPart)
	if safeInner == "" && attrs["id"] != "" && p != nil && p.media != nil {
		cleanMID := strings.TrimPrefix(attrs["id"], "attachment_")
		if item, _, err := p.media.Get(ctx, tenantID, cleanMID); err == nil && item.URL != "" {
			w, h := max(1, item.Width), max(1, item.Height)
			safeInner = fmt.Sprintf(`<img src="%s" alt="%s" width="%d" height="%d" loading="lazy">`,
				html.EscapeString(item.URL), html.EscapeString(firstNonEmpty(item.AltText, captionText)), w, h)
		}
	}
	if safeInner == "" && attrs["src"] != "" && IsSafeHrefOrSrc(attrs["src"]) {
		wAttr, hAttr := "", ""
		if w, err := strconv.Atoi(strings.TrimSpace(attrs["width"])); err == nil && w > 0 && w <= 8192 {
			wAttr = fmt.Sprintf(` width="%d"`, w)
		}
		if h, err := strconv.Atoi(strings.TrimSpace(attrs["height"])); err == nil && h > 0 && h <= 8192 {
			hAttr = fmt.Sprintf(` height="%d"`, h)
		}
		safeInner = fmt.Sprintf(`<img src="%s" alt="%s"%s%s loading="lazy">`,
			html.EscapeString(attrs["src"]), html.EscapeString(firstNonEmpty(attrs["alt"], captionText)), wAttr, hAttr)
	}

	align := Slugify(attrs["align"])
	switch align {
	case "alignleft", "alignright", "aligncenter", "alignwide", "alignfull":
	default:
		align = "alignnone"
	}
	idAttr := ""
	if idClean := Slugify(attrs["id"]); idClean != "" {
		idAttr = fmt.Sprintf(` id="%s"`, html.EscapeString(idClean))
	}
	var fig strings.Builder
	fmt.Fprintf(&fig, `<figure%s class="wp-caption %s">`, idAttr, align)
	fig.WriteString(safeInner)
	if captionText != "" {
		fmt.Fprintf(&fig, `<figcaption class="wp-caption-text">%s</figcaption>`, html.EscapeString(captionText))
	}
	fig.WriteString(`</figure>`)
	return fig.String()
}

func normalizeEscapedShortcodeBrackets(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		openIdx := strings.IndexByte(s[i:], '[')
		if openIdx < 0 {
			b.WriteString(s[i:])
			break
		}
		b.WriteString(s[i : i+openIdx])
		rest := s[i+openIdx:]
		closeIdx := strings.IndexByte(rest, ']')
		if closeIdx < 0 || closeIdx > 1024 {
			b.WriteByte('[')
			i += openIdx + 1
			continue
		}
		bracketChunk := rest[:closeIdx+1]
		lowChunk := strings.ToLower(bracketChunk)
		if strings.HasPrefix(lowChunk, "[gallery") ||
			strings.HasPrefix(lowChunk, "[caption") ||
			strings.HasPrefix(lowChunk, "[/caption]") ||
			strings.HasPrefix(lowChunk, "[audio") ||
			strings.HasPrefix(lowChunk, "[/audio]") ||
			strings.HasPrefix(lowChunk, "[video") ||
			strings.HasPrefix(lowChunk, "[/video]") ||
			strings.HasPrefix(lowChunk, "[embed") ||
			strings.HasPrefix(lowChunk, "[/embed]") ||
			strings.HasPrefix(lowChunk, "[wp_block") ||
			strings.HasPrefix(lowChunk, "[reusable_block") ||
			strings.HasPrefix(lowChunk, "[wp_interactive_payload") ||
			strings.HasPrefix(lowChunk, "[query_loop") {
			unq := strings.NewReplacer("&quot;", `"`, "&#34;", `"`, "&#39;", `'`, "&#x27;", `'`).Replace(bracketChunk)
			b.WriteString(unq)
		} else {
			b.WriteString(bracketChunk)
		}
		i += openIdx + closeIdx + 1
	}
	return b.String()
}

func (p *Panel) renderGalleryShortcodeHTML(ctx context.Context, tenantID string, attrs map[string]string) string {
	if p == nil || p.media == nil {
		return ""
	}
	cols := 3
	if c, err := strconv.Atoi(attrs["columns"]); err == nil && c >= 1 && c <= 6 {
		cols = c
	}
	linkMode := strings.ToLower(strings.TrimSpace(attrs["link"])) // "file" | "none" | ""

	var items []MediaItem
	if rawIDs := strings.TrimSpace(attrs["ids"]); rawIDs != "" {
		for _, part := range strings.Split(rawIDs, ",") {
			mid := strings.TrimSpace(part)
			if mid == "" {
				continue
			}
			if m, _, err := p.media.Get(ctx, tenantID, mid); err == nil && m.URL != "" {
				items = append(items, m)
			}
		}
	} else {
		all, err := p.media.List(ctx, tenantID, "")
		if err == nil {
			for _, m := range all {
				if strings.HasPrefix(strings.ToLower(m.MIMEType), "image/") {
					items = append(items, m)
				}
			}
		}
	}
	if len(items) == 0 {
		return ""
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<div class="gallery wp-shortcode-gallery gallery-columns-%d">`, cols)
	for _, m := range items {
		wAttr, hAttr := 320, 240
		if m.Width > 0 && m.Height > 0 {
			wAttr, hAttr = m.Width, m.Height
		}
		alt := firstNonEmpty(m.AltText, m.Filename)
		b.WriteString(`<figure class="gallery-item"><div class="gallery-icon">`)
		imgTag := fmt.Sprintf(`<img src="%s" alt="%s" width="%d" height="%d" loading="lazy">`,
			html.EscapeString(m.URL), html.EscapeString(alt), wAttr, hAttr)
		if linkMode == "file" && IsSafeHrefOrSrc(m.URL) {
			fmt.Fprintf(&b, `<a href="%s">%s</a>`, html.EscapeString(m.URL), imgTag)
		} else {
			b.WriteString(imgTag)
		}
		b.WriteString(`</div>`)
		if capTxt := strings.TrimSpace(m.Caption); capTxt != "" {
			fmt.Fprintf(&b, `<figcaption class="wp-caption-text gallery-caption">%s</figcaption>`, html.EscapeString(capTxt))
		}
		b.WriteString(`</figure>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func renderAudioShortcodeHTML(attrs map[string]string) string {
	type srcPair struct{ url, mime string }
	var sources []srcPair
	for _, pair := range [][2]string{
		{attrs["src"], ""},
		{attrs["mp3"], "audio/mpeg"},
		{attrs["ogg"], "audio/ogg"},
		{attrs["wav"], "audio/wav"},
		{attrs["m4a"], "audio/mp4"},
	} {
		u := strings.TrimSpace(pair[0])
		if u != "" && IsSafeHrefOrSrc(u) {
			sources = append(sources, srcPair{url: u, mime: pair[1]})
		}
	}
	if len(sources) == 0 {
		return ""
	}
	preload := "metadata"
	if pl := strings.ToLower(strings.TrimSpace(attrs["preload"])); pl == "none" || pl == "auto" || pl == "metadata" {
		preload = pl
	}
	loopAttr := ""
	if lv := strings.ToLower(strings.TrimSpace(attrs["loop"])); lv == "on" || lv == "true" || lv == "1" {
		loopAttr = " loop"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<figure class="wp-block-audio wp-shortcode-audio"><audio controls preload="%s"%s>`, preload, loopAttr)
	for _, sp := range sources {
		if sp.mime != "" {
			fmt.Fprintf(&b, `<source src="%s" type="%s">`, html.EscapeString(sp.url), html.EscapeString(sp.mime))
		} else {
			fmt.Fprintf(&b, `<source src="%s">`, html.EscapeString(sp.url))
		}
	}
	b.WriteString(`</audio></figure>`)
	return b.String()
}

func renderVideoShortcodeHTML(attrs map[string]string) string {
	type srcPair struct{ url, mime string }
	var sources []srcPair
	for _, pair := range [][2]string{
		{attrs["src"], ""},
		{attrs["mp4"], "video/mp4"},
		{attrs["webm"], "video/webm"},
		{attrs["ogv"], "video/ogg"},
	} {
		u := strings.TrimSpace(pair[0])
		if u != "" && IsSafeHrefOrSrc(u) {
			sources = append(sources, srcPair{url: u, mime: pair[1]})
		}
	}
	if len(sources) == 0 {
		return ""
	}
	w, h := 800, 450
	if wv, err := strconv.Atoi(attrs["width"]); err == nil && wv >= 64 && wv <= 3840 {
		w = wv
	}
	if hv, err := strconv.Atoi(attrs["height"]); err == nil && hv >= 64 && hv <= 2160 {
		h = hv
	}
	preload := "metadata"
	if pl := strings.ToLower(strings.TrimSpace(attrs["preload"])); pl == "none" || pl == "auto" || pl == "metadata" {
		preload = pl
	}
	extra := ""
	if poster := strings.TrimSpace(attrs["poster"]); poster != "" && IsSafeHrefOrSrc(poster) {
		extra += fmt.Sprintf(` poster="%s"`, html.EscapeString(poster))
	}
	if lv := strings.ToLower(strings.TrimSpace(attrs["loop"])); lv == "on" || lv == "true" || lv == "1" {
		extra += " loop"
	}
	if mv := strings.ToLower(strings.TrimSpace(attrs["muted"])); mv == "on" || mv == "true" || mv == "1" {
		extra += " muted"
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<figure class="wp-block-video wp-shortcode-video"><video controls width="%d" height="%d" preload="%s"%s>`,
		w, h, preload, extra)
	for _, sp := range sources {
		if sp.mime != "" {
			fmt.Fprintf(&b, `<source src="%s" type="%s">`, html.EscapeString(sp.url), html.EscapeString(sp.mime))
		} else {
			fmt.Fprintf(&b, `<source src="%s">`, html.EscapeString(sp.url))
		}
	}
	b.WriteString(`</video></figure>`)
	return b.String()
}

// ============================================================================
// 3. Multisite Network Admin Engine (`wp-admin/network/`)
// ============================================================================

const v23NetworkStateSettingsKey = "__multisite_network__"

// NetworkSite represents a sub-site (tenant) managed under WordPress Multisite Network Admin (`sites.php`).
type NetworkSite struct {
	ID                  string    `json:"id"` // Matches TenantID across CMSState & MediaStore
	Slug                string    `json:"slug"`
	Title               string    `json:"title"`
	Domain              string    `json:"domain"`
	DomainAliases       []string  `json:"domain_aliases,omitempty"`
	CanonicalRedirect   bool      `json:"canonical_redirect,omitempty"`
	Path                string    `json:"path"`
	AdminEmail          string    `json:"admin_email"`
	Language            string    `json:"language"`
	Public              bool      `json:"public"`
	Archived            bool      `json:"archived"`
	Mature              bool      `json:"mature,omitempty"`
	Spam                bool      `json:"spam"`
	Deleted             bool      `json:"deleted"`
	StorageQuotaMB      int       `json:"storage_quota_mb"`                  // 0 inherits NetworkSettings.BlogUploadSpaceMB
	MaxUploadFileSizeKB int       `json:"max_upload_file_size_kb,omitempty"` // 0 inherits NetworkSettings.MaxUploadFileSizeKB
	AllowedThemes       []string  `json:"allowed_themes,omitempty"`          // Per-site theme grants (`site-themes.php`)
	AllowedPlugins      []string  `json:"allowed_plugins,omitempty"`         // Non-empty restricts sub-site plugin activation
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// NetworkSiteInput carries creation parameters for `site-new.php` / `CreateNetworkSite`.
type NetworkSiteInput struct {
	Slug                string   `json:"slug"`
	Title               string   `json:"title"`
	Domain              string   `json:"domain,omitempty"`
	DomainAliases       []string `json:"domain_aliases,omitempty"`
	CanonicalRedirect   bool     `json:"canonical_redirect,omitempty"`
	Path                string   `json:"path,omitempty"`
	AdminEmail          string   `json:"admin_email"`
	Language            string   `json:"language,omitempty"`
	Public              *bool    `json:"public,omitempty"`
	Mature              bool     `json:"mature,omitempty"`
	StorageQuotaMB      int      `json:"storage_quota_mb,omitempty"`
	MaxUploadFileSizeKB int      `json:"max_upload_file_size_kb,omitempty"`
	AllowedThemes       []string `json:"allowed_themes,omitempty"`
	AllowedPlugins      []string `json:"allowed_plugins,omitempty"`
}

// NetworkSettings models WordPress Multisite Network Settings (`network/settings.php`),
// network-activated plugins, network-enabled themes, and granted Super Admins.
type NetworkSettings struct {
	Enabled                  bool      `json:"enabled"`
	NetworkName              string    `json:"network_name"`
	NetworkAdminEmail        string    `json:"network_admin_email"`
	RegistrationMode         string    `json:"registration_mode"` // none | user | blog | all
	UploadSpaceCheckDisabled bool      `json:"upload_space_check_disabled"`
	BlogUploadSpaceMB        int       `json:"blog_upload_space_mb"`
	MaxUploadFileSizeKB      int       `json:"max_upload_file_size_kb"`
	UploadFileTypes          string    `json:"upload_file_types"`
	WelcomeEmail             string    `json:"welcome_email"`
	FirstPostContent         string    `json:"first_post_content"`
	NetworkActivePlugins     []string  `json:"network_active_plugins,omitempty"`
	NetworkEnabledThemes     []string  `json:"network_enabled_themes,omitempty"`
	SuperAdmins              []string  `json:"super_admins,omitempty"`
	UpdatedAt                time.Time `json:"updated_at"`
}

type persistedNetworkState struct {
	Settings NetworkSettings        `json:"settings"`
	Sites    map[string]NetworkSite `json:"sites,omitempty"`
}

func (p *Panel) defaultNetworkSettings() NetworkSettings {
	title, _ := p.resolveSiteIdentity("")
	gen := p.GetGeneralSettings("")
	return NetworkSettings{
		Enabled:                  false,
		NetworkName:              firstNonEmpty(title, p.cfg.BrandTitle) + " Network",
		NetworkAdminEmail:        firstNonEmpty(gen.AdminEmail, "network-admin@example.org"),
		RegistrationMode:         "none",
		UploadSpaceCheckDisabled: false,
		BlogUploadSpaceMB:        100,
		MaxUploadFileSizeKB:      10240,
		UploadFileTypes:          "jpg jpeg png gif webp svg pdf mp3 mp4 webm txt csv json xml",
		WelcomeEmail:             "Howdy USERNAME,\n\nYour new site SITE_NAME has been set up at:\nBLOG_URL",
		FirstPostContent:         "Welcome to your new RawGo Network site. Edit or delete this post, then start publishing!",
	}
}

func (p *Panel) loadPersistedNetworkState() persistedNetworkState {
	out := persistedNetworkState{
		Settings: p.defaultNetworkSettings(),
		Sites:    make(map[string]NetworkSite),
	}
	if p == nil || p.cms == nil {
		return out
	}
	p.cms.mu.RLock()
	rec := p.cms.Settings[v23NetworkStateSettingsKey]
	var rawStr string
	if rec != nil {
		rawStr, _ = rec["state_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(rawStr) == "" {
		return out
	}
	var decoded persistedNetworkState
	if err := json.Unmarshal([]byte(rawStr), &decoded); err != nil {
		return out
	}
	def := p.defaultNetworkSettings()
	if decoded.Settings.NetworkName == "" {
		decoded.Settings.NetworkName = def.NetworkName
	}
	if decoded.Settings.NetworkAdminEmail == "" {
		decoded.Settings.NetworkAdminEmail = def.NetworkAdminEmail
	}
	if !slices.Contains([]string{"none", "user", "blog", "all"}, decoded.Settings.RegistrationMode) {
		decoded.Settings.RegistrationMode = "none"
	}
	if decoded.Settings.BlogUploadSpaceMB <= 0 {
		decoded.Settings.BlogUploadSpaceMB = def.BlogUploadSpaceMB
	}
	if decoded.Settings.MaxUploadFileSizeKB <= 0 {
		decoded.Settings.MaxUploadFileSizeKB = def.MaxUploadFileSizeKB
	}
	if decoded.Settings.UploadFileTypes == "" {
		decoded.Settings.UploadFileTypes = def.UploadFileTypes
	}
	if decoded.Settings.FirstPostContent == "" {
		decoded.Settings.FirstPostContent = def.FirstPostContent
	}
	if decoded.Sites == nil {
		decoded.Sites = make(map[string]NetworkSite)
	}
	return decoded
}

// contentSiteMatcher returns a fast predicate matching ContentItem.TenantID against queryTenantID:
//   - When Multisite Network Admin has sub-sites provisioned, root site (`queryTenantID == ""`)
//     and registered sub-sites (`Sites[queryTenantID]`) enforce strict per-blog table isolation.
//   - Otherwise preserves V1–V22 global/tenant sharing (`queryTenantID == "" || itemTenantID == "" || itemTenantID == queryTenantID`).
func (p *Panel) contentSiteMatcher(queryTenantID string) func(itemTenantID string) bool {
	qTid := strings.TrimSpace(queryTenantID)
	if p != nil && p.IsMultisiteEnabled() {
		st := p.loadPersistedNetworkState()
		if qTid == "" {
			if len(st.Sites) > 0 {
				return func(itemTenantID string) bool {
					return itemTenantID == ""
				}
			}
		} else if _, isSub := st.Sites[qTid]; isSub {
			return func(itemTenantID string) bool {
				return itemTenantID == qTid
			}
		}
	}
	return func(itemTenantID string) bool {
		return qTid == "" || itemTenantID == "" || itemTenantID == qTid
	}
}

func (p *Panel) savePersistedNetworkState(st persistedNetworkState) error {
	if p == nil || p.cms == nil {
		return nil
	}
	rawJSON, err := json.Marshal(st)
	if err != nil {
		return err
	}
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[v23NetworkStateSettingsKey] = Record{"state_json": string(rawJSON)}
	return p.cms.persistLocked()
}

// IsNetworkSuperAdmin reports whether pr holds Network Super Admin authority (`manage_network`).
func (p *Panel) IsNetworkSuperAdmin(pr *Principal) bool {
	if pr == nil {
		return false
	}
	if pr.IsSuperAdmin {
		return true
	}
	st := p.loadPersistedNetworkState()
	for _, sa := range st.Settings.SuperAdmins {
		if sa != "" && (sa == pr.ID || strings.EqualFold(sa, pr.Email) || Slugify(sa) == Slugify(pr.ID)) {
			return true
		}
	}
	return false
}

func (p *Panel) requireNetworkSuperAdmin(pr *Principal) error {
	if pr == nil {
		return ErrUnauthenticated
	}
	if !p.IsNetworkSuperAdmin(pr) {
		return fmt.Errorf("%w: Super Admin (manage_network) capability is required", ErrForbidden)
	}
	return nil
}

// IsMultisiteEnabled reports whether Multisite Network mode has been enabled or has provisioned sub-sites.
func (p *Panel) IsMultisiteEnabled() bool {
	st := p.loadPersistedNetworkState()
	return st.Settings.Enabled || len(st.Sites) > 0
}

// GetNetworkSettings returns the resolved Multisite Network configuration.
func (p *Panel) GetNetworkSettings() NetworkSettings {
	return p.loadPersistedNetworkState().Settings
}

// SaveNetworkSettings validates and persists Multisite Network Settings (`network/settings.php`).
func (p *Panel) SaveNetworkSettings(ctx context.Context, pr *Principal, in NetworkSettings) (NetworkSettings, error) {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return NetworkSettings{}, err
	}
	st := p.loadPersistedNetworkState()
	verr := &ValidationError{}
	name := strings.TrimSpace(in.NetworkName)
	if name == "" {
		verr.Add("network_name", "Network Title is required.")
	}
	email := strings.TrimSpace(in.NetworkAdminEmail)
	if email != "" {
		if _, err := mail.ParseAddress(email); err != nil {
			verr.Add("network_admin_email", "Please enter a valid Network Admin Email.")
		}
	}
	if verr.HasAny() {
		return NetworkSettings{}, verr
	}

	regMode := strings.ToLower(strings.TrimSpace(in.RegistrationMode))
	if !slices.Contains([]string{"none", "user", "blog", "all"}, regMode) {
		regMode = "none"
	}
	quotaMB := in.BlogUploadSpaceMB
	if quotaMB <= 0 {
		quotaMB = 100
	}
	maxKB := in.MaxUploadFileSizeKB
	if maxKB <= 0 {
		maxKB = 10240
	}

	cur := st.Settings
	cur.Enabled = true
	cur.NetworkName = name
	if email != "" {
		cur.NetworkAdminEmail = email
	}
	cur.RegistrationMode = regMode
	cur.UploadSpaceCheckDisabled = in.UploadSpaceCheckDisabled
	cur.BlogUploadSpaceMB = quotaMB
	cur.MaxUploadFileSizeKB = maxKB
	if strings.TrimSpace(in.UploadFileTypes) != "" {
		cur.UploadFileTypes = strings.TrimSpace(in.UploadFileTypes)
	}
	if strings.TrimSpace(in.WelcomeEmail) != "" {
		cur.WelcomeEmail = in.WelcomeEmail
	}
	if strings.TrimSpace(in.FirstPostContent) != "" {
		cur.FirstPostContent = in.FirstPostContent
	}
	if in.NetworkActivePlugins != nil {
		cur.NetworkActivePlugins = uniqueNormalizedSlugs(in.NetworkActivePlugins)
	}
	if in.NetworkEnabledThemes != nil {
		cur.NetworkEnabledThemes = uniqueNormalizedSlugs(in.NetworkEnabledThemes)
	}
	if in.SuperAdmins != nil {
		cur.SuperAdmins = slices.Clone(in.SuperAdmins)
	}
	cur.UpdatedAt = time.Now().UTC()
	st.Settings = cur
	if err := p.savePersistedNetworkState(st); err != nil {
		return NetworkSettings{}, err
	}
	_ = p.recordAudit(ctx, pr, "network.settings.saved", "network", "settings", fmt.Sprintf("Updated Multisite Network settings (%s)", cur.NetworkName), nil)
	return cur, nil
}

func uniqueNormalizedSlugs(in []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, raw := range in {
		s := Slugify(raw)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// ListNetworkSites returns all Multisite sub-sites ordered by slug.
func (p *Panel) ListNetworkSites() []NetworkSite {
	st := p.loadPersistedNetworkState()
	out := make([]NetworkSite, 0, len(st.Sites))
	for _, s := range st.Sites {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// GetNetworkSite looks up a single Multisite sub-site by slug/tenantID.
func (p *Panel) GetNetworkSite(slug string) (NetworkSite, bool) {
	st := p.loadPersistedNetworkState()
	s, ok := st.Sites[Slugify(slug)]
	return s, ok
}

// CreateNetworkSite provisions a new Multisite sub-site (`network/site-new.php`),
// seeding its General settings and initial Welcome Post.
func (p *Panel) CreateNetworkSite(ctx context.Context, pr *Principal, in NetworkSiteInput) (NetworkSite, error) {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return NetworkSite{}, err
	}
	st := p.loadPersistedNetworkState()
	verr := &ValidationError{}
	slug := Slugify(in.Slug)
	if slug == "" {
		verr.Add("slug", "Site Address (URL slug) is required.")
	} else if _, exists := st.Sites[slug]; exists {
		verr.Add("slug", "A site with that address already exists.")
	} else if slices.Contains([]string{"admin", "network", "api", "assets", "login", "wp-login", "posts", "pages"}, slug) {
		verr.Add("slug", "That site address is reserved.")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		verr.Add("title", "Site Title is required.")
	}
	email := strings.TrimSpace(in.AdminEmail)
	if email == "" {
		email = st.Settings.NetworkAdminEmail
	}
	if email != "" {
		if _, err := mail.ParseAddress(email); err != nil {
			verr.Add("admin_email", "Please enter a valid Admin Email.")
		}
	}
	if verr.HasAny() {
		return NetworkSite{}, verr
	}

	now := time.Now().UTC()
	domain := strings.TrimSpace(in.Domain)
	if domain == "" {
		domain = strings.TrimPrefix(strings.TrimPrefix(normalizeSiteBaseURL(p.cfg.SiteURL), "https://"), "http://")
		if domain == "" {
			domain = "localhost"
		}
	}
	sitePath := strings.TrimSpace(in.Path)
	if sitePath == "" {
		sitePath = "/" + slug + "/"
	}
	pub := true
	if in.Public != nil {
		pub = *in.Public
	}
	lang := firstNonEmpty(strings.TrimSpace(in.Language), "en_US")

	site := NetworkSite{
		ID:                  slug,
		Slug:                slug,
		Title:               title,
		Domain:              normalizeDomainHostOnly(domain),
		DomainAliases:       normalizeDomainAliasSlice(in.DomainAliases, domain),
		CanonicalRedirect:   in.CanonicalRedirect,
		Path:                sitePath,
		AdminEmail:          email,
		Language:            lang,
		Public:              pub,
		Mature:              in.Mature,
		StorageQuotaMB:      max(0, in.StorageQuotaMB),
		MaxUploadFileSizeKB: max(0, in.MaxUploadFileSizeKB),
		AllowedThemes:       uniqueNormalizedSlugs(in.AllowedThemes),
		AllowedPlugins:      uniqueNormalizedSlugs(in.AllowedPlugins),
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	st.Settings.Enabled = true
	st.Sites[slug] = site
	if err := p.savePersistedNetworkState(st); err != nil {
		return NetworkSite{}, err
	}

	// Seed sub-site General settings & first welcome post under TenantID = slug!
	siteAdminPr := &Principal{
		ID:           firstNonEmpty(pr.ID, "superadmin"),
		Name:         firstNonEmpty(pr.Name, "Network Admin"),
		Email:        email,
		Roles:        []string{"administrator"},
		TenantID:     slug,
		IsSuperAdmin: true,
	}
	genCfg := p.GetGeneralSettings(slug)
	genCfg.SiteTitle = title
	genCfg.AdminEmail = email
	genCfg.SiteLanguage = lang
	_, _ = p.SaveGeneralSettings(ctx, siteAdminPr, genCfg)

	firstPostBody := firstNonEmpty(strings.TrimSpace(st.Settings.FirstPostContent), "Welcome to your new RawGo Network site!")
	_, _ = p.SaveContent(ctx, siteAdminPr, "post", "", ContentInput{
		Title:  "Hello Network!",
		Slug:   "hello-network",
		Status: StatusPublished,
		Blocks: []ContentBlock{{Type: "paragraph", Text: firstPostBody}},
	})

	_ = p.recordAudit(ctx, pr, "network.site.created", "network", slug, fmt.Sprintf("Created network site %q (%s%s)", title, domain, sitePath), nil)
	return site, nil
}

// UpdateNetworkSite mutates a NetworkSite (Archive, Spam, Public, Title, Path, StorageQuotaMB).
func (p *Panel) UpdateNetworkSite(ctx context.Context, pr *Principal, slug string, mutate func(*NetworkSite)) (NetworkSite, error) {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return NetworkSite{}, err
	}
	st := p.loadPersistedNetworkState()
	key := Slugify(slug)
	site, ok := st.Sites[key]
	if !ok {
		return NetworkSite{}, ErrNotFound
	}
	mutate(&site)
	site.UpdatedAt = time.Now().UTC()
	st.Sites[key] = site
	if err := p.savePersistedNetworkState(st); err != nil {
		return NetworkSite{}, err
	}
	_ = p.recordAudit(ctx, pr, "network.site.updated", "network", key, fmt.Sprintf("Updated network site %q", site.Title), nil)
	return site, nil
}

// DeleteNetworkSite removes a NetworkSite registry record (`sites.php` Delete action).
func (p *Panel) DeleteNetworkSite(ctx context.Context, pr *Principal, slug string) error {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return err
	}
	st := p.loadPersistedNetworkState()
	key := Slugify(slug)
	if _, ok := st.Sites[key]; !ok {
		return ErrNotFound
	}
	delete(st.Sites, key)
	if err := p.savePersistedNetworkState(st); err != nil {
		return err
	}
	_ = p.recordAudit(ctx, pr, "network.site.deleted", "network", key, fmt.Sprintf("Deleted network site %q", key), nil)
	return nil
}

// IsPluginNetworkActive reports whether pluginSlug is Network-Activated across all Multisite sub-sites.
func (p *Panel) IsPluginNetworkActive(pluginSlug string) bool {
	s := Slugify(pluginSlug)
	if s == "" {
		return false
	}
	st := p.loadPersistedNetworkState()
	return slices.Contains(st.Settings.NetworkActivePlugins, s)
}

// SetPluginNetworkActive toggles Network Activation for an installed plugin across all sub-sites.
func (p *Panel) SetPluginNetworkActive(ctx context.Context, pr *Principal, pluginSlug string, active bool) error {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return err
	}
	s := Slugify(pluginSlug)
	if s == "" {
		return ErrNotFound
	}
	found := false
	for _, sp := range p.allInstalledPluginSpecs("") {
		if sp.Slug == s {
			found = true
			break
		}
	}
	if !found {
		return ErrNotFound
	}
	st := p.loadPersistedNetworkState()
	st.Settings.Enabled = true
	list := slices.Clone(st.Settings.NetworkActivePlugins)
	if active {
		if !slices.Contains(list, s) {
			list = append(list, s)
		}
	} else {
		list = slices.DeleteFunc(list, func(v string) bool { return v == s })
	}
	st.Settings.NetworkActivePlugins = uniqueNormalizedSlugs(list)
	st.Settings.UpdatedAt = time.Now().UTC()
	if err := p.savePersistedNetworkState(st); err != nil {
		return err
	}
	// Invalidate all tenant theme snapshots so network-active plugin CSS/banners take effect immediately!
	p.invalidateTenantThemeSnapshots("", "")
	for _, site := range st.Sites {
		p.invalidateTenantThemeSnapshots(site.ID, "")
	}
	_ = p.recordAudit(ctx, pr, "network.plugin.toggled", "network", s, fmt.Sprintf("Set plugin %q network_active=%v", s, active), nil)
	return nil
}

// IsThemeNetworkEnabled reports whether themeID is Network-Enabled for sub-sites.
// When NetworkEnabledThemes is empty, all installed themes are considered available by default.
func (p *Panel) IsThemeNetworkEnabled(themeID string) bool {
	th := Slugify(themeID)
	st := p.loadPersistedNetworkState()
	if len(st.Settings.NetworkEnabledThemes) == 0 {
		return true
	}
	return slices.Contains(st.Settings.NetworkEnabledThemes, th)
}

// SetThemeNetworkEnabled enables or disables a theme across the Multisite Network (`network/themes.php`).
func (p *Panel) SetThemeNetworkEnabled(ctx context.Context, pr *Principal, themeID string, enabled bool) error {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return err
	}
	th := Slugify(themeID)
	if th == "" {
		return ErrNotFound
	}
	allThemes := p.listAllInstalledThemesUnfiltered("")
	var exists bool
	for _, item := range allThemes {
		if item.ID == th {
			exists = true
			break
		}
	}
	if !exists {
		return ErrNotFound
	}

	st := p.loadPersistedNetworkState()
	st.Settings.Enabled = true
	list := slices.Clone(st.Settings.NetworkEnabledThemes)
	// When transitioning out of default "all enabled" (empty list) on a disable operation, seed with all current themes first.
	if len(list) == 0 && !enabled {
		for _, item := range allThemes {
			list = append(list, item.ID)
		}
	}
	if enabled {
		if !slices.Contains(list, th) {
			list = append(list, th)
		}
	} else {
		list = slices.DeleteFunc(list, func(v string) bool { return v == th })
	}
	st.Settings.NetworkEnabledThemes = uniqueNormalizedSlugs(list)
	st.Settings.UpdatedAt = time.Now().UTC()
	if err := p.savePersistedNetworkState(st); err != nil {
		return err
	}
	_ = p.recordAudit(ctx, pr, "network.theme.toggled", "network", th, fmt.Sprintf("Set theme %q network_enabled=%v", th, enabled), nil)
	return nil
}

// SetUserSuperAdmin grants or revokes Multisite Network Super Admin privileges for a user.
func (p *Panel) SetUserSuperAdmin(ctx context.Context, pr *Principal, userID string, grant bool) error {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return err
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return ErrNotFound
	}
	st := p.loadPersistedNetworkState()
	list := slices.Clone(st.Settings.SuperAdmins)
	if grant {
		if !slices.Contains(list, uid) {
			list = append(list, uid)
		}
	} else {
		list = slices.DeleteFunc(list, func(v string) bool { return v == uid })
	}
	st.Settings.SuperAdmins = list
	if err := p.savePersistedNetworkState(st); err != nil {
		return err
	}
	return nil
}

// AssignUserToNetworkSite adds or updates a user's membership on a Multisite sub-site (`site-users.php`).
func (p *Panel) AssignUserToNetworkSite(ctx context.Context, pr *Principal, userID, siteSlug, role string) error {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return err
	}
	sSlug := Slugify(siteSlug)
	if _, ok := p.GetNetworkSite(sSlug); !ok {
		return ErrNotFound
	}
	roleNorm := Slugify(role)
	if roleNorm == "" {
		roleNorm = "subscriber"
	}
	if p.cms == nil {
		return ErrNotFound
	}
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	srcUser, ok := p.cms.Users[strings.TrimSpace(userID)]
	if !ok {
		return ErrNotFound
	}
	// Clone or update user record scoped to siteSlug if needed, or record site membership in Meta["network_sites"]
	if srcUser.Meta == nil {
		srcUser.Meta = make(Record)
	}
	siteRoles, _ := srcUser.Meta["network_site_roles"].(map[string]any)
	if siteRoles == nil {
		siteRoles = make(map[string]any)
	}
	siteRoles[sSlug] = roleNorm
	srcUser.Meta["network_site_roles"] = siteRoles
	if srcUser.TenantID == "" {
		// Also provision a tenant-scoped shadow user record if none exists for that login in siteSlug
		alreadyInTenant := false
		for _, u := range p.cms.Users {
			if u.TenantID == sSlug && strings.EqualFold(u.Username, srcUser.Username) {
				alreadyInTenant = true
				break
			}
		}
		if !alreadyInTenant {
			cp := srcUser
			cp.ID = newRandomID("usr")
			cp.TenantID = sSlug
			cp.Roles = []string{roleNorm}
			p.cms.Users[cp.ID] = cp
		}
	}
	p.cms.Users[srcUser.ID] = srcUser
	return p.cms.persistLocked()
}

// SiteStorageUsageBytes calculates total bytes stored in MediaStore for tenantID.
func (p *Panel) SiteStorageUsageBytes(ctx context.Context, tenantID string) int64 {
	if p == nil || p.media == nil {
		return 0
	}
	items, err := p.media.List(ctx, strings.TrimSpace(tenantID), "")
	if err != nil {
		return 0
	}
	var total int64
	for _, m := range items {
		total += m.SizeBytes
	}
	return total
}

// EffectiveSiteQuotaBytes returns the maximum upload storage quota in bytes for tenantID,
// or 0 when quotas are disabled or tenantID is not a quota-governed Multisite sub-site.
func (p *Panel) EffectiveSiteQuotaBytes(tenantID string) int64 {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return 0
	}
	st := p.loadPersistedNetworkState()
	if st.Settings.UploadSpaceCheckDisabled {
		return 0
	}
	site, ok := st.Sites[Slugify(tid)]
	if !ok {
		return 0
	}
	mb := site.StorageQuotaMB
	if mb <= 0 {
		mb = st.Settings.BlogUploadSpaceMB
	}
	if mb <= 0 {
		return 0
	}
	return int64(mb) * 1024 * 1024
}

// CheckSiteUploadQuota verifies that adding incomingBytes to tenantID's media library stays within
// its Multisite storage quota (and MaxUploadFileSizeKB when configured on a NetworkSite).
func (p *Panel) CheckSiteUploadQuota(ctx context.Context, tenantID string, incomingBytes int64) error {
	tid := strings.TrimSpace(tenantID)
	if tid == "" || incomingBytes <= 0 {
		return nil
	}
	st := p.loadPersistedNetworkState()
	site, isNetworkSite := st.Sites[Slugify(tid)]
	if !isNetworkSite {
		return nil
	}
	maxKB := site.MaxUploadFileSizeKB
	if maxKB <= 0 {
		maxKB = st.Settings.MaxUploadFileSizeKB
	}
	if maxKB > 0 && incomingBytes > int64(maxKB)*1024 {
		return fmt.Errorf("%w: file exceeds max upload size (%d KB)", ErrPayloadTooLarge, maxKB)
	}
	if st.Settings.UploadSpaceCheckDisabled {
		return nil
	}
	mb := site.StorageQuotaMB
	if mb <= 0 {
		mb = st.Settings.BlogUploadSpaceMB
	}
	if mb <= 0 {
		return nil
	}
	quotaBytes := int64(mb) * 1024 * 1024
	used := p.SiteStorageUsageBytes(ctx, tid)
	if used+incomingBytes > quotaBytes {
		return fmt.Errorf("%w: site storage quota exceeded (%d B used + %d B upload > %d MiB quota)", ErrForbidden, used, incomingBytes, mb)
	}
	return nil
}
