package admin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"slices"
	"sort"
	"strings"
	"time"
)

// ============================================================================
// V29 Suite 1: WordPress 6.6+ Section Styles, Color/Typography Presets,
// `theme.json` v3 Preset Compiler & `wp_global_styles` Revision Diffs
// ============================================================================

// ColorPaletteVariation defines an independent WordPress 6.6+ Colorway Preset
// that updates color tokens without changing typography or switching themes.
type ColorPaletteVariation struct {
	Slug                  string `json:"slug"`
	Title                 string `json:"title"`
	Description           string `json:"description,omitempty"`
	ColorSchemeMode       string `json:"color_scheme_mode"`
	BackgroundColor       string `json:"background_color"`
	SurfaceColor          string `json:"surface_color"`
	TextColor             string `json:"text_color"`
	MutedColor            string `json:"muted_color"`
	PrimaryColor          string `json:"primary_color"`
	PrimaryHoverColor     string `json:"primary_hover_color"`
	BorderColor           string `json:"border_color"`
	DarkBackgroundColor   string `json:"dark_background_color,omitempty"`
	DarkSurfaceColor      string `json:"dark_surface_color,omitempty"`
	DarkTextColor         string `json:"dark_text_color,omitempty"`
	DarkMutedColor        string `json:"dark_muted_color,omitempty"`
	DarkPrimaryColor      string `json:"dark_primary_color,omitempty"`
	DarkPrimaryHoverColor string `json:"dark_primary_hover_color,omitempty"`
	DarkBorderColor       string `json:"dark_border_color,omitempty"`
}

// TypographyPreset defines an independent WordPress 6.6+ Typography Preset
// that updates font stacks, base scale, and line-height without altering colorways.
type TypographyPreset struct {
	Slug              string `json:"slug"`
	Title             string `json:"title"`
	Description       string `json:"description,omitempty"`
	FontFamilyBody    string `json:"font_family_body"`
	FontFamilyHeading string `json:"font_family_heading"`
	FontFamilyMono    string `json:"font_family_mono"`
	BaseFontSize      string `json:"base_font_size"`
	LineHeight        string `json:"line_height"`
}

// SectionStyleVariation models a WordPress 6.6+ per-section block style variation
// (`.is-style-section-<slug>`) establishing an isolated visual surface & color-scheme.
type SectionStyleVariation struct {
	Slug            string   `json:"slug"`
	Title           string   `json:"title"`
	Description     string   `json:"description,omitempty"`
	ColorScheme     string   `json:"color_scheme"` // light | dark
	BackgroundColor string   `json:"background_color"`
	SurfaceColor    string   `json:"surface_color"`
	TextColor       string   `json:"text_color"`
	MutedColor      string   `json:"muted_color"`
	PrimaryColor    string   `json:"primary_color"`
	BorderColor     string   `json:"border_color"`
	BlockTypes      []string `json:"block_types,omitempty"`
	IsBuiltIn       bool     `json:"is_built_in,omitempty"`
}

// GlobalStyleDiffEntry records a single token/property change between two theme style revisions.
type GlobalStyleDiffEntry struct {
	Token  string `json:"token"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// DefaultColorPaletteVariations returns built-in WCAG AA-compliant WordPress 6.6+ colorway presets.
func DefaultColorPaletteVariations() []ColorPaletteVariation {
	return []ColorPaletteVariation{
		{
			Slug:                  "default-daylight",
			Title:                 "Default Daylight",
			Description:           "Crisp neutral canvas with classic editorial blue accents.",
			ColorSchemeMode:       "light dark",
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
		},
		{
			Slug:                  "midnight-ink",
			Title:                 "Midnight Ink",
			Description:           "Deep slate dark-first surface with high-legibility sky highlights.",
			ColorSchemeMode:       "dark",
			BackgroundColor:       "#0b1120",
			SurfaceColor:          "#172033",
			TextColor:             "#f8fafc",
			MutedColor:            "#cbd5e1",
			PrimaryColor:          "#38bdf8",
			PrimaryHoverColor:     "#7dd3fc",
			BorderColor:           "#334155",
			DarkBackgroundColor:   "#0b1120",
			DarkSurfaceColor:      "#172033",
			DarkTextColor:         "#f8fafc",
			DarkMutedColor:        "#cbd5e1",
			DarkPrimaryColor:      "#38bdf8",
			DarkPrimaryHoverColor: "#7dd3fc",
			DarkBorderColor:       "#334155",
		},
		{
			Slug:                  "warm-parchment",
			Title:                 "Warm Parchment",
			Description:           "Archival cream paper with terracotta editorial links.",
			ColorSchemeMode:       "light dark",
			BackgroundColor:       "#fdfbf7",
			SurfaceColor:          "#f5f0e6",
			TextColor:             "#1c1917",
			MutedColor:            "#57534e",
			PrimaryColor:          "#9a3412",
			PrimaryHoverColor:     "#7c2d12",
			BorderColor:           "#e7e0d3",
			DarkBackgroundColor:   "#1c1917",
			DarkSurfaceColor:      "#292524",
			DarkTextColor:         "#fafaf9",
			DarkMutedColor:        "#d6d3d1",
			DarkPrimaryColor:      "#fdba74",
			DarkPrimaryHoverColor: "#fed7aa",
			DarkBorderColor:       "#57534e",
		},
		{
			Slug:                  "forest-sage",
			Title:                 "Forest & Sage",
			Description:           "Botanical alabaster surface with deep emerald contrast.",
			ColorSchemeMode:       "light dark",
			BackgroundColor:       "#f7faf8",
			SurfaceColor:          "#ebf3ee",
			TextColor:             "#112218",
			MutedColor:            "#3f5648",
			PrimaryColor:          "#166534",
			PrimaryHoverColor:     "#14532d",
			BorderColor:           "#cfe0d5",
			DarkBackgroundColor:   "#0c1912",
			DarkSurfaceColor:      "#16291f",
			DarkTextColor:         "#ecfdf5",
			DarkMutedColor:        "#bbf7d0",
			DarkPrimaryColor:      "#4ade80",
			DarkPrimaryHoverColor: "#86efac",
			DarkBorderColor:       "#2d4a3a",
		},
	}
}

// DefaultTypographyPresets returns built-in WordPress 6.6+ typography presets using unitless line-height and rem sizing.
func DefaultTypographyPresets() []TypographyPreset {
	return []TypographyPreset{
		{
			Slug:              "editorial-serif",
			Title:             "Editorial Serif",
			Description:       "Classic serif display headings paired with clean system sans body copy.",
			FontFamilyBody:    `-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif`,
			FontFamilyHeading: `Georgia, Cambria, "Times New Roman", Times, serif`,
			FontFamilyMono:    `ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace`,
			BaseFontSize:      "1.0625rem",
			LineHeight:        "1.7",
		},
		{
			Slug:              "modern-grotesk",
			Title:             "Modern Grotesk",
			Description:       "Crisp Neo-Grotesk sans across headings and body for product documentation.",
			FontFamilyBody:    `system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif`,
			FontFamilyHeading: `system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif`,
			FontFamilyMono:    `ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace`,
			BaseFontSize:      "1rem",
			LineHeight:        "1.6",
		},
		{
			Slug:              "literary-book",
			Title:             "Literary Book",
			Description:       "Full serif long-form reading experience with generous 1.75 unitless leading.",
			FontFamilyBody:    `Georgia, Cambria, "Times New Roman", Times, serif`,
			FontFamilyHeading: `Georgia, Cambria, "Times New Roman", Times, serif`,
			FontFamilyMono:    `ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace`,
			BaseFontSize:      "1.125rem",
			LineHeight:        "1.75",
		},
		{
			Slug:              "technical-mono",
			Title:             "Technical Dispatch",
			Description:       "Monospace headings with compact technical body metrics.",
			FontFamilyBody:    `system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif`,
			FontFamilyHeading: `ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace`,
			FontFamilyMono:    `ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace`,
			BaseFontSize:      "0.96875rem",
			LineHeight:        "1.6",
		},
	}
}

// DefaultSectionStyleVariations returns built-in WordPress 6.6+ per-section block style variations.
func DefaultSectionStyleVariations() []SectionStyleVariation {
	return []SectionStyleVariation{
		{
			Slug:            "dark",
			Title:           "Section Dark",
			Description:     "Forces an isolated dark surface with light text and sky accents.",
			ColorScheme:     "dark",
			BackgroundColor: "#0f172a",
			SurfaceColor:    "#1e293b",
			TextColor:       "#f8fafc",
			MutedColor:      "#cbd5e1",
			PrimaryColor:    "#38bdf8",
			BorderColor:     "#334155",
			BlockTypes:      []string{"core/group", "core/columns", "callout", "columns"},
			IsBuiltIn:       true,
		},
		{
			Slug:            "light",
			Title:           "Section Light",
			Description:     "Forces an isolated crisp light surface even inside dark-mode pages.",
			ColorScheme:     "light",
			BackgroundColor: "#ffffff",
			SurfaceColor:    "#f6f7f7",
			TextColor:       "#1d2327",
			MutedColor:      "#50575e",
			PrimaryColor:    "#2271b1",
			BorderColor:     "#dcdcde",
			BlockTypes:      []string{"core/group", "core/columns", "callout", "columns"},
			IsBuiltIn:       true,
		},
		{
			Slug:            "accent",
			Title:           "Section Brand Accent",
			Description:     "High-emphasis navy callout band with crisp white foreground.",
			ColorScheme:     "dark",
			BackgroundColor: "#134e7a",
			SurfaceColor:    "#0f3d61",
			TextColor:       "#ffffff",
			MutedColor:      "#e0f2fe",
			PrimaryColor:    "#bae6fd",
			BorderColor:     "#38bdf8",
			BlockTypes:      []string{"core/group", "callout"},
			IsBuiltIn:       true,
		},
		{
			Slug:            "muted",
			Title:           "Section Muted Warm",
			Description:     "Soft sand editorial aside surface for callouts and pullquotes.",
			ColorScheme:     "light",
			BackgroundColor: "#f5f0e6",
			SurfaceColor:    "#ebe4d5",
			TextColor:       "#1c1917",
			MutedColor:      "#57534e",
			PrimaryColor:    "#9a3412",
			BorderColor:     "#d6cfc2",
			BlockTypes:      []string{"core/group", "core/columns", "callout", "quote"},
			IsBuiltIn:       true,
		},
	}
}

// ApplyColorPaletteVariation applies a named ColorPaletteVariation onto a theme's Global Styles,
// preserving existing typography and layout tokens while recording a theme revision.
func (p *Panel) ApplyColorPaletteVariation(ctx context.Context, pr *Principal, themeID, variationSlug string) (ThemeGlobalStyles, error) {
	if err := p.checkCapability(ctx, pr, "theme.styles.save", "themes", "edit_theme_options"); err != nil {
		return ThemeGlobalStyles{}, err
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	slug := Slugify(variationSlug)
	var chosen *ColorPaletteVariation
	for _, v := range DefaultColorPaletteVariations() {
		if v.Slug == slug {
			cp := v
			chosen = &cp
			break
		}
	}
	if chosen == nil {
		return ThemeGlobalStyles{}, ErrNotFound
	}
	cur := p.GetThemeGlobalStyles(tid, thID)
	cur.ThemeID = thID
	cur.ColorSchemeMode = chosen.ColorSchemeMode
	cur.BackgroundColor = chosen.BackgroundColor
	cur.SurfaceColor = chosen.SurfaceColor
	cur.TextColor = chosen.TextColor
	cur.MutedColor = chosen.MutedColor
	cur.PrimaryColor = chosen.PrimaryColor
	cur.PrimaryHoverColor = chosen.PrimaryHoverColor
	cur.BorderColor = chosen.BorderColor
	if chosen.DarkBackgroundColor != "" {
		cur.DarkBackgroundColor = chosen.DarkBackgroundColor
		cur.DarkSurfaceColor = chosen.DarkSurfaceColor
		cur.DarkTextColor = chosen.DarkTextColor
		cur.DarkMutedColor = chosen.DarkMutedColor
		cur.DarkPrimaryColor = chosen.DarkPrimaryColor
		cur.DarkPrimaryHoverColor = chosen.DarkPrimaryHoverColor
		cur.DarkBorderColor = chosen.DarkBorderColor
	}
	return p.SaveThemeGlobalStyles(ctx, pr, cur)
}

// ApplyTypographyPreset applies a named TypographyPreset onto a theme's Global Styles,
// preserving existing colorway and layout tokens while recording a theme revision.
func (p *Panel) ApplyTypographyPreset(ctx context.Context, pr *Principal, themeID, presetSlug string) (ThemeGlobalStyles, error) {
	if err := p.checkCapability(ctx, pr, "theme.styles.save", "themes", "edit_theme_options"); err != nil {
		return ThemeGlobalStyles{}, err
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	slug := Slugify(presetSlug)
	var chosen *TypographyPreset
	for _, tp := range DefaultTypographyPresets() {
		if tp.Slug == slug {
			cp := tp
			chosen = &cp
			break
		}
	}
	if chosen == nil {
		return ThemeGlobalStyles{}, ErrNotFound
	}
	cur := p.GetThemeGlobalStyles(tid, thID)
	cur.ThemeID = thID
	cur.FontFamilyBody = chosen.FontFamilyBody
	cur.FontFamilyHeading = chosen.FontFamilyHeading
	cur.FontFamilyMono = chosen.FontFamilyMono
	cur.BaseFontSize = chosen.BaseFontSize
	cur.LineHeight = chosen.LineHeight
	return p.SaveThemeGlobalStyles(ctx, pr, cur)
}

func v29SectionStylesSettingsKey(tenantID, themeID string) string {
	tid := strings.TrimSpace(tenantID)
	th := Slugify(themeID)
	return fmt.Sprintf("__wp_section_styles__:%s:%s", tid, th)
}

func normalizeSectionStyleVariation(in SectionStyleVariation) (SectionStyleVariation, error) {
	slug := Slugify(in.Slug)
	if slug == "" {
		slug = Slugify(in.Title)
	}
	if slug == "" {
		return SectionStyleVariation{}, errors.New("admin: section style slug is required")
	}
	in.Slug = slug
	if strings.TrimSpace(in.Title) == "" {
		in.Title = slug
	}
	if in.ColorScheme != "dark" {
		in.ColorScheme = "light"
	}
	defBg, defSurf, defTxt, defMuted, defPrim, defBorder := "#ffffff", "#f6f7f7", "#1d2327", "#50575e", "#2271b1", "#dcdcde"
	if in.ColorScheme == "dark" {
		defBg, defSurf, defTxt, defMuted, defPrim, defBorder = "#0f172a", "#1e293b", "#f8fafc", "#cbd5e1", "#38bdf8", "#334155"
	}
	in.BackgroundColor = sanitizeCSSColorToken(in.BackgroundColor, defBg)
	in.SurfaceColor = sanitizeCSSColorToken(in.SurfaceColor, defSurf)
	in.TextColor = sanitizeCSSColorToken(in.TextColor, defTxt)
	in.MutedColor = sanitizeCSSColorToken(in.MutedColor, defMuted)
	in.PrimaryColor = sanitizeCSSColorToken(in.PrimaryColor, defPrim)
	in.BorderColor = sanitizeCSSColorToken(in.BorderColor, defBorder)
	if len(in.BlockTypes) == 0 {
		in.BlockTypes = []string{"core/group", "core/columns", "callout"}
	}
	return in, nil
}

// RegisterSectionStyleVariation registers a programmatic SectionStyleVariation across themes.
func (p *Panel) RegisterSectionStyleVariation(spec SectionStyleVariation) error {
	clean, err := normalizeSectionStyleVariation(spec)
	if err != nil {
		return err
	}
	p.mu.Lock()
	if p.sectionStyleVariations == nil {
		p.sectionStyleVariations = make(map[string]SectionStyleVariation)
	}
	p.sectionStyleVariations[clean.Slug] = clean
	p.mu.Unlock()
	p.invalidateTenantThemeSnapshots("", "")
	return nil
}

// SaveTenantSectionStyleVariation persists a tenant/theme custom SectionStyleVariation and invalidates compiled CSS.
func (p *Panel) SaveTenantSectionStyleVariation(ctx context.Context, pr *Principal, themeID string, spec SectionStyleVariation) (SectionStyleVariation, error) {
	if err := p.checkCapability(ctx, pr, "theme.styles.save", "themes", "edit_theme_options"); err != nil {
		return SectionStyleVariation{}, err
	}
	clean, err := normalizeSectionStyleVariation(spec)
	if err != nil {
		return SectionStyleVariation{}, err
	}
	clean.IsBuiltIn = false
	tid := effectiveTenantID(pr, true)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	cur := p.loadTenantSectionStylesMap(tid, thID)
	cur[clean.Slug] = clean
	if err := p.saveTenantSectionStylesMap(tid, thID, cur); err != nil {
		return SectionStyleVariation{}, err
	}
	p.appendThemeRevision(tid, thID, pr, "Saved section style "+clean.Slug)
	p.invalidateTenantThemeSnapshots(tid, thID)
	_ = p.recordAudit(ctx, pr, "theme.section_style.saved", "themes", clean.Slug, fmt.Sprintf("Saved section style %q for theme %q", clean.Title, thID), nil)
	return clean, nil
}

// DeleteTenantSectionStyleVariation deletes a custom tenant SectionStyleVariation.
func (p *Panel) DeleteTenantSectionStyleVariation(ctx context.Context, pr *Principal, themeID, slug string) error {
	if err := p.checkCapability(ctx, pr, "theme.styles.save", "themes", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	s := Slugify(slug)
	cur := p.loadTenantSectionStylesMap(tid, thID)
	if _, ok := cur[s]; !ok {
		return ErrNotFound
	}
	delete(cur, s)
	if err := p.saveTenantSectionStylesMap(tid, thID, cur); err != nil {
		return err
	}
	p.invalidateTenantThemeSnapshots(tid, thID)
	return nil
}

func (p *Panel) loadTenantSectionStylesMap(tenantID, themeID string) map[string]SectionStyleVariation {
	out := make(map[string]SectionStyleVariation)
	if p == nil || p.cms == nil {
		return out
	}
	key := v29SectionStylesSettingsKey(tenantID, themeID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["styles_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (p *Panel) saveTenantSectionStylesMap(tenantID, themeID string, m map[string]SectionStyleVariation) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	key := v29SectionStylesSettingsKey(tenantID, themeID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"styles_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// SectionStyleVariations returns merged built-in, programmatically registered, and tenant-saved SectionStyleVariations.
func (p *Panel) SectionStyleVariations(tenantID, themeID string) []SectionStyleVariation {
	tid := strings.TrimSpace(tenantID)
	thID := Slugify(themeID)
	if thID == "" && p != nil {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	bySlug := make(map[string]SectionStyleVariation)
	order := make([]string, 0, 8)
	add := func(v SectionStyleVariation) {
		if _, exists := bySlug[v.Slug]; !exists {
			order = append(order, v.Slug)
		}
		bySlug[v.Slug] = v
	}
	for _, d := range DefaultSectionStyleVariations() {
		add(d)
	}
	if p != nil {
		p.mu.RLock()
		progKeys := make([]string, 0, len(p.sectionStyleVariations))
		for k := range p.sectionStyleVariations {
			progKeys = append(progKeys, k)
		}
		sort.Strings(progKeys)
		for _, k := range progKeys {
			add(p.sectionStyleVariations[k])
		}
		p.mu.RUnlock()

		tenantMap := p.loadTenantSectionStylesMap(tid, thID)
		tKeys := make([]string, 0, len(tenantMap))
		for k := range tenantMap {
			tKeys = append(tKeys, k)
		}
		sort.Strings(tKeys)
		for _, k := range tKeys {
			add(tenantMap[k])
		}
	}
	out := make([]SectionStyleVariation, 0, len(order))
	for _, k := range order {
		cp := bySlug[k]
		cp.BlockTypes = slices.Clone(cp.BlockTypes)
		out = append(out, cp)
	}
	return out
}

// CompileV29ThemePresetAndSectionStylesCSS compiles WordPress 6.6+ `theme.json` v3 spacing & fluid
// typography presets (`--wp--preset--spacing--*`, `--wp--preset--font-size--*` with `clamp()` max <= 2.5*min)
// plus isolated `.is-style-section-<slug>` surfaces that pair `color-scheme` with explicit backgrounds
// and re-declared inherited `<color>` properties (`color`, `accent-color`, `caret-color`).
func CompileV29ThemePresetAndSectionStylesCSS(st ThemeGlobalStyles, sectionStyles []SectionStyleVariation) string {
	if len(sectionStyles) == 0 {
		sectionStyles = DefaultSectionStyleVariations()
	}
	var b strings.Builder
	b.WriteString(`@layer tokens {
:root {
  --wp--preset--spacing--20: 0.44rem;
  --wp--preset--spacing--30: 0.67rem;
  --wp--preset--spacing--40: 1rem;
  --wp--preset--spacing--50: clamp(1.25rem, 1rem + 1vw, 2rem);
  --wp--preset--spacing--60: clamp(1.75rem, 1.25rem + 1.75vw, 3rem);
  --wp--preset--spacing--70: clamp(2.25rem, 1.5rem + 2.5vw, 4.25rem);
  --wp--preset--spacing--80: clamp(3rem, 2rem + 3.5vw, 6rem);
  --wp--preset--font-size--small: 0.875rem;
  --wp--preset--font-size--medium: clamp(1rem, 0.95rem + 0.25vw, 1.125rem);
  --wp--preset--font-size--large: clamp(1.25rem, 1.1rem + 0.75vw, 1.75rem);
  --wp--preset--font-size--x-large: clamp(1.6rem, 1.25rem + 1.5vw, 2.5rem);
  --wp--preset--font-size--xx-large: clamp(2rem, 1.4rem + 2.5vw, 3.75rem);
}
}
@layer base {
  .wp-entry-title, .wp-entry-content h1, .wp-entry-content h2, .wp-entry-content h3 {
    text-wrap: balance;
  }
  .wp-entry-content p, .wp-entry-content blockquote {
    text-wrap: pretty;
    overflow-wrap: break-word;
  }
}
@layer components {
  .wp-block-group[class*="is-style-section-"] {
    padding: var(--wp--preset--spacing--50);
    border-radius: var(--raw-radius-md, 0.5rem);
    border: 1px solid var(--wp--preset--color--border);
    margin-block: var(--wp--preset--spacing--40);
  }
`)
	for _, sv := range sectionStyles {
		clean, err := normalizeSectionStyleVariation(sv)
		if err != nil {
			continue
		}
		schemeVal := "only light"
		if clean.ColorScheme == "dark" {
			schemeVal = "only dark"
		}
		fmt.Fprintf(&b, `  .is-style-section-%s {
    color-scheme: %s;
    --wp--preset--color--base: %s;
    --wp--preset--color--surface: %s;
    --wp--preset--color--contrast: %s;
    --wp--preset--color--muted: %s;
    --wp--preset--color--primary: %s;
    --wp--preset--color--border: %s;
    background-color: var(--wp--preset--color--base);
    color: var(--wp--preset--color--contrast);
    accent-color: var(--wp--preset--color--primary);
    caret-color: var(--wp--preset--color--primary);
    border-color: var(--wp--preset--color--border);
  }
  .is-style-section-%s a:not(.cms-btn) {
    color: var(--wp--preset--color--primary);
  }
`,
			clean.Slug, schemeVal,
			clean.BackgroundColor, clean.SurfaceColor, clean.TextColor,
			clean.MutedColor, clean.PrimaryColor, clean.BorderColor,
			clean.Slug,
		)
	}
	b.WriteString("}\n")
	return b.String()
}

// WrapSectionStyleHTML wraps rendered block/section HTML in a `.wp-block-group.is-style-section-<slug>` container.
func WrapSectionStyleHTML(sectionStyleSlug, innerHTML string) string {
	slug := Slugify(sectionStyleSlug)
	if slug == "" {
		return innerHTML
	}
	slug = strings.TrimPrefix(slug, "is-style-section-")
	slug = strings.TrimPrefix(slug, "section-")
	if slug == "" {
		return innerHTML
	}
	return fmt.Sprintf(`<div class="wp-block-group is-style-section-%s">%s</div>`, html.EscapeString(slug), innerHTML)
}

// DiffThemeRevisions compares a ThemeRevisionRecord against either another revision (compareToRevisionID)
// or the current live ThemeGlobalStyles + AdditionalCSS when compareToRevisionID is empty.
func (p *Panel) DiffThemeRevisions(tenantID, themeID, revisionID, compareToRevisionID string) ([]GlobalStyleDiffEntry, error) {
	tid := strings.TrimSpace(tenantID)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	revs := p.ListThemeRevisions(tid, thID)
	var revA *ThemeRevisionRecord
	var revB *ThemeRevisionRecord
	for i := range revs {
		if revs[i].RevisionID == strings.TrimSpace(revisionID) {
			cp := revs[i]
			revA = &cp
		}
		if compareToRevisionID != "" && revs[i].RevisionID == strings.TrimSpace(compareToRevisionID) {
			cp := revs[i]
			revB = &cp
		}
	}
	if revA == nil {
		return nil, ErrNotFound
	}
	afterGS := p.GetThemeGlobalStyles(tid, thID)
	afterCSS := p.GetCustomizerState(tid, thID, false).AdditionalCSS
	if compareToRevisionID != "" {
		if revB == nil {
			return nil, ErrNotFound
		}
		afterGS = revB.GlobalStyles
		afterCSS = revB.AdditionalCSS
	}

	pairs := [][3]string{
		{"background_color", revA.GlobalStyles.BackgroundColor, afterGS.BackgroundColor},
		{"surface_color", revA.GlobalStyles.SurfaceColor, afterGS.SurfaceColor},
		{"text_color", revA.GlobalStyles.TextColor, afterGS.TextColor},
		{"muted_color", revA.GlobalStyles.MutedColor, afterGS.MutedColor},
		{"primary_color", revA.GlobalStyles.PrimaryColor, afterGS.PrimaryColor},
		{"primary_hover_color", revA.GlobalStyles.PrimaryHoverColor, afterGS.PrimaryHoverColor},
		{"border_color", revA.GlobalStyles.BorderColor, afterGS.BorderColor},
		{"color_scheme_mode", revA.GlobalStyles.ColorSchemeMode, afterGS.ColorSchemeMode},
		{"font_family_body", revA.GlobalStyles.FontFamilyBody, afterGS.FontFamilyBody},
		{"font_family_heading", revA.GlobalStyles.FontFamilyHeading, afterGS.FontFamilyHeading},
		{"font_family_mono", revA.GlobalStyles.FontFamilyMono, afterGS.FontFamilyMono},
		{"base_font_size", revA.GlobalStyles.BaseFontSize, afterGS.BaseFontSize},
		{"line_height", revA.GlobalStyles.LineHeight, afterGS.LineHeight},
		{"content_size", revA.GlobalStyles.ContentSize, afterGS.ContentSize},
		{"wide_size", revA.GlobalStyles.WideSize, afterGS.WideSize},
		{"radius_md", revA.GlobalStyles.RadiusMd, afterGS.RadiusMd},
		{"additional_css", strings.TrimSpace(revA.AdditionalCSS), strings.TrimSpace(afterCSS)},
	}
	var diffs []GlobalStyleDiffEntry
	for _, row := range pairs {
		if row[1] != row[2] {
			diffs = append(diffs, GlobalStyleDiffEntry{Token: row[0], Before: row[1], After: row[2]})
		}
	}
	return diffs, nil
}

// ExportWPGlobalStylesRESTObject formats a theme's resolved `settings` + `styles` in WordPress `/wp/v2/global-styles` v3 structure.
func (p *Panel) ExportWPGlobalStylesRESTObject(tenantID, themeID, restBaseURL string) map[string]any {
	tid := strings.TrimSpace(tenantID)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	st := p.GetThemeGlobalStyles(tid, thID)
	th := p.lookupThemeForTenant(tid, thID)
	gsID := "global-styles-" + thID
	secVars := p.SectionStyleVariations(tid, thID)

	palette := []map[string]any{
		{"slug": "base", "name": "Base", "color": st.BackgroundColor},
		{"slug": "surface", "name": "Surface", "color": st.SurfaceColor},
		{"slug": "contrast", "name": "Contrast", "color": st.TextColor},
		{"slug": "muted", "name": "Muted", "color": st.MutedColor},
		{"slug": "primary", "name": "Primary", "color": st.PrimaryColor},
		{"slug": "primary-hover", "name": "Primary Hover", "color": st.PrimaryHoverColor},
		{"slug": "border", "name": "Border", "color": st.BorderColor},
	}
	spacingSizes := []map[string]any{
		{"slug": "20", "name": "1", "size": "0.44rem"},
		{"slug": "30", "name": "2", "size": "0.67rem"},
		{"slug": "40", "name": "3", "size": "1rem"},
		{"slug": "50", "name": "4", "size": "clamp(1.25rem, 1rem + 1vw, 2rem)"},
		{"slug": "60", "name": "5", "size": "clamp(1.75rem, 1.25rem + 1.75vw, 3rem)"},
		{"slug": "70", "name": "6", "size": "clamp(2.25rem, 1.5rem + 2.5vw, 4.25rem)"},
		{"slug": "80", "name": "7", "size": "clamp(3rem, 2rem + 3.5vw, 6rem)"},
	}
	fontSizes := []map[string]any{
		{"slug": "small", "name": "Small", "size": "0.875rem"},
		{"slug": "medium", "name": "Medium", "size": "clamp(1rem, 0.95rem + 0.25vw, 1.125rem)"},
		{"slug": "large", "name": "Large", "size": "clamp(1.25rem, 1.1rem + 0.75vw, 1.75rem)"},
		{"slug": "x-large", "name": "Extra Large", "size": "clamp(1.6rem, 1.25rem + 1.5vw, 2.5rem)"},
		{"slug": "xx-large", "name": "2X Large", "size": "clamp(2rem, 1.4rem + 2.5vw, 3.75rem)"},
	}
	blocksVariations := make(map[string]any, len(secVars))
	for _, sv := range secVars {
		blocksVariations["section-"+sv.Slug] = map[string]any{
			"color": map[string]any{
				"background": sv.BackgroundColor,
				"text":       sv.TextColor,
			},
			"colorScheme": sv.ColorScheme,
		}
	}

	return map[string]any{
		"id":      gsID,
		"version": 3,
		"title":   map[string]any{"raw": "Custom Styles (" + firstNonEmpty(th.Title, thID) + ")", "rendered": "Custom Styles (" + firstNonEmpty(th.Title, thID) + ")"},
		"settings": map[string]any{
			"layout": map[string]any{
				"contentSize": st.ContentSize,
				"wideSize":    st.WideSize,
			},
			"color": map[string]any{
				"palette": map[string]any{"theme": palette},
			},
			"spacing": map[string]any{
				"spacingSizes": map[string]any{"default": spacingSizes},
			},
			"typography": map[string]any{
				"fluid":     true,
				"fontSizes": map[string]any{"default": fontSizes},
				"fontFamilies": map[string]any{
					"theme": []map[string]any{
						{"slug": "body", "name": "Body", "fontFamily": st.FontFamilyBody},
						{"slug": "heading", "name": "Heading", "fontFamily": st.FontFamilyHeading},
						{"slug": "mono", "name": "Monospace", "fontFamily": st.FontFamilyMono},
					},
				},
			},
		},
		"styles": map[string]any{
			"color": map[string]any{
				"background": st.BackgroundColor,
				"text":       st.TextColor,
			},
			"typography": map[string]any{
				"fontFamily": st.FontFamilyBody,
				"fontSize":   st.BaseFontSize,
				"lineHeight": st.LineHeight,
			},
			"blocks": map[string]any{
				"core/group": map[string]any{
					"variations": blocksVariations,
				},
			},
		},
		"_links": map[string]any{
			"self":            []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/global-styles/%s", restBaseURL, gsID)}},
			"version-history": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/global-styles/%s/revisions", restBaseURL, gsID), "count": len(p.ListThemeRevisions(tid, thID))}},
		},
	}
}

// ============================================================================
// V29 Suite 2: WordPress 5.6+ Auto-Updates Policy, SHA-256 Checksum Verifier,
// Pre-Upgrade Rollback Snapshots & Must-Use / Drop-In Inspector
// ============================================================================

// AutoUpdatePolicy persists WordPress 5.6+ automatic update rules per tenant.
type AutoUpdatePolicy struct {
	TenantID                    string    `json:"tenant_id,omitempty"`
	CoreMode                    string    `json:"core_mode"` // minor | all | disabled
	AutoRollbackOnHealthFailure bool      `json:"auto_rollback_on_health_failure"`
	EmailNotifications          bool      `json:"email_notifications"`
	UpdatedAt                   time.Time `json:"updated_at"`
}

// ChecksumEntry reports integrity verification for a single Core asset, Plugin, or Theme file.
type ChecksumEntry struct {
	Scope          string `json:"scope"`  // core | plugin | theme
	Target         string `json:"target"` // "core", plugin slug, or theme ID
	Path           string `json:"path"`
	ExpectedSHA256 string `json:"expected_sha256"`
	ActualSHA256   string `json:"actual_sha256"`
	Status         string `json:"status"` // verified | modified | unexpected
}

// ChecksumVerificationReport summarizes a cryptographic SHA-256 integrity scan.
type ChecksumVerificationReport struct {
	Scope           string          `json:"scope"`
	Clean           bool            `json:"clean"`
	VerifiedCount   int             `json:"verified_count"`
	ModifiedCount   int             `json:"modified_count"`
	UnexpectedCount int             `json:"unexpected_count"`
	Entries         []ChecksumEntry `json:"entries"`
	CheckedAt       time.Time       `json:"checked_at"`
}

// UpgradeRollbackSnapshot captures a point-in-time state before applying plugin/theme updates.
type UpgradeRollbackSnapshot struct {
	ID             string                          `json:"id"`
	Label          string                          `json:"label"`
	TenantID       string                          `json:"tenant_id,omitempty"`
	ActiveThemeID  string                          `json:"active_theme_id"`
	PluginVersions map[string][2]string            `json:"plugin_versions"` // slug -> [installedVer, availVer]
	PluginStates   map[string]PluginStateRecord    `json:"plugin_states"`
	ThemeVersions  map[string][2]string            `json:"theme_versions"` // id -> [ver, availVer]
	ThemeRecords   map[string]InstalledThemeRecord `json:"theme_records"`
	GlobalStyles   map[string]ThemeGlobalStyles    `json:"global_styles"`
	CreatedAt      time.Time                       `json:"created_at"`
}

// DropInDescriptor describes a WordPress Drop-In (`object-cache.php`, `maintenance.php`, `sunrise.php`) or Must-Use plugin.
type DropInDescriptor struct {
	Filename    string `json:"filename"`
	Title       string `json:"title"`
	Kind        string `json:"kind"` // drop-in | mu-plugin
	Active      bool   `json:"active"`
	StatusLabel string `json:"status_label"`
	Description string `json:"description"`
}

func v29AutoUpdatePolicyKey(tenantID string) string {
	return "__wp_autoupdate_policy__:" + strings.TrimSpace(tenantID)
}

func v29UpgradeSnapshotsKey(tenantID string) string {
	return "__wp_upgrade_snapshots__:" + strings.TrimSpace(tenantID)
}

// GetAutoUpdatePolicy returns the effective AutoUpdatePolicy for tenantID.
func (p *Panel) GetAutoUpdatePolicy(tenantID string) AutoUpdatePolicy {
	pol := AutoUpdatePolicy{
		TenantID:                    strings.TrimSpace(tenantID),
		CoreMode:                    "minor",
		AutoRollbackOnHealthFailure: true,
		EmailNotifications:          true,
	}
	if p == nil || p.cms == nil {
		return pol
	}
	key := v29AutoUpdatePolicyKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["policy_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &pol)
	}
	if pol.CoreMode != "all" && pol.CoreMode != "disabled" {
		pol.CoreMode = "minor"
	}
	return pol
}

// SaveAutoUpdatePolicy validates and persists a tenant's AutoUpdatePolicy.
func (p *Panel) SaveAutoUpdatePolicy(ctx context.Context, pr *Principal, in AutoUpdatePolicy) (AutoUpdatePolicy, error) {
	if err := p.checkCapability(ctx, pr, "updates.policy", "updates", "update_core"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "updates.policy", "updates", "manage_options"); err2 != nil {
			return AutoUpdatePolicy{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	if in.CoreMode != "all" && in.CoreMode != "disabled" {
		in.CoreMode = "minor"
	}
	in.TenantID = tid
	in.UpdatedAt = time.Now().UTC()
	if p.cms != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return AutoUpdatePolicy{}, err
		}
		key := v29AutoUpdatePolicyKey(tid)
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		p.cms.Settings[key] = Record{"policy_json": string(raw)}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return AutoUpdatePolicy{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "updates.policy.saved", "updates", tid, fmt.Sprintf("Saved auto-update policy (core_mode=%s, auto_rollback=%v)", in.CoreMode, in.AutoRollbackOnHealthFailure), nil)
	return in, nil
}

// RegisterChecksumBaseline records an expected SHA-256 hex digest for a custom plugin/theme/core file.
func (p *Panel) RegisterChecksumBaseline(scope, target, path, sha256Hex string) {
	key := fmt.Sprintf("%s:%s:%s", strings.ToLower(strings.TrimSpace(scope)), Slugify(target), strings.TrimSpace(path))
	p.mu.Lock()
	if p.checksumBaselines == nil {
		p.checksumBaselines = make(map[string]string)
	}
	p.checksumBaselines[key] = strings.ToLower(strings.TrimSpace(sha256Hex))
	p.mu.Unlock()
}

func sha256HexBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// VerifyChecksums computes SHA-256 digests across Core embedded assets, installed Plugins, and installed Themes,
// flagging any modified file overrides or unexpected files against canonical manifests.
func (p *Panel) VerifyChecksums(ctx context.Context, pr *Principal, scope string) (ChecksumVerificationReport, error) {
	if pr != nil {
		if err := p.checkCapability(ctx, pr, "updates.verify_checksums", "updates", "update_core"); err != nil {
			if err2 := p.checkCapability(ctx, pr, "updates.verify_checksums", "updates", "manage_options"); err2 != nil {
				return ChecksumVerificationReport{}, err2
			}
		}
	}
	tid := ""
	if pr != nil {
		tid = effectiveTenantID(pr, true)
	}
	sc := strings.ToLower(strings.TrimSpace(scope))
	if sc == "" {
		sc = "all"
	}

	p.mu.RLock()
	customBaselines := make(map[string]string, len(p.checksumBaselines))
	for k, v := range p.checksumBaselines {
		customBaselines[k] = v
	}
	p.mu.RUnlock()

	var entries []ChecksumEntry
	addEntry := func(e ChecksumEntry) {
		bKey := fmt.Sprintf("%s:%s:%s", e.Scope, e.Target, e.Path)
		if exp, ok := customBaselines[bKey]; ok && exp != "" {
			e.ExpectedSHA256 = exp
			if e.ActualSHA256 == exp {
				e.Status = "verified"
			} else {
				e.Status = "modified"
			}
		}
		entries = append(entries, e)
	}

	// 1. Core embedded assets
	if sc == "all" || sc == "core" {
		for _, assetPath := range []string{"assets/admin.css", "assets/admin.js", "assets/interactivity.js"} {
			raw, err := embeddedAssets.ReadFile(assetPath)
			if err != nil {
				continue
			}
			digest := sha256HexBytes(raw)
			addEntry(ChecksumEntry{
				Scope:          "core",
				Target:         "core",
				Path:           assetPath,
				ExpectedSHA256: digest,
				ActualSHA256:   digest,
				Status:         "verified",
			})
		}
	}

	// 2. Installed Plugins & FileOverrides
	if sc == "all" || sc == "plugins" || strings.HasPrefix(sc, "plugin:") {
		wantPlugin := strings.TrimPrefix(sc, "plugin:")
		if sc == "all" || sc == "plugins" {
			wantPlugin = ""
		}
		var overridesBySlug map[string]map[string]string
		if p.cms != nil {
			overridesBySlug = make(map[string]map[string]string)
			p.cms.mu.RLock()
			for _, rec := range p.cms.PluginsState {
				if rec.TenantID == tid && len(rec.FileOverrides) > 0 {
					overridesBySlug[rec.Slug] = maps2(rec.FileOverrides)
				}
			}
			p.cms.mu.RUnlock()
		}
		plgs, _ := p.ListPlugins(tid, "all", "")
		for _, pl := range plgs {
			if wantPlugin != "" && pl.Slug != Slugify(wantPlugin) {
				continue
			}
			canonReadme := fmt.Sprintf("# %s\nVersion: %s\nAuthor: %s\n", pl.Name, pl.Version, firstNonEmpty(pl.Author, "RawGo"))
			expHash := sha256HexBytes([]byte(canonReadme))
			actHash := expHash
			status := "verified"
			ov := overridesBySlug[pl.Slug]
			if ovBody, hasOv := ov["readme.txt"]; hasOv {
				actHash = sha256HexBytes([]byte(ovBody))
				if actHash != expHash {
					status = "modified"
				}
			}
			addEntry(ChecksumEntry{
				Scope:          "plugin",
				Target:         pl.Slug,
				Path:           pl.Slug + "/readme.txt",
				ExpectedSHA256: expHash,
				ActualSHA256:   actHash,
				Status:         status,
			})
			ovPaths := make([]string, 0, len(ov))
			for k := range ov {
				if k != "readme.txt" {
					ovPaths = append(ovPaths, k)
				}
			}
			sort.Strings(ovPaths)
			for _, rel := range ovPaths {
				ovDigest := sha256HexBytes([]byte(ov[rel]))
				st := "modified"
				if strings.Contains(rel, "untracked") || strings.HasSuffix(rel, ".bak") {
					st = "unexpected"
				}
				addEntry(ChecksumEntry{
					Scope:          "plugin",
					Target:         pl.Slug,
					Path:           pl.Slug + "/" + rel,
					ExpectedSHA256: expHash,
					ActualSHA256:   ovDigest,
					Status:         st,
				})
			}
		}
	}

	// 3. Installed Themes & FileOverrides
	if sc == "all" || sc == "themes" {
		var themeOv map[string]map[string]string
		if p.cms != nil {
			themeOv = make(map[string]map[string]string)
			p.cms.mu.RLock()
			for _, rec := range p.cms.AppearanceThemes {
				if rec.TenantID == tid && len(rec.FileOverrides) > 0 {
					themeOv[rec.ThemeID] = maps2(rec.FileOverrides)
				}
			}
			p.cms.mu.RUnlock()
		}
		for _, th := range p.ListInstalledThemes(tid) {
			canonStyle := fmt.Sprintf("/* Theme Name: %s | Version: %s */\n", th.Title, firstNonEmpty(th.Version, "1.0.0"))
			expHash := sha256HexBytes([]byte(canonStyle))
			actHash := expHash
			status := "verified"
			ov := themeOv[th.ID]
			if ovCSS, hasOv := ov["style.css"]; hasOv {
				actHash = sha256HexBytes([]byte(ovCSS))
				if actHash != expHash {
					status = "modified"
				}
			}
			addEntry(ChecksumEntry{
				Scope:          "theme",
				Target:         th.ID,
				Path:           "themes/" + th.ID + "/style.css",
				ExpectedSHA256: expHash,
				ActualSHA256:   actHash,
				Status:         status,
			})
		}
	}

	rep := ChecksumVerificationReport{
		Scope:     sc,
		Clean:     true,
		Entries:   entries,
		CheckedAt: time.Now().UTC(),
	}
	for _, e := range entries {
		switch e.Status {
		case "verified":
			rep.VerifiedCount++
		case "unexpected":
			rep.UnexpectedCount++
			rep.Clean = false
		default:
			rep.ModifiedCount++
			rep.Clean = false
		}
	}
	return rep, nil
}

const maxRetainedUpgradeSnapshots = 20

// CreateUpgradeSnapshot captures a pre-upgrade snapshot of plugin/theme versions, overrides, and Global Styles.
func (p *Panel) CreateUpgradeSnapshot(ctx context.Context, pr *Principal, label string) (UpgradeRollbackSnapshot, error) {
	if err := p.checkCapability(ctx, pr, "updates.snapshot", "updates", "update_core"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "updates.snapshot", "updates", "manage_options"); err2 != nil {
			return UpgradeRollbackSnapshot{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	lbl := strings.TrimSpace(label)
	if lbl == "" {
		lbl = "Pre-upgrade snapshot"
	}
	snap := UpgradeRollbackSnapshot{
		ID:             newRandomID("upgsnap"),
		Label:          lbl,
		TenantID:       tid,
		ActiveThemeID:  p.ActiveThemeForTenant(tid).ID,
		PluginVersions: make(map[string][2]string),
		PluginStates:   make(map[string]PluginStateRecord),
		ThemeVersions:  make(map[string][2]string),
		ThemeRecords:   make(map[string]InstalledThemeRecord),
		GlobalStyles:   make(map[string]ThemeGlobalStyles),
		CreatedAt:      time.Now().UTC(),
	}

	p.mu.RLock()
	for slug, pl := range p.plugins {
		snap.PluginVersions[slug] = [2]string{pl.Version, pl.AvailableVersion}
	}
	for id, th := range p.themes {
		snap.ThemeVersions[id] = [2]string{th.Version, th.AvailableVersion}
	}
	p.mu.RUnlock()

	if p.cms != nil {
		p.cms.mu.RLock()
		for k, rec := range p.cms.PluginsState {
			if rec.TenantID == tid {
				cp := rec
				cp.FileOverrides = maps2(rec.FileOverrides)
				snap.PluginStates[k] = cp
			}
		}
		for k, rec := range p.cms.AppearanceThemes {
			if rec.TenantID == tid {
				cp := rec
				cp.FileOverrides = maps2(rec.FileOverrides)
				snap.ThemeRecords[k] = cp
			}
		}
		for k, gs := range p.cms.GlobalStyles {
			if gs.TenantID == tid {
				cp := gs
				cp.CustomTokens = maps2(gs.CustomTokens)
				snap.GlobalStyles[k] = cp
			}
		}
		p.cms.mu.RUnlock()
	}

	existing := p.ListUpgradeSnapshots(tid)
	updated := append([]UpgradeRollbackSnapshot{snap}, existing...)
	if len(updated) > maxRetainedUpgradeSnapshots {
		updated = updated[:maxRetainedUpgradeSnapshots]
	}
	if err := p.saveUpgradeSnapshots(tid, updated); err != nil {
		return UpgradeRollbackSnapshot{}, err
	}
	_ = p.recordAudit(ctx, pr, "updates.snapshot.created", "updates", snap.ID, fmt.Sprintf("Created upgrade snapshot %q", snap.Label), nil)
	return snap, nil
}

// ListUpgradeSnapshots returns saved pre-upgrade rollback snapshots for tenantID (newest first).
func (p *Panel) ListUpgradeSnapshots(tenantID string) []UpgradeRollbackSnapshot {
	if p == nil || p.cms == nil {
		return nil
	}
	key := v29UpgradeSnapshotsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["snapshots_json"].(string)
	}
	p.cms.mu.RUnlock()
	var list []UpgradeRollbackSnapshot
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &list)
	}
	return list
}

func (p *Panel) saveUpgradeSnapshots(tenantID string, list []UpgradeRollbackSnapshot) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	key := v29UpgradeSnapshotsKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"snapshots_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// RollbackUpgradeSnapshot restores plugin/theme versions, states, file overrides, and GlobalStyles from snapshotID.
func (p *Panel) RollbackUpgradeSnapshot(ctx context.Context, pr *Principal, snapshotID string) (UpgradeRollbackSnapshot, error) {
	if err := p.checkCapability(ctx, pr, "updates.rollback", "updates", "update_core"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "updates.rollback", "updates", "manage_options"); err2 != nil {
			return UpgradeRollbackSnapshot{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	list := p.ListUpgradeSnapshots(tid)
	var target *UpgradeRollbackSnapshot
	for i := range list {
		if list[i].ID == strings.TrimSpace(snapshotID) {
			cp := list[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return UpgradeRollbackSnapshot{}, ErrNotFound
	}

	p.mu.Lock()
	for slug, vers := range target.PluginVersions {
		if cur, ok := p.plugins[slug]; ok {
			cur.Version = vers[0]
			cur.AvailableVersion = vers[1]
			cur.HasUpdate = vers[1] != "" && vers[1] != vers[0]
			p.plugins[slug] = cur
		}
	}
	for id, vers := range target.ThemeVersions {
		if cur, ok := p.themes[id]; ok {
			cur.Version = vers[0]
			cur.AvailableVersion = vers[1]
			cur.HasUpdate = vers[1] != "" && vers[1] != vers[0]
			p.themes[id] = cur
		}
	}
	if target.ActiveThemeID != "" && tid == "" {
		p.activeThemeID = target.ActiveThemeID
	}
	p.mu.Unlock()

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		for k, rec := range p.cms.PluginsState {
			if rec.TenantID == tid {
				delete(p.cms.PluginsState, k)
			}
		}
		for k, rec := range target.PluginStates {
			cp := rec
			cp.FileOverrides = maps2(rec.FileOverrides)
			p.cms.PluginsState[k] = cp
		}
		for k, rec := range p.cms.AppearanceThemes {
			if rec.TenantID == tid {
				delete(p.cms.AppearanceThemes, k)
			}
		}
		for k, rec := range target.ThemeRecords {
			cp := rec
			cp.FileOverrides = maps2(rec.FileOverrides)
			p.cms.AppearanceThemes[k] = cp
		}
		if p.cms.GlobalStyles == nil {
			p.cms.GlobalStyles = make(map[string]ThemeGlobalStyles)
		}
		for k, gs := range target.GlobalStyles {
			cp := gs
			cp.CustomTokens = maps2(gs.CustomTokens)
			p.cms.GlobalStyles[k] = cp
		}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return UpgradeRollbackSnapshot{}, err
		}
		p.cms.mu.Unlock()
	}

	p.invalidateTenantThemeSnapshots(tid, "")
	_ = p.recordAudit(ctx, pr, "updates.snapshot.rolled_back", "updates", target.ID, fmt.Sprintf("Rolled back to upgrade snapshot %q", target.Label), nil)
	return *target, nil
}

// ApplySafeUpgradeWithRollback snapshots current state, upgrades a plugin or theme, runs an optional post-upgrade
// health probe (plus recovery fault detection), and automatically rolls back when AutoRollbackOnHealthFailure is set.
func (p *Panel) ApplySafeUpgradeWithRollback(ctx context.Context, pr *Principal, kind, slug string, healthProbe func() error) (UpgradeRollbackSnapshot, bool, error) {
	tid := effectiveTenantID(pr, true)
	pol := p.GetAutoUpdatePolicy(tid)
	snap, err := p.CreateUpgradeSnapshot(ctx, pr, fmt.Sprintf("Auto pre-upgrade (%s:%s)", kind, slug))
	if err != nil {
		return UpgradeRollbackSnapshot{}, false, err
	}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "plugin":
		if _, uErr := p.UpdatePlugin(ctx, pr, slug); uErr != nil {
			return snap, false, uErr
		}
	case "theme":
		if _, uErr := p.UpdateTheme(ctx, pr, slug); uErr != nil {
			return snap, false, uErr
		}
	default:
		return snap, false, fmt.Errorf("admin: unknown upgrade kind %q", kind)
	}

	var probeErr error
	if healthProbe != nil {
		probeErr = healthProbe()
	}
	if probeErr == nil && kind == "plugin" && p.IsPluginPausedByFault(tid, slug) {
		probeErr = fmt.Errorf("admin: plugin %q triggered Recovery Mode fault after upgrade", slug)
	}
	if probeErr != nil && pol.AutoRollbackOnHealthFailure {
		_, _ = p.RollbackUpgradeSnapshot(ctx, pr, snap.ID)
		return snap, true, probeErr
	}
	return snap, false, probeErr
}

// RunDueAutoUpdates upgrades all plugins and themes marked AutoUpdate=true under a single pre-upgrade rollback snapshot.
func (p *Panel) RunDueAutoUpdates(ctx context.Context, pr *Principal) (updatedPlugins int, updatedThemes int, snapID string, err error) {
	tid := effectiveTenantID(pr, true)
	pol := p.GetAutoUpdatePolicy(tid)
	if pol.CoreMode == "disabled" {
		return 0, 0, "", nil
	}
	plgUpd, _ := p.ListPlugins(tid, "upgrade", "")
	var duePlugins []string
	for _, pl := range plgUpd {
		if pl.AutoUpdate {
			duePlugins = append(duePlugins, pl.Slug)
		}
	}
	var dueThemes []string
	for _, th := range p.ListInstalledThemes(tid) {
		if th.HasUpdate && th.AutoUpdate {
			dueThemes = append(dueThemes, th.ID)
		}
	}
	if len(duePlugins) == 0 && len(dueThemes) == 0 {
		return 0, 0, "", nil
	}
	snap, sErr := p.CreateUpgradeSnapshot(ctx, pr, "Scheduled auto-updates batch")
	if sErr == nil {
		snapID = snap.ID
	}
	for _, s := range duePlugins {
		if _, uErr := p.UpdatePlugin(ctx, pr, s); uErr == nil {
			updatedPlugins++
		} else if err == nil {
			err = uErr
		}
	}
	for _, id := range dueThemes {
		if _, uErr := p.UpdateTheme(ctx, pr, id); uErr == nil {
			updatedThemes++
		} else if err == nil {
			err = uErr
		}
	}
	return updatedPlugins, updatedThemes, snapID, err
}

// InspectDropInsAndMUPlugins returns live status descriptors for WordPress Drop-Ins and Must-Use plugins.
func (p *Panel) InspectDropInsAndMUPlugins(tenantID string) []DropInDescriptor {
	tid := strings.TrimSpace(tenantID)
	maintCfg := p.GetMaintenanceMode(tid)
	faults := p.ListExtensionFaults(tid)
	msEnabled := p.IsMultisiteEnabled()
	netCfg := p.GetNetworkSettings()

	ocStats := p.ObjectCacheStats(tid)
	out := []DropInDescriptor{
		{
			Filename:    "object-cache.php",
			Title:       "External / Atomic Snapshot Object Cache",
			Kind:        "drop-in",
			Active:      true,
			StatusLabel: fmt.Sprintf("Active (16 shards, %d keys, %.1f%% hit ratio)", ocStats.ActiveEntries, ocStats.HitRatioPct),
			Description: "Lock-free in-memory theme/route snapshot + 16-shard O(1) group-invalidatable Object Cache.",
		},
		{
			Filename:    "maintenance.php",
			Title:       "Maintenance Mode 503 Gate",
			Kind:        "drop-in",
			Active:      maintCfg.Enabled,
			StatusLabel: map[bool]string{true: "Active (503 Retry-After)", false: "Standby (Inactive)"}[maintCfg.Enabled],
			Description: "Serves RFC-compliant HTTP 503 Service Unavailable with Retry-After to public visitors while operators work.",
		},
		{
			Filename:    "recovery-mode-guard.php",
			Title:       "Fatal Error Recovery Mode Crash Guard",
			Kind:        "drop-in",
			Active:      true,
			StatusLabel: fmt.Sprintf("Armed (%d paused extension(s))", len(faults)),
			Description: "WordPress 5.2+ panic/fault isolation boundary with HMAC recovery session bypass links.",
		},
		{
			Filename:    "sunrise.php",
			Title:       "Multisite Network Domain & Subpath Router",
			Kind:        "drop-in",
			Active:      msEnabled,
			StatusLabel: map[bool]string{true: "Active (" + firstNonEmpty(netCfg.NetworkName, "Multisite") + ")", false: "Single-Site Mode"}[msEnabled],
			Description: "Resolves tenant IDs from Host headers or path prefixes before public/admin dispatch.",
		},
	}

	plgs, _ := p.ListPlugins(tid, "all", "")
	for _, pl := range plgs {
		if pl.MustUse || pl.DropIn {
			kind := "mu-plugin"
			if pl.DropIn {
				kind = "drop-in"
			}
			out = append(out, DropInDescriptor{
				Filename:    pl.Slug + ".go",
				Title:       pl.Name,
				Kind:        kind,
				Active:      pl.Active || pl.MustUse,
				StatusLabel: fmt.Sprintf("Loaded (v%s)", firstNonEmpty(pl.Version, "1.0.0")),
				Description: pl.Description,
			})
		}
	}
	return out
}

// ============================================================================
// V29 Suite 3: WordPress 6.7+ Block Hooks, Plugin Template Registration
// (`RegisterBlockTemplate`) & DataViews Admin List Engine
// ============================================================================

// BlockHookSpec defines an automatic WordPress 6.4–6.7+ Block Hook injection rule.
type BlockHookSpec struct {
	ID           string       `json:"id"`
	PluginSlug   string       `json:"plugin_slug,omitempty"`
	Title        string       `json:"title"`
	BlockType    string       `json:"block_type"`
	AnchorTarget string       `json:"anchor_target"` // e.g. "template_part:header", "template_part:footer", "template:single", "core/navigation", "core/post-content"
	Position     string       `json:"position"`      // before | after | first_child | last_child
	Block        ContentBlock `json:"block,omitempty"`
	HTML         string       `json:"html,omitempty"`
	MenuItem     *MenuItem    `json:"menu_item,omitempty"`

	// V39 block-type anchors (WordPress `blockHooks` in block.json): when AnchorBlock is set (e.g. "core/heading"),
	// the hook is applied inside parsed block trees of templates, template parts, patterns and (opt-in) post content.
	AnchorBlock string   `json:"anchor_block,omitempty"`
	Contexts    []string `json:"contexts,omitempty"` // template | template_part | pattern | navigation | post_content (empty = WordPress defaults)
	Source      string   `json:"source,omitempty"`   // code | operator
	// Mutate mirrors the `hooked_block_{type}` filter: adjust the hooked block, or return false to suppress it.
	Mutate func(blk ContentBlock, hc BlockHookContext) (ContentBlock, bool) `json:"-"`
}

// PluginBlockTemplateSpec defines a default overrideable `wp_template` or `wp_template_part`
// registered programmatically via the WordPress 6.7+ Plugin Template Registration API.
type PluginBlockTemplateSpec struct {
	Slug        string         `json:"slug"`
	PluginSlug  string         `json:"plugin_slug"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Kind        string         `json:"kind"` // template | template_part
	Area        string         `json:"area,omitempty"`
	PostTypes   []string       `json:"post_types,omitempty"`
	HTML        string         `json:"html,omitempty"`
	Blocks      []ContentBlock `json:"blocks,omitempty"`
}

// SavedDataView persists a WordPress 6.5+ DataViews custom view configuration (table/grid/list + density + columns + filters).
type SavedDataView struct {
	ID            string    `json:"id"`
	Dataset       string    `json:"dataset"` // e.g. "cms:post", "cms:page", "templates", "patterns"
	Name          string    `json:"name"`
	Layout        string    `json:"layout"`  // table | grid | list
	Density       string    `json:"density"` // compact | comfortable | spacious
	SortField     string    `json:"sort_field,omitempty"`
	SortDir       string    `json:"sort_dir,omitempty"` // asc | desc
	StatusFilter  string    `json:"status_filter,omitempty"`
	Search        string    `json:"search,omitempty"`
	PerPage       int       `json:"per_page,omitempty"`
	HiddenColumns []string  `json:"hidden_columns,omitempty"`
	IsDefault     bool      `json:"is_default,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// RegisterBlockHook registers a WordPress 6.7+ Block Hook (`before`, `after`, `first_child`, `last_child`).
func (p *Panel) RegisterBlockHook(spec BlockHookSpec) error {
	anchorBlock := ""
	if strings.TrimSpace(spec.AnchorBlock) != "" {
		anchorBlock = CanonicalWPBlockName(spec.AnchorBlock)
	}
	id := Slugify(spec.ID)
	if id == "" {
		id = Slugify(spec.PluginSlug + "-" + spec.BlockType + "-" + spec.AnchorTarget + anchorBlock + "-" + spec.Position)
	}
	target := strings.ToLower(strings.TrimSpace(spec.AnchorTarget))
	if id == "" || (target == "" && anchorBlock == "") {
		return errors.New("admin: block hook id and anchor_target (or anchor_block) are required")
	}
	spec.AnchorBlock = anchorBlock
	spec.Contexts = normalizeBlockHookContexts(spec.Contexts)
	if spec.Source == "" {
		spec.Source = "code"
	}
	pos := normalizeBlockHookPosition(spec.Position)
	spec.ID = id
	spec.AnchorTarget = target
	spec.Position = pos
	if strings.TrimSpace(spec.Title) == "" {
		spec.Title = id
	}
	if strings.TrimSpace(spec.BlockType) == "" {
		if spec.Block.Type != "" {
			spec.BlockType = spec.Block.Type
		} else {
			spec.BlockType = "core/paragraph"
		}
	}
	p.mu.Lock()
	if p.blockHooks == nil {
		p.blockHooks = make(map[string]BlockHookSpec)
	}
	p.blockHooks[id] = spec
	p.mu.Unlock()
	return nil
}

// UnregisterBlockHook removes a registered BlockHookSpec by ID.
func (p *Panel) UnregisterBlockHook(id string) {
	s := Slugify(id)
	p.mu.Lock()
	delete(p.blockHooks, s)
	p.mu.Unlock()
}

// ListBlockHooks returns all registered BlockHookSpecs whose owning plugin (if any) is not deactivated/paused.
func (p *Panel) ListBlockHooks(tenantID string) []BlockHookSpec {
	if p == nil {
		return nil
	}
	tid := strings.TrimSpace(tenantID)
	p.mu.RLock()
	list := make([]BlockHookSpec, 0, len(p.blockHooks))
	for _, h := range p.blockHooks {
		list = append(list, h)
	}
	p.mu.RUnlock()

	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	out := make([]BlockHookSpec, 0, len(list))
	for _, h := range list {
		if plSlug := Slugify(h.PluginSlug); plSlug != "" {
			if p.IsPluginPausedByFault(tid, plSlug) {
				continue
			}
			// If the plugin is registered in catalog, honor its Active state.
			p.mu.RLock()
			_, registeredPlg := p.plugins[plSlug]
			p.mu.RUnlock()
			if registeredPlg {
				pv := p.getPluginView(tid, plSlug)
				if !pv.Active && !pv.MustUse {
					continue
				}
			}
		}
		out = append(out, h)
	}
	return out
}

func v29IgnoredHooksKey(tenantID string) string {
	return "__wp_ignored_block_hooks__:" + strings.TrimSpace(tenantID)
}

func (p *Panel) loadIgnoredHooksMap(tenantID string) map[string][]string {
	out := make(map[string][]string)
	if p == nil || p.cms == nil {
		return out
	}
	key := v29IgnoredHooksKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["ignored_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

// IgnoredBlockHooksForTarget returns WordPress `ignoredHookedBlocks` IDs configured on a template/navigation target.
func (p *Panel) IgnoredBlockHooksForTarget(tenantID, targetKey string) []string {
	m := p.loadIgnoredHooksMap(tenantID)
	return slices.Clone(m[strings.ToLower(strings.TrimSpace(targetKey))])
}

// IsBlockHookIgnored reports whether hookID has been opted out on targetKey.
func (p *Panel) IsBlockHookIgnored(tenantID, targetKey, hookID string) bool {
	list := p.IgnoredBlockHooksForTarget(tenantID, targetKey)
	return slices.Contains(list, Slugify(hookID))
}

// SetBlockHookIgnored toggles per-template / per-navigation `ignoredHookedBlocks` opt-out state.
func (p *Panel) SetBlockHookIgnored(ctx context.Context, pr *Principal, targetKey, hookID string, ignored bool) error {
	if err := p.checkCapability(ctx, pr, "site_editor.template.save", "themes", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	tKey := strings.ToLower(strings.TrimSpace(targetKey))
	hID := Slugify(hookID)
	if tKey == "" || hID == "" {
		return errors.New("admin: targetKey and hookID are required")
	}
	m := p.loadIgnoredHooksMap(tid)
	cur := slices.DeleteFunc(m[tKey], func(s string) bool { return s == hID })
	if ignored {
		cur = append(cur, hID)
		sort.Strings(cur)
	}
	if len(cur) == 0 {
		delete(m, tKey)
	} else {
		m[tKey] = cur
	}
	if p.cms != nil {
		raw, err := json.Marshal(m)
		if err != nil {
			return err
		}
		key := v29IgnoredHooksKey(tid)
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		p.cms.Settings[key] = Record{"ignored_json": string(raw)}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return err
		}
		p.cms.mu.Unlock()
	}
	p.invalidateTenantThemeSnapshots(tid, "")
	return nil
}

func renderHookedBlockHTML(h BlockHookSpec) string {
	var rendered string
	if strings.TrimSpace(h.HTML) != "" {
		rendered = SanitizeCustomBlockHTML(h.HTML)
	} else if h.Block.Type != "" {
		rendered = RenderBlocksHTML([]ContentBlock{h.Block})
	}
	if strings.TrimSpace(rendered) == "" {
		return ""
	}
	return fmt.Sprintf(`<div class="wp-hooked-block" data-wp-block-hook="%s" data-wp-hook-position="%s">%s</div>`,
		html.EscapeString(h.ID), html.EscapeString(h.Position), rendered)
}

// ApplyBlockHooksToHTML injects matching non-ignored BlockHooks (`before`, `after`, `first_child`, `last_child`)
// around or inside an anchor HTML region (e.g., `template_part:header`, `template_part:footer`, `template:single`, `core/post-content`).
func (p *Panel) ApplyBlockHooksToHTML(tenantID, anchorTarget, targetKey, innerHTML string) string {
	if p == nil {
		return innerHTML
	}
	want := strings.ToLower(strings.TrimSpace(anchorTarget))
	tKey := strings.ToLower(strings.TrimSpace(targetKey))
	if tKey == "" {
		tKey = want
	}
	hooks := p.ListBlockHooks(tenantID)
	if len(hooks) == 0 {
		return innerHTML
	}
	ignored := make(map[string]bool)
	for _, id := range p.IgnoredBlockHooksForTarget(tenantID, tKey) {
		ignored[id] = true
	}
	for _, id := range p.IgnoredBlockHooksForTarget(tenantID, want) {
		ignored[id] = true
	}

	var beforeBuf, firstChildBuf, lastChildBuf, afterBuf strings.Builder
	for _, h := range hooks {
		if h.AnchorTarget != want || ignored[h.ID] {
			continue
		}
		frag := renderHookedBlockHTML(h)
		if frag == "" {
			continue
		}
		switch h.Position {
		case "before":
			beforeBuf.WriteString(frag)
		case "first_child":
			firstChildBuf.WriteString(frag)
		case "last_child":
			lastChildBuf.WriteString(frag)
		default:
			afterBuf.WriteString(frag)
		}
	}

	body := innerHTML
	if firstChildBuf.Len() > 0 || lastChildBuf.Len() > 0 {
		// Inject inside the outermost container tag if present, otherwise prepend/append directly.
		openEnd := strings.IndexByte(body, '>')
		closeStart := strings.LastIndex(body, "</")
		if openEnd > 0 && closeStart > openEnd {
			body = body[:openEnd+1] + firstChildBuf.String() + body[openEnd+1:closeStart] + lastChildBuf.String() + body[closeStart:]
		} else {
			body = firstChildBuf.String() + body + lastChildBuf.String()
		}
	}
	return beforeBuf.String() + body + afterBuf.String()
}

// ApplyBlockHooksToNavigationItems injects `core/navigation` Block Hooks (`first_child` / `before` / `last_child` / `after`)
// into a navigation menu's items unless opted out via `ignoredHookedBlocks`.
func (p *Panel) ApplyBlockHooksToNavigationItems(tenantID, navSlug string, items []MenuItem) []MenuItem {
	if p == nil {
		return items
	}
	hooks := p.ListBlockHooks(tenantID)
	if len(hooks) == 0 {
		return items
	}
	tKey := "navigation:" + Slugify(navSlug)
	ignored := make(map[string]bool)
	for _, id := range p.IgnoredBlockHooksForTarget(tenantID, tKey) {
		ignored[id] = true
	}
	for _, id := range p.IgnoredBlockHooksForTarget(tenantID, "core/navigation") {
		ignored[id] = true
	}
	var head, tail []MenuItem
	for _, h := range hooks {
		if h.AnchorTarget != "core/navigation" || ignored[h.ID] {
			continue
		}
		var mi MenuItem
		if h.MenuItem != nil {
			mi = *h.MenuItem
		} else {
			mi = MenuItem{
				ID:    "hook-" + h.ID,
				Label: firstNonEmpty(h.Block.Text, h.Title),
				URL:   firstNonEmpty(h.Block.URL, "/"),
			}
		}
		if mi.ID == "" {
			mi.ID = "hook-" + h.ID
		}
		if h.Position == "first_child" || h.Position == "before" {
			head = append(head, mi)
		} else {
			tail = append(tail, mi)
		}
	}
	if len(head) == 0 && len(tail) == 0 {
		return items
	}
	out := make([]MenuItem, 0, len(head)+len(items)+len(tail))
	out = append(out, head...)
	out = append(out, items...)
	out = append(out, tail...)
	return out
}

// RegisterBlockTemplate registers a plugin-provided default FSE template or template part (WordPress 6.7+ API).
func (p *Panel) RegisterBlockTemplate(spec PluginBlockTemplateSpec) error {
	slug := Slugify(spec.Slug)
	if slug == "" {
		return errors.New("admin: plugin template slug is required")
	}
	spec.Slug = slug
	spec.PluginSlug = Slugify(spec.PluginSlug)
	if spec.PluginSlug == "" {
		spec.PluginSlug = "custom-plugin"
	}
	if spec.Kind != "template_part" {
		spec.Kind = "template"
	}
	if strings.TrimSpace(spec.Title) == "" {
		spec.Title = slug
	}
	p.mu.Lock()
	if p.pluginTemplates == nil {
		p.pluginTemplates = make(map[string]PluginBlockTemplateSpec)
	}
	p.pluginTemplates[slug] = spec
	p.mu.Unlock()
	p.invalidateTenantThemeSnapshots("", "")
	return nil
}

// UnregisterBlockTemplate removes a plugin-registered FSE template by slug.
func (p *Panel) UnregisterBlockTemplate(slug string) {
	p.mu.Lock()
	delete(p.pluginTemplates, Slugify(slug))
	p.mu.Unlock()
	p.invalidateTenantThemeSnapshots("", "")
}

// ListRegisteredBlockTemplates returns all plugin-registered FSE templates sorted by slug.
func (p *Panel) ListRegisteredBlockTemplates() []PluginBlockTemplateSpec {
	if p == nil {
		return nil
	}
	p.mu.RLock()
	out := make([]PluginBlockTemplateSpec, 0, len(p.pluginTemplates))
	for _, sp := range p.pluginTemplates {
		cp := sp
		cp.PostTypes = slices.Clone(sp.PostTypes)
		cp.Blocks = cloneBlocksWithFreshIDs(sp.Blocks, false)
		out = append(out, cp)
	}
	p.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// ResetThemeTemplateToDefault removes any tenant user customization on `slug`, reverting to the theme or plugin default.
func (p *Panel) ResetThemeTemplateToDefault(ctx context.Context, pr *Principal, themeID, slug string) (ThemeTemplateRecord, error) {
	if err := p.checkCapability(ctx, pr, "site_editor.template.save", "themes", "edit_theme_options"); err != nil {
		return ThemeTemplateRecord{}, err
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	s := Slugify(slug)
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		delete(p.cms.AppearanceTemplates, v13TenantKey(tid, thID+"__"+s))
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return ThemeTemplateRecord{}, err
		}
		p.cms.mu.Unlock()
	}
	p.invalidateTenantThemeSnapshots(tid, thID)
	for _, tpl := range p.ListThemeTemplates(tid, thID) {
		if tpl.Slug == s {
			_ = p.recordAudit(ctx, pr, "site_editor.template_reset", "themes", s, fmt.Sprintf("Reset template %q to default", s), nil)
			return tpl, nil
		}
	}
	return ThemeTemplateRecord{}, ErrNotFound
}

func v29DataViewsKey(tenantID, userID string) string {
	return fmt.Sprintf("__wp_dataviews__:%s:%s", strings.TrimSpace(tenantID), strings.TrimSpace(userID))
}

func normalizeSavedDataView(in SavedDataView) SavedDataView {
	if in.ID == "" {
		in.ID = Slugify(in.Name)
	}
	if in.ID == "" {
		in.ID = newRandomID("dv")
	}
	in.Dataset = strings.ToLower(strings.TrimSpace(in.Dataset))
	if in.Dataset == "" {
		in.Dataset = "cms:post"
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = "Custom View"
	}
	switch in.Layout {
	case "grid", "list":
	default:
		in.Layout = "table"
	}
	switch in.Density {
	case "compact", "spacious":
	default:
		in.Density = "comfortable"
	}
	if in.SortDir != "asc" {
		in.SortDir = "desc"
	}
	if in.PerPage <= 0 {
		in.PerPage = 20
	} else if in.PerPage > 100 {
		in.PerPage = 100
	}
	return in
}

// ListSavedDataViews returns built-in presets plus user-saved DataViews for a dataset (`cms:post`, `cms:page`, `templates`, `patterns`).
func (p *Panel) ListSavedDataViews(pr *Principal, dataset string) []SavedDataView {
	ds := strings.ToLower(strings.TrimSpace(dataset))
	if ds == "" {
		ds = "cms:post"
	}
	defaults := []SavedDataView{
		{ID: "all-table", Dataset: ds, Name: "All Items (Table)", Layout: "table", Density: "comfortable", SortField: "updated_at", SortDir: "desc", PerPage: 20, IsDefault: true},
		{ID: "published-grid", Dataset: ds, Name: "Published Cards (Grid)", Layout: "grid", Density: "comfortable", StatusFilter: string(StatusPublished), SortField: "updated_at", SortDir: "desc", PerPage: 24},
		{ID: "compact-triage", Dataset: ds, Name: "Compact Triage", Layout: "table", Density: "compact", SortField: "title", SortDir: "asc", PerPage: 50},
	}
	if p == nil || p.cms == nil || pr == nil {
		return defaults
	}
	tid := effectiveTenantID(pr, true)
	key := v29DataViewsKey(tid, pr.ID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["views_json"].(string)
	}
	p.cms.mu.RUnlock()
	var saved []SavedDataView
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &saved)
	}
	out := slices.Clone(defaults)
	for _, sv := range saved {
		if sv.Dataset == ds {
			out = append(out, sv)
		}
	}
	return out
}

// SaveDataView persists a named DataViews configuration for the current operator.
func (p *Panel) SaveDataView(ctx context.Context, pr *Principal, in SavedDataView) (SavedDataView, error) {
	if err := p.checkCapability(ctx, pr, "preferences.save", "preferences", "read"); err != nil {
		return SavedDataView{}, err
	}
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return SavedDataView{}, ErrUnauthenticated
	}
	clean := normalizeSavedDataView(in)
	clean.IsDefault = false
	clean.UpdatedAt = time.Now().UTC()
	if p.cms == nil {
		return clean, nil
	}
	tid := effectiveTenantID(pr, true)
	key := v29DataViewsKey(tid, pr.ID)

	p.cms.mu.Lock()
	var existing []SavedDataView
	if rec := p.cms.Settings[key]; rec != nil {
		if raw, ok := rec["views_json"].(string); ok && strings.TrimSpace(raw) != "" {
			_ = json.Unmarshal([]byte(raw), &existing)
		}
	}
	replaced := false
	for i := range existing {
		if existing[i].ID == clean.ID && existing[i].Dataset == clean.Dataset {
			existing[i] = clean
			replaced = true
			break
		}
	}
	if !replaced {
		existing = append(existing, clean)
	}
	raw, err := json.Marshal(existing)
	if err != nil {
		p.cms.mu.Unlock()
		return SavedDataView{}, err
	}
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"views_json": string(raw)}
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return SavedDataView{}, err
	}
	p.cms.mu.Unlock()
	return clean, nil
}

// DeleteSavedDataView deletes a custom DataViews preset for the current operator.
func (p *Panel) DeleteSavedDataView(ctx context.Context, pr *Principal, dataset, viewID string) error {
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return ErrUnauthenticated
	}
	if p.cms == nil {
		return nil
	}
	tid := effectiveTenantID(pr, true)
	key := v29DataViewsKey(tid, pr.ID)
	ds := strings.ToLower(strings.TrimSpace(dataset))
	vid := strings.TrimSpace(viewID)

	p.cms.mu.Lock()
	var existing []SavedDataView
	if rec := p.cms.Settings[key]; rec != nil {
		if raw, ok := rec["views_json"].(string); ok && strings.TrimSpace(raw) != "" {
			_ = json.Unmarshal([]byte(raw), &existing)
		}
	}
	filtered := slices.DeleteFunc(existing, func(v SavedDataView) bool {
		return v.Dataset == ds && v.ID == vid
	})
	raw, _ := json.Marshal(filtered)
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"views_json": string(raw)}
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// BulkQuickEditContent applies multi-row DataViews bulk updates (status, author, and/or appended taxonomy terms).
func (p *Panel) BulkQuickEditContent(ctx context.Context, pr *Principal, contentType string, ids []string, status, authorID string, addTermIDs []string) (int, error) {
	cType := Slugify(contentType)
	if cType == "" {
		cType = "post"
	}
	tid := effectiveTenantID(pr, true)
	updated := 0
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		item, _, err := p.GetContent(tid, cType, id)
		if err != nil {
			continue
		}
		in := ContentInput{
			Title:          item.Title,
			Slug:           item.Slug,
			Excerpt:        item.Excerpt,
			Status:         item.Status,
			AuthorID:       item.AuthorID,
			Blocks:         cloneBlocksWithFreshIDs(item.Blocks, false),
			Fields:         item.Fields,
			TermIDs:        slices.Clone(item.TermIDs),
			ForceOverwrite: true,
		}
		if strings.TrimSpace(status) != "" {
			in.Status = ContentStatus(Slugify(status))
		}
		if strings.TrimSpace(authorID) != "" {
			in.AuthorID = strings.TrimSpace(authorID)
		}
		for _, tmID := range addTermIDs {
			tmID = strings.TrimSpace(tmID)
			if tmID != "" && !slices.Contains(in.TermIDs, tmID) {
				in.TermIDs = append(in.TermIDs, tmID)
			}
		}
		if _, sErr := p.SaveContent(ctx, pr, cType, id, in); sErr == nil {
			updated++
		} else {
			return updated, sErr
		}
	}
	return updated, nil
}
