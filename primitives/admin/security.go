package admin

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// CSRFManager issues and verifies stateless HMAC-SHA256 tokens bound to (principalID, tenantID, timestamp).
type CSRFManager struct {
	secret []byte
	ttl    time.Duration
	nowFn  func() time.Time
}

// NewCSRFManager creates a CSRFManager with a 32-byte key (generated via crypto/rand if secret is empty).
func NewCSRFManager(secret []byte, ttl time.Duration) *CSRFManager {
	key := make([]byte, len(secret))
	copy(key, secret)
	if len(key) < 16 {
		key = make([]byte, 32)
		_, _ = rand.Read(key)
	}
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	return &CSRFManager{
		secret: key,
		ttl:    ttl,
		nowFn:  func() time.Time { return time.Now().UTC() },
	}
}

// Issue returns a signed token `<unixSec>.<nonceHex>.<hmacHex>` bound to principal p.
func (m *CSRFManager) Issue(p *Principal) string {
	var uid, tid string
	if p != nil {
		uid = p.ID
		tid = p.TenantID
	}
	ts := strconv.FormatInt(m.nowFn().Unix(), 10)
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	nonceHex := hex.EncodeToString(nonce[:])
	sig := m.computeMAC(uid, tid, ts, nonceHex)
	return ts + "." + nonceHex + "." + hex.EncodeToString(sig)
}

// Verify checks token authenticity, principal binding, and expiration in constant time.
func (m *CSRFManager) Verify(p *Principal, token string) bool {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return false
	}
	unixSec, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return false
	}
	issuedAt := time.Unix(unixSec, 0).UTC()
	now := m.nowFn()
	if now.Sub(issuedAt) > m.ttl || issuedAt.Sub(now) > 5*time.Minute {
		return false
	}
	gotSig, err := hex.DecodeString(parts[2])
	if err != nil {
		return false
	}
	var uid, tid string
	if p != nil {
		uid = p.ID
		tid = p.TenantID
	}
	wantSig := m.computeMAC(uid, tid, parts[0], parts[1])
	return hmac.Equal(gotSig, wantSig)
}

func (m *CSRFManager) computeMAC(uid, tid, ts, nonce string) []byte {
	mac := hmac.New(sha256.New, m.secret)
	_, _ = fmt.Fprintf(mac, "rawgo-admin-csrf-v1|%s|%s|%s|%s", uid, tid, ts, nonce)
	return mac.Sum(nil)
}

func applyAdminSecurityHeaders(w http.ResponseWriter, assetPrefix string, isAsset bool) {
	h := w.Header()
	if h.Get("X-Content-Type-Options") == "" {
		h.Set("X-Content-Type-Options", "nosniff")
	}
	if h.Get("X-Frame-Options") == "" {
		h.Set("X-Frame-Options", "DENY")
	}
	if h.Get("Referrer-Policy") == "" {
		h.Set("Referrer-Policy", "same-origin")
	}
	if h.Get("Content-Security-Policy") == "" {
		h.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'")
	}
	if isAsset {
		if h.Get("Cache-Control") == "" {
			h.Set("Cache-Control", "public, max-age=3600")
		}
	} else {
		h.Set("Cache-Control", "no-store")
	}
	_ = assetPrefix
}
