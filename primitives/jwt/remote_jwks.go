package jwt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Default configuration bounds for RemoteJWKSSource.
const (
	DefaultRemoteJWKSTimeout     = 5 * time.Second
	DefaultRemoteJWKSMaxBytes    = 256 * 1024 // 256 KiB
	DefaultRemoteJWKSCacheTTL    = 15 * time.Minute
	DefaultRemoteJWKSMinCooldown = 30 * time.Second
)

// RemoteJWKSConfig configures an explicitly bounded, rate-limited remote JWKS
// verification key source.
type RemoteJWKSConfig struct {
	// URL is the remote JWKS endpoint URL. Must be "https://" unless
	// AllowInsecureHTTP is explicitly set to true.
	URL string

	// AllowedHosts restricts the hostnames (or host:port) permitted for the
	// JWKS endpoint. Defaults to the exact host of URL.
	AllowedHosts []string

	// AllowInsecureHTTP permits "http://" URLs (intended only for local loopback tests).
	AllowInsecureHTTP bool

	// AllowRedirects permits HTTP 3xx redirects when true (restricted to
	// AllowedHosts and allowed scheme). Defaults to false (all redirects blocked).
	AllowRedirects bool

	// RequestTimeout bounds each HTTP fetch if the caller's context has no
	// earlier deadline. Defaults to 5 seconds.
	RequestTimeout time.Duration

	// MaxResponseBytes bounds the maximum JWKS HTTP response body size.
	// Defaults to 256 KiB.
	MaxResponseBytes int64

	// CacheTTL specifies how long a fetched JWKS remains fresh before a scheduled
	// refresh. Defaults to 15 minutes.
	CacheTTL time.Duration

	// MinRefreshInterval specifies the minimum cooldown duration between network
	// fetches triggered by unknown-"kid" cache misses. This prevents attackers
	// from triggering outbound HTTP floods using random "kid" headers.
	// Defaults to 30 seconds.
	MinRefreshInterval time.Duration

	// HTTPClient is an optional base HTTP client whose Transport will be used.
	HTTPClient *http.Client

	// Now is an optional clock function for deterministic testing.
	Now func() time.Time
}

// RemoteJWKSStats reports operational counters for a RemoteJWKSSource.
type RemoteJWKSStats struct {
	Fetches           uint64
	CacheHits         uint64
	RateLimitedMisses uint64
	LastFetchTime     time.Time
	KeyCount          int
}

// RemoteJWKSSource is a concurrency-safe, cached, rate-limited KeySource that
// fetches public verification keys from an RFC 7517 JWKS HTTP endpoint on demand.
// It starts zero background goroutines and performs network I/O only when
// explicitly called.
type RemoteJWKSSource struct {
	cfg        RemoteJWKSConfig
	parsedURL  *url.URL
	client     *http.Client
	nowFn      func() time.Time
	fetchMu    sync.Mutex // Serializes outbound refreshes (singleflight behavior)
	mu         sync.RWMutex
	ring       *KeyRing
	fetchedAt  time.Time
	expiresAt  time.Time
	closed     bool
	fetches    atomic.Uint64
	cacheHits  atomic.Uint64
	rateLimits atomic.Uint64
}

// NewRemoteJWKSSource validates cfg and constructs a RemoteJWKSSource without
// starting background goroutines or opening network connections.
func NewRemoteJWKSSource(cfg RemoteJWKSConfig) (*RemoteJWKSSource, error) {
	rawURL := strings.TrimSpace(cfg.URL)
	if rawURL == "" {
		return nil, wrapError(ErrRemoteJWKSConfig, "URL is required")
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, wrapError(ErrRemoteJWKSConfig, "URL must be a valid absolute URL with scheme and host")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(scheme == "http" && cfg.AllowInsecureHTTP) {
		return nil, wrapError(ErrRemoteJWKSConfig, "remote JWKS URL must use https:// (or set AllowInsecureHTTP for local tests)")
	}
	if u.User != nil {
		return nil, wrapError(ErrRemoteJWKSConfig, "remote JWKS URL must not embed userinfo credentials")
	}

	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = DefaultRemoteJWKSTimeout
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = DefaultRemoteJWKSMaxBytes
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = DefaultRemoteJWKSCacheTTL
	}
	if cfg.MinRefreshInterval <= 0 {
		cfg.MinRefreshInterval = DefaultRemoteJWKSMinCooldown
	}
	if len(cfg.AllowedHosts) == 0 {
		cfg.AllowedHosts = []string{strings.ToLower(u.Host)}
	} else {
		normalized := make([]string, len(cfg.AllowedHosts))
		for i, h := range cfg.AllowedHosts {
			normalized[i] = strings.ToLower(strings.TrimSpace(h))
		}
		cfg.AllowedHosts = normalized
	}
	if !containsString(cfg.AllowedHosts, strings.ToLower(u.Host)) {
		return nil, wrapError(ErrRemoteJWKSConfig, fmt.Sprintf("URL host %q is not in AllowedHosts", u.Host))
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	var transport http.RoundTripper
	if cfg.HTTPClient != nil && cfg.HTTPClient.Transport != nil {
		transport = cfg.HTTPClient.Transport
	}

	allowedHosts := append([]string(nil), cfg.AllowedHosts...)
	allowInsecure := cfg.AllowInsecureHTTP
	allowRedirects := cfg.AllowRedirects

	client := &http.Client{
		Transport: transport,
		Timeout:   cfg.RequestTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !allowRedirects {
				return http.ErrUseLastResponse
			}
			if len(via) >= 3 {
				return errors.New("jwt: too many redirects")
			}
			rScheme := strings.ToLower(req.URL.Scheme)
			if rScheme != "https" && !(rScheme == "http" && allowInsecure) {
				return errors.New("jwt: redirect to disallowed scheme")
			}
			if !containsString(allowedHosts, strings.ToLower(req.URL.Host)) {
				return errors.New("jwt: redirect to disallowed host")
			}
			return nil
		},
	}

	return &RemoteJWKSSource{
		cfg:       cfg,
		parsedURL: u,
		client:    client,
		nowFn:     nowFn,
	}, nil
}

// Close marks the RemoteJWKSSource as closed and clears cached keys.
func (s *RemoteJWKSSource) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.ring = nil
	return nil
}

// Stats returns a snapshot of fetch and cache metrics.
func (s *RemoteJWKSSource) Stats() RemoteJWKSStats {
	if s == nil {
		return RemoteJWKSStats{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	keyCount := 0
	if s.ring != nil {
		s.ring.mu.RLock()
		keyCount = len(s.ring.byKID)
		s.ring.mu.RUnlock()
	}
	return RemoteJWKSStats{
		Fetches:           s.fetches.Load(),
		CacheHits:         s.cacheHits.Load(),
		RateLimitedMisses: s.rateLimits.Load(),
		LastFetchTime:     s.fetchedAt,
		KeyCount:          keyCount,
	}
}

// Refresh forces an immediate JWKS fetch and updates the cached KeyRing.
func (s *RemoteJWKSSource) Refresh(ctx context.Context) error {
	_, err := s.fetchSynchronized(ctx, true, "")
	return err
}

// ResolveVerificationKeys implements KeySource with caching, singleflight
// fetch coalescing, and unknown-kid refresh cooldown rate-limiting.
func (s *RemoteJWKSSource) ResolveVerificationKeys(ctx context.Context, hdr Header) ([]*Key, error) {
	if s == nil {
		return nil, ErrKeyNotFound
	}
	now := s.nowFn().UTC()

	s.mu.RLock()
	closed := s.closed
	ring := s.ring
	expiresAt := s.expiresAt
	fetchedAt := s.fetchedAt
	s.mu.RUnlock()

	if closed {
		return nil, wrapError(ErrRemoteJWKSFetchFailed, "RemoteJWKSSource is closed")
	}

	// Fast path: cache is populated and not expired.
	if ring != nil && now.Before(expiresAt) {
		if keys, err := ring.ResolveVerificationKeys(ctx, hdr); err == nil && len(keys) > 0 {
			s.cacheHits.Add(1)
			return keys, nil
		}
		// Cache miss for a specific KID: check if we are within the refresh cooldown window.
		if hdr.KID != "" && now.Sub(fetchedAt) < s.cfg.MinRefreshInterval {
			s.rateLimits.Add(1)
			return nil, wrapError(ErrRemoteJWKSRateLimited, fmt.Sprintf("unknown kid %q during refresh cooldown", hdr.KID))
		}
	}

	// Slow path: serialize outbound fetch via fetchMu (singleflight).
	refreshedRing, err := s.fetchSynchronized(ctx, false, hdr.KID)
	if err != nil {
		return nil, err
	}
	return refreshedRing.ResolveVerificationKeys(ctx, hdr)
}

func (s *RemoteJWKSSource) fetchSynchronized(ctx context.Context, force bool, missingKID string) (*KeyRing, error) {
	s.fetchMu.Lock()
	defer s.fetchMu.Unlock()

	now := s.nowFn().UTC()
	s.mu.RLock()
	closed := s.closed
	ring := s.ring
	expiresAt := s.expiresAt
	fetchedAt := s.fetchedAt
	s.mu.RUnlock()

	if closed {
		return nil, wrapError(ErrRemoteJWKSFetchFailed, "RemoteJWKSSource is closed")
	}

	if !force && ring != nil && now.Before(expiresAt) {
		// Another concurrent caller may have already refreshed the cache while we waited on fetchMu.
		if missingKID == "" {
			s.cacheHits.Add(1)
			return ring, nil
		}
		if _, ok := ring.Lookup(missingKID); ok {
			s.cacheHits.Add(1)
			return ring, nil
		}
		if now.Sub(fetchedAt) < s.cfg.MinRefreshInterval {
			s.rateLimits.Add(1)
			return nil, wrapError(ErrRemoteJWKSRateLimited, fmt.Sprintf("unknown kid %q during refresh cooldown", missingKID))
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, s.parsedURL.String(), nil)
	if err != nil {
		return nil, wrapError(ErrRemoteJWKSFetchFailed, err.Error())
	}
	req.Header.Set("Accept", "application/jwk-set+json, application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, wrapError(ErrRemoteJWKSFetchFailed, err.Error())
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, wrapError(ErrRemoteJWKSFetchFailed, fmt.Sprintf("unexpected HTTP status %d", resp.StatusCode))
	}

	limitedReader := io.LimitReader(resp.Body, s.cfg.MaxResponseBytes+1)
	body, err := io.ReadAll(limitedReader)
	if err != nil {
		return nil, wrapError(ErrRemoteJWKSFetchFailed, err.Error())
	}
	if int64(len(body)) > s.cfg.MaxResponseBytes {
		return nil, wrapError(ErrTokenTooLarge, fmt.Sprintf("remote JWKS response exceeds %d bytes", s.cfg.MaxResponseBytes))
	}

	newRing := &KeyRing{byKID: make(map[string]*Key)}
	if _, err := newRing.ImportJWKS(body); err != nil {
		return nil, wrapError(ErrRemoteJWKSFetchFailed, err.Error())
	}

	fetchDone := s.nowFn().UTC()
	s.mu.Lock()
	s.ring = newRing
	s.fetchedAt = fetchDone
	s.expiresAt = fetchDone.Add(s.cfg.CacheTTL)
	s.mu.Unlock()

	s.fetches.Add(1)
	return newRing, nil
}
