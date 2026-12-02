package admin

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	pbkdf2Iterations = 60000
	pbkdf2SaltBytes  = 16
	pbkdf2KeyBytes   = 32
)

// RoleSpec defines a named administrative role and its granted capabilities.
// Built-in roles mirror WordPress's familiar editorial hierarchy:
// Administrator, Editor, Author, Contributor, and Subscriber.
type RoleSpec struct {
	Slug         string    `json:"slug"`
	Title        string    `json:"title"`
	Description  string    `json:"description,omitempty"`
	Capabilities []string  `json:"capabilities"`
	IsBuiltIn    bool      `json:"is_built_in,omitempty"`
	TenantID     string    `json:"tenant_id,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// DefaultRoles returns the five built-in WordPress-parity roles and capability sets.
func DefaultRoles() []RoleSpec {
	return []RoleSpec{
		{
			Slug:         "administrator",
			Title:        "Administrator",
			Description:  "Full control over site settings, users, roles, tools, and all editorial content.",
			Capabilities: []string{"*"},
			IsBuiltIn:    true,
		},
		{
			Slug:        "editor",
			Title:       "Editor",
			Description: "Manages and publishes all posts, pages, custom content, media, taxonomies, menus, and comments.",
			Capabilities: []string{
				"read",
				"edit_posts", "delete_posts", "publish_posts", "edit_published_posts", "delete_published_posts",
				"edit_others_posts", "delete_others_posts", "read_private_posts",
				"edit_pages", "delete_pages", "publish_pages", "edit_others_pages", "delete_others_pages", "read_private_pages",
				"upload_files", "delete_files",
				"manage_categories",
				"moderate_comments",
				"edit_theme_options",
			},
			IsBuiltIn: true,
		},
		{
			Slug:        "author",
			Title:       "Author",
			Description: "Writes, uploads media for, and publishes their own posts.",
			Capabilities: []string{
				"read",
				"edit_posts", "delete_posts", "publish_posts", "edit_published_posts", "delete_published_posts",
				"upload_files",
			},
			IsBuiltIn: true,
		},
		{
			Slug:        "contributor",
			Title:       "Contributor",
			Description: "Writes and manages their own draft and pending-review posts without publishing or uploading files.",
			Capabilities: []string{
				"read",
				"edit_posts", "delete_posts",
			},
			IsBuiltIn: true,
		},
		{
			Slug:        "subscriber",
			Title:       "Subscriber",
			Description: "Manages their own profile, password, and screen preferences.",
			Capabilities: []string{
				"read",
			},
			IsBuiltIn: true,
		},
	}
}

// AllKnownCapabilities returns documented capabilities for role inspection and custom role creation UIs.
func AllKnownCapabilities() []FieldOption {
	return []FieldOption{
		{Value: "read", Label: "Read Dashboard & Own Profile"},
		{Value: "edit_posts", Label: "Edit Own Posts & Drafts"},
		{Value: "delete_posts", Label: "Delete Own Draft Posts"},
		{Value: "publish_posts", Label: "Publish & Schedule Posts"},
		{Value: "edit_published_posts", Label: "Edit Published Posts"},
		{Value: "delete_published_posts", Label: "Delete Published Posts"},
		{Value: "edit_others_posts", Label: "Edit Others' Posts & Reassign Authors"},
		{Value: "delete_others_posts", Label: "Delete Others' Posts & Empty Trash"},
		{Value: "read_private_posts", Label: "Read Private Posts"},
		{Value: "edit_pages", Label: "Edit Pages"},
		{Value: "publish_pages", Label: "Publish & Schedule Pages"},
		{Value: "edit_others_pages", Label: "Edit Others' Pages"},
		{Value: "delete_pages", Label: "Delete Own Pages"},
		{Value: "delete_others_pages", Label: "Delete Others' Pages"},
		{Value: "read_private_pages", Label: "Read Private Pages"},
		{Value: "upload_files", Label: "Upload & Edit Media Files"},
		{Value: "delete_files", Label: "Delete Any Media Files"},
		{Value: "manage_categories", Label: "Manage Categories, Tags & Taxonomies"},
		{Value: "moderate_comments", Label: "Moderate & Reply to Comments"},
		{Value: "edit_theme_options", Label: "Manage Navigation Menus, Widgets & Themes"},
		{Value: "switch_themes", Label: "Switch & Activate Themes"},
		{Value: "install_themes", Label: "Install & Upload Themes"},
		{Value: "delete_themes", Label: "Delete Inactive Themes"},
		{Value: "edit_themes", Label: "Edit Theme Files"},
		{Value: "customize", Label: "Use Live Customizer"},
		{Value: "activate_plugins", Label: "Activate & Deactivate Plugins"},
		{Value: "install_plugins", Label: "Install & Upload Plugins"},
		{Value: "update_plugins", Label: "Update & Auto-Update Plugins"},
		{Value: "delete_plugins", Label: "Delete Inactive Plugins"},
		{Value: "edit_plugins", Label: "Edit Plugin Files"},
		{Value: "list_users", Label: "View User Directory"},
		{Value: "create_users", Label: "Create Users"},
		{Value: "edit_users", Label: "Edit Users & Passwords"},
		{Value: "delete_users", Label: "Delete Users & Reassign Content"},
		{Value: "promote_users", Label: "Manage Roles & Assign User Roles"},
		{Value: "manage_options", Label: "Manage Site Settings, Webhooks & Forms"},
		{Value: "export", Label: "Export Site Content (JSON / WXR / Static)"},
		{Value: "import", Label: "Import Site Content (JSON / WXR)"},
		{Value: "view_site_health", Label: "View Site Health & Audit Trail"},
		{Value: "update_core", Label: "View & Run WordPress/RawGo Updates"},
		{Value: "manage_privacy_options", Label: "Manage Site Privacy Policy Settings"},
		{Value: "export_others_personal_data", Label: "Export Personal Data Archives (GDPR/CCPA)"},
		{Value: "erase_others_personal_data", Label: "Erase & Anonymize Personal Data (GDPR/CCPA)"},
	}
}

// UserAccount represents an administrative or editorial user account managed in CMSState.
type UserAccount struct {
	ID           string     `json:"id"`
	TenantID     string     `json:"tenant_id,omitempty"`
	Username     string     `json:"username"`
	Email        string     `json:"email"`
	FirstName    string     `json:"first_name,omitempty"`
	LastName     string     `json:"last_name,omitempty"`
	Nickname     string     `json:"nickname,omitempty"`
	DisplayName  string     `json:"display_name"`
	Bio          string     `json:"bio,omitempty"`
	Website      string     `json:"website,omitempty"`
	AvatarMedia  string     `json:"avatar_media_id,omitempty"`
	Locale       string     `json:"locale,omitempty"`
	Roles        []string   `json:"roles"`
	Status       string     `json:"status"` // active | suspended
	PasswordHash string     `json:"password_hash,omitempty"`
	SessionEpoch int        `json:"session_epoch"`
	Meta         Record     `json:"meta,omitempty"`
	TermIDs      []string   `json:"term_ids,omitempty"`
	LastLoginAt  *time.Time `json:"last_login_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// PublicView returns a copy of UserAccount with PasswordHash scrubbed for safe JSON serialization.
func (u UserAccount) PublicView() UserAccount {
	u.PasswordHash = ""
	u.Roles = slices.Clone(u.Roles)
	u.TermIDs = slices.Clone(u.TermIDs)
	u.Meta = cloneRecord(u.Meta)
	return u
}

// UserInput carries fields for creating or updating a UserAccount.
type UserInput struct {
	ID                   string         `json:"id,omitempty"`
	Username             string         `json:"username"`
	Email                string         `json:"email"`
	FirstName            string         `json:"first_name,omitempty"`
	LastName             string         `json:"last_name,omitempty"`
	Nickname             string         `json:"nickname,omitempty"`
	DisplayName          string         `json:"display_name"`
	Bio                  string         `json:"bio,omitempty"`
	Website              string         `json:"website,omitempty"`
	AvatarMedia          string         `json:"avatar_media_id,omitempty"`
	Locale               string         `json:"locale,omitempty"`
	Roles                []string       `json:"roles,omitempty"`
	Status               string         `json:"status,omitempty"`
	Password             string         `json:"password,omitempty"`
	SendUserNotification bool           `json:"send_user_notification,omitempty"`
	Meta                 map[string]any `json:"meta,omitempty"`
	TermIDs              []string       `json:"term_ids,omitempty"`
}

// ProfileInput carries self-service fields an authenticated user may update on /admin/profile.
type ProfileInput struct {
	FirstName       string         `json:"first_name,omitempty"`
	LastName        string         `json:"last_name,omitempty"`
	Nickname        string         `json:"nickname,omitempty"`
	DisplayName     string         `json:"display_name"`
	Email           string         `json:"email"`
	Bio             string         `json:"bio,omitempty"`
	Website         string         `json:"website,omitempty"`
	AvatarMedia     string         `json:"avatar_media_id,omitempty"`
	Locale          string         `json:"locale,omitempty"`
	CurrentPassword string         `json:"current_password,omitempty"`
	NewPassword     string         `json:"new_password,omitempty"`
	Meta            map[string]any `json:"meta,omitempty"`
}

// HashAdminPassword derives a salted PBKDF2-HMAC-SHA256 password hash using Go's standard library.
func HashAdminPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", errors.New("admin: password must be at least 8 characters")
	}
	salt := make([]byte, pbkdf2SaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk := pbkdf2SHA256([]byte(password), salt, pbkdf2Iterations, pbkdf2KeyBytes)
	return fmt.Sprintf("pbkdf2_sha256$%d$%s$%s",
		pbkdf2Iterations,
		hex.EncodeToString(salt),
		hex.EncodeToString(dk),
	), nil
}

// VerifyAdminPassword verifies a plaintext password against a `$wp$pbkdf2-sha512$` or `pbkdf2_sha256$` digest in constant time.
func VerifyAdminPassword(encodedHash, password string) bool {
	if strings.HasPrefix(strings.TrimSpace(encodedHash), wp68PBKDF2SHA512Prefix) {
		return verifyWP68PBKDF2SHA512Hash(encodedHash, password)
	}
	parts := strings.Split(strings.TrimSpace(encodedHash), "$")
	if len(parts) != 4 || parts[0] != "pbkdf2_sha256" {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 1000 || iters > 2_000_000 {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := hex.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, iters, len(want))
	return hmac.Equal(got, want)
}

// pbkdf2SHA256 implements RFC 2898 PKCS #5 v2.0 PBKDF2-HMAC-SHA256 using only Go stdlib crypto/hmac and crypto/sha256.
func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, password)
	hashLen := prf.Size()
	numBlocks := (keyLen + hashLen - 1) / hashLen
	var blockBuf [4]byte
	dk := make([]byte, 0, numBlocks*hashLen)
	u := make([]byte, hashLen)
	t := make([]byte, hashLen)

	for block := 1; block <= numBlocks; block++ {
		prf.Reset()
		prf.Write(salt)
		binary.BigEndian.PutUint32(blockBuf[:], uint32(block))
		prf.Write(blockBuf[:])
		u = prf.Sum(u[:0])
		copy(t, u)
		for i := 2; i <= iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func (p *Panel) effectiveRoleMap(tenantID string) map[string]RoleSpec {
	out := make(map[string]RoleSpec, 8)
	for _, r := range DefaultRoles() {
		out[r.Slug] = r
	}
	if p.cms == nil {
		return out
	}
	p.cms.mu.RLock()
	for _, r := range p.cms.Roles {
		if tenantID != "" && r.TenantID != "" && r.TenantID != tenantID {
			continue
		}
		out[r.Slug] = r
	}
	p.cms.mu.RUnlock()
	return out
}

// ListRoles returns all built-in and custom RoleSpecs for tenantID in deterministic WordPress hierarchy order.
func (p *Panel) ListRoles(tenantID string) []RoleSpec {
	rm := p.effectiveRoleMap(tenantID)
	order := map[string]int{
		"administrator": 1,
		"editor":        2,
		"author":        3,
		"contributor":   4,
		"subscriber":    5,
	}
	out := make([]RoleSpec, 0, len(rm))
	for _, r := range rm {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		oi, okI := order[out[i].Slug]
		oj, okJ := order[out[j].Slug]
		if okI && okJ {
			return oi < oj
		}
		if okI != okJ {
			return okI
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

// SaveRole creates or updates a custom RoleSpec (or customizes capabilities of a non-administrator role).
func (p *Panel) SaveRole(ctx context.Context, pr *Principal, spec RoleSpec) (RoleSpec, error) {
	if err := p.checkCapability(ctx, pr, "roles.save", "roles", "promote_users"); err != nil {
		return RoleSpec{}, err
	}
	slug := Slugify(spec.Slug)
	if slug == "" {
		slug = Slugify(spec.Title)
	}
	if slug == "" {
		ve := &ValidationError{}
		ve.Add("slug", "Role slug or title is required")
		return RoleSpec{}, ve
	}
	if slug == "administrator" {
		return RoleSpec{}, fmt.Errorf("%w: administrator role capabilities cannot be restricted", ErrConflict)
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = slug
	}
	var caps []string
	seen := make(map[string]bool)
	for _, c := range spec.Capabilities {
		clean := strings.TrimSpace(c)
		if clean != "" && !seen[clean] {
			seen[clean] = true
			caps = append(caps, clean)
		}
	}
	if !seen["read"] {
		caps = append([]string{"read"}, caps...)
	}
	tid := effectiveTenantID(pr, true)
	isBuiltIn := false
	for _, b := range DefaultRoles() {
		if b.Slug == slug {
			isBuiltIn = true
			break
		}
	}
	saved := RoleSpec{
		Slug:         slug,
		Title:        title,
		Description:  strings.TrimSpace(spec.Description),
		Capabilities: caps,
		IsBuiltIn:    isBuiltIn,
		TenantID:     tid,
		UpdatedAt:    time.Now().UTC(),
	}
	key := slug
	if tid != "" {
		key = tid + ":" + slug
	}

	p.cms.mu.Lock()
	if p.cms.Roles == nil {
		p.cms.Roles = make(map[string]RoleSpec)
	}
	prev, hadPrev := p.cms.Roles[key]
	p.cms.Roles[key] = saved
	if err := p.cms.persistLocked(); err != nil {
		if hadPrev {
			p.cms.Roles[key] = prev
		} else {
			delete(p.cms.Roles, key)
		}
		p.cms.mu.Unlock()
		return RoleSpec{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "role.saved", "roles", slug, fmt.Sprintf("Saved role %q (%d capabilities)", saved.Title, len(saved.Capabilities)), nil); err != nil {
		return RoleSpec{}, err
	}
	return saved, nil
}

// DeleteRole deletes a custom RoleSpec, protecting built-in WordPress roles and roles currently assigned to users.
func (p *Panel) DeleteRole(ctx context.Context, pr *Principal, slug string) error {
	if err := p.checkCapability(ctx, pr, "roles.delete", "roles", "promote_users"); err != nil {
		return err
	}
	s := Slugify(slug)
	for _, b := range DefaultRoles() {
		if b.Slug == s {
			return fmt.Errorf("%w: built-in role %q cannot be deleted", ErrConflict, s)
		}
	}
	tid := effectiveTenantID(pr, true)
	key := s
	if tid != "" {
		key = tid + ":" + s
	}

	p.cms.mu.Lock()
	if _, ok := p.cms.Roles[key]; !ok {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	for _, u := range p.cms.Users {
		if (tid == "" || u.TenantID == "" || u.TenantID == tid) && slices.Contains(u.Roles, s) {
			p.cms.mu.Unlock()
			return fmt.Errorf("%w: role %q is currently assigned to user %q", ErrConflict, s, u.Username)
		}
	}
	prev := p.cms.Roles[key]
	delete(p.cms.Roles, key)
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Roles[key] = prev
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()

	return p.recordAudit(ctx, pr, "role.deleted", "roles", s, fmt.Sprintf("Deleted custom role %q", s), nil)
}

// PrincipalHasCapability evaluates whether pr holds capability cap (directly, via wildcard, or via assigned RoleSpecs).
func (p *Panel) PrincipalHasCapability(pr *Principal, cap string) bool {
	if pr == nil {
		return p.cfg.AllowUnauthenticated
	}
	if err := p.enforceAccountActive(pr); err != nil {
		return false
	}
	if pr.IsSuperAdmin || pr.HasPermission("*") ||
		pr.HasRole("super_admin") || pr.HasRole("admin") || pr.HasRole("administrator") {
		return true
	}
	cap = strings.TrimSpace(cap)
	if cap == "" {
		return true
	}
	if pr.HasPermission(cap) {
		return true
	}

	roles := slices.Clone(pr.Roles)
	tid := effectiveTenantID(pr, true)
	if p.cms != nil {
		p.cms.mu.RLock()
		if acct, ok := p.cms.Users[pr.ID]; ok && (tid == "" || acct.TenantID == "" || acct.TenantID == tid) {
			for _, r := range acct.Roles {
				if !slices.Contains(roles, r) {
					roles = append(roles, r)
				}
			}
		}
		p.cms.mu.RUnlock()
	}

	if len(roles) == 0 {
		// Backward-compatibility for permission-only Principals that did not opt into RoleSpecs:
		// map legacy coarse permissions onto CMS capabilities when present, or allow legacy unroled
		// operators when neither Roles nor restricting Permissions were configured.
		if len(pr.Permissions) == 0 {
			return true
		}
		switch cap {
		case "read":
			return true
		case "edit_posts", "delete_posts", "publish_posts", "edit_published_posts", "delete_published_posts", "edit_others_posts",
			"edit_pages", "publish_pages", "edit_others_pages":
			return pr.HasPermission("cms.publish") || pr.HasPermission("cms.manage") || pr.HasPermission("cms.save")
		case "upload_files", "delete_files":
			return pr.HasPermission("media.manage") || pr.HasPermission("cms.publish") || pr.HasPermission("cms.manage")
		case "moderate_comments":
			return pr.HasPermission("comments.moderate") || pr.HasPermission("cms.manage")
		case "manage_categories", "edit_theme_options":
			return pr.HasPermission("cms.publish") || pr.HasPermission("cms.manage")
		default:
			return false
		}
	}

	rm := p.effectiveRoleMap(tid)
	for _, roleName := range roles {
		rn := strings.ToLower(strings.TrimSpace(roleName))
		if rn == "super_admin" || rn == "admin" || rn == "administrator" {
			return true
		}
		if spec, ok := rm[rn]; ok {
			for _, granted := range spec.Capabilities {
				if granted == "*" || granted == cap {
					return true
				}
			}
		}
	}
	return false
}

func (p *Panel) enforceAccountActive(pr *Principal) error {
	if pr == nil || p.cms == nil || strings.TrimSpace(pr.ID) == "" {
		return nil
	}
	p.cms.mu.RLock()
	acct, ok := p.cms.Users[pr.ID]
	p.cms.mu.RUnlock()
	if !ok {
		return nil
	}
	if acct.Status == "suspended" || acct.Status == "disabled" {
		return fmt.Errorf("%w: user account %q is suspended", ErrForbidden, acct.Username)
	}
	if pr.Attributes != nil {
		if epStr := strings.TrimSpace(pr.Attributes["session_epoch"]); epStr != "" {
			ep, err := strconv.Atoi(epStr)
			if err != nil || ep != acct.SessionEpoch {
				return ErrUnauthenticated
			}
		}
	}
	return nil
}

func (p *Panel) checkCapability(ctx context.Context, pr *Principal, action, resource, capability string) error {
	if pr == nil {
		if p.cfg.AllowUnauthenticated {
			return nil
		}
		return ErrUnauthenticated
	}
	if err := p.enforceAccountActive(pr); err != nil {
		return err
	}
	if err := p.checkAuthz(ctx, pr, action, resource, "", nil); err != nil {
		return err
	}
	if capability != "" && !p.PrincipalHasCapability(pr, capability) {
		return fmt.Errorf("%w: missing capability %q for %s", ErrForbidden, capability, action)
	}
	return nil
}

// checkContentAuthz enforces WordPress-grade capability + ownership rules across posts, pages, and custom content types.
func (p *Panel) checkContentAuthz(ctx context.Context, pr *Principal, action string, ct ContentTypeSpec, existing *ContentItem, targetStatus ContentStatus, newAuthorID string) error {
	if pr == nil {
		if p.cfg.AllowUnauthenticated {
			return nil
		}
		return ErrUnauthenticated
	}
	if err := p.enforceAccountActive(pr); err != nil {
		return err
	}
	if err := p.checkAuthz(ctx, pr, action, "cms:"+ct.Slug, ct.RequiredPermission, nil); err != nil {
		return err
	}
	if pr.IsSuperAdmin || pr.HasPermission("*") ||
		pr.HasRole("super_admin") || pr.HasRole("admin") || pr.HasRole("administrator") {
		return nil
	}

	isPage := ct.Slug == "page"
	editCap := "edit_posts"
	editOthersCap := "edit_others_posts"
	publishCap := "publish_posts"
	editPublishedCap := "edit_published_posts"
	deleteCap := "delete_posts"
	deletePublishedCap := "delete_published_posts"
	deleteOthersCap := "delete_others_posts"
	readPrivateCap := "read_private_posts"
	if isPage {
		editCap = "edit_pages"
		editOthersCap = "edit_others_pages"
		publishCap = "publish_pages"
		editPublishedCap = "publish_pages"
		deleteCap = "delete_pages"
		deletePublishedCap = "publish_pages"
		deleteOthersCap = "delete_others_pages"
		readPrivateCap = "read_private_pages"
	}

	isOwner := existing == nil || existing.AuthorID == "" || existing.AuthorID == pr.ID

	switch action {
	case "cms.read":
		if existing != nil && existing.Visibility == "private" && !isOwner {
			if !p.PrincipalHasCapability(pr, readPrivateCap) {
				return fmt.Errorf("%w: missing capability %q to read private %s", ErrForbidden, readPrivateCap, ct.Slug)
			}
		}
		return nil

	case "cms.preview":
		if existing != nil && existing.Status != StatusPublished {
			if !isOwner && !p.PrincipalHasCapability(pr, editOthersCap) {
				return fmt.Errorf("%w: missing capability %q to preview another author's unpublished %s", ErrForbidden, editOthersCap, ct.Slug)
			}
			if isOwner && !p.PrincipalHasCapability(pr, editCap) {
				return fmt.Errorf("%w: missing capability %q to preview unpublished %s", ErrForbidden, editCap, ct.Slug)
			}
		}
		if existing != nil && existing.Visibility == "private" && !isOwner && !p.PrincipalHasCapability(pr, readPrivateCap) {
			return fmt.Errorf("%w: missing capability %q to view private %s", ErrForbidden, readPrivateCap, ct.Slug)
		}
		return nil

	case "cms.save", "cms.autosave", "cms.rollback", "cms.translate":
		if !p.PrincipalHasCapability(pr, editCap) {
			return fmt.Errorf("%w: missing capability %q", ErrForbidden, editCap)
		}
		if existing != nil && !isOwner && !p.PrincipalHasCapability(pr, editOthersCap) {
			return fmt.Errorf("%w: cannot edit another author's %s (missing %q)", ErrForbidden, ct.Slug, editOthersCap)
		}
		if existing != nil && (existing.Status == StatusPublished || existing.Status == StatusScheduled) {
			if !p.PrincipalHasCapability(pr, editPublishedCap) && !p.PrincipalHasCapability(pr, editOthersCap) {
				return fmt.Errorf("%w: cannot modify already-published %s (missing %q)", ErrForbidden, ct.Slug, editPublishedCap)
			}
		}
		if newAuthorID != "" && newAuthorID != pr.ID && (existing == nil || newAuthorID != existing.AuthorID) {
			if !p.PrincipalHasCapability(pr, editOthersCap) {
				return fmt.Errorf("%w: cannot reassign author without %q", ErrForbidden, editOthersCap)
			}
		}
		return nil

	case "cms.transition":
		if !p.PrincipalHasCapability(pr, editCap) {
			return fmt.Errorf("%w: missing capability %q", ErrForbidden, editCap)
		}
		if existing != nil && !isOwner && !p.PrincipalHasCapability(pr, editOthersCap) {
			return fmt.Errorf("%w: cannot transition another author's %s (missing %q)", ErrForbidden, ct.Slug, editOthersCap)
		}
		if targetStatus == StatusPublished || targetStatus == StatusScheduled || targetStatus == StatusArchived {
			if !p.PrincipalHasCapability(pr, publishCap) {
				return fmt.Errorf("%w: missing capability %q to set status %q", ErrForbidden, publishCap, targetStatus)
			}
		}
		if existing != nil && existing.Status == StatusPublished && targetStatus == StatusDraft {
			if !p.PrincipalHasCapability(pr, editPublishedCap) && !p.PrincipalHasCapability(pr, publishCap) {
				return fmt.Errorf("%w: missing capability %q to unpublish %s", ErrForbidden, editPublishedCap, ct.Slug)
			}
		}
		if targetStatus == StatusTrash {
			return p.checkContentAuthz(ctx, pr, "cms.delete", ct, existing, targetStatus, "")
		}
		return nil

	case "cms.delete", "cms.trash":
		if existing == nil {
			if !p.PrincipalHasCapability(pr, deleteOthersCap) {
				return fmt.Errorf("%w: missing capability %q", ErrForbidden, deleteOthersCap)
			}
			return nil
		}
		if !isOwner {
			if !p.PrincipalHasCapability(pr, deleteOthersCap) {
				return fmt.Errorf("%w: cannot delete another author's %s (missing %q)", ErrForbidden, ct.Slug, deleteOthersCap)
			}
			return nil
		}
		if !p.PrincipalHasCapability(pr, deleteCap) {
			return fmt.Errorf("%w: missing capability %q", ErrForbidden, deleteCap)
		}
		if existing.Status == StatusPublished || existing.Status == StatusScheduled || existing.PreviousStatus == StatusPublished {
			if !p.PrincipalHasCapability(pr, deletePublishedCap) && !p.PrincipalHasCapability(pr, deleteOthersCap) {
				return fmt.Errorf("%w: cannot delete published %s (missing %q)", ErrForbidden, ct.Slug, deletePublishedCap)
			}
		}
		return nil
	}
	return nil
}

// UserPostCounts returns the number of non-trashed content entries authored by each user ID.
func (p *Panel) UserPostCounts(tenantID string) map[string]int {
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
		if it.AuthorID != "" {
			counts[it.AuthorID]++
		}
	}
	p.cms.mu.RUnlock()
	return counts
}

// ListUsers returns UserAccounts filtered by tenantID, role, and search query (PasswordHash scrubbed).
func (p *Panel) ListUsers(ctx context.Context, pr *Principal, roleFilter, search string) ([]UserAccount, map[string]int, error) {
	if err := p.checkCapability(ctx, pr, "users.list", "users", "list_users"); err != nil {
		return nil, nil, err
	}
	tid := effectiveTenantID(pr, true)
	rf := strings.ToLower(strings.TrimSpace(roleFilter))
	needle := strings.ToLower(strings.TrimSpace(search))

	roleCounts := make(map[string]int)
	var out []UserAccount

	p.cms.mu.RLock()
	for _, u := range p.cms.Users {
		if tid != "" && u.TenantID != "" && u.TenantID != tid {
			continue
		}
		roleCounts["all"]++
		for _, r := range u.Roles {
			roleCounts[strings.ToLower(r)]++
		}
		if rf != "" && rf != "all" && !slices.ContainsFunc(u.Roles, func(r string) bool { return strings.EqualFold(r, rf) }) {
			continue
		}
		if needle != "" &&
			!strings.Contains(strings.ToLower(u.Username), needle) &&
			!strings.Contains(strings.ToLower(u.Email), needle) &&
			!strings.Contains(strings.ToLower(u.DisplayName), needle) {
			continue
		}
		out = append(out, u.PublicView())
	}
	p.cms.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Username == out[j].Username {
			return out[i].ID < out[j].ID
		}
		return out[i].Username < out[j].Username
	})
	return out, roleCounts, nil
}

// GetUser retrieves a UserAccount by ID (scrubbing PasswordHash). Operators may view their own account with "read", or others with "list_users"/"edit_users".
func (p *Panel) GetUser(ctx context.Context, pr *Principal, id string) (UserAccount, error) {
	if pr == nil && !p.cfg.AllowUnauthenticated {
		return UserAccount{}, ErrUnauthenticated
	}
	if pr != nil && pr.ID != id {
		if err := p.checkCapability(ctx, pr, "users.view", "users", "list_users"); err != nil {
			return UserAccount{}, err
		}
	} else {
		if err := p.checkCapability(ctx, pr, "profile.view", "profile", "read"); err != nil {
			return UserAccount{}, err
		}
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.RLock()
	u, ok := p.cms.Users[id]
	p.cms.mu.RUnlock()
	if !ok || (tid != "" && u.TenantID != "" && u.TenantID != tid) {
		return UserAccount{}, ErrNotFound
	}
	return u.PublicView(), nil
}

// EnsurePrincipalUserAccount returns the persisted UserAccount for pr, or synthesizes an ephemeral profile view if not yet saved.
func (p *Panel) EnsurePrincipalUserAccount(pr *Principal) UserAccount {
	if pr == nil {
		return UserAccount{}
	}
	p.cms.mu.RLock()
	u, ok := p.cms.Users[pr.ID]
	p.cms.mu.RUnlock()
	if ok {
		return u.PublicView()
	}
	roles := slices.Clone(pr.Roles)
	if len(roles) == 0 {
		if pr.IsSuperAdmin {
			roles = []string{"administrator"}
		} else {
			roles = []string{"subscriber"}
		}
	}
	name := pr.Name
	if name == "" {
		name = pr.ID
	}
	return UserAccount{
		ID:          pr.ID,
		TenantID:    pr.TenantID,
		Username:    Slugify(pr.ID),
		Email:       pr.Email,
		DisplayName: name,
		Roles:       roles,
		Status:      "active",
	}
}

// CreateUser validates, hashes password, persists, and audits a new UserAccount.
func (p *Panel) CreateUser(ctx context.Context, pr *Principal, in UserInput) (UserAccount, error) {
	if err := p.checkCapability(ctx, pr, "users.create", "users", "create_users"); err != nil {
		return UserAccount{}, err
	}
	verr := &ValidationError{}
	username := Slugify(in.Username)
	if username == "" {
		verr.Add("username", "Valid lowercase username is required")
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if email == "" {
		verr.Add("email", "Email address is required")
	} else if _, err := mail.ParseAddress(email); err != nil {
		verr.Add("email", "Must be a valid email address")
	}
	if in.Website != "" && !IsSafeHrefOrSrc(in.Website) {
		verr.Add("website", "Website must be an http:// or https:// URL")
	}

	tid := effectiveTenantID(pr, true)
	rm := p.effectiveRoleMap(tid)
	var roles []string
	for _, r := range in.Roles {
		rn := Slugify(r)
		if rn == "" {
			continue
		}
		if _, exists := rm[rn]; !exists {
			verr.Add("roles", fmt.Sprintf("Unknown role %q", rn))
			continue
		}
		if !slices.Contains(roles, rn) {
			roles = append(roles, rn)
		}
	}
	if len(roles) == 0 {
		defRole := "subscriber"
		if gen := p.getSettingsValues(tid)["general"]; gen != nil {
			if dr := Slugify(fmt.Sprint(gen["default_role"])); dr != "" {
				if _, ok := rm[dr]; ok {
					defRole = dr
				}
			}
		}
		roles = []string{defRole}
	}
	if slices.Contains(roles, "administrator") && !p.PrincipalHasCapability(pr, "promote_users") {
		return UserAccount{}, fmt.Errorf("%w: promote_users capability required to grant administrator role", ErrForbidden)
	}

	var pwHash string
	if strings.TrimSpace(in.Password) != "" {
		h, err := p.HashPasswordForTenant(tid, in.Password)
		if err != nil {
			verr.Add("password", err.Error())
		} else {
			pwHash = h
		}
	} else {
		verr.Add("password", "Password (minimum 8 characters) is required for new users")
	}
	if verr.HasAny() {
		return UserAccount{}, verr
	}

	status := strings.ToLower(strings.TrimSpace(in.Status))
	if status != "suspended" {
		status = "active"
	}
	firstName := strings.TrimSpace(in.FirstName)
	lastName := strings.TrimSpace(in.LastName)
	nickname := strings.TrimSpace(in.Nickname)
	if nickname == "" {
		nickname = username
	}
	disp := strings.TrimSpace(in.DisplayName)
	if disp == "" {
		disp = strings.TrimSpace(firstName + " " + lastName)
	}
	if disp == "" {
		disp = username
	}
	now := time.Now().UTC()
	uid := strings.TrimSpace(in.ID)
	if uid == "" {
		uid = newRandomID("usr")
	}

	p.cms.mu.Lock()
	if p.cms.Users == nil {
		p.cms.Users = make(map[string]UserAccount)
	}
	for _, existing := range p.cms.Users {
		if tid != "" && existing.TenantID != "" && existing.TenantID != tid {
			continue
		}
		if existing.Username == username {
			p.cms.mu.Unlock()
			ve := &ValidationError{}
			ve.Add("username", fmt.Sprintf("Username %q is already registered", username))
			return UserAccount{}, ve
		}
		if strings.EqualFold(existing.Email, email) {
			p.cms.mu.Unlock()
			ve := &ValidationError{}
			ve.Add("email", fmt.Sprintf("Email %q is already registered", email))
			return UserAccount{}, ve
		}
	}

	acct := UserAccount{
		ID:           uid,
		TenantID:     tid,
		Username:     username,
		Email:        email,
		FirstName:    firstName,
		LastName:     lastName,
		Nickname:     nickname,
		DisplayName:  disp,
		Bio:          strings.TrimSpace(in.Bio),
		Website:      strings.TrimSpace(in.Website),
		AvatarMedia:  strings.TrimSpace(in.AvatarMedia),
		Locale:       strings.TrimSpace(in.Locale),
		Roles:        roles,
		Status:       status,
		PasswordHash: pwHash,
		SessionEpoch: 1,
		TermIDs:      slices.Clone(in.TermIDs),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	p.cms.Users[uid] = acct
	if err := p.cms.persistLocked(); err != nil {
		delete(p.cms.Users, uid)
		p.cms.mu.Unlock()
		return UserAccount{}, err
	}
	p.cms.mu.Unlock()

	if len(in.Meta) > 0 {
		savedMeta, mErr := p.SaveObjectMeta(ctx, pr, ObjectMetaTarget{Kind: "user", ObjectID: uid, TenantID: tid}, in.Meta)
		if mErr != nil {
			return UserAccount{}, mErr
		}
		acct.Meta = savedMeta
	}

	auditMeta := map[string]any{
		"username":               acct.Username,
		"roles":                  acct.Roles,
		"send_user_notification": in.SendUserNotification,
	}
	if err := p.recordAudit(ctx, pr, "user.created", "users", acct.ID,
		fmt.Sprintf("Created user %q (%s) with roles [%s]", acct.Username, acct.Email, strings.Join(acct.Roles, ",")),
		auditMeta); err != nil {
		return UserAccount{}, err
	}
	return acct.PublicView(), nil
}

// UpdateUser updates an existing UserAccount (requiring edit_users, and promote_users when changing roles).
func (p *Panel) UpdateUser(ctx context.Context, pr *Principal, id string, in UserInput) (UserAccount, error) {
	if err := p.checkCapability(ctx, pr, "users.update", "users", "edit_users"); err != nil {
		return UserAccount{}, err
	}
	tid := effectiveTenantID(pr, true)
	rm := p.effectiveRoleMap(tid)
	canPromote := p.PrincipalHasCapability(pr, "promote_users")

	p.cms.mu.Lock()
	existing, ok := p.cms.Users[id]
	if !ok || (tid != "" && existing.TenantID != "" && existing.TenantID != tid) {
		p.cms.mu.Unlock()
		return UserAccount{}, ErrNotFound
	}

	verr := &ValidationError{}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if email == "" {
		email = existing.Email
	} else if _, err := mail.ParseAddress(email); err != nil {
		verr.Add("email", "Must be a valid email address")
	}
	for _, other := range p.cms.Users {
		if other.ID != id && (tid == "" || other.TenantID == "" || other.TenantID == tid) && strings.EqualFold(other.Email, email) {
			verr.Add("email", fmt.Sprintf("Email %q is already in use", email))
			break
		}
	}
	if in.Website != "" && !IsSafeHrefOrSrc(in.Website) {
		verr.Add("website", "Website must be an http:// or https:// URL")
	}

	roles := slices.Clone(existing.Roles)
	if len(in.Roles) > 0 {
		var nextRoles []string
		for _, r := range in.Roles {
			rn := Slugify(r)
			if rn == "" {
				continue
			}
			if _, exists := rm[rn]; !exists {
				verr.Add("roles", fmt.Sprintf("Unknown role %q", rn))
				continue
			}
			if !slices.Contains(nextRoles, rn) {
				nextRoles = append(nextRoles, rn)
			}
		}
		if len(nextRoles) > 0 && !slices.Equal(roles, nextRoles) {
			if !canPromote {
				p.cms.mu.Unlock()
				return UserAccount{}, fmt.Errorf("%w: missing capability \"promote_users\" to change user roles", ErrForbidden)
			}
			if pr != nil && pr.ID == id && slices.Contains(existing.Roles, "administrator") && !slices.Contains(nextRoles, "administrator") {
				p.cms.mu.Unlock()
				return UserAccount{}, fmt.Errorf("%w: cannot demote your own administrator role", ErrConflict)
			}
			roles = nextRoles
		}
	}

	pwHash := existing.PasswordHash
	sessionEpoch := existing.SessionEpoch
	if strings.TrimSpace(in.Password) != "" {
		h, err := HashAdminPassword(in.Password)
		if err != nil {
			verr.Add("password", err.Error())
		} else {
			pwHash = h
			sessionEpoch++
		}
	}
	if verr.HasAny() {
		p.cms.mu.Unlock()
		return UserAccount{}, verr
	}

	updated := existing
	updated.Email = email
	if in.FirstName != "" {
		updated.FirstName = strings.TrimSpace(in.FirstName)
	}
	if in.LastName != "" {
		updated.LastName = strings.TrimSpace(in.LastName)
	}
	if in.Nickname != "" {
		updated.Nickname = strings.TrimSpace(in.Nickname)
	}
	if strings.TrimSpace(in.DisplayName) != "" {
		updated.DisplayName = strings.TrimSpace(in.DisplayName)
	}
	updated.Bio = strings.TrimSpace(in.Bio)
	updated.Website = strings.TrimSpace(in.Website)
	if in.AvatarMedia != "" {
		updated.AvatarMedia = strings.TrimSpace(in.AvatarMedia)
	}
	if in.Locale != "" {
		updated.Locale = strings.TrimSpace(in.Locale)
	}
	if in.Status == "active" || in.Status == "suspended" {
		if pr != nil && pr.ID == id && in.Status == "suspended" {
			p.cms.mu.Unlock()
			return UserAccount{}, fmt.Errorf("%w: cannot suspend your own active account", ErrConflict)
		}
		updated.Status = in.Status
		if in.Status == "suspended" {
			sessionEpoch++
		}
	}
	if len(in.TermIDs) > 0 {
		updated.TermIDs = slices.Clone(in.TermIDs)
	}
	updated.Roles = roles
	updated.PasswordHash = pwHash
	updated.SessionEpoch = sessionEpoch
	updated.UpdatedAt = time.Now().UTC()

	p.cms.Users[id] = updated
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Users[id] = existing
		p.cms.mu.Unlock()
		return UserAccount{}, err
	}
	p.cms.mu.Unlock()

	if len(in.Meta) > 0 {
		savedMeta, mErr := p.SaveObjectMeta(ctx, pr, ObjectMetaTarget{Kind: "user", ObjectID: id, TenantID: tid}, in.Meta)
		if mErr != nil {
			return UserAccount{}, mErr
		}
		updated.Meta = savedMeta
	}

	if err := p.recordAudit(ctx, pr, "user.updated", "users", id,
		fmt.Sprintf("Updated user %q (roles: %s, status: %s)", updated.Username, strings.Join(updated.Roles, ","), updated.Status),
		map[string]any{"roles": updated.Roles, "status": updated.Status}); err != nil {
		return UserAccount{}, err
	}
	return updated.PublicView(), nil
}

// UpdateOwnProfile allows any authenticated operator (including Subscriber) to update their own profile and password,
// while strictly forbidding role escalation.
func (p *Panel) UpdateOwnProfile(ctx context.Context, pr *Principal, in ProfileInput) (UserAccount, error) {
	if err := p.checkCapability(ctx, pr, "profile.update", "profile", "read"); err != nil {
		return UserAccount{}, err
	}
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return UserAccount{}, ErrUnauthenticated
	}

	verr := &ValidationError{}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if email != "" {
		if _, err := mail.ParseAddress(email); err != nil {
			verr.Add("email", "Must be a valid email address")
		}
	}
	if in.Website != "" && !IsSafeHrefOrSrc(in.Website) {
		verr.Add("website", "Website must be an http:// or https:// URL")
	}

	tid := effectiveTenantID(pr, true)
	now := time.Now().UTC()
	fallbackBase := p.EnsurePrincipalUserAccount(pr)
	pwPolicy := p.GetPasswordSecurityPolicy(tid)

	p.cms.mu.Lock()
	if p.cms.Users == nil {
		p.cms.Users = make(map[string]UserAccount)
	}
	acct, existed := p.cms.Users[pr.ID]
	if !existed {
		fallbackBase.CreatedAt = now
		fallbackBase.SessionEpoch = 1
		acct = fallbackBase
	}
	prev := acct

	if email != "" {
		for _, other := range p.cms.Users {
			if other.ID != pr.ID && (tid == "" || other.TenantID == "" || other.TenantID == tid) && strings.EqualFold(other.Email, email) {
				verr.Add("email", fmt.Sprintf("Email %q is already in use", email))
				break
			}
		}
		acct.Email = email
	}
	if strings.TrimSpace(in.NewPassword) != "" {
		if acct.PasswordHash != "" && !VerifyAdminPassword(acct.PasswordHash, in.CurrentPassword) {
			verr.Add("current_password", "Current password is incorrect")
		} else {
			h, err := hashPasswordWithPolicy(pwPolicy, in.NewPassword)
			if err != nil {
				verr.Add("new_password", err.Error())
			} else {
				acct.PasswordHash = h
				acct.SessionEpoch++
			}
		}
	}
	if verr.HasAny() {
		p.cms.mu.Unlock()
		return UserAccount{}, verr
	}

	if in.FirstName != "" {
		acct.FirstName = strings.TrimSpace(in.FirstName)
	}
	if in.LastName != "" {
		acct.LastName = strings.TrimSpace(in.LastName)
	}
	if in.Nickname != "" {
		acct.Nickname = strings.TrimSpace(in.Nickname)
	}
	if strings.TrimSpace(in.DisplayName) != "" {
		acct.DisplayName = strings.TrimSpace(in.DisplayName)
	}
	acct.Bio = strings.TrimSpace(in.Bio)
	acct.Website = strings.TrimSpace(in.Website)
	acct.AvatarMedia = strings.TrimSpace(in.AvatarMedia)
	if in.Locale != "" {
		acct.Locale = strings.TrimSpace(in.Locale)
	}
	acct.UpdatedAt = now
	p.cms.Users[pr.ID] = acct
	if err := p.cms.persistLocked(); err != nil {
		if existed {
			p.cms.Users[pr.ID] = prev
		} else {
			delete(p.cms.Users, pr.ID)
		}
		p.cms.mu.Unlock()
		return UserAccount{}, err
	}
	p.cms.mu.Unlock()

	if len(in.Meta) > 0 {
		savedMeta, mErr := p.SaveObjectMeta(ctx, pr, ObjectMetaTarget{Kind: "profile", ObjectID: pr.ID, TenantID: tid}, in.Meta)
		if mErr != nil {
			return UserAccount{}, mErr
		}
		acct.Meta = savedMeta
	}

	if err := p.recordAudit(ctx, pr, "profile.updated", "profile", pr.ID, fmt.Sprintf("Updated own profile (%s)", acct.DisplayName), nil); err != nil {
		return UserAccount{}, err
	}
	return acct.PublicView(), nil
}

// RevokeUserSessions increments SessionEpoch on targetUserID so existing session tokens bound to prior epochs are rejected.
func (p *Panel) RevokeUserSessions(ctx context.Context, pr *Principal, targetUserID string) (int, error) {
	if pr == nil && !p.cfg.AllowUnauthenticated {
		return 0, ErrUnauthenticated
	}
	if pr != nil && pr.ID != targetUserID {
		if err := p.checkCapability(ctx, pr, "users.revoke_sessions", "users", "edit_users"); err != nil {
			return 0, err
		}
	} else {
		if err := p.checkCapability(ctx, pr, "profile.revoke_sessions", "profile", "read"); err != nil {
			return 0, err
		}
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	acct, ok := p.cms.Users[targetUserID]
	if !ok || (tid != "" && acct.TenantID != "" && acct.TenantID != tid) {
		p.cms.mu.Unlock()
		return 0, ErrNotFound
	}
	acct.SessionEpoch++
	acct.UpdatedAt = time.Now().UTC()
	p.cms.Users[targetUserID] = acct
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return 0, err
	}
	newEpoch := acct.SessionEpoch
	p.cms.mu.Unlock()

	_ = p.recordAudit(ctx, pr, "user.sessions_revoked", "users", targetUserID, fmt.Sprintf("Revoked active sessions for %q (epoch %d)", acct.Username, newEpoch), nil)
	return newEpoch, nil
}

// DeleteUser deletes a UserAccount, blocking self-deletion and optionally reassigning authored CMS content to reassignToID.
func (p *Panel) DeleteUser(ctx context.Context, pr *Principal, id, reassignToID string, confirmed bool) (reassignedCount int, err error) {
	if err := p.checkCapability(ctx, pr, "users.delete", "users", "delete_users"); err != nil {
		return 0, err
	}
	if !confirmed {
		return 0, ErrConfirmationRequired
	}
	if pr != nil && pr.ID == id {
		return 0, fmt.Errorf("%w: you cannot delete your own currently signed-in account", ErrConflict)
	}
	tid := effectiveTenantID(pr, true)
	reassignToID = strings.TrimSpace(reassignToID)

	p.cms.mu.Lock()
	victim, ok := p.cms.Users[id]
	if !ok || (tid != "" && victim.TenantID != "" && victim.TenantID != tid) {
		p.cms.mu.Unlock()
		return 0, ErrNotFound
	}
	var targetAuthorName string
	if reassignToID != "" {
		if reassignToID == id {
			p.cms.mu.Unlock()
			return 0, fmt.Errorf("%w: cannot reassign content to the user being deleted", ErrConflict)
		}
		targetUser, exists := p.cms.Users[reassignToID]
		if !exists || (tid != "" && targetUser.TenantID != "" && targetUser.TenantID != tid) {
			p.cms.mu.Unlock()
			return 0, fmt.Errorf("%w: reassignment user %q not found", ErrNotFound, reassignToID)
		}
		targetAuthorName = targetUser.DisplayName
	}

	reassigned := 0
	prevContent := make(map[string]ContentItem)
	for cid, it := range p.cms.Content {
		if it.AuthorID == id && (tid == "" || it.TenantID == "" || it.TenantID == tid) {
			prevContent[cid] = it
			if reassignToID != "" {
				it.AuthorID = reassignToID
				if targetAuthorName != "" {
					it.AuthorName = targetAuthorName
				}
				p.cms.Content[cid] = it
				reassigned++
			}
		}
	}
	delete(p.cms.Users, id)
	delete(p.cms.UserPrefs, id)
	if tid != "" {
		delete(p.cms.UserPrefs, tid+":"+id)
	}
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Users[id] = victim
		for cid, old := range prevContent {
			p.cms.Content[cid] = old
		}
		p.cms.mu.Unlock()
		return 0, err
	}
	p.cms.mu.Unlock()

	if auditErr := p.recordAudit(ctx, pr, "user.deleted", "users", id,
		fmt.Sprintf("Deleted user %q (reassigned %d items to %q)", victim.Username, reassigned, reassignToID),
		map[string]any{"reassigned_to": reassignToID, "reassigned_count": reassigned}); auditErr != nil {
		return reassigned, auditErr
	}
	return reassigned, nil
}

// AuthenticateUserPassword verifies username-or-email + password against CMSState.Users and returns a ready Principal.
func (p *Panel) AuthenticateUserPassword(ctx context.Context, tenantID, identifier, password string) (*Principal, error) {
	ident := strings.ToLower(strings.TrimSpace(identifier))
	if ident == "" || password == "" {
		return nil, ErrUnauthenticated
	}

	p.cms.mu.Lock()
	var matched *UserAccount
	for id, u := range p.cms.Users {
		if tenantID != "" && u.TenantID != "" && u.TenantID != tenantID {
			continue
		}
		if u.Username == ident || Slugify(ident) == u.Username || strings.EqualFold(u.Email, ident) {
			cp := p.cms.Users[id]
			matched = &cp
			break
		}
	}
	if matched == nil || matched.PasswordHash == "" || !VerifyAdminPassword(matched.PasswordHash, password) {
		p.cms.mu.Unlock()
		return nil, ErrUnauthenticated
	}
	if matched.Status == "suspended" || matched.Status == "disabled" {
		p.cms.mu.Unlock()
		return nil, fmt.Errorf("%w: account %q is suspended", ErrForbidden, matched.Username)
	}
	now := time.Now().UTC()
	matched.LastLoginAt = &now
	p.cms.Users[matched.ID] = *matched
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()

	p.MaybeRehashUserPasswordOnLogin(ctx, matched.TenantID, matched.ID, password)
	pr := p.PrincipalForUser(*matched)
	_ = p.recordAudit(ctx, pr, "user.authenticated", "users", matched.ID, fmt.Sprintf("User %q signed in", matched.Username), nil)
	return pr, nil
}

// PrincipalForUser constructs an *admin.Principal populated with the UserAccount's roles, capabilities, and session epoch.
func (p *Panel) PrincipalForUser(u UserAccount) *Principal {
	rm := p.effectiveRoleMap(u.TenantID)
	var perms []string
	isSuper := false
	for _, r := range u.Roles {
		rn := strings.ToLower(strings.TrimSpace(r))
		if rn == "administrator" || rn == "super_admin" || rn == "admin" {
			isSuper = true
		}
		if spec, ok := rm[rn]; ok {
			for _, c := range spec.Capabilities {
				if !slices.Contains(perms, c) {
					perms = append(perms, c)
				}
			}
		}
	}
	return &Principal{
		ID:           u.ID,
		Name:         u.DisplayName,
		Email:        u.Email,
		TenantID:     u.TenantID,
		Roles:        slices.Clone(u.Roles),
		Permissions:  perms,
		IsSuperAdmin: isSuper,
		Attributes: map[string]string{
			"username":      u.Username,
			"session_epoch": strconv.Itoa(u.SessionEpoch),
		},
	}
}
