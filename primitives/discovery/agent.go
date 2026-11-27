package discovery

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// AgentConfig configures an Agent that manages owned service registrations,
// periodic lease renewal, automatic re-registration on registry restart/expiry,
// and coordinated graceful shutdown.
type AgentConfig struct {
	Catalog Catalog
	OwnerID string
	// RenewInterval overrides the default renewal cadence (TTL / 3).
	RenewInterval time.Duration
	// DrainDuration, when > 0, transitions owned registrations to LifecycleDraining
	// and waits DrainDuration before deregistering during Shutdown.
	DrainDuration time.Duration
	// DeregisterOnShutdown controls whether owned registrations are explicitly deregistered
	// during Shutdown (default true). Non-owned registrations are NEVER touched.
	DeregisterOnShutdown bool
	// OnReRegistered is invoked outside locks when an owned registration automatically
	// re-registers after a lease expiry or registry restart.
	OnReRegistered func(inst Instance, newGeneration uint64)
	// OnRenewalError is invoked outside locks when a renewal attempt fails.
	OnRenewalError func(namespace, service, instanceID string, err error)
}

// DefaultAgentConfig returns safe defaults for an Agent bound to catalog.
func DefaultAgentConfig(catalog Catalog, ownerID string) AgentConfig {
	return AgentConfig{
		Catalog:              catalog,
		OwnerID:              ownerID,
		DeregisterOnShutdown: true,
	}
}

// RegistrationHandle represents a single registration owned and renewed by an Agent.
type RegistrationHandle struct {
	agent  *Agent
	mu     sync.Mutex
	inst   Instance
	lease  string
	gen    uint64
	regID  string
	epoch  uint64
	cancel context.CancelFunc
	done   chan struct{}
	closed bool
}

// Instance returns a caller-safe snapshot of the handle's current Instance state.
func (h *RegistrationHandle) Instance() Instance {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.inst.Clone()
}

// LeaseID returns the current active lease token.
func (h *RegistrationHandle) LeaseID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lease
}

// Generation returns the current active generation number.
func (h *RegistrationHandle) Generation() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.gen
}

// SetReadiness updates the readiness status of this owned registration.
func (h *RegistrationHandle) SetReadiness(ctx context.Context, readiness ReadinessStatus) (Instance, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return Instance{}, newError(CodeClosed, "registration handle is closed", ErrClosed)
	}
	ns, svc, id := h.inst.Namespace, h.inst.Service, h.inst.InstanceID
	lease := h.lease
	gen := h.gen
	owner := h.inst.OwnerID
	h.mu.Unlock()

	res, err := h.agent.cfg.Catalog.Update(ctx, UpdateRequest{
		Namespace:  ns,
		Service:    svc,
		InstanceID: id,
		LeaseID:    lease,
		OwnerID:    owner,
		Generation: gen,
		Readiness:  &readiness,
	})
	if err != nil {
		return Instance{}, err
	}
	h.mu.Lock()
	h.inst = res.Instance.Clone()
	h.mu.Unlock()
	return res.Instance.Clone(), nil
}

// SetLifecycle updates the administrative lifecycle state (e.g. LifecycleDraining,
// LifecycleWithdrawn, or LifecycleActive) of this owned registration.
func (h *RegistrationHandle) SetLifecycle(ctx context.Context, state LifecycleState) (Instance, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return Instance{}, newError(CodeClosed, "registration handle is closed", ErrClosed)
	}
	ns, svc, id := h.inst.Namespace, h.inst.Service, h.inst.InstanceID
	lease := h.lease
	gen := h.gen
	owner := h.inst.OwnerID
	h.mu.Unlock()

	res, err := h.agent.cfg.Catalog.Update(ctx, UpdateRequest{
		Namespace:  ns,
		Service:    svc,
		InstanceID: id,
		LeaseID:    lease,
		OwnerID:    owner,
		Generation: gen,
		Lifecycle:  &state,
	})
	if err != nil {
		return Instance{}, err
	}
	h.mu.Lock()
	h.inst = res.Instance.Clone()
	h.mu.Unlock()
	return res.Instance.Clone(), nil
}

// Drain transitions this owned registration to LifecycleDraining so it becomes
// immediately ineligible for new discovery lookups while in-flight requests finish.
func (h *RegistrationHandle) Drain(ctx context.Context) (Instance, error) {
	return h.SetLifecycle(ctx, LifecycleDraining)
}

// Deregister stops background renewals for this handle and removes the owned
// registration from the catalog using its exact LeaseID, OwnerID, and Generation.
func (h *RegistrationHandle) Deregister(ctx context.Context) error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	cancel := h.cancel
	ns, svc, id := h.inst.Namespace, h.inst.Service, h.inst.InstanceID
	lease := h.lease
	gen := h.gen
	owner := h.inst.OwnerID
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	<-h.done
	h.agent.removeHandle(ns + "/" + svc + "/" + id)

	_, err := h.agent.cfg.Catalog.Deregister(ctx, DeregisterRequest{
		Namespace:  ns,
		Service:    svc,
		InstanceID: id,
		LeaseID:    lease,
		OwnerID:    owner,
		Generation: gen,
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrStaleLease) || errors.Is(err, ErrStaleGeneration) {
		// If another newer generation already replaced this handle, do not fail or touch the replacement!
		return nil
	}
	return err
}

// Agent coordinates one or more owned service registrations, maintaining their leases
// in the background and executing a clean, bounded shutdown.
type Agent struct {
	cfg     AgentConfig
	mu      sync.Mutex
	handles map[string]*RegistrationHandle
	closed  bool
}

// NewAgent constructs an Agent for cfg.
func NewAgent(cfg AgentConfig) (*Agent, error) {
	if cfg.Catalog == nil {
		return nil, newError(CodeInvalidInput, "AgentConfig.Catalog is required", ErrInvalidInput)
	}
	if cfg.OwnerID == "" {
		cfg.OwnerID = "agent-" + randomHex(8)
	}
	return &Agent{
		cfg:     cfg,
		handles: make(map[string]*RegistrationHandle),
	}, nil
}

// OwnerID returns the logical owner identifier used by this Agent.
func (a *Agent) OwnerID() string {
	return a.cfg.OwnerID
}

// Register registers req.Instance under this Agent's ownership and starts a background
// renewal loop for the returned *RegistrationHandle.
func (a *Agent) Register(ctx context.Context, req RegisterRequest) (*RegistrationHandle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, newError(CodeClosed, "agent is closed", ErrClosed)
	}
	a.mu.Unlock()

	if req.OwnerID == "" {
		req.OwnerID = a.cfg.OwnerID
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = "idem-" + randomHex(8)
	}
	res, err := a.cfg.Catalog.Register(ctx, req)
	if err != nil {
		return nil, err
	}

	key := res.Instance.Namespace + "/" + res.Instance.Service + "/" + res.Instance.InstanceID
	hCtx, cancel := context.WithCancel(context.Background())
	h := &RegistrationHandle{
		agent:  a,
		inst:   res.Instance.Clone(),
		lease:  res.LeaseID,
		gen:    res.Generation,
		regID:  res.RegistryID,
		epoch:  res.Epoch,
		cancel: cancel,
		done:   make(chan struct{}),
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		cancel()
		close(h.done)
		_, _ = a.cfg.Catalog.Deregister(ctx, DeregisterRequest{
			Namespace:  res.Instance.Namespace,
			Service:    res.Instance.Service,
			InstanceID: res.Instance.InstanceID,
			LeaseID:    res.LeaseID,
			OwnerID:    req.OwnerID,
			Generation: res.Generation,
		})
		return nil, newError(CodeClosed, "agent closed during registration", ErrClosed)
	}
	if prev, exists := a.handles[key]; exists {
		prev.mu.Lock()
		prev.closed = true
		pCancel := prev.cancel
		prev.mu.Unlock()
		if pCancel != nil {
			pCancel()
		}
	}
	a.handles[key] = h
	a.mu.Unlock()

	go h.renewLoop(hCtx)
	return h, nil
}

func (h *RegistrationHandle) renewLoop(ctx context.Context) {
	defer close(h.done)

	interval := h.agent.cfg.RenewInterval
	if interval <= 0 {
		interval = h.inst.TTL / 3
		if interval < 50*time.Millisecond {
			interval = 50 * time.Millisecond
		}
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.stepRenewOrReconcile(ctx)
		}
	}
}

func (h *RegistrationHandle) stepRenewOrReconcile(ctx context.Context) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	instSnap := h.inst.Clone()
	lease := h.lease
	gen := h.gen
	prevRegID := h.regID
	prevEpoch := h.epoch
	h.mu.Unlock()

	renewRes, err := h.agent.cfg.Catalog.Renew(ctx, RenewRequest{
		Namespace:  instSnap.Namespace,
		Service:    instSnap.Service,
		InstanceID: instSnap.InstanceID,
		LeaseID:    lease,
		OwnerID:    instSnap.OwnerID,
		Generation: gen,
		TTL:        instSnap.TTL,
	})
	if err == nil {
		// Check if authority restarted with a different RegistryID/Epoch
		if (prevRegID != "" && renewRes.RegistryID != "" && renewRes.RegistryID != prevRegID) ||
			(prevEpoch > 0 && renewRes.Epoch > 0 && renewRes.Epoch != prevEpoch) {
			// Authority changed; fall through to re-register
		} else {
			h.mu.Lock()
			if !h.closed {
				h.inst = renewRes.Instance.Clone()
				h.regID = renewRes.RegistryID
				h.epoch = renewRes.Epoch
			}
			h.mu.Unlock()
			return
		}
	}

	if ctx.Err() != nil {
		return
	}

	if h.agent.cfg.OnRenewalError != nil && err != nil {
		safeInvoke(func() { h.agent.cfg.OnRenewalError(instSnap.Namespace, instSnap.Service, instSnap.InstanceID, err) })
	}

	// If another process with a newer generation replaced us, stop renewing our obsolete generation!
	if errors.Is(err, ErrStaleGeneration) || errors.Is(err, ErrOwnershipConflict) {
		h.mu.Lock()
		h.closed = true
		if h.cancel != nil {
			h.cancel()
		}
		h.mu.Unlock()
		return
	}

	// If lease expired or registration was lost due to an authority restart (ErrLeaseExpired, ErrNotFound, ErrStaleLease),
	// re-register with incremented generation while preserving our exact local Readiness, Liveness, and LifecycleState!
	if errors.Is(err, ErrLeaseExpired) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrStaleLease) || errors.Is(err, ErrRegistryRestarted) {
		nextGen := gen + 1
		reReq := RegisterRequest{
			Instance:       instSnap.Clone(),
			TTL:            instSnap.TTL,
			OwnerID:        instSnap.OwnerID,
			Generation:     nextGen,
			IdempotencyKey: fmt.Sprintf("re-%s-%d", instSnap.InstanceID, nextGen),
			ConflictPolicy: ConflictIdempotentOrReplace,
		}
		regRes, regErr := h.agent.cfg.Catalog.Register(ctx, reReq)
		if regErr == nil {
			h.mu.Lock()
			if !h.closed {
				h.inst = regRes.Instance.Clone()
				h.lease = regRes.LeaseID
				h.gen = regRes.Generation
				h.regID = regRes.RegistryID
				h.epoch = regRes.Epoch
			}
			h.mu.Unlock()
			if h.agent.cfg.OnReRegistered != nil {
				cp := regRes.Instance.Clone()
				g := regRes.Generation
				safeInvoke(func() { h.agent.cfg.OnReRegistered(cp, g) })
			}
		}
	}
}

func (a *Agent) removeHandle(key string) {
	a.mu.Lock()
	delete(a.handles, key)
	a.mu.Unlock()
}

// Shutdown stops accepting new registrations, stops all background renewal loops,
// optionally drains owned instances, and deregisters ONLY the registrations owned by this Agent
// within ctx's deadline.
func (a *Agent) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	handles := make([]*RegistrationHandle, 0, len(a.handles))
	for k, h := range a.handles {
		handles = append(handles, h)
		delete(a.handles, k)
	}
	a.mu.Unlock()

	// 1. Stop renewal loops first
	for _, h := range handles {
		h.mu.Lock()
		if h.cancel != nil {
			h.cancel()
		}
		h.mu.Unlock()
	}
	for _, h := range handles {
		select {
		case <-h.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// 2. Optionally transition owned registrations to LifecycleDraining
	if a.cfg.DrainDuration > 0 && len(handles) > 0 {
		for _, h := range handles {
			h.mu.Lock()
			if h.closed {
				h.mu.Unlock()
				continue
			}
			ns, svc, id := h.inst.Namespace, h.inst.Service, h.inst.InstanceID
			lease, gen, owner := h.lease, h.gen, h.inst.OwnerID
			h.mu.Unlock()

			dr := LifecycleDraining
			_, _ = a.cfg.Catalog.Update(ctx, UpdateRequest{
				Namespace:  ns,
				Service:    svc,
				InstanceID: id,
				LeaseID:    lease,
				OwnerID:    owner,
				Generation: gen,
				Lifecycle:  &dr,
			})
		}
		timer := time.NewTimer(a.cfg.DrainDuration)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}

	// 3. Deregister owned registrations if configured
	var firstErr error
	if a.cfg.DeregisterOnShutdown {
		for _, h := range handles {
			h.mu.Lock()
			if h.closed {
				h.mu.Unlock()
				continue
			}
			h.closed = true
			ns, svc, id := h.inst.Namespace, h.inst.Service, h.inst.InstanceID
			lease, gen, owner := h.lease, h.gen, h.inst.OwnerID
			h.mu.Unlock()

			_, err := a.cfg.Catalog.Deregister(ctx, DeregisterRequest{
				Namespace:  ns,
				Service:    svc,
				InstanceID: id,
				LeaseID:    lease,
				OwnerID:    owner,
				Generation: gen,
			})
			if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrStaleLease) && !errors.Is(err, ErrStaleGeneration) && firstErr == nil {
				firstErr = err
			}
		}
	} else {
		for _, h := range handles {
			h.mu.Lock()
			h.closed = true
			h.mu.Unlock()
		}
	}
	return firstErr
}
