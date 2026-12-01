package admin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// ContentAutosave stores a per-user non-destructive working copy of a ContentItem
// (or unsaved new draft) so browser crashes, network drops, or stale-revision conflicts
// never lose editorial work.
type ContentAutosave struct {
	ID              string         `json:"id"`
	ContentID       string         `json:"content_id"` // Empty or "new:<type>" for unsaved drafts
	ContentType     string         `json:"content_type"`
	TenantID        string         `json:"tenant_id,omitempty"`
	AuthorID        string         `json:"author_id"`
	BaseRevision    int            `json:"base_revision"`
	Title           string         `json:"title"`
	Slug            string         `json:"slug,omitempty"`
	Excerpt         string         `json:"excerpt,omitempty"`
	ParentID        string         `json:"parent_id,omitempty"`
	Visibility      string         `json:"visibility,omitempty"`
	Sticky          bool           `json:"sticky,omitempty"`
	CommentStatus   string         `json:"comment_status,omitempty"`
	MenuOrder       int            `json:"menu_order,omitempty"`
	Blocks          []ContentBlock `json:"blocks,omitempty"`
	Fields          Record         `json:"fields,omitempty"`
	TermIDs         []string       `json:"term_ids,omitempty"`
	FeaturedMediaID string         `json:"featured_media_id,omitempty"`
	IsConflictCopy  bool           `json:"is_conflict_copy,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

func autosaveStorageKey(tenantID, contentType, contentID, authorID string) string {
	cid := strings.TrimSpace(contentID)
	if cid == "" {
		cid = "new:" + Slugify(contentType)
	}
	aid := strings.TrimSpace(authorID)
	if aid == "" {
		aid = "anonymous"
	}
	if strings.TrimSpace(tenantID) != "" {
		return tenantID + "|" + cid + "|" + aid
	}
	return cid + "|" + aid
}

// SaveAutosave persists a per-user autosave snapshot without mutating live published content
// or incrementing the public revision counter.
func (p *Panel) SaveAutosave(ctx context.Context, pr *Principal, contentType, contentID string, in ContentInput) (ContentAutosave, error) {
	cType := Slugify(contentType)
	p.mu.RLock()
	ct, ok := p.contentTypes[cType]
	customSpecs := make(map[string]CustomBlockSpec, len(p.customBlocks))
	for k, v := range p.customBlocks {
		customSpecs[k] = v
	}
	p.mu.RUnlock()
	if !ok {
		return ContentAutosave{}, ErrNotFound
	}

	tid := effectiveTenantID(pr, true)
	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}

	var existingPtr *ContentItem
	cid := strings.TrimSpace(contentID)
	p.cms.mu.RLock()
	if cid != "" {
		if ex, exists := p.cms.Content[cid]; exists && ex.Type == ct.Slug && (tid == "" || ex.TenantID == "" || ex.TenantID == tid) {
			cp := ex
			existingPtr = &cp
		} else {
			p.cms.mu.RUnlock()
			return ContentAutosave{}, ErrNotFound
		}
	}
	p.cms.mu.RUnlock()

	if err := p.checkContentAuthz(ctx, pr, "cms.autosave", ct, existingPtr, "", ""); err != nil {
		return ContentAutosave{}, err
	}

	blocks, blkErr := NormalizeAndValidateBlocksWithCustom(in.Blocks, customSpecs)
	if blkErr != nil {
		ve := &ValidationError{}
		ve.Add("blocks", blkErr.Error())
		return ContentAutosave{}, ve
	}

	baseRev := in.BaseRevision
	if baseRev == 0 && existingPtr != nil {
		baseRev = existingPtr.CurrentRevision
	}
	stickyVal := false
	if in.Sticky != nil {
		stickyVal = *in.Sticky
	} else if existingPtr != nil {
		stickyVal = existingPtr.Sticky
	}
	menuOrder := 0
	if in.MenuOrder != nil {
		menuOrder = *in.MenuOrder
	} else if existingPtr != nil {
		menuOrder = existingPtr.MenuOrder
	}
	vis := normalizeVisibility(in.Visibility)
	cmtStatus := normalizeCommentStatus(in.CommentStatus)
	now := time.Now().UTC()
	key := autosaveStorageKey(tid, ct.Slug, cid, actorID)

	p.cms.mu.Lock()
	if p.cms.Autosaves == nil {
		p.cms.Autosaves = make(map[string]ContentAutosave)
	}
	prev, hadPrev := p.cms.Autosaves[key]
	asID := prev.ID
	createdAt := prev.CreatedAt
	if asID == "" {
		asID = newRandomID("asv")
		createdAt = now
	}
	var fieldsRec Record
	if in.Fields != nil {
		fieldsRec = cloneRecord(Record(in.Fields))
	}
	as := ContentAutosave{
		ID:              asID,
		ContentID:       cid,
		ContentType:     ct.Slug,
		TenantID:        tid,
		AuthorID:        actorID,
		BaseRevision:    baseRev,
		Title:           strings.TrimSpace(in.Title),
		Slug:            Slugify(in.Slug),
		Excerpt:         strings.TrimSpace(in.Excerpt),
		ParentID:        strings.TrimSpace(in.ParentID),
		Visibility:      vis,
		Sticky:          stickyVal,
		CommentStatus:   cmtStatus,
		MenuOrder:       menuOrder,
		Blocks:          blocks,
		Fields:          fieldsRec,
		TermIDs:         slices.Clone(in.TermIDs),
		FeaturedMediaID: strings.TrimSpace(in.FeaturedMediaID),
		IsConflictCopy:  existingPtr != nil && baseRev > 0 && baseRev < existingPtr.CurrentRevision,
		CreatedAt:       createdAt,
		UpdatedAt:       now,
	}
	p.cms.Autosaves[key] = as
	if err := p.cms.persistLocked(); err != nil {
		if hadPrev {
			p.cms.Autosaves[key] = prev
		} else {
			delete(p.cms.Autosaves, key)
		}
		p.cms.mu.Unlock()
		return ContentAutosave{}, err
	}
	p.cms.mu.Unlock()
	return as, nil
}

// GetAutosave retrieves the operator's stored ContentAutosave for contentID (or "" for new compose draft).
func (p *Panel) GetAutosave(tenantID, contentType, contentID, authorID string) (ContentAutosave, bool) {
	if p.cms == nil {
		return ContentAutosave{}, false
	}
	key := autosaveStorageKey(tenantID, contentType, contentID, authorID)
	p.cms.mu.RLock()
	as, ok := p.cms.Autosaves[key]
	p.cms.mu.RUnlock()
	return as, ok
}

// HasNewerAutosave reports whether authorID has a recoverable autosave that is newer than (or conflicted against) the saved item.
func (p *Panel) HasNewerAutosave(tenantID, contentType, contentID, authorID string) (ContentAutosave, bool) {
	as, ok := p.GetAutosave(tenantID, contentType, contentID, authorID)
	if !ok {
		return ContentAutosave{}, false
	}
	if strings.TrimSpace(contentID) == "" {
		return as, as.Title != "" || len(as.Blocks) > 0 || as.Excerpt != ""
	}
	item, _, err := p.GetContent(tenantID, contentType, contentID)
	if err != nil {
		return ContentAutosave{}, false
	}
	if as.IsConflictCopy || as.UpdatedAt.After(item.UpdatedAt) {
		return as, true
	}
	if as.Title != item.Title || as.Excerpt != item.Excerpt || len(as.Blocks) != len(item.Blocks) {
		return as, true
	}
	for i := range as.Blocks {
		if blocksDiffer(as.Blocks[i], item.Blocks[i]) {
			return as, true
		}
	}
	return ContentAutosave{}, false
}

// DiscardAutosave deletes the operator's pending ContentAutosave for contentID.
func (p *Panel) DiscardAutosave(ctx context.Context, pr *Principal, contentType, contentID string) error {
	tid := effectiveTenantID(pr, true)
	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}
	key := autosaveStorageKey(tid, contentType, contentID, actorID)
	p.cms.mu.Lock()
	if _, ok := p.cms.Autosaves[key]; !ok {
		p.cms.mu.Unlock()
		return nil
	}
	delete(p.cms.Autosaves, key)
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// RestoreAutosave promotes the operator's stored ContentAutosave into a new immutable ContentRevision
// (or creates the draft if contentID is empty), clearing the autosave upon success.
func (p *Panel) RestoreAutosave(ctx context.Context, pr *Principal, contentType, contentID string) (ContentItem, error) {
	tid := effectiveTenantID(pr, true)
	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}
	as, ok := p.GetAutosave(tid, contentType, contentID, actorID)
	if !ok {
		return ContentItem{}, ErrNotFound
	}
	title := as.Title
	if strings.TrimSpace(title) == "" {
		title = "Untitled Draft"
	}
	sticky := as.Sticky
	menuOrd := as.MenuOrder
	saved, err := p.SaveContent(ctx, pr, contentType, contentID, ContentInput{
		Title:           title,
		Slug:            as.Slug,
		Excerpt:         as.Excerpt,
		ParentID:        as.ParentID,
		Visibility:      as.Visibility,
		Sticky:          &sticky,
		CommentStatus:   as.CommentStatus,
		MenuOrder:       &menuOrd,
		Blocks:          slices.Clone(as.Blocks),
		Fields:          cloneRecord(as.Fields),
		TermIDs:         slices.Clone(as.TermIDs),
		FeaturedMediaID: as.FeaturedMediaID,
		ChangeNote:      fmt.Sprintf("Restored from autosave (%s)", as.UpdatedAt.UTC().Format(time.RFC3339)),
		ForceOverwrite:  true,
	})
	if err != nil {
		return ContentItem{}, err
	}
	_ = p.DiscardAutosave(ctx, pr, contentType, contentID)
	return saved, nil
}

func normalizeVisibility(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "private":
		return "private"
	case "password":
		return "password"
	default:
		return "public"
	}
}

func normalizeCommentStatus(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "closed":
		return "closed"
	default:
		return "open"
	}
}

// IsPubliclyDeliverable reports whether a ContentItem is safe for unauthenticated feeds, sitemaps, headless delivery, and static exports.
func IsPubliclyDeliverable(it ContentItem) bool {
	if it.Status != StatusPublished {
		return false
	}
	vis := normalizeVisibility(it.Visibility)
	return vis == "public"
}

// TrashContent moves a ContentItem to StatusTrash (preserving PreviousStatus for restoration and clearing active schedules).
func (p *Panel) TrashContent(ctx context.Context, pr *Principal, contentType, id string) (ContentItem, error) {
	cType := Slugify(contentType)
	p.mu.RLock()
	ct, ok := p.contentTypes[cType]
	p.mu.RUnlock()
	if !ok {
		return ContentItem{}, ErrNotFound
	}
	tid := effectiveTenantID(pr, true)
	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}

	p.cms.mu.Lock()
	item, exists := p.cms.Content[id]
	if !exists || item.Type != ct.Slug || (tid != "" && item.TenantID != "" && item.TenantID != tid) {
		p.cms.mu.Unlock()
		return ContentItem{}, ErrNotFound
	}
	existingCopy := item
	p.cms.mu.Unlock()

	if err := p.checkContentAuthz(ctx, pr, "cms.trash", ct, &existingCopy, StatusTrash, ""); err != nil {
		return ContentItem{}, err
	}

	now := time.Now().UTC()
	p.cms.mu.Lock()
	item, exists = p.cms.Content[id]
	if !exists {
		p.cms.mu.Unlock()
		return ContentItem{}, ErrNotFound
	}
	if item.Status == StatusTrash {
		p.cms.mu.Unlock()
		return item, nil
	}
	prev := item
	prevRevs := slices.Clone(p.cms.Revisions[id])

	item.PreviousStatus = item.Status
	item.Status = StatusTrash
	item.TrashedAt = &now
	item.PublishAt = nil
	item.CurrentRevision++
	item.UpdatedAt = now

	p.cms.Content[id] = item
	p.cms.Revisions[id] = append(p.cms.Revisions[id], ContentRevision{
		Revision:      item.CurrentRevision,
		ContentID:     item.ID,
		Title:         item.Title,
		Slug:          item.Slug,
		Excerpt:       item.Excerpt,
		Status:        StatusTrash,
		Visibility:    item.Visibility,
		Sticky:        item.Sticky,
		CommentStatus: item.CommentStatus,
		MenuOrder:     item.MenuOrder,
		Blocks:        slices.Clone(item.Blocks),
		Fields:        cloneRecord(item.Fields),
		TermIDs:       slices.Clone(item.TermIDs),
		AuthorID:      actorID,
		ChangeNote:    fmt.Sprintf("Moved to Trash (was %s)", prev.Status),
		CreatedAt:     now,
	})
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Content[id] = prev
		p.cms.Revisions[id] = prevRevs
		p.cms.mu.Unlock()
		return ContentItem{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "cms.trashed", "cms:"+ct.Slug, item.ID, fmt.Sprintf("Moved %s %q to Trash", ct.Slug, item.Title), nil); err != nil {
		return ContentItem{}, err
	}
	return item, nil
}

// RestoreContent restores a trashed ContentItem out of Trash (to StatusInReview if previously in review, otherwise StatusDraft, matching WordPress 5.6+ safe restore semantics).
func (p *Panel) RestoreContent(ctx context.Context, pr *Principal, contentType, id string) (ContentItem, error) {
	cType := Slugify(contentType)
	p.mu.RLock()
	ct, ok := p.contentTypes[cType]
	p.mu.RUnlock()
	if !ok {
		return ContentItem{}, ErrNotFound
	}
	tid := effectiveTenantID(pr, true)
	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}

	p.cms.mu.RLock()
	existing, exists := p.cms.Content[id]
	p.cms.mu.RUnlock()
	if !exists || existing.Type != ct.Slug || (tid != "" && existing.TenantID != "" && existing.TenantID != tid) {
		return ContentItem{}, ErrNotFound
	}
	if err := p.checkContentAuthz(ctx, pr, "cms.trash", ct, &existing, StatusDraft, ""); err != nil {
		return ContentItem{}, err
	}
	if existing.Status != StatusTrash {
		return existing, nil
	}

	restoreTo := StatusDraft
	if existing.PreviousStatus == StatusInReview {
		restoreTo = StatusInReview
	}
	now := time.Now().UTC()

	p.cms.mu.Lock()
	item := p.cms.Content[id]
	prev := item
	prevRevs := slices.Clone(p.cms.Revisions[id])

	item.Status = restoreTo
	item.PreviousStatus = ""
	item.TrashedAt = nil
	item.CurrentRevision++
	item.UpdatedAt = now
	p.cms.Content[id] = item
	p.cms.Revisions[id] = append(p.cms.Revisions[id], ContentRevision{
		Revision:      item.CurrentRevision,
		ContentID:     item.ID,
		Title:         item.Title,
		Slug:          item.Slug,
		Excerpt:       item.Excerpt,
		Status:        restoreTo,
		Visibility:    item.Visibility,
		Sticky:        item.Sticky,
		CommentStatus: item.CommentStatus,
		MenuOrder:     item.MenuOrder,
		Blocks:        slices.Clone(item.Blocks),
		Fields:        cloneRecord(item.Fields),
		TermIDs:       slices.Clone(item.TermIDs),
		AuthorID:      actorID,
		ChangeNote:    fmt.Sprintf("Restored from Trash to %s", restoreTo),
		CreatedAt:     now,
	})
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Content[id] = prev
		p.cms.Revisions[id] = prevRevs
		p.cms.mu.Unlock()
		return ContentItem{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "cms.restored", "cms:"+ct.Slug, item.ID, fmt.Sprintf("Restored %s %q from Trash as %s", ct.Slug, item.Title, restoreTo), nil); err != nil {
		return ContentItem{}, err
	}
	return item, nil
}

// EmptyTrash permanently deletes all StatusTrash items of contentType for the active tenant.
func (p *Panel) EmptyTrash(ctx context.Context, pr *Principal, contentType string) (int, error) {
	cType := Slugify(contentType)
	p.mu.RLock()
	ct, ok := p.contentTypes[cType]
	p.mu.RUnlock()
	if !ok {
		return 0, ErrNotFound
	}
	if err := p.checkContentAuthz(ctx, pr, "cms.delete", ct, nil, StatusTrash, ""); err != nil {
		return 0, err
	}
	tid := effectiveTenantID(pr, true)

	p.cms.mu.Lock()
	var deletedIDs []string
	for id, it := range p.cms.Content {
		if it.Type == ct.Slug && it.Status == StatusTrash && (tid == "" || it.TenantID == "" || it.TenantID == tid) {
			deletedIDs = append(deletedIDs, id)
			delete(p.cms.Content, id)
			delete(p.cms.Revisions, id)
		}
	}
	if len(deletedIDs) > 0 {
		for k, as := range p.cms.Autosaves {
			if slices.Contains(deletedIDs, as.ContentID) {
				delete(p.cms.Autosaves, k)
			}
		}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return 0, err
		}
	}
	p.cms.mu.Unlock()

	if len(deletedIDs) > 0 {
		_ = p.recordAudit(ctx, pr, "cms.trash_emptied", "cms:"+ct.Slug, strings.Join(deletedIDs, ","),
			fmt.Sprintf("Emptied %d trashed %s entries", len(deletedIDs), ct.Slug), nil)
	}
	return len(deletedIDs), nil
}

// ContentStatusCounts summarizes per-tab counts on a WordPress-style content list screen.
type ContentStatusCounts struct {
	All       int `json:"all"` // Excludes trash
	Mine      int `json:"mine"`
	Published int `json:"published"`
	Draft     int `json:"draft"`
	InReview  int `json:"in_review"`
	Scheduled int `json:"scheduled"`
	Archived  int `json:"archived"`
	Trash     int `json:"trash"`
}

// ContentListQuery specifies status-tab, discrete filters, search, sorting, and pagination for CMS list tables.
type ContentListQuery struct {
	TenantID      string            `json:"tenant_id,omitempty"`
	ContentType   string            `json:"content_type"`
	Status        string            `json:"status,omitempty"` // ""/"all" (non-trash), "mine", "published", "draft", "in_review"/"pending", "scheduled", "archived", "trash"
	CurrentUserID string            `json:"current_user_id,omitempty"`
	AuthorID      string            `json:"author_id,omitempty"`
	TermID        string            `json:"term_id,omitempty"`
	Month         string            `json:"month,omitempty"` // YYYY-MM
	Locale        string            `json:"locale,omitempty"`
	FieldFilters  map[string]string `json:"field_filters,omitempty"`
	Search        string            `json:"search,omitempty"`
	SortField     string            `json:"sort_field,omitempty"` // title | author | date | comments | menu_order | acf:<field_name>
	SortDesc      bool              `json:"sort_desc"`
	Page          int               `json:"page"`
	PerPage       int               `json:"per_page"`
}

// ContentListResult holds paginated CMS items, tab counts, comment counts, and available date-filter months.
type ContentListResult struct {
	Items           []ContentItem       `json:"items"`
	Total           int                 `json:"total"`
	Page            int                 `json:"page"`
	PerPage         int                 `json:"per_page"`
	TotalPages      int                 `json:"total_pages"`
	Counts          ContentStatusCounts `json:"counts"`
	CommentCounts   map[string]int      `json:"comment_counts"`
	AvailableMonths []string            `json:"available_months"`
}

// QueryContent executes a WordPress-parity CMS list query with status tabs, Mine view, taxonomy/author/month filters, sorting, and pagination.
func (p *Panel) QueryContent(pr *Principal, q ContentListQuery) ContentListResult {
	tid := q.TenantID
	if tid == "" {
		tid = effectiveTenantID(pr, true)
	}
	curUID := q.CurrentUserID
	if curUID == "" && pr != nil {
		curUID = pr.ID
	}
	cType := Slugify(q.ContentType)
	statusTab := strings.ToLower(strings.TrimSpace(q.Status))
	if statusTab == "pending" {
		statusTab = string(StatusInReview)
	}
	needle := strings.ToLower(strings.TrimSpace(q.Search))
	authorFlt := strings.TrimSpace(q.AuthorID)
	termFlt := strings.TrimSpace(q.TermID)
	monthFlt := strings.TrimSpace(q.Month)
	locFlt := strings.ToLower(strings.TrimSpace(q.Locale))

	canReadPrivate := p.PrincipalHasCapability(pr, "read_private_posts")
	if cType == "page" {
		canReadPrivate = p.PrincipalHasCapability(pr, "read_private_pages")
	}

	var counts ContentStatusCounts
	monthsSet := make(map[string]bool)
	commentCounts := make(map[string]int)
	authorNames := make(map[string]string)

	matchSite := p.contentSiteMatcher(tid)
	p.cms.mu.RLock()
	for _, u := range p.cms.Users {
		if u.DisplayName != "" {
			authorNames[u.ID] = u.DisplayName
		} else {
			authorNames[u.ID] = u.Username
		}
	}
	for _, cm := range p.cms.Comments {
		if matchSite(cm.TenantID) && (cm.Status == "approved" || cm.Status == "pending") {
			commentCounts[cm.ContentID]++
		}
	}

	var matched []ContentItem
	for _, it := range p.cms.Content {
		if cType != "" && it.Type != cType {
			continue
		}
		if !matchSite(it.TenantID) {
			continue
		}
		if it.Visibility == "private" && !canReadPrivate && (curUID == "" || it.AuthorID != curUID) {
			continue
		}
		if it.AuthorName == "" && authorNames[it.AuthorID] != "" {
			it.AuthorName = authorNames[it.AuthorID]
		}

		refDate := it.CreatedAt
		if it.PublishedAt != nil {
			refDate = *it.PublishedAt
		}
		if !refDate.IsZero() {
			monthsSet[refDate.UTC().Format("2006-01")] = true
		}

		// Tab counts are computed prior to status/search/discrete filters, matching WordPress WP_Posts_List_Table
		if it.Status == StatusTrash {
			counts.Trash++
		} else {
			counts.All++
			if curUID != "" && it.AuthorID == curUID {
				counts.Mine++
			}
			switch it.Status {
			case StatusPublished:
				counts.Published++
			case StatusDraft:
				counts.Draft++
			case StatusInReview:
				counts.InReview++
			case StatusScheduled:
				counts.Scheduled++
			case StatusArchived:
				counts.Archived++
			}
		}

		// Apply status tab
		switch statusTab {
		case "", "all":
			if it.Status == StatusTrash {
				continue
			}
		case "mine":
			if it.Status == StatusTrash || curUID == "" || it.AuthorID != curUID {
				continue
			}
		case string(StatusTrash):
			if it.Status != StatusTrash {
				continue
			}
		default:
			if string(it.Status) != statusTab {
				continue
			}
		}

		if authorFlt != "" && it.AuthorID != authorFlt {
			continue
		}
		if termFlt != "" && !slices.Contains(it.TermIDs, termFlt) {
			continue
		}
		if monthFlt != "" && refDate.UTC().Format("2006-01") != monthFlt {
			continue
		}
		if locFlt != "" && it.Locale != locFlt && (it.Translations == nil || it.Translations[locFlt].Title == "") {
			continue
		}
		if len(q.FieldFilters) > 0 && !contentMatchesACFFieldFilters(it, q.FieldFilters) {
			continue
		}
		if needle != "" && !contentMatchesSearch(it, needle) {
			continue
		}
		matched = append(matched, it)
	}
	p.cms.mu.RUnlock()

	months := make([]string, 0, len(monthsSet))
	for m := range monthsSet {
		months = append(months, m)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(months)))

	sortField := strings.ToLower(strings.TrimSpace(q.SortField))
	sortDesc := q.SortDesc
	if sortField == "" {
		sortDesc = true
	}

	sort.Slice(matched, func(i, j int) bool {
		a, b := matched[i], matched[j]
		if sortField == "" && statusTab != string(StatusTrash) && a.Sticky != b.Sticky {
			return a.Sticky
		}
		cmp := 0
		switch {
		case sortField == "title":
			cmp = strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		case sortField == "author":
			cmp = strings.Compare(strings.ToLower(a.AuthorID), strings.ToLower(b.AuthorID))
		case sortField == "comments":
			cmp = commentCounts[a.ID] - commentCounts[b.ID]
		case sortField == "menu_order":
			cmp = a.MenuOrder - b.MenuOrder
		case strings.HasPrefix(sortField, "acf:"):
			fk := strings.TrimPrefix(sortField, "acf:")
			cmp = compareACFFieldValues(a.Fields[fk], b.Fields[fk])
		default:
			if a.UpdatedAt.Before(b.UpdatedAt) {
				cmp = -1
			} else if a.UpdatedAt.After(b.UpdatedAt) {
				cmp = 1
			}
		}
		if cmp == 0 {
			return a.ID < b.ID
		}
		if sortDesc {
			return cmp > 0
		}
		return cmp < 0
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
	var pageItems []ContentItem
	if start < total {
		pageItems = matched[start:end]
	}

	return ContentListResult{
		Items:           pageItems,
		Total:           total,
		Page:            page,
		PerPage:         perPage,
		TotalPages:      totalPages,
		Counts:          counts,
		CommentCounts:   commentCounts,
		AvailableMonths: months,
	}
}

func contentMatchesSearch(it ContentItem, needle string) bool {
	if strings.Contains(strings.ToLower(it.Title), needle) ||
		strings.Contains(strings.ToLower(it.Slug), needle) ||
		strings.Contains(strings.ToLower(it.Excerpt), needle) ||
		strings.Contains(strings.ToLower(it.AuthorID), needle) ||
		strings.Contains(strings.ToLower(it.AuthorName), needle) {
		return true
	}
	for _, blk := range it.Blocks {
		if strings.Contains(strings.ToLower(blk.Text), needle) || strings.Contains(strings.ToLower(blk.Caption), needle) {
			return true
		}
	}
	if len(it.Fields) > 0 && acfValueContainsNeedle(it.Fields, needle) {
		return true
	}
	return false
}

// QuickEditInput carries fields editable inline from a CMS list row without opening Block Studio.
type QuickEditInput struct {
	Title           string         `json:"title,omitempty"`
	Slug            string         `json:"slug,omitempty"`
	Date            string         `json:"date,omitempty"`
	Status          string         `json:"status,omitempty"`
	Visibility      string         `json:"visibility,omitempty"`
	Password        string         `json:"password,omitempty"`
	Sticky          *bool          `json:"sticky,omitempty"`
	CommentStatus   string         `json:"comment_status,omitempty"`
	AuthorID        string         `json:"author_id,omitempty"`
	ParentID        *string        `json:"parent_id,omitempty"`
	MenuOrder       *int           `json:"menu_order,omitempty"`
	PageTemplate    string         `json:"page_template,omitempty"`
	HasPageTemplate bool           `json:"has_page_template,omitempty"`
	TermIDs         []string       `json:"term_ids,omitempty"`
	ReplaceTerms    bool           `json:"replace_terms,omitempty"`
	TagNames        string         `json:"tag_names,omitempty"`
	HasTagNames     bool           `json:"has_tag_names,omitempty"`
	Fields          map[string]any `json:"fields,omitempty"`
}

// QuickUpdateContent performs an inline WordPress-style Quick Edit on an existing ContentItem.
func (p *Panel) QuickUpdateContent(ctx context.Context, pr *Principal, contentType, id string, in QuickEditInput) (ContentItem, error) {
	cType := Slugify(contentType)
	p.mu.RLock()
	ct, ok := p.contentTypes[cType]
	p.mu.RUnlock()
	if !ok {
		return ContentItem{}, ErrNotFound
	}
	tid := effectiveTenantID(pr, true)
	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}

	p.cms.mu.RLock()
	existing, exists := p.cms.Content[id]
	p.cms.mu.RUnlock()
	if !exists || existing.Type != ct.Slug || (tid != "" && existing.TenantID != "" && existing.TenantID != tid) {
		return ContentItem{}, ErrNotFound
	}

	targetStatus := existing.Status
	if strings.TrimSpace(in.Status) != "" {
		targetStatus = ContentStatus(strings.TrimSpace(in.Status))
		if !ValidContentStatus(targetStatus) {
			ve := &ValidationError{}
			ve.Add("status", fmt.Sprintf("Invalid status %q", in.Status))
			return ContentItem{}, ve
		}
	}
	if err := p.checkContentAuthz(ctx, pr, "cms.save", ct, &existing, targetStatus, strings.TrimSpace(in.AuthorID)); err != nil {
		return ContentItem{}, err
	}
	if targetStatus != existing.Status {
		if err := p.checkContentAuthz(ctx, pr, "cms.transition", ct, &existing, targetStatus, ""); err != nil {
			return ContentItem{}, err
		}
		if !CanTransitionContentStatus(existing.Status, targetStatus) {
			return ContentItem{}, fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, existing.Status, targetStatus)
		}
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = existing.Title
	}
	slug := existing.Slug
	if strings.TrimSpace(in.Slug) != "" {
		slug = Slugify(in.Slug)
	}
	if slug == "" {
		ve := &ValidationError{}
		ve.Add("slug", "Valid URL slug is required")
		return ContentItem{}, ve
	}

	var pwHash = existing.PasswordHash
	vis := existing.Visibility
	if strings.TrimSpace(in.Visibility) != "" {
		vis = normalizeVisibility(in.Visibility)
	}
	if vis == "password" && strings.TrimSpace(in.Password) != "" {
		h, err := HashAdminPassword(in.Password)
		if err != nil {
			ve := &ValidationError{}
			ve.Add("password", err.Error())
			return ContentItem{}, ve
		}
		pwHash = h
	} else if vis != "password" {
		pwHash = ""
	}

	var coercedQuickACF map[string]any
	if len(in.Fields) > 0 {
		coercedQuickACF = p.prepareQuickOrBulkACFFields(ctx, pr, ct.Slug, existing.TenantID, in.Fields)
	}
	var resolvedTagIDs []string
	if in.HasTagNames {
		resolvedTagIDs = p.resolveOrCreateTagTermIDs(existing.TenantID, in.TagNames)
	}
	parsedDate, hasParsedDate := parseQuickEditDate(in.Date)

	now := time.Now().UTC()
	p.cms.mu.Lock()
	cur, stillExists := p.cms.Content[id]
	if !stillExists {
		p.cms.mu.Unlock()
		return ContentItem{}, ErrNotFound
	}
	for _, other := range p.cms.Content {
		if other.ID != cur.ID && other.Type == ct.Slug && other.TenantID == cur.TenantID && other.Slug == slug {
			p.cms.mu.Unlock()
			ve := &ValidationError{}
			ve.Add("slug", fmt.Sprintf("Slug %q is already in use for %s", slug, ct.Slug))
			return ContentItem{}, ve
		}
	}
	if in.ParentID != nil && strings.TrimSpace(*in.ParentID) != "" && wouldCreateParentCycle(p.cms.Content, cur.ID, *in.ParentID) {
		p.cms.mu.Unlock()
		ve := &ValidationError{}
		ve.Add("parent_id", "Cannot assign a descendant or the item itself as parent")
		return ContentItem{}, ve
	}
	prev := cur
	prevRevs := slices.Clone(p.cms.Revisions[id])

	if cur.Status == StatusPublished && cur.Slug != "" && cur.Slug != slug {
		cur.Fields = appendOldSlugToFields(cur.Fields, cur.Slug, slug)
	}
	cur.Title = title
	cur.Slug = slug
	cur.Visibility = vis
	cur.PasswordHash = pwHash
	if in.Sticky != nil {
		cur.Sticky = *in.Sticky
	}
	if strings.TrimSpace(in.CommentStatus) != "" {
		cur.CommentStatus = normalizeCommentStatus(in.CommentStatus)
	}
	if strings.TrimSpace(in.AuthorID) != "" {
		cur.AuthorID = strings.TrimSpace(in.AuthorID)
		if u, ok := p.cms.Users[cur.AuthorID]; ok && u.DisplayName != "" {
			cur.AuthorName = u.DisplayName
		}
	}
	if in.ParentID != nil && *in.ParentID != cur.ID {
		cur.ParentID = strings.TrimSpace(*in.ParentID)
	}
	if in.MenuOrder != nil {
		cur.MenuOrder = *in.MenuOrder
	}
	if in.HasPageTemplate {
		if cur.Fields == nil {
			cur.Fields = make(Record)
		}
		if strings.TrimSpace(in.PageTemplate) == "" {
			delete(cur.Fields, "page_template")
		} else {
			cur.Fields["page_template"] = strings.TrimSpace(in.PageTemplate)
		}
	}
	if in.ReplaceTerms && in.HasTagNames {
		var merged []string
		for _, tidItem := range in.TermIDs {
			if tm, ok := p.cms.Terms[tidItem]; ok && tm.Taxonomy == "tag" {
				continue
			}
			if tidItem != "" && !slices.Contains(merged, tidItem) {
				merged = append(merged, tidItem)
			}
		}
		for _, tagID := range resolvedTagIDs {
			if tagID != "" && !slices.Contains(merged, tagID) {
				merged = append(merged, tagID)
			}
		}
		cur.TermIDs = merged
	} else if in.HasTagNames {
		var merged []string
		for _, tidItem := range cur.TermIDs {
			if tm, ok := p.cms.Terms[tidItem]; ok && tm.Taxonomy == "tag" {
				continue
			}
			if tidItem != "" && !slices.Contains(merged, tidItem) {
				merged = append(merged, tidItem)
			}
		}
		for _, tagID := range resolvedTagIDs {
			if tagID != "" && !slices.Contains(merged, tagID) {
				merged = append(merged, tagID)
			}
		}
		cur.TermIDs = merged
	} else if in.ReplaceTerms {
		cur.TermIDs = slices.Clone(in.TermIDs)
	}
	if len(coercedQuickACF) > 0 {
		if cur.Fields == nil {
			cur.Fields = make(Record)
		}
		for k, v := range coercedQuickACF {
			cur.Fields[k] = v
		}
	}
	if targetStatus != cur.Status {
		if targetStatus == StatusPublished && cur.PublishedAt == nil {
			cur.PublishedAt = &now
			cur.PublishAt = nil
		}
		cur.Status = targetStatus
	}
	if hasParsedDate {
		dt := parsedDate
		if cur.Status == StatusScheduled {
			cur.PublishAt = &dt
		} else if cur.Status == StatusPublished {
			cur.PublishedAt = &dt
		} else {
			cur.CreatedAt = dt
		}
	}
	cur.CurrentRevision++
	cur.UpdatedAt = now
	p.cms.Content[id] = cur
	p.cms.Revisions[id] = append(p.cms.Revisions[id], ContentRevision{
		Revision:      cur.CurrentRevision,
		ContentID:     cur.ID,
		Title:         cur.Title,
		Slug:          cur.Slug,
		Excerpt:       cur.Excerpt,
		Status:        cur.Status,
		Visibility:    cur.Visibility,
		Sticky:        cur.Sticky,
		CommentStatus: cur.CommentStatus,
		MenuOrder:     cur.MenuOrder,
		Blocks:        slices.Clone(cur.Blocks),
		Fields:        cloneRecord(cur.Fields),
		TermIDs:       slices.Clone(cur.TermIDs),
		AuthorID:      actorID,
		ChangeNote:    "Quick Edit update",
		CreatedAt:     now,
	})
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Content[id] = prev
		p.cms.Revisions[id] = prevRevs
		p.cms.mu.Unlock()
		return ContentItem{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "cms.quick_edited", "cms:"+ct.Slug, cur.ID, fmt.Sprintf("Quick edited %s %q (v%d)", ct.Slug, cur.Title, cur.CurrentRevision), nil); err != nil {
		return ContentItem{}, err
	}
	return cur, nil
}

// BulkEditInput describes a WordPress-style bulk list action or multi-field Bulk Edit across selected IDs.
type BulkEditInput struct {
	Action        string         `json:"action"` // trash | restore | delete_permanently | publish | draft | in_review | bulk_edit
	IDs           []string       `json:"ids"`
	Status        string         `json:"status,omitempty"`         // Optional for bulk_edit ("", "no_change", "published", "draft", "in_review", "private")
	Visibility    string         `json:"visibility,omitempty"`     // Optional for bulk_edit ("", "public", "private")
	AuthorID      string         `json:"author_id,omitempty"`      // Optional for bulk_edit
	CommentStatus string         `json:"comment_status,omitempty"` // "" | "open" | "closed"
	Sticky        string         `json:"sticky,omitempty"`         // "" | "sticky" | "unsticky"
	ParentID      *string        `json:"parent_id,omitempty"`      // Optional for hierarchical bulk_edit
	PageTemplate  string         `json:"page_template,omitempty"`  // Optional for page/CPT bulk_edit ("__no_change__" = skip)
	AddTermIDs    []string       `json:"add_term_ids,omitempty"`   // Appends categories/tags without wiping existing terms
	TagNames      string         `json:"tag_names,omitempty"`      // Appends comma-separated tags without wiping existing terms
	Fields        map[string]any `json:"fields,omitempty"`         // Optional BulkEditable ACF fields
}

// BulkContentAction authorizes all target items up-front and executes a batch editorial operation.
func (p *Panel) BulkContentAction(ctx context.Context, pr *Principal, contentType string, in BulkEditInput, confirmed bool) (int, error) {
	cType := Slugify(contentType)
	p.mu.RLock()
	ct, ok := p.contentTypes[cType]
	p.mu.RUnlock()
	if !ok {
		return 0, ErrNotFound
	}
	var cleanIDs []string
	for _, rawID := range in.IDs {
		id := strings.TrimSpace(rawID)
		if id != "" && !slices.Contains(cleanIDs, id) {
			cleanIDs = append(cleanIDs, id)
		}
	}
	if len(cleanIDs) == 0 {
		return 0, errors.New("admin: select at least one item for bulk action")
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	tid := effectiveTenantID(pr, true)

	// Pre-authorize every item before mutating any record so partial unauthorized batch edits never happen.
	p.cms.mu.RLock()
	items := make([]ContentItem, 0, len(cleanIDs))
	for _, id := range cleanIDs {
		it, exists := p.cms.Content[id]
		if !exists || it.Type != ct.Slug || (tid != "" && it.TenantID != "" && it.TenantID != tid) {
			p.cms.mu.RUnlock()
			return 0, ErrNotFound
		}
		items = append(items, it)
	}
	p.cms.mu.RUnlock()

	for i := range items {
		ex := &items[i]
		switch act {
		case "trash":
			if err := p.checkContentAuthz(ctx, pr, "cms.trash", ct, ex, StatusTrash, ""); err != nil {
				return 0, err
			}
		case "restore":
			if err := p.checkContentAuthz(ctx, pr, "cms.trash", ct, ex, StatusDraft, ""); err != nil {
				return 0, err
			}
		case "delete_permanently":
			if !confirmed {
				return 0, ErrConfirmationRequired
			}
			if err := p.checkContentAuthz(ctx, pr, "cms.delete", ct, ex, StatusTrash, ""); err != nil {
				return 0, err
			}
		case "publish":
			if err := p.checkContentAuthz(ctx, pr, "cms.transition", ct, ex, StatusPublished, ""); err != nil {
				return 0, err
			}
		case "draft":
			if err := p.checkContentAuthz(ctx, pr, "cms.transition", ct, ex, StatusDraft, ""); err != nil {
				return 0, err
			}
		case "in_review":
			if err := p.checkContentAuthz(ctx, pr, "cms.transition", ct, ex, StatusInReview, ""); err != nil {
				return 0, err
			}
		case "bulk_edit":
			targetSt := ex.Status
			if in.Status != "" && in.Status != "no_change" && in.Status != "private" {
				targetSt = ContentStatus(in.Status)
			} else if in.Status == "private" && ex.Status == StatusDraft {
				targetSt = StatusPublished
			}
			if err := p.checkContentAuthz(ctx, pr, "cms.save", ct, ex, targetSt, in.AuthorID); err != nil {
				return 0, err
			}
			if targetSt != ex.Status {
				if err := p.checkContentAuthz(ctx, pr, "cms.transition", ct, ex, targetSt, ""); err != nil {
					return 0, err
				}
			}
		default:
			return 0, fmt.Errorf("admin: unsupported bulk action %q", act)
		}
	}

	var bulkExtraTagIDs []string
	if act == "bulk_edit" && strings.TrimSpace(in.TagNames) != "" {
		bulkExtraTagIDs = p.resolveOrCreateTagTermIDs(tid, in.TagNames)
	}

	affected := 0
	for _, it := range items {
		switch act {
		case "trash":
			if _, err := p.TrashContent(ctx, pr, ct.Slug, it.ID); err != nil {
				return affected, err
			}
		case "restore":
			if _, err := p.RestoreContent(ctx, pr, ct.Slug, it.ID); err != nil {
				return affected, err
			}
		case "delete_permanently":
			if err := p.DeleteContent(ctx, pr, ct.Slug, it.ID, true); err != nil {
				return affected, err
			}
		case "publish":
			if _, err := p.TransitionContent(ctx, pr, ct.Slug, it.ID, StatusPublished, nil); err != nil {
				return affected, err
			}
		case "draft":
			if _, err := p.TransitionContent(ctx, pr, ct.Slug, it.ID, StatusDraft, nil); err != nil {
				return affected, err
			}
		case "in_review":
			if _, err := p.TransitionContent(ctx, pr, ct.Slug, it.ID, StatusInReview, nil); err != nil {
				return affected, err
			}
		case "bulk_edit":
			qe := QuickEditInput{
				AuthorID:      in.AuthorID,
				CommentStatus: in.CommentStatus,
				Visibility:    in.Visibility,
				ParentID:      in.ParentID,
			}
			if in.Status == "private" {
				qe.Visibility = "private"
				if it.Status == StatusDraft {
					qe.Status = string(StatusPublished)
				}
			} else if in.Status != "" && in.Status != "no_change" {
				qe.Status = in.Status
			}
			if in.PageTemplate != "" && in.PageTemplate != "__no_change__" {
				if in.PageTemplate == "__default__" {
					qe.PageTemplate = ""
				} else {
					qe.PageTemplate = in.PageTemplate
				}
				qe.HasPageTemplate = true
			}
			if in.Sticky == "sticky" || in.Sticky == "true" {
				t := true
				qe.Sticky = &t
			} else if in.Sticky == "unsticky" || in.Sticky == "false" {
				f := false
				qe.Sticky = &f
			}
			addIDs := slices.Clone(in.AddTermIDs)
			for _, xid := range bulkExtraTagIDs {
				if xid != "" && !slices.Contains(addIDs, xid) {
					addIDs = append(addIDs, xid)
				}
			}
			if len(addIDs) > 0 {
				merged := slices.Clone(it.TermIDs)
				for _, tidAdd := range addIDs {
					if tidAdd != "" && !slices.Contains(merged, tidAdd) {
						merged = append(merged, tidAdd)
					}
				}
				qe.TermIDs = merged
				qe.ReplaceTerms = true
			}
			if len(in.Fields) > 0 {
				qe.Fields = in.Fields
			}
			if _, err := p.QuickUpdateContent(ctx, pr, ct.Slug, it.ID, qe); err != nil {
				return affected, err
			}
		}
		affected++
	}
	return affected, nil
}

// UpdateTerm edits an existing Taxonomy Term's name, slug, parent_id, and description, enforcing cycle-free hierarchy.
func (p *Panel) UpdateTerm(ctx context.Context, pr *Principal, termID, name, slug, parentID, desc string) (Term, error) {
	if err := p.checkCapability(ctx, pr, "taxonomy.update", "taxonomies", "manage_categories"); err != nil {
		return Term{}, err
	}
	tid := effectiveTenantID(pr, true)

	p.cms.mu.Lock()
	tm, ok := p.cms.Terms[termID]
	if !ok || (tid != "" && tm.TenantID != "" && tm.TenantID != tid) {
		p.cms.mu.Unlock()
		return Term{}, ErrNotFound
	}
	p.mu.RLock()
	txSpec := p.taxonomies[tm.Taxonomy]
	p.mu.RUnlock()

	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = tm.Name
	}
	cleanSlug := Slugify(slug)
	if cleanSlug == "" {
		cleanSlug = Slugify(cleanName)
	}
	cleanParent := strings.TrimSpace(parentID)
	if !txSpec.Hierarchical && cleanParent != "" {
		p.cms.mu.Unlock()
		return Term{}, fmt.Errorf("admin: taxonomy %q is flat and does not allow parent_id", tm.Taxonomy)
	}
	if err := validateTaxonomyParentNoCycle(p.cms.Terms, termID, cleanParent, tm.Taxonomy, tid); err != nil {
		p.cms.mu.Unlock()
		return Term{}, err
	}
	prev := tm
	tm.Name = cleanName
	tm.Slug = cleanSlug
	tm.ParentID = cleanParent
	tm.Description = strings.TrimSpace(desc)
	p.cms.Terms[termID] = tm
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Terms[termID] = prev
		p.cms.mu.Unlock()
		return Term{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "taxonomy.term.updated", "taxonomy:"+tm.Taxonomy, termID, fmt.Sprintf("Updated %s term %q", tm.Taxonomy, tm.Name), nil); err != nil {
		return Term{}, err
	}
	return tm, nil
}

// BulkDeleteTerms deletes multiple taxonomy terms and cleans up ContentItem references.
func (p *Panel) BulkDeleteTerms(ctx context.Context, pr *Principal, termIDs []string) (int, error) {
	if err := p.checkCapability(ctx, pr, "taxonomy.delete", "taxonomies", "manage_categories"); err != nil {
		return 0, err
	}
	deleted := 0
	for _, id := range termIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if err := p.DeleteTerm(ctx, pr, id); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

// CountTermUsage returns how many non-trashed ContentItems reference each taxonomy term ID.
func (p *Panel) CountTermUsage(tenantID string) map[string]int {
	counts := make(map[string]int)
	if p.cms == nil {
		return counts
	}
	p.cms.mu.RLock()
	for _, it := range p.cms.Content {
		if it.Status == StatusTrash {
			continue
		}
		if tenantID != "" && it.TenantID != "" && it.TenantID != tenantID {
			continue
		}
		for _, tid := range it.TermIDs {
			counts[tid]++
		}
	}
	p.cms.mu.RUnlock()
	return counts
}

// StartScheduler starts an explicit, context-governed scheduled-publishing worker.
// Importing package admin or calling New never starts background goroutines; callers opt in
// by invoking StartScheduler(ctx, interval). On startup, StartScheduler immediately runs a
// catch-up PublishDueScheduled pass so missed schedules across process restarts recover immediately,
// then ticks until ctx is cancelled and closes the returned channel upon clean exit.
func (p *Panel) StartScheduler(ctx context.Context, interval time.Duration) <-chan struct{} {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	done := make(chan struct{})
	sysPr := &Principal{
		ID:           "scheduled-publisher",
		Name:         "Scheduled Publisher",
		IsSuperAdmin: true,
	}

	// Run synchronous catch-up recovery pass before returning so restart recovery is deterministic.
	nowBoot := time.Now().UTC()
	_, _ = p.PublishDueScheduled(ctx, sysPr, nowBoot)
	_ = p.TickDueCronEvents(ctx, "", nowBoot)

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case tickNow := <-ticker.C:
				utcNow := tickNow.UTC()
				_, _ = p.PublishDueScheduled(ctx, sysPr, utcNow)
				_ = p.TickDueCronEvents(ctx, "", utcNow)
			}
		}
	}()
	return done
}
