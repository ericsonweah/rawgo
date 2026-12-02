package admin

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// ============================================================================
// V13: 1:1 Native WordPress Appearance & Plugins Persisted State Models
// ============================================================================

// InstalledThemeRecord stores per-tenant/site theme installation, update, auto-update,
// active theme selection, and virtual file overrides in CMSState.
type InstalledThemeRecord struct {
	ThemeID       string            `json:"theme_id"`
	TenantID      string            `json:"tenant_id,omitempty"`
	IsActive      bool              `json:"is_active,omitempty"`
	AutoUpdate    bool              `json:"auto_update,omitempty"`
	Deleted       bool              `json:"deleted,omitempty"`
	CustomSpec    *ThemeSpec        `json:"custom_spec,omitempty"`
	FileOverrides map[string]string `json:"file_overrides,omitempty"`
	BinaryAssets  map[string][]byte `json:"binary_assets,omitempty"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

// CustomizerChangeset models WordPress Live Customizer (customize.php) settings,
// supporting both Draft changesets and Published live site configuration.
type CustomizerChangeset struct {
	ThemeID                string            `json:"theme_id"`
	TenantID               string            `json:"tenant_id,omitempty"`
	Status                 string            `json:"status"` // published | draft
	SiteTitle              string            `json:"site_title,omitempty"`
	Tagline                string            `json:"tagline,omitempty"`
	DisplayHeaderText      bool              `json:"display_header_text"`
	SiteIconText           string            `json:"site_icon_text,omitempty"`
	LogoMediaID            string            `json:"logo_media_id,omitempty"`
	BackgroundColor        string            `json:"background_color,omitempty"`
	SurfaceColor           string            `json:"surface_color,omitempty"`
	TextColor              string            `json:"text_color,omitempty"`
	PrimaryColor           string            `json:"primary_color,omitempty"`
	ColorSchemeMode        string            `json:"color_scheme_mode,omitempty"`
	DarkBackgroundColor    string            `json:"dark_background_color,omitempty"`
	DarkSurfaceColor       string            `json:"dark_surface_color,omitempty"`
	DarkTextColor          string            `json:"dark_text_color,omitempty"`
	DarkPrimaryColor       string            `json:"dark_primary_color,omitempty"`
	FontFamilyBody         string            `json:"font_family_body,omitempty"`
	FontFamilyHeading      string            `json:"font_family_heading,omitempty"`
	BaseFontSize           string            `json:"base_font_size,omitempty"`
	LineHeight             string            `json:"line_height,omitempty"`
	ContentSize            string            `json:"content_size,omitempty"`
	WideSize               string            `json:"wide_size,omitempty"`
	RadiusMd               string            `json:"radius_md,omitempty"`
	HeaderImageMediaID     string            `json:"header_image_media_id,omitempty"`
	HeaderBannerHeight     string            `json:"header_banner_height,omitempty"`
	HeaderOverlayText      string            `json:"header_overlay_text,omitempty"`
	BackgroundImageMediaID string            `json:"background_image_media_id,omitempty"`
	BackgroundSize         string            `json:"background_size,omitempty"`
	FooterCreditText       string            `json:"footer_credit_text,omitempty"`
	ShowOnFront            string            `json:"show_on_front,omitempty"` // posts | page
	PageOnFront            string            `json:"page_on_front,omitempty"`
	PageForPosts           string            `json:"page_for_posts,omitempty"`
	MenuLocations          map[string]string `json:"menu_locations,omitempty"`
	AdditionalCSS          string            `json:"additional_css,omitempty"`
	DraftChangeset         *CustomizerDraft  `json:"draft_changeset,omitempty"`
	UpdatedAt              time.Time         `json:"updated_at"`
}

// CustomizerDraft stores unpublished Customizer draft edits without mutating live site state.
type CustomizerDraft struct {
	SiteTitle              string            `json:"site_title,omitempty"`
	Tagline                string            `json:"tagline,omitempty"`
	DisplayHeaderText      bool              `json:"display_header_text"`
	SiteIconText           string            `json:"site_icon_text,omitempty"`
	LogoMediaID            string            `json:"logo_media_id,omitempty"`
	BackgroundColor        string            `json:"background_color,omitempty"`
	SurfaceColor           string            `json:"surface_color,omitempty"`
	TextColor              string            `json:"text_color,omitempty"`
	PrimaryColor           string            `json:"primary_color,omitempty"`
	ColorSchemeMode        string            `json:"color_scheme_mode,omitempty"`
	DarkBackgroundColor    string            `json:"dark_background_color,omitempty"`
	DarkSurfaceColor       string            `json:"dark_surface_color,omitempty"`
	DarkTextColor          string            `json:"dark_text_color,omitempty"`
	DarkPrimaryColor       string            `json:"dark_primary_color,omitempty"`
	FontFamilyBody         string            `json:"font_family_body,omitempty"`
	FontFamilyHeading      string            `json:"font_family_heading,omitempty"`
	BaseFontSize           string            `json:"base_font_size,omitempty"`
	LineHeight             string            `json:"line_height,omitempty"`
	ContentSize            string            `json:"content_size,omitempty"`
	WideSize               string            `json:"wide_size,omitempty"`
	RadiusMd               string            `json:"radius_md,omitempty"`
	HeaderImageMediaID     string            `json:"header_image_media_id,omitempty"`
	HeaderBannerHeight     string            `json:"header_banner_height,omitempty"`
	HeaderOverlayText      string            `json:"header_overlay_text,omitempty"`
	BackgroundImageMediaID string            `json:"background_image_media_id,omitempty"`
	BackgroundSize         string            `json:"background_size,omitempty"`
	FooterCreditText       string            `json:"footer_credit_text,omitempty"`
	ShowOnFront            string            `json:"show_on_front,omitempty"`
	PageOnFront            string            `json:"page_on_front,omitempty"`
	PageForPosts           string            `json:"page_for_posts,omitempty"`
	MenuLocations          map[string]string `json:"menu_locations,omitempty"`
	AdditionalCSS          string            `json:"additional_css,omitempty"`
	SavedAt                time.Time         `json:"saved_at"`
}

// WidgetAreaSpec defines a registered theme widget area (sidebar, footer column, banner).
type WidgetAreaSpec struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// WidgetTypeSpec describes an available widget/block type in Appearance -> Widgets.
type WidgetTypeSpec struct {
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Description string `json:"description"`
	PluginSlug  string `json:"plugin_slug,omitempty"`
}

// WidgetInstance represents a configured widget placed inside a WidgetAreaSpec or Inactive Widgets.
type WidgetInstance struct {
	ID        string            `json:"id"`
	AreaID    string            `json:"area_id"` // e.g., "primary-sidebar", "footer-1", or "inactive"
	Kind      string            `json:"kind"`
	Title     string            `json:"title"`
	Content   string            `json:"content,omitempty"`
	Count     int               `json:"count,omitempty"`
	MenuSlug  string            `json:"menu_slug,omitempty"`
	Settings  map[string]string `json:"settings,omitempty"`
	Order     int               `json:"order"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// TenantWidgetsState stores all active area widgets and Inactive Widgets for a tenant/site.
type TenantWidgetsState struct {
	TenantID    string           `json:"tenant_id,omitempty"`
	Initialized bool             `json:"initialized"`
	Widgets     []WidgetInstance `json:"widgets,omitempty"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

// MenuLocationSpec defines a theme navigation slot in Appearance -> Menus -> Manage Locations.
type MenuLocationSpec struct {
	Slug        string `json:"slug"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

// CustomPatternRecord stores a user-created or customized Synced/Unsynced block pattern.
type CustomPatternRecord struct {
	Slug        string         `json:"slug"`
	TenantID    string         `json:"tenant_id,omitempty"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Categories  []string       `json:"categories,omitempty"`
	Synced      bool           `json:"synced"`
	IsBuiltIn   bool           `json:"is_built_in,omitempty"`
	PluginSlug  string         `json:"plugin_slug,omitempty"`
	Blocks      []ContentBlock `json:"blocks"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// ThemeTemplateRecord stores Full-Site Editor (FSE) custom templates or template part overrides.
type ThemeTemplateRecord struct {
	Slug        string         `json:"slug"`
	ThemeID     string         `json:"theme_id"`
	TenantID    string         `json:"tenant_id,omitempty"`
	PluginSlug  string         `json:"plugin_slug,omitempty"`
	Source      string         `json:"source,omitempty"` // theme | plugin | custom
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Kind        string         `json:"kind"`           // template | template_part
	Area        string         `json:"area,omitempty"` // header | footer | general
	Customized  bool           `json:"customized,omitempty"`
	IsCustom    bool           `json:"is_custom,omitempty"`
	HeaderText  string         `json:"header_text,omitempty"`
	FooterText  string         `json:"footer_text,omitempty"`
	HTML        string         `json:"html,omitempty"`
	Blocks      []ContentBlock `json:"blocks,omitempty"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// PluginStateRecord persists per-tenant plugin activation, auto-updates, recently-active history,
// catalog/uploaded custom manifests, file edits, and plugin options.
type PluginStateRecord struct {
	Slug             string            `json:"slug"`
	TenantID         string            `json:"tenant_id,omitempty"`
	Initialized      bool              `json:"initialized"`
	Active           bool              `json:"active"`
	AutoUpdate       bool              `json:"auto_update"`
	RecentlyActive   bool              `json:"recently_active,omitempty"`
	Deleted          bool              `json:"deleted,omitempty"`
	InstalledVersion string            `json:"installed_version,omitempty"`
	CustomSpec       *PluginManifest   `json:"custom_spec,omitempty"`
	FileOverrides    map[string]string `json:"file_overrides,omitempty"`
	Settings         Record            `json:"settings,omitempty"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

func (s *CMSState) ensureV13MapsLocked() {
	if s.AppearanceThemes == nil {
		s.AppearanceThemes = make(map[string]InstalledThemeRecord)
	}
	if s.AppearanceCustomizer == nil {
		s.AppearanceCustomizer = make(map[string]CustomizerChangeset)
	}
	if s.AppearanceWidgets == nil {
		s.AppearanceWidgets = make(map[string]TenantWidgetsState)
	}
	if s.AppearanceMenuLocations == nil {
		s.AppearanceMenuLocations = make(map[string]map[string]string)
	}
	if s.AppearancePatterns == nil {
		s.AppearancePatterns = make(map[string]CustomPatternRecord)
	}
	if s.AppearanceTemplates == nil {
		s.AppearanceTemplates = make(map[string]ThemeTemplateRecord)
	}
	if s.PluginsState == nil {
		s.PluginsState = make(map[string]PluginStateRecord)
	}
}

func (s *CMSState) loadV13SQLBucketLocked(bucket, key, raw string) {
	s.ensureV13MapsLocked()
	switch bucket {
	case "appearance_themes":
		var v InstalledThemeRecord
		if json.Unmarshal([]byte(raw), &v) == nil {
			s.AppearanceThemes[key] = v
		}
	case "appearance_customizer":
		var v CustomizerChangeset
		if json.Unmarshal([]byte(raw), &v) == nil {
			s.AppearanceCustomizer[key] = v
		}
	case "appearance_widgets":
		var v TenantWidgetsState
		if json.Unmarshal([]byte(raw), &v) == nil {
			s.AppearanceWidgets[key] = v
		}
	case "appearance_menu_locations":
		var v map[string]string
		if json.Unmarshal([]byte(raw), &v) == nil {
			s.AppearanceMenuLocations[key] = v
		}
	case "appearance_patterns":
		var v CustomPatternRecord
		if json.Unmarshal([]byte(raw), &v) == nil {
			s.AppearancePatterns[key] = v
		}
	case "appearance_templates":
		var v ThemeTemplateRecord
		if json.Unmarshal([]byte(raw), &v) == nil {
			s.AppearanceTemplates[key] = v
		}
	case "plugins_state":
		var v PluginStateRecord
		if json.Unmarshal([]byte(raw), &v) == nil {
			s.PluginsState[key] = v
		}
	}
}

func persistV13SQLBucketsTx(ctx context.Context, tx *sql.Tx, insKV string, src *CMSState) error {
	for k, v := range src.AppearanceThemes {
		raw, _ := json.Marshal(v)
		if _, err := tx.ExecContext(ctx, insKV, "appearance_themes", k, string(raw)); err != nil {
			return err
		}
	}
	for k, v := range src.AppearanceCustomizer {
		raw, _ := json.Marshal(v)
		if _, err := tx.ExecContext(ctx, insKV, "appearance_customizer", k, string(raw)); err != nil {
			return err
		}
	}
	for k, v := range src.AppearanceWidgets {
		raw, _ := json.Marshal(v)
		if _, err := tx.ExecContext(ctx, insKV, "appearance_widgets", k, string(raw)); err != nil {
			return err
		}
	}
	for k, v := range src.AppearanceMenuLocations {
		raw, _ := json.Marshal(v)
		if _, err := tx.ExecContext(ctx, insKV, "appearance_menu_locations", k, string(raw)); err != nil {
			return err
		}
	}
	for k, v := range src.AppearancePatterns {
		raw, _ := json.Marshal(v)
		if _, err := tx.ExecContext(ctx, insKV, "appearance_patterns", k, string(raw)); err != nil {
			return err
		}
	}
	for k, v := range src.AppearanceTemplates {
		raw, _ := json.Marshal(v)
		if _, err := tx.ExecContext(ctx, insKV, "appearance_templates", k, string(raw)); err != nil {
			return err
		}
	}
	for k, v := range src.PluginsState {
		raw, _ := json.Marshal(v)
		if _, err := tx.ExecContext(ctx, insKV, "plugins_state", k, string(raw)); err != nil {
			return err
		}
	}
	return nil
}

func v13TenantKey(tenantID, slug string) string {
	tid := strings.TrimSpace(tenantID)
	s := Slugify(slug)
	if tid == "" {
		return s
	}
	return tid + ":" + s
}

func v13TenantScopeKey(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return "_default"
	}
	return tid
}

// ============================================================================
// 1. Native WordPress Themes, Directory Catalog, ZIP Upload & Theme File Editor
// ============================================================================

// CatalogThemes returns clean-room installable themes shown in Appearance ->Themes -> Add New Theme.
func CatalogThemes() []ThemeSpec {
	return []ThemeSpec{
		{
			ID:          "twentytwentyfive-clean",
			Title:       "Twenty Twenty-Five Clean",
			Description: "Modern full-site block theme built around fluid typography, high-contrast color palettes, and rich editorial patterns.",
			Version:     "1.2.0",
			Author:      "RawGo Theme Collective",
			AuthorURI:   "https://rawgo.dev",
			ThemeURI:    "https://rawgo.dev/themes/twentytwentyfive-clean",
			PaletteTone: "light",
			BlockTheme:  true,
			RequiresWP:  "6.7",
			RequiresGo:  "1.23",
			Templates:   []string{"default", "front-page", "single", "page", "archive", "search", "404"},
			Tags:        []string{"featured", "popular", "block-themes", "block-patterns", "full-site-editing", "accessibility-ready", "custom-colors"},
		},
		{
			ID:          "sovereign-chronicle",
			Title:       "Sovereign Chronicle",
			Description: "Multi-column broadsheet newspaper & magazine hybrid theme with dedicated header banner, primary sidebar, and 3-column footer widgets.",
			Version:     "1.4.2",
			Author:      "Pressroom Studio",
			AuthorURI:   "https://rawgo.dev",
			ThemeURI:    "https://rawgo.dev/themes/sovereign-chronicle",
			PaletteTone: "warm",
			BlockTheme:  false,
			RequiresWP:  "6.6",
			RequiresGo:  "1.23",
			Templates:   []string{"default", "magazine", "single", "page", "archive", "404"},
			Tags:        []string{"featured", "popular", "news", "two-columns", "custom-menu", "custom-header", "footer-widgets"},
		},
		{
			ID:          "developer-docs-atlas",
			Title:       "Developer Docs Atlas",
			Description: "Technical documentation, API reference, and engineering handbook theme with crisp monospace code blocks and instant search.",
			Version:     "2.0.1",
			Author:      "RawGo Systems",
			AuthorURI:   "https://rawgo.dev",
			ThemeURI:    "https://rawgo.dev/themes/developer-docs-atlas",
			PaletteTone: "dark",
			BlockTheme:  true,
			RequiresWP:  "6.7",
			RequiresGo:  "1.23",
			Templates:   []string{"default", "docs", "single", "page", "search", "404"},
			Tags:        []string{"latest", "block-themes", "full-site-editing", "dark-mode", "editor-style"},
		},
		{
			ID:          "minimalist-atelier",
			Title:       "Minimalist Atelier",
			Description: "Whitespace-forward portfolio, photography, and design case-study block theme with wide gallery layouts.",
			Version:     "1.1.0",
			Author:      "Atelier Press",
			AuthorURI:   "https://rawgo.dev",
			ThemeURI:    "https://rawgo.dev/themes/minimalist-atelier",
			PaletteTone: "light",
			BlockTheme:  true,
			RequiresWP:  "6.7",
			RequiresGo:  "1.23",
			Templates:   []string{"default", "portfolio", "single", "page", "archive", "404"},
			Tags:        []string{"latest", "popular", "block-themes", "portfolio", "wide-blocks", "featured-images"},
		},
		{
			ID:          "commerce-storefront-pro",
			Title:       "Commerce Storefront",
			Description: "Conversion-focused storefront, booking showcase, and event ticketing theme with clean call-to-action sections.",
			Version:     "1.3.0",
			Author:      "RawGo Commerce",
			AuthorURI:   "https://rawgo.dev",
			ThemeURI:    "https://rawgo.dev/themes/commerce-storefront-pro",
			PaletteTone: "light",
			BlockTheme:  false,
			RequiresWP:  "6.6",
			RequiresGo:  "1.23",
			Templates:   []string{"default", "landing", "single", "page", "archive", "404"},
			Tags:        []string{"featured", "e-commerce", "custom-logo", "custom-menu", "footer-widgets"},
		},
	}
}

func enrichThemeDefaults(th ThemeSpec) ThemeSpec {
	if th.Version == "" {
		th.Version = "1.0.0"
	}
	if th.Author == "" {
		th.Author = "RawGo Theme Author"
	}
	if th.PaletteTone == "" {
		th.PaletteTone = "light"
	}
	if th.RequiresWP == "" {
		th.RequiresWP = "6.7"
	}
	if th.RequiresGo == "" {
		th.RequiresGo = "1.23"
	}
	if len(th.Tags) == 0 {
		th.Tags = []string{"custom-colors", "custom-menu", "accessibility-ready"}
	}
	return th
}

// ActiveThemeForTenant resolves the active ThemeSpec for tenantID, honoring persisted tenant activation.
func (p *Panel) ActiveThemeForTenant(tenantID string) ThemeSpec {
	installed := p.ListInstalledThemes(tenantID)
	if p.cms != nil {
		p.cms.mu.RLock()
		var persistedActive string
		for _, rec := range p.cms.AppearanceThemes {
			if rec.TenantID == strings.TrimSpace(tenantID) && rec.IsActive && !rec.Deleted {
				persistedActive = rec.ThemeID
				break
			}
		}
		p.cms.mu.RUnlock()
		if persistedActive != "" {
			for _, th := range installed {
				if th.ID == persistedActive {
					return th
				}
			}
		}
	}
	base := p.ActiveTheme()
	for _, th := range installed {
		if th.ID == base.ID {
			return th
		}
	}
	if len(installed) > 0 {
		return installed[0]
	}
	return enrichThemeDefaults(base)
}

// ListInstalledThemes returns all installed themes for tenantID with active theme ordered first (matching wp-admin/themes.php),
// honoring Multisite Network-Enabled Themes when tenantID is a sub-site.
func (p *Panel) ListInstalledThemes(tenantID string) []ThemeSpec {
	all := p.listAllInstalledThemesUnfiltered(tenantID)
	tid := strings.TrimSpace(tenantID)
	if tid == "" || len(all) == 0 {
		return all
	}
	activeID := all[0].ID
	var out []ThemeSpec
	for _, th := range all {
		if th.ID == activeID || p.IsThemeAllowedForSite(tid, th.ID) {
			out = append(out, th)
		}
	}
	if len(out) == 0 {
		return all[:1]
	}
	return out
}

func (p *Panel) listAllInstalledThemesUnfiltered(tenantID string) []ThemeSpec {
	tid := strings.TrimSpace(tenantID)
	byID := make(map[string]ThemeSpec)
	for _, th := range p.Themes() {
		byID[th.ID] = enrichThemeDefaults(th)
	}

	var activeID string
	p.mu.RLock()
	activeID = p.activeThemeID
	p.mu.RUnlock()

	if p.cms != nil {
		p.cms.mu.RLock()
		for _, rec := range p.cms.AppearanceThemes {
			if rec.TenantID != tid {
				continue
			}
			if rec.Deleted {
				delete(byID, rec.ThemeID)
				continue
			}
			if rec.CustomSpec != nil {
				cp := enrichThemeDefaults(*rec.CustomSpec)
				cp.ID = rec.ThemeID
				byID[rec.ThemeID] = cp
			}
			if th, exists := byID[rec.ThemeID]; exists {
				th.AutoUpdate = rec.AutoUpdate
				if rec.CustomSpec != nil && rec.CustomSpec.Version != "" {
					th.Version = rec.CustomSpec.Version
					th.HasUpdate = rec.CustomSpec.HasUpdate
					th.AvailableVersion = rec.CustomSpec.AvailableVersion
				}
				if len(rec.FileOverrides) > 0 {
					if th.Files == nil {
						th.Files = make(map[string]string, len(rec.FileOverrides))
					} else {
						th.Files = maps2(th.Files)
					}
					for fk, fv := range rec.FileOverrides {
						th.Files[fk] = fv
					}
				}
				if len(rec.BinaryAssets) > 0 {
					if th.BinaryAssets == nil {
						th.BinaryAssets = make(map[string][]byte, len(rec.BinaryAssets))
					}
					for ak, av := range rec.BinaryAssets {
						th.BinaryAssets[ak] = append([]byte(nil), av...)
					}
				}
				byID[rec.ThemeID] = th
			}
			if rec.IsActive {
				activeID = rec.ThemeID
			}
		}
		p.cms.mu.RUnlock()
	}

	if _, ok := byID[activeID]; !ok {
		for k := range byID {
			activeID = k
			break
		}
	}

	out := make([]ThemeSpec, 0, len(byID))
	for _, th := range byID {
		out = append(out, th)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID == activeID && out[j].ID != activeID {
			return true
		}
		if out[j].ID == activeID && out[i].ID != activeID {
			return false
		}
		return out[i].Title < out[j].Title
	})
	return out
}

// ActivateThemeForTenant activates themeID for the operator's tenant, persists it in CMSState, and purges edge caches.
func (p *Panel) ActivateThemeForTenant(ctx context.Context, pr *Principal, themeID string) (ThemeSpec, error) {
	if err := p.checkCapability(ctx, pr, "theme.activate", "themes", "switch_themes"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "theme.activate", "themes", "edit_theme_options"); err2 != nil {
			return ThemeSpec{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	id := Slugify(themeID)
	if tid != "" && !p.IsNetworkSuperAdmin(pr) && !p.IsThemeAllowedForSite(tid, id) {
		return ThemeSpec{}, fmt.Errorf("%w: theme %q is not enabled for site %q", ErrForbidden, id, tid)
	}
	installed := p.ListInstalledThemes(tid)
	var target *ThemeSpec
	for i := range installed {
		if installed[i].ID == id {
			target = &installed[i]
			break
		}
	}
	if target == nil {
		return ThemeSpec{}, ErrNotFound
	}

	if tid == "" {
		p.mu.Lock()
		p.themes[id] = *target
		p.activeThemeID = id
		p.mu.Unlock()
	}

	if p.cms != nil {
		now := time.Now().UTC()
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		for k, rec := range p.cms.AppearanceThemes {
			if rec.TenantID == tid && rec.IsActive {
				rec.IsActive = false
				p.cms.AppearanceThemes[k] = rec
			}
		}
		key := v13TenantKey(tid, id)
		rec := p.cms.AppearanceThemes[key]
		rec.ThemeID = id
		rec.TenantID = tid
		rec.IsActive = true
		rec.Deleted = false
		rec.UpdatedAt = now
		p.cms.AppearanceThemes[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return ThemeSpec{}, err
		}
		p.cms.mu.Unlock()
	}

	p.invalidateTenantThemeSnapshots(tid, id)
	p.v10InvalidateTags(context.Background(), []string{"theme:active", "site"})
	if err := p.recordAudit(ctx, pr, "theme.activated", "themes", id, fmt.Sprintf("Activated theme %q", target.Title), nil); err != nil {
		return ThemeSpec{}, err
	}
	return *target, nil
}

// ToggleThemeAutoUpdate enables or disables automatic updates for an installed theme.
func (p *Panel) ToggleThemeAutoUpdate(ctx context.Context, pr *Principal, themeID string, enable bool) (ThemeSpec, error) {
	if err := p.checkCapability(ctx, pr, "theme.autoupdate", "themes", "edit_theme_options"); err != nil {
		return ThemeSpec{}, err
	}
	tid := effectiveTenantID(pr, true)
	id := Slugify(themeID)
	if tid != "" && !p.IsNetworkSuperAdmin(pr) && !p.IsThemeAllowedForSite(tid, id) {
		return ThemeSpec{}, fmt.Errorf("%w: theme %q is not enabled for site %q", ErrForbidden, id, tid)
	}
	installed := p.ListInstalledThemes(tid)
	var found *ThemeSpec
	for i := range installed {
		if installed[i].ID == id {
			found = &installed[i]
			break
		}
	}
	if found == nil {
		return ThemeSpec{}, ErrNotFound
	}
	found.AutoUpdate = enable
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, id)
		rec := p.cms.AppearanceThemes[key]
		rec.ThemeID = id
		rec.TenantID = tid
		rec.AutoUpdate = enable
		rec.UpdatedAt = time.Now().UTC()
		p.cms.AppearanceThemes[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return ThemeSpec{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "theme.autoupdate_toggled", "themes", id, fmt.Sprintf("Set auto-updates=%v for theme %q", enable, found.Title), nil)
	return *found, nil
}

// UpdateTheme applies an available update to an installed theme.
func (p *Panel) UpdateTheme(ctx context.Context, pr *Principal, themeID string) (ThemeSpec, error) {
	if err := p.checkCapability(ctx, pr, "theme.update", "themes", "edit_theme_options"); err != nil {
		return ThemeSpec{}, err
	}
	tid := effectiveTenantID(pr, true)
	id := Slugify(themeID)
	if tid != "" && !p.IsNetworkSuperAdmin(pr) && !p.IsThemeAllowedForSite(tid, id) {
		return ThemeSpec{}, fmt.Errorf("%w: theme %q is not enabled for site %q", ErrForbidden, id, tid)
	}
	installed := p.ListInstalledThemes(tid)
	var found *ThemeSpec
	for i := range installed {
		if installed[i].ID == id {
			found = &installed[i]
			break
		}
	}
	if found == nil {
		return ThemeSpec{}, ErrNotFound
	}
	if found.AvailableVersion != "" {
		found.Version = found.AvailableVersion
	}
	found.HasUpdate = false
	found.AvailableVersion = ""

	p.mu.Lock()
	if _, ok := p.themes[id]; ok {
		p.themes[id] = *found
	}
	p.mu.Unlock()

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, id)
		rec := p.cms.AppearanceThemes[key]
		rec.ThemeID = id
		rec.TenantID = tid
		cp := *found
		rec.CustomSpec = &cp
		rec.UpdatedAt = time.Now().UTC()
		p.cms.AppearanceThemes[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return ThemeSpec{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "theme.updated", "themes", id, fmt.Sprintf("Updated theme %q to v%s", found.Title, found.Version), nil)
	return *found, nil
}

// InstallCatalogTheme installs a theme from CatalogThemes() into the operator's site.
func (p *Panel) InstallCatalogTheme(ctx context.Context, pr *Principal, themeID string) (ThemeSpec, error) {
	if err := p.checkCapability(ctx, pr, "theme.install", "themes", "edit_theme_options"); err != nil {
		return ThemeSpec{}, err
	}
	tid := effectiveTenantID(pr, true)
	id := Slugify(themeID)
	var spec *ThemeSpec
	for _, c := range CatalogThemes() {
		if c.ID == id {
			cp := enrichThemeDefaults(c)
			spec = &cp
			break
		}
	}
	if spec == nil {
		for _, b := range DefaultThemes() {
			if b.ID == id {
				cp := enrichThemeDefaults(b)
				spec = &cp
				break
			}
		}
	}
	if spec == nil {
		return ThemeSpec{}, ErrNotFound
	}

	if tid == "" {
		p.mu.Lock()
		p.themes[id] = *spec
		p.mu.Unlock()
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, id)
		rec := p.cms.AppearanceThemes[key]
		rec.ThemeID = id
		rec.TenantID = tid
		rec.Deleted = false
		cp := *spec
		rec.CustomSpec = &cp
		rec.UpdatedAt = time.Now().UTC()
		p.cms.AppearanceThemes[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return ThemeSpec{}, err
		}
		p.cms.mu.Unlock()
	}
	p.invalidateTenantThemeSnapshots(tid, id)
	_ = p.recordAudit(ctx, pr, "theme.installed", "themes", id, fmt.Sprintf("Installed theme %q (v%s)", spec.Title, spec.Version), nil)
	return *spec, nil
}

// InstallUploadedThemeBundle parses and installs a WordPress-style .zip theme archive (style.css + theme.json + templates)
// or a portable JSON ThemeSpec bundle with strict Zip-Slip and decompression bounds.
func (p *Panel) InstallUploadedThemeBundle(ctx context.Context, pr *Principal, filename string, raw []byte) (ThemeSpec, error) {
	if err := p.checkCapability(ctx, pr, "theme.upload", "themes", "edit_theme_options"); err != nil {
		return ThemeSpec{}, err
	}
	if len(raw) == 0 {
		return ThemeSpec{}, errors.New("admin: uploaded theme package is empty")
	}
	if len(raw) > 8*1024*1024 {
		return ThemeSpec{}, errors.New("admin: uploaded theme package exceeds 8 MiB limit")
	}
	tid := effectiveTenantID(pr, true)

	var spec ThemeSpec
	files := make(map[string]string)
	binaryAssets := make(map[string][]byte)
	var extractedBladeCSS []string
	var themeJSONRaw []byte

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if err := json.Unmarshal(trimmed, &spec); err != nil {
			return ThemeSpec{}, fmt.Errorf("admin: invalid JSON theme manifest: %w", err)
		}
	} else {
		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return ThemeSpec{}, fmt.Errorf("admin: invalid theme .zip archive: %w", err)
		}
		if len(zr.File) > 128 {
			return ThemeSpec{}, errors.New("admin: theme archive exceeds 128 file limit")
		}
		var totalBytes int64
		for _, zf := range zr.File {
			if zf.Mode()&fs.ModeSymlink != 0 {
				return ThemeSpec{}, errors.New("admin: symlink entry denied in theme archive")
			}
			if strings.ContainsRune(zf.Name, 0) || strings.ContainsRune(zf.Name, '\\') {
				return ThemeSpec{}, errors.New("admin: unsafe path separator in theme archive")
			}
			trimmedName := strings.TrimSpace(zf.Name)
			if strings.HasPrefix(trimmedName, "/") || (len(trimmedName) >= 2 && trimmedName[1] == ':') {
				return ThemeSpec{}, errors.New("admin: absolute or drive-qualified path in theme archive")
			}
			if zf.FileInfo().IsDir() {
				continue
			}
			cleanName := strings.TrimPrefix(trimmedName, "/")
			if strings.Contains(cleanName, "..") || cleanName == "" {
				return ThemeSpec{}, errors.New("admin: unsafe path in theme archive")
			}
			// Strip optional single top-level theme directory (e.g., my-theme/style.css -> style.css)
			if slashIdx := strings.IndexByte(cleanName, '/'); slashIdx > 0 {
				firstSeg := cleanName[:slashIdx]
				rest := cleanName[slashIdx+1:]
				if firstSeg != "templates" && firstSeg != "layouts" && firstSeg != "parts" && firstSeg != "components" && firstSeg != "patterns" && firstSeg != "assets" {
					if spec.ID == "" {
						spec.ID = Slugify(firstSeg)
					}
					cleanName = rest
				}
			}
			isAsset := strings.HasPrefix(cleanName, "assets/")
			isPattern := strings.HasPrefix(cleanName, "patterns/") && strings.HasSuffix(cleanName, ".json")
			if !isAsset && !isPattern && !isAllowedThemeEditorFile(cleanName) {
				continue
			}
			maxEntry := int64(512 * 1024)
			if isAsset {
				maxEntry = v16MaxThemeAssetBytes
			}
			rc, err := zf.Open()
			if err != nil {
				return ThemeSpec{}, err
			}
			contentBytes, err := io.ReadAll(io.LimitReader(rc, maxEntry+1))
			_ = rc.Close()
			if err != nil {
				return ThemeSpec{}, err
			}
			if int64(len(contentBytes)) > maxEntry {
				return ThemeSpec{}, fmt.Errorf("admin: theme file %q exceeds size limit", cleanName)
			}
			totalBytes += int64(len(contentBytes))
			if totalBytes > 8*1024*1024 {
				return ThemeSpec{}, errors.New("admin: decompressed theme archive exceeds 8 MiB limit")
			}
			if isAsset {
				if err := ValidateAdminThemeAssetBytes(cleanName, contentBytes); err != nil {
					return ThemeSpec{}, err
				}
				binaryAssets[strings.TrimPrefix(cleanName, "assets/")] = contentBytes
				continue
			}
			if cleanName == "style.css" {
				safeCSS, cssErr := SanitizeAndRewriteAdminThemeCSS(string(contentBytes), "", "")
				if cssErr != nil {
					return ThemeSpec{}, cssErr
				}
				files[cleanName] = safeCSS
				parseWPStyleCSSHeader(safeCSS, &spec)
				continue
			}
			if cleanName != "theme.json" && !isPattern {
				extCSS, cleaned := ExtractAdminBladeThemeHeaderAndStyles(string(contentBytes), &spec)
				if extCSS != "" {
					safeCSS, cssErr := SanitizeAndRewriteAdminThemeCSS(extCSS, "", "")
					if cssErr != nil {
						return ThemeSpec{}, cssErr
					}
					extractedBladeCSS = append(extractedBladeCSS, safeCSS)
				}
				files[cleanName] = cleaned
				continue
			}
			files[cleanName] = string(contentBytes)
			if cleanName == "theme.json" {
				themeJSONRaw = contentBytes
				spec.BlockTheme = true
				var doc rawgoPortableThemeJSON
				if json.Unmarshal(contentBytes, &doc) == nil {
					if spec.Title == "" && doc.RawGo.Title != "" {
						spec.Title = doc.RawGo.Title
					} else if spec.Title == "" && doc.Title != "" {
						spec.Title = doc.Title
					}
					if spec.ID == "" && doc.RawGo.ID != "" {
						spec.ID = Slugify(doc.RawGo.ID)
					}
					if spec.ChildOf == "" && doc.RawGo.Parent != "" {
						spec.ChildOf = Slugify(doc.RawGo.Parent)
					}
					if spec.PaletteTone == "" && doc.RawGo.PaletteTone != "" {
						spec.PaletteTone = doc.RawGo.PaletteTone
					}
				}
			}
		}
		if len(extractedBladeCSS) > 0 {
			joined := strings.Join(extractedBladeCSS, "\n")
			if files["style.css"] != "" {
				files["style.css"] = files["style.css"] + "\n" + joined
			} else {
				files["style.css"] = joined
			}
		}
		if spec.Title == "" && len(files) == 0 && len(binaryAssets) == 0 {
			return ThemeSpec{}, errors.New("admin: theme archive is missing a valid style.css, theme.json, or layout.blade.html")
		}
	}

	baseSlug := strings.TrimSuffix(strings.TrimSuffix(filename, ".zip"), ".json")
	if spec.ID == "" {
		if spec.Title != "" {
			spec.ID = Slugify(spec.Title)
		} else {
			spec.ID = Slugify(baseSlug)
		}
	} else {
		spec.ID = Slugify(spec.ID)
	}
	if spec.ID == "" {
		return ThemeSpec{}, errors.New("admin: theme slug could not be determined")
	}
	if spec.Title == "" {
		spec.Title = spec.ID
	}
	spec = enrichThemeDefaults(spec)
	spec.CustomUploaded = true
	if len(files) > 0 {
		if spec.Files == nil {
			spec.Files = make(map[string]string, len(files))
		}
		for k, v := range files {
			spec.Files[k] = v
		}
	}

	if len(binaryAssets) > 0 {
		spec.BinaryAssets = make(map[string][]byte, len(binaryAssets))
		for k, v := range binaryAssets {
			spec.BinaryAssets[k] = append([]byte(nil), v...)
		}
	}

	if tid == "" {
		p.mu.Lock()
		p.themes[spec.ID] = spec
		p.mu.Unlock()
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, spec.ID)
		rec := p.cms.AppearanceThemes[key]
		rec.ThemeID = spec.ID
		rec.TenantID = tid
		rec.Deleted = false
		cp := spec
		rec.CustomSpec = &cp
		if len(spec.Files) > 0 {
			rec.FileOverrides = maps2(spec.Files)
		}
		if len(spec.BinaryAssets) > 0 {
			rec.BinaryAssets = make(map[string][]byte, len(spec.BinaryAssets))
			for k, v := range spec.BinaryAssets {
				rec.BinaryAssets[k] = append([]byte(nil), v...)
			}
		}
		rec.UpdatedAt = time.Now().UTC()
		p.cms.AppearanceThemes[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return ThemeSpec{}, err
		}
		p.cms.mu.Unlock()
	}

	if len(themeJSONRaw) > 0 {
		_, _ = p.ImportThemeJSON(ctx, pr, spec.ID, themeJSONRaw)
	}
	p.invalidateTenantThemeSnapshots(tid, spec.ID)

	_ = p.recordAudit(ctx, pr, "theme.uploaded", "themes", spec.ID, fmt.Sprintf("Uploaded and installed theme %q (v%s)", spec.Title, spec.Version), nil)
	return spec, nil
}

func parseWPStyleCSSHeader(css string, out *ThemeSpec) {
	lines := strings.Split(css, "\n")
	if len(lines) > 80 {
		lines = lines[:80]
	}
	for _, ln := range lines {
		colon := strings.IndexByte(ln, ':')
		if colon <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(strings.TrimLeft(ln[:colon], "/* \t")))
		v := strings.TrimSpace(strings.TrimRight(ln[colon+1:], "*/ \t\r"))
		if v == "" {
			continue
		}
		switch k {
		case "theme name":
			out.Title = v
		case "theme uri":
			out.ThemeURI = v
		case "author":
			out.Author = v
		case "author uri":
			out.AuthorURI = v
		case "description":
			out.Description = v
		case "version":
			out.Version = v
		case "template":
			out.ChildOf = Slugify(v)
		case "requires at least":
			out.RequiresWP = v
		case "tags":
			parts := strings.Split(v, ",")
			var tags []string
			for _, pt := range parts {
				if s := Slugify(pt); s != "" {
					tags = append(tags, s)
				}
			}
			if len(tags) > 0 {
				out.Tags = tags
			}
		}
	}
}

// DeleteInstalledTheme deletes an inactive theme for the tenant. Active themes cannot be deleted (matching WordPress).
func (p *Panel) DeleteInstalledTheme(ctx context.Context, pr *Principal, themeID string) error {
	if err := p.checkCapability(ctx, pr, "theme.delete", "themes", "delete_themes"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "theme.delete", "themes", "edit_theme_options"); err2 != nil {
			return err2
		}
	}
	tid := effectiveTenantID(pr, true)
	id := Slugify(themeID)
	active := p.ActiveThemeForTenant(tid)
	if active.ID == id {
		return fmt.Errorf("%w: cannot delete the active theme %q", ErrConflict, active.Title)
	}
	installed := p.ListInstalledThemes(tid)
	if len(installed) <= 1 {
		return fmt.Errorf("%w: at least one theme must remain installed", ErrConflict)
	}
	exists := false
	var title string
	for _, th := range installed {
		if th.ID == id {
			exists = true
			title = th.Title
			break
		}
	}
	if !exists {
		return ErrNotFound
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, id)
		rec := p.cms.AppearanceThemes[key]
		rec.ThemeID = id
		rec.TenantID = tid
		rec.IsActive = false
		rec.Deleted = true
		rec.UpdatedAt = time.Now().UTC()
		p.cms.AppearanceThemes[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return err
		}
		p.cms.mu.Unlock()
	}
	return p.recordAudit(ctx, pr, "theme.deleted", "themes", id, fmt.Sprintf("Deleted inactive theme %q", title), nil)
}

func isAllowedThemeEditorFile(rel string) bool {
	if rel == "style.css" || rel == "theme.json" || rel == "layout.blade.html" || rel == "index.blade.html" {
		return true
	}
	if strings.Contains(rel, "..") || strings.ContainsRune(rel, '\\') || strings.HasPrefix(rel, "/") {
		return false
	}
	for _, dir := range []string{"templates/", "layouts/", "parts/", "components/"} {
		if strings.HasPrefix(rel, dir) && (strings.HasSuffix(rel, ".html") || strings.HasSuffix(rel, ".blade.html")) {
			return true
		}
	}
	return false
}

// ThemeEditorFileLabels returns human-friendly WordPress Theme File Editor labels in canonical order.
func ThemeEditorFileLabels() [][2]string {
	return [][2]string{
		{"style.css", "Stylesheet"},
		{"theme.json", "Theme Configuration"},
		{"templates/index.html", "Main Index Template"},
		{"templates/single.html", "Single Post"},
		{"templates/page.html", "Single Page"},
		{"templates/archive.html", "Archives"},
		{"templates/search.html", "Search Results"},
		{"templates/404.html", "404 Template"},
		{"parts/header.html", "Theme Header"},
		{"parts/footer.html", "Theme Footer"},
	}
}

// GetThemeFiles returns the resolved virtual file map for (tenantID, themeID) in Theme File Editor.
func (p *Panel) GetThemeFiles(tenantID, themeID string) map[string]string {
	tid := strings.TrimSpace(tenantID)
	installed := p.ListInstalledThemes(tid)
	var th ThemeSpec
	found := false
	for _, cand := range installed {
		if cand.ID == Slugify(themeID) {
			th = cand
			found = true
			break
		}
	}
	if !found {
		th = p.ActiveThemeForTenant(tid)
	}
	themeJSONBytes, _ := p.ExportThemeJSON(tid, th.ID)
	gs := p.GetThemeGlobalStyles(tid, th.ID)

	out := map[string]string{
		"style.css": fmt.Sprintf(
			"/*\nTheme Name: %s\nTheme URI: %s\nAuthor: %s\nAuthor URI: %s\nDescription: %s\nVersion: %s\nRequires at least: %s\nTags: %s\n*/\n\n/* Theme custom rules compiled alongside theme.json tokens */\n.wp-site-blocks {\n  background-color: %s;\n  color: %s;\n}\n",
			th.Title, th.ThemeURI, th.Author, th.AuthorURI, th.Description, th.Version, th.RequiresWP, strings.Join(th.Tags, ", "),
			gs.BackgroundColor, gs.TextColor,
		),
		"theme.json":             string(themeJSONBytes),
		"templates/index.html":   "<main id=\"wp--skip-link--target\" class=\"wp-block-group wp-block-main\">{{content}}</main>\n",
		"templates/single.html":  "<main id=\"wp--skip-link--target\" class=\"wp-block-group wp-block-constrained\">{{content}}</main>\n",
		"templates/page.html":    "<main id=\"wp--skip-link--target\" class=\"wp-block-group wp-block-constrained\">{{content}}</main>\n",
		"templates/archive.html": "<main id=\"wp--skip-link--target\" class=\"wp-block-group wp-block-main\">{{content}}</main>\n",
		"templates/search.html":  "<main id=\"wp--skip-link--target\" class=\"wp-block-group wp-block-main\">{{content}}</main>\n",
		"templates/404.html":     "<main id=\"wp--skip-link--target\" class=\"wp-block-group wp-block-constrained\">{{content}}</main>\n",
		"parts/header.html":      "<header class=\"wp-block-template-header\">\n  <div class=\"wp-block-header-inner\">\n    <div><p class=\"wp-block-site-title\"><a href=\"{{home_url}}\">{{site_title}}</a></p><p class=\"wp-block-site-tagline\">{{site_tagline}}</p></div>\n    <nav class=\"wp-block-navigation\" aria-label=\"Primary\">{{nav_primary}}</nav>\n  </div>\n</header>\n",
		"parts/footer.html":      fmt.Sprintf("<footer class=\"wp-block-template-footer\">\n  {{footer_widgets}}{{nav_footer}}\n  <div class=\"wp-block-footer-inner\">\n    <span>{{footer_credit}}</span>\n  </div>\n</footer>\n"),
	}
	for k, v := range th.Files {
		if isAllowedThemeEditorFile(k) && strings.TrimSpace(v) != "" {
			out[k] = v
		}
	}
	return out
}

// SaveThemeFile validates and persists an edited file in Appearance -> Theme File Editor.
func (p *Panel) SaveThemeFile(ctx context.Context, pr *Principal, themeID, relPath, content string) error {
	if err := p.checkCapability(ctx, pr, "theme.file.save", "themes", "edit_themes"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "theme.file.save", "themes", "manage_options"); err2 != nil {
			return err2
		}
	}
	if !isAllowedThemeEditorFile(relPath) {
		return fmt.Errorf("admin: unsupported theme file path %q", relPath)
	}
	if len(content) > 256*1024 {
		return errors.New("admin: theme file exceeds 256 KiB limit")
	}
	tid := effectiveTenantID(pr, true)
	id := Slugify(themeID)
	if tid != "" && !p.IsNetworkSuperAdmin(pr) && !p.IsThemeAllowedForSite(tid, id) {
		return fmt.Errorf("%w: theme %q is not enabled for site %q", ErrForbidden, id, tid)
	}
	installed := p.ListInstalledThemes(tid)
	found := false
	for _, th := range installed {
		if th.ID == id {
			found = true
			break
		}
	}
	if !found {
		return ErrNotFound
	}

	switch relPath {
	case "theme.json":
		if _, err := p.ImportThemeJSON(ctx, pr, id, []byte(content)); err != nil {
			return err
		}
	case "style.css":
		cleanCSS, err := SanitizeCustomStylesheetCSS(content)
		if err != nil {
			return err
		}
		content = cleanCSS
	default:
		low := strings.ToLower(content)
		if strings.Contains(low, "<script") || strings.Contains(low, "javascript:") || strings.Contains(low, " onerror=") || strings.Contains(low, " onclick=") {
			return errors.New("admin: inline scripts and event handlers are forbidden in theme templates")
		}
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, id)
		rec := p.cms.AppearanceThemes[key]
		rec.ThemeID = id
		rec.TenantID = tid
		if rec.FileOverrides == nil {
			rec.FileOverrides = make(map[string]string)
		}
		rec.FileOverrides[relPath] = content
		rec.UpdatedAt = time.Now().UTC()
		p.cms.AppearanceThemes[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return err
		}
		p.cms.mu.Unlock()
	}
	p.appendThemeRevision(tid, id, pr, "Edited theme file "+relPath)
	p.invalidateTenantThemeSnapshots(tid, id)
	p.v10InvalidateTags(context.Background(), []string{"theme:active", "site"})
	return p.recordAudit(ctx, pr, "theme.file.saved", "themes", id, fmt.Sprintf("Updated theme file %q in %q", relPath, id), nil)
}

// ============================================================================
// 2. Live Customizer (customize.php) & Strict-CSP Additional CSS Compiler
// ============================================================================

// SanitizeCustomStylesheetCSS validates operator-authored CSS in Customizer Additional CSS and style.css
// using an escape-decoding lexical scanner so obfuscated @import/url()/expression() payloads are blocked.
func SanitizeCustomStylesheetCSS(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 64*1024 {
		return "", errors.New("admin: custom CSS exceeds 64 KiB limit")
	}
	return SanitizeAdminStylesheetCSS(trimmed)
}

// GetCustomizerState resolves the current Customizer state for (tenantID, themeID), optionally overlaying an unpublished draft.
func (p *Panel) GetCustomizerState(tenantID, themeID string, includeDraft bool) CustomizerChangeset {
	tid := strings.TrimSpace(tenantID)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	siteTitle, tagline := p.resolveSiteIdentity(tid)
	gs := p.GetThemeGlobalStyles(tid, thID)
	settings := p.GetSettingsValues(tid)
	showOnFront := "posts"
	pageOnFront := ""
	pageForPosts := ""
	if rd := settings["reading"]; rd != nil {
		if sf := strings.TrimSpace(fmt.Sprint(rd["show_on_front"])); sf == "page" || sf == "posts" {
			showOnFront = sf
		}
		if pf := strings.TrimSpace(fmt.Sprint(rd["page_on_front"])); pf != "" && pf != "<nil>" {
			pageOnFront = pf
		}
		if pp := strings.TrimSpace(fmt.Sprint(rd["page_for_posts"])); pp != "" && pp != "<nil>" {
			pageForPosts = pp
		}
	}

	out := CustomizerChangeset{
		ThemeID:             thID,
		TenantID:            tid,
		Status:              "published",
		SiteTitle:           siteTitle,
		Tagline:             tagline,
		DisplayHeaderText:   gs.HeaderTaglineVisible,
		BackgroundColor:     gs.BackgroundColor,
		SurfaceColor:        gs.SurfaceColor,
		TextColor:           gs.TextColor,
		PrimaryColor:        gs.PrimaryColor,
		DarkBackgroundColor: gs.DarkBackgroundColor,
		DarkSurfaceColor:    gs.DarkSurfaceColor,
		DarkTextColor:       gs.DarkTextColor,
		DarkPrimaryColor:    gs.DarkPrimaryColor,
		ColorSchemeMode:     gs.ColorSchemeMode,
		FontFamilyBody:      gs.FontFamilyBody,
		FontFamilyHeading:   gs.FontFamilyHeading,
		BaseFontSize:        gs.BaseFontSize,
		LineHeight:          gs.LineHeight,
		ContentSize:         gs.ContentSize,
		WideSize:            gs.WideSize,
		RadiusMd:            gs.RadiusMd,
		FooterCreditText:    gs.FooterCreditText,
		ShowOnFront:         showOnFront,
		PageOnFront:         pageOnFront,
		PageForPosts:        pageForPosts,
		MenuLocations:       p.GetMenuLocations(tid),
	}

	if p.cms != nil {
		p.cms.mu.RLock()
		saved, ok := p.cms.AppearanceCustomizer[v13TenantKey(tid, thID)]
		p.cms.mu.RUnlock()
		if ok {
			out.SiteIconText = saved.SiteIconText
			out.LogoMediaID = saved.LogoMediaID
			out.HeaderImageMediaID = saved.HeaderImageMediaID
			out.HeaderBannerHeight = saved.HeaderBannerHeight
			out.HeaderOverlayText = saved.HeaderOverlayText
			out.BackgroundImageMediaID = saved.BackgroundImageMediaID
			out.BackgroundSize = saved.BackgroundSize
			out.AdditionalCSS = saved.AdditionalCSS
			out.DraftChangeset = saved.DraftChangeset
			out.UpdatedAt = saved.UpdatedAt
			if includeDraft && saved.DraftChangeset != nil {
				d := saved.DraftChangeset
				out.Status = "draft"
				if d.SiteTitle != "" {
					out.SiteTitle = d.SiteTitle
				}
				out.Tagline = d.Tagline
				out.DisplayHeaderText = d.DisplayHeaderText
				if d.SiteIconText != "" {
					out.SiteIconText = d.SiteIconText
				}
				if d.LogoMediaID != "" {
					out.LogoMediaID = d.LogoMediaID
				}
				out.HeaderImageMediaID = d.HeaderImageMediaID
				if d.HeaderBannerHeight != "" {
					out.HeaderBannerHeight = d.HeaderBannerHeight
				}
				out.HeaderOverlayText = d.HeaderOverlayText
				out.BackgroundImageMediaID = d.BackgroundImageMediaID
				if d.BackgroundSize != "" {
					out.BackgroundSize = d.BackgroundSize
				}
				if d.BackgroundColor != "" {
					out.BackgroundColor = d.BackgroundColor
				}
				if d.SurfaceColor != "" {
					out.SurfaceColor = d.SurfaceColor
				}
				if d.TextColor != "" {
					out.TextColor = d.TextColor
				}
				if d.PrimaryColor != "" {
					out.PrimaryColor = d.PrimaryColor
				}
				if d.DarkBackgroundColor != "" {
					out.DarkBackgroundColor = d.DarkBackgroundColor
				}
				if d.DarkSurfaceColor != "" {
					out.DarkSurfaceColor = d.DarkSurfaceColor
				}
				if d.DarkTextColor != "" {
					out.DarkTextColor = d.DarkTextColor
				}
				if d.DarkPrimaryColor != "" {
					out.DarkPrimaryColor = d.DarkPrimaryColor
				}
				if d.ColorSchemeMode != "" {
					out.ColorSchemeMode = d.ColorSchemeMode
				}
				if d.FontFamilyBody != "" {
					out.FontFamilyBody = d.FontFamilyBody
				}
				if d.FontFamilyHeading != "" {
					out.FontFamilyHeading = d.FontFamilyHeading
				}
				if d.BaseFontSize != "" {
					out.BaseFontSize = d.BaseFontSize
				}
				if d.LineHeight != "" {
					out.LineHeight = d.LineHeight
				}
				if d.ContentSize != "" {
					out.ContentSize = d.ContentSize
				}
				if d.WideSize != "" {
					out.WideSize = d.WideSize
				}
				if d.RadiusMd != "" {
					out.RadiusMd = d.RadiusMd
				}
				if d.FooterCreditText != "" {
					out.FooterCreditText = d.FooterCreditText
				}
				if d.ShowOnFront == "page" || d.ShowOnFront == "posts" {
					out.ShowOnFront = d.ShowOnFront
				}
				out.PageOnFront = d.PageOnFront
				out.PageForPosts = d.PageForPosts
				if len(d.MenuLocations) > 0 {
					out.MenuLocations = maps2(d.MenuLocations)
				}
				out.AdditionalCSS = d.AdditionalCSS
			}
		}
	}
	return out
}

// SaveCustomizerChangeset validates and either saves a Draft Customizer changeset or Publishes live changes
// across Site Identity, ThemeGlobalStyles, Reading Homepage settings, Menu Locations, and Additional CSS.
func (p *Panel) SaveCustomizerChangeset(ctx context.Context, pr *Principal, in CustomizerChangeset, publish bool) (CustomizerChangeset, error) {
	if err := p.checkCapability(ctx, pr, "customizer.save", "themes", "customize"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "customizer.save", "themes", "edit_theme_options"); err2 != nil {
			return CustomizerChangeset{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(in.ThemeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	cleanCSS, err := SanitizeCustomStylesheetCSS(in.AdditionalCSS)
	if err != nil {
		return CustomizerChangeset{}, err
	}
	in.AdditionalCSS = cleanCSS
	if in.ShowOnFront != "page" {
		in.ShowOnFront = "posts"
	}

	now := time.Now().UTC()
	key := v13TenantKey(tid, thID)

	if !publish {
		draft := &CustomizerDraft{
			SiteTitle:              strings.TrimSpace(in.SiteTitle),
			Tagline:                strings.TrimSpace(in.Tagline),
			DisplayHeaderText:      in.DisplayHeaderText,
			SiteIconText:           truncateRunes(strings.TrimSpace(in.SiteIconText), 8),
			LogoMediaID:            strings.TrimSpace(in.LogoMediaID),
			HeaderImageMediaID:     strings.TrimSpace(in.HeaderImageMediaID),
			HeaderBannerHeight:     strings.TrimSpace(in.HeaderBannerHeight),
			HeaderOverlayText:      strings.TrimSpace(in.HeaderOverlayText),
			BackgroundImageMediaID: strings.TrimSpace(in.BackgroundImageMediaID),
			BackgroundSize:         strings.TrimSpace(in.BackgroundSize),
			BackgroundColor:        in.BackgroundColor,
			SurfaceColor:           in.SurfaceColor,
			TextColor:              in.TextColor,
			PrimaryColor:           in.PrimaryColor,
			DarkBackgroundColor:    in.DarkBackgroundColor,
			DarkSurfaceColor:       in.DarkSurfaceColor,
			DarkTextColor:          in.DarkTextColor,
			DarkPrimaryColor:       in.DarkPrimaryColor,
			ColorSchemeMode:        in.ColorSchemeMode,
			FontFamilyBody:         strings.TrimSpace(in.FontFamilyBody),
			FontFamilyHeading:      strings.TrimSpace(in.FontFamilyHeading),
			BaseFontSize:           strings.TrimSpace(in.BaseFontSize),
			LineHeight:             strings.TrimSpace(in.LineHeight),
			ContentSize:            strings.TrimSpace(in.ContentSize),
			WideSize:               strings.TrimSpace(in.WideSize),
			RadiusMd:               strings.TrimSpace(in.RadiusMd),
			FooterCreditText:       in.FooterCreditText,
			ShowOnFront:            in.ShowOnFront,
			PageOnFront:            strings.TrimSpace(in.PageOnFront),
			PageForPosts:           strings.TrimSpace(in.PageForPosts),
			MenuLocations:          maps2(in.MenuLocations),
			AdditionalCSS:          cleanCSS,
			SavedAt:                now,
		}
		if p.cms != nil {
			p.cms.mu.Lock()
			p.cms.ensureV13MapsLocked()
			cur := p.cms.AppearanceCustomizer[key]
			cur.ThemeID = thID
			cur.TenantID = tid
			cur.DraftChangeset = draft
			cur.UpdatedAt = now
			p.cms.AppearanceCustomizer[key] = cur
			if err := p.cms.persistLocked(); err != nil {
				p.cms.mu.Unlock()
				return CustomizerChangeset{}, err
			}
			p.cms.mu.Unlock()
		}
		p.invalidateTenantThemeSnapshots(tid, thID)
		_ = p.recordAudit(ctx, pr, "customizer.draft_saved", "themes", thID, fmt.Sprintf("Saved Customizer draft changeset for %q", thID), nil)
		return p.GetCustomizerState(tid, thID, true), nil
	}

	// Publish live: sync ThemeGlobalStyles, General & Reading settings, Menu Locations, Media, and Additional CSS.
	gs := p.GetThemeGlobalStyles(tid, thID)
	if in.BackgroundColor != "" {
		gs.BackgroundColor = in.BackgroundColor
	}
	if in.SurfaceColor != "" {
		gs.SurfaceColor = in.SurfaceColor
	}
	if in.TextColor != "" {
		gs.TextColor = in.TextColor
	}
	if in.PrimaryColor != "" {
		gs.PrimaryColor = in.PrimaryColor
	}
	if in.DarkBackgroundColor != "" {
		gs.DarkBackgroundColor = in.DarkBackgroundColor
	}
	if in.DarkSurfaceColor != "" {
		gs.DarkSurfaceColor = in.DarkSurfaceColor
	}
	if in.DarkTextColor != "" {
		gs.DarkTextColor = in.DarkTextColor
	}
	if in.DarkPrimaryColor != "" {
		gs.DarkPrimaryColor = in.DarkPrimaryColor
	}
	if in.ColorSchemeMode != "" {
		gs.ColorSchemeMode = in.ColorSchemeMode
	}
	if strings.TrimSpace(in.FontFamilyBody) != "" {
		gs.FontFamilyBody = strings.TrimSpace(in.FontFamilyBody)
	}
	if strings.TrimSpace(in.FontFamilyHeading) != "" {
		gs.FontFamilyHeading = strings.TrimSpace(in.FontFamilyHeading)
	}
	if strings.TrimSpace(in.BaseFontSize) != "" {
		gs.BaseFontSize = strings.TrimSpace(in.BaseFontSize)
	}
	if strings.TrimSpace(in.LineHeight) != "" {
		gs.LineHeight = strings.TrimSpace(in.LineHeight)
	}
	if strings.TrimSpace(in.ContentSize) != "" {
		gs.ContentSize = strings.TrimSpace(in.ContentSize)
	}
	if strings.TrimSpace(in.WideSize) != "" {
		gs.WideSize = strings.TrimSpace(in.WideSize)
	}
	if strings.TrimSpace(in.RadiusMd) != "" {
		gs.RadiusMd = strings.TrimSpace(in.RadiusMd)
	}
	gs.HeaderTaglineVisible = in.DisplayHeaderText
	if strings.TrimSpace(in.FooterCreditText) != "" {
		gs.FooterCreditText = strings.TrimSpace(in.FooterCreditText)
	}
	if _, err := p.SaveThemeGlobalStyles(ctx, pr, gs); err != nil {
		return CustomizerChangeset{}, err
	}

	if len(in.MenuLocations) > 0 {
		_ = p.SaveMenuLocations(ctx, pr, in.MenuLocations)
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		genKey := settingsTenantGroupKey(tid, "general")
		genRec := cloneRecord(p.cms.Settings[genKey])
		if genRec == nil {
			genRec = make(Record)
		}
		if strings.TrimSpace(in.SiteTitle) != "" {
			genRec["site_title"] = strings.TrimSpace(in.SiteTitle)
			genRec["blogname"] = strings.TrimSpace(in.SiteTitle)
		}
		genRec["tagline"] = strings.TrimSpace(in.Tagline)
		genRec["blogdescription"] = strings.TrimSpace(in.Tagline)
		p.cms.Settings[genKey] = genRec

		rdKey := settingsTenantGroupKey(tid, "reading")
		rdRec := cloneRecord(p.cms.Settings[rdKey])
		if rdRec == nil {
			rdRec = make(Record)
		}
		rdRec["show_on_front"] = in.ShowOnFront
		rdRec["page_on_front"] = strings.TrimSpace(in.PageOnFront)
		rdRec["page_for_posts"] = strings.TrimSpace(in.PageForPosts)
		p.cms.Settings[rdKey] = rdRec

		cur := p.cms.AppearanceCustomizer[key]
		cur.ThemeID = thID
		cur.TenantID = tid
		cur.Status = "published"
		cur.SiteIconText = truncateRunes(strings.TrimSpace(in.SiteIconText), 8)
		cur.LogoMediaID = strings.TrimSpace(in.LogoMediaID)
		cur.HeaderImageMediaID = strings.TrimSpace(in.HeaderImageMediaID)
		cur.HeaderBannerHeight = strings.TrimSpace(in.HeaderBannerHeight)
		cur.HeaderOverlayText = strings.TrimSpace(in.HeaderOverlayText)
		cur.BackgroundImageMediaID = strings.TrimSpace(in.BackgroundImageMediaID)
		cur.BackgroundSize = strings.TrimSpace(in.BackgroundSize)
		cur.AdditionalCSS = cleanCSS
		cur.DraftChangeset = nil
		cur.UpdatedAt = now
		p.cms.AppearanceCustomizer[key] = cur

		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return CustomizerChangeset{}, err
		}
		p.cms.mu.Unlock()
	}

	if cleanCSS != "" {
		p.appendAdditionalCSSRevision(tid, thID, pr, cleanCSS, "Published Live Customizer CSS")
	}
	p.appendThemeRevision(tid, thID, pr, "Published Live Customizer changes")
	p.invalidateTenantThemeSnapshots(tid, thID)
	p.v10InvalidateTags(ctx, []string{"theme:active", "options:general", "options:reading", "site"})
	_ = p.recordAudit(ctx, pr, "customizer.published", "themes", thID, fmt.Sprintf("Published Live Customizer changes for theme %q", thID), nil)
	return p.GetCustomizerState(tid, thID, false), nil
}

func settingsTenantGroupKey(tid, group string) string {
	g := Slugify(group)
	if strings.TrimSpace(tid) == "" {
		return g
	}
	return strings.TrimSpace(tid) + ":" + g
}

// CompileTenantThemeCSS returns the precompiled 5-layer CSS from the tenant's lock-free atomic snapshot.
func (p *Panel) CompileTenantThemeCSS(tenantID, themeID string, includeDraft bool) string {
	return p.ResolveTenantThemeSnapshot(tenantID, themeID, includeDraft).CSS
}

// ============================================================================
// 3. Native WordPress Widgets & Inactive Widgets Engine (widgets.php)
// ============================================================================

// DefaultWidgetAreas returns the registered theme widget areas in Appearance -> Widgets.
func DefaultWidgetAreas() []WidgetAreaSpec {
	return []WidgetAreaSpec{
		{ID: "primary-sidebar", Name: "Primary Sidebar", Description: "Add widgets here to appear in your blog and archive sidebar."},
		{ID: "header-banner", Name: "Header Banner", Description: "Optional announcement or search bar displayed below the site masthead."},
		{ID: "footer-1", Name: "Footer Column 1", Description: "First column in the site footer colophon."},
		{ID: "footer-2", Name: "Footer Column 2", Description: "Second column in the site footer colophon."},
		{ID: "footer-3", Name: "Footer Column 3", Description: "Third column in the site footer colophon."},
	}
}

// AvailableWidgetTypes returns built-in WordPress core widget types plus any widgets contributed by active plugins.
func (p *Panel) AvailableWidgetTypes(tenantID string) []WidgetTypeSpec {
	base := []WidgetTypeSpec{
		{Kind: "search", Title: "Search", Description: "A search form for your site."},
		{Kind: "recent_posts", Title: "Recent Posts", Description: "Your site's most recent published posts."},
		{Kind: "recent_comments", Title: "Recent Comments", Description: "Your site's most recent approved comments."},
		{Kind: "categories", Title: "Categories", Description: "A list of post categories with entry counts."},
		{Kind: "archives", Title: "Archives", Description: "A monthly archive of your site's posts."},
		{Kind: "pages", Title: "Pages", Description: "A list of your site's published static pages."},
		{Kind: "nav_menu", Title: "Navigation Menu", Description: "Add a custom navigation menu to your sidebar or footer."},
		{Kind: "text", Title: "Text", Description: "Arbitrary text or editorial note."},
		{Kind: "custom_html", Title: "Custom HTML", Description: "Sanitized custom HTML markup."},
		{Kind: "tag_cloud", Title: "Tag Cloud", Description: "A cloud of your most used tags."},
	}
	base = append(base, p.activePluginWidgetTypes(tenantID)...)
	return base
}

func defaultSeedWidgets() []WidgetInstance {
	now := time.Now().UTC()
	return []WidgetInstance{
		{ID: "wdg_search_1", AreaID: "primary-sidebar", Kind: "search", Title: "Search", Order: 1, UpdatedAt: now},
		{ID: "wdg_recent_posts_1", AreaID: "primary-sidebar", Kind: "recent_posts", Title: "Recent Posts", Count: 5, Order: 2, UpdatedAt: now},
		{ID: "wdg_categories_1", AreaID: "primary-sidebar", Kind: "categories", Title: "Categories", Order: 3, UpdatedAt: now},
		{ID: "wdg_footer_pages_1", AreaID: "footer-1", Kind: "pages", Title: "Pages", Order: 1, UpdatedAt: now},
		{ID: "wdg_footer_recent_1", AreaID: "footer-2", Kind: "recent_comments", Title: "Recent Comments", Count: 3, Order: 1, UpdatedAt: now},
	}
}

// GetWidgetsState returns the ordered active and inactive widgets for tenantID.
func (p *Panel) GetWidgetsState(tenantID string) TenantWidgetsState {
	scope := v13TenantScopeKey(tenantID)
	if p.cms != nil {
		p.cms.mu.RLock()
		st, ok := p.cms.AppearanceWidgets[scope]
		p.cms.mu.RUnlock()
		if ok && st.Initialized {
			out := st
			out.Widgets = slices.Clone(st.Widgets)
			sort.SliceStable(out.Widgets, func(i, j int) bool {
				if out.Widgets[i].AreaID != out.Widgets[j].AreaID {
					return out.Widgets[i].AreaID < out.Widgets[j].AreaID
				}
				return out.Widgets[i].Order < out.Widgets[j].Order
			})
			return out
		}
	}
	return TenantWidgetsState{
		TenantID:    strings.TrimSpace(tenantID),
		Initialized: true,
		Widgets:     defaultSeedWidgets(),
	}
}

func isValidWidgetAreaID(areaID string) bool {
	if areaID == "inactive" {
		return true
	}
	for _, a := range DefaultWidgetAreas() {
		if a.ID == areaID {
			return true
		}
	}
	return false
}

// AddWidgetInstance adds a new widget instance to a registered widget area.
func (p *Panel) AddWidgetInstance(ctx context.Context, pr *Principal, areaID, kind, title, content string, count int, menuSlug string) (WidgetInstance, error) {
	if err := p.checkCapability(ctx, pr, "widgets.add", "widgets", "edit_theme_options"); err != nil {
		return WidgetInstance{}, err
	}
	tid := effectiveTenantID(pr, true)
	areaID = Slugify(areaID)
	if areaID == "" {
		areaID = "primary-sidebar"
	}
	if !isValidWidgetAreaID(areaID) {
		return WidgetInstance{}, fmt.Errorf("admin: unknown widget area %q", areaID)
	}
	kind = strings.ReplaceAll(Slugify(kind), "-", "_")
	validKind := false
	var defaultTitle string
	for _, wt := range p.AvailableWidgetTypes(tid) {
		if wt.Kind == kind {
			validKind = true
			defaultTitle = wt.Title
			break
		}
	}
	if !validKind {
		return WidgetInstance{}, fmt.Errorf("admin: unknown widget type %q", kind)
	}
	if strings.TrimSpace(title) == "" {
		title = defaultTitle
	}
	if count <= 0 || count > 25 {
		count = 5
	}
	if kind == "custom_html" {
		content = SanitizeCustomBlockHTML(content)
	} else {
		content = strings.TrimSpace(content)
	}

	st := p.GetWidgetsState(tid)
	maxOrder := 0
	for _, w := range st.Widgets {
		if w.AreaID == areaID && w.Order > maxOrder {
			maxOrder = w.Order
		}
	}
	inst := WidgetInstance{
		ID:        newRandomID("wdg"),
		AreaID:    areaID,
		Kind:      kind,
		Title:     strings.TrimSpace(title),
		Content:   content,
		Count:     count,
		MenuSlug:  Slugify(menuSlug),
		Order:     maxOrder + 1,
		UpdatedAt: time.Now().UTC(),
	}
	st.Widgets = append(st.Widgets, inst)
	st.Initialized = true
	st.UpdatedAt = inst.UpdatedAt

	if err := p.saveWidgetsState(tid, st); err != nil {
		return WidgetInstance{}, err
	}
	_ = p.recordAudit(ctx, pr, "widget.added", "widgets", inst.ID, fmt.Sprintf("Added %q widget to %s", inst.Title, areaID), nil)
	return inst, nil
}

// UpdateWidgetInstance updates a placed widget's settings, area, or order.
func (p *Panel) UpdateWidgetInstance(ctx context.Context, pr *Principal, widgetID, areaID, title, content string, count int, menuSlug string) (WidgetInstance, error) {
	if err := p.checkCapability(ctx, pr, "widgets.update", "widgets", "edit_theme_options"); err != nil {
		return WidgetInstance{}, err
	}
	tid := effectiveTenantID(pr, true)
	st := p.GetWidgetsState(tid)
	idx := -1
	for i := range st.Widgets {
		if st.Widgets[i].ID == widgetID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return WidgetInstance{}, ErrNotFound
	}
	cur := st.Widgets[idx]
	if areaID != "" {
		cleanArea := Slugify(areaID)
		if !isValidWidgetAreaID(cleanArea) {
			return WidgetInstance{}, fmt.Errorf("admin: unknown widget area %q", areaID)
		}
		cur.AreaID = cleanArea
	}
	cur.Title = strings.TrimSpace(title)
	if cur.Kind == "custom_html" {
		cur.Content = SanitizeCustomBlockHTML(content)
	} else {
		cur.Content = strings.TrimSpace(content)
	}
	if count > 0 && count <= 25 {
		cur.Count = count
	}
	if menuSlug != "" {
		cur.MenuSlug = Slugify(menuSlug)
	}
	cur.UpdatedAt = time.Now().UTC()
	st.Widgets[idx] = cur
	st.UpdatedAt = cur.UpdatedAt

	if err := p.saveWidgetsState(tid, st); err != nil {
		return WidgetInstance{}, err
	}
	_ = p.recordAudit(ctx, pr, "widget.updated", "widgets", cur.ID, fmt.Sprintf("Updated widget %q in %s", cur.Title, cur.AreaID), nil)
	return cur, nil
}

// MoveWidgetInstance reorders a widget within its area (delta = -1 or +1) or moves it to another area (including "inactive").
func (p *Panel) MoveWidgetInstance(ctx context.Context, pr *Principal, widgetID, targetAreaID string, delta int) error {
	if err := p.checkCapability(ctx, pr, "widgets.move", "widgets", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	st := p.GetWidgetsState(tid)
	idx := -1
	for i := range st.Widgets {
		if st.Widgets[i].ID == widgetID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrNotFound
	}
	if targetAreaID != "" && targetAreaID != st.Widgets[idx].AreaID {
		cleanArea := Slugify(targetAreaID)
		if !isValidWidgetAreaID(cleanArea) {
			return fmt.Errorf("admin: unknown widget area %q", targetAreaID)
		}
		maxOrd := 0
		for _, w := range st.Widgets {
			if w.AreaID == cleanArea && w.Order > maxOrd {
				maxOrd = w.Order
			}
		}
		st.Widgets[idx].AreaID = cleanArea
		st.Widgets[idx].Order = maxOrd + 1
		st.Widgets[idx].UpdatedAt = time.Now().UTC()
	} else if delta != 0 {
		area := st.Widgets[idx].AreaID
		var areaIdxs []int
		for i := range st.Widgets {
			if st.Widgets[i].AreaID == area {
				areaIdxs = append(areaIdxs, i)
			}
		}
		sort.Slice(areaIdxs, func(a, b int) bool { return st.Widgets[areaIdxs[a]].Order < st.Widgets[areaIdxs[b]].Order })
		pos := slices.Index(areaIdxs, idx)
		swapPos := pos + delta
		if pos >= 0 && swapPos >= 0 && swapPos < len(areaIdxs) {
			areaIdxs[pos], areaIdxs[swapPos] = areaIdxs[swapPos], areaIdxs[pos]
			for rank, wi := range areaIdxs {
				st.Widgets[wi].Order = rank + 1
			}
		}
	}
	st.UpdatedAt = time.Now().UTC()
	return p.saveWidgetsState(tid, st)
}

// DeleteWidgetInstance permanently deletes a widget instance.
func (p *Panel) DeleteWidgetInstance(ctx context.Context, pr *Principal, widgetID string) error {
	if err := p.checkCapability(ctx, pr, "widgets.delete", "widgets", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	st := p.GetWidgetsState(tid)
	filtered := make([]WidgetInstance, 0, len(st.Widgets))
	removed := false
	for _, w := range st.Widgets {
		if w.ID == widgetID {
			removed = true
			continue
		}
		filtered = append(filtered, w)
	}
	if !removed {
		return ErrNotFound
	}
	st.Widgets = filtered
	st.UpdatedAt = time.Now().UTC()
	if err := p.saveWidgetsState(tid, st); err != nil {
		return err
	}
	return p.recordAudit(ctx, pr, "widget.deleted", "widgets", widgetID, "Deleted widget instance", nil)
}

// ClearInactiveWidgets removes all widgets currently parked in Inactive Widgets.
func (p *Panel) ClearInactiveWidgets(ctx context.Context, pr *Principal) (int, error) {
	if err := p.checkCapability(ctx, pr, "widgets.clear_inactive", "widgets", "edit_theme_options"); err != nil {
		return 0, err
	}
	tid := effectiveTenantID(pr, true)
	st := p.GetWidgetsState(tid)
	kept := make([]WidgetInstance, 0, len(st.Widgets))
	cleared := 0
	for _, w := range st.Widgets {
		if w.AreaID == "inactive" {
			cleared++
			continue
		}
		kept = append(kept, w)
	}
	st.Widgets = kept
	st.UpdatedAt = time.Now().UTC()
	if err := p.saveWidgetsState(tid, st); err != nil {
		return 0, err
	}
	_ = p.recordAudit(ctx, pr, "widgets.inactive_cleared", "widgets", "inactive", fmt.Sprintf("Cleared %d inactive widgets", cleared), nil)
	return cleared, nil
}

func (p *Panel) saveWidgetsState(tid string, st TenantWidgetsState) error {
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		st.Initialized = true
		p.cms.AppearanceWidgets[v13TenantScopeKey(tid)] = st
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return err
		}
		p.cms.mu.Unlock()
	}
	p.v10InvalidateTags(context.Background(), []string{"site", "theme:active"})
	return nil
}

// RenderPublicWidgetAreaHTML renders a theme widget area for PublicSiteHandler with strict CSP cleanliness.
func (p *Panel) RenderPublicWidgetAreaHTML(tenantID, areaID string, pathHref func(string) string) string {
	tid := strings.TrimSpace(tenantID)
	st := p.GetWidgetsState(tid)
	var items []WidgetInstance
	for _, w := range st.Widgets {
		if w.AreaID == areaID {
			items = append(items, w)
		}
	}
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="wp-widget-area wp-widget-area-%s">`, html.EscapeString(areaID))
	for _, w := range items {
		fmt.Fprintf(&b, `<section class="widget widget_%s">`, html.EscapeString(w.Kind))
		if w.Title != "" {
			fmt.Fprintf(&b, `<h3 class="widget-title">%s</h3>`, html.EscapeString(w.Title))
		}
		switch w.Kind {
		case "search":
			fmt.Fprintf(&b, `<form role="search" method="get" action="%s" class="wp-block-search"><input type="search" name="s" placeholder="Search..." aria-label="Search"> <button type="submit">Search</button></form>`,
				html.EscapeString(pathHref("/search")))
		case "recent_posts":
			limit := w.Count
			if limit <= 0 {
				limit = 5
			}
			posts := p.ListContent(tid, "post", string(StatusPublished), "")
			if len(posts) > limit {
				posts = posts[:limit]
			}
			b.WriteString(`<ul>`)
			for _, pt := range posts {
				fmt.Fprintf(&b, `<li><a href="%s">%s</a></li>`, html.EscapeString(pathHref("/posts/"+pt.Slug)), html.EscapeString(pt.Title))
			}
			b.WriteString(`</ul>`)
		case "recent_comments":
			limit := w.Count
			if limit <= 0 {
				limit = 5
			}
			var cmts []Comment
			if p.cms != nil {
				p.cms.mu.RLock()
				for _, c := range p.cms.Comments {
					if (tid == "" || c.TenantID == "" || c.TenantID == tid) && c.Status == "approved" {
						cmts = append(cmts, c)
					}
				}
				p.cms.mu.RUnlock()
			}
			sort.Slice(cmts, func(i, j int) bool { return cmts[i].CreatedAt.After(cmts[j].CreatedAt) })
			if len(cmts) > limit {
				cmts = cmts[:limit]
			}
			b.WriteString(`<ul>`)
			for _, c := range cmts {
				author := c.AuthorName
				if author == "" {
					author = "Reader"
				}
				fmt.Fprintf(&b, `<li><span>%s</span> on <a href="%s">%s</a></li>`,
					html.EscapeString(author), html.EscapeString(pathHref("/?p="+url.QueryEscape(c.ContentID))), html.EscapeString(c.ContentID))
			}
			b.WriteString(`</ul>`)
		case "categories":
			terms := p.ListTerms(tid, "category")
			b.WriteString(`<ul>`)
			for _, tm := range terms {
				fmt.Fprintf(&b, `<li><a href="%s">%s</a></li>`, html.EscapeString(pathHref("/category/"+tm.Slug)), html.EscapeString(tm.Name))
			}
			b.WriteString(`</ul>`)
		case "tag_cloud":
			terms := p.ListTerms(tid, "tag")
			b.WriteString(`<p class="tagcloud">`)
			for _, tm := range terms {
				fmt.Fprintf(&b, `<a class="tag-cloud-link" href="%s">%s</a> `, html.EscapeString(pathHref("/tag/"+tm.Slug)), html.EscapeString(tm.Name))
			}
			b.WriteString(`</p>`)
		case "pages":
			pages := p.ListContent(tid, "page", string(StatusPublished), "")
			b.WriteString(`<ul>`)
			for _, pg := range pages {
				fmt.Fprintf(&b, `<li><a href="%s">%s</a></li>`, html.EscapeString(pathHref("/pages/"+pg.Slug)), html.EscapeString(pg.Title))
			}
			b.WriteString(`</ul>`)
		case "archives":
			posts := p.ListContent(tid, "post", string(StatusPublished), "")
			months := make(map[string]int)
			labels := make(map[string]string)
			for _, pt := range posts {
				ts := pt.UpdatedAt
				if pt.PublishedAt != nil {
					ts = *pt.PublishedAt
				}
				if !ts.IsZero() {
					key := ts.UTC().Format("2006/01")
					months[key]++
					labels[key] = ts.UTC().Format("January 2006")
				}
			}
			keys := make([]string, 0, len(months))
			for k := range months {
				keys = append(keys, k)
			}
			sort.Sort(sort.Reverse(sort.StringSlice(keys)))
			b.WriteString(`<ul>`)
			for _, ym := range keys {
				fmt.Fprintf(&b, `<li><a href="%s">%s (%d)</a></li>`,
					html.EscapeString(pathHref("/"+ym)), html.EscapeString(labels[ym]), months[ym])
			}
			b.WriteString(`</ul>`)
		case "nav_menu":
			slug := w.MenuSlug
			if slug == "" {
				slug = "primary"
			}
			if mn, ok := p.ResolveMenuForLocation(tid, slug); ok {
				b.WriteString(renderPublicMenuListHTML(mn.Items, ""))
			}
		case "custom_html":
			b.WriteString(`<div class="textwidget custom-html-widget">`)
			b.WriteString(SanitizeCustomBlockHTML(w.Content))
			b.WriteString(`</div>`)
		case "text":
			fmt.Fprintf(&b, `<div class="textwidget"><p>%s</p></div>`, html.EscapeString(w.Content))
		default:
			if rendered := p.renderActivePluginWidgetHTML(tid, w); rendered != "" {
				b.WriteString(rendered)
			} else if w.Content != "" {
				fmt.Fprintf(&b, `<div class="textwidget"><p>%s</p></div>`, html.EscapeString(w.Content))
			}
		}
		b.WriteString(`</section>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// ============================================================================
// 4. Native WordPress Menus & Theme Locations Engine (nav-menus.php)
// ============================================================================

// DefaultMenuLocations returns standard WordPress theme display locations.
func DefaultMenuLocations() []MenuLocationSpec {
	return []MenuLocationSpec{
		{Slug: "primary", Title: "Primary Menu", Description: "Displayed in the top site header bar."},
		{Slug: "footer", Title: "Footer Menu", Description: "Displayed in the site footer colophon."},
		{Slug: "social", Title: "Social Links Menu", Description: "Social profile links in header or footer."},
	}
}

// GetMenuLocations returns the map of theme location slug -> assigned menu location/slug for tenantID.
func (p *Panel) GetMenuLocations(tenantID string) map[string]string {
	tid := strings.TrimSpace(tenantID)
	scope := v13TenantScopeKey(tid)
	out := make(map[string]string)
	if p.cms != nil {
		p.cms.mu.RLock()
		if saved, ok := p.cms.AppearanceMenuLocations[scope]; ok {
			for k, v := range saved {
				out[k] = v
			}
		}
		p.cms.mu.RUnlock()
	}
	// Default implicit bindings when a menu's Location matches a theme location slot
	for _, m := range p.listMenus(tid) {
		slug := m.Slug
		if slug == "" {
			slug = m.Location
		}
		for _, loc := range DefaultMenuLocations() {
			if _, explicit := out[loc.Slug]; !explicit {
				if m.Location == loc.Slug || slices.Contains(m.Locations, loc.Slug) {
					out[loc.Slug] = slug
				}
			}
		}
	}
	return out
}

// SaveMenuLocations assigns menus to theme display locations (Manage Locations tab in nav-menus.php).
func (p *Panel) SaveMenuLocations(ctx context.Context, pr *Principal, assignments map[string]string) error {
	if err := p.checkCapability(ctx, pr, "menu.locations.save", "menu", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	scope := v13TenantScopeKey(tid)
	clean := make(map[string]string)
	for _, loc := range DefaultMenuLocations() {
		if val, ok := assignments[loc.Slug]; ok {
			clean[loc.Slug] = Slugify(val)
		}
	}
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		p.cms.AppearanceMenuLocations[scope] = clean
		// Sync Locations slice on saved menus
		for mk, mn := range p.cms.Menus {
			if mn.TenantID != tid {
				continue
			}
			mslug := mn.Slug
			if mslug == "" {
				mslug = mn.Location
			}
			var locs []string
			for lSlug, assigned := range clean {
				if assigned != "" && assigned == mslug {
					locs = append(locs, lSlug)
				}
			}
			mn.Locations = locs
			p.cms.Menus[mk] = mn
		}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return err
		}
		p.cms.mu.Unlock()
	}
	p.v10InvalidateTags(ctx, []string{"menu:primary", "menu:footer", "site"})
	return p.recordAudit(ctx, pr, "menu.locations_saved", "menu", scope, "Updated theme menu location assignments", nil)
}

// ResolveMenuForLocation resolves the assigned NavigationMenu for a theme location (e.g., "primary", "footer").
func (p *Panel) ResolveMenuForLocation(tenantID, locationSlug string) (NavigationMenu, bool) {
	tid := strings.TrimSpace(tenantID)
	locs := p.GetMenuLocations(tid)
	if assigned := locs[Slugify(locationSlug)]; assigned != "" {
		if mn, ok := p.GetMenu(tid, assigned); ok {
			return mn, true
		}
	}
	return p.GetMenu(tid, locationSlug)
}

// FlattenMenuItems flattens nested MenuItem Children into an ordered list with ParentID and Depth (for nav-menus.php editing).
func FlattenMenuItems(items []MenuItem) []MenuItem {
	var out []MenuItem
	var walk func(list []MenuItem, parentID string, depth int)
	walk = func(list []MenuItem, parentID string, depth int) {
		for _, it := range list {
			cp := it
			if cp.ID == "" {
				cp.ID = newRandomID("mi")
			}
			if cp.ParentID == "" && parentID != "" {
				cp.ParentID = parentID
			}
			if len(it.Children) > 0 {
				cp.Depth = depth
				cp.Children = nil
				out = append(out, cp)
				walk(it.Children, cp.ID, depth+1)
			} else {
				if depth > 0 && cp.Depth == 0 {
					cp.Depth = depth
				}
				out = append(out, cp)
			}
		}
	}
	walk(items, "", 0)
	return out
}

// NestFlatMenuItems reconstructs nested Children trees from ordered MenuItems with Depth/ParentID while keeping flat metadata valid.
func NestFlatMenuItems(flat []MenuItem) []MenuItem {
	if len(flat) == 0 {
		return nil
	}
	// Sanitize depths so first item is depth 0 and depth never jumps by > 1
	cleaned := make([]MenuItem, 0, len(flat))
	prevDepth := 0
	var stackIDs []string
	for _, raw := range flat {
		if strings.TrimSpace(raw.Label) == "" && strings.TrimSpace(raw.URL) == "" {
			continue
		}
		it := raw
		if it.ID == "" {
			it.ID = newRandomID("mi")
		}
		if strings.TrimSpace(it.URL) == "" {
			it.URL = "#"
		}
		if !IsSafeHrefOrSrc(it.URL) && it.URL != "#" {
			it.URL = "#"
		}
		if it.Depth < 0 {
			it.Depth = 0
		}
		if len(cleaned) == 0 {
			it.Depth = 0
		} else if it.Depth > prevDepth+1 {
			it.Depth = prevDepth + 1
		}
		if it.Depth > 5 {
			it.Depth = 5
		}
		for len(stackIDs) > it.Depth {
			stackIDs = stackIDs[:len(stackIDs)-1]
		}
		if it.Depth > 0 && len(stackIDs) >= it.Depth {
			it.ParentID = stackIDs[it.Depth-1]
		} else {
			it.ParentID = ""
		}
		if len(stackIDs) == it.Depth {
			stackIDs = append(stackIDs, it.ID)
		} else {
			stackIDs[it.Depth] = it.ID
		}
		prevDepth = it.Depth
		it.Children = nil
		cleaned = append(cleaned, it)
	}

	var buildLevel func(idx int, depth int) ([]MenuItem, int)
	buildLevel = func(idx int, depth int) ([]MenuItem, int) {
		var level []MenuItem
		i := idx
		for i < len(cleaned) {
			if cleaned[i].Depth < depth {
				break
			}
			if cleaned[i].Depth > depth {
				if len(level) > 0 {
					children, nextIdx := buildLevel(i, depth+1)
					level[len(level)-1].Children = children
					i = nextIdx
					continue
				}
				cleaned[i].Depth = depth
			}
			level = append(level, cleaned[i])
			i++
		}
		return level, i
	}
	nested, _ := buildLevel(0, 0)
	return nested
}

// SaveNavigationMenuFull saves a complete WordPress-parity NavigationMenu (items, auto-add pages, and display locations).
func (p *Panel) SaveNavigationMenuFull(ctx context.Context, pr *Principal, menu NavigationMenu) (NavigationMenu, error) {
	if err := p.checkCapability(ctx, pr, "menu.save", "menu", "edit_theme_options"); err != nil {
		return NavigationMenu{}, err
	}
	tid := effectiveTenantID(pr, true)
	slug := Slugify(menu.Slug)
	if slug == "" {
		slug = Slugify(menu.Location)
	}
	if slug == "" {
		slug = Slugify(menu.Title)
	}
	if slug == "" {
		return NavigationMenu{}, errors.New("admin: menu name or slug is required")
	}
	title := strings.TrimSpace(menu.Title)
	if title == "" {
		title = slug
	}
	nested := NestFlatMenuItems(FlattenMenuItems(menu.Items))

	saved, err := p.SaveMenu(ctx, pr, slug, title, nested)
	if err != nil {
		return NavigationMenu{}, err
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		mk := v13TenantKey(tid, slug)
		cur := p.cms.Menus[mk]
		cur.Slug = slug
		cur.AutoAddPages = menu.AutoAddPages
		cur.Locations = slices.Clone(menu.Locations)
		p.cms.Menus[mk] = cur

		scope := v13TenantScopeKey(tid)
		locMap := p.cms.AppearanceMenuLocations[scope]
		if locMap == nil {
			locMap = make(map[string]string)
		}
		for _, dl := range DefaultMenuLocations() {
			if slices.Contains(menu.Locations, dl.Slug) {
				locMap[dl.Slug] = slug
			} else if locMap[dl.Slug] == slug {
				delete(locMap, dl.Slug)
			}
		}
		p.cms.AppearanceMenuLocations[scope] = locMap
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return NavigationMenu{}, err
		}
		saved = cur
		p.cms.mu.Unlock()
	}
	return saved, nil
}

// AppendItemsToMenu appends new MenuItems (Pages, Posts, Custom Links, Categories) to an existing or newly created menu.
func (p *Panel) AppendItemsToMenu(ctx context.Context, pr *Principal, menuSlug, menuTitle string, add []MenuItem) (NavigationMenu, error) {
	if err := p.checkCapability(ctx, pr, "menu.save", "menu", "edit_theme_options"); err != nil {
		return NavigationMenu{}, err
	}
	tid := effectiveTenantID(pr, true)
	slug := Slugify(menuSlug)
	if slug == "" {
		slug = Slugify(menuTitle)
	}
	if slug == "" {
		slug = "primary"
	}
	existing, ok := p.GetMenu(tid, slug)
	if !ok {
		existing = NavigationMenu{
			Location: slug,
			Slug:     slug,
			TenantID: tid,
			Title:    menuTitle,
		}
		if existing.Title == "" {
			existing.Title = "Primary Menu"
		}
	}
	flat := FlattenMenuItems(existing.Items)
	for _, it := range add {
		if it.ID == "" {
			it.ID = newRandomID("mi")
		}
		it.Depth = 0
		it.ParentID = ""
		flat = append(flat, it)
	}
	existing.Items = NestFlatMenuItems(flat)
	return p.SaveNavigationMenuFull(ctx, pr, existing)
}

// DeleteNavigationMenu removes a navigation menu and unassigns it from any theme locations.
func (p *Panel) DeleteNavigationMenu(ctx context.Context, pr *Principal, menuSlug string) error {
	if err := p.checkCapability(ctx, pr, "menu.delete", "menu", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	slug := Slugify(menuSlug)
	if slug == "" || p.cms == nil {
		return ErrNotFound
	}
	mk := v13TenantKey(tid, slug)
	p.cms.mu.Lock()
	p.cms.ensureV13MapsLocked()
	if _, ok := p.cms.Menus[mk]; !ok {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	delete(p.cms.Menus, mk)
	scope := v13TenantScopeKey(tid)
	if locMap := p.cms.AppearanceMenuLocations[scope]; locMap != nil {
		for k, v := range locMap {
			if v == slug {
				delete(locMap, k)
			}
		}
	}
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()
	p.v10InvalidateTags(ctx, []string{"menu:primary", "menu:footer", "site"})
	return p.recordAudit(ctx, pr, "menu.deleted", "menu", slug, fmt.Sprintf("Deleted navigation menu %q", slug), nil)
}

// MaybeAutoAddPageToMenus appends a newly published top-level page to any menu with AutoAddPages enabled.
func (p *Panel) MaybeAutoAddPageToMenus(item ContentItem) {
	if p.cms == nil || item.Type != "page" || item.Status != StatusPublished || item.ParentID != "" {
		return
	}
	p.cms.mu.Lock()
	changed := false
	for mk, mn := range p.cms.Menus {
		if mn.TenantID != item.TenantID || !mn.AutoAddPages {
			continue
		}
		flat := FlattenMenuItems(mn.Items)
		already := false
		for _, ex := range flat {
			if ex.ContentID == item.ID || ex.URL == "/pages/"+item.Slug {
				already = true
				break
			}
		}
		if already {
			continue
		}
		flat = append(flat, MenuItem{
			ID:            newRandomID("mi"),
			Label:         item.Title,
			OriginalTitle: item.Title,
			URL:           "/pages/" + item.Slug,
			ContentID:     item.ID,
			Type:          "page",
			ObjectSlug:    "page",
		})
		mn.Items = NestFlatMenuItems(flat)
		mn.UpdatedAt = time.Now().UTC()
		p.cms.Menus[mk] = mn
		changed = true
	}
	if changed {
		_ = p.cms.persistLocked()
	}
	p.cms.mu.Unlock()
}

func renderPublicMenuListHTML(items []MenuItem, currentPath string) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<ul class="wp-nav-menu">`)
	for _, mi := range items {
		if !IsSafeHrefOrSrc(mi.URL) && mi.URL != "#" {
			continue
		}
		cls := "menu-item"
		if len(mi.Children) > 0 {
			cls += " menu-item-has-children"
		}
		if extra := sanitizeMenuItemCSSClasses(mi.CSSClasses); extra != "" {
			cls += " " + extra
		}
		fmt.Fprintf(&b, `<li class="%s">`, html.EscapeString(cls))
		curAttr := ""
		if currentPath != "" && (mi.URL == currentPath || (mi.URL == "/" && currentPath == "/")) {
			curAttr = ` aria-current="page"`
		}
		targetAttr := ""
		if mi.Target == "_blank" {
			targetAttr = ` target="_blank" rel="noopener"`
		} else if mi.XFN != "" {
			targetAttr = fmt.Sprintf(` rel="%s"`, html.EscapeString(sanitizeMenuItemCSSClasses(mi.XFN)))
		}
		titleAttr := ""
		if mi.TitleAttr != "" {
			titleAttr = fmt.Sprintf(` title="%s"`, html.EscapeString(mi.TitleAttr))
		}
		fmt.Fprintf(&b, `<a href="%s"%s%s%s>%s</a>`,
			html.EscapeString(mi.URL), curAttr, targetAttr, titleAttr, html.EscapeString(mi.Label))
		if len(mi.Children) > 0 {
			b.WriteString(renderPublicMenuListHTML(mi.Children, currentPath))
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ul>`)
	return b.String()
}

func sanitizeMenuItemCSSClasses(raw string) string {
	var clean []string
	for _, tok := range strings.Fields(raw) {
		ok := true
		for _, r := range tok {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
				ok = false
				break
			}
		}
		if ok && len(tok) <= 64 {
			clean = append(clean, tok)
		}
	}
	return strings.Join(clean, " ")
}

// ============================================================================
// 5. Patterns & Full-Site Editor Custom Templates Engine
// ============================================================================

// ListAllPatterns returns built-in BlockPatterns, active plugin patterns, and user-saved Synced/Unsynced patterns.
func (p *Panel) ListAllPatterns(tenantID, category string) []CustomPatternRecord {
	tid := strings.TrimSpace(tenantID)
	cat := Slugify(category)
	bySlug := make(map[string]CustomPatternRecord)
	for _, bp := range p.BlockPatterns("") {
		bySlug[bp.Slug] = CustomPatternRecord{
			Slug:        bp.Slug,
			Title:       bp.Title,
			Description: bp.Description,
			Categories:  slices.Clone(bp.Categories),
			Synced:      true,
			IsBuiltIn:   true,
			Blocks:      cloneBlocksWithFreshIDs(bp.Blocks, false),
		}
	}
	for _, pp := range p.activePluginPatterns(tid) {
		bySlug[pp.Slug] = pp
	}
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, rec := range p.cms.AppearancePatterns {
			if rec.TenantID == tid {
				cp := rec
				cp.Categories = slices.Clone(rec.Categories)
				cp.Blocks = cloneBlocksWithFreshIDs(rec.Blocks, false)
				bySlug[rec.Slug] = cp
			}
		}
		p.cms.mu.RUnlock()
	}
	for _, sb := range p.ListSyncedBlocks(tid, "") {
		if _, exists := bySlug[sb.Slug]; !exists {
			bySlug[sb.Slug] = CustomPatternRecord{
				Slug:        sb.Slug,
				TenantID:    tid,
				Title:       sb.Title,
				Description: sb.Description,
				Categories:  []string{firstNonEmpty(sb.Category, "reusable")},
				Synced:      sb.SyncStatus != "unsynced",
				Blocks:      cloneBlocksWithFreshIDs(sb.Blocks, false),
				UpdatedAt:   sb.UpdatedAt,
			}
		}
	}

	out := make([]CustomPatternRecord, 0, len(bySlug))
	for _, pat := range bySlug {
		if cat != "" {
			if cat == "my-patterns" {
				if pat.IsBuiltIn && pat.PluginSlug == "" {
					continue
				}
			} else if cat == "synced" {
				if !pat.Synced {
					continue
				}
			} else if !slices.ContainsFunc(pat.Categories, func(c string) bool { return Slugify(c) == cat }) {
				continue
			}
		}
		out = append(out, pat)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out
}

// SaveCustomPattern creates or updates a Synced or Unsynced Block Pattern in Appearance -> Patterns.
func (p *Panel) SaveCustomPattern(ctx context.Context, pr *Principal, in CustomPatternRecord) (CustomPatternRecord, error) {
	if err := p.checkCapability(ctx, pr, "pattern.save", "patterns", "edit_theme_options"); err != nil {
		return CustomPatternRecord{}, err
	}
	tid := effectiveTenantID(pr, true)
	slug := Slugify(in.Slug)
	if slug == "" {
		slug = Slugify(in.Title)
	}
	if slug == "" {
		return CustomPatternRecord{}, errors.New("admin: pattern title is required")
	}
	if len(in.Blocks) == 0 {
		in.Blocks = []ContentBlock{{Type: "paragraph", Text: "Reusable pattern block content."}}
	}
	rec := CustomPatternRecord{
		Slug:        slug,
		TenantID:    tid,
		Title:       strings.TrimSpace(in.Title),
		Description: strings.TrimSpace(in.Description),
		Categories:  slices.Clone(in.Categories),
		Synced:      in.Synced,
		IsBuiltIn:   false,
		Blocks:      cloneBlocksWithFreshIDs(in.Blocks, false),
		UpdatedAt:   time.Now().UTC(),
	}
	if rec.Title == "" {
		rec.Title = slug
	}
	if len(rec.Categories) == 0 {
		rec.Categories = []string{"my-patterns"}
	}

	if tid == "" {
		_ = p.RegisterBlockPattern(BlockPatternSpec{
			Slug:        rec.Slug,
			Title:       rec.Title,
			Description: rec.Description,
			Categories:  rec.Categories,
			Blocks:      rec.Blocks,
		})
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		p.cms.AppearancePatterns[v13TenantKey(tid, slug)] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return CustomPatternRecord{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "pattern.saved", "patterns", slug, fmt.Sprintf("Saved pattern %q (synced=%v)", rec.Title, rec.Synced), nil)
	return rec, nil
}

// DeleteCustomPattern deletes a user-created pattern (built-in patterns cannot be deleted).
func (p *Panel) DeleteCustomPattern(ctx context.Context, pr *Principal, slug string) error {
	if err := p.checkCapability(ctx, pr, "pattern.delete", "patterns", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	s := Slugify(slug)
	key := v13TenantKey(tid, s)
	if p.cms == nil {
		return ErrNotFound
	}
	p.cms.mu.Lock()
	p.cms.ensureV13MapsLocked()
	if _, ok := p.cms.AppearancePatterns[key]; !ok {
		p.cms.mu.Unlock()
		return fmt.Errorf("%w: built-in patterns cannot be deleted", ErrConflict)
	}
	delete(p.cms.AppearancePatterns, key)
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()
	return p.recordAudit(ctx, pr, "pattern.deleted", "patterns", s, fmt.Sprintf("Deleted custom pattern %q", s), nil)
}

// ListThemeTemplates returns built-in FSE templates & template parts plus custom user templates for (tenantID, themeID).
func (p *Panel) ListThemeTemplates(tenantID, themeID string) []ThemeTemplateRecord {
	tid := strings.TrimSpace(tenantID)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	defaults := []ThemeTemplateRecord{
		{Slug: "home", ThemeID: thID, Title: "Blog Home", Description: "Displays the latest posts on the site homepage or posts page.", Kind: "template"},
		{Slug: "front-page", ThemeID: thID, Title: "Front Page", Description: "Displays your site's static homepage when configured.", Kind: "template"},
		{Slug: "single", ThemeID: thID, Title: "Single Posts", Description: "Default template for displaying individual posts.", Kind: "template"},
		{Slug: "page", ThemeID: thID, Title: "Pages", Description: "Displays static pages with constrained typography.", Kind: "template"},
		{Slug: "archive", ThemeID: thID, Title: "All Archives", Description: "Displays category, tag, author, and date archives.", Kind: "template"},
		{Slug: "search", ThemeID: thID, Title: "Search Results", Description: "Displays site search queries and matching entries.", Kind: "template"},
		{Slug: "404", ThemeID: thID, Title: "Page: 404", Description: "Displayed when no content matches the requested URL.", Kind: "template"},
		{Slug: "header", ThemeID: thID, Title: "Header", Description: "Site masthead with title, tagline, and primary navigation.", Kind: "template_part", Area: "header"},
		{Slug: "footer", ThemeID: thID, Title: "Footer", Description: "Site colophon, widget columns, and syndication links.", Kind: "template_part", Area: "footer"},
	}
	bySlug := make(map[string]ThemeTemplateRecord, len(defaults))
	order := make([]string, 0, len(defaults)+8)
	for _, d := range defaults {
		d.Source = "theme"
		bySlug[d.Slug] = d
		order = append(order, d.Slug)
	}
	for _, pt := range p.ListRegisteredBlockTemplates() {
		if _, exists := bySlug[pt.Slug]; !exists {
			order = append(order, pt.Slug)
		}
		bySlug[pt.Slug] = ThemeTemplateRecord{
			Slug:        pt.Slug,
			ThemeID:     thID,
			TenantID:    tid,
			PluginSlug:  pt.PluginSlug,
			Source:      "plugin",
			Title:       pt.Title,
			Description: pt.Description,
			Kind:        pt.Kind,
			Area:        pt.Area,
			HTML:        pt.HTML,
			Blocks:      cloneBlocksWithFreshIDs(pt.Blocks, false),
		}
	}
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, rec := range p.cms.AppearanceTemplates {
			if rec.TenantID == tid && rec.ThemeID == thID {
				prev, exists := bySlug[rec.Slug]
				if !exists {
					order = append(order, rec.Slug)
				}
				cp := rec
				cp.Customized = true
				cp.Source = "custom"
				if cp.PluginSlug == "" && prev.PluginSlug != "" {
					cp.PluginSlug = prev.PluginSlug
				}
				bySlug[rec.Slug] = cp
			}
		}
		p.cms.mu.RUnlock()
	}
	out := make([]ThemeTemplateRecord, 0, len(order))
	for _, s := range order {
		out = append(out, bySlug[s])
	}
	return out
}

// SaveThemeTemplate saves a customized or newly created FSE Template / Template Part in Site Editor.
func (p *Panel) SaveThemeTemplate(ctx context.Context, pr *Principal, in ThemeTemplateRecord) (ThemeTemplateRecord, error) {
	if err := p.checkCapability(ctx, pr, "site_editor.template.save", "themes", "edit_theme_options"); err != nil {
		return ThemeTemplateRecord{}, err
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(in.ThemeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	slug := Slugify(in.Slug)
	if slug == "" {
		slug = Slugify(in.Title)
	}
	if slug == "" {
		return ThemeTemplateRecord{}, errors.New("admin: template slug is required")
	}
	if in.Kind != "template_part" {
		in.Kind = "template"
	}
	in.TenantID = tid
	in.ThemeID = thID
	in.Slug = slug
	if strings.TrimSpace(in.Title) == "" {
		in.Title = slug
	}
	in.Customized = true
	in.Source = "custom"
	in.UpdatedAt = time.Now().UTC()

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		p.cms.AppearanceTemplates[v13TenantKey(tid, thID+"__"+slug)] = in
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return ThemeTemplateRecord{}, err
		}
		p.cms.mu.Unlock()
	}
	p.invalidateTenantThemeSnapshots(tid, thID)
	p.v10InvalidateTags(context.Background(), []string{"theme:active", "site"})
	_ = p.recordAudit(ctx, pr, "site_editor.template_saved", "themes", slug, fmt.Sprintf("Saved %s %q for theme %q", in.Kind, in.Title, thID), nil)
	return in, nil
}
