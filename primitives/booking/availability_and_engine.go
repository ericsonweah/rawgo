package booking

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultHoldTTL is the default bounded checkout lock duration before automatic release.
const DefaultHoldTTL = 10 * time.Minute

// DefaultWaitlistOfferTTL is the default priority claim window for promoted waitlist entries.
const DefaultWaitlistOfferTTL = 30 * time.Minute

// EngineConfig configures a standalone Booking & Events Engine.
type EngineConfig struct {
	Store                Store
	SigningSecret        []byte
	DefaultHoldTTL       time.Duration
	WaitlistOfferTTL     time.Duration
	ExternalBusyProvider ExternalBusyProvider
	Now                  func() time.Time
}

// Engine coordinates atomic slot availability, multi-resource reservations, recurring events,
// tiered ticketing, SVG seating, waitlists, .ics/CalDAV sync, and QR check-in.
type Engine struct {
	mu           sync.Mutex
	store        Store
	secret       []byte
	holdTTL      time.Duration
	offerTTL     time.Duration
	busyProvider ExternalBusyProvider
	nowFn        func() time.Time
}

// NewEngine creates a Booking & Events Engine without starting background goroutines or opening sockets.
func NewEngine(cfg EngineConfig) (*Engine, error) {
	st := cfg.Store
	if st == nil {
		st = NewMemoryStore()
	}
	sec := slices.Clone(cfg.SigningSecret)
	if len(sec) == 0 {
		sec = []byte("rawgo-booking-default-dev-secret-change-me")
	}
	hTTL := cfg.DefaultHoldTTL
	if hTTL <= 0 {
		hTTL = DefaultHoldTTL
	}
	oTTL := cfg.WaitlistOfferTTL
	if oTTL <= 0 {
		oTTL = DefaultWaitlistOfferTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &Engine{
		store:        st,
		secret:       sec,
		holdTTL:      hTTL,
		offerTTL:     oTTL,
		busyProvider: cfg.ExternalBusyProvider,
		nowFn:        nowFn,
	}, nil
}

func (e *Engine) nowUTC() time.Time {
	return e.nowFn().UTC()
}

// SigningSecretCopy returns a defensive copy of the engine's token signing key.
func (e *Engine) SigningSecretCopy() []byte {
	return slices.Clone(e.secret)
}

func isTransientStoreContention(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrVersionConflict) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "database is locked") ||
		strings.Contains(low, "sqlite_busy") ||
		strings.Contains(low, "database table is locked") ||
		strings.Contains(low, "busy")
}

func waitCASBackoff(ctx context.Context, attempt int) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	delay := time.Duration(min(attempt+1, 12)) * time.Millisecond
	t := time.NewTimer(delay)
	defer t.Stop()
	if ctx == nil {
		<-t.C
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (e *Engine) mutate(ctx context.Context, fn func(st *StateSnapshot, now time.Time) error) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	const maxAttempts = 32
	for attempt := 0; attempt < maxAttempts; attempt++ {
		st, err := e.store.LoadState(ctx)
		if err != nil {
			if isTransientStoreContention(err) && attempt+1 < maxAttempts {
				if wErr := waitCASBackoff(ctx, attempt); wErr != nil {
					return wErr
				}
				continue
			}
			return err
		}
		baseVer := st.Version
		now := e.nowUTC()
		e.sweepExpiredHoldsOnState(&st, now)
		if err := fn(&st, now); err != nil {
			return err
		}
		saveErr := e.store.SaveStateCAS(ctx, baseVer, st)
		if saveErr == nil {
			return nil
		}
		if !isTransientStoreContention(saveErr) {
			return saveErr
		}
		if attempt+1 < maxAttempts {
			if wErr := waitCASBackoff(ctx, attempt); wErr != nil {
				return wErr
			}
		}
	}
	return ErrVersionConflict
}

func (e *Engine) readState(ctx context.Context) (StateSnapshot, time.Time, error) {
	const maxReadAttempts = 16
	var lastErr error
	for attempt := 0; attempt < maxReadAttempts; attempt++ {
		st, err := e.store.LoadState(ctx)
		if err == nil {
			return st, e.nowUTC(), nil
		}
		lastErr = err
		if !isTransientStoreContention(err) || attempt+1 >= maxReadAttempts {
			break
		}
		if wErr := waitCASBackoff(ctx, attempt); wErr != nil {
			return StateSnapshot{}, time.Time{}, wErr
		}
	}
	return StateSnapshot{}, time.Time{}, lastErr
}

// Snapshot returns a read-only snapshot of the current engine state.
func (e *Engine) Snapshot(ctx context.Context) (StateSnapshot, error) {
	st, _, err := e.readState(ctx)
	return st, err
}

// ============================================================================
// Catalog & Configuration Mutations (Locations, Resources, Providers, Services, Links, Events)
// ============================================================================

func (e *Engine) SaveLocation(ctx context.Context, loc Location) (Location, error) {
	if _, err := LoadStrictLocation(loc.TimeZone); err != nil {
		return Location{}, err
	}
	if strings.TrimSpace(loc.Name) == "" {
		return Location{}, fmt.Errorf("%w: location name required", ErrValidation)
	}
	if loc.ID == "" {
		loc.ID = newID("loc")
	}
	if loc.Slug == "" {
		loc.Slug = slugify(loc.Name)
	}
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if loc.CreatedAt.IsZero() {
			loc.CreatedAt = now
		}
		st.Locations[loc.ID] = loc
		return nil
	})
	return loc, err
}

func (e *Engine) SaveResource(ctx context.Context, res Resource) (Resource, error) {
	if strings.TrimSpace(res.Name) == "" {
		return Resource{}, fmt.Errorf("%w: resource name required", ErrValidation)
	}
	if res.ID == "" {
		res.ID = newID("res")
	}
	if res.Slug == "" {
		res.Slug = slugify(res.Name)
	}
	if res.PoolSlug == "" {
		res.PoolSlug = res.Slug
	} else {
		res.PoolSlug = slugify(res.PoolSlug)
	}
	if res.Quantity <= 0 {
		res.Quantity = 1
	}
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if res.CreatedAt.IsZero() {
			res.CreatedAt = now
		}
		st.Resources[res.ID] = res
		return nil
	})
	return res, err
}

func (e *Engine) SaveProvider(ctx context.Context, p Provider) (Provider, error) {
	if _, err := LoadStrictLocation(p.TimeZone); err != nil {
		return Provider{}, err
	}
	if strings.TrimSpace(p.Name) == "" {
		return Provider{}, fmt.Errorf("%w: provider name required", ErrValidation)
	}
	if p.ID == "" {
		p.ID = newID("prv")
	}
	p.Handle = slugify(p.Handle)
	if p.Handle == "" {
		p.Handle = slugify(p.Name)
	}
	if p.Weight <= 0 {
		p.Weight = 1
	}
	if p.WeeklyShifts == nil {
		p.WeeklyShifts = make(map[string][]ShiftInterval)
	}
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if existing, ok := st.Providers[p.ID]; ok && p.FeedEpoch == 0 {
			p.FeedEpoch = existing.FeedEpoch
		}
		if p.FeedEpoch == 0 {
			p.FeedEpoch = 1
		}
		if p.CreatedAt.IsZero() {
			p.CreatedAt = now
		}
		st.Providers[p.ID] = p
		return nil
	})
	return p, err
}

func (e *Engine) SaveServiceCategory(ctx context.Context, cat ServiceCategory) (ServiceCategory, error) {
	if strings.TrimSpace(cat.Name) == "" {
		return ServiceCategory{}, fmt.Errorf("%w: category name required", ErrValidation)
	}
	if cat.ID == "" {
		cat.ID = newID("cat")
	}
	if cat.Slug == "" {
		cat.Slug = slugify(cat.Name)
	}
	err := e.mutate(ctx, func(st *StateSnapshot, _ time.Time) error {
		st.Categories[cat.ID] = cat
		return nil
	})
	return cat, err
}

func (e *Engine) SaveService(ctx context.Context, svc Service) (Service, error) {
	if strings.TrimSpace(svc.Name) == "" {
		return Service{}, fmt.Errorf("%w: service name required", ErrValidation)
	}
	if svc.DurationMins <= 0 {
		svc.DurationMins = 30
	}
	if svc.SlotStepMins <= 0 {
		svc.SlotStepMins = min(30, svc.DurationMins)
	}
	if svc.MaxAttendees <= 0 {
		svc.MaxAttendees = 1
	}
	if svc.Currency == "" {
		svc.Currency = "USD"
	}
	svc.Currency = strings.ToUpper(strings.TrimSpace(svc.Currency))
	if svc.Format == "" {
		svc.Format = FormatInPerson
	}
	if svc.ID == "" {
		svc.ID = newID("svc")
	}
	if svc.Slug == "" {
		svc.Slug = slugify(svc.Name)
	}
	for i := range svc.Extras {
		if svc.Extras[i].ID == "" {
			svc.Extras[i].ID = fmt.Sprintf("ext_%d", i+1)
		}
	}
	for i := range svc.RequiredResources {
		if svc.RequiredResources[i].Quantity <= 0 {
			svc.RequiredResources[i].Quantity = 1
		}
	}
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if svc.CreatedAt.IsZero() {
			svc.CreatedAt = now
		}
		st.Services[svc.ID] = svc
		return nil
	})
	return svc, err
}

func (e *Engine) SaveSchedulingLink(ctx context.Context, link SchedulingLink) (SchedulingLink, error) {
	if strings.TrimSpace(link.ServiceID) == "" || len(link.ProviderIDs) == 0 {
		return SchedulingLink{}, fmt.Errorf("%w: scheduling link requires service_id and at least one provider_id", ErrValidation)
	}
	if link.ID == "" {
		link.ID = newID("lnk")
	}
	link.Handle = slugify(link.Handle)
	if link.Handle == "" {
		link.Handle = "team"
	}
	link.Slug = slugify(link.Slug)
	if link.Slug == "" {
		link.Slug = slugify(link.Title)
	}
	if link.Mode == "" {
		link.Mode = ModeOneOnOne
	}
	if link.Mode == ModeRoundRobin && link.RoundRobinStrategy == "" {
		link.RoundRobinStrategy = StrategyLeastRecentlyAssigned
	}
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if link.CreatedAt.IsZero() {
			link.CreatedAt = now
		}
		st.SchedulingLinks[link.ID] = link
		return nil
	})
	return link, err
}

func (e *Engine) SaveSessionPackage(ctx context.Context, pkg SessionPackage) (SessionPackage, error) {
	if strings.TrimSpace(pkg.Name) == "" || pkg.TotalSessions <= 0 {
		return SessionPackage{}, fmt.Errorf("%w: package name and positive total_sessions required", ErrValidation)
	}
	if pkg.ID == "" {
		pkg.ID = newID("pkg")
	}
	if pkg.Slug == "" {
		pkg.Slug = slugify(pkg.Name)
	}
	if pkg.Currency == "" {
		pkg.Currency = "USD"
	}
	if pkg.ValidityDays <= 0 {
		pkg.ValidityDays = 365
	}
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if pkg.CreatedAt.IsZero() {
			pkg.CreatedAt = now
		}
		st.Packages[pkg.ID] = pkg
		return nil
	})
	return pkg, err
}

func (e *Engine) IssuePackagePass(ctx context.Context, packageID, customerName, customerEmail, paymentID string) (CustomerPackagePass, error) {
	var out CustomerPackagePass
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		pkg, ok := st.Packages[packageID]
		if !ok || !pkg.Active {
			return ErrNotFound
		}
		out = CustomerPackagePass{
			ID:                newID("pass"),
			TenantID:          pkg.TenantID,
			Code:              newRefCode("PASS"),
			PackageID:         pkg.ID,
			CustomerName:      strings.TrimSpace(customerName),
			CustomerEmail:     strings.ToLower(strings.TrimSpace(customerEmail)),
			TotalSessions:     pkg.TotalSessions,
			RemainingSessions: pkg.TotalSessions,
			PaymentID:         paymentID,
			ExpiresAtUTC:      now.AddDate(0, 0, pkg.ValidityDays),
			CreatedAt:         now,
		}
		st.PackagePasses[out.ID] = out
		return nil
	})
	return out, err
}

func (e *Engine) SaveRoutingForm(ctx context.Context, rf RoutingForm) (RoutingForm, error) {
	if strings.TrimSpace(rf.Title) == "" {
		return RoutingForm{}, fmt.Errorf("%w: routing form title required", ErrValidation)
	}
	if rf.ID == "" {
		rf.ID = newID("rtf")
	}
	if rf.Slug == "" {
		rf.Slug = slugify(rf.Title)
	}
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if rf.CreatedAt.IsZero() {
			rf.CreatedAt = now
		}
		st.RoutingForms[rf.ID] = rf
		return nil
	})
	return rf, err
}

func (e *Engine) SaveVenue(ctx context.Context, v Venue) (Venue, error) {
	if strings.TrimSpace(v.Name) == "" {
		return Venue{}, fmt.Errorf("%w: venue name required", ErrValidation)
	}
	if v.TimeZone != "" {
		if _, err := LoadStrictLocation(v.TimeZone); err != nil {
			return Venue{}, err
		}
	}
	if v.ID == "" {
		v.ID = newID("ven")
	}
	if v.Slug == "" {
		v.Slug = slugify(v.Name)
	}
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if v.CreatedAt.IsZero() {
			v.CreatedAt = now
		}
		st.Venues[v.ID] = v
		return nil
	})
	return v, err
}

func (e *Engine) SaveOrganizer(ctx context.Context, org Organizer) (Organizer, error) {
	if org.ID == "" {
		org.ID = newID("org")
	}
	if org.Slug == "" {
		org.Slug = slugify(org.Name)
	}
	err := e.mutate(ctx, func(st *StateSnapshot, _ time.Time) error {
		st.Organizers[org.ID] = org
		return nil
	})
	return org, err
}

func (e *Engine) SaveSpeaker(ctx context.Context, sp Speaker) (Speaker, error) {
	if sp.ID == "" {
		sp.ID = newID("spk")
	}
	if sp.Slug == "" {
		sp.Slug = slugify(sp.Name)
	}
	err := e.mutate(ctx, func(st *StateSnapshot, _ time.Time) error {
		st.Speakers[sp.ID] = sp
		return nil
	})
	return sp, err
}

func (e *Engine) SavePromoCode(ctx context.Context, pc PromoCode) (PromoCode, error) {
	pc.Code = strings.ToUpper(strings.TrimSpace(pc.Code))
	if pc.Code == "" || pc.DiscountValue <= 0 {
		return PromoCode{}, fmt.Errorf("%w: promo code and positive discount_value required", ErrValidation)
	}
	if pc.ID == "" {
		pc.ID = newID("prm")
	}
	err := e.mutate(ctx, func(st *StateSnapshot, _ time.Time) error {
		st.PromoCodes[pc.ID] = pc
		return nil
	})
	return pc, err
}

func (e *Engine) SaveEvent(ctx context.Context, ev Event) (Event, error) {
	if strings.TrimSpace(ev.Title) == "" {
		return Event{}, fmt.Errorf("%w: event title required", ErrValidation)
	}
	if _, err := LoadStrictLocation(ev.Series.TimeZone); err != nil {
		return Event{}, err
	}
	if _, _, _, err := parseDateYMD(ev.Series.StartDate); err != nil {
		return Event{}, err
	}
	if strings.TrimSpace(ev.Series.RRULE) != "" {
		if _, err := ParseRRULE(ev.Series.RRULE); err != nil {
			return Event{}, err
		}
	}
	if ev.ID == "" {
		ev.ID = newID("evt")
	}
	if ev.Slug == "" {
		ev.Slug = slugify(ev.Title)
	}
	if ev.Status == "" {
		ev.Status = "published"
	}
	if ev.Format == "" {
		ev.Format = FormatInPerson
	}
	if !ev.Series.AllDay && ev.Series.Duration <= 0 {
		ev.Series.Duration = 60 * time.Minute
	}
	for i := range ev.TicketTiers {
		if ev.TicketTiers[i].ID == "" {
			ev.TicketTiers[i].ID = fmt.Sprintf("%s_tier_%d", ev.ID, i+1)
		}
		ev.TicketTiers[i].EventID = ev.ID
		if ev.TicketTiers[i].BundleSize <= 0 {
			ev.TicketTiers[i].BundleSize = 1
		}
		if ev.TicketTiers[i].Currency == "" {
			ev.TicketTiers[i].Currency = "USD"
		}
	}
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if ev.CreatedAt.IsZero() {
			ev.CreatedAt = now
		}
		ev.UpdatedAt = now
		st.Events[ev.ID] = ev
		return nil
	})
	return ev, err
}

// ApplyEventSeriesOverride edits or cancels a single occurrence, or splits "this and following occurrences"
// (scope: "single" | "this_and_following" | "all"), preserving and remapping affected tickets and RSVPs.
func (e *Engine) ApplyEventSeriesOverride(ctx context.Context, eventID, scope, occurrenceKey string, override OccurrenceOverride) (Event, *Event, error) {
	var updated Event
	var splitCreated *Event
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		ev, ok := st.Events[eventID]
		if !ok {
			return ErrNotFound
		}
		switch strings.ToLower(strings.TrimSpace(scope)) {
		case "", "single":
			if ev.Series.Overrides == nil {
				ev.Series.Overrides = make(map[string]OccurrenceOverride)
			}
			override.OriginalStartKey = occurrenceKey
			ev.Series.Overrides[occurrenceKey] = override
			ev.UpdatedAt = now
			st.Events[ev.ID] = ev
			updated = ev
			return nil

		case "this_and_following":
			splitTime, _, err := parseICSDateTimeValue(occurrenceKey, time.UTC)
			if err != nil {
				return err
			}
			newClock := ""
			var newDur time.Duration
			if override.NewStartUTC != nil {
				if loc, lErr := LoadStrictLocation(ev.Series.TimeZone); lErr == nil {
					newClock = override.NewStartUTC.In(loc).Format("15:04")
				}
				if override.NewEndUTC != nil && override.NewEndUTC.After(*override.NewStartUTC) {
					newDur = override.NewEndUTC.Sub(*override.NewStartUTC)
				}
			}
			beforeSer, afterSer, err := SplitSeriesAt(ev.Series, splitTime, newClock, newDur)
			if err != nil {
				return err
			}
			ev.Series = beforeSer
			ev.UpdatedAt = now
			st.Events[ev.ID] = ev
			updated = ev

			if !override.Cancelled {
				nextEv := ev
				nextEv.ID = newID("evt")
				nextEv.Slug = ev.Slug + "-part-2"
				nextEv.Categories = slices.Clone(ev.Categories)
				nextEv.Tags = slices.Clone(ev.Tags)
				nextEv.SpeakerIDs = slices.Clone(ev.SpeakerIDs)
				nextEv.Sponsors = slices.Clone(ev.Sponsors)
				nextEv.SharedPools = slices.Clone(ev.SharedPools)
				nextEv.Tracks = slices.Clone(ev.Tracks)
				nextEv.Sessions = slices.Clone(ev.Sessions)
				nextEv.TicketTiers = slices.Clone(ev.TicketTiers)
				for i := range nextEv.TicketTiers {
					nextEv.TicketTiers[i].EventID = nextEv.ID
				}
				if override.TitleOverride != "" {
					nextEv.Title = override.TitleOverride
				}
				if override.VenueIDOverride != "" {
					nextEv.VenueID = override.VenueIDOverride
				}
				if override.CapacityOverride > 0 {
					nextEv.TotalCapacity = override.CapacityOverride
				}
				nextEv.Series = afterSer
				nextEv.CreatedAt = now
				nextEv.UpdatedAt = now
				st.Events[nextEv.ID] = nextEv
				splitCreated = &nextEv

				// Remap existing tickets, orders, RSVPs, holds, and waitlist entries/offers at or after splitTime onto nextEv so zero attendees are orphaned!
				for id, ord := range st.TicketOrders {
					if ord.EventID == ev.ID {
						if occT, _, pErr := parseICSDateTimeValue(ord.OccurrenceKey, time.UTC); pErr == nil && !occT.Before(splitTime) {
							ord.EventID = nextEv.ID
							st.TicketOrders[id] = ord
						}
					}
				}
				for id, tkt := range st.Tickets {
					if tkt.EventID == ev.ID {
						if occT, _, pErr := parseICSDateTimeValue(tkt.OccurrenceKey, time.UTC); pErr == nil && !occT.Before(splitTime) {
							tkt.EventID = nextEv.ID
							st.Tickets[id] = tkt
						}
					}
				}
				for id, rsvp := range st.RSVPs {
					if rsvp.EventID == ev.ID {
						if occT, _, pErr := parseICSDateTimeValue(rsvp.OccurrenceKey, time.UTC); pErr == nil && !occT.Before(splitTime) {
							rsvp.EventID = nextEv.ID
							st.RSVPs[id] = rsvp
						}
					}
				}
				for id, h := range st.Holds {
					if h.EventID == ev.ID {
						if occT, _, pErr := parseICSDateTimeValue(h.OccurrenceKey, time.UTC); pErr == nil && !occT.Before(splitTime) {
							h.EventID = nextEv.ID
							st.Holds[id] = h
						}
					}
				}
				for id, wl := range st.Waitlist {
					if wl.EventID == ev.ID {
						if occT, _, pErr := parseICSDateTimeValue(wl.OccurrenceKey, time.UTC); pErr == nil && !occT.Before(splitTime) {
							wl.EventID = nextEv.ID
							if wl.Status == "offered" && wl.OfferHoldID != "" {
								expUnix := now.Add(e.offerTTL).Unix()
								if wl.OfferExpiresAtUTC != nil {
									expUnix = wl.OfferExpiresAtUTC.Unix()
								}
								if claimTok, sErr := SignToken(e.secret, SignedTokenClaims{
									Kind:          "waitlist_claim",
									ID:            wl.ID,
									EventID:       nextEv.ID,
									OccurrenceKey: wl.OccurrenceKey,
									HoldID:        wl.OfferHoldID,
									TenantID:      wl.TenantID,
									IssuedUnix:    now.Unix(),
									ExpiresUnix:   expUnix,
								}); sErr == nil {
									wl.OfferClaimToken = claimTok
								}
							}
							st.Waitlist[id] = wl
						}
					}
				}
			}
			return nil

		case "all":
			if override.Cancelled {
				ev.Status = "cancelled"
			}
			if override.TitleOverride != "" {
				ev.Title = override.TitleOverride
			}
			if override.VenueIDOverride != "" {
				ev.VenueID = override.VenueIDOverride
			}
			if override.CapacityOverride > 0 {
				ev.TotalCapacity = override.CapacityOverride
			}
			ev.UpdatedAt = now
			st.Events[ev.ID] = ev
			updated = ev
			return nil
		default:
			return fmt.Errorf("%w: unsupported override scope %q", ErrValidation, scope)
		}
	})
	return updated, splitCreated, err
}

// ============================================================================
// Slot Availability & Conjunctive Multi-Resource Constraint Engine
// ============================================================================

// SlotSearchQuery configures an availability search across 1-on-1, Collective, Round-Robin, or Group modes.
type SlotSearchQuery struct {
	TenantID         string         `json:"tenant_id,omitempty"`
	ServiceID        string         `json:"service_id,omitempty"`
	SchedulingLinkID string         `json:"scheduling_link_id,omitempty"`
	ProviderIDs      []string       `json:"provider_ids,omitempty"`
	LocationID       string         `json:"location_id,omitempty"`
	Mode             SchedulingMode `json:"mode,omitempty"`
	DurationMins     int            `json:"duration_mins,omitempty"`
	ExtraIDs         []string       `json:"extra_ids,omitempty"`
	PartySize        int            `json:"party_size,omitempty"`
	WindowStartUTC   time.Time      `json:"window_start_utc"`
	WindowEndUTC     time.Time      `json:"window_end_utc"`
	VisitorTimeZone  string         `json:"visitor_timezone"`
	ExcludeBookingID string         `json:"exclude_booking_id,omitempty"` // Used when rescheduling an existing appointment
}

// AvailableSlot represents one timezone-aware bookable slot returned by SearchAvailableSlots.
type AvailableSlot struct {
	StartUTC             time.Time      `json:"start_utc"`
	EndUTC               time.Time      `json:"end_utc"`
	VisitorLocalStart    string         `json:"visitor_local_start"`
	VisitorLocalEnd      string         `json:"visitor_local_end"`
	VisitorDate          string         `json:"visitor_date"`
	VisitorTimeZone      string         `json:"visitor_timezone"`
	HostLocalStart       string         `json:"host_local_start"`
	HostTimeZone         string         `json:"host_timezone"`
	AvailableProviderIDs []string       `json:"available_provider_ids"`
	RemainingSpots       int            `json:"remaining_spots"`
	AllocatedResources   map[string]int `json:"allocated_resources,omitempty"`
}

var precomputedWeekdayKeys = [7][3]string{
	{"0", "sunday", "sun"},
	{"1", "monday", "mon"},
	{"2", "tuesday", "tue"},
	{"3", "wednesday", "wed"},
	{"4", "thursday", "thu"},
	{"5", "friday", "fri"},
	{"6", "saturday", "sat"},
}

func shiftsForProviderDate(p Provider, localDate string, wd time.Weekday) []ShiftInterval {
	if slices.Contains(p.Holidays, localDate) {
		return nil
	}
	for _, ov := range p.DateOverrides {
		if ov.Date == localDate {
			if ov.Unavailable {
				return nil
			}
			return ov.Shifts
		}
	}
	keys := precomputedWeekdayKeys[int(wd)%7]
	for _, k := range keys {
		if shifts, ok := p.WeeklyShifts[k]; ok {
			return shifts
		}
	}
	return nil
}

type providerOccupancy struct {
	busyIntervals []struct {
		startUTC   time.Time
		endUTC     time.Time
		locationID string
		svcID      string
		rawStart   time.Time
		rawEnd     time.Time
		partySize  int
	}
	dayBookings map[string]int // YYYY-MM-DD (in provider TZ) -> count
	dayMinutes  map[string]int // YYYY-MM-DD -> minutes
	weekMinutes map[string]int // YYYY-Www -> minutes
}

func isoWeekKey(t time.Time) string {
	y, w := t.ISOWeek()
	return fmt.Sprintf("%04d-W%02d", y, w)
}

func buildOccupancyIndex(ctx context.Context, st *StateSnapshot, now time.Time, excludeBookingID string, busyProv ExternalBusyProvider, wStart, wEnd time.Time) (map[string]*providerOccupancy, map[string][]TimeInterval) {
	provOcc := make(map[string]*providerOccupancy, len(st.Providers))
	resBusy := make(map[string][]TimeInterval, len(st.Resources))

	getPO := func(pid string) *providerOccupancy {
		po, ok := provOcc[pid]
		if !ok {
			po = &providerOccupancy{
				dayBookings: make(map[string]int),
				dayMinutes:  make(map[string]int),
				weekMinutes: make(map[string]int),
			}
			provOcc[pid] = po
		}
		return po
	}

	recordProviderBlock := func(pid string, rawStart, rawEnd, bufStart, bufEnd time.Time, locID, svcID string, party int, countTowardCaps bool) {
		po := getPO(pid)
		po.busyIntervals = append(po.busyIntervals, struct {
			startUTC   time.Time
			endUTC     time.Time
			locationID string
			svcID      string
			rawStart   time.Time
			rawEnd     time.Time
			partySize  int
		}{
			startUTC:   bufStart,
			endUTC:     bufEnd,
			locationID: locID,
			svcID:      svcID,
			rawStart:   rawStart,
			rawEnd:     rawEnd,
			partySize:  party,
		})
		if countTowardCaps {
			if prv, ok := st.Providers[pid]; ok {
				if pLoc, err := LoadStrictLocation(prv.TimeZone); err == nil {
					lt := rawStart.In(pLoc)
					dk := lt.Format("2006-01-02")
					wk := isoWeekKey(lt)
					mins := int(rawEnd.Sub(rawStart).Minutes())
					po.dayBookings[dk]++
					po.dayMinutes[dk] += mins
					po.weekMinutes[wk] += mins
				}
			}
		}
	}

	for _, appt := range st.Appointments {
		if appt.ID == excludeBookingID || appt.Status == "cancelled" {
			continue
		}
		// Ignore appointments far outside window (+/- 8 days for weekly burnout caps)
		if appt.BufferedEndUTC.Before(wStart.AddDate(0, 0, -8)) || appt.BufferedStartUTC.After(wEnd.AddDate(0, 0, 8)) {
			continue
		}
		for _, pid := range appt.ProviderIDs {
			recordProviderBlock(pid, appt.StartUTC, appt.EndUTC, appt.BufferedStartUTC, appt.BufferedEndUTC, appt.LocationID, appt.ServiceID, max(1, appt.PartySize), true)
		}
		for rid, qty := range appt.AllocatedResources {
			for q := 0; q < qty; q++ {
				resBusy[rid] = append(resBusy[rid], TimeInterval{StartUTC: appt.BufferedStartUTC, EndUTC: appt.BufferedEndUTC})
			}
		}
	}

	for _, h := range st.Holds {
		if h.Kind != "appointment" || h.Status != "active" || !h.ExpiresAtUTC.After(now) {
			continue
		}
		if h.BufferedEndUTC.Before(wStart.AddDate(0, 0, -8)) || h.BufferedStartUTC.After(wEnd.AddDate(0, 0, 8)) {
			continue
		}
		for _, pid := range h.ProviderIDs {
			recordProviderBlock(pid, h.StartUTC, h.EndUTC, h.BufferedStartUTC, h.BufferedEndUTC, h.LocationID, h.ServiceID, max(1, h.PartySize), true)
		}
		for rid, qty := range h.AllocatedResources {
			for q := 0; q < qty; q++ {
				resBusy[rid] = append(resBusy[rid], TimeInterval{StartUTC: h.BufferedStartUTC, EndUTC: h.BufferedEndUTC})
			}
		}
	}

	for _, prv := range st.Providers {
		for _, eb := range prv.ExternalBusy {
			if eb.EndUTC.After(wStart) && eb.StartUTC.Before(wEnd) {
				recordProviderBlock(prv.ID, eb.StartUTC, eb.EndUTC, eb.StartUTC, eb.EndUTC, "", "", 1, false)
			}
		}
		if busyProv != nil {
			if extList, err := busyProv.FetchBusyIntervals(ctx, prv.TenantID, prv.ID, wStart, wEnd); err == nil {
				for _, eb := range extList {
					if eb.EndUTC.After(wStart) && eb.StartUTC.Before(wEnd) {
						recordProviderBlock(prv.ID, eb.StartUTC, eb.EndUTC, eb.StartUTC, eb.EndUTC, "", "", 1, false)
					}
				}
			}
		}
	}

	return provOcc, resBusy
}

func resolveServiceDurationAndPrice(svc Service, requestedDurationMins int, extraIDs []string) (totalDur time.Duration, unitPriceMinor int64, selectedExtras []SelectedExtra) {
	durMins := svc.DurationMins
	price := svc.PriceMinor
	if requestedDurationMins > 0 && len(svc.DurationOptions) > 0 {
		for _, opt := range svc.DurationOptions {
			if opt.DurationMins == requestedDurationMins {
				durMins = opt.DurationMins
				price = opt.PriceMinor
				break
			}
		}
	}
	for _, eid := range extraIDs {
		for _, ex := range svc.Extras {
			if ex.ID == eid {
				durMins += ex.DurationMins
				price += ex.PriceMinor
				selectedExtras = append(selectedExtras, SelectedExtra{
					ExtraID:      ex.ID,
					Name:         ex.Name,
					Quantity:     1,
					DurationMins: ex.DurationMins,
					PriceMinor:   ex.PriceMinor,
				})
				break
			}
		}
	}
	return time.Duration(durMins) * time.Minute, price, selectedExtras
}

type slotSearchMemo struct {
	shiftWindows  map[string][]TimeInterval
	poolResources map[string][]string
	reqPools      []string
}

func isProviderDateUnavailable(p Provider, localDate string) bool {
	if slices.Contains(p.Holidays, localDate) {
		return true
	}
	for _, ov := range p.DateOverrides {
		if ov.Date == localDate && ov.Unavailable {
			return true
		}
	}
	return false
}

func resolveProviderShiftWindows(prv Provider, _ *time.Location, localDate string, sLocal time.Time, effLoc string, memo *slotSearchMemo) []TimeInterval {
	var cacheKey string
	if memo != nil {
		cacheKey = prv.ID + "|" + localDate + "|" + effLoc
		if cached, ok := memo.shiftWindows[cacheKey]; ok {
			return cached
		}
	}
	var windows []TimeInterval
	nextDate := sLocal.AddDate(0, 0, 1).Format("2006-01-02")
	for _, sh := range shiftsForProviderDate(prv, localDate, sLocal.Weekday()) {
		if sh.LocationID != "" && effLoc != "" && sh.LocationID != effLoc {
			continue
		}
		startClk := strings.TrimSpace(sh.StartClock)
		endClk := strings.TrimSpace(sh.EndClock)
		shStart, err1 := ResolveLocalWallTime(localDate, startClk, prv.TimeZone, DSTCompatible)
		if err1 != nil {
			continue
		}
		var shEnd ResolvedWallTime
		var err2 error
		switch {
		case endClk == "24:00" || (endClk == "23:59" && startClk < "23:59"):
			shEnd, err2 = ResolveLocalWallTime(nextDate, "00:00", prv.TimeZone, DSTCompatible)
		case endClk <= startClk:
			shEnd, err2 = ResolveLocalWallTime(nextDate, endClk, prv.TimeZone, DSTCompatible)
		default:
			shEnd, err2 = ResolveLocalWallTime(localDate, endClk, prv.TimeZone, DSTCompatible)
		}
		if err2 == nil && shEnd.UTC.After(shStart.UTC) {
			windows = append(windows, TimeInterval{StartUTC: shStart.UTC, EndUTC: shEnd.UTC})
		}
	}
	if !isProviderDateUnavailable(prv, localDate) {
		prevLocal := sLocal.AddDate(0, 0, -1)
		prevDate := prevLocal.Format("2006-01-02")
		for _, sh := range shiftsForProviderDate(prv, prevDate, prevLocal.Weekday()) {
			if sh.LocationID != "" && effLoc != "" && sh.LocationID != effLoc {
				continue
			}
			startClk := strings.TrimSpace(sh.StartClock)
			endClk := strings.TrimSpace(sh.EndClock)
			if endClk == "" || endClk == "24:00" || endClk == "00:00" || endClk > startClk {
				continue
			}
			shStart, err1 := ResolveLocalWallTime(prevDate, startClk, prv.TimeZone, DSTCompatible)
			shEnd, err2 := ResolveLocalWallTime(localDate, endClk, prv.TimeZone, DSTCompatible)
			if err1 == nil && err2 == nil && shEnd.UTC.After(shStart.UTC) {
				windows = append(windows, TimeInterval{StartUTC: shStart.UTC, EndUTC: shEnd.UTC})
			}
		}
	}
	if memo != nil {
		memo.shiftWindows[cacheKey] = windows
	}
	return windows
}

func checkProviderFreeForSlot(
	st *StateSnapshot,
	prv Provider,
	pLoc *time.Location,
	svc Service,
	locationID string,
	startUTC, endUTC, bufStartUTC, bufEndUTC time.Time,
	partySize int,
	occ *providerOccupancy,
) (free bool, remainingGroupSpots int) {
	return checkProviderFreeForSlotMemo(st, prv, pLoc, svc, locationID, startUTC, endUTC, bufStartUTC, bufEndUTC, partySize, occ, nil)
}

func checkProviderFreeForSlotMemo(
	st *StateSnapshot,
	prv Provider,
	pLoc *time.Location,
	svc Service,
	locationID string,
	startUTC, endUTC, bufStartUTC, bufEndUTC time.Time,
	partySize int,
	occ *providerOccupancy,
	memo *slotSearchMemo,
) (free bool, remainingGroupSpots int) {
	if !prv.Active {
		return false, 0
	}
	if len(prv.ServiceIDs) > 0 && !slices.Contains(prv.ServiceIDs, svc.ID) {
		return false, 0
	}
	effLoc := locationID
	if effLoc != "" && len(prv.LocationIDs) > 0 && !slices.Contains(prv.LocationIDs, effLoc) {
		return false, 0
	}

	// Slot must fit inside one of the provider's working shifts in their local timezone
	sLocal := startUTC.In(pLoc)
	localDate := sLocal.Format("2006-01-02")
	windows := resolveProviderShiftWindows(prv, pLoc, localDate, sLocal, effLoc, memo)
	if len(windows) == 0 {
		return false, 0
	}
	inShift := false
	for _, iv := range windows {
		if !startUTC.Before(iv.StartUTC) && !endUTC.After(iv.EndUTC) {
			inShift = true
			break
		}
	}
	if !inShift {
		return false, 0
	}

	maxGroup := max(1, svc.MaxAttendees)
	existingGroupSeats := 0
	minBreak := time.Duration(prv.BurnoutCaps.MinBreakMins) * time.Minute

	if occ != nil {
		for _, b := range occ.busyIntervals {
			// Seated group class sharing exact same service & [StartUTC, EndUTC):
			if maxGroup > 1 && b.svcID == svc.ID && b.rawStart.Equal(startUTC) && b.rawEnd.Equal(endUTC) && (effLoc == "" || b.locationID == effLoc) {
				existingGroupSeats += b.partySize
				continue
			}
			extraTravel := time.Duration(0)
			if effLoc != "" && b.locationID != "" && effLoc != b.locationID {
				changeover := svc.LocationChangeoverMins
				if locObj, ok := st.Locations[effLoc]; ok && locObj.TravelBufferDefaultMin > changeover {
					changeover = locObj.TravelBufferDefaultMin
				}
				extraTravel = time.Duration(changeover) * time.Minute
			}
			reqStart := bufStartUTC.Add(-minBreak).Add(-extraTravel)
			reqEnd := bufEndUTC.Add(minBreak).Add(extraTravel)
			if reqStart.Before(b.endUTC) && reqEnd.After(b.startUTC) {
				return false, 0
			}
		}

		// Anti-burnout caps (new slot only counts if not joining an already-created group class session)
		if existingGroupSeats == 0 {
			slotMins := int(endUTC.Sub(startUTC).Minutes())
			wk := isoWeekKey(sLocal)
			if prv.BurnoutCaps.MaxBookingsPerDay > 0 && occ.dayBookings[localDate]+1 > prv.BurnoutCaps.MaxBookingsPerDay {
				return false, 0
			}
			if prv.BurnoutCaps.MaxBookedMinutesPerDay > 0 && occ.dayMinutes[localDate]+slotMins > prv.BurnoutCaps.MaxBookedMinutesPerDay {
				return false, 0
			}
			if prv.BurnoutCaps.MaxBookedMinutesPerWk > 0 && occ.weekMinutes[wk]+slotMins > prv.BurnoutCaps.MaxBookedMinutesPerWk {
				return false, 0
			}
		}
	}

	if existingGroupSeats+partySize > maxGroup {
		return false, 0
	}
	return true, maxGroup - existingGroupSeats
}

func allocateConjunctiveResources(
	st *StateSnapshot,
	reqs []ResourceRequirement,
	locationID string,
	bufStartUTC, bufEndUTC time.Time,
	resBusy map[string][]TimeInterval,
) (map[string]int, bool) {
	return allocateConjunctiveResourcesMemo(st, reqs, locationID, bufStartUTC, bufEndUTC, resBusy, nil)
}

func allocateConjunctiveResourcesMemo(
	st *StateSnapshot,
	reqs []ResourceRequirement,
	locationID string,
	bufStartUTC, bufEndUTC time.Time,
	resBusy map[string][]TimeInterval,
	memo *slotSearchMemo,
) (map[string]int, bool) {
	if len(reqs) == 0 {
		return nil, true
	}
	allocated := make(map[string]int, len(reqs))

	var fallbackResIDs []string
	if memo == nil {
		fallbackResIDs = make([]string, 0, len(st.Resources))
		for id := range st.Resources {
			fallbackResIDs = append(fallbackResIDs, id)
		}
		sort.Strings(fallbackResIDs)
	}

	countOverlapping := func(rid string) int {
		used := allocated[rid]
		for _, iv := range resBusy[rid] {
			if bufStartUTC.Before(iv.EndUTC) && bufEndUTC.After(iv.StartUTC) {
				used++
			}
		}
		return used
	}

	for idx, rq := range reqs {
		needed := max(1, rq.Quantity)
		if rq.ResourceID != "" {
			res, ok := st.Resources[rq.ResourceID]
			if !ok || !res.Active || (locationID != "" && res.LocationID != "" && res.LocationID != locationID) {
				return nil, false
			}
			avail := res.Quantity - countOverlapping(res.ID)
			if avail < needed {
				return nil, false
			}
			allocated[res.ID] += needed
			continue
		}
		var pool string
		var candidateIDs []string
		if memo != nil {
			pool = memo.reqPools[idx]
			candidateIDs = memo.poolResources[pool]
		} else {
			pool = slugify(rq.PoolSlug)
			candidateIDs = fallbackResIDs
		}
		rem := needed
		for _, rid := range candidateIDs {
			res := st.Resources[rid]
			if memo == nil && (!res.Active || slugify(res.PoolSlug) != pool) {
				continue
			}
			if locationID != "" && res.LocationID != "" && res.LocationID != locationID {
				continue
			}
			avail := res.Quantity - countOverlapping(res.ID)
			if avail <= 0 {
				continue
			}
			take := min(rem, avail)
			allocated[res.ID] += take
			rem -= take
			if rem == 0 {
				break
			}
		}
		if rem > 0 {
			return nil, false
		}
	}
	return allocated, true
}

func selectRoundRobinProvider(st *StateSnapshot, candidateIDs []string, strategy RoundRobinStrategy, slotStartUTC time.Time, occMap map[string]*providerOccupancy) string {
	if len(candidateIDs) == 0 {
		return ""
	}
	if len(candidateIDs) == 1 {
		return candidateIDs[0]
	}
	sorted := slices.Clone(candidateIDs)
	sort.Slice(sorted, func(i, j int) bool {
		pi := st.Providers[sorted[i]]
		pj := st.Providers[sorted[j]]
		switch strategy {
		case StrategyStrictPriority:
			if pi.Priority != pj.Priority {
				return pi.Priority < pj.Priority
			}
		case StrategyEqualizedHours:
			var mi, mj int
			if l, err := LoadStrictLocation(pi.TimeZone); err == nil && occMap[pi.ID] != nil {
				mi = occMap[pi.ID].weekMinutes[isoWeekKey(slotStartUTC.In(l))]
			}
			if l, err := LoadStrictLocation(pj.TimeZone); err == nil && occMap[pj.ID] != nil {
				mj = occMap[pj.ID].weekMinutes[isoWeekKey(slotStartUTC.In(l))]
			}
			if mi != mj {
				return mi < mj
			}
		case StrategyWeighted:
			wi := max(1, pi.Weight)
			wj := max(1, pj.Weight)
			var bi, bj int
			if occMap[pi.ID] != nil {
				for _, c := range occMap[pi.ID].dayBookings {
					bi += c
				}
			}
			if occMap[pj.ID] != nil {
				for _, c := range occMap[pj.ID].dayBookings {
					bj += c
				}
			}
			ratioI := float64(bi) / float64(wi)
			ratioJ := float64(bj) / float64(wj)
			if math.Abs(ratioI-ratioJ) > 1e-9 {
				return ratioI < ratioJ
			}
		default: // StrategyLeastRecentlyAssigned
			if !pi.LastAssignedAt.Equal(pj.LastAssignedAt) {
				return pi.LastAssignedAt.Before(pj.LastAssignedAt)
			}
		}
		return pi.ID < pj.ID
	})
	return sorted[0]
}

// SearchAvailableSlots computes timezone-accurate bookable slots across 1-on-1, Collective, Round-Robin,
// and Group modes with conjunctive multi-resource verification and anti-burnout enforcement.
func (e *Engine) SearchAvailableSlots(ctx context.Context, q SlotSearchQuery) ([]AvailableSlot, error) {
	st, now, err := e.readState(ctx)
	if err != nil {
		return nil, err
	}
	visitorTZ := strings.TrimSpace(q.VisitorTimeZone)
	if visitorTZ == "" {
		visitorTZ = "UTC"
	}
	visitorLoc, err := LoadStrictLocation(visitorTZ)
	if err != nil {
		return nil, err
	}

	svcID := q.ServiceID
	mode := q.Mode
	provIDs := slices.Clone(q.ProviderIDs)
	locID := q.LocationID

	if q.SchedulingLinkID != "" {
		lnk, ok := st.SchedulingLinks[q.SchedulingLinkID]
		if !ok || !lnk.Active {
			return nil, ErrNotFound
		}
		svcID = lnk.ServiceID
		mode = lnk.Mode
		if len(provIDs) == 0 {
			provIDs = slices.Clone(lnk.ProviderIDs)
		}
		if locID == "" {
			locID = lnk.LocationID
		}
	}

	svc, ok := st.Services[svcID]
	if !ok || !svc.Active {
		return nil, ErrNotFound
	}
	if mode == "" {
		if svc.MaxAttendees > 1 {
			mode = ModeSeatedGroup
		} else {
			mode = ModeOneOnOne
		}
	}
	if len(provIDs) == 0 {
		for id, p := range st.Providers {
			if p.Active && (len(p.ServiceIDs) == 0 || slices.Contains(p.ServiceIDs, svc.ID)) {
				provIDs = append(provIDs, id)
			}
		}
		sort.Strings(provIDs)
	}
	if len(provIDs) == 0 {
		return nil, nil
	}

	party := max(1, q.PartySize)
	dur, _, _ := resolveServiceDurationAndPrice(svc, q.DurationMins, q.ExtraIDs)
	step := time.Duration(max(5, svc.SlotStepMins)) * time.Minute
	beforeBuf := time.Duration(svc.BeforeBufferMins) * time.Minute
	afterBuf := time.Duration(svc.AfterBufferMins) * time.Minute

	wStart := q.WindowStartUTC.UTC()
	if wStart.IsZero() {
		wStart = now
	}
	minStart := now.Add(time.Duration(svc.MinNoticeMins) * time.Minute)
	if wStart.Before(minStart) {
		wStart = minStart
	}
	wEnd := q.WindowEndUTC.UTC()
	if wEnd.IsZero() {
		wEnd = wStart.Add(14 * 24 * time.Hour)
	}
	if svc.MaxHorizonDays > 0 {
		maxEnd := now.Add(time.Duration(svc.MaxHorizonDays) * 24 * time.Hour)
		if wEnd.After(maxEnd) {
			wEnd = maxEnd
		}
	}
	if !wEnd.After(wStart) {
		return nil, nil
	}

	// Align grid start to clean step boundary in UTC
	stepSecs := int64(step.Seconds())
	alignedUnix := ((wStart.Unix() + stepSecs - 1) / stepSecs) * stepSecs
	gridStart := time.Unix(alignedUnix, 0).UTC()

	occMap, resBusy := buildOccupancyIndex(ctx, &st, now, q.ExcludeBookingID, e.busyProvider, gridStart, wEnd)

	provLocs := make(map[string]*time.Location, len(provIDs))
	for _, pid := range provIDs {
		if prv, exists := st.Providers[pid]; exists {
			if l, lErr := LoadStrictLocation(prv.TimeZone); lErr == nil {
				provLocs[pid] = l
			}
		}
	}

	memo := &slotSearchMemo{
		shiftWindows:  make(map[string][]TimeInterval, len(provIDs)*8),
		poolResources: make(map[string][]string),
		reqPools:      make([]string, len(svc.RequiredResources)),
	}
	if len(svc.RequiredResources) > 0 {
		for i, rq := range svc.RequiredResources {
			memo.reqPools[i] = slugify(rq.PoolSlug)
		}
		sortedResIDs := make([]string, 0, len(st.Resources))
		for id, res := range st.Resources {
			if res.Active {
				sortedResIDs = append(sortedResIDs, id)
			}
		}
		sort.Strings(sortedResIDs)
		for _, id := range sortedResIDs {
			p := slugify(st.Resources[id].PoolSlug)
			memo.poolResources[p] = append(memo.poolResources[p], id)
		}
	}

	var slots []AvailableSlot
	for cur := gridStart; !cur.Add(dur).After(wEnd); cur = cur.Add(step) {
		slotEnd := cur.Add(dur)
		bufStart := cur.Add(-beforeBuf)
		bufEnd := slotEnd.Add(afterBuf)

		var freeProvs []string
		minRemSpots := math.MaxInt32

		if mode == ModeCollective {
			allFree := true
			for _, pid := range provIDs {
				prv, exists := st.Providers[pid]
				pLoc := provLocs[pid]
				if !exists || pLoc == nil {
					allFree = false
					break
				}
				okFree, rem := checkProviderFreeForSlotMemo(&st, prv, pLoc, svc, locID, cur, slotEnd, bufStart, bufEnd, party, occMap[pid], memo)
				if !okFree {
					allFree = false
					break
				}
				if rem < minRemSpots {
					minRemSpots = rem
				}
			}
			if !allFree {
				continue
			}
			freeProvs = slices.Clone(provIDs)
		} else {
			maxRemSpots := 0
			for _, pid := range provIDs {
				prv, exists := st.Providers[pid]
				pLoc := provLocs[pid]
				if !exists || pLoc == nil {
					continue
				}
				okFree, rem := checkProviderFreeForSlotMemo(&st, prv, pLoc, svc, locID, cur, slotEnd, bufStart, bufEnd, party, occMap[pid], memo)
				if okFree {
					freeProvs = append(freeProvs, pid)
					if rem > maxRemSpots {
						maxRemSpots = rem
					}
				}
			}
			if len(freeProvs) == 0 {
				continue
			}
			minRemSpots = maxRemSpots
		}

		allocRes, okRes := allocateConjunctiveResourcesMemo(&st, svc.RequiredResources, locID, bufStart, bufEnd, resBusy, memo)
		if !okRes {
			continue
		}

		hostPrv := st.Providers[freeProvs[0]]
		hostLoc := provLocs[freeProvs[0]]
		visStart := cur.In(visitorLoc)
		visEnd := slotEnd.In(visitorLoc)

		slots = append(slots, AvailableSlot{
			StartUTC:             cur,
			EndUTC:               slotEnd,
			VisitorLocalStart:    visStart.Format("15:04"),
			VisitorLocalEnd:      visEnd.Format("15:04"),
			VisitorDate:          visStart.Format("2006-01-02"),
			VisitorTimeZone:      visitorTZ,
			HostLocalStart:       cur.In(hostLoc).Format("15:04"),
			HostTimeZone:         hostPrv.TimeZone,
			AvailableProviderIDs: freeProvs,
			RemainingSpots:       minRemSpots,
			AllocatedResources:   allocRes,
		})
	}
	return slots, nil
}

// ============================================================================
// Bounded-TTL Checkout Holds & Atomic Appointment Confirmation
// ============================================================================

// HoldAppointmentInput specifies parameters for placing an atomic checkout hold on an appointment slot.
type HoldAppointmentInput struct {
	TenantID         string        `json:"tenant_id,omitempty"`
	ServiceID        string        `json:"service_id"`
	SchedulingLinkID string        `json:"scheduling_link_id,omitempty"`
	ProviderIDs      []string      `json:"provider_ids,omitempty"`
	LocationID       string        `json:"location_id,omitempty"`
	StartUTC         time.Time     `json:"start_utc"`
	DurationMins     int           `json:"duration_mins,omitempty"`
	ExtraIDs         []string      `json:"extra_ids,omitempty"`
	ExtraGuests      int           `json:"extra_guests,omitempty"`
	CustomerName     string        `json:"customer_name"`
	CustomerEmail    string        `json:"customer_email"`
	TTL              time.Duration `json:"ttl,omitempty"`
	IdempotencyKey   string        `json:"idempotency_key,omitempty"`
}

func fingerprintJSON(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

func (e *Engine) CreateAppointmentHold(ctx context.Context, in HoldAppointmentInput) (Hold, error) {
	if in.StartUTC.IsZero() {
		return Hold{}, fmt.Errorf("%w: start_utc required", ErrValidation)
	}
	fp := fingerprintJSON(struct {
		Svc   string
		Link  string
		Provs []string
		Loc   string
		Start int64
		Dur   int
		Ext   []string
		Guest int
	}{in.ServiceID, in.SchedulingLinkID, in.ProviderIDs, in.LocationID, in.StartUTC.UTC().Unix(), in.DurationMins, in.ExtraIDs, in.ExtraGuests})

	var created Hold
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if in.IdempotencyKey != "" {
			for _, existing := range st.Holds {
				if existing.IdempotencyKey == in.IdempotencyKey && existing.Kind == "appointment" {
					if existing.RequestFingerprint != fp {
						return ErrIdempotencyConflict
					}
					if existing.Status == "active" && existing.ExpiresAtUTC.After(now) {
						created = existing
						return nil
					}
				}
			}
		}

		svcID := in.ServiceID
		mode := ModeOneOnOne
		rrStrat := StrategyLeastRecentlyAssigned
		provIDs := slices.Clone(in.ProviderIDs)
		locID := in.LocationID

		if in.SchedulingLinkID != "" {
			lnk, ok := st.SchedulingLinks[in.SchedulingLinkID]
			if !ok || !lnk.Active {
				return ErrNotFound
			}
			svcID = lnk.ServiceID
			mode = lnk.Mode
			if lnk.RoundRobinStrategy != "" {
				rrStrat = lnk.RoundRobinStrategy
			}
			if len(provIDs) == 0 {
				provIDs = slices.Clone(lnk.ProviderIDs)
			}
			if locID == "" {
				locID = lnk.LocationID
			}
		}

		svc, ok := st.Services[svcID]
		if !ok || !svc.Active {
			return ErrNotFound
		}
		if in.ExtraGuests < 0 || (svc.MaxExtraGuests > 0 && in.ExtraGuests > svc.MaxExtraGuests) {
			return fmt.Errorf("%w: extra_guests exceeds service limit", ErrValidation)
		}
		party := 1 + in.ExtraGuests
		if svc.MaxAttendees > 1 && in.SchedulingLinkID == "" {
			mode = ModeSeatedGroup
		}
		if len(provIDs) == 0 {
			for id, p := range st.Providers {
				if p.Active && (len(p.ServiceIDs) == 0 || slices.Contains(p.ServiceIDs, svc.ID)) {
					provIDs = append(provIDs, id)
				}
			}
			sort.Strings(provIDs)
		}
		if len(provIDs) == 0 {
			return ErrSlotUnavailable
		}

		dur, _, _ := resolveServiceDurationAndPrice(svc, in.DurationMins, in.ExtraIDs)
		startUTC := in.StartUTC.UTC()
		endUTC := startUTC.Add(dur)
		bufStart := startUTC.Add(-time.Duration(svc.BeforeBufferMins) * time.Minute)
		bufEnd := endUTC.Add(time.Duration(svc.AfterBufferMins) * time.Minute)

		if startUTC.Before(now.Add(time.Duration(svc.MinNoticeMins) * time.Minute)) {
			return ErrNoticeCutoff
		}

		occMap, resBusy := buildOccupancyIndex(ctx, st, now, "", e.busyProvider, bufStart, bufEnd)

		var assignedProvs []string
		if mode == ModeCollective {
			for _, pid := range provIDs {
				prv, exists := st.Providers[pid]
				if !exists {
					return ErrSlotUnavailable
				}
				pLoc, lErr := LoadStrictLocation(prv.TimeZone)
				if lErr != nil {
					return lErr
				}
				if free, _ := checkProviderFreeForSlot(st, prv, pLoc, svc, locID, startUTC, endUTC, bufStart, bufEnd, party, occMap[pid]); !free {
					return ErrSlotUnavailable
				}
			}
			assignedProvs = slices.Clone(provIDs)
		} else {
			var freeCandidates []string
			for _, pid := range provIDs {
				prv, exists := st.Providers[pid]
				if !exists {
					continue
				}
				pLoc, lErr := LoadStrictLocation(prv.TimeZone)
				if lErr != nil {
					continue
				}
				if free, _ := checkProviderFreeForSlot(st, prv, pLoc, svc, locID, startUTC, endUTC, bufStart, bufEnd, party, occMap[pid]); free {
					freeCandidates = append(freeCandidates, pid)
				}
			}
			if len(freeCandidates) == 0 {
				return ErrSlotUnavailable
			}
			if mode == ModeRoundRobin {
				chosen := selectRoundRobinProvider(st, freeCandidates, rrStrat, startUTC, occMap)
				assignedProvs = []string{chosen}
			} else {
				assignedProvs = []string{freeCandidates[0]}
			}
		}

		allocRes, okRes := allocateConjunctiveResources(st, svc.RequiredResources, locID, bufStart, bufEnd, resBusy)
		if !okRes {
			return ErrSlotUnavailable
		}

		ttl := in.TTL
		if ttl <= 0 {
			ttl = e.holdTTL
		}
		created = Hold{
			ID:                 newID("hld"),
			TenantID:           in.TenantID,
			Kind:               "appointment",
			Status:             "active",
			IdempotencyKey:     in.IdempotencyKey,
			RequestFingerprint: fp,
			CustomerName:       strings.TrimSpace(in.CustomerName),
			CustomerEmail:      strings.ToLower(strings.TrimSpace(in.CustomerEmail)),
			ServiceID:          svc.ID,
			SchedulingLinkID:   in.SchedulingLinkID,
			LocationID:         locID,
			ProviderIDs:        assignedProvs,
			AllocatedResources: allocRes,
			PartySize:          party,
			StartUTC:           startUTC,
			EndUTC:             endUTC,
			BufferedStartUTC:   bufStart,
			BufferedEndUTC:     bufEnd,
			CreatedAtUTC:       now,
			ExpiresAtUTC:       now.Add(ttl),
		}
		st.Holds[created.ID] = created
		return nil
	})
	return created, err
}

// ConfirmAppointmentInput finalizes an Appointment (either converting an active HoldID or atomically reserving directly).
type ConfirmAppointmentInput struct {
	TenantID          string         `json:"tenant_id,omitempty"`
	HoldID            string         `json:"hold_id,omitempty"`
	ServiceID         string         `json:"service_id,omitempty"`
	SchedulingLinkID  string         `json:"scheduling_link_id,omitempty"`
	ProviderIDs       []string       `json:"provider_ids,omitempty"`
	LocationID        string         `json:"location_id,omitempty"`
	StartUTC          time.Time      `json:"start_utc"`
	DurationMins      int            `json:"duration_mins,omitempty"`
	ExtraIDs          []string       `json:"extra_ids,omitempty"`
	ExtraGuests       int            `json:"extra_guests,omitempty"`
	CustomerName      string         `json:"customer_name"`
	CustomerEmail     string         `json:"customer_email"`
	CustomerPhone     string         `json:"customer_phone,omitempty"`
	CustomerTimeZone  string         `json:"customer_timezone"`
	IntakeAnswers     map[string]any `json:"intake_answers,omitempty"`
	PromoCode         string         `json:"promo_code,omitempty"`
	PackagePassCode   string         `json:"package_pass_code,omitempty"`
	PaymentID         string         `json:"payment_id,omitempty"`
	PaidMinor         int64          `json:"paid_minor,omitempty"`
	PaymentAuthorized bool           `json:"payment_authorized,omitempty"`
	VirtualRoomURL    string         `json:"virtual_room_url,omitempty"`
	IdempotencyKey    string         `json:"idempotency_key,omitempty"`
}

func computeDepositMinor(svc Service, totalMinor int64) int64 {
	if totalMinor <= 0 {
		return 0
	}
	switch strings.ToLower(strings.TrimSpace(svc.DepositType)) {
	case "fixed":
		return min(totalMinor, max(0, svc.DepositValue))
	case "percent":
		val := svc.DepositValue
		if val <= 100 {
			return (totalMinor * val) / 100
		}
		return (totalMinor * val) / 10000
	default:
		if svc.PaymentMode == "deposit" {
			return totalMinor / 2
		}
		return totalMinor
	}
}

func applyPromoDiscountLocked(st *StateSnapshot, rawCode, eventID, tierID, currency string, subtotalMinor int64, now time.Time, incrementUse bool) (int64, error) {
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	if code == "" || subtotalMinor <= 0 {
		return 0, nil
	}
	for id, pc := range st.PromoCodes {
		if pc.Code != code {
			continue
		}
		if !pc.Active {
			return 0, ErrPromoInvalid
		}
		if pc.ValidFromUTC != nil && now.Before(*pc.ValidFromUTC) {
			return 0, ErrPromoInvalid
		}
		if pc.ValidUntilUTC != nil && now.After(*pc.ValidUntilUTC) {
			return 0, ErrPromoInvalid
		}
		if pc.MaxUses > 0 && pc.UsedCount >= pc.MaxUses {
			return 0, ErrPromoInvalid
		}
		if len(pc.AllowedEventIDs) > 0 && eventID != "" && !slices.Contains(pc.AllowedEventIDs, eventID) {
			return 0, ErrPromoInvalid
		}
		if len(pc.AllowedTierIDs) > 0 && tierID != "" && !slices.Contains(pc.AllowedTierIDs, tierID) {
			return 0, ErrPromoInvalid
		}
		if pc.Currency != "" && currency != "" && !strings.EqualFold(pc.Currency, currency) {
			return 0, ErrPromoInvalid
		}
		var disc int64
		if pc.DiscountType == "fixed_minor" {
			disc = min(subtotalMinor, pc.DiscountValue)
		} else {
			bps := pc.DiscountValue
			if bps <= 100 {
				bps *= 100
			}
			disc = min(subtotalMinor, (subtotalMinor*bps)/10000)
		}
		if incrementUse {
			pc.UsedCount++
			st.PromoCodes[id] = pc
		}
		return disc, nil
	}
	return 0, ErrPromoInvalid
}

func paymentIDAlreadyUsedInSnapshot(st *StateSnapshot, paymentID string) bool {
	pid := strings.TrimSpace(paymentID)
	if pid == "" || st == nil {
		return false
	}
	for _, a := range st.Appointments {
		if a.PaymentID == pid {
			return true
		}
	}
	for _, o := range st.TicketOrders {
		if o.PaymentID == pid {
			return true
		}
	}
	return false
}

func (e *Engine) ConfirmAppointment(ctx context.Context, in ConfirmAppointmentInput) (Appointment, error) {
	custTZ := strings.TrimSpace(in.CustomerTimeZone)
	if custTZ == "" {
		custTZ = "UTC"
	}
	if _, err := LoadStrictLocation(custTZ); err != nil {
		return Appointment{}, err
	}
	if strings.TrimSpace(in.CustomerEmail) == "" || strings.TrimSpace(in.CustomerName) == "" {
		return Appointment{}, fmt.Errorf("%w: customer_name and customer_email are required", ErrValidation)
	}

	// If no HoldID was provided, place an ephemeral hold first inside the same engine call?
	// Even better: do it atomically inside a single mutate() transaction so zero window exists between hold & confirm!
	var confirmed Appointment
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if in.IdempotencyKey != "" {
			for _, ex := range st.Appointments {
				if ex.IdempotencyKey == in.IdempotencyKey {
					confirmed = ex
					return nil
				}
			}
		}
		if paymentIDAlreadyUsedInSnapshot(st, in.PaymentID) {
			return fmt.Errorf("%w: payment_id %q already consumed by another booking or order", ErrValidation, in.PaymentID)
		}

		var svc Service
		var assignedProvs []string
		var allocRes map[string]int
		var startUTC, endUTC, bufStart, bufEnd time.Time
		var locID, linkID string
		var party int
		var selectedExtras []SelectedExtra
		var unitPrice int64

		if in.HoldID != "" {
			h, ok := st.Holds[in.HoldID]
			if !ok {
				return ErrHoldExpired
			}
			if h.Status == "converted" && h.ConvertedEntityID != "" {
				if existingAppt, hasEx := st.Appointments[h.ConvertedEntityID]; hasEx && (in.IdempotencyKey != "" && existingAppt.IdempotencyKey == in.IdempotencyKey) {
					confirmed = existingAppt
					return nil
				}
				return ErrHoldExpired
			}
			if h.Status != "active" || !h.ExpiresAtUTC.After(now) {
				return ErrHoldExpired
			}
			s, okSvc := st.Services[h.ServiceID]
			if !okSvc {
				return ErrNotFound
			}
			svc = s
			_, unitPrice, selectedExtras = resolveServiceDurationAndPrice(svc, in.DurationMins, in.ExtraIDs)
			assignedProvs = slices.Clone(h.ProviderIDs)
			allocRes = h.AllocatedResources
			startUTC, endUTC = h.StartUTC, h.EndUTC
			bufStart, bufEnd = h.BufferedStartUTC, h.BufferedEndUTC
			locID, linkID = h.LocationID, h.SchedulingLinkID
			party = max(1, h.PartySize)
			h.Status = "converted"
			st.Holds[h.ID] = h
		} else {
			svcID := in.ServiceID
			mode := ModeOneOnOne
			rrStrat := StrategyLeastRecentlyAssigned
			provIDs := slices.Clone(in.ProviderIDs)
			locID = in.LocationID
			linkID = in.SchedulingLinkID

			if linkID != "" {
				lnk, okLnk := st.SchedulingLinks[linkID]
				if !okLnk || !lnk.Active {
					return ErrNotFound
				}
				svcID = lnk.ServiceID
				mode = lnk.Mode
				if lnk.RoundRobinStrategy != "" {
					rrStrat = lnk.RoundRobinStrategy
				}
				if len(provIDs) == 0 {
					provIDs = slices.Clone(lnk.ProviderIDs)
				}
				if locID == "" {
					locID = lnk.LocationID
				}
			}
			s, okSvc := st.Services[svcID]
			if !okSvc || !s.Active {
				return ErrNotFound
			}
			svc = s
			party = 1 + max(0, in.ExtraGuests)
			if svc.MaxAttendees > 1 && linkID == "" {
				mode = ModeSeatedGroup
			}
			if len(provIDs) == 0 {
				for id, p := range st.Providers {
					if p.Active && (len(p.ServiceIDs) == 0 || slices.Contains(p.ServiceIDs, svc.ID)) {
						provIDs = append(provIDs, id)
					}
				}
				sort.Strings(provIDs)
			}
			dur, up, selEx := resolveServiceDurationAndPrice(svc, in.DurationMins, in.ExtraIDs)
			unitPrice, selectedExtras = up, selEx
			startUTC = in.StartUTC.UTC()
			endUTC = startUTC.Add(dur)
			bufStart = startUTC.Add(-time.Duration(svc.BeforeBufferMins) * time.Minute)
			bufEnd = endUTC.Add(time.Duration(svc.AfterBufferMins) * time.Minute)

			if startUTC.Before(now.Add(time.Duration(svc.MinNoticeMins) * time.Minute)) {
				return ErrNoticeCutoff
			}
			occMap, resBusy := buildOccupancyIndex(ctx, st, now, "", e.busyProvider, bufStart, bufEnd)
			if mode == ModeCollective {
				for _, pid := range provIDs {
					prv, exists := st.Providers[pid]
					if !exists {
						return ErrSlotUnavailable
					}
					pLoc, lErr := LoadStrictLocation(prv.TimeZone)
					if lErr != nil {
						return lErr
					}
					if free, _ := checkProviderFreeForSlot(st, prv, pLoc, svc, locID, startUTC, endUTC, bufStart, bufEnd, party, occMap[pid]); !free {
						return ErrSlotUnavailable
					}
				}
				assignedProvs = slices.Clone(provIDs)
			} else {
				var freeCands []string
				for _, pid := range provIDs {
					prv, exists := st.Providers[pid]
					if !exists {
						continue
					}
					pLoc, lErr := LoadStrictLocation(prv.TimeZone)
					if lErr != nil {
						continue
					}
					if free, _ := checkProviderFreeForSlot(st, prv, pLoc, svc, locID, startUTC, endUTC, bufStart, bufEnd, party, occMap[pid]); free {
						freeCands = append(freeCands, pid)
					}
				}
				if len(freeCands) == 0 {
					return ErrSlotUnavailable
				}
				if mode == ModeRoundRobin {
					assignedProvs = []string{selectRoundRobinProvider(st, freeCands, rrStrat, startUTC, occMap)}
				} else {
					assignedProvs = []string{freeCands[0]}
				}
			}
			ar, okRes := allocateConjunctiveResources(st, svc.RequiredResources, locID, bufStart, bufEnd, resBusy)
			if !okRes {
				return ErrSlotUnavailable
			}
			allocRes = ar
		}

		subtotal := unitPrice * int64(party)
		disc, err := applyPromoDiscountLocked(st, in.PromoCode, "", "", svc.Currency, subtotal, now, true)
		if err != nil {
			return err
		}
		total := max(0, subtotal-disc)
		depositDue := computeDepositMinor(svc, total)

		apptID := newID("apt")
		var passID string
		payStatus := "not_required"
		status := "confirmed"
		paidMinor := in.PaidMinor

		// Multi-appointment Package Pass redemption
		if strings.TrimSpace(in.PackagePassCode) != "" {
			wantCode := strings.ToUpper(strings.TrimSpace(in.PackagePassCode))
			var matchedPass *CustomerPackagePass
			for _, ps := range st.PackagePasses {
				if strings.EqualFold(ps.Code, wantCode) || ps.ID == strings.TrimSpace(in.PackagePassCode) {
					cp := ps
					matchedPass = &cp
					break
				}
			}
			if matchedPass == nil || matchedPass.RemainingSessions < 1 || !matchedPass.ExpiresAtUTC.After(now) {
				return ErrPackageInvalid
			}
			pkg, hasPkg := st.Packages[matchedPass.PackageID]
			if hasPkg && len(pkg.ServiceIDs) > 0 && !slices.Contains(pkg.ServiceIDs, svc.ID) {
				return ErrPackageInvalid
			}
			matchedPass.RemainingSessions--
			matchedPass.Ledger = append(matchedPass.Ledger, PackageRedemptionEntry{
				TimestampUTC:  now,
				Delta:         -1,
				AppointmentID: apptID,
				Note:          "Redeemed for appointment",
			})
			st.PackagePasses[matchedPass.ID] = *matchedPass
			passID = matchedPass.ID
			total = 0
			depositDue = 0
			paidMinor = 0
			payStatus = "paid"
		} else if total > 0 {
			switch svc.PaymentMode {
			case "on_site":
				payStatus = "unpaid"
				status = "confirmed"
			case "auth_hold":
				if in.PaymentAuthorized || paidMinor >= depositDue {
					payStatus = "authorized"
					status = "confirmed"
				} else {
					payStatus = "unpaid"
					status = "pending_payment"
				}
			case "deposit":
				if paidMinor >= total {
					payStatus = "paid"
				} else if paidMinor >= depositDue && depositDue > 0 {
					payStatus = "deposit_paid"
				} else {
					payStatus = "unpaid"
					status = "pending_payment"
				}
			default: // full_prepay
				if paidMinor >= total {
					payStatus = "paid"
				} else {
					payStatus = "unpaid"
					status = "pending_payment"
				}
			}
		}

		hostTZ := "UTC"
		for _, pid := range assignedProvs {
			if p, okP := st.Providers[pid]; okP {
				if hostTZ == "UTC" && p.TimeZone != "" {
					hostTZ = p.TimeZone
				}
				p.LastAssignedAt = now
				st.Providers[pid] = p
			}
		}

		qrTok, _ := SignToken(e.secret, SignedTokenClaims{
			Kind:       "appointment",
			ID:         apptID,
			TenantID:   in.TenantID,
			IssuedUnix: now.Unix(),
		})
		portalTok, _ := SignToken(e.secret, SignedTokenClaims{
			Kind:        "booking_portal",
			ID:          apptID,
			TenantID:    in.TenantID,
			IssuedUnix:  now.Unix(),
			ExpiresUnix: endUTC.Add(90 * 24 * time.Hour).Unix(),
		})

		confirmed = Appointment{
			ID:                  apptID,
			Reference:           newRefCode("APT"),
			TenantID:            in.TenantID,
			ServiceID:           svc.ID,
			SchedulingLinkID:    linkID,
			LocationID:          locID,
			ProviderIDs:         assignedProvs,
			AllocatedResources:  allocRes,
			Status:              status,
			StartUTC:            startUTC,
			EndUTC:              endUTC,
			BufferedStartUTC:    bufStart,
			BufferedEndUTC:      bufEnd,
			HostTimeZone:        hostTZ,
			CustomerTimeZone:    custTZ,
			CustomerName:        strings.TrimSpace(in.CustomerName),
			CustomerEmail:       strings.ToLower(strings.TrimSpace(in.CustomerEmail)),
			CustomerPhone:       strings.TrimSpace(in.CustomerPhone),
			ExtraGuests:         max(0, party-1),
			PartySize:           party,
			SelectedExtras:      selectedExtras,
			IntakeAnswers:       in.IntakeAnswers,
			Currency:            svc.Currency,
			SubtotalMinor:       subtotal,
			DiscountMinor:       disc,
			TotalMinor:          total,
			DepositDueMinor:     depositDue,
			PaidMinor:           paidMinor,
			BalanceDueMinor:     max(0, total-paidMinor),
			PaymentStatus:       payStatus,
			PaymentID:           in.PaymentID,
			PackagePassID:       passID,
			VirtualRoomURL:      in.VirtualRoomURL,
			QRToken:             qrTok,
			CustomerPortalToken: portalTok,
			Sequence:            0,
			IdempotencyKey:      in.IdempotencyKey,
			CreatedAtUTC:        now,
			UpdatedAtUTC:        now,
		}
		st.Appointments[confirmed.ID] = confirmed
		if in.HoldID != "" {
			if h, ok := st.Holds[in.HoldID]; ok {
				h.ConvertedEntityID = confirmed.ID
				st.Holds[in.HoldID] = h
			}
		}
		return nil
	})
	return confirmed, err
}

// ComputeCancellationRefund evaluates a time-tiered CancellationPolicy for paidMinor when cancelled at now before startUTC.
func ComputeCancellationRefund(policy CancellationPolicy, paidMinor int64, startUTC, now time.Time) (refundMinor int64, feeMinor int64, allowed bool) {
	minsRemaining := startUTC.Sub(now).Minutes()
	if policy.MinCancelNoticeMins > 0 && minsRemaining < float64(policy.MinCancelNoticeMins) {
		return 0, paidMinor, false
	}
	if paidMinor <= 0 {
		return 0, 0, true
	}
	if len(policy.Tiers) == 0 {
		if minsRemaining > 0 {
			return paidMinor, 0, true
		}
		return 0, paidMinor, true
	}
	tiers := slices.Clone(policy.Tiers)
	sort.Slice(tiers, func(i, j int) bool {
		return tiers[i].MinHoursBefore > tiers[j].MinHoursBefore
	})
	hoursRemaining := minsRemaining / 60.0
	for _, tr := range tiers {
		if hoursRemaining >= tr.MinHoursBefore {
			bps := max(0, min(10000, tr.RefundBPS))
			grossRefund := (paidMinor * int64(bps)) / 10000
			netRefund := max(0, grossRefund-tr.FeeMinor)
			return netRefund, paidMinor - netRefund, true
		}
	}
	return 0, paidMinor, true
}

// RescheduleAppointment moves an existing appointment to a new StartUTC while enforcing notice cutoffs,
// conjunctive multi-resource availability, and incrementing RFC 5545 SEQUENCE.
func (e *Engine) RescheduleAppointment(ctx context.Context, appointmentID string, newStartUTC time.Time) (Appointment, error) {
	var updated Appointment
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		appt, ok := st.Appointments[appointmentID]
		if !ok {
			return ErrNotFound
		}
		if appt.Status == "cancelled" {
			return fmt.Errorf("%w: cannot reschedule cancelled appointment", ErrValidation)
		}
		svc, okSvc := st.Services[appt.ServiceID]
		if !okSvc {
			return ErrNotFound
		}
		if svc.CancellationPolicy.MinRescheduleNoticeMins > 0 {
			if appt.StartUTC.Sub(now) < time.Duration(svc.CancellationPolicy.MinRescheduleNoticeMins)*time.Minute {
				return ErrNoticeCutoff
			}
		}
		dur := appt.EndUTC.Sub(appt.StartUTC)
		targetStart := newStartUTC.UTC()
		targetEnd := targetStart.Add(dur)
		bufStart := targetStart.Add(-time.Duration(svc.BeforeBufferMins) * time.Minute)
		bufEnd := targetEnd.Add(time.Duration(svc.AfterBufferMins) * time.Minute)

		if targetStart.Before(now.Add(time.Duration(svc.MinNoticeMins) * time.Minute)) {
			return ErrNoticeCutoff
		}

		occMap, resBusy := buildOccupancyIndex(ctx, st, now, appt.ID, e.busyProvider, bufStart, bufEnd)
		for _, pid := range appt.ProviderIDs {
			prv, exists := st.Providers[pid]
			if !exists {
				return ErrSlotUnavailable
			}
			pLoc, lErr := LoadStrictLocation(prv.TimeZone)
			if lErr != nil {
				return lErr
			}
			if free, _ := checkProviderFreeForSlot(st, prv, pLoc, svc, appt.LocationID, targetStart, targetEnd, bufStart, bufEnd, appt.PartySize, occMap[pid]); !free {
				return ErrSlotUnavailable
			}
		}
		allocRes, okRes := allocateConjunctiveResources(st, svc.RequiredResources, appt.LocationID, bufStart, bufEnd, resBusy)
		if !okRes {
			return ErrSlotUnavailable
		}

		oldSlotStart := appt.StartUTC
		appt.StartUTC = targetStart
		appt.EndUTC = targetEnd
		appt.BufferedStartUTC = bufStart
		appt.BufferedEndUTC = bufEnd
		appt.AllocatedResources = allocRes
		appt.Sequence++
		appt.UpdatedAtUTC = now
		st.Appointments[appt.ID] = appt
		updated = appt

		// Promote any waitlisted invitee waiting on the vacated oldSlotStart!
		e.promoteAppointmentWaitlistOnState(st, appt.ServiceID, oldSlotStart, now)
		return nil
	})
	return updated, err
}

// CancelAppointmentResult summarizes an appointment cancellation, policy refund, and waitlist promotion.
type CancelAppointmentResult struct {
	Appointment      Appointment    `json:"appointment"`
	RefundMinor      int64          `json:"refund_minor"`
	FeeMinor         int64          `json:"fee_minor"`
	PackageRestored  bool           `json:"package_restored,omitempty"`
	PromotedWaitlist *WaitlistEntry `json:"promoted_waitlist,omitempty"`
}

func (e *Engine) CancelAppointment(ctx context.Context, appointmentID string) (CancelAppointmentResult, error) {
	var res CancelAppointmentResult
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		appt, ok := st.Appointments[appointmentID]
		if !ok {
			return ErrNotFound
		}
		if appt.Status == "cancelled" {
			res.Appointment = appt
			return nil
		}
		svc := st.Services[appt.ServiceID]
		refund, fee, allowed := ComputeCancellationRefund(svc.CancellationPolicy, appt.PaidMinor, appt.StartUTC, now)
		if !allowed {
			return ErrNoticeCutoff
		}

		appt.Status = "cancelled"
		appt.CancelledAtUTC = &now
		appt.RefundedMinor = refund
		if refund > 0 {
			if refund >= appt.PaidMinor {
				appt.PaymentStatus = "refunded"
			} else {
				appt.PaymentStatus = "partially_refunded"
			}
		}
		appt.Sequence++
		appt.UpdatedAtUTC = now
		st.Appointments[appt.ID] = appt

		// Restore package credit if applicable
		if appt.PackagePassID != "" {
			if pass, hasPass := st.PackagePasses[appt.PackagePassID]; hasPass {
				pass.RemainingSessions++
				pass.Ledger = append(pass.Ledger, PackageRedemptionEntry{
					TimestampUTC:  now,
					Delta:         1,
					AppointmentID: appt.ID,
					Note:          "Restored upon cancellation",
				})
				st.PackagePasses[pass.ID] = pass
				res.PackageRestored = true
			}
		}

		promoted := e.promoteAppointmentWaitlistOnState(st, appt.ServiceID, appt.StartUTC, now)
		res = CancelAppointmentResult{
			Appointment:      appt,
			RefundMinor:      refund,
			FeeMinor:         fee,
			PackageRestored:  res.PackageRestored,
			PromotedWaitlist: promoted,
		}
		return nil
	})
	return res, err
}

// ============================================================================
// Smart Routing Forms & Group Meeting Polls ("Find a Time")
// ============================================================================

// RoutingDecision describes the destination matched by EvaluateRoutingForm.
type RoutingDecision struct {
	MatchedRuleID string `json:"matched_rule_id,omitempty"`
	TargetKind    string `json:"target_kind"`
	TargetRef     string `json:"target_ref"`
}

func (e *Engine) EvaluateRoutingForm(ctx context.Context, formSlugOrID string, answers map[string]string) (RoutingDecision, error) {
	st, _, err := e.readState(ctx)
	if err != nil {
		return RoutingDecision{}, err
	}
	var found *RoutingForm
	for _, rf := range st.RoutingForms {
		if rf.ID == formSlugOrID || rf.Slug == slugify(formSlugOrID) {
			cp := rf
			found = &cp
			break
		}
	}
	if found == nil || !found.Active {
		return RoutingDecision{}, ErrNotFound
	}
	for _, q := range found.Questions {
		if q.Required && strings.TrimSpace(answers[q.Name]) == "" {
			return RoutingDecision{}, fmt.Errorf("%w: required routing field %q is empty", ErrValidation, q.Name)
		}
	}
	for _, rule := range found.Rules {
		allMatch := true
		for _, cond := range rule.Conditions {
			got := strings.TrimSpace(answers[cond.Field])
			want := strings.TrimSpace(cond.Value)
			switch strings.ToLower(strings.TrimSpace(cond.Operator)) {
			case "", "==":
				if !strings.EqualFold(got, want) {
					allMatch = false
				}
			case "!=":
				if strings.EqualFold(got, want) {
					allMatch = false
				}
			case "contains":
				if !strings.Contains(strings.ToLower(got), strings.ToLower(want)) {
					allMatch = false
				}
			case "in":
				hit := false
				for _, item := range strings.Split(want, ",") {
					if strings.EqualFold(got, strings.TrimSpace(item)) {
						hit = true
						break
					}
				}
				if !hit {
					allMatch = false
				}
			case ">=":
				gf, err1 := strconv.ParseFloat(got, 64)
				wf, err2 := strconv.ParseFloat(want, 64)
				if err1 != nil || err2 != nil || gf < wf {
					allMatch = false
				}
			case "<=":
				gf, err1 := strconv.ParseFloat(got, 64)
				wf, err2 := strconv.ParseFloat(want, 64)
				if err1 != nil || err2 != nil || gf > wf {
					allMatch = false
				}
			}
			if !allMatch {
				break
			}
		}
		if allMatch {
			return RoutingDecision{
				MatchedRuleID: rule.ID,
				TargetKind:    rule.TargetKind,
				TargetRef:     rule.TargetRef,
			}, nil
		}
	}
	return RoutingDecision{
		TargetKind: found.FallbackTargetKind,
		TargetRef:  found.FallbackTargetRef,
	}, nil
}

func (e *Engine) CreateMeetingPoll(ctx context.Context, poll MeetingPoll) (MeetingPoll, error) {
	if strings.TrimSpace(poll.Title) == "" || len(poll.CandidateSlots) == 0 {
		return MeetingPoll{}, fmt.Errorf("%w: meeting poll requires title and candidate_slots", ErrValidation)
	}
	if poll.TimeZone == "" {
		poll.TimeZone = "UTC"
	}
	if _, err := LoadStrictLocation(poll.TimeZone); err != nil {
		return MeetingPoll{}, err
	}
	if poll.ID == "" {
		poll.ID = newID("pol")
	}
	if poll.Slug == "" {
		poll.Slug = slugify(poll.Title) + "-" + poll.ID[len(poll.ID)-4:]
	}
	if poll.Status == "" {
		poll.Status = "open"
	}
	for i := range poll.CandidateSlots {
		if poll.CandidateSlots[i].SlotID == "" {
			poll.CandidateSlots[i].SlotID = fmt.Sprintf("slot_%d", i+1)
		}
		poll.CandidateSlots[i].StartUTC = poll.CandidateSlots[i].StartUTC.UTC()
		poll.CandidateSlots[i].EndUTC = poll.CandidateSlots[i].EndUTC.UTC()
	}
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		poll.CreatedAt = now
		st.MeetingPolls[poll.ID] = poll
		return nil
	})
	return poll, err
}

func (e *Engine) VoteMeetingPoll(ctx context.Context, pollIDOrSlug string, vote PollParticipantVote) (MeetingPoll, error) {
	if strings.TrimSpace(vote.VoterEmail) == "" {
		return MeetingPoll{}, fmt.Errorf("%w: voter_email required", ErrValidation)
	}
	if vote.TimeZone == "" {
		vote.TimeZone = "UTC"
	}
	if _, err := LoadStrictLocation(vote.TimeZone); err != nil {
		return MeetingPoll{}, err
	}
	var updated MeetingPoll
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		var targetID string
		for id, pl := range st.MeetingPolls {
			if id == pollIDOrSlug || pl.Slug == pollIDOrSlug {
				targetID = id
				break
			}
		}
		if targetID == "" {
			return ErrNotFound
		}
		pl := st.MeetingPolls[targetID]
		if pl.Status != "open" {
			return fmt.Errorf("%w: poll is %s", ErrValidation, pl.Status)
		}
		vote.VoterEmail = strings.ToLower(strings.TrimSpace(vote.VoterEmail))
		vote.VotedAtUTC = now
		replaced := false
		for i, existing := range pl.Votes {
			if existing.VoterEmail == vote.VoterEmail {
				pl.Votes[i] = vote
				replaced = true
				break
			}
		}
		if !replaced {
			pl.Votes = append(pl.Votes, vote)
		}
		st.MeetingPolls[targetID] = pl
		updated = pl
		return nil
	})
	return updated, err
}

// FinalizeMeetingPoll selects winningSlotID (or the highest-scoring candidate slot when empty),
// marks the poll finalized, and generates a confirmed Appointment + RFC 5545 METHOD:REQUEST .ics invite!
func (e *Engine) FinalizeMeetingPoll(ctx context.Context, pollIDOrSlug, winningSlotID string) (MeetingPoll, []byte, error) {
	var finalized MeetingPoll
	var icsInvite []byte
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		var targetID string
		for id, pl := range st.MeetingPolls {
			if id == pollIDOrSlug || pl.Slug == pollIDOrSlug {
				targetID = id
				break
			}
		}
		if targetID == "" {
			return ErrNotFound
		}
		pl := st.MeetingPolls[targetID]
		if len(pl.CandidateSlots) == 0 {
			return ErrNotFound
		}

		chosenSlot := pl.CandidateSlots[0]
		if winningSlotID != "" {
			found := false
			for _, cs := range pl.CandidateSlots {
				if cs.SlotID == winningSlotID {
					chosenSlot = cs
					found = true
					break
				}
			}
			if !found {
				return ErrNotFound
			}
		} else {
			bestScore := -1
			for _, cs := range pl.CandidateSlots {
				score := 0
				for _, v := range pl.Votes {
					switch strings.ToLower(v.Preferences[cs.SlotID]) {
					case "preferred":
						score += 2
					case "available", "yes":
						score += 1
					}
				}
				if score > bestScore {
					bestScore = score
					chosenSlot = cs
				}
			}
		}

		pl.Status = "finalized"
		pl.WinningSlotID = chosenSlot.SlotID

		var attendees []ICSAttendee
		for _, v := range pl.Votes {
			ps := "TENTATIVE"
			if v.Preferences[chosenSlot.SlotID] == "preferred" || v.Preferences[chosenSlot.SlotID] == "available" {
				ps = "ACCEPTED"
			}
			attendees = append(attendees, ICSAttendee{
				Name:     v.VoterName,
				Email:    v.VoterEmail,
				Role:     "REQ-PARTICIPANT",
				PartStat: ps,
				RSVP:     true,
			})
		}

		if pl.OrganizerProviderID != "" && pl.ServiceID != "" {
			apptID := newID("apt")
			firstGuestEmail := pl.OrganizerEmail
			firstGuestName := pl.OrganizerName
			if len(pl.Votes) > 0 {
				firstGuestEmail = pl.Votes[0].VoterEmail
				firstGuestName = pl.Votes[0].VoterName
			}
			st.Appointments[apptID] = Appointment{
				ID:               apptID,
				Reference:        newRefCode("APT"),
				TenantID:         pl.TenantID,
				ServiceID:        pl.ServiceID,
				ProviderIDs:      []string{pl.OrganizerProviderID},
				Status:           "confirmed",
				StartUTC:         chosenSlot.StartUTC,
				EndUTC:           chosenSlot.EndUTC,
				BufferedStartUTC: chosenSlot.StartUTC,
				BufferedEndUTC:   chosenSlot.EndUTC,
				HostTimeZone:     pl.TimeZone,
				CustomerTimeZone: pl.TimeZone,
				CustomerName:     firstGuestName,
				CustomerEmail:    firstGuestEmail,
				PartySize:        max(1, len(pl.Votes)),
				Currency:         "USD",
				PaymentStatus:    "not_required",
				CreatedAtUTC:     now,
				UpdatedAtUTC:     now,
			}
			pl.FinalAppointmentID = apptID
		}

		st.MeetingPolls[targetID] = pl
		finalized = pl

		icsInvite = SerializeICS(ICSCalendar{
			Method:   ICSMethodRequest,
			CalName:  pl.Title,
			TimeZone: pl.TimeZone,
			Events: []ICSEvent{
				{
					UID:            pl.ID + "@rawgo.booking",
					Sequence:       0,
					DTStamp:        now,
					StartUTC:       chosenSlot.StartUTC,
					EndUTC:         chosenSlot.EndUTC,
					TimeZone:       pl.TimeZone,
					Summary:        pl.Title,
					Description:    pl.Description,
					Status:         "CONFIRMED",
					OrganizerName:  pl.OrganizerName,
					OrganizerEmail: pl.OrganizerEmail,
					Attendees:      attendees,
					Alarms:         []ICSAlarm{{TriggerBefore: 15 * time.Minute, Description: "Upcoming: " + pl.Title}},
				},
			},
		})
		return nil
	})
	return finalized, icsInvite, err
}

// ============================================================================
// Pillar C — Event Ticketing, Shared Fire-Code Pools, RSVPs, SVG Seating, Waitlists & Check-In
// ============================================================================

// EventOccurrenceAvailability summarizes live ticket & seat availability for one event occurrence.
type EventOccurrenceAvailability struct {
	EventID              string          `json:"event_id"`
	OccurrenceKey        string          `json:"occurrence_key"`
	TotalFireCodeCap     int             `json:"total_fire_code_cap"`
	TotalCommitted       int             `json:"total_committed"`
	TotalRemaining       int             `json:"total_remaining"` // -1 when unbounded
	TierRemaining        map[string]int  `json:"tier_remaining"`
	TierActive           map[string]bool `json:"tier_active"`
	HeldSeats            []string        `json:"held_seats,omitempty"`
	SoldSeats            []string        `json:"sold_seats,omitempty"`
	RSVPGoingCount       int             `json:"rsvp_going_count"`
	WaitlistWaitingCount int             `json:"waitlist_waiting_count"`
}

func computeEventOccurrenceStatsLocked(st *StateSnapshot, ev Event, occurrenceKey string, now time.Time) (
	tierSoldUnits map[string]int,
	tierHeldUnits map[string]int,
	poolCommittedSeats map[string]int,
	totalCommittedSeats int,
	heldSeatSet map[string]bool,
	soldSeatSet map[string]bool,
	rsvpGoing int,
) {
	tierSoldUnits = make(map[string]int, len(ev.TicketTiers))
	tierHeldUnits = make(map[string]int, len(ev.TicketTiers))
	poolCommittedSeats = make(map[string]int, len(ev.SharedPools))
	heldSeatSet = make(map[string]bool)
	soldSeatSet = make(map[string]bool)

	tierByID := make(map[string]TicketTier, len(ev.TicketTiers))
	for _, t := range ev.TicketTiers {
		tierByID[t.ID] = t
	}

	// Count issued non-cancelled tickets (each TicketIssued represents 1 attendee seat; for BundleSize>1, BundleSize tickets are issued)
	tierTicketCount := make(map[string]int)
	for _, tkt := range st.Tickets {
		if tkt.EventID != ev.ID || (occurrenceKey != "" && tkt.OccurrenceKey != "" && tkt.OccurrenceKey != occurrenceKey) {
			continue
		}
		if tkt.Status == "cancelled" {
			continue
		}
		tierTicketCount[tkt.TierID]++
		totalCommittedSeats++
		if tr, ok := tierByID[tkt.TierID]; ok && tr.SharedPoolID != "" {
			poolCommittedSeats[tr.SharedPoolID]++
		}
		if tkt.SeatID != "" {
			soldSeatSet[tkt.SeatID] = true
		}
	}
	for tid, seats := range tierTicketCount {
		bSize := 1
		if tr, ok := tierByID[tid]; ok && tr.BundleSize > 1 {
			bSize = tr.BundleSize
		}
		tierSoldUnits[tid] = (seats + bSize - 1) / bSize
	}

	// Count active checkout & waitlist-offer holds
	for _, h := range st.Holds {
		if (h.Kind != "event_ticket" && h.Kind != "waitlist_offer") || h.Status != "active" || !h.ExpiresAtUTC.After(now) {
			continue
		}
		if h.EventID != ev.ID || (occurrenceKey != "" && h.OccurrenceKey != "" && h.OccurrenceKey != occurrenceKey) {
			continue
		}
		for tid, qty := range h.TierQuantities {
			tierHeldUnits[tid] += qty
			bSize := 1
			if tr, ok := tierByID[tid]; ok && tr.BundleSize > 1 {
				bSize = tr.BundleSize
			}
			seats := qty * bSize
			totalCommittedSeats += seats
			if tr, ok := tierByID[tid]; ok && tr.SharedPoolID != "" {
				poolCommittedSeats[tr.SharedPoolID] += seats
			}
		}
		for _, sid := range h.SeatIDs {
			heldSeatSet[sid] = true
		}
	}

	for _, rv := range st.RSVPs {
		if rv.EventID == ev.ID && (occurrenceKey == "" || rv.OccurrenceKey == "" || rv.OccurrenceKey == occurrenceKey) && rv.Response == "going" {
			rsvpGoing += max(1, rv.PartySize)
		}
	}
	return
}

func isTierCurrentlyActive(ev Event, tr TicketTier, tierSoldUnits, tierHeldUnits map[string]int, now time.Time) bool {
	if !tr.Active {
		return false
	}
	if tr.SaleStartUTC != nil && now.Before(*tr.SaleStartUTC) {
		return false
	}
	if tr.SaleEndUTC != nil && now.After(*tr.SaleEndUTC) {
		return false
	}
	if tr.ActivateAfterTierSold != "" {
		for _, pre := range ev.TicketTiers {
			if pre.ID == tr.ActivateAfterTierSold || pre.Slug == tr.ActivateAfterTierSold {
				soldOut := pre.MaxQuantity > 0 && (tierSoldUnits[pre.ID]+tierHeldUnits[pre.ID]) >= pre.MaxQuantity
				saleEnded := pre.SaleEndUTC != nil && now.After(*pre.SaleEndUTC)
				if !soldOut && !saleEnded {
					return false
				}
				break
			}
		}
	}
	return true
}

func effectiveEventFireCodeCap(st *StateSnapshot, ev Event, occurrenceKey string) int {
	capVal := ev.TotalCapacity
	if ev.Series.Overrides != nil {
		if ov, ok := ev.Series.Overrides[occurrenceKey]; ok && ov.CapacityOverride > 0 {
			capVal = ov.CapacityOverride
		}
	}
	if ev.VenueID != "" {
		if ven, ok := st.Venues[ev.VenueID]; ok && ven.FireCodeCapacity > 0 {
			if capVal == 0 || ven.FireCodeCapacity < capVal {
				capVal = ven.FireCodeCapacity
			}
		}
	}
	return capVal
}

func (e *Engine) GetEventAvailability(ctx context.Context, eventID, occurrenceKey string) (EventOccurrenceAvailability, error) {
	st, now, err := e.readState(ctx)
	if err != nil {
		return EventOccurrenceAvailability{}, err
	}
	ev, ok := st.Events[eventID]
	if !ok {
		return EventOccurrenceAvailability{}, ErrNotFound
	}
	return buildEventAvailabilitySnapshot(&st, ev, occurrenceKey, now), nil
}

func buildEventAvailabilitySnapshot(st *StateSnapshot, ev Event, occurrenceKey string, now time.Time) EventOccurrenceAvailability {
	soldU, heldU, poolSeats, totalSeats, heldSet, soldSet, rsvpGoing := computeEventOccurrenceStatsLocked(st, ev, occurrenceKey, now)
	fireCap := effectiveEventFireCodeCap(st, ev, occurrenceKey)

	poolCapMap := make(map[string]int, len(ev.SharedPools))
	for _, sp := range ev.SharedPools {
		poolCapMap[sp.ID] = sp.Capacity
	}

	tierRem := make(map[string]int, len(ev.TicketTiers))
	tierAct := make(map[string]bool, len(ev.TicketTiers))
	for _, tr := range ev.TicketTiers {
		tierAct[tr.ID] = isTierCurrentlyActive(ev, tr, soldU, heldU, now)
		bSize := max(1, tr.BundleSize)
		rem := math.MaxInt32
		if tr.MaxQuantity > 0 {
			r := tr.MaxQuantity - (soldU[tr.ID] + heldU[tr.ID])
			rem = min(rem, max(0, r))
		}
		if tr.SharedPoolID != "" && poolCapMap[tr.SharedPoolID] > 0 {
			rSeats := poolCapMap[tr.SharedPoolID] - poolSeats[tr.SharedPoolID]
			rem = min(rem, max(0, rSeats/bSize))
		}
		if fireCap > 0 {
			rGlobal := fireCap - totalSeats
			rem = min(rem, max(0, rGlobal/bSize))
		}
		if rem == math.MaxInt32 {
			tierRem[tr.ID] = -1
		} else {
			tierRem[tr.ID] = rem
		}
	}

	var heldSeats, soldSeats []string
	for s := range heldSet {
		heldSeats = append(heldSeats, s)
	}
	for s := range soldSet {
		soldSeats = append(soldSeats, s)
	}
	sort.Strings(heldSeats)
	sort.Strings(soldSeats)

	waitingCount := 0
	for _, w := range st.Waitlist {
		if w.EventID == ev.ID && (occurrenceKey == "" || w.OccurrenceKey == occurrenceKey) && w.Status == "waiting" {
			waitingCount += max(1, w.Quantity)
		}
	}

	globalRem := -1
	if fireCap > 0 {
		globalRem = max(0, fireCap-totalSeats)
	}
	return EventOccurrenceAvailability{
		EventID:              ev.ID,
		OccurrenceKey:        occurrenceKey,
		TotalFireCodeCap:     fireCap,
		TotalCommitted:       totalSeats,
		TotalRemaining:       globalRem,
		TierRemaining:        tierRem,
		TierActive:           tierAct,
		HeldSeats:            heldSeats,
		SoldSeats:            soldSeats,
		RSVPGoingCount:       rsvpGoing,
		WaitlistWaitingCount: waitingCount,
	}
}

// HoldEventTicketsInput locks ticket quantities and optional reserved SVG SeatIDs for checkout.
type HoldEventTicketsInput struct {
	TenantID       string         `json:"tenant_id,omitempty"`
	EventID        string         `json:"event_id"`
	OccurrenceKey  string         `json:"occurrence_key"`
	TierQuantities map[string]int `json:"tier_quantities"`
	SeatIDs        []string       `json:"seat_ids,omitempty"`
	CustomerName   string         `json:"customer_name"`
	CustomerEmail  string         `json:"customer_email"`
	TTL            time.Duration  `json:"ttl,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
}

func validateEventTicketAllocationLocked(
	st *StateSnapshot,
	ev Event,
	occurrenceKey string,
	tierQuantities map[string]int,
	seatIDs []string,
	now time.Time,
	ignoreInactiveForWaitlist bool,
) error {
	if len(tierQuantities) == 0 {
		return fmt.Errorf("%w: at least one ticket tier quantity required", ErrValidation)
	}
	soldU, heldU, poolSeats, totalSeats, heldSet, soldSet, _ := computeEventOccurrenceStatsLocked(st, ev, occurrenceKey, now)
	fireCap := effectiveEventFireCodeCap(st, ev, occurrenceKey)
	poolCapMap := make(map[string]int, len(ev.SharedPools))
	for _, sp := range ev.SharedPools {
		poolCapMap[sp.ID] = sp.Capacity
	}
	tierByID := make(map[string]TicketTier, len(ev.TicketTiers))
	for _, t := range ev.TicketTiers {
		tierByID[t.ID] = t
	}

	addedPoolSeats := make(map[string]int)
	addedTotalSeats := 0
	requiredSeatCount := 0

	for tid, qty := range tierQuantities {
		if qty <= 0 {
			return fmt.Errorf("%w: ticket quantity must be positive", ErrValidation)
		}
		tr, ok := tierByID[tid]
		if !ok {
			return ErrNotFound
		}
		if !ignoreInactiveForWaitlist && !isTierCurrentlyActive(ev, tr, soldU, heldU, now) {
			return ErrCapacityExhausted
		}
		if tr.MaxPerOrder > 0 && qty > tr.MaxPerOrder {
			return fmt.Errorf("%w: exceeds max_per_order (%d)", ErrValidation, tr.MaxPerOrder)
		}
		if tr.MaxQuantity > 0 && soldU[tid]+heldU[tid]+qty > tr.MaxQuantity {
			return ErrCapacityExhausted
		}
		seats := qty * max(1, tr.BundleSize)
		addedTotalSeats += seats
		if tr.SharedPoolID != "" {
			addedPoolSeats[tr.SharedPoolID] += seats
		}
		if tr.RequiresSeatSelection {
			requiredSeatCount += seats
		}
	}

	for pid, addS := range addedPoolSeats {
		if capVal := poolCapMap[pid]; capVal > 0 && poolSeats[pid]+addS > capVal {
			return ErrCapacityExhausted
		}
	}
	if fireCap > 0 && totalSeats+addedTotalSeats > fireCap {
		return ErrCapacityExhausted
	}

	if requiredSeatCount > 0 && !ignoreInactiveForWaitlist && len(seatIDs) != requiredSeatCount {
		return fmt.Errorf("%w: expected %d seat_ids, got %d", ErrValidation, requiredSeatCount, len(seatIDs))
	}
	if len(seatIDs) > 0 {
		var validVenueSeats map[string]SeatSpec
		if ev.VenueID != "" {
			if ven, ok := st.Venues[ev.VenueID]; ok && ven.SeatingMap != nil {
				validVenueSeats = make(map[string]SeatSpec, len(ven.SeatingMap.Seats))
				for _, s := range ven.SeatingMap.Seats {
					validVenueSeats[s.ID] = s
				}
			}
		}
		seenSeat := make(map[string]bool, len(seatIDs))
		for _, sid := range seatIDs {
			sid = strings.TrimSpace(sid)
			if sid == "" || seenSeat[sid] {
				return ErrSeatUnavailable
			}
			seenSeat[sid] = true
			if validVenueSeats != nil {
				if _, exists := validVenueSeats[sid]; !exists {
					return ErrSeatUnavailable
				}
			}
			if soldSet[sid] || heldSet[sid] {
				return ErrSeatUnavailable
			}
		}
	}
	return nil
}

func (e *Engine) HoldEventTickets(ctx context.Context, in HoldEventTicketsInput) (Hold, error) {
	fp := fingerprintJSON(struct {
		Ev    string
		Occ   string
		Tiers map[string]int
		Seats []string
	}{in.EventID, in.OccurrenceKey, in.TierQuantities, in.SeatIDs})

	var created Hold
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if in.IdempotencyKey != "" {
			for _, ex := range st.Holds {
				if ex.IdempotencyKey == in.IdempotencyKey && ex.Kind == "event_ticket" {
					if ex.RequestFingerprint != fp {
						return ErrIdempotencyConflict
					}
					if ex.Status == "active" && ex.ExpiresAtUTC.After(now) {
						created = ex
						return nil
					}
				}
			}
		}
		ev, ok := st.Events[in.EventID]
		if !ok || ev.Status == "cancelled" {
			return ErrNotFound
		}
		if err := validateEventTicketAllocationLocked(st, ev, in.OccurrenceKey, in.TierQuantities, in.SeatIDs, now, false); err != nil {
			return err
		}
		ttl := in.TTL
		if ttl <= 0 {
			ttl = e.holdTTL
		}
		qtyCopy := make(map[string]int, len(in.TierQuantities))
		for k, v := range in.TierQuantities {
			qtyCopy[k] = v
		}
		created = Hold{
			ID:                 newID("hld"),
			TenantID:           in.TenantID,
			Kind:               "event_ticket",
			Status:             "active",
			IdempotencyKey:     in.IdempotencyKey,
			RequestFingerprint: fp,
			CustomerName:       strings.TrimSpace(in.CustomerName),
			CustomerEmail:      strings.ToLower(strings.TrimSpace(in.CustomerEmail)),
			EventID:            ev.ID,
			OccurrenceKey:      in.OccurrenceKey,
			TierQuantities:     qtyCopy,
			SeatIDs:            slices.Clone(in.SeatIDs),
			CreatedAtUTC:       now,
			ExpiresAtUTC:       now.Add(ttl),
		}
		st.Holds[created.ID] = created
		return nil
	})
	return created, err
}

// ConfirmTicketOrderInput finalizes an Event Ticket Order (from a HoldID, WaitlistClaimToken, or direct atomic allocation)
// and issues cryptographic HMAC-SHA256 TicketIssued records.
type ConfirmTicketOrderInput struct {
	TenantID           string         `json:"tenant_id,omitempty"`
	HoldID             string         `json:"hold_id,omitempty"`
	WaitlistClaimToken string         `json:"waitlist_claim_token,omitempty"`
	EventID            string         `json:"event_id,omitempty"`
	OccurrenceKey      string         `json:"occurrence_key,omitempty"`
	TierQuantities     map[string]int `json:"tier_quantities,omitempty"`
	SeatIDs            []string       `json:"seat_ids,omitempty"`
	BuyerName          string         `json:"buyer_name"`
	BuyerEmail         string         `json:"buyer_email"`
	BuyerTimeZone      string         `json:"buyer_timezone"`
	PromoCode          string         `json:"promo_code,omitempty"`
	IntakeAnswers      map[string]any `json:"intake_answers,omitempty"`
	PaymentID          string         `json:"payment_id,omitempty"`
	PaidMinor          int64          `json:"paid_minor,omitempty"`
	IdempotencyKey     string         `json:"idempotency_key,omitempty"`
}

func (e *Engine) ConfirmTicketOrder(ctx context.Context, in ConfirmTicketOrderInput) (TicketOrder, []TicketIssued, error) {
	if strings.TrimSpace(in.BuyerName) == "" || strings.TrimSpace(in.BuyerEmail) == "" {
		return TicketOrder{}, nil, fmt.Errorf("%w: buyer_name and buyer_email required", ErrValidation)
	}
	buyerTZ := strings.TrimSpace(in.BuyerTimeZone)
	if buyerTZ == "" {
		buyerTZ = "UTC"
	}
	if _, err := LoadStrictLocation(buyerTZ); err != nil {
		return TicketOrder{}, nil, err
	}

	var order TicketOrder
	var issued []TicketIssued
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		if in.IdempotencyKey != "" {
			for _, ex := range st.TicketOrders {
				if ex.IdempotencyKey == in.IdempotencyKey {
					order = ex
					for _, tid := range ex.TicketIDs {
						if t, ok := st.Tickets[tid]; ok {
							issued = append(issued, t)
						}
					}
					return nil
				}
			}
		}
		if paymentIDAlreadyUsedInSnapshot(st, in.PaymentID) {
			return fmt.Errorf("%w: payment_id %q already consumed by another booking or order", ErrValidation, in.PaymentID)
		}

		holdID := in.HoldID
		var waitlistID string
		if strings.TrimSpace(in.WaitlistClaimToken) != "" {
			claims, vErr := VerifyToken(e.secret, in.WaitlistClaimToken, "waitlist_claim", now)
			if vErr != nil {
				return vErr
			}
			waitlistID = claims.ID
			holdID = claims.HoldID
		}

		var ev Event
		var occKey string
		var tierQtys map[string]int
		var seatIDs []string

		if holdID != "" {
			h, ok := st.Holds[holdID]
			if !ok || h.Status != "active" || !h.ExpiresAtUTC.After(now) {
				return ErrHoldExpired
			}
			evObj, okEv := st.Events[h.EventID]
			if !okEv {
				return ErrNotFound
			}
			ev = evObj
			occKey = h.OccurrenceKey
			tierQtys = h.TierQuantities
			seatIDs = slices.Clone(h.SeatIDs)
			hadLockedSeats := len(seatIDs) > 0
			if !hadLockedSeats && len(in.SeatIDs) > 0 {
				seatIDs = slices.Clone(in.SeatIDs)
			}
			if !hadLockedSeats {
				reqSeats := 0
				for _, t := range ev.TicketTiers {
					if q := tierQtys[t.ID]; q > 0 && t.RequiresSeatSelection {
						reqSeats += q * max(1, t.BundleSize)
					}
				}
				if reqSeats > 0 && len(seatIDs) != reqSeats {
					return fmt.Errorf("%w: expected %d seat_ids, got %d", ErrValidation, reqSeats, len(seatIDs))
				}
				if len(seatIDs) > 0 {
					_, _, _, _, heldSet, soldSet, _ := computeEventOccurrenceStatsLocked(st, ev, occKey, now)
					var validVenueSeats map[string]SeatSpec
					if ev.VenueID != "" {
						if ven, okV := st.Venues[ev.VenueID]; okV && ven.SeatingMap != nil {
							validVenueSeats = make(map[string]SeatSpec, len(ven.SeatingMap.Seats))
							for _, s := range ven.SeatingMap.Seats {
								validVenueSeats[s.ID] = s
							}
						}
					}
					seenSeat := make(map[string]bool, len(seatIDs))
					for _, sid := range seatIDs {
						sid = strings.TrimSpace(sid)
						if sid == "" || seenSeat[sid] || soldSet[sid] || heldSet[sid] {
							return ErrSeatUnavailable
						}
						if validVenueSeats != nil {
							if _, exists := validVenueSeats[sid]; !exists {
								return ErrSeatUnavailable
							}
						}
						seenSeat[sid] = true
					}
				}
			}
			h.Status = "converted"
			st.Holds[h.ID] = h
			if waitlistID != "" {
				if wl, hasWL := st.Waitlist[waitlistID]; hasWL {
					wl.Status = "claimed"
					st.Waitlist[waitlistID] = wl
				}
			}
		} else {
			evObj, okEv := st.Events[in.EventID]
			if !okEv || evObj.Status == "cancelled" {
				return ErrNotFound
			}
			if err := validateEventTicketAllocationLocked(st, evObj, in.OccurrenceKey, in.TierQuantities, in.SeatIDs, now, false); err != nil {
				return err
			}
			ev = evObj
			occKey = in.OccurrenceKey
			tierQtys = in.TierQuantities
			seatIDs = slices.Clone(in.SeatIDs)
		}

		tierByID := make(map[string]TicketTier, len(ev.TicketTiers))
		for _, t := range ev.TicketTiers {
			tierByID[t.ID] = t
		}

		var subtotal int64
		currency := "USD"
		var firstTierID string
		sortedTiers := make([]string, 0, len(tierQtys))
		for tid := range tierQtys {
			sortedTiers = append(sortedTiers, tid)
		}
		sort.Strings(sortedTiers)
		for _, tid := range sortedTiers {
			tr := tierByID[tid]
			if firstTierID == "" {
				firstTierID = tid
				if tr.Currency != "" {
					currency = tr.Currency
				}
			}
			subtotal += tr.PriceMinor * int64(tierQtys[tid])
		}

		disc, err := applyPromoDiscountLocked(st, in.PromoCode, ev.ID, firstTierID, currency, subtotal, now, true)
		if err != nil {
			return err
		}
		total := max(0, subtotal-disc)

		// Authoritative payment gate: paid ticket orders only confirm & activate valid tickets when paidMinor >= total!
		orderStatus := "confirmed"
		payStatus := "not_required"
		ticketInitStatus := "valid"
		if total > 0 {
			if in.PaidMinor >= total {
				payStatus = "paid"
			} else {
				orderStatus = "pending_payment"
				payStatus = "unpaid"
				ticketInitStatus = "pending_payment"
			}
		}

		orderID := newID("ord")
		seatCursor := 0
		var ticketIDs []string

		for _, tid := range sortedTiers {
			tr := tierByID[tid]
			totalAttendees := tierQtys[tid] * max(1, tr.BundleSize)
			for i := 0; i < totalAttendees; i++ {
				tktID := newID("tkt")
				var seat string
				if seatCursor < len(seatIDs) {
					seat = seatIDs[seatCursor]
					seatCursor++
				}
				qrTok, _ := SignToken(e.secret, SignedTokenClaims{
					Kind:          "ticket",
					ID:            tktID,
					EventID:       ev.ID,
					OccurrenceKey: occKey,
					TenantID:      in.TenantID,
					IssuedUnix:    now.Unix(),
				})
				tkt := TicketIssued{
					ID:            tktID,
					Code:          newRefCode("TKT"),
					TenantID:      in.TenantID,
					OrderID:       orderID,
					EventID:       ev.ID,
					OccurrenceKey: occKey,
					TierID:        tr.ID,
					TierName:      tr.Name,
					SeatID:        seat,
					AttendeeName:  strings.TrimSpace(in.BuyerName),
					AttendeeEmail: strings.ToLower(strings.TrimSpace(in.BuyerEmail)),
					Status:        ticketInitStatus,
					QRToken:       qrTok,
					CreatedAtUTC:  now,
				}
				st.Tickets[tkt.ID] = tkt
				ticketIDs = append(ticketIDs, tkt.ID)
				issued = append(issued, tkt)
			}
		}

		portalTok, _ := SignToken(e.secret, SignedTokenClaims{
			Kind:        "order_portal",
			ID:          orderID,
			EventID:     ev.ID,
			TenantID:    in.TenantID,
			IssuedUnix:  now.Unix(),
			ExpiresUnix: now.Add(365 * 24 * time.Hour).Unix(),
		})

		order = TicketOrder{
			ID:                  orderID,
			Reference:           newRefCode("ORD"),
			TenantID:            in.TenantID,
			EventID:             ev.ID,
			OccurrenceKey:       occKey,
			Status:              orderStatus,
			BuyerName:           strings.TrimSpace(in.BuyerName),
			BuyerEmail:          strings.ToLower(strings.TrimSpace(in.BuyerEmail)),
			BuyerTimeZone:       buyerTZ,
			PromoCode:           strings.ToUpper(strings.TrimSpace(in.PromoCode)),
			Currency:            currency,
			SubtotalMinor:       subtotal,
			DiscountMinor:       disc,
			TotalMinor:          total,
			PaidMinor:           in.PaidMinor,
			PaymentStatus:       payStatus,
			PaymentID:           in.PaymentID,
			TicketIDs:           ticketIDs,
			IntakeAnswers:       in.IntakeAnswers,
			CustomerPortalToken: portalTok,
			IdempotencyKey:      in.IdempotencyKey,
			CreatedAtUTC:        now,
			UpdatedAtUTC:        now,
		}
		st.TicketOrders[order.ID] = order
		if holdID != "" {
			if h, ok := st.Holds[holdID]; ok {
				h.ConvertedEntityID = order.ID
				st.Holds[holdID] = h
			}
		}
		return nil
	})
	return order, issued, err
}

// CancelTicketOrder cancels an order, computes policy refunds, invalidates QR tickets, and promotes the waitlist!
func (e *Engine) CancelTicketOrder(ctx context.Context, orderID string, eventStartUTC time.Time) (TicketOrder, int64, *WaitlistEntry, error) {
	var updated TicketOrder
	var refund int64
	var promoted *WaitlistEntry
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		ord, ok := st.TicketOrders[orderID]
		if !ok {
			return ErrNotFound
		}
		if ord.Status == "cancelled" || ord.Status == "refunded" {
			updated = ord
			return nil
		}
		ev := st.Events[ord.EventID]
		effStart := eventStartUTC
		if effStart.IsZero() && ord.OccurrenceKey != "" {
			if t, _, pErr := parseICSDateTimeValue(ord.OccurrenceKey, time.UTC); pErr == nil {
				effStart = t.UTC()
			}
		}
		if effStart.IsZero() {
			effStart = now.Add(48 * time.Hour)
		}
		refAmt, _, allowed := ComputeCancellationRefund(ev.CancellationPolicy, ord.PaidMinor, effStart, now)
		if !allowed {
			return ErrNoticeCutoff
		}
		refund = refAmt
		ord.Status = "cancelled"
		ord.RefundedMinor = refund
		if refund > 0 {
			if refund >= ord.PaidMinor {
				ord.PaymentStatus = "refunded"
			} else {
				ord.PaymentStatus = "partially_refunded"
			}
		}
		ord.UpdatedAtUTC = now
		st.TicketOrders[ord.ID] = ord

		var freedTierID string
		for _, tid := range ord.TicketIDs {
			if tkt, hasT := st.Tickets[tid]; hasT {
				if freedTierID == "" {
					freedTierID = tkt.TierID
				}
				tkt.Status = "cancelled"
				st.Tickets[tid] = tkt
			}
		}
		updated = ord
		promoted = e.promoteEventWaitlistOnState(st, ord.EventID, ord.OccurrenceKey, freedTierID, now)
		return nil
	})
	return updated, refund, promoted, err
}

// TransferTicket updates the attendee name/email on an issued ticket and rotates its HMAC QR token so the old QR cannot be used.
func (e *Engine) TransferTicket(ctx context.Context, ticketID, newAttendeeName, newAttendeeEmail string) (TicketIssued, error) {
	if strings.TrimSpace(newAttendeeName) == "" || strings.TrimSpace(newAttendeeEmail) == "" {
		return TicketIssued{}, fmt.Errorf("%w: attendee name and email required", ErrValidation)
	}
	var updated TicketIssued
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		tkt, ok := st.Tickets[ticketID]
		if !ok {
			return ErrNotFound
		}
		if tkt.Status != "valid" {
			return fmt.Errorf("%w: only un-scanned valid tickets can be transferred (status=%s)", ErrValidation, tkt.Status)
		}
		newQR, _ := SignToken(e.secret, SignedTokenClaims{
			Kind:          "ticket",
			ID:            tkt.ID,
			EventID:       tkt.EventID,
			OccurrenceKey: tkt.OccurrenceKey,
			TenantID:      tkt.TenantID,
			Nonce:         newID("nce"),
			IssuedUnix:    now.Unix(),
		})
		tkt.AttendeeName = strings.TrimSpace(newAttendeeName)
		tkt.AttendeeEmail = strings.ToLower(strings.TrimSpace(newAttendeeEmail))
		tkt.QRToken = newQR
		st.Tickets[tkt.ID] = tkt
		updated = tkt
		return nil
	})
	return updated, err
}

// SubmitRSVP creates or updates a Free RSVP ("going" | "maybe" | "declined") enforcing RSVPCapacity.
func (e *Engine) SubmitRSVP(ctx context.Context, rsvp RSVPResponse) (RSVPResponse, *WaitlistEntry, error) {
	respNorm := strings.ToLower(strings.TrimSpace(rsvp.Response))
	if respNorm != "going" && respNorm != "maybe" && respNorm != "declined" {
		return RSVPResponse{}, nil, fmt.Errorf("%w: RSVP response must be going, maybe, or declined", ErrValidation)
	}
	if strings.TrimSpace(rsvp.AttendeeEmail) == "" || strings.TrimSpace(rsvp.AttendeeName) == "" {
		return RSVPResponse{}, nil, fmt.Errorf("%w: attendee_name and attendee_email required", ErrValidation)
	}
	var saved RSVPResponse
	var promoted *WaitlistEntry
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		ev, ok := st.Events[rsvp.EventID]
		if !ok || !ev.RSVPEnabled {
			return ErrNotFound
		}
		emailNorm := strings.ToLower(strings.TrimSpace(rsvp.AttendeeEmail))
		var existingID string
		var prevGoingSeats int
		goingTotal := 0
		for id, ex := range st.RSVPs {
			if ex.EventID == ev.ID && ex.OccurrenceKey == rsvp.OccurrenceKey {
				if ex.AttendeeEmail == emailNorm {
					existingID = id
					if ex.Response == "going" {
						prevGoingSeats = max(1, ex.PartySize)
					}
				} else if ex.Response == "going" {
					goingTotal += max(1, ex.PartySize)
				}
			}
		}

		party := 0
		if respNorm == "going" {
			party = 1 + max(0, rsvp.Guests)
			if ev.RSVPCapacity > 0 && goingTotal+party > ev.RSVPCapacity {
				return ErrCapacityExhausted
			}
		}

		if existingID == "" {
			existingID = newID("rsv")
			rsvp.CreatedAtUTC = now
		} else {
			rsvp.CreatedAtUTC = st.RSVPs[existingID].CreatedAtUTC
		}
		rsvp.ID = existingID
		rsvp.AttendeeEmail = emailNorm
		rsvp.AttendeeName = strings.TrimSpace(rsvp.AttendeeName)
		rsvp.Response = respNorm
		rsvp.PartySize = party
		rsvp.UpdatedAtUTC = now
		if respNorm == "going" {
			rsvp.QRToken, _ = SignToken(e.secret, SignedTokenClaims{
				Kind:          "rsvp",
				ID:            rsvp.ID,
				EventID:       ev.ID,
				OccurrenceKey: rsvp.OccurrenceKey,
				TenantID:      rsvp.TenantID,
				IssuedUnix:    now.Unix(),
			})
		}
		st.RSVPs[rsvp.ID] = rsvp
		saved = rsvp

		if prevGoingSeats > 0 && respNorm != "going" {
			promoted = e.promoteEventWaitlistOnState(st, ev.ID, rsvp.OccurrenceKey, "", now)
		}
		return nil
	})
	return saved, promoted, err
}

// RegisterAttendeeSession adds a conference session to an attendee's Personal Schedule while enforcing Session RoomCapacity & overlap checks.
func (e *Engine) RegisterAttendeeSession(ctx context.Context, ticketID, sessionID string) (TicketIssued, error) {
	var updated TicketIssued
	err := e.mutate(ctx, func(st *StateSnapshot, _ time.Time) error {
		tkt, ok := st.Tickets[ticketID]
		if !ok || tkt.Status == "cancelled" {
			return ErrNotFound
		}
		ev, okEv := st.Events[tkt.EventID]
		if !okEv {
			return ErrNotFound
		}
		sIdx := -1
		for i, s := range ev.Sessions {
			if s.ID == sessionID {
				sIdx = i
				break
			}
		}
		if sIdx < 0 {
			return ErrNotFound
		}
		sess := &ev.Sessions[sIdx]
		if slices.Contains(tkt.SessionIDs, sessionID) {
			updated = tkt
			return nil
		}
		if sess.RoomCapacity > 0 && len(sess.RegisteredIDs) >= sess.RoomCapacity {
			return ErrCapacityExhausted
		}
		// Prevent parallel-track time conflicts on the attendee's personal schedule
		for _, existingSID := range tkt.SessionIDs {
			for _, other := range ev.Sessions {
				if other.ID == existingSID && sess.StartUTC.Before(other.EndUTC) && sess.EndUTC.After(other.StartUTC) {
					return fmt.Errorf("%w: session conflicts with %q on attendee schedule", ErrSlotUnavailable, other.Title)
				}
			}
		}
		sess.RegisteredIDs = append(sess.RegisteredIDs, tkt.ID)
		tkt.SessionIDs = append(tkt.SessionIDs, sessionID)
		st.Events[ev.ID] = ev
		st.Tickets[tkt.ID] = tkt
		updated = tkt
		return nil
	})
	return updated, err
}

// ============================================================================
// Automated Waitlist Engine & Hold Expiry Sweep
// ============================================================================

func (e *Engine) JoinWaitlist(ctx context.Context, entry WaitlistEntry) (WaitlistEntry, error) {
	if strings.TrimSpace(entry.CustomerEmail) == "" || strings.TrimSpace(entry.CustomerName) == "" {
		return WaitlistEntry{}, fmt.Errorf("%w: customer_name and customer_email required", ErrValidation)
	}
	if entry.ID == "" {
		entry.ID = newID("wlt")
	}
	if entry.Quantity <= 0 {
		entry.Quantity = 1
	}
	entry.CustomerEmail = strings.ToLower(strings.TrimSpace(entry.CustomerEmail))
	entry.Status = "waiting"
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		entry.CreatedAtUTC = now
		st.Waitlist[entry.ID] = entry
		return nil
	})
	return entry, err
}

func (e *Engine) promoteEventWaitlistOnState(st *StateSnapshot, eventID, occurrenceKey, tierID string, now time.Time) *WaitlistEntry {
	ev, ok := st.Events[eventID]
	if !ok || !ev.WaitlistEnabled {
		return nil
	}
	// FIFO order by CreatedAtUTC
	var candidates []WaitlistEntry
	for _, w := range st.Waitlist {
		if w.Status == "waiting" && w.EventID == eventID && (w.OccurrenceKey == "" || w.OccurrenceKey == occurrenceKey) {
			if tierID == "" || w.TierID == "" || w.TierID == tierID {
				candidates = append(candidates, w)
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].CreatedAtUTC.Equal(candidates[j].CreatedAtUTC) {
			return candidates[i].CreatedAtUTC.Before(candidates[j].CreatedAtUTC)
		}
		return candidates[i].ID < candidates[j].ID
	})

	for _, cand := range candidates {
		targetTier := cand.TierID
		if targetTier == "" && len(ev.TicketTiers) > 0 {
			targetTier = ev.TicketTiers[0].ID
		}
		if targetTier == "" {
			continue
		}
		qtys := map[string]int{targetTier: max(1, cand.Quantity)}
		if err := validateEventTicketAllocationLocked(st, ev, cand.OccurrenceKey, qtys, nil, now, true); err != nil {
			continue
		}
		exp := now.Add(e.offerTTL)
		hold := Hold{
			ID:              newID("hld"),
			TenantID:        cand.TenantID,
			Kind:            "waitlist_offer",
			Status:          "active",
			CustomerName:    cand.CustomerName,
			CustomerEmail:   cand.CustomerEmail,
			EventID:         ev.ID,
			OccurrenceKey:   cand.OccurrenceKey,
			TierQuantities:  qtys,
			WaitlistEntryID: cand.ID,
			CreatedAtUTC:    now,
			ExpiresAtUTC:    exp,
		}
		claimTok, _ := SignToken(e.secret, SignedTokenClaims{
			Kind:          "waitlist_claim",
			ID:            cand.ID,
			EventID:       ev.ID,
			OccurrenceKey: cand.OccurrenceKey,
			HoldID:        hold.ID,
			TenantID:      cand.TenantID,
			IssuedUnix:    now.Unix(),
			ExpiresUnix:   exp.Unix(),
		})
		cand.Status = "offered"
		cand.OfferHoldID = hold.ID
		cand.OfferClaimToken = claimTok
		cand.OfferExpiresAtUTC = &exp
		st.Holds[hold.ID] = hold
		st.Waitlist[cand.ID] = cand
		cp := cand
		return &cp
	}
	return nil
}

func (e *Engine) promoteAppointmentWaitlistOnState(st *StateSnapshot, serviceID string, slotStartUTC, now time.Time) *WaitlistEntry {
	svc, ok := st.Services[serviceID]
	if !ok {
		return nil
	}
	var candidates []WaitlistEntry
	for _, w := range st.Waitlist {
		if w.Status == "waiting" && w.TargetKind == "appointment_slot" && w.ServiceID == serviceID {
			if w.SlotStartUTC == nil || w.SlotStartUTC.UTC().Equal(slotStartUTC.UTC()) {
				candidates = append(candidates, w)
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].CreatedAtUTC.Before(candidates[j].CreatedAtUTC)
	})
	if len(candidates) == 0 {
		return nil
	}
	cand := candidates[0]
	exp := now.Add(e.offerTTL)
	dur := time.Duration(svc.DurationMins) * time.Minute
	endUTC := slotStartUTC.Add(dur)
	bufStart := slotStartUTC.Add(-time.Duration(svc.BeforeBufferMins) * time.Minute)
	bufEnd := endUTC.Add(time.Duration(svc.AfterBufferMins) * time.Minute)

	var provIDs []string
	for id, p := range st.Providers {
		if p.Active && (len(p.ServiceIDs) == 0 || slices.Contains(p.ServiceIDs, svc.ID)) {
			provIDs = append(provIDs, id)
			break
		}
	}
	if len(provIDs) == 0 {
		return nil
	}
	hold := Hold{
		ID:               newID("hld"),
		TenantID:         cand.TenantID,
		Kind:             "appointment",
		Status:           "active",
		CustomerName:     cand.CustomerName,
		CustomerEmail:    cand.CustomerEmail,
		ServiceID:        svc.ID,
		ProviderIDs:      provIDs,
		PartySize:        max(1, cand.Quantity),
		StartUTC:         slotStartUTC,
		EndUTC:           endUTC,
		BufferedStartUTC: bufStart,
		BufferedEndUTC:   bufEnd,
		WaitlistEntryID:  cand.ID,
		CreatedAtUTC:     now,
		ExpiresAtUTC:     exp,
	}
	claimTok, _ := SignToken(e.secret, SignedTokenClaims{
		Kind:        "waitlist_claim",
		ID:          cand.ID,
		HoldID:      hold.ID,
		TenantID:    cand.TenantID,
		IssuedUnix:  now.Unix(),
		ExpiresUnix: exp.Unix(),
	})
	cand.Status = "offered"
	cand.OfferHoldID = hold.ID
	cand.OfferClaimToken = claimTok
	cand.OfferExpiresAtUTC = &exp
	st.Holds[hold.ID] = hold
	st.Waitlist[cand.ID] = cand
	return &cand
}

func (e *Engine) sweepExpiredHoldsOnState(st *StateSnapshot, now time.Time) int {
	expiredCount := 0
	var advanceEvents []struct {
		eventID string
		occKey  string
		tierID  string
	}
	var advanceAppts []struct {
		serviceID string
		startUTC  time.Time
	}
	for id, h := range st.Holds {
		if h.Status == "active" && !h.ExpiresAtUTC.After(now) {
			h.Status = "expired"
			st.Holds[id] = h
			expiredCount++
			if h.WaitlistEntryID != "" {
				if wl, ok := st.Waitlist[h.WaitlistEntryID]; ok && wl.Status == "offered" {
					wl.Status = "expired"
					st.Waitlist[wl.ID] = wl
					if wl.EventID != "" {
						advanceEvents = append(advanceEvents, struct {
							eventID string
							occKey  string
							tierID  string
						}{wl.EventID, wl.OccurrenceKey, wl.TierID})
					} else if wl.ServiceID != "" && !h.StartUTC.IsZero() {
						advanceAppts = append(advanceAppts, struct {
							serviceID string
							startUTC  time.Time
						}{wl.ServiceID, h.StartUTC})
					}
				}
			}
		}
	}
	// Automatically advance waitlist to the next person when a Priority Claim Hold expires!
	for _, adv := range advanceEvents {
		e.promoteEventWaitlistOnState(st, adv.eventID, adv.occKey, adv.tierID, now)
	}
	for _, adv := range advanceAppts {
		e.promoteAppointmentWaitlistOnState(st, adv.serviceID, adv.startUTC, now)
	}
	return expiredCount
}

// ExpireDueHolds sweeps expired Checkout Holds and advances any unclaimed Waitlist Priority Offers.
// It returns only the count of holds newly expired during this sweep and avoids unnecessary writes when 0 expired.
func (e *Engine) ExpireDueHolds(ctx context.Context) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	const maxAttempts = 32
	for attempt := 0; attempt < maxAttempts; attempt++ {
		st, err := e.store.LoadState(ctx)
		if err != nil {
			if isTransientStoreContention(err) && attempt+1 < maxAttempts {
				if wErr := waitCASBackoff(ctx, attempt); wErr != nil {
					return 0, wErr
				}
				continue
			}
			return 0, err
		}
		baseVer := st.Version
		now := e.nowUTC()
		newlyExpired := e.sweepExpiredHoldsOnState(&st, now)
		if newlyExpired == 0 {
			return 0, nil
		}
		saveErr := e.store.SaveStateCAS(ctx, baseVer, st)
		if saveErr == nil {
			return newlyExpired, nil
		}
		if !isTransientStoreContention(saveErr) {
			return 0, saveErr
		}
		if attempt+1 < maxAttempts {
			if wErr := waitCASBackoff(ctx, attempt); wErr != nil {
				return 0, wErr
			}
		}
	}
	return 0, ErrVersionConflict
}

// ============================================================================
// Cryptographic QR Check-In Desk (Anti-Passback, Session/Multi-Day Re-Entry & Undo)
// ============================================================================

// CheckInRequest describes a door operator QR scan or badge lookup.
type CheckInRequest struct {
	TokenOrCode   string `json:"token_or_code"`
	ExpectedEvent string `json:"expected_event,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	DoorID        string `json:"door_id,omitempty"`
	OperatorID    string `json:"operator_id,omitempty"`
}

func countEventCheckIns(st *StateSnapshot, eventID string) (checkedIn, totalValid int) {
	for _, t := range st.Tickets {
		if t.EventID == eventID && t.Status != "cancelled" {
			totalValid++
			if t.CheckedInAtUTC != nil {
				checkedIn++
			}
		}
	}
	return checkedIn, totalValid
}

// ScanCheckIn verifies a signed HMAC QR token (or exact badge code) and enforces anti-passback door rules.
func (e *Engine) ScanCheckIn(ctx context.Context, req CheckInRequest) (CheckInScanResult, error) {
	var result CheckInScanResult
	err := e.mutate(ctx, func(st *StateSnapshot, now time.Time) error {
		raw := strings.TrimSpace(req.TokenOrCode)
		if raw == "" {
			result = CheckInScanResult{Valid: false, AlertCode: "INVALID_TOKEN", Message: "Empty QR token or badge code"}
			return nil
		}

		var claims SignedTokenClaims
		if strings.HasPrefix(raw, "rg_bk1.") {
			c, vErr := VerifyToken(e.secret, raw, "", now)
			if vErr != nil {
				result = CheckInScanResult{Valid: false, AlertCode: "INVALID_TOKEN", Message: "Cryptographic HMAC signature verification failed"}
				return nil
			}
			claims = c
		} else {
			// Operator manual badge code lookup (e.g. TKT-XXXXXX or APT-XXXXXX)
			upper := strings.ToUpper(raw)
			for _, t := range st.Tickets {
				if t.Code == upper {
					claims = SignedTokenClaims{Kind: "ticket", ID: t.ID, EventID: t.EventID}
					break
				}
			}
			if claims.ID == "" {
				for _, a := range st.Appointments {
					if a.Reference == upper {
						claims = SignedTokenClaims{Kind: "appointment", ID: a.ID}
						break
					}
				}
			}
			if claims.ID == "" {
				result = CheckInScanResult{Valid: false, AlertCode: "INVALID_TOKEN", Message: "Unrecognized ticket or booking code"}
				return nil
			}
		}

		door := strings.TrimSpace(req.DoorID)
		if door == "" {
			door = "main-entrance"
		}
		opID := strings.TrimSpace(req.OperatorID)
		if opID == "" {
			opID = "door-operator"
		}

		switch claims.Kind {
		case "ticket":
			tkt, ok := st.Tickets[claims.ID]
			if !ok {
				result = CheckInScanResult{Valid: false, AlertCode: "INVALID_TOKEN", Message: "Ticket record not found"}
				return nil
			}
			// Ensure rotated/transferred old QR tokens are rejected!
			if strings.HasPrefix(raw, "rg_bk1.") && tkt.QRToken != raw {
				result = CheckInScanResult{Valid: false, AlertCode: "INVALID_TOKEN", Message: "Revoked QR token (ticket was transferred or reissued)"}
				return nil
			}
			if req.ExpectedEvent != "" && tkt.EventID != req.ExpectedEvent {
				ci, tot := countEventCheckIns(st, req.ExpectedEvent)
				result = CheckInScanResult{
					Valid:            false,
					AlertCode:        "WRONG_EVENT",
					Message:          "Ticket belongs to a different event",
					EntityKind:       "ticket",
					TicketID:         tkt.ID,
					Reference:        tkt.Code,
					AttendeeName:     tkt.AttendeeName,
					CheckedInCount:   ci,
					TotalIssuedCount: tot,
				}
				return nil
			}
			if tkt.Status == "cancelled" || tkt.Status == "pending_payment" {
				ci, tot := countEventCheckIns(st, tkt.EventID)
				result = CheckInScanResult{
					Valid:            false,
					AlertCode:        "CANCELLED_OR_UNPAID",
					Message:          fmt.Sprintf("Ticket is %s and not eligible for entry", tkt.Status),
					EntityKind:       "ticket",
					TicketID:         tkt.ID,
					Reference:        tkt.Code,
					AttendeeName:     tkt.AttendeeName,
					CheckedInCount:   ci,
					TotalIssuedCount: tot,
				}
				return nil
			}

			ev := st.Events[tkt.EventID]
			var tier TicketTier
			for _, tr := range ev.TicketTiers {
				if tr.ID == tkt.TierID {
					tier = tr
					break
				}
			}

			if req.SessionID != "" && len(tkt.SessionIDs) > 0 && !slices.Contains(tkt.SessionIDs, req.SessionID) {
				ci, tot := countEventCheckIns(st, tkt.EventID)
				result = CheckInScanResult{
					Valid:            false,
					AlertCode:        "WRONG_SESSION",
					Message:          "Attendee is not registered for this conference session",
					EntityKind:       "ticket",
					TicketID:         tkt.ID,
					Reference:        tkt.Code,
					AttendeeName:     tkt.AttendeeName,
					TierName:         tkt.TierName,
					CheckedInCount:   ci,
					TotalIssuedCount: tot,
				}
				return nil
			}

			todayKey := now.Format("2006-01-02")
			if tkt.CheckedInAtUTC != nil && !tier.AllowMultiReentry {
				allowReentry := false
				if req.SessionID != "" {
					// Allow checking into distinct conference sessions, but block duplicate scan for the SAME session
					alreadyScannedSession := false
					for _, sc := range tkt.ScanHistory {
						if sc.SessionID == req.SessionID {
							alreadyScannedSession = true
							break
						}
					}
					allowReentry = !alreadyScannedSession
				} else if ev.AllowMultiDayPass {
					alreadyScannedDay := false
					for _, sc := range tkt.ScanHistory {
						if sc.DayKey == todayKey && sc.SessionID == "" {
							alreadyScannedDay = true
							break
						}
					}
					allowReentry = !alreadyScannedDay
				}
				if !allowReentry {
					ci, tot := countEventCheckIns(st, tkt.EventID)
					priorAt := *tkt.CheckedInAtUTC
					result = CheckInScanResult{
						Valid:              false,
						AlertCode:          "ALREADY_CHECKED_IN",
						Message:            fmt.Sprintf("Already Checked In at %s (%s)", priorAt.Format("15:04:05 UTC"), tkt.CheckedInDoorID),
						EntityKind:         "ticket",
						TicketID:           tkt.ID,
						Reference:          tkt.Code,
						AttendeeName:       tkt.AttendeeName,
						AttendeeEmail:      tkt.AttendeeEmail,
						TierName:           tkt.TierName,
						SeatID:             tkt.SeatID,
						PriorCheckedInAt:   &priorAt,
						PriorCheckedInDoor: tkt.CheckedInDoorID,
						CheckedInCount:     ci,
						TotalIssuedCount:   tot,
					}
					return nil
				}
			}

			tkt.Status = "checked_in"
			tkt.CheckedInAtUTC = &now
			tkt.CheckedInDoorID = door
			tkt.CheckedInBy = opID
			tkt.ScanHistory = append(tkt.ScanHistory, TicketCheckInScan{
				ScannedAtUTC: now,
				DoorID:       door,
				OperatorID:   opID,
				SessionID:    req.SessionID,
				DayKey:       todayKey,
			})
			st.Tickets[tkt.ID] = tkt
			ci, tot := countEventCheckIns(st, tkt.EventID)
			result = CheckInScanResult{
				Valid:            true,
				AlertCode:        "OK",
				Message:          fmt.Sprintf("Valid — %s (%s)", tkt.TierName, tkt.AttendeeName),
				EntityKind:       "ticket",
				TicketID:         tkt.ID,
				Reference:        tkt.Code,
				AttendeeName:     tkt.AttendeeName,
				AttendeeEmail:    tkt.AttendeeEmail,
				TierName:         tkt.TierName,
				SeatID:           tkt.SeatID,
				CheckedInCount:   ci,
				TotalIssuedCount: tot,
			}
			return nil

		case "appointment":
			appt, ok := st.Appointments[claims.ID]
			if !ok {
				result = CheckInScanResult{Valid: false, AlertCode: "INVALID_TOKEN", Message: "Appointment not found"}
				return nil
			}
			if appt.Status == "cancelled" || appt.Status == "pending_payment" {
				result = CheckInScanResult{Valid: false, AlertCode: "CANCELLED_OR_UNPAID", Message: "Appointment is " + appt.Status}
				return nil
			}
			if appt.CheckedInAtUTC != nil {
				prior := *appt.CheckedInAtUTC
				result = CheckInScanResult{
					Valid:            false,
					AlertCode:        "ALREADY_CHECKED_IN",
					Message:          fmt.Sprintf("Appointment already checked in at %s", prior.Format("15:04:05 UTC")),
					EntityKind:       "appointment",
					AppointmentID:    appt.ID,
					Reference:        appt.Reference,
					AttendeeName:     appt.CustomerName,
					PriorCheckedInAt: &prior,
				}
				return nil
			}
			appt.Status = "checked_in"
			appt.CheckedInAtUTC = &now
			appt.CheckedInBy = opID
			appt.UpdatedAtUTC = now
			st.Appointments[appt.ID] = appt
			result = CheckInScanResult{
				Valid:         true,
				AlertCode:     "OK",
				Message:       fmt.Sprintf("Valid Appointment — %s (%s)", appt.CustomerName, appt.Reference),
				EntityKind:    "appointment",
				AppointmentID: appt.ID,
				Reference:     appt.Reference,
				AttendeeName:  appt.CustomerName,
				AttendeeEmail: appt.CustomerEmail,
			}
			return nil

		case "rsvp":
			rv, ok := st.RSVPs[claims.ID]
			if !ok || rv.Response != "going" {
				result = CheckInScanResult{Valid: false, AlertCode: "CANCELLED_OR_UNPAID", Message: "RSVP is not confirmed Going"}
				return nil
			}
			if rv.CheckedInAtUTC != nil {
				prior := *rv.CheckedInAtUTC
				result = CheckInScanResult{
					Valid:            false,
					AlertCode:        "ALREADY_CHECKED_IN",
					Message:          fmt.Sprintf("RSVP already checked in at %s", prior.Format("15:04:05 UTC")),
					EntityKind:       "rsvp",
					AttendeeName:     rv.AttendeeName,
					PriorCheckedInAt: &prior,
				}
				return nil
			}
			rv.CheckedInAtUTC = &now
			st.RSVPs[rv.ID] = rv
			result = CheckInScanResult{
				Valid:        true,
				AlertCode:    "OK",
				Message:      fmt.Sprintf("Valid RSVP — %s (Party of %d)", rv.AttendeeName, max(1, rv.PartySize)),
				EntityKind:   "rsvp",
				AttendeeName: rv.AttendeeName,
			}
			return nil
		default:
			result = CheckInScanResult{Valid: false, AlertCode: "INVALID_TOKEN", Message: "Unsupported QR token kind"}
			return nil
		}
	})
	return result, err
}

// UndoTicketCheckIn resets a checked-in ticket back to "valid" for operator error recovery.
func (e *Engine) UndoTicketCheckIn(ctx context.Context, ticketID string) (TicketIssued, error) {
	var updated TicketIssued
	err := e.mutate(ctx, func(st *StateSnapshot, _ time.Time) error {
		tkt, ok := st.Tickets[ticketID]
		if !ok {
			return ErrNotFound
		}
		if tkt.Status == "checked_in" {
			tkt.Status = "valid"
		}
		tkt.CheckedInAtUTC = nil
		tkt.CheckedInDoorID = ""
		tkt.CheckedInBy = ""
		tkt.ScanHistory = nil
		st.Tickets[tkt.ID] = tkt
		updated = tkt
		return nil
	})
	return updated, err
}

// ============================================================================
// Pure-SVG Venue Seating Map & OWASP Formula-Safe CSV Export & Analytics
// ============================================================================

// RenderVenueSeatingSVG renders a strict-CSP (zero inline style=) interactive SVG venue floorplan
// reflecting live available, held, and sold seats plus wheelchair accessibility badges.
func (e *Engine) RenderVenueSeatingSVG(ctx context.Context, eventID, occurrenceKey string) (string, error) {
	st, now, err := e.readState(ctx)
	if err != nil {
		return "", err
	}
	ev, ok := st.Events[eventID]
	if !ok {
		return "", ErrNotFound
	}
	ven, okVen := st.Venues[ev.VenueID]
	if !okVen || ven.SeatingMap == nil {
		return "", ErrNotFound
	}
	_, _, _, _, heldSet, soldSet, _ := computeEventOccurrenceStatsLocked(&st, ev, occurrenceKey, now)
	return RenderVenueSeatingMapSVGMarkup(*ven.SeatingMap, heldSet, soldSet), nil
}

// RenderVenueSeatingMapSVGMarkup builds the pure-SVG markup for a VenueSeatingMap without inline styles.
func RenderVenueSeatingMapSVGMarkup(sm VenueSeatingMap, heldSet, soldSet map[string]bool) string {
	vbW := sm.ViewBoxWidth
	if vbW <= 0 {
		vbW = 640
	}
	vbH := sm.ViewBoxHeight
	if vbH <= 0 {
		vbH = 400
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="rg-seating-svg" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %.0f %.0f" role="group" aria-label="Interactive venue seating map">`, vbW, vbH)
	for _, fx := range sm.Fixtures {
		if fx.Shape == "round_table" {
			r := min(fx.Width, fx.Height) / 2
			cx := fx.X + fx.Width/2
			cy := fx.Y + fx.Height/2
			fmt.Fprintf(&b, `<g class="rg-seat-fixture" data-fixture-id="%s"><circle cx="%.1f" cy="%.1f" r="%.1f" fill="#f1f5f9" stroke="#94a3b8" stroke-width="1.5"/><text x="%.1f" y="%.1f" text-anchor="middle" dominant-baseline="central" font-size="11" fill="#334155">%s</text></g>`,
				html.EscapeString(fx.ID), cx, cy, r, cx, cy, html.EscapeString(fx.Label))
		} else {
			fill := "#e2e8f0"
			if fx.Shape == "stage" {
				fill = "#1e293b"
			}
			txtFill := "#334155"
			if fx.Shape == "stage" {
				txtFill = "#f8fafc"
			}
			fmt.Fprintf(&b, `<g class="rg-seat-fixture" data-fixture-id="%s"><rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="6" fill="%s" stroke="#64748b" stroke-width="1.5"/><text x="%.1f" y="%.1f" text-anchor="middle" dominant-baseline="central" font-size="12" fill="%s">%s</text></g>`,
				html.EscapeString(fx.ID), fx.X, fx.Y, fx.Width, fx.Height, fill, fx.X+fx.Width/2, fx.Y+fx.Height/2, txtFill, html.EscapeString(fx.Label))
		}
	}

	for idx, seat := range sm.Seats {
		state := "available"
		fill := "#2563eb"
		tabIdx := "-1"
		if idx == 0 {
			tabIdx = "0"
		}
		ariaDisabled := "false"
		if soldSet[seat.ID] {
			state = "sold"
			fill = "#94a3b8"
			ariaDisabled = "true"
		} else if heldSet[seat.ID] {
			state = "held"
			fill = "#f59e0b"
			ariaDisabled = "true"
		} else if seat.Accessible {
			fill = "#0d9488"
		}
		accNote := ""
		if seat.Accessible {
			accNote = ", wheelchair accessible"
		}
		label := fmt.Sprintf("Section %s Row %s Seat %s (%s%s)", seat.Section, seat.Row, seat.Number, state, accNote)
		fmt.Fprintf(&b, `<g class="rg-seat-node" role="checkbox" aria-checked="false" aria-disabled="%s" aria-label="%s" tabindex="%s" data-rg-seat-id="%s" data-rg-seat-state="%s" data-rg-seat-tier="%s"><circle cx="%.1f" cy="%.1f" r="11" fill="%s" stroke="#0f172a" stroke-width="1.2"/><text x="%.1f" y="%.1f" text-anchor="middle" dominant-baseline="central" font-size="8.5" fill="#ffffff">%s</text></g>`,
			ariaDisabled, html.EscapeString(label), tabIdx, html.EscapeString(seat.ID), state, html.EscapeString(seat.TierID), seat.X, seat.Y, fill, seat.X, seat.Y, html.EscapeString(seat.Number))
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// ExportEventAttendeesCSV generates an OWASP formula-injection-safe CSV roster of event tickets and RSVPs.
func (e *Engine) ExportEventAttendeesCSV(ctx context.Context, eventID string) ([]byte, error) {
	st, _, err := e.readState(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := st.Events[eventID]; !ok {
		return nil, ErrNotFound
	}
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{"type", "code", "attendee_name", "attendee_email", "tier_or_response", "seat_id", "status", "checked_in_at_utc", "checked_in_door"})

	var tktList []TicketIssued
	for _, t := range st.Tickets {
		if t.EventID == eventID {
			tktList = append(tktList, t)
		}
	}
	sort.Slice(tktList, func(i, j int) bool { return tktList[i].ID < tktList[j].ID })
	for _, t := range tktList {
		ciAt := ""
		if t.CheckedInAtUTC != nil {
			ciAt = t.CheckedInAtUTC.UTC().Format(time.RFC3339)
		}
		_ = cw.Write([]string{
			"ticket",
			SanitizeCSVCell(t.Code),
			SanitizeCSVCell(t.AttendeeName),
			SanitizeCSVCell(t.AttendeeEmail),
			SanitizeCSVCell(t.TierName),
			SanitizeCSVCell(t.SeatID),
			SanitizeCSVCell(t.Status),
			ciAt,
			SanitizeCSVCell(t.CheckedInDoorID),
		})
	}

	var rsvpList []RSVPResponse
	for _, rv := range st.RSVPs {
		if rv.EventID == eventID {
			rsvpList = append(rsvpList, rv)
		}
	}
	sort.Slice(rsvpList, func(i, j int) bool { return rsvpList[i].ID < rsvpList[j].ID })
	for _, rv := range rsvpList {
		ciAt := ""
		if rv.CheckedInAtUTC != nil {
			ciAt = rv.CheckedInAtUTC.UTC().Format(time.RFC3339)
		}
		_ = cw.Write([]string{
			"rsvp",
			SanitizeCSVCell(rv.ID),
			SanitizeCSVCell(rv.AttendeeName),
			SanitizeCSVCell(rv.AttendeeEmail),
			SanitizeCSVCell(rv.Response),
			"",
			SanitizeCSVCell(rv.Response),
			ciAt,
			"",
		})
	}
	cw.Flush()
	return buf.Bytes(), cw.Error()
}

// AnalyticsSummary aggregates revenue, utilization, conversion, waitlist, no-show, and peak-hour metrics.
type AnalyticsSummary struct {
	TotalAppointments      int                `json:"total_appointments"`
	ConfirmedAppointments  int                `json:"confirmed_appointments"`
	CancelledAppointments  int                `json:"cancelled_appointments"`
	NoShowAppointments     int                `json:"no_show_appointments"`
	CancellationRatePct    float64            `json:"cancellation_rate_pct"`
	NoShowRatePct          float64            `json:"no_show_rate_pct"`
	TotalTicketsIssued     int                `json:"total_tickets_issued"`
	TotalTicketsCheckedIn  int                `json:"total_tickets_checked_in"`
	CheckInRatePct         float64            `json:"check_in_rate_pct"`
	GrossRevenueMinor      int64              `json:"gross_revenue_minor"`
	NetCapturedMinor       int64              `json:"net_captured_minor"`
	RefundedMinor          int64              `json:"refunded_minor"`
	WaitlistTotal          int                `json:"waitlist_total"`
	WaitlistClaimed        int                `json:"waitlist_claimed"`
	WaitlistConversionPct  float64            `json:"waitlist_conversion_pct"`
	ProviderUtilizationPct map[string]float64 `json:"provider_utilization_pct"`
	PeakHoursUTC           [24]int            `json:"peak_hours_utc"`
}

func (e *Engine) ComputeAnalytics(ctx context.Context) (AnalyticsSummary, error) {
	st, _, err := e.readState(ctx)
	if err != nil {
		return AnalyticsSummary{}, err
	}
	var out AnalyticsSummary
	out.ProviderUtilizationPct = make(map[string]float64, len(st.Providers))

	provBookedMins := make(map[string]float64)
	for _, a := range st.Appointments {
		out.TotalAppointments++
		switch a.Status {
		case "cancelled":
			out.CancelledAppointments++
		case "no_show":
			out.NoShowAppointments++
		default:
			out.ConfirmedAppointments++
			out.PeakHoursUTC[a.StartUTC.UTC().Hour()]++
			mins := a.EndUTC.Sub(a.StartUTC).Minutes()
			for _, pid := range a.ProviderIDs {
				provBookedMins[pid] += mins
			}
		}
		out.GrossRevenueMinor += a.TotalMinor
		out.NetCapturedMinor += max(0, a.PaidMinor-a.RefundedMinor)
		out.RefundedMinor += a.RefundedMinor
	}
	if out.TotalAppointments > 0 {
		out.CancellationRatePct = math.Round((float64(out.CancelledAppointments)*10000)/float64(out.TotalAppointments)) / 100
		out.NoShowRatePct = math.Round((float64(out.NoShowAppointments)*10000)/float64(out.TotalAppointments)) / 100
	}

	for _, ord := range st.TicketOrders {
		out.GrossRevenueMinor += ord.TotalMinor
		out.NetCapturedMinor += max(0, ord.PaidMinor-ord.RefundedMinor)
		out.RefundedMinor += ord.RefundedMinor
	}
	for _, t := range st.Tickets {
		if t.Status != "cancelled" {
			out.TotalTicketsIssued++
			if t.CheckedInAtUTC != nil {
				out.TotalTicketsCheckedIn++
			}
		}
	}
	if out.TotalTicketsIssued > 0 {
		out.CheckInRatePct = math.Round((float64(out.TotalTicketsCheckedIn)*10000)/float64(out.TotalTicketsIssued)) / 100
	}
	for _, w := range st.Waitlist {
		out.WaitlistTotal++
		if w.Status == "claimed" {
			out.WaitlistClaimed++
		}
	}
	if out.WaitlistTotal > 0 {
		out.WaitlistConversionPct = math.Round((float64(out.WaitlistClaimed)*10000)/float64(out.WaitlistTotal)) / 100
	}
	for id, prv := range st.Providers {
		// Nominal 40h/week (2400 min) baseline when shift hours are dynamic
		capMins := 2400.0
		if prv.BurnoutCaps.MaxBookedMinutesPerWk > 0 {
			capMins = float64(prv.BurnoutCaps.MaxBookedMinutesPerWk)
		}
		util := min(100.0, math.Round((provBookedMins[id]*10000)/capMins)/100)
		out.ProviderUtilizationPct[prv.Name] = util
	}
	return out, nil
}

// ============================================================================
// Subscription .ics Feed Builder & Revocation
// ============================================================================

func isStaffFeedScope(scope string) bool {
	return scope == "staff" || scope == "provider"
}

func (e *Engine) IssueSubscriptionFeedToken(ctx context.Context, scope, targetID, tenantID string, ttl time.Duration) (string, error) {
	st, now, err := e.readState(ctx)
	if err != nil {
		return "", err
	}
	epoch := int64(1)
	if isStaffFeedScope(scope) {
		if prv, ok := st.Providers[targetID]; ok && prv.FeedEpoch > 0 {
			epoch = prv.FeedEpoch
		}
	}
	var exp int64
	if ttl > 0 {
		exp = now.Add(ttl).Unix()
	}
	return SignSubscriptionFeedToken(e.secret, SubscriptionFeedClaims{
		FeedID:      newID("feed"),
		Scope:       scope,
		TargetID:    targetID,
		TenantID:    tenantID,
		Epoch:       epoch,
		ExpiresUnix: exp,
	})
}

func (e *Engine) RevokeSubscriptionFeed(ctx context.Context, feedIDOrProviderID string) error {
	return e.mutate(ctx, func(st *StateSnapshot, _ time.Time) error {
		if prv, ok := st.Providers[feedIDOrProviderID]; ok {
			prv.FeedEpoch++
			st.Providers[prv.ID] = prv
			return nil
		}
		st.RevokedFeedIDs[feedIDOrProviderID] = true
		return nil
	})
}

func (e *Engine) RenderSubscriptionICS(ctx context.Context, token string) ([]byte, SubscriptionFeedClaims, error) {
	st, now, err := e.readState(ctx)
	if err != nil {
		return nil, SubscriptionFeedClaims{}, err
	}
	claims, err := VerifySubscriptionFeedToken(e.secret, token, now, func(c SubscriptionFeedClaims) bool {
		if st.RevokedFeedIDs[c.FeedID] {
			return true
		}
		if isStaffFeedScope(c.Scope) {
			if prv, ok := st.Providers[c.TargetID]; ok && prv.FeedEpoch > c.Epoch {
				return true
			}
		}
		return false
	})
	if err != nil {
		return nil, SubscriptionFeedClaims{}, err
	}
	cal := e.buildCalendarForScope(&st, claims.Scope, claims.TargetID, now.AddDate(0, -1, 0), now.AddDate(1, 0, 0))
	return SerializeICS(cal), claims, nil
}

func (e *Engine) buildCalendarForScope(st *StateSnapshot, scope, targetID string, wStart, wEnd time.Time) ICSCalendar {
	cal := ICSCalendar{
		Method:  ICSMethodPublish,
		CalName: "RawGo Schedule (" + scope + ")",
	}
	switch scope {
	case "staff", "provider":
		prv := st.Providers[targetID]
		cal.CalName = prv.Name + " — Schedule"
		cal.TimeZone = prv.TimeZone
		for _, a := range st.Appointments {
			if a.Status == "cancelled" || !slices.Contains(a.ProviderIDs, targetID) {
				continue
			}
			svc := st.Services[a.ServiceID]
			cal.Events = append(cal.Events, ICSEvent{
				UID:         a.ID + "@rawgo.booking",
				Sequence:    a.Sequence,
				DTStamp:     a.UpdatedAtUTC,
				StartUTC:    a.StartUTC,
				EndUTC:      a.EndUTC,
				TimeZone:    a.HostTimeZone,
				Summary:     fmt.Sprintf("%s — %s", svc.Name, a.CustomerName),
				Description: fmt.Sprintf("Reference: %s\nAttendee: %s <%s>", a.Reference, a.CustomerName, a.CustomerEmail),
				Location:    a.VirtualRoomURL,
				Status:      "CONFIRMED",
			})
		}
	case "staff_busy":
		prv := st.Providers[targetID]
		cal.CalName = prv.Name + " — Free/Busy"
		cal.TimeZone = prv.TimeZone
		for _, a := range st.Appointments {
			if a.Status == "cancelled" || !slices.Contains(a.ProviderIDs, targetID) {
				continue
			}
			cal.Events = append(cal.Events, ICSEvent{
				UID:      a.ID + "-busy@rawgo.booking",
				Sequence: a.Sequence,
				DTStamp:  a.UpdatedAtUTC,
				StartUTC: a.StartUTC,
				EndUTC:   a.EndUTC,
				TimeZone: a.HostTimeZone,
				Summary:  "Busy",
				Status:   "CONFIRMED",
			})
		}
	case "resource":
		res := st.Resources[targetID]
		cal.CalName = res.Name + " — Resource Schedule"
		for _, a := range st.Appointments {
			if a.Status == "cancelled" || a.AllocatedResources[targetID] <= 0 {
				continue
			}
			svc := st.Services[a.ServiceID]
			cal.Events = append(cal.Events, ICSEvent{
				UID:      a.ID + "-" + targetID + "@rawgo.booking",
				Sequence: a.Sequence,
				DTStamp:  a.UpdatedAtUTC,
				StartUTC: a.BufferedStartUTC,
				EndUTC:   a.BufferedEndUTC,
				Summary:  fmt.Sprintf("%s (%s)", svc.Name, a.Reference),
				Status:   "CONFIRMED",
			})
		}
	case "customer":
		emailNorm := strings.ToLower(strings.TrimSpace(targetID))
		cal.CalName = "My Bookings & Events"
		for _, a := range st.Appointments {
			if a.Status == "cancelled" || a.CustomerEmail != emailNorm {
				continue
			}
			svc := st.Services[a.ServiceID]
			cal.Events = append(cal.Events, ICSEvent{
				UID:      a.ID + "@rawgo.booking",
				Sequence: a.Sequence,
				DTStamp:  a.UpdatedAtUTC,
				StartUTC: a.StartUTC,
				EndUTC:   a.EndUTC,
				TimeZone: a.CustomerTimeZone,
				Summary:  svc.Name,
				Location: a.VirtualRoomURL,
				Status:   "CONFIRMED",
			})
		}
	default: // "public" or "category"
		cal.CalName = "Public Events Calendar"
		for _, ev := range st.Events {
			if ev.Status != "published" {
				continue
			}
			if scope == "category" && targetID != "" && !slices.Contains(ev.Categories, targetID) {
				continue
			}
			locName := ev.VirtualMeetingURL
			if ev.VenueID != "" {
				if v, ok := st.Venues[ev.VenueID]; ok {
					locName = v.Name + ", " + v.Address
				}
			}
			occs, err := ExpandRecurrenceWindow(ev.Series, wStart, wEnd, 100)
			if err != nil || len(occs) == 0 {
				continue
			}
			first := occs[0]
			cal.Events = append(cal.Events, ICSEvent{
				UID:         ev.ID + "@rawgo.booking",
				DTStamp:     ev.UpdatedAt,
				StartUTC:    first.OriginalStartUTC,
				EndUTC:      first.OriginalStartUTC.Add(ev.Series.Duration),
				AllDay:      ev.Series.AllDay,
				TimeZone:    ev.Series.TimeZone,
				Summary:     ev.Title,
				Description: ev.Summary,
				Location:    locName,
				Categories:  ev.Categories,
				RRULE:       ev.Series.RRULE,
				ExDates:     ev.Series.ExDates,
				RDates:      ev.Series.RDates,
				Status:      "CONFIRMED",
			})
		}
	}
	sort.Slice(cal.Events, func(i, j int) bool {
		return cal.Events[i].StartUTC.Before(cal.Events[j].StartUTC)
	})
	return cal
}
