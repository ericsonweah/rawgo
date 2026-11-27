package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// PresenceSubscribeRequest configures a presence channel subscription (with optional member join).
type PresenceSubscribeRequest struct {
	Channel  string                   `json:"channel"`
	Member   *realtime.PresenceMember `json:"member,omitempty"`
	ClientID string                   `json:"client_id,omitempty"`
	UserID   string                   `json:"user_id,omitempty"`
	Name     string                   `json:"name,omitempty"`
	Role     string                   `json:"role,omitempty"`
	Avatar   string                   `json:"avatar,omitempty"`
	Status   string                   `json:"status,omitempty"`
	Meta     map[string]any           `json:"meta,omitempty"`
}

func (r PresenceSubscribeRequest) resolveMember() *realtime.PresenceMember {
	if r.Member != nil {
		cp := r.Member.Clone()
		return &cp
	}
	if strings.TrimSpace(r.ClientID) == "" {
		return nil
	}
	return &realtime.PresenceMember{
		ClientID: strings.TrimSpace(r.ClientID),
		UserID:   strings.TrimSpace(r.UserID),
		Name:     strings.TrimSpace(r.Name),
		Role:     strings.TrimSpace(r.Role),
		Avatar:   strings.TrimSpace(r.Avatar),
		Status:   strings.TrimSpace(r.Status),
		Meta:     r.Meta,
	}
}

// PresenceTypingRequest updates a collaborator's real-time typing indicator in a channel.
type PresenceTypingRequest struct {
	Channel      string `json:"channel"`
	ClientID     string `json:"client_id"`
	Field        string `json:"field,omitempty"`
	IsTyping     bool   `json:"is_typing"`
	DraftPreview string `json:"draft_preview,omitempty"`
}

// PresenceCursorRequest updates a collaborator's real-time cursor/selection coordinates in a channel.
type PresenceCursorRequest struct {
	Channel  string                  `json:"channel"`
	ClientID string                  `json:"client_id"`
	Cursor   realtime.CursorPosition `json:"cursor"`
}

// PresenceCRDTRequest executes a conflict-free CRDT mutation on a collaborative channel.
type PresenceCRDTRequest struct {
	Channel   string                  `json:"channel"`
	Operation *realtime.CRDTOperation `json:"operation,omitempty"`
	Op        string                  `json:"op,omitempty"`
	Key       string                  `json:"key,omitempty"`
	Value     any                     `json:"value,omitempty"`
	Delta     int64                   `json:"delta,omitempty"`
	Element   string                  `json:"element,omitempty"`
	AfterID   string                  `json:"after_id,omitempty"`
	ElementID string                  `json:"element_id,omitempty"`
	ClientID  string                  `json:"client_id,omitempty"`
}

func (r PresenceCRDTRequest) resolveOperation() realtime.CRDTOperation {
	if r.Operation != nil {
		return *r.Operation
	}
	return realtime.CRDTOperation{
		Op:        r.Op,
		Key:       r.Key,
		Value:     r.Value,
		Delta:     r.Delta,
		Element:   r.Element,
		AfterID:   r.AfterID,
		ElementID: r.ElementID,
		ClientID:  r.ClientID,
	}
}

func (app *App) configureUnifiedIntegration() error {
	addr := app.Config.String("UNIFIED_ADDR", "127.0.0.1:0")

	cfg := rawunified.DefaultServerConfig()
	cfg.Addr = addr
	cfg.UDPConfig.MaxPacketBytes = 65507
	cfg.UDPConfig.MaxResponseBytes = 65507
	cfg.EventHook = func(ev rawunified.DiagnosticEvent) {
		app.Metrics.Counter("rawgo_unified_events_total").Inc()
		if ev.Error != "" {
			app.Metrics.Counter("rawgo_unified_errors_total").Inc()
		}
		_ = app.Events.Publish(context.Background(), event.Event{
			Name:   "unified." + string(ev.Type),
			Source: "unified",
			Metadata: map[string]any{
				"transport":   ev.Transport,
				"protocol":    ev.Protocol,
				"local_addr":  ev.LocalAddr,
				"remote_addr": ev.RemoteAddr,
			},
		})
	}

	srv, err := rawunified.NewServer(cfg)
	if err != nil {
		return err
	}

	app.configureUnifiedTelemetry(srv)

	// Route any unmatched HTTP requests on the unified server to the MVC application Router
	// so MVC HTTP controllers, views, sessions, and CSRF work on the shared unified port
	// alongside WebSocket (/ws), Custom TCP, and UDP.
	srv.HTTP().SetNotFoundHandler(app.Router)

	// Bridge MVC reusable business operations ("op.exec") onto the unified WebSocket router.
	srv.WS().On("op.exec", func(c *rawunified.WSContext) error {
		var req struct {
			Operation string         `json:"operation"`
			Input     map[string]any `json:"input"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		out, err := app.ExecuteOperation(c.Context(), req.Operation, req.Input)
		if err != nil {
			return c.ReplyError(400, "OPERATION_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{
			"transport": "ws",
			"operation": req.Operation,
			"result":    out,
		})
	})

	// Bridge MVC reusable business operations ("OP.EXEC :name") onto the unified TCP Envelope v1 router.
	srv.TCP().Route("OP.EXEC :name", func(c *rawunified.TCPContext) error {
		opName := c.Param("name")
		var input map[string]any
		if len(c.Envelope.Payload) > 0 {
			if err := c.Bind(&input); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		out, err := app.ExecuteOperation(c.Context(), opName, input)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"transport": "tcp",
			"operation": opName,
			"result":    out,
		})
	})

	// Bridge MVC reusable business operations ("OP.EXEC :name") onto the unified UDP Envelope v1 router.
	srv.UDP().Route("OP.EXEC :name", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		opName := c.Param("name")
		var input map[string]any
		if len(c.Payload) > 0 {
			if err := c.BindJSON(&input); err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
		}
		out, err := app.ExecuteOperation(c.Context(), opName, input)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"transport": "udp",
			"operation": opName,
			"result":    out,
		})
	})

	// Wire the Multiprotocol Realtime ModelObserver Hub onto WebSocket, TCP, and UDP on the shared unified port.
	app.ModelEventHub = NewMultiprotocolModelEventHub(app)

	srv.WS().On("eloquent.subscribe", func(c *rawunified.WSContext) error {
		var req struct {
			Pattern  string `json:"pattern"`
			TenantID string `json:"tenant_id,omitempty"`
		}
		_ = c.Bind(&req)
		tenantID, err := app.AuthorizeUnifiedWSSubscription(c, req.TenantID)
		if err != nil {
			return c.ReplyError(403, "FORBIDDEN", err.Error())
		}
		pat := app.ModelEventHub.SubscribeWSWithTenant(c.Session(), c.Conn(), req.Pattern, tenantID)
		return c.Reply(200, map[string]any{
			"status":    "subscribed",
			"transport": "ws",
			"pattern":   pat,
			"tenant_id": tenantID,
		})
	})

	srv.WS().On("eloquent.unsubscribe", func(c *rawunified.WSContext) error {
		var req struct {
			Pattern string `json:"pattern"`
		}
		_ = c.Bind(&req)
		app.ModelEventHub.UnsubscribeWS(c.Session(), c.Conn(), req.Pattern)
		return c.Reply(200, map[string]any{
			"status":    "unsubscribed",
			"transport": "ws",
			"pattern":   req.Pattern,
		})
	})

	extractTCPToken := func(c *rawunified.TCPContext) (string, string) {
		if c == nil || c.Envelope == nil || c.Envelope.Meta == nil {
			return "", ""
		}
		getMeta := func(key string) string {
			for k, v := range c.Envelope.Meta {
				if strings.EqualFold(k, key) {
					return strings.TrimSpace(v)
				}
			}
			return ""
		}
		tok := getMeta("authorization")
		if tok == "" {
			tok = getMeta("auth_token")
		}
		reqTenant := getMeta("x-tenant-id")
		if reqTenant == "" {
			reqTenant = getMeta("tenant_id")
		}
		return tok, reqTenant
	}
	extractUDPToken := func(c *rawunified.UDPContext) (string, string) {
		tok := strings.TrimSpace(c.Metadata("authorization"))
		if tok == "" {
			tok = strings.TrimSpace(c.Metadata("auth_token"))
		}
		reqTenant := strings.TrimSpace(c.Metadata("x-tenant-id"))
		if reqTenant == "" {
			reqTenant = strings.TrimSpace(c.Metadata("tenant_id"))
		}
		return tok, reqTenant
	}

	srv.TCP().Route("ELOQUENT.SUBSCRIBE :pattern", func(c *rawunified.TCPContext) error {
		tok, reqTenant := extractTCPToken(c)
		if reqTenant == "" && len(c.Envelope.Payload) > 0 {
			var body struct {
				TenantID  string `json:"tenant_id,omitempty"`
				AuthToken string `json:"auth_token,omitempty"`
			}
			if c.Bind(&body) == nil {
				if body.TenantID != "" {
					reqTenant = body.TenantID
				}
				if tok == "" {
					tok = body.AuthToken
				}
			}
		}
		tenantID, err := app.AuthorizeUnifiedTransportTenant(c.Context(), nil, tok, reqTenant)
		if err != nil {
			return c.ReplyString(403, err.Error())
		}
		pat := app.ModelEventHub.SubscribeTCPWithTenant(c.Conn, c.Param("pattern"), tenantID)
		return c.ReplyJSON(200, map[string]any{
			"status":    "subscribed",
			"transport": "tcp",
			"pattern":   pat,
			"tenant_id": tenantID,
		})
	})

	srv.TCP().Route("ELOQUENT.UNSUBSCRIBE :pattern", func(c *rawunified.TCPContext) error {
		pat := c.Param("pattern")
		app.ModelEventHub.UnsubscribeTCP(c.Conn, pat)
		return c.ReplyJSON(200, map[string]any{
			"status":    "unsubscribed",
			"transport": "tcp",
			"pattern":   pat,
		})
	})

	srv.UDP().Route("ELOQUENT.SUBSCRIBE :pattern", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		tok, reqTenant := extractUDPToken(c)
		if reqTenant == "" && len(c.Payload) > 0 {
			var body struct {
				TenantID  string `json:"tenant_id,omitempty"`
				AuthToken string `json:"auth_token,omitempty"`
			}
			if c.BindJSON(&body) == nil {
				if body.TenantID != "" {
					reqTenant = body.TenantID
				}
				if tok == "" {
					tok = body.AuthToken
				}
			}
		}
		tenantID, err := app.AuthorizeUnifiedTransportTenant(c.Context(), nil, tok, reqTenant)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeForbidden, err.Error())
		}
		pat := app.ModelEventHub.SubscribeUDPWithTenant(c.PacketConn, c.RemoteAddr, c.Param("pattern"), tenantID)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"status":    "subscribed",
			"transport": "udp",
			"pattern":   pat,
			"tenant_id": tenantID,
		})
	})

	srv.UDP().Route("ELOQUENT.UNSUBSCRIBE :pattern", func(c *rawunified.UDPContext) error {
		pat := c.Param("pattern")
		app.ModelEventHub.UnsubscribeUDP(c.RemoteAddr, pat)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"status":    "unsubscribed",
			"transport": "udp",
			"pattern":   pat,
		})
	})

	// Wire Multiprotocol Live Query Subscriptions (Reactive Eloquent Queries) onto WebSocket, TCP, and UDP on the shared unified port.
	srv.WS().On("eloquent.live_query.subscribe", func(c *rawunified.WSContext) error {
		var spec store.LiveQuerySpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		tenantID, err := app.AuthorizeUnifiedWSSubscription(c, spec.TenantID)
		if err != nil {
			return c.ReplyError(403, "FORBIDDEN", err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		snap, err := app.ModelEventHub.SubscribeLiveQueryWS(qCtx, c.Session(), c.Conn(), spec)
		if err != nil {
			return c.ReplyError(400, "LIVE_QUERY_FAILED", err.Error())
		}
		return c.Reply(200, snap)
	})

	srv.WS().On("eloquent.live_query.unsubscribe", func(c *rawunified.WSContext) error {
		var req struct {
			SubscriptionID string `json:"subscription_id"`
		}
		_ = c.Bind(&req)
		peerID := ""
		if c.Session() != nil {
			peerID = c.Session().ID()
		} else if c.Conn() != nil {
			peerID = c.Conn().RemoteAddr()
		}
		app.ModelEventHub.UnsubscribeLiveQuery("ws:"+peerID, req.SubscriptionID)
		return c.Reply(200, map[string]any{
			"status":          "unsubscribed",
			"subscription_id": req.SubscriptionID,
		})
	})

	srv.TCP().Route("ELOQUENT.LIVE_QUERY.SUBSCRIBE", func(c *rawunified.TCPContext) error {
		var spec store.LiveQuerySpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyString(400, err.Error())
		}
		tok, hdrTenant := extractTCPToken(c)
		reqTenant := spec.TenantID
		if reqTenant == "" {
			reqTenant = hdrTenant
		} else if hdrTenant != "" && hdrTenant != reqTenant {
			return c.ReplyString(403, "conflicting tenant selection")
		}
		tenantID, err := app.AuthorizeUnifiedTransportTenant(c.Context(), nil, tok, reqTenant)
		if err != nil {
			return c.ReplyString(403, err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		snap, err := app.ModelEventHub.SubscribeLiveQueryTCP(qCtx, c.Conn, spec)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, snap)
	})

	srv.TCP().Route("ELOQUENT.LIVE_QUERY.UNSUBSCRIBE", func(c *rawunified.TCPContext) error {
		var req struct {
			SubscriptionID string `json:"subscription_id"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		app.ModelEventHub.UnsubscribeLiveQuery(fmt.Sprintf("tcp:%d", c.Conn.ID()), req.SubscriptionID)
		return c.ReplyJSON(200, map[string]any{
			"status":          "unsubscribed",
			"subscription_id": req.SubscriptionID,
		})
	})

	srv.UDP().Route("ELOQUENT.LIVE_QUERY.SUBSCRIBE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var spec store.LiveQuerySpec
		if err := c.BindJSON(&spec); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		tok, hdrTenant := extractUDPToken(c)
		reqTenant := spec.TenantID
		if reqTenant == "" {
			reqTenant = hdrTenant
		} else if hdrTenant != "" && hdrTenant != reqTenant {
			return c.ReplyError(rawunified.UDPErrCodeForbidden, "conflicting tenant selection")
		}
		tenantID, err := app.AuthorizeUnifiedTransportTenant(c.Context(), nil, tok, reqTenant)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeForbidden, err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		snap, err := app.ModelEventHub.SubscribeLiveQueryUDP(qCtx, c.PacketConn, c.RemoteAddr, spec)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, snap)
	})

	srv.UDP().Route("ELOQUENT.LIVE_QUERY.UNSUBSCRIBE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			SubscriptionID string `json:"subscription_id"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		app.ModelEventHub.UnsubscribeLiveQuery("udp:"+c.RemoteAddr.String(), req.SubscriptionID)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"status":          "unsubscribed",
			"subscription_id": req.SubscriptionID,
		})
	})

	// Wire Multiprotocol Reactive Blade Components (rawview + LiveQueryHub) onto WebSocket, TCP, and UDP on the shared unified port.
	srv.WS().On("eloquent.blade.subscribe", func(c *rawunified.WSContext) error {
		var req BladeComponentSubscribeRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		patch, err := app.ModelEventHub.SubscribeBladeComponentWS(c.Context(), c.Session(), c.Conn(), req)
		if err != nil {
			return c.ReplyError(400, "BLADE_SUBSCRIBE_FAILED", err.Error())
		}
		return c.Reply(200, patch)
	})

	srv.WS().On("eloquent.blade.action", func(c *rawunified.WSContext) error {
		var req BladeComponentActionRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		peerID := ""
		if c.Session() != nil {
			peerID = c.Session().ID()
		} else if c.Conn() != nil {
			peerID = c.Conn().RemoteAddr()
		}
		patch, err := app.ModelEventHub.ActionBladeComponent(c.Context(), "ws:"+peerID, req)
		if err != nil {
			return c.ReplyError(400, "BLADE_ACTION_FAILED", err.Error())
		}
		return c.Reply(200, patch)
	})

	srv.WS().On("eloquent.blade.unsubscribe", func(c *rawunified.WSContext) error {
		var req struct {
			ComponentID string `json:"component_id"`
		}
		_ = c.Bind(&req)
		peerID := ""
		if c.Session() != nil {
			peerID = c.Session().ID()
		} else if c.Conn() != nil {
			peerID = c.Conn().RemoteAddr()
		}
		app.ModelEventHub.UnsubscribeBladeComponent("ws:"+peerID, req.ComponentID)
		return c.Reply(200, map[string]any{
			"status":       "unsubscribed",
			"component_id": req.ComponentID,
		})
	})

	srv.TCP().Route("ELOQUENT.BLADE.SUBSCRIBE", func(c *rawunified.TCPContext) error {
		var req BladeComponentSubscribeRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		patch, err := app.ModelEventHub.SubscribeBladeComponentTCP(c.Context(), c.Conn, req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, patch)
	})

	srv.TCP().Route("ELOQUENT.BLADE.ACTION", func(c *rawunified.TCPContext) error {
		var req BladeComponentActionRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		patch, err := app.ModelEventHub.ActionBladeComponent(c.Context(), fmt.Sprintf("tcp:%d", c.Conn.ID()), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, patch)
	})

	srv.TCP().Route("ELOQUENT.BLADE.UNSUBSCRIBE", func(c *rawunified.TCPContext) error {
		var req struct {
			ComponentID string `json:"component_id"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		app.ModelEventHub.UnsubscribeBladeComponent(fmt.Sprintf("tcp:%d", c.Conn.ID()), req.ComponentID)
		return c.ReplyJSON(200, map[string]any{
			"status":       "unsubscribed",
			"component_id": req.ComponentID,
		})
	})

	srv.UDP().Route("ELOQUENT.BLADE.SUBSCRIBE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req BladeComponentSubscribeRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		patch, err := app.ModelEventHub.SubscribeBladeComponentUDP(c.Context(), c.PacketConn, c.RemoteAddr, req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, patch)
	})

	srv.UDP().Route("ELOQUENT.BLADE.ACTION", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req BladeComponentActionRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		patch, err := app.ModelEventHub.ActionBladeComponent(c.Context(), "udp:"+c.RemoteAddr.String(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		compactPatch, _, _ := compactBladePatchForUDP(patch)
		return c.ReplyJSON(rawunified.UDPStatusOK, compactPatch)
	})

	srv.UDP().Route("ELOQUENT.BLADE.UNSUBSCRIBE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			ComponentID string `json:"component_id"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		app.ModelEventHub.UnsubscribeBladeComponent("udp:"+c.RemoteAddr.String(), req.ComponentID)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"status":       "unsubscribed",
			"component_id": req.ComponentID,
		})
	})

	// Wire Multiprotocol Eloquent Cursor Pagination, Pluck, and Chunked Batch Streaming onto WebSocket, TCP, and UDP on the shared unified port.
	srv.WS().On("eloquent.query.cursor_paginate", func(c *rawunified.WSContext) error {
		var spec store.CursorPaginateSpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		tenantID, err := app.AuthorizeUnifiedWSSubscription(c, spec.Query.TenantID)
		if err != nil {
			return c.ReplyError(403, "FORBIDDEN", err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.Query.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		page, err := app.ModelEventHub.CursorPaginateSpec(qCtx, spec)
		if err != nil {
			return c.ReplyError(400, "CURSOR_PAGINATE_FAILED", err.Error())
		}
		return c.Reply(200, page)
	})

	srv.WS().On("eloquent.query.pluck", func(c *rawunified.WSContext) error {
		var spec store.PluckSpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		tenantID, err := app.AuthorizeUnifiedWSSubscription(c, spec.Query.TenantID)
		if err != nil {
			return c.ReplyError(403, "FORBIDDEN", err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.Query.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		values, err := app.ModelEventHub.PluckSpec(qCtx, spec)
		if err != nil {
			return c.ReplyError(400, "PLUCK_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{
			"table":      spec.Query.Table,
			"column":     spec.Column,
			"key_column": spec.KeyColumn,
			"values":     values,
		})
	})

	srv.WS().On("eloquent.query.stream", func(c *rawunified.WSContext) error {
		var spec store.StreamSpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		tenantID, err := app.AuthorizeUnifiedWSSubscription(c, spec.Query.TenantID)
		if err != nil {
			return c.ReplyError(403, "FORBIDDEN", err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.Query.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		summary, err := app.ModelEventHub.StreamQueryWS(qCtx, c.Session(), c.Conn(), spec)
		if err != nil {
			return c.ReplyError(400, "STREAM_FAILED", err.Error())
		}
		return c.Reply(200, summary)
	})

	srv.TCP().Route("ELOQUENT.QUERY.CURSOR_PAGINATE", func(c *rawunified.TCPContext) error {
		var spec store.CursorPaginateSpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyString(400, err.Error())
		}
		tok, hdrTenant := extractTCPToken(c)
		reqTenant := spec.Query.TenantID
		if reqTenant == "" {
			reqTenant = hdrTenant
		} else if hdrTenant != "" && hdrTenant != reqTenant {
			return c.ReplyString(403, "conflicting tenant selection")
		}
		tenantID, err := app.AuthorizeUnifiedTransportTenant(c.Context(), nil, tok, reqTenant)
		if err != nil {
			return c.ReplyString(403, err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.Query.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		page, err := app.ModelEventHub.CursorPaginateSpec(qCtx, spec)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, page)
	})

	srv.TCP().Route("ELOQUENT.QUERY.PLUCK", func(c *rawunified.TCPContext) error {
		var spec store.PluckSpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyString(400, err.Error())
		}
		tok, hdrTenant := extractTCPToken(c)
		reqTenant := spec.Query.TenantID
		if reqTenant == "" {
			reqTenant = hdrTenant
		} else if hdrTenant != "" && hdrTenant != reqTenant {
			return c.ReplyString(403, "conflicting tenant selection")
		}
		tenantID, err := app.AuthorizeUnifiedTransportTenant(c.Context(), nil, tok, reqTenant)
		if err != nil {
			return c.ReplyString(403, err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.Query.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		values, err := app.ModelEventHub.PluckSpec(qCtx, spec)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"table":      spec.Query.Table,
			"column":     spec.Column,
			"key_column": spec.KeyColumn,
			"values":     values,
		})
	})

	srv.TCP().Route("ELOQUENT.QUERY.STREAM", func(c *rawunified.TCPContext) error {
		var spec store.StreamSpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyString(400, err.Error())
		}
		tok, hdrTenant := extractTCPToken(c)
		reqTenant := spec.Query.TenantID
		if reqTenant == "" {
			reqTenant = hdrTenant
		} else if hdrTenant != "" && hdrTenant != reqTenant {
			return c.ReplyString(403, "conflicting tenant selection")
		}
		tenantID, err := app.AuthorizeUnifiedTransportTenant(c.Context(), nil, tok, reqTenant)
		if err != nil {
			return c.ReplyString(403, err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.Query.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		summary, err := app.ModelEventHub.StreamQueryTCP(qCtx, c.Conn, spec)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, summary)
	})

	srv.UDP().Route("ELOQUENT.QUERY.CURSOR_PAGINATE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var spec store.CursorPaginateSpec
		if err := c.BindJSON(&spec); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		tok, hdrTenant := extractUDPToken(c)
		reqTenant := spec.Query.TenantID
		if reqTenant == "" {
			reqTenant = hdrTenant
		} else if hdrTenant != "" && hdrTenant != reqTenant {
			return c.ReplyError(rawunified.UDPErrCodeForbidden, "conflicting tenant selection")
		}
		tenantID, err := app.AuthorizeUnifiedTransportTenant(c.Context(), nil, tok, reqTenant)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeForbidden, err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.Query.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		page, err := app.ModelEventHub.CursorPaginateSpec(qCtx, spec)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, page)
	})

	srv.UDP().Route("ELOQUENT.QUERY.PLUCK", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var spec store.PluckSpec
		if err := c.BindJSON(&spec); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		tok, hdrTenant := extractUDPToken(c)
		reqTenant := spec.Query.TenantID
		if reqTenant == "" {
			reqTenant = hdrTenant
		} else if hdrTenant != "" && hdrTenant != reqTenant {
			return c.ReplyError(rawunified.UDPErrCodeForbidden, "conflicting tenant selection")
		}
		tenantID, err := app.AuthorizeUnifiedTransportTenant(c.Context(), nil, tok, reqTenant)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeForbidden, err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.Query.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		values, err := app.ModelEventHub.PluckSpec(qCtx, spec)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"table":      spec.Query.Table,
			"column":     spec.Column,
			"key_column": spec.KeyColumn,
			"values":     values,
		})
	})

	srv.UDP().Route("ELOQUENT.QUERY.STREAM", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var spec store.StreamSpec
		if err := c.BindJSON(&spec); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		tok, hdrTenant := extractUDPToken(c)
		reqTenant := spec.Query.TenantID
		if reqTenant == "" {
			reqTenant = hdrTenant
		} else if hdrTenant != "" && hdrTenant != reqTenant {
			return c.ReplyError(rawunified.UDPErrCodeForbidden, "conflicting tenant selection")
		}
		tenantID, err := app.AuthorizeUnifiedTransportTenant(c.Context(), nil, tok, reqTenant)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeForbidden, err.Error())
		}
		qCtx := c.Context()
		if tenantID != "" {
			spec.Query.TenantID = tenantID
			qCtx = store.WithTenant(qCtx, tenantID)
		}
		summary, err := app.ModelEventHub.StreamQueryUDP(qCtx, c.PacketConn, c.RemoteAddr, spec)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, summary)
	})

	// Wire Multiprotocol Eloquent Hybrid RAG Search (BM25F + HNSW RRF + AI Answer Synthesis) onto WebSocket, TCP, and UDP on the shared unified port.
	srv.WS().On("eloquent.rag.search", func(c *rawunified.WSContext) error {
		var spec HybridRAGSearchSpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, err := app.ModelEventHub.SearchHybridRAGSpec(c.Context(), spec)
		if err != nil {
			return c.ReplyError(400, "RAG_SEARCH_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})

	srv.TCP().Route("ELOQUENT.RAG.SEARCH", func(c *rawunified.TCPContext) error {
		var spec HybridRAGSearchSpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res, err := app.ModelEventHub.SearchHybridRAGSpec(c.Context(), spec)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})

	srv.UDP().Route("ELOQUENT.RAG.SEARCH", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var spec HybridRAGSearchSpec
		if err := c.BindJSON(&spec); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res, err := app.ModelEventHub.SearchHybridRAGSpec(c.Context(), spec)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})

	// Wire Multiprotocol Eloquent Time-Travel Queries, Transaction Diff Inspection, Audit History & Point-in-Time Recovery (WS, TCP, UDP).
	srv.WS().On("eloquent.time_travel.query", func(c *rawunified.WSContext) error {
		var spec store.LiveQuerySpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		items, err := app.ModelEventHub.TimeTravelQuerySpec(c.Context(), spec)
		if err != nil {
			return c.ReplyError(400, "TIME_TRAVEL_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{
			"table":      spec.Table,
			"as_of_tx":   spec.AsOfTx,
			"as_of_time": spec.AsOfTime,
			"count":      len(items),
			"items":      items,
		})
	})

	srv.WS().On("eloquent.tx.diff", func(c *rawunified.WSContext) error {
		var req TxDiffRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, err := app.ModelEventHub.InspectDiffSpec(req)
		if err != nil {
			return c.ReplyError(400, "TX_DIFF_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})

	srv.WS().On("eloquent.tx.history", func(c *rawunified.WSContext) error {
		var req struct {
			SinceTxID uint64 `json:"since_tx_id"`
			Limit     int    `json:"limit"`
		}
		_ = c.Bind(&req)
		entries := TxHistory(app, req.SinceTxID, req.Limit)
		return c.Reply(200, map[string]any{
			"since_tx_id": req.SinceTxID,
			"count":       len(entries),
			"entries":     entries,
		})
	})

	srv.WS().On("eloquent.pitr.recover", func(c *rawunified.WSContext) error {
		var req PITRRecoverRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		newTxID, targetTxID, err := app.ModelEventHub.RecoverPointInTime(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "PITR_RECOVER_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{
			"recovered":       true,
			"target_tx_id":    targetTxID,
			"target_time":     req.TargetTime,
			"recovered_tx_id": newTxID,
		})
	})

	srv.TCP().Route("ELOQUENT.TIME_TRAVEL.QUERY", func(c *rawunified.TCPContext) error {
		var spec store.LiveQuerySpec
		if err := c.Bind(&spec); err != nil {
			return c.ReplyString(400, err.Error())
		}
		items, err := app.ModelEventHub.TimeTravelQuerySpec(c.Context(), spec)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"table":      spec.Table,
			"as_of_tx":   spec.AsOfTx,
			"as_of_time": spec.AsOfTime,
			"count":      len(items),
			"items":      items,
		})
	})

	srv.TCP().Route("ELOQUENT.TX.DIFF", func(c *rawunified.TCPContext) error {
		var req TxDiffRequest
		if len(c.Envelope.Payload) > 0 {
			if err := c.Bind(&req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		res, err := app.ModelEventHub.InspectDiffSpec(req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})

	srv.TCP().Route("ELOQUENT.TX.HISTORY", func(c *rawunified.TCPContext) error {
		var req struct {
			SinceTxID uint64 `json:"since_tx_id"`
			Limit     int    `json:"limit"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		entries := TxHistory(app, req.SinceTxID, req.Limit)
		return c.ReplyJSON(200, map[string]any{
			"since_tx_id": req.SinceTxID,
			"count":       len(entries),
			"entries":     entries,
		})
	})

	srv.TCP().Route("ELOQUENT.PITR.RECOVER", func(c *rawunified.TCPContext) error {
		var req PITRRecoverRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		newTxID, targetTxID, err := app.ModelEventHub.RecoverPointInTime(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"recovered":       true,
			"target_tx_id":    targetTxID,
			"target_time":     req.TargetTime,
			"recovered_tx_id": newTxID,
		})
	})

	srv.UDP().Route("ELOQUENT.TIME_TRAVEL.QUERY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var spec store.LiveQuerySpec
		if err := c.BindJSON(&spec); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		items, err := app.ModelEventHub.TimeTravelQuerySpec(c.Context(), spec)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"table":      spec.Table,
			"as_of_tx":   spec.AsOfTx,
			"as_of_time": spec.AsOfTime,
			"count":      len(items),
			"items":      items,
		})
	})

	srv.UDP().Route("ELOQUENT.TX.DIFF", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req TxDiffRequest
		if len(c.Payload) > 0 {
			if err := c.BindJSON(&req); err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
		}
		res, err := app.ModelEventHub.InspectDiffSpec(req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})

	srv.UDP().Route("ELOQUENT.TX.HISTORY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			SinceTxID uint64 `json:"since_tx_id"`
			Limit     int    `json:"limit"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		entries := TxHistory(app, req.SinceTxID, req.Limit)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"since_tx_id": req.SinceTxID,
			"count":       len(entries),
			"entries":     entries,
		})
	})

	srv.UDP().Route("ELOQUENT.PITR.RECOVER", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req PITRRecoverRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		newTxID, targetTxID, err := app.ModelEventHub.RecoverPointInTime(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"recovered":       true,
			"target_tx_id":    targetTxID,
			"target_time":     req.TargetTime,
			"recovered_tx_id": newTxID,
		})
	})

	// Wire Multiprotocol GraphQL Engine (Query / Mutation / Subscription) onto WebSocket, TCP, and UDP on the shared unified port.
	srv.WS().On("graphql.execute", func(c *rawunified.WSContext) error {
		var req graphql.Request
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		resp := app.GraphQL.Execute(c.Context(), req)
		return c.Reply(200, resp)
	})

	srv.WS().On("graphql.subscribe", func(c *rawunified.WSContext) error {
		var req GraphQLSubscriptionRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		subID, err := app.GraphQL.SubscribeWS(c.Context(), c.Session(), c.Conn(), req)
		if err != nil {
			return c.ReplyError(400, "GRAPHQL_SUBSCRIBE_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{
			"status":          "subscribed",
			"transport":       "ws",
			"subscription_id": subID,
		})
	})

	srv.WS().On("graphql.unsubscribe", func(c *rawunified.WSContext) error {
		var req struct {
			SubscriptionID string `json:"subscription_id"`
		}
		_ = c.Bind(&req)
		peerID := ""
		if c.Session() != nil {
			peerID = c.Session().ID()
		} else if c.Conn() != nil {
			peerID = c.Conn().RemoteAddr()
		}
		app.GraphQL.Unsubscribe("ws:"+peerID, req.SubscriptionID)
		return c.Reply(200, map[string]any{
			"status":          "unsubscribed",
			"subscription_id": req.SubscriptionID,
		})
	})

	srv.TCP().Route("GRAPHQL.EXECUTE", func(c *rawunified.TCPContext) error {
		var req graphql.Request
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		resp := app.GraphQL.Execute(c.Context(), req)
		return c.ReplyJSON(200, resp)
	})

	srv.TCP().Route("GRAPHQL.SUBSCRIBE", func(c *rawunified.TCPContext) error {
		var req GraphQLSubscriptionRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		subID, err := app.GraphQL.SubscribeTCP(c.Context(), c.Conn, req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"status":          "subscribed",
			"transport":       "tcp",
			"subscription_id": subID,
		})
	})

	srv.TCP().Route("GRAPHQL.UNSUBSCRIBE", func(c *rawunified.TCPContext) error {
		var req struct {
			SubscriptionID string `json:"subscription_id"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		app.GraphQL.Unsubscribe(fmt.Sprintf("tcp:%d", c.Conn.ID()), req.SubscriptionID)
		return c.ReplyJSON(200, map[string]any{
			"status":          "unsubscribed",
			"subscription_id": req.SubscriptionID,
		})
	})

	srv.UDP().Route("GRAPHQL.EXECUTE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req graphql.Request
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		resp := app.GraphQL.Execute(c.Context(), req)
		return c.ReplyJSON(rawunified.UDPStatusOK, resp)
	})

	srv.UDP().Route("GRAPHQL.SUBSCRIBE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req GraphQLSubscriptionRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		subID, err := app.GraphQL.SubscribeUDP(c.Context(), c.PacketConn, c.RemoteAddr, req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"status":          "subscribed",
			"transport":       "udp",
			"subscription_id": subID,
		})
	})

	srv.UDP().Route("GRAPHQL.UNSUBSCRIBE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			SubscriptionID string `json:"subscription_id"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		app.GraphQL.Unsubscribe("udp:"+c.RemoteAddr.String(), req.SubscriptionID)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"status":          "unsubscribed",
			"subscription_id": req.SubscriptionID,
		})
	})

	// =========================================================================
	// Multi-Node Cluster Mesh & Realtime WAL Replication (UDP + TCP + WS)
	// =========================================================================

	// 1. UDP Envelope v1 Peer Discovery, Heartbeat & Gossip
	srv.UDP().Route("CLUSTER.PING", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var incoming ClusterBeacon
		if len(c.Payload) > 0 {
			if err := c.BindJSON(&incoming); err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
		}
		app.Cluster.heartbeatsReceived.Add(1)
		toSync, err := app.Cluster.IngestBeacon(incoming, c.RemoteAddr.String())
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeUnauthorized, err.Error())
		}
		replyBeacon := app.Cluster.BuildBeacon()
		go func(peers []ClusterPeerInfo) {
			for _, p := range peers {
				syncCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = app.Cluster.SyncFromPeerTCP(syncCtx, p.Addr)
				cancel()
			}
		}(toSync)
		return c.ReplyJSON(rawunified.UDPStatusOK, replyBeacon)
	})

	srv.UDP().Route("CLUSTER.DISCOVER", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		return c.ReplyJSON(rawunified.UDPStatusOK, app.Cluster.BuildBeacon())
	})

	srv.UDP().Route("CLUSTER.LEAVE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var incoming ClusterBeacon
		if len(c.Payload) > 0 {
			if err := c.BindJSON(&incoming); err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
		}
		if err := app.Cluster.verifyBeacon(incoming); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeUnauthorized, err.Error())
		}
		app.Cluster.MarkPeerLeft(incoming.NodeID)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"status":  "left",
			"node_id": incoming.NodeID,
		})
	})

	srv.UDP().Route("CLUSTER.VOTE.REQUEST", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req ClusterVoteRequest
		if len(c.Payload) > 0 {
			if err := c.BindJSON(&req); err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
		}
		resp, err := app.Cluster.HandleVoteRequest(req, c.RemoteAddr.String())
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeUnauthorized, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, resp)
	})

	// 2. TCP Envelope v1 Streaming WAL, Snapshot Sync, Consensus Election & ModelEvent Replication
	srv.TCP().Route("CLUSTER.VOTE.REQUEST", func(c *rawunified.TCPContext) error {
		var req ClusterVoteRequest
		if len(c.Envelope.Payload) > 0 {
			if err := json.Unmarshal(c.Envelope.Payload, &req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		resp, err := app.Cluster.HandleVoteRequest(req, "")
		if err != nil {
			return c.ReplyString(401, err.Error())
		}
		return c.ReplyJSON(200, resp)
	})

	srv.TCP().Route("CLUSTER.LEADER.ANNOUNCE", func(c *rawunified.TCPContext) error {
		var beacon ClusterBeacon
		if len(c.Envelope.Payload) > 0 {
			if err := json.Unmarshal(c.Envelope.Payload, &beacon); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		if err := app.Cluster.HandleLeaderAnnounce(beacon, ""); err != nil {
			return c.ReplyString(401, err.Error())
		}
		return c.ReplyJSON(200, app.Cluster.BuildBeacon())
	})

	srv.TCP().Route("CLUSTER.ELECT", func(c *rawunified.TCPContext) error {
		won, err := app.Cluster.StartElection(c.Context())
		return c.ReplyJSON(200, map[string]any{
			"won":    won,
			"error":  errString(err),
			"status": app.Cluster.Status(),
		})
	})

	srv.TCP().Route("CLUSTER.SNAPSHOT.EXPORT", func(c *rawunified.TCPContext) error {
		snap, err := app.DB.ExportReplicationSnapshot()
		if err != nil {
			return c.ReplyString(500, err.Error())
		}
		app.Cluster.snapshotsExported.Add(1)
		return c.ReplyJSON(200, snap)
	})

	srv.TCP().Route("CLUSTER.WAL.PULL", func(c *rawunified.TCPContext) error {
		var req struct {
			NodeID    string `json:"node_id"`
			SinceTxID uint64 `json:"since_tx_id"`
		}
		if len(c.Envelope.Payload) > 0 {
			if err := c.Bind(&req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		frames, contiguous := app.DB.WALReplication().FramesSince(req.SinceTxID)
		return c.ReplyJSON(200, map[string]any{
			"need_snapshot": !contiguous,
			"last_tx_id":    app.DB.LastTxID(),
			"frames":        frames,
		})
	})

	srv.TCP().Route("CLUSTER.WAL.SUBSCRIBE", func(c *rawunified.TCPContext) error {
		var req struct {
			NodeID    string `json:"node_id"`
			Addr      string `json:"addr"`
			SinceTxID uint64 `json:"since_tx_id"`
		}
		if len(c.Envelope.Payload) > 0 {
			if err := c.Bind(&req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		frames, contiguous := app.DB.WALReplication().FramesSince(req.SinceTxID)
		app.Cluster.registerTCPSubscriber(c.Conn, req.NodeID, req.Addr)

		if err := c.ReplyJSON(200, map[string]any{
			"status":          "subscribed",
			"node_id":         app.Cluster.NodeID(),
			"last_tx_id":      app.DB.LastTxID(),
			"need_snapshot":   !contiguous,
			"replayed_frames": len(frames),
		}); err != nil {
			return err
		}
		if contiguous {
			for _, f := range frames {
				if raw, mErr := json.Marshal(f); mErr == nil {
					if err := c.Conn.SendPush("cluster.wal.frame", raw, nil); err == nil {
						app.Cluster.walFramesPushed.Add(1)
					}
				}
			}
		}
		return nil
	})

	srv.TCP().Route("CLUSTER.WAL.UNSUBSCRIBE", func(c *rawunified.TCPContext) error {
		app.Cluster.unregisterTCPSubscriber(c.Conn)
		return c.ReplyJSON(200, map[string]any{
			"status": "unsubscribed",
		})
	})

	srv.TCP().Route("CLUSTER.WAL.PUSH", func(c *rawunified.TCPContext) error {
		var frame store.WALReplicationFrame
		if err := json.Unmarshal(c.Envelope.Payload, &frame); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if app.Cluster.IsPeerIsolated(frame.NodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		app.Cluster.walFramesReceived.Add(1)
		applied, err := app.DB.ApplyWALFrame(c.Context(), frame)
		if err != nil {
			if errors.Is(err, store.ErrStaleFencingToken) {
				app.Cluster.fencingRejections.Add(1)
				return c.ReplyJSON(200, map[string]any{
					"applied":       false,
					"stale_fencing": true,
					"error":         err.Error(),
					"current_term":  app.Cluster.Term(),
					"fencing_token": app.Cluster.FencingToken(),
					"leader_id":     app.Cluster.LeaderID(),
					"leader_addr":   app.Cluster.LeaderAddr(),
				})
			}
			return c.ReplyString(400, err.Error())
		}
		if applied {
			app.Cluster.walFramesApplied.Add(1)
			app.Cluster.updatePeerReplicatedTxID(frame.NodeID, frame.TxID)
		}
		return c.ReplyJSON(200, map[string]any{
			"applied":       applied,
			"last_tx_id":    app.DB.LastTxID(),
			"current_term":  app.Cluster.Term(),
			"fencing_token": app.Cluster.FencingToken(),
		})
	})

	srv.TCP().Route("CLUSTER.EVENT.PUSH", func(c *rawunified.TCPContext) error {
		var ev store.ModelEvent
		if err := json.Unmarshal(c.Envelope.Payload, &ev); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if app.Cluster.IsPeerIsolated(ev.OriginNodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		app.Cluster.modelEventsReceived.Add(1)
		applied := app.DB.ApplyReplicatedModelEvent(c.Context(), ev)
		if applied {
			app.Cluster.modelEventsApplied.Add(1)
		}
		return c.ReplyJSON(200, map[string]any{
			"applied": applied,
		})
	})

	srv.TCP().Route("CLUSTER.STATUS", func(c *rawunified.TCPContext) error {
		return c.ReplyJSON(200, app.Cluster.Status())
	})

	// 3. Distributed Cron Singleton Locks (`OnOneServer()`) over TCP Envelope v1
	srv.TCP().Route("CLUSTER.LOCK.ACQUIRE", func(c *rawunified.TCPContext) error {
		var req ClusterLockRequest
		if len(c.Envelope.Payload) > 0 {
			if err := json.Unmarshal(c.Envelope.Payload, &req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		resp, err := app.Cluster.HandleLockAcquire(req)
		if err != nil {
			return c.ReplyString(503, err.Error())
		}
		return c.ReplyJSON(200, resp)
	})

	srv.TCP().Route("CLUSTER.LOCK.RENEW", func(c *rawunified.TCPContext) error {
		var req ClusterLockRequest
		if len(c.Envelope.Payload) > 0 {
			if err := json.Unmarshal(c.Envelope.Payload, &req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		resp, err := app.Cluster.HandleLockRenew(req)
		if err != nil {
			return c.ReplyString(503, err.Error())
		}
		return c.ReplyJSON(200, resp)
	})

	srv.TCP().Route("CLUSTER.LOCK.RELEASE", func(c *rawunified.TCPContext) error {
		var req ClusterLockRequest
		if len(c.Envelope.Payload) > 0 {
			if err := json.Unmarshal(c.Envelope.Payload, &req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		if err := app.Cluster.HandleLockRelease(req); err != nil {
			return c.ReplyString(503, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"released": true,
		})
	})

	// 4. Cluster-Wide Work Stealing & Job Dispatch over TCP Envelope v1
	srv.TCP().Route("CLUSTER.QUEUE.STEAL", func(c *rawunified.TCPContext) error {
		var req struct {
			NodeID string   `json:"node_id"`
			Max    int      `json:"max"`
			Queues []string `json:"queues"`
		}
		if len(c.Envelope.Payload) > 0 {
			if err := json.Unmarshal(c.Envelope.Payload, &req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		if app.Cluster.IsPeerIsolated(req.NodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		stolen, err := app.Queue.StealPending(c.Context(), req.Max, req.Queues...)
		if err != nil {
			return c.ReplyString(500, err.Error())
		}
		if len(stolen) > 0 {
			app.Cluster.jobsStolenOut.Add(uint64(len(stolen)))
		}
		return c.ReplyJSON(200, map[string]any{
			"node_id": app.Cluster.NodeID(),
			"stolen":  len(stolen),
			"jobs":    stolen,
		})
	})

	srv.TCP().Route("CLUSTER.QUEUE.DISPATCH", func(c *rawunified.TCPContext) error {
		var req struct {
			NodeID string      `json:"node_id"`
			Jobs   []queue.Job `json:"jobs"`
		}
		if len(c.Envelope.Payload) > 0 {
			if err := json.Unmarshal(c.Envelope.Payload, &req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		if app.Cluster.IsPeerIsolated(req.NodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		accepted, err := app.Queue.AcceptStolenJobs(c.Context(), req.Jobs...)
		if err != nil {
			return c.ReplyString(500, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"node_id":  app.Cluster.NodeID(),
			"accepted": len(accepted),
			"jobs":     accepted,
		})
	})

	srv.TCP().Route("CLUSTER.QUEUE.STATUS", func(c *rawunified.TCPContext) error {
		return c.ReplyJSON(200, map[string]any{
			"node_id": app.Cluster.NodeID(),
			"stats":   app.Queue.Stats(),
		})
	})

	// 5. Cluster-Wide Dead-Letter Queue (DLQ) Inspection & Replay over TCP Envelope v1
	srv.TCP().Route("CLUSTER.DLQ.LIST", func(c *rawunified.TCPContext) error {
		dlq := app.Queue.DeadLetters()
		return c.ReplyJSON(200, map[string]any{
			"node_id": app.Cluster.NodeID(),
			"addr":    app.Cluster.LocalAddr(),
			"count":   len(dlq),
			"jobs":    dlq,
		})
	})

	srv.TCP().Route("CLUSTER.DLQ.REPLAY", func(c *rawunified.TCPContext) error {
		var req struct {
			NodeID        string `json:"node_id"`
			JobID         string `json:"job_id"`
			StealToCaller bool   `json:"steal_to_caller"`
		}
		if len(c.Envelope.Payload) > 0 {
			if err := json.Unmarshal(c.Envelope.Payload, &req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		if app.Cluster.IsPeerIsolated(req.NodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		if req.StealToCaller {
			var jobIDs []string
			if clean := strings.TrimSpace(req.JobID); clean != "" && clean != "*" {
				jobIDs = []string{clean}
			}
			extracted, err := app.Queue.ExtractDeadLetters(c.Context(), 0, jobIDs...)
			if err != nil {
				return c.ReplyString(500, err.Error())
			}
			return c.ReplyJSON(200, map[string]any{
				"node_id":   app.Cluster.NodeID(),
				"replayed":  len(extracted),
				"extracted": extracted,
			})
		}

		replayed := 0
		jobID := strings.TrimSpace(req.JobID)
		if jobID == "" || jobID == "*" {
			n, err := app.Queue.ReplayAllDeadLetters(c.Context())
			if err != nil {
				return c.ReplyString(500, err.Error())
			}
			replayed = n
		} else {
			if _, err := app.Queue.ReplayDeadLetter(c.Context(), jobID); err == nil {
				replayed = 1
			}
		}
		if replayed > 0 {
			app.Cluster.dlqJobsReplayed.Add(uint64(replayed))
		}
		return c.ReplyJSON(200, map[string]any{
			"node_id":  app.Cluster.NodeID(),
			"replayed": replayed,
		})
	})

	srv.WS().On("cluster.status", func(c *rawunified.WSContext) error {
		return c.Reply(200, app.Cluster.Status())
	})

	srv.WS().On("cluster.elect", func(c *rawunified.WSContext) error {
		won, err := app.Cluster.StartElection(c.Context())
		return c.Reply(200, map[string]any{
			"won":    won,
			"error":  errString(err),
			"status": app.Cluster.Status(),
		})
	})

	srv.WS().On("cluster.queue.steal", func(c *rawunified.WSContext) error {
		var req struct {
			PeerAddr   string   `json:"peer_addr"`
			MaxPerPeer int      `json:"max_per_peer"`
			Queues     []string `json:"queues"`
		}
		_ = c.Bind(&req)
		if req.MaxPerPeer <= 0 {
			req.MaxPerPeer = 10
		}
		var stolen []queue.Job
		var err error
		if strings.TrimSpace(req.PeerAddr) != "" {
			stolen, err = app.Cluster.StealWorkFromPeerTCP(c.Context(), req.PeerAddr, req.MaxPerPeer, req.Queues...)
		} else {
			stolen, err = app.Cluster.StealWorkFromPeers(c.Context(), req.MaxPerPeer, req.Queues...)
		}
		return c.Reply(200, map[string]any{
			"stolen": len(stolen),
			"jobs":   stolen,
			"error":  errString(err),
		})
	})

	srv.WS().On("cluster.dlq.list", func(c *rawunified.WSContext) error {
		entries, err := app.Cluster.ClusterDeadLetters(c.Context())
		return c.Reply(200, map[string]any{
			"count":   len(entries),
			"entries": entries,
			"error":   errString(err),
		})
	})

	srv.WS().On("cluster.dlq.replay", func(c *rawunified.WSContext) error {
		var req struct {
			JobID        string `json:"job_id"`
			StealToLocal bool   `json:"steal_to_local"`
		}
		_ = c.Bind(&req)
		replayed, err := app.Cluster.ReplayClusterDeadLetters(c.Context(), req.JobID, req.StealToLocal)
		return c.Reply(200, map[string]any{
			"replayed": replayed,
			"error":    errString(err),
		})
	})

	// =========================================================================
	// 6. Realtime Collaborative Presence & CRDT Channels (WS + TCP + UDP + HTTP)
	// =========================================================================

	// Cluster peer-to-peer Presence & CRDT replication routes (TCP & UDP)
	srv.TCP().Route("CLUSTER.PRESENCE.DELTA", func(c *rawunified.TCPContext) error {
		var delta realtime.PresenceChannelDelta
		if err := json.Unmarshal(c.Envelope.Payload, &delta); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if app.Cluster.IsPeerIsolated(delta.OriginNodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		app.Cluster.presenceDeltasReceived.Add(1)
		applied, err := app.Presence.ApplyDelta(c.Context(), delta)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		if applied {
			app.Cluster.presenceDeltasApplied.Add(1)
		}
		return c.ReplyJSON(200, map[string]any{
			"applied": applied,
			"node_id": app.Cluster.NodeID(),
		})
	})

	srv.TCP().Route("CLUSTER.PRESENCE.SNAPSHOT", func(c *rawunified.TCPContext) error {
		var req struct {
			NodeID   string   `json:"node_id"`
			Channels []string `json:"channels"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = json.Unmarshal(c.Envelope.Payload, &req)
		}
		if app.Cluster.IsPeerIsolated(req.NodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		snaps := app.Presence.ExportSnapshot(req.Channels...)
		return c.ReplyJSON(200, map[string]any{
			"node_id":   app.Cluster.NodeID(),
			"snapshots": snaps,
		})
	})

	srv.UDP().Route("CLUSTER.PRESENCE.DELTA", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var delta realtime.PresenceChannelDelta
		if err := c.BindJSON(&delta); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		if app.Cluster.IsPeerIsolated(delta.OriginNodeID) {
			return c.ReplyError(rawunified.UDPErrCodeUnauthorized, "cluster: peer isolated by partition")
		}
		app.Cluster.presenceDeltasReceived.Add(1)
		applied, err := app.Presence.ApplyDelta(c.Context(), delta)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		if applied {
			app.Cluster.presenceDeltasApplied.Add(1)
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"applied": applied,
			"node_id": app.Cluster.NodeID(),
		})
	})

	// WebSocket Presence & CRDT client routes
	srv.WS().On("presence.subscribe", func(c *rawunified.WSContext) error {
		var req PresenceSubscribeRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		snap, err := app.Cluster.SubscribePresenceWS(c.Context(), c.Session(), c.Conn(), req.Channel, req.resolveMember())
		if err != nil {
			return c.ReplyError(400, "PRESENCE_SUBSCRIBE_FAILED", err.Error())
		}
		return c.Reply(200, snap)
	})

	srv.WS().On("presence.unsubscribe", func(c *rawunified.WSContext) error {
		var req struct {
			Channel string `json:"channel"`
		}
		_ = c.Bind(&req)
		peerID := ""
		if c.Session() != nil {
			peerID = c.Session().ID()
		} else if c.Conn() != nil {
			peerID = c.Conn().RemoteAddr()
		}
		app.Cluster.UnsubscribePresence("ws:"+peerID, req.Channel)
		return c.Reply(200, map[string]any{
			"status":  "unsubscribed",
			"channel": req.Channel,
		})
	})

	srv.WS().On("presence.leave", func(c *rawunified.WSContext) error {
		var req struct {
			Channel  string `json:"channel"`
			ClientID string `json:"client_id"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		delta, removed := app.Presence.Leave(c.Context(), req.Channel, req.ClientID)
		return c.Reply(200, map[string]any{
			"removed":  removed,
			"delta":    delta,
			"snapshot": app.Presence.ChannelSnapshot(req.Channel),
		})
	})

	srv.WS().On("presence.typing", func(c *rawunified.WSContext) error {
		var req PresenceTypingRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		delta, err := app.Presence.UpdateTyping(c.Context(), req.Channel, req.ClientID, req.Field, req.IsTyping, req.DraftPreview)
		if err != nil {
			return c.ReplyError(400, "PRESENCE_TYPING_FAILED", err.Error())
		}
		return c.Reply(200, delta)
	})

	srv.WS().On("presence.cursor", func(c *rawunified.WSContext) error {
		var req PresenceCursorRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		delta, err := app.Presence.UpdateCursor(c.Context(), req.Channel, req.ClientID, req.Cursor)
		if err != nil {
			return c.ReplyError(400, "PRESENCE_CURSOR_FAILED", err.Error())
		}
		return c.Reply(200, delta)
	})

	srv.WS().On("presence.crdt.mutate", func(c *rawunified.WSContext) error {
		var req PresenceCRDTRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		snap, _, err := app.Presence.MutateCRDT(c.Context(), req.Channel, req.resolveOperation())
		if err != nil {
			return c.ReplyError(400, "PRESENCE_CRDT_FAILED", err.Error())
		}
		return c.Reply(200, snap)
	})

	srv.WS().On("presence.snapshot", func(c *rawunified.WSContext) error {
		var req struct {
			Channel string `json:"channel"`
		}
		_ = c.Bind(&req)
		return c.Reply(200, app.Presence.ChannelSnapshot(req.Channel))
	})

	// TCP Envelope v1 Presence & CRDT client routes
	srv.TCP().Route("PRESENCE.SUBSCRIBE", func(c *rawunified.TCPContext) error {
		var req PresenceSubscribeRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		snap, err := app.Cluster.SubscribePresenceTCP(c.Context(), c.Conn, req.Channel, req.resolveMember())
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, snap)
	})

	srv.TCP().Route("PRESENCE.UNSUBSCRIBE", func(c *rawunified.TCPContext) error {
		var req struct {
			Channel string `json:"channel"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		app.Cluster.UnsubscribePresence(fmt.Sprintf("tcp:%d", c.Conn.ID()), req.Channel)
		return c.ReplyJSON(200, map[string]any{
			"status":  "unsubscribed",
			"channel": req.Channel,
		})
	})

	srv.TCP().Route("PRESENCE.LEAVE", func(c *rawunified.TCPContext) error {
		var req struct {
			Channel  string `json:"channel"`
			ClientID string `json:"client_id"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		delta, removed := app.Presence.Leave(c.Context(), req.Channel, req.ClientID)
		return c.ReplyJSON(200, map[string]any{
			"removed":  removed,
			"delta":    delta,
			"snapshot": app.Presence.ChannelSnapshot(req.Channel),
		})
	})

	srv.TCP().Route("PRESENCE.TYPING", func(c *rawunified.TCPContext) error {
		var req PresenceTypingRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		delta, err := app.Presence.UpdateTyping(c.Context(), req.Channel, req.ClientID, req.Field, req.IsTyping, req.DraftPreview)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, delta)
	})

	srv.TCP().Route("PRESENCE.CURSOR", func(c *rawunified.TCPContext) error {
		var req PresenceCursorRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		delta, err := app.Presence.UpdateCursor(c.Context(), req.Channel, req.ClientID, req.Cursor)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, delta)
	})

	srv.TCP().Route("PRESENCE.CRDT.MUTATE", func(c *rawunified.TCPContext) error {
		var req PresenceCRDTRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		snap, _, err := app.Presence.MutateCRDT(c.Context(), req.Channel, req.resolveOperation())
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, snap)
	})

	srv.TCP().Route("PRESENCE.SNAPSHOT", func(c *rawunified.TCPContext) error {
		var req struct {
			Channel string `json:"channel"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		return c.ReplyJSON(200, app.Presence.ChannelSnapshot(req.Channel))
	})

	// UDP Envelope v1 Presence & CRDT client routes
	srv.UDP().Route("PRESENCE.SUBSCRIBE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req PresenceSubscribeRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		snap, err := app.Cluster.SubscribePresenceUDP(c.Context(), c.PacketConn, c.RemoteAddr, req.Channel, req.resolveMember())
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, snap)
	})

	srv.UDP().Route("PRESENCE.UNSUBSCRIBE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			Channel string `json:"channel"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		app.Cluster.UnsubscribePresence("udp:"+c.RemoteAddr.String(), req.Channel)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"status":  "unsubscribed",
			"channel": req.Channel,
		})
	})

	srv.UDP().Route("PRESENCE.LEAVE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			Channel  string `json:"channel"`
			ClientID string `json:"client_id"`
		}
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		delta, removed := app.Presence.Leave(c.Context(), req.Channel, req.ClientID)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"removed":  removed,
			"delta":    delta,
			"snapshot": app.Presence.ChannelSnapshot(req.Channel),
		})
	})

	srv.UDP().Route("PRESENCE.TYPING", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req PresenceTypingRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		delta, err := app.Presence.UpdateTyping(c.Context(), req.Channel, req.ClientID, req.Field, req.IsTyping, req.DraftPreview)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, delta)
	})

	srv.UDP().Route("PRESENCE.CURSOR", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req PresenceCursorRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		delta, err := app.Presence.UpdateCursor(c.Context(), req.Channel, req.ClientID, req.Cursor)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, delta)
	})

	srv.UDP().Route("PRESENCE.CRDT.MUTATE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req PresenceCRDTRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		snap, _, err := app.Presence.MutateCRDT(c.Context(), req.Channel, req.resolveOperation())
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, snap)
	})

	srv.UDP().Route("PRESENCE.SNAPSHOT", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			Channel string `json:"channel"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, app.Presence.ChannelSnapshot(req.Channel))
	})

	// =========================================================================
	// Distributed Full-Text (BM25F) & Vector (HNSW) Shard/Replica Synchronization
	// & Scatter-Gather Federated Hybrid RAG (`CLUSTER.RAG.SEARCH`) across WS, TCP, UDP
	// =========================================================================

	srv.TCP().Route("CLUSTER.SEARCH.DELTA", func(c *rawunified.TCPContext) error {
		var delta search.SearchReplicationDelta
		if err := c.Bind(&delta); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if app.Cluster.IsPeerIsolated(delta.OriginNodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		app.Cluster.searchDeltasReceived.Add(1)
		applied, err := app.Search.ApplyDelta(c.Context(), delta)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		if applied {
			app.Cluster.searchDeltasApplied.Add(1)
		}
		return c.ReplyJSON(200, map[string]any{
			"applied": applied,
			"node_id": app.Cluster.NodeID(),
		})
	})

	srv.TCP().Route("CLUSTER.SEARCH.SNAPSHOT", func(c *rawunified.TCPContext) error {
		var req struct {
			NodeID string `json:"node_id"`
			Shards []int  `json:"shards,omitempty"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = json.Unmarshal(c.Envelope.Payload, &req)
		}
		if app.Cluster.IsPeerIsolated(req.NodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		snap, err := app.Search.ExportSnapshot(req.Shards...)
		if err != nil {
			return c.ReplyString(500, err.Error())
		}
		return c.ReplyJSON(200, snap)
	})

	srv.TCP().Route("CLUSTER.VECTOR.DELTA", func(c *rawunified.TCPContext) error {
		var delta vector.VectorReplicationDelta
		if err := c.Bind(&delta); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if app.Cluster.IsPeerIsolated(delta.OriginNodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		app.Cluster.vectorDeltasReceived.Add(1)
		applied, err := app.Vectors.ApplyDelta(c.Context(), delta)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		if applied {
			app.Cluster.vectorDeltasApplied.Add(1)
		}
		return c.ReplyJSON(200, map[string]any{
			"applied": applied,
			"node_id": app.Cluster.NodeID(),
		})
	})

	srv.TCP().Route("CLUSTER.VECTOR.SNAPSHOT", func(c *rawunified.TCPContext) error {
		var req struct {
			NodeID string `json:"node_id"`
			Shards []int  `json:"shards,omitempty"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = json.Unmarshal(c.Envelope.Payload, &req)
		}
		if app.Cluster.IsPeerIsolated(req.NodeID) {
			return c.ReplyString(503, "cluster: peer isolated by partition")
		}
		snap, err := app.Vectors.ExportSnapshot(req.Shards...)
		if err != nil {
			return c.ReplyString(500, err.Error())
		}
		return c.ReplyJSON(200, snap)
	})

	srv.TCP().Route("CLUSTER.SEARCH.QUERY", func(c *rawunified.TCPContext) error {
		var req struct {
			search.SearchRequest
			LocalOnly bool `json:"local_only,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		var res *search.SearchResult
		var err error
		if req.LocalOnly || app.Cluster == nil {
			res, err = app.Search.Search(c.Context(), req.SearchRequest)
		} else {
			res, err = app.Cluster.ScatterGatherSearch(c.Context(), req.SearchRequest)
		}
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})

	srv.TCP().Route("CLUSTER.VECTOR.QUERY", func(c *rawunified.TCPContext) error {
		var req struct {
			vector.SearchRequest
			LocalOnly bool `json:"local_only,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		var hits []vector.Hit
		var err error
		if req.LocalOnly || app.Cluster == nil {
			hits, err = app.Vectors.Search(req.SearchRequest)
		} else {
			hits, err = app.Cluster.ScatterGatherVectorSearch(c.Context(), req.SearchRequest)
		}
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"hits": hits})
	})

	srv.TCP().Route("CLUSTER.RAG.SHARD_QUERY", func(c *rawunified.TCPContext) error {
		var req FederatedRAGRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, app.executeLocalShardRAG(c.Context(), req))
	})

	srv.TCP().Route("CLUSTER.RAG.SEARCH", func(c *rawunified.TCPContext) error {
		var req FederatedRAGRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res, err := app.FederatedHybridSearchRAG(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})

	srv.UDP().Route("CLUSTER.SEARCH.DELTA", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var delta search.SearchReplicationDelta
		if err := c.BindJSON(&delta); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		if app.Cluster.IsPeerIsolated(delta.OriginNodeID) {
			return c.ReplyError(rawunified.UDPErrCodeUnauthorized, "cluster: peer isolated by partition")
		}
		app.Cluster.searchDeltasReceived.Add(1)
		applied, err := app.Search.ApplyDelta(c.Context(), delta)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		if applied {
			app.Cluster.searchDeltasApplied.Add(1)
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"applied": applied,
			"node_id": app.Cluster.NodeID(),
		})
	})

	srv.UDP().Route("CLUSTER.VECTOR.DELTA", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var delta vector.VectorReplicationDelta
		if err := c.BindJSON(&delta); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		if app.Cluster.IsPeerIsolated(delta.OriginNodeID) {
			return c.ReplyError(rawunified.UDPErrCodeUnauthorized, "cluster: peer isolated by partition")
		}
		app.Cluster.vectorDeltasReceived.Add(1)
		applied, err := app.Vectors.ApplyDelta(c.Context(), delta)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		if applied {
			app.Cluster.vectorDeltasApplied.Add(1)
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"applied": applied,
			"node_id": app.Cluster.NodeID(),
		})
	})

	srv.UDP().Route("CLUSTER.SEARCH.QUERY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			search.SearchRequest
			LocalOnly bool `json:"local_only,omitempty"`
		}
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		var res *search.SearchResult
		var err error
		if req.LocalOnly || app.Cluster == nil {
			res, err = app.Search.Search(c.Context(), req.SearchRequest)
		} else {
			res, err = app.Cluster.ScatterGatherSearch(c.Context(), req.SearchRequest)
		}
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})

	srv.UDP().Route("CLUSTER.VECTOR.QUERY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			vector.SearchRequest
			LocalOnly bool `json:"local_only,omitempty"`
		}
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		var hits []vector.Hit
		var err error
		if req.LocalOnly || app.Cluster == nil {
			hits, err = app.Vectors.Search(req.SearchRequest)
		} else {
			hits, err = app.Cluster.ScatterGatherVectorSearch(c.Context(), req.SearchRequest)
		}
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"hits": hits})
	})

	srv.UDP().Route("CLUSTER.RAG.SHARD_QUERY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req FederatedRAGRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, app.executeLocalShardRAG(c.Context(), req))
	})

	srv.UDP().Route("CLUSTER.RAG.SEARCH", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req FederatedRAGRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res, err := app.FederatedHybridSearchRAG(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})

	handleWSClusterRAGSearch := func(c *rawunified.WSContext) error {
		var req FederatedRAGRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, err := app.FederatedHybridSearchRAG(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "CLUSTER_RAG_SEARCH_FAILED", err.Error())
		}
		return c.Reply(200, res)
	}
	srv.WS().On("cluster.rag.search", handleWSClusterRAGSearch)
	srv.WS().On("CLUSTER.RAG.SEARCH", handleWSClusterRAGSearch)

	srv.WS().On("cluster.search.query", func(c *rawunified.WSContext) error {
		var req struct {
			search.SearchRequest
			LocalOnly bool `json:"local_only,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		var res *search.SearchResult
		var err error
		if req.LocalOnly || app.Cluster == nil {
			res, err = app.Search.Search(c.Context(), req.SearchRequest)
		} else {
			res, err = app.Cluster.ScatterGatherSearch(c.Context(), req.SearchRequest)
		}
		if err != nil {
			return c.ReplyError(400, "CLUSTER_SEARCH_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})

	srv.WS().On("cluster.vector.query", func(c *rawunified.WSContext) error {
		var req struct {
			vector.SearchRequest
			LocalOnly bool `json:"local_only,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		var hits []vector.Hit
		var err error
		if req.LocalOnly || app.Cluster == nil {
			hits, err = app.Vectors.Search(req.SearchRequest)
		} else {
			hits, err = app.Cluster.ScatterGatherVectorSearch(c.Context(), req.SearchRequest)
		}
		if err != nil {
			return c.ReplyError(400, "CLUSTER_VECTOR_SEARCH_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"hits": hits})
	})

	srv.WS().On("cluster.index.sync", func(c *rawunified.WSContext) error {
		var req struct {
			PeerAddr string `json:"peer_addr"`
			Shards   []int  `json:"shards,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		if err := app.Cluster.SyncIndexesFromPeerTCP(c.Context(), req.PeerAddr, req.Shards...); err != nil {
			return c.ReplyError(502, "INDEX_SYNC_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{
			"status":       "synced",
			"search_stats": app.Search.Stats(),
			"vector_stats": app.Vectors.Stats(),
		})
	})

	app.UnifiedServer = srv
	app.configureCryptoUnifiedRoutes(srv)
	app.configureAnalyticsUnifiedRoutes(srv)
	app.configureAgentUnifiedRoutes(srv)
	app.configureCDCOutboxUnifiedRoutes(srv)
	app.configureSagaUnifiedRoutes(srv)
	app.configureGeoUnifiedRoutes(srv)
	app.configureMonitorUnifiedRoutes(srv)
	app.configureInspectorUnifiedRoutes(srv)
	app.configureReBACUnifiedRoutes(srv)
	app.configureCEPUnifiedRoutes(srv)

	// HTTP Presence & CRDT REST API endpoints
	app.Router.Get("/api/presence/snapshot", func(w http.ResponseWriter, r *http.Request) {
		ch := strings.TrimSpace(r.URL.Query().Get("channel"))
		if ch == "" {
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"node_id":   app.Cluster.NodeID(),
				"channels":  app.Presence.Channels(),
				"snapshots": app.Presence.ExportSnapshot(),
			})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, app.Presence.ChannelSnapshot(ch))
	}).Name("presence.snapshot")

	app.Router.Post("/api/presence/join", func(w http.ResponseWriter, r *http.Request) {
		var req PresenceSubscribeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		m := req.resolveMember()
		if m == nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": "member or client_id is required"})
			return
		}
		if m.Transport == "" {
			m.Transport = "http"
		}
		snap, _, err := app.Presence.Join(r.Context(), req.Channel, *m)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, snap)
	}).Name("presence.join")

	app.Router.Post("/api/presence/leave", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Channel  string `json:"channel"`
			ClientID string `json:"client_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		delta, removed := app.Presence.Leave(r.Context(), req.Channel, req.ClientID)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"removed":  removed,
			"delta":    delta,
			"snapshot": app.Presence.ChannelSnapshot(req.Channel),
		})
	}).Name("presence.leave")

	app.Router.Post("/api/presence/typing", func(w http.ResponseWriter, r *http.Request) {
		var req PresenceTypingRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		delta, err := app.Presence.UpdateTyping(r.Context(), req.Channel, req.ClientID, req.Field, req.IsTyping, req.DraftPreview)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, delta)
	}).Name("presence.typing")

	app.Router.Post("/api/presence/cursor", func(w http.ResponseWriter, r *http.Request) {
		var req PresenceCursorRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		delta, err := app.Presence.UpdateCursor(r.Context(), req.Channel, req.ClientID, req.Cursor)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, delta)
	}).Name("presence.cursor")

	app.Router.Post("/api/presence/crdt", func(w http.ResponseWriter, r *http.Request) {
		var req PresenceCRDTRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		snap, _, err := app.Presence.MutateCRDT(r.Context(), req.Channel, req.resolveOperation())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, snap)
	}).Name("presence.crdt")

	app.Router.Get("/api/unified/metrics", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, app.UnifiedServer.MetricsSnapshot())
	}).Name("unified.metrics")

	app.Router.Get("/api/unified/protocols", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, rawunified.ProtocolSupportMatrix())
	}).Name("unified.protocols")

	app.Router.Post("/api/eloquent/time-travel", func(w http.ResponseWriter, r *http.Request) {
		var spec store.LiveQuerySpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		items, err := app.ModelEventHub.TimeTravelQuerySpec(r.Context(), spec)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"table":      spec.Table,
			"as_of_tx":   spec.AsOfTx,
			"as_of_time": spec.AsOfTime,
			"count":      len(items),
			"items":      items,
		})
	}).Name("eloquent.time_travel")

	app.Router.Get("/api/eloquent/tx/diff", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var req TxDiffRequest
		if v := strings.TrimSpace(q.Get("tx_id")); v != "" {
			req.TxID, _ = strconv.ParseUint(v, 10, 64)
		}
		if v := strings.TrimSpace(q.Get("from_tx_id")); v != "" {
			req.FromTxID, _ = strconv.ParseUint(v, 10, 64)
		}
		if v := strings.TrimSpace(q.Get("to_tx_id")); v != "" {
			req.ToTxID, _ = strconv.ParseUint(v, 10, 64)
		}
		res, err := app.ModelEventHub.InspectDiffSpec(req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}).Name("eloquent.tx.diff")

	app.Router.Get("/api/eloquent/tx/history", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var sinceTxID uint64
		var limit int
		if v := strings.TrimSpace(q.Get("since_tx_id")); v != "" {
			sinceTxID, _ = strconv.ParseUint(v, 10, 64)
		}
		if v := strings.TrimSpace(q.Get("limit")); v != "" {
			limit, _ = strconv.Atoi(v)
		}
		entries := TxHistory(app, sinceTxID, limit)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"since_tx_id": sinceTxID,
			"count":       len(entries),
			"entries":     entries,
		})
	}).Name("eloquent.tx.history")

	app.Router.Post("/api/eloquent/pitr/recover", func(w http.ResponseWriter, r *http.Request) {
		var req PITRRecoverRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		newTxID, targetTxID, err := app.ModelEventHub.RecoverPointInTime(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"recovered":       true,
			"target_tx_id":    targetTxID,
			"target_time":     req.TargetTime,
			"recovered_tx_id": newTxID,
		})
	}).Name("eloquent.pitr.recover")

	app.Router.Get("/_rawgo/unified/subprocess-pools", func(w http.ResponseWriter, r *http.Request) {
		snaps := app.SubprocessPoolsSnapshot()
		workerStats, lastReaped := app.SubprocessPoolsResourceDetails()
		cgProbe := rawunified.ProbeLinuxCgroupV2Hierarchy(r.URL.Query().Get("mount_root"))
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"version":          rawunified.Version,
			"count":            len(snaps),
			"pools":            snaps,
			"worker_resources": workerStats,
			"last_reaped":      lastReaped,
			"cgroup_v2_probe":  cgProbe,
		})
	}).Name("unified.subprocess_pools.status")

	app.Router.Get("/_rawgo/unified/adaptive-limiters", func(w http.ResponseWriter, _ *http.Request) {
		snaps := app.AdaptiveLimitersSnapshot()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"version":  rawunified.Version,
			"count":    len(snaps),
			"limiters": snaps,
		})
	}).Name("unified.adaptive_limiters.status")

	app.Router.Get("/_rawgo/unified/hitless-handoff", func(w http.ResponseWriter, _ *http.Request) {
		snaps := app.HitlessHandoffSnapshot()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"version":      rawunified.Version,
			"count":        len(snaps),
			"coordinators": snaps,
		})
	}).Name("unified.hitless_handoff.status")

	app.Router.Get("/_rawgo/unified/drain-status", func(w http.ResponseWriter, _ *http.Request) {
		snaps := app.DrainControllersSnapshot()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"version":     rawunified.Version,
			"count":       len(snaps),
			"controllers": snaps,
		})
	}).Name("unified.drain_backpressure.status")

	app.Router.Get("/_rawgo/unified/fair-queue-status", func(w http.ResponseWriter, _ *http.Request) {
		snaps := app.TenantFairQueueSnapshots()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"version":    rawunified.Version,
			"count":      len(snaps),
			"schedulers": snaps,
		})
	}).Name("unified.tenant_fair_queue.status")

	app.Router.Get("/_rawgo/unified/deadline-budget-status", func(w http.ResponseWriter, _ *http.Request) {
		snaps := app.DeadlineBudgetSnapshots()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"version":     rawunified.Version,
			"count":       len(snaps),
			"controllers": snaps,
		})
	}).Name("unified.deadline_budget.status")

	app.Router.Get("/_rawgo/unified/codel-status", func(w http.ResponseWriter, _ *http.Request) {
		snaps := app.CoDelLifoSnapshots()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"version":     rawunified.Version,
			"count":       len(snaps),
			"controllers": snaps,
		})
	}).Name("unified.codel_lifo.status")

	app.Router.Get("/_rawgo/unified/cost-limiter-status", func(w http.ResponseWriter, _ *http.Request) {
		snaps := app.CostWeightedLimiterSnapshots()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"version":  rawunified.Version,
			"count":    len(snaps),
			"limiters": snaps,
		})
	}).Name("unified.cost_limiter.status")

	return nil
}

// StartHitlessHandoffCoordinator starts an authenticated 0600 Unix-domain SCM_RIGHTS
// socket handoff coordinator on srv (defaulting to app.UnifiedServer when srv is nil)
// and registers it under name for automatic teardown on app.Shutdown(ctx) and live
// observability on /_rawgo/unified/hitless-handoff.
func (app *App) StartHitlessHandoffCoordinator(ctx context.Context, name string, srv *rawunified.Server, cfg rawunified.HitlessHandoffConfig) (*rawunified.HitlessHandoffCoordinator, error) {
	if app == nil {
		return nil, errors.New("mvc/unified: nil App")
	}
	target := srv
	if target == nil {
		target = app.UnifiedServer
	}
	if target == nil {
		return nil, errors.New("mvc/unified: nil unified.Server")
	}
	coord, err := target.StartHitlessHandoffCoordinator(ctx, cfg)
	if err != nil {
		return nil, err
	}
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "default"
	}
	app.hitlessCoordsMu.Lock()
	if app.hitlessCoords == nil {
		app.hitlessCoords = make(map[string]*rawunified.HitlessHandoffCoordinator)
	}
	if prev := app.hitlessCoords[clean]; prev != nil && prev != coord {
		_ = prev.Close()
	}
	app.hitlessCoords[clean] = coord
	app.hitlessCoordsMu.Unlock()
	return coord, nil
}

// InheritHitlessListeners performs the authenticated HMAC-SHA-256 challenge-response handshake
// over socketPath and inherits the predecessor's live TCP + UDP listener file descriptors via SCM_RIGHTS
// using the exact public rawgo-unified implementation.
func (app *App) InheritHitlessListeners(ctx context.Context, socketPath string, authSecret []byte, successorGen uint64, timeout time.Duration) (*rawunified.HitlessInheritedSession, error) {
	return rawunified.InheritHitlessListeners(ctx, socketPath, authSecret, successorGen, timeout)
}

// HitlessHandoffSnapshot returns point-in-time snapshots of all registered HitlessHandoffCoordinator instances.
func (app *App) HitlessHandoffSnapshot() map[string]rawunified.HitlessHandoffSnapshot {
	out := make(map[string]rawunified.HitlessHandoffSnapshot)
	if app == nil {
		return out
	}
	app.hitlessCoordsMu.RLock()
	defer app.hitlessCoordsMu.RUnlock()
	for name, c := range app.hitlessCoords {
		if c != nil {
			out[name] = c.Snapshot()
		}
	}
	return out
}

func (app *App) shutdownHitlessHandoffCoordinators() error {
	if app == nil {
		return nil
	}
	app.hitlessCoordsMu.Lock()
	coords := app.hitlessCoords
	app.hitlessCoords = nil
	app.hitlessCoordsMu.Unlock()

	var errs []error
	for _, c := range coords {
		if c != nil {
			if err := c.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// NewAdaptiveConcurrencyLimiter constructs a zero-goroutine RTT-driven
// *rawunified.AdaptiveConcurrencyLimiter (AlgorithmVegas or AlgorithmGradient2) and
// registers it under name for /_rawgo/unified/adaptive-limiters observability.
func (app *App) NewAdaptiveConcurrencyLimiter(name string, cfg rawunified.AdaptiveConcurrencyConfig) *rawunified.AdaptiveConcurrencyLimiter {
	lim := rawunified.NewAdaptiveConcurrencyLimiter(cfg)
	app.RegisterAdaptiveConcurrencyLimiter(name, lim)
	return lim
}

// RegisterAdaptiveConcurrencyLimiter registers an existing *rawunified.AdaptiveConcurrencyLimiter
// under name for diagnostic inspection on /_rawgo/unified/adaptive-limiters.
func (app *App) RegisterAdaptiveConcurrencyLimiter(name string, limiter *rawunified.AdaptiveConcurrencyLimiter) {
	if app == nil || limiter == nil {
		return
	}
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "default"
	}
	app.adaptiveLimitersMu.Lock()
	if app.adaptiveLimiters == nil {
		app.adaptiveLimiters = make(map[string]*rawunified.AdaptiveConcurrencyLimiter)
	}
	app.adaptiveLimiters[clean] = limiter
	app.adaptiveLimitersMu.Unlock()
}

// AdaptiveConcurrencyMiddleware wraps a router route or group with limiter.WrapHTTP,
// registering limiter under name when non-empty.
func (app *App) AdaptiveConcurrencyMiddleware(name string, limiter *rawunified.AdaptiveConcurrencyLimiter) router.Middleware {
	if limiter == nil {
		limiter = rawunified.NewAdaptiveConcurrencyLimiter(rawunified.DefaultAdaptiveConcurrencyConfig())
	}
	if app != nil && strings.TrimSpace(name) != "" {
		app.RegisterAdaptiveConcurrencyLimiter(name, limiter)
	}
	return func(next http.Handler) http.Handler {
		return limiter.WrapHTTP(next)
	}
}

// AdaptiveLimitersSnapshot returns lock-free point-in-time snapshots of all registered
// AdaptiveConcurrencyLimiter instances keyed by name.
func (app *App) AdaptiveLimitersSnapshot() map[string]rawunified.AdaptiveConcurrencySnapshot {
	out := make(map[string]rawunified.AdaptiveConcurrencySnapshot)
	if app == nil {
		return out
	}
	app.adaptiveLimitersMu.RLock()
	defer app.adaptiveLimitersMu.RUnlock()
	for name, lim := range app.adaptiveLimiters {
		if lim != nil {
			out[name] = lim.Snapshot()
		}
	}
	return out
}

// ProbeCgroupV2Hierarchy inspects Linux cgroup v2 controller availability, active subtree_control,
// delegation write permissions, and Linux 5.14+ cgroup.kill support using rawgo-unified.
func (app *App) ProbeCgroupV2Hierarchy(mountRoot string) rawunified.CgroupV2ProbeReport {
	return rawunified.ProbeLinuxCgroupV2Hierarchy(mountRoot)
}

// NewSubprocessPool constructs a validated *rawunified.SubprocessExecutionPool using the
// same public rawgo-unified implementation as standalone applications and registers it
// with app so app.Shutdown(ctx) deterministically drains/kills and reaps all child worker
// OS processes. In accordance with RawGo's explicit lifecycle boundary, NewSubprocessPool
// never spawns OS processes or goroutines until pool.Start(ctx) is called (or lazily on
// Execute when cfg.AutoStart is true).
func (app *App) NewSubprocessPool(cfg rawunified.SubprocessPoolConfig) (*rawunified.SubprocessExecutionPool, error) {
	pool, err := rawunified.NewSubprocessExecutionPool(cfg)
	if err != nil {
		return nil, err
	}
	app.RegisterSubprocessPool(pool)
	return pool, nil
}

// RegisterSubprocessPool registers an existing *rawunified.SubprocessExecutionPool for
// automatic teardown during app.Shutdown(ctx).
func (app *App) RegisterSubprocessPool(pool *rawunified.SubprocessExecutionPool) {
	if app == nil || pool == nil {
		return
	}
	app.subprocessPoolsMu.Lock()
	defer app.subprocessPoolsMu.Unlock()
	for _, existing := range app.subprocessPools {
		if existing == pool {
			return
		}
	}
	app.subprocessPools = append(app.subprocessPools, pool)
}

// SubprocessPoolsSnapshot returns point-in-time supervision counters for all registered
// SubprocessExecutionPool instances on app.
func (app *App) SubprocessPoolsSnapshot() []rawunified.SubprocessPoolSnapshot {
	if app == nil {
		return nil
	}
	app.subprocessPoolsMu.Lock()
	pools := append([]*rawunified.SubprocessExecutionPool(nil), app.subprocessPools...)
	app.subprocessPoolsMu.Unlock()

	out := make([]rawunified.SubprocessPoolSnapshot, len(pools))
	for i, p := range pools {
		out[i] = p.Snapshot()
	}
	return out
}

// SubprocessPoolsResourceDetails returns per-worker OS/cgroup v2 resource statistics and
// the most recently reaped worker telemetry for each registered SubprocessExecutionPool.
func (app *App) SubprocessPoolsResourceDetails() (map[string][]rawunified.SubprocessWorkerResourceStats, map[string]rawunified.SubprocessWorkerResourceStats) {
	workers := make(map[string][]rawunified.SubprocessWorkerResourceStats)
	reaped := make(map[string]rawunified.SubprocessWorkerResourceStats)
	if app == nil {
		return workers, reaped
	}
	app.subprocessPoolsMu.Lock()
	pools := append([]*rawunified.SubprocessExecutionPool(nil), app.subprocessPools...)
	app.subprocessPoolsMu.Unlock()

	for i, p := range pools {
		if p == nil {
			continue
		}
		key := fmt.Sprintf("pool_%d", i)
		workers[key] = p.WorkerResourceStats()
		if last, ok := p.LastReapedWorkerStats(); ok {
			reaped[key] = last
		}
	}
	return workers, reaped
}

func (app *App) shutdownSubprocessPools(ctx context.Context) error {
	if app == nil {
		return nil
	}
	app.subprocessPoolsMu.Lock()
	pools := append([]*rawunified.SubprocessExecutionPool(nil), app.subprocessPools...)
	app.subprocessPoolsMu.Unlock()

	var errs []error
	for _, p := range pools {
		if p == nil {
			continue
		}
		if err := p.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// NewUnifiedServer constructs a *rawunified.Server with optional functional overrides.
func (app *App) NewUnifiedServer(opts ...rawunified.ServerOption) (*rawunified.Server, error) {
	return rawunified.New(opts...)
}

// MountStandaloneTCPServerOnUnified is an application-owned adapter in MVC that connects
// a standalone *rawtcp.Server (from rawgo-tcp) onto the unified server's shared TCP listener
// using TCPService.ConnHandler (standard net.Conn), without coupling rawgo-unified to rawgo-tcp.
func (app *App) MountStandaloneTCPServerOnUnified(name string, prefix []byte, standalone *rawtcp.Server) error {
	if standalone == nil {
		return &rawunified.UnifiedError{
			Code:      rawunified.ErrCodeInvalidConfig,
			Transport: "tcp",
			Message:   "nil standalone *rawtcp.Server",
		}
	}
	return app.UnifiedServer.RegisterTCPService(rawunified.TCPService{
		Name:   name,
		Prefix: prefix,
		ConnHandler: func(ctx context.Context, conn net.Conn) error {
			return standalone.HandleConn(ctx, conn)
		},
	})
}

// EnableDrainBackpressure enables lock-free drain-aware load shedding on srv (defaulting to app.UnifiedServer
// when srv is nil) and registers the resulting *rawunified.DrainController under name for /_rawgo/unified/drain-status.
func (app *App) EnableDrainBackpressure(name string, srv *rawunified.Server, policy rawunified.DrainBackpressurePolicy) *rawunified.DrainController {
	target := srv
	if target == nil && app != nil {
		target = app.UnifiedServer
	}
	var dc *rawunified.DrainController
	if target != nil {
		dc = target.EnableDrainBackpressure(policy)
	} else {
		dc = rawunified.NewDrainController(policy)
	}
	app.RegisterDrainController(name, dc)
	return dc
}

// RegisterDrainController registers an existing *rawunified.DrainController under name for
// observability on /_rawgo/unified/drain-status.
func (app *App) RegisterDrainController(name string, dc *rawunified.DrainController) {
	if app == nil || dc == nil {
		return
	}
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "default"
	}
	app.drainControllersMu.Lock()
	if app.drainControllers == nil {
		app.drainControllers = make(map[string]*rawunified.DrainController)
	}
	app.drainControllers[clean] = dc
	app.drainControllersMu.Unlock()
}

// DrainLoadShedMiddleware wraps a router route or group with dc.WrapHTTP (emitting `Connection: close` and
// `X-RawGo-Drain-State: draining` during graceful drain and shedding excess arrivals with `503` + `Retry-After`).
func (app *App) DrainLoadShedMiddleware(name string, dc *rawunified.DrainController) router.Middleware {
	if dc == nil {
		dc = rawunified.NewDrainController(rawunified.DefaultDrainBackpressurePolicy())
	}
	if app != nil && strings.TrimSpace(name) != "" {
		app.RegisterDrainController(name, dc)
	}
	return func(next http.Handler) http.Handler {
		return dc.WrapHTTP(next)
	}
}

// DrainControllersSnapshot returns lock-free point-in-time snapshots of all registered DrainController instances.
func (app *App) DrainControllersSnapshot() map[string]rawunified.DrainSnapshot {
	out := make(map[string]rawunified.DrainSnapshot)
	if app == nil {
		return out
	}
	app.drainControllersMu.RLock()
	for name, dc := range app.drainControllers {
		if dc != nil {
			out[name] = dc.Snapshot()
		}
	}
	app.drainControllersMu.RUnlock()
	if app.UnifiedServer != nil && app.UnifiedServer.DrainController() != nil {
		if _, exists := out["unified_server"]; !exists {
			out["unified_server"] = app.UnifiedServer.DrainSnapshot()
		}
	}
	return out
}

// EnableTenantFairQueue enables Virtual-Finish-Time Weighted Fair-Queue admission scheduling on srv
// (defaulting to app.UnifiedServer when srv is nil) and registers it under name for /_rawgo/unified/fair-queue-status.
func (app *App) EnableTenantFairQueue(name string, srv *rawunified.Server, cfg rawunified.TenantFairQueueConfig) *rawunified.TenantFairQueueScheduler {
	target := srv
	if target == nil && app != nil {
		target = app.UnifiedServer
	}
	var sched *rawunified.TenantFairQueueScheduler
	if target != nil {
		sched = target.EnableTenantFairQueue(cfg)
	} else {
		sched = rawunified.NewTenantFairQueueScheduler(cfg)
	}
	app.RegisterTenantFairQueue(name, sched)
	return sched
}

// RegisterTenantFairQueue registers a *rawunified.TenantFairQueueScheduler under name for observability.
func (app *App) RegisterTenantFairQueue(name string, sched *rawunified.TenantFairQueueScheduler) {
	if app == nil || sched == nil {
		return
	}
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "default"
	}
	app.fairQueueSchedulersMu.Lock()
	if app.fairQueueSchedulers == nil {
		app.fairQueueSchedulers = make(map[string]*rawunified.TenantFairQueueScheduler)
	}
	app.fairQueueSchedulers[clean] = sched
	app.fairQueueSchedulersMu.Unlock()
}

// TenantFairQueueMiddleware wraps a router route or group with sched.WrapHTTP(extractor).
func (app *App) TenantFairQueueMiddleware(name string, sched *rawunified.TenantFairQueueScheduler, extractor func(*http.Request) string) router.Middleware {
	if sched == nil {
		sched = rawunified.NewTenantFairQueueScheduler(rawunified.DefaultTenantFairQueueConfig())
	}
	if app != nil && strings.TrimSpace(name) != "" {
		app.RegisterTenantFairQueue(name, sched)
	}
	mw := sched.WrapHTTP(extractor)
	return func(next http.Handler) http.Handler {
		return mw(next)
	}
}

// TenantFairQueueSnapshots returns point-in-time snapshots of all registered TenantFairQueueScheduler instances.
func (app *App) TenantFairQueueSnapshots() map[string]rawunified.TenantFairQueueSnapshot {
	out := make(map[string]rawunified.TenantFairQueueSnapshot)
	if app == nil {
		return out
	}
	app.fairQueueSchedulersMu.RLock()
	for name, sched := range app.fairQueueSchedulers {
		if sched != nil {
			out[name] = sched.Snapshot()
		}
	}
	app.fairQueueSchedulersMu.RUnlock()
	if app.UnifiedServer != nil {
		if snap, ok := app.UnifiedServer.TenantFairQueueSnapshot(); ok {
			if _, exists := out["unified_server"]; !exists {
				out["unified_server"] = snap
			}
		}
	}
	return out
}

// EnableDeadlineBudget enables inbound deadline-budget parsing, clamping, and pre-execution insufficient-budget
// 504 shedding on srv (defaulting to app.UnifiedServer when srv is nil).
func (app *App) EnableDeadlineBudget(name string, srv *rawunified.Server, policy rawunified.DeadlineBudgetPolicy) *rawunified.DeadlineBudgetController {
	target := srv
	if target == nil && app != nil {
		target = app.UnifiedServer
	}
	var ctrl *rawunified.DeadlineBudgetController
	if target != nil {
		ctrl = target.EnableDeadlineBudget(policy)
	} else {
		ctrl = rawunified.NewDeadlineBudgetController(policy)
	}
	app.RegisterDeadlineBudget(name, ctrl)
	return ctrl
}

// RegisterDeadlineBudget registers a *rawunified.DeadlineBudgetController under name for observability.
func (app *App) RegisterDeadlineBudget(name string, ctrl *rawunified.DeadlineBudgetController) {
	if app == nil || ctrl == nil {
		return
	}
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "default"
	}
	app.deadlineControllersMu.Lock()
	if app.deadlineControllers == nil {
		app.deadlineControllers = make(map[string]*rawunified.DeadlineBudgetController)
	}
	app.deadlineControllers[clean] = ctrl
	app.deadlineControllersMu.Unlock()
}

// DeadlineBudgetMiddleware wraps a router route or group with ctrl.WrapHTTP (or rawunified.DeadlineBudgetMiddleware).
func (app *App) DeadlineBudgetMiddleware(name string, ctrl *rawunified.DeadlineBudgetController) router.Middleware {
	if ctrl == nil {
		ctrl = rawunified.NewDeadlineBudgetController(rawunified.DefaultDeadlineBudgetPolicy())
	}
	if app != nil && strings.TrimSpace(name) != "" {
		app.RegisterDeadlineBudget(name, ctrl)
	}
	return func(next http.Handler) http.Handler {
		return ctrl.WrapHTTP(next)
	}
}

// DeadlineBudgetSnapshots returns point-in-time snapshots of all registered DeadlineBudgetController instances.
func (app *App) DeadlineBudgetSnapshots() map[string]rawunified.DeadlineBudgetSnapshot {
	out := make(map[string]rawunified.DeadlineBudgetSnapshot)
	if app == nil {
		return out
	}
	app.deadlineControllersMu.RLock()
	for name, ctrl := range app.deadlineControllers {
		if ctrl != nil {
			out[name] = ctrl.Snapshot()
		}
	}
	app.deadlineControllersMu.RUnlock()
	if app.UnifiedServer != nil {
		if snap, ok := app.UnifiedServer.DeadlineBudgetSnapshot(); ok {
			if _, exists := out["unified_server"]; !exists {
				out["unified_server"] = snap
			}
		}
	}
	return out
}

// NewCoDelLifoAdmission creates and registers a Nichols-Jacobson CoDel adaptive FIFO/LIFO admission controller.
func (app *App) NewCoDelLifoAdmission(name string, cfg rawunified.CoDelLifoConfig) *rawunified.CoDelLifoAdmissionController {
	ctrl := rawunified.NewCoDelLifoAdmissionController(cfg)
	app.RegisterCoDelLifoAdmission(name, ctrl)
	return ctrl
}

// RegisterCoDelLifoAdmission registers a *rawunified.CoDelLifoAdmissionController under name for /_rawgo/unified/codel-status.
func (app *App) RegisterCoDelLifoAdmission(name string, ctrl *rawunified.CoDelLifoAdmissionController) {
	if app == nil || ctrl == nil {
		return
	}
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "default"
	}
	app.codelControllersMu.Lock()
	if app.codelControllers == nil {
		app.codelControllers = make(map[string]*rawunified.CoDelLifoAdmissionController)
	}
	app.codelControllers[clean] = ctrl
	app.codelControllersMu.Unlock()
}

// CoDelLifoMiddleware wraps a router route or group with ctrl.Middleware.
func (app *App) CoDelLifoMiddleware(name string, ctrl *rawunified.CoDelLifoAdmissionController) router.Middleware {
	if ctrl == nil {
		ctrl = rawunified.NewCoDelLifoAdmissionController(rawunified.DefaultCoDelLifoConfig())
	}
	if app != nil && strings.TrimSpace(name) != "" {
		app.RegisterCoDelLifoAdmission(name, ctrl)
	}
	return func(next http.Handler) http.Handler {
		return ctrl.Middleware(next)
	}
}

// CoDelLifoSnapshots returns point-in-time snapshots of all registered CoDelLifoAdmissionController instances.
func (app *App) CoDelLifoSnapshots() map[string]rawunified.CoDelLifoSnapshot {
	out := make(map[string]rawunified.CoDelLifoSnapshot)
	if app == nil {
		return out
	}
	app.codelControllersMu.RLock()
	for name, ctrl := range app.codelControllers {
		if ctrl != nil {
			out[name] = ctrl.Snapshot()
		}
	}
	app.codelControllersMu.RUnlock()
	return out
}

// NewCostWeightedLimiter creates and registers a multi-dimensional CostWeightedTokenLimiter.
func (app *App) NewCostWeightedLimiter(name string, cfg rawunified.CostWeightedLimiterConfig) *rawunified.CostWeightedTokenLimiter {
	lim := rawunified.NewCostWeightedTokenLimiter(cfg)
	app.RegisterCostWeightedLimiter(name, lim)
	return lim
}

// RegisterCostWeightedLimiter registers a *rawunified.CostWeightedTokenLimiter under name for /_rawgo/unified/cost-limiter-status.
func (app *App) RegisterCostWeightedLimiter(name string, lim *rawunified.CostWeightedTokenLimiter) {
	if app == nil || lim == nil {
		return
	}
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "default"
	}
	app.costLimitersMu.Lock()
	if app.costLimiters == nil {
		app.costLimiters = make(map[string]*rawunified.CostWeightedTokenLimiter)
	}
	app.costLimiters[clean] = lim
	app.costLimitersMu.Unlock()
}

// CostWeightedMiddleware wraps a router route or group with lim.Middleware(costClassifier).
func (app *App) CostWeightedMiddleware(name string, lim *rawunified.CostWeightedTokenLimiter, costClassifier func(*http.Request) int) router.Middleware {
	if lim == nil {
		lim = rawunified.NewCostWeightedTokenLimiter(rawunified.DefaultCostWeightedLimiterConfig())
	}
	if app != nil && strings.TrimSpace(name) != "" {
		app.RegisterCostWeightedLimiter(name, lim)
	}
	mw := lim.Middleware(costClassifier)
	return func(next http.Handler) http.Handler {
		return mw(next)
	}
}

// CostWeightedLimiterSnapshots returns point-in-time snapshots of all registered CostWeightedTokenLimiter instances.
func (app *App) CostWeightedLimiterSnapshots() map[string]rawunified.CostWeightedLimiterSnapshot {
	out := make(map[string]rawunified.CostWeightedLimiterSnapshot)
	if app == nil {
		return out
	}
	app.costLimitersMu.RLock()
	for name, lim := range app.costLimiters {
		if lim != nil {
			out[name] = lim.Snapshot()
		}
	}
	app.costLimitersMu.RUnlock()
	return out
}

