package iam

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrJITInvalidSpec indicates a malformed JIT privilege elevation request.
	ErrJITInvalidSpec = errors.New("iam: invalid JIT grant specification")
	// ErrJITSelfApprovalForbidden indicates an initiator attempted to approve their own non-break-glass JIT grant.
	ErrJITSelfApprovalForbidden = errors.New("iam: initiator cannot self-approve a peer-reviewed JIT grant")
	// ErrJITTokenInvalid indicates signature mismatch, malformed payload, revocation, or TTL expiration.
	ErrJITTokenInvalid = errors.New("iam: JIT capability token invalid, revoked, or expired")
)

// JITGrantSpec describes a time-boxed Just-In-Time privilege elevation or emergency break-glass request.
type JITGrantSpec struct {
	GrantID             string        `json:"grant_id"`
	OrgID               string        `json:"org_id"`
	EnvironmentID       string        `json:"environment_id,omitempty"` // "" or "*" means org-wide scope
	SubjectUserID       string        `json:"subject_user_id"`
	SubjectEmail        string        `json:"subject_email"`
	ElevatedRole        string        `json:"elevated_role"` // "operator" or "admin"
	TicketRef           string        `json:"ticket_ref"`
	Justification       string        `json:"justification"`
	TTL                 time.Duration `json:"ttl"`
	BreakGlass          bool          `json:"break_glass"`
	RequirePeerApproval bool          `json:"require_peer_approval"`
}

// JITSignedLease represents a pending, active, expired, or revoked JIT privilege lease and its HMAC-SHA256 token.
type JITSignedLease struct {
	GrantID        string     `json:"grant_id"`
	OrgID          string     `json:"org_id"`
	EnvironmentID  string     `json:"environment_id"`
	SubjectUserID  string     `json:"subject_user_id"`
	SubjectEmail   string     `json:"subject_email"`
	ElevatedRole   string     `json:"elevated_role"`
	TicketRef      string     `json:"ticket_ref"`
	Justification  string     `json:"justification"`
	TTLSeconds     int        `json:"ttl_seconds"`
	Status         string     `json:"status"` // "pending_approval", "active", "revoked", "expired"
	BreakGlass     bool       `json:"break_glass"`
	ApproverUserID string     `json:"approver_user_id,omitempty"`
	RequestedAt    time.Time  `json:"requested_at"`
	IssuedAt       time.Time  `json:"issued_at,omitempty"`
	ExpiresAt      time.Time  `json:"expires_at,omitempty"`
	RevokedAt      *time.Time `json:"revoked_at,omitempty"`
	Token          string     `json:"token,omitempty"`
	TokenSHA256    string     `json:"token_sha256,omitempty"`
}

type jitTokenClaims struct {
	GrantID        string `json:"gid"`
	OrgID          string `json:"org"`
	EnvironmentID  string `json:"env"`
	SubjectUserID  string `json:"sub"`
	ElevatedRole   string `json:"role"`
	ApproverUserID string `json:"apr"`
	BreakGlass     bool   `json:"bg,omitempty"`
	IssuedAtUnix   int64  `json:"iat"`
	ExpiresAtUnix  int64  `json:"exp"`
}

// NewJITGrant validates spec and initializes a JIT privilege grant in pending_approval state
// (or immediately mints an active break-glass lease when BreakGlass || !RequirePeerApproval).
func NewJITGrant(spec JITGrantSpec, signingSecret []byte, now time.Time) (JITSignedLease, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()

	orgID := strings.TrimSpace(spec.OrgID)
	subID := strings.TrimSpace(spec.SubjectUserID)
	role := strings.ToLower(strings.TrimSpace(spec.ElevatedRole))
	just := strings.TrimSpace(spec.Justification)
	ticket := strings.TrimSpace(spec.TicketRef)
	if orgID == "" || subID == "" {
		return JITSignedLease{}, fmt.Errorf("%w: org_id and subject_user_id are required", ErrJITInvalidSpec)
	}
	if role != "operator" && role != "admin" {
		return JITSignedLease{}, fmt.Errorf("%w: elevated_role must be operator or admin, got %q", ErrJITInvalidSpec, role)
	}
	if len(just) < 12 {
		return JITSignedLease{}, fmt.Errorf("%w: justification must be at least 12 characters", ErrJITInvalidSpec)
	}
	if ticket == "" {
		ticket = "OPS-ADHOC"
	}
	ttl := spec.TTL
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	if ttl < time.Minute || ttl > 24*time.Hour {
		return JITSignedLease{}, fmt.Errorf("%w: TTL must be between 1m and 24h", ErrJITInvalidSpec)
	}
	grantID := strings.TrimSpace(spec.GrantID)
	if grantID == "" {
		grantID = randomID("jit")
	}
	envID := strings.TrimSpace(spec.EnvironmentID)
	if envID == "" {
		envID = "*"
	}

	lease := JITSignedLease{
		GrantID:       grantID,
		OrgID:         orgID,
		EnvironmentID: envID,
		SubjectUserID: subID,
		SubjectEmail:  strings.TrimSpace(spec.SubjectEmail),
		ElevatedRole:  role,
		TicketRef:     ticket,
		Justification: just,
		TTLSeconds:    int(ttl.Seconds()),
		Status:        "pending_approval",
		BreakGlass:    spec.BreakGlass,
		RequestedAt:   now,
	}

	if spec.BreakGlass || !spec.RequirePeerApproval {
		return ApproveAndMintJITLease(lease, subID, signingSecret, now)
	}
	return lease, nil
}

// ApproveAndMintJITLease enforces non-initiator peer review (unless BreakGlass is set) and signs an
// HMAC-SHA256 ephemeral capability token (`rjit.<payload>.<sig>`).
func ApproveAndMintJITLease(lease JITSignedLease, approverUserID string, signingSecret []byte, now time.Time) (JITSignedLease, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	approver := strings.TrimSpace(approverUserID)
	if approver == "" {
		return JITSignedLease{}, fmt.Errorf("%w: approver_user_id is required", ErrJITInvalidSpec)
	}
	if !lease.BreakGlass && approver == lease.SubjectUserID {
		return JITSignedLease{}, ErrJITSelfApprovalForbidden
	}
	if len(signingSecret) < 16 {
		return JITSignedLease{}, fmt.Errorf("%w: signingSecret must be >= 16 bytes", ErrJITInvalidSpec)
	}
	if lease.Status == "revoked" {
		return JITSignedLease{}, ErrJITTokenInvalid
	}

	ttl := time.Duration(max(60, lease.TTLSeconds)) * time.Second
	exp := now.Add(ttl)

	claims := jitTokenClaims{
		GrantID:        lease.GrantID,
		OrgID:          lease.OrgID,
		EnvironmentID:  lease.EnvironmentID,
		SubjectUserID:  lease.SubjectUserID,
		ElevatedRole:   lease.ElevatedRole,
		ApproverUserID: approver,
		BreakGlass:     lease.BreakGlass,
		IssuedAtUnix:   now.Unix(),
		ExpiresAtUnix:  exp.Unix(),
	}
	rawClaims, err := json.Marshal(claims)
	if err != nil {
		return JITSignedLease{}, err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(rawClaims)
	mac := hmac.New(sha256.New, signingSecret)
	_, _ = mac.Write([]byte("rawgo.jit.v1." + payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	tok := "rjit." + payloadB64 + "." + sigB64
	sum := sha256.Sum256([]byte(tok))

	lease.Status = "active"
	lease.ApproverUserID = approver
	lease.IssuedAt = now
	lease.ExpiresAt = exp
	lease.Token = tok
	lease.TokenSHA256 = hex.EncodeToString(sum[:])
	return lease, nil
}

// VerifyJITCapabilityToken verifies signature authenticity, TTL window, and revocation status in constant time.
func VerifyJITCapabilityToken(token string, signingSecret []byte, revokedGrantIDs map[string]bool, now time.Time) (JITSignedLease, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	if len(signingSecret) < 16 {
		return JITSignedLease{}, ErrJITTokenInvalid
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[0] != "rjit" {
		return JITSignedLease{}, ErrJITTokenInvalid
	}
	mac := hmac.New(sha256.New, signingSecret)
	_, _ = mac.Write([]byte("rawgo.jit.v1." + parts[1]))
	expectedSig := mac.Sum(nil)
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(gotSig, expectedSig) {
		return JITSignedLease{}, ErrJITTokenInvalid
	}
	rawClaims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return JITSignedLease{}, ErrJITTokenInvalid
	}
	var claims jitTokenClaims
	if err := json.Unmarshal(rawClaims, &claims); err != nil {
		return JITSignedLease{}, ErrJITTokenInvalid
	}
	if claims.GrantID == "" || claims.OrgID == "" || claims.SubjectUserID == "" {
		return JITSignedLease{}, ErrJITTokenInvalid
	}
	if revokedGrantIDs != nil && revokedGrantIDs[claims.GrantID] {
		return JITSignedLease{}, ErrJITTokenInvalid
	}
	exp := time.Unix(claims.ExpiresAtUnix, 0).UTC()
	iat := time.Unix(claims.IssuedAtUnix, 0).UTC()
	if !now.Before(exp) {
		return JITSignedLease{}, ErrJITTokenInvalid
	}
	sum := sha256.Sum256([]byte(token))
	return JITSignedLease{
		GrantID:        claims.GrantID,
		OrgID:          claims.OrgID,
		EnvironmentID:  claims.EnvironmentID,
		SubjectUserID:  claims.SubjectUserID,
		ElevatedRole:   claims.ElevatedRole,
		Status:         "active",
		BreakGlass:     claims.BreakGlass,
		ApproverUserID: claims.ApproverUserID,
		IssuedAt:       iat,
		ExpiresAt:      exp,
		TTLSeconds:     int(exp.Sub(iat).Seconds()),
		TokenSHA256:    hex.EncodeToString(sum[:]),
	}, nil
}
