package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Version is the semantic version of the github.com/ericsonweah/rawgo/primitives/session module.
const Version = "0.2.0"

const defaultSecurityEpochKVTTL = 365 * 24 * time.Hour

// Standard NIST SP 800-63B style session authentication assurance levels.
const (
	AssuranceAAL1 = "aal1"
	AssuranceAAL2 = "aal2"
	AssuranceAAL3 = "aal3"
)

// ============================================================================
// 1. Monotonic Per-User SecurityEpoch Instant Fleet Invalidation
// ============================================================================

// SecurityEpochStore extends Store with O(1) monotonic per-user security epoch
// reads and atomic increments for instant password-reset / credential-compromise
// session revocation across an entire user fleet.
type SecurityEpochStore interface {
	Store
	GetUserSecurityEpoch(ctx context.Context, userID string) (uint64, error)
	BumpUserSecurityEpoch(ctx context.Context, userID string) (uint64, error)
}

var (
	_ SecurityEpochStore = (*MemoryStore)(nil)
	_ SecurityEpochStore = (*FileStore)(nil)
	_ SecurityEpochStore = (*KVStore)(nil)
)

// GetUserSecurityEpoch returns the current monotonic SecurityEpoch for userID in MemoryStore (0 if unset).
func (m *MemoryStore) GetUserSecurityEpoch(_ context.Context, userID string) (uint64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, nil
	}
	m.epochMu.RLock()
	ep := m.userEpochs[uid]
	m.epochMu.RUnlock()
	return ep, nil
}

// BumpUserSecurityEpoch atomically increments and returns the monotonic SecurityEpoch for userID in MemoryStore.
func (m *MemoryStore) BumpUserSecurityEpoch(_ context.Context, userID string) (uint64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, errors.New("session: userID must not be empty")
	}
	m.epochMu.Lock()
	if m.userEpochs == nil {
		m.userEpochs = make(map[string]uint64)
	}
	next := m.userEpochs[uid] + 1
	m.userEpochs[uid] = next
	m.epochMu.Unlock()
	return next, nil
}

func (fs *FileStore) epochPathForUser(userID string) string {
	sum := sha256.Sum256([]byte(userID))
	return filepath.Join(fs.dir, "epoch_"+hex.EncodeToString(sum[:])+".json")
}

type fileEpochRecord struct {
	UserID string `json:"user_id"`
	Epoch  uint64 `json:"epoch"`
}

// GetUserSecurityEpoch reads the current durable SecurityEpoch for userID from FileStore.
func (fs *FileStore) GetUserSecurityEpoch(_ context.Context, userID string) (uint64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, nil
	}
	p := fs.epochPathForUser(uid)

	fs.mu.RLock()
	raw, err := os.ReadFile(p)
	fs.mu.RUnlock()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	var rec fileEpochRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return 0, nil
	}
	return rec.Epoch, nil
}

// BumpUserSecurityEpoch atomically increments and persists the durable SecurityEpoch for userID in FileStore.
func (fs *FileStore) BumpUserSecurityEpoch(_ context.Context, userID string) (uint64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, errors.New("session: userID must not be empty")
	}
	p := fs.epochPathForUser(uid)

	fs.mu.Lock()
	defer fs.mu.Unlock()

	var cur uint64
	if raw, err := os.ReadFile(p); err == nil {
		var rec fileEpochRecord
		if json.Unmarshal(raw, &rec) == nil {
			cur = rec.Epoch
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	next := cur + 1
	encoded, err := json.Marshal(fileEpochRecord{
		UserID: uid,
		Epoch:  next,
	})
	if err != nil {
		return 0, err
	}

	var randSuffix [8]byte
	_, _ = rand.Read(randSuffix[:])
	tmp := fmt.Sprintf("%s.%x.tmp", p, randSuffix[:])
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return next, nil
}

func (s *KVStore) epochKey(userID string) string {
	return s.prefix + "epoch:" + userID
}

// GetUserSecurityEpoch retrieves the current SecurityEpoch for userID from KVStore.
func (s *KVStore) GetUserSecurityEpoch(ctx context.Context, userID string) (uint64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, nil
	}
	raw, ok, err := s.kvGet(ctx, s.epochKey(uid))
	if err != nil {
		return 0, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	ep, parseErr := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if parseErr != nil {
		return 0, nil
	}
	return ep, nil
}

// BumpUserSecurityEpoch increments and stores the monotonic SecurityEpoch for userID in KVStore.
func (s *KVStore) BumpUserSecurityEpoch(ctx context.Context, userID string) (uint64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, errors.New("session: userID must not be empty")
	}
	if s.atomicKV != nil {
		return s.bumpUserSecurityEpochAtomic(ctx, uid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var cur uint64
	raw, ok, err := s.kvGet(ctx, s.epochKey(uid))
	if err != nil {
		return 0, err
	}
	if ok && strings.TrimSpace(raw) != "" {
		cur, _ = strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	}
	next := cur + 1
	if err := s.kvSet(ctx, s.epochKey(uid), strconv.FormatUint(next, 10), defaultSecurityEpochKVTTL); err != nil {
		return 0, err
	}
	return next, nil
}

// SecurityEpoch returns the monotonic UserSecurityEpoch stamped on the session.
func (s *Session) SecurityEpoch() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.UserSecurityEpoch
}

// SetSecurityEpoch explicitly sets the session's UserSecurityEpoch and marks it dirty.
func (s *Session) SetSecurityEpoch(epoch uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prepareWriteLocked()
	s.data.UserSecurityEpoch = epoch
	s.epochStampedOnAuth = false
	s.dirty = true
}

// UserSecurityEpoch returns the current monotonic SecurityEpoch for userID from the
// configured SecurityEpochStore (or Manager's in-process epoch table when StatelessCookie is used).
func (m *Manager) UserSecurityEpoch(ctx context.Context, userID string) (uint64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if est, ok := m.store.(SecurityEpochStore); ok && est != nil {
		return est.GetUserSecurityEpoch(ctx, uid)
	}
	m.statelessEpochMu.RLock()
	ep := m.statelessEpochs[uid]
	m.statelessEpochMu.RUnlock()
	return ep, nil
}

// BumpUserSecurityEpoch atomically increments userID's monotonic SecurityEpoch, instantly
// invalidating all sessions stamped at any earlier epoch across LoadRequest, Middleware, and Commit.
func (m *Manager) BumpUserSecurityEpoch(ctx context.Context, userID string) (uint64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, errors.New("session: userID must not be empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if est, ok := m.store.(SecurityEpochStore); ok && est != nil {
		return est.BumpUserSecurityEpoch(ctx, uid)
	}
	m.statelessEpochMu.Lock()
	if m.statelessEpochs == nil {
		m.statelessEpochs = make(map[string]uint64)
	}
	next := m.statelessEpochs[uid] + 1
	m.statelessEpochs[uid] = next
	m.statelessEpochMu.Unlock()
	return next, nil
}

// RotatePasswordAndPreserveCurrent bumps userID's SecurityEpoch so every other session
// across all devices is immediately invalidated, while atomically regenerating currentSess's
// ID/CSRF secret and restamping currentSess at the new epoch so the active user stays signed in.
func (m *Manager) RotatePasswordAndPreserveCurrent(ctx context.Context, currentSess *Session) (uint64, error) {
	if currentSess == nil {
		return 0, ErrSessionNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	uid := strings.TrimSpace(currentSess.UserID())
	if uid == "" {
		return 0, errors.New("session: cannot rotate password epoch on unauthenticated session")
	}

	newEpoch, err := m.BumpUserSecurityEpoch(ctx, uid)
	if err != nil {
		return 0, err
	}

	if err := currentSess.Migrate(ctx, true); err != nil {
		return 0, err
	}

	currentSess.mu.Lock()
	currentSess.data.UserSecurityEpoch = newEpoch
	currentSess.epochStampedOnAuth = true
	if !m.statelessCookie && m.store != nil {
		currentSess.data.allowCreate = true
		currentSess.data.policy = m.concurrencyPolicy
		if saveErr := m.store.Save(ctx, currentSess.data); saveErr != nil {
			currentSess.lastErr = saveErr
			currentSess.mu.Unlock()
			return 0, saveErr
		}
		currentSess.base = cloneData(currentSess.data)
		currentSess.isNew = false
		currentSess.dirty = true
		currentSess.idRotated = true
	}
	currentSess.mu.Unlock()

	return newEpoch, nil
}

// ============================================================================
// 2. Device Fleet Inventory & Selective Revocation
// ============================================================================

// DeviceMetadata records structured client device and authentication assurance attributes.
type DeviceMetadata struct {
	DeviceID        string `json:"device_id,omitempty"`
	DeviceName      string `json:"device_name,omitempty"`
	Platform        string `json:"platform,omitempty"`
	LastIP          string `json:"last_ip,omitempty"`
	UserAgentFamily string `json:"user_agent_family,omitempty"`
	AssuranceLevel  string `json:"assurance_level,omitempty"`
}

// DeviceSessionInfo provides an enriched view of an active device session for fleet dashboards.
type DeviceSessionInfo struct {
	SessionID       string         `json:"session_id"`
	UserID          string         `json:"user_id"`
	SecurityEpoch   uint64         `json:"security_epoch"`
	Device          DeviceMetadata `json:"device"`
	DeviceID        string         `json:"device_id,omitempty"`
	DeviceName      string         `json:"device_name,omitempty"`
	Platform        string         `json:"platform,omitempty"`
	LastIP          string         `json:"last_ip,omitempty"`
	UserAgent       string         `json:"user_agent,omitempty"`
	UserAgentFamily string         `json:"user_agent_family,omitempty"`
	AssuranceLevel  string         `json:"assurance_level,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
	LastActiveAt    time.Time      `json:"last_active_at"`
	ExpiresAt       time.Time      `json:"expires_at"`
	IsCurrent       bool           `json:"is_current"`
}

// SetDeviceMetadata attaches structured device fleet attributes to the session and marks it dirty.
func (s *Session) SetDeviceMetadata(meta DeviceMetadata) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prepareWriteLocked()
	meta.DeviceID = strings.TrimSpace(meta.DeviceID)
	meta.DeviceName = strings.TrimSpace(meta.DeviceName)
	meta.Platform = strings.TrimSpace(meta.Platform)
	meta.LastIP = strings.TrimSpace(meta.LastIP)
	meta.UserAgentFamily = strings.TrimSpace(meta.UserAgentFamily)
	meta.AssuranceLevel = strings.TrimSpace(meta.AssuranceLevel)

	s.data.DeviceMeta = meta
	if meta.DeviceName != "" {
		s.data.DeviceName = meta.DeviceName
	}
	if meta.LastIP != "" {
		s.data.ClientIP = meta.LastIP
	}
	s.dirty = true
}

// DeviceMetadata returns the session's structured DeviceMetadata, inferring fallback fields
// from ClientIP, DeviceName, and UserAgent when not explicitly populated.
func (s *Session) DeviceMetadata() DeviceMetadata {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMaterializedLocked()
	return resolveDeviceMetadata(s.data)
}

func resolveDeviceMetadata(d *Data) DeviceMetadata {
	if d == nil {
		return DeviceMetadata{}
	}
	meta := d.DeviceMeta
	if meta.DeviceName == "" {
		meta.DeviceName = d.DeviceName
		if meta.DeviceName == "" && d.UserAgent != "" {
			meta.DeviceName = inferDeviceName(d.UserAgent)
		}
	}
	if meta.LastIP == "" {
		meta.LastIP = d.ClientIP
	}
	if meta.Platform == "" && d.UserAgent != "" {
		meta.Platform = ParsePlatform(d.UserAgent)
	}
	if meta.UserAgentFamily == "" && d.UserAgent != "" {
		meta.UserAgentFamily = ParseUserAgentFamily(d.UserAgent)
	}
	return meta
}

// ListUserDeviceSessions returns all active, non-expired, non-epoch-revoked device sessions
// for userID, marking the entry matching currentSessionID with IsCurrent = true.
func (m *Manager) ListUserDeviceSessions(ctx context.Context, userID, currentSessionID string) ([]DeviceSessionInfo, error) {
	ust, ok := m.store.(UserSessionStore)
	if !ok || ust == nil {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil, nil
	}
	curID := strings.TrimSpace(currentSessionID)

	rawList, err := ust.ListByUser(ctx, uid)
	if err != nil {
		return nil, err
	}
	curEpoch, err := m.UserSecurityEpoch(ctx, uid)
	if err != nil {
		return nil, err
	}

	out := make([]DeviceSessionInfo, 0, len(rawList))
	for i := range rawList {
		d := &rawList[i]
		if d.UserSecurityEpoch < curEpoch {
			continue
		}
		meta := resolveDeviceMetadata(d)
		out = append(out, DeviceSessionInfo{
			SessionID:       d.ID,
			UserID:          d.UserID,
			SecurityEpoch:   d.UserSecurityEpoch,
			Device:          meta,
			DeviceID:        meta.DeviceID,
			DeviceName:      meta.DeviceName,
			Platform:        meta.Platform,
			LastIP:          meta.LastIP,
			UserAgent:       d.UserAgent,
			UserAgentFamily: meta.UserAgentFamily,
			AssuranceLevel:  meta.AssuranceLevel,
			CreatedAt:       d.CreatedAt,
			LastActiveAt:    d.LastActiveAt,
			ExpiresAt:       d.ExpiresAt,
			IsCurrent:       curID != "" && d.ID == curID,
		})
	}
	return out, nil
}

// RevokeOtherUserSessions deletes and tombstones all sessions belonging to userID
// except keepSessionID (which remains active and valid).
func (m *Manager) RevokeOtherUserSessions(ctx context.Context, userID, keepSessionID string) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return m.DestroyOtherUserSessions(ctx, strings.TrimSpace(userID), strings.TrimSpace(keepSessionID))
}

// RevokeOtherSessions tombstones all other sessions belonging to the same authenticated UserID while keeping s alive.
func (s *Session) RevokeOtherSessions(ctx context.Context) (int, error) {
	return s.DestroyOtherSessions(ctx)
}

// ============================================================================
// 3. Mid-Session Anomaly Guard & Risk Evaluation
// ============================================================================

// RiskAction specifies the enforcement action returned by mid-session anomaly evaluation.
type RiskAction string

const (
	// RiskActionAllow permits the request to proceed normally.
	RiskActionAllow RiskAction = "allow"
	// RiskActionRequireStepUp challenges the session for step-up re-authentication (e.g. MFA / WebAuthn).
	RiskActionRequireStepUp RiskAction = "require_step_up"
	// RiskActionRevokeSession immediately destroys/tombstones the session and clears the client cookie.
	RiskActionRevokeSession RiskAction = "revoke_session"
)

// SessionSignals captures security context signals for baseline vs mid-session comparison.
type SessionSignals struct {
	ClientIP        string    `json:"client_ip,omitempty"`
	IPPrefix        string    `json:"ip_prefix,omitempty"`
	UserAgent       string    `json:"user_agent,omitempty"`
	UserAgentFamily string    `json:"user_agent_family,omitempty"`
	Platform        string    `json:"platform,omitempty"`
	DeviceID        string    `json:"device_id,omitempty"`
	AssuranceLevel  string    `json:"assurance_level,omitempty"`
	ObservedAt      time.Time `json:"observed_at,omitempty"`
}

// SessionRiskDecision reports the outcome and contributing anomaly reasons from EvaluateSessionRisk.
type SessionRiskDecision struct {
	Action              RiskAction `json:"action"`
	Score               int        `json:"score"`
	IPPrefixChanged     bool       `json:"ip_prefix_changed"`
	UAFamilyChanged     bool       `json:"ua_family_changed"`
	PlatformChanged     bool       `json:"platform_changed"`
	DeviceIDChanged     bool       `json:"device_id_changed"`
	AssuranceDowngraded bool       `json:"assurance_downgraded"`
	Reasons             []string   `json:"reasons,omitempty"`
}

// SessionAnomalyPolicy configures thresholds and HTTP responses for mid-session anomaly evaluation.
type SessionAnomalyPolicy struct {
	// StepUpOnIPDrift triggers RiskActionRequireStepUp even when only the /24 or /48 IP prefix changes.
	StepUpOnIPDrift bool
	// IgnoreSingleUADrift suppresses RiskActionRequireStepUp when only UserAgentFamily changes on the same IP prefix.
	IgnoreSingleUADrift bool
	// DisableRevokeOnIPAndUADrift downgrades simultaneous IP-prefix + UA-family drift from revoke to step-up when true.
	DisableRevokeOnIPAndUADrift bool
	// DisableRevokeOnDeviceIDDrift disables immediate revocation when explicit non-empty DeviceIDs differ.
	DisableRevokeOnDeviceIDDrift bool
	// RevokeOnAssuranceDowngrade escalates an assurance downgrade from RiskActionRequireStepUp to RiskActionRevokeSession.
	RevokeOnAssuranceDowngrade bool
	// AssuranceHeader specifies an optional request header carrying live assurance level (default "X-Session-Assurance").
	AssuranceHeader string
	// DeviceIDHeader specifies an optional request header carrying client device ID (default "X-Device-ID").
	DeviceIDHeader string
	// SignalExtractor optionally overrides how current request SessionSignals are constructed.
	SignalExtractor func(r *http.Request, sess *Session) SessionSignals
	// OnStepUp customizes the HTTP challenge written when RiskActionRequireStepUp fires (default 403 Forbidden).
	OnStepUp func(w http.ResponseWriter, r *http.Request, sess *Session, decision SessionRiskDecision)
	// OnRevoke customizes the HTTP response written after destroying the session on RiskActionRevokeSession (default 401 Unauthorized).
	OnRevoke func(w http.ResponseWriter, r *http.Request, decision SessionRiskDecision)
}

// ParseUserAgentFamily extracts a coarse browser/client family from a raw User-Agent string,
// tolerating benign minor version upgrades without false-positive drift.
func ParseUserAgentFamily(ua string) string {
	uaLower := strings.ToLower(strings.TrimSpace(ua))
	if uaLower == "" {
		return ""
	}
	switch {
	case strings.Contains(uaLower, "edg/") || strings.Contains(uaLower, "edgios/") || strings.Contains(uaLower, "edga/"):
		return "Edge"
	case strings.Contains(uaLower, "opr/") || strings.Contains(uaLower, "opera"):
		return "Opera"
	case strings.Contains(uaLower, "chrome/") || strings.Contains(uaLower, "crios/"):
		return "Chrome"
	case strings.Contains(uaLower, "firefox/") || strings.Contains(uaLower, "fxios/"):
		return "Firefox"
	case strings.Contains(uaLower, "safari/"):
		return "Safari"
	case strings.Contains(uaLower, "curl/"):
		return "curl"
	case strings.Contains(uaLower, "postmanruntime"):
		return "Postman"
	case strings.Contains(uaLower, "python-requests") || strings.Contains(uaLower, "python-urllib"):
		return "PythonHTTP"
	case strings.Contains(uaLower, "go-http-client"):
		return "GoHTTP"
	default:
		return "Other"
	}
}

// ParsePlatform extracts the coarse operating system / platform family from a raw User-Agent string.
func ParsePlatform(ua string) string {
	uaLower := strings.ToLower(strings.TrimSpace(ua))
	if uaLower == "" {
		return ""
	}
	switch {
	case strings.Contains(uaLower, "iphone") || strings.Contains(uaLower, "ipad") || strings.Contains(uaLower, "ios"):
		return "iOS"
	case strings.Contains(uaLower, "android"):
		return "Android"
	case strings.Contains(uaLower, "mac os") || strings.Contains(uaLower, "macintosh"):
		return "macOS"
	case strings.Contains(uaLower, "windows"):
		return "Windows"
	case strings.Contains(uaLower, "cros"):
		return "ChromeOS"
	case strings.Contains(uaLower, "linux"):
		return "Linux"
	default:
		return "Other"
	}
}

func normalizeSignals(sig SessionSignals) SessionSignals {
	sig.ClientIP = strings.TrimSpace(sig.ClientIP)
	sig.IPPrefix = strings.TrimSpace(sig.IPPrefix)
	if sig.IPPrefix == "" && sig.ClientIP != "" {
		sig.IPPrefix = ipSubnetPrefix(sig.ClientIP)
	}
	sig.UserAgent = strings.TrimSpace(sig.UserAgent)
	sig.UserAgentFamily = strings.TrimSpace(sig.UserAgentFamily)
	if sig.UserAgentFamily == "" && sig.UserAgent != "" {
		sig.UserAgentFamily = ParseUserAgentFamily(sig.UserAgent)
	}
	sig.Platform = strings.TrimSpace(sig.Platform)
	if sig.Platform == "" && sig.UserAgent != "" {
		sig.Platform = ParsePlatform(sig.UserAgent)
	}
	sig.DeviceID = strings.TrimSpace(sig.DeviceID)
	sig.AssuranceLevel = strings.TrimSpace(sig.AssuranceLevel)
	return sig
}

func assuranceRank(level string) (int, bool) {
	norm := strings.ToLower(strings.TrimSpace(level))
	switch norm {
	case "":
		return 0, false
	case "none", "unauthenticated", "anonymous", "aal0", "0":
		return 0, true
	case "aal1", "1", "low", "basic", "password", "single_factor":
		return 1, true
	case "aal2", "2", "medium", "mfa", "totp", "otp", "two_factor":
		return 2, true
	case "aal3", "3", "high", "passkey", "webauthn", "fido2", "hardware_key", "mtls":
		return 3, true
	default:
		if n, err := strconv.Atoi(norm); err == nil {
			return n, true
		}
		return 1, true
	}
}

// EvaluateSessionRisk evaluates mid-session signal drift and assurance downgrades using
// the default SessionAnomalyPolicy.
func EvaluateSessionRisk(prev, curr SessionSignals) SessionRiskDecision {
	var defaultPolicy SessionAnomalyPolicy
	return defaultPolicy.Evaluate(prev, curr)
}

// Evaluate compares baseline session signals prev against incoming request signals curr
// and returns a deterministic SessionRiskDecision.
func (p SessionAnomalyPolicy) Evaluate(prev, curr SessionSignals) SessionRiskDecision {
	prev = normalizeSignals(prev)
	curr = normalizeSignals(curr)

	var dec SessionRiskDecision
	dec.Action = RiskActionAllow

	if prev.IPPrefix != "" && curr.IPPrefix != "" && !strings.EqualFold(prev.IPPrefix, curr.IPPrefix) {
		dec.IPPrefixChanged = true
		dec.Score += 30
		dec.Reasons = append(dec.Reasons, "ip_prefix_drift")
	}
	if prev.UserAgentFamily != "" && curr.UserAgentFamily != "" && !strings.EqualFold(prev.UserAgentFamily, curr.UserAgentFamily) {
		dec.UAFamilyChanged = true
		dec.Score += 45
		dec.Reasons = append(dec.Reasons, "ua_family_drift")
	}
	if prev.Platform != "" && curr.Platform != "" && !strings.EqualFold(prev.Platform, curr.Platform) {
		dec.PlatformChanged = true
		dec.Score += 35
		dec.Reasons = append(dec.Reasons, "platform_drift")
	}
	if prev.DeviceID != "" && curr.DeviceID != "" && prev.DeviceID != curr.DeviceID {
		dec.DeviceIDChanged = true
		dec.Score += 90
		dec.Reasons = append(dec.Reasons, "device_id_mismatch")
	}
	if prevRank, prevOK := assuranceRank(prev.AssuranceLevel); prevOK {
		if currRank, currOK := assuranceRank(curr.AssuranceLevel); currOK && currRank < prevRank {
			dec.AssuranceDowngraded = true
			dec.Score += 60
			dec.Reasons = append(dec.Reasons, "assurance_downgrade")
		}
	}

	// Determine enforcement action from highest severity down
	if dec.DeviceIDChanged && !p.DisableRevokeOnDeviceIDDrift {
		dec.Action = RiskActionRevokeSession
		return dec
	}
	if dec.IPPrefixChanged && (dec.UAFamilyChanged || dec.PlatformChanged) {
		if !p.DisableRevokeOnIPAndUADrift {
			dec.Action = RiskActionRevokeSession
			return dec
		}
		dec.Action = RiskActionRequireStepUp
		return dec
	}
	if dec.AssuranceDowngraded {
		if p.RevokeOnAssuranceDowngrade || dec.IPPrefixChanged || dec.UAFamilyChanged {
			dec.Action = RiskActionRevokeSession
		} else {
			dec.Action = RiskActionRequireStepUp
		}
		return dec
	}
	if dec.UAFamilyChanged || dec.PlatformChanged {
		if !p.IgnoreSingleUADrift {
			dec.Action = RiskActionRequireStepUp
			return dec
		}
	}
	if dec.IPPrefixChanged && p.StepUpOnIPDrift {
		dec.Action = RiskActionRequireStepUp
		return dec
	}

	return dec
}

// BaselineSignals constructs the baseline SessionSignals bound to s at creation or device registration.
func (s *Session) BaselineSignals() SessionSignals {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMaterializedLocked()
	meta := resolveDeviceMetadata(s.data)
	ip := meta.LastIP
	if ip == "" {
		ip = s.data.ClientIP
	}
	return normalizeSignals(SessionSignals{
		ClientIP:        ip,
		UserAgent:       s.data.UserAgent,
		UserAgentFamily: meta.UserAgentFamily,
		Platform:        meta.Platform,
		DeviceID:        meta.DeviceID,
		AssuranceLevel:  meta.AssuranceLevel,
		ObservedAt:      s.data.LastActiveAt,
	})
}

// AnomalyGuardMiddleware evaluates live HTTP request signals against an authenticated
// session's baseline DeviceMetadata / client signals and enforces RiskActionAllow,
// RiskActionRequireStepUp, or RiskActionRevokeSession.
func (m *Manager) AnomalyGuardMiddleware(policy SessionAnomalyPolicy) func(http.Handler) http.Handler {
	assuranceHdr := strings.TrimSpace(policy.AssuranceHeader)
	if assuranceHdr == "" {
		assuranceHdr = "X-Session-Assurance"
	}
	deviceIDHdr := strings.TrimSpace(policy.DeviceIDHeader)
	if deviceIDHdr == "" {
		deviceIDHdr = "X-Device-ID"
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess := FromContext(r.Context())
			if sess == nil {
				var err error
				sess, err = m.LoadRequest(r)
				if err != nil {
					if errors.Is(err, ErrSessionEpochRevoked) {
						m.writeClearCookie(w)
						http.Error(w, "Unauthorized: session invalidated by security epoch", http.StatusUnauthorized)
						return
					}
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
					return
				}
				r = r.WithContext(WithSession(r.Context(), sess))
			}

			// Blank or unauthenticated sessions have no authenticated user session to guard
			if sess.IsNew() || sess.UserID() == "" {
				next.ServeHTTP(w, r)
				return
			}

			prev := sess.BaselineSignals()
			var curr SessionSignals
			if policy.SignalExtractor != nil {
				curr = policy.SignalExtractor(r, sess)
			} else {
				reqIP := m.extractClientIP(r)
				reqUA := strings.TrimSpace(r.UserAgent())
				reqAssurance := strings.TrimSpace(r.Header.Get(assuranceHdr))
				if reqAssurance == "" {
					reqAssurance = prev.AssuranceLevel
				}
				reqDevID := strings.TrimSpace(r.Header.Get(deviceIDHdr))
				curr = SessionSignals{
					ClientIP:       reqIP,
					UserAgent:      reqUA,
					DeviceID:       reqDevID,
					AssuranceLevel: reqAssurance,
					ObservedAt:     m.now(),
				}
			}

			decision := policy.Evaluate(prev, curr)
			switch decision.Action {
			case RiskActionAllow:
				next.ServeHTTP(w, r)
				return

			case RiskActionRequireStepUp:
				m.anomalyStepUpsTotal.Add(1)
				m.emit(r.Context(), Event{
					Kind:            EventAnomalyStepUp,
					SessionIDPrefix: redactIDPrefix(sess.ID()),
					UserID:          sess.UserID(),
					ClientIP:        curr.ClientIP,
					Err:             ErrRecentAuthRequired,
					At:              m.now(),
				})
				w.Header().Set("X-Session-Risk-Action", string(RiskActionRequireStepUp))
				if policy.OnStepUp != nil {
					policy.OnStepUp(w, r, sess, decision)
					return
				}
				http.Error(w, "Forbidden: step-up authentication required", http.StatusForbidden)
				return

			case RiskActionRevokeSession:
				sidPrefix := redactIDPrefix(sess.ID())
				uid := sess.UserID()
				m.anomalyRevokesTotal.Add(1)
				_ = sess.Destroy(r.Context())
				m.writeClearCookie(w)
				m.emit(r.Context(), Event{
					Kind:            EventAnomalyRevoked,
					SessionIDPrefix: sidPrefix,
					UserID:          uid,
					ClientIP:        curr.ClientIP,
					Err:             ErrSessionRevoked,
					At:              m.now(),
				})
				w.Header().Set("X-Session-Risk-Action", string(RiskActionRevokeSession))
				if policy.OnRevoke != nil {
					policy.OnRevoke(w, r, decision)
					return
				}
				http.Error(w, "Unauthorized: anomalous session activity revoked", http.StatusUnauthorized)
				return
			}
		})
	}
}
