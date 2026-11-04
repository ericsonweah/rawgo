package access

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

type subjectContextKey struct{}

// WithSubject attaches Subject to ctx.
func WithSubject(ctx context.Context, subj Subject) context.Context {
	return context.WithValue(ctx, subjectContextKey{}, subj.Clone())
}

// SubjectFromContext extracts the Subject from ctx, if present and non-empty.
func SubjectFromContext(ctx context.Context) (Subject, bool) {
	if ctx == nil {
		return Subject{}, false
	}
	subj, ok := ctx.Value(subjectContextKey{}).(Subject)
	if !ok || strings.TrimSpace(subj.ID) == "" {
		return Subject{}, false
	}
	return subj.Clone(), true
}

// MustSubjectFromContext extracts the Subject from ctx or panics if absent.
func MustSubjectFromContext(ctx context.Context) Subject {
	subj, ok := SubjectFromContext(ctx)
	if !ok {
		panic("access: no Subject in context")
	}
	return subj
}

// SubjectMiddleware extracts a Subject from the incoming HTTP request and attaches it to r.Context().
func SubjectMiddleware(extractor func(r *http.Request) (Subject, bool)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if extractor != nil {
				if subj, ok := extractor(r); ok && strings.TrimSpace(subj.ID) != "" {
					r = r.WithContext(WithSubject(r.Context(), subj))
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireActionMiddleware enforces that the request's Subject is authorized by eng to perform
// action on the Resource extracted by resourceExtractor (if nil, an empty Resource is used).
func RequireActionMiddleware(eng *Engine, action string, resourceExtractor func(r *http.Request) (Resource, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if eng == nil {
				writeAccessError(w, http.StatusServiceUnavailable, ReasonEvaluationError, ErrStoreUnavailable)
				return
			}
			subj, ok := SubjectFromContext(r.Context())
			if !ok {
				writeAccessError(w, http.StatusUnauthorized, ReasonDeniedUnauthenticated, ErrUnauthenticated)
				return
			}
			var res Resource
			if resourceExtractor != nil {
				var err error
				res, err = resourceExtractor(r)
				if err != nil {
					status := http.StatusForbidden
					if errors.Is(err, ErrInvalidInput) {
						status = http.StatusBadRequest
					} else if errors.Is(err, ErrStoreUnavailable) {
						status = http.StatusServiceUnavailable
					}
					writeAccessError(w, status, ReasonEvaluationError, err)
					return
				}
			}
			dec := eng.Evaluate(r.Context(), Request{
				Subject:  subj,
				Action:   action,
				Resource: res,
				TenantID: res.TenantID,
				Scope:    res.Scope,
			})
			if !dec.Allowed {
				status := http.StatusForbidden
				if dec.Reason == ReasonDeniedUnauthenticated {
					status = http.StatusUnauthorized
				} else if errors.Is(dec.Err, ErrStoreUnavailable) {
					status = http.StatusServiceUnavailable
				} else if errors.Is(dec.Err, ErrInvalidInput) {
					status = http.StatusBadRequest
				}
				writeAccessError(w, status, dec.Reason, dec.Err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireAdminMiddleware guards administrative policy, role, or grant management endpoints.
func RequireAdminMiddleware(eng *Engine, adminAction string) func(http.Handler) http.Handler {
	if strings.TrimSpace(adminAction) == "" {
		adminAction = "access.admin"
	}
	return RequireActionMiddleware(eng, adminAction, func(r *http.Request) (Resource, error) {
		tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		return Resource{
			Type:     "access_policy",
			TenantID: tenantID,
		}, nil
	})
}

func writeAccessError(w http.ResponseWriter, status int, reason ReasonCode, err error) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	msg := "access denied"
	if err != nil {
		msg = err.Error()
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"allowed": false,
		"reason":  string(reason),
		"error":   msg,
		"status":  status,
	})
}

// OperationGuard enforces identical authorization rules across HTTP controllers, CLI commands,
// and background jobs before invoking a domain operation.
type OperationGuard struct {
	Engine *Engine
}

// NewOperationGuard constructs an OperationGuard backed by eng.
func NewOperationGuard(eng *Engine) *OperationGuard {
	return &OperationGuard{Engine: eng}
}

// Execute authorizes req and invokes fn only if dec.Allowed is true.
func (g *OperationGuard) Execute(ctx context.Context, req Request, fn func(ctx context.Context, dec Decision) error) error {
	if g == nil || g.Engine == nil {
		return ErrStoreUnavailable
	}
	dec := g.Engine.Evaluate(ctx, req)
	if !dec.Allowed {
		if dec.Err != nil {
			return dec.Err
		}
		return ErrAccessDenied
	}
	return fn(ctx, dec)
}

// SubjectLoader resolves the latest authoritative Subject state (e.g. active status, current roles)
// when re-validating a queued background job or long-lived stream.
type SubjectLoader func(ctx context.Context, tenantID, subjectID string) (Subject, error)

// QueuedJobAccess captures the authorization context of a background job.
type QueuedJobAccess struct {
	SubjectID string
	TenantID  string
	Scope     string
	Action    string
	Resource  Resource
}

// AuthorizeEnqueue verifies that subj is authorized to enqueue the job right now,
// returning a QueuedJobAccess descriptor to persist alongside the job payload.
func (g *OperationGuard) AuthorizeEnqueue(ctx context.Context, subj Subject, action string, res Resource) (QueuedJobAccess, error) {
	if g == nil || g.Engine == nil {
		return QueuedJobAccess{}, ErrStoreUnavailable
	}
	req := Request{
		Subject:  subj,
		Action:   action,
		Resource: res,
		TenantID: res.TenantID,
		Scope:    res.Scope,
	}
	if err := g.Engine.Authorize(ctx, req); err != nil {
		return QueuedJobAccess{}, err
	}
	return QueuedJobAccess{
		SubjectID: subj.ID,
		TenantID:  req.TargetTenant(),
		Scope:     req.TargetScope(),
		Action:    action,
		Resource:  res.Clone(),
	}, nil
}

// AuthorizeAndRunWorker re-evaluates authorization at background job execution time using
// liveLoader to fetch the subject's current roles/status. If the subject's access was revoked
// between enqueue time and execution time, fn is NOT executed and ErrAccessDenied is returned.
func (g *OperationGuard) AuthorizeAndRunWorker(ctx context.Context, job QueuedJobAccess, liveLoader SubjectLoader, fn func(ctx context.Context, dec Decision) error) error {
	if g == nil || g.Engine == nil || liveLoader == nil {
		return ErrStoreUnavailable
	}
	liveSubj, err := liveLoader(ctx, job.TenantID, job.SubjectID)
	if err != nil {
		return err
	}
	return g.Execute(ctx, Request{
		Subject:  liveSubj,
		Action:   job.Action,
		Resource: job.Resource,
		TenantID: job.TenantID,
		Scope:    job.Scope,
	}, fn)
}

// StreamSession tracks a long-lived real-time subscription (WebSocket or SSE) and
// re-evaluates authorization whenever the policy epoch changes or Revalidate is called.
type StreamSession struct {
	Engine     *Engine
	SubjectID  string
	TenantID   string
	Scope      string
	Action     string
	Resource   Resource
	Loader     SubjectLoader
	lastEpoch  uint64
}

// OpenStream verifies initial subscription authorization and returns a StreamSession
// that can be re-validated on subsequent messages or broadcasts.
func OpenStream(ctx context.Context, eng *Engine, subj Subject, action string, res Resource, loader SubjectLoader) (*StreamSession, error) {
	if eng == nil {
		return nil, ErrStoreUnavailable
	}
	req := Request{
		Subject:  subj,
		Action:   action,
		Resource: res,
		TenantID: res.TenantID,
		Scope:    res.Scope,
	}
	dec := eng.Evaluate(ctx, req)
	if !dec.Allowed {
		if dec.Err != nil {
			return nil, dec.Err
		}
		return nil, ErrAccessDenied
	}
	return &StreamSession{
		Engine:    eng,
		SubjectID: subj.ID,
		TenantID:  req.TargetTenant(),
		Scope:     req.TargetScope(),
		Action:    action,
		Resource:  res.Clone(),
		Loader:    loader,
		lastEpoch: dec.PolicyEpoch,
	}, nil
}

// Revalidate checks whether the stream remains authorized. It reloads the Subject via Loader
// (if provided) and re-evaluates the permission against the current policy Store.
func (s *StreamSession) Revalidate(ctx context.Context) error {
	if s == nil || s.Engine == nil {
		return ErrStoreUnavailable
	}
	var subj Subject
	if s.Loader != nil {
		var err error
		subj, err = s.Loader(ctx, s.TenantID, s.SubjectID)
		if err != nil {
			return err
		}
	} else {
		subj = Subject{ID: s.SubjectID, TenantID: s.TenantID}
	}
	dec := s.Engine.Evaluate(ctx, Request{
		Subject:  subj,
		Action:   s.Action,
		Resource: s.Resource,
		TenantID: s.TenantID,
		Scope:    s.Scope,
	})
	if !dec.Allowed {
		if dec.Err != nil {
			return dec.Err
		}
		return ErrAccessDenied
	}
	s.lastEpoch = dec.PolicyEpoch
	return nil
}
