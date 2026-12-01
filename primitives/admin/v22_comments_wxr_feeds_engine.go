package admin

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// CommentThreadNode represents a single approved comment in a hierarchical thread tree.
type CommentThreadNode struct {
	Comment  Comment
	Depth    int // 1-based depth (1 = top-level root comment)
	Children []*CommentThreadNode
}

// CommentThreadPage holds the resolved Discussion state, threaded & paginated roots, and reply context for a post.
type CommentThreadPage struct {
	Roots         []*CommentThreadNode
	TotalApproved int
	TotalRoots    int
	Page          int
	PerPage       int
	TotalPages    int
	CommentsOpen  bool
	MustLogIn     bool
	ReplyTarget   *Comment
	Discussion    DiscussionSettings
}

// IsPostCommentsOpen evaluates per-item CommentStatus, DefaultCommentStatus, and CloseCommentsForOldPosts.
func (p *Panel) IsPostCommentsOpen(tenantID string, item ContentItem) bool {
	if item.CommentStatus == "closed" {
		return false
	}
	dc := p.GetDiscussionSettings(tenantID)
	if item.CommentStatus == "" && dc.DefaultCommentStatus == "closed" {
		return false
	}
	if dc.CloseCommentsForOldPosts && dc.CloseCommentsDaysOld > 0 {
		refTime := item.CreatedAt
		if item.PublishedAt != nil && !item.PublishedAt.IsZero() {
			refTime = *item.PublishedAt
		}
		if !refTime.IsZero() && time.Since(refTime) > time.Duration(dc.CloseCommentsDaysOld)*24*time.Hour {
			return false
		}
	}
	return true
}

// clampCommentParentForDiscussion enforces Discussion -> ThreadComments and ThreadCommentsDepth
// when a new comment is submitted with a ParentID.
func (p *Panel) clampCommentParentForDiscussion(tenantID, contentID, requestedParentID string) string {
	pid := strings.TrimSpace(requestedParentID)
	if pid == "" {
		return ""
	}
	dc := p.GetDiscussionSettings(tenantID)
	if !dc.ThreadComments {
		return ""
	}
	maxDepth := max(2, min(10, dc.ThreadCommentsDepth))

	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()

	// Build ancestor chain from requestedParentID up to root: chain[0] = root (depth 1), chain[len-1] = requestedParent
	var chain []string
	visited := make(map[string]bool)
	cur := pid
	for cur != "" && !visited[cur] && len(chain) < 64 {
		visited[cur] = true
		cm, ok := p.cms.Comments[cur]
		if !ok || cm.ContentID != contentID {
			break
		}
		chain = append(chain, cm.ID)
		cur = strings.TrimSpace(cm.ParentID)
	}
	if len(chain) == 0 {
		return pid
	}
	slices.Reverse(chain)
	// A reply to chain[idx] will sit at depth (idx + 2).
	// To keep reply depth <= maxDepth, max allowed parent index is (maxDepth - 2).
	maxParentIdx := maxDepth - 2
	if maxParentIdx < 0 {
		return ""
	}
	if len(chain)-1 > maxParentIdx {
		return chain[maxParentIdx]
	}
	return chain[len(chain)-1]
}

// BuildCommentThreadPage constructs the nested comment tree and applies Discussion ordering, max depth, and pagination.
func (p *Panel) BuildCommentThreadPage(tenantID string, item ContentItem, pr *Principal, requestedPage int, replyToID string) CommentThreadPage {
	dc := p.GetDiscussionSettings(tenantID)
	approved := p.ListApprovedCommentsForContent(tenantID, item.ID)
	open := p.IsPostCommentsOpen(tenantID, item)
	mustLogIn := open && dc.CommentRegistration && (pr == nil || strings.TrimSpace(pr.ID) == "")

	byID := make(map[string]Comment, len(approved))
	for _, cm := range approved {
		byID[cm.ID] = cm
	}

	var roots []*CommentThreadNode
	if !dc.ThreadComments {
		ordered := slices.Clone(approved)
		if dc.CommentOrder == "desc" {
			slices.Reverse(ordered)
		}
		for _, cm := range ordered {
			cp := cm
			roots = append(roots, &CommentThreadNode{Comment: cp, Depth: 1})
		}
	} else {
		maxDepth := max(2, min(10, dc.ThreadCommentsDepth))
		nodes := make(map[string]*CommentThreadNode, len(approved))
		for _, cm := range approved {
			cp := cm
			nodes[cm.ID] = &CommentThreadNode{Comment: cp, Depth: 1}
		}

		// Resolve effective tree parent respecting maxDepth and guarding against cycles or missing unapproved parents.
		resolveParentNode := func(cm Comment) (*CommentThreadNode, int) {
			pid := strings.TrimSpace(cm.ParentID)
			if pid == "" {
				return nil, 1
			}
			var chain []*CommentThreadNode
			visited := map[string]bool{cm.ID: true}
			cur := pid
			for cur != "" && !visited[cur] && len(chain) < 64 {
				visited[cur] = true
				n, ok := nodes[cur]
				if !ok {
					break
				}
				chain = append(chain, n)
				cur = strings.TrimSpace(n.Comment.ParentID)
			}
			if len(chain) == 0 {
				return nil, 1
			}
			slices.Reverse(chain)
			// chain[0] is root (depth 1). Child depth is min(len(chain)+1, maxDepth).
			maxParentIdx := maxDepth - 2
			if maxParentIdx < 0 {
				return nil, 1
			}
			if len(chain)-1 > maxParentIdx {
				return chain[maxParentIdx], maxDepth
			}
			return chain[len(chain)-1], len(chain) + 1
		}

		for _, cm := range approved {
			node := nodes[cm.ID]
			parentNode, depth := resolveParentNode(cm)
			node.Depth = depth
			if parentNode == nil {
				roots = append(roots, node)
			} else {
				parentNode.Children = append(parentNode.Children, node)
			}
		}

		if dc.CommentOrder == "desc" {
			slices.Reverse(roots)
		}
	}

	totalRoots := len(roots)
	perPage := max(1, totalRoots)
	totalPages := 1
	page := 1
	pagedRoots := roots

	if dc.PageComments && dc.CommentsPerPage > 0 {
		perPage = dc.CommentsPerPage
		totalPages = max(1, (totalRoots+perPage-1)/perPage)
		if requestedPage > 0 {
			page = min(totalPages, max(1, requestedPage))
		} else if dc.DefaultCommentsPage == "newest" && dc.CommentOrder == "asc" {
			page = totalPages
		} else {
			page = 1
		}
		start := (page - 1) * perPage
		end := min(totalRoots, start+perPage)
		if start < totalRoots {
			pagedRoots = roots[start:end]
		} else {
			pagedRoots = nil
		}
	}

	var replyTarget *Comment
	if open && !mustLogIn && dc.ThreadComments && strings.TrimSpace(replyToID) != "" {
		if target, ok := byID[strings.TrimSpace(replyToID)]; ok {
			cp := target
			replyTarget = &cp
		}
	}

	return CommentThreadPage{
		Roots:         pagedRoots,
		TotalApproved: len(approved),
		TotalRoots:    totalRoots,
		Page:          page,
		PerPage:       perPage,
		TotalPages:    totalPages,
		CommentsOpen:  open,
		MustLogIn:     mustLogIn,
		ReplyTarget:   replyTarget,
		Discussion:    dc,
	}
}

// ---------------------------------------------------------------------------
// Per-Taxonomy, Per-Author & Comment Syndication Feeds (RSS 2.0 / Atom / JSON)
// ---------------------------------------------------------------------------

// ScopedFeedSpec describes a filtered syndication feed (category, tag, custom taxonomy, or author).
type ScopedFeedSpec struct {
	Title       string
	Description string
	HomeURL     string
	SelfRSSURL  string
	SelfAtomURL string
	SelfJSONURL string
	Items       []ContentItem
	UseExcerpt  bool
}

func (p *Panel) resolveTaxonomyBySlugOrBase(tenantID, seg string) (TaxonomySpec, string, bool) {
	want := Slugify(seg)
	if want == "" {
		return TaxonomySpec{}, "", false
	}
	perm := p.GetPermalinkSettings(tenantID)
	catBase := firstNonEmpty(Slugify(perm.CategoryBase), "category")
	tagBase := firstNonEmpty(Slugify(perm.TagBase), "tag")

	for _, tx := range p.Taxonomies() {
		if !boolPtrOrTrue(tx.Public) {
			continue
		}
		rew := tx.Slug
		if tx.RewriteSlug != "" {
			rew = tx.RewriteSlug
		}
		if tx.Slug == "category" && want == catBase {
			return tx, catBase, true
		}
		if tx.Slug == "tag" && (want == tagBase || want == "tag") {
			if want == "tag" {
				return tx, "tag", true
			}
			return tx, tagBase, true
		}
		if Slugify(tx.Slug) == want || Slugify(rew) == want {
			return tx, rew, true
		}
	}
	return TaxonomySpec{}, "", false
}

// ResolveTaxonomyFeedSpec builds a ScopedFeedSpec for `/{taxonomy}/{term}/feed(.xml|/atom.xml|/feed.json)`.
func (p *Panel) ResolveTaxonomyFeedSpec(siteURL, tenantID, taxOrBase, termSlug string) (ScopedFeedSpec, bool) {
	tx, rewriteSeg, ok := p.resolveTaxonomyBySlugOrBase(tenantID, taxOrBase)
	if !ok {
		return ScopedFeedSpec{}, false
	}
	wantTerm := Slugify(termSlug)
	var matchedTerm *Term
	for _, tm := range p.ListTerms(tenantID, tx.Slug) {
		if Slugify(tm.Slug) == wantTerm {
			cp := tm
			matchedTerm = &cp
			break
		}
	}
	if matchedTerm == nil {
		return ScopedFeedSpec{}, false
	}

	// Collect matching term ID + descendant term IDs for hierarchical taxonomies (like WordPress category feeds!).
	targetTermIDs := map[string]bool{matchedTerm.ID: true}
	if tx.Hierarchical {
		allTxTerms := p.ListTerms(tenantID, tx.Slug)
		changed := true
		for changed {
			changed = false
			for _, tm := range allTxTerms {
				if tm.ParentID != "" && targetTermIDs[tm.ParentID] && !targetTermIDs[tm.ID] {
					targetTermIDs[tm.ID] = true
					changed = true
				}
			}
		}
	}

	rd := p.GetReadingSettings(tenantID)
	limit := max(1, rd.PostsPerRSS)
	var matched []ContentItem
	for _, it := range p.listPublicDeliverableContent(tenantID, "", "") {
		if it.Type == "page" {
			continue
		}
		for _, tidRef := range it.TermIDs {
			if targetTermIDs[tidRef] {
				matched = append(matched, it)
				break
			}
		}
	}
	sortFeedItemsChronologically(matched)
	if len(matched) > limit {
		matched = matched[:limit]
	}

	base := normalizeSiteBaseURL(siteURL)
	siteTitle, tagline := p.resolveSiteIdentity(tenantID)
	desc := strings.TrimSpace(matchedTerm.Description)
	if desc == "" {
		desc = tagline
	}
	archURL := fmt.Sprintf("%s/%s/%s", base, url.PathEscape(rewriteSeg), url.PathEscape(matchedTerm.Slug))
	return ScopedFeedSpec{
		Title:       fmt.Sprintf("%s – %s", matchedTerm.Name, siteTitle),
		Description: desc,
		HomeURL:     archURL,
		SelfRSSURL:  archURL + "/feed.xml",
		SelfAtomURL: archURL + "/atom.xml",
		SelfJSONURL: archURL + "/feed.json",
		Items:       matched,
		UseExcerpt:  rd.RSSUseExcerpt,
	}, true
}

// ResolveAuthorFeedSpec builds a ScopedFeedSpec for `/author/{nicename}/feed(.xml|/atom.xml|/feed.json)`.
func (p *Panel) ResolveAuthorFeedSpec(siteURL, tenantID, authorKey string) (ScopedFeedSpec, bool) {
	key := strings.TrimSpace(authorKey)
	if key == "" {
		return ScopedFeedSpec{}, false
	}
	var authorPtr *UserAccount
	authorLabel := key
	canonicalAuthorSlug := Slugify(key)
	if resolved, ok := p.ResolveAuthorArchiveUser(tenantID, key); ok {
		cp := resolved
		authorPtr = &cp
		authorLabel = firstNonEmpty(cp.DisplayName, cp.Username)
		canonicalAuthorSlug = firstNonEmpty(Slugify(cp.Username), Slugify(key))
	}

	rd := p.GetReadingSettings(tenantID)
	limit := max(1, rd.PostsPerRSS)
	var matched []ContentItem
	for _, it := range p.listPublicDeliverableContent(tenantID, "post", "") {
		matchesAuthor := it.AuthorID == key || Slugify(it.AuthorID) == Slugify(key)
		if !matchesAuthor && authorPtr != nil {
			matchesAuthor = it.AuthorID == authorPtr.ID || strings.EqualFold(it.AuthorID, authorPtr.Username) || Slugify(it.AuthorName) == Slugify(authorPtr.DisplayName)
		}
		if matchesAuthor {
			matched = append(matched, it)
			if authorPtr == nil && it.AuthorName != "" {
				authorLabel = it.AuthorName
			}
		}
	}
	if authorPtr == nil && len(matched) == 0 {
		return ScopedFeedSpec{}, false
	}

	sortFeedItemsChronologically(matched)
	if len(matched) > limit {
		matched = matched[:limit]
	}

	base := normalizeSiteBaseURL(siteURL)
	siteTitle, tagline := p.resolveSiteIdentity(tenantID)
	desc := tagline
	if authorPtr != nil && strings.TrimSpace(authorPtr.Bio) != "" {
		desc = strings.TrimSpace(authorPtr.Bio)
	}
	archURL := fmt.Sprintf("%s/author/%s", base, url.PathEscape(canonicalAuthorSlug))
	return ScopedFeedSpec{
		Title:       fmt.Sprintf("%s – %s", authorLabel, siteTitle),
		Description: desc,
		HomeURL:     archURL,
		SelfRSSURL:  archURL + "/feed.xml",
		SelfAtomURL: archURL + "/atom.xml",
		SelfJSONURL: archURL + "/feed.json",
		Items:       matched,
		UseExcerpt:  rd.RSSUseExcerpt,
	}, true
}

func sortFeedItemsChronologically(items []ContentItem) {
	sort.SliceStable(items, func(i, j int) bool {
		ti := PostEffectivePublishTime(items[i])
		tj := PostEffectivePublishTime(items[j])
		if ti.Equal(tj) {
			return items[i].ID < items[j].ID
		}
		return ti.After(tj)
	})
}

// RenderScopedRSS20Feed serializes a ScopedFeedSpec into RSS 2.0 XML.
func (p *Panel) RenderScopedRSS20Feed(siteURL, tenantID string, spec ScopedFeedSpec) string {
	base := normalizeSiteBaseURL(siteURL)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom">` + "\n  <channel>\n")
	fmt.Fprintf(&b, "    <title>%s</title>\n", xmlEscape(spec.Title))
	fmt.Fprintf(&b, "    <link>%s</link>\n", xmlEscape(spec.HomeURL))
	fmt.Fprintf(&b, "    <description>%s</description>\n", xmlEscape(spec.Description))
	fmt.Fprintf(&b, "    <atom:link href=%q rel=\"self\" type=\"application/rss+xml\"/>\n", xmlEscape(spec.SelfRSSURL))
	for _, it := range spec.Items {
		pubTime := PostEffectivePublishTime(it)
		link := p.ContentPermalinkURL(base, tenantID, it)
		b.WriteString("    <item>\n")
		fmt.Fprintf(&b, "      <title>%s</title>\n", xmlEscape(it.Title))
		fmt.Fprintf(&b, "      <link>%s</link>\n", xmlEscape(link))
		fmt.Fprintf(&b, "      <guid isPermaLink=\"true\">%s</guid>\n", xmlEscape(link))
		fmt.Fprintf(&b, "      <pubDate>%s</pubDate>\n", pubTime.UTC().Format(time.RFC1123Z))
		desc := it.Excerpt
		if spec.UseExcerpt {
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

// RenderScopedAtom10Feed serializes a ScopedFeedSpec into Atom 1.0 XML.
func (p *Panel) RenderScopedAtom10Feed(siteURL, tenantID string, spec ScopedFeedSpec) string {
	base := normalizeSiteBaseURL(siteURL)
	updated := time.Now().UTC()
	if len(spec.Items) > 0 {
		updated = spec.Items[0].UpdatedAt.UTC()
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<feed xmlns="http://www.w3.org/2005/Atom">` + "\n")
	fmt.Fprintf(&b, "  <title>%s</title>\n", xmlEscape(spec.Title))
	fmt.Fprintf(&b, "  <subtitle>%s</subtitle>\n", xmlEscape(spec.Description))
	fmt.Fprintf(&b, "  <id>%s</id>\n", xmlEscape(spec.HomeURL))
	fmt.Fprintf(&b, "  <link href=%q rel=\"alternate\"/>\n", xmlEscape(spec.HomeURL))
	fmt.Fprintf(&b, "  <link href=%q rel=\"self\"/>\n", xmlEscape(spec.SelfAtomURL))
	fmt.Fprintf(&b, "  <updated>%s</updated>\n", updated.Format(time.RFC3339))
	for _, it := range spec.Items {
		link := p.ContentPermalinkURL(base, tenantID, it)
		b.WriteString("  <entry>\n")
		fmt.Fprintf(&b, "    <title>%s</title>\n", xmlEscape(it.Title))
		fmt.Fprintf(&b, "    <id>%s</id>\n", xmlEscape(link))
		fmt.Fprintf(&b, "    <link href=%q/>\n", xmlEscape(link))
		fmt.Fprintf(&b, "    <updated>%s</updated>\n", it.UpdatedAt.UTC().Format(time.RFC3339))
		if summary := FeedSummaryForItem(it); summary != "" {
			fmt.Fprintf(&b, "    <summary>%s</summary>\n", xmlEscape(summary))
		}
		if !spec.UseExcerpt {
			fmt.Fprintf(&b, "    <content type=\"html\">%s</content>\n", xmlEscape(it.RenderedHTML))
		}
		b.WriteString("  </entry>\n")
	}
	b.WriteString("</feed>\n")
	return b.String()
}

// RenderScopedJSONFeed11 serializes a ScopedFeedSpec into JSON Feed v1.1 bytes.
func (p *Panel) RenderScopedJSONFeed11(siteURL, tenantID string, spec ScopedFeedSpec) ([]byte, error) {
	base := normalizeSiteBaseURL(siteURL)
	type jfItem struct {
		ID            string `json:"id"`
		URL           string `json:"url"`
		Title         string `json:"title"`
		Summary       string `json:"summary,omitempty"`
		ContentHTML   string `json:"content_html,omitempty"`
		DatePublished string `json:"date_published"`
		DateModified  string `json:"date_modified"`
	}
	outItems := make([]jfItem, 0, len(spec.Items))
	for _, it := range spec.Items {
		pub := PostEffectivePublishTime(it)
		link := p.ContentPermalinkURL(base, tenantID, it)
		contentHTML := it.RenderedHTML
		if spec.UseExcerpt {
			contentHTML = ""
		}
		outItems = append(outItems, jfItem{
			ID:            it.ID,
			URL:           link,
			Title:         it.Title,
			Summary:       FeedSummaryForItem(it),
			ContentHTML:   contentHTML,
			DatePublished: pub.Format(time.RFC3339),
			DateModified:  it.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	doc := map[string]any{
		"version":       "https://jsonfeed.org/version/1.1",
		"title":         spec.Title,
		"home_page_url": spec.HomeURL,
		"feed_url":      spec.SelfJSONURL,
		"description":   spec.Description,
		"items":         outItems,
	}
	return json.MarshalIndent(doc, "", "  ")
}

// RenderCommentsRSS20Feed renders an RSS 2.0 feed of approved comments either sitewide (`postSlug == ""`)
// or scoped to a single published post (`postSlug != ""`).
func (p *Panel) RenderCommentsRSS20Feed(siteURL, tenantID, postSlug string) (string, bool) {
	base := normalizeSiteBaseURL(siteURL)
	siteTitle, _ := p.resolveSiteIdentity(tenantID)
	rd := p.GetReadingSettings(tenantID)
	limit := max(1, rd.PostsPerRSS)

	var comments []Comment
	var feedTitle, homeLink, selfLink string
	postByID := make(map[string]ContentItem)
	for _, it := range p.listPublicDeliverableContent(tenantID, "post", "") {
		postByID[it.ID] = it
	}

	if strings.TrimSpace(postSlug) != "" {
		var targetPost *ContentItem
		want := Slugify(postSlug)
		for _, it := range postByID {
			if Slugify(it.Slug) == want {
				cp := it
				targetPost = &cp
				break
			}
		}
		if targetPost == nil {
			return "", false
		}
		comments = p.ListApprovedCommentsForContent(tenantID, targetPost.ID)
		slices.Reverse(comments)
		feedTitle = fmt.Sprintf("Comments on: %s – %s", targetPost.Title, siteTitle)
		homeLink = p.ContentPermalinkURL(base, tenantID, *targetPost)
		selfLink = fmt.Sprintf("%s/posts/%s/feed.xml", base, url.PathEscape(targetPost.Slug))
	} else {
		p.cms.mu.RLock()
		for _, cm := range p.cms.Comments {
			if cm.Status != "approved" {
				continue
			}
			if tenantID != "" && cm.TenantID != "" && cm.TenantID != tenantID {
				continue
			}
			if _, ok := postByID[cm.ContentID]; !ok {
				continue
			}
			cp := cm
			cp.AuthorEmail = ""
			cp.AuthorIP = ""
			comments = append(comments, cp)
		}
		p.cms.mu.RUnlock()
		sort.Slice(comments, func(i, j int) bool {
			return comments[i].CreatedAt.After(comments[j].CreatedAt)
		})
		feedTitle = fmt.Sprintf("Comments for %s", siteTitle)
		homeLink = base
		selfLink = base + "/comments/feed.xml"
	}

	if len(comments) > limit {
		comments = comments[:limit]
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom">` + "\n  <channel>\n")
	fmt.Fprintf(&b, "    <title>%s</title>\n", xmlEscape(feedTitle))
	fmt.Fprintf(&b, "    <link>%s</link>\n", xmlEscape(homeLink))
	fmt.Fprintf(&b, "    <description>Recent approved comments</description>\n")
	fmt.Fprintf(&b, "    <atom:link href=%q rel=\"self\" type=\"application/rss+xml\"/>\n", xmlEscape(selfLink))
	for _, cm := range comments {
		post := postByID[cm.ContentID]
		link := p.ContentPermalinkURL(base, tenantID, post) + "#comment-" + url.PathEscape(cm.ID)
		b.WriteString("    <item>\n")
		fmt.Fprintf(&b, "      <title>Comment on %s by %s</title>\n", xmlEscape(post.Title), xmlEscape(cm.AuthorName))
		fmt.Fprintf(&b, "      <link>%s</link>\n", xmlEscape(link))
		fmt.Fprintf(&b, "      <guid isPermaLink=\"false\">%s</guid>\n", xmlEscape(cm.ID))
		fmt.Fprintf(&b, "      <pubDate>%s</pubDate>\n", cm.CreatedAt.UTC().Format(time.RFC1123Z))
		fmt.Fprintf(&b, "      <description>%s</description>\n", xmlEscape(cm.Body))
		b.WriteString("    </item>\n")
	}
	b.WriteString("  </channel>\n</rss>\n")
	return b.String(), true
}

// ---------------------------------------------------------------------------
// Safe Server-Rendered Search Highlighting & Contextual Snippet Extraction
// ---------------------------------------------------------------------------

func uniqueSearchTokens(query string) []string {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	add := func(tok string) {
		low := strings.ToLower(strings.TrimSpace(tok))
		if low != "" && !seen[low] {
			seen[low] = true
			out = append(out, low)
		}
	}
	add(q)
	for _, part := range strings.Fields(q) {
		if utf8.RuneCountInString(part) >= 2 {
			add(part)
		}
	}
	// Longer matches first so full phrases match before single words.
	sort.SliceStable(out, func(i, j int) bool {
		return len(out[i]) > len(out[j])
	})
	return out
}

// HighlightSearchTextHTML escapes plainText and wraps case-insensitive matches of query tokens in `<mark class="wp-search-highlight">`.
func HighlightSearchTextHTML(plainText, query string) string {
	tokens := uniqueSearchTokens(query)
	if len(tokens) == 0 || plainText == "" {
		return html.EscapeString(plainText)
	}
	lowText := strings.ToLower(plainText)
	// Only highlight safely when byte offsets align between plainText and strings.ToLower(plainText).
	if len(lowText) != len(plainText) {
		return html.EscapeString(plainText)
	}

	type span struct{ start, end int }
	var spans []span
	pos := 0
	for pos < len(lowText) {
		bestStart := -1
		bestLen := 0
		for _, tok := range tokens {
			idx := strings.Index(lowText[pos:], tok)
			if idx >= 0 {
				abs := pos + idx
				if bestStart == -1 || abs < bestStart || (abs == bestStart && len(tok) > bestLen) {
					bestStart = abs
					bestLen = len(tok)
				}
			}
		}
		if bestStart == -1 || bestLen <= 0 {
			break
		}
		spans = append(spans, span{start: bestStart, end: bestStart + bestLen})
		pos = bestStart + bestLen
	}
	if len(spans) == 0 {
		return html.EscapeString(plainText)
	}

	var b strings.Builder
	cursor := 0
	for _, sp := range spans {
		if sp.start > cursor {
			b.WriteString(html.EscapeString(plainText[cursor:sp.start]))
		}
		b.WriteString(`<mark class="wp-search-highlight">`)
		b.WriteString(html.EscapeString(plainText[sp.start:sp.end]))
		b.WriteString(`</mark>`)
		cursor = sp.end
	}
	if cursor < len(plainText) {
		b.WriteString(html.EscapeString(plainText[cursor:]))
	}
	return b.String()
}

// BuildHighlightedSearchSnippetHTML extracts a plain-text excerpt around the first matched query term
// across item.Excerpt, item.Blocks, and stripped item.RenderedHTML, returning safe HTML with `<mark>` highlights.
func BuildHighlightedSearchSnippetHTML(item ContentItem, query string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 240
	}
	var parts []string
	if ex := strings.TrimSpace(item.Excerpt); ex != "" {
		parts = append(parts, ex)
	}
	for _, blk := range item.Blocks {
		if t := strings.TrimSpace(blk.Text); t != "" {
			parts = append(parts, t)
		}
		for _, li := range blk.Items {
			if lt := strings.TrimSpace(li); lt != "" {
				parts = append(parts, lt)
			}
		}
	}
	if len(parts) == 0 && item.RenderedHTML != "" {
		stripped := strings.TrimSpace(html.UnescapeString(wxrStripTagsRe.ReplaceAllString(item.RenderedHTML, " ")))
		if stripped != "" {
			parts = append(parts, stripped)
		}
	}
	corpus := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	if corpus == "" {
		return ""
	}

	runes := []rune(corpus)
	if len(runes) <= maxRunes {
		return HighlightSearchTextHTML(corpus, query)
	}

	tokens := uniqueSearchTokens(query)
	lowCorpus := strings.ToLower(corpus)
	matchRuneIdx := 0
	for _, tok := range tokens {
		if byteIdx := strings.Index(lowCorpus, tok); byteIdx >= 0 && byteIdx <= len(corpus) {
			matchRuneIdx = utf8.RuneCountInString(corpus[:byteIdx])
			break
		}
	}

	half := maxRunes / 2
	start := max(0, matchRuneIdx-half)
	if start+maxRunes > len(runes) {
		start = max(0, len(runes)-maxRunes)
	}
	end := min(len(runes), start+maxRunes)
	window := strings.TrimSpace(string(runes[start:end]))
	prefix, suffix := "", ""
	if start > 0 {
		prefix = "… "
	}
	if end < len(runes) {
		suffix = " …"
	}
	return prefix + HighlightSearchTextHTML(window, query) + suffix
}
