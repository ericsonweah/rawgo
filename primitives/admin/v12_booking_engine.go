// Package admin — V12 Booking, Appointments, Calendars & Events OS Core Engine.
//
// Unifies Amelia Pro++ (services, multi-location, staff, conjunctive room + shared equipment pools,
// extras, session passes, working-hour splits & burnout caps), Calendly++ / Cal.com++ (1-on-1,
// collective, smart round-robin, group slots, smart routing forms, meeting polls), and The Events
// Calendar Pro++ & Event Tickets Plus++ (recurring events without DB row bloat, multi-track agendas,
// RSVPs, Early Bird/GA/VIP/Table tiers, shared fire-code pools, SVG reserved seating, automated
// waitlists, cryptographic QR tickets & anti-passback check-in) with zero external dependencies.
package admin

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// BookingEcosystemBridge optionally connects Panel's native V12 Booking & Events OS to external or MVC
// payment, double-entry ledger, PDF 1.7 ticket/invoice, WebRTC virtual room, and mail/notify/push subsystems.
// When nil, Panel executes 100% standalone using built-in defaults.
type BookingEcosystemBridge interface {
	VerifyPaymentReady(ctx context.Context, paymentRef string, requiredMinor int64, currency string) (ready bool, reason string, err error)
	RecordFinancialPosting(ctx context.Context, kind string, refID string, amountMinor int64, currency string, meta map[string]string) error
	IssueRefund(ctx context.Context, paymentRef string, refundMinor int64, currency string, reason string) (refundRef string, err error)
	ProvisionVirtualRoom(ctx context.Context, refID, title string, startUTC, endUTC time.Time) (joinURL string, hostURL string, err error)
	RenderTicketOrInvoicePDF(ctx context.Context, kind string, id string) ([]byte, error)
	DispatchLifecycleNotification(ctx context.Context, event string, recipientEmail, recipientName, subject, textBody string, icsAttachment []byte) error
}

// SetBookingBridge attaches or replaces the optional BookingEcosystemBridge on p.
func (p *Panel) SetBookingBridge(b BookingEcosystemBridge) {
	p.mu.Lock()
	p.cfg.BookingBridge = b
	p.mu.Unlock()
}

func (p *Panel) bookingBridge() BookingEcosystemBridge {
	p.mu.RLock()
	b := p.cfg.BookingBridge
	p.mu.RUnlock()
	return b
}

type BookingServiceExtra struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	PriceMinor   int64  `json:"price_minor"`
	DurationMins int    `json:"duration_mins"`
}

type BookingService struct {
	ID                      string                `json:"id"`
	TenantID                string                `json:"tenant_id,omitempty"`
	Slug                    string                `json:"slug"`
	Title                   string                `json:"title"`
	Category                string                `json:"category,omitempty"`
	Description             string                `json:"description,omitempty"`
	DurationMins            int                   `json:"duration_mins"`
	DurationOptions         []int                 `json:"duration_options,omitempty"`
	PriceMinor              int64                 `json:"price_minor"`
	DepositMode             string                `json:"deposit_mode,omitempty"` // none | fixed | percent | full | onsite | auth_hold
	DepositValue            int64                 `json:"deposit_value,omitempty"`
	Currency                string                `json:"currency"`
	BeforeBufferMins        int                   `json:"before_buffer_mins,omitempty"`
	AfterBufferMins         int                   `json:"after_buffer_mins,omitempty"`
	TravelBufferMins        int                   `json:"travel_buffer_mins,omitempty"`
	MinNoticeMins           int                   `json:"min_notice_mins,omitempty"`
	MinRescheduleNoticeMins int                   `json:"min_reschedule_notice_mins,omitempty"`
	MaxHorizonDays          int                   `json:"max_horizon_days,omitempty"`
	MinGroupSize            int                   `json:"min_group_size,omitempty"`
	MaxGroupSize            int                   `json:"max_group_size,omitempty"`
	MaxExtraGuests          int                   `json:"max_extra_guests,omitempty"`
	Extras                  []BookingServiceExtra `json:"extras,omitempty"`
	RequiredRoomType        string                `json:"required_room_type,omitempty"`
	RequiredEquipment       map[string]int        `json:"required_equipment,omitempty"`
	ProviderIDs             []string              `json:"provider_ids,omitempty"`
	LocationIDs             []string              `json:"location_ids,omitempty"`
	IntakeFieldGroupSlug    string                `json:"intake_field_group_slug,omitempty"`
	VirtualMeeting          bool                  `json:"virtual_meeting,omitempty"`
	Active                  bool                  `json:"active"`
	UpdatedAt               time.Time             `json:"updated_at"`
}

type BookingShiftWindow struct {
	StartClock string `json:"start_clock"` // "09:00"
	EndClock   string `json:"end_clock"`   // "17:00"
	LocationID string `json:"location_id,omitempty"`
}

type BookingDateOverride struct {
	Date   string               `json:"date"` // "YYYY-MM-DD"
	Closed bool                 `json:"closed,omitempty"`
	Shifts []BookingShiftWindow `json:"shifts,omitempty"`
}

type BookingProvider struct {
	ID                string                          `json:"id"`
	TenantID          string                          `json:"tenant_id,omitempty"`
	Slug              string                          `json:"slug"`
	Name              string                          `json:"name"`
	Email             string                          `json:"email"`
	Role              string                          `json:"role,omitempty"`
	Bio               string                          `json:"bio,omitempty"`
	TimeZone          string                          `json:"timezone"`
	WeeklyShifts      map[string][]BookingShiftWindow `json:"weekly_shifts,omitempty"` // monday..sunday
	DateOverrides     []BookingDateOverride           `json:"date_overrides,omitempty"`
	Holidays          []string                        `json:"holidays,omitempty"`
	ExternalBusy      []BookingTimeInterval           `json:"external_busy,omitempty"`
	MaxBookingsPerDay int                             `json:"max_bookings_per_day,omitempty"`
	MaxMinutesPerDay  int                             `json:"max_minutes_per_day,omitempty"`
	MaxMinutesPerWeek int                             `json:"max_minutes_per_week,omitempty"`
	MinBreakMins      int                             `json:"min_break_mins,omitempty"`
	Weight            int                             `json:"weight,omitempty"`
	Priority          int                             `json:"priority,omitempty"`
	LastAssignedAt    time.Time                       `json:"last_assigned_at,omitempty"`
	FeedSecretNonce   string                          `json:"feed_secret_nonce,omitempty"`
	PortalToken       string                          `json:"portal_token,omitempty"`
	Active            bool                            `json:"active"`
	UpdatedAt         time.Time                       `json:"updated_at"`
}

type BookingResource struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id,omitempty"`
	Slug         string    `json:"slug"`
	Name         string    `json:"name"`
	Kind         string    `json:"kind"`          // room | equipment
	ResourceType string    `json:"resource_type"` // e.g. "exam_room", "ultrasound"
	LocationID   string    `json:"location_id,omitempty"`
	Quantity     int       `json:"quantity"`
	Active       bool      `json:"active"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type BookingLocation struct {
	ID           string         `json:"id"`
	TenantID     string         `json:"tenant_id,omitempty"`
	Slug         string         `json:"slug"`
	Name         string         `json:"name"`
	Address      string         `json:"address,omitempty"`
	TimeZone     string         `json:"timezone"`
	TravelMinsTo map[string]int `json:"travel_mins_to,omitempty"`
	Active       bool           `json:"active"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

type BookingSchedulingLink struct {
	ID                 string    `json:"id"`
	TenantID           string    `json:"tenant_id,omitempty"`
	Handle             string    `json:"handle"`
	ServiceSlug        string    `json:"service_slug,omitempty"`
	Title              string    `json:"title"`
	Description        string    `json:"description,omitempty"`
	Mode               string    `json:"mode"`                 // 1_on_1 | collective | round_robin | group
	RoundRobinStrategy string    `json:"round_robin_strategy"` // weighted | least_recent | equalized_hours | strict_priority
	ProviderIDs        []string  `json:"provider_ids,omitempty"`
	PresentationMode   string    `json:"presentation_mode,omitempty"` // inline | modal | fab
	Active             bool      `json:"active"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type BookingRoutingRule struct {
	Field     string `json:"field"`
	Operator  string `json:"operator"` // eq | neq | contains
	Value     string `json:"value"`
	TargetURL string `json:"target_url"`
}

type BookingRoutingForm struct {
	ID                string               `json:"id"`
	TenantID          string               `json:"tenant_id,omitempty"`
	Slug              string               `json:"slug"`
	Title             string               `json:"title"`
	Description       string               `json:"description,omitempty"`
	Fields            []FieldSpec          `json:"fields"`
	Rules             []BookingRoutingRule `json:"rules"`
	FallbackTargetURL string               `json:"fallback_target_url"`
	Active            bool                 `json:"active"`
	UpdatedAt         time.Time            `json:"updated_at"`
}

type BookingPackagePlan struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id,omitempty"`
	Slug          string    `json:"slug"`
	Title         string    `json:"title"`
	ServiceID     string    `json:"service_id"`
	TotalSessions int       `json:"total_sessions"`
	PriceMinor    int64     `json:"price_minor"`
	Currency      string    `json:"currency"`
	ValidityDays  int       `json:"validity_days"`
	Active        bool      `json:"active"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type BookingSeatSection struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	W     int    `json:"w"`
	H     int    `json:"h"`
}

type BookingVenueSeat struct {
	ID         string `json:"id"`
	SectionID  string `json:"section_id,omitempty"`
	Row        string `json:"row,omitempty"`
	Label      string `json:"label"`
	TierID     string `json:"tier_id,omitempty"`
	Kind       string `json:"kind,omitempty"` // seat | table
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Accessible bool   `json:"accessible,omitempty"`
}

type BookingVenue struct {
	ID                 string               `json:"id"`
	TenantID           string               `json:"tenant_id,omitempty"`
	Slug               string               `json:"slug"`
	Name               string               `json:"name"`
	Address            string               `json:"address,omitempty"`
	Latitude           float64              `json:"latitude,omitempty"`
	Longitude          float64              `json:"longitude,omitempty"`
	TimeZone           string               `json:"timezone"`
	Capacity           int                  `json:"capacity"`
	AccessibilityNotes string               `json:"accessibility_notes,omitempty"`
	SeatingSections    []BookingSeatSection `json:"seating_sections,omitempty"`
	Seats              []BookingVenueSeat   `json:"seats,omitempty"`
	UpdatedAt          time.Time            `json:"updated_at"`
}

type BookingSpeaker struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Title string `json:"title,omitempty"`
	Bio   string `json:"bio,omitempty"`
}

type BookingAgendaSession struct {
	ID         string   `json:"id"`
	Track      string   `json:"track"`
	Title      string   `json:"title"`
	Room       string   `json:"room,omitempty"`
	StartClock string   `json:"start_clock"`
	EndClock   string   `json:"end_clock"`
	Capacity   int      `json:"capacity,omitempty"`
	SpeakerIDs []string `json:"speaker_ids,omitempty"`
}

type BookingTicketTier struct {
	ID                   string     `json:"id"`
	Name                 string     `json:"name"`
	Kind                 string     `json:"kind"` // early_bird | ga | vip | table_bundle
	BundleSize           int        `json:"bundle_size,omitempty"`
	PriceMinor           int64      `json:"price_minor"`
	Currency             string     `json:"currency"`
	Capacity             int        `json:"capacity"`
	SoldCount            int        `json:"sold_count"`
	SharedPoolID         string     `json:"shared_pool_id,omitempty"`
	ReservedSeating      bool       `json:"reserved_seating,omitempty"`
	SalesStartUTC        *time.Time `json:"sales_start_utc,omitempty"`
	SalesEndUTC          *time.Time `json:"sales_end_utc,omitempty"`
	AutoActivateAfterID  string     `json:"auto_activate_after_id,omitempty"`
	IntakeFieldGroupSlug string     `json:"intake_field_group_slug,omitempty"`
}

type BookingEventSeries struct {
	ID                   string                 `json:"id"`
	TenantID             string                 `json:"tenant_id,omitempty"`
	Slug                 string                 `json:"slug"`
	Title                string                 `json:"title"`
	Summary              string                 `json:"summary,omitempty"`
	Description          string                 `json:"description,omitempty"`
	Category             string                 `json:"category,omitempty"`
	Format               string                 `json:"format"` // in_person | virtual | hybrid
	VenueID              string                 `json:"venue_id,omitempty"`
	OrganizerName        string                 `json:"organizer_name,omitempty"`
	OrganizerEmail       string                 `json:"organizer_email,omitempty"`
	Recurrence           BookingRecurrenceSpec  `json:"recurrence"`
	Speakers             []BookingSpeaker       `json:"speakers,omitempty"`
	Sponsors             []string               `json:"sponsors,omitempty"`
	Agenda               []BookingAgendaSession `json:"agenda,omitempty"`
	TicketTiers          []BookingTicketTier    `json:"ticket_tiers,omitempty"`
	SharedCapacityPools  map[string]int         `json:"shared_capacity_pools,omitempty"`
	FireCodeCapacity     int                    `json:"fire_code_capacity,omitempty"`
	AllowRSVP            bool                   `json:"allow_rsvp,omitempty"`
	AllowWaitlist        bool                   `json:"allow_waitlist,omitempty"`
	IntakeFieldGroupSlug string                 `json:"intake_field_group_slug,omitempty"`
	VirtualRoomURL       string                 `json:"virtual_room_url,omitempty"`
	Status               string                 `json:"status"` // published | draft | cancelled
	UpdatedAt            time.Time              `json:"updated_at"`
}

type BookingPromoCode struct {
	ID             string     `json:"id"`
	TenantID       string     `json:"tenant_id,omitempty"`
	Code           string     `json:"code"`
	EventID        string     `json:"event_id,omitempty"`
	DiscountMode   string     `json:"discount_mode"` // percent | fixed
	DiscountValue  int64      `json:"discount_value"`
	MaxUses        int        `json:"max_uses,omitempty"`
	UsedCount      int        `json:"used_count"`
	ValidUntil     *time.Time `json:"valid_until,omitempty"`
	AllowedTierIDs []string   `json:"allowed_tier_ids,omitempty"`
	Active         bool       `json:"active"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// Operational Live Records (Protected by V10 PreserveLiveOperationalData)

type BookingCheckoutHold struct {
	ID               string         `json:"id"`
	TenantID         string         `json:"tenant_id,omitempty"`
	IdempotencyKey   string         `json:"idempotency_key"`
	Kind             string         `json:"kind"` // appointment | event_tickets | waitlist_offer
	ServiceID        string         `json:"service_id,omitempty"`
	ProviderIDs      []string       `json:"provider_ids,omitempty"`
	RoomID           string         `json:"room_id,omitempty"`
	Equipment        map[string]int `json:"equipment,omitempty"`
	EventID          string         `json:"event_id,omitempty"`
	OccurrenceKey    string         `json:"occurrence_key,omitempty"`
	TierQuantities   map[string]int `json:"tier_quantities,omitempty"`
	SeatIDs          []string       `json:"seat_ids,omitempty"`
	CustomerEmail    string         `json:"customer_email,omitempty"`
	StartUTC         time.Time      `json:"start_utc"`
	EndUTC           time.Time      `json:"end_utc"`
	BufferedStartUTC time.Time      `json:"buffered_start_utc"`
	BufferedEndUTC   time.Time      `json:"buffered_end_utc"`
	ExpiresAt        time.Time      `json:"expires_at"`
	Consumed         bool           `json:"consumed,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
}

type BookingAppointment struct {
	ID               string         `json:"id"`
	TenantID         string         `json:"tenant_id,omitempty"`
	Reference        string         `json:"reference"`
	ServiceID        string         `json:"service_id"`
	ServiceTitle     string         `json:"service_title"`
	SchedulingMode   string         `json:"scheduling_mode"`
	ProviderIDs      []string       `json:"provider_ids"`
	RoomID           string         `json:"room_id,omitempty"`
	Equipment        map[string]int `json:"equipment,omitempty"`
	LocationID       string         `json:"location_id,omitempty"`
	CustomerName     string         `json:"customer_name"`
	CustomerEmail    string         `json:"customer_email"`
	CustomerPhone    string         `json:"customer_phone,omitempty"`
	CustomerTimeZone string         `json:"customer_timezone"`
	ExtraGuests      int            `json:"extra_guests,omitempty"`
	SelectedExtraIDs []string       `json:"selected_extra_ids,omitempty"`
	IntakeFields     Record         `json:"intake_fields,omitempty"`
	ProviderNotes    string         `json:"provider_notes,omitempty"`
	StartUTC         time.Time      `json:"start_utc"`
	EndUTC           time.Time      `json:"end_utc"`
	BufferedStartUTC time.Time      `json:"buffered_start_utc"`
	BufferedEndUTC   time.Time      `json:"buffered_end_utc"`
	TotalMinor       int64          `json:"total_minor"`
	PaidMinor        int64          `json:"paid_minor"`
	RefundedMinor    int64          `json:"refunded_minor,omitempty"`
	Currency         string         `json:"currency"`
	PaymentMode      string         `json:"payment_mode,omitempty"`
	PaymentRef       string         `json:"payment_ref,omitempty"`
	PassID           string         `json:"pass_id,omitempty"`
	VirtualJoinURL   string         `json:"virtual_join_url,omitempty"`
	VirtualHostURL   string         `json:"virtual_host_url,omitempty"`
	PortalToken      string         `json:"portal_token,omitempty"`
	Status           string         `json:"status"` // confirmed | pending_payment | rescheduled | cancelled | no_show
	Version          int            `json:"version"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
}

type BookingCustomerPass struct {
	ID                string    `json:"id"`
	TenantID          string    `json:"tenant_id,omitempty"`
	PlanID            string    `json:"plan_id"`
	ServiceID         string    `json:"service_id"`
	CustomerEmail     string    `json:"customer_email"`
	CustomerName      string    `json:"customer_name"`
	TotalSessions     int       `json:"total_sessions"`
	RemainingSessions int       `json:"remaining_sessions"`
	Redemptions       []string  `json:"redemptions,omitempty"`
	ExpiresAt         time.Time `json:"expires_at"`
	CreatedAt         time.Time `json:"created_at"`
}

type BookingPollCandidate struct {
	ID       string    `json:"id"`
	StartUTC time.Time `json:"start_utc"`
	EndUTC   time.Time `json:"end_utc"`
}

type BookingPollVote struct {
	VoterName   string            `json:"voter_name"`
	VoterEmail  string            `json:"voter_email"`
	TimeZone    string            `json:"timezone"`
	Preferences map[string]string `json:"preferences"` // candidate_id -> preferred | available | unavailable
	VotedAt     time.Time         `json:"voted_at"`
}

type BookingMeetingPoll struct {
	ID               string                 `json:"id"`
	TenantID         string                 `json:"tenant_id,omitempty"`
	Slug             string                 `json:"slug"`
	Title            string                 `json:"title"`
	OrganizerName    string                 `json:"organizer_name"`
	OrganizerEmail   string                 `json:"organizer_email"`
	DurationMins     int                    `json:"duration_mins"`
	TimeZone         string                 `json:"timezone"`
	CandidateSlots   []BookingPollCandidate `json:"candidate_slots"`
	Votes            []BookingPollVote      `json:"votes,omitempty"`
	FinalizedSlotUTC *time.Time             `json:"finalized_slot_utc,omitempty"`
	FinalizedEventID string                 `json:"finalized_event_id,omitempty"`
	Status           string                 `json:"status"` // open | finalized
	CreatedAt        time.Time              `json:"created_at"`
}

type BookingTicketOrder struct {
	ID                string         `json:"id"`
	TenantID          string         `json:"tenant_id,omitempty"`
	Reference         string         `json:"reference"`
	EventID           string         `json:"event_id"`
	EventTitle        string         `json:"event_title"`
	OccurrenceKey     string         `json:"occurrence_key"`
	BuyerName         string         `json:"buyer_name"`
	BuyerEmail        string         `json:"buyer_email"`
	BuyerTimeZone     string         `json:"buyer_timezone"`
	TierQuantities    map[string]int `json:"tier_quantities"`
	SeatIDs           []string       `json:"seat_ids,omitempty"`
	PromoCode         string         `json:"promo_code,omitempty"`
	IntakeFields      Record         `json:"intake_fields,omitempty"`
	SubtotalMinor     int64          `json:"subtotal_minor"`
	DiscountMinor     int64          `json:"discount_minor,omitempty"`
	TotalMinor        int64          `json:"total_minor"`
	PaidMinor         int64          `json:"paid_minor"`
	RefundedMinor     int64          `json:"refunded_minor,omitempty"`
	Currency          string         `json:"currency"`
	PaymentRef        string         `json:"payment_ref,omitempty"`
	TicketIDs         []string       `json:"ticket_ids"`
	PersonalAgendaIDs []string       `json:"personal_agenda_ids,omitempty"`
	PortalToken       string         `json:"portal_token,omitempty"`
	Status            string         `json:"status"` // confirmed | cancelled | refunded
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

type BookingIssuedTicket struct {
	ID               string     `json:"id"`
	TenantID         string     `json:"tenant_id,omitempty"`
	OrderID          string     `json:"order_id"`
	EventID          string     `json:"event_id"`
	OccurrenceKey    string     `json:"occurrence_key"`
	TierID           string     `json:"tier_id"`
	TierName         string     `json:"tier_name"`
	SeatID           string     `json:"seat_id,omitempty"`
	AttendeeName     string     `json:"attendee_name"`
	AttendeeEmail    string     `json:"attendee_email"`
	VerificationCode string     `json:"verification_code"`
	QRToken          string     `json:"qr_token"`
	CheckedIn        bool       `json:"checked_in,omitempty"`
	CheckedInAt      *time.Time `json:"checked_in_at,omitempty"`
	CheckedInBy      string     `json:"checked_in_by,omitempty"`
	Status           string     `json:"status"` // valid | checked_in | transferred | voided
	UpdatedAt        time.Time  `json:"updated_at"`
}

type BookingRSVPEntry struct {
	ID                string    `json:"id"`
	TenantID          string    `json:"tenant_id,omitempty"`
	EventID           string    `json:"event_id"`
	OccurrenceKey     string    `json:"occurrence_key"`
	AttendeeName      string    `json:"attendee_name"`
	AttendeeEmail     string    `json:"attendee_email"`
	Response          string    `json:"response"` // going | maybe | declined
	GuestCount        int       `json:"guest_count,omitempty"`
	PersonalAgendaIDs []string  `json:"personal_agenda_ids,omitempty"`
	PortalToken       string    `json:"portal_token,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type BookingWaitlistEntry struct {
	ID             string     `json:"id"`
	TenantID       string     `json:"tenant_id,omitempty"`
	Kind           string     `json:"kind"` // appointment | event
	ServiceID      string     `json:"service_id,omitempty"`
	EventID        string     `json:"event_id,omitempty"`
	OccurrenceKey  string     `json:"occurrence_key,omitempty"`
	TierID         string     `json:"tier_id,omitempty"`
	Quantity       int        `json:"quantity"`
	CustomerName   string     `json:"customer_name"`
	CustomerEmail  string     `json:"customer_email"`
	Status         string     `json:"status"` // waiting | offered | claimed | expired
	ClaimHoldID    string     `json:"claim_hold_id,omitempty"`
	ClaimToken     string     `json:"claim_token,omitempty"`
	PortalToken    string     `json:"portal_token,omitempty"`
	OfferExpiresAt *time.Time `json:"offer_expires_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (s *CMSState) ensureV12MapsLocked() {
	if s.BookingServices == nil {
		s.BookingServices = make(map[string]BookingService)
	}
	if s.BookingProviders == nil {
		s.BookingProviders = make(map[string]BookingProvider)
	}
	if s.BookingResources == nil {
		s.BookingResources = make(map[string]BookingResource)
	}
	if s.BookingLocations == nil {
		s.BookingLocations = make(map[string]BookingLocation)
	}
	if s.BookingLinks == nil {
		s.BookingLinks = make(map[string]BookingSchedulingLink)
	}
	if s.BookingRoutingForms == nil {
		s.BookingRoutingForms = make(map[string]BookingRoutingForm)
	}
	if s.BookingPackages == nil {
		s.BookingPackages = make(map[string]BookingPackagePlan)
	}
	if s.BookingVenues == nil {
		s.BookingVenues = make(map[string]BookingVenue)
	}
	if s.BookingEvents == nil {
		s.BookingEvents = make(map[string]BookingEventSeries)
	}
	if s.BookingPromos == nil {
		s.BookingPromos = make(map[string]BookingPromoCode)
	}
	if s.BookingHolds == nil {
		s.BookingHolds = make(map[string]BookingCheckoutHold)
	}
	if s.BookingAppointments == nil {
		s.BookingAppointments = make(map[string]BookingAppointment)
	}
	if s.BookingPasses == nil {
		s.BookingPasses = make(map[string]BookingCustomerPass)
	}
	if s.BookingPolls == nil {
		s.BookingPolls = make(map[string]BookingMeetingPoll)
	}
	if s.BookingOrders == nil {
		s.BookingOrders = make(map[string]BookingTicketOrder)
	}
	if s.BookingTickets == nil {
		s.BookingTickets = make(map[string]BookingIssuedTicket)
	}
	if s.BookingRSVPs == nil {
		s.BookingRSVPs = make(map[string]BookingRSVPEntry)
	}
	if s.BookingWaitlist == nil {
		s.BookingWaitlist = make(map[string]BookingWaitlistEntry)
	}
}

func v12IntervalsOverlap(aStart, aEnd, bStart, bEnd time.Time) bool {
	return aStart.Before(bEnd) && bStart.Before(aEnd)
}

func v12TenantMatch(recordTenant, queryTenant string) bool {
	return queryTenant == "" || recordTenant == "" || recordTenant == queryTenant
}

func (p *Panel) v12PromoteNextEventWaitlistLocked(eventID, occKey string, nowUTC time.Time) *BookingWaitlistEntry {
	ev, ok := p.cms.BookingEvents[eventID]
	if !ok || ev.Status == "cancelled" {
		return nil
	}
	var candidates []BookingWaitlistEntry
	for _, wl := range p.cms.BookingWaitlist {
		if wl.EventID == ev.ID && wl.OccurrenceKey == occKey && wl.Status == "waiting" {
			candidates = append(candidates, wl)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
		}
		return candidates[i].ID < candidates[j].ID
	})
	if len(candidates) == 0 {
		return nil
	}
	next := candidates[0]
	exp := nowUTC.Add(30 * time.Minute)
	hold := BookingCheckoutHold{
		ID:             newRandomID("hld"),
		TenantID:       ev.TenantID,
		Kind:           "waitlist_offer",
		EventID:        ev.ID,
		OccurrenceKey:  occKey,
		TierQuantities: map[string]int{next.TierID: max(next.Quantity, 1)},
		CustomerEmail:  next.CustomerEmail,
		ExpiresAt:      exp,
		CreatedAt:      nowUTC,
	}
	p.cms.BookingHolds[hold.ID] = hold
	claimTok, _ := p.SignBookingToken(BookingSignedTokenClaims{
		Kind: "waitlist", SubjectID: next.ID, EventID: ev.ID, TenantID: ev.TenantID, ExpiresAt: exp.Unix(),
	})
	if next.PortalToken == "" {
		next.PortalToken, _ = p.SignBookingToken(BookingSignedTokenClaims{
			Kind: "portal", SubjectID: next.ID, EventID: ev.ID, TenantID: ev.TenantID, ExpiresAt: nowUTC.Add(180 * 24 * time.Hour).Unix(),
		})
	}
	next.Status = "offered"
	next.ClaimHoldID = hold.ID
	next.ClaimToken = claimTok
	next.OfferExpiresAt = &exp
	p.cms.BookingWaitlist[next.ID] = next
	return &next
}

func (p *Panel) v12PurgeExpiredHoldsAndAdvanceWaitlistLocked(now time.Time) (int, []BookingWaitlistEntry, bool) {
	p.cms.ensureV12MapsLocked()
	changed := false
	removedHolds := 0
	for id, h := range p.cms.BookingHolds {
		if h.Consumed || !now.Before(h.ExpiresAt) {
			delete(p.cms.BookingHolds, id)
			removedHolds++
			changed = true
		}
	}
	type evOcc struct {
		eventID string
		occKey  string
	}
	var toAdvance []evOcc
	for id, w := range p.cms.BookingWaitlist {
		holdGone := w.ClaimHoldID != ""
		if holdGone {
			if h, exists := p.cms.BookingHolds[w.ClaimHoldID]; exists && !h.Consumed && now.Before(h.ExpiresAt) {
				holdGone = false
			}
		}
		offerExpired := w.OfferExpiresAt != nil && !now.Before(*w.OfferExpiresAt)
		if w.Status == "offered" && (offerExpired || holdGone) {
			if w.ClaimHoldID != "" {
				if _, exists := p.cms.BookingHolds[w.ClaimHoldID]; exists {
					delete(p.cms.BookingHolds, w.ClaimHoldID)
					removedHolds++
				}
			}
			w.Status = "expired"
			p.cms.BookingWaitlist[id] = w
			changed = true
			if w.EventID != "" {
				toAdvance = append(toAdvance, evOcc{eventID: w.EventID, occKey: w.OccurrenceKey})
			}
		}
	}
	sort.Slice(toAdvance, func(i, j int) bool {
		if toAdvance[i].eventID != toAdvance[j].eventID {
			return toAdvance[i].eventID < toAdvance[j].eventID
		}
		return toAdvance[i].occKey < toAdvance[j].occKey
	})
	var promoted []BookingWaitlistEntry
	for _, item := range toAdvance {
		if next := p.v12PromoteNextEventWaitlistLocked(item.eventID, item.occKey, now); next != nil {
			promoted = append(promoted, *next)
			changed = true
		}
	}
	return removedHolds, promoted, changed
}

func (p *Panel) v12PurgeExpiredHoldsLocked(now time.Time) bool {
	_, _, changed := p.v12PurgeExpiredHoldsAndAdvanceWaitlistLocked(now)
	return changed
}

// ExpireBookingWaitlistOffers sweeps expired Priority Claim Hold Tokens, marks stale offers expired,
// advances capacity to the next FIFO waitlist attendee, and dispatches lifecycle notifications.
func (p *Panel) ExpireBookingWaitlistOffers(ctx context.Context, now time.Time) ([]BookingWaitlistEntry, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	p.bookingMu.Lock()
	p.cms.mu.Lock()
	_, promoted, changed := p.v12PurgeExpiredHoldsAndAdvanceWaitlistLocked(now)
	var evTitles map[string]string
	if len(promoted) > 0 {
		evTitles = make(map[string]string, len(promoted))
		for _, wl := range promoted {
			evTitles[wl.EventID] = p.cms.BookingEvents[wl.EventID].Title
		}
	}
	var perr error
	if changed {
		perr = p.cms.persistLocked()
	}
	p.cms.mu.Unlock()
	p.bookingMu.Unlock()
	if perr != nil {
		return nil, perr
	}
	if br := p.bookingBridge(); br != nil {
		for _, wl := range promoted {
			title := firstNonEmpty(evTitles[wl.EventID], wl.EventID)
			_ = br.DispatchLifecycleNotification(ctx, "waitlist.offered", wl.CustomerEmail, wl.CustomerName, "Spot Available: "+title, "Claim your reserved ticket within 30 minutes.", nil)
		}
	}
	return promoted, nil
}

// ExpireBookingHolds sweeps expired checkout holds and advances expired waitlist priority offers.
func (p *Panel) ExpireBookingHolds(ctx context.Context, now time.Time) (int, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	p.bookingMu.Lock()
	p.cms.mu.Lock()
	removed, promoted, changed := p.v12PurgeExpiredHoldsAndAdvanceWaitlistLocked(now)
	var evTitles map[string]string
	if len(promoted) > 0 {
		evTitles = make(map[string]string, len(promoted))
		for _, wl := range promoted {
			evTitles[wl.EventID] = p.cms.BookingEvents[wl.EventID].Title
		}
	}
	var perr error
	if changed {
		perr = p.cms.persistLocked()
	}
	p.cms.mu.Unlock()
	p.bookingMu.Unlock()
	if perr != nil {
		return 0, perr
	}
	if br := p.bookingBridge(); br != nil {
		for _, wl := range promoted {
			title := firstNonEmpty(evTitles[wl.EventID], wl.EventID)
			_ = br.DispatchLifecycleNotification(ctx, "waitlist.offered", wl.CustomerEmail, wl.CustomerName, "Spot Available: "+title, "Claim your reserved ticket within 30 minutes.", nil)
		}
	}
	return removed + len(promoted), nil
}

// ---------------------------------------------------------------------------
// Configuration CRUD Methods (Services, Providers, Resources, Events, Venues, etc.)
// ---------------------------------------------------------------------------

func (p *Panel) SaveBookingService(ctx context.Context, pr *Principal, svc BookingService) (BookingService, error) {
	if err := p.checkCapability(ctx, pr, "booking.service.save", "booking", "edit_posts"); err != nil {
		return BookingService{}, err
	}
	tid := effectiveTenantID(pr, true)
	svc.Title = strings.TrimSpace(svc.Title)
	if svc.Title == "" {
		ve := &ValidationError{}
		ve.Add("title", "Service title is required")
		return BookingService{}, ve
	}
	if svc.ID == "" {
		svc.ID = newRandomID("svc")
	}
	if svc.Slug == "" {
		svc.Slug = Slugify(svc.Title)
	} else {
		svc.Slug = Slugify(svc.Slug)
	}
	if svc.DurationMins <= 0 {
		svc.DurationMins = 30
	}
	if svc.Currency == "" {
		svc.Currency = "USD"
	}
	if svc.MaxGroupSize <= 0 {
		svc.MaxGroupSize = 1
	}
	if svc.TenantID == "" {
		svc.TenantID = tid
	}
	svc.UpdatedAt = time.Now().UTC()

	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingServices[svc.ID] = svc
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return BookingService{}, err
	}
	_, _ = p.v10InvalidateTags(ctx, []string{"service:" + svc.ID, "calendar:public"})
	_ = p.recordAudit(ctx, pr, "booking.service.saved", "booking_services", svc.ID, "Saved service "+svc.Title, nil)
	return svc, nil
}

func (p *Panel) ListBookingServices(tid string) []BookingService {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make([]BookingService, 0, len(p.cms.BookingServices))
	for _, s := range p.cms.BookingServices {
		if v12TenantMatch(s.TenantID, tid) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out
}

func (p *Panel) SaveBookingProvider(ctx context.Context, pr *Principal, prov BookingProvider) (BookingProvider, error) {
	if err := p.checkCapability(ctx, pr, "booking.provider.save", "booking", "edit_posts"); err != nil {
		return BookingProvider{}, err
	}
	if _, err := LoadBookingLocation(prov.TimeZone); err != nil {
		ve := &ValidationError{}
		ve.Add("timezone", err.Error())
		return BookingProvider{}, ve
	}
	prov.Name = strings.TrimSpace(prov.Name)
	if prov.Name == "" {
		ve := &ValidationError{}
		ve.Add("name", "Provider name is required")
		return BookingProvider{}, ve
	}
	if prov.ID == "" {
		prov.ID = newRandomID("prv")
	}
	if prov.Slug == "" {
		prov.Slug = Slugify(prov.Name)
	}
	if prov.Weight <= 0 {
		prov.Weight = 1
	}
	if prov.FeedSecretNonce == "" {
		prov.FeedSecretNonce = newRandomID("n")
	}
	if prov.TenantID == "" {
		prov.TenantID = effectiveTenantID(pr, true)
	}
	if prov.PortalToken == "" {
		prov.PortalToken, _ = p.SignBookingToken(BookingSignedTokenClaims{
			Kind: "provider", SubjectID: prov.ID, TenantID: prov.TenantID, Nonce: prov.FeedSecretNonce,
		})
	}
	prov.UpdatedAt = time.Now().UTC()

	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingProviders[prov.ID] = prov
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return BookingProvider{}, err
	}
	_, _ = p.v10InvalidateTags(ctx, []string{"calendar:public"})
	_ = p.recordAudit(ctx, pr, "booking.provider.saved", "booking_providers", prov.ID, "Saved provider "+prov.Name, nil)
	return prov, nil
}

func (p *Panel) ListBookingProviders(tid string) []BookingProvider {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make([]BookingProvider, 0, len(p.cms.BookingProviders))
	for _, pv := range p.cms.BookingProviders {
		if v12TenantMatch(pv.TenantID, tid) {
			out = append(out, pv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (p *Panel) SaveBookingResource(ctx context.Context, pr *Principal, res BookingResource) (BookingResource, error) {
	if err := p.checkCapability(ctx, pr, "booking.resource.save", "booking", "edit_posts"); err != nil {
		return BookingResource{}, err
	}
	if res.ID == "" {
		res.ID = newRandomID("res")
	}
	if res.Slug == "" {
		res.Slug = Slugify(res.Name)
	}
	if res.Kind == "" {
		res.Kind = "room"
	}
	if res.Quantity <= 0 {
		res.Quantity = 1
	}
	if res.TenantID == "" {
		res.TenantID = effectiveTenantID(pr, true)
	}
	res.UpdatedAt = time.Now().UTC()

	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingResources[res.ID] = res
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return BookingResource{}, err
	}
	_, _ = p.v10InvalidateTags(ctx, []string{"calendar:public"})
	return res, nil
}

func (p *Panel) SaveBookingLocation(ctx context.Context, pr *Principal, loc BookingLocation) (BookingLocation, error) {
	if err := p.checkCapability(ctx, pr, "booking.location.save", "booking", "edit_posts"); err != nil {
		return BookingLocation{}, err
	}
	if loc.TimeZone == "" {
		loc.TimeZone = "UTC"
	}
	if _, err := LoadBookingLocation(loc.TimeZone); err != nil {
		return BookingLocation{}, err
	}
	if loc.ID == "" {
		loc.ID = newRandomID("loc")
	}
	if loc.Slug == "" {
		loc.Slug = Slugify(loc.Name)
	}
	if loc.TenantID == "" {
		loc.TenantID = effectiveTenantID(pr, true)
	}
	loc.UpdatedAt = time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingLocations[loc.ID] = loc
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	return loc, err
}

func (p *Panel) SaveBookingSchedulingLink(ctx context.Context, pr *Principal, lnk BookingSchedulingLink) (BookingSchedulingLink, error) {
	if err := p.checkCapability(ctx, pr, "booking.link.save", "booking", "edit_posts"); err != nil {
		return BookingSchedulingLink{}, err
	}
	if lnk.ID == "" {
		lnk.ID = newRandomID("lnk")
	}
	lnk.Handle = Slugify(strings.TrimPrefix(strings.TrimSpace(lnk.Handle), "@"))
	if lnk.Handle == "" {
		lnk.Handle = Slugify(lnk.Title)
	}
	if lnk.Mode == "" {
		lnk.Mode = "1_on_1"
	}
	if lnk.PresentationMode == "" {
		lnk.PresentationMode = "inline"
	}
	if lnk.TenantID == "" {
		lnk.TenantID = effectiveTenantID(pr, true)
	}
	lnk.UpdatedAt = time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingLinks[lnk.ID] = lnk
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	_, _ = p.v10InvalidateTags(ctx, []string{"calendar:public"})
	return lnk, err
}

func (p *Panel) SaveBookingRoutingForm(ctx context.Context, pr *Principal, rf BookingRoutingForm) (BookingRoutingForm, error) {
	if err := p.checkCapability(ctx, pr, "booking.routing.save", "booking", "edit_posts"); err != nil {
		return BookingRoutingForm{}, err
	}
	if rf.ID == "" {
		rf.ID = newRandomID("rtf")
	}
	if rf.Slug == "" {
		rf.Slug = Slugify(rf.Title)
	}
	if rf.TenantID == "" {
		rf.TenantID = effectiveTenantID(pr, true)
	}
	rf.UpdatedAt = time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingRoutingForms[rf.ID] = rf
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	return rf, err
}

func (p *Panel) EvaluateBookingRoutingForm(tid, slug string, answers map[string]string) (string, error) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var found *BookingRoutingForm
	for _, rf := range p.cms.BookingRoutingForms {
		if v12TenantMatch(rf.TenantID, tid) && rf.Slug == Slugify(slug) && rf.Active {
			cp := rf
			found = &cp
			break
		}
	}
	if found == nil {
		return "", ErrNotFound
	}
	for _, r := range found.Rules {
		got := strings.TrimSpace(answers[r.Field])
		want := strings.TrimSpace(r.Value)
		match := false
		switch strings.ToLower(r.Operator) {
		case "neq":
			match = !strings.EqualFold(got, want)
		case "contains":
			match = strings.Contains(strings.ToLower(got), strings.ToLower(want))
		default:
			match = strings.EqualFold(got, want)
		}
		if match && v12IsSafeInternalRedirectPath(r.TargetURL) {
			return strings.TrimSpace(r.TargetURL), nil
		}
	}
	if v12IsSafeInternalRedirectPath(found.FallbackTargetURL) {
		return strings.TrimSpace(found.FallbackTargetURL), nil
	}
	return "/events", nil
}

func v12IsSafeInternalRedirectPath(u string) bool {
	s := strings.TrimSpace(u)
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") {
		return false
	}
	return !strings.ContainsAny(s, "\r\n\x00")
}

func (p *Panel) SaveBookingPackagePlan(ctx context.Context, pr *Principal, pkg BookingPackagePlan) (BookingPackagePlan, error) {
	if err := p.checkCapability(ctx, pr, "booking.package.save", "booking", "edit_posts"); err != nil {
		return BookingPackagePlan{}, err
	}
	if pkg.ID == "" {
		pkg.ID = newRandomID("pkg")
	}
	if pkg.Slug == "" {
		pkg.Slug = Slugify(pkg.Title)
	}
	if pkg.TotalSessions <= 0 {
		pkg.TotalSessions = 5
	}
	if pkg.ValidityDays <= 0 {
		pkg.ValidityDays = 180
	}
	if pkg.Currency == "" {
		pkg.Currency = "USD"
	}
	if pkg.TenantID == "" {
		pkg.TenantID = effectiveTenantID(pr, true)
	}
	pkg.UpdatedAt = time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingPackages[pkg.ID] = pkg
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	return pkg, err
}

func (p *Panel) IssueCustomerPackagePass(ctx context.Context, tid, planID, customerName, customerEmail string) (BookingCustomerPass, error) {
	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()
	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	plan, ok := p.cms.BookingPackages[planID]
	if !ok || !v12TenantMatch(plan.TenantID, tid) {
		p.cms.mu.Unlock()
		return BookingCustomerPass{}, ErrNotFound
	}
	now := time.Now().UTC()
	pass := BookingCustomerPass{
		ID:                newRandomID("pas"),
		TenantID:          plan.TenantID,
		PlanID:            plan.ID,
		ServiceID:         plan.ServiceID,
		CustomerEmail:     strings.TrimSpace(customerEmail),
		CustomerName:      strings.TrimSpace(customerName),
		TotalSessions:     plan.TotalSessions,
		RemainingSessions: plan.TotalSessions,
		ExpiresAt:         now.AddDate(0, 0, max(plan.ValidityDays, 1)),
		CreatedAt:         now,
	}
	p.cms.BookingPasses[pass.ID] = pass
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return BookingCustomerPass{}, err
	}
	if br := p.bookingBridge(); br != nil && plan.PriceMinor > 0 {
		_ = br.RecordFinancialPosting(ctx, "package_sale", pass.ID, plan.PriceMinor, plan.Currency, map[string]string{"plan_id": plan.ID})
	}
	return pass, nil
}

func (p *Panel) SaveBookingVenue(ctx context.Context, pr *Principal, ven BookingVenue) (BookingVenue, error) {
	if err := p.checkCapability(ctx, pr, "booking.venue.save", "booking", "edit_posts"); err != nil {
		return BookingVenue{}, err
	}
	if ven.TimeZone == "" {
		ven.TimeZone = "UTC"
	}
	if _, err := LoadBookingLocation(ven.TimeZone); err != nil {
		return BookingVenue{}, err
	}
	if ven.ID == "" {
		ven.ID = newRandomID("ven")
	}
	if ven.Slug == "" {
		ven.Slug = Slugify(ven.Name)
	}
	if ven.TenantID == "" {
		ven.TenantID = effectiveTenantID(pr, true)
	}
	ven.UpdatedAt = time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingVenues[ven.ID] = ven
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	_, _ = p.v10InvalidateTags(ctx, []string{"calendar:public"})
	return ven, err
}

func (p *Panel) SaveBookingEventSeries(ctx context.Context, pr *Principal, ev BookingEventSeries) (BookingEventSeries, error) {
	if err := p.checkCapability(ctx, pr, "booking.event.save", "booking", "edit_posts"); err != nil {
		return BookingEventSeries{}, err
	}
	ev.Title = strings.TrimSpace(ev.Title)
	if ev.Title == "" {
		ve := &ValidationError{}
		ve.Add("title", "Event title is required")
		return BookingEventSeries{}, ve
	}
	if ev.Recurrence.TimeZone == "" {
		ev.Recurrence.TimeZone = "UTC"
	}
	if _, err := LoadBookingLocation(ev.Recurrence.TimeZone); err != nil {
		ve := &ValidationError{}
		ve.Add("timezone", err.Error())
		return BookingEventSeries{}, ve
	}
	if strings.TrimSpace(ev.Recurrence.RRULE) != "" {
		if _, err := ParseBookingRRULE(ev.Recurrence.RRULE); err != nil {
			ve := &ValidationError{}
			ve.Add("rrule", err.Error())
			return BookingEventSeries{}, ve
		}
	}
	if ev.Recurrence.StartDate == "" {
		ev.Recurrence.StartDate = time.Now().UTC().Format("2006-01-02")
	}
	if ev.Recurrence.Duration <= 0 {
		ev.Recurrence.Duration = 2 * time.Hour
	}
	if ev.ID == "" {
		ev.ID = newRandomID("evt")
	}
	if ev.Slug == "" {
		ev.Slug = Slugify(ev.Title)
	} else {
		ev.Slug = Slugify(ev.Slug)
	}
	if ev.Format == "" {
		ev.Format = "in_person"
	}
	if ev.Status == "" {
		ev.Status = "published"
	}
	if ev.TenantID == "" {
		ev.TenantID = effectiveTenantID(pr, true)
	}
	for i := range ev.TicketTiers {
		if ev.TicketTiers[i].ID == "" {
			ev.TicketTiers[i].ID = fmt.Sprintf("tier_%d", i+1)
		}
		if ev.TicketTiers[i].Currency == "" {
			ev.TicketTiers[i].Currency = "USD"
		}
	}
	ev.UpdatedAt = time.Now().UTC()

	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingEvents[ev.ID] = ev
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return BookingEventSeries{}, err
	}
	_, _ = p.v10InvalidateTags(ctx, []string{"event:" + ev.ID, "calendar:public"})
	_ = p.recordAudit(ctx, pr, "booking.event.saved", "booking_events", ev.ID, "Saved event series "+ev.Title, nil)
	return ev, nil
}

func (p *Panel) ListBookingEvents(tid string) []BookingEventSeries {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make([]BookingEventSeries, 0, len(p.cms.BookingEvents))
	for _, ev := range p.cms.BookingEvents {
		if v12TenantMatch(ev.TenantID, tid) {
			out = append(out, ev)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out
}

func (p *Panel) SaveBookingPromoCode(ctx context.Context, pr *Principal, pc BookingPromoCode) (BookingPromoCode, error) {
	if err := p.checkCapability(ctx, pr, "booking.promo.save", "booking", "edit_posts"); err != nil {
		return BookingPromoCode{}, err
	}
	pc.Code = strings.ToUpper(strings.TrimSpace(pc.Code))
	if pc.Code == "" {
		return BookingPromoCode{}, errors.New("admin/booking: promo code required")
	}
	if pc.ID == "" {
		pc.ID = newRandomID("prm")
	}
	if pc.DiscountMode == "" {
		pc.DiscountMode = "percent"
	}
	if pc.TenantID == "" {
		pc.TenantID = effectiveTenantID(pr, true)
	}
	pc.UpdatedAt = time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingPromos[pc.ID] = pc
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	return pc, err
}

// CreateBookingMeetingPoll creates a Calendly++ / Cal.com++ Group Meeting Poll ("Find a Time").
func (p *Panel) CreateBookingMeetingPoll(ctx context.Context, pr *Principal, poll BookingMeetingPoll) (BookingMeetingPoll, error) {
	if err := p.checkCapability(ctx, pr, "booking.poll.create", "booking", "edit_posts"); err != nil {
		return BookingMeetingPoll{}, err
	}
	if poll.TimeZone == "" {
		poll.TimeZone = "UTC"
	}
	if _, err := LoadBookingLocation(poll.TimeZone); err != nil {
		return BookingMeetingPoll{}, err
	}
	if poll.ID == "" {
		poll.ID = newRandomID("pol")
	}
	if poll.Slug == "" {
		poll.Slug = Slugify(poll.Title)
	}
	if poll.DurationMins <= 0 {
		poll.DurationMins = 30
	}
	for i := range poll.CandidateSlots {
		if poll.CandidateSlots[i].ID == "" {
			poll.CandidateSlots[i].ID = fmt.Sprintf("cand_%d", i+1)
		}
		if poll.CandidateSlots[i].EndUTC.IsZero() {
			poll.CandidateSlots[i].EndUTC = poll.CandidateSlots[i].StartUTC.Add(time.Duration(poll.DurationMins) * time.Minute)
		}
	}
	poll.Status = "open"
	poll.CreatedAt = time.Now().UTC()
	if poll.TenantID == "" {
		poll.TenantID = effectiveTenantID(pr, true)
	}
	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	p.cms.BookingPolls[poll.ID] = poll
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	_ = ctx
	return poll, err
}

func (p *Panel) SubmitBookingPollVote(tid, slug string, vote BookingPollVote) (BookingMeetingPoll, error) {
	if vote.TimeZone != "" {
		if _, err := LoadBookingLocation(vote.TimeZone); err != nil {
			return BookingMeetingPoll{}, err
		}
	}
	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	p.cms.ensureV12MapsLocked()
	for id, pl := range p.cms.BookingPolls {
		if v12TenantMatch(pl.TenantID, tid) && pl.Slug == Slugify(slug) {
			if pl.Status != "open" {
				return BookingMeetingPoll{}, ErrConflict
			}
			vote.VotedAt = time.Now().UTC()
			replaced := false
			for i := range pl.Votes {
				if strings.EqualFold(pl.Votes[i].VoterEmail, vote.VoterEmail) && vote.VoterEmail != "" {
					pl.Votes[i] = vote
					replaced = true
					break
				}
			}
			if !replaced {
				pl.Votes = append(pl.Votes, vote)
			}
			p.cms.BookingPolls[id] = pl
			return pl, p.cms.persistLocked()
		}
	}
	return BookingMeetingPoll{}, ErrNotFound
}

func (p *Panel) FinalizeBookingMeetingPoll(ctx context.Context, pr *Principal, pollID, candidateID string) (BookingMeetingPoll, BookingEventSeries, error) {
	if err := p.checkCapability(ctx, pr, "booking.poll.finalize", "booking", "edit_posts"); err != nil {
		return BookingMeetingPoll{}, BookingEventSeries{}, err
	}
	p.bookingMu.Lock()
	p.cms.mu.Lock()
	p.cms.ensureV12MapsLocked()
	pl, ok := p.cms.BookingPolls[pollID]
	if !ok {
		p.cms.mu.Unlock()
		p.bookingMu.Unlock()
		return BookingMeetingPoll{}, BookingEventSeries{}, ErrNotFound
	}
	var chosen *BookingPollCandidate
	for i := range pl.CandidateSlots {
		if pl.CandidateSlots[i].ID == candidateID || candidateID == "" {
			chosen = &pl.CandidateSlots[i]
			break
		}
	}
	if chosen == nil {
		p.cms.mu.Unlock()
		p.bookingMu.Unlock()
		return BookingMeetingPoll{}, BookingEventSeries{}, ErrNotFound
	}
	startUTC := chosen.StartUTC.UTC()
	pl.FinalizedSlotUTC = &startUTC
	pl.Status = "finalized"
	loc, _ := LoadBookingLocation(pl.TimeZone)
	if loc == nil {
		loc = time.UTC
	}
	localStart := startUTC.In(loc)
	ev := BookingEventSeries{
		ID:             newRandomID("evt"),
		TenantID:       pl.TenantID,
		Slug:           Slugify(pl.Title + "-" + pl.ID[:min(6, len(pl.ID))]),
		Title:          pl.Title,
		Format:         "virtual",
		OrganizerName:  pl.OrganizerName,
		OrganizerEmail: pl.OrganizerEmail,
		Recurrence: BookingRecurrenceSpec{
			StartDate:  localStart.Format("2006-01-02"),
			StartClock: localStart.Format("15:04"),
			Duration:   chosen.EndUTC.Sub(chosen.StartUTC),
			TimeZone:   pl.TimeZone,
		},
		AllowRSVP: true,
		Status:    "published",
		UpdatedAt: time.Now().UTC(),
	}
	pl.FinalizedEventID = ev.ID
	p.cms.BookingPolls[pl.ID] = pl
	p.cms.BookingEvents[ev.ID] = ev
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	p.bookingMu.Unlock()
	if err != nil {
		return BookingMeetingPoll{}, BookingEventSeries{}, err
	}
	if br := p.bookingBridge(); br != nil {
		ics := SerializeBookingICS(BookingICSCalendar{
			Method: "REQUEST", CalName: ev.Title,
			Events: []BookingICSEvent{{UID: ev.ID + "@rawgo.local", StartUTC: chosen.StartUTC, EndUTC: chosen.EndUTC, Summary: ev.Title, OrganizerEmail: ev.OrganizerEmail}},
		})
		for _, v := range pl.Votes {
			if v.VoterEmail != "" {
				_ = br.DispatchLifecycleNotification(ctx, "poll.finalized", v.VoterEmail, v.VoterName, "Confirmed: "+ev.Title, "Group poll finalized.", ics)
			}
		}
	}
	return pl, ev, nil
}

// ---------------------------------------------------------------------------
// Multi-Provider, Multi-Resource Availability & Atomic Checkout Holds
// ---------------------------------------------------------------------------

type BookingAvailableSlot struct {
	StartUTC       time.Time `json:"start_utc"`
	EndUTC         time.Time `json:"end_utc"`
	VisitorLocal   string    `json:"visitor_local"`
	VisitorDate    string    `json:"visitor_date"`
	HostLocal      string    `json:"host_local"`
	ProviderIDs    []string  `json:"provider_ids"`
	RoomID         string    `json:"room_id,omitempty"`
	RemainingSpots int       `json:"remaining_spots"`
}

type BookingAvailabilityQuery struct {
	TenantID             string
	ServiceID            string
	Mode                 string   // 1_on_1 | collective | round_robin | group
	RoundRobinMode       string   // weighted | least_recent | equalized_hours | strict_priority
	ProviderIDs          []string // optional override
	LocationID           string
	SelectedExtras       []string
	VisitorTimeZone      string
	WindowStartUTC       time.Time
	WindowEndUTC         time.Time
	NowUTC               time.Time
	ExcludeAppointmentID string
}

var v12DayKeyByWeekday = [7]string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

func (p *Panel) SearchBookingAvailableSlots(q BookingAvailabilityQuery) ([]BookingAvailableSlot, error) {
	visLoc, err := LoadBookingLocation(q.VisitorTimeZone)
	if err != nil {
		return nil, err
	}
	now := q.NowUTC
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if q.WindowStartUTC.IsZero() {
		q.WindowStartUTC = now
	}
	if q.WindowEndUTC.IsZero() {
		q.WindowEndUTC = q.WindowStartUTC.Add(7 * 24 * time.Hour)
	}

	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	svc, ok := p.cms.BookingServices[q.ServiceID]
	if !ok || !svc.Active || !v12TenantMatch(svc.TenantID, q.TenantID) {
		return nil, ErrNotFound
	}

	durMins := max(svc.DurationMins, 15)
	for _, extID := range q.SelectedExtras {
		for _, ex := range svc.Extras {
			if ex.ID == extID {
				durMins += ex.DurationMins
			}
		}
	}
	slotDur := time.Duration(durMins) * time.Minute
	beforeBuf := time.Duration(max(svc.BeforeBufferMins, 0)) * time.Minute
	afterBuf := time.Duration(max(svc.AfterBufferMins, 0)) * time.Minute
	minStart := now.Add(time.Duration(max(svc.MinNoticeMins, 0)) * time.Minute)
	maxEnd := q.WindowEndUTC
	if svc.MaxHorizonDays > 0 {
		h := now.Add(time.Duration(svc.MaxHorizonDays) * 24 * time.Hour)
		if h.Before(maxEnd) {
			maxEnd = h
		}
	}

	candProviderIDs := q.ProviderIDs
	if len(candProviderIDs) == 0 {
		candProviderIDs = svc.ProviderIDs
	}
	var providers []BookingProvider
	for _, pid := range candProviderIDs {
		if pv, exists := p.cms.BookingProviders[pid]; exists && pv.Active && v12TenantMatch(pv.TenantID, q.TenantID) {
			providers = append(providers, pv)
		}
	}
	if len(providers) == 0 {
		for _, pv := range p.cms.BookingProviders {
			if pv.Active && v12TenantMatch(pv.TenantID, q.TenantID) {
				providers = append(providers, pv)
			}
		}
	}
	if len(providers) == 0 {
		return nil, nil
	}

	mode := q.Mode
	if mode == "" {
		mode = "1_on_1"
	}

	// Precollect active appointments & unexpired holds
	var activeAppts []BookingAppointment
	for _, a := range p.cms.BookingAppointments {
		if a.Status != "cancelled" && a.ID != q.ExcludeAppointmentID && v12TenantMatch(a.TenantID, q.TenantID) {
			activeAppts = append(activeAppts, a)
		}
	}
	var activeHolds []BookingCheckoutHold
	for _, h := range p.cms.BookingHolds {
		if !h.Consumed && now.Before(h.ExpiresAt) && h.Kind == "appointment" && v12TenantMatch(h.TenantID, q.TenantID) {
			activeHolds = append(activeHolds, h)
		}
	}

	providerFreeFor := func(pv BookingProvider, startUTC, endUTC, bufStart, bufEnd time.Time) (bool, int) {
		pvLoc, lErr := LoadBookingLocation(pv.TimeZone)
		if lErr != nil {
			return false, 0
		}
		ls := startUTC.In(pvLoc)
		le := endUTC.In(pvLoc)
		dateKey := ls.Format("2006-01-02")
		if slices.Contains(pv.Holidays, dateKey) || ls.Format("2006-01-02") != le.Add(-time.Second).Format("2006-01-02") {
			return false, 0
		}
		var shifts []BookingShiftWindow
		overridden := false
		for _, ov := range pv.DateOverrides {
			if ov.Date == dateKey {
				overridden = true
				if ov.Closed {
					return false, 0
				}
				shifts = ov.Shifts
				break
			}
		}
		if !overridden {
			if len(pv.WeeklyShifts) == 0 {
				shifts = []BookingShiftWindow{{StartClock: "09:00", EndClock: "17:00"}}
			} else {
				shifts = pv.WeeklyShifts[v12DayKeyByWeekday[ls.Weekday()]]
			}
		}
		inShift := false
		nextDateKey := ls.AddDate(0, 0, 1).Format("2006-01-02")
		for _, sh := range shifts {
			if q.LocationID != "" && sh.LocationID != "" && sh.LocationID != q.LocationID {
				continue
			}
			stClk := strings.TrimSpace(sh.StartClock)
			enClk := strings.TrimSpace(sh.EndClock)
			shS, e1 := ResolveBookingWallTime(dateKey, stClk, pv.TimeZone, BookingDSTCompatible)
			var shE BookingResolvedWallTime
			var e2 error
			if enClk == "24:00" || (enClk == "23:59" && stClk < "23:59") {
				shE, e2 = ResolveBookingWallTime(nextDateKey, "00:00", pv.TimeZone, BookingDSTCompatible)
			} else {
				shE, e2 = ResolveBookingWallTime(dateKey, enClk, pv.TimeZone, BookingDSTCompatible)
			}
			if e1 == nil && e2 == nil && !startUTC.Before(shS.UTC) && !endUTC.After(shE.UTC) {
				inShift = true
				break
			}
		}
		if !inShift {
			return false, 0
		}
		for _, eb := range pv.ExternalBusy {
			if v12IntervalsOverlap(bufStart, bufEnd, eb.StartUTC, eb.EndUTC) {
				return false, 0
			}
		}

		dayBookings, dayMins, weekMins := 0, 0, 0
		groupBooked := 0
		yr, wk := ls.ISOWeek()
		for _, a := range activeAppts {
			if !slices.Contains(a.ProviderIDs, pv.ID) {
				continue
			}
			als := a.StartUTC.In(pvLoc)
			aDur := int(a.EndUTC.Sub(a.StartUTC).Minutes())
			if als.Format("2006-01-02") == dateKey {
				dayBookings++
				dayMins += aDur
			}
			ay, aw := als.ISOWeek()
			if ay == yr && aw == wk {
				weekMins += aDur
			}
			extraTravel := time.Duration(0)
			if q.LocationID != "" && a.LocationID != "" && a.LocationID != q.LocationID {
				extraTravel = time.Duration(max(svc.TravelBufferMins, 15)) * time.Minute
			}
			breakPad := time.Duration(max(pv.MinBreakMins, 0)) * time.Minute
			if mode == "group" && a.ServiceID == svc.ID && a.StartUTC.Equal(startUTC) && a.EndUTC.Equal(endUTC) {
				groupBooked += 1 + a.ExtraGuests
				continue
			}
			if v12IntervalsOverlap(bufStart.Add(-extraTravel-breakPad), bufEnd.Add(extraTravel+breakPad), a.BufferedStartUTC, a.BufferedEndUTC) {
				return false, 0
			}
		}
		for _, h := range activeHolds {
			if slices.Contains(h.ProviderIDs, pv.ID) && v12IntervalsOverlap(bufStart, bufEnd, h.BufferedStartUTC, h.BufferedEndUTC) {
				if mode == "group" && h.ServiceID == svc.ID && h.StartUTC.Equal(startUTC) {
					groupBooked++
					continue
				}
				return false, 0
			}
		}
		if pv.MaxBookingsPerDay > 0 && dayBookings >= pv.MaxBookingsPerDay && groupBooked == 0 {
			return false, 0
		}
		if pv.MaxMinutesPerDay > 0 && dayMins+durMins > pv.MaxMinutesPerDay && groupBooked == 0 {
			return false, 0
		}
		if pv.MaxMinutesPerWeek > 0 && weekMins+durMins > pv.MaxMinutesPerWeek && groupBooked == 0 {
			return false, 0
		}
		rem := max(svc.MaxGroupSize, 1) - groupBooked
		if rem <= 0 {
			return false, 0
		}
		return true, rem
	}

	resolveConjunctiveResources := func(bufStart, bufEnd time.Time) (string, bool) {
		var chosenRoom string
		if svc.RequiredRoomType != "" {
			for _, r := range p.cms.BookingResources {
				if !r.Active || r.Kind != "room" || r.ResourceType != svc.RequiredRoomType || !v12TenantMatch(r.TenantID, q.TenantID) {
					continue
				}
				if q.LocationID != "" && r.LocationID != "" && r.LocationID != q.LocationID {
					continue
				}
				busy := false
				for _, a := range activeAppts {
					if a.RoomID == r.ID && v12IntervalsOverlap(bufStart, bufEnd, a.BufferedStartUTC, a.BufferedEndUTC) {
						busy = true
						break
					}
				}
				if !busy {
					for _, h := range activeHolds {
						if h.RoomID == r.ID && v12IntervalsOverlap(bufStart, bufEnd, h.BufferedStartUTC, h.BufferedEndUTC) {
							busy = true
							break
						}
					}
				}
				if !busy {
					chosenRoom = r.ID
					break
				}
			}
			if chosenRoom == "" {
				return "", false
			}
		}
		for eqType, needQty := range svc.RequiredEquipment {
			if needQty <= 0 {
				continue
			}
			totalPool := 0
			for _, r := range p.cms.BookingResources {
				if r.Active && r.Kind == "equipment" && r.ResourceType == eqType && v12TenantMatch(r.TenantID, q.TenantID) {
					totalPool += r.Quantity
				}
			}
			inUse := 0
			for _, a := range activeAppts {
				if v12IntervalsOverlap(bufStart, bufEnd, a.BufferedStartUTC, a.BufferedEndUTC) {
					inUse += a.Equipment[eqType]
				}
			}
			for _, h := range activeHolds {
				if v12IntervalsOverlap(bufStart, bufEnd, h.BufferedStartUTC, h.BufferedEndUTC) {
					inUse += h.Equipment[eqType]
				}
			}
			if totalPool-inUse < needQty {
				return "", false
			}
		}
		return chosenRoom, true
	}

	stepDur := 30 * time.Minute
	if durMins < 30 {
		stepDur = 15 * time.Minute
	}
	cur := q.WindowStartUTC.UTC().Truncate(15 * time.Minute)
	if cur.Before(minStart) {
		cur = minStart.UTC().Truncate(15 * time.Minute)
		if cur.Before(minStart) {
			cur = cur.Add(15 * time.Minute)
		}
	}

	var slots []BookingAvailableSlot
	for ; cur.Add(slotDur).Before(maxEnd) || cur.Add(slotDur).Equal(maxEnd); cur = cur.Add(stepDur) {
		sUTC := cur
		eUTC := cur.Add(slotDur)
		bStart := sUTC.Add(-beforeBuf)
		bEnd := eUTC.Add(afterBuf)

		roomID, resOK := resolveConjunctiveResources(bStart, bEnd)
		if !resOK {
			continue
		}

		var selectedProviders []BookingProvider
		remSpots := 1

		switch mode {
		case "collective":
			allFree := true
			for _, pv := range providers {
				okFree, _ := providerFreeFor(pv, sUTC, eUTC, bStart, bEnd)
				if !okFree {
					allFree = false
					break
				}
				selectedProviders = append(selectedProviders, pv)
			}
			if !allFree {
				continue
			}
		default: // 1_on_1, round_robin, group
			var freeList []BookingProvider
			bestRem := 0
			for _, pv := range providers {
				if okFree, rem := providerFreeFor(pv, sUTC, eUTC, bStart, bEnd); okFree {
					freeList = append(freeList, pv)
					if rem > bestRem {
						bestRem = rem
					}
				}
			}
			if len(freeList) == 0 {
				continue
			}
			remSpots = bestRem
			sort.SliceStable(freeList, func(i, j int) bool {
				switch q.RoundRobinMode {
				case "strict_priority":
					if freeList[i].Priority != freeList[j].Priority {
						return freeList[i].Priority < freeList[j].Priority
					}
				case "weighted":
					if freeList[i].Weight != freeList[j].Weight {
						return freeList[i].Weight > freeList[j].Weight
					}
				}
				return freeList[i].LastAssignedAt.Before(freeList[j].LastAssignedAt)
			})
			selectedProviders = []BookingProvider{freeList[0]}
		}

		hostLoc, _ := LoadBookingLocation(selectedProviders[0].TimeZone)
		if hostLoc == nil {
			hostLoc = time.UTC
		}
		pIDs := make([]string, len(selectedProviders))
		for i, pv := range selectedProviders {
			pIDs[i] = pv.ID
		}
		visT := sUTC.In(visLoc)
		hostT := sUTC.In(hostLoc)
		slots = append(slots, BookingAvailableSlot{
			StartUTC:       sUTC,
			EndUTC:         eUTC,
			VisitorLocal:   visT.Format("Mon Jan 2, 15:04 MST"),
			VisitorDate:    visT.Format("2006-01-02"),
			HostLocal:      hostT.Format("Mon Jan 2, 15:04 MST"),
			ProviderIDs:    pIDs,
			RoomID:         roomID,
			RemainingSpots: remSpots,
		})
		if len(slots) >= 240 {
			break
		}
	}
	return slots, nil
}

// CreateBookingSlotHold atomically locks an appointment slot + conjunctive resources with bounded TTL & idempotency.
func (p *Panel) CreateBookingSlotHold(ctx context.Context, tid, idempotencyKey, serviceID, mode, locationID, customerEmail string, startUTC time.Time, selectedExtras []string, ttl time.Duration) (BookingCheckoutHold, error) {
	if ttl <= 0 || ttl > time.Hour {
		ttl = 10 * time.Minute
	}
	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()

	now := time.Now().UTC()
	p.cms.mu.Lock()
	p.v12PurgeExpiredHoldsLocked(now)
	if idempotencyKey != "" {
		for _, existing := range p.cms.BookingHolds {
			if existing.IdempotencyKey == idempotencyKey && v12TenantMatch(existing.TenantID, tid) && !existing.Consumed {
				p.cms.mu.Unlock()
				return existing, nil
			}
		}
	}
	p.cms.mu.Unlock()

	slots, err := p.SearchBookingAvailableSlots(BookingAvailabilityQuery{
		TenantID:        tid,
		ServiceID:       serviceID,
		Mode:            mode,
		LocationID:      locationID,
		SelectedExtras:  selectedExtras,
		VisitorTimeZone: "UTC",
		WindowStartUTC:  startUTC.UTC(),
		WindowEndUTC:    startUTC.UTC().Add(4 * time.Hour),
		NowUTC:          now,
	})
	if err != nil {
		return BookingCheckoutHold{}, err
	}
	var matched *BookingAvailableSlot
	for i := range slots {
		if slots[i].StartUTC.Equal(startUTC.UTC()) {
			matched = &slots[i]
			break
		}
	}
	if matched == nil {
		return BookingCheckoutHold{}, ErrBookingSlotConflict
	}

	p.cms.mu.Lock()
	svc := p.cms.BookingServices[serviceID]
	hold := BookingCheckoutHold{
		ID:               newRandomID("hld"),
		TenantID:         svc.TenantID,
		IdempotencyKey:   strings.TrimSpace(idempotencyKey),
		Kind:             "appointment",
		ServiceID:        svc.ID,
		ProviderIDs:      slices.Clone(matched.ProviderIDs),
		RoomID:           matched.RoomID,
		Equipment:        maps2(svc.RequiredEquipment),
		CustomerEmail:    strings.TrimSpace(customerEmail),
		StartUTC:         matched.StartUTC,
		EndUTC:           matched.EndUTC,
		BufferedStartUTC: matched.StartUTC.Add(-time.Duration(svc.BeforeBufferMins) * time.Minute),
		BufferedEndUTC:   matched.EndUTC.Add(time.Duration(svc.AfterBufferMins) * time.Minute),
		ExpiresAt:        now.Add(ttl),
		CreatedAt:        now,
	}
	p.cms.BookingHolds[hold.ID] = hold
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return BookingCheckoutHold{}, err
	}
	p.v12BroadcastSSE(svc.TenantID, "booking.hold", map[string]any{"service_id": svc.ID, "start_utc": hold.StartUTC.Format(time.RFC3339)})
	_ = ctx
	return hold, nil
}

type ConfirmAppointmentInput struct {
	TenantID         string
	HoldID           string
	ServiceID        string
	Mode             string
	LocationID       string
	StartUTC         time.Time
	SelectedExtraIDs []string
	ExtraGuests      int
	CustomerName     string
	CustomerEmail    string
	CustomerPhone    string
	CustomerTimeZone string
	IntakeFields     map[string]any
	PaymentRef       string
	PassID           string
}

func v12PaymentRefAlreadyUsedLocked(cms *CMSState, paymentRef string) bool {
	ref := strings.TrimSpace(paymentRef)
	if ref == "" || cms == nil {
		return false
	}
	for _, a := range cms.BookingAppointments {
		if a.PaymentRef == ref {
			return true
		}
	}
	for _, o := range cms.BookingOrders {
		if o.PaymentRef == ref {
			return true
		}
	}
	return false
}

func v12ValidateReservedSeatSelectionLocked(cms *CMSState, ev BookingEventSeries, seatIDs []string, seatMap map[string]string, reqReservedSeats int) error {
	if reqReservedSeats > 0 && len(seatIDs) != reqReservedSeats {
		return errors.New("admin/booking: exact reserved seat selection required")
	}
	if len(seatIDs) == 0 {
		return nil
	}
	var allowedVenueSeats map[string]bool
	if ev.VenueID != "" {
		if ven, ok := cms.BookingVenues[ev.VenueID]; ok && len(ven.Seats) > 0 {
			allowedVenueSeats = make(map[string]bool, len(ven.Seats))
			for _, st := range ven.Seats {
				allowedVenueSeats[st.ID] = true
			}
		}
	}
	seen := make(map[string]bool, len(seatIDs))
	for _, rawSid := range seatIDs {
		sid := strings.TrimSpace(rawSid)
		if sid == "" || seen[sid] || seatMap[sid] != "" {
			return ErrBookingSlotConflict
		}
		if allowedVenueSeats != nil && !allowedVenueSeats[sid] {
			return ErrBookingSlotConflict
		}
		seen[sid] = true
	}
	return nil
}

// ConfirmBookingAppointment validates intake fields + payment/pass gate and atomically confirms an appointment.
func (p *Panel) ConfirmBookingAppointment(ctx context.Context, in ConfirmAppointmentInput) (BookingAppointment, error) {
	if _, err := LoadBookingLocation(in.CustomerTimeZone); err != nil {
		return BookingAppointment{}, err
	}
	if strings.TrimSpace(in.CustomerName) == "" || strings.TrimSpace(in.CustomerEmail) == "" {
		ve := &ValidationError{}
		ve.Add("customer_email", "Customer name and email are required")
		return BookingAppointment{}, ve
	}

	targetSvcID := in.ServiceID
	var preHold *BookingCheckoutHold
	if in.HoldID != "" {
		p.cms.mu.RLock()
		h, ok := p.cms.BookingHolds[in.HoldID]
		p.cms.mu.RUnlock()
		if !ok || h.Consumed || time.Now().UTC().After(h.ExpiresAt) {
			return BookingAppointment{}, ErrBookingSlotConflict
		}
		preHold = &h
		targetSvcID = h.ServiceID
	}

	p.cms.mu.RLock()
	svc, ok := p.cms.BookingServices[targetSvcID]
	p.cms.mu.RUnlock()
	if !ok {
		return BookingAppointment{}, ErrNotFound
	}

	// Validate V7/V11 Custom Intake FieldGroup BEFORE creating any implicit slot hold
	var normalizedIntake Record
	if svc.IntakeFieldGroupSlug != "" {
		if fg, okFG := p.GetFieldGroup(svc.TenantID, svc.IntakeFieldGroupSlug); okFG {
			norm, verr := p.ValidateAndNormalizeFieldGroups(ctx, nil, svc.TenantID, []FieldGroupSpec{fg}, in.IntakeFields, nil)
			if verr != nil {
				return BookingAppointment{}, verr
			}
			normalizedIntake = norm
		}
	} else if len(in.IntakeFields) > 0 {
		normalizedIntake = cloneRecord(in.IntakeFields)
	}

	totalMinor := svc.PriceMinor
	for _, extID := range in.SelectedExtraIDs {
		for _, ex := range svc.Extras {
			if ex.ID == extID {
				totalMinor += ex.PriceMinor
			}
		}
	}
	requiredNow := totalMinor
	switch svc.DepositMode {
	case "none", "onsite", "auth_hold":
		requiredNow = 0
	case "fixed":
		requiredNow = min(svc.DepositValue, totalMinor)
	case "percent":
		requiredNow = (totalMinor * max(svc.DepositValue, 0)) / 100
	}

	// Session Pass redemption check vs Payment gate BEFORE creating implicit hold
	if in.PassID != "" {
		checkPassNow := time.Now().UTC()
		p.cms.mu.RLock()
		pass, okPass := p.cms.BookingPasses[in.PassID]
		p.cms.mu.RUnlock()
		if !okPass || pass.RemainingSessions <= 0 || checkPassNow.After(pass.ExpiresAt) || (pass.ServiceID != "" && pass.ServiceID != svc.ID) {
			return BookingAppointment{}, errors.New("admin/booking: session pass invalid for service, exhausted, or expired")
		}
	}
	if br := p.bookingBridge(); in.PassID == "" && requiredNow > 0 && br != nil {
		ready, reason, err := br.VerifyPaymentReady(ctx, in.PaymentRef, requiredNow, svc.Currency)
		if err != nil {
			return BookingAppointment{}, err
		}
		if !ready {
			ve := &ValidationError{}
			ve.Add("payment_ref", "Payment not settled for fulfillment: "+reason)
			return BookingAppointment{}, ve
		}
	}

	var hold BookingCheckoutHold
	if preHold != nil {
		hold = *preHold
	} else {
		h, err := p.CreateBookingSlotHold(ctx, in.TenantID, "", in.ServiceID, in.Mode, in.LocationID, in.CustomerEmail, in.StartUTC, in.SelectedExtraIDs, 5*time.Minute)
		if err != nil {
			return BookingAppointment{}, err
		}
		hold = h
	}

	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()
	now := time.Now().UTC()

	p.cms.mu.Lock()
	curHold, stillOK := p.cms.BookingHolds[hold.ID]
	if !stillOK || curHold.Consumed || now.After(curHold.ExpiresAt) {
		p.cms.mu.Unlock()
		return BookingAppointment{}, ErrBookingSlotConflict
	}
	if in.PassID == "" && requiredNow > 0 && v12PaymentRefAlreadyUsedLocked(p.cms, in.PaymentRef) {
		if preHold == nil {
			delete(p.cms.BookingHolds, hold.ID)
			_ = p.cms.persistLocked()
		}
		p.cms.mu.Unlock()
		ve := &ValidationError{}
		ve.Add("payment_ref", "Payment reference has already been consumed by another booking or order")
		return BookingAppointment{}, ve
	}
	if in.PassID != "" {
		pass, okPass := p.cms.BookingPasses[in.PassID]
		if !okPass || pass.RemainingSessions <= 0 || now.After(pass.ExpiresAt) || (pass.ServiceID != "" && pass.ServiceID != svc.ID) {
			if preHold == nil {
				delete(p.cms.BookingHolds, hold.ID)
				_ = p.cms.persistLocked()
			}
			p.cms.mu.Unlock()
			return BookingAppointment{}, errors.New("admin/booking: session pass invalid for service, exhausted, or expired")
		}
		pass.RemainingSessions--
		requiredNow = 0
		p.cms.BookingPasses[in.PassID] = pass
	}
	curHold.Consumed = true
	p.cms.BookingHolds[hold.ID] = curHold

	apptID := newRandomID("apt")
	portalTok, _ := p.SignBookingToken(BookingSignedTokenClaims{
		Kind: "portal", SubjectID: apptID, TenantID: svc.TenantID, ExpiresAt: hold.EndUTC.Add(30 * 24 * time.Hour).Unix(),
	})
	appt := BookingAppointment{
		ID:               apptID,
		TenantID:         svc.TenantID,
		Reference:        "APT-" + strings.ToUpper(apptID[max(0, len(apptID)-6):]),
		ServiceID:        svc.ID,
		ServiceTitle:     svc.Title,
		SchedulingMode:   firstNonEmpty(in.Mode, "1_on_1"),
		ProviderIDs:      slices.Clone(hold.ProviderIDs),
		RoomID:           hold.RoomID,
		Equipment:        maps2(hold.Equipment),
		LocationID:       in.LocationID,
		CustomerName:     strings.TrimSpace(in.CustomerName),
		CustomerEmail:    strings.TrimSpace(in.CustomerEmail),
		CustomerPhone:    strings.TrimSpace(in.CustomerPhone),
		CustomerTimeZone: in.CustomerTimeZone,
		ExtraGuests:      min(max(in.ExtraGuests, 0), svc.MaxExtraGuests),
		SelectedExtraIDs: slices.Clone(in.SelectedExtraIDs),
		IntakeFields:     normalizedIntake,
		StartUTC:         hold.StartUTC,
		EndUTC:           hold.EndUTC,
		BufferedStartUTC: hold.BufferedStartUTC,
		BufferedEndUTC:   hold.BufferedEndUTC,
		TotalMinor:       totalMinor,
		PaidMinor:        requiredNow,
		Currency:         svc.Currency,
		PaymentMode:      firstNonEmpty(svc.DepositMode, "full"),
		PaymentRef:       in.PaymentRef,
		PassID:           in.PassID,
		PortalToken:      portalTok,
		Status:           "confirmed",
		Version:          1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	for _, pid := range appt.ProviderIDs {
		if pv, okPv := p.cms.BookingProviders[pid]; okPv {
			pv.LastAssignedAt = now
			p.cms.BookingProviders[pid] = pv
		}
	}
	if in.PassID != "" {
		if pass, okPass := p.cms.BookingPasses[in.PassID]; okPass {
			pass.Redemptions = append(pass.Redemptions, appt.ID)
			p.cms.BookingPasses[in.PassID] = pass
		}
	}
	p.cms.BookingAppointments[appt.ID] = appt
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return BookingAppointment{}, err
	}

	if br := p.bookingBridge(); br != nil {
		if svc.VirtualMeeting {
			if jURL, hURL, rErr := br.ProvisionVirtualRoom(ctx, appt.ID, svc.Title, appt.StartUTC, appt.EndUTC); rErr == nil && jURL != "" {
				p.cms.mu.Lock()
				appt.VirtualJoinURL = jURL
				appt.VirtualHostURL = hURL
				p.cms.BookingAppointments[appt.ID] = appt
				_ = p.cms.persistLocked()
				p.cms.mu.Unlock()
			}
		}
		if appt.PaidMinor > 0 {
			_ = br.RecordFinancialPosting(ctx, "appointment_payment", appt.ID, appt.PaidMinor, appt.Currency, map[string]string{"service_id": svc.ID})
		}
		ics := SerializeBookingICS(BookingICSCalendar{
			Method: "REQUEST", CalName: svc.Title,
			Events: []BookingICSEvent{{
				UID: appt.ID + "@rawgo.local", StartUTC: appt.StartUTC, EndUTC: appt.EndUTC,
				Summary: svc.Title + " — " + appt.CustomerName, AttendeeEmail: appt.CustomerEmail, AttendeeName: appt.CustomerName,
				AlarmMinutes: 60,
			}},
		})
		_ = br.DispatchLifecycleNotification(ctx, "appointment.confirmed", appt.CustomerEmail, appt.CustomerName, "Confirmed: "+svc.Title+" ("+appt.Reference+")", "Your appointment is confirmed.", ics)
	}
	_, _ = p.v10InvalidateTags(ctx, []string{"service:" + svc.ID, "calendar:public"})
	p.v12BroadcastSSE(svc.TenantID, "booking.updated", map[string]any{"appointment_id": appt.ID, "service_id": svc.ID, "start_utc": appt.StartUTC.Format(time.RFC3339)})
	return appt, nil
}

// ComputeCancellationRefundMinor calculates time-tiered cancellation refund minor units (>24h: 100%, 2h-24h: 50%, <2h: 0%).
func ComputeCancellationRefundMinor(paidMinor int64, startUTC, nowUTC time.Time) (int64, int) {
	if paidMinor <= 0 {
		return 0, 0
	}
	lead := startUTC.Sub(nowUTC)
	switch {
	case lead >= 24*time.Hour:
		return paidMinor, 100
	case lead >= 2*time.Hour:
		return paidMinor / 2, 50
	default:
		return 0, 0
	}
}

func (p *Panel) CancelBookingAppointment(ctx context.Context, apptID string, nowUTC time.Time) (BookingAppointment, int64, error) {
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	p.bookingMu.Lock()
	p.cms.mu.Lock()
	appt, ok := p.cms.BookingAppointments[apptID]
	if !ok {
		p.cms.mu.Unlock()
		p.bookingMu.Unlock()
		return BookingAppointment{}, 0, ErrNotFound
	}
	if appt.Status == "cancelled" {
		p.cms.mu.Unlock()
		p.bookingMu.Unlock()
		return appt, appt.RefundedMinor, nil
	}
	refundMinor, _ := ComputeCancellationRefundMinor(appt.PaidMinor, appt.StartUTC, nowUTC)
	appt.Status = "cancelled"
	appt.RefundedMinor = refundMinor
	appt.Version++
	appt.UpdatedAt = nowUTC
	p.cms.BookingAppointments[appt.ID] = appt
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()
	p.bookingMu.Unlock()

	if br := p.bookingBridge(); br != nil {
		if refundMinor > 0 && appt.PaymentRef != "" {
			_, _ = br.IssueRefund(ctx, appt.PaymentRef, refundMinor, appt.Currency, "customer_cancellation")
			_ = br.RecordFinancialPosting(ctx, "appointment_refund", appt.ID, refundMinor, appt.Currency, nil)
		}
		ics := SerializeBookingICS(BookingICSCalendar{
			Method: "CANCEL",
			Events: []BookingICSEvent{{UID: appt.ID + "@rawgo.local", Sequence: appt.Version, StartUTC: appt.StartUTC, EndUTC: appt.EndUTC, Summary: appt.ServiceTitle, Status: "CANCELLED"}},
		})
		_ = br.DispatchLifecycleNotification(ctx, "appointment.cancelled", appt.CustomerEmail, appt.CustomerName, "Cancelled: "+appt.ServiceTitle, "Your appointment has been cancelled.", ics)
	}
	_, _ = p.v10InvalidateTags(ctx, []string{"service:" + appt.ServiceID, "calendar:public"})
	p.v12BroadcastSSE(appt.TenantID, "booking.updated", map[string]any{"appointment_id": appt.ID, "status": "cancelled"})
	return appt, refundMinor, nil
}

func (p *Panel) RescheduleBookingAppointment(ctx context.Context, apptID string, newStartUTC time.Time) (BookingAppointment, error) {
	return p.RescheduleBookingAppointmentAt(ctx, apptID, newStartUTC, time.Now().UTC())
}

// RescheduleBookingAppointmentAt reschedules an active appointment at reference instant nowUTC,
// enforcing minimum reschedule & booking notice cutoffs and excluding the appointment's own old slot.
func (p *Panel) RescheduleBookingAppointmentAt(ctx context.Context, apptID string, newStartUTC, nowUTC time.Time) (BookingAppointment, error) {
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	p.cms.mu.RLock()
	existing, ok := p.cms.BookingAppointments[apptID]
	svc, okSvc := p.cms.BookingServices[existing.ServiceID]
	p.cms.mu.RUnlock()
	if !ok || !okSvc {
		return BookingAppointment{}, ErrNotFound
	}
	if existing.Status == "cancelled" {
		return BookingAppointment{}, errors.New("admin/booking: cannot reschedule a cancelled appointment")
	}
	if !existing.StartUTC.After(nowUTC) {
		return BookingAppointment{}, fmt.Errorf("%w: appointment has already started or passed", ErrBookingNoticeCutoff)
	}
	cutoffMins := svc.MinRescheduleNoticeMins
	if cutoffMins <= 0 && svc.MinNoticeMins > 0 {
		cutoffMins = svc.MinNoticeMins
	}
	if cutoffMins > 0 && existing.StartUTC.Sub(nowUTC) < time.Duration(cutoffMins)*time.Minute {
		return BookingAppointment{}, fmt.Errorf("%w: must reschedule at least %d minutes before appointment start", ErrBookingNoticeCutoff, cutoffMins)
	}
	targetUTC := newStartUTC.UTC()
	if !targetUTC.After(nowUTC) {
		return BookingAppointment{}, fmt.Errorf("%w: requested slot must be in the future", ErrBookingNoticeCutoff)
	}
	if svc.MinNoticeMins > 0 && targetUTC.Sub(nowUTC) < time.Duration(svc.MinNoticeMins)*time.Minute {
		return BookingAppointment{}, fmt.Errorf("%w: requested slot is within %d-minute minimum notice window", ErrBookingNoticeCutoff, svc.MinNoticeMins)
	}

	p.bookingMu.Lock()
	slots, err := p.SearchBookingAvailableSlots(BookingAvailabilityQuery{
		TenantID:             existing.TenantID,
		ServiceID:            existing.ServiceID,
		Mode:                 existing.SchedulingMode,
		LocationID:           existing.LocationID,
		SelectedExtras:       existing.SelectedExtraIDs,
		VisitorTimeZone:      "UTC",
		WindowStartUTC:       targetUTC,
		WindowEndUTC:         targetUTC.Add(4 * time.Hour),
		NowUTC:               nowUTC,
		ExcludeAppointmentID: existing.ID,
	})
	if err != nil {
		p.bookingMu.Unlock()
		return BookingAppointment{}, err
	}
	var matched *BookingAvailableSlot
	for i := range slots {
		if slots[i].StartUTC.Equal(targetUTC) {
			matched = &slots[i]
			break
		}
	}
	if matched == nil {
		p.bookingMu.Unlock()
		return BookingAppointment{}, ErrBookingSlotConflict
	}

	p.cms.mu.Lock()
	cur, okCur := p.cms.BookingAppointments[apptID]
	if !okCur || cur.Status == "cancelled" {
		p.cms.mu.Unlock()
		p.bookingMu.Unlock()
		return BookingAppointment{}, errors.New("admin/booking: cannot reschedule a cancelled appointment")
	}
	cur.StartUTC = matched.StartUTC
	cur.EndUTC = matched.EndUTC
	cur.BufferedStartUTC = matched.StartUTC.Add(-time.Duration(svc.BeforeBufferMins) * time.Minute)
	cur.BufferedEndUTC = matched.EndUTC.Add(time.Duration(svc.AfterBufferMins) * time.Minute)
	cur.ProviderIDs = slices.Clone(matched.ProviderIDs)
	cur.RoomID = matched.RoomID
	cur.Status = "confirmed"
	cur.Version++
	cur.UpdatedAt = nowUTC
	p.cms.BookingAppointments[apptID] = cur
	perr := p.cms.persistLocked()
	p.cms.mu.Unlock()
	p.bookingMu.Unlock()
	if perr != nil {
		return BookingAppointment{}, perr
	}

	if br := p.bookingBridge(); br != nil {
		if svc.VirtualMeeting {
			if jURL, hURL, rErr := br.ProvisionVirtualRoom(ctx, cur.ID, svc.Title, cur.StartUTC, cur.EndUTC); rErr == nil && jURL != "" {
				p.cms.mu.Lock()
				if latest, exists := p.cms.BookingAppointments[cur.ID]; exists {
					latest.VirtualJoinURL = jURL
					latest.VirtualHostURL = hURL
					p.cms.BookingAppointments[cur.ID] = latest
					cur = latest
					_ = p.cms.persistLocked()
				}
				p.cms.mu.Unlock()
			}
		}
		ics := SerializeBookingICS(BookingICSCalendar{
			Method: "REQUEST", CalName: svc.Title,
			Events: []BookingICSEvent{{
				UID: cur.ID + "@rawgo.local", Sequence: cur.Version, StartUTC: cur.StartUTC, EndUTC: cur.EndUTC,
				Summary: svc.Title + " — " + cur.CustomerName, AttendeeEmail: cur.CustomerEmail, AttendeeName: cur.CustomerName,
				AlarmMinutes: 60,
			}},
		})
		_ = br.DispatchLifecycleNotification(ctx, "appointment.rescheduled", cur.CustomerEmail, cur.CustomerName, "Rescheduled: "+svc.Title+" ("+cur.Reference+")", "Your appointment has been rescheduled.", ics)
	}
	_, _ = p.v10InvalidateTags(ctx, []string{"service:" + cur.ServiceID, "calendar:public"})
	p.v12BroadcastSSE(cur.TenantID, "booking.updated", map[string]any{"appointment_id": cur.ID, "status": "rescheduled", "start_utc": cur.StartUTC.Format(time.RFC3339)})
	return cur, nil
}

// ---------------------------------------------------------------------------
// Pillar C — Events Ticketing, Shared Fire-Code Pools, SVG Seating, Waitlists & QR Check-In
// ---------------------------------------------------------------------------

func v12EffectiveOccurrenceKey(ev BookingEventSeries, occKey string) string {
	if strings.TrimSpace(occKey) != "" {
		return strings.TrimSpace(occKey)
	}
	loc, err := LoadBookingLocation(ev.Recurrence.TimeZone)
	if err != nil {
		loc = time.UTC
	}
	res, err := ResolveBookingWallTime(ev.Recurrence.StartDate, firstNonEmpty(ev.Recurrence.StartClock, "09:00"), loc.String(), BookingDSTCompatible)
	if err == nil {
		return res.UTC.Format(time.RFC3339)
	}
	return ev.Recurrence.StartDate
}

func v12TierActiveLocked(ev BookingEventSeries, tier BookingTicketTier, tierSold map[string]int, now time.Time) bool {
	if tier.SalesStartUTC != nil && now.Before(*tier.SalesStartUTC) {
		return false
	}
	if tier.SalesEndUTC != nil && now.After(*tier.SalesEndUTC) {
		return false
	}
	if tier.AutoActivateAfterID != "" {
		for _, prev := range ev.TicketTiers {
			if prev.ID == tier.AutoActivateAfterID {
				prevExpired := prev.SalesEndUTC != nil && now.After(*prev.SalesEndUTC)
				prevSoldOut := prev.Capacity > 0 && tierSold[prev.ID] >= prev.Capacity
				if !prevExpired && !prevSoldOut {
					return false
				}
			}
		}
	}
	return true
}

func (p *Panel) v12EventOccupancyLocked(eventID, occKey string, now time.Time, excludeHoldID string) (totalUsed int, poolUsed map[string]int, tierUsed map[string]int, heldOrSoldSeats map[string]string) {
	poolUsed = make(map[string]int)
	tierUsed = make(map[string]int)
	heldOrSoldSeats = make(map[string]string)
	ev := p.cms.BookingEvents[eventID]
	tierByID := make(map[string]BookingTicketTier, len(ev.TicketTiers))
	for _, t := range ev.TicketTiers {
		tierByID[t.ID] = t
	}
	addUnits := func(tid string, qty int) {
		tier := tierByID[tid]
		units := qty * max(tier.BundleSize, 1)
		tierUsed[tid] += qty
		totalUsed += units
		if tier.SharedPoolID != "" {
			poolUsed[tier.SharedPoolID] += units
		}
	}
	for _, ord := range p.cms.BookingOrders {
		if ord.EventID == eventID && ord.OccurrenceKey == occKey && ord.Status == "confirmed" {
			for tid, q := range ord.TierQuantities {
				addUnits(tid, q)
			}
			for _, s := range ord.SeatIDs {
				heldOrSoldSeats[s] = "sold"
			}
		}
	}
	for _, rsvp := range p.cms.BookingRSVPs {
		if rsvp.EventID == eventID && rsvp.OccurrenceKey == occKey && rsvp.Response == "going" {
			totalUsed += 1 + max(rsvp.GuestCount, 0)
		}
	}
	for _, h := range p.cms.BookingHolds {
		if h.ID == excludeHoldID || h.Consumed || !now.Before(h.ExpiresAt) {
			continue
		}
		if (h.Kind == "event_tickets" || h.Kind == "waitlist_offer") && h.EventID == eventID && h.OccurrenceKey == occKey {
			for tid, q := range h.TierQuantities {
				addUnits(tid, q)
			}
			for _, s := range h.SeatIDs {
				if heldOrSoldSeats[s] == "" {
					heldOrSoldSeats[s] = "held"
				}
			}
		}
	}
	return totalUsed, poolUsed, tierUsed, heldOrSoldSeats
}

func (p *Panel) CreateBookingTicketHold(ctx context.Context, tid, idempotencyKey, eventID, occKey, customerEmail string, tierQty map[string]int, seatIDs []string, ttl time.Duration) (BookingCheckoutHold, error) {
	if ttl <= 0 || ttl > time.Hour {
		ttl = 10 * time.Minute
	}
	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()
	now := time.Now().UTC()

	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	p.v12PurgeExpiredHoldsLocked(now)

	if idempotencyKey != "" {
		for _, h := range p.cms.BookingHolds {
			if h.IdempotencyKey == idempotencyKey && !h.Consumed && v12TenantMatch(h.TenantID, tid) {
				return h, nil
			}
		}
	}
	ev, ok := p.cms.BookingEvents[eventID]
	if !ok || ev.Status == "cancelled" || !v12TenantMatch(ev.TenantID, tid) {
		return BookingCheckoutHold{}, ErrNotFound
	}
	effOcc := v12EffectiveOccurrenceKey(ev, occKey)
	totalUsed, poolUsed, tierUsed, seatMap := p.v12EventOccupancyLocked(ev.ID, effOcc, now, "")

	tierByID := make(map[string]BookingTicketTier, len(ev.TicketTiers))
	for _, t := range ev.TicketTiers {
		tierByID[t.ID] = t
	}
	reqUnits := 0
	reqReservedSeats := 0
	for tID, qty := range tierQty {
		if qty <= 0 {
			continue
		}
		tier, exists := tierByID[tID]
		if !exists || !v12TierActiveLocked(ev, tier, tierUsed, now) {
			return BookingCheckoutHold{}, ErrBookingSoldOut
		}
		if tier.Capacity > 0 && tierUsed[tID]+qty > tier.Capacity {
			return BookingCheckoutHold{}, ErrBookingSoldOut
		}
		units := qty * max(tier.BundleSize, 1)
		if tier.SharedPoolID != "" {
			if capLimit, hasPool := ev.SharedCapacityPools[tier.SharedPoolID]; hasPool && capLimit > 0 {
				if poolUsed[tier.SharedPoolID]+units > capLimit {
					return BookingCheckoutHold{}, ErrBookingSoldOut
				}
				poolUsed[tier.SharedPoolID] += units
			}
		}
		reqUnits += units
		if tier.ReservedSeating {
			reqReservedSeats += units
		}
	}
	if reqUnits == 0 {
		return BookingCheckoutHold{}, errors.New("admin/booking: select at least one ticket")
	}
	if ev.FireCodeCapacity > 0 && totalUsed+reqUnits > ev.FireCodeCapacity {
		return BookingCheckoutHold{}, ErrBookingSoldOut
	}
	if err := v12ValidateReservedSeatSelectionLocked(p.cms, ev, seatIDs, seatMap, reqReservedSeats); err != nil {
		return BookingCheckoutHold{}, err
	}

	hold := BookingCheckoutHold{
		ID:             newRandomID("hld"),
		TenantID:       ev.TenantID,
		IdempotencyKey: strings.TrimSpace(idempotencyKey),
		Kind:           "event_tickets",
		EventID:        ev.ID,
		OccurrenceKey:  effOcc,
		TierQuantities: maps2(tierQty),
		SeatIDs:        slices.Clone(seatIDs),
		CustomerEmail:  strings.TrimSpace(customerEmail),
		ExpiresAt:      now.Add(ttl),
		CreatedAt:      now,
	}
	p.cms.BookingHolds[hold.ID] = hold
	if err := p.cms.persistLocked(); err != nil {
		return BookingCheckoutHold{}, err
	}
	_ = ctx
	return hold, nil
}

type ConfirmTicketOrderInput struct {
	TenantID          string
	HoldID            string
	WaitlistToken     string
	EventID           string
	OccurrenceKey     string
	TierQuantities    map[string]int
	SeatIDs           []string
	PromoCode         string
	BuyerName         string
	BuyerEmail        string
	BuyerTimeZone     string
	IntakeFields      map[string]any
	PersonalAgendaIDs []string
	PaymentRef        string
}

func v12PromoMatchesLocked(pc BookingPromoCode, eventID string, tierQty map[string]int, now time.Time) bool {
	if !pc.Active {
		return false
	}
	if pc.EventID != "" && pc.EventID != eventID {
		return false
	}
	if pc.ValidUntil != nil && now.After(*pc.ValidUntil) {
		return false
	}
	if pc.MaxUses > 0 && pc.UsedCount >= pc.MaxUses {
		return false
	}
	if len(pc.AllowedTierIDs) > 0 {
		allowed := false
		for tid, q := range tierQty {
			if q > 0 && slices.Contains(pc.AllowedTierIDs, tid) {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	return true
}

func (p *Panel) ConfirmBookingTicketOrder(ctx context.Context, in ConfirmTicketOrderInput) (BookingTicketOrder, []BookingIssuedTicket, error) {
	if in.BuyerTimeZone == "" {
		in.BuyerTimeZone = "UTC"
	}
	if _, err := LoadBookingLocation(in.BuyerTimeZone); err != nil {
		return BookingTicketOrder{}, nil, err
	}

	var hold BookingCheckoutHold
	createdImplicitHold := false
	releaseImplicitHold := func() {
		if !createdImplicitHold || hold.ID == "" {
			return
		}
		p.bookingMu.Lock()
		p.cms.mu.Lock()
		delete(p.cms.BookingHolds, hold.ID)
		_ = p.cms.persistLocked()
		p.cms.mu.Unlock()
		p.bookingMu.Unlock()
	}

	if in.WaitlistToken != "" {
		claims, err := p.VerifyBookingToken(in.WaitlistToken, "waitlist", time.Now().UTC())
		if err != nil {
			return BookingTicketOrder{}, nil, err
		}
		p.cms.mu.RLock()
		wl, okWL := p.cms.BookingWaitlist[claims.SubjectID]
		if okWL {
			hold = p.cms.BookingHolds[wl.ClaimHoldID]
		}
		p.cms.mu.RUnlock()
		if hold.ID == "" {
			return BookingTicketOrder{}, nil, ErrBookingSlotConflict
		}
		if len(in.SeatIDs) > 0 {
			hold.SeatIDs = slices.Clone(in.SeatIDs)
		}
	} else if in.HoldID != "" {
		p.cms.mu.RLock()
		h, okH := p.cms.BookingHolds[in.HoldID]
		p.cms.mu.RUnlock()
		if !okH || h.Consumed || time.Now().UTC().After(h.ExpiresAt) {
			return BookingTicketOrder{}, nil, ErrBookingSlotConflict
		}
		hold = h
	} else {
		h, err := p.CreateBookingTicketHold(ctx, in.TenantID, "", in.EventID, in.OccurrenceKey, in.BuyerEmail, in.TierQuantities, in.SeatIDs, 10*time.Minute)
		if err != nil {
			return BookingTicketOrder{}, nil, err
		}
		hold = h
		createdImplicitHold = true
	}

	p.cms.mu.RLock()
	ev, ok := p.cms.BookingEvents[hold.EventID]
	if ok {
		ev.TicketTiers = slices.Clone(ev.TicketTiers)
	}
	p.cms.mu.RUnlock()
	if !ok {
		releaseImplicitHold()
		return BookingTicketOrder{}, nil, ErrNotFound
	}

	var normalizedIntake Record
	if ev.IntakeFieldGroupSlug != "" {
		if fg, okFG := p.GetFieldGroup(ev.TenantID, ev.IntakeFieldGroupSlug); okFG {
			norm, verr := p.ValidateAndNormalizeFieldGroups(ctx, nil, ev.TenantID, []FieldGroupSpec{fg}, in.IntakeFields, nil)
			if verr != nil {
				releaseImplicitHold()
				return BookingTicketOrder{}, nil, verr
			}
			normalizedIntake = norm
		}
	} else if len(in.IntakeFields) > 0 {
		normalizedIntake = cloneRecord(in.IntakeFields)
	}

	tierByID := make(map[string]BookingTicketTier, len(ev.TicketTiers))
	for _, t := range ev.TicketTiers {
		tierByID[t.ID] = t
	}
	var subtotal int64
	currency := "USD"
	for tid, q := range hold.TierQuantities {
		t := tierByID[tid]
		subtotal += t.PriceMinor * int64(q)
		if t.Currency != "" {
			currency = t.Currency
		}
	}

	var discount int64
	codeUpper := strings.ToUpper(strings.TrimSpace(in.PromoCode))
	var matchedPromoID string
	checkNow := time.Now().UTC()
	if codeUpper != "" {
		p.cms.mu.RLock()
		for _, pc := range p.cms.BookingPromos {
			if pc.Code == codeUpper && v12PromoMatchesLocked(pc, ev.ID, hold.TierQuantities, checkNow) {
				matchedPromoID = pc.ID
				if pc.DiscountMode == "percent" {
					discount = (subtotal * pc.DiscountValue) / 100
				} else {
					discount = min(pc.DiscountValue, subtotal)
				}
				break
			}
		}
		p.cms.mu.RUnlock()
		if matchedPromoID == "" {
			releaseImplicitHold()
			ve := &ValidationError{}
			ve.Add("promo_code", "Invalid, expired, exhausted, or ineligible promo code")
			return BookingTicketOrder{}, nil, ve
		}
	}
	totalMinor := max(subtotal-discount, 0)

	if br := p.bookingBridge(); totalMinor > 0 && br != nil {
		ready, reason, err := br.VerifyPaymentReady(ctx, in.PaymentRef, totalMinor, currency)
		if err != nil {
			releaseImplicitHold()
			return BookingTicketOrder{}, nil, err
		}
		if !ready {
			releaseImplicitHold()
			ve := &ValidationError{}
			ve.Add("payment_ref", "Ticket payment not ready for fulfillment: "+reason)
			return BookingTicketOrder{}, nil, ve
		}
	}

	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()
	now := time.Now().UTC()

	p.cms.mu.Lock()
	curHold, stillOK := p.cms.BookingHolds[hold.ID]
	if !stillOK || curHold.Consumed || now.After(curHold.ExpiresAt) {
		p.cms.mu.Unlock()
		return BookingTicketOrder{}, nil, ErrBookingSlotConflict
	}
	if totalMinor > 0 && v12PaymentRefAlreadyUsedLocked(p.cms, in.PaymentRef) {
		if createdImplicitHold {
			delete(p.cms.BookingHolds, hold.ID)
			_ = p.cms.persistLocked()
		}
		p.cms.mu.Unlock()
		ve := &ValidationError{}
		ve.Add("payment_ref", "Payment reference has already been consumed by another booking or order")
		return BookingTicketOrder{}, nil, ve
	}
	if len(curHold.SeatIDs) == 0 {
		reqReservedSeats := 0
		for tid, qty := range curHold.TierQuantities {
			if t := tierByID[tid]; t.ReservedSeating && qty > 0 {
				reqReservedSeats += qty * max(t.BundleSize, 1)
			}
		}
		if reqReservedSeats > 0 || len(hold.SeatIDs) > 0 {
			_, _, _, seatMap := p.v12EventOccupancyLocked(ev.ID, curHold.OccurrenceKey, now, curHold.ID)
			if sErr := v12ValidateReservedSeatSelectionLocked(p.cms, ev, hold.SeatIDs, seatMap, reqReservedSeats); sErr != nil {
				p.cms.mu.Unlock()
				return BookingTicketOrder{}, nil, sErr
			}
		}
	}
	if matchedPromoID != "" {
		pc, okP := p.cms.BookingPromos[matchedPromoID]
		if !okP || !v12PromoMatchesLocked(pc, ev.ID, curHold.TierQuantities, now) {
			if createdImplicitHold {
				delete(p.cms.BookingHolds, hold.ID)
				_ = p.cms.persistLocked()
			}
			p.cms.mu.Unlock()
			ve := &ValidationError{}
			ve.Add("promo_code", "Promo code usage cap reached or expired")
			return BookingTicketOrder{}, nil, ve
		}
		pc.UsedCount++
		p.cms.BookingPromos[matchedPromoID] = pc
	}
	curHold.Consumed = true
	p.cms.BookingHolds[hold.ID] = curHold
	if in.WaitlistToken != "" {
		for wid, wl := range p.cms.BookingWaitlist {
			if wl.ClaimHoldID == hold.ID {
				wl.Status = "claimed"
				p.cms.BookingWaitlist[wid] = wl
			}
		}
	}

	ordID := newRandomID("ord")
	portalTok, _ := p.SignBookingToken(BookingSignedTokenClaims{
		Kind: "portal", SubjectID: ordID, EventID: ev.ID, TenantID: ev.TenantID, ExpiresAt: now.Add(180 * 24 * time.Hour).Unix(),
	})

	var tickets []BookingIssuedTicket
	var ticketIDs []string
	seatIdx := 0
	evMut := p.cms.BookingEvents[ev.ID]
	evMut.TicketTiers = slices.Clone(evMut.TicketTiers)
	for tid, qty := range curHold.TierQuantities {
		tier := tierByID[tid]
		units := qty * max(tier.BundleSize, 1)
		for i := range evMut.TicketTiers {
			if evMut.TicketTiers[i].ID == tid {
				evMut.TicketTiers[i].SoldCount += qty
			}
		}
		for u := 0; u < units; u++ {
			tktID := newRandomID("tkt")
			seat := ""
			if seatIdx < len(hold.SeatIDs) {
				seat = hold.SeatIDs[seatIdx]
				seatIdx++
			}
			qrTok, _ := p.SignBookingToken(BookingSignedTokenClaims{
				Kind: "ticket", SubjectID: tktID, EventID: ev.ID, TenantID: ev.TenantID, Nonce: newRandomID("q"), ExpiresAt: now.Add(365 * 24 * time.Hour).Unix(),
			})
			tkt := BookingIssuedTicket{
				ID:               tktID,
				TenantID:         ev.TenantID,
				OrderID:          ordID,
				EventID:          ev.ID,
				OccurrenceKey:    curHold.OccurrenceKey,
				TierID:           tid,
				TierName:         tier.Name,
				SeatID:           seat,
				AttendeeName:     strings.TrimSpace(in.BuyerName),
				AttendeeEmail:    strings.TrimSpace(in.BuyerEmail),
				VerificationCode: strings.ToUpper(tktID[max(0, len(tktID)-8):]),
				QRToken:          qrTok,
				Status:           "valid",
				UpdatedAt:        now,
			}
			p.cms.BookingTickets[tkt.ID] = tkt
			tickets = append(tickets, tkt)
			ticketIDs = append(ticketIDs, tkt.ID)
		}
	}
	p.cms.BookingEvents[ev.ID] = evMut

	ord := BookingTicketOrder{
		ID:                ordID,
		TenantID:          ev.TenantID,
		Reference:         "ORD-" + strings.ToUpper(ordID[max(0, len(ordID)-6):]),
		EventID:           ev.ID,
		EventTitle:        ev.Title,
		OccurrenceKey:     curHold.OccurrenceKey,
		BuyerName:         strings.TrimSpace(in.BuyerName),
		BuyerEmail:        strings.TrimSpace(in.BuyerEmail),
		BuyerTimeZone:     in.BuyerTimeZone,
		TierQuantities:    maps2(curHold.TierQuantities),
		SeatIDs:           slices.Clone(hold.SeatIDs),
		PromoCode:         codeUpper,
		IntakeFields:      normalizedIntake,
		SubtotalMinor:     subtotal,
		DiscountMinor:     discount,
		TotalMinor:        totalMinor,
		PaidMinor:         totalMinor,
		Currency:          currency,
		PaymentRef:        in.PaymentRef,
		TicketIDs:         ticketIDs,
		PersonalAgendaIDs: slices.Clone(in.PersonalAgendaIDs),
		PortalToken:       portalTok,
		Status:            "confirmed",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	p.cms.BookingOrders[ord.ID] = ord
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return BookingTicketOrder{}, nil, err
	}

	if br := p.bookingBridge(); br != nil {
		if ord.PaidMinor > 0 {
			_ = br.RecordFinancialPosting(ctx, "ticket_order_payment", ord.ID, ord.PaidMinor, ord.Currency, map[string]string{"event_id": ev.ID})
		}
		occStart, _, _ := v12ParseICSDateTime(ord.OccurrenceKey, time.UTC)
		if occStart.IsZero() {
			occStart = now.Add(24 * time.Hour)
		}
		ics := SerializeBookingICS(BookingICSCalendar{
			Method: "REQUEST", CalName: ev.Title,
			Events: []BookingICSEvent{{UID: ord.ID + "@rawgo.local", StartUTC: occStart, EndUTC: occStart.Add(ev.Recurrence.Duration), Summary: ev.Title, AttendeeEmail: ord.BuyerEmail, AttendeeName: ord.BuyerName}},
		})
		_ = br.DispatchLifecycleNotification(ctx, "tickets.issued", ord.BuyerEmail, ord.BuyerName, "Tickets Issued: "+ev.Title+" ("+ord.Reference+")", fmt.Sprintf("%d cryptographic QR ticket(s) ready.", len(tickets)), ics)
	}
	_, _ = p.v10InvalidateTags(ctx, []string{"event:" + ev.ID, "calendar:public"})
	p.v12BroadcastSSE(ev.TenantID, "booking.updated", map[string]any{"event_id": ev.ID, "order_id": ord.ID})
	return ord, tickets, nil
}

// CancelBookingTicketOrder cancels an order, voids its QR tickets, processes time-tiered refunds, and promotes the next waitlist entry!
func (p *Panel) CancelBookingTicketOrder(ctx context.Context, orderID string, nowUTC time.Time) (BookingTicketOrder, *BookingWaitlistEntry, error) {
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	p.bookingMu.Lock()
	p.cms.mu.Lock()
	ord, ok := p.cms.BookingOrders[orderID]
	if !ok {
		p.cms.mu.Unlock()
		p.bookingMu.Unlock()
		return BookingTicketOrder{}, nil, ErrNotFound
	}
	if ord.Status == "cancelled" || ord.Status == "refunded" {
		p.cms.mu.Unlock()
		p.bookingMu.Unlock()
		return ord, nil, nil
	}
	ev := p.cms.BookingEvents[ord.EventID]
	ev.TicketTiers = slices.Clone(ev.TicketTiers)
	occStart, _, _ := v12ParseICSDateTime(ord.OccurrenceKey, time.UTC)
	if occStart.IsZero() {
		occStart = nowUTC.Add(48 * time.Hour)
	}
	refundMinor, _ := ComputeCancellationRefundMinor(ord.PaidMinor, occStart, nowUTC)
	ord.Status = "cancelled"
	ord.RefundedMinor = refundMinor
	ord.UpdatedAt = nowUTC
	p.cms.BookingOrders[ord.ID] = ord
	for _, tid := range ord.TicketIDs {
		if tkt, exists := p.cms.BookingTickets[tid]; exists {
			tkt.Status = "voided"
			tkt.UpdatedAt = nowUTC
			p.cms.BookingTickets[tid] = tkt
		}
	}
	for tid, q := range ord.TierQuantities {
		for i := range ev.TicketTiers {
			if ev.TicketTiers[i].ID == tid {
				ev.TicketTiers[i].SoldCount = max(0, ev.TicketTiers[i].SoldCount-q)
			}
		}
	}
	p.cms.BookingEvents[ev.ID] = ev

	// Automated Waitlist Priority Claim Hold Promotion
	promoted := p.v12PromoteNextEventWaitlistLocked(ev.ID, ord.OccurrenceKey, nowUTC)
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()
	p.bookingMu.Unlock()

	if br := p.bookingBridge(); br != nil {
		if refundMinor > 0 && ord.PaymentRef != "" {
			_, _ = br.IssueRefund(ctx, ord.PaymentRef, refundMinor, ord.Currency, "ticket_order_cancelled")
			_ = br.RecordFinancialPosting(ctx, "ticket_order_refund", ord.ID, refundMinor, ord.Currency, nil)
		}
		if promoted != nil {
			_ = br.DispatchLifecycleNotification(ctx, "waitlist.offered", promoted.CustomerEmail, promoted.CustomerName, "Spot Available: "+ev.Title, "Claim your reserved ticket within 30 minutes.", nil)
		}
	}
	_, _ = p.v10InvalidateTags(ctx, []string{"event:" + ev.ID, "calendar:public"})
	return ord, promoted, nil
}

// TransferBookingTicket transfers an issued ticket to a new attendee and rotates its cryptographic QR token.
func (p *Panel) TransferBookingTicket(ticketID, newName, newEmail string) (BookingIssuedTicket, error) {
	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	tkt, ok := p.cms.BookingTickets[ticketID]
	if !ok {
		return BookingIssuedTicket{}, ErrNotFound
	}
	if tkt.CheckedIn || tkt.Status != "valid" {
		return BookingIssuedTicket{}, ErrConflict
	}
	now := time.Now().UTC()
	newTok, _ := p.SignBookingToken(BookingSignedTokenClaims{
		Kind: "ticket", SubjectID: tkt.ID, EventID: tkt.EventID, TenantID: tkt.TenantID, Nonce: newRandomID("rot"), ExpiresAt: now.Add(365 * 24 * time.Hour).Unix(),
	})
	tkt.AttendeeName = strings.TrimSpace(newName)
	tkt.AttendeeEmail = strings.TrimSpace(newEmail)
	tkt.QRToken = newTok
	tkt.VerificationCode = strings.ToUpper(newRandomID("v")[max(0, 4):])
	tkt.UpdatedAt = now
	p.cms.BookingTickets[tkt.ID] = tkt
	return tkt, p.cms.persistLocked()
}

// SubmitBookingRSVP records a Free Event RSVP (going / maybe / declined) with fire-code cap enforcement.
func (p *Panel) SubmitBookingRSVP(ctx context.Context, tid, eventID, occKey, name, email, response string, guestCount int, agendaIDs []string) (BookingRSVPEntry, error) {
	resp := strings.ToLower(strings.TrimSpace(response))
	if resp != "going" && resp != "maybe" && resp != "declined" {
		resp = "going"
	}
	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()
	now := time.Now().UTC()

	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	p.cms.ensureV12MapsLocked()
	ev, ok := p.cms.BookingEvents[eventID]
	if !ok || !ev.AllowRSVP || !v12TenantMatch(ev.TenantID, tid) {
		return BookingRSVPEntry{}, ErrNotFound
	}
	effOcc := v12EffectiveOccurrenceKey(ev, occKey)
	if resp == "going" && ev.FireCodeCapacity > 0 {
		totalUsed, _, _, _ := p.v12EventOccupancyLocked(ev.ID, effOcc, now, "")
		if totalUsed+1+max(guestCount, 0) > ev.FireCodeCapacity {
			return BookingRSVPEntry{}, ErrBookingSoldOut
		}
	}
	id := newRandomID("rsv")
	tok, _ := p.SignBookingToken(BookingSignedTokenClaims{Kind: "portal", SubjectID: id, EventID: ev.ID, TenantID: ev.TenantID})
	entry := BookingRSVPEntry{
		ID:                id,
		TenantID:          ev.TenantID,
		EventID:           ev.ID,
		OccurrenceKey:     effOcc,
		AttendeeName:      strings.TrimSpace(name),
		AttendeeEmail:     strings.TrimSpace(email),
		Response:          resp,
		GuestCount:        max(guestCount, 0),
		PersonalAgendaIDs: slices.Clone(agendaIDs),
		PortalToken:       tok,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	p.cms.BookingRSVPs[entry.ID] = entry
	if err := p.cms.persistLocked(); err != nil {
		return BookingRSVPEntry{}, err
	}
	_, _ = p.v10InvalidateTags(ctx, []string{"event:" + ev.ID, "calendar:public"})
	return entry, nil
}

// JoinBookingWaitlist adds an attendee to the automated waitlist for a sold-out event tier or service.
func (p *Panel) JoinBookingWaitlist(tid, eventID, occKey, tierID, name, email string, qty int) (BookingWaitlistEntry, error) {
	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	p.cms.ensureV12MapsLocked()
	ev, ok := p.cms.BookingEvents[eventID]
	if !ok || !v12TenantMatch(ev.TenantID, tid) {
		return BookingWaitlistEntry{}, ErrNotFound
	}
	now := time.Now().UTC()
	wlID := newRandomID("wlt")
	portalTok, _ := p.SignBookingToken(BookingSignedTokenClaims{
		Kind: "portal", SubjectID: wlID, EventID: ev.ID, TenantID: ev.TenantID, ExpiresAt: now.Add(180 * 24 * time.Hour).Unix(),
	})
	entry := BookingWaitlistEntry{
		ID:            wlID,
		TenantID:      ev.TenantID,
		Kind:          "event",
		EventID:       ev.ID,
		OccurrenceKey: v12EffectiveOccurrenceKey(ev, occKey),
		TierID:        tierID,
		Quantity:      max(qty, 1),
		CustomerName:  strings.TrimSpace(name),
		CustomerEmail: strings.TrimSpace(email),
		Status:        "waiting",
		PortalToken:   portalTok,
		CreatedAt:     now,
	}
	p.cms.BookingWaitlist[entry.ID] = entry
	return entry, p.cms.persistLocked()
}

// CheckInBookingTicket verifies a signed QR token (or manual verification code) with strict anti-passback.
func (p *Panel) CheckInBookingTicket(ctx context.Context, pr *Principal, tokenOrCode string) (BookingIssuedTicket, error) {
	if err := p.checkCapability(ctx, pr, "booking.checkin", "booking", "edit_posts"); err != nil {
		return BookingIssuedTicket{}, err
	}
	now := time.Now().UTC()
	trimmed := strings.TrimSpace(tokenOrCode)

	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	p.cms.ensureV12MapsLocked()

	var targetID string
	if strings.Contains(trimmed, ".") {
		claims, err := p.VerifyBookingToken(trimmed, "ticket", now)
		if err != nil {
			return BookingIssuedTicket{}, ErrBookingInvalidToken
		}
		targetID = claims.SubjectID
		if existing, ok := p.cms.BookingTickets[targetID]; !ok || existing.QRToken != trimmed {
			return BookingIssuedTicket{}, ErrBookingInvalidToken
		}
	} else {
		for id, tkt := range p.cms.BookingTickets {
			if strings.EqualFold(tkt.VerificationCode, trimmed) || tkt.ID == trimmed {
				targetID = id
				break
			}
		}
	}
	tkt, ok := p.cms.BookingTickets[targetID]
	if !ok || tkt.Status == "voided" {
		return BookingIssuedTicket{}, ErrBookingInvalidToken
	}
	if tkt.CheckedIn {
		return tkt, ErrBookingAlreadyCheckedIn
	}
	actor := "operator"
	if pr != nil && pr.ID != "" {
		actor = pr.ID
	}
	tkt.CheckedIn = true
	tkt.CheckedInAt = &now
	tkt.CheckedInBy = actor
	tkt.Status = "checked_in"
	tkt.UpdatedAt = now
	p.cms.BookingTickets[tkt.ID] = tkt
	if err := p.cms.persistLocked(); err != nil {
		return BookingIssuedTicket{}, err
	}
	p.v12BroadcastSSE(tkt.TenantID, "booking.checkin", map[string]any{"ticket_id": tkt.ID, "event_id": tkt.EventID, "attendee": tkt.AttendeeName})
	_ = p.recordAudit(ctx, pr, "booking.ticket.checked_in", "booking_tickets", tkt.ID, "Checked in "+tkt.AttendeeName, nil)
	return tkt, nil
}

// UndoBookingTicketCheckIn reverses an accidental door scan so the ticket is valid again.
func (p *Panel) UndoBookingTicketCheckIn(ctx context.Context, pr *Principal, ticketID string) (BookingIssuedTicket, error) {
	if err := p.checkCapability(ctx, pr, "booking.checkin.undo", "booking", "edit_posts"); err != nil {
		return BookingIssuedTicket{}, err
	}
	p.bookingMu.Lock()
	defer p.bookingMu.Unlock()
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	tkt, ok := p.cms.BookingTickets[ticketID]
	if !ok {
		return BookingIssuedTicket{}, ErrNotFound
	}
	tkt.CheckedIn = false
	tkt.CheckedInAt = nil
	tkt.CheckedInBy = ""
	tkt.Status = "valid"
	tkt.UpdatedAt = time.Now().UTC()
	p.cms.BookingTickets[tkt.ID] = tkt
	if err := p.cms.persistLocked(); err != nil {
		return BookingIssuedTicket{}, err
	}
	_ = p.recordAudit(ctx, pr, "booking.ticket.undo_checkin", "booking_tickets", tkt.ID, "Undid check-in for "+tkt.AttendeeName, nil)
	return tkt, nil
}

// ExportBookingAttendeeManifestCSV exports an OWASP formula-injection-safe CSV attendee manifest.
func (p *Panel) ExportBookingAttendeeManifestCSV(tid, eventID string) ([]byte, error) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{"ticket_id", "event_id", "occurrence", "tier", "seat", "attendee_name", "attendee_email", "status", "checked_in_at", "verification_code"})
	var list []BookingIssuedTicket
	for _, t := range p.cms.BookingTickets {
		if v12TenantMatch(t.TenantID, tid) && (eventID == "" || t.EventID == eventID) {
			list = append(list, t)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	for _, t := range list {
		chkAt := ""
		if t.CheckedInAt != nil {
			chkAt = t.CheckedInAt.UTC().Format(time.RFC3339)
		}
		_ = cw.Write([]string{
			SanitizeBookingCSVCell(t.ID),
			SanitizeBookingCSVCell(t.EventID),
			SanitizeBookingCSVCell(t.OccurrenceKey),
			SanitizeBookingCSVCell(t.TierName),
			SanitizeBookingCSVCell(t.SeatID),
			SanitizeBookingCSVCell(t.AttendeeName),
			SanitizeBookingCSVCell(t.AttendeeEmail),
			SanitizeBookingCSVCell(t.Status),
			SanitizeBookingCSVCell(chkAt),
			SanitizeBookingCSVCell(t.VerificationCode),
		})
	}
	cw.Flush()
	return buf.Bytes(), cw.Error()
}

// RenderBookingVenueSeatingSVG renders a zero-dependency, strict-CSP (zero inline style=) interactive SVG venue map.
func (p *Panel) RenderBookingVenueSeatingSVG(eventID, occKey string) string {
	p.cms.mu.RLock()
	ev, okEv := p.cms.BookingEvents[eventID]
	var ven BookingVenue
	if okEv && ev.VenueID != "" {
		ven = p.cms.BookingVenues[ev.VenueID]
	}
	effOcc := v12EffectiveOccurrenceKey(ev, occKey)
	_, _, _, seatStates := p.v12EventOccupancyLocked(eventID, effOcc, time.Now().UTC(), "")
	p.cms.mu.RUnlock()

	if len(ven.Seats) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 340" role="group" aria-label="Interactive Venue Reserved Seating Map" class="rg-seating-svg">`)
	b.WriteString(`<rect x="180" y="14" width="280" height="32" rx="6" class="rg-seating-stage"/><text x="320" y="35" text-anchor="middle" class="rg-seating-stage-text">STAGE / PODIUM</text>`)
	for _, sec := range ven.SeatingSections {
		fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" rx="8" class="rg-seating-section"/>`, sec.X, sec.Y, sec.W, sec.H)
		fmt.Fprintf(&b, `<text x="%d" y="%d" class="rg-seating-section-label">%s</text>`, sec.X+10, sec.Y+18, htmlEscape(sec.Label))
	}
	for idx, st := range ven.Seats {
		state := seatStates[st.ID]
		if state == "" {
			state = "available"
		}
		disabled := state != "available"
		tabIdx := "-1"
		if idx == 0 {
			tabIdx = "0"
		}
		cls := "rg-seat-node is-" + state
		if st.Accessible {
			cls += " is-accessible"
		}
		lbl := st.Label
		if lbl == "" {
			lbl = st.ID
		}
		if st.Accessible {
			lbl += " (Wheelchair Accessible)"
		}
		cx, cy := st.X, st.Y
		if cx <= 0 {
			cx = 90 + (idx%10)*50
		}
		if cy <= 0 {
			cy = 90 + (idx/10)*52
		}
		fmt.Fprintf(&b, `<g role="checkbox" tabindex="%s" aria-checked="false" aria-disabled="%t" aria-label="Seat %s — %s" data-rg-seat-id="%s" class="%s">`,
			tabIdx, disabled, htmlEscape(lbl), state, htmlEscape(st.ID), cls)
		if st.Kind == "table" {
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="36" height="28" rx="6"/>`, cx-18, cy-14)
		} else {
			fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="15"/>`, cx, cy)
		}
		fmt.Fprintf(&b, `<text x="%d" y="%d" text-anchor="middle" class="rg-seat-label">%s</text></g>`, cx, cy+4, htmlEscape(st.ID))
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// ---------------------------------------------------------------------------
// Analytics & Pure-SVG Charts
// ---------------------------------------------------------------------------

type BookingAnalyticsSummary struct {
	TotalAppointments   int            `json:"total_appointments"`
	ConfirmedCount      int            `json:"confirmed_count"`
	CancelledCount      int            `json:"cancelled_count"`
	NoShowCount         int            `json:"no_show_count"`
	CancellationRatePct float64        `json:"cancellation_rate_pct"`
	TicketOrdersCount   int            `json:"ticket_orders_count"`
	TicketsIssuedCount  int            `json:"tickets_issued_count"`
	TicketsCheckedIn    int            `json:"tickets_checked_in"`
	WaitlistTotal       int            `json:"waitlist_total"`
	WaitlistClaimed     int            `json:"waitlist_claimed"`
	NetRevenueMinor     int64          `json:"net_revenue_minor"`
	PeakHours7x24       [7][24]int     `json:"peak_hours_7x24"`
	ProviderMinutes     map[string]int `json:"provider_minutes"`
}

func (p *Panel) ComputeBookingAnalytics(tid string) BookingAnalyticsSummary {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var s BookingAnalyticsSummary
	s.ProviderMinutes = make(map[string]int)
	for _, a := range p.cms.BookingAppointments {
		if !v12TenantMatch(a.TenantID, tid) {
			continue
		}
		s.TotalAppointments++
		switch a.Status {
		case "cancelled":
			s.CancelledCount++
		case "no_show":
			s.NoShowCount++
		default:
			s.ConfirmedCount++
			mins := int(a.EndUTC.Sub(a.StartUTC).Minutes())
			for _, pid := range a.ProviderIDs {
				s.ProviderMinutes[pid] += mins
			}
		}
		s.NetRevenueMinor += a.PaidMinor - a.RefundedMinor
		s.PeakHours7x24[int(a.StartUTC.UTC().Weekday())][a.StartUTC.UTC().Hour()]++
	}
	if s.TotalAppointments > 0 {
		s.CancellationRatePct = math.Round(float64(s.CancelledCount+s.NoShowCount)*1000/float64(s.TotalAppointments)) / 10
	}
	for _, o := range p.cms.BookingOrders {
		if v12TenantMatch(o.TenantID, tid) {
			s.TicketOrdersCount++
			s.NetRevenueMinor += o.PaidMinor - o.RefundedMinor
		}
	}
	for _, t := range p.cms.BookingTickets {
		if v12TenantMatch(t.TenantID, tid) && t.Status != "voided" {
			s.TicketsIssuedCount++
			if t.CheckedIn {
				s.TicketsCheckedIn++
			}
		}
	}
	for _, w := range p.cms.BookingWaitlist {
		if v12TenantMatch(w.TenantID, tid) {
			s.WaitlistTotal++
			if w.Status == "claimed" {
				s.WaitlistClaimed++
			}
		}
	}
	return s
}

func RenderBookingPeakHeatmapSVG(grid [7][24]int) string {
	maxVal := 1
	for d := 0; d < 7; d++ {
		for h := 0; h < 24; h++ {
			if grid[d][h] > maxVal {
				maxVal = grid[d][h]
			}
		}
	}
	days := [7]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 660 210" role="img" aria-label="7x24 Peak Booking Hours Heatmap" class="rg-booking-heatmap-svg">`)
	for h := 0; h < 24; h += 3 {
		fmt.Fprintf(&b, `<text x="%d" y="16" class="rg-heatmap-axis">%02d:00</text>`, 54+h*24, h)
	}
	for d := 0; d < 7; d++ {
		y := 26 + d*24
		fmt.Fprintf(&b, `<text x="8" y="%d" class="rg-heatmap-axis">%s</text>`, y+15, days[d])
		for h := 0; h < 24; h++ {
			cnt := grid[d][h]
			lvl := 0
			if cnt > 0 {
				lvl = min(4, 1+(cnt*3)/maxVal)
			}
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="21" height="20" rx="3" class="rg-heat-lvl-%d"><title>%s %02d:00 UTC: %d booking(s)</title></rect>`,
				50+h*24, y, lvl, days[d], h, cnt)
		}
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// GetBookingTicketWithEvent retrieves a ticket and its parent event series safely under RLock.
func (p *Panel) GetBookingTicketWithEvent(ticketID string) (BookingIssuedTicket, BookingEventSeries, bool) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	tkt, ok := p.cms.BookingTickets[ticketID]
	if !ok {
		return BookingIssuedTicket{}, BookingEventSeries{}, false
	}
	ev := p.cms.BookingEvents[tkt.EventID]
	return tkt, ev, true
}

// GetBookingAppointmentOrOrder retrieves an appointment or event ticket order by ID safely under RLock.
func (p *Panel) GetBookingAppointmentOrOrder(id string) (BookingAppointment, bool, BookingTicketOrder, bool) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	appt, isAppt := p.cms.BookingAppointments[id]
	ord, isOrd := p.cms.BookingOrders[id]
	return appt, isAppt, ord, isOrd
}

// ListBookingAppointments returns appointments visible to tenant tid sorted by StartUTC.
func (p *Panel) ListBookingAppointments(tid string) []BookingAppointment {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make([]BookingAppointment, 0, len(p.cms.BookingAppointments))
	for _, a := range p.cms.BookingAppointments {
		if v12TenantMatch(a.TenantID, tid) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartUTC.Before(out[j].StartUTC) })
	return out
}

// ListBookingOrders returns ticket orders visible to tenant tid sorted by CreatedAt.
func (p *Panel) ListBookingOrders(tid string) []BookingTicketOrder {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make([]BookingTicketOrder, 0, len(p.cms.BookingOrders))
	for _, o := range p.cms.BookingOrders {
		if v12TenantMatch(o.TenantID, tid) {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// ListBookingRSVPs returns event RSVPs visible to tenant tid sorted by CreatedAt.
func (p *Panel) ListBookingRSVPs(tid string) []BookingRSVPEntry {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make([]BookingRSVPEntry, 0, len(p.cms.BookingRSVPs))
	for _, r := range p.cms.BookingRSVPs {
		if v12TenantMatch(r.TenantID, tid) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// ListBookingPromos returns promo codes visible to tenant tid sorted by Code.
func (p *Panel) ListBookingPromos(tid string) []BookingPromoCode {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make([]BookingPromoCode, 0, len(p.cms.BookingPromos))
	for _, pc := range p.cms.BookingPromos {
		if v12TenantMatch(pc.TenantID, tid) {
			out = append(out, pc)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// ListBookingWaitlist returns waitlist entries visible to tenant tid sorted by CreatedAt.
func (p *Panel) ListBookingWaitlist(tid string) []BookingWaitlistEntry {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make([]BookingWaitlistEntry, 0, len(p.cms.BookingWaitlist))
	for _, w := range p.cms.BookingWaitlist {
		if v12TenantMatch(w.TenantID, tid) {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (p *Panel) v12BroadcastSSE(tenantID, eventName string, payload map[string]any) {
	if p == nil || p.rtHub == nil {
		return
	}
	msg := eventName
	if payload != nil {
		if b, err := jsonMarshalCompact(payload); err == nil {
			msg = eventName + ": " + string(b)
		}
	}
	p.PublishRealtimeEvent(AdminRealtimeEvent{
		TenantID:   tenantID,
		Topic:      "booking",
		Type:       "activity",
		Message:    msg,
		Revalidate: true,
	})
}

func jsonMarshalCompact(v any) ([]byte, error) {
	return json.Marshal(v)
}
