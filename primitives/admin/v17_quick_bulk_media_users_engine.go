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

// UserDeletionResult summarizes a single-user or bulk WordPress-style user deletion operation.
type UserDeletionResult struct {
	DeletedUsers      int      `json:"deleted_users"`
	DeletedUsernames  []string `json:"deleted_usernames,omitempty"`
	ReassignedContent int      `json:"reassigned_content"`
	DeletedContent    int      `json:"deleted_content"`
	ReassignedMedia   int      `json:"reassigned_media"`
	SkippedSelf       bool     `json:"skipped_self,omitempty"`
}

func parseQuickEditDate(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts.UTC(), true
		}
	}
	return time.Time{}, false
}

// resolveOrCreateTagTermIDs parses a comma-separated tag list (WordPress Quick/Bulk Edit style),
// reusing existing "tag" taxonomy terms or creating missing ones for tenantID.
func (p *Panel) resolveOrCreateTagTermIDs(tenantID, csv string) []string {
	parts := strings.Split(csv, ",")
	var wantedNames []string
	seenSlug := make(map[string]bool)
	for _, raw := range parts {
		nm := strings.TrimSpace(raw)
		sl := Slugify(nm)
		if nm == "" || sl == "" || seenSlug[sl] {
			continue
		}
		seenSlug[sl] = true
		wantedNames = append(wantedNames, nm)
	}
	if len(wantedNames) == 0 || p.cms == nil {
		return nil
	}

	now := time.Now().UTC()
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	if p.cms.Terms == nil {
		p.cms.Terms = make(map[string]Term)
	}

	bySlug := make(map[string]string)
	for _, tm := range p.cms.Terms {
		if tm.Taxonomy != "tag" {
			continue
		}
		if tenantID != "" && tm.TenantID != "" && tm.TenantID != tenantID {
			continue
		}
		bySlug[tm.Slug] = tm.ID
	}

	var out []string
	created := false
	for _, nm := range wantedNames {
		sl := Slugify(nm)
		if id, ok := bySlug[sl]; ok {
			out = append(out, id)
			continue
		}
		id := newRandomID("trm")
		p.cms.Terms[id] = Term{
			ID:        id,
			Taxonomy:  "tag",
			TenantID:  tenantID,
			Name:      nm,
			Slug:      sl,
			CreatedAt: now,
		}
		bySlug[sl] = id
		out = append(out, id)
		created = true
	}
	if created {
		_ = p.cms.persistLocked()
	}
	return out
}

// wouldCreateParentCycle checks whether assigning candidateParentID as parent of itemID creates a cycle.
func wouldCreateParentCycle(content map[string]ContentItem, itemID, candidateParentID string) bool {
	cur := strings.TrimSpace(candidateParentID)
	if cur == "" {
		return false
	}
	if cur == itemID {
		return true
	}
	visited := map[string]bool{itemID: true}
	for cur != "" {
		if visited[cur] {
			return true
		}
		visited[cur] = true
		parentItem, ok := content[cur]
		if !ok {
			break
		}
		cur = strings.TrimSpace(parentItem.ParentID)
	}
	return false
}

// PageTemplateOptions returns Native WordPress-style page template choices for Quick Edit, Bulk Edit, and Page Attributes.
func (p *Panel) PageTemplateOptions(tenantID string) []FieldOption {
	opts := []FieldOption{
		{Value: "", Label: "Default template"},
		{Value: "full-width", Label: "Full Width"},
		{Value: "landing", Label: "Landing Page"},
		{Value: "blank", Label: "Blank Canvas"},
		{Value: "sidebar-right", Label: "Sidebar Right"},
	}
	seen := map[string]bool{
		"": true, "full-width": true, "landing": true, "blank": true, "sidebar-right": true,
		"index": true, "home": true, "front-page": true, "single": true, "page": true, "archive": true, "404": true, "search": true,
	}
	for _, tpl := range p.ListThemeTemplates(tenantID, "") {
		if tpl.Kind != "" && tpl.Kind != "template" {
			continue
		}
		sl := strings.TrimSpace(tpl.Slug)
		if sl == "" || seen[sl] {
			continue
		}
		seen[sl] = true
		lbl := strings.TrimSpace(tpl.Title)
		if lbl == "" {
			lbl = sl
		}
		opts = append(opts, FieldOption{Value: sl, Label: lbl})
	}
	return opts
}

// HierarchicalParentOptions builds indented parent item options for hierarchical content types (e.g. Pages).
func (p *Panel) HierarchicalParentOptions(tenantID, contentType string) []FieldOption {
	items := p.ListContent(tenantID, contentType, "", "")
	var active []ContentItem
	byParent := make(map[string][]ContentItem)
	validID := make(map[string]bool)
	for _, it := range items {
		if it.Status == StatusTrash {
			continue
		}
		active = append(active, it)
		validID[it.ID] = true
	}
	for _, it := range active {
		pid := strings.TrimSpace(it.ParentID)
		if pid != "" && !validID[pid] {
			pid = ""
		}
		byParent[pid] = append(byParent[pid], it)
	}
	for pid := range byParent {
		sort.Slice(byParent[pid], func(i, j int) bool {
			if byParent[pid][i].MenuOrder != byParent[pid][j].MenuOrder {
				return byParent[pid][i].MenuOrder < byParent[pid][j].MenuOrder
			}
			return strings.ToLower(byParent[pid][i].Title) < strings.ToLower(byParent[pid][j].Title)
		})
	}
	var out []FieldOption
	visited := make(map[string]bool)
	var walk func(pid string, depth int)
	walk = func(pid string, depth int) {
		for _, child := range byParent[pid] {
			if visited[child.ID] {
				continue
			}
			visited[child.ID] = true
			prefix := strings.Repeat("— ", min(depth, 6))
			out = append(out, FieldOption{
				Value: child.ID,
				Label: prefix + child.Title,
			})
			walk(child.ID, depth+1)
		}
	}
	walk("", 0)
	return out
}

// EffectiveMediaMode resolves the operator's Media Library view mode ("grid" or "list"),
// persisting an explicit ?mode= choice on the operator's ScreenViewPref when authenticated.
func (p *Panel) EffectiveMediaMode(pr *Principal, explicitMode string) string {
	raw := strings.ToLower(strings.TrimSpace(explicitMode))
	if raw == "grid" || raw == "list" {
		if pr != nil && strings.TrimSpace(pr.ID) != "" && p.cms != nil {
			tid := effectiveTenantID(pr, true)
			key := userPrefStorageKey(tid, pr.ID)
			p.cms.mu.Lock()
			if p.cms.UserPrefs == nil {
				p.cms.UserPrefs = make(map[string]ScreenPreference)
			}
			pref := p.cms.UserPrefs[key]
			pref.UserID = pr.ID
			pref.TenantID = tid
			if pref.Screens == nil {
				pref.Screens = make(map[string]ScreenViewPref)
			} else {
				cp := make(map[string]ScreenViewPref, len(pref.Screens))
				for k, v := range pref.Screens {
					cp[k] = v
				}
				pref.Screens = cp
			}
			sv := pref.Screens["media"]
			if sv.ViewMode != raw {
				sv.ViewMode = raw
				pref.Screens["media"] = sv
				pref.UpdatedAt = time.Now().UTC()
				p.cms.UserPrefs[key] = pref
				_ = p.cms.persistLocked()
			}
			p.cms.mu.Unlock()
		}
		return raw
	}
	if sv := p.GetScreenViewPref(pr, "media"); sv.ViewMode == "list" || sv.ViewMode == "grid" {
		return sv.ViewMode
	}
	return "grid"
}

// AdjacentMediaIDs returns the previous and next attachment IDs around selectedID in items.
func AdjacentMediaIDs(items []MediaItem, selectedID string) (prevID, nextID string) {
	if selectedID == "" || len(items) == 0 {
		return "", ""
	}
	for i, it := range items {
		if it.ID == selectedID {
			if i > 0 {
				prevID = items[i-1].ID
			}
			if i+1 < len(items) {
				nextID = items[i+1].ID
			}
			return prevID, nextID
		}
	}
	return "", ""
}

// AttachMediaToContent links a MediaItem to a parent ContentItem ("Uploaded to" in upload.php?mode=list).
func (p *Panel) AttachMediaToContent(ctx context.Context, pr *Principal, mediaID, contentID string) error {
	if err := p.checkCapability(ctx, pr, "media.attach", "media", "upload_files"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	mItem, err := p.GetMediaItem(ctx, tid, strings.TrimSpace(mediaID))
	if err != nil {
		return err
	}
	cid := strings.TrimSpace(contentID)
	if cid == "" {
		return &ValidationError{Errors: map[string][]string{"content_id": {"Select a post or page to attach this file to"}}}
	}
	p.cms.mu.RLock()
	target, exists := p.cms.Content[cid]
	p.cms.mu.RUnlock()
	if !exists || target.Status == StatusTrash || (tid != "" && target.TenantID != "" && target.TenantID != tid) {
		return ErrNotFound
	}
	if err := p.v9MutateMeta(mItem, func(m *MediaExtendedMeta) {
		if m.CustomFields == nil {
			m.CustomFields = make(Record)
		}
		m.CustomFields["attached_content_id"] = target.ID
	}); err != nil {
		return err
	}
	return p.recordAudit(ctx, pr, "media.attached", "media", mItem.ID,
		fmt.Sprintf("Attached media %q to %s %q", mItem.Filename, target.Type, target.Title),
		map[string]any{"content_id": target.ID, "content_type": target.Type})
}

// DetachMediaFromContent removes an explicit parent ContentItem attachment on mediaID.
func (p *Panel) DetachMediaFromContent(ctx context.Context, pr *Principal, mediaID string) error {
	if err := p.checkCapability(ctx, pr, "media.detach", "media", "upload_files"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	mItem, err := p.GetMediaItem(ctx, tid, strings.TrimSpace(mediaID))
	if err != nil {
		return err
	}
	if err := p.v9MutateMeta(mItem, func(m *MediaExtendedMeta) {
		if m.CustomFields != nil {
			delete(m.CustomFields, "attached_content_id")
		}
	}); err != nil {
		return err
	}
	return p.recordAudit(ctx, pr, "media.detached", "media", mItem.ID,
		fmt.Sprintf("Detached media %q from parent content", mItem.Filename), nil)
}

// UserContentAndMediaCounts returns total authored CMS content items per user ID for user-deletion prompts.
func (p *Panel) UserContentAndMediaCounts(tenantID string) map[string]int {
	counts := make(map[string]int)
	if p.cms == nil {
		return counts
	}
	p.cms.mu.RLock()
	for _, it := range p.cms.Content {
		if tenantID != "" && it.TenantID != "" && it.TenantID != tenantID {
			continue
		}
		if it.AuthorID != "" {
			counts[it.AuthorID]++
		}
	}
	p.cms.mu.RUnlock()
	return counts
}

// BulkChangeUserRole updates the primary role of all specified userIDs in a single atomic transaction (Native WordPress users.php "Change role to...").
func (p *Panel) BulkChangeUserRole(ctx context.Context, pr *Principal, userIDs []string, newRole string) (int, error) {
	if err := p.checkCapability(ctx, pr, "users.promote_bulk", "users", "promote_users"); err != nil {
		return 0, err
	}
	tid := effectiveTenantID(pr, true)
	roleSlug := Slugify(newRole)
	rm := p.effectiveRoleMap(tid)
	if roleSlug == "" {
		ve := &ValidationError{}
		ve.Add("new_role", "Select a role to assign")
		return 0, ve
	}
	if _, exists := rm[roleSlug]; !exists {
		ve := &ValidationError{}
		ve.Add("new_role", fmt.Sprintf("Unknown role %q", newRole))
		return 0, ve
	}

	var cleanIDs []string
	for _, raw := range userIDs {
		id := strings.TrimSpace(raw)
		if id != "" && !slices.Contains(cleanIDs, id) {
			cleanIDs = append(cleanIDs, id)
		}
	}
	if len(cleanIDs) == 0 {
		return 0, errors.New("admin: select at least one user to change role")
	}

	now := time.Now().UTC()
	var selfFallback *UserAccount
	if pr != nil && strings.TrimSpace(pr.ID) != "" && slices.Contains(cleanIDs, strings.TrimSpace(pr.ID)) {
		if (pr.IsSuperAdmin || slices.Contains(pr.Roles, "administrator")) && roleSlug != "administrator" {
			return 0, fmt.Errorf("%w: cannot demote your own administrator account", ErrConflict)
		}
		fb := p.EnsurePrincipalUserAccount(pr)
		selfFallback = &fb
	}
	p.cms.mu.Lock()
	if p.cms.Users == nil {
		p.cms.Users = make(map[string]UserAccount)
	}
	prevUsers := make(map[string]UserAccount, len(cleanIDs))
	createdSelf := false
	for _, uid := range cleanIDs {
		u, ok := p.cms.Users[uid]
		if !ok && selfFallback != nil && selfFallback.ID == uid {
			u = *selfFallback
			ok = true
			createdSelf = true
		}
		if !ok || (tid != "" && u.TenantID != "" && u.TenantID != tid) {
			p.cms.mu.Unlock()
			return 0, ErrNotFound
		}
		if pr != nil && pr.ID == uid && slices.Contains(u.Roles, "administrator") && roleSlug != "administrator" {
			p.cms.mu.Unlock()
			return 0, fmt.Errorf("%w: cannot demote your own administrator account", ErrConflict)
		}
		prevUsers[uid] = u
	}
	for _, uid := range cleanIDs {
		u := prevUsers[uid]
		u.Roles = []string{roleSlug}
		u.UpdatedAt = now
		p.cms.Users[uid] = u
	}
	if err := p.cms.persistLocked(); err != nil {
		for uid, old := range prevUsers {
			if createdSelf && selfFallback != nil && uid == selfFallback.ID {
				delete(p.cms.Users, uid)
			} else {
				p.cms.Users[uid] = old
			}
		}
		p.cms.mu.Unlock()
		return 0, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "users.bulk_role_changed", "users", strings.Join(cleanIDs, ","),
		fmt.Sprintf("Changed role to %q for %d user(s)", roleSlug, len(cleanIDs)),
		map[string]any{"role": roleSlug, "user_ids": cleanIDs}); err != nil {
		return len(cleanIDs), err
	}
	return len(cleanIDs), nil
}

// DeleteUsersWithContentOption deletes one or more UserAccounts with Native WordPress content handling:
//   - deleteOption == "reassign": attributes all authored ContentItems and uploaded MediaItems to reassignToID.
//   - deleteOption == "delete": permanently deletes all ContentItems (and revisions) authored by the deleted user(s).
func (p *Panel) DeleteUsersWithContentOption(ctx context.Context, pr *Principal, userIDs []string, deleteOption, reassignToID string, confirmed bool) (UserDeletionResult, error) {
	var res UserDeletionResult
	if err := p.checkCapability(ctx, pr, "users.delete", "users", "delete_users"); err != nil {
		return res, err
	}
	if !confirmed {
		return res, ErrConfirmationRequired
	}
	var cleanIDs []string
	for _, raw := range userIDs {
		id := strings.TrimSpace(raw)
		if id != "" && !slices.Contains(cleanIDs, id) {
			cleanIDs = append(cleanIDs, id)
		}
	}
	if len(cleanIDs) == 0 {
		return res, errors.New("admin: select at least one user for deletion")
	}

	curUID := ""
	if pr != nil {
		curUID = strings.TrimSpace(pr.ID)
	}
	var targetVictimIDs []string
	for _, uid := range cleanIDs {
		if curUID != "" && uid == curUID {
			if len(cleanIDs) == 1 {
				return res, fmt.Errorf("%w: you cannot delete your own currently signed-in account", ErrConflict)
			}
			res.SkippedSelf = true
			continue
		}
		targetVictimIDs = append(targetVictimIDs, uid)
	}
	if len(targetVictimIDs) == 0 {
		return res, fmt.Errorf("%w: you cannot delete your own currently signed-in account", ErrConflict)
	}

	tid := effectiveTenantID(pr, true)
	opt := strings.ToLower(strings.TrimSpace(deleteOption))
	reassignToID = strings.TrimSpace(reassignToID)
	if opt == "" && reassignToID != "" {
		opt = "reassign"
	}

	victimSet := make(map[string]bool, len(targetVictimIDs))
	for _, uid := range targetVictimIDs {
		victimSet[uid] = true
	}

	var uploadedMediaByVictim []MediaItem
	if opt == "reassign" && p.media != nil {
		allMedia, _ := p.media.List(ctx, tid, "")
		allMedia = p.v9ApplyOverlays(allMedia)
		for _, m := range allMedia {
			if victimSet[m.UploadedBy] {
				uploadedMediaByVictim = append(uploadedMediaByVictim, m)
			}
		}
	}

	p.cms.mu.Lock()
	prevUsers := make(map[string]UserAccount, len(targetVictimIDs))
	for _, uid := range targetVictimIDs {
		victim, ok := p.cms.Users[uid]
		if !ok || (tid != "" && victim.TenantID != "" && victim.TenantID != tid) {
			p.cms.mu.Unlock()
			return res, ErrNotFound
		}
		prevUsers[uid] = victim
		res.DeletedUsernames = append(res.DeletedUsernames, victim.Username)
	}

	var targetAuthorName string
	if opt == "reassign" {
		if reassignToID == "" {
			p.cms.mu.Unlock()
			ve := &ValidationError{}
			ve.Add("reassign_to", "Select a user to attribute content to")
			return res, ve
		}
		if victimSet[reassignToID] {
			p.cms.mu.Unlock()
			return res, fmt.Errorf("%w: cannot reassign content to a user being deleted", ErrConflict)
		}
		targetUser, exists := p.cms.Users[reassignToID]
		if !exists || (tid != "" && targetUser.TenantID != "" && targetUser.TenantID != tid) {
			p.cms.mu.Unlock()
			return res, fmt.Errorf("%w: reassignment user %q not found", ErrNotFound, reassignToID)
		}
		targetAuthorName = targetUser.DisplayName
		if targetAuthorName == "" {
			targetAuthorName = targetUser.Username
		}
	}

	prevContent := make(map[string]ContentItem)
	prevRevs := make(map[string][]ContentRevision)
	for cid, it := range p.cms.Content {
		if !victimSet[it.AuthorID] || (tid != "" && it.TenantID != "" && it.TenantID != tid) {
			continue
		}
		prevContent[cid] = it
		switch opt {
		case "reassign":
			it.AuthorID = reassignToID
			if targetAuthorName != "" {
				it.AuthorName = targetAuthorName
			}
			p.cms.Content[cid] = it
			res.ReassignedContent++
		case "delete":
			prevRevs[cid] = slices.Clone(p.cms.Revisions[cid])
			delete(p.cms.Content, cid)
			delete(p.cms.Revisions, cid)
			res.DeletedContent++
		}
	}

	prevMediaMeta := make(map[string]MediaExtendedMeta)
	hadMediaMeta := make(map[string]bool)
	if opt == "reassign" && len(uploadedMediaByVictim) > 0 {
		p.cms.ensureV9MapsLocked()
		for _, m := range uploadedMediaByVictim {
			oldMeta, existed := p.cms.MediaMeta[m.ID]
			prevMediaMeta[m.ID] = oldMeta
			hadMediaMeta[m.ID] = existed
			nextMeta := oldMeta
			nextMeta.CustomFields = cloneRecord(oldMeta.CustomFields)
			if nextMeta.CustomFields == nil {
				nextMeta.CustomFields = make(Record)
			}
			nextMeta.CustomFields["uploaded_by"] = reassignToID
			p.cms.MediaMeta[m.ID] = nextMeta
			res.ReassignedMedia++
		}
	}

	prevPrefs := make(map[string]ScreenPreference)
	for _, uid := range targetVictimIDs {
		delete(p.cms.Users, uid)
		if pf, ok := p.cms.UserPrefs[uid]; ok {
			prevPrefs[uid] = pf
			delete(p.cms.UserPrefs, uid)
		}
		if tid != "" {
			tk := tid + ":" + uid
			if pf, ok := p.cms.UserPrefs[tk]; ok {
				prevPrefs[tk] = pf
				delete(p.cms.UserPrefs, tk)
			}
		}
	}
	res.DeletedUsers = len(targetVictimIDs)

	if err := p.cms.persistLocked(); err != nil {
		for uid, oldU := range prevUsers {
			p.cms.Users[uid] = oldU
		}
		for cid, oldC := range prevContent {
			p.cms.Content[cid] = oldC
		}
		for cid, oldR := range prevRevs {
			p.cms.Revisions[cid] = oldR
		}
		for mid, oldM := range prevMediaMeta {
			if hadMediaMeta[mid] {
				p.cms.MediaMeta[mid] = oldM
			} else {
				delete(p.cms.MediaMeta, mid)
			}
		}
		for pk, oldP := range prevPrefs {
			p.cms.UserPrefs[pk] = oldP
		}
		p.cms.mu.Unlock()
		return UserDeletionResult{}, err
	}
	p.cms.mu.Unlock()

	if auditErr := p.recordAudit(ctx, pr, "users.deleted", "users", strings.Join(targetVictimIDs, ","),
		fmt.Sprintf("Deleted %d user(s) [%s] (option=%q, reassigned=%d, deleted_content=%d)",
			res.DeletedUsers, strings.Join(res.DeletedUsernames, ", "), opt, res.ReassignedContent, res.DeletedContent),
		map[string]any{
			"deleted_users":      targetVictimIDs,
			"delete_option":      opt,
			"reassign_to":        reassignToID,
			"reassigned_content": res.ReassignedContent,
			"deleted_content":    res.DeletedContent,
			"reassigned_media":   res.ReassignedMedia,
		}); auditErr != nil {
		return res, auditErr
	}
	return res, nil
}
