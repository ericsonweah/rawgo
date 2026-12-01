package admin

import (
	"context"
	"fmt"
	"html"
	"net/mail"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ============================================================================
// 1. Revisions Side-by-Side Diff Engine (revision.php)
// ============================================================================

// RevisionDiffRow represents one aligned left/right row in a Native WordPress table.diff comparison.
type RevisionDiffRow struct {
	LeftOp    string `json:"left_op"` // equal | delete | empty
	LeftHTML  string `json:"left_html"`
	RightOp   string `json:"right_op"` // equal | insert | empty
	RightHTML string `json:"right_html"`
}

// RevisionDiffField holds the side-by-side diff rows for one content field (Title, Content, Excerpt, Metadata).
type RevisionDiffField struct {
	Key        string            `json:"key"`
	Label      string            `json:"label"`
	HasChanges bool              `json:"has_changes"`
	Rows       []RevisionDiffRow `json:"rows"`
}

// RevisionComparison summarizes a 2-revision comparison on a ContentItem.
type RevisionComparison struct {
	Item           ContentItem         `json:"item"`
	Revisions      []ContentRevision   `json:"revisions"`
	FromRev        *ContentRevision    `json:"from_rev,omitempty"`
	ToRev          ContentRevision     `json:"to_rev"`
	PrevToRev      int                 `json:"prev_to_rev,omitempty"`
	NextToRev      int                 `json:"next_to_rev,omitempty"`
	CompareTwo     bool                `json:"compare_two"`
	FromAuthorName string              `json:"from_author_name,omitempty"`
	ToAuthorName   string              `json:"to_author_name"`
	HasAnyDiff     bool                `json:"has_any_diff"`
	Fields         []RevisionDiffField `json:"fields"`
}

func tokenizeWordsAndSpaces(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	var buf strings.Builder
	lastSpace := false
	for i, r := range s {
		isSpace := unicode.IsSpace(r)
		if i > 0 && isSpace != lastSpace {
			out = append(out, buf.String())
			buf.Reset()
		}
		buf.WriteRune(r)
		lastSpace = isSpace
	}
	if buf.Len() > 0 {
		out = append(out, buf.String())
	}
	return out
}

// highlightInlineWordDiff computes a bounded word-level LCS between delLine and insLine,
// HTML-escaping every token before wrapping deleted words in <del> and added words in <ins>.
func highlightInlineWordDiff(delLine, insLine string) (string, string) {
	a := tokenizeWordsAndSpaces(delLine)
	b := tokenizeWordsAndSpaces(insLine)
	if len(a) == 0 || len(b) == 0 || len(a)*len(b) > 16384 {
		return `<del>` + html.EscapeString(delLine) + `</del>`, `<ins>` + html.EscapeString(insLine) + `</ins>`
	}
	n, m := len(a), len(b)
	dp := make([][]int16, n+1)
	for i := range dp {
		dp[i] = make([]int16, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var left, right strings.Builder
	inDel, inIns := false, false
	closeDel := func() {
		if inDel {
			left.WriteString(`</del>`)
			inDel = false
		}
	}
	closeIns := func() {
		if inIns {
			right.WriteString(`</ins>`)
			inIns = false
		}
	}
	i, j := 0, 0
	for i < n || j < m {
		if i < n && j < m && a[i] == b[j] {
			closeDel()
			closeIns()
			esc := html.EscapeString(a[i])
			left.WriteString(esc)
			right.WriteString(esc)
			i++
			j++
		} else if j == m || (i < n && dp[i+1][j] >= dp[i][j+1]) {
			if !inDel {
				left.WriteString(`<del>`)
				inDel = true
			}
			left.WriteString(html.EscapeString(a[i]))
			i++
		} else {
			if !inIns {
				right.WriteString(`<ins>`)
				inIns = true
			}
			right.WriteString(html.EscapeString(b[j]))
			j++
		}
	}
	closeDel()
	closeIns()
	return left.String(), right.String()
}

func buildSideBySideDiffRows(before, after string) (rows []RevisionDiffRow, changed bool) {
	if before == after {
		if strings.TrimSpace(after) == "" {
			return nil, false
		}
		for _, ln := range strings.Split(strings.ReplaceAll(after, "\r\n", "\n"), "\n") {
			esc := html.EscapeString(ln)
			rows = append(rows, RevisionDiffRow{
				LeftOp:    "equal",
				LeftHTML:  esc,
				RightOp:   "equal",
				RightHTML: esc,
			})
		}
		return rows, false
	}

	hunks := DiffTextLinesLCS(before, after)
	idx := 0
	for idx < len(hunks) {
		h := hunks[idx]
		if h.Op == "equal" {
			esc := html.EscapeString(h.Line)
			rows = append(rows, RevisionDiffRow{
				LeftOp:    "equal",
				LeftHTML:  esc,
				RightOp:   "equal",
				RightHTML: esc,
			})
			idx++
			continue
		}
		changed = true
		var dels, inss []string
		for idx < len(hunks) && hunks[idx].Op != "equal" {
			if hunks[idx].Op == "delete" {
				dels = append(dels, hunks[idx].Line)
			} else if hunks[idx].Op == "insert" {
				inss = append(inss, hunks[idx].Line)
			}
			idx++
		}
		maxPair := max(len(dels), len(inss))
		for k := 0; k < maxPair; k++ {
			hasDel := k < len(dels)
			hasIns := k < len(inss)
			switch {
			case hasDel && hasIns:
				lHTML, rHTML := highlightInlineWordDiff(dels[k], inss[k])
				rows = append(rows, RevisionDiffRow{
					LeftOp:    "delete",
					LeftHTML:  lHTML,
					RightOp:   "insert",
					RightHTML: rHTML,
				})
			case hasDel:
				rows = append(rows, RevisionDiffRow{
					LeftOp:    "delete",
					LeftHTML:  `<del>` + html.EscapeString(dels[k]) + `</del>`,
					RightOp:   "empty",
					RightHTML: "",
				})
			case hasIns:
				rows = append(rows, RevisionDiffRow{
					LeftOp:    "empty",
					LeftHTML:  "",
					RightOp:   "insert",
					RightHTML: `<ins>` + html.EscapeString(inss[k]) + `</ins>`,
				})
			}
		}
	}
	return rows, changed
}

func formatRevisionBlocksForDiff(blocks []ContentBlock) string {
	if len(blocks) == 0 {
		return ""
	}
	var lines []string
	for _, blk := range blocks {
		switch blk.Type {
		case "heading":
			lvl := max(1, min(6, blk.Level))
			lines = append(lines, strings.Repeat("#", lvl)+" "+blk.Text)
		case "quote":
			lines = append(lines, "> "+blk.Text)
			if blk.Caption != "" {
				lines = append(lines, "— "+blk.Caption)
			}
		case "code":
			lines = append(lines, "```"+blk.Language)
			lines = append(lines, blk.Text)
			lines = append(lines, "```")
		case "list":
			for idx, li := range blk.Items {
				if blk.Ordered {
					lines = append(lines, fmt.Sprintf("%d. %s", idx+1, li))
				} else {
					lines = append(lines, "- "+li)
				}
			}
		case "image":
			lines = append(lines, fmt.Sprintf("![%s](%s)", blk.Alt, blk.URL))
			if blk.Caption != "" {
				lines = append(lines, blk.Caption)
			}
		case "divider":
			lines = append(lines, "---")
		case "callout":
			lines = append(lines, fmt.Sprintf("[%s] %s", strings.ToUpper(firstNonEmpty(blk.Tone, "INFO")), blk.Text))
		default:
			lines = append(lines, blk.Text)
		}
	}
	return strings.Join(lines, "\n\n")
}

func formatRevisionMetaForDiff(rv ContentRevision) string {
	var parts []string
	if rv.Slug != "" {
		parts = append(parts, "Slug: "+rv.Slug)
	}
	if rv.Status != "" {
		parts = append(parts, "Status: "+string(rv.Status))
	}
	if rv.Visibility != "" {
		parts = append(parts, "Visibility: "+rv.Visibility)
	}
	if rv.CommentStatus != "" {
		parts = append(parts, "Comments: "+rv.CommentStatus)
	}
	if rv.Sticky {
		parts = append(parts, "Sticky: true")
	}
	if rv.MenuOrder != 0 {
		parts = append(parts, fmt.Sprintf("Order: %d", rv.MenuOrder))
	}
	if len(rv.Fields) > 0 {
		keys := make([]string, 0, len(rv.Fields))
		for k := range rv.Fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s: %v", k, rv.Fields[k]))
		}
	}
	return strings.Join(parts, "\n")
}

func (p *Panel) resolveAuthorDisplayName(tenantID, authorID string) string {
	aid := strings.TrimSpace(authorID)
	if aid == "" || aid == "system" {
		return "System"
	}
	if p.cms != nil {
		p.cms.mu.RLock()
		u, ok := p.cms.Users[aid]
		p.cms.mu.RUnlock()
		if ok && (tenantID == "" || u.TenantID == "" || u.TenantID == tenantID) {
			if u.DisplayName != "" {
				return u.DisplayName
			}
			if u.Username != "" {
				return u.Username
			}
		}
	}
	if aid == "admin" {
		return "Ada Operator"
	}
	return aid
}

// CompareContentRevisionPair resolves two revisions on (tenantID, contentType, contentID) and builds a side-by-side diff.
func (p *Panel) CompareContentRevisionPair(tenantID, contentType, contentID string, fromRevNum, toRevNum int, compareTwo bool) (RevisionComparison, error) {
	item, revs, err := p.GetContent(tenantID, contentType, contentID)
	if err != nil {
		return RevisionComparison{}, err
	}
	if len(revs) == 0 {
		revs = []ContentRevision{{
			Revision:      max(1, item.CurrentRevision),
			ContentID:     item.ID,
			Title:         item.Title,
			Slug:          item.Slug,
			Excerpt:       item.Excerpt,
			Status:        item.Status,
			Visibility:    item.Visibility,
			Sticky:        item.Sticky,
			CommentStatus: item.CommentStatus,
			MenuOrder:     item.MenuOrder,
			Blocks:        slices.Clone(item.Blocks),
			Fields:        cloneRecord(item.Fields),
			TermIDs:       slices.Clone(item.TermIDs),
			AuthorID:      item.AuthorID,
			CreatedAt:     item.UpdatedAt,
		}}
	}
	sort.Slice(revs, func(i, j int) bool { return revs[i].Revision < revs[j].Revision })

	toIdx := len(revs) - 1
	if toRevNum > 0 {
		for i, rv := range revs {
			if rv.Revision == toRevNum {
				toIdx = i
				break
			}
		}
	}
	toRev := revs[toIdx]

	var fromPtr *ContentRevision
	if compareTwo && fromRevNum > 0 {
		for i := range revs {
			if revs[i].Revision == fromRevNum {
				cp := revs[i]
				fromPtr = &cp
				break
			}
		}
	}
	if fromPtr == nil && toIdx > 0 {
		cp := revs[toIdx-1]
		fromPtr = &cp
	}

	var prevTo, nextTo int
	if toIdx > 0 {
		prevTo = revs[toIdx-1].Revision
	}
	if toIdx+1 < len(revs) {
		nextTo = revs[toIdx+1].Revision
	}

	var emptyRev ContentRevision
	leftRev := emptyRev
	fromAuthor := ""
	if fromPtr != nil {
		leftRev = *fromPtr
		fromAuthor = p.resolveAuthorDisplayName(tenantID, fromPtr.AuthorID)
	}

	var fields []RevisionDiffField
	hasAny := false
	addField := func(key, label, leftText, rightText string, alwaysInclude bool) {
		if strings.TrimSpace(leftText) == "" && strings.TrimSpace(rightText) == "" {
			return
		}
		rows, changed := buildSideBySideDiffRows(leftText, rightText)
		if changed {
			hasAny = true
		}
		if changed || alwaysInclude {
			fields = append(fields, RevisionDiffField{
				Key:        key,
				Label:      label,
				HasChanges: changed,
				Rows:       rows,
			})
		}
	}

	addField("title", "Title", leftRev.Title, toRev.Title, true)
	addField("content", "Content", formatRevisionBlocksForDiff(leftRev.Blocks), formatRevisionBlocksForDiff(toRev.Blocks), true)
	addField("excerpt", "Excerpt", leftRev.Excerpt, toRev.Excerpt, false)
	addField("meta", "Publishing Attributes & Fields", formatRevisionMetaForDiff(leftRev), formatRevisionMetaForDiff(toRev), false)

	return RevisionComparison{
		Item:           item,
		Revisions:      revs,
		FromRev:        fromPtr,
		ToRev:          toRev,
		PrevToRev:      prevTo,
		NextToRev:      nextTo,
		CompareTwo:     compareTwo,
		FromAuthorName: fromAuthor,
		ToAuthorName:   p.resolveAuthorDisplayName(tenantID, toRev.AuthorID),
		HasAnyDiff:     hasAny,
		Fields:         fields,
	}, nil
}

// ============================================================================
// 2. Comments Inline Quick Edit Engine (edit-comments.php)
// ============================================================================

// QuickUpdateComment updates a comment's author details and body inline while preserving its moderation status.
func (p *Panel) QuickUpdateComment(ctx context.Context, pr *Principal, id, authorName, authorEmail, authorURL, body string) (Comment, error) {
	if err := p.checkCapability(ctx, pr, "comments.quick_edit", "comments", "moderate_comments"); err != nil {
		return Comment{}, err
	}
	verr := &ValidationError{}
	cleanBody := strings.TrimSpace(body)
	if cleanBody == "" {
		verr.Add("body", "Comment text is required")
	}
	cleanEmail := strings.ToLower(strings.TrimSpace(authorEmail))
	if cleanEmail != "" {
		if _, err := mail.ParseAddress(cleanEmail); err != nil {
			verr.Add("author_email", "Must be a valid email address")
		}
	}
	cleanURL := strings.TrimSpace(authorURL)
	if cleanURL != "" && !IsSafeHrefOrSrc(cleanURL) {
		verr.Add("author_url", "Website URL must start with http:// or https://")
	}
	if verr.HasAny() {
		return Comment{}, verr
	}

	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	cmt, ok := p.cms.Comments[strings.TrimSpace(id)]
	if !ok || (tid != "" && cmt.TenantID != "" && cmt.TenantID != tid) {
		p.cms.mu.Unlock()
		return Comment{}, ErrNotFound
	}
	prev := cmt
	if strings.TrimSpace(authorName) != "" {
		cmt.AuthorName = strings.TrimSpace(authorName)
	}
	cmt.AuthorEmail = cleanEmail
	cmt.AuthorURL = cleanURL
	cmt.Body = cleanBody
	cmt.RenderedHTML = renderSafeCommentBodyHTML(cleanBody)
	cmt.UpdatedAt = time.Now().UTC()
	p.cms.Comments[cmt.ID] = cmt
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Comments[cmt.ID] = prev
		p.cms.mu.Unlock()
		return Comment{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "comment.quick_edited", "comments", cmt.ID,
		fmt.Sprintf("Quick edited comment by %q", cmt.AuthorName), nil); err != nil {
		return Comment{}, err
	}
	return cmt, nil
}

// ============================================================================
// 3. Settings -> Reading, Writing & Discussion Typed Parity Engine
// ============================================================================

// ReadingSettings models Native WordPress options-reading.php settings.
type ReadingSettings struct {
	ShowOnFront             string `json:"show_on_front"` // posts | page
	PageOnFront             string `json:"page_on_front"`
	PageForPosts            string `json:"page_for_posts"`
	PostsPerPage            int    `json:"posts_per_page"`
	PostsPerRSS             int    `json:"posts_per_rss"`
	RSSUseExcerpt           bool   `json:"rss_use_excerpt"`
	DiscourageSearchEngines bool   `json:"discourage_search_engines"`
}

// WritingSettings models Native WordPress options-writing.php settings.
type WritingSettings struct {
	DefaultPostCategory     string `json:"default_post_category"`
	DefaultPostFormat       string `json:"default_post_format"`
	DefaultEditor           string `json:"default_editor"` // block | classic
	AllowEditorSwitch       bool   `json:"allow_editor_switch"`
	DefaultPostStatus       string `json:"default_post_status"`
	AutosaveIntervalSeconds int    `json:"autosave_interval_seconds"`
	MailServerURL           string `json:"mailserver_url"`
	MailServerPort          int    `json:"mailserver_port"`
	MailServerLogin         string `json:"mailserver_login"`
	DefaultEmailCategory    string `json:"default_email_category"`
	PingSites               string `json:"ping_sites"`
}

// DiscussionSettings models Native WordPress options-discussion.php settings.
type DiscussionSettings struct {
	DefaultPingbackFlag       bool   `json:"default_pingback_flag"`
	DefaultPingStatus         string `json:"default_ping_status"`    // open | closed
	DefaultCommentStatus      string `json:"default_comment_status"` // open | closed
	RequireNameEmail          bool   `json:"require_name_email"`
	CommentRegistration       bool   `json:"comment_registration"`
	CloseCommentsForOldPosts  bool   `json:"close_comments_for_old_posts"`
	CloseCommentsDaysOld      int    `json:"close_comments_days_old"`
	ShowCommentsCookiesOptIn  bool   `json:"show_comments_cookies_opt_in"`
	ThreadComments            bool   `json:"thread_comments"`
	ThreadCommentsDepth       int    `json:"thread_comments_depth"`
	PageComments              bool   `json:"page_comments"`
	CommentsPerPage           int    `json:"comments_per_page"`
	DefaultCommentsPage       string `json:"default_comments_page"` // newest | oldest
	CommentOrder              string `json:"comment_order"`         // asc | desc
	CommentsNotify            bool   `json:"comments_notify"`
	ModerationNotify          bool   `json:"moderation_notify"`
	CommentModeration         bool   `json:"comment_moderation"`
	CommentPreviouslyApproved bool   `json:"comment_previously_approved"`
	CommentMaxLinks           int    `json:"comment_max_links"`
	CommentRateLimitPerMin    int    `json:"comment_rate_limit_per_min"`
	ModerationKeys            string `json:"moderation_keys"`
	DisallowedKeys            string `json:"disallowed_keys"`
	DisallowedAction          string `json:"disallowed_action,omitempty"` // spam (default) | trash
	EnableHeuristicSpamScorer bool   `json:"enable_heuristic_spam_scorer"`
	SpamAutoQuarantineScore   int    `json:"spam_auto_quarantine_score"`
	ShowAvatars               bool   `json:"show_avatars"`
	AvatarRating              string `json:"avatar_rating"`  // G | PG | R | X
	AvatarDefault             string `json:"avatar_default"` // mystery | blank | identicon | wavatar | monsterid | retro
}

func intFromSetting(v any, def int) int {
	if v == nil {
		return def
	}
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return int(f)
		}
	}
	return def
}

func strFromSetting(v any, def string) string {
	if v == nil {
		return def
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "" || s == "<nil>" {
		return def
	}
	return s
}

// GetReadingSettings returns the tenant's resolved ReadingSettings.
func (p *Panel) GetReadingSettings(tenantID string) ReadingSettings {
	rd := p.GetSettingsValues(tenantID)["reading"]
	out := ReadingSettings{
		ShowOnFront:   "posts",
		PostsPerPage:  10,
		PostsPerRSS:   10,
		RSSUseExcerpt: false,
	}
	if rd == nil {
		return out
	}
	if sf := strFromSetting(rd["show_on_front"], "posts"); sf == "page" || sf == "posts" {
		out.ShowOnFront = sf
	}
	out.PageOnFront = strFromSetting(rd["page_on_front"], "")
	out.PageForPosts = strFromSetting(rd["page_for_posts"], "")
	out.PostsPerPage = max(1, min(200, intFromSetting(rd["posts_per_page"], 10)))
	out.PostsPerRSS = max(1, min(200, intFromSetting(rd["posts_per_rss"], 10)))
	out.RSSUseExcerpt = boolFromAny(rd["rss_use_excerpt"], false)
	out.DiscourageSearchEngines = boolFromAny(rd["discourage_search_engines"], false)
	return out
}

// SaveReadingSettings validates and persists Native WordPress Reading Settings.
func (p *Panel) SaveReadingSettings(ctx context.Context, pr *Principal, in ReadingSettings) (ReadingSettings, error) {
	if err := p.checkCapability(ctx, pr, "settings.reading", "settings", "manage_options"); err != nil {
		return ReadingSettings{}, err
	}
	sf := strings.TrimSpace(in.ShowOnFront)
	if sf != "page" {
		sf = "posts"
	}
	pFront := strings.TrimSpace(in.PageOnFront)
	pPosts := strings.TrimSpace(in.PageForPosts)
	if sf == "page" && pFront != "" && pFront == pPosts {
		ve := &ValidationError{}
		ve.Add("page_for_posts", "Homepage and Posts page must not be the same page.")
		return ReadingSettings{}, ve
	}
	pp := in.PostsPerPage
	if pp <= 0 {
		pp = 10
	}
	prss := in.PostsPerRSS
	if prss <= 0 {
		prss = 10
	}
	_, err := p.UpdateSettings(ctx, pr, "reading", map[string]any{
		"show_on_front":             sf,
		"page_on_front":             pFront,
		"page_for_posts":            pPosts,
		"posts_per_page":            float64(pp),
		"posts_per_rss":             float64(prss),
		"rss_use_excerpt":           in.RSSUseExcerpt,
		"discourage_search_engines": in.DiscourageSearchEngines,
	})
	if err != nil {
		return ReadingSettings{}, err
	}
	return p.GetReadingSettings(effectiveTenantID(pr, true)), nil
}

// GetWritingSettings returns the tenant's resolved WritingSettings.
func (p *Panel) GetWritingSettings(tenantID string) WritingSettings {
	wr := p.GetSettingsValues(tenantID)["writing"]
	out := WritingSettings{
		DefaultPostCategory:     "uncategorized",
		DefaultPostFormat:       "standard",
		DefaultEditor:           "block",
		AllowEditorSwitch:       true,
		DefaultPostStatus:       "draft",
		AutosaveIntervalSeconds: 30,
		MailServerURL:           "mail.example.com",
		MailServerPort:          110,
		MailServerLogin:         "login@example.com",
		DefaultEmailCategory:    "uncategorized",
		PingSites:               "http://rpc.pingomatic.com/",
	}
	if wr == nil {
		return out
	}
	out.DefaultPostCategory = strFromSetting(wr["default_post_category"], out.DefaultPostCategory)
	out.DefaultPostFormat = strFromSetting(wr["default_post_format"], out.DefaultPostFormat)
	out.DefaultEditor = strFromSetting(wr["default_editor"], out.DefaultEditor)
	out.AllowEditorSwitch = boolFromAny(wr["allow_editor_switch"], true)
	out.DefaultPostStatus = strFromSetting(wr["default_post_status"], out.DefaultPostStatus)
	out.AutosaveIntervalSeconds = max(5, min(600, intFromSetting(wr["autosave_interval_seconds"], 30)))
	out.MailServerURL = strFromSetting(wr["mailserver_url"], out.MailServerURL)
	out.MailServerPort = max(1, min(65535, intFromSetting(wr["mailserver_port"], 110)))
	out.MailServerLogin = strFromSetting(wr["mailserver_login"], out.MailServerLogin)
	out.DefaultEmailCategory = strFromSetting(wr["default_email_category"], out.DefaultEmailCategory)
	if rawPing, ok := wr["ping_sites"]; ok {
		out.PingSites = strings.TrimSpace(fmt.Sprint(rawPing))
		if out.PingSites == "<nil>" {
			out.PingSites = ""
		}
	}
	return out
}

// SaveWritingSettings validates and persists Native WordPress Writing Settings.
func (p *Panel) SaveWritingSettings(ctx context.Context, pr *Principal, in WritingSettings) (WritingSettings, error) {
	if err := p.checkCapability(ctx, pr, "settings.writing", "settings", "manage_options"); err != nil {
		return WritingSettings{}, err
	}
	defCat := Slugify(in.DefaultPostCategory)
	if defCat == "" {
		defCat = "uncategorized"
	}
	defFmt := Slugify(in.DefaultPostFormat)
	if defFmt == "" {
		defFmt = "standard"
	}
	defEd := Slugify(in.DefaultEditor)
	if defEd != "classic" {
		defEd = "block"
	}
	defSt := strings.TrimSpace(in.DefaultPostStatus)
	if defSt != "in_review" {
		defSt = "draft"
	}
	asSec := in.AutosaveIntervalSeconds
	if asSec <= 0 {
		asSec = 30
	}
	port := in.MailServerPort
	if port <= 0 {
		port = 110
	}
	mailCat := Slugify(in.DefaultEmailCategory)
	if mailCat == "" {
		mailCat = defCat
	}
	_, err := p.UpdateSettings(ctx, pr, "writing", map[string]any{
		"default_post_category":     defCat,
		"default_post_format":       defFmt,
		"default_editor":            defEd,
		"allow_editor_switch":       in.AllowEditorSwitch,
		"default_post_status":       defSt,
		"autosave_interval_seconds": float64(asSec),
		"mailserver_url":            strings.TrimSpace(in.MailServerURL),
		"mailserver_port":           float64(port),
		"mailserver_login":          strings.TrimSpace(in.MailServerLogin),
		"default_email_category":    mailCat,
		"ping_sites":                strings.TrimSpace(in.PingSites),
	})
	if err != nil {
		return WritingSettings{}, err
	}
	return p.GetWritingSettings(effectiveTenantID(pr, true)), nil
}

// GetDiscussionSettings returns the tenant's resolved DiscussionSettings.
func (p *Panel) GetDiscussionSettings(tenantID string) DiscussionSettings {
	dc := p.GetSettingsValues(tenantID)["discussion"]
	out := DiscussionSettings{
		DefaultPingbackFlag:      true,
		DefaultPingStatus:        "open",
		DefaultCommentStatus:     "open",
		RequireNameEmail:         true,
		CloseCommentsDaysOld:     14,
		ShowCommentsCookiesOptIn: true,
		ThreadComments:           true,
		ThreadCommentsDepth:      5,
		CommentsPerPage:          50,
		DefaultCommentsPage:      "newest",
		CommentOrder:             "asc",
		CommentsNotify:           true,
		ModerationNotify:         true,
		CommentMaxLinks:           2,
		CommentRateLimitPerMin:    20,
		DisallowedAction:          "spam",
		EnableHeuristicSpamScorer: true,
		SpamAutoQuarantineScore:   70,
		ShowAvatars:               true,
		AvatarRating:             "G",
		AvatarDefault:            "mystery",
	}
	if dc == nil {
		return out
	}
	out.DefaultPingbackFlag = boolFromAny(dc["default_pingback_flag"], true)
	if ps := strFromSetting(dc["default_ping_status"], "open"); ps == "closed" || ps == "open" {
		out.DefaultPingStatus = ps
	}
	if cs := strFromSetting(dc["default_comment_status"], "open"); cs == "closed" || cs == "open" {
		out.DefaultCommentStatus = cs
	}
	out.RequireNameEmail = boolFromAny(dc["require_name_email"], true)
	out.CommentRegistration = boolFromAny(dc["comment_registration"], false)
	out.CloseCommentsForOldPosts = boolFromAny(dc["close_comments_for_old_posts"], false)
	out.CloseCommentsDaysOld = max(1, min(3650, intFromSetting(dc["close_comments_days_old"], 14)))
	out.ShowCommentsCookiesOptIn = boolFromAny(dc["show_comments_cookies_opt_in"], true)
	out.ThreadComments = boolFromAny(dc["thread_comments"], true)
	out.ThreadCommentsDepth = max(2, min(10, intFromSetting(dc["thread_comments_depth"], 5)))
	out.PageComments = boolFromAny(dc["page_comments"], false)
	out.CommentsPerPage = max(1, min(500, intFromSetting(dc["comments_per_page"], 50)))
	if dcp := strFromSetting(dc["default_comments_page"], "newest"); dcp == "oldest" || dcp == "newest" {
		out.DefaultCommentsPage = dcp
	}
	if ord := strFromSetting(dc["comment_order"], "asc"); ord == "desc" || ord == "asc" {
		out.CommentOrder = ord
	}
	out.CommentsNotify = boolFromAny(dc["comments_notify"], true)
	out.ModerationNotify = boolFromAny(dc["moderation_notify"], true)
	out.CommentModeration = boolFromAny(dc["comment_moderation"], false)
	out.CommentPreviouslyApproved = boolFromAny(dc["comment_previously_approved"], false)
	out.CommentMaxLinks = max(0, min(100, intFromSetting(dc["comment_max_links"], 2)))
	out.CommentRateLimitPerMin = max(1, min(1000, intFromSetting(dc["comment_rate_limit_per_min"], 20)))
	out.ModerationKeys = strFromSetting(dc["moderation_keys"], "")
	out.DisallowedKeys = strFromSetting(dc["disallowed_keys"], "")
	if da := strings.ToLower(strFromSetting(dc["disallowed_action"], "spam")); da == "trash" || da == "spam" {
		out.DisallowedAction = da
	}
	out.EnableHeuristicSpamScorer = boolFromAny(dc["enable_heuristic_spam_scorer"], true)
	out.SpamAutoQuarantineScore = max(50, min(100, intFromSetting(dc["spam_auto_quarantine_score"], 70)))
	out.ShowAvatars = boolFromAny(dc["show_avatars"], true)
	if ar := strings.ToUpper(strFromSetting(dc["avatar_rating"], "G")); ar == "G" || ar == "PG" || ar == "R" || ar == "X" {
		out.AvatarRating = ar
	}
	if ad := Slugify(strFromSetting(dc["avatar_default"], "mystery")); ad != "" {
		out.AvatarDefault = ad
	}
	return out
}

// SaveDiscussionSettings validates and persists Native WordPress Discussion Settings.
func (p *Panel) SaveDiscussionSettings(ctx context.Context, pr *Principal, in DiscussionSettings) (DiscussionSettings, error) {
	if err := p.checkCapability(ctx, pr, "settings.discussion", "settings", "manage_options"); err != nil {
		return DiscussionSettings{}, err
	}
	pingSt := "open"
	if in.DefaultPingStatus == "closed" {
		pingSt = "closed"
	}
	cmtSt := "open"
	if in.DefaultCommentStatus == "closed" {
		cmtSt = "closed"
	}
	daysOld := max(1, min(3650, in.CloseCommentsDaysOld))
	depth := max(2, min(10, in.ThreadCommentsDepth))
	perPage := max(1, min(500, in.CommentsPerPage))
	defPage := "newest"
	if in.DefaultCommentsPage == "oldest" {
		defPage = "oldest"
	}
	ord := "asc"
	if in.CommentOrder == "desc" {
		ord = "desc"
	}
	rating := strings.ToUpper(strings.TrimSpace(in.AvatarRating))
	if rating != "PG" && rating != "R" && rating != "X" {
		rating = "G"
	}
	avDef := Slugify(in.AvatarDefault)
	if avDef == "" {
		avDef = "mystery"
	}
	rl := in.CommentRateLimitPerMin
	if rl <= 0 {
		rl = 20
	}
	disAct := "spam"
	if strings.EqualFold(strings.TrimSpace(in.DisallowedAction), "trash") {
		disAct = "trash"
	}
	qScore := in.SpamAutoQuarantineScore
	if qScore <= 0 {
		qScore = 70
	}
	qScore = max(50, min(100, qScore))
	_, err := p.UpdateSettings(ctx, pr, "discussion", map[string]any{
		"default_pingback_flag":        in.DefaultPingbackFlag,
		"default_ping_status":          pingSt,
		"default_comment_status":       cmtSt,
		"require_name_email":           in.RequireNameEmail,
		"comment_registration":         in.CommentRegistration,
		"close_comments_for_old_posts": in.CloseCommentsForOldPosts,
		"close_comments_days_old":      float64(daysOld),
		"show_comments_cookies_opt_in": in.ShowCommentsCookiesOptIn,
		"thread_comments":              in.ThreadComments,
		"thread_comments_depth":        float64(depth),
		"page_comments":                in.PageComments,
		"comments_per_page":            float64(perPage),
		"default_comments_page":        defPage,
		"comment_order":                ord,
		"comments_notify":              in.CommentsNotify,
		"moderation_notify":            in.ModerationNotify,
		"comment_moderation":           in.CommentModeration,
		"comment_previously_approved":  in.CommentPreviouslyApproved,
		"comment_max_links":            float64(max(0, in.CommentMaxLinks)),
		"comment_rate_limit_per_min":   float64(rl),
		"moderation_keys":              strings.TrimSpace(in.ModerationKeys),
		"disallowed_keys":              strings.TrimSpace(in.DisallowedKeys),
		"disallowed_action":            disAct,
		"enable_heuristic_spam_scorer": in.EnableHeuristicSpamScorer,
		"spam_auto_quarantine_score":   float64(qScore),
		"show_avatars":                 in.ShowAvatars,
		"avatar_rating":               rating,
		"avatar_default":              avDef,
	})
	if err != nil {
		return DiscussionSettings{}, err
	}
	return p.GetDiscussionSettings(effectiveTenantID(pr, true)), nil
}
