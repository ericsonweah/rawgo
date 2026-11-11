package nexosjs

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

var idempotencyKeyRE = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)

// ActionInvocationContext is passed to a named route action handler.
type ActionInvocationContext struct {
	Context        context.Context
	RouteID        string
	ActionName     string
	Params         map[string]string
	Body           map[string]any
	Principal      *Principal
	IdempotencyKey string
	Generation     RecoveryGeneration
	Trace          []string
}

// ActionHandlerFunc executes the domain logic of a named route action inside the transaction boundary.
type ActionHandlerFunc func(ctx *ActionInvocationContext) (map[string]any, error)

// TransactionHandle represents an active database or unit-of-work transaction.
type TransactionHandle interface {
	Commit() error
	Rollback() error
}

type noopTransaction struct{}

func (noopTransaction) Commit() error   { return nil }
func (noopTransaction) Rollback() error { return nil }

// ActionExecuteRequest describes an incoming named route action invocation.
type ActionExecuteRequest struct {
	Params          map[string]string
	Body            map[string]any
	Principal       *Principal
	CSRFToken       string
	IdempotencyKey  string
	StepUpToken     string
	Origin          string
	Headers         http.Header
	ExpectedGen     *RecoveryGeneration
}

// ActionResult represents the outcome of a named route action execution.
type ActionResult struct {
	Status           int                `json:"status"`
	OK               bool               `json:"ok"`
	Data             map[string]any     `json:"data,omitempty"`
	Replayed         bool               `json:"replayed"`
	EffectsPending   bool               `json:"effectsPending,omitempty"`
	UncertainOutcome bool               `json:"uncertainOutcome,omitempty"`
	IdempotencyKey   string             `json:"idempotencyKey"`
	Trace            []string           `json:"trace"`
	Generation       RecoveryGeneration `json:"generation"`
}

type idempotencyEntry struct {
	state       string // "in-progress" | "committed" | "uncertain"
	payloadHash string
	status      int
	data        map[string]any
	effects     bool
}

// ActionExecutorOptions configures the fail-closed NexosJS ActionExecutor.
type ActionExecutorOptions struct {
	Recovery           *ClientRecoveryBoundary
	Limits             RenderLimits
	CSRFSecret         []byte
	AllowedOrigins     []string
	TransactionFactory func(ctx context.Context) (TransactionHandle, error)
	CacheInvalidator   func(tags ...string) error
	AuditSink          func(event map[string]any)
}

// ActionExecutor enforces the constitutional NexosJS fail-closed mutation pipeline:
// request-scope -> identity-and-tenant -> validation -> authorization -> csrf ->
// atomic-idempotency -> transaction -> handler -> commit -> cache-invalidation ->
// idempotency-completion -> scope-close.
type ActionExecutor struct {
	recovery       *ClientRecoveryBoundary
	limits         RenderLimits
	csrfSecret     []byte
	allowedOrigins map[string]bool
	txFactory      func(ctx context.Context) (TransactionHandle, error)
	invalidator    func(tags ...string) error
	auditSink      func(event map[string]any)

	mu          sync.Mutex
	idempotency map[string]*idempotencyEntry
	gates       map[string]*BoundedOperationGate
	auditEvents []map[string]any
}

// NewActionExecutor creates a new fail-closed ActionExecutor.
func NewActionExecutor(opts ActionExecutorOptions) *ActionExecutor {
	secret := opts.CSRFSecret
	if len(secret) == 0 {
		secret = make([]byte, 32)
		_, _ = rand.Read(secret)
	}
	origins := make(map[string]bool, len(opts.AllowedOrigins))
	for _, o := range opts.AllowedOrigins {
		norm := normalizeOrigin(o)
		if norm != "" {
			origins[norm] = true
		}
	}
	return &ActionExecutor{
		recovery:       opts.Recovery,
		limits:         opts.Limits.withDefaults(),
		csrfSecret:     secret,
		allowedOrigins: origins,
		txFactory:      opts.TransactionFactory,
		invalidator:    opts.CacheInvalidator,
		auditSink:      opts.AuditSink,
		idempotency:    make(map[string]*idempotencyEntry),
		gates:          make(map[string]*BoundedOperationGate),
	}
}

// BootstrapCSRF issues an HMAC-SHA256 CSRF token bound to the principal, action contract, and active recovery generation.
func (e *ActionExecutor) BootstrapCSRF(principalID, actionID string, gen RecoveryGeneration) string {
	mac := hmac.New(sha256.New, e.csrfSecret)
	_, _ = fmt.Fprintf(mac, "%s|%s|%s|%s|%s", principalID, actionID, gen.BuildID, gen.Epoch, gen.RuntimeID)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyCSRF validates a CSRF token in constant time against the active recovery generation.
func (e *ActionExecutor) VerifyCSRF(principalID, actionID, supplied string, gen RecoveryGeneration) bool {
	expected := e.BootstrapCSRF(principalID, actionID, gen)
	if len(supplied) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(supplied), []byte(expected)) == 1
}

// Execute runs the 12-step fail-closed action execution pipeline.
func (e *ActionExecutor) Execute(ctx context.Context, contract CompiledActionContract, handler ActionHandlerFunc, req ActionExecuteRequest) (*ActionResult, error) {
	trace := make([]string, 0, 12)
	defer func() {
		trace = append(trace, "scope-close")
	}()

	// Step 1: request-scope (duplicate security header check, origin check, recovery boundary)
	trace = append(trace, "request-scope")
	if req.Headers != nil {
		for _, hdr := range []string{"Idempotency-Key", "Origin", "X-Csrf-Token", "Cookie", "X-Nexos-Step-Up", HeaderNexosBuild, HeaderNexosRuntime, HeaderNexosEpoch} {
			if len(req.Headers.Values(hdr)) > 1 {
				return &ActionResult{Status: http.StatusBadRequest, Trace: append(trace, "scope-close")},
					NewError("NEXOS_DUPLICATE_SECURITY_HEADER", fmt.Sprintf("Duplicate '%s' header is forbidden.", hdr), http.StatusBadRequest, map[string]any{"header": hdr})
			}
		}
	}
	if len(e.allowedOrigins) > 0 && strings.TrimSpace(req.Origin) != "" {
		normOrigin := normalizeOrigin(req.Origin)
		if normOrigin == "" || !e.allowedOrigins[normOrigin] {
			return &ActionResult{Status: http.StatusForbidden, Trace: append(trace, "scope-close")},
				NewError("NEXOS_ORIGIN_FORBIDDEN", "Request Origin is not in the explicit allowlist.", http.StatusForbidden, map[string]any{"origin": req.Origin})
		}
	}

	gen := e.recovery.Current()
	if req.ExpectedGen != nil {
		if req.ExpectedGen.BuildID != gen.BuildID {
			return &ActionResult{Status: http.StatusConflict, Trace: append(trace, "scope-close")},
				NewError("NEXOS_BUILD_MISMATCH", "Client build differs from active generation.", http.StatusConflict, nil)
		}
		if req.ExpectedGen.Epoch != gen.Epoch {
			return &ActionResult{Status: http.StatusConflict, Trace: append(trace, "scope-close")},
				NewError("NEXOS_RECOVERY_EPOCH_MISMATCH", "Client recovery epoch is stale.", http.StatusConflict, nil)
		}
		if req.ExpectedGen.RuntimeID != gen.RuntimeID {
			return &ActionResult{Status: http.StatusConflict, Trace: append(trace, "scope-close")},
				NewError("NEXOS_RUNTIME_GENERATION_STALE", "Client runtime generation is stale.", http.StatusConflict, nil)
		}
	}

	// Step 2: identity-and-tenant
	trace = append(trace, "identity-and-tenant")
	principal := req.Principal
	if principal == nil {
		principal = &Principal{ID: "anonymous", TenantID: "default", Guards: map[string]bool{"public": true}, Abilities: map[string]bool{"public": true}}
	}
	if contract.Policy.Guard != "public" && (principal.ID == "" || principal.ID == "anonymous" || principal.TenantID == "") {
		return &ActionResult{Status: http.StatusUnauthorized, Trace: append(trace, "scope-close")},
			NewError("NEXOS_ACTION_UNAUTHENTICATED", "Named action requires an authenticated principal and tenant.", http.StatusUnauthorized, map[string]any{"action": contract.ID})
	}

	// Step 3: validation
	trace = append(trace, "validation")
	if err := validatePayloadSchema(req.Body, contract.Policy.Schema, e.limits); err != nil {
		return &ActionResult{Status: http.StatusUnprocessableEntity, Trace: append(trace, "scope-close")}, err
	}

	// Step 4: authorization
	trace = append(trace, "authorization")
	if !principal.HasGuard(contract.Policy.Guard) {
		return &ActionResult{Status: http.StatusUnauthorized, Trace: append(trace, "scope-close")},
			NewError("NEXOS_ACTION_UNAUTHENTICATED", fmt.Sprintf("Action requires guard '%s'.", contract.Policy.Guard), http.StatusUnauthorized, map[string]any{"guard": contract.Policy.Guard})
	}
	if !principal.HasAbility(contract.Policy.Ability) {
		return &ActionResult{Status: http.StatusForbidden, Trace: append(trace, "scope-close")},
			NewError("NEXOS_ACTION_FORBIDDEN", fmt.Sprintf("Action requires ability '%s'.", contract.Policy.Ability), http.StatusForbidden, map[string]any{"ability": contract.Policy.Ability})
	}
	if contract.Policy.StepUpRequired && !principal.StepUpValid && strings.TrimSpace(req.StepUpToken) == "" {
		return &ActionResult{Status: http.StatusForbidden, Trace: append(trace, "scope-close")},
			NewError("NEXOS_STEP_UP_REQUIRED", "Action requires step-up verification.", http.StatusForbidden, map[string]any{"action": contract.ID})
	}

	// Step 5: csrf
	trace = append(trace, "csrf")
	if !e.VerifyCSRF(principal.ID, contract.ID, strings.TrimSpace(req.CSRFToken), gen) {
		return &ActionResult{Status: http.StatusForbidden, Trace: append(trace, "scope-close")},
			NewError("NEXOS_CSRF_INVALID", "Invalid or missing X-Csrf-Token for action.", http.StatusForbidden, map[string]any{"action": contract.ID})
	}

	// Step 6: atomic-idempotency
	trace = append(trace, "atomic-idempotency")
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if !idempotencyKeyRE.MatchString(idemKey) {
		return &ActionResult{Status: http.StatusBadRequest, Trace: append(trace, "scope-close")},
			NewError("NEXOS_IDEMPOTENCY_KEY_INVALID", "Action requires a valid Idempotency-Key (8-128 chars).", http.StatusBadRequest, nil)
	}
	bodyJSON, _ := StableJSON(req.Body)
	paramsJSON, _ := StableJSON(req.Params)
	payloadHash := SHA256Hex(paramsJSON + "|" + bodyJSON)
	scopedKey := fmt.Sprintf("%s|%s|%s|%s|%s", gen.Key(), principal.TenantID, principal.ID, contract.ID, idemKey)

	e.mu.Lock()
	existing, exists := e.idempotency[scopedKey]
	if exists {
		if existing.payloadHash != payloadHash {
			e.mu.Unlock()
			return &ActionResult{Status: http.StatusConflict, IdempotencyKey: idemKey, Trace: append(trace, "scope-close")},
				NewError("NEXOS_IDEMPOTENCY_PAYLOAD_CONFLICT", "Idempotency-Key was already used with a different payload.", http.StatusConflict, map[string]any{"idempotencyKey": idemKey})
		}
		if existing.state == "in-progress" {
			e.mu.Unlock()
			return &ActionResult{Status: http.StatusConflict, IdempotencyKey: idemKey, Trace: append(trace, "scope-close")},
				NewError("NEXOS_IDEMPOTENCY_IN_FLIGHT", "An identical mutation with this Idempotency-Key is currently in flight.", http.StatusConflict, map[string]any{"idempotencyKey": idemKey})
		}
		if existing.state == "uncertain" {
			e.mu.Unlock()
			return &ActionResult{Status: http.StatusConflict, UncertainOutcome: true, IdempotencyKey: idemKey, Trace: append(trace, "scope-close")},
				NewError("NEXOS_IDEMPOTENCY_UNCERTAIN_OUTCOME", "Previous execution with this Idempotency-Key had an uncertain outcome; automatic replay is forbidden.", http.StatusConflict, map[string]any{"idempotencyKey": idemKey})
		}
		if existing.state == "committed" {
			replayData := cloneMap(existing.data)
			status := existing.status
			effects := existing.effects
			e.mu.Unlock()
			trace = append(trace, "scope-close")
			return &ActionResult{
				Status:         status,
				OK:             true,
				Data:           replayData,
				Replayed:       true,
				EffectsPending: effects,
				IdempotencyKey: idemKey,
				Trace:          trace,
				Generation:     gen,
			}, nil
		}
	}
	entry := &idempotencyEntry{
		state:       "in-progress",
		payloadHash: payloadHash,
	}
	e.idempotency[scopedKey] = entry
	gate, ok := e.gates[contract.ID]
	if !ok {
		gate = NewBoundedOperationGate(contract.Policy.Concurrency.Max, contract.Policy.Concurrency.MaxQueued)
		e.gates[contract.ID] = gate
	}
	e.mu.Unlock()

	release, err := gate.Acquire(ctx)
	if err != nil {
		e.mu.Lock()
		delete(e.idempotency, scopedKey)
		e.mu.Unlock()
		return &ActionResult{Status: http.StatusServiceUnavailable, Trace: append(trace, "scope-close")}, err
	}
	defer release()

	// Step 7: transaction
	trace = append(trace, "transaction")
	var tx TransactionHandle = noopTransaction{}
	if e.txFactory != nil {
		var txErr error
		tx, txErr = e.txFactory(ctx)
		if txErr != nil {
			e.mu.Lock()
			delete(e.idempotency, scopedKey)
			e.mu.Unlock()
			return &ActionResult{Status: http.StatusInternalServerError, Trace: append(trace, "scope-close")},
				NewError("NEXOS_TRANSACTION_START_FAILED", txErr.Error(), http.StatusInternalServerError, nil)
		}
	}

	// Step 8: handler
	trace = append(trace, "handler")
	if handler == nil {
		_ = tx.Rollback()
		e.mu.Lock()
		delete(e.idempotency, scopedKey)
		e.mu.Unlock()
		return &ActionResult{Status: http.StatusNotImplemented, Trace: append(trace, "scope-close")},
			NewError("NEXOS_ACTION_HANDLER_MISSING", fmt.Sprintf("No handler bound for action '%s'.", contract.ID), http.StatusNotImplemented, nil)
	}

	timeout := time.Duration(contract.Policy.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	actCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type hRes struct {
		data map[string]any
		err  error
	}
	ch := make(chan hRes, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				if rErr, ok := rec.(error); ok {
					ch <- hRes{err: rErr}
				} else {
					ch <- hRes{err: fmt.Errorf("%v", rec)}
				}
			}
		}()
		d, hErr := handler(&ActionInvocationContext{
			Context:        actCtx,
			RouteID:        contract.RouteID,
			ActionName:     contract.ActionName,
			Params:         req.Params,
			Body:           req.Body,
			Principal:      principal,
			IdempotencyKey: idemKey,
			Generation:     gen,
			Trace:          append([]string{}, trace...),
		})
		ch <- hRes{data: d, err: hErr}
	}()

	var outData map[string]any
	select {
	case res := <-ch:
		if res.err != nil {
			_ = tx.Rollback()
			e.mu.Lock()
			delete(e.idempotency, scopedKey)
			e.mu.Unlock()
			st := ErrorStatus(res.err, http.StatusInternalServerError)
			return &ActionResult{Status: st, UncertainOutcome: st >= 500, IdempotencyKey: idemKey, Trace: append(trace, "scope-close")}, res.err
		}
		outData = res.data
	case <-actCtx.Done():
		_ = tx.Rollback()
		e.mu.Lock()
		entry.state = "uncertain"
		e.mu.Unlock()
		return &ActionResult{Status: http.StatusGatewayTimeout, UncertainOutcome: true, IdempotencyKey: idemKey, Trace: append(trace, "scope-close")},
			NewError("NEXOS_ACTION_TIMEOUT", "Action execution timed out; outcome is uncertain.", http.StatusGatewayTimeout, map[string]any{"action": contract.ID})
	}

	if err := validatePayloadSchema(outData, contract.Policy.ResponseSchema, e.limits); err != nil {
		_ = tx.Rollback()
		e.mu.Lock()
		delete(e.idempotency, scopedKey)
		e.mu.Unlock()
		return &ActionResult{Status: http.StatusInternalServerError, Trace: append(trace, "scope-close")}, err
	}

	// Step 9: commit
	trace = append(trace, "commit")
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		e.mu.Lock()
		entry.state = "uncertain"
		e.mu.Unlock()
		return &ActionResult{Status: http.StatusInternalServerError, UncertainOutcome: true, IdempotencyKey: idemKey, Trace: append(trace, "scope-close")},
			NewError("NEXOS_TRANSACTION_COMMIT_FAILED", err.Error(), http.StatusInternalServerError, nil)
	}

	// Step 10: cache-invalidation
	trace = append(trace, "cache-invalidation")
	if e.invalidator != nil && len(contract.Policy.Invalidates) > 0 {
		_ = e.invalidator(contract.Policy.Invalidates...)
	}

	// Step 11: idempotency-completion
	trace = append(trace, "idempotency-completion")
	status := http.StatusOK
	if contract.Policy.EffectsPending {
		status = http.StatusAccepted
	}
	e.mu.Lock()
	entry.state = "committed"
	entry.status = status
	entry.data = cloneMap(outData)
	entry.effects = contract.Policy.EffectsPending
	if contract.Policy.Audit {
		auditEv := map[string]any{
			"actionId":       contract.ID,
			"routeId":        contract.RouteID,
			"principalId":    principal.ID,
			"tenantId":       principal.TenantID,
			"idempotencyKey": idemKey,
			"buildId":        gen.BuildID,
			"epoch":          gen.Epoch,
			"status":         status,
		}
		e.auditEvents = append(e.auditEvents, auditEv)
		if e.auditSink != nil {
			e.auditSink(auditEv)
		}
	}
	e.mu.Unlock()

	finalTrace := append([]string{}, trace...)
	finalTrace = append(finalTrace, "scope-close")
	return &ActionResult{
		Status:         status,
		OK:             true,
		Data:           outData,
		Replayed:       false,
		EffectsPending: contract.Policy.EffectsPending,
		IdempotencyKey: idemKey,
		Trace:          finalTrace,
		Generation:     gen,
	}, nil
}

// AuditEvents returns a copy of recorded action audit events.
func (e *ActionExecutor) AuditEvents() []map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]map[string]any, len(e.auditEvents))
	copy(out, e.auditEvents)
	return out
}

// ProtocolHandlerFunc executes a compiled HTTP read, WebSocket, TCP, or UDP protocol contract.
type ProtocolHandlerFunc func(ctx context.Context, params map[string]string, payload map[string]any, principal *Principal) (map[string]any, error)

// ProtocolDispatcher manages runtime execution of compiled HTTP, WebSocket, TCP, and UDP protocol contracts.
type ProtocolDispatcher struct {
	recovery *ClientRecoveryBoundary
	limits   RenderLimits
	mu       sync.RWMutex
	specs    map[string]ProtocolContractSpec
	handlers map[string]ProtocolHandlerFunc
	gates    map[string]*BoundedOperationGate
}

// NewProtocolDispatcher creates a new ProtocolDispatcher.
func NewProtocolDispatcher(specs []ProtocolContractSpec, recovery *ClientRecoveryBoundary, limits RenderLimits) *ProtocolDispatcher {
	sm := make(map[string]ProtocolContractSpec, len(specs))
	gm := make(map[string]*BoundedOperationGate, len(specs))
	for _, s := range specs {
		sm[s.ID] = s
		gm[s.ID] = NewBoundedOperationGate(s.Concurrency.Max, s.Concurrency.MaxQueued)
	}
	return &ProtocolDispatcher{
		recovery: recovery,
		limits:   limits.withDefaults(),
		specs:    sm,
		handlers: make(map[string]ProtocolHandlerFunc),
		gates:    gm,
	}
}

// Bind registers a handler for a compiled protocol contract ID.
func (d *ProtocolDispatcher) Bind(contractID string, handler ProtocolHandlerFunc) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.handlers[contractID] = handler
}

// Dispatch executes a bound protocol contract with guard/ability authorization, schema validation, and concurrency gating.
func (d *ProtocolDispatcher) Dispatch(ctx context.Context, contractID string, params map[string]string, payload map[string]any, principal *Principal) (map[string]any, error) {
	d.mu.RLock()
	spec, ok := d.specs[contractID]
	handler := d.handlers[contractID]
	gate := d.gates[contractID]
	d.mu.RUnlock()
	if !ok {
		return nil, NewError("NEXOS_PROTOCOL_CONTRACT_NOT_FOUND", fmt.Sprintf("Unknown protocol contract '%s'.", contractID), http.StatusNotFound, nil)
	}
	if !principal.HasGuard(spec.Guard) {
		return nil, NewError("NEXOS_PROTOCOL_UNAUTHENTICATED", fmt.Sprintf("Protocol '%s' requires guard '%s'.", contractID, spec.Guard), http.StatusUnauthorized, nil)
	}
	if !principal.HasAbility(spec.Ability) {
		return nil, NewError("NEXOS_PROTOCOL_FORBIDDEN", fmt.Sprintf("Protocol '%s' requires ability '%s'.", contractID, spec.Ability), http.StatusForbidden, nil)
	}
	if len(spec.Schema) > 0 {
		if err := validatePayloadSchema(payload, spec.Schema, d.limits); err != nil {
			return nil, err
		}
	}
	release, err := gate.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if handler == nil {
		// Default reference echo / telemetry behavior when no custom handler is bound
		return map[string]any{
			"contractId": contractID,
			"protocol":   spec.Protocol,
			"echo":       payload,
			"params":     params,
		}, nil
	}
	out, err := handler(ctx, params, payload, principal)
	if err != nil {
		return nil, err
	}
	if len(spec.ResponseSchema) > 0 {
		if err := validatePayloadSchema(out, spec.ResponseSchema, d.limits); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func validatePayloadSchema(payload map[string]any, schema map[string]any, limits RenderLimits) error {
	if _, err := SafeData(payload, limits); err != nil {
		return err
	}
	if len(schema) == 0 {
		return nil
	}
	if reqRaw, ok := schema["required"]; ok {
		var reqFields []string
		switch v := reqRaw.(type) {
		case []string:
			reqFields = v
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok {
					reqFields = append(reqFields, s)
				}
			}
		}
		for _, field := range reqFields {
			if payload == nil {
				return NewError("NEXOS_SCHEMA_VALIDATION_FAILED", fmt.Sprintf("Missing required field '%s'.", field), http.StatusUnprocessableEntity, map[string]any{"field": field})
			}
			val, exists := payload[field]
			if !exists || val == nil {
				return NewError("NEXOS_SCHEMA_VALIDATION_FAILED", fmt.Sprintf("Missing required field '%s'.", field), http.StatusUnprocessableEntity, map[string]any{"field": field})
			}
		}
	}
	return nil
}

func normalizeOrigin(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return in
	}
	var out map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(&out)
	return out
}

func parseJSONStrict(data []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(target)
}
