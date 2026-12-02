package admin

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V32 Suite 1: WordPress 6.8+ Password Hash Upgrade (`$wp$pbkdf2-sha512$`),
// Scoped/CIDR/Expiring Application Passwords & `WP_Session_Tokens` Management
// ============================================================================

const (
	wp68PBKDF2SHA512Prefix     = "$wp$pbkdf2-sha512$"
	defaultWP68PBKDF2Iters     = 65000
	defaultWP68PBKDF2KeyLength = 64
)

// PasswordSecurityPolicy configures WordPress 6.8+ `wp_hash_password` hashing & transparent rehash-on-login.
type PasswordSecurityPolicy struct {
	TenantID          string    `json:"tenant_id,omitempty"`
	Algorithm         string    `json:"algorithm"`            // wp_pbkdf2_sha512 (default) | pbkdf2_sha256
	Iterations        int       `json:"iterations"`           // default 100000 (clamped 10000..1000000)
	MinLength         int       `json:"min_length"`           // default 8 (clamped 8..128)
	AutoRehashOnLogin bool      `json:"auto_rehash_on_login"` // default true
	UpdatedAt         time.Time `json:"updated_at"`
}

func v32PasswordPolicySettingsKey(tenantID string) string {
	return "__wp_password_policy__:" + strings.TrimSpace(tenantID)
}

func normalizePasswordSecurityPolicy(in PasswordSecurityPolicy) PasswordSecurityPolicy {
	switch strings.ToLower(strings.TrimSpace(in.Algorithm)) {
	case "pbkdf2_sha256":
		in.Algorithm = "pbkdf2_sha256"
	default:
		in.Algorithm = "wp_pbkdf2_sha512"
	}
	if in.Iterations < 10000 {
		in.Iterations = defaultWP68PBKDF2Iters
	} else if in.Iterations > 1_000_000 {
		in.Iterations = 1_000_000
	}
	if in.MinLength < 8 {
		in.MinLength = 8
	} else if in.MinLength > 128 {
		in.MinLength = 128
	}
	return in
}

// GetPasswordSecurityPolicy returns the tenant's WordPress 6.8+ password hashing & rehash policy.
func (p *Panel) GetPasswordSecurityPolicy(tenantID string) PasswordSecurityPolicy {
	pol := PasswordSecurityPolicy{
		TenantID:          strings.TrimSpace(tenantID),
		Algorithm:         "wp_pbkdf2_sha512",
		Iterations:        defaultWP68PBKDF2Iters,
		MinLength:         8,
		AutoRehashOnLogin: true,
	}
	if p == nil || p.cms == nil {
		return pol
	}
	key := v32PasswordPolicySettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["policy_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &pol)
	}
	return normalizePasswordSecurityPolicy(pol)
}

// SavePasswordSecurityPolicy persists the tenant's WordPress 6.8+ password hashing & rehash policy.
func (p *Panel) SavePasswordSecurityPolicy(ctx context.Context, pr *Principal, in PasswordSecurityPolicy) (PasswordSecurityPolicy, error) {
	if err := p.checkCapability(ctx, pr, "settings.save", "settings", "manage_options"); err != nil {
		return PasswordSecurityPolicy{}, err
	}
	tid := effectiveTenantID(pr, true)
	clean := normalizePasswordSecurityPolicy(in)
	clean.TenantID = tid
	clean.UpdatedAt = time.Now().UTC()
	if p.cms != nil {
		raw, err := json.Marshal(clean)
		if err != nil {
			return PasswordSecurityPolicy{}, err
		}
		key := v32PasswordPolicySettingsKey(tid)
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		p.cms.Settings[key] = Record{"policy_json": string(raw)}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return PasswordSecurityPolicy{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "security.password_policy.saved", "settings", tid,
		fmt.Sprintf("Saved password hash policy (alg=%s, iters=%d, rehash=%v)", clean.Algorithm, clean.Iterations, clean.AutoRehashOnLogin), nil)
	return clean, nil
}

// HashWP68Password derives a salted PBKDF2-HMAC-SHA512 digest formatted as `$wp$pbkdf2-sha512$<iters>$<salt>$<dk>`
// using only Go's standard library (`crypto/hmac` + `crypto/sha512`).
func HashWP68Password(password string, iterations int) (string, error) {
	if len(password) < 8 {
		return "", errors.New("admin: password must be at least 8 characters")
	}
	if iterations < 10000 {
		iterations = defaultWP68PBKDF2Iters
	} else if iterations > 2_000_000 {
		iterations = 2_000_000
	}
	salt := make([]byte, pbkdf2SaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk := pbkdf2SHA512([]byte(password), salt, iterations, defaultWP68PBKDF2KeyLength)
	return fmt.Sprintf("%s%d$%s$%s",
		wp68PBKDF2SHA512Prefix,
		iterations,
		hex.EncodeToString(salt),
		hex.EncodeToString(dk),
	), nil
}

func verifyWP68PBKDF2SHA512Hash(encodedHash, password string) bool {
	trimmed := strings.TrimSpace(encodedHash)
	if !strings.HasPrefix(trimmed, wp68PBKDF2SHA512Prefix) {
		return false
	}
	rest := strings.TrimPrefix(trimmed, wp68PBKDF2SHA512Prefix)
	parts := strings.Split(rest, "$")
	if len(parts) != 3 {
		return false
	}
	iters, err := strconv.Atoi(parts[0])
	if err != nil || iters < 1000 || iters > 2_000_000 {
		return false
	}
	salt, err := hex.DecodeString(parts[1])
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := hex.DecodeString(parts[2])
	if err != nil || len(want) == 0 {
		return false
	}
	got := pbkdf2SHA512([]byte(password), salt, iters, len(want))
	return hmac.Equal(got, want)
}

func pbkdf2SHA512(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha512.New, password)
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

// PasswordHashNeedsRehash reports whether `encodedHash` should be upgraded (`wp_password_needs_rehash`)
// under `policy` on the next successful authentication.
func PasswordHashNeedsRehash(encodedHash string, policy PasswordSecurityPolicy) bool {
	pol := normalizePasswordSecurityPolicy(policy)
	trimmed := strings.TrimSpace(encodedHash)
	if trimmed == "" {
		return false
	}
	if pol.Algorithm == "wp_pbkdf2_sha512" {
		if !strings.HasPrefix(trimmed, wp68PBKDF2SHA512Prefix) {
			return true
		}
		parts := strings.Split(strings.TrimPrefix(trimmed, wp68PBKDF2SHA512Prefix), "$")
		if len(parts) != 3 {
			return true
		}
		iters, err := strconv.Atoi(parts[0])
		return err != nil || iters < pol.Iterations
	}
	// Policy explicitly selected pbkdf2_sha256
	parts := strings.Split(trimmed, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2_sha256" {
		return true
	}
	iters, err := strconv.Atoi(parts[1])
	return err != nil || iters < pol.Iterations
}

func hashPasswordWithPolicy(pol PasswordSecurityPolicy, password string) (string, error) {
	pol = normalizePasswordSecurityPolicy(pol)
	if len(password) < pol.MinLength {
		return "", fmt.Errorf("admin: password must be at least %d characters", pol.MinLength)
	}
	if pol.Algorithm == "pbkdf2_sha256" {
		salt := make([]byte, pbkdf2SaltBytes)
		if _, err := rand.Read(salt); err != nil {
			return "", err
		}
		dk := pbkdf2SHA256([]byte(password), salt, pol.Iterations, pbkdf2KeyBytes)
		return fmt.Sprintf("pbkdf2_sha256$%d$%s$%s", pol.Iterations, hex.EncodeToString(salt), hex.EncodeToString(dk)), nil
	}
	return HashWP68Password(password, pol.Iterations)
}

// HashPasswordForTenant hashes `password` according to the tenant's active `PasswordSecurityPolicy`.
func (p *Panel) HashPasswordForTenant(tenantID, password string) (string, error) {
	return hashPasswordWithPolicy(p.GetPasswordSecurityPolicy(tenantID), password)
}

// MaybeRehashUserPasswordOnLogin transparently upgrades a user's stored password hash (`wp_set_password` on login)
// when `AutoRehashOnLogin` is enabled and `PasswordHashNeedsRehash` reports an older digest or lower iteration count.
func (p *Panel) MaybeRehashUserPasswordOnLogin(ctx context.Context, tenantID, userID, plaintextPassword string) bool {
	if p == nil || p.cms == nil || strings.TrimSpace(userID) == "" || len(plaintextPassword) < 8 {
		return false
	}
	pol := p.GetPasswordSecurityPolicy(tenantID)
	if !pol.AutoRehashOnLogin {
		return false
	}
	p.cms.mu.RLock()
	u, ok := p.cms.Users[userID]
	p.cms.mu.RUnlock()
	if !ok || !PasswordHashNeedsRehash(u.PasswordHash, pol) {
		return false
	}
	upgradedHash, err := p.HashPasswordForTenant(u.TenantID, plaintextPassword)
	if err != nil {
		return false
	}
	p.cms.mu.Lock()
	live, stillOK := p.cms.Users[userID]
	if !stillOK {
		p.cms.mu.Unlock()
		return false
	}
	live.PasswordHash = upgradedHash
	live.UpdatedAt = time.Now().UTC()
	p.cms.Users[userID] = live
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()

	_ = p.recordAudit(ctx, &Principal{ID: userID, TenantID: live.TenantID}, "user.password_rehashed", "users", userID,
		fmt.Sprintf("Transparently upgraded password hash to %s (%d iterations)", pol.Algorithm, pol.Iterations), nil)
	return true
}

// ApplicationPasswordMintOptions configures optional WordPress 5.6+/6.8+ Application Password policies.
type ApplicationPasswordMintOptions struct {
	Name         string     `json:"name"`
	AppID        string     `json:"app_id,omitempty"`
	Scopes       []string   `json:"scopes,omitempty"`        // e.g. ["read"], ["read", "posts"], ["*"]
	AllowedCIDRs []string   `json:"allowed_cidrs,omitempty"` // e.g. ["10.0.0.0/8", "127.0.0.1/32"]
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
}

func normalizeAppPasswordOptions(in ApplicationPasswordMintOptions) (ApplicationPasswordMintOptions, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return in, errors.New("admin: application password name is required")
	}
	if len(in.Name) > 100 {
		in.Name = truncateRunes(in.Name, 100)
	}
	in.AppID = strings.TrimSpace(in.AppID)
	if len(in.AppID) > 128 {
		in.AppID = truncateRunes(in.AppID, 128)
	}
	var cleanScopes []string
	for _, s := range in.Scopes {
		tok := strings.ToLower(strings.TrimSpace(s))
		if tok != "" && !slices.Contains(cleanScopes, tok) {
			cleanScopes = append(cleanScopes, tok)
		}
	}
	in.Scopes = cleanScopes

	var cleanCIDRs []string
	for _, raw := range in.AllowedCIDRs {
		c := strings.TrimSpace(raw)
		if c == "" {
			continue
		}
		if !strings.Contains(c, "/") {
			ip := net.ParseIP(c)
			if ip == nil {
				return in, fmt.Errorf("admin: invalid IP or CIDR %q in allowed_cidrs", c)
			}
			if ip.To4() != nil {
				c = ip.String() + "/32"
			} else {
				c = ip.String() + "/128"
			}
		} else if _, _, err := net.ParseCIDR(c); err != nil {
			return in, fmt.Errorf("admin: invalid CIDR %q in allowed_cidrs: %w", c, err)
		}
		if !slices.Contains(cleanCIDRs, c) {
			cleanCIDRs = append(cleanCIDRs, c)
		}
	}
	in.AllowedCIDRs = cleanCIDRs
	return in, nil
}

// MintScopedApplicationPasswordForUser creates a scoped/IP-restricted/expiring Application Password for `targetUserID` (or `"me"`).
func (p *Panel) MintScopedApplicationPasswordForUser(
	ctx context.Context,
	actor *Principal,
	targetUserID string,
	opts ApplicationPasswordMintOptions,
) (string, ApplicationPasswordRecord, error) {
	cleanOpts, err := normalizeAppPasswordOptions(opts)
	if err != nil {
		return "", ApplicationPasswordRecord{}, err
	}
	var targetAcct UserAccount
	var storageKey string
	if targetUserID == "" || targetUserID == "me" || (actor != nil && targetUserID == actor.ID) {
		if actor == nil || strings.TrimSpace(actor.ID) == "" {
			return "", ApplicationPasswordRecord{}, ErrUnauthenticated
		}
		targetAcct = p.EnsurePrincipalUserAccount(actor)
		storageKey = userPrefStorageKey(effectiveTenantID(actor, true), actor.ID)
	} else {
		u, sk, rErr := p.resolveAppPasswordTargetAccount(ctx, actor, targetUserID)
		if rErr != nil {
			return "", ApplicationPasswordRecord{}, rErr
		}
		targetAcct = u
		storageKey = sk
	}

	formatted, compact, err := generateWPApplicationPassword()
	if err != nil {
		return "", ApplicationPasswordRecord{}, err
	}
	hash, err := p.HashPasswordForTenant(targetAcct.TenantID, compact)
	if err != nil {
		return "", ApplicationPasswordRecord{}, err
	}
	now := time.Now().UTC()
	rec := ApplicationPasswordRecord{
		UUID:         newRandomID("appw"),
		AppID:        cleanOpts.AppID,
		UserID:       targetAcct.ID,
		TenantID:     targetAcct.TenantID,
		Name:         cleanOpts.Name,
		Scopes:       cleanOpts.Scopes,
		AllowedCIDRs: cleanOpts.AllowedCIDRs,
		ExpiresAt:    cleanOpts.ExpiresAt,
		PasswordHash: hash,
		CreatedAt:    now,
	}

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV14MapsLocked()
		if _, exists := p.cms.Users[targetAcct.ID]; !exists && targetAcct.ID != "" {
			targetAcct.CreatedAt = now
			targetAcct.UpdatedAt = now
			p.cms.Users[targetAcct.ID] = targetAcct
		}
		p.cms.AppPasswords[storageKey] = append(p.cms.AppPasswords[storageKey], rec)
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return "", ApplicationPasswordRecord{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, actor, "users.app_password_created", "users", targetAcct.ID,
		fmt.Sprintf("Created application password %q (scopes=%v)", rec.Name, rec.Scopes), nil)
	return formatted, rec.PublicView(), nil
}

// GetApplicationPasswordForUser fetches metadata for one Application Password by UUID.
func (p *Panel) GetApplicationPasswordForUser(ctx context.Context, actor *Principal, targetUserID, uuid string) (ApplicationPasswordRecord, error) {
	list, err := p.ListApplicationPasswordsForUser(ctx, actor, targetUserID)
	if err != nil {
		return ApplicationPasswordRecord{}, err
	}
	for _, r := range list {
		if r.UUID == strings.TrimSpace(uuid) {
			return r.PublicView(), nil
		}
	}
	return ApplicationPasswordRecord{}, ErrNotFound
}

// UpdateApplicationPasswordForUser updates mutable metadata (`Name`, `AppID`, `Scopes`, `AllowedCIDRs`, `ExpiresAt`) on an Application Password.
func (p *Panel) UpdateApplicationPasswordForUser(
	ctx context.Context,
	actor *Principal,
	targetUserID, uuid string,
	opts ApplicationPasswordMintOptions,
) (ApplicationPasswordRecord, error) {
	var storageKey string
	var uid string
	if targetUserID == "" || targetUserID == "me" || (actor != nil && targetUserID == actor.ID) {
		if actor == nil || strings.TrimSpace(actor.ID) == "" {
			return ApplicationPasswordRecord{}, ErrUnauthenticated
		}
		uid = actor.ID
		storageKey = userPrefStorageKey(effectiveTenantID(actor, true), actor.ID)
	} else {
		u, sk, err := p.resolveAppPasswordTargetAccount(ctx, actor, targetUserID)
		if err != nil {
			return ApplicationPasswordRecord{}, err
		}
		uid = u.ID
		storageKey = sk
	}
	if p.cms == nil {
		return ApplicationPasswordRecord{}, ErrNotFound
	}

	p.cms.mu.Lock()
	p.cms.ensureV14MapsLocked()
	cur := p.cms.AppPasswords[storageKey]
	idx := slices.IndexFunc(cur, func(r ApplicationPasswordRecord) bool { return r.UUID == strings.TrimSpace(uuid) })
	if idx < 0 {
		p.cms.mu.Unlock()
		return ApplicationPasswordRecord{}, ErrNotFound
	}
	existing := cur[idx]
	if strings.TrimSpace(opts.Name) == "" {
		opts.Name = existing.Name
	}
	clean, err := normalizeAppPasswordOptions(opts)
	if err != nil {
		p.cms.mu.Unlock()
		return ApplicationPasswordRecord{}, err
	}
	existing.Name = clean.Name
	if clean.AppID != "" {
		existing.AppID = clean.AppID
	}
	if opts.Scopes != nil {
		existing.Scopes = clean.Scopes
	}
	if opts.AllowedCIDRs != nil {
		existing.AllowedCIDRs = clean.AllowedCIDRs
	}
	if opts.ExpiresAt != nil {
		existing.ExpiresAt = clean.ExpiresAt
	}
	cur[idx] = existing
	p.cms.AppPasswords[storageKey] = cur
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return ApplicationPasswordRecord{}, err
	}
	p.cms.mu.Unlock()
	_ = p.recordAudit(ctx, actor, "users.app_password_updated", "users", uid, "Updated application password "+uuid, nil)
	return existing.PublicView(), nil
}

func matchClientIPAgainstCIDRs(clientIP string, cidrs []string) bool {
	if len(cidrs) == 0 {
		return true
	}
	ip := net.ParseIP(strings.TrimSpace(clientIP))
	if ip == nil {
		return false
	}
	for _, c := range cidrs {
		if _, network, err := net.ParseCIDR(c); err == nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

// CheckAppPasswordRESTScope verifies whether a Principal authenticated via a scoped Application Password
// is permitted to invoke `method` on `restResource` (e.g. `"posts"`, `"media"`, `"plugins"`, `"menus"`, `"widgets"`).
func CheckAppPasswordRESTScope(pr *Principal, method, restResource string) (allowed bool, message string) {
	if pr == nil || len(pr.Attributes) == 0 {
		return true, ""
	}
	rawScopes := strings.TrimSpace(pr.Attributes["app_password_scopes"])
	if rawScopes == "" || rawScopes == "*" {
		return true, ""
	}
	scopes := strings.Split(rawScopes, ",")
	if slices.Contains(scopes, "*") {
		return true, ""
	}
	isRead := method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
	res := strings.ToLower(strings.TrimSpace(restResource))
	if slices.Contains(scopes, res) {
		return true, ""
	}
	if isRead && (slices.Contains(scopes, "read") || slices.Contains(scopes, res+":read")) {
		return true, ""
	}
	if !isRead && (slices.Contains(scopes, "write") || slices.Contains(scopes, res+":write")) {
		return true, ""
	}
	return false, fmt.Sprintf("Application password scope [%s] does not grant %s access to %q.", rawScopes, method, res)
}

// UserSessionTokenRecord models a single WordPress `WP_Session_Tokens` active browser/CLI session.
type UserSessionTokenRecord struct {
	TokenID    string    `json:"token_id"`
	UserID     string    `json:"user_id"`
	TenantID   string    `json:"tenant_id,omitempty"`
	SessionEp  int       `json:"session_epoch"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Revoked    bool      `json:"revoked,omitempty"`
}

func v32UserSessionsSettingsKey(tenantID, userID string) string {
	return "__wp_session_tokens__:" + strings.TrimSpace(tenantID) + ":" + strings.TrimSpace(userID)
}

func (p *Panel) loadUserSessionTokens(tenantID, userID string) []UserSessionTokenRecord {
	if p == nil || p.cms == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	key := v32UserSessionsSettingsKey(tenantID, userID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["sessions_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var list []UserSessionTokenRecord
	_ = json.Unmarshal([]byte(raw), &list)
	return list
}

func (p *Panel) saveUserSessionTokens(tenantID, userID string, list []UserSessionTokenRecord) error {
	if p == nil || p.cms == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	// Cap stored per-user session ledger to 32 most recent entries
	if len(list) > 32 {
		sort.Slice(list, func(i, j int) bool { return list[i].LastSeenAt.After(list[j].LastSeenAt) })
		list = list[:32]
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	key := v32UserSessionsSettingsKey(tenantID, userID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"sessions_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// RegisterIssuedUserSession records an issued `WP_Session_Tokens` cookie entry for per-device inspection & revocation.
func (p *Panel) RegisterIssuedUserSession(acct UserAccount, tokenID string, r *http.Request, expiresAt time.Time) {
	if p == nil || p.cms == nil || acct.ID == "" || tokenID == "" {
		return
	}
	now := time.Now().UTC()
	ip := ""
	ua := ""
	if r != nil {
		ip = r.RemoteAddr
		if host, _, err := net.SplitHostPort(ip); err == nil && host != "" {
			ip = host
		}
		ua = truncateRunes(strings.TrimSpace(r.Header.Get("User-Agent")), 160)
	}
	cur := p.loadUserSessionTokens(acct.TenantID, acct.ID)
	kept := make([]UserSessionTokenRecord, 0, len(cur)+1)
	for _, s := range cur {
		if now.Before(s.ExpiresAt) || s.Revoked {
			kept = append(kept, s)
		}
	}
	ep := acct.SessionEpoch
	if ep <= 0 {
		ep = 1
	}
	kept = append(kept, UserSessionTokenRecord{
		TokenID:    tokenID,
		UserID:     acct.ID,
		TenantID:   acct.TenantID,
		SessionEp:  ep,
		IP:         ip,
		UserAgent:  ua,
		CreatedAt:  now,
		LastSeenAt: now,
		ExpiresAt:  expiresAt.UTC(),
	})
	_ = p.saveUserSessionTokens(acct.TenantID, acct.ID, kept)
}

// IsUserSessionTokenRevoked reports whether `tokenID` has been individually revoked in `WP_Session_Tokens`.
func (p *Panel) IsUserSessionTokenRevoked(tenantID, userID, tokenID string) bool {
	if strings.TrimSpace(tokenID) == "" {
		return false
	}
	for _, s := range p.loadUserSessionTokens(tenantID, userID) {
		if s.TokenID == tokenID && s.Revoked {
			return true
		}
	}
	return false
}

// ListUserActiveSessions returns non-expired, non-revoked `WP_Session_Tokens` entries for `targetUserID` (or `"me"`).
func (p *Panel) ListUserActiveSessions(ctx context.Context, actor *Principal, targetUserID string) ([]UserSessionTokenRecord, error) {
	if actor == nil || strings.TrimSpace(actor.ID) == "" {
		return nil, ErrUnauthenticated
	}
	uid := strings.TrimSpace(targetUserID)
	if uid == "" || uid == "me" {
		uid = actor.ID
	}
	if uid != actor.ID {
		if err := p.checkCapability(ctx, actor, "users.edit", "users", "edit_users"); err != nil {
			return nil, err
		}
	}
	p.cms.mu.RLock()
	u, exists := p.cms.Users[uid]
	p.cms.mu.RUnlock()
	if !exists && uid == actor.ID {
		u = p.EnsurePrincipalUserAccount(actor)
	} else if !exists {
		return nil, ErrNotFound
	}
	curEpoch := u.SessionEpoch
	if curEpoch <= 0 {
		curEpoch = 1
	}
	now := time.Now().UTC()
	var active []UserSessionTokenRecord
	for _, s := range p.loadUserSessionTokens(u.TenantID, u.ID) {
		if !s.Revoked && now.Before(s.ExpiresAt) && s.SessionEp == curEpoch {
			active = append(active, s)
		}
	}
	sort.Slice(active, func(i, j int) bool { return active[i].LastSeenAt.After(active[j].LastSeenAt) })
	return active, nil
}

// RevokeUserSessionToken revokes a single `WP_Session_Tokens` session by `tokenID` without logging out other devices.
func (p *Panel) RevokeUserSessionToken(ctx context.Context, actor *Principal, targetUserID, tokenID string) error {
	if actor == nil || strings.TrimSpace(actor.ID) == "" {
		return ErrUnauthenticated
	}
	uid := strings.TrimSpace(targetUserID)
	if uid == "" || uid == "me" {
		uid = actor.ID
	}
	if uid != actor.ID {
		if err := p.checkCapability(ctx, actor, "users.edit", "users", "edit_users"); err != nil {
			return err
		}
	}
	p.cms.mu.RLock()
	u, exists := p.cms.Users[uid]
	p.cms.mu.RUnlock()
	if !exists && uid == actor.ID {
		u = p.EnsurePrincipalUserAccount(actor)
	} else if !exists {
		return ErrNotFound
	}
	list := p.loadUserSessionTokens(u.TenantID, u.ID)
	found := false
	for i := range list {
		if list[i].TokenID == strings.TrimSpace(tokenID) {
			list[i].Revoked = true
			found = true
		}
	}
	if !found {
		return ErrNotFound
	}
	if err := p.saveUserSessionTokens(u.TenantID, u.ID, list); err != nil {
		return err
	}
	return p.recordAudit(ctx, actor, "users.session_token_revoked", "users", u.ID, "Revoked session token "+tokenID, nil)
}

// ============================================================================
// V32 Suite 2: WordPress Full-Site Redirects, Loop-Free Chain Validator,
// Canonical 404 Monitor & CPT/Page `_wp_old_slug` Auto-Redirect Engine
// ============================================================================

// ErrRedirectLoop is returned when saving a redirect rule would create a self-redirect or circular chain (`A -> B -> A`).
var ErrRedirectLoop = errors.New("admin: redirect rule creates a circular redirect loop")

// RedirectRule models a managed HTTP redirect (`301`, `302`, `307`, `308`) or `410 Gone` tombstone.
type RedirectRule struct {
	ID            string     `json:"id"`
	TenantID      string     `json:"tenant_id,omitempty"`
	SourcePath    string     `json:"source_path"`           // Normalized path starting with "/", e.g. "/legacy-blog"
	MatchType     string     `json:"match_type"`            // exact (default) | prefix
	TargetURL     string     `json:"target_url,omitempty"`  // Relative "/..." or "https://..." (empty allowed for 410)
	StatusCode    int        `json:"status_code"`           // 301 (default), 302, 307, 308, 410
	PreserveQuery bool       `json:"preserve_query"`        // Append incoming query string to target
	Enabled       bool       `json:"enabled"`               // Active flag
	Notes         string     `json:"notes,omitempty"`       // Optional operator note
	Hits          int64      `json:"hits"`                  // Cumulative hit counter
	LastHitAt     *time.Time `json:"last_hit_at,omitempty"` // Timestamp of most recent redirect hit
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// NotFoundHitRecord tracks a missed public URL in the bounded 404 Monitor (`max 200` entries per tenant).
type NotFoundHitRecord struct {
	Path          string    `json:"path"`
	TenantID      string    `json:"tenant_id,omitempty"`
	Hits          int64     `json:"hits"`
	LastReferer   string    `json:"last_referer,omitempty"`
	LastUserAgent string    `json:"last_user_agent,omitempty"`
	FirstSeenAt   time.Time `json:"first_seen_at"`
	LastSeenAt    time.Time `json:"last_seen_at"`
}

func v32RedirectsSettingsKey(tenantID string) string {
	return "__wp_redirects__:" + strings.TrimSpace(tenantID)
}

func v32NotFoundLogSettingsKey(tenantID string) string {
	return "__wp_404_monitor__:" + strings.TrimSpace(tenantID)
}

func normalizeRedirectPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err == nil && u.Path != "" && u.Scheme == "" && u.Host == "" {
		s = u.Path
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	if len(s) > 1 {
		s = strings.TrimRight(s, "/")
	}
	return s
}

func isValidRedirectTargetURL(target string, statusCode int) bool {
	if statusCode == http.StatusGone {
		return true
	}
	t := strings.TrimSpace(target)
	if t == "" || strings.ContainsAny(t, "\r\n\x00") || strings.HasPrefix(t, "//") || strings.HasPrefix(t, `/\`) {
		return false
	}
	if strings.HasPrefix(t, "/") {
		return true
	}
	u, err := url.Parse(t)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func (p *Panel) loadRedirectRulesMap(tenantID string) map[string]RedirectRule {
	out := make(map[string]RedirectRule)
	if p == nil || p.cms == nil {
		return out
	}
	key := v32RedirectsSettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["rules_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (p *Panel) saveRedirectRulesMap(tenantID string, m map[string]RedirectRule) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	key := v32RedirectsSettingsKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"rules_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// ListRedirectRules returns all configured redirect rules for `tenantID`, sorted by SourcePath.
func (p *Panel) ListRedirectRules(tenantID string) []RedirectRule {
	m := p.loadRedirectRulesMap(tenantID)
	out := make([]RedirectRule, 0, len(m))
	for _, r := range m {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SourcePath < out[j].SourcePath })
	return out
}

// GetRedirectRule fetches a single `RedirectRule` by ID.
func (p *Panel) GetRedirectRule(tenantID, id string) (RedirectRule, bool) {
	m := p.loadRedirectRulesMap(tenantID)
	r, ok := m[strings.TrimSpace(id)]
	return r, ok
}

func matchSingleRedirectStep(rules []RedirectRule, reqPath string) (RedirectRule, string, bool) {
	normReq := normalizeRedirectPath(reqPath)
	// Exact matches take precedence over prefix matches
	for _, r := range rules {
		if !r.Enabled || r.MatchType == "prefix" {
			continue
		}
		if r.SourcePath == normReq {
			return r, r.TargetURL, true
		}
	}
	// Longest prefix match
	var best *RedirectRule
	var suffix string
	for i := range rules {
		r := rules[i]
		if !r.Enabled || r.MatchType != "prefix" {
			continue
		}
		if normReq == r.SourcePath || strings.HasPrefix(normReq, r.SourcePath+"/") {
			if best == nil || len(r.SourcePath) > len(best.SourcePath) {
				cp := r
				best = &cp
				suffix = strings.TrimPrefix(normReq, r.SourcePath)
			}
		}
	}
	if best != nil {
		if best.StatusCode == http.StatusGone {
			return *best, "", true
		}
		tgt := strings.TrimRight(best.TargetURL, "/") + suffix
		if tgt == "" {
			tgt = "/"
		}
		return *best, tgt, true
	}
	return RedirectRule{}, "", false
}

func validateNoRedirectCycle(rules []RedirectRule) error {
	for _, start := range rules {
		if !start.Enabled || start.StatusCode == http.StatusGone {
			continue
		}
		visited := map[string]bool{start.SourcePath: true}
		curTarget := strings.TrimSpace(start.TargetURL)
		for hop := 0; hop < 16; hop++ {
			if !strings.HasPrefix(curTarget, "/") {
				break // External URL terminates local chain
			}
			normTgt := normalizeRedirectPath(curTarget)
			if visited[normTgt] {
				return fmt.Errorf("%w: %s -> %s", ErrRedirectLoop, start.SourcePath, normTgt)
			}
			visited[normTgt] = true
			nextRule, nextTarget, ok := matchSingleRedirectStep(rules, normTgt)
			if !ok || nextRule.StatusCode == http.StatusGone {
				break
			}
			curTarget = nextTarget
		}
	}
	return nil
}

// SaveRedirectRule validates and persists a `RedirectRule`, rejecting self-redirects and multi-hop loops (`ErrRedirectLoop`).
func (p *Panel) SaveRedirectRule(ctx context.Context, pr *Principal, in RedirectRule) (RedirectRule, error) {
	if err := p.checkCapability(ctx, pr, "redirects.save", "tools", "manage_options"); err != nil {
		return RedirectRule{}, err
	}
	tid := effectiveTenantID(pr, true)
	src := normalizeRedirectPath(in.SourcePath)
	if src == "" || src == "/" {
		return RedirectRule{}, errors.New("admin: source_path must be a non-root relative path starting with '/'")
	}
	adminPfx := "/admin"
	if p != nil && strings.TrimSpace(p.prefix) != "" {
		adminPfx = "/" + strings.Trim(p.prefix, "/")
	}
	if src == adminPfx || strings.HasPrefix(src, adminPfx+"/") || strings.HasPrefix(src, "/wp-json") {
		return RedirectRule{}, errors.New("admin: cannot redirect protected admin or REST API endpoints")
	}

	switch in.StatusCode {
	case 0:
		in.StatusCode = http.StatusMovedPermanently
	case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect, http.StatusGone:
	default:
		return RedirectRule{}, fmt.Errorf("admin: unsupported redirect status_code %d (use 301, 302, 307, 308, or 410)", in.StatusCode)
	}
	if strings.ToLower(strings.TrimSpace(in.MatchType)) == "prefix" {
		in.MatchType = "prefix"
	} else {
		in.MatchType = "exact"
	}

	tgt := strings.TrimSpace(in.TargetURL)
	if in.StatusCode == http.StatusGone {
		tgt = ""
	} else if !isValidRedirectTargetURL(tgt, in.StatusCode) {
		return RedirectRule{}, errors.New("admin: target_url must be a safe relative path ('/...') or http(s) URL")
	}
	if strings.HasPrefix(tgt, "/") && normalizeRedirectPath(tgt) == src {
		return RedirectRule{}, fmt.Errorf("%w: %s -> %s", ErrRedirectLoop, src, tgt)
	}

	now := time.Now().UTC()
	m := p.loadRedirectRulesMap(tid)
	id := strings.TrimSpace(in.ID)
	if id == "" {
		// Reuse existing rule with identical SourcePath + MatchType if present
		for _, ex := range m {
			if ex.SourcePath == src && ex.MatchType == in.MatchType {
				id = ex.ID
				in.CreatedAt = ex.CreatedAt
				in.Hits = ex.Hits
				in.LastHitAt = ex.LastHitAt
				break
			}
		}
		if id == "" {
			id = newRandomID("redir")
			in.CreatedAt = now
		}
	} else if ex, ok := m[id]; ok {
		in.CreatedAt = ex.CreatedAt
		in.Hits = ex.Hits
		in.LastHitAt = ex.LastHitAt
	} else {
		in.CreatedAt = now
	}

	rule := RedirectRule{
		ID:            id,
		TenantID:      tid,
		SourcePath:    src,
		MatchType:     in.MatchType,
		TargetURL:     tgt,
		StatusCode:    in.StatusCode,
		PreserveQuery: in.PreserveQuery,
		Enabled:       in.Enabled,
		Notes:         truncateRunes(strings.TrimSpace(in.Notes), 240),
		Hits:          in.Hits,
		LastHitAt:     in.LastHitAt,
		CreatedAt:     in.CreatedAt,
		UpdatedAt:     now,
	}

	// Simulate rule set and verify zero cycles
	candidateList := make([]RedirectRule, 0, len(m)+1)
	for k, v := range m {
		if k != rule.ID {
			candidateList = append(candidateList, v)
		}
	}
	candidateList = append(candidateList, rule)
	if err := validateNoRedirectCycle(candidateList); err != nil {
		return RedirectRule{}, err
	}

	m[rule.ID] = rule
	if err := p.saveRedirectRulesMap(tid, m); err != nil {
		return RedirectRule{}, err
	}
	_ = p.recordAudit(ctx, pr, "redirects.saved", "tools", rule.ID,
		fmt.Sprintf("Saved %d redirect %s -> %s", rule.StatusCode, rule.SourcePath, firstNonEmpty(rule.TargetURL, "(410 Gone)")), nil)
	return rule, nil
}

// DeleteRedirectRule deletes a configured `RedirectRule` by ID.
func (p *Panel) DeleteRedirectRule(ctx context.Context, pr *Principal, id string) error {
	if err := p.checkCapability(ctx, pr, "redirects.delete", "tools", "manage_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	m := p.loadRedirectRulesMap(tid)
	cleanID := strings.TrimSpace(id)
	ex, ok := m[cleanID]
	if !ok {
		return ErrNotFound
	}
	delete(m, cleanID)
	if err := p.saveRedirectRulesMap(tid, m); err != nil {
		return err
	}
	return p.recordAudit(ctx, pr, "redirects.deleted", "tools", cleanID, "Deleted redirect "+ex.SourcePath, nil)
}

// MatchPublicRedirect evaluates active `RedirectRule`s for `relPath`, collapsing multi-hop chains into 1 hop and recording hits.
func (p *Panel) MatchPublicRedirect(tenantID, basePath, relPath, rawQuery string) (statusCode int, location string, matched bool) {
	m := p.loadRedirectRulesMap(tenantID)
	if len(m) == 0 {
		return 0, "", false
	}
	rules := make([]RedirectRule, 0, len(m))
	for _, r := range m {
		rules = append(rules, r)
	}
	firstRule, curTarget, ok := matchSingleRedirectStep(rules, relPath)
	if !ok {
		return 0, "", false
	}

	now := time.Now().UTC()
	firstCopy := m[firstRule.ID]
	firstCopy.Hits++
	firstCopy.LastHitAt = &now
	m[firstRule.ID] = firstCopy
	_ = p.saveRedirectRulesMap(tenantID, m)

	if firstRule.StatusCode == http.StatusGone {
		return http.StatusGone, "", true
	}

	// Collapse internal redirect chains in a single HTTP response (up to 8 hops)
	finalStatus := firstRule.StatusCode
	visited := map[string]bool{normalizeRedirectPath(relPath): true}
	for hop := 0; hop < 8 && strings.HasPrefix(curTarget, "/"); hop++ {
		normTgt := normalizeRedirectPath(curTarget)
		if visited[normTgt] {
			break
		}
		visited[normTgt] = true
		nextRule, nextTarget, hasNext := matchSingleRedirectStep(rules, normTgt)
		if !hasNext || nextRule.StatusCode == http.StatusGone {
			break
		}
		curTarget = nextTarget
	}

	prefix := strings.TrimRight(basePath, "/")
	finalLoc := curTarget
	if strings.HasPrefix(finalLoc, "/") && prefix != "" && !strings.HasPrefix(finalLoc, prefix+"/") {
		finalLoc = prefix + finalLoc
	}
	if firstRule.PreserveQuery && strings.TrimSpace(rawQuery) != "" {
		sep := "?"
		if strings.Contains(finalLoc, "?") {
			sep = "&"
		}
		finalLoc += sep + rawQuery
	}
	return finalStatus, finalLoc, true
}

// pruneLiveSlugFromOldSlugs removes `liveSlug` from `_wp_old_slugs` when an entry is renamed back to a historic slug.
func pruneLiveSlugFromOldSlugs(fields Record, liveSlug string) Record {
	if fields == nil {
		return nil
	}
	cleanLive := Slugify(liveSlug)
	if cleanLive == "" {
		return fields
	}
	existing := ExtractItemOldSlugs(ContentItem{Fields: fields})
	if !slices.Contains(existing, cleanLive) {
		return fields
	}
	kept := make([]string, 0, len(existing))
	for _, s := range existing {
		if s != cleanLive {
			kept = append(kept, s)
		}
	}
	fields["_wp_old_slugs"] = kept
	return fields
}

// ResolveCPTOrPageOldSlugRedirect extends `wp_old_slug_redirect` (`301`) to top-level `/{old_page_slug}`
// and custom post types (`/{cpt_slug_or_archive}/{old_slug}`) when no live entry claims the requested slug.
func (p *Panel) ResolveCPTOrPageOldSlugRedirect(tenantID, basePath string, segs []string, pr *Principal) string {
	prefix := strings.TrimRight(basePath, "/")
	toRelPermalink := func(it ContentItem) string {
		full := p.ContentPermalinkURL("http://placeholder.local", tenantID, it)
		if u, err := url.Parse(full); err == nil && u.Path != "" {
			return prefix + u.Path
		}
		return prefix + "/" + url.PathEscape(it.Slug)
	}

	// 1. Top-level `/{old_page_slug}` or `/{old_post_slug}` when no live page/post owns `segs[0]`
	if len(segs) == 1 {
		if _, livePage := p.lookupVisiblePublishedBySlug(tenantID, "page", segs[0], pr); !livePage {
			if oldPage, ok := p.lookupItemByOldSlug(tenantID, "page", segs[0], pr); ok {
				return toRelPermalink(oldPage)
			}
		}
		if _, livePost := p.lookupVisiblePublishedBySlug(tenantID, "post", segs[0], pr); !livePost {
			if oldPost, ok := p.lookupItemByOldSlug(tenantID, "post", segs[0], pr); ok {
				return toRelPermalink(oldPost)
			}
		}
		return ""
	}

	// 2. Custom Post Type `/{cpt_base}/{old_slug}`
	if len(segs) == 2 {
		baseSeg := Slugify(segs[0])
		for _, ct := range p.ContentTypes() {
			if ct.Slug == "post" || ct.Slug == "page" || (ct.Public != nil && !*ct.Public) {
				continue
			}
			archBase := firstNonEmpty(Slugify(ct.RewriteSlug), Slugify(ct.ArchiveSlug), ct.Slug)
			if baseSeg == ct.Slug || baseSeg == Slugify(ct.ArchiveSlug) || baseSeg == Slugify(ct.RewriteSlug) {
				if _, live := p.lookupVisiblePublishedBySlug(tenantID, ct.Slug, segs[1], pr); !live {
					if oldCPT, ok := p.lookupItemByOldSlug(tenantID, ct.Slug, segs[1], pr); ok {
						return prefix + "/" + url.PathEscape(archBase) + "/" + url.PathEscape(oldCPT.Slug)
					}
				}
			}
		}
	}
	return ""
}

// RecordPublic404Hit records a missed public URL in the bounded (`max 200`) 404 Monitor ledger.
func (p *Panel) RecordPublic404Hit(tenantID, relPath, referer, userAgent string) {
	if p == nil || p.cms == nil {
		return
	}
	cleanPath := normalizeRedirectPath(relPath)
	if cleanPath == "" || cleanPath == "/favicon.ico" {
		return
	}
	now := time.Now().UTC()
	key := v32NotFoundLogSettingsKey(tenantID)

	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	var list []NotFoundHitRecord
	if rec := p.cms.Settings[key]; rec != nil {
		if raw, ok := rec["hits_json"].(string); ok && raw != "" {
			_ = json.Unmarshal([]byte(raw), &list)
		}
	}
	idx := slices.IndexFunc(list, func(h NotFoundHitRecord) bool { return h.Path == cleanPath })
	if idx >= 0 {
		list[idx].Hits++
		list[idx].LastSeenAt = now
		if strings.TrimSpace(referer) != "" {
			list[idx].LastReferer = truncateRunes(strings.TrimSpace(referer), 200)
		}
		if strings.TrimSpace(userAgent) != "" {
			list[idx].LastUserAgent = truncateRunes(strings.TrimSpace(userAgent), 160)
		}
	} else {
		if len(list) >= 200 {
			sort.Slice(list, func(i, j int) bool { return list[i].LastSeenAt.After(list[j].LastSeenAt) })
			list = list[:199]
		}
		list = append(list, NotFoundHitRecord{
			Path:          cleanPath,
			TenantID:      strings.TrimSpace(tenantID),
			Hits:          1,
			LastReferer:   truncateRunes(strings.TrimSpace(referer), 200),
			LastUserAgent: truncateRunes(strings.TrimSpace(userAgent), 160),
			FirstSeenAt:   now,
			LastSeenAt:    now,
		})
	}
	if raw, err := json.Marshal(list); err == nil {
		p.cms.Settings[key] = Record{"hits_json": string(raw)}
		_ = p.cms.persistLocked()
	}
}

// List404MonitorHits returns captured 404 misses sorted by hit count descending, then most recent first.
func (p *Panel) List404MonitorHits(tenantID string) []NotFoundHitRecord {
	if p == nil || p.cms == nil {
		return nil
	}
	key := v32NotFoundLogSettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["hits_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var list []NotFoundHitRecord
	_ = json.Unmarshal([]byte(raw), &list)
	sort.Slice(list, func(i, j int) bool {
		if list[i].Hits != list[j].Hits {
			return list[i].Hits > list[j].Hits
		}
		return list[i].LastSeenAt.After(list[j].LastSeenAt)
	})
	return list
}

// Clear404MonitorHits clears all recorded 404 misses for the tenant.
func (p *Panel) Clear404MonitorHits(ctx context.Context, pr *Principal) error {
	if err := p.checkCapability(ctx, pr, "redirects.save", "tools", "manage_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	if p.cms != nil {
		p.cms.mu.Lock()
		delete(p.cms.Settings, v32NotFoundLogSettingsKey(tid))
		_ = p.cms.persistLocked()
		p.cms.mu.Unlock()
	}
	return p.recordAudit(ctx, pr, "redirects.404_cleared", "tools", tid, "Cleared 404 monitor log", nil)
}

// Promote404HitToRedirect creates an active redirect rule for `sourcePath` and removes `sourcePath` from the 404 Monitor.
func (p *Panel) Promote404HitToRedirect(ctx context.Context, pr *Principal, sourcePath, targetURL string, statusCode int) (RedirectRule, error) {
	if statusCode == 0 {
		statusCode = http.StatusMovedPermanently
	}
	rule, err := p.SaveRedirectRule(ctx, pr, RedirectRule{
		SourcePath:    sourcePath,
		MatchType:     "exact",
		TargetURL:     targetURL,
		StatusCode:    statusCode,
		PreserveQuery: true,
		Enabled:       true,
		Notes:         "Promoted from 404 Monitor",
	})
	if err != nil {
		return RedirectRule{}, err
	}
	tid := effectiveTenantID(pr, true)
	key := v32NotFoundLogSettingsKey(tid)
	p.cms.mu.Lock()
	if rec := p.cms.Settings[key]; rec != nil {
		if raw, ok := rec["hits_json"].(string); ok && raw != "" {
			var list []NotFoundHitRecord
			if json.Unmarshal([]byte(raw), &list) == nil {
				kept := make([]NotFoundHitRecord, 0, len(list))
				for _, h := range list {
					if h.Path != rule.SourcePath {
						kept = append(kept, h)
					}
				}
				if b, mErr := json.Marshal(kept); mErr == nil {
					p.cms.Settings[key] = Record{"hits_json": string(b)}
					_ = p.cms.persistLocked()
				}
			}
		}
	}
	p.cms.mu.Unlock()
	return rule, nil
}

// ============================================================================
// V32 Suite 3: WordPress REST Menus, Menu Items, Menu Locations, Sidebars,
// Widgets, Widget Types & Redirects (`/wp-json/wp/v2/*`)
// ============================================================================

func formatNavigationMenuForWPREST(mn NavigationMenu, assignedLocations []string, restBaseURL string) map[string]any {
	slug := firstNonEmpty(mn.Slug, mn.Location)
	locs := assignedLocations
	if locs == nil {
		locs = []string{}
	}
	return map[string]any{
		"id":          slug,
		"name":        firstNonEmpty(mn.Title, slug),
		"slug":        slug,
		"description": "",
		"locations":   locs,
		"auto_add":    mn.AutoAddPages,
		"_links": map[string]any{
			"self":       []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/menus/%s", restBaseURL, url.PathEscape(slug))}},
			"collection": []map[string]any{{"href": restBaseURL + "/wp/v2/menus"}},
		},
	}
}

func formatMenuItemForWPREST(it MenuItem, menuSlug string, order int, restBaseURL string) map[string]any {
	classes := strings.Fields(it.CSSClasses)
	if classes == nil {
		classes = []string{}
	}
	itemType := firstNonEmpty(it.Type, "custom")
	obj := it.ObjectSlug
	if obj == "" {
		if itemType == "custom" {
			obj = "custom"
		} else {
			obj = itemType
		}
	}
	return map[string]any{
		"id":          it.ID,
		"title":       map[string]any{"raw": it.Label, "rendered": it.Label},
		"status":      "publish",
		"url":         it.URL,
		"attr_title":  it.TitleAttr,
		"description": it.Description,
		"type":        itemType,
		"object":      obj,
		"object_id":   it.ContentID,
		"parent":      it.ParentID,
		"menu_order":  order,
		"target":      it.Target,
		"classes":     classes,
		"xfn":         strings.Fields(it.XFN),
		"menus":       menuSlug,
		"_links": map[string]any{
			"self":       []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/menu-items/%s", restBaseURL, url.PathEscape(it.ID))}},
			"collection": []map[string]any{{"href": restBaseURL + "/wp/v2/menu-items"}},
		},
	}
}

func (p *Panel) formatWidgetForWPREST(tid string, w WidgetInstance, restBaseURL string) map[string]any {
	rendered := ""
	// Render single widget HTML preview using public widget renderer
	if w.AreaID != "" && w.AreaID != "inactive" {
		rendered = fmt.Sprintf(`<section id=%q class="widget widget_%s"><h3 class="widget-title">%s</h3></section>`,
			w.ID, Slugify(w.Kind), w.Title)
	}
	return map[string]any{
		"id":       w.ID,
		"id_base":  w.Kind,
		"sidebar":  firstNonEmpty(w.AreaID, "inactive"),
		"rendered": rendered,
		"instance": map[string]any{
			"raw": map[string]any{
				"title":     w.Title,
				"content":   w.Content,
				"count":     w.Count,
				"menu_slug": w.MenuSlug,
				"settings":  w.Settings,
			},
		},
		"_links": map[string]any{
			"self":       []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/widgets/%s", restBaseURL, url.PathEscape(w.ID))}},
			"collection": []map[string]any{{"href": restBaseURL + "/wp/v2/widgets"}},
		},
	}
}

func (p *Panel) serveV32WPRESTRoutes(
	w http.ResponseWriter,
	r *http.Request,
	pr *Principal,
	tid, siteURL, restBaseURL string,
	segs []string,
	page, perPage int,
) bool {
	if len(segs) == 0 {
		return false
	}
	ctx := r.Context()
	requireThemeOptions := func() bool {
		if pr == nil {
			writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to customize theme options on this site.")
			return false
		}
		if !p.PrincipalHasCapability(pr, "edit_theme_options") && !p.PrincipalHasCapability(pr, "manage_options") {
			writeWPRESTError(w, http.StatusForbidden, "rest_cannot_View", "Sorry, you are not allowed to manage menus or widgets on this site.")
			return false
		}
		return true
	}

	switch segs[0] {
	case "redirects":
		if pr == nil {
			writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Authentication required.")
			return true
		}
		if !p.PrincipalHasCapability(pr, "manage_options") {
			writeWPRESTError(w, http.StatusForbidden, "rest_forbidden", "Sorry, you are not allowed to manage redirects.")
			return true
		}
		if len(segs) == 2 && segs[1] == "404-log" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			hits := p.List404MonitorHits(tid)
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, hits, page, perPage))
			return true
		}
		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			rules := p.ListRedirectRules(tid)
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, rules, page, perPage))
			return true
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return true
			}
			code := http.StatusMovedPermanently
			if v, ok := body["status_code"]; ok {
				if parsed, pErr := strconv.Atoi(fmt.Sprint(v)); pErr == nil {
					code = parsed
				}
			}
			enabled := true
			if b, ok := body["enabled"].(bool); ok {
				enabled = b
			}
			preserveQ := true
			if b, ok := body["preserve_query"].(bool); ok {
				preserveQ = b
			}
			saved, sErr := p.SaveRedirectRule(ctx, pr, RedirectRule{
				SourcePath:    strOrEmpty(body["source_path"]),
				MatchType:     strOrEmpty(body["match_type"]),
				TargetURL:     strOrEmpty(body["target_url"]),
				StatusCode:    code,
				PreserveQuery: preserveQ,
				Enabled:       enabled,
				Notes:         strOrEmpty(body["notes"]),
			})
			if sErr != nil {
				if errors.Is(sErr, ErrRedirectLoop) {
					writeWPRESTError(w, http.StatusConflict, "rest_redirect_loop", sErr.Error())
					return true
				}
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", sErr.Error())
				return true
			}
			writeWPRESTJSON(w, http.StatusCreated, saved)
			return true
		}
		if len(segs) == 2 {
			rid := segs[1]
			existing, ok := p.GetRedirectRule(tid, rid)
			if !ok {
				writeWPRESTError(w, http.StatusNotFound, "rest_redirect_not_found", "Redirect rule not found.")
				return true
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				writeWPRESTJSON(w, http.StatusOK, existing)
				return true
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return true
				}
				in := existing
				if v := strOrEmpty(body["source_path"]); v != "" {
					in.SourcePath = v
				}
				if v := strOrEmpty(body["match_type"]); v != "" {
					in.MatchType = v
				}
				if _, hasT := body["target_url"]; hasT {
					in.TargetURL = strOrEmpty(body["target_url"])
				}
				if v, hasC := body["status_code"]; hasC {
					if parsed, pErr := strconv.Atoi(fmt.Sprint(v)); pErr == nil {
						in.StatusCode = parsed
					}
				}
				if b, hasE := body["enabled"].(bool); hasE {
					in.Enabled = b
				}
				saved, sErr := p.SaveRedirectRule(ctx, pr, in)
				if sErr != nil {
					if errors.Is(sErr, ErrRedirectLoop) {
						writeWPRESTError(w, http.StatusConflict, "rest_redirect_loop", sErr.Error())
						return true
					}
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", sErr.Error())
					return true
				}
				writeWPRESTJSON(w, http.StatusOK, saved)
				return true
			}
			if r.Method == http.MethodDelete {
				if err := p.DeleteRedirectRule(ctx, pr, rid); err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_delete", err.Error())
					return true
				}
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": existing})
				return true
			}
		}
		return true

	case "menu-locations":
		if !requireThemeOptions() {
			return true
		}
		assigned := p.GetMenuLocations(tid)
		specs := DefaultMenuLocations()
		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			out := make(map[string]any, len(specs))
			for _, sp := range specs {
				out[sp.Slug] = map[string]any{
					"name":        sp.Slug,
					"description": firstNonEmpty(sp.Description, sp.Title),
					"menu":        assigned[sp.Slug],
				}
			}
			writeWPRESTJSON(w, http.StatusOK, out)
			return true
		}
		if len(segs) == 2 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			locSlug := Slugify(segs[1])
			for _, sp := range specs {
				if sp.Slug == locSlug {
					writeWPRESTJSON(w, http.StatusOK, map[string]any{
						"name":        sp.Slug,
						"description": firstNonEmpty(sp.Description, sp.Title),
						"menu":        assigned[sp.Slug],
					})
					return true
				}
			}
			writeWPRESTError(w, http.StatusNotFound, "rest_menu_location_invalid", "Invalid menu location.")
			return true
		}
		return true

	case "menus":
		if !requireThemeOptions() {
			return true
		}
		locMap := p.GetMenuLocations(tid)
		locsForMenu := func(mslug string) []string {
			var locs []string
			for lSlug, assigned := range locMap {
				if assigned == mslug {
					locs = append(locs, lSlug)
				}
			}
			sort.Strings(locs)
			return locs
		}
		applyLocationsFromBody := func(mslug string, body map[string]any) {
			rawLocs, has := body["locations"]
			if !has {
				return
			}
			nextMap := make(map[string]string, len(locMap))
			for k, v := range locMap {
				if v != mslug {
					nextMap[k] = v
				}
			}
			if arr, ok := rawLocs.([]any); ok {
				for _, elem := range arr {
					ls := Slugify(fmt.Sprint(elem))
					if ls != "" {
						nextMap[ls] = mslug
					}
				}
			}
			_ = p.SaveMenuLocations(ctx, pr, nextMap)
			locMap = p.GetMenuLocations(tid)
		}

		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			menus := p.listMenus(tid)
			searchLow := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
			slugFlt := Slugify(r.URL.Query().Get("slug"))
			out := make([]map[string]any, 0, len(menus))
			for _, mn := range menus {
				ms := firstNonEmpty(mn.Slug, mn.Location)
				if slugFlt != "" && ms != slugFlt {
					continue
				}
				if searchLow != "" && !strings.Contains(strings.ToLower(mn.Title), searchLow) && !strings.Contains(strings.ToLower(ms), searchLow) {
					continue
				}
				out = append(out, formatNavigationMenuForWPREST(mn, locsForMenu(ms), restBaseURL))
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return true
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return true
			}
			name := strings.TrimSpace(strOrEmpty(body["name"]))
			slug := Slugify(firstNonEmpty(strOrEmpty(body["slug"]), name))
			if name == "" || slug == "" {
				writeWPRESTError(w, http.StatusBadRequest, "rest_missing_callback_param", "Menu name is required.")
				return true
			}
			saved, sErr := p.SaveMenu(ctx, pr, slug, name, []MenuItem{})
			if sErr != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_create", sErr.Error())
				return true
			}
			applyLocationsFromBody(slug, body)
			writeWPRESTJSON(w, http.StatusCreated, formatNavigationMenuForWPREST(saved, locsForMenu(slug), restBaseURL))
			return true
		}
		if len(segs) == 2 {
			mslug := Slugify(segs[1])
			mn, exists := p.GetMenu(tid, mslug)
			if !exists {
				writeWPRESTError(w, http.StatusNotFound, "rest_term_invalid", "Menu does not exist.")
				return true
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				writeWPRESTJSON(w, http.StatusOK, formatNavigationMenuForWPREST(mn, locsForMenu(mslug), restBaseURL))
				return true
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return true
				}
				title := firstNonEmpty(strings.TrimSpace(strOrEmpty(body["name"])), mn.Title)
				saved, sErr := p.SaveMenu(ctx, pr, mslug, title, mn.Items)
				if sErr != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_update", sErr.Error())
					return true
				}
				applyLocationsFromBody(mslug, body)
				writeWPRESTJSON(w, http.StatusOK, formatNavigationMenuForWPREST(saved, locsForMenu(mslug), restBaseURL))
				return true
			}
			if r.Method == http.MethodDelete {
				prev := formatNavigationMenuForWPREST(mn, locsForMenu(mslug), restBaseURL)
				if err := p.DeleteNavigationMenu(ctx, pr, mslug); err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_delete", err.Error())
					return true
				}
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
				return true
			}
		}
		return true

	case "menu-items":
		if !requireThemeOptions() {
			return true
		}
		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			menuFlt := Slugify(r.URL.Query().Get("menus"))
			var out []map[string]any
			for _, mn := range p.listMenus(tid) {
				ms := firstNonEmpty(mn.Slug, mn.Location)
				if menuFlt != "" && ms != menuFlt {
					continue
				}
				flat := FlattenMenuItems(mn.Items)
				for idx, it := range flat {
					out = append(out, formatMenuItemForWPREST(it, ms, idx+1, restBaseURL))
				}
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return true
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return true
			}
			mslug := Slugify(firstNonEmpty(strOrEmpty(body["menus"]), "primary"))
			mn, exists := p.GetMenu(tid, mslug)
			menuTitle := mn.Title
			if !exists || menuTitle == "" {
				menuTitle = mslug
			}
			titleStr, _ := extractRESTStringOrRendered(body["title"])
			if strings.TrimSpace(titleStr) == "" {
				writeWPRESTError(w, http.StatusBadRequest, "rest_missing_callback_param", "Menu item title is required.")
				return true
			}
			parentID := strings.TrimSpace(strOrEmpty(body["parent"]))
			flat := FlattenMenuItems(mn.Items)
			depth := 0
			if parentID != "" && parentID != "0" {
				for _, f := range flat {
					if f.ID == parentID {
						depth = f.Depth + 1
						break
					}
				}
			} else {
				parentID = ""
			}
			var cssClasses string
			if arr, ok := body["classes"].([]any); ok {
				parts := make([]string, 0, len(arr))
				for _, c := range arr {
					parts = append(parts, fmt.Sprint(c))
				}
				cssClasses = strings.Join(parts, " ")
			} else if s, ok := body["classes"].(string); ok {
				cssClasses = s
			}
			newItem := MenuItem{
				ID:          newRandomID("mi"),
				Label:       strings.TrimSpace(titleStr),
				URL:         firstNonEmpty(strings.TrimSpace(strOrEmpty(body["url"])), "#"),
				Type:        firstNonEmpty(strOrEmpty(body["type"]), "custom"),
				ObjectSlug:  strOrEmpty(body["object"]),
				ContentID:   strings.TrimSpace(strOrEmpty(body["object_id"])),
				ParentID:    parentID,
				Depth:       depth,
				Target:      strOrEmpty(body["target"]),
				TitleAttr:   strOrEmpty(body["attr_title"]),
				Description: strOrEmpty(body["description"]),
				CSSClasses:  cssClasses,
			}
			if parentID != "" {
				inserted := false
				nextFlat := make([]MenuItem, 0, len(flat)+1)
				for _, f := range flat {
					nextFlat = append(nextFlat, f)
					if f.ID == parentID && !inserted {
						nextFlat = append(nextFlat, newItem)
						inserted = true
					}
				}
				if !inserted {
					newItem.ParentID = ""
					newItem.Depth = 0
					nextFlat = append(nextFlat, newItem)
				}
				flat = nextFlat
			} else {
				flat = append(flat, newItem)
			}
			if _, sErr := p.SaveMenu(ctx, pr, mslug, menuTitle, NestFlatMenuItems(flat)); sErr != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_create", sErr.Error())
				return true
			}
			writeWPRESTJSON(w, http.StatusCreated, formatMenuItemForWPREST(newItem, mslug, len(flat), restBaseURL))
			return true
		}
		if len(segs) == 2 {
			itemID := segs[1]
			for _, mn := range p.listMenus(tid) {
				ms := firstNonEmpty(mn.Slug, mn.Location)
				flat := FlattenMenuItems(mn.Items)
				idx := slices.IndexFunc(flat, func(f MenuItem) bool { return f.ID == itemID })
				if idx < 0 {
					continue
				}
				target := flat[idx]
				if r.Method == http.MethodGet || r.Method == http.MethodHead {
					writeWPRESTJSON(w, http.StatusOK, formatMenuItemForWPREST(target, ms, idx+1, restBaseURL))
					return true
				}
				if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
					body, err := decodeRESTJSONBody(w, r)
					if err != nil {
						writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
						return true
					}
					if t, ok := extractRESTStringOrRendered(body["title"]); ok && strings.TrimSpace(t) != "" {
						target.Label = strings.TrimSpace(t)
					}
					if u := strings.TrimSpace(strOrEmpty(body["url"])); u != "" {
						target.URL = u
					}
					if tg, has := body["target"].(string); has {
						target.Target = tg
					}
					if d, has := body["description"].(string); has {
						target.Description = d
					}
					flat[idx] = target
					if _, sErr := p.SaveMenu(ctx, pr, ms, mn.Title, NestFlatMenuItems(flat)); sErr != nil {
						writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_update", sErr.Error())
						return true
					}
					writeWPRESTJSON(w, http.StatusOK, formatMenuItemForWPREST(target, ms, idx+1, restBaseURL))
					return true
				}
				if r.Method == http.MethodDelete {
					prev := formatMenuItemForWPREST(target, ms, idx+1, restBaseURL)
					kept := make([]MenuItem, 0, len(flat))
					for _, f := range flat {
						if f.ID == itemID {
							continue
						}
						if f.ParentID == itemID {
							f.ParentID = ""
							if f.Depth > 0 {
								f.Depth--
							}
						}
						kept = append(kept, f)
					}
					if _, sErr := p.SaveMenu(ctx, pr, ms, mn.Title, NestFlatMenuItems(kept)); sErr != nil {
						writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_delete", sErr.Error())
						return true
					}
					writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
					return true
				}
			}
			writeWPRESTError(w, http.StatusNotFound, "rest_post_invalid_id", "Invalid menu item ID.")
			return true
		}
		return true

	case "sidebars":
		if !requireThemeOptions() {
			return true
		}
		st := p.GetWidgetsState(tid)
		areas := append(DefaultWidgetAreas(), WidgetAreaSpec{
			ID:          "wp_inactive_widgets",
			Name:        "Inactive widgets",
			Description: "Drag widgets here to remove them from the sidebar while keeping their settings.",
		})
		formatSidebar := func(a WidgetAreaSpec) map[string]any {
			matchArea := a.ID
			if matchArea == "wp_inactive_widgets" {
				matchArea = "inactive"
			}
			var wIDs []string
			for _, wi := range st.Widgets {
				if wi.AreaID == matchArea || (matchArea == "inactive" && wi.AreaID == "wp_inactive_widgets") {
					wIDs = append(wIDs, wi.ID)
				}
			}
			if wIDs == nil {
				wIDs = []string{}
			}
			status := "active"
			if a.ID == "wp_inactive_widgets" {
				status = "inactive"
			}
			return map[string]any{
				"id":          a.ID,
				"name":        a.Name,
				"description": a.Description,
				"status":      status,
				"widgets":     wIDs,
			}
		}
		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			out := make([]map[string]any, 0, len(areas))
			for _, a := range areas {
				out = append(out, formatSidebar(a))
			}
			writeWPRESTJSON(w, http.StatusOK, out)
			return true
		}
		if len(segs) == 2 {
			aid := segs[1]
			var found *WidgetAreaSpec
			for _, a := range areas {
				if a.ID == aid || (a.ID == "wp_inactive_widgets" && aid == "inactive") {
					cp := a
					found = &cp
					break
				}
			}
			if found == nil {
				writeWPRESTError(w, http.StatusNotFound, "rest_sidebar_not_found", "No sidebar exists with that id.")
				return true
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				writeWPRESTJSON(w, http.StatusOK, formatSidebar(*found))
				return true
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return true
				}
				targetArea := found.ID
				if targetArea == "wp_inactive_widgets" {
					targetArea = "inactive"
				}
				if rawWidgets, ok := body["widgets"].([]any); ok {
					for ord, elem := range rawWidgets {
						wid := strings.TrimSpace(fmt.Sprint(elem))
						for i := range st.Widgets {
							if st.Widgets[i].ID == wid {
								st.Widgets[i].AreaID = targetArea
								st.Widgets[i].Order = ord + 1
							}
						}
					}
					sort.SliceStable(st.Widgets, func(i, j int) bool { return st.Widgets[i].Order < st.Widgets[j].Order })
					_ = p.saveWidgetsState(tid, st)
					st = p.GetWidgetsState(tid)
				}
				writeWPRESTJSON(w, http.StatusOK, formatSidebar(*found))
				return true
			}
		}
		return true

	case "widgets":
		if !requireThemeOptions() {
			return true
		}
		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			sidebarFlt := strings.TrimSpace(r.URL.Query().Get("sidebar"))
			if sidebarFlt == "wp_inactive_widgets" {
				sidebarFlt = "inactive"
			}
			st := p.GetWidgetsState(tid)
			out := make([]map[string]any, 0, len(st.Widgets))
			for _, wi := range st.Widgets {
				if sidebarFlt != "" && wi.AreaID != sidebarFlt {
					continue
				}
				out = append(out, p.formatWidgetForWPREST(tid, wi, restBaseURL))
			}
			writeWPRESTJSON(w, http.StatusOK, out)
			return true
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return true
			}
			areaID := firstNonEmpty(strOrEmpty(body["sidebar"]), "primary-sidebar")
			if areaID == "wp_inactive_widgets" {
				areaID = "inactive"
			}
			kind := firstNonEmpty(strOrEmpty(body["id_base"]), strOrEmpty(body["kind"]), "text")
			title := strOrEmpty(body["title"])
			content := strOrEmpty(body["content"])
			count := 5
			menuSlug := strOrEmpty(body["menu_slug"])
			if inst, ok := body["instance"].(map[string]any); ok {
				if raw, ok2 := inst["raw"].(map[string]any); ok2 {
					if title == "" {
						title = strOrEmpty(raw["title"])
					}
					if content == "" {
						content = strOrEmpty(raw["content"])
					}
					if menuSlug == "" {
						menuSlug = strOrEmpty(raw["menu_slug"])
					}
					if n, nErr := strconv.Atoi(fmt.Sprint(raw["count"])); nErr == nil && n > 0 {
						count = n
					}
				}
			}
			created, cErr := p.AddWidgetInstance(ctx, pr, areaID, kind, title, content, count, menuSlug)
			if cErr != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_widget", cErr.Error())
				return true
			}
			writeWPRESTJSON(w, http.StatusCreated, p.formatWidgetForWPREST(tid, created, restBaseURL))
			return true
		}
		if len(segs) == 2 {
			wid := segs[1]
			st := p.GetWidgetsState(tid)
			idx := slices.IndexFunc(st.Widgets, func(wi WidgetInstance) bool { return wi.ID == wid })
			if idx < 0 {
				writeWPRESTError(w, http.StatusNotFound, "rest_widget_not_found", "No widget exists with that id.")
				return true
			}
			curW := st.Widgets[idx]
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				writeWPRESTJSON(w, http.StatusOK, p.formatWidgetForWPREST(tid, curW, restBaseURL))
				return true
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return true
				}
				areaID := firstNonEmpty(strOrEmpty(body["sidebar"]), curW.AreaID)
				if areaID == "wp_inactive_widgets" {
					areaID = "inactive"
				}
				title := curW.Title
				content := curW.Content
				count := curW.Count
				menuSlug := curW.MenuSlug
				if t := strOrEmpty(body["title"]); t != "" {
					title = t
				}
				if c := strOrEmpty(body["content"]); c != "" {
					content = c
				}
				if inst, ok := body["instance"].(map[string]any); ok {
					if raw, ok2 := inst["raw"].(map[string]any); ok2 {
						if t, has := raw["title"].(string); has {
							title = t
						}
						if c, has := raw["content"].(string); has {
							content = c
						}
						if ms, has := raw["menu_slug"].(string); has {
							menuSlug = ms
						}
						if n, nErr := strconv.Atoi(fmt.Sprint(raw["count"])); nErr == nil && n > 0 {
							count = n
						}
					}
				}
				updated, uErr := p.UpdateWidgetInstance(ctx, pr, wid, areaID, title, content, count, menuSlug)
				if uErr != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_update", uErr.Error())
					return true
				}
				writeWPRESTJSON(w, http.StatusOK, p.formatWidgetForWPREST(tid, updated, restBaseURL))
				return true
			}
			if r.Method == http.MethodDelete {
				prev := p.formatWidgetForWPREST(tid, curW, restBaseURL)
				if err := p.DeleteWidgetInstance(ctx, pr, wid); err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_delete", err.Error())
					return true
				}
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
				return true
			}
		}
		return true

	case "widget-types":
		if !requireThemeOptions() {
			return true
		}
		types := p.AvailableWidgetTypes(tid)
		formatWT := func(wt WidgetTypeSpec) map[string]any {
			return map[string]any{
				"id":          wt.Kind,
				"name":        wt.Title,
				"description": wt.Description,
				"is_multi":    true,
			}
		}
		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			out := make([]map[string]any, 0, len(types))
			for _, wt := range types {
				out = append(out, formatWT(wt))
			}
			writeWPRESTJSON(w, http.StatusOK, out)
			return true
		}
		if len(segs) == 2 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			for _, wt := range types {
				if wt.Kind == segs[1] {
					writeWPRESTJSON(w, http.StatusOK, formatWT(wt))
					return true
				}
			}
			writeWPRESTError(w, http.StatusNotFound, "rest_widget_type_invalid", "Invalid widget type.")
			return true
		}
		return true
	}

	return false
}
