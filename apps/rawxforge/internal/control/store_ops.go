// Package control implements the RawXForge Management Control Plane, composing
// mvc/core, Vault secrets, ACME TLS, durable queue operations, RBAC multi-tenancy,
// commercial billing, and the server-rendered Vuexy application UI.
package control

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/store"
)

var (
	ErrUnauthenticated       = errors.New("control: authentication required")
	ErrCrossTenantDenied     = errors.New("control: cross-tenant or unauthorized resource access denied")
	ErrInsufficientRole      = errors.New("control: insufficient organization role for requested action")
	ErrBootstrapAlreadyDone  = errors.New("control: platform bootstrap has already been completed")
	ErrBootstrapTokenInvalid = errors.New("control: invalid one-time bootstrap setup token")
	ErrIdempotencyConflict   = errors.New("control: idempotency key already bound to different deployment parameters")
	ErrNotFound              = errors.New("control: requested resource not found")
	ErrInvalidInput          = errors.New("control: invalid input")
)

// SSEEvent represents a tenant-scoped real-time Server-Sent Event pushed to connected operators.
type SSEEvent struct {
	EventID     string         `json:"event_id"`
	OrgID       string         `json:"org_id"`
	Type        string         `json:"type"` // "operation.progress", "operation.log", "server.status", "audit"
	OperationID string         `json:"operation_id,omitempty"`
	Payload     map[string]any `json:"payload"`
	Timestamp   time.Time      `json:"timestamp"`
}

type sseSubscriber struct {
	id    string
	orgID string
	ch    chan SSEEvent
}

// EventHub broadcasts real-time operational progress strictly scoped to matching Organization IDs.
type EventHub struct {
	mu   sync.RWMutex
	subs map[string]*sseSubscriber
}

func newEventHub() *EventHub {
	return &EventHub{subs: make(map[string]*sseSubscriber)}
}

func (h *EventHub) Subscribe(orgID string) (string, <-chan SSEEvent, func()) {
	id := genID("sse")
	sub := &sseSubscriber{
		id:    id,
		orgID: strings.TrimSpace(orgID),
		ch:    make(chan SSEEvent, 64),
	}
	h.mu.Lock()
	h.subs[id] = sub
	h.mu.Unlock()
	cancel := func() {
		h.mu.Lock()
		if _, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(sub.ch)
		}
		h.mu.Unlock()
	}
	return id, sub.ch, cancel
}

func (h *EventHub) Publish(ev SSEEvent) {
	if ev.EventID == "" {
		ev.EventID = genID("ev")
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, sub := range h.subs {
		if sub.orgID != "" && sub.orgID == ev.OrgID {
			select {
			case sub.ch <- ev:
			default:
			}
		}
	}
}

// RoleRank returns the authorization hierarchy rank of a membership role.
func RoleRank(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case domain.RoleOwner:
		return 50
	case domain.RoleAdmin:
		return 40
	case domain.RoleOperator:
		return 30
	case domain.RoleBilling:
		return 20
	case domain.RoleViewer:
		return 10
	default:
		return 0
	}
}

// AuthorizeOrg enforces strict tenant isolation: a user MUST hold an explicit membership
// in orgID with at least minRole (except billing-specific actions where RoleBilling is permitted).
// Cross-tenant attempts are rejected and audited.
func (s *Service) AuthorizeOrg(ctx context.Context, actor *domain.User, orgID, minRole, action string) (domain.Organization, domain.Membership, error) {
	if actor == nil || strings.TrimSpace(actor.UserID) == "" {
		return domain.Organization{}, domain.Membership{}, ErrUnauthenticated
	}
	cleanOrg := strings.TrimSpace(orgID)
	org, err := s.getOrgRaw(ctx, cleanOrg)
	if err != nil {
		s.RecordAudit(ctx, cleanOrg, actor.UserID, actor.Email, "organization", cleanOrg, action, "deny", "organization not accessible")
		return domain.Organization{}, domain.Membership{}, ErrCrossTenantDenied
	}

	mem, err := s.getMembership(ctx, cleanOrg, actor.UserID)
	if err != nil {
		s.RecordAudit(ctx, cleanOrg, actor.UserID, actor.Email, "organization", cleanOrg, action, "deny", "cross-tenant access attempt blocked")
		return domain.Organization{}, domain.Membership{}, ErrCrossTenantDenied
	}

	if tok := apiTokenFromContext(ctx); tok != nil {
		if tok.OrgID != cleanOrg {
			s.RecordAudit(ctx, cleanOrg, actor.UserID, actor.Email, "api_token", tok.TokenID, action, "deny", "scoped API token rejected for cross-org request")
			return domain.Organization{}, domain.Membership{}, ErrCrossTenantDenied
		}
		if tok.ScopedRole == domain.RoleBilling && mem.Role != domain.RoleBilling {
			mem.Role = domain.RoleBilling
		} else if RoleRank(tok.ScopedRole) < RoleRank(mem.Role) {
			mem.Role = tok.ScopedRole
		}
	} else if RoleRank(mem.Role) < RoleRank(minRole) && minRole != domain.RoleOwner {
		if jitRole, jitGrantID := s.resolveActiveJITRole(ctx, cleanOrg, actor.UserID, time.Now().UTC()); RoleRank(jitRole) > RoleRank(mem.Role) {
			mem.Role = jitRole
			s.RecordAudit(ctx, cleanOrg, actor.UserID, actor.Email, "jit_grant", jitGrantID, action, "allow",
				fmt.Sprintf("elevated via verified JIT lease to %s", jitRole))
		}
	}

	allowed := false
	if minRole == domain.RoleBilling && (mem.Role == domain.RoleBilling || RoleRank(mem.Role) >= RoleRank(domain.RoleAdmin)) {
		allowed = true
	} else if RoleRank(mem.Role) >= RoleRank(minRole) {
		allowed = true
	}
	if !allowed {
		s.RecordAudit(ctx, cleanOrg, actor.UserID, actor.Email, "organization", cleanOrg, action, "deny",
			fmt.Sprintf("role %s insufficient (requires %s)", mem.Role, minRole))
		return domain.Organization{}, domain.Membership{}, fmt.Errorf("%w: have %s, need %s", ErrInsufficientRole, mem.Role, minRole)
	}
	return org, mem, nil
}

func txAll(tx *store.Tx, table string) ([]store.Record, error) {
	return tx.Find(table, nil, nil, 0)
}

func txInsertMap(tx *store.Tx, table, id string, fields map[string]string) (store.Record, error) {
	rec := make(store.Record, len(fields)+1)
	for k, v := range fields {
		rec[k] = v
	}
	rec["id"] = id
	return tx.Insert(table, rec)
}

func txUpsertMap(tx *store.Tx, table, id string, fields map[string]string) error {
	rec := make(store.Record, len(fields)+1)
	for k, v := range fields {
		rec[k] = v
	}
	rec["id"] = id
	_, err := tx.Upsert(table, rec)
	return err
}

func insertRow(ctx context.Context, db *store.DB, table, id string, fields map[string]string) error {
	rec := make(store.Record, len(fields)+1)
	for k, v := range fields {
		rec[k] = v
	}
	rec["id"] = id
	return db.WithTx(ctx, func(tx *store.Tx) error {
		_, err := tx.Insert(table, rec)
		return err
	})
}

func upsertRow(ctx context.Context, db *store.DB, table, id string, fields map[string]string) error {
	rec := make(store.Record, len(fields)+1)
	for k, v := range fields {
		rec[k] = v
	}
	rec["id"] = id
	return db.WithTx(ctx, func(tx *store.Tx) error {
		_, err := tx.Upsert(table, rec)
		return err
	})
}

// RecordAudit writes a secret-free security audit entry to store.DB and broadcasts an org-scoped SSE event.
func (s *Service) RecordAudit(ctx context.Context, orgID, actorID, actorEmail, scopeType, scopeID, action, outcome, summary string) {
	ev := domain.AuditEventRecord{
		EventID:    genID("aud"),
		OrgID:      defaultStr(orgID, "platform"),
		ActorID:    defaultStr(actorID, "anonymous"),
		ActorEmail: actorEmail,
		ScopeType:  scopeType,
		ScopeID:    scopeID,
		Action:     action,
		Outcome:    outcome,
		Summary:    s.scrubKnownSecrets(orgID, "", summary),
		CreatedAt:  time.Now().UTC(),
	}
	raw, _ := json.Marshal(ev)
	_ = insertRow(ctx, s.Core.DB, domain.TableAuditEvents, ev.EventID, map[string]string{
		"org_id":      ev.OrgID,
		"actor_id":    ev.ActorID,
		"action":      ev.Action,
		"record_json": string(raw),
	})
	if ev.OrgID != "" && ev.OrgID != "platform" {
		s.appendTamperEvidentAuditChain(ctx, ev)
		s.appendDomainCDCMutationFromAudit(ctx, ev)
		s.Events.Publish(SSEEvent{
			OrgID: ev.OrgID,
			Type:  "audit",
			Payload: map[string]any{
				"event_id": ev.EventID,
				"action":   ev.Action,
				"outcome":  ev.Outcome,
				"summary":  ev.Summary,
			},
		})
	}
}

// AppendOperationLog persists a secret-scrubbed sequence-numbered log line and broadcasts it over SSE.
func (s *Service) AppendOperationLog(ctx context.Context, opID, orgID, level, step, message string) {
	scrubbed := s.scrubKnownSecrets(orgID, "", message)
	s.logSeqMu.Lock()
	s.logSeqByOp[opID]++
	seq := s.logSeqByOp[opID]
	s.logSeqMu.Unlock()

	entry := domain.OperationLogEntry{
		LogID:       fmt.Sprintf("%s_%05d", opID, seq),
		OperationID: opID,
		OrgID:       orgID,
		Seq:         seq,
		Level:       defaultStr(level, "info"),
		Step:        step,
		Message:     scrubbed,
		Timestamp:   time.Now().UTC(),
	}
	raw, _ := json.Marshal(entry)
	_ = upsertRow(ctx, s.Core.DB, domain.TableOperationLogs, entry.LogID, map[string]string{
		"org_id":       orgID,
		"operation_id": opID,
		"record_json":  string(raw),
	})
	s.Events.Publish(SSEEvent{
		OrgID:       orgID,
		Type:        "operation.log",
		OperationID: opID,
		Payload: map[string]any{
			"seq":       entry.Seq,
			"level":     entry.Level,
			"step":      entry.Step,
			"message":   entry.Message,
			"timestamp": entry.Timestamp.Format(time.RFC3339),
		},
	})
}

func (s *Service) updateOperationState(ctx context.Context, op *domain.Operation) error {
	op.UpdatedAt = time.Now().UTC()
	raw, err := json.Marshal(op)
	if err != nil {
		return err
	}
	err = upsertRow(ctx, s.Core.DB, domain.TableOperations, op.OperationID, map[string]string{
		"org_id":      op.OrgID,
		"env_id":      op.EnvID,
		"state":       string(op.State),
		"kind":        op.Kind,
		"record_json": string(raw),
	})
	if err == nil {
		var guidance string
		if op.State == domain.OpFailed || op.State == domain.OpUncertain {
			guidance = operationNextStepGuidance(*op)
			if op.CompletedAt != nil {
				go s.DispatchAlertWebhooks(context.Background(), op.OrgID, "operation.failed", map[string]any{
					"operation_id":  op.OperationID,
					"env_id":        op.EnvID,
					"kind":          op.Kind,
					"state":         op.State,
					"error_code":    op.ErrorCode,
					"error_message": sanitizeDisplayURL(op.ErrorMessage),
				})
			}
		}
		s.Events.Publish(SSEEvent{
			OrgID:       op.OrgID,
			Type:        "operation.progress",
			OperationID: op.OperationID,
			Payload: map[string]any{
				"operation_id":     op.OperationID,
				"env_id":           op.EnvID,
				"kind":             op.Kind,
				"state":            op.State,
				"progress_pct":     op.ProgressPct,
				"current_step":     op.CurrentStep,
				"step_display":     describeOperationStep(*op),
				"error_code":       op.ErrorCode,
				"error_message":    sanitizeDisplayURL(op.ErrorMessage),
				"uncertain_reason": sanitizeDisplayURL(op.UncertainReason),
				"guidance":         guidance,
				"release_id":       op.ReleaseID,
				"updated_at":       formatTimestamp(op.UpdatedAt),
			},
		})
	}
	return err
}

func (s *Service) scrubKnownSecrets(orgID, envID, msg string) string {
	out := msg
	s.secretValsMu.RLock()
	var vals []string
	vals = append(vals, s.knownSecretVals[orgID]...)
	if envID != "" {
		vals = append(vals, s.knownSecretVals[orgID+":"+envID]...)
	}
	s.secretValsMu.RUnlock()
	if len(vals) == 0 {
		return out
	}
	sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	for _, secretVal := range vals {
		if len(secretVal) >= 1 {
			out = strings.ReplaceAll(out, secretVal, "[REDACTED]")
		}
	}
	return out
}

func (s *Service) registerRedactionValue(scopeKey, val string) {
	if len(val) < 1 {
		return
	}
	s.secretValsMu.Lock()
	if !slices.Contains(s.knownSecretVals[scopeKey], val) {
		s.knownSecretVals[scopeKey] = append(s.knownSecretVals[scopeKey], val)
		sort.Slice(s.knownSecretVals[scopeKey], func(i, j int) bool {
			return len(s.knownSecretVals[scopeKey][i]) > len(s.knownSecretVals[scopeKey][j])
		})
	}
	s.secretValsMu.Unlock()
}

func computeSecretFingerprint(appSecret []byte, value string) string {
	mac := hmac.New(sha256.New, appSecret)
	mac.Write([]byte("rawxforge-secret-fp-v1:"))
	mac.Write([]byte(value))
	return "fp_" + hex.EncodeToString(mac.Sum(nil))[:12]
}

// ============================================================================
// Typed Store Query Helpers (Strictly Filtered by OrgID)
// ============================================================================

func (s *Service) getUserByID(ctx context.Context, userID string) (*domain.User, error) {
	var u domain.User
	err := s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rec, gerr := tx.Get(domain.TableUsers, strings.TrimSpace(userID))
		if gerr != nil {
			return gerr
		}
		if err := json.Unmarshal([]byte(rec.String("record_json")), &u); err != nil {
			return err
		}
		u.PasswordHash = rec.String("password_hash")
		return nil
	})
	if err != nil {
		return nil, ErrNotFound
	}
	return &u, nil
}

func (s *Service) getUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	norm := strings.ToLower(strings.TrimSpace(email))
	var found *domain.User
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		recs, err := tx.FindByIndex(domain.TableUsers, "email", norm)
		if err != nil || len(recs) == 0 {
			return ErrNotFound
		}
		var u domain.User
		if err := json.Unmarshal([]byte(recs[0].String("record_json")), &u); err != nil {
			return err
		}
		u.PasswordHash = recs[0].String("password_hash")
		found = &u
		return nil
	})
	if found == nil {
		return nil, ErrNotFound
	}
	return found, nil
}

func (s *Service) countUsers(ctx context.Context) int {
	cnt := 0
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		c, err := tx.Count(domain.TableUsers, nil)
		if err == nil {
			cnt = c
		}
		return nil
	})
	return cnt
}

func (s *Service) getOrgRaw(ctx context.Context, orgID string) (domain.Organization, error) {
	var org domain.Organization
	err := s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rec, gerr := tx.Get(domain.TableOrgs, strings.TrimSpace(orgID))
		if gerr != nil {
			return gerr
		}
		return json.Unmarshal([]byte(rec.String("record_json")), &org)
	})
	if err != nil {
		return domain.Organization{}, ErrNotFound
	}
	return org, nil
}

func (s *Service) getMembership(ctx context.Context, orgID, userID string) (domain.Membership, error) {
	var found *domain.Membership
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		recs, err := tx.FindByIndex(domain.TableMemberships, "org_id", orgID)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if r.String("user_id") == userID {
				var m domain.Membership
				if json.Unmarshal([]byte(r.String("record_json")), &m) == nil {
					found = &m
					break
				}
			}
		}
		return nil
	})
	if found == nil {
		return domain.Membership{}, ErrNotFound
	}
	return *found, nil
}

func queryByOrg[T any](ctx context.Context, db *store.DB, table, orgID string) []T {
	var out []T
	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		recs, err := tx.FindByIndex(table, "org_id", orgID)
		if err != nil {
			return err
		}
		for _, r := range recs {
			var item T
			if json.Unmarshal([]byte(r.String("record_json")), &item) == nil {
				out = append(out, item)
			}
		}
		return nil
	})
	return out
}

func getScopedByID[T any](ctx context.Context, db *store.DB, table, id, expectedOrgID string) (T, error) {
	var zero T
	var item T
	var rowOrg string
	err := db.WithReadTx(ctx, func(tx *store.Tx) error {
		rec, gerr := tx.Get(table, strings.TrimSpace(id))
		if gerr != nil {
			return gerr
		}
		rowOrg = rec.String("org_id")
		return json.Unmarshal([]byte(rec.String("record_json")), &item)
	})
	if err != nil {
		return zero, ErrNotFound
	}
	if expectedOrgID != "" && rowOrg != expectedOrgID {
		return zero, ErrCrossTenantDenied
	}
	return item, nil
}

func sortOperationLogs(logs []domain.OperationLogEntry, afterSeq int) []domain.OperationLogEntry {
	var filtered []domain.OperationLogEntry
	for _, l := range logs {
		if l.Seq > afterSeq {
			filtered = append(filtered, l)
		}
	}
	sort.Slice(filtered, func(i, j int) bool { return filtered[i].Seq < filtered[j].Seq })
	return filtered
}

func genID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func defaultStr(s, fb string) string {
	if strings.TrimSpace(s) == "" {
		return fb
	}
	return strings.TrimSpace(s)
}
