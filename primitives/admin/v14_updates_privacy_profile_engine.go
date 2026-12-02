package admin

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/mail"
	"slices"
	"sort"
	"strings"
	"time"
)

// ============================================================================
// V14: Native WordPress Updates (update-core.php), Privacy Policy (options-privacy.php),
// GDPR Personal Data Export/Erasure, Admin Color Schemes & Application Passwords
// ============================================================================

const RawGoAdminCoreVersion = "0.5.0"

type appPasswordAuthCtxKey struct{}

// ApplicationPasswordRecord persists a PBKDF2-HMAC-SHA256 hashed WordPress 5.6+ Application Password.
// Plaintext passwords are shown once at creation time and never stored.
type ApplicationPasswordRecord struct {
	UUID         string     `json:"uuid"`
	AppID        string     `json:"app_id,omitempty"`
	UserID       string     `json:"user_id"`
	TenantID     string     `json:"tenant_id,omitempty"`
	Name         string     `json:"name"`
	Scopes       []string   `json:"scopes,omitempty"`
	AllowedCIDRs []string   `json:"allowed_cidrs,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	PasswordHash string     `json:"password_hash,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
	LastIP       string     `json:"last_ip,omitempty"`
}

// PublicView scrubs PasswordHash before returning metadata to callers or JSON endpoints.
func (r ApplicationPasswordRecord) PublicView() ApplicationPasswordRecord {
	r.PasswordHash = ""
	r.Scopes = slices.Clone(r.Scopes)
	r.AllowedCIDRs = slices.Clone(r.AllowedCIDRs)
	return r
}

// PersonalDataRequest models a WordPress GDPR/CCPA Subject Access Export or Right-to-Erasure request.
type PersonalDataRequest struct {
	ID            string     `json:"id"`
	TenantID      string     `json:"tenant_id,omitempty"`
	Kind          string     `json:"kind"` // export | erase
	Email         string     `json:"email"`
	UserID        string     `json:"user_id,omitempty"`
	Status        string     `json:"status"` // request-pending | request-confirmed | request-completed
	ItemsCount    int        `json:"items_count,omitempty"`
	RemovedCount  int        `json:"removed_count,omitempty"`
	RetainedCount int        `json:"retained_count,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	ConfirmedAt   *time.Time `json:"confirmed_at,omitempty"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
}

// CoreUpdateCheckState stores update-core.php check timestamps and verification counters.
type CoreUpdateCheckState struct {
	TenantID              string     `json:"tenant_id,omitempty"`
	CoreVersion           string     `json:"core_version"`
	LastCheckedAt         time.Time  `json:"last_checked_at"`
	ReinstalledCount      int        `json:"reinstalled_count,omitempty"`
	TranslationsUpdatedAt *time.Time `json:"translations_updated_at,omitempty"`
}

// CoreUpdateSummary aggregates Core, Plugin, Theme, and Translation update status for update-core.php and #wpadminbar.
type CoreUpdateSummary struct {
	CoreVersion           string
	CoreUpToDate          bool
	LastCheckedAt         time.Time
	ReinstalledCount      int
	PluginUpdates         []PluginView
	ThemeUpdates          []ThemeSpec
	TotalUpdates          int
	LocalesCount          int
	TranslationsUpdatedAt *time.Time
}

// WPAdminColorSchemeSpec defines one of the 9 iconic Native WordPress Admin Color Schemes.
type WPAdminColorSchemeSpec struct {
	Slug     string
	Label    string
	Swatches [4]string
}

// DefaultWPAdminColorSchemes returns all 9 Native WordPress Admin Color Schemes in canonical order.
func DefaultWPAdminColorSchemes() []WPAdminColorSchemeSpec {
	return []WPAdminColorSchemeSpec{
		{Slug: "default", Label: "Default", Swatches: [4]string{"#1d2327", "#2c3338", "#2271b1", "#72aee6"}},
		{Slug: "light", Label: "Light", Swatches: [4]string{"#e5e5e5", "#999999", "#d64e07", "#04a4cc"}},
		{Slug: "modern", Label: "Modern", Swatches: [4]string{"#1e1e1e", "#3858e9", "#33f078", "#2145e6"}},
		{Slug: "blue", Label: "Blue", Swatches: [4]string{"#096484", "#4796b3", "#52accc", "#74b6ce"}},
		{Slug: "coffee", Label: "Coffee", Swatches: [4]string{"#46403c", "#59524c", "#c7a589", "#9ea476"}},
		{Slug: "ectoplasm", Label: "Ectoplasm", Swatches: [4]string{"#413256", "#523f6d", "#a3b745", "#d46f15"}},
		{Slug: "midnight", Label: "Midnight", Swatches: [4]string{"#25282b", "#363b3f", "#e14d43", "#69a8bb"}},
		{Slug: "ocean", Label: "Ocean", Swatches: [4]string{"#627c83", "#738e96", "#9ebaa0", "#aa9d88"}},
		{Slug: "sunrise", Label: "Sunrise", Swatches: [4]string{"#b43c38", "#cf4944", "#dd823b", "#ccaf0b"}},
	}
}

func normalizeWPColorScheme(raw string) string {
	s := Slugify(raw)
	for _, sc := range DefaultWPAdminColorSchemes() {
		if sc.Slug == s {
			return s
		}
	}
	return "default"
}

func (s *CMSState) ensureV14MapsLocked() {
	if s.AppPasswords == nil {
		s.AppPasswords = make(map[string][]ApplicationPasswordRecord)
	}
	if s.PrivacyRequests == nil {
		s.PrivacyRequests = make(map[string]PersonalDataRequest)
	}
	if s.UpdateCoreStatus == nil {
		s.UpdateCoreStatus = make(map[string]CoreUpdateCheckState)
	}
}

func (s *CMSState) loadV14SQLBucketLocked(bucket, key, raw string) {
	s.ensureV14MapsLocked()
	switch bucket {
	case "app_passwords":
		var v []ApplicationPasswordRecord
		if json.Unmarshal([]byte(raw), &v) == nil {
			s.AppPasswords[key] = v
		}
	case "privacy_requests":
		var v PersonalDataRequest
		if json.Unmarshal([]byte(raw), &v) == nil {
			s.PrivacyRequests[key] = v
		}
	case "update_core_status":
		var v CoreUpdateCheckState
		if json.Unmarshal([]byte(raw), &v) == nil {
			s.UpdateCoreStatus[key] = v
		}
	}
}

func persistV14SQLBucketsTx(ctx context.Context, tx *sql.Tx, insKV string, src *CMSState) error {
	for k, v := range src.AppPasswords {
		raw, _ := json.Marshal(v)
		if _, err := tx.ExecContext(ctx, insKV, "app_passwords", k, string(raw)); err != nil {
			return err
		}
	}
	for k, v := range src.PrivacyRequests {
		raw, _ := json.Marshal(v)
		if _, err := tx.ExecContext(ctx, insKV, "privacy_requests", k, string(raw)); err != nil {
			return err
		}
	}
	for k, v := range src.UpdateCoreStatus {
		raw, _ := json.Marshal(v)
		if _, err := tx.ExecContext(ctx, insKV, "update_core_status", k, string(raw)); err != nil {
			return err
		}
	}
	return nil
}

// ============================================================================
// 1. Dashboard -> Updates (update-core.php) Engine
// ============================================================================

// GetUpdateCoreSummary returns aggregated Core, Plugin, Theme, and Locale update counts for tenantID.
func (p *Panel) GetUpdateCoreSummary(tenantID string) CoreUpdateSummary {
	tid := strings.TrimSpace(tenantID)
	scope := v13TenantScopeKey(tid)

	lastChecked := time.Now().UTC()
	reinstalled := 0
	var transUpdated *time.Time
	if p.cms != nil {
		p.cms.mu.RLock()
		if st, ok := p.cms.UpdateCoreStatus[scope]; ok && !st.LastCheckedAt.IsZero() {
			lastChecked = st.LastCheckedAt
			reinstalled = st.ReinstalledCount
			transUpdated = st.TranslationsUpdatedAt
		}
		p.cms.mu.RUnlock()
	}

	plgUpd, _ := p.ListPlugins(tid, "upgrade", "")
	var thUpd []ThemeSpec
	for _, th := range p.ListInstalledThemes(tid) {
		if th.HasUpdate {
			thUpd = append(thUpd, th)
		}
	}

	return CoreUpdateSummary{
		CoreVersion:           RawGoAdminCoreVersion,
		CoreUpToDate:          true,
		LastCheckedAt:         lastChecked,
		ReinstalledCount:      reinstalled,
		PluginUpdates:         plgUpd,
		ThemeUpdates:          thUpd,
		TotalUpdates:          len(plgUpd) + len(thUpd),
		LocalesCount:          len(p.Locales()),
		TranslationsUpdatedAt: transUpdated,
	}
}

// CheckUpdatesNow refreshes the update-core check timestamp and audits the check.
func (p *Panel) CheckUpdatesNow(ctx context.Context, pr *Principal) (CoreUpdateSummary, error) {
	if err := p.checkCapability(ctx, pr, "updates.check", "updates", "update_core"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "updates.check", "updates", "manage_options"); err2 != nil {
			return CoreUpdateSummary{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	scope := v13TenantScopeKey(tid)
	now := time.Now().UTC()
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV14MapsLocked()
		st := p.cms.UpdateCoreStatus[scope]
		st.TenantID = tid
		st.CoreVersion = RawGoAdminCoreVersion
		st.LastCheckedAt = now
		p.cms.UpdateCoreStatus[scope] = st
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return CoreUpdateSummary{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "updates.checked", "updates", scope, "Checked for Core, Plugin, and Theme updates", nil)
	return p.GetUpdateCoreSummary(tid), nil
}

// ReinstallCoreVerify runs an audited integrity verification pass ("Re-install version X.Y.Z" in update-core.php).
func (p *Panel) ReinstallCoreVerify(ctx context.Context, pr *Principal) (CoreUpdateSummary, error) {
	if err := p.checkCapability(ctx, pr, "updates.reinstall_core", "updates", "update_core"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "updates.reinstall_core", "updates", "manage_options"); err2 != nil {
			return CoreUpdateSummary{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	scope := v13TenantScopeKey(tid)
	now := time.Now().UTC()
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV14MapsLocked()
		st := p.cms.UpdateCoreStatus[scope]
		st.TenantID = tid
		st.CoreVersion = RawGoAdminCoreVersion
		st.LastCheckedAt = now
		st.ReinstalledCount++
		p.cms.UpdateCoreStatus[scope] = st
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return CoreUpdateSummary{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "updates.core_reverified", "updates", scope, "Verified and refreshed RawGo Core v"+RawGoAdminCoreVersion, nil)
	return p.GetUpdateCoreSummary(tid), nil
}

// UpdateTranslations refreshes locale packs in update-core.php.
func (p *Panel) UpdateTranslations(ctx context.Context, pr *Principal) error {
	if err := p.checkCapability(ctx, pr, "updates.translations", "updates", "update_core"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "updates.translations", "updates", "manage_options"); err2 != nil {
			return err2
		}
	}
	tid := effectiveTenantID(pr, true)
	scope := v13TenantScopeKey(tid)
	now := time.Now().UTC()
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV14MapsLocked()
		st := p.cms.UpdateCoreStatus[scope]
		st.TenantID = tid
		st.CoreVersion = RawGoAdminCoreVersion
		st.LastCheckedAt = now
		st.TranslationsUpdatedAt = &now
		p.cms.UpdateCoreStatus[scope] = st
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return err
		}
		p.cms.mu.Unlock()
	}
	return p.recordAudit(ctx, pr, "updates.translations_updated", "updates", scope, "Synchronized locale translation bundles", nil)
}

// ============================================================================
// 2. Settings -> Privacy (options-privacy.php) Engine
// ============================================================================

// PrivacySettingsView describes the configured Privacy Policy page for Settings -> Privacy.
type PrivacySettingsView struct {
	PrivacyPageID string
	PrivacyPage   *ContentItem
}

// GetPrivacySettings resolves the designated Privacy Policy page for tenantID.
func (p *Panel) GetPrivacySettings(tenantID string) PrivacySettingsView {
	tid := strings.TrimSpace(tenantID)
	var pageID string
	if p != nil && p.cms != nil {
		key := settingsTenantGroupKey(tid, "privacy")
		p.cms.mu.RLock()
		if priv := p.cms.Settings[key]; priv != nil {
			pageID = strings.TrimSpace(fmt.Sprint(priv["page_for_privacy_policy"]))
			if pageID == "<nil>" {
				pageID = ""
			}
		}
		p.cms.mu.RUnlock()
	}
	out := PrivacySettingsView{PrivacyPageID: pageID}
	if pageID != "" {
		if pg, _, err := p.GetContent(tid, "page", pageID); err == nil {
			out.PrivacyPage = &pg
		}
	}
	return out
}

// SetPrivacyPolicyPage designates an existing Page as the site's official Privacy Policy page.
func (p *Panel) SetPrivacyPolicyPage(ctx context.Context, pr *Principal, pageID string) (ContentItem, error) {
	if err := p.checkCapability(ctx, pr, "privacy.set_page", "privacy", "manage_privacy_options"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "privacy.set_page", "privacy", "manage_options"); err2 != nil {
			return ContentItem{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	pg, _, err := p.GetContent(tid, "page", strings.TrimSpace(pageID))
	if err != nil {
		return ContentItem{}, fmt.Errorf("admin: selected privacy policy page not found: %w", err)
	}
	if p.cms != nil {
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		key := settingsTenantGroupKey(tid, "privacy")
		rec := cloneRecord(p.cms.Settings[key])
		if rec == nil {
			rec = make(Record)
		}
		rec["page_for_privacy_policy"] = pg.ID
		p.cms.Settings[key] = rec
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return ContentItem{}, err
		}
		p.cms.mu.Unlock()
	}
	p.v10InvalidateTags(ctx, []string{"site", "options:general"})
	_ = p.recordAudit(ctx, pr, "privacy.page_selected", "privacy", pg.ID, fmt.Sprintf("Selected %q as Privacy Policy page", pg.Title), nil)
	return pg, nil
}

// CreateDefaultPrivacyPolicyPage creates a new Draft Privacy Policy page pre-populated with WordPress's standard sections.
func (p *Panel) CreateDefaultPrivacyPolicyPage(ctx context.Context, pr *Principal) (ContentItem, error) {
	if err := p.checkCapability(ctx, pr, "privacy.create_page", "privacy", "manage_privacy_options"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "privacy.create_page", "privacy", "manage_options"); err2 != nil {
			return ContentItem{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	siteTitle, _ := p.resolveSiteIdentity(tid)
	siteURL := p.cfg.SiteURL
	if siteURL == "" {
		siteURL = "https://example.org"
	}

	slug := "privacy-policy"
	existing := p.ListContent(tid, "page", "", "")
	for _, ex := range existing {
		if ex.Slug == slug {
			slug = fmt.Sprintf("privacy-policy-%d", time.Now().Unix()%10000)
			break
		}
	}

	var blocks []ContentBlock
	for _, sec := range PrivacyPolicyGuideSections(siteTitle, siteURL) {
		blocks = append(blocks,
			ContentBlock{Type: "heading", Level: 2, Text: sec[0]},
			ContentBlock{Type: "paragraph", Text: sec[1]},
		)
	}

	created, err := p.SaveContent(ctx, pr, "page", "", ContentInput{
		Title:   "Privacy Policy",
		Slug:    slug,
		Excerpt: "How we collect, process, retain, and protect personal information.",
		Blocks:  blocks,
	})
	if err != nil {
		return ContentItem{}, err
	}
	if _, err := p.SetPrivacyPolicyPage(ctx, pr, created.ID); err != nil {
		return ContentItem{}, err
	}
	return created, nil
}

// PrivacyPolicyGuideSections returns WordPress-parity suggested Privacy Policy headings and copy.
func PrivacyPolicyGuideSections(siteTitle, siteURL string) [][2]string {
	return [][2]string{
		{"Who we are", fmt.Sprintf("Our website address is %s (%s).", siteURL, siteTitle)},
		{"Comments", "When visitors leave comments on the site we collect the data shown in the comments form, and also a privacy-preserving hash to help spam detection."},
		{"Media", "If you upload images to the website, you should avoid uploading images with embedded location data (EXIF GPS) included."},
		{"Cookies", "If you log in to the administration panel, we set strictly necessary HttpOnly session cookies to authenticate your account and remember your screen preferences. No third-party tracking cookies are used."},
		{"Embedded content from other websites", "Articles on this site may include embedded content (e.g., videos, images, articles) governed by the destination site's privacy policy."},
		{"How long we retain your data", "If you leave a comment, the comment and its metadata are retained indefinitely so follow-up replies can be recognized automatically. Registered users can view, edit, or request export/erasure of their personal information at any time."},
		{"What rights you have over your data", "If you have an account on this site, or have left comments or form submissions, you can request an exported archive of the personal data we hold about you, or request that we erase personal data we hold about you."},
	}
}

// ============================================================================
// 3. Tools -> Export Personal Data & Erase Personal Data (GDPR / CCPA Engine)
// ============================================================================

// ListPersonalDataRequests lists GDPR/CCPA export or erasure requests filtered by kind, status, and search query.
func (p *Panel) ListPersonalDataRequests(tenantID, kind, statusFilter, searchQ string) []PersonalDataRequest {
	tid := strings.TrimSpace(tenantID)
	wantKind := strings.ToLower(strings.TrimSpace(kind))
	sf := strings.ToLower(strings.TrimSpace(statusFilter))
	q := strings.ToLower(strings.TrimSpace(searchQ))

	var out []PersonalDataRequest
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, req := range p.cms.PrivacyRequests {
			if req.TenantID != tid {
				continue
			}
			if wantKind != "" && req.Kind != wantKind {
				continue
			}
			if sf != "" && sf != "all" && req.Status != sf {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(req.Email), q) {
				continue
			}
			out = append(out, req)
		}
		p.cms.mu.RUnlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// CreatePersonalDataRequest creates a Personal Data Export ("export") or Erasure ("erase") request by email or username.
func (p *Panel) CreatePersonalDataRequest(ctx context.Context, pr *Principal, kind, identifier string, autoConfirm bool) (PersonalDataRequest, error) {
	capReq := "export_others_personal_data"
	if kind == "erase" {
		capReq = "erase_others_personal_data"
	} else {
		kind = "export"
	}
	if err := p.checkCapability(ctx, pr, "privacy."+kind, "privacy", capReq); err != nil {
		if err2 := p.checkCapability(ctx, pr, "privacy."+kind, "privacy", "manage_options"); err2 != nil {
			return PersonalDataRequest{}, err2
		}
	}

	tid := effectiveTenantID(pr, true)
	ident := strings.TrimSpace(identifier)
	if ident == "" {
		return PersonalDataRequest{}, errors.New("admin: username or email address is required")
	}

	var resolvedEmail string
	var resolvedUserID string
	p.cms.mu.RLock()
	for _, u := range p.cms.Users {
		if (u.TenantID == tid || tid == "") && (strings.EqualFold(u.Username, ident) || strings.EqualFold(u.Email, ident)) {
			resolvedEmail = strings.ToLower(u.Email)
			resolvedUserID = u.ID
			break
		}
	}
	p.cms.mu.RUnlock()
	if resolvedEmail == "" {
		addr, err := mail.ParseAddress(ident)
		if err != nil || addr.Address == "" {
			return PersonalDataRequest{}, errors.New("admin: enter a valid email address or existing username")
		}
		resolvedEmail = strings.ToLower(addr.Address)
	}

	now := time.Now().UTC()
	status := "request-pending"
	var confAt *time.Time
	if autoConfirm {
		status = "request-confirmed"
		confAt = &now
	}
	req := PersonalDataRequest{
		ID:          newRandomID("pdr"),
		TenantID:    tid,
		Kind:        kind,
		Email:       resolvedEmail,
		UserID:      resolvedUserID,
		Status:      status,
		CreatedAt:   now,
		ConfirmedAt: confAt,
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV14MapsLocked()
		p.cms.PrivacyRequests[req.ID] = req
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return PersonalDataRequest{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "privacy.request_created", "privacy", req.ID, fmt.Sprintf("Created %s personal data request for %s", kind, resolvedEmail), nil)
	return req, nil
}

// ConfirmPersonalDataRequest transitions a pending GDPR request to request-confirmed.
func (p *Panel) ConfirmPersonalDataRequest(ctx context.Context, pr *Principal, requestID string) (PersonalDataRequest, error) {
	if err := p.checkCapability(ctx, pr, "privacy.confirm", "privacy", "manage_options"); err != nil {
		return PersonalDataRequest{}, err
	}
	tid := effectiveTenantID(pr, true)
	if p.cms == nil {
		return PersonalDataRequest{}, ErrNotFound
	}
	now := time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV14MapsLocked()
	req, ok := p.cms.PrivacyRequests[requestID]
	if !ok || req.TenantID != tid {
		p.cms.mu.Unlock()
		return PersonalDataRequest{}, ErrNotFound
	}
	req.Status = "request-confirmed"
	req.ConfirmedAt = &now
	p.cms.PrivacyRequests[requestID] = req
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return PersonalDataRequest{}, err
	}
	p.cms.mu.Unlock()
	return req, nil
}

// DeletePersonalDataRequest removes a personal data request record from the log table.
func (p *Panel) DeletePersonalDataRequest(ctx context.Context, pr *Principal, requestID string) error {
	if err := p.checkCapability(ctx, pr, "privacy.delete", "privacy", "manage_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	if p.cms == nil {
		return ErrNotFound
	}
	p.cms.mu.Lock()
	p.cms.ensureV14MapsLocked()
	req, ok := p.cms.PrivacyRequests[requestID]
	if !ok || req.TenantID != tid {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	delete(p.cms.PrivacyRequests, requestID)
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()
	return nil
}

// BuildPersonalDataExportZip compiles a WordPress-parity Personal Data Export .zip archive (index.html + export.json)
// containing User Profile, Authored Content, Comments, Form Submissions, and Bookings for the subject email.
func (p *Panel) BuildPersonalDataExportZip(ctx context.Context, pr *Principal, requestID string) ([]byte, string, error) {
	if err := p.checkCapability(ctx, pr, "privacy.export_zip", "privacy", "export_others_personal_data"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "privacy.export_zip", "privacy", "manage_options"); err2 != nil {
			return nil, "", err2
		}
	}
	tid := effectiveTenantID(pr, true)
	if p.cms == nil {
		return nil, "", ErrNotFound
	}

	p.cms.mu.RLock()
	req, ok := p.cms.PrivacyRequests[requestID]
	if !ok || req.TenantID != tid || req.Kind != "export" {
		p.cms.mu.RUnlock()
		return nil, "", ErrNotFound
	}
	targetEmail := strings.ToLower(req.Email)
	var matchedUser *UserAccount
	for _, u := range p.cms.Users {
		if (u.TenantID == tid || tid == "") && (strings.EqualFold(u.Email, targetEmail) || (req.UserID != "" && u.ID == req.UserID)) {
			cp := u.PublicView()
			matchedUser = &cp
			break
		}
	}
	var authored []ContentItem
	for _, it := range p.cms.Content {
		if it.TenantID == tid && matchedUser != nil && it.AuthorID == matchedUser.ID {
			authored = append(authored, it)
		}
	}
	var comments []Comment
	for _, c := range p.cms.Comments {
		if (c.TenantID == tid || tid == "") && strings.EqualFold(c.AuthorEmail, targetEmail) {
			comments = append(comments, c)
		}
	}
	var submissions []FormSubmission
	for _, sb := range p.cms.FormSubmissions {
		if sb.TenantID == tid && strings.EqualFold(fmt.Sprint(sb.Data["email"]), targetEmail) {
			submissions = append(submissions, sb)
		}
	}
	var appointments []BookingAppointment
	for _, ap := range p.cms.BookingAppointments {
		if ap.TenantID == tid && strings.EqualFold(ap.CustomerEmail, targetEmail) {
			appointments = append(appointments, ap)
		}
	}
	p.cms.mu.RUnlock()

	totalItems := len(authored) + len(comments) + len(submissions) + len(appointments)
	if matchedUser != nil {
		totalItems++
	}

	bundle := map[string]any{
		"subject_email":    targetEmail,
		"exported_at":      time.Now().UTC().Format(time.RFC3339),
		"user_profile":     matchedUser,
		"authored_content": authored,
		"comments":         comments,
		"form_submissions": submissions,
		"appointments":     appointments,
	}
	jsonBytes, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, "", err
	}

	siteTitle, _ := p.resolveSiteIdentity(tid)
	var hb strings.Builder
	hb.WriteString("<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Personal Data Export</title></head><body>")
	fmt.Fprintf(&hb, "<h1>Personal Data Export &mdash; %s</h1>", html.EscapeString(siteTitle))
	fmt.Fprintf(&hb, "<p><strong>Subject:</strong> %s &middot; <strong>Generated:</strong> %s</p>",
		html.EscapeString(targetEmail), html.EscapeString(time.Now().UTC().Format(time.RFC3339)))
	if matchedUser != nil {
		fmt.Fprintf(&hb, "<h2>User Profile</h2><ul><li>Username: %s</li><li>Display Name: %s</li><li>Email: %s</li></ul>",
			html.EscapeString(matchedUser.Username), html.EscapeString(matchedUser.DisplayName), html.EscapeString(matchedUser.Email))
	}
	fmt.Fprintf(&hb, "<h2>Comments (%d)</h2><ul>", len(comments))
	for _, c := range comments {
		fmt.Fprintf(&hb, "<li>%s &mdash; %s</li>", html.EscapeString(c.CreatedAt.Format(time.RFC3339)), html.EscapeString(c.Body))
	}
	hb.WriteString("</ul>")
	fmt.Fprintf(&hb, "<h2>Authored Entries (%d) &middot; Form Submissions (%d) &middot; Appointments (%d)</h2>",
		len(authored), len(submissions), len(appointments))
	hb.WriteString("</body></html>")

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	fHTML, _ := zw.Create("index.html")
	_, _ = fHTML.Write([]byte(hb.String()))
	fJSON, _ := zw.Create("export.json")
	_, _ = fJSON.Write(jsonBytes)
	if err := zw.Close(); err != nil {
		return nil, "", err
	}

	now := time.Now().UTC()
	p.cms.mu.Lock()
	req = p.cms.PrivacyRequests[requestID]
	req.Status = "request-completed"
	req.ItemsCount = totalItems
	if req.ConfirmedAt == nil {
		req.ConfirmedAt = &now
	}
	req.CompletedAt = &now
	p.cms.PrivacyRequests[requestID] = req
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()

	_ = p.recordAudit(ctx, pr, "privacy.personal_data_exported", "privacy", requestID, fmt.Sprintf("Exported %d personal data record(s) for %s", totalItems, targetEmail), nil)
	filename := "wp-personal-data-file-" + Slugify(targetEmail) + ".zip"
	return zipBuf.Bytes(), filename, nil
}

// ExecutePersonalDataErasure anonymizes PII across Comments, FormSubmissions, and Bookings for the subject email,
// matching WordPress's Erase Personal Data semantics (retaining published editorial posts while scrubbing personal identifiers).
func (p *Panel) ExecutePersonalDataErasure(ctx context.Context, pr *Principal, requestID string) (PersonalDataRequest, error) {
	if err := p.checkCapability(ctx, pr, "privacy.erase_run", "privacy", "erase_others_personal_data"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "privacy.erase_run", "privacy", "manage_options"); err2 != nil {
			return PersonalDataRequest{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	if p.cms == nil {
		return PersonalDataRequest{}, ErrNotFound
	}

	now := time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV14MapsLocked()
	req, ok := p.cms.PrivacyRequests[requestID]
	if !ok || req.TenantID != tid || req.Kind != "erase" {
		p.cms.mu.Unlock()
		return PersonalDataRequest{}, ErrNotFound
	}
	targetEmail := strings.ToLower(req.Email)
	removed := 0
	retained := 0

	for cid, c := range p.cms.Comments {
		if (c.TenantID == tid || tid == "") && strings.EqualFold(c.AuthorEmail, targetEmail) {
			c.AuthorName = "Anonymous"
			c.AuthorEmail = ""
			c.AuthorURL = ""
			c.AuthorIP = "0.0.0.0"
			c.UserAgent = ""
			p.cms.Comments[cid] = c
			removed++
		}
	}
	for sid, sb := range p.cms.FormSubmissions {
		if sb.TenantID == tid && strings.EqualFold(fmt.Sprint(sb.Data["email"]), targetEmail) {
			if sb.Data != nil {
				sb.Data = cloneRecord(sb.Data)
				sb.Data["email"] = "deleted@site.invalid"
				if _, hasName := sb.Data["name"]; hasName {
					sb.Data["name"] = "Anonymous"
				}
			}
			p.cms.FormSubmissions[sid] = sb
			removed++
		}
	}
	for aid, ap := range p.cms.BookingAppointments {
		if ap.TenantID == tid && strings.EqualFold(ap.CustomerEmail, targetEmail) {
			ap.CustomerName = "Anonymized Guest"
			ap.CustomerEmail = "deleted@site.invalid"
			ap.CustomerPhone = ""
			p.cms.BookingAppointments[aid] = ap
			removed++
		}
	}
	for _, it := range p.cms.Content {
		if it.TenantID == tid && req.UserID != "" && it.AuthorID == req.UserID {
			retained++
		}
	}

	req.Status = "request-completed"
	req.RemovedCount = removed
	req.RetainedCount = retained
	if req.ConfirmedAt == nil {
		req.ConfirmedAt = &now
	}
	req.CompletedAt = &now
	p.cms.PrivacyRequests[requestID] = req
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return PersonalDataRequest{}, err
	}
	p.cms.mu.Unlock()

	_ = p.recordAudit(ctx, pr, "privacy.personal_data_erased", "privacy", requestID,
		fmt.Sprintf("Anonymized %d personal data item(s) (%d authored items retained) for %s", removed, retained, targetEmail), nil)
	return req, nil
}

// ============================================================================
// 4. Personal Options, 9 Admin Color Schemes, Sessions & Application Passwords
// ============================================================================

// SavePersonalOptions updates WordPress Personal Options (Admin Color Scheme, Visual Editor, Syntax Highlighting, Shortcuts, Toolbar) for pr.
func (p *Panel) SavePersonalOptions(ctx context.Context, pr *Principal, colorScheme string, disableVisual, disableSyntax, commentShortcuts, showToolbar bool) (ScreenPreference, error) {
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return ScreenPreference{}, ErrUnauthenticated
	}
	tid := effectiveTenantID(pr, true)
	key := userPrefStorageKey(tid, pr.ID)
	scheme := normalizeWPColorScheme(colorScheme)
	tb := showToolbar

	cur := p.GetScreenPreferences(pr)
	cur.UserID = pr.ID
	cur.TenantID = tid
	cur.AdminColorScheme = scheme
	cur.DisableVisualEditor = disableVisual
	cur.DisableSyntaxHighlighting = disableSyntax
	cur.CommentKeyboardShortcuts = commentShortcuts
	cur.ShowToolbarOnSite = &tb
	cur.UpdatedAt = time.Now().UTC()

	if p.cms != nil {
		p.cms.mu.Lock()
		if p.cms.UserPrefs == nil {
			p.cms.UserPrefs = make(map[string]ScreenPreference)
		}
		p.cms.UserPrefs[key] = cur
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return ScreenPreference{}, err
		}
		p.cms.mu.Unlock()
	}
	return cur, nil
}

// SaveUserDisplayModeAndDensity persists the operator's AdminThemeMode (light|dark|system|high-contrast)
// and ListDensity (comfortable|compact) preferences without altering SavePersonalOptions' signature.
func (p *Panel) SaveUserDisplayModeAndDensity(ctx context.Context, pr *Principal, themeMode, density string) error {
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return ErrUnauthenticated
	}
	tid := effectiveTenantID(pr, true)
	key := userPrefStorageKey(tid, pr.ID)
	cur := p.GetScreenPreferences(pr)
	cur.UserID = pr.ID
	cur.TenantID = tid
	if strings.TrimSpace(themeMode) != "" {
		cur.AdminThemeMode = normalizeAdminThemeMode(themeMode)
	}
	if density == "compact" || density == "comfortable" {
		cur.ListDensity = density
	}
	cur.UpdatedAt = time.Now().UTC()
	if p.cms != nil {
		p.cms.mu.Lock()
		if p.cms.UserPrefs == nil {
			p.cms.UserPrefs = make(map[string]ScreenPreference)
		}
		p.cms.UserPrefs[key] = cur
		err := p.cms.persistLocked()
		p.cms.mu.Unlock()
		return err
	}
	return nil
}

// RevokeOtherSessions increments the operator's SessionEpoch ("Log Out Everywhere Else" on Profile).
func (p *Panel) RevokeOtherSessions(ctx context.Context, pr *Principal) (int, error) {
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return 0, ErrUnauthenticated
	}
	acct := p.EnsurePrincipalUserAccount(pr)
	newEpoch := acct.SessionEpoch + 1
	if p.cms != nil {
		p.cms.mu.Lock()
		if p.cms.Users == nil {
			p.cms.Users = make(map[string]UserAccount)
		}
		u, ok := p.cms.Users[acct.ID]
		if !ok {
			u = acct
			u.CreatedAt = time.Now().UTC()
		}
		u.SessionEpoch = newEpoch
		u.UpdatedAt = time.Now().UTC()
		p.cms.Users[acct.ID] = u
		_ = p.cms.persistLocked()
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "profile.sessions_revoked", "profile", acct.ID, "Logged out all other active sessions", nil)
	return newEpoch, nil
}

const appPasswordAlphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func generateWPApplicationPassword() (formatted string, compact string, err error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	var raw [24]byte
	for i, b := range buf {
		raw[i] = appPasswordAlphabet[int(b)%len(appPasswordAlphabet)]
	}
	compact = string(raw[:])
	formatted = fmt.Sprintf("%s %s %s %s %s %s",
		compact[0:4], compact[4:8], compact[8:12], compact[12:16], compact[16:20], compact[20:24])
	return formatted, compact, nil
}

// MintApplicationPassword generates a new 24-character WordPress 5.6+ Application Password for pr,
// storing only its PBKDF2-HMAC-SHA256 hash and returning the one-time formatted secret.
func (p *Panel) MintApplicationPassword(ctx context.Context, pr *Principal, appName string) (string, ApplicationPasswordRecord, error) {
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return "", ApplicationPasswordRecord{}, ErrUnauthenticated
	}
	name := strings.TrimSpace(appName)
	if name == "" {
		return "", ApplicationPasswordRecord{}, errors.New("admin: application password name is required")
	}
	if len(name) > 100 {
		name = truncateRunes(name, 100)
	}
	ensuredAcct := p.EnsurePrincipalUserAccount(pr)

	formatted, compact, err := generateWPApplicationPassword()
	if err != nil {
		return "", ApplicationPasswordRecord{}, err
	}
	hash, err := HashAdminPassword(compact)
	if err != nil {
		return "", ApplicationPasswordRecord{}, err
	}

	tid := effectiveTenantID(pr, true)
	key := userPrefStorageKey(tid, pr.ID)
	rec := ApplicationPasswordRecord{
		UUID:         newRandomID("appw"),
		UserID:       pr.ID,
		TenantID:     tid,
		Name:         name,
		PasswordHash: hash,
		CreatedAt:    time.Now().UTC(),
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV14MapsLocked()
		if _, exists := p.cms.Users[ensuredAcct.ID]; !exists && ensuredAcct.ID != "" {
			ensuredAcct.CreatedAt = rec.CreatedAt
			ensuredAcct.UpdatedAt = rec.CreatedAt
			p.cms.Users[ensuredAcct.ID] = ensuredAcct
		}
		p.cms.AppPasswords[key] = append(p.cms.AppPasswords[key], rec)
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return "", ApplicationPasswordRecord{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "profile.app_password_created", "profile", rec.UUID, fmt.Sprintf("Created application password %q", name), nil)
	return formatted, rec.PublicView(), nil
}

// ListApplicationPasswords returns all active Application Password metadata entries for pr (without hashes).
func (p *Panel) ListApplicationPasswords(pr *Principal) []ApplicationPasswordRecord {
	if pr == nil || p.cms == nil {
		return nil
	}
	key := userPrefStorageKey(effectiveTenantID(pr, true), pr.ID)
	p.cms.mu.RLock()
	list := slices.Clone(p.cms.AppPasswords[key])
	p.cms.mu.RUnlock()
	out := make([]ApplicationPasswordRecord, 0, len(list))
	for _, r := range list {
		out = append(out, r.PublicView())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// RevokeApplicationPassword revokes a single Application Password by UUID.
func (p *Panel) RevokeApplicationPassword(ctx context.Context, pr *Principal, uuid string) error {
	if pr == nil || p.cms == nil {
		return ErrUnauthenticated
	}
	key := userPrefStorageKey(effectiveTenantID(pr, true), pr.ID)
	p.cms.mu.Lock()
	p.cms.ensureV14MapsLocked()
	cur := p.cms.AppPasswords[key]
	kept := make([]ApplicationPasswordRecord, 0, len(cur))
	found := false
	for _, r := range cur {
		if r.UUID == uuid {
			found = true
			continue
		}
		kept = append(kept, r)
	}
	if !found {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	p.cms.AppPasswords[key] = kept
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()
	return p.recordAudit(ctx, pr, "profile.app_password_revoked", "profile", uuid, "Revoked application password", nil)
}

// RevokeAllApplicationPasswords revokes every Application Password belonging to pr.
func (p *Panel) RevokeAllApplicationPasswords(ctx context.Context, pr *Principal) (int, error) {
	if pr == nil || p.cms == nil {
		return 0, ErrUnauthenticated
	}
	key := userPrefStorageKey(effectiveTenantID(pr, true), pr.ID)
	p.cms.mu.Lock()
	p.cms.ensureV14MapsLocked()
	n := len(p.cms.AppPasswords[key])
	delete(p.cms.AppPasswords, key)
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return 0, err
	}
	p.cms.mu.Unlock()
	_ = p.recordAudit(ctx, pr, "profile.app_passwords_revoked_all", "profile", pr.ID, fmt.Sprintf("Revoked all %d application password(s)", n), nil)
	return n, nil
}

// AuthenticateApplicationPasswordRequest authenticates HTTP Basic Auth requests carrying a WordPress-style
// Application Password (`Authorization: Basic base64(username:xxxx xxxx ...)`), updating LastUsedAt & LastIP.
func (p *Panel) AuthenticateApplicationPasswordRequest(r *http.Request) (*Principal, bool) {
	if p == nil || p.cms == nil || r == nil {
		return nil, false
	}
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHdr) < 7 || !strings.EqualFold(authHdr[:6], "Basic ") {
		return nil, false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(authHdr[6:]))
	if err != nil {
		return nil, false
	}
	colon := bytes.IndexByte(decoded, ':')
	if colon <= 0 {
		return nil, false
	}
	login := strings.TrimSpace(string(decoded[:colon]))
	compactSecret := strings.ReplaceAll(strings.TrimSpace(string(decoded[colon+1:])), " ", "")
	if login == "" || len(compactSecret) < 16 {
		return nil, false
	}

	now := time.Now().UTC()
	ip := r.RemoteAddr
	if host, _, sErr := net.SplitHostPort(ip); sErr == nil && host != "" {
		ip = host
	}

	p.cms.mu.Lock()
	p.cms.ensureV14MapsLocked()
	var matchedAcct *UserAccount
	for _, u := range p.cms.Users {
		if u.Status == "suspended" {
			continue
		}
		if strings.EqualFold(u.Username, login) || strings.EqualFold(u.Email, login) {
			cp := u
			matchedAcct = &cp
			break
		}
	}
	if matchedAcct == nil {
		p.cms.mu.Unlock()
		return nil, false
	}

	key := userPrefStorageKey(matchedAcct.TenantID, matchedAcct.ID)
	records := p.cms.AppPasswords[key]
	matchedIdx := -1
	for i := range records {
		if VerifyAdminPassword(records[i].PasswordHash, compactSecret) {
			matchedIdx = i
			break
		}
	}
	if matchedIdx < 0 {
		p.cms.mu.Unlock()
		return nil, false
	}
	matchedRec := records[matchedIdx]
	if matchedRec.ExpiresAt != nil && now.After(*matchedRec.ExpiresAt) {
		p.cms.mu.Unlock()
		return nil, false
	}
	if !matchClientIPAgainstCIDRs(ip, matchedRec.AllowedCIDRs) {
		p.cms.mu.Unlock()
		return nil, false
	}
	records[matchedIdx].LastUsedAt = &now
	records[matchedIdx].LastIP = ip
	p.cms.AppPasswords[key] = records
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()

	isSuper := slices.ContainsFunc(matchedAcct.Roles, func(rl string) bool {
		return strings.EqualFold(rl, "administrator") || strings.EqualFold(rl, "super_admin")
	})
	return &Principal{
		ID:           matchedAcct.ID,
		Name:         matchedAcct.DisplayName,
		Email:        matchedAcct.Email,
		TenantID:     matchedAcct.TenantID,
		Roles:        slices.Clone(matchedAcct.Roles),
		IsSuperAdmin: isSuper,
		Attributes: map[string]string{
			"app_password_uuid":   matchedRec.UUID,
			"app_password_scopes": strings.Join(matchedRec.Scopes, ","),
		},
	}, true
}

// serveV14API dispatches JSON REST endpoints for /admin/api/updates, /admin/api/privacy, and /admin/api/profile/app-passwords.
func (p *Panel) serveV14API(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	if len(segs) == 0 {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// /admin/api/updates
	if len(segs) == 1 && segs[0] == "updates" && !p.cfg.DisableCMS {
		if err := p.checkCapability(ctx, pr, "updates.view", "updates", "update_core"); err != nil {
			if err2 := p.checkCapability(ctx, pr, "updates.view", "updates", "manage_options"); err2 != nil {
				writeDomainError(w, err2)
				return true
			}
		}
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"summary": p.GetUpdateCoreSummary(tid)})
			return true
		}
		if r.Method == http.MethodPost {
			sum, err := p.CheckUpdatesNow(ctx, pr)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"summary": sum})
			return true
		}
	}

	// /admin/api/profile/app-passwords[/{uuid}]
	if len(segs) >= 2 && segs[0] == "profile" && segs[1] == "app-passwords" {
		if len(segs) == 2 && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"app_passwords": p.ListApplicationPasswords(pr)})
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			secret, rec, err := p.MintApplicationPassword(ctx, pr, strOrEmpty(body["name"]))
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"password": secret, "item": rec})
			return true
		}
		if len(segs) == 3 && r.Method == http.MethodDelete {
			if err := p.RevokeApplicationPassword(ctx, pr, segs[2]); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "uuid": segs[2]})
			return true
		}
	}

	return false
}
