package booking

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	rawbooking "github.com/ericsonweah/rawgo/primitives/booking"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/search"
)

type bookingEventPageInfo struct {
	HasNextPage     bool
	HasPreviousPage bool
	StartCursor     any
	EndCursor       any
}

type bookingEventEdge struct {
	Cursor string
	Node   rawbooking.Event
}

type bookingEventConnection struct {
	Edges      []bookingEventEdge
	Nodes      []rawbooking.Event
	PageInfo   bookingEventPageInfo
	TotalCount int
}

func encodeBookingEventCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte("cursor:event:" + id))
}

func decodeBookingEventCursor(cur string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cur))
	if err != nil {
		raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(cur))
		if err != nil {
			return "", errors.New("booking/graphql: invalid cursor encoding")
		}
	}
	s := string(raw)
	if !strings.HasPrefix(s, "cursor:event:") {
		return "", errors.New("booking/graphql: malformed eventsConnection cursor")
	}
	id := strings.TrimPrefix(s, "cursor:event:")
	if id == "" {
		return "", errors.New("booking/graphql: empty eventsConnection cursor")
	}
	return id, nil
}

func (p *Pack) collectGraphQLEvents(ctx context.Context, stFilter string) ([]rawbooking.Event, error) {
	snap, err := p.Engine.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]rawbooking.Event, 0, len(snap.Events))
	seenID := make(map[string]bool, len(snap.Events))
	seenSlug := make(map[string]bool, len(snap.Events))
	for _, ev := range snap.Events {
		seenID[ev.ID] = true
		if ev.Slug != "" {
			seenSlug[ev.Slug] = true
		}
		if stFilter == "" || ev.Status == stFilter {
			out = append(out, ev)
		}
	}
	if p.AdminPanel != nil {
		for _, aev := range p.AdminPanel.ListBookingEvents("") {
			if seenID[aev.ID] || (aev.Slug != "" && seenSlug[aev.Slug]) {
				continue
			}
			if stFilter != "" && aev.Status != stFilter {
				continue
			}
			totalCap := aev.FireCodeCapacity
			if totalCap <= 0 {
				for _, t := range aev.TicketTiers {
					totalCap += t.Capacity
				}
			}
			out = append(out, rawbooking.Event{
				ID:            aev.ID,
				Slug:          aev.Slug,
				Title:         aev.Title,
				Summary:       aev.Summary,
				Status:        aev.Status,
				Format:        rawbooking.EventFormat(aev.Format),
				TotalCapacity: totalCap,
				Series: rawbooking.RecurrenceSeries{
					StartDate:  aev.Recurrence.StartDate,
					StartClock: aev.Recurrence.StartClock,
					Duration:   aev.Recurrence.Duration,
					TimeZone:   aev.Recurrence.TimeZone,
					RRULE:      aev.Recurrence.RRULE,
					ExDates:    slices.Clone(aev.Recurrence.ExDates),
				},
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// ============================================================================
// 6.7.A — GraphQL Queries & Mutations (primitives/graphql)
// ============================================================================

// BuildBookingGraphQLSchema constructs a GraphQL schema exposing:
// Queries: availableSlots, events, event, myBookings
// Mutations: createBookingHold, confirmBooking, rescheduleBooking, cancelBooking,
//
//	holdEventTickets, purchaseTickets, submitRSVP, checkInTicket
func (p *Pack) BuildBookingGraphQLSchema() (*graphql.Schema, error) {
	slotType := graphql.NewObject(graphql.ObjectConfig{
		Name: "AvailableSlot",
		Fields: graphql.FieldMap{
			"startUtc": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.AvailableSlot).StartUTC.Format(time.RFC3339), nil
			}},
			"endUtc": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.AvailableSlot).EndUTC.Format(time.RFC3339), nil
			}},
			"visitorLocalStart": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.AvailableSlot).VisitorLocalStart, nil
			}},
			"visitorDate": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.AvailableSlot).VisitorDate, nil
			}},
			"visitorTimezone": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.AvailableSlot).VisitorTimeZone, nil
			}},
			"remainingSpots": {Type: graphql.NewNonNull(graphql.GraphQLInt), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.AvailableSlot).RemainingSpots, nil
			}},
		},
	})

	eventType := graphql.NewObject(graphql.ObjectConfig{
		Name: "BookingEvent",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Event).ID, nil
			}},
			"slug": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Event).Slug, nil
			}},
			"title": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Event).Title, nil
			}},
			"status": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Event).Status, nil
			}},
			"format": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return string(rp.Source.(rawbooking.Event).Format), nil
			}},
			"timezone": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Event).Series.TimeZone, nil
			}},
			"rrule": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Event).Series.RRULE, nil
			}},
			"totalCapacity": {Type: graphql.NewNonNull(graphql.GraphQLInt), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Event).TotalCapacity, nil
			}},
		},
	})

	appointmentType := graphql.NewObject(graphql.ObjectConfig{
		Name: "AppointmentRecord",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Appointment).ID, nil
			}},
			"reference": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Appointment).Reference, nil
			}},
			"serviceId": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Appointment).ServiceID, nil
			}},
			"status": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Appointment).Status, nil
			}},
			"startUtc": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Appointment).StartUTC.Format(time.RFC3339), nil
			}},
			"customerEmail": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Appointment).CustomerEmail, nil
			}},
			"paymentStatus": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Appointment).PaymentStatus, nil
			}},
			"virtualRoomUrl": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Appointment).VirtualRoomURL, nil
			}},
			"sequence": {Type: graphql.NewNonNull(graphql.GraphQLInt), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Appointment).Sequence, nil
			}},
		},
	})

	holdType := graphql.NewObject(graphql.ObjectConfig{
		Name: "CheckoutHold",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Hold).ID, nil
			}},
			"kind": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Hold).Kind, nil
			}},
			"status": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Hold).Status, nil
			}},
			"expiresAtUtc": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.Hold).ExpiresAtUTC.Format(time.RFC3339), nil
			}},
		},
	})

	ticketOrderType := graphql.NewObject(graphql.ObjectConfig{
		Name: "TicketOrderRecord",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.TicketOrder).ID, nil
			}},
			"reference": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.TicketOrder).Reference, nil
			}},
			"status": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.TicketOrder).Status, nil
			}},
			"totalMinor": {Type: graphql.NewNonNull(graphql.GraphQLInt), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return int(rp.Source.(rawbooking.TicketOrder).TotalMinor), nil
			}},
		},
	})

	rsvpType := graphql.NewObject(graphql.ObjectConfig{
		Name: "RSVPOutcome",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.RSVPResponse).ID, nil
			}},
			"response": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.RSVPResponse).Response, nil
			}},
			"partySize": {Type: graphql.NewNonNull(graphql.GraphQLInt), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.RSVPResponse).PartySize, nil
			}},
		},
	})

	checkInType := graphql.NewObject(graphql.ObjectConfig{
		Name: "CheckInOutcome",
		Fields: graphql.FieldMap{
			"valid": {Type: graphql.NewNonNull(graphql.GraphQLBoolean), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.CheckInScanResult).Valid, nil
			}},
			"alertCode": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.CheckInScanResult).AlertCode, nil
			}},
			"message": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.CheckInScanResult).Message, nil
			}},
			"checkedInCount": {Type: graphql.NewNonNull(graphql.GraphQLInt), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(rawbooking.CheckInScanResult).CheckedInCount, nil
			}},
		},
	})

	pageInfoType := graphql.NewObject(graphql.ObjectConfig{
		Name: "PageInfo",
		Fields: graphql.FieldMap{
			"hasNextPage": {Type: graphql.NewNonNull(graphql.GraphQLBoolean), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(bookingEventPageInfo).HasNextPage, nil
			}},
			"hasPreviousPage": {Type: graphql.NewNonNull(graphql.GraphQLBoolean), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(bookingEventPageInfo).HasPreviousPage, nil
			}},
			"startCursor": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(bookingEventPageInfo).StartCursor, nil
			}},
			"endCursor": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(bookingEventPageInfo).EndCursor, nil
			}},
		},
	})

	eventEdgeType := graphql.NewObject(graphql.ObjectConfig{
		Name: "BookingEventEdge",
		Fields: graphql.FieldMap{
			"cursor": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(bookingEventEdge).Cursor, nil
			}},
			"node": {Type: graphql.NewNonNull(eventType), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(bookingEventEdge).Node, nil
			}},
		},
	})

	eventConnectionType := graphql.NewObject(graphql.ObjectConfig{
		Name: "BookingEventConnection",
		Fields: graphql.FieldMap{
			"edges": {Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(eventEdgeType))), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(bookingEventConnection).Edges, nil
			}},
			"nodes": {Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(eventType))), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(bookingEventConnection).Nodes, nil
			}},
			"pageInfo": {Type: graphql.NewNonNull(pageInfoType), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(bookingEventConnection).PageInfo, nil
			}},
			"totalCount": {Type: graphql.NewNonNull(graphql.GraphQLInt), Resolve: func(_ context.Context, rp graphql.ResolveParams) (any, error) {
				return rp.Source.(bookingEventConnection).TotalCount, nil
			}},
		},
	})

	queryObj := graphql.NewObject(graphql.ObjectConfig{
		Name: "Query",
		Fields: graphql.FieldMap{
			"availableSlots": {
				Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(slotType))),
				Args: graphql.ArgumentConfigMap{
					"serviceId":       {Type: graphql.GraphQLString},
					"linkId":          {Type: graphql.GraphQLString},
					"startUtc":        {Type: graphql.GraphQLString},
					"endUtc":          {Type: graphql.GraphQLString},
					"visitorTimezone": {Type: graphql.GraphQLString},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					svcID, _ := rp.Args["serviceId"].(string)
					linkID, _ := rp.Args["linkId"].(string)
					tz, _ := rp.Args["visitorTimezone"].(string)
					if tz == "" {
						tz = "UTC"
					}
					var ws, we time.Time
					if s, _ := rp.Args["startUtc"].(string); s != "" {
						ws, _ = time.Parse(time.RFC3339, s)
					}
					if s, _ := rp.Args["endUtc"].(string); s != "" {
						we, _ = time.Parse(time.RFC3339, s)
					}
					return p.Engine.SearchAvailableSlots(ctx, rawbooking.SlotSearchQuery{
						ServiceID:        svcID,
						SchedulingLinkID: linkID,
						WindowStartUTC:   ws,
						WindowEndUTC:     we,
						VisitorTimeZone:  tz,
					})
				},
			},
			"events": {
				Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(eventType))),
				Args: graphql.ArgumentConfigMap{
					"status": {Type: graphql.GraphQLString},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					stFilter, _ := rp.Args["status"].(string)
					return p.collectGraphQLEvents(ctx, stFilter)
				},
			},
			"eventsConnection": {
				Type: graphql.NewNonNull(eventConnectionType),
				Args: graphql.ArgumentConfigMap{
					"first":  {Type: graphql.GraphQLInt},
					"after":  {Type: graphql.GraphQLString},
					"status": {Type: graphql.GraphQLString},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					stFilter, _ := rp.Args["status"].(string)
					all, err := p.collectGraphQLEvents(ctx, stFilter)
					if err != nil {
						return nil, err
					}
					limit := 20
					if rawFirst, hasFirst := rp.Args["first"]; hasFirst && rawFirst != nil {
						fInt, ok := rawFirst.(int)
						if !ok {
							if f64, okF := rawFirst.(float64); okF {
								fInt = int(f64)
								ok = true
							}
						}
						if ok {
							if fInt < 0 {
								return nil, errors.New("booking/graphql: first must be >= 0")
							}
							limit = min(fInt, 100)
						}
					}
					startIdx := 0
					if afterRaw, _ := rp.Args["after"].(string); strings.TrimSpace(afterRaw) != "" {
						afterID, cErr := decodeBookingEventCursor(afterRaw)
						if cErr != nil {
							return nil, cErr
						}
						startIdx = len(all)
						for idx, ev := range all {
							if ev.ID == afterID {
								startIdx = idx + 1
								break
							}
							if ev.ID > afterID {
								startIdx = idx
								break
							}
						}
					}
					endIdx := min(startIdx+limit, len(all))
					window := all[startIdx:endIdx]
					edges := make([]bookingEventEdge, len(window))
					nodes := make([]rawbooking.Event, len(window))
					for i, ev := range window {
						edges[i] = bookingEventEdge{Cursor: encodeBookingEventCursor(ev.ID), Node: ev}
						nodes[i] = ev
					}
					var startCur, endCur any
					if len(edges) > 0 {
						startCur = edges[0].Cursor
						endCur = edges[len(edges)-1].Cursor
					}
					return bookingEventConnection{
						Edges:      edges,
						Nodes:      nodes,
						TotalCount: len(all),
						PageInfo: bookingEventPageInfo{
							HasNextPage:     endIdx < len(all),
							HasPreviousPage: startIdx > 0,
							StartCursor:     startCur,
							EndCursor:       endCur,
						},
					}, nil
				},
			},
			"event": {
				Type: eventType,
				Args: graphql.ArgumentConfigMap{
					"idOrSlug": {Type: graphql.NewNonNull(graphql.GraphQLString)},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					q, _ := rp.Args["idOrSlug"].(string)
					all, err := p.collectGraphQLEvents(ctx, "")
					if err != nil {
						return nil, err
					}
					for _, ev := range all {
						if ev.ID == q || ev.Slug == q {
							return ev, nil
						}
					}
					return nil, nil
				},
			},
			"myBookings": {
				Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(appointmentType))),
				Args: graphql.ArgumentConfigMap{
					"email": {Type: graphql.NewNonNull(graphql.GraphQLString)},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					email := strings.ToLower(strings.TrimSpace(fmt.Sprint(rp.Args["email"])))
					snap, err := p.Engine.Snapshot(ctx)
					if err != nil {
						return nil, err
					}
					var out []rawbooking.Appointment
					for _, a := range snap.Appointments {
						if strings.EqualFold(a.CustomerEmail, email) {
							out = append(out, a)
						}
					}
					sort.Slice(out, func(i, j int) bool { return out[i].StartUTC.Before(out[j].StartUTC) })
					return out, nil
				},
			},
		},
	})

	mutationObj := graphql.NewObject(graphql.ObjectConfig{
		Name: "Mutation",
		Fields: graphql.FieldMap{
			"createBookingHold": {
				Type: graphql.NewNonNull(holdType),
				Args: graphql.ArgumentConfigMap{
					"serviceId":      {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"startUtc":       {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"customerName":   {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"customerEmail":  {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"idempotencyKey": {Type: graphql.GraphQLString},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					st, err := time.Parse(time.RFC3339, fmt.Sprint(rp.Args["startUtc"]))
					if err != nil {
						return nil, err
					}
					idem, _ := rp.Args["idempotencyKey"].(string)
					h, err := p.Engine.CreateAppointmentHold(ctx, rawbooking.HoldAppointmentInput{
						ServiceID:      fmt.Sprint(rp.Args["serviceId"]),
						StartUTC:       st,
						CustomerName:   fmt.Sprint(rp.Args["customerName"]),
						CustomerEmail:  fmt.Sprint(rp.Args["customerEmail"]),
						IdempotencyKey: idem,
					})
					if err == nil {
						p.BroadcastRealtimeEvent(RealtimeEvent{Type: "slot.held", EntityID: h.ID, ServiceID: h.ServiceID, StartUTC: h.StartUTC.Format(time.RFC3339)})
					}
					return h, err
				},
			},
			"confirmBooking": {
				Type: graphql.NewNonNull(appointmentType),
				Args: graphql.ArgumentConfigMap{
					"holdId":           {Type: graphql.GraphQLString},
					"serviceId":        {Type: graphql.GraphQLString},
					"startUtc":         {Type: graphql.GraphQLString},
					"customerName":     {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"customerEmail":    {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"customerTimezone": {Type: graphql.GraphQLString},
					"paymentMode":      {Type: graphql.GraphQLString},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					var st time.Time
					if s, _ := rp.Args["startUtc"].(string); s != "" {
						st, _ = time.Parse(time.RFC3339, s)
					}
					holdID, _ := rp.Args["holdId"].(string)
					svcID, _ := rp.Args["serviceId"].(string)
					tz, _ := rp.Args["customerTimezone"].(string)
					if tz == "" {
						tz = "UTC"
					}
					pm, _ := rp.Args["paymentMode"].(string)
					res, err := p.CheckoutAppointment(ctx, AppointmentCheckoutRequest{
						PaymentMode: pm,
						Booking: rawbooking.ConfirmAppointmentInput{
							HoldID:           holdID,
							ServiceID:        svcID,
							StartUTC:         st,
							CustomerName:     fmt.Sprint(rp.Args["customerName"]),
							CustomerEmail:    fmt.Sprint(rp.Args["customerEmail"]),
							CustomerTimeZone: tz,
						},
					})
					if err != nil {
						return nil, err
					}
					return res.Appointment, nil
				},
			},
			"rescheduleBooking": {
				Type: graphql.NewNonNull(appointmentType),
				Args: graphql.ArgumentConfigMap{
					"appointmentId": {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"newStartUtc":   {Type: graphql.NewNonNull(graphql.GraphQLString)},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					st, err := time.Parse(time.RFC3339, fmt.Sprint(rp.Args["newStartUtc"]))
					if err != nil {
						return nil, err
					}
					return p.Engine.RescheduleAppointment(ctx, fmt.Sprint(rp.Args["appointmentId"]), st)
				},
			},
			"cancelBooking": {
				Type: graphql.NewNonNull(appointmentType),
				Args: graphql.ArgumentConfigMap{
					"appointmentId": {Type: graphql.NewNonNull(graphql.GraphQLString)},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					res, _, _, err := p.CancelAppointmentWithSettlement(ctx, "default", fmt.Sprint(rp.Args["appointmentId"]))
					if err != nil {
						return nil, err
					}
					return res.Appointment, nil
				},
			},
			"holdEventTickets": {
				Type: graphql.NewNonNull(holdType),
				Args: graphql.ArgumentConfigMap{
					"eventId":       {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"tierId":        {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"quantity":      {Type: graphql.NewNonNull(graphql.GraphQLInt)},
					"customerName":  {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"customerEmail": {Type: graphql.NewNonNull(graphql.GraphQLString)},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					qty, _ := rp.Args["quantity"].(int)
					if qty <= 0 {
						qty = 1
					}
					h, err := p.Engine.HoldEventTickets(ctx, rawbooking.HoldEventTicketsInput{
						EventID:        fmt.Sprint(rp.Args["eventId"]),
						TierQuantities: map[string]int{fmt.Sprint(rp.Args["tierId"]): qty},
						CustomerName:   fmt.Sprint(rp.Args["customerName"]),
						CustomerEmail:  fmt.Sprint(rp.Args["customerEmail"]),
					})
					if err == nil {
						p.BroadcastRealtimeEvent(RealtimeEvent{Type: "tickets.held", EntityID: h.ID, EventID: h.EventID})
					}
					return h, err
				},
			},
			"purchaseTickets": {
				Type: graphql.NewNonNull(ticketOrderType),
				Args: graphql.ArgumentConfigMap{
					"holdId":        {Type: graphql.GraphQLString},
					"eventId":       {Type: graphql.GraphQLString},
					"tierId":        {Type: graphql.GraphQLString},
					"quantity":      {Type: graphql.GraphQLInt},
					"buyerName":     {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"buyerEmail":    {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"buyerTimezone": {Type: graphql.GraphQLString},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					holdID, _ := rp.Args["holdId"].(string)
					evID, _ := rp.Args["eventId"].(string)
					tierID, _ := rp.Args["tierId"].(string)
					qty, _ := rp.Args["quantity"].(int)
					if qty <= 0 {
						qty = 1
					}
					tz, _ := rp.Args["buyerTimezone"].(string)
					if tz == "" {
						tz = "UTC"
					}
					var qtys map[string]int
					if tierID != "" {
						qtys = map[string]int{tierID: qty}
					}
					res, err := p.CheckoutEventTickets(ctx, TicketCheckoutRequest{
						Order: rawbooking.ConfirmTicketOrderInput{
							HoldID:         holdID,
							EventID:        evID,
							TierQuantities: qtys,
							BuyerName:      fmt.Sprint(rp.Args["buyerName"]),
							BuyerEmail:     fmt.Sprint(rp.Args["buyerEmail"]),
							BuyerTimeZone:  tz,
						},
					})
					if err != nil {
						return nil, err
					}
					return res.Order, nil
				},
			},
			"submitRSVP": {
				Type: graphql.NewNonNull(rsvpType),
				Args: graphql.ArgumentConfigMap{
					"eventId":       {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"attendeeName":  {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"attendeeEmail": {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"response":      {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"guests":        {Type: graphql.GraphQLInt},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					guests, _ := rp.Args["guests"].(int)
					rv, _, err := p.Engine.SubmitRSVP(ctx, rawbooking.RSVPResponse{
						EventID:       fmt.Sprint(rp.Args["eventId"]),
						AttendeeName:  fmt.Sprint(rp.Args["attendeeName"]),
						AttendeeEmail: fmt.Sprint(rp.Args["attendeeEmail"]),
						Response:      fmt.Sprint(rp.Args["response"]),
						Guests:        guests,
					})
					return rv, err
				},
			},
			"checkInTicket": {
				Type: graphql.NewNonNull(checkInType),
				Args: graphql.ArgumentConfigMap{
					"tokenOrCode":   {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"expectedEvent": {Type: graphql.GraphQLString},
					"doorId":        {Type: graphql.GraphQLString},
				},
				Resolve: func(ctx context.Context, rp graphql.ResolveParams) (any, error) {
					expEv, _ := rp.Args["expectedEvent"].(string)
					door, _ := rp.Args["doorId"].(string)
					return p.ScanCheckInWithBroadcast(ctx, rawbooking.CheckInRequest{
						TokenOrCode:   fmt.Sprint(rp.Args["tokenOrCode"]),
						ExpectedEvent: expEv,
						DoorID:        door,
					})
				},
			},
		},
	})

	return graphql.NewSchema(graphql.SchemaConfig{
		Query:    queryObj,
		Mutation: mutationObj,
		MaxDepth: 8,
	})
}

func formatBookingGQLTypeRef(t graphql.Type) string {
	switch tv := t.(type) {
	case *graphql.NonNullType:
		return formatBookingGQLTypeRef(tv.OfType) + "!"
	case *graphql.ListType:
		return "[" + formatBookingGQLTypeRef(tv.OfType) + "]"
	default:
		if t == nil {
			return "String"
		}
		return t.Name()
	}
}

// RenderBookingGraphQLSDL renders a deterministic GraphQL SDL document for schema.
func RenderBookingGraphQLSDL(s *graphql.Schema) string {
	if s == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("schema {\n  query: Query\n  mutation: Mutation\n}\n\n")
	for _, t := range s.Types() {
		name := t.Name()
		if strings.HasPrefix(name, "__") || slices.Contains([]string{"String", "Int", "Float", "Boolean", "ID", "JSON"}, name) {
			continue
		}
		switch tv := t.(type) {
		case *graphql.ObjectType:
			fmt.Fprintf(&b, "type %s {\n", name)
			fmap := tv.Fields()
			fnames := make([]string, 0, len(fmap))
			for fn := range fmap {
				fnames = append(fnames, fn)
			}
			sort.Strings(fnames)
			for _, fn := range fnames {
				fd := fmap[fn]
				if len(fd.Args) == 0 {
					fmt.Fprintf(&b, "  %s: %s\n", fn, formatBookingGQLTypeRef(fd.Type))
				} else {
					anames := make([]string, 0, len(fd.Args))
					for an := range fd.Args {
						anames = append(anames, an)
					}
					sort.Strings(anames)
					var argParts []string
					for _, an := range anames {
						argParts = append(argParts, fmt.Sprintf("%s: %s", an, formatBookingGQLTypeRef(fd.Args[an].Type)))
					}
					fmt.Fprintf(&b, "  %s(%s): %s\n", fn, strings.Join(argParts, ", "), formatBookingGQLTypeRef(fd.Type))
				}
			}
			b.WriteString("}\n\n")
		case *graphql.InputObjectType:
			fmt.Fprintf(&b, "input %s {\n", name)
			fmap := tv.Fields()
			fnames := make([]string, 0, len(fmap))
			for fn := range fmap {
				fnames = append(fnames, fn)
			}
			sort.Strings(fnames)
			for _, fn := range fnames {
				fmt.Fprintf(&b, "  %s: %s\n", fn, formatBookingGQLTypeRef(fmap[fn].Type))
			}
			b.WriteString("}\n\n")
		}
	}
	return b.String()
}

// GraphQLSDL returns the GraphQL Schema Definition Language string for Pack's booking schema.
func (p *Pack) GraphQLSDL() (string, error) {
	s, err := p.BuildBookingGraphQLSchema()
	if err != nil {
		return "", err
	}
	return RenderBookingGraphQLSDL(s), nil
}

func isGraphQLMutationDocument(queryStr, operationName string) bool {
	doc, err := graphql.Parse(queryStr)
	if err != nil {
		return strings.Contains(strings.ToLower(queryStr), "mutation")
	}
	for _, op := range doc.Operations {
		if operationName != "" && op.Name != operationName {
			continue
		}
		if op.Operation != graphql.OperationQuery {
			return true
		}
	}
	return false
}

func writeBookingGraphQLJSON(w http.ResponseWriter, status int, resp graphql.Response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// GraphQLHandler returns a strict-CSP, Fetch-Metadata & simple-request-CSRF-hardened HTTP handler
// serving GET/POST GraphQL operations and GET SDL discovery (`?sdl=1` or `/sdl`).
func (p *Pack) GraphQLHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

		schema, err := p.BuildBookingGraphQLSchema()
		if err != nil {
			writeBookingGraphQLJSON(w, http.StatusInternalServerError, graphql.Response{
				Errors: []graphql.GraphQLError{{Message: err.Error()}},
			})
			return
		}

		if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			(strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/sdl") || r.URL.Query().Get("sdl") == "1") {
			sdl := RenderBookingGraphQLSDL(schema)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = io.WriteString(w, sdl)
			}
			return
		}

		var req graphql.Request
		switch r.Method {
		case http.MethodGet:
			q := strings.TrimSpace(r.URL.Query().Get("query"))
			if q == "" {
				writeBookingGraphQLJSON(w, http.StatusBadRequest, graphql.Response{
					Errors: []graphql.GraphQLError{{Message: "missing query parameter"}},
				})
				return
			}
			req.Query = q
			req.OperationName = strings.TrimSpace(r.URL.Query().Get("operationName"))
			if rawVars := strings.TrimSpace(r.URL.Query().Get("variables")); rawVars != "" {
				if err := json.Unmarshal([]byte(rawVars), &req.Variables); err != nil {
					writeBookingGraphQLJSON(w, http.StatusBadRequest, graphql.Response{
						Errors: []graphql.GraphQLError{{Message: "invalid variables JSON"}},
					})
					return
				}
			}
			if isGraphQLMutationDocument(req.Query, req.OperationName) {
				writeBookingGraphQLJSON(w, http.StatusMethodNotAllowed, graphql.Response{
					Errors: []graphql.GraphQLError{{Message: "mutations are not permitted over HTTP GET"}},
				})
				return
			}

		case http.MethodPost:
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
				writeBookingGraphQLJSON(w, http.StatusForbidden, graphql.Response{
					Errors: []graphql.GraphQLError{{Message: "cross-site GraphQL request blocked by Fetch Metadata policy"}},
				})
				return
			}
			ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
			hasPreflightHeader := strings.TrimSpace(r.Header.Get("X-CSRF-Token")) != "" ||
				strings.TrimSpace(r.Header.Get("X-GraphQL-CSRF")) != "" ||
				strings.TrimSpace(r.Header.Get("Apollo-Require-Preflight")) != ""
			isJSON := strings.HasPrefix(ct, "application/json")
			isGQL := strings.HasPrefix(ct, "application/graphql")
			if !isJSON && !isGQL && !hasPreflightHeader {
				writeBookingGraphQLJSON(w, http.StatusForbidden, graphql.Response{
					Errors: []graphql.GraphQLError{{Message: "CSRF protection requires Content-Type application/json or application/graphql"}},
				})
				return
			}

			body, rErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
			if rErr != nil {
				writeBookingGraphQLJSON(w, http.StatusBadRequest, graphql.Response{
					Errors: []graphql.GraphQLError{{Message: "failed to read GraphQL request body"}},
				})
				return
			}
			if isGQL {
				req.Query = string(body)
			} else if err := json.Unmarshal(body, &req); err != nil {
				writeBookingGraphQLJSON(w, http.StatusBadRequest, graphql.Response{
					Errors: []graphql.GraphQLError{{Message: "invalid GraphQL JSON payload"}},
				})
				return
			}

			if isGraphQLMutationDocument(req.Query, req.OperationName) {
				if originHdr := strings.TrimSpace(r.Header.Get("Origin")); originHdr != "" {
					allowedOrigin := strings.TrimSpace(p.opts.ApplicationOrigin)
					if originHdr == "null" {
						writeBookingGraphQLJSON(w, http.StatusForbidden, graphql.Response{
							Errors: []graphql.GraphQLError{{Message: "null Origin rejected on GraphQL mutation"}},
						})
						return
					}
					if allowedOrigin != "" {
						uGot, e1 := url.Parse(originHdr)
						uWant, e2 := url.Parse(allowedOrigin)
						if e1 != nil || e2 != nil || !strings.EqualFold(uGot.Scheme, uWant.Scheme) || !strings.EqualFold(uGot.Host, uWant.Host) {
							writeBookingGraphQLJSON(w, http.StatusForbidden, graphql.Response{
								Errors: []graphql.GraphQLError{{Message: "cross-origin GraphQL mutation rejected"}},
							})
							return
						}
					}
				}
			}

		default:
			w.Header().Set("Allow", "GET, POST")
			writeBookingGraphQLJSON(w, http.StatusMethodNotAllowed, graphql.Response{
				Errors: []graphql.GraphQLError{{Message: "method not allowed"}},
			})
			return
		}

		resp := schema.Execute(r.Context(), req)
		writeBookingGraphQLJSON(w, http.StatusOK, resp)
	})
}

// OpenAPISpec builds a complete OpenAPI 3.1.0 + JSON Schema 2020-12 discovery document
// covering the MVC Booking, Appointments, Calendars & Events OS REST, GraphQL, WebRTC, Optimizer & MCP endpoints.
func (p *Pack) OpenAPISpec() map[string]any {
	origin := strings.TrimRight(strings.TrimSpace(p.opts.ApplicationOrigin), "/")
	if origin == "" {
		origin = "http://localhost:8080"
	}
	basePaths := map[string]any{}
	if p.Engine != nil {
		if sub := p.Engine.OpenAPISpec("/_packs/booking/api"); sub != nil {
			if sp, ok := sub["paths"].(map[string]any); ok {
				for k, v := range sp {
					basePaths[k] = v
				}
			}
		}
	}
	basePaths["/_packs/booking/openapi.json"] = map[string]any{
		"get": map[string]any{
			"summary":   "OpenAPI 3.1.0 + JSON Schema 2020-12 specification for Booking & Events OS",
			"responses": map[string]any{"200": map[string]any{"description": "OpenAPI 3.1 specification"}},
		},
	}
	basePaths["/_packs/booking/graphql"] = map[string]any{
		"get": map[string]any{
			"summary":   "Execute read-only Booking & Events GraphQL queries (availableSlots, events, eventsConnection, myBookings)",
			"responses": map[string]any{"200": map[string]any{"description": "GraphQL response"}},
		},
		"post": map[string]any{
			"summary":   "Execute Booking & Events GraphQL queries and mutations (hold/confirm, reschedule, cancel, tickets, RSVP, check-in)",
			"responses": map[string]any{"200": map[string]any{"description": "GraphQL response"}, "403": map[string]any{"description": "CSRF or Fetch-Metadata rejection"}},
		},
	}
	basePaths["/_packs/booking/graphql/sdl"] = map[string]any{
		"get": map[string]any{
			"summary":   "Retrieve Booking & Events GraphQL Schema Definition Language (SDL)",
			"responses": map[string]any{"200": map[string]any{"description": "GraphQL SDL text"}},
		},
	}
	basePaths["/_packs/booking/webrtc/{room}"] = map[string]any{
		"get": map[string]any{
			"summary":   "Verify signed time-gated native WebRTC virtual room token & STUN binding",
			"responses": map[string]any{"200": map[string]any{"description": "WebRTC room session verified"}, "403": map[string]any{"description": "Invalid or out-of-window token"}},
		},
	}
	basePaths["/_packs/booking/optimize"] = map[string]any{
		"post": map[string]any{
			"summary": "Compute conflict-free staff-to-shift or conference session-to-room schedule assignments (Hungarian, MinCostMaxFlow, Gale-Shapley)",
			"requestBody": map[string]any{
				"required": true,
				"content":  map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/OptimizeScheduleRequest"}}},
			},
			"responses": map[string]any{
				"200": map[string]any{
					"description": "Verified optimal schedule assignment",
					"content":     map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/OptimizeScheduleResult"}}},
				},
			},
		},
	}
	basePaths["/_packs/booking/mcp"] = map[string]any{
		"post": map[string]any{
			"summary":   "Model Context Protocol (MCP) JSON-RPC 2.0 scheduling & check-in server",
			"responses": map[string]any{"200": map[string]any{"description": "MCP JSON-RPC response"}},
		},
	}

	return map[string]any{
		"openapi":           "3.1.0",
		"jsonSchemaDialect": "https://json-schema.org/draft/2020-12/schema",
		"info": map[string]any{
			"title":       "RawGo MVC Booking, Appointments, Calendars & Events OS API",
			"description": "Full-stack zero-dependency scheduling, multi-resource holds, recurring events, SVG seating, QR check-in, GraphQL, WebRTC, and MCP endpoints.",
			"version":     "1.0.0",
		},
		"servers": []map[string]any{
			{"url": origin},
		},
		"paths": basePaths,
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
				"Appointment": map[string]any{
					"type":     "object",
					"required": []string{"id", "reference", "service_id", "status", "start_utc", "end_utc"},
					"properties": map[string]any{
						"id":               map[string]any{"type": "string"},
						"reference":        map[string]any{"type": "string"},
						"service_id":       map[string]any{"type": "string"},
						"status":           map[string]any{"type": "string"},
						"start_utc":        map[string]any{"type": "string", "format": "date-time"},
						"end_utc":          map[string]any{"type": "string", "format": "date-time"},
						"customer_name":    map[string]any{"type": "string"},
						"customer_email":   map[string]any{"type": "string", "format": "email"},
						"payment_status":   map[string]any{"type": "string"},
						"virtual_room_url": map[string]any{"type": "string"},
					},
				},
				"BookingEvent": map[string]any{
					"type":     "object",
					"required": []string{"id", "slug", "title", "status", "format"},
					"properties": map[string]any{
						"id":             map[string]any{"type": "string"},
						"slug":           map[string]any{"type": "string"},
						"title":          map[string]any{"type": "string"},
						"status":         map[string]any{"type": "string"},
						"format":         map[string]any{"type": "string"},
						"total_capacity": map[string]any{"type": "integer"},
					},
				},
				"OptimizeScheduleRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"algorithm":   map[string]any{"type": "string", "enum": []string{"hungarian", "mincostflow", "galeshapley"}},
						"workers":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"targets":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"cost_matrix": map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": map[string]any{"type": "number"}}},
					},
				},
				"OptimizeScheduleResult": map[string]any{
					"type":     "object",
					"required": []string{"algorithm", "assignments", "verified"},
					"properties": map[string]any{
						"algorithm":    map[string]any{"type": "string"},
						"assignments":  map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
						"optimal_cost": map[string]any{"type": "number"},
						"verified":     map[string]any{"type": "boolean"},
						"diagnostic":   map[string]any{"type": "string"},
					},
				},
			},
		},
	}
}

// ============================================================================
// 6.7.B — BM25F Faceted Search Indexing (primitives/search)
// ============================================================================

// SyncSearchIndex indexes published Events, Venues, Speakers, and active Services into p.Search
// for typo-tolerant BM25F discovery with categorical facets and numeric price filters.
func (p *Pack) SyncSearchIndex(ctx context.Context) (int, error) {
	if p.Search == nil {
		return 0, nil
	}
	snap, err := p.Engine.Snapshot(ctx)
	if err != nil {
		return 0, err
	}
	var docs []search.Document

	for _, ev := range snap.Events {
		if ev.Status != "published" {
			continue
		}
		var bodyParts []string
		bodyParts = append(bodyParts, ev.Summary, ev.Description)
		city := ""
		if v, ok := snap.Venues[ev.VenueID]; ok {
			bodyParts = append(bodyParts, v.Name, v.Address, v.City)
			city = v.City
		}
		for _, sid := range ev.SpeakerIDs {
			if sp, ok := snap.Speakers[sid]; ok {
				bodyParts = append(bodyParts, sp.Name, sp.Organization, sp.Bio)
			}
		}
		for _, s := range ev.Sessions {
			bodyParts = append(bodyParts, s.Title, s.Description)
		}
		minPrice := float64(0)
		for i, tr := range ev.TicketTiers {
			if i == 0 || float64(tr.PriceMinor) < minPrice {
				minPrice = float64(tr.PriceMinor)
			}
		}
		facets := map[string][]string{
			"kind":   {"event"},
			"format": {string(ev.Format)},
		}
		if len(ev.Categories) > 0 {
			facets["category"] = append([]string(nil), ev.Categories...)
		}
		if city != "" {
			facets["city"] = []string{city}
		}
		docs = append(docs, search.Document{
			ID: "event:" + ev.ID,
			Fields: map[string]string{
				"title":   ev.Title,
				"summary": ev.Summary,
				"body":    strings.Join(bodyParts, " "),
			},
			Facets:  facets,
			Numbers: map[string]float64{"price_minor": minPrice},
			Stored: map[string]any{
				"entity_kind": "event",
				"entity_id":   ev.ID,
				"slug":        ev.Slug,
				"title":       ev.Title,
			},
		})
	}

	for _, svc := range snap.Services {
		if !svc.Active {
			continue
		}
		docs = append(docs, search.Document{
			ID: "service:" + svc.ID,
			Fields: map[string]string{
				"title":   svc.Name,
				"summary": svc.Description,
				"body":    svc.Name + " " + svc.Description,
			},
			Facets: map[string][]string{
				"kind":   {"service"},
				"format": {string(svc.Format)},
			},
			Numbers: map[string]float64{"price_minor": float64(svc.PriceMinor)},
			Stored: map[string]any{
				"entity_kind": "service",
				"entity_id":   svc.ID,
				"slug":        svc.Slug,
				"title":       svc.Name,
			},
		})
	}

	if len(docs) > 0 {
		if err := p.Search.BatchIndex(ctx, docs); err != nil {
			return 0, err
		}
	}
	return len(docs), nil
}

// SearchCatalog executes a BM25F + facet search across indexed events and services.
func (p *Pack) SearchCatalog(ctx context.Context, queryStr, kindFilter, formatFilter string, limit int) (*search.SearchResult, error) {
	if p.Search == nil {
		return &search.SearchResult{}, nil
	}
	if limit <= 0 {
		limit = 20
	}
	var tFilters []search.TermFilter
	if kindFilter != "" {
		tFilters = append(tFilters, search.TermFilter{Field: "kind", Values: []string{kindFilter}})
	}
	if formatFilter != "" {
		tFilters = append(tFilters, search.TermFilter{Field: "format", Values: []string{formatFilter}})
	}
	return p.Search.Search(ctx, search.SearchRequest{
		Query:       queryStr,
		TermFilters: tFilters,
		Facets: []search.FacetRequest{
			{Field: "kind", Limit: 10},
			{Field: "format", Limit: 10},
			{Field: "category", Limit: 10},
		},
		Limit: limit,
	})
}

// ============================================================================
// 6.7.C — Model Context Protocol (MCP) Scheduling Tools (primitives/mcp)
// ============================================================================

// RegisterBookingMCPTools registers structured AI-assistant scheduling tools onto srv:
// - search_available_slots
// - list_upcoming_events
// - create_booking_hold
// - check_booking_status
func RegisterBookingMCPTools(srv *mcp.Server, pack *Pack) {
	if srv == nil || pack == nil {
		return
	}

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "search_available_slots",
		Description: "Search timezone-accurate bookable appointment slots respecting staff hours, buffers, and conjunctive multi-resource locks.",
		InputSchema: &mcp.Schema{
			Type:     "object",
			Required: []string{"service_id"},
			Properties: map[string]*mcp.Schema{
				"service_id":       {Type: "string", Description: "Service ID to search"},
				"visitor_timezone": {Type: "string", Description: "Authoritative IANA timezone (e.g. America/New_York)"},
				"start_utc":        {Type: "string", Description: "RFC3339 search window start"},
				"end_utc":          {Type: "string", Description: "RFC3339 search window end"},
			},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		svcID, _ := args["service_id"].(string)
		tz, _ := args["visitor_timezone"].(string)
		if tz == "" {
			tz = "UTC"
		}
		var ws, we time.Time
		if s, _ := args["start_utc"].(string); s != "" {
			ws, _ = time.Parse(time.RFC3339, s)
		}
		if s, _ := args["end_utc"].(string); s != "" {
			we, _ = time.Parse(time.RFC3339, s)
		}
		slots, err := pack.Engine.SearchAvailableSlots(ctx, rawbooking.SlotSearchQuery{
			ServiceID:       svcID,
			VisitorTimeZone: tz,
			WindowStartUTC:  ws,
			WindowEndUTC:    we,
		})
		if err != nil {
			return mcp.NewErrorResult(err.Error()), nil
		}
		return mcp.NewStructuredResult(map[string]any{"slots": slots, "count": len(slots)})
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "list_upcoming_events",
		Description: "List published upcoming single and recurring events with live ticket/RSVP availability.",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"category": {Type: "string", Description: "Optional category filter"},
			},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		cat, _ := args["category"].(string)
		snap, err := pack.Engine.Snapshot(ctx)
		if err != nil {
			return mcp.NewErrorResult(err.Error()), nil
		}
		var events []map[string]any
		for _, ev := range snap.Events {
			if ev.Status != "published" {
				continue
			}
			if cat != "" {
				matched := false
				for _, c := range ev.Categories {
					if strings.EqualFold(c, cat) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			avail, _ := pack.Engine.GetEventAvailability(ctx, ev.ID, "")
			events = append(events, map[string]any{
				"id":              ev.ID,
				"slug":            ev.Slug,
				"title":           ev.Title,
				"format":          ev.Format,
				"timezone":        ev.Series.TimeZone,
				"rrule":           ev.Series.RRULE,
				"total_remaining": avail.TotalRemaining,
			})
		}
		return mcp.NewStructuredResult(map[string]any{"events": events, "count": len(events)})
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "create_booking_hold",
		Description: "Place an atomic bounded-TTL checkout hold on an appointment slot through the authoritative capacity engine.",
		InputSchema: &mcp.Schema{
			Type:     "object",
			Required: []string{"service_id", "start_utc", "customer_name", "customer_email"},
			Properties: map[string]*mcp.Schema{
				"service_id":      {Type: "string"},
				"start_utc":       {Type: "string"},
				"customer_name":   {Type: "string"},
				"customer_email":  {Type: "string"},
				"idempotency_key": {Type: "string"},
			},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		st, err := time.Parse(time.RFC3339, fmt.Sprint(args["start_utc"]))
		if err != nil {
			return mcp.NewErrorResult("invalid start_utc RFC3339: " + err.Error()), nil
		}
		idem, _ := args["idempotency_key"].(string)
		hold, err := pack.Engine.CreateAppointmentHold(ctx, rawbooking.HoldAppointmentInput{
			ServiceID:      fmt.Sprint(args["service_id"]),
			StartUTC:       st,
			CustomerName:   fmt.Sprint(args["customer_name"]),
			CustomerEmail:  fmt.Sprint(args["customer_email"]),
			IdempotencyKey: idem,
		})
		if err != nil {
			return mcp.NewErrorResult(err.Error()), nil
		}
		return mcp.NewStructuredResult(hold)
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "check_booking_status",
		Description: "Look up an appointment or ticket order by ID or human-friendly reference code.",
		InputSchema: &mcp.Schema{
			Type:     "object",
			Required: []string{"id_or_reference"},
			Properties: map[string]*mcp.Schema{
				"id_or_reference": {Type: "string"},
			},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		ref := strings.TrimSpace(fmt.Sprint(args["id_or_reference"]))
		snap, err := pack.Engine.Snapshot(ctx)
		if err != nil {
			return mcp.NewErrorResult(err.Error()), nil
		}
		if a, ok := snap.Appointments[ref]; ok {
			return mcp.NewStructuredResult(map[string]any{"kind": "appointment", "appointment": a})
		}
		for _, a := range snap.Appointments {
			if strings.EqualFold(a.Reference, ref) {
				return mcp.NewStructuredResult(map[string]any{"kind": "appointment", "appointment": a})
			}
		}
		if o, ok := snap.TicketOrders[ref]; ok {
			return mcp.NewStructuredResult(map[string]any{"kind": "ticket_order", "order": o})
		}
		for _, o := range snap.TicketOrders {
			if strings.EqualFold(o.Reference, ref) {
				return mcp.NewStructuredResult(map[string]any{"kind": "ticket_order", "order": o})
			}
		}
		return mcp.NewErrorResult("booking or order not found"), nil
	})
}
