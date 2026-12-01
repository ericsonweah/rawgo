// Package admin — V12 Public Booking Wizards, Events Calendar Pro++ Hub, Portals, .ics Feeds & CalDAV.
//
// Mounted automatically inside PublicSiteHandler with V10 Surrogate-Key Edge Caching on anonymous public
// calendar/event pages and strict X-RawGo-Edge-Cache-Control: bypass on holds, checkouts, and magic portals.
package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func v12PublicClientIP(r *http.Request) string {
	if r == nil {
		return "anon"
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		return host
	}
	if strings.TrimSpace(r.RemoteAddr) != "" {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return "anon"
}

func v12HoneypotFieldHTML(idSuffix string) string {
	esc := html.EscapeString(idSuffix)
	return `<div class="screen-reader-text" aria-hidden="true"><label for="hp-` + esc + `">Leave blank</label><input id="hp-` + esc + `" type="text" name="_hp_website_url" tabindex="-1" autocomplete="off"></div>`
}

func (p *Panel) v12CheckPublicFormAbuse(w http.ResponseWriter, r *http.Request, tid, scope string) bool {
	if strings.TrimSpace(r.FormValue("_hp_website_url")) != "" {
		http.Error(w, "spam submission rejected", http.StatusUnprocessableEntity)
		return false
	}
	if p.formLimiter != nil && !p.formLimiter.allow("v12pub:"+tid+":"+scope+":"+v12PublicClientIP(r), 30, time.Now().UTC()) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return false
	}
	return true
}

func (p *Panel) renderPublicEventsBlockSummaryHTML(tid string) string {
	events := p.ListBookingEvents(tid)
	var b strings.Builder
	b.WriteString(`<section class="rg-public-events-widget"><h3>Upcoming Events</h3><ul>`)
	shown := 0
	for _, ev := range events {
		if ev.Status != "published" {
			continue
		}
		shown++
		fmt.Fprintf(&b, `<li><a href="/events/%s"><strong>%s</strong></a> — %s (<code>%s</code>)</li>`,
			html.EscapeString(ev.Slug), html.EscapeString(ev.Title),
			html.EscapeString(DescribeBookingRRULE(ev.Recurrence.RRULE, ev.Recurrence.ExDates)),
			html.EscapeString(ev.Recurrence.TimeZone))
		if shown >= 5 {
			break
		}
	}
	if shown == 0 {
		b.WriteString(`<li>No upcoming events published yet.</li>`)
	}
	b.WriteString(`</ul><p><a class="wp-site-btn" href="/events">Browse Full Events Calendar &rarr;</a></p></section>`)
	return b.String()
}

func (p *Panel) serveV12PublicSiteRoutes(
	w http.ResponseWriter,
	r *http.Request,
	tid, siteURL, siteTitle string,
	pr *Principal,
	rel string,
	segs []string,
	pathHref func(string) string,
	renderDoc func(status int, pageTitle, extraHead, editType, editID, mainHTML string),
) bool {
	ctx := r.Context()

	// 1. Signed revocable .ics live subscription feed: GET /cal/{token}.ics
	if len(segs) == 2 && segs[0] == "cal" && strings.HasSuffix(segs[1], ".ics") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		rawTok := strings.TrimSuffix(segs[1], ".ics")
		claims, err := p.VerifyBookingToken(rawTok, "feed", time.Now().UTC())
		if err != nil {
			http.Error(w, "invalid or revoked feed token", http.StatusForbidden)
			return true
		}
		p.cms.mu.RLock()
		pv, okPv := p.cms.BookingProviders[claims.SubjectID]
		var icsEvents []BookingICSEvent
		if okPv && pv.FeedSecretNonce == claims.Nonce {
			for _, a := range p.cms.BookingAppointments {
				if a.Status != "cancelled" && slices.Contains(a.ProviderIDs, pv.ID) {
					icsEvents = append(icsEvents, BookingICSEvent{
						UID: a.ID + "@rawgo.local", StartUTC: a.StartUTC, EndUTC: a.EndUTC,
						Summary: a.ServiceTitle + " — " + a.CustomerName, Status: "CONFIRMED",
					})
				}
			}
		} else if claims.SubjectID == "public" {
			for _, ev := range p.cms.BookingEvents {
				if ev.Status == "published" && v12TenantMatch(ev.TenantID, claims.TenantID) {
					occ, _ := ExpandBookingRecurrenceWindow(ev.Recurrence, time.Now().UTC().Add(-7*24*time.Hour), time.Now().UTC().Add(180*24*time.Hour), 10)
					if len(occ) > 0 {
						icsEvents = append(icsEvents, BookingICSEvent{
							UID: ev.ID + "@rawgo.local", StartUTC: occ[0].StartUTC, EndUTC: occ[0].EndUTC,
							Summary: ev.Title, Description: ev.Summary, RRULE: ev.Recurrence.RRULE, ExDates: ev.Recurrence.ExDates,
						})
					}
				}
			}
		} else {
			p.cms.mu.RUnlock()
			http.Error(w, "revoked feed token", http.StatusForbidden)
			return true
		}
		p.cms.mu.RUnlock()
		sort.Slice(icsEvents, func(i, j int) bool { return icsEvents[i].UID < icsEvents[j].UID })

		body := SerializeBookingICS(BookingICSCalendar{Method: "PUBLISH", CalName: siteTitle + " Calendar", Events: icsEvents})
		etag := ComputeBookingStrongETag(body)
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, max-age=60")
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return true
		}
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
		return true
	}

	// 2. CalDAV Interoperability Bridge: /caldav/{calendar}
	if len(segs) >= 2 && segs[0] == "caldav" {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
		w.Header().Set("DAV", "1, calendar-access")
		if r.Method == http.MethodOptions {
			w.Header().Set("Allow", "OPTIONS, GET, HEAD, POST, PUT, PROPFIND, REPORT")
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		calSlug := segs[1]
		p.cms.mu.RLock()
		var targetPv *BookingProvider
		var busy []BookingTimeInterval
		var icsEvs []BookingICSEvent
		for _, pv := range p.cms.BookingProviders {
			if pv.Slug == calSlug || pv.ID == calSlug {
				cp := pv
				targetPv = &cp
				break
			}
		}
		if targetPv != nil {
			for _, a := range p.cms.BookingAppointments {
				if a.Status != "cancelled" && slices.Contains(a.ProviderIDs, targetPv.ID) {
					busy = append(busy, BookingTimeInterval{StartUTC: a.BufferedStartUTC, EndUTC: a.BufferedEndUTC})
					icsEvs = append(icsEvs, BookingICSEvent{UID: a.ID + "@rawgo.local", StartUTC: a.StartUTC, EndUTC: a.EndUTC, Summary: a.ServiceTitle})
				}
			}
		}
		p.cms.mu.RUnlock()

		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			authorized := pr != nil && (pr.IsSuperAdmin || p.PrincipalHasCapability(pr, "edit_posts") || p.PrincipalHasCapability(pr, "manage_options"))
			if !authorized && targetPv != nil {
				rawTok := strings.TrimSpace(r.URL.Query().Get("token"))
				if rawTok == "" {
					if authHdr := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
						rawTok = strings.TrimSpace(authHdr[7:])
					}
				}
				if rawTok != "" {
					nowUTC := time.Now().UTC()
					if cl, tErr := p.VerifyBookingToken(rawTok, "feed", nowUTC); tErr == nil && cl.SubjectID == targetPv.ID && cl.Nonce == targetPv.FeedSecretNonce {
						authorized = true
					} else if cl, pErr := p.VerifyBookingToken(rawTok, "provider", nowUTC); pErr == nil && cl.SubjectID == targetPv.ID {
						authorized = true
					}
				}
			}
			if !authorized {
				http.Error(w, "forbidden: authenticated staff session or signed provider token required for CalDAV sync push", http.StatusForbidden)
				return true
			}
			// External busy-time sync push (.ics VEVENT / VFREEBUSY)
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 512*1024))
			parsed, err := ParseBookingICS(raw)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return true
			}
			if targetPv != nil {
				p.cms.mu.Lock()
				pv := p.cms.BookingProviders[targetPv.ID]
				for _, ev := range parsed.Events {
					if ev.EndUTC.After(ev.StartUTC) {
						pv.ExternalBusy = append(pv.ExternalBusy, BookingTimeInterval{StartUTC: ev.StartUTC, EndUTC: ev.EndUTC, Label: ev.Summary})
					}
				}
				pv.ExternalBusy = append(pv.ExternalBusy, parsed.FreeBusy...)
				p.cms.BookingProviders[pv.ID] = pv
				_ = p.cms.persistLocked()
				p.cms.mu.Unlock()
			}
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		sort.Slice(icsEvs, func(i, j int) bool { return icsEvs[i].UID < icsEvs[j].UID })
		icsPayload := SerializeBookingICS(BookingICSCalendar{Method: "PUBLISH", CalName: calSlug, Events: icsEvs, FreeBusy: busy})
		etag := ComputeBookingStrongETag(icsPayload)
		if r.Method == "PROPFIND" || r.Method == "REPORT" {
			xml := RenderBookingCalDAVMultistatusXML(r.URL.Path, calSlug, etag, string(icsPayload))
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write(xml)
			return true
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(icsPayload)
		return true
	}

	// 3. Ticket QR SVG & PDF 1.7 Ticket/Invoice Downloads
	if len(segs) == 4 && segs[0] == "booking" && segs[1] == "tickets" {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
		tktID := segs[2]
		p.cms.mu.RLock()
		tkt, ok := p.cms.BookingTickets[tktID]
		p.cms.mu.RUnlock()
		if !ok {
			http.NotFound(w, r)
			return true
		}
		if segs[3] == "qr.svg" && r.Method == http.MethodGet {
			svg, err := RenderBookingQRCodeSVG(tkt.QRToken, "Ticket "+tkt.VerificationCode)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return true
			}
			w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, svg)
			return true
		}
		if segs[3] == "ticket.pdf" && r.Method == http.MethodGet {
			var pdfBytes []byte
			if br := p.bookingBridge(); br != nil {
				var err error
				pdfBytes, err = br.RenderTicketOrInvoicePDF(ctx, "ticket", tkt.ID)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return true
				}
			} else {
				pdfBytes = RenderMinimalBookingInvoicePDF(
					"Cryptographic Event Ticket — "+tkt.VerificationCode,
					tkt.VerificationCode, tkt.AttendeeName, tkt.AttendeeEmail,
					firstNonEmpty(tkt.TierName, "General Admission")+" "+tkt.SeatID+" ("+tkt.OccurrenceKey+")",
					0, 0, 0, "USD", tkt.Status,
				)
			}
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="ticket-%s.pdf"`, Slugify(tkt.VerificationCode)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(pdfBytes)
			return true
		}
	}

	// 4. Frictionless Calendly++ / Cal.com++ Public Scheduling Links: /@handle and /@handle/{service}
	if len(segs) >= 1 && strings.HasPrefix(segs[0], "@") {
		handle := Slugify(strings.TrimPrefix(segs[0], "@"))
		svcSlug := ""
		if len(segs) >= 2 {
			svcSlug = Slugify(segs[1])
		}
		p.servePublicBookingWizard(w, r, tid, handle, svcSlug, pathHref, renderDoc)
		return true
	}

	// 5. Events Calendar Pro++ Hub: /events and /events/{slug} and /events/{slug}.ics
	if len(segs) >= 1 && segs[0] == "events" {
		if len(segs) == 1 && r.Method == http.MethodGet {
			RecordEdgeSurrogateKeys(w, "calendar:public")
			p.servePublicEventsHub(w, r, tid, siteURL, pathHref, renderDoc)
			return true
		}
		if len(segs) == 2 {
			slugRaw := segs[1]
			if strings.HasSuffix(slugRaw, ".ics") && r.Method == http.MethodGet {
				slug := Slugify(strings.TrimSuffix(slugRaw, ".ics"))
				if ev, ok := p.findPublishedEventBySlug(tid, slug); ok {
					occ, _ := ExpandBookingRecurrenceWindow(ev.Recurrence, time.Now().UTC().Add(-24*time.Hour), time.Now().UTC().Add(365*24*time.Hour), 1)
					sUTC := time.Now().UTC()
					eUTC := sUTC.Add(ev.Recurrence.Duration)
					if len(occ) > 0 {
						sUTC, eUTC = occ[0].StartUTC, occ[0].EndUTC
					}
					ics := SerializeBookingICS(BookingICSCalendar{
						Method: "PUBLISH", CalName: ev.Title,
						Events: []BookingICSEvent{{UID: ev.ID + "@rawgo.local", StartUTC: sUTC, EndUTC: eUTC, Summary: ev.Title, Description: ev.Summary, RRULE: ev.Recurrence.RRULE}},
					})
					w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(ics)
					return true
				}
			}
			p.servePublicSingleEvent(w, r, tid, siteURL, Slugify(slugRaw), pathHref, renderDoc)
			return true
		}
	}

	// 6. Smart Routing Forms: GET/POST /routing/{slug}
	if len(segs) == 2 && segs[0] == "routing" {
		p.servePublicRoutingForm(w, r, tid, segs[1], pathHref, renderDoc)
		return true
	}

	// 7. Group Meeting Polls ("Find a Time"): GET/POST /polls/{slug}
	if len(segs) == 2 && segs[0] == "polls" {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
		p.servePublicMeetingPoll(w, r, tid, segs[1], pathHref, renderDoc)
		return true
	}

	// 8. Customer Self-Service Magic-Link Portal: GET/POST /portal/{token} and GET /portal/{token}/{invite.ics|invoice.pdf}
	if len(segs) >= 2 && len(segs) <= 3 && segs[0] == "portal" {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
		subRes := ""
		if len(segs) == 3 {
			subRes = segs[2]
		}
		p.servePublicCustomerPortal(w, r, segs[1], subRes, pathHref, renderDoc)
		return true
	}

	// 9. Staff / Provider Portal: GET/POST /provider/{token}
	if len(segs) == 2 && segs[0] == "provider" {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
		p.servePublicProviderPortal(w, r, segs[1], pathHref, renderDoc)
		return true
	}

	_ = pr
	_ = rel
	return false
}

func (p *Panel) findPublishedEventBySlug(tid, slug string) (BookingEventSeries, bool) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	for _, ev := range p.cms.BookingEvents {
		if ev.Status == "published" && ev.Slug == slug && v12TenantMatch(ev.TenantID, tid) {
			return ev, true
		}
	}
	return BookingEventSeries{}, false
}

func (p *Panel) servePublicBookingWizard(
	w http.ResponseWriter,
	r *http.Request,
	tid, handle, svcSlug string,
	pathHref func(string) string,
	renderDoc func(status int, pageTitle, extraHead, editType, editID, mainHTML string),
) {
	p.cms.mu.RLock()
	var matchedLink *BookingSchedulingLink
	for _, l := range p.cms.BookingLinks {
		if l.Active && l.Handle == handle && v12TenantMatch(l.TenantID, tid) {
			cp := l
			matchedLink = &cp
			break
		}
	}
	p.cms.mu.RUnlock()

	svcs := p.ListBookingServices(tid)
	var chosenSvc *BookingService
	wantSlug := svcSlug
	if wantSlug == "" && matchedLink != nil && matchedLink.ServiceSlug != "" {
		wantSlug = matchedLink.ServiceSlug
	}
	for i := range svcs {
		if !svcs[i].Active {
			continue
		}
		if (wantSlug != "" && svcs[i].Slug == wantSlug) || (wantSlug == "" && chosenSvc == nil) {
			chosenSvc = &svcs[i]
		}
	}
	if chosenSvc == nil {
		http.NotFound(w, r)
		return
	}

	if r.Method == http.MethodPost {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		_ = r.ParseForm()
		if !p.v12CheckPublicFormAbuse(w, r, tid, "wizard:"+handle) {
			return
		}
		startUTC, err := time.Parse(time.RFC3339, strings.TrimSpace(r.FormValue("start_utc")))
		if err != nil {
			renderDoc(http.StatusBadRequest, "Invalid Time Slot", "", "", "", `<div class="wp-notice-banner" role="alert">Please select a valid available time slot.</div>`)
			return
		}
		mode := "1_on_1"
		if matchedLink != nil && matchedLink.Mode != "" {
			mode = matchedLink.Mode
		}
		visTZ := firstNonEmpty(r.FormValue("customer_timezone"), "UTC")
		appt, err := p.ConfirmBookingAppointment(r.Context(), ConfirmAppointmentInput{
			TenantID:         tid,
			ServiceID:        chosenSvc.ID,
			Mode:             mode,
			StartUTC:         startUTC,
			CustomerName:     r.FormValue("customer_name"),
			CustomerEmail:    r.FormValue("customer_email"),
			CustomerPhone:    r.FormValue("customer_phone"),
			CustomerTimeZone: visTZ,
			PaymentRef:       r.FormValue("payment_ref"),
		})
		if err != nil {
			renderDoc(http.StatusConflict, "Slot Unavailable", "", "", "", fmt.Sprintf(`<div class="wp-notice-banner" role="alert">%s</div>`, html.EscapeString(err.Error())))
			return
		}
		http.Redirect(w, r, pathHref("/portal/"+appt.PortalToken), http.StatusSeeOther)
		return
	}

	RecordEdgeSurrogateKeys(w, "service:"+chosenSvc.ID, "calendar:public")
	visTZ := firstNonEmpty(r.URL.Query().Get("tz"), "America/New_York")
	if _, err := LoadBookingLocation(visTZ); err != nil {
		visTZ = "UTC"
	}
	mode := "1_on_1"
	headline := chosenSvc.Title
	if matchedLink != nil {
		if matchedLink.Mode != "" {
			mode = matchedLink.Mode
		}
		if matchedLink.Title != "" {
			headline = matchedLink.Title
		}
	}
	slots, _ := p.SearchBookingAvailableSlots(BookingAvailabilityQuery{
		TenantID:        tid,
		ServiceID:       chosenSvc.ID,
		Mode:            mode,
		VisitorTimeZone: visTZ,
		WindowStartUTC:  time.Now().UTC(),
		WindowEndUTC:    time.Now().UTC().Add(5 * 24 * time.Hour),
	})

	var b strings.Builder
	b.WriteString(`<section class="rg-public-wizard" aria-label="3-Step Progressive Appointment Scheduler">`)
	fmt.Fprintf(&b, `<header class="rg-wizard-head"><p class="rg-eyebrow">@%s &middot; %d mins &middot; %s</p><h1>%s</h1></header>`,
		html.EscapeString(handle), chosenSvc.DurationMins, html.EscapeString(mode), html.EscapeString(headline))

	// Step 1: Service & TimeZone Picker
	b.WriteString(`<div class="rg-wizard-steps" role="list"><span role="listitem" class="rg-step-pill is-active">1. Service &amp; TimeZone</span><span role="listitem" class="rg-step-pill">2. Date &amp; Time</span><span role="listitem" class="rg-step-pill">3. Confirm</span></div>`)
	fmt.Fprintf(&b, `<form method="get" action="%s" class="rg-tz-picker-form"><label for="rg-vis-tz">Your IANA TimeZone</label> <select id="rg-vis-tz" name="tz">`,
		html.EscapeString(r.URL.Path))
	for _, z := range []string{"UTC", "America/New_York", "America/Chicago", "America/Los_Angeles", "Europe/London", "Europe/Berlin", "Asia/Tokyo", "Pacific/Auckland"} {
		sel := ""
		if z == visTZ {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, z, sel, z)
	}
	b.WriteString(`</select> <button type="submit" class="wp-site-btn">Preview Times</button></form>`)

	// Step 2 + 3: Slot Radio Grid + Customer Details
	fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-wizard-confirm-form"><input type="hidden" name="customer_timezone" value="%s" data-rg-auto-tz="true">%s`,
		html.EscapeString(r.URL.Path), html.EscapeString(visTZ), v12HoneypotFieldHTML("wiz-"+handle))
	b.WriteString(`<fieldset class="rg-slot-fieldset"><legend>Select an Available Slot (Side-by-Side Local + Host Preview)</legend><div class="rg-slot-grid" data-rg-slot-grid="true">`)
	shown := 0
	for _, sl := range slots {
		shown++
		chk := ""
		if shown == 1 {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<label class="rg-slot-option" data-rg-slot-pill="true"><input type="radio" name="start_utc" value="%s"%s required> <strong>%s</strong> <span class="rg-slot-host-sub">(Host: %s)</span></label>`,
			html.EscapeString(sl.StartUTC.Format(time.RFC3339)), chk, html.EscapeString(sl.VisitorLocal), html.EscapeString(sl.HostLocal))
		if shown >= 12 {
			break
		}
	}
	if shown == 0 {
		b.WriteString(`<p role="status">No open slots in the next 5 days for this timezone.</p>`)
	}
	b.WriteString(`</div></fieldset>`)
	b.WriteString(`<div class="rg-intake-grid"><p><label for="bk-name">Full Name</label><input id="bk-name" name="customer_name" type="text" required></p>`)
	b.WriteString(`<p><label for="bk-email">Email Address</label><input id="bk-email" name="customer_email" type="email" required></p>`)
	b.WriteString(`<p><label for="bk-phone">Phone (optional)</label><input id="bk-phone" name="customer_phone" type="tel"></p></div>`)
	b.WriteString(`<p><button type="submit" class="wp-site-btn">Confirm Booking &rarr;</button></p></form></section>`)
	renderDoc(http.StatusOK, headline, "", "", "", b.String())
}

func (p *Panel) servePublicEventsHub(
	w http.ResponseWriter,
	r *http.Request,
	tid, siteURL string,
	pathHref func(string) string,
	renderDoc func(status int, pageTitle, extraHead, editType, editID, mainHTML string),
) {
	viewMode := firstNonEmpty(r.URL.Query().Get("view"), "cards")
	catFilter := strings.TrimSpace(r.URL.Query().Get("category"))
	fmtFilter := strings.TrimSpace(r.URL.Query().Get("format"))
	qSearch := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	all := p.ListBookingEvents(tid)
	var filtered []BookingEventSeries
	for _, ev := range all {
		if ev.Status != "published" {
			continue
		}
		if catFilter != "" && !strings.EqualFold(ev.Category, catFilter) {
			continue
		}
		if fmtFilter != "" && !strings.EqualFold(ev.Format, fmtFilter) {
			continue
		}
		if qSearch != "" && !strings.Contains(strings.ToLower(ev.Title+" "+ev.Summary), qSearch) {
			continue
		}
		filtered = append(filtered, ev)
		RecordEdgeSurrogateKeys(w, "event:"+ev.ID)
	}

	var b strings.Builder
	b.WriteString(`<section class="rg-events-hub"><h1>Events Calendar &amp; Conferences</h1>`)
	// SDSPA Faceted Filter Bar + Multi-View Switcher
	b.WriteString(`<div class="rg-events-toolbar"><nav aria-label="Calendar Views" class="rg-view-pills">`)
	for _, vm := range [][2]string{{"cards", "Photo Cards"}, {"month", "Month Grid"}, {"week", "Week"}, {"agenda", "Agenda List"}, {"map", "Venue Map"}} {
		cls := "wp-taxonomy-chip"
		cur := ""
		if viewMode == vm[0] {
			cls += " is-active"
			cur = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<a class="%s" href="%s?view=%s"%s>%s</a> `, cls, html.EscapeString(pathHref("/events")), vm[0], cur, vm[1])
	}
	b.WriteString(`</nav>`)
	fmt.Fprintf(&b, `<form method="get" action="%s" class="wp-site-search-form"><input type="hidden" name="view" value="%s"><label class="screen-reader-text" for="ev-q">Search Events</label><input id="ev-q" type="search" name="q" value="%s" placeholder="Search events, tracks, speakers..."><select name="format" aria-label="Event Format"><option value="">All Formats</option><option value="in_person">In-Person</option><option value="virtual">Virtual</option><option value="hybrid">Hybrid</option></select><button type="submit" class="wp-site-btn">Filter</button></form></div>`,
		html.EscapeString(pathHref("/events")), html.EscapeString(viewMode), html.EscapeString(qSearch))

	if viewMode == "map" {
		b.WriteString(`<h2>Interactive Pure-SVG Venue Pin Locator</h2><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 260" role="img" aria-label="Event Venue Locator Map" class="rg-venue-locator-svg"><rect width="640" height="260" rx="10" class="rg-map-bg"/>`)
		for i, ev := range filtered {
			cx := 110 + (i%5)*110
			cy := 80 + (i/5)*80
			fmt.Fprintf(&b, `<a href="%s"><circle cx="%d" cy="%d" r="12" class="rg-map-pin"/><text x="%d" y="%d" text-anchor="middle" class="rg-map-label">%s</text></a>`,
				html.EscapeString(pathHref("/events/"+ev.Slug)), cx, cy, cx, cy+28, html.EscapeString(ev.Title))
		}
		b.WriteString(`</svg>`)
	}

	b.WriteString(`<div class="rg-events-grid" role="list">`)
	for _, ev := range filtered {
		rruleSummary := DescribeBookingRRULE(ev.Recurrence.RRULE, ev.Recurrence.ExDates)
		fmt.Fprintf(&b, `<article class="rg-event-card" role="listitem"><p class="rg-eyebrow">%s &middot; %s</p><h2><a href="%s">%s</a></h2><p>%s</p><p class="rg-rrule-pill">%s (<code>%s</code>)</p><p><a class="wp-site-btn" href="%s">Details, RSVP &amp; Tickets &rarr;</a> <a class="wp-taxonomy-chip" href="%s">.ics</a></p></article>`,
			html.EscapeString(strings.ToUpper(ev.Format)), html.EscapeString(ev.Recurrence.StartDate+" "+ev.Recurrence.StartClock),
			html.EscapeString(pathHref("/events/"+ev.Slug)), html.EscapeString(ev.Title),
			html.EscapeString(ev.Summary), html.EscapeString(rruleSummary), html.EscapeString(ev.Recurrence.TimeZone),
			html.EscapeString(pathHref("/events/"+ev.Slug)), html.EscapeString(pathHref("/events/"+ev.Slug+".ics")))
	}
	if len(filtered) == 0 {
		b.WriteString(`<p role="status">No published events match the current filter.</p>`)
	}
	b.WriteString(`</div></section>`)
	_ = siteURL
	renderDoc(http.StatusOK, "Events Calendar", "", "", "", b.String())
}

func (p *Panel) servePublicSingleEvent(
	w http.ResponseWriter,
	r *http.Request,
	tid, siteURL, slug string,
	pathHref func(string) string,
	renderDoc func(status int, pageTitle, extraHead, editType, editID, mainHTML string),
) {
	ev, ok := p.findPublishedEventBySlug(tid, slug)
	if !ok {
		http.NotFound(w, r)
		return
	}

	if r.Method == http.MethodPost {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		_ = r.ParseForm()
		if !p.v12CheckPublicFormAbuse(w, r, tid, "event:"+slug) {
			return
		}
		kind := r.FormValue("event_action")
		switch kind {
		case "rsvp":
			guests, _ := strconv.Atoi(r.FormValue("guest_count"))
			rsvp, err := p.SubmitBookingRSVP(r.Context(), tid, ev.ID, r.FormValue("occurrence_key"), r.FormValue("attendee_name"), r.FormValue("attendee_email"), r.FormValue("response"), guests, r.Form["agenda_id"])
			if err != nil {
				renderDoc(http.StatusConflict, ev.Title, "", "", "", fmt.Sprintf(`<div class="wp-notice-banner" role="alert">%s</div>`, html.EscapeString(err.Error())))
				return
			}
			http.Redirect(w, r, pathHref("/portal/"+rsvp.PortalToken), http.StatusSeeOther)
			return

		case "waitlist":
			qty, _ := strconv.Atoi(firstNonEmpty(r.FormValue("quantity"), "1"))
			wl, err := p.JoinBookingWaitlist(tid, ev.ID, r.FormValue("occurrence_key"), r.FormValue("tier_id"), r.FormValue("customer_name"), r.FormValue("customer_email"), qty)
			if err != nil {
				renderDoc(http.StatusBadRequest, ev.Title, "", "", "", fmt.Sprintf(`<div class="wp-notice-banner" role="alert">%s</div>`, html.EscapeString(err.Error())))
				return
			}
			wlLink := ""
			if wl.PortalToken != "" {
				wlLink = fmt.Sprintf(` <a href="%s">View Waitlist Status Portal &rarr;</a>`, html.EscapeString(pathHref("/portal/"+wl.PortalToken)))
			}
			renderDoc(http.StatusOK, "Waitlist Confirmed", "", "", "", `<div class="wp-notice-banner" role="status">You are on the automated waitlist! If a spot opens, we will issue a time-boxed Priority Claim Hold Token.`+wlLink+`</div>`)
			return

		default: // buy_tickets
			tierID := r.FormValue("tier_id")
			qty, _ := strconv.Atoi(firstNonEmpty(r.FormValue("quantity"), "1"))
			var seatIDs []string
			for _, s := range strings.Split(r.FormValue("seat_ids"), ",") {
				if strings.TrimSpace(s) != "" {
					seatIDs = append(seatIDs, strings.TrimSpace(s))
				}
			}
			ord, _, err := p.ConfirmBookingTicketOrder(r.Context(), ConfirmTicketOrderInput{
				TenantID:          tid,
				WaitlistToken:     strings.TrimSpace(r.FormValue("waitlist_token")),
				EventID:           ev.ID,
				OccurrenceKey:     r.FormValue("occurrence_key"),
				TierQuantities:    map[string]int{tierID: max(qty, 1)},
				SeatIDs:           seatIDs,
				PromoCode:         r.FormValue("promo_code"),
				BuyerName:         r.FormValue("buyer_name"),
				BuyerEmail:        r.FormValue("buyer_email"),
				BuyerTimeZone:     firstNonEmpty(r.FormValue("buyer_timezone"), "UTC"),
				PersonalAgendaIDs: r.Form["agenda_id"],
				PaymentRef:        r.FormValue("payment_ref"),
			})
			if err != nil {
				renderDoc(http.StatusConflict, ev.Title, "", "", "", fmt.Sprintf(`<div class="wp-notice-banner" role="alert">%s</div>`, html.EscapeString(err.Error())))
				return
			}
			http.Redirect(w, r, pathHref("/portal/"+ord.PortalToken), http.StatusSeeOther)
			return
		}
	}

	RecordEdgeSurrogateKeys(w, "event:"+ev.ID, "calendar:public")
	occs, _ := ExpandBookingRecurrenceWindow(ev.Recurrence, time.Now().UTC().Add(-24*time.Hour), time.Now().UTC().Add(365*24*time.Hour), 6)
	startISO := ev.Recurrence.StartDate + "T" + firstNonEmpty(ev.Recurrence.StartClock, "09:00") + ":00Z"
	endISO := startISO
	effOccKey := ""
	if len(occs) > 0 {
		startISO = occs[0].StartUTC.Format(time.RFC3339)
		endISO = occs[0].EndUTC.Format(time.RFC3339)
		effOccKey = occs[0].OccurrenceKey
	}

	// Schema.org Event JSON-LD in <head>
	ldMap := map[string]any{
		"@context":            "https://schema.org",
		"@type":               "Event",
		"name":                ev.Title,
		"description":         firstNonEmpty(ev.Summary, ev.Title),
		"startDate":           startISO,
		"endDate":             endISO,
		"eventStatus":         "https://schema.org/EventScheduled",
		"eventAttendanceMode": "https://schema.org/MixedEventAttendanceMode",
		"url":                 strings.TrimRight(siteURL, "/") + pathHref("/events/"+ev.Slug),
	}
	ldRaw, _ := json.Marshal(ldMap)
	extraHead := `<script type="application/ld+json">` + strings.ReplaceAll(string(ldRaw), "</", `<\/`) + `</script>`

	gCalDates := strings.ReplaceAll(strings.ReplaceAll(startISO, "-", ""), ":", "") + "/" + strings.ReplaceAll(strings.ReplaceAll(endISO, "-", ""), ":", "")
	googleLink := "https://calendar.google.com/calendar/render?action=TEMPLATE&text=" + url.QueryEscape(ev.Title) + "&dates=" + url.QueryEscape(gCalDates)
	outlookLink := "https://outlook.live.com/calendar/0/deeplink/compose?subject=" + url.QueryEscape(ev.Title) + "&startdt=" + url.QueryEscape(startISO) + "&enddt=" + url.QueryEscape(endISO)

	var b strings.Builder
	b.WriteString(`<article class="rg-single-event">`)
	fmt.Fprintf(&b, `<p class="rg-eyebrow">%s &middot; %s</p><h1>%s</h1><p>%s</p>`,
		html.EscapeString(strings.ToUpper(ev.Format)),
		html.EscapeString(DescribeBookingRRULE(ev.Recurrence.RRULE, ev.Recurrence.ExDates)),
		html.EscapeString(ev.Title), html.EscapeString(ev.Summary))

	// 1-Click Add-to-Calendar Links (.ics / Apple Webcal / Google / Outlook)
	fmt.Fprintf(&b, `<div class="wp-taxonomy-chips" role="group" aria-label="Add to Calendar"><a class="wp-taxonomy-chip" href="%s">Download .ics (Apple / iCal)</a><a class="wp-taxonomy-chip" href="%s" target="_blank" rel="noopener">Google Calendar</a><a class="wp-taxonomy-chip" href="%s" target="_blank" rel="noopener">Outlook</a></div>`,
		html.EscapeString(pathHref("/events/"+ev.Slug+".ics")), html.EscapeString(googleLink), html.EscapeString(outlookLink))

	// Multi-Track Conference Agenda
	if len(ev.Agenda) > 0 {
		b.WriteString(`<section class="rg-event-agenda"><h2>Multi-Track Conference Agenda</h2><table class="cms-table"><thead><tr><th scope="col">Time</th><th scope="col">Track</th><th scope="col">Session</th><th scope="col">Room</th></tr></thead><tbody>`)
		for _, ag := range ev.Agenda {
			fmt.Fprintf(&b, `<tr><td>%s–%s</td><td>%s</td><td><strong>%s</strong></td><td>%s</td></tr>`,
				html.EscapeString(ag.StartClock), html.EscapeString(ag.EndClock), html.EscapeString(ag.Track), html.EscapeString(ag.Title), html.EscapeString(ag.Room))
		}
		b.WriteString(`</tbody></table></section>`)
	}

	// Paid / Multi-Tier Ticket Checkout + Interactive SVG Reserved Seating Picker + Accessible List Fallback
	if len(ev.TicketTiers) > 0 {
		b.WriteString(`<section class="rg-event-tickets-box"><h2>Tickets &amp; Reserved Seating</h2>`)
		fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="event_action" value="buy_tickets"><input type="hidden" name="occurrence_key" value="%s"><input type="hidden" name="buyer_timezone" value="UTC" data-rg-auto-tz="true">%s`,
			html.EscapeString(pathHref("/events/"+ev.Slug)), html.EscapeString(effOccKey), v12HoneypotFieldHTML("tkt-"+ev.Slug))
		b.WriteString(`<p><label for="tkt-tier">Select Ticket Tier</label><select id="tkt-tier" name="tier_id">`)
		for _, t := range ev.TicketTiers {
			rem := max(t.Capacity-t.SoldCount, 0)
			fmt.Fprintf(&b, `<option value="%s">%s — %d %s (%d remaining)</option>`,
				html.EscapeString(t.ID), html.EscapeString(t.Name), t.PriceMinor, html.EscapeString(t.Currency), rem)
		}
		b.WriteString(`</select></p>`)
		b.WriteString(`<p><label for="tkt-qty">Quantity</label><input id="tkt-qty" name="quantity" type="number" value="1" min="1" max="10"></p>`)

		seatingSVG := p.RenderBookingVenueSeatingSVG(ev.ID, effOccKey)
		if seatingSVG != "" {
			b.WriteString(`<div class="rg-seating-picker-wrap"><h3>Select Your Seat(s) — Interactive SVG Map or Accessible Seat Input</h3>`)
			b.WriteString(seatingSVG)
			b.WriteString(`<p><label for="tkt-seats">Selected Seat ID(s) (Accessible Keyboard / Screen-Reader Input, e.g. A-1)</label><input id="tkt-seats" name="seat_ids" type="text" placeholder="A-1"></p></div>`)
		}
		b.WriteString(`<p><label for="tkt-promo">Promo / Discount Code (optional)</label><input id="tkt-promo" name="promo_code" type="text"></p>`)
		b.WriteString(`<p><label for="tkt-name">Attendee Name</label><input id="tkt-name" name="buyer_name" type="text" required></p>`)
		b.WriteString(`<p><label for="tkt-email">Attendee Email</label><input id="tkt-email" name="buyer_email" type="email" required></p>`)
		b.WriteString(`<p><button type="submit" class="wp-site-btn">Complete Ticket Order &rarr;</button></p></form></section>`)
	}

	// Free RSVP Form
	if ev.AllowRSVP {
		b.WriteString(`<section class="rg-event-rsvp-box"><h2>Free RSVP</h2>`)
		fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="event_action" value="rsvp"><input type="hidden" name="occurrence_key" value="%s">%s`,
			html.EscapeString(pathHref("/events/"+ev.Slug)), html.EscapeString(effOccKey), v12HoneypotFieldHTML("rsvp-"+ev.Slug))
		b.WriteString(`<p><label for="rsvp-name">Name</label><input id="rsvp-name" name="attendee_name" type="text" required></p>`)
		b.WriteString(`<p><label for="rsvp-email">Email</label><input id="rsvp-email" name="attendee_email" type="email" required></p>`)
		b.WriteString(`<p><label for="rsvp-resp">Response</label><select id="rsvp-resp" name="response"><option value="going">Going</option><option value="maybe">Maybe</option><option value="declined">Declined</option></select></p>`)
		b.WriteString(`<p><button type="submit" class="wp-site-btn">Submit RSVP</button></p></form></section>`)
	}

	// Automated Priority Waitlist
	if ev.AllowWaitlist && len(ev.TicketTiers) > 0 {
		b.WriteString(`<details class="rg-waitlist-details"><summary>Tier Sold Out? Join the Automated Priority Waitlist</summary>`)
		fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="event_action" value="waitlist"><input type="hidden" name="occurrence_key" value="%s"><input type="hidden" name="tier_id" value="%s">%s`,
			html.EscapeString(pathHref("/events/"+ev.Slug)), html.EscapeString(effOccKey), html.EscapeString(ev.TicketTiers[0].ID), v12HoneypotFieldHTML("wl-"+ev.Slug))
		b.WriteString(`<p><label for="wl-name">Name</label><input id="wl-name" name="customer_name" type="text" required></p>`)
		b.WriteString(`<p><label for="wl-email">Email</label><input id="wl-email" name="customer_email" type="email" required></p>`)
		b.WriteString(`<p><button type="submit" class="wp-site-btn">Join Waitlist</button></p></form></details>`)
	}
	b.WriteString(`</article>`)
	renderDoc(http.StatusOK, ev.Title, extraHead, "", "", b.String())
}

func (p *Panel) servePublicRoutingForm(
	w http.ResponseWriter,
	r *http.Request,
	tid, slug string,
	pathHref func(string) string,
	renderDoc func(status int, pageTitle, extraHead, editType, editID, mainHTML string),
) {
	if r.Method == http.MethodPost {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		_ = r.ParseForm()
		if !p.v12CheckPublicFormAbuse(w, r, tid, "routing:"+slug) {
			return
		}
		answers := make(map[string]string)
		for k, vals := range r.Form {
			if len(vals) > 0 {
				answers[k] = vals[0]
			}
		}
		target, err := p.EvaluateBookingRoutingForm(tid, slug, answers)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if !v12IsSafeInternalRedirectPath(target) {
			target = pathHref("/events")
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	p.cms.mu.RLock()
	var rf *BookingRoutingForm
	for _, item := range p.cms.BookingRoutingForms {
		if item.Slug == Slugify(slug) && item.Active && v12TenantMatch(item.TenantID, tid) {
			cp := item
			rf = &cp
			break
		}
	}
	p.cms.mu.RUnlock()
	if rf == nil {
		http.NotFound(w, r)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<section class="rg-routing-form"><h1>%s</h1><p>%s</p><form method="post" action="%s">%s`,
		html.EscapeString(rf.Title), html.EscapeString(rf.Description), html.EscapeString(pathHref("/routing/"+rf.Slug)), v12HoneypotFieldHTML("rf-"+rf.Slug))
	for _, f := range rf.Fields {
		fmt.Fprintf(&b, `<p><label for="rf-%s">%s</label><input id="rf-%s" name="%s" type="text" required></p>`,
			html.EscapeString(f.Name), html.EscapeString(firstNonEmpty(f.Label, f.Name)), html.EscapeString(f.Name), html.EscapeString(f.Name))
	}
	b.WriteString(`<p><button type="submit" class="wp-site-btn">Continue &rarr;</button></p></form></section>`)
	renderDoc(http.StatusOK, rf.Title, "", "", "", b.String())
}

func (p *Panel) servePublicMeetingPoll(
	w http.ResponseWriter,
	r *http.Request,
	tid, slug string,
	pathHref func(string) string,
	renderDoc func(status int, pageTitle, extraHead, editType, editID, mainHTML string),
) {
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		_ = r.ParseForm()
		if !p.v12CheckPublicFormAbuse(w, r, tid, "poll:"+slug) {
			return
		}
		prefs := make(map[string]string)
		for k, vals := range r.Form {
			if strings.HasPrefix(k, "cand_") && len(vals) > 0 {
				prefs[strings.TrimPrefix(k, "cand_")] = vals[0]
			}
		}
		_, err := p.SubmitBookingPollVote(tid, slug, BookingPollVote{
			VoterName:   r.FormValue("voter_name"),
			VoterEmail:  r.FormValue("voter_email"),
			TimeZone:    firstNonEmpty(r.FormValue("timezone"), "UTC"),
			Preferences: prefs,
		})
		if err != nil {
			renderDoc(http.StatusBadRequest, "Meeting Poll", "", "", "", fmt.Sprintf(`<div class="wp-notice-banner" role="alert">%s</div>`, html.EscapeString(err.Error())))
			return
		}
		http.Redirect(w, r, pathHref("/polls/"+Slugify(slug))+"?voted=1", http.StatusSeeOther)
		return
	}

	p.cms.mu.RLock()
	var pl *BookingMeetingPoll
	for _, item := range p.cms.BookingPolls {
		if item.Slug == Slugify(slug) && v12TenantMatch(item.TenantID, tid) {
			cp := item
			pl = &cp
			break
		}
	}
	p.cms.mu.RUnlock()
	if pl == nil {
		http.NotFound(w, r)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<section class="rg-meeting-poll"><h1>%s</h1><p>Organizer: %s &middot; Status: <strong>%s</strong></p>`,
		html.EscapeString(pl.Title), html.EscapeString(pl.OrganizerName), html.EscapeString(pl.Status))
	if r.URL.Query().Get("voted") == "1" {
		b.WriteString(`<div class="wp-notice-banner" role="status">Your availability vote has been recorded.</div>`)
	}
	if pl.Status == "open" {
		fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="timezone" value="UTC" data-rg-auto-tz="true">%s`,
			html.EscapeString(pathHref("/polls/"+pl.Slug)), v12HoneypotFieldHTML("poll-"+pl.Slug))
		b.WriteString(`<p><label for="pl-name">Your Name</label><input id="pl-name" name="voter_name" type="text" required></p>`)
		b.WriteString(`<p><label for="pl-email">Your Email</label><input id="pl-email" name="voter_email" type="email" required></p>`)
		b.WriteString(`<table class="cms-table"><thead><tr><th scope="col">Candidate Slot (UTC)</th><th scope="col">Your Preference</th></tr></thead><tbody>`)
		for _, c := range pl.CandidateSlots {
			fmt.Fprintf(&b, `<tr><td>%s – %s</td><td><select name="cand_%s" aria-label="Preference for %s"><option value="preferred">Preferred</option><option value="available">Available</option><option value="unavailable">Unavailable</option></select></td></tr>`,
				c.StartUTC.UTC().Format("Mon Jan 2 15:04"), c.EndUTC.UTC().Format("15:04 UTC"), html.EscapeString(c.ID), html.EscapeString(c.ID))
		}
		b.WriteString(`</tbody></table><p><button type="submit" class="wp-site-btn">Submit Availability</button></p></form>`)
	}
	b.WriteString(`</section>`)
	renderDoc(http.StatusOK, pl.Title, "", "", "", b.String())
}

func (p *Panel) v12VerifyPortalPOST(w http.ResponseWriter, r *http.Request, token string) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		http.Error(w, "forbidden: cross-site portal mutation rejected by Fetch Metadata policy", http.StatusForbidden)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form submission", http.StatusBadRequest)
		return false
	}
	if !p.VerifyBookingPortalCSRFToken(token, r.FormValue("_portal_csrf"), time.Now().UTC()) {
		http.Error(w, "forbidden: invalid, expired, or mismatched _portal_csrf token", http.StatusForbidden)
		return false
	}
	return true
}

func v12ValidClockHHMM(clock string) bool {
	if len(clock) != 5 || clock[2] != ':' {
		return false
	}
	hh, e1 := strconv.Atoi(clock[:2])
	mm, e2 := strconv.Atoi(clock[3:])
	return e1 == nil && e2 == nil && hh >= 0 && hh <= 23 && mm >= 0 && mm <= 59
}

func v12ValidEndClockHHMM(clock string) bool {
	return clock == "24:00" || v12ValidClockHHMM(clock)
}

func (p *Panel) servePublicCustomerPortal(
	w http.ResponseWriter,
	r *http.Request,
	token string,
	subResource string,
	pathHref func(string) string,
	renderDoc func(status int, pageTitle, extraHead, editType, editID, mainHTML string),
) {
	now := time.Now().UTC()
	claims, err := p.VerifyBookingToken(token, "portal", now)
	if err != nil {
		claims, err = p.VerifyBookingToken(token, "waitlist", now)
	}
	if err != nil {
		http.Error(w, "invalid or expired customer portal link", http.StatusForbidden)
		return
	}

	dlKind := strings.ToLower(strings.TrimSpace(subResource))
	if dlKind == "" {
		dlKind = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("download")))
	}
	if dlKind != "" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		p.cms.mu.RLock()
		appt, isAppt := p.cms.BookingAppointments[claims.SubjectID]
		ord, isOrd := p.cms.BookingOrders[claims.SubjectID]
		rsvp, isRSVP := p.cms.BookingRSVPs[claims.SubjectID]
		if claims.Kind == "waitlist" {
			isAppt, isOrd, isRSVP = false, false, false
		}
		var evSeries BookingEventSeries
		if isOrd {
			evSeries = p.cms.BookingEvents[ord.EventID]
		} else if isRSVP {
			evSeries = p.cms.BookingEvents[rsvp.EventID]
		}
		p.cms.mu.RUnlock()

		switch dlKind {
		case "invite.ics", "ics":
			var cal BookingICSCalendar
			refSlug := "booking"
			switch {
			case isAppt:
				st := "CONFIRMED"
				if appt.Status == "cancelled" {
					st = "CANCELLED"
				}
				refSlug = Slugify(appt.Reference)
				cal = BookingICSCalendar{
					Method:  "PUBLISH",
					CalName: appt.ServiceTitle,
					Events: []BookingICSEvent{{
						UID:           appt.ID + "@rawgo.local",
						Sequence:      max(appt.Version, 1),
						StartUTC:      appt.StartUTC,
						EndUTC:        appt.EndUTC,
						Summary:       appt.ServiceTitle + " — " + appt.CustomerName,
						AttendeeName:  appt.CustomerName,
						AttendeeEmail: appt.CustomerEmail,
						Status:        st,
						AlarmMinutes:  60,
					}},
				}
			case isOrd:
				occStart, _, _ := v12ParseICSDateTime(ord.OccurrenceKey, time.UTC)
				if occStart.IsZero() {
					occStart = ord.CreatedAt.UTC().Add(24 * time.Hour)
				}
				dur := evSeries.Recurrence.Duration
				if dur <= 0 {
					dur = 2 * time.Hour
				}
				st := "CONFIRMED"
				if ord.Status == "cancelled" || ord.Status == "refunded" {
					st = "CANCELLED"
				}
				refSlug = Slugify(ord.Reference)
				cal = BookingICSCalendar{
					Method:  "PUBLISH",
					CalName: ord.EventTitle,
					Events: []BookingICSEvent{{
						UID:           ord.ID + "@rawgo.local",
						StartUTC:      occStart,
						EndUTC:        occStart.Add(dur),
						Summary:       ord.EventTitle,
						Description:   evSeries.Summary,
						AttendeeName:  ord.BuyerName,
						AttendeeEmail: ord.BuyerEmail,
						Status:        st,
						AlarmMinutes:  60,
					}},
				}
			case isRSVP:
				occStart, _, _ := v12ParseICSDateTime(rsvp.OccurrenceKey, time.UTC)
				if occStart.IsZero() {
					occStart = rsvp.CreatedAt.UTC().Add(24 * time.Hour)
				}
				dur := evSeries.Recurrence.Duration
				if dur <= 0 {
					dur = 2 * time.Hour
				}
				refSlug = Slugify(rsvp.ID)
				cal = BookingICSCalendar{
					Method:  "PUBLISH",
					CalName: firstNonEmpty(evSeries.Title, "Event RSVP"),
					Events: []BookingICSEvent{{
						UID:           rsvp.ID + "@rawgo.local",
						StartUTC:      occStart,
						EndUTC:        occStart.Add(dur),
						Summary:       firstNonEmpty(evSeries.Title, "Event RSVP"),
						AttendeeName:  rsvp.AttendeeName,
						AttendeeEmail: rsvp.AttendeeEmail,
						Status:        "CONFIRMED",
					}},
				}
			default:
				http.NotFound(w, r)
				return
			}
			icsBytes := SerializeBookingICS(cal)
			w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="booking-%s.ics"`, firstNonEmpty(refSlug, "invite")))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(icsBytes)
			}
			return

		case "invoice.pdf", "invoice":
			if !isAppt && !isOrd {
				http.NotFound(w, r)
				return
			}
			var pdfBytes []byte
			refSlug := "invoice"
			if isAppt {
				refSlug = Slugify(appt.Reference)
			} else if isOrd {
				refSlug = Slugify(ord.Reference)
			}
			if br := p.bookingBridge(); br != nil {
				var bErr error
				pdfBytes, bErr = br.RenderTicketOrInvoicePDF(r.Context(), "invoice", claims.SubjectID)
				if bErr != nil {
					http.Error(w, bErr.Error(), http.StatusInternalServerError)
					return
				}
			} else if isAppt {
				pdfBytes = RenderMinimalBookingInvoicePDF(
					"Booking Tax Receipt / Invoice — "+appt.Reference,
					appt.Reference, appt.CustomerName, appt.CustomerEmail,
					appt.ServiceTitle+" ("+appt.StartUTC.UTC().Format("2006-01-02 15:04 UTC")+")",
					appt.TotalMinor, appt.PaidMinor, appt.RefundedMinor, appt.Currency, appt.Status,
				)
			} else {
				pdfBytes = RenderMinimalBookingInvoicePDF(
					"Event Order Tax Receipt / Invoice — "+ord.Reference,
					ord.Reference, ord.BuyerName, ord.BuyerEmail,
					ord.EventTitle+" ("+ord.OccurrenceKey+")",
					ord.TotalMinor, ord.PaidMinor, ord.RefundedMinor, ord.Currency, ord.Status,
				)
			}
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="invoice-%s.pdf"`, firstNonEmpty(refSlug, "receipt")))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(pdfBytes)
			}
			return

		case "ticket.pdf", "ticket":
			if !isOrd {
				http.NotFound(w, r)
				return
			}
			ticketID := strings.TrimSpace(r.URL.Query().Get("ticket_id"))
			if ticketID == "" && len(ord.TicketIDs) == 1 {
				ticketID = ord.TicketIDs[0]
			}
			if ticketID == "" || !slices.Contains(ord.TicketIDs, ticketID) {
				http.Error(w, "forbidden: ticket does not belong to this portal order", http.StatusForbidden)
				return
			}
			p.cms.mu.RLock()
			tkt, okTkt := p.cms.BookingTickets[ticketID]
			p.cms.mu.RUnlock()
			if !okTkt {
				http.NotFound(w, r)
				return
			}
			var pdfBytes []byte
			if br := p.bookingBridge(); br != nil {
				var bErr error
				pdfBytes, bErr = br.RenderTicketOrInvoicePDF(r.Context(), "ticket", tkt.ID)
				if bErr != nil {
					http.Error(w, bErr.Error(), http.StatusInternalServerError)
					return
				}
			} else {
				pdfBytes = RenderMinimalBookingInvoicePDF(
					"Cryptographic Event Ticket — "+tkt.VerificationCode,
					tkt.VerificationCode, tkt.AttendeeName, tkt.AttendeeEmail,
					ord.EventTitle+" — "+firstNonEmpty(tkt.TierName, "General")+" "+tkt.SeatID+" ("+tkt.OccurrenceKey+")",
					ord.TotalMinor, ord.PaidMinor, ord.RefundedMinor, ord.Currency, tkt.Status,
				)
			}
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="ticket-%s.pdf"`, firstNonEmpty(Slugify(tkt.VerificationCode), "pass")))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(pdfBytes)
			}
			return

		default:
			http.NotFound(w, r)
			return
		}
	}

	renderStatus := http.StatusOK
	var portalErrMsg string

	if r.Method == http.MethodPost {
		if !p.v12VerifyPortalPOST(w, r, token) {
			return
		}
		act := r.FormValue("portal_action")
		switch act {
		case "cancel_appointment":
			if claims.Kind == "waitlist" {
				http.Error(w, "forbidden: waitlist token cannot cancel appointment", http.StatusForbidden)
				return
			}
			if _, _, cErr := p.CancelBookingAppointment(r.Context(), claims.SubjectID, time.Now().UTC()); cErr != nil {
				renderStatus = http.StatusConflict
				portalErrMsg = cErr.Error()
			}
		case "reschedule_appointment":
			if claims.Kind == "waitlist" {
				http.Error(w, "forbidden: waitlist token cannot reschedule appointment", http.StatusForbidden)
				return
			}
			ns, pErr := time.Parse(time.RFC3339, strings.TrimSpace(r.FormValue("new_start_utc")))
			if pErr != nil {
				renderStatus = http.StatusBadRequest
				portalErrMsg = "Please choose a valid RFC3339 appointment slot to reschedule."
			} else if _, rErr := p.RescheduleBookingAppointment(r.Context(), claims.SubjectID, ns); rErr != nil {
				renderStatus = http.StatusConflict
				portalErrMsg = rErr.Error()
			}
		case "cancel_order":
			if claims.Kind == "waitlist" {
				http.Error(w, "forbidden: waitlist token cannot cancel order", http.StatusForbidden)
				return
			}
			if _, _, cErr := p.CancelBookingTicketOrder(r.Context(), claims.SubjectID, time.Now().UTC()); cErr != nil {
				renderStatus = http.StatusConflict
				portalErrMsg = cErr.Error()
			}
		case "transfer_ticket":
			ticketID := strings.TrimSpace(r.FormValue("ticket_id"))
			p.cms.mu.RLock()
			ord, okOrd := p.cms.BookingOrders[claims.SubjectID]
			ownsTicket := claims.Kind != "waitlist" && okOrd && slices.Contains(ord.TicketIDs, ticketID)
			p.cms.mu.RUnlock()
			if !ownsTicket {
				http.Error(w, "forbidden: ticket does not belong to this portal order", http.StatusForbidden)
				return
			}
			if _, tErr := p.TransferBookingTicket(ticketID, r.FormValue("new_name"), r.FormValue("new_email")); tErr != nil {
				renderStatus = http.StatusConflict
				portalErrMsg = tErr.Error()
			}
		case "claim_waitlist":
			p.cms.mu.RLock()
			wl, okWL := p.cms.BookingWaitlist[claims.SubjectID]
			p.cms.mu.RUnlock()
			if !okWL {
				http.NotFound(w, r)
				return
			}
			claimTok := wl.ClaimToken
			if claims.Kind == "waitlist" {
				claimTok = token
			}
			if wl.Status != "offered" || strings.TrimSpace(claimTok) == "" {
				renderStatus = http.StatusConflict
				portalErrMsg = "This waitlist entry does not currently have an active Priority Claim Hold offer."
			} else {
				var seatIDs []string
				for _, s := range strings.Split(r.FormValue("seat_ids"), ",") {
					if strings.TrimSpace(s) != "" {
						seatIDs = append(seatIDs, strings.TrimSpace(s))
					}
				}
				buyerName := firstNonEmpty(strings.TrimSpace(r.FormValue("buyer_name")), wl.CustomerName)
				buyerEmail := firstNonEmpty(strings.TrimSpace(r.FormValue("buyer_email")), wl.CustomerEmail)
				ord, _, cErr := p.ConfirmBookingTicketOrder(r.Context(), ConfirmTicketOrderInput{
					TenantID:      wl.TenantID,
					WaitlistToken: claimTok,
					EventID:       wl.EventID,
					OccurrenceKey: wl.OccurrenceKey,
					SeatIDs:       seatIDs,
					PromoCode:     r.FormValue("promo_code"),
					BuyerName:     buyerName,
					BuyerEmail:    buyerEmail,
					BuyerTimeZone: firstNonEmpty(r.FormValue("buyer_timezone"), "UTC"),
					PaymentRef:    r.FormValue("payment_ref"),
				})
				if cErr != nil {
					renderStatus = http.StatusConflict
					var verr *ValidationError
					if errors.As(cErr, &verr) {
						renderStatus = http.StatusUnprocessableEntity
					}
					portalErrMsg = cErr.Error()
				} else {
					http.Redirect(w, r, pathHref("/portal/"+ord.PortalToken), http.StatusSeeOther)
					return
				}
			}
		default:
			renderStatus = http.StatusBadRequest
			portalErrMsg = "Unknown customer portal action."
		}
		if portalErrMsg == "" {
			http.Redirect(w, r, pathHref("/portal/"+token), http.StatusSeeOther)
			return
		}
	}

	p.cms.mu.RLock()
	appt, isAppt := p.cms.BookingAppointments[claims.SubjectID]
	ord, isOrd := p.cms.BookingOrders[claims.SubjectID]
	rsvp, isRSVP := p.cms.BookingRSVPs[claims.SubjectID]
	wl, isWaitlist := p.cms.BookingWaitlist[claims.SubjectID]
	if claims.Kind == "waitlist" {
		isAppt, isOrd, isRSVP = false, false, false
	}
	var apptSvc BookingService
	if isAppt {
		apptSvc = p.cms.BookingServices[appt.ServiceID]
	}
	var wlEvent BookingEventSeries
	if isWaitlist {
		wlEvent = p.cms.BookingEvents[wl.EventID]
	}
	var ordTickets []BookingIssuedTicket
	if isOrd {
		for _, tid := range ord.TicketIDs {
			if t, ok := p.cms.BookingTickets[tid]; ok {
				ordTickets = append(ordTickets, t)
			}
		}
	}
	p.cms.mu.RUnlock()

	csrfTok := p.IssueBookingPortalCSRFToken(token)
	portalActionURL := html.EscapeString(pathHref("/portal/" + token))

	var b strings.Builder
	b.WriteString(`<section class="rg-customer-portal"><h1>Customer Self-Service Portal</h1>`)
	if portalErrMsg != "" {
		fmt.Fprintf(&b, `<div class="wp-notice-banner" role="alert">%s</div>`, html.EscapeString(portalErrMsg))
	}
	switch {
	case isAppt:
		refundEst, pct := ComputeCancellationRefundMinor(appt.PaidMinor, appt.StartUTC, time.Now().UTC())
		fmt.Fprintf(&b, `<h2>%s (<code>%s</code>)</h2><p>Status: <strong>%s</strong> &middot; Start: %s</p>`,
			html.EscapeString(appt.ServiceTitle), html.EscapeString(appt.Reference), html.EscapeString(appt.Status), appt.StartUTC.UTC().Format("2006-01-02 15:04 UTC"))
		fmt.Fprintf(&b, `<p class="wp-taxonomy-chips"><a class="wp-taxonomy-chip" href="%s">Download .ics Invite</a> <a class="wp-taxonomy-chip" href="%s">Download PDF Invoice</a></p>`,
			html.EscapeString(pathHref("/portal/"+token+"/invite.ics")),
			html.EscapeString(pathHref("/portal/"+token+"/invoice.pdf")))
		if appt.VirtualJoinURL != "" && IsSafeHrefOrSrc(appt.VirtualJoinURL) {
			fmt.Fprintf(&b, `<p><a class="wp-site-btn" href="%s">Join Signed WebRTC Virtual Room &rarr;</a></p>`, html.EscapeString(appt.VirtualJoinURL))
		}
		if appt.Status != "cancelled" {
			visTZ := firstNonEmpty(appt.CustomerTimeZone, "UTC")
			if _, tzErr := LoadBookingLocation(visTZ); tzErr != nil {
				visTZ = "UTC"
			}
			slots, _ := p.SearchBookingAvailableSlots(BookingAvailabilityQuery{
				TenantID:             appt.TenantID,
				ServiceID:            appt.ServiceID,
				Mode:                 appt.SchedulingMode,
				LocationID:           appt.LocationID,
				SelectedExtras:       appt.SelectedExtraIDs,
				VisitorTimeZone:      visTZ,
				WindowStartUTC:       time.Now().UTC(),
				WindowEndUTC:         time.Now().UTC().Add(7 * 24 * time.Hour),
				ExcludeAppointmentID: appt.ID,
			})
			cutoffMins := apptSvc.MinRescheduleNoticeMins
			if cutoffMins <= 0 {
				cutoffMins = apptSvc.MinNoticeMins
			}
			b.WriteString(`<section class="rg-portal-reschedule-box"><h3>1-Click Reschedule</h3>`)
			if cutoffMins > 0 {
				fmt.Fprintf(&b, `<p class="description">Minimum reschedule notice cutoff: <strong>%d minutes</strong> prior to scheduled start.</p>`, cutoffMins)
			}
			fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-reschedule-form"><input type="hidden" name="_portal_csrf" value="%s"><input type="hidden" name="portal_action" value="reschedule_appointment">`,
				portalActionURL, html.EscapeString(csrfTok))
			var candidateSlots []BookingAvailableSlot
			for _, sl := range slots {
				if !sl.StartUTC.Equal(appt.StartUTC) {
					candidateSlots = append(candidateSlots, sl)
				}
			}
			if len(candidateSlots) > 0 {
				b.WriteString(`<p><label for="portal-resched-slot">Choose New Available Slot</label> <select id="portal-resched-slot" name="new_start_utc">`)
				for i, sl := range candidateSlots {
					if i >= 16 {
						break
					}
					fmt.Fprintf(&b, `<option value="%s">%s (%s)</option>`,
						html.EscapeString(sl.StartUTC.Format(time.RFC3339)),
						html.EscapeString(sl.VisitorLocal),
						html.EscapeString(sl.StartUTC.UTC().Format("2006-01-02 15:04 UTC")))
				}
				b.WriteString(`</select></p>`)
			} else {
				b.WriteString(`<p><label for="portal-resched-slot">New Start Time (RFC3339 UTC)</label> <input id="portal-resched-slot" name="new_start_utc" type="text" placeholder="2027-01-15T14:00:00Z" required></p>`)
			}
			b.WriteString(`<p><button type="submit" class="wp-site-btn">Reschedule Appointment</button></p></form></section>`)

			fmt.Fprintf(&b, `<p class="description">Cancellation refund policy preview: <strong>%d%% (%d %s)</strong> based on current lead time.</p>`, pct, refundEst, html.EscapeString(appt.Currency))
			fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_portal_csrf" value="%s"><input type="hidden" name="portal_action" value="cancel_appointment"><button type="submit" class="wp-site-btn">Cancel Appointment</button></form>`,
				portalActionURL, html.EscapeString(csrfTok))
		}

	case isOrd:
		fmt.Fprintf(&b, `<h2>%s — Order <code>%s</code></h2><p>Status: <strong>%s</strong> &middot; Paid: %d %s</p>`,
			html.EscapeString(ord.EventTitle), html.EscapeString(ord.Reference), html.EscapeString(ord.Status), ord.PaidMinor, html.EscapeString(ord.Currency))
		fmt.Fprintf(&b, `<p class="wp-taxonomy-chips"><a class="wp-taxonomy-chip" href="%s">Download .ics Event Invite</a> <a class="wp-taxonomy-chip" href="%s">Download PDF Invoice</a></p>`,
			html.EscapeString(pathHref("/portal/"+token+"/invite.ics")),
			html.EscapeString(pathHref("/portal/"+token+"/invoice.pdf")))
		for _, t := range ordTickets {
			qrSVG, _ := RenderBookingQRCodeSVG(t.QRToken, "Ticket "+t.VerificationCode)
			fmt.Fprintf(&b, `<div class="rg-portal-ticket-card"><div><h3>%s %s</h3><p>Attendee: <strong>%s</strong> (%s)<br>Verification Code: <code>%s</code> &middot; Status: %s</p>`,
				html.EscapeString(t.TierName), html.EscapeString(t.SeatID), html.EscapeString(t.AttendeeName), html.EscapeString(t.AttendeeEmail),
				html.EscapeString(t.VerificationCode), html.EscapeString(t.Status))
			fmt.Fprintf(&b, `<p><a class="wp-taxonomy-chip" href="%s">Download PDF 1.7 Ticket</a></p>`,
				html.EscapeString(pathHref("/portal/"+token+"/ticket.pdf")+"?ticket_id="+url.QueryEscape(t.ID)))
			if !t.CheckedIn && t.Status == "valid" {
				fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-transfer-form"><input type="hidden" name="_portal_csrf" value="%s"><input type="hidden" name="portal_action" value="transfer_ticket"><input type="hidden" name="ticket_id" value="%s"><input name="new_name" aria-label="Transfer to Name" type="text" placeholder="Transfer to Name" required> <input name="new_email" aria-label="New Attendee Email" type="email" placeholder="New Email" required> <button type="submit" class="wp-site-btn">Transfer Ticket</button></form>`,
					portalActionURL, html.EscapeString(csrfTok), html.EscapeString(t.ID))
			}
			b.WriteString(`</div><div>` + qrSVG + `</div></div>`)
		}
		if ord.Status == "confirmed" {
			fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_portal_csrf" value="%s"><input type="hidden" name="portal_action" value="cancel_order"><button type="submit" class="wp-site-btn">Cancel Order &amp; Release Seats</button></form>`,
				portalActionURL, html.EscapeString(csrfTok))
		}

	case isWaitlist:
		evTitle := firstNonEmpty(wlEvent.Title, wl.EventID)
		fmt.Fprintf(&b, `<h2>Priority Waitlist — %s</h2><p>Attendee: <strong>%s</strong> (%s) &middot; Quantity: %d &middot; Status: <strong>%s</strong></p>`,
			html.EscapeString(evTitle), html.EscapeString(wl.CustomerName), html.EscapeString(wl.CustomerEmail), wl.Quantity, html.EscapeString(wl.Status))
		if wl.OfferExpiresAt != nil {
			fmt.Fprintf(&b, `<p>Priority Claim Window Expires: <strong>%s</strong></p>`, wl.OfferExpiresAt.UTC().Format("2006-01-02 15:04 UTC"))
		}
		if wl.Status == "offered" {
			fmt.Fprintf(&b, `<section class="rg-waitlist-claim-box"><h3>Spot Reserved — Claim Your Ticket(s) Now</h3><form method="post" action="%s"><input type="hidden" name="_portal_csrf" value="%s"><input type="hidden" name="portal_action" value="claim_waitlist">`,
				portalActionURL, html.EscapeString(csrfTok))
			if seatingSVG := p.RenderBookingVenueSeatingSVG(wl.EventID, wl.OccurrenceKey); seatingSVG != "" {
				b.WriteString(seatingSVG)
				b.WriteString(`<p><label for="wl-claim-seats">Seat ID(s) (e.g. A-1)</label> <input id="wl-claim-seats" name="seat_ids" type="text" placeholder="A-1"></p>`)
			}
			fmt.Fprintf(&b, `<p><label for="wl-claim-name">Attendee Name</label> <input id="wl-claim-name" name="buyer_name" type="text" value="%s" required></p>`, html.EscapeString(wl.CustomerName))
			fmt.Fprintf(&b, `<p><label for="wl-claim-email">Attendee Email</label> <input id="wl-claim-email" name="buyer_email" type="email" value="%s" required></p>`, html.EscapeString(wl.CustomerEmail))
			b.WriteString(`<p><label for="wl-claim-pay">Payment Reference (if paid tier)</label> <input id="wl-claim-pay" name="payment_ref" type="text"></p>`)
			b.WriteString(`<p><button type="submit" class="wp-site-btn">Claim Waitlist Offer &rarr;</button></p></form></section>`)
		}

	case isRSVP:
		fmt.Fprintf(&b, `<h2>RSVP Confirmed</h2><p>Attendee: <strong>%s</strong> &middot; Response: <strong>%s</strong></p>`,
			html.EscapeString(rsvp.AttendeeName), html.EscapeString(rsvp.Response))
		fmt.Fprintf(&b, `<p><a class="wp-taxonomy-chip" href="%s">Download .ics Event Invite</a></p>`,
			html.EscapeString(pathHref("/portal/"+token+"/invite.ics")))

	default:
		b.WriteString(`<p>Record not found.</p>`)
	}
	b.WriteString(`</section>`)
	renderDoc(renderStatus, "Customer Portal", "", "", "", b.String())
}

func (p *Panel) servePublicProviderPortal(
	w http.ResponseWriter,
	r *http.Request,
	token string,
	pathHref func(string) string,
	renderDoc func(status int, pageTitle, extraHead, editType, editID, mainHTML string),
) {
	claims, err := p.VerifyBookingToken(token, "provider", time.Now().UTC())
	if err != nil {
		http.Error(w, "invalid provider portal token", http.StatusForbidden)
		return
	}
	p.cms.mu.RLock()
	pvCheck, okPv := p.cms.BookingProviders[claims.SubjectID]
	p.cms.mu.RUnlock()
	if !okPv {
		http.NotFound(w, r)
		return
	}
	if claims.Nonce != "" && pvCheck.FeedSecretNonce != "" && claims.Nonce != pvCheck.FeedSecretNonce {
		http.Error(w, "revoked provider portal token", http.StatusForbidden)
		return
	}

	renderStatus := http.StatusOK
	var portalErrMsg string

	if r.Method == http.MethodPost {
		if !p.v12VerifyPortalPOST(w, r, token) {
			return
		}
		if explicitPv := strings.TrimSpace(r.FormValue("provider_id")); explicitPv != "" && explicitPv != claims.SubjectID {
			http.Error(w, "forbidden: cannot modify another provider's schedule", http.StatusForbidden)
			return
		}
		act := strings.TrimSpace(r.FormValue("portal_action"))
		switch act {
		case "update_working_hours":
			days := []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}
			var nextShifts map[string][]BookingShiftWindow
			if rawJSON := strings.TrimSpace(r.FormValue("weekly_shifts_json")); rawJSON != "" {
				if jErr := json.Unmarshal([]byte(rawJSON), &nextShifts); jErr != nil {
					renderStatus = http.StatusUnprocessableEntity
					portalErrMsg = "Invalid weekly_shifts_json payload."
				}
			} else {
				fullForm := r.FormValue("_hours_form") == "1"
				p.cms.mu.RLock()
				curPv := p.cms.BookingProviders[claims.SubjectID]
				nextShifts = make(map[string][]BookingShiftWindow, 7)
				if !fullForm {
					for dk, sl := range curPv.WeeklyShifts {
						nextShifts[dk] = slices.Clone(sl)
					}
				}
				p.cms.mu.RUnlock()

				for _, day := range days {
					if compact := strings.TrimSpace(r.FormValue("day_" + day + "_shifts")); compact != "" {
						var winList []BookingShiftWindow
						for _, seg := range strings.Split(compact, ",") {
							seg = strings.TrimSpace(seg)
							if seg == "" {
								continue
							}
							st, en, okCut := strings.Cut(seg, "-")
							st, en = strings.TrimSpace(st), strings.TrimSpace(en)
							if !okCut || !v12ValidClockHHMM(st) || !v12ValidEndClockHHMM(en) || st >= en {
								renderStatus = http.StatusUnprocessableEntity
								portalErrMsg = fmt.Sprintf("Invalid working hours window %q for %s (expected HH:MM-HH:MM with start < end).", seg, day)
								break
							}
							winList = append(winList, BookingShiftWindow{StartClock: st, EndClock: en})
						}
						if portalErrMsg != "" {
							break
						}
						nextShifts[day] = winList
						continue
					}
					enVal := r.FormValue("day_" + day + "_enabled")
					closedVal := r.FormValue("day_" + day + "_closed")
					stClock := strings.TrimSpace(r.FormValue("day_" + day + "_start"))
					endClock := strings.TrimSpace(r.FormValue("day_" + day + "_end"))
					extraShifts := strings.TrimSpace(r.FormValue("day_" + day + "_extra_shifts"))
					if closedVal == "1" || (fullForm && enVal != "1") {
						delete(nextShifts, day)
						continue
					}
					if enVal == "1" || (!fullForm && (stClock != "" || endClock != "" || extraShifts != "")) {
						if !v12ValidClockHHMM(stClock) || !v12ValidEndClockHHMM(endClock) || stClock >= endClock {
							renderStatus = http.StatusUnprocessableEntity
							portalErrMsg = fmt.Sprintf("Invalid working hours for %s: start (%s) must precede end (%s) in HH:MM format.", day, stClock, endClock)
							break
						}
						winList := []BookingShiftWindow{{StartClock: stClock, EndClock: endClock}}
						if extraShifts != "" {
							for _, seg := range strings.Split(extraShifts, ",") {
								seg = strings.TrimSpace(seg)
								if seg == "" {
									continue
								}
								est, een, okCut := strings.Cut(seg, "-")
								est, een = strings.TrimSpace(est), strings.TrimSpace(een)
								if !okCut || !v12ValidClockHHMM(est) || !v12ValidEndClockHHMM(een) || est >= een {
									renderStatus = http.StatusUnprocessableEntity
									portalErrMsg = fmt.Sprintf("Invalid split shift %q for %s (expected HH:MM-HH:MM with start < end).", seg, day)
									break
								}
								winList = append(winList, BookingShiftWindow{StartClock: est, EndClock: een})
							}
							if portalErrMsg != "" {
								break
							}
						}
						nextShifts[day] = winList
					}
				}
			}
			if portalErrMsg == "" {
				validDays := map[string]bool{
					"monday": true, "tuesday": true, "wednesday": true, "thursday": true,
					"friday": true, "saturday": true, "sunday": true,
				}
				for dk, wins := range nextShifts {
					if !validDays[dk] {
						renderStatus = http.StatusUnprocessableEntity
						portalErrMsg = fmt.Sprintf("Unknown weekday %q in working hours.", dk)
						break
					}
					sortedWins := slices.Clone(wins)
					for _, win := range sortedWins {
						if !v12ValidClockHHMM(win.StartClock) || !v12ValidEndClockHHMM(win.EndClock) || win.StartClock >= win.EndClock {
							renderStatus = http.StatusUnprocessableEntity
							portalErrMsg = fmt.Sprintf("Invalid shift %s-%s on %s.", win.StartClock, win.EndClock, dk)
							break
						}
					}
					if portalErrMsg != "" {
						break
					}
					sort.Slice(sortedWins, func(i, j int) bool {
						if sortedWins[i].StartClock != sortedWins[j].StartClock {
							return sortedWins[i].StartClock < sortedWins[j].StartClock
						}
						return sortedWins[i].EndClock < sortedWins[j].EndClock
					})
					for i := 1; i < len(sortedWins); i++ {
						if sortedWins[i].StartClock < sortedWins[i-1].EndClock {
							renderStatus = http.StatusUnprocessableEntity
							portalErrMsg = fmt.Sprintf("Overlapping working hour shifts %s-%s and %s-%s on %s.",
								sortedWins[i-1].StartClock, sortedWins[i-1].EndClock, sortedWins[i].StartClock, sortedWins[i].EndClock, dk)
							break
						}
					}
					if portalErrMsg != "" {
						break
					}
					nextShifts[dk] = sortedWins
				}
			}
			if portalErrMsg == "" {
				p.cms.mu.Lock()
				if pv, ok := p.cms.BookingProviders[claims.SubjectID]; ok {
					pv.WeeklyShifts = nextShifts
					pv.UpdatedAt = time.Now().UTC()
					p.cms.BookingProviders[pv.ID] = pv
					_ = p.cms.persistLocked()
				}
				p.cms.mu.Unlock()
				_, _ = p.v10InvalidateTags(r.Context(), []string{"calendar:public"})
			}

		case "save_client_notes":
			apptID := strings.TrimSpace(r.FormValue("appointment_id"))
			notes := strings.TrimSpace(firstNonEmpty(r.FormValue("provider_notes"), firstNonEmpty(r.FormValue("client_notes"), r.FormValue("notes"))))
			if len(notes) > 8192 {
				notes = notes[:8192]
			}
			p.bookingMu.Lock()
			p.cms.mu.Lock()
			appt, okAppt := p.cms.BookingAppointments[apptID]
			if !okAppt {
				p.cms.mu.Unlock()
				p.bookingMu.Unlock()
				http.NotFound(w, r)
				return
			}
			if !slices.Contains(appt.ProviderIDs, claims.SubjectID) {
				p.cms.mu.Unlock()
				p.bookingMu.Unlock()
				http.Error(w, "forbidden: appointment is not assigned to this provider", http.StatusForbidden)
				return
			}
			appt.ProviderNotes = notes
			appt.UpdatedAt = time.Now().UTC()
			p.cms.BookingAppointments[appt.ID] = appt
			_ = p.cms.persistLocked()
			p.cms.mu.Unlock()
			p.bookingMu.Unlock()

		case "add_holiday", "":
			hol := strings.TrimSpace(r.FormValue("holiday_date"))
			if _, dErr := time.Parse("2006-01-02", hol); dErr != nil {
				renderStatus = http.StatusUnprocessableEntity
				portalErrMsg = "Please enter a valid YYYY-MM-DD holiday date."
			} else {
				p.cms.mu.Lock()
				if pv, ok := p.cms.BookingProviders[claims.SubjectID]; ok {
					if !slices.Contains(pv.Holidays, hol) {
						pv.Holidays = append(pv.Holidays, hol)
						sort.Strings(pv.Holidays)
						p.cms.BookingProviders[pv.ID] = pv
						_ = p.cms.persistLocked()
					}
				}
				p.cms.mu.Unlock()
				_, _ = p.v10InvalidateTags(r.Context(), []string{"calendar:public"})
			}

		default:
			renderStatus = http.StatusBadRequest
			portalErrMsg = "Unknown provider portal action."
		}
		if portalErrMsg == "" {
			http.Redirect(w, r, pathHref("/provider/"+token), http.StatusSeeOther)
			return
		}
	}

	p.cms.mu.RLock()
	pv, ok := p.cms.BookingProviders[claims.SubjectID]
	var assigned []BookingAppointment
	for _, a := range p.cms.BookingAppointments {
		if a.Status != "cancelled" && slices.Contains(a.ProviderIDs, pv.ID) {
			assigned = append(assigned, a)
		}
	}
	p.cms.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	sort.Slice(assigned, func(i, j int) bool { return assigned[i].StartUTC.Before(assigned[j].StartUTC) })

	csrfTok := p.IssueBookingPortalCSRFToken(token)
	providerActionURL := html.EscapeString(pathHref("/provider/" + token))

	var b strings.Builder
	fmt.Fprintf(&b, `<section class="rg-provider-portal"><h1>Staff &amp; Host Schedule — %s</h1><p>TimeZone: <code>%s</code></p>`,
		html.EscapeString(pv.Name), html.EscapeString(pv.TimeZone))
	if portalErrMsg != "" {
		fmt.Fprintf(&b, `<div class="wp-notice-banner" role="alert">%s</div>`, html.EscapeString(portalErrMsg))
	}
	b.WriteString(`<h2>Assigned Appointments &amp; Client Intake Notes</h2><table class="cms-table"><thead><tr><th scope="col">Time (UTC)</th><th scope="col">Service</th><th scope="col">Customer &amp; Intake</th><th scope="col">Virtual Room</th><th scope="col">Provider Notes</th></tr></thead><tbody>`)
	for _, a := range assigned {
		joinCell := "In-Person"
		if a.VirtualHostURL != "" && IsSafeHrefOrSrc(a.VirtualHostURL) {
			joinCell = fmt.Sprintf(`<a href="%s">Launch Host Room</a>`, html.EscapeString(a.VirtualHostURL))
		}
		var intakeHTML strings.Builder
		if len(a.IntakeFields) > 0 {
			keys := make([]string, 0, len(a.IntakeFields))
			for k := range a.IntakeFields {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			intakeHTML.WriteString(`<ul class="rg-intake-summary-list">`)
			for _, k := range keys {
				fmt.Fprintf(&intakeHTML, `<li><strong>%s:</strong> %s</li>`, html.EscapeString(k), html.EscapeString(fmt.Sprint(a.IntakeFields[k])))
			}
			intakeHTML.WriteString(`</ul>`)
		}
		noteInputID := "pv-note-" + html.EscapeString(a.ID)
		fmt.Fprintf(&b, `<tr><td>%s</td><td>%s</td><td>%s (%s)%s</td><td>%s</td><td><form method="post" action="%s" class="rg-provider-notes-form"><input type="hidden" name="_portal_csrf" value="%s"><input type="hidden" name="portal_action" value="save_client_notes"><input type="hidden" name="appointment_id" value="%s"><label class="screen-reader-text" for="%s">Notes for %s</label><textarea id="%s" name="provider_notes" rows="2">%s</textarea> <button type="submit" class="wp-site-btn">Save Notes</button></form></td></tr>`,
			a.StartUTC.UTC().Format("2006-01-02 15:04"),
			html.EscapeString(a.ServiceTitle),
			html.EscapeString(a.CustomerName),
			html.EscapeString(a.CustomerEmail),
			intakeHTML.String(),
			joinCell,
			providerActionURL,
			html.EscapeString(csrfTok),
			html.EscapeString(a.ID),
			noteInputID,
			html.EscapeString(a.CustomerName),
			noteInputID,
			html.EscapeString(a.ProviderNotes))
	}
	if len(assigned) == 0 {
		b.WriteString(`<tr><td colspan="5">No upcoming assigned appointments.</td></tr>`)
	}
	b.WriteString(`</tbody></table>`)

	// Self-service Weekly Working Hours editor (scoped strictly to pv.ID)
	fmt.Fprintf(&b, `<h2>My Weekly Working Hours</h2><form method="post" action="%s" class="rg-provider-hours-form"><input type="hidden" name="_portal_csrf" value="%s"><input type="hidden" name="portal_action" value="update_working_hours"><input type="hidden" name="_hours_form" value="1">`,
		providerActionURL, html.EscapeString(csrfTok))
	b.WriteString(`<table class="cms-table"><thead><tr><th scope="col">Day</th><th scope="col">Working</th><th scope="col">Start</th><th scope="col">End</th><th scope="col">Additional Split Shifts</th></tr></thead><tbody>`)
	for _, day := range []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"} {
		wins := pv.WeeklyShifts[day]
		checked := ""
		stVal, enVal := "09:00", "17:00"
		var extraVal string
		if len(wins) > 0 {
			checked = " checked"
			stVal = firstNonEmpty(wins[0].StartClock, "09:00")
			enVal = firstNonEmpty(wins[0].EndClock, "17:00")
			if len(wins) > 1 {
				extraParts := make([]string, 0, len(wins)-1)
				for _, ew := range wins[1:] {
					extraParts = append(extraParts, ew.StartClock+"-"+ew.EndClock)
				}
				extraVal = strings.Join(extraParts, ", ")
			}
		}
		dayLabel := strings.ToUpper(day[:1]) + day[1:]
		fmt.Fprintf(&b, `<tr><td>%s</td><td><input id="wh-en-%s" type="checkbox" name="day_%s_enabled" value="1"%s><label class="screen-reader-text" for="wh-en-%s">Enable %s</label></td><td><label class="screen-reader-text" for="wh-st-%s">%s Start</label><input id="wh-st-%s" type="time" name="day_%s_start" value="%s"></td><td><label class="screen-reader-text" for="wh-ed-%s">%s End</label><input id="wh-ed-%s" type="time" name="day_%s_end" value="%s"></td><td><label class="screen-reader-text" for="wh-ex-%s">%s Additional Split Shifts</label><input id="wh-ex-%s" type="text" name="day_%s_extra_shifts" value="%s" placeholder="e.g. 13:00-17:00"></td></tr>`,
			dayLabel, day, day, checked, day, dayLabel, day, dayLabel, day, day, html.EscapeString(stVal), day, dayLabel, day, day, html.EscapeString(enVal), day, dayLabel, day, day, html.EscapeString(extraVal))
	}
	b.WriteString(`</tbody></table><p><button type="submit" class="wp-site-btn">Save Weekly Working Hours</button></p></form>`)

	fmt.Fprintf(&b, `<h2>Add Personal Time-Off / Holiday Date</h2><form method="post" action="%s"><input type="hidden" name="_portal_csrf" value="%s"><input type="hidden" name="portal_action" value="add_holiday"><label for="pv-toff">Date</label> <input id="pv-toff" name="holiday_date" type="date" required> <button type="submit" class="wp-site-btn">Add Blackout Date</button></form></section>`,
		providerActionURL, html.EscapeString(csrfTok))
	renderDoc(renderStatus, "Staff Portal — "+pv.Name, "", "", "", b.String())
}
