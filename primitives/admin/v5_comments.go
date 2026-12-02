package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Comment represents a reader or editorial comment attached to a CMS ContentItem,
// supporting nested replies (ParentID), moderation queues, and spam quarantine.
type Comment struct {
	ID             string    `json:"id"`
	ContentID      string    `json:"content_id"`
	ContentType    string    `json:"content_type"`
	ContentTitle   string    `json:"content_title,omitempty"`
	ContentSlug    string    `json:"content_slug,omitempty"`
	TenantID       string    `json:"tenant_id,omitempty"`
	ParentID       string    `json:"parent_id,omitempty"`
	AuthorID       string    `json:"author_id,omitempty"`
	AuthorName     string    `json:"author_name"`
	AuthorEmail    string    `json:"author_email,omitempty"`
	AuthorURL      string    `json:"author_url,omitempty"`
	AuthorIP       string    `json:"author_ip,omitempty"`
	UserAgent      string    `json:"user_agent,omitempty"`
	Body           string    `json:"body"`
	RenderedHTML   string    `json:"rendered_html"`
	Status         string    `json:"status"` // pending | approved | spam | trash
	PreviousStatus string    `json:"previous_status,omitempty"`
	Meta           Record    `json:"meta,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// CommentInput carries fields for public comment submission.
type CommentInput struct {
	ContentID     string         `json:"content_id"`
	ParentID      string         `json:"parent_id,omitempty"`
	AuthorID      string         `json:"author_id,omitempty"`
	AuthorName    string         `json:"author_name"`
	AuthorEmail   string         `json:"author_email"`
	AuthorURL     string         `json:"author_url,omitempty"`
	Body          string         `json:"body"`
	Meta          map[string]any `json:"meta,omitempty"`
	HoneypotValue string         `json:"_hp_comment_url,omitempty"`
	AuthorIP      string         `json:"-"`
	UserAgent     string         `json:"-"`
}

// CommentStatusCounts summarizes WordPress-style comment moderation tab counts.
type CommentStatusCounts struct {
	All      int `json:"all"` // Approved + Pending (excludes Spam and Trash)
	Mine     int `json:"mine"`
	Pending  int `json:"pending"`
	Approved int `json:"approved"`
	Spam     int `json:"spam"`
	Trash    int `json:"trash"`
}

// CommentQuery specifies filtering, search, and pagination for the Comments moderation list screen.
type CommentQuery struct {
	TenantID      string `json:"tenant_id,omitempty"`
	Status        string `json:"status,omitempty"` // ""/"all", "mine", "pending", "approved", "spam", "trash"
	ContentID     string `json:"content_id,omitempty"`
	CurrentUserID string `json:"current_user_id,omitempty"`
	Search        string `json:"search,omitempty"`
	Page          int    `json:"page"`
	PerPage       int    `json:"per_page"`
}

// CommentListResult holds paginated comments and moderation status counts.
type CommentListResult struct {
	Items      []Comment           `json:"items"`
	Total      int                 `json:"total"`
	Page       int                 `json:"page"`
	PerPage    int                 `json:"per_page"`
	TotalPages int                 `json:"total_pages"`
	Counts     CommentStatusCounts `json:"counts"`
}

var commentURLCountRe = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"]+`)

func renderSafeCommentBodyHTML(body string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if trimmed == "" {
		return ""
	}
	paras := strings.Split(trimmed, "\n\n")
	var out strings.Builder
	for _, p := range paras {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		esc := html.EscapeString(p)
		esc = strings.ReplaceAll(esc, "\n", "<br>")
		out.WriteString("<p>")
		out.WriteString(esc)
		out.WriteString("</p>\n")
	}
	return out.String()
}

func splitModerationKeywords(raw string) []string {
	var out []string
	for _, line := range strings.FieldsFunc(raw, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' }) {
		kw := strings.ToLower(strings.TrimSpace(line))
		if kw != "" {
			out = append(out, kw)
		}
	}
	return out
}

func matchesAnyKeyword(haystackLower string, keywords []string) bool {
	for _, kw := range keywords {
		if kw != "" && strings.Contains(haystackLower, kw) {
			return true
		}
	}
	return false
}

// SubmitComment validates a public or authenticated reader comment against Discussion settings,
// per-content comment_status, rate limits, honeypot traps, link limits, moderation keywords, and disallowed spam keys.
func (p *Panel) SubmitComment(ctx context.Context, tenantID string, in CommentInput) (Comment, error) {
	cid := strings.TrimSpace(in.ContentID)
	if cid == "" {
		ve := &ValidationError{}
		ve.Add("content_id", "Target content_id is required")
		return Comment{}, ve
	}

	p.cms.mu.RLock()
	item, exists := p.cms.Content[cid]
	var parentComment *Comment
	if pid := strings.TrimSpace(in.ParentID); pid != "" {
		if pc, ok := p.cms.Comments[pid]; ok && pc.ContentID == cid {
			cp := pc
			parentComment = &cp
		}
	}
	p.cms.mu.RUnlock()

	if !exists || (tenantID != "" && item.TenantID != "" && item.TenantID != tenantID) || item.Status != StatusPublished || item.Visibility == "private" {
		return Comment{}, ErrNotFound
	}
	effTenant := item.TenantID
	if effTenant == "" {
		effTenant = tenantID
	}

	disc := p.getSettingsValues(effTenant)["discussion"]
	if item.CommentStatus == "closed" {
		return Comment{}, fmt.Errorf("%w: comments are closed on this entry", ErrForbidden)
	}
	if item.CommentStatus == "" && disc != nil && fmt.Sprint(disc["default_comment_status"]) == "closed" {
		return Comment{}, fmt.Errorf("%w: comments are closed by default", ErrForbidden)
	}
	if disc != nil && boolFromAny(disc["close_comments_for_old_posts"], false) {
		daysOld := intFromSetting(disc["close_comments_days_old"], 14)
		if daysOld > 0 {
			refTime := item.CreatedAt
			if item.PublishedAt != nil && !item.PublishedAt.IsZero() {
				refTime = *item.PublishedAt
			}
			if !refTime.IsZero() && time.Since(refTime) > time.Duration(daysOld)*24*time.Hour {
				return Comment{}, fmt.Errorf("%w: comments are closed on posts older than %d days", ErrForbidden, daysOld)
			}
		}
	}

	requireReg := disc != nil && boolFromAny(disc["comment_registration"], false)
	if requireReg && strings.TrimSpace(in.AuthorID) == "" {
		return Comment{}, ErrUnauthenticated
	}

	clientKey := strings.TrimSpace(in.AuthorIP)
	if clientKey == "" {
		clientKey = strings.ToLower(strings.TrimSpace(in.AuthorEmail))
	}
	if clientKey == "" {
		clientKey = "anon"
	}
	rateLimit := 20
	if disc != nil {
		if rl, err := strconv.Atoi(fmt.Sprint(disc["comment_rate_limit_per_min"])); err == nil && rl > 0 {
			rateLimit = rl
		}
	}
	now := time.Now().UTC()
	if !p.formLimiter.allow("cmt:"+effTenant+":"+clientKey, rateLimit, now) {
		return Comment{}, ErrOverloaded
	}

	verr := &ValidationError{}
	requireNameEmail := true
	if disc != nil {
		requireNameEmail = boolFromAny(disc["require_name_email"], true)
	}
	authorName := strings.TrimSpace(in.AuthorName)
	authorEmail := strings.ToLower(strings.TrimSpace(in.AuthorEmail))
	authorURL := strings.TrimSpace(in.AuthorURL)
	body := strings.TrimSpace(in.Body)

	if requireNameEmail {
		if authorName == "" {
			verr.Add("author_name", "Name is required")
		}
		if authorEmail == "" {
			verr.Add("author_email", "Email address is required")
		}
	}
	if authorEmail != "" {
		if _, err := mail.ParseAddress(authorEmail); err != nil {
			verr.Add("author_email", "Must be a valid email address")
		}
	}
	if authorURL != "" && !IsSafeHrefOrSrc(authorURL) {
		verr.Add("author_url", "Website URL must start with http:// or https://")
	}
	if body == "" {
		verr.Add("body", "Comment text is required")
	} else if len(body) > 16384 {
		verr.Add("body", "Comment exceeds maximum length of 16,384 characters")
	}
	if strings.TrimSpace(in.ParentID) != "" && parentComment == nil {
		verr.Add("parent_id", "Parent comment not found on this entry")
	}
	if verr.HasAny() {
		return Comment{}, verr
	}
	if authorName == "" {
		authorName = "Anonymous"
	}

	// Evaluate WordPress Discussion moderation rules + Zero-Dependency Local Heuristic Spam Scorer
	in.AuthorName = authorName
	in.AuthorEmail = authorEmail
	in.AuthorURL = authorURL
	in.Body = body
	modDecision := p.EvaluateCommentModeration(effTenant, in)
	status := modDecision.Status

	var validatedMeta Record
	if len(in.Meta) > 0 {
		groups := p.MatchFieldGroups(FieldGroupMatchContext{
			TenantID:        effTenant,
			IsComment:       true,
			CommentPostType: item.Type,
		})
		if len(groups) > 0 {
			subPr := &Principal{ID: firstNonEmpty(strings.TrimSpace(in.AuthorID), "commenter"), Roles: []string{"subscriber"}, TenantID: effTenant}
			normM, mVerr := p.ValidateAndNormalizeFieldGroups(ctx, subPr, effTenant, groups, in.Meta, nil)
			if mVerr != nil {
				return Comment{}, mVerr
			}
			validatedMeta = normM
		} else {
			validatedMeta = cloneRecord(Record(in.Meta))
		}
	}

	if validatedMeta == nil {
		validatedMeta = make(Record)
	}
	validatedMeta["_spam_score"] = modDecision.Score
	validatedMeta["_moderation_rule"] = modDecision.MatchedRule
	if len(modDecision.Reasons) > 0 {
		validatedMeta["_spam_reasons"] = modDecision.Reasons
	}

	effectiveParentID := p.clampCommentParentForDiscussion(effTenant, item.ID, in.ParentID)
	cmt := Comment{
		ID:           newRandomID("cmt"),
		ContentID:    item.ID,
		ContentType:  item.Type,
		ContentTitle: item.Title,
		ContentSlug:  item.Slug,
		TenantID:     effTenant,
		ParentID:     effectiveParentID,
		AuthorID:     strings.TrimSpace(in.AuthorID),
		AuthorName:   authorName,
		AuthorEmail:  authorEmail,
		AuthorURL:    authorURL,
		AuthorIP:     strings.TrimSpace(in.AuthorIP),
		UserAgent:    strings.TrimSpace(in.UserAgent),
		Body:         body,
		RenderedHTML: renderSafeCommentBodyHTML(body),
		Status:       status,
		Meta:         validatedMeta,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	p.cms.mu.Lock()
	if p.cms.Comments == nil {
		p.cms.Comments = make(map[string]Comment)
	}
	p.cms.Comments[cmt.ID] = cmt
	if err := p.cms.persistLocked(); err != nil {
		delete(p.cms.Comments, cmt.ID)
		p.cms.mu.Unlock()
		return Comment{}, err
	}
	p.cms.mu.Unlock()

	p.emitRealtimeCommentSubmitted(cmt)
	if status != "spam" {
		_, _ = p.DispatchWebhooks(ctx, effTenant, "comment.submitted", map[string]any{"comment": cmt})
	}
	return cmt, nil
}

func boolFromAny(v any, def bool) bool {
	if v == nil {
		return def
	}
	switch tv := v.(type) {
	case bool:
		return tv
	case string:
		low := strings.ToLower(strings.TrimSpace(tv))
		if low == "true" || low == "1" || low == "on" || low == "yes" {
			return true
		}
		if low == "false" || low == "0" || low == "off" || low == "no" {
			return false
		}
	}
	return def
}

// CreateAdminCommentReply creates an immediately-approved administrative reply to a comment (or directly on a ContentItem).
func (p *Panel) CreateAdminCommentReply(ctx context.Context, pr *Principal, contentID, parentCommentID, body string) (Comment, error) {
	if err := p.checkCapability(ctx, pr, "comments.reply", "comments", "moderate_comments"); err != nil {
		return Comment{}, err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		ve := &ValidationError{}
		ve.Add("body", "Reply text is required")
		return Comment{}, ve
	}
	tid := effectiveTenantID(pr, true)

	p.cms.mu.Lock()
	if p.cms.Comments == nil {
		p.cms.Comments = make(map[string]Comment)
	}
	parentID := strings.TrimSpace(parentCommentID)
	cid := strings.TrimSpace(contentID)
	if parentID != "" {
		parent, ok := p.cms.Comments[parentID]
		if !ok || (tid != "" && parent.TenantID != "" && parent.TenantID != tid) {
			p.cms.mu.Unlock()
			return Comment{}, ErrNotFound
		}
		if cid == "" {
			cid = parent.ContentID
		}
		if parent.Status == "pending" {
			// Approving the parent comment when replying from admin matches WordPress inline reply UX!
			parent.Status = "approved"
			parent.UpdatedAt = time.Now().UTC()
			p.cms.Comments[parentID] = parent
		}
	}
	item, ok := p.cms.Content[cid]
	if !ok || (tid != "" && item.TenantID != "" && item.TenantID != tid) {
		p.cms.mu.Unlock()
		return Comment{}, ErrNotFound
	}

	authorName := "Administrator"
	authorEmail := ""
	authorID := "system"
	if pr != nil {
		if pr.ID != "" {
			authorID = pr.ID
		}
		if pr.Name != "" {
			authorName = pr.Name
		} else if u, exists := p.cms.Users[pr.ID]; exists && u.DisplayName != "" {
			authorName = u.DisplayName
		}
		authorEmail = pr.Email
	}
	now := time.Now().UTC()
	reply := Comment{
		ID:           newRandomID("cmt"),
		ContentID:    item.ID,
		ContentType:  item.Type,
		ContentTitle: item.Title,
		ContentSlug:  item.Slug,
		TenantID:     item.TenantID,
		ParentID:     parentID,
		AuthorID:     authorID,
		AuthorName:   authorName,
		AuthorEmail:  authorEmail,
		Body:         body,
		RenderedHTML: renderSafeCommentBodyHTML(body),
		Status:       "approved",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	p.cms.Comments[reply.ID] = reply
	if err := p.cms.persistLocked(); err != nil {
		delete(p.cms.Comments, reply.ID)
		p.cms.mu.Unlock()
		return Comment{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "comment.replied", "comments", reply.ID, fmt.Sprintf("Replied to comment on %q", item.Title), nil); err != nil {
		return Comment{}, err
	}
	return reply, nil
}

// ModerateComment transitions a Comment between moderation states (`approve`, `unapprove`, `spam`, `trash`, `restore`).
func (p *Panel) ModerateComment(ctx context.Context, pr *Principal, id, action string) (Comment, error) {
	if err := p.checkCapability(ctx, pr, "comments.moderate", "comments", "moderate_comments"); err != nil {
		return Comment{}, err
	}
	tid := effectiveTenantID(pr, true)
	act := strings.ToLower(strings.TrimSpace(action))

	p.cms.mu.Lock()
	cmt, ok := p.cms.Comments[id]
	if !ok || (tid != "" && cmt.TenantID != "" && cmt.TenantID != tid) {
		p.cms.mu.Unlock()
		return Comment{}, ErrNotFound
	}
	prev := cmt
	switch act {
	case "approve", "approved":
		cmt.Status = "approved"
	case "unapprove", "pending", "hold":
		cmt.Status = "pending"
	case "spam":
		if cmt.Status != "spam" {
			cmt.PreviousStatus = cmt.Status
		}
		cmt.Status = "spam"
	case "trash":
		if cmt.Status != "trash" {
			cmt.PreviousStatus = cmt.Status
		}
		cmt.Status = "trash"
	case "restore", "untrash", "unspam":
		restoreTo := cmt.PreviousStatus
		if restoreTo == "" || restoreTo == "trash" || restoreTo == "spam" {
			restoreTo = "pending"
		}
		cmt.Status = restoreTo
		cmt.PreviousStatus = ""
	default:
		p.cms.mu.Unlock()
		return Comment{}, fmt.Errorf("admin: unsupported comment moderation action %q", action)
	}
	cmt.UpdatedAt = time.Now().UTC()
	p.cms.Comments[id] = cmt
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Comments[id] = prev
		p.cms.mu.Unlock()
		return Comment{}, err
	}
	p.cms.mu.Unlock()

	// V35 Online Local Naive Bayes Training on operator spam / approve actions (after releasing p.cms.mu!)
	effTenant := firstNonEmpty(cmt.TenantID, tid)
	if cmt.Status == "spam" && prev.Status != "spam" {
		p.TrainLocalSpamClassifier(ctx, effTenant, cmt.Body, cmt.AuthorName, cmt.AuthorEmail, cmt.AuthorURL, true)
	} else if cmt.Status == "approved" && prev.Status != "approved" {
		p.TrainLocalSpamClassifier(ctx, effTenant, cmt.Body, cmt.AuthorName, cmt.AuthorEmail, cmt.AuthorURL, false)
	}

	if err := p.recordAudit(ctx, pr, "comment."+cmt.Status, "comments", id, fmt.Sprintf("Moderated comment %s -> %s", prev.Status, cmt.Status), nil); err != nil {
		return Comment{}, err
	}
	return cmt, nil
}

// UpdateComment edits a Comment's author fields, body, and status.
func (p *Panel) UpdateComment(ctx context.Context, pr *Principal, id, authorName, authorEmail, authorURL, body, status string) (Comment, error) {
	if err := p.checkCapability(ctx, pr, "comments.update", "comments", "moderate_comments"); err != nil {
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
	cleanStatus := strings.ToLower(strings.TrimSpace(status))
	if cleanStatus != "" && !slices.Contains([]string{"pending", "approved", "spam", "trash"}, cleanStatus) {
		verr.Add("status", "Invalid comment status")
	}
	if verr.HasAny() {
		return Comment{}, verr
	}

	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	cmt, ok := p.cms.Comments[id]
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
	if cleanStatus != "" {
		cmt.Status = cleanStatus
	}
	cmt.UpdatedAt = time.Now().UTC()
	p.cms.Comments[id] = cmt
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Comments[id] = prev
		p.cms.mu.Unlock()
		return Comment{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "comment.updated", "comments", id, fmt.Sprintf("Updated comment by %q", cmt.AuthorName), nil); err != nil {
		return Comment{}, err
	}
	return cmt, nil
}

// DeleteComment permanently deletes a comment (and unparents direct child replies so threads stay intact).
func (p *Panel) DeleteComment(ctx context.Context, pr *Principal, id string, confirmed bool) error {
	if err := p.checkCapability(ctx, pr, "comments.delete", "comments", "moderate_comments"); err != nil {
		return err
	}
	if !confirmed {
		return ErrConfirmationRequired
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	cmt, ok := p.cms.Comments[id]
	if !ok || (tid != "" && cmt.TenantID != "" && cmt.TenantID != tid) {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	delete(p.cms.Comments, id)
	for cid, other := range p.cms.Comments {
		if other.ParentID == id {
			other.ParentID = cmt.ParentID
			p.cms.Comments[cid] = other
		}
	}
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Comments[id] = cmt
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()

	return p.recordAudit(ctx, pr, "comment.deleted", "comments", id, fmt.Sprintf("Permanently deleted comment by %q", cmt.AuthorName), nil)
}

// BulkModerateComments executes a bulk moderation or permanent deletion across comment IDs.
func (p *Panel) BulkModerateComments(ctx context.Context, pr *Principal, ids []string, action string, confirmed bool) (int, error) {
	if err := p.checkCapability(ctx, pr, "comments.moderate", "comments", "moderate_comments"); err != nil {
		return 0, err
	}
	act := strings.ToLower(strings.TrimSpace(action))
	affected := 0
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if act == "delete_permanently" || act == "delete" {
			if err := p.DeleteComment(ctx, pr, id, confirmed); err != nil {
				return affected, err
			}
		} else {
			if _, err := p.ModerateComment(ctx, pr, id, act); err != nil {
				return affected, err
			}
		}
		affected++
	}
	return affected, nil
}

// EmptySpamOrTrashComments permanently removes all comments in the "spam" or "trash" bucket.
func (p *Panel) EmptySpamOrTrashComments(ctx context.Context, pr *Principal, bucket string) (int, error) {
	if err := p.checkCapability(ctx, pr, "comments.delete", "comments", "moderate_comments"); err != nil {
		return 0, err
	}
	b := strings.ToLower(strings.TrimSpace(bucket))
	if b != "spam" && b != "trash" {
		return 0, errors.New("admin: bucket must be \"spam\" or \"trash\"")
	}
	tid := effectiveTenantID(pr, true)

	p.cms.mu.Lock()
	deleted := 0
	for id, cmt := range p.cms.Comments {
		if cmt.Status == b && (tid == "" || cmt.TenantID == "" || cmt.TenantID == tid) {
			delete(p.cms.Comments, id)
			deleted++
		}
	}
	if deleted > 0 {
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return 0, err
		}
	}
	p.cms.mu.Unlock()

	if deleted > 0 {
		_ = p.recordAudit(ctx, pr, "comments.emptied_"+b, "comments", b, fmt.Sprintf("Emptied %d %s comments", deleted, b), nil)
	}
	return deleted, nil
}

// QueryComments lists comments with WordPress-parity status tabs, content filtering, search, and pagination.
func (p *Panel) QueryComments(pr *Principal, q CommentQuery) CommentListResult {
	tid := q.TenantID
	if tid == "" {
		tid = effectiveTenantID(pr, true)
	}
	curUID := q.CurrentUserID
	if curUID == "" && pr != nil {
		curUID = pr.ID
	}
	statusTab := strings.ToLower(strings.TrimSpace(q.Status))
	contentFlt := strings.TrimSpace(q.ContentID)
	needle := strings.ToLower(strings.TrimSpace(q.Search))

	var counts CommentStatusCounts
	var matched []Comment

	p.cms.mu.RLock()
	for _, cmt := range p.cms.Comments {
		if tid != "" && cmt.TenantID != "" && cmt.TenantID != tid {
			continue
		}
		if contentFlt != "" && cmt.ContentID != contentFlt {
			continue
		}
		if cmt.ContentTitle == "" {
			if it, ok := p.cms.Content[cmt.ContentID]; ok {
				cmt.ContentTitle = it.Title
				cmt.ContentSlug = it.Slug
			}
		}

		switch cmt.Status {
		case "pending":
			counts.Pending++
			counts.All++
		case "approved":
			counts.Approved++
			counts.All++
		case "spam":
			counts.Spam++
		case "trash":
			counts.Trash++
		}
		if curUID != "" && cmt.AuthorID == curUID && cmt.Status != "spam" && cmt.Status != "trash" {
			counts.Mine++
		}

		switch statusTab {
		case "", "all":
			if cmt.Status != "approved" && cmt.Status != "pending" {
				continue
			}
		case "mine":
			if curUID == "" || cmt.AuthorID != curUID || cmt.Status == "spam" || cmt.Status == "trash" {
				continue
			}
		default:
			if cmt.Status != statusTab {
				continue
			}
		}

		if needle != "" &&
			!strings.Contains(strings.ToLower(cmt.AuthorName), needle) &&
			!strings.Contains(strings.ToLower(cmt.AuthorEmail), needle) &&
			!strings.Contains(strings.ToLower(cmt.Body), needle) &&
			!strings.Contains(strings.ToLower(cmt.ContentTitle), needle) {
			continue
		}
		matched = append(matched, cmt)
	}
	p.cms.mu.RUnlock()

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].ID < matched[j].ID
		}
		return matched[i].CreatedAt.After(matched[j].CreatedAt)
	})

	perPage := q.PerPage
	if perPage <= 0 {
		perPage = 20
	}
	if perPage > 200 {
		perPage = 200
	}
	total := len(matched)
	totalPages := max(1, (total+perPage-1)/perPage)
	page := q.Page
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * perPage
	end := min(total, start+perPage)
	var items []Comment
	if start < total {
		items = matched[start:end]
	}

	return CommentListResult{
		Items:      items,
		Total:      total,
		Page:       page,
		PerPage:    perPage,
		TotalPages: totalPages,
		Counts:     counts,
	}
}

// ListApprovedCommentsForContent returns approved comments for contentID ordered chronologically for public rendering.
func (p *Panel) ListApprovedCommentsForContent(tenantID, contentID string) []Comment {
	p.cms.mu.RLock()
	var out []Comment
	for _, cmt := range p.cms.Comments {
		if cmt.ContentID != contentID || cmt.Status != "approved" {
			continue
		}
		if tenantID != "" && cmt.TenantID != "" && cmt.TenantID != tenantID {
			continue
		}
		cp := cmt
		cp.AuthorIP = ""
		cp.AuthorEmail = ""
		cp.UserAgent = ""
		out = append(out, cp)
	}
	p.cms.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// PublicCommentHandler returns an http.Handler serving GET (approved comments JSON) and POST (public comment submission)
// for `/public-comments/{contentID}`.
func (p *Panel) PublicCommentHandler(tenantID string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		segs := splitCleanSegments(r.URL.Path)
		if len(segs) == 0 {
			http.NotFound(w, r)
			return
		}
		p.servePublicCommentsByContentID(w, r, tenantID, segs[len(segs)-1])
	})
}

func (p *Panel) servePublicCommentsByContentID(w http.ResponseWriter, r *http.Request, tenantID, contentID string) {
	if r.Method == http.MethodGet {
		comments := p.ListApprovedCommentsForContent(tenantID, contentID)
		writeJSON(w, http.StatusOK, map[string]any{"comments": comments, "total": len(comments)})
		return
	}
	if r.Method == http.MethodPost {
		clientIP := r.RemoteAddr
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
			clientIP = host
		}
		isJSON := strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") || wantsJSON(r)
		var in CommentInput
		var redirectTo string
		if isJSON {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			_ = r.ParseForm()
			in = CommentInput{
				ParentID:      r.FormValue("parent_id"),
				AuthorName:    r.FormValue("author_name"),
				AuthorEmail:   r.FormValue("author_email"),
				AuthorURL:     r.FormValue("author_url"),
				Body:          r.FormValue("body"),
				HoneypotValue: r.FormValue("_hp_comment_url"),
			}
			redirectTo = r.FormValue("redirect_to")
		}
		if contentID != "" && contentID != "comments" {
			in.ContentID = contentID
		}
		in.AuthorIP = clientIP
		in.UserAgent = r.UserAgent()
		if pr, _ := p.resolvePrincipal(r); pr != nil {
			in.AuthorID = pr.ID
			if in.AuthorName == "" {
				in.AuthorName = pr.Name
			}
			if in.AuthorEmail == "" {
				in.AuthorEmail = pr.Email
			}
		}

		cmt, err := p.SubmitComment(r.Context(), tenantID, in)
		if err != nil {
			if errors.Is(err, ErrOverloaded) {
				w.Header().Set("Retry-After", "60")
				writeJSONError(w, http.StatusTooManyRequests, "RATE_LIMITED", "comment rate limit exceeded", nil)
				return
			}
			if !isJSON && redirectTo != "" && strings.HasPrefix(redirectTo, "/") && !strings.HasPrefix(redirectTo, "//") {
				http.Redirect(w, r, redirectTo+"?comment_err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			writeDomainError(w, err)
			return
		}
		if isJSON || redirectTo == "" || !strings.HasPrefix(redirectTo, "/") || strings.HasPrefix(redirectTo, "//") {
			writeJSON(w, http.StatusCreated, map[string]any{
				"submitted": true,
				"status":    cmt.Status,
				"comment":   cmt,
			})
			return
		}
		http.Redirect(w, r, redirectTo+"?comment_status="+url.QueryEscape(cmt.Status), http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
}
