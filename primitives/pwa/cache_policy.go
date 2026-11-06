package pwa

import (
	"fmt"
	"strings"
)

// CacheStrategy defines how the Service Worker handles matching GET requests.
type CacheStrategy string

const (
	// StrategyNetworkOnly always fetches from the network and never reads or writes Cache Storage.
	// This is the mandatory default for authentication, administration, security, and sensitive routes.
	StrategyNetworkOnly CacheStrategy = "network-only"

	// StrategyCacheFirst serves from Cache Storage when a fresh entry exists, falling back to network
	// and populating the cache on a valid 200 response. Suitable for immutable or versioned static assets.
	StrategyCacheFirst CacheStrategy = "cache-first"

	// StrategyNetworkFirst attempts a network fetch with a bounded timeout (NetworkTimeoutMS),
	// updating the cache on success and falling back to a cached entry (or offline fallback) on timeout/offline.
	// Suitable for HTML documents, enhanced partial navigations, and opt-in read-only API endpoints.
	StrategyNetworkFirst CacheStrategy = "network-first"

	// StrategyStaleWhileRevalidate returns a cached entry immediately if available while refreshing
	// the cache in the background. Suitable for non-critical static resources or public catalogs.
	StrategyStaleWhileRevalidate CacheStrategy = "stale-while-revalidate"
)

// ResourceClass distinguishes representations so full documents, SDSPA partial fragments,
// static assets, and JSON API responses never collide in Cache Storage or receive incompatible fallbacks.
type ResourceClass string

const (
	ResourceDocument ResourceClass = "document"
	ResourcePartial  ResourceClass = "partial"
	ResourceAsset    ResourceClass = "asset"
	ResourceAPI      ResourceClass = "api"
	ResourceAny      ResourceClass = "any"
)

// PrecacheEntry represents an explicitly allowlisted resource to be fetched and validated
// during Service Worker installation.
type PrecacheEntry struct {
	URL          string `json:"url"`
	Revision     string `json:"revision,omitempty"`
	ExpectedType string `json:"expected_type,omitempty"` // e.g. "text/html", "text/css", "application/javascript", "image/"
	Optional     bool   `json:"optional,omitempty"`      // If true, a fetch failure logs a warning without aborting SW install
}

// CacheRule defines a bounded caching policy for matching same-origin URL prefixes.
type CacheRule struct {
	Name             string        `json:"name"`
	PathPrefix       string        `json:"path_prefix"`
	ResourceClass    ResourceClass `json:"resource_class"`
	Strategy         CacheStrategy `json:"strategy"`
	NetworkTimeoutMS int           `json:"network_timeout_ms,omitempty"`
	MaxEntries       int           `json:"max_entries,omitempty"`
	MaxAgeSeconds    int           `json:"max_age_seconds,omitempty"`
	MaxResponseBytes int           `json:"max_response_bytes,omitempty"`
	IncludeQuery     bool          `json:"include_query,omitempty"`
	AllowPrivate     bool          `json:"allow_private,omitempty"` // Opt-in identity-scoped private caching
}

// CacheBudget defines global storage bounds enforced by the Service Worker across owned caches.
type CacheBudget struct {
	MaxTotalEntries       int `json:"max_total_entries"`
	MaxTotalBytes         int `json:"max_total_bytes"`
	DefaultMaxResponseB   int `json:"default_max_response_bytes"`
	MaxConcurrentPrefetch int `json:"max_concurrent_prefetch"`
}

// DefaultSensitiveExclusions returns path prefixes that are unconditionally defaulted to
// network-only unless overridden, protecting authentication, session, admin, and live streams.
func DefaultSensitiveExclusions() []string {
	return []string{
		"/login",
		"/logout",
		"/signin",
		"/signout",
		"/auth/",
		"/admin",
		"/account",
		"/security",
		"/webhooks/",
		"/api/webhooks/",
		"/_live",
		"/_sdspa/events",
		"/ws/",
		"/events/stream",
		"/metrics",
		"/healthz",
		"/livez",
		"/readyz",
	}
}

// DefaultCacheRules returns safe, bounded default caching rules for a typical RawGo application:
//   - Static assets (`/assets/`, `/_pwa/icons/`, `/_pwa/client.`): Stale-While-Revalidate / Cache-First
//   - Sensitive routes: Network-Only
//   - Partial SDSPA navigations: Network-First (2500ms timeout, composite key with layout/outlets/version/epoch)
//   - Full HTML document navigations: Network-First (3000ms timeout, offline.html fallback)
//   - API routes (`/api/`): Network-Only by default (never turns failed API requests into HTML fallbacks)
func DefaultCacheRules(basePath, endpointPrefix string) []CacheRule {
	normBase := normalizeBasePath(basePath)
	ep := strings.TrimRight(endpointPrefix, "/")
	assetsPrefix := "/assets/"
	if normBase != "/" {
		assetsPrefix = strings.TrimRight(normBase, "/") + "/assets/"
	}
	apiPrefix := "/api/"
	if normBase != "/" {
		apiPrefix = strings.TrimRight(normBase, "/") + "/api/"
	}

	return []CacheRule{
		{
			Name:             "pwa-runtime-assets",
			PathPrefix:       ep + "/icons/",
			ResourceClass:    ResourceAsset,
			Strategy:         StrategyCacheFirst,
			MaxEntries:       16,
			MaxAgeSeconds:    86400 * 30,
			MaxResponseBytes: 512 * 1024,
		},
		{
			Name:             "static-assets",
			PathPrefix:       assetsPrefix,
			ResourceClass:    ResourceAsset,
			Strategy:         StrategyStaleWhileRevalidate,
			MaxEntries:       64,
			MaxAgeSeconds:    86400 * 7,
			MaxResponseBytes: 1024 * 1024,
			IncludeQuery:     true,
		},
		{
			Name:          "api-default-network-only",
			PathPrefix:    apiPrefix,
			ResourceClass: ResourceAPI,
			Strategy:      StrategyNetworkOnly,
		},
		{
			Name:             "sdspa-partial-navigation",
			PathPrefix:       normBase,
			ResourceClass:    ResourcePartial,
			Strategy:         StrategyNetworkFirst,
			NetworkTimeoutMS: 2500,
			MaxEntries:       30,
			MaxAgeSeconds:    3600,
			MaxResponseBytes: 256 * 1024,
			IncludeQuery:     true,
		},
		{
			Name:             "html-document-navigation",
			PathPrefix:       normBase,
			ResourceClass:    ResourceDocument,
			Strategy:         StrategyNetworkFirst,
			NetworkTimeoutMS: 3000,
			MaxEntries:       25,
			MaxAgeSeconds:    3600,
			MaxResponseBytes: 512 * 1024,
			IncludeQuery:     true,
		},
	}
}

// ValidateAndNormalizeCacheRules validates user-supplied CacheRules and applies safe bounds.
func ValidateAndNormalizeCacheRules(rules []CacheRule, scopePath string) ([]CacheRule, error) {
	out := make([]CacheRule, 0, len(rules))
	seen := make(map[string]bool, len(rules))
	for i, r := range rules {
		r.Name = strings.TrimSpace(r.Name)
		if r.Name == "" {
			r.Name = fmt.Sprintf("rule-%d", i+1)
		}
		if containsControlChars(r.Name) {
			return nil, fmt.Errorf("%w: rule %q contains control characters", ErrInvalidCacheRule, r.Name)
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("%w: duplicate cache rule name %q", ErrInvalidCacheRule, r.Name)
		}
		seen[r.Name] = true

		cleanPrefix, err := validateSameOriginPath(r.PathPrefix)
		if err != nil {
			return nil, fmt.Errorf("%w: rule %q invalid path_prefix %q: %v", ErrInvalidCacheRule, r.Name, r.PathPrefix, err)
		}
		if !isPathWithinScope(cleanPrefix, scopePath) && !strings.HasPrefix(cleanPrefix, "/assets") {
			return nil, fmt.Errorf("%w: rule %q path_prefix %q is outside service worker scope %q", ErrInvalidCacheRule, r.Name, r.PathPrefix, scopePath)
		}
		r.PathPrefix = cleanPrefix

		switch r.Strategy {
		case StrategyNetworkOnly, StrategyCacheFirst, StrategyNetworkFirst, StrategyStaleWhileRevalidate:
		default:
			return nil, fmt.Errorf("%w: rule %q unsupported strategy %q", ErrInvalidCacheRule, r.Name, r.Strategy)
		}

		if r.ResourceClass == "" {
			r.ResourceClass = ResourceAny
		}
		switch r.ResourceClass {
		case ResourceDocument, ResourcePartial, ResourceAsset, ResourceAPI, ResourceAny:
		default:
			return nil, fmt.Errorf("%w: rule %q unsupported resource_class %q", ErrInvalidCacheRule, r.Name, r.ResourceClass)
		}

		if r.Strategy == StrategyNetworkFirst && r.NetworkTimeoutMS <= 0 {
			r.NetworkTimeoutMS = 3000
		}
		if r.Strategy != StrategyNetworkOnly {
			if r.MaxEntries <= 0 {
				r.MaxEntries = 32
			}
			if r.MaxAgeSeconds <= 0 {
				r.MaxAgeSeconds = 3600
			}
			if r.MaxResponseBytes <= 0 {
				r.MaxResponseBytes = 512 * 1024
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// NormalizeCacheBudget applies safe defaults for global cache storage limits.
func NormalizeCacheBudget(b CacheBudget) CacheBudget {
	if b.MaxTotalEntries <= 0 {
		b.MaxTotalEntries = 200
	}
	if b.MaxTotalBytes <= 0 {
		b.MaxTotalBytes = 16 * 1024 * 1024 // 16 MiB
	}
	if b.DefaultMaxResponseB <= 0 {
		b.DefaultMaxResponseB = 512 * 1024 // 512 KiB
	}
	if b.MaxConcurrentPrefetch <= 0 {
		b.MaxConcurrentPrefetch = 4
	}
	return b
}

// ValidatePrecacheEntries validates the explicit precache allowlist and ensures sensitive routes are never precached.
func ValidatePrecacheEntries(entries []PrecacheEntry, exclusions ...string) ([]PrecacheEntry, error) {
	out := make([]PrecacheEntry, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for i, e := range entries {
		p, err := validateSameOriginPath(e.URL)
		if err != nil {
			return nil, fmt.Errorf("precache[%d] invalid url %q: %w", i, e.URL, err)
		}
		lowerP := strings.ToLower(p)
		for _, ex := range exclusions {
			cleanEx := strings.ToLower(strings.TrimSpace(ex))
			if cleanEx != "" && (lowerP == cleanEx || strings.HasPrefix(lowerP, cleanEx)) {
				return nil, fmt.Errorf("precache[%d] url %q matches sensitive exclusion %q", i, e.URL, ex)
			}
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		e.URL = p
		e.Revision = strings.TrimSpace(e.Revision)
		e.ExpectedType = strings.TrimSpace(e.ExpectedType)
		out = append(out, e)
	}
	return out, nil
}
