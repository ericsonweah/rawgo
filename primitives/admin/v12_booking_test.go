package admin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

var (
	v12InlineStyleRe = regexp.MustCompile(`(?i)\sstyle\s*=`)
	v12InlineEventRe = regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
)

func assertV12StrictCSP(t *testing.T, label, body string) {
	t.Helper()
	if loc := v12InlineStyleRe.FindString(body); loc != "" {
		t.Fatalf("%s violated strict CSP with inline style attribute (%q)", label, loc)
	}
	if loc := v12InlineEventRe.FindString(body); loc != "" {
		t.Fatalf("%s violated strict CSP with inline event attribute (%q)", label, loc)
	}
}

func newV12TestPanel(t *testing.T) (*admin.Panel, *admin.Principal) {
	t.Helper()
	pr := &admin.Principal{
		ID:           "op_admin",
		Name:         "Ada Operator",
		Email:        "ada@rawgo.dev",
		IsSuperAdmin: true,
	}
	p, err := admin.New(admin.Config{
		BrandTitle:                 "RawGo Booking Test",
		Prefix:                     "/admin",
		DataDir:                    t.TempDir(),
		CSRFSecret:                 []byte("0123456789abcdef0123456789abcdef"),
		DisableCSRF:                true,
		DisableMandatoryAudit:      false,
		PublicDeliveryWithoutToken: true,
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return pr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	return p, pr
}

func TestV12TemporalDSTRecurrenceICSAndQRCode(t *testing.T) {
	if _, err := admin.LoadBookingLocation("Local"); !errors.Is(err, admin.ErrBookingAmbiguousTimezone) {
		t.Fatalf("expected ErrBookingAmbiguousTimezone for Local, got %v", err)
	}
	// Spring-forward nonexistent gap: 2026-03-08 02:30 in America/New_York
	if _, err := admin.ResolveBookingWallTime("2026-03-08", "02:30", "America/New_York", admin.BookingDSTReject); !errors.Is(err, admin.ErrBookingDSTGap) {
		t.Fatalf("expected ErrBookingDSTGap, got %v", err)
	}
	shifted, err := admin.ResolveBookingWallTime("2026-03-08", "02:30", "America/New_York", admin.BookingDSTCompatible)
	if err != nil || !shifted.IsDSTGap || shifted.Local.Hour() != 3 {
		t.Fatalf("expected shifted 03:30 EDT on gap, got %+v (err=%v)", shifted, err)
	}
	// Fall-back fold: 2026-11-01 01:30 in America/New_York
	fold1, err := admin.ResolveBookingWallTime("2026-11-01", "01:30", "America/New_York", admin.BookingDSTFirstFold)
	if err != nil {
		t.Fatalf("fold1: %v", err)
	}
	fold2, err := admin.ResolveBookingWallTime("2026-11-01", "01:30", "America/New_York", admin.BookingDSTSecondFold)
	if err != nil {
		t.Fatalf("fold2: %v", err)
	}
	if fold2.UTC.Sub(fold1.UTC).Round(time.Second) != time.Hour {
		t.Fatalf("expected 1h delta between DST folds, got %v vs %v", fold1.UTC, fold2.UTC)
	}

	// RFC 5545 RRULE + EXDATE + SplitBookingSeriesAt
	spec := admin.BookingRecurrenceSpec{
		StartDate:  "2026-10-01",
		StartClock: "10:00",
		Duration:   time.Hour,
		TimeZone:   "America/New_York",
		RRULE:      "FREQ=MONTHLY;BYDAY=2TU;COUNT=4",
		ExDates:    []string{"2026-11-10"},
	}
	summary := admin.DescribeBookingRRULE(spec.RRULE, spec.ExDates)
	if !strings.Contains(summary, "2nd Tuesday") || !strings.Contains(summary, "except Nov 10") {
		t.Fatalf("unexpected RRULE summary: %q", summary)
	}
	occs, err := admin.ExpandBookingRecurrenceWindow(spec, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC), 10)
	if err != nil || len(occs) != 3 {
		t.Fatalf("expected 3 occurrences (4 minus 1 EXDATE), got %d (err=%v)", len(occs), err)
	}
	before, after, err := admin.SplitBookingSeriesAt(spec, occs[1].StartUTC, "14:00", 90*time.Minute)
	if err != nil || !strings.Contains(before.RRULE, "UNTIL=") || after.StartClock != "14:00" {
		t.Fatalf("unexpected split: before=%+v after=%+v err=%v", before, after, err)
	}

	// .ics round-trip + QR SVG/PNG strict CSP
	icsRaw := admin.SerializeBookingICS(admin.BookingICSCalendar{
		Method:  "REQUEST",
		CalName: "RawGo Summit",
		Events: []admin.BookingICSEvent{{
			UID: "evt-1@rawgo.local", StartUTC: occs[0].StartUTC, EndUTC: occs[0].EndUTC,
			Summary: "Architecture Keynote — Zero Dependencies", AlarmMinutes: 30,
		}},
	})
	parsed, err := admin.ParseBookingICS(icsRaw)
	if err != nil || len(parsed.Events) != 1 || parsed.Method != "REQUEST" {
		t.Fatalf("ParseBookingICS failed: %+v err=%v", parsed, err)
	}

	svg, err := admin.RenderBookingQRCodeSVG("rawgo-ticket-token-12345", "Test QR")
	if err != nil || !strings.Contains(svg, "<svg") {
		t.Fatalf("RenderBookingQRCodeSVG: %v", err)
	}
	assertV12StrictCSP(t, "QR SVG", svg)

	pngBytes, err := admin.RenderBookingQRCodePNG("rawgo-ticket-token-12345", 4)
	if err != nil {
		t.Fatalf("RenderBookingQRCodePNG: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil || cfg.Width <= 0 {
		t.Fatalf("invalid QR PNG: %v", err)
	}
}

func TestV12ZeroDoubleBookingsUnderConcurrency(t *testing.T) {
	p, pr := newV12TestPanel(t)
	ctx := context.Background()

	// Configure 1 Provider + 1 Exam Room + 1 Ultrasound unit
	pv, err := p.SaveBookingProvider(ctx, pr, admin.BookingProvider{
		Name:     "Dr. Elena Vance",
		Email:    "elena@clinic.example",
		TimeZone: "UTC",
		WeeklyShifts: map[string][]admin.BookingShiftWindow{
			"monday": {{StartClock: "09:00", EndClock: "17:00"}},
		},
		Active: true,
	})
	if err != nil {
		t.Fatalf("SaveBookingProvider: %v", err)
	}
	if _, err := p.SaveBookingResource(ctx, pr, admin.BookingResource{
		Name: "Exam Room 1", Kind: "room", ResourceType: "exam_room", Quantity: 1, Active: true,
	}); err != nil {
		t.Fatalf("SaveBookingResource room: %v", err)
	}
	if _, err := p.SaveBookingResource(ctx, pr, admin.BookingResource{
		Name: "Ultrasound Pool", Kind: "equipment", ResourceType: "ultrasound", Quantity: 1, Active: true,
	}); err != nil {
		t.Fatalf("SaveBookingResource equip: %v", err)
	}
	svc, err := p.SaveBookingService(ctx, pr, admin.BookingService{
		Title:             "Diagnostic Ultrasound",
		DurationMins:      60,
		PriceMinor:        0,
		DepositMode:       "none",
		RequiredRoomType:  "exam_room",
		RequiredEquipment: map[string]int{"ultrasound": 1},
		ProviderIDs:       []string{pv.ID},
		Active:            true,
	})
	if err != nil {
		t.Fatalf("SaveBookingService: %v", err)
	}

	// Next Monday 10:00 UTC
	now := time.Now().UTC()
	daysUntilMon := (int(time.Monday) - int(now.Weekday()) + 7) % 7
	if daysUntilMon == 0 {
		daysUntilMon = 7
	}
	mon := now.AddDate(0, 0, daysUntilMon)
	slotUTC := time.Date(mon.Year(), mon.Month(), mon.Day(), 10, 0, 0, 0, time.UTC)

	const contenders = 50
	var wins atomic.Int32
	var conflicts atomic.Int32
	var wg sync.WaitGroup
	startGate := make(chan struct{})
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			_, cErr := p.ConfirmBookingAppointment(ctx, admin.ConfirmAppointmentInput{
				ServiceID:        svc.ID,
				StartUTC:         slotUTC,
				CustomerName:     "Patient",
				CustomerEmail:    "patient@example.com",
				CustomerTimeZone: "UTC",
			})
			if cErr == nil {
				wins.Add(1)
			} else if errors.Is(cErr, admin.ErrBookingSlotConflict) {
				conflicts.Add(1)
			} else {
				t.Errorf("goroutine %d unexpected error: %v", idx, cErr)
			}
		}(i)
	}
	close(startGate)
	wg.Wait()
	if wins.Load() != 1 || conflicts.Load() != contenders-1 {
		t.Fatalf("expected exactly 1 appointment winner and %d conflicts, got wins=%d conflicts=%d", contenders-1, wins.Load(), conflicts.Load())
	}

	// Shared Fire-Code Capacity Race across 2 ticket tiers (FireCodeCapacity = 3)
	ev, err := p.SaveBookingEventSeries(ctx, pr, admin.BookingEventSeries{
		Title:            "Intimate Chamber Concert",
		Format:           "in_person",
		FireCodeCapacity: 3,
		Recurrence: admin.BookingRecurrenceSpec{
			StartDate: "2027-05-10", StartClock: "19:00", Duration: 2 * time.Hour, TimeZone: "UTC",
		},
		TicketTiers: []admin.BookingTicketTier{
			{ID: "vip", Name: "VIP", PriceMinor: 0, Capacity: 10},
			{ID: "ga", Name: "GA", PriceMinor: 0, Capacity: 10},
		},
		Status: "published",
	})
	if err != nil {
		t.Fatalf("SaveBookingEventSeries: %v", err)
	}

	var tktWins atomic.Int32
	var soldOuts atomic.Int32
	tktGate := make(chan struct{})
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-tktGate
			tier := "ga"
			if idx%2 == 0 {
				tier = "vip"
			}
			_, _, oErr := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
				EventID:        ev.ID,
				TierQuantities: map[string]int{tier: 1},
				BuyerName:      "Guest",
				BuyerEmail:     "guest@example.com",
				BuyerTimeZone:  "UTC",
			})
			if oErr == nil {
				tktWins.Add(1)
			} else if errors.Is(oErr, admin.ErrBookingSoldOut) || errors.Is(oErr, admin.ErrBookingSlotConflict) {
				soldOuts.Add(1)
			} else {
				t.Errorf("ticket contender %d unexpected err: %v", idx, oErr)
			}
		}(i)
	}
	close(tktGate)
	wg.Wait()
	if tktWins.Load() != 3 || soldOuts.Load() != contenders-3 {
		t.Fatalf("expected 3 fire-code ticket orders and %d sold-out rejections, got wins=%d soldOut=%d", contenders-3, tktWins.Load(), soldOuts.Load())
	}
}

func TestV12WaitlistCheckInRoutingPollsStagingAndEdgeCache(t *testing.T) {
	p, pr := newV12TestPanel(t)
	ctx := context.Background()

	// 1. V7 Custom Field Group validation on Service Intake
	if _, err := p.SaveFieldGroup(ctx, pr, admin.FieldGroupSpec{
		Slug:   "clinic-intake",
		Title:  "Clinic Intake",
		Active: true,
		Fields: []admin.ACFFieldSpec{
			{Name: "reason_for_visit", Label: "Reason", Type: admin.ACFText, Required: true},
		},
	}, "initial intake"); err != nil {
		t.Fatalf("SaveFieldGroup: %v", err)
	}
	pv, _ := p.SaveBookingProvider(ctx, pr, admin.BookingProvider{
		Name: "Host One", Email: "host@rawgo.dev", TimeZone: "UTC",
		WeeklyShifts: map[string][]admin.BookingShiftWindow{
			"sunday": {{StartClock: "00:00", EndClock: "23:59"}}, "monday": {{StartClock: "00:00", EndClock: "23:59"}},
			"tuesday": {{StartClock: "00:00", EndClock: "23:59"}}, "wednesday": {{StartClock: "00:00", EndClock: "23:59"}},
			"thursday": {{StartClock: "00:00", EndClock: "23:59"}}, "friday": {{StartClock: "00:00", EndClock: "23:59"}},
			"saturday": {{StartClock: "00:00", EndClock: "23:59"}},
		},
		Active: true,
	})
	svc, _ := p.SaveBookingService(ctx, pr, admin.BookingService{
		Slug: "consult", Title: "Specialist Consult", DurationMins: 30, DepositMode: "none",
		ProviderIDs: []string{pv.ID}, IntakeFieldGroupSlug: "clinic-intake", Active: true,
	})
	_, _ = p.SaveBookingSchedulingLink(ctx, pr, admin.BookingSchedulingLink{
		Handle: "clinic", ServiceSlug: "consult", Title: "Book Specialist Consult", Mode: "1_on_1", Active: true,
	})

	startUTC := time.Now().UTC().Add(2 * time.Hour).Truncate(30 * time.Minute)
	// Missing required intake field must fail validation
	if _, err := p.ConfirmBookingAppointment(ctx, admin.ConfirmAppointmentInput{
		ServiceID: svc.ID, StartUTC: startUTC, CustomerName: "Pat", CustomerEmail: "pat@example.com", CustomerTimeZone: "UTC",
	}); err == nil {
		t.Fatalf("expected intake validation failure when reason_for_visit is missing")
	}
	appt, err := p.ConfirmBookingAppointment(ctx, admin.ConfirmAppointmentInput{
		ServiceID: svc.ID, StartUTC: startUTC, CustomerName: "Pat", CustomerEmail: "pat@example.com", CustomerTimeZone: "UTC",
		IntakeFields: map[string]any{"reason_for_visit": "Annual checkup"},
	})
	if err != nil {
		t.Fatalf("ConfirmBookingAppointment with valid intake failed: %v", err)
	}

	// 2. Venue SVG Seating + Waitlist Priority Claim + QR Check-In Anti-Passback + Undo + OWASP CSV
	ven, _ := p.SaveBookingVenue(ctx, pr, admin.BookingVenue{
		Name: "Main Hall", TimeZone: "UTC", Capacity: 2,
		Seats: []admin.BookingVenueSeat{
			{ID: "A-1", Label: "A-1", X: 80, Y: 90, Accessible: true},
			{ID: "A-2", Label: "A-2", X: 140, Y: 90},
		},
	})
	ev, _ := p.SaveBookingEventSeries(ctx, pr, admin.BookingEventSeries{
		Slug: "go-conf", Title: "RawGo Conference", Summary: "Systems & Full-Stack Go",
		Format: "hybrid", VenueID: ven.ID, FireCodeCapacity: 1, AllowWaitlist: true, AllowRSVP: true,
		Recurrence:  admin.BookingRecurrenceSpec{StartDate: "2027-06-15", StartClock: "09:00", Duration: 4 * time.Hour, TimeZone: "UTC"},
		TicketTiers: []admin.BookingTicketTier{{ID: "vip", Name: "VIP Seat", PriceMinor: 0, Capacity: 1, ReservedSeating: true}},
		Status:      "published",
	})

	ord1, tkts1, err := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		EventID: ev.ID, TierQuantities: map[string]int{"vip": 1}, SeatIDs: []string{"A-1"},
		BuyerName: "=CMD() Alice", BuyerEmail: "alice@example.com", BuyerTimeZone: "UTC",
	})
	if err != nil || len(tkts1) != 1 {
		t.Fatalf("ConfirmBookingTicketOrder: %v", err)
	}

	// Event is now at capacity (1); add Bob to Waitlist, cancel Alice's order, verify Bob receives Priority Claim Token!
	if _, err := p.JoinBookingWaitlist("", ev.ID, "", "vip", "Bob Waitlist", "bob@example.com", 1); err != nil {
		t.Fatalf("JoinBookingWaitlist: %v", err)
	}
	_, promoted, err := p.CancelBookingTicketOrder(ctx, ord1.ID, time.Now().UTC())
	if err != nil || promoted == nil || promoted.ClaimToken == "" {
		t.Fatalf("expected waitlist promotion with claim token, got promoted=%+v err=%v", promoted, err)
	}
	ordBob, tktsBob, err := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		WaitlistToken: promoted.ClaimToken, SeatIDs: []string{"A-1"},
		BuyerName: "=SUM(1,2) Bob", BuyerEmail: "bob@example.com", BuyerTimeZone: "UTC",
	})
	if err != nil || len(tktsBob) != 1 {
		t.Fatalf("ConfirmBookingTicketOrder via WaitlistToken failed: %v", err)
	}
	_ = ordBob

	// QR Check-In Anti-Passback + Undo + OWASP CSV
	checked, err := p.CheckInBookingTicket(ctx, pr, tktsBob[0].QRToken)
	if err != nil || !checked.CheckedIn {
		t.Fatalf("first CheckInBookingTicket failed: %v", err)
	}
	if _, dupErr := p.CheckInBookingTicket(ctx, pr, tktsBob[0].QRToken); !errors.Is(dupErr, admin.ErrBookingAlreadyCheckedIn) {
		t.Fatalf("expected ErrBookingAlreadyCheckedIn on replay scan, got %v", dupErr)
	}
	if _, err := p.UndoBookingTicketCheckIn(ctx, pr, tktsBob[0].ID); err != nil {
		t.Fatalf("UndoBookingTicketCheckIn: %v", err)
	}
	if _, err := p.CheckInBookingTicket(ctx, pr, tktsBob[0].VerificationCode); err != nil {
		t.Fatalf("re-check-in after undo failed: %v", err)
	}
	csvRaw, err := p.ExportBookingAttendeeManifestCSV("", ev.ID)
	if err != nil || !strings.Contains(string(csvRaw), "'=SUM(1,2) Bob") {
		t.Fatalf("expected OWASP formula-escaped CSV cell, got %q (err=%v)", string(csvRaw), err)
	}

	// 3. Smart Routing Form + Group Meeting Poll
	_, _ = p.SaveBookingRoutingForm(ctx, pr, admin.BookingRoutingForm{
		Slug: "triage", Title: "Care Triage", Active: true,
		Fields:            []admin.FieldSpec{{Name: "team", Label: "Team", Type: admin.FieldText}},
		Rules:             []admin.BookingRoutingRule{{Field: "team", Operator: "eq", Value: "enterprise", TargetURL: "/@clinic/consult"}},
		FallbackTargetURL: "/events",
	})
	dest, err := p.EvaluateBookingRoutingForm("", "triage", map[string]string{"team": "enterprise"})
	if err != nil || dest != "/@clinic/consult" {
		t.Fatalf("EvaluateBookingRoutingForm: dest=%q err=%v", dest, err)
	}
	poll, err := p.CreateBookingMeetingPoll(ctx, pr, admin.BookingMeetingPoll{
		Slug: "q4-board", Title: "Q4 Board Sync", OrganizerName: "Ada", OrganizerEmail: "ada@rawgo.dev", TimeZone: "UTC",
		CandidateSlots: []admin.BookingPollCandidate{{ID: "c1", StartUTC: startUTC.Add(24 * time.Hour)}},
	})
	if err != nil {
		t.Fatalf("CreateBookingMeetingPoll: %v", err)
	}
	if _, err := p.SubmitBookingPollVote("", "q4-board", admin.BookingPollVote{
		VoterName: "Grace", VoterEmail: "grace@example.com", TimeZone: "UTC", Preferences: map[string]string{"c1": "preferred"},
	}); err != nil {
		t.Fatalf("SubmitBookingPollVote: %v", err)
	}
	if _, _, err := p.FinalizeBookingMeetingPoll(ctx, pr, poll.ID, "c1"); err != nil {
		t.Fatalf("FinalizeBookingMeetingPoll: %v", err)
	}

	// 4. V10 3-Way Staging Promotion: PreserveLiveOperationalData MUST protect live bookings, tickets & check-ins!
	stgEnv, err := p.CreateStagingEnvironment(ctx, pr, "v12-stg", "V12 Pricing Sandbox", "Update event title")
	if err != nil {
		t.Fatalf("CreateStagingEnvironment: %v", err)
	}
	stgPanel, okStg := p.StagingPanel("", stgEnv.ID)
	if !okStg || stgPanel == nil {
		t.Fatalf("StagingPanel failed for %s", stgEnv.ID)
	}
	evStaged := ev
	evStaged.Title = "RawGo Conference 2027 (Updated)"
	if _, err := stgPanel.SaveBookingEventSeries(ctx, pr, evStaged); err != nil {
		t.Fatalf("staged SaveBookingEventSeries: %v", err)
	}
	promRep, err := p.PromoteStagingEnvironment(ctx, pr, admin.StagingPromoteRequest{
		EnvID:                       stgEnv.ID,
		PreserveLiveOperationalData: true,
	})
	if err != nil {
		t.Fatalf("PromoteStagingEnvironment: %v", err)
	}
	if promRep.AppliedCount == 0 || promRep.PreservedLiveBookings < 2 {
		t.Fatalf("expected staged event promoted while preserving live bookings/tickets, got %+v", promRep)
	}
	var liveEv admin.BookingEventSeries
	foundEv := false
	for _, candidate := range p.ListBookingEvents("") {
		if candidate.ID == ev.ID {
			liveEv, foundEv = candidate, true
			break
		}
	}
	if !foundEv || liveEv.Title != "RawGo Conference 2027 (Updated)" {
		t.Fatalf("expected promoted event title on live, got %+v", liveEv)
	}
	if stats := p.ComputeBookingAnalytics(""); stats.ConfirmedCount != 1 || stats.TicketsCheckedIn != 1 {
		t.Fatalf("live operational appointment & checked-in ticket were NOT preserved! stats=%+v", stats)
	}

	// 5. HTTP Studio + Public Site + V10 Surrogate-Key Edge Cache + Strict CSP Audit
	for _, adminPath := range []string{
		"/admin/booking",
		"/admin/booking?view=day",
		"/admin/booking?view=table",
		"/admin/booking/availability",
		"/admin/booking/services",
		"/admin/booking/events",
		"/admin/booking/checkin",
		"/admin/booking/analytics",
	} {
		req := httptest.NewRequest(http.MethodGet, adminPath, nil)
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d", adminPath, rec.Code)
		}
		assertV12StrictCSP(t, adminPath, rec.Body.String())
	}

	// Wrap PublicSiteHandler with V10 Edge Cache (use unauthenticated public requests for anonymous cache testing)
	anonPanel, err := admin.New(admin.Config{
		BrandTitle:                 "Public Edge Test",
		Prefix:                     "/admin",
		CMS:                        p.CMS(),
		CSRFSecret:                 []byte("0123456789abcdef0123456789abcdef"),
		DisableCSRF:                true,
		DisableMandatoryAudit:      true,
		PublicDeliveryWithoutToken: true,
	})
	if err != nil {
		t.Fatalf("anonPanel: %v", err)
	}
	pubHandler := anonPanel.WrapPublicEdgeCache(anonPanel.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://events.rawgo.dev"}))

	// First request to /events/go-conf -> MISS, second -> HIT
	for step, wantStatus := range []string{"MISS", "HIT"} {
		req := httptest.NewRequest(http.MethodGet, "/events/go-conf", nil)
		rec := httptest.NewRecorder()
		pubHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("step %d GET /events/go-conf status=%d", step, rec.Code)
		}
		if got := rec.Header().Get("X-RawGo-Edge-Cache"); got != wantStatus {
			t.Fatalf("step %d expected X-RawGo-Edge-Cache=%s, got %q", step, wantStatus, got)
		}
		body := rec.Body.String()
		assertV12StrictCSP(t, "/events/go-conf", body)
		if !strings.Contains(body, `application/ld+json`) || !strings.Contains(body, "rg-seating-svg") {
			t.Fatalf("/events/go-conf missing Schema.org JSON-LD or SVG seating map")
		}
	}

	// Mutating the event on anonPanel surgically invalidates surrogate key "event:<id>" -> next request is MISS!
	liveEv.Summary = "Updated agenda!"
	if _, err := anonPanel.SaveBookingEventSeries(ctx, pr, liveEv); err != nil {
		t.Fatalf("anonPanel.SaveBookingEventSeries: %v", err)
	}
	reReq := httptest.NewRequest(http.MethodGet, "/events/go-conf", nil)
	reRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(reRec, reReq)
	if got := reRec.Header().Get("X-RawGo-Edge-Cache"); got != "MISS" {
		t.Fatalf("expected X-RawGo-Edge-Cache=MISS after surgical tag invalidation, got %q", got)
	}

	// Personalized Customer Portal & Provider Portal MUST strictly BYPASS edge cache!
	for _, bypassURL := range []string{"/portal/" + appt.PortalToken, "/provider/" + pv.PortalToken, "/polls/q4-board"} {
		req := httptest.NewRequest(http.MethodGet, bypassURL, nil)
		rec := httptest.NewRecorder()
		pubHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d", bypassURL, rec.Code)
		}
		if got := rec.Header().Get("X-RawGo-Edge-Cache"); got != "BYPASS" {
			t.Fatalf("expected X-RawGo-Edge-Cache=BYPASS on %s, got %q", bypassURL, got)
		}
		assertV12StrictCSP(t, bypassURL, rec.Body.String())
	}

	// Public /@clinic wizard + CalDAV PROPFIND + Signed .ics ETag 304
	wizReq := httptest.NewRequest(http.MethodGet, "/@clinic?tz="+url.QueryEscape("Pacific/Auckland"), nil)
	wizRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(wizRec, wizReq)
	if wizRec.Code != http.StatusOK {
		t.Fatalf("GET /@clinic status=%d", wizRec.Code)
	}
	assertV12StrictCSP(t, "/@clinic", wizRec.Body.String())

	caldavReq := httptest.NewRequest("PROPFIND", "/caldav/"+pv.Slug, nil)
	caldavRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(caldavRec, caldavReq)
	if caldavRec.Code != http.StatusMultiStatus {
		t.Fatalf("PROPFIND /caldav status=%d", caldavRec.Code)
	}

	feedTok, _ := anonPanel.SignBookingToken(admin.BookingSignedTokenClaims{
		Kind: "feed", SubjectID: pv.ID, Nonce: pv.FeedSecretNonce,
	})
	feedReq1 := httptest.NewRequest(http.MethodGet, "/cal/"+feedTok+".ics", nil)
	feedRec1 := httptest.NewRecorder()
	pubHandler.ServeHTTP(feedRec1, feedReq1)
	if feedRec1.Code != http.StatusOK || feedRec1.Header().Get("ETag") == "" {
		t.Fatalf("GET /cal/*.ics status=%d etag=%q", feedRec1.Code, feedRec1.Header().Get("ETag"))
	}
	feedReq2 := httptest.NewRequest(http.MethodGet, "/cal/"+feedTok+".ics", nil)
	feedReq2.Header.Set("If-None-Match", feedRec1.Header().Get("ETag"))
	feedRec2 := httptest.NewRecorder()
	pubHandler.ServeHTTP(feedRec2, feedReq2)
	if feedRec2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on matching ETag, got %d", feedRec2.Code)
	}
}

func TestV12AdversarialSecurityDSTRecurrenceAndIdempotency(t *testing.T) {
	ctx := context.Background()
	p, pr := newV12TestPanel(t)

	// 1. Midnight DST spring-forward (America/Santiago 2026-09-06 00:15) + 30-min DST (Australia/Lord_Howe) + BYDAY∩BYMONTHDAY=-1 + Split COUNT
	if _, err := admin.ResolveBookingWallTime("2026-09-06", "00:15", "America/Santiago", admin.BookingDSTReject); !errors.Is(err, admin.ErrBookingDSTGap) {
		t.Fatalf("expected ErrBookingDSTGap for Santiago midnight spring-forward, got %v", err)
	}
	shifted, err := admin.ResolveBookingWallTime("2026-09-06", "00:15", "America/Santiago", admin.BookingDSTCompatible)
	if err != nil || !shifted.IsDSTGap || shifted.Local.Hour() != 1 {
		t.Fatalf("expected Santiago shifted to 01:15 local, got %+v err=%v", shifted, err)
	}
	if _, err := admin.ResolveBookingWallTime("2026-10-04", "02:15", "Australia/Lord_Howe", admin.BookingDSTReject); !errors.Is(err, admin.ErrBookingDSTGap) {
		t.Fatalf("expected ErrBookingDSTGap for Lord Howe 30m spring-forward, got %v", err)
	}
	occs, err := admin.ExpandBookingRecurrenceWindow(admin.BookingRecurrenceSpec{
		StartDate: "2026-01-01", StartClock: "09:00", Duration: time.Hour, TimeZone: "UTC",
		RRULE: "FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYMONTHDAY=-1;COUNT=3",
	}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC), 10)
	if err != nil || len(occs) != 3 {
		t.Fatalf("expected 3 occurrences for BYDAY∩BYMONTHDAY=-1, got %d err=%v", len(occs), err)
	}
	before, after, err := admin.SplitBookingSeriesAt(admin.BookingRecurrenceSpec{
		StartDate: "2026-12-07", StartClock: "10:00", Duration: time.Hour, TimeZone: "UTC", RRULE: "FREQ=WEEKLY;COUNT=4",
	}, time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC), "14:00", time.Hour)
	if err != nil {
		t.Fatalf("SplitBookingSeriesAt: %v", err)
	}
	bOccs, _ := admin.ExpandBookingRecurrenceWindow(before, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC), 10)
	aOccs, _ := admin.ExpandBookingRecurrenceWindow(after, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC), 10)
	if len(bOccs)+len(aOccs) != 4 {
		t.Fatalf("expected SplitBookingSeriesAt to conserve COUNT=4, got %d + %d (after.RRULE=%q)", len(bOccs), len(aOccs), after.RRULE)
	}

	// 2. MinNoticeMins enforced on CreateBookingSlotHold + Cross-service PassID rejection + Reschedule cancelled rejection
	pv, _ := p.SaveBookingProvider(ctx, pr, admin.BookingProvider{
		Name: "Dr. Guard", Email: "guard@rawgo.dev", TimeZone: "UTC",
		WeeklyShifts: map[string][]admin.BookingShiftWindow{
			"sunday": {{StartClock: "00:00", EndClock: "23:59"}}, "monday": {{StartClock: "00:00", EndClock: "23:59"}},
			"tuesday": {{StartClock: "00:00", EndClock: "23:59"}}, "wednesday": {{StartClock: "00:00", EndClock: "23:59"}},
			"thursday": {{StartClock: "00:00", EndClock: "23:59"}}, "friday": {{StartClock: "00:00", EndClock: "23:59"}},
			"saturday": {{StartClock: "00:00", EndClock: "23:59"}},
		},
		Active: true,
	})
	svcA, _ := p.SaveBookingService(ctx, pr, admin.BookingService{
		Slug: "svc-a", Title: "Service A", DurationMins: 30, MinNoticeMins: 120, DepositMode: "none",
		ProviderIDs: []string{pv.ID}, Active: true,
	})
	svcB, _ := p.SaveBookingService(ctx, pr, admin.BookingService{
		Slug: "svc-b", Title: "Service B", DurationMins: 30, PriceMinor: 5000, DepositMode: "full",
		ProviderIDs: []string{pv.ID}, Active: true,
	})
	// Past or <120m slot hold MUST fail MinNoticeMins!
	tooSoon := time.Now().UTC().Add(30 * time.Minute).Truncate(30 * time.Minute)
	if _, err := p.CreateBookingSlotHold(ctx, "", "", svcA.ID, "1_on_1", "", "visitor@example.com", tooSoon, nil, 5*time.Minute); err == nil {
		t.Fatalf("expected CreateBookingSlotHold within MinNoticeMins=120 to be rejected")
	}

	planA, _ := p.SaveBookingPackagePlan(ctx, pr, admin.BookingPackagePlan{
		Title: "Service A 5-Pack", ServiceID: svcA.ID, TotalSessions: 5, PriceMinor: 0, ValidityDays: 90,
	})
	passA, _ := p.IssueCustomerPackagePass(ctx, "", planA.ID, "Pat", "pat@example.com")
	validSlot := time.Now().UTC().Add(6 * time.Hour).Truncate(30 * time.Minute)
	if _, err := p.ConfirmBookingAppointment(ctx, admin.ConfirmAppointmentInput{
		ServiceID: svcB.ID, StartUTC: validSlot, CustomerName: "Pat", CustomerEmail: "pat@example.com",
		CustomerTimeZone: "UTC", PassID: passA.ID,
	}); err == nil || !strings.Contains(err.Error(), "session pass invalid") {
		t.Fatalf("expected cross-service PassID redemption to fail, got %v", err)
	}
	tomorrowMidnightBoundary := time.Now().UTC().Truncate(24 * time.Hour).Add(47*time.Hour + 30*time.Minute) // tomorrow 23:30..00:00 UTC
	if _, err := p.ConfirmBookingAppointment(ctx, admin.ConfirmAppointmentInput{
		ServiceID: svcA.ID, StartUTC: tomorrowMidnightBoundary, CustomerName: "Midnight Pat", CustomerEmail: "midpat@example.com", CustomerTimeZone: "UTC",
	}); err != nil {
		t.Fatalf("expected 23:30..00:00 UTC slot on 00:00-23:59 provider to succeed, got %v", err)
	}

	apptA, err := p.ConfirmBookingAppointment(ctx, admin.ConfirmAppointmentInput{
		ServiceID: svcA.ID, StartUTC: validSlot, CustomerName: "Pat", CustomerEmail: "pat@example.com", CustomerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("ConfirmBookingAppointment: %v", err)
	}
	if _, _, err := p.CancelBookingAppointment(ctx, apptA.ID, time.Now().UTC()); err != nil {
		t.Fatalf("CancelBookingAppointment: %v", err)
	}
	if _, err := p.RescheduleBookingAppointment(ctx, apptA.ID, validSlot.Add(2*time.Hour)); err == nil || !strings.Contains(err.Error(), "cannot reschedule a cancelled appointment") {
		t.Fatalf("expected RescheduleBookingAppointment on cancelled booking to fail, got %v", err)
	}

	// 3. Duplicate seat ["A-1","A-1"] block, Waitlist sold-seat collision block, CancelBookingTicketOrder idempotency, and Portal IDOR 403
	ven, _ := p.SaveBookingVenue(ctx, pr, admin.BookingVenue{
		Name: "Sec Hall", TimeZone: "UTC", Capacity: 3,
		Seats: []admin.BookingVenueSeat{{ID: "A-1", Label: "A-1"}, {ID: "A-2", Label: "A-2"}, {ID: "A-3", Label: "A-3"}},
	})
	ev, _ := p.SaveBookingEventSeries(ctx, pr, admin.BookingEventSeries{
		Slug: "sec-gala", Title: "Security Gala", Format: "in_person", VenueID: ven.ID,
		FireCodeCapacity: 2, AllowWaitlist: true, AllowRSVP: true,
		Recurrence:  admin.BookingRecurrenceSpec{StartDate: "2027-08-20", StartClock: "18:00", Duration: 3 * time.Hour, TimeZone: "UTC"},
		TicketTiers: []admin.BookingTicketTier{{ID: "vip", Name: "VIP", PriceMinor: 0, Capacity: 2, ReservedSeating: true}},
		Status:      "published",
	})
	if _, _, dupErr := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		EventID: ev.ID, TierQuantities: map[string]int{"vip": 2}, SeatIDs: []string{"A-1", "A-1"},
		BuyerName: "Dup", BuyerEmail: "dup@example.com", BuyerTimeZone: "UTC",
	}); !errors.Is(dupErr, admin.ErrBookingSlotConflict) {
		t.Fatalf("expected duplicate seat [A-1, A-1] rejection, got %v", dupErr)
	}

	_, tkts1, err := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		EventID: ev.ID, TierQuantities: map[string]int{"vip": 1}, SeatIDs: []string{"A-1"},
		BuyerName: "Victim Alice", BuyerEmail: "alice@example.com", BuyerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("ord1: %v", err)
	}
	ord2, _, err := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		EventID: ev.ID, TierQuantities: map[string]int{"vip": 1}, SeatIDs: []string{"A-2"},
		BuyerName: "Attacker Mallory", BuyerEmail: "mallory@example.com", BuyerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("ord2: %v", err)
	}
	_, _ = p.JoinBookingWaitlist("", ev.ID, "", "vip", "Waitlist1", "w1@example.com", 1)
	_, _ = p.JoinBookingWaitlist("", ev.ID, "", "vip", "Waitlist2", "w2@example.com", 1)

	// Cancel ord2 twice: 1st call promotes Waitlist1; 2nd call MUST be idempotent (no second waitlist promotion or SoldCount underflow)!
	_, prom1, err := p.CancelBookingTicketOrder(ctx, ord2.ID, time.Now().UTC())
	if err != nil || prom1 == nil {
		t.Fatalf("1st CancelBookingTicketOrder expected waitlist promotion, got prom=%+v err=%v", prom1, err)
	}
	_, prom2, err := p.CancelBookingTicketOrder(ctx, ord2.ID, time.Now().UTC())
	if err != nil || prom2 != nil {
		t.Fatalf("2nd CancelBookingTicketOrder must be idempotent with nil promotion, got prom=%+v err=%v", prom2, err)
	}

	// Waitlist1 attempting to claim already-sold seat A-1 MUST be rejected!
	if _, _, stealErr := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		WaitlistToken: prom1.ClaimToken, SeatIDs: []string{"A-1"},
		BuyerName: "Waitlist1", BuyerEmail: "w1@example.com", BuyerTimeZone: "UTC",
	}); !errors.Is(stealErr, admin.ErrBookingSlotConflict) {
		t.Fatalf("expected waitlist claim on sold seat A-1 to fail with ErrBookingSlotConflict, got %v", stealErr)
	}

	// Portal BOLA/IDOR check: Mallory uses ord2.PortalToken to attempt transferring Alice's ticket (tkts1[0].ID) -> MUST return 403 Forbidden!
	pubSite := p.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://events.rawgo.dev"})
	idorForm := url.Values{
		"portal_action": {"transfer_ticket"},
		"ticket_id":     {tkts1[0].ID},
		"new_name":      {"Hijacked"},
		"new_email":     {"mallory@evil.example"},
	}
	idorReq := httptest.NewRequest(http.MethodPost, "/portal/"+ord2.PortalToken, strings.NewReader(idorForm.Encode()))
	idorReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	idorRec := httptest.NewRecorder()
	pubSite.ServeHTTP(idorRec, idorReq)
	if idorRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on cross-order portal transfer_ticket IDOR, got %d", idorRec.Code)
	}
	stillAlice, _, _ := p.GetBookingTicketWithEvent(tkts1[0].ID)
	if stillAlice.AttendeeEmail != "alice@example.com" {
		t.Fatalf("ticket ownership was mutated by IDOR! got %+v", stillAlice)
	}

	// 4. Routing Form Open-Redirect Block + Unauthenticated CalDAV POST 403 + Honeypot 422
	_, _ = p.SaveBookingRoutingForm(ctx, pr, admin.BookingRoutingForm{
		Slug: "evil-route", Title: "Evil Route", Active: true,
		Fields:            []admin.FieldSpec{{Name: "q", Label: "Q", Type: admin.FieldText}},
		Rules:             []admin.BookingRoutingRule{{Field: "q", Operator: "eq", Value: "ext", TargetURL: "https://evil.example/phish"}},
		FallbackTargetURL: "//evil.example/proto",
	})
	rtForm := url.Values{"q": {"ext"}}
	rtReq := httptest.NewRequest(http.MethodPost, "/routing/evil-route", strings.NewReader(rtForm.Encode()))
	rtReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rtRec := httptest.NewRecorder()
	pubSite.ServeHTTP(rtRec, rtReq)
	if loc := rtRec.Header().Get("Location"); loc != "/events" {
		t.Fatalf("expected unsafe external routing target to fall back to /events, got status=%d Location=%q", rtRec.Code, loc)
	}

	// Anonymous public handler (no operator session) must reject unauthenticated CalDAV POST with 403
	anonP, _ := admin.New(admin.Config{
		BrandTitle: "Anon Public", Prefix: "/admin", CMS: p.CMS(),
		CSRFSecret: []byte("0123456789abcdef0123456789abcdef"), DisableCSRF: true, DisableMandatoryAudit: true,
	})
	anonPub := anonP.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://events.rawgo.dev"})
	cdPostRec := httptest.NewRecorder()
	anonPub.ServeHTTP(cdPostRec, httptest.NewRequest(http.MethodPost, "/caldav/"+pv.Slug, strings.NewReader("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nEND:VCALENDAR\r\n")))
	if cdPostRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on unauthenticated CalDAV POST, got %d", cdPostRec.Code)
	}

	hpPost := url.Values{"event_action": {"rsvp"}, "attendee_name": {"Bot"}, "attendee_email": {"bot@spam.example"}, "_hp_website_url": {"http://spam.invalid"}}
	hpReq := httptest.NewRequest(http.MethodPost, "/events/sec-gala", strings.NewReader(hpPost.Encode()))
	hpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hpRec := httptest.NewRecorder()
	anonPub.ServeHTTP(hpRec, hpReq)
	if hpRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 Unprocessable Entity on event RSVP honeypot, got %d", hpRec.Code)
	}
}

type spyStorageObjectCMSBackend struct {
	fullStateCalls  atomic.Int64
	storageObjCalls atomic.Int64
}

func (s *spyStorageObjectCMSBackend) LoadCMSState(_ context.Context, _ *admin.CMSState) error {
	return nil
}

func (s *spyStorageObjectCMSBackend) PersistCMSState(_ context.Context, _ *admin.CMSState) error {
	s.fullStateCalls.Add(1)
	return nil
}

func (s *spyStorageObjectCMSBackend) PersistStorageObject(_ context.Context, _ string, _ *admin.StorageObjectRecord) error {
	s.storageObjCalls.Add(1)
	return nil
}

func extractHiddenPortalCSRF(t *testing.T, htmlBody string) string {
	t.Helper()
	const marker = `name="_portal_csrf" value="`
	idx := strings.Index(htmlBody, marker)
	if idx < 0 {
		t.Fatalf("expected _portal_csrf hidden input in portal HTML")
	}
	rest := htmlBody[idx+len(marker):]
	end := strings.IndexByte(rest, '"')
	if end <= 0 {
		t.Fatalf("malformed _portal_csrf value in portal HTML")
	}
	return rest[:end]
}

func TestV12Round2StagingCountersPortalsOpenAPIAndBackupChunkPerf(t *testing.T) {
	ctx := context.Background()
	spyBackend := &spyStorageObjectCMSBackend{}
	pr := &admin.Principal{
		ID:           "op_r2",
		Name:         "Ada Operator",
		Email:        "ada@rawgo.dev",
		IsSuperAdmin: true,
	}
	p, err := admin.New(admin.Config{
		BrandTitle:                 "RawGo Round2 Audit",
		Prefix:                     "/admin",
		DataDir:                    t.TempDir(),
		CMSBackend:                 spyBackend,
		CSRFSecret:                 []byte("0123456789abcdef0123456789abcdef"),
		DisableCSRF:                true,
		DisableMandatoryAudit:      false,
		PublicDeliveryWithoutToken: true,
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return pr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	pubSite := p.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://events.rawgo.dev"})

	// =========================================================================
	// GAP A: V10 3-Way Staging PreserveLiveOperationalData Live Counter Merge
	//        + ensureV12MapsLocked + PreservedLiveCounts["bookings"]
	// =========================================================================
	allDays := map[string][]admin.BookingShiftWindow{
		"monday":    {{StartClock: "00:00", EndClock: "23:59"}},
		"tuesday":   {{StartClock: "00:00", EndClock: "23:59"}},
		"wednesday": {{StartClock: "00:00", EndClock: "23:59"}},
		"thursday":  {{StartClock: "00:00", EndClock: "23:59"}},
		"friday":    {{StartClock: "00:00", EndClock: "23:59"}},
		"saturday":  {{StartClock: "00:00", EndClock: "23:59"}},
		"sunday":    {{StartClock: "00:00", EndClock: "23:59"}},
	}
	provA, err := p.SaveBookingProvider(ctx, pr, admin.BookingProvider{
		Name: "Dr. Alice Host", Email: "alice-host@rawgo.dev", Bio: "Original Bio", TimeZone: "UTC",
		WeeklyShifts: allDays, Active: true,
	})
	if err != nil {
		t.Fatalf("SaveBookingProvider A: %v", err)
	}
	provB, err := p.SaveBookingProvider(ctx, pr, admin.BookingProvider{
		Name: "Dr. Bob Host", Email: "bob-host@rawgo.dev", Bio: "Bob Bio", TimeZone: "UTC",
		WeeklyShifts: allDays, Active: true,
	})
	if err != nil {
		t.Fatalf("SaveBookingProvider B: %v", err)
	}
	svcA, err := p.SaveBookingService(ctx, pr, admin.BookingService{
		Slug: "consult-a", Title: "Consult A", DurationMins: 30, PriceMinor: 0, Currency: "USD",
		ProviderIDs: []string{provA.ID}, Active: true,
	})
	if err != nil {
		t.Fatalf("SaveBookingService A: %v", err)
	}
	if _, err := p.SaveBookingService(ctx, pr, admin.BookingService{
		Slug: "consult-b", Title: "Consult B", DurationMins: 30, PriceMinor: 0, Currency: "USD",
		ProviderIDs: []string{provB.ID}, Active: true,
	}); err != nil {
		t.Fatalf("SaveBookingService B: %v", err)
	}
	evSeries, err := p.SaveBookingEventSeries(ctx, pr, admin.BookingEventSeries{
		Slug: "systems-conf", Title: "Systems Conf v1", Summary: "Original Summary", Format: "in_person",
		Recurrence: admin.BookingRecurrenceSpec{StartDate: "2027-09-10", StartClock: "09:00", Duration: 4 * time.Hour, TimeZone: "UTC"},
		TicketTiers: []admin.BookingTicketTier{
			{ID: "vip", Name: "VIP Pass", Kind: "vip", PriceMinor: 0, Currency: "USD", Capacity: 10},
		},
		AllowWaitlist: true,
		Status:        "published",
	})
	if err != nil {
		t.Fatalf("SaveBookingEventSeries: %v", err)
	}
	promo, err := p.SaveBookingPromoCode(ctx, pr, admin.BookingPromoCode{
		Code: "LAUNCH20", EventID: evSeries.ID, DiscountMode: "percent", DiscountValue: 20, MaxUses: 10, Active: true,
	})
	if err != nil {
		t.Fatalf("SaveBookingPromoCode: %v", err)
	}

	// Fork V10 Staging Environment while SoldCount=0, UsedCount=0, LastAssignedAt=zero, ExternalBusy=empty
	stgEnv, err := p.CreateStagingEnvironment(ctx, pr, "Q4 Booking Redesign", "q4-booking-redesign", "Edit copy while live sells")
	if err != nil {
		t.Fatalf("CreateStagingEnvironment: %v", err)
	}
	stgPanel, okStg := p.StagingPanel("", stgEnv.ID)
	if !okStg || stgPanel.CMS().BookingEvents == nil || stgPanel.CMS().BookingOrders == nil || stgPanel.CMS().BookingWaitlist == nil {
		t.Fatalf("expected StagingPanel with non-nil V12 maps via ensureV12MapsLocked")
	}

	// Live operational traffic occurs in production AFTER staging fork:
	// 1. Sell 3 VIP tickets using LAUNCH20 promo (SoldCount -> 3, UsedCount -> 1)
	liveOrd, _, err := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		EventID: evSeries.ID, TierQuantities: map[string]int{"vip": 3}, PromoCode: "LAUNCH20",
		BuyerName: "Live Buyer", BuyerEmail: "buyer@live.example", BuyerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("ConfirmBookingTicketOrder live: %v", err)
	}
	// 2. Book appointment on provA (updates live provA.LastAssignedAt)
	apptSlotA := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Hour)
	apptForA, err := p.ConfirmBookingAppointment(ctx, admin.ConfirmAppointmentInput{
		ServiceID: svcA.ID, StartUTC: apptSlotA, CustomerName: "Client One", CustomerEmail: "c1@example.com",
		CustomerTimeZone: "UTC", IntakeFields: admin.Record{"symptoms": "migraine"},
	})
	if err != nil {
		t.Fatalf("ConfirmBookingAppointment provA: %v", err)
	}
	// 3. Push external busy block onto provA via authenticated CalDAV PUT
	busyICS := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:ext-busy-1\r\nDTSTART:20271001T120000Z\r\nDTEND:20271001T130000Z\r\nSUMMARY:External Clinic Block\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	calPutReq := httptest.NewRequest(http.MethodPut, "/caldav/"+provA.Slug, strings.NewReader(busyICS))
	calPutRec := httptest.NewRecorder()
	pubSite.ServeHTTP(calPutRec, calPutReq)
	if calPutRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 NoContent on CalDAV PUT, got %d", calPutRec.Code)
	}

	// Meanwhile in Staging: operator edits event Title/Summary, promo DiscountValue, and provA Bio
	stgEv := evSeries
	stgEv.Title = "Systems Conf v2 (Staged)"
	stgEv.Summary = "Updated Summary From Staging"
	if _, err := stgPanel.SaveBookingEventSeries(ctx, pr, stgEv); err != nil {
		t.Fatalf("stg SaveBookingEventSeries: %v", err)
	}
	stgPromo := promo
	stgPromo.DiscountValue = 35
	if _, err := stgPanel.SaveBookingPromoCode(ctx, pr, stgPromo); err != nil {
		t.Fatalf("stg SaveBookingPromoCode: %v", err)
	}
	stgProvA := provA
	stgProvA.Bio = "Updated Bio From Staging"
	if _, err := stgPanel.SaveBookingProvider(ctx, pr, stgProvA); err != nil {
		t.Fatalf("stg SaveBookingProvider: %v", err)
	}

	diffRep, err := p.DiffStagingEnvironment(ctx, pr, stgEnv.ID)
	if err != nil {
		t.Fatalf("DiffStagingEnvironment: %v", err)
	}
	if diffRep.PreservedLiveCounts["bookings"] < 5 {
		t.Fatalf("expected PreservedLiveCounts[bookings] >= 5 (1 order + 3 tickets + 1 appointment), got %+v", diffRep.PreservedLiveCounts)
	}
	if diffRep.ConflictCount != 0 {
		t.Fatalf("expected 0 false conflicts when live only changed operational counters, got %d: %+v", diffRep.ConflictCount, diffRep.Changes)
	}

	promRep, err := p.PromoteStagingEnvironment(ctx, pr, admin.StagingPromoteRequest{
		EnvID:                       stgEnv.ID,
		PreserveLiveOperationalData: true,
	})
	if err != nil {
		t.Fatalf("PromoteStagingEnvironment: %v", err)
	}
	if promRep.PreservedLiveBookings < 5 {
		t.Fatalf("expected PreservedLiveBookings >= 5, got %d", promRep.PreservedLiveBookings)
	}

	// Verify live counters/fields were preserved while staged structural edits landed!
	afterEvents := p.ListBookingEvents("")
	if len(afterEvents) != 1 || afterEvents[0].Title != "Systems Conf v2 (Staged)" || afterEvents[0].TicketTiers[0].SoldCount != 3 {
		t.Fatalf("expected promoted event title + preserved SoldCount=3, got %+v", afterEvents)
	}
	afterPromos := p.ListBookingPromos("")
	if len(afterPromos) != 1 || afterPromos[0].DiscountValue != 35 || afterPromos[0].UsedCount != 1 {
		t.Fatalf("expected promoted promo DiscountValue=35 + preserved UsedCount=1, got %+v", afterPromos)
	}
	var liveProvAAfter admin.BookingProvider
	for _, pv := range p.ListBookingProviders("") {
		if pv.ID == provA.ID {
			liveProvAAfter = pv
		}
	}
	if liveProvAAfter.Bio != "Updated Bio From Staging" || liveProvAAfter.LastAssignedAt.IsZero() || len(liveProvAAfter.ExternalBusy) != 1 || liveProvAAfter.PortalToken != provA.PortalToken || liveProvAAfter.FeedSecretNonce != provA.FeedSecretNonce {
		t.Fatalf("expected promoted Bio + preserved live provider operational fields, got %+v", liveProvAAfter)
	}

	// True 3-way conflict with AllowOverwriteConflicts=true + PreserveLiveOperationalData=true MUST ALSO preserve SoldCount!
	liveEvConflict := afterEvents[0]
	liveEvConflict.Summary = "Hotfix Summary In Production"
	if _, err := p.SaveBookingEventSeries(ctx, pr, liveEvConflict); err != nil {
		t.Fatalf("live conflict SaveBookingEventSeries: %v", err)
	}
	if _, _, err := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		EventID: evSeries.ID, TierQuantities: map[string]int{"vip": 1},
		BuyerName: "Fourth Buyer", BuyerEmail: "b4@live.example", BuyerTimeZone: "UTC",
	}); err != nil {
		t.Fatalf("4th live ticket: %v", err)
	}
	stgEvConflict := stgEv
	stgEvConflict.Title = "Systems Conf v3 (Force Overwrite)"
	stgEvConflict.Summary = "Staged Summary v3"
	if _, err := stgPanel.SaveBookingEventSeries(ctx, pr, stgEvConflict); err != nil {
		t.Fatalf("stg conflict SaveBookingEventSeries: %v", err)
	}
	diffConflict, err := p.DiffStagingEnvironment(ctx, pr, stgEnv.ID)
	if err != nil || diffConflict.ConflictCount != 1 {
		t.Fatalf("expected 1 true 3-way conflict on booking_events, got count=%d err=%v", diffConflict.ConflictCount, err)
	}
	if _, err := p.PromoteStagingEnvironment(ctx, pr, admin.StagingPromoteRequest{
		EnvID:                       stgEnv.ID,
		AllowOverwriteConflicts:     true,
		PreserveLiveOperationalData: true,
	}); err != nil {
		t.Fatalf("PromoteStagingEnvironment overwrite conflict: %v", err)
	}
	afterOverwrite := p.ListBookingEvents("")
	if afterOverwrite[0].Title != "Systems Conf v3 (Force Overwrite)" || afterOverwrite[0].TicketTiers[0].SoldCount != 4 {
		t.Fatalf("expected overwritten Title + preserved SoldCount=4, got %+v", afterOverwrite[0])
	}
	_ = liveOrd

	// =========================================================================
	// GAP B: Customer Magic-Link Portal & Staff/Provider Portal + _portal_csrf
	// =========================================================================
	// 1. Customer Portal GET + strict CSP + gated .ics & PDF Invoice downloads
	custGetRec := httptest.NewRecorder()
	pubSite.ServeHTTP(custGetRec, httptest.NewRequest(http.MethodGet, "/portal/"+apptForA.PortalToken, nil))
	if custGetRec.Code != http.StatusOK || !strings.Contains(custGetRec.Body.String(), `value="reschedule_appointment"`) || !strings.Contains(custGetRec.Body.String(), "/invite.ics") || !strings.Contains(custGetRec.Body.String(), "/invoice.pdf") {
		t.Fatalf("expected customer portal reschedule UI + .ics + invoice.pdf links, got code=%d body=%s", custGetRec.Code, custGetRec.Body.String())
	}
	assertV12StrictCSP(t, "customer-portal-get", custGetRec.Body.String())
	apptCSRF := extractHiddenPortalCSRF(t, custGetRec.Body.String())

	// Gated .ics & PDF Invoice downloads succeed with valid token, 403 on tampered token
	icsDlRec := httptest.NewRecorder()
	pubSite.ServeHTTP(icsDlRec, httptest.NewRequest(http.MethodGet, "/portal/"+apptForA.PortalToken+"/invite.ics", nil))
	if icsDlRec.Code != http.StatusOK || !strings.Contains(icsDlRec.Header().Get("Content-Type"), "text/calendar") || !strings.Contains(icsDlRec.Body.String(), "BEGIN:VCALENDAR") {
		t.Fatalf("expected 200 text/calendar .ics download, got code=%d ct=%q", icsDlRec.Code, icsDlRec.Header().Get("Content-Type"))
	}
	invDlRec := httptest.NewRecorder()
	pubSite.ServeHTTP(invDlRec, httptest.NewRequest(http.MethodGet, "/portal/"+apptForA.PortalToken+"/invoice.pdf", nil))
	if invDlRec.Code != http.StatusOK || invDlRec.Header().Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(invDlRec.Body.Bytes(), []byte("%PDF-1.7")) {
		t.Fatalf("expected 200 %s invoice download, got code=%d ct=%q", "%PDF-1.7", invDlRec.Code, invDlRec.Header().Get("Content-Type"))
	}
	badDlRec := httptest.NewRecorder()
	pubSite.ServeHTTP(badDlRec, httptest.NewRequest(http.MethodGet, "/portal/"+apptForA.PortalToken+"tampered/invoice.pdf", nil))
	if badDlRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for tampered portal invoice download, got %d", badDlRec.Code)
	}

	// Portal CSRF & Sec-Fetch-Site: missing _portal_csrf, cross-token _portal_csrf, and Sec-Fetch-Site: cross-site MUST all return 403!
	newSlotA := apptSlotA.Add(2 * time.Hour)
	noCSRFForm := url.Values{"portal_action": {"reschedule_appointment"}, "new_start_utc": {newSlotA.Format(time.RFC3339)}}
	noCSRFReq := httptest.NewRequest(http.MethodPost, "/portal/"+apptForA.PortalToken, strings.NewReader(noCSRFForm.Encode()))
	noCSRFReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noCSRFRec := httptest.NewRecorder()
	pubSite.ServeHTTP(noCSRFRec, noCSRFReq)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when _portal_csrf is missing, got %d", noCSRFRec.Code)
	}

	otherCSRF := p.IssueBookingPortalCSRFToken(liveOrd.PortalToken)
	wrongCSRFForm := url.Values{"_portal_csrf": {otherCSRF}, "portal_action": {"reschedule_appointment"}, "new_start_utc": {newSlotA.Format(time.RFC3339)}}
	wrongCSRFReq := httptest.NewRequest(http.MethodPost, "/portal/"+apptForA.PortalToken, strings.NewReader(wrongCSRFForm.Encode()))
	wrongCSRFReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wrongCSRFRec := httptest.NewRecorder()
	pubSite.ServeHTTP(wrongCSRFRec, wrongCSRFReq)
	if wrongCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when _portal_csrf belongs to a different portal token, got %d", wrongCSRFRec.Code)
	}

	crossSiteForm := url.Values{"_portal_csrf": {apptCSRF}, "portal_action": {"reschedule_appointment"}, "new_start_utc": {newSlotA.Format(time.RFC3339)}}
	crossSiteReq := httptest.NewRequest(http.MethodPost, "/portal/"+apptForA.PortalToken, strings.NewReader(crossSiteForm.Encode()))
	crossSiteReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	crossSiteReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossSiteRec := httptest.NewRecorder()
	pubSite.ServeHTTP(crossSiteRec, crossSiteReq)
	if crossSiteRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on Sec-Fetch-Site: cross-site portal POST, got %d", crossSiteRec.Code)
	}

	// Valid 1-click Reschedule succeeds (303 SeeOther) and updates StartUTC
	okReschedReq := httptest.NewRequest(http.MethodPost, "/portal/"+apptForA.PortalToken, strings.NewReader(crossSiteForm.Encode()))
	okReschedReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	okReschedRec := httptest.NewRecorder()
	pubSite.ServeHTTP(okReschedRec, okReschedReq)
	if okReschedRec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 SeeOther on valid 1-click reschedule, got %d: %s", okReschedRec.Code, okReschedRec.Body.String())
	}
	rescheduledAppt, okAppt, _, _ := p.GetBookingAppointmentOrOrder(apptForA.ID)
	if !okAppt || !rescheduledAppt.StartUTC.Equal(newSlotA) || rescheduledAppt.Status != "confirmed" || rescheduledAppt.Version < 2 {
		t.Fatalf("expected rescheduled appointment at %s (Version>=2), got %+v", newSlotA, rescheduledAppt)
	}

	// Reschedule Notice Cutoff Enforcement: MinRescheduleNoticeMins=1440 (24h) on an appointment <6h away -> 409 + role="alert" banner!
	svcCutoff, err := p.SaveBookingService(ctx, pr, admin.BookingService{
		Slug: "strict-cutoff", Title: "Strict Notice Service", DurationMins: 30, PriceMinor: 0, Currency: "USD",
		MinRescheduleNoticeMins: 1440, ProviderIDs: []string{provB.ID}, Active: true,
	})
	if err != nil {
		t.Fatalf("SaveBookingService cutoff: %v", err)
	}
	soonStart := time.Now().UTC().Add(2 * time.Hour).Truncate(15 * time.Minute)
	if soonStart.Add(30*time.Minute).Day() != soonStart.Day() || soonStart.Hour() >= 23 {
		// Avoid straddling 23:30-00:30 UTC midnight shift boundary when tests run at 21:30-21:59 UTC.
		soonStart = time.Date(soonStart.Year(), soonStart.Month(), soonStart.Day(), 0, 0, 0, 0, time.UTC).Add(26 * time.Hour)
	}
	apptForB, err := p.ConfirmBookingAppointment(ctx, admin.ConfirmAppointmentInput{
		ServiceID: svcCutoff.ID, StartUTC: soonStart, CustomerName: "Client Two", CustomerEmail: "c2@example.com", CustomerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("ConfirmBookingAppointment provB: %v", err)
	}
	cutoffCSRF := p.IssueBookingPortalCSRFToken(apptForB.PortalToken)
	cutoffForm := url.Values{
		"_portal_csrf":  {cutoffCSRF},
		"portal_action": {"reschedule_appointment"},
		"new_start_utc": {soonStart.Add(24 * time.Hour).Format(time.RFC3339)},
	}
	cutoffReq := httptest.NewRequest(http.MethodPost, "/portal/"+apptForB.PortalToken, strings.NewReader(cutoffForm.Encode()))
	cutoffReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cutoffRec := httptest.NewRecorder()
	pubSite.ServeHTTP(cutoffRec, cutoffReq)
	if cutoffRec.Code != http.StatusConflict || !strings.Contains(cutoffRec.Body.String(), `role="alert"`) || !strings.Contains(cutoffRec.Body.String(), "notice cutoff") {
		t.Fatalf("expected 409 Conflict with visible role=alert notice cutoff banner, got code=%d body=%s", cutoffRec.Code, cutoffRec.Body.String())
	}
	assertV12StrictCSP(t, "customer-portal-cutoff-alert", cutoffRec.Body.String())

	// Waitlist Portal (isWaitlist) + 1-Click Claim (portal_action=claim_waitlist)
	tinyEv, err := p.SaveBookingEventSeries(ctx, pr, admin.BookingEventSeries{
		Slug: "intimate-workshop", Title: "Intimate Workshop", Format: "in_person",
		FireCodeCapacity: 1, AllowWaitlist: true, Status: "published",
		Recurrence:  admin.BookingRecurrenceSpec{StartDate: "2027-11-12", StartClock: "15:00", Duration: 2 * time.Hour, TimeZone: "UTC"},
		TicketTiers: []admin.BookingTicketTier{{ID: "seat", Name: "Workshop Seat", PriceMinor: 0, Currency: "USD", Capacity: 1}},
	})
	if err != nil {
		t.Fatalf("SaveBookingEventSeries tinyEv: %v", err)
	}
	firstOrd, _, err := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		EventID: tinyEv.ID, TierQuantities: map[string]int{"seat": 1}, BuyerName: "First", BuyerEmail: "first@example.com", BuyerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("firstOrd: %v", err)
	}
	wlEntry, err := p.JoinBookingWaitlist("", tinyEv.ID, "", "seat", "Waiter Nina", "nina@example.com", 1)
	if err != nil || wlEntry.PortalToken == "" {
		t.Fatalf("JoinBookingWaitlist expected PortalToken, got %+v err=%v", wlEntry, err)
	}
	if _, promWL, err := p.CancelBookingTicketOrder(ctx, firstOrd.ID, time.Now().UTC()); err != nil || promWL == nil || promWL.Status != "offered" {
		t.Fatalf("expected waitlist promotion to offered, got prom=%+v err=%v", promWL, err)
	}
	wlGetRec := httptest.NewRecorder()
	pubSite.ServeHTTP(wlGetRec, httptest.NewRequest(http.MethodGet, "/portal/"+wlEntry.PortalToken, nil))
	if wlGetRec.Code != http.StatusOK || !strings.Contains(wlGetRec.Body.String(), `value="claim_waitlist"`) {
		t.Fatalf("expected waitlist claim UI on /portal/{wl.PortalToken}, got code=%d body=%s", wlGetRec.Code, wlGetRec.Body.String())
	}
	assertV12StrictCSP(t, "customer-portal-waitlist", wlGetRec.Body.String())
	wlCSRF := extractHiddenPortalCSRF(t, wlGetRec.Body.String())

	wlClaimForm := url.Values{
		"_portal_csrf":  {wlCSRF},
		"portal_action": {"claim_waitlist"},
		"buyer_name":    {"Waiter Nina"},
		"buyer_email":   {"nina@example.com"},
	}
	wlClaimReq := httptest.NewRequest(http.MethodPost, "/portal/"+wlEntry.PortalToken, strings.NewReader(wlClaimForm.Encode()))
	wlClaimReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wlClaimRec := httptest.NewRecorder()
	pubSite.ServeHTTP(wlClaimRec, wlClaimReq)
	if wlClaimRec.Code != http.StatusSeeOther || !strings.HasPrefix(wlClaimRec.Header().Get("Location"), "/portal/") {
		t.Fatalf("expected 303 redirect to claimed order portal, got code=%d loc=%q body=%s", wlClaimRec.Code, wlClaimRec.Header().Get("Location"), wlClaimRec.Body.String())
	}

	// 2. Staff / Provider Portal: Weekly Working Hours + Client Notes + Cross-Provider BOLA 403
	pvGetRec := httptest.NewRecorder()
	pubSite.ServeHTTP(pvGetRec, httptest.NewRequest(http.MethodGet, "/provider/"+provA.PortalToken, nil))
	if pvGetRec.Code != http.StatusOK || !strings.Contains(pvGetRec.Body.String(), "My Weekly Working Hours") || !strings.Contains(pvGetRec.Body.String(), "migraine") {
		t.Fatalf("expected provider portal with working hours & intake fields, got code=%d body=%s", pvGetRec.Code, pvGetRec.Body.String())
	}
	assertV12StrictCSP(t, "provider-portal-get", pvGetRec.Body.String())
	pvACSRF := extractHiddenPortalCSRF(t, pvGetRec.Body.String())

	// Provider A updates their own weekly working hours
	hoursForm := url.Values{
		"_portal_csrf":       {pvACSRF},
		"portal_action":      {"update_working_hours"},
		"_hours_form":        {"1"},
		"day_monday_enabled": {"1"},
		"day_monday_start":   {"08:30"},
		"day_monday_end":     {"16:30"},
	}
	hoursReq := httptest.NewRequest(http.MethodPost, "/provider/"+provA.PortalToken, strings.NewReader(hoursForm.Encode()))
	hoursReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hoursRec := httptest.NewRecorder()
	pubSite.ServeHTTP(hoursRec, hoursReq)
	if hoursRec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on valid update_working_hours, got %d: %s", hoursRec.Code, hoursRec.Body.String())
	}
	for _, pv := range p.ListBookingProviders("") {
		if pv.ID == provA.ID {
			if len(pv.WeeklyShifts["monday"]) != 1 || pv.WeeklyShifts["monday"][0].StartClock != "08:30" || len(pv.WeeklyShifts["sunday"]) != 0 {
				t.Fatalf("unexpected updated WeeklyShifts on provA: %+v", pv.WeeklyShifts)
			}
		}
		if pv.ID == provB.ID && len(pv.WeeklyShifts["sunday"]) != 1 {
			t.Fatalf("provB WeeklyShifts must not be altered by provA: %+v", pv.WeeklyShifts)
		}
	}

	// Invalid working hours (start >= end) returns 422 with alert banner
	badHoursForm := url.Values{
		"_portal_csrf":       {pvACSRF},
		"portal_action":      {"update_working_hours"},
		"day_monday_enabled": {"1"},
		"day_monday_start":   {"18:00"},
		"day_monday_end":     {"09:00"},
	}
	badHoursReq := httptest.NewRequest(http.MethodPost, "/provider/"+provA.PortalToken, strings.NewReader(badHoursForm.Encode()))
	badHoursReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badHoursRec := httptest.NewRecorder()
	pubSite.ServeHTTP(badHoursRec, badHoursReq)
	if badHoursRec.Code != http.StatusUnprocessableEntity || !strings.Contains(badHoursRec.Body.String(), `role="alert"`) {
		t.Fatalf("expected 422 on invalid working hours, got %d", badHoursRec.Code)
	}
	assertV12StrictCSP(t, "provider-portal-bad-hours", badHoursRec.Body.String())

	// Provider A saves client notes on own assigned appointment (apptForA) -> 303 SeeOther
	notesOKForm := url.Values{
		"_portal_csrf":   {pvACSRF},
		"portal_action":  {"save_client_notes"},
		"appointment_id": {apptForA.ID},
		"provider_notes": {"Patient responded well; follow-up in 14 days."},
	}
	notesOKReq := httptest.NewRequest(http.MethodPost, "/provider/"+provA.PortalToken, strings.NewReader(notesOKForm.Encode()))
	notesOKReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	notesOKRec := httptest.NewRecorder()
	pubSite.ServeHTTP(notesOKRec, notesOKReq)
	if notesOKRec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on valid save_client_notes, got %d", notesOKRec.Code)
	}
	updatedApptA, _, _, _ := p.GetBookingAppointmentOrOrder(apptForA.ID)
	if updatedApptA.ProviderNotes != "Patient responded well; follow-up in 14 days." {
		t.Fatalf("expected saved ProviderNotes on apptForA, got %q", updatedApptA.ProviderNotes)
	}

	// Adversarial Cross-Provider BOLA: Provider A (with valid pvACSRF!) attempts to mutate Provider B's appointment (apptForB) -> MUST return 403!
	bolaNotesForm := url.Values{
		"_portal_csrf":   {pvACSRF},
		"portal_action":  {"save_client_notes"},
		"appointment_id": {apptForB.ID},
		"provider_notes": {"Unauthorized tampering by Provider A"},
	}
	bolaNotesReq := httptest.NewRequest(http.MethodPost, "/provider/"+provA.PortalToken, strings.NewReader(bolaNotesForm.Encode()))
	bolaNotesReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	bolaNotesRec := httptest.NewRecorder()
	pubSite.ServeHTTP(bolaNotesRec, bolaNotesReq)
	if bolaNotesRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when Provider A attempts to save notes on Provider B's appointment, got %d", bolaNotesRec.Code)
	}
	untouchedApptB, _, _, _ := p.GetBookingAppointmentOrOrder(apptForB.ID)
	if untouchedApptB.ProviderNotes != "" {
		t.Fatalf("Provider B appointment notes were mutated by Provider A BOLA! got %q", untouchedApptB.ProviderNotes)
	}

	// =========================================================================
	// GAP D.1 & D.3: Headless Delivery OpenAPI 3.1 + /delivery/booking/*
	//                + Backup Chunk StorageObjectBackend (0 Full CMS Re-Syncs)
	// =========================================================================
	oaRec := httptest.NewRecorder()
	p.ServeHTTP(oaRec, httptest.NewRequest(http.MethodGet, "/admin/delivery/openapi.json", nil))
	if oaRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /admin/delivery/openapi.json, got %d", oaRec.Code)
	}
	var oaSpec map[string]any
	if err := json.Unmarshal(oaRec.Body.Bytes(), &oaSpec); err != nil {
		t.Fatalf("unmarshal OpenAPI spec: %v", err)
	}
	if oaSpec["openapi"] != "3.1.0" {
		t.Fatalf("expected openapi=3.1.0, got %v", oaSpec["openapi"])
	}
	oaPaths, _ := oaSpec["paths"].(map[string]any)
	for _, wantPath := range []string{"/booking/services", "/booking/slots", "/booking/events", "/booking/holds", "/booking/appointments/confirm", "/booking/tickets/confirm", "/booking/rsvp"} {
		if _, ok := oaPaths[wantPath]; !ok {
			t.Fatalf("OpenAPI 3.1 spec missing path %q", wantPath)
		}
	}

	delivSvcsRec := httptest.NewRecorder()
	p.ServeHTTP(delivSvcsRec, httptest.NewRequest(http.MethodGet, "/admin/delivery/booking/services", nil))
	if delivSvcsRec.Code != http.StatusOK || !strings.Contains(delivSvcsRec.Body.String(), `"consult-a"`) {
		t.Fatalf("expected 200 on /admin/delivery/booking/services, got %d: %s", delivSvcsRec.Code, delivSvcsRec.Body.String())
	}

	delivSlotsRec := httptest.NewRecorder()
	p.ServeHTTP(delivSlotsRec, httptest.NewRequest(http.MethodGet, "/admin/delivery/booking/slots?service_id="+url.QueryEscape(svcA.ID)+"&timezone=UTC", nil))
	if delivSlotsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /admin/delivery/booking/slots, got %d: %s", delivSlotsRec.Code, delivSlotsRec.Body.String())
	}
	var slotsResp struct {
		Slots []admin.BookingAvailableSlot `json:"slots"`
	}
	if err := json.Unmarshal(delivSlotsRec.Body.Bytes(), &slotsResp); err != nil || len(slotsResp.Slots) == 0 {
		t.Fatalf("expected available slots from /admin/delivery/booking/slots within provA's updated Monday working hours, got %+v err=%v", slotsResp, err)
	}

	holdBody, _ := json.Marshal(map[string]any{
		"kind":           "appointment",
		"service_id":     svcA.ID,
		"start_utc":      slotsResp.Slots[0].StartUTC.Format(time.RFC3339),
		"customer_email": "headless@example.com",
	})
	delivHoldReq := httptest.NewRequest(http.MethodPost, "/admin/delivery/booking/holds", bytes.NewReader(holdBody))
	delivHoldReq.Header.Set("Content-Type", "application/json")
	delivHoldReq.Header.Set("Idempotency-Key", "deliv-hold-1")
	delivHoldRec := httptest.NewRecorder()
	p.ServeHTTP(delivHoldRec, delivHoldReq)
	if delivHoldRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created on /admin/delivery/booking/holds, got %d: %s", delivHoldRec.Code, delivHoldRec.Body.String())
	}
	var createdHold admin.BookingCheckoutHold
	_ = json.Unmarshal(delivHoldRec.Body.Bytes(), &createdHold)
	confBody, _ := json.Marshal(map[string]any{
		"hold_id":           createdHold.ID,
		"customer_name":     "Headless Client",
		"customer_email":    "headless@example.com",
		"customer_timezone": "UTC",
	})
	delivConfReq := httptest.NewRequest(http.MethodPost, "/admin/delivery/booking/appointments/confirm", bytes.NewReader(confBody))
	delivConfReq.Header.Set("Content-Type", "application/json")
	delivConfRec := httptest.NewRecorder()
	p.ServeHTTP(delivConfRec, delivConfReq)
	if delivConfRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created on /admin/delivery/booking/appointments/confirm, got %d: %s", delivConfRec.Code, delivConfRec.Body.String())
	}

	// Verify CreateBackupSnapshot uses PersistStorageObject (O(1) per chunk) with ZERO PersistCMSState calls!
	fullBefore := spyBackend.fullStateCalls.Load()
	objBefore := spyBackend.storageObjCalls.Load()
	snapManifest, err := p.CreateBackupSnapshot(ctx, pr, admin.BackupCreateRequest{
		Label: "Chunked Backup Perf Audit",
	})
	if err != nil || snapManifest.ID == "" {
		t.Fatalf("CreateBackupSnapshot failed: manifest=%+v err=%v", snapManifest, err)
	}
	fullAfter := spyBackend.fullStateCalls.Load()
	objAfter := spyBackend.storageObjCalls.Load()
	if fullAfter != fullBefore {
		t.Fatalf("CreateBackupSnapshot triggered %d full PersistCMSState re-sync(s) (expected 0)!", fullAfter-fullBefore)
	}
	if objAfter <= objBefore {
		t.Fatalf("expected CreateBackupSnapshot to persist chunks via PersistStorageObject, got delta=%d", objAfter-objBefore)
	}

	// Verify PromoteStagingEnvironment with PreserveLiveOperationalData=false replaces operational maps cleanly,
	// resets embedded SoldCount/UsedCount/LastAssignedAt/ExternalBusy to staging's clean state, & keeps non-nil V12 maps!
	if _, err := p.PromoteStagingEnvironment(ctx, pr, admin.StagingPromoteRequest{
		EnvID:                       stgEnv.ID,
		PreserveLiveOperationalData: false,
	}); err != nil {
		t.Fatalf("PromoteStagingEnvironment(PreserveLiveOperationalData=false): %v", err)
	}
	if len(p.ListBookingAppointments("")) != 0 || p.CMS().BookingAppointments == nil || p.CMS().BookingOrders == nil || p.CMS().BookingWaitlist == nil {
		t.Fatalf("expected live operational bookings replaced by clean staging maps with non-nil V12 maps")
	}
	resetEvents := p.ListBookingEvents("")
	if len(resetEvents) == 0 || resetEvents[0].TicketTiers[0].SoldCount != 0 {
		t.Fatalf("expected SoldCount reset to staging's 0 when PreserveLiveOperationalData=false, got %+v", resetEvents)
	}
	resetPromos := p.ListBookingPromos("")
	if len(resetPromos) == 0 || resetPromos[0].UsedCount != 0 {
		t.Fatalf("expected UsedCount reset to staging's 0 when PreserveLiveOperationalData=false, got %+v", resetPromos)
	}
	for _, pv := range p.ListBookingProviders("") {
		if pv.ID == provA.ID && (!pv.LastAssignedAt.IsZero() || len(pv.ExternalBusy) != 0) {
			t.Fatalf("expected provA operational fields reset to staging when PreserveLiveOperationalData=false, got %+v", pv)
		}
	}

	// =========================================================================
	// Reviewer Edge Cases: Split-Shift Round-Trip & Overlap Rejection,
	// Token-Gated Ticket PDF BOLA, Delivery Form-CSRF & Timezone Param
	// =========================================================================
	// 1. Provider Portal multi-window split shifts (08:00-12:00 + 13:00-17:00) survive HTML form round-trip,
	//    while overlapping shifts (08:00-13:00,12:00-17:00) and unknown weekdays are rejected with 422!
	splitForm := url.Values{
		"_portal_csrf":      {pvACSRF},
		"portal_action":     {"update_working_hours"},
		"day_monday_shifts": {"08:00-12:00, 13:00-17:00"},
	}
	splitReq := httptest.NewRequest(http.MethodPost, "/provider/"+provA.PortalToken, strings.NewReader(splitForm.Encode()))
	splitReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	splitRec := httptest.NewRecorder()
	pubSite.ServeHTTP(splitRec, splitReq)
	if splitRec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on valid split shift save, got %d: %s", splitRec.Code, splitRec.Body.String())
	}
	pvSplitGet := httptest.NewRecorder()
	pubSite.ServeHTTP(pvSplitGet, httptest.NewRequest(http.MethodGet, "/provider/"+provA.PortalToken, nil))
	assertV12StrictCSP(t, "provider-portal-split-shifts-get", pvSplitGet.Body.String())
	if !strings.Contains(pvSplitGet.Body.String(), `value="13:00-17:00"`) {
		t.Fatalf("expected HTML form to render day_monday_extra_shifts=13:00-17:00, got %s", pvSplitGet.Body.String())
	}
	roundTripForm := url.Values{
		"_portal_csrf":            {pvACSRF},
		"portal_action":           {"update_working_hours"},
		"_hours_form":             {"1"},
		"day_monday_enabled":      {"1"},
		"day_monday_start":        {"08:00"},
		"day_monday_end":          {"12:00"},
		"day_monday_extra_shifts": {"13:00-17:00"},
		"day_tuesday_enabled":     {"1"},
		"day_tuesday_start":       {"09:00"},
		"day_tuesday_end":         {"17:00"},
	}
	rtReq := httptest.NewRequest(http.MethodPost, "/provider/"+provA.PortalToken, strings.NewReader(roundTripForm.Encode()))
	rtReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rtRec := httptest.NewRecorder()
	pubSite.ServeHTTP(rtRec, rtReq)
	if rtRec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on HTML form split-shift round-trip, got %d: %s", rtRec.Code, rtRec.Body.String())
	}
	for _, pv := range p.ListBookingProviders("") {
		if pv.ID == provA.ID && len(pv.WeeklyShifts["monday"]) != 2 {
			t.Fatalf("expected both Monday split shifts preserved after HTML form round-trip, got %+v", pv.WeeklyShifts)
		}
	}

	overlapForm := url.Values{
		"_portal_csrf":      {pvACSRF},
		"portal_action":     {"update_working_hours"},
		"day_monday_shifts": {"08:00-13:00, 12:00-17:00"},
	}
	ovReq := httptest.NewRequest(http.MethodPost, "/provider/"+provA.PortalToken, strings.NewReader(overlapForm.Encode()))
	ovReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ovRec := httptest.NewRecorder()
	pubSite.ServeHTTP(ovRec, ovReq)
	if ovRec.Code != http.StatusUnprocessableEntity || !strings.Contains(ovRec.Body.String(), `role="alert"`) {
		t.Fatalf("expected 422 on overlapping shifts 08:00-13:00 + 12:00-17:00, got %d", ovRec.Code)
	}

	// 2. Customer Portal token-gated Ticket PDF download + cross-order BOLA 403
	ordA, tktsA, err := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		EventID: evSeries.ID, TierQuantities: map[string]int{"vip": 1},
		BuyerName: "Ticket Holder A", BuyerEmail: "ta@example.com", BuyerTimeZone: "UTC",
	})
	if err != nil || len(tktsA) != 1 {
		t.Fatalf("ConfirmBookingTicketOrder ordA: %v", err)
	}
	ordB, tktsB, err := p.ConfirmBookingTicketOrder(ctx, admin.ConfirmTicketOrderInput{
		EventID: evSeries.ID, TierQuantities: map[string]int{"vip": 1},
		BuyerName: "Ticket Holder B", BuyerEmail: "tb@example.com", BuyerTimeZone: "UTC",
	})
	if err != nil || len(tktsB) != 1 {
		t.Fatalf("ConfirmBookingTicketOrder ordB: %v", err)
	}
	ordPortalRec := httptest.NewRecorder()
	pubSite.ServeHTTP(ordPortalRec, httptest.NewRequest(http.MethodGet, "/portal/"+ordA.PortalToken, nil))
	if ordPortalRec.Code != http.StatusOK || !strings.Contains(ordPortalRec.Body.String(), "/ticket.pdf?ticket_id=") {
		t.Fatalf("expected standalone order portal to include token-gated /ticket.pdf link, got %s", ordPortalRec.Body.String())
	}
	tktPDFRec := httptest.NewRecorder()
	pubSite.ServeHTTP(tktPDFRec, httptest.NewRequest(http.MethodGet, "/portal/"+ordA.PortalToken+"/ticket.pdf?ticket_id="+url.QueryEscape(tktsA[0].ID), nil))
	if tktPDFRec.Code != http.StatusOK || !bytes.HasPrefix(tktPDFRec.Body.Bytes(), []byte("%PDF-1.7")) {
		t.Fatalf("expected 200 %%PDF-1.7 for own ticket download, got code=%d", tktPDFRec.Code)
	}
	crossTktRec := httptest.NewRecorder()
	pubSite.ServeHTTP(crossTktRec, httptest.NewRequest(http.MethodGet, "/portal/"+ordA.PortalToken+"/ticket.pdf?ticket_id="+url.QueryEscape(tktsB[0].ID), nil))
	if crossTktRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when Order A token requests Order B ticket PDF, got %d", crossTktRec.Code)
	}
	_ = ordB

	// 3. Delivery API: timezone=America/New_York honored, text/plain POST blocked (403), unknown route 404
	nySlotsRec := httptest.NewRecorder()
	p.ServeHTTP(nySlotsRec, httptest.NewRequest(http.MethodGet, "/admin/delivery/booking/slots?service_id="+url.QueryEscape(svcA.ID)+"&timezone=America/New_York", nil))
	if nySlotsRec.Code != http.StatusOK || (!strings.Contains(nySlotsRec.Body.String(), "EST") && !strings.Contains(nySlotsRec.Body.String(), "EDT")) {
		t.Fatalf("expected America/New_York VisitorLocal formatting on timezone= query param, got %d: %s", nySlotsRec.Code, nySlotsRec.Body.String())
	}
	formCSRFDeliv := httptest.NewRequest(http.MethodPost, "/admin/delivery/booking/holds", strings.NewReader(`{"service_id":"`+svcA.ID+`"}`))
	formCSRFDeliv.Header.Set("Content-Type", "text/plain")
	formCSRFDelivRec := httptest.NewRecorder()
	p.ServeHTTP(formCSRFDelivRec, formCSRFDeliv)
	if formCSRFDelivRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on text/plain form-CSRF POST to /delivery/booking/holds, got %d", formCSRFDelivRec.Code)
	}
	notFoundDelivRec := httptest.NewRecorder()
	p.ServeHTTP(notFoundDelivRec, httptest.NewRequest(http.MethodGet, "/admin/delivery/booking/nonexistent", nil))
	if notFoundDelivRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 Not Found on unknown /delivery/booking/* subroute, got %d", notFoundDelivRec.Code)
	}
}
