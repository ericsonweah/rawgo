// Package admin — V12 Booking, Appointments, Calendars & Events OS Admin Studio & REST API.
//
// Strict CSP compliant: zero inline style="..." attributes and zero inline on*= event attributes.
// WCAG 2.2 AA compliant: native <dialog>, <progress>, accessible role="tablist" with hidden panels,
// ARIA live status regions, and full keyboard operability.
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (p *Panel) serveV12APIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	if len(segs) == 0 || segs[0] != "booking" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	sub := segs[1:]

	if len(sub) == 0 && r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{
			"services":  p.ListBookingServices(tid),
			"providers": p.ListBookingProviders(tid),
			"events":    p.ListBookingEvents(tid),
			"analytics": p.ComputeBookingAnalytics(tid),
		})
		return true
	}

	switch sub[0] {
	case "services":
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"items": p.ListBookingServices(tid)})
			return true
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			var svc BookingService
			if err := decodeJSONStruct(w, r, p.maxReqBytes, &svc); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveBookingService(ctx, pr, svc)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"service": saved})
			return true
		}

	case "providers":
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"items": p.ListBookingProviders(tid)})
			return true
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			var pv BookingProvider
			if err := decodeJSONStruct(w, r, p.maxReqBytes, &pv); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveBookingProvider(ctx, pr, pv)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"provider": saved})
			return true
		}

	case "resources":
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			var res BookingResource
			if err := decodeJSONStruct(w, r, p.maxReqBytes, &res); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveBookingResource(ctx, pr, res)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"resource": saved})
			return true
		}

	case "events":
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"items": p.ListBookingEvents(tid)})
			return true
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			var ev BookingEventSeries
			if err := decodeJSONStruct(w, r, p.maxReqBytes, &ev); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveBookingEventSeries(ctx, pr, ev)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"event": saved})
			return true
		}

	case "venues":
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			var ven BookingVenue
			if err := decodeJSONStruct(w, r, p.maxReqBytes, &ven); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveBookingVenue(ctx, pr, ven)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"venue": saved})
			return true
		}

	case "slots":
		if r.Method == http.MethodGet {
			tz := firstNonEmpty(r.URL.Query().Get("tz"), "UTC")
			ws := time.Now().UTC()
			if rawFrom := r.URL.Query().Get("from"); rawFrom != "" {
				if parsed, err := time.Parse(time.RFC3339, rawFrom); err == nil {
					ws = parsed.UTC()
				}
			}
			we := ws.Add(7 * 24 * time.Hour)
			if rawTo := r.URL.Query().Get("to"); rawTo != "" {
				if parsed, err := time.Parse(time.RFC3339, rawTo); err == nil {
					we = parsed.UTC()
				}
			}
			slots, err := p.SearchBookingAvailableSlots(BookingAvailabilityQuery{
				TenantID:        tid,
				ServiceID:       r.URL.Query().Get("service_id"),
				Mode:            r.URL.Query().Get("mode"),
				LocationID:      r.URL.Query().Get("location_id"),
				VisitorTimeZone: tz,
				WindowStartUTC:  ws,
				WindowEndUTC:    we,
			})
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"slots": slots})
			return true
		}

	case "holds":
		if r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			kind := strOrEmpty(body["kind"])
			idem := firstNonEmpty(r.Header.Get("Idempotency-Key"), strOrEmpty(body["idempotency_key"]))
			if kind == "event_tickets" {
				tQty := make(map[string]int)
				if m, ok := body["tier_quantities"].(map[string]any); ok {
					for k, v := range m {
						n, _ := strconv.Atoi(fmt.Sprint(v))
						tQty[k] = n
					}
				}
				hold, hErr := p.CreateBookingTicketHold(ctx, tid, idem, strOrEmpty(body["event_id"]), strOrEmpty(body["occurrence_key"]), strOrEmpty(body["customer_email"]), tQty, anySliceToStrings(body["seat_ids"]), 10*time.Minute)
				if hErr != nil {
					if errors.Is(hErr, ErrBookingSoldOut) || errors.Is(hErr, ErrBookingSlotConflict) {
						writeJSONError(w, http.StatusConflict, "SOLD_OUT_OR_CONFLICT", hErr.Error(), nil)
						return true
					}
					writeDomainError(w, hErr)
					return true
				}
				writeJSON(w, http.StatusCreated, map[string]any{"hold": hold})
				return true
			}
			startUTC, pErr := time.Parse(time.RFC3339, strOrEmpty(body["start_utc"]))
			if pErr != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_START", "RFC3339 start_utc required", nil)
				return true
			}
			hold, hErr := p.CreateBookingSlotHold(ctx, tid, idem, strOrEmpty(body["service_id"]), strOrEmpty(body["mode"]), strOrEmpty(body["location_id"]), strOrEmpty(body["customer_email"]), startUTC, anySliceToStrings(body["selected_extras"]), 10*time.Minute)
			if hErr != nil {
				if errors.Is(hErr, ErrBookingSlotConflict) {
					writeJSONError(w, http.StatusConflict, "SLOT_CONFLICT", hErr.Error(), nil)
					return true
				}
				writeDomainError(w, hErr)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"hold": hold})
			return true
		}

	case "appointments":
		if r.Method == http.MethodGet {
			p.cms.mu.RLock()
			items := make([]BookingAppointment, 0, len(p.cms.BookingAppointments))
			for _, a := range p.cms.BookingAppointments {
				if v12TenantMatch(a.TenantID, tid) {
					items = append(items, a)
				}
			}
			p.cms.mu.RUnlock()
			sort.Slice(items, func(i, j int) bool { return items[i].StartUTC.Before(items[j].StartUTC) })
			writeJSON(w, http.StatusOK, map[string]any{"items": items})
			return true
		}
		if r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			startUTC, _ := time.Parse(time.RFC3339, strOrEmpty(body["start_utc"]))
			intake, _ := body["intake_fields"].(map[string]any)
			appt, cErr := p.ConfirmBookingAppointment(ctx, ConfirmAppointmentInput{
				TenantID:         tid,
				HoldID:           strOrEmpty(body["hold_id"]),
				ServiceID:        strOrEmpty(body["service_id"]),
				Mode:             strOrEmpty(body["mode"]),
				LocationID:       strOrEmpty(body["location_id"]),
				StartUTC:         startUTC,
				SelectedExtraIDs: anySliceToStrings(body["selected_extra_ids"]),
				CustomerName:     strOrEmpty(body["customer_name"]),
				CustomerEmail:    strOrEmpty(body["customer_email"]),
				CustomerPhone:    strOrEmpty(body["customer_phone"]),
				CustomerTimeZone: firstNonEmpty(strOrEmpty(body["customer_timezone"]), "UTC"),
				IntakeFields:     intake,
				PaymentRef:       strOrEmpty(body["payment_ref"]),
				PassID:           strOrEmpty(body["pass_id"]),
			})
			if cErr != nil {
				if errors.Is(cErr, ErrBookingSlotConflict) {
					writeJSONError(w, http.StatusConflict, "SLOT_CONFLICT", cErr.Error(), nil)
					return true
				}
				writeDomainError(w, cErr)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"appointment": appt})
			return true
		}

	case "orders":
		if r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			tQty := make(map[string]int)
			if m, ok := body["tier_quantities"].(map[string]any); ok {
				for k, v := range m {
					n, _ := strconv.Atoi(fmt.Sprint(v))
					tQty[k] = n
				}
			}
			intake, _ := body["intake_fields"].(map[string]any)
			ord, tkts, oErr := p.ConfirmBookingTicketOrder(ctx, ConfirmTicketOrderInput{
				TenantID:       tid,
				HoldID:         strOrEmpty(body["hold_id"]),
				WaitlistToken:  strOrEmpty(body["waitlist_token"]),
				EventID:        strOrEmpty(body["event_id"]),
				OccurrenceKey:  strOrEmpty(body["occurrence_key"]),
				TierQuantities: tQty,
				SeatIDs:        anySliceToStrings(body["seat_ids"]),
				PromoCode:      strOrEmpty(body["promo_code"]),
				BuyerName:      strOrEmpty(body["buyer_name"]),
				BuyerEmail:     strOrEmpty(body["buyer_email"]),
				BuyerTimeZone:  firstNonEmpty(strOrEmpty(body["buyer_timezone"]), "UTC"),
				IntakeFields:   intake,
				PaymentRef:     strOrEmpty(body["payment_ref"]),
			})
			if oErr != nil {
				if errors.Is(oErr, ErrBookingSoldOut) || errors.Is(oErr, ErrBookingSlotConflict) {
					writeJSONError(w, http.StatusConflict, "SOLD_OUT_OR_CONFLICT", oErr.Error(), nil)
					return true
				}
				writeDomainError(w, oErr)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"order": ord, "tickets": tkts})
			return true
		}

	case "checkin":
		if r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			if len(sub) == 2 && sub[1] == "undo" {
				tkt, uErr := p.UndoBookingTicketCheckIn(ctx, pr, strOrEmpty(body["ticket_id"]))
				if uErr != nil {
					writeDomainError(w, uErr)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"status": "undone", "ticket": tkt})
				return true
			}
			tkt, cErr := p.CheckInBookingTicket(ctx, pr, strOrEmpty(body["token"]))
			if cErr != nil {
				if errors.Is(cErr, ErrBookingAlreadyCheckedIn) {
					writeJSON(w, http.StatusConflict, map[string]any{"status": "duplicate", "message": cErr.Error(), "ticket": tkt})
					return true
				}
				writeJSONError(w, http.StatusBadRequest, "INVALID_TICKET", cErr.Error(), nil)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"status": "valid", "ticket": tkt})
			return true
		}

	case "analytics":
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, p.ComputeBookingAnalytics(tid))
			return true
		}

	case "manifest.csv":
		if r.Method == http.MethodGet {
			raw, err := p.ExportBookingAttendeeManifestCSV(tid, r.URL.Query().Get("event_id"))
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="attendee-manifest.csv"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(raw)
			return true
		}
	}

	writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "booking API endpoint not found", nil)
	return true
}

func decodeJSONStruct(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	m, err := decodeJSONMap(w, r, maxBytes)
	if err != nil {
		return err
	}
	raw, err := jsonMarshalCompact(m)
	if err != nil {
		return err
	}
	return jsonUnmarshalBytes(raw, dst)
}

func jsonUnmarshalBytes(raw []byte, dst any) error {
	return json.Unmarshal(raw, dst)
}

// ---------------------------------------------------------------------------
// Admin HTML Studio Routes (/admin/booking*)
// ---------------------------------------------------------------------------

func (p *Panel) serveV12HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 || segs[0] != "booking" || p.cfg.DisableCMS {
		return false
	}
	if err := p.checkCapability(r.Context(), pr, "booking.studio", "booking", "edit_posts"); err != nil {
		writeDomainError(w, err)
		return true
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// Export CSV shortcut: GET /admin/booking/checkin/export.csv
	if len(segs) == 3 && segs[1] == "checkin" && segs[2] == "export.csv" && r.Method == http.MethodGet {
		raw, err := p.ExportBookingAttendeeManifestCSV(tid, r.URL.Query().Get("event_id"))
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="attendees.csv"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return true
	}

	// POST form actions across the Booking Studio
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		_ = r.ParseForm()
		action := strings.TrimSpace(r.FormValue("booking_action"))
		returnTo := firstNonEmpty(r.FormValue("return_to"), p.prefix+"/booking")
		if !strings.HasPrefix(returnTo, "/") || strings.HasPrefix(returnTo, "//") {
			returnTo = p.prefix + "/booking"
		}
		redir := func(msg, errMsg string) {
			u := returnTo
			sep := "?"
			if strings.Contains(u, "?") {
				sep = "&"
			}
			if msg != "" {
				u += sep + "flash=" + url.QueryEscape(msg)
			} else if errMsg != "" {
				u += sep + "error=" + url.QueryEscape(errMsg)
			}
			http.Redirect(w, r, u, http.StatusSeeOther)
		}

		switch action {
		case "save_service":
			dur, _ := strconv.Atoi(r.FormValue("duration_mins"))
			price, _ := strconv.ParseInt(r.FormValue("price_minor"), 10, 64)
			beforeB, _ := strconv.Atoi(r.FormValue("before_buffer_mins"))
			afterB, _ := strconv.Atoi(r.FormValue("after_buffer_mins"))
			maxGrp, _ := strconv.Atoi(r.FormValue("max_group_size"))
			_, err := p.SaveBookingService(ctx, pr, BookingService{
				ID:                   strings.TrimSpace(r.FormValue("id")),
				Slug:                 r.FormValue("slug"),
				Title:                r.FormValue("title"),
				Category:             r.FormValue("category"),
				Description:          r.FormValue("description"),
				DurationMins:         dur,
				PriceMinor:           price,
				DepositMode:          r.FormValue("deposit_mode"),
				Currency:             firstNonEmpty(r.FormValue("currency"), "USD"),
				BeforeBufferMins:     beforeB,
				AfterBufferMins:      afterB,
				MaxGroupSize:         max(maxGrp, 1),
				RequiredRoomType:     strings.TrimSpace(r.FormValue("required_room_type")),
				IntakeFieldGroupSlug: strings.TrimSpace(r.FormValue("intake_field_group_slug")),
				VirtualMeeting:       r.FormValue("virtual_meeting") == "1",
				Active:               true,
			})
			if err != nil {
				redir("", err.Error())
				return true
			}
			redir("Service saved.", "")
			return true

		case "save_provider":
			maxDay, _ := strconv.Atoi(r.FormValue("max_bookings_per_day"))
			shifts := make(map[string][]BookingShiftWindow)
			startClk := firstNonEmpty(r.FormValue("shift_start"), "09:00")
			endClk := firstNonEmpty(r.FormValue("shift_end"), "17:00")
			days := []string{"monday", "tuesday", "wednesday", "thursday", "friday"}
			if r.FormValue("copy_mon_fri") != "1" && r.FormValue("days_csv") != "" {
				days = strings.Split(r.FormValue("days_csv"), ",")
			}
			for _, d := range days {
				d = strings.ToLower(strings.TrimSpace(d))
				if d != "" {
					shifts[d] = []BookingShiftWindow{{StartClock: startClk, EndClock: endClk}}
				}
			}
			var holidays []string
			for _, h := range strings.Split(r.FormValue("holidays_csv"), ",") {
				if strings.TrimSpace(h) != "" {
					holidays = append(holidays, strings.TrimSpace(h))
				}
			}
			_, err := p.SaveBookingProvider(ctx, pr, BookingProvider{
				ID:                strings.TrimSpace(r.FormValue("id")),
				Name:              r.FormValue("name"),
				Email:             r.FormValue("email"),
				Role:              r.FormValue("role"),
				TimeZone:          firstNonEmpty(r.FormValue("timezone"), "UTC"),
				WeeklyShifts:      shifts,
				Holidays:          holidays,
				MaxBookingsPerDay: maxDay,
				Active:            true,
			})
			if err != nil {
				redir("", err.Error())
				return true
			}
			redir("Provider availability saved.", "")
			return true

		case "save_link":
			_, err := p.SaveBookingSchedulingLink(ctx, pr, BookingSchedulingLink{
				Handle:             r.FormValue("handle"),
				ServiceSlug:        r.FormValue("service_slug"),
				Title:              r.FormValue("title"),
				Mode:               firstNonEmpty(r.FormValue("mode"), "1_on_1"),
				RoundRobinStrategy: firstNonEmpty(r.FormValue("round_robin_strategy"), "least_recent"),
				PresentationMode:   firstNonEmpty(r.FormValue("presentation_mode"), "inline"),
				Active:             true,
			})
			if err != nil {
				redir("", err.Error())
				return true
			}
			redir("Scheduling link published.", "")
			return true

		case "save_event":
			durMins, _ := strconv.Atoi(firstNonEmpty(r.FormValue("duration_mins"), "120"))
			fireCap, _ := strconv.Atoi(r.FormValue("fire_code_capacity"))
			tierPrice, _ := strconv.ParseInt(r.FormValue("tier_price_minor"), 10, 64)
			tierCap, _ := strconv.Atoi(r.FormValue("tier_capacity"))
			var tiers []BookingTicketTier
			if strings.TrimSpace(r.FormValue("tier_name")) != "" {
				tiers = append(tiers, BookingTicketTier{
					ID:              Slugify(r.FormValue("tier_name")),
					Name:            strings.TrimSpace(r.FormValue("tier_name")),
					Kind:            firstNonEmpty(r.FormValue("tier_kind"), "ga"),
					PriceMinor:      tierPrice,
					Currency:        firstNonEmpty(r.FormValue("currency"), "USD"),
					Capacity:        tierCap,
					ReservedSeating: r.FormValue("reserved_seating") == "1",
				})
			}
			var exDates []string
			for _, ex := range strings.Split(r.FormValue("exdates_csv"), ",") {
				if strings.TrimSpace(ex) != "" {
					exDates = append(exDates, strings.TrimSpace(ex))
				}
			}
			_, err := p.SaveBookingEventSeries(ctx, pr, BookingEventSeries{
				ID:               strings.TrimSpace(r.FormValue("id")),
				Slug:             r.FormValue("slug"),
				Title:            r.FormValue("title"),
				Summary:          r.FormValue("summary"),
				Category:         r.FormValue("category"),
				Format:           firstNonEmpty(r.FormValue("format"), "in_person"),
				VenueID:          strings.TrimSpace(r.FormValue("venue_id")),
				OrganizerName:    r.FormValue("organizer_name"),
				OrganizerEmail:   r.FormValue("organizer_email"),
				FireCodeCapacity: fireCap,
				AllowRSVP:        r.FormValue("allow_rsvp") == "1",
				AllowWaitlist:    r.FormValue("allow_waitlist") == "1",
				TicketTiers:      tiers,
				Recurrence: BookingRecurrenceSpec{
					StartDate:  firstNonEmpty(r.FormValue("start_date"), time.Now().UTC().Format("2006-01-02")),
					StartClock: firstNonEmpty(r.FormValue("start_clock"), "18:00"),
					Duration:   time.Duration(max(durMins, 30)) * time.Minute,
					TimeZone:   firstNonEmpty(r.FormValue("timezone"), "UTC"),
					RRULE:      strings.TrimSpace(r.FormValue("rrule")),
					ExDates:    exDates,
				},
				Status: "published",
			})
			if err != nil {
				redir("", err.Error())
				return true
			}
			redir("Event series saved.", "")
			return true

		case "save_venue":
			capN, _ := strconv.Atoi(r.FormValue("capacity"))
			rowsN, _ := strconv.Atoi(firstNonEmpty(r.FormValue("seat_rows"), "2"))
			colsN, _ := strconv.Atoi(firstNonEmpty(r.FormValue("seat_cols"), "6"))
			var seats []BookingVenueSeat
			for rr := 0; rr < min(max(rowsN, 1), 10); rr++ {
				rowLetter := string(rune('A' + rr))
				for cc := 1; cc <= min(max(colsN, 1), 12); cc++ {
					id := fmt.Sprintf("%s-%d", rowLetter, cc)
					seats = append(seats, BookingVenueSeat{
						ID: id, Row: rowLetter, Label: id, Kind: "seat",
						X: 70 + (cc-1)*48, Y: 90 + rr*46, Accessible: rr == 0 && cc == 1,
					})
				}
			}
			_, err := p.SaveBookingVenue(ctx, pr, BookingVenue{
				Name:               r.FormValue("name"),
				Address:            r.FormValue("address"),
				TimeZone:           firstNonEmpty(r.FormValue("timezone"), "UTC"),
				Capacity:           max(capN, len(seats)),
				AccessibilityNotes: r.FormValue("accessibility_notes"),
				Seats:              seats,
			})
			if err != nil {
				redir("", err.Error())
				return true
			}
			redir("Venue & SVG seating map saved.", "")
			return true

		case "checkin_scan":
			tkt, err := p.CheckInBookingTicket(ctx, pr, r.FormValue("token"))
			if err != nil {
				redir("", err.Error())
				return true
			}
			redir("VALID CHECK-IN: "+tkt.AttendeeName+" ("+tkt.TierName+")", "")
			return true

		case "checkin_undo":
			tkt, err := p.UndoBookingTicketCheckIn(ctx, pr, r.FormValue("ticket_id"))
			if err != nil {
				redir("", err.Error())
				return true
			}
			redir("Reverted check-in for "+tkt.AttendeeName+".", "")
			return true

		case "cancel_appointment":
			_, refund, err := p.CancelBookingAppointment(ctx, r.FormValue("appointment_id"), time.Now().UTC())
			if err != nil {
				redir("", err.Error())
				return true
			}
			redir(fmt.Sprintf("Appointment cancelled (refund minor units: %d).", refund), "")
			return true

		case "reschedule_appointment":
			newStart, err := time.Parse(time.RFC3339, strings.TrimSpace(r.FormValue("new_start_utc")))
			if err != nil {
				redir("", "Valid RFC3339 new_start_utc required")
				return true
			}
			_, err = p.RescheduleBookingAppointment(ctx, r.FormValue("appointment_id"), newStart)
			if err != nil {
				redir("", err.Error())
				return true
			}
			redir("Appointment rescheduled.", "")
			return true
		}
	}

	subTab := "calendar"
	if len(segs) >= 2 {
		subTab = segs[1]
	}
	navKey := "booking:" + subTab
	pageTitle := "Bookings, Calendars & Events OS"
	switch subTab {
	case "availability":
		pageTitle = "Availability & Working Hours"
	case "services":
		pageTitle = "Services, Routing & Polls"
	case "events":
		pageTitle = "Events, Tickets & Venue Seating"
	case "checkin":
		pageTitle = "Live Door Check-In Desk"
	case "analytics":
		pageTitle = "Booking & Event Analytics"
	}

	layout := p.newV12LayoutContext(r, pr, navKey, pageTitle, csrfToken, flash, flashErr)
	body := p.renderV12StudioBody(r, tid, subTab, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(layout, body))
	return true
}

func (p *Panel) newV12LayoutContext(r *http.Request, pr *Principal, activeNav, title, csrfToken, flash, flashErr string) uiLayoutContext {
	tid := effectiveTenantID(pr, true)
	adminSnap := p.ResolveAdminBackofficeSnapshot(tid)
	return uiLayoutContext{
		BrandTitle:        firstNonEmpty(adminSnap.WhiteLabel.BrandTitle, p.cfg.BrandTitle),
		Prefix:            p.prefix,
		WhiteLabel:        adminSnap.WhiteLabel,
		AdminThemeVersion: adminSnap.VersionHash,
		BrandEmblemHTML:   p.RenderBrandEmblemHTML(tid, 20),
		UserPrefs:         p.GetScreenPreferences(pr),
		SiteURL:         firstNonEmpty(p.cfg.SiteURL, "/"),
		CurrentURL:      r.URL.RequestURI(),
		ActiveNav:       activeNav,
		PageTitle:       title,
		Principal:       pr,
		CSRFToken:       csrfToken,
		FlashMsg:        firstNonEmpty(flash, r.URL.Query().Get("flash")),
		FlashError:      firstNonEmpty(flashErr, r.URL.Query().Get("error")),
		EnableCMS:       !p.cfg.DisableCMS,
		PendingComments: p.countPendingCommentsForTenant(tid),
		Resources:       p.Resources(),
		ContentDefs:     p.ContentTypes(),
		Taxonomies:      p.Taxonomies(),
		OptionsPages:    p.OptionsPages(tid),
		CanEditPosts:    p.PrincipalHasCapability(pr, "edit_posts"),
		CanEditPages:    p.PrincipalHasCapability(pr, "edit_pages"),
		CanUploadFiles:  p.PrincipalHasCapability(pr, "upload_files"),
		CanManageCats:   p.PrincipalHasCapability(pr, "manage_categories"),
		CanModerateCmts: p.PrincipalHasCapability(pr, "moderate_comments"),
		CanThemeOpts:    p.PrincipalHasCapability(pr, "edit_theme_options"),
		CanListUsers:    p.PrincipalHasCapability(pr, "list_users"),
		CanCreateUsers:  p.PrincipalHasCapability(pr, "create_users"),
		CanManageOpts:   p.PrincipalHasCapability(pr, "manage_options"),
		CanTools:        p.PrincipalHasCapability(pr, "view_site_health"),
	}
}

func (p *Panel) renderV12StudioBody(r *http.Request, tid, subTab, csrfToken string) string {
	var b strings.Builder
	b.WriteString(`<div class="wrap rg-booking-studio" data-rg-booking-live="true">`)
	b.WriteString(`<div class="rg-booking-header"><div><h1 class="wp-heading-inline">Bookings, Appointments, Calendars &amp; Events OS</h1>`)
	b.WriteString(`<span class="rg-live-badge" role="status" aria-live="polite">Live SSE Sync Ready</span></div>`)
	fmt.Fprintf(&b, `<div class="rg-booking-quick-links"><a class="button" href="/events" target="_blank" rel="noopener">View Public Events Hub</a> <a class="button button-primary" href="%s/booking/checkin">Open Door Check-In</a></div></div>`,
		html.EscapeString(p.prefix))

	// Accessible Navigation Tab Bar (border pseudo-element indicator in CSS; forced-colors safe)
	tabs := [][3]string{
		{"calendar", "Calendar Workspace", p.prefix + "/booking"},
		{"availability", "Availability & Shifts", p.prefix + "/booking/availability"},
		{"services", "Services, Links & Polls", p.prefix + "/booking/services"},
		{"events", "Events, Tickets & Seating", p.prefix + "/booking/events"},
		{"checkin", "QR Check-In Desk", p.prefix + "/booking/checkin"},
		{"analytics", "Analytics & Heatmaps", p.prefix + "/booking/analytics"},
	}
	b.WriteString(`<nav class="nav-tab-wrapper wp-clearfix rg-booking-tabs" aria-label="Booking &amp; Events Studio Sections">`)
	for _, tb := range tabs {
		cls := "nav-tab"
		cur := ""
		if subTab == tb[0] {
			cls += " nav-tab-active"
			cur = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<a href="%s" class="%s"%s>%s</a>`, html.EscapeString(tb[2]), cls, cur, html.EscapeString(tb[1]))
	}
	b.WriteString(`</nav>`)

	switch subTab {
	case "availability":
		b.WriteString(p.renderV12AvailabilityTab(tid, csrfToken))
	case "services":
		b.WriteString(p.renderV12ServicesTab(tid, csrfToken))
	case "events":
		b.WriteString(p.renderV12EventsTab(tid, csrfToken))
	case "checkin":
		b.WriteString(p.renderV12CheckInTab(r, tid, csrfToken))
	case "analytics":
		b.WriteString(p.renderV12AnalyticsTab(tid))
	default:
		b.WriteString(p.renderV12CalendarWorkspaceTab(r, tid, csrfToken))
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (p *Panel) renderV12CalendarWorkspaceTab(r *http.Request, tid, csrfToken string) string {
	viewMode := firstNonEmpty(r.URL.Query().Get("view"), "week")
	statusFilter := r.URL.Query().Get("status")
	providerFilter := r.URL.Query().Get("provider_id")

	p.cms.mu.RLock()
	appts := make([]BookingAppointment, 0, len(p.cms.BookingAppointments))
	for _, a := range p.cms.BookingAppointments {
		if !v12TenantMatch(a.TenantID, tid) {
			continue
		}
		if statusFilter != "" && a.Status != statusFilter {
			continue
		}
		if providerFilter != "" && !slices.Contains(a.ProviderIDs, providerFilter) {
			continue
		}
		appts = append(appts, a)
	}
	orders := make([]BookingTicketOrder, 0, len(p.cms.BookingOrders))
	for _, o := range p.cms.BookingOrders {
		if v12TenantMatch(o.TenantID, tid) {
			orders = append(orders, o)
		}
	}
	p.cms.mu.RUnlock()
	sort.Slice(appts, func(i, j int) bool { return appts[i].StartUTC.Before(appts[j].StartUTC) })
	events := p.ListBookingEvents(tid)
	providers := p.ListBookingProviders(tid)

	var b strings.Builder
	b.WriteString(`<section class="rg-card rg-calendar-workspace">`)
	b.WriteString(`<div class="rg-calendar-toolbar"><div class="rg-view-pills" role="group" aria-label="Calendar View Switcher">`)
	for _, vm := range [][2]string{{"month", "Month"}, {"week", "Week Time-Grid"}, {"day", "Day Staff & Room Gantt"}, {"agenda", "Agenda List"}, {"table", "Bookings & Orders Table"}} {
		cls := "button"
		if viewMode == vm[0] {
			cls = "button button-primary"
		}
		fmt.Fprintf(&b, `<a class="%s" href="%s/booking?view=%s">%s</a> `, cls, html.EscapeString(p.prefix), vm[0], vm[1])
	}
	b.WriteString(`</div>`)
	fmt.Fprintf(&b, `<form method="get" action="%s/booking" class="rg-filter-pills"><input type="hidden" name="view" value="%s">`, html.EscapeString(p.prefix), html.EscapeString(viewMode))
	b.WriteString(`<label class="screen-reader-text" for="rg-flt-status">Status</label><select id="rg-flt-status" name="status"><option value="">All Statuses</option><option value="confirmed">Confirmed</option><option value="cancelled">Cancelled</option></select> `)
	b.WriteString(`<button type="submit" class="button">Filter</button> `)
	b.WriteString(`<button type="button" class="button button-primary" data-rg-open-dialog="rg-quick-service-modal">+ Quick Service</button></form></div>`)

	switch viewMode {
	case "day":
		b.WriteString(`<h2>Day Staff &amp; Room Resource Gantt Timeline</h2><div class="rg-gantt-table-wrap"><table class="widefat striped rg-gantt-table"><thead><tr><th scope="col">Staff / Provider</th><th scope="col">TimeZone</th><th scope="col">Scheduled Blocks (UTC)</th></tr></thead><tbody>`)
		if len(providers) == 0 {
			b.WriteString(`<tr><td colspan="3">No providers configured yet. Add providers under Availability &amp; Shifts.</td></tr>`)
		}
		for _, pv := range providers {
			fmt.Fprintf(&b, `<tr><td><strong>%s</strong></td><td><code>%s</code></td><td>`, html.EscapeString(pv.Name), html.EscapeString(pv.TimeZone))
			cnt := 0
			for _, a := range appts {
				if slices.Contains(a.ProviderIDs, pv.ID) && a.Status != "cancelled" {
					cnt++
					fmt.Fprintf(&b, `<span class="rg-slot-chip">%s–%s · %s (%s)</span> `,
						a.StartUTC.UTC().Format("Jan 2 15:04"), a.EndUTC.UTC().Format("15:04"), html.EscapeString(a.ServiceTitle), html.EscapeString(a.CustomerName))
				}
			}
			if cnt == 0 {
				b.WriteString(`<span class="description">Available — 0 bookings</span>`)
			}
			b.WriteString(`</td></tr>`)
		}
		b.WriteString(`</tbody></table></div>`)

	case "month", "week", "agenda":
		fmt.Fprintf(&b, `<h2>%s Overview (%d Appointment(s), %d Event Series)</h2>`, html.EscapeString(strings.Title(viewMode)), len(appts), len(events))
		b.WriteString(`<div class="rg-calendar-grid" role="list">`)
		for _, ev := range events {
			rruleDesc := DescribeBookingRRULE(ev.Recurrence.RRULE, ev.Recurrence.ExDates)
			fmt.Fprintf(&b, `<article class="rg-cal-card is-event" role="listitem"><span class="rg-badge rg-badge-info">Event · %s</span><h3>%s</h3><p>%s · <code>%s</code></p><p class="description">%s</p></article>`,
				html.EscapeString(ev.Format), html.EscapeString(ev.Title), html.EscapeString(ev.Recurrence.StartDate+" "+ev.Recurrence.StartClock), html.EscapeString(ev.Recurrence.TimeZone), html.EscapeString(rruleDesc))
		}
		for _, a := range appts {
			fmt.Fprintf(&b, `<article class="rg-cal-card" role="listitem"><span class="rg-badge">%s</span><h3>%s — %s</h3><p>%s UTC (<code>%s</code>)</p>`,
				html.EscapeString(a.Status), html.EscapeString(a.ServiceTitle), html.EscapeString(a.CustomerName),
				a.StartUTC.UTC().Format("2006-01-02 15:04"), html.EscapeString(a.Reference))
			if a.Status != "cancelled" {
				fmt.Fprintf(&b, `<div class="rg-inline-actions"><form method="post" action="%s/booking" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="cancel_appointment"><input type="hidden" name="appointment_id" value="%s"><button type="submit" class="button button-small">Cancel</button></form></div>`,
					html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(a.ID))
			}
			b.WriteString(`</article>`)
		}
		if len(events) == 0 && len(appts) == 0 {
			b.WriteString(`<p class="description">No appointments or events in the selected window yet.</p>`)
		}
		b.WriteString(`</div>`)

	default: // table
		b.WriteString(`<h2>Appointments &amp; Ticket Orders Ledger</h2><table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col">Ref</th><th scope="col">Type / Item</th><th scope="col">Customer</th><th scope="col">Start / Occurrence</th><th scope="col">Amount</th><th scope="col">Status</th><th scope="col">Actions</th></tr></thead><tbody>`)
		for _, a := range appts {
			fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td>Appointment: %s</td><td>%s (%s)</td><td>%s</td><td>%d %s</td><td>%s</td><td>`,
				html.EscapeString(a.Reference), html.EscapeString(a.ServiceTitle), html.EscapeString(a.CustomerName), html.EscapeString(a.CustomerEmail),
				a.StartUTC.UTC().Format("2006-01-02 15:04 UTC"), a.PaidMinor, html.EscapeString(a.Currency), html.EscapeString(a.Status))
			if a.Status != "cancelled" {
				fmt.Fprintf(&b, `<form method="post" action="%s/booking" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="cancel_appointment"><input type="hidden" name="appointment_id" value="%s"><input type="hidden" name="return_to" value="%s/booking?view=table"><button type="submit" class="button button-small">Cancel</button></form>`,
					html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(a.ID), html.EscapeString(p.prefix))
			}
			b.WriteString(`</td></tr>`)
		}
		for _, o := range orders {
			fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td>Event Order: %s</td><td>%s (%s)</td><td>%s</td><td>%d %s</td><td>%s</td><td><a class="button button-small" href="/portal/%s">Portal</a></td></tr>`,
				html.EscapeString(o.Reference), html.EscapeString(o.EventTitle), html.EscapeString(o.BuyerName), html.EscapeString(o.BuyerEmail),
				html.EscapeString(o.OccurrenceKey), o.PaidMinor, html.EscapeString(o.Currency), html.EscapeString(o.Status), html.EscapeString(o.PortalToken))
		}
		b.WriteString(`</tbody></table>`)
	}

	// Native Modal <dialog> for Quick Service Creation (modern-web-guidance compliant: no role="dialog", no aria-modal)
	fmt.Fprintf(&b, `<dialog id="rg-quick-service-modal" closedby="any" aria-labelledby="rg-qs-title" class="rg-modal-dialog"><form method="post" action="%s/booking"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="save_service"><h2 id="rg-qs-title">Create Bookable Service</h2>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<p><label for="qs-title">Service Title</label><input id="qs-title" name="title" type="text" class="regular-text" required></p>`)
	b.WriteString(`<p><label for="qs-dur">Duration (mins)</label><input id="qs-dur" name="duration_mins" type="number" value="30" min="5" max="480"></p>`)
	b.WriteString(`<p><label for="qs-price">Price (minor units, e.g. cents)</label><input id="qs-price" name="price_minor" type="number" value="0" min="0"></p>`)
	b.WriteString(`<div class="rg-dialog-footer"><button type="submit" class="button button-primary">Save Service</button> <button type="button" class="button" data-rg-close-dialog="rg-quick-service-modal">Cancel</button></div></form></dialog>`)
	b.WriteString(`</section>`)
	return b.String()
}

func (p *Panel) renderV12AvailabilityTab(tid, csrfToken string) string {
	providers := p.ListBookingProviders(tid)
	var b strings.Builder
	b.WriteString(`<div class="rg-grid-2col"><section class="rg-card"><h2>Visual Weekly Availability &amp; Burnout Caps</h2>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/booking/availability"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="save_provider"><input type="hidden" name="return_to" value="%s/booking/availability">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(p.prefix))
	b.WriteString(`<p><label for="pv-name">Provider / Host Name</label><input id="pv-name" name="name" type="text" class="regular-text" required placeholder="Dr. Maya Lin"></p>`)
	b.WriteString(`<p><label for="pv-email">Email</label><input id="pv-email" name="email" type="email" class="regular-text" required placeholder="maya@example.org"></p>`)
	b.WriteString(`<p><label for="pv-tz">Authoritative IANA TimeZone</label><input id="pv-tz" name="timezone" type="text" class="regular-text" value="America/New_York" required></p>`)
	b.WriteString(`<div class="rg-shift-row"><div><label for="pv-start">Shift Start</label><input id="pv-start" name="shift_start" type="time" value="09:00"></div><div><label for="pv-end">Shift End</label><input id="pv-end" name="shift_end" type="time" value="17:00"></div></div>`)
	b.WriteString(`<p><label><input type="checkbox" name="copy_mon_fri" value="1" checked> Copy Monday Shift Across Weekdays (Mon–Fri)</label></p>`)
	b.WriteString(`<p><label for="pv-cap">Anti-Burnout Max Bookings / Day (0 = unlimited)</label><input id="pv-cap" name="max_bookings_per_day" type="number" value="8" min="0"></p>`)
	b.WriteString(`<p><label for="pv-hol">Holiday / Blackout Dates (YYYY-MM-DD, comma-separated)</label><input id="pv-hol" name="holidays_csv" type="text" class="regular-text" placeholder="2026-12-25, 2027-01-01"></p>`)
	b.WriteString(`<p><button type="submit" class="button button-primary">Save Provider Schedule</button></p></form></section>`)

	b.WriteString(`<section class="rg-card"><h2>Configured Providers, Portal &amp; Webcal Feeds</h2><table class="widefat striped"><thead><tr><th scope="col">Provider</th><th scope="col">TimeZone</th><th scope="col">Daily Cap</th><th scope="col">Links</th></tr></thead><tbody>`)
	for _, pv := range providers {
		feedTok, _ := p.SignBookingToken(BookingSignedTokenClaims{Kind: "feed", SubjectID: pv.ID, TenantID: pv.TenantID, Nonce: pv.FeedSecretNonce})
		fmt.Fprintf(&b, `<tr><td><strong>%s</strong><br><span class="description">%s</span></td><td><code>%s</code></td><td>%d</td><td><a class="button button-small" href="/provider/%s" target="_blank" rel="noopener">Staff Portal</a> <a class="button button-small" href="/cal/%s.ics">Webcal .ics</a></td></tr>`,
			html.EscapeString(pv.Name), html.EscapeString(pv.Email), html.EscapeString(pv.TimeZone), pv.MaxBookingsPerDay,
			html.EscapeString(pv.PortalToken), html.EscapeString(feedTok))
	}
	if len(providers) == 0 {
		b.WriteString(`<tr><td colspan="4">No providers configured yet.</td></tr>`)
	}
	b.WriteString(`</tbody></table></section></div>`)
	return b.String()
}

func (p *Panel) renderV12ServicesTab(tid, csrfToken string) string {
	svcs := p.ListBookingServices(tid)
	p.cms.mu.RLock()
	links := make([]BookingSchedulingLink, 0, len(p.cms.BookingLinks))
	for _, l := range p.cms.BookingLinks {
		if v12TenantMatch(l.TenantID, tid) {
			links = append(links, l)
		}
	}
	p.cms.mu.RUnlock()

	var b strings.Builder
	b.WriteString(`<div class="rg-grid-2col"><section class="rg-card"><h2>Service &amp; Multi-Resource Studio</h2>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/booking/services"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="save_service"><input type="hidden" name="return_to" value="%s/booking/services">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(p.prefix))
	b.WriteString(`<p><label for="sv-title">Title</label><input id="sv-title" name="title" type="text" class="regular-text" required placeholder="Executive Architecture Consultation"></p>`)
	b.WriteString(`<p><label for="sv-dur">Duration (mins)</label><input id="sv-dur" name="duration_mins" type="number" value="45" min="5"></p>`)
	b.WriteString(`<p><label for="sv-prc">Price (minor units)</label><input id="sv-prc" name="price_minor" type="number" value="15000" min="0"></p>`)
	b.WriteString(`<p><label for="sv-dep">Payment / Deposit Mode</label><select id="sv-dep" name="deposit_mode"><option value="full">Full Prepayment</option><option value="percent">Deposit Percentage</option><option value="fixed">Fixed Deposit</option><option value="onsite">Pay On-Site</option><option value="none">Free</option></select></p>`)
	b.WriteString(`<p><label for="sv-room">Conjunctive Room Type (optional)</label><input id="sv-room" name="required_room_type" type="text" class="regular-text" placeholder="exam_room"></p>`)
	b.WriteString(`<p><label for="sv-fg">V7 Custom Intake Field Group Slug (optional)</label><input id="sv-fg" name="intake_field_group_slug" type="text" class="regular-text" placeholder="patient-intake"></p>`)
	b.WriteString(`<p><label><input type="checkbox" name="virtual_meeting" value="1" checked> Auto-Provision Signed WebRTC Virtual Room</label></p>`)
	b.WriteString(`<p><button type="submit" class="button button-primary">Save Service</button></p></form></section>`)

	b.WriteString(`<section class="rg-card"><h2>Calendly++ Scheduling Links (/@handle)</h2>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/booking/services"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="save_link"><input type="hidden" name="return_to" value="%s/booking/services">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(p.prefix))
	b.WriteString(`<p><label for="lk-handle">Public Handle</label><input id="lk-handle" name="handle" type="text" class="regular-text" required placeholder="clinic-team"></p>`)
	b.WriteString(`<p><label for="lk-title">Link Headline</label><input id="lk-title" name="title" type="text" class="regular-text" required placeholder="Book with Our Specialist Team"></p>`)
	b.WriteString(`<p><label for="lk-mode">Scheduling Mode</label><select id="lk-mode" name="mode"><option value="1_on_1">1-on-1</option><option value="round_robin">Smart Round-Robin</option><option value="collective">Collective (All Co-Hosts Free)</option><option value="group">Group Class / Seated Slot</option></select></p>`)
	b.WriteString(`<p><label for="lk-pres">Embed Mode</label><select id="lk-pres" name="presentation_mode"><option value="inline">Inline Calendar</option><option value="modal">Popup Modal (&lt;dialog&gt;)</option><option value="fab">Floating Action Button</option></select></p>`)
	b.WriteString(`<p><button type="submit" class="button button-primary">Publish Scheduling Link</button></p></form>`)

	b.WriteString(`<h3>Published Services &amp; Links</h3><ul>`)
	for _, s := range svcs {
		fmt.Fprintf(&b, `<li><strong>%s</strong> (<code>%s</code>) — %d mins · %d %s</li>`,
			html.EscapeString(s.Title), html.EscapeString(s.Slug), s.DurationMins, s.PriceMinor, html.EscapeString(s.Currency))
	}
	for _, l := range links {
		fmt.Fprintf(&b, `<li><a href="/@%s" target="_blank" rel="noopener"><code>/@%s</code></a> — %s (%s)</li>`,
			html.EscapeString(l.Handle), html.EscapeString(l.Handle), html.EscapeString(l.Title), html.EscapeString(l.Mode))
	}
	b.WriteString(`</ul></section></div>`)
	return b.String()
}

func (p *Panel) renderV12EventsTab(tid, csrfToken string) string {
	events := p.ListBookingEvents(tid)
	p.cms.mu.RLock()
	venues := make([]BookingVenue, 0, len(p.cms.BookingVenues))
	for _, v := range p.cms.BookingVenues {
		if v12TenantMatch(v.TenantID, tid) {
			venues = append(venues, v)
		}
	}
	p.cms.mu.RUnlock()

	var b strings.Builder
	b.WriteString(`<div class="rg-grid-2col"><section class="rg-card"><h2>Events Calendar Pro++ Series &amp; Ticket Studio</h2>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/booking/events"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="save_event"><input type="hidden" name="return_to" value="%s/booking/events">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(p.prefix))
	b.WriteString(`<p><label for="ev-title">Event Title</label><input id="ev-title" name="title" type="text" class="regular-text" required placeholder="RawGo Systems Summit"></p>`)
	b.WriteString(`<p><label for="ev-fmt">Format</label><select id="ev-fmt" name="format"><option value="in_person">In-Person</option><option value="hybrid">Hybrid (Venue + WebRTC)</option><option value="virtual">Virtual</option></select></p>`)
	b.WriteString(`<p><label for="ev-ven">Venue</label><select id="ev-ven" name="venue_id"><option value="">— Optional Venue —</option>`)
	for _, v := range venues {
		fmt.Fprintf(&b, `<option value="%s">%s (%d seats)</option>`, html.EscapeString(v.ID), html.EscapeString(v.Name), len(v.Seats))
	}
	b.WriteString(`</select></p>`)
	b.WriteString(`<div class="rg-shift-row"><div><label for="ev-dt">Start Date</label><input id="ev-dt" name="start_date" type="date" value="2026-12-10" required></div><div><label for="ev-tm">Start Clock</label><input id="ev-tm" name="start_clock" type="time" value="18:00" required></div></div>`)
	b.WriteString(`<p><label for="ev-tz">Authoritative TimeZone</label><input id="ev-tz" name="timezone" type="text" class="regular-text" value="America/New_York" required></p>`)
	b.WriteString(`<p><label for="ev-rr">RFC 5545 RRULE (optional — zero DB row bloat)</label><input id="ev-rr" name="rrule" type="text" class="regular-text" placeholder="FREQ=MONTHLY;BYDAY=2TU;COUNT=12"></p>`)
	b.WriteString(`<p><label for="ev-ex">EXDATE Exclusions (comma-separated YYYY-MM-DD)</label><input id="ev-ex" name="exdates_csv" type="text" class="regular-text" placeholder="2026-12-25"></p>`)
	b.WriteString(`<p><label for="ev-fc">Shared Venue Fire-Code Capacity</label><input id="ev-fc" name="fire_code_capacity" type="number" value="200" min="0"></p>`)
	b.WriteString(`<p><label for="ev-tn">Primary Ticket Tier Name</label><input id="ev-tn" name="tier_name" type="text" class="regular-text" value="General Admission"></p>`)
	b.WriteString(`<div class="rg-shift-row"><div><label for="ev-tp">Tier Price (minor)</label><input id="ev-tp" name="tier_price_minor" type="number" value="4900" min="0"></div><div><label for="ev-tc">Tier Cap</label><input id="ev-tc" name="tier_capacity" type="number" value="100" min="1"></div></div>`)
	b.WriteString(`<p><label><input type="checkbox" name="allow_rsvp" value="1" checked> Enable Free RSVPs</label> &nbsp; <label><input type="checkbox" name="allow_waitlist" value="1" checked> Enable Automated Priority Waitlist</label> &nbsp; <label><input type="checkbox" name="reserved_seating" value="1"> Require SVG Reserved Seat</label></p>`)
	b.WriteString(`<p><button type="submit" class="button button-primary">Publish Event Series</button></p></form></section>`)

	b.WriteString(`<section class="rg-card"><h2>Interactive SVG Venue Seating Builder</h2>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/booking/events"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="save_venue"><input type="hidden" name="return_to" value="%s/booking/events">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(p.prefix))
	b.WriteString(`<p><label for="vn-name">Venue Name</label><input id="vn-name" name="name" type="text" class="regular-text" required placeholder="Symphony Hall"></p>`)
	b.WriteString(`<p><label for="vn-addr">Street Address</label><input id="vn-addr" name="address" type="text" class="regular-text" placeholder="301 Massachusetts Ave, Boston"></p>`)
	b.WriteString(`<div class="rg-shift-row"><div><label for="vn-r">Rows</label><input id="vn-r" name="seat_rows" type="number" value="3" min="1" max="10"></div><div><label for="vn-c">Seats / Row</label><input id="vn-c" name="seat_cols" type="number" value="8" min="1" max="12"></div></div>`)
	b.WriteString(`<p><button type="submit" class="button">Generate SVG Venue Map</button></p></form>`)

	b.WriteString(`<h3>Published Event Series &amp; Recurrence Summary</h3><table class="widefat striped"><thead><tr><th scope="col">Event</th><th scope="col">Schedule &amp; Human RRULE</th><th scope="col">Public Page</th></tr></thead><tbody>`)
	for _, ev := range events {
		fmt.Fprintf(&b, `<tr><td><strong>%s</strong></td><td>%s</td><td><a class="button button-small" href="/events/%s" target="_blank" rel="noopener">/events/%s</a></td></tr>`,
			html.EscapeString(ev.Title), html.EscapeString(DescribeBookingRRULE(ev.Recurrence.RRULE, ev.Recurrence.ExDates)),
			html.EscapeString(ev.Slug), html.EscapeString(ev.Slug))
	}
	if len(events) == 0 {
		b.WriteString(`<tr><td colspan="3">No event series created yet.</td></tr>`)
	}
	b.WriteString(`</tbody></table></section></div>`)
	return b.String()
}

func (p *Panel) renderV12CheckInTab(r *http.Request, tid, csrfToken string) string {
	eventFilter := strings.TrimSpace(r.URL.Query().Get("event_id"))
	searchQ := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	p.cms.mu.RLock()
	var tickets []BookingIssuedTicket
	checkedCount := 0
	for _, t := range p.cms.BookingTickets {
		if !v12TenantMatch(t.TenantID, tid) || t.Status == "voided" {
			continue
		}
		if eventFilter != "" && t.EventID != eventFilter {
			continue
		}
		if t.CheckedIn {
			checkedCount++
		}
		if searchQ != "" && !strings.Contains(strings.ToLower(t.AttendeeName), searchQ) &&
			!strings.Contains(strings.ToLower(t.AttendeeEmail), searchQ) &&
			!strings.Contains(strings.ToLower(t.VerificationCode), searchQ) {
			continue
		}
		tickets = append(tickets, t)
	}
	p.cms.mu.RUnlock()
	sort.Slice(tickets, func(i, j int) bool { return tickets[i].ID < tickets[j].ID })
	totalValid := max(len(tickets), 1)

	var b strings.Builder
	b.WriteString(`<section class="rg-card rg-checkin-desk"><h2>Live Door QR Check-In Desk (Anti-Passback Enforced)</h2>`)
	b.WriteString(`<div class="rg-checkin-progress-bar"><label for="rg-chk-prog">Live Attendance Progress</label> `)
	fmt.Fprintf(&b, `<progress id="rg-chk-prog" value="%d" max="%d"></progress> <span><strong>%d</strong> / %d checked in</span></div>`,
		checkedCount, totalValid, checkedCount, len(tickets))

	fmt.Fprintf(&b, `<form method="post" action="%s/booking/checkin" class="rg-checkin-scanner-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="checkin_scan"><input type="hidden" name="return_to" value="%s/booking/checkin">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(p.prefix))
	b.WriteString(`<label for="rg-qr-input">Scan Signed QR Token or Enter Verification Code</label><div class="rg-scanner-row"><input id="rg-qr-input" name="token" type="text" class="regular-text" autofocus required placeholder="Paste QR token or 8-char code..."> <button type="submit" class="button button-primary button-hero">Verify &amp; Check In</button> `)
	fmt.Fprintf(&b, `<a class="button button-hero" href="%s/booking/checkin/export.csv">Export OWASP-Safe CSV</a></div></form>`, html.EscapeString(p.prefix))

	b.WriteString(`<table class="wp-list-table widefat striped"><thead><tr><th scope="col">Code</th><th scope="col">Attendee</th><th scope="col">Tier / Seat</th><th scope="col">Status</th><th scope="col">Action</th></tr></thead><tbody>`)
	for _, t := range tickets {
		badge := `<span class="rg-badge">Valid — Awaiting Scan</span>`
		if t.CheckedIn {
			badge = `<span class="rg-badge rg-badge-success">Checked In</span>`
		}
		fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td><strong>%s</strong><br><span class="description">%s</span></td><td>%s %s</td><td>%s</td><td>`,
			html.EscapeString(t.VerificationCode), html.EscapeString(t.AttendeeName), html.EscapeString(t.AttendeeEmail),
			html.EscapeString(t.TierName), html.EscapeString(t.SeatID), badge)
		if t.CheckedIn {
			fmt.Fprintf(&b, `<form method="post" action="%s/booking/checkin" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="checkin_undo"><input type="hidden" name="ticket_id" value="%s"><input type="hidden" name="return_to" value="%s/booking/checkin"><button type="submit" class="button button-small">Undo Check-In</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(t.ID), html.EscapeString(p.prefix))
		} else {
			fmt.Fprintf(&b, `<form method="post" action="%s/booking/checkin" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="booking_action" value="checkin_scan"><input type="hidden" name="token" value="%s"><input type="hidden" name="return_to" value="%s/booking/checkin"><button type="submit" class="button button-small button-primary">Check In</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(t.VerificationCode), html.EscapeString(p.prefix))
		}
		b.WriteString(`</td></tr>`)
	}
	if len(tickets) == 0 {
		b.WriteString(`<tr><td colspan="5">No issued tickets match the current filter.</td></tr>`)
	}
	b.WriteString(`</tbody></table></section>`)
	return b.String()
}

func (p *Panel) renderV12AnalyticsTab(tid string) string {
	stats := p.ComputeBookingAnalytics(tid)
	var b strings.Builder
	b.WriteString(`<section class="rg-card"><h2>Booking Conversion, Utilization &amp; Peak-Hours Telemetry</h2>`)
	b.WriteString(`<div class="rg-kpi-strip">`)
	fmt.Fprintf(&b, `<div class="rg-kpi-box"><span class="rg-kpi-label">Confirmed Appointments</span><strong class="rg-kpi-val">%d</strong><span class="description">Cancel/No-Show: %.1f%%</span></div>`, stats.ConfirmedCount, stats.CancellationRatePct)
	fmt.Fprintf(&b, `<div class="rg-kpi-box"><span class="rg-kpi-label">Tickets Checked In</span><strong class="rg-kpi-val">%d / %d</strong><span class="description">%d orders</span></div>`, stats.TicketsCheckedIn, stats.TicketsIssuedCount, stats.TicketOrdersCount)
	fmt.Fprintf(&b, `<div class="rg-kpi-box"><span class="rg-kpi-label">Waitlist Claimed</span><strong class="rg-kpi-val">%d / %d</strong><span class="description">Automated priority holds</span></div>`, stats.WaitlistClaimed, stats.WaitlistTotal)
	fmt.Fprintf(&b, `<div class="rg-kpi-box"><span class="rg-kpi-label">Net Revenue (Minor)</span><strong class="rg-kpi-val">%d</strong><span class="description">Net of tiered refunds</span></div>`, stats.NetRevenueMinor)
	b.WriteString(`</div><h3>7&times;24 Peak Booking Hours Heatmap (Pure SVG)</h3>`)
	b.WriteString(RenderBookingPeakHeatmapSVG(stats.PeakHours7x24))
	b.WriteString(`</section>`)
	return b.String()
}

// registerV12BookingBlocks registers V6 Block Studio blocks and Dashboard KPI widgets for Booking & Events OS.
func (p *Panel) registerV12BookingBlocks() {
	blockDefs := [][2]string{
		{"booking_wizard", "Booking Wizard (3-Step Progressive Scheduler)"},
		{"scheduling_card", "Scheduling Link Card (/@handle)"},
		{"events_calendar", "Events Calendar Hub (Multi-View)"},
		{"event_tickets", "Event Tickets & SVG Seating"},
		{"meeting_poll", "Group Meeting Poll (Find a Time)"},
	}
	for _, def := range blockDefs {
		blkType, blkLabel := def[0], def[1]
		_ = p.RegisterCustomBlock(CustomBlockSpec{
			Type:  blkType,
			Label: blkLabel,
			Render: func(_ context.Context, blk ContentBlock) (string, error) {
				return p.renderV12BlockHTML(blkType, blk), nil
			},
		})
	}

	p.RegisterWidget(WidgetSpec{
		ID:    "booking_events_kpi",
		Title: "Bookings & Events OS",
		Order: 35,
		Resolve: func(_ context.Context, pnl *Panel, pr *Principal) (WidgetData, error) {
			tid := effectiveTenantID(pr, true)
			st := pnl.ComputeBookingAnalytics(tid)
			evCount := len(pnl.ListBookingEvents(tid))
			return WidgetData{
				ID:       "booking_events_kpi",
				Title:    "Bookings & Events",
				Kind:     "kpi",
				Value:    strconv.Itoa(st.ConfirmedCount + st.TicketsIssuedCount),
				Delta:    fmt.Sprintf("%d appts · %d tickets · %d events", st.ConfirmedCount, st.TicketsIssuedCount, evCount),
				Tone:     "success",
				Subtitle: "Zero-conflict holds & QR check-in",
			}, nil
		},
	})
}

func (p *Panel) renderV12BlockHTML(blkType string, blk ContentBlock) string {
	attr := func(k string) string {
		if blk.Attrs != nil {
			return strings.TrimSpace(blk.Attrs[k])
		}
		return ""
	}
	switch blkType {
	case "booking_wizard":
		handle := firstNonEmpty(attr("handle"), Slugify(blk.Text), "schedule")
		svc := attr("service_slug")
		href := "/@" + handle
		if svc != "" {
			href += "/" + svc
		}
		mode := firstNonEmpty(attr("presentation"), "inline")
		if mode == "modal" {
			dlgID := "rg-bw-dlg-" + Slugify(handle)
			return fmt.Sprintf(`<section class="rg-public-booking-block"><button type="button" class="wp-site-btn" data-rg-open-booking-modal="%s">%s</button><dialog id="%s" closedby="any" data-rg-booking-dialog="true" aria-label="%s" class="rg-public-dialog"><p>Select a service and time in your local IANA timezone:</p><p><a class="wp-site-btn" href="%s">Continue to Interactive Scheduler &rarr;</a></p></dialog></section>`,
				html.EscapeString(dlgID), html.EscapeString(firstNonEmpty(blk.Text, "Book an Appointment")),
				html.EscapeString(dlgID), html.EscapeString(firstNonEmpty(blk.Text, "Book an Appointment")), html.EscapeString(href))
		}
		if mode == "fab" {
			return fmt.Sprintf(`<div class="rg-booking-fab-wrap"><a class="wp-site-btn rg-booking-fab" href="%s">%s</a></div>`,
				html.EscapeString(href), html.EscapeString(firstNonEmpty(blk.Text, "Book Now")))
		}
		return fmt.Sprintf(`<section class="rg-public-booking-block"><h3>%s</h3><p><a class="wp-site-btn" href="%s">Choose Date &amp; Time &rarr;</a></p></section>`,
			html.EscapeString(firstNonEmpty(blk.Text, "Schedule an Appointment")), html.EscapeString(href))

	case "scheduling_card":
		handle := firstNonEmpty(attr("handle"), Slugify(blk.Text), "team")
		return fmt.Sprintf(`<article class="rg-public-booking-card"><h3>%s</h3><p>%s</p><p><a class="wp-site-btn" href="/@%s">Schedule /@%s</a></p></article>`,
			html.EscapeString(firstNonEmpty(blk.Text, "Book 1-on-1 or Team Time")), html.EscapeString(blk.Caption),
			html.EscapeString(handle), html.EscapeString(handle))

	case "events_calendar":
		return p.renderPublicEventsBlockSummaryHTML("")

	case "event_tickets":
		slug := firstNonEmpty(attr("event_slug"), Slugify(blk.Text))
		return fmt.Sprintf(`<section class="rg-public-booking-block"><h3>%s</h3><p><a class="wp-site-btn" href="/events/%s">Select Tickets &amp; Seats &rarr;</a></p></section>`,
			html.EscapeString(firstNonEmpty(blk.Text, "Event Registration & Tickets")), html.EscapeString(slug))

	case "meeting_poll":
		slug := firstNonEmpty(attr("poll_slug"), Slugify(blk.Text))
		return fmt.Sprintf(`<section class="rg-public-booking-block"><h3>%s</h3><p><a class="wp-site-btn" href="/polls/%s">Vote on Candidate Times &rarr;</a></p></section>`,
			html.EscapeString(firstNonEmpty(blk.Text, "Group Meeting Poll")), html.EscapeString(slug))
	}
	return ""
}
