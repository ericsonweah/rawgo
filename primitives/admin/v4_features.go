package admin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// LocaleSpec declares a supported content localization language for multilingual CMS publishing.
type LocaleSpec struct {
	Code      string `json:"code"`                // BCP-47 / ISO 639-1 slug (e.g., "en", "es", "fr", "ar")
	Label     string `json:"label"`               // Human label (e.g., "English", "Español")
	Direction string `json:"direction,omitempty"` // "ltr" (default) or "rtl"
	IsDefault bool   `json:"is_default,omitempty"`
}

// DefaultLocales returns the default English locale configuration.
func DefaultLocales() []LocaleSpec {
	return []LocaleSpec{
		{Code: "en", Label: "English", Direction: "ltr", IsDefault: true},
	}
}

// ContentTranslation stores a localized variant of a structured ContentItem.
type ContentTranslation struct {
	Locale       string         `json:"locale"`
	Title        string         `json:"title"`
	Slug         string         `json:"slug"`
	Excerpt      string         `json:"excerpt,omitempty"`
	Blocks       []ContentBlock `json:"blocks"`
	RenderedHTML string         `json:"rendered_html"`
	AuthorID     string         `json:"author_id,omitempty"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

// RegisterLocale registers or updates a supported LocaleSpec on Panel.
func (p *Panel) RegisterLocale(loc LocaleSpec) {
	code := strings.ToLower(strings.TrimSpace(loc.Code))
	if code == "" {
		return
	}
	if loc.Label == "" {
		loc.Label = strings.ToUpper(code)
	}
	if loc.Direction != "rtl" {
		loc.Direction = "ltr"
	}
	loc.Code = code
	p.mu.Lock()
	if p.locales == nil {
		p.locales = make(map[string]LocaleSpec)
	}
	if loc.IsDefault {
		for k, existing := range p.locales {
			existing.IsDefault = false
			p.locales[k] = existing
		}
	}
	p.locales[code] = loc
	p.mu.Unlock()
}

// Locales returns all registered LocaleSpecs sorted with the default locale first.
func (p *Panel) Locales() []LocaleSpec {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.locales) == 0 {
		return DefaultLocales()
	}
	out := make([]LocaleSpec, 0, len(p.locales))
	for _, l := range p.locales {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDefault != out[j].IsDefault {
			return out[i].IsDefault
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// DefaultLocaleCode returns the primary default locale code (e.g., "en").
func (p *Panel) DefaultLocaleCode() string {
	for _, l := range p.Locales() {
		if l.IsDefault {
			return l.Code
		}
	}
	return "en"
}

// SaveContentTranslation validates, renders, persists, and audits a localized variant of an existing ContentItem.
func (p *Panel) SaveContentTranslation(ctx context.Context, pr *Principal, contentType, id, locale string, in ContentInput) (ContentItem, error) {
	cType := Slugify(contentType)
	locCode := strings.ToLower(strings.TrimSpace(locale))
	if locCode == "" {
		return ContentItem{}, errors.New("admin: locale code is required")
	}
	p.mu.RLock()
	ct, ok := p.contentTypes[cType]
	_, locRegistered := p.locales[locCode]
	customSpecs := make(map[string]CustomBlockSpec, len(p.customBlocks))
	for k, v := range p.customBlocks {
		customSpecs[k] = v
	}
	p.mu.RUnlock()
	if !ok {
		return ContentItem{}, ErrNotFound
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.RLock()
	existingItem, existsItem := p.cms.Content[id]
	p.cms.mu.RUnlock()
	if !existsItem || existingItem.Type != ct.Slug || (tid != "" && existingItem.TenantID != "" && existingItem.TenantID != tid) {
		return ContentItem{}, ErrNotFound
	}
	if err := p.checkContentAuthz(ctx, pr, "cms.translate", ct, &existingItem, "", ""); err != nil {
		return ContentItem{}, err
	}
	if !locRegistered {
		p.RegisterLocale(LocaleSpec{Code: locCode, Label: strings.ToUpper(locCode)})
	}

	verr := &ValidationError{}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		verr.Add("title", "Translated title is required")
	}
	slug := Slugify(in.Slug)
	if slug == "" {
		slug = Slugify(title)
	}
	blocks, blkErr := NormalizeAndValidateBlocksWithCustom(in.Blocks, customSpecs)
	if blkErr != nil {
		verr.Add("blocks", blkErr.Error())
	}
	var renderedHTML string
	if blkErr == nil {
		var rErr error
		renderedHTML, rErr = RenderBlocksHTMLWithCustom(ctx, blocks, customSpecs)
		if rErr != nil {
			verr.Add("blocks", rErr.Error())
		}
	}
	if verr.HasAny() {
		return ContentItem{}, verr
	}

	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}
	now := time.Now().UTC()

	p.cms.mu.Lock()
	item, exists := p.cms.Content[id]
	if !exists || item.Type != ct.Slug || (tid != "" && item.TenantID != "" && item.TenantID != tid) {
		p.cms.mu.Unlock()
		return ContentItem{}, ErrNotFound
	}
	prev := item
	if item.Translations == nil {
		item.Translations = make(map[string]ContentTranslation)
	} else {
		clonedTr := make(map[string]ContentTranslation, len(item.Translations))
		for k, v := range item.Translations {
			clonedTr[k] = v
		}
		item.Translations = clonedTr
	}
	item.Translations[locCode] = ContentTranslation{
		Locale:       locCode,
		Title:        title,
		Slug:         slug,
		Excerpt:      strings.TrimSpace(in.Excerpt),
		Blocks:       blocks,
		RenderedHTML: renderedHTML,
		AuthorID:     actorID,
		UpdatedAt:    now,
	}
	item.UpdatedAt = now
	p.cms.Content[id] = item
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Content[id] = prev
		p.cms.mu.Unlock()
		return ContentItem{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "cms.translated."+locCode, "cms:"+ct.Slug, item.ID,
		fmt.Sprintf("Saved %s translation for %q", locCode, item.Title), nil); err != nil {
		return ContentItem{}, err
	}
	return item, nil
}

// ResolveContentLocalized overlays the requested locale's ContentTranslation onto item when available.
func (p *Panel) ResolveContentLocalized(item ContentItem, locale string) ContentItem {
	loc := strings.ToLower(strings.TrimSpace(locale))
	if loc == "" || loc == p.DefaultLocaleCode() || item.Translations == nil {
		if item.Locale == "" {
			item.Locale = p.DefaultLocaleCode()
		}
		return item
	}
	tr, ok := item.Translations[loc]
	if !ok {
		if item.Locale == "" {
			item.Locale = p.DefaultLocaleCode()
		}
		return item
	}
	out := item
	out.Locale = tr.Locale
	out.Title = tr.Title
	if tr.Slug != "" {
		out.Slug = tr.Slug
	}
	out.Excerpt = tr.Excerpt
	out.Blocks = slices.Clone(tr.Blocks)
	out.RenderedHTML = tr.RenderedHTML
	return out
}

// RenderHreflangLinksHTML emits `<link rel="alternate" hreflang="...">` tags for multilingual SEO.
func (p *Panel) RenderHreflangLinksHTML(siteURL string, item ContentItem) string {
	if len(item.Translations) == 0 {
		return ""
	}
	base := normalizeSiteBaseURL(siteURL)
	defLoc := p.DefaultLocaleCode()
	defURL := contentCanonicalURL(base, item)
	var b strings.Builder
	fmt.Fprintf(&b, "  <link rel=\"alternate\" hreflang=%q href=%q>\n", html.EscapeString(defLoc), html.EscapeString(defURL))
	fmt.Fprintf(&b, "  <link rel=\"alternate\" hreflang=\"x-default\" href=%q>\n", html.EscapeString(defURL))

	codes := make([]string, 0, len(item.Translations))
	for k := range item.Translations {
		codes = append(codes, k)
	}
	slices.Sort(codes)
	for _, code := range codes {
		tr := item.Translations[code]
		slug := tr.Slug
		if slug == "" {
			slug = item.Slug
		}
		var trURL string
		if item.Type == "page" {
			trURL = fmt.Sprintf("%s/%s/%s", base, url.PathEscape(code), url.PathEscape(slug))
		} else {
			trURL = fmt.Sprintf("%s/%s/posts/%s", base, url.PathEscape(code), url.PathEscape(slug))
		}
		fmt.Fprintf(&b, "  <link rel=\"alternate\" hreflang=%q href=%q>\n", html.EscapeString(code), html.EscapeString(trURL))
	}
	return b.String()
}

// ContentAnalyticsMetric stores zero-PII aggregated engagement counters for a single path/content entry.
type ContentAnalyticsMetric struct {
	Key              string           `json:"key"`
	TenantID         string           `json:"tenant_id,omitempty"`
	ContentID        string           `json:"content_id,omitempty"`
	Path             string           `json:"path"`
	Title            string           `json:"title,omitempty"`
	Views            int64            `json:"views"`
	UniqueVisitors   int64            `json:"unique_visitors"`
	ReadCompletions  int64            `json:"read_completions"`
	TotalReadSeconds int64            `json:"total_read_seconds"`
	DailyViews       map[string]int64 `json:"daily_views,omitempty"`
	Referrers        map[string]int64 `json:"referrers,omitempty"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

// AnalyticsEventInput represents a privacy-first engagement event (zero cookies, zero raw IP persistence).
type AnalyticsEventInput struct {
	TenantID    string `json:"tenant_id,omitempty"`
	ContentID   string `json:"content_id,omitempty"`
	Path        string `json:"path"`
	Title       string `json:"title,omitempty"`
	Event       string `json:"event"` // "view" | "complete"
	ReadSeconds int64  `json:"read_seconds,omitempty"`
	Referrer    string `json:"referrer,omitempty"`
}

// AnalyticsReport aggregates workspace-wide privacy-first publishing telemetry.
type AnalyticsReport struct {
	TotalViews           int64                    `json:"total_views"`
	TotalUniqueVisitors  int64                    `json:"total_unique_visitors"`
	TotalReadCompletions int64                    `json:"total_read_completions"`
	CompletionRatePct    float64                  `json:"completion_rate_pct"`
	DailySeries          []WidgetPoint            `json:"daily_series"`
	TopPages             []ContentAnalyticsMetric `json:"top_pages"`
}

// RecordAnalyticsEvent records a zero-cookie, daily-salted SHA-256 anonymized engagement event.
func (p *Panel) RecordAnalyticsEvent(_ context.Context, visitorMaterial string, in AnalyticsEventInput) ContentAnalyticsMetric {
	now := time.Now().UTC()
	day := now.Format("2006-01-02")
	cleanPath := strings.TrimSpace(in.Path)
	if cleanPath == "" {
		if in.ContentID != "" {
			cleanPath = "/content/" + in.ContentID
		} else {
			cleanPath = "/"
		}
	}
	metricKey := cleanPath
	if in.TenantID != "" {
		metricKey = in.TenantID + ":" + cleanPath
	}

	// Anonymized daily visitor token (ephemeral in-memory Bloom/set; raw IP/UA is never persisted!)
	anonHash := sha256.Sum256([]byte(day + "|" + string(p.csrf.secret) + "|" + metricKey + "|" + visitorMaterial))
	anonKey := hex.EncodeToString(anonHash[:8])

	refHost := ""
	if strings.TrimSpace(in.Referrer) != "" {
		if u, err := url.Parse(strings.TrimSpace(in.Referrer)); err == nil && u.Host != "" {
			refHost = strings.ToLower(u.Hostname())
		}
	}

	p.cms.mu.Lock()
	if p.cms.Analytics == nil {
		p.cms.Analytics = make(map[string]ContentAnalyticsMetric)
	}
	if p.seenVisitors == nil {
		p.seenVisitors = make(map[string]string)
	}
	// Rotate ephemeral visitor set when UTC date rolls over
	if p.seenVisitorsDay != day {
		p.seenVisitorsDay = day
		p.seenVisitors = make(map[string]string)
	}
	isNewUnique := false
	if _, seen := p.seenVisitors[anonKey]; !seen && len(p.seenVisitors) < 50_000 {
		p.seenVisitors[anonKey] = day
		isNewUnique = true
	}

	m := p.cms.Analytics[metricKey]
	m.Key = metricKey
	m.TenantID = in.TenantID
	m.Path = cleanPath
	if in.ContentID != "" {
		m.ContentID = in.ContentID
	}
	if in.Title != "" {
		m.Title = in.Title
	} else if m.Title == "" && in.ContentID != "" {
		if ci, ok := p.cms.Content[in.ContentID]; ok {
			m.Title = ci.Title
		}
	}
	if m.DailyViews == nil {
		m.DailyViews = make(map[string]int64)
	}
	if m.Referrers == nil {
		m.Referrers = make(map[string]int64)
	}

	if in.Event == "complete" {
		m.ReadCompletions++
	} else {
		m.Views++
		m.DailyViews[day]++
		if isNewUnique {
			m.UniqueVisitors++
		}
		if refHost != "" && len(m.Referrers) < 64 {
			m.Referrers[refHost]++
		}
	}
	if in.ReadSeconds > 0 && in.ReadSeconds <= 7200 {
		m.TotalReadSeconds += in.ReadSeconds
	}
	m.UpdatedAt = now
	p.cms.Analytics[metricKey] = m
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return m
}

// AnalyticsReport builds a sorted summary of publishing views, unique visitors, and read completions.
func (p *Panel) AnalyticsReport(tenantID string) AnalyticsReport {
	p.cms.mu.RLock()
	var pages []ContentAnalyticsMetric
	dailyTotals := make(map[string]int64)
	var totalV, totalU, totalC int64
	for _, m := range p.cms.Analytics {
		if tenantID != "" && m.TenantID != "" && m.TenantID != tenantID {
			continue
		}
		totalV += m.Views
		totalU += m.UniqueVisitors
		totalC += m.ReadCompletions
		for d, cnt := range m.DailyViews {
			dailyTotals[d] += cnt
		}
		pages = append(pages, m)
	}
	p.cms.mu.RUnlock()

	sort.Slice(pages, func(i, j int) bool {
		if pages[i].Views == pages[j].Views {
			return pages[i].Path < pages[j].Path
		}
		return pages[i].Views > pages[j].Views
	})
	if len(pages) > 50 {
		pages = pages[:50]
	}

	var series []WidgetPoint
	now := time.Now().UTC()
	for i := 6; i >= 0; i-- {
		d := now.AddDate(0, 0, -i).Format("2006-01-02")
		series = append(series, WidgetPoint{
			Label: d,
			Value: float64(dailyTotals[d]),
		})
	}

	var rate float64
	if totalV > 0 {
		rate = (float64(totalC) / float64(totalV)) * 100.0
	}
	return AnalyticsReport{
		TotalViews:           totalV,
		TotalUniqueVisitors:  totalU,
		TotalReadCompletions: totalC,
		CompletionRatePct:    rate,
		DailySeries:          series,
		TopPages:             pages,
	}
}

func (p *Panel) servePrivacyBeacon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var in AnalyticsEventInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
		return
	}
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && h != "" {
		host = h
	}
	if !p.formLimiter.allow("beacon:"+host, 120, time.Now().UTC()) {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if in.Referrer == "" {
		in.Referrer = r.Header.Get("Referer")
	}
	visitorMaterial := host + "|" + r.Header.Get("User-Agent") + "|" + r.Header.Get("Accept-Language")
	p.RecordAnalyticsEvent(r.Context(), visitorMaterial, in)
	w.WriteHeader(http.StatusNoContent)
}

// AssistRequest describes an editorial co-pilot task invoked from Block Studio or the Admin API.
type AssistRequest struct {
	Task        string         `json:"task"` // summarize | seo_meta | outline | critique
	Title       string         `json:"title"`
	Excerpt     string         `json:"excerpt,omitempty"`
	Blocks      []ContentBlock `json:"blocks,omitempty"`
	TargetLang  string         `json:"target_lang,omitempty"`
	Instruction string         `json:"instruction,omitempty"`
}

// AssistResponse returns structured editorial suggestions ready to apply in Block Studio.
type AssistResponse struct {
	Provider       string         `json:"provider"`
	Task           string         `json:"task"`
	Summary        string         `json:"summary,omitempty"`
	SEOTitle       string         `json:"seo_title,omitempty"`
	SEODescription string         `json:"seo_description,omitempty"`
	SuggestedSlug  string         `json:"suggested_slug,omitempty"`
	SuggestedTags  []string       `json:"suggested_tags,omitempty"`
	Notes          []string       `json:"notes,omitempty"`
	DraftBlocks    []ContentBlock `json:"draft_blocks,omitempty"`
}

// EditorialAssistant provides AI / algorithmic co-pilot capabilities inside Block Studio without external dependencies.
type EditorialAssistant interface {
	Assist(ctx context.Context, pr *Principal, req AssistRequest) (AssistResponse, error)
}

// HeuristicEditorialAssistant implements a deterministic, zero-dependency extractive summarizer,
// keyword/tag extractor, SEO metadata generator, and readability critic for standalone deployments.
type HeuristicEditorialAssistant struct{}

// NewHeuristicEditorialAssistant returns the built-in offline EditorialAssistant.
func NewHeuristicEditorialAssistant() EditorialAssistant {
	return HeuristicEditorialAssistant{}
}

var stopWordsSet = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
	"from": true, "into": true, "your": true, "are": true, "was": true, "were": true,
	"have": true, "has": true, "had": true, "not": true, "but": true, "can": true,
	"will": true, "all": true, "our": true, "you": true, "its": true, "over": true,
}

func (HeuristicEditorialAssistant) Assist(_ context.Context, _ *Principal, req AssistRequest) (AssistResponse, error) {
	task := strings.ToLower(strings.TrimSpace(req.Task))
	if task == "" {
		task = "seo_meta"
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Untitled Draft"
	}

	var plainParts []string
	headingCount := 0
	codeCount := 0
	for _, blk := range req.Blocks {
		if blk.Type == "heading" {
			headingCount++
		}
		if blk.Type == "code" {
			codeCount++
		}
		if strings.TrimSpace(blk.Text) != "" {
			plainParts = append(plainParts, strings.TrimSpace(blk.Text))
		}
		for _, it := range blk.Items {
			if strings.TrimSpace(it) != "" {
				plainParts = append(plainParts, strings.TrimSpace(it))
			}
		}
	}
	corpus := strings.Join(plainParts, " ")

	// Extract top keywords by frequency
	freq := make(map[string]int)
	for _, rawTok := range strings.Fields(strings.ToLower(title + " " + corpus)) {
		clean := strings.Trim(rawTok, ".,;:!?()[]{}\"'`—-")
		if len(clean) >= 4 && !stopWordsSet[clean] {
			freq[clean]++
		}
	}
	type kwScore struct {
		word  string
		count int
	}
	var kws []kwScore
	for w, c := range freq {
		kws = append(kws, kwScore{w, c})
	}
	sort.Slice(kws, func(i, j int) bool {
		if kws[i].count == kws[j].count {
			return kws[i].word < kws[j].word
		}
		return kws[i].count > kws[j].count
	})
	var tags []string
	for i := 0; i < min(5, len(kws)); i++ {
		tags = append(tags, kws[i].word)
	}

	// Extractive summary: pick first substantive paragraph sentence(s) capped to ~155 chars for SEO
	summary := strings.TrimSpace(req.Excerpt)
	if summary == "" {
		for _, blk := range req.Blocks {
			if blk.Type == "paragraph" && strings.TrimSpace(blk.Text) != "" {
				summary = strings.TrimSpace(blk.Text)
				break
			}
		}
	}
	if summary == "" {
		summary = title
	}
	seoDesc := summary
	if len(seoDesc) > 155 {
		seoDesc = strings.TrimSpace(seoDesc[:152]) + "..."
	}
	seoTitle := title
	if len(seoTitle) > 60 {
		seoTitle = strings.TrimSpace(seoTitle[:57]) + "..."
	}

	words, mins := CountContentWords(req.Blocks)
	var notes []string
	notes = append(notes, fmt.Sprintf("Length: %d words (~%d min read), %d headings, %d code blocks.", words, mins, headingCount, codeCount))
	if words >= 250 && headingCount == 0 {
		notes = append(notes, "Recommendation: Add H2/H3 Heading blocks to break up long prose and populate the Document Outline.")
	}
	if strings.TrimSpace(req.Excerpt) == "" {
		notes = append(notes, "Recommendation: Set an explicit Summary/Excerpt for RSS feeds and OpenGraph cards.")
	}

	var draftBlocks []ContentBlock
	if task == "outline" {
		draftBlocks = []ContentBlock{
			{ID: newRandomID("blk"), Type: "heading", Level: 2, Text: "Overview & Context"},
			{ID: newRandomID("blk"), Type: "paragraph", Text: fmt.Sprintf("Key goals and architectural framing for %s.", title)},
			{ID: newRandomID("blk"), Type: "heading", Level: 2, Text: "Implementation & Trade-Offs"},
			{ID: newRandomID("blk"), Type: "list", Ordered: true, Items: []string{"Core invariants", "Operational verification", "Rollout checklist"}},
			{ID: newRandomID("blk"), Type: "heading", Level: 2, Text: "Summary & Next Steps"},
		}
	}

	return AssistResponse{
		Provider:       "rawgo-heuristic-v4",
		Task:           task,
		Summary:        summary,
		SEOTitle:       seoTitle,
		SEODescription: seoDesc,
		SuggestedSlug:  Slugify(title),
		SuggestedTags:  tags,
		Notes:          notes,
		DraftBlocks:    draftBlocks,
	}, nil
}

// RunEditorialAssist invokes the configured EditorialAssistant (or built-in HeuristicEditorialAssistant) and audits usage.
func (p *Panel) RunEditorialAssist(ctx context.Context, pr *Principal, req AssistRequest) (AssistResponse, error) {
	if err := p.checkAuthz(ctx, pr, "cms.assist", "cms", "", nil); err != nil {
		return AssistResponse{}, err
	}
	assistant := p.assistant
	if assistant == nil {
		assistant = NewHeuristicEditorialAssistant()
	}
	res, err := assistant.Assist(ctx, pr, req)
	if err != nil {
		return AssistResponse{}, err
	}
	_ = p.recordAudit(ctx, pr, "cms.ai.assist", "cms", req.Task, fmt.Sprintf("Ran editorial co-pilot (%s) via %s", req.Task, res.Provider), nil)
	return res, nil
}
