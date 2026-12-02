package session

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const stepUpKeyPrefix = "__stepup:"

var (
	// ErrStepUpRequired indicates the session lacks a valid, unexpired step-up grant for the target scope/assurance.
	ErrStepUpRequired = errors.New("session: scoped step-up authentication required")
	// ErrStepUpAssuranceInsufficient indicates the active step-up grant has a lower NIST AAL than required.
	ErrStepUpAssuranceInsufficient = errors.New("session: step-up assurance level insufficient")
	// ErrStepUpAMRMissing indicates none of the required authentication method references (amr) were satisfied.
	ErrStepUpAMRMissing = errors.New("session: step-up authentication method (amr) not satisfied")
	// ErrStepUpIPDrift indicates the step-up grant was issued from a different /24 or /48 client network prefix.
	ErrStepUpIPDrift = errors.New("session: step-up grant client IP prefix mismatch")
)

// StepUpGrant records a time-bounded, action-scoped cryptographic step-up elevation
// (e.g. WebAuthn passkey or TOTP MFA verification before wire transfer / admin role grant).
type StepUpGrant struct {
	Scope          string    `json:"scope"`
	AssuranceLevel string    `json:"aal"`
	AMR            []string  `json:"amr,omitempty"`
	IssuedAt       time.Time `json:"iat"`
	ExpiresAt      time.Time `json:"exp"`
	ClientIPPrefix string    `json:"ip_pfx,omitempty"`
	OneTime        bool      `json:"one_time,omitempty"`
}

// StepUpGrantOptions configures a newly issued StepUpGrant on a Session.
type StepUpGrantOptions struct {
	Scope             string
	AssuranceLevel    string
	AMR               []string
	TTL               time.Duration
	OneTime           bool
	BindClientNetwork bool
	ClientIP          string
	RotateSessionID   bool
}

// StepUpRequirement specifies the verification policy for a protected operation or HTTP route.
type StepUpRequirement struct {
	Scope            string
	MinAssurance     string
	AnyRequiredAMR   []string
	EnforceIPBinding bool
	ClientIP         string
	ConsumeOneTime   bool
}

func normalizeStepUpScope(scope string) string {
	sc := strings.TrimSpace(scope)
	if sc == "" {
		return "*"
	}
	return sc
}

func stepUpAssuranceRank(level string) int {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case AssuranceAAL3:
		return 3
	case AssuranceAAL2:
		return 2
	case AssuranceAAL1:
		return 1
	default:
		return 0
	}
}

// ElevateStepUp records a scoped StepUpGrant on s, updates AuthAt (and DeviceMetadata.AssuranceLevel
// when elevated), and optionally rotates the session ID via Regenerate(ctx) to prevent fixation.
func (s *Session) ElevateStepUp(ctx context.Context, opts StepUpGrantOptions) (StepUpGrant, error) {
	if s == nil {
		return StepUpGrant{}, ErrStepUpRequired
	}
	if s.UserID() == "" {
		return StepUpGrant{}, errors.New("session: cannot grant step-up on an unauthenticated session")
	}
	if opts.RotateSessionID {
		if err := s.Regenerate(ctx); err != nil {
			return StepUpGrant{}, err
		}
	}

	scope := normalizeStepUpScope(opts.Scope)
	aal := strings.ToLower(strings.TrimSpace(opts.AssuranceLevel))
	if aal == "" {
		aal = AssuranceAAL2
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}

	var cleanAMR []string
	for _, m := range opts.AMR {
		tm := strings.ToLower(strings.TrimSpace(m))
		if tm != "" {
			cleanAMR = append(cleanAMR, tm)
		}
	}

	now := s.now()
	var ipPfx string
	if opts.BindClientNetwork {
		rawIP := strings.TrimSpace(opts.ClientIP)
		if rawIP == "" {
			s.mu.Lock()
			s.ensureMaterializedLocked()
			rawIP = s.data.ClientIP
			s.mu.Unlock()
		}
		ipPfx = ipSubnetPrefix(rawIP)
	}

	grant := StepUpGrant{
		Scope:          scope,
		AssuranceLevel: aal,
		AMR:            cleanAMR,
		IssuedAt:       now,
		ExpiresAt:      now.Add(ttl),
		ClientIPPrefix: ipPfx,
		OneTime:        opts.OneTime,
	}
	raw, err := json.Marshal(grant)
	if err != nil {
		return StepUpGrant{}, err
	}
	if err := s.TrySet(stepUpKeyPrefix+scope, string(raw)); err != nil {
		return StepUpGrant{}, err
	}
	s.MarkAuthenticatedNow()

	meta := s.DeviceMetadata()
	if stepUpAssuranceRank(aal) > stepUpAssuranceRank(meta.AssuranceLevel) {
		meta.AssuranceLevel = aal
		s.SetDeviceMetadata(meta)
	}
	return grant, nil
}

// VerifyStepUp checks whether s holds an unexpired StepUpGrant satisfying req (matching either
// req.Scope or wildcard "*"), atomically consuming OneTime grants when req.ConsumeOneTime is true.
func (s *Session) VerifyStepUp(req StepUpRequirement) (StepUpGrant, error) {
	if s == nil || s.UserID() == "" {
		return StepUpGrant{}, ErrStepUpRequired
	}
	targetScope := normalizeStepUpScope(req.Scope)
	candidates := []string{stepUpKeyPrefix + targetScope}
	if targetScope != "*" {
		candidates = append(candidates, stepUpKeyPrefix+"*")
	}

	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMaterializedLocked()

	var matchedKey string
	var grant StepUpGrant
	found := false
	for _, k := range candidates {
		raw, ok := s.data.Values[k]
		if !ok || raw == "" {
			continue
		}
		var g StepUpGrant
		if err := json.Unmarshal([]byte(raw), &g); err != nil {
			continue
		}
		if !now.Before(g.ExpiresAt) {
			s.prepareWriteLocked()
			delete(s.data.Values, k)
			s.dirty = true
			continue
		}
		matchedKey = k
		grant = g
		found = true
		break
	}
	if !found {
		return StepUpGrant{}, ErrStepUpRequired
	}

	if minAAL := strings.TrimSpace(req.MinAssurance); minAAL != "" {
		if stepUpAssuranceRank(grant.AssuranceLevel) < stepUpAssuranceRank(minAAL) {
			return StepUpGrant{}, ErrStepUpAssuranceInsufficient
		}
	}

	if len(req.AnyRequiredAMR) > 0 {
		amrOK := false
		for _, want := range req.AnyRequiredAMR {
			w := strings.ToLower(strings.TrimSpace(want))
			for _, have := range grant.AMR {
				if have == w {
					amrOK = true
					break
				}
			}
			if amrOK {
				break
			}
		}
		if !amrOK {
			return StepUpGrant{}, ErrStepUpAMRMissing
		}
	}

	if req.EnforceIPBinding && grant.ClientIPPrefix != "" {
		liveIP := strings.TrimSpace(req.ClientIP)
		if liveIP == "" {
			liveIP = s.data.ClientIP
		}
		if livePfx := ipSubnetPrefix(liveIP); livePfx != "" && livePfx != grant.ClientIPPrefix {
			return StepUpGrant{}, ErrStepUpIPDrift
		}
	}

	if grant.OneTime && req.ConsumeOneTime {
		s.prepareWriteLocked()
		delete(s.data.Values, matchedKey)
		s.dirty = true
	}
	return grant, nil
}

// RevokeStepUp immediately removes a scoped step-up grant (or all step-up grants if scope == "*").
func (s *Session) RevokeStepUp(scope string) {
	if s == nil {
		return
	}
	sc := normalizeStepUpScope(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prepareWriteLocked()
	if sc == "*" {
		for k := range s.data.Values {
			if strings.HasPrefix(k, stepUpKeyPrefix) {
				delete(s.data.Values, k)
				s.dirty = true
			}
		}
		return
	}
	if _, ok := s.data.Values[stepUpKeyPrefix+sc]; ok {
		delete(s.data.Values, stepUpKeyPrefix+sc)
		s.dirty = true
	}
}

// RequireScopedStepUpMiddleware enforces a scoped StepUpRequirement on HTTP routes, setting
// X-Session-StepUp-Required with the required scope & assurance on 403 challenges.
func (m *Manager) RequireScopedStepUpMiddleware(req StepUpRequirement, onChallenge func(http.ResponseWriter, *http.Request, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess := FromContext(r.Context())
			if sess == nil {
				var err error
				sess, err = m.LoadRequest(r)
				if err != nil {
					http.Error(w, "Unauthorized", http.StatusUnauthorized)
					return
				}
				r = r.WithContext(WithSession(r.Context(), sess))
			}
			if sess.UserID() == "" {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			check := req
			if check.EnforceIPBinding && check.ClientIP == "" {
				check.ClientIP = m.extractClientIP(r)
			}
			if _, err := sess.VerifyStepUp(check); err != nil {
				m.anomalyStepUpsTotal.Add(1)
				w.Header().Set("X-Session-Risk-Action", string(RiskActionRequireStepUp))
				w.Header().Set("X-Session-StepUp-Scope", normalizeStepUpScope(req.Scope))
				if req.MinAssurance != "" {
					w.Header().Set("X-Session-StepUp-AAL", req.MinAssurance)
				}
				if onChallenge != nil {
					onChallenge(w, r, err)
					return
				}
				http.Error(w, "Forbidden: "+err.Error(), http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
