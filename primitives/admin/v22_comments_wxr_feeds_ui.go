package admin

import (
	"crypto/sha256"
	"fmt"
	"html"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// RenderCommenterAvatarSVGHTML generates a deterministic, strict-CSP-clean 40x40 inline SVG avatar
// honoring Discussion -> AvatarDefault (`mystery`, `identicon`, `blank`, or monogram badge) with zero external requests.
func RenderCommenterAvatarSVGHTML(authorName, avatarDefault string) string {
	mode := strings.ToLower(strings.TrimSpace(avatarDefault))
	if mode == "blank" {
		return `<span class="wp-comment-avatar" aria-hidden="true"><svg width="40" height="40" viewBox="0 0 40 40" aria-hidden="true" focusable="false"><rect width="40" height="40" rx="20" fill="#f0f0f1"/></svg></span>`
	}

	palette := [6]string{"#2271b1", "#135e96", "#3858e9", "#007017", "#8c5300", "#6c2eb9"}
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(authorName))))
	fg := palette[int(sum[0])%len(palette)]

	if mode == "identicon" || mode == "wavatar" || mode == "monsterid" || mode == "retro" {
		var rects strings.Builder
		rects.WriteString(`<rect width="40" height="40" rx="6" fill="#f0f0f1"/>`)
		// 5x5 horizontally symmetric grid (cell size 6px, 5px outer margin)
		for row := 0; row < 5; row++ {
			for col := 0; col < 3; col++ {
				bitIdx := row*3 + col
				byteVal := sum[1+(bitIdx/8)]
				on := (byteVal>>(bitIdx%8))&1 == 1
				if !on {
					continue
				}
				x1 := 5 + col*6
				y := 5 + row*6
				fmt.Fprintf(&rects, `<rect x="%d" y="%d" width="6" height="6" fill="%s"/>`, x1, y, fg)
				if col < 2 {
					x2 := 5 + (4-col)*6
					fmt.Fprintf(&rects, `<rect x="%d" y="%d" width="6" height="6" fill="%s"/>`, x2, y, fg)
				}
			}
		}
		return `<span class="wp-comment-avatar" aria-hidden="true"><svg width="40" height="40" viewBox="0 0 40 40" aria-hidden="true" focusable="false">` + rects.String() + `</svg></span>`
	}

	// Default `mystery` silhouette (WordPress Mystery Person)
	return fmt.Sprintf(`<span class="wp-comment-avatar" aria-hidden="true"><svg width="40" height="40" viewBox="0 0 40 40" aria-hidden="true" focusable="false"><circle cx="20" cy="20" r="20" fill="%s"/><circle cx="20" cy="15" r="6.5" fill="#ffffff"/><path d="M8.5 34.5c1.8-5.8 6.2-9 11.5-9s9.7 3.2 11.5 9" fill="#ffffff"/></svg></span>`, fg)
}

func (p *Panel) renderPublicThreadedCommentsSectionHTML(
	r *http.Request,
	tid string,
	pr *Principal,
	rawItem ContentItem,
	pathHref func(string) string,
) string {
	rawCPage := 0
	if cpStr := strings.TrimSpace(r.URL.Query().Get("cpage")); cpStr != "" {
		if n, err := strconv.Atoi(cpStr); err == nil && n > 0 {
			rawCPage = n
		}
	}
	replyToID := strings.TrimSpace(r.URL.Query().Get("replytocom"))
	threadPage := p.BuildCommentThreadPage(tid, rawItem, pr, rawCPage, replyToID)

	// If comments are closed AND there are zero approved comments, omit the comments section cleanly (WordPress standard).
	if !threadPage.CommentsOpen && threadPage.TotalApproved == 0 {
		return ""
	}

	postPath := pathHref("/posts/" + rawItem.Slug)
	dc := threadPage.Discussion

	var b strings.Builder
	b.WriteString(`<section id="comments" class="wp-comments-area">`)
	if cmtState := r.URL.Query().Get("cmt_status"); cmtState == "pending" {
		b.WriteString(`<div class="wp-notice-banner" role="status">Your comment is awaiting moderation.</div>`)
	} else if cmtState == "approved" {
		b.WriteString(`<div class="wp-notice-banner" role="status">Comment published.</div>`)
	}
	if cmtErr := strings.TrimSpace(r.URL.Query().Get("cmt_err")); cmtErr != "" {
		fmt.Fprintf(&b, `<div class="wp-notice-banner" role="alert">%s</div>`, html.EscapeString(cmtErr))
	}

	fmt.Fprintf(&b, `<h2 class="comments-title">%d Response(s)</h2>`, threadPage.TotalApproved)

	if len(threadPage.Roots) > 0 {
		var renderNodes func(nodes []*CommentThreadNode, listClass string)
		renderNodes = func(nodes []*CommentThreadNode, listClass string) {
			fmt.Fprintf(&b, `<ol class="%s">`, listClass)
			for _, n := range nodes {
				cm := n.Comment
				cls := fmt.Sprintf("wp-comment-item depth-%d", n.Depth)
				if cm.ParentID != "" || n.Depth > 1 {
					cls += " wp-comment-reply"
				}
				fmt.Fprintf(&b, `<li id="comment-%s" class="%s"><article class="comment-body"><header class="comment-meta">`,
					html.EscapeString(cm.ID), cls)
				if dc.ShowAvatars {
					b.WriteString(RenderCommenterAvatarSVGHTML(cm.AuthorName, dc.AvatarDefault))
				}
				b.WriteString(`<div class="comment-author-vcard">`)
				if cm.AuthorURL != "" && IsSafeHrefOrSrc(cm.AuthorURL) {
					fmt.Fprintf(&b, `<strong class="fn"><a href="%s" rel="external nofollow ugc">%s</a></strong>`,
						html.EscapeString(cm.AuthorURL), html.EscapeString(cm.AuthorName))
				} else {
					fmt.Fprintf(&b, `<strong class="fn">%s</strong>`, html.EscapeString(cm.AuthorName))
				}
				fmt.Fprintf(&b, ` <span class="wp-block-post-meta"><a class="comment-permalink" href="%s#comment-%s"><time datetime="%s">%s</time></a></span>`,
					html.EscapeString(postPath), html.EscapeString(cm.ID),
					cm.CreatedAt.UTC().Format(time.RFC3339),
					cm.CreatedAt.UTC().Format("Jan 2, 2006"))
				b.WriteString(`</div></header>`)

				if cm.RenderedHTML != "" {
					b.WriteString(`<div class="comment-content">` + cm.RenderedHTML + `</div>`)
				} else {
					fmt.Fprintf(&b, `<div class="comment-content"><p>%s</p></div>`, html.EscapeString(cm.Body))
				}

				if threadPage.CommentsOpen && dc.ThreadComments && n.Depth < max(2, dc.ThreadCommentsDepth) {
					replyHref := fmt.Sprintf("%s?replytocom=%s#respond", postPath, url.QueryEscape(cm.ID))
					fmt.Fprintf(&b, `<div class="reply"><a class="comment-reply-link" rel="nofollow" href="%s">Reply<span class="screen-reader-text"> to %s</span></a></div>`,
						html.EscapeString(replyHref), html.EscapeString(cm.AuthorName))
				}
				b.WriteString(`</article>`)
				if len(n.Children) > 0 {
					renderNodes(n.Children, "children")
				}
				b.WriteString(`</li>`)
			}
			b.WriteString(`</ol>`)
		}
		renderNodes(threadPage.Roots, "wp-comment-list")

		if threadPage.TotalPages > 1 {
			b.WriteString(`<nav class="navigation comment-navigation wp-pagination" aria-label="Comments pagination">`)
			if threadPage.Page > 1 {
				fmt.Fprintf(&b, `<a class="prev page-numbers" href="%s?cpage=%d#comments">&larr; Older Comments</a>`,
					html.EscapeString(postPath), threadPage.Page-1)
			} else {
				b.WriteString(`<span></span>`)
			}
			b.WriteString(`<span class="wp-page-links">`)
			for pNum := 1; pNum <= threadPage.TotalPages; pNum++ {
				if pNum == threadPage.Page {
					fmt.Fprintf(&b, `<span class="page-numbers current" aria-current="page">%d</span> `, pNum)
				} else {
					fmt.Fprintf(&b, `<a class="page-numbers" href="%s?cpage=%d#comments"><span class="screen-reader-text">Comments page </span>%d</a> `,
						html.EscapeString(postPath), pNum, pNum)
				}
			}
			b.WriteString(`</span>`)
			if threadPage.Page < threadPage.TotalPages {
				fmt.Fprintf(&b, `<a class="next page-numbers" href="%s?cpage=%d#comments">Newer Comments &rarr;</a>`,
					html.EscapeString(postPath), threadPage.Page+1)
			} else {
				b.WriteString(`<span></span>`)
			}
			b.WriteString(`</nav>`)
		}
	}

	if !threadPage.CommentsOpen {
		b.WriteString(`<p class="no-comments">Comments are closed.</p></section>`)
		return b.String()
	}

	if threadPage.MustLogIn {
		loginHref := fmt.Sprintf("%s/login?redirect_to=%s", p.prefix, url.QueryEscape(postPath+"#respond"))
		fmt.Fprintf(&b, `<div id="respond" class="comment-respond"><p class="must-log-in">You must be <a href="%s">logged in</a> to post a comment.</p></div></section>`,
			html.EscapeString(loginHref))
		return b.String()
	}

	defaultName, defaultEmail, defaultURL := "", "", ""
	hasConsentCookie := false
	if pr != nil {
		defaultName = pr.Name
		defaultEmail = pr.Email
	} else {
		if ck, err := r.Cookie("rg_comment_author"); err == nil && ck != nil {
			if dec, uErr := url.QueryUnescape(ck.Value); uErr == nil {
				defaultName = dec
				hasConsentCookie = true
			}
		}
		if ck, err := r.Cookie("rg_comment_email"); err == nil && ck != nil {
			if dec, uErr := url.QueryUnescape(ck.Value); uErr == nil {
				defaultEmail = dec
			}
		}
		if ck, err := r.Cookie("rg_comment_url"); err == nil && ck != nil {
			if dec, uErr := url.QueryUnescape(ck.Value); uErr == nil {
				defaultURL = dec
			}
		}
	}

	csrfHiddenHTML := publicCSRFHiddenHTMLFromRequest(r)
	fmt.Fprintf(&b, `<form id="respond" class="wp-comment-form" method="post" action="%s" aria-labelledby="reply-title">%s`,
		html.EscapeString(pathHref("/posts/"+rawItem.Slug+"/comments")), csrfHiddenHTML)
	fmt.Fprintf(&b, `<input type="hidden" name="comment_post_ID" value="%s">`, html.EscapeString(rawItem.ID))

	if threadPage.ReplyTarget != nil {
		fmt.Fprintf(&b, `<input type="hidden" name="parent_id" value="%s">`, html.EscapeString(threadPage.ReplyTarget.ID))
		fmt.Fprintf(&b, `<h3 id="reply-title" class="comment-reply-title">Leave a Reply to %s <small><a id="cancel-comment-reply-link" rel="nofollow" href="%s#respond">Cancel reply</a></small></h3>`,
			html.EscapeString(threadPage.ReplyTarget.AuthorName), html.EscapeString(postPath))
	} else {
		b.WriteString(`<h3 id="reply-title" class="comment-reply-title">Leave a Reply</h3>`)
	}

	b.WriteString(`<div class="screen-reader-text" aria-hidden="true"><label for="cmt-hp">Leave this field empty</label><input id="cmt-hp" type="text" name="_hp_url" tabindex="-1" autocomplete="off"></div>`)

	reqAttr := ""
	reqStar := ""
	if dc.RequireNameEmail {
		reqAttr = " required"
		reqStar = ` <span aria-hidden="true">*</span>`
	}

	if pr != nil && pr.Name != "" {
		fmt.Fprintf(&b, `<p class="logged-in-as">Logged in as <strong>%s</strong>.</p>`, html.EscapeString(pr.Name))
	}
	fmt.Fprintf(&b, `<div><label for="cmt-author">Name%s</label><input id="cmt-author" type="text" name="author_name" value="%s" autocomplete="name"%s></div>`,
		reqStar, html.EscapeString(defaultName), reqAttr)
	fmt.Fprintf(&b, `<div><label for="cmt-email">Email%s</label><input id="cmt-email" type="email" name="author_email" value="%s" autocomplete="email" autocorrect="off" autocapitalize="none" spellcheck="false"%s></div>`,
		reqStar, html.EscapeString(defaultEmail), reqAttr)
	fmt.Fprintf(&b, `<div><label for="cmt-url">Website</label><input id="cmt-url" type="url" name="author_url" value="%s" autocomplete="url" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`,
		html.EscapeString(defaultURL))
	b.WriteString(`<div><label for="cmt-body">Comment <span aria-hidden="true">*</span></label><textarea id="cmt-body" name="body" rows="4" required></textarea></div>`)

	if dc.ShowCommentsCookiesOptIn && pr == nil {
		chk := ""
		if hasConsentCookie {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<div class="comment-form-cookies-consent"><input id="wp-comment-cookies-consent" name="wp-comment-cookies-consent" type="checkbox" value="yes"%s> <label for="wp-comment-cookies-consent">Save my name, email, and website in this browser for the next time I comment.</label></div>`, chk)
	}

	b.WriteString(`<div><button type="submit" class="wp-site-btn">Post Comment</button></div></form></section>`)
	return b.String()
}

func (p *Panel) servePublicCommentPostSubmissionHTTP(
	w http.ResponseWriter,
	r *http.Request,
	tid string,
	pr *Principal,
	slugHint string,
	pathHref func(string) string,
) {
	r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
	_ = r.ParseForm()

	var item ContentItem
	var ok bool
	if slugHint != "" {
		item, ok = p.lookupVisiblePublishedBySlug(tid, "post", slugHint, pr)
	} else {
		postID := firstNonEmpty(strings.TrimSpace(r.FormValue("comment_post_ID")), strings.TrimSpace(r.FormValue("content_id")))
		if postID != "" {
			item, ok = p.lookupVisiblePublishedByID(tid, postID, pr)
		}
	}
	if !ok {
		http.NotFound(w, r)
		return
	}

	parentID := firstNonEmpty(strings.TrimSpace(r.FormValue("parent_id")), strings.TrimSpace(r.FormValue("comment_parent")))
	if parentID == "0" {
		parentID = ""
	}
	authorName := firstNonEmpty(strings.TrimSpace(r.FormValue("author_name")), strings.TrimSpace(r.FormValue("author")))
	authorEmail := firstNonEmpty(strings.TrimSpace(r.FormValue("author_email")), strings.TrimSpace(r.FormValue("email")))
	authorURL := firstNonEmpty(strings.TrimSpace(r.FormValue("author_url")), strings.TrimSpace(r.FormValue("url")))
	body := firstNonEmpty(r.FormValue("body"), r.FormValue("comment"))
	authorID := ""

	if pr != nil {
		authorID = pr.ID
		if authorName == "" {
			authorName = pr.Name
		}
		if authorEmail == "" {
			authorEmail = pr.Email
		}
	}

	clientIP := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		clientIP = host
	}

	cmt, err := p.SubmitComment(r.Context(), tid, CommentInput{
		ContentID:     item.ID,
		ParentID:      parentID,
		AuthorID:      authorID,
		AuthorName:    authorName,
		AuthorEmail:   authorEmail,
		AuthorURL:     authorURL,
		AuthorIP:      clientIP,
		UserAgent:     r.UserAgent(),
		Body:          body,
		HoneypotValue: firstNonEmpty(r.FormValue("_hp_url"), r.FormValue("_hp_comment_url")),
	})
	postHref := pathHref("/posts/" + item.Slug)
	if err != nil {
		q := "?cmt_err=" + url.QueryEscape(err.Error())
		if parentID != "" {
			q += "&replytocom=" + url.QueryEscape(parentID)
		}
		http.Redirect(w, r, postHref+q+"#respond", http.StatusSeeOther)
		return
	}

	// Honor commenter cookie consent checkbox when submitted by a guest reader.
	if pr == nil && p.GetDiscussionSettings(tid).ShowCommentsCookiesOptIn {
		if r.FormValue("wp-comment-cookies-consent") == "yes" {
			exp := time.Now().UTC().Add(365 * 24 * time.Hour)
			for _, pair := range [][2]string{
				{"rg_comment_author", authorName},
				{"rg_comment_email", authorEmail},
				{"rg_comment_url", authorURL},
			} {
				http.SetCookie(w, &http.Cookie{
					Name:     pair[0],
					Value:    url.QueryEscape(pair[1]),
					Path:     "/",
					Expires:  exp,
					HttpOnly: true,
					SameSite: http.SameSiteLaxMode,
				})
			}
		} else {
			for _, ckName := range []string{"rg_comment_author", "rg_comment_email", "rg_comment_url"} {
				http.SetCookie(w, &http.Cookie{Name: ckName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
			}
		}
	}

	if cmt.Status == "approved" {
		http.Redirect(w, r, fmt.Sprintf("%s?cmt_status=approved#comment-%s", postHref, url.PathEscape(cmt.ID)), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, postHref+"?cmt_status=pending#comments", http.StatusSeeOther)
}

// ---------------------------------------------------------------------------
// Public Highlighted Search Results & Pagination (`/?s=...` & `/search?s=...`)
// ---------------------------------------------------------------------------

func (p *Panel) renderPublicSearchResultsHTML(
	pathHref func(string) string,
	searchQ string,
	matches []ContentItem,
	page, perPage int,
) string {
	if perPage <= 0 {
		perPage = 10
	}
	total := len(matches)
	totalPages := max(1, int(math.Ceil(float64(total)/float64(perPage))))
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * perPage
	end := min(total, start+perPage)

	var b strings.Builder
	b.WriteString(`<div class="wp-block-query-header">`)
	fmt.Fprintf(&b, `<h1 class="wp-block-query-title">Search results for %q</h1>`, html.EscapeString(searchQ))
	fmt.Fprintf(&b, `<p class="wp-entry-excerpt" role="status">%d matching entry(s)</p>`, total)
	fmt.Fprintf(&b, `<search><form class="wp-site-search-form" method="get" action="%s"><label class="screen-reader-text" for="wp-site-s">Search</label><input id="wp-site-s" type="search" name="s" value="%s" placeholder="Search posts..." autocorrect="off" autocapitalize="none" spellcheck="false"><button type="submit" class="wp-site-btn">Search</button></form></search>`,
		html.EscapeString(pathHref("/")), html.EscapeString(searchQ))
	b.WriteString(`</div>`)

	b.WriteString(`<div class="wp-block-post-template">`)
	if total == 0 {
		b.WriteString(`<p>Sorry, but nothing matched your search terms. Please try again with some different keywords.</p>`)
	}
	for _, post := range matches[start:end] {
		postHref := pathHref(p.publicRelativePermalink(post))
		words, mins := CountContentWords(post.Blocks)
		b.WriteString(`<article class="wp-block-post-card wp-search-result-card">`)
		b.WriteString(`<header>`)
		fmt.Fprintf(&b, `<h2><a href="%s">%s</a></h2>`, html.EscapeString(postHref), HighlightSearchTextHTML(post.Title, searchQ))
		b.WriteString(`<div class="wp-block-post-meta">`)
		if post.Sticky {
			b.WriteString(`<span class="wp-sticky-badge">Featured</span>`)
		}
		pubDate := PostEffectivePublishTime(post)
		fmt.Fprintf(&b, `<time datetime="%s">%s</time>`, pubDate.Format(time.RFC3339), pubDate.Format("January 2, 2006"))
		if post.AuthorName != "" {
			fmt.Fprintf(&b, `<span>&middot; by %s</span>`, html.EscapeString(post.AuthorName))
		}
		fmt.Fprintf(&b, `<span>&middot; %d words (%d min read)</span>`, words, mins)
		b.WriteString(`</div></header>`)

		if post.Visibility == "password" {
			b.WriteString(`<p>This content is password protected.</p>`)
		} else if snippet := BuildHighlightedSearchSnippetHTML(post, searchQ, 240); snippet != "" {
			b.WriteString(`<p class="wp-search-snippet">` + snippet + `</p>`)
		}
		fmt.Fprintf(&b, `<footer><a href="%s">Read more<span class="screen-reader-text"> about %s</span> &rarr;</a></footer>`,
			html.EscapeString(postHref), html.EscapeString(post.Title))
		b.WriteString(`</article>`)
	}
	b.WriteString(`</div>`)

	if totalPages > 1 {
		baseSearchHref := pathHref("/") + "?s=" + url.QueryEscape(searchQ)
		b.WriteString(`<nav class="navigation pagination wp-pagination wp-block-constrained" aria-label="Search results pagination">`)
		if page > 1 {
			fmt.Fprintf(&b, `<a class="prev page-numbers" href="%s&amp;paged=%d">&larr; Previous page</a>`,
				html.EscapeString(baseSearchHref), page-1)
		} else {
			b.WriteString(`<span></span>`)
		}
		b.WriteString(`<span class="wp-page-links">`)
		for pNum := 1; pNum <= totalPages; pNum++ {
			if pNum == page {
				fmt.Fprintf(&b, `<span class="page-numbers current" aria-current="page">%d</span> `, pNum)
			} else {
				fmt.Fprintf(&b, `<a class="page-numbers" href="%s&amp;paged=%d"><span class="screen-reader-text">Search results page </span>%d</a> `,
					html.EscapeString(baseSearchHref), pNum, pNum)
			}
		}
		b.WriteString(`</span>`)
		if page < totalPages {
			fmt.Fprintf(&b, `<a class="next page-numbers" href="%s&amp;paged=%d">Next page &rarr;</a>`,
				html.EscapeString(baseSearchHref), page+1)
		} else {
			b.WriteString(`<span></span>`)
		}
		b.WriteString(`</nav>`)
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// Scoped Syndication HTTP Dispatcher (`/category/.../feed.xml`, `/author/.../feed.xml`, `/comments/feed.xml`)
// ---------------------------------------------------------------------------

func classifyFeedTail(seg string) (format string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(seg)) {
	case "feed", "feed.xml", "rss", "rss.xml":
		return "rss", true
	case "atom", "atom.xml":
		return "atom", true
	case "feed.json", "json":
		return "json", true
	default:
		return "", false
	}
}

func (p *Panel) writeScopedFeedFormat(w http.ResponseWriter, r *http.Request, siteURL, tenantID, format string, spec ScopedFeedSpec) {
	switch format {
	case "atom":
		writeConditionalBytes(w, r, "application/atom+xml; charset=utf-8", []byte(p.RenderScopedAtom10Feed(siteURL, tenantID, spec)))
	case "json":
		raw, _ := p.RenderScopedJSONFeed11(siteURL, tenantID, spec)
		writeConditionalBytes(w, r, "application/feed+json; charset=utf-8", raw)
	default:
		writeConditionalBytes(w, r, "application/rss+xml; charset=utf-8", []byte(p.RenderScopedRSS20Feed(siteURL, tenantID, spec)))
	}
}

func (p *Panel) serveScopedSyndicationHTTP(w http.ResponseWriter, r *http.Request, siteURL, tenantID, relPath string) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	segs := splitCleanSegments(relPath)
	if len(segs) == 0 {
		return false
	}

	// Top-level `/feed` alias alongside `/feed.xml`
	if len(segs) == 1 && (segs[0] == "feed" || segs[0] == "rss.xml") {
		writeConditionalBytes(w, r, "application/rss+xml; charset=utf-8", []byte(p.RenderRSS20Feed(siteURL, tenantID)))
		return true
	}

	// Sitewide comments feed: `/comments/feed` or `/comments/feed.xml`
	if len(segs) == 2 && segs[0] == "comments" {
		if fmtKind, ok := classifyFeedTail(segs[1]); ok && fmtKind == "rss" {
			if xmlStr, okC := p.RenderCommentsRSS20Feed(siteURL, tenantID, ""); okC {
				writeConditionalBytes(w, r, "application/rss+xml; charset=utf-8", []byte(xmlStr))
				return true
			}
		}
	}

	if len(segs) == 3 {
		fmtKind, isFeed := classifyFeedTail(segs[2])
		if !isFeed {
			return false
		}
		// 1. Single-post comments feed: `/posts/{slug}/feed(.xml)`
		if segs[0] == "posts" && fmtKind == "rss" {
			xmlStr, okC := p.RenderCommentsRSS20Feed(siteURL, tenantID, segs[1])
			if !okC {
				http.NotFound(w, r)
				return true
			}
			writeConditionalBytes(w, r, "application/rss+xml; charset=utf-8", []byte(xmlStr))
			return true
		}

		// 2. Per-author syndication feed: `/author/{nicename}/feed(.xml|/atom.xml|/feed.json)`
		if segs[0] == "author" {
			spec, okA := p.ResolveAuthorFeedSpec(siteURL, tenantID, segs[1])
			if !okA {
				http.NotFound(w, r)
				return true
			}
			p.writeScopedFeedFormat(w, r, siteURL, tenantID, fmtKind, spec)
			return true
		}

		// 3. Per-taxonomy syndication feed: `/{category|tag|custom_tax}/{slug}/feed(.xml|/atom.xml|/feed.json)`
		if _, _, isTax := p.resolveTaxonomyBySlugOrBase(tenantID, segs[0]); isTax {
			spec, okT := p.ResolveTaxonomyFeedSpec(siteURL, tenantID, segs[0], segs[1])
			if !okT {
				http.NotFound(w, r)
				return true
			}
			p.writeScopedFeedFormat(w, r, siteURL, tenantID, fmtKind, spec)
			return true
		}
	}

	return false
}
