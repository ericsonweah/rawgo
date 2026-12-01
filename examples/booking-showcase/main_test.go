package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/booking"
)

func TestStandaloneBookingShowcaseHTTPAndLifecycle(t *testing.T) {
	now := time.Date(2027, 4, 5, 13, 0, 0, 0, time.UTC) // Mon 09:00 EDT
	h, eng, err := newHandler(func() time.Time { return now })
	if err != nil {
		t.Fatalf("newHandler: %v", err)
	}
	ctx := context.Background()

	// 1. Health endpoint
	hRec := httptest.NewRecorder()
	h.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Body.String(), booking.Version) {
		t.Fatalf("GET /healthz failed: code=%d body=%s", hRec.Code, hRec.Body.String())
	}

	// 2. Timezone-aware slot search via standalone HTTP handler
	sRec := httptest.NewRecorder()
	h.ServeHTTP(sRec, httptest.NewRequest(http.MethodGet, "/api/slots?service_id=svc_consult&tz=Europe/London&start=2027-04-06T00:00:00Z&end=2027-04-07T00:00:00Z", nil))
	if sRec.Code != http.StatusOK || !strings.Contains(sRec.Body.String(), `"Europe/London"`) {
		t.Fatalf("GET /api/slots failed: code=%d body=%s", sRec.Code, sRec.Body.String())
	}

	// 3. Hold + Confirm Appointment, Ticket Checkout, Signed QR SVG, Anti-Passback Check-In, and Signed .ics Feed
	slotStart := time.Date(2027, 4, 6, 14, 0, 0, 0, time.UTC) // Tue 10:00 EDT
	holdBody, _ := json.Marshal(map[string]any{
		"service_id":      "svc_consult",
		"start_utc":       slotStart.Format(time.RFC3339),
		"customer_name":   "Claire Standish",
		"customer_email":  "claire@example.com",
		"idempotency_key": "showcase_hold_1",
	})
	holdRec := httptest.NewRecorder()
	h.ServeHTTP(holdRec, httptest.NewRequest(http.MethodPost, "/api/holds/appointment", bytes.NewReader(holdBody)))
	if holdRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/holds/appointment status=%d body=%s", holdRec.Code, holdRec.Body.String())
	}
	var hold booking.Hold
	_ = json.Unmarshal(holdRec.Body.Bytes(), &hold)

	appt, err := eng.ConfirmAppointment(ctx, booking.ConfirmAppointmentInput{
		HoldID:           hold.ID,
		CustomerName:     "Claire Standish",
		CustomerEmail:    "claire@example.com",
		CustomerTimeZone: "Europe/London",
		PaidMinor:        12000,
	})
	if err != nil || appt.Status != "confirmed" {
		t.Fatalf("ConfirmAppointment: appt=%+v err=%v", appt, err)
	}

	_, tkts, err := eng.ConfirmTicketOrder(ctx, booking.ConfirmTicketOrderInput{
		EventID:        "ev_summit",
		TierQuantities: map[string]int{"tr_ga": 1},
		BuyerName:      "Claire Standish",
		BuyerEmail:     "claire@example.com",
		BuyerTimeZone:  "America/New_York",
	})
	if err != nil || len(tkts) != 1 {
		t.Fatalf("ConfirmTicketOrder: err=%v", err)
	}
	svg, err := booking.RenderQRCodeSVG(tkts[0].QRToken, 180, "Summit Pass")
	if err != nil || !strings.Contains(svg, "<svg") || strings.Contains(svg, "style=") {
		t.Fatalf("RenderQRCodeSVG failed or violated strict CSP: err=%v", err)
	}

	scan1, err := eng.ScanCheckIn(ctx, booking.CheckInRequest{TokenOrCode: tkts[0].QRToken, ExpectedEvent: "ev_summit", DoorID: "main"})
	if err != nil || !scan1.Valid {
		t.Fatalf("first check-in expected Valid=true, got scan=%+v err=%v", scan1, err)
	}
	scan2, _ := eng.ScanCheckIn(ctx, booking.CheckInRequest{TokenOrCode: tkts[0].QRToken, ExpectedEvent: "ev_summit", DoorID: "main"})
	if scan2.Valid || scan2.AlertCode != "ALREADY_CHECKED_IN" {
		t.Fatalf("duplicate check-in expected anti-passback rejection, got scan=%+v", scan2)
	}

	feedTok, err := eng.IssueSubscriptionFeedToken(ctx, "provider", "prv_vance", "", time.Hour)
	if err != nil {
		t.Fatalf("IssueSubscriptionFeedToken: %v", err)
	}
	icsRec := httptest.NewRecorder()
	h.ServeHTTP(icsRec, httptest.NewRequest(http.MethodGet, "/api/feeds/"+feedTok+".ics", nil))
	if icsRec.Code != http.StatusOK || !strings.Contains(icsRec.Body.String(), "BEGIN:VCALENDAR") {
		t.Fatalf("GET .ics feed failed: code=%d body=%s", icsRec.Code, icsRec.Body.String())
	}

	caldavRec := httptest.NewRecorder()
	h.ServeHTTP(caldavRec, httptest.NewRequest("PROPFIND", "/api/caldav/prv_vance", nil))
	if caldavRec.Code != http.StatusMultiStatus {
		t.Fatalf("PROPFIND /api/caldav/prv_vance expected 207, got %d", caldavRec.Code)
	}
}
