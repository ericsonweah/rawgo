package admin

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/mail"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	adminLoginSessionCookieName = "rg_admin_session"
	defaultSessionTTL           = 48 * time.Hour
	rememberMeSessionTTL        = 14 * 24 * time.Hour
	passwordResetTokenTTL       = 1 * time.Hour
)

// ============================================================================
// 1. Native Login, Registration & Password Reset Engine (wp-login.php)
// ============================================================================

type signedLoginSessionClaims struct {
	TokenID      string `json:"jti,omitempty"`
	UserID       string `json:"uid"`
	TenantID     string `json:"tid,omitempty"`
	SessionEpoch int    `json:"ep"`
	ExpiresUnix  int64  `json:"exp"`
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// SanitizeLoginRedirectTo restricts post-login redirects to safe same-origin relative paths.
func SanitizeLoginRedirectTo(defaultPath, raw string) string {
	def := strings.TrimSpace(defaultPath)
	if def == "" {
		def = "/admin"
	}
	cand := strings.TrimSpace(raw)
	if cand == "" || !strings.HasPrefix(cand, "/") || strings.HasPrefix(cand, "//") || strings.HasPrefix(cand, `/\`) || strings.ContainsAny(cand, "\r\n\x00") {
		return def
	}
	return cand
}

// IssuePublicAuthCSRFToken mints a short-lived HMAC-signed CSRF token for unauthenticated `/admin/login` forms.
func (p *Panel) IssuePublicAuthCSRFToken() string {
	return p.csrf.Issue(&Principal{ID: "wp-login-public"})
}

// VerifyPublicAuthCSRFToken verifies a token minted by IssuePublicAuthCSRFToken.
func (p *Panel) VerifyPublicAuthCSRFToken(tok string) bool {
	return p.csrf.Verify(&Principal{ID: "wp-login-public"}, strings.TrimSpace(tok))
}

func (p *Panel) signLoginSessionClaims(c signedLoginSessionClaims) (string, error) {
	rawJSON, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(rawJSON)
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte("wp-session-v1|" + payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

// IssueLoginSessionCookie signs a session token bound to acct.ID and acct.SessionEpoch and writes Set-Cookie.
func (p *Panel) IssueLoginSessionCookie(w http.ResponseWriter, r *http.Request, acct UserAccount, rememberMe bool) (string, error) {
	ttl := defaultSessionTTL
	if rememberMe {
		ttl = rememberMeSessionTTL
	}
	exp := time.Now().UTC().Add(ttl)
	epoch := acct.SessionEpoch
	if epoch <= 0 {
		epoch = 1
	}
	tokenID := newRandomID("sess")
	tok, err := p.signLoginSessionClaims(signedLoginSessionClaims{
		TokenID:      tokenID,
		UserID:       acct.ID,
		TenantID:     acct.TenantID,
		SessionEpoch: epoch,
		ExpiresUnix:  exp.Unix(),
	})
	if err != nil {
		return "", err
	}
	p.RegisterIssuedUserSession(acct, tokenID, r, exp)
	ck := &http.Cookie{
		Name:     adminLoginSessionCookieName,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	}
	if rememberMe {
		ck.Expires = exp
		ck.MaxAge = int(ttl.Seconds())
	}
	http.SetCookie(w, ck)
	return tok, nil
}

// ClearLoginSessionCookie expires the rg_admin_session cookie on logout.
func (p *Panel) ClearLoginSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     adminLoginSessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// AuthenticateLoginSessionCookie validates an incoming rg_admin_session cookie against live UserAccount status and SessionEpoch.
func (p *Panel) AuthenticateLoginSessionCookie(r *http.Request) (*Principal, bool) {
	if p == nil || p.cms == nil || r == nil {
		return nil, false
	}
	ck, err := r.Cookie(adminLoginSessionCookieName)
	if err != nil || ck == nil || strings.TrimSpace(ck.Value) == "" {
		return nil, false
	}
	parts := strings.Split(strings.TrimSpace(ck.Value), ".")
	if len(parts) != 2 {
		return nil, false
	}
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte("wp-session-v1|" + parts[0]))
	wantSig := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(wantSig)) {
		return nil, false
	}
	rawJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, false
	}
	var claims signedLoginSessionClaims
	if err := json.Unmarshal(rawJSON, &claims); err != nil || claims.UserID == "" {
		return nil, false
	}
	if time.Now().UTC().Unix() > claims.ExpiresUnix {
		return nil, false
	}

	p.cms.mu.RLock()
	u, ok := p.cms.Users[claims.UserID]
	p.cms.mu.RUnlock()
	if !ok || u.Status == "suspended" || u.Status == "disabled" {
		return nil, false
	}
	curEpoch := u.SessionEpoch
	if curEpoch <= 0 {
		curEpoch = 1
	}
	if claims.SessionEpoch != curEpoch {
		return nil, false
	}
	if claims.TokenID != "" && p.IsUserSessionTokenRevoked(u.TenantID, u.ID, claims.TokenID) {
		return nil, false
	}

	isAdmin := slices.Contains(u.Roles, "administrator")
	return &Principal{
		ID:           u.ID,
		Name:         firstNonEmpty(u.DisplayName, u.Username),
		Email:        u.Email,
		Roles:        slices.Clone(u.Roles),
		TenantID:     u.TenantID,
		IsSuperAdmin: isAdmin && u.TenantID == "",
		SessionEpoch: curEpoch,
	}, true
}

// AuthenticateUserCredentials verifies a username/email + password against CMSState.Users in constant time.
func (p *Panel) AuthenticateUserCredentials(ctx context.Context, tenantID, loginOrEmail, password, clientIP string) (UserAccount, error) {
	ipKey := firstNonEmpty(strings.TrimSpace(clientIP), "local")
	now := time.Now().UTC()
	if !p.formLimiter.allow("wp-login:"+ipKey, 25, now) {
		return UserAccount{}, ErrOverloaded
	}
	ident := strings.TrimSpace(loginOrEmail)
	if ident == "" || password == "" {
		return UserAccount{}, ErrUnauthenticated
	}

	var matched *UserAccount
	p.cms.mu.RLock()
	for _, u := range p.cms.Users {
		if tenantID != "" && u.TenantID != "" && u.TenantID != tenantID {
			continue
		}
		if strings.EqualFold(u.Username, ident) || strings.EqualFold(u.Email, ident) || Slugify(ident) == u.Username {
			cp := u
			matched = &cp
			break
		}
	}
	p.cms.mu.RUnlock()

	if matched == nil || matched.PasswordHash == "" {
		// Mitigate timing enumeration when account does not exist
		_ = pbkdf2SHA256([]byte(password), []byte("0123456789abcdef"), pbkdf2Iterations, pbkdf2KeyBytes)
		return UserAccount{}, ErrUnauthenticated
	}
	if matched.Status == "suspended" || matched.Status == "disabled" {
		return UserAccount{}, ErrForbidden
	}
	if !VerifyAdminPassword(matched.PasswordHash, password) {
		_ = p.recordAudit(ctx, &Principal{ID: matched.ID, TenantID: matched.TenantID}, "auth.login.failed", "auth", matched.ID,
			fmt.Sprintf("Failed login attempt for %q", matched.Username), map[string]any{"ip": ipKey})
		return UserAccount{}, ErrUnauthenticated
	}

	p.cms.mu.Lock()
	if live, ok := p.cms.Users[matched.ID]; ok {
		live.LastLoginAt = &now
		if live.SessionEpoch <= 0 {
			live.SessionEpoch = 1
		}
		p.cms.Users[matched.ID] = live
		_ = p.cms.persistLocked()
		*matched = live
	}
	p.cms.mu.Unlock()
	p.MaybeRehashUserPasswordOnLogin(ctx, matched.TenantID, matched.ID, password)

	_ = p.recordAudit(ctx, &Principal{ID: matched.ID, Name: matched.DisplayName, TenantID: matched.TenantID}, "auth.login.succeeded", "auth", matched.ID,
		fmt.Sprintf("User %q signed in via wp-login", matched.Username), map[string]any{"ip": ipKey})
	return matched.PublicView(), nil
}

// RegisterPublicUserAccount registers a new account when Settings -> General -> Anyone can register (`users_can_register`) is enabled.
func (p *Panel) RegisterPublicUserAccount(ctx context.Context, tenantID, username, email, password, clientIP string) (UserAccount, error) {
	gen := p.GetGeneralSettings(tenantID)
	if !gen.UsersCanRegister {
		return UserAccount{}, fmt.Errorf("%w: user registration is currently disabled", ErrForbidden)
	}
	ipKey := firstNonEmpty(strings.TrimSpace(clientIP), "local")
	if !p.formLimiter.allow("wp-register:"+ipKey, 10, time.Now().UTC()) {
		return UserAccount{}, ErrOverloaded
	}

	verr := &ValidationError{}
	cleanUser := Slugify(username)
	if cleanUser == "" {
		verr.Add("username", "Please enter a username.")
	}
	cleanEmail := strings.ToLower(strings.TrimSpace(email))
	if cleanEmail == "" {
		verr.Add("email", "Please type your email address.")
	} else if _, err := mail.ParseAddress(cleanEmail); err != nil {
		verr.Add("email", "The email address is not valid.")
	}
	if strings.TrimSpace(password) == "" {
		verr.Add("password", "Please choose a password (at least 8 characters).")
	} else if len(password) < 8 {
		verr.Add("password", "Password must be at least 8 characters.")
	}
	if verr.HasAny() {
		return UserAccount{}, verr
	}

	role := gen.DefaultRole
	if role == "" || role == "administrator" {
		// Self-registration never escalates to administrator even if default_role was misconfigured.
		role = "subscriber"
	}

	sysCreator := &Principal{
		ID:           "self-registration",
		Name:         "Public Registration",
		Roles:        []string{"administrator"},
		TenantID:     tenantID,
		IsSuperAdmin: tenantID == "",
	}
	return p.CreateUser(ctx, sysCreator, UserInput{
		Username:    cleanUser,
		Email:       cleanEmail,
		DisplayName: cleanUser,
		Roles:       []string{role},
		Password:    password,
	})
}

func (p *Panel) computePasswordResetMAC(u UserAccount, expUnix int64) string {
	epoch := u.SessionEpoch
	if epoch <= 0 {
		epoch = 1
	}
	mac := hmac.New(sha256.New, p.csrf.secret)
	fmt.Fprintf(mac, "wp-pw-reset-v1|%s|%s|%d|%s|%d", u.ID, u.Username, expUnix, u.PasswordHash, epoch)
	return hex.EncodeToString(mac.Sum(nil))
}

// IssuePasswordResetToken mints a 1-hour stateless, single-use HMAC reset key bound to the user's current PasswordHash and SessionEpoch.
func (p *Panel) IssuePasswordResetToken(ctx context.Context, tenantID, loginOrEmail, clientIP string) (resetKey string, username string, found bool, err error) {
	ipKey := firstNonEmpty(strings.TrimSpace(clientIP), "local")
	now := time.Now().UTC()
	if !p.formLimiter.allow("wp-lostpw:"+ipKey, 15, now) {
		return "", "", false, ErrOverloaded
	}
	ident := strings.TrimSpace(loginOrEmail)
	if ident == "" {
		ve := &ValidationError{}
		ve.Add("user_login", "Enter a username or email address.")
		return "", "", false, ve
	}

	var matched *UserAccount
	p.cms.mu.RLock()
	for _, u := range p.cms.Users {
		if tenantID != "" && u.TenantID != "" && u.TenantID != tenantID {
			continue
		}
		if u.Status == "suspended" || u.Status == "disabled" {
			continue
		}
		if strings.EqualFold(u.Username, ident) || strings.EqualFold(u.Email, ident) || Slugify(ident) == u.Username {
			cp := u
			matched = &cp
			break
		}
	}
	p.cms.mu.RUnlock()

	if matched == nil {
		return "", "", false, nil
	}
	expUnix := now.Add(passwordResetTokenTTL).Unix()
	sig := p.computePasswordResetMAC(*matched, expUnix)
	key := fmt.Sprintf("%d.%s", expUnix, sig)

	_ = p.recordAudit(ctx, &Principal{ID: matched.ID, TenantID: matched.TenantID}, "auth.password_reset.requested", "auth", matched.ID,
		fmt.Sprintf("Issued password reset key for %q", matched.Username), map[string]any{"ip": ipKey, "expires_unix": expUnix})
	return key, matched.Username, true, nil
}

// VerifyPasswordResetToken checks whether (username, resetKey) is currently valid and unexpired without consuming it.
func (p *Panel) VerifyPasswordResetToken(tenantID, username, resetKey string) (UserAccount, bool) {
	cleanUser := Slugify(username)
	parts := strings.Split(strings.TrimSpace(resetKey), ".")
	if cleanUser == "" || len(parts) != 2 {
		return UserAccount{}, false
	}
	expUnix, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().UTC().Unix() > expUnix {
		return UserAccount{}, false
	}

	var matched *UserAccount
	p.cms.mu.RLock()
	for _, u := range p.cms.Users {
		if tenantID != "" && u.TenantID != "" && u.TenantID != tenantID {
			continue
		}
		if u.Username == cleanUser && u.Status != "suspended" && u.Status != "disabled" {
			cp := u
			matched = &cp
			break
		}
	}
	p.cms.mu.RUnlock()
	if matched == nil {
		return UserAccount{}, false
	}
	wantSig := p.computePasswordResetMAC(*matched, expUnix)
	if !hmac.Equal([]byte(parts[1]), []byte(wantSig)) {
		return UserAccount{}, false
	}
	return matched.PublicView(), true
}

// CompletePasswordReset verifies resetKey, updates the user's password, and increments SessionEpoch (invalidating both old sessions and the reset key itself).
func (p *Panel) CompletePasswordReset(ctx context.Context, tenantID, username, resetKey, newPassword string) (UserAccount, error) {
	if len(newPassword) < 8 {
		ve := &ValidationError{}
		ve.Add("password", "Password must be at least 8 characters.")
		return UserAccount{}, ve
	}
	verifiedUser, ok := p.VerifyPasswordResetToken(tenantID, username, resetKey)
	if !ok {
		return UserAccount{}, fmt.Errorf("%w: invalid or expired password reset link", ErrForbidden)
	}
	pwHash, err := HashAdminPassword(newPassword)
	if err != nil {
		ve := &ValidationError{}
		ve.Add("password", err.Error())
		return UserAccount{}, ve
	}

	p.cms.mu.Lock()
	live, exists := p.cms.Users[verifiedUser.ID]
	if !exists {
		p.cms.mu.Unlock()
		return UserAccount{}, ErrNotFound
	}
	// Re-verify under lock to prevent concurrent double-use race
	parts := strings.Split(strings.TrimSpace(resetKey), ".")
	expUnix, _ := strconv.ParseInt(parts[0], 10, 64)
	if !hmac.Equal([]byte(parts[1]), []byte(p.computePasswordResetMAC(live, expUnix))) {
		p.cms.mu.Unlock()
		return UserAccount{}, fmt.Errorf("%w: password reset key has already been used", ErrForbidden)
	}
	prev := live
	live.PasswordHash = pwHash
	if live.SessionEpoch <= 0 {
		live.SessionEpoch = 1
	}
	live.SessionEpoch++
	live.UpdatedAt = time.Now().UTC()
	p.cms.Users[live.ID] = live
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Users[live.ID] = prev
		p.cms.mu.Unlock()
		return UserAccount{}, err
	}
	p.cms.mu.Unlock()

	_ = p.recordAudit(ctx, &Principal{ID: live.ID, Name: live.DisplayName, TenantID: live.TenantID}, "auth.password_reset.completed", "auth", live.ID,
		fmt.Sprintf("Completed password reset for %q (epoch %d)", live.Username, live.SessionEpoch), nil)
	return live.PublicView(), nil
}

// ============================================================================
// 2. Media -> Add New Media Multi-File Uploader Engine (media-new.php)
// ============================================================================

// FormatMaxUploadSizeHuman formats maxUpBytes into a readable WordPress upload limit string (e.g. "10 MB").
func FormatMaxUploadSizeHuman(maxBytes int64) string {
	if maxBytes <= 0 {
		return "10 MB"
	}
	const mb = 1024 * 1024
	if maxBytes >= mb {
		if maxBytes%mb == 0 {
			return fmt.Sprintf("%d MB", maxBytes/mb)
		}
		return fmt.Sprintf("%.1f MB", float64(maxBytes)/float64(mb))
	}
	return fmt.Sprintf("%d KB", max(1, maxBytes/1024))
}

// HandleMultipartMultiFileUpload parses one or more uploaded files from `files` (or `file`) in a multipart form,
// running full MIME sniffing, upload hooks, V9 storage routing, and CRC32 audit logging for each file.
func (p *Panel) HandleMultipartMultiFileUpload(w http.ResponseWriter, r *http.Request, pr *Principal) ([]MediaItem, error) {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
		return nil, err
	}
	// Allow up to 8x single-file limit for multi-file batch submission while still enforcing per-file maxUpBytes
	r.Body = http.MaxBytesReader(w, r.Body, p.maxUpBytes*8+65536)
	if r.MultipartForm == nil {
		if err := r.ParseMultipartForm(8 * 1024 * 1024); err != nil {
			if strings.Contains(err.Error(), "request body too large") {
				return nil, ErrPayloadTooLarge
			}
			return nil, err
		}
	}
	var headers []*multipart.FileHeader
	if r.MultipartForm != nil {
		headers = append(headers, r.MultipartForm.File["files"]...)
		headers = append(headers, r.MultipartForm.File["file"]...)
	}
	if len(headers) == 0 {
		return nil, errors.New("admin: select at least one file to upload")
	}

	tid := effectiveTenantID(pr, true)
	actor := "system"
	if pr != nil && pr.ID != "" {
		actor = pr.ID
	}
	defaultAlt := strings.TrimSpace(r.FormValue("alt_text"))
	folderID := strings.TrimSpace(r.FormValue("folder_id"))

	uploaded := make([]MediaItem, 0, len(headers))
	for _, hdr := range headers {
		f, err := hdr.Open()
		if err != nil {
			return uploaded, err
		}
		buf := make([]byte, 0, min(hdr.Size, p.maxUpBytes)+1)
		tmp := make([]byte, 32*1024)
		tooLarge := false
		for {
			n, rErr := f.Read(tmp)
			if n > 0 {
				buf = append(buf, tmp[:n]...)
				if int64(len(buf)) > p.maxUpBytes {
					tooLarge = true
					break
				}
			}
			if rErr != nil {
				break
			}
		}
		_ = f.Close()
		if tooLarge {
			return uploaded, ErrPayloadTooLarge
		}
		if qErr := p.CheckSiteUploadQuota(ctx, tid, int64(len(buf))); qErr != nil {
			return uploaded, qErr
		}

		cleanBuf, exifMeta, scrubbed := p.MaybeScrubUploadedMediaBytes(tid, buf)
		item, err := p.media.Put(ctx, tid, hdr.Filename, defaultAlt, "", actor, cleanBuf)
		if err != nil {
			return uploaded, err
		}
		p.RecordMediaEXIFSummary(ctx, pr, item, exifMeta, scrubbed)
		p.mu.RLock()
		hooks := slices.Clone(p.mediaHooks)
		p.mu.RUnlock()
		for _, fn := range hooks {
			if hErr := fn(ctx, &item, cleanBuf); hErr != nil {
				_ = p.media.Delete(ctx, tid, item.ID)
				return uploaded, hErr
			}
		}
		if v9Err := p.v9AfterMediaUpload(ctx, &item, cleanBuf, v9UploadOptions{FolderID: folderID}); v9Err != nil {
			_ = p.media.Delete(ctx, tid, item.ID)
			p.v9PurgeMediaArtifacts(ctx, item.ID)
			return uploaded, v9Err
		}
		if aErr := p.recordAudit(ctx, pr, "media.uploaded", "media", item.ID,
			fmt.Sprintf("Uploaded %s (%s, %d bytes)", item.Filename, item.MIMEType, item.SizeBytes),
			map[string]any{"sha256": item.SHA256, "mime_type": item.MIMEType}); aErr != nil {
			_ = p.media.Delete(ctx, tid, item.ID)
			return uploaded, aErr
		}
		uploaded = append(uploaded, item)
	}
	return uploaded, nil
}

// ============================================================================
// 3. Public Date Archives, Adjacent Post Navigation & Feed Settings Helpers
// ============================================================================

// PostEffectivePublishTime returns PublishedAt (UTC) when present, falling back to UpdatedAt (UTC).
func PostEffectivePublishTime(it ContentItem) time.Time {
	if it.PublishedAt != nil && !it.PublishedAt.IsZero() {
		return it.PublishedAt.UTC()
	}
	return it.UpdatedAt.UTC()
}

// FilterPublishedPostsByYearMonth filters visible published posts by 4-digit year and optional month (1..12; 0 matches entire year).
func FilterPublishedPostsByYearMonth(posts []ContentItem, year, month int) []ContentItem {
	var out []ContentItem
	for _, it := range posts {
		ts := PostEffectivePublishTime(it)
		if ts.IsZero() {
			continue
		}
		if ts.Year() != year {
			continue
		}
		if month >= 1 && month <= 12 && int(ts.Month()) != month {
			continue
		}
		out = append(out, it)
	}
	return out
}

// AdjacentPublishedPosts resolves the chronologically older (previous) and newer (next) visible published posts around currentID.
func (p *Panel) AdjacentPublishedPosts(tenantID, currentID string, pr *Principal) (older *ContentItem, newer *ContentItem) {
	items := p.ListContent(tenantID, "post", string(StatusPublished), "")
	canPrivate := pr != nil && (p.PrincipalHasCapability(pr, "read_private_posts") || p.PrincipalHasCapability(pr, "edit_others_posts"))
	var chron []ContentItem
	for _, it := range items {
		if it.Visibility == "private" && !canPrivate && (pr == nil || pr.ID != it.AuthorID) {
			continue
		}
		chron = append(chron, it)
	}
	// Sort oldest -> newest chronologically (ignoring Sticky so Prev/Next follows true publication order!)
	sort.SliceStable(chron, func(i, j int) bool {
		ti, tj := PostEffectivePublishTime(chron[i]), PostEffectivePublishTime(chron[j])
		if ti.Equal(tj) {
			return chron[i].ID < chron[j].ID
		}
		return ti.Before(tj)
	})
	idx := -1
	for i := range chron {
		if chron[i].ID == currentID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, nil
	}
	if idx > 0 {
		cp := chron[idx-1]
		older = &cp
	}
	if idx+1 < len(chron) {
		cp := chron[idx+1]
		newer = &cp
	}
	return older, newer
}

func stripHTMLTagsToPlainText(src string) string {
	var b strings.Builder
	inTag := false
	for _, r := range src {
		switch {
		case r == '<':
			inTag = true
			b.WriteByte(' ')
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// ResolveFeedItemsAndMode slices published posts to Reading -> PostsPerRSS and returns rss_use_excerpt flag.
func (p *Panel) ResolveFeedItemsAndMode(tenantID string) (items []ContentItem, useExcerpt bool) {
	items = p.listPublicDeliverableContent(tenantID, "post", "")
	rd := p.GetReadingSettings(tenantID)
	limit := rd.PostsPerRSS
	if limit <= 0 {
		limit = 20
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return items, rd.RSSUseExcerpt
}

// FeedSummaryForItem returns a plain-text excerpt for RSS/Atom/JSON feeds when rss_use_excerpt is active.
func FeedSummaryForItem(it ContentItem) string {
	if ex := strings.TrimSpace(it.Excerpt); ex != "" {
		return ex
	}
	return truncateRunes(stripHTMLTagsToPlainText(it.RenderedHTML), 260)
}
