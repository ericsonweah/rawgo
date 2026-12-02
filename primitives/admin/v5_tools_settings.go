package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ScreenViewPref holds per-screen list table, meta box, or dashboard customization for an individual operator.
type ScreenViewPref struct {
	PerPage            int      `json:"per_page,omitempty"`
	ViewMode           string   `json:"view_mode,omitempty"` // grid | list
	HiddenColumns      []string `json:"hidden_columns,omitempty"`
	HiddenWidgets      []string `json:"hidden_widgets,omitempty"`
	HiddenMetaBoxes    []string `json:"hidden_meta_boxes,omitempty"`
	CollapsedMetaBoxes []string `json:"collapsed_meta_boxes,omitempty"`
	MetaBoxOrder       []string `json:"meta_box_order,omitempty"`
}

// ScreenPreference persists per-user Admin Shell preferences (Screen Options, list density, folded sidebar, and WordPress Personal Options).
type ScreenPreference struct {
	UserID                    string                    `json:"user_id"`
	TenantID                  string                    `json:"tenant_id,omitempty"`
	SidebarFolded             bool                      `json:"sidebar_folded,omitempty"`
	ListDensity               string                    `json:"list_density,omitempty"` // comfortable | compact
	AdminColorScheme          string                    `json:"admin_color_scheme,omitempty"`
	AdminThemeMode            string                    `json:"admin_theme_mode,omitempty"` // light | dark | system | high-contrast
	DisableVisualEditor       bool                      `json:"disable_visual_editor,omitempty"`
	DisableSyntaxHighlighting bool                      `json:"disable_syntax_highlighting,omitempty"`
	CommentKeyboardShortcuts  bool                      `json:"comment_keyboard_shortcuts,omitempty"`
	ShowToolbarOnSite         *bool                     `json:"show_toolbar_on_site,omitempty"`
	WelcomePanelDismissed     bool                      `json:"welcome_panel_dismissed,omitempty"`
	Screens                   map[string]ScreenViewPref `json:"screens,omitempty"`
	UpdatedAt                 time.Time                 `json:"updated_at"`
}

func userPrefStorageKey(tenantID, userID string) string {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		uid = "anonymous"
	}
	if strings.TrimSpace(tenantID) != "" {
		return tenantID + ":" + uid
	}
	return uid
}

// GetScreenPreferences returns the persisted ScreenPreference for pr (or sensible defaults when unset).
func (p *Panel) GetScreenPreferences(pr *Principal) ScreenPreference {
	if pr == nil || p.cms == nil {
		return ScreenPreference{ListDensity: "comfortable", Screens: make(map[string]ScreenViewPref)}
	}
	tid := effectiveTenantID(pr, true)
	key := userPrefStorageKey(tid, pr.ID)
	p.cms.mu.RLock()
	pref, ok := p.cms.UserPrefs[key]
	p.cms.mu.RUnlock()
	if !ok {
		return ScreenPreference{
			UserID:      pr.ID,
			TenantID:    tid,
			ListDensity: "comfortable",
			Screens:     make(map[string]ScreenViewPref),
		}
	}
	if pref.ListDensity == "" {
		pref.ListDensity = "comfortable"
	}
	clonedScreens := make(map[string]ScreenViewPref, len(pref.Screens))
	for k, v := range pref.Screens {
		clonedScreens[k] = ScreenViewPref{
			PerPage:            v.PerPage,
			ViewMode:           v.ViewMode,
			HiddenColumns:      slices.Clone(v.HiddenColumns),
			HiddenWidgets:      slices.Clone(v.HiddenWidgets),
			HiddenMetaBoxes:    slices.Clone(v.HiddenMetaBoxes),
			CollapsedMetaBoxes: slices.Clone(v.CollapsedMetaBoxes),
			MetaBoxOrder:       slices.Clone(v.MetaBoxOrder),
		}
	}
	pref.Screens = clonedScreens
	return pref
}

// GetScreenViewPref returns the ScreenViewPref for a specific screen key (e.g., "cms:post", "dashboard", "media").
func (p *Panel) GetScreenViewPref(pr *Principal, screenKey string) ScreenViewPref {
	prefs := p.GetScreenPreferences(pr)
	if prefs.Screens == nil {
		return ScreenViewPref{}
	}
	return prefs.Screens[strings.TrimSpace(screenKey)]
}

// SaveScreenPreferences persists per-user Screen Options (items per page, hidden columns, hidden dashboard widgets, density, sidebar fold).
func (p *Panel) SaveScreenPreferences(ctx context.Context, pr *Principal, screenKey string, perPage int, hiddenCols []string, hiddenWidgets []string, density string, sidebarFolded *bool) (ScreenPreference, error) {
	if err := p.checkCapability(ctx, pr, "preferences.save", "preferences", "read"); err != nil {
		return ScreenPreference{}, err
	}
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return ScreenPreference{}, ErrUnauthenticated
	}
	tid := effectiveTenantID(pr, true)
	key := userPrefStorageKey(tid, pr.ID)

	p.cms.mu.Lock()
	if p.cms.UserPrefs == nil {
		p.cms.UserPrefs = make(map[string]ScreenPreference)
	}
	pref, existed := p.cms.UserPrefs[key]
	prev := pref
	pref.UserID = pr.ID
	pref.TenantID = tid
	if pref.Screens == nil {
		pref.Screens = make(map[string]ScreenViewPref)
	} else {
		cp := make(map[string]ScreenViewPref, len(pref.Screens))
		for k, v := range pref.Screens {
			cp[k] = v
		}
		pref.Screens = cp
	}
	if density == "compact" || density == "comfortable" {
		pref.ListDensity = density
	} else if pref.ListDensity == "" {
		pref.ListDensity = "comfortable"
	}
	if sidebarFolded != nil {
		pref.SidebarFolded = *sidebarFolded
	}
	sk := strings.TrimSpace(screenKey)
	if sk != "" {
		sv := pref.Screens[sk]
		if perPage > 0 {
			sv.PerPage = min(200, max(1, perPage))
		}
		if hiddenCols != nil {
			var cols []string
			for _, c := range hiddenCols {
				c = Slugify(c)
				if c != "" && !slices.Contains(cols, c) {
					cols = append(cols, c)
				}
			}
			sv.HiddenColumns = cols
		}
		if hiddenWidgets != nil {
			var wids []string
			for _, w := range hiddenWidgets {
				w = strings.TrimSpace(w)
				if w != "" && !slices.Contains(wids, w) {
					wids = append(wids, w)
				}
			}
			sv.HiddenWidgets = wids
			if sk == "dashboard" {
				pref.WelcomePanelDismissed = slices.Contains(wids, "welcome_panel")
			}
		}
		pref.Screens[sk] = sv
	}
	pref.UpdatedAt = time.Now().UTC()
	p.cms.UserPrefs[key] = pref
	if err := p.cms.persistLocked(); err != nil {
		if existed {
			p.cms.UserPrefs[key] = prev
		} else {
			delete(p.cms.UserPrefs, key)
		}
		p.cms.mu.Unlock()
		return ScreenPreference{}, err
	}
	p.cms.mu.Unlock()
	return pref, nil
}

func (p *Panel) registerDefaultSettingsGroups(brand string) {
	_ = p.RegisterSettingsGroup(SettingsGroup{
		Slug:        "general",
		Title:       "General",
		Description: "Site title, tagline, site icon, addresses, administrator email, membership, language, timezone, and date/time formatting.",
		Fields: []FieldSpec{
			{Name: "site_title", Label: "Site Title", Type: FieldText, Required: true, Default: brand},
			{Name: "tagline", Label: "Tagline", Type: FieldText, Default: "Powered by RawGo Zero-Dependency Full-Stack"},
			{Name: "site_icon_media_id", Label: "Site Icon Media ID", Type: FieldText, Default: ""},
			{Name: "site_url", Label: "RawGo Address (URL)", Type: FieldText, Default: ""},
			{Name: "home_url", Label: "Site Address (URL)", Type: FieldText, Default: ""},
			{Name: "admin_email", Label: "Administration Email Address", Type: FieldEmail, Default: "ops@example.org", HelpText: "Used for administrative notices and moderation alerts."},
			{Name: "users_can_register", Label: "Membership (Anyone can register)", Type: FieldBoolean, Default: false},
			{Name: "default_role", Label: "New User Default Role", Type: FieldSelect, Default: "subscriber", Options: []FieldOption{
				{Value: "subscriber", Label: "Subscriber"},
				{Value: "contributor", Label: "Contributor"},
				{Value: "author", Label: "Author"},
				{Value: "editor", Label: "Editor"},
				{Value: "administrator", Label: "Administrator"},
			}},
			{Name: "site_language", Label: "Site Language", Type: FieldSelect, Default: "en_US", Options: []FieldOption{
				{Value: "en_US", Label: "English (United States)"},
				{Value: "en_GB", Label: "English (UK)"},
				{Value: "es_ES", Label: "Español"},
				{Value: "fr_FR", Label: "Français"},
				{Value: "de_DE", Label: "Deutsch"},
				{Value: "pt_BR", Label: "Português do Brasil"},
				{Value: "ja", Label: "日本語"},
				{Value: "zh_CN", Label: "简体中文"},
			}},
			{Name: "timezone", Label: "Timezone", Type: FieldText, Default: "UTC"},
			{Name: "date_format", Label: "Date Format", Type: FieldText, Default: "2006-01-02"},
			{Name: "time_format", Label: "Time Format", Type: FieldText, Default: "15:04"},
			{Name: "start_of_week", Label: "Week Starts On", Type: FieldNumber, Default: 1.0},
			{Name: "maintenance_mode", Label: "Maintenance Mode", Type: FieldBoolean, Default: false},
		},
	})

	if p.cfg.DisableCMS {
		return
	}

	_ = p.RegisterSettingsGroup(SettingsGroup{
		Slug:        "writing",
		Title:       "Writing",
		Description: "Default editorial category, post format, default editor, post-via-email, and update ping services.",
		Fields: []FieldSpec{
			{Name: "default_post_category", Label: "Default Post Category", Type: FieldText, Default: "uncategorized"},
			{Name: "default_post_format", Label: "Default Post Format", Type: FieldSelect, Default: "standard", Options: []FieldOption{
				{Value: "standard", Label: "Standard"},
				{Value: "aside", Label: "Aside"},
				{Value: "chat", Label: "Chat"},
				{Value: "gallery", Label: "Gallery"},
				{Value: "link", Label: "Link"},
				{Value: "image", Label: "Image"},
				{Value: "quote", Label: "Quote"},
				{Value: "status", Label: "Status"},
				{Value: "video", Label: "Video"},
				{Value: "audio", Label: "Audio"},
			}},
			{Name: "default_editor", Label: "Default Editor for All Users", Type: FieldSelect, Default: "block", Options: []FieldOption{
				{Value: "block", Label: "Block editor"},
				{Value: "classic", Label: "Classic editor"},
			}},
			{Name: "allow_editor_switch", Label: "Allow Users to Switch Editors", Type: FieldBoolean, Default: true},
			{Name: "default_post_status", Label: "Default Compose Status", Type: FieldSelect, Default: "draft", Options: []FieldOption{
				{Value: "draft", Label: "Draft"},
				{Value: "in_review", Label: "Pending Review"},
			}},
			{Name: "autosave_interval_seconds", Label: "Autosave Interval (seconds)", Type: FieldNumber, Default: 30.0},
			{Name: "mailserver_url", Label: "Mail Server", Type: FieldText, Default: "mail.example.com"},
			{Name: "mailserver_port", Label: "Mail Server Port", Type: FieldNumber, Default: 110.0},
			{Name: "mailserver_login", Label: "Mail Login Name", Type: FieldText, Default: "login@example.com"},
			{Name: "default_email_category", Label: "Default Mail Category", Type: FieldText, Default: "uncategorized"},
			{Name: "ping_sites", Label: "Update Services", Type: FieldTextarea, Default: "http://rpc.pingomatic.com/"},
		},
	})

	_ = p.RegisterSettingsGroup(SettingsGroup{
		Slug:        "reading",
		Title:       "Reading",
		Description: "Front page display behavior, posts page assignment, syndication feed item counts, and search engine indexing policy.",
		Fields: []FieldSpec{
			{Name: "show_on_front", Label: "Your Homepage Displays", Type: FieldSelect, Default: "posts", Options: []FieldOption{
				{Value: "posts", Label: "Your latest posts"},
				{Value: "page", Label: "A static page"},
			}},
			{Name: "page_on_front", Label: "Homepage", Type: FieldText, Default: "", HelpText: "Published Page slug or ID when 'A static page' is selected."},
			{Name: "page_for_posts", Label: "Posts Page", Type: FieldText, Default: "", HelpText: "Published Page slug or ID to host your blog posts index."},
			{Name: "posts_per_page", Label: "Blog Pages Show at Most", Type: FieldNumber, Default: 10.0},
			{Name: "posts_per_rss", Label: "Syndication Feeds Show the Most Recent", Type: FieldNumber, Default: 20.0},
			{Name: "rss_use_excerpt", Label: "Include Excerpt Only in Feeds", Type: FieldBoolean, Default: false},
			{Name: "discourage_search_engines", Label: "Discourage Search Engines from Indexing This Site", Type: FieldBoolean, Default: false},
		},
	})

	_ = p.RegisterSettingsGroup(SettingsGroup{
		Slug:        "discussion",
		Title:       "Discussion",
		Description: "Default post settings, threaded comments, moderation rules, link spam thresholds, disallowed keys, and avatars.",
		Fields: []FieldSpec{
			{Name: "default_pingback_flag", Label: "Attempt to notify any blogs linked to from the post", Type: FieldBoolean, Default: true},
			{Name: "default_ping_status", Label: "Allow link notifications from other blogs (pingbacks and trackbacks)", Type: FieldSelect, Default: "open", Options: []FieldOption{
				{Value: "open", Label: "Open"},
				{Value: "closed", Label: "Closed"},
			}},
			{Name: "default_comment_status", Label: "Default Article Comment Status", Type: FieldSelect, Default: "open", Options: []FieldOption{
				{Value: "open", Label: "Allow people to submit comments on new posts"},
				{Value: "closed", Label: "Close comments on new posts by default"},
			}},
			{Name: "require_name_email", Label: "Comment author must fill out name and email", Type: FieldBoolean, Default: true},
			{Name: "comment_registration", Label: "Users must be registered and logged in to comment", Type: FieldBoolean, Default: false},
			{Name: "close_comments_for_old_posts", Label: "Automatically close comments on posts older than N days", Type: FieldBoolean, Default: false},
			{Name: "close_comments_days_old", Label: "Days before comments automatically close", Type: FieldNumber, Default: 14.0},
			{Name: "show_comments_cookies_opt_in", Label: "Show comments cookies opt-in checkbox", Type: FieldBoolean, Default: true},
			{Name: "thread_comments", Label: "Enable threaded (nested) comments", Type: FieldBoolean, Default: true},
			{Name: "thread_comments_depth", Label: "Threaded comment levels deep", Type: FieldNumber, Default: 5.0},
			{Name: "page_comments", Label: "Break comments into pages", Type: FieldBoolean, Default: false},
			{Name: "comments_per_page", Label: "Top-level comments per page", Type: FieldNumber, Default: 50.0},
			{Name: "default_comments_page", Label: "Comments page displayed by default", Type: FieldSelect, Default: "newest", Options: []FieldOption{
				{Value: "newest", Label: "Last page"},
				{Value: "oldest", Label: "First page"},
			}},
			{Name: "comment_order", Label: "Comment display order", Type: FieldSelect, Default: "asc", Options: []FieldOption{
				{Value: "asc", Label: "Older comments at the top"},
				{Value: "desc", Label: "Newer comments at the top"},
			}},
			{Name: "comments_notify", Label: "Email me whenever anyone posts a comment", Type: FieldBoolean, Default: true},
			{Name: "moderation_notify", Label: "Email me whenever a comment is held for moderation", Type: FieldBoolean, Default: true},
			{Name: "comment_moderation", Label: "Comment must be manually approved", Type: FieldBoolean, Default: false},
			{Name: "comment_previously_approved", Label: "Comment author must have a previously approved comment", Type: FieldBoolean, Default: false},
			{Name: "comment_max_links", Label: "Hold a comment in the queue if it contains this many or more links", Type: FieldNumber, Default: 2.0},
			{Name: "comment_rate_limit_per_min", Label: "Maximum public comments per IP per minute", Type: FieldNumber, Default: 20.0},
			{Name: "moderation_keys", Label: "Comment Moderation Keywords (one per line)", Type: FieldTextarea, Default: "", HelpText: "Matching comments are held in the Pending queue."},
			{Name: "disallowed_keys", Label: "Disallowed Comment Keys (one per line)", Type: FieldTextarea, Default: "", HelpText: "Matching comments are quarantined as Spam or moved to Trash."},
			{Name: "disallowed_action", Label: "Disallowed Keys Action", Type: FieldSelect, Default: "spam", Options: []FieldOption{
				{Value: "spam", Label: "Mark as Spam"},
				{Value: "trash", Label: "Move to Trash"},
			}},
			{Name: "enable_heuristic_spam_scorer", Label: "Enable Local Heuristic Spam Scorer", Type: FieldBoolean, Default: true},
			{Name: "spam_auto_quarantine_score", Label: "Heuristic Auto-Quarantine Score Threshold", Type: FieldNumber, Default: 70.0},
			{Name: "show_avatars", Label: "Show Avatars", Type: FieldBoolean, Default: true},
			{Name: "avatar_rating", Label: "Maximum Rating", Type: FieldSelect, Default: "G", Options: []FieldOption{
				{Value: "G", Label: "G — Suitable for all audiences"},
				{Value: "PG", Label: "PG — Possibly offensive, usually for audiences 13 and above"},
				{Value: "R", Label: "R — Intended for adult audiences above 17"},
				{Value: "X", Label: "X — Even more mature than above"},
			}},
			{Name: "avatar_default", Label: "Default Avatar", Type: FieldSelect, Default: "mystery", Options: []FieldOption{
				{Value: "mystery", Label: "Mystery Person"},
				{Value: "blank", Label: "Blank"},
				{Value: "identicon", Label: "Identicon (Generated)"},
				{Value: "wavatar", Label: "Wavatar (Generated)"},
				{Value: "monsterid", Label: "MonsterID (Generated)"},
				{Value: "retro", Label: "Retro (Generated)"},
			}},
		},
	})

	_ = p.RegisterSettingsGroup(SettingsGroup{
		Slug:        "media",
		Title:       "Media",
		Description: "Responsive derivative dimensions, folder organization, and accessibility checks for uploaded images.",
		Fields: []FieldSpec{
			{Name: "thumbnail_size_w", Label: "Thumbnail Width (px)", Type: FieldNumber, Default: 150.0},
			{Name: "thumbnail_size_h", Label: "Thumbnail Height (px)", Type: FieldNumber, Default: 150.0},
			{Name: "thumbnail_crop", Label: "Crop thumbnail to exact dimensions", Type: FieldBoolean, Default: true},
			{Name: "medium_size_w", Label: "Medium Max Width (px)", Type: FieldNumber, Default: 300.0},
			{Name: "medium_size_h", Label: "Medium Max Height (px)", Type: FieldNumber, Default: 300.0},
			{Name: "large_size_w", Label: "Large Max Width (px)", Type: FieldNumber, Default: 1024.0},
			{Name: "large_size_h", Label: "Large Max Height (px)", Type: FieldNumber, Default: 1024.0},
			{Name: "uploads_use_yearmonth_folders", Label: "Organize my uploads into month- and year-based folders", Type: FieldBoolean, Default: true},
			{Name: "require_alt_text_warning", Label: "Flag images missing Alt Text in Site Health & Media Library", Type: FieldBoolean, Default: true},
		},
	})

	_ = p.RegisterSettingsGroup(SettingsGroup{
		Slug:        "permalinks",
		Title:       "Permalinks",
		Description: "Canonical URL structure for published posts and taxonomy archives.",
		Fields: []FieldSpec{
			{Name: "permalink_structure", Label: "Permalink Structure", Type: FieldSelect, Default: "post_name", Options: []FieldOption{
				{Value: "post_name", Label: "Post name (/posts/sample-post)"},
				{Value: "day_and_name", Label: "Day and name (/2026/11/16/sample-post)"},
				{Value: "month_and_name", Label: "Month and name (/2026/11/sample-post)"},
				{Value: "numeric", Label: "Numeric (/archives/cnt_123)"},
			}},
			{Name: "category_base", Label: "Category Base", Type: FieldSlug, Default: "category"},
			{Name: "tag_base", Label: "Tag Base", Type: FieldSlug, Default: "tag"},
		},
	})
}

// SettingsGroupsOrdered returns registered SettingsGroups ordered in WordPress navigation sequence.
func (p *Panel) SettingsGroupsOrdered() []SettingsGroup {
	order := map[string]int{
		"general":    1,
		"writing":    2,
		"reading":    3,
		"discussion": 4,
		"media":      5,
		"permalinks": 6,
	}
	p.mu.RLock()
	out := make([]SettingsGroup, 0, len(p.settings))
	for _, g := range p.settings {
		out = append(out, g)
	}
	p.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		oi, okI := order[out[i].Slug]
		oj, okJ := order[out[j].Slug]
		if okI && okJ {
			return oi < oj
		}
		if okI != okJ {
			return okI
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

// PortableExportFilter scopes which CMS entities are included in a JSON or WXR export.
type PortableExportFilter struct {
	ContentType  string `json:"content_type,omitempty"` // Empty exports all types
	Status       string `json:"status,omitempty"`
	AuthorID     string `json:"author_id,omitempty"`
	CategorySlug string `json:"category_slug,omitempty"`
	StartDate    string `json:"start_date,omitempty"` // YYYY-MM or YYYY-MM-DD (inclusive)
	EndDate      string `json:"end_date,omitempty"`   // YYYY-MM or YYYY-MM-DD (inclusive)
}

// PortableSiteBundle is RawGo Admin's lossless, schema-versioned JSON export/import archive.
type PortableSiteBundle struct {
	FormatVersion string               `json:"format_version"`
	AdminVersion  string               `json:"admin_version"`
	SiteTitle     string               `json:"site_title"`
	SiteURL       string               `json:"site_url"`
	ExportedAt    time.Time            `json:"exported_at"`
	Terms         []Term               `json:"terms,omitempty"`
	Content       []ContentItem        `json:"content,omitempty"`
	Comments      []Comment            `json:"comments,omitempty"`
	Menus         []NavigationMenu     `json:"menus,omitempty"`
	Media         []PortableMediaEntry `json:"media,omitempty"`
	Settings      map[string]Record    `json:"settings,omitempty"`
}

// ImportOptions configures DryRun validation, conflict handling, and author mapping during JSON or WXR import.
type ImportOptions struct {
	DryRun               bool              `json:"dry_run,omitempty"`
	OverwriteExisting    bool              `json:"overwrite_existing,omitempty"`
	DefaultAuthorID      string            `json:"default_author_id,omitempty"`
	AuthorMap            map[string]string `json:"author_map,omitempty"` // source login/ID -> local user ID or username
	CreateMissingAuthors bool              `json:"create_missing_authors,omitempty"`
}

// ImportReport summarizes validated or committed records from ImportPortableJSON or ImportWXR12XML.
type ImportReport struct {
	Format           string   `json:"format"` // json | wxr
	DryRun           bool     `json:"dry_run"`
	ContentImported  int      `json:"content_imported"`
	ContentSkipped   int      `json:"content_skipped"`
	TermsImported    int      `json:"terms_imported"`
	MediaImported    int      `json:"media_imported,omitempty"`
	CommentsImported int      `json:"comments_imported"`
	MenusImported    int      `json:"menus_imported"`
	AuthorsImported  int      `json:"authors_imported"`
	Warnings         []string `json:"warnings,omitempty"`
}

func parseExportBoundaryMonth(raw string, endOfPeriod bool) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		if endOfPeriod {
			return t.UTC().Add(24*time.Hour - time.Nanosecond), true
		}
		return t.UTC(), true
	}
	if t, err := time.Parse("2006-01", s); err == nil {
		if endOfPeriod {
			return t.UTC().AddDate(0, 1, 0).Add(-time.Nanosecond), true
		}
		return t.UTC(), true
	}
	return time.Time{}, false
}

func matchesExportCategoryAndDateFilter(it ContentItem, termByID map[string]Term, flt PortableExportFilter) bool {
	if catSlug := Slugify(flt.CategorySlug); catSlug != "" {
		hasCat := false
		for _, tidRef := range it.TermIDs {
			if tm, ok := termByID[tidRef]; ok && Slugify(tm.Slug) == catSlug {
				hasCat = true
				break
			}
		}
		if !hasCat {
			return false
		}
	}
	ref := it.CreatedAt.UTC()
	if it.PublishedAt != nil && !it.PublishedAt.IsZero() {
		ref = it.PublishedAt.UTC()
	}
	if startT, ok := parseExportBoundaryMonth(flt.StartDate, false); ok && !ref.IsZero() && ref.Before(startT) {
		return false
	}
	if endT, ok := parseExportBoundaryMonth(flt.EndDate, true); ok && !ref.IsZero() && ref.After(endT) {
		return false
	}
	return true
}

// ExportPortableJSON serializes tenant-scoped CMS content, taxonomies, comments, menus, and settings into a PortableSiteBundle.
func (p *Panel) ExportPortableJSON(ctx context.Context, pr *Principal, flt PortableExportFilter) ([]byte, error) {
	if err := p.checkCapability(ctx, pr, "tools.export", "tools", "export"); err != nil {
		return nil, err
	}
	tid := effectiveTenantID(pr, true)
	siteTitle, _ := p.resolveSiteIdentity(tid)

	allTerms := p.listTerms(tid, "")
	exportTermByID := make(map[string]Term, len(allTerms))
	for _, tm := range allTerms {
		exportTermByID[tm.ID] = tm
	}

	var items []ContentItem
	includedIDs := make(map[string]bool)
	for _, it := range p.ListContent(tid, Slugify(flt.ContentType), strings.TrimSpace(flt.Status), "") {
		if it.Status == StatusTrash && flt.Status != string(StatusTrash) {
			continue
		}
		if flt.AuthorID != "" && it.AuthorID != flt.AuthorID {
			continue
		}
		if !matchesExportCategoryAndDateFilter(it, exportTermByID, flt) {
			continue
		}
		items = append(items, it)
		includedIDs[it.ID] = true
	}

	var comments []Comment
	p.cms.mu.RLock()
	for _, cmt := range p.cms.Comments {
		if (tid == "" || cmt.TenantID == "" || cmt.TenantID == tid) && includedIDs[cmt.ContentID] && cmt.Status != "spam" {
			comments = append(comments, cmt)
		}
	}
	p.cms.mu.RUnlock()
	sort.Slice(comments, func(i, j int) bool { return comments[i].CreatedAt.Before(comments[j].CreatedAt) })

	bundle := PortableSiteBundle{
		FormatVersion: "rawgo-admin-bundle/v1",
		AdminVersion:  Version,
		SiteTitle:     siteTitle,
		SiteURL:       normalizeSiteBaseURL(p.cfg.SiteURL),
		ExportedAt:    time.Now().UTC(),
		Terms:         p.listTerms(tid, ""),
		Content:       items,
		Comments:      comments,
		Menus:         p.listMenus(tid),
		Media:         p.exportTenantMediaForPortable(ctx, tid),
		Settings:      p.getSettingsValues(tid),
	}
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, err
	}
	_ = p.recordAudit(ctx, pr, "tools.exported.json", "tools", "bundle.json", fmt.Sprintf("Exported Portable JSON bundle (%d items, %d terms)", len(items), len(bundle.Terms)), nil)
	return raw, nil
}

// ImportPortableJSON validates and imports a PortableSiteBundle (supporting DryRun preview mode).
func (p *Panel) ImportPortableJSON(ctx context.Context, pr *Principal, raw []byte, opts ImportOptions) (ImportReport, error) {
	if err := p.checkCapability(ctx, pr, "tools.import", "tools", "import"); err != nil {
		return ImportReport{}, err
	}
	var bundle PortableSiteBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return ImportReport{}, fmt.Errorf("admin: invalid Portable JSON bundle: %w", err)
	}
	rep := ImportReport{Format: "json", DryRun: opts.DryRun}
	tid := effectiveTenantID(pr, true)
	defAuthor := strings.TrimSpace(opts.DefaultAuthorID)
	if defAuthor == "" && pr != nil && pr.ID != "" {
		defAuthor = pr.ID
	}
	if defAuthor == "" {
		defAuthor = "imported"
	}

	p.mu.RLock()
	customSpecs := make(map[string]CustomBlockSpec, len(p.customBlocks))
	for k, v := range p.customBlocks {
		customSpecs[k] = v
	}
	knownTypes := make(map[string]bool, len(p.contentTypes))
	for k := range p.contentTypes {
		knownTypes[k] = true
	}
	p.mu.RUnlock()

	termSlugMap := make(map[string]string) // oldTermID -> actualTermID
	for _, tm := range p.listTerms(tid, "") {
		termSlugMap[tm.Taxonomy+":"+tm.Slug] = tm.ID
	}

	var stagedTerms []Term
	for _, tm := range bundle.Terms {
		origTermID := tm.ID
		tax := Slugify(tm.Taxonomy)
		slug := Slugify(tm.Slug)
		if slug == "" {
			slug = Slugify(tm.Name)
		}
		if tax == "" || slug == "" {
			rep.Warnings = append(rep.Warnings, "Skipped malformed taxonomy term without name/slug")
			continue
		}
		if existingID, exists := termSlugMap[tax+":"+slug]; exists {
			if origTermID != "" {
				termSlugMap[origTermID] = existingID
			}
			if opts.OverwriteExisting && (len(tm.Meta) > 0 || tm.ParentID != "") {
				tm.ID = existingID
				tm.Taxonomy = tax
				tm.Slug = slug
				tm.TenantID = tid
				stagedTerms = append(stagedTerms, tm)
			}
			continue
		}
		newID := origTermID
		if newID == "" {
			newID = newRandomID("trm")
		}
		tm.ID = newID
		tm.Taxonomy = tax
		tm.Slug = slug
		tm.TenantID = tid
		if tm.CreatedAt.IsZero() {
			tm.CreatedAt = time.Now().UTC()
		}
		if origTermID != "" {
			termSlugMap[origTermID] = newID
		}
		termSlugMap[newID] = newID
		termSlugMap[tax+":"+slug] = newID
		stagedTerms = append(stagedTerms, tm)
		rep.TermsImported++
	}
	for i := range stagedTerms {
		if pid := strings.TrimSpace(stagedTerms[i].ParentID); pid != "" {
			if mappedP, ok := termSlugMap[pid]; ok {
				stagedTerms[i].ParentID = mappedP
			}
		}
	}

	mediaImported, mediaIDMap, mediaURLMap := p.importPortableMediaEntries(ctx, tid, defAuthor, bundle.Media, opts.DryRun)
	rep.MediaImported = mediaImported

	var stagedItems []ContentItem
	contentIDMap := make(map[string]string)
	p.cms.mu.RLock()
	existingSlugs := make(map[string]string)
	for _, ex := range p.cms.Content {
		if tid == "" || ex.TenantID == "" || ex.TenantID == tid {
			existingSlugs[ex.Type+":"+ex.Slug] = ex.ID
		}
	}
	p.cms.mu.RUnlock()

	for _, it := range bundle.Content {
		origCID := it.ID
		cType := Slugify(it.Type)
		if cType == "" {
			cType = "post"
		}
		if !knownTypes[cType] {
			_ = p.RegisterContentType(ContentTypeSpec{
				Slug:            cType,
				Title:           strings.ToUpper(cType[:1]) + cType[1:],
				SingularTitle:   cType,
				SupportsBlocks:  true,
				SupportsExcerpt: true,
				SupportsMedia:   true,
			})
		}
		slug := Slugify(it.Slug)
		if slug == "" {
			slug = Slugify(it.Title)
		}
		if strings.TrimSpace(it.Title) == "" || slug == "" {
			rep.Warnings = append(rep.Warnings, "Skipped content entry with empty title/slug")
			rep.ContentSkipped++
			continue
		}
		if existingID, dup := existingSlugs[cType+":"+slug]; dup && !opts.OverwriteExisting {
			if origCID != "" {
				contentIDMap[origCID] = existingID
			}
			rep.ContentSkipped++
			continue
		}

		cleanFields, thumbRef := stripWXRInternalMetaKeys(it.Fields)
		it.Fields = cleanFields
		if it.FeaturedMediaID == "" && thumbRef != "" {
			it.FeaturedMediaID = thumbRef
		}
		if it.FeaturedMediaID != "" {
			if mappedMID, ok := mediaIDMap[it.FeaturedMediaID]; ok {
				it.FeaturedMediaID = mappedMID
			}
		}
		if len(mediaURLMap) > 0 && len(it.Blocks) > 0 {
			rewritten := slices.Clone(it.Blocks)
			for bi := range rewritten {
				if rewritten[bi].URL != "" {
					if mappedURL, ok := mediaURLMap[rewritten[bi].URL]; ok {
						rewritten[bi].URL = mappedURL
					}
				}
			}
			it.Blocks = rewritten
		}

		blocks, bErr := NormalizeAndValidateBlocksWithCustom(it.Blocks, customSpecs)
		if bErr != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("Skipped %q due to invalid blocks: %v", it.Title, bErr))
			rep.ContentSkipped++
			continue
		}
		rendered, rErr := RenderBlocksHTMLWithCustom(ctx, blocks, customSpecs)
		if rErr != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("Skipped %q: %v", it.Title, rErr))
			rep.ContentSkipped++
			continue
		}

		newID := origCID
		if existingID, dup := existingSlugs[cType+":"+slug]; dup && opts.OverwriteExisting {
			newID = existingID
		} else if newID == "" || strings.HasPrefix(newID, "wxr_item_") {
			newID = newRandomID("cnt")
		}
		var mappedTerms []string
		for _, oldTID := range it.TermIDs {
			if mID, ok := termSlugMap[oldTID]; ok {
				mappedTerms = append(mappedTerms, mID)
			} else {
				mappedTerms = append(mappedTerms, oldTID)
			}
		}
		if !ValidContentStatus(it.Status) {
			it.Status = StatusDraft
		}
		if it.AuthorID == "" {
			it.AuthorID = defAuthor
		}
		if it.AuthorName == "" {
			p.cms.mu.RLock()
			if u, hasU := p.cms.Users[it.AuthorID]; hasU {
				it.AuthorName = firstNonEmpty(u.DisplayName, u.Username)
			}
			p.cms.mu.RUnlock()
		}
		now := time.Now().UTC()
		if it.CreatedAt.IsZero() {
			it.CreatedAt = now
		}
		it.UpdatedAt = now
		it.ID = newID
		it.Type = cType
		it.Slug = slug
		it.TenantID = tid
		it.Blocks = blocks
		it.RenderedHTML = rendered
		it.TermIDs = mappedTerms
		if it.CurrentRevision < 1 {
			it.CurrentRevision = 1
		}
		if origCID != "" {
			contentIDMap[origCID] = newID
		}
		contentIDMap[newID] = newID
		existingSlugs[cType+":"+slug] = newID
		stagedItems = append(stagedItems, it)
		rep.ContentImported++
	}
	for i := range stagedItems {
		if pid := strings.TrimSpace(stagedItems[i].ParentID); pid != "" {
			if mappedP, ok := contentIDMap[pid]; ok {
				stagedItems[i].ParentID = mappedP
			}
		}
	}

	var stagedComments []Comment
	commentIDMap := make(map[string]string)
	for _, cmt := range bundle.Comments {
		origCmtID := cmt.ID
		targetCID := contentIDMap[cmt.ContentID]
		if targetCID == "" {
			targetCID = cmt.ContentID
		}
		if strings.TrimSpace(cmt.Body) == "" || targetCID == "" {
			continue
		}
		if cmt.ID == "" || strings.HasPrefix(cmt.ID, "wxr_cmt_") {
			cmt.ID = newRandomID("cmt")
		}
		if origCmtID != "" {
			commentIDMap[origCmtID] = cmt.ID
		}
		commentIDMap[cmt.ID] = cmt.ID
		cmt.ContentID = targetCID
		cmt.TenantID = tid
		cmt.RenderedHTML = renderSafeCommentBodyHTML(cmt.Body)
		if !slices.Contains([]string{"pending", "approved", "spam", "trash"}, cmt.Status) {
			cmt.Status = "pending"
		}
		if cmt.CreatedAt.IsZero() {
			cmt.CreatedAt = time.Now().UTC()
		}
		cmt.UpdatedAt = cmt.CreatedAt
		stagedComments = append(stagedComments, cmt)
		rep.CommentsImported++
	}
	for i := range stagedComments {
		if pid := strings.TrimSpace(stagedComments[i].ParentID); pid != "" {
			if mappedP, ok := commentIDMap[pid]; ok {
				stagedComments[i].ParentID = mappedP
			}
		}
	}

	stagedItemByID := make(map[string]ContentItem, len(stagedItems))
	for _, si := range stagedItems {
		stagedItemByID[si.ID] = si
	}
	var remapMenuItems func(items []MenuItem) []MenuItem
	remapMenuItems = func(items []MenuItem) []MenuItem {
		out := slices.Clone(items)
		for i := range out {
			if cid := strings.TrimSpace(out[i].ContentID); cid != "" {
				if mappedC, ok := contentIDMap[cid]; ok {
					out[i].ContentID = mappedC
					if targetIt, hasT := stagedItemByID[mappedC]; hasT && (out[i].URL == "" || out[i].URL == "/" || strings.HasPrefix(out[i].URL, "/pages/") || strings.HasPrefix(out[i].URL, "/posts/")) {
						out[i].URL = p.ContentPermalinkURL("", tid, targetIt)
					}
				}
			}
			if len(out[i].Children) > 0 {
				out[i].Children = remapMenuItems(out[i].Children)
			}
		}
		return out
	}
	stagedMenus := slices.Clone(bundle.Menus)
	for i := range stagedMenus {
		stagedMenus[i].Items = remapMenuItems(stagedMenus[i].Items)
	}

	rep.MenusImported = len(stagedMenus)
	if opts.DryRun {
		return rep, nil
	}

	p.cms.mu.Lock()
	for _, tm := range stagedTerms {
		p.cms.Terms[tm.ID] = tm
	}
	for _, it := range stagedItems {
		p.cms.Content[it.ID] = it
		p.cms.Revisions[it.ID] = append(p.cms.Revisions[it.ID], ContentRevision{
			Revision:   it.CurrentRevision,
			ContentID:  it.ID,
			Title:      it.Title,
			Slug:       it.Slug,
			Excerpt:    it.Excerpt,
			Status:     it.Status,
			Blocks:     slices.Clone(it.Blocks),
			Fields:     cloneRecord(it.Fields),
			TermIDs:    slices.Clone(it.TermIDs),
			AuthorID:   it.AuthorID,
			ChangeNote: "Imported via Portable Bundle",
			CreatedAt:  it.UpdatedAt,
		})
	}
	if p.cms.Comments == nil {
		p.cms.Comments = make(map[string]Comment)
	}
	for _, cmt := range stagedComments {
		p.cms.Comments[cmt.ID] = cmt
	}
	if p.cms.Menus == nil {
		p.cms.Menus = make(map[string]NavigationMenu)
	}
	for _, mn := range stagedMenus {
		if validateMenuDepthAndURLs(mn.Items, 1, make(map[string]bool)) == nil {
			mn.TenantID = tid
			baseKey := firstNonEmpty(mn.Location, mn.Slug)
			if baseKey == "" {
				baseKey = Slugify(mn.Title)
			}
			if mn.Location == "" {
				mn.Location = baseKey
			}
			if mn.Slug == "" {
				mn.Slug = Slugify(baseKey)
			}
			k := baseKey
			if tid != "" {
				k = tid + ":" + baseKey
			}
			p.cms.Menus[k] = mn
		}
	}
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return ImportReport{}, err
	}
	p.cms.mu.Unlock()

	_ = p.recordAudit(ctx, pr, "tools.imported.json", "tools", "bundle.json",
		fmt.Sprintf("Imported JSON bundle (%d content, %d terms, %d comments)", rep.ContentImported, rep.TermsImported, rep.CommentsImported), nil)
	return rep, nil
}

// ExportWXR12XML exports CMS categories, tags, content items, and comments in WordPress eXtended RSS (WXR 1.2) XML format.
func (p *Panel) ExportWXR12XML(ctx context.Context, pr *Principal, flt PortableExportFilter) ([]byte, error) {
	if err := p.checkCapability(ctx, pr, "tools.export", "tools", "export"); err != nil {
		return nil, err
	}
	tid := effectiveTenantID(pr, true)
	base := normalizeSiteBaseURL(p.cfg.SiteURL)
	siteTitle, tagline := p.resolveSiteIdentity(tid)
	terms := p.listTerms(tid, "")
	termByID := make(map[string]Term, len(terms))
	for _, t := range terms {
		termByID[t.ID] = t
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" ?>` + "\n")
	b.WriteString(`<rss version="2.0" xmlns:excerpt="http://wordpress.org/export/1.2/excerpt/" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:wp="http://wordpress.org/export/1.2/">` + "\n")
	b.WriteString("<channel>\n")
	fmt.Fprintf(&b, "  <title>%s</title>\n", xmlEscape(siteTitle))
	fmt.Fprintf(&b, "  <link>%s</link>\n", xmlEscape(base))
	fmt.Fprintf(&b, "  <description>%s</description>\n", xmlEscape(tagline))
	b.WriteString("  <wp:wxr_version>1.2</wp:wxr_version>\n")
	fmt.Fprintf(&b, "  <wp:base_site_url>%s</wp:base_site_url>\n", xmlEscape(base))
	fmt.Fprintf(&b, "  <wp:base_blog_url>%s</wp:base_blog_url>\n", xmlEscape(base))

	// Export <wp:author> records for tenant users so author display names, emails, and logins round-trip.
	var tenantUsers []UserAccount
	authorLoginByID := make(map[string]string)
	p.cms.mu.RLock()
	for _, u := range p.cms.Users {
		if tid == "" || u.TenantID == "" || u.TenantID == tid {
			tenantUsers = append(tenantUsers, u)
			if u.Username != "" {
				authorLoginByID[u.ID] = u.Username
			}
		}
	}
	p.cms.mu.RUnlock()
	sort.Slice(tenantUsers, func(i, j int) bool { return tenantUsers[i].Username < tenantUsers[j].Username })
	for idx, u := range tenantUsers {
		login := firstNonEmpty(u.Username, u.ID)
		disp := firstNonEmpty(u.DisplayName, login)
		b.WriteString("  <wp:author>\n")
		fmt.Fprintf(&b, "    <wp:author_id>%d</wp:author_id>\n", idx+1)
		fmt.Fprintf(&b, "    <wp:author_login>%s</wp:author_login>\n", wrapXMLCDATA(login))
		fmt.Fprintf(&b, "    <wp:author_email>%s</wp:author_email>\n", wrapXMLCDATA(u.Email))
		fmt.Fprintf(&b, "    <wp:author_display_name>%s</wp:author_display_name>\n", wrapXMLCDATA(disp))
		fmt.Fprintf(&b, "    <wp:author_first_name>%s</wp:author_first_name>\n", wrapXMLCDATA(u.FirstName))
		fmt.Fprintf(&b, "    <wp:author_last_name>%s</wp:author_last_name>\n", wrapXMLCDATA(u.LastName))
		b.WriteString("  </wp:author>\n")
	}

	// Sort terms so parent terms appear before child terms in <channel>.
	sort.SliceStable(terms, func(i, j int) bool {
		if (terms[i].ParentID == "") != (terms[j].ParentID == "") {
			return terms[i].ParentID == ""
		}
		return terms[i].Slug < terms[j].Slug
	})
	for _, tm := range terms {
		parentNicename := ""
		if tm.ParentID != "" {
			parentNicename = termByID[tm.ParentID].Slug
		}
		switch tm.Taxonomy {
		case "category":
			b.WriteString("  <wp:category>\n")
			fmt.Fprintf(&b, "    <wp:category_nicename>%s</wp:category_nicename>\n", xmlEscape(tm.Slug))
			fmt.Fprintf(&b, "    <wp:category_parent>%s</wp:category_parent>\n", xmlEscape(parentNicename))
			fmt.Fprintf(&b, "    <wp:cat_name>%s</wp:cat_name>\n", xmlEscape(tm.Name))
			if tm.Description != "" {
				fmt.Fprintf(&b, "    <wp:category_description>%s</wp:category_description>\n", xmlEscape(tm.Description))
			}
			writeWXRTermMetaXML(&b, "    ", tm.Meta)
			b.WriteString("  </wp:category>\n")
		case "tag":
			b.WriteString("  <wp:tag>\n")
			fmt.Fprintf(&b, "    <wp:tag_slug>%s</wp:tag_slug>\n", xmlEscape(tm.Slug))
			fmt.Fprintf(&b, "    <wp:tag_name>%s</wp:tag_name>\n", xmlEscape(tm.Name))
			if tm.Description != "" {
				fmt.Fprintf(&b, "    <wp:tag_description>%s</wp:tag_description>\n", xmlEscape(tm.Description))
			}
			writeWXRTermMetaXML(&b, "    ", tm.Meta)
			b.WriteString("  </wp:tag>\n")
		default:
			b.WriteString("  <wp:term>\n")
			fmt.Fprintf(&b, "    <wp:term_taxonomy>%s</wp:term_taxonomy>\n", xmlEscape(tm.Taxonomy))
			fmt.Fprintf(&b, "    <wp:term_slug>%s</wp:term_slug>\n", xmlEscape(tm.Slug))
			fmt.Fprintf(&b, "    <wp:term_parent>%s</wp:term_parent>\n", xmlEscape(parentNicename))
			fmt.Fprintf(&b, "    <wp:term_name>%s</wp:term_name>\n", xmlEscape(tm.Name))
			if tm.Description != "" {
				fmt.Fprintf(&b, "    <wp:term_description>%s</wp:term_description>\n", xmlEscape(tm.Description))
			}
			writeWXRTermMetaXML(&b, "    ", tm.Meta)
			b.WriteString("  </wp:term>\n")
		}
	}

	includeMenus := strings.TrimSpace(flt.ContentType) == "" || Slugify(flt.ContentType) == "nav-menu-item"
	var menus []NavigationMenu
	if includeMenus {
		menus = p.listMenus(tid)
		for _, mn := range menus {
			mSlug := firstNonEmpty(Slugify(mn.Slug), Slugify(mn.Location))
			if mSlug == "" {
				mSlug = Slugify(mn.Title)
			}
			if mSlug == "" {
				continue
			}
			mTitle := firstNonEmpty(mn.Title, mSlug)
			b.WriteString("  <wp:term>\n")
			b.WriteString("    <wp:term_taxonomy>nav_menu</wp:term_taxonomy>\n")
			fmt.Fprintf(&b, "    <wp:term_slug>%s</wp:term_slug>\n", xmlEscape(mSlug))
			fmt.Fprintf(&b, "    <wp:term_name>%s</wp:term_name>\n", xmlEscape(mTitle))
			writeWXRTermMetaXML(&b, "    ", Record{
				"_rawgo_menu_location":  firstNonEmpty(mn.Location, mSlug),
				"_rawgo_menu_locations": mn.Locations,
				"_rawgo_auto_add_pages": mn.AutoAddPages,
			})
			b.WriteString("  </wp:term>\n")
		}
	}

	includeAttachments := strings.TrimSpace(flt.ContentType) == "" || Slugify(flt.ContentType) == "attachment"
	var mediaEntries []PortableMediaEntry
	if includeAttachments {
		mediaEntries = p.exportTenantMediaForPortable(ctx, tid)
	}

	var items []ContentItem
	if Slugify(flt.ContentType) != "attachment" {
		rawItems := p.ListContent(tid, Slugify(flt.ContentType), strings.TrimSpace(flt.Status), "")
		for _, it := range rawItems {
			if it.Status == StatusTrash && flt.Status != string(StatusTrash) {
				continue
			}
			if flt.AuthorID != "" && it.AuthorID != flt.AuthorID {
				continue
			}
			if !matchesExportCategoryAndDateFilter(it, termByID, flt) {
				continue
			}
			items = append(items, it)
		}
	}

	p.cms.mu.RLock()
	commentsByCID := make(map[string][]Comment)
	for _, cmt := range p.cms.Comments {
		if (tid == "" || cmt.TenantID == "" || cmt.TenantID == tid) && cmt.Status != "spam" {
			commentsByCID[cmt.ContentID] = append(commentsByCID[cmt.ContentID], cmt)
		}
	}
	p.cms.mu.RUnlock()

	mediaPostIDByRawID := make(map[string]int, len(mediaEntries))
	postIDByRawID := make(map[string]int, len(items))
	nextPostID := 1
	for _, me := range mediaEntries {
		mediaPostIDByRawID[me.Item.ID] = nextPostID
		nextPostID++
	}
	for _, it := range items {
		postIDByRawID[it.ID] = nextPostID
		nextPostID++
	}
	nextCommentID := 1

	for _, me := range mediaEntries {
		writeWXRAttachmentItemXML(&b, base, mediaPostIDByRawID[me.Item.ID], authorLoginByID[me.Item.UploadedBy], me)
	}

	for _, it := range items {
		wpStatus := mapRawGoStatusToWP(it.Status, it.Visibility)
		postDate := it.CreatedAt.UTC()
		if it.PublishedAt != nil {
			postDate = it.PublishedAt.UTC()
		} else if it.PublishAt != nil {
			postDate = it.PublishAt.UTC()
		}
		cmtStatus := normalizeCommentStatus(it.CommentStatus)
		isSticky := 0
		if it.Sticky {
			isSticky = 1
		}
		creator := it.AuthorID
		if login, ok := authorLoginByID[it.AuthorID]; ok && login != "" {
			creator = login
		}
		parentNum := postIDByRawID[it.ParentID]

		b.WriteString("  <item>\n")
		fmt.Fprintf(&b, "    <title>%s</title>\n", xmlEscape(it.Title))
		fmt.Fprintf(&b, "    <link>%s</link>\n", xmlEscape(contentCanonicalURL(base, it)))
		fmt.Fprintf(&b, "    <pubDate>%s</pubDate>\n", postDate.Format(time.RFC1123Z))
		fmt.Fprintf(&b, "    <dc:creator>%s</dc:creator>\n", wrapXMLCDATA(creator))
		fmt.Fprintf(&b, "    <content:encoded>%s</content:encoded>\n", wrapXMLCDATA(it.RenderedHTML))
		fmt.Fprintf(&b, "    <excerpt:encoded>%s</excerpt:encoded>\n", wrapXMLCDATA(it.Excerpt))
		fmt.Fprintf(&b, "    <wp:post_id>%d</wp:post_id>\n", postIDByRawID[it.ID])
		fmt.Fprintf(&b, "    <wp:post_date_gmt>%s</wp:post_date_gmt>\n", postDate.Format("2006-01-02 15:04:05"))
		fmt.Fprintf(&b, "    <wp:comment_status>%s</wp:comment_status>\n", xmlEscape(cmtStatus))
		fmt.Fprintf(&b, "    <wp:post_name>%s</wp:post_name>\n", xmlEscape(it.Slug))
		fmt.Fprintf(&b, "    <wp:status>%s</wp:status>\n", xmlEscape(wpStatus))
		fmt.Fprintf(&b, "    <wp:post_parent>%d</wp:post_parent>\n", parentNum)
		fmt.Fprintf(&b, "    <wp:menu_order>%d</wp:menu_order>\n", it.MenuOrder)
		fmt.Fprintf(&b, "    <wp:post_type>%s</wp:post_type>\n", xmlEscape(it.Type))
		fmt.Fprintf(&b, "    <wp:is_sticky>%d</wp:is_sticky>\n", isSticky)

		for _, tidRef := range it.TermIDs {
			if tm, ok := termByID[tidRef]; ok {
				domain := tm.Taxonomy
				if domain == "tag" {
					domain = "post_tag"
				}
				fmt.Fprintf(&b, "    <category domain=%q nicename=%q>%s</category>\n",
					xmlEscape(domain), xmlEscape(tm.Slug), xmlEscape(tm.Name))
			}
		}
		wxrMeta := cloneRecord(it.Fields)
		if wxrMeta == nil {
			wxrMeta = make(Record)
		}
		if it.FeaturedMediaID != "" {
			if attPostID := mediaPostIDByRawID[it.FeaturedMediaID]; attPostID > 0 {
				wxrMeta["_thumbnail_id"] = strconv.Itoa(attPostID)
			} else {
				wxrMeta["_thumbnail_id"] = it.FeaturedMediaID
			}
		}
		if b64Blocks, encSHA := encodeBlocksWXRPostMeta(it.Blocks, it.RenderedHTML); b64Blocks != "" {
			wxrMeta["_rawgo_blocks_b64"] = b64Blocks
			wxrMeta["_rawgo_encoded_sha256"] = encSHA
		}
		writeWXRPostMetaXML(&b, "    ", wxrMeta)

		postCmts := slices.Clone(commentsByCID[it.ID])
		sort.Slice(postCmts, func(i, j int) bool {
			if postCmts[i].CreatedAt.Equal(postCmts[j].CreatedAt) {
				return postCmts[i].ID < postCmts[j].ID
			}
			return postCmts[i].CreatedAt.Before(postCmts[j].CreatedAt)
		})
		cmtNumByRawID := make(map[string]int, len(postCmts))
		for _, cmt := range postCmts {
			cmtNumByRawID[cmt.ID] = nextCommentID
			nextCommentID++
		}
		for _, cmt := range postCmts {
			wpAppr := "1"
			if cmt.Status == "pending" {
				wpAppr = "0"
			} else if cmt.Status == "trash" {
				wpAppr = "trash"
			}
			b.WriteString("    <wp:comment>\n")
			fmt.Fprintf(&b, "      <wp:comment_id>%d</wp:comment_id>\n", cmtNumByRawID[cmt.ID])
			fmt.Fprintf(&b, "      <wp:comment_author>%s</wp:comment_author>\n", xmlEscape(cmt.AuthorName))
			fmt.Fprintf(&b, "      <wp:comment_author_email>%s</wp:comment_author_email>\n", xmlEscape(cmt.AuthorEmail))
			fmt.Fprintf(&b, "      <wp:comment_author_url>%s</wp:comment_author_url>\n", xmlEscape(cmt.AuthorURL))
			fmt.Fprintf(&b, "      <wp:comment_date_gmt>%s</wp:comment_date_gmt>\n", cmt.CreatedAt.UTC().Format("2006-01-02 15:04:05"))
			fmt.Fprintf(&b, "      <wp:comment_content>%s</wp:comment_content>\n", wrapXMLCDATA(cmt.Body))
			fmt.Fprintf(&b, "      <wp:comment_approved>%s</wp:comment_approved>\n", wpAppr)
			fmt.Fprintf(&b, "      <wp:comment_parent>%d</wp:comment_parent>\n", cmtNumByRawID[cmt.ParentID])
			writeWXRMetaTagXML(&b, "      ", "wp:commentmeta", cmt.Meta)
			b.WriteString("    </wp:comment>\n")
		}
		b.WriteString("  </item>\n")
	}

	// Export Navigation Menu Items (<wp:post_type>nav_menu_item</wp:post_type>) with parent hierarchy & object references.
	if includeMenus {
		orderSeq := 1
		var writeMenuItems func(mn NavigationMenu, mSlug, mTitle string, list []MenuItem, parentPostID int)
		writeMenuItems = func(mn NavigationMenu, mSlug, mTitle string, list []MenuItem, parentPostID int) {
			for _, mi := range list {
				curMenuPostID := nextPostID
				nextPostID++
				curOrder := orderSeq
				orderSeq++

				wpItemType := "custom"
				wpObj := firstNonEmpty(mi.ObjectSlug, mi.Type)
				wpObjID := mi.ContentID
				if mi.ContentID != "" {
					wpItemType = "post_type"
					if numID := postIDByRawID[mi.ContentID]; numID > 0 {
						wpObjID = strconv.Itoa(numID)
					}
					if wpObj == "" || wpObj == "custom" {
						wpObj = "page"
					}
				} else if mi.Type == "taxonomy" {
					wpItemType = "taxonomy"
				}

				b.WriteString("  <item>\n")
				fmt.Fprintf(&b, "    <title>%s</title>\n", xmlEscape(mi.Label))
				fmt.Fprintf(&b, "    <wp:post_id>%d</wp:post_id>\n", curMenuPostID)
				b.WriteString("    <wp:status>publish</wp:status>\n")
				fmt.Fprintf(&b, "    <wp:menu_order>%d</wp:menu_order>\n", curOrder)
				b.WriteString("    <wp:post_type>nav_menu_item</wp:post_type>\n")
				fmt.Fprintf(&b, "    <category domain=\"nav_menu\" nicename=%q>%s</category>\n", xmlEscape(mSlug), xmlEscape(mTitle))
				writeWXRPostMetaXML(&b, "    ", Record{
					"_menu_item_type":             wpItemType,
					"_menu_item_menu_item_parent": strconv.Itoa(parentPostID),
					"_menu_item_object_id":        wpObjID,
					"_menu_item_object":           wpObj,
					"_menu_item_target":           mi.Target,
					"_menu_item_classes":          mi.CSSClasses,
					"_menu_item_xfn":              mi.XFN,
					"_menu_item_url":              mi.URL,
					"_rawgo_menu_type":            mi.Type,
				})
				b.WriteString("  </item>\n")

				if len(mi.Children) > 0 {
					writeMenuItems(mn, mSlug, mTitle, mi.Children, curMenuPostID)
				}
			}
		}
		for _, mn := range menus {
			mSlug := firstNonEmpty(Slugify(mn.Slug), Slugify(mn.Location))
			if mSlug == "" {
				mSlug = Slugify(mn.Title)
			}
			if mSlug == "" {
				continue
			}
			writeMenuItems(mn, mSlug, firstNonEmpty(mn.Title, mSlug), mn.Items, 0)
		}
	}

	b.WriteString("</channel>\n</rss>\n")
	_ = p.recordAudit(ctx, pr, "tools.exported.wxr", "tools", "export.wxr.xml", fmt.Sprintf("Exported WordPress WXR 1.2 XML (%d items, %d menus)", len(items), len(menus)), nil)
	return []byte(b.String()), nil
}

func mapRawGoStatusToWP(st ContentStatus, vis string) string {
	if vis == "private" && st == StatusPublished {
		return "private"
	}
	switch st {
	case StatusPublished:
		return "publish"
	case StatusInReview:
		return "pending"
	case StatusScheduled:
		return "future"
	case StatusTrash:
		return "trash"
	default:
		return "draft"
	}
}

func mapWPStatusToRawGo(wpStatus string) (ContentStatus, string) {
	switch strings.ToLower(strings.TrimSpace(wpStatus)) {
	case "publish", "published":
		return StatusPublished, "public"
	case "private":
		return StatusPublished, "private"
	case "pending", "in_review":
		return StatusInReview, "public"
	case "future", "scheduled":
		return StatusScheduled, "public"
	case "trash":
		return StatusTrash, "public"
	default:
		return StatusDraft, "public"
	}
}

type wxrRSS struct {
	Channel wxrChannel `xml:"channel"`
}

type wxrAuthor struct {
	ID          int    `xml:"http://wordpress.org/export/1.2/ author_id"`
	Login       string `xml:"http://wordpress.org/export/1.2/ author_login"`
	Email       string `xml:"http://wordpress.org/export/1.2/ author_email"`
	DisplayName string `xml:"http://wordpress.org/export/1.2/ author_display_name"`
	FirstName   string `xml:"http://wordpress.org/export/1.2/ author_first_name"`
	LastName    string `xml:"http://wordpress.org/export/1.2/ author_last_name"`
}

type wxrChannel struct {
	Title       string        `xml:"title"`
	Authors     []wxrAuthor   `xml:"http://wordpress.org/export/1.2/ author"`
	Categories  []wxrCategory `xml:"http://wordpress.org/export/1.2/ category"`
	Tags        []wxrTag      `xml:"http://wordpress.org/export/1.2/ tag"`
	CustomTerms []wxrTerm     `xml:"http://wordpress.org/export/1.2/ term"`
	Items       []wxrItem     `xml:"item"`
}

type wxrMetaPair struct {
	Key   string `xml:"http://wordpress.org/export/1.2/ meta_key"`
	Value string `xml:"http://wordpress.org/export/1.2/ meta_value"`
}

type wxrCategory struct {
	Nicename    string        `xml:"http://wordpress.org/export/1.2/ category_nicename"`
	Parent      string        `xml:"http://wordpress.org/export/1.2/ category_parent"`
	Name        string        `xml:"http://wordpress.org/export/1.2/ cat_name"`
	Description string        `xml:"http://wordpress.org/export/1.2/ category_description"`
	TermMeta    []wxrMetaPair `xml:"http://wordpress.org/export/1.2/ termmeta"`
}

type wxrTag struct {
	Slug        string        `xml:"http://wordpress.org/export/1.2/ tag_slug"`
	Name        string        `xml:"http://wordpress.org/export/1.2/ tag_name"`
	Description string        `xml:"http://wordpress.org/export/1.2/ tag_description"`
	TermMeta    []wxrMetaPair `xml:"http://wordpress.org/export/1.2/ termmeta"`
}

type wxrTerm struct {
	Taxonomy    string        `xml:"http://wordpress.org/export/1.2/ term_taxonomy"`
	Slug        string        `xml:"http://wordpress.org/export/1.2/ term_slug"`
	Parent      string        `xml:"http://wordpress.org/export/1.2/ term_parent"`
	Name        string        `xml:"http://wordpress.org/export/1.2/ term_name"`
	Description string        `xml:"http://wordpress.org/export/1.2/ term_description"`
	TermMeta    []wxrMetaPair `xml:"http://wordpress.org/export/1.2/ termmeta"`
}

type wxrItemTerm struct {
	Domain   string `xml:"domain,attr"`
	Nicename string `xml:"nicename,attr"`
	Name     string `xml:",chardata"`
}

type wxrComment struct {
	ID          int           `xml:"http://wordpress.org/export/1.2/ comment_id"`
	Parent      int           `xml:"http://wordpress.org/export/1.2/ comment_parent"`
	Author      string        `xml:"http://wordpress.org/export/1.2/ comment_author"`
	AuthorEmail string        `xml:"http://wordpress.org/export/1.2/ comment_author_email"`
	AuthorURL   string        `xml:"http://wordpress.org/export/1.2/ comment_author_url"`
	DateGMT     string        `xml:"http://wordpress.org/export/1.2/ comment_date_gmt"`
	Content     string        `xml:"http://wordpress.org/export/1.2/ comment_content"`
	Approved    string        `xml:"http://wordpress.org/export/1.2/ comment_approved"`
	CommentMeta []wxrMetaPair `xml:"http://wordpress.org/export/1.2/ commentmeta"`
}

type wxrItem struct {
	Title         string        `xml:"title"`
	Creator       string        `xml:"http://purl.org/dc/elements/1.1/ creator"`
	Encoded       string        `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
	Excerpt       string        `xml:"http://wordpress.org/export/1.2/excerpt/ encoded"`
	PostID        int           `xml:"http://wordpress.org/export/1.2/ post_id"`
	PostParent    int           `xml:"http://wordpress.org/export/1.2/ post_parent"`
	PostDateGMT   string        `xml:"http://wordpress.org/export/1.2/ post_date_gmt"`
	CommentStatus string        `xml:"http://wordpress.org/export/1.2/ comment_status"`
	PostName      string        `xml:"http://wordpress.org/export/1.2/ post_name"`
	Status        string        `xml:"http://wordpress.org/export/1.2/ status"`
	MenuOrder     int           `xml:"http://wordpress.org/export/1.2/ menu_order"`
	PostType      string        `xml:"http://wordpress.org/export/1.2/ post_type"`
	AttachmentURL string        `xml:"http://wordpress.org/export/1.2/ attachment_url"`
	IsSticky      int           `xml:"http://wordpress.org/export/1.2/ is_sticky"`
	Terms         []wxrItemTerm `xml:"category"`
	PostMeta      []wxrMetaPair `xml:"http://wordpress.org/export/1.2/ postmeta"`
	Comments      []wxrComment  `xml:"http://wordpress.org/export/1.2/ comment"`
}

var (
	wxrBlockSplitRe = regexp.MustCompile(`(?is)<(h[1-6]|p|blockquote|pre|li)\b[^>]*>(.*?)</(?:h[1-6]|p|blockquote|pre|li)>`)
	wxrStripTagsRe  = regexp.MustCompile(`(?s)<[^>]*>`)
)

func parseHTMLIntoSafeBlocks(rawHTML string) []ContentBlock {
	cleaned := dangerousBlockPairRe.ReplaceAllString(rawHTML, "")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return nil
	}
	matches := wxrBlockSplitRe.FindAllStringSubmatch(cleaned, -1)
	var blocks []ContentBlock
	for i, m := range matches {
		tag := strings.ToLower(m[1])
		txt := strings.TrimSpace(html.UnescapeString(wxrStripTagsRe.ReplaceAllString(m[2], "")))
		if txt == "" {
			continue
		}
		id := fmt.Sprintf("wxr_%d", i+1)
		switch {
		case strings.HasPrefix(tag, "h"):
			lvl := int(tag[1] - '0')
			blocks = append(blocks, ContentBlock{ID: id, Type: "heading", Level: lvl, Text: txt})
		case tag == "blockquote":
			blocks = append(blocks, ContentBlock{ID: id, Type: "quote", Text: txt})
		case tag == "pre":
			blocks = append(blocks, ContentBlock{ID: id, Type: "code", Text: txt})
		case tag == "li":
			if len(blocks) > 0 && blocks[len(blocks)-1].Type == "list" {
				blocks[len(blocks)-1].Items = append(blocks[len(blocks)-1].Items, txt)
			} else {
				blocks = append(blocks, ContentBlock{ID: id, Type: "list", Items: []string{txt}})
			}
		default:
			blocks = append(blocks, ContentBlock{ID: id, Type: "paragraph", Text: txt})
		}
	}
	if len(blocks) == 0 {
		plain := strings.TrimSpace(html.UnescapeString(wxrStripTagsRe.ReplaceAllString(cleaned, "")))
		if plain != "" {
			for idx, para := range strings.Split(plain, "\n\n") {
				if p := strings.TrimSpace(para); p != "" {
					blocks = append(blocks, ContentBlock{ID: fmt.Sprintf("wxr_p_%d", idx+1), Type: "paragraph", Text: p})
				}
			}
		}
	}
	return blocks
}

func wrapXMLCDATA(s string) string {
	return "<![CDATA[" + strings.ReplaceAll(s, "]]>", "]]]]><![CDATA[>") + "]]>"
}

// ImportWXR12XML parses a WordPress WXR 1.2 XML export using Go's standard library encoding/xml,
// sanitizing imported HTML into structured ContentBlocks and converting authors, hierarchical categories/tags/terms,
// posts, pages, custom post types, custom fields, threaded comments, and navigation menus.
func (p *Panel) ImportWXR12XML(ctx context.Context, pr *Principal, rawXML []byte, opts ImportOptions) (ImportReport, error) {
	if err := p.checkCapability(ctx, pr, "tools.import", "tools", "import"); err != nil {
		return ImportReport{}, err
	}
	if len(bytes.TrimSpace(rawXML)) == 0 {
		return ImportReport{}, errors.New("admin: empty WXR XML payload")
	}
	var doc wxrRSS
	dec := xml.NewDecoder(bytes.NewReader(rawXML))
	if err := dec.Decode(&doc); err != nil {
		return ImportReport{}, fmt.Errorf("admin: invalid WXR 1.2 XML: %w", err)
	}

	tid := effectiveTenantID(pr, true)
	wxrAuthorsByLogin := make(map[string]wxrAuthor, len(doc.Channel.Authors))
	for _, wa := range doc.Channel.Authors {
		loginKey := Slugify(wa.Login)
		if loginKey != "" {
			wxrAuthorsByLogin[loginKey] = wa
		}
	}

	// Build local user lookup + optional author mapping / auto-creation.
	findLocalUser := func(keyOrEmail string) (UserAccount, bool) {
		k := strings.TrimSpace(keyOrEmail)
		if k == "" {
			return UserAccount{}, false
		}
		ks := Slugify(k)
		p.cms.mu.RLock()
		defer p.cms.mu.RUnlock()
		if u, ok := p.cms.Users[k]; ok && (tid == "" || u.TenantID == "" || u.TenantID == tid) {
			return u, true
		}
		for _, u := range p.cms.Users {
			if tid != "" && u.TenantID != "" && u.TenantID != tid {
				continue
			}
			if strings.EqualFold(u.Username, k) || (ks != "" && Slugify(u.Username) == ks) || (strings.Contains(k, "@") && strings.EqualFold(u.Email, k)) {
				return u, true
			}
		}
		return UserAccount{}, false
	}

	authorsCreated := 0
	createdLogins := make(map[string]UserAccount)
	resolveAuthor := func(rawCreator string) (string, string) {
		creator := strings.TrimSpace(rawCreator)
		creatorSlug := Slugify(creator)
		// 1. Explicit AuthorMap override (`source_login -> target_user_id_or_username`)
		if len(opts.AuthorMap) > 0 {
			mapped := strings.TrimSpace(opts.AuthorMap[creator])
			if mapped == "" && creatorSlug != "" {
				mapped = strings.TrimSpace(opts.AuthorMap[creatorSlug])
			}
			if mapped != "" {
				if u, ok := findLocalUser(mapped); ok {
					return u.ID, firstNonEmpty(u.DisplayName, u.Username)
				}
				return mapped, mapped
			}
		}
		// 2. Match existing local user by ID, username, or <wp:author_email>
		if u, ok := findLocalUser(creator); ok {
			return u.ID, firstNonEmpty(u.DisplayName, u.Username)
		}
		if wa, hasWA := wxrAuthorsByLogin[creatorSlug]; hasWA && wa.Email != "" {
			if u, ok := findLocalUser(wa.Email); ok {
				return u.ID, firstNonEmpty(u.DisplayName, u.Username)
			}
		}
		// 3. Create missing <wp:author> (when requested) as non-admin "author" role
		if opts.CreateMissingAuthors && creatorSlug != "" {
			if cu, already := createdLogins[creatorSlug]; already {
				return cu.ID, firstNonEmpty(cu.DisplayName, cu.Username)
			}
			wa := wxrAuthorsByLogin[creatorSlug]
			email := strings.TrimSpace(wa.Email)
			if email == "" || !strings.Contains(email, "@") {
				email = creatorSlug + "@imported.local"
			}
			disp := firstNonEmpty(strings.TrimSpace(wa.DisplayName), strings.TrimSpace(creator))
			if opts.DryRun {
				authorsCreated++
				fake := UserAccount{ID: "dry_" + creatorSlug, Username: creatorSlug, DisplayName: disp}
				createdLogins[creatorSlug] = fake
				return fake.ID, disp
			}
			created, cErr := p.CreateUser(ctx, pr, UserInput{
				Username:    creatorSlug,
				Email:       email,
				DisplayName: disp,
				FirstName:   strings.TrimSpace(wa.FirstName),
				LastName:    strings.TrimSpace(wa.LastName),
				Password:    newRandomID("imp_pw_") + "!Aa9",
				Roles:       []string{"author"},
				Status:      "active",
			})
			if cErr == nil {
				authorsCreated++
				createdLogins[creatorSlug] = created
				return created.ID, firstNonEmpty(created.DisplayName, created.Username)
			}
		}
		// 4. DefaultAuthorID fallback (when explicitly configured)
		if defID := strings.TrimSpace(opts.DefaultAuthorID); defID != "" {
			if u, ok := findLocalUser(defID); ok {
				return u.ID, firstNonEmpty(u.DisplayName, u.Username)
			}
			return defID, defID
		}
		if wa, hasWA := wxrAuthorsByLogin[creatorSlug]; hasWA && strings.TrimSpace(wa.DisplayName) != "" {
			return creatorSlug, strings.TrimSpace(wa.DisplayName)
		}
		return creatorSlug, creator
	}

	var bundle PortableSiteBundle
	type wxrNavMenuDef struct {
		Slug         string
		Title        string
		Location     string
		Locations    []string
		AutoAddPages bool
	}
	navMenuDefs := make(map[string]wxrNavMenuDef)

	for _, cat := range doc.Channel.Categories {
		slug := Slugify(cat.Nicename)
		if slug == "" {
			slug = Slugify(cat.Name)
		}
		if slug != "" {
			parentID := ""
			if pSlug := Slugify(cat.Parent); pSlug != "" {
				parentID = "category:" + pSlug
			}
			bundle.Terms = append(bundle.Terms, Term{
				ID:          "category:" + slug,
				Taxonomy:    "category",
				ParentID:    parentID,
				Name:        strings.TrimSpace(cat.Name),
				Slug:        slug,
				Description: strings.TrimSpace(cat.Description),
				Meta:        decodeWXRMetaPairs(cat.TermMeta),
			})
		}
	}
	for _, tg := range doc.Channel.Tags {
		slug := Slugify(tg.Slug)
		if slug == "" {
			slug = Slugify(tg.Name)
		}
		if slug != "" {
			bundle.Terms = append(bundle.Terms, Term{
				ID:          "tag:" + slug,
				Taxonomy:    "tag",
				Name:        strings.TrimSpace(tg.Name),
				Slug:        slug,
				Description: strings.TrimSpace(tg.Description),
				Meta:        decodeWXRMetaPairs(tg.TermMeta),
			})
		}
	}
	for _, ct := range doc.Channel.CustomTerms {
		rawTax := strings.ToLower(strings.TrimSpace(ct.Taxonomy))
		if rawTax == "nav_menu" || Slugify(rawTax) == "nav-menu" {
			mSlug := Slugify(ct.Slug)
			if mSlug == "" {
				mSlug = Slugify(ct.Name)
			}
			if mSlug != "" {
				tmMeta := decodeWXRMetaPairs(ct.TermMeta)
				loc := mSlug
				var locs []string
				autoAdd := false
				if tmMeta != nil {
					if l := strings.TrimSpace(fmt.Sprint(tmMeta["_rawgo_menu_location"])); l != "" && tmMeta["_rawgo_menu_location"] != nil {
						loc = l
					}
					if arr, ok := tmMeta["_rawgo_menu_locations"].([]any); ok {
						for _, v := range arr {
							if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
								locs = append(locs, s)
							}
						}
					}
					autoAdd = boolFromAny(tmMeta["_rawgo_auto_add_pages"], false)
				}
				navMenuDefs[mSlug] = wxrNavMenuDef{
					Slug:         mSlug,
					Title:        firstNonEmpty(strings.TrimSpace(ct.Name), mSlug),
					Location:     loc,
					Locations:    locs,
					AutoAddPages: autoAdd,
				}
			}
			continue
		}
		tax := Slugify(ct.Taxonomy)
		if tax == "post-tag" {
			tax = "tag"
		}
		slug := Slugify(ct.Slug)
		if slug == "" {
			slug = Slugify(ct.Name)
		}
		if tax != "" && slug != "" {
			if _, hasTx := p.taxonomies[tax]; !hasTx && tax != "category" && tax != "tag" {
				_ = p.RegisterTaxonomy(TaxonomySpec{Slug: tax, Title: strings.ToUpper(tax[:1]) + tax[1:], SingularTitle: tax, Hierarchical: ct.Parent != ""})
			}
			parentID := ""
			if pSlug := Slugify(ct.Parent); pSlug != "" {
				parentID = tax + ":" + pSlug
			}
			bundle.Terms = append(bundle.Terms, Term{
				ID:          tax + ":" + slug,
				Taxonomy:    tax,
				ParentID:    parentID,
				Name:        strings.TrimSpace(ct.Name),
				Slug:        slug,
				Description: strings.TrimSpace(ct.Description),
				Meta:        decodeWXRMetaPairs(ct.TermMeta),
			})
		}
	}

	seenTerms := make(map[string]bool)
	for _, tm := range bundle.Terms {
		seenTerms[tm.ID] = true
	}

	// Pre-assign temporary content & attachment IDs so <wp:post_parent>, _thumbnail_id, and nav_menu_item object IDs resolve regardless of XML item order.
	wxrPostIDToCID := make(map[int]string)
	wxrPostIDToSlugType := make(map[int][2]string)
	wxrAttachmentIDToTempMedID := make(map[int]string)
	for idx, item := range doc.Channel.Items {
		pType := Slugify(item.PostType)
		if pType == "" {
			pType = "post"
		}
		if pType == "attachment" {
			tempMedID := fmt.Sprintf("wxr_med_%d", idx+1)
			if item.PostID > 0 {
				tempMedID = fmt.Sprintf("wxr_med_%d", item.PostID)
				wxrAttachmentIDToTempMedID[item.PostID] = tempMedID
			}
			upID, _ := resolveAuthor(item.Creator)
			attMeta := decodeWXRMetaPairs(item.PostMeta)
			bundle.Media = append(bundle.Media, parseWXRAttachmentItem(
				tempMedID,
				item.Title,
				item.Encoded,
				item.Excerpt,
				item.PostName,
				item.PostDateGMT,
				item.AttachmentURL,
				upID,
				attMeta,
			))
			continue
		}
		if pType == "nav-menu-item" || pType == "revision" {
			continue
		}
		slug := Slugify(item.PostName)
		if slug == "" {
			slug = Slugify(item.Title)
		}
		cid := fmt.Sprintf("wxr_item_%d_%s", idx+1, slug)
		if item.PostID > 0 {
			wxrPostIDToCID[item.PostID] = cid
			wxrPostIDToSlugType[item.PostID] = [2]string{pType, slug}
		}
	}

	type rawNavItemNode struct {
		postID       int
		parentPostID int
		menuSlug     string
		menuTitle    string
		order        int
		item         MenuItem
	}
	var rawNavNodes []rawNavItemNode

	for idx, item := range doc.Channel.Items {
		pType := Slugify(item.PostType)
		if pType == "" {
			pType = "post"
		}
		if pType == "attachment" || pType == "revision" {
			continue
		}
		if pType == "nav-menu-item" {
			meta := decodeWXRMetaPairs(item.PostMeta)
			menuSlug, menuTitle := "", ""
			for _, itm := range item.Terms {
				if strings.ToLower(strings.TrimSpace(itm.Domain)) == "nav_menu" || Slugify(itm.Domain) == "nav-menu" {
					menuSlug = firstNonEmpty(Slugify(itm.Nicename), Slugify(itm.Name))
					menuTitle = strings.TrimSpace(itm.Name)
					break
				}
			}
			if menuSlug == "" {
				continue
			}
			parentPostID := 0
			objIDStr := ""
			objSlug := ""
			wpItemType := ""
			rawType := ""
			itemURL := ""
			target := ""
			classes := ""
			xfn := ""
			if meta != nil {
				parentPostID, _ = strconv.Atoi(strings.TrimSpace(fmt.Sprint(meta["_menu_item_menu_item_parent"])))
				if meta["_menu_item_object_id"] != nil {
					objIDStr = strings.TrimSpace(fmt.Sprint(meta["_menu_item_object_id"]))
				}
				if meta["_menu_item_object"] != nil {
					objSlug = strings.TrimSpace(fmt.Sprint(meta["_menu_item_object"]))
				}
				if meta["_menu_item_type"] != nil {
					wpItemType = strings.TrimSpace(fmt.Sprint(meta["_menu_item_type"]))
				}
				if meta["_rawgo_menu_type"] != nil {
					rawType = strings.TrimSpace(fmt.Sprint(meta["_rawgo_menu_type"]))
				}
				if meta["_menu_item_url"] != nil {
					itemURL = strings.TrimSpace(fmt.Sprint(meta["_menu_item_url"]))
				}
				if meta["_menu_item_target"] != nil {
					target = strings.TrimSpace(fmt.Sprint(meta["_menu_item_target"]))
				}
				if meta["_menu_item_classes"] != nil {
					classes = strings.TrimSpace(fmt.Sprint(meta["_menu_item_classes"]))
				}
				if meta["_menu_item_xfn"] != nil {
					xfn = strings.TrimSpace(fmt.Sprint(meta["_menu_item_xfn"]))
				}
			}
			mappedCID := ""
			if numObjID, err := strconv.Atoi(objIDStr); err == nil && numObjID > 0 {
				if cid, ok := wxrPostIDToCID[numObjID]; ok {
					mappedCID = cid
					if itemURL == "" {
						st := wxrPostIDToSlugType[numObjID]
						if st[0] == "page" {
							itemURL = "/pages/" + st[1]
						} else {
							itemURL = "/posts/" + st[1]
						}
					}
				}
			} else if objIDStr != "" && objIDStr != "0" {
				mappedCID = objIDStr
			}
			if itemURL == "" || !IsSafeHrefOrSrc(itemURL) {
				itemURL = "/"
			}
			mType := firstNonEmpty(rawType, objSlug)
			if mType == "" {
				if wpItemType == "taxonomy" {
					mType = "taxonomy"
				} else {
					mType = "custom"
				}
			}
			postID := item.PostID
			if postID <= 0 {
				postID = 100000 + idx + 1
			}
			rawNavNodes = append(rawNavNodes, rawNavItemNode{
				postID:       postID,
				parentPostID: parentPostID,
				menuSlug:     menuSlug,
				menuTitle:    menuTitle,
				order:        item.MenuOrder,
				item: MenuItem{
					ID:         fmt.Sprintf("mi_%s_%d", menuSlug, postID),
					Label:      firstNonEmpty(strings.TrimSpace(item.Title), "Menu Link"),
					URL:        itemURL,
					ContentID:  mappedCID,
					Target:     target,
					Type:       mType,
					ObjectSlug: objSlug,
					CSSClasses: classes,
					XFN:        xfn,
				},
			})
			continue
		}

		st, vis := mapWPStatusToRawGo(item.Status)
		slug := Slugify(item.PostName)
		if slug == "" {
			slug = Slugify(item.Title)
		}
		cid := fmt.Sprintf("wxr_item_%d_%s", idx+1, slug)
		if item.PostID > 0 && wxrPostIDToCID[item.PostID] != "" {
			cid = wxrPostIDToCID[item.PostID]
		}
		parentCID := ""
		if item.PostParent > 0 {
			parentCID = wxrPostIDToCID[item.PostParent]
		}

		var itemTermIDs []string
		for _, itm := range item.Terms {
			dom := Slugify(itm.Domain)
			if dom == "nav-menu" {
				continue
			}
			if dom == "post-tag" || dom == "" {
				dom = "tag"
			}
			tslug := Slugify(itm.Nicename)
			if tslug == "" {
				tslug = Slugify(itm.Name)
			}
			if tslug == "" {
				continue
			}
			tKey := dom + ":" + tslug
			if !seenTerms[tKey] {
				seenTerms[tKey] = true
				if _, hasTx := p.taxonomies[dom]; !hasTx && dom != "category" && dom != "tag" {
					_ = p.RegisterTaxonomy(TaxonomySpec{Slug: dom, Title: strings.ToUpper(dom[:1]) + dom[1:], SingularTitle: dom})
				}
				bundle.Terms = append(bundle.Terms, Term{
					ID:       tKey,
					Taxonomy: dom,
					Name:     strings.TrimSpace(itm.Name),
					Slug:     tslug,
				})
			}
			itemTermIDs = append(itemTermIDs, tKey)
		}

		createdAt := time.Now().UTC()
		if dt, err := time.Parse("2006-01-02 15:04:05", strings.TrimSpace(item.PostDateGMT)); err == nil {
			createdAt = dt.UTC()
		}
		var pubAtPtr, pubedAtPtr *time.Time
		if st == StatusPublished {
			cp := createdAt
			pubedAtPtr = &cp
		} else if st == StatusScheduled {
			cp := createdAt
			pubAtPtr = &cp
		}

		authorID, authorDisplay := resolveAuthor(item.Creator)
		decodedMeta := decodeWXRMetaPairs(item.PostMeta)
		featuredMedID := ""
		if decodedMeta != nil && decodedMeta["_thumbnail_id"] != nil {
			rawThumb := strings.TrimSpace(fmt.Sprint(decodedMeta["_thumbnail_id"]))
			if thumbNum, err := strconv.Atoi(rawThumb); err == nil && wxrAttachmentIDToTempMedID[thumbNum] != "" {
				featuredMedID = wxrAttachmentIDToTempMedID[thumbNum]
			} else if rawThumb != "" && rawThumb != "0" {
				featuredMedID = rawThumb
			}
		}

		bundle.Content = append(bundle.Content, ContentItem{
			ID:              cid,
			Type:            pType,
			Title:           strings.TrimSpace(item.Title),
			Slug:            slug,
			Excerpt:         strings.TrimSpace(item.Excerpt),
			ParentID:        parentCID,
			Status:          st,
			Visibility:      vis,
			Sticky:          item.IsSticky == 1,
			CommentStatus:   normalizeCommentStatus(item.CommentStatus),
			MenuOrder:       item.MenuOrder,
			AuthorID:        authorID,
			AuthorName:      authorDisplay,
			Blocks:          decodeOrParseWXRItemBlocks(item.Encoded, decodedMeta),
			Fields:          decodedMeta,
			TermIDs:         itemTermIDs,
			FeaturedMediaID: featuredMedID,
			PublishAt:       pubAtPtr,
			PublishedAt:     pubedAtPtr,
			CreatedAt:       createdAt,
		})

		// Two-pass over <wp:comment> so <wp:comment_parent> resolves regardless of XML comment ordering.
		cmtRawIDByWXRID := make(map[int]string, len(item.Comments))
		for cIdx, wc := range item.Comments {
			rawCmtID := fmt.Sprintf("wxr_cmt_%d_%d", idx+1, cIdx+1)
			if wc.ID > 0 {
				cmtRawIDByWXRID[wc.ID] = rawCmtID
			}
		}
		for cIdx, wc := range item.Comments {
			cStatus := "approved"
			switch strings.TrimSpace(wc.Approved) {
			case "0", "hold", "pending":
				cStatus = "pending"
			case "spam":
				cStatus = "spam"
			case "trash":
				cStatus = "trash"
			}
			cDate := createdAt
			if dt, err := time.Parse("2006-01-02 15:04:05", strings.TrimSpace(wc.DateGMT)); err == nil {
				cDate = dt.UTC()
			}
			rawCmtID := fmt.Sprintf("wxr_cmt_%d_%d", idx+1, cIdx+1)
			parentCmtID := ""
			if wc.Parent > 0 {
				parentCmtID = cmtRawIDByWXRID[wc.Parent]
			}
			bundle.Comments = append(bundle.Comments, Comment{
				ID:          rawCmtID,
				ParentID:    parentCmtID,
				ContentID:   cid,
				ContentType: pType,
				AuthorName:  strings.TrimSpace(wc.Author),
				AuthorEmail: strings.TrimSpace(wc.AuthorEmail),
				AuthorURL:   strings.TrimSpace(wc.AuthorURL),
				Body:        strings.TrimSpace(wc.Content),
				Status:      cStatus,
				Meta:        decodeWXRMetaPairs(wc.CommentMeta),
				CreatedAt:   cDate,
			})
		}
	}

	// Reconstruct NavigationMenus from nav_menu <wp:term> + nav_menu_item <item> records.
	if len(navMenuDefs) > 0 || len(rawNavNodes) > 0 {
		sort.SliceStable(rawNavNodes, func(i, j int) bool {
			return rawNavNodes[i].order < rawNavNodes[j].order
		})
		byMenu := make(map[string][]rawNavItemNode)
		for _, nd := range rawNavNodes {
			byMenu[nd.menuSlug] = append(byMenu[nd.menuSlug], nd)
			if _, exists := navMenuDefs[nd.menuSlug]; !exists {
				navMenuDefs[nd.menuSlug] = wxrNavMenuDef{
					Slug:     nd.menuSlug,
					Title:    firstNonEmpty(nd.menuTitle, nd.menuSlug),
					Location: nd.menuSlug,
				}
			}
		}
		menuSlugs := make([]string, 0, len(navMenuDefs))
		for ms := range navMenuDefs {
			menuSlugs = append(menuSlugs, ms)
		}
		slices.Sort(menuSlugs)
		for _, ms := range menuSlugs {
			def := navMenuDefs[ms]
			nodes := byMenu[ms]
			childrenByParent := make(map[int][]rawNavItemNode)
			knownNodeIDs := make(map[int]bool, len(nodes))
			for _, nd := range nodes {
				knownNodeIDs[nd.postID] = true
			}
			for _, nd := range nodes {
				par := nd.parentPostID
				if par > 0 && !knownNodeIDs[par] {
					par = 0
				}
				childrenByParent[par] = append(childrenByParent[par], nd)
			}
			var buildTree func(parentID, depth int) []MenuItem
			buildTree = func(parentID, depth int) []MenuItem {
				if depth > 5 {
					return nil
				}
				kids := childrenByParent[parentID]
				if len(kids) == 0 {
					return nil
				}
				out := make([]MenuItem, 0, len(kids))
				for _, k := range kids {
					mi := k.item
					mi.Depth = depth
					mi.Children = buildTree(k.postID, depth+1)
					out = append(out, mi)
				}
				return out
			}
			bundle.Menus = append(bundle.Menus, NavigationMenu{
				Location:     firstNonEmpty(def.Location, def.Slug),
				Slug:         def.Slug,
				Title:        def.Title,
				AutoAddPages: def.AutoAddPages,
				Locations:    def.Locations,
				Items:        buildTree(0, 0),
				UpdatedAt:    time.Now().UTC(),
			})
		}
	}

	jsonBytes, err := json.Marshal(bundle)
	if err != nil {
		return ImportReport{}, err
	}
	rep, err := p.ImportPortableJSON(ctx, pr, jsonBytes, opts)
	rep.Format = "wxr"
	rep.AuthorsImported = authorsCreated
	return rep, err
}

// SiteHealthCheck represents a single actionable check in Tools -> Site Health.
type SiteHealthCheck struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Category  string `json:"category"` // Security | Performance | Persistence | Publishing | Accessibility
	Status    string `json:"status"`   // good | recommended | critical
	Detail    string `json:"detail"`
	ActionURL string `json:"action_url,omitempty"`
}

// SiteHealthReport aggregates WordPress-style Site Health checks, overall status, and copyable diagnostics.
type SiteHealthReport struct {
	OverallStatus    string            `json:"overall_status"` // good | should_be_improved
	PassedCount      int               `json:"passed_count"`
	RecommendedCount int               `json:"recommended_count"`
	CriticalCount    int               `json:"critical_count"`
	Checks           []SiteHealthCheck `json:"checks"`
	InfoText         string            `json:"info_text"`
}

// RunSiteHealthReport evaluates live security, persistence, scheduled-publishing, SEO, and accessibility checks.
func (p *Panel) RunSiteHealthReport(ctx context.Context, pr *Principal) (SiteHealthReport, error) {
	if err := p.checkCapability(ctx, pr, "tools.site_health", "tools", "view_site_health"); err != nil {
		return SiteHealthReport{}, err
	}
	tid := effectiveTenantID(pr, true)
	settings := p.getSettingsValues(tid)
	now := time.Now().UTC()

	var checks []SiteHealthCheck

	// 1. Authentication enforcement
	if p.cfg.AllowUnauthenticated {
		checks = append(checks, SiteHealthCheck{
			ID:       "auth_guard",
			Label:    "Unauthenticated local-dev access is enabled",
			Category: "Security",
			Status:   "critical",
			Detail:   "Config.AllowUnauthenticated is true. Enable an Authenticator before exposing this admin panel on a network.",
		})
	} else {
		checks = append(checks, SiteHealthCheck{
			ID:       "auth_guard",
			Label:    "Fail-closed operator authentication is active",
			Category: "Security",
			Status:   "good",
			Detail:   "Unauthenticated requests are rejected with 401/303 before reaching any admin route.",
		})
	}

	// 2. CSRF protection
	if p.cfg.DisableCSRF {
		checks = append(checks, SiteHealthCheck{
			ID:       "csrf_guard",
			Label:    "CSRF token verification is disabled",
			Category: "Security",
			Status:   "critical",
			Detail:   "State-changing POST/PUT/PATCH/DELETE requests are not verifying HMAC-SHA256 CSRF tokens.",
		})
	} else {
		checks = append(checks, SiteHealthCheck{
			ID:       "csrf_guard",
			Label:    "Stateless HMAC-SHA256 CSRF protection is enforced",
			Category: "Security",
			Status:   "good",
			Detail:   "Every state-changing form and JSON API mutation verifies principal-bound CSRF tokens.",
		})
	}

	// 3. Mandatory Audit Sink
	if p.cfg.DisableMandatoryAudit {
		checks = append(checks, SiteHealthCheck{
			ID:        "audit_sink",
			Label:     "Mandatory fail-closed audit logging is relaxed",
			Category:  "Security",
			Status:    "recommended",
			Detail:    "Audit write failures will not abort administrative mutations.",
			ActionURL: p.prefix + "/audit",
		})
	} else {
		checks = append(checks, SiteHealthCheck{
			ID:        "audit_sink",
			Label:     "Mandatory immutable audit logging is active",
			Category:  "Security",
			Status:    "good",
			Detail:    "Administrative mutations roll back if audit recording fails.",
			ActionURL: p.prefix + "/audit",
		})
	}

	// 4. Persistence Durability
	persistenceMode := "in-memory"
	if p.cms != nil && p.cms.backend != nil {
		persistenceMode = "sql-backend"
		checks = append(checks, SiteHealthCheck{
			ID:       "persistence",
			Label:    "Relational SQL CMS persistence is active",
			Category: "Persistence",
			Status:   "good",
			Detail:   "CMS content, revisions, autosaves, comments, users, and preferences persist transactionally in SQL.",
		})
	} else if p.cms != nil && p.cms.path != "" {
		persistenceMode = "atomic-file (" + p.cms.path + ")"
		checks = append(checks, SiteHealthCheck{
			ID:       "persistence",
			Label:    "Atomic file-backed CMS persistence is active",
			Category: "Persistence",
			Status:   "good",
			Detail:   "CMS state persists via atomic temp-file + fsync + rename.",
		})
	} else {
		checks = append(checks, SiteHealthCheck{
			ID:       "persistence",
			Label:    "CMS state is running in ephemeral memory mode",
			Category: "Persistence",
			Status:   "recommended",
			Detail:   "Configure Config.DataDir or Config.CMSBackend so content survives process restarts.",
		})
	}

	// 5. Scheduled publishing backlog
	var overdueScheduled, totalContent, pendingComments int
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, it := range p.cms.Content {
			if tid != "" && it.TenantID != "" && it.TenantID != tid {
				continue
			}
			if it.Status != StatusTrash {
				totalContent++
			}
			if it.Status == StatusScheduled && it.PublishAt != nil && it.PublishAt.Before(now.Add(-time.Minute)) {
				overdueScheduled++
			}
		}
		for _, cmt := range p.cms.Comments {
			if (tid == "" || cmt.TenantID == "" || cmt.TenantID == tid) && cmt.Status == "pending" {
				pendingComments++
			}
		}
		p.cms.mu.RUnlock()
	}
	if overdueScheduled > 0 {
		checks = append(checks, SiteHealthCheck{
			ID:        "scheduled_posts",
			Label:     fmt.Sprintf("%d scheduled item(s) are past their publish timestamp", overdueScheduled),
			Category:  "Publishing",
			Status:    "recommended",
			Detail:    "Run StartScheduler(ctx, interval) or trigger 'Publish Due Scheduled' on the Dashboard.",
			ActionURL: p.prefix,
		})
	} else {
		checks = append(checks, SiteHealthCheck{
			ID:       "scheduled_posts",
			Label:    "Scheduled publishing queue is up to date",
			Category: "Publishing",
			Status:   "good",
			Detail:   "Zero overdue scheduled entries detected.",
		})
	}

	// 6. Search Engine Visibility & Maintenance Mode
	if reading := settings["reading"]; reading != nil && boolFromAny(reading["discourage_search_engines"], false) {
		checks = append(checks, SiteHealthCheck{
			ID:        "robots_noindex",
			Label:     "Search engines are discouraged from indexing this site",
			Category:  "Publishing",
			Status:    "recommended",
			Detail:    "Settings -> Reading has 'Discourage search engines' enabled.",
			ActionURL: p.prefix + "/settings?group=reading",
		})
	}
	if gen := settings["general"]; gen != nil && boolFromAny(gen["maintenance_mode"], false) {
		checks = append(checks, SiteHealthCheck{
			ID:        "maintenance_mode",
			Label:     "Maintenance Mode flag is currently enabled",
			Category:  "Publishing",
			Status:    "recommended",
			Detail:    "Settings -> General has Maintenance Mode turned on.",
			ActionURL: p.prefix + "/settings?group=general",
		})
	}

	// 7. Media Alt-Text Accessibility Check
	mediaItems, _ := p.media.List(ctx, tid, "")
	missingAlt := 0
	for _, m := range mediaItems {
		if strings.HasPrefix(m.MIMEType, "image/") && strings.TrimSpace(m.AltText) == "" {
			missingAlt++
		}
	}
	if missingAlt > 0 {
		checks = append(checks, SiteHealthCheck{
			ID:        "media_alt_text",
			Label:     fmt.Sprintf("%d uploaded image(s) are missing alternative text", missingAlt),
			Category:  "Accessibility",
			Status:    "recommended",
			Detail:    "Add descriptive Alt Text in the Media Library so screen-reader users receive equivalent context.",
			ActionURL: p.prefix + "/media?mime=image",
		})
	} else {
		checks = append(checks, SiteHealthCheck{
			ID:       "media_alt_text",
			Label:    "All uploaded images include alternative text",
			Category: "Accessibility",
			Status:   "good",
			Detail:   fmt.Sprintf("Verified across %d media library item(s).", len(mediaItems)),
		})
	}

	var rep SiteHealthReport
	rep.Checks = checks
	for _, c := range checks {
		switch c.Status {
		case "good":
			rep.PassedCount++
		case "recommended":
			rep.RecommendedCount++
		case "critical":
			rep.CriticalCount++
		}
	}
	rep.OverallStatus = "good"
	if rep.CriticalCount > 0 || rep.RecommendedCount > 2 {
		rep.OverallStatus = "should_be_improved"
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	siteTitle, _ := p.resolveSiteIdentity(tid)

	var info strings.Builder
	info.WriteString("### rawgo-admin ###\n")
	fmt.Fprintf(&info, "version: %s\n", Version)
	fmt.Fprintf(&info, "site_title: %s\n", siteTitle)
	fmt.Fprintf(&info, "site_url: %s\n", normalizeSiteBaseURL(p.cfg.SiteURL))
	fmt.Fprintf(&info, "admin_prefix: %s\n", p.prefix)
	fmt.Fprintf(&info, "active_theme: %s\n", p.ActiveTheme().ID)
	fmt.Fprintf(&info, "locales: %d\n\n", len(p.Locales()))

	info.WriteString("### persistence-and-security ###\n")
	fmt.Fprintf(&info, "cms_storage: %s\n", persistenceMode)
	fmt.Fprintf(&info, "cluster_replicator: %v\n", p.cms != nil && p.cms.replicator != nil)
	fmt.Fprintf(&info, "csrf_enforced: %v\n", !p.cfg.DisableCSRF)
	fmt.Fprintf(&info, "mandatory_audit: %v\n", !p.cfg.DisableMandatoryAudit)
	fmt.Fprintf(&info, "max_upload_bytes: %d\n", p.maxUpBytes)
	fmt.Fprintf(&info, "max_inflight_requests: %d\n\n", cap(p.inFlightSem))

	info.WriteString("### content-inventory ###\n")
	fmt.Fprintf(&info, "content_types: %d\n", len(p.ContentTypes()))
	fmt.Fprintf(&info, "non_trashed_entries: %d\n", totalContent)
	fmt.Fprintf(&info, "media_assets: %d\n", len(mediaItems))
	fmt.Fprintf(&info, "pending_comments: %d\n", pendingComments)
	fmt.Fprintf(&info, "backoffice_resources: %d\n\n", len(p.Resources()))

	info.WriteString("### go-runtime ###\n")
	fmt.Fprintf(&info, "go_version: %s\n", runtime.Version())
	fmt.Fprintf(&info, "os_arch: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(&info, "goroutines: %d\n", runtime.NumGoroutine())
	fmt.Fprintf(&info, "heap_alloc_kib: %d\n", mem.HeapAlloc/1024)
	rep.InfoText = info.String()

	return rep, nil
}
