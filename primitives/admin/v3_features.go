package admin

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BelongsToSpec declares a foreign-key relationship from a FieldSpec to another registered ResourceSpec.
type BelongsToSpec struct {
	Resource      string `json:"resource"`                 // Target ResourceSpec.Slug (e.g., "customers")
	DisplayField  string `json:"display_field,omitempty"`  // Field on target record used as human label (e.g., "company" or "email")
	EnforceExists bool   `json:"enforce_exists,omitempty"` // Reject Create/Update if referenced target ID does not exist
}

// HasManySpec declares a one-to-many child relationship rendered inline on a parent Resource detail screen.
type HasManySpec struct {
	Resource   string `json:"resource"`        // Child ResourceSpec.Slug (e.g., "deployments" or "invoices")
	ForeignKey string `json:"foreign_key"`     // Field on child record pointing to parent ID (e.g., "customer_id")
	Title      string `json:"title,omitempty"` // Optional section heading
}

// ResolveBelongsToOptions loads selectable FieldOptions and an ID->Label map for a BelongsToSpec.
func (p *Panel) ResolveBelongsToOptions(ctx context.Context, pr *Principal, bt *BelongsToSpec) ([]FieldOption, map[string]string) {
	labels := make(map[string]string)
	if bt == nil || strings.TrimSpace(bt.Resource) == "" {
		return nil, labels
	}
	targetSpec, ok := p.LookupResource(bt.Resource)
	if !ok {
		return nil, labels
	}
	tid := ""
	if targetSpec.TenantScoped {
		tid = effectiveTenantID(pr, true)
	}
	res, err := p.store.List(ctx, targetSpec.Table, ListQuery{
		TenantID: tid,
		Page:     1,
		PerPage:  500,
	})
	if err != nil {
		return nil, labels
	}
	opts := make([]FieldOption, 0, len(res.Items))
	for _, rec := range res.Items {
		id := fmt.Sprint(rec["id"])
		if id == "" {
			continue
		}
		disp := id
		if bt.DisplayField != "" && rec[bt.DisplayField] != nil && strings.TrimSpace(fmt.Sprint(rec[bt.DisplayField])) != "" {
			disp = fmt.Sprintf("%v (%s)", rec[bt.DisplayField], id)
		} else {
			for _, tf := range targetSpec.Fields {
				if rec[tf.Name] != nil && strings.TrimSpace(fmt.Sprint(rec[tf.Name])) != "" {
					disp = fmt.Sprintf("%v (%s)", rec[tf.Name], id)
					break
				}
			}
		}
		labels[id] = disp
		opts = append(opts, FieldOption{Value: id, Label: disp})
	}
	return opts, labels
}

func (p *Panel) validateBelongsToReferences(ctx context.Context, pr *Principal, fields []FieldSpec, coerced Record, partial bool) *ValidationError {
	var verr *ValidationError
	for _, f := range fields {
		if f.BelongsTo == nil || !f.BelongsTo.EnforceExists {
			continue
		}
		val, exists := coerced[f.Name]
		if !exists && partial {
			continue
		}
		fk := strings.TrimSpace(fmt.Sprint(val))
		if fk == "" || val == nil {
			continue
		}
		targetSpec, ok := p.LookupResource(f.BelongsTo.Resource)
		if !ok {
			continue
		}
		tid := ""
		if targetSpec.TenantScoped {
			tid = effectiveTenantID(pr, true)
		}
		if _, err := p.store.Get(ctx, targetSpec.Table, tid, fk); err != nil {
			if verr == nil {
				verr = &ValidationError{}
			}
			verr.Add(f.Name, fmt.Sprintf("Referenced %s record %q does not exist", targetSpec.Title, fk))
		}
	}
	return verr
}

// ListHasManyRecords queries child records belonging to parentID for an inline HasMany sub-table.
func (p *Panel) ListHasManyRecords(ctx context.Context, pr *Principal, hm HasManySpec, parentID string) (ResourceSpec, []Record, bool) {
	childSpec, ok := p.LookupResource(hm.Resource)
	if !ok || hm.ForeignKey == "" || parentID == "" {
		return ResourceSpec{}, nil, false
	}
	if p.checkAuthz(ctx, pr, "viewAny", childSpec.Slug, childSpec.RequiredPermission, nil) != nil {
		return ResourceSpec{}, nil, false
	}
	tid := ""
	if childSpec.TenantScoped {
		tid = effectiveTenantID(pr, true)
	}
	res, err := p.store.List(ctx, childSpec.Table, ListQuery{
		TenantID: tid,
		Filters:  map[string]string{hm.ForeignKey: parentID},
		Page:     1,
		PerPage:  100,
	})
	if err != nil {
		return childSpec, nil, false
	}
	return childSpec, res.Items, true
}

// DeliveryTokenClaims represents a stateless HMAC-SHA256 read-only Headless Content Delivery token.
type DeliveryTokenClaims struct {
	Name         string   `json:"name"`
	TenantID     string   `json:"tid,omitempty"`
	AllowedTypes []string `json:"types,omitempty"` // Empty means all published content types
	ExpiresUnix  int64    `json:"exp"`
}

// IssueDeliveryToken mints a scoped, read-only Headless Content Delivery API token.
func (p *Panel) IssueDeliveryToken(pr *Principal, name string, allowedTypes []string, ttl time.Duration) (string, error) {
	if err := p.checkCapability(context.Background(), pr, "delivery.token.issue", "delivery", "manage_options"); err != nil {
		return "", err
	}
	if ttl == 0 {
		ttl = 30 * 24 * time.Hour
	}
	var cleaned []string
	for _, t := range allowedTypes {
		if s := Slugify(t); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	claims := DeliveryTokenClaims{
		Name:         strings.TrimSpace(name),
		TenantID:     effectiveTenantID(pr, true),
		AllowedTypes: cleaned,
		ExpiresUnix:  time.Now().UTC().Add(ttl).Unix(),
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	b64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte("rawgo-admin-delivery-v3|" + b64))
	return "rgdlv_" + b64 + "." + hex.EncodeToString(mac.Sum(nil)), nil
}

// VerifyDeliveryToken validates a read-only Headless Content Delivery token.
func (p *Panel) VerifyDeliveryToken(token string) (DeliveryTokenClaims, bool) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(token), "rgdlv_")
	b64, sigHex, ok := strings.Cut(trimmed, ".")
	if !ok || b64 == "" || sigHex == "" {
		return DeliveryTokenClaims{}, false
	}
	gotSig, err := hex.DecodeString(sigHex)
	if err != nil {
		return DeliveryTokenClaims{}, false
	}
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte("rawgo-admin-delivery-v3|" + b64))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return DeliveryTokenClaims{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil {
		return DeliveryTokenClaims{}, false
	}
	var claims DeliveryTokenClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return DeliveryTokenClaims{}, false
	}
	if claims.ExpiresUnix < time.Now().UTC().Unix() {
		return DeliveryTokenClaims{}, false
	}
	return claims, true
}

func computeStrongETag(payload []byte) string {
	sum := sha256.Sum256(payload)
	return `"v3-` + hex.EncodeToString(sum[:12]) + `"`
}

func writeConditionalBytes(w http.ResponseWriter, r *http.Request, contentType string, payload []byte) {
	etag := computeStrongETag(payload)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "public, max-age=60, must-revalidate")
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func normalizeSiteBaseURL(siteURL string) string {
	s := strings.TrimRight(strings.TrimSpace(siteURL), "/")
	if s == "" {
		return "http://localhost:8095"
	}
	return s
}

func contentCanonicalURL(siteURL string, item ContentItem) string {
	return contentCanonicalURLWithStructure(siteURL, "post_name", item)
}

func contentCanonicalURLWithStructure(siteURL, structure string, item ContentItem) string {
	base := normalizeSiteBaseURL(siteURL)
	if item.Fields != nil && item.Fields["canonical_url"] != nil {
		if cu := strings.TrimSpace(fmt.Sprint(item.Fields["canonical_url"])); cu != "" && cu != "<nil>" && IsSafeHrefOrSrc(cu) {
			return cu
		}
	}
	if item.Type == "page" {
		return base + "/" + url.PathEscape(item.Slug)
	}
	if item.Type != "post" {
		return base + "/" + url.PathEscape(item.Type) + "/" + url.PathEscape(item.Slug)
	}
	ref := item.CreatedAt.UTC()
	if item.PublishedAt != nil {
		ref = item.PublishedAt.UTC()
	}
	if ref.IsZero() {
		ref = time.Now().UTC()
	}
	switch strings.ToLower(strings.TrimSpace(structure)) {
	case "day_and_name":
		return fmt.Sprintf("%s/%04d/%02d/%02d/%s", base, ref.Year(), ref.Month(), ref.Day(), url.PathEscape(item.Slug))
	case "month_and_name":
		return fmt.Sprintf("%s/%04d/%02d/%s", base, ref.Year(), ref.Month(), url.PathEscape(item.Slug))
	case "numeric":
		return fmt.Sprintf("%s/archives/%s", base, url.PathEscape(item.ID))
	default:
		return base + "/posts/" + url.PathEscape(item.Slug)
	}
}

// ContentPermalinkURL computes the canonical public URL of item honoring Settings -> Permalinks.
func (p *Panel) ContentPermalinkURL(siteURL, tenantID string, item ContentItem) string {
	return p.FormatConfiguredPostPermalink(siteURL, tenantID, item)
}

func (p *Panel) listPublicDeliverableContent(tenantID, contentType, search string) []ContentItem {
	raw := p.ListContent(tenantID, contentType, string(StatusPublished), search)
	return slices.DeleteFunc(raw, func(it ContentItem) bool {
		return !IsPubliclyDeliverable(it)
	})
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func (p *Panel) resolveSiteIdentity(tenantID string) (title string, tagline string) {
	title = p.cfg.BrandTitle
	tagline = "Powered by RawGo Zero-Dependency Full-Stack"
	general := p.getSettingsValues(tenantID)["general"]
	if general != nil {
		if t := strings.TrimSpace(fmt.Sprint(general["site_title"])); t != "" {
			title = t
		}
		if tg := strings.TrimSpace(fmt.Sprint(general["tagline"])); tg != "" {
			tagline = tg
		}
	}
	return title, tagline
}

// RenderRSS20Feed generates a standards-compliant RSS 2.0 XML document for published posts,
// honoring Reading -> PostsPerRSS (`posts_per_rss`) and `rss_use_excerpt`.
func (p *Panel) RenderRSS20Feed(siteURL, tenantID string) string {
	base := normalizeSiteBaseURL(siteURL)
	siteTitle, tagline := p.resolveSiteIdentity(tenantID)
	items, useExcerpt := p.ResolveFeedItemsAndMode(tenantID)

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom">` + "\n  <channel>\n")
	fmt.Fprintf(&b, "    <title>%s</title>\n", xmlEscape(siteTitle))
	fmt.Fprintf(&b, "    <link>%s</link>\n", xmlEscape(base))
	fmt.Fprintf(&b, "    <description>%s</description>\n", xmlEscape(tagline))
	fmt.Fprintf(&b, "    <atom:link href=%q rel=\"self\" type=\"application/rss+xml\"/>\n", xmlEscape(base+"/feed.xml"))
	for _, it := range items {
		pubTime := it.UpdatedAt
		if it.PublishedAt != nil {
			pubTime = *it.PublishedAt
		}
		link := p.ContentPermalinkURL(base, tenantID, it)
		b.WriteString("    <item>\n")
		fmt.Fprintf(&b, "      <title>%s</title>\n", xmlEscape(it.Title))
		fmt.Fprintf(&b, "      <link>%s</link>\n", xmlEscape(link))
		fmt.Fprintf(&b, "      <guid isPermaLink=\"true\">%s</guid>\n", xmlEscape(link))
		fmt.Fprintf(&b, "      <pubDate>%s</pubDate>\n", pubTime.UTC().Format(time.RFC1123Z))
		desc := it.Excerpt
		if useExcerpt {
			desc = FeedSummaryForItem(it)
		} else if desc == "" {
			desc = it.RenderedHTML
		}
		fmt.Fprintf(&b, "      <description>%s</description>\n", xmlEscape(desc))
		b.WriteString("    </item>\n")
	}
	b.WriteString("  </channel>\n</rss>\n")
	return b.String()
}

// RenderAtom10Feed generates an RFC 4287 Atom 1.0 XML feed for published posts.
func (p *Panel) RenderAtom10Feed(siteURL, tenantID string) string {
	base := normalizeSiteBaseURL(siteURL)
	siteTitle, tagline := p.resolveSiteIdentity(tenantID)
	items, useExcerpt := p.ResolveFeedItemsAndMode(tenantID)
	updated := time.Now().UTC()
	if len(items) > 0 {
		updated = items[0].UpdatedAt.UTC()
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<feed xmlns="http://www.w3.org/2005/Atom">` + "\n")
	fmt.Fprintf(&b, "  <title>%s</title>\n", xmlEscape(siteTitle))
	fmt.Fprintf(&b, "  <subtitle>%s</subtitle>\n", xmlEscape(tagline))
	fmt.Fprintf(&b, "  <id>%s/</id>\n", xmlEscape(base))
	fmt.Fprintf(&b, "  <link href=%q rel=\"alternate\"/>\n", xmlEscape(base))
	fmt.Fprintf(&b, "  <link href=%q rel=\"self\"/>\n", xmlEscape(base+"/atom.xml"))
	fmt.Fprintf(&b, "  <updated>%s</updated>\n", updated.Format(time.RFC3339))
	for _, it := range items {
		link := p.ContentPermalinkURL(base, tenantID, it)
		b.WriteString("  <entry>\n")
		fmt.Fprintf(&b, "    <title>%s</title>\n", xmlEscape(it.Title))
		fmt.Fprintf(&b, "    <id>%s</id>\n", xmlEscape(link))
		fmt.Fprintf(&b, "    <link href=%q/>\n", xmlEscape(link))
		fmt.Fprintf(&b, "    <updated>%s</updated>\n", it.UpdatedAt.UTC().Format(time.RFC3339))
		summary := FeedSummaryForItem(it)
		if summary != "" {
			fmt.Fprintf(&b, "    <summary>%s</summary>\n", xmlEscape(summary))
		}
		if !useExcerpt {
			fmt.Fprintf(&b, "    <content type=\"html\">%s</content>\n", xmlEscape(it.RenderedHTML))
		}
		b.WriteString("  </entry>\n")
	}
	b.WriteString("</feed>\n")
	return b.String()
}

// RenderJSONFeed11 generates a JSON Feed v1.1 (`https://jsonfeed.org/version/1.1`) payload for published posts.
func (p *Panel) RenderJSONFeed11(siteURL, tenantID string) ([]byte, error) {
	base := normalizeSiteBaseURL(siteURL)
	siteTitle, tagline := p.resolveSiteIdentity(tenantID)
	items, useExcerpt := p.ResolveFeedItemsAndMode(tenantID)

	type jfItem struct {
		ID            string `json:"id"`
		URL           string `json:"url"`
		Title         string `json:"title"`
		Summary       string `json:"summary,omitempty"`
		ContentHTML   string `json:"content_html,omitempty"`
		DatePublished string `json:"date_published"`
		DateModified  string `json:"date_modified"`
	}
	outItems := make([]jfItem, 0, len(items))
	for _, it := range items {
		pub := it.UpdatedAt.UTC()
		if it.PublishedAt != nil {
			pub = it.PublishedAt.UTC()
		}
		link := p.ContentPermalinkURL(base, tenantID, it)
		summary := FeedSummaryForItem(it)
		contentHTML := it.RenderedHTML
		if useExcerpt {
			contentHTML = ""
		}
		outItems = append(outItems, jfItem{
			ID:            it.ID,
			URL:           link,
			Title:         it.Title,
			Summary:       summary,
			ContentHTML:   contentHTML,
			DatePublished: pub.Format(time.RFC3339),
			DateModified:  it.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	doc := map[string]any{
		"version":       "https://jsonfeed.org/version/1.1",
		"title":         siteTitle,
		"home_page_url": base,
		"feed_url":      base + "/feed.json",
		"description":   tagline,
		"items":         outItems,
	}
	return json.MarshalIndent(doc, "", "  ")
}

// RenderXMLSitemap generates a sitemaps.org 0.9 XML Sitemap covering the root URL and all published CMS items.
func (p *Panel) RenderXMLSitemap(siteURL, tenantID string) string {
	base := normalizeSiteBaseURL(siteURL)
	items := p.listPublicDeliverableContent(tenantID, "", "")

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	fmt.Fprintf(&b, "  <url><loc>%s/</loc></url>\n", xmlEscape(base))
	for _, it := range items {
		link := p.ContentPermalinkURL(base, tenantID, it)
		fmt.Fprintf(&b, "  <url><loc>%s</loc><lastmod>%s</lastmod></url>\n",
			xmlEscape(link), it.UpdatedAt.UTC().Format("2006-01-02"))
	}
	b.WriteString("</urlset>\n")
	return b.String()
}

// RenderContentSEOHeadHTML generates OpenGraph, Twitter Card, canonical link, and Schema.org JSON-LD tags.
func RenderContentSEOHeadHTML(siteURL, siteTitle string, item ContentItem) string {
	seoTitle := item.Title
	if item.Fields != nil {
		if st := strings.TrimSpace(fmt.Sprint(item.Fields["seo_title"])); st != "" && item.Fields["seo_title"] != nil {
			seoTitle = st
		}
	}
	desc := item.Excerpt
	if item.Fields != nil {
		if sd := strings.TrimSpace(fmt.Sprint(item.Fields["seo_description"])); sd != "" && item.Fields["seo_description"] != nil {
			desc = sd
		}
	}
	canon := contentCanonicalURL(siteURL, item)
	ogType := "article"
	schemaType := "Article"
	if item.Type == "page" {
		ogType = "website"
		schemaType = "WebPage"
	}
	words, _ := CountContentWords(item.Blocks)
	pubAt := item.UpdatedAt.UTC()
	if item.PublishedAt != nil {
		pubAt = item.PublishedAt.UTC()
	}

	jsonLD := map[string]any{
		"@context":      "https://schema.org",
		"@type":         schemaType,
		"headline":      seoTitle,
		"description":   desc,
		"url":           canon,
		"wordCount":     words,
		"datePublished": pubAt.Format(time.RFC3339),
		"dateModified":  item.UpdatedAt.UTC().Format(time.RFC3339),
		"author": map[string]any{
			"@type": "Person",
			"name":  item.AuthorID,
		},
		"publisher": map[string]any{
			"@type": "Organization",
			"name":  siteTitle,
		},
	}
	ldBytes, _ := json.Marshal(jsonLD)
	// Prevent </script> breakout inside JSON-LD
	safeLD := strings.ReplaceAll(string(ldBytes), "</", `<\/`)

	var b strings.Builder
	fmt.Fprintf(&b, "  <link rel=\"canonical\" href=%q>\n", html.EscapeString(canon))
	fmt.Fprintf(&b, "  <meta name=\"description\" content=%q>\n", html.EscapeString(desc))
	fmt.Fprintf(&b, "  <meta property=\"og:type\" content=%q>\n", ogType)
	fmt.Fprintf(&b, "  <meta property=\"og:site_name\" content=%q>\n", html.EscapeString(siteTitle))
	fmt.Fprintf(&b, "  <meta property=\"og:title\" content=%q>\n", html.EscapeString(seoTitle))
	fmt.Fprintf(&b, "  <meta property=\"og:description\" content=%q>\n", html.EscapeString(desc))
	fmt.Fprintf(&b, "  <meta property=\"og:url\" content=%q>\n", html.EscapeString(canon))
	b.WriteString("  <meta name=\"twitter:card\" content=\"summary_large_image\">\n")
	fmt.Fprintf(&b, "  <meta name=\"twitter:title\" content=%q>\n", html.EscapeString(seoTitle))
	fmt.Fprintf(&b, "  <script type=\"application/ld+json\">%s</script>\n", safeLD)
	return b.String()
}

// PublicSyndicationHandler returns a mountable http.Handler serving `/feed.xml` (RSS 2.0),
// `/atom.xml` (Atom 1.0), `/feed.json` (JSON Feed 1.1), and `/sitemap.xml` with ETag caching.
func (p *Panel) PublicSyndicationHandler(siteURL, tenantID string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		name := strings.Trim(r.URL.Path, "/")
		switch name {
		case "feed.xml", "rss.xml":
			writeConditionalBytes(w, r, "application/rss+xml; charset=utf-8", []byte(p.RenderRSS20Feed(siteURL, tenantID)))
		case "atom.xml":
			writeConditionalBytes(w, r, "application/atom+xml; charset=utf-8", []byte(p.RenderAtom10Feed(siteURL, tenantID)))
		case "feed.json":
			raw, _ := p.RenderJSONFeed11(siteURL, tenantID)
			writeConditionalBytes(w, r, "application/feed+json; charset=utf-8", raw)
		case "sitemap.xml":
			writeConditionalBytes(w, r, "application/xml; charset=utf-8", []byte(p.RenderXMLSitemap(siteURL, tenantID)))
		default:
			if p.serveScopedSyndicationHTTP(w, r, siteURL, tenantID, "/"+name) {
				return
			}
			http.NotFound(w, r)
		}
	})
}

// FormSpec defines a typed, validated public/back-office intake form (contact, lead capture, feedback, survey).
type FormSpec struct {
	Slug                    string      `json:"slug"`
	TenantID                string      `json:"tenant_id,omitempty"`
	Title                   string      `json:"title"`
	Description             string      `json:"description,omitempty"`
	Fields                  []FieldSpec `json:"fields"`
	SubmitLabel             string      `json:"submit_label,omitempty"`
	SuccessMessage          string      `json:"success_message,omitempty"`
	HoneypotField           string      `json:"honeypot_field,omitempty"` // Defaults to "_hp_website"
	MaxSubmissionsPerMinute int         `json:"max_submissions_per_minute,omitempty"`
	UpdatedAt               time.Time   `json:"updated_at"`
}

// FormSubmission captures a validated (or honeypot-quarantined) form submission.
type FormSubmission struct {
	ID        string    `json:"id"`
	FormSlug  string    `json:"form_slug"`
	TenantID  string    `json:"tenant_id,omitempty"`
	Status    string    `json:"status"` // unread | reviewed | spam
	Data      Record    `json:"data"`
	ClientKey string    `json:"client_key,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type formRateWindow struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}

func newFormRateWindow() *formRateWindow {
	return &formRateWindow{buckets: make(map[string][]time.Time)}
}

func (rw *formRateWindow) allow(key string, limitPerMin int, now time.Time) bool {
	if limitPerMin <= 0 {
		limitPerMin = 30
	}
	cutoff := now.Add(-time.Minute)
	rw.mu.Lock()
	defer rw.mu.Unlock()
	prev := rw.buckets[key]
	kept := prev[:0]
	for _, t := range prev {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limitPerMin {
		rw.buckets[key] = kept
		return false
	}
	rw.buckets[key] = append(kept, now)
	return true
}

// SaveForm creates or updates a FormSpec in CMSState and records a mandatory audit entry.
func (p *Panel) SaveForm(ctx context.Context, pr *Principal, spec FormSpec) (FormSpec, error) {
	if err := p.checkCapability(ctx, pr, "form.save", "forms", "manage_options"); err != nil {
		return FormSpec{}, err
	}
	slug := Slugify(spec.Slug)
	if slug == "" {
		slug = Slugify(spec.Title)
	}
	if slug == "" {
		return FormSpec{}, errors.New("admin: form slug or title is required")
	}
	if strings.TrimSpace(spec.Title) == "" {
		spec.Title = slug
	}
	if spec.SubmitLabel == "" {
		spec.SubmitLabel = "Submit"
	}
	if spec.SuccessMessage == "" {
		spec.SuccessMessage = "Thank you — your submission has been received."
	}
	if spec.HoneypotField == "" {
		spec.HoneypotField = "_hp_website"
	}
	if spec.MaxSubmissionsPerMinute <= 0 {
		spec.MaxSubmissionsPerMinute = 30
	}
	tid := effectiveTenantID(pr, true)
	spec.Slug = slug
	spec.TenantID = tid
	spec.UpdatedAt = time.Now().UTC()

	key := slug
	if tid != "" {
		key = tid + ":" + slug
	}
	p.cms.mu.Lock()
	if p.cms.Forms == nil {
		p.cms.Forms = make(map[string]FormSpec)
	}
	p.cms.Forms[key] = spec
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return FormSpec{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "form.saved", "forms", slug, fmt.Sprintf("Saved form %q", spec.Title), nil); err != nil {
		return FormSpec{}, err
	}
	return spec, nil
}

// GetForm retrieves a FormSpec by tenantID and slug.
func (p *Panel) GetForm(tenantID, slug string) (FormSpec, bool) {
	s := Slugify(slug)
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	if tenantID != "" {
		if f, ok := p.cms.Forms[tenantID+":"+s]; ok {
			return f, true
		}
	}
	f, ok := p.cms.Forms[s]
	return f, ok
}

// ListForms returns all FormSpecs for tenantID sorted by slug.
func (p *Panel) ListForms(tenantID string) []FormSpec {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var out []FormSpec
	for _, f := range p.cms.Forms {
		if tenantID != "" && f.TenantID != "" && f.TenantID != tenantID {
			continue
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// DeleteForm deletes a FormSpec and its submissions.
func (p *Panel) DeleteForm(ctx context.Context, pr *Principal, slug string) error {
	if err := p.checkCapability(ctx, pr, "form.delete", "forms", "manage_options"); err != nil {
		return err
	}
	s := Slugify(slug)
	tid := effectiveTenantID(pr, true)
	key := s
	if tid != "" {
		key = tid + ":" + s
	}
	p.cms.mu.Lock()
	if _, ok := p.cms.Forms[key]; !ok {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	delete(p.cms.Forms, key)
	for sid, sub := range p.cms.FormSubmissions {
		if sub.FormSlug == s && (tid == "" || sub.TenantID == tid) {
			delete(p.cms.FormSubmissions, sid)
		}
	}
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()
	return p.recordAudit(ctx, pr, "form.deleted", "forms", s, "Deleted form "+s, nil)
}

// SubmitPublicForm validates, rate-limits, honeypot-checks, persists, and dispatches webhooks for a public form submission.
func (p *Panel) SubmitPublicForm(ctx context.Context, tenantID, slug, clientKey string, raw map[string]any) (FormSubmission, error) {
	form, ok := p.GetForm(tenantID, slug)
	if !ok {
		return FormSubmission{}, ErrNotFound
	}
	now := time.Now().UTC()
	rateKey := form.TenantID + ":" + form.Slug + ":" + clientKey
	if !p.formLimiter.allow(rateKey, form.MaxSubmissionsPerMinute, now) {
		return FormSubmission{}, ErrOverloaded
	}

	hpField := form.HoneypotField
	if hpField == "" {
		hpField = "_hp_website"
	}
	isSpam := raw != nil && strings.TrimSpace(fmt.Sprint(raw[hpField])) != "" && raw[hpField] != nil

	var coerced Record
	if isSpam {
		coerced = Record{}
	} else {
		var verr *ValidationError
		coerced, verr = ValidateAndCoerceFields(form.Fields, raw, false)
		if verr != nil {
			return FormSubmission{}, verr
		}
	}

	status := "unread"
	if isSpam {
		status = "spam"
	}
	sub := FormSubmission{
		ID:        newRandomID("sub"),
		FormSlug:  form.Slug,
		TenantID:  form.TenantID,
		Status:    status,
		Data:      coerced,
		ClientKey: clientKey,
		CreatedAt: now,
	}

	p.cms.mu.Lock()
	if p.cms.FormSubmissions == nil {
		p.cms.FormSubmissions = make(map[string]FormSubmission)
	}
	p.cms.FormSubmissions[sub.ID] = sub
	if err := p.cms.persistLocked(); err != nil {
		delete(p.cms.FormSubmissions, sub.ID)
		p.cms.mu.Unlock()
		return FormSubmission{}, err
	}
	p.cms.mu.Unlock()

	if !isSpam {
		_, _ = p.DispatchWebhooks(ctx, form.TenantID, "form.submitted", map[string]any{
			"form_slug":  form.Slug,
			"submission": sub,
		})
	}
	return sub, nil
}

// ListFormSubmissions returns submissions for formSlug (newest-first), optionally filtered by status.
func (p *Panel) ListFormSubmissions(tenantID, formSlug, statusFilter string) []FormSubmission {
	s := Slugify(formSlug)
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var out []FormSubmission
	for _, sub := range p.cms.FormSubmissions {
		if s != "" && sub.FormSlug != s {
			continue
		}
		if tenantID != "" && sub.TenantID != "" && sub.TenantID != tenantID {
			continue
		}
		if statusFilter != "" && sub.Status != statusFilter {
			continue
		}
		out = append(out, sub)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// UpdateFormSubmissionStatus transitions a FormSubmission status (`unread`, `reviewed`, `spam`).
func (p *Panel) UpdateFormSubmissionStatus(ctx context.Context, pr *Principal, submissionID, status string) (FormSubmission, error) {
	if err := p.checkAuthz(ctx, pr, "form.moderate", "forms", "", nil); err != nil {
		return FormSubmission{}, err
	}
	switch status {
	case "unread", "reviewed", "spam":
	default:
		return FormSubmission{}, errors.New("admin: invalid submission status")
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	sub, ok := p.cms.FormSubmissions[submissionID]
	if !ok || (tid != "" && sub.TenantID != "" && sub.TenantID != tid) {
		p.cms.mu.Unlock()
		return FormSubmission{}, ErrNotFound
	}
	sub.Status = status
	p.cms.FormSubmissions[submissionID] = sub
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return FormSubmission{}, err
	}
	p.cms.mu.Unlock()

	_ = p.recordAudit(ctx, pr, "form.submission."+status, "forms:"+sub.FormSlug, submissionID, "Marked submission "+status, nil)
	return sub, nil
}

// PublicFormHandler returns a mountable http.Handler serving public GET/POST forms by slug (e.g., `/forms/{slug}`).
func (p *Panel) PublicFormHandler(tenantID string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		segs := splitCleanSegments(r.URL.Path)
		if len(segs) == 0 {
			http.NotFound(w, r)
			return
		}
		p.servePublicFormBySlug(w, r, tenantID, segs[len(segs)-1])
	})
}

func (p *Panel) servePublicFormBySlug(w http.ResponseWriter, r *http.Request, tenantID, slug string) {
	form, ok := p.GetForm(tenantID, slug)
	if !ok {
		http.NotFound(w, r)
		return
	}
	clientIP := r.RemoteAddr
	if host, _, sErr := net.SplitHostPort(r.RemoteAddr); sErr == nil && host != "" {
		clientIP = host
	}

	if r.Method == http.MethodGet {
		sent := r.URL.Query().Get("sent") == "1"
		writeHTML(w, http.StatusOK, renderPublicFormStandaloneHTML(p.prefix, form, nil, nil, sent))
		return
	}
	if r.Method == http.MethodPost {
		isJSON := strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") || wantsJSON(r)
		var raw map[string]any
		if isJSON {
			var err error
			raw, err = decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			raw = extractFormFieldsMap(r, form.Fields)
			hp := form.HoneypotField
			if hp == "" {
				hp = "_hp_website"
			}
			if hpVal := r.FormValue(hp); hpVal != "" {
				raw[hp] = hpVal
			}
		}
		sub, err := p.SubmitPublicForm(r.Context(), form.TenantID, form.Slug, clientIP, raw)
		if err != nil {
			if errors.Is(err, ErrOverloaded) {
				w.Header().Set("Retry-After", "60")
				writeJSONError(w, http.StatusTooManyRequests, "RATE_LIMITED", "form submission rate limit exceeded", nil)
				return
			}
			var verr *ValidationError
			if errors.As(err, &verr) && !isJSON {
				writeHTML(w, http.StatusUnprocessableEntity, renderPublicFormStandaloneHTML(p.prefix, form, raw, verr, false))
				return
			}
			writeDomainError(w, err)
			return
		}
		if isJSON {
			writeJSON(w, http.StatusCreated, map[string]any{"submitted": true, "id": sub.ID, "message": form.SuccessMessage})
			return
		}
		http.Redirect(w, r, r.URL.Path+"?sent=1", http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
}

// WebhookDelivery records a single outbound HTTP webhook delivery attempt.
type WebhookDelivery struct {
	ID         string    `json:"id"`
	Event      string    `json:"event"`
	StatusCode int       `json:"status_code"`
	DurationMs int64     `json:"duration_ms"`
	Success    bool      `json:"success"`
	Error      string    `json:"error,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
}

// WebhookEndpoint defines an HMAC-SHA256 signed outbound webhook subscription.
type WebhookEndpoint struct {
	ID               string            `json:"id"`
	TenantID         string            `json:"tenant_id,omitempty"`
	Name             string            `json:"name"`
	TargetURL        string            `json:"target_url"`
	Secret           string            `json:"secret"`
	Events           []string          `json:"events"` // e.g., ["cms.published", "form.submitted", "*"]
	Active           bool              `json:"active"`
	CreatedAt        time.Time         `json:"created_at"`
	RecentDeliveries []WebhookDelivery `json:"recent_deliveries,omitempty"`
}

// ValidateWebhookTargetURL enforces HTTP(S) URL safety and rejects loopback/private/link-local literal IPs unless allowLocal is true.
func ValidateWebhookTargetURL(rawURL string, allowLocal bool) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return errors.New("admin: webhook target_url must be a valid http:// or https:// URL")
	}
	if allowLocal {
		return nil
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return errors.New("admin: loopback/local webhook target blocked by SSRF policy")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return errors.New("admin: private/loopback IP webhook target blocked by SSRF policy")
		}
	}
	return nil
}

// SignWebhookPayload computes `sha256=<hex>` over `<tsUnix>.<body>`.
func SignWebhookPayload(secret string, tsUnix int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(tsUnix, 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhookSignature verifies `X-RawGo-Webhook-Timestamp` and `X-RawGo-Webhook-Signature` with replay window guard.
func VerifyWebhookSignature(secret, timestampHeader, signatureHeader string, body []byte, maxSkew time.Duration) bool {
	if secret == "" || !strings.HasPrefix(signatureHeader, "sha256=") {
		return false
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(timestampHeader), 10, 64)
	if err != nil {
		return false
	}
	if maxSkew <= 0 {
		maxSkew = 5 * time.Minute
	}
	delta := time.Since(time.Unix(ts, 0))
	if delta < -maxSkew || delta > maxSkew {
		return false
	}
	expected := SignWebhookPayload(secret, ts, body)
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(signatureHeader)))
}

// RegisterWebhook validates, stores, and audits an outbound WebhookEndpoint.
func (p *Panel) RegisterWebhook(ctx context.Context, pr *Principal, ep WebhookEndpoint) (WebhookEndpoint, error) {
	if err := p.checkCapability(ctx, pr, "webhook.manage", "webhooks", "manage_options"); err != nil {
		return WebhookEndpoint{}, err
	}
	if err := ValidateWebhookTargetURL(ep.TargetURL, p.cfg.AllowLocalWebhooks); err != nil {
		return WebhookEndpoint{}, err
	}
	if strings.TrimSpace(ep.Name) == "" {
		ep.Name = ep.TargetURL
	}
	if strings.TrimSpace(ep.ID) == "" {
		ep.ID = newRandomID("whk")
	}
	if strings.TrimSpace(ep.Secret) == "" {
		ep.Secret = newRandomID("whsec")
	}
	if len(ep.Events) == 0 {
		ep.Events = []string{"*"}
	}
	ep.TenantID = effectiveTenantID(pr, true)
	if ep.CreatedAt.IsZero() {
		ep.CreatedAt = time.Now().UTC()
	}

	p.cms.mu.Lock()
	if p.cms.Webhooks == nil {
		p.cms.Webhooks = make(map[string]WebhookEndpoint)
	}
	p.cms.Webhooks[ep.ID] = ep
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return WebhookEndpoint{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "webhook.registered", "webhooks", ep.ID, fmt.Sprintf("Registered webhook %q -> %s", ep.Name, ep.TargetURL), nil); err != nil {
		return WebhookEndpoint{}, err
	}
	return ep, nil
}

// ListWebhooks returns registered WebhookEndpoints for tenantID.
func (p *Panel) ListWebhooks(tenantID string) []WebhookEndpoint {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var out []WebhookEndpoint
	for _, ep := range p.cms.Webhooks {
		if tenantID != "" && ep.TenantID != "" && ep.TenantID != tenantID {
			continue
		}
		out = append(out, ep)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// DeleteWebhook deletes a WebhookEndpoint by ID.
func (p *Panel) DeleteWebhook(ctx context.Context, pr *Principal, id string) error {
	if err := p.checkCapability(ctx, pr, "webhook.manage", "webhooks", "manage_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	ep, ok := p.cms.Webhooks[id]
	if !ok || (tid != "" && ep.TenantID != "" && ep.TenantID != tid) {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	delete(p.cms.Webhooks, id)
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()
	return p.recordAudit(ctx, pr, "webhook.deleted", "webhooks", id, "Deleted webhook "+ep.Name, nil)
}

func webhookMatchesEvent(patterns []string, event string) bool {
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "*" || pat == event {
			return true
		}
		if strings.HasSuffix(pat, ".*") && strings.HasPrefix(event, strings.TrimSuffix(pat, "*")) {
			return true
		}
	}
	return false
}

// DispatchWebhooks synchronously delivers HMAC-SHA256 signed JSON payloads to matching active WebhookEndpoints.
func (p *Panel) DispatchWebhooks(ctx context.Context, tenantID, event string, data any) ([]WebhookDelivery, error) {
	endpoints := p.ListWebhooks(tenantID)
	var matching []WebhookEndpoint
	for _, ep := range endpoints {
		if ep.Active && webhookMatchesEvent(ep.Events, event) {
			matching = append(matching, ep)
		}
	}
	if len(matching) == 0 {
		return nil, nil
	}

	now := time.Now().UTC()
	envelope := map[string]any{
		"id":        newRandomID("evt"),
		"event":     event,
		"tenant_id": tenantID,
		"timestamp": now.Format(time.RFC3339),
		"data":      data,
	}
	bodyBytes, err := json.Marshal(envelope)
	if err != nil {
		return nil, err
	}

	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: p.cfg.WebhookTransport,
	}

	var receipts []WebhookDelivery
	for _, ep := range matching {
		start := time.Now()
		tsUnix := start.UTC().Unix()
		sig := SignWebhookPayload(ep.Secret, tsUnix, bodyBytes)

		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodPost, ep.TargetURL, bytes.NewReader(bodyBytes))
		var statusCode int
		var delivErr string
		if reqErr != nil {
			delivErr = reqErr.Error()
		} else {
			req.Header.Set("Content-Type", "application/json; charset=utf-8")
			req.Header.Set("User-Agent", "RawGo-Admin-Webhook/"+Version)
			req.Header.Set("X-RawGo-Webhook-Event", event)
			req.Header.Set("X-RawGo-Webhook-Timestamp", strconv.FormatInt(tsUnix, 10))
			req.Header.Set("X-RawGo-Webhook-Signature", sig)
			resp, doErr := client.Do(req)
			if doErr != nil {
				delivErr = doErr.Error()
			} else {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				statusCode = resp.StatusCode
				if statusCode < 200 || statusCode >= 300 {
					delivErr = fmt.Sprintf("HTTP %d", statusCode)
				}
			}
		}
		cancel()

		receipt := WebhookDelivery{
			ID:         newRandomID("dlv"),
			Event:      event,
			StatusCode: statusCode,
			DurationMs: time.Since(start).Milliseconds(),
			Success:    delivErr == "" && statusCode >= 200 && statusCode < 300,
			Error:      delivErr,
			Timestamp:  time.Now().UTC(),
		}
		receipts = append(receipts, receipt)

		p.cms.mu.Lock()
		if cur, ok := p.cms.Webhooks[ep.ID]; ok {
			cur.RecentDeliveries = append([]WebhookDelivery{receipt}, cur.RecentDeliveries...)
			if len(cur.RecentDeliveries) > 20 {
				cur.RecentDeliveries = cur.RecentDeliveries[:20]
			}
			p.cms.Webhooks[ep.ID] = cur
			_ = p.cms.persistLocked()
		}
		p.cms.mu.Unlock()
	}
	return receipts, nil
}

// StaticExportOptions configures deterministic static site generation from published CMS state.
type StaticExportOptions struct {
	SiteURL   string `json:"site_url"`
	TenantID  string `json:"tenant_id,omitempty"`
	ThemeID   string `json:"theme_id,omitempty"`
	OutputDir string `json:"output_dir,omitempty"`
}

// StaticExportFile records a single emitted static artifact and its SHA-256 digest.
type StaticExportFile struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

// StaticExportManifest summarizes a completed zero-dependency static site export.
type StaticExportManifest struct {
	SiteURL        string             `json:"site_url"`
	ThemeID        string             `json:"theme_id"`
	GeneratedAt    time.Time          `json:"generated_at"`
	PublishedCount int                `json:"published_count"`
	Files          []StaticExportFile `json:"files"`
}

// BuildStaticSiteFiles compiles all StatusPublished CMS content, theme CSS, media assets,
// RSS/Atom/JSON feeds, XML sitemap, and SHA-256 manifest into an in-memory path->bytes map.
func (p *Panel) BuildStaticSiteFiles(ctx context.Context, pr *Principal, opts StaticExportOptions) (map[string][]byte, StaticExportManifest, error) {
	if err := p.checkCapability(ctx, pr, "cms.export", "cms", "export"); err != nil {
		return nil, StaticExportManifest{}, err
	}
	tid := opts.TenantID
	if tid == "" {
		tid = effectiveTenantID(pr, true)
	}
	base := normalizeSiteBaseURL(opts.SiteURL)

	th := p.ActiveThemeForTenant(tid)
	if opts.ThemeID != "" {
		th = p.lookupThemeForTenant(tid, opts.ThemeID)
	}
	tone := th.PaletteTone
	if tone == "" {
		tone = "light"
	}
	siteTitle, tagline := p.resolveSiteIdentity(tid)
	primaryMenu, _ := p.GetMenu(tid, "primary")
	globalStyles := p.GetThemeGlobalStyles(tid, th.ID)

	files := make(map[string][]byte)
	files["assets/theme.css"] = []byte(p.CompileTenantThemeCSS(tid, th.ID, false))
	if themeJSONBytes, err := p.ExportThemeJSON(tid, th.ID); err == nil {
		files["theme.json"] = themeJSONBytes
	}

	published := p.listPublicDeliverableContent(tid, "", "")
	var posts []ContentItem
	for _, it := range published {
		if it.Type == "post" {
			posts = append(posts, it)
		}
		relOut := "posts/" + Slugify(it.Slug) + "/index.html"
		cssRel := "../../assets/theme.css"
		if it.Type == "page" {
			relOut = Slugify(it.Slug) + "/index.html"
			cssRel = "../assets/theme.css"
		} else if it.Type != "post" {
			relOut = Slugify(it.Type) + "/" + Slugify(it.Slug) + "/index.html"
			cssRel = "../../assets/theme.css"
		}
		hreflang := p.RenderHreflangLinksHTML(base, it)
		files[relOut] = []byte(renderBlockThemeStaticArticleHTML(base, siteTitle, cssRel, primaryMenu.Items, it, globalStyles.FooterCreditText, hreflang))
		for locCode := range it.Translations {
			locItem := p.ResolveContentLocalized(it, locCode)
			locRel := locCode + "/posts/" + Slugify(locItem.Slug) + "/index.html"
			locCSS := "../../../assets/theme.css"
			if it.Type == "page" {
				locRel = locCode + "/" + Slugify(locItem.Slug) + "/index.html"
				locCSS = "../../assets/theme.css"
			}
			files[locRel] = []byte(renderBlockThemeStaticArticleHTML(base, siteTitle, locCSS, primaryMenu.Items, locItem, globalStyles.FooterCreditText, hreflang))
		}
	}

	_ = tone
	files["index.html"] = []byte(renderBlockThemeStaticIndexHTML(base, siteTitle, tagline, "assets/theme.css", primaryMenu.Items, posts, globalStyles.FooterCreditText))
	files["feed.xml"] = []byte(p.RenderRSS20Feed(base, tid))
	files["atom.xml"] = []byte(p.RenderAtom10Feed(base, tid))
	if jf, err := p.RenderJSONFeed11(base, tid); err == nil {
		files["feed.json"] = jf
	}
	files["sitemap.xml"] = []byte(p.RenderXMLSitemap(base, tid))

	if mediaList, err := p.media.List(ctx, tid, ""); err == nil {
		for _, m := range mediaList {
			if _, blob, gErr := p.media.Get(ctx, tid, m.ID); gErr == nil && len(blob) > 0 {
				safeName := Slugify(strings.TrimSuffix(m.Filename, filepath.Ext(m.Filename))) + filepath.Ext(m.Filename)
				files["media/"+m.ID+"-"+safeName] = blob
			}
		}
	}

	paths := make([]string, 0, len(files))
	for k := range files {
		paths = append(paths, k)
	}
	slices.Sort(paths)

	manifest := StaticExportManifest{
		SiteURL:        base,
		ThemeID:        th.ID,
		GeneratedAt:    time.Now().UTC(),
		PublishedCount: len(published),
		Files:          make([]StaticExportFile, 0, len(paths)),
	}
	for _, relPath := range paths {
		data := files[relPath]
		sum := sha256.Sum256(data)
		manifest.Files = append(manifest.Files, StaticExportFile{
			Path:      relPath,
			SizeBytes: int64(len(data)),
			SHA256:    hex.EncodeToString(sum[:]),
		})
	}
	manBytes, _ := json.MarshalIndent(manifest, "", "  ")
	files["manifest.json"] = manBytes

	return files, manifest, nil
}

// ExportStaticSite writes a complete zero-dependency static HTML/CSS/Feeds/Media site to opts.OutputDir.
func (p *Panel) ExportStaticSite(ctx context.Context, pr *Principal, opts StaticExportOptions) (StaticExportManifest, error) {
	if strings.TrimSpace(opts.OutputDir) == "" {
		return StaticExportManifest{}, errors.New("admin: StaticExportOptions.OutputDir is required")
	}
	files, manifest, err := p.BuildStaticSiteFiles(ctx, pr, opts)
	if err != nil {
		return StaticExportManifest{}, err
	}
	outRoot := filepath.Clean(opts.OutputDir)
	for relPath, data := range files {
		full := filepath.Join(outRoot, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return StaticExportManifest{}, err
		}
		if err := writeFileAtomic(full, data, 0o644); err != nil {
			return StaticExportManifest{}, err
		}
	}
	_ = p.recordAudit(ctx, pr, "cms.static_exported", "cms", outRoot, fmt.Sprintf("Exported %d static files (%d published entries)", len(files), manifest.PublishedCount), nil)
	return manifest, nil
}

// ExportStaticSiteTARGZ streams a complete `.tar.gz` static site bundle into w.
func (p *Panel) ExportStaticSiteTARGZ(ctx context.Context, pr *Principal, opts StaticExportOptions, w io.Writer) (StaticExportManifest, error) {
	files, manifest, err := p.BuildStaticSiteFiles(ctx, pr, opts)
	if err != nil {
		return StaticExportManifest{}, err
	}
	paths := make([]string, 0, len(files))
	for k := range files {
		paths = append(paths, k)
	}
	slices.Sort(paths)

	gzw := gzip.NewWriter(w)
	tw := tar.NewWriter(gzw)
	modTime := manifest.GeneratedAt
	for _, relPath := range paths {
		data := files[relPath]
		hdr := &tar.Header{
			Name:    "site/" + relPath,
			Mode:    0o644,
			Size:    int64(len(data)),
			ModTime: modTime,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			return StaticExportManifest{}, err
		}
		if _, err := tw.Write(data); err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			return StaticExportManifest{}, err
		}
	}
	if err := tw.Close(); err != nil {
		_ = gzw.Close()
		return StaticExportManifest{}, err
	}
	if err := gzw.Close(); err != nil {
		return StaticExportManifest{}, err
	}
	_ = p.recordAudit(ctx, pr, "cms.static_exported.tar", "cms", "site.tar.gz", fmt.Sprintf("Streamed static site archive (%d files)", len(files)), nil)
	return manifest, nil
}

func renderStaticIndexPageHTML(siteURL, siteTitle, tagline, tone string, menu []MenuItem, posts []ContentItem) string {
	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n")
	fmt.Fprintf(&b, "<html lang=\"en\" data-rg-theme=%q>\n<head>\n  <meta charset=\"utf-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n", html.EscapeString(tone))
	fmt.Fprintf(&b, "  <title>%s</title>\n", html.EscapeString(siteTitle))
	fmt.Fprintf(&b, "  <meta name=\"description\" content=%q>\n", html.EscapeString(tagline))
	fmt.Fprintf(&b, "  <link rel=\"alternate\" type=\"application/rss+xml\" title=%q href=%q>\n", html.EscapeString(siteTitle+" RSS"), html.EscapeString(siteURL+"/feed.xml"))
	fmt.Fprintf(&b, "  <link rel=\"alternate\" type=\"application/feed+json\" title=%q href=%q>\n", html.EscapeString(siteTitle+" JSON Feed"), html.EscapeString(siteURL+"/feed.json"))
	b.WriteString("  <link rel=\"stylesheet\" href=\"assets/admin.css\">\n</head>\n")
	fmt.Fprintf(&b, "<body class=\"rg-admin-body\" data-rg-theme=%q>\n", html.EscapeString(tone))
	b.WriteString("  <header class=\"rg-topbar\"><nav class=\"rg-inline-form\" aria-label=\"Primary navigation\">")
	if len(menu) == 0 {
		b.WriteString("<a class=\"rg-btn rg-btn-sm\" href=\"index.html\">Home</a>")
	}
	for _, it := range menu {
		if IsSafeHrefOrSrc(it.URL) {
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=%q>%s</a>", html.EscapeString(it.URL), html.EscapeString(it.Label))
		}
	}
	b.WriteString("</nav></header>\n  <main class=\"rg-main\">\n")
	fmt.Fprintf(&b, "    <div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">%s</h1><p class=\"rg-subtitle\">%s</p></div></div>\n",
		html.EscapeString(siteTitle), html.EscapeString(tagline))
	for _, p := range posts {
		words, mins := CountContentWords(p.Blocks)
		href := "posts/" + url.PathEscape(Slugify(p.Slug)) + "/index.html"
		fmt.Fprintf(&b, "    <article class=\"rg-card\"><div class=\"rg-toolbar\"><h2 class=\"rg-card-title\"><a href=%q>%s</a></h2><span class=\"rg-badge\">%d words · ~%d min read</span></div><p>%s</p></article>\n",
			html.EscapeString(href), html.EscapeString(p.Title), words, mins, html.EscapeString(p.Excerpt))
	}
	b.WriteString("  </main>\n</body>\n</html>\n")
	return b.String()
}

func renderStaticArticlePageHTML(siteURL, siteTitle, tone, cssRel string, menu []MenuItem, item ContentItem, extraHead ...string) string {
	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n")
	lang := item.Locale
	if lang == "" {
		lang = "en"
	}
	fmt.Fprintf(&b, "<html lang=%q data-rg-theme=%q>\n<head>\n  <meta charset=\"utf-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n", html.EscapeString(lang), html.EscapeString(tone))
	fmt.Fprintf(&b, "  <title>%s — %s</title>\n", html.EscapeString(item.Title), html.EscapeString(siteTitle))
	b.WriteString(RenderContentSEOHeadHTML(siteURL, siteTitle, item))
	for _, eh := range extraHead {
		b.WriteString(eh)
	}
	fmt.Fprintf(&b, "  <link rel=\"stylesheet\" href=%q>\n</head>\n", html.EscapeString(cssRel))
	fmt.Fprintf(&b, "<body class=\"rg-admin-body\" data-rg-theme=%q>\n", html.EscapeString(tone))
	b.WriteString("  <header class=\"rg-topbar\"><nav class=\"rg-inline-form\" aria-label=\"Primary navigation\">")
	for _, it := range menu {
		if IsSafeHrefOrSrc(it.URL) {
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=%q>%s</a>", html.EscapeString(it.URL), html.EscapeString(it.Label))
		}
	}
	b.WriteString("</nav></header>\n  <main class=\"rg-main\"><article class=\"rg-card\">\n")
	fmt.Fprintf(&b, "    <h1 class=\"rg-page-title\">%s</h1>\n", html.EscapeString(item.Title))
	if item.Excerpt != "" {
		fmt.Fprintf(&b, "    <p class=\"rg-subtitle\">%s</p>\n", html.EscapeString(item.Excerpt))
	}
	b.WriteString("    <hr>\n")
	b.WriteString(item.RenderedHTML)
	b.WriteString("  </article></main>\n</body>\n</html>\n")
	return b.String()
}

func renderPublicFormStandaloneHTML(prefix string, form FormSpec, vals map[string]any, verr *ValidationError, sent bool) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	hp := form.HoneypotField
	if hp == "" {
		hp = "_hp_website"
	}
	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n  <meta charset=\"utf-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "  <title>%s</title>\n  <link rel=\"stylesheet\" href=\"%s/assets/admin.css\">\n</head>\n", html.EscapeString(form.Title), escPrefix)
	b.WriteString("<body class=\"wp-core-ui\"><main class=\"wrap\"><section class=\"postbox\"><div class=\"inside\">\n")
	fmt.Fprintf(&b, "  <h1 class=\"wp-heading-inline\">%s</h1>\n", html.EscapeString(form.Title))
	if form.Description != "" {
		fmt.Fprintf(&b, "  <p class=\"description\">%s</p>\n", html.EscapeString(form.Description))
	}
	if sent {
		fmt.Fprintf(&b, "  <div class=\"notice notice-success\" role=\"status\"><p>%s</p></div>\n", html.EscapeString(form.SuccessMessage))
	}
	b.WriteString("  <form method=\"post\" novalidate>\n")
	fmt.Fprintf(&b, "    <div class=\"screen-reader-text\" aria-hidden=\"true\"><label for=\"hp-trap\">Leave blank</label><input id=\"hp-trap\" type=\"text\" name=%q tabindex=\"-1\" autocomplete=\"off\"></div>\n", html.EscapeString(hp))
	for _, f := range form.Fields {
		var cur any
		if vals != nil {
			cur = vals[f.Name]
		} else {
			cur = f.Default
		}
		var ferrs []string
		if verr != nil && verr.Errors != nil {
			ferrs = verr.Errors[f.Name]
		}
		renderFormFieldHTML(&b, f, cur, ferrs)
	}
	submitLbl := form.SubmitLabel
	if submitLbl == "" {
		submitLbl = "Submit"
	}
	fmt.Fprintf(&b, "    <p class=\"submit\"><button class=\"button button-primary\" type=\"submit\">%s</button></p>\n  </form>\n</div></section></main></body>\n</html>\n", html.EscapeString(submitLbl))
	return b.String()
}

func (p *Panel) serveDeliveryAPI(w http.ResponseWriter, r *http.Request, subPath string) {
	if p.serveV11EnhancedDeliveryAPI(w, r, subPath) {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var claims DeliveryTokenClaims
	if !p.cfg.PublicDeliveryWithoutToken {
		tok := strings.TrimSpace(r.URL.Query().Get("delivery_token"))
		if authHdr := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
			tok = strings.TrimSpace(authHdr[7:])
		}
		var ok bool
		claims, ok = p.VerifyDeliveryToken(tok)
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "INVALID_DELIVERY_TOKEN", "valid read-only delivery token required", nil)
			return
		}
	}
	segs := splitCleanSegments(subPath)
	// GET /admin/delivery/menus/{location}
	if len(segs) == 2 && segs[0] == "menus" {
		mn, ok := p.GetMenu(claims.TenantID, segs[1])
		if !ok {
			writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "menu not found", nil)
			return
		}
		raw, _ := json.Marshal(map[string]any{"menu": mn})
		writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
		return
	}
	// GET /admin/delivery/content, /admin/delivery/content/{type}, /admin/delivery/content/{type}/{slugOrID}
	if len(segs) >= 1 && segs[0] == "content" {
		cType := ""
		if len(segs) >= 2 {
			cType = Slugify(segs[1])
		}
		if len(claims.AllowedTypes) > 0 && cType != "" && !slices.Contains(claims.AllowedTypes, cType) {
			writeJSONError(w, http.StatusForbidden, "TYPE_NOT_ALLOWED", "delivery token not scoped for content type "+cType, nil)
			return
		}
		items := p.listPublicDeliverableContent(claims.TenantID, cType, r.URL.Query().Get("q"))
		reqLocale := r.URL.Query().Get("locale")
		if len(claims.AllowedTypes) > 0 {
			items = slices.DeleteFunc(items, func(it ContentItem) bool {
				return !slices.Contains(claims.AllowedTypes, it.Type)
			})
		}
		for i := range items {
			items[i] = p.ResolveContentLocalized(items[i], reqLocale)
		}
		if len(segs) == 3 {
			target := segs[2]
			for _, it := range items {
				if it.Slug == target || it.ID == target {
					raw, _ := json.Marshal(map[string]any{"item": it})
					writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
					return
				}
			}
			writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "published content not found", nil)
			return
		}
		raw, _ := json.Marshal(map[string]any{"items": items, "total": len(items)})
		writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
		return
	}
	writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "delivery endpoint not found", nil)
}

func exportSubmissionsCSV(w http.ResponseWriter, form FormSpec, subs []FormSubmission) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", form.Slug+"-submissions.csv"))
	cw := csv.NewWriter(w)
	headers := []string{"id", "status", "created_at_utc"}
	for _, f := range form.Fields {
		headers = append(headers, f.Name)
	}
	_ = cw.Write(headers)
	for _, s := range subs {
		row := []string{
			SanitizeCSVCell(s.ID),
			SanitizeCSVCell(s.Status),
			s.CreatedAt.UTC().Format(time.RFC3339),
		}
		for _, f := range form.Fields {
			cell := ""
			if s.Data != nil && s.Data[f.Name] != nil {
				cell = SanitizeCSVCell(fmt.Sprint(s.Data[f.Name]))
			}
			row = append(row, cell)
		}
		_ = cw.Write(row)
	}
	cw.Flush()
}
