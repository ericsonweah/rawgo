package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	bookingpack "github.com/ericsonweah/rawgo/mvc/packs/booking"
	rawbooking "github.com/ericsonweah/rawgo/primitives/booking"
	"github.com/ericsonweah/rawgo/primitives/pdf"
)

type bookingInspectReport struct {
	Status                string `json:"status"`
	BookingVersion        string `json:"booking_version"`
	DSTVerified           bool   `json:"dst_verified"`
	RRULEOccurrences      int    `json:"rrule_occurrences"`
	ConcurrentRacers      int    `json:"concurrent_racers"`
	ConcurrentSlotWinners int32  `json:"concurrent_slot_winners"`
	ExpiredHoldsSwept     int    `json:"expired_holds_swept"`
	ICSRoundTripEvents    int    `json:"ics_round_trip_events"`
	PDFBadgePages         int    `json:"pdf_badge_pages"`
	LedgerBalanced        bool   `json:"ledger_balanced"`
}

func cmdBookingInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("booking-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Booking, Appointments, Calendars & Events OS self-test")
	statePath := fs.String("state", "", "Path to booking_state.json for CLI import/export/hold-sweep operations")
	exportICS := fs.String("export-ics", "", "Export public/appointments calendar from --state to an RFC 5545 .ics file")
	importICS := fs.String("import-ics", "", "Import an RFC 5545 .ics file into --state (as external busy blocks or events)")
	providerID := fs.String("provider", "", "Optional Provider ID to attach imported .ics busy blocks to")
	sweepHolds := fs.Bool("sweep-holds", false, "Sweep expired checkout holds & waitlist offers on --state")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Operational CLI mode on --state: .ics export, .ics import, or hold expiry cleanup
	if *exportICS != "" || *importICS != "" || *sweepHolds {
		if *statePath == "" {
			fmt.Fprintln(stderr, "booking-inspect: --state <path> is required for --export-ics, --import-ics, or --sweep-holds")
			return 2
		}
		store, err := rawbooking.NewFileStore(*statePath)
		if err != nil {
			fmt.Fprintf(stderr, "booking-inspect: open state failed: %v\n", err)
			return 1
		}
		eng, err := rawbooking.NewEngine(rawbooking.EngineConfig{
			Store:         store,
			SigningSecret: []byte("rawgo-cli-booking-inspect-key-32"),
		})
		if err != nil {
			fmt.Fprintf(stderr, "booking-inspect: engine init failed: %v\n", err)
			return 1
		}

		out := map[string]any{"status": "ok", "state": *statePath}

		if *sweepHolds {
			n, sErr := eng.ExpireDueHolds(ctx)
			if sErr != nil {
				fmt.Fprintf(stderr, "booking-inspect: sweep-holds failed: %v\n", sErr)
				return 1
			}
			out["expired_holds_swept"] = n
		}

		if *importICS != "" {
			rawBytes, rErr := os.ReadFile(*importICS)
			if rErr != nil {
				fmt.Fprintf(stderr, "booking-inspect: read --import-ics failed: %v\n", rErr)
				return 1
			}
			cal, pErr := rawbooking.ParseICS(rawBytes)
			if pErr != nil {
				fmt.Fprintf(stderr, "booking-inspect: ParseICS failed: %v\n", pErr)
				return 1
			}
			importedCount := 0
			if *providerID != "" {
				snap, _ := eng.Snapshot(ctx)
				prv, ok := snap.Providers[*providerID]
				if !ok {
					fmt.Fprintf(stderr, "booking-inspect: provider %q not found\n", *providerID)
					return 1
				}
				for _, ev := range cal.Events {
					prv.ExternalBusy = append(prv.ExternalBusy, rawbooking.TimeInterval{
						StartUTC: ev.StartUTC, EndUTC: ev.EndUTC, Kind: "BUSY", Label: ev.Summary,
					})
					importedCount++
				}
				prv.ExternalBusy = rawbooking.MergeTimeIntervals(prv.ExternalBusy)
				if _, uErr := eng.SaveProvider(ctx, prv); uErr != nil {
					fmt.Fprintf(stderr, "booking-inspect: SaveProvider failed: %v\n", uErr)
					return 1
				}
			} else {
				for _, ev := range cal.Events {
					tz := ev.TimeZone
					if tz == "" || tz == "Local" {
						tz = "UTC"
					}
					dur := ev.EndUTC.Sub(ev.StartUTC)
					if dur <= 0 {
						dur = time.Hour
					}
					_, sErr := eng.SaveEvent(ctx, rawbooking.Event{
						Slug:   "imported-" + fmt.Sprintf("%d", time.Now().UnixNano()),
						Title:  firstNonEmptyCLI(ev.Summary, "Imported Event"),
						Status: "published",
						Format: rawbooking.FormatInPerson,
						Series: rawbooking.RecurrenceSeries{
							StartDate:  ev.StartUTC.UTC().Format("2006-01-02"),
							StartClock: ev.StartUTC.UTC().Format("15:04"),
							AllDay:     ev.AllDay,
							Duration:   dur,
							TimeZone:   tz,
							RRULE:      ev.RRULE,
						},
					})
					if sErr == nil {
						importedCount++
					}
				}
			}
			out["imported_ics_items"] = importedCount
		}

		if *exportICS != "" {
			tok, tErr := eng.IssueSubscriptionFeedToken(ctx, "public", "all", "", time.Hour)
			if tErr != nil {
				fmt.Fprintf(stderr, "booking-inspect: IssueSubscriptionFeedToken failed: %v\n", tErr)
				return 1
			}
			icsBytes, _, rErr := eng.RenderSubscriptionICS(ctx, tok)
			if rErr != nil {
				fmt.Fprintf(stderr, "booking-inspect: RenderSubscriptionICS failed: %v\n", rErr)
				return 1
			}
			if wErr := os.WriteFile(*exportICS, icsBytes, 0o600); wErr != nil {
				fmt.Fprintf(stderr, "booking-inspect: write --export-ics failed: %v\n", wErr)
				return 1
			}
			out["exported_ics_bytes"] = len(icsBytes)
		}

		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(out)
		} else {
			fmt.Fprintf(stdout, "booking-inspect OK: %v\n", out)
		}
		return 0
	}

	if !*selfTest {
		fmt.Fprintln(stderr, "booking-inspect: specify --self-test or --state <path> [--export-ics | --import-ics | --sweep-holds]")
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-booking-inspect-*")
	if err != nil {
		fmt.Fprintf(stderr, "booking-inspect: tempdir error: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	// 1. DST & RRULE verification
	if _, err := rawbooking.ResolveLocalWallTime("2026-03-08", "02:30", "America/New_York", rawbooking.DSTReject); !errors.Is(err, rawbooking.ErrDSTNonexistentGap) {
		fmt.Fprintf(stderr, "booking-inspect FAILED DST gap check: %v\n", err)
		return 1
	}
	occ, err := rawbooking.ExpandRecurrenceWindow(
		rawbooking.RecurrenceSeries{
			StartDate: "2026-01-13", StartClock: "10:00", Duration: time.Hour, TimeZone: "America/New_York",
			RRULE: "FREQ=MONTHLY;BYDAY=2TU;COUNT=4",
		},
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
		10,
	)
	if err != nil || len(occ) != 4 {
		fmt.Fprintf(stderr, "booking-inspect FAILED RRULE check: len=%d err=%v\n", len(occ), err)
		return 1
	}

	// 2. Full MVC Booking Pack + Concurrency + Hold Sweep + .ics Round-Trip + PDF Badge
	var clockUnix atomic.Int64
	baseNow := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	clockUnix.Store(baseNow.Unix())

	pack := bookingpack.New(bookingpack.Options{
		StatePath: filepath.Join(tmpDir, "booking_state.json"),
		Now:       func() time.Time { return time.Unix(clockUnix.Load(), 0).UTC() },
	})
	if err := pack.InitializeStandalone(tmpDir, "rawgo-cli-booking-selftest-secret"); err != nil {
		fmt.Fprintf(stderr, "booking-inspect FAILED InitializeStandalone: %v\n", err)
		return 1
	}
	defer func() { _ = pack.Shutdown(ctx) }()

	_, _ = pack.Engine.SaveProvider(ctx, rawbooking.Provider{
		ID: "prv_cli", Handle: "cli-host", Name: "CLI Host", Email: "cli@rawgo.local",
		TimeZone: "UTC", ServiceIDs: []string{"svc_cli"},
		WeeklyShifts: map[string][]rawbooking.ShiftInterval{"wednesday": {{StartClock: "09:00", EndClock: "17:00"}}},
		Active:       true,
	})
	_, _ = pack.Engine.SaveService(ctx, rawbooking.Service{
		ID: "svc_cli", Slug: "cli-consult", Name: "CLI Consult", Format: rawbooking.FormatVirtual,
		DurationMins: 60, Currency: "USD", PriceMinor: 10000, MaxAttendees: 1, Active: true,
	})

	// 30 concurrent goroutines race for a single hold -> exactly 1 winner
	const racers = 30
	slot := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	var winners atomic.Int32
	gate := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-gate
			if _, hErr := pack.Engine.CreateAppointmentHold(ctx, rawbooking.HoldAppointmentInput{
				ServiceID: "svc_cli", ProviderIDs: []string{"prv_cli"}, StartUTC: slot,
				CustomerName: fmt.Sprintf("Racer %d", idx), CustomerEmail: fmt.Sprintf("r%d@example.com", idx),
			}); hErr == nil {
				winners.Add(1)
			}
		}(i)
	}
	close(gate)
	wg.Wait()
	if winners.Load() != 1 {
		fmt.Fprintf(stderr, "booking-inspect FAILED concurrency check: winners=%d\n", winners.Load())
		return 1
	}

	// Advance clock 15m and sweep due holds (and verify idempotent second sweep returns 0)
	clockUnix.Add(int64((15 * time.Minute).Seconds()))
	swept, err := pack.SweepExpiredHoldsAndNotify(ctx)
	if err != nil || swept != 1 {
		fmt.Fprintf(stderr, "booking-inspect FAILED hold sweep: swept=%d err=%v\n", swept, err)
		return 1
	}
	if sweptAgain, err2 := pack.SweepExpiredHoldsAndNotify(ctx); err2 != nil || sweptAgain != 0 {
		fmt.Fprintf(stderr, "booking-inspect FAILED idempotent hold sweep: sweptAgain=%d err=%v\n", sweptAgain, err2)
		return 1
	}

	// Event ticket checkout (with real settled payment) + PDF 1.7 Badge + .ics round-trip + Ledger TrialBalance
	_, _ = pack.Engine.SaveEvent(ctx, rawbooking.Event{
		ID: "ev_cli", Slug: "cli-event", Title: "CLI Summit", Status: "published", Format: rawbooking.FormatInPerson,
		TotalCapacity: 10,
		Series:        rawbooking.RecurrenceSeries{StartDate: "2026-12-10", StartClock: "09:00", Duration: 2 * time.Hour, TimeZone: "UTC"},
		TicketTiers:   []rawbooking.TicketTier{{ID: "tr_1", Slug: "ga", Name: "GA", Kind: "general", Currency: "USD", PriceMinor: 5000, MaxQuantity: 10, Active: true}},
	})
	cliPay, err := pack.CreateBookingPayment(ctx, 5000, "USD", true, "idem_cli_tkt_1", "CLI Summit GA Ticket")
	if err != nil {
		fmt.Fprintf(stderr, "booking-inspect FAILED CreateBookingPayment: %v\n", err)
		return 1
	}
	tktRes, err := pack.CheckoutEventTickets(ctx, bookingpack.TicketCheckoutRequest{
		PaymentID: cliPay.ID,
		Order: rawbooking.ConfirmTicketOrderInput{
			EventID: "ev_cli", TierQuantities: map[string]int{"tr_1": 1},
			BuyerName: "CLI Buyer", BuyerEmail: "buyer@rawgo.local", BuyerTimeZone: "UTC",
		},
	})
	if err != nil || len(tktRes.Tickets) != 1 || tktRes.Order.Status != "confirmed" || tktRes.Order.PaidMinor != 5000 {
		fmt.Fprintf(stderr, "booking-inspect FAILED CheckoutEventTickets: ord=%+v err=%v\n", tktRes.Order, err)
		return 1
	}
	badge, err := pack.RenderEventTicketBadgePDF(ctx, tktRes.Tickets[0].ID)
	if err != nil {
		fmt.Fprintf(stderr, "booking-inspect FAILED RenderEventTicketBadgePDF: %v\n", err)
		return 1
	}
	insp, err := pdf.InspectPDF(badge.Bytes)
	if err != nil {
		fmt.Fprintf(stderr, "booking-inspect FAILED pdf.InspectPDF: %v\n", err)
		return 1
	}

	feedTok, _ := pack.Engine.IssueSubscriptionFeedToken(ctx, "public", "all", "", time.Hour)
	icsBytes, _, err := pack.Engine.RenderSubscriptionICS(ctx, feedTok)
	if err != nil || !bytes.Contains(icsBytes, []byte("BEGIN:VCALENDAR")) {
		fmt.Fprintf(stderr, "booking-inspect FAILED RenderSubscriptionICS: %v\n", err)
		return 1
	}
	parsedCal, err := rawbooking.ParseICS(icsBytes)
	if err != nil || len(parsedCal.Events) == 0 {
		fmt.Fprintf(stderr, "booking-inspect FAILED ParseICS: %v\n", err)
		return 1
	}
	tb, err := pack.Ledger.TrialBalance("USD")
	if err != nil || !tb.Balanced {
		fmt.Fprintf(stderr, "booking-inspect FAILED TrialBalance: %v\n", err)
		return 1
	}

	rep := bookingInspectReport{
		Status:                "ok",
		BookingVersion:        rawbooking.Version,
		DSTVerified:           true,
		RRULEOccurrences:      len(occ),
		ConcurrentRacers:      racers,
		ConcurrentSlotWinners: winners.Load(),
		ExpiredHoldsSwept:     swept,
		ICSRoundTripEvents:    len(parsedCal.Events),
		PDFBadgePages:         insp.PageCount,
		LedgerBalanced:        tb.Balanced,
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(rep)
	} else {
		fmt.Fprintf(stdout, "booking-inspect OK: version=%s racers=%d winners=%d swept=%d ics_events=%d pdf_pages=%d ledger_balanced=%v\n",
			rep.BookingVersion, rep.ConcurrentRacers, rep.ConcurrentSlotWinners, rep.ExpiredHoldsSwept, rep.ICSRoundTripEvents, rep.PDFBadgePages, rep.LedgerBalanced)
	}
	return 0
}

func firstNonEmptyCLI(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
