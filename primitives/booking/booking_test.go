package booking

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ============================================================================
// 1. Authoritative Timezone, DST Gap/Fold & RFC 5545 Recurrence Torture Tests
// ============================================================================

func TestAuthoritativeTimeZoneAndDSTGapFoldResolution(t *testing.T) {
	if _, err := LoadStrictLocation(""); !errors.Is(err, ErrAmbiguousTimezone) {
		t.Fatalf("expected ErrAmbiguousTimezone for empty zone, got %v", err)
	}
	if _, err := LoadStrictLocation("Local"); !errors.Is(err, ErrAmbiguousTimezone) {
		t.Fatalf("expected ErrAmbiguousTimezone for Local, got %v", err)
	}
	if _, err := LoadStrictLocation("Mars/Olympus_Mons"); !errors.Is(err, ErrInvalidTimezone) {
		t.Fatalf("expected ErrInvalidTimezone for unknown zone, got %v", err)
	}

	// 2026-03-08 02:30 in America/New_York is a nonexistent spring-forward DST gap (02:00 jumps to 03:00 EDT).
	if _, err := ResolveLocalWallTime("2026-03-08", "02:30", "America/New_York", DSTReject); !errors.Is(err, ErrDSTNonexistentGap) {
		t.Fatalf("expected ErrDSTNonexistentGap under DSTReject, got %v", err)
	}
	shifted, err := ResolveLocalWallTime("2026-03-08", "02:30", "America/New_York", DSTCompatible)
	if err != nil {
		t.Fatalf("DSTCompatible spring-forward failed: %v", err)
	}
	if !shifted.IsDSTGap {
		t.Fatalf("expected IsDSTGap=true for 2026-03-08 02:30 America/New_York")
	}
	if shifted.Local.Hour() != 3 || shifted.Local.Minute() != 30 {
		t.Fatalf("expected spring-forward compatible local time 03:30 EDT, got %s", shifted.Local.Format(time.RFC3339))
	}

	// 2026-11-01 01:30 in America/New_York occurs twice during the fall-back fold (01:30 EDT and 01:30 EST).
	if _, err := ResolveLocalWallTime("2026-11-01", "01:30", "America/New_York", DSTReject); !errors.Is(err, ErrDSTAmbiguousFold) {
		t.Fatalf("expected ErrDSTAmbiguousFold under DSTReject, got %v", err)
	}
	fold1, err := ResolveLocalWallTime("2026-11-01", "01:30", "America/New_York", DSTFirstFold)
	if err != nil {
		t.Fatalf("DSTFirstFold failed: %v", err)
	}
	fold2, err := ResolveLocalWallTime("2026-11-01", "01:30", "America/New_York", DSTSecondFold)
	if err != nil {
		t.Fatalf("DSTSecondFold failed: %v", err)
	}
	if !fold1.IsDSTFold || !fold2.IsDSTFold || fold1.FoldIndex != 1 || fold2.FoldIndex != 2 {
		t.Fatalf("expected fold diagnostics (1 and 2), got %+v and %+v", fold1, fold2)
	}
	if fold2.UTC.Sub(fold1.UTC) != time.Hour {
		t.Fatalf("expected 1h delta between fold1 (%s) and fold2 (%s)", fold1.UTC, fold2.UTC)
	}

	// International Date Line conversion: 2026-06-15 16:00 America/Los_Angeles -> 2026-06-16 11:00 Pacific/Auckland
	la, err := ResolveLocalWallTime("2026-06-15", "16:00", "America/Los_Angeles", DSTCompatible)
	if err != nil {
		t.Fatalf("LA resolve failed: %v", err)
	}
	akl, err := ConvertInstantToZone(la.UTC, "Pacific/Auckland")
	if err != nil {
		t.Fatalf("ConvertInstantToZone failed: %v", err)
	}
	if akl.Format("2006-01-02 15:04") != "2026-06-16 11:00" {
		t.Fatalf("expected 2026-06-16 11:00 in Pacific/Auckland, got %s", akl.Format("2006-01-02 15:04"))
	}
}

func TestRFC5545RecurrenceLeapYearOrdinalsAndSeriesSplit(t *testing.T) {
	// 1. Ordinal monthly BYDAY=2TU and EXDATE + RDATE without DB row bloat
	series := RecurrenceSeries{
		StartDate:  "2026-01-13",
		StartClock: "10:00",
		Duration:   90 * time.Minute,
		TimeZone:   "America/New_York",
		RRULE:      "FREQ=MONTHLY;BYDAY=2TU;COUNT=5",
		ExDates:    []string{"2026-03-10"},
		RDates:     []string{"2026-03-12T14:00"},
	}
	desc := DescribeRRULE(series.RRULE, series.ExDates)
	if !strings.Contains(desc, "2nd Tuesday") {
		t.Fatalf("unexpected RRULE description: %q", desc)
	}
	occ, err := ExpandRecurrenceWindow(
		series,
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC),
		50,
	)
	if err != nil {
		t.Fatalf("ExpandRecurrenceWindow failed: %v", err)
	}
	// 5 monthly 2nd Tuesdays minus 1 EXDATE (2026-03-10) plus 1 RDATE (2026-03-12) = 5 occurrences
	if len(occ) != 5 {
		t.Fatalf("expected 5 occurrences (5 - 1 EXDATE + 1 RDATE), got %d", len(occ))
	}
	// Verify DST wall-clock preservation: Jan 13 is 10:00 EST (15:00Z), Apr 14 is 10:00 EDT (14:00Z)!
	if occ[0].StartUTC.Hour() != 15 {
		t.Fatalf("expected Jan 13 10:00 EST -> 15:00 UTC, got %s", occ[0].StartUTC)
	}
	foundAprEDT := false
	for _, o := range occ {
		if o.LocalStart.Format("2006-01-02") == "2026-04-14" {
			foundAprEDT = true
			if o.StartUTC.Hour() != 14 {
				t.Fatalf("expected Apr 14 10:00 EDT -> 14:00 UTC, got %s", o.StartUTC)
			}
		}
	}
	if !foundAprEDT {
		t.Fatalf("expected 2026-04-14 2nd Tuesday occurrence")
	}

	// 2. Last Friday of month (BYDAY=-1FR)
	lastFri := RecurrenceSeries{
		StartDate:  "2026-01-30",
		StartClock: "17:00",
		Duration:   time.Hour,
		TimeZone:   "UTC",
		RRULE:      "FREQ=MONTHLY;BYDAY=-1FR;COUNT=3",
	}
	friOcc, err := ExpandRecurrenceWindow(
		lastFri,
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		10,
	)
	if err != nil || len(friOcc) != 3 {
		t.Fatalf("expected 3 last-Friday occurrences, got %d (err=%v)", len(friOcc), err)
	}
	if friOcc[1].LocalStart.Format("2006-01-02") != "2026-02-27" || friOcc[2].LocalStart.Format("2006-01-02") != "2026-03-27" {
		t.Fatalf("unexpected -1FR dates: %s, %s", friOcc[1].LocalStart, friOcc[2].LocalStart)
	}

	// 3. Leap-year Feb 29 (FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29)
	leap := RecurrenceSeries{
		StartDate:  "2024-02-29",
		StartClock: "09:00",
		Duration:   time.Hour,
		TimeZone:   "UTC",
		RRULE:      "FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29;COUNT=2",
	}
	leapOcc, err := ExpandRecurrenceWindow(
		leap,
		time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC),
		10,
	)
	if err != nil || len(leapOcc) != 2 {
		t.Fatalf("expected 2 leap-day occurrences (2024 & 2028), got %d (err=%v)", len(leapOcc), err)
	}
	if leapOcc[1].LocalStart.Format("2006-01-02") != "2028-02-29" {
		t.Fatalf("expected second leap occurrence on 2028-02-29, got %s", leapOcc[1].LocalStart)
	}

	// 4. Series Overrides ("single" and "this_and_following" UNTIL split preserving tickets!)
	ctx := context.Background()
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	eng, err := NewEngine(EngineConfig{
		Store:         NewMemoryStore(),
		SigningSecret: []byte("test-series-secret-32-bytes-long!!"),
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	ev, err := eng.SaveEvent(ctx, Event{
		ID:            "ev_townhall",
		Slug:          "townhall",
		Title:         "Monthly Townhall",
		Status:        "published",
		Format:        FormatHybrid,
		TotalCapacity: 100,
		Series: RecurrenceSeries{
			StartDate:  "2026-01-13",
			StartClock: "10:00",
			Duration:   time.Hour,
			TimeZone:   "UTC",
			RRULE:      "FREQ=MONTHLY;BYDAY=2TU;COUNT=4",
		},
		TicketTiers: []TicketTier{
			{ID: "tier_ga", Slug: "ga", Name: "GA", Kind: "general", Currency: "USD", PriceMinor: 0, MaxQuantity: 100, Active: true},
		},
	})
	if err != nil {
		t.Fatalf("SaveEvent: %v", err)
	}
	allOcc, err := ExpandRecurrenceWindow(ev.Series, now, now.AddDate(1, 0, 0), 10)
	if err != nil || len(allOcc) != 4 {
		t.Fatalf("expected 4 townhall occurrences, got %d (%v)", len(allOcc), err)
	}

	// Issue a ticket on the 3rd occurrence (March 10, 2026)
	marchKey := allOcc[2].OccurrenceKey
	_, marchTkts, err := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		EventID:        ev.ID,
		OccurrenceKey:  marchKey,
		TierQuantities: map[string]int{"tier_ga": 1},
		BuyerName:      "Ada Lovelace",
		BuyerEmail:     "ada@example.com",
		BuyerTimeZone:  "UTC",
	})
	if err != nil || len(marchTkts) != 1 {
		t.Fatalf("ConfirmTicketOrder on 3rd occurrence failed: %v", err)
	}

	// Single-occurrence override on 2nd occurrence (Feb 10, 2026)
	_, _, err = eng.ApplyEventSeriesOverride(ctx, ev.ID, "single", allOcc[1].OccurrenceKey, OccurrenceOverride{
		TitleOverride: "Special Winter Townhall",
	})
	if err != nil {
		t.Fatalf("single series override failed: %v", err)
	}

	// Split "this_and_following" starting at 3rd occurrence (March 10, 2026), moving start time to 11:30 UTC
	newMarchStart := time.Date(2026, 3, 10, 11, 30, 0, 0, time.UTC)
	beforeEv, followingEv, err := eng.ApplyEventSeriesOverride(ctx, ev.ID, "this_and_following", marchKey, OccurrenceOverride{
		TitleOverride: "Spring Townhall Series",
		NewStartUTC:   &newMarchStart,
	})
	if err != nil {
		t.Fatalf("this_and_following split failed: %v", err)
	}
	if followingEv == nil {
		t.Fatalf("expected non-nil followingEv after this_and_following split")
	}
	beforeOcc, _ := ExpandRecurrenceWindow(beforeEv.Series, now, now.AddDate(1, 0, 0), 10)
	afterOcc, _ := ExpandRecurrenceWindow(followingEv.Series, now, now.AddDate(1, 0, 0), 10)
	if len(beforeOcc) != 2 || len(afterOcc) < 2 {
		t.Fatalf("expected 2 occurrences before split and >=2 after split, got %d and %d", len(beforeOcc), len(afterOcc))
	}
	snap, _ := eng.Snapshot(ctx)
	migrated := snap.Tickets[marchTkts[0].ID]
	if migrated.EventID != followingEv.ID {
		t.Fatalf("expected March ticket %s to remap to split series %s, got %s", migrated.ID, followingEv.ID, migrated.EventID)
	}
}

// ============================================================================
// 2. Concurrency & Zero-Double-Booking Torture Suite (50+ Goroutines + -race)
// ============================================================================

func TestConcurrencyZeroDoubleBookingAndConjunctiveMultiResource(t *testing.T) {
	ctx := context.Background()
	baseNow := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var clockUnix atomic.Int64
	clockUnix.Store(baseNow.Unix())

	eng, err := NewEngine(EngineConfig{
		Store:          NewMemoryStore(),
		SigningSecret:  []byte("concurrency-secret-key-32-bytes!"),
		DefaultHoldTTL: 10 * time.Minute,
		Now:            func() time.Time { return time.Unix(clockUnix.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	_, _ = eng.SaveLocation(ctx, Location{ID: "loc_clinic", Slug: "clinic", Name: "Downtown Clinic", TimeZone: "UTC", Active: true})
	// Shared resources: ONLY 1 Exam Room, and 2 Ultrasound units!
	_, _ = eng.SaveResource(ctx, Resource{ID: "res_room1", Slug: "room-1", Name: "Exam Room 1", Kind: "room", PoolSlug: "exam-room", LocationID: "loc_clinic", Quantity: 1, Active: true})
	_, _ = eng.SaveResource(ctx, Resource{ID: "res_ultra", Slug: "ultrasound-pool", Name: "Ultrasound Units", Kind: "equipment", PoolSlug: "ultrasound", LocationID: "loc_clinic", Quantity: 2, Active: true})

	shifts := map[string][]ShiftInterval{
		"wednesday": {{StartClock: "09:00", EndClock: "17:00", LocationID: "loc_clinic"}},
	}
	_, _ = eng.SaveProvider(ctx, Provider{
		ID: "prv_dr1", Handle: "dr-chen", Name: "Dr. Chen", Email: "chen@example.com",
		TimeZone: "UTC", LocationIDs: []string{"loc_clinic"}, ServiceIDs: []string{"svc_1on1", "svc_conj"},
		WeeklyShifts: shifts, Active: true,
	})
	_, _ = eng.SaveProvider(ctx, Provider{
		ID: "prv_dr2", Handle: "dr-patel", Name: "Dr. Patel", Email: "patel@example.com",
		TimeZone: "UTC", LocationIDs: []string{"loc_clinic"}, ServiceIDs: []string{"svc_conj"},
		WeeklyShifts: shifts, Active: true,
	})

	_, _ = eng.SaveService(ctx, Service{
		ID: "svc_1on1", Slug: "consult", Name: "1-on-1 Consult", Format: FormatInPerson,
		DurationMins: 60, Currency: "USD", PriceMinor: 15000, MaxAttendees: 1, Active: true,
	})
	// Conjunctive service requires 1 Provider + 1 exam-room + 1 ultrasound simultaneously!
	// Even though 2 Doctors and 2 Ultrasounds are free at 11:00 UTC, there is ONLY 1 Exam Room!
	_, _ = eng.SaveService(ctx, Service{
		ID: "svc_conj", Slug: "diagnostic-scan", Name: "Diagnostic Ultrasound", Format: FormatInPerson,
		DurationMins: 60, Currency: "USD", PriceMinor: 25000, MaxAttendees: 1,
		RequiredResources: []ResourceRequirement{
			{PoolSlug: "exam-room", Quantity: 1},
			{PoolSlug: "ultrasound", Quantity: 1},
		},
		Active: true,
	})

	// Case A: 60 goroutines race to hold/confirm the exact same 1-capacity 09:00 UTC slot on Wed 2026-12-02
	slot9 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	const racers = 60
	var wg sync.WaitGroup
	var wins, conflicts atomic.Int32
	startGate := make(chan struct{})

	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			_, cErr := eng.ConfirmAppointment(ctx, ConfirmAppointmentInput{
				ServiceID:        "svc_1on1",
				ProviderIDs:      []string{"prv_dr1"},
				LocationID:       "loc_clinic",
				StartUTC:         slot9,
				CustomerName:     fmt.Sprintf("Patient %d", idx),
				CustomerEmail:    fmt.Sprintf("p%d@example.com", idx),
				CustomerTimeZone: "UTC",
				PaidMinor:        15000,
			})
			if cErr == nil {
				wins.Add(1)
			} else if errors.Is(cErr, ErrSlotUnavailable) {
				conflicts.Add(1)
			} else {
				t.Errorf("unexpected error in 1-on-1 race: %v", cErr)
			}
		}(i)
	}
	close(startGate)
	wg.Wait()
	if wins.Load() != 1 || conflicts.Load() != racers-1 {
		t.Fatalf("expected exactly 1 winner and %d conflicts on 1-on-1 slot, got wins=%d conflicts=%d", racers-1, wins.Load(), conflicts.Load())
	}

	// Case B: 60 goroutines race across BOTH Dr. Chen and Dr. Patel at 11:00 UTC for svc_conj.
	// Because exam-room has Quantity=1, at most ONE booking can succeed across both doctors!
	slot11 := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
	wins.Store(0)
	conflicts.Store(0)
	startGate2 := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate2
			dr := "prv_dr1"
			if idx%2 == 1 {
				dr = "prv_dr2"
			}
			_, hErr := eng.CreateAppointmentHold(ctx, HoldAppointmentInput{
				ServiceID:     "svc_conj",
				ProviderIDs:   []string{dr},
				LocationID:    "loc_clinic",
				StartUTC:      slot11,
				CustomerName:  fmt.Sprintf("Scan %d", idx),
				CustomerEmail: fmt.Sprintf("s%d@example.com", idx),
			})
			if hErr == nil {
				wins.Add(1)
			} else if errors.Is(hErr, ErrSlotUnavailable) {
				conflicts.Add(1)
			} else {
				t.Errorf("unexpected error in conjunctive multi-resource race: %v", hErr)
			}
		}(i)
	}
	close(startGate2)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected conjunctive exam-room bottleneck (qty=1) to allow exactly 1 hold across 2 doctors, got %d", wins.Load())
	}

	// Advance clock by 15 minutes past the 10-minute Hold TTL -> ExpireDueHolds releases the exam-room lock!
	clockUnix.Add(int64((15 * time.Minute).Seconds()))
	expiredCount, err := eng.ExpireDueHolds(ctx)
	if err != nil || expiredCount != 1 {
		t.Fatalf("expected 1 expired hold swept, got %d (err=%v)", expiredCount, err)
	}

	// Idempotency replay & conflict verification at 11:00 UTC now that hold expired
	holdA, err := eng.CreateAppointmentHold(ctx, HoldAppointmentInput{
		ServiceID:      "svc_conj",
		ProviderIDs:    []string{"prv_dr1"},
		LocationID:     "loc_clinic",
		StartUTC:       slot11,
		CustomerName:   "Replay User",
		CustomerEmail:  "replay@example.com",
		IdempotencyKey: "idem-conj-1100",
	})
	if err != nil {
		t.Fatalf("post-expiry hold failed: %v", err)
	}
	holdReplay, err := eng.CreateAppointmentHold(ctx, HoldAppointmentInput{
		ServiceID:      "svc_conj",
		ProviderIDs:    []string{"prv_dr1"},
		LocationID:     "loc_clinic",
		StartUTC:       slot11,
		CustomerName:   "Replay User",
		CustomerEmail:  "replay@example.com",
		IdempotencyKey: "idem-conj-1100",
	})
	if err != nil || holdReplay.ID != holdA.ID {
		t.Fatalf("expected idempotent replay to return hold %s, got %+v (err=%v)", holdA.ID, holdReplay, err)
	}
	// Reusing same IdempotencyKey with different slot must fail with ErrIdempotencyConflict
	_, err = eng.CreateAppointmentHold(ctx, HoldAppointmentInput{
		ServiceID:      "svc_conj",
		ProviderIDs:    []string{"prv_dr1"},
		LocationID:     "loc_clinic",
		StartUTC:       slot11.Add(2 * time.Hour),
		CustomerName:   "Replay User",
		CustomerEmail:  "replay@example.com",
		IdempotencyKey: "idem-conj-1100",
	})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict on mutated idempotency payload, got %v", err)
	}

	// Case C: 60 goroutines race for the final 3 Event Tickets in a Shared Fire-Code Pool across GA + VIP tiers!
	_, err = eng.SaveEvent(ctx, Event{
		ID:            "ev_summit",
		Slug:          "rawgo-summit",
		Title:         "RawGo Systems Summit",
		Status:        "published",
		Format:        FormatInPerson,
		TotalCapacity: 3,
		Series: RecurrenceSeries{
			StartDate:  "2026-12-15",
			StartClock: "09:00",
			Duration:   8 * time.Hour,
			TimeZone:   "UTC",
		},
		SharedPools: []SharedCapacityPool{{ID: "pool_main", Name: "Main Hall Fire Cap", Capacity: 3}},
		TicketTiers: []TicketTier{
			{ID: "t_ga", Slug: "ga", Name: "General Admission", Kind: "general", Currency: "USD", PriceMinor: 5000, SharedPoolID: "pool_main", Active: true},
			{ID: "t_vip", Slug: "vip", Name: "VIP", Kind: "vip", Currency: "USD", PriceMinor: 15000, SharedPoolID: "pool_main", Active: true},
		},
	})
	if err != nil {
		t.Fatalf("SaveEvent summit: %v", err)
	}

	wins.Store(0)
	conflicts.Store(0)
	startGate3 := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate3
			tier := "t_ga"
			paid := int64(5000)
			if idx%2 == 1 {
				tier = "t_vip"
				paid = 15000
			}
			_, _, tErr := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
				EventID:        "ev_summit",
				TierQuantities: map[string]int{tier: 1},
				BuyerName:      fmt.Sprintf("Attendee %d", idx),
				BuyerEmail:     fmt.Sprintf("att%d@example.com", idx),
				BuyerTimeZone:  "UTC",
				PaidMinor:      paid,
			})
			if tErr == nil {
				wins.Add(1)
			} else if errors.Is(tErr, ErrCapacityExhausted) {
				conflicts.Add(1)
			} else {
				t.Errorf("unexpected error in shared-pool ticket race: %v", tErr)
			}
		}(i)
	}
	close(startGate3)
	wg.Wait()
	if wins.Load() != 3 || conflicts.Load() != racers-3 {
		t.Fatalf("expected exactly 3 tickets issued across GA+VIP shared pool, got wins=%d conflicts=%d", wins.Load(), conflicts.Load())
	}
}

// ============================================================================
// 3. Pillar B: Collective, Round-Robin, Routing Forms, Polls & Session Passes
// ============================================================================

func TestSchedulingModesRoutingPollsPackagesAndRefundTiers(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	eng, err := NewEngine(EngineConfig{
		Store:         NewMemoryStore(),
		SigningSecret: []byte("pillar-b-secret-key-32-bytes-ok!"),
		Now:           func() time.Time { return now },
		ExternalBusyProvider: ExternalBusyProviderFunc(func(_ context.Context, _, providerID string, _, _ time.Time) ([]TimeInterval, error) {
			if providerID == "prv_alice" {
				// Alice has an external CalDAV busy block 10:00..11:00 UTC on Dec 3
				return []TimeInterval{{
					StartUTC: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC),
					EndUTC:   time.Date(2026, 12, 3, 11, 0, 0, 0, time.UTC),
					Kind:     "BUSY",
				}}, nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	_, _ = eng.SaveService(ctx, Service{
		ID:               "svc_demo",
		Slug:             "enterprise-demo",
		Name:             "Enterprise Demo",
		Format:           FormatVirtual,
		DurationMins:     60,
		SlotStepMins:     60,
		BeforeBufferMins: 10,
		AfterBufferMins:  10,
		Currency:         "USD",
		PriceMinor:       20000,
		PaymentMode:      "deposit",
		DepositType:      "percent",
		DepositValue:     2500, // 25% = $50.00
		MaxAttendees:     1,
		Extras: []ServiceExtra{
			{ID: "ext_sec", Name: "Security Deep Dive", DurationMins: 30, PriceMinor: 5000},
		},
		CancellationPolicy: CancellationPolicy{
			Tiers: []CancellationTier{
				{MinHoursBefore: 48, RefundBPS: 10000},
				{MinHoursBefore: 24, RefundBPS: 5000},
			},
		},
		Active: true,
	})

	// Alice works 08:30..13:00, Bob works 10:00..14:00 on Thursday 2026-12-03.
	// Alice is busy 10:00..11:00 via ExternalBusyProvider -> Collective intersection is 11:00..13:00!
	_, _ = eng.SaveProvider(ctx, Provider{
		ID: "prv_alice", Handle: "alice", Name: "Alice Host", Email: "alice@example.com",
		TimeZone: "UTC", ServiceIDs: []string{"svc_demo"}, Priority: 1, Weight: 2,
		WeeklyShifts: map[string][]ShiftInterval{"thursday": {{StartClock: "08:30", EndClock: "13:00"}}},
		BurnoutCaps:  AntiBurnoutCaps{MaxBookingsPerDay: 2},
		Active:       true,
	})
	_, _ = eng.SaveProvider(ctx, Provider{
		ID: "prv_bob", Handle: "bob", Name: "Bob CoHost", Email: "bob@example.com",
		TimeZone: "UTC", ServiceIDs: []string{"svc_demo"}, Priority: 2, Weight: 1,
		WeeklyShifts: map[string][]ShiftInterval{"thursday": {{StartClock: "10:00", EndClock: "14:00"}}},
		Active:       true,
	})

	_, _ = eng.SaveSchedulingLink(ctx, SchedulingLink{
		ID: "lnk_collective", Handle: "sales", Slug: "panel-demo", Title: "Collective Panel Demo",
		Mode: ModeCollective, ServiceID: "svc_demo", ProviderIDs: []string{"prv_alice", "prv_bob"}, Active: true,
	})
	_, _ = eng.SaveSchedulingLink(ctx, SchedulingLink{
		ID: "lnk_rr", Handle: "sales", Slug: "team-rr", Title: "Round Robin Demo",
		Mode: ModeRoundRobin, RoundRobinStrategy: StrategyEqualizedHours,
		ServiceID: "svc_demo", ProviderIDs: []string{"prv_alice", "prv_bob"}, Active: true,
	})

	colSlots, err := eng.SearchAvailableSlots(ctx, SlotSearchQuery{
		SchedulingLinkID: "lnk_collective",
		WindowStartUTC:   time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC),
		WindowEndUTC:     time.Date(2026, 12, 3, 23, 59, 0, 0, time.UTC),
		VisitorTimeZone:  "America/New_York",
	})
	if err != nil {
		t.Fatalf("Collective SearchAvailableSlots failed: %v", err)
	}
	if len(colSlots) == 0 {
		t.Fatalf("expected collective intersection slots on 2026-12-03")
	}
	for _, s := range colSlots {
		if s.StartUTC.Hour() < 11 || s.EndUTC.Hour() > 13 {
			t.Fatalf("unexpected collective slot outside [11:00, 13:00] intersection: %s..%s", s.StartUTC, s.EndUTC)
		}
	}

	// Round-Robin fair distribution: 2 bookings at different hours should distribute across Alice and Bob
	appt1, err := eng.ConfirmAppointment(ctx, ConfirmAppointmentInput{
		SchedulingLinkID: "lnk_rr",
		ServiceID:        "svc_demo",
		StartUTC:         time.Date(2026, 12, 3, 8, 45, 0, 0, time.UTC), // Only Alice works at 08:45 (ends 09:45 + 10m buffer = 09:55 < 10:00 busy)
		CustomerName:     "Buyer 1",
		CustomerEmail:    "b1@example.com",
		CustomerTimeZone: "UTC",
		PaidMinor:        5000, // 25% deposit
	})
	if err != nil {
		t.Fatalf("RR booking 1 failed: %v", err)
	}
	if appt1.PaymentStatus != "deposit_paid" || appt1.BalanceDueMinor != 15000 {
		t.Fatalf("expected deposit_paid with 15000 balance, got status=%s balance=%d", appt1.PaymentStatus, appt1.BalanceDueMinor)
	}
	appt2, err := eng.ConfirmAppointment(ctx, ConfirmAppointmentInput{
		SchedulingLinkID: "lnk_rr",
		ServiceID:        "svc_demo",
		StartUTC:         time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), // Both free -> Bob has 0 booked hours vs Alice's 60m!
		CustomerName:     "Buyer 2",
		CustomerEmail:    "b2@example.com",
		CustomerTimeZone: "UTC",
		PaidMinor:        20000,
	})
	if err != nil {
		t.Fatalf("RR booking 2 failed: %v", err)
	}
	if len(appt2.ProviderIDs) != 1 || appt2.ProviderIDs[0] != "prv_bob" {
		t.Fatalf("expected equalized_hours round-robin to pick prv_bob, got %v", appt2.ProviderIDs)
	}

	// Reschedule appt2 to 13:00 UTC and verify RFC 5545 SEQUENCE increments
	resched, err := eng.RescheduleAppointment(ctx, appt2.ID, time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC))
	if err != nil || resched.Sequence != appt2.Sequence+1 {
		t.Fatalf("RescheduleAppointment failed or sequence did not increment: %+v (err=%v)", resched, err)
	}

	// Session Package Pass purchase, redemption & cancellation restoration
	pkg, err := eng.SaveSessionPackage(ctx, SessionPackage{
		ID: "pkg_5", Slug: "5-pack", Name: "5-Session Pass", ServiceIDs: []string{"svc_demo"},
		TotalSessions: 5, ValidityDays: 90, Currency: "USD", PriceMinor: 80000, Active: true,
	})
	if err != nil {
		t.Fatalf("SaveSessionPackage: %v", err)
	}
	pass, err := eng.IssuePackagePass(ctx, pkg.ID, "Clinic VIP", "vip@example.com", "pay_pkg_1")
	if err != nil || pass.RemainingSessions != 5 {
		t.Fatalf("IssuePackagePass: %+v (%v)", pass, err)
	}
	apptPkg, err := eng.ConfirmAppointment(ctx, ConfirmAppointmentInput{
		ServiceID:        "svc_demo",
		ProviderIDs:      []string{"prv_bob"},
		StartUTC:         time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC),
		CustomerName:     "Clinic VIP",
		CustomerEmail:    "vip@example.com",
		CustomerTimeZone: "UTC",
		PackagePassCode:  pass.Code,
	})
	if err != nil {
		t.Fatalf("ConfirmAppointment with PackagePassCode failed: %v", err)
	}
	snap, _ := eng.Snapshot(ctx)
	if snap.PackagePasses[pass.ID].RemainingSessions != 4 {
		t.Fatalf("expected 4 remaining sessions after redemption, got %d", snap.PackagePasses[pass.ID].RemainingSessions)
	}
	cancelRes, err := eng.CancelAppointment(ctx, apptPkg.ID)
	if err != nil || !cancelRes.PackageRestored {
		t.Fatalf("expected package credit restored on CancelAppointment, got %+v (%v)", cancelRes, err)
	}
	snap, _ = eng.Snapshot(ctx)
	if snap.PackagePasses[pass.ID].RemainingSessions != 5 {
		t.Fatalf("expected 5 remaining sessions after cancellation restore, got %d", snap.PackagePasses[pass.ID].RemainingSessions)
	}

	// Cancellation refund bracket check (between 24h and 48h -> 50% refund)
	ref50, _, allowed := ComputeCancellationRefund(
		snap.Services["svc_demo"].CancellationPolicy,
		20000,
		now.Add(30*time.Hour),
		now,
	)
	if !allowed || ref50 != 10000 {
		t.Fatalf("expected 50%% partial refund (10000), got %d (allowed=%v)", ref50, allowed)
	}

	// Smart Routing Form evaluation
	_, err = eng.SaveRoutingForm(ctx, RoutingForm{
		ID: "rf_intake", Slug: "book-router", Title: "Enterprise Router",
		Questions: []RoutingQuestion{
			{Name: "team_size", Label: "Team Size", Type: "select", Options: []string{"1-10", "100+"}, Required: true},
		},
		Rules: []RoutingRule{
			{
				ID:         "rule_ent",
				Conditions: []RoutingCondition{{Field: "team_size", Operator: "==", Value: "100+"}},
				TargetKind: "scheduling_link",
				TargetRef:  "panel-demo",
			},
		},
		FallbackTargetKind: "scheduling_link",
		FallbackTargetRef:  "team-rr",
		Active:             true,
	})
	if err != nil {
		t.Fatalf("SaveRoutingForm: %v", err)
	}
	dec, err := eng.EvaluateRoutingForm(ctx, "book-router", map[string]string{"team_size": "100+"})
	if err != nil || dec.TargetRef != "panel-demo" {
		t.Fatalf("unexpected routing decision: %+v (%v)", dec, err)
	}

	// Group Meeting Poll ("Find a Time") -> Vote -> 1-Click Finalize + RFC 5545 METHOD:REQUEST .ics
	poll, err := eng.CreateMeetingPoll(ctx, MeetingPoll{
		Slug:                "arch-review",
		Title:               "Architecture Review",
		OrganizerProviderID: "prv_alice",
		OrganizerName:       "Alice Host",
		OrganizerEmail:      "alice@example.com",
		ServiceID:           "svc_demo",
		DurationMins:        60,
		TimeZone:            "UTC",
		Format:              FormatVirtual,
		CandidateSlots: []PollCandidateSlot{
			{SlotID: "cand_1", StartUTC: time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC), EndUTC: time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC)},
			{SlotID: "cand_2", StartUTC: time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC), EndUTC: time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)},
		},
	})
	if err != nil {
		t.Fatalf("CreateMeetingPoll: %v", err)
	}
	_, _ = eng.VoteMeetingPoll(ctx, poll.ID, PollParticipantVote{
		VoterName:   "Grace Hopper",
		VoterEmail:  "grace@example.com",
		TimeZone:    "America/New_York",
		Preferences: map[string]string{"cand_1": "unavailable", "cand_2": "preferred"},
	})
	finalized, icsInvite, err := eng.FinalizeMeetingPoll(ctx, poll.ID, "")
	if err != nil {
		t.Fatalf("FinalizeMeetingPoll: %v", err)
	}
	if finalized.WinningSlotID != "cand_2" || finalized.FinalAppointmentID == "" {
		t.Fatalf("expected cand_2 winner and confirmed FinalAppointmentID, got %+v", finalized)
	}
	if !bytes.Contains(icsInvite, []byte("METHOD:REQUEST")) {
		t.Fatalf("expected RFC 5545 METHOD:REQUEST .ics invite from FinalizeMeetingPoll")
	}
}

// ============================================================================
// 4. Pillar C: SVG Seating, Waitlists, QR Check-In, CSV, .ics, CalDAV & Stores
// ============================================================================

func TestEventsSVGSeatingWaitlistQRCheckInCSVICSCalDAVAndStores(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	filePath := filepath.Join(t.TempDir(), "booking_state.json")
	fsStore, err := NewFileStore(filePath)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	eng, err := NewEngine(EngineConfig{
		Store:            fsStore,
		SigningSecret:    []byte("pillar-c-secret-key-32-bytes-ok!"),
		WaitlistOfferTTL: 30 * time.Minute,
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	_, err = eng.SaveVenue(ctx, Venue{
		ID:               "ven_hall",
		Slug:             "symphony-hall",
		Name:             "Symphony Hall",
		Address:          "100 Main St",
		TimeZone:         "America/New_York",
		FireCodeCapacity: 2,
		SeatingMap: &VenueSeatingMap{
			ViewBoxWidth:  600,
			ViewBoxHeight: 400,
			Fixtures:      []SeatingTableSpec{{ID: "stg", Label: "Main Stage", Shape: "stage", X: 100, Y: 20, Width: 400, Height: 50}},
			Seats: []SeatSpec{
				{ID: "A-1", Section: "Orchestra", Row: "A", Number: "1", TierID: "tier_eb", X: 200, Y: 140},
				{ID: "A-2", Section: "Orchestra", Row: "A", Number: "2", TierID: "tier_ga", X: 260, Y: 140, Accessible: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveVenue: %v", err)
	}

	_, _ = eng.SavePromoCode(ctx, PromoCode{
		ID: "prm_20", Code: "LAUNCH20", DiscountType: "percent_bps", DiscountValue: 2000, MaxUses: 10, Active: true,
	})

	sessStart := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	ev, err := eng.SaveEvent(ctx, Event{
		ID:              "ev_conf",
		Slug:            "gopher-gala",
		Title:           "Gopher Gala & Conference",
		Status:          "published",
		Format:          FormatInPerson,
		VenueID:         "ven_hall",
		TotalCapacity:   2,
		WaitlistEnabled: true,
		RSVPEnabled:     true,
		RSVPCapacity:    5,
		Series: RecurrenceSeries{
			StartDate:  "2026-12-20",
			StartClock: "09:00",
			Duration:   8 * time.Hour,
			TimeZone:   "America/New_York",
		},
		TicketTiers: []TicketTier{
			{ID: "tier_eb", Slug: "early-bird", Name: "Early Bird", Kind: "early_bird", Currency: "USD", PriceMinor: 10000, MaxQuantity: 1, RequiresSeatSelection: true, Active: true},
			{ID: "tier_ga", Slug: "ga", Name: "General Admission", Kind: "general", Currency: "USD", PriceMinor: 15000, MaxQuantity: 1, ActivateAfterTierSold: "tier_eb", RequiresSeatSelection: true, Active: true},
		},
		Tracks: []EventTrack{
			{ID: "trk_sys", Slug: "systems", Name: "Systems Track"},
			{ID: "trk_web", Slug: "web", Name: "Web Track"},
		},
		Sessions: []EventSession{
			{ID: "ses_1", TrackID: "trk_sys", Title: "Zero-Dep Kernel", StartUTC: sessStart, EndUTC: sessStart.Add(time.Hour), RoomCapacity: 1},
			{ID: "ses_2", TrackID: "trk_web", Title: "Overlap Talk", StartUTC: sessStart.Add(15 * time.Minute), EndUTC: sessStart.Add(75 * time.Minute), RoomCapacity: 10},
		},
	})
	if err != nil {
		t.Fatalf("SaveEvent: %v", err)
	}

	// Before Early Bird sells out, tier_ga (ActivateAfterTierSold="tier_eb") must be inactive!
	avail0, err := eng.GetEventAvailability(ctx, ev.ID, "")
	if err != nil {
		t.Fatalf("GetEventAvailability: %v", err)
	}
	if !avail0.TierActive["tier_eb"] || avail0.TierActive["tier_ga"] {
		t.Fatalf("expected tier_eb active and tier_ga gated until tier_eb sells out: %+v", avail0.TierActive)
	}

	// Buy Early Bird seat A-1 with promo code LAUNCH20 (20% off 10000 = 8000)
	ord1, tkts1, err := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		EventID:        ev.ID,
		TierQuantities: map[string]int{"tier_eb": 1},
		SeatIDs:        []string{"A-1"},
		BuyerName:      "=CMD|' /C calc'!A0", // OWASP formula injection attempt!
		BuyerEmail:     "buyer1@example.com",
		BuyerTimeZone:  "America/New_York",
		PromoCode:      "launch20",
		PaidMinor:      8000,
	})
	if err != nil {
		t.Fatalf("Early Bird ConfirmTicketOrder failed: %v", err)
	}
	if ord1.TotalMinor != 8000 || ord1.DiscountMinor != 2000 {
		t.Fatalf("expected 8000 total / 2000 promo discount, got %+v", ord1)
	}

	// Now tier_eb is sold out -> tier_ga auto-activates!
	avail1, _ := eng.GetEventAvailability(ctx, ev.ID, "")
	if !avail1.TierActive["tier_ga"] {
		t.Fatalf("expected tier_ga to auto-activate once tier_eb sold out: %+v", avail1.TierActive)
	}

	// Buy GA seat A-2 -> venue hits FireCodeCapacity (2/2)!
	ord2, tkts2, err := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		EventID:        ev.ID,
		TierQuantities: map[string]int{"tier_ga": 1},
		SeatIDs:        []string{"A-2"},
		BuyerName:      "Buyer Two",
		BuyerEmail:     "buyer2@example.com",
		BuyerTimeZone:  "UTC",
		PaidMinor:      15000,
	})
	if err != nil {
		t.Fatalf("GA ConfirmTicketOrder failed: %v", err)
	}

	// Render pure-SVG Venue Seating Map & verify zero inline style= or on*= attributes!
	seatingSVG, err := eng.RenderVenueSeatingSVG(ctx, ev.ID, "")
	if err != nil {
		t.Fatalf("RenderVenueSeatingSVG failed: %v", err)
	}
	if strings.Contains(seatingSVG, "style=") || strings.Contains(seatingSVG, "onclick=") {
		t.Fatalf("CSP violation in RenderVenueSeatingSVG: %s", seatingSVG)
	}
	if !strings.Contains(seatingSVG, `data-rg-seat-state="sold"`) {
		t.Fatalf("expected sold seat states in SVG seating map")
	}

	// Join Waitlist for sold-out tier_ga -> Cancel ord2 -> Verify Priority Claim Hold Token auto-issued -> Claim it!
	wl, err := eng.JoinWaitlist(ctx, WaitlistEntry{
		TargetKind:    "event_tier",
		EventID:       ev.ID,
		TierID:        "tier_ga",
		Quantity:      1,
		CustomerName:  "Waitlist Winner",
		CustomerEmail: "waitlist@example.com",
	})
	if err != nil {
		t.Fatalf("JoinWaitlist: %v", err)
	}
	_, _, promoted, err := eng.CancelTicketOrder(ctx, ord2.ID, now.Add(72*time.Hour))
	if err != nil || promoted == nil || promoted.ID != wl.ID || promoted.OfferClaimToken == "" {
		t.Fatalf("expected waitlist entry %s to be promoted with Priority Claim Hold Token, got %+v (err=%v)", wl.ID, promoted, err)
	}
	// Random outsider cannot steal the seat because the Priority Claim Hold locks capacity!
	if _, _, stealErr := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		EventID:        ev.ID,
		TierQuantities: map[string]int{"tier_ga": 1},
		SeatIDs:        []string{"A-2"},
		BuyerName:      "Outsider",
		BuyerEmail:     "outsider@example.com",
		BuyerTimeZone:  "UTC",
		PaidMinor:      15000,
	}); !errors.Is(stealErr, ErrCapacityExhausted) && !errors.Is(stealErr, ErrSeatUnavailable) {
		t.Fatalf("expected outsider blocked by waitlist priority hold, got %v", stealErr)
	}
	// Promoted waitlist customer claims using WaitlistClaimToken!
	_, wlTkts, err := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		WaitlistClaimToken: promoted.OfferClaimToken,
		SeatIDs:            []string{"A-2"},
		BuyerName:          "Waitlist Winner",
		BuyerEmail:         "waitlist@example.com",
		BuyerTimeZone:      "UTC",
		PaidMinor:          15000,
	})
	if err != nil || len(wlTkts) != 1 {
		t.Fatalf("Waitlist Priority Claim checkout failed: %v", err)
	}

	// Multi-Track Personal Agenda: register tkts1[0] into ses_1 (capacity=1), reject overlapping ses_2 and second attendee in ses_1!
	if _, err := eng.RegisterAttendeeSession(ctx, tkts1[0].ID, "ses_1"); err != nil {
		t.Fatalf("RegisterAttendeeSession ses_1 failed: %v", err)
	}
	if _, err := eng.RegisterAttendeeSession(ctx, tkts1[0].ID, "ses_2"); !errors.Is(err, ErrSlotUnavailable) && !errors.Is(err, ErrValidation) {
		t.Fatalf("expected parallel session conflict error for overlapping ses_2, got %v", err)
	}
	if _, err := eng.RegisterAttendeeSession(ctx, wlTkts[0].ID, "ses_1"); !errors.Is(err, ErrCapacityExhausted) {
		t.Fatalf("expected ErrCapacityExhausted for room capacity=1 on ses_1, got %v", err)
	}

	// Clean-room ISO/IEC 18004 QR SVG + PNG + Anti-Passback Check-In + Undo + Ticket Transfer QR rotation
	qrSVG, err := RenderQRCodeSVG(tkts1[0].QRToken, 240, "Gala Ticket QR")
	if err != nil || !strings.HasPrefix(qrSVG, "<svg") || strings.Contains(qrSVG, "style=") {
		t.Fatalf("invalid or non-CSP QR SVG: err=%v svg=%s", err, qrSVG)
	}
	qrPNG, err := RenderQRCodePNG(tkts1[0].QRToken, 4)
	if err != nil || len(qrPNG) < 64 {
		t.Fatalf("RenderQRCodePNG failed: %v", err)
	}

	// Wrong event check
	wrongEvScan, err := eng.ScanCheckIn(ctx, CheckInRequest{TokenOrCode: tkts1[0].QRToken, ExpectedEvent: "other_event", DoorID: "North", OperatorID: "op1"})
	if err != nil || wrongEvScan.Valid || wrongEvScan.AlertCode != "WRONG_EVENT" {
		t.Fatalf("expected WRONG_EVENT scan alert, got %+v (%v)", wrongEvScan, err)
	}
	// First valid door check-in
	okScan, err := eng.ScanCheckIn(ctx, CheckInRequest{TokenOrCode: tkts1[0].QRToken, ExpectedEvent: ev.ID, DoorID: "North", OperatorID: "op1"})
	if err != nil || !okScan.Valid || okScan.AlertCode != "OK" {
		t.Fatalf("expected OK first check-in, got %+v (%v)", okScan, err)
	}
	// Second scan -> Anti-passback ALREADY_CHECKED_IN!
	dupScan, err := eng.ScanCheckIn(ctx, CheckInRequest{TokenOrCode: tkts1[0].QRToken, ExpectedEvent: ev.ID, DoorID: "South", OperatorID: "op2"})
	if err != nil || dupScan.Valid || dupScan.AlertCode != "ALREADY_CHECKED_IN" || dupScan.PriorCheckedInDoor != "North" {
		t.Fatalf("expected ALREADY_CHECKED_IN anti-passback alert showing North door, got %+v (%v)", dupScan, err)
	}
	// Undo check-in
	if _, err := eng.UndoTicketCheckIn(ctx, tkts1[0].ID); err != nil {
		t.Fatalf("UndoTicketCheckIn: %v", err)
	}
	// Transfer ticket rotates QR token so old QR fails!
	oldQR := tkts1[0].QRToken
	transferred, err := eng.TransferTicket(ctx, tkts1[0].ID, "New Attendee", "new@example.com")
	if err != nil || transferred.QRToken == oldQR {
		t.Fatalf("TransferTicket did not rotate QRToken: %v", err)
	}
	oldScan, _ := eng.ScanCheckIn(ctx, CheckInRequest{TokenOrCode: oldQR, ExpectedEvent: ev.ID})
	if oldScan.Valid {
		t.Fatalf("expected old QR token prior to TransferTicket to be rejected!")
	}
	// Cancelled ticket scan must reject with CANCELLED_OR_UNPAID
	cancScan, _ := eng.ScanCheckIn(ctx, CheckInRequest{TokenOrCode: tkts2[0].QRToken, ExpectedEvent: ev.ID})
	if cancScan.Valid || cancScan.AlertCode != "CANCELLED_OR_UNPAID" {
		t.Fatalf("expected CANCELLED_OR_UNPAID for cancelled order ticket, got %+v", cancScan)
	}

	// OWASP Formula-Injection-Safe CSV Export
	csvBytes, err := eng.ExportEventAttendeesCSV(ctx, ev.ID)
	if err != nil {
		t.Fatalf("ExportEventAttendeesCSV: %v", err)
	}
	if bytes.Contains(csvBytes, []byte(",=CMD")) || !strings.HasPrefix(SanitizeCSVCell("=CMD|' /C calc'!A0"), "'=") {
		t.Fatalf("CSV export failed to neutralize formula injection: %s", string(csvBytes))
	}

	// RFC 5545 .ics round-trip + Signed Subscription Feed + ETag 304 + Revocation + HTTP CalDAV REPORT/VFREEBUSY
	feedTok, err := eng.IssueSubscriptionFeedToken(ctx, "public", "all", "", 24*time.Hour)
	if err != nil {
		t.Fatalf("IssueSubscriptionFeedToken: %v", err)
	}
	mux := eng.Handler(HandlerOptions{Prefix: "/booking"})

	reqFeed := httptest.NewRequest(http.MethodGet, "/booking/feeds/"+feedTok, nil)
	recFeed := httptest.NewRecorder()
	mux.ServeHTTP(recFeed, reqFeed)
	if recFeed.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from .ics feed, got %d: %s", recFeed.Code, recFeed.Body.String())
	}
	etag := recFeed.Header().Get("ETag")
	if etag == "" || !strings.Contains(recFeed.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("expected strong ETag and strict CSP header on HTTP handler")
	}
	parsedCal, err := ParseICS(recFeed.Body.Bytes())
	if err != nil || len(parsedCal.Events) == 0 {
		t.Fatalf("ParseICS failed on subscription feed: %v", err)
	}

	// Conditional If-None-Match -> 304 Not Modified
	req304 := httptest.NewRequest(http.MethodGet, "/booking/feeds/"+feedTok, nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	mux.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified for matching ETag, got %d", rec304.Code)
	}

	// Revoke feed -> 403 Forbidden
	feedClaims, err := VerifySubscriptionFeedToken(eng.SigningSecretCopy(), feedTok, now, nil)
	if err != nil {
		t.Fatalf("VerifySubscriptionFeedToken: %v", err)
	}
	if err := eng.RevokeSubscriptionFeed(ctx, feedClaims.FeedID); err != nil {
		t.Fatalf("RevokeSubscriptionFeed: %v", err)
	}
	reqRevoked := httptest.NewRequest(http.MethodGet, "/booking/feeds/"+feedTok, nil)
	recRevoked := httptest.NewRecorder()
	mux.ServeHTTP(recRevoked, reqRevoked)
	if recRevoked.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden after revoking feed, got %d", recRevoked.Code)
	}

	// CalDAV PROPFIND and VFREEBUSY REPORT
	reqProp := httptest.NewRequest("PROPFIND", "/booking/caldav/public", nil)
	recProp := httptest.NewRecorder()
	mux.ServeHTTP(recProp, reqProp)
	if recProp.Code != http.StatusMultiStatus || !strings.Contains(recProp.Body.String(), "calendar") {
		t.Fatalf("expected 207 Multi-Status on CalDAV PROPFIND, got %d", recProp.Code)
	}
	fbXML := `<C:free-busy-query xmlns:C="urn:ietf:params:xml:ns:caldav"><C:time-range start="20261201T000000Z" end="20261231T235959Z"/></C:free-busy-query>`
	reqFB := httptest.NewRequest("REPORT", "/booking/caldav/public", strings.NewReader(fbXML))
	recFB := httptest.NewRecorder()
	mux.ServeHTTP(recFB, reqFB)
	if recFB.Code != http.StatusOK || !strings.Contains(recFB.Body.String(), "BEGIN:VFREEBUSY") {
		t.Fatalf("expected VFREEBUSY response on CalDAV free-busy-query REPORT, got %d: %s", recFB.Code, recFB.Body.String())
	}

	// Verify FileStore reload preserves state
	reloadedFs, err := NewFileStore(filePath)
	if err != nil {
		t.Fatalf("reload FileStore: %v", err)
	}
	loadedSnap, err := reloadedFs.LoadState(ctx)
	if err != nil || len(loadedSnap.Events) != 1 || len(loadedSnap.Tickets) < 2 {
		t.Fatalf("FileStore reload lost state: %+v (%v)", loadedSnap, err)
	}

	// Verify SQLStore across BOTH SQLDialectQuestion ("?") and SQLDialectDollar ("$1")
	for _, dialect := range []SQLDialect{SQLDialectQuestion, SQLDialectDollar} {
		db := openMockBookingSQLDB(t)
		sqlStore, err := NewSQLStore(ctx, db, dialect, "tenant_alpha")
		if err != nil {
			t.Fatalf("NewSQLStore(%s): %v", dialect, err)
		}
		sqlEng, err := NewEngine(EngineConfig{
			Store:         sqlStore,
			SigningSecret: []byte("sql-store-secret-key-32-bytes-ok"),
			Now:           func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewEngine SQLStore(%s): %v", dialect, err)
		}
		if _, err := sqlEng.SaveService(ctx, Service{
			ID: "svc_sql", Slug: "sql-svc", Name: "SQL Service", DurationMins: 30, Currency: "USD", MaxAttendees: 1, Active: true,
		}); err != nil {
			t.Fatalf("SQLStore(%s) SaveService: %v", dialect, err)
		}
		stSQL, err := sqlStore.LoadState(ctx)
		if err != nil || stSQL.Version == 0 || stSQL.Services["svc_sql"].Name != "SQL Service" {
			t.Fatalf("SQLStore(%s) LoadState mismatch: %+v (%v)", dialect, stSQL, err)
		}
		// Stale expectedVersion CAS must fail with ErrVersionConflict
		if casErr := sqlStore.SaveStateCAS(ctx, stSQL.Version-1, stSQL); !errors.Is(casErr, ErrVersionConflict) {
			t.Fatalf("SQLStore(%s) expected ErrVersionConflict on stale version, got %v", dialect, casErr)
		}
		_ = db.Close()
	}

	// Verify OpenAPI 3.1 endpoint via HTTP
	reqOA := httptest.NewRequest(http.MethodGet, "/booking/openapi.json", nil)
	recOA := httptest.NewRecorder()
	mux.ServeHTTP(recOA, reqOA)
	var oaDoc map[string]any
	if err := json.Unmarshal(recOA.Body.Bytes(), &oaDoc); err != nil || oaDoc["openapi"] != "3.1.0" {
		t.Fatalf("expected OpenAPI 3.1.0 spec from /booking/openapi.json, got %v (%v)", oaDoc, err)
	}
}

// ============================================================================
// Minimal Zero-Dependency In-Memory database/sql/driver for SQLStore Tests
// ============================================================================

var (
	mockSQLDriverOnce sync.Once
	mockSQLSeq        atomic.Int64
	mockSQLRegistry   sync.Map // dsn -> *mockSQLState
)

type mockSQLState struct {
	mu        sync.Mutex
	snapshots map[string]struct {
		version int64
		payload string
	}
}

type mockSQLDriver struct{}

func (d *mockSQLDriver) Open(dsn string) (driver.Conn, error) {
	v, _ := mockSQLRegistry.LoadOrStore(dsn, &mockSQLState{
		snapshots: make(map[string]struct {
			version int64
			payload string
		}),
	})
	return &mockSQLConn{st: v.(*mockSQLState)}, nil
}

type mockSQLConn struct {
	st *mockSQLState
}

func (c *mockSQLConn) Prepare(query string) (driver.Stmt, error) {
	return &mockSQLStmt{st: c.st, query: query}, nil
}
func (c *mockSQLConn) Close() error              { return nil }
func (c *mockSQLConn) Begin() (driver.Tx, error) { return &mockSQLTx{}, nil }

type mockSQLTx struct{}

func (t *mockSQLTx) Commit() error   { return nil }
func (t *mockSQLTx) Rollback() error { return nil }

type mockSQLStmt struct {
	st    *mockSQLState
	query string
}

func (s *mockSQLStmt) Close() error  { return nil }
func (s *mockSQLStmt) NumInput() int { return -1 }

func (s *mockSQLStmt) Exec(args []driver.Value) (driver.Result, error) {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	q := strings.ToUpper(strings.TrimSpace(s.query))
	switch {
	case strings.HasPrefix(q, "CREATE "):
		return driver.RowsAffected(0), nil
	case strings.HasPrefix(q, "INSERT INTO BOOKING_OS_SNAPSHOTS"):
		key := fmt.Sprint(args[0])
		if _, exists := s.st.snapshots[key]; exists {
			return nil, errors.New("duplicate primary key")
		}
		ver, _ := args[1].(int64)
		s.st.snapshots[key] = struct {
			version int64
			payload string
		}{version: ver, payload: fmt.Sprint(args[2])}
		return driver.RowsAffected(1), nil
	case strings.HasPrefix(q, "UPDATE BOOKING_OS_SNAPSHOTS"):
		nextVer, _ := args[0].(int64)
		payload := fmt.Sprint(args[1])
		key := fmt.Sprint(args[3])
		expVer, _ := args[4].(int64)
		cur, exists := s.st.snapshots[key]
		if !exists || cur.version != expVer {
			return driver.RowsAffected(0), nil
		}
		s.st.snapshots[key] = struct {
			version int64
			payload string
		}{version: nextVer, payload: payload}
		return driver.RowsAffected(1), nil
	case strings.HasPrefix(q, "DELETE "), strings.HasPrefix(q, "INSERT INTO BOOKING_OS_"):
		return driver.RowsAffected(1), nil
	default:
		return driver.RowsAffected(0), nil
	}
}

func (s *mockSQLStmt) Query(args []driver.Value) (driver.Rows, error) {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	key := fmt.Sprint(args[0])
	cur, ok := s.st.snapshots[key]
	if !ok {
		return &mockSQLRows{}, nil
	}
	return &mockSQLRows{
		rows: [][]driver.Value{{cur.version, cur.payload}},
	}, nil
}

type mockSQLRows struct {
	rows [][]driver.Value
	idx  int
}

func (r *mockSQLRows) Columns() []string { return []string{"version", "payload_json"} }
func (r *mockSQLRows) Close() error      { return nil }
func (r *mockSQLRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func openMockBookingSQLDB(t *testing.T) *sql.DB {
	t.Helper()
	mockSQLDriverOnce.Do(func() {
		sql.Register("rawgo_booking_mock_sql", &mockSQLDriver{})
	})
	dsn := fmt.Sprintf("mem_%d", mockSQLSeq.Add(1))
	db, err := sql.Open("rawgo_booking_mock_sql", dsn)
	if err != nil {
		t.Fatalf("sql.Open mock: %v", err)
	}
	return db
}

// ============================================================================
// 5. Representative Benchmarks (RRULE, Slot Engine, QR SVG, Lock Contention)
// ============================================================================

func BenchmarkExpandRecurrenceWindow(b *testing.B) {
	series := RecurrenceSeries{
		StartDate:  "2026-01-01",
		StartClock: "09:30",
		Duration:   45 * time.Minute,
		TimeZone:   "America/New_York",
		RRULE:      "FREQ=WEEKLY;BYDAY=MO,WE,FR;COUNT=156",
		ExDates:    []string{"2026-07-03", "2026-11-27"},
	}
	wStart := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	wEnd := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		occ, err := ExpandRecurrenceWindow(series, wStart, wEnd, 200)
		if err != nil || len(occ) == 0 {
			b.Fatalf("ExpandRecurrenceWindow: %v", err)
		}
	}
}

func BenchmarkSearchAvailableSlotsConjunctive(b *testing.B) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	eng, _ := NewEngine(EngineConfig{
		Store:         NewMemoryStore(),
		SigningSecret: []byte("bench-secret-key-32-bytes-long!!"),
		Now:           func() time.Time { return now },
	})
	_, _ = eng.SaveResource(ctx, Resource{ID: "r1", Slug: "room", Name: "Room", Kind: "room", PoolSlug: "exam", Quantity: 2, Active: true})
	_, _ = eng.SaveService(ctx, Service{
		ID: "s1", Slug: "scan", Name: "Scan", DurationMins: 30, SlotStepMins: 30, Currency: "USD", MaxAttendees: 1,
		RequiredResources: []ResourceRequirement{{PoolSlug: "exam", Quantity: 1}}, Active: true,
	})
	shifts := map[string][]ShiftInterval{
		"monday":    {{StartClock: "09:00", EndClock: "17:00"}},
		"tuesday":   {{StartClock: "09:00", EndClock: "17:00"}},
		"wednesday": {{StartClock: "09:00", EndClock: "17:00"}},
		"thursday":  {{StartClock: "09:00", EndClock: "17:00"}},
		"friday":    {{StartClock: "09:00", EndClock: "17:00"}},
	}
	for i := 0; i < 4; i++ {
		pid := fmt.Sprintf("p%d", i)
		_, _ = eng.SaveProvider(ctx, Provider{
			ID: pid, Handle: pid, Name: pid, Email: pid + "@example.com",
			TimeZone: "America/New_York", ServiceIDs: []string{"s1"}, WeeklyShifts: shifts, Active: true,
		})
	}
	q := SlotSearchQuery{
		ServiceID:       "s1",
		Mode:            ModeRoundRobin,
		WindowStartUTC:  time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		WindowEndUTC:    time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
		VisitorTimeZone: "Europe/London",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		slots, err := eng.SearchAvailableSlots(ctx, q)
		if err != nil || len(slots) == 0 {
			b.Fatalf("SearchAvailableSlots: %v", err)
		}
	}
}

func BenchmarkRenderQRCodeSVG(b *testing.B) {
	payload := "rg_bk1.eyJrIjoidGlja2V0IiwiaWQiOiJ0a3RfOGYzazkyIiwiZWlkIjoiZXZfY29uZiIsImlhdCI6MTc5NjA5NjQwMH0.9f8a7b6c5d4e3f2a1b0c"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		svg, err := RenderQRCodeSVG(payload, 200, "Ticket QR")
		if err != nil || len(svg) == 0 {
			b.Fatalf("RenderQRCodeSVG: %v", err)
		}
	}
}

func BenchmarkAvailability100ProvidersAndResources(b *testing.B) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	eng, _ := NewEngine(EngineConfig{
		Store:         NewMemoryStore(),
		SigningSecret: []byte("bench-100-secret-key-32-bytes!!"),
		Now:           func() time.Time { return now },
	})
	for i := 0; i < 100; i++ {
		rid := fmt.Sprintf("res_%03d", i)
		_, _ = eng.SaveResource(ctx, Resource{
			ID: rid, Slug: rid, Name: "Exam Room " + rid, Kind: "room",
			PoolSlug: "exam-pool", Quantity: 1, Active: true,
		})
	}
	_, _ = eng.SaveService(ctx, Service{
		ID: "svc_100", Slug: "multi-provider-scan", Name: "100-Provider Diagnostic",
		DurationMins: 30, SlotStepMins: 30, Currency: "USD", MaxAttendees: 1,
		RequiredResources: []ResourceRequirement{{PoolSlug: "exam-pool", Quantity: 1}},
		Active:            true,
	})
	shifts := map[string][]ShiftInterval{
		"monday":    {{StartClock: "09:00", EndClock: "17:00"}},
		"tuesday":   {{StartClock: "09:00", EndClock: "17:00"}},
		"wednesday": {{StartClock: "09:00", EndClock: "17:00"}},
		"thursday":  {{StartClock: "09:00", EndClock: "17:00"}},
		"friday":    {{StartClock: "09:00", EndClock: "17:00"}},
	}
	zones := []string{"America/New_York", "America/Chicago", "America/Los_Angeles", "Europe/London", "Asia/Tokyo"}
	for i := 0; i < 100; i++ {
		pid := fmt.Sprintf("prv_%03d", i)
		_, _ = eng.SaveProvider(ctx, Provider{
			ID: pid, Handle: pid, Name: "Provider " + pid, Email: pid + "@clinic.example",
			TimeZone: zones[i%len(zones)], ServiceIDs: []string{"svc_100"}, WeeklyShifts: shifts, Active: true,
		})
	}
	q := SlotSearchQuery{
		ServiceID:       "svc_100",
		Mode:            ModeRoundRobin,
		WindowStartUTC:  time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		WindowEndUTC:    time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
		VisitorTimeZone: "America/New_York",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		slots, err := eng.SearchAvailableSlots(ctx, q)
		if err != nil || len(slots) == 0 {
			b.Fatalf("SearchAvailableSlots(100 providers/resources): %v", err)
		}
	}
}

func BenchmarkConcurrentTicketCheckInThroughput(b *testing.B) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	eng, _ := NewEngine(EngineConfig{
		Store:         NewMemoryStore(),
		SigningSecret: []byte("bench-checkin-secret-32-bytes!!"),
		Now:           func() time.Time { return now },
	})
	totalTickets := max(b.N, 512)
	_, _ = eng.SaveEvent(ctx, Event{
		ID: "ev_bench", Slug: "bench-summit", Title: "Benchmark Summit", Status: "published",
		Format: FormatInPerson, TotalCapacity: totalTickets + 64,
		Series: RecurrenceSeries{StartDate: "2026-12-15", StartClock: "09:00", Duration: 8 * time.Hour, TimeZone: "UTC"},
		TicketTiers: []TicketTier{
			{ID: "tr_ga", Slug: "ga", Name: "GA", Kind: "general", Currency: "USD", PriceMinor: 0, MaxQuantity: totalTickets + 64, Active: true},
		},
	})
	_, tkts, err := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		EventID:        "ev_bench",
		TierQuantities: map[string]int{"tr_ga": totalTickets},
		BuyerName:      "Bench Buyer",
		BuyerEmail:     "bench@example.com",
		BuyerTimeZone:  "UTC",
	})
	if err != nil || len(tkts) != totalTickets {
		b.Fatalf("seed tickets failed: len=%d err=%v", len(tkts), err)
	}
	var cursor atomic.Int64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			idx := int(cursor.Add(1)-1) % len(tkts)
			_, _ = eng.ScanCheckIn(ctx, CheckInRequest{
				TokenOrCode:   tkts[idx].QRToken,
				ExpectedEvent: "ev_bench",
				DoorID:        "gate-1",
				OperatorID:    "scanner-bench",
			})
		}
	})
}

func TestAdversarialDSTSeriesSplitWaitlistSeatStealAndCalDAVRedaction(t *testing.T) {
	ctx := context.Background()

	// 1. Invalid civil date vs Southern Hemisphere midnight DST gap & 30-min DST zone
	if _, err := ResolveLocalWallTime("2026-02-30", "10:00", "UTC", DSTReject); !errors.Is(err, ErrInvalidWallTime) {
		t.Fatalf("expected ErrInvalidWallTime for 2026-02-30, got %v", err)
	}
	if _, err := ResolveLocalWallTime("2026-09-06", "00:15", "America/Santiago", DSTReject); !errors.Is(err, ErrDSTNonexistentGap) {
		t.Fatalf("expected ErrDSTNonexistentGap for Santiago midnight spring-forward, got %v", err)
	}
	santiagoShifted, err := ResolveLocalWallTime("2026-09-06", "00:15", "America/Santiago", DSTCompatible)
	if err != nil || !santiagoShifted.IsDSTGap || santiagoShifted.Local.Hour() != 1 {
		t.Fatalf("expected Santiago shifted to 01:15 local, got %+v err=%v", santiagoShifted, err)
	}
	if _, err := ResolveLocalWallTime("2026-10-04", "02:15", "Australia/Lord_Howe", DSTReject); !errors.Is(err, ErrDSTNonexistentGap) {
		t.Fatalf("expected ErrDSTNonexistentGap for Lord Howe 30-min spring-forward, got %v", err)
	}
	lh1, err1 := ResolveLocalWallTime("2026-04-05", "01:45", "Australia/Lord_Howe", DSTFirstFold)
	lh2, err2 := ResolveLocalWallTime("2026-04-05", "01:45", "Australia/Lord_Howe", DSTSecondFold)
	if err1 != nil || err2 != nil || lh2.UTC.Sub(lh1.UTC) != 30*time.Minute {
		t.Fatalf("expected 30m delta on Australia/Lord_Howe fall-back fold, got %v vs %v (err1=%v err2=%v)", lh1.UTC, lh2.UTC, err1, err2)
	}

	// 2. RFC 5545 BYDAY ∩ BYMONTHDAY=-1 (month ending on a weekday)
	occsMonthEnd, err := ExpandRecurrenceWindow(RecurrenceSeries{
		StartDate:  "2026-01-01",
		StartClock: "09:00",
		Duration:   time.Hour,
		TimeZone:   "UTC",
		RRULE:      "FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYMONTHDAY=-1;COUNT=3",
	}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC), 10)
	if err != nil || len(occsMonthEnd) != 3 {
		t.Fatalf("expected 3 weekday month-end occurrences, got %d (err=%v)", len(occsMonthEnd), err)
	}
	if !strings.HasPrefix(occsMonthEnd[0].LocalStart.Format("2006-01-02"), "2026-03-31") ||
		!strings.HasPrefix(occsMonthEnd[1].LocalStart.Format("2006-01-02"), "2026-04-30") ||
		!strings.HasPrefix(occsMonthEnd[2].LocalStart.Format("2006-01-02"), "2026-06-30") {
		t.Fatalf("unexpected BYDAY∩BYMONTHDAY=-1 dates: %v, %v, %v", occsMonthEnd[0].LocalStart, occsMonthEnd[1].LocalStart, occsMonthEnd[2].LocalStart)
	}

	// 3. Series split COUNT conservation + active waitlist offer remapping + waitlist seat-steal rejection + PaymentID replay guard + ExpireDueHolds idempotency
	clock := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	eng, err := NewEngine(EngineConfig{
		Store:         NewMemoryStore(),
		SigningSecret: []byte("adversarial-booking-secret-32b!!"),
		Now:           func() time.Time { return clock },
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	_, _ = eng.SaveVenue(ctx, Venue{
		ID: "ven_adv", Slug: "adv-hall", Name: "Adv Hall", TimeZone: "UTC", FireCodeCapacity: 2,
		SeatingMap: &VenueSeatingMap{
			ViewBoxWidth: 400, ViewBoxHeight: 200,
			Seats: []SeatSpec{
				{ID: "S-1", Section: "A", Row: "1", Number: "1", X: 50, Y: 50},
				{ID: "S-2", Section: "A", Row: "1", Number: "2", X: 100, Y: 50},
			},
		},
	})
	evSplit, err := eng.SaveEvent(ctx, Event{
		ID: "ev_split", Slug: "weekly-workshop", Title: "Weekly Workshop", Status: "published",
		Format: FormatInPerson, VenueID: "ven_adv", TotalCapacity: 2, WaitlistEnabled: true,
		Series: RecurrenceSeries{
			StartDate: "2026-12-07", StartClock: "10:00", Duration: time.Hour, TimeZone: "UTC",
			RRULE: "FREQ=WEEKLY;COUNT=4",
		},
		TicketTiers: []TicketTier{
			{ID: "t_vip", Slug: "vip", Name: "VIP", Kind: "reserved_seat", Currency: "USD", PriceMinor: 1000, MaxQuantity: 2, Active: true},
		},
	})
	if err != nil {
		t.Fatalf("SaveEvent: %v", err)
	}
	splitOccs, _ := ExpandRecurrenceWindow(evSplit.Series, clock, clock.AddDate(0, 2, 0), 10)
	occ2Key := splitOccs[1].OccurrenceKey
	occ2Start := splitOccs[1].StartUTC

	// Buy S-1 & S-2 on 2nd occurrence, join waitlist, cancel 1 order -> offered hold on 2nd occurrence
	ordA, _, err := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		EventID: "ev_split", OccurrenceKey: occ2Key, TierQuantities: map[string]int{"t_vip": 1}, SeatIDs: []string{"S-1"},
		BuyerName: "Alice", BuyerEmail: "alice@example.com", BuyerTimeZone: "UTC", PaymentID: "pay_unique_1", PaidMinor: 1000,
	})
	if err != nil {
		t.Fatalf("ordA: %v", err)
	}
	// Replaying PaymentID "pay_unique_1" on another order MUST fail!
	if _, _, replayErr := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		EventID: "ev_split", OccurrenceKey: occ2Key, TierQuantities: map[string]int{"t_vip": 1}, SeatIDs: []string{"S-2"},
		BuyerName: "Mallory", BuyerEmail: "mallory@example.com", BuyerTimeZone: "UTC", PaymentID: "pay_unique_1", PaidMinor: 1000,
	}); !errors.Is(replayErr, ErrValidation) {
		t.Fatalf("expected ErrValidation on PaymentID replay, got %v", replayErr)
	}
	ordB, _, err := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		EventID: "ev_split", OccurrenceKey: occ2Key, TierQuantities: map[string]int{"t_vip": 1}, SeatIDs: []string{"S-2"},
		BuyerName: "Bob", BuyerEmail: "bob@example.com", BuyerTimeZone: "UTC", PaymentID: "pay_unique_2", PaidMinor: 1000,
	})
	if err != nil {
		t.Fatalf("ordB: %v", err)
	}
	wl, err := eng.JoinWaitlist(ctx, WaitlistEntry{
		TargetKind: "event_tier", EventID: "ev_split", OccurrenceKey: occ2Key, TierID: "t_vip", Quantity: 1,
		CustomerName: "Cara", CustomerEmail: "cara@example.com",
	})
	if err != nil {
		t.Fatalf("JoinWaitlist: %v", err)
	}
	if _, _, _, err := eng.CancelTicketOrder(ctx, ordB.ID, occ2Start); err != nil {
		t.Fatalf("CancelTicketOrder: %v", err)
	}
	_ = ordA

	// Split "this_and_following" at 2nd occurrence -> COUNT=4 becomes 1 before + 3 on nextEv, AND Cara's offered waitlist claim is remapped to nextEv!
	newSplitStart := occ2Start.Add(time.Hour)
	origEv, nextEv, err := eng.ApplyEventSeriesOverride(ctx, "ev_split", "this_and_following", occ2Key, OccurrenceOverride{
		TitleOverride: "Weekly Workshop (Updated)",
		NewStartUTC:   &newSplitStart,
	})
	if err != nil || nextEv == nil {
		t.Fatalf("ApplyEventSeriesOverride(this_and_following): %v", err)
	}
	origOccs, _ := ExpandRecurrenceWindow(origEv.Series, clock, clock.AddDate(0, 2, 0), 10)
	nextOccs, _ := ExpandRecurrenceWindow(nextEv.Series, clock, clock.AddDate(0, 2, 0), 10)
	if len(origOccs)+len(nextOccs) != 4 {
		t.Fatalf("expected split series to conserve COUNT=4 (1 + 3), got %d + %d", len(origOccs), len(nextOccs))
	}

	snap, _ := eng.Snapshot(ctx)
	remappedWL := snap.Waitlist[wl.ID]
	if remappedWL.EventID != nextEv.ID || remappedWL.OfferClaimToken == "" {
		t.Fatalf("expected waitlist entry remapped to %s with re-signed OfferClaimToken, got %+v", nextEv.ID, remappedWL)
	}

	// Waitlist seat-steal check: Alice's ticket for S-1 was ALSO remapped to nextEv on that occurrence!
	// Attempting to claim already-sold S-1 or nonexistent seat via WaitlistClaimToken MUST fail!
	if _, _, stealErr := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		WaitlistClaimToken: remappedWL.OfferClaimToken, SeatIDs: []string{"S-1"},
		BuyerName: "Cara", BuyerEmail: "cara@example.com", BuyerTimeZone: "UTC", PaymentID: "pay_cara_steal", PaidMinor: 1000,
	}); !errors.Is(stealErr, ErrSeatUnavailable) {
		t.Fatalf("expected ErrSeatUnavailable when waitlist claims already-sold seat S-1, got %v", stealErr)
	}
	if _, _, badSeatErr := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		WaitlistClaimToken: remappedWL.OfferClaimToken, SeatIDs: []string{"NONEXISTENT-SEAT"},
		BuyerName: "Cara", BuyerEmail: "cara@example.com", BuyerTimeZone: "UTC", PaymentID: "pay_cara_bad", PaidMinor: 1000,
	}); !errors.Is(badSeatErr, ErrSeatUnavailable) {
		t.Fatalf("expected ErrSeatUnavailable for nonexistent seat on waitlist claim, got %v", badSeatErr)
	}
	if _, _, claimErr := eng.ConfirmTicketOrder(ctx, ConfirmTicketOrderInput{
		WaitlistClaimToken: remappedWL.OfferClaimToken, SeatIDs: []string{"S-2"},
		BuyerName: "Cara", BuyerEmail: "cara@example.com", BuyerTimeZone: "UTC", PaymentID: "pay_cara_ok", PaidMinor: 1000,
	}); claimErr != nil {
		t.Fatalf("expected remapped waitlist claim on available seat S-2 to succeed, got %v", claimErr)
	}

	// 4. ExpireDueHolds returns ONLY newly expired holds + "provider" feed scope + CalDAV PII redaction & auth gate
	_, _ = eng.SaveProvider(ctx, Provider{
		ID: "prv_sec", Handle: "dr-sec", Name: "Dr. Sec", Email: "sec@rawgo.local", TimeZone: "UTC",
		ServiceIDs:   []string{"svc_sec"},
		WeeklyShifts: map[string][]ShiftInterval{"wednesday": {{StartClock: "09:00", EndClock: "17:00"}}},
		Active:       true,
	})
	_, _ = eng.SaveService(ctx, Service{
		ID: "svc_sec", Slug: "sec-consult", Name: "Confidential Consult", Format: FormatVirtual,
		DurationMins: 30, Currency: "USD", MaxAttendees: 1, Active: true,
	})
	apptSlot := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	_, err = eng.ConfirmAppointment(ctx, ConfirmAppointmentInput{
		ServiceID: "svc_sec", ProviderIDs: []string{"prv_sec"}, StartUTC: apptSlot,
		CustomerName: "Secret Patient", CustomerEmail: "secret.patient@example.com", CustomerTimeZone: "UTC",
		VirtualRoomURL: "https://video.example/private-room-xyz",
	})
	if err != nil {
		t.Fatalf("ConfirmAppointment: %v", err)
	}
	_, err = eng.CreateAppointmentHold(ctx, HoldAppointmentInput{
		ServiceID: "svc_sec", ProviderIDs: []string{"prv_sec"}, StartUTC: apptSlot.Add(time.Hour),
		CustomerName: "Temp Hold", CustomerEmail: "hold@example.com", TTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("CreateAppointmentHold: %v", err)
	}
	clock = clock.Add(10 * time.Minute)
	if n1, err := eng.ExpireDueHolds(ctx); err != nil || n1 != 1 {
		t.Fatalf("expected 1st ExpireDueHolds=1, got %d err=%v", n1, err)
	}
	if n2, err := eng.ExpireDueHolds(ctx); err != nil || n2 != 0 {
		t.Fatalf("expected 2nd idempotent ExpireDueHolds=0, got %d err=%v", n2, err)
	}

	// "provider" scope alias must render staff schedule (including Secret Patient), NOT public events
	provFeedTok, err := eng.IssueSubscriptionFeedToken(ctx, "provider", "prv_sec", "", time.Hour)
	if err != nil {
		t.Fatalf("IssueSubscriptionFeedToken(provider): %v", err)
	}
	icsBytes, _, err := eng.RenderSubscriptionICS(ctx, provFeedTok)
	if err != nil || !bytes.Contains(icsBytes, []byte("Secret Patient")) {
		t.Fatalf("expected provider feed to contain staff appointment, got err=%v body=%s", err, string(icsBytes))
	}

	// CalDAV unauthenticated GET must redact PII ("SUMMARY:Busy", no Secret Patient or private-room-xyz), and POST must return 403!
	h := eng.Handler(HandlerOptions{Prefix: "/booking"})
	anonGet := httptest.NewRecorder()
	h.ServeHTTP(anonGet, httptest.NewRequest(http.MethodGet, "/booking/caldav/prv_sec", nil))
	if anonGet.Code != http.StatusOK || strings.Contains(anonGet.Body.String(), "Secret Patient") || strings.Contains(anonGet.Body.String(), "private-room-xyz") {
		t.Fatalf("unauthenticated CalDAV GET leaked PII! status=%d body=%s", anonGet.Code, anonGet.Body.String())
	}
	if !strings.Contains(anonGet.Body.String(), "SUMMARY:Busy") {
		t.Fatalf("expected SUMMARY:Busy in redacted CalDAV response, got %s", anonGet.Body.String())
	}

	anonPost := httptest.NewRecorder()
	h.ServeHTTP(anonPost, httptest.NewRequest(http.MethodPost, "/booking/caldav/prv_sec", strings.NewReader(string(icsBytes))))
	if anonPost.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on unauthenticated CalDAV POST, got %d", anonPost.Code)
	}

	authPost := httptest.NewRecorder()
	h.ServeHTTP(authPost, httptest.NewRequest(http.MethodPost, "/booking/caldav/prv_sec?token="+provFeedTok, strings.NewReader(string(icsBytes))))
	if authPost.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on token-authenticated CalDAV POST, got %d: %s", authPost.Code, authPost.Body.String())
	}
}

func TestShiftDayOffIsolationOvernightShiftsAndOpenAPICSRF(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	eng, err := NewEngine(EngineConfig{
		Store:         NewMemoryStore(),
		SigningSecret: []byte("0123456789abcdef0123456789abcdef"),
		Now:           func() time.Time { return t0 },
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	// 1. Daytime-only Wednesday shift MUST NOT spill over into Wednesday night or Thursday day-off!
	_, _ = eng.SaveService(ctx, Service{
		ID: "svc_day", Slug: "day-svc", Name: "Day Service", Format: FormatVirtual,
		DurationMins: 30, Currency: "USD", MaxAttendees: 1, Active: true,
	})
	_, _ = eng.SaveProvider(ctx, Provider{
		ID: "prv_wed_only", Handle: "wed-only", Name: "Dr. Wednesday", Email: "wed@rawgo.local", TimeZone: "UTC",
		ServiceIDs:   []string{"svc_day"},
		WeeklyShifts: map[string][]ShiftInterval{"wednesday": {{StartClock: "09:00", EndClock: "17:00"}}},
		Active:       true,
	})
	thuSlots, err := eng.SearchAvailableSlots(ctx, SlotSearchQuery{
		ServiceID:       "svc_day",
		VisitorTimeZone: "UTC",
		WindowStartUTC:  time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC),
		WindowEndUTC:    time.Date(2026, 12, 3, 23, 59, 0, 0, time.UTC),
	})
	if err != nil || len(thuSlots) != 0 {
		t.Fatalf("expected 0 slots on Thursday day-off for Wednesday-only provider, got %d err=%v", len(thuSlots), err)
	}

	// 2. True overnight shift (22:00-06:00 Wednesday) spans Wed 22:00..Thu 06:00, unless Thursday is a Holiday!
	_, _ = eng.SaveService(ctx, Service{
		ID: "svc_night", Slug: "night-svc", Name: "Night Triage", Format: FormatVirtual,
		DurationMins: 30, Currency: "USD", MaxAttendees: 1, Active: true,
	})
	_, _ = eng.SaveProvider(ctx, Provider{
		ID: "prv_night", Handle: "night-doc", Name: "Dr. Night", Email: "night@rawgo.local", TimeZone: "UTC",
		ServiceIDs:   []string{"svc_night"},
		WeeklyShifts: map[string][]ShiftInterval{"wednesday": {{StartClock: "22:00", EndClock: "06:00"}}},
		Holidays:     []string{"2026-12-10"}, // Second Thursday is a holiday
		Active:       true,
	})
	if _, err := eng.ConfirmAppointment(ctx, ConfirmAppointmentInput{
		ServiceID: "svc_night", ProviderIDs: []string{"prv_night"},
		StartUTC:     time.Date(2026, 12, 2, 23, 0, 0, 0, time.UTC),
		CustomerName: "Late Caller", CustomerEmail: "late@example.com", CustomerTimeZone: "UTC",
	}); err != nil {
		t.Fatalf("expected Wed 23:00 inside 22:00-06:00 overnight shift to succeed, got %v", err)
	}
	if _, err := eng.ConfirmAppointment(ctx, ConfirmAppointmentInput{
		ServiceID: "svc_night", ProviderIDs: []string{"prv_night"},
		StartUTC:     time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC),
		CustomerName: "Early Thu Caller", CustomerEmail: "thu@example.com", CustomerTimeZone: "UTC",
	}); err != nil {
		t.Fatalf("expected Thu 02:00 inside Wed 22:00-06:00 overnight shift to succeed, got %v", err)
	}
	if _, err := eng.ConfirmAppointment(ctx, ConfirmAppointmentInput{
		ServiceID: "svc_night", ProviderIDs: []string{"prv_night"},
		StartUTC:     time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
		CustomerName: "Holiday Caller", CustomerEmail: "hol@example.com", CustomerTimeZone: "UTC",
	}); !errors.Is(err, ErrSlotUnavailable) {
		t.Fatalf("expected Thu 2026-12-10 holiday to block overnight spillover, got %v", err)
	}

	// 3. 00:00-23:59 all-day shift covers 23:30..00:00 midnight boundary!
	_, _ = eng.SaveService(ctx, Service{
		ID: "svc_24h", Slug: "svc-24h", Name: "24h On-Call", Format: FormatVirtual,
		DurationMins: 30, Currency: "USD", MaxAttendees: 1, Active: true,
	})
	_, _ = eng.SaveProvider(ctx, Provider{
		ID: "prv_24h", Handle: "oncall-24h", Name: "Dr. 24h", Email: "24h@rawgo.local", TimeZone: "UTC",
		ServiceIDs:   []string{"svc_24h"},
		WeeklyShifts: map[string][]ShiftInterval{"wednesday": {{StartClock: "00:00", EndClock: "23:59"}}},
		Active:       true,
	})
	if _, err := eng.ConfirmAppointment(ctx, ConfirmAppointmentInput{
		ServiceID: "svc_24h", ProviderIDs: []string{"prv_24h"},
		StartUTC:     time.Date(2026, 12, 2, 23, 30, 0, 0, time.UTC),
		CustomerName: "Midnight Caller", CustomerEmail: "mid@example.com", CustomerTimeZone: "UTC",
	}); err != nil {
		t.Fatalf("expected 23:30..00:00 slot on 00:00-23:59 shift to succeed, got %v", err)
	}

	// 4. OpenAPI 3.1 operations all declare "responses", and HTTP handler blocks text/plain form CSRF!
	spec := eng.OpenAPISpec("/booking")
	paths, _ := spec["paths"].(map[string]any)
	for pathKey, rawOps := range paths {
		ops, _ := rawOps.(map[string]any)
		for method, rawOp := range ops {
			opMap, _ := rawOp.(map[string]any)
			if _, hasResp := opMap["responses"]; !hasResp {
				t.Fatalf("OpenAPI 3.1 operation %s %s missing responses object", method, pathKey)
			}
		}
	}
	h := eng.Handler(HandlerOptions{Prefix: "/booking"})
	csrfReq := httptest.NewRequest(http.MethodPost, "/booking/holds/appointment", strings.NewReader(`{"service_id":"svc_24h"}`))
	csrfReq.Header.Set("Content-Type", "text/plain")
	csrfRec := httptest.NewRecorder()
	h.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on text/plain simple-request CSRF POST, got %d", csrfRec.Code)
	}
}
