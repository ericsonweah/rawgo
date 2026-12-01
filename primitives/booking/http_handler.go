package booking

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// HandlerOptions configures the standalone net/http Handler for Engine.
type HandlerOptions struct {
	Prefix         string // Defaults to "/booking"
	MaxBodyBytes   int64  // Defaults to 1 MiB
	RequireAPIAuth func(r *http.Request) bool
}

func setStrictBookingSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'self'; frame-ancestors 'same-origin'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
}

// Handler returns a standalone, zero-dependency http.Handler serving REST JSON, OpenAPI 3.1,
// signed .ics feeds, CalDAV REPORT/VFREEBUSY, SVG seating maps, and QR code SVGs.
func (e *Engine) Handler(opts HandlerOptions) http.Handler {
	prefix := "/" + strings.Trim(strings.TrimSpace(opts.Prefix), "/")
	if prefix == "/" {
		prefix = "/booking"
	}
	maxBytes := opts.MaxBodyBytes
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}

	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	writeErr := func(w http.ResponseWriter, err error) {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, ErrValidation), errors.Is(err, ErrAmbiguousTimezone), errors.Is(err, ErrInvalidTimezone),
			errors.Is(err, ErrInvalidWallTime), errors.Is(err, ErrInvalidRRULE), errors.Is(err, ErrPromoInvalid), errors.Is(err, ErrPackageInvalid):
			code = http.StatusUnprocessableEntity
		case errors.Is(err, ErrSlotUnavailable), errors.Is(err, ErrCapacityExhausted), errors.Is(err, ErrSeatUnavailable),
			errors.Is(err, ErrHoldExpired), errors.Is(err, ErrIdempotencyConflict), errors.Is(err, ErrVersionConflict),
			errors.Is(err, ErrNoticeCutoff), errors.Is(err, ErrDuplicateCheckIn):
			code = http.StatusConflict
		case errors.Is(err, ErrInvalidFeedToken), errors.Is(err, ErrInvalidTicketToken):
			code = http.StatusForbidden
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
	}
	decodeBody := func(w http.ResponseWriter, r *http.Request, dst any) bool {
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-site mutation rejected by Fetch Metadata policy"})
			return false
		}
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data") || strings.HasPrefix(ct, "text/plain") {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "HTML form Content-Type rejected for CSRF protection; send application/json"})
			return false
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
		if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body: " + err.Error()})
			return false
		}
		return true
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setStrictBookingSecurityHeaders(w)
		rel := strings.TrimPrefix(r.URL.Path, prefix)
		if rel == "" {
			rel = "/"
		}
		if !strings.HasPrefix(rel, "/") {
			http.NotFound(w, r)
			return
		}
		if opts.RequireAPIAuth != nil && !strings.HasPrefix(rel, "/feeds/") && !opts.RequireAPIAuth(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}

		ctx := r.Context()
		switch {
		case rel == "/openapi.json" && r.Method == http.MethodGet:
			writeJSON(w, http.StatusOK, e.OpenAPISpec(prefix))

		case rel == "/slots" && r.Method == http.MethodGet:
			q := r.URL.Query()
			var ws, we time.Time
			if s := q.Get("start"); s != "" {
				ws, _ = time.Parse(time.RFC3339, s)
			}
			if s := q.Get("end"); s != "" {
				we, _ = time.Parse(time.RFC3339, s)
			}
			slots, err := e.SearchAvailableSlots(ctx, SlotSearchQuery{
				ServiceID:        q.Get("service_id"),
				SchedulingLinkID: q.Get("link_id"),
				LocationID:       q.Get("location_id"),
				VisitorTimeZone:  q.Get("tz"),
				WindowStartUTC:   ws,
				WindowEndUTC:     we,
			})
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"slots": slots})

		case rel == "/holds/appointment" && r.Method == http.MethodPost:
			var in HoldAppointmentInput
			if !decodeBody(w, r, &in) {
				return
			}
			if idk := r.Header.Get("Idempotency-Key"); idk != "" && in.IdempotencyKey == "" {
				in.IdempotencyKey = idk
			}
			h, err := e.CreateAppointmentHold(ctx, in)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, h)

		case rel == "/appointments/confirm" && r.Method == http.MethodPost:
			var in ConfirmAppointmentInput
			if !decodeBody(w, r, &in) {
				return
			}
			if idk := r.Header.Get("Idempotency-Key"); idk != "" && in.IdempotencyKey == "" {
				in.IdempotencyKey = idk
			}
			appt, err := e.ConfirmAppointment(ctx, in)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, appt)

		case rel == "/holds/tickets" && r.Method == http.MethodPost:
			var in HoldEventTicketsInput
			if !decodeBody(w, r, &in) {
				return
			}
			if idk := r.Header.Get("Idempotency-Key"); idk != "" && in.IdempotencyKey == "" {
				in.IdempotencyKey = idk
			}
			h, err := e.HoldEventTickets(ctx, in)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, h)

		case rel == "/tickets/confirm" && r.Method == http.MethodPost:
			var in ConfirmTicketOrderInput
			if !decodeBody(w, r, &in) {
				return
			}
			if idk := r.Header.Get("Idempotency-Key"); idk != "" && in.IdempotencyKey == "" {
				in.IdempotencyKey = idk
			}
			ord, tkts, err := e.ConfirmTicketOrder(ctx, in)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"order": ord, "tickets": tkts})

		case rel == "/rsvp" && r.Method == http.MethodPost:
			var in RSVPResponse
			if !decodeBody(w, r, &in) {
				return
			}
			saved, prom, err := e.SubmitRSVP(ctx, in)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"rsvp": saved, "promoted_waitlist": prom})

		case rel == "/checkin" && r.Method == http.MethodPost:
			var in CheckInRequest
			if !decodeBody(w, r, &in) {
				return
			}
			res, err := e.ScanCheckIn(ctx, in)
			if err != nil {
				writeErr(w, err)
				return
			}
			code := http.StatusOK
			if !res.Valid {
				code = http.StatusConflict
			}
			writeJSON(w, code, res)

		case rel == "/qr.svg" && r.Method == http.MethodGet:
			tok := strings.TrimSpace(r.URL.Query().Get("token"))
			if tok == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "token query parameter required"})
				return
			}
			svg, err := RenderQRCodeSVG(tok, 200, "Ticket QR code")
			if err != nil {
				writeErr(w, err)
				return
			}
			w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(svg))

		case strings.HasPrefix(rel, "/feeds/") && (r.Method == http.MethodGet || r.Method == http.MethodHead):
			tok := strings.TrimPrefix(rel, "/feeds/")
			icsBytes, claims, err := e.RenderSubscriptionICS(ctx, tok)
			if err != nil {
				writeErr(w, err)
				return
			}
			WriteICSResponseWithETag(w, r, claims.Scope+"-"+claims.TargetID+".ics", icsBytes)

		case strings.HasPrefix(rel, "/caldav/"):
			e.serveCalDAVCollection(w, r, prefix+rel, strings.TrimPrefix(rel, "/caldav/"), opts.RequireAPIAuth != nil)

		case rel == "/analytics" && r.Method == http.MethodGet:
			rep, err := e.ComputeAnalytics(ctx)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, rep)

		default:
			http.NotFound(w, r)
		}
	})
}

func (e *Engine) hasValidCalDAVStaffAuth(r *http.Request, st *StateSnapshot, now time.Time, target string, apiAuthVerified bool) bool {
	if apiAuthVerified {
		return true
	}
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	if tok == "" {
		if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(auth, "Bearer ") {
			tok = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
	}
	if tok == "" {
		return false
	}
	claims, err := VerifySubscriptionFeedToken(e.secret, tok, now, func(c SubscriptionFeedClaims) bool {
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
		return false
	}
	return isStaffFeedScope(claims.Scope) && claims.TargetID == target
}

func (e *Engine) serveCalDAVCollection(w http.ResponseWriter, r *http.Request, fullHref, target string, apiAuthVerified bool) {
	ctx := r.Context()
	target = strings.Trim(target, "/")
	w.Header().Set("DAV", "1, calendar-access")

	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("Allow", "OPTIONS, GET, HEAD, PROPFIND, REPORT, POST")
		w.WriteHeader(http.StatusNoContent)

	case "PROPFIND":
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		xml := `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response>
    <D:href>` + escapeXMLText(fullHref) + `</D:href>
    <D:propstat>
      <D:prop>
        <D:resourcetype><D:collection/><C:calendar/></D:resourcetype>
        <D:displayname>RawGo Booking Calendar (` + escapeXMLText(target) + `)</D:displayname>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`
		_, _ = w.Write([]byte(xml))

	case "REPORT":
		body, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		st, now, err := e.readState(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		wStart, wEnd, isFreeBusy := ParseCalDAVTimeRange(body, now)
		scope := "public"
		targetID := target
		if _, ok := st.Providers[target]; ok {
			if isFreeBusy || e.hasValidCalDAVStaffAuth(r, &st, now, target, apiAuthVerified) {
				scope = "staff"
			} else {
				scope = "staff_busy"
			}
		} else if _, ok := st.Resources[target]; ok {
			scope = "resource"
		}
		cal := e.buildCalendarForScope(&st, scope, targetID, wStart, wEnd)
		if isFreeBusy {
			var busy []TimeInterval
			for _, ev := range cal.Events {
				if ev.EndUTC.After(wStart) && ev.StartUTC.Before(wEnd) {
					busy = append(busy, TimeInterval{StartUTC: maxTime(ev.StartUTC, wStart), EndUTC: minTime(ev.EndUTC, wEnd), Kind: "BUSY"})
				}
			}
			fbCal := ICSCalendar{
				Method: ICSMethodReply,
				FreeBusy: []ICSFreeBusy{
					{
						UID:         "vfb-" + target + "@rawgo.booking",
						DTStamp:     now,
						StartUTC:    wStart,
						EndUTC:      wEnd,
						BusyWindows: MergeTimeIntervals(busy),
					},
				},
			}
			w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(SerializeICS(fbCal))
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write(RenderCalDAVMultiStatusXML(fullHref, cal.Events, cal))

	case http.MethodPost:
		st, now, err := e.readState(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if _, ok := st.Providers[target]; !ok {
			http.Error(w, ErrNotFound.Error(), http.StatusNotFound)
			return
		}
		if !e.hasValidCalDAVStaffAuth(r, &st, now, target, apiAuthVerified) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"signed provider feed token or API auth required"}`))
			return
		}
		raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		var windows []TimeInterval
		if strings.Contains(string(raw), "BEGIN:VCALENDAR") {
			if parsed, pErr := ParseICS(raw); pErr == nil {
				for _, fb := range parsed.FreeBusy {
					windows = append(windows, fb.BusyWindows...)
				}
				for _, ev := range parsed.Events {
					windows = append(windows, TimeInterval{StartUTC: ev.StartUTC, EndUTC: ev.EndUTC, Kind: "BUSY", Label: ev.Summary})
				}
			}
		} else {
			_ = json.Unmarshal(raw, &windows)
		}
		err = e.mutate(ctx, func(st *StateSnapshot, _ time.Time) error {
			prv, ok := st.Providers[target]
			if !ok {
				return ErrNotFound
			}
			prv.ExternalBusy = MergeTimeIntervals(append(prv.ExternalBusy, windows...))
			st.Providers[prv.ID] = prv
			return nil
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"synced":true}`))

	case http.MethodGet, http.MethodHead:
		st, now, err := e.readState(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		scope := "public"
		if _, ok := st.Providers[target]; ok {
			if e.hasValidCalDAVStaffAuth(r, &st, now, target, apiAuthVerified) {
				scope = "staff"
			} else {
				scope = "staff_busy"
			}
		}
		cal := e.buildCalendarForScope(&st, scope, target, now.AddDate(0, -1, 0), now.AddDate(1, 0, 0))
		WriteICSResponseWithETag(w, r, target+".ics", SerializeICS(cal))

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// OpenAPISpec returns an OpenAPI 3.1.0 discovery document for the Booking & Events REST API.
func (e *Engine) OpenAPISpec(prefix string) map[string]any {
	return map[string]any{
		"openapi":           "3.1.0",
		"jsonSchemaDialect": "https://json-schema.org/draft/2020-12/schema",
		"info": map[string]any{
			"title":   "RawGo Booking, Appointments, Calendars & Events OS API",
			"version": Version,
		},
		"paths": map[string]any{
			prefix + "/openapi.json": map[string]any{
				"get": map[string]any{
					"summary":   "OpenAPI 3.1.0 + JSON Schema 2020-12 specification",
					"responses": map[string]any{"200": map[string]any{"description": "OpenAPI 3.1 document"}},
				},
			},
			prefix + "/slots": map[string]any{
				"get": map[string]any{
					"summary": "Search timezone-accurate available appointment slots",
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Available slots",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"type":       "object",
										"properties": map[string]any{"slots": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/AvailableSlot"}}},
									},
								},
							},
						},
					},
				},
			},
			prefix + "/holds/appointment": map[string]any{
				"post": map[string]any{
					"summary": "Place an atomic bounded-TTL checkout hold on a slot and conjunctive resources",
					"responses": map[string]any{
						"201": map[string]any{"description": "Appointment slot hold created", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Hold"}}}},
						"409": map[string]any{"description": "Slot conflict"},
					},
				},
			},
			prefix + "/appointments/confirm": map[string]any{
				"post": map[string]any{
					"summary": "Confirm an appointment from a hold or direct atomic reservation",
					"responses": map[string]any{
						"201": map[string]any{"description": "Appointment confirmed"},
						"409": map[string]any{"description": "Slot conflict or expired hold"},
					},
				},
			},
			prefix + "/holds/tickets": map[string]any{
				"post": map[string]any{
					"summary": "Place an atomic bounded-TTL checkout hold on event tickets and SVG seats",
					"responses": map[string]any{
						"201": map[string]any{"description": "Ticket hold created", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Hold"}}}},
						"409": map[string]any{"description": "Capacity exhausted or seat unavailable"},
					},
				},
			},
			prefix + "/tickets/confirm": map[string]any{
				"post": map[string]any{
					"summary": "Confirm an event ticket order and issue HMAC-SHA256 QR tickets",
					"responses": map[string]any{
						"201": map[string]any{"description": "Ticket order and QR tickets issued"},
						"409": map[string]any{"description": "Capacity exhausted or hold expired"},
					},
				},
			},
			prefix + "/rsvp": map[string]any{
				"post": map[string]any{
					"summary": "Submit or update an event RSVP (going, maybe, declined)",
					"responses": map[string]any{
						"200": map[string]any{"description": "RSVP recorded"},
						"409": map[string]any{"description": "Capacity exhausted"},
					},
				},
			},
			prefix + "/checkin": map[string]any{
				"post": map[string]any{
					"summary": "Scan and check in a cryptographic QR ticket with anti-passback enforcement",
					"responses": map[string]any{
						"200": map[string]any{"description": "Ticket checked in"},
						"409": map[string]any{"description": "Duplicate scan (anti-passback) or invalid state"},
					},
				},
			},
			prefix + "/qr.svg": map[string]any{
				"get": map[string]any{
					"summary":   "Render a strict-CSP ISO/IEC 18004 QR code SVG",
					"responses": map[string]any{"200": map[string]any{"description": "SVG QR code"}},
				},
			},
			prefix + "/feeds/{token}": map[string]any{
				"get": map[string]any{
					"summary":   "Subscribe to a signed, revocable RFC 5545 .ics calendar feed with ETag",
					"responses": map[string]any{"200": map[string]any{"description": "RFC 5545 iCalendar stream"}},
				},
			},
			prefix + "/caldav/{calendar}": map[string]any{
				"post": map[string]any{
					"summary":   "CalDAV PROPFIND, REPORT (calendar-query / free-busy-query), and busy-block sync",
					"responses": map[string]any{"200": map[string]any{"description": "CalDAV sync acknowledgement"}, "207": map[string]any{"description": "WebDAV Multi-Status"}},
				},
			},
			prefix + "/analytics": map[string]any{
				"get": map[string]any{
					"summary":   "Operational booking, attendance, waitlist & revenue analytics",
					"responses": map[string]any{"200": map[string]any{"description": "Analytics report"}},
				},
			},
		},
		"components": map[string]any{
			"schemas": map[string]any{
				"AvailableSlot": map[string]any{
					"type":     "object",
					"required": []string{"start_utc", "end_utc", "visitor_local_start", "visitor_date", "remaining_spots"},
					"properties": map[string]any{
						"start_utc":           map[string]any{"type": "string", "format": "date-time"},
						"end_utc":             map[string]any{"type": "string", "format": "date-time"},
						"visitor_local_start": map[string]any{"type": "string"},
						"visitor_date":        map[string]any{"type": "string", "format": "date"},
						"visitor_timezone":    map[string]any{"type": "string"},
						"remaining_spots":     map[string]any{"type": "integer"},
					},
				},
				"Hold": map[string]any{
					"type":     "object",
					"required": []string{"id", "kind", "status", "expires_at_utc"},
					"properties": map[string]any{
						"id":             map[string]any{"type": "string"},
						"kind":           map[string]any{"type": "string"},
						"status":         map[string]any{"type": "string"},
						"expires_at_utc": map[string]any{"type": "string", "format": "date-time"},
					},
				},
			},
		},
	}
}
