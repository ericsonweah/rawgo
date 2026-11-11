package nexosjs

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
)

const (
	HeaderNexosBuild   = "x-nexos-build"
	HeaderNexosRuntime = "x-nexos-runtime"
	HeaderNexosEpoch   = "x-nexos-epoch"
)

var (
	hex64RE = regexp.MustCompile(`^[a-f0-9]{64}$`)
	epochRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,47}$`)
)

// RecoveryGeneration identifies a coherent build + runtime + recovery epoch boundary (R1.49).
type RecoveryGeneration struct {
	BuildID   string `json:"buildId"`
	RuntimeID string `json:"runtimeId"`
	Epoch     string `json:"epoch"`
}

// Key returns the composite generation key "<buildId>:<epoch>:<runtimeId>".
func (g RecoveryGeneration) Key() string {
	return fmt.Sprintf("%s:%s:%s", g.BuildID, g.Epoch, g.RuntimeID)
}

// NormalizeRecoveryGeneration validates and normalizes a RecoveryGeneration.
func NormalizeRecoveryGeneration(g RecoveryGeneration) (RecoveryGeneration, error) {
	buildID := strings.TrimSpace(g.BuildID)
	if !hex64RE.MatchString(buildID) {
		return RecoveryGeneration{}, NewError("NEXOS_BUILD_MISMATCH", "Invalid build identity.", http.StatusConflict, nil)
	}
	runtimeID := strings.TrimSpace(g.RuntimeID)
	if !hex64RE.MatchString(runtimeID) {
		return RecoveryGeneration{}, NewError("NEXOS_RUNTIME_GENERATION_STALE", "Invalid runtime generation.", http.StatusConflict, nil)
	}
	epoch := strings.TrimSpace(g.Epoch)
	if epoch == "" {
		epoch = "r1-49"
	}
	if !epochRE.MatchString(epoch) {
		return RecoveryGeneration{}, NewError("NEXOS_RECOVERY_EPOCH_INVALID", "Invalid recovery epoch.", http.StatusBadRequest, nil)
	}
	return RecoveryGeneration{
		BuildID:   buildID,
		RuntimeID: runtimeID,
		Epoch:     epoch,
	}, nil
}

// RecoveryEvent records an operational generation transition or retirement.
type RecoveryEvent struct {
	Type       string             `json:"type"`
	Generation RecoveryGeneration `json:"generation"`
	Reason     string             `json:"reason"`
	Count      int                `json:"count,omitempty"`
}

// RecoveryAdmissionOptions configures how a request is evaluated against the active recovery boundary.
type RecoveryAdmissionOptions struct {
	Operation          string
	BootstrapProtected bool
	Method             string
	Accept             string
}

// ClientRecoveryBoundary enforces the R1.49 epoch-fenced client/server operational recovery boundary.
// When an operational rollback or snapshot restore advances the recovery epoch, prior generations are
// synchronously retired, generation-owned resources are closed in LIFO order, and stale client requests
// fail closed with 409 Conflict instead of merging stale state or replaying unresolved mutations.
type ClientRecoveryBoundary struct {
	mu       sync.RWMutex
	active   RecoveryGeneration
	retired  map[string]bool
	cleanups map[string][]func(reason string)
	events   []RecoveryEvent
}

// NewClientRecoveryBoundary creates a new ClientRecoveryBoundary initialized with the given generation.
func NewClientRecoveryBoundary(initial RecoveryGeneration) (*ClientRecoveryBoundary, error) {
	if initial.RuntimeID == "" && initial.BuildID != "" {
		initial.RuntimeID = SHA256Hex("runtime:" + initial.BuildID + ":" + initial.Epoch)
	}
	norm, err := NormalizeRecoveryGeneration(initial)
	if err != nil {
		return nil, err
	}
	b := &ClientRecoveryBoundary{
		active:   norm,
		retired:  make(map[string]bool),
		cleanups: make(map[string][]func(reason string)),
		events: []RecoveryEvent{
			{Type: "initialized", Generation: norm, Reason: "bootstrap"},
		},
	}
	return b, nil
}

// Current returns the currently active RecoveryGeneration.
func (b *ClientRecoveryBoundary) Current() RecoveryGeneration {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.active
}

// CurrentGeneration is an alias for Current returning the active RecoveryGeneration.
func (b *ClientRecoveryBoundary) CurrentGeneration() RecoveryGeneration {
	return b.Current()
}

// Headers returns the canonical x-nexos-build, x-nexos-runtime, and x-nexos-epoch headers for the active generation.
func (b *ClientRecoveryBoundary) Headers() map[string]string {
	cur := b.Current()
	return map[string]string{
		HeaderNexosBuild:   cur.BuildID,
		HeaderNexosRuntime: cur.RuntimeID,
		HeaderNexosEpoch:   cur.Epoch,
	}
}

// StampHeaders writes the active recovery generation headers onto w.
func (b *ClientRecoveryBoundary) StampHeaders(w http.ResponseWriter) {
	cur := b.Current()
	w.Header().Set(HeaderNexosBuild, cur.BuildID)
	w.Header().Set(HeaderNexosRuntime, cur.RuntimeID)
	w.Header().Set(HeaderNexosEpoch, cur.Epoch)
}

// Admit checks whether an incoming HTTP request satisfies the active recovery boundary.
// Full-document HTML GET requests without recovery headers are allowed as initial browser bootstraps
// when BootstrapProtected is true; any request carrying partial, malformed, or stale generation headers
// fails closed immediately.
func (b *ClientRecoveryBoundary) Admit(r *http.Request, opts RecoveryAdmissionOptions) (RecoveryGeneration, error) {
	b.mu.RLock()
	active := b.active
	b.mu.RUnlock()

	for _, h := range []string{HeaderNexosBuild, HeaderNexosRuntime, HeaderNexosEpoch} {
		if len(r.Header.Values(h)) > 1 {
			return RecoveryGeneration{}, NewError("NEXOS_DUPLICATE_SECURITY_HEADER", fmt.Sprintf("Duplicate '%s' header is forbidden.", h), http.StatusBadRequest, map[string]any{"header": h})
		}
	}

	buildVal := strings.TrimSpace(r.Header.Get(HeaderNexosBuild))
	runtimeVal := strings.TrimSpace(r.Header.Get(HeaderNexosRuntime))
	epochVal := strings.TrimSpace(r.Header.Get(HeaderNexosEpoch))

	method := opts.Method
	if method == "" && r != nil {
		method = r.Method
	}
	accept := opts.Accept
	if accept == "" && r != nil {
		accept = r.Header.Get("Accept")
	}

	nonePresent := buildVal == "" && runtimeVal == "" && epochVal == ""
	if nonePresent && opts.BootstrapProtected && (method == http.MethodGet || method == http.MethodHead) && isDocumentBootstrapAccept(accept) {
		return active, nil
	}

	if buildVal == "" {
		return RecoveryGeneration{}, NewError("NEXOS_BUILD_HEADER_REQUIRED", "Missing x-nexos-build header.", http.StatusConflict, nil)
	}
	if !hex64RE.MatchString(buildVal) || buildVal != active.BuildID {
		return RecoveryGeneration{}, NewError("NEXOS_BUILD_MISMATCH", "Client build differs from active generation.", http.StatusConflict, map[string]any{
			"expectedBuildId": active.BuildID,
			"actualBuildId":   buildVal,
		})
	}

	if epochVal == "" {
		return RecoveryGeneration{}, NewError("NEXOS_RECOVERY_EPOCH_REQUIRED", "Missing x-nexos-epoch header.", http.StatusConflict, nil)
	}
	if !epochRE.MatchString(epochVal) {
		return RecoveryGeneration{}, NewError("NEXOS_RECOVERY_EPOCH_INVALID", "Invalid x-nexos-epoch header.", http.StatusBadRequest, nil)
	}
	if epochVal != active.Epoch {
		return RecoveryGeneration{}, NewError("NEXOS_RECOVERY_EPOCH_MISMATCH", "Client recovery epoch is stale.", http.StatusConflict, map[string]any{
			"expectedEpoch": active.Epoch,
			"actualEpoch":   epochVal,
		})
	}

	if runtimeVal == "" {
		return RecoveryGeneration{}, NewError("NEXOS_RUNTIME_GENERATION_REQUIRED", "Missing x-nexos-runtime header.", http.StatusConflict, nil)
	}
	if !hex64RE.MatchString(runtimeVal) || runtimeVal != active.RuntimeID {
		return RecoveryGeneration{}, NewError("NEXOS_RUNTIME_GENERATION_STALE", "Client runtime generation is stale.", http.StatusConflict, map[string]any{
			"expectedRuntimeId": active.RuntimeID,
			"actualRuntimeId":   runtimeVal,
		})
	}

	return active, nil
}

func isDocumentBootstrapAccept(accept string) bool {
	lower := strings.ToLower(strings.TrimSpace(accept))
	if strings.Contains(lower, "application/vnd.nexos.page+json") ||
		strings.Contains(lower, "application/vnd.nexos.loading+json") ||
		strings.Contains(lower, "application/json") {
		return false
	}
	return lower == "" || strings.Contains(lower, "text/html") || strings.Contains(lower, "*/*")
}

// Own registers a cleanup callback tied to the active generation (or expected generation).
// When the generation is retired, cleanups execute in LIFO order.
func (b *ClientRecoveryBoundary) Own(cleanup func(reason string)) error {
	if cleanup == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	key := b.active.Key()
	if b.retired[key] {
		return NewError("NEXOS_RUNTIME_GENERATION_RETIRED", "Cannot register resource on a retired generation.", http.StatusConflict, nil)
	}
	b.cleanups[key] = append(b.cleanups[key], cleanup)
	return nil
}

// AdvanceEpoch atomically retires the current generation, executes all generation-owned cleanups in LIFO order,
// and activates the new recovery epoch and runtime generation.
func (b *ClientRecoveryBoundary) AdvanceEpoch(newEpoch, newRuntimeID, reason string) (RecoveryGeneration, int, error) {
	b.mu.Lock()
	prev := b.active
	if newRuntimeID == "" {
		newRuntimeID = SHA256Hex(fmt.Sprintf("runtime:%s:%s:%d", prev.BuildID, newEpoch, len(b.events)+1))
	}
	next, err := NormalizeRecoveryGeneration(RecoveryGeneration{
		BuildID:   prev.BuildID,
		RuntimeID: newRuntimeID,
		Epoch:     newEpoch,
	})
	if err != nil {
		b.mu.Unlock()
		return RecoveryGeneration{}, 0, err
	}
	prevKey := prev.Key()
	nextKey := next.Key()
	if b.retired[nextKey] {
		b.mu.Unlock()
		return RecoveryGeneration{}, 0, NewError("NEXOS_RUNTIME_GENERATION_RETIRED", "Cannot adopt a retired recovery generation.", http.StatusConflict, nil)
	}

	var toRun []func(reason string)
	if prevKey != nextKey {
		b.retired[prevKey] = true
		toRun = b.cleanups[prevKey]
		delete(b.cleanups, prevKey)
	}
	b.active = next
	if reason == "" {
		reason = "epoch-advance"
	}
	b.recordEventLocked("retired", prev, reason, len(toRun))
	b.recordEventLocked("adopted", next, reason, 0)
	b.mu.Unlock()

	for i := len(toRun) - 1; i >= 0; i-- {
		func(fn func(string)) {
			defer func() { _ = recover() }()
			fn(reason)
		}(toRun[i])
	}
	return next, len(toRun), nil
}

// Snapshot returns an immutable diagnostic snapshot of the recovery boundary.
func (b *ClientRecoveryBoundary) Snapshot() map[string]any {
	b.mu.RLock()
	defer b.mu.RUnlock()
	events := make([]RecoveryEvent, len(b.events))
	copy(events, b.events)
	return map[string]any{
		"active":       b.active,
		"retiredCount": len(b.retired),
		"ownedCount":   len(b.cleanups[b.active.Key()]),
		"events":       events,
	}
}

func (b *ClientRecoveryBoundary) recordEventLocked(typ string, gen RecoveryGeneration, reason string, count int) {
	b.events = append(b.events, RecoveryEvent{
		Type:       typ,
		Generation: gen,
		Reason:     reason,
		Count:      count,
	})
	if len(b.events) > 64 {
		b.events = b.events[len(b.events)-64:]
	}
}
