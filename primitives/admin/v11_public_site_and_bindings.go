package admin

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// PublicTemplateBindingContext provides contextual entities when evaluating server-rendered
// `{{ ... }}` dynamic data bindings on public pages, blocks, and templates.
type PublicTemplateBindingContext struct {
	Item       *ContentItem
	Term       *Term
	AuthorID   string
	ActionBase string // Base path prefix (e.g. "" or "/site")
	FlashMsg   string
	ErrorMsg   string
}

var publicBindingTokenRe = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

// RenderResponsiveMediaPictureHTML renders a zero-inline-style responsive <picture> / <img srcset>
// element from V9 MediaItem variants ("thumb" 320w, "medium" 768w, and original URL).
func (p *Panel) RenderResponsiveMediaPictureHTML(ctx context.Context, tenantID, mediaID, altFallback, imgClass string) string {
	if p == nil || p.media == nil || strings.TrimSpace(mediaID) == "" {
		return ""
	}
	m, _, err := p.media.Get(ctx, tenantID, strings.TrimSpace(mediaID))
	if err != nil || m.URL == "" || !IsSafeHrefOrSrc(m.URL) {
		return ""
	}
	// Never expose private/gated media URLs directly on anonymous public markup unless public.
	if m.Visibility != "" && m.Visibility != "public" {
		return ""
	}
	alt := strings.TrimSpace(m.AltText)
	if alt == "" {
		alt = strings.TrimSpace(m.Title)
	}
	if alt == "" {
		alt = strings.TrimSpace(altFallback)
	}
	var srcsetParts []string
	if len(m.Variants) > 0 {
		if th := strings.TrimSpace(m.Variants["thumb"]); th != "" && IsSafeHrefOrSrc(th) {
			srcsetParts = append(srcsetParts, html.EscapeString(th)+" 320w")
		}
		if med := strings.TrimSpace(m.Variants["medium"]); med != "" && IsSafeHrefOrSrc(med) {
			srcsetParts = append(srcsetParts, html.EscapeString(med)+" 768w")
		}
	}
	clsAttr := ""
	if strings.TrimSpace(imgClass) != "" {
		clsAttr = ` class="` + html.EscapeString(strings.TrimSpace(imgClass)) + `"`
	}
	if len(srcsetParts) > 0 {
		srcsetParts = append(srcsetParts, html.EscapeString(m.URL)+" 1280w")
		srcset := strings.Join(srcsetParts, ", ")
		return fmt.Sprintf(`<picture class="wp-responsive-picture"><source srcset="%s" sizes="(max-width: 768px) 100vw, 768px"><img%s src="%s" alt="%s" loading="lazy" decoding="async"></picture>`,
			srcset, clsAttr, html.EscapeString(m.URL), html.EscapeString(alt))
	}
	return fmt.Sprintf(`<img%s src="%s" alt="%s" loading="lazy" decoding="async">`,
		clsAttr, html.EscapeString(m.URL), html.EscapeString(alt))
}

// EvaluatePublicTemplateBindings resolves dynamic expressions inside server-rendered HTML:
//   - {{ post.field.<name> }} (supports nested dot paths like {{ post.field.hero.headline }})
//   - {{ term.meta.<name> }}
//   - {{ author.meta.<name> }}
//   - {{ options.<page>.<field> }}
//   - {{ media.picture "<media_id>" }}
//   - {{ form "<form_slug>" }}
//
// Fields gated by non-empty ViewRoles are strictly redacted on public templates.
// Returns the rendered HTML and any referenced edge-cache surrogate keys.
func (p *Panel) EvaluatePublicTemplateBindings(ctx context.Context, tenantID, rawHTML string, bctx PublicTemplateBindingContext) (string, []string) {
	if p == nil || !strings.Contains(rawHTML, "{{") {
		return rawHTML, nil
	}
	var tags []string
	addTag := func(t string) {
		if t != "" && !slices.Contains(tags, t) {
			tags = append(tags, t)
		}
	}

	// Build a lookup of restricted field names (ViewRoles != empty) per scope so private fields never leak.
	restrictedPostFields := make(map[string]bool)
	var postSpecByName map[string]ACFFieldSpec
	if bctx.Item != nil {
		postSpecByName = make(map[string]ACFFieldSpec)
		allGroups := p.MatchFieldGroups(FieldGroupMatchContext{
			TenantID:   tenantID,
			PostType:   bctx.Item.Type,
			PostStatus: string(bctx.Item.Status),
			TermIDs:    bctx.Item.TermIDs,
		})
		for _, fg := range allGroups {
			for _, f := range fg.Fields {
				postSpecByName[f.Name] = f
				if len(f.ViewRoles) > 0 {
					restrictedPostFields[f.Name] = true
				}
			}
		}
	}

	pathHref := func(sub string) string {
		base := strings.TrimRight(strings.TrimSpace(bctx.ActionBase), "/")
		if !strings.HasPrefix(sub, "/") {
			sub = "/" + sub
		}
		return base + sub
	}

	rendered := publicBindingTokenRe.ReplaceAllStringFunc(rawHTML, func(match string) string {
		sub := publicBindingTokenRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		expr := strings.TrimSpace(html.UnescapeString(sub[1]))

		// 1. {{ form "<slug>" }} or {{ form <slug> }}
		if strings.HasPrefix(expr, "form ") {
			arg := strings.Trim(strings.TrimSpace(strings.TrimPrefix(expr, "form")), `"'`)
			slug := Slugify(arg)
			if slug == "" {
				return ""
			}
			addTag("form:" + slug)
			var verr *ValidationError
			if bctx.ErrorMsg != "" {
				verr = &ValidationError{}
				verr.Add("_form", bctx.ErrorMsg)
			}
			formHTML, err := p.RenderPublicSubmissionFormHTML(nil, tenantID, slug, pathHref("/forms/"+slug), "", nil, verr, bctx.FlashMsg)
			if err != nil {
				return ""
			}
			return formHTML
		}

		// 2. {{ media.picture "<id>" }}
		if strings.HasPrefix(expr, "media.picture ") {
			arg := strings.Trim(strings.TrimSpace(strings.TrimPrefix(expr, "media.picture")), `"'`)
			if arg == "" {
				return ""
			}
			addTag("media:" + arg)
			return p.RenderResponsiveMediaPictureHTML(ctx, tenantID, arg, "", "wp-bound-media-img")
		}

		// 3. {{ post.field.<path> }}
		if strings.HasPrefix(expr, "post.field.") {
			if bctx.Item == nil || len(bctx.Item.Fields) == 0 {
				return ""
			}
			rest := strings.TrimPrefix(expr, "post.field.")
			parts := strings.Split(rest, ".")
			rootField := normalizeFieldName(parts[0])
			if restrictedPostFields[rootField] {
				return ""
			}
			if len(parts) == 1 {
				if spec, hasSpec := postSpecByName[rootField]; hasSpec {
					val := bctx.Item.Fields[rootField]
					if spec.Type == ACFComputed && spec.Formula != "" {
						if cv, err := EvaluateComputedFormula(spec.Formula, bctx.Item.Fields); err == nil {
							val = cv
						}
					}
					return p.renderInlineBoundFieldValueHTML(ctx, tenantID, spec, val, pathHref, addTag)
				}
			}
			val := lookupNestedBindingMap(bctx.Item.Fields, parts)
			return html.EscapeString(formatBindingScalar(val))
		}

		// 4. {{ term.meta.<path> }}
		if strings.HasPrefix(expr, "term.meta.") {
			var tm *Term
			if bctx.Term != nil {
				tm = bctx.Term
			} else if bctx.Item != nil && len(bctx.Item.TermIDs) > 0 {
				for _, t := range p.ListTerms(tenantID, "") {
					if t.ID == bctx.Item.TermIDs[0] {
						cp := t
						tm = &cp
						break
					}
				}
			}
			if tm == nil {
				return ""
			}
			addTag("term:" + tm.ID)
			parts := strings.Split(strings.TrimPrefix(expr, "term.meta."), ".")
			rootField := normalizeFieldName(parts[0])
			if p.isObjectMetaFieldRestricted(tenantID, ObjectMetaTarget{Kind: "taxonomy_term", Subtype: tm.Taxonomy, ObjectID: tm.ID}, rootField) {
				return ""
			}
			meta := p.GetObjectMeta(tenantID, ObjectMetaTarget{Kind: "taxonomy_term", Subtype: tm.Taxonomy, ObjectID: tm.ID})
			return html.EscapeString(formatBindingScalar(lookupNestedBindingMap(meta, parts)))
		}

		// 5. {{ author.meta.<path> }}
		if strings.HasPrefix(expr, "author.meta.") {
			authorID := strings.TrimSpace(bctx.AuthorID)
			if authorID == "" && bctx.Item != nil {
				authorID = strings.TrimSpace(bctx.Item.AuthorID)
			}
			if authorID == "" {
				return ""
			}
			addTag("user:" + authorID)
			parts := strings.Split(strings.TrimPrefix(expr, "author.meta."), ".")
			rootField := normalizeFieldName(parts[0])
			if p.isObjectMetaFieldRestricted(tenantID, ObjectMetaTarget{Kind: "user", ObjectID: authorID}, rootField) {
				return ""
			}
			meta := p.GetObjectMeta(tenantID, ObjectMetaTarget{Kind: "user", ObjectID: authorID})
			return html.EscapeString(formatBindingScalar(lookupNestedBindingMap(meta, parts)))
		}

		// 6. {{ options.<page>.<path> }}
		if strings.HasPrefix(expr, "options.") {
			parts := strings.Split(strings.TrimPrefix(expr, "options."), ".")
			if len(parts) < 2 {
				return ""
			}
			pageSlug := Slugify(parts[0])
			if pageSlug == "" {
				return ""
			}
			addTag("options:" + pageSlug)
			rootField := normalizeFieldName(parts[1])
			for _, fg := range p.MatchFieldGroups(FieldGroupMatchContext{TenantID: tenantID, OptionsPage: pageSlug}) {
				for _, f := range fg.Fields {
					if f.Name == rootField && len(f.ViewRoles) > 0 {
						return ""
					}
				}
			}
			vals := p.GetOptionsValues(tenantID, pageSlug)
			return html.EscapeString(formatBindingScalar(lookupNestedBindingMap(vals, parts[1:])))
		}

		return match
	})

	return rendered, tags
}

func (p *Panel) isObjectMetaFieldRestricted(tenantID string, target ObjectMetaTarget, fieldName string) bool {
	target.TenantID = tenantID
	for _, fg := range p.MatchObjectMetaFieldGroups(target, nil) {
		for _, f := range fg.Fields {
			if f.Name == fieldName && len(f.ViewRoles) > 0 {
				return true
			}
		}
	}
	return false
}

func lookupNestedBindingMap(root map[string]any, parts []string) any {
	if len(root) == 0 || len(parts) == 0 {
		return nil
	}
	var cur any = root
	for _, rawKey := range parts {
		key := strings.TrimSpace(rawKey)
		switch m := cur.(type) {
		case Record:
			v, ok := m[key]
			if !ok {
				v = m[normalizeFieldName(key)]
			}
			cur = v
		case map[string]any:
			v, ok := m[key]
			if !ok {
				v = m[normalizeFieldName(key)]
			}
			cur = v
		default:
			return nil
		}
	}
	return cur
}

func formatBindingScalar(val any) string {
	if val == nil {
		return ""
	}
	switch v := val.(type) {
	case string:
		return v
	case ACFMoneyValue:
		if v.Formatted != "" {
			return v.Formatted
		}
		return FormatMoneyMinorUnits(v.AmountMinor, v.Currency)
	case map[string]any:
		if _, hasMinor := v["amount_minor"]; hasMinor {
			mv := decodeACFMoneyValue(v, "USD", nil)
			if mv.Formatted != "" {
				return mv.Formatted
			}
			return FormatMoneyMinorUnits(mv.AmountMinor, mv.Currency)
		}
		if hexStr, ok := v["hex"].(string); ok && hexStr != "" {
			return hexStr
		}
		if start, ok := v["start"].(string); ok {
			end, _ := v["end"].(string)
			if start != "" && end != "" {
				return start + " – " + end
			}
			return start
		}
		return ""
	default:
		return fmt.Sprint(v)
	}
}

func decodeACFMoneyValue(raw any, fallbackCurrency string, allowed []string) ACFMoneyValue {
	switch v := raw.(type) {
	case ACFMoneyValue:
		if v.Currency == "" {
			v.Currency = fallbackCurrency
		}
		if v.Formatted == "" {
			v.Formatted = FormatMoneyMinorUnits(v.AmountMinor, v.Currency)
		}
		return v
	case map[string]any:
		cur, _ := v["currency"].(string)
		if cur == "" {
			cur = fallbackCurrency
		}
		var minor int64
		switch m := v["amount_minor"].(type) {
		case int64:
			minor = m
		case int:
			minor = int64(m)
		case float64:
			minor = int64(m)
		case string:
			minor, _ = strconv.ParseInt(strings.TrimSpace(m), 10, 64)
		}
		disp, _ := v["formatted"].(string)
		if disp == "" {
			disp = FormatMoneyMinorUnits(minor, cur)
		}
		return ACFMoneyValue{AmountMinor: minor, Currency: strings.ToUpper(cur), Formatted: disp}
	default:
		mv, err := ParseMoneyMinorUnits(raw, fallbackCurrency, allowed)
		if err == nil {
			return mv
		}
		return ACFMoneyValue{Currency: fallbackCurrency, Formatted: FormatMoneyMinorUnits(0, fallbackCurrency)}
	}
}

func (p *Panel) renderInlineBoundFieldValueHTML(
	ctx context.Context,
	tid string,
	f ACFFieldSpec,
	val any,
	pathHref func(string) string,
	addTag func(string),
) string {
	if isACFValueEmpty(val) {
		return ""
	}
	switch f.Type {
	case ACFMoney:
		mv := decodeACFMoneyValue(val, f.CurrencyDefault, f.AllowedCurrencies)
		return html.EscapeString(mv.Formatted)
	case ACFRating:
		n, _ := toFloat(val)
		maxStars := f.RatingMax
		if maxStars <= 0 {
			maxStars = 5
		}
		return fmt.Sprintf(`<span class="wp-acf-rating" aria-label="Rated %.0f out of %d">%s</span>`,
			n, maxStars, strings.Repeat("★", max(0, min(int(n), maxStars))))
	case ACFIcon:
		iconName := Slugify(strOrEmpty(val))
		if iconName == "" {
			return ""
		}
		return `<span class="wp-acf-icon" aria-hidden="true">` + wpMenuSVG(iconName) + `</span>`
	case ACFColorToken:
		m, _ := val.(map[string]any)
		hexVal := strOrEmpty(val)
		tok := ""
		if m != nil {
			hexVal = strOrEmpty(m["hex"])
			tok = strOrEmpty(m["token"])
		}
		if !isHexColorString(hexVal) {
			return html.EscapeString(tok)
		}
		return fmt.Sprintf(`<span class="wp-acf-color-chip"><svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true"><rect width="14" height="14" rx="3" fill="%s"/></svg> <code>%s</code></span>`,
			html.EscapeString(hexVal), html.EscapeString(hexVal))
	case ACFImage:
		medID := strings.TrimSpace(strOrEmpty(val))
		if medID != "" {
			addTag("media:" + medID)
			return p.RenderResponsiveMediaPictureHTML(ctx, tid, medID, f.Label, "wp-bound-media-img")
		}
	case ACFRelationship, ACFPostObject:
		ids := decodeStringSlice(val)
		if len(ids) == 0 {
			if single := strings.TrimSpace(strOrEmpty(val)); single != "" {
				ids = []string{single}
			}
		}
		var links []string
		for _, id := range ids {
			addTag("post:" + id)
			if target, ok := p.lookupVisiblePublishedByID(tid, id, nil); ok {
				links = append(links, fmt.Sprintf(`<a href="%s">%s</a>`,
					html.EscapeString(pathHref(p.publicRelativePermalink(target))), html.EscapeString(target.Title)))
			}
		}
		return strings.Join(links, ", ")
	case ACFRichBlocks:
		blocks := decodeContentBlocksAny(val)
		return RenderBlocksHTML(blocks)
	}
	return html.EscapeString(formatBindingScalar(val))
}

func isHexColorString(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) != 4 && len(s) != 7 {
		return false
	}
	if s[0] != '#' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func decodeContentBlocksAny(val any) []ContentBlock {
	if b, ok := val.([]ContentBlock); ok {
		return b
	}
	maps := decodeSliceOfMaps(val)
	out := make([]ContentBlock, 0, len(maps))
	for _, m := range maps {
		out = append(out, ContentBlock{
			ID:   strOrEmpty(m["id"]),
			Type: strOrEmpty(m["type"]),
			Text: strOrEmpty(m["text"]),
			URL:  strOrEmpty(m["url"]),
			Alt:  strOrEmpty(m["alt"]),
		})
	}
	return out
}

// collectSingleEntrySurrogateKeys returns surgical V10 edge-cache surrogate keys for a public ContentItem,
// including author, featured media, assigned taxonomy terms, and related content items.
func (p *Panel) collectSingleEntrySurrogateKeys(tid string, item ContentItem) []string {
	tags := []string{"post:" + item.ID, "type:" + item.Type}
	if item.AuthorID != "" {
		tags = append(tags, "user:"+item.AuthorID)
	}
	if item.FeaturedMediaID != "" {
		tags = append(tags, "media:"+item.FeaturedMediaID)
	}
	for _, termID := range item.TermIDs {
		if strings.TrimSpace(termID) != "" {
			tags = append(tags, "term:"+strings.TrimSpace(termID))
		}
	}
	// Include outgoing and incoming RelationshipEdgeRecords so updating a related post invalidates this page!
	if p != nil && p.cms != nil {
		p.cms.mu.RLock()
		for _, edge := range p.cms.RelationshipEdges {
			if tid != "" && edge.TenantID != "" && edge.TenantID != tid {
				continue
			}
			if edge.SourceID == item.ID && edge.TargetID != "" && edge.TargetType != "user" && edge.TargetType != "term" && !strings.HasPrefix(edge.TargetType, "resource:") {
				tags = append(tags, "post:"+edge.TargetID)
			} else if edge.TargetID == item.ID && edge.SourceID != "" && edge.SourceType != "user" && edge.SourceType != "term" && !strings.HasPrefix(edge.SourceType, "resource:") {
				tags = append(tags, "post:"+edge.SourceID)
			}
		}
		p.cms.mu.RUnlock()
	}
	// Also inspect ACFRelationship / ACFPostObject / ACFImage / ACFGallery fields directly.
	groups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:   tid,
		PostType:   item.Type,
		PostStatus: string(item.Status),
		TermIDs:    item.TermIDs,
	})
	for _, fg := range groups {
		for _, f := range fg.Fields {
			val := item.Fields[f.Name]
			if isACFValueEmpty(val) {
				continue
			}
			switch f.Type {
			case ACFRelationship, ACFPostObject:
				for _, id := range decodeStringSlice(val) {
					tags = append(tags, "post:"+id)
				}
				if single := strings.TrimSpace(strOrEmpty(val)); single != "" && !strings.HasPrefix(single, "[") {
					tags = append(tags, "post:"+single)
				}
			case ACFImage, ACFFile:
				if mid := strings.TrimSpace(strOrEmpty(val)); mid != "" {
					tags = append(tags, "media:"+mid)
				}
			case ACFGallery:
				for _, mid := range decodeStringSlice(val) {
					tags = append(tags, "media:"+mid)
				}
			}
		}
	}
	return v10UniqueTags(tags)
}

// formatCustomPublicPermalink computes a CPT item's relative permalink honoring ct.RewritePattern & ct.Hierarchical.
func (p *Panel) formatCustomPublicPermalink(it ContentItem, ct ContentTypeSpec) string {
	if strings.TrimSpace(ct.RewritePattern) == "" && !ct.Hierarchical {
		if ct.RewriteSlug != "" {
			return "/" + ct.RewriteSlug + "/" + it.Slug
		}
		return "/" + it.Type + "/" + it.Slug
	}
	out := p.FormatContentTypePermalink("", it.TenantID, ct, it)
	if uIdx := strings.Index(out, "://"); uIdx >= 0 {
		if pIdx := strings.Index(out[uIdx+3:], "/"); pIdx >= 0 {
			out = out[uIdx+3+pIdx:]
		}
	}
	out = strings.TrimRight(out, "/")
	if out == "" {
		return "/" + it.Slug
	}
	return out
}

// resolvePublicCustomPermalink resolves custom multi-segment CPT RewritePattern URLs back to a published ContentItem.
func (p *Panel) resolvePublicCustomPermalink(tid, relPath string, pr *Principal) (ContentItem, bool) {
	cleanReq := "/" + strings.Trim(strings.TrimSpace(relPath), "/")
	if cleanReq == "/" {
		return ContentItem{}, false
	}
	for _, ct := range p.ContentTypes() {
		if ct.Slug == "post" || ct.Slug == "page" || !boolPtrOrTrue(ct.Public) || strings.TrimSpace(ct.RewritePattern) == "" {
			continue
		}
		for _, cand := range p.listVisiblePublishedContent(tid, ct.Slug, pr) {
			if strings.EqualFold(p.formatCustomPublicPermalink(cand, ct), cleanReq) {
				return cand, true
			}
		}
	}
	return ContentItem{}, false
}

// renderV11PublicFieldSectionHTML formats V11 custom field types for automatic PublicThemeBinding sections.
func (p *Panel) renderV11PublicFieldSectionHTML(ctx context.Context, tid string, item ContentItem, f ACFFieldSpec, val any, pathHref func(string) string) (string, bool) {
	switch f.Type {
	case ACFComputed:
		if f.Formula == "" {
			return "", false
		}
		cv, err := EvaluateComputedFormula(f.Formula, item.Fields)
		if err != nil || isACFValueEmpty(cv) {
			return "", false
		}
		return fmt.Sprintf(`<p class="wp-acf-binding"><strong>%s:</strong> %s</p>`,
			html.EscapeString(f.Label), html.EscapeString(formatBindingScalar(cv))), true
	case ACFMoney:
		mv := decodeACFMoneyValue(val, f.CurrencyDefault, f.AllowedCurrencies)
		return fmt.Sprintf(`<p class="wp-acf-binding"><strong>%s:</strong> %s</p>`,
			html.EscapeString(f.Label), html.EscapeString(mv.Formatted)), true
	case ACFRating:
		n, _ := toFloat(val)
		maxStars := f.RatingMax
		if maxStars <= 0 {
			maxStars = 5
		}
		stars := strings.Repeat("★", max(0, min(int(n), maxStars))) + strings.Repeat("☆", max(0, maxStars-int(n)))
		return fmt.Sprintf(`<p class="wp-acf-binding"><strong>%s:</strong> <span aria-label="%.0f of %d stars">%s</span></p>`,
			html.EscapeString(f.Label), n, maxStars, stars), true
	case ACFColorToken:
		inline := p.renderInlineBoundFieldValueHTML(ctx, tid, f, val, pathHref, func(string) {})
		if inline == "" {
			return "", false
		}
		return fmt.Sprintf(`<p class="wp-acf-binding"><strong>%s:</strong> %s</p>`, html.EscapeString(f.Label), inline), true
	case ACFIcon:
		iconName := Slugify(strOrEmpty(val))
		if iconName == "" {
			return "", false
		}
		return fmt.Sprintf(`<p class="wp-acf-binding"><strong>%s:</strong> <span class="wp-acf-icon" aria-hidden="true">%s</span> <code>%s</code></p>`,
			html.EscapeString(f.Label), wpMenuSVG(iconName), html.EscapeString(iconName)), true
	case ACFDateRange:
		m, _ := val.(map[string]any)
		if m == nil {
			return "", false
		}
		start, end := strOrEmpty(m["start"]), strOrEmpty(m["end"])
		if start == "" && end == "" {
			return "", false
		}
		return fmt.Sprintf(`<p class="wp-acf-binding"><strong>%s:</strong> %s &ndash; %s</p>`,
			html.EscapeString(f.Label), html.EscapeString(start), html.EscapeString(end)), true
	case ACFDuration:
		m, _ := val.(map[string]any)
		if iso, ok := m["iso8601"].(string); ok && iso != "" {
			return fmt.Sprintf(`<p class="wp-acf-binding"><strong>%s:</strong> <code>%s</code></p>`,
				html.EscapeString(f.Label), html.EscapeString(iso)), true
		}
		return fmt.Sprintf(`<p class="wp-acf-binding"><strong>%s:</strong> %s</p>`,
			html.EscapeString(f.Label), html.EscapeString(strOrEmpty(val))), true
	case ACFGeoPoint:
		m, _ := val.(map[string]any)
		if m == nil {
			return "", false
		}
		lat, _ := toFloat(m["lat"])
		lng, _ := toFloat(m["lng"])
		return fmt.Sprintf(`<p class="wp-acf-binding"><strong>%s:</strong> %.5f, %.5f</p>`,
			html.EscapeString(f.Label), lat, lng), true
	case ACFKeyValue:
		m, _ := val.(map[string]any)
		if len(m) == 0 {
			return "", false
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		fmt.Fprintf(&b, `<section class="wp-acf-binding"><h2 class="wp-acf-heading">%s</h2><dl>`, html.EscapeString(f.Label))
		for _, k := range keys {
			fmt.Fprintf(&b, `<div><dt><strong>%s</strong></dt><dd>%s</dd></div>`, html.EscapeString(k), html.EscapeString(strOrEmpty(m[k])))
		}
		b.WriteString(`</dl></section>`)
		return b.String(), true
	case ACFMatrixTable:
		m, _ := val.(map[string]any)
		if m == nil {
			return "", false
		}
		headers := decodeStringSlice(m["headers"])
		var rows [][]string
		if rawRows, ok := m["rows"].([]any); ok {
			for _, r := range rawRows {
				rows = append(rows, decodeStringSlice(r))
			}
		} else if strRows, ok := m["rows"].([][]string); ok {
			rows = strRows
		}
		if len(headers) == 0 && len(rows) == 0 {
			return "", false
		}
		var b strings.Builder
		fmt.Fprintf(&b, `<section class="wp-acf-binding"><h2 class="wp-acf-heading">%s</h2><table class="cms-table">`, html.EscapeString(f.Label))
		if len(headers) > 0 {
			b.WriteString(`<thead><tr>`)
			for _, h := range headers {
				fmt.Fprintf(&b, `<th scope="col">%s</th>`, html.EscapeString(h))
			}
			b.WriteString(`</tr></thead>`)
		}
		b.WriteString(`<tbody>`)
		for _, r := range rows {
			b.WriteString(`<tr>`)
			for _, c := range r {
				fmt.Fprintf(&b, `<td>%s</td>`, html.EscapeString(c))
			}
			b.WriteString(`</tr>`)
		}
		b.WriteString(`</tbody></table></section>`)
		return b.String(), true
	case ACFRichBlocks:
		blocks := decodeContentBlocksAny(val)
		if len(blocks) == 0 {
			return "", false
		}
		return fmt.Sprintf(`<section class="wp-acf-binding"><h2 class="wp-acf-heading">%s</h2>%s</section>`,
			html.EscapeString(f.Label), RenderBlocksHTML(blocks)), true
	case ACFImage:
		pic := p.RenderResponsiveMediaPictureHTML(ctx, tid, strOrEmpty(val), f.Label, "wp-bound-media-img")
		if pic == "" {
			return "", false
		}
		return fmt.Sprintf(`<figure class="wp-acf-binding">%s<figcaption>%s</figcaption></figure>`, pic, html.EscapeString(f.Label)), true
	case ACFGallery:
		ids := decodeStringSlice(val)
		if len(ids) == 0 {
			return "", false
		}
		var pics []string
		for _, id := range ids {
			if pic := p.RenderResponsiveMediaPictureHTML(ctx, tid, id, f.Label, "wp-bound-media-img"); pic != "" {
				pics = append(pics, pic)
			}
		}
		if len(pics) == 0 {
			return "", false
		}
		return fmt.Sprintf(`<section class="wp-acf-binding"><h2 class="wp-acf-heading">%s</h2><div class="cms-columns-2">%s</div></section>`,
			html.EscapeString(f.Label), strings.Join(pics, "")), true
	}
	return "", false
}

// serveFacetedPublicArchive executes ContentQuery with faceted aggregations, custom field filters,
// taxonomy filters, and SDSPA partial outlet extraction (`data-rg-sdspa-outlet="archive-results"`).
func (p *Panel) serveFacetedPublicArchive(
	w http.ResponseWriter,
	r *http.Request,
	tid string,
	pr *Principal,
	ct *ContentTypeSpec,
	tx *TaxonomySpec,
	fixedTerm *Term,
	archivePath string,
	heading, subtitle string,
	defaultPerPage int,
	pathHref func(string) string,
	renderDoc func(status int, pageTitle, extraHead, editType, editID, mainHTML string),
) {
	qParams := r.URL.Query()
	perPage := defaultPerPage
	if ct != nil && ct.ArchivePerPage > 0 && ct.ArchivePerPage <= 100 {
		perPage = ct.ArchivePerPage
	}
	if perPage <= 0 {
		perPage = 10
	}
	pageNum := parsePageInt(qParams.Get("page"), 1)
	searchQ := strings.TrimSpace(qParams.Get("q"))
	if searchQ == "" {
		searchQ = strings.TrimSpace(qParams.Get("s"))
	}

	cq := ContentQuery{
		TenantID: tid,
		Statuses: []ContentStatus{StatusPublished},
		Search:   searchQ,
		Page:     pageNum,
		PerPage:  perPage,
		Cursor:   strings.TrimSpace(qParams.Get("cursor")),
	}
	var taxClauses []TaxClause
	var metaClauses []MetaClause
	if ct != nil {
		cq.ContentTypes = []string{ct.Slug}
		cq.FacetFields = slices.Clone(ct.ArchiveFacetFields)
		for _, attTx := range p.TaxonomiesForContentType(ct.Slug) {
			cq.FacetTaxonomies = append(cq.FacetTaxonomies, attTx.Slug)
		}
	}
	if fixedTerm != nil && tx != nil {
		taxClauses = append(taxClauses, TaxClause{
			Taxonomy: tx.Slug,
			Terms:    []string{fixedTerm.ID},
			Field:    "id",
			Operator: "IN",
		})
	}

	// Dynamic query parameter filters: ?tax_<slug>=<term> & ?meta_<field>=<val> & ?min_<field>=<n> & ?max_<field>=<n>
	for key, vals := range qParams {
		if len(vals) == 0 || strings.TrimSpace(vals[0]) == "" {
			continue
		}
		v := strings.TrimSpace(vals[0])
		switch {
		case strings.HasPrefix(key, "tax_"):
			txSlug := Slugify(strings.TrimPrefix(key, "tax_"))
			if txSlug != "" {
				taxClauses = append(taxClauses, TaxClause{
					Taxonomy: txSlug,
					Terms:    strings.Split(v, ","),
					Field:    "slug",
					Operator: "IN",
				})
				if !slices.Contains(cq.FacetTaxonomies, txSlug) {
					cq.FacetTaxonomies = append(cq.FacetTaxonomies, txSlug)
				}
			}
		case strings.HasPrefix(key, "meta_"):
			fName := normalizeFieldName(strings.TrimPrefix(key, "meta_"))
			if fName != "" {
				metaClauses = append(metaClauses, MetaClause{Field: fName, Operator: "=", Value: v})
				if !slices.Contains(cq.FacetFields, fName) {
					cq.FacetFields = append(cq.FacetFields, fName)
				}
			}
		case strings.HasPrefix(key, "min_"):
			fName := normalizeFieldName(strings.TrimPrefix(key, "min_"))
			if fName != "" {
				metaClauses = append(metaClauses, MetaClause{Field: fName, Operator: ">=", Value: v, Type: "number"})
			}
		case strings.HasPrefix(key, "max_"):
			fName := normalizeFieldName(strings.TrimPrefix(key, "max_"))
			if fName != "" {
				metaClauses = append(metaClauses, MetaClause{Field: fName, Operator: "<=", Value: v, Type: "number"})
			}
		}
	}
	if len(taxClauses) > 0 {
		cq.TaxQuery = &TaxQueryGroup{Relation: "AND", Clauses: taxClauses}
	}
	if len(metaClauses) > 0 {
		cq.MetaQuery = &MetaQueryGroup{Relation: "AND", Clauses: metaClauses}
	}

	sortField := strings.TrimSpace(qParams.Get("sort"))
	sortDir := strings.ToLower(strings.TrimSpace(qParams.Get("dir")))
	if sortField == "" && ct != nil && ct.ArchiveSortField != "" {
		sortField = ct.ArchiveSortField
	}
	if sortDir == "" && ct != nil && ct.ArchiveSortDir != "" {
		sortDir = strings.ToLower(ct.ArchiveSortDir)
	}
	if sortDir != "asc" && sortDir != "desc" {
		sortDir = "desc"
	}
	if sortField != "" {
		isNumericSort := false
		if ct != nil {
			for _, fg := range p.MatchFieldGroups(FieldGroupMatchContext{TenantID: tid, PostType: ct.Slug}) {
				for _, f := range fg.Fields {
					if f.Name == sortField && (f.Type == ACFNumber || f.Type == ACFRange || f.Type == ACFMoney || f.Type == ACFRating) {
						isNumericSort = true
					}
				}
			}
		}
		cq.Sort = []ContentSortSpec{{Field: sortField, Desc: sortDir == "desc", Numeric: isNumericSort}}
	}

	qRes, err := p.ExecuteContentQuery(r.Context(), pr, cq)
	var items []ContentItem
	totalCount := 0
	if err == nil {
		canPrivate := pr != nil && (p.PrincipalHasCapability(pr, "read_private_posts") || p.PrincipalHasCapability(pr, "edit_others_posts"))
		for _, hIt := range qRes.Items {
			it := hIt.Item
			if it.Visibility == "private" && !canPrivate && (pr == nil || pr.ID != it.AuthorID) {
				continue
			}
			items = append(items, it)
		}
		totalCount = qRes.Total
	}

	// Build results outlet HTML
	var resultsBuf strings.Builder
	resultsBuf.WriteString(`<div id="rg-public-archive-results" data-rg-sdspa-outlet="archive-results">`)
	fmt.Fprintf(&resultsBuf, `<p class="wp-block-post-meta" role="status" aria-live="polite">%d matching entry(s)</p>`, totalCount)
	resultsBuf.WriteString(`<div class="wp-block-post-template">`)
	if len(items) == 0 {
		resultsBuf.WriteString(`<p>No published entries match the current filters.</p>`)
	}
	for _, post := range items {
		postHref := pathHref(p.publicRelativePermalink(post))
		words, mins := CountContentWords(post.Blocks)
		resultsBuf.WriteString(`<article class="wp-block-post-card">`)
		if post.FeaturedMediaID != "" {
			if pic := p.RenderResponsiveMediaPictureHTML(r.Context(), post.TenantID, post.FeaturedMediaID, post.Title, ""); pic != "" {
				resultsBuf.WriteString(pic)
			}
		}
		resultsBuf.WriteString(`<header>`)
		fmt.Fprintf(&resultsBuf, `<h2><a href="%s">%s</a></h2>`, html.EscapeString(postHref), html.EscapeString(post.Title))
		resultsBuf.WriteString(`<div class="wp-block-post-meta">`)
		pubDate := post.UpdatedAt
		if post.PublishedAt != nil {
			pubDate = *post.PublishedAt
		}
		fmt.Fprintf(&resultsBuf, `<time datetime="%s">%s</time>`, pubDate.UTC().Format("2006-01-02T15:04:05Z07:00"), pubDate.UTC().Format("January 2, 2006"))
		fmt.Fprintf(&resultsBuf, `<span>&middot; %d words (%d min read)</span>`, words, mins)
		resultsBuf.WriteString(`</div></header>`)
		if post.Excerpt != "" {
			fmt.Fprintf(&resultsBuf, `<p>%s</p>`, html.EscapeString(post.Excerpt))
		}
		fmt.Fprintf(&resultsBuf, `<footer><a href="%s">Read more<span class="screen-reader-text"> about %s</span> &rarr;</a></footer>`,
			html.EscapeString(postHref), html.EscapeString(post.Title))
		resultsBuf.WriteString(`</article>`)
	}
	resultsBuf.WriteString(`</div>`)
	if qRes.HasMore && qRes.NextCursor != "" {
		nextQ := r.URL.Query()
		nextQ.Set("cursor", qRes.NextCursor)
		fmt.Fprintf(&resultsBuf, `<nav class="wp-pagination wp-block-constrained" aria-label="Archive pagination"><a href="%s?%s">Load more &rarr;</a></nav>`,
			html.EscapeString(pathHref(archivePath)), html.EscapeString(nextQ.Encode()))
	}
	resultsBuf.WriteString(`</div>`)

	// SDSPA partial outlet fast path!
	if r.Header.Get(AdminSPAHeader) == "1" || strings.EqualFold(r.Header.Get("X-RawGo-Outlet"), "archive-results") {
		w.Header().Set(AdminSPAPartialHeader, "1")
		writeHTML(w, http.StatusOK, resultsBuf.String())
		return
	}

	// Full Archive Document with Faceted Filter Form
	var body strings.Builder
	body.WriteString(`<div class="wp-block-query-header">`)
	fmt.Fprintf(&body, `<h1 class="wp-block-query-title">%s</h1>`, html.EscapeString(heading))
	if subtitle != "" {
		fmt.Fprintf(&body, `<p class="wp-entry-excerpt">%s</p>`, html.EscapeString(subtitle))
	}
	fmt.Fprintf(&body, `<form class="wp-site-search-form" method="get" action="%s" data-rg-archive-facets="true">`, html.EscapeString(pathHref(archivePath)))
	fmt.Fprintf(&body, `<label class="screen-reader-text" for="wp-arch-q">Filter entries</label><input id="wp-arch-q" type="search" name="q" value="%s" placeholder="Filter %s...">`,
		html.EscapeString(searchQ), html.EscapeString(strings.ToLower(heading)))
	for fField, buckets := range qRes.Facets {
		if len(buckets) == 0 {
			continue
		}
		paramName := "meta_" + fField
		labelField := fField
		if strings.HasPrefix(fField, "field:") {
			labelField = strings.TrimPrefix(fField, "field:")
			paramName = "meta_" + labelField
		} else if strings.HasPrefix(fField, "tax:") {
			labelField = strings.TrimPrefix(fField, "tax:")
			paramName = "tax_" + labelField
		} else if strings.HasPrefix(fField, "taxonomy:") {
			labelField = strings.TrimPrefix(fField, "taxonomy:")
			paramName = "tax_" + labelField
		}
		curVal := qParams.Get(paramName)
		fmt.Fprintf(&body, `<label class="screen-reader-text" for="facet-%s">%s</label><select id="facet-%s" name="%s"><option value="">All %s</option>`,
			html.EscapeString(paramName), html.EscapeString(labelField), html.EscapeString(paramName), html.EscapeString(paramName), html.EscapeString(labelField))
		for _, bk := range buckets {
			sel := ""
			if curVal == bk.Value {
				sel = " selected"
			}
			fmt.Fprintf(&body, `<option value="%s"%s>%s (%d)</option>`,
				html.EscapeString(bk.Value), sel, html.EscapeString(bk.Label), bk.Count)
		}
		body.WriteString(`</select>`)
	}
	body.WriteString(`<button type="submit" class="wp-site-btn">Apply</button></form>`)
	body.WriteString(`</div>`)
	body.WriteString(resultsBuf.String())

	extraArchiveHead := ""
	if fixedTerm != nil && tx != nil && archivePath != "" {
		feedRSS := pathHref(strings.TrimRight(archivePath, "/") + "/feed.xml")
		feedJSON := pathHref(strings.TrimRight(archivePath, "/") + "/feed.json")
		extraArchiveHead = fmt.Sprintf(`<link rel="alternate" type="application/rss+xml" title="%s &raquo; Feed" href="%s"><link rel="alternate" type="application/feed+json" title="%s &raquo; JSON Feed" href="%s">`,
			html.EscapeString(fixedTerm.Name), html.EscapeString(feedRSS),
			html.EscapeString(fixedTerm.Name), html.EscapeString(feedJSON))
	}

	renderDoc(http.StatusOK, heading, extraArchiveHead, "", "", body.String())
}

// servePublicFormSubmissionRoute delegates GET/POST /forms/{slug} on PublicSiteHandler to servePublicContentFormBySlug.
func (p *Panel) servePublicFormSubmissionRoute(w http.ResponseWriter, r *http.Request, tid, formSlug string) {
	p.servePublicContentFormBySlug(w, r, tid, formSlug)
}
