package mvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

type mvcProblem struct {
	Type     string              `json:"type"`
	Code     string              `json:"code,omitempty"`
	Title    string              `json:"title"`
	Status   int                 `json:"status"`
	Detail   string              `json:"detail,omitempty"`
	Instance string              `json:"instance,omitempty"`
	Errors   map[string][]string `json:"errors,omitempty"`
}

func writeMVCProblem(w http.ResponseWriter, r *http.Request, p mvcProblem) error {
	if p.Status <= 0 {
		p.Status = http.StatusBadRequest
	}
	if p.Type == "" {
		if p.Code != "" {
			p.Type = "urn:rawgo:problem:" + strings.ToLower(p.Code)
		} else {
			p.Type = "about:blank"
		}
	}
	if p.Title == "" {
		p.Title = http.StatusText(p.Status)
	}
	if p.Instance == "" && r != nil && r.URL != nil {
		p.Instance = r.URL.Path
	}
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(p.Status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	return enc.Encode(p)
}

func (app *App) configBool(key string, def bool) bool {
	if app == nil || app.Config == nil {
		return def
	}
	v, err := app.Config.Bool(key, def)
	if err != nil {
		return def
	}
	return v
}

func (app *App) evaluateAccess(ctx context.Context, subj access.Subject, action string, res access.Resource) access.Decision {
	if app == nil || app.Access == nil {
		return access.Decision{Allowed: false, Effect: access.EffectDeny}
	}
	return app.Access.Evaluate(ctx, access.Request{
		Subject:  subj,
		Action:   action,
		Resource: res,
	})
}

func (app *App) bumpAccountSecurityEpoch(ctx context.Context, accountID string) (int64, error) {
	if app == nil || app.Auth == nil || app.Auth.Store() == nil || strings.TrimSpace(accountID) == "" {
		return 0, errors.New("auth store unavailable")
	}
	acct, err := app.Auth.Store().GetAccountByID(ctx, strings.TrimSpace(accountID))
	if err != nil || acct == nil {
		return 0, fmt.Errorf("account lookup failed: %w", err)
	}
	acct.SecurityEpoch++
	if err := app.Auth.Store().UpdateAccount(ctx, acct); err != nil {
		return 0, err
	}
	return acct.SecurityEpoch, nil
}

func (app *App) storeFindByID(ctx context.Context, table, id string) (store.Record, error) {
	if app == nil || app.DB == nil {
		return nil, store.ErrClosed
	}
	var out store.Record
	tid := strings.TrimSpace(store.CurrentTenantID(ctx))
	err := app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		if !tx.HasTable(table) {
			return store.ErrNotFound
		}
		rec, gErr := tx.Get(table, id)
		if gErr != nil {
			return gErr
		}
		if !store.IsRLSBypassed(ctx) && tid != "" {
			if rt := strings.TrimSpace(rec.String("tenant_id")); rt != "" && rt != tid {
				return store.ErrNotFound
			}
		}
		out = rec
		return nil
	})
	return out, err
}

func (app *App) storeInsert(ctx context.Context, table string, rec store.Record) (store.Record, error) {
	if app == nil || app.DB == nil {
		return nil, store.ErrClosed
	}
	cp := rec.Clone()
	if cp == nil {
		cp = make(store.Record)
	}
	if strings.TrimSpace(cp.String("id")) == "" {
		var buf [8]byte
		_, _ = rand.Read(buf[:])
		cp["id"] = table + "_" + hex.EncodeToString(buf[:])
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if cp["created_at"] == nil {
		cp["created_at"] = now
	}
	if cp["updated_at"] == nil {
		cp["updated_at"] = now
	}
	if tid := strings.TrimSpace(store.CurrentTenantID(ctx)); tid != "" && cp.String("tenant_id") == "" {
		cp["tenant_id"] = tid
	}
	var out store.Record
	err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTableIfNotExists(store.TableSchema{Name: table}); err != nil {
			return err
		}
		ins, iErr := tx.Insert(table, cp)
		if iErr != nil {
			return iErr
		}
		out = ins
		return nil
	})
	return out, err
}

func (app *App) storeUpdate(ctx context.Context, table, id string, patch map[string]any) (store.Record, error) {
	if app == nil || app.DB == nil {
		return nil, store.ErrClosed
	}
	tid := strings.TrimSpace(store.CurrentTenantID(ctx))
	p := make(map[string]any, len(patch)+1)
	for k, v := range patch {
		p[k] = v
	}
	if p["updated_at"] == nil {
		p["updated_at"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	var out store.Record
	err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		if !tx.HasTable(table) {
			return store.ErrNotFound
		}
		existing, gErr := tx.Get(table, id)
		if gErr != nil {
			return gErr
		}
		if !store.IsRLSBypassed(ctx) && tid != "" {
			if rt := strings.TrimSpace(existing.String("tenant_id")); rt != "" && rt != tid {
				return store.ErrNotFound
			}
		}
		upd, uErr := tx.Update(table, id, p)
		if uErr != nil {
			return uErr
		}
		out = upd
		return nil
	})
	return out, err
}

func (app *App) storeDelete(ctx context.Context, table, id string) error {
	if app == nil || app.DB == nil {
		return store.ErrClosed
	}
	tid := strings.TrimSpace(store.CurrentTenantID(ctx))
	return app.DB.WithTx(ctx, func(tx *store.Tx) error {
		if !tx.HasTable(table) {
			return store.ErrNotFound
		}
		existing, gErr := tx.Get(table, id)
		if gErr != nil {
			return gErr
		}
		if !store.IsRLSBypassed(ctx) && tid != "" {
			if rt := strings.TrimSpace(existing.String("tenant_id")); rt != "" && rt != tid {
				return store.ErrNotFound
			}
		}
		return tx.Delete(table, id)
	})
}

func (app *App) storeList(ctx context.Context, table, sortField string, desc bool) ([]store.Record, error) {
	if app == nil || app.DB == nil {
		return nil, store.ErrClosed
	}
	tid := strings.TrimSpace(store.CurrentTenantID(ctx))
	bypass := store.IsRLSBypassed(ctx)
	var out []store.Record
	err := app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		if !tx.HasTable(table) {
			out = nil
			return nil
		}
		filter := func(rec store.Record) bool {
			if !bypass && tid != "" {
				if rt := strings.TrimSpace(rec.String("tenant_id")); rt != "" && rt != tid {
					return false
				}
			}
			return true
		}
		var less func(a, b store.Record) bool
		if sf := strings.TrimSpace(sortField); sf != "" {
			less = func(a, b store.Record) bool {
				av := a.String(sf)
				bv := b.String(sf)
				if av == bv {
					return a.String("id") < b.String("id")
				}
				if desc {
					return av > bv
				}
				return av < bv
			}
		}
		list, fErr := tx.Find(table, filter, less, 0)
		if fErr != nil {
			return fErr
		}
		out = list
		return nil
	})
	return out, err
}

type httpRouteTraceKey struct{}

// httpRouteTraceHolder carries matched route metadata back from router.ServeHTTP / Observer
// to outer HTTP telemetry middleware even when inner handlers wrap r.WithContext(...).
type httpRouteTraceHolder struct {
	Pattern string
	Name    string
}

func withHTTPRouteTraceHolder(ctx context.Context) (context.Context, *httpRouteTraceHolder) {
	if ctx == nil {
		ctx = context.Background()
	}
	if existing, ok := ctx.Value(httpRouteTraceKey{}).(*httpRouteTraceHolder); ok && existing != nil {
		return ctx, existing
	}
	h := &httpRouteTraceHolder{}
	return context.WithValue(ctx, httpRouteTraceKey{}, h), h
}

func setMatchedHTTPRouteInContext(ctx context.Context, pattern, name string) {
	if ctx == nil {
		return
	}
	if h, ok := ctx.Value(httpRouteTraceKey{}).(*httpRouteTraceHolder); ok && h != nil {
		if strings.TrimSpace(pattern) != "" {
			h.Pattern = strings.TrimSpace(pattern)
		}
		if strings.TrimSpace(name) != "" {
			h.Name = strings.TrimSpace(name)
		}
	}
}

// NormalizeRealtimeRoomTopic maps an application broadcast topic to a canonical Live/WS room name
// without double-prefixing already-scoped topics ("public:*", "user:*", "tenant:*", "admin", "admin:*").
func NormalizeRealtimeRoomTopic(topic string) string {
	t := strings.TrimSpace(topic)
	if t == "" {
		return "public:events"
	}
	if strings.HasPrefix(t, "public:") ||
		strings.HasPrefix(t, "user:") ||
		strings.HasPrefix(t, "tenant:") ||
		t == "admin" ||
		strings.HasPrefix(t, "admin:") {
		return t
	}
	return "public:" + t
}

// EnrichEventEnvelopeFromContext stamps canonical RawGo event conventions (Kind, DeliveryGuarantee,
// TraceID, CorrelationID, TenantID, ActorID, Source, SchemaVersion) onto ev from ctx without
// requiring a shared contracts primitive.
func (app *App) EnrichEventEnvelopeFromContext(
	ctx context.Context,
	ev event.Event,
	defaultKind event.EventKind,
	defaultGuarantee event.DeliveryGuarantee,
) event.Event {
	if ctx == nil {
		ctx = context.Background()
	}
	meta := event.ExtractEnvelopeMeta(ev)
	if meta.Kind == "" && defaultKind != "" {
		meta.Kind = defaultKind
	}
	if meta.DeliveryGuarantee == "" && defaultGuarantee != "" {
		meta.DeliveryGuarantee = defaultGuarantee
	}
	if meta.SchemaVersion <= 0 {
		meta.SchemaVersion = 1
	}
	if meta.OccurredAt.IsZero() {
		if !ev.CreatedAt.IsZero() {
			meta.OccurredAt = ev.CreatedAt.UTC()
		} else {
			meta.OccurredAt = time.Now().UTC()
		}
	}
	if tc, ok := observe.TraceContextFromContext(ctx); ok && tc.TraceID != "" && meta.CorrelationID == "" {
		meta.CorrelationID = tc.TraceID
	}
	if reqID := observe.CorrelationIDFromContext(ctx); reqID != "" && meta.CorrelationID == "" {
		meta.CorrelationID = reqID
	}
	if meta.TenantID == "" {
		if tid := strings.TrimSpace(store.CurrentTenantID(ctx)); tid != "" {
			meta.TenantID = tid
		}
	}
	if meta.ActorID == "" {
		if sp, ok := security.PrincipalFromContext(ctx); ok && sp != nil && sp.ID != "" {
			meta.ActorID = sp.ID
			if meta.TenantID == "" && sp.Attributes != nil {
				meta.TenantID = strings.TrimSpace(sp.Attributes["tenant_id"])
			}
		} else if ap, ok := auth.PrincipalFromContext(ctx); ok && ap.AccountID != "" {
			meta.ActorID = ap.AccountID
			if meta.TenantID == "" {
				meta.TenantID = strings.TrimSpace(ap.TenantID)
			}
		} else if sess := session.FromContext(ctx); sess != nil && sess.UserID() != "" {
			meta.ActorID = sess.UserID()
		}
	}
	ev = event.ApplyEnvelopeMeta(ev, meta)
	if tc, ok := observe.TraceContextFromContext(ctx); ok && tc.TraceID != "" {
		if ev.Metadata == nil {
			ev.Metadata = make(map[string]any, 4)
		}
		if _, exists := ev.Metadata["trace_id"]; !exists {
			ev.Metadata["trace_id"] = tc.TraceID
		}
		if tc.SpanID != "" {
			if _, exists := ev.Metadata["span_id"]; !exists {
				ev.Metadata["span_id"] = tc.SpanID
			}
		}
	}
	if app != nil && app.NodeID() != "" {
		if ev.Metadata == nil {
			ev.Metadata = make(map[string]any, 2)
		}
		if _, exists := ev.Metadata["node_id"]; !exists {
			ev.Metadata["node_id"] = app.NodeID()
		}
	}
	return ev
}

// wireMandatoryAuditSink connects app.Events.PublishAudit to app.AuditLog and structured operational logs
// so mandatory security/compliance audit records fail closed if persistence fails and automatically redact secrets.
func (app *App) wireMandatoryAuditSink() {
	if app == nil || app.Events == nil {
		return
	}
	app.Events.RegisterAuditSink(event.AuditSinkFunc(func(ctx context.Context, ev event.Event) error {
		redacted := event.RedactEvent(ev)
		meta := redacted.EnvelopeMeta()
		actor := meta.ActorID
		if actor == "" {
			actor = "system"
		}
		resource := meta.ResourceType
		if meta.ResourceID != "" {
			if resource != "" {
				resource = resource + ":" + meta.ResourceID
			} else {
				resource = meta.ResourceID
			}
		}
		rawPayload, err := json.Marshal(map[string]any{
			"event_id":       redacted.ID,
			"event_name":     redacted.Name,
			"actor_id":       actor,
			"tenant_id":      meta.TenantID,
			"correlation_id": meta.CorrelationID,
			"resource":       resource,
			"source":         redacted.Source,
			"occurred_at":    meta.OccurredAt.Format(time.RFC3339Nano),
			"payload":        redacted.Payload,
			"metadata":       redacted.Metadata,
		})
		if err != nil {
			return fmt.Errorf("mvc/audit: marshal audit record: %w", err)
		}
		if app.Journal != nil {
			if _, err := app.Journal.Append(ctx, journal.Entry{
				Kind: "audit",
				Key:  []byte(redacted.Name),
				Headers: map[string]string{
					"event_id":  redacted.ID,
					"actor_id":  actor,
					"tenant_id": meta.TenantID,
				},
				Payload: rawPayload,
			}); err != nil {
				return fmt.Errorf("mvc/audit: durable journal append failed: %w", err)
			}
		}
		if app.Logger != nil {
			app.Logger.InfoContext(ctx, "audit event committed",
				slog.String("event_id", redacted.ID),
				slog.String("event_name", redacted.Name),
				slog.String("actor_id", actor),
				slog.String("tenant_id", meta.TenantID),
				slog.String("correlation_id", meta.CorrelationID),
			)
		}
		return nil
	}))
}

// PublishMandatoryAudit enriches ev from ctx and dispatches it synchronously through app.Events.PublishAudit
// (fail-closed mandatory audit policy with recursive secret redaction).
func (app *App) PublishMandatoryAudit(ctx context.Context, name string, payload any, metadata map[string]any) error {
	if app == nil || app.Events == nil {
		return errors.New("mvc: audit event bus is not initialized")
	}
	ev := event.Event{
		Name:     strings.TrimSpace(name),
		Source:   "mvc.audit",
		Payload:  event.RedactPayload(payload),
		Metadata: event.RedactSensitiveMap(metadata),
	}
	ev = app.EnrichEventEnvelopeFromContext(ctx, ev, event.KindAudit, event.GuaranteeMandatoryAudit)
	return app.Events.PublishAudit(ctx, ev)
}

func (app *App) isSessionAccountActive(ctx context.Context, sess *session.Session, uid string) bool {
	if strings.TrimSpace(uid) == "" {
		return false
	}
	if app == nil || app.Auth == nil || app.Auth.Store() == nil {
		return true
	}
	acct, err := app.Auth.Store().GetAccountByID(ctx, strings.TrimSpace(uid))
	if err != nil || acct == nil {
		return true
	}
	if acct.Status != auth.StatusActive {
		return false
	}
	if sess != nil {
		if ep := strings.TrimSpace(sess.Get("security_epoch")); ep != "" {
			if strconv.FormatInt(acct.SecurityEpoch, 10) != ep {
				return false
			}
		}
	}
	return true
}

// extractRealtimeIdentity extracts (userID, tenantID, roles, authenticated) consistently from r.Context().
func (app *App) extractRealtimeIdentity(ctx context.Context) (userID string, tenantID string, roles []string, isAdmin bool) {
	if ctx == nil {
		return "", "", nil, false
	}
	if sp, ok := security.PrincipalFromContext(ctx); ok && sp != nil && sp.ID != "" {
		userID = sp.ID
		roles = append(roles, sp.Roles...)
		isAdmin = sp.HasRole("admin")
		if sp.Attributes != nil {
			tenantID = strings.TrimSpace(sp.Attributes["tenant_id"])
		}
	}
	if ap, ok := auth.PrincipalFromContext(ctx); ok && ap != nil && ap.AccountID != "" {
		if userID == "" {
			userID = ap.AccountID
		}
		if tenantID == "" {
			tenantID = strings.TrimSpace(ap.TenantID)
		}
		for _, r := range ap.Roles {
			roles = append(roles, r)
			if r == "admin" {
				isAdmin = true
			}
		}
	}
	if sess := session.FromContext(ctx); sess != nil {
		if userID == "" {
			cand := strings.TrimSpace(sess.UserID())
			if app.isSessionAccountActive(ctx, sess, cand) {
				userID = cand
			}
		}
		if tenantID == "" && userID != "" {
			tenantID = strings.TrimSpace(sess.Get("tenant_id"))
		}
	}
	if tenantID == "" {
		tenantID = strings.TrimSpace(store.CurrentTenantID(ctx))
	}
	return userID, tenantID, roles, isAdmin
}

// AuthorizeRealtimeTopic enforces consistent authorization across SSE (realtime.Broker),
// SDSPA SSE, Live rooms, and EventBus SubscribeAuthorized.
//
// Supported topic namespaces:
//   - "global", "events", "public:*" -> allowed for authorized callers (SSE requires auth unless public SDSPA)
//   - "user:<userID>" or "user:<userID>:<subtopic>" -> requires matching userID or admin role
//   - "user:<tenantID>:<userID>" or "user:<tenantID>:<userID>:<subtopic>" -> requires matching tenantID AND userID (or admin)
//   - "tenant:<tenantID>" or "tenant:<tenantID>:<subtopic>" -> requires matching tenantID or admin role or Access policy allow
//   - "admin" or "admin:<subtopic>" -> requires admin role or Access policy allow
func (app *App) AuthorizeRealtimeTopic(ctx context.Context, topic string, allowUnauthenticatedPublic bool) error {
	t := strings.TrimSpace(topic)
	if t == "" {
		return realtime.ErrUnauthorizedTopic
	}
	if allowUnauthenticatedPublic && (t == "global" || strings.HasPrefix(t, "public:")) {
		return nil
	}

	userID, tenantID, roles, isAdmin := app.extractRealtimeIdentity(ctx)
	if userID == "" {
		return errors.New("unauthenticated")
	}
	if isAdmin {
		return nil
	}

	if strings.HasPrefix(t, "inspector:") {
		return realtime.ErrUnauthorizedTopic
	}
	if t == "admin" || strings.HasPrefix(t, "admin:") {
		if app != nil && app.Access != nil {
			dec := app.evaluateAccess(ctx,
				access.Subject{ID: userID, TenantID: tenantID, Roles: roles},
				"subscribe",
				access.Resource{Type: "realtime_topic", ID: t, TenantID: tenantID},
			)
			if dec.Allowed {
				return nil
			}
		}
		return realtime.ErrUnauthorizedTopic
	}

	if strings.HasPrefix(t, "user:") {
		rest := strings.TrimPrefix(t, "user:")
		parts := strings.Split(rest, ":")
		if len(parts) == 1 {
			if parts[0] != userID {
				return realtime.ErrUnauthorizedTopic
			}
			return nil
		}
		// Either "user:<userID>:<subtopic>" OR "user:<tenantID>:<userID>[:<subtopic>]"
		if parts[0] == userID {
			return nil
		}
		if tenantID != "" && parts[0] == tenantID && len(parts) >= 2 && parts[1] == userID {
			return nil
		}
		return realtime.ErrUnauthorizedTopic
	}

	if strings.HasPrefix(t, "tenant:") {
		rest := strings.TrimPrefix(t, "tenant:")
		wantTenant := rest
		if idx := strings.IndexByte(rest, ':'); idx >= 0 {
			wantTenant = rest[:idx]
		}
		if wantTenant == "" {
			return realtime.ErrUnauthorizedTopic
		}
		if tenantID != "" && tenantID == wantTenant {
			return nil
		}
		if app != nil && app.Access != nil {
			dec := app.evaluateAccess(ctx,
				access.Subject{ID: userID, TenantID: tenantID, Roles: roles},
				"subscribe",
				access.Resource{Type: "tenant_topic", ID: t, TenantID: wantTenant},
			)
			if dec.Allowed {
				return nil
			}
		}
		return realtime.ErrUnauthorizedTopic
	}

	return nil
}

// AuthorizeLiveRoom enforces the same tenant/user/admin room boundaries on live.Engine WebSocket rooms.
func (app *App) AuthorizeLiveRoom(ctx context.Context, p live.Principal, room string) error {
	r := strings.TrimSpace(room)
	if r == "" {
		return errors.New("empty room")
	}
	if strings.HasPrefix(r, "public:") {
		return nil
	}
	isAdmin := false
	for _, role := range p.Roles {
		if role == "admin" {
			isAdmin = true
			break
		}
	}
	if strings.HasPrefix(r, "tenant:") {
		if isAdmin {
			return nil
		}
		return live.AuthorizeWorkspaceRoom(p, r)
	}
	if p.UserID == "" {
		return errors.New("unauthenticated")
	}
	if isAdmin {
		return nil
	}
	if r == "admin" || strings.HasPrefix(r, "admin:") || strings.HasPrefix(r, "inspector:") {
		return errors.New("admin role required")
	}
	if strings.HasPrefix(r, "user:") {
		rest := strings.TrimPrefix(r, "user:")
		parts := strings.Split(rest, ":")
		if parts[0] == p.UserID {
			return nil
		}
		if p.TenantID != "" && parts[0] == p.TenantID && len(parts) >= 2 && parts[1] == p.UserID {
			return nil
		}
		return errors.New("forbidden user room")
	}
	return nil
}

// AuthorizeLiveHubRoom enforces consistent room boundaries on realtime.LiveHub (/ws/live).
func (app *App) AuthorizeLiveHubRoom(ctx context.Context, room string) error {
	r := strings.TrimSpace(room)
	if r == "" {
		return realtime.ErrUnauthorizedTopic
	}
	if strings.HasPrefix(r, "public:") {
		return nil
	}
	protectedNamespace := strings.HasPrefix(r, "inspector:") ||
		r == "admin" || strings.HasPrefix(r, "admin:") ||
		strings.HasPrefix(r, "tenant:") ||
		strings.HasPrefix(r, "user:") ||
		strings.HasPrefix(r, "private:")
	requireAuth := protectedNamespace
	if !requireAuth && app != nil && app.Config != nil {
		env := strings.ToLower(strings.TrimSpace(app.Config.String("APP_ENV", "development")))
		if env == "production" || app.configBool("REQUIRE_REALTIME_AUTH", false) {
			requireAuth = true
		}
	}
	if !requireAuth {
		return nil
	}
	return app.AuthorizeRealtimeTopic(ctx, r, false)
}

func (app *App) verifyUnifiedTokenIdentity(ctx context.Context, rawToken string) (userID, tenantID string, roles []string, isAdmin bool) {
	tok := strings.TrimSpace(rawToken)
	if len(tok) >= 7 && strings.EqualFold(tok[:7], "Bearer ") {
		tok = strings.TrimSpace(tok[7:])
	}
	if tok == "" || app == nil {
		return "", "", nil, false
	}
	if strings.HasPrefix(tok, "rgo_live_") && app.Auth != nil {
		if p, _, err := app.Auth.VerifyAPIKey(ctx, tok); err == nil && p != nil {
			userID = p.AccountID
			tenantID = strings.TrimSpace(p.TenantID)
			roles = append(roles, p.Roles...)
		}
	} else if app.OAuth2Server != nil {
		if p, claims, err := app.OAuth2Server.VerifyAccessTokenPrincipal(ctx, tok, "", "", nil); err == nil && claims != nil && (claims.Confirmation == nil || claims.Confirmation.JKT == "") {
			if p != nil && p.AccountID != "" {
				userID = p.AccountID
				roles = append(roles, p.Roles...)
			} else {
				userID = claims.Subject
			}
			if claims.TenantID != "" {
				tenantID = strings.TrimSpace(claims.TenantID)
			}
		}
	}
	if userID == "" {
		if strings.Count(tok, ".") == 2 {
			if app.JWTService != nil {
				if vt, err := app.JWTService.VerifyAccessToken(ctx, tok); err == nil {
					userID = vt.Registered.Subject
				}
			}
			if userID == "" && app.JWT != nil {
				if jc, _, err := app.JWT.VerifyRegistered(tok); err == nil && jc.TokenUse != "refresh" {
					userID = jc.Subject
				}
			}
		} else if !strings.HasPrefix(tok, "rgo_live_") && app.TokenSigner != nil {
			if claims, err := app.TokenSigner.Verify(tok); err == nil {
				userID = claims.Subject
			}
		}
	}
	if userID != "" && app.principalResolver != nil {
		if sp, err := app.principalResolver(ctx, userID); err == nil && sp != nil {
			roles = append(roles, sp.Roles...)
			if sp.HasRole("admin") {
				isAdmin = true
			}
			if tenantID == "" && sp.Attributes != nil {
				tenantID = strings.TrimSpace(sp.Attributes["tenant_id"])
			}
		}
	}
	if userID != "" && len(roles) == 0 && app.Auth != nil && app.Auth.Store() != nil {
		if acct, err := app.Auth.Store().GetAccountByID(ctx, userID); err == nil && acct != nil && acct.Status == auth.StatusActive {
			roles = append(roles, acct.Roles...)
			if tenantID == "" {
				tenantID = strings.TrimSpace(acct.TenantID)
			}
		}
	}
	for _, r := range roles {
		if r == "admin" {
			isAdmin = true
			break
		}
	}
	return userID, tenantID, roles, isAdmin
}

// AuthorizeUnifiedTransportTenant enforces consistent authentication and tenant isolation across
// UnifiedServer WebSocket, TCP Envelope v1, and UDP Envelope v1 subscriptions and queries.
func (app *App) AuthorizeUnifiedTransportTenant(ctx context.Context, wsSess *rawunified.WSSession, authToken string, requestedTenantID string) (string, error) {
	reqTenant := strings.TrimSpace(requestedTenantID)

	userID, principalTenant, roles, isAdmin := app.extractRealtimeIdentity(ctx)
	if userID == "" && strings.TrimSpace(authToken) != "" {
		userID, principalTenant, roles, isAdmin = app.verifyUnifiedTokenIdentity(ctx, authToken)
	}
	if userID == "" && wsSess != nil {
		meta := wsSess.Metadata()
		if tok := strings.TrimSpace(meta["access_token"]); tok != "" {
			userID, principalTenant, roles, isAdmin = app.verifyUnifiedTokenIdentity(ctx, tok)
		}
	}

	requireAuth := false
	if app != nil && app.Config != nil {
		env := strings.ToLower(strings.TrimSpace(app.Config.String("APP_ENV", "development")))
		if env == "production" || app.configBool("REQUIRE_REALTIME_AUTH", false) {
			requireAuth = true
		}
	}

	if userID != "" {
		if reqTenant != "" && reqTenant != principalTenant && !isAdmin {
			allowed := false
			if app != nil && app.Access != nil {
				dec := app.evaluateAccess(ctx,
					access.Subject{ID: userID, TenantID: principalTenant, Roles: roles},
					"subscribe",
					access.Resource{Type: "eloquent_stream", ID: reqTenant, TenantID: reqTenant},
				)
				allowed = dec.Allowed
			}
			if !allowed {
				return "", fmt.Errorf("forbidden cross-tenant subscription to %q", reqTenant)
			}
		}
		if reqTenant != "" {
			return reqTenant, nil
		}
		if principalTenant != "" {
			return principalTenant, nil
		}
		return store.CurrentTenantID(ctx), nil
	}

	// Anonymous caller: never allow explicit non-default tenant selection, nor overriding a context tenant.
	if ctxTenant := strings.TrimSpace(store.CurrentTenantID(ctx)); ctxTenant != "" && reqTenant != "" && reqTenant != ctxTenant {
		return "", fmt.Errorf("forbidden cross-tenant subscription to %q", reqTenant)
	}
	if reqTenant != "" && reqTenant != "default" {
		return "", fmt.Errorf("authentication required to subscribe to tenant %q", reqTenant)
	}
	if requireAuth {
		return "", errors.New("authentication required for realtime subscription")
	}
	if reqTenant != "" {
		return reqTenant, nil
	}
	return store.CurrentTenantID(ctx), nil
}

// AuthorizeUnifiedWSSubscription enforces tenant & authentication rules on UnifiedServer WebSocket
// "eloquent.subscribe" requests while preserving development-mode default-tenant ergonomics.
func (app *App) AuthorizeUnifiedWSSubscription(c *rawunified.WSContext, requestedTenantID string) (string, error) {
	return app.AuthorizeUnifiedTransportTenant(c.Context(), c.Session(), "", requestedTenantID)
}

// ExecuteCPUBounded runs CPU-intensive work (model training, quadrature, ODE/discrete-event simulation,
// heavy analytics) inside a bounded CPUExecutionBudget so interactive HTTP, WebSocket, TCP, and UDP
// traffic on the shared UnifiedServer port stays responsive under sustained compute load.
func (app *App) ExecuteCPUBounded(ctx context.Context, fn func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if app == nil {
		return fn(ctx)
	}
	if app.UnifiedServer != nil && app.UnifiedServer.CPUBudget() != nil {
		return app.UnifiedServer.ExecuteCPU(ctx, fn)
	}
	if app.CPUBudget != nil {
		return app.CPUBudget.Execute(ctx, fn)
	}
	return fn(ctx)
}

func writeCPUExecutionError(w http.ResponseWriter, err error) {
	if errors.Is(err, rawunified.ErrCPUExecutionOverloaded) {
		w.Header().Set("Retry-After", "1")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"CPU execution budget overloaded; retry later","code":"CPU_OVERLOADED"}`))
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusRequestTimeout)
		_, _ = w.Write([]byte(`{"error":"CPU task cancelled or timed out","code":"CPU_CANCELLED"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
}
