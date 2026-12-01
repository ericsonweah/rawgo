package admin

import (
	"context"
	"fmt"
	"net/mail"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Settings -> General & Media Domain Engine (options-general.php, options-media.php)
// ============================================================================

// GeneralSettings represents the typed WordPress General Settings (`options-general.php`) state.
type GeneralSettings struct {
	SiteTitle        string `json:"site_title"`
	Tagline          string `json:"tagline"`
	SiteIconMediaID  string `json:"site_icon_media_id,omitempty"`
	SiteURL          string `json:"site_url,omitempty"`
	HomeURL          string `json:"home_url,omitempty"`
	AdminEmail       string `json:"admin_email"`
	UsersCanRegister bool   `json:"users_can_register"`
	DefaultRole      string `json:"default_role"`
	SiteLanguage     string `json:"site_language"`
	Timezone         string `json:"timezone"`
	DateFormat       string `json:"date_format"`
	TimeFormat       string `json:"time_format"`
	StartOfWeek      int    `json:"start_of_week"` // 0 = Sunday .. 6 = Saturday
	MaintenanceMode  bool   `json:"maintenance_mode"`
}

// GeneralDateTimePreview holds pre-formatted UTC/local timestamps and Date/Time format examples.
type GeneralDateTimePreview struct {
	UTCISO       string `json:"utc_iso"`
	UTCDisplay   string `json:"utc_display"`
	LocalISO     string `json:"local_iso"`
	LocalDisplay string `json:"local_display"`
	DatePreview  string `json:"date_preview"`
	TimePreview  string `json:"time_preview"`
	TZSummary    string `json:"tz_summary"`
}

// MediaLibrarySettings represents the typed WordPress Media Settings (`options-media.php`) state.
type MediaLibrarySettings struct {
	ThumbnailWidth            int  `json:"thumbnail_size_w"`
	ThumbnailHeight           int  `json:"thumbnail_size_h"`
	ThumbnailCrop             bool `json:"thumbnail_crop"`
	MediumMaxWidth            int  `json:"medium_size_w"`
	MediumMaxHeight           int  `json:"medium_size_h"`
	LargeMaxWidth             int  `json:"large_size_w"`
	LargeMaxHeight            int  `json:"large_size_h"`
	UploadsUseYearMonthFolder bool `json:"uploads_use_yearmonth_folders"`
	RequireAltTextWarning     bool `json:"require_alt_text_warning"`
}

var supportedSiteLanguages = [][2]string{
	{"en_US", "English (United States)"},
	{"en_GB", "English (UK)"},
	{"es_ES", "Español"},
	{"fr_FR", "Français"},
	{"de_DE", "Deutsch"},
	{"pt_BR", "Português do Brasil"},
	{"ja", "日本語"},
	{"zh_CN", "简体中文"},
}

var fallbackTimezoneOffsets = map[string]int{
	"UTC":                 0,
	"America/New_York":    -5 * 3600,
	"America/Chicago":     -6 * 3600,
	"America/Denver":      -7 * 3600,
	"America/Los_Angeles": -8 * 3600,
	"America/Toronto":     -5 * 3600,
	"America/Sao_Paulo":   -3 * 3600,
	"Europe/London":       0,
	"Europe/Berlin":       1 * 3600,
	"Europe/Paris":        1 * 3600,
	"Asia/Dubai":          4 * 3600,
	"Asia/Singapore":      8 * 3600,
	"Asia/Tokyo":          9 * 3600,
	"Australia/Sydney":    10 * 3600,
	"Pacific/Auckland":    12 * 3600,
}

// ResolveAdminLocation resolves an IANA timezone identifier or UTC+/-N string into a *time.Location.
func ResolveAdminLocation(tz string) (*time.Location, error) {
	clean := strings.TrimSpace(tz)
	if clean == "" || strings.EqualFold(clean, "UTC") {
		return time.UTC, nil
	}
	if strings.HasPrefix(strings.ToUpper(clean), "UTC+") || strings.HasPrefix(strings.ToUpper(clean), "UTC-") {
		offStr := clean[3:]
		sign := 1
		if strings.HasPrefix(offStr, "-") {
			sign = -1
			offStr = offStr[1:]
		} else if strings.HasPrefix(offStr, "+") {
			offStr = offStr[1:]
		}
		parts := strings.SplitN(offStr, ":", 2)
		hrs, err := strconv.Atoi(parts[0])
		if err != nil || hrs < 0 || hrs > 14 {
			return nil, fmt.Errorf("invalid UTC offset %q", tz)
		}
		mins := 0
		if len(parts) == 2 {
			m, mErr := strconv.Atoi(parts[1])
			if mErr != nil || (m != 0 && m != 15 && m != 30 && m != 45) {
				return nil, fmt.Errorf("invalid UTC minute offset %q", tz)
			}
			mins = m
		}
		totalSec := sign * (hrs*3600 + mins*60)
		return time.FixedZone(clean, totalSec), nil
	}
	if loc, err := time.LoadLocation(clean); err == nil {
		return loc, nil
	}
	if off, ok := fallbackTimezoneOffsets[clean]; ok {
		return time.FixedZone(clean, off), nil
	}
	return nil, fmt.Errorf("unknown timezone %q", tz)
}

// TranslateWPDateTimeFormat converts common WordPress/PHP date/time format tokens (e.g. "F j, Y", "Y-m-d", "g:i a")
// into Go time.Format layouts while leaving native Go time layouts ("2006-01-02", "January 2, 2006", "15:04") intact.
func TranslateWPDateTimeFormat(fmtStr string) string {
	s := strings.TrimSpace(fmtStr)
	if s == "" {
		return "2006-01-02"
	}
	// If it already contains Go reference tokens, use it directly as a Go layout.
	for _, goTok := range []string{"2006", "06", "January", "Jan", "15", "04", "05", "PM", "pm", "MST"} {
		if strings.Contains(s, goTok) {
			return s
		}
	}
	var b strings.Builder
	escaped := false
	for _, r := range s {
		if escaped {
			b.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		switch r {
		case 'Y':
			b.WriteString("2006")
		case 'y':
			b.WriteString("06")
		case 'F':
			b.WriteString("January")
		case 'M':
			b.WriteString("Jan")
		case 'm':
			b.WriteString("01")
		case 'n':
			b.WriteString("1")
		case 'd':
			b.WriteString("02")
		case 'j':
			b.WriteString("2")
		case 'D':
			b.WriteString("Mon")
		case 'l':
			b.WriteString("Monday")
		case 'H':
			b.WriteString("15")
		case 'G':
			b.WriteString("15")
		case 'h':
			b.WriteString("03")
		case 'g':
			b.WriteString("3")
		case 'i':
			b.WriteString("04")
		case 's':
			b.WriteString("05")
		case 'a':
			b.WriteString("pm")
		case 'A':
			b.WriteString("PM")
		case 'T':
			b.WriteString("MST")
		case 'P':
			b.WriteString("-07:00")
		case 'O':
			b.WriteString("-0700")
		case 'c':
			b.WriteString(time.RFC3339)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// FormatGeneralDateTimePreviews formats now in both UTC and the configured GeneralSettings timezone.
func FormatGeneralDateTimePreviews(now time.Time, gen GeneralSettings) GeneralDateTimePreview {
	if now.IsZero() {
		now = time.Now()
	}
	utcNow := now.UTC()
	loc, err := ResolveAdminLocation(gen.Timezone)
	if err != nil || loc == nil {
		loc = time.UTC
	}
	locNow := utcNow.In(loc)
	dateLayout := TranslateWPDateTimeFormat(firstNonEmpty(gen.DateFormat, "2006-01-02"))
	timeLayout := TranslateWPDateTimeFormat(firstNonEmpty(gen.TimeFormat, "15:04"))

	tzSummary := "This timezone is currently in standard or universal time."
	if loc != time.UTC && !strings.HasPrefix(strings.ToUpper(gen.Timezone), "UTC") {
		if locNow.IsDST() {
			tzSummary = fmt.Sprintf("%s is currently in daylight saving time.", gen.Timezone)
		} else {
			tzSummary = fmt.Sprintf("%s is currently in standard time.", gen.Timezone)
		}
	}

	return GeneralDateTimePreview{
		UTCISO:       utcNow.Format(time.RFC3339),
		UTCDisplay:   utcNow.Format("2006-01-02 15:04:05"),
		LocalISO:     locNow.Format(time.RFC3339),
		LocalDisplay: locNow.Format("2006-01-02 15:04:05"),
		DatePreview:  locNow.Format(dateLayout),
		TimePreview:  locNow.Format(timeLayout),
		TZSummary:    tzSummary,
	}
}

// GetGeneralSettings returns the typed GeneralSettings for tenantID with safe defaults.
func (p *Panel) GetGeneralSettings(tenantID string) GeneralSettings {
	brand := p.cfg.BrandTitle
	if strings.TrimSpace(brand) == "" {
		brand = "RawGo Admin"
	}
	out := GeneralSettings{
		SiteTitle:        brand,
		Tagline:          "Powered by RawGo Zero-Dependency Full-Stack",
		AdminEmail:       "ops@example.org",
		UsersCanRegister: false,
		DefaultRole:      "subscriber",
		SiteLanguage:     "en_US",
		Timezone:         "UTC",
		DateFormat:       "2006-01-02",
		TimeFormat:       "15:04",
		StartOfWeek:      1,
		MaintenanceMode:  false,
	}
	if p == nil {
		return out
	}
	rec := p.getSettingsValues(tenantID)["general"]
	if rec == nil {
		return out
	}
	if v := settingString(rec, "site_title", ""); v != "" {
		out.SiteTitle = v
	}
	if _, hasTag := rec["tagline"]; hasTag {
		out.Tagline = strings.TrimSpace(fmt.Sprint(rec["tagline"]))
		if rec["tagline"] == nil {
			out.Tagline = ""
		}
	}
	out.SiteIconMediaID = settingString(rec, "site_icon_media_id", "")
	out.SiteURL = settingString(rec, "site_url", "")
	out.HomeURL = settingString(rec, "home_url", "")
	out.AdminEmail = settingString(rec, "admin_email", out.AdminEmail)
	out.UsersCanRegister = settingBool(rec, "users_can_register", false)
	role := strings.ToLower(settingString(rec, "default_role", "subscriber"))
	if slices.Contains([]string{"subscriber", "contributor", "author", "editor", "administrator"}, role) {
		out.DefaultRole = role
	}
	lang := settingString(rec, "site_language", "en_US")
	validLang := false
	for _, pair := range supportedSiteLanguages {
		if pair[0] == lang {
			validLang = true
			break
		}
	}
	if validLang {
		out.SiteLanguage = lang
	}
	tz := settingString(rec, "timezone", "UTC")
	if _, err := ResolveAdminLocation(tz); err == nil {
		out.Timezone = tz
	}
	out.DateFormat = settingString(rec, "date_format", out.DateFormat)
	out.TimeFormat = settingString(rec, "time_format", out.TimeFormat)
	sow := settingInt(rec, "start_of_week", 1, 0, 6)
	out.StartOfWeek = sow
	out.MaintenanceMode = settingBool(rec, "maintenance_mode", false)
	return out
}

func validateOptionalSiteURL(field, label, raw string, ve *ValidationError) string {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return ""
	}
	if strings.HasPrefix(clean, "/") && !strings.HasPrefix(clean, "//") {
		return clean
	}
	u, err := url.Parse(clean)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		ve.Add(field, label+" must be an absolute http(s):// URL or root-relative / path")
		return clean
	}
	return strings.TrimRight(clean, "/")
}

// SaveGeneralSettings validates and persists GeneralSettings into the "general" SettingsGroup.
func (p *Panel) SaveGeneralSettings(ctx context.Context, pr *Principal, in GeneralSettings) (GeneralSettings, error) {
	if err := p.checkCapability(ctx, pr, "settings.update", "settings:general", "manage_options"); err != nil {
		return GeneralSettings{}, err
	}
	ve := &ValidationError{}

	title := strings.TrimSpace(in.SiteTitle)
	if title == "" {
		ve.Add("site_title", "Site Title is required")
	}
	email := strings.TrimSpace(in.AdminEmail)
	if email == "" {
		ve.Add("admin_email", "Administration Email Address is required")
	} else if addr, err := mail.ParseAddress(email); err != nil || addr.Address == "" {
		ve.Add("admin_email", "Enter a valid Administration Email Address")
	}

	siteURL := validateOptionalSiteURL("site_url", "RawGo Address (URL)", in.SiteURL, ve)
	homeURL := validateOptionalSiteURL("home_url", "Site Address (URL)", in.HomeURL, ve)

	tz := strings.TrimSpace(in.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	if _, err := ResolveAdminLocation(tz); err != nil {
		ve.Add("timezone", fmt.Sprintf("Unsupported timezone %q", tz))
	}

	if len(ve.Errors) > 0 {
		return GeneralSettings{}, ve
	}

	role := strings.ToLower(strings.TrimSpace(in.DefaultRole))
	if !slices.Contains([]string{"subscriber", "contributor", "author", "editor", "administrator"}, role) {
		role = "subscriber"
	}
	lang := strings.TrimSpace(in.SiteLanguage)
	validLang := false
	for _, pair := range supportedSiteLanguages {
		if pair[0] == lang {
			validLang = true
			break
		}
	}
	if !validLang {
		lang = "en_US"
	}
	dateFmt := strings.TrimSpace(in.DateFormat)
	if dateFmt == "" {
		dateFmt = "2006-01-02"
	}
	timeFmt := strings.TrimSpace(in.TimeFormat)
	if timeFmt == "" {
		timeFmt = "15:04"
	}
	sow := max(0, min(6, in.StartOfWeek))
	iconID := strings.TrimSpace(in.SiteIconMediaID)

	rec := Record{
		"site_title":         title,
		"tagline":            strings.TrimSpace(in.Tagline),
		"site_icon_media_id": iconID,
		"site_url":           siteURL,
		"home_url":           homeURL,
		"admin_email":        email,
		"users_can_register": in.UsersCanRegister,
		"default_role":       role,
		"site_language":      lang,
		"timezone":           tz,
		"date_format":        dateFmt,
		"time_format":        timeFmt,
		"start_of_week":      float64(sow),
		"maintenance_mode":   in.MaintenanceMode,
	}
	if _, err := p.UpdateSettings(ctx, pr, "general", rec); err != nil {
		return GeneralSettings{}, err
	}
	return p.GetGeneralSettings(effectiveTenantID(pr, true)), nil
}

// ResolveSiteIconURL resolves the public URL of the configured Site Icon media attachment, if any.
func (p *Panel) ResolveSiteIconURL(ctx context.Context, tenantID string) string {
	if p == nil || p.media == nil {
		return ""
	}
	gen := p.GetGeneralSettings(tenantID)
	if gen.SiteIconMediaID == "" {
		return ""
	}
	m, _, err := p.media.Get(ctx, tenantID, gen.SiteIconMediaID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(m.URL)
}

// SiteHTMLLangTag converts a WordPress locale code (e.g. "en_US", "pt_BR") into a BCP 47 HTML lang tag ("en-US", "pt-BR").
func SiteHTMLLangTag(locale string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(locale, "_", "-"))
	if clean == "" {
		return "en"
	}
	return clean
}

// GetMediaLibrarySettings returns the typed MediaLibrarySettings for tenantID with WordPress defaults.
func (p *Panel) GetMediaLibrarySettings(tenantID string) MediaLibrarySettings {
	out := MediaLibrarySettings{
		ThumbnailWidth:            150,
		ThumbnailHeight:           150,
		ThumbnailCrop:             true,
		MediumMaxWidth:            300,
		MediumMaxHeight:           300,
		LargeMaxWidth:             1024,
		LargeMaxHeight:            1024,
		UploadsUseYearMonthFolder: true,
		RequireAltTextWarning:     true,
	}
	if p == nil {
		return out
	}
	rec := p.getSettingsValues(tenantID)["media"]
	if rec == nil {
		return out
	}
	out.ThumbnailWidth = settingInt(rec, "thumbnail_size_w", 150, 0, 10000)
	out.ThumbnailHeight = settingInt(rec, "thumbnail_size_h", 150, 0, 10000)
	out.ThumbnailCrop = settingBool(rec, "thumbnail_crop", true)
	out.MediumMaxWidth = settingInt(rec, "medium_size_w", 300, 0, 10000)
	out.MediumMaxHeight = settingInt(rec, "medium_size_h", 300, 0, 10000)
	out.LargeMaxWidth = settingInt(rec, "large_size_w", 1024, 0, 20000)
	out.LargeMaxHeight = settingInt(rec, "large_size_h", 1024, 0, 20000)
	out.UploadsUseYearMonthFolder = settingBool(rec, "uploads_use_yearmonth_folders", true)
	out.RequireAltTextWarning = settingBool(rec, "require_alt_text_warning", true)
	return out
}

// SaveMediaLibrarySettings validates and persists MediaLibrarySettings into the "media" SettingsGroup.
func (p *Panel) SaveMediaLibrarySettings(ctx context.Context, pr *Principal, in MediaLibrarySettings) (MediaLibrarySettings, error) {
	if err := p.checkCapability(ctx, pr, "settings.update", "settings:media", "manage_options"); err != nil {
		return MediaLibrarySettings{}, err
	}
	clampDim := func(v, maxVal int) float64 {
		return float64(max(0, min(maxVal, v)))
	}
	rec := Record{
		"thumbnail_size_w":              clampDim(in.ThumbnailWidth, 10000),
		"thumbnail_size_h":              clampDim(in.ThumbnailHeight, 10000),
		"thumbnail_crop":                in.ThumbnailCrop,
		"medium_size_w":                 clampDim(in.MediumMaxWidth, 10000),
		"medium_size_h":                 clampDim(in.MediumMaxHeight, 10000),
		"large_size_w":                  clampDim(in.LargeMaxWidth, 20000),
		"large_size_h":                  clampDim(in.LargeMaxHeight, 20000),
		"uploads_use_yearmonth_folders": in.UploadsUseYearMonthFolder,
		"require_alt_text_warning":      in.RequireAltTextWarning,
	}
	if _, err := p.UpdateSettings(ctx, pr, "media", rec); err != nil {
		return MediaLibrarySettings{}, err
	}
	return p.GetMediaLibrarySettings(effectiveTenantID(pr, true)), nil
}

// ============================================================================
// 2. Taxonomies Inline Quick Edit, Hierarchy & Popular Cloud Engine (edit-tags.php)
// ============================================================================

// OrderedTermRow represents a taxonomy term positioned in parent-first tree order with its nesting depth.
type OrderedTermRow struct {
	Term  Term `json:"term"`
	Depth int  `json:"depth"`
}

// PopularTermItem represents a weighted tag in the Popular Tags cloud on non-hierarchical taxonomies.
type PopularTermItem struct {
	Term      Term `json:"term"`
	Count     int  `json:"count"`
	ScaleTier int  `json:"scale_tier"` // 1..5 semantic CSS scale tier
}

// QuickUpdateTerm updates a Taxonomy Term's Name and Slug in place (preserving ParentID, Description, and Order).
func (p *Panel) QuickUpdateTerm(ctx context.Context, pr *Principal, termID, name, slug string) (Term, error) {
	if err := p.checkCapability(ctx, pr, "taxonomy.quick_edit", "taxonomies", "manage_categories"); err != nil {
		return Term{}, err
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		ve := &ValidationError{}
		ve.Add("name", "Term name is required")
		return Term{}, ve
	}
	cleanSlug := Slugify(slug)
	if cleanSlug == "" {
		cleanSlug = Slugify(cleanName)
	}
	tid := effectiveTenantID(pr, true)

	p.cms.mu.Lock()
	tm, ok := p.cms.Terms[termID]
	if !ok || (tid != "" && tm.TenantID != "" && tm.TenantID != tid) {
		p.cms.mu.Unlock()
		return Term{}, ErrNotFound
	}
	prev := tm
	tm.Name = cleanName
	tm.Slug = cleanSlug
	p.cms.Terms[termID] = tm
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Terms[termID] = prev
		p.cms.mu.Unlock()
		return Term{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "taxonomy.term.quick_updated", "taxonomy:"+tm.Taxonomy, termID,
		fmt.Sprintf("Quick-edited %s term %q (%s)", tm.Taxonomy, tm.Name, tm.Slug), nil); err != nil {
		return Term{}, err
	}
	return tm, nil
}

// DefaultCategoryTermForTenant resolves the configured Writing -> Default Post Category slug and matching Term (if created).
func (p *Panel) DefaultCategoryTermForTenant(tenantID string) (string, *Term) {
	defSlug := "uncategorized"
	if p != nil {
		wr := p.GetWritingSettings(tenantID)
		if strings.TrimSpace(wr.DefaultPostCategory) != "" {
			defSlug = strings.TrimSpace(wr.DefaultPostCategory)
		}
		if p.cms != nil {
			p.cms.mu.RLock()
			defer p.cms.mu.RUnlock()
			wantSlug := Slugify(defSlug)
			for _, tm := range p.cms.Terms {
				if tm.Taxonomy != "category" {
					continue
				}
				if tenantID != "" && tm.TenantID != "" && tm.TenantID != tenantID {
					continue
				}
				if tm.ID == defSlug || Slugify(tm.Slug) == wantSlug {
					cp := tm
					return defSlug, &cp
				}
			}
		}
	}
	return defSlug, nil
}

// IsProtectedDefaultCategory reports whether tm is the active Default Post Category that cannot be deleted.
func (p *Panel) IsProtectedDefaultCategory(tenantID string, tm Term) bool {
	if tm.Taxonomy != "category" {
		return false
	}
	defSlug, _ := p.DefaultCategoryTermForTenant(tenantID)
	return tm.ID == defSlug || Slugify(tm.Slug) == Slugify(defSlug)
}

// HierarchicalTermsOrdered orders terms in taxonomy: depth-first parent->child order for hierarchical taxonomies,
// or alphabetical order for flat taxonomies.
func HierarchicalTermsOrdered(terms []Term, taxonomy string, hierarchical bool) []OrderedTermRow {
	var inTax []Term
	byID := make(map[string]Term)
	for _, tm := range terms {
		if tm.Taxonomy == taxonomy {
			inTax = append(inTax, tm)
			byID[tm.ID] = tm
		}
	}
	sortSlice := func(s []Term) {
		sort.SliceStable(s, func(i, j int) bool {
			if s[i].Order != s[j].Order {
				return s[i].Order < s[j].Order
			}
			ni, nj := strings.ToLower(s[i].Name), strings.ToLower(s[j].Name)
			if ni != nj {
				return ni < nj
			}
			return s[i].ID < s[j].ID
		})
	}
	sortSlice(inTax)

	if !hierarchical {
		out := make([]OrderedTermRow, 0, len(inTax))
		for _, tm := range inTax {
			out = append(out, OrderedTermRow{Term: tm, Depth: 0})
		}
		return out
	}

	childrenByParent := make(map[string][]Term)
	var roots []Term
	for _, tm := range inTax {
		if tm.ParentID == "" || tm.ParentID == tm.ID {
			roots = append(roots, tm)
			continue
		}
		if _, exists := byID[tm.ParentID]; !exists {
			roots = append(roots, tm)
			continue
		}
		childrenByParent[tm.ParentID] = append(childrenByParent[tm.ParentID], tm)
	}

	visited := make(map[string]bool, len(inTax))
	out := make([]OrderedTermRow, 0, len(inTax))
	var walk func(tm Term, depth int)
	walk = func(tm Term, depth int) {
		if visited[tm.ID] {
			return
		}
		visited[tm.ID] = true
		out = append(out, OrderedTermRow{Term: tm, Depth: min(depth, 8)})
		kids := childrenByParent[tm.ID]
		sortSlice(kids)
		for _, k := range kids {
			walk(k, depth+1)
		}
	}
	for _, r := range roots {
		walk(r, 0)
	}
	for _, tm := range inTax {
		if !visited[tm.ID] {
			walk(tm, 0)
		}
	}
	return out
}

// PopularTerms computes the top N terms in a taxonomy weighted by usageCounts into 5 accessible scale tiers.
func PopularTerms(terms []Term, taxonomy string, usageCounts map[string]int, limit int) []PopularTermItem {
	if limit <= 0 {
		limit = 45
	}
	var pool []PopularTermItem
	for _, tm := range terms {
		if tm.Taxonomy != taxonomy {
			continue
		}
		pool = append(pool, PopularTermItem{
			Term:  tm,
			Count: usageCounts[tm.ID],
		})
	}
	if len(pool) == 0 {
		return nil
	}
	sort.SliceStable(pool, func(i, j int) bool {
		if pool[i].Count != pool[j].Count {
			return pool[i].Count > pool[j].Count
		}
		return strings.ToLower(pool[i].Term.Name) < strings.ToLower(pool[j].Term.Name)
	})
	if len(pool) > limit {
		pool = pool[:limit]
	}

	minCnt, maxCnt := pool[0].Count, pool[0].Count
	for _, it := range pool {
		if it.Count < minCnt {
			minCnt = it.Count
		}
		if it.Count > maxCnt {
			maxCnt = it.Count
		}
	}
	span := maxCnt - minCnt
	for i := range pool {
		if span <= 0 {
			pool[i].ScaleTier = 2
		} else {
			pool[i].ScaleTier = 1 + ((pool[i].Count-minCnt)*4)/span
		}
	}
	// Display cloud alphabetically like WordPress wp_tag_cloud()
	sort.SliceStable(pool, func(i, j int) bool {
		return strings.ToLower(pool[i].Term.Name) < strings.ToLower(pool[j].Term.Name)
	})
	return pool
}

func settingString(rec Record, key, fallback string) string {
	if rec == nil {
		return fallback
	}
	return strFromSetting(rec[key], fallback)
}

func settingBool(rec Record, key string, fallback bool) bool {
	if rec == nil {
		return fallback
	}
	return boolFromAny(rec[key], fallback)
}

func settingInt(rec Record, key string, fallback, minVal, maxVal int) int {
	if rec == nil {
		return fallback
	}
	return max(minVal, min(maxVal, intFromSetting(rec[key], fallback)))
}
