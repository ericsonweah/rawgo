package admin

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V13: 1:1 Native WordPress Plugins Lifecycle, Dependency Graph & Runtime Hooks
// ============================================================================

// PluginManifest defines declarative, serializable metadata and extensions for a RawGo Plugin.
type PluginManifest struct {
	Slug             string             `json:"slug"`
	Name             string             `json:"name"`
	PluginURI        string             `json:"plugin_uri,omitempty"`
	Description      string             `json:"description"`
	Version          string             `json:"version"`
	Author           string             `json:"author"`
	AuthorURI        string             `json:"author_uri,omitempty"`
	RequiresWP       string             `json:"requires_wp,omitempty"`
	RequiresGo       string             `json:"requires_go,omitempty"`
	RequiresPlugins  []string           `json:"requires_plugins,omitempty"` // WordPress 6.5+ plugin dependencies
	MustUse          bool               `json:"must_use,omitempty"`         // mu-plugins
	DropIn           bool               `json:"drop_in,omitempty"`          // drop-ins (e.g., advanced-cache.go)
	DefaultActive    bool               `json:"default_active,omitempty"`
	HasUpdate        bool               `json:"has_update,omitempty"`
	AvailableVersion string             `json:"available_version,omitempty"`
	Rating           float64            `json:"rating,omitempty"`
	NumRatings       int                `json:"num_ratings,omitempty"`
	ActiveInstalls   string             `json:"active_installs,omitempty"`
	LastUpdated      string             `json:"last_updated,omitempty"`
	Tags             []string           `json:"tags,omitempty"`
	IconSlug         string             `json:"icon_slug,omitempty"`
	Installation     string             `json:"installation,omitempty"`
	FAQ              string             `json:"faq,omitempty"`
	Changelog        string             `json:"changelog,omitempty"`
	MenuParent       string             `json:"menu_parent,omitempty"` // "" (top-level), "settings", "tools", "appearance", "dashboard"
	MenuTitle        string             `json:"menu_title,omitempty"`
	MenuIcon         string             `json:"menu_icon,omitempty"`
	SettingsFields   []FieldSpec        `json:"settings_fields,omitempty"`
	PublicCSS        string             `json:"public_css,omitempty"`
	PublicBanner     string             `json:"public_banner,omitempty"`
	Shortcodes       map[string]string  `json:"shortcodes,omitempty"`
	Patterns         []BlockPatternSpec `json:"patterns,omitempty"`
	WidgetTypes      []WidgetTypeSpec   `json:"widget_types,omitempty"`
	Files            map[string]string  `json:"files,omitempty"`
	CustomUploaded   bool               `json:"custom_uploaded,omitempty"`
}

// PluginSpec registers a code-first or manifest-driven plugin on a Panel.
type PluginSpec struct {
	PluginManifest
	OnActivate       func(ctx context.Context, p *Panel, tenantID string) error        `json:"-"`
	OnDeactivate     func(ctx context.Context, p *Panel, tenantID string) error        `json:"-"`
	PublicHeadHook   func(tenantID, siteTitle, reqPath string, settings Record) string `json:"-"`
	PublicBannerHook func(tenantID string, settings Record) string                     `json:"-"`
	PublicBodyFilter func(tenantID, htmlBody string, settings Record) string           `json:"-"`
	AdminNoticeHook  func(tenantID string, settings Record) string                     `json:"-"`
	RenderWidgetHook func(tenantID string, w WidgetInstance, settings Record) string   `json:"-"`
}

// PluginView represents the resolved per-tenant state of an installed plugin for UI and JSON APIs.
type PluginView struct {
	PluginManifest
	Active           bool     `json:"active"`
	AutoUpdate       bool     `json:"auto_update"`
	RecentlyActive   bool     `json:"recently_active"`
	SettingsURL      string   `json:"settings_url,omitempty"`
	RequiredByActive []string `json:"required_by_active,omitempty"`
	MissingDeps      []string `json:"missing_deps,omitempty"`
	CanActivate      bool     `json:"can_activate"`
	CanDeactivate    bool     `json:"can_deactivate"`
	CanDelete        bool     `json:"can_delete"`
}

// PluginCounts summarizes status tab counts in Installed Plugins (plugins.php).
type PluginCounts struct {
	All                 int `json:"all"`
	Active              int `json:"active"`
	Inactive            int `json:"inactive"`
	RecentlyActive      int `json:"recently_active"`
	MustUse             int `json:"must_use"`
	DropIns             int `json:"drop_ins"`
	AutoUpdatesEnabled  int `json:"auto_updates_enabled"`
	AutoUpdatesDisabled int `json:"auto_updates_disabled"`
	UpdatesAvailable    int `json:"updates_available"`
}

// PluginMenuEntry describes a dynamic #adminmenu item contributed by an active plugin.
type PluginMenuEntry struct {
	PluginSlug string
	ParentSlug string // "" | "settings" | "tools" | "appearance" | "dashboard"
	Title      string
	Icon       string
	URL        string
}

// DefaultBuiltInPlugins returns the clean-room pre-installed WordPress-parity plugins.
func DefaultBuiltInPlugins() []PluginSpec {
	return []PluginSpec{
		{
			PluginManifest: PluginManifest{
				Slug:           "rawpress-seo",
				Name:           "RawPress SEO & Social Graph",
				PluginURI:      "https://rawgo.dev/plugins/rawpress-seo",
				Description:    "Automated OpenGraph social cards, canonical link headers, robots directives, and Schema.org Article metadata with zero third-party scripts.",
				Version:        "3.2.0",
				Author:         "RawGo Core Team",
				AuthorURI:      "https://rawgo.dev",
				RequiresWP:     "6.7",
				RequiresGo:     "1.23",
				DefaultActive:  true,
				Rating:         4.9,
				NumRatings:     412,
				ActiveInstalls: "100,000+",
				LastUpdated:    "2 weeks ago",
				Tags:           []string{"featured", "popular", "seo", "opengraph", "metadata"},
				IconSlug:       "globe",
				MenuParent:     "settings",
				MenuTitle:      "SEO & Social",
				SettingsFields: []FieldSpec{
					{Name: "title_separator", Label: "Title Separator", Type: FieldText, Default: "—"},
					{Name: "og_type", Label: "Default OpenGraph Type", Type: FieldSelect, Default: "website", Options: []FieldOption{
						{Value: "website", Label: "Website"},
						{Value: "article", Label: "Article"},
					}},
					{Name: "robots_policy", Label: "Robots Meta Directive", Type: FieldText, Default: "index, follow"},
				},
				Installation: "Activate RawPress SEO from Plugins -> Installed Plugins, then configure separator and robots defaults under Settings -> SEO & Social.",
				FAQ:          "Does RawPress SEO add client JavaScript? No — all OpenGraph and canonical tags are server-rendered.",
				Changelog:    "3.2.0: Added Twitter summary_large_image card & customizable robots meta directive.",
			},
			PublicHeadHook: func(_, siteTitle, reqPath string, settings Record) string {
				robots := "index, follow"
				if settings != nil && strings.TrimSpace(fmt.Sprint(settings["robots_policy"])) != "" && fmt.Sprint(settings["robots_policy"]) != "<nil>" {
					robots = strings.TrimSpace(fmt.Sprint(settings["robots_policy"]))
				}
				ogType := "website"
				if settings != nil && strings.TrimSpace(fmt.Sprint(settings["og_type"])) != "" && fmt.Sprint(settings["og_type"]) != "<nil>" {
					ogType = strings.TrimSpace(fmt.Sprint(settings["og_type"]))
				}
				return fmt.Sprintf(
					`<meta name="robots" content="%s"><meta property="og:site_name" content="%s"><meta property="og:type" content="%s"><meta property="og:url" content="%s"><meta name="twitter:card" content="summary_large_image">`,
					html.EscapeString(robots), html.EscapeString(siteTitle), html.EscapeString(ogType), html.EscapeString(reqPath),
				)
			},
		},
		{
			PluginManifest: PluginManifest{
				Slug:           "comment-shield",
				Name:           "Comment Shield Anti-Spam",
				PluginURI:      "https://rawgo.dev/plugins/comment-shield",
				Description:    "Protects your discussion threads from automated spam submissions using deterministic honeypot, link-density, and keyword scoring heuristics.",
				Version:        "5.3.1",
				Author:         "RawGo Security Team",
				AuthorURI:      "https://rawgo.dev",
				RequiresWP:     "6.6",
				RequiresGo:     "1.23",
				DefaultActive:  true,
				Rating:         4.8,
				NumRatings:     289,
				ActiveInstalls: "250,000+",
				LastUpdated:    "1 month ago",
				Tags:           []string{"featured", "popular", "security", "comments", "anti-spam"},
				IconSlug:       "shield",
				MenuParent:     "settings",
				MenuTitle:      "Comment Shield",
				SettingsFields: []FieldSpec{
					{Name: "strictness", Label: "Spam Filtering Mode", Type: FieldSelect, Default: "balanced", Options: []FieldOption{
						{Value: "balanced", Label: "Balanced (Hold suspicious comments for moderation)"},
						{Value: "strict", Label: "Strict (Discard high-link spam silently)"},
					}},
					{Name: "show_privacy_note", Label: "Display Comment Privacy Notice", Type: FieldBoolean, Default: true},
				},
				Installation: "Included with RawGo Admin. Configure moderation strictness under Settings -> Comment Shield.",
				Changelog:    "5.3.1: Improved URL burst heuristics and audit log telemetry.",
			},
		},
		{
			PluginManifest: PluginManifest{
				Slug:           "hello-rawgo",
				Name:           "Hello RawGo",
				PluginURI:      "https://rawgo.dev/plugins/hello-rawgo",
				Description:    "A clean-room homage to WordPress's classic first plugin. When activated, displays timeless Go engineering proverbs in the upper right of your administration screen.",
				Version:        "1.7.2",
				Author:         "RawGo Contributors",
				AuthorURI:      "https://rawgo.dev",
				RequiresWP:     "6.0",
				RequiresGo:     "1.23",
				DefaultActive:  false,
				Rating:         5.0,
				NumRatings:     94,
				ActiveInstalls: "50,000+",
				LastUpdated:    "3 months ago",
				Tags:           []string{"recommended", "proverbs", "classic", "admin"},
				IconSlug:       "spark",
				Installation:   "Click Activate to display Go proverbs at the top of your admin screens.",
				Changelog:      "1.7.2: Accessible screen-reader semantics and strict CSP styling.",
			},
			AdminNoticeHook: func(_ string, _ Record) string {
				proverbs := []string{
					"Clear is better than clever.",
					"Don't communicate by sharing memory; share memory by communicating.",
					"A little copying is better than a little dependency.",
					"Make the zero value useful.",
					"Design the architecture, name the components, document the details.",
				}
				idx := int(time.Now().UTC().Unix()/60) % len(proverbs)
				return proverbs[idx]
			},
		},
		{
			PluginManifest: PluginManifest{
				Slug:             "editorial-shortcodes",
				Name:             "Editorial Table of Contents & Shortcodes",
				PluginURI:        "https://rawgo.dev/plugins/editorial-shortcodes",
				Description:      "Adds [year], [site_badge], and [callout] shortcodes to public posts and contributes an Editorial Callout Box widget to Appearance -> Widgets.",
				Version:          "1.3.0",
				AvailableVersion: "1.4.0",
				HasUpdate:        true,
				Author:           "RawGo Editorial Desk",
				AuthorURI:        "https://rawgo.dev",
				RequiresWP:       "6.7",
				RequiresGo:       "1.23",
				DefaultActive:    false,
				Rating:           4.7,
				NumRatings:       156,
				ActiveInstalls:   "40,000+",
				LastUpdated:      "5 days ago",
				Tags:             []string{"popular", "recommended", "shortcodes", "widgets", "toc"},
				IconSlug:         "book",
				Shortcodes: map[string]string{
					"[year]":       strconv.Itoa(time.Now().UTC().Year()),
					"[site_badge]": `<span class="rg-plugin-site-badge">Verified Zero-Dependency Publication</span>`,
				},
				PublicCSS: `.rg-plugin-site-badge { display: inline-block; padding: 2px 8px; border-radius: 3px; border: 1px solid currentColor; font-size: 0.85em; font-weight: 600; }`,
				WidgetTypes: []WidgetTypeSpec{
					{Kind: "plugin_editorial_callout", Title: "Editorial Callout (Plugin)", Description: "Highlighted sidebar note powered by Editorial Shortcodes.", PluginSlug: "editorial-shortcodes"},
				},
				Installation: "Activate the plugin, then place [year] or [site_badge] in post content or add the Editorial Callout widget under Appearance -> Widgets.",
				Changelog:    "1.4.0: Added [site_badge] shortcode and custom sidebar widget.",
			},
			RenderWidgetHook: func(_ string, w WidgetInstance, _ Record) string {
				if w.Kind != "plugin_editorial_callout" {
					return ""
				}
				body := w.Content
				if body == "" {
					body = "Subscribe via RSS for independent dispatches."
				}
				return fmt.Sprintf(`<div class="rg-callout rg-callout-info"><p>%s</p></div>`, html.EscapeString(body))
			},
		},
		{
			PluginManifest: PluginManifest{
				Slug:          "mu-security-guard",
				Name:          "RawGo Strict CSP & CSRF Guard (Must-Use)",
				PluginURI:     "https://rawgo.dev/security",
				Description:   "Enforces stateless HMAC-SHA256 CSRF tokens, strict Content-Security-Policy (script-src 'self'; style-src 'self'), and bounded request admission across all admin routes.",
				Version:       "1.0.0",
				Author:        "RawGo Platform",
				AuthorURI:     "https://rawgo.dev",
				MustUse:       true,
				DefaultActive: true,
				IconSlug:      "lock",
			},
		},
		{
			PluginManifest: PluginManifest{
				Slug:          "advanced-cache-dropin",
				Name:          "advanced-cache.go — Surrogate-Key Edge Cache Drop-In",
				PluginURI:     "https://rawgo.dev/edge-cache",
				Description:   "32-shard in-memory LRU edge cache with singleflight request coalescing, stale-while-revalidate, and surgical surrogate-key invalidation.",
				Version:       "1.0.0",
				Author:        "RawGo Platform",
				AuthorURI:     "https://rawgo.dev",
				DropIn:        true,
				DefaultActive: true,
				IconSlug:      "bolt",
			},
		},
	}
}

// CatalogPlugins returns additional 1-click installable plugins shown in Plugins -> Add New Plugin.
func CatalogPlugins() []PluginManifest {
	return []PluginManifest{
		{
			Slug:           "maintenance-banner",
			Name:           "Site Maintenance & Launch Banner",
			PluginURI:      "https://rawgo.dev/plugins/maintenance-banner",
			Description:    "Adds a top-level Maintenance control screen in wp-admin and renders a customizable announcement or scheduled-maintenance banner on your public site.",
			Version:        "2.1.0",
			Author:         "RawGo Ops",
			AuthorURI:      "https://rawgo.dev",
			RequiresWP:     "6.7",
			RequiresGo:     "1.23",
			Rating:         4.9,
			NumRatings:     184,
			ActiveInstalls: "80,000+",
			LastUpdated:    "1 week ago",
			Tags:           []string{"featured", "popular", "maintenance", "banner", "announcement"},
			IconSlug:       "megaphone",
			MenuParent:     "", // Top-level #adminmenu entry when active!
			MenuTitle:      "Maintenance",
			MenuIcon:       "megaphone",
			PublicBanner:   "Scheduled maintenance window: read-only edge replicas remain 100% online.",
			PublicCSS:      `.rg-plugin-public-banner { padding: 10px 16px; text-align: center; font-weight: 600; border-bottom: 1px solid rgba(0,0,0,0.12); }`,
			SettingsFields: []FieldSpec{
				{Name: "banner_text", Label: "Public Banner Text", Type: FieldText, Default: "Scheduled maintenance window: read-only edge replicas remain 100% online."},
				{Name: "enable_banner", Label: "Display Banner on Public Site", Type: FieldBoolean, Default: true},
			},
			Installation: "Click Install Now, then Activate. Configure the live announcement banner from the top-level Maintenance menu.",
			Changelog:    "2.1.0: Added live toggle and custom banner message.",
		},
		{
			Slug:            "newsletter-cta-pack",
			Name:            "Newsletter CTA Block & Pattern Pack",
			PluginURI:       "https://rawgo.dev/plugins/newsletter-cta-pack",
			Description:     "Contributes Synced Newsletter Patterns to Appearance -> Patterns and [newsletter_cta] shortcode. Demonstrates WordPress 6.5+ plugin dependencies.",
			Version:         "1.2.4",
			Author:          "Pressroom Studio",
			AuthorURI:       "https://rawgo.dev",
			RequiresWP:      "6.7",
			RequiresGo:      "1.23",
			RequiresPlugins: []string{"editorial-shortcodes"},
			Rating:          4.8,
			NumRatings:      73,
			ActiveInstalls:  "25,000+",
			LastUpdated:     "3 days ago",
			Tags:            []string{"featured", "recommended", "newsletter", "patterns", "blocks"},
			IconSlug:        "post",
			Shortcodes: map[string]string{
				"[newsletter_cta]": `<aside class="rg-callout rg-callout-info"><strong>Weekly Dispatch</strong> — Subscribe via RSS or JSON Feed.</aside>`,
			},
			Patterns: []BlockPatternSpec{
				{
					Slug:        "plugin-newsletter-box",
					Title:       "Plugin: Newsletter Subscription Box",
					Description: "Contributed by Newsletter CTA Block & Pattern Pack.",
					Categories:  []string{"featured", "banners"},
					Blocks: []ContentBlock{
						{Type: "heading", Level: 3, Text: "Join the Engineering Dispatch"},
						{Type: "paragraph", Text: "Delivered weekly with zero tracking pixels."},
					},
				},
			},
			Installation: "Requires Editorial Table of Contents & Shortcodes to be active first.",
			Changelog:    "1.2.4: Added synced pattern integration.",
		},
		{
			Slug:           "reading-time-pill",
			Name:           "Reading Time & Word Count Pill",
			PluginURI:      "https://rawgo.dev/plugins/reading-time-pill",
			Description:    "Displays clean estimated reading-time metadata and adds a Reading Time settings panel under Settings.",
			Version:        "1.1.0",
			Author:         "Atelier Press",
			AuthorURI:      "https://rawgo.dev",
			RequiresWP:     "6.6",
			RequiresGo:     "1.23",
			Rating:         4.7,
			NumRatings:     62,
			ActiveInstalls: "15,000+",
			LastUpdated:    "2 weeks ago",
			Tags:           []string{"recommended", "favorites", "reading", "editorial", "typography"},
			IconSlug:       "eye",
			MenuParent:     "settings",
			MenuTitle:      "Reading Time",
			SettingsFields: []FieldSpec{
				{Name: "words_per_minute", Label: "Words Per Minute", Type: FieldNumber, Default: 220},
			},
		},
		{
			Slug:           "sitemap-control",
			Name:           "XML Sitemap & Syndication Inspector",
			PluginURI:      "https://rawgo.dev/plugins/sitemap-control",
			Description:    "Adds a Sitemap & Feeds diagnostic panel under Tools with customizable crawl priority hints.",
			Version:        "1.5.0",
			Author:         "RawGo Systems",
			AuthorURI:      "https://rawgo.dev",
			RequiresWP:     "6.7",
			RequiresGo:     "1.23",
			Rating:         4.9,
			NumRatings:     118,
			ActiveInstalls: "60,000+",
			LastUpdated:    "4 weeks ago",
			Tags:           []string{"popular", "favorites", "sitemap", "rss", "tools"},
			IconSlug:       "tools",
			MenuParent:     "tools",
			MenuTitle:      "Sitemap Control",
			SettingsFields: []FieldSpec{
				{Name: "changefreq", Label: "Default Sitemap Change Frequency", Type: FieldSelect, Default: "weekly", Options: []FieldOption{
					{Value: "daily", Label: "Daily"},
					{Value: "weekly", Label: "Weekly"},
					{Value: "monthly", Label: "Monthly"},
				}},
			},
		},
	}
}

// RegisterPlugin registers or updates a programmatic or manifest-driven PluginSpec on p.
func (p *Panel) RegisterPlugin(spec PluginSpec) error {
	slug := Slugify(spec.Slug)
	if slug == "" || strings.TrimSpace(spec.Name) == "" {
		return errors.New("admin: plugin slug and name are required")
	}
	spec.Slug = slug
	if spec.Version == "" {
		spec.Version = "1.0.0"
	}
	if spec.Author == "" {
		spec.Author = "RawGo Plugin Author"
	}
	if spec.IconSlug == "" {
		spec.IconSlug = "plugins"
	}
	p.mu.Lock()
	if p.plugins == nil {
		p.plugins = make(map[string]PluginSpec)
	}
	if _, exists := p.plugins[slug]; !exists {
		p.pluginOrder = append(p.pluginOrder, slug)
	}
	p.plugins[slug] = spec
	p.mu.Unlock()
	return nil
}

func (p *Panel) allInstalledPluginSpecs(tenantID string) []PluginSpec {
	tid := strings.TrimSpace(tenantID)
	p.mu.RLock()
	order := slices.Clone(p.pluginOrder)
	bySlug := maps2(p.plugins)
	p.mu.RUnlock()

	if p.cms != nil {
		p.cms.mu.RLock()
		for _, rec := range p.cms.PluginsState {
			if rec.TenantID != tid {
				continue
			}
			if rec.Deleted {
				delete(bySlug, rec.Slug)
				continue
			}
			if rec.CustomSpec != nil {
				if _, exists := bySlug[rec.Slug]; !exists {
					order = append(order, rec.Slug)
					bySlug[rec.Slug] = PluginSpec{PluginManifest: *rec.CustomSpec}
				} else {
					sp := bySlug[rec.Slug]
					sp.Version = rec.CustomSpec.Version
					sp.HasUpdate = rec.CustomSpec.HasUpdate
					sp.AvailableVersion = rec.CustomSpec.AvailableVersion
					bySlug[rec.Slug] = sp
				}
			}
		}
		p.cms.mu.RUnlock()
	}

	out := make([]PluginSpec, 0, len(bySlug))
	seen := make(map[string]bool, len(bySlug))
	for _, slug := range order {
		if sp, ok := bySlug[slug]; ok && !seen[slug] {
			seen[slug] = true
			out = append(out, sp)
		}
	}
	for slug, sp := range bySlug {
		if !seen[slug] {
			out = append(out, sp)
		}
	}
	return out
}

func defaultPluginStateRecord(tid string, sp PluginSpec) PluginStateRecord {
	active := sp.DefaultActive
	if sp.MustUse || sp.DropIn {
		active = true
	}
	return PluginStateRecord{
		Slug:             sp.Slug,
		TenantID:         tid,
		Initialized:      true,
		Active:           active,
		InstalledVersion: sp.Version,
	}
}

func (p *Panel) resolvePluginStateRecord(tid string, sp PluginSpec) PluginStateRecord {
	if sp.MustUse || sp.DropIn {
		return defaultPluginStateRecord(tid, sp)
	}
	rec := defaultPluginStateRecord(tid, sp)
	if p.cms != nil {
		p.cms.mu.RLock()
		saved, ok := p.cms.PluginsState[v13TenantKey(tid, sp.Slug)]
		p.cms.mu.RUnlock()
		if ok && saved.Initialized {
			rec = saved
		}
	}
	if p.IsPluginNetworkActive(sp.Slug) {
		rec.Active = true
	}
	return rec
}

// IsPluginActive reports whether slug is currently installed, active, and not paused by Recovery Mode for tenantID.
func (p *Panel) IsPluginActive(tenantID, slug string) bool {
	tid := strings.TrimSpace(tenantID)
	s := Slugify(slug)
	if p.IsPluginPausedByFault(tid, s) {
		return false
	}
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		if sp.Slug == s {
			return p.resolvePluginStateRecord(tid, sp).Active
		}
	}
	return false
}

// ListPlugins returns resolved PluginViews and tab counts for Installed Plugins (plugins.php).
func (p *Panel) ListPlugins(tenantID, statusFilter, searchQ string) ([]PluginView, PluginCounts) {
	tid := strings.TrimSpace(tenantID)
	specs := p.allInstalledPluginSpecs(tid)

	activeMap := make(map[string]bool, len(specs))
	installedSet := make(map[string]PluginSpec, len(specs))
	records := make(map[string]PluginStateRecord, len(specs))
	for _, sp := range specs {
		rec := p.resolvePluginStateRecord(tid, sp)
		records[sp.Slug] = rec
		activeMap[sp.Slug] = rec.Active
		installedSet[sp.Slug] = sp
	}

	var views []PluginView
	var counts PluginCounts
	depGraph := p.ResolvePluginDependencyGraph(tid)

	for _, sp := range specs {
		rec := records[sp.Slug]
		manifest := sp.PluginManifest
		if rec.InstalledVersion != "" && !manifest.HasUpdate {
			manifest.Version = rec.InstalledVersion
		}
		if len(rec.FileOverrides) > 0 {
			if manifest.Files == nil {
				manifest.Files = make(map[string]string, len(rec.FileOverrides))
			} else {
				manifest.Files = maps2(manifest.Files)
			}
			for fk, fv := range rec.FileOverrides {
				manifest.Files[fk] = fv
			}
		}

		// Compute WP 6.5+ dependency status
		var missingDeps []string
		for _, reqSlug := range manifest.RequiresPlugins {
			rs := Slugify(reqSlug)
			if !activeMap[rs] {
				missingDeps = append(missingDeps, rs)
			}
		}
		var requiredByActive []string
		for _, other := range specs {
			if other.Slug == sp.Slug || !activeMap[other.Slug] {
				continue
			}
			for _, dep := range other.RequiresPlugins {
				if Slugify(dep) == sp.Slug {
					requiredByActive = append(requiredByActive, other.Name)
				}
			}
		}

		settingsURL := ""
		if rec.Active && (len(manifest.SettingsFields) > 0 || manifest.MenuTitle != "") {
			settingsURL = p.prefix + "/plugins/settings/" + manifest.Slug
		}

		depNode := depGraph[sp.Slug]
		vw := PluginView{
			PluginManifest:   manifest,
			Active:           rec.Active,
			AutoUpdate:       rec.AutoUpdate,
			RecentlyActive:   rec.RecentlyActive && !rec.Active,
			SettingsURL:      settingsURL,
			RequiredByActive: requiredByActive,
			MissingDeps:      missingDeps,
			CanActivate:      !rec.Active && !manifest.MustUse && !manifest.DropIn && len(missingDeps) == 0 && !depNode.HasCycle,
			CanDeactivate:    rec.Active && !manifest.MustUse && !manifest.DropIn && len(requiredByActive) == 0,
			CanDelete:        !rec.Active && !manifest.MustUse && !manifest.DropIn && len(depNode.RequiredByInstalled) == 0,
		}

		// Tab counts (matching WordPress: All/Active/Inactive exclude Must-Use & Drop-ins)
		if manifest.MustUse {
			counts.MustUse++
		} else if manifest.DropIn {
			counts.DropIns++
		} else {
			counts.All++
			if vw.Active {
				counts.Active++
			} else {
				counts.Inactive++
			}
			if vw.RecentlyActive {
				counts.RecentlyActive++
			}
			if vw.AutoUpdate {
				counts.AutoUpdatesEnabled++
			} else {
				counts.AutoUpdatesDisabled++
			}
			if vw.HasUpdate {
				counts.UpdatesAvailable++
			}
		}
		views = append(views, vw)
	}

	q := strings.ToLower(strings.TrimSpace(searchQ))
	sf := strings.ToLower(strings.TrimSpace(statusFilter))
	if sf == "" {
		sf = "all"
	}

	var filtered []PluginView
	for _, vw := range views {
		switch sf {
		case "mustuse":
			if !vw.MustUse {
				continue
			}
		case "dropins":
			if !vw.DropIn {
				continue
			}
		case "active":
			if vw.MustUse || vw.DropIn || !vw.Active {
				continue
			}
		case "inactive":
			if vw.MustUse || vw.DropIn || vw.Active {
				continue
			}
		case "recently_activated":
			if vw.MustUse || vw.DropIn || !vw.RecentlyActive {
				continue
			}
		case "auto-update-enabled":
			if vw.MustUse || vw.DropIn || !vw.AutoUpdate {
				continue
			}
		case "auto-update-disabled":
			if vw.MustUse || vw.DropIn || vw.AutoUpdate {
				continue
			}
		case "upgrade":
			if vw.MustUse || vw.DropIn || !vw.HasUpdate {
				continue
			}
		default: // "all"
			if vw.MustUse || vw.DropIn {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(vw.Name + " " + vw.Description + " " + vw.Author + " " + strings.Join(vw.Tags, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, vw)
	}
	return filtered, counts
}

// ActivatePlugin activates an installed plugin after verifying capability and WordPress 6.5+ plugin dependencies.
func (p *Panel) ActivatePlugin(ctx context.Context, pr *Principal, slug string) (PluginView, error) {
	if err := p.checkCapability(ctx, pr, "plugin.activate", "plugins", "activate_plugins"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "plugin.activate", "plugins", "manage_options"); err2 != nil {
			return PluginView{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	s := Slugify(slug)
	specs := p.allInstalledPluginSpecs(tid)
	var target *PluginSpec
	for i := range specs {
		if specs[i].Slug == s {
			target = &specs[i]
			break
		}
	}
	if target == nil {
		return PluginView{}, ErrNotFound
	}
	if target.MustUse || target.DropIn {
		return PluginView{}, fmt.Errorf("%w: must-use and drop-in plugins are always active", ErrConflict)
	}
	if err := p.CheckSitePluginAllowed(pr, tid, s); err != nil {
		return PluginView{}, err
	}
	if err := p.CheckPluginCanActivate(tid, s); err != nil {
		return PluginView{}, err
	}
	for _, dep := range target.RequiresPlugins {
		ds := Slugify(dep)
		if !p.IsPluginActive(tid, ds) {
			return PluginView{}, fmt.Errorf("%w: cannot activate %q because required plugin %q is not active", ErrConflict, target.Name, ds)
		}
	}

	if target.OnActivate != nil {
		if err := target.OnActivate(ctx, p, tid); err != nil {
			return PluginView{}, err
		}
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, s)
		rec := p.cms.PluginsState[key]
		if !rec.Initialized {
			rec = defaultPluginStateRecord(tid, *target)
		}
		rec.Slug = s
		rec.TenantID = tid
		rec.Initialized = true
		rec.Active = true
		rec.RecentlyActive = false
		rec.Deleted = false
		if rec.InstalledVersion == "" {
			rec.InstalledVersion = target.Version
		}
		rec.UpdatedAt = time.Now().UTC()
		p.cms.PluginsState[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return PluginView{}, err
		}
		p.cms.mu.Unlock()
	}

	p.invalidateTenantThemeSnapshots(tid, "")
	p.v10InvalidateTags(ctx, []string{"site", "theme:active"})
	_ = p.recordAudit(ctx, pr, "plugin.activated", "plugins", s, fmt.Sprintf("Activated plugin %q", target.Name), nil)
	return p.getPluginView(tid, s), nil
}

// DeactivatePlugin deactivates an active plugin, enforcing dependency safety and marking RecentlyActive = true.
func (p *Panel) DeactivatePlugin(ctx context.Context, pr *Principal, slug string) (PluginView, error) {
	if err := p.checkCapability(ctx, pr, "plugin.deactivate", "plugins", "activate_plugins"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "plugin.deactivate", "plugins", "manage_options"); err2 != nil {
			return PluginView{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	s := Slugify(slug)
	specs := p.allInstalledPluginSpecs(tid)
	var target *PluginSpec
	for i := range specs {
		if specs[i].Slug == s {
			target = &specs[i]
			break
		}
	}
	if target == nil {
		return PluginView{}, ErrNotFound
	}
	if target.MustUse || target.DropIn {
		return PluginView{}, fmt.Errorf("%w: must-use and drop-in plugins cannot be deactivated", ErrConflict)
	}
	for _, other := range specs {
		if other.Slug == s || !p.IsPluginActive(tid, other.Slug) {
			continue
		}
		for _, dep := range other.RequiresPlugins {
			if Slugify(dep) == s {
				return PluginView{}, fmt.Errorf("%w: cannot deactivate %q while %q depends on it", ErrConflict, target.Name, other.Name)
			}
		}
	}

	if target.OnDeactivate != nil {
		if err := target.OnDeactivate(ctx, p, tid); err != nil {
			return PluginView{}, err
		}
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, s)
		rec := p.cms.PluginsState[key]
		if !rec.Initialized {
			rec = defaultPluginStateRecord(tid, *target)
		}
		wasActive := rec.Active
		rec.Slug = s
		rec.TenantID = tid
		rec.Initialized = true
		rec.Active = false
		if wasActive {
			rec.RecentlyActive = true
		}
		rec.UpdatedAt = time.Now().UTC()
		p.cms.PluginsState[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return PluginView{}, err
		}
		p.cms.mu.Unlock()
	}

	p.invalidateTenantThemeSnapshots(tid, "")
	p.v10InvalidateTags(ctx, []string{"site", "theme:active"})
	_ = p.recordAudit(ctx, pr, "plugin.deactivated", "plugins", s, fmt.Sprintf("Deactivated plugin %q", target.Name), nil)
	return p.getPluginView(tid, s), nil
}

// TogglePluginAutoUpdate enables or disables automatic updates for a plugin.
func (p *Panel) TogglePluginAutoUpdate(ctx context.Context, pr *Principal, slug string, enable bool) (PluginView, error) {
	if err := p.checkCapability(ctx, pr, "plugin.autoupdate", "plugins", "update_plugins"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "plugin.autoupdate", "plugins", "manage_options"); err2 != nil {
			return PluginView{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	s := Slugify(slug)
	var target *PluginSpec
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		if sp.Slug == s {
			cp := sp
			target = &cp
			break
		}
	}
	if target == nil {
		return PluginView{}, ErrNotFound
	}
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, s)
		rec := p.cms.PluginsState[key]
		if !rec.Initialized {
			rec = defaultPluginStateRecord(tid, *target)
		}
		rec.Initialized = true
		rec.AutoUpdate = enable
		rec.UpdatedAt = time.Now().UTC()
		p.cms.PluginsState[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return PluginView{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "plugin.autoupdate_toggled", "plugins", s, fmt.Sprintf("Set auto-updates=%v for plugin %q", enable, target.Name), nil)
	return p.getPluginView(tid, s), nil
}

// UpdatePlugin upgrades an installed plugin to its AvailableVersion and clears HasUpdate.
func (p *Panel) UpdatePlugin(ctx context.Context, pr *Principal, slug string) (PluginView, error) {
	if err := p.checkCapability(ctx, pr, "plugin.update", "plugins", "update_plugins"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "plugin.update", "plugins", "manage_options"); err2 != nil {
			return PluginView{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	s := Slugify(slug)
	var target *PluginSpec
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		if sp.Slug == s {
			cp := sp
			target = &cp
			break
		}
	}
	if target == nil {
		return PluginView{}, ErrNotFound
	}
	newVer := target.Version
	if target.AvailableVersion != "" {
		newVer = target.AvailableVersion
	}
	target.Version = newVer
	target.HasUpdate = false
	target.AvailableVersion = ""

	p.mu.Lock()
	if cur, ok := p.plugins[s]; ok {
		cur.Version = newVer
		cur.HasUpdate = false
		cur.AvailableVersion = ""
		p.plugins[s] = cur
	}
	p.mu.Unlock()

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, s)
		rec := p.cms.PluginsState[key]
		if !rec.Initialized {
			rec = defaultPluginStateRecord(tid, *target)
		}
		rec.Initialized = true
		rec.InstalledVersion = newVer
		mf := target.PluginManifest
		rec.CustomSpec = &mf
		rec.UpdatedAt = time.Now().UTC()
		p.cms.PluginsState[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return PluginView{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "plugin.updated", "plugins", s, fmt.Sprintf("Updated plugin %q to v%s", target.Name, newVer), nil)
	return p.getPluginView(tid, s), nil
}

// InstallCatalogPlugin installs a plugin from CatalogPlugins() into the site (initially inactive, matching WordPress).
func (p *Panel) InstallCatalogPlugin(ctx context.Context, pr *Principal, slug string) (PluginView, error) {
	if err := p.checkCapability(ctx, pr, "plugin.install", "plugins", "install_plugins"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "plugin.install", "plugins", "manage_options"); err2 != nil {
			return PluginView{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	s := Slugify(slug)
	var manifest *PluginManifest
	for _, c := range CatalogPlugins() {
		if c.Slug == s {
			cp := c
			manifest = &cp
			break
		}
	}
	if manifest == nil {
		for _, b := range DefaultBuiltInPlugins() {
			if b.Slug == s {
				cp := b.PluginManifest
				manifest = &cp
				break
			}
		}
	}
	if manifest == nil {
		return PluginView{}, ErrNotFound
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, s)
		rec := p.cms.PluginsState[key]
		rec.Slug = s
		rec.TenantID = tid
		rec.Initialized = true
		rec.Deleted = false
		rec.InstalledVersion = manifest.Version
		cp := *manifest
		rec.CustomSpec = &cp
		rec.UpdatedAt = time.Now().UTC()
		p.cms.PluginsState[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return PluginView{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "plugin.installed", "plugins", s, fmt.Sprintf("Installed plugin %q (v%s)", manifest.Name, manifest.Version), nil)
	return p.getPluginView(tid, s), nil
}

// InstallUploadedPluginBundle validates and installs a .zip or .json plugin package in Plugins -> Add New Plugin -> Upload Plugin.
func (p *Panel) InstallUploadedPluginBundle(ctx context.Context, pr *Principal, filename string, raw []byte) (PluginView, error) {
	if err := p.checkCapability(ctx, pr, "plugin.upload", "plugins", "install_plugins"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "plugin.upload", "plugins", "manage_options"); err2 != nil {
			return PluginView{}, err2
		}
	}
	if len(raw) == 0 {
		return PluginView{}, errors.New("admin: uploaded plugin package is empty")
	}
	if len(raw) > 4*1024*1024 {
		return PluginView{}, errors.New("admin: uploaded plugin package exceeds 4 MiB limit")
	}
	tid := effectiveTenantID(pr, true)

	var mf PluginManifest
	files := make(map[string]string)

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if err := json.Unmarshal(trimmed, &mf); err != nil {
			return PluginView{}, fmt.Errorf("admin: invalid plugin.json manifest: %w", err)
		}
		files["plugin.json"] = string(trimmed)
	} else {
		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return PluginView{}, fmt.Errorf("admin: invalid plugin .zip archive: %w", err)
		}
		if len(zr.File) > 64 {
			return PluginView{}, errors.New("admin: plugin archive exceeds 64 file limit")
		}
		var total int64
		for _, zf := range zr.File {
			if zf.FileInfo().IsDir() {
				continue
			}
			cleanName := strings.TrimPrefix(strings.ReplaceAll(zf.Name, "\\", "/"), "/")
			if strings.Contains(cleanName, "..") || cleanName == "" {
				return PluginView{}, errors.New("admin: unsafe path in plugin archive")
			}
			if slash := strings.IndexByte(cleanName, '/'); slash > 0 {
				first := cleanName[:slash]
				rest := cleanName[slash+1:]
				if mf.Slug == "" {
					mf.Slug = Slugify(first)
				}
				cleanName = rest
			}
			if !isAllowedPluginEditorFile(cleanName) {
				continue
			}
			rc, err := zf.Open()
			if err != nil {
				return PluginView{}, err
			}
			b, err := io.ReadAll(io.LimitReader(rc, 256*1024+1))
			_ = rc.Close()
			if err != nil {
				return PluginView{}, err
			}
			if len(b) > 256*1024 {
				return PluginView{}, fmt.Errorf("admin: plugin file %q exceeds 256 KiB limit", cleanName)
			}
			total += int64(len(b))
			if total > 2*1024*1024 {
				return PluginView{}, errors.New("admin: decompressed plugin archive exceeds 2 MiB limit")
			}
			files[cleanName] = string(b)
			if cleanName == "plugin.json" {
				if err := json.Unmarshal(b, &mf); err != nil {
					return PluginView{}, fmt.Errorf("admin: invalid plugin.json inside zip: %w", err)
				}
			}
		}
		if mf.Name == "" && len(files) == 0 {
			return PluginView{}, errors.New("admin: plugin archive must include plugin.json or README.md")
		}
	}

	if mf.PublicCSS != "" {
		cleanCSS, err := SanitizeCustomStylesheetCSS(mf.PublicCSS)
		if err != nil {
			return PluginView{}, err
		}
		mf.PublicCSS = cleanCSS
	}

	baseSlug := strings.TrimSuffix(strings.TrimSuffix(filename, ".zip"), ".json")
	if mf.Slug == "" {
		if mf.Name != "" {
			mf.Slug = Slugify(mf.Name)
		} else {
			mf.Slug = Slugify(baseSlug)
		}
	} else {
		mf.Slug = Slugify(mf.Slug)
	}
	if mf.Slug == "" {
		return PluginView{}, errors.New("admin: plugin slug is required")
	}
	if mf.Name == "" {
		mf.Name = mf.Slug
	}
	if mf.Version == "" {
		mf.Version = "1.0.0"
	}
	if mf.Author == "" {
		mf.Author = "Uploaded Package"
	}
	if mf.IconSlug == "" {
		mf.IconSlug = "plugins"
	}
	mf.MustUse = false
	mf.DropIn = false
	mf.CustomUploaded = true
	if len(files) > 0 {
		mf.Files = files
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, mf.Slug)
		rec := p.cms.PluginsState[key]
		rec.Slug = mf.Slug
		rec.TenantID = tid
		rec.Initialized = true
		rec.Active = false
		rec.Deleted = false
		rec.InstalledVersion = mf.Version
		cp := mf
		rec.CustomSpec = &cp
		if len(files) > 0 {
			rec.FileOverrides = maps2(files)
		}
		rec.UpdatedAt = time.Now().UTC()
		p.cms.PluginsState[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return PluginView{}, err
		}
		p.cms.mu.Unlock()
	}

	_ = p.recordAudit(ctx, pr, "plugin.uploaded", "plugins", mf.Slug, fmt.Sprintf("Uploaded and installed plugin %q (v%s)", mf.Name, mf.Version), nil)
	return p.getPluginView(tid, mf.Slug), nil
}

// DeletePlugin deletes an inactive plugin. Active, Must-Use, and Drop-in plugins cannot be deleted (matching WordPress).
func (p *Panel) DeletePlugin(ctx context.Context, pr *Principal, slug string) error {
	if err := p.checkCapability(ctx, pr, "plugin.delete", "plugins", "delete_plugins"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "plugin.delete", "plugins", "manage_options"); err2 != nil {
			return err2
		}
	}
	tid := effectiveTenantID(pr, true)
	s := Slugify(slug)
	vw := p.getPluginView(tid, s)
	if vw.Slug == "" {
		return ErrNotFound
	}
	if vw.MustUse || vw.DropIn {
		return fmt.Errorf("%w: must-use and drop-in plugins cannot be deleted", ErrConflict)
	}
	if vw.Active {
		return fmt.Errorf("%w: cannot delete active plugin %q — deactivate it first", ErrConflict, vw.Name)
	}
	if err := p.CheckPluginCanDelete(tid, s); err != nil {
		return err
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, s)
		rec := p.cms.PluginsState[key]
		rec.Slug = s
		rec.TenantID = tid
		rec.Initialized = true
		rec.Active = false
		rec.Deleted = true
		rec.UpdatedAt = time.Now().UTC()
		p.cms.PluginsState[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return err
		}
		p.cms.mu.Unlock()
	}
	return p.recordAudit(ctx, pr, "plugin.deleted", "plugins", s, fmt.Sprintf("Deleted inactive plugin %q", vw.Name), nil)
}

// ClearRecentlyActivePlugins clears the Recently Active list for the tenant.
func (p *Panel) ClearRecentlyActivePlugins(ctx context.Context, pr *Principal) error {
	if err := p.checkCapability(ctx, pr, "plugin.clear_recent", "plugins", "activate_plugins"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "plugin.clear_recent", "plugins", "manage_options"); err2 != nil {
			return err2
		}
	}
	tid := effectiveTenantID(pr, true)
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		for k, rec := range p.cms.PluginsState {
			if rec.TenantID == tid && rec.RecentlyActive {
				rec.RecentlyActive = false
				p.cms.PluginsState[k] = rec
			}
		}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return err
		}
		p.cms.mu.Unlock()
	}
	return nil
}

// BulkPluginAction applies a WordPress bulk action across multiple plugin slugs.
func (p *Panel) BulkPluginAction(ctx context.Context, pr *Principal, action string, slugs []string) (int, error) {
	tid := effectiveTenantID(pr, true)
	orderedSlugs := slugs
	if action == "activate-selected" {
		sorted, err := p.TopologicalPluginActivationOrder(tid, slugs)
		if err != nil {
			return 0, err
		}
		orderedSlugs = sorted
	} else if action == "deactivate-selected" {
		if sorted, err := p.TopologicalPluginActivationOrder(tid, slugs); err == nil {
			slices.Reverse(sorted)
			orderedSlugs = sorted
		}
	}

	applied := 0
	var firstErr error
	for _, rawSlug := range orderedSlugs {
		s := Slugify(rawSlug)
		if s == "" {
			continue
		}
		var err error
		switch action {
		case "activate-selected":
			_, err = p.ActivatePlugin(ctx, pr, s)
		case "deactivate-selected":
			_, err = p.DeactivatePlugin(ctx, pr, s)
		case "update-selected":
			_, err = p.UpdatePlugin(ctx, pr, s)
		case "enable-auto-update-selected":
			_, err = p.TogglePluginAutoUpdate(ctx, pr, s, true)
		case "disable-auto-update-selected":
			_, err = p.TogglePluginAutoUpdate(ctx, pr, s, false)
		case "delete-selected":
			err = p.DeletePlugin(ctx, pr, s)
		default:
			return 0, fmt.Errorf("admin: unsupported plugin bulk action %q", action)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		applied++
	}
	return applied, firstErr
}

func (p *Panel) getPluginView(tid, slug string) PluginView {
	all, _ := p.ListPlugins(tid, "all", "")
	for _, v := range all {
		if v.Slug == slug {
			return v
		}
	}
	mu, _ := p.ListPlugins(tid, "mustuse", "")
	for _, v := range mu {
		if v.Slug == slug {
			return v
		}
	}
	di, _ := p.ListPlugins(tid, "dropins", "")
	for _, v := range di {
		if v.Slug == slug {
			return v
		}
	}
	return PluginView{}
}

// GetPluginSettings returns persisted settings merged with defaults for an installed plugin.
func (p *Panel) GetPluginSettings(tenantID, slug string) Record {
	tid := strings.TrimSpace(tenantID)
	s := Slugify(slug)
	out := make(Record)
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		if sp.Slug == s {
			for _, f := range sp.SettingsFields {
				if f.Default != nil {
					out[f.Name] = f.Default
				}
			}
			rec := p.resolvePluginStateRecord(tid, sp)
			for k, v := range rec.Settings {
				out[k] = v
			}
			break
		}
	}
	return out
}

// SavePluginSettings validates and persists settings for an installed plugin.
func (p *Panel) SavePluginSettings(ctx context.Context, pr *Principal, slug string, raw map[string]any) (Record, error) {
	if err := p.checkCapability(ctx, pr, "plugin.settings.save", "plugins", "manage_options"); err != nil {
		return nil, err
	}
	tid := effectiveTenantID(pr, true)
	s := Slugify(slug)
	var target *PluginSpec
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		if sp.Slug == s {
			cp := sp
			target = &cp
			break
		}
	}
	if target == nil {
		return nil, ErrNotFound
	}
	validated, verr := ValidateAndCoerceFields(target.SettingsFields, raw, false)
	if verr != nil && verr.HasAny() {
		return nil, verr
	}
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, s)
		rec := p.cms.PluginsState[key]
		if !rec.Initialized {
			rec = defaultPluginStateRecord(tid, *target)
		}
		rec.Initialized = true
		rec.Settings = cloneRecord(validated)
		rec.UpdatedAt = time.Now().UTC()
		p.cms.PluginsState[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return nil, err
		}
		p.cms.mu.Unlock()
	}
	p.v10InvalidateTags(ctx, []string{"site"})
	_ = p.recordAudit(ctx, pr, "plugin.settings_saved", "plugins", s, fmt.Sprintf("Updated settings for plugin %q", target.Name), nil)
	return validated, nil
}

func isAllowedPluginEditorFile(rel string) bool {
	switch rel {
	case "plugin.json", "README.md", "public.css", "hooks.go":
		return true
	}
	return false
}

// GetPluginFiles returns virtual editable files for Plugins -> Plugin File Editor (plugin-editor.php).
func (p *Panel) GetPluginFiles(tenantID, slug string) map[string]string {
	tid := strings.TrimSpace(tenantID)
	s := Slugify(slug)
	var target PluginSpec
	found := false
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		if sp.Slug == s {
			target = sp
			found = true
			break
		}
	}
	if !found {
		builtins := DefaultBuiltInPlugins()
		target = builtins[0]
	}
	rec := p.resolvePluginStateRecord(tid, target)
	mf := target.PluginManifest
	if rec.CustomSpec != nil {
		mf = *rec.CustomSpec
	}
	mfJSON, _ := json.MarshalIndent(mf, "", "  ")
	readme := fmt.Sprintf("# %s\n\n- **Plugin Slug:** `%s`\n- **Version:** `%s`\n- **Author:** %s\n\n%s\n",
		mf.Name, mf.Slug, mf.Version, mf.Author, mf.Description)
	if mf.Installation != "" {
		readme += "\n## Installation\n\n" + mf.Installation + "\n"
	}
	if mf.Changelog != "" {
		readme += "\n## Changelog\n\n" + mf.Changelog + "\n"
	}

	out := map[string]string{
		"plugin.json": string(mfJSON),
		"README.md":   readme,
		"public.css":  mf.PublicCSS,
	}
	for k, v := range mf.Files {
		if isAllowedPluginEditorFile(k) && v != "" {
			out[k] = v
		}
	}
	for k, v := range rec.FileOverrides {
		if isAllowedPluginEditorFile(k) {
			out[k] = v
		}
	}
	return out
}

// SavePluginFile validates and persists an edit in Plugins -> Plugin File Editor.
func (p *Panel) SavePluginFile(ctx context.Context, pr *Principal, slug, relPath, content string) error {
	if err := p.checkCapability(ctx, pr, "plugin.file.save", "plugins", "edit_plugins"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "plugin.file.save", "plugins", "manage_options"); err2 != nil {
			return err2
		}
	}
	if !isAllowedPluginEditorFile(relPath) {
		return fmt.Errorf("admin: unsupported plugin file %q", relPath)
	}
	if len(content) > 128*1024 {
		return errors.New("admin: plugin file exceeds 128 KiB limit")
	}
	tid := effectiveTenantID(pr, true)
	s := Slugify(slug)
	var target *PluginSpec
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		if sp.Slug == s {
			cp := sp
			target = &cp
			break
		}
	}
	if target == nil {
		return ErrNotFound
	}
	if target.MustUse || target.DropIn {
		return fmt.Errorf("%w: must-use and drop-in system files are read-only", ErrConflict)
	}

	var parsedManifest *PluginManifest
	switch relPath {
	case "plugin.json":
		var mf PluginManifest
		if err := json.Unmarshal([]byte(content), &mf); err != nil {
			return fmt.Errorf("admin: invalid plugin.json syntax: %w", err)
		}
		mf.Slug = s
		mf.MustUse = false
		mf.DropIn = false
		if mf.PublicCSS != "" {
			cleanCSS, err := SanitizeCustomStylesheetCSS(mf.PublicCSS)
			if err != nil {
				return err
			}
			mf.PublicCSS = cleanCSS
		}
		parsedManifest = &mf
	case "public.css":
		cleanCSS, err := SanitizeCustomStylesheetCSS(content)
		if err != nil {
			return err
		}
		content = cleanCSS
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		key := v13TenantKey(tid, s)
		rec := p.cms.PluginsState[key]
		if !rec.Initialized {
			rec = defaultPluginStateRecord(tid, *target)
		}
		rec.Initialized = true
		if rec.FileOverrides == nil {
			rec.FileOverrides = make(map[string]string)
		}
		rec.FileOverrides[relPath] = content
		if parsedManifest != nil {
			rec.CustomSpec = parsedManifest
			rec.InstalledVersion = parsedManifest.Version
		} else if relPath == "public.css" {
			mf := target.PluginManifest
			if rec.CustomSpec != nil {
				mf = *rec.CustomSpec
			}
			mf.PublicCSS = content
			rec.CustomSpec = &mf
		}
		rec.UpdatedAt = time.Now().UTC()
		p.cms.PluginsState[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return err
		}
		p.cms.mu.Unlock()
	}
	p.invalidateTenantThemeSnapshots(tid, "")
	p.v10InvalidateTags(ctx, []string{"site", "theme:active"})
	return p.recordAudit(ctx, pr, "plugin.file_saved", "plugins", s, fmt.Sprintf("Edited %q in plugin %q", relPath, target.Name), nil)
}

// ============================================================================
// Active Plugin Runtime Bridges (#adminmenu, Widgets, Patterns, Public Site)
// ============================================================================

func (p *Panel) isPluginEffectivelyRunning(tid string, sp PluginSpec, rec PluginStateRecord) bool {
	return rec.Active && !p.IsPluginPausedByFault(tid, sp.Slug)
}

func (p *Panel) runPluginStringHookSafely(tid, slug string, fn func() string) string {
	var out string
	func() {
		defer func() {
			if pan := recover(); pan != nil {
				_, _ = p.RecordPluginFault(context.Background(), tid, slug, fmt.Sprintf("panic: %v", pan))
				out = ""
			}
		}()
		out = fn()
	}()
	return out
}

func (p *Panel) activePluginMenuEntries(tenantID string) []PluginMenuEntry {
	tid := strings.TrimSpace(tenantID)
	var out []PluginMenuEntry
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		rec := p.resolvePluginStateRecord(tid, sp)
		if !p.isPluginEffectivelyRunning(tid, sp, rec) {
			continue
		}
		mf := sp.PluginManifest
		if rec.CustomSpec != nil {
			mf = *rec.CustomSpec
		}
		if strings.TrimSpace(mf.MenuTitle) == "" {
			continue
		}
		icon := mf.MenuIcon
		if icon == "" {
			icon = mf.IconSlug
		}
		if icon == "" {
			icon = "plugins"
		}
		out = append(out, PluginMenuEntry{
			PluginSlug: sp.Slug,
			ParentSlug: strings.ToLower(strings.TrimSpace(mf.MenuParent)),
			Title:      mf.MenuTitle,
			Icon:       icon,
			URL:        p.prefix + "/plugins/settings/" + sp.Slug,
		})
	}
	return out
}

func (p *Panel) activePluginAdminNotices(tenantID string) []string {
	tid := strings.TrimSpace(tenantID)
	var notices []string
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		rec := p.resolvePluginStateRecord(tid, sp)
		if !p.isPluginEffectivelyRunning(tid, sp, rec) || sp.AdminNoticeHook == nil {
			continue
		}
		settings := p.GetPluginSettings(tid, sp.Slug)
		txt := strings.TrimSpace(p.runPluginStringHookSafely(tid, sp.Slug, func() string {
			return sp.AdminNoticeHook(tid, settings)
		}))
		if txt != "" {
			notices = append(notices, txt)
		}
	}
	return notices
}

func (p *Panel) activePluginWidgetTypes(tenantID string) []WidgetTypeSpec {
	tid := strings.TrimSpace(tenantID)
	var out []WidgetTypeSpec
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		rec := p.resolvePluginStateRecord(tid, sp)
		if !p.isPluginEffectivelyRunning(tid, sp, rec) {
			continue
		}
		mf := sp.PluginManifest
		if rec.CustomSpec != nil {
			mf = *rec.CustomSpec
		}
		out = append(out, mf.WidgetTypes...)
	}
	return out
}

func (p *Panel) renderActivePluginWidgetHTML(tenantID string, w WidgetInstance) string {
	tid := strings.TrimSpace(tenantID)
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		rec := p.resolvePluginStateRecord(tid, sp)
		if !p.isPluginEffectivelyRunning(tid, sp, rec) || sp.RenderWidgetHook == nil {
			continue
		}
		settings := p.GetPluginSettings(tid, sp.Slug)
		if out := p.runPluginStringHookSafely(tid, sp.Slug, func() string {
			return sp.RenderWidgetHook(tid, w, settings)
		}); out != "" {
			return out
		}
	}
	return ""
}

func (p *Panel) activePluginPatterns(tenantID string) []CustomPatternRecord {
	tid := strings.TrimSpace(tenantID)
	var out []CustomPatternRecord
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		rec := p.resolvePluginStateRecord(tid, sp)
		if !p.isPluginEffectivelyRunning(tid, sp, rec) {
			continue
		}
		mf := sp.PluginManifest
		if rec.CustomSpec != nil {
			mf = *rec.CustomSpec
		}
		for _, pat := range mf.Patterns {
			out = append(out, CustomPatternRecord{
				Slug:        pat.Slug,
				Title:       pat.Title,
				Description: pat.Description,
				Categories:  slices.Clone(pat.Categories),
				Synced:      true,
				PluginSlug:  sp.Slug,
				Blocks:      cloneBlocksWithFreshIDs(pat.Blocks, false),
			})
		}
	}
	return out
}

func (p *Panel) compileActivePluginsPublicCSS(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	var parts []string
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		rec := p.resolvePluginStateRecord(tid, sp)
		if !p.isPluginEffectivelyRunning(tid, sp, rec) {
			continue
		}
		css := sp.PublicCSS
		if rec.CustomSpec != nil && rec.CustomSpec.PublicCSS != "" {
			css = rec.CustomSpec.PublicCSS
		}
		if ov, ok := rec.FileOverrides["public.css"]; ok {
			css = ov
		}
		if safe, err := SanitizeCustomStylesheetCSS(css); err == nil && safe != "" {
			parts = append(parts, safe)
		}
	}
	return strings.Join(parts, "\n")
}

func (p *Panel) renderActivePluginsPublicHeadHTML(tenantID, siteTitle, reqPath string) string {
	tid := strings.TrimSpace(tenantID)
	var b strings.Builder
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		rec := p.resolvePluginStateRecord(tid, sp)
		if !p.isPluginEffectivelyRunning(tid, sp, rec) || sp.PublicHeadHook == nil {
			continue
		}
		settings := p.GetPluginSettings(tid, sp.Slug)
		b.WriteString(p.runPluginStringHookSafely(tid, sp.Slug, func() string {
			return sp.PublicHeadHook(tid, siteTitle, reqPath, settings)
		}))
	}
	return b.String()
}

func (p *Panel) renderActivePluginsPublicBannerHTML(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	var b strings.Builder
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		rec := p.resolvePluginStateRecord(tid, sp)
		if !p.isPluginEffectivelyRunning(tid, sp, rec) {
			continue
		}
		settings := p.GetPluginSettings(tid, sp.Slug)
		if sp.PublicBannerHook != nil {
			b.WriteString(p.runPluginStringHookSafely(tid, sp.Slug, func() string {
				return sp.PublicBannerHook(tid, settings)
			}))
			continue
		}
		mf := sp.PluginManifest
		if rec.CustomSpec != nil {
			mf = *rec.CustomSpec
		}
		if mf.PublicBanner != "" {
			if en, hasEn := settings["enable_banner"]; hasEn && fmt.Sprint(en) == "false" {
				continue
			}
			txt := mf.PublicBanner
			if customTxt := strings.TrimSpace(fmt.Sprint(settings["banner_text"])); customTxt != "" && customTxt != "<nil>" {
				txt = customTxt
			}
			fmt.Fprintf(&b, `<div class="rg-plugin-public-banner" role="region" aria-label="Site Notice">%s</div>`, html.EscapeString(txt))
		}
	}
	return b.String()
}

func (p *Panel) applyActivePluginsPublicBodyFilter(tenantID, htmlBody string) string {
	tid := strings.TrimSpace(tenantID)
	out := htmlBody
	for _, sp := range p.allInstalledPluginSpecs(tid) {
		rec := p.resolvePluginStateRecord(tid, sp)
		if !p.isPluginEffectivelyRunning(tid, sp, rec) {
			continue
		}
		mf := sp.PluginManifest
		if rec.CustomSpec != nil {
			mf = *rec.CustomSpec
		}
		for sc, repl := range mf.Shortcodes {
			if strings.HasPrefix(sc, "[") && strings.HasSuffix(sc, "]") && strings.Contains(out, sc) {
				out = strings.ReplaceAll(out, sc, SanitizeCustomBlockHTML(repl))
			}
		}
		if sp.PublicBodyFilter != nil {
			settings := p.GetPluginSettings(tid, sp.Slug)
			cur := out
			if filtered := p.runPluginStringHookSafely(tid, sp.Slug, func() string {
				return sp.PublicBodyFilter(tid, cur, settings)
			}); !p.IsPluginPausedByFault(tid, sp.Slug) {
				out = filtered
			}
		}
	}
	return out
}
