package notify

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// PreferenceState distinguishes an absent preference from a loaded preference or a failed lookup.
type PreferenceState string

const (
	PreferenceStateAbsent            PreferenceState = "absent"
	PreferenceStateLoaded            PreferenceState = "loaded"
	PreferenceStateFailed            PreferenceState = "failed"
	PreferenceStateBypassedEmergency PreferenceState = "bypassed_emergency"
)

// QuietZoneFallbackPolicy defines how recipient-local quiet hours behave when a recipient's
// time zone is missing or invalid.
type QuietZoneFallbackPolicy string

const (
	// QuietZoneReject rejects the notification with OutcomeRejected (ReasonMissingTimeZone / ReasonInvalidTimeZone).
	QuietZoneReject QuietZoneFallbackPolicy = "reject"
	// QuietZoneUseDefault evaluates quiet hours using the configured default time zone (e.g., "UTC").
	QuietZoneUseDefault QuietZoneFallbackPolicy = "use_default"
	// QuietZoneDefer defers the notification with OutcomeDeferred until a valid zone or window is available.
	QuietZoneDefer QuietZoneFallbackPolicy = "defer"
)

// QuietHoursPolicy defines a recipient-local quiet-hours window (e.g. 22:00 to 07:00).
// StartHour/StartMinute are inclusive; EndHour/EndMinute are exclusive.
type QuietHoursPolicy struct {
	Enabled           bool                    `json:"enabled"`
	StartHour         int                     `json:"start_hour"`
	StartMinute       int                     `json:"start_minute"`
	EndHour           int                     `json:"end_hour"`
	EndMinute         int                     `json:"end_minute"`
	TimeZone          string                  `json:"time_zone,omitempty"`
	DaysOfWeek        []time.Weekday          `json:"days_of_week,omitempty"`
	ExemptChannels    []string                `json:"exempt_channels,omitempty"`
	MissingZonePolicy QuietZoneFallbackPolicy `json:"missing_zone_policy,omitempty"`
	InvalidZonePolicy QuietZoneFallbackPolicy `json:"invalid_zone_policy,omitempty"`
}

// Clone returns a deep copy of QuietHoursPolicy.
func (q QuietHoursPolicy) Clone() QuietHoursPolicy {
	cp := q
	if q.DaysOfWeek != nil {
		cp.DaysOfWeek = append([]time.Weekday(nil), q.DaysOfWeek...)
	}
	if q.ExemptChannels != nil {
		cp.ExemptChannels = append([]string(nil), q.ExemptChannels...)
	}
	return cp
}

// QuietHoursDecision describes the result of evaluating a QuietHoursPolicy at a point in time.
type QuietHoursDecision struct {
	Deferred       bool
	Rejected       bool
	Reason         DecisionReason
	NextEligibleAt *time.Time
	Explanation    string
}

var locationCache sync.Map // map[string]*time.Location

func loadCachedLocation(name string) (*time.Location, error) {
	if name == "" || name == "UTC" || name == "Etc/UTC" {
		return time.UTC, nil
	}
	if v, ok := locationCache.Load(name); ok {
		return v.(*time.Location), nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	locationCache.Store(name, loc)
	return loc, nil
}

// EvaluateQuietHours evaluates qh for a target channel at timestamp now, using recipientZone
// (or qh.TimeZone) and falling back according to MissingZonePolicy / InvalidZonePolicy.
// It supports same-day windows (e.g. 13:00–15:00), cross-midnight windows (e.g. 22:00–07:00),
// day-of-week restrictions, and daylight-saving time (DST) transitions.
func EvaluateQuietHours(now time.Time, qh QuietHoursPolicy, channel, recipientZone, defaultZone string) QuietHoursDecision {
	if !qh.Enabled {
		return QuietHoursDecision{Reason: ReasonEligible}
	}
	chNorm := strings.ToLower(strings.TrimSpace(channel))
	for _, ex := range qh.ExemptChannels {
		if strings.ToLower(strings.TrimSpace(ex)) == chNorm {
			return QuietHoursDecision{Reason: ReasonEligible}
		}
	}

	if qh.StartHour < 0 || qh.StartHour > 23 || qh.EndHour < 0 || qh.EndHour > 23 ||
		qh.StartMinute < 0 || qh.StartMinute > 59 || qh.EndMinute < 0 || qh.EndMinute > 59 {
		return QuietHoursDecision{
			Rejected:    true,
			Reason:      ReasonInvalidInput,
			Explanation: "invalid quiet hours clock configuration",
		}
	}

	zoneName := strings.TrimSpace(recipientZone)
	if zoneName == "" {
		zoneName = strings.TrimSpace(qh.TimeZone)
	}

	missingPolicy := qh.MissingZonePolicy
	if missingPolicy == "" {
		missingPolicy = QuietZoneReject
	}
	invalidPolicy := qh.InvalidZonePolicy
	if invalidPolicy == "" {
		invalidPolicy = QuietZoneReject
	}

	var loc *time.Location
	if zoneName == "" {
		switch missingPolicy {
		case QuietZoneUseDefault:
			def := strings.TrimSpace(defaultZone)
			if def == "" {
				def = "UTC"
			}
			l, err := loadCachedLocation(def)
			if err != nil {
				loc = time.UTC
			} else {
				loc = l
			}
		case QuietZoneDefer:
			next := now.UTC().Add(1 * time.Hour)
			return QuietHoursDecision{
				Deferred:       true,
				Reason:         ReasonMissingTimeZone,
				NextEligibleAt: &next,
				Explanation:    "recipient time zone is missing; deferred by policy",
			}
		default:
			return QuietHoursDecision{
				Rejected:    true,
				Reason:      ReasonMissingTimeZone,
				Explanation: "recipient time zone is required for quiet-hours evaluation",
			}
		}
	} else {
		l, err := loadCachedLocation(zoneName)
		if err != nil {
			switch invalidPolicy {
			case QuietZoneUseDefault:
				def := strings.TrimSpace(defaultZone)
				if def == "" {
					def = "UTC"
				}
				dl, derr := loadCachedLocation(def)
				if derr != nil {
					loc = time.UTC
				} else {
					loc = dl
				}
			case QuietZoneDefer:
				next := now.UTC().Add(1 * time.Hour)
				return QuietHoursDecision{
					Deferred:       true,
					Reason:         ReasonInvalidTimeZone,
					NextEligibleAt: &next,
					Explanation:    fmt.Sprintf("invalid recipient time zone %q; deferred by policy", zoneName),
				}
			default:
				return QuietHoursDecision{
					Rejected:    true,
					Reason:      ReasonInvalidTimeZone,
					Explanation: fmt.Sprintf("invalid recipient time zone %q", zoneName),
				}
			}
		} else {
			loc = l
		}
	}

	localNow := now.In(loc)
	y, m, d := localNow.Date()
	curMins := localNow.Hour()*60 + localNow.Minute()
	startMins := qh.StartHour*60 + qh.StartMinute
	endMins := qh.EndHour*60 + qh.EndMinute

	if startMins == endMins {
		return QuietHoursDecision{Reason: ReasonEligible}
	}

	dayAllowed := func(wd time.Weekday) bool {
		if len(qh.DaysOfWeek) == 0 {
			return true
		}
		for _, allowed := range qh.DaysOfWeek {
			if allowed == wd {
				return true
			}
		}
		return false
	}

	if startMins < endMins {
		// Same-day window (e.g., 13:00 to 15:00)
		if curMins >= startMins && curMins < endMins && dayAllowed(localNow.Weekday()) {
			endLocal := localTimeWithDSTGapAdjust(y, m, d, qh.EndHour, qh.EndMinute, loc)
			if !endLocal.After(localNow) {
				endLocal = localNow.Add(time.Duration(endMins-curMins) * time.Minute)
			}
			nextUTC := endLocal.UTC()
			return QuietHoursDecision{
				Deferred:       true,
				Reason:         ReasonQuietHours,
				NextEligibleAt: &nextUTC,
				Explanation:    fmt.Sprintf("within recipient quiet hours (%02d:%02d-%02d:%02d %s)", qh.StartHour, qh.StartMinute, qh.EndHour, qh.EndMinute, loc.String()),
			}
		}
		return QuietHoursDecision{Reason: ReasonEligible}
	}

	// Cross-midnight window (e.g., 22:00 to 07:00)
	if curMins >= startMins {
		// Evening portion: started today, ends tomorrow at EndHour:EndMinute
		if dayAllowed(localNow.Weekday()) {
			endLocal := localTimeWithDSTGapAdjust(y, m, d+1, qh.EndHour, qh.EndMinute, loc)
			nextUTC := endLocal.UTC()
			return QuietHoursDecision{
				Deferred:       true,
				Reason:         ReasonQuietHours,
				NextEligibleAt: &nextUTC,
				Explanation:    fmt.Sprintf("within cross-midnight quiet hours (%02d:%02d-%02d:%02d %s)", qh.StartHour, qh.StartMinute, qh.EndHour, qh.EndMinute, loc.String()),
			}
		}
	} else if curMins < endMins {
		// Early-morning portion: started yesterday evening, ends today at EndHour:EndMinute
		prevDay := localNow.AddDate(0, 0, -1).Weekday()
		if dayAllowed(prevDay) {
			endLocal := localTimeWithDSTGapAdjust(y, m, d, qh.EndHour, qh.EndMinute, loc)
			if !endLocal.After(localNow) {
				endLocal = localNow.Add(time.Duration(endMins-curMins) * time.Minute)
			}
			nextUTC := endLocal.UTC()
			return QuietHoursDecision{
				Deferred:       true,
				Reason:         ReasonQuietHours,
				NextEligibleAt: &nextUTC,
				Explanation:    fmt.Sprintf("within cross-midnight quiet hours (%02d:%02d-%02d:%02d %s)", qh.StartHour, qh.StartMinute, qh.EndHour, qh.EndMinute, loc.String()),
			}
		}
	}

	return QuietHoursDecision{Reason: ReasonEligible}
}

// localTimeWithDSTGapAdjust constructs a local time on (y, m, d) at (hour, min).
// If (hour, min) falls inside a spring-forward DST gap (where Go's time.Date maps backwards
// by 1 hour into the previous offset), it advances to the post-transition valid clock time.
func localTimeWithDSTGapAdjust(y int, m time.Month, d, hour, min int, loc *time.Location) time.Time {
	t := time.Date(y, m, d, hour, min, 0, 0, loc)
	if t.Hour() < hour {
		// Spring-forward gap (e.g., 02:30 jumped back to 01:30 EST): advance by 1 hour into EDT
		t = t.Add(1 * time.Hour)
	}
	return t
}

// RecipientPreferences stores a recipient's consent, opt-outs, preferred channels,
// locale, time zone, quiet hours, and per-channel destination overrides.
type RecipientPreferences struct {
	TenantID          string              `json:"tenant_id,omitempty"`
	RecipientID       string              `json:"recipient_id"`
	Version           uint64              `json:"version,omitempty"`
	GlobalOptOut      bool                `json:"global_opt_out"`
	CategoryOptOut    map[string]bool     `json:"category_opt_out,omitempty"`
	CategoryOptIn     map[string]bool     `json:"category_opt_in,omitempty"`
	ChannelOptOut     map[string]bool     `json:"channel_opt_out,omitempty"`
	PreferredChannels []string            `json:"preferred_channels,omitempty"`
	CategoryChannels  map[string][]string `json:"category_channels,omitempty"`
	Destinations      map[string]string   `json:"destinations,omitempty"`
	Locale            string              `json:"locale,omitempty"`
	TimeZone          string              `json:"time_zone,omitempty"`
	QuietHours        *QuietHoursPolicy   `json:"quiet_hours,omitempty"`
	FrequencyCap      *FrequencyCapPolicy `json:"frequency_cap,omitempty"`
	UpdatedAt         time.Time           `json:"updated_at,omitempty"`
}

// Clone returns a deep copy of RecipientPreferences.
func (rp *RecipientPreferences) Clone() *RecipientPreferences {
	if rp == nil {
		return nil
	}
	cp := *rp
	if rp.CategoryOptOut != nil {
		cp.CategoryOptOut = make(map[string]bool, len(rp.CategoryOptOut))
		for k, v := range rp.CategoryOptOut {
			cp.CategoryOptOut[k] = v
		}
	}
	if rp.CategoryOptIn != nil {
		cp.CategoryOptIn = make(map[string]bool, len(rp.CategoryOptIn))
		for k, v := range rp.CategoryOptIn {
			cp.CategoryOptIn[k] = v
		}
	}
	if rp.ChannelOptOut != nil {
		cp.ChannelOptOut = make(map[string]bool, len(rp.ChannelOptOut))
		for k, v := range rp.ChannelOptOut {
			cp.ChannelOptOut[k] = v
		}
	}
	if rp.PreferredChannels != nil {
		cp.PreferredChannels = append([]string(nil), rp.PreferredChannels...)
	}
	if rp.CategoryChannels != nil {
		cp.CategoryChannels = make(map[string][]string, len(rp.CategoryChannels))
		for k, v := range rp.CategoryChannels {
			cp.CategoryChannels[k] = append([]string(nil), v...)
		}
	}
	cp.Destinations = cloneStringMap(rp.Destinations)
	if rp.QuietHours != nil {
		q := rp.QuietHours.Clone()
		cp.QuietHours = &q
	}
	if rp.FrequencyCap != nil {
		fc := *rp.FrequencyCap
		cp.FrequencyCap = &fc
	}
	return &cp
}

// PreferenceProvider resolves recipient preferences.
// Returning (nil, false, nil) indicates no preferences are stored for the recipient
// (PreferenceStateAbsent), whereas returning a non-nil error indicates a failed lookup
// (PreferenceStateFailed).
type PreferenceProvider interface {
	LookupPreferences(ctx context.Context, tenantID, recipientID string) (*RecipientPreferences, bool, error)
}

// PreferenceProviderFunc adapts a function into a PreferenceProvider.
type PreferenceProviderFunc func(ctx context.Context, tenantID, recipientID string) (*RecipientPreferences, bool, error)

// LookupPreferences invokes f.
func (f PreferenceProviderFunc) LookupPreferences(ctx context.Context, tenantID, recipientID string) (*RecipientPreferences, bool, error) {
	return f(ctx, tenantID, recipientID)
}

// MemoryPreferenceStore is a thread-safe, tenant-scoped in-memory PreferenceProvider.
type MemoryPreferenceStore struct {
	mu    sync.RWMutex
	items map[string]*RecipientPreferences
}

// NewMemoryPreferenceStore creates a new in-memory preference store.
func NewMemoryPreferenceStore() *MemoryPreferenceStore {
	return &MemoryPreferenceStore{
		items: make(map[string]*RecipientPreferences),
	}
}

func prefKey(tenantID, recipientID string) string {
	return strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(recipientID)
}

// Set stores or updates preferences for (prefs.TenantID, prefs.RecipientID), incrementing Version.
func (s *MemoryPreferenceStore) Set(prefs RecipientPreferences) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := prefKey(prefs.TenantID, prefs.RecipientID)
	cp := prefs.Clone()
	if existing, ok := s.items[k]; ok && cp.Version <= existing.Version {
		cp.Version = existing.Version + 1
	} else if cp.Version == 0 {
		cp.Version = 1
	}
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = time.Now().UTC()
	}
	s.items[k] = cp
}

// Delete removes stored preferences for (tenantID, recipientID).
func (s *MemoryPreferenceStore) Delete(tenantID, recipientID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, prefKey(tenantID, recipientID))
}

// LookupPreferences retrieves preferences for (tenantID, recipientID).
func (s *MemoryPreferenceStore) LookupPreferences(ctx context.Context, tenantID, recipientID string) (*RecipientPreferences, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.items[prefKey(tenantID, recipientID)]
	if !ok {
		return nil, false, nil
	}
	return p.Clone(), true, nil
}

// AudienceResolver expands an AudienceID into concrete RecipientTargets within a tenant scope.
type AudienceResolver interface {
	ResolveAudience(ctx context.Context, tenantID, audienceID string) ([]RecipientTarget, error)
}

// AudienceResolverFunc adapts a function into an AudienceResolver.
type AudienceResolverFunc func(ctx context.Context, tenantID, audienceID string) ([]RecipientTarget, error)

// ResolveAudience invokes f.
func (f AudienceResolverFunc) ResolveAudience(ctx context.Context, tenantID, audienceID string) ([]RecipientTarget, error) {
	return f(ctx, tenantID, audienceID)
}

// DestinationResolver looks up per-channel destination addresses/tokens for a recipient.
type DestinationResolver interface {
	ResolveDestinations(ctx context.Context, tenantID, recipientID string) (map[string]string, error)
}

// DestinationResolverFunc adapts a function into a DestinationResolver.
type DestinationResolverFunc func(ctx context.Context, tenantID, recipientID string) (map[string]string, error)

// ResolveDestinations invokes f.
func (f DestinationResolverFunc) ResolveDestinations(ctx context.Context, tenantID, recipientID string) (map[string]string, error) {
	return f(ctx, tenantID, recipientID)
}

// RenderRequest supplies recipient, locale, channel, template, and payload context to a ContentRenderer.
type RenderRequest struct {
	TenantID     string            `json:"tenant_id,omitempty"`
	RecipientID  string            `json:"recipient_id"`
	Channel      string            `json:"channel"`
	Category     string            `json:"category,omitempty"`
	Locale       string            `json:"locale,omitempty"`
	TemplateID   string            `json:"template_id,omitempty"`
	Title        string            `json:"title"`
	Body         string            `json:"body"`
	MarkdownBody string            `json:"markdown_body,omitempty"`
	ActionURL    string            `json:"action_url,omitempty"`
	Payload      any               `json:"payload,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// RenderedContent is returned by a ContentRenderer.
type RenderedContent struct {
	Title                string            `json:"title"`
	Body                 string            `json:"body"`
	HTMLBody             string            `json:"html_body,omitempty"`
	MarkdownBody         string            `json:"markdown_body,omitempty"`
	ActionURL            string            `json:"action_url,omitempty"`
	ContentType          string            `json:"content_type,omitempty"`
	MultipartAlternative bool              `json:"multipart_alternative,omitempty"`
	Metadata             map[string]string `json:"metadata,omitempty"`
}

// ContentRenderer renders or localizes notification content for a specific recipient and channel.
type ContentRenderer interface {
	RenderContent(ctx context.Context, req RenderRequest) (RenderedContent, error)
}

// ContentRendererFunc adapts a function into a ContentRenderer.
type ContentRendererFunc func(ctx context.Context, req RenderRequest) (RenderedContent, error)

// RenderContent invokes f.
func (f ContentRendererFunc) RenderContent(ctx context.Context, req RenderRequest) (RenderedContent, error) {
	return f(ctx, req)
}

// EmergencyAuthRequest is passed to an EmergencyAuthorizer when a notification targets a category
// configured with CategoryPolicy{Mandatory: true}.
type EmergencyAuthRequest struct {
	TenantID       string
	Category       string
	RecipientID    string
	NotificationID string
	Priority       Priority
}

// EmergencyAuthorizer explicitly authorizes mandatory/emergency notifications to bypass
// recipient opt-outs and quiet hours. Ordinary caller-supplied Metadata can never enable
// mandatory delivery without both a registered Mandatory CategoryPolicy and an EmergencyAuthorizer.
type EmergencyAuthorizer interface {
	AuthorizeEmergency(ctx context.Context, req EmergencyAuthRequest) (bool, error)
}

// EmergencyAuthorizerFunc adapts a function into an EmergencyAuthorizer.
type EmergencyAuthorizerFunc func(ctx context.Context, req EmergencyAuthRequest) (bool, error)

// AuthorizeEmergency invokes f.
func (f EmergencyAuthorizerFunc) AuthorizeEmergency(ctx context.Context, req EmergencyAuthRequest) (bool, error) {
	return f(ctx, req)
}

// FallbackMode governs when a fallback channel in a fallback chain is attempted.
type FallbackMode string

const (
	// FallbackNone disables channel fallback; all selected channels are attempted independently.
	FallbackNone FallbackMode = "none"
	// FallbackOnPolicyOrPreHandoff falls back to the next channel in the chain when the primary
	// channel is opted out, disabled, or missing a destination.
	FallbackOnPolicyOrPreHandoff FallbackMode = "on_policy_or_pre_handoff"
	// FallbackOnPermanentFailure falls back on policy/pre-handoff suppression OR a proven
	// non-retryable permanent handler failure (OutcomeFailedPermanent).
	FallbackOnPermanentFailure FallbackMode = "on_permanent_failure"
	// FallbackOnTransientExhausted falls back on policy/pre-handoff suppression, permanent failure,
	// OR when retryable transient failures exhaust the retry budget (OutcomeFailedTransient).
	FallbackOnTransientExhausted FallbackMode = "on_transient_exhausted"
)

// FallbackPolicy defines channel fallback behavior.
// By default, AllowFallbackOnUncertain is false so an OutcomeUncertain primary attempt
// never triggers a duplicate delivery on a secondary channel.
type FallbackPolicy struct {
	Mode                     FallbackMode `json:"mode"`
	FallbackChannels         []string     `json:"fallback_channels,omitempty"`
	AllowFallbackOnUncertain bool         `json:"allow_fallback_on_uncertain,omitempty"`
}

// RetryPolicy configures bounded retry behavior for transient channel handler failures.
type RetryPolicy struct {
	MaxAttempts       int           `json:"max_attempts"`
	InitialBackoff    time.Duration `json:"initial_backoff"`
	MaxBackoff        time.Duration `json:"max_backoff"`
	BackoffMultiplier float64       `json:"backoff_multiplier"`
	JitterRatio       float64       `json:"jitter_ratio"`
	MaxElapsedTime    time.Duration `json:"max_elapsed_time"`
	AttemptTimeout    time.Duration `json:"attempt_timeout"`
	RetryOnUncertain  bool          `json:"retry_on_uncertain"`
}

// DefaultRetryPolicy returns conservative bounded retry defaults.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts:       2,
		InitialBackoff:    10 * time.Millisecond,
		MaxBackoff:        2 * time.Second,
		BackoffMultiplier: 2.0,
		JitterRatio:       0.1,
		MaxElapsedTime:    10 * time.Second,
		AttemptTimeout:    0, // Honors caller context deadline unless explicitly set > 0
		RetryOnUncertain:  false,
	}
}

// ComputeBackoff returns the delay before attemptNumber (1-based retry index, where 1 is after the 1st failure),
// honoring providerRetryAfter if positive and bounding by MaxBackoff.
func (rp RetryPolicy) ComputeBackoff(retryIndex int, providerRetryAfter time.Duration, jitterSeed uint64) time.Duration {
	if providerRetryAfter > 0 {
		delay := providerRetryAfter
		if rp.MaxBackoff > 0 && delay > rp.MaxBackoff {
			delay = rp.MaxBackoff
		}
		return delay
	}
	base := rp.InitialBackoff
	if base <= 0 {
		base = 10 * time.Millisecond
	}
	mult := rp.BackoffMultiplier
	if mult <= 1.0 {
		mult = 1.0
	}
	scaled := float64(base)
	if retryIndex > 1 && mult > 1.0 {
		scaled = float64(base) * math.Pow(mult, float64(retryIndex-1))
	}
	if rp.MaxBackoff > 0 && scaled > float64(rp.MaxBackoff) {
		scaled = float64(rp.MaxBackoff)
	}
	if rp.JitterRatio > 0 && rp.JitterRatio <= 1.0 {
		// Deterministic splitmix64-style hash of jitterSeed for fast, lock-free jitter in [-JitterRatio, +JitterRatio]
		z := jitterSeed + 0x9e3779b97f4a7c15
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		z = z ^ (z >> 31)
		unit := (float64(z&0xffff)/65535.0)*2.0 - 1.0
		scaled = scaled * (1.0 + rp.JitterRatio*unit)
		if scaled < 0 {
			scaled = 0
		}
	}
	return time.Duration(scaled)
}

// FrequencyCapPolicy defines a process-local (or store-backed) per-recipient delivery cap
// within a sliding time window.
type FrequencyCapPolicy struct {
	MaxDeliveries int           `json:"max_deliveries"`
	Window        time.Duration `json:"window"`
	PerChannel    bool          `json:"per_channel"`
	PerCategory   bool          `json:"per_category"`
	DeferOnCap    bool          `json:"defer_on_cap"`
}

// CategoryPolicy defines policy defaults, mandatory/consent rules, fallback chains,
// quiet hours, frequency caps, and retry overrides for a notification category/topic.
type CategoryPolicy struct {
	Category             string              `json:"category"`
	Mandatory            bool                `json:"mandatory"`
	RequireExplicitOptIn bool                `json:"require_explicit_opt_in"`
	DefaultChannels      []string            `json:"default_channels,omitempty"`
	FallbackPolicy       FallbackPolicy      `json:"fallback_policy,omitempty"`
	QuietHours           *QuietHoursPolicy   `json:"quiet_hours,omitempty"`
	FrequencyCap         *FrequencyCapPolicy `json:"frequency_cap,omitempty"`
	CoalesceWindow       time.Duration       `json:"coalesce_window,omitempty"`
	RetryPolicy          *RetryPolicy        `json:"retry_policy,omitempty"`
}

// Clone returns a deep copy of CategoryPolicy.
func (cp CategoryPolicy) Clone() CategoryPolicy {
	out := cp
	if cp.DefaultChannels != nil {
		out.DefaultChannels = append([]string(nil), cp.DefaultChannels...)
	}
	if cp.FallbackPolicy.FallbackChannels != nil {
		out.FallbackPolicy.FallbackChannels = append([]string(nil), cp.FallbackPolicy.FallbackChannels...)
	}
	if cp.QuietHours != nil {
		q := cp.QuietHours.Clone()
		out.QuietHours = &q
	}
	if cp.FrequencyCap != nil {
		fc := *cp.FrequencyCap
		out.FrequencyCap = &fc
	}
	if cp.RetryPolicy != nil {
		rp := *cp.RetryPolicy
		out.RetryPolicy = &rp
	}
	return out
}

// TenantPolicy defines tenant-level channel restrictions, defaults, time zone, and rate caps.
type TenantPolicy struct {
	TenantID         string              `json:"tenant_id"`
	Suspended        bool                `json:"suspended"`
	AllowedChannels  []string            `json:"allowed_channels,omitempty"`
	DisabledChannels []string            `json:"disabled_channels,omitempty"`
	DefaultChannels  []string            `json:"default_channels,omitempty"`
	DefaultTimeZone  string              `json:"default_time_zone,omitempty"`
	QuietHours       *QuietHoursPolicy   `json:"quiet_hours,omitempty"`
	FrequencyCap     *FrequencyCapPolicy `json:"frequency_cap,omitempty"`
}

// Clone returns a deep copy of TenantPolicy.
func (tp TenantPolicy) Clone() TenantPolicy {
	out := tp
	if tp.AllowedChannels != nil {
		out.AllowedChannels = append([]string(nil), tp.AllowedChannels...)
	}
	if tp.DisabledChannels != nil {
		out.DisabledChannels = append([]string(nil), tp.DisabledChannels...)
	}
	if tp.DefaultChannels != nil {
		out.DefaultChannels = append([]string(nil), tp.DefaultChannels...)
	}
	if tp.QuietHours != nil {
		q := tp.QuietHours.Clone()
		out.QuietHours = &q
	}
	if tp.FrequencyCap != nil {
		fc := *tp.FrequencyCap
		out.FrequencyCap = &fc
	}
	return out
}

// OverloadPolicy defines behavior when bounded concurrency or async queue capacity is saturated.
type OverloadPolicy string

const (
	// OverloadReject immediately rejects excess work with ErrOverloaded / OutcomeRejected.
	OverloadReject OverloadPolicy = "reject"
	// OverloadWait blocks until admission capacity becomes available or ctx is canceled.
	OverloadWait OverloadPolicy = "wait"
	// OverloadHandOff stages the notification into the configured OutboxStore when capacity is full.
	OverloadHandOff OverloadPolicy = "handoff"
)
