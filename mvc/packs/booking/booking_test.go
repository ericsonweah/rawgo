package booking_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	bookingpack "github.com/ericsonweah/rawgo/mvc/packs/booking"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	rawbooking "github.com/ericsonweah/rawgo/primitives/booking"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func TestMVCBookingFullEcosystemComposition(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo Clinic & Summit")
	cfg.Set("APP_SECRET", "mvc-booking-ecosystem-test-secret-2026")
	cfg.Set("DATA_DIR", tmpDir)

	admPack := adminpack.New(adminpack.Options{
		BrandTitle:           "RawGo Clinic & Summit",
		AllowUnauthenticated: true,
	})
	bkPack := bookingpack.New(bookingpack.Options{
		ApplicationOrigin: "http://localhost:8080",
	})

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{admPack, bkPack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Bridge V12 Admin Panel <-> MVC Booking Ecosystem Pack
	bkPack.AttachAdminPanel(admPack.Panel)
	op := &rawadmin.Principal{ID: "admin_op", Name: "Admin", IsSuperAdmin: true}

	// 1. Configure Provider & Virtual Paid Service (50% Deposit = 7500 minor units)
	pv, err := admPack.Panel.SaveBookingProvider(ctx, op, rawadmin.BookingProvider{
		Name: "Dr. Nora Singh", Email: "nora@clinic.example", TimeZone: "UTC",
		WeeklyShifts: map[string][]rawadmin.BookingShiftWindow{
			"sunday": {{StartClock: "00:00", EndClock: "23:59"}}, "monday": {{StartClock: "00:00", EndClock: "23:59"}},
			"tuesday": {{StartClock: "00:00", EndClock: "23:59"}}, "wednesday": {{StartClock: "00:00", EndClock: "23:59"}},
			"thursday": {{StartClock: "00:00", EndClock: "23:59"}}, "friday": {{StartClock: "00:00", EndClock: "23:59"}},
			"saturday": {{StartClock: "00:00", EndClock: "23:59"}},
		},
		Active: true,
	})
	if err != nil {
		t.Fatalf("SaveBookingProvider: %v", err)
	}
	svc, err := admPack.Panel.SaveBookingService(ctx, op, rawadmin.BookingService{
		Slug: "telehealth", Title: "Telehealth Specialist Session", DurationMins: 30,
		PriceMinor: 15000, DepositMode: "percent", DepositValue: 50, Currency: "USD",
		ProviderIDs: []string{pv.ID}, VirtualMeeting: true, Active: true,
	})
	if err != nil {
		t.Fatalf("SaveBookingService: %v", err)
	}

	// Schedule 48 hours out so time-tiered cancellation (>24h -> 100%) and WebRTC time-gate can both be verified
	slotStart := time.Now().UTC().Add(48 * time.Hour).Truncate(30 * time.Minute)

	// 2. Payment Fulfillment Gate: uncaptured/missing payment MUST fail!
	if _, err := admPack.Panel.ConfirmBookingAppointment(ctx, rawadmin.ConfirmAppointmentInput{
		ServiceID: svc.ID, StartUTC: slotStart, CustomerName: "Liam", CustomerEmail: "liam@example.com", CustomerTimeZone: "UTC",
	}); err == nil {
		t.Fatalf("expected ConfirmBookingAppointment without settled deposit payment to fail")
	}
	// Auth-only (uncaptured) payment MUST also be rejected by IsReadyForFulfillment!
	authOnlyPay, err := bkPack.CreateBookingPayment(ctx, 7500, "USD", false, "idem_auth_1", "Auth only")
	if err != nil {
		t.Fatalf("CreateBookingPayment authOnly: %v", err)
	}
	if _, err := admPack.Panel.ConfirmBookingAppointment(ctx, rawadmin.ConfirmAppointmentInput{
		ServiceID: svc.ID, StartUTC: slotStart, CustomerName: "Liam", CustomerEmail: "liam@example.com",
		CustomerTimeZone: "UTC", PaymentRef: authOnlyPay.ID,
	}); err == nil {
		t.Fatalf("expected uncaptured authorization-only payment to be blocked by IsReadyForFulfillment")
	}

	// Captured deposit payment succeeds, posts double-entry ledger, provisions WebRTC room, and sends .ics!
	capturedPay, err := bkPack.CreateBookingPayment(ctx, 7500, "USD", true, "idem_cap_1", "50% Telehealth Deposit")
	if err != nil {
		t.Fatalf("CreateBookingPayment captured: %v", err)
	}
	appt, err := admPack.Panel.ConfirmBookingAppointment(ctx, rawadmin.ConfirmAppointmentInput{
		ServiceID: svc.ID, StartUTC: slotStart, CustomerName: "Liam", CustomerEmail: "liam@example.com",
		CustomerTimeZone: "UTC", PaymentRef: capturedPay.ID,
	})
	if err != nil {
		t.Fatalf("ConfirmBookingAppointment with captured deposit failed: %v", err)
	}
	if appt.PaidMinor != 7500 || !strings.HasPrefix(appt.VirtualJoinURL, "/_packs/booking/webrtc/") {
		t.Fatalf("unexpected confirmed appointment: %+v", appt)
	}

	// Verify WebRTC time-gate: premature join (now vs +48h) is rejected; join during active window succeeds with STUN check!
	earlyRec := httptest.NewRecorder()
	app.ServeHTTP(earlyRec, httptest.NewRequest(http.MethodGet, appt.VirtualJoinURL, nil))
	if earlyRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for early WebRTC room join 48h ahead, got %d", earlyRec.Code)
	}
	qIdx := strings.Index(appt.VirtualJoinURL, "token=")
	rmID, role, vErr := bkPack.VerifySignedVirtualRoomToken(appt.VirtualJoinURL[qIdx+6:], slotStart.Add(5*time.Minute))
	if vErr != nil || rmID == "" || role != "guest" {
		t.Fatalf("VerifySignedVirtualRoomToken inside window failed: rm=%q role=%q err=%v", rmID, role, vErr)
	}

	// Verify time-tiered cancellation (>24h -> 100% refund = 7500 minor units on payment.Engine + ledger + METHOD:CANCEL .ics)
	cancelledAppt, refunded, err := admPack.Panel.CancelBookingAppointment(ctx, appt.ID, time.Now().UTC())
	if err != nil || refunded != 7500 || cancelledAppt.Status != "cancelled" {
		t.Fatalf("expected 100%% refund (7500), got refunded=%d appt=%+v err=%v", refunded, cancelledAppt, err)
	}
	updatedPay, err := bkPack.Payments.GetPayment(ctx, bookingpack.DefaultMerchantID, "default", capturedPay.ID)
	if err != nil || updatedPay.RefundedAmount.Amount != 7500 {
		t.Fatalf("expected payment RefundedAmount=7500, got %+v err=%v", updatedPay, err)
	}
	notices := bkPack.DispatchedNotices()
	if len(notices) < 2 || !notices[0].HasICS || !notices[1].HasICS {
		t.Fatalf("expected .ics REQUEST and CANCEL lifecycle notices, got %+v", notices)
	}

	// 3. Paid Event Ticket Order + Downloadable ISO 32000-1 PDF 1.7 Ticket with Embedded PNG QR Code!
	ev, err := admPack.Panel.SaveBookingEventSeries(ctx, op, rawadmin.BookingEventSeries{
		Slug: "go-summit-2027", Title: "RawGo Global Summit", Summary: "Zero-Dependency Systems",
		Format:     "in_person",
		Recurrence: rawadmin.BookingRecurrenceSpec{StartDate: "2027-09-15", StartClock: "09:00", Duration: 8 * time.Hour, TimeZone: "UTC", RRULE: "FREQ=YEARLY;COUNT=3"},
		TicketTiers: []rawadmin.BookingTicketTier{
			{ID: "vip", Name: "VIP Pass", PriceMinor: 9900, Currency: "USD", Capacity: 25},
		},
		Status: "published",
	})
	if err != nil {
		t.Fatalf("SaveBookingEventSeries: %v", err)
	}
	tktPay, err := bkPack.CreateBookingPayment(ctx, 9900, "USD", true, "idem_tkt_1", "VIP Pass")
	if err != nil {
		t.Fatalf("CreateBookingPayment ticket: %v", err)
	}
	_, tkts, err := admPack.Panel.ConfirmBookingTicketOrder(ctx, rawadmin.ConfirmTicketOrderInput{
		EventID: ev.ID, TierQuantities: map[string]int{"vip": 1},
		BuyerName: "Maya", BuyerEmail: "maya@example.com", BuyerTimeZone: "UTC", PaymentRef: tktPay.ID,
	})
	if err != nil || len(tkts) != 1 {
		t.Fatalf("ConfirmBookingTicketOrder: %v", err)
	}
	pubSite := admPack.PublicSiteHandler(rawadmin.PublicSiteOptions{SiteURL: "http://localhost:8080"})
	pdfRec := httptest.NewRecorder()
	pubSite.ServeHTTP(pdfRec, httptest.NewRequest(http.MethodGet, "/booking/tickets/"+tkts[0].ID+"/ticket.pdf", nil))
	if pdfRec.Code != http.StatusOK || !bytes.HasPrefix(pdfRec.Body.Bytes(), []byte("%PDF-1.7")) {
		t.Fatalf("expected %s PDF 1.7 ticket download, got status=%d prefix=%q", "%PDF-1.7", pdfRec.Code, pdfRec.Body.String()[:min(16, pdfRec.Body.Len())])
	}

	// 4. Combinatorial Schedule Optimization (Hungarian, MinCostMaxFlow, Gale-Shapley)
	for _, alg := range []string{"hungarian", "mincostflow", "galeshapley"} {
		rawOut, err := app.ExecuteOperation(ctx, "booking.optimize_assignments", map[string]any{
			"algorithm": alg,
			"workers":   []string{"Session-Keynote", "Session-Kernel", "Session-WebRTC"},
			"targets":   []string{"Hall-A", "Hall-B", "Hall-C"},
		})
		if err != nil {
			t.Fatalf("booking.optimize_assignments (%s) failed: %v", alg, err)
		}
		res := rawOut.(bookingpack.OptimizeScheduleResult)
		if !res.Verified || len(res.Assignments) != 3 {
			t.Fatalf("unexpected %s optimization result: %+v", alg, res)
		}
	}

	// 5. GraphQL (bookingServices + bookingEvents), BM25F Search & MCP Check-In Tool
	adminpack.IndexBookingEntitiesIntoBM25(admPack.Search, admPack.Panel, "")
	gqlBody := `{"query":"{ bookingServices { slug title priceMinor } bookingEvents { slug title rruleSummary } }"}`
	gqlRec := httptest.NewRecorder()
	admPack.GraphQLBridge.ServeHTTP(gqlRec, httptest.NewRequest(http.MethodPost, "/_packs/admin/graphql", strings.NewReader(gqlBody)))
	if gqlRec.Code != http.StatusOK || !strings.Contains(gqlRec.Body.String(), "go-summit-2027") {
		t.Fatalf("GraphQL booking query failed: code=%d body=%s", gqlRec.Code, gqlRec.Body.String())
	}

	mcpInitBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "booking-test", "version": "1.0.0"},
		},
	})
	mcpInitRec := httptest.NewRecorder()
	mcpInitReq := httptest.NewRequest(http.MethodPost, "/_packs/booking/mcp", bytes.NewReader(mcpInitBody))
	mcpInitReq.Header.Set("Content-Type", "application/json")
	app.ServeHTTP(mcpInitRec, mcpInitReq)
	mcpSessionID := mcpInitRec.Header().Get("Mcp-Session-Id")
	if mcpInitRec.Code != http.StatusOK || mcpSessionID == "" {
		t.Fatalf("MCP initialize failed: code=%d session=%q body=%s", mcpInitRec.Code, mcpSessionID, mcpInitRec.Body.String())
	}

	mcpReqBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "booking.tickets.checkin", "arguments": map[string]any{"token": tkts[0].QRToken}},
	})
	mcpRec := httptest.NewRecorder()
	mcpReq := httptest.NewRequest(http.MethodPost, "/_packs/booking/mcp", bytes.NewReader(mcpReqBody))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpReq.Header.Set("Mcp-Session-Id", mcpSessionID)
	app.ServeHTTP(mcpRec, mcpReq)
	if mcpRec.Code != http.StatusOK || !strings.Contains(mcpRec.Body.String(), `\"checked_in\":true`) {
		t.Fatalf("MCP booking.tickets.checkin failed: code=%d body=%s", mcpRec.Code, mcpRec.Body.String())
	}

	// Duplicate MCP check-in MUST be rejected by anti-passback (`"isError":true`)!
	mcpDupRec := httptest.NewRecorder()
	mcpDupReq := httptest.NewRequest(http.MethodPost, "/_packs/booking/mcp", bytes.NewReader(mcpReqBody))
	mcpDupReq.Header.Set("Content-Type", "application/json")
	mcpDupReq.Header.Set("Mcp-Session-Id", mcpSessionID)
	app.ServeHTTP(mcpDupRec, mcpDupReq)
	if mcpDupRec.Code != http.StatusOK || !strings.Contains(mcpDupRec.Body.String(), `"isError":true`) {
		t.Fatalf("expected duplicate MCP check-in anti-passback error, got code=%d body=%s", mcpDupRec.Code, mcpDupRec.Body.String())
	}

	// 6. Negative Security: Tampered & Malformed WebRTC Tokens, Underpaid Deposit, Currency Mismatch
	tamperedURL := appt.VirtualJoinURL + "tampered"
	tampRec := httptest.NewRecorder()
	app.ServeHTTP(tampRec, httptest.NewRequest(http.MethodGet, tamperedURL, nil))
	if tampRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for tampered WebRTC HMAC token, got %d", tampRec.Code)
	}
	if _, _, mErr := bkPack.VerifySignedVirtualRoomToken("malformed_no_dot", slotStart); mErr == nil {
		t.Fatalf("expected error on malformed virtual room token")
	}
	underPaid, _ := bkPack.CreateBookingPayment(ctx, 500, "USD", true, "idem_under_1", "Underpaid")
	if okReady, reason, _ := bkPack.VerifyPaymentReady(ctx, underPaid.ID, 7500, "USD"); okReady || reason != "captured_amount_below_required_deposit" {
		t.Fatalf("expected captured_amount_below_required_deposit, got ok=%v reason=%q", okReady, reason)
	}
	if okReady, reason, _ := bkPack.VerifyPaymentReady(ctx, capturedPay.ID, 7500, "USD"); okReady || reason != "payment_status_refunded_not_captured" {
		t.Fatalf("expected refunded payment to be rejected, got ok=%v reason=%q", okReady, reason)
	}
	if okReady, reason, _ := bkPack.VerifyPaymentReady(ctx, tktPay.ID, 9900, "EUR"); okReady || reason != "currency_mismatch" {
		t.Fatalf("expected currency_mismatch, got ok=%v reason=%q", okReady, reason)
	}
}

func TestStandaloneEngineGraphQLSearchAndSQLitePersistenceRoundTrip(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	// Phase 1: Seed standalone Engine on SQLite, execute GraphQL mutations/queries + BM25F faceted search, and persist V12 Admin SQLite state
	cfg1 := config.New()
	cfg1.Set("APP_NAME", "PersistenceCheck")
	cfg1.Set("APP_SECRET", "persistence-booking-sqlite-secret-2026")
	cfg1.Set("DATA_DIR", tmpDir)

	adm1 := adminpack.New(adminpack.Options{BrandTitle: "PersistAdmin", AllowUnauthenticated: true})
	bk1 := bookingpack.New(bookingpack.Options{ApplicationOrigin: "http://localhost:8080"})
	app1, err := core.New(core.Options{Config: cfg1, DataDir: tmpDir, Extensions: []core.Extension{adm1, bk1}})
	if err != nil {
		t.Fatalf("core.New(1): %v", err)
	}
	if err := app1.Start(ctx); err != nil {
		t.Fatalf("app1.Start: %v", err)
	}

	op := &rawadmin.Principal{ID: "admin_persist", IsSuperAdmin: true}
	if _, err := adm1.Panel.SaveBookingEventSeries(ctx, op, rawadmin.BookingEventSeries{
		ID: "ev_persisted_v12", Slug: "persisted-summit", Title: "Persisted SQLite Summit",
		Format: "virtual", Status: "published",
		Recurrence: rawadmin.BookingRecurrenceSpec{StartDate: "2027-10-10", StartClock: "10:00", Duration: time.Hour, TimeZone: "UTC"},
	}); err != nil {
		t.Fatalf("SaveBookingEventSeries: %v", err)
	}

	_, _ = bk1.Engine.SaveProvider(ctx, rawbooking.Provider{
		ID: "prv_gql", Handle: "gql-host", Name: "GraphQL Host", Email: "gql@rawgo.local",
		TimeZone: "UTC", ServiceIDs: []string{"svc_gql"},
		WeeklyShifts: map[string][]rawbooking.ShiftInterval{
			"monday": {{StartClock: "09:00", EndClock: "17:00"}}, "tuesday": {{StartClock: "09:00", EndClock: "17:00"}},
			"wednesday": {{StartClock: "09:00", EndClock: "17:00"}}, "thursday": {{StartClock: "09:00", EndClock: "17:00"}},
			"friday": {{StartClock: "09:00", EndClock: "17:00"}}, "saturday": {{StartClock: "09:00", EndClock: "17:00"}},
			"sunday": {{StartClock: "09:00", EndClock: "17:00"}},
		},
		Active: true,
	})
	_, _ = bk1.Engine.SaveService(ctx, rawbooking.Service{
		ID: "svc_gql", Slug: "architecture-review", Name: "Architecture Review",
		Description: "Zero-dependency systems design session", Format: rawbooking.FormatVirtual,
		DurationMins: 30, Currency: "USD", PriceMinor: 0, MaxAttendees: 1, Active: true,
	})
	_, _ = bk1.Engine.SaveEvent(ctx, rawbooking.Event{
		ID: "ev_gql", Slug: "systems-symposium", Title: "Systems Symposium",
		Summary: "Distributed consensus and scheduling", Status: "published", Format: rawbooking.FormatHybrid,
		Categories: []string{"engineering"}, TotalCapacity: 50, RSVPEnabled: true, RSVPCapacity: 50,
		Series: rawbooking.RecurrenceSeries{StartDate: "2027-11-05", StartClock: "14:00", Duration: 2 * time.Hour, TimeZone: "UTC"},
	})

	schema, err := bk1.BuildBookingGraphQLSchema()
	if err != nil {
		t.Fatalf("BuildBookingGraphQLSchema: %v", err)
	}
	slotUTC := time.Now().UTC().Add(72 * time.Hour).Truncate(24 * time.Hour).Add(10 * time.Hour)
	mutQuery := `mutation {
		confirmBooking(serviceId: "svc_gql", startUtc: "` + slotUTC.Format(time.RFC3339) + `", customerName: "Grace Hopper", customerEmail: "grace@example.com") {
			id reference status
		}
		submitRSVP(eventId: "ev_gql", attendeeName: "Grace Hopper", attendeeEmail: "grace@example.com", response: "going", guests: 1) {
			id response partySize
		}
	}`
	gqlRes := schema.Execute(ctx, graphql.Request{Query: mutQuery})
	if gqlRes.HasErrors() {
		t.Fatalf("GraphQL booking/RSVP mutations failed: %+v", gqlRes.Errors)
	}
	readRes := schema.Execute(ctx, graphql.Request{
		Query: `{ events(status: "published") { id slug } myBookings(email: "grace@example.com") { id status } }`,
	})
	rawRead, _ := json.Marshal(readRes.Data)
	if readRes.HasErrors() || !strings.Contains(string(rawRead), "systems-symposium") || !strings.Contains(string(rawRead), "confirmed") {
		t.Fatalf("GraphQL query failed: errs=%+v data=%s", readRes.Errors, string(rawRead))
	}

	indexedCount, err := bk1.SyncSearchIndex(ctx)
	if err != nil || indexedCount != 2 {
		t.Fatalf("SyncSearchIndex expected 2 docs, got %d (err=%v)", indexedCount, err)
	}
	catHits, err := bk1.SearchCatalog(ctx, "distributed consensus", "event", "hybrid", 10)
	if err != nil || catHits.Total != 1 {
		t.Fatalf("SearchCatalog expected 1 hit, got total=%d err=%v", catHits.Total, err)
	}

	if err := app1.Shutdown(ctx); err != nil {
		t.Fatalf("app1.Shutdown: %v", err)
	}

	// Phase 2: Re-open over the exact same tmpDir SQLite files and verify both standalone booking & V12 Admin booking survived restart!
	cfg2 := config.New()
	cfg2.Set("APP_NAME", "PersistenceCheck")
	cfg2.Set("APP_SECRET", "persistence-booking-sqlite-secret-2026")
	cfg2.Set("DATA_DIR", tmpDir)

	adm2 := adminpack.New(adminpack.Options{BrandTitle: "PersistAdmin", AllowUnauthenticated: true})
	bk2 := bookingpack.New(bookingpack.Options{ApplicationOrigin: "http://localhost:8080"})
	app2, err := core.New(core.Options{Config: cfg2, DataDir: tmpDir, Extensions: []core.Extension{adm2, bk2}})
	if err != nil {
		t.Fatalf("core.New(2): %v", err)
	}
	if err := app2.Start(ctx); err != nil {
		t.Fatalf("app2.Start: %v", err)
	}
	defer func() { _ = app2.Shutdown(ctx) }()

	snap2, err := bk2.Engine.Snapshot(ctx)
	if err != nil || len(snap2.Appointments) != 1 || len(snap2.RSVPs) != 1 {
		t.Fatalf("expected persisted standalone appointment & RSVP across SQLite restart, got appts=%d rsvps=%d err=%v", len(snap2.Appointments), len(snap2.RSVPs), err)
	}
	v12Events := adm2.Panel.ListBookingEvents("")
	if len(v12Events) != 1 || v12Events[0].Slug != "persisted-summit" {
		t.Fatalf("expected persisted V12 BookingEventSeries across SQLite restart, got %+v", v12Events)
	}
}

func TestMVCBookingSecuritySettlementAndMultiProcessSQLiteContention(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	// 1. Controlled clock for active-window HTTP WebRTC room verification + path mismatch block + Fetch Metadata CSRF guard + Settlement accounting
	var clockUnix atomic.Int64
	baseTime := time.Date(2027, 3, 15, 9, 0, 0, 0, time.UTC)
	clockUnix.Store(baseTime.Unix())
	nowFn := func() time.Time { return time.Unix(clockUnix.Load(), 0).UTC() }

	cfg := config.New()
	cfg.Set("APP_NAME", "BookingSecAudit")
	cfg.Set("APP_SECRET", "mvc-booking-security-settlement-secret-2027")
	cfg.Set("DATA_DIR", tmpDir)

	admPack := adminpack.New(adminpack.Options{BrandTitle: "BookingSecAudit", AllowUnauthenticated: true})
	bkPack := bookingpack.New(bookingpack.Options{ApplicationOrigin: "http://localhost:8080", Now: nowFn})
	app, err := core.New(core.Options{Config: cfg, DataDir: tmpDir, Extensions: []core.Extension{admPack, bkPack}})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Provision virtual room for 11:00–11:30 UTC; advance clock to 11:05 UTC -> HTTP GET on matching room returns 200 OK, mismatched room path returns 403!
	roomStart := baseTime.Add(2 * time.Hour)
	guestURL, _, err := bkPack.ProvisionVirtualRoom(ctx, "appt_sec_1", "Telehealth", roomStart, roomStart.Add(30*time.Minute))
	if err != nil {
		t.Fatalf("ProvisionVirtualRoom: %v", err)
	}
	clockUnix.Store(roomStart.Add(5 * time.Minute).Unix())

	okRoomRec := httptest.NewRecorder()
	app.ServeHTTP(okRoomRec, httptest.NewRequest(http.MethodGet, guestURL, nil))
	if okRoomRec.Code != http.StatusOK || !strings.Contains(okRoomRec.Body.String(), `"stun_fingerprint_ok":true`) {
		t.Fatalf("expected 200 OK during active WebRTC window, got code=%d body=%s", okRoomRec.Code, okRoomRec.Body.String())
	}
	tokPart := guestURL[strings.Index(guestURL, "?token="):]
	mismatchRec := httptest.NewRecorder()
	app.ServeHTTP(mismatchRec, httptest.NewRequest(http.MethodGet, "/_packs/booking/webrtc/rm_victim_other"+tokPart, nil))
	if mismatchRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on WebRTC room path mismatch, got %d: %s", mismatchRec.Code, mismatchRec.Body.String())
	}

	// Browser cross-site POST (Sec-Fetch-Site: cross-site) to /_packs/booking/api and /_packs/booking/mcp MUST be blocked (403)!
	for _, target := range []string{"/_packs/booking/api/holds/expire", "/_packs/booking/mcp"} {
		csReq := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{}`))
		csReq.Header.Set("Content-Type", "application/json")
		csReq.Header.Set("Sec-Fetch-Site", "cross-site")
		csRec := httptest.NewRecorder()
		app.ServeHTTP(csRec, csReq)
		if csRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for cross-site POST to %s, got %d", target, csRec.Code)
		}
	}

	// 2. Unpaid CheckoutEventTickets posts 0 ledger cash; paid CheckoutAppointment + CancelAppointmentWithSettlement refunds payment & balances ledger; PaymentID replay fails!
	_, _ = bkPack.Engine.SaveProvider(ctx, rawbooking.Provider{
		ID: "prv_settle", Handle: "dr-settle", Name: "Dr. Settle", Email: "settle@rawgo.local", TimeZone: "UTC",
		ServiceIDs:   []string{"svc_settle"},
		WeeklyShifts: map[string][]rawbooking.ShiftInterval{"monday": {{StartClock: "08:00", EndClock: "18:00"}}},
		Active:       true,
	})
	_, _ = bkPack.Engine.SaveService(ctx, rawbooking.Service{
		ID: "svc_settle", Slug: "paid-consult", Name: "Paid Consult", Format: rawbooking.FormatInPerson,
		DurationMins: 30, Currency: "USD", PriceMinor: 8000, PaymentMode: "full_prepay", MaxAttendees: 1, Active: true,
		CancellationPolicy: rawbooking.CancellationPolicy{
			Tiers: []rawbooking.CancellationTier{{MinHoursBefore: 24, RefundBPS: 10000}},
		},
	})
	_, _ = bkPack.Engine.SaveEvent(ctx, rawbooking.Event{
		ID: "ev_settle", Slug: "paid-event", Title: "Paid Event", Status: "published", Format: rawbooking.FormatInPerson,
		TotalCapacity: 10,
		Series:        rawbooking.RecurrenceSeries{StartDate: "2027-04-01", StartClock: "10:00", Duration: 2 * time.Hour, TimeZone: "UTC"},
		TicketTiers:   []rawbooking.TicketTier{{ID: "t_paid", Slug: "ga", Name: "GA", Kind: "general", Currency: "USD", PriceMinor: 4000, MaxQuantity: 10, Active: true}},
	})

	unpaidRes, err := bkPack.CheckoutEventTickets(ctx, bookingpack.TicketCheckoutRequest{
		Order: rawbooking.ConfirmTicketOrderInput{
			EventID: "ev_settle", TierQuantities: map[string]int{"t_paid": 1},
			BuyerName: "Unpaid Buyer", BuyerEmail: "unpaid@example.com", BuyerTimeZone: "UTC",
		},
	})
	if err != nil || unpaidRes.Order.Status != "pending_payment" {
		t.Fatalf("expected pending_payment on unpaid ticket order, got %+v err=%v", unpaidRes.Order, err)
	}
	if cashBal := bkPack.Ledger.Balance("asset:cash:USD"); cashBal != 0 {
		t.Fatalf("unpaid pending_payment order must NOT post ledger cash, got asset:cash:USD=%d", cashBal)
	}

	paySettle, err := bkPack.CreateBookingPayment(ctx, 8000, "USD", true, "idem_settle_1", "Paid Consult")
	if err != nil {
		t.Fatalf("CreateBookingPayment: %v", err)
	}
	nextMon := time.Date(2027, 3, 22, 10, 0, 0, 0, time.UTC)
	chkAppt, err := bkPack.CheckoutAppointment(ctx, bookingpack.AppointmentCheckoutRequest{
		PaymentID: paySettle.ID,
		Booking: rawbooking.ConfirmAppointmentInput{
			ServiceID: "svc_settle", ProviderIDs: []string{"prv_settle"}, StartUTC: nextMon,
			CustomerName: "Paid Patient", CustomerEmail: "paid@example.com", CustomerTimeZone: "UTC",
		},
	})
	if err != nil || chkAppt.Appointment.Status != "confirmed" || chkAppt.Appointment.PaidMinor != 8000 {
		t.Fatalf("CheckoutAppointment failed: %+v err=%v", chkAppt, err)
	}
	// Replaying paySettle.ID on a second booking MUST fail!
	if _, replayErr := bkPack.CheckoutAppointment(ctx, bookingpack.AppointmentCheckoutRequest{
		PaymentID: paySettle.ID,
		Booking: rawbooking.ConfirmAppointmentInput{
			ServiceID: "svc_settle", ProviderIDs: []string{"prv_settle"}, StartUTC: nextMon.Add(time.Hour),
			CustomerName: "Replay Attacker", CustomerEmail: "replay@example.com", CustomerTimeZone: "UTC",
		},
	}); replayErr == nil {
		t.Fatalf("expected PaymentID replay on second CheckoutAppointment to be rejected")
	}

	_, refundMinor, refundID, err := bkPack.CancelAppointmentWithSettlement(ctx, "", chkAppt.Appointment.ID)
	if err != nil || refundMinor != 8000 || refundID == "" {
		t.Fatalf("expected CancelAppointmentWithSettlement to issue 8000 refund with non-empty refundID, got minor=%d id=%q err=%v", refundMinor, refundID, err)
	}
	tbAfter, err := bkPack.Ledger.TrialBalance("USD")
	if err != nil || !tbAfter.Balanced {
		t.Fatalf("expected balanced ledger after appointment payment + refund, got %+v err=%v", tbAfter, err)
	}

	// 3. Race test on PackBookingEcosystemBridge.RenderTicketOrInvoicePDF concurrent with ticket orders & check-ins
	standaloneBridge, err := adminpack.NewPackBookingEcosystemBridge(admPack.Panel, []byte("0123456789abcdef0123456789abcdef"), "http://localhost:8080")
	if err != nil {
		t.Fatalf("NewPackBookingEcosystemBridge: %v", err)
	}
	op := &rawadmin.Principal{ID: "op_race", IsSuperAdmin: true}
	raceEv, _ := admPack.Panel.SaveBookingEventSeries(ctx, op, rawadmin.BookingEventSeries{
		Slug: "pdf-race-ev", Title: "PDF Race Event", Format: "in_person", Status: "published",
		Recurrence:  rawadmin.BookingRecurrenceSpec{StartDate: "2027-07-01", StartClock: "09:00", Duration: 2 * time.Hour, TimeZone: "UTC"},
		TicketTiers: []rawadmin.BookingTicketTier{{ID: "ga", Name: "GA", PriceMinor: 0, Capacity: 50}},
	})
	_, seedTkts, err := admPack.Panel.ConfirmBookingTicketOrder(ctx, rawadmin.ConfirmTicketOrderInput{
		EventID: raceEv.ID, TierQuantities: map[string]int{"ga": 1}, BuyerName: "Seed", BuyerEmail: "seed@example.com", BuyerTimeZone: "UTC",
	})
	if err != nil || len(seedTkts) != 1 {
		t.Fatalf("seed ticket failed: %v", err)
	}
	var pdfWG sync.WaitGroup
	for g := 0; g < 12; g++ {
		pdfWG.Add(2)
		go func(idx int) {
			defer pdfWG.Done()
			_, _, _ = admPack.Panel.ConfirmBookingTicketOrder(ctx, rawadmin.ConfirmTicketOrderInput{
				EventID: raceEv.ID, TierQuantities: map[string]int{"ga": 1},
				BuyerName: fmt.Sprintf("Attendee %d", idx), BuyerEmail: fmt.Sprintf("a%d@example.com", idx), BuyerTimeZone: "UTC",
			})
		}(g)
		go func() {
			defer pdfWG.Done()
			pdfBytes, rErr := standaloneBridge.RenderTicketOrInvoicePDF(ctx, "ticket", seedTkts[0].ID)
			if rErr != nil || !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.7")) {
				t.Errorf("RenderTicketOrInvoicePDF race failed: err=%v", rErr)
			}
		}()
	}
	pdfWG.Wait()

	// 4. Multi-Engine concurrent SQLite CAS contention: 2 independent Engine + SQLStore instances racing across a pooled *sql.DB (MaxOpenConns=8)
	sharedSQLPath := filepath.Join(t.TempDir(), "multi_engine_contention.sqlite")
	sharedDB, err := sqlite.Open(sharedSQLPath)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	sharedDB.SetMaxOpenConns(8)
	defer sharedDB.Close()

	stA, err := rawbooking.NewSQLStore(ctx, sharedDB, rawbooking.SQLDialectQuestion, "shared_contention")
	if err != nil {
		t.Fatalf("NewSQLStore A: %v", err)
	}
	stB, err := rawbooking.NewSQLStore(ctx, sharedDB, rawbooking.SQLDialectQuestion, "shared_contention")
	if err != nil {
		t.Fatalf("NewSQLStore B: %v", err)
	}
	engA, _ := rawbooking.NewEngine(rawbooking.EngineConfig{Store: stA, SigningSecret: []byte("shared-sqlite-cas-secret-32byte!"), Now: nowFn})
	engB, _ := rawbooking.NewEngine(rawbooking.EngineConfig{Store: stB, SigningSecret: []byte("shared-sqlite-cas-secret-32byte!"), Now: nowFn})

	_, _ = engA.SaveProvider(ctx, rawbooking.Provider{
		ID: "prv_mp", Handle: "mp-host", Name: "MP Host", Email: "mp@rawgo.local", TimeZone: "UTC",
		ServiceIDs:   []string{"svc_mp"},
		WeeklyShifts: map[string][]rawbooking.ShiftInterval{"monday": {{StartClock: "09:00", EndClock: "17:00"}}},
		Active:       true,
	})
	_, _ = engA.SaveService(ctx, rawbooking.Service{
		ID: "svc_mp", Slug: "mp-svc", Name: "MP Service", Format: rawbooking.FormatInPerson,
		DurationMins: 30, Currency: "USD", MaxAttendees: 1, Active: true,
	})

	const contenders = 24
	var wins, unavailable, unexpected atomic.Int32
	var mpWG sync.WaitGroup
	gate := make(chan struct{})
	for i := 0; i < contenders; i++ {
		mpWG.Add(1)
		go func(idx int) {
			defer mpWG.Done()
			<-gate
			targetEng := engA
			if idx%2 == 1 {
				targetEng = engB
			}
			_, cErr := targetEng.ConfirmAppointment(ctx, rawbooking.ConfirmAppointmentInput{
				ServiceID: "svc_mp", ProviderIDs: []string{"prv_mp"}, StartUTC: nextMon,
				CustomerName: fmt.Sprintf("Contender %d", idx), CustomerEmail: fmt.Sprintf("c%d@example.com", idx), CustomerTimeZone: "UTC",
			})
			if cErr == nil {
				wins.Add(1)
			} else if errors.Is(cErr, rawbooking.ErrSlotUnavailable) {
				unavailable.Add(1)
			} else {
				unexpected.Add(1)
				t.Errorf("contender %d unexpected multi-connection SQLite error: %v", idx, cErr)
			}
		}(i)
	}
	close(gate)
	mpWG.Wait()
	if wins.Load() != 1 || unavailable.Load() != contenders-1 || unexpected.Load() != 0 {
		t.Fatalf("multi-engine SQLite contention expected 1 winner & %d ErrSlotUnavailable (0 unexpected), got wins=%d unavail=%d unexpected=%d",
			contenders-1, wins.Load(), unavailable.Load(), unexpected.Load())
	}
}

func TestMVCBookingRound2FencedLifecycleJobsOpenAPIAndGraphQL(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	// Controlled clock starting at Monday 2027-06-14 14:00:00 UTC
	var clockUnix atomic.Int64
	t0 := time.Date(2027, 6, 14, 14, 0, 0, 0, time.UTC)
	clockUnix.Store(t0.Unix())
	nowFn := func() time.Time { return time.Unix(clockUnix.Load(), 0).UTC() }

	cfg := config.New()
	cfg.Set("APP_NAME", "BookingRound2Lifecycle")
	cfg.Set("APP_SECRET", "mvc-booking-round2-lifecycle-secret-2027")
	cfg.Set("DATA_DIR", tmpDir)

	admPack := adminpack.New(adminpack.Options{BrandTitle: "BookingRound2Admin", AllowUnauthenticated: true})
	bkPack := bookingpack.New(bookingpack.Options{ApplicationOrigin: "http://localhost:8080", Now: nowFn})
	app, err := core.New(core.Options{Config: cfg, DataDir: tmpDir, Extensions: []core.Extension{admPack, bkPack}})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()
	bkPack.AttachAdminPanel(admPack.Panel)

	// =========================================================================
	// GAP C.0: Verify Fenced Scheduler Tasks (OnOneServer=true, SkipIfRunning=true)
	// =========================================================================
	for _, schedName := range []string{
		"booking.sweep_expired_holds",
		"booking.dispatch_reminders",
		"booking.sweep_waitlist_offers",
		"booking.dispatch_followups",
	} {
		info, ok := app.Scheduler.Inspect(schedName)
		if !ok {
			t.Fatalf("expected scheduled task %q to be registered on app.Scheduler", schedName)
		}
		if !info.Definition.OnOneServer || info.Definition.OverlapPolicy != scheduler.OverlapSkip {
			t.Fatalf("expected %q to have OnOneServer=true and OverlapSkip, got OnOneServer=%v OverlapPolicy=%q",
				schedName, info.Definition.OnOneServer, info.Definition.OverlapPolicy)
		}
	}

	// =========================================================================
	// GAP C.1 & C.3: 24h & 1h Reminders (.ics + Channel Preferences + Web Push)
	//                & Post-Appointment Follow-Ups (100% Idempotent)
	// =========================================================================
	// Configure channel preferences for bob@example.com:
	// - Opt out of "web_push" channel (email + in_app remain active)
	// - Opt out of "booking.appointment.followup" category completely
	bkPack.PreferenceStore.Set(notify.RecipientPreferences{
		RecipientID:   "bob@example.com",
		ChannelOptOut: map[string]bool{"web_push": true},
		CategoryOptOut: map[string]bool{
			"booking.appointment.followup": true,
		},
	})

	allDaysStandalone := map[string][]rawbooking.ShiftInterval{
		"monday":    {{StartClock: "00:00", EndClock: "23:59"}},
		"tuesday":   {{StartClock: "00:00", EndClock: "23:59"}},
		"wednesday": {{StartClock: "00:00", EndClock: "23:59"}},
		"thursday":  {{StartClock: "00:00", EndClock: "23:59"}},
		"friday":    {{StartClock: "00:00", EndClock: "23:59"}},
		"saturday":  {{StartClock: "00:00", EndClock: "23:59"}},
		"sunday":    {{StartClock: "00:00", EndClock: "23:59"}},
	}
	_, _ = bkPack.Engine.SaveProvider(ctx, rawbooking.Provider{
		ID: "prv_rem", Handle: "rem-host", Name: "Dr. Reminder", Email: "rem@rawgo.local",
		TimeZone: "UTC", ServiceIDs: []string{"svc_rem"}, WeeklyShifts: allDaysStandalone, Active: true,
	})
	_, _ = bkPack.Engine.SaveService(ctx, rawbooking.Service{
		ID: "svc_rem", Slug: "cardio-check", Name: "Cardiology Checkup",
		Format: rawbooking.FormatInPerson, DurationMins: 30, Currency: "USD", PriceMinor: 0, MaxAttendees: 2, Active: true,
	})

	// Schedule appointments at T0 + 20h (2027-06-15 10:00 UTC) and T0 + 21h (2027-06-15 11:00 UTC)
	apptTimeAlice := t0.Add(20 * time.Hour)
	apptTimeBob := t0.Add(21 * time.Hour)
	apptAlice, err := bkPack.Engine.ConfirmAppointment(ctx, rawbooking.ConfirmAppointmentInput{
		ServiceID: "svc_rem", ProviderIDs: []string{"prv_rem"}, StartUTC: apptTimeAlice,
		CustomerName: "Alice Patient", CustomerEmail: "alice@example.com", CustomerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("ConfirmAppointment Alice: %v", err)
	}
	_, err = bkPack.Engine.ConfirmAppointment(ctx, rawbooking.ConfirmAppointmentInput{
		ServiceID: "svc_rem", ProviderIDs: []string{"prv_rem"}, StartUTC: apptTimeBob,
		CustomerName: "Bob OptOut", CustomerEmail: "bob@example.com", CustomerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("ConfirmAppointment Bob: %v", err)
	}

	// Schedule an upcoming Event at 2027-06-15 10:00 UTC (T0 + 20h) and confirm a ticket order
	_, err = bkPack.Engine.SaveEvent(ctx, rawbooking.Event{
		ID: "ev_rem_1", Slug: "june-keynote", Title: "June Keynote", Status: "published", Format: rawbooking.FormatVirtual,
		TotalCapacity: 50,
		Series:        rawbooking.RecurrenceSeries{StartDate: "2027-06-15", StartClock: "10:00", Duration: time.Hour, TimeZone: "UTC"},
		TicketTiers:   []rawbooking.TicketTier{{ID: "ga", Slug: "ga", Name: "GA", Kind: "general", Currency: "USD", PriceMinor: 0, MaxQuantity: 50, Active: true}},
	})
	if err != nil {
		t.Fatalf("SaveEvent ev_rem_1: %v", err)
	}
	if _, _, err := bkPack.Engine.ConfirmTicketOrder(ctx, rawbooking.ConfirmTicketOrderInput{
		EventID: "ev_rem_1", TierQuantities: map[string]int{"ga": 1},
		BuyerName: "Clara Attendee", BuyerEmail: "clara@example.com", BuyerTimeZone: "UTC",
	}); err != nil {
		t.Fatalf("ConfirmTicketOrder Clara: %v", err)
	}

	// Trigger 24h reminder sweep via MVC operation (and verify Scheduler Trigger)
	rawRem24, err := app.ExecuteOperation(ctx, "booking.send_reminders", nil)
	if err != nil {
		t.Fatalf("booking.send_reminders (24h): %v", err)
	}
	rem24 := rawRem24.(bookingpack.ReminderSweepResult)
	if rem24.Appointments24h != 2 || rem24.Events24h != 1 || rem24.TotalSent != 3 {
		t.Fatalf("expected 2 appointment 24h reminders + 1 event 24h reminder (total 3), got %+v", rem24)
	}

	// Re-running 24h reminder sweep at same timestamp MUST be 100% idempotent (0 duplicates)!
	rawRem24Dup, err := app.ExecuteOperation(ctx, "booking.send_reminders", nil)
	if err != nil {
		t.Fatalf("booking.send_reminders (24h dup): %v", err)
	}
	if dupRes := rawRem24Dup.(bookingpack.ReminderSweepResult); dupRes.TotalSent != 0 {
		t.Fatalf("expected 0 duplicate 24h reminders on re-run, got %+v", dupRes)
	}

	// Verify .ics attachment & channel preferences (Alice gets web_push=true; Bob gets web_push=false!)
	var sawAlice24, sawBob24 bool
	for _, n := range bkPack.DispatchedNotices() {
		if n.Event == "appointment.reminder.24h" && n.RecipientEmail == "alice@example.com" {
			sawAlice24 = true
			if !n.HasICS || !n.EmailDelivered || !n.WebPushDelivered || !n.InAppDelivered || len(n.MailMessage.Attachments) != 1 {
				t.Fatalf("expected Alice 24h reminder with .ics + all 3 channels, got %+v", n)
			}
		}
		if n.Event == "appointment.reminder.24h" && n.RecipientEmail == "bob@example.com" {
			sawBob24 = true
			if !n.HasICS || !n.EmailDelivered || !n.InAppDelivered || n.WebPushDelivered {
				t.Fatalf("expected Bob 24h reminder to honor ChannelOptOut[web_push]=true while delivering email+.ics+in_app, got %+v", n)
			}
		}
	}
	if !sawAlice24 || !sawBob24 {
		t.Fatalf("missing expected 24h reminder notices: alice=%v bob=%v", sawAlice24, sawBob24)
	}

	// Advance clock to 2027-06-15 09:20 UTC (40m before Alice's appt & June Keynote -> 1h window!)
	clockUnix.Store(apptTimeAlice.Add(-40 * time.Minute).Unix())
	rawRem1h, err := app.ExecuteOperation(ctx, "booking.send_reminders", nil)
	if err != nil {
		t.Fatalf("booking.send_reminders (1h): %v", err)
	}
	rem1h := rawRem1h.(bookingpack.ReminderSweepResult)
	if rem1h.Appointments1h != 1 || rem1h.Events1h != 1 {
		t.Fatalf("expected 1 appointment 1h reminder + 1 event 1h reminder, got %+v", rem1h)
	}
	rawRem1hDup, _ := app.ExecuteOperation(ctx, "booking.send_reminders", nil)
	if rawRem1hDup.(bookingpack.ReminderSweepResult).Appointments1h != 0 || rawRem1hDup.(bookingpack.ReminderSweepResult).Events1h != 0 {
		t.Fatalf("expected 0 duplicate 1h reminders on re-run")
	}

	// Advance clock past both appointments' completion (2027-06-15 12:30 UTC) -> run post-appointment follow-ups!
	clockUnix.Store(apptTimeBob.Add(90 * time.Minute).Unix())
	rawFollow1, err := app.ExecuteOperation(ctx, "booking.send_followups", nil)
	if err != nil {
		t.Fatalf("booking.send_followups: %v", err)
	}
	// Alice gets follow-up (1); Bob opted out of "booking.appointment.followup" so Bob gets 0!
	if sent := rawFollow1.(map[string]any)["followups_sent"].(int); sent != 1 {
		t.Fatalf("expected exactly 1 follow-up (Alice delivered, Bob suppressed by CategoryOptOut), got %d", sent)
	}
	rawFollowDup, _ := app.ExecuteOperation(ctx, "booking.send_followups", nil)
	if sentDup := rawFollowDup.(map[string]any)["followups_sent"].(int); sentDup != 0 {
		t.Fatalf("expected 0 duplicate follow-ups on re-run, got %d", sentDup)
	}

	// Verify PDF 1.7 Tax Invoice rendering on Pack.RenderTicketOrInvoicePDF
	invPDF, err := bkPack.RenderTicketOrInvoicePDF(ctx, "invoice", apptAlice.ID)
	if err != nil || !bytes.HasPrefix(invPDF, []byte("%PDF-1.7")) {
		t.Fatalf("expected %s Tax Invoice PDF from bkPack, got err=%v", "%PDF-1.7", err)
	}

	// =========================================================================
	// GAP C.2: Waitlist Offer Expiration & FIFO Advancement (Admin V12 + Standalone)
	// =========================================================================
	op := &rawadmin.Principal{ID: "admin_wl", IsSuperAdmin: true}
	wlEv, err := admPack.Panel.SaveBookingEventSeries(ctx, op, rawadmin.BookingEventSeries{
		Slug: "soldout-summit", Title: "SoldOut Summit", Format: "in_person",
		FireCodeCapacity: 1, AllowWaitlist: true, Status: "published",
		Recurrence:  rawadmin.BookingRecurrenceSpec{StartDate: "2027-08-01", StartClock: "09:00", Duration: 2 * time.Hour, TimeZone: "UTC"},
		TicketTiers: []rawadmin.BookingTicketTier{{ID: "vip", Name: "VIP", PriceMinor: 0, Currency: "USD", Capacity: 1}},
	})
	if err != nil {
		t.Fatalf("SaveBookingEventSeries wlEv: %v", err)
	}
	initOrd, _, err := admPack.Panel.ConfirmBookingTicketOrder(ctx, rawadmin.ConfirmTicketOrderInput{
		EventID: wlEv.ID, TierQuantities: map[string]int{"vip": 1}, BuyerName: "Initial", BuyerEmail: "init@example.com", BuyerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("initOrd: %v", err)
	}
	w1, _ := admPack.Panel.JoinBookingWaitlist("", wlEv.ID, "", "vip", "Waiter One", "w1@example.com", 1)
	w2, _ := admPack.Panel.JoinBookingWaitlist("", wlEv.ID, "", "vip", "Waiter Two", "w2@example.com", 1)

	cancelTime := nowFn()
	if _, promW1, err := admPack.Panel.CancelBookingTicketOrder(ctx, initOrd.ID, cancelTime); err != nil || promW1 == nil || promW1.ID != w1.ID {
		t.Fatalf("expected Waiter One promoted first on order cancellation, got prom=%+v err=%v", promW1, err)
	}
	// Advance clock 45 minutes past CancelBookingTicketOrder's 30-minute Priority Claim Hold TTL
	clockUnix.Store(cancelTime.Add(45 * time.Minute).Unix())
	rawWLRes, err := app.ExecuteOperation(ctx, "booking.expire_waitlist_offers", nil)
	if err != nil {
		t.Fatalf("booking.expire_waitlist_offers: %v", err)
	}
	wlRes := rawWLRes.(bookingpack.WaitlistSweepResult)
	if wlRes.PromotedAdmin != 1 {
		t.Fatalf("expected Waiter Two to be promoted when Waiter One's offer expired, got %+v", wlRes)
	}
	for _, entry := range admPack.Panel.ListBookingWaitlist("") {
		if entry.ID == w1.ID && entry.Status != "expired" {
			t.Fatalf("expected Waiter One status=expired, got %q", entry.Status)
		}
		if entry.ID == w2.ID && (entry.Status != "offered" || entry.ClaimToken == "") {
			t.Fatalf("expected Waiter Two status=offered with fresh ClaimToken, got %+v", entry)
		}
	}

	// =========================================================================
	// GAP D.1, D.2 & D.3: OpenAPI 3.1 + Mounted GraphQL + Relay eventsConnection
	//                     + Real SQLite SQLCMSBackend Backup Chunk 0-Resync Proof
	// =========================================================================
	// 1. GET /_packs/booking/openapi.json
	oaRec := httptest.NewRecorder()
	app.ServeHTTP(oaRec, httptest.NewRequest(http.MethodGet, "/_packs/booking/openapi.json", nil))
	if oaRec.Code != http.StatusOK || !strings.Contains(oaRec.Body.String(), `"3.1.0"`) || !strings.Contains(oaRec.Body.String(), `"/_packs/booking/graphql"`) {
		t.Fatalf("expected OpenAPI 3.1 spec on /_packs/booking/openapi.json, got code=%d body=%s", oaRec.Code, oaRec.Body.String())
	}

	// 2. GET /_packs/booking/graphql/sdl
	sdlRec := httptest.NewRecorder()
	app.ServeHTTP(sdlRec, httptest.NewRequest(http.MethodGet, "/_packs/booking/graphql/sdl", nil))
	if sdlRec.Code != http.StatusOK || !strings.Contains(sdlRec.Body.String(), "eventsConnection(") || !strings.Contains(sdlRec.Body.String(), "type BookingEventConnection") {
		t.Fatalf("expected GraphQL SDL with Relay eventsConnection, got code=%d body=%s", sdlRec.Code, sdlRec.Body.String())
	}

	// 3. Seed one more published event + one draft event -> paginate eventsConnection(first: 2, after: ..., status: "published")
	// Currently published across Engine + AdminPanel: "ev_rem_1" + "wlEv.ID" (2 published). Add 1 more published + 1 draft = 3 published total!
	_, _ = bkPack.Engine.SaveEvent(ctx, rawbooking.Event{
		ID: "ev_conn_3", Slug: "autumn-systems", Title: "Autumn Systems", Status: "published", Format: rawbooking.FormatInPerson,
		Series: rawbooking.RecurrenceSeries{StartDate: "2027-10-10", StartClock: "09:00", Duration: 2 * time.Hour, TimeZone: "UTC"},
	})
	_, _ = bkPack.Engine.SaveEvent(ctx, rawbooking.Event{
		ID: "ev_conn_draft", Slug: "secret-draft", Title: "Secret Draft", Status: "draft", Format: rawbooking.FormatInPerson,
		Series: rawbooking.RecurrenceSeries{StartDate: "2027-10-12", StartClock: "09:00", Duration: 2 * time.Hour, TimeZone: "UTC"},
	})

	page1Body := `{"query":"{ eventsConnection(first: 2, status: \"published\") { totalCount pageInfo { hasNextPage hasPreviousPage endCursor } edges { cursor node { id slug status } } } }"}`
	p1Req := httptest.NewRequest(http.MethodPost, "/_packs/booking/graphql", strings.NewReader(page1Body))
	p1Req.Header.Set("Content-Type", "application/json")
	p1Rec := httptest.NewRecorder()
	app.ServeHTTP(p1Rec, p1Req)
	if p1Rec.Code != http.StatusOK {
		t.Fatalf("GraphQL eventsConnection page 1 failed: code=%d body=%s", p1Rec.Code, p1Rec.Body.String())
	}
	var p1Parsed struct {
		Data struct {
			EventsConnection struct {
				TotalCount int `json:"totalCount"`
				PageInfo   struct {
					HasNextPage     bool   `json:"hasNextPage"`
					HasPreviousPage bool   `json:"hasPreviousPage"`
					EndCursor       string `json:"endCursor"`
				} `json:"pageInfo"`
				Edges []struct {
					Cursor string `json:"cursor"`
					Node   struct {
						ID   string `json:"id"`
						Slug string `json:"slug"`
					} `json:"node"`
				} `json:"edges"`
			} `json:"eventsConnection"`
		} `json:"data"`
	}
	if err := json.Unmarshal(p1Rec.Body.Bytes(), &p1Parsed); err != nil {
		t.Fatalf("unmarshal eventsConnection page 1: %v", err)
	}
	conn1 := p1Parsed.Data.EventsConnection
	if conn1.TotalCount != 3 || len(conn1.Edges) != 2 || !conn1.PageInfo.HasNextPage || conn1.PageInfo.HasPreviousPage || conn1.PageInfo.EndCursor == "" {
		t.Fatalf("unexpected eventsConnection page 1: %+v", conn1)
	}

	page2Bytes, _ := json.Marshal(map[string]any{
		"query":     `query($after: String) { eventsConnection(first: 2, after: $after, status: "published") { totalCount pageInfo { hasNextPage hasPreviousPage } edges { node { id slug } } } }`,
		"variables": map[string]any{"after": conn1.PageInfo.EndCursor},
	})
	p2Req := httptest.NewRequest(http.MethodPost, "/_packs/booking/graphql", bytes.NewReader(page2Bytes))
	p2Req.Header.Set("Content-Type", "application/json")
	p2Rec := httptest.NewRecorder()
	app.ServeHTTP(p2Rec, p2Req)
	var p2Parsed struct {
		Data struct {
			EventsConnection struct {
				TotalCount int `json:"totalCount"`
				PageInfo   struct {
					HasNextPage     bool `json:"hasNextPage"`
					HasPreviousPage bool `json:"hasPreviousPage"`
				} `json:"pageInfo"`
				Edges []struct {
					Node struct{ Slug string } `json:"node"`
				} `json:"edges"`
			} `json:"eventsConnection"`
		} `json:"data"`
	}
	_ = json.Unmarshal(p2Rec.Body.Bytes(), &p2Parsed)
	conn2 := p2Parsed.Data.EventsConnection
	if conn2.TotalCount != 3 || len(conn2.Edges) != 1 || conn2.PageInfo.HasNextPage || !conn2.PageInfo.HasPreviousPage {
		t.Fatalf("unexpected eventsConnection page 2: %+v (raw=%s)", conn2, p2Rec.Body.String())
	}

	// 4. GraphQL HTTP Security: GET mutation -> 405; Sec-Fetch-Site: cross-site -> 403; form-urlencoded POST -> 403
	getMutRec := httptest.NewRecorder()
	app.ServeHTTP(getMutRec, httptest.NewRequest(http.MethodGet, "/_packs/booking/graphql?query="+url.QueryEscape(`mutation{submitRSVP(eventId:"ev_rem_1",attendeeName:"X",attendeeEmail:"x@y.z",response:"going"){id}}`), nil))
	if getMutRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 Method Not Allowed on GET GraphQL mutation, got %d", getMutRec.Code)
	}
	csGQLReq := httptest.NewRequest(http.MethodPost, "/_packs/booking/graphql", strings.NewReader(page1Body))
	csGQLReq.Header.Set("Content-Type", "application/json")
	csGQLReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csGQLRec := httptest.NewRecorder()
	app.ServeHTTP(csGQLRec, csGQLReq)
	if csGQLRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on cross-site GraphQL POST, got %d", csGQLRec.Code)
	}
	formGQLReq := httptest.NewRequest(http.MethodPost, "/_packs/booking/graphql", strings.NewReader("query={events{id}}"))
	formGQLReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formGQLRec := httptest.NewRecorder()
	app.ServeHTTP(formGQLRec, formGQLReq)
	if formGQLRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on form-urlencoded simple-request GraphQL CSRF attempt, got %d", formGQLRec.Code)
	}

	// 5. Real SQLite SQLCMSBackend V11ProjectionSyncCount == 0 delta during chunked CreateBackupSnapshot!
	syncBefore := admPack.SQLCMSBackend.V11ProjectionSyncCount()
	snapManifest, err := admPack.Panel.CreateBackupSnapshot(ctx, op, rawadmin.BackupCreateRequest{
		Label: "SQLite Chunked Backup Zero-V11-Resync Proof",
	})
	if err != nil || snapManifest.ID == "" {
		t.Fatalf("CreateBackupSnapshot on SQLite failed: manifest=%+v err=%v", snapManifest, err)
	}
	syncAfter := admPack.SQLCMSBackend.V11ProjectionSyncCount()
	if syncAfter != syncBefore {
		t.Fatalf("expected 0 V11 SQL projection re-syncs during chunked backup writes, got %d -> %d", syncBefore, syncAfter)
	}

	// 6. Reviewer Edge Cases:
	//    (a) Rescheduled appointment across days gets fresh 24h & 1h reminders at new StartUTC (and 0 at superseded StartUTC)
	//    (b) Standalone waitlist offer sweep returns PromotedStandalone=0 before expiry, and PromotedStandalone=1 on expiry even with notification opt-out
	//    (c) GraphQL event(idOrSlug) resolves AdminPanel events consistently with eventsConnection
	reschedDay1 := nowFn().Add(48 * time.Hour)
	reschedDay2 := nowFn().Add(72 * time.Hour)
	apptResch, err := bkPack.Engine.ConfirmAppointment(ctx, rawbooking.ConfirmAppointmentInput{
		ServiceID: "svc_rem", ProviderIDs: []string{"prv_rem"}, StartUTC: reschedDay1,
		CustomerName: "Dana Resched", CustomerEmail: "dana@example.com", CustomerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("ConfirmAppointment Dana: %v", err)
	}
	if _, err := bkPack.Engine.RescheduleAppointment(ctx, apptResch.ID, reschedDay2); err != nil {
		t.Fatalf("RescheduleAppointment Dana: %v", err)
	}
	// At Day1 - 20h (superseded StartUTC): Dana MUST NOT receive a reminder!
	clockUnix.Store(reschedDay1.Add(-20 * time.Hour).Unix())
	rawSuperseded, _ := app.ExecuteOperation(ctx, "booking.send_reminders", nil)
	if rawSuperseded.(bookingpack.ReminderSweepResult).Appointments24h != 0 {
		t.Fatalf("expected 0 reminders for superseded StartUTC after reschedule")
	}
	// At Day2 - 20h and Day2 - 30m: Dana MUST receive fresh 24h and 1h reminders!
	clockUnix.Store(reschedDay2.Add(-20 * time.Hour).Unix())
	rawDana24, _ := app.ExecuteOperation(ctx, "booking.send_reminders", nil)
	if rawDana24.(bookingpack.ReminderSweepResult).Appointments24h != 1 {
		t.Fatalf("expected fresh 24h reminder for rescheduled StartUTC, got %+v", rawDana24)
	}
	clockUnix.Store(reschedDay2.Add(-30 * time.Minute).Unix())
	rawDana1h, _ := app.ExecuteOperation(ctx, "booking.send_reminders", nil)
	if rawDana1h.(bookingpack.ReminderSweepResult).Appointments1h != 1 {
		t.Fatalf("expected fresh 1h reminder for rescheduled StartUTC, got %+v", rawDana1h)
	}

	// Standalone waitlist expiry accuracy: opt out w2_optout@example.com from ALL channels
	bkPack.PreferenceStore.Set(notify.RecipientPreferences{
		RecipientID:   "w2_optout@example.com",
		ChannelOptOut: map[string]bool{"email": true, "web_push": true, "in_app": true},
	})
	_, _ = bkPack.Engine.SaveEvent(ctx, rawbooking.Event{
		ID: "ev_swl", Slug: "tiny-salon", Title: "Tiny Salon", Status: "published", Format: rawbooking.FormatInPerson,
		TotalCapacity: 1, WaitlistEnabled: true,
		Series:      rawbooking.RecurrenceSeries{StartDate: "2027-09-01", StartClock: "18:00", Duration: time.Hour, TimeZone: "UTC"},
		TicketTiers: []rawbooking.TicketTier{{ID: "seat", Slug: "seat", Name: "Seat", Kind: "general", Currency: "USD", PriceMinor: 0, MaxQuantity: 1, Active: true}},
	})
	swlOrd, _, err := bkPack.Engine.ConfirmTicketOrder(ctx, rawbooking.ConfirmTicketOrderInput{
		EventID: "ev_swl", TierQuantities: map[string]int{"seat": 1},
		BuyerName: "Orig", BuyerEmail: "orig@example.com", BuyerTimeZone: "UTC",
	})
	if err != nil {
		t.Fatalf("swlOrd: %v", err)
	}
	_, _ = bkPack.Engine.JoinWaitlist(ctx, rawbooking.WaitlistEntry{EventID: "ev_swl", TierID: "seat", Quantity: 1, CustomerName: "SW1", CustomerEmail: "sw1@example.com"})
	_, _ = bkPack.Engine.JoinWaitlist(ctx, rawbooking.WaitlistEntry{EventID: "ev_swl", TierID: "seat", Quantity: 1, CustomerName: "SW2", CustomerEmail: "w2_optout@example.com"})
	swlCancelAt := nowFn()
	if _, _, _, err := bkPack.Engine.CancelTicketOrder(ctx, swlOrd.ID, swlCancelAt.Add(24*time.Hour)); err != nil {
		t.Fatalf("CancelTicketOrder swlOrd: %v", err)
	}
	// 5 minutes after cancel (before 30m offer expires): 0 newly promoted by expiry!
	clockUnix.Store(swlCancelAt.Add(5 * time.Minute).Unix())
	rawEarlyWL, _ := app.ExecuteOperation(ctx, "booking.expire_waitlist_offers", nil)
	if earlyWL := rawEarlyWL.(bookingpack.WaitlistSweepResult); earlyWL.PromotedStandalone != 0 {
		t.Fatalf("expected PromotedStandalone=0 before offer expiry, got %+v", earlyWL)
	}
	// 35 minutes after cancel: SW1 expires and SW2 is promoted -> PromotedStandalone MUST be 1 despite opt-out!
	clockUnix.Store(swlCancelAt.Add(35 * time.Minute).Unix())
	rawExpWL, _ := app.ExecuteOperation(ctx, "booking.expire_waitlist_offers", nil)
	if expWL := rawExpWL.(bookingpack.WaitlistSweepResult); expWL.PromotedStandalone != 1 {
		t.Fatalf("expected PromotedStandalone=1 when SW1 expired and SW2 promoted, got %+v", expWL)
	}

	// GraphQL event(idOrSlug) resolves AdminPanel event ("soldout-summit")
	evBySlugRec := httptest.NewRecorder()
	app.ServeHTTP(evBySlugRec, httptest.NewRequest(http.MethodGet, "/_packs/booking/graphql?query="+url.QueryEscape(`{event(idOrSlug:"soldout-summit"){id slug title}}`), nil))
	if evBySlugRec.Code != http.StatusOK || !strings.Contains(evBySlugRec.Body.String(), `"soldout-summit"`) {
		t.Fatalf("expected GraphQL event(idOrSlug) to resolve AdminPanel event soldout-summit, got %d: %s", evBySlugRec.Code, evBySlugRec.Body.String())
	}
}
