package discovery

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ServerConfig configures a networked discovery HTTP control-plane Server.
type ServerConfig struct {
	Registry              *Registry
	Authenticator         Authenticator
	Authorizer            Authorizer
	RequireAuth           bool
	MaxBodyBytes          int64
	MaxConcurrentRequests int
}

// Server exposes a *Registry over HTTP/HTTPS with authentication, operation-level
// authorization, request size caps, concurrency limits, and streaming Watch support.
type Server struct {
	reg           *Registry
	authn         Authenticator
	authz         Authorizer
	requireAuth   bool
	maxBodyBytes  int64
	reqSem        chan struct{}
}

// NewServer constructs a network control-plane Server for cfg.Registry.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.Registry == nil {
		return nil, newError(CodeInvalidInput, "ServerConfig.Registry is required", ErrInvalidInput)
	}
	limits := cfg.Registry.Limits()
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = limits.MaxRequestBodyBytes
	}
	maxConc := cfg.MaxConcurrentRequests
	if maxConc <= 0 {
		maxConc = limits.MaxConcurrentRequests
	}
	authz := cfg.Authorizer
	if authz == nil && (cfg.Authenticator != nil || cfg.RequireAuth) {
		authz = NewScopedAuthorizer()
	}
	return &Server{
		reg:          cfg.Registry,
		authn:        cfg.Authenticator,
		authz:        authz,
		requireAuth:  cfg.RequireAuth || cfg.Authenticator != nil,
		maxBodyBytes: maxBody,
		reqSem:       make(chan struct{}, maxConc),
	}, nil
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Discovery-Registry-Id", s.reg.RegistryID())
	w.Header().Set("X-Discovery-Epoch", strconv.FormatUint(s.reg.Epoch(), 10))

	route := normalizeRoutePath(r.URL.Path)

	// Concurrency guard for non-watch requests (watchers are bounded separately by MaxWatchers)
	if route != "/v1/watch" {
		select {
		case s.reqSem <- struct{}{}:
			defer func() { <-s.reqSem }()
		default:
			s.reg.metrics.rejectedOverloadTotal.Add(1)
			writeErrorJSON(w, s.reg, newError(CodeResourceExhausted, "discovery server max concurrent requests exceeded", ErrResourceExhausted))
			return
		}
	}

	// Read bounded body for POST requests before authentication so HMAC authenticators can verify body digest
	var bodyBytes []byte
	if r.Method == http.MethodPost {
		limited := http.MaxBytesReader(w, r.Body, s.maxBodyBytes)
		defer limited.Close()
		var err error
		bodyBytes, err = io.ReadAll(limited)
		if err != nil {
			s.reg.metrics.rejectedValidationTotal.Add(1)
			writeErrorJSON(w, s.reg, newError(CodeInvalidInput, fmt.Sprintf("request body invalid or exceeds %d bytes", s.maxBodyBytes), ErrInvalidInput))
			return
		}
	}

	ctx := r.Context()
	var principal Principal
	if s.requireAuth {
		if s.authn == nil {
			s.reg.metrics.authFailuresTotal.Add(1)
			writeErrorJSON(w, s.reg, newError(CodeUnauthorized, "authentication required but no Authenticator configured", ErrUnauthorized))
			return
		}
		p, err := s.authn.Authenticate(ctx, r, bodyBytes)
		if err != nil {
			s.reg.metrics.authFailuresTotal.Add(1)
			if s.reg.hooks.OnAuthFailure != nil {
				reason := err.Error()
				safeInvoke(func() { s.reg.hooks.OnAuthFailure(route, reason) })
			}
			writeErrorJSON(w, s.reg, err)
			return
		}
		principal = p
		ctx = WithPrincipal(ctx, p)
	}

	switch {
	case r.Method == http.MethodPost && route == "/v1/register":
		s.handleRegister(ctx, w, bodyBytes, principal)
	case r.Method == http.MethodPost && route == "/v1/renew":
		s.handleRenew(ctx, w, bodyBytes, principal)
	case r.Method == http.MethodPost && route == "/v1/update":
		s.handleUpdate(ctx, w, bodyBytes, principal)
	case r.Method == http.MethodPost && route == "/v1/deregister":
		s.handleDeregister(ctx, w, bodyBytes, principal)
	case (r.Method == http.MethodGet || r.Method == http.MethodPost) && route == "/v1/resolve":
		s.handleResolve(ctx, w, r, bodyBytes, principal)
	case r.Method == http.MethodGet && route == "/v1/instance":
		s.handleGetInstance(ctx, w, r, principal)
	case r.Method == http.MethodGet && route == "/v1/services":
		s.handleListServices(ctx, w, r, principal)
	case r.Method == http.MethodGet && route == "/v1/watch":
		s.handleWatch(ctx, w, r, principal)
	case r.Method == http.MethodGet && route == "/v1/metrics":
		s.handleMetrics(ctx, w, principal)
	default:
		writeErrorJSON(w, s.reg, newError(CodeNotFound, fmt.Sprintf("unknown discovery endpoint %s %s", r.Method, r.URL.Path), ErrNotFound))
	}
}

func normalizeRoutePath(p string) string {
	idx := strings.Index(p, "/v1/")
	if idx >= 0 {
		return p[idx:]
	}
	return p
}

func (s *Server) checkAuthz(ctx context.Context, p Principal, op Operation, namespace, service, instanceID string) error {
	if s.authz == nil {
		return nil
	}
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = DefaultNamespace
	}
	if err := s.authz.Authorize(ctx, p, op, ns, strings.TrimSpace(service), strings.TrimSpace(instanceID)); err != nil {
		s.reg.metrics.authzDenialsTotal.Add(1)
		if s.reg.hooks.OnAuthFailure != nil {
			reason := err.Error()
			safeInvoke(func() { s.reg.hooks.OnAuthFailure(string(op), reason) })
		}
		return err
	}
	return nil
}

func (s *Server) bindOwnerID(p Principal, requestedOwner string) (string, error) {
	if !s.requireAuth || strings.TrimSpace(p.ID) == "" {
		return strings.TrimSpace(requestedOwner), nil
	}
	reqOwner := strings.TrimSpace(requestedOwner)
	if reqOwner == "" {
		return p.ID, nil
	}
	if reqOwner != p.ID && !p.HasRole(RoleAdmin) {
		s.reg.metrics.authzDenialsTotal.Add(1)
		return "", newError(CodeOwnershipConflict,
			fmt.Sprintf("authenticated principal %q cannot act as owner %q", p.ID, reqOwner),
			ErrOwnershipConflict)
	}
	return reqOwner, nil
}

func (s *Server) handleRegister(ctx context.Context, w http.ResponseWriter, body []byte, p Principal) {
	var req RegisterRequest
	if err := decodeStrictJSON(body, &req); err != nil {
		s.reg.metrics.rejectedValidationTotal.Add(1)
		writeErrorJSON(w, s.reg, err)
		return
	}
	if err := s.checkAuthz(ctx, p, OpRegister, req.Instance.Namespace, req.Instance.Service, req.Instance.InstanceID); err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	if req.ConflictPolicy == ConflictForceReplace && s.requireAuth && !p.HasRole(RoleAdmin) {
		// Non-admin principals can only force-replace their own registrations; handled by owner check
	}
	owner, err := s.bindOwnerID(p, firstNonEmpty(req.OwnerID, req.Instance.OwnerID))
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	req.OwnerID = owner
	res, err := s.reg.Register(ctx, req)
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	res.Instance = res.Instance.RedactedClone()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRenew(ctx context.Context, w http.ResponseWriter, body []byte, p Principal) {
	var req RenewRequest
	if err := decodeStrictJSON(body, &req); err != nil {
		s.reg.metrics.rejectedValidationTotal.Add(1)
		writeErrorJSON(w, s.reg, err)
		return
	}
	if err := s.checkAuthz(ctx, p, OpRenew, req.Namespace, req.Service, req.InstanceID); err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	owner, err := s.bindOwnerID(p, req.OwnerID)
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	req.OwnerID = owner
	res, err := s.reg.Renew(ctx, req)
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	res.Instance = res.Instance.RedactedClone()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleUpdate(ctx context.Context, w http.ResponseWriter, body []byte, p Principal) {
	var req UpdateRequest
	if err := decodeStrictJSON(body, &req); err != nil {
		s.reg.metrics.rejectedValidationTotal.Add(1)
		writeErrorJSON(w, s.reg, err)
		return
	}
	if err := s.checkAuthz(ctx, p, OpUpdate, req.Namespace, req.Service, req.InstanceID); err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	owner, err := s.bindOwnerID(p, req.OwnerID)
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	req.OwnerID = owner
	res, err := s.reg.Update(ctx, req)
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	res.Instance = res.Instance.RedactedClone()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDeregister(ctx context.Context, w http.ResponseWriter, body []byte, p Principal) {
	var req DeregisterRequest
	if err := decodeStrictJSON(body, &req); err != nil {
		s.reg.metrics.rejectedValidationTotal.Add(1)
		writeErrorJSON(w, s.reg, err)
		return
	}
	if err := s.checkAuthz(ctx, p, OpDeregister, req.Namespace, req.Service, req.InstanceID); err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	owner, err := s.bindOwnerID(p, req.OwnerID)
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	req.OwnerID = owner
	res, err := s.reg.Deregister(ctx, req)
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleResolve(ctx context.Context, w http.ResponseWriter, r *http.Request, body []byte, p Principal) {
	var q ResolveQuery
	if r.Method == http.MethodPost && len(body) > 0 {
		if err := decodeStrictJSON(body, &q); err != nil {
			s.reg.metrics.rejectedValidationTotal.Add(1)
			writeErrorJSON(w, s.reg, err)
			return
		}
	} else {
		vals := r.URL.Query()
		q.Namespace = vals.Get("namespace")
		q.Service = vals.Get("service")
		q.Version = vals.Get("version")
		q.Zone = vals.Get("zone")
		q.Region = vals.Get("region")
		q.Protocol = vals.Get("protocol")
		q.EndpointName = vals.Get("endpoint_name")
		q.Cursor = vals.Get("cursor")
		if vals.Get("include_ineligible") == "true" {
			q.IncludeIneligible = true
		}
		if limStr := vals.Get("limit"); limStr != "" {
			lim, err := strconv.Atoi(limStr)
			if err != nil || lim < 0 {
				s.reg.metrics.rejectedValidationTotal.Add(1)
				writeErrorJSON(w, s.reg, newError(CodeInvalidInput, "invalid limit parameter", ErrInvalidInput))
				return
			}
			q.Limit = lim
		}
		for k, v := range vals {
			if strings.HasPrefix(k, "meta.") && len(v) > 0 {
				if q.Metadata == nil {
					q.Metadata = make(map[string]string)
				}
				q.Metadata[strings.TrimPrefix(k, "meta.")] = v[0]
			}
		}
	}

	if err := s.checkAuthz(ctx, p, OpResolve, q.Namespace, q.Service, ""); err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	if q.IncludeIneligible {
		if err := s.checkAuthz(ctx, p, OpDiagnostics, q.Namespace, q.Service, ""); err != nil {
			writeErrorJSON(w, s.reg, err)
			return
		}
	}

	res, err := s.reg.Resolve(ctx, q)
	if err != nil && !errors.Is(err, ErrNoEligibleEndpoints) {
		writeErrorJSON(w, s.reg, err)
		return
	}
	for i := range res.Instances {
		res.Instances[i] = res.Instances[i].RedactedClone()
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetInstance(ctx context.Context, w http.ResponseWriter, r *http.Request, p Principal) {
	vals := r.URL.Query()
	ns := vals.Get("namespace")
	svc := vals.Get("service")
	id := vals.Get("instance_id")
	if err := s.checkAuthz(ctx, p, OpGet, ns, svc, id); err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	inst, err := s.reg.Get(ctx, ns, svc, id)
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	writeJSON(w, http.StatusOK, inst.RedactedClone())
}

func (s *Server) handleListServices(ctx context.Context, w http.ResponseWriter, r *http.Request, p Principal) {
	vals := r.URL.Query()
	q := ListServicesQuery{
		Namespace:         vals.Get("namespace"),
		Cursor:            vals.Get("cursor"),
		IncludeIneligible: vals.Get("include_ineligible") == "true",
	}
	if limStr := vals.Get("limit"); limStr != "" {
		lim, err := strconv.Atoi(limStr)
		if err != nil || lim < 0 {
			s.reg.metrics.rejectedValidationTotal.Add(1)
			writeErrorJSON(w, s.reg, newError(CodeInvalidInput, "invalid limit parameter", ErrInvalidInput))
			return
		}
		q.Limit = lim
	}
	if err := s.checkAuthz(ctx, p, OpList, q.Namespace, "", ""); err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	if q.IncludeIneligible {
		if err := s.checkAuthz(ctx, p, OpDiagnostics, q.Namespace, "", ""); err != nil {
			writeErrorJSON(w, s.reg, err)
			return
		}
	}
	res, err := s.reg.ListServices(ctx, q)
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMetrics(ctx context.Context, w http.ResponseWriter, p Principal) {
	if err := s.checkAuthz(ctx, p, OpDiagnostics, "*", "", ""); err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	writeJSON(w, http.StatusOK, s.reg.MetricsSnapshot())
}

func (s *Server) handleWatch(ctx context.Context, w http.ResponseWriter, r *http.Request, p Principal) {
	vals := r.URL.Query()
	q := WatchQuery{
		Namespace:       vals.Get("namespace"),
		Service:         vals.Get("service"),
		Zone:            vals.Get("zone"),
		Version:         vals.Get("version"),
		EligibilityOnly: vals.Get("eligibility_only") == "true",
		RegistryID:      vals.Get("registry_id"),
	}
	if revStr := vals.Get("since_revision"); revStr != "" {
		rev, err := strconv.ParseUint(revStr, 10, 64)
		if err != nil {
			s.reg.metrics.rejectedValidationTotal.Add(1)
			writeErrorJSON(w, s.reg, newError(CodeInvalidInput, "invalid since_revision", ErrInvalidInput))
			return
		}
		q.SinceRevision = rev
	}
	if epStr := vals.Get("epoch"); epStr != "" {
		ep, err := strconv.ParseUint(epStr, 10, 64)
		if err != nil {
			s.reg.metrics.rejectedValidationTotal.Add(1)
			writeErrorJSON(w, s.reg, newError(CodeInvalidInput, "invalid epoch", ErrInvalidInput))
			return
		}
		q.Epoch = ep
	}
	for k, v := range vals {
		if strings.HasPrefix(k, "meta.") && len(v) > 0 {
			if q.Metadata == nil {
				q.Metadata = make(map[string]string)
			}
			q.Metadata[strings.TrimPrefix(k, "meta.")] = v[0]
		}
	}

	if err := s.checkAuthz(ctx, p, OpWatch, q.Namespace, q.Service, ""); err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}

	watcher, err := s.reg.Watch(ctx, q)
	if err != nil {
		writeErrorJSON(w, s.reg, err)
		return
	}
	defer watcher.Close()

	useSSE := strings.Contains(r.Header.Get("Accept"), "text/event-stream")
	if useSSE {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	}
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-watcher.Events():
			if !ok {
				return
			}
			redEv := redactWatchEvent(ev)
			b, err := json.Marshal(redEv)
			if err != nil {
				continue
			}
			if useSSE {
				_, writeErr := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", redEv.Type, string(b))
				if writeErr != nil {
					return
				}
			} else {
				b = append(b, '\n')
				if _, writeErr := w.Write(b); writeErr != nil {
					return
				}
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}

func redactWatchEvent(ev WatchEvent) WatchEvent {
	cp := ev.Clone()
	if cp.Instance != nil {
		red := cp.Instance.RedactedClone()
		cp.Instance = &red
	}
	if cp.Previous != nil {
		red := cp.Previous.RedactedClone()
		cp.Previous = &red
	}
	for i := range cp.Instances {
		cp.Instances[i] = cp.Instances[i].RedactedClone()
	}
	return cp
}

func decodeStrictJSON(raw []byte, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return newError(CodeInvalidInput, "request body cannot be empty", ErrInvalidInput)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return newError(CodeInvalidInput, fmt.Sprintf("malformed JSON payload: %v", err), ErrInvalidInput)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErrorJSON(w http.ResponseWriter, reg *Registry, err error) {
	status := HTTPStatusForError(err)
	var derr *Error
	if !errors.As(err, &derr) {
		derr = &Error{
			Code:      CodeAuthorityUnavailable,
			Message:   err.Error(),
			Retryable: status >= 500,
			Cause:     err,
		}
	}
	if reg != nil {
		if derr.RegistryID == "" {
			derr.RegistryID = reg.RegistryID()
		}
		if derr.Epoch == 0 {
			derr.Epoch = reg.Epoch()
		}
		if derr.Revision == 0 {
			derr.Revision = reg.Revision()
		}
	}
	writeJSON(w, status, derr)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// ============================================================================
// Network Control-Plane Client (*Client)
// ============================================================================

// ClientConfig configures a networked discovery Client.
type ClientConfig struct {
	BaseURL       string
	HTTPClient    *http.Client
	TLSConfig     *tls.Config
	BearerToken   string
	HMACPrincipal string
	HMACSecret    []byte
	Hooks         Hooks
}

// Client implements Catalog over HTTP/HTTPS against a remote discovery Server.
type Client struct {
	baseURL       string
	httpClient    *http.Client
	watchClient   *http.Client
	bearerToken   string
	hmacPrincipal string
	hmacSecret    []byte
	hooks         Hooks
}

// NewClient constructs a networked discovery Client.
func NewClient(cfg ClientConfig) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, newError(CodeInvalidInput, "ClientConfig.BaseURL is required", ErrInvalidInput)
	}
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, newError(CodeInvalidInput, fmt.Sprintf("invalid ClientConfig.BaseURL %q", cfg.BaseURL), ErrInvalidInput)
	}

	httpClient := cfg.HTTPClient
	var tr *http.Transport
	if cfg.TLSConfig != nil {
		tlsCp := cfg.TLSConfig.Clone()
		if tlsCp.MinVersion == 0 {
			tlsCp.MinVersion = tls.VersionTLS12
		}
		tr = &http.Transport{TLSClientConfig: tlsCp}
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
		if tr != nil {
			httpClient.Transport = tr
		}
	}
	watchClient := &http.Client{
		Transport: httpClient.Transport,
		Timeout:   0, // Watch streams are bounded by caller context cancellation
	}

	return &Client{
		baseURL:       base,
		httpClient:    httpClient,
		watchClient:   watchClient,
		bearerToken:   strings.TrimSpace(cfg.BearerToken),
		hmacPrincipal: strings.TrimSpace(cfg.HMACPrincipal),
		hmacSecret:    append([]byte(nil), cfg.HMACSecret...),
		hooks:         cfg.Hooks,
	}, nil
}

func (c *Client) attachAuth(req *http.Request, body []byte) {
	if c.bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearerToken)
	}
	if c.hmacPrincipal != "" && len(c.hmacSecret) > 0 {
		SignHTTPRequest(req, c.hmacPrincipal, c.hmacSecret, body, time.Now().UTC())
	}
}

func (c *Client) doJSON(ctx context.Context, op string, method, path string, reqPayload any, respDst any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var bodyBytes []byte
	var bodyReader io.Reader
	if reqPayload != nil {
		var err error
		bodyBytes, err = json.Marshal(reqPayload)
		if err != nil {
			return newError(CodeInvalidInput, fmt.Sprintf("encode %s request: %v", op, err), ErrInvalidInput)
		}
		bodyReader = bytes.NewReader(bodyBytes)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return newError(CodeInvalidInput, fmt.Sprintf("build %s request: %v", op, err), ErrInvalidInput)
	}
	if reqPayload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	c.attachAuth(req, bodyBytes)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		authErr := newError(CodeAuthorityUnavailable, fmt.Sprintf("%s network failure: %v", op, err), ErrAuthorityUnavailable)
		if c.hooks.OnAuthorityError != nil {
			safeInvoke(func() { c.hooks.OnAuthorityError(op, authErr) })
		}
		return authErr
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		authErr := newError(CodeAuthorityUnavailable, fmt.Sprintf("read %s response: %v", op, err), ErrAuthorityUnavailable)
		if c.hooks.OnAuthorityError != nil {
			safeInvoke(func() { c.hooks.OnAuthorityError(op, authErr) })
		}
		return authErr
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var derr Error
		if json.Unmarshal(rawResp, &derr) == nil && derr.Code != "" {
			derr.Cause = sentinelForCode(derr.Code)
			if derr.Code == CodeAuthorityUnavailable && c.hooks.OnAuthorityError != nil {
				safeInvoke(func() { c.hooks.OnAuthorityError(op, &derr) })
			}
			return &derr
		}
		code := classifyHTTPStatus(resp.StatusCode)
		derr = Error{
			Code:      code,
			Message:   fmt.Sprintf("%s HTTP %d: %s", op, resp.StatusCode, strings.TrimSpace(string(rawResp))),
			Retryable: isRetryableCode(code),
			Cause:     sentinelForCode(code),
		}
		if code == CodeAuthorityUnavailable && c.hooks.OnAuthorityError != nil {
			safeInvoke(func() { c.hooks.OnAuthorityError(op, &derr) })
		}
		return &derr
	}

	if respDst != nil && len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, respDst); err != nil {
			return newError(CodeAuthorityUnavailable, fmt.Sprintf("decode %s response JSON: %v", op, err), ErrAuthorityUnavailable)
		}
	}
	return nil
}

func classifyHTTPStatus(status int) ErrorCode {
	switch status {
	case http.StatusBadRequest:
		return CodeInvalidInput
	case http.StatusUnauthorized:
		return CodeUnauthorized
	case http.StatusForbidden:
		return CodeForbidden
	case http.StatusNotFound:
		return CodeNotFound
	case http.StatusConflict:
		return CodeAlreadyRegistered
	case http.StatusTooManyRequests:
		return CodeResourceExhausted
	default:
		return CodeAuthorityUnavailable
	}
}

// Register submits an instance registration to the remote Server.
func (c *Client) Register(ctx context.Context, req RegisterRequest) (RegisterResult, error) {
	var res RegisterResult
	err := c.doJSON(ctx, "register", http.MethodPost, "/v1/register", req, &res)
	return res, err
}

// Renew renews an active registration lease on the remote Server.
func (c *Client) Renew(ctx context.Context, req RenewRequest) (RenewResult, error) {
	var res RenewResult
	err := c.doJSON(ctx, "renew", http.MethodPost, "/v1/renew", req, &res)
	return res, err
}

// Update updates lifecycle, readiness, liveness, endpoints, or metadata on the remote Server.
func (c *Client) Update(ctx context.Context, req UpdateRequest) (UpdateResult, error) {
	var res UpdateResult
	err := c.doJSON(ctx, "update", http.MethodPost, "/v1/update", req, &res)
	return res, err
}

// Deregister removes an owned registration from the remote Server.
func (c *Client) Deregister(ctx context.Context, req DeregisterRequest) (DeregisterResult, error) {
	var res DeregisterResult
	err := c.doJSON(ctx, "deregister", http.MethodPost, "/v1/deregister", req, &res)
	return res, err
}

// Resolve resolves service instances from the remote Server.
// It clearly distinguishes an authoritative empty result (returning ResolveResult + ErrNoEligibleEndpoints)
// from authority unavailability (ErrAuthorityUnavailable) or authorization failures (ErrUnauthorized / ErrForbidden).
func (c *Client) Resolve(ctx context.Context, query ResolveQuery) (ResolveResult, error) {
	var res ResolveResult
	err := c.doJSON(ctx, "resolve", http.MethodPost, "/v1/resolve", query, &res)
	if err != nil {
		return ResolveResult{}, err
	}
	if len(res.Instances) == 0 {
		return res, &Error{
			Code:       CodeNoEligibleEndpoints,
			Message:    fmt.Sprintf("no eligible endpoints for service %s/%s", res.Namespace, res.Service),
			RegistryID: res.RegistryID,
			Epoch:      res.Epoch,
			Revision:   res.Revision,
			Cause:      ErrNoEligibleEndpoints,
		}
	}
	return res, nil
}

// Get retrieves a single instance record from the remote Server.
func (c *Client) Get(ctx context.Context, namespace, service, instanceID string) (Instance, error) {
	vals := url.Values{}
	if namespace != "" {
		vals.Set("namespace", namespace)
	}
	vals.Set("service", service)
	vals.Set("instance_id", instanceID)
	var inst Instance
	err := c.doJSON(ctx, "get", http.MethodGet, "/v1/instance?"+vals.Encode(), nil, &inst)
	return inst, err
}

// ListServices lists registered services from the remote Server.
func (c *Client) ListServices(ctx context.Context, query ListServicesQuery) (ListServicesResult, error) {
	vals := url.Values{}
	if query.Namespace != "" {
		vals.Set("namespace", query.Namespace)
	}
	if query.IncludeIneligible {
		vals.Set("include_ineligible", "true")
	}
	if query.Limit > 0 {
		vals.Set("limit", strconv.Itoa(query.Limit))
	}
	if query.Cursor != "" {
		vals.Set("cursor", query.Cursor)
	}
	var res ListServicesResult
	err := c.doJSON(ctx, "list_services", http.MethodGet, "/v1/services?"+vals.Encode(), nil, &res)
	return res, err
}

// Metrics retrieves the remote Server's MetricsSnapshot.
func (c *Client) Metrics(ctx context.Context) (MetricsSnapshot, error) {
	var snap MetricsSnapshot
	err := c.doJSON(ctx, "metrics", http.MethodGet, "/v1/metrics", nil, &snap)
	return snap, err
}

// Watch opens a streaming NDJSON change observation subscription against the remote Server.
func (c *Client) Watch(ctx context.Context, query WatchQuery) (Watcher, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	vals := url.Values{}
	if query.Namespace != "" {
		vals.Set("namespace", query.Namespace)
	}
	if query.Service != "" {
		vals.Set("service", query.Service)
	}
	if query.Zone != "" {
		vals.Set("zone", query.Zone)
	}
	if query.Version != "" {
		vals.Set("version", query.Version)
	}
	if query.EligibilityOnly {
		vals.Set("eligibility_only", "true")
	}
	if query.SinceRevision > 0 {
		vals.Set("since_revision", strconv.FormatUint(query.SinceRevision, 10))
	}
	if query.RegistryID != "" {
		vals.Set("registry_id", query.RegistryID)
	}
	if query.Epoch > 0 {
		vals.Set("epoch", strconv.FormatUint(query.Epoch, 10))
	}
	for k, v := range query.Metadata {
		vals.Set("meta."+k, v)
	}

	watchCtx, cancel := context.WithCancel(ctx)
	path := "/v1/watch?" + vals.Encode()
	req, err := http.NewRequestWithContext(watchCtx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		cancel()
		return nil, newError(CodeInvalidInput, fmt.Sprintf("build watch request: %v", err), ErrInvalidInput)
	}
	req.Header.Set("Accept", "application/x-ndjson")
	c.attachAuth(req, nil)

	resp, err := c.watchClient.Do(req)
	if err != nil {
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, newError(CodeAuthorityUnavailable, fmt.Sprintf("watch network failure: %v", err), ErrAuthorityUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		cancel()
		var derr Error
		if json.Unmarshal(rawResp, &derr) == nil && derr.Code != "" {
			derr.Cause = sentinelForCode(derr.Code)
			return nil, &derr
		}
		code := classifyHTTPStatus(resp.StatusCode)
		return nil, newError(code, fmt.Sprintf("watch HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawResp))), sentinelForCode(code))
	}

	cw := &clientWatcher{
		id:     "cw-" + randomHex(6),
		ch:     make(chan WatchEvent, 64),
		cancel: cancel,
		body:   resp.Body,
	}
	go cw.readLoop(watchCtx)
	return cw, nil
}

type clientWatcher struct {
	id          string
	ch          chan WatchEvent
	cancel      context.CancelFunc
	body        io.ReadCloser
	once        sync.Once
	mu          sync.Mutex
	terminalErr error
}

func (cw *clientWatcher) ID() string {
	return cw.id
}

func (cw *clientWatcher) Events() <-chan WatchEvent {
	return cw.ch
}

func (cw *clientWatcher) Err() error {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	return cw.terminalErr
}

func (cw *clientWatcher) setErr(err error) {
	cw.mu.Lock()
	if cw.terminalErr == nil && err != nil {
		cw.terminalErr = err
	}
	cw.mu.Unlock()
}

func (cw *clientWatcher) Close() error {
	cw.once.Do(func() {
		cw.cancel()
		_ = cw.body.Close()
	})
	return nil
}

func (cw *clientWatcher) readLoop(ctx context.Context) {
	defer func() {
		_ = cw.Close()
		close(cw.ch)
	}()

	scanner := bufio.NewScanner(cw.body)
	buf := make([]byte, 0, 64<<10)
	scanner.Buffer(buf, 2<<20)

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev WatchEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			cw.setErr(newError(CodeAuthorityUnavailable, fmt.Sprintf("corrupt watch event stream: %v", err), ErrAuthorityUnavailable))
			return
		}
		if ev.Type == EventResyncRequired {
			switch ev.Reason {
			case "registry_restarted":
				cw.setErr(&Error{Code: CodeRegistryRestarted, Message: "remote registry restarted", RegistryID: ev.RegistryID, Epoch: ev.Epoch, Revision: ev.Revision, Cause: ErrRegistryRestarted})
			case "slow_consumer_lag":
				cw.setErr(&Error{Code: CodeWatchLagged, Message: "remote watch stream lagged", RegistryID: ev.RegistryID, Epoch: ev.Epoch, Revision: ev.Revision, Cause: ErrWatchLagged})
			default:
				cw.setErr(&Error{Code: CodeCursorExpired, Message: "remote watch cursor expired", RegistryID: ev.RegistryID, Epoch: ev.Epoch, Revision: ev.Revision, Cause: ErrCursorExpired})
			}
		}
		select {
		case cw.ch <- ev:
			if ev.Type == EventResyncRequired {
				return
			}
		case <-ctx.Done():
			cw.setErr(ctx.Err())
			return
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		cw.setErr(newError(CodeAuthorityUnavailable, fmt.Sprintf("watch stream disconnected: %v", err), ErrAuthorityUnavailable))
	} else if ctx.Err() != nil {
		cw.setErr(ctx.Err())
	}
}
