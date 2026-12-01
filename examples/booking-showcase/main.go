// Command booking-showcase demonstrates direct standalone composition of
// github.com/ericsonweah/rawgo/primitives/booking in an ordinary Go net/http
// application with ZERO MVC imports, ZERO sibling RawGo primitives, and ZERO third-party dependencies.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/booking"
)

func buildStandaloneBookingEngine(nowFn func() time.Time) (*booking.Engine, error) {
	ctx := context.Background()
	eng, err := booking.NewEngine(booking.EngineConfig{
		Store:         booking.NewMemoryStore(),
		SigningSecret: []byte("standalone-booking-showcase-secret-32b"),
		Now:           nowFn,
	})
	if err != nil {
		return nil, err
	}

	_, _ = eng.SaveLocation(ctx, booking.Location{
		ID: "loc_hq", Slug: "nyc-clinic", Name: "Midtown Clinic", TimeZone: "America/New_York", Active: true,
	})
	_, _ = eng.SaveResource(ctx, booking.Resource{
		ID: "res_room_a", Slug: "exam-room-a", Name: "Exam Room A", Kind: "room",
		PoolSlug: "exam-room", LocationID: "loc_hq", Quantity: 1, Active: true,
	})
	shifts := map[string][]booking.ShiftInterval{
		"monday":    {{StartClock: "09:00", EndClock: "17:00", LocationID: "loc_hq"}},
		"tuesday":   {{StartClock: "09:00", EndClock: "17:00", LocationID: "loc_hq"}},
		"wednesday": {{StartClock: "09:00", EndClock: "17:00", LocationID: "loc_hq"}},
		"thursday":  {{StartClock: "09:00", EndClock: "17:00", LocationID: "loc_hq"}},
		"friday":    {{StartClock: "09:00", EndClock: "17:00", LocationID: "loc_hq"}},
	}
	_, _ = eng.SaveProvider(ctx, booking.Provider{
		ID: "prv_vance", Handle: "dr-vance", Name: "Dr. Elena Vance", Email: "vance@clinic.example",
		TimeZone: "America/New_York", LocationIDs: []string{"loc_hq"}, ServiceIDs: []string{"svc_consult"},
		WeeklyShifts: shifts, Active: true,
	})
	_, _ = eng.SaveService(ctx, booking.Service{
		ID: "svc_consult", Slug: "specialist-consult", Name: "Specialist Consultation",
		Format: booking.FormatInPerson, DurationMins: 30, SlotStepMins: 30,
		Currency: "USD", PriceMinor: 12000, MaxAttendees: 1,
		RequiredResources: []booking.ResourceRequirement{{PoolSlug: "exam-room", Quantity: 1}},
		Active:            true,
	})
	_, _ = eng.SaveEvent(ctx, booking.Event{
		ID: "ev_summit", Slug: "systems-summit", Title: "Standalone Go Systems Summit",
		Status: "published", Format: booking.FormatHybrid, TotalCapacity: 100,
		Series: booking.RecurrenceSeries{
			StartDate: "2027-04-13", StartClock: "10:00", Duration: 2 * time.Hour,
			TimeZone: "America/New_York", RRULE: "FREQ=MONTHLY;BYDAY=2TU;COUNT=3",
		},
		TicketTiers: []booking.TicketTier{
			{ID: "tr_ga", Slug: "ga", Name: "General Admission", Kind: "general", Currency: "USD", PriceMinor: 0, MaxQuantity: 100, Active: true},
		},
	})
	return eng, nil
}

func newHandler(nowFn func() time.Time) (http.Handler, *booking.Engine, error) {
	eng, err := buildStandaloneBookingEngine(nowFn)
	if err != nil {
		return nil, nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", eng.Handler(booking.HandlerOptions{Prefix: "/api"}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"version": booking.Version,
		})
	})
	return mux, eng, nil
}

func main() {
	addr := ":8128"
	if v := os.Getenv("PORT"); v != "" {
		addr = ":" + v
	}
	h, _, err := newHandler(nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("booking-showcase listening on %s\n", addr)
	log.Fatal(http.ListenAndServe(addr, h))
}
