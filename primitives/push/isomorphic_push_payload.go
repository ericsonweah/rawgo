package push

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var (
	browserPushIDRe         = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	ambiguousPathEncodingRe = regexp.MustCompile(`(?i)%(?:2e|2f|5c|25)`)
	validHexEscapeRe        = regexp.MustCompile(`(?i)^%[0-9a-f]{2}$`)
)

// BrowserNotificationPayload is the strict flat notification payload contract consumed by
// frontend/push/payload.js (`decodeNotificationPayload` and `validatePayload`).
// It intentionally contains only the 5 keys: `v`, `id`, `title`, `body`, and `url`.
type BrowserNotificationPayload struct {
	V     int    `json:"v"`
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
}

// NewBrowserNotificationPayload constructs a v1 BrowserNotificationPayload.
func NewBrowserNotificationPayload(id, title, body, targetURL string) BrowserNotificationPayload {
	return BrowserNotificationPayload{
		V:     1,
		ID:    strings.TrimSpace(id),
		Title: title,
		Body:  body,
		URL:   strings.TrimSpace(targetURL),
	}
}

// Validate enforces the exact security and byte-budget invariants of frontend/push/payload.js.
func (p BrowserNotificationPayload) Validate(applicationOrigin string, allowedPathPrefixes []string) error {
	if p.V != 1 {
		return fmt.Errorf("push: payload version must be 1, got %d", p.V)
	}
	if !browserPushIDRe.MatchString(p.ID) {
		return fmt.Errorf("push: invalid notification id %q", p.ID)
	}
	if len(p.Title) < 1 || len(p.Title) > 256 {
		return fmt.Errorf("push: title must be 1..256 UTF-8 bytes")
	}
	for i := 0; i < len(p.Title); i++ {
		b := p.Title[i]
		if b <= 0x1f || b == 0x7f {
			return fmt.Errorf("push: title contains control character")
		}
	}
	if len(p.Body) > 2048 {
		return fmt.Errorf("push: body exceeds 2048 UTF-8 bytes")
	}
	for i := 0; i < len(p.Body); i++ {
		b := p.Body[i]
		if (b <= 0x08) || b == 0x0b || b == 0x0c || (b >= 0x0e && b <= 0x1f) || b == 0x7f {
			return fmt.Errorf("push: body contains disallowed control character")
		}
	}

	origURL, err := url.Parse(strings.TrimSpace(applicationOrigin))
	if err != nil || origURL.Scheme == "" || origURL.Host == "" {
		return fmt.Errorf("push: invalid applicationOrigin %q", applicationOrigin)
	}
	if origURL.Scheme != "https" && origURL.Scheme != "http" {
		return fmt.Errorf("push: unsupported applicationOrigin scheme %q", origURL.Scheme)
	}
	hostOnly := origURL.Hostname()
	if origURL.Scheme == "http" && hostOnly != "localhost" && hostOnly != "127.0.0.1" && hostOnly != "::1" {
		return fmt.Errorf("push: http applicationOrigin is only allowed for loopback hosts")
	}
	if len(allowedPathPrefixes) < 1 || len(allowedPathPrefixes) > 32 {
		return fmt.Errorf("push: allowedPathPrefixes must contain 1..32 prefixes")
	}

	normPrefixes := make([]string, 0, len(allowedPathPrefixes))
	for _, pfx := range allowedPathPrefixes {
		if len(pfx) == 0 || len(pfx) > 1024 || !strings.HasPrefix(pfx, "/") || strings.HasPrefix(pfx, "//") {
			return fmt.Errorf("push: invalid allowedPathPrefix %q", pfx)
		}
		if pfx == "/" {
			normPrefixes = append(normPrefixes, "/")
		} else {
			normPrefixes = append(normPrefixes, strings.TrimRight(pfx, "/"))
		}
	}

	if len(p.URL) == 0 || len(p.URL) > 2048 || !strings.HasPrefix(p.URL, "/") || strings.HasPrefix(p.URL, "//") {
		return fmt.Errorf("push: invalid notification url %q", p.URL)
	}
	if strings.ContainsAny(p.URL, "\\#") {
		return fmt.Errorf("push: notification url must not contain backslashes or fragments")
	}
	for i := 0; i < len(p.URL); i++ {
		b := p.URL[i]
		if b <= 0x20 || b == 0x7f {
			return fmt.Errorf("push: notification url contains control or whitespace characters")
		}
		if b == '%' {
			if i+3 > len(p.URL) || !validHexEscapeRe.MatchString(p.URL[i:i+3]) {
				return fmt.Errorf("push: notification url contains malformed percent escape")
			}
		}
	}
	pathname := p.URL
	if qIdx := strings.IndexByte(pathname, '?'); qIdx >= 0 {
		pathname = pathname[:qIdx]
	}
	if ambiguousPathEncodingRe.MatchString(pathname) {
		return fmt.Errorf("push: notification url contains ambiguous encoded path separator or dot")
	}
	parsedTarget, err := origURL.Parse(p.URL)
	if err != nil || parsedTarget.Host != origURL.Host || parsedTarget.Path != pathname {
		return fmt.Errorf("push: notification url failed canonical path resolution")
	}

	matched := false
	for _, pfx := range normPrefixes {
		if pfx == "/" || parsedTarget.Path == pfx || strings.HasPrefix(parsedTarget.Path, pfx+"/") {
			matched = true
			break
		}
	}
	if !matched {
		return fmt.Errorf("push: notification url %q is outside allowedPathPrefixes", p.URL)
	}
	return nil
}

// MarshalFlatJSON serializes the BrowserNotificationPayload into a flat JSON byte slice
// within the 3,993-byte Web Push plaintext budget enforced by frontend/push/payload.js.
func (p BrowserNotificationPayload) MarshalFlatJSON() ([]byte, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if len(raw) < 1 || len(raw) > 3993 {
		return nil, fmt.Errorf("push: serialized payload length %d outside 1..3993 bytes", len(raw))
	}
	return raw, nil
}

// UncompressedPublicKeyBytes returns a copy of the 65-byte uncompressed P-256 public key
// (0x04 || X || Y) required by `subscribePush` and `assertPushSubscriptionBinding` in frontend/push/index.js.
func (k *VAPIDKey) UncompressedPublicKeyBytes() []byte {
	if k == nil || len(k.pubBytes) == 0 {
		return nil
	}
	out := make([]byte, len(k.pubBytes))
	copy(out, k.pubBytes)
	return out
}
