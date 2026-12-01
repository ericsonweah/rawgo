package booking

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	ErrNotFound            = errors.New("booking: requested entity not found")
	ErrValidation          = errors.New("booking: validation failed")
	ErrSlotUnavailable     = errors.New("booking: requested slot or resource is no longer available")
	ErrCapacityExhausted   = errors.New("booking: capacity exhausted (sold out or fully held)")
	ErrSeatUnavailable     = errors.New("booking: one or more selected seats are already held or sold")
	ErrHoldExpired         = errors.New("booking: checkout hold has expired or was already consumed")
	ErrIdempotencyConflict = errors.New("booking: idempotency key reused with conflicting parameters")
	ErrVersionConflict     = errors.New("booking: concurrent state modification conflict")
	ErrNoticeCutoff        = errors.New("booking: action violates minimum advance notice cutoff")
	ErrDuplicateCheckIn    = errors.New("booking: anti-passback violation (ticket already checked in)")
	ErrWrongCheckInTarget  = errors.New("booking: ticket belongs to a different event or session")
	ErrTicketNotFulfilled  = errors.New("booking: ticket or booking is unpaid or cancelled")
	ErrPromoInvalid        = errors.New("booking: promo code is invalid, expired, or exhausted")
	ErrPackageInvalid      = errors.New("booking: session package pass is expired, exhausted, or ineligible")
)

// SchedulingMode defines Calendly++ / Cal.com++ host assignment and slot aggregation modes.
type SchedulingMode string

const (
	ModeOneOnOne    SchedulingMode = "1_on_1"
	ModeCollective  SchedulingMode = "collective"
	ModeRoundRobin  SchedulingMode = "round_robin"
	ModeSeatedGroup SchedulingMode = "group"
)

// RoundRobinStrategy controls fair host selection in ModeRoundRobin pools.
type RoundRobinStrategy string

const (
	StrategyWeighted              RoundRobinStrategy = "weighted"
	StrategyLeastRecentlyAssigned RoundRobinStrategy = "least_recently_assigned"
	StrategyEqualizedHours        RoundRobinStrategy = "equalized_hours"
	StrategyStrictPriority        RoundRobinStrategy = "strict_priority"
)

// EventFormat classifies physical vs virtual delivery.
type EventFormat string

const (
	FormatInPerson EventFormat = "in_person"
	FormatVirtual  EventFormat = "virtual"
	FormatHybrid   EventFormat = "hybrid"
)

// Location models a clinic, salon, office, or campus branch.
type Location struct {
	ID                     string    `json:"id"`
	TenantID               string    `json:"tenant_id,omitempty"`
	Slug                   string    `json:"slug"`
	Name                   string    `json:"name"`
	Address                string    `json:"address,omitempty"`
	TimeZone               string    `json:"timezone"`
	Latitude               float64   `json:"latitude,omitempty"`
	Longitude              float64   `json:"longitude,omitempty"`
	TravelBufferDefaultMin int       `json:"travel_buffer_default_min,omitempty"`
	Active                 bool      `json:"active"`
	CreatedAt              time.Time `json:"created_at"`
}

// Resource models either a dedicated physical room/court/chair (Quantity=1) or a shared equipment pool (Quantity=N).
type Resource struct {
	ID         string    `json:"id"`
	TenantID   string    `json:"tenant_id,omitempty"`
	Slug       string    `json:"slug"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`      // "room" | "equipment" | "court" | "chair" | "vehicle"
	PoolSlug   string    `json:"pool_slug"` // Shared pool identifier (e.g., "exam-room", "ultrasound")
	LocationID string    `json:"location_id,omitempty"`
	Quantity   int       `json:"quantity"` // Total concurrent units available (default 1)
	Active     bool      `json:"active"`
	CreatedAt  time.Time `json:"created_at"`
}

// ShiftInterval defines a local wall-clock working interval [StartClock, EndClock), e.g., "09:00" to "12:30".
type ShiftInterval struct {
	StartClock string `json:"start_clock"` // HH:MM
	EndClock   string `json:"end_clock"`   // HH:MM
	LocationID string `json:"location_id,omitempty"`
}

// DateAvailabilityOverride overrides a provider's weekly schedule on a specific YYYY-MM-DD local date.
type DateAvailabilityOverride struct {
	Date        string          `json:"date"`                  // YYYY-MM-DD in provider TimeZone
	Unavailable bool            `json:"unavailable,omitempty"` // True for full day off / PTO
	Shifts      []ShiftInterval `json:"shifts,omitempty"`
	Reason      string          `json:"reason,omitempty"`
}

// AntiBurnoutCaps enforces provider health & workload limits.
type AntiBurnoutCaps struct {
	MaxBookingsPerDay      int `json:"max_bookings_per_day,omitempty"`
	MaxBookedMinutesPerDay int `json:"max_booked_minutes_per_day,omitempty"`
	MaxBookedMinutesPerWk  int `json:"max_booked_minutes_per_week,omitempty"`
	MinBreakMins           int `json:"min_break_mins,omitempty"`
}

// Provider models a bookable staff member, clinician, host, or instructor.
type Provider struct {
	ID             string                     `json:"id"`
	TenantID       string                     `json:"tenant_id,omitempty"`
	Handle         string                     `json:"handle"` // Public /@handle slug
	Name           string                     `json:"name"`
	Email          string                     `json:"email"`
	Title          string                     `json:"title,omitempty"`
	Bio            string                     `json:"bio,omitempty"`
	AvatarURL      string                     `json:"avatar_url,omitempty"`
	TimeZone       string                     `json:"timezone"`
	LocationIDs    []string                   `json:"location_ids,omitempty"`
	ServiceIDs     []string                   `json:"service_ids,omitempty"`
	WeeklyShifts   map[string][]ShiftInterval `json:"weekly_shifts"` // "0".."6" (Sunday..Saturday) or "monday".."sunday"
	DateOverrides  []DateAvailabilityOverride `json:"date_overrides,omitempty"`
	Holidays       []string                   `json:"holidays,omitempty"` // YYYY-MM-DD blackout dates
	BurnoutCaps    AntiBurnoutCaps            `json:"burnout_caps,omitempty"`
	Weight         int                        `json:"weight,omitempty"`   // Relative weight for weighted round-robin (default 1)
	Priority       int                        `json:"priority,omitempty"` // Lower = higher priority in strict waterfall
	LastAssignedAt time.Time                  `json:"last_assigned_at,omitempty"`
	ExternalBusy   []TimeInterval             `json:"external_busy,omitempty"`
	FeedEpoch      int64                      `json:"feed_epoch"`
	Active         bool                       `json:"active"`
	CreatedAt      time.Time                  `json:"created_at"`
}

// ServiceExtra models an optional add-on (e.g., "Extended Diagnostic Scan +15m +$40").
type ServiceExtra struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	DurationMins int    `json:"duration_mins"`
	PriceMinor   int64  `json:"price_minor"`
	MaxQuantity  int    `json:"max_quantity,omitempty"`
}

// DurationTierOption allows customers to pick among tiered appointment lengths (e.g. 30m / 60m / 90m).
type DurationTierOption struct {
	DurationMins int    `json:"duration_mins"`
	Label        string `json:"label,omitempty"`
	PriceMinor   int64  `json:"price_minor"`
}

// ResourceRequirement specifies a conjunctive resource constraint required simultaneously with the host(s).
type ResourceRequirement struct {
	ResourceID string `json:"resource_id,omitempty"` // Specific resource ID, OR:
	PoolSlug   string `json:"pool_slug,omitempty"`   // Any resource in PoolSlug with available capacity >= Quantity
	Quantity   int    `json:"quantity"`              // Units required (default 1)
}

// CancellationTier defines one refund bracket based on hours remaining before StartUTC.
type CancellationTier struct {
	MinHoursBefore float64 `json:"min_hours_before"` // e.g. 24.0 -> if cancelled >= 24h before start, RefundBPS applies
	RefundBPS      int     `json:"refund_bps"`       // 10000 = 100%, 5000 = 50%, 0 = 0%
	FeeMinor       int64   `json:"fee_minor,omitempty"`
}

// CancellationPolicy governs reschedule/cancellation notice cutoffs and time-tiered partial refunds.
type CancellationPolicy struct {
	MinRescheduleNoticeMins int                `json:"min_reschedule_notice_mins,omitempty"`
	MinCancelNoticeMins     int                `json:"min_cancel_notice_mins,omitempty"`
	Tiers                   []CancellationTier `json:"tiers,omitempty"` // Evaluated from highest MinHoursBefore downward
}

// ServiceCategory groups bookable services.
type ServiceCategory struct {
	ID          string `json:"id"`
	TenantID    string `json:"tenant_id,omitempty"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	SortOrder   int    `json:"sort_order,omitempty"`
}

// Service models an Amelia Pro++ bookable service, consultation, class, or clinical procedure.
type Service struct {
	ID                     string                `json:"id"`
	TenantID               string                `json:"tenant_id,omitempty"`
	CategoryID             string                `json:"category_id,omitempty"`
	Slug                   string                `json:"slug"`
	Name                   string                `json:"name"`
	Description            string                `json:"description,omitempty"`
	Format                 EventFormat           `json:"format"` // in_person | virtual | hybrid
	DurationMins           int                   `json:"duration_mins"`
	SlotStepMins           int                   `json:"slot_step_mins,omitempty"` // Grid increment (default 15 or DurationMins)
	DurationOptions        []DurationTierOption  `json:"duration_options,omitempty"`
	BeforeBufferMins       int                   `json:"before_buffer_mins,omitempty"`
	AfterBufferMins        int                   `json:"after_buffer_mins,omitempty"`
	LocationChangeoverMins int                   `json:"location_changeover_mins,omitempty"` // Travel buffer when switching locations
	MinNoticeMins          int                   `json:"min_notice_mins,omitempty"`
	MaxHorizonDays         int                   `json:"max_horizon_days,omitempty"`
	Currency               string                `json:"currency"`
	PriceMinor             int64                 `json:"price_minor"`
	PaymentMode            string                `json:"payment_mode,omitempty"`  // "free" | "full_prepay" | "deposit" | "on_site" | "auth_hold"
	DepositType            string                `json:"deposit_type,omitempty"`  // "none" | "fixed" | "percent"
	DepositValue           int64                 `json:"deposit_value,omitempty"` // Minor units when fixed, BPS (e.g. 2500=25%) or 1..100 when percent
	MinAttendees           int                   `json:"min_attendees,omitempty"`
	MaxAttendees           int                   `json:"max_attendees"` // 1 for 1-on-1, >1 for group classes/tours
	MaxExtraGuests         int                   `json:"max_extra_guests,omitempty"`
	Extras                 []ServiceExtra        `json:"extras,omitempty"`
	RequiredResources      []ResourceRequirement `json:"required_resources,omitempty"`
	CancellationPolicy     CancellationPolicy    `json:"cancellation_policy,omitempty"`
	IntakeFieldGroupSlug   string                `json:"intake_field_group_slug,omitempty"`
	ColorToken             string                `json:"color_token,omitempty"`
	Active                 bool                  `json:"active"`
	CreatedAt              time.Time             `json:"created_at"`
}

// SessionPackage models a multi-appointment bundle (e.g., "10-Session Physiotherapy Pass").
type SessionPackage struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id,omitempty"`
	Slug          string    `json:"slug"`
	Name          string    `json:"name"`
	Description   string    `json:"description,omitempty"`
	ServiceIDs    []string  `json:"service_ids"`
	TotalSessions int       `json:"total_sessions"`
	ValidityDays  int       `json:"validity_days"`
	Currency      string    `json:"currency"`
	PriceMinor    int64     `json:"price_minor"`
	Active        bool      `json:"active"`
	CreatedAt     time.Time `json:"created_at"`
}

// PackageRedemptionEntry logs a credit consumption or refund on a CustomerPackagePass.
type PackageRedemptionEntry struct {
	TimestampUTC  time.Time `json:"timestamp_utc"`
	Delta         int       `json:"delta"` // -1 on redeem, +1 on cancellation restore
	AppointmentID string    `json:"appointment_id"`
	Note          string    `json:"note,omitempty"`
}

// CustomerPackagePass tracks purchased session credits and expiration for a customer.
type CustomerPackagePass struct {
	ID                string                   `json:"id"`
	TenantID          string                   `json:"tenant_id,omitempty"`
	Code              string                   `json:"code"`
	PackageID         string                   `json:"package_id"`
	CustomerEmail     string                   `json:"customer_email"`
	CustomerName      string                   `json:"customer_name"`
	TotalSessions     int                      `json:"total_sessions"`
	RemainingSessions int                      `json:"remaining_sessions"`
	PaymentID         string                   `json:"payment_id,omitempty"`
	ExpiresAtUTC      time.Time                `json:"expires_at_utc"`
	Ledger            []PackageRedemptionEntry `json:"ledger,omitempty"`
	CreatedAt         time.Time                `json:"created_at"`
}

// SchedulingLink models a Calendly++ / Cal.com++ scheduling endpoint (1-on-1, Collective, Round-Robin, or Group).
type SchedulingLink struct {
	ID                 string             `json:"id"`
	TenantID           string             `json:"tenant_id,omitempty"`
	Handle             string             `json:"handle"` // Owner or team handle (/@handle/slug)
	Slug               string             `json:"slug"`
	Title              string             `json:"title"`
	Description        string             `json:"description,omitempty"`
	Mode               SchedulingMode     `json:"mode"`
	RoundRobinStrategy RoundRobinStrategy `json:"round_robin_strategy,omitempty"`
	ServiceID          string             `json:"service_id"`
	ProviderIDs        []string           `json:"provider_ids"` // All co-hosts for Collective; candidate pool for Round-Robin
	LocationID         string             `json:"location_id,omitempty"`
	Active             bool               `json:"active"`
	CreatedAt          time.Time          `json:"created_at"`
}

// RoutingQuestion defines an intake field on a Smart Routing Form.
type RoutingQuestion struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Type     string   `json:"type"` // text | email | select | radio | number
	Options  []string `json:"options,omitempty"`
	Required bool     `json:"required,omitempty"`
}

// RoutingCondition evaluates one intake answer on a Smart Routing Form.
type RoutingCondition struct {
	Field    string `json:"field"`
	Operator string `json:"operator"` // == | != | contains | in | >= | <=
	Value    string `json:"value"`
}

// RoutingRule routes matching submissions to a SchedulingLink, StaffPool, Event, or safe URL.
type RoutingRule struct {
	ID         string             `json:"id"`
	Label      string             `json:"label,omitempty"`
	Conditions []RoutingCondition `json:"conditions"`  // Conjunctive AND
	TargetKind string             `json:"target_kind"` // "scheduling_link" | "provider" | "event" | "url"
	TargetRef  string             `json:"target_ref"`  // Link slug, provider handle, event slug, or safe URL
}

// RoutingForm models a Calendly++ declarative intake router.
type RoutingForm struct {
	ID                 string            `json:"id"`
	TenantID           string            `json:"tenant_id,omitempty"`
	Slug               string            `json:"slug"`
	Title              string            `json:"title"`
	Description        string            `json:"description,omitempty"`
	Questions          []RoutingQuestion `json:"questions"`
	Rules              []RoutingRule     `json:"rules"`
	FallbackTargetKind string            `json:"fallback_target_kind"`
	FallbackTargetRef  string            `json:"fallback_target_ref"`
	Active             bool              `json:"active"`
	CreatedAt          time.Time         `json:"created_at"`
}

// PollCandidateSlot is one proposed meeting window in a Group Meeting Poll ("Find a Time").
type PollCandidateSlot struct {
	SlotID   string    `json:"slot_id"`
	StartUTC time.Time `json:"start_utc"`
	EndUTC   time.Time `json:"end_utc"`
}

// PollParticipantVote records one voter's availability across candidate slots.
type PollParticipantVote struct {
	VoterEmail  string            `json:"voter_email"`
	VoterName   string            `json:"voter_name"`
	TimeZone    string            `json:"timezone"`
	Preferences map[string]string `json:"preferences"` // slot_id -> "preferred" | "available" | "unavailable"
	VotedAtUTC  time.Time         `json:"voted_at_utc"`
}

// MeetingPoll models a "Find a Time" group poll that can 1-click finalize into a confirmed appointment or event.
type MeetingPoll struct {
	ID                  string                `json:"id"`
	TenantID            string                `json:"tenant_id,omitempty"`
	Slug                string                `json:"slug"`
	Title               string                `json:"title"`
	Description         string                `json:"description,omitempty"`
	OrganizerProviderID string                `json:"organizer_provider_id,omitempty"`
	OrganizerName       string                `json:"organizer_name"`
	OrganizerEmail      string                `json:"organizer_email"`
	ServiceID           string                `json:"service_id,omitempty"`
	DurationMins        int                   `json:"duration_mins"`
	TimeZone            string                `json:"timezone"`
	Format              EventFormat           `json:"format"`
	CandidateSlots      []PollCandidateSlot   `json:"candidate_slots"`
	Votes               []PollParticipantVote `json:"votes,omitempty"`
	Status              string                `json:"status"` // "open" | "finalized" | "closed"
	WinningSlotID       string                `json:"winning_slot_id,omitempty"`
	FinalAppointmentID  string                `json:"final_appointment_id,omitempty"`
	CreatedAt           time.Time             `json:"created_at"`
}

// ============================================================================
// Pillar C — Events Calendar Pro++ & Event Tickets Plus++ Models
// ============================================================================

// SeatSpec models an individual reserved seat or table spot on a pure-SVG Venue Seating Map.
type SeatSpec struct {
	ID         string  `json:"id"`      // e.g., "ORCH-A-01" or "TBL1-S3"
	Section    string  `json:"section"` // e.g., "Orchestra", "VIP Tables", "Balcony"
	Row        string  `json:"row"`
	Number     string  `json:"number"`
	TableID    string  `json:"table_id,omitempty"`
	TierID     string  `json:"tier_id,omitempty"`    // Optional ticket tier binding
	X          float64 `json:"x"`                    // SVG viewBox X coordinate
	Y          float64 `json:"y"`                    // SVG viewBox Y coordinate
	Accessible bool    `json:"accessible,omitempty"` // Wheelchair / companion accessible seat
}

// SeatingTableSpec models a visual stage or table shape on the pure-SVG Venue Map.
type SeatingTableSpec struct {
	ID     string  `json:"id"`
	Label  string  `json:"label"`
	Shape  string  `json:"shape"` // "stage" | "round_table" | "rect_table" | "zone"
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// VenueSeatingMap defines a zero-dependency SVG floorplan & interactive seat map.
type VenueSeatingMap struct {
	ViewBoxWidth  float64            `json:"viewbox_width"`
	ViewBoxHeight float64            `json:"viewbox_height"`
	Fixtures      []SeatingTableSpec `json:"fixtures,omitempty"`
	Seats         []SeatSpec         `json:"seats,omitempty"`
}

// Venue models an event location with fire-code capacity, coordinates, accessibility notes, and optional SVG seating map.
type Venue struct {
	ID                 string           `json:"id"`
	TenantID           string           `json:"tenant_id,omitempty"`
	Slug               string           `json:"slug"`
	Name               string           `json:"name"`
	Address            string           `json:"address"`
	City               string           `json:"city,omitempty"`
	Country            string           `json:"country,omitempty"`
	TimeZone           string           `json:"timezone"`
	Latitude           float64          `json:"latitude,omitempty"`
	Longitude          float64          `json:"longitude,omitempty"`
	FireCodeCapacity   int              `json:"fire_code_capacity"`
	AccessibilityNotes string           `json:"accessibility_notes,omitempty"`
	SeatingMap         *VenueSeatingMap `json:"seating_map,omitempty"`
	CreatedAt          time.Time        `json:"created_at"`
}

// Organizer models an event host organization or producer.
type Organizer struct {
	ID         string `json:"id"`
	TenantID   string `json:"tenant_id,omitempty"`
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	Email      string `json:"email"`
	Phone      string `json:"phone,omitempty"`
	WebsiteURL string `json:"website_url,omitempty"`
}

// Speaker models a conference speaker, panelist, or performer.
type Speaker struct {
	ID           string `json:"id"`
	TenantID     string `json:"tenant_id,omitempty"`
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Title        string `json:"title,omitempty"`
	Organization string `json:"organization,omitempty"`
	Bio          string `json:"bio,omitempty"`
	AvatarURL    string `json:"avatar_url,omitempty"`
}

// Sponsor models an event sponsor tier & link.
type Sponsor struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Tier       string `json:"tier"` // Platinum | Gold | Silver | Community
	WebsiteURL string `json:"website_url,omitempty"`
	LogoURL    string `json:"logo_url,omitempty"`
}

// EventTrack models a parallel conference track (e.g., "Systems Track", "AI Track").
type EventTrack struct {
	ID    string `json:"id"`
	Slug  string `json:"slug"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// EventSession models a specific session inside a Multi-Track Conference Agenda.
type EventSession struct {
	ID            string    `json:"id"`
	TrackID       string    `json:"track_id"`
	Title         string    `json:"title"`
	Description   string    `json:"description,omitempty"`
	RoomName      string    `json:"room_name,omitempty"`
	ResourceID    string    `json:"resource_id,omitempty"`
	SpeakerIDs    []string  `json:"speaker_ids,omitempty"`
	StartUTC      time.Time `json:"start_utc"`
	EndUTC        time.Time `json:"end_utc"`
	RoomCapacity  int       `json:"room_capacity,omitempty"`
	RegisteredIDs []string  `json:"registered_ids,omitempty"` // TicketIDs or AttendeeEmails registered for this session
}

// TicketTier models a Free RSVP or Paid Ticket Tier (Early Bird, GA, VIP, Group Table Bundle).
type TicketTier struct {
	ID                    string     `json:"id"`
	EventID               string     `json:"event_id"`
	Slug                  string     `json:"slug"`
	Name                  string     `json:"name"`
	Description           string     `json:"description,omitempty"`
	Kind                  string     `json:"kind"` // "rsvp" | "early_bird" | "general" | "vip" | "table_bundle"
	Currency              string     `json:"currency"`
	PriceMinor            int64      `json:"price_minor"`
	BundleSize            int        `json:"bundle_size,omitempty"` // Seats/tickets issued per unit purchased (default 1; e.g., 8 for Table)
	MaxQuantity           int        `json:"max_quantity"`          // Tier-specific cap (0 = bounded by SharedPool / Venue)
	MinPerOrder           int        `json:"min_per_order,omitempty"`
	MaxPerOrder           int        `json:"max_per_order,omitempty"`
	SharedPoolID          string     `json:"shared_pool_id,omitempty"`           // Shares capacity across tiers so total never exceeds fire code
	SaleStartUTC          *time.Time `json:"sale_start_utc,omitempty"`           // Auto-activate by timestamp
	SaleEndUTC            *time.Time `json:"sale_end_utc,omitempty"`             // Auto-close Early Bird by timestamp
	ActivateAfterTierSold string     `json:"activate_after_tier_sold,omitempty"` // Auto-activate GA once Early Bird tier sells out!
	RequiresSeatSelection bool       `json:"requires_seat_selection,omitempty"`
	AllowMultiReentry     bool       `json:"allow_multi_reentry,omitempty"`
	IntakeFieldGroupSlug  string     `json:"intake_field_group_slug,omitempty"`
	Active                bool       `json:"active"`
}

// SharedCapacityPool enforces a hard combined ceiling across multiple TicketTiers (e.g., Venue Fire-Code Cap).
type SharedCapacityPool struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Capacity int    `json:"capacity"`
}

// Event models a single, multi-day, all-day, or recurring (RRULE) in-person, virtual, or hybrid event.
type Event struct {
	ID                 string               `json:"id"`
	TenantID           string               `json:"tenant_id,omitempty"`
	Slug               string               `json:"slug"`
	Title              string               `json:"title"`
	Summary            string               `json:"summary,omitempty"`
	Description        string               `json:"description,omitempty"`
	Status             string               `json:"status"` // "draft" | "published" | "cancelled"
	Format             EventFormat          `json:"format"` // "in_person" | "virtual" | "hybrid"
	Categories         []string             `json:"categories,omitempty"`
	Tags               []string             `json:"tags,omitempty"`
	VenueID            string               `json:"venue_id,omitempty"`
	OrganizerID        string               `json:"organizer_id,omitempty"`
	SpeakerIDs         []string             `json:"speaker_ids,omitempty"`
	Sponsors           []Sponsor            `json:"sponsors,omitempty"`
	FeaturedImageURL   string               `json:"featured_image_url,omitempty"`
	VirtualMeetingURL  string               `json:"virtual_meeting_url,omitempty"`
	Series             RecurrenceSeries     `json:"series"`         // Authoritative TimeZone + StartDate/StartClock/Duration + RRULE/RDATE/EXDATE/Overrides
	TotalCapacity      int                  `json:"total_capacity"` // Global per-occurrence fire-code cap (0 = unlimited unless Venue.FireCodeCapacity > 0)
	SharedPools        []SharedCapacityPool `json:"shared_pools,omitempty"`
	TicketTiers        []TicketTier         `json:"ticket_tiers,omitempty"`
	RSVPEnabled        bool                 `json:"rsvp_enabled,omitempty"`
	RSVPCapacity       int                  `json:"rsvp_capacity,omitempty"`
	WaitlistEnabled    bool                 `json:"waitlist_enabled"`
	AllowMultiDayPass  bool                 `json:"allow_multi_day_pass,omitempty"`
	CancellationPolicy CancellationPolicy   `json:"cancellation_policy,omitempty"`
	Tracks             []EventTrack         `json:"tracks,omitempty"`
	Sessions           []EventSession       `json:"sessions,omitempty"`
	CreatedAt          time.Time            `json:"created_at"`
	UpdatedAt          time.Time            `json:"updated_at"`
}

// PromoCode models a percentage or fixed minor-unit discount coupon with usage, date, and tier constraints.
type PromoCode struct {
	ID              string     `json:"id"`
	TenantID        string     `json:"tenant_id,omitempty"`
	Code            string     `json:"code"`           // Case-insensitive normalized uppercase
	DiscountType    string     `json:"discount_type"`  // "percent_bps" | "fixed_minor"
	DiscountValue   int64      `json:"discount_value"` // e.g., 2000 for 20% or 1500 for $15.00
	Currency        string     `json:"currency,omitempty"`
	MaxUses         int        `json:"max_uses,omitempty"`
	UsedCount       int        `json:"used_count"`
	ValidFromUTC    *time.Time `json:"valid_from_utc,omitempty"`
	ValidUntilUTC   *time.Time `json:"valid_until_utc,omitempty"`
	AllowedEventIDs []string   `json:"allowed_event_ids,omitempty"`
	AllowedTierIDs  []string   `json:"allowed_tier_ids,omitempty"`
	Active          bool       `json:"active"`
}

// ============================================================================
// Operational Live Entities (Holds, Appointments, Orders, Tickets, RSVPs, Waitlists, Check-Ins)
// ============================================================================

// Hold locks appointment intervals (providers + resources) or event ticket quantities/seats for a bounded TTL.
type Hold struct {
	ID                 string `json:"id"`
	TenantID           string `json:"tenant_id,omitempty"`
	Kind               string `json:"kind"`   // "appointment" | "event_ticket" | "waitlist_offer"
	Status             string `json:"status"` // "active" | "converted" | "expired" | "released"
	IdempotencyKey     string `json:"idempotency_key,omitempty"`
	RequestFingerprint string `json:"request_fingerprint,omitempty"`
	CustomerEmail      string `json:"customer_email,omitempty"`
	CustomerName       string `json:"customer_name,omitempty"`

	// Appointment hold fields
	ServiceID          string         `json:"service_id,omitempty"`
	SchedulingLinkID   string         `json:"scheduling_link_id,omitempty"`
	LocationID         string         `json:"location_id,omitempty"`
	ProviderIDs        []string       `json:"provider_ids,omitempty"`
	AllocatedResources map[string]int `json:"allocated_resources,omitempty"` // ResourceID -> Quantity locked
	PartySize          int            `json:"party_size,omitempty"`
	StartUTC           time.Time      `json:"start_utc"`
	EndUTC             time.Time      `json:"end_utc"`
	BufferedStartUTC   time.Time      `json:"buffered_start_utc"`
	BufferedEndUTC     time.Time      `json:"buffered_end_utc"`

	// Event ticket hold fields
	EventID         string         `json:"event_id,omitempty"`
	OccurrenceKey   string         `json:"occurrence_key,omitempty"`
	TierQuantities  map[string]int `json:"tier_quantities,omitempty"` // TierID -> units (already multiplied by BundleSize where needed, or raw tier qty)
	SeatIDs         []string       `json:"seat_ids,omitempty"`
	WaitlistEntryID string         `json:"waitlist_entry_id,omitempty"`

	ConvertedEntityID string    `json:"converted_entity_id,omitempty"`
	CreatedAtUTC      time.Time `json:"created_at_utc"`
	ExpiresAtUTC      time.Time `json:"expires_at_utc"`
}

// SelectedExtra records an add-on chosen on an Appointment.
type SelectedExtra struct {
	ExtraID      string `json:"extra_id"`
	Name         string `json:"name"`
	Quantity     int    `json:"quantity"`
	DurationMins int    `json:"duration_mins"`
	PriceMinor   int64  `json:"price_minor"`
}

// Appointment models a confirmed, pending-payment, rescheduled, cancelled, completed, or no-show booking.
type Appointment struct {
	ID                  string          `json:"id"`
	Reference           string          `json:"reference"` // Human-friendly e.g. "APT-8F3K92"
	TenantID            string          `json:"tenant_id,omitempty"`
	ServiceID           string          `json:"service_id"`
	SchedulingLinkID    string          `json:"scheduling_link_id,omitempty"`
	LocationID          string          `json:"location_id,omitempty"`
	ProviderIDs         []string        `json:"provider_ids"` // Primary + Collective co-hosts
	AllocatedResources  map[string]int  `json:"allocated_resources,omitempty"`
	Status              string          `json:"status"` // "pending_payment" | "confirmed" | "checked_in" | "completed" | "cancelled" | "no_show"
	StartUTC            time.Time       `json:"start_utc"`
	EndUTC              time.Time       `json:"end_utc"`
	BufferedStartUTC    time.Time       `json:"buffered_start_utc"`
	BufferedEndUTC      time.Time       `json:"buffered_end_utc"`
	HostTimeZone        string          `json:"host_timezone"`
	CustomerTimeZone    string          `json:"customer_timezone"`
	CustomerName        string          `json:"customer_name"`
	CustomerEmail       string          `json:"customer_email"`
	CustomerPhone       string          `json:"customer_phone,omitempty"`
	ExtraGuests         int             `json:"extra_guests,omitempty"`
	PartySize           int             `json:"party_size"` // 1 + ExtraGuests
	SelectedExtras      []SelectedExtra `json:"selected_extras,omitempty"`
	IntakeAnswers       map[string]any  `json:"intake_answers,omitempty"`
	ProviderNotes       string          `json:"provider_notes,omitempty"`
	Currency            string          `json:"currency"`
	SubtotalMinor       int64           `json:"subtotal_minor"`
	DiscountMinor       int64           `json:"discount_minor,omitempty"`
	TotalMinor          int64           `json:"total_minor"`
	DepositDueMinor     int64           `json:"deposit_due_minor,omitempty"`
	PaidMinor           int64           `json:"paid_minor"`
	RefundedMinor       int64           `json:"refunded_minor,omitempty"`
	BalanceDueMinor     int64           `json:"balance_due_minor,omitempty"`
	PaymentStatus       string          `json:"payment_status"` // "not_required" | "unpaid" | "deposit_paid" | "authorized" | "paid" | "partially_refunded" | "refunded"
	PaymentID           string          `json:"payment_id,omitempty"`
	PackagePassID       string          `json:"package_pass_id,omitempty"`
	VirtualRoomURL      string          `json:"virtual_room_url,omitempty"`
	QRToken             string          `json:"qr_token,omitempty"`
	CustomerPortalToken string          `json:"customer_portal_token,omitempty"`
	CheckedInAtUTC      *time.Time      `json:"checked_in_at_utc,omitempty"`
	CheckedInBy         string          `json:"checked_in_by,omitempty"`
	Sequence            int             `json:"sequence"` // Incremented on reschedule for RFC 5545 .ics SEQUENCE
	IdempotencyKey      string          `json:"idempotency_key,omitempty"`
	CreatedAtUTC        time.Time       `json:"created_at_utc"`
	UpdatedAtUTC        time.Time       `json:"updated_at_utc"`
	CancelledAtUTC      *time.Time      `json:"cancelled_at_utc,omitempty"`
}

// TicketOrder models a customer checkout order for one or more Event Tickets.
type TicketOrder struct {
	ID                  string         `json:"id"`
	Reference           string         `json:"reference"` // e.g. "ORD-4D9A21"
	TenantID            string         `json:"tenant_id,omitempty"`
	EventID             string         `json:"event_id"`
	OccurrenceKey       string         `json:"occurrence_key"`
	Status              string         `json:"status"` // "pending_payment" | "confirmed" | "cancelled" | "refunded"
	BuyerName           string         `json:"buyer_name"`
	BuyerEmail          string         `json:"buyer_email"`
	BuyerTimeZone       string         `json:"buyer_timezone"`
	PromoCode           string         `json:"promo_code,omitempty"`
	Currency            string         `json:"currency"`
	SubtotalMinor       int64          `json:"subtotal_minor"`
	DiscountMinor       int64          `json:"discount_minor,omitempty"`
	TotalMinor          int64          `json:"total_minor"`
	PaidMinor           int64          `json:"paid_minor"`
	RefundedMinor       int64          `json:"refunded_minor,omitempty"`
	PaymentStatus       string         `json:"payment_status"`
	PaymentID           string         `json:"payment_id,omitempty"`
	TicketIDs           []string       `json:"ticket_ids"`
	IntakeAnswers       map[string]any `json:"intake_answers,omitempty"`
	CustomerPortalToken string         `json:"customer_portal_token,omitempty"`
	IdempotencyKey      string         `json:"idempotency_key,omitempty"`
	CreatedAtUTC        time.Time      `json:"created_at_utc"`
	UpdatedAtUTC        time.Time      `json:"updated_at_utc"`
}

// TicketCheckInScan records one door or session scan event.
type TicketCheckInScan struct {
	ScannedAtUTC time.Time `json:"scanned_at_utc"`
	DoorID       string    `json:"door_id"`
	OperatorID   string    `json:"operator_id"`
	SessionID    string    `json:"session_id,omitempty"`
	DayKey       string    `json:"day_key,omitempty"` // YYYY-MM-DD for multi-day passes
}

// TicketIssued models an individual attendee ticket with cryptographic QR token and anti-passback check-in state.
type TicketIssued struct {
	ID              string              `json:"id"`
	Code            string              `json:"code"` // Human-readable badge code e.g. "TKT-72B91C"
	TenantID        string              `json:"tenant_id,omitempty"`
	OrderID         string              `json:"order_id"`
	EventID         string              `json:"event_id"`
	OccurrenceKey   string              `json:"occurrence_key"`
	TierID          string              `json:"tier_id"`
	TierName        string              `json:"tier_name"`
	SeatID          string              `json:"seat_id,omitempty"`
	AttendeeName    string              `json:"attendee_name"`
	AttendeeEmail   string              `json:"attendee_email"`
	Status          string              `json:"status"` // "valid" | "checked_in" | "cancelled" | "transferred"
	QRToken         string              `json:"qr_token"`
	CheckedInAtUTC  *time.Time          `json:"checked_in_at_utc,omitempty"`
	CheckedInDoorID string              `json:"checked_in_door_id,omitempty"`
	CheckedInBy     string              `json:"checked_in_by,omitempty"`
	ScanHistory     []TicketCheckInScan `json:"scan_history,omitempty"`
	SessionIDs      []string            `json:"session_ids,omitempty"` // Personal conference agenda session selections
	CreatedAtUTC    time.Time           `json:"created_at_utc"`
}

// RSVPResponse models a free event RSVP ("going", "maybe", "declined") with optional guest count.
type RSVPResponse struct {
	ID                  string     `json:"id"`
	TenantID            string     `json:"tenant_id,omitempty"`
	EventID             string     `json:"event_id"`
	OccurrenceKey       string     `json:"occurrence_key"`
	AttendeeName        string     `json:"attendee_name"`
	AttendeeEmail       string     `json:"attendee_email"`
	Response            string     `json:"response"` // "going" | "maybe" | "declined"
	Guests              int        `json:"guests,omitempty"`
	PartySize           int        `json:"party_size"` // 1 + Guests when "going"
	Notes               string     `json:"notes,omitempty"`
	QRToken             string     `json:"qr_token,omitempty"`
	CustomerPortalToken string     `json:"customer_portal_token,omitempty"`
	CheckedInAtUTC      *time.Time `json:"checked_in_at_utc,omitempty"`
	CreatedAtUTC        time.Time  `json:"created_at_utc"`
	UpdatedAtUTC        time.Time  `json:"updated_at_utc"`
}

// WaitlistEntry models an automated waitlist registration for a sold-out service slot or event tier.
type WaitlistEntry struct {
	ID                string     `json:"id"`
	TenantID          string     `json:"tenant_id,omitempty"`
	TargetKind        string     `json:"target_kind"` // "appointment_slot" | "event_tier" | "event_rsvp"
	ServiceID         string     `json:"service_id,omitempty"`
	SlotStartUTC      *time.Time `json:"slot_start_utc,omitempty"`
	EventID           string     `json:"event_id,omitempty"`
	OccurrenceKey     string     `json:"occurrence_key,omitempty"`
	TierID            string     `json:"tier_id,omitempty"`
	Quantity          int        `json:"quantity"`
	CustomerName      string     `json:"customer_name"`
	CustomerEmail     string     `json:"customer_email"`
	CustomerTimeZone  string     `json:"customer_timezone,omitempty"`
	Status            string     `json:"status"` // "waiting" | "offered" | "claimed" | "expired" | "cancelled"
	OfferHoldID       string     `json:"offer_hold_id,omitempty"`
	OfferClaimToken   string     `json:"offer_claim_token,omitempty"`
	OfferExpiresAtUTC *time.Time `json:"offer_expires_at_utc,omitempty"`
	CreatedAtUTC      time.Time  `json:"created_at_utc"`
}

// CheckInScanResult reports the structured outcome of scanning a ticket or appointment QR token at the door.
type CheckInScanResult struct {
	Valid              bool       `json:"valid"`
	AlertCode          string     `json:"alert_code"` // "OK" | "ALREADY_CHECKED_IN" | "WRONG_EVENT" | "WRONG_SESSION" | "CANCELLED_OR_UNPAID" | "INVALID_TOKEN"
	Message            string     `json:"message"`
	EntityKind         string     `json:"entity_kind,omitempty"` // "ticket" | "appointment" | "rsvp"
	TicketID           string     `json:"ticket_id,omitempty"`
	AppointmentID      string     `json:"appointment_id,omitempty"`
	Reference          string     `json:"reference,omitempty"`
	AttendeeName       string     `json:"attendee_name,omitempty"`
	AttendeeEmail      string     `json:"attendee_email,omitempty"`
	TierName           string     `json:"tier_name,omitempty"`
	SeatID             string     `json:"seat_id,omitempty"`
	PriorCheckedInAt   *time.Time `json:"prior_checked_in_at,omitempty"`
	PriorCheckedInDoor string     `json:"prior_checked_in_door,omitempty"`
	CheckedInCount     int        `json:"checked_in_count"`
	TotalIssuedCount   int        `json:"total_issued_count"`
}

// StateSnapshot holds the full serializable state of a Booking & Events Engine.
type StateSnapshot struct {
	Version         int64                          `json:"version"`
	Locations       map[string]Location            `json:"locations,omitempty"`
	Resources       map[string]Resource            `json:"resources,omitempty"`
	Providers       map[string]Provider            `json:"providers,omitempty"`
	Categories      map[string]ServiceCategory     `json:"categories,omitempty"`
	Services        map[string]Service             `json:"services,omitempty"`
	Packages        map[string]SessionPackage      `json:"packages,omitempty"`
	PackagePasses   map[string]CustomerPackagePass `json:"package_passes,omitempty"`
	SchedulingLinks map[string]SchedulingLink      `json:"scheduling_links,omitempty"`
	RoutingForms    map[string]RoutingForm         `json:"routing_forms,omitempty"`
	MeetingPolls    map[string]MeetingPoll         `json:"meeting_polls,omitempty"`
	Venues          map[string]Venue               `json:"venues,omitempty"`
	Organizers      map[string]Organizer           `json:"organizers,omitempty"`
	Speakers        map[string]Speaker             `json:"speakers,omitempty"`
	Events          map[string]Event               `json:"events,omitempty"`
	PromoCodes      map[string]PromoCode           `json:"promo_codes,omitempty"`
	Holds           map[string]Hold                `json:"holds,omitempty"`
	Appointments    map[string]Appointment         `json:"appointments,omitempty"`
	TicketOrders    map[string]TicketOrder         `json:"ticket_orders,omitempty"`
	Tickets         map[string]TicketIssued        `json:"tickets,omitempty"`
	RSVPs           map[string]RSVPResponse        `json:"rsvps,omitempty"`
	Waitlist        map[string]WaitlistEntry       `json:"waitlist,omitempty"`
	RevokedFeedIDs  map[string]bool                `json:"revoked_feed_ids,omitempty"`
}

func (s *StateSnapshot) ensureMaps() {
	if s.Locations == nil {
		s.Locations = make(map[string]Location)
	}
	if s.Resources == nil {
		s.Resources = make(map[string]Resource)
	}
	if s.Providers == nil {
		s.Providers = make(map[string]Provider)
	}
	if s.Categories == nil {
		s.Categories = make(map[string]ServiceCategory)
	}
	if s.Services == nil {
		s.Services = make(map[string]Service)
	}
	if s.Packages == nil {
		s.Packages = make(map[string]SessionPackage)
	}
	if s.PackagePasses == nil {
		s.PackagePasses = make(map[string]CustomerPackagePass)
	}
	if s.SchedulingLinks == nil {
		s.SchedulingLinks = make(map[string]SchedulingLink)
	}
	if s.RoutingForms == nil {
		s.RoutingForms = make(map[string]RoutingForm)
	}
	if s.MeetingPolls == nil {
		s.MeetingPolls = make(map[string]MeetingPoll)
	}
	if s.Venues == nil {
		s.Venues = make(map[string]Venue)
	}
	if s.Organizers == nil {
		s.Organizers = make(map[string]Organizer)
	}
	if s.Speakers == nil {
		s.Speakers = make(map[string]Speaker)
	}
	if s.Events == nil {
		s.Events = make(map[string]Event)
	}
	if s.PromoCodes == nil {
		s.PromoCodes = make(map[string]PromoCode)
	}
	if s.Holds == nil {
		s.Holds = make(map[string]Hold)
	}
	if s.Appointments == nil {
		s.Appointments = make(map[string]Appointment)
	}
	if s.TicketOrders == nil {
		s.TicketOrders = make(map[string]TicketOrder)
	}
	if s.Tickets == nil {
		s.Tickets = make(map[string]TicketIssued)
	}
	if s.RSVPs == nil {
		s.RSVPs = make(map[string]RSVPResponse)
	}
	if s.Waitlist == nil {
		s.Waitlist = make(map[string]WaitlistEntry)
	}
	if s.RevokedFeedIDs == nil {
		s.RevokedFeedIDs = make(map[string]bool)
	}
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	if prefix == "" {
		return hex.EncodeToString(b[:])
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

func newRefCode(prefix string) string {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	var b [6]byte
	_, _ = rand.Read(b[:])
	var out [6]byte
	for i := range b {
		out[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return prefix + "-" + string(out[:])
}

func slugify(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// SanitizeCSVCell neutralizes OWASP CSV / spreadsheet formula injection (=, +, -, @, \t, \r).
func SanitizeCSVCell(raw string) string {
	if raw == "" {
		return ""
	}
	switch raw[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + raw
	default:
		return raw
	}
}

// ============================================================================
// Persistence Backends: MemoryStore, Atomic FileStore, Parameterized SQLStore
// ============================================================================

// Store persists StateSnapshot atomically with optimistic compare-and-swap (CAS) version checking.
type Store interface {
	LoadState(ctx context.Context) (StateSnapshot, error)
	SaveStateCAS(ctx context.Context, expectedVersion int64, next StateSnapshot) error
}

func cloneStateSnapshot(src StateSnapshot) StateSnapshot {
	out := StateSnapshot{
		Version:         src.Version,
		Locations:       maps.Clone(src.Locations),
		Resources:       maps.Clone(src.Resources),
		Providers:       maps.Clone(src.Providers),
		Categories:      maps.Clone(src.Categories),
		Services:        maps.Clone(src.Services),
		Packages:        maps.Clone(src.Packages),
		PackagePasses:   maps.Clone(src.PackagePasses),
		SchedulingLinks: maps.Clone(src.SchedulingLinks),
		RoutingForms:    maps.Clone(src.RoutingForms),
		MeetingPolls:    maps.Clone(src.MeetingPolls),
		Venues:          maps.Clone(src.Venues),
		Organizers:      maps.Clone(src.Organizers),
		Speakers:        maps.Clone(src.Speakers),
		Events:          maps.Clone(src.Events),
		PromoCodes:      maps.Clone(src.PromoCodes),
		Holds:           maps.Clone(src.Holds),
		Appointments:    maps.Clone(src.Appointments),
		TicketOrders:    maps.Clone(src.TicketOrders),
		Tickets:         maps.Clone(src.Tickets),
		RSVPs:           maps.Clone(src.RSVPs),
		Waitlist:        maps.Clone(src.Waitlist),
		RevokedFeedIDs:  maps.Clone(src.RevokedFeedIDs),
	}
	for k, h := range out.Holds {
		h.ProviderIDs = slices.Clone(h.ProviderIDs)
		h.AllocatedResources = maps.Clone(h.AllocatedResources)
		h.TierQuantities = maps.Clone(h.TierQuantities)
		h.SeatIDs = slices.Clone(h.SeatIDs)
		out.Holds[k] = h
	}
	for k, a := range out.Appointments {
		a.ProviderIDs = slices.Clone(a.ProviderIDs)
		a.AllocatedResources = maps.Clone(a.AllocatedResources)
		a.SelectedExtras = slices.Clone(a.SelectedExtras)
		out.Appointments[k] = a
	}
	for k, t := range out.Tickets {
		t.ScanHistory = slices.Clone(t.ScanHistory)
		t.SessionIDs = slices.Clone(t.SessionIDs)
		out.Tickets[k] = t
	}
	out.ensureMaps()
	return out
}

// MemoryStore is an in-memory CAS-guarded Store.
type MemoryStore struct {
	mu    sync.RWMutex
	state StateSnapshot
}

// NewMemoryStore constructs an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	var st StateSnapshot
	st.ensureMaps()
	return &MemoryStore{state: st}
}

func (m *MemoryStore) LoadState(_ context.Context) (StateSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneStateSnapshot(m.state), nil
}

func (m *MemoryStore) SaveStateCAS(_ context.Context, expectedVersion int64, next StateSnapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Version != expectedVersion {
		return ErrVersionConflict
	}
	next.Version = expectedVersion + 1
	m.state = cloneStateSnapshot(next)
	return nil
}

// FileStore persists StateSnapshot to disk via temp-file + fsync + atomic rename.
type FileStore struct {
	mu   sync.Mutex
	path string
}

// NewFileStore opens or initializes an atomic JSON FileStore at path.
func NewFileStore(path string) (*FileStore, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return nil, errors.New("booking: valid file path required for FileStore")
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0o700); err != nil {
		return nil, err
	}
	return &FileStore{path: clean}, nil
}

func (f *FileStore) LoadState(_ context.Context) (StateSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadUnlocked()
}

func (f *FileStore) loadUnlocked() (StateSnapshot, error) {
	var st StateSnapshot
	raw, err := os.ReadFile(f.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			st.ensureMaps()
			return st, nil
		}
		return StateSnapshot{}, err
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &st); err != nil {
			return StateSnapshot{}, err
		}
	}
	st.ensureMaps()
	return st, nil
}

func (f *FileStore) SaveStateCAS(_ context.Context, expectedVersion int64, next StateSnapshot) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, err := f.loadUnlocked()
	if err != nil {
		return err
	}
	if cur.Version != expectedVersion {
		return ErrVersionConflict
	}
	next.Version = expectedVersion + 1
	raw, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", f.path, time.Now().UnixNano())
	fh, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := fh.Write(raw); err != nil {
		_ = fh.Close()
		_ = os.Remove(tmp)
		return err
	}
	_ = fh.Sync()
	if err := fh.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, f.path)
}

// SQLDialect selects parameter placeholder formatting across SQLite/MySQL ("?") and PostgreSQL ("$1").
type SQLDialect string

const (
	SQLDialectQuestion SQLDialect = "question" // SQLite & MySQL
	SQLDialectDollar   SQLDialect = "dollar"   // PostgreSQL
)

// SQLStore persists Booking state and normalized relational lookup indexes in any standard *sql.DB
// with atomic compare-and-swap (version CAS) conflict detection.
type SQLStore struct {
	db       *sql.DB
	dialect  SQLDialect
	stateKey string
}

// NewSQLStore creates the schema tables (if absent) and returns a parameterized SQLStore.
func NewSQLStore(ctx context.Context, db *sql.DB, dialect SQLDialect, stateKey string) (*SQLStore, error) {
	if db == nil {
		return nil, errors.New("booking: non-nil *sql.DB required")
	}
	if dialect == "" {
		dialect = SQLDialectQuestion
	}
	if strings.TrimSpace(stateKey) == "" {
		stateKey = "default"
	}
	s := &SQLStore{db: db, dialect: dialect, stateKey: strings.TrimSpace(stateKey)}
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *SQLStore) ph(n int) string {
	if s.dialect == SQLDialectDollar {
		return fmt.Sprintf("$%d", n)
	}
	return "?"
}

func (s *SQLStore) ensureSchema(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS booking_os_snapshots (
			state_key VARCHAR(128) PRIMARY KEY,
			version BIGINT NOT NULL,
			payload_json TEXT NOT NULL,
			updated_at VARCHAR(64) NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS booking_os_appointments_idx (
			id VARCHAR(128) PRIMARY KEY,
			state_key VARCHAR(128) NOT NULL,
			service_id VARCHAR(128) NOT NULL,
			status VARCHAR(64) NOT NULL,
			customer_email VARCHAR(255) NOT NULL,
			start_unix BIGINT NOT NULL,
			end_unix BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_booking_os_appt_window ON booking_os_appointments_idx (state_key, start_unix, end_unix)`,
		`CREATE TABLE IF NOT EXISTS booking_os_tickets_idx (
			id VARCHAR(128) PRIMARY KEY,
			state_key VARCHAR(128) NOT NULL,
			event_id VARCHAR(128) NOT NULL,
			occurrence_key VARCHAR(128) NOT NULL,
			tier_id VARCHAR(128) NOT NULL,
			seat_id VARCHAR(128) NOT NULL,
			status VARCHAR(64) NOT NULL,
			attendee_email VARCHAR(255) NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_booking_os_tkt_event ON booking_os_tickets_idx (state_key, event_id, occurrence_key)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLStore) LoadState(ctx context.Context) (StateSnapshot, error) {
	var ver int64
	var raw string
	q := `SELECT version, payload_json FROM booking_os_snapshots WHERE state_key = ` + s.ph(1)
	err := s.db.QueryRowContext(ctx, q, s.stateKey).Scan(&ver, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		var empty StateSnapshot
		empty.ensureMaps()
		return empty, nil
	}
	if err != nil {
		return StateSnapshot{}, err
	}
	var st StateSnapshot
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return StateSnapshot{}, err
	}
	st.Version = ver
	st.ensureMaps()
	return st, nil
}

func (s *SQLStore) SaveStateCAS(ctx context.Context, expectedVersion int64, next StateSnapshot) error {
	next.Version = expectedVersion + 1
	rawBytes, err := json.Marshal(next)
	if err != nil {
		return err
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if expectedVersion == 0 {
		ins := fmt.Sprintf(
			`INSERT INTO booking_os_snapshots (state_key, version, payload_json, updated_at) VALUES (%s, %s, %s, %s)`,
			s.ph(1), s.ph(2), s.ph(3), s.ph(4),
		)
		if _, err := tx.ExecContext(ctx, ins, s.stateKey, next.Version, string(rawBytes), nowStr); err != nil {
			return ErrVersionConflict
		}
	} else {
		upd := fmt.Sprintf(
			`UPDATE booking_os_snapshots SET version = %s, payload_json = %s, updated_at = %s WHERE state_key = %s AND version = %s`,
			s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5),
		)
		res, err := tx.ExecContext(ctx, upd, next.Version, string(rawBytes), nowStr, s.stateKey, expectedVersion)
		if err != nil {
			return err
		}
		rows, err := res.RowsAffected()
		if err != nil || rows != 1 {
			return ErrVersionConflict
		}
	}

	// Keep relational secondary index tables synchronized inside the same SQL transaction
	delAppt := `DELETE FROM booking_os_appointments_idx WHERE state_key = ` + s.ph(1)
	if _, err := tx.ExecContext(ctx, delAppt, s.stateKey); err != nil {
		return err
	}
	insAppt := fmt.Sprintf(
		`INSERT INTO booking_os_appointments_idx (id, state_key, service_id, status, customer_email, start_unix, end_unix) VALUES (%s, %s, %s, %s, %s, %s, %s)`,
		s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6), s.ph(7),
	)
	for _, a := range next.Appointments {
		if _, err := tx.ExecContext(ctx, insAppt, a.ID, s.stateKey, a.ServiceID, a.Status, a.CustomerEmail, a.StartUTC.Unix(), a.EndUTC.Unix()); err != nil {
			return err
		}
	}

	delTkt := `DELETE FROM booking_os_tickets_idx WHERE state_key = ` + s.ph(1)
	if _, err := tx.ExecContext(ctx, delTkt, s.stateKey); err != nil {
		return err
	}
	insTkt := fmt.Sprintf(
		`INSERT INTO booking_os_tickets_idx (id, state_key, event_id, occurrence_key, tier_id, seat_id, status, attendee_email) VALUES (%s, %s, %s, %s, %s, %s, %s, %s)`,
		s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6), s.ph(7), s.ph(8),
	)
	for _, t := range next.Tickets {
		if _, err := tx.ExecContext(ctx, insTkt, t.ID, s.stateKey, t.EventID, t.OccurrenceKey, t.TierID, t.SeatID, t.Status, t.AttendeeEmail); err != nil {
			return err
		}
	}

	return tx.Commit()
}
