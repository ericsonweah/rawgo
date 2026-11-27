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
	"strings"
	"time"
)

// ScreenViewPref holds per-screen list table or dashboard customization for an individual operator.
type ScreenViewPref struct {
	PerPage       int      `json:"per_page,omitempty"`
	HiddenColumns []string `json:"hidden_columns,omitempty"`
	HiddenWidgets []string `json:"hidden_widgets,omitempty"`
}

// ScreenPreference persists per-user Admin Shell preferences (Screen Options, list density, folded sidebar).
type ScreenPreference struct {
	UserID        string                    `json:"user_id"`
	TenantID      string                    `json:"tenant_id,omitempty"`
	SidebarFolded bool                      `json:"sidebar_folded,omitempty"`
	ListDensity   string                    `json:"list_density,omitempty"` // comfortable | compact
	Screens       map[string]ScreenViewPref `json:"screens,omitempty"`
	UpdatedAt     time.Time                 `json:"updated_at"`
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
			PerPage:       v.PerPage,
			HiddenColumns: slices.Clone(v.HiddenColumns),
			HiddenWidgets: slices.Clone(v.HiddenWidgets),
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
		Description: "Site title, tagline, administrator email, default new-user role, timezone, and date/time formatting.",
		Fields: []FieldSpec{
			{Name: "site_title", Label: "Site Title", Type: FieldText, Required: true, Default: brand},
			{Name: "tagline", Label: "Tagline", Type: FieldText, Default: "Powered by RawGo Zero-Dependency Full-Stack"},
			{Name: "admin_email", Label: "Administration Email Address", Type: FieldEmail, Default: "ops@example.org", HelpText: "Used for administrative notices and moderation alerts."},
			{Name: "default_role", Label: "New User Default Role", Type: FieldSelect, Default: "subscriber", Options: []FieldOption{
				{Value: "subscriber", Label: "Subscriber"},
				{Value: "contributor", Label: "Contributor"},
				{Value: "author", Label: "Author"},
				{Value: "editor", Label: "Editor"},
				{Value: "administrator", Label: "Administrator"},
			}},
			{Name: "timezone", Label: "Timezone", Type: FieldSelect, Default: "UTC", Options: []FieldOption{
				{Value: "UTC", Label: "UTC"},
				{Value: "America/New_York", Label: "America/New_York"},
				{Value: "America/Chicago", Label: "America/Chicago"},
				{Value: "America/Denver", Label: "America/Denver"},
				{Value: "America/Los_Angeles", Label: "America/Los_Angeles"},
				{Value: "Europe/London", Label: "Europe/London"},
				{Value: "Europe/Berlin", Label: "Europe/Berlin"},
				{Value: "Asia/Tokyo", Label: "Asia/Tokyo"},
			}},
			{Name: "date_format", Label: "Date Format", Type: FieldSelect, Default: "2006-01-02", Options: []FieldOption{
				{Value: "2006-01-02", Label: "YYYY-MM-DD (2026-11-16)"},
				{Value: "Jan 2, 2006", Label: "Nov 16, 2026"},
				{Value: "02/01/2006", Label: "DD/MM/YYYY (16/11/2026)"},
			}},
			{Name: "time_format", Label: "Time Format", Type: FieldSelect, Default: "15:04", Options: []FieldOption{
				{Value: "15:04", Label: "24-hour (17:05)"},
				{Value: "3:04 PM", Label: "12-hour (5:05 PM)"},
			}},
			{Name: "maintenance_mode", Label: "Maintenance Mode", Type: FieldBoolean, Default: false},
		},
	})

	if p.cfg.DisableCMS {
		return
	}

	_ = p.RegisterSettingsGroup(SettingsGroup{
		Slug:        "writing",
		Title:       "Writing",
		Description: "Default editorial category, initial draft workflow state, and editor autosave cadence.",
		Fields: []FieldSpec{
			{Name: "default_post_category", Label: "Default Post Category Slug", Type: FieldSlug, Default: "uncategorized"},
			{Name: "default_post_status", Label: "Default Compose Status", Type: FieldSelect, Default: "draft", Options: []FieldOption{
				{Value: "draft", Label: "Draft"},
				{Value: "in_review", Label: "Pending Review"},
			}},
			{Name: "autosave_interval_seconds", Label: "Autosave Interval (seconds)", Type: FieldNumber, Default: 30.0},
		},
	})

	_ = p.RegisterSettingsGroup(SettingsGroup{
		Slug:        "reading",
		Title:       "Reading",
		Description: "Front page display behavior, syndication feed item counts, and search engine indexing policy.",
		Fields: []FieldSpec{
			{Name: "show_on_front", Label: "Your Homepage Displays", Type: FieldSelect, Default: "posts", Options: []FieldOption{
				{Value: "posts", Label: "Your latest posts"},
				{Value: "page", Label: "A static page"},
			}},
			{Name: "page_on_front", Label: "Static Homepage Slug", Type: FieldText, Default: "", HelpText: "Slug of published Page when 'A static page' is selected."},
			{Name: "posts_per_page", Label: "Blog Pages Show at Most", Type: FieldNumber, Default: 10.0},
			{Name: "posts_per_rss", Label: "Syndication Feeds Show the Most Recent", Type: FieldNumber, Default: 20.0},
			{Name: "discourage_search_engines", Label: "Discourage Search Engines from Indexing This Site", Type: FieldBoolean, Default: false},
		},
	})

	_ = p.RegisterSettingsGroup(SettingsGroup{
		Slug:        "discussion",
		Title:       "Discussion",
		Description: "Reader comments, moderation requirements, link spam thresholds, and disallowed keyword filters.",
		Fields: []FieldSpec{
			{Name: "default_comment_status", Label: "Default Article Comment Status", Type: FieldSelect, Default: "open", Options: []FieldOption{
				{Value: "open", Label: "Allow people to submit comments on new posts"},
				{Value: "closed", Label: "Close comments on new posts by default"},
			}},
			{Name: "require_name_email", Label: "Comment author must fill out name and email", Type: FieldBoolean, Default: true},
			{Name: "comment_registration", Label: "Users must be registered and logged in to comment", Type: FieldBoolean, Default: false},
			{Name: "comment_moderation", Label: "Comment must be manually approved", Type: FieldBoolean, Default: false},
			{Name: "comment_previously_approved", Label: "Comment author must have a previously approved comment", Type: FieldBoolean, Default: false},
			{Name: "comment_max_links", Label: "Hold a comment in the queue if it contains this many or more links", Type: FieldNumber, Default: 2.0},
			{Name: "comment_rate_limit_per_min", Label: "Maximum public comments per IP per minute", Type: FieldNumber, Default: 20.0},
			{Name: "moderation_keys", Label: "Comment Moderation Keywords (one per line)", Type: FieldTextarea, Default: "", HelpText: "Matching comments are held in the Pending queue."},
			{Name: "disallowed_keys", Label: "Disallowed Comment Keys (one per line)", Type: FieldTextarea, Default: "", HelpText: "Matching comments are quarantined directly as Spam."},
		},
	})

	_ = p.RegisterSettingsGroup(SettingsGroup{
		Slug:        "media",
		Title:       "Media",
		Description: "Responsive derivative dimensions and accessibility checks for uploaded images.",
		Fields: []FieldSpec{
			{Name: "thumbnail_size_w", Label: "Thumbnail Width (px)", Type: FieldNumber, Default: 150.0},
			{Name: "thumbnail_size_h", Label: "Thumbnail Height (px)", Type: FieldNumber, Default: 150.0},
			{Name: "medium_size_w", Label: "Medium Max Width (px)", Type: FieldNumber, Default: 300.0},
			{Name: "large_size_w", Label: "Large Max Width (px)", Type: FieldNumber, Default: 1024.0},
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
	ContentType string `json:"content_type,omitempty"` // Empty exports all types
	Status      string `json:"status,omitempty"`
	AuthorID    string `json:"author_id,omitempty"`
}

// PortableSiteBundle is RawGo Admin's lossless, schema-versioned JSON export/import archive.
type PortableSiteBundle struct {
	FormatVersion string            `json:"format_version"`
	AdminVersion  string            `json:"admin_version"`
	SiteTitle     string            `json:"site_title"`
	SiteURL       string            `json:"site_url"`
	ExportedAt    time.Time         `json:"exported_at"`
	Terms         []Term            `json:"terms,omitempty"`
	Content       []ContentItem     `json:"content,omitempty"`
	Comments      []Comment         `json:"comments,omitempty"`
	Menus         []NavigationMenu  `json:"menus,omitempty"`
	Settings      map[string]Record `json:"settings,omitempty"`
}

// ImportOptions configures DryRun validation, conflict handling, and author fallback during JSON or WXR import.
type ImportOptions struct {
	DryRun            bool   `json:"dry_run,omitempty"`
	OverwriteExisting bool   `json:"overwrite_existing,omitempty"`
	DefaultAuthorID   string `json:"default_author_id,omitempty"`
}

// ImportReport summarizes validated or committed records from ImportPortableJSON or ImportWXR12XML.
type ImportReport struct {
	Format           string   `json:"format"` // json | wxr
	DryRun           bool     `json:"dry_run"`
	ContentImported  int      `json:"content_imported"`
	ContentSkipped   int      `json:"content_skipped"`
	TermsImported    int      `json:"terms_imported"`
	CommentsImported int      `json:"comments_imported"`
	MenusImported    int      `json:"menus_imported"`
	Warnings         []string `json:"warnings,omitempty"`
}

// ExportPortableJSON serializes tenant-scoped CMS content, taxonomies, comments, menus, and settings into a PortableSiteBundle.
func (p *Panel) ExportPortableJSON(ctx context.Context, pr *Principal, flt PortableExportFilter) ([]byte, error) {
	if err := p.checkCapability(ctx, pr, "tools.export", "tools", "export"); err != nil {
		return nil, err
	}
	tid := effectiveTenantID(pr, true)
	siteTitle, _ := p.resolveSiteIdentity(tid)

	var items []ContentItem
	includedIDs := make(map[string]bool)
	for _, it := range p.ListContent(tid, Slugify(flt.ContentType), strings.TrimSpace(flt.Status), "") {
		if it.Status == StatusTrash && flt.Status != string(StatusTrash) {
			continue
		}
		if flt.AuthorID != "" && it.AuthorID != flt.AuthorID {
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
			termSlugMap[tm.ID] = existingID
			continue
		}
		newID := tm.ID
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
		termSlugMap[tm.ID] = newID
		termSlugMap[tax+":"+slug] = newID
		stagedTerms = append(stagedTerms, tm)
		rep.TermsImported++
	}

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
			contentIDMap[it.ID] = existingID
			rep.ContentSkipped++
			continue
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

		newID := it.ID
		if existingID, dup := existingSlugs[cType+":"+slug]; dup && opts.OverwriteExisting {
			newID = existingID
		} else if newID == "" {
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
		contentIDMap[it.ID] = newID
		existingSlugs[cType+":"+slug] = newID
		stagedItems = append(stagedItems, it)
		rep.ContentImported++
	}

	var stagedComments []Comment
	for _, cmt := range bundle.Comments {
		targetCID := contentIDMap[cmt.ContentID]
		if targetCID == "" {
			targetCID = cmt.ContentID
		}
		if strings.TrimSpace(cmt.Body) == "" || targetCID == "" {
			continue
		}
		if cmt.ID == "" {
			cmt.ID = newRandomID("cmt")
		}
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

	rep.MenusImported = len(bundle.Menus)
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
			ChangeNote: "Imported via Portable JSON",
			CreatedAt:  it.UpdatedAt,
		})
	}
	if p.cms.Comments == nil {
		p.cms.Comments = make(map[string]Comment)
	}
	for _, cmt := range stagedComments {
		p.cms.Comments[cmt.ID] = cmt
	}
	for _, mn := range bundle.Menus {
		if validateMenuDepthAndURLs(mn.Items, 1, make(map[string]bool)) == nil {
			mn.TenantID = tid
			k := mn.Location
			if tid != "" {
				k = tid + ":" + mn.Location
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

	for _, tm := range terms {
		switch tm.Taxonomy {
		case "category":
			parentNicename := ""
			if tm.ParentID != "" {
				parentNicename = termByID[tm.ParentID].Slug
			}
			b.WriteString("  <wp:category>\n")
			fmt.Fprintf(&b, "    <wp:category_nicename>%s</wp:category_nicename>\n", xmlEscape(tm.Slug))
			fmt.Fprintf(&b, "    <wp:category_parent>%s</wp:category_parent>\n", xmlEscape(parentNicename))
			fmt.Fprintf(&b, "    <wp:cat_name>%s</wp:cat_name>\n", xmlEscape(tm.Name))
			if tm.Description != "" {
				fmt.Fprintf(&b, "    <wp:category_description>%s</wp:category_description>\n", xmlEscape(tm.Description))
			}
			b.WriteString("  </wp:category>\n")
		case "tag":
			b.WriteString("  <wp:tag>\n")
			fmt.Fprintf(&b, "    <wp:tag_slug>%s</wp:tag_slug>\n", xmlEscape(tm.Slug))
			fmt.Fprintf(&b, "    <wp:tag_name>%s</wp:tag_name>\n", xmlEscape(tm.Name))
			if tm.Description != "" {
				fmt.Fprintf(&b, "    <wp:tag_description>%s</wp:tag_description>\n", xmlEscape(tm.Description))
			}
			b.WriteString("  </wp:tag>\n")
		}
	}

	items := p.ListContent(tid, Slugify(flt.ContentType), strings.TrimSpace(flt.Status), "")
	p.cms.mu.RLock()
	commentsByCID := make(map[string][]Comment)
	for _, cmt := range p.cms.Comments {
		if (tid == "" || cmt.TenantID == "" || cmt.TenantID == tid) && cmt.Status != "spam" {
			commentsByCID[cmt.ContentID] = append(commentsByCID[cmt.ContentID], cmt)
		}
	}
	p.cms.mu.RUnlock()

	for _, it := range items {
		if it.Status == StatusTrash && flt.Status != string(StatusTrash) {
			continue
		}
		if flt.AuthorID != "" && it.AuthorID != flt.AuthorID {
			continue
		}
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

		b.WriteString("  <item>\n")
		fmt.Fprintf(&b, "    <title>%s</title>\n", xmlEscape(it.Title))
		fmt.Fprintf(&b, "    <link>%s</link>\n", xmlEscape(contentCanonicalURL(base, it)))
		fmt.Fprintf(&b, "    <pubDate>%s</pubDate>\n", postDate.Format(time.RFC1123Z))
		fmt.Fprintf(&b, "    <dc:creator>%s</dc:creator>\n", wrapXMLCDATA(it.AuthorID))
		fmt.Fprintf(&b, "    <content:encoded>%s</content:encoded>\n", wrapXMLCDATA(it.RenderedHTML))
		fmt.Fprintf(&b, "    <excerpt:encoded>%s</excerpt:encoded>\n", wrapXMLCDATA(it.Excerpt))
		fmt.Fprintf(&b, "    <wp:post_date_gmt>%s</wp:post_date_gmt>\n", postDate.Format("2006-01-02 15:04:05"))
		fmt.Fprintf(&b, "    <wp:comment_status>%s</wp:comment_status>\n", xmlEscape(cmtStatus))
		fmt.Fprintf(&b, "    <wp:post_name>%s</wp:post_name>\n", xmlEscape(it.Slug))
		fmt.Fprintf(&b, "    <wp:status>%s</wp:status>\n", xmlEscape(wpStatus))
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
		for _, cmt := range commentsByCID[it.ID] {
			wpAppr := "1"
			if cmt.Status == "pending" {
				wpAppr = "0"
			} else if cmt.Status == "trash" {
				wpAppr = "trash"
			}
			b.WriteString("    <wp:comment>\n")
			fmt.Fprintf(&b, "      <wp:comment_author>%s</wp:comment_author>\n", xmlEscape(cmt.AuthorName))
			fmt.Fprintf(&b, "      <wp:comment_author_email>%s</wp:comment_author_email>\n", xmlEscape(cmt.AuthorEmail))
			fmt.Fprintf(&b, "      <wp:comment_author_url>%s</wp:comment_author_url>\n", xmlEscape(cmt.AuthorURL))
			fmt.Fprintf(&b, "      <wp:comment_date_gmt>%s</wp:comment_date_gmt>\n", cmt.CreatedAt.UTC().Format("2006-01-02 15:04:05"))
			fmt.Fprintf(&b, "      <wp:comment_content>%s</wp:comment_content>\n", wrapXMLCDATA(cmt.Body))
			fmt.Fprintf(&b, "      <wp:comment_approved>%s</wp:comment_approved>\n", wpAppr)
			b.WriteString("    </wp:comment>\n")
		}
		b.WriteString("  </item>\n")
	}

	b.WriteString("</channel>\n</rss>\n")
	_ = p.recordAudit(ctx, pr, "tools.exported.wxr", "tools", "export.wxr.xml", fmt.Sprintf("Exported WordPress WXR 1.2 XML (%d items)", len(items)), nil)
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

type wxrChannel struct {
	Title      string        `xml:"title"`
	Categories []wxrCategory `xml:"http://wordpress.org/export/1.2/ category"`
	Tags       []wxrTag      `xml:"http://wordpress.org/export/1.2/ tag"`
	Items      []wxrItem     `xml:"item"`
}

type wxrCategory struct {
	Nicename    string `xml:"http://wordpress.org/export/1.2/ category_nicename"`
	Parent      string `xml:"http://wordpress.org/export/1.2/ category_parent"`
	Name        string `xml:"http://wordpress.org/export/1.2/ cat_name"`
	Description string `xml:"http://wordpress.org/export/1.2/ category_description"`
}

type wxrTag struct {
	Slug        string `xml:"http://wordpress.org/export/1.2/ tag_slug"`
	Name        string `xml:"http://wordpress.org/export/1.2/ tag_name"`
	Description string `xml:"http://wordpress.org/export/1.2/ tag_description"`
}

type wxrItemTerm struct {
	Domain   string `xml:"domain,attr"`
	Nicename string `xml:"nicename,attr"`
	Name     string `xml:",chardata"`
}

type wxrComment struct {
	Author      string `xml:"http://wordpress.org/export/1.2/ comment_author"`
	AuthorEmail string `xml:"http://wordpress.org/export/1.2/ comment_author_email"`
	AuthorURL   string `xml:"http://wordpress.org/export/1.2/ comment_author_url"`
	DateGMT     string `xml:"http://wordpress.org/export/1.2/ comment_date_gmt"`
	Content     string `xml:"http://wordpress.org/export/1.2/ comment_content"`
	Approved    string `xml:"http://wordpress.org/export/1.2/ comment_approved"`
}

type wxrItem struct {
	Title         string        `xml:"title"`
	Creator       string        `xml:"http://purl.org/dc/elements/1.1/ creator"`
	Encoded       string        `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
	Excerpt       string        `xml:"http://wordpress.org/export/1.2/excerpt/ encoded"`
	PostDateGMT   string        `xml:"http://wordpress.org/export/1.2/ post_date_gmt"`
	CommentStatus string        `xml:"http://wordpress.org/export/1.2/ comment_status"`
	PostName      string        `xml:"http://wordpress.org/export/1.2/ post_name"`
	Status        string        `xml:"http://wordpress.org/export/1.2/ status"`
	MenuOrder     int           `xml:"http://wordpress.org/export/1.2/ menu_order"`
	PostType      string        `xml:"http://wordpress.org/export/1.2/ post_type"`
	IsSticky      int           `xml:"http://wordpress.org/export/1.2/ is_sticky"`
	Terms         []wxrItemTerm `xml:"category"`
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
// sanitizing imported HTML into structured ContentBlocks and converting categories, tags, posts, pages, and comments.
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

	var bundle PortableSiteBundle
	for _, cat := range doc.Channel.Categories {
		slug := Slugify(cat.Nicename)
		if slug == "" {
			slug = Slugify(cat.Name)
		}
		if slug != "" {
			bundle.Terms = append(bundle.Terms, Term{
				ID:          "category:" + slug,
				Taxonomy:    "category",
				Name:        strings.TrimSpace(cat.Name),
				Slug:        slug,
				Description: strings.TrimSpace(cat.Description),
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
			})
		}
	}

	seenTerms := make(map[string]bool)
	for _, tm := range bundle.Terms {
		seenTerms[tm.ID] = true
	}

	for idx, item := range doc.Channel.Items {
		pType := Slugify(item.PostType)
		if pType == "" {
			pType = "post"
		}
		// Skip WordPress attachment/nav_menu_item pseudo-posts during content import
		if pType == "attachment" || pType == "nav-menu-item" || pType == "revision" {
			continue
		}
		st, vis := mapWPStatusToRawGo(item.Status)
		slug := Slugify(item.PostName)
		if slug == "" {
			slug = Slugify(item.Title)
		}
		cid := fmt.Sprintf("wxr_item_%d_%s", idx+1, slug)
		var itemTermIDs []string
		for _, itm := range item.Terms {
			dom := Slugify(itm.Domain)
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
			if !seenTerms[tKey] && (dom == "category" || dom == "tag") {
				seenTerms[tKey] = true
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

		bundle.Content = append(bundle.Content, ContentItem{
			ID:            cid,
			Type:          pType,
			Title:         strings.TrimSpace(item.Title),
			Slug:          slug,
			Excerpt:       strings.TrimSpace(item.Excerpt),
			Status:        st,
			Visibility:    vis,
			Sticky:        item.IsSticky == 1,
			CommentStatus: normalizeCommentStatus(item.CommentStatus),
			MenuOrder:     item.MenuOrder,
			AuthorID:      Slugify(item.Creator),
			Blocks:        parseHTMLIntoSafeBlocks(item.Encoded),
			TermIDs:       itemTermIDs,
			PublishAt:     pubAtPtr,
			PublishedAt:   pubedAtPtr,
			CreatedAt:     createdAt,
		})

		for _, wc := range item.Comments {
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
			bundle.Comments = append(bundle.Comments, Comment{
				ContentID:   cid,
				ContentType: pType,
				AuthorName:  strings.TrimSpace(wc.Author),
				AuthorEmail: strings.TrimSpace(wc.AuthorEmail),
				AuthorURL:   strings.TrimSpace(wc.AuthorURL),
				Body:        strings.TrimSpace(wc.Content),
				Status:      cStatus,
				CreatedAt:   cDate,
			})
		}
	}

	jsonBytes, err := json.Marshal(bundle)
	if err != nil {
		return ImportReport{}, err
	}
	rep, err := p.ImportPortableJSON(ctx, pr, jsonBytes, opts)
	rep.Format = "wxr"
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
