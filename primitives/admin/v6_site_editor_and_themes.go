package admin

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ThemeGlobalStyles models WordPress Full-Site Editing (FSE) theme.json design tokens
// for clean-room, strict-CSP (zero inline style attributes) public storefront and Site Editor rendering.
type ThemeGlobalStyles struct {
	ThemeID               string            `json:"theme_id"`
	TenantID              string            `json:"tenant_id,omitempty"`
	BackgroundColor       string            `json:"background_color"`
	SurfaceColor          string            `json:"surface_color"`
	TextColor             string            `json:"text_color"`
	MutedColor            string            `json:"muted_color"`
	PrimaryColor          string            `json:"primary_color"`
	PrimaryHoverColor     string            `json:"primary_hover_color"`
	BorderColor           string            `json:"border_color"`
	FontFamilyBody        string            `json:"font_family_body"`
	FontFamilyHeading     string            `json:"font_family_heading"`
	FontFamilyMono        string            `json:"font_family_mono"`
	ContentSize           string            `json:"content_size"`
	WideSize              string            `json:"wide_size"`
	BaseFontSize          string            `json:"base_font_size"`
	LineHeight            string            `json:"line_height"`
	HeaderTaglineVisible  bool              `json:"header_tagline_visible"`
	FooterCreditText      string            `json:"footer_credit_text,omitempty"`
	DarkBackgroundColor   string            `json:"dark_background_color,omitempty"`
	DarkSurfaceColor      string            `json:"dark_surface_color,omitempty"`
	DarkTextColor         string            `json:"dark_text_color,omitempty"`
	DarkMutedColor        string            `json:"dark_muted_color,omitempty"`
	DarkPrimaryColor      string            `json:"dark_primary_color,omitempty"`
	DarkPrimaryHoverColor string            `json:"dark_primary_hover_color,omitempty"`
	DarkBorderColor       string            `json:"dark_border_color,omitempty"`
	RadiusMd              string            `json:"radius_md,omitempty"`
	SpaceUnit             string            `json:"space_unit,omitempty"`
	ColorSchemeMode       string            `json:"color_scheme_mode,omitempty"` // light | dark | light dark
	CustomTokens          map[string]string `json:"custom_tokens,omitempty"`
	UpdatedAt             time.Time         `json:"updated_at"`
}

// BlockPatternSpec defines a reusable multi-block layout pattern insertable in the Gutenberg Block Editor
// and previewable inside the Full-Site Editor.
type BlockPatternSpec struct {
	Slug        string         `json:"slug"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Categories  []string       `json:"categories,omitempty"`
	Blocks      []ContentBlock `json:"blocks"`
}

// DefaultBlockPatterns returns built-in WordPress Twenty Twenty-Four / Twenty Twenty-Five-style clean-room patterns.
func DefaultBlockPatterns() []BlockPatternSpec {
	return []BlockPatternSpec{
		{
			Slug:        "hero-editorial-callout",
			Title:       "Editorial Hero & Call to Action",
			Description: "Lead headline, framing deck paragraph, highlighted callout banner, and primary action button.",
			Categories:  []string{"featured", "banners"},
			Blocks: []ContentBlock{
				{Type: "heading", Level: 2, Text: "Independent Publishing Built to Endure"},
				{Type: "paragraph", Text: "Deliver server-rendered dispatches with zero third-party dependencies, strict Content-Security-Policy enforcement, and instant edge caching."},
				{Type: "callout", Tone: "info", Text: "New dispatches publish weekly via RSS 2.0, Atom 1.0, JSON Feed 1.1, and Markdown email."},
				{Type: "button", Text: "Explore the Archive", URL: "/"},
			},
		},
		{
			Slug:        "two-column-feature-brief",
			Title:       "Two-Column Feature Brief",
			Description: "Balanced side-by-side overview comparing architectural guarantees and operational workflow.",
			Categories:  []string{"columns", "featured"},
			Blocks: []ContentBlock{
				{Type: "heading", Level: 2, Text: "Engineered for Clarity and Longevity"},
				{Type: "columns", Text: "Zero-dependency Go primitives compile into a single auditable binary with deterministic startup and graceful shutdown.", Caption: "Progressive vanilla HTML, CSS, and ES modules keep every page fast, accessible, and readable even without JavaScript."},
			},
		},
		{
			Slug:        "technical-code-walkthrough",
			Title:       "Technical Code Walkthrough",
			Description: "Section heading, explanatory prose, syntax-tagged code listing, and key takeaway list.",
			Categories:  []string{"text", "technical"},
			Blocks: []ContentBlock{
				{Type: "heading", Level: 3, Text: "Mounting the Turnkey Block-Theme Storefront"},
				{Type: "paragraph", Text: "Attach PublicSiteHandler alongside your Admin Panel to serve posts, pages, taxonomy archives, feeds, and the contextual toolbar:"},
				{Type: "code", Language: "go", Text: "mux.Handle(\"/admin/\", panel)\nmux.Handle(\"/\", panel.PublicSiteHandler(admin.PublicSiteOptions{BasePath: \"\"}))"},
				{Type: "list", Ordered: false, Items: []string{
					"Honors Reading Settings (latest posts or static front page).",
					"Renders the logged-in top toolbar with direct Edit Post and Edit Site links.",
				}},
			},
		},
		{
			Slug:        "pullquote-citation",
			Title:       "Highlighted Pullquote & Attribution",
			Description: "Editorial blockquote paired with speaker attribution and horizontal rule.",
			Categories:  []string{"text", "quotes"},
			Blocks: []ContentBlock{
				{Type: "divider"},
				{Type: "quote", Text: "Simplicity is prerequisite for reliability—especially in publishing infrastructure.", Caption: "Editorial Engineering Desk"},
				{Type: "divider"},
			},
		},
		{
			Slug:        "comparison-data-table",
			Title:       "Structured Capability Matrix",
			Description: "Semantic accessible comparison table with column headers.",
			Categories:  []string{"data", "featured"},
			Blocks: []ContentBlock{
				{Type: "heading", Level: 3, Text: "Runtime Footprint Comparison"},
				{
					Type:    "table",
					Headers: []string{"Capability", "RawGo Publishing", "Legacy Plugin Stack"},
					Rows: [][]string{
						{"Third-Party Packages", "0", "800+"},
						{"Inline Script/Style CSP", "Strict 'self' (0 inline)", "Requires 'unsafe-inline'"},
						{"Static TAR.GZ Export", "Built-in", "External plugin"},
					},
				},
			},
		},
	}
}

// DefaultThemeGlobalStyles returns the default theme.json token preset for a ThemeSpec.
func DefaultThemeGlobalStyles(th ThemeSpec) ThemeGlobalStyles {
	st := ThemeGlobalStyles{
		ThemeID:               th.ID,
		BackgroundColor:       "#ffffff",
		SurfaceColor:          "#f6f7f7",
		TextColor:             "#1d2327",
		MutedColor:            "#50575e",
		PrimaryColor:          "#2271b1",
		PrimaryHoverColor:     "#135e96",
		BorderColor:           "#dcdcde",
		DarkBackgroundColor:   "#0f172a",
		DarkSurfaceColor:      "#1e293b",
		DarkTextColor:         "#f1f5f9",
		DarkMutedColor:        "#cbd5e1",
		DarkPrimaryColor:      "#60a5fa",
		DarkPrimaryHoverColor: "#93c5fd",
		DarkBorderColor:       "#475569",
		FontFamilyBody:        `-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Oxygen-Sans, Ubuntu, Cantarell, "Helvetica Neue", sans-serif`,
		FontFamilyHeading:     `Georgia, Cambria, "Times New Roman", Times, serif`,
		FontFamilyMono:        `ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace`,
		ContentSize:           "650px",
		WideSize:              "1200px",
		BaseFontSize:          "1.0625rem",
		LineHeight:            "1.7",
		RadiusMd:              "0.5rem",
		SpaceUnit:             "1rem",
		ColorSchemeMode:       "light dark",
		HeaderTaglineVisible:  true,
		FooterCreditText:      "Powered by RawGo Publishing — Zero Third-Party Dependencies.",
	}
	switch th.PaletteTone {
	case "dark":
		st.BackgroundColor = "#0f172a"
		st.SurfaceColor = "#1e293b"
		st.TextColor = "#f1f5f9"
		st.MutedColor = "#cbd5e1"
		st.PrimaryColor = "#38bdf8"
		st.PrimaryHoverColor = "#7dd3fc"
		st.BorderColor = "#475569"
		st.FontFamilyHeading = st.FontFamilyBody
		st.ColorSchemeMode = "dark"
	case "warm":
		st.BackgroundColor = "#fdfbf7"
		st.SurfaceColor = "#f5f0e6"
		st.TextColor = "#1c1917"
		st.MutedColor = "#57534e"
		st.PrimaryColor = "#9a3412"
		st.PrimaryHoverColor = "#7c2d12"
		st.BorderColor = "#e7e0d3"
		st.FontFamilyBody = `Georgia, Cambria, "Times New Roman", Times, serif`
	}
	if th.FontStack != "" {
		st.FontFamilyBody = sanitizeCSSFontStack(th.FontStack, st.FontFamilyBody)
	}
	return st
}

func isSafeCSSToken(raw string, allowQuotesAndCommas bool) bool {
	return isSafeModernCSSToken(raw, allowQuotesAndCommas)
}

func sanitizeCSSColorToken(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if !isSafeCSSToken(s, false) {
		return fallback
	}
	return s
}

func sanitizeCSSLengthToken(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if !isSafeCSSToken(s, false) {
		return fallback
	}
	return s
}

func sanitizeCSSFontStack(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if !isSafeCSSToken(s, true) {
		return fallback
	}
	return s
}

func normalizeThemeGlobalStyles(st ThemeGlobalStyles, base ThemeGlobalStyles) ThemeGlobalStyles {
	out := base
	if st.ThemeID != "" {
		out.ThemeID = Slugify(st.ThemeID)
	}
	out.TenantID = strings.TrimSpace(st.TenantID)
	out.BackgroundColor = sanitizeCSSColorToken(st.BackgroundColor, base.BackgroundColor)
	out.SurfaceColor = sanitizeCSSColorToken(st.SurfaceColor, base.SurfaceColor)
	out.TextColor = sanitizeCSSColorToken(st.TextColor, base.TextColor)
	out.MutedColor = sanitizeCSSColorToken(st.MutedColor, base.MutedColor)
	out.PrimaryColor = sanitizeCSSColorToken(st.PrimaryColor, base.PrimaryColor)
	out.PrimaryHoverColor = sanitizeCSSColorToken(st.PrimaryHoverColor, base.PrimaryHoverColor)
	out.BorderColor = sanitizeCSSColorToken(st.BorderColor, base.BorderColor)
	out.DarkBackgroundColor = sanitizeCSSColorToken(st.DarkBackgroundColor, firstNonEmptyToken(base.DarkBackgroundColor, "#0f172a"))
	out.DarkSurfaceColor = sanitizeCSSColorToken(st.DarkSurfaceColor, firstNonEmptyToken(base.DarkSurfaceColor, "#1e293b"))
	out.DarkTextColor = sanitizeCSSColorToken(st.DarkTextColor, firstNonEmptyToken(base.DarkTextColor, "#f1f5f9"))
	out.DarkMutedColor = sanitizeCSSColorToken(st.DarkMutedColor, firstNonEmptyToken(base.DarkMutedColor, "#cbd5e1"))
	out.DarkPrimaryColor = sanitizeCSSColorToken(st.DarkPrimaryColor, firstNonEmptyToken(base.DarkPrimaryColor, "#60a5fa"))
	out.DarkPrimaryHoverColor = sanitizeCSSColorToken(st.DarkPrimaryHoverColor, firstNonEmptyToken(base.DarkPrimaryHoverColor, "#93c5fd"))
	out.DarkBorderColor = sanitizeCSSColorToken(st.DarkBorderColor, firstNonEmptyToken(base.DarkBorderColor, "#475569"))
	out.FontFamilyBody = sanitizeCSSFontStack(st.FontFamilyBody, base.FontFamilyBody)
	out.FontFamilyHeading = sanitizeCSSFontStack(st.FontFamilyHeading, base.FontFamilyHeading)
	out.FontFamilyMono = sanitizeCSSFontStack(st.FontFamilyMono, base.FontFamilyMono)
	out.ContentSize = sanitizeCSSLengthToken(st.ContentSize, base.ContentSize)
	out.WideSize = sanitizeCSSLengthToken(st.WideSize, base.WideSize)
	out.BaseFontSize = sanitizeCSSLengthToken(st.BaseFontSize, base.BaseFontSize)
	out.LineHeight = sanitizeCSSLengthToken(st.LineHeight, base.LineHeight)
	out.RadiusMd = sanitizeCSSLengthToken(st.RadiusMd, firstNonEmptyToken(base.RadiusMd, "0.5rem"))
	out.SpaceUnit = sanitizeCSSLengthToken(st.SpaceUnit, firstNonEmptyToken(base.SpaceUnit, "1rem"))
	switch strings.ToLower(strings.TrimSpace(st.ColorSchemeMode)) {
	case "light", "dark", "light dark":
		out.ColorSchemeMode = strings.ToLower(strings.TrimSpace(st.ColorSchemeMode))
	default:
		out.ColorSchemeMode = firstNonEmptyToken(base.ColorSchemeMode, "light dark")
	}
	if len(st.CustomTokens) > 0 {
		out.CustomTokens = make(map[string]string, len(st.CustomTokens))
		for k, v := range st.CustomTokens {
			ck := strings.TrimSpace(k)
			if strings.HasPrefix(ck, "--raw-") && isSafeModernCSSToken(v, true) {
				out.CustomTokens[ck] = strings.TrimSpace(v)
			}
		}
	}
	out.HeaderTaglineVisible = st.HeaderTaglineVisible
	if strings.TrimSpace(st.FooterCreditText) != "" {
		out.FooterCreditText = truncateRunes(strings.TrimSpace(st.FooterCreditText), 240)
	}
	if !st.UpdatedAt.IsZero() {
		out.UpdatedAt = st.UpdatedAt
	}
	return out
}

func globalStylesKey(tenantID, themeID string) string {
	th := Slugify(themeID)
	if th == "" {
		th = "default-editorial"
	}
	tid := strings.TrimSpace(tenantID)
	if tid != "" {
		return tid + ":" + th
	}
	return th
}

// RegisterBlockPattern registers or updates a BlockPatternSpec on p.
func (p *Panel) RegisterBlockPattern(pat BlockPatternSpec) error {
	slug := Slugify(pat.Slug)
	if slug == "" || len(pat.Blocks) == 0 {
		return errors.New("admin: block pattern slug and at least one block are required")
	}
	pat.Slug = slug
	if strings.TrimSpace(pat.Title) == "" {
		pat.Title = slug
	}
	pat.Blocks = cloneBlocksWithFreshIDs(pat.Blocks, false)
	p.mu.Lock()
	if p.patterns == nil {
		p.patterns = make(map[string]BlockPatternSpec)
	}
	p.patterns[slug] = pat
	p.mu.Unlock()
	return nil
}

// BlockPatterns returns registered BlockPatternSpecs sorted deterministically by Slug, optionally filtered by category.
func (p *Panel) BlockPatterns(category string) []BlockPatternSpec {
	cat := Slugify(category)
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]BlockPatternSpec, 0, len(p.patterns))
	for _, pat := range p.patterns {
		if cat != "" && !slices.ContainsFunc(pat.Categories, func(c string) bool { return Slugify(c) == cat }) {
			continue
		}
		cp := pat
		cp.Categories = slices.Clone(pat.Categories)
		cp.Blocks = cloneBlocksWithFreshIDs(pat.Blocks, false)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// InstantiateBlockPattern returns a deep copy of a registered pattern's blocks with fresh unique block IDs.
func (p *Panel) InstantiateBlockPattern(slug string) ([]ContentBlock, bool) {
	p.mu.RLock()
	pat, ok := p.patterns[Slugify(slug)]
	p.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return cloneBlocksWithFreshIDs(pat.Blocks, true), true
}

func cloneBlocksWithFreshIDs(in []ContentBlock, assignFresh bool) []ContentBlock {
	out := make([]ContentBlock, len(in))
	for i, blk := range in {
		cp := blk
		if assignFresh || cp.ID == "" {
			cp.ID = fmt.Sprintf("blk_pat_%d_%d", time.Now().UTC().UnixNano()%1_000_000, i+1)
		}
		if len(blk.Items) > 0 {
			cp.Items = slices.Clone(blk.Items)
		}
		if len(blk.Headers) > 0 {
			cp.Headers = slices.Clone(blk.Headers)
		}
		if len(blk.Rows) > 0 {
			cp.Rows = make([][]string, len(blk.Rows))
			for r := range blk.Rows {
				cp.Rows[r] = slices.Clone(blk.Rows[r])
			}
		}
		if len(blk.Attrs) > 0 {
			cp.Attrs = make(map[string]string, len(blk.Attrs))
			for k, v := range blk.Attrs {
				cp.Attrs[k] = v
			}
		}
		out[i] = cp
	}
	return out
}

// GetThemeGlobalStyles returns the resolved ThemeGlobalStyles for (tenantID, themeID),
// honoring the 5-layer cascade (Defaults -> Parent Theme -> Child Theme -> App Overrides -> Persisted Admin GlobalStyles).
func (p *Panel) GetThemeGlobalStyles(tenantID, themeID string) ThemeGlobalStyles {
	tid := strings.TrimSpace(tenantID)
	snap := p.ResolveTenantThemeSnapshot(tid, themeID, false)
	return snap.ResolvedStyles
}

// SaveThemeGlobalStyles validates, persists, records a revision, invalidates snapshots, and audits ThemeGlobalStyles.
func (p *Panel) SaveThemeGlobalStyles(ctx context.Context, pr *Principal, styles ThemeGlobalStyles) (ThemeGlobalStyles, error) {
	if err := p.checkCapability(ctx, pr, "theme.styles.save", "themes", "edit_theme_options"); err != nil {
		return ThemeGlobalStyles{}, err
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(styles.ThemeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	th := p.lookupThemeForTenant(tid, thID)
	if th.ID == "" || (thID != "" && th.ID != thID) {
		return ThemeGlobalStyles{}, ErrNotFound
	}
	base := DefaultThemeGlobalStyles(th)
	styles.ThemeID = th.ID
	styles.TenantID = tid
	styles.UpdatedAt = time.Now().UTC()
	clean := normalizeThemeGlobalStyles(styles, base)
	if p.cfg.RequireWCAGAAOnPublish {
		if checks, ok := buildStyleContrastChecks(clean); !ok {
			return ThemeGlobalStyles{}, fmt.Errorf("admin: Global Styles failed WCAG 2.1 AA contrast validation (%d checks evaluated)", len(checks))
		}
	}

	key := globalStylesKey(tid, th.ID)
	p.cms.mu.Lock()
	if p.cms.GlobalStyles == nil {
		p.cms.GlobalStyles = make(map[string]ThemeGlobalStyles)
	}
	prev, hadPrev := p.cms.GlobalStyles[key]
	p.cms.GlobalStyles[key] = clean
	if err := p.cms.persistLocked(); err != nil {
		if hadPrev {
			p.cms.GlobalStyles[key] = prev
		} else {
			delete(p.cms.GlobalStyles, key)
		}
		p.cms.mu.Unlock()
		return ThemeGlobalStyles{}, err
	}
	p.cms.mu.Unlock()

	p.appendThemeRevision(tid, th.ID, pr, "Saved Global Styles")
	p.invalidateTenantThemeSnapshots(tid, th.ID)
	p.v10InvalidateTags(ctx, []string{"theme:active", "site"})
	if err := p.recordAudit(ctx, pr, "theme.global_styles.saved", "themes", th.ID, fmt.Sprintf("Saved global styles for theme %q", th.Title), nil); err != nil {
		return ThemeGlobalStyles{}, err
	}
	return clean, nil
}

// ResetThemeGlobalStyles restores a theme's Global Styles to its clean Layer 1..4 defaults.
func (p *Panel) ResetThemeGlobalStyles(ctx context.Context, pr *Principal, themeID string) (ThemeGlobalStyles, error) {
	if err := p.checkCapability(ctx, pr, "theme.styles.reset", "themes", "edit_theme_options"); err != nil {
		return ThemeGlobalStyles{}, err
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	th := p.lookupThemeForTenant(tid, thID)
	if th.ID == "" || (thID != "" && th.ID != thID) {
		return ThemeGlobalStyles{}, ErrNotFound
	}
	key := globalStylesKey(tid, th.ID)
	p.cms.mu.Lock()
	if p.cms.GlobalStyles != nil {
		delete(p.cms.GlobalStyles, key)
	}
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return ThemeGlobalStyles{}, err
	}
	p.cms.mu.Unlock()

	p.appendThemeRevision(tid, th.ID, pr, "Reset Global Styles to defaults")
	p.invalidateTenantThemeSnapshots(tid, th.ID)
	p.v10InvalidateTags(ctx, []string{"theme:active", "site"})
	_ = p.recordAudit(ctx, pr, "theme.global_styles.reset", "themes", th.ID, fmt.Sprintf("Reset global styles for theme %q", th.Title), nil)
	return p.GetThemeGlobalStyles(tid, th.ID), nil
}

// wpThemeJSONDocument models the WordPress v3 theme.json interchange format.
type wpThemeJSONDocument struct {
	Schema   string `json:"$schema"`
	Version  int    `json:"version"`
	Title    string `json:"title,omitempty"`
	Settings struct {
		Layout struct {
			ContentSize string `json:"contentSize"`
			WideSize    string `json:"wideSize"`
		} `json:"layout"`
		Color struct {
			Palette []struct {
				Slug  string `json:"slug"`
				Color string `json:"color"`
				Name  string `json:"name"`
			} `json:"palette"`
		} `json:"color"`
		Typography struct {
			FontFamilies []struct {
				Slug       string `json:"slug"`
				Name       string `json:"name"`
				FontFamily string `json:"fontFamily"`
			} `json:"fontFamilies"`
		} `json:"typography"`
	} `json:"settings"`
	Styles struct {
		Color struct {
			Background string `json:"background"`
			Text       string `json:"text"`
		} `json:"color"`
		Typography struct {
			FontFamily string `json:"fontFamily"`
			FontSize   string `json:"fontSize"`
			LineHeight string `json:"lineHeight"`
		} `json:"typography"`
	} `json:"styles"`
}

// ExportThemeJSON serializes the resolved ThemeGlobalStyles as a portable WordPress v3 + $rawgo v1 theme.json document.
func (p *Panel) ExportThemeJSON(tenantID, themeID string) ([]byte, error) {
	tid := strings.TrimSpace(tenantID)
	st := p.GetThemeGlobalStyles(tid, themeID)
	th := p.lookupThemeForTenant(tid, st.ThemeID)

	var doc rawgoPortableThemeJSON
	doc.Schema = "https://schemas.wp.org/trunk/theme.json"
	doc.Version = 3
	doc.Title = firstNonEmptyToken(th.Title, st.ThemeID)
	doc.RawGo.Schema = v16ThemeSchema
	doc.RawGo.ID = st.ThemeID
	doc.RawGo.Title = th.Title
	doc.RawGo.Description = th.Description
	doc.RawGo.ThemeVersion = firstNonEmptyToken(th.Version, "1.0.0")
	doc.RawGo.Author = th.Author
	doc.RawGo.Parent = th.ChildOf
	doc.RawGo.PaletteTone = firstNonEmptyToken(th.PaletteTone, "light")
	doc.RawGo.Tags = append([]string(nil), th.Tags...)
	doc.RawGo.Tokens.Shared = map[string]string{
		"--raw-font-sans":      st.FontFamilyBody,
		"--raw-font-heading":   st.FontFamilyHeading,
		"--raw-font-mono":      st.FontFamilyMono,
		"--raw-container-md":   st.ContentSize,
		"--raw-container-xl":   st.WideSize,
		"--raw-text-base":      st.BaseFontSize,
		"--raw-leading-normal": st.LineHeight,
		"--raw-radius-md":      firstNonEmptyToken(st.RadiusMd, "0.5rem"),
		"--raw-space-4":        firstNonEmptyToken(st.SpaceUnit, "1rem"),
	}
	for k, v := range st.CustomTokens {
		if !strings.HasSuffix(k, "-light") && !strings.HasSuffix(k, "-dark") {
			doc.RawGo.Tokens.Shared[k] = v
		}
	}
	doc.RawGo.Tokens.Light = map[string]string{
		"--raw-bg":            st.BackgroundColor,
		"--raw-surface":       st.SurfaceColor,
		"--raw-text":          st.TextColor,
		"--raw-muted":         st.MutedColor,
		"--raw-primary":       st.PrimaryColor,
		"--raw-primary-hover": st.PrimaryHoverColor,
		"--raw-border":        st.BorderColor,
	}
	doc.RawGo.Tokens.Dark = map[string]string{
		"--raw-bg":            firstNonEmptyToken(st.DarkBackgroundColor, "#0f172a"),
		"--raw-surface":       firstNonEmptyToken(st.DarkSurfaceColor, "#1e293b"),
		"--raw-text":          firstNonEmptyToken(st.DarkTextColor, "#f1f5f9"),
		"--raw-muted":         firstNonEmptyToken(st.DarkMutedColor, "#cbd5e1"),
		"--raw-primary":       firstNonEmptyToken(st.DarkPrimaryColor, "#60a5fa"),
		"--raw-primary-hover": firstNonEmptyToken(st.DarkPrimaryHoverColor, "#93c5fd"),
		"--raw-border":        firstNonEmptyToken(st.DarkBorderColor, "#475569"),
	}

	doc.Settings.Layout.ContentSize = st.ContentSize
	doc.Settings.Layout.WideSize = st.WideSize
	doc.Settings.Color.Palette = []struct {
		Slug  string `json:"slug"`
		Name  string `json:"name"`
		Color string `json:"color"`
	}{
		{Slug: "base", Color: st.BackgroundColor, Name: "Base"},
		{Slug: "surface", Color: st.SurfaceColor, Name: "Surface"},
		{Slug: "contrast", Color: st.TextColor, Name: "Contrast"},
		{Slug: "muted", Color: st.MutedColor, Name: "Muted"},
		{Slug: "primary", Color: st.PrimaryColor, Name: "Primary"},
		{Slug: "primary-hover", Color: st.PrimaryHoverColor, Name: "Primary Hover"},
		{Slug: "border", Color: st.BorderColor, Name: "Border"},
	}
	doc.Settings.Typography.FontFamilies = []struct {
		Slug       string `json:"slug"`
		Name       string `json:"name"`
		FontFamily string `json:"fontFamily"`
	}{
		{Slug: "body", Name: "Body", FontFamily: st.FontFamilyBody},
		{Slug: "heading", Name: "Heading", FontFamily: st.FontFamilyHeading},
		{Slug: "monospace", Name: "Monospace", FontFamily: st.FontFamilyMono},
	}
	doc.Styles.Color.Background = st.BackgroundColor
	doc.Styles.Color.Text = st.TextColor
	doc.Styles.Typography.FontFamily = st.FontFamilyBody
	doc.Styles.Typography.FontSize = st.BaseFontSize
	doc.Styles.Typography.LineHeight = st.LineHeight
	return json.MarshalIndent(doc, "", "  ")
}

// ImportThemeJSON parses a WordPress v3 and/or $rawgo v1 theme.json document and saves its tokens into ThemeGlobalStyles.
func (p *Panel) ImportThemeJSON(ctx context.Context, pr *Principal, themeID string, raw []byte) (ThemeGlobalStyles, error) {
	var doc rawgoPortableThemeJSON
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ThemeGlobalStyles{}, fmt.Errorf("admin: invalid theme.json: %w", err)
	}
	if doc.Version != 0 && doc.Version < 2 {
		return ThemeGlobalStyles{}, fmt.Errorf("admin: unsupported theme.json version %d (expected 2 or 3)", doc.Version)
	}
	tid := effectiveTenantID(pr, true)
	cur := p.GetThemeGlobalStyles(tid, themeID)
	cur.ThemeID = Slugify(themeID)
	applyThemeJSONBytesToStyles(raw, &cur)
	return p.SaveThemeGlobalStyles(ctx, pr, cur)
}

// CompileThemeGlobalStylesCSS compiles a standalone, strict-CSP, 8-layer stylesheet from ThemeGlobalStyles
// uniting RawGo --raw-* design tokens (with light-dark(), <meta name="color-scheme">, prefers-contrast,
// forced-colors, and @container layout queries) and WordPress --wp--preset--* custom properties.
func CompileThemeGlobalStylesCSS(st ThemeGlobalStyles) string {
	base := DefaultThemeGlobalStyles(ThemeSpec{ID: st.ThemeID})
	c := normalizeThemeGlobalStyles(st, base)

	schemeProp := firstNonEmptyToken(c.ColorSchemeMode, "light dark")
	radiusMd := firstNonEmptyToken(c.RadiusMd, "0.5rem")
	space4 := firstNonEmptyToken(c.SpaceUnit, "1rem")
	darkBg := firstNonEmptyToken(c.DarkBackgroundColor, "#0f172a")
	darkSurf := firstNonEmptyToken(c.DarkSurfaceColor, "#1e293b")
	darkTxt := firstNonEmptyToken(c.DarkTextColor, "#f1f5f9")
	darkMuted := firstNonEmptyToken(c.DarkMutedColor, "#cbd5e1")
	darkPrim := firstNonEmptyToken(c.DarkPrimaryColor, "#60a5fa")
	darkPrimHover := firstNonEmptyToken(c.DarkPrimaryHoverColor, "#93c5fd")
	darkBorder := firstNonEmptyToken(c.DarkBorderColor, "#475569")

	var customTokBuf strings.Builder
	if len(c.CustomTokens) > 0 {
		keys := make([]string, 0, len(c.CustomTokens))
		for k := range c.CustomTokens {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&customTokBuf, "  %s: %s;\n", k, c.CustomTokens[k])
		}
	}

	var tokenLayer strings.Builder
	fmt.Fprintf(&tokenLayer, `@layer reset, tokens, base, themes, layout, components, utilities, overrides;
@layer tokens {
:root {
  color-scheme: %s;
  --raw-bg-light: %s;
  --raw-surface-light: %s;
  --raw-surface-raised-light: %s;
  --raw-text-light: %s;
  --raw-muted-light: %s;
  --raw-primary-light: %s;
  --raw-primary-hover-light: %s;
  --raw-primary-contrast-light: #ffffff;
  --raw-border-light: %s;
  --raw-bg-dark: %s;
  --raw-surface-dark: %s;
  --raw-surface-raised-dark: %s;
  --raw-text-dark: %s;
  --raw-muted-dark: %s;
  --raw-primary-dark: %s;
  --raw-primary-hover-dark: %s;
  --raw-primary-contrast-dark: #090d16;
  --raw-border-dark: %s;
  --raw-bg: var(--raw-bg-light);
  --raw-surface: var(--raw-surface-light);
  --raw-surface-raised: var(--raw-surface-raised-light);
  --raw-text: var(--raw-text-light);
  --raw-muted: var(--raw-muted-light);
  --raw-primary: var(--raw-primary-light);
  --raw-primary-hover: var(--raw-primary-hover-light);
  --raw-primary-contrast: var(--raw-primary-contrast-light);
  --raw-border: var(--raw-border-light);
  --raw-font-sans: %s;
  --raw-font-heading: %s;
  --raw-font-mono: %s;
  --raw-container-md: %s;
  --raw-container-xl: %s;
  --raw-text-base: %s;
  --raw-leading-normal: %s;
  --raw-radius-md: %s;
  --raw-space-4: %s;
%s  --wp--preset--color--base: %s;
  --wp--preset--color--surface: %s;
  --wp--preset--color--contrast: %s;
  --wp--preset--color--muted: %s;
  --wp--preset--color--primary: %s;
  --wp--preset--color--primary-hover: %s;
  --wp--preset--color--border: %s;
  --wp--preset--font-family--body: %s;
  --wp--preset--font-family--heading: %s;
  --wp--preset--font-family--mono: %s;
  --wp--style--global--content-size: %s;
  --wp--style--global--wide-size: %s;
  --wp--style--global--font-size: %s;
  --wp--style--global--line-height: %s;
}
}
`,
		schemeProp,
		c.BackgroundColor, c.SurfaceColor, c.SurfaceColor, c.TextColor, c.MutedColor, c.PrimaryColor, c.PrimaryHoverColor, c.BorderColor,
		darkBg, darkSurf, darkSurf, darkTxt, darkMuted, darkPrim, darkPrimHover, darkBorder,
		c.FontFamilyBody, c.FontFamilyHeading, c.FontFamilyMono,
		c.ContentSize, c.WideSize, c.BaseFontSize, c.LineHeight, radiusMd, space4,
		customTokBuf.String(),
		c.BackgroundColor, c.SurfaceColor, c.TextColor, c.MutedColor, c.PrimaryColor, c.PrimaryHoverColor, c.BorderColor,
		c.FontFamilyBody, c.FontFamilyHeading, c.FontFamilyMono,
		c.ContentSize, c.WideSize, c.BaseFontSize, c.LineHeight,
	)

	if schemeProp != "light" && schemeProp != "dark" {
		tokenLayer.WriteString(`@layer themes {
  :root {
    --wp--preset--color--base: var(--raw-bg);
    --wp--preset--color--surface: var(--raw-surface);
    --wp--preset--color--contrast: var(--raw-text);
    --wp--preset--color--muted: var(--raw-muted);
    --wp--preset--color--primary: var(--raw-primary);
    --wp--preset--color--primary-hover: var(--raw-primary-hover);
    --wp--preset--color--border: var(--raw-border);
  }
  :root:has(> head > meta[name="color-scheme"][content="dark"]) {
    color-scheme: dark;
  }
  :root:has(> head > meta[name="color-scheme"][content="light"]) {
    color-scheme: light;
  }
  @media (prefers-color-scheme: dark) {
    :root:not([data-rg-theme="light"]):not([data-raw-theme="light"]) {
      --raw-bg: var(--raw-bg-dark);
      --raw-surface: var(--raw-surface-dark);
      --raw-surface-raised: var(--raw-surface-raised-dark);
      --raw-text: var(--raw-text-dark);
      --raw-muted: var(--raw-muted-dark);
      --raw-primary: var(--raw-primary-dark);
      --raw-primary-hover: var(--raw-primary-hover-dark);
      --raw-primary-contrast: var(--raw-primary-contrast-dark);
      --raw-border: var(--raw-border-dark);
    }
  }
  [data-rg-theme="dark"], [data-raw-theme="dark"] {
    color-scheme: dark;
    --raw-bg: var(--raw-bg-dark);
    --raw-surface: var(--raw-surface-dark);
    --raw-surface-raised: var(--raw-surface-raised-dark);
    --raw-text: var(--raw-text-dark);
    --raw-muted: var(--raw-muted-dark);
    --raw-primary: var(--raw-primary-dark);
    --raw-primary-hover: var(--raw-primary-hover-dark);
    --raw-primary-contrast: var(--raw-primary-contrast-dark);
    --raw-border: var(--raw-border-dark);
  }
  [data-rg-theme="light"], [data-raw-theme="light"] {
    color-scheme: light;
    --raw-bg: var(--raw-bg-light);
    --raw-surface: var(--raw-surface-light);
    --raw-surface-raised: var(--raw-surface-raised-light);
    --raw-text: var(--raw-text-light);
    --raw-muted: var(--raw-muted-light);
    --raw-primary: var(--raw-primary-light);
    --raw-primary-hover: var(--raw-primary-hover-light);
    --raw-primary-contrast: var(--raw-primary-contrast-light);
    --raw-border: var(--raw-border-light);
  }
  @supports (color: light-dark(white, black)) {
    :root:not([data-rg-theme="light"]):not([data-rg-theme="dark"]) {
      --raw-bg: light-dark(var(--raw-bg-light), var(--raw-bg-dark));
      --raw-surface: light-dark(var(--raw-surface-light), var(--raw-surface-dark));
      --raw-surface-raised: light-dark(var(--raw-surface-raised-light), var(--raw-surface-raised-dark));
      --raw-text: light-dark(var(--raw-text-light), var(--raw-text-dark));
      --raw-muted: light-dark(var(--raw-muted-light), var(--raw-muted-dark));
      --raw-primary: light-dark(var(--raw-primary-light), var(--raw-primary-dark));
      --raw-primary-hover: light-dark(var(--raw-primary-hover-light), var(--raw-primary-hover-dark));
      --raw-primary-contrast: light-dark(var(--raw-primary-contrast-light), var(--raw-primary-contrast-dark));
      --raw-border: light-dark(var(--raw-border-light), var(--raw-border-dark));
    }
  }
  @media (prefers-contrast: more) {
    :root { --raw-border-light: #1e293b; --raw-border-dark: #e2e8f0; }
  }
  @media (forced-colors: active) {
    :root { --raw-bg: Canvas; --raw-surface: Canvas; --raw-text: CanvasText; --raw-border: CanvasText; --raw-primary: Highlight; }
  }
}
`)
	}

	return tokenLayer.String() + `@layer components {
html:has(#wpadminbar.wp-frontend-adminbar) {
  padding-top: 32px;
  scroll-padding-top: 44px;
}
body.wp-block-theme-body, body.raw-theme-body {
  margin: 0;
  background: var(--wp--preset--color--base);
  color: var(--wp--preset--color--contrast);
  font-family: var(--wp--preset--font-family--body);
  font-size: var(--wp--style--global--font-size);
  line-height: var(--wp--style--global--line-height);
  -webkit-font-smoothing: antialiased;
}
.rg-public-content-grid {
  container-type: inline-size;
  max-width: var(--wp--style--global--wide-size);
  margin-inline: auto;
  padding-inline: 1.5rem;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 2rem;
}
@container (min-width: 860px) {
  .rg-public-content-grid {
    grid-template-columns: minmax(0, 1fr) 280px;
    align-items: start;
  }
}
.wp-widget-area {
  container-type: inline-size;
}
.screen-reader-text {
  position: absolute !important;
  clip-path: inset(50%) !important;
  overflow: hidden !important;
  width: 1px !important;
  height: 1px !important;
  margin: -1px !important;
  padding: 0 !important;
  border: 0 !important;
  white-space: nowrap !important;
}
.skip-link.screen-reader-text:focus {
  clip-path: none !important;
  width: auto !important;
  height: auto !important;
  margin: 0 !important;
  padding: 10px 16px !important;
  top: 8px;
  left: 8px;
  z-index: 100001;
  background: var(--wp--preset--color--surface);
  color: var(--wp--preset--color--primary);
  border: 2px solid var(--wp--preset--color--primary);
  font-weight: 600;
}

/* Logged-in Front-End WordPress Admin Bar (#wpadminbar) */
#wpadminbar.wp-frontend-adminbar {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  height: 32px;
  z-index: 99999;
  background: #1d2327;
  color: #f0f0f1;
  font: 400 13px/32px -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 8px;
}
#wpadminbar.wp-frontend-adminbar ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  align-items: center;
}
#wpadminbar.wp-frontend-adminbar li {
  position: relative;
}
#wpadminbar.wp-frontend-adminbar a,
#wpadminbar.wp-frontend-adminbar .ab-btn-link {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  padding: 0 10px;
  color: #f0f0f1;
  text-decoration: none;
  background: transparent;
  border: 0;
  font: inherit;
  cursor: pointer;
}
#wpadminbar.wp-frontend-adminbar li:hover > a,
#wpadminbar.wp-frontend-adminbar li:focus-within > a,
#wpadminbar.wp-frontend-adminbar .ab-btn-link:hover {
  background: #2c3338;
  color: #72aee6;
}
#wpadminbar.wp-frontend-adminbar .ab-sub-wrapper {
  display: none;
  position: absolute;
  top: 32px;
  left: 0;
  min-width: 180px;
  background: #2c3338;
  box-shadow: 0 3px 5px rgba(0, 0, 0, 0.2);
  z-index: 100000;
}
#wpadminbar.wp-frontend-adminbar li:hover > .ab-sub-wrapper,
#wpadminbar.wp-frontend-adminbar li:focus-within > .ab-sub-wrapper {
  display: block;
}
#wpadminbar.wp-frontend-adminbar .ab-sub-wrapper ul {
  display: block;
  padding: 4px 0;
}
#wpadminbar.wp-frontend-adminbar .ab-sub-wrapper a {
  display: block;
  height: auto;
  line-height: 1.5;
  padding: 6px 12px;
}
#wpadminbar.wp-frontend-adminbar .ab-pending-bubble {
  display: inline-block;
  min-width: 18px;
  height: 18px;
  line-height: 18px;
  padding: 0 5px;
  border-radius: 9px;
  background: #d63638;
  color: #ffffff;
  font-size: 11px;
  font-weight: 600;
  text-align: center;
}
@media screen and (max-width: 782px) {
  html:has(#wpadminbar.wp-frontend-adminbar) {
    padding-top: 46px;
    scroll-padding-top: 58px;
  }
  #wpadminbar.wp-frontend-adminbar {
    height: 46px;
    line-height: 46px;
  }
  #wpadminbar.wp-frontend-adminbar a,
  #wpadminbar.wp-frontend-adminbar .ab-btn-link {
    height: 46px;
  }
  #wpadminbar.wp-frontend-adminbar .ab-hide-mobile {
    display: none;
  }
}

/* WordPress Block Theme Layout (.wp-site-blocks) */
.wp-site-blocks {
  min-height: 100dvh;
  display: grid;
  grid-template-rows: auto 1fr auto;
}
.wp-block-template-header {
  border-bottom: 1px solid var(--wp--preset--color--border);
  padding: 1.25rem 1.5rem;
}
.wp-block-header-inner {
  max-width: var(--wp--style--global--wide-size);
  margin: 0 auto;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
}
.wp-block-site-title {
  margin: 0;
  font-family: var(--wp--preset--font-family--heading);
  font-size: 1.35rem;
  font-weight: 700;
}
.wp-block-site-title a {
  color: var(--wp--preset--color--contrast);
  text-decoration: none;
}
.wp-block-site-tagline {
  margin: 0.15rem 0 0;
  font-size: 0.875rem;
  color: var(--wp--preset--color--muted);
}
.wp-block-navigation ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 1.1rem;
}
.wp-block-navigation a {
  color: var(--wp--preset--color--contrast);
  text-decoration: none;
  font-size: 0.95rem;
  padding-bottom: 3px;
  border-bottom: 2px solid transparent;
}
.wp-block-navigation a:hover {
  color: var(--wp--preset--color--primary);
}
.wp-block-navigation a[aria-current="page"] {
  color: var(--wp--preset--color--primary);
  border-bottom-color: var(--wp--preset--color--primary);
  font-weight: 600;
}

.wp-block-main {
  width: 100%%;
  max-width: var(--wp--style--global--wide-size);
  margin: 0 auto;
  padding: 2.5rem 1.5rem 4rem;
  container-type: inline-size;
}
.wp-block-constrained {
  max-width: var(--wp--style--global--content-size);
  margin-inline: auto;
}
.wp-block-query-header {
  max-width: var(--wp--style--global--content-size);
  margin: 0 auto 2.25rem;
}
.wp-author-archive-header {
  max-width: var(--wp--style--global--content-size);
  margin: 0 auto 2rem;
  padding: 1.5rem;
  border: 1px solid var(--raw-border);
  border-radius: var(--raw-radius-md);
  background: var(--raw-surface);
}
.wp-author-archive-card {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: 1.25rem;
}
.wp-author-avatar img,
.wp-author-avatar svg {
  display: block;
  width: 72px;
  height: 72px;
  border-radius: 999px;
  object-fit: cover;
}
.wp-author-bio-wrap {
  flex: 1 1 240px;
  min-width: 0;
}
.wp-author-description {
  margin: 0.65rem 0 0;
  line-height: 1.6;
}
.wp-sticky-badge {
  display: inline-block;
  padding: 0.1rem 0.5rem;
  border-radius: 999px;
  font-size: 0.75rem;
  font-weight: 600;
  background: var(--raw-primary);
  color: #ffffff;
  margin-inline-end: 0.4rem;
}
.wp-post-navigation {
  margin: 2.5rem 0 1.5rem;
  padding-block-start: 1.5rem;
  border-block-start: 1px solid var(--raw-border);
}
.wp-post-navigation .nav-links {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 1rem;
}
.wp-post-navigation .nav-previous,
.wp-post-navigation .nav-next {
  flex: 1 1 220px;
}
.wp-post-navigation .nav-next {
  text-align: end;
}
.wp-post-navigation .nav-subtitle {
  display: block;
  font-size: 0.8rem;
  color: var(--raw-muted);
}
.wp-post-navigation .nav-title {
  font-weight: 600;
}
.wp-block-query-title {
  font-family: var(--wp--preset--font-family--heading);
  font-size: clamp(1.75rem, 4vw, 2.75rem);
  line-height: 1.18;
  margin: 0 0 0.65rem;
}
@supports (font-size: 1cqi) {
  .wp-block-query-title {
    font-size: clamp(1.75rem, 4cqi, 2.75rem);
  }
}

.wp-block-post-template {
  display: grid;
  gap: 1.75rem;
  max-width: var(--wp--style--global--content-size);
  margin: 0 auto;
}
article.wp-block-post-card {
  container-type: inline-size;
  background: var(--wp--preset--color--base);
  border: 1px solid var(--wp--preset--color--border);
  padding: 1.5rem;
  display: grid;
  gap: 0.75rem;
}
article.wp-block-post-card > img {
  width: 100%%;
  aspect-ratio: 16 / 9;
  object-fit: cover;
  border: 1px solid var(--wp--preset--color--border);
}
@container (min-width: 560px) {
  article.wp-block-post-card:has(> img) {
    grid-template-columns: 200px 1fr;
    align-items: start;
    column-gap: 1.25rem;
  }
  article.wp-block-post-card:has(> img) > img {
    grid-row: 1 / span 3;
    aspect-ratio: 4 / 3;
  }
}
article.wp-block-post-card h2 {
  margin: 0;
  font-family: var(--wp--preset--font-family--heading);
  font-size: clamp(1.25rem, 2.6vw, 1.65rem);
  line-height: 1.28;
}
article.wp-block-post-card h2 a {
  color: var(--wp--preset--color--contrast);
  text-decoration: none;
}
article.wp-block-post-card h2 a:hover {
  color: var(--wp--preset--color--primary);
  text-decoration: underline;
}
.wp-block-post-meta {
  font-size: 0.85rem;
  color: var(--wp--preset--color--muted);
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
}
.wp-sticky-badge {
  display: inline-block;
  padding: 1px 7px;
  font-size: 0.75rem;
  font-weight: 600;
  border: 1px solid var(--wp--preset--color--primary);
  color: var(--wp--preset--color--primary);
}
article.wp-block-post-card footer a,
.wp-block-site-search a,
.wp-entry-content a,
.wp-taxonomy-chips a,
.wp-pagination a {
  color: var(--wp--preset--color--primary);
}
article.wp-block-post-card footer a:hover,
.wp-entry-content a:hover {
  color: var(--wp--preset--color--primary-hover);
}

.wp-entry-header {
  margin-bottom: 1.75rem;
}
.wp-entry-title {
  font-family: var(--wp--preset--font-family--heading);
  font-size: clamp(1.85rem, 4.5vw, 2.85rem);
  line-height: 1.16;
  margin: 0.35rem 0 0.75rem;
}
.wp-entry-excerpt {
  font-size: 1.2rem;
  color: var(--wp--preset--color--muted);
  margin: 0 0 1rem;
}
.wp-entry-featured-img {
  width: 100%%;
  max-height: 440px;
  object-fit: cover;
  margin: 0 0 1.75rem;
  border: 1px solid var(--wp--preset--color--border);
}
.wp-entry-content h2, .wp-entry-content h3, .wp-entry-content h4 {
  font-family: var(--wp--preset--font-family--heading);
  line-height: 1.25;
  margin-top: 1.85rem;
}
.wp-entry-content pre {
  font-family: var(--wp--preset--font-family--mono);
  background: var(--wp--preset--color--surface);
  border: 1px solid var(--wp--preset--color--border);
  padding: 1rem;
  overflow-x: auto;
  font-size: 0.9rem;
}
.wp-entry-content blockquote, .cms-quote {
  border-inline-start: 4px solid var(--wp--preset--color--primary);
  margin: 1.5rem 0;
  padding: 0.25rem 0 0.25rem 1.25rem;
  font-style: italic;
}
.cms-callout {
  background: var(--wp--preset--color--surface);
  border-inline-start: 4px solid var(--wp--preset--color--primary);
  padding: 1rem 1.25rem;
  margin: 1.25rem 0;
}
.cms-columns-2 {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(240px, 1fr));
  gap: 1.5rem;
  margin: 1.25rem 0;
}
.cms-table {
  width: 100%%;
  border-collapse: collapse;
  margin: 1.25rem 0;
}
.cms-table th, .cms-table td {
  border: 1px solid var(--wp--preset--color--border);
  padding: 0.6rem 0.75rem;
  text-align: left;
}
.cms-btn {
  display: inline-block;
  padding: 0.6rem 1.2rem;
  background: var(--wp--preset--color--primary);
  color: #ffffff !important;
  text-decoration: none;
  font-weight: 600;
}
.cms-btn:hover {
  background: var(--wp--preset--color--primary-hover);
}

.wp-taxonomy-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  margin: 1.75rem 0;
}
.wp-taxonomy-chip {
  display: inline-block;
  padding: 0.2rem 0.65rem;
  background: var(--wp--preset--color--surface);
  border: 1px solid var(--wp--preset--color--border);
  text-decoration: none;
  font-size: 0.84rem;
}
.wp-site-search-form {
  display: flex;
  gap: 0.5rem;
  margin: 1rem 0 1.75rem;
}
.wp-site-search-form input[type="search"],
.wp-comment-form input,
.wp-comment-form textarea {
  font: inherit;
  padding: 0.5rem 0.75rem;
  border: 1px solid var(--wp--preset--color--border);
  background: var(--wp--preset--color--base);
  color: var(--wp--preset--color--contrast);
  width: 100%%;
}
.wp-site-btn {
  font: inherit;
  font-weight: 600;
  padding: 0.5rem 1.1rem;
  background: var(--wp--preset--color--primary);
  color: #ffffff;
  border: 1px solid var(--wp--preset--color--primary);
  cursor: pointer;
}
.wp-site-btn:hover {
  background: var(--wp--preset--color--primary-hover);
}
.wp-comments-area {
  margin-top: 3rem;
  padding-top: 2rem;
  border-top: 1px solid var(--wp--preset--color--border);
}
.wp-comment-list,
.wp-comment-list ol.children {
  list-style: none;
  margin: 0;
  padding: 0;
}
.wp-comment-list ol.children {
  margin-inline-start: 2rem;
  padding-inline-start: 1rem;
  border-inline-start: 2px solid var(--wp--preset--color--border);
}
.wp-comment-item {
  padding: 1rem 0;
  border-bottom: 1px solid var(--wp--preset--color--border);
}
.wp-comment-item .comment-meta {
  display: flex;
  align-items: center;
  gap: 0.75rem;
  margin-bottom: 0.5rem;
}
.wp-comment-avatar {
  display: inline-flex;
  flex-shrink: 0;
}
.comment-reply-link,
#cancel-comment-reply-link {
  font-size: 0.875rem;
  font-weight: 600;
}
.comment-form-cookies-consent {
  display: flex;
  align-items: center;
  gap: 0.5rem;
}
.comment-form-cookies-consent input[type="checkbox"] {
  width: auto;
}
mark.wp-search-highlight {
  background-color: #fff3b0;
  color: #1d2327;
  padding: 0 0.15em;
  border-radius: 2px;
  text-decoration: underline;
  text-decoration-thickness: 2px;
}
.wp-page-links {
  display: inline-flex;
  gap: 0.5rem;
  align-items: center;
}
.wp-page-links .current {
  font-weight: 700;
  text-decoration: underline;
}
.wp-custom-header {
  position: relative;
  overflow: clip;
  border-bottom: 1px solid var(--wp--preset--color--border);
}
.wp-custom-header-img {
  display: block;
  inline-size: 100%;
  object-fit: cover;
}
.wp-custom-header-compact .wp-custom-header-img { block-size: 180px; }
.wp-custom-header-standard .wp-custom-header-img { block-size: 280px; }
.wp-custom-header-hero .wp-custom-header-img { block-size: 420px; }
.wp-custom-header-caption {
  position: absolute;
  inset-inline: 1.5rem;
  inset-block-end: 1.25rem;
  padding: 0.5rem 0.9rem;
  background: rgba(15, 23, 42, 0.78);
  color: #ffffff;
  border-radius: 4px;
  inline-size: fit-content;
}
.wp-custom-bg-media {
  position: fixed;
  inset: 0;
  inline-size: 100%;
  block-size: 100%;
  z-index: -1;
  opacity: 0.14;
  pointer-events: none;
}
.wp-custom-bg-media.is-cover { object-fit: cover; }
.wp-custom-bg-media.is-contain { object-fit: contain; }
.wp-post-format-badge {
  display: inline-block;
  padding: 0.12rem 0.5rem;
  margin-inline-end: 0.45rem;
  border-radius: 3px;
  font-size: 0.72rem;
  font-weight: 700;
  text-transform: uppercase;
  letter-spacing: 0.04em;
  background: var(--wp--preset--color--surface);
  border: 1px solid var(--wp--preset--color--border);
  color: var(--wp--preset--color--primary);
}
article.format-quote .wp-entry-content {
  border-inline-start: 4px solid var(--wp--preset--color--primary);
  padding-inline-start: 1.25rem;
  font-style: italic;
}
article.format-chat .wp-entry-content {
  font-family: var(--wp--preset--font-family--mono, monospace);
}
.wp-shortcode-gallery {
  display: grid;
  inline-size: 100%;
  gap: 1rem;
  margin-block: 1.5rem;
  grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
}
.wp-shortcode-gallery.gallery-columns-1 { grid-template-columns: 1fr; }
.wp-shortcode-gallery.gallery-columns-2 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.wp-shortcode-gallery.gallery-columns-3 { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.wp-shortcode-gallery.gallery-columns-4 { grid-template-columns: repeat(4, minmax(0, 1fr)); }
.wp-shortcode-gallery .gallery-item {
  margin: 0;
}
.wp-shortcode-gallery .gallery-item img {
  display: block;
  inline-size: 100%;
  block-size: auto;
  aspect-ratio: 4 / 3;
  object-fit: cover;
  border-radius: 4px;
}
figure.wp-caption {
  margin-block: 1.5rem;
  max-inline-size: 100%;
}
figure.wp-caption img {
  display: block;
  max-inline-size: 100%;
  block-size: auto;
}
.wp-caption-text {
  margin-top: 0.45rem;
  font-size: 0.875rem;
  color: var(--wp--preset--color--muted);
}
.wp-shortcode-audio audio,
.wp-shortcode-video video {
  display: block;
  max-inline-size: 100%;
}
body.wp-embed-body {
  margin: 0;
  padding: 0;
  background: var(--wp--preset--color--base);
  color: var(--wp--preset--color--contrast);
  font-family: var(--wp--preset--font-family--body);
}
article.wp-embed,
figure.wp-embed-card {
  margin: 1.5rem 0;
  padding: 1.25rem;
  background: var(--wp--preset--color--surface);
  border: 1px solid var(--wp--preset--color--border);
  border-radius: var(--wp--custom--radius-md, 4px);
}
body.wp-embed-body article.wp-embed {
  margin: 0;
}
.wp-embed-featured-image img {
  display: block;
  inline-size: 100%;
  block-size: auto;
  aspect-ratio: 16 / 9;
  object-fit: cover;
  margin-bottom: 0.9rem;
}
.wp-embed-heading {
  font-family: var(--wp--preset--font-family--heading);
  font-size: 1.2rem;
  font-weight: 700;
  margin: 0 0 0.5rem;
}
.wp-embed-provider-badge {
  display: inline-block;
  font-size: 0.72rem;
  font-weight: 700;
  text-transform: uppercase;
  letter-spacing: 0.04em;
  padding: 0.12rem 0.45rem;
  margin-bottom: 0.35rem;
  border: 1px solid var(--wp--preset--color--border);
  border-radius: 3px;
}
.wp-embed-footer {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: 0.75rem;
  margin-top: 1rem;
  padding-top: 0.75rem;
  border-top: 1px solid var(--wp--preset--color--border);
  font-size: 0.85rem;
}
.wp-comment-form {
  display: grid;
  gap: 0.85rem;
  margin-top: 1.5rem;
}
.wp-notice-banner {
  padding: 0.75rem 1rem;
  background: var(--wp--preset--color--surface);
  border-inline-start: 4px solid var(--wp--preset--color--primary);
  margin-bottom: 1.25rem;
}
.wp-pagination {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-top: 2rem;
  padding-top: 1rem;
  border-top: 1px solid var(--wp--preset--color--border);
}
.wp-block-template-footer {
  border-top: 1px solid var(--wp--preset--color--border);
  padding: 1.75rem 1.5rem;
  font-size: 0.875rem;
  color: var(--wp--preset--color--muted);
}
.wp-block-footer-inner {
  max-width: var(--wp--style--global--wide-size);
  margin: 0 auto;
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 1rem;
}
dialog:modal {
  overscroll-behavior: contain;
}
dialog::backdrop {
  overflow: hidden;
  overscroll-behavior: contain;
  background: rgba(15, 23, 42, 0.78);
}
dialog.wp-lightbox-dialog[open] {
  max-inline-size: min(92dvw, 72rem);
  max-block-size: 90dvh;
  padding: 1rem;
  border: 1px solid var(--wp--preset--color--border);
  background: var(--wp--preset--color--surface);
  color: var(--wp--preset--color--contrast);
}
.wp-lightbox-frame img {
  display: block;
  max-inline-size: 100%;
  max-block-size: 74dvh;
  margin-inline: auto;
  object-fit: contain;
}
.wp-lightbox-trigger {
  padding: 0;
  border: 0;
  background: transparent;
  cursor: zoom-in;
  display: block;
}
.wp-lightbox-caption {
  font-size: 1rem;
  margin: 0.75rem 0 0;
}
.wp-block-accordion details {
  border-block-end: 1px solid var(--wp--preset--color--border);
  padding-block: 0.5rem;
}
.wp-block-accordion summary {
  list-style: none;
  display: flex;
  align-items: center;
  gap: 0.5ch;
  font-weight: 600;
  cursor: pointer;
}
.wp-block-accordion summary::before {
  content: "▸";
  display: inline-block;
  transition: rotate 0.2s ease;
}
.wp-block-accordion details[open] > summary::before {
  rotate: 90deg;
}
.wp-block-accordion details::details-content {
  interpolate-size: allow-keywords;
  overflow: clip;
  contain: layout;
}
.wp-block-accordion details:not([open])::details-content {
  block-size: 0;
}
@media (prefers-reduced-motion: no-preference) {
  .wp-block-accordion details::details-content {
    transition: block-size 0.24s ease-in-out, content-visibility 0.24s ease-in-out, display 0.24s ease-in-out;
    transition-behavior: allow-discrete;
  }
}
.wp-accordion-toggle-all[aria-expanded="true"] .expand,
.wp-accordion-toggle-all[aria-expanded="false"] .collapse {
  display: none;
}
.wp-block-tabs-list {
  display: flex;
  overflow-x: auto;
  border-block-end: 1px solid var(--wp--preset--color--border);
  gap: 0.25rem;
}
.wp-block-tabs-list [role="tab"] {
  flex: none;
  position: relative;
  appearance: none;
  background: transparent;
  border: 0;
  padding: 0.65rem 1rem;
  font: inherit;
  color: var(--wp--preset--color--contrast);
  cursor: pointer;
}
.wp-block-tabs-list [role="tab"][aria-selected="true"] {
  color: var(--wp--preset--color--primary);
}
.wp-block-tabs-list [role="tab"][aria-selected="true"]::after {
  content: "";
  position: absolute;
  inset: auto 0 0;
  border-block-end: 3px solid var(--wp--preset--color--primary);
}
.wp-tab-panel-inner {
  padding-block: 1rem;
}
.wp-query-filter-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  margin-block-end: 1rem;
}
.wp-query-grid {
  display: grid;
  gap: 1.25rem;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
}
.wp-block-template-header.is-measuring * {
  transition: none !important;
}
.wp-block-template-header .wp-nav-mobile-toggle {
  anchor-name: --wp-menu-btn;
  padding: 0.45rem 0.85rem;
  background: var(--wp--preset--color--surface);
  border: 1px solid var(--wp--preset--color--border);
  color: var(--wp--preset--color--contrast);
  font: inherit;
  cursor: pointer;
}
.wp-block-template-header:not(.is-wide) .wp-block-navigation__container[popover] {
  position: fixed;
  inset: auto;
  inset-block-start: 4.5rem;
  inset-block-start: anchor(--wp-menu-btn bottom);
  inset-inline-end: 1rem;
  inline-size: min(80dvw, 22rem);
  max-block-size: calc(100dvh - 6rem);
  overflow: auto;
  padding: 1rem;
  background: var(--wp--preset--color--surface);
  border: 1px solid var(--wp--preset--color--border);
}
.wp-block-template-header:not(.is-wide) .wp-block-navigation__container[popover]:not(:is(:popover-open, .\:popover-open)) {
  display: none;
}
.wp-block-template-header:not(.is-wide) .wp-block-navigation__container[popover]:is(:popover-open, .\:popover-open) {
  display: grid;
  gap: 0.5rem;
}
.wp-block-template-header.is-wide .wp-nav-mobile-toggle {
  display: none;
}
.wp-nav-submenu-toggle {
  appearance: none;
  background: transparent;
  border: 0;
  padding: 0.15rem 0.35rem;
  color: inherit;
  cursor: pointer;
}
.rg-public-wizard, .rg-events-hub, .rg-single-event, .rg-customer-portal, .rg-provider-portal, .rg-meeting-poll, .rg-routing-form {
  display: grid;
  gap: 1.25rem;
}
.rg-wizard-steps, .rg-view-pills {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
}
.rg-step-pill, .rg-rrule-pill {
  display: inline-block;
  padding: 0.25rem 0.75rem;
  background: var(--wp--preset--color--surface);
  border: 1px solid var(--wp--preset--color--border);
  font-size: 0.85rem;
}
.rg-step-pill.is-active, .wp-taxonomy-chip.is-active {
  border-color: var(--wp--preset--color--primary);
  font-weight: 700;
}
.rg-slot-grid, .rg-events-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(230px, 1fr));
  gap: 0.85rem;
}
.rg-slot-option, .rg-event-card, .rg-portal-ticket-card, .rg-public-booking-block, .rg-public-booking-card {
  padding: 1rem;
  background: var(--wp--preset--color--surface);
  border: 1px solid var(--wp--preset--color--border);
}
.rg-portal-ticket-card {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: 1rem;
}
.rg-seating-svg, .rg-venue-locator-svg {
  width: 100%%;
  max-width: 640px;
  height: auto;
  border: 1px solid var(--wp--preset--color--border);
  background: var(--wp--preset--color--surface);
}
.rg-seating-stage { fill: var(--wp--preset--color--contrast); }
.rg-seating-stage-text { fill: var(--wp--preset--color--base); font-size: 12px; font-weight: 700; }
.rg-seating-section { fill: none; stroke: var(--wp--preset--color--border); stroke-dasharray: 4 3; }
.rg-seat-node circle, .rg-seat-node rect { fill: var(--wp--preset--color--base); stroke: var(--wp--preset--color--primary); stroke-width: 2; cursor: pointer; }
.rg-seat-node.is-selected circle, .rg-seat-node.is-selected rect { fill: var(--wp--preset--color--primary); }
.rg-seat-node.is-sold circle, .rg-seat-node.is-held circle { fill: var(--wp--preset--color--border); stroke: var(--wp--preset--color--muted); cursor: not-allowed; }
.rg-seat-label { font-size: 9px; fill: var(--wp--preset--color--contrast); pointer-events: none; }
.rg-map-bg { fill: var(--wp--preset--color--surface); }
.rg-map-pin { fill: var(--wp--preset--color--primary); }
.rg-map-label { font-size: 11px; fill: var(--wp--preset--color--contrast); }
.wp-entry-title, .wp-block-query-title, .wp-entry-content :is(h1, h2, h3) {
  text-wrap: balance;
}
.wp-entry-content :is(p, blockquote, li) {
  text-wrap: pretty;
  overflow-wrap: break-word;
}
sup.fn a {
  font-size: 0.78em;
  font-weight: 600;
  text-decoration: none;
  padding-inline: 0.12em;
}
ol.wp-block-footnotes {
  margin-block-start: 2.25rem;
  padding-block-start: 1rem;
  padding-inline-start: 1.5rem;
  border-block-start: 1px solid var(--wp--preset--color--border);
  font-size: 0.9rem;
  line-height: 1.55;
  color: var(--wp--preset--color--muted);
}
ol.wp-block-footnotes li {
  margin-block-end: 0.45rem;
}
a.wp-block-footnotes-backlink {
  text-decoration: none;
  margin-inline-start: 0.25rem;
}
@media (prefers-reduced-motion: reduce) {
  :where(a, button, input, select, textarea, summary) { transition: none !important; animation: none !important; }
}
}
`
}

// FrontendAdminBarOptions configures the logged-in WordPress Front-End Admin Bar (#wpadminbar)
// rendered at the top of public site pages.
type FrontendAdminBarOptions struct {
	SiteTitle       string
	AdminPrefix     string // Defaults to "/admin"
	Principal       *Principal
	EditContentType string // Optional singular content type currently viewed (e.g. "post" or "page")
	EditContentID   string // Optional singular content ID currently viewed
	EditLabel       string // Optional custom label (defaults to "Edit Post" / "Edit Page")
	PendingComments int
	LogoutURL       string // Optional POST/GET logout endpoint
	LogoutCSRFToken string // Optional CSRF token when LogoutURL uses POST
	LogoutCSRFName  string // Field name for LogoutCSRFToken (defaults to "_csrf")
}

// RenderFrontendAdminBarHTML renders the 32px desktop / 46px mobile WordPress Front-End Admin Bar
// for an authenticated Principal. Returns "" when opts.Principal is nil.
func RenderFrontendAdminBarHTML(p *Panel, opts FrontendAdminBarOptions) string {
	pr := opts.Principal
	if pr == nil {
		return ""
	}
	prefix := opts.AdminPrefix
	if prefix == "" && p != nil {
		prefix = p.prefix
	}
	if prefix == "" {
		prefix = "/admin"
	}
	siteTitle := strings.TrimSpace(opts.SiteTitle)
	if siteTitle == "" && p != nil {
		siteTitle, _ = p.resolveSiteIdentity(effectiveTenantID(pr, true))
	}
	if siteTitle == "" {
		siteTitle = "Site"
	}

	canPosts := p == nil || p.PrincipalHasCapability(pr, "edit_posts")
	canPages := p == nil || p.PrincipalHasCapability(pr, "edit_pages")
	canMedia := p == nil || p.PrincipalHasCapability(pr, "upload_files")
	canUsers := p == nil || p.PrincipalHasCapability(pr, "create_users")
	canTheme := p == nil || p.PrincipalHasCapability(pr, "edit_theme_options")
	canCmts := p == nil || p.PrincipalHasCapability(pr, "moderate_comments")

	var b strings.Builder
	b.WriteString(`<div id="wpadminbar" class="nojq wp-frontend-adminbar" role="navigation" aria-label="Toolbar">`)
	b.WriteString(`<ul id="wp-admin-bar-root-default" class="ab-top-menu">`)
	emblemTenant := effectiveTenantID(pr, true)
	fmt.Fprintf(&b, `<li id="wp-admin-bar-wp-logo"><a class="ab-item" href="%s" aria-label="Dashboard">%s</a></li>`,
		html.EscapeString(prefix), p.RenderBrandEmblemHTML(emblemTenant, 20))

	// Site menu -> Dashboard, Themes, Site Editor, Menus
	fmt.Fprintf(&b, `<li id="wp-admin-bar-site-name"><a class="ab-item" href="%s">%s <span>%s</span></a><div class="ab-sub-wrapper"><ul class="ab-submenu">`,
		html.EscapeString(prefix), wpMenuSVG("dashboard"), html.EscapeString(siteTitle))
	fmt.Fprintf(&b, `<li><a href="%s">Dashboard</a></li>`, html.EscapeString(prefix))
	if canTheme {
		fmt.Fprintf(&b, `<li><a href="%s/themes">Themes</a></li>`, html.EscapeString(prefix))
		fmt.Fprintf(&b, `<li><a href="%s/site-editor">Editor</a></li>`, html.EscapeString(prefix))
		fmt.Fprintf(&b, `<li><a href="%s/customize">Customize</a></li>`, html.EscapeString(prefix))
		fmt.Fprintf(&b, `<li><a href="%s/widgets">Widgets</a></li>`, html.EscapeString(prefix))
		fmt.Fprintf(&b, `<li><a href="%s/menus">Menus</a></li>`, html.EscapeString(prefix))
	}
	if p != nil && (opts.Principal == nil || p.PrincipalHasCapability(opts.Principal, "activate_plugins") || p.PrincipalHasCapability(opts.Principal, "manage_options")) {
		fmt.Fprintf(&b, `<li><a href="%s/plugins">Plugins</a></li>`, html.EscapeString(prefix))
	}
	b.WriteString(`</ul></div></li>`)

	// Edit Site shortcut (WordPress Block Theme FSE link)
	if canTheme {
		fmt.Fprintf(&b, `<li id="wp-admin-bar-site-editor" class="ab-hide-mobile"><a class="ab-item" href="%s/site-editor">%s <span>Edit Site</span></a></li>`,
			html.EscapeString(prefix), wpMenuSVG("appearance"))
	}

	// Pending Comments bubble
	if canCmts {
		bubble := fmt.Sprintf(`<span>%d</span>`, opts.PendingComments)
		if opts.PendingComments > 0 {
			bubble = fmt.Sprintf(`<span class="ab-pending-bubble">%d</span>`, opts.PendingComments)
		}
		fmt.Fprintf(&b, `<li id="wp-admin-bar-comments" class="ab-hide-mobile"><a class="ab-item" href="%s/comments" aria-label="%d comments awaiting moderation">%s %s</a></li>`,
			html.EscapeString(prefix), opts.PendingComments, wpMenuSVG("comments"), bubble)
	}

	// + New menu
	if canPosts || canPages || canMedia || canUsers {
		firstNew := prefix + "/cms/post/new"
		if !canPosts && canPages {
			firstNew = prefix + "/cms/page/new"
		}
		fmt.Fprintf(&b, `<li id="wp-admin-bar-new-content"><a class="ab-item" href="%s">%s <span class="ab-hide-mobile">New</span></a><div class="ab-sub-wrapper"><ul class="ab-submenu">`,
			html.EscapeString(firstNew), wpMenuSVG("plus"))
		if canPosts {
			fmt.Fprintf(&b, `<li><a href="%s/cms/post/new">Post</a></li>`, html.EscapeString(prefix))
		}
		if canMedia {
			fmt.Fprintf(&b, `<li><a href="%s/media?upload=1">Media</a></li>`, html.EscapeString(prefix))
		}
		if canPages {
			fmt.Fprintf(&b, `<li><a href="%s/cms/page/new">Page</a></li>`, html.EscapeString(prefix))
		}
		if canUsers {
			fmt.Fprintf(&b, `<li><a href="%s/users/new">User</a></li>`, html.EscapeString(prefix))
		}
		b.WriteString(`</ul></div></li>`)
	}

	// Contextual Edit Post / Edit Page link when viewing a singular entry
	if opts.EditContentType != "" && opts.EditContentID != "" {
		canEditCurrent := (opts.EditContentType == "page" && canPages) || (opts.EditContentType != "page" && canPosts)
		if canEditCurrent {
			lbl := strings.TrimSpace(opts.EditLabel)
			if lbl == "" {
				if opts.EditContentType == "page" {
					lbl = "Edit Page"
				} else {
					lbl = "Edit Post"
				}
			}
			editHref := fmt.Sprintf("%s/cms/%s/%s", prefix, url.PathEscape(opts.EditContentType), url.PathEscape(opts.EditContentID))
			fmt.Fprintf(&b, `<li id="wp-admin-bar-edit"><a class="ab-item" href="%s">%s <span>%s</span></a></li>`,
				html.EscapeString(editHref), wpMenuSVG("post"), html.EscapeString(lbl))
		}
	}
	b.WriteString(`</ul>`)

	// Right User Account Menu
	dispName := pr.Name
	if dispName == "" {
		dispName = pr.ID
	}
	b.WriteString(`<ul id="wp-admin-bar-top-secondary" class="ab-top-secondary">`)
	if p != nil {
		if maintItem := p.renderAdminBarMaintenanceItemHTML(nil, prefix, emblemTenant); maintItem != "" {
			b.WriteString(maintItem)
		}
	}
	fmt.Fprintf(&b, `<li id="wp-admin-bar-my-account"><a class="ab-item" href="%s/profile"><span class="ab-hide-mobile">Howdy, %s</span> %s</a><div class="ab-sub-wrapper"><ul class="ab-submenu">`,
		html.EscapeString(prefix), html.EscapeString(dispName), wpMenuSVG("users"))
	fmt.Fprintf(&b, `<li><a href="%s/profile">Edit Profile</a></li>`, html.EscapeString(prefix))
	if opts.LogoutURL != "" {
		if opts.LogoutCSRFToken != "" {
			csrfName := opts.LogoutCSRFName
			if csrfName == "" {
				csrfName = "_csrf"
			}
			fmt.Fprintf(&b, `<li><form method="post" action="%s"><input type="hidden" name="%s" value="%s"><button type="submit" class="ab-btn-link">Log Out</button></form></li>`,
				html.EscapeString(opts.LogoutURL), html.EscapeString(csrfName), html.EscapeString(opts.LogoutCSRFToken))
		} else {
			fmt.Fprintf(&b, `<li><a href="%s">Log Out</a></li>`, html.EscapeString(opts.LogoutURL))
		}
	}
	b.WriteString(`</ul></div></li></ul></div>`)
	return b.String()
}

// PublicTemplateRenderContext carries the resolved public CMS document metadata, slots, SEO head tags,
// logged-in #wpadminbar toolbar, and compiled AdminThemeSnapshot for an optional MVC Blade TemplateRenderer.
type PublicTemplateRenderContext struct {
	Status              int
	TemplateSlug        string // "home" | "index" | "single" | "page" | "archive" | "search" | "404"
	TenantID            string
	ThemeID             string
	IsDraft             bool
	SiteTitle           string
	Tagline             string
	PageTitle           string
	HTMLLang            string
	Tone                string
	ColorSchemeMeta     string
	ThemeStylesheetHref string
	ExtraHeadHTML       string
	AdminBarHTML        string
	PluginBannerHTML    string
	NavPrimaryHTML      string
	NavFooterHTML       string
	HeaderWidgetsHTML   string
	PrimarySidebarHTML  string
	FooterWidgetsHTML   string
	FooterCredit        string
	MainHTML            string
	Snapshot            *AdminThemeSnapshot
}

// PublicSiteOptions configures Panel.PublicSiteHandler.
type PublicSiteOptions struct {
	BasePath            string                                          // Optional mount prefix (e.g. "" for "/" or "/site" for "/site")
	SiteURL             string                                          // Canonical public URL for feeds/sitemaps/SEO (falls back to Panel Config.SiteURL)
	TenantID            string                                          // Optional fixed tenant scope
	LogoutURL           string                                          // Optional logout endpoint for the Front-End Admin Bar
	CSRFTokenFunc       func(r *http.Request) (fieldName, token string) // Optional unified CSRF token provider (e.g. MVC security.CSRFTokenFromContext)
	ThemeStylesheetHref string                                          // Optional explicit public stylesheet path (defaults to <BasePath>/assets/theme.css)
	TemplateRenderer    func(w http.ResponseWriter, r *http.Request, tc PublicTemplateRenderContext) (bool, error)
}

// PublicSiteHandler returns a zero-dependency, strict-CSP WordPress Block-Theme public site http.Handler
// honoring Reading/Discussion/General settings, posts, static pages, category/tag/author archives, search,
// password-protected posts, native threaded comments, feeds/sitemaps, and the logged-in #wpadminbar toolbar.
type publicCSRFFieldCtxKey struct{}

func publicCSRFHiddenHTMLFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if s, ok := r.Context().Value(publicCSRFFieldCtxKey{}).(string); ok {
		return s
	}
	return ""
}

func (p *Panel) PublicSiteHandler(opts PublicSiteOptions) http.Handler {
	basePath := "/" + strings.Trim(strings.TrimSpace(opts.BasePath), "/")
	if basePath == "/" {
		basePath = ""
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if opts.CSRFTokenFunc != nil {
			if fn, tok := opts.CSRFTokenFunc(r); fn != "" && tok != "" {
				hidden := fmt.Sprintf(`<input type="hidden" name="%s" value="%s">`, html.EscapeString(fn), html.EscapeString(tok))
				r = r.WithContext(context.WithValue(r.Context(), publicCSRFFieldCtxKey{}, hidden))
			}
		}
		if p.cfg.DisableCMS {
			http.NotFound(w, r)
			return
		}
		rel := r.URL.Path
		if basePath != "" {
			if rel != basePath && !strings.HasPrefix(rel, basePath+"/") {
				http.NotFound(w, r)
				return
			}
			rel = strings.TrimPrefix(rel, basePath)
		}
		if rel == "" {
			rel = "/"
		}

		defaultSiteURL := opts.SiteURL
		if defaultSiteURL == "" {
			defaultSiteURL = p.cfg.SiteURL
		}
		if defaultSiteURL == "" {
			defaultSiteURL = "http://127.0.0.1" + basePath
		}
		siteURL := defaultSiteURL

		tid := strings.TrimSpace(opts.TenantID)
		if tid == "" {
			msRes := p.ResolveMultisiteHTTPRequest(r, defaultSiteURL, rel)
			if msRes.RedirectURL != "" {
				http.Redirect(w, r, msRes.RedirectURL, msRes.RedirectStatus)
				return
			}
			if msRes.Matched {
				tid = msRes.EffectiveTenantID
				siteURL = msRes.SiteOrigin
				rel = msRes.RelPath
			}
		}
		pr, _ := p.resolvePrincipal(r)
		if pr != nil && p.enforceAccountActive(pr) != nil {
			pr = nil
		}
		if tid == "" && pr != nil && strings.TrimSpace(pr.TenantID) != "" {
			tid = strings.TrimSpace(pr.TenantID)
		}

		reqThemePreview := Slugify(r.URL.Query().Get("theme_preview"))
		if reqThemePreview == "" {
			reqThemePreview = Slugify(r.URL.Query().Get("theme"))
		}
		activeTheme := p.ActiveThemeForTenant(tid)
		targetPreviewTheme := activeTheme.ID
		if reqThemePreview != "" {
			targetPreviewTheme = reqThemePreview
		}
		canCustomize := (pr != nil && (p.PrincipalHasCapability(pr, "edit_theme_options") || p.PrincipalHasCapability(pr, "customize"))) ||
			p.VerifyCustomizerPreviewToken(tid, targetPreviewTheme, r.URL.Query().Get("pv_sig"))
		p.EvaluateScheduledCustomizerChangesets(r.Context(), tid)
		p.MaybeSpawnRequestCron(r.Context(), tid)
		csUUIDParam := strings.TrimSpace(r.URL.Query().Get("customize_changeset_uuid"))
		csSigParam := strings.TrimSpace(r.URL.Query().Get("cs_sig"))
		csPreview, hasCSPreview := p.ResolveAuthorizedChangesetPreview(tid, csUUIDParam, csSigParam, canCustomize)

		if reqThemePreview != "" && (canCustomize || rel == "/assets/theme.css") {
			for _, cand := range p.ListInstalledThemes(tid) {
				if cand.ID == reqThemePreview {
					activeTheme = cand
					break
				}
			}
		}

		// 1. External compiled theme.json + Customizer Additional CSS + Active Plugin CSS stylesheet (strict CSP style-src 'self')
		// Note: draft=1 is strictly gated behind canCustomize so unpublished drafts never leak to anonymous visitors!
		if rel == "/assets/theme.css" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			if hasCSPreview {
				p.ServeChangesetPreviewStylesheetHTTP(w, r, tid, activeTheme.ID, *csPreview)
				return
			}
			wantDraft := canCustomize && r.URL.Query().Get("draft") == "1"
			p.ServePublicThemeStylesheetHTTP(w, r, tid, activeTheme.ID, wantDraft)
			return
		}
		if strings.HasPrefix(rel, "/assets/fonts/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			p.ServeHostedFontAssetHTTP(w, r, tid, strings.TrimPrefix(rel, "/assets/fonts/"))
			return
		}
		if rel == "/assets/interactivity.js" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			p.serveEmbeddedAsset(w, r, "interactivity.js")
			return
		}
		// 1b. Inherited static theme package assets (/assets/_themes/<themeID>/<relPath>)
		if strings.HasPrefix(rel, "/assets/_themes/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			tail := strings.TrimPrefix(rel, "/assets/_themes/")
			if slash := strings.IndexByte(tail, '/'); slash > 0 {
				assetThemeID := Slugify(tail[:slash])
				assetRel := strings.TrimPrefix(tail[slash+1:], "/")
				if assetThemeID != "" && assetRel != "" && !strings.Contains(assetRel, "..") {
					aSnap := p.ResolveTenantThemeSnapshot(tid, assetThemeID, false)
					if rawAsset, ok := aSnap.ResolvedAssets[assetRel]; ok && len(rawAsset) > 0 {
						applyAdminSecurityHeaders(w, p.prefix, true)
						sum := sha256.Sum256(rawAsset)
						etag := `"sha256-` + hex.EncodeToString(sum[:])[:12] + `"`
						w.Header().Set("Content-Type", adminThemeAssetContentType(assetRel))
						w.Header().Set("ETag", etag)
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
						if adminETagMatches(r.Header.Get("If-None-Match"), etag) {
							w.WriteHeader(http.StatusNotModified)
							return
						}
						w.WriteHeader(http.StatusOK)
						if r.Method != http.MethodHead {
							_, _ = w.Write(rawAsset)
						}
						return
					}
				}
			}
			http.NotFound(w, r)
			return
		}

		// 2. Syndication Feeds & Sitemap
		// V24: Native WP REST API v2 (`/wp-json`, `/wp-json/wp/v2/*`, `/wp-json/oembed/1.0/embed`, `/?rest_route=...`) & XML-RPC Pingback (`/xmlrpc.php`)
		if p.serveWPRESTAndOEmbedFromPublicSite(w, r, siteURL, basePath, tid, rel) {
			return
		}
		if rel == "/xmlrpc.php" {
			p.ServeXMLRPCPingbackHTTP(w, r, siteURL, tid)
			return
		}
		if rel == "/wp-speculation-rules.json" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			rawRules, ok := p.BuildSpeculationRulesJSON(tid)
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/speculationrules+json; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=300")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(rawRules)
			}
			return
		}
		if rel == "/robots.txt" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			rd := p.GetReadingSettings(tid)
			if rd.DiscourageSearchEngines {
				_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
			} else {
				trimmedBase := strings.TrimRight(siteURL, "/")
				_, _ = fmt.Fprintf(w, "User-agent: *\nAllow: /\nSitemap: %s/wp-sitemap.xml\nSitemap: %s/sitemap.xml\n", trimmedBase, trimmedBase)
			}
			return
		}
		if p.ServeWPSitemapsHTTP(w, r, siteURL, tid, rel) {
			return
		}
		if (rel == "/feed.xml" || rel == "/atom.xml" || rel == "/feed.json" || rel == "/sitemap.xml") &&
			(r.Method == http.MethodGet || r.Method == http.MethodHead) {
			feedReq := r.Clone(r.Context())
			feedReq.URL.Path = rel
			p.PublicSyndicationHandler(siteURL, tid).ServeHTTP(w, feedReq)
			return
		}
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && p.serveScopedSyndicationHTTP(w, r, siteURL, tid, rel) {
			return
		}

		applyAdminSecurityHeaders(w, p.prefix, false)
		w.Header().Add("Link", fmt.Sprintf(`<%s/wp-json/>; rel="https://api.w.org/"`, strings.TrimRight(siteURL, "/")))
		isCustomizePreview := r.URL.Query().Get("customize_preview") == "1" && canCustomize
		if isCustomizePreview {
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.Header().Set("Content-Security-Policy",
				"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'self'; form-action 'self'")
		}
		// V10 edge cache: surrogate keys for surgical invalidation; personalised renders are never cached.
		RecordEdgeSurrogateKeys(w, "site", "theme:active", "menu:primary", "options:general", "options:reading")
		if rel == "/" || rel == "/search" || strings.HasPrefix(rel, "/page/") || strings.HasPrefix(rel, "/category/") ||
			strings.HasPrefix(rel, "/tag/") || strings.HasPrefix(rel, "/author/") || strings.HasPrefix(rel, "/blog") {
			RecordEdgeSurrogateKeys(w, "archive:home", "archive:post")
		}
		if pr != nil {
			w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
		}

		// Resolve Site Settings (General + Reading + Discussion)
		rdCfg := p.GetReadingSettings(tid)
		siteTitle, tagline := p.resolveSiteIdentity(tid)
		if maintCfg, blockPublic := p.ShouldServePublicMaintenance503(tid, pr); blockPublic && !isCustomizePreview {
			p.servePublicMaintenance503HTTP(w, r, tid, siteTitle, basePath, maintCfg)
			return
		}
		if blockedSite, gateCode, gateTitle, gateMsg := p.CheckPublicSubSiteLifecycleGate(tid); blockedSite && !isCustomizePreview && !p.IsNetworkSuperAdmin(pr) {
			writeHTML(w, gateCode, fmt.Sprintf(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>%s</title></head><body><main><h1>%s</h1><p>%s</p></main></body></html>`,
				html.EscapeString(gateTitle), html.EscapeString(gateTitle), html.EscapeString(gateMsg)))
			return
		}
		postsPerPage := rdCfg.PostsPerPage
		showOnFront := rdCfg.ShowOnFront
		pageOnFront := rdCfg.PageOnFront
		pageForPosts := rdCfg.PageForPosts
		discourageSearch := rdCfg.DiscourageSearchEngines

		includeDraft := isCustomizePreview && r.URL.Query().Get("draft") == "1"
		snap := p.ResolveTenantThemeSnapshot(tid, activeTheme.ID, includeDraft)
		styles := snap.ResolvedStyles
		if hasCSPreview {
			w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
			styles = OverlayStylesWithChangesetUUID(styles, *csPreview)
			if csPreview.SiteTitle != "" {
				siteTitle = csPreview.SiteTitle
			}
			if csPreview.Tagline != "" {
				tagline = csPreview.Tagline
			}
			if csPreview.ShowOnFront != "" {
				showOnFront = csPreview.ShowOnFront
			}
			if csPreview.PageOnFront != "" {
				pageOnFront = csPreview.PageOnFront
			}
			if csPreview.PageForPosts != "" {
				pageForPosts = csPreview.PageForPosts
			}
		}
		primaryMenu, _ := p.ResolveMenuForLocation(tid, "primary")
		if len(primaryMenu.Items) == 0 {
			primaryMenu, _ = p.GetMenu(tid, "primary_header")
		}
		footerMenu, _ := p.ResolveMenuForLocation(tid, "footer")
		pendingCmts := p.countPendingCommentsForTenant(tid)

		pathHref := func(sub string) string {
			if sub == "" || sub == "/" {
				if basePath == "" {
					return "/"
				}
				return basePath + "/"
			}
			if !strings.HasPrefix(sub, "/") {
				sub = "/" + sub
			}
			return basePath + sub
		}

		renderDoc := func(status int, pageTitle, extraHead, editType, editID, mainHTML string) {
			var adminBar string
			if pr != nil {
				uPrefs := p.GetScreenPreferences(pr)
				if uPrefs.ShowToolbarOnSite == nil || *uPrefs.ShowToolbarOnSite {
					var logoutCSRF, logoutCSRFName string
					if opts.LogoutURL != "" {
						if opts.CSRFTokenFunc != nil {
							logoutCSRFName, logoutCSRF = opts.CSRFTokenFunc(r)
						} else {
							logoutCSRF = p.csrf.Issue(pr)
						}
					}
					adminBar = RenderFrontendAdminBarHTML(p, FrontendAdminBarOptions{
						SiteTitle:       siteTitle,
						AdminPrefix:     p.prefix,
						Principal:       pr,
						EditContentType: editType,
						EditContentID:   editID,
						PendingComments: pendingCmts,
						LogoutURL:       opts.LogoutURL,
						LogoutCSRFToken: logoutCSRF,
						LogoutCSRFName:  logoutCSRFName,
					})
				}
			}
			themeCSSHref := strings.TrimSpace(opts.ThemeStylesheetHref)
			if themeCSSHref == "" {
				themeCSSHref = pathHref("/assets/theme.css")
			}
			sep := "?"
			if strings.Contains(themeCSSHref, "?") {
				sep = "&"
			}
			if activeTheme.ID != "" {
				themeCSSHref += sep + "theme=" + url.QueryEscape(activeTheme.ID)
				sep = "&"
			}
			if includeDraft {
				themeCSSHref += sep + "draft=1"
				sep = "&"
				if pvSig := strings.TrimSpace(r.URL.Query().Get("pv_sig")); pvSig != "" {
					themeCSSHref += sep + "pv_sig=" + url.QueryEscape(pvSig)
					sep = "&"
				}
			}
			if hasCSPreview {
				themeCSSHref += sep + "customize_changeset_uuid=" + url.QueryEscape(csPreview.UUID)
				sep = "&"
				if csSigParam != "" {
					themeCSSHref += sep + "cs_sig=" + url.QueryEscape(csSigParam)
					sep = "&"
				}
			}
			if snap.VersionHash != "" {
				themeCSSHref += sep + "ver=" + url.QueryEscape(snap.VersionHash)
			}
			tone := activeTheme.PaletteTone
			if qScheme := strings.TrimSpace(r.URL.Query().Get("color_scheme")); qScheme == "light" || qScheme == "dark" {
				tone = qScheme
			}
			if tone == "" {
				tone = "light"
			}
			colorSchemeMeta := firstNonEmptyToken(styles.ColorSchemeMode, "light dark")
			if tone == "dark" {
				colorSchemeMeta = "dark"
			} else if r.URL.Query().Get("color_scheme") == "light" {
				colorSchemeMeta = "light"
			}
			genSettings := p.GetGeneralSettings(tid)
			htmlLang := SiteHTMLLangTag(genSettings.SiteLanguage)
			siteIconHref := p.ResolveSiteIconURL(r.Context(), tid)

			var headExtras strings.Builder
			fmt.Fprintf(&headExtras, `<meta name="description" content="%s">`, html.EscapeString(tagline))
			if discourageSearch {
				headExtras.WriteString(`<meta name="robots" content="noindex, nofollow">`)
			}
			if siteIconHref != "" {
				fmt.Fprintf(&headExtras, `<link rel="icon" href="%s">`, html.EscapeString(siteIconHref))
				fmt.Fprintf(&headExtras, `<link rel="apple-touch-icon" href="%s">`, html.EscapeString(siteIconHref))
			}
			fmt.Fprintf(&headExtras, `<link rel="https://api.w.org/" href="%s">`, html.EscapeString(pathHref("/wp-json/")))
			fmt.Fprintf(&headExtras, `<link rel="alternate" type="application/rss+xml" title="%s RSS" href="%s">`, html.EscapeString(siteTitle), html.EscapeString(pathHref("/feed.xml")))
			fmt.Fprintf(&headExtras, `<link rel="alternate" type="application/feed+json" title="%s JSON Feed" href="%s">`, html.EscapeString(siteTitle), html.EscapeString(pathHref("/feed.json")))
			if extraHead != "" {
				headExtras.WriteString(extraHead)
			}
			if pluginHead := p.renderActivePluginsPublicHeadHTML(tid, siteTitle, r.URL.Path); pluginHead != "" {
				headExtras.WriteString(pluginHead)
			}
			if specHead, injectedSpec := p.RenderPublicSpeculationHeadHTML(tid, pr, isCustomizePreview); specHead != "" {
				headExtras.WriteString(specHead)
				if injectedSpec {
					w.Header().Set("Speculation-Rules", fmt.Sprintf("%q", pathHref("/wp-speculation-rules.json")))
					w.Header().Set("Content-Security-Policy", edgeAllowInlineSpeculationRules(w.Header().Get("Content-Security-Policy")))
				}
			}

			var navBuf strings.Builder
			if wpNav, hasWPNav := p.ResolveWPNavigationForLocation(tid, "primary"); hasWPNav {
				hookedItems := p.ApplyBlockHooksToNavigationItems(tid, wpNav.Slug, wpNav.Items)
				navBuf.WriteString(RenderWPNavigationInnerHTML("wp-primary-nav-list", hookedItems, r.URL.Path, wpNav.OverlayMenu))
			} else if len(primaryMenu.Items) == 0 {
				var autoItems []MenuItem
				autoItems = append(autoItems, MenuItem{ID: "home", Label: "Home", URL: pathHref("/")})
				for _, pg := range p.listVisiblePublishedContent(tid, "page", pr) {
					autoItems = append(autoItems, MenuItem{ID: pg.ID, Label: pg.Title, URL: pathHref("/pages/" + pg.Slug)})
				}
				hookedItems := p.ApplyBlockHooksToNavigationItems(tid, "primary", autoItems)
				navBuf.WriteString(RenderWPNavigationInnerHTML("wp-primary-nav-list", hookedItems, r.URL.Path, "mobile"))
			} else {
				hookedItems := p.ApplyBlockHooksToNavigationItems(tid, "primary", primaryMenu.Items)
				navBuf.WriteString(RenderWPNavigationInnerHTML("wp-primary-nav-list", hookedItems, r.URL.Path, "mobile"))
			}

			hdrMediaHTML, bgMediaHTML := p.RenderPublicCustomizerMediaBannerHTML(r.Context(), tid, activeTheme.ID, includeDraft, pathHref)
			hdrWidgets := hdrMediaHTML + p.RenderPublicWidgetAreaHTML(tid, "header-banner", pathHref)
			filteredMain := p.ApplyBlockHooksToHTML(tid, "core/post-content", "core/post-content", p.applyActivePluginsPublicBodyFilter(tid, mainHTML))
			// V40: server-side Interactivity API directives + hydration payload (no-op without directives/state).
			filteredMain = p.RenderInteractivityHTML(filteredMain)
			primarySidebar := p.RenderPublicWidgetAreaHTML(tid, "primary-sidebar", pathHref)
			f1 := p.RenderPublicWidgetAreaHTML(tid, "footer-1", pathHref)
			f2 := p.RenderPublicWidgetAreaHTML(tid, "footer-2", pathHref)
			f3 := p.RenderPublicWidgetAreaHTML(tid, "footer-3", pathHref)
			var ftrWidgets string
			if f1 != "" || f2 != "" || f3 != "" {
				ftrWidgets = `<div class="wp-block-footer-widgets">` + f1 + f2 + f3 + `</div>`
			}
			var ftrNav string
			if wpFooterNav, hasWPFtr := p.ResolveWPNavigationForLocation(tid, "footer"); hasWPFtr {
				ftrNav = `<nav class="wp-block-footer-navigation" aria-label="Footer">` + renderPublicMenuListHTML(wpFooterNav.Items, r.URL.Path) + `</nav>`
			} else if len(footerMenu.Items) > 0 {
				ftrNav = `<nav class="wp-block-footer-navigation" aria-label="Footer">` + renderPublicMenuListHTML(footerMenu.Items, r.URL.Path) + `</nav>`
			}
			credit := styles.FooterCreditText
			if credit == "" {
				credit = "Powered by RawGo Publishing."
			}
			banner := p.renderActivePluginsPublicBannerHTML(tid)

			tplSlug := "archive"
			switch {
			case status == http.StatusNotFound:
				tplSlug = "404"
			case editType == "media":
				tplSlug = "attachment"
			case editType == "page":
				tplSlug = "page"
			case editType != "":
				tplSlug = "single"
			case rel == "/search" || r.URL.Query().Get("s") != "" || r.URL.Query().Get("q") != "":
				tplSlug = "search"
			case rel == "/":
				tplSlug = "home"
			}

			// Optional MVC Unified Blade Template Renderer (renders CMS routes through layouts.theme!)
			if opts.TemplateRenderer != nil {
				handled, renderErr := opts.TemplateRenderer(w, r, PublicTemplateRenderContext{
					Status:              status,
					TemplateSlug:        tplSlug,
					TenantID:            tid,
					ThemeID:             activeTheme.ID,
					IsDraft:             includeDraft,
					SiteTitle:           siteTitle,
					Tagline:             tagline,
					PageTitle:           pageTitle,
					HTMLLang:            htmlLang,
					Tone:                tone,
					ColorSchemeMeta:     colorSchemeMeta,
					ThemeStylesheetHref: themeCSSHref,
					ExtraHeadHTML:       headExtras.String(),
					AdminBarHTML:        adminBar,
					PluginBannerHTML:    banner,
					NavPrimaryHTML:      navBuf.String(),
					NavFooterHTML:       ftrNav,
					HeaderWidgetsHTML:   hdrWidgets,
					PrimarySidebarHTML:  primarySidebar,
					FooterWidgetsHTML:   ftrWidgets,
					FooterCredit:        credit,
					MainHTML:            filteredMain,
					Snapshot:            snap,
				})
				if renderErr == nil && handled {
					return
				}
			}

			var doc strings.Builder
			fmt.Fprintf(&doc, `<!DOCTYPE html><html lang="%s" data-rg-theme="%s" data-raw-theme="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">`,
				html.EscapeString(htmlLang), html.EscapeString(tone), html.EscapeString(tone))
			fmt.Fprintf(&doc, `<meta name="color-scheme" content="%s">`, html.EscapeString(colorSchemeMeta))
			if pageTitle == "" || pageTitle == siteTitle {
				fmt.Fprintf(&doc, `<title>%s</title>`, html.EscapeString(siteTitle))
			} else {
				fmt.Fprintf(&doc, `<title>%s &#8212; %s</title>`, html.EscapeString(pageTitle), html.EscapeString(siteTitle))
			}
			fmt.Fprintf(&doc, `<link id="rg-theme-stylesheet" rel="stylesheet" data-raw-theme-css="1" href="%s">`, html.EscapeString(themeCSSHref))
			doc.WriteString(headExtras.String())
			doc.WriteString(`</head><body class="wp-block-theme-body">`)
			doc.WriteString(bgMediaHTML)
			doc.WriteString(`<a class="skip-link screen-reader-text" href="#wp--skip-link--target">Skip to content</a>`)
			doc.WriteString(adminBar)
			if banner != "" {
				doc.WriteString(banner)
			}
			doc.WriteString(`<div class="wp-site-blocks">`)

			var hdrHTML string
			if customHdr := ExecuteThemeTemplateSlots(snap.ResolvedParts["header.html"], map[string]string{
				"site_title":   html.EscapeString(siteTitle),
				"site_tagline": html.EscapeString(tagline),
				"home_url":     html.EscapeString(pathHref("/")),
				"nav_primary":  navBuf.String(),
			}); customHdr != "" {
				hdrHTML = customHdr
			} else {
				var hb strings.Builder
				hb.WriteString(`<header class="wp-block-template-header"><div class="wp-block-header-inner"><div>`)
				fmt.Fprintf(&hb, `<p class="wp-block-site-title"><a href="%s">%s</a></p>`, html.EscapeString(pathHref("/")), html.EscapeString(siteTitle))
				if styles.HeaderTaglineVisible && tagline != "" {
					fmt.Fprintf(&hb, `<p class="wp-block-site-tagline">%s</p>`, html.EscapeString(tagline))
				}
				hb.WriteString(`</div><nav class="wp-block-navigation" data-wp-interactive="core/navigation" aria-label="Primary">`)
				hb.WriteString(navBuf.String())
				hb.WriteString(`</nav></div></header>`)
				hdrHTML = hb.String()
			}
			doc.WriteString(p.ApplyBlockHooksToHTML(tid, "template_part:header", "template_part:header", hdrHTML))

			if hdrWidgets != "" {
				doc.WriteString(hdrWidgets)
			}

			// Allow per-page / per-post custom layout_template (including plugin-registered templates!) to resolve
			effectiveTplSlug := tplSlug
			if editType != "" && editID != "" {
				if ci, _, cErr := p.GetContent(tid, editType, editID); cErr == nil && ci.Fields != nil {
					if lt := Slugify(strOrEmpty(ci.Fields["layout_template"])); lt != "" {
						effectiveTplSlug = lt
					}
				}
			}

			// Execute FSE / Theme / Plugin template wrapper if customized or registered
			var rawTpl string
			if cand := snap.ResolvedTemplates[effectiveTplSlug+".html"]; cand != "" {
				rawTpl = cand
			} else if cand := snap.ResolvedTemplates[tplSlug+".html"]; cand != "" {
				rawTpl = cand
			} else if tplSlug == "home" && snap.ResolvedTemplates["index.html"] != "" {
				rawTpl = snap.ResolvedTemplates["index.html"]
			}
			hookedMain := p.ApplyBlockHooksToHTML(tid, "template:"+effectiveTplSlug, "template:"+effectiveTplSlug, filteredMain)
			customBody := ""
			if rawTpl != "" && (strings.Contains(rawTpl, "{{content}}") || strings.Contains(rawTpl, "{{ content }}") || strings.Contains(rawTpl, "{{ $content }}") || strings.Contains(rawTpl, "{!! $content !!}")) {
				customBody = ExecuteThemeTemplateSlots(rawTpl, map[string]string{
					"site_title":      html.EscapeString(siteTitle),
					"site_tagline":    html.EscapeString(tagline),
					"page_title":      html.EscapeString(pageTitle),
					"home_url":        html.EscapeString(pathHref("/")),
					"content":         hookedMain,
					"sidebar_primary": primarySidebar,
					"header_widgets":  hdrWidgets,
					"footer_widgets":  ftrWidgets,
					"nav_primary":     navBuf.String(),
					"nav_footer":      ftrNav,
					"footer_credit":   html.EscapeString(credit),
				})
			}

			if customBody != "" {
				doc.WriteString(customBody)
			} else if primarySidebar != "" {
				doc.WriteString(`<div class="rg-public-content-grid"><main id="wp--skip-link--target" class="wp-block-main">`)
				doc.WriteString(hookedMain)
				doc.WriteString(`</main><aside class="rg-public-primary-sidebar" aria-label="Primary Sidebar">`)
				doc.WriteString(primarySidebar)
				doc.WriteString(`</aside></div>`)
			} else {
				doc.WriteString(`<main id="wp--skip-link--target" class="wp-block-main">`)
				doc.WriteString(hookedMain)
				doc.WriteString(`</main>`)
			}

			var ftrHTML string
			if customFtr := ExecuteThemeTemplateSlots(snap.ResolvedParts["footer.html"], map[string]string{
				"footer_widgets": ftrWidgets,
				"nav_footer":     ftrNav,
				"footer_credit":  html.EscapeString(credit),
			}); customFtr != "" {
				ftrHTML = customFtr
			} else {
				var fb strings.Builder
				fb.WriteString(`<footer class="wp-block-template-footer">`)
				fb.WriteString(ftrWidgets)
				fb.WriteString(ftrNav)
				fb.WriteString(`<div class="wp-block-footer-inner">`)
				fmt.Fprintf(&fb, `<span>%s</span>`, html.EscapeString(credit))
				privLink := ""
				if priv := p.GetPrivacySettings(tid); priv.PrivacyPage != nil && priv.PrivacyPage.Status == StatusPublished {
					privLink = fmt.Sprintf(`<a class="privacy-policy-link" rel="privacy-policy" href="%s">%s</a> &middot; `, html.EscapeString(pathHref("/pages/"+priv.PrivacyPage.Slug)), html.EscapeString(priv.PrivacyPage.Title))
				}
				fmt.Fprintf(&fb, `<span>%s<a href="%s">RSS</a> &middot; <a href="%s">Sitemap</a> &middot; <a href="%s">Admin</a></span>`,
					privLink, html.EscapeString(pathHref("/feed.xml")), html.EscapeString(pathHref("/sitemap.xml")), html.EscapeString(p.prefix))
				fb.WriteString(`</div></footer>`)
				ftrHTML = fb.String()
			}
			doc.WriteString(p.ApplyBlockHooksToHTML(tid, "template_part:footer", "template_part:footer", ftrHTML))
			if strings.Contains(filteredMain, "wp-lightbox-container") {
				doc.WriteString(RenderPublicLightboxDialogHTML())
			}
			fmt.Fprintf(&doc, `</div><script type="module" src="%s"></script></body></html>`, html.EscapeString(pathHref("/assets/interactivity.js")))
			writeHTML(w, status, doc.String())
		}

		// V32: Full-Site Redirects & `410 Gone` Tombstones
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if rCode, rLoc, rMatched := p.MatchPublicRedirect(tid, basePath, rel, r.URL.RawQuery); rMatched {
				if rCode == http.StatusGone {
					renderDoc(http.StatusGone, "410 Gone", "", "", "", `<div class="wp-block-constrained"><h1 class="wp-entry-title">410 Gone</h1><p class="wp-entry-excerpt">This resource has been permanently removed.</p></div>`)
					return
				}
				http.Redirect(w, r, rLoc, rCode)
				return
			}
		}

		// Search query shortcut on /?s=... or /search
		searchQ := strings.TrimSpace(r.URL.Query().Get("s"))
		if searchQ == "" && rel == "/search" {
			searchQ = strings.TrimSpace(r.URL.Query().Get("q"))
		}
		if (rel == "/search" || (rel == "/" && searchQ != "")) && r.Method == http.MethodGet {
			matches := p.searchPublishedSiteContent(tid, searchQ, pr)
			searchPage := parsePageInt(firstNonEmpty(r.URL.Query().Get("paged"), r.URL.Query().Get("page")), 1)
			body := p.renderPublicSearchResultsHTML(pathHref, searchQ, matches, searchPage, postsPerPage)
			renderDoc(http.StatusOK, "Search: "+searchQ, "", "", "", body)
			return
		}

		// Native WordPress wp-comments-post.php endpoint
		if (rel == "/wp-comments-post.php" || rel == "/comments-post") && r.Method == http.MethodPost {
			p.servePublicCommentPostSubmissionHTTP(w, r, tid, pr, "", pathHref)
			return
		}

		// Plain permalink shortcut /?p={id}, /?attachment_id={id}, or date archive query /?m=YYYY-MM
		if rel == "/" && r.URL.Query().Get("attachment_id") != "" && r.Method == http.MethodGet {
			attID := strings.TrimSpace(r.URL.Query().Get("attachment_id"))
			if att, ok := p.ResolvePublicAttachment(r.Context(), tid, attID); ok {
				renderDoc(http.StatusOK, firstNonEmpty(att.Title, att.Filename), "", "media", att.ID, p.renderPublicAttachmentPageHTML(tid, att, pathHref))
				return
			}
			http.NotFound(w, r)
			return
		}
		if rel == "/" && r.URL.Query().Get("p") != "" && r.Method == http.MethodGet {
			targetID := strings.TrimSpace(r.URL.Query().Get("p"))
			if item, ok := p.lookupVisiblePublishedByID(tid, targetID, pr); ok {
				p.servePublicSingleContent(w, r, tid, siteURL, siteTitle, pr, item, pathHref, renderDoc)
				return
			}
		}
		if rel == "/" && r.URL.Query().Get("m") != "" && r.Method == http.MethodGet {
			mParam := strings.ReplaceAll(strings.TrimSpace(r.URL.Query().Get("m")), "-", "")
			if len(mParam) >= 4 {
				yr, yErr := strconv.Atoi(mParam[:4])
				mo := 0
				if len(mParam) >= 6 {
					mo, _ = strconv.Atoi(mParam[4:6])
				}
				if yErr == nil && yr >= 1970 && yr <= 2100 {
					filtered := FilterPublishedPostsByYearMonth(p.listVisiblePublishedContent(tid, "post", pr), yr, mo)
					archTitle := fmt.Sprintf("Year: %d", yr)
					if mo >= 1 && mo <= 12 {
						archTitle = fmt.Sprintf("Month: %s %d", time.Month(mo).String(), yr)
					}
					body := p.renderPublicPostArchiveHTML(pathHref, archTitle, fmt.Sprintf("%d entry(s)", len(filtered)), "", filtered, parsePageInt(r.URL.Query().Get("page"), 1), postsPerPage)
					renderDoc(http.StatusOK, archTitle, "", "", "", body)
					return
				}
			}
		}

		segs := splitCleanSegments(rel)

		// Front Page / Blog Index
		if len(segs) == 0 && r.Method == http.MethodGet {
			if showOnFront == "page" && pageOnFront != "" {
				if frontPage, ok := p.lookupVisiblePublishedPage(tid, pageOnFront, pr); ok {
					p.servePublicSingleContent(w, r, tid, siteURL, siteTitle, pr, frontPage, pathHref, renderDoc)
					return
				}
			}
			allPosts := p.listVisiblePublishedContent(tid, "post", pr)
			pageNum := parsePageInt(r.URL.Query().Get("page"), 1)
			body := p.renderPublicPostArchiveHTML(pathHref, siteTitle, tagline, "", allPosts, pageNum, postsPerPage)
			renderDoc(http.StatusOK, siteTitle, "", "", "", body)
			return
		}

		// POST /posts/{slug}/unlock (password-protected content)
		if len(segs) == 3 && segs[0] == "posts" && segs[2] == "unlock" && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 8192)
			_ = r.ParseForm()
			if item, ok := p.lookupVisiblePublishedBySlug(tid, "post", segs[1], pr); ok && item.Visibility == "password" {
				if VerifyAdminPassword(item.PasswordHash, r.FormValue("post_password")) {
					http.SetCookie(w, &http.Cookie{
						Name:     "rg_post_pw_" + Slugify(item.ID),
						Value:    p.signPostPasswordUnlock(item.ID, item.PasswordHash),
						Path:     "/",
						HttpOnly: true,
						SameSite: http.SameSiteLaxMode,
					})
					http.Redirect(w, r, pathHref("/posts/"+item.Slug), http.StatusSeeOther)
					return
				}
				http.Redirect(w, r, pathHref("/posts/"+item.Slug)+"?pw_err=1", http.StatusSeeOther)
				return
			}
		}

		// POST /posts/{slug}/comments (native threaded comment submission)
		if len(segs) == 3 && segs[0] == "posts" && segs[2] == "comments" && r.Method == http.MethodPost {
			p.servePublicCommentPostSubmissionHTTP(w, r, tid, pr, segs[1], pathHref)
			return
		}

		// POST /posts/{slug}/trackback (V24 native WordPress Trackback receiver)
		if len(segs) == 3 && segs[0] == "posts" && segs[2] == "trackback" {
			p.ServePostTrackbackHTTP(w, r, tid, segs[1])
			return
		}

		// Self-Hosted Public oEmbed Card (`GET /embed/{slug}`, `GET /posts/{slug}/embed`, `GET /pages/{slug}/embed`)
		embedCSSHref := firstNonEmpty(strings.TrimSpace(opts.ThemeStylesheetHref), pathHref("/assets/theme.css"))
		if activeTheme.ID != "" {
			if strings.Contains(embedCSSHref, "?") {
				embedCSSHref += "&theme=" + url.QueryEscape(activeTheme.ID)
			} else {
				embedCSSHref += "?theme=" + url.QueryEscape(activeTheme.ID)
			}
		}
		if len(segs) == 2 && segs[0] == "embed" && r.Method == http.MethodGet {
			if item, ok := p.lookupVisiblePublishedBySlug(tid, "post", segs[1], nil); ok && item.Visibility != "password" {
				p.servePublicEmbedCardHTTP(w, r, tid, siteURL, siteTitle, activeTheme.ID, embedCSSHref, item)
				return
			}
			if item, ok := p.lookupVisiblePublishedBySlug(tid, "page", segs[1], nil); ok && item.Visibility != "password" {
				p.servePublicEmbedCardHTTP(w, r, tid, siteURL, siteTitle, activeTheme.ID, embedCSSHref, item)
				return
			}
		}
		if len(segs) == 3 && (segs[0] == "posts" || segs[0] == "pages") && segs[2] == "embed" && r.Method == http.MethodGet {
			cType := "post"
			if segs[0] == "pages" {
				cType = "page"
			}
			if item, ok := p.lookupVisiblePublishedBySlug(tid, cType, segs[1], nil); ok && item.Visibility != "password" {
				p.servePublicEmbedCardHTTP(w, r, tid, siteURL, siteTitle, activeTheme.ID, embedCSSHref, item)
				return
			}
		}

		// Single Post: GET /posts/{slug}
		if len(segs) == 2 && segs[0] == "posts" && r.Method == http.MethodGet {
			if item, ok := p.lookupVisiblePublishedBySlug(tid, "post", segs[1], pr); ok {
				p.servePublicSingleContent(w, r, tid, siteURL, siteTitle, pr, item, pathHref, renderDoc)
				return
			}
		}

		// Static Page: GET /pages/{slug} (or Posts Page blog index when configured in Settings -> Reading)
		if len(segs) == 2 && segs[0] == "pages" && r.Method == http.MethodGet {
			if showOnFront == "page" && pageForPosts != "" {
				if postsPage, ok := p.lookupVisiblePublishedPage(tid, pageForPosts, pr); ok && Slugify(postsPage.Slug) == Slugify(segs[1]) {
					RecordEdgeSurrogateKeys(w, "archive:home", "archive:post")
					allPosts := p.listVisiblePublishedContent(tid, "post", pr)
					pageNum := parsePageInt(r.URL.Query().Get("page"), 1)
					body := p.renderPublicPostArchiveHTML(pathHref, postsPage.Title, tagline, "", allPosts, pageNum, postsPerPage)
					renderDoc(http.StatusOK, postsPage.Title, "", "page", postsPage.ID, body)
					return
				}
			}
			if item, ok := p.lookupVisiblePublishedBySlug(tid, "page", segs[1], pr); ok {
				p.servePublicSingleContent(w, r, tid, siteURL, siteTitle, pr, item, pathHref, renderDoc)
				return
			}
		}

		// Public Front-End Submission Forms: GET/POST /forms/{slug}
		if len(segs) == 2 && segs[0] == "forms" && (r.Method == http.MethodGet || r.Method == http.MethodPost) {
			p.servePublicFormSubmissionRoute(w, r, tid, segs[1])
			return
		}

		// V12 Booking, Appointments, Calendars & Events OS Public Routes (/@handle, /events, /routing, /polls, /portal, /provider, /cal, /caldav)
		if p.serveV12PublicSiteRoutes(w, r, tid, siteURL, siteTitle, pr, rel, segs, pathHref, renderDoc) {
			return
		}

		// Category / Tag / Custom Taxonomy Archive: GET /{taxonomy_rewrite}/{term_slug} (honoring Settings -> Permalinks CategoryBase & TagBase!)
		if len(segs) == 2 && r.Method == http.MethodGet {
			permCfg := p.GetPermalinkSettings(tid)
			catBase := firstNonEmpty(Slugify(permCfg.CategoryBase), "category")
			tagBase := firstNonEmpty(Slugify(permCfg.TagBase), "tag")
			var matchedTx *TaxonomySpec
			for _, tx := range p.Taxonomies() {
				if !boolPtrOrTrue(tx.Public) {
					continue
				}
				matchesBase := segs[0] == tx.Slug || (tx.RewriteSlug != "" && segs[0] == tx.RewriteSlug)
				if tx.Slug == "category" && segs[0] == catBase {
					matchesBase = true
				}
				if tx.Slug == "tag" && segs[0] == tagBase {
					matchesBase = true
				}
				if matchesBase {
					cp := tx
					matchedTx = &cp
					break
				}
			}
			if matchedTx != nil {
				termSlug := Slugify(segs[1])
				var matchedTerm *Term
				for _, tm := range p.ListTerms(tid, matchedTx.Slug) {
					if Slugify(tm.Slug) == termSlug {
						cp := tm
						matchedTerm = &cp
						break
					}
				}
				if matchedTerm != nil {
					RecordEdgeSurrogateKeys(w, "term:"+matchedTerm.ID, "taxonomy:"+matchedTx.Slug)
					labelPrefix := singularName(matchedTx.SingularTitle, matchedTx.Title) + ": "
					p.serveFacetedPublicArchive(w, r, tid, pr, nil, matchedTx, matchedTerm, "/"+segs[0]+"/"+segs[1], labelPrefix+matchedTerm.Name, matchedTerm.Description, postsPerPage, pathHref, renderDoc)
					return
				}
			}
		}

		// Custom Post Type Archive: GET /{archive_slug}
		if len(segs) == 1 && r.Method == http.MethodGet {
			for _, ct := range p.ContentTypes() {
				if ct.Slug == "post" || ct.Slug == "page" || !boolPtrOrTrue(ct.Public) || !ct.HasArchive {
					continue
				}
				arch := ct.ArchiveSlug
				if arch == "" {
					arch = ct.RewriteSlug
				}
				if arch != "" && segs[0] == arch {
					RecordEdgeSurrogateKeys(w, "archive:"+ct.Slug, "type:"+ct.Slug)
					ctCopy := ct
					p.serveFacetedPublicArchive(w, r, tid, pr, &ctCopy, nil, nil, "/"+arch, ct.Title, ct.Description, postsPerPage, pathHref, renderDoc)
					return
				}
			}
		}

		// Custom Post Type Single Entry: GET /{rewrite_slug}/{slug}
		if len(segs) == 2 && r.Method == http.MethodGet && segs[0] != "posts" && segs[0] != "pages" && segs[0] != "author" {
			for _, ct := range p.ContentTypes() {
				if ct.Slug == "post" || ct.Slug == "page" || !boolPtrOrTrue(ct.Public) {
					continue
				}
				if segs[0] == ct.RewriteSlug || segs[0] == ct.Slug {
					if item, ok := p.lookupVisiblePublishedBySlug(tid, ct.Slug, segs[1], pr); ok {
						p.servePublicSingleContent(w, r, tid, siteURL, siteTitle, pr, item, pathHref, renderDoc)
						return
					}
				}
			}
		}

		// Date Archives: GET /{YYYY} and GET /{YYYY}/{MM}
		if (len(segs) == 1 || len(segs) == 2) && len(segs[0]) == 4 && r.Method == http.MethodGet {
			if yr, yErr := strconv.Atoi(segs[0]); yErr == nil && yr >= 1970 && yr <= 2100 {
				if len(segs) == 1 {
					RecordEdgeSurrogateKeys(w, fmt.Sprintf("archive:date:%d", yr))
					filtered := FilterPublishedPostsByYearMonth(p.listVisiblePublishedContent(tid, "post", pr), yr, 0)
					archTitle := fmt.Sprintf("Year: %d", yr)
					body := p.renderPublicPostArchiveHTML(pathHref, archTitle, fmt.Sprintf("%d published post(s) in %d", len(filtered), yr), "", filtered, parsePageInt(r.URL.Query().Get("page"), 1), postsPerPage)
					renderDoc(http.StatusOK, archTitle, "", "", "", body)
					return
				}
				if mo, mErr := strconv.Atoi(segs[1]); mErr == nil && mo >= 1 && mo <= 12 {
					RecordEdgeSurrogateKeys(w, fmt.Sprintf("archive:date:%04d-%02d", yr, mo))
					filtered := FilterPublishedPostsByYearMonth(p.listVisiblePublishedContent(tid, "post", pr), yr, mo)
					archTitle := fmt.Sprintf("Month: %s %d", time.Month(mo).String(), yr)
					body := p.renderPublicPostArchiveHTML(pathHref, archTitle, fmt.Sprintf("%d published post(s)", len(filtered)), "", filtered, parsePageInt(r.URL.Query().Get("page"), 1), postsPerPage)
					renderDoc(http.StatusOK, archTitle, "", "", "", body)
					return
				}
			}
		}

		// Author Archive: GET /author/{id}
		if len(segs) == 2 && segs[0] == "author" && r.Method == http.MethodGet {
			authorID := segs[1]
			var authorPtr *UserAccount
			authorLabel := authorID
			if resolvedAcct, ok := p.ResolveAuthorArchiveUser(tid, authorID); ok {
				cp := resolvedAcct
				authorPtr = &cp
				authorLabel = firstNonEmptyToken(cp.DisplayName, cp.Username)
				RecordEdgeSurrogateKeys(w, "user:"+cp.ID, "user:"+cp.Username)
			} else {
				RecordEdgeSurrogateKeys(w, "user:"+authorID)
			}
			var filtered []ContentItem
			for _, it := range p.listVisiblePublishedContent(tid, "post", pr) {
				matchesAuthor := it.AuthorID == authorID || Slugify(it.AuthorID) == Slugify(authorID)
				if !matchesAuthor && authorPtr != nil {
					matchesAuthor = it.AuthorID == authorPtr.ID || strings.EqualFold(it.AuthorID, authorPtr.Username) || Slugify(it.AuthorName) == Slugify(authorPtr.DisplayName)
				}
				if matchesAuthor {
					filtered = append(filtered, it)
					if authorPtr == nil && it.AuthorName != "" {
						authorLabel = it.AuthorName
					}
				}
			}
			pageNum := parsePageInt(firstNonEmpty(r.URL.Query().Get("paged"), r.URL.Query().Get("page")), 1)
			body := p.renderPublicAuthorArchiveHTML(r.Context(), tid, pathHref, authorPtr, authorLabel, filtered, pageNum, postsPerPage)
			authorFeedHead := fmt.Sprintf(`<link rel="alternate" type="application/rss+xml" title="Posts by %s &raquo; Feed" href="%s"><link rel="alternate" type="application/feed+json" title="Posts by %s &raquo; JSON Feed" href="%s">`,
				html.EscapeString(authorLabel), html.EscapeString(pathHref("/author/"+authorID+"/feed.xml")),
				html.EscapeString(authorLabel), html.EscapeString(pathHref("/author/"+authorID+"/feed.json")))
			renderDoc(http.StatusOK, "Author: "+authorLabel, authorFeedHead, "", "", body)
			return
		}

		// Public Single Attachment Page (`attachment.php`): GET /attachment/{slug_or_id}
		if len(segs) == 2 && segs[0] == "attachment" && r.Method == http.MethodGet {
			if att, ok := p.ResolvePublicAttachment(r.Context(), tid, segs[1]); ok {
				renderDoc(http.StatusOK, firstNonEmpty(att.Title, att.Filename), "", "media", att.ID, p.renderPublicAttachmentPageHTML(tid, att, pathHref))
				return
			}
			http.NotFound(w, r)
			return
		}

		// V25: Configured Permalinks Dispatcher (`/archives/{id}`, `/{YYYY}/{MM}/{DD}/{slug}`, `/{YYYY}/{MM}/{slug}`, custom `/%category%/%postname%/`, top-level `/{slug}`) + `_wp_old_slugs` 301 Redirects!
		if len(segs) >= 1 && r.Method == http.MethodGet {
			if matchedPermItem, redirectLoc := p.ResolvePublicPermalinkOrOldSlug(tid, basePath, segs, pr); redirectLoc != "" {
				http.Redirect(w, r, redirectLoc, http.StatusMovedPermanently)
				return
			} else if matchedPermItem != nil {
				p.servePublicSingleContent(w, r, tid, siteURL, siteTitle, pr, *matchedPermItem, pathHref, renderDoc)
				return
			}
		}

		// Top-level Page Slug fallback: GET /{page-slug}
		if len(segs) == 1 && r.Method == http.MethodGet {
			if item, ok := p.lookupVisiblePublishedBySlug(tid, "page", segs[0], pr); ok {
				p.servePublicSingleContent(w, r, tid, siteURL, siteTitle, pr, item, pathHref, renderDoc)
				return
			}
		}

		// Custom RewritePattern Permalink Resolution (e.g. /%taxonomy%/%postname%/ or /%year%/%monthnum%/%postname%/)
		if len(segs) >= 1 && r.Method == http.MethodGet {
			if item, ok := p.resolvePublicCustomPermalink(tid, rel, pr); ok {
				p.servePublicSingleContent(w, r, tid, siteURL, siteTitle, pr, item, pathHref, renderDoc)
				return
			}
		}

		// V32: Top-level Page/Post & Custom Post Type `_wp_old_slug` 301 Auto-Redirect + 404 Monitor Telemetry
		if len(segs) >= 1 && r.Method == http.MethodGet {
			if oldLoc := p.ResolveCPTOrPageOldSlugRedirect(tid, basePath, segs, pr); oldLoc != "" {
				http.Redirect(w, r, oldLoc, http.StatusMovedPermanently)
				return
			}
		}
		if r.Method == http.MethodGet {
			p.RecordPublic404Hit(tid, rel, r.Header.Get("Referer"), r.Header.Get("User-Agent"))
		}

		// Block Theme 404 Template
		notFoundHTML := `<div class="wp-block-constrained"><h1 class="wp-entry-title">Page not found</h1><p class="wp-entry-excerpt">The page you were looking for could not be found. Try searching below:</p>` +
			fmt.Sprintf(`<form class="wp-site-search-form" method="get" action="%s"><label class="screen-reader-text" for="nf-s">Search</label><input id="nf-s" type="search" name="s" placeholder="Search..."><button type="submit" class="wp-site-btn">Search</button></form></div>`,
				html.EscapeString(pathHref("/")))
		renderDoc(http.StatusNotFound, "Page not found", "", "", "", notFoundHTML)
	})
}

func (p *Panel) countPendingCommentsForTenant(tid string) int {
	if p == nil || p.cms == nil {
		return 0
	}
	n := 0
	p.cms.mu.RLock()
	for _, c := range p.cms.Comments {
		if (tid == "" || c.TenantID == "" || c.TenantID == tid) && c.Status == "pending" {
			n++
		}
	}
	p.cms.mu.RUnlock()
	return n
}

func (p *Panel) listVisiblePublishedContent(tid, cType string, pr *Principal) []ContentItem {
	items := p.ListContent(tid, cType, string(StatusPublished), "")
	canPrivate := pr != nil && (p.PrincipalHasCapability(pr, "read_private_posts") || p.PrincipalHasCapability(pr, "edit_others_posts"))
	var out []ContentItem
	for _, it := range items {
		if it.Visibility == "private" && !canPrivate && (pr == nil || pr.ID != it.AuthorID) {
			continue
		}
		out = append(out, it)
	}
	// Sort sticky posts first for blog index, then newest PublishedAt/UpdatedAt
	sort.SliceStable(out, func(i, j int) bool {
		if cType == "post" && out[i].Sticky != out[j].Sticky {
			return out[i].Sticky
		}
		ti, tj := out[i].UpdatedAt, out[j].UpdatedAt
		if out[i].PublishedAt != nil {
			ti = *out[i].PublishedAt
		}
		if out[j].PublishedAt != nil {
			tj = *out[j].PublishedAt
		}
		return ti.After(tj)
	})
	return out
}

func (p *Panel) lookupVisiblePublishedBySlug(tid, cType, slug string, pr *Principal) (ContentItem, bool) {
	want := Slugify(slug)
	for _, it := range p.listVisiblePublishedContent(tid, cType, pr) {
		if Slugify(it.Slug) == want {
			return it, true
		}
		for _, tr := range it.Translations {
			if Slugify(tr.Slug) == want {
				return it, true
			}
		}
	}
	return ContentItem{}, false
}

func (p *Panel) lookupVisiblePublishedByID(tid, id string, pr *Principal) (ContentItem, bool) {
	for _, it := range p.listVisiblePublishedContent(tid, "", pr) {
		if it.ID == id {
			return it, true
		}
	}
	return ContentItem{}, false
}

func (p *Panel) lookupVisiblePublishedPage(tid, idOrSlug string, pr *Principal) (ContentItem, bool) {
	for _, it := range p.listVisiblePublishedContent(tid, "page", pr) {
		if it.ID == idOrSlug || Slugify(it.Slug) == Slugify(idOrSlug) {
			return it, true
		}
	}
	return ContentItem{}, false
}

func (p *Panel) searchPublishedSiteContent(tid, q string, pr *Principal) []ContentItem {
	low := strings.ToLower(strings.TrimSpace(q))
	if low == "" {
		return nil
	}
	var out []ContentItem
	for _, it := range p.listVisiblePublishedContent(tid, "", pr) {
		if strings.Contains(strings.ToLower(it.Title), low) ||
			strings.Contains(strings.ToLower(it.Excerpt), low) ||
			strings.Contains(strings.ToLower(it.RenderedHTML), low) {
			out = append(out, it)
		}
	}
	return out
}

func (p *Panel) signPostPasswordUnlock(contentID, pwHash string) string {
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte("post-unlock|" + contentID + "|" + pwHash))
	return hex.EncodeToString(mac.Sum(nil))
}

func (p *Panel) isPostPasswordUnlocked(r *http.Request, item ContentItem) bool {
	if item.Visibility != "password" || item.PasswordHash == "" {
		return true
	}
	ck, err := r.Cookie("rg_post_pw_" + Slugify(item.ID))
	if err != nil || ck == nil {
		return false
	}
	want := p.signPostPasswordUnlock(item.ID, item.PasswordHash)
	return hmac.Equal([]byte(ck.Value), []byte(want))
}

func (p *Panel) renderPublicPostArchiveHTML(pathHref func(string) string, heading, subtitle, searchVal string, posts []ContentItem, page, perPage int) string {
	var b strings.Builder
	if heading != "" {
		b.WriteString(`<div class="wp-block-query-header">`)
		fmt.Fprintf(&b, `<h1 class="wp-block-query-title">%s</h1>`, html.EscapeString(heading))
		if subtitle != "" {
			fmt.Fprintf(&b, `<p class="wp-entry-excerpt">%s</p>`, html.EscapeString(subtitle))
		}
		fmt.Fprintf(&b, `<form class="wp-site-search-form" method="get" action="%s"><label class="screen-reader-text" for="wp-site-s">Search</label><input id="wp-site-s" type="search" name="s" value="%s" placeholder="Search posts..."><button type="submit" class="wp-site-btn">Search</button></form>`,
			html.EscapeString(pathHref("/")), html.EscapeString(searchVal))
		b.WriteString(`</div>`)
	}

	if perPage <= 0 {
		perPage = 10
	}
	totalPages := max(1, int(math.Ceil(float64(len(posts))/float64(perPage))))
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * perPage
	end := min(len(posts), start+perPage)

	b.WriteString(`<div class="wp-block-post-template">`)
	if len(posts) == 0 {
		b.WriteString(`<p>No published entries yet.</p>`)
	}
	for _, post := range posts[start:end] {
		postHref := pathHref(p.publicRelativePermalink(post))
		postFmt := PostFormatOf(post)
		words, mins := CountContentWords(post.Blocks)
		fmt.Fprintf(&b, `<article class="wp-block-post-card format-%s">`, html.EscapeString(postFmt))
		if post.FeaturedMediaID != "" {
			if m, _, err := p.media.Get(context.Background(), post.TenantID, post.FeaturedMediaID); err == nil && m.URL != "" {
				alt := m.AltText
				if alt == "" {
					alt = post.Title
				}
				fmt.Fprintf(&b, `<img src="%s" alt="%s" loading="lazy">`, html.EscapeString(m.URL), html.EscapeString(alt))
			}
		}
		b.WriteString(`<header>`)
		fmt.Fprintf(&b, `<h2><a href="%s">%s</a></h2>`, html.EscapeString(postHref), html.EscapeString(post.Title))
		b.WriteString(`<div class="wp-block-post-meta">`)
		if post.Sticky {
			b.WriteString(`<span class="wp-sticky-badge">Featured</span>`)
		}
		if postFmt != "standard" {
			fmt.Fprintf(&b, `<span class="wp-post-format-badge">%s</span>`, html.EscapeString(PostFormatLabel(postFmt)))
		}
		pubDate := post.UpdatedAt
		if post.PublishedAt != nil {
			pubDate = *post.PublishedAt
		}
		fmt.Fprintf(&b, `<time datetime="%s">%s</time>`, pubDate.UTC().Format(time.RFC3339), pubDate.UTC().Format("January 2, 2006"))
		if post.AuthorName != "" {
			fmt.Fprintf(&b, `<span>&middot; by %s</span>`, html.EscapeString(post.AuthorName))
		}
		fmt.Fprintf(&b, `<span>&middot; %d words (%d min read)</span>`, words, mins)
		b.WriteString(`</div></header>`)
		if post.Visibility == "password" {
			b.WriteString(`<p>This content is password protected.</p>`)
		} else if post.Excerpt != "" {
			fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(post.Excerpt))
		} else if post.RenderedHTML != "" {
			b.WriteString(`<div class="wp-entry-content">` + p.ExpandCoreShortcodesHTML(context.Background(), post.TenantID, post.RenderedHTML) + `</div>`)
		}
		fmt.Fprintf(&b, `<footer><a href="%s">Read more<span class="screen-reader-text"> about %s</span> &rarr;</a></footer>`,
			html.EscapeString(postHref), html.EscapeString(post.Title))
		b.WriteString(`</article>`)
	}
	b.WriteString(`</div>`)

	if totalPages > 1 {
		b.WriteString(`<nav class="wp-pagination wp-block-constrained" aria-label="Posts pagination">`)
		if page > 1 {
			fmt.Fprintf(&b, `<a href="%s?page=%d">&larr; Newer posts</a>`, html.EscapeString(pathHref("/")), page-1)
		} else {
			b.WriteString(`<span></span>`)
		}
		fmt.Fprintf(&b, `<span>Page %d of %d</span>`, page, totalPages)
		if page < totalPages {
			fmt.Fprintf(&b, `<a href="%s?page=%d">Older posts &rarr;</a>`, html.EscapeString(pathHref("/")), page+1)
		} else {
			b.WriteString(`<span></span>`)
		}
		b.WriteString(`</nav>`)
	}
	return b.String()
}

func (p *Panel) servePublicSingleContent(
	w http.ResponseWriter,
	r *http.Request,
	tid, siteURL, siteTitle string,
	pr *Principal,
	rawItem ContentItem,
	pathHref func(string) string,
	renderDoc func(status int, pageTitle, extraHead, editType, editID, mainHTML string),
) {
	RecordEdgeSurrogateKeys(w, p.collectSingleEntrySurrogateKeys(tid, rawItem)...)
	if rawItem.Visibility != "" && rawItem.Visibility != "public" {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
	}
	lang := strings.TrimSpace(r.URL.Query().Get("lang"))
	item := rawItem
	if lang != "" {
		item = p.ResolveContentLocalized(rawItem, lang)
	}

	p.RecordAnalyticsEvent(r.Context(), r.RemoteAddr+"|"+r.Header.Get("User-Agent"), AnalyticsEventInput{
		TenantID:  tid,
		ContentID: rawItem.ID,
		Path:      r.URL.Path,
		Title:     rawItem.Title,
		Event:     "view",
	})

	if (r.URL.Query().Get("embed") == "true" || r.URL.Query().Get("embed") == "1") && rawItem.Visibility == "public" {
		p.servePublicEmbedCardHTTP(w, r, tid, siteURL, siteTitle, p.ActiveThemeForTenant(tid).ID, pathHref("/assets/theme.css"), rawItem)
		return
	}

	extraHead := RenderContentSEOHeadHTML(siteURL, siteTitle, item) + p.RenderHreflangLinksHTML(siteURL, rawItem)
	if rawItem.Visibility == "" || rawItem.Visibility == "public" {
		extraHead += BuildSingleOEmbedDiscoveryLinksHTML(siteURL, p.publicPermalinkForContent(siteURL, rawItem))
	}
	if rawItem.Type == "post" && ItemPingStatus(rawItem, p.GetDiscussionSettings(tid).DefaultPingStatus) == "open" {
		extraHead += fmt.Sprintf(`<link rel="pingback" href="%s">`, html.EscapeString(strings.TrimRight(siteURL, "/")+"/xmlrpc.php"))
		if p.GetMentionAndXMLRPCPolicy(tid).EnableWebmentions {
			wmURL := strings.TrimRight(siteURL, "/") + "/wp-json/webmention/1.0/endpoint"
			w.Header().Add("Link", fmt.Sprintf(`<%s>; rel="webmention"`, wmURL))
			extraHead += fmt.Sprintf(`<link rel="webmention" href="%s">`, html.EscapeString(wmURL))
		}
	}
	if rawItem.Type == "post" && p.IsPostCommentsOpen(tid, rawItem) {
		extraHead += fmt.Sprintf(`<link rel="alternate" type="application/rss+xml" title="%s &raquo; Comments Feed" href="%s">`,
			html.EscapeString(item.Title), html.EscapeString(pathHref("/posts/"+rawItem.Slug+"/feed.xml")))
	}
	postFmt := PostFormatOf(rawItem)
	containerClass := "wp-block-constrained"
	if rawItem.Fields != nil && fmt.Sprint(rawItem.Fields["layout_template"]) == "landing" {
		containerClass = ""
	}
	if rawItem.Type == "post" {
		containerClass = strings.TrimSpace(containerClass + " format-" + postFmt)
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<article class="%s">`, containerClass)
	b.WriteString(`<header class="wp-entry-header">`)
	if rawItem.Sticky {
		b.WriteString(`<span class="wp-sticky-badge">Featured</span>`)
	}
	if rawItem.Type == "post" && postFmt != "standard" {
		fmt.Fprintf(&b, `<span class="wp-post-format-badge">%s</span>`, html.EscapeString(PostFormatLabel(postFmt)))
	}
	fmt.Fprintf(&b, `<h1 class="wp-entry-title">%s</h1>`, html.EscapeString(item.Title))
	if rawItem.Type == "post" {
		pubDate := rawItem.UpdatedAt
		if rawItem.PublishedAt != nil {
			pubDate = *rawItem.PublishedAt
		}
		words, mins := CountContentWords(item.Blocks)
		b.WriteString(`<div class="wp-block-post-meta">`)
		fmt.Fprintf(&b, `<time datetime="%s">%s</time>`, pubDate.UTC().Format(time.RFC3339), pubDate.UTC().Format("January 2, 2006"))
		if rawItem.AuthorName != "" && rawItem.AuthorID != "" {
			fmt.Fprintf(&b, `<span>&middot; by <a href="%s">%s</a></span>`, html.EscapeString(pathHref("/author/"+rawItem.AuthorID)), html.EscapeString(rawItem.AuthorName))
		}
		fmt.Fprintf(&b, `<span>&middot; %d words (%d min read)</span>`, words, mins)
		b.WriteString(`</div>`)
	}
	if item.Excerpt != "" && rawItem.Visibility != "password" {
		fmt.Fprintf(&b, `<p class="wp-entry-excerpt">%s</p>`, html.EscapeString(item.Excerpt))
	}
	b.WriteString(`</header>`)

	if !p.isPostPasswordUnlocked(r, rawItem) {
		if r.URL.Query().Get("pw_err") == "1" {
			b.WriteString(`<div class="wp-notice-banner" role="alert">Incorrect password. Please try again.</div>`)
		}
		csrfHiddenHTML := publicCSRFHiddenHTMLFromRequest(r)
		fmt.Fprintf(&b, `<form class="wp-comment-form" method="post" action="%s">%s<p>This content is password protected. To view it please enter your password below:</p><label for="post-pw">Password</label><input id="post-pw" type="password" name="post_password" required><button type="submit" class="wp-site-btn">Enter</button></form></article>`,
			html.EscapeString(pathHref("/posts/"+rawItem.Slug+"/unlock")), csrfHiddenHTML)
		renderDoc(http.StatusOK, item.Title, extraHead, rawItem.Type, rawItem.ID, b.String())
		return
	}

	if rawItem.FeaturedMediaID != "" {
		if pic := p.RenderResponsiveMediaPictureHTML(r.Context(), tid, rawItem.FeaturedMediaID, item.Title, "wp-entry-featured-img"); pic != "" {
			b.WriteString(pic)
		} else if m, _, err := p.media.Get(r.Context(), tid, rawItem.FeaturedMediaID); err == nil && m.URL != "" {
			alt := m.AltText
			if alt == "" {
				alt = item.Title
			}
			fmt.Fprintf(&b, `<img class="wp-entry-featured-img" src="%s" alt="%s">`, html.EscapeString(m.URL), html.EscapeString(alt))
		}
	}

	flashMsg := ""
	if r.URL.Query().Get("form_ok") == "1" {
		flashMsg = "Thank you — your submission has been received."
	}
	preBoundBody := p.RenderItemBodyWithBlockBindings(r.Context(), tid, siteURL, item)
	boundBodyHTML, boundTags := p.EvaluatePublicTemplateBindings(r.Context(), tid, preBoundBody, PublicTemplateBindingContext{
		Item:       &item,
		AuthorID:   rawItem.AuthorID,
		ActionBase: strings.TrimSuffix(pathHref("/"), "/"),
		FlashMsg:   flashMsg,
		ErrorMsg:   strings.TrimSpace(r.URL.Query().Get("form_err")),
	})
	if len(boundTags) > 0 {
		RecordEdgeSurrogateKeys(w, boundTags...)
	}

	b.WriteString(`<div class="wp-entry-content">`)
	expandedShortcodes := p.ExpandCoreShortcodesHTML(r.Context(), tid, boundBodyHTML)
	expandedShortcodes = p.ExpandEmbedShortcodesHTML(r.Context(), tid, siteURL, expandedShortcodes)
	expandedShortcodes = p.ExpandSyncedBlocksHTML(r.Context(), tid, siteURL, expandedShortcodes)
	expandedShortcodes = p.ExpandInteractiveBlocksHTML(r.Context(), tid, siteURL, expandedShortcodes)
	expandedShortcodes = p.ExpandFootnotesHTML(item, expandedShortcodes)
	b.WriteString(expandedShortcodes)
	b.WriteString(p.renderPublicACFThemeBindingsHTML(tid, rawItem, pathHref))
	b.WriteString(`</div>`)

	if len(rawItem.TermIDs) > 0 {
		allTerms := p.ListTerms(tid, "")
		termByID := make(map[string]Term, len(allTerms))
		for _, tm := range allTerms {
			termByID[tm.ID] = tm
		}
		permBases := p.GetPermalinkSettings(tid)
		txRewrites := map[string]string{
			"category": firstNonEmpty(Slugify(permBases.CategoryBase), "category"),
			"tag":      firstNonEmpty(Slugify(permBases.TagBase), "tag"),
		}
		for _, tx := range p.Taxonomies() {
			if tx.Slug == "category" || tx.Slug == "tag" {
				continue
			}
			if tx.RewriteSlug != "" {
				txRewrites[tx.Slug] = tx.RewriteSlug
			} else {
				txRewrites[tx.Slug] = tx.Slug
			}
		}
		b.WriteString(`<div class="wp-taxonomy-chips" aria-label="Categories and tags">`)
		for _, tidRef := range rawItem.TermIDs {
			if tm, ok := termByID[tidRef]; ok {
				rew := txRewrites[tm.Taxonomy]
				if rew == "" {
					rew = tm.Taxonomy
				}
				taxRoute := "/" + rew + "/" + tm.Slug
				fmt.Fprintf(&b, `<a class="wp-taxonomy-chip" href="%s">%s</a>`, html.EscapeString(pathHref(taxRoute)), html.EscapeString(tm.Name))
			}
		}
		b.WriteString(`</div>`)
	}

	// Previous / Next chronological post navigation on single posts
	if rawItem.Type == "post" {
		b.WriteString(p.renderPublicAdjacentPostNavHTML(tid, rawItem.ID, pr, pathHref))
	}

	// Native Threaded Comments on Posts honoring Discussion Settings
	if rawItem.Type == "post" {
		b.WriteString(p.renderPublicThreadedCommentsSectionHTML(r, tid, pr, rawItem, pathHref))
	}

	b.WriteString(`</article>`)
	renderDoc(http.StatusOK, item.Title, extraHead, rawItem.Type, rawItem.ID, b.String())
}

// Site Editor & Block Pattern Admin HTML/API Routes

func (p *Panel) serveV6APIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	if p.cfg.DisableCMS || len(segs) == 0 {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// GET /admin/api/patterns
	if len(segs) == 1 && segs[0] == "patterns" && r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"patterns": p.BlockPatterns(r.URL.Query().Get("category"))})
		return true
	}

	// /admin/api/site-editor/global-styles and /admin/api/site-editor/theme.json
	if len(segs) >= 2 && segs[0] == "site-editor" {
		thID := r.URL.Query().Get("theme")
		if thID == "" {
			thID = p.ActiveThemeForTenant(tid).ID
		}
		if segs[1] == "global-styles" && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"global_styles": p.GetThemeGlobalStyles(tid, thID)})
			return true
		}
		if segs[1] == "global-styles" && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var st ThemeGlobalStyles
			if err := json.NewDecoder(r.Body).Decode(&st); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveThemeGlobalStyles(ctx, pr, st)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"global_styles": saved})
			return true
		}
		if segs[1] == "theme.json" && r.Method == http.MethodGet {
			raw, err := p.ExportThemeJSON(tid, thID)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-theme.json"`, Slugify(thID)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(raw)
			return true
		}
		if segs[1] == "theme.json" && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "READ_ERROR", err.Error(), nil)
				return true
			}
			saved, err := p.ImportThemeJSON(ctx, pr, thID, raw)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"global_styles": saved})
			return true
		}
	}
	return false
}

func (p *Panel) serveV6HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken string) bool {
	if p.cfg.DisableCMS || len(segs) == 0 || segs[0] != "site-editor" {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// GET /admin/site-editor/theme.css
	if len(segs) == 2 && segs[1] == "theme.css" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		thID := r.URL.Query().Get("theme")
		if thID == "" {
			thID = p.ActiveThemeForTenant(tid).ID
		}
		if r.URL.Query().Get("scoped") == "1" {
			snap := p.ResolveTenantThemeSnapshot(tid, thID, r.URL.Query().Get("draft") == "1")
			scopedCSS := strings.ReplaceAll(snap.CSS, ":root", ".rg-site-editor .wp-block-theme-body")
			scopedCSS = strings.ReplaceAll(scopedCSS, "body.wp-block-theme-body", ".rg-site-editor .wp-block-theme-body")
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Header().Set("ETag", snap.ETag)
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = io.WriteString(w, scopedCSS)
			}
			return true
		}
		p.ServePublicThemeStylesheetHTTP(w, r, tid, thID, r.URL.Query().Get("draft") == "1")
		return true
	}

	if err := p.checkCapability(ctx, pr, "site_editor.view", "themes", "edit_theme_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}

	thID := Slugify(r.URL.Query().Get("theme"))
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	tpl := Slugify(r.URL.Query().Get("template"))
	if tpl == "" {
		tpl = "home"
	}

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		intent := r.FormValue("_intent")
		formTheme := Slugify(r.FormValue("theme_id"))
		if formTheme != "" {
			thID = formTheme
		}
		switch intent {
		case "create_template":
			savedTpl, err := p.SaveThemeTemplate(ctx, pr, ThemeTemplateRecord{
				ThemeID:     thID,
				Slug:        r.FormValue("template_slug"),
				Title:       r.FormValue("template_title"),
				Description: r.FormValue("template_desc"),
				Kind:        r.FormValue("template_kind"),
				IsCustom:    true,
			})
			if err != nil {
				http.Redirect(w, r, p.prefix+"/site-editor?theme="+url.QueryEscape(thID)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/site-editor?theme="+url.QueryEscape(thID)+"&template="+url.QueryEscape(savedTpl.Slug)+"&flash="+url.QueryEscape("Created template "+savedTpl.Title), http.StatusSeeOther)
			return true
		case "reset":
			if _, err := p.ResetThemeGlobalStyles(ctx, pr, thID); err != nil {
				http.Redirect(w, r, p.prefix+"/site-editor?theme="+url.QueryEscape(thID)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/site-editor?theme="+url.QueryEscape(thID)+"&template="+url.QueryEscape(tpl)+"&flash="+url.QueryEscape("Reset Global Styles to theme defaults."), http.StatusSeeOther)
			return true
		case "import_theme_json":
			rawJSON := strings.TrimSpace(r.FormValue("theme_json"))
			if _, err := p.ImportThemeJSON(ctx, pr, thID, []byte(rawJSON)); err != nil {
				http.Redirect(w, r, p.prefix+"/site-editor?theme="+url.QueryEscape(thID)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/site-editor?theme="+url.QueryEscape(thID)+"&template="+url.QueryEscape(tpl)+"&flash="+url.QueryEscape("Imported WordPress theme.json Global Styles."), http.StatusSeeOther)
			return true
		default:
			if r.FormValue("activate_theme") == "true" {
				_, _ = p.SetActiveTheme(ctx, pr, thID)
			}
			cur := p.GetThemeGlobalStyles(tid, thID)
			cur.ThemeID = thID
			cur.BackgroundColor = r.FormValue("background_color")
			cur.SurfaceColor = r.FormValue("surface_color")
			cur.TextColor = r.FormValue("text_color")
			cur.MutedColor = r.FormValue("muted_color")
			cur.PrimaryColor = r.FormValue("primary_color")
			cur.PrimaryHoverColor = r.FormValue("primary_hover_color")
			cur.BorderColor = r.FormValue("border_color")
			cur.ContentSize = r.FormValue("content_size")
			cur.WideSize = r.FormValue("wide_size")
			cur.BaseFontSize = r.FormValue("base_font_size")
			cur.LineHeight = r.FormValue("line_height")
			cur.FontFamilyBody = r.FormValue("font_family_body")
			cur.FontFamilyHeading = r.FormValue("font_family_heading")
			cur.HeaderTaglineVisible = r.FormValue("header_tagline_visible") == "true"
			cur.FooterCreditText = r.FormValue("footer_credit_text")
			if _, err := p.SaveThemeGlobalStyles(ctx, pr, cur); err != nil {
				http.Redirect(w, r, p.prefix+"/site-editor?theme="+url.QueryEscape(thID)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/site-editor?theme="+url.QueryEscape(thID)+"&template="+url.QueryEscape(tpl)+"&flash="+url.QueryEscape("Saved Global Styles."), http.StatusSeeOther)
			return true
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "site-editor", "Editor", csrfToken, r.URL.Query().Get("flash"), r.URL.Query().Get("err"))
	lctx.IsBlockEditor = true
	lctx.EditorFullscreen = r.URL.Query().Get("fullscreen") != "0"
	body := p.renderSiteEditorHTML(tid, thID, tpl, lctx.FlashMsg, lctx.FlashError, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderSiteEditorHTML(tid, thID, activeTemplate, flash, flashErr, csrfToken string) string {
	styles := p.GetThemeGlobalStyles(tid, thID)
	themes := p.ListInstalledThemes(tid)
	patterns := p.ListAllPatterns(tid, "")
	templates := p.ListThemeTemplates(tid, thID)
	siteTitle, tagline := p.resolveSiteIdentity(tid)
	posts := p.ListContent(tid, "post", string(StatusPublished), "")
	pages := p.ListContent(tid, "page", string(StatusPublished), "")
	primMenu, _ := p.ResolveMenuForLocation(tid, "primary")
	themeJSONBytes, _ := p.ExportThemeJSON(tid, thID)

	snap := p.ResolveTenantThemeSnapshot(tid, thID, false)
	var b strings.Builder
	fmt.Fprintf(&b, `<link rel="stylesheet" href="%s/site-editor/theme.css?theme=%s&scoped=1&ver=%s">`,
		html.EscapeString(p.prefix), url.QueryEscape(thID), url.QueryEscape(snap.VersionHash))
	b.WriteString(`<div class="rg-site-editor" data-rg-site-editor="true" data-device="desktop">`)

	// 1. Left Dark Navigation Sidebar (#1e1e1e WordPress 6.5+ FSE Design Navigation)
	b.WriteString(`<aside class="rg-se-nav" aria-label="Site Editor Navigation">`)
	b.WriteString(`<div class="rg-se-nav-top">`)
	fmt.Fprintf(&b, `<a class="rg-se-back" href="%s/themes" aria-label="Back to Themes">%s</a>`, html.EscapeString(p.prefix), p.RenderBrandEmblemHTML(tid, 24))
	fmt.Fprintf(&b, `<div><strong>%s</strong><span class="rg-se-sub">Design</span></div>`, html.EscapeString(siteTitle))
	b.WriteString(`</div>`)

	// Top-level FSE Design Shortcuts: Navigation, Styles (Style Book), Pages, Patterns
	b.WriteString(`<div class="rg-se-section"><div class="rg-se-heading">Site View</div><ul class="rg-se-list">`)
	fmt.Fprintf(&b, `<li><a href="%s/menus">Navigation (%d items)</a></li>`, html.EscapeString(p.prefix), len(primMenu.Items))
	styleBookCur := ""
	if activeTemplate == "stylebook" {
		styleBookCur = ` aria-current="page"`
	}
	fmt.Fprintf(&b, `<li><a href="%s/site-editor?theme=%s&template=stylebook"%s>Styles &amp; Style Book</a></li>`, html.EscapeString(p.prefix), url.QueryEscape(thID), styleBookCur)
	fmt.Fprintf(&b, `<li><a href="%s/cms/page">Pages (%d)</a></li>`, html.EscapeString(p.prefix), len(pages))
	fmt.Fprintf(&b, `<li><a href="%s/patterns">Patterns (%d)</a></li>`, html.EscapeString(p.prefix), len(patterns))
	b.WriteString(`</ul></div>`)

	b.WriteString(`<div class="rg-se-section"><div class="rg-se-heading-row"><span class="rg-se-heading">Templates</span><button type="button" class="rg-se-add-btn" command="show-modal" commandfor="rg-se-new-template-modal" data-rg-open-dialog="rg-se-new-template-modal" aria-label="Add New Template">+</button></div><ul class="rg-se-list">`)
	var tplParts []ThemeTemplateRecord
	for _, tp := range templates {
		if tp.Kind == "template_part" {
			tplParts = append(tplParts, tp)
			continue
		}
		cur := ""
		if activeTemplate == tp.Slug {
			cur = ` aria-current="page"`
		}
		href := fmt.Sprintf("%s/site-editor?theme=%s&template=%s", p.prefix, url.QueryEscape(thID), url.QueryEscape(tp.Slug))
		lbl := tp.Title
		if tp.Customized {
			lbl += " •"
		}
		fmt.Fprintf(&b, `<li><a href="%s"%s data-rg-se-template="%s">%s</a></li>`, html.EscapeString(href), cur, html.EscapeString(tp.Slug), html.EscapeString(lbl))
	}
	b.WriteString(`</ul></div>`)

	if len(tplParts) > 0 {
		b.WriteString(`<div class="rg-se-section"><div class="rg-se-heading">Template Parts</div><ul class="rg-se-list">`)
		for _, tp := range tplParts {
			cur := ""
			if activeTemplate == tp.Slug {
				cur = ` aria-current="page"`
			}
			href := fmt.Sprintf("%s/site-editor?theme=%s&template=%s", p.prefix, url.QueryEscape(thID), url.QueryEscape(tp.Slug))
			fmt.Fprintf(&b, `<li><a href="%s"%s data-rg-se-template="%s">%s</a></li>`, html.EscapeString(href), cur, html.EscapeString(tp.Slug), html.EscapeString(tp.Title))
		}
		b.WriteString(`</ul></div>`)
	}

	b.WriteString(`<div class="rg-se-section"><div class="rg-se-heading">Style Variations</div><ul class="rg-se-list">`)
	activeSiteTh := p.ActiveThemeForTenant(tid).ID
	for _, th := range themes {
		cur := ""
		if th.ID == thID {
			cur = ` aria-current="page"`
		}
		href := fmt.Sprintf("%s/site-editor?theme=%s&template=%s", p.prefix, url.QueryEscape(th.ID), url.QueryEscape(activeTemplate))
		lbl := th.Title
		if th.ID == activeSiteTh {
			lbl += " (Active)"
		}
		fmt.Fprintf(&b, `<li><a href="%s"%s>%s</a></li>`, html.EscapeString(href), cur, html.EscapeString(lbl))
	}
	b.WriteString(`</ul></div>`)

	b.WriteString(`<div class="rg-se-section"><div class="rg-se-heading">Synced Patterns (` + strconv.Itoa(len(patterns)) + `)</div><ul class="rg-se-list">`)
	for _, pat := range patterns {
		fmt.Fprintf(&b, `<li><span class="rg-se-pattern-item">%s</span></li>`, html.EscapeString(pat.Title))
	}
	b.WriteString(`</ul></div>`)
	b.WriteString(`</aside>`)

	// 2. Center Framed Live Site Canvas
	b.WriteString(`<div class="rg-se-stage">`)
	b.WriteString(`<header class="rg-se-topbar">`)
	fmt.Fprintf(&b, `<div class="rg-se-doc-pill">%s &middot; <code>%s</code></div>`, html.EscapeString(thID), html.EscapeString(activeTemplate))
	b.WriteString(`<div class="rg-se-actions">`)
	b.WriteString(`<div class="rg-se-viewport-group" role="group" aria-label="Canvas viewport">`)
	b.WriteString(`<button type="button" class="button button-small" data-rg-se-device="desktop" aria-pressed="true">Desktop</button>`)
	b.WriteString(`<button type="button" class="button button-small" data-rg-se-device="tablet" aria-pressed="false">Tablet</button>`)
	b.WriteString(`<button type="button" class="button button-small" data-rg-se-device="mobile" aria-pressed="false">Mobile</button>`)
	b.WriteString(`</div>`)
	if p.cfg.SiteURL != "" {
		fmt.Fprintf(&b, `<a class="button button-small" href="%s" target="_blank" rel="noopener">View Live Site</a>`, html.EscapeString(p.cfg.SiteURL))
	}
	fmt.Fprintf(&b, `<a class="button button-small" href="%s/api/site-editor/theme.json?theme=%s">Export theme.json</a>`, html.EscapeString(p.prefix), url.QueryEscape(thID))
	b.WriteString(`<button type="submit" form="rg-se-styles-form" class="rg-gb-publish-btn">Save</button>`)
	b.WriteString(`</div></header>`)

	if flash != "" {
		fmt.Fprintf(&b, `<div class="notice notice-success rg-se-notice" role="status"><p>%s</p></div>`, html.EscapeString(flash))
	}
	if flashErr != "" {
		fmt.Fprintf(&b, `<div class="notice notice-error rg-se-notice" role="alert"><p>%s</p></div>`, html.EscapeString(flashErr))
	}

	b.WriteString(`<div class="rg-se-frame wp-block-theme-body" data-rg-se-viewport="true"><div class="wp-site-blocks">`)
	b.WriteString(`<header class="wp-block-template-header"><div class="wp-block-header-inner"><div>`)
	fmt.Fprintf(&b, `<p class="wp-block-site-title"><a href="#preview">%s</a></p>`, html.EscapeString(siteTitle))
	if styles.HeaderTaglineVisible && tagline != "" {
		fmt.Fprintf(&b, `<p class="wp-block-site-tagline">%s</p>`, html.EscapeString(tagline))
	}
	b.WriteString(`</div><nav class="wp-block-navigation" aria-label="Preview Primary">`)
	if len(primMenu.Items) > 0 {
		b.WriteString(renderPublicMenuListHTML(primMenu.Items, "/"))
	} else {
		b.WriteString(`<ul><li><a href="#preview" aria-current="page">Home</a></li><li><a href="#preview">Archive</a></li></ul>`)
	}
	b.WriteString(`</nav></div></header>`)

	b.WriteString(`<main class="wp-block-main">`)
	switch activeTemplate {
	case "stylebook":
		b.WriteString(`<div class="wp-block-constrained">`)
		b.WriteString(`<h1 class="wp-entry-title">Style Book</h1><p class="wp-entry-excerpt">Live specimen of headings, body copy, quotes, code blocks, tables, and buttons rendered under your active <code>theme.json</code> Global Styles.</p>`)
		b.WriteString(`<h2>Heading Level 2 Specimen</h2><h3>Heading Level 3 Specimen</h3><p>Body paragraph typography with <a href="#preview">inline accent link</a> and <code>inline monospace token</code>.</p>`)
		b.WriteString(`<blockquote><p>Simplicity is prerequisite for reliability.</p></blockquote>`)
		b.WriteString(`<p><a class="wp-site-btn" href="#preview">Primary Button Token</a></p>`)
		b.WriteString(`</div>`)
	case "single":
		if len(posts) > 0 {
			s := posts[0]
			fmt.Fprintf(&b, `<article class="wp-block-constrained"><h1 class="wp-entry-title">%s</h1><p class="wp-entry-excerpt">%s</p><div class="wp-entry-content">%s</div></article>`,
				html.EscapeString(s.Title), html.EscapeString(s.Excerpt), s.RenderedHTML)
		} else {
			b.WriteString(`<article class="wp-block-constrained"><h1 class="wp-entry-title">Sample Single Post</h1><p>Publish a post to preview live single-entry typography and block spacing.</p></article>`)
		}
	case "page", "front-page":
		if len(pages) > 0 {
			pg := pages[0]
			fmt.Fprintf(&b, `<article class="wp-block-constrained"><h1 class="wp-entry-title">%s</h1><div class="wp-entry-content">%s</div></article>`,
				html.EscapeString(pg.Title), pg.RenderedHTML)
		} else {
			b.WriteString(`<article class="wp-block-constrained"><h1 class="wp-entry-title">Sample Page Template</h1><p>Static pages use the constrained content width configured in Global Styles.</p></article>`)
		}
	case "404":
		b.WriteString(`<div class="wp-block-constrained"><h1 class="wp-entry-title">Page not found</h1><p class="wp-entry-excerpt">The requested URL could not be located.</p></div>`)
	default:
		b.WriteString(p.renderPublicPostArchiveHTML(func(s string) string { return "#preview" }, siteTitle, tagline, "", posts, 1, 4))
	}
	b.WriteString(`</main><footer class="wp-block-template-footer"><div class="wp-block-footer-inner">`)
	fmt.Fprintf(&b, `<span>%s</span><span>RSS &middot; Sitemap</span>`, html.EscapeString(styles.FooterCreditText))
	b.WriteString(`</div></footer></div></div></div>`)

	// 3. Right 280px Global Styles (theme.json) Inspector
	b.WriteString(`<aside class="rg-se-inspector" aria-label="Global Styles">`)
	b.WriteString(`<div class="rg-gb-panel-tabs" role="tablist" aria-label="Site Editor Inspector">`)
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" data-rg-se-tab="styles" aria-selected="true">Styles</button>`)
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" data-rg-se-tab="json" aria-selected="false">theme.json</button>`)
	b.WriteString(`</div>`)

	b.WriteString(`<div role="tabpanel" data-rg-se-panel="styles">`)
	fmt.Fprintf(&b, `<form id="rg-se-styles-form" class="rg-se-form" method="post" action="%s/site-editor?theme=%s&template=%s">`,
		html.EscapeString(p.prefix), url.QueryEscape(thID), url.QueryEscape(activeTemplate))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s">`,
		html.EscapeString(csrfToken), html.EscapeString(thID))

	b.WriteString(`<fieldset><legend>Color Palette</legend>`)
	for _, cf := range [][3]string{
		{"background_color", "Background", styles.BackgroundColor},
		{"surface_color", "Surface", styles.SurfaceColor},
		{"text_color", "Text", styles.TextColor},
		{"muted_color", "Muted", styles.MutedColor},
		{"primary_color", "Primary Accent", styles.PrimaryColor},
		{"primary_hover_color", "Accent Hover", styles.PrimaryHoverColor},
		{"border_color", "Border", styles.BorderColor},
	} {
		fmt.Fprintf(&b, `<label class="rg-se-field"><span>%s</span><input type="text" name="%s" value="%s"></label>`,
			html.EscapeString(cf[1]), cf[0], html.EscapeString(cf[2]))
	}
	b.WriteString(`</fieldset>`)

	b.WriteString(`<fieldset><legend>Layout &amp; Typography</legend>`)
	for _, lf := range [][3]string{
		{"content_size", "Content Width", styles.ContentSize},
		{"wide_size", "Wide Width", styles.WideSize},
		{"base_font_size", "Base Font Size", styles.BaseFontSize},
		{"line_height", "Line Height", styles.LineHeight},
		{"font_family_body", "Body Font Stack", styles.FontFamilyBody},
		{"font_family_heading", "Heading Font Stack", styles.FontFamilyHeading},
	} {
		fmt.Fprintf(&b, `<label class="rg-se-field"><span>%s</span><input type="text" name="%s" value="%s"></label>`,
			html.EscapeString(lf[1]), lf[0], html.EscapeString(lf[2]))
	}
	b.WriteString(`</fieldset>`)

	b.WriteString(`<fieldset><legend>Header &amp; Footer</legend>`)
	tagChk := ""
	if styles.HeaderTaglineVisible {
		tagChk = " checked"
	}
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="header_tagline_visible" value="true"%s> Show site tagline in header</label>`, tagChk)
	fmt.Fprintf(&b, `<label class="rg-se-field"><span>Footer Colophon</span><input type="text" name="footer_credit_text" value="%s"></label>`, html.EscapeString(styles.FooterCreditText))
	actChk := ""
	if thID == p.ActiveThemeForTenant(tid).ID {
		actChk = " checked"
	}
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="activate_theme" value="true"%s> Set as active site theme</label>`, actChk)
	b.WriteString(`</fieldset></form>`)

	b.WriteString(p.renderContrastSummaryHTML(snap.ContrastChecks, snap.ContrastPasses))
	fmt.Fprintf(&b, `<p class="rg-se-export-row"><a class="button button-small" href="%s/api/themes/export.zip?theme=%s">Export Theme (.zip)</a></p>`,
		html.EscapeString(p.prefix), url.QueryEscape(thID))
	fmt.Fprintf(&b, `<form class="rg-se-reset-form" method="post" action="%s/site-editor?theme=%s&template=%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="reset"><input type="hidden" name="theme_id" value="%s"><button type="submit" class="button">Reset to Theme Defaults</button></form>`,
		html.EscapeString(p.prefix), url.QueryEscape(thID), url.QueryEscape(activeTemplate), html.EscapeString(csrfToken), html.EscapeString(thID))
	b.WriteString(`</div>`)

	b.WriteString(`<div role="tabpanel" data-rg-se-panel="json" hidden>`)
	fmt.Fprintf(&b, `<form class="rg-se-form" method="post" action="%s/site-editor?theme=%s&template=%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="import_theme_json"><input type="hidden" name="theme_id" value="%s">`,
		html.EscapeString(p.prefix), url.QueryEscape(thID), url.QueryEscape(activeTemplate), html.EscapeString(csrfToken), html.EscapeString(thID))
	fmt.Fprintf(&b, `<label class="rg-se-field"><span>WordPress v3 <code>theme.json</code></span><textarea name="theme_json" rows="18">%s</textarea></label>`, html.EscapeString(string(themeJSONBytes)))
	b.WriteString(`<button type="submit" class="button button-primary">Import theme.json</button></form></div>`)

	b.WriteString(`</aside>`)
	b.WriteString(`<dialog id="rg-se-new-template-modal" class="rg-modal-dialog" closedby="any" aria-labelledby="rg-se-new-tpl-title">`)
	b.WriteString(`<h1 id="rg-se-new-tpl-title">Add Template</h1>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/site-editor?theme=%s">`, html.EscapeString(p.prefix), url.QueryEscape(thID))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="create_template"><input type="hidden" name="theme_id" value="%s">`,
		html.EscapeString(csrfToken), html.EscapeString(thID))
	b.WriteString(`<p><label>Template Name<br><input type="text" name="template_title" class="widefat" placeholder="e.g., Author Archive or Landing Page" required autofocus></label></p>`)
	b.WriteString(`<p><label>Slug<br><input type="text" name="template_slug" class="widefat" placeholder="custom-landing"></label></p>`)
	b.WriteString(`<p><label>Type<br><select name="template_kind" class="widefat"><option value="template">Template</option><option value="template_part">Template Part</option></select></label></p>`)
	b.WriteString(`<p><label>Description<br><input type="text" name="template_desc" class="widefat" placeholder="Optional description"></label></p>`)
	b.WriteString(`<div class="rg-dialog-footer"><button type="button" class="button" command="close" commandfor="rg-se-new-template-modal" data-rg-close-dialog="rg-se-new-template-modal">Cancel</button> <button type="submit" class="button button-primary">Create</button></div>`)
	b.WriteString(`</form></dialog></div>`)
	return b.String()
}

// Block Theme Static Site Export Renderers

func renderBlockThemeStaticIndexHTML(siteURL, siteTitle, tagline, cssRel string, menu []MenuItem, posts []ContentItem, footerCredit string) string {
	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n  <meta charset=\"utf-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "  <title>%s</title>\n  <meta name=\"description\" content=%q>\n", html.EscapeString(siteTitle), html.EscapeString(tagline))
	fmt.Fprintf(&b, "  <link rel=\"alternate\" type=\"application/rss+xml\" title=%q href=%q>\n", html.EscapeString(siteTitle+" RSS"), html.EscapeString(siteURL+"/feed.xml"))
	fmt.Fprintf(&b, "  <link rel=\"alternate\" type=\"application/feed+json\" title=%q href=%q>\n", html.EscapeString(siteTitle+" JSON Feed"), html.EscapeString(siteURL+"/feed.json"))
	fmt.Fprintf(&b, "  <link rel=\"stylesheet\" href=%q>\n</head>\n", html.EscapeString(cssRel))
	b.WriteString("<body class=\"wp-block-theme-body\">\n  <div class=\"wp-site-blocks\">\n    <header class=\"wp-block-template-header\"><div class=\"wp-block-header-inner\"><div>")
	fmt.Fprintf(&b, "<p class=\"wp-block-site-title\"><a href=\"index.html\">%s</a></p><p class=\"wp-block-site-tagline\">%s</p></div>", html.EscapeString(siteTitle), html.EscapeString(tagline))
	b.WriteString("<nav class=\"wp-block-navigation\" aria-label=\"Primary navigation\"><ul>")
	if len(menu) == 0 {
		b.WriteString("<li><a href=\"index.html\" aria-current=\"page\">Home</a></li>")
	}
	for _, it := range menu {
		if IsSafeHrefOrSrc(it.URL) {
			fmt.Fprintf(&b, "<li><a href=%q>%s</a></li>", html.EscapeString(it.URL), html.EscapeString(it.Label))
		}
	}
	b.WriteString("</ul></nav></div></header>\n    <main class=\"wp-block-main\">\n")
	fmt.Fprintf(&b, "      <div class=\"wp-block-query-header\"><h1 class=\"wp-block-query-title\">%s</h1><p class=\"wp-entry-excerpt\">%s</p></div>\n      <div class=\"wp-block-post-template\">\n",
		html.EscapeString(siteTitle), html.EscapeString(tagline))
	for _, p := range posts {
		words, mins := CountContentWords(p.Blocks)
		href := "posts/" + url.PathEscape(Slugify(p.Slug)) + "/index.html"
		fmt.Fprintf(&b, "        <article class=\"wp-block-post-card\"><header><h2><a href=%q>%s</a></h2><div class=\"wp-block-post-meta\"><span>%d words &middot; ~%d min read</span></div></header><p>%s</p><footer><a href=%q>Read more<span class=\"screen-reader-text\"> about %s</span> &rarr;</a></footer></article>\n",
			html.EscapeString(href), html.EscapeString(p.Title), words, mins, html.EscapeString(p.Excerpt), html.EscapeString(href), html.EscapeString(p.Title))
	}
	if footerCredit == "" {
		footerCredit = "Powered by RawGo Publishing."
	}
	fmt.Fprintf(&b, "      </div>\n    </main>\n    <footer class=\"wp-block-template-footer\"><div class=\"wp-block-footer-inner\"><span>%s</span><span><a href=\"feed.xml\">RSS</a> &middot; <a href=\"sitemap.xml\">Sitemap</a></span></div></footer>\n  </div>\n</body>\n</html>\n",
		html.EscapeString(footerCredit))
	return b.String()
}

func renderBlockThemeStaticArticleHTML(siteURL, siteTitle, cssRel string, menu []MenuItem, item ContentItem, footerCredit string, extraHead ...string) string {
	var b strings.Builder
	lang := item.Locale
	if lang == "" {
		lang = "en"
	}
	fmt.Fprintf(&b, "<!DOCTYPE html>\n<html lang=%q>\n<head>\n  <meta charset=\"utf-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n", html.EscapeString(lang))
	fmt.Fprintf(&b, "  <title>%s &#8212; %s</title>\n", html.EscapeString(item.Title), html.EscapeString(siteTitle))
	b.WriteString(RenderContentSEOHeadHTML(siteURL, siteTitle, item))
	for _, eh := range extraHead {
		b.WriteString(eh)
	}
	fmt.Fprintf(&b, "  <link rel=\"stylesheet\" href=%q>\n</head>\n", html.EscapeString(cssRel))
	b.WriteString("<body class=\"wp-block-theme-body\">\n  <div class=\"wp-site-blocks\">\n    <header class=\"wp-block-template-header\"><div class=\"wp-block-header-inner\">")
	fmt.Fprintf(&b, "<p class=\"wp-block-site-title\"><a href=%q>%s</a></p><nav class=\"wp-block-navigation\" aria-label=\"Primary navigation\"><ul>", html.EscapeString(siteURL), html.EscapeString(siteTitle))
	for _, it := range menu {
		if IsSafeHrefOrSrc(it.URL) {
			fmt.Fprintf(&b, "<li><a href=%q>%s</a></li>", html.EscapeString(it.URL), html.EscapeString(it.Label))
		}
	}
	b.WriteString("</ul></nav></div></header>\n    <main class=\"wp-block-main\"><article class=\"wp-block-constrained\">\n")
	fmt.Fprintf(&b, "      <header class=\"wp-entry-header\"><h1 class=\"wp-entry-title\">%s</h1>", html.EscapeString(item.Title))
	if item.Excerpt != "" {
		fmt.Fprintf(&b, "<p class=\"wp-entry-excerpt\">%s</p>", html.EscapeString(item.Excerpt))
	}
	b.WriteString("</header>\n      <div class=\"wp-entry-content\">\n")
	b.WriteString(item.RenderedHTML)
	if footerCredit == "" {
		footerCredit = "Powered by RawGo Publishing."
	}
	fmt.Fprintf(&b, "\n      </div>\n    </article></main>\n    <footer class=\"wp-block-template-footer\"><div class=\"wp-block-footer-inner\"><span>%s</span></div></footer>\n  </div>\n</body>\n</html>\n",
		html.EscapeString(footerCredit))
	return b.String()
}

func (p *Panel) publicRelativePermalink(it ContentItem) string {
	switch it.Type {
	case "", "post":
		return "/posts/" + it.Slug
	case "page":
		return "/pages/" + it.Slug
	default:
		p.mu.RLock()
		ct, ok := p.contentTypes[it.Type]
		p.mu.RUnlock()
		if ok {
			return p.formatCustomPublicPermalink(it, ct)
		}
		return "/" + it.Type + "/" + it.Slug
	}
}

func (p *Panel) renderPublicACFThemeBindingsHTML(tid string, item ContentItem, pathHref func(string) string) string {
	groups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:   tid,
		PostType:   item.Type,
		PostStatus: string(item.Status),
		TermIDs:    item.TermIDs,
	})
	if len(groups) == 0 {
		return ""
	}
	var sections []string
	for _, fg := range groups {
		for _, f := range fg.Fields {
			if !f.PublicThemeBinding || len(f.ViewRoles) > 0 {
				continue
			}
			val := item.Fields[f.Name]
			if sec, handled := p.renderV11PublicFieldSectionHTML(context.Background(), tid, item, f, val, pathHref); handled {
				if sec != "" {
					sections = append(sections, sec)
				}
				continue
			}
			if isACFValueEmpty(val) {
				continue
			}
			switch f.Type {
			case ACFRepeater:
				rows := decodeSliceOfMaps(val)
				if len(rows) == 0 {
					continue
				}
				var rb strings.Builder
				fmt.Fprintf(&rb, `<section class="wp-acf-binding"><h2 class="wp-acf-heading">%s</h2><dl>`, html.EscapeString(f.Label))
				for _, r := range rows {
					var parts []string
					for _, sf := range f.SubFields {
						if sv := strOrEmpty(r[sf.Name]); sv != "" {
							parts = append(parts, fmt.Sprintf("<strong>%s:</strong> %s", html.EscapeString(sf.Label), html.EscapeString(sv)))
						}
					}
					if len(parts) > 0 {
						rb.WriteString(`<div>` + strings.Join(parts, " &middot; ") + `</div>`)
					}
				}
				rb.WriteString(`</dl></section>`)
				sections = append(sections, rb.String())
			case ACFFlexibleContent:
				blocks := decodeSliceOfMaps(val)
				if len(blocks) == 0 {
					continue
				}
				layMap := make(map[string]ACFFlexibleLayout, len(f.Layouts))
				for _, l := range f.Layouts {
					layMap[l.Name] = l
				}
				var fb strings.Builder
				fmt.Fprintf(&fb, `<section class="wp-acf-binding"><h2 class="wp-acf-heading">%s</h2>`, html.EscapeString(f.Label))
				for _, blk := range blocks {
					lName := normalizeFieldName(strOrEmpty(blk["acf_fc_layout"]))
					lay, ok := layMap[lName]
					if !ok {
						continue
					}
					fmt.Fprintf(&fb, `<aside class="rg-callout"><strong>%s</strong>`, html.EscapeString(lay.Label))
					for _, sf := range lay.SubFields {
						if sv := strOrEmpty(blk[sf.Name]); sv != "" {
							fmt.Fprintf(&fb, `<p>%s</p>`, html.EscapeString(sv))
						}
					}
					fb.WriteString(`</aside>`)
				}
				fb.WriteString(`</section>`)
				sections = append(sections, fb.String())
			case ACFRelationship:
				ids := decodeStringSlice(val)
				var links []string
				for _, id := range ids {
					if target, ok := p.lookupVisiblePublishedByID(tid, id, nil); ok {
						links = append(links, fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(pathHref(p.publicRelativePermalink(target))), html.EscapeString(target.Title)))
					}
				}
				if len(links) > 0 {
					sections = append(sections, fmt.Sprintf(`<section class="wp-acf-binding"><strong>%s:</strong> %s</section>`, html.EscapeString(f.Label), strings.Join(links, ", ")))
				}
			case ACFLink:
				lnk := decodeACFLink(val)
				if lnk.URL != "" && IsSafeHrefOrSrc(lnk.URL) {
					lbl := lnk.Title
					if lbl == "" {
						lbl = lnk.URL
					}
					sections = append(sections, fmt.Sprintf(`<p class="wp-acf-binding"><a class="wp-site-btn" href="%s">%s</a></p>`, html.EscapeString(lnk.URL), html.EscapeString(lbl)))
				}
			default:
				sections = append(sections, fmt.Sprintf(`<p class="wp-acf-binding"><strong>%s:</strong> %s</p>`, html.EscapeString(f.Label), html.EscapeString(strOrEmpty(val))))
			}
		}
	}
	if len(sections) == 0 {
		return ""
	}
	return `<div class="wp-acf-bindings-wrap">` + strings.Join(sections, "\n") + `</div>`
}
