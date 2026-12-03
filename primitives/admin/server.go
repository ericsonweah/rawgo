package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SearchHit represents a unified result from global Admin Command Palette search.
type SearchHit struct {
	Kind     string `json:"kind"` // resource | record | content | media | nav
	ID       string `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	URL      string `json:"url"`
}

// SearchHook allows consumers (such as MVC's SQLite FTS5 or BM25 Search pack) to contribute global search hits.
type SearchHook func(ctx context.Context, principal *Principal, query string) ([]SearchHit, error)

// MediaUploadHook allows consumers (such as MVC's Image/Storage pack) to inspect or generate derivatives on upload.
type MediaUploadHook func(ctx context.Context, item *MediaItem, raw []byte) error

// Config configures a standalone *Panel instance.
type Config struct {
	BrandTitle                 string
	Prefix                     string // Defaults to "/admin"
	LoginURL                   string // Optional redirect target for unauthenticated HTML requests
	DataDir                    string // Optional directory for automatic FileDataStore / FileAuditSink / CMSState / LocalMediaStore
	Store                      DataStore
	Audit                      AuditSink
	Media                      MediaStore
	CMS                        *CMSState
	CMSBackend                 CMSBackend        // V2: Relational SQL CMS backend (SQLite/PostgreSQL/MySQL)
	ClusterReplicator          ClusterReplicator // V2: Multi-node linearizable consensus replicator (e.g., Raft)
	Collab                     CollabEngine      // V2: Real-time collaborative editing session engine (e.g., CRDT)
	Authenticator              Authenticator
	Authorizer                 Authorizer
	AllowUnauthenticated       bool // Defaults to false (fail-closed authentication required)
	DisableMandatoryAudit      bool // Defaults to false (fail-closed mandatory audit required)
	DisableCMS                 bool // Defaults to false (CMS & Publishing Studio enabled)
	CSRFSecret                 []byte
	CSRFTTL                    time.Duration
	DisableCSRF                bool
	CSRFExemptFunc             func(r *http.Request, p *Principal) bool
	MaxRequestBytes            int64 // Defaults to 4 MiB for JSON/form bodies
	MaxUploadBytes             int64 // Defaults to 16 MiB for media multipart bodies
	AllowedMediaMIMEs          []string
	MaxInFlightRequests        int // Defaults to 128 concurrent requests
	SiteURL                    string
	PublicDeliveryWithoutToken bool
	AllowLocalWebhooks         bool
	WebhookTransport           http.RoundTripper
	Locales                    []LocaleSpec
	Assistant                  EditorialAssistant
	SearchHooks                []SearchHook
	MediaUploadHooks           []MediaUploadHook
	ACFJSONDir                 string
	// StorageBridge plugs an external storage stack (e.g. RawGo MVC rawgo-fs, KMS vaults, WebDAV drives) into V9
	// storage profiles using driver "bridge" or "webdav". Native local/memory/cas/s3 drivers need no bridge.
	StorageBridge StorageBridge
	// ContinuityEdgeBridge optionally plugs snapshot attestation, an external edge-cache tier, and an
	// alternative line differ into V10 continuity, staging, and edge performance. Nil uses stdlib built-ins.
	ContinuityEdgeBridge ContinuityEdgeBridge
	// BookingBridge optionally connects V12 Booking, Appointments, Calendars & Events OS to payment, ledger,
	// PDF 1.7 ticket/invoice, WebRTC virtual room, and notification subsystems. Nil runs 100% standalone.
	BookingBridge BookingEcosystemBridge
	// V16 Dual-Persona Theming: Programmatic Admin white-labeling, public theme overrides, and mounted fs.FS themes.
	WhiteLabel             AdminWhiteLabelConfig
	AppThemeOverrides      ThemeAppOverrides
	RequireWCAGAAOnPublish bool
	BaseStylesheetProvider func() string
	CustomizerPreviewURL   string
}

// Panel is a self-contained, concurrent-safe Back-Office and Publishing Admin http.Handler.
type Panel struct {
	cfg             Config
	prefix          string
	store           DataStore
	audit           AuditSink
	media           MediaStore
	cms             *CMSState
	collab          CollabEngine
	assistant       EditorialAssistant
	csrf            *CSRFManager
	formLimiter     *formRateWindow
	uploads         *uploadSessionRegistry
	inFlightSem     chan struct{}
	maxReqBytes     int64
	maxUpBytes      int64
	seenVisitors    map[string]string
	seenVisitorsDay string

	mu            sync.RWMutex
	resources     map[string]ResourceSpec
	contentTypes  map[string]ContentTypeSpec
	taxonomies    map[string]TaxonomySpec
	fieldGroups   map[string]FieldGroupSpec
	optionsPages  map[string]OptionsPageSpec
	metaBoxes     map[string]MetaBoxSpec
	publicForms   map[string]PublicSubmissionFormSpec
	customBlocks  map[string]CustomBlockSpec
	patterns      map[string]BlockPatternSpec
	themes        map[string]ThemeSpec
	plugins       map[string]PluginSpec
	pluginOrder   []string
	locales       map[string]LocaleSpec
	activeThemeID string
	widgets       []WidgetSpec
	settings      map[string]SettingsGroup
	searchHooks   []SearchHook
	mediaHooks    []MediaUploadHook
	rtHub         *adminRealtimeHub
	v9            *v9StorageRuntime
	v10           *v10Runtime
	bookingMu     sync.Mutex

	// V10 staging sandbox views (set only on panels returned by StagingPanel).
	v10parent  *Panel
	v10envID   string
	v10envSlug string
	v10envName string

	// V16 Lock-free atomic compiled snapshots & change hooks (Dual-Persona Theming).
	appThemeOverrides   ThemeAppOverrides
	themeChangeHooks    []func(tenantID, themeID string)
	themeRevSeq         atomic.Uint64
	themeSnapshots      atomic.Pointer[map[string]*AdminThemeSnapshot]
	adminThemeSnapshots atomic.Pointer[map[string]*AdminBackofficeSnapshot]

	// V25 WP-Cron registered programmatic hook handlers.
	v25CronHooks map[string]registeredCronHook

	// V27 WordPress 6.5+ Block Bindings sources (`core/post-meta`, `core/post-data`, `rawgo/site-data`, + custom).
	blockBindingSources map[string]BlockBindingSourceSpec

	// V28 WordPress Block Variations (`query_loop`, `wp_accordion`, `wp_tabs`, etc.).
	blockVariations map[string]BlockVariationSpec

	// V29 Section Style Variations, Checksum Baselines, Block Hooks, and Plugin Block Templates.
	sectionStyleVariations map[string]SectionStyleVariation
	checksumBaselines      map[string]string
	blockHooks             map[string]BlockHookSpec
	pluginTemplates        map[string]PluginBlockTemplateSpec

	// V33 WebAuthn Passkeys, Pattern Categories, and 16-Shard Object Cache.
	patternCategories    map[string]BlockPatternCategorySpec
	v33ObjCacheOnce      sync.Once
	v33ObjCache          *v33ShardedObjectCache
	v33PasskeyReplayMu   sync.Mutex
	v33PasskeyUsedNonces map[string]int64

	// V36 Webmention Source Verifier & Custom Theme Style Variations.
	v36WebmentionVerifier   WebmentionSourceVerifier
	v36ThemeStyleVariations map[string]ThemeStyleVariationSpec

	// V37 Custom Post Statuses (`/wp/v2/statuses`).
	v37PostStatuses map[string]PostStatusSpec

	// V38 Custom Image Sizes, Registered REST Meta Schemas & WP-Cron Lease Locks.
	v38ImageSizes     map[string]ImageSizeSpec
	v38RegisteredMeta map[string]RegisteredMetaSpec
	v38CronMu         sync.Mutex
	v38CronLeases     map[string]CronLeaseState

	// V39 Block-Type Hooks (`hooked_block_types` filter + parsed operator hook cache) & REST Batch Policy.
	v39HookedTypesFilter HookedBlockTypesFilter
	v39HooksCacheMu      sync.Mutex
	v39HooksCache        map[string]v39HooksCacheEntry
	v39BatchPolicy       WPRESTBatchPolicy

	// V40 Interactivity API server state, REST rate limiting (atomic policy snapshot + sharded token buckets)
	// and the WordPress Abilities API registry.
	v40IAState           map[string]map[string]any
	v40IAConfig          map[string]map[string]any
	v40RateLimit         atomic.Pointer[restRateLimitRuntime]
	v40Limiter           restRateLimiter
	v40Abilities         map[string]AbilitySpec
	v40AbilityCats       map[string]AbilityCategorySpec
	v40CoreAbilitiesOnce sync.Once
}

// New constructs an explicit *Panel without starting background goroutines or opening sockets.
func New(cfg Config) (*Panel, error) {
	prefix := "/" + strings.Trim(strings.TrimSpace(cfg.Prefix), "/")
	if prefix == "/" {
		prefix = "/admin"
	}
	brand := strings.TrimSpace(cfg.BrandTitle)
	if brand == "" {
		brand = "RawGo Control Plane"
	}
	cfg.BrandTitle = brand
	cfg.Prefix = prefix

	maxReq := cfg.MaxRequestBytes
	if maxReq <= 0 {
		maxReq = 4 * 1024 * 1024
	}
	maxUp := cfg.MaxUploadBytes
	if maxUp <= 0 {
		maxUp = 16 * 1024 * 1024
	}
	maxInFlight := cfg.MaxInFlightRequests
	if maxInFlight <= 0 {
		maxInFlight = 128
	}

	dataDir := strings.TrimSpace(cfg.DataDir)
	store := cfg.Store
	if store == nil {
		if dataDir != "" {
			fs, err := NewFileDataStore(filepath.Join(dataDir, "resources.json"))
			if err != nil {
				return nil, err
			}
			store = fs
		} else {
			store = NewMemoryDataStore()
		}
	}

	audit := cfg.Audit
	if audit == nil {
		if dataDir != "" {
			fa, err := NewFileAuditSink(filepath.Join(dataDir, "audit.ndjson"), 4096)
			if err != nil {
				return nil, err
			}
			audit = fa
		} else {
			audit = NewMemoryAuditSink(2048)
		}
	}

	cmsState := cfg.CMS
	if cmsState == nil {
		var cmsPath string
		if dataDir != "" {
			cmsPath = filepath.Join(dataDir, "cms.json")
		}
		cs, err := NewCMSState(cmsPath)
		if err != nil {
			return nil, err
		}
		cmsState = cs
	}
	if cfg.CMSBackend != nil {
		cmsState.backend = cfg.CMSBackend
		if err := cfg.CMSBackend.LoadCMSState(context.Background(), cmsState); err != nil {
			return nil, err
		}
	}
	if cfg.ClusterReplicator != nil {
		cmsState.replicator = cfg.ClusterReplicator
	}

	collabEngine := cfg.Collab
	if collabEngine == nil {
		collabEngine = NewMemoryCollabEngine(2 * time.Minute)
	}

	mediaStore := cfg.Media
	mediaURLPrefix := prefix + "/api/media"
	if mediaStore == nil {
		if dataDir != "" {
			ms, err := NewLocalMediaStore(filepath.Join(dataDir, "media"), maxUp, cfg.AllowedMediaMIMEs, mediaURLPrefix)
			if err != nil {
				return nil, err
			}
			mediaStore = ms
		} else {
			mediaStore = NewMemoryMediaStore(maxUp, cfg.AllowedMediaMIMEs, mediaURLPrefix)
		}
	}

	p := &Panel{
		cfg:           cfg,
		prefix:        prefix,
		store:         store,
		audit:         audit,
		media:         mediaStore,
		cms:           cmsState,
		collab:        collabEngine,
		assistant:     cfg.Assistant,
		csrf:          NewCSRFManager(cfg.CSRFSecret, cfg.CSRFTTL),
		formLimiter:   newFormRateWindow(),
		uploads:       newUploadSessionRegistry(),
		inFlightSem:   make(chan struct{}, maxInFlight),
		maxReqBytes:   maxReq,
		maxUpBytes:    maxUp,
		resources:     make(map[string]ResourceSpec),
		contentTypes:  make(map[string]ContentTypeSpec),
		taxonomies:    make(map[string]TaxonomySpec),
		fieldGroups:   make(map[string]FieldGroupSpec),
		optionsPages:  make(map[string]OptionsPageSpec),
		metaBoxes:     make(map[string]MetaBoxSpec),
		publicForms:   make(map[string]PublicSubmissionFormSpec),
		customBlocks:  make(map[string]CustomBlockSpec),
		patterns:      make(map[string]BlockPatternSpec),
		themes:        make(map[string]ThemeSpec),
		plugins:       make(map[string]PluginSpec),
		locales:       make(map[string]LocaleSpec),
		activeThemeID: "default-editorial",
		settings:      make(map[string]SettingsGroup),
		searchHooks:   slices.Clone(cfg.SearchHooks),
		mediaHooks:    slices.Clone(cfg.MediaUploadHooks),
		rtHub:         newAdminRealtimeHub(),
		v9:            newV9StorageRuntime(dataDir, cfg.StorageBridge),
		v10:           newV10Runtime(dataDir, cfg.ContinuityEdgeBridge),
	}
	p.initV16ThemeRuntime()

	for _, loc := range DefaultLocales() {
		p.RegisterLocale(loc)
	}
	for _, loc := range cfg.Locales {
		p.RegisterLocale(loc)
	}
	for _, th := range DefaultThemes() {
		p.RegisterTheme(th)
	}
	for _, pat := range DefaultBlockPatterns() {
		_ = p.RegisterBlockPattern(pat)
	}
	for _, plg := range DefaultBuiltInPlugins() {
		_ = p.RegisterPlugin(plg)
	}

	if !cfg.DisableCMS {
		for _, ct := range DefaultContentTypes() {
			_ = p.RegisterContentType(ct)
		}
		for _, tx := range DefaultTaxonomies() {
			_ = p.RegisterTaxonomy(tx)
		}
		p.hydratePersistedV7Schemas()
		p.registerV9DocumentLibraryBlock()
		p.registerV12BookingBlocks()
		p.registerV26SyncedBlockSpec()
		p.registerDefaultV27BlockBindingsAndFootnotes()
		p.registerDefaultV28InteractiveBlocksAndVariations()
	}

	p.registerDefaultSettingsGroups(brand)

	p.registerDefaultWidgets()
	return p, nil
}

func (p *Panel) Prefix() string             { return p.prefix }
func (p *Panel) Store() DataStore           { return p.store }
func (p *Panel) AuditSink() AuditSink       { return p.audit }
func (p *Panel) MediaStore() MediaStore     { return p.media }
func (p *Panel) CollabEngine() CollabEngine { return p.collab }
func (p *Panel) CMS() *CMSState             { return p.cms }

// RegisterCustomBlock registers an extensible custom ContentBlock type (e.g., WASI-sandboxed widget).
func (p *Panel) RegisterCustomBlock(spec CustomBlockSpec) error {
	raw := strings.ToLower(strings.TrimSpace(spec.Type))
	if spec.WPName == "" && strings.Contains(raw, "/") {
		parts := strings.SplitN(raw, "/", 2)
		if ns, sl := Slugify(parts[0]), Slugify(parts[1]); ns != "" && sl != "" {
			spec.WPName = ns + "/" + sl
		}
	}
	t := Slugify(spec.Type)
	if t == "" || spec.Render == nil {
		return errors.New("admin: custom block type and Render function are required")
	}
	spec.Type = strings.ReplaceAll(t, "-", "_")
	if spec.Label == "" {
		spec.Label = spec.Type
	}
	p.mu.Lock()
	p.customBlocks[spec.Type] = spec
	p.mu.Unlock()
	return nil
}

// CustomBlockTypes returns sorted registered custom block type names.
func (p *Panel) CustomBlockTypes() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]string, 0, len(p.customBlocks))
	for k := range p.customBlocks {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// RegisterTheme registers or updates a visual ThemeSpec.
func (p *Panel) RegisterTheme(th ThemeSpec) {
	id := Slugify(th.ID)
	if id == "" {
		return
	}
	th.ID = id
	if th.Title == "" {
		th.Title = id
	}
	p.mu.Lock()
	p.themes[id] = th
	p.mu.Unlock()
	p.invalidateTenantThemeSnapshots("", id)
}

// Themes returns all registered ThemeSpecs sorted deterministically by ID.
func (p *Panel) Themes() []ThemeSpec {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]ThemeSpec, 0, len(p.themes))
	for _, th := range p.themes {
		out = append(out, th)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ActiveTheme returns the currently active ThemeSpec.
func (p *Panel) ActiveTheme() ThemeSpec {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if th, ok := p.themes[p.activeThemeID]; ok {
		return th
	}
	return DefaultThemes()[0]
}

// SetActiveTheme switches the active ThemeSpec and records a mandatory audit entry.
func (p *Panel) SetActiveTheme(ctx context.Context, pr *Principal, themeID string) (ThemeSpec, error) {
	if err := p.checkCapability(ctx, pr, "theme.activate", "themes", "edit_theme_options"); err != nil {
		return ThemeSpec{}, err
	}
	id := Slugify(themeID)
	p.mu.Lock()
	th, ok := p.themes[id]
	if !ok {
		p.mu.Unlock()
		return ThemeSpec{}, ErrNotFound
	}
	p.activeThemeID = id
	p.mu.Unlock()
	p.invalidateTenantThemeSnapshots("", id)

	if err := p.recordAudit(ctx, pr, "theme.activated", "themes", id, fmt.Sprintf("Activated theme %q", th.Title), nil); err != nil {
		return ThemeSpec{}, err
	}
	return th, nil
}

// IssuePreviewToken mints a time-bounded HMAC-SHA256 preview token for draft/revision theme previewing.
func (p *Panel) IssuePreviewToken(pr *Principal, contentType, contentID, themeID string, revision int, ttl time.Duration) (string, error) {
	cType := Slugify(contentType)
	tid := effectiveTenantID(pr, true)
	if pr != nil && contentID != "" && p.cms != nil {
		p.mu.RLock()
		ct, hasCT := p.contentTypes[cType]
		p.mu.RUnlock()
		if hasCT {
			if item, _, err := p.GetContent(tid, cType, contentID); err == nil {
				if err := p.checkContentAuthz(context.Background(), pr, "cms.preview", ct, &item, "", ""); err != nil {
					return "", err
				}
			}
		}
	}
	if ttl == 0 {
		ttl = 2 * time.Hour
	}
	if themeID == "" {
		themeID = p.ActiveTheme().ID
	}
	return signPreviewToken(p.csrf.secret, PreviewClaims{
		ContentType: cType,
		ContentID:   contentID,
		ThemeID:     Slugify(themeID),
		Revision:    revision,
		TenantID:    tid,
		ExpiresUnix: time.Now().UTC().Add(ttl).Unix(),
	})
}

// VerifyPreviewToken validates an HMAC-SHA256 preview token and checks its expiration.
func (p *Panel) VerifyPreviewToken(token string) (PreviewClaims, bool) {
	return verifyPreviewToken(p.csrf.secret, token, time.Now().UTC())
}

// SyncFromClusterReplicator performs a linearizable read from p.cfg.ClusterReplicator (when configured)
// and updates in-memory CMSState so follower replicas serve cluster-converged content.
func (p *Panel) SyncFromClusterReplicator(ctx context.Context) (bool, error) {
	if p.cms == nil || p.cms.replicator == nil {
		return false, nil
	}
	raw, ok, err := p.cms.replicator.LinearizableReadAdminState(ctx, "admin/cms_state")
	if err != nil || !ok || len(bytes.TrimSpace(raw)) == 0 {
		return false, err
	}
	var snap CMSState
	if err := json.Unmarshal(raw, &snap); err != nil {
		return false, err
	}
	p.cms.mu.Lock()
	if snap.Content != nil {
		p.cms.Content = snap.Content
	}
	if snap.Revisions != nil {
		p.cms.Revisions = snap.Revisions
	}
	if snap.Terms != nil {
		p.cms.Terms = snap.Terms
	}
	if snap.Menus != nil {
		p.cms.Menus = snap.Menus
	}
	if snap.Settings != nil {
		p.cms.Settings = snap.Settings
	}
	if snap.Forms != nil {
		p.cms.Forms = snap.Forms
	}
	if snap.FormSubmissions != nil {
		p.cms.FormSubmissions = snap.FormSubmissions
	}
	if snap.Webhooks != nil {
		p.cms.Webhooks = snap.Webhooks
	}
	if snap.Analytics != nil {
		p.cms.Analytics = snap.Analytics
	}
	if snap.Autosaves != nil {
		p.cms.Autosaves = snap.Autosaves
	}
	if snap.Comments != nil {
		p.cms.Comments = snap.Comments
	}
	if snap.Users != nil {
		p.cms.Users = snap.Users
	}
	if snap.Roles != nil {
		p.cms.Roles = snap.Roles
	}
	if snap.UserPrefs != nil {
		p.cms.UserPrefs = snap.UserPrefs
	}
	if snap.GlobalStyles != nil {
		p.cms.GlobalStyles = snap.GlobalStyles
	}
	if snap.DynamicContentTypes != nil {
		p.cms.DynamicContentTypes = snap.DynamicContentTypes
	}
	if snap.DynamicTaxonomies != nil {
		p.cms.DynamicTaxonomies = snap.DynamicTaxonomies
	}
	if snap.FieldGroups != nil {
		p.cms.FieldGroups = snap.FieldGroups
	}
	if snap.FieldGroupRevisions != nil {
		p.cms.FieldGroupRevisions = snap.FieldGroupRevisions
	}
	if snap.OptionsPages != nil {
		p.cms.OptionsPages = snap.OptionsPages
	}
	if snap.OptionsValues != nil {
		p.cms.OptionsValues = snap.OptionsValues
	}
	if snap.StorageProfiles != nil {
		p.cms.StorageProfiles = snap.StorageProfiles
	}
	if snap.StorageRoutingRules != nil {
		p.cms.StorageRoutingRules = snap.StorageRoutingRules
	}
	if snap.StorageObjects != nil {
		p.cms.StorageObjects = snap.StorageObjects
	}
	if snap.MediaFolders != nil {
		p.cms.MediaFolders = snap.MediaFolders
	}
	if snap.MediaMeta != nil {
		p.cms.MediaMeta = snap.MediaMeta
	}
	if snap.MediaVersions != nil {
		p.cms.MediaVersions = snap.MediaVersions
	}
	if snap.DocumentLibraries != nil {
		p.cms.DocumentLibraries = snap.DocumentLibraries
	}
	if snap.SignedDownloadLinks != nil {
		p.cms.SignedDownloadLinks = snap.SignedDownloadLinks
	}
	if snap.MediaDownloadLogs != nil {
		p.cms.MediaDownloadLogs = snap.MediaDownloadLogs
	}
	if snap.RelationshipEdges != nil {
		p.cms.RelationshipEdges = snap.RelationshipEdges
	}
	if snap.PublicForms != nil {
		p.cms.PublicForms = snap.PublicForms
	}
	if snap.ObjectMeta != nil {
		p.cms.ObjectMeta = snap.ObjectMeta
	}
	if snap.GlobalStyles != nil {
		p.cms.GlobalStyles = snap.GlobalStyles
	}
	if snap.AppearanceThemes != nil {
		p.cms.AppearanceThemes = snap.AppearanceThemes
	}
	if snap.AppearanceCustomizer != nil {
		p.cms.AppearanceCustomizer = snap.AppearanceCustomizer
	}
	if snap.AppearanceWidgets != nil {
		p.cms.AppearanceWidgets = snap.AppearanceWidgets
	}
	if snap.AppearanceMenuLocations != nil {
		p.cms.AppearanceMenuLocations = snap.AppearanceMenuLocations
	}
	if snap.AppearancePatterns != nil {
		p.cms.AppearancePatterns = snap.AppearancePatterns
	}
	if snap.AppearanceTemplates != nil {
		p.cms.AppearanceTemplates = snap.AppearanceTemplates
	}
	if snap.AppearanceRevisions != nil {
		p.cms.AppearanceRevisions = snap.AppearanceRevisions
	}
	if snap.AdminWhiteLabel != nil {
		p.cms.AdminWhiteLabel = snap.AdminWhiteLabel
	}
	if snap.PluginsState != nil {
		p.cms.PluginsState = snap.PluginsState
	}
	if snap.AppPasswords != nil {
		p.cms.AppPasswords = snap.AppPasswords
	}
	if snap.PrivacyRequests != nil {
		p.cms.PrivacyRequests = snap.PrivacyRequests
	}
	if snap.UpdateCoreStatus != nil {
		p.cms.UpdateCoreStatus = snap.UpdateCoreStatus
	}
	if p.cms.backend != nil {
		_ = p.cms.backend.PersistCMSState(ctx, p.cms)
	}
	p.cms.mu.Unlock()
	p.invalidateTenantThemeSnapshots("", "")
	p.invalidateAdminBackofficeSnapshot("")
	p.hydratePersistedV7Schemas()
	return true, nil
}

// IssueCSRFToken mints an HMAC-SHA256 CSRF token bound to principal.
func (p *Panel) IssueCSRFToken(principal *Principal) string {
	return p.csrf.Issue(principal)
}

// AddSearchHook registers an additional global Command Palette SearchHook.
func (p *Panel) AddSearchHook(fn SearchHook) {
	if fn == nil {
		return
	}
	p.mu.Lock()
	p.searchHooks = append(p.searchHooks, fn)
	p.mu.Unlock()
}

// AddMediaUploadHook registers a post-validation media processing hook (e.g., thumbnail generation).
func (p *Panel) AddMediaUploadHook(fn MediaUploadHook) {
	if fn == nil {
		return
	}
	p.mu.Lock()
	p.mediaHooks = append(p.mediaHooks, fn)
	p.mu.Unlock()
}

// RegisterResource registers or updates a typed Back-Office ResourceSpec.
func (p *Panel) RegisterResource(spec ResourceSpec) error {
	slug := Slugify(spec.Slug)
	if slug == "" {
		return errors.New("admin: resource slug is required")
	}
	spec.Slug = slug
	if strings.TrimSpace(spec.Table) == "" {
		spec.Table = strings.ReplaceAll(slug, "-", "_")
	}
	if strings.TrimSpace(spec.Title) == "" {
		spec.Title = slug
	}
	if spec.Actions == nil {
		spec.Actions = make(map[string]ActionSpec)
	}
	p.mu.Lock()
	p.resources[slug] = spec
	p.mu.Unlock()
	return nil
}

// LookupResource returns a registered ResourceSpec by slug.
func (p *Panel) LookupResource(slug string) (ResourceSpec, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	sp, ok := p.resources[Slugify(slug)]
	return sp, ok
}

// Resources returns all registered ResourceSpecs sorted deterministically by Slug.
func (p *Panel) Resources() []ResourceSpec {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]ResourceSpec, 0, len(p.resources))
	for _, sp := range p.resources {
		out = append(out, sp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// RegisterContentType registers or updates a structured CMS ContentTypeSpec.
func (p *Panel) RegisterContentType(ct ContentTypeSpec) error {
	slug := Slugify(ct.Slug)
	if slug == "" {
		return errors.New("admin: content type slug is required")
	}
	ct.Slug = slug
	ct = normalizeContentTypeSpec(ct)
	p.mu.Lock()
	p.contentTypes[slug] = ct
	p.mu.Unlock()
	p.syncTaxonomyAttachmentsToContentTypes()
	return nil
}

// ContentTypes returns all registered CMS ContentTypeSpecs sorted cleanly.
func (p *Panel) ContentTypes() []ContentTypeSpec {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]ContentTypeSpec, 0, len(p.contentTypes))
	for _, ct := range p.contentTypes {
		out = append(out, ct)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MenuPosition != out[j].MenuPosition {
			if out[i].MenuPosition > 0 && out[j].MenuPosition > 0 {
				return out[i].MenuPosition < out[j].MenuPosition
			}
			if out[i].MenuPosition > 0 {
				return true
			}
			if out[j].MenuPosition > 0 {
				return false
			}
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

// RegisterTaxonomy registers or updates a CMS TaxonomySpec.
func (p *Panel) RegisterTaxonomy(tx TaxonomySpec) error {
	slug := Slugify(tx.Slug)
	if slug == "" {
		return errors.New("admin: taxonomy slug is required")
	}
	tx.Slug = slug
	tx = normalizeTaxonomySpec(tx)
	p.mu.Lock()
	p.taxonomies[slug] = tx
	p.mu.Unlock()
	p.syncTaxonomyAttachmentsToContentTypes()
	return nil
}

// RegisterWidget registers a dashboard KPI/chart WidgetSpec.
func (p *Panel) RegisterWidget(w WidgetSpec) {
	if strings.TrimSpace(w.ID) == "" || w.Resolve == nil {
		return
	}
	p.mu.Lock()
	replaced := false
	for i := range p.widgets {
		if p.widgets[i].ID == w.ID {
			p.widgets[i] = w
			replaced = true
			break
		}
	}
	if !replaced {
		p.widgets = append(p.widgets, w)
	}
	sort.SliceStable(p.widgets, func(i, j int) bool { return p.widgets[i].Order < p.widgets[j].Order })
	p.mu.Unlock()
}

// RegisterSettingsGroup registers or updates a SettingsGroup.
func (p *Panel) RegisterSettingsGroup(g SettingsGroup) error {
	slug := Slugify(g.Slug)
	if slug == "" {
		return errors.New("admin: settings group slug is required")
	}
	g.Slug = slug
	if strings.TrimSpace(g.Title) == "" {
		g.Title = slug
	}
	p.mu.Lock()
	p.settings[slug] = g
	p.mu.Unlock()
	return nil
}

func (p *Panel) registerDefaultWidgets() {
	p.RegisterWidget(WidgetSpec{
		ID:    "cms_published_total",
		Title: "Published Content",
		Order: 10,
		Resolve: func(_ context.Context, pnl *Panel, pr *Principal) (WidgetData, error) {
			tid := effectiveTenantID(pr, true)
			pnl.cms.mu.RLock()
			var pub, draft, sched int
			for _, it := range pnl.cms.Content {
				if tid != "" && it.TenantID != "" && it.TenantID != tid {
					continue
				}
				switch it.Status {
				case StatusPublished:
					pub++
				case StatusDraft, StatusInReview:
					draft++
				case StatusScheduled:
					sched++
				}
			}
			pnl.cms.mu.RUnlock()
			return WidgetData{
				ID:       "cms_published_total",
				Title:    "Published Content",
				Kind:     "kpi",
				Value:    strconv.Itoa(pub),
				Delta:    fmt.Sprintf("%d drafts · %d scheduled", draft, sched),
				Tone:     "success",
				Subtitle: "Structured Block Studio entries",
				Series: []WidgetPoint{
					{Label: "published", Value: float64(pub)},
					{Label: "draft", Value: float64(draft)},
					{Label: "scheduled", Value: float64(sched)},
				},
			}, nil
		},
	})
	p.RegisterWidget(WidgetSpec{
		ID:    "backoffice_resources",
		Title: "Registered Resources",
		Order: 20,
		Resolve: func(ctx context.Context, pnl *Panel, pr *Principal) (WidgetData, error) {
			specs := pnl.Resources()
			totalRows := 0
			var pts []WidgetPoint
			for _, sp := range specs {
				tid := ""
				if sp.TenantScoped {
					tid = effectiveTenantID(pr, true)
				}
				cnt, _ := pnl.store.Count(ctx, sp.Table, tid)
				totalRows += cnt
				pts = append(pts, WidgetPoint{Label: sp.Slug, Value: float64(cnt)})
			}
			return WidgetData{
				ID:       "backoffice_resources",
				Title:    "Managed Records",
				Kind:     "sparkline",
				Value:    strconv.Itoa(totalRows),
				Delta:    fmt.Sprintf("%d typed collections", len(specs)),
				Tone:     "info",
				Subtitle: "Allowlisted CRUD & RBAC resources",
				Series:   pts,
			}, nil
		},
	})
	p.RegisterWidget(WidgetSpec{
		ID:    "media_assets",
		Title: "Media Library Assets",
		Order: 30,
		Resolve: func(ctx context.Context, pnl *Panel, pr *Principal) (WidgetData, error) {
			items, _ := pnl.media.List(ctx, effectiveTenantID(pr, true), "")
			var totalBytes int64
			for _, it := range items {
				totalBytes += it.SizeBytes
			}
			return WidgetData{
				ID:       "media_assets",
				Title:    "Media Library",
				Kind:     "kpi",
				Value:    strconv.Itoa(len(items)),
				Delta:    fmt.Sprintf("%d KiB verified", (totalBytes+1023)/1024),
				Tone:     "neutral",
				Subtitle: "MIME & SHA-256 verified blobs",
			}, nil
		},
	})
}

func effectiveTenantID(pr *Principal, scoped bool) string {
	if !scoped || pr == nil {
		return ""
	}
	return strings.TrimSpace(pr.TenantID)
}

func (p *Panel) checkAuthz(ctx context.Context, pr *Principal, action, resource, requiredPerm string, rec Record) error {
	if pr == nil {
		if p.cfg.AllowUnauthenticated {
			return nil
		}
		return ErrUnauthenticated
	}
	if err := p.enforceAccountActive(pr); err != nil {
		return err
	}
	if pr.IsSuperAdmin {
		return nil
	}
	if requiredPerm != "" && !pr.HasPermission(requiredPerm) {
		return fmt.Errorf("%w: missing permission %q", ErrForbidden, requiredPerm)
	}
	if p.cfg.Authorizer != nil {
		allowed, reason := p.cfg.Authorizer.Authorize(ctx, pr, action, resource, rec)
		if !allowed {
			if reason == "" {
				reason = "access denied by policy"
			}
			return fmt.Errorf("%w: %s", ErrForbidden, reason)
		}
	}
	return nil
}

func (p *Panel) recordAudit(ctx context.Context, pr *Principal, event, resource, recordID, summary string, changes map[string]any) error {
	actorID := "anonymous"
	tenantID := ""
	if pr != nil {
		if pr.ID != "" {
			actorID = pr.ID
		}
		tenantID = pr.TenantID
	}
	err := p.audit.Record(ctx, AuditEntry{
		ID:        newRandomID("aud"),
		Timestamp: time.Now().UTC(),
		ActorID:   actorID,
		TenantID:  tenantID,
		Event:     event,
		Resource:  resource,
		RecordID:  recordID,
		Summary:   summary,
		Changes:   changes,
	})
	if err != nil && !p.cfg.DisableMandatoryAudit {
		return fmt.Errorf("%w: %v", ErrAuditFailed, err)
	}
	p.emitRealtimeForAudit(pr, event, resource, recordID, summary)
	p.v10AutoInvalidateForAudit(event, resource, recordID)
	return nil
}

// CreateRecord validates, inserts, and audits a new Back-Office Resource record.
func (p *Panel) CreateRecord(ctx context.Context, pr *Principal, slug string, raw map[string]any) (Record, error) {
	spec, ok := p.LookupResource(slug)
	if !ok {
		return nil, ErrNotFound
	}
	if spec.DisableCreate {
		return nil, fmt.Errorf("%w: creation disabled on %s", ErrForbidden, spec.Slug)
	}
	if err := p.checkAuthz(ctx, pr, "create", spec.Slug, spec.RequiredPermission, nil); err != nil {
		return nil, err
	}
	coerced, verr := ValidateAndCoerceFields(spec.Fields, raw, false)
	if verr != nil {
		return nil, verr
	}
	if btErr := p.validateBelongsToReferences(ctx, pr, spec.Fields, coerced, false); btErr != nil {
		return nil, btErr
	}
	if idVal, hasID := raw["id"]; hasID && strings.TrimSpace(fmt.Sprint(idVal)) != "" {
		coerced["id"] = strings.TrimSpace(fmt.Sprint(idVal))
	}
	tid := effectiveTenantID(pr, spec.TenantScoped)
	created, err := p.store.Create(ctx, spec.Table, tid, coerced)
	if err != nil {
		return nil, err
	}
	createdID := fmt.Sprint(created["id"])
	if rawMeta, okM := raw["_meta"].(map[string]any); okM && len(rawMeta) > 0 {
		savedMeta, mErr := p.SaveObjectMeta(ctx, pr, ObjectMetaTarget{Kind: "resource", Subtype: spec.Slug, ObjectID: createdID, TenantID: tid}, rawMeta)
		if mErr != nil {
			_ = p.store.Delete(ctx, spec.Table, tid, createdID)
			return nil, mErr
		}
		created["_meta"] = savedMeta
	}
	if auditErr := p.recordAudit(ctx, pr, "resource.created", spec.Slug, createdID, fmt.Sprintf("Created %s %s", spec.Slug, createdID), coerced); auditErr != nil {
		_ = p.store.Delete(ctx, spec.Table, tid, createdID)
		return nil, auditErr
	}
	_, _ = p.DispatchWebhooks(ctx, tid, "resource.created", map[string]any{"resource": spec.Slug, "record": created})
	return created, nil
}

// UpdateRecord validates, updates, and audits an existing Back-Office Resource record.
func (p *Panel) UpdateRecord(ctx context.Context, pr *Principal, slug, id string, raw map[string]any, partial bool) (Record, error) {
	spec, ok := p.LookupResource(slug)
	if !ok {
		return nil, ErrNotFound
	}
	if spec.DisableUpdate {
		return nil, fmt.Errorf("%w: updates disabled on %s", ErrForbidden, spec.Slug)
	}
	tid := effectiveTenantID(pr, spec.TenantScoped)
	existing, err := p.store.Get(ctx, spec.Table, tid, id)
	if err != nil {
		return nil, err
	}
	if err := p.checkAuthz(ctx, pr, "update", spec.Slug, spec.RequiredPermission, existing); err != nil {
		return nil, err
	}
	coerced, verr := ValidateAndCoerceFields(spec.Fields, raw, partial)
	if verr != nil {
		return nil, verr
	}
	if btErr := p.validateBelongsToReferences(ctx, pr, spec.Fields, coerced, partial); btErr != nil {
		return nil, btErr
	}
	if err := p.recordAudit(ctx, pr, "resource.updated", spec.Slug, id, fmt.Sprintf("Updated %s %s", spec.Slug, id), coerced); err != nil {
		return nil, err
	}
	updated, err := p.store.Update(ctx, spec.Table, tid, id, coerced)
	if err == nil {
		if rawMeta, okM := raw["_meta"].(map[string]any); okM && len(rawMeta) > 0 {
			savedMeta, mErr := p.SaveObjectMeta(ctx, pr, ObjectMetaTarget{Kind: "resource", Subtype: spec.Slug, ObjectID: id, TenantID: tid}, rawMeta)
			if mErr != nil {
				return nil, mErr
			}
			updated["_meta"] = savedMeta
		}
		_, _ = p.DispatchWebhooks(ctx, tid, "resource.updated", map[string]any{"resource": spec.Slug, "record": updated})
	}
	return updated, err
}

// DeleteRecord authorizes, audits, and deletes a Back-Office Resource record.
func (p *Panel) DeleteRecord(ctx context.Context, pr *Principal, slug, id string, confirmed bool) error {
	spec, ok := p.LookupResource(slug)
	if !ok {
		return ErrNotFound
	}
	if spec.DisableDelete {
		return fmt.Errorf("%w: deletion disabled on %s", ErrForbidden, spec.Slug)
	}
	tid := effectiveTenantID(pr, spec.TenantScoped)
	existing, err := p.store.Get(ctx, spec.Table, tid, id)
	if err != nil {
		return err
	}
	if err := p.checkAuthz(ctx, pr, "delete", spec.Slug, spec.RequiredPermission, existing); err != nil {
		return err
	}
	if spec.ConfirmDelete && !confirmed {
		return ErrConfirmationRequired
	}
	if err := p.recordAudit(ctx, pr, "resource.deleted", spec.Slug, id, fmt.Sprintf("Deleted %s %s", spec.Slug, id), nil); err != nil {
		return err
	}
	if err := p.store.Delete(ctx, spec.Table, tid, id); err != nil {
		return err
	}
	_, _ = p.DispatchWebhooks(ctx, tid, "resource.deleted", map[string]any{"resource": spec.Slug, "id": id})
	return nil
}

// ExecuteAction runs a registered row or bulk ActionSpec with permission, confirmation, and mandatory audit enforcement.
func (p *Panel) ExecuteAction(ctx context.Context, pr *Principal, slug, actionName string, ids []string, input map[string]any, confirmed bool) (any, error) {
	spec, ok := p.LookupResource(slug)
	if !ok {
		return nil, ErrNotFound
	}
	act, exists := spec.Actions[actionName]
	if !exists || act.Handler == nil {
		return nil, ErrNotFound
	}
	if len(ids) == 0 {
		return nil, errors.New("admin: at least one target id is required")
	}
	reqPerm := act.RequiredPermission
	if reqPerm == "" {
		reqPerm = spec.RequiredPermission
	}
	tid := effectiveTenantID(pr, spec.TenantScoped)
	for _, id := range ids {
		rec, err := p.store.Get(ctx, spec.Table, tid, id)
		if err != nil {
			return nil, err
		}
		if err := p.checkAuthz(ctx, pr, "action:"+actionName, spec.Slug, reqPerm, rec); err != nil {
			return nil, err
		}
	}
	if act.ConfirmDestructive && !confirmed {
		return nil, ErrConfirmationRequired
	}
	if err := p.recordAudit(ctx, pr, "resource.action."+actionName, spec.Slug, strings.Join(ids, ","),
		fmt.Sprintf("Executed %s on %d %s record(s)", actionName, len(ids), spec.Slug), input); err != nil {
		return nil, err
	}
	return act.Handler(ctx, p, pr, ids, input)
}

// TransitionRecord advances a Back-Office Resource record along its declared ResourceWorkflowSpec.
func (p *Panel) TransitionRecord(ctx context.Context, pr *Principal, slug, id, nextState string) (Record, error) {
	spec, ok := p.LookupResource(slug)
	if !ok || spec.Workflow == nil || spec.Workflow.StateField == "" {
		return nil, ErrNotFound
	}
	tid := effectiveTenantID(pr, spec.TenantScoped)
	existing, err := p.store.Get(ctx, spec.Table, tid, id)
	if err != nil {
		return nil, err
	}
	if err := p.checkAuthz(ctx, pr, "transition", spec.Slug, spec.RequiredPermission, existing); err != nil {
		return nil, err
	}
	curState := fmt.Sprint(existing[spec.Workflow.StateField])
	if existing[spec.Workflow.StateField] == nil || curState == "" {
		curState = spec.Workflow.Initial
	}
	nextState = strings.TrimSpace(nextState)
	if !spec.Workflow.CanTransition(curState, nextState) {
		return nil, fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, curState, nextState)
	}
	if err := p.recordAudit(ctx, pr, "resource.transition."+nextState, spec.Slug, id,
		fmt.Sprintf("Transitioned %s %s: %s -> %s", spec.Slug, id, curState, nextState),
		map[string]any{"from": curState, "to": nextState}); err != nil {
		return nil, err
	}
	return p.store.Update(ctx, spec.Table, tid, id, Record{spec.Workflow.StateField: nextState})
}

// ContentInput carries structured fields and blocks for creating or updating a CMS ContentItem.
type ContentInput struct {
	ID              string         `json:"id,omitempty"`
	BaseRevision    int            `json:"base_revision,omitempty"`
	ForceOverwrite  bool           `json:"force_overwrite,omitempty"`
	Title           string         `json:"title"`
	Slug            string         `json:"slug,omitempty"`
	Excerpt         string         `json:"excerpt,omitempty"`
	Status          ContentStatus  `json:"status,omitempty"`
	PublishAt       *time.Time     `json:"publish_at,omitempty"`
	Visibility      string         `json:"visibility,omitempty"` // public | private | password
	Password        string         `json:"password,omitempty"`
	Sticky          *bool          `json:"sticky,omitempty"`
	CommentStatus   string         `json:"comment_status,omitempty"` // open | closed
	MenuOrder       *int           `json:"menu_order,omitempty"`
	AuthorID        string         `json:"author_id,omitempty"`
	ParentID        string         `json:"parent_id,omitempty"`
	Blocks          []ContentBlock `json:"blocks,omitempty"`
	Fields          map[string]any `json:"fields,omitempty"`
	DeleteFieldKeys []string       `json:"delete_field_keys,omitempty"`
	TermIDs         []string       `json:"term_ids,omitempty"`
	FeaturedMediaID string         `json:"featured_media_id,omitempty"`
	ChangeNote      string         `json:"change_note,omitempty"`
}

// SaveContent creates or updates a structured CMS ContentItem, appending an immutable ContentRevision.
// When BaseRevision > 0 and mismatches CurrentRevision (unless ForceOverwrite is true), SaveContent
// preserves the submitted edits in a per-user ContentAutosave and returns *EditConflictError (409).
func (p *Panel) SaveContent(ctx context.Context, pr *Principal, contentType string, id string, in ContentInput) (ContentItem, error) {
	p.mu.RLock()
	ct, ok := p.contentTypes[Slugify(contentType)]
	customSpecs := make(map[string]CustomBlockSpec, len(p.customBlocks))
	for k, v := range p.customBlocks {
		customSpecs[k] = v
	}
	p.mu.RUnlock()
	if !ok {
		return ContentItem{}, ErrNotFound
	}

	tid := effectiveTenantID(pr, true)
	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}

	isCreate := strings.TrimSpace(id) == ""
	var existingPtr *ContentItem
	if !isCreate {
		p.cms.mu.RLock()
		existing, exists := p.cms.Content[id]
		p.cms.mu.RUnlock()
		if !exists || existing.Type != ct.Slug || (tid != "" && existing.TenantID != "" && existing.TenantID != tid) {
			return ContentItem{}, ErrNotFound
		}
		existingPtr = &existing
	}

	if err := p.checkContentAuthz(ctx, pr, "cms.save", ct, existingPtr, in.Status, strings.TrimSpace(in.AuthorID)); err != nil {
		return ContentItem{}, err
	}
	if in.Status != "" {
		if !ValidContentStatusForType(ct, in.Status) {
			ve := &ValidationError{}
			ve.Add("status", fmt.Sprintf("Invalid editorial status %q", in.Status))
			return ContentItem{}, ve
		}
		curSt := StatusDraft
		if existingPtr != nil {
			curSt = existingPtr.Status
		}
		if in.Status != curSt {
			if err := p.checkContentAuthz(ctx, pr, "cms.transition", ct, existingPtr, in.Status, ""); err != nil {
				return ContentItem{}, err
			}
			if !CanTransitionContentStatusForType(ct, curSt, in.Status) {
				return ContentItem{}, fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, curSt, in.Status)
			}
		}
	}

	verr := &ValidationError{}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		verr.Add("title", "Title is required")
	}
	slug := Slugify(in.Slug)
	if slug == "" {
		slug = Slugify(title)
	}
	if slug == "" {
		verr.Add("slug", "Valid URL slug is required")
	}

	rawBlocks := in.Blocks
	if isCreate && len(rawBlocks) == 0 && strings.TrimSpace(ct.DefaultPatternSlug) != "" {
		if patBlocks, okPat := p.InstantiateBlockPattern(ct.DefaultPatternSlug); okPat {
			rawBlocks = patBlocks
		}
	}
	blocks, blkErr := NormalizeAndValidateBlocksWithCustom(rawBlocks, customSpecs)
	if blkErr != nil {
		verr.Add("blocks", blkErr.Error())
	} else if existingPtr != nil && actorID != "scheduled-updater" {
		tplLockMode, enforceAdmins := p.ResolveEffectiveTemplateLock(tid, ct.Slug, existingPtr.Fields, in.Fields)
		bypass := p.CanPrincipalBypassBlockLocks(pr, enforceAdmins)
		if lockErr := ValidateBlockLockTransition(existingPtr.Blocks, blocks, tplLockMode, bypass); lockErr != nil {
			return ContentItem{}, lockErr
		}
	}
	var renderedHTML string
	if blkErr == nil {
		var rErr error
		renderedHTML, rErr = RenderBlocksHTMLWithCustom(ctx, blocks, customSpecs)
		if rErr != nil {
			verr.Add("blocks", rErr.Error())
		}
	}
	var existingFields Record
	if existingPtr != nil {
		existingFields = existingPtr.Fields
	}
	coercedFields, fieldVerr := ValidateAndCoerceFields(ct.Fields, in.Fields, false)
	if fieldVerr != nil {
		for k, msgs := range fieldVerr.Errors {
			for _, m := range msgs {
				verr.Add(k, m)
			}
		}
	}
	if coercedFields == nil {
		coercedFields = make(Record)
	}
	for k, v := range existingFields {
		if _, managed := coercedFields[k]; !managed {
			coercedFields[k] = cloneAnyValue(v)
		}
	}

	effStatus := StatusDraft
	if existingPtr != nil && existingPtr.Status != "" {
		effStatus = existingPtr.Status
	}
	if in.Status != "" {
		effStatus = in.Status
	}
	pageTpl := ""
	if in.Fields != nil && strOrEmpty(in.Fields["layout_template"]) != "" {
		pageTpl = strOrEmpty(in.Fields["layout_template"])
	} else if existingFields != nil && strOrEmpty(existingFields["layout_template"]) != "" {
		pageTpl = strOrEmpty(existingFields["layout_template"])
	}
	normalizedTermIDs := p.normalizeContentTermIDs(tid, ct.Slug, in.TermIDs, verr)
	if effStatus == StatusPublished && actorID != "scheduled-updater" {
		if chkCfg := p.GetPrePublishChecklistConfig(tid); chkCfg.EnforceOnPublish {
			evalIn := in
			evalIn.Blocks = blocks
			evalIn.TermIDs = normalizedTermIDs
			rep := p.EvaluatePrePublishChecklist(tid, ct.Slug, evalIn)
			for _, chk := range rep.Checks {
				if !chk.Passed {
					verr.Add("prepublish_"+chk.Rule, chk.Label+": "+chk.Message)
				}
			}
		}
	}
	matchedGroups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:     tid,
		PostType:     ct.Slug,
		PostStatus:   string(effStatus),
		PageTemplate: pageTpl,
		TermIDs:      normalizedTermIDs,
		Principal:    pr,
	})
	// Include declarative ACFFieldSpecs registered via programmatic MetaBoxSpec on this screen.
	metaBoxGroups := p.metaBoxFieldGroupsForPost(tid, ct.Slug, string(effStatus), pageTpl, normalizedTermIDs, pr)
	allValidationGroups := append(slices.Clone(matchedGroups), metaBoxGroups...)
	modeledKeys := p.AllModeledContentFieldNames(tid, ct)
	if len(allValidationGroups) > 0 {
		acfNorm, acfVerr := p.ValidateAndNormalizeFieldGroups(ctx, pr, tid, allValidationGroups, in.Fields, existingFields)
		if acfVerr != nil {
			for k, msgs := range acfVerr.Errors {
				for _, m := range msgs {
					verr.Add(k, m)
				}
			}
		} else {
			for k, v := range acfNorm {
				coercedFields[k] = v
			}
			p.validateUniqueContentFields(tid, ct.Slug, id, allValidationGroups, coercedFields, verr)
		}
	}
	if in.Fields != nil {
		for k, v := range in.Fields {
			if !modeledKeys[k] {
				coercedFields[k] = cloneAnyValue(v)
			}
		}
	}
	for _, delKey := range in.DeleteFieldKeys {
		cleanKey := strings.TrimSpace(delKey)
		if cleanKey != "" && !modeledKeys[cleanKey] {
			delete(coercedFields, cleanKey)
		}
	}
	if ct.Slug == "post" {
		if coercedFields == nil {
			coercedFields = make(Record)
		}
		if rawFmt, hasFmt := coercedFields["post_format"]; hasFmt && rawFmt != nil && strings.TrimSpace(fmt.Sprint(rawFmt)) != "" {
			coercedFields["post_format"] = NormalizePostFormat(fmt.Sprint(rawFmt))
		} else if isCreate {
			coercedFields["post_format"] = NormalizePostFormat(p.GetWritingSettings(tid).DefaultPostFormat)
		}
		if rawPing, hasPing := coercedFields["ping_status"]; hasPing && rawPing != nil {
			ps := strings.ToLower(strings.TrimSpace(fmt.Sprint(rawPing)))
			if ps == "open" || ps == "closed" {
				coercedFields["ping_status"] = ps
			}
		} else if isCreate {
			coercedFields["ping_status"] = ItemPingStatus(ContentItem{}, p.GetDiscussionSettings(tid).DefaultPingStatus)
		}
	}

	vis := "public"
	if existingPtr != nil && existingPtr.Visibility != "" {
		vis = existingPtr.Visibility
	}
	if strings.TrimSpace(in.Visibility) != "" {
		vis = normalizeVisibility(in.Visibility)
	}
	var pwHash string
	if existingPtr != nil {
		pwHash = existingPtr.PasswordHash
	}
	if vis == "password" {
		if strings.TrimSpace(in.Password) != "" {
			h, err := HashAdminPassword(in.Password)
			if err != nil {
				verr.Add("password", err.Error())
			} else {
				pwHash = h
			}
		} else if pwHash == "" {
			verr.Add("password", "Password (minimum 8 characters) is required for password-protected content")
		}
	} else {
		pwHash = ""
	}
	if in.Status == StatusScheduled && (in.PublishAt == nil || in.PublishAt.IsZero()) && (existingPtr == nil || existingPtr.PublishAt == nil) {
		verr.Add("publish_at", "Scheduled publish timestamp is required when status is scheduled")
	}
	if verr.HasAny() {
		return ContentItem{}, verr
	}

	// Optimistic concurrency check: if server revision advanced beyond BaseRevision, save operator's work
	// into their autosave slot and return *EditConflictError with structural diff.
	if !isCreate && in.BaseRevision > 0 && !in.ForceOverwrite {
		p.cms.mu.RLock()
		curServerItem, stillExists := p.cms.Content[id]
		revs := slices.Clone(p.cms.Revisions[id])
		p.cms.mu.RUnlock()
		if stillExists && curServerItem.CurrentRevision != in.BaseRevision {
			as, _ := p.SaveAutosave(ctx, pr, ct.Slug, id, in)
			lastAuthor := curServerItem.AuthorID
			serverRev := ContentRevision{
				Revision: curServerItem.CurrentRevision,
				Title:    curServerItem.Title,
				Slug:     curServerItem.Slug,
				Excerpt:  curServerItem.Excerpt,
				Status:   curServerItem.Status,
				Blocks:   curServerItem.Blocks,
				Fields:   curServerItem.Fields,
			}
			if len(revs) > 0 {
				lastAuthor = revs[len(revs)-1].AuthorID
				serverRev = revs[len(revs)-1]
			}
			submittedRev := ContentRevision{
				ContentID: id,
				Revision:  in.BaseRevision,
				Title:     title,
				Slug:      slug,
				Excerpt:   strings.TrimSpace(in.Excerpt),
				Status:    curServerItem.Status,
				Blocks:    blocks,
				Fields:    coercedFields,
			}
			return ContentItem{}, &EditConflictError{
				ContentID:        id,
				BaseRevision:     in.BaseRevision,
				CurrentRevision:  curServerItem.CurrentRevision,
				CurrentAuthorID:  lastAuthor,
				CurrentUpdatedAt: curServerItem.UpdatedAt,
				AutosaveID:       as.ID,
				Diff:             CompareRevisions(serverRev, submittedRev),
			}
		}
	}

	now := time.Now().UTC()

	p.cms.mu.Lock()
	var item ContentItem
	if isCreate {
		newID := strings.TrimSpace(in.ID)
		if newID == "" {
			newID = newRandomID("cnt")
		}
		defCmt := "open"
		discGrp := p.cms.Settings[settingsTenantGroupKey(tid, "discussion")]
		if discGrp == nil {
			discGrp = p.cms.Settings["discussion"]
		}
		if discGrp != nil && fmt.Sprint(discGrp["default_comment_status"]) == "closed" {
			defCmt = "closed"
		}
		if ct.Slug == "post" && len(normalizedTermIDs) == 0 {
			wrGrp := p.cms.Settings[settingsTenantGroupKey(tid, "writing")]
			if wrGrp == nil {
				wrGrp = p.cms.Settings["writing"]
			}
			if wrGrp != nil {
				defCat := strings.TrimSpace(fmt.Sprint(wrGrp["default_post_category"]))
				if defCat != "" && defCat != "<nil>" {
					for _, tm := range p.cms.Terms {
						if tm.Taxonomy == "category" && (tid == "" || tm.TenantID == "" || tm.TenantID == tid) &&
							(tm.ID == defCat || tm.Slug == Slugify(defCat)) {
							normalizedTermIDs = []string{tm.ID}
							break
						}
					}
				}
			}
		}
		item = ContentItem{
			ID:              newID,
			Type:            ct.Slug,
			TenantID:        tid,
			Status:          StatusDraft,
			Visibility:      "public",
			CommentStatus:   defCmt,
			AuthorID:        actorID,
			CurrentRevision: 0,
			CreatedAt:       now,
		}
	} else {
		existing, exists := p.cms.Content[id]
		if !exists || existing.Type != ct.Slug || (tid != "" && existing.TenantID != "" && existing.TenantID != tid) {
			p.cms.mu.Unlock()
			return ContentItem{}, ErrNotFound
		}
		item = existing
		if existing.Status == StatusPublished && existing.Slug != "" && existing.Slug != slug {
			coercedFields = appendOldSlugToFields(coercedFields, existing.Slug, slug)
		}
		coercedFields = pruneLiveSlugFromOldSlugs(coercedFields, slug)
	}

	// Check slug uniqueness within (type, tenant)
	for _, other := range p.cms.Content {
		if other.ID != item.ID && other.Type == ct.Slug && other.TenantID == item.TenantID && other.Slug == slug {
			p.cms.mu.Unlock()
			ve := &ValidationError{}
			ve.Add("slug", fmt.Sprintf("Slug %q is already in use for %s", slug, ct.Slug))
			return ContentItem{}, ve
		}
	}

	// Validate parent hierarchy cycle for hierarchical content types (e.g., Pages)
	parentID := strings.TrimSpace(in.ParentID)
	if parentID != "" {
		if parentID == item.ID {
			p.cms.mu.Unlock()
			ve := &ValidationError{}
			ve.Add("parent_id", "An entry cannot be its own parent")
			return ContentItem{}, ve
		}
		seenP := map[string]bool{item.ID: true}
		curP := parentID
		for curP != "" {
			if seenP[curP] {
				p.cms.mu.Unlock()
				ve := &ValidationError{}
				ve.Add("parent_id", "Cycle detected in parent hierarchy")
				return ContentItem{}, ve
			}
			seenP[curP] = true
			parItem, okP := p.cms.Content[curP]
			if !okP {
				break
			}
			curP = parItem.ParentID
		}
	}

	newlyPublished := false
	if in.Status != "" && in.Status != item.Status {
		if in.Status == StatusPublished {
			newlyPublished = true
			if in.PublishAt != nil && !in.PublishAt.IsZero() {
				utcPub := in.PublishAt.UTC()
				item.PublishedAt = &utcPub
			} else {
				item.PublishedAt = &now
			}
			item.PublishAt = nil
		}
		item.Status = in.Status
	} else if item.Status == StatusPublished && in.PublishAt != nil && !in.PublishAt.IsZero() {
		utcPub := in.PublishAt.UTC()
		item.PublishedAt = &utcPub
		item.PublishAt = nil
	}
	if in.PublishAt != nil && !in.PublishAt.IsZero() && item.Status == StatusScheduled {
		utcPub := in.PublishAt.UTC()
		item.PublishAt = &utcPub
	}
	if strings.TrimSpace(in.AuthorID) != "" {
		item.AuthorID = strings.TrimSpace(in.AuthorID)
	}
	if u, hasU := p.cms.Users[item.AuthorID]; hasU && u.DisplayName != "" {
		item.AuthorName = u.DisplayName
	} else if item.AuthorID == actorID && pr != nil && pr.Name != "" && item.AuthorName == "" {
		item.AuthorName = pr.Name
	}

	item.Title = title
	item.Slug = slug
	item.Excerpt = strings.TrimSpace(in.Excerpt)
	item.ParentID = parentID
	item.Visibility = vis
	item.PasswordHash = pwHash
	if in.Sticky != nil {
		item.Sticky = *in.Sticky
	}
	if strings.TrimSpace(in.CommentStatus) != "" {
		item.CommentStatus = normalizeCommentStatus(in.CommentStatus)
	} else if item.CommentStatus == "" {
		item.CommentStatus = "open"
	}
	if in.MenuOrder != nil {
		item.MenuOrder = *in.MenuOrder
	}
	item.Blocks = blocks
	item.RenderedHTML = renderedHTML
	item.Fields = coercedFields
	item.TermIDs = slices.Clone(normalizedTermIDs)
	item.FeaturedMediaID = strings.TrimSpace(in.FeaturedMediaID)
	item.CurrentRevision++
	item.UpdatedAt = now

	rev := ContentRevision{
		Revision:      item.CurrentRevision,
		ContentID:     item.ID,
		Title:         item.Title,
		Slug:          item.Slug,
		Excerpt:       item.Excerpt,
		Status:        item.Status,
		Visibility:    item.Visibility,
		Sticky:        item.Sticky,
		CommentStatus: item.CommentStatus,
		MenuOrder:     item.MenuOrder,
		Blocks:        slices.Clone(blocks),
		Fields:        cloneRecord(coercedFields),
		TermIDs:       slices.Clone(item.TermIDs),
		AuthorID:      actorID,
		ChangeNote:    strings.TrimSpace(in.ChangeNote),
		CreatedAt:     now,
	}

	prevItem, hadPrev := p.cms.Content[item.ID]
	prevRevs := slices.Clone(p.cms.Revisions[item.ID])
	p.cms.Content[item.ID] = item
	p.cms.Revisions[item.ID] = append(p.cms.Revisions[item.ID], rev)
	if p.cms.Autosaves != nil {
		delete(p.cms.Autosaves, autosaveStorageKey(tid, ct.Slug, item.ID, actorID))
		if isCreate {
			delete(p.cms.Autosaves, autosaveStorageKey(tid, ct.Slug, "", actorID))
		}
	}
	if err := p.cms.persistLocked(); err != nil {
		if hadPrev {
			p.cms.Content[item.ID] = prevItem
		} else {
			delete(p.cms.Content, item.ID)
		}
		p.cms.Revisions[item.ID] = prevRevs
		p.cms.mu.Unlock()
		return ContentItem{}, err
	}
	p.cms.mu.Unlock()

	ev := "cms.updated"
	if isCreate {
		ev = "cms.created"
	}
	if auditErr := p.recordAudit(ctx, pr, ev, "cms:"+ct.Slug, item.ID,
		fmt.Sprintf("Saved %s %q (v%d)", ct.Slug, item.Title, item.CurrentRevision),
		map[string]any{"revision": item.CurrentRevision, "slug": item.Slug, "status": item.Status}); auditErr != nil {
		p.cms.mu.Lock()
		if hadPrev {
			p.cms.Content[item.ID] = prevItem
		} else {
			delete(p.cms.Content, item.ID)
		}
		p.cms.Revisions[item.ID] = prevRevs
		_ = p.cms.persistLocked()
		p.cms.mu.Unlock()
		return ContentItem{}, auditErr
	}
	if newlyPublished {
		_, _ = p.DispatchWebhooks(ctx, item.TenantID, "cms.published", map[string]any{"item": item})
	}
	if len(allValidationGroups) > 0 {
		p.syncBidirectionalRelationships(ctx, tid, allValidationGroups, item, prevItem)
	}
	p.runMetaBoxSaveHooks(ctx, pr, ObjectMetaTarget{Kind: "post", Subtype: ct.Slug, ObjectID: item.ID, TenantID: tid}, item.Fields)
	if ct.DedicatedTable {
		_ = p.syncDedicatedContentTypeRow(ctx, ct, allValidationGroups, item)
	}
	return item, nil
}

// TransitionContent moves a CMS ContentItem through the editorial state machine (`draft`, `in_review`, `scheduled`, `published`, `archived`, `trash`).
func (p *Panel) TransitionContent(ctx context.Context, pr *Principal, contentType, id string, target ContentStatus, publishAt *time.Time) (ContentItem, error) {
	p.mu.RLock()
	ct, ok := p.contentTypes[Slugify(contentType)]
	p.mu.RUnlock()
	if !ok {
		return ContentItem{}, ErrNotFound
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.RLock()
	existingItem, existsItem := p.cms.Content[id]
	p.cms.mu.RUnlock()
	if !existsItem || existingItem.Type != ct.Slug || (tid != "" && existingItem.TenantID != "" && existingItem.TenantID != tid) {
		return ContentItem{}, ErrNotFound
	}
	if err := p.checkContentAuthz(ctx, pr, "cms.transition", ct, &existingItem, target, ""); err != nil {
		return ContentItem{}, err
	}
	if target == StatusTrash {
		return p.TrashContent(ctx, pr, ct.Slug, id)
	}

	now := time.Now().UTC()
	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}

	p.cms.mu.Lock()
	item, exists := p.cms.Content[id]
	if !exists || item.Type != ct.Slug || (tid != "" && item.TenantID != "" && item.TenantID != tid) {
		p.cms.mu.Unlock()
		return ContentItem{}, ErrNotFound
	}
	if !CanTransitionContentStatusForType(ct, item.Status, target) {
		p.cms.mu.Unlock()
		return ContentItem{}, fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, item.Status, target)
	}
	if target == StatusScheduled {
		if publishAt == nil || publishAt.IsZero() {
			p.cms.mu.Unlock()
			return ContentItem{}, errors.New("admin: publish_at timestamp is required when scheduling content")
		}
		utcPub := publishAt.UTC()
		item.PublishAt = &utcPub
	}
	if target == StatusPublished {
		if publishAt != nil && !publishAt.IsZero() {
			utcPub := publishAt.UTC()
			item.PublishedAt = &utcPub
		} else {
			item.PublishedAt = &now
		}
		item.PublishAt = nil
	}
	prev := item
	prevRevs := slices.Clone(p.cms.Revisions[id])

	item.Status = target
	item.CurrentRevision++
	item.UpdatedAt = now
	p.cms.Content[id] = item
	p.cms.Revisions[id] = append(p.cms.Revisions[id], ContentRevision{
		Revision:   item.CurrentRevision,
		ContentID:  item.ID,
		Title:      item.Title,
		Slug:       item.Slug,
		Excerpt:    item.Excerpt,
		Status:     item.Status,
		Blocks:     slices.Clone(item.Blocks),
		Fields:     cloneRecord(item.Fields),
		AuthorID:   actorID,
		ChangeNote: fmt.Sprintf("Workflow transition %s -> %s", prev.Status, target),
		CreatedAt:  now,
	})
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Content[id] = prev
		p.cms.Revisions[id] = prevRevs
		p.cms.mu.Unlock()
		return ContentItem{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "cms.status."+string(target), "cms:"+ct.Slug, item.ID,
		fmt.Sprintf("Transitioned %s %q to %s", ct.Slug, item.Title, target), nil); err != nil {
		return ContentItem{}, err
	}
	if target == StatusPublished {
		p.MaybeAutoAddPageToMenus(item)
		_, _ = p.DispatchWebhooks(ctx, item.TenantID, "cms.published", map[string]any{"item": item})
	}
	return item, nil
}

// RollbackContent restores a CMS ContentItem to targetRevision as a new immutable revision (N+1).
func (p *Panel) RollbackContent(ctx context.Context, pr *Principal, contentType, id string, targetRevision int) (ContentItem, error) {
	p.mu.RLock()
	ct, ok := p.contentTypes[Slugify(contentType)]
	customSpecs := make(map[string]CustomBlockSpec, len(p.customBlocks))
	for k, v := range p.customBlocks {
		customSpecs[k] = v
	}
	p.mu.RUnlock()
	if !ok {
		return ContentItem{}, ErrNotFound
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.RLock()
	existingItem, existsItem := p.cms.Content[id]
	p.cms.mu.RUnlock()
	if !existsItem || existingItem.Type != ct.Slug || (tid != "" && existingItem.TenantID != "" && existingItem.TenantID != tid) {
		return ContentItem{}, ErrNotFound
	}
	if err := p.checkContentAuthz(ctx, pr, "cms.rollback", ct, &existingItem, "", ""); err != nil {
		return ContentItem{}, err
	}

	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}
	now := time.Now().UTC()

	p.cms.mu.Lock()
	item, exists := p.cms.Content[id]
	if !exists || item.Type != ct.Slug || (tid != "" && item.TenantID != "" && item.TenantID != tid) {
		p.cms.mu.Unlock()
		return ContentItem{}, ErrNotFound
	}
	var target *ContentRevision
	for i := range p.cms.Revisions[id] {
		if p.cms.Revisions[id][i].Revision == targetRevision {
			cp := p.cms.Revisions[id][i]
			target = &cp
			break
		}
	}
	if target == nil {
		p.cms.mu.Unlock()
		return ContentItem{}, ErrNotFound
	}
	prev := item
	prevRevs := slices.Clone(p.cms.Revisions[id])

	item.Title = target.Title
	item.Slug = target.Slug
	item.Excerpt = target.Excerpt
	item.Blocks = slices.Clone(target.Blocks)
	rendered, _ := RenderBlocksHTMLWithCustom(ctx, item.Blocks, customSpecs)
	item.RenderedHTML = rendered
	item.Fields = cloneRecord(target.Fields)
	if len(target.TermIDs) > 0 {
		item.TermIDs = slices.Clone(target.TermIDs)
	}
	item.CurrentRevision++
	item.UpdatedAt = now

	p.cms.Content[id] = item
	p.cms.Revisions[id] = append(p.cms.Revisions[id], ContentRevision{
		Revision:   item.CurrentRevision,
		ContentID:  item.ID,
		Title:      item.Title,
		Slug:       item.Slug,
		Excerpt:    item.Excerpt,
		Status:     item.Status,
		Blocks:     slices.Clone(item.Blocks),
		Fields:     cloneRecord(item.Fields),
		AuthorID:   actorID,
		ChangeNote: fmt.Sprintf("Rolled back to revision v%d", targetRevision),
		CreatedAt:  now,
	})
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Content[id] = prev
		p.cms.Revisions[id] = prevRevs
		p.cms.mu.Unlock()
		return ContentItem{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "cms.rollback", "cms:"+ct.Slug, item.ID,
		fmt.Sprintf("Rolled back %q to revision v%d (now v%d)", item.Title, targetRevision, item.CurrentRevision),
		map[string]any{"restored_revision": targetRevision, "new_revision": item.CurrentRevision}); err != nil {
		return ContentItem{}, err
	}
	return item, nil
}

// PublishDueScheduled transitions all StatusScheduled CMS entries whose PublishAt <= now to StatusPublished.
// Designed for explicit invocation from CLI commands, cron/scheduler ticks, or HTTP actions (zero implicit goroutines).
func (p *Panel) PublishDueScheduled(ctx context.Context, pr *Principal, now time.Time) ([]ContentItem, error) {
	if pr != nil && !pr.IsSuperAdmin {
		if err := p.checkCapability(ctx, pr, "cms.publish_scheduled", "cms", "publish_posts"); err != nil {
			return nil, err
		}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	tid := effectiveTenantID(pr, true)

	p.cms.mu.Lock()
	var published []ContentItem
	for id, item := range p.cms.Content {
		if tid != "" && item.TenantID != "" && item.TenantID != tid {
			continue
		}
		if item.Status == StatusScheduled && item.PublishAt != nil && !item.PublishAt.After(now) {
			pubTime := now
			item.Status = StatusPublished
			item.PublishedAt = &pubTime
			item.PublishAt = nil
			item.CurrentRevision++
			item.UpdatedAt = now
			p.cms.Content[id] = item
			p.cms.Revisions[id] = append(p.cms.Revisions[id], ContentRevision{
				Revision:   item.CurrentRevision,
				ContentID:  item.ID,
				Title:      item.Title,
				Slug:       item.Slug,
				Excerpt:    item.Excerpt,
				Status:     StatusPublished,
				Blocks:     slices.Clone(item.Blocks),
				Fields:     cloneRecord(item.Fields),
				AuthorID:   "scheduled-publisher",
				ChangeNote: "Automatically published on schedule",
				CreatedAt:  now,
			})
			published = append(published, item)
		}
	}
	if len(published) > 0 {
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return nil, err
		}
	}
	p.cms.mu.Unlock()

	sort.Slice(published, func(i, j int) bool { return published[i].ID < published[j].ID })
	for _, it := range published {
		if err := p.recordAudit(ctx, pr, "cms.published.scheduled", "cms:"+it.Type, it.ID,
			fmt.Sprintf("Published scheduled %s %q", it.Type, it.Title), nil); err != nil {
			return nil, err
		}
		_, _ = p.DispatchWebhooks(ctx, it.TenantID, "cms.published", map[string]any{"item": it, "scheduled": true})
	}
	if dueUpdates, uErr := p.ApplyDueScheduledContentUpdates(ctx, pr, now); uErr == nil && len(dueUpdates) > 0 {
		published = append(published, dueUpdates...)
	}
	return published, nil
}

// ListContent returns filtered CMS ContentItems sorted newest-first.
func (p *Panel) ListContent(tenantID, contentType, statusFilter, search string) []ContentItem {
	needle := strings.ToLower(strings.TrimSpace(search))
	matchSite := p.contentSiteMatcher(tenantID)
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var out []ContentItem
	for _, it := range p.cms.Content {
		if contentType != "" && it.Type != contentType {
			continue
		}
		if !matchSite(it.TenantID) {
			continue
		}
		if statusFilter == "" {
			if it.Status == StatusTrash {
				continue
			}
		} else if string(it.Status) != statusFilter {
			continue
		}
		if needle != "" &&
			!strings.Contains(strings.ToLower(it.Title), needle) &&
			!strings.Contains(strings.ToLower(it.Slug), needle) &&
			!strings.Contains(strings.ToLower(it.Excerpt), needle) {
			continue
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

// GetContent retrieves a single CMS ContentItem and its revision history.
func (p *Panel) GetContent(tenantID, contentType, id string) (ContentItem, []ContentRevision, error) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	it, ok := p.cms.Content[id]
	if !ok || (contentType != "" && it.Type != contentType) || (tenantID != "" && it.TenantID != "" && it.TenantID != tenantID) {
		return ContentItem{}, nil, ErrNotFound
	}
	return it, slices.Clone(p.cms.Revisions[id]), nil
}

// DeleteContent deletes a CMS ContentItem and its revision history after confirmation and mandatory audit.
func (p *Panel) DeleteContent(ctx context.Context, pr *Principal, contentType, id string, confirmed bool) error {
	cType := Slugify(contentType)
	tid := effectiveTenantID(pr, true)
	p.mu.RLock()
	ct, hasCT := p.contentTypes[cType]
	p.mu.RUnlock()
	p.cms.mu.RLock()
	existingCheck, existsCheck := p.cms.Content[id]
	p.cms.mu.RUnlock()
	if !existsCheck || (cType != "" && existingCheck.Type != cType) || (tid != "" && existingCheck.TenantID != "" && existingCheck.TenantID != tid) {
		return ErrNotFound
	}
	if !hasCT {
		ct = ContentTypeSpec{Slug: existingCheck.Type}
	}
	if err := p.checkContentAuthz(ctx, pr, "cms.delete", ct, &existingCheck, StatusTrash, ""); err != nil {
		return err
	}
	if !confirmed {
		return ErrConfirmationRequired
	}

	p.cms.mu.Lock()
	existing, ok := p.cms.Content[id]
	if !ok || (cType != "" && existing.Type != cType) || (tid != "" && existing.TenantID != "" && existing.TenantID != tid) {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	oldRevs := p.cms.Revisions[id]
	delete(p.cms.Content, id)
	delete(p.cms.Revisions, id)
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Content[id] = existing
		p.cms.Revisions[id] = oldRevs
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()

	return p.recordAudit(ctx, pr, "cms.deleted", "cms:"+existing.Type, id, fmt.Sprintf("Deleted %s %q", existing.Type, existing.Title), nil)
}

// DeleteTerm deletes a Taxonomy Term (rejecting deletion with ErrConflict if child terms depend on it)
// and cleans up any TermIDs references across ContentItems.
func (p *Panel) DeleteTerm(ctx context.Context, pr *Principal, termID string) error {
	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	tm, ok := p.cms.Terms[termID]
	if !ok || (tid != "" && tm.TenantID != "" && tm.TenantID != tid) {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	p.cms.mu.Unlock()

	if err := p.checkCapability(ctx, pr, "taxonomy.delete", "taxonomy:"+tm.Taxonomy, "manage_categories"); err != nil {
		return err
	}

	defCatSlug := "uncategorized"
	if tm.Taxonomy == "category" {
		if wr := p.GetWritingSettings(tid); strings.TrimSpace(wr.DefaultPostCategory) != "" {
			defCatSlug = strings.TrimSpace(wr.DefaultPostCategory)
		}
		if tm.ID == defCatSlug || Slugify(tm.Slug) == Slugify(defCatSlug) {
			return fmt.Errorf("%w: cannot delete the default post category %q", ErrConflict, tm.Name)
		}
	}

	p.cms.mu.Lock()
	for _, other := range p.cms.Terms {
		if other.ParentID == termID {
			p.cms.mu.Unlock()
			return fmt.Errorf("%w: cannot delete term %q while child term %q references it", ErrConflict, tm.Name, other.Name)
		}
	}

	// Locate default category ID (if deleting a non-default category) so orphaned posts inherit it like WordPress.
	defaultCatID := ""
	catTermIDs := make(map[string]bool)
	if tm.Taxonomy == "category" {
		wantDef := Slugify(defCatSlug)
		for _, other := range p.cms.Terms {
			if other.ID == termID || other.Taxonomy != "category" {
				continue
			}
			if tid != "" && other.TenantID != "" && other.TenantID != tid {
				continue
			}
			catTermIDs[other.ID] = true
			if other.ID == defCatSlug || Slugify(other.Slug) == wantDef {
				defaultCatID = other.ID
			}
		}
	}

	delete(p.cms.Terms, termID)
	for cid, ci := range p.cms.Content {
		if slices.Contains(ci.TermIDs, termID) {
			nextTerms := slices.DeleteFunc(slices.Clone(ci.TermIDs), func(s string) bool { return s == termID })
			if tm.Taxonomy == "category" && ci.Type == "post" && defaultCatID != "" {
				hasRemainingCat := false
				for _, remID := range nextTerms {
					if catTermIDs[remID] {
						hasRemainingCat = true
						break
					}
				}
				if !hasRemainingCat {
					nextTerms = append(nextTerms, defaultCatID)
				}
			}
			ci.TermIDs = nextTerms
			p.cms.Content[cid] = ci
		}
	}
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Terms[termID] = tm
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()

	return p.recordAudit(ctx, pr, "taxonomy.term.deleted", "taxonomy:"+tm.Taxonomy, termID, fmt.Sprintf("Deleted %s term %q", tm.Taxonomy, tm.Name), nil)
}

// ListTerms returns all taxonomy terms for tenantID (optionally filtered by taxonomy slug).
func (p *Panel) ListTerms(tenantID, taxonomy string) []Term {
	return p.listTerms(tenantID, taxonomy)
}

// GetMenu retrieves a persisted NavigationMenu by tenantID and location slug.
func (p *Panel) GetMenu(tenantID, location string) (NavigationMenu, bool) {
	return p.getMenu(tenantID, location)
}

// ListMenus returns all persisted NavigationMenus for tenantID.
func (p *Panel) ListMenus(tenantID string) []NavigationMenu {
	return p.listMenus(tenantID)
}

// GetSettingsValues returns resolved settings values (with defaults applied) for tenantID.
func (p *Panel) GetSettingsValues(tenantID string) map[string]Record {
	return p.getSettingsValues(tenantID)
}

// CreateTerm adds a validated hierarchical or flat Taxonomy Term.
func (p *Panel) CreateTerm(ctx context.Context, pr *Principal, taxonomy, name, slug, parentID, desc string) (Term, error) {
	p.mu.RLock()
	tx, ok := p.taxonomies[Slugify(taxonomy)]
	p.mu.RUnlock()
	if !ok {
		return Term{}, ErrNotFound
	}
	if err := p.checkCapability(ctx, pr, "taxonomy.create", "taxonomy:"+tx.Slug, "manage_categories"); err != nil {
		return Term{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Term{}, errors.New("admin: term name is required")
	}
	if slug == "" {
		slug = Slugify(name)
	} else {
		slug = Slugify(slug)
	}
	parentID = strings.TrimSpace(parentID)
	if !tx.Hierarchical && parentID != "" {
		return Term{}, fmt.Errorf("admin: taxonomy %q is flat and does not allow parent_id", tx.Slug)
	}
	tid := effectiveTenantID(pr, true)
	id := newRandomID("trm")

	p.cms.mu.Lock()
	if err := validateTaxonomyParentNoCycle(p.cms.Terms, id, parentID, tx.Slug, tid); err != nil {
		p.cms.mu.Unlock()
		return Term{}, err
	}
	tm := Term{
		ID:          id,
		Taxonomy:    tx.Slug,
		TenantID:    tid,
		ParentID:    parentID,
		Name:        name,
		Slug:        slug,
		Description: strings.TrimSpace(desc),
		CreatedAt:   time.Now().UTC(),
	}
	p.cms.Terms[id] = tm
	if err := p.cms.persistLocked(); err != nil {
		delete(p.cms.Terms, id)
		p.cms.mu.Unlock()
		return Term{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "taxonomy.term.created", "taxonomy:"+tx.Slug, tm.ID,
		fmt.Sprintf("Created %s term %q", tx.Slug, tm.Name), nil); err != nil {
		return Term{}, err
	}
	return tm, nil
}

// SaveMenu validates and persists a NavigationMenu.
func (p *Panel) SaveMenu(ctx context.Context, pr *Principal, location, title string, items []MenuItem) (NavigationMenu, error) {
	if err := p.checkCapability(ctx, pr, "menu.save", "menu", "edit_theme_options"); err != nil {
		return NavigationMenu{}, err
	}
	loc := Slugify(location)
	if loc == "" {
		return NavigationMenu{}, errors.New("admin: menu location is required")
	}
	cloned := slices.Clone(items)
	if err := validateMenuDepthAndURLs(cloned, 1, make(map[string]bool)); err != nil {
		return NavigationMenu{}, err
	}
	tid := effectiveTenantID(pr, true)
	key := loc
	if tid != "" {
		key = tid + ":" + loc
	}
	mn := NavigationMenu{
		Location:  loc,
		TenantID:  tid,
		Title:     strings.TrimSpace(title),
		Items:     cloned,
		UpdatedAt: time.Now().UTC(),
	}
	p.cms.mu.Lock()
	p.cms.Menus[key] = mn
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return NavigationMenu{}, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "menu.saved", "menu", loc, fmt.Sprintf("Saved navigation menu %q", loc), nil); err != nil {
		return NavigationMenu{}, err
	}
	return mn, nil
}

// UpdateSettings validates and saves a SettingsGroup.
func (p *Panel) UpdateSettings(ctx context.Context, pr *Principal, groupSlug string, raw map[string]any) (Record, error) {
	p.mu.RLock()
	grp, ok := p.settings[Slugify(groupSlug)]
	p.mu.RUnlock()
	if !ok {
		return nil, ErrNotFound
	}
	if err := p.checkAuthz(ctx, pr, "settings.update", "settings:"+grp.Slug, grp.RequiredPermission, nil); err != nil {
		return nil, err
	}
	if grp.RequiredPermission == "" {
		if err := p.checkCapability(ctx, pr, "settings.update", "settings:"+grp.Slug, "manage_options"); err != nil {
			return nil, err
		}
	}
	coerced, verr := ValidateAndCoerceFields(grp.Fields, raw, false)
	if verr != nil {
		return nil, verr
	}
	tid := effectiveTenantID(pr, true)
	key := grp.Slug
	if tid != "" {
		key = tid + ":" + grp.Slug
	}
	p.cms.mu.Lock()
	p.cms.Settings[key] = coerced
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return nil, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "settings.updated", "settings:"+grp.Slug, grp.Slug,
		fmt.Sprintf("Updated settings group %q", grp.Title), coerced); err != nil {
		return nil, err
	}
	return cloneRecord(coerced), nil
}

// SearchGlobal performs unified search across navigation routes, permitted Back-Office Resources, CMS Content, Media, and custom SearchHooks.
func (p *Panel) SearchGlobal(ctx context.Context, pr *Principal, query string) ([]SearchHit, error) {
	q := strings.TrimSpace(query)
	low := strings.ToLower(q)
	tid := effectiveTenantID(pr, true)
	var hits []SearchHit

	// 1. Navigation shortcuts
	navItems := []SearchHit{
		{Kind: "nav", ID: "dashboard", Title: "Dashboard", URL: p.prefix},
		{Kind: "nav", ID: "profile", Title: "Your Profile", URL: p.prefix + "/profile"},
	}
	if p.PrincipalHasCapability(pr, "list_users") {
		navItems = append(navItems,
			SearchHit{Kind: "nav", ID: "users", Title: "Users Directory", URL: p.prefix + "/users"},
			SearchHit{Kind: "nav", ID: "roles", Title: "Roles & Capabilities", URL: p.prefix + "/roles"},
		)
	}
	if p.PrincipalHasCapability(pr, "manage_options") {
		navItems = append(navItems,
			SearchHit{Kind: "nav", ID: "webhooks", Title: "Webhooks & Event Dispatch", URL: p.prefix + "/webhooks"},
			SearchHit{Kind: "nav", ID: "settings", Title: "Settings", URL: p.prefix + "/settings"},
		)
	}
	if p.PrincipalHasCapability(pr, "view_site_health") {
		navItems = append(navItems,
			SearchHit{Kind: "nav", ID: "tools", Title: "Tools (Import / Export / Site Health)", URL: p.prefix + "/tools"},
			SearchHit{Kind: "nav", ID: "site_health", Title: "Site Health & Diagnostics", URL: p.prefix + "/tools/site-health"},
			SearchHit{Kind: "nav", ID: "audit", Title: "Audit Trail", URL: p.prefix + "/audit"},
		)
	}
	if !p.cfg.DisableCMS {
		navItems = append(navItems,
			SearchHit{Kind: "nav", ID: "analytics", Title: "Privacy Content Analytics", URL: p.prefix + "/analytics"},
		)
		if p.PrincipalHasCapability(pr, "edit_posts") {
			navItems = append(navItems,
				SearchHit{Kind: "nav", ID: "posts", Title: "All Posts", URL: p.prefix + "/cms/post"},
				SearchHit{Kind: "nav", ID: "booking", Title: "Bookings, Appointments & Calendar Workspace", URL: p.prefix + "/booking"},
				SearchHit{Kind: "nav", ID: "booking_availability", Title: "Provider Availability & Shifts", URL: p.prefix + "/booking/availability"},
				SearchHit{Kind: "nav", ID: "booking_services", Title: "Services, Routing Forms & Meeting Polls", URL: p.prefix + "/booking/services"},
				SearchHit{Kind: "nav", ID: "booking_events", Title: "Events Calendar Pro++, Tickets & SVG Seating", URL: p.prefix + "/booking/events"},
				SearchHit{Kind: "nav", ID: "booking_checkin", Title: "Live QR Door Check-In Desk", URL: p.prefix + "/booking/checkin"},
				SearchHit{Kind: "nav", ID: "booking_analytics", Title: "Booking & Event Revenue Analytics", URL: p.prefix + "/booking/analytics"},
			)
		}
		if p.PrincipalHasCapability(pr, "edit_pages") {
			navItems = append(navItems, SearchHit{Kind: "nav", ID: "pages", Title: "All Pages", URL: p.prefix + "/cms/page"})
		}
		if p.PrincipalHasCapability(pr, "upload_files") {
			navItems = append(navItems, SearchHit{Kind: "nav", ID: "media", Title: "Media Library", URL: p.prefix + "/media"})
		}
		if p.PrincipalHasCapability(pr, "moderate_comments") {
			navItems = append(navItems, SearchHit{Kind: "nav", ID: "comments", Title: "Comments & Moderation", URL: p.prefix + "/comments"})
		}
		if p.PrincipalHasCapability(pr, "manage_categories") {
			navItems = append(navItems, SearchHit{Kind: "nav", ID: "taxonomies", Title: "Categories & Tags", URL: p.prefix + "/taxonomies"})
		}
		if p.PrincipalHasCapability(pr, "edit_theme_options") {
			navItems = append(navItems,
				SearchHit{Kind: "nav", ID: "themes", Title: "Appearance — Themes", URL: p.prefix + "/themes"},
				SearchHit{Kind: "nav", ID: "themes_install", Title: "Appearance — Add New Theme", URL: p.prefix + "/themes/install"},
				SearchHit{Kind: "nav", ID: "site_editor", Title: "Appearance — Site Editor (FSE)", URL: p.prefix + "/site-editor"},
				SearchHit{Kind: "nav", ID: "customize", Title: "Appearance — Live Customizer", URL: p.prefix + "/customize"},
				SearchHit{Kind: "nav", ID: "widgets", Title: "Appearance — Widgets", URL: p.prefix + "/widgets"},
				SearchHit{Kind: "nav", ID: "menus", Title: "Appearance — Navigation Menus", URL: p.prefix + "/menus"},
				SearchHit{Kind: "nav", ID: "navigation", Title: "Appearance — Block Navigation (wp_navigation)", URL: p.prefix + "/navigation"},
				SearchHit{Kind: "nav", ID: "patterns", Title: "Appearance — Patterns", URL: p.prefix + "/patterns"},
				SearchHit{Kind: "nav", ID: "synced_blocks", Title: "Appearance — Synced Blocks (wp_block)", URL: p.prefix + "/synced-blocks"},
				SearchHit{Kind: "nav", ID: "fonts", Title: "Appearance — Fonts (Font Library)", URL: p.prefix + "/fonts"},
				SearchHit{Kind: "nav", ID: "theme_editor", Title: "Appearance — Theme File Editor", URL: p.prefix + "/theme-editor"},
			)
		}
		if p.PrincipalHasCapability(pr, "activate_plugins") || p.PrincipalHasCapability(pr, "manage_options") {
			navItems = append(navItems,
				SearchHit{Kind: "nav", ID: "plugins", Title: "Plugins — Installed Plugins", URL: p.prefix + "/plugins"},
				SearchHit{Kind: "nav", ID: "plugins_install", Title: "Plugins — Add New Plugin", URL: p.prefix + "/plugins/install"},
				SearchHit{Kind: "nav", ID: "plugin_editor", Title: "Plugins — Plugin File Editor", URL: p.prefix + "/plugin-editor"},
			)
		}
		if p.PrincipalHasCapability(pr, "manage_options") {
			navItems = append(navItems,
				SearchHit{Kind: "nav", ID: "about", Title: "Dashboard — About RawGo", URL: p.prefix + "/about"},
				SearchHit{Kind: "nav", ID: "update_core", Title: "Dashboard — Updates", URL: p.prefix + "/update-core"},
				SearchHit{Kind: "nav", ID: "site_health", Title: "Tools — Site Health", URL: p.prefix + "/tools/site-health"},
				SearchHit{Kind: "nav", ID: "maintenance", Title: "Tools — Maintenance & Recovery", URL: p.prefix + "/tools/maintenance"},
				SearchHit{Kind: "nav", ID: "search_replace", Title: "Tools — Search & Replace / WP-CLI", URL: p.prefix + "/tools/search-replace"},
				SearchHit{Kind: "nav", ID: "import", Title: "Tools — Import", URL: p.prefix + "/tools/import"},
				SearchHit{Kind: "nav", ID: "export", Title: "Tools — Export", URL: p.prefix + "/tools/export"},
				SearchHit{Kind: "nav", ID: "tax_converter", Title: "Tools — Categories & Tags Converter", URL: p.prefix + "/tools/tax-converter"},
				SearchHit{Kind: "nav", ID: "permalinks", Title: "Settings — Permalinks", URL: p.prefix + "/settings?group=permalinks"},
				SearchHit{Kind: "nav", ID: "privacy", Title: "Settings — Privacy", URL: p.prefix + "/privacy"},
				SearchHit{Kind: "nav", ID: "export_personal_data", Title: "Tools — Export Personal Data", URL: p.prefix + "/tools/export-personal-data"},
				SearchHit{Kind: "nav", ID: "erase_personal_data", Title: "Tools — Erase Personal Data", URL: p.prefix + "/tools/erase-personal-data"},
				SearchHit{Kind: "nav", ID: "forms", Title: "Form Builder & Submissions", URL: p.prefix + "/forms"},
				SearchHit{Kind: "nav", ID: "delivery", Title: "Headless Delivery, Feeds & Static Export", URL: p.prefix + "/delivery-console"},
				SearchHit{Kind: "nav", ID: "acf_field_groups", Title: "Custom Fields — Field Groups", URL: p.prefix + "/acf/field-groups"},
				SearchHit{Kind: "nav", ID: "acf_post_types", Title: "Custom Fields — Post Types (CPT Studio)", URL: p.prefix + "/acf/post-types"},
				SearchHit{Kind: "nav", ID: "acf_taxonomies", Title: "Custom Fields — Custom Taxonomies", URL: p.prefix + "/acf/taxonomies"},
				SearchHit{Kind: "nav", ID: "acf_options_pages", Title: "Custom Fields — Options Pages", URL: p.prefix + "/acf/options-pages"},
				SearchHit{Kind: "nav", ID: "acf_tools", Title: "Custom Fields — Local JSON & Go Types", URL: p.prefix + "/acf/tools"},
			)
			for _, op := range p.OptionsPages(tid) {
				navItems = append(navItems, SearchHit{
					Kind:     "options",
					ID:       "options:" + op.Slug,
					Title:    op.PageTitle,
					Subtitle: "Options Page",
					URL:      p.prefix + "/options/" + op.Slug,
				})
			}
		}
		if p.PrincipalHasCapability(pr, "edit_posts") {
			for _, ct := range p.ContentTypes() {
				if ct.Slug != "post" && ct.Slug != "page" {
					navItems = append(navItems, SearchHit{
						Kind:     "cpt",
						ID:       "cms:" + ct.Slug,
						Title:    ct.Title,
						Subtitle: "Custom Post Type",
						URL:      p.prefix + "/cms/" + ct.Slug,
					})
				}
			}
		}
	}
	for _, ni := range navItems {
		if low == "" || strings.Contains(strings.ToLower(ni.Title), low) {
			hits = append(hits, ni)
		}
	}

	// 2. Registered Resources & matching records
	for _, sp := range p.Resources() {
		if p.checkAuthz(ctx, pr, "viewAny", sp.Slug, sp.RequiredPermission, nil) != nil {
			continue
		}
		if low == "" || strings.Contains(strings.ToLower(sp.Title), low) || strings.Contains(sp.Slug, low) {
			hits = append(hits, SearchHit{
				Kind:  "resource",
				ID:    sp.Slug,
				Title: sp.Title,
				URL:   p.prefix + "/resources/" + sp.Slug,
			})
		}
		if low != "" {
			var sFields []string
			for _, f := range sp.Fields {
				if f.Searchable {
					sFields = append(sFields, f.Name)
				}
			}
			rtid := ""
			if sp.TenantScoped {
				rtid = tid
			}
			res, err := p.store.List(ctx, sp.Table, ListQuery{
				TenantID:         rtid,
				Search:           q,
				SearchableFields: sFields,
				Page:             1,
				PerPage:          5,
			})
			if err == nil {
				for _, rec := range res.Items {
					recID := fmt.Sprint(rec["id"])
					label := recID
					if len(sFields) > 0 && rec[sFields[0]] != nil {
						label = fmt.Sprintf("%v (%s)", rec[sFields[0]], recID)
					}
					hits = append(hits, SearchHit{
						Kind:     "record",
						ID:       recID,
						Title:    label,
						Subtitle: sp.Title,
						URL:      fmt.Sprintf("%s/resources/%s/%s", p.prefix, sp.Slug, url.PathEscape(recID)),
					})
				}
			}
		}
	}

	// 3. CMS Content & Media
	if !p.cfg.DisableCMS && low != "" {
		for _, it := range p.ListContent(tid, "", "", q) {
			hits = append(hits, SearchHit{
				Kind:     "content",
				ID:       it.ID,
				Title:    it.Title,
				Subtitle: fmt.Sprintf("%s · %s", it.Type, it.Status),
				URL:      fmt.Sprintf("%s/cms/%s/%s", p.prefix, it.Type, url.PathEscape(it.ID)),
			})
		}
		if mediaItems, err := p.media.List(ctx, tid, q); err == nil {
			for i, m := range mediaItems {
				if i >= 5 {
					break
				}
				hits = append(hits, SearchHit{
					Kind:     "media",
					ID:       m.ID,
					Title:    m.Filename,
					Subtitle: m.MIMEType,
					URL:      p.prefix + "/media?q=" + url.QueryEscape(m.Filename),
				})
			}
		}
	}

	// 4. Custom SearchHooks (e.g., SQLite FTS5 / BM25)
	p.mu.RLock()
	hooks := slices.Clone(p.searchHooks)
	p.mu.RUnlock()
	for _, fn := range hooks {
		if extra, err := fn(ctx, pr, q); err == nil {
			hits = append(hits, extra...)
		}
	}
	return hits, nil
}

// ServeHTTP dispatches all HTML UI, embedded assets, and JSON REST API endpoints under p.Prefix().
func (p *Panel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, p.prefix)
	if rel == r.URL.Path && r.URL.Path != p.prefix {
		http.NotFound(w, r)
		return
	}
	if rel == "" {
		rel = "/"
	}

	// 1. Static embedded CSS/JS & hosted Font Library assets (no admission slot / auth required so login/error pages style cleanly)
	if strings.HasPrefix(rel, "/assets/fonts/") {
		p.ServeHostedFontAssetHTTP(w, r, r.URL.Query().Get("tenant"), strings.TrimPrefix(rel, "/assets/fonts/"))
		return
	}
	if strings.HasPrefix(rel, "/assets/") {
		p.serveEmbeddedAsset(w, r, strings.TrimPrefix(rel, "/assets/"))
		return
	}

	// V10: route admin requests into the operator's active staging sandbox (rawgo_admin_env cookie).
	if p.v10StagingDelegate(w, r, rel) {
		return
	}

	isSPA := IsAdminSPARequest(r)
	isPrefetch := IsAdminPrefetchRequest(r)
	if p.rtHub != nil {
		p.rtHub.totalRequests.Add(1)
		if isSPA {
			p.rtHub.spaNavigations.Add(1)
		}
		if isPrefetch {
			p.rtHub.prefetchRequests.Add(1)
		}
	}

	if isPrefetch && r.Method != http.MethodGet && r.Method != http.MethodHead {
		applyAdminSecurityHeaders(w, p.prefix, false)
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "prefetch allowed only for GET/HEAD", http.StatusMethodNotAllowed)
		return
	}
	if isSPA || isPrefetch || rel == "/api/events" {
		if err := validateAdminFetchMetadata(r); err != nil {
			if p.rtHub != nil {
				p.rtHub.crossSiteBlocked.Add(1)
			}
			applyAdminSecurityHeaders(w, p.prefix, false)
			writeJSONError(w, http.StatusForbidden, "CROSS_SITE_FORBIDDEN", err.Error(), nil)
			return
		}
	}

	// 1b. Real-Time SSE stream (/admin/api/events) uses its own bounded SSE client pool rather than holding an inFlightSem slot.
	if rel == "/api/events" {
		applyAdminSecurityHeaders(w, p.prefix, false)
		pr, authErr := p.resolvePrincipal(r)
		if authErr != nil || (pr == nil && !p.cfg.AllowUnauthenticated) {
			writeJSONError(w, http.StatusUnauthorized, "UNAUTHENTICATED", ErrUnauthenticated.Error(), nil)
			return
		}
		if pr == nil && p.cfg.AllowUnauthenticated {
			pr = &Principal{ID: "local-dev", Name: "Local Operator", IsSuperAdmin: true}
		}
		if acctErr := p.enforceAccountActive(pr); acctErr != nil {
			writeDomainError(w, acctErr)
			return
		}
		p.serveRealtimeSSE(w, r, pr)
		return
	}

	// 2. Bounded admission concurrency bulkhead
	select {
	case p.inFlightSem <- struct{}{}:
		defer func() { <-p.inFlightSem }()
	default:
		applyAdminSecurityHeaders(w, p.prefix, false)
		w.Header().Set("Retry-After", "1")
		writeJSONError(w, http.StatusTooManyRequests, "OVERLOADED", ErrOverloaded.Error(), nil)
		return
	}

	applyAdminSecurityHeaders(w, p.prefix, false)
	isAPI := strings.HasPrefix(rel, "/api/") || wantsJSON(r)

	// 2b. Signed/Session Theme & Draft Preview link, Headless Delivery API, Syndication Feeds, Public Forms, and Public Comments
	if rel == "/preview" && r.Method == http.MethodGet && !p.cfg.DisableCMS {
		if strings.TrimSpace(r.URL.Query().Get("token")) != "" {
			p.serveSignedPreview(w, r)
		} else {
			p.serveAuthenticatedPreview(w, r)
		}
		return
	}
	if rel == "/beacon" && !p.cfg.DisableCMS {
		p.servePrivacyBeacon(w, r)
		return
	}
	if strings.HasPrefix(rel, "/delivery/") && !p.cfg.DisableCMS {
		p.serveDeliveryAPI(w, r, strings.TrimPrefix(rel, "/delivery"))
		return
	}
	if strings.HasPrefix(rel, "/feeds/") && !p.cfg.DisableCMS {
		feedReq := r.Clone(r.Context())
		feedReq.URL.Path = "/" + strings.TrimPrefix(rel, "/feeds/")
		p.PublicSyndicationHandler(p.cfg.SiteURL, r.URL.Query().Get("tenant_id")).ServeHTTP(w, feedReq)
		return
	}
	if strings.HasPrefix(rel, "/public-forms/") && !p.cfg.DisableCMS {
		segs := splitCleanSegments(strings.TrimPrefix(rel, "/public-forms"))
		if len(segs) == 1 {
			p.servePublicFormBySlug(w, r, r.URL.Query().Get("tenant_id"), segs[0])
			return
		}
	}
	if strings.HasPrefix(rel, "/public-content-forms/") && !p.cfg.DisableCMS {
		segs := splitCleanSegments(strings.TrimPrefix(rel, "/public-content-forms"))
		if len(segs) == 1 {
			p.servePublicContentFormBySlug(w, r, r.URL.Query().Get("tenant_id"), segs[0])
			return
		}
	}
	if strings.HasPrefix(rel, "/public-comments/") && !p.cfg.DisableCMS {
		segs := splitCleanSegments(strings.TrimPrefix(rel, "/public-comments"))
		if len(segs) == 1 {
			p.servePublicCommentsByContentID(w, r, r.URL.Query().Get("tenant_id"), segs[0])
			return
		}
	}
	// V9: public/gated Document Library delivery (/dl/<slug>, /dl/file/<id>) and token-scoped presigned uploads.
	if strings.HasPrefix(rel, "/dl/") && !p.cfg.DisableCMS {
		p.serveV9Delivery(w, r, strings.TrimPrefix(rel, "/dl"))
		return
	}
	if strings.HasPrefix(rel, "/api/storage/presigned-upload/") && r.Method == http.MethodPut {
		p.serveV9PresignedPUT(w, r, strings.TrimPrefix(rel, "/api/storage/presigned-upload/"))
		return
	}

	// 2c. Native WordPress Login, Registration, Lost-Password, Logout & Recovery Mode (`/admin/login`, `/admin/wp-login`, `/admin/logout`, `/admin/recovery-mode`)
	if !isAPI && p.serveWPRecoveryModeEntryHTTP(w, r, rel) {
		return
	}
	if !isAPI && p.serveWPPasskeyLoginEndpointsHTTP(w, r, rel) {
		return
	}
	if !isAPI && p.serveWPLoginAndLogoutHTTP(w, r, rel) {
		return
	}

	// 3. Resolve Principal & verify active account/session epoch
	var (
		pr             *Principal
		authErr        error
		viaAppPassword bool
	)
	if isAPI {
		if appPr, ok := p.AuthenticateApplicationPasswordRequest(r); ok {
			pr = appPr
			viaAppPassword = true
			r = r.WithContext(context.WithValue(r.Context(), appPasswordAuthCtxKey{}, true))
		}
	}
	if !viaAppPassword {
		pr, authErr = p.resolvePrincipal(r)
	}
	if authErr != nil || (pr == nil && !p.cfg.AllowUnauthenticated) {
		if !isAPI && strings.TrimSpace(p.cfg.LoginURL) != "" {
			if isSPA {
				writeAdminSPAForceReload(w, p.cfg.LoginURL)
				return
			}
			http.Redirect(w, r, p.cfg.LoginURL, http.StatusSeeOther)
			return
		}
		writeJSONError(w, http.StatusUnauthorized, "UNAUTHENTICATED", ErrUnauthenticated.Error(), nil)
		return
	}
	if pr == nil && p.cfg.AllowUnauthenticated {
		pr = &Principal{ID: "local-dev", Name: "Local Operator", IsSuperAdmin: true}
	}
	if acctErr := p.enforceAccountActive(pr); acctErr != nil {
		if errors.Is(acctErr, ErrUnauthenticated) && !isAPI && strings.TrimSpace(p.cfg.LoginURL) != "" {
			if isSPA {
				writeAdminSPAForceReload(w, p.cfg.LoginURL)
				return
			}
			http.Redirect(w, r, p.cfg.LoginURL, http.StatusSeeOther)
			return
		}
		writeDomainError(w, acctErr)
		return
	}
	if !isAPI && !p.checkClientSPAEpoch(r, pr) {
		target := p.cfg.LoginURL
		if strings.TrimSpace(target) == "" {
			target = p.prefix
		}
		writeAdminSPAForceReload(w, target)
		return
	}

	// 4. Enforce CSRF on state-changing requests (stateless HTTP Basic Application Password API calls are exempt)
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
		if !p.cfg.DisableCSRF && !viaAppPassword && (p.cfg.CSRFExemptFunc == nil || !p.cfg.CSRFExemptFunc(r, pr)) {
			isMultipart := strings.HasPrefix(rel, "/media") || strings.HasPrefix(rel, "/api/media") || strings.HasPrefix(rel, "/tools/import") || strings.HasPrefix(rel, "/synced-blocks") || strings.HasPrefix(rel, "/fonts")
			if !p.verifyRequestCSRF(w, r, pr, isMultipart) {
				writeJSONError(w, http.StatusForbidden, "INVALID_CSRF", ErrInvalidCSRF.Error(), nil)
				return
			}
		}
	}

	if strings.HasPrefix(rel, "/api/") {
		p.serveAPI(w, r, pr, strings.TrimPrefix(rel, "/api"))
		return
	}
	p.serveHTMLWithSDSPA(w, r, pr, rel)
}

func (p *Panel) resolvePrincipal(r *http.Request) (*Principal, error) {
	basePr, err := p.resolveBasePrincipal(r)
	if err != nil || basePr == nil {
		return basePr, err
	}
	if p.IsNetworkSuperAdmin(basePr) {
		if ck, cErr := r.Cookie("rg_network_site"); cErr == nil && ck != nil && strings.TrimSpace(ck.Value) != "" {
			if site, ok := p.GetNetworkSite(ck.Value); ok {
				cp := *basePr
				cp.TenantID = site.Slug
				return &cp, nil
			}
		}
	}
	return basePr, nil
}

func (p *Panel) resolveBasePrincipal(r *http.Request) (*Principal, error) {
	if pr, ok := PrincipalFromContext(r.Context()); ok {
		return pr, nil
	}
	if sessionPr, ok := p.AuthenticateLoginSessionCookie(r); ok {
		return sessionPr, nil
	}
	if p.cfg.Authenticator != nil {
		return p.cfg.Authenticator.Authenticate(r)
	}
	return nil, nil
}

func (p *Panel) verifyRequestCSRF(w http.ResponseWriter, r *http.Request, pr *Principal, isUpload bool) bool {
	if tok := strings.TrimSpace(r.Header.Get("X-CSRF-Token")); tok != "" {
		return p.csrf.Verify(pr, tok)
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxUpBytes+65536)
		if err := r.ParseMultipartForm(4 * 1024 * 1024); err != nil {
			return false
		}
		return p.csrf.Verify(pr, r.FormValue("_csrf"))
	}
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		if err := r.ParseForm(); err != nil {
			return false
		}
		return p.csrf.Verify(pr, r.FormValue("_csrf"))
	}
	if isUpload {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxUpBytes+65536)
		if err := r.ParseMultipartForm(4 * 1024 * 1024); err != nil {
			return false
		}
		return p.csrf.Verify(pr, r.FormValue("_csrf"))
	}
	return false
}

func (p *Panel) serveEmbeddedAsset(w http.ResponseWriter, r *http.Request, name string) {
	if strings.Contains(name, "..") || strings.Contains(name, "/") {
		http.NotFound(w, nil)
		return
	}
	if name == "admin-theme.css" {
		p.serveAdminThemeStylesheetHTTP(w, r)
		return
	}
	if name == "public-theme.css" {
		tid := ""
		thID := ""
		draft := false
		if r != nil {
			tid = strings.TrimSpace(r.URL.Query().Get("tenant"))
			thID = Slugify(r.URL.Query().Get("theme"))
			draft = r.URL.Query().Get("draft") == "1"
		}
		p.ServePublicThemeStylesheetHTTP(w, r, tid, thID, draft)
		return
	}
	raw, err := embeddedAssets.ReadFile("assets/" + name)
	if err != nil {
		http.NotFound(w, nil)
		return
	}
	sum := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	if r != nil && strings.TrimSpace(r.URL.Query().Get("ver")) == "" {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600, must-revalidate")
	}
	applyAdminSecurityHeaders(w, p.prefix, true)
	if r != nil && r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	ext := filepath.Ext(name)
	ct := mime.TypeByExtension(ext)
	if ext == ".css" {
		ct = "text/css; charset=utf-8"
	} else if ext == ".js" {
		ct = "application/javascript; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (p *Panel) serveAPI(w http.ResponseWriter, r *http.Request, pr *Principal, apiPath string) {
	ctx := r.Context()
	segs := splitCleanSegments(apiPath)

	// GET /admin/api/dashboard
	if p.serveV16ThemeAPIRoutes(w, r, pr, segs) {
		return
	}
	if len(segs) == 1 && segs[0] == "dashboard" && r.Method == http.MethodGet {
		widgets := p.resolveVisibleWidgets(ctx, pr)
		audits, _ := p.audit.List(ctx, effectiveTenantID(pr, true), 15, "")
		writeJSON(w, http.StatusOK, map[string]any{"widgets": widgets, "recent_audit": audits})
		return
	}

	// GET /admin/api/search
	if len(segs) == 1 && segs[0] == "search" && r.Method == http.MethodGet {
		hits, err := p.SearchGlobal(ctx, pr, r.URL.Query().Get("q"))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": hits})
		return
	}

	// /admin/api/resources...
	if len(segs) >= 1 && segs[0] == "resources" {
		p.serveResourcesAPI(w, r, pr, segs[1:])
		return
	}

	if p.serveV8RealtimeAndLocksAPI(w, r, pr, segs) {
		return
	}
	if p.serveV13API(w, r, pr, segs) {
		return
	}
	if p.serveV14API(w, r, pr, segs) {
		return
	}
	if p.serveV33PasskeysAPI(w, r, pr, segs) {
		return
	}
	if p.serveV15API(w, r, pr, segs) {
		return
	}

	// /admin/api/cms...
	if len(segs) >= 1 && segs[0] == "cms" && !p.cfg.DisableCMS {
		p.serveCMSAPI(w, r, pr, segs[1:])
		return
	}

	// /admin/api/media...
	if len(segs) >= 1 && segs[0] == "media" && !p.cfg.DisableCMS {
		p.serveMediaAPI(w, r, pr, segs[1:])
		return
	}

	// /admin/api/taxonomies/{tax}/terms
	if len(segs) == 3 && segs[0] == "taxonomies" && segs[2] == "terms" && !p.cfg.DisableCMS {
		taxSlug := segs[1]
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"terms": p.listTerms(effectiveTenantID(pr, true), taxSlug)})
			return
		}
		if r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			tm, err := p.CreateTerm(ctx, pr, taxSlug, fmt.Sprint(body["name"]), strOrEmpty(body["slug"]), strOrEmpty(body["parent_id"]), strOrEmpty(body["description"]))
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"term": tm})
			return
		}
	}

	// PUT/PATCH/DELETE /admin/api/taxonomies/{taxonomy}/terms/{id}
	if len(segs) == 4 && segs[0] == "taxonomies" && segs[2] == "terms" && !p.cfg.DisableCMS {
		if r.Method == http.MethodDelete {
			if err := p.DeleteTerm(ctx, pr, segs[3]); err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": segs[3]})
			return
		}
		if r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			tm, err := p.UpdateTerm(ctx, pr, segs[3], strOrEmpty(body["name"]), strOrEmpty(body["slug"]), strOrEmpty(body["parent_id"]), strOrEmpty(body["description"]))
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"term": tm})
			return
		}
	}

	// POST /admin/api/taxonomies/{taxonomy}/bulk-delete
	if len(segs) == 3 && segs[0] == "taxonomies" && segs[2] == "bulk-delete" && r.Method == http.MethodPost && !p.cfg.DisableCMS {
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return
		}
		n, err := p.BulkDeleteTerms(ctx, pr, anySliceToStrings(body["ids"]))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted_count": n})
		return
	}

	// /admin/api/menus/{location}
	if len(segs) == 2 && segs[0] == "menus" && !p.cfg.DisableCMS {
		loc := segs[1]
		if r.Method == http.MethodGet {
			mn, ok := p.getMenu(effectiveTenantID(pr, true), loc)
			if !ok {
				writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "menu not found", nil)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"menu": mn})
			return
		}
		if r.Method == http.MethodPut || r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var payload struct {
				Title string     `json:"title"`
				Items []MenuItem `json:"items"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			mn, err := p.SaveMenu(ctx, pr, loc, payload.Title, payload.Items)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"menu": mn})
			return
		}
	}

	// /admin/api/settings/{group}
	if len(segs) == 2 && segs[0] == "settings" {
		grp := segs[1]
		if r.Method == http.MethodGet {
			vals := p.getSettingsValues(effectiveTenantID(pr, true))[grp]
			writeJSON(w, http.StatusOK, map[string]any{"group": grp, "values": vals})
			return
		}
		if r.Method == http.MethodPut || r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			saved, err := p.UpdateSettings(ctx, pr, grp, body)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"group": grp, "values": saved})
			return
		}
	}

	// GET /admin/api/audit and GET /admin/api/audit/export.csv
	if len(segs) >= 1 && segs[0] == "audit" && r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "audit.view", "audit", "view_site_health"); err != nil {
			writeDomainError(w, err)
			return
		}
		limit := parsePageInt(r.URL.Query().Get("limit"), 200)
		entries, err := p.audit.List(ctx, effectiveTenantID(pr, true), limit, r.URL.Query().Get("resource"))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if actor := strings.TrimSpace(r.URL.Query().Get("actor")); actor != "" {
			entries = slices.DeleteFunc(entries, func(e AuditEntry) bool {
				return !strings.Contains(strings.ToLower(e.ActorID), strings.ToLower(actor))
			})
		}
		if len(segs) == 2 && segs[1] == "export.csv" {
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="audit-log.csv"`)
			cw := csv.NewWriter(w)
			_ = cw.Write([]string{"id", "timestamp_utc", "actor_id", "tenant_id", "event", "resource", "record_id", "summary"})
			for _, e := range entries {
				_ = cw.Write([]string{
					SanitizeCSVCell(e.ID),
					e.Timestamp.UTC().Format(time.RFC3339),
					SanitizeCSVCell(e.ActorID),
					SanitizeCSVCell(e.TenantID),
					SanitizeCSVCell(e.Event),
					SanitizeCSVCell(e.Resource),
					SanitizeCSVCell(e.RecordID),
					SanitizeCSVCell(e.Summary),
				})
			}
			cw.Flush()
			return
		}
		if len(segs) == 1 {
			writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
			return
		}
	}

	// V3 API: /admin/api/forms, /admin/api/webhooks, /admin/api/delivery/tokens, /admin/api/export/static.tar.gz
	if len(segs) >= 1 && segs[0] == "forms" && !p.cfg.DisableCMS {
		tid := effectiveTenantID(pr, true)
		if len(segs) == 1 && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"forms": p.ListForms(tid)})
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var spec FormSpec
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			saved, err := p.SaveForm(ctx, pr, spec)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"form": saved})
			return
		}
		if len(segs) == 3 && segs[2] == "submissions" && r.Method == http.MethodGet {
			subs := p.ListFormSubmissions(tid, segs[1], r.URL.Query().Get("status"))
			writeJSON(w, http.StatusOK, map[string]any{"submissions": subs, "total": len(subs)})
			return
		}
		if len(segs) == 4 && segs[2] == "submissions" && segs[3] == "export.csv" && r.Method == http.MethodGet {
			fm, ok := p.GetForm(tid, segs[1])
			if !ok {
				writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "form not found", nil)
				return
			}
			exportSubmissionsCSV(w, fm, p.ListFormSubmissions(tid, fm.Slug, r.URL.Query().Get("status")))
			return
		}
		if len(segs) == 4 && segs[1] == "submissions" && segs[3] == "status" && r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			updated, err := p.UpdateFormSubmissionStatus(ctx, pr, segs[2], strOrEmpty(body["status"]))
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"submission": updated})
			return
		}
	}

	if len(segs) >= 1 && segs[0] == "webhooks" {
		tid := effectiveTenantID(pr, true)
		if len(segs) == 1 && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"webhooks": p.ListWebhooks(tid)})
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var ep WebhookEndpoint
			if err := json.NewDecoder(r.Body).Decode(&ep); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			saved, err := p.RegisterWebhook(ctx, pr, ep)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"webhook": saved})
			return
		}
		if len(segs) == 2 && r.Method == http.MethodDelete {
			if err := p.DeleteWebhook(ctx, pr, segs[1]); err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": segs[1]})
			return
		}
		if len(segs) == 3 && segs[2] == "ping" && r.Method == http.MethodPost {
			receipts, err := p.DispatchWebhooks(ctx, tid, "webhook.ping", map[string]any{"ping": true, "webhook_id": segs[1]})
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"deliveries": receipts})
			return
		}
	}

	if len(segs) == 2 && segs[0] == "delivery" && segs[1] == "tokens" && r.Method == http.MethodPost && !p.cfg.DisableCMS {
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return
		}
		var types []string
		if rawT, ok := body["allowed_types"].([]any); ok {
			for _, v := range rawT {
				types = append(types, fmt.Sprint(v))
			}
		}
		tok, err := p.IssueDeliveryToken(pr, strOrEmpty(body["name"]), types, 30*24*time.Hour)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"token": tok})
		return
	}

	if len(segs) == 2 && segs[0] == "export" && segs[1] == "static.tar.gz" && r.Method == http.MethodGet && !p.cfg.DisableCMS {
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", `attachment; filename="rawgo-static-site.tar.gz"`)
		_, _ = p.ExportStaticSiteTARGZ(ctx, pr, StaticExportOptions{
			SiteURL:  p.cfg.SiteURL,
			TenantID: effectiveTenantID(pr, true),
			ThemeID:  r.URL.Query().Get("theme"),
		}, w)
		return
	}

	// V4 API: GET /admin/api/analytics and POST /admin/api/ai/assist
	if len(segs) == 1 && segs[0] == "analytics" && r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, p.AnalyticsReport(effectiveTenantID(pr, true)))
		return
	}
	if len(segs) == 2 && segs[0] == "ai" && segs[1] == "assist" && r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		var req AssistRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return
		}
		res, err := p.RunEditorialAssist(ctx, pr, req)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	if p.serveV5APIRoutes(w, r, pr, segs) {
		return
	}
	if p.serveV6APIRoutes(w, r, pr, segs) {
		return
	}
	if p.serveV7APIRoutes(w, r, pr, segs) {
		return
	}
	if p.serveV9APIRoutes(w, r, pr, segs) {
		return
	}
	if p.serveV10APIRoutes(w, r, pr, segs) {
		return
	}
	if p.serveV11APIRoutes(w, r, pr, segs) {
		return
	}
	if p.serveV12APIRoutes(w, r, pr, segs) {
		return
	}

	// V24 WordPress Heartbeat API (`POST /admin/api/heartbeat`)
	if len(segs) == 1 && segs[0] == "heartbeat" && r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		var req HeartbeatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return
		}
		writeJSON(w, http.StatusOK, p.ProcessHeartbeat(ctx, pr, req))
		return
	}

	writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "admin API endpoint not found", nil)
}

func (p *Panel) serveResourcesAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) {
	ctx := r.Context()
	if len(segs) == 0 && r.Method == http.MethodGet {
		visible := make([]ResourceSpec, 0)
		for _, sp := range p.Resources() {
			if p.checkAuthz(ctx, pr, "viewAny", sp.Slug, sp.RequiredPermission, nil) == nil {
				visible = append(visible, sp)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"resources": visible})
		return
	}

	slug := segs[0]
	spec, ok := p.LookupResource(slug)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "RESOURCE_NOT_FOUND", "admin resource not registered", nil)
		return
	}

	// /admin/api/resources/{slug}
	if len(segs) == 1 {
		switch r.Method {
		case http.MethodGet:
			if err := p.checkAuthz(ctx, pr, "viewAny", spec.Slug, spec.RequiredPermission, nil); err != nil {
				writeDomainError(w, err)
				return
			}
			lq := p.buildListQuery(r, pr, spec)
			res, err := p.store.List(ctx, spec.Table, lq)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
		case http.MethodPost:
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			created, err := p.CreateRecord(ctx, pr, slug, body)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"item": created})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	// /admin/api/resources/{slug}/export.csv or export.json
	if len(segs) == 2 && (segs[1] == "export.csv" || segs[1] == "export.json") && r.Method == http.MethodGet {
		if err := p.checkAuthz(ctx, pr, "export", spec.Slug, spec.RequiredPermission, nil); err != nil {
			writeDomainError(w, err)
			return
		}
		lq := p.buildListQuery(r, pr, spec)
		lq.Page = 1
		lq.PerPage = 500
		res, err := p.store.List(ctx, spec.Table, lq)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if segs[1] == "export.json" {
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", spec.Slug+".json"))
			writeJSON(w, http.StatusOK, res.Items)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", spec.Slug+".csv"))
		cw := csv.NewWriter(w)
		headers := []string{"id"}
		for _, f := range spec.Fields {
			headers = append(headers, f.Name)
		}
		_ = cw.Write(headers)
		for _, rec := range res.Items {
			row := make([]string, len(headers))
			for i, col := range headers {
				if rec[col] != nil {
					row[i] = SanitizeCSVCell(fmt.Sprint(rec[col]))
				}
			}
			_ = cw.Write(row)
		}
		cw.Flush()
		return
	}

	// POST /admin/api/resources/{slug}/bulk/{action}
	if len(segs) == 3 && segs[1] == "bulk" && r.Method == http.MethodPost {
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return
		}
		var ids []string
		if rawIDs, ok := body["ids"].([]any); ok {
			for _, v := range rawIDs {
				ids = append(ids, fmt.Sprint(v))
			}
		}
		confirmed := body["confirm"] == true || r.URL.Query().Get("confirm") == "true"
		out, err := p.ExecuteAction(ctx, pr, slug, segs[2], ids, body, confirmed)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"action": segs[2], "result": out})
		return
	}

	id := segs[1]
	// POST /admin/api/resources/{slug}/{id}/transition
	if len(segs) == 3 && segs[2] == "transition" && r.Method == http.MethodPost {
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return
		}
		updated, err := p.TransitionRecord(ctx, pr, slug, id, strOrEmpty(body["state"]))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"item": updated})
		return
	}

	// POST /admin/api/resources/{slug}/{id}/actions/{action}
	if len(segs) == 4 && segs[2] == "actions" && r.Method == http.MethodPost {
		var body map[string]any
		if r.ContentLength > 0 {
			var err error
			body, err = decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
		}
		confirmed := (body != nil && body["confirm"] == true) || r.URL.Query().Get("confirm") == "true"
		out, err := p.ExecuteAction(ctx, pr, slug, segs[3], []string{id}, body, confirmed)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"action": segs[3], "id": id, "result": out})
		return
	}

	if len(segs) == 2 {
		switch r.Method {
		case http.MethodGet:
			tid := effectiveTenantID(pr, spec.TenantScoped)
			rec, err := p.store.Get(ctx, spec.Table, tid, id)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			if err := p.checkAuthz(ctx, pr, "view", spec.Slug, spec.RequiredPermission, rec); err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"item": rec})
		case http.MethodPatch, http.MethodPut:
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			updated, err := p.UpdateRecord(ctx, pr, slug, id, body, r.Method == http.MethodPatch)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"item": updated})
		case http.MethodDelete:
			confirmed := r.URL.Query().Get("confirm") == "true"
			if !confirmed && r.ContentLength > 0 {
				if body, err := decodeJSONMap(w, r, p.maxReqBytes); err == nil && body["confirm"] == true {
					confirmed = true
				}
			}
			if err := p.DeleteRecord(ctx, pr, slug, id, confirmed); err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "resource endpoint not found", nil)
}

func (p *Panel) serveCMSAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) {
	ctx := r.Context()
	if len(segs) == 1 && segs[0] == "publish-scheduled" && r.Method == http.MethodPost {
		published, err := p.PublishDueScheduled(ctx, pr, time.Now().UTC())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"published_count": len(published), "items": published})
		return
	}
	if len(segs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"content_types": p.ContentTypes()})
		return
	}
	cType := segs[0]
	if p.serveV5CMSAPIRoutes(w, r, pr, cType, segs) {
		return
	}
	if len(segs) == 1 {
		if r.Method == http.MethodGet {
			reqCap := "edit_posts"
			if Slugify(cType) == "page" {
				reqCap = "edit_pages"
			}
			if err := p.checkCapability(ctx, pr, "cms.list", "cms:"+Slugify(cType), reqCap); err != nil {
				writeDomainError(w, err)
				return
			}
			res := p.QueryContent(pr, ContentListQuery{
				TenantID:    effectiveTenantID(pr, true),
				ContentType: cType,
				Status:      r.URL.Query().Get("status"),
				AuthorID:    r.URL.Query().Get("author"),
				TermID:      r.URL.Query().Get("term"),
				Month:       r.URL.Query().Get("month"),
				Search:      r.URL.Query().Get("q"),
				SortField:   r.URL.Query().Get("sort"),
				SortDesc:    !strings.EqualFold(r.URL.Query().Get("dir"), "asc"),
				Page:        parsePageInt(r.URL.Query().Get("page"), 1),
				PerPage:     parsePageInt(r.URL.Query().Get("per_page"), 100),
			})
			items := res.Items
			if items == nil {
				items = []ContentItem{}
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"items":            items,
				"total":            res.Total,
				"page":             res.Page,
				"total_pages":      res.TotalPages,
				"counts":           res.Counts,
				"comment_counts":   res.CommentCounts,
				"available_months": res.AvailableMonths,
			})
			return
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var in ContentInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			created, err := p.SaveContent(ctx, pr, cType, "", in)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"item": created})
			return
		}
	}

	id := segs[1]
	if len(segs) == 2 {
		switch r.Method {
		case http.MethodGet:
			it, revs, err := p.GetContent(effectiveTenantID(pr, true), cType, id)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			p.mu.RLock()
			ctSpec := p.contentTypes[Slugify(cType)]
			p.mu.RUnlock()
			if err := p.checkContentAuthz(ctx, pr, "cms.read", ctSpec, &it, "", ""); err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"item": it, "revisions": revs})
		case http.MethodPut, http.MethodPatch, http.MethodPost:
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var in ContentInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			saved, err := p.SaveContent(ctx, pr, cType, id, in)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"item": saved})
		case http.MethodDelete:
			confirmed := r.URL.Query().Get("confirm") == "true"
			if err := p.DeleteContent(ctx, pr, cType, id, confirmed); err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	if len(segs) == 3 && segs[2] == "collab" {
		docKey := cType + ":" + id
		if r.Method == http.MethodGet {
			since, _ := strconv.ParseUint(r.URL.Query().Get("since"), 10, 64)
			if pr != nil && pr.ID != "" {
				_, _ = p.collab.Heartbeat(ctx, docKey, CollabPeer{
					ActorID: pr.ID,
					Name:    pr.Name,
				})
			}
			snap, err := p.collab.Snapshot(ctx, docKey, since)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, snap)
			return
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var op CollabOperation
			if err := json.NewDecoder(r.Body).Decode(&op); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			if pr != nil && pr.ID != "" {
				op.ActorID = pr.ID
			}
			snap, err := p.collab.ApplyOp(ctx, docKey, op)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, snap)
			return
		}
	}

	if len(segs) == 3 && segs[2] == "transition" && r.Method == http.MethodPost {
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return
		}
		target := ContentStatus(strings.TrimSpace(fmt.Sprint(body["status"])))
		var pubAt *time.Time
		if rawAt := strOrEmpty(body["publish_at"]); rawAt != "" {
			tm, err := parseFlexibleTime(rawAt)
			if err != nil {
				writeJSONError(w, http.StatusUnprocessableEntity, "INVALID_DATETIME", err.Error(), nil)
				return
			}
			pubAt = &tm
		}
		updated, err := p.TransitionContent(ctx, pr, cType, id, target, pubAt)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"item": updated})
		return
	}

	if len(segs) == 3 && segs[2] == "rollback" && r.Method == http.MethodPost {
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return
		}
		revNum, _ := strconv.Atoi(fmt.Sprint(body["revision"]))
		updated, err := p.RollbackContent(ctx, pr, cType, id, revNum)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"item": updated})
		return
	}

	if len(segs) == 5 && segs[2] == "revisions" && segs[4] == "diff" && r.Method == http.MethodGet {
		_, revs, err := p.GetContent(effectiveTenantID(pr, true), cType, id)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		fromRev, _ := strconv.Atoi(segs[3])
		toRev, _ := strconv.Atoi(r.URL.Query().Get("to"))
		if toRev == 0 && len(revs) > 0 {
			toRev = revs[len(revs)-1].Revision
		}
		var ra, rb *ContentRevision
		for i := range revs {
			if revs[i].Revision == fromRev {
				ra = &revs[i]
			}
			if revs[i].Revision == toRev {
				rb = &revs[i]
			}
		}
		if ra == nil || rb == nil {
			writeJSONError(w, http.StatusNotFound, "REVISION_NOT_FOUND", "requested revision not found", nil)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"diff": CompareRevisions(*ra, *rb)})
		return
	}

	if len(segs) == 4 && segs[2] == "translations" && (r.Method == http.MethodPost || r.Method == http.MethodPut) {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		var in ContentInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return
		}
		saved, err := p.SaveContentTranslation(ctx, pr, cType, id, segs[3], in)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"item": saved})
		return
	}

	writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "CMS endpoint not found", nil)
}

func (p *Panel) serveMediaAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	if len(segs) == 0 {
		if r.Method == http.MethodGet {
			res, err := p.QueryMedia(ctx, pr, MediaQuery{
				TenantID:   tid,
				Mode:       r.URL.Query().Get("mode"),
				MIMEFilter: r.URL.Query().Get("mime"),
				Month:      r.URL.Query().Get("month"),
				Search:     r.URL.Query().Get("q"),
				Page:       parsePageInt(r.URL.Query().Get("page"), 1),
				PerPage:    parsePageInt(r.URL.Query().Get("per_page"), 100),
			})
			if err != nil {
				writeDomainError(w, err)
				return
			}
			items := res.Items
			if items == nil {
				items = []MediaItem{}
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"items":            items,
				"usage_counts":     res.UsageCounts,
				"total":            res.Total,
				"page":             res.Page,
				"total_pages":      res.TotalPages,
				"mode":             res.Mode,
				"available_months": res.AvailableMonths,
			})
			return
		}
		if r.Method == http.MethodPost {
			item, err := p.handleMultipartMediaUpload(w, r, pr)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"item": item})
			return
		}
	}

	if len(segs) == 2 && segs[1] == "blob" && r.Method == http.MethodGet {
		item, blob, err := p.ReadMediaBytes(ctx, tid, segs[0])
		if err != nil {
			writeDomainError(w, err)
			return
		}
		outMIME := item.MIMEType
		if strings.HasPrefix(strings.ToLower(item.MIMEType), "image/") {
			reqW, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("w")))
			reqH, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("h")))
			reqCrop := r.URL.Query().Get("crop") == "1" || r.URL.Query().Get("crop") == "true"
			if szName := Slugify(r.URL.Query().Get("size")); szName != "" && reqW == 0 && reqH == 0 {
				for _, sp := range p.ListImageSizes(tid) {
					if sp.Name == szName {
						reqW, reqH, reqCrop = sp.Width, sp.Height, sp.Crop
						break
					}
				}
			}
			if reqW > 0 || reqH > 0 {
				if resized, rMIME, _, _, rErr := ResizeImageBytesStdlib(blob, item.MIMEType, reqW, reqH, reqCrop); rErr == nil && len(resized) > 0 {
					blob = resized
					outMIME = rMIME
				}
			}
		}
		w.Header().Set("Content-Type", outMIME)
		if !strings.HasPrefix(outMIME, "image/") {
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", item.Filename))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(blob)
		return
	}

	if len(segs) == 1 && segs[0] != "uploads" && segs[0] != "bulk-delete" && r.Method == http.MethodDelete {
		confirmed := r.URL.Query().Get("confirm") == "true"
		force := r.URL.Query().Get("force") == "true"
		refs, err := p.SafeDeleteMedia(ctx, pr, segs[0], confirmed, force)
		if err != nil {
			if errors.Is(err, ErrConflict) && len(refs) > 0 {
				writeJSON(w, http.StatusConflict, map[string]any{
					"status":     http.StatusConflict,
					"code":       "MEDIA_IN_USE",
					"detail":     err.Error(),
					"usage_refs": refs,
				})
				return
			}
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": segs[0]})
		return
	}

	if p.serveV5MediaAPIRoutes(w, r, pr, segs) {
		return
	}
	if p.serveV9MediaAPIRoutes(w, r, pr, segs) {
		return
	}

	writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "media endpoint not found", nil)
}

func (p *Panel) handleMultipartMediaUpload(w http.ResponseWriter, r *http.Request, pr *Principal) (MediaItem, error) {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
		return MediaItem{}, err
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxUpBytes+65536)
	if err := r.ParseMultipartForm(4 * 1024 * 1024); err != nil {
		if strings.Contains(err.Error(), "request body too large") {
			return MediaItem{}, ErrPayloadTooLarge
		}
		return MediaItem{}, err
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		return MediaItem{}, errors.New("admin: multipart field \"file\" is required")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, p.maxUpBytes+1))
	if err != nil {
		return MediaItem{}, err
	}
	if int64(len(raw)) > p.maxUpBytes {
		return MediaItem{}, ErrPayloadTooLarge
	}

	tid := effectiveTenantID(pr, true)
	if qErr := p.CheckSiteUploadQuota(ctx, tid, int64(len(raw))); qErr != nil {
		return MediaItem{}, qErr
	}
	actor := "system"
	if pr != nil && pr.ID != "" {
		actor = pr.ID
	}
	item, err := p.media.Put(ctx, tid, hdr.Filename, r.FormValue("alt_text"), r.FormValue("caption"), actor, raw)
	if err != nil {
		return MediaItem{}, err
	}
	if r.FormValue("title") != "" || r.FormValue("description") != "" {
		if ds, ok := p.media.(DetailedMediaStore); ok {
			if detItem, uErr := ds.UpdateDetails(ctx, tid, item.ID, r.FormValue("title"), r.FormValue("alt_text"), r.FormValue("caption"), r.FormValue("description")); uErr == nil {
				item = detItem
			}
		}
	}

	p.mu.RLock()
	hooks := slices.Clone(p.mediaHooks)
	p.mu.RUnlock()
	for _, fn := range hooks {
		if err := fn(ctx, &item, raw); err != nil {
			_ = p.media.Delete(ctx, tid, item.ID)
			return MediaItem{}, err
		}
	}
	if err := p.v9AfterMediaUpload(ctx, &item, raw, v9UploadOptions{
		FolderID:   r.FormValue("folder_id"),
		ProfileID:  r.FormValue("storage_profile_id"),
		Visibility: r.FormValue("visibility"),
	}); err != nil {
		_ = p.media.Delete(ctx, tid, item.ID)
		p.v9PurgeMediaArtifacts(ctx, item.ID)
		return MediaItem{}, err
	}

	if err := p.recordAudit(ctx, pr, "media.uploaded", "media", item.ID,
		fmt.Sprintf("Uploaded %s (%s, %d bytes)", item.Filename, item.MIMEType, item.SizeBytes),
		map[string]any{"sha256": item.SHA256, "mime_type": item.MIMEType}); err != nil {
		_ = p.media.Delete(ctx, tid, item.ID)
		return MediaItem{}, err
	}
	return item, nil
}

func (p *Panel) serveHTML(w http.ResponseWriter, r *http.Request, pr *Principal, rel string) {
	ctx := r.Context()
	segs := splitCleanSegments(rel)
	csrfToken := p.csrf.Issue(pr)
	flash := r.URL.Query().Get("flash")
	flashErr := r.URL.Query().Get("err")

	makeLayout := func(activeNav, title string) uiLayoutContext {
		return p.buildV5LayoutContext(r, pr, activeNav, title, csrfToken, flash, flashErr)
	}

	// V23 HTML Routes: Multisite Network Admin (/admin/network/...) & ?switch_site=
	if p.serveV23HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}

	// Dashboard: GET /admin
	if len(segs) == 0 && r.Method == http.MethodGet {
		p.serveDashboardV5HTML(w, r, pr, csrfToken, flash, flashErr)
		return
	}

	// V21 HTML Routes: /media/new, /media-new
	if p.serveV21HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V20 HTML Routes: /user-new, /users/new, POST /users, /users/{id}
	if p.serveV20HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V19 HTML Routes: /settings?group=general|media, /options-general, /options-media, /taxonomies (inline Quick Edit + Popular Cloud)
	if p.serveV19HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V18 HTML Routes: /cms/{type}/{id}/revisions, /comments, /settings?group=reading|writing|discussion, /options-*
	if p.serveV18HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V15 HTML Routes: /about, /welcome-panel, /tools/site-health, /tools/import, /tools/export, /tools/tax-converter, /settings?group=permalinks, /media/{id}/image-editor
	if p.serveV15HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V14 HTML Routes: /update-core, /privacy, /tools/export-personal-data, /tools/erase-personal-data, /profile
	if p.serveV14HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V5 HTML Routes: /preferences, /dashboard/quick-draft, /comments, /users, /profile, /roles, /tools
	if p.serveV5HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V6 HTML Routes: /site-editor, /site-editor/theme.css
	if p.serveV6HTMLRoutes(w, r, pr, segs, csrfToken) {
		return
	}
	// V7 HTML Routes: /acf/* (Field Groups, Post Types, Taxonomies, Options Pages, Tools) & /options/{slug}
	if p.serveV7HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V9 HTML Routes: /settings-storage, /media-folders, /document-libraries
	if p.serveV9HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V10 HTML Routes: /tools-backups, /tools-staging, /settings-performance, /staging/<slug>/preview
	if p.serveV10HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V12 HTML Routes: /booking, /booking/availability, /booking/services, /booking/events, /booking/checkin, /booking/analytics
	if p.serveV12HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V16 HTML Route: /white-label (Admin Branding & Back-Office Theme)
	if len(segs) == 1 && segs[0] == "white-label" {
		p.serveV16WhiteLabelHTMLRoute(w, r, pr, csrfToken)
		return
	}
	// V13 HTML Routes: Native WordPress Appearance (/themes, /customize, /widgets, /menus, /patterns, /theme-editor) & Plugins (/plugins, /plugins/install, /plugin-editor)
	if p.serveV13HTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V26 HTML Routes: Appearance -> Synced Blocks (`/synced-blocks` & `/synced-blocks/export`)
	if p.serveWPSyncedBlocksScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V27 HTML Routes: Appearance -> Fonts (`/fonts` Font Library)
	if p.serveWPFontLibraryScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V28 HTML Routes: Appearance -> Navigation (`/navigation` FSE `wp_navigation`)
	if p.serveWPNavigationScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V29 HTML Routes: Appearance -> Global Styles (`/global-styles`) & DataViews (`/dataviews`)
	if p.serveWPGlobalStylesScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPDataViewsScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V30 HTML Routes: Tools -> Regenerate Thumbnails (`/tools/regenerate-thumbnails`) & Revisions Studio (`/revisions-studio`)
	if p.serveWPRegenerateThumbnailsScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPRevisionsStudioScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V31 HTML Routes: Settings -> Speculative Loading (`/speculative-loading`) & Plugins -> Plugin Dependencies (`/plugin-dependencies`)
	if p.serveWPSpeculativeLoadingScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPPluginDependencyGraphScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V32 HTML Routes: Tools -> Redirects & 404 Monitor (`/redirects`) & Settings -> Password & Token Security (`/password-security`)
	if p.serveWPRedirectsAnd404MonitorScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPPasswordSecurityScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V33 HTML Routes: Appearance -> Pattern Directory (`/pattern-directory`) & Tools -> Object Cache & Transients (`/object-cache`)
	if p.serveWPPatternDirectoryScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPObjectCacheScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V34 HTML Routes: Tools -> Site Health Async & Headers (`/site-health-diagnostics`) & Dashboard -> My Sites (`/my-sites`)
	if p.serveWPSiteHealthDiagnosticsScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPMySitesScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V35 HTML Routes: Appearance -> Block Registry (`/block-registry`) & Comments -> Spam Shield (`/comment-spam-shield`)
	if p.serveWPBlockRegistryScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPCommentSpamShieldScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V36 HTML Routes: Comments -> Mentions & XML-RPC (`/discussion-mentions`) & Appearance -> Starter Content (`/starter-content`)
	if p.serveWPDiscussionMentionsScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPStarterContentScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V37 HTML Routes: Appearance -> Pattern Overrides (`/pattern-overrides`) & Network -> Domains & Quotas (`/network-domains`)
	if p.serveWPPatternOverridesScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPNetworkDomainsScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V38 HTML Route: Custom Fields -> Post Meta Registry (`/post-meta-registry`)
	if p.serveWPPostMetaRegistryScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V39 HTML Routes: Appearance -> Block Hooks (`/block-hooks`) & Network -> Search & Replace (`/network-search-replace`)
	if p.serveWPBlockHooksScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPNetworkSearchReplaceScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	// V40 HTML Routes: Tools -> REST Rate Limits (`/rest-rate-limits`) & Tools -> Abilities (`/abilities`)
	if p.serveWPRESTRateLimitsScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}
	if p.serveWPAbilitiesScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr) {
		return
	}

	// Privacy-First Content Analytics: GET /admin/analytics
	if len(segs) == 1 && segs[0] == "analytics" && r.Method == http.MethodGet && !p.cfg.DisableCMS {
		rep := p.AnalyticsReport(effectiveTenantID(pr, true))
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("analytics", "Privacy Analytics"), renderAnalyticsBody(p.prefix, rep)))
		return
	}

	// POST /admin/cms-publish-scheduled
	if len(segs) == 1 && segs[0] == "cms-publish-scheduled" && r.Method == http.MethodPost && !p.cfg.DisableCMS {
		published, err := p.PublishDueScheduled(ctx, pr, time.Now().UTC())
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			http.Redirect(w, r, p.prefix+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s?flash=%s", p.prefix, url.QueryEscape(fmt.Sprintf("Published %d due scheduled entries.", len(published)))), http.StatusSeeOther)
		return
	}

	// Back-Office Resources HTML routes: /admin/resources/{slug}...
	if len(segs) >= 2 && segs[0] == "resources" {
		p.serveResourcesHTML(w, r, pr, segs[1:], csrfToken, makeLayout)
		return
	}

	// CMS Publishing Studio HTML routes: /admin/cms/{type}...
	if len(segs) >= 2 && segs[0] == "cms" && !p.cfg.DisableCMS {
		p.serveCMSHTMLV5(w, r, pr, segs[1:], csrfToken, flash, flashErr)
		return
	}

	// Media Library HTML routes: /admin/media...
	if len(segs) >= 1 && segs[0] == "media" && !p.cfg.DisableCMS {
		if err := p.checkCapability(ctx, pr, "media.view", "media", "upload_files"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		tid := effectiveTenantID(pr, true)
		returnMediaMode := func(raw string) string {
			if strings.EqualFold(strings.TrimSpace(raw), "list") {
				return "list"
			}
			if strings.EqualFold(strings.TrimSpace(raw), "grid") {
				return "grid"
			}
			return p.EffectiveMediaMode(pr, "")
		}
		if (len(segs) == 1 || len(segs) == 2) && r.Method == http.MethodGet {
			sv := p.GetScreenViewPref(pr, "media")
			defPP := 24
			if sv.PerPage > 0 {
				defPP = sv.PerPage
			}
			effMode := p.EffectiveMediaMode(pr, r.URL.Query().Get("mode"))
			sortDirDesc := !strings.EqualFold(r.URL.Query().Get("dir"), "asc")
			mq := MediaQuery{
				TenantID:     tid,
				Mode:         effMode,
				MIMEFilter:   r.URL.Query().Get("mime"),
				AuthorFilter: r.URL.Query().Get("author"),
				SortField:    r.URL.Query().Get("sort"),
				SortDesc:     sortDirDesc,
				Month:        r.URL.Query().Get("month"),
				Search:       r.URL.Query().Get("q"),
				Page:         parsePageInt(r.URL.Query().Get("page"), 1),
				PerPage:      parsePageInt(r.URL.Query().Get("per_page"), defPP),
			}
			res, _ := p.QueryMedia(ctx, pr, mq)
			selID := strings.TrimSpace(r.URL.Query().Get("item"))
			if len(segs) == 2 {
				selID = segs[1]
			}
			var selItem *MediaItem
			var selRefs []MediaUsageRef
			var mediaMetaHTML string
			if selID != "" {
				if m, gErr := p.GetMediaItem(ctx, tid, selID); gErr == nil {
					selItem = &m
					selRefs = p.FindMediaUsage(tid, selID)
					mTarget := ObjectMetaTarget{Kind: "media", Subtype: m.MIMEType, ObjectID: m.ID, TenantID: tid}
					mediaMetaHTML = p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "media", mTarget, p.GetObjectMeta(tid, mTarget), nil, "", "")
				}
			}
			var ext mediaLibraryV16Extras
			if effMode == "list" {
				ext.UsageRefsByMedia = make(map[string][]MediaUsageRef, len(res.Items))
				for _, m := range res.Items {
					ext.UsageRefsByMedia[m.ID] = p.FindMediaUsage(tid, m.ID)
				}
				for _, ci := range p.ListContent(tid, "", "", "") {
					if ci.Status != StatusTrash {
						ext.AttachCandidates = append(ext.AttachCandidates, ci)
					}
					if len(ext.AttachCandidates) >= 60 {
						break
					}
				}
				ext.AuthorNames = make(map[string]string)
				p.cms.mu.RLock()
				for _, u := range p.cms.Users {
					if tid == "" || u.TenantID == "" || u.TenantID == tid {
						if u.DisplayName != "" {
							ext.AuthorNames[u.ID] = u.DisplayName
						} else {
							ext.AuthorNames[u.ID] = u.Username
						}
					}
				}
				p.cms.mu.RUnlock()
			}
			lctx := makeLayout("media", "Media Library")
			lctx.ScreenKey = "media"
			canDel := p.PrincipalHasCapability(pr, "delete_files") || p.PrincipalHasCapability(pr, "upload_files")
			allActiveRes, _ := p.QueryMedia(ctx, pr, MediaQuery{TenantID: tid, Page: 1, PerPage: 1})
			trashCnt := p.CountTrashedMedia(ctx, tid)
			var selSizes []MediaIntermediateSize
			if selItem != nil {
				selSizes = p.GetMediaIntermediateSizes(tid, *selItem)
			}
			ext.V25BannerHTML = renderMediaV25ToolbarBannerHTML(p.prefix, effMode, mq.MIMEFilter, allActiveRes.Total, trashCnt, selItem, selSizes, canDel, csrfToken)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderMediaLibraryV16Body(p.prefix, res, mq, selItem, selRefs, canDel, csrfToken, mediaMetaHTML, ext)))
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			item, err := p.handleMultipartMediaUpload(w, r, pr)
			retMode := returnMediaMode(r.FormValue("return_mode"))
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return
				}
				http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&item="+url.QueryEscape(item.ID)+"&flash="+url.QueryEscape("Uploaded "+item.Filename), http.StatusSeeOther)
			return
		}
		if len(segs) == 2 && segs[1] == "attach" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			retMode := returnMediaMode(r.FormValue("return_mode"))
			if err := p.AttachMediaToContent(ctx, pr, r.FormValue("media_id"), r.FormValue("content_id")); err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return
				}
				http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&flash="+url.QueryEscape("Attached media file."), http.StatusSeeOther)
			return
		}
		if len(segs) == 2 && segs[1] == "bulk-delete" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			retMode := returnMediaMode(r.FormValue("return_mode"))
			n, err := p.BulkDeleteMedia(ctx, pr, r.Form["ids"], r.FormValue("confirm") == "true", r.FormValue("force") == "true")
			if err != nil {
				http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/media?mode=%s&flash=%s", p.prefix, retMode, url.QueryEscape(fmt.Sprintf("Deleted %d media item(s).", n))), http.StatusSeeOther)
			return
		}
		if len(segs) == 2 && segs[1] == "regenerate-thumbnails" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			retMode := returnMediaMode(r.FormValue("return_mode"))
			rep, err := p.RegenerateMediaThumbnails(ctx, pr, r.FormValue("media_id"))
			if err != nil {
				http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/media?mode=%s&flash=%s", p.prefix, retMode, url.QueryEscape(fmt.Sprintf("Regenerated thumbnails across %d image(s) (%d derivative sizes).", rep.Updated, rep.SizesGenerated))), http.StatusSeeOther)
			return
		}
		if len(segs) == 2 && segs[1] == "empty-trash" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			retMode := returnMediaMode(r.FormValue("return_mode"))
			n, err := p.EmptyMediaTrash(ctx, pr)
			if err != nil {
				http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&mime=trash&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/media?mode=%s&flash=%s", p.prefix, retMode, url.QueryEscape(fmt.Sprintf("Permanently deleted %d trashed attachment(s).", n))), http.StatusSeeOther)
			return
		}
		if len(segs) == 3 && segs[2] == "trash" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			retMode := returnMediaMode(r.FormValue("return_mode"))
			trashed, err := p.TrashMedia(ctx, pr, segs[1])
			if err != nil {
				http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/media?mode=%s&flash=%s", p.prefix, retMode, url.QueryEscape(fmt.Sprintf("Moved %q to Media Trash.", trashed.Filename))), http.StatusSeeOther)
			return
		}
		if len(segs) == 3 && segs[2] == "restore" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			retMode := returnMediaMode(r.FormValue("return_mode"))
			restored, err := p.RestoreMedia(ctx, pr, segs[1])
			if err != nil {
				http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&mime=trash&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/media?mode=%s&item=%s&flash=%s", p.prefix, retMode, url.PathEscape(restored.ID), url.QueryEscape(fmt.Sprintf("Restored %q from Media Trash.", restored.Filename))), http.StatusSeeOther)
			return
		}
		if len(segs) == 3 && segs[2] == "detach" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			retMode := returnMediaMode(r.FormValue("return_mode"))
			if err := p.DetachMediaFromContent(ctx, pr, segs[1]); err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return
				}
				http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&flash="+url.QueryEscape("Detached media file."), http.StatusSeeOther)
			return
		}
		if len(segs) == 3 && segs[2] == "edit" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			retMode := returnMediaMode(r.FormValue("return_mode"))
			updated, err := p.UpdateMediaDetails(ctx, pr, segs[1], r.FormValue("title"), r.FormValue("alt_text"), r.FormValue("caption"), r.FormValue("description"))
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return
				}
				http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&item="+url.QueryEscape(segs[1])+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			mTarget := ObjectMetaTarget{Kind: "media", Subtype: updated.MIMEType, ObjectID: updated.ID, TenantID: tid}
			if metaVals := p.extractUniversalObjectMetaFromRequest(r, pr, mTarget); len(metaVals) > 0 {
				if _, mErr := p.SaveObjectMeta(ctx, pr, mTarget, metaVals); mErr != nil {
					http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&item="+url.QueryEscape(updated.ID)+"&err="+url.QueryEscape(mErr.Error()), http.StatusSeeOther)
					return
				}
			}
			http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&item="+url.QueryEscape(updated.ID)+"&flash="+url.QueryEscape("Saved attachment details."), http.StatusSeeOther)
			return
		}
		if len(segs) == 3 && segs[2] == "delete" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			retMode := returnMediaMode(r.FormValue("return_mode"))
			_, err := p.SafeDeleteMedia(ctx, pr, segs[1], r.FormValue("confirm") == "true", r.FormValue("force") == "true")
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return
				}
				http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&item="+url.QueryEscape(segs[1])+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, p.prefix+"/media?mode="+retMode+"&flash="+url.QueryEscape("Deleted media asset."), http.StatusSeeOther)
			return
		}
	}

	// Taxonomies HTML routes: /admin/taxonomies, POST /admin/taxonomies/{id}/edit, POST /admin/taxonomies/{id}/delete, POST /admin/taxonomies/bulk-delete
	if len(segs) >= 1 && segs[0] == "taxonomies" && !p.cfg.DisableCMS {
		if err := p.checkCapability(ctx, pr, "taxonomy.view", "taxonomies", "manage_categories"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		tid := effectiveTenantID(pr, true)
		if len(segs) == 2 && segs[1] == "bulk-delete" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			tax := r.FormValue("taxonomy")
			n, err := p.BulkDeleteTerms(ctx, pr, r.Form["ids"])
			if err != nil {
				http.Redirect(w, r, p.prefix+"/taxonomies?taxonomy="+url.QueryEscape(tax)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/taxonomies?taxonomy=%s&flash=%s", p.prefix, url.QueryEscape(tax), url.QueryEscape(fmt.Sprintf("Deleted %d term(s).", n))), http.StatusSeeOther)
			return
		}
		if len(segs) == 3 && segs[2] == "edit" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			tm, err := p.UpdateTerm(ctx, pr, segs[1], r.FormValue("name"), r.FormValue("slug"), r.FormValue("parent_id"), r.FormValue("description"))
			if err != nil {
				http.Redirect(w, r, p.prefix+"/taxonomies?edit="+url.QueryEscape(segs[1])+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			if ordStr := strings.TrimSpace(r.FormValue("order")); ordStr != "" {
				if ordVal, oErr := strconv.Atoi(ordStr); oErr == nil {
					_ = p.ReorderTerms(ctx, pr, tm.Taxonomy, []TermOrderUpdate{{ID: tm.ID, ParentID: tm.ParentID, Order: ordVal}})
				}
			}
			tTarget := ObjectMetaTarget{Kind: "taxonomy_term", Subtype: tm.Taxonomy, ObjectID: tm.ID, TenantID: tid}
			if metaVals := p.extractUniversalObjectMetaFromRequest(r, pr, tTarget); len(metaVals) > 0 {
				if _, mErr := p.SaveObjectMeta(ctx, pr, tTarget, metaVals); mErr != nil {
					http.Redirect(w, r, p.prefix+"/taxonomies?edit="+url.QueryEscape(tm.ID)+"&err="+url.QueryEscape(mErr.Error()), http.StatusSeeOther)
					return
				}
			}
			http.Redirect(w, r, p.prefix+"/taxonomies?taxonomy="+url.QueryEscape(tm.Taxonomy)+"&flash="+url.QueryEscape("Updated term "+tm.Name+"."), http.StatusSeeOther)
			return
		}
		if len(segs) == 3 && segs[2] == "delete" && r.Method == http.MethodPost {
			if err := p.DeleteTerm(ctx, pr, segs[1]); err != nil {
				http.Redirect(w, r, p.prefix+"/taxonomies?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, p.prefix+"/taxonomies?flash="+url.QueryEscape("Term deleted."), http.StatusSeeOther)
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			_ = r.ParseForm()
			tm, err := p.CreateTerm(ctx, pr, r.FormValue("taxonomy"), r.FormValue("name"), r.FormValue("slug"), r.FormValue("parent_id"), r.FormValue("description"))
			if err != nil {
				http.Redirect(w, r, p.prefix+"/taxonomies?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			if ordStr := strings.TrimSpace(r.FormValue("order")); ordStr != "" {
				if ordVal, oErr := strconv.Atoi(ordStr); oErr == nil {
					_ = p.ReorderTerms(ctx, pr, tm.Taxonomy, []TermOrderUpdate{{ID: tm.ID, ParentID: tm.ParentID, Order: ordVal}})
				}
			}
			tTarget := ObjectMetaTarget{Kind: "taxonomy_term", Subtype: tm.Taxonomy, ObjectID: tm.ID, TenantID: tid}
			if metaVals := p.extractUniversalObjectMetaFromRequest(r, pr, tTarget); len(metaVals) > 0 {
				if _, mErr := p.SaveObjectMeta(ctx, pr, tTarget, metaVals); mErr != nil {
					http.Redirect(w, r, p.prefix+"/taxonomies?edit="+url.QueryEscape(tm.ID)+"&err="+url.QueryEscape(mErr.Error()), http.StatusSeeOther)
					return
				}
			}
			http.Redirect(w, r, p.prefix+"/taxonomies?taxonomy="+url.QueryEscape(tm.Taxonomy)+"&flash="+url.QueryEscape("Term created."), http.StatusSeeOther)
			return
		}
		p.mu.RLock()
		var specs []TaxonomySpec
		for _, sp := range p.taxonomies {
			specs = append(specs, sp)
		}
		p.mu.RUnlock()
		sort.Slice(specs, func(i, j int) bool { return specs[i].Slug < specs[j].Slug })
		activeTax := Slugify(r.URL.Query().Get("taxonomy"))
		if activeTax == "" && len(specs) > 0 {
			activeTax = specs[0].Slug
		}
		terms := p.listTerms(tid, "")
		var editTm *Term
		if editID := strings.TrimSpace(r.URL.Query().Get("edit")); editID != "" {
			for i := range terms {
				if terms[i].ID == editID {
					cp := terms[i]
					editTm = &cp
					activeTax = cp.Taxonomy
					break
				}
			}
		} else if prefillParent := strings.TrimSpace(r.URL.Query().Get("parent")); prefillParent != "" {
			// Prefill ParentID when clicking "+ Add Child" on a hierarchical term row
			editTm = nil
			_ = prefillParent
		}
		var tTarget ObjectMetaTarget
		if editTm != nil {
			tTarget = ObjectMetaTarget{Kind: "taxonomy_term", Subtype: activeTax, ObjectID: editTm.ID, TenantID: tid}
		} else {
			tTarget = ObjectMetaTarget{Kind: "taxonomy_term", Subtype: activeTax, TenantID: tid}
		}
		termMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "taxonomy:"+activeTax, tTarget, p.GetObjectMeta(tid, tTarget), nil, "", "")
		navKey := "taxonomy:" + activeTax
		lctx := makeLayout(navKey, "Categories & Tags")
		lctx.ScreenKey = "taxonomy:" + activeTax
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderTaxonomiesV5Body(p.prefix, specs, activeTax, r.URL.Query().Get("q"), terms, p.CountTermUsage(tid), editTm, csrfToken, termMetaHTML)))
		return
	}

	// Themes & Preview Switcher HTML routes: /admin/themes
	if len(segs) == 1 && segs[0] == "themes" && !p.cfg.DisableCMS {
		if err := p.checkCapability(ctx, pr, "theme.view", "themes", "edit_theme_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		if r.Method == http.MethodPost {
			th, err := p.SetActiveTheme(ctx, pr, r.FormValue("theme_id"))
			if err != nil {
				http.Redirect(w, r, p.prefix+"/themes?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, p.prefix+"/themes?flash="+url.QueryEscape("Activated theme "+th.Title), http.StatusSeeOther)
			return
		}
		samples := p.ListContent(effectiveTenantID(pr, true), "", "", "")
		body := renderThemesBody(p.prefix, p.Themes(), p.ActiveTheme().ID, samples, func(cType, cID, thID string) string {
			tok, _ := p.IssuePreviewToken(pr, cType, cID, thID, 0, 2*time.Hour)
			return p.prefix + "/preview?token=" + url.QueryEscape(tok)
		}, csrfToken)
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("themes", "Themes & Preview"), body))
		return
	}

	// Menus HTML routes: /admin/menus
	if len(segs) == 1 && segs[0] == "menus" && !p.cfg.DisableCMS {
		if err := p.checkCapability(ctx, pr, "menu.view", "menu", "edit_theme_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		tid := effectiveTenantID(pr, true)
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			var items []MenuItem
			if err := json.Unmarshal([]byte(r.FormValue("items_json")), &items); err != nil {
				http.Redirect(w, r, p.prefix+"/menus?err="+url.QueryEscape("Invalid menu JSON: "+err.Error()), http.StatusSeeOther)
				return
			}
			loc := r.FormValue("location")
			mnTarget := ObjectMetaTarget{Kind: "nav_menu_item", Subtype: loc, TenantID: tid}
			if metaVals := p.extractUniversalObjectMetaFromRequest(r, pr, mnTarget); len(metaVals) > 0 && len(items) > 0 {
				if items[0].Meta == nil {
					items[0].Meta = make(Record)
				}
				for k, v := range metaVals {
					items[0].Meta[k] = v
				}
			}
			if _, err := p.SaveMenu(ctx, pr, loc, r.FormValue("title"), items); err != nil {
				http.Redirect(w, r, p.prefix+"/menus?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, p.prefix+"/menus?flash="+url.QueryEscape("Menu saved."), http.StatusSeeOther)
			return
		}
		menus := p.listMenus(tid)
		var firstItemMeta Record
		if len(menus) > 0 && len(menus[0].Items) > 0 {
			firstItemMeta = menus[0].Items[0].Meta
		}
		mnTarget := ObjectMetaTarget{Kind: "nav_menu_item", Subtype: "primary", TenantID: tid}
		mnMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "menus", mnTarget, firstItemMeta, nil, "", "")
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("menus", "Navigation Menus"), renderMenusBody(p.prefix, menus, csrfToken, mnMetaHTML)))
		return
	}

	// Settings HTML routes: /admin/settings and POST /admin/settings/{group}
	if len(segs) >= 1 && segs[0] == "settings" {
		if err := p.checkCapability(ctx, pr, "settings.view", "settings", "manage_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		groups := p.SettingsGroupsOrdered()
		vals := p.getSettingsValues(effectiveTenantID(pr, true))
		activeGrp := Slugify(r.URL.Query().Get("group"))
		if activeGrp == "" {
			activeGrp = "general"
		}

		if len(segs) == 2 && r.Method == http.MethodPost {
			grpSlug := segs[1]
			p.mu.RLock()
			grp, ok := p.settings[grpSlug]
			p.mu.RUnlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			rawMap := extractFormFieldsMap(r, grp.Fields)
			if _, err := p.UpdateSettings(ctx, pr, grpSlug, rawMap); err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					vals[grpSlug] = rawMap
					lctx := makeLayout("settings:"+grpSlug, "Settings")
					lctx.FlashError = "Please fix the highlighted validation errors."
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderSettingsTabbedV5Body(p.prefix, groups, grpSlug, vals, verr, csrfToken)))
					return
				}
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return
				}
				http.Redirect(w, r, p.prefix+"/settings?group="+url.QueryEscape(grpSlug)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, p.prefix+"/settings?group="+url.QueryEscape(grpSlug)+"&flash="+url.QueryEscape("Settings saved."), http.StatusSeeOther)
			return
		}
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("settings:"+activeGrp, "Settings"), renderSettingsTabbedV5Body(p.prefix, groups, activeGrp, vals, nil, csrfToken)))
		return
	}

	// Audit Log HTML route: GET /admin/audit
	if len(segs) == 1 && segs[0] == "audit" && r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "audit.view", "audit", "view_site_health"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		resFilter := strings.TrimSpace(r.URL.Query().Get("resource"))
		actorFilter := strings.TrimSpace(r.URL.Query().Get("actor"))
		entries, _ := p.audit.List(ctx, effectiveTenantID(pr, true), 250, resFilter)
		if actorFilter != "" {
			entries = slices.DeleteFunc(entries, func(e AuditEntry) bool {
				return !strings.Contains(strings.ToLower(e.ActorID), strings.ToLower(actorFilter))
			})
		}
		body := renderAuditPageBody(p.prefix, entries, resFilter, actorFilter)
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("audit", "Audit Trail"), body))
		return
	}

	// Form Builder & Submissions Inbox HTML routes: /admin/forms...
	if len(segs) >= 1 && segs[0] == "forms" && !p.cfg.DisableCMS {
		if err := p.checkCapability(ctx, pr, "form.view", "forms", "manage_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		tid := effectiveTenantID(pr, true)
		if len(segs) == 1 && r.Method == http.MethodPost {
			var fields []FieldSpec
			if err := json.Unmarshal([]byte(r.FormValue("fields_json")), &fields); err != nil {
				http.Redirect(w, r, p.prefix+"/forms?err="+url.QueryEscape("Invalid fields JSON: "+err.Error()), http.StatusSeeOther)
				return
			}
			saved, err := p.SaveForm(ctx, pr, FormSpec{
				Slug:           r.FormValue("slug"),
				Title:          r.FormValue("title"),
				Description:    r.FormValue("description"),
				SubmitLabel:    r.FormValue("submit_label"),
				SuccessMessage: r.FormValue("success_message"),
				Fields:         fields,
			})
			if err != nil {
				http.Redirect(w, r, p.prefix+"/forms?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/forms/%s?flash=%s", p.prefix, url.PathEscape(saved.Slug), url.QueryEscape("Saved form "+saved.Title)), http.StatusSeeOther)
			return
		}
		if len(segs) == 1 && r.Method == http.MethodGet {
			forms := p.ListForms(tid)
			counts := make(map[string]int, len(forms))
			for _, f := range forms {
				counts[f.Slug] = len(p.ListFormSubmissions(tid, f.Slug, ""))
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("forms", "Forms & Submissions"), renderFormsIndexBody(p.prefix, forms, counts, csrfToken)))
			return
		}
		if len(segs) == 2 && r.Method == http.MethodGet {
			fm, ok := p.GetForm(tid, segs[1])
			if !ok {
				http.NotFound(w, r)
				return
			}
			statusFilter := r.URL.Query().Get("status")
			subs := p.ListFormSubmissions(tid, fm.Slug, statusFilter)
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("forms", fm.Title), renderFormSubmissionsBody(p.prefix, fm, subs, statusFilter, csrfToken)))
			return
		}
		if len(segs) == 3 && segs[2] == "delete" && r.Method == http.MethodPost {
			_ = p.DeleteForm(ctx, pr, segs[1])
			http.Redirect(w, r, p.prefix+"/forms?flash="+url.QueryEscape("Deleted form."), http.StatusSeeOther)
			return
		}
		if len(segs) == 4 && segs[1] == "submissions" && segs[3] == "status" && r.Method == http.MethodPost {
			sub, err := p.UpdateFormSubmissionStatus(ctx, pr, segs[2], r.FormValue("status"))
			if err != nil {
				http.Redirect(w, r, p.prefix+"/forms?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/forms/%s?flash=%s", p.prefix, url.PathEscape(sub.FormSlug), url.QueryEscape("Updated submission status.")), http.StatusSeeOther)
			return
		}
	}

	// Outbound Webhooks HTML routes: /admin/webhooks...
	if len(segs) >= 1 && segs[0] == "webhooks" {
		if err := p.checkCapability(ctx, pr, "webhook.view", "webhooks", "manage_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		tid := effectiveTenantID(pr, true)
		if len(segs) == 1 && r.Method == http.MethodPost {
			evParts := strings.Split(r.FormValue("events"), ",")
			var evs []string
			for _, part := range evParts {
				if s := strings.TrimSpace(part); s != "" {
					evs = append(evs, s)
				}
			}
			_, err := p.RegisterWebhook(ctx, pr, WebhookEndpoint{
				Name:      r.FormValue("name"),
				TargetURL: r.FormValue("target_url"),
				Secret:    r.FormValue("secret"),
				Events:    evs,
				Active:    true,
			})
			if err != nil {
				http.Redirect(w, r, p.prefix+"/webhooks?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, p.prefix+"/webhooks?flash="+url.QueryEscape("Registered webhook endpoint."), http.StatusSeeOther)
			return
		}
		if len(segs) == 3 && segs[2] == "delete" && r.Method == http.MethodPost {
			_ = p.DeleteWebhook(ctx, pr, segs[1])
			http.Redirect(w, r, p.prefix+"/webhooks?flash="+url.QueryEscape("Deleted webhook."), http.StatusSeeOther)
			return
		}
		if len(segs) == 3 && segs[2] == "ping" && r.Method == http.MethodPost {
			receipts, _ := p.DispatchWebhooks(ctx, tid, "webhook.ping", map[string]any{"ping": true})
			http.Redirect(w, r, fmt.Sprintf("%s/webhooks?flash=%s", p.prefix, url.QueryEscape(fmt.Sprintf("Dispatched test ping (%d endpoints).", len(receipts)))), http.StatusSeeOther)
			return
		}
		if len(segs) == 1 && r.Method == http.MethodGet {
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("webhooks", "Webhooks"), renderWebhooksBody(p.prefix, p.ListWebhooks(tid), csrfToken)))
			return
		}
	}

	// Headless Delivery, Feeds & Static Site Export Console: /admin/delivery-console
	if len(segs) == 1 && segs[0] == "delivery-console" && !p.cfg.DisableCMS {
		if err := p.checkCapability(ctx, pr, "delivery.view", "delivery", "manage_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		mintedTok := r.URL.Query().Get("minted")
		if r.Method == http.MethodPost {
			var types []string
			for _, part := range strings.Split(r.FormValue("allowed_types"), ",") {
				if s := Slugify(part); s != "" {
					types = append(types, s)
				}
			}
			tok, err := p.IssueDeliveryToken(pr, r.FormValue("name"), types, 30*24*time.Hour)
			if err != nil {
				http.Redirect(w, r, p.prefix+"/delivery-console?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, p.prefix+"/delivery-console?minted="+url.QueryEscape(tok)+"&flash="+url.QueryEscape("Minted read-only Headless Delivery Token."), http.StatusSeeOther)
			return
		}
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("delivery", "Headless, Feeds & Static Export"), renderDeliveryConsoleBody(p.prefix, effectiveTenantID(pr, true), mintedTok, csrfToken)))
		return
	}

	http.NotFound(w, r)
}

func (p *Panel) serveResourcesHTML(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken string, makeLayout func(string, string) uiLayoutContext) {
	ctx := r.Context()
	slug := segs[0]
	spec, ok := p.LookupResource(slug)
	if !ok {
		http.NotFound(w, r)
		return
	}
	resBase := p.prefix + "/resources/" + spec.Slug

	resolveBT := func() (map[string][]FieldOption, map[string]map[string]string) {
		optsMap := make(map[string][]FieldOption)
		labelsMap := make(map[string]map[string]string)
		for _, f := range spec.Fields {
			if f.BelongsTo != nil {
				opts, lbls := p.ResolveBelongsToOptions(ctx, pr, f.BelongsTo)
				optsMap[f.Name] = opts
				labelsMap[f.Name] = lbls
			}
		}
		return optsMap, labelsMap
	}

	if len(segs) == 1 {
		if r.Method == http.MethodGet {
			if err := p.checkAuthz(ctx, pr, "viewAny", spec.Slug, spec.RequiredPermission, nil); err != nil {
				writeDomainError(w, err)
				return
			}
			lq := p.buildListQuery(r, pr, spec)
			res, err := p.store.List(ctx, spec.Table, lq)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			_, btLabels := resolveBT()
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("resource:"+spec.Slug, spec.Title), renderResourceIndexBody(p.prefix, spec, res, lq, r.URL.Query().Get("view"), csrfToken, btLabels)))
			return
		}
		if r.Method == http.MethodPost {
			rawMap := extractFormFieldsMap(r, spec.Fields)
			rTarget := ObjectMetaTarget{Kind: "resource", Subtype: spec.Slug, TenantID: effectiveTenantID(pr, spec.TenantScoped)}
			if metaVals := p.extractUniversalObjectMetaFromRequest(r, pr, rTarget); len(metaVals) > 0 {
				rawMap["_meta"] = metaVals
			}
			created, err := p.CreateRecord(ctx, pr, slug, rawMap)
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					btOpts, _ := resolveBT()
					metaRec := Record(decodeMapAny(rawMap["_meta"]))
					lctx := makeLayout("resource:"+spec.Slug, "New "+spec.Title)
					lctx.FlashError = "Please correct the validation errors below."
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderResourceFormBody(p.prefix, spec, rawMap, true, verr, csrfToken, resourceFormExtras{
						BelongsToOptions:  btOpts,
						MetaBoxesHTML:     p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "resource:"+spec.Slug, rTarget, metaRec, verr, "", ""),
						SideMetaBoxesHTML: p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "resource:"+spec.Slug, rTarget, metaRec, verr, "rg-resource-edit-form", string(MetaBoxSide)),
					})))
					return
				}
				writeDomainError(w, err)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", resBase, url.PathEscape(fmt.Sprint(created["id"])), url.QueryEscape("Record created.")), http.StatusSeeOther)
			return
		}
	}

	if len(segs) == 2 && segs[1] == "new" && r.Method == http.MethodGet {
		if err := p.checkAuthz(ctx, pr, "create", spec.Slug, spec.RequiredPermission, nil); err != nil {
			writeDomainError(w, err)
			return
		}
		var prefill Record
		for _, f := range spec.Fields {
			if pv := strings.TrimSpace(r.URL.Query().Get("prefill_" + f.Name)); pv != "" {
				if prefill == nil {
					prefill = make(Record)
				}
				prefill[f.Name] = pv
			}
		}
		btOpts, _ := resolveBT()
		rTarget := ObjectMetaTarget{Kind: "resource", Subtype: spec.Slug, TenantID: effectiveTenantID(pr, spec.TenantScoped)}
		defMeta := p.GetObjectMeta(rTarget.TenantID, rTarget)
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("resource:"+spec.Slug, "New "+spec.Title), renderResourceFormBody(p.prefix, spec, prefill, true, nil, csrfToken, resourceFormExtras{
			BelongsToOptions:  btOpts,
			MetaBoxesHTML:     p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "resource:"+spec.Slug, rTarget, defMeta, nil, "", ""),
			SideMetaBoxesHTML: p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "resource:"+spec.Slug, rTarget, defMeta, nil, "rg-resource-edit-form", string(MetaBoxSide)),
		})))
		return
	}

	if len(segs) == 2 && segs[1] == "bulk" && r.Method == http.MethodPost {
		ids := r.Form["ids"]
		actName := r.FormValue("action")
		confirmed := r.FormValue("confirm") == "true"
		if _, err := p.ExecuteAction(ctx, pr, slug, actName, ids, nil, confirmed); err != nil {
			http.Redirect(w, r, resBase+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, resBase+"?flash="+url.QueryEscape(fmt.Sprintf("Executed %s on %d records.", actName, len(ids))), http.StatusSeeOther)
		return
	}

	id := segs[1]
	tid := effectiveTenantID(pr, spec.TenantScoped)
	buildHasManyViews := func() []hasManyTableView {
		var out []hasManyTableView
		for _, hm := range spec.HasMany {
			if childSpec, rows, ok := p.ListHasManyRecords(ctx, pr, hm, id); ok {
				out = append(out, hasManyTableView{
					Spec:      hm,
					ChildSpec: childSpec,
					Rows:      rows,
				})
			}
		}
		return out
	}

	if len(segs) == 2 {
		rTarget := ObjectMetaTarget{Kind: "resource", Subtype: spec.Slug, ObjectID: id, TenantID: tid}
		if r.Method == http.MethodGet {
			rec, err := p.store.Get(ctx, spec.Table, tid, id)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			if err := p.checkAuthz(ctx, pr, "view", spec.Slug, spec.RequiredPermission, rec); err != nil {
				writeDomainError(w, err)
				return
			}
			btOpts, _ := resolveBT()
			curMeta := p.GetObjectMeta(tid, rTarget)
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("resource:"+spec.Slug, spec.Title), renderResourceFormBody(p.prefix, spec, rec, false, nil, csrfToken, resourceFormExtras{
				BelongsToOptions:  btOpts,
				HasManyTables:     buildHasManyViews(),
				MetaBoxesHTML:     p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "resource:"+spec.Slug, rTarget, curMeta, nil, "", ""),
				SideMetaBoxesHTML: p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "resource:"+spec.Slug, rTarget, curMeta, nil, "rg-resource-edit-form", string(MetaBoxSide)),
			})))
			return
		}
		if r.Method == http.MethodPost {
			rawMap := extractFormFieldsMap(r, spec.Fields)
			if metaVals := p.extractUniversalObjectMetaFromRequest(r, pr, rTarget); len(metaVals) > 0 {
				rawMap["_meta"] = metaVals
			}
			updated, err := p.UpdateRecord(ctx, pr, slug, id, rawMap, false)
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					rawMap["id"] = id
					btOpts, _ := resolveBT()
					metaRec := Record(decodeMapAny(rawMap["_meta"]))
					lctx := makeLayout("resource:"+spec.Slug, spec.Title)
					lctx.FlashError = "Please correct the validation errors below."
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderResourceFormBody(p.prefix, spec, rawMap, false, verr, csrfToken, resourceFormExtras{
						BelongsToOptions:  btOpts,
						HasManyTables:     buildHasManyViews(),
						MetaBoxesHTML:     p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "resource:"+spec.Slug, rTarget, metaRec, verr, "", ""),
						SideMetaBoxesHTML: p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "resource:"+spec.Slug, rTarget, metaRec, verr, "rg-resource-edit-form", string(MetaBoxSide)),
					})))
					return
				}
				writeDomainError(w, err)
				return
			}
			_ = updated
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", resBase, url.PathEscape(id), url.QueryEscape("Changes saved.")), http.StatusSeeOther)
			return
		}
	}

	if len(segs) == 3 && segs[2] == "transition" && r.Method == http.MethodPost {
		nextSt := r.FormValue("state")
		if _, err := p.TransitionRecord(ctx, pr, slug, id, nextSt); err != nil {
			http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", resBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", resBase, url.PathEscape(id), url.QueryEscape("Transitioned state to "+nextSt)), http.StatusSeeOther)
		return
	}

	if len(segs) == 3 && segs[2] == "delete" && r.Method == http.MethodPost {
		confirmed := r.FormValue("confirm") == "true"
		if err := p.DeleteRecord(ctx, pr, slug, id, confirmed); err != nil {
			http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", resBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, resBase+"?flash="+url.QueryEscape("Record deleted."), http.StatusSeeOther)
		return
	}

	if len(segs) == 4 && segs[2] == "actions" && r.Method == http.MethodPost {
		confirmed := r.FormValue("confirm") == "true"
		if _, err := p.ExecuteAction(ctx, pr, slug, segs[3], []string{id}, nil, confirmed); err != nil {
			http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", resBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", resBase, url.PathEscape(id), url.QueryEscape("Action completed.")), http.StatusSeeOther)
		return
	}

	http.NotFound(w, r)
}

func (p *Panel) serveCMSHTML(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken string, makeLayout func(string, string) uiLayoutContext) {
	ctx := r.Context()
	cType := Slugify(segs[0])
	p.mu.RLock()
	ct, ok := p.contentTypes[cType]
	p.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	tid := effectiveTenantID(pr, true)
	cmsBase := p.prefix + "/cms/" + ct.Slug

	if len(segs) == 1 {
		if r.Method == http.MethodGet {
			statusFilter := r.URL.Query().Get("status")
			q := r.URL.Query().Get("q")
			items := p.ListContent(tid, ct.Slug, statusFilter, q)
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("cms:"+ct.Slug, ct.Title), renderCMSIndexBody(p.prefix, ct, items, statusFilter, q, csrfToken)))
			return
		}
		if r.Method == http.MethodPost {
			in, parseErr := extractCMSFormInput(r, ct)
			if parseErr != nil {
				ve := &ValidationError{}
				ve.Add("blocks", parseErr.Error())
				terms := p.listTerms(tid, "")
				media, _ := p.media.List(ctx, tid, "")
				lctx := makeLayout("cms:"+ct.Slug, "Compose "+ct.Title)
				lctx.FlashError = parseErr.Error()
				writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderCMSEditorBody(p.prefix, ct, ContentItem{Title: in.Title, Slug: in.Slug, Excerpt: in.Excerpt}, true, nil, terms, media, ve, csrfToken)))
				return
			}
			saved, err := p.SaveContent(ctx, pr, ct.Slug, "", in)
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					terms := p.listTerms(tid, "")
					media, _ := p.media.List(ctx, tid, "")
					lctx := makeLayout("cms:"+ct.Slug, "Compose "+ct.Title)
					lctx.FlashError = "Please fix the highlighted validation errors."
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderCMSEditorBody(p.prefix, ct, ContentItem{Title: in.Title, Slug: in.Slug, Excerpt: in.Excerpt, Blocks: in.Blocks}, true, nil, terms, media, verr, csrfToken)))
					return
				}
				writeDomainError(w, err)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(saved.ID), url.QueryEscape("Saved revision v1.")), http.StatusSeeOther)
			return
		}
	}

	if len(segs) == 2 && segs[1] == "new" && r.Method == http.MethodGet {
		terms := p.listTerms(tid, "")
		media, _ := p.media.List(ctx, tid, "")
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("cms:"+ct.Slug, "New "+ct.Title), renderCMSEditorBody(p.prefix, ct, ContentItem{}, true, nil, terms, media, nil, csrfToken, cmsEditorViewExtras{
			CustomBlockTypes: p.CustomBlockTypes(),
		})))
		return
	}

	id := segs[1]
	if len(segs) == 2 {
		if r.Method == http.MethodGet {
			item, revs, err := p.GetContent(tid, ct.Slug, id)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			terms := p.listTerms(tid, "")
			media, _ := p.media.List(ctx, tid, "")
			previewLinks := make(map[string]string)
			for _, th := range p.Themes() {
				if tok, tErr := p.IssuePreviewToken(pr, ct.Slug, item.ID, th.ID, item.CurrentRevision, 2*time.Hour); tErr == nil {
					previewLinks[th.Title] = p.prefix + "/preview?token=" + url.QueryEscape(tok)
				}
			}
			var activeDiff *RevisionDiff
			if fromStr := strings.TrimSpace(r.URL.Query().Get("diff_from")); fromStr != "" {
				fromNum, _ := strconv.Atoi(fromStr)
				toNum, _ := strconv.Atoi(r.URL.Query().Get("diff_to"))
				if toNum == 0 {
					toNum = item.CurrentRevision
				}
				var ra, rb *ContentRevision
				for i := range revs {
					if revs[i].Revision == fromNum {
						ra = &revs[i]
					}
					if revs[i].Revision == toNum {
						rb = &revs[i]
					}
				}
				if ra != nil && rb != nil {
					d := CompareRevisions(*ra, *rb)
					activeDiff = &d
				}
			}
			activeLoc := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("locale")))
			defLoc := p.DefaultLocaleCode()
			if activeLoc == "" {
				activeLoc = defLoc
			}
			displayItem := item
			if activeLoc != defLoc {
				displayItem = p.ResolveContentLocalized(item, activeLoc)
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("cms:"+ct.Slug, displayItem.Title), renderCMSEditorBody(p.prefix, ct, displayItem, false, revs, terms, media, nil, csrfToken, cmsEditorViewExtras{
				CustomBlockTypes: p.CustomBlockTypes(),
				PreviewLinks:     previewLinks,
				ActiveDiff:       activeDiff,
				Locales:          p.Locales(),
				ActiveLocale:     activeLoc,
				DefaultLocale:    defLoc,
			})))
			return
		}
		if r.Method == http.MethodPost {
			in, parseErr := extractCMSFormInput(r, ct)
			if parseErr != nil {
				http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(parseErr.Error())), http.StatusSeeOther)
				return
			}
			editLoc := strings.ToLower(strings.TrimSpace(r.FormValue("_locale")))
			defLoc := p.DefaultLocaleCode()
			if editLoc != "" && editLoc != defLoc {
				if _, err := p.SaveContentTranslation(ctx, pr, ct.Slug, id, editLoc, in); err != nil {
					http.Redirect(w, r, fmt.Sprintf("%s/%s?locale=%s&err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(editLoc), url.QueryEscape(err.Error())), http.StatusSeeOther)
					return
				}
				http.Redirect(w, r, fmt.Sprintf("%s/%s?locale=%s&flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape(editLoc), url.QueryEscape("Saved "+strings.ToUpper(editLoc)+" translation.")), http.StatusSeeOther)
				return
			}
			saved, err := p.SaveContent(ctx, pr, ct.Slug, id, in)
			if err != nil {
				http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape(fmt.Sprintf("Saved revision v%d.", saved.CurrentRevision))), http.StatusSeeOther)
			return
		}
	}

	if len(segs) == 3 && segs[2] == "collab" {
		docKey := cType + ":" + id
		if r.Method == http.MethodGet {
			since, _ := strconv.ParseUint(r.URL.Query().Get("since"), 10, 64)
			if pr != nil && pr.ID != "" {
				_, _ = p.collab.Heartbeat(ctx, docKey, CollabPeer{
					ActorID: pr.ID,
					Name:    pr.Name,
				})
			}
			snap, err := p.collab.Snapshot(ctx, docKey, since)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, snap)
			return
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var op CollabOperation
			if err := json.NewDecoder(r.Body).Decode(&op); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			if pr != nil && pr.ID != "" {
				op.ActorID = pr.ID
			}
			snap, err := p.collab.ApplyOp(ctx, docKey, op)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, snap)
			return
		}
	}

	if len(segs) == 3 && segs[2] == "transition" && r.Method == http.MethodPost {
		target := ContentStatus(strings.TrimSpace(r.FormValue("status")))
		var pubAt *time.Time
		if rawAt := strings.TrimSpace(r.FormValue("publish_at")); rawAt != "" {
			tm, err := parseFlexibleTime(rawAt)
			if err != nil {
				http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
				return
			}
			pubAt = &tm
		}
		if _, err := p.TransitionContent(ctx, pr, ct.Slug, id, target, pubAt); err != nil {
			http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape("Workflow updated to "+string(target))), http.StatusSeeOther)
		return
	}

	if len(segs) == 3 && segs[2] == "rollback" && r.Method == http.MethodPost {
		revNum, _ := strconv.Atoi(r.FormValue("revision"))
		saved, err := p.RollbackContent(ctx, pr, ct.Slug, id, revNum)
		if err != nil {
			http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape(fmt.Sprintf("Restored v%d as v%d.", revNum, saved.CurrentRevision))), http.StatusSeeOther)
		return
	}

	if len(segs) == 3 && segs[2] == "delete" && r.Method == http.MethodPost {
		confirmed := r.FormValue("confirm") == "true"
		if err := p.DeleteContent(ctx, pr, ct.Slug, id, confirmed); err != nil {
			http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s?flash=%s", cmsBase, url.QueryEscape("Deleted content entry.")), http.StatusSeeOther)
		return
	}

	http.NotFound(w, r)
}

func (p *Panel) buildListQuery(r *http.Request, pr *Principal, spec ResourceSpec) ListQuery {
	q := r.URL.Query()
	var searchable []string
	sortable := make(map[string]bool)
	for _, f := range spec.Fields {
		if f.Searchable {
			searchable = append(searchable, f.Name)
		}
		if f.Sortable {
			sortable[f.Name] = true
		}
	}
	filters := make(map[string]string)
	sortField := strings.TrimSpace(q.Get("sort"))
	sortDesc := strings.EqualFold(strings.TrimSpace(q.Get("dir")), "desc")

	if viewSlug := strings.TrimSpace(q.Get("view")); viewSlug != "" {
		for _, sv := range spec.SavedViews {
			if sv.Slug == viewSlug {
				for fk, fv := range sv.Filters {
					filters[fk] = fv
				}
				if sortField == "" && sv.SortField != "" {
					sortField = sv.SortField
					sortDesc = sv.SortDesc
				}
				break
			}
		}
	}
	for _, flt := range spec.Filters {
		if v := strings.TrimSpace(q.Get("filter_" + flt.Field)); v != "" {
			filters[flt.Field] = v
		}
	}
	if sortField == "" || !sortable[sortField] {
		sortField = spec.DefaultSort
		sortDesc = spec.DefaultSortDesc
	}
	return ListQuery{
		TenantID:         effectiveTenantID(pr, spec.TenantScoped),
		Search:           q.Get("q"),
		SearchableFields: searchable,
		Filters:          filters,
		SortField:        sortField,
		SortDesc:         sortDesc,
		Page:             parsePageInt(q.Get("page"), 1),
		PerPage:          parsePageInt(q.Get("per_page"), 25),
	}
}

func (p *Panel) serveSignedPreview(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("token")
	claims, ok := p.VerifyPreviewToken(tok)
	if !ok {
		writeJSONError(w, http.StatusForbidden, "INVALID_PREVIEW_TOKEN", "invalid or expired preview token", nil)
		return
	}
	item, revs, err := p.GetContent(claims.TenantID, claims.ContentType, claims.ContentID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	rev := item.CurrentRevision
	if claims.Revision > 0 && claims.Revision != item.CurrentRevision {
		for _, rv := range revs {
			if rv.Revision == claims.Revision {
				item.Title = rv.Title
				item.Excerpt = rv.Excerpt
				item.Status = rv.Status
				p.mu.RLock()
				custom := make(map[string]CustomBlockSpec, len(p.customBlocks))
				for k, v := range p.customBlocks {
					custom[k] = v
				}
				p.mu.RUnlock()
				rendered, _ := RenderBlocksHTMLWithCustom(r.Context(), rv.Blocks, custom)
				item.RenderedHTML = rendered
				rev = rv.Revision
				break
			}
		}
	}
	p.mu.RLock()
	th, hasTheme := p.themes[claims.ThemeID]
	p.mu.RUnlock()
	if !hasTheme {
		th = p.ActiveTheme()
	}

	allThemes := p.Themes()
	switcher := make(map[string]string, len(allThemes))
	for _, cand := range allThemes {
		if candTok, sErr := signPreviewToken(p.csrf.secret, PreviewClaims{
			ContentType: claims.ContentType,
			ContentID:   claims.ContentID,
			ThemeID:     cand.ID,
			Revision:    rev,
			TenantID:    claims.TenantID,
			ExpiresUnix: claims.ExpiresUnix,
		}); sErr == nil {
			switcher[cand.ID] = p.prefix + "/preview?token=" + url.QueryEscape(candTok)
		}
	}
	writeHTML(w, http.StatusOK, renderSignedPreviewHTML(p.prefix, th, item, rev, allThemes, switcher))
}

func (p *Panel) resolveVisibleWidgets(ctx context.Context, pr *Principal) []WidgetData {
	p.mu.RLock()
	specs := slices.Clone(p.widgets)
	p.mu.RUnlock()
	var out []WidgetData
	for _, sp := range specs {
		if sp.RequiredPermission != "" && !pr.HasPermission(sp.RequiredPermission) {
			continue
		}
		if wd, err := sp.Resolve(ctx, p, pr); err == nil {
			out = append(out, wd)
		}
	}
	return out
}

func (p *Panel) listTerms(tenantID, taxonomy string) []Term {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var out []Term
	for _, tm := range p.cms.Terms {
		if taxonomy != "" && tm.Taxonomy != taxonomy {
			continue
		}
		if tenantID != "" && tm.TenantID != "" && tm.TenantID != tenantID {
			continue
		}
		out = append(out, tm)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (p *Panel) getMenu(tenantID, location string) (NavigationMenu, bool) {
	loc := Slugify(location)
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	if tenantID != "" {
		if mn, ok := p.cms.Menus[tenantID+":"+loc]; ok {
			return mn, true
		}
	}
	mn, ok := p.cms.Menus[loc]
	return mn, ok
}

func (p *Panel) listMenus(tenantID string) []NavigationMenu {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var out []NavigationMenu
	for _, mn := range p.cms.Menus {
		if tenantID != "" && mn.TenantID != "" && mn.TenantID != tenantID {
			continue
		}
		out = append(out, mn)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Location < out[j].Location })
	return out
}

func (p *Panel) getSettingsValues(tenantID string) map[string]Record {
	p.mu.RLock()
	groups := make([]SettingsGroup, 0, len(p.settings))
	for _, g := range p.settings {
		groups = append(groups, g)
	}
	p.mu.RUnlock()

	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make(map[string]Record, len(groups))
	for _, g := range groups {
		key := g.Slug
		if tenantID != "" {
			key = tenantID + ":" + g.Slug
		}
		rec := make(Record)
		for _, f := range g.Fields {
			if f.Default != nil {
				rec[f.Name] = f.Default
			}
		}
		if saved, ok := p.cms.Settings[key]; ok {
			for k, v := range saved {
				rec[k] = v
			}
		}
		out[g.Slug] = rec
	}
	return out
}

func extractFormFieldsMap(r *http.Request, specs []FieldSpec) map[string]any {
	_ = r.ParseForm()
	out := make(map[string]any, len(specs))
	for _, f := range specs {
		if f.Type == FieldBoolean {
			out[f.Name] = r.FormValue(f.Name) == "true" || r.FormValue(f.Name) == "on" || r.FormValue(f.Name) == "1"
		} else if vals, ok := r.Form[f.Name]; ok && len(vals) > 0 {
			out[f.Name] = vals[0]
		}
	}
	return out
}

func extractCMSFormInput(r *http.Request, ct ContentTypeSpec) (ContentInput, error) {
	_ = r.ParseForm()
	var blocks []ContentBlock
	if rawBlocks := strings.TrimSpace(r.FormValue("blocks_json")); rawBlocks != "" {
		if err := json.Unmarshal([]byte(rawBlocks), &blocks); err != nil {
			return ContentInput{}, fmt.Errorf("invalid blocks JSON: %w", err)
		}
	}
	return ContentInput{
		Title:           r.FormValue("title"),
		Slug:            r.FormValue("slug"),
		Excerpt:         r.FormValue("excerpt"),
		ParentID:        r.FormValue("parent_id"),
		Blocks:          blocks,
		Fields:          extractFormFieldsMap(r, ct.Fields),
		TermIDs:         r.Form["term_ids"],
		FeaturedMediaID: r.FormValue("featured_media_id"),
		ChangeNote:      r.FormValue("change_note"),
	}, nil
}

func splitCleanSegments(p string) []string {
	var out []string
	for _, s := range strings.Split(strings.Trim(p, "/"), "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func wantsJSON(r *http.Request) bool {
	acc := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(acc, "application/json") && !strings.Contains(acc, "text/html")
}

func decodeJSONMap(w http.ResponseWriter, r *http.Request, maxBytes int64) (map[string]any, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func strOrEmpty(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func writeHTML(w http.ResponseWriter, status int, htmlDoc string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(htmlDoc))
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, code, detail string, fieldErrs map[string][]string) {
	body := map[string]any{
		"status": status,
		"code":   code,
		"detail": detail,
	}
	if len(fieldErrs) > 0 {
		body["errors"] = fieldErrs
	}
	writeJSON(w, status, body)
}

func writeDomainError(w http.ResponseWriter, err error) {
	var verr *ValidationError
	var conflictErr *EditConflictError
	switch {
	case errors.As(err, &verr):
		writeJSONError(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", verr.Error(), verr.Errors)
	case errors.As(err, &conflictErr):
		writeJSON(w, http.StatusConflict, map[string]any{
			"status":   http.StatusConflict,
			"code":     "EDIT_CONFLICT",
			"detail":   conflictErr.Error(),
			"conflict": conflictErr,
		})
	case errors.Is(err, ErrUnauthenticated):
		writeJSONError(w, http.StatusUnauthorized, "UNAUTHENTICATED", err.Error(), nil)
	case errors.Is(err, ErrForbidden):
		writeJSONError(w, http.StatusForbidden, "FORBIDDEN", err.Error(), nil)
	case errors.Is(err, ErrInvalidCSRF):
		writeJSONError(w, http.StatusForbidden, "INVALID_CSRF", err.Error(), nil)
	case errors.Is(err, ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
	case errors.Is(err, ErrConflict):
		writeJSONError(w, http.StatusConflict, "CONFLICT", err.Error(), nil)
	case errors.Is(err, ErrConfirmationRequired), errors.Is(err, ErrInvalidTransition):
		writeJSONError(w, http.StatusUnprocessableEntity, "UNPROCESSABLE_ENTITY", err.Error(), nil)
	case errors.Is(err, ErrUnsupportedMediaType):
		writeJSONError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", err.Error(), nil)
	case errors.Is(err, ErrPayloadTooLarge):
		writeJSONError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", err.Error(), nil)
	case errors.Is(err, ErrStorageQuotaExceeded):
		writeJSONError(w, http.StatusInsufficientStorage, "STORAGE_QUOTA_EXCEEDED", err.Error(), nil)
	case errors.Is(err, ErrSignedLinkInvalid), errors.Is(err, ErrDownloadDenied):
		writeJSONError(w, http.StatusForbidden, "DOWNLOAD_DENIED", err.Error(), nil)
	case errors.Is(err, ErrStorageUnavailable):
		writeJSONError(w, http.StatusBadGateway, "STORAGE_UNAVAILABLE", err.Error(), nil)
	case errors.Is(err, ErrStorageIntegrity):
		writeJSONError(w, http.StatusInternalServerError, "STORAGE_INTEGRITY", err.Error(), nil)
	case errors.Is(err, ErrOverloaded):
		writeJSONError(w, http.StatusTooManyRequests, "OVERLOADED", err.Error(), nil)
	case errors.Is(err, ErrAuditFailed):
		writeJSONError(w, http.StatusInternalServerError, "AUDIT_FAILURE", err.Error(), nil)
	default:
		writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error(), nil)
	}
}
