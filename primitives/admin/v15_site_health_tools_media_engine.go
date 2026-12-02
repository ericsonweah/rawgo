package admin

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V15: Native WordPress About Screen (about.php), Dashboard Welcome Panel,
// 1:1 Site Health (Status + Info Accordions), Permalinks Builder,
// Importers (RSS/Atom, CSV), Categories <-> Tags Converter & Pure-Go Image Editor
// ============================================================================

// SetWelcomePanelDismissed persists per-user dismissal or restoration of the Dashboard Welcome Panel (#welcome-panel).
func (p *Panel) SetWelcomePanelDismissed(ctx context.Context, pr *Principal, dismissed bool) (ScreenPreference, error) {
	if err := p.checkCapability(ctx, pr, "preferences.welcome_panel", "preferences", "read"); err != nil {
		return ScreenPreference{}, err
	}
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return ScreenPreference{}, ErrUnauthenticated
	}
	tid := effectiveTenantID(pr, true)
	key := userPrefStorageKey(tid, pr.ID)

	if p.cms == nil {
		return ScreenPreference{UserID: pr.ID, TenantID: tid, WelcomePanelDismissed: dismissed}, nil
	}
	p.cms.mu.Lock()
	if p.cms.UserPrefs == nil {
		p.cms.UserPrefs = make(map[string]ScreenPreference)
	}
	pref := p.cms.UserPrefs[key]
	pref.UserID = pr.ID
	pref.TenantID = tid
	pref.WelcomePanelDismissed = dismissed
	if pref.Screens == nil {
		pref.Screens = make(map[string]ScreenViewPref)
	}
	dash := pref.Screens["dashboard"]
	if dismissed {
		if !slices.Contains(dash.HiddenWidgets, "welcome_panel") {
			dash.HiddenWidgets = append(dash.HiddenWidgets, "welcome_panel")
		}
	} else {
		dash.HiddenWidgets = slices.DeleteFunc(dash.HiddenWidgets, func(w string) bool { return w == "welcome_panel" })
	}
	pref.Screens["dashboard"] = dash
	pref.UpdatedAt = time.Now().UTC()
	p.cms.UserPrefs[key] = pref
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return ScreenPreference{}, err
	}
	p.cms.mu.Unlock()
	return pref, nil
}

// SiteHealthInfoField represents a key-value diagnostic row inside Site Health -> Info.
type SiteHealthInfoField struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Debug string `json:"debug,omitempty"`
}

// SiteHealthInfoSection models one expandable diagnostic section in Site Health -> Info (site-health.php?tab=debug).
type SiteHealthInfoSection struct {
	Slug       string                `json:"slug"`
	Title      string                `json:"title"`
	CountLabel string                `json:"count_label,omitempty"`
	Fields     []SiteHealthInfoField `json:"fields"`
}

// ComputeSiteHealthScorePercent computes a deterministic 0..100 health score quantized to multiples of 5.
func ComputeSiteHealthScorePercent(rep SiteHealthReport) int {
	total := len(rep.Checks)
	if total == 0 {
		return 100
	}
	weighted := float64(rep.PassedCount)*1.0 + float64(rep.RecommendedCount)*0.55
	raw := int(math.Round((weighted / float64(total)) * 100.0))
	if rep.CriticalCount > 0 {
		raw -= rep.CriticalCount * 15
	}
	raw = max(5, min(100, raw))
	// Quantize to nearest 5 so strict-CSP CSS attribute rules match deterministically across all browsers.
	return ((raw + 2) / 5) * 5
}

// BuildSiteHealthInfoSections collects all 9 Native WordPress Site Health -> Info diagnostic sections.
func (p *Panel) BuildSiteHealthInfoSections(ctx context.Context, pr *Principal) ([]SiteHealthInfoSection, string) {
	tid := effectiveTenantID(pr, true)
	siteTitle, tagline := p.resolveSiteIdentity(tid)
	siteURL := p.cfg.SiteURL
	if siteURL == "" {
		siteURL = "/"
	}
	perm := p.GetPermalinkSettings(tid)
	activeTheme := p.ActiveThemeForTenant(tid)
	plugins, plgCounts := p.ListPlugins(tid, "all", "")
	mediaItems, _ := p.media.List(ctx, tid, "")
	var totalMediaBytes int64
	for _, m := range mediaItems {
		totalMediaBytes += m.SizeBytes
	}

	persistenceMode := "ephemeral-memory"
	if p.cms != nil && p.cms.backend != nil {
		persistenceMode = "sql-backend"
	} else if p.cms != nil && p.cms.path != "" {
		persistenceMode = "atomic-file (" + p.cms.path + ")"
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	var activePlgFields, inactivePlgFields, muPlgFields []SiteHealthInfoField
	for _, pl := range plugins {
		val := fmt.Sprintf("Version %s by %s", pl.Version, firstNonEmpty(pl.Author, "RawGo"))
		if pl.HasUpdate {
			val += fmt.Sprintf(" (Update %s available)", pl.AvailableVersion)
		}
		if pl.MustUse {
			muPlgFields = append(muPlgFields, SiteHealthInfoField{Label: pl.Name + " [must-use]", Value: val})
		} else if pl.DropIn {
			muPlgFields = append(muPlgFields, SiteHealthInfoField{Label: pl.Name + " [drop-in]", Value: val})
		} else if pl.Active {
			activePlgFields = append(activePlgFields, SiteHealthInfoField{Label: pl.Name, Value: val})
		} else {
			inactivePlgFields = append(inactivePlgFields, SiteHealthInfoField{Label: pl.Name, Value: val})
		}
	}
	if len(muPlgFields) == 0 {
		muPlgFields = []SiteHealthInfoField{{Label: "Status", Value: "No must-use or drop-in plugins registered"}}
	}
	if len(activePlgFields) == 0 {
		activePlgFields = []SiteHealthInfoField{{Label: "Status", Value: "No active standard plugins"}}
	}
	if len(inactivePlgFields) == 0 {
		inactivePlgFields = []SiteHealthInfoField{{Label: "Status", Value: "No inactive plugins"}}
	}

	var usersCount, contentCount, commentsCount, termsCount int
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, u := range p.cms.Users {
			if tid == "" || u.TenantID == "" || u.TenantID == tid {
				usersCount++
			}
		}
		for _, it := range p.cms.Content {
			if (tid == "" || it.TenantID == "" || it.TenantID == tid) && it.Status != StatusTrash {
				contentCount++
			}
		}
		for _, c := range p.cms.Comments {
			if tid == "" || c.TenantID == "" || c.TenantID == tid {
				commentsCount++
			}
		}
		for _, tm := range p.cms.Terms {
			if tid == "" || tm.TenantID == "" || tm.TenantID == tid {
				termsCount++
			}
		}
		p.cms.mu.RUnlock()
	}

	sections := []SiteHealthInfoSection{
		{
			Slug:  "wp-core",
			Title: "RawGo Core",
			Fields: []SiteHealthInfoField{
				{Label: "Version", Value: RawGoAdminCoreVersion},
				{Label: "Site Language", Value: p.DefaultLocaleCode()},
				{Label: "Available Locales", Value: strconv.Itoa(len(p.Locales()))},
				{Label: "Site Title", Value: siteTitle},
				{Label: "Tagline", Value: tagline},
				{Label: "Home URL", Value: siteURL},
				{Label: "Admin Prefix", Value: p.prefix},
				{Label: "Permalink Structure", Value: perm.EffectivePattern},
				{Label: "Third-Party Dependencies", Value: "0 (100% Go standard library + vanilla HTML/CSS/JS)"},
			},
		},
		{
			Slug:  "wp-paths-sizes",
			Title: "Directories and Sizes",
			Fields: []SiteHealthInfoField{
				{Label: "Data Directory", Value: firstNonEmpty(p.cfg.DataDir, "(in-memory ephemeral)")},
				{Label: "Uploads Count", Value: fmt.Sprintf("%d file(s)", len(mediaItems))},
				{Label: "Uploads Total Size", Value: fmt.Sprintf("%d bytes (%.2f KiB)", totalMediaBytes, float64(totalMediaBytes)/1024.0)},
				{Label: "Max Upload Size", Value: fmt.Sprintf("%d MiB", p.maxUpBytes/(1024*1024))},
				{Label: "Max Request Body Size", Value: fmt.Sprintf("%d MiB", p.maxReqBytes/(1024*1024))},
			},
		},
		{
			Slug:  "wp-active-theme",
			Title: "Active Theme",
			Fields: []SiteHealthInfoField{
				{Label: "Name", Value: fmt.Sprintf("%s (%s)", activeTheme.Title, activeTheme.ID)},
				{Label: "Version", Value: firstNonEmpty(activeTheme.Version, "1.0.0")},
				{Label: "Author", Value: firstNonEmpty(activeTheme.Author, "RawGo Design Team")},
				{Label: "Palette Tone", Value: firstNonEmpty(activeTheme.PaletteTone, "light")},
				{Label: "Installed Themes", Value: strconv.Itoa(len(p.ListInstalledThemes(tid)))},
			},
		},
		{
			Slug:       "wp-mu-plugins",
			Title:      "Must-Use & Drop-ins",
			CountLabel: strconv.Itoa(plgCounts.MustUse + plgCounts.DropIns),
			Fields:     muPlgFields,
		},
		{
			Slug:       "wp-plugins-active",
			Title:      "Active Plugins",
			CountLabel: strconv.Itoa(plgCounts.Active),
			Fields:     activePlgFields,
		},
		{
			Slug:       "wp-plugins-inactive",
			Title:      "Inactive Plugins",
			CountLabel: strconv.Itoa(plgCounts.Inactive),
			Fields:     inactivePlgFields,
		},
		{
			Slug:  "wp-media",
			Title: "Media Handling",
			Fields: []SiteHealthInfoField{
				{Label: "Image Processor", Value: "Go standard library (image/png, image/jpeg, image/gif, NRGBA bilinear)"},
				{Label: "Supported Transforms", Value: "Rotate 90° CW/CCW, Flip Horizontal/Vertical, Aspect/Box Crop, Proportional Scale, Version Restore"},
				{Label: "Max Image Canvas Guard", Value: "8192 x 8192 px"},
				{Label: "Allowed Media MIME Types", Value: fmt.Sprintf("%d MIME type(s)", len(p.cfg.AllowedMediaMIMEs))},
			},
		},
		{
			Slug:  "wp-server",
			Title: "Server & Go Runtime",
			Fields: []SiteHealthInfoField{
				{Label: "Go Toolchain", Value: runtime.Version()},
				{Label: "OS / Architecture", Value: runtime.GOOS + "/" + runtime.GOARCH},
				{Label: "Logical CPUs", Value: strconv.Itoa(runtime.NumCPU())},
				{Label: "Active Goroutines", Value: strconv.Itoa(runtime.NumGoroutine())},
				{Label: "Heap Allocated", Value: fmt.Sprintf("%d KiB", mem.HeapAlloc/1024)},
				{Label: "Strict CSP", Value: "default-src 'self'; script-src 'self'; style-src 'self'"},
				{Label: "CSRF Protection", Value: fmt.Sprintf("%v (HMAC-SHA256)", !p.cfg.DisableCSRF)},
				{Label: "Mandatory Audit Sink", Value: fmt.Sprintf("%v", !p.cfg.DisableMandatoryAudit)},
			},
		},
		{
			Slug:  "wp-database",
			Title: "Database & Persistence",
			Fields: []SiteHealthInfoField{
				{Label: "CMS Storage Mode", Value: persistenceMode},
				{Label: "Cluster Replicator", Value: fmt.Sprintf("%v", p.cms != nil && p.cms.replicator != nil)},
				{Label: "Content Entries (non-trash)", Value: strconv.Itoa(contentCount)},
				{Label: "Taxonomy Terms", Value: strconv.Itoa(termsCount)},
				{Label: "Comments", Value: strconv.Itoa(commentsCount)},
				{Label: "Managed Users", Value: strconv.Itoa(usersCount)},
				{Label: "Back-Office Resources", Value: strconv.Itoa(len(p.Resources()))},
			},
		},
	}

	var copyBuf strings.Builder
	copyBuf.WriteString("`### wp-site-health-info ###`\n\n")
	for _, sec := range sections {
		fmt.Fprintf(&copyBuf, "### %s ###\n\n", sec.Slug)
		for _, f := range sec.Fields {
			fmt.Fprintf(&copyBuf, "%s: %s\n", f.Label, f.Value)
		}
		copyBuf.WriteString("\n")
	}
	return sections, RedactSiteHealthDiagnosticText(strings.TrimSpace(copyBuf.String()))
}

// ============================================================================
// 2. Permalink Structure Builder (options-permalink.php)
// ============================================================================

// PermalinkSettingsView models WordPress's Settings -> Permalinks structure & optional taxonomy bases.
type PermalinkSettingsView struct {
	Mode             string `json:"mode"` // plain | day_and_name | month_and_name | numeric | post_name | custom
	CustomStructure  string `json:"custom_structure"`
	EffectivePattern string `json:"effective_pattern"`
	CategoryBase     string `json:"category_base"`
	TagBase          string `json:"tag_base"`
}

// AllowedPermalinkTags lists WordPress's canonical permalink structure tags.
func AllowedPermalinkTags() []string {
	return []string{
		"%year%",
		"%monthnum%",
		"%day%",
		"%hour%",
		"%minute%",
		"%second%",
		"%post_id%",
		"%postname%",
		"%category%",
		"%author%",
	}
}

func patternForPermalinkMode(mode, custom string) string {
	switch mode {
	case "plain":
		return "/?p=123"
	case "day_and_name":
		return "/%year%/%monthnum%/%day%/%postname%/"
	case "month_and_name":
		return "/%year%/%monthnum%/%postname%/"
	case "numeric":
		return "/archives/%post_id%"
	case "custom":
		c := strings.TrimSpace(custom)
		if c == "" {
			return "/%postname%/"
		}
		if !strings.HasPrefix(c, "/") {
			c = "/" + c
		}
		return c
	default:
		return "/%postname%/"
	}
}

// GetPermalinkSettings returns the active PermalinkSettingsView for tenantID.
func (p *Panel) GetPermalinkSettings(tenantID string) PermalinkSettingsView {
	tid := strings.TrimSpace(tenantID)
	out := PermalinkSettingsView{
		Mode:            "post_name",
		CustomStructure: "/%year%/%postname%/",
		CategoryBase:    "category",
		TagBase:         "tag",
	}
	if p != nil && p.cms != nil {
		key := settingsTenantGroupKey(tid, "permalinks")
		p.cms.mu.RLock()
		rec := p.cms.Settings[key]
		p.cms.mu.RUnlock()
		if rec != nil {
			if m := strings.TrimSpace(strOrEmpty(rec["permalink_structure"])); m != "" {
				out.Mode = m
			}
			if cs := strings.TrimSpace(strOrEmpty(rec["custom_structure"])); cs != "" {
				out.CustomStructure = cs
			}
			if cb := strings.TrimSpace(strOrEmpty(rec["category_base"])); cb != "" {
				out.CategoryBase = cb
			}
			if tb := strings.TrimSpace(strOrEmpty(rec["tag_base"])); tb != "" {
				out.TagBase = tb
			}
		}
	}
	out.EffectivePattern = patternForPermalinkMode(out.Mode, out.CustomStructure)
	return out
}

var safePermalinkCustomRe = regexp.MustCompile(`^[a-zA-Z0-9_%./-]+$`)

// SavePermalinkSettings validates and persists WordPress Permalink Structure & Optional Category/Tag Bases.
func (p *Panel) SavePermalinkSettings(ctx context.Context, pr *Principal, mode, customStructure, categoryBase, tagBase string) (PermalinkSettingsView, error) {
	if err := p.checkCapability(ctx, pr, "settings.permalinks", "settings", "manage_options"); err != nil {
		return PermalinkSettingsView{}, err
	}
	cleanMode := strings.ToLower(strings.TrimSpace(mode))
	validModes := []string{"plain", "day_and_name", "month_and_name", "numeric", "post_name", "custom"}
	if !slices.Contains(validModes, cleanMode) {
		cleanMode = "post_name"
	}
	cleanCustom := strings.TrimSpace(customStructure)
	if cleanMode == "custom" {
		if cleanCustom == "" {
			ve := &ValidationError{}
			ve.Add("custom_structure", "Custom permalink structure cannot be empty")
			return PermalinkSettingsView{}, ve
		}
		if !strings.HasPrefix(cleanCustom, "/") {
			cleanCustom = "/" + cleanCustom
		}
		if strings.Contains(cleanCustom, "..") || !safePermalinkCustomRe.MatchString(cleanCustom) {
			ve := &ValidationError{}
			ve.Add("custom_structure", "Custom structure may only contain URL path segments and %tag% placeholders")
			return PermalinkSettingsView{}, ve
		}
	} else if cleanCustom == "" {
		cleanCustom = patternForPermalinkMode(cleanMode, "")
	}

	catBase := Slugify(categoryBase)
	if catBase == "" {
		catBase = "category"
	}
	tBase := Slugify(tagBase)
	if tBase == "" {
		tBase = "tag"
	}

	tid := effectiveTenantID(pr, true)
	if p.cms != nil {
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		key := settingsTenantGroupKey(tid, "permalinks")
		rec := cloneRecord(p.cms.Settings[key])
		if rec == nil {
			rec = make(Record)
		}
		rec["permalink_structure"] = cleanMode
		rec["custom_structure"] = cleanCustom
		rec["category_base"] = catBase
		rec["tag_base"] = tBase
		p.cms.Settings[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return PermalinkSettingsView{}, err
		}
		p.cms.mu.Unlock()
	}
	p.v10InvalidateTags(ctx, []string{"site", "archive:home"})
	_ = p.recordAudit(ctx, pr, "settings.permalinks_saved", "settings", "permalinks",
		fmt.Sprintf("Saved permalink structure %q (%s)", cleanMode, patternForPermalinkMode(cleanMode, cleanCustom)), nil)
	return p.GetPermalinkSettings(tid), nil
}

// ============================================================================
// 3. Categories <-> Tags Converter & RSS/Atom + CSV Importers (tools.php / import.php)
// ============================================================================

// ConvertTaxonomyTerms converts selected Category terms into Tags or Tag terms into Categories,
// preserving term IDs and all ContentItem.TermIDs associations.
func (p *Panel) ConvertTaxonomyTerms(ctx context.Context, pr *Principal, termIDs []string, targetTaxonomy string) (int, error) {
	if err := p.checkCapability(ctx, pr, "taxonomy.convert", "taxonomies", "manage_categories"); err != nil {
		return 0, err
	}
	target := Slugify(targetTaxonomy)
	if target != "category" && target != "tag" {
		return 0, errors.New("admin: target taxonomy must be \"category\" or \"tag\"")
	}
	if len(termIDs) == 0 || p.cms == nil {
		return 0, nil
	}
	tid := effectiveTenantID(pr, true)
	want := make(map[string]bool, len(termIDs))
	for _, id := range termIDs {
		if s := strings.TrimSpace(id); s != "" {
			want[s] = true
		}
	}

	p.cms.mu.Lock()
	converted := 0
	for id, tm := range p.cms.Terms {
		if !want[id] {
			continue
		}
		if tid != "" && tm.TenantID != "" && tm.TenantID != tid {
			continue
		}
		if tm.Taxonomy == target {
			continue
		}
		tm.Taxonomy = target
		if target == "tag" {
			tm.ParentID = ""
		}
		p.cms.Terms[id] = tm
		converted++
	}
	if converted > 0 {
		for _, id := range termIDs {
			if tm, ok := p.cms.Terms[id]; ok {
				if target == "tag" {
					// Detach children whose parent just became a non-hierarchical tag
					for cid, child := range p.cms.Terms {
						if child.ParentID == tm.ID {
							child.ParentID = ""
							p.cms.Terms[cid] = child
						}
					}
				}
			}
		}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return 0, err
		}
	}
	p.cms.mu.Unlock()

	if converted > 0 {
		p.v10InvalidateTags(ctx, []string{"site", "archive:post"})
		_ = p.recordAudit(ctx, pr, "taxonomy.converted", "taxonomies", target,
			fmt.Sprintf("Converted %d term(s) to %s", converted, target), nil)
	}
	return converted, nil
}

type rssFeedEnvelope struct {
	XMLName xml.Name `xml:"rss"`
	Channel struct {
		Items []struct {
			Title       string   `xml:"title"`
			Link        string   `xml:"link"`
			Description string   `xml:"description"`
			Encoded     string   `xml:"encoded"`
			PubDate     string   `xml:"pubDate"`
			Categories  []string `xml:"category"`
		} `xml:"item"`
	} `xml:"channel"`
}

type atomFeedEnvelope struct {
	XMLName xml.Name `xml:"feed"`
	Entries []struct {
		Title     string `xml:"title"`
		Summary   string `xml:"summary"`
		Content   string `xml:"content"`
		Published string `xml:"published"`
		Updated   string `xml:"updated"`
	} `xml:"entry"`
}

var stripSimpleHTMLTagsRe = regexp.MustCompile(`<[^>]+>`)

func htmlFragmentToParagraphBlocks(raw string) []ContentBlock {
	cleaned := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if cleaned == "" {
		return []ContentBlock{{Type: "paragraph", Text: ""}}
	}
	var blocks []ContentBlock
	for _, chunk := range strings.Split(cleaned, "\n\n") {
		txt := strings.TrimSpace(stripSimpleHTMLTagsRe.ReplaceAllString(chunk, ""))
		if txt != "" {
			blocks = append(blocks, ContentBlock{Type: "paragraph", Text: txt})
		}
	}
	if len(blocks) == 0 {
		txt := strings.TrimSpace(stripSimpleHTMLTagsRe.ReplaceAllString(cleaned, ""))
		blocks = append(blocks, ContentBlock{Type: "paragraph", Text: txt})
	}
	return blocks
}

// ImportRSSOrAtomFeed imports posts and categories from a standard RSS 2.0 or Atom 1.0 XML feed.
func (p *Panel) ImportRSSOrAtomFeed(ctx context.Context, pr *Principal, rawXML []byte, opts ImportOptions) (ImportReport, error) {
	if err := p.checkCapability(ctx, pr, "tools.import", "tools", "import"); err != nil {
		return ImportReport{}, err
	}
	tid := effectiveTenantID(pr, true)
	rep := ImportReport{Format: "rss_atom", DryRun: opts.DryRun}

	type parsedFeedEntry struct {
		title string
		body  string
		cats  []string
	}
	var entries []parsedFeedEntry

	var rss rssFeedEnvelope
	if err := xml.Unmarshal(rawXML, &rss); err == nil && len(rss.Channel.Items) > 0 {
		rep.Format = "rss2"
		for _, it := range rss.Channel.Items {
			body := it.Encoded
			if strings.TrimSpace(body) == "" {
				body = it.Description
			}
			entries = append(entries, parsedFeedEntry{title: strings.TrimSpace(it.Title), body: body, cats: it.Categories})
		}
	} else {
		var atom atomFeedEnvelope
		if err2 := xml.Unmarshal(rawXML, &atom); err2 != nil {
			return ImportReport{}, errors.New("admin: invalid RSS 2.0 or Atom 1.0 XML feed")
		}
		rep.Format = "atom1"
		for _, en := range atom.Entries {
			body := en.Content
			if strings.TrimSpace(body) == "" {
				body = en.Summary
			}
			entries = append(entries, parsedFeedEntry{title: strings.TrimSpace(en.Title), body: body})
		}
	}

	existingSlugs := make(map[string]string)
	for _, ex := range p.ListContent(tid, "post", "", "") {
		existingSlugs[ex.Slug] = ex.ID
	}
	catByName := make(map[string]string)
	for _, tm := range p.listTerms(tid, "category") {
		catByName[strings.ToLower(tm.Name)] = tm.ID
	}

	for i, en := range entries {
		title := en.title
		if title == "" {
			title = fmt.Sprintf("Imported Feed Entry %d", i+1)
		}
		slug := Slugify(title)
		if existingID, dup := existingSlugs[slug]; dup && !opts.OverwriteExisting {
			_ = existingID
			rep.ContentSkipped++
			continue
		}
		var termIDs []string
		for _, catName := range en.cats {
			cn := strings.TrimSpace(catName)
			if cn == "" {
				continue
			}
			if tidExisting, ok := catByName[strings.ToLower(cn)]; ok {
				termIDs = append(termIDs, tidExisting)
			} else if !opts.DryRun {
				if createdTm, tErr := p.CreateTerm(ctx, pr, "category", cn, "", "", ""); tErr == nil {
					catByName[strings.ToLower(cn)] = createdTm.ID
					termIDs = append(termIDs, createdTm.ID)
					rep.TermsImported++
				}
			} else {
				rep.TermsImported++
			}
		}
		if opts.DryRun {
			rep.ContentImported++
			continue
		}
		targetID := existingSlugs[slug]
		saved, sErr := p.SaveContent(ctx, pr, "post", targetID, ContentInput{
			Title:   title,
			Slug:    slug,
			Blocks:  htmlFragmentToParagraphBlocks(en.body),
			TermIDs: termIDs,
		})
		if sErr == nil {
			_, _ = p.TransitionContent(ctx, pr, "post", saved.ID, StatusPublished, nil)
			existingSlugs[saved.Slug] = saved.ID
			rep.ContentImported++
		} else {
			rep.ContentSkipped++
		}
	}
	_ = p.recordAudit(ctx, pr, "tools.imported_feed", "tools", rep.Format,
		fmt.Sprintf("Imported %d post(s) from %s feed (dry_run=%v)", rep.ContentImported, rep.Format, opts.DryRun), nil)
	return rep, nil
}

// ImportCSVContent imports posts, pages, or custom post types from a UTF-8 CSV file.
// Recognized header columns: title, slug, status, excerpt, body/content; extra columns map into Fields.
func (p *Panel) ImportCSVContent(ctx context.Context, pr *Principal, rawCSV []byte, contentType string, opts ImportOptions) (ImportReport, error) {
	if err := p.checkCapability(ctx, pr, "tools.import", "tools", "import"); err != nil {
		return ImportReport{}, err
	}
	cType := Slugify(contentType)
	if cType == "" {
		cType = "post"
	}
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(rawCSV, []byte("\xef\xbb\xbf"))))
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil || len(rows) < 2 {
		return ImportReport{}, errors.New("admin: CSV import requires a header row and at least one data row")
	}
	headers := make([]string, len(rows[0]))
	for i, h := range rows[0] {
		headers[i] = strings.ToLower(strings.TrimSpace(h))
	}
	tid := effectiveTenantID(pr, true)
	existingSlugs := make(map[string]string)
	for _, ex := range p.ListContent(tid, cType, "", "") {
		existingSlugs[ex.Slug] = ex.ID
	}

	rep := ImportReport{Format: "csv", DryRun: opts.DryRun}
	for rIdx, row := range rows[1:] {
		col := func(names ...string) string {
			for _, want := range names {
				for idx, h := range headers {
					if h == want && idx < len(row) {
						return strings.TrimSpace(row[idx])
					}
				}
			}
			return ""
		}
		title := col("title", "name", "post_title")
		if title == "" {
			title = fmt.Sprintf("Imported Row %d", rIdx+1)
		}
		slug := Slugify(firstNonEmpty(col("slug", "post_name"), title))
		if _, dup := existingSlugs[slug]; dup && !opts.OverwriteExisting {
			rep.ContentSkipped++
			continue
		}
		bodyText := col("body", "content", "post_content")
		excerpt := col("excerpt", "post_excerpt")
		statusRaw := strings.ToLower(col("status", "post_status"))

		extraFields := make(map[string]any)
		for idx, h := range headers {
			if idx >= len(row) || h == "" {
				continue
			}
			switch h {
			case "title", "name", "post_title", "slug", "post_name", "status", "post_status", "excerpt", "post_excerpt", "body", "content", "post_content":
			default:
				if v := strings.TrimSpace(row[idx]); v != "" {
					extraFields[h] = v
				}
			}
		}

		if opts.DryRun {
			rep.ContentImported++
			continue
		}
		saved, sErr := p.SaveContent(ctx, pr, cType, existingSlugs[slug], ContentInput{
			Title:   title,
			Slug:    slug,
			Excerpt: excerpt,
			Blocks:  htmlFragmentToParagraphBlocks(bodyText),
			Fields:  extraFields,
		})
		if sErr != nil {
			rep.ContentSkipped++
			continue
		}
		if statusRaw == "publish" || statusRaw == "published" {
			_, _ = p.TransitionContent(ctx, pr, cType, saved.ID, StatusPublished, nil)
		}
		existingSlugs[saved.Slug] = saved.ID
		rep.ContentImported++
	}
	_ = p.recordAudit(ctx, pr, "tools.imported_csv", "tools", cType,
		fmt.Sprintf("Imported %d %s item(s) from CSV (dry_run=%v)", rep.ContentImported, cType, opts.DryRun), nil)
	return rep, nil
}

// ============================================================================
// 4. Native Pure-Go WordPress Media Image Editor (Rotate, Flip, Crop, Scale, Restore)
// ============================================================================

const maxEditableImageDim = 8192

// ImageEditInput describes a non-destructive versioned image edit operation in the Media Library.
type ImageEditInput struct {
	Action       string `json:"action"`                  // rotate_cw | rotate_ccw | flip_h | flip_v | crop | scale
	AspectPreset string `json:"aspect_preset,omitempty"` // "" | "1:1" | "16:9" | "4:3" | "3:2"
	CropX        int    `json:"crop_x,omitempty"`
	CropY        int    `json:"crop_y,omitempty"`
	CropW        int    `json:"crop_w,omitempty"`
	CropH        int    `json:"crop_h,omitempty"`
	TargetWidth  int    `json:"target_width,omitempty"`
	TargetHeight int    `json:"target_height,omitempty"`
}

func toNRGBA(src image.Image) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.Set(x, y, color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)))
		}
	}
	return dst
}

func rotateNRGBA90CW(src *image.NRGBA) *image.NRGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, h, w))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.SetNRGBA(h-1-y, x, src.NRGBAAt(x, y))
		}
	}
	return dst
}

func rotateNRGBA90CCW(src *image.NRGBA) *image.NRGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, h, w))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.SetNRGBA(y, w-1-x, src.NRGBAAt(x, y))
		}
	}
	return dst
}

func flipNRGBAHorizontal(src *image.NRGBA) *image.NRGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.SetNRGBA(w-1-x, y, src.NRGBAAt(x, y))
		}
	}
	return dst
}

func flipNRGBAVertical(src *image.NRGBA) *image.NRGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.SetNRGBA(x, h-1-y, src.NRGBAAt(x, y))
		}
	}
	return dst
}

func cropNRGBA(src *image.NRGBA, x0, y0, cw, ch int) *image.NRGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	x0 = max(0, min(w-1, x0))
	y0 = max(0, min(h-1, y0))
	cw = max(1, min(w-x0, cw))
	ch = max(1, min(h-y0, ch))
	dst := image.NewNRGBA(image.Rect(0, 0, cw, ch))
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			dst.SetNRGBA(x, y, src.NRGBAAt(x0+x, y0+y))
		}
	}
	return dst
}

func centerAspectCropBox(w, h, num, den int) (int, int, int, int) {
	if w <= 0 || h <= 0 || num <= 0 || den <= 0 {
		return 0, 0, w, h
	}
	targetRatio := float64(num) / float64(den)
	curRatio := float64(w) / float64(h)
	cw, ch := w, h
	if curRatio > targetRatio {
		cw = max(1, int(math.Round(float64(h)*targetRatio)))
	} else {
		ch = max(1, int(math.Round(float64(w)/targetRatio)))
	}
	return (w - cw) / 2, (h - ch) / 2, cw, ch
}

func scaleNRGBABilinear(src *image.NRGBA, dstW, dstH int) *image.NRGBA {
	srcW, srcH := src.Bounds().Dx(), src.Bounds().Dy()
	dstW = max(1, min(maxEditableImageDim, dstW))
	dstH = max(1, min(maxEditableImageDim, dstH))
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	if srcW == 1 && srcH == 1 {
		px := src.NRGBAAt(0, 0)
		for y := 0; y < dstH; y++ {
			for x := 0; x < dstW; x++ {
				dst.SetNRGBA(x, y, px)
			}
		}
		return dst
	}
	for y := 0; y < dstH; y++ {
		gy := (float64(y)+0.5)*float64(srcH)/float64(dstH) - 0.5
		if gy < 0 {
			gy = 0
		}
		y0 := int(math.Floor(gy))
		y1 := min(srcH-1, y0+1)
		wy := gy - float64(y0)
		y0 = min(srcH-1, y0)

		for x := 0; x < dstW; x++ {
			gx := (float64(x)+0.5)*float64(srcW)/float64(dstW) - 0.5
			if gx < 0 {
				gx = 0
			}
			x0 := int(math.Floor(gx))
			x1 := min(srcW-1, x0+1)
			wx := gx - float64(x0)
			x0 = min(srcW-1, x0)

			c00 := src.NRGBAAt(x0, y0)
			c10 := src.NRGBAAt(x1, y0)
			c01 := src.NRGBAAt(x0, y1)
			c11 := src.NRGBAAt(x1, y1)

			bilerp := func(a, b, c, d uint8) uint8 {
				top := float64(a)*(1-wx) + float64(b)*wx
				bot := float64(c)*(1-wx) + float64(d)*wx
				val := math.Round(top*(1-wy) + bot*wy)
				return uint8(max(0, min(255, int(val))))
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: bilerp(c00.R, c10.R, c01.R, c11.R),
				G: bilerp(c00.G, c10.G, c01.G, c11.G),
				B: bilerp(c00.B, c10.B, c01.B, c11.B),
				A: bilerp(c00.A, c10.A, c01.A, c11.A),
			})
		}
	}
	return dst
}

// EditMediaImage performs a pure-Go raster transformation (rotate, flip, crop, or scale) on a PNG, JPEG, or GIF
// MediaItem and commits the result as a new immutable version via ReplaceMediaFile.
func (p *Panel) EditMediaImage(ctx context.Context, pr *Principal, mediaID string, in ImageEditInput) (MediaItem, error) {
	if err := p.checkCapability(ctx, pr, "media.edit_image", "media", "upload_files"); err != nil {
		return MediaItem{}, err
	}
	tid := effectiveTenantID(pr, true)
	base, raw, err := p.ReadMediaBytes(ctx, tid, mediaID)
	if err != nil {
		return MediaItem{}, err
	}
	if int64(len(raw)) > p.maxUpBytes {
		return MediaItem{}, ErrPayloadTooLarge
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return MediaItem{}, fmt.Errorf("admin: media item is not a supported raster image (PNG, JPEG, or GIF): %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxEditableImageDim || cfg.Height > maxEditableImageDim {
		return MediaItem{}, fmt.Errorf("admin: image dimensions %dx%d exceed editor safety bounds", cfg.Width, cfg.Height)
	}
	decoded, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return MediaItem{}, err
	}
	canvas := toNRGBA(decoded)
	srcW, srcH := canvas.Bounds().Dx(), canvas.Bounds().Dy()

	var dst *image.NRGBA
	var note string
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "rotate_cw":
		dst = rotateNRGBA90CW(canvas)
		note = "Rotated 90° clockwise"
	case "rotate_ccw":
		dst = rotateNRGBA90CCW(canvas)
		note = "Rotated 90° counter-clockwise"
	case "flip_h":
		dst = flipNRGBAHorizontal(canvas)
		note = "Flipped horizontally"
	case "flip_v":
		dst = flipNRGBAVertical(canvas)
		note = "Flipped vertically"
	case "crop":
		x, y, cw, ch := in.CropX, in.CropY, in.CropW, in.CropH
		switch strings.TrimSpace(in.AspectPreset) {
		case "1:1":
			x, y, cw, ch = centerAspectCropBox(srcW, srcH, 1, 1)
			note = "Cropped to 1:1 square"
		case "16:9":
			x, y, cw, ch = centerAspectCropBox(srcW, srcH, 16, 9)
			note = "Cropped to 16:9 widescreen"
		case "4:3":
			x, y, cw, ch = centerAspectCropBox(srcW, srcH, 4, 3)
			note = "Cropped to 4:3"
		case "3:2":
			x, y, cw, ch = centerAspectCropBox(srcW, srcH, 3, 2)
			note = "Cropped to 3:2"
		default:
			if cw <= 0 || ch <= 0 {
				return MediaItem{}, errors.New("admin: crop width and height must be positive")
			}
			note = fmt.Sprintf("Cropped to %dx%d", cw, ch)
		}
		dst = cropNRGBA(canvas, x, y, cw, ch)
	case "scale":
		tw, th := in.TargetWidth, in.TargetHeight
		if tw <= 0 && th <= 0 {
			return MediaItem{}, errors.New("admin: target width or height is required for scaling")
		}
		if tw > 0 && th <= 0 {
			th = max(1, int(math.Round(float64(srcH)*float64(tw)/float64(srcW))))
		} else if th > 0 && tw <= 0 {
			tw = max(1, int(math.Round(float64(srcW)*float64(th)/float64(srcH))))
		}
		dst = scaleNRGBABilinear(canvas, tw, th)
		note = fmt.Sprintf("Scaled image from %dx%d to %dx%d", srcW, srcH, dst.Bounds().Dx(), dst.Bounds().Dy())
	default:
		return MediaItem{}, fmt.Errorf("admin: unsupported image edit action %q", in.Action)
	}

	var out bytes.Buffer
	switch strings.ToLower(format) {
	case "jpeg", "jpg":
		err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 92})
	case "gif":
		err = gif.Encode(&out, dst, &gif.Options{NumColors: 256})
	default:
		err = png.Encode(&out, dst)
	}
	if err != nil {
		return MediaItem{}, err
	}
	return p.ReplaceMediaFile(ctx, pr, mediaID, base.Filename, out.Bytes(), note)
}

// RestoreOriginalMediaImage restores a MediaItem back to Version 1 (its original upload before edits).
func (p *Panel) RestoreOriginalMediaImage(ctx context.Context, pr *Principal, mediaID string) (MediaItem, error) {
	return p.RestoreMediaVersion(ctx, pr, mediaID, 1, "Restored original image")
}

// serveV15API exposes JSON REST endpoints for Site Health Info, Permalinks, Taxonomy Conversion, and Image Editing.
func (p *Panel) serveV15API(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	if len(segs) == 0 {
		return false
	}
	ctx := r.Context()

	// GET /admin/api/site-health/info
	if len(segs) == 2 && segs[0] == "site-health" && segs[1] == "info" && r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "tools.site_health", "tools", "view_site_health"); err != nil {
			writeDomainError(w, err)
			return true
		}
		sections, copyText := p.BuildSiteHealthInfoSections(ctx, pr)
		writeJSON(w, http.StatusOK, map[string]any{"sections": sections, "copy_text": copyText})
		return true
	}

	// POST /admin/api/media/{id}/edit-image or restore-original
	if len(segs) == 3 && segs[0] == "media" && r.Method == http.MethodPost && !p.cfg.DisableCMS {
		mediaID := segs[1]
		if segs[2] == "edit-image" {
			var in ImageEditInput
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			in.Action = strOrEmpty(body["action"])
			in.AspectPreset = strOrEmpty(body["aspect_preset"])
			in.CropX = int(int64FromAny(body["crop_x"]))
			in.CropY = int(int64FromAny(body["crop_y"]))
			in.CropW = int(int64FromAny(body["crop_w"]))
			in.CropH = int(int64FromAny(body["crop_h"]))
			in.TargetWidth = int(int64FromAny(body["target_width"]))
			in.TargetHeight = int(int64FromAny(body["target_height"]))
			updated, err := p.EditMediaImage(ctx, pr, mediaID, in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"item": updated})
			return true
		}
		if segs[2] == "restore-original" {
			restored, err := p.RestoreOriginalMediaImage(ctx, pr, mediaID)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"item": restored})
			return true
		}
	}

	return false
}
