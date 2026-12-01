package admin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// MediaUsageRef describes a CMS ContentItem referencing a MediaItem (as Featured Image, inline Image block, or Media field).
type MediaUsageRef struct {
	ContentID   string        `json:"content_id"`
	ContentType string        `json:"content_type"`
	Title       string        `json:"title"`
	Status      ContentStatus `json:"status"`
	UsageKind   string        `json:"usage_kind"` // featured_image | block_image | custom_field
}

// MediaQuery specifies view mode, MIME group, month, search, and pagination for the Media Library.
type MediaQuery struct {
	TenantID     string `json:"tenant_id,omitempty"`
	Mode         string `json:"mode,omitempty"`          // grid (default) | list
	MIMEFilter   string `json:"mime,omitempty"`          // ""/"all" | image | document | audio | video | unattached | mine
	AuthorFilter string `json:"author_filter,omitempty"` // optional uploader ID filter
	SortField    string `json:"sort_field,omitempty"`    // date (default) | title | author
	SortDesc     bool   `json:"sort_desc,omitempty"`
	Month        string `json:"month,omitempty"`
	Search       string `json:"search,omitempty"`
	Page         int    `json:"page"`
	PerPage      int    `json:"per_page"`
	// V9 virtual folder & smart view filters. FolderID "_unfiled" selects media without a folder.
	FolderID          string `json:"folder_id,omitempty"`
	IncludeSubfolders bool   `json:"include_subfolders,omitempty"`
	SmartFilter       string `json:"smart_filter,omitempty"` // unattached | offloaded | encrypted | large | deduplicated
}

// MediaListResult holds filtered MediaItems, reference counts, and pagination metadata.
type MediaListResult struct {
	Items           []MediaItem    `json:"items"`
	UsageCounts     map[string]int `json:"usage_counts"`
	Total           int            `json:"total"`
	Page            int            `json:"page"`
	PerPage         int            `json:"per_page"`
	TotalPages      int            `json:"total_pages"`
	Mode            string         `json:"mode"`
	AvailableMonths []string       `json:"available_months"`
}

// MediaUploadSession tracks an in-progress chunked/resumable media upload so interrupted uploads
// can resume from ReceivedBytes or be cleanly aborted without leaving corrupt partial assets.
type MediaUploadSession struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id,omitempty"`
	ActorID       string    `json:"actor_id"`
	Filename      string    `json:"filename"`
	Title         string    `json:"title,omitempty"`
	AltText       string    `json:"alt_text,omitempty"`
	Caption       string    `json:"caption,omitempty"`
	Description   string    `json:"description,omitempty"`
	TotalBytes    int64     `json:"total_bytes"`
	ReceivedBytes int64     `json:"received_bytes"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	buf           []byte
}

type uploadSessionRegistry struct {
	mu       sync.Mutex
	maxCount int
	ttl      time.Duration
	sessions map[string]*MediaUploadSession
}

func newUploadSessionRegistry() *uploadSessionRegistry {
	return &uploadSessionRegistry{
		maxCount: 64,
		ttl:      30 * time.Minute,
		sessions: make(map[string]*MediaUploadSession),
	}
}

func (r *uploadSessionRegistry) sweepExpiredLocked(now time.Time) {
	for id, s := range r.sessions {
		if now.After(s.ExpiresAt) {
			s.buf = nil
			delete(r.sessions, id)
		}
	}
}

// FindMediaUsage returns all non-trashed ContentItems referencing mediaID (or its blob URL).
func (p *Panel) FindMediaUsage(tenantID, mediaID string) []MediaUsageRef {
	id := strings.TrimSpace(mediaID)
	if id == "" || p.cms == nil {
		return nil
	}
	blobNeedle := "/media/" + id + "/blob"
	var refs []MediaUsageRef

	p.cms.mu.RLock()
	var explicitAttachedID string
	if meta, hasMeta := p.cms.MediaMeta[id]; hasMeta && meta.CustomFields != nil {
		if cid, ok := meta.CustomFields["attached_content_id"].(string); ok {
			explicitAttachedID = strings.TrimSpace(cid)
		}
	}
	for _, it := range p.cms.Content {
		if it.Status == StatusTrash {
			continue
		}
		if tenantID != "" && it.TenantID != "" && it.TenantID != tenantID {
			continue
		}
		addedKind := ""
		if explicitAttachedID != "" && it.ID == explicitAttachedID {
			addedKind = "attached"
		}
		if addedKind == "" && it.FeaturedMediaID == id {
			addedKind = "featured_image"
		}
		if addedKind == "" {
			for _, blk := range it.Blocks {
				if strings.Contains(blk.URL, blobNeedle) || (blk.Attrs != nil && blk.Attrs["media_id"] == id) {
					addedKind = "block_image"
					break
				}
			}
		}
		if addedKind == "" && it.Fields != nil {
			for _, fv := range it.Fields {
				sv := fmt.Sprint(fv)
				if sv == id || strings.Contains(sv, blobNeedle) {
					addedKind = "custom_field"
					break
				}
			}
		}
		if addedKind != "" {
			refs = append(refs, MediaUsageRef{
				ContentID:   it.ID,
				ContentType: it.Type,
				Title:       it.Title,
				Status:      it.Status,
				UsageKind:   addedKind,
			})
		}
	}
	p.cms.mu.RUnlock()

	sort.Slice(refs, func(i, j int) bool { return refs[i].ContentID < refs[j].ContentID })
	return refs
}

// QueryMedia lists MediaItems with Grid/List mode, MIME-group filtering, month filtering, search, usage counts, and pagination.
func (p *Panel) QueryMedia(ctx context.Context, pr *Principal, q MediaQuery) (MediaListResult, error) {
	tid := q.TenantID
	if tid == "" {
		tid = effectiveTenantID(pr, true)
	}
	allItems, err := p.media.List(ctx, tid, "")
	if err != nil {
		return MediaListResult{}, err
	}
	allItems = p.v9ApplyOverlays(allItems)
	folderFlt := strings.TrimSpace(q.FolderID)
	smartFlt := strings.ToLower(strings.TrimSpace(q.SmartFilter))
	var folderSet map[string]bool
	if folderFlt != "" && folderFlt != "_unfiled" {
		if q.IncludeSubfolders {
			folderSet = v9FolderDescendants(p.v9FolderMap(tid), folderFlt)
		} else {
			folderSet = map[string]bool{folderFlt: true}
		}
	}

	usageCounts := make(map[string]int, len(allItems))
	monthsSet := make(map[string]bool)
	for _, m := range allItems {
		if !m.CreatedAt.IsZero() {
			monthsSet[m.CreatedAt.UTC().Format("2006-01")] = true
		}
		usageCounts[m.ID] = len(p.FindMediaUsage(tid, m.ID))
	}

	needle := strings.ToLower(strings.TrimSpace(q.Search))
	mimeFlt := strings.ToLower(strings.TrimSpace(q.MIMEFilter))
	monthFlt := strings.TrimSpace(q.Month)
	trashMap := p.loadMediaTrashMap(tid)

	var filtered []MediaItem
	for _, m := range allItems {
		_, isTrashed := trashMap[m.ID]
		if mimeFlt == "trash" {
			if !isTrashed {
				continue
			}
		} else if isTrashed {
			continue
		}
		switch mimeFlt {
		case "", "all", "trash":
		case "image":
			if !strings.HasPrefix(m.MIMEType, "image/") {
				continue
			}
		case "audio":
			if !strings.HasPrefix(m.MIMEType, "audio/") {
				continue
			}
		case "video":
			if !strings.HasPrefix(m.MIMEType, "video/") {
				continue
			}
		case "document":
			if strings.HasPrefix(m.MIMEType, "image/") || strings.HasPrefix(m.MIMEType, "audio/") || strings.HasPrefix(m.MIMEType, "video/") {
				continue
			}
		case "unattached":
			if usageCounts[m.ID] > 0 {
				continue
			}
		case "mine":
			curUID := ""
			if pr != nil {
				curUID = strings.TrimSpace(pr.ID)
			}
			if curUID == "" || m.UploadedBy != curUID {
				continue
			}
		default:
			if m.MIMEType != mimeFlt {
				continue
			}
		}
		if af := strings.TrimSpace(q.AuthorFilter); af != "" && m.UploadedBy != af {
			continue
		}
		if monthFlt != "" && m.CreatedAt.UTC().Format("2006-01") != monthFlt {
			continue
		}
		if folderFlt == "_unfiled" && m.FolderID != "" {
			continue
		}
		if folderSet != nil && !folderSet[m.FolderID] {
			continue
		}
		if smartFlt != "" && !v9MatchesSmartFilter(smartFlt, m, usageCounts[m.ID]) {
			continue
		}
		if needle != "" &&
			!strings.Contains(strings.ToLower(m.Filename), needle) &&
			!strings.Contains(strings.ToLower(m.Title), needle) &&
			!strings.Contains(strings.ToLower(m.AltText), needle) &&
			!strings.Contains(strings.ToLower(m.Caption), needle) &&
			!strings.Contains(strings.ToLower(m.Description), needle) &&
			!strings.Contains(strings.ToLower(strings.Join(m.Tags, " ")), needle) {
			continue
		}
		filtered = append(filtered, m)
	}

	months := make([]string, 0, len(monthsSet))
	for mo := range monthsSet {
		months = append(months, mo)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(months)))

	if sf := strings.ToLower(strings.TrimSpace(q.SortField)); sf != "" {
		sort.SliceStable(filtered, func(i, j int) bool {
			a, b := filtered[i], filtered[j]
			var less bool
			switch sf {
			case "title", "file":
				ta, tb := strings.ToLower(a.Title), strings.ToLower(b.Title)
				if ta == "" {
					ta = strings.ToLower(a.Filename)
				}
				if tb == "" {
					tb = strings.ToLower(b.Filename)
				}
				less = ta < tb
			case "author":
				less = strings.ToLower(a.UploadedBy) < strings.ToLower(b.UploadedBy)
			default:
				less = a.CreatedAt.Before(b.CreatedAt)
			}
			if q.SortDesc {
				return !less
			}
			return less
		})
	}

	mode := "grid"
	if strings.EqualFold(strings.TrimSpace(q.Mode), "list") {
		mode = "list"
	}
	perPage := q.PerPage
	if perPage <= 0 {
		perPage = 24
	}
	if perPage > 200 {
		perPage = 200
	}
	total := len(filtered)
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
	var pageItems []MediaItem
	if start < total {
		pageItems = filtered[start:end]
	}

	return MediaListResult{
		Items:           pageItems,
		UsageCounts:     usageCounts,
		Total:           total,
		Page:            page,
		PerPage:         perPage,
		TotalPages:      totalPages,
		Mode:            mode,
		AvailableMonths: months,
	}, nil
}

// UpdateMediaDetails updates Title, AltText, Caption, and Description on an existing MediaItem.
func (p *Panel) UpdateMediaDetails(ctx context.Context, pr *Principal, id, title, altText, caption, description string) (MediaItem, error) {
	if err := p.checkCapability(ctx, pr, "media.update", "media", "upload_files"); err != nil {
		return MediaItem{}, err
	}
	tid := effectiveTenantID(pr, true)
	existing, _, err := p.media.Get(ctx, tid, id)
	if err != nil {
		return MediaItem{}, err
	}
	if pr != nil && existing.UploadedBy != "" && existing.UploadedBy != pr.ID && !p.PrincipalHasCapability(pr, "delete_files") && !p.PrincipalHasCapability(pr, "edit_others_posts") {
		return MediaItem{}, fmt.Errorf("%w: cannot edit another user's uploaded media attachment", ErrForbidden)
	}

	var updated MediaItem
	if ds, ok := p.media.(DetailedMediaStore); ok {
		updated, err = ds.UpdateDetails(ctx, tid, id, title, altText, caption, description)
	} else {
		updated, err = p.media.UpdateMeta(ctx, tid, id, altText, caption)
	}
	if err != nil {
		return MediaItem{}, err
	}

	if auditErr := p.recordAudit(ctx, pr, "media.updated", "media", id, fmt.Sprintf("Updated attachment details for %q", updated.Filename), nil); auditErr != nil {
		return MediaItem{}, auditErr
	}
	return updated, nil
}

// SafeDeleteMedia enforces capability + ownership checks, explicit confirmation, and active reference protection.
// When the asset is referenced by non-trashed content and force is false, SafeDeleteMedia returns the referencing items
// alongside an ErrConflict error instead of breaking published pages. When force is true, dangling FeaturedMediaID links are cleared.
func (p *Panel) SafeDeleteMedia(ctx context.Context, pr *Principal, id string, confirmed bool, force bool) ([]MediaUsageRef, error) {
	if pr == nil && !p.cfg.AllowUnauthenticated {
		return nil, ErrUnauthenticated
	}
	tid := effectiveTenantID(pr, true)
	existing, _, err := p.media.Get(ctx, tid, id)
	if err != nil {
		return nil, err
	}
	canDeleteAny := p.PrincipalHasCapability(pr, "delete_files")
	canDeleteOwn := pr != nil && existing.UploadedBy != "" && existing.UploadedBy == pr.ID && p.PrincipalHasCapability(pr, "upload_files")
	if !canDeleteAny && !canDeleteOwn {
		return nil, fmt.Errorf("%w: missing capability \"delete_files\" to delete media %s", ErrForbidden, id)
	}
	if err := p.checkAuthz(ctx, pr, "media.delete", "media", "", nil); err != nil {
		return nil, err
	}
	if !confirmed {
		return nil, ErrConfirmationRequired
	}

	refs := p.FindMediaUsage(tid, id)
	if len(refs) > 0 && !force {
		titles := make([]string, 0, len(refs))
		for _, r := range refs {
			titles = append(titles, fmt.Sprintf("%s (%s)", r.Title, r.UsageKind))
		}
		return refs, fmt.Errorf("%w: media asset %q is currently used in %d item(s): %s — detach first or pass force=true",
			ErrConflict, existing.Filename, len(refs), strings.Join(titles, ", "))
	}

	if len(refs) > 0 && force && p.cms != nil {
		p.cms.mu.Lock()
		changed := false
		for cid, it := range p.cms.Content {
			if it.FeaturedMediaID == id && (tid == "" || it.TenantID == "" || it.TenantID == tid) {
				it.FeaturedMediaID = ""
				p.cms.Content[cid] = it
				changed = true
			}
		}
		if changed {
			_ = p.cms.persistLocked()
		}
		p.cms.mu.Unlock()
	}

	if err := p.recordAudit(ctx, pr, "media.deleted", "media", id, fmt.Sprintf("Deleted media asset %q (%s)", existing.Filename, id), nil); err != nil {
		return refs, err
	}
	if err := p.media.Delete(ctx, tid, id); err != nil {
		return refs, err
	}
	p.v9PurgeMediaArtifacts(ctx, id)
	return refs, nil
}

// BulkDeleteMedia deletes multiple media assets using SafeDeleteMedia semantics.
func (p *Panel) BulkDeleteMedia(ctx context.Context, pr *Principal, ids []string, confirmed bool, force bool) (int, error) {
	deleted := 0
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, err := p.SafeDeleteMedia(ctx, pr, id, confirmed, force); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

// InitMediaUploadSession starts a bounded, resumable chunked upload session for large or unreliable network transfers.
func (p *Panel) InitMediaUploadSession(ctx context.Context, pr *Principal, filename, title, altText, caption, description string, totalBytes int64) (MediaUploadSession, error) {
	if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
		return MediaUploadSession{}, err
	}
	if totalBytes < 0 {
		return MediaUploadSession{}, errors.New("admin: total_bytes cannot be negative")
	}
	if totalBytes > p.maxUpBytes {
		return MediaUploadSession{}, ErrPayloadTooLarge
	}
	cleanName := strings.TrimSpace(filename)
	if cleanName == "" {
		cleanName = "upload.bin"
	}
	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}
	tid := effectiveTenantID(pr, true)
	now := time.Now().UTC()

	p.uploads.mu.Lock()
	defer p.uploads.mu.Unlock()
	p.uploads.sweepExpiredLocked(now)
	if len(p.uploads.sessions) >= p.uploads.maxCount {
		return MediaUploadSession{}, ErrOverloaded
	}
	sess := &MediaUploadSession{
		ID:            newRandomID("ups"),
		TenantID:      tid,
		ActorID:       actorID,
		Filename:      cleanName,
		Title:         strings.TrimSpace(title),
		AltText:       strings.TrimSpace(altText),
		Caption:       strings.TrimSpace(caption),
		Description:   strings.TrimSpace(description),
		TotalBytes:    totalBytes,
		ReceivedBytes: 0,
		CreatedAt:     now,
		UpdatedAt:     now,
		ExpiresAt:     now.Add(p.uploads.ttl),
	}
	p.uploads.sessions[sess.ID] = sess
	cp := *sess
	cp.buf = nil
	return cp, nil
}

// GetMediaUploadSession inspects an active chunked upload session so an interrupted client can resume at ReceivedBytes.
func (p *Panel) GetMediaUploadSession(ctx context.Context, pr *Principal, sessionID string) (MediaUploadSession, error) {
	if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
		return MediaUploadSession{}, err
	}
	now := time.Now().UTC()
	p.uploads.mu.Lock()
	defer p.uploads.mu.Unlock()
	p.uploads.sweepExpiredLocked(now)
	sess, ok := p.uploads.sessions[strings.TrimSpace(sessionID)]
	if !ok || !canAccessUploadSession(pr, sess) {
		return MediaUploadSession{}, ErrNotFound
	}
	cp := *sess
	cp.buf = nil
	return cp, nil
}

// AppendMediaUploadChunk appends a byte slice at offset to an active MediaUploadSession.
// If offset does not match ReceivedBytes, ErrConflict is returned alongside the current session state.
func (p *Panel) AppendMediaUploadChunk(ctx context.Context, pr *Principal, sessionID string, offset int64, chunk []byte) (MediaUploadSession, error) {
	if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
		return MediaUploadSession{}, err
	}
	now := time.Now().UTC()
	p.uploads.mu.Lock()
	defer p.uploads.mu.Unlock()
	p.uploads.sweepExpiredLocked(now)
	sess, ok := p.uploads.sessions[strings.TrimSpace(sessionID)]
	if !ok || !canAccessUploadSession(pr, sess) {
		return MediaUploadSession{}, ErrNotFound
	}
	if offset != sess.ReceivedBytes {
		cp := *sess
		cp.buf = nil
		return cp, fmt.Errorf("%w: upload chunk offset mismatch (got %d, server at %d)", ErrConflict, offset, sess.ReceivedBytes)
	}
	nextSize := sess.ReceivedBytes + int64(len(chunk))
	if nextSize > p.maxUpBytes || (sess.TotalBytes > 0 && nextSize > sess.TotalBytes) {
		return MediaUploadSession{}, ErrPayloadTooLarge
	}
	sess.buf = append(sess.buf, chunk...)
	sess.ReceivedBytes = nextSize
	sess.UpdatedAt = now
	sess.ExpiresAt = now.Add(p.uploads.ttl)
	cp := *sess
	cp.buf = nil
	return cp, nil
}

// CompleteMediaUploadSession validates MIME magic bytes & SHA-256, commits the completed upload to MediaStore,
// executes MediaUploadHooks, writes a mandatory audit record, and frees the session buffer.
func (p *Panel) CompleteMediaUploadSession(ctx context.Context, pr *Principal, sessionID string) (MediaItem, error) {
	if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
		return MediaItem{}, err
	}
	now := time.Now().UTC()
	p.uploads.mu.Lock()
	p.uploads.sweepExpiredLocked(now)
	sess, ok := p.uploads.sessions[strings.TrimSpace(sessionID)]
	if !ok || !canAccessUploadSession(pr, sess) {
		p.uploads.mu.Unlock()
		return MediaItem{}, ErrNotFound
	}
	if sess.TotalBytes > 0 && sess.ReceivedBytes != sess.TotalBytes {
		cpBytes := sess.ReceivedBytes
		totBytes := sess.TotalBytes
		p.uploads.mu.Unlock()
		return MediaItem{}, fmt.Errorf("%w: incomplete upload (%d of %d bytes received)", ErrConflict, cpBytes, totBytes)
	}
	raw := bytes.Clone(sess.buf)
	meta := *sess
	meta.buf = nil
	delete(p.uploads.sessions, sess.ID)
	p.uploads.mu.Unlock()

	item, err := p.media.Put(ctx, meta.TenantID, meta.Filename, meta.AltText, meta.Caption, meta.ActorID, raw)
	if err != nil {
		return MediaItem{}, err
	}
	if meta.Title != "" || meta.Description != "" {
		if ds, ok := p.media.(DetailedMediaStore); ok {
			if detItem, uErr := ds.UpdateDetails(ctx, meta.TenantID, item.ID, meta.Title, meta.AltText, meta.Caption, meta.Description); uErr == nil {
				item = detItem
			}
		}
	}

	p.mu.RLock()
	hooks := slices.Clone(p.mediaHooks)
	p.mu.RUnlock()
	for _, fn := range hooks {
		if err := fn(ctx, &item, raw); err != nil {
			_ = p.media.Delete(ctx, meta.TenantID, item.ID)
			return MediaItem{}, err
		}
	}
	if err := p.v9AfterMediaUpload(ctx, &item, raw, v9UploadOptions{}); err != nil {
		_ = p.media.Delete(ctx, meta.TenantID, item.ID)
		p.v9PurgeMediaArtifacts(ctx, item.ID)
		return MediaItem{}, err
	}

	if err := p.recordAudit(ctx, pr, "media.uploaded", "media", item.ID,
		fmt.Sprintf("Completed resumable upload %s (%s, %d bytes)", item.Filename, item.MIMEType, item.SizeBytes),
		map[string]any{"sha256": item.SHA256, "mime_type": item.MIMEType, "session_id": meta.ID}); err != nil {
		_ = p.media.Delete(ctx, meta.TenantID, item.ID)
		return MediaItem{}, err
	}
	return item, nil
}

// AbortMediaUploadSession cancels an in-progress upload session and releases buffered bytes immediately.
func (p *Panel) AbortMediaUploadSession(ctx context.Context, pr *Principal, sessionID string) error {
	if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
		return err
	}
	p.uploads.mu.Lock()
	sess, ok := p.uploads.sessions[strings.TrimSpace(sessionID)]
	if !ok || !canAccessUploadSession(pr, sess) {
		p.uploads.mu.Unlock()
		return ErrNotFound
	}
	sess.buf = nil
	delete(p.uploads.sessions, sess.ID)
	p.uploads.mu.Unlock()
	return nil
}

func canAccessUploadSession(pr *Principal, sess *MediaUploadSession) bool {
	if sess == nil {
		return false
	}
	if pr == nil {
		return true
	}
	if pr.IsSuperAdmin || slices.Contains(pr.Roles, "administrator") {
		return sess.TenantID == "" || pr.TenantID == "" || sess.TenantID == pr.TenantID
	}
	return sess.ActorID == pr.ID && (sess.TenantID == "" || pr.TenantID == "" || sess.TenantID == pr.TenantID)
}
