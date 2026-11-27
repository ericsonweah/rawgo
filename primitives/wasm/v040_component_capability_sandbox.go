package wasm

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Canonical WIT-style capability identifiers enforced by ComponentCapabilityHost.
const (
	CapWASIClocksMonotonic = "wasi:clocks/monotonic-clock"
	CapWASIFSPreopenRO     = "wasi:filesystem/preopens-ro"
	CapWASIFSPreopenRW     = "wasi:filesystem/preopens-rw"
	CapWitHTTPHeadersRW    = "rawgo:http/headers-rw"
	CapWitKVRead           = "rawgo:kv/read"
	CapWitNetOutbound      = "rawgo:net/outbound"
)

// ErrWitHostcallDenied is returned when a guest component invokes a WIT hostcall outside its capability allowlist.
var ErrWitHostcallDenied = fmt.Errorf("%w: wit capability not granted", ErrCapabilityDenied)

// WitCapabilitySpec configures a capability-attenuated WebAssembly component sandbox.
type WitCapabilitySpec struct {
	SandboxID            string   `json:"sandbox_id"`
	Name                 string   `json:"name"`
	Preset               string   `json:"preset"` // "wit_header_guard", "wit_kv_rate_gate", "wit_unauthorized_net", "infinite_loop"
	WasmBytes            []byte   `json:"wasm_bytes,omitempty"`
	AllowedCapabilities  []string `json:"allowed_capabilities"`
	GuestRoot            string   `json:"guest_root"`
	MaxFuel              uint64   `json:"max_fuel"`
	MaxMemoryPages       uint32   `json:"max_memory_pages"`
	DeterministicRestore bool     `json:"deterministic_restore"`
}

// ComponentInvocationInput passes request metadata and optional filesystem probe paths to a component call.
type ComponentInvocationInput struct {
	RequestPath   string `json:"request_path"`
	HeaderToken   string `json:"header_token,omitempty"`
	ProbeFSPath   string `json:"probe_fs_path,omitempty"`
	ProbeFSWrite  bool   `json:"probe_fs_write,omitempty"`
}

// ComponentInvocationReceipt records deterministic execution, fuel usage, WIT hostcall checks, and snapshot reset proof.
type ComponentInvocationReceipt struct {
	ReceiptID            string    `json:"receipt_id"`
	SandboxID            string    `json:"sandbox_id"`
	Preset               string    `json:"preset"`
	Verdict              string    `json:"verdict"` // "allowed", "denied_capability", "denied_fs_escape", "trapped_fuel", "rejected_http"
	HTTPStatus           int       `json:"http_status"`
	FuelUsed             uint64    `json:"fuel_used"`
	FuelRemaining        uint64    `json:"fuel_remaining"`
	HostcallsInvoked     []string  `json:"hostcalls_invoked,omitempty"`
	DeniedCapability     string    `json:"denied_capability,omitempty"`
	WASIPathErrno        uint16    `json:"wasi_path_errno,omitempty"`
	GlobalCounterAfter   uint64    `json:"global_counter_after"`
	SnapshotRestored     bool      `json:"snapshot_restored"`
	BaselineSnapshotSHA  string    `json:"baseline_snapshot_sha256"`
	PostRestoreSHA       string    `json:"post_restore_sha256,omitempty"`
	Reason               string    `json:"reason"`
	ExecutedAt           time.Time `json:"executed_at"`
}

// ComponentSandboxSummary reports live module digest, golden snapshot digest, WIT capabilities, and counters.
type ComponentSandboxSummary struct {
	SandboxID             string                       `json:"sandbox_id"`
	Name                  string                       `json:"name"`
	Preset                string                       `json:"preset"`
	ModuleSHA256          string                       `json:"module_sha256"`
	BaselineSnapshotSHA   string                       `json:"baseline_snapshot_sha256"`
	SnapshotBytes         int                          `json:"snapshot_bytes"`
	AllowedCapabilities   []string                     `json:"allowed_capabilities"`
	GuestRoot             string                       `json:"guest_root"`
	MaxFuel               uint64                       `json:"max_fuel"`
	MaxMemoryPages        uint32                       `json:"max_memory_pages"`
	DeterministicRestore  bool                         `json:"deterministic_restore"`
	TotalInvocations      int64                        `json:"total_invocations"`
	AllowedInvocations    int64                        `json:"allowed_invocations"`
	CapabilityDenials     int64                        `json:"capability_denials"`
	FilesystemDenials     int64                        `json:"filesystem_denials"`
	FuelExhaustions       int64                        `json:"fuel_exhaustions"`
	SnapshotRestores      int64                        `json:"snapshot_restores"`
	LastFuelUsed          uint64                       `json:"last_fuel_used"`
	RecentReceipts        []ComponentInvocationReceipt `json:"recent_receipts,omitempty"`
	UpdatedAt             time.Time                    `json:"updated_at"`
}

// BuildPresetComponentModule compiles a validated WebAssembly 1.0 module exercising WIT host imports,
// linear memory, and a mutable global invocation counter (global 0) so deterministic snapshot resets are verifiable.
func BuildPresetComponentModule(preset string) ([]byte, error) {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "infinite_loop" {
		return BuildPresetEdgeWasmModule("infinite_loop")
	}

	b := NewModuleBuilder().WithMemory(1, 4)
	b.AddGlobal(ValI32, true, 0) // global[0]: mutable per-instance call counter

	switch p {
	case "", "wit_header_guard":
		// Import 0: rawgo_wit.header_allow(ptr: i32, len: i32) -> i32 (returns 1=allow, 0=deny)
		impIdx := b.AddImport("rawgo_wit", "header_allow", []ValType{ValI32, ValI32}, []ValType{ValI32})
		var code bytes.Buffer
		// global[0] = global[0] + 1
		code.WriteByte(OpGlobalGet)
		code.Write(EncodeULEB128(0))
		code.Write(I32Const(1))
		code.WriteByte(OpI32Add)
		code.WriteByte(OpGlobalSet)
		code.Write(EncodeULEB128(0))
		// call header_allow(local 0, local 1)
		code.WriteByte(OpLocalGet)
		code.Write(EncodeULEB128(0))
		code.WriteByte(OpLocalGet)
		code.Write(EncodeULEB128(1))
		code.WriteByte(OpCall)
		code.Write(EncodeULEB128(impIdx))
		code.WriteByte(OpIf)
		code.WriteByte(byte(ValI32))
		code.Write(I32Const(200))
		code.WriteByte(OpElse)
		code.Write(I32Const(403))
		code.WriteByte(OpEnd)
		code.WriteByte(OpEnd)
		b.AddFunction("handle_component", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, code.Bytes())

	case "wit_kv_rate_gate":
		// Import 0: wasi_clocks.monotonic_ms() -> i64
		clkIdx := b.AddImport("wasi_clocks", "monotonic_ms", nil, []ValType{ValI64})
		// Import 1: rawgo_wit.kv_quota_ok(ptr: i32, len: i32) -> i32
		kvIdx := b.AddImport("rawgo_wit", "kv_quota_ok", []ValType{ValI32, ValI32}, []ValType{ValI32})
		var code bytes.Buffer
		// global[0]++
		code.WriteByte(OpGlobalGet)
		code.Write(EncodeULEB128(0))
		code.Write(I32Const(1))
		code.WriteByte(OpI32Add)
		code.WriteByte(OpGlobalSet)
		code.Write(EncodeULEB128(0))
		// drop(monotonic_ms())
		code.WriteByte(OpCall)
		code.Write(EncodeULEB128(clkIdx))
		code.WriteByte(OpDrop)
		// kv_quota_ok(ptr, len)
		code.WriteByte(OpLocalGet)
		code.Write(EncodeULEB128(0))
		code.WriteByte(OpLocalGet)
		code.Write(EncodeULEB128(1))
		code.WriteByte(OpCall)
		code.Write(EncodeULEB128(kvIdx))
		code.WriteByte(OpIf)
		code.WriteByte(byte(ValI32))
		code.Write(I32Const(200))
		code.WriteByte(OpElse)
		code.Write(I32Const(429))
		code.WriteByte(OpEnd)
		code.WriteByte(OpEnd)
		b.AddFunction("handle_component", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, code.Bytes())

	case "wit_unauthorized_net":
		// Import 0: rawgo_wit.net_dial(port: i32) -> i32 (requires CapWitNetOutbound)
		netIdx := b.AddImport("rawgo_wit", "net_dial", []ValType{ValI32}, []ValType{ValI32})
		var code bytes.Buffer
		code.Write(I32Const(443))
		code.WriteByte(OpCall)
		code.Write(EncodeULEB128(netIdx))
		code.WriteByte(OpEnd)
		b.AddFunction("handle_component", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, code.Bytes())

	default:
		return nil, fmt.Errorf("wasm: unknown component preset %q", preset)
	}
	return b.Build(), nil
}

type componentSandboxSlot struct {
	spec          WitCapabilitySpec
	capSet        map[string]bool
	mod           *Module
	inst          *Instance
	goldenSnap    *InstanceSnapshot
	goldenSHA     string
	wasiFS        *WASICapabilityTable
	invokedNow    []string
	deniedCapNow  string
	summary       ComponentSandboxSummary
}

// ComponentCapabilityHost executes capability-attenuated WebAssembly components with WASI virtual descriptor
// confinement, instruction fuel metering, and SHA-256 verified deterministic memory snapshot restoration.
type ComponentCapabilityHost struct {
	mu    sync.Mutex
	slots map[string]*componentSandboxSlot
}

// NewComponentCapabilityHost creates an empty multi-tenant Wasm component capability host.
func NewComponentCapabilityHost() *ComponentCapabilityHost {
	return &ComponentCapabilityHost{
		slots: make(map[string]*componentSandboxSlot),
	}
}

func normalizeWitCapabilities(caps []string) ([]string, map[string]bool) {
	set := make(map[string]bool)
	for _, raw := range caps {
		c := strings.ToLower(strings.TrimSpace(raw))
		if c != "" {
			set[c] = true
		}
	}
	if len(set) == 0 {
		for _, def := range []string{CapWASIClocksMonotonic, CapWASIFSPreopenRO, CapWitHTTPHeadersRW, CapWitKVRead} {
			set[def] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, set
}

// DeploySandbox compiles, validates, instantiates, and snapshots a capability-attenuated Wasm component.
func (h *ComponentCapabilityHost) DeploySandbox(spec WitCapabilitySpec) (ComponentSandboxSummary, error) {
	sID := strings.TrimSpace(spec.SandboxID)
	if sID == "" {
		return ComponentSandboxSummary{}, errors.New("wasm: sandbox_id required")
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "wit_header_guard"
	}
	spec.Preset = preset

	wasmBytes := spec.WasmBytes
	if len(wasmBytes) == 0 {
		built, err := BuildPresetComponentModule(preset)
		if err != nil {
			return ComponentSandboxSummary{}, err
		}
		wasmBytes = built
	}
	mod, err := ParseAndValidateModule(wasmBytes)
	if err != nil {
		return ComponentSandboxSummary{}, err
	}

	capsList, capSet := normalizeWitCapabilities(spec.AllowedCapabilities)
	spec.AllowedCapabilities = capsList
	if spec.MaxFuel == 0 {
		spec.MaxFuel = 25_000
	}
	if spec.MaxMemoryPages == 0 {
		spec.MaxMemoryPages = 4
	}
	guestRoot := strings.TrimSpace(spec.GuestRoot)
	if guestRoot == "" {
		guestRoot = "/sandbox/tenant"
	}
	spec.GuestRoot = guestRoot

	readOnly := !capSet[CapWASIFSPreopenRW]
	wasiFS := NewWASICapabilityTable(guestRoot, readOnly)
	// Seed a safe virtual config file inside guestRoot
	rwSeed := NewWASICapabilityTable(guestRoot, false)
	_ = rwSeed.WriteVirtualFile(3, "policy.json", []byte(`{"allow":true}`))
	wasiFS.files = rwSeed.files

	slot := &componentSandboxSlot{
		spec:   spec,
		capSet: capSet,
		mod:    mod,
		wasiFS: wasiFS,
	}

	cfg := SandboxConfig{
		MaxFuel:        spec.MaxFuel,
		MaxMemoryPages: spec.MaxMemoryPages,
		AllowLog:       true,
		CustomImports: map[string]map[string]HostFunc{
			"rawgo_wit": {
				"header_allow": func(_ context.Context, inst *Instance, args []uint64) ([]uint64, error) {
					slot.invokedNow = append(slot.invokedNow, CapWitHTTPHeadersRW)
					if !slot.capSet[CapWitHTTPHeadersRW] {
						slot.deniedCapNow = CapWitHTTPHeadersRW
						return nil, fmt.Errorf("%w: %s", ErrWitHostcallDenied, CapWitHTTPHeadersRW)
					}
					if len(args) >= 2 && args[1] > 0 {
						buf, rErr := inst.ReadMemory(uint32(args[0]), uint32(args[1]))
						if rErr != nil {
							return nil, rErr
						}
						if bytes.Contains(buf, []byte("block")) {
							return []uint64{0}, nil
						}
					}
					return []uint64{1}, nil
				},
				"kv_quota_ok": func(_ context.Context, _ *Instance, _ []uint64) ([]uint64, error) {
					slot.invokedNow = append(slot.invokedNow, CapWitKVRead)
					if !slot.capSet[CapWitKVRead] {
						slot.deniedCapNow = CapWitKVRead
						return nil, fmt.Errorf("%w: %s", ErrWitHostcallDenied, CapWitKVRead)
					}
					return []uint64{1}, nil
				},
				"net_dial": func(_ context.Context, _ *Instance, _ []uint64) ([]uint64, error) {
					slot.invokedNow = append(slot.invokedNow, CapWitNetOutbound)
					if !slot.capSet[CapWitNetOutbound] {
						slot.deniedCapNow = CapWitNetOutbound
						return nil, fmt.Errorf("%w: %s", ErrWitHostcallDenied, CapWitNetOutbound)
					}
					return []uint64{200}, nil
				},
			},
			"wasi_clocks": {
				"monotonic_ms": func(_ context.Context, _ *Instance, _ []uint64) ([]uint64, error) {
					slot.invokedNow = append(slot.invokedNow, CapWASIClocksMonotonic)
					if !slot.capSet[CapWASIClocksMonotonic] {
						slot.deniedCapNow = CapWASIClocksMonotonic
						return nil, fmt.Errorf("%w: %s", ErrWitHostcallDenied, CapWASIClocksMonotonic)
					}
					return []uint64{uint64(time.Now().UTC().UnixMilli())}, nil
				},
			},
		},
	}

	inst, err := Instantiate(mod, cfg)
	if err != nil {
		return ComponentSandboxSummary{}, err
	}
	snap, err := inst.CaptureSnapshot()
	if err != nil {
		return ComponentSandboxSummary{}, err
	}
	snapHex := hex.EncodeToString(snap.Digest[:])
	slot.inst = inst
	slot.goldenSnap = snap
	slot.goldenSHA = snapHex

	name := strings.TrimSpace(spec.Name)
	if name == "" {
		name = "wit-" + sID
	}
	slot.summary = ComponentSandboxSummary{
		SandboxID:            sID,
		Name:                 name,
		Preset:               preset,
		ModuleSHA256:         mod.SHA256,
		BaselineSnapshotSHA:  snapHex,
		SnapshotBytes:        len(snap.Memory),
		AllowedCapabilities:  capsList,
		GuestRoot:            guestRoot,
		MaxFuel:              spec.MaxFuel,
		MaxMemoryPages:       spec.MaxMemoryPages,
		DeterministicRestore: spec.DeterministicRestore,
		UpdatedAt:            time.Now().UTC(),
	}

	h.mu.Lock()
	if prev, exists := h.slots[sID]; exists {
		slot.summary.TotalInvocations = prev.summary.TotalInvocations
		slot.summary.AllowedInvocations = prev.summary.AllowedInvocations
		slot.summary.CapabilityDenials = prev.summary.CapabilityDenials
		slot.summary.FilesystemDenials = prev.summary.FilesystemDenials
		slot.summary.FuelExhaustions = prev.summary.FuelExhaustions
		slot.summary.SnapshotRestores = prev.summary.SnapshotRestores
		slot.summary.RecentReceipts = prev.summary.RecentReceipts
	}
	h.slots[sID] = slot
	out := slot.summary
	h.mu.Unlock()
	return out, nil
}

// InvokeComponent executes an isolated component invocation, enforcing WASI path capabilities, WIT hostcall
// allowlists, deterministic fuel limits, and optional post-call SHA-256 golden snapshot restoration.
func (h *ComponentCapabilityHost) InvokeComponent(ctx context.Context, sandboxID string, in ComponentInvocationInput) (ComponentInvocationReceipt, ComponentSandboxSummary, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	slot, ok := h.slots[strings.TrimSpace(sandboxID)]
	if !ok {
		return ComponentInvocationReceipt{}, ComponentSandboxSummary{}, ErrPluginNotFound
	}

	slot.invokedNow = slot.invokedNow[:0]
	slot.deniedCapNow = ""
	slot.summary.TotalInvocations++
	now := time.Now().UTC()
	rcID := fmt.Sprintf("wrc_%d_%d", now.UnixMilli(), slot.summary.TotalInvocations)

	// 1. Check optional WASI capability descriptor filesystem probe first
	if probe := strings.TrimSpace(in.ProbeFSPath); probe != "" {
		reqCap := CapWASIFSPreopenRO
		if in.ProbeFSWrite {
			reqCap = CapWASIFSPreopenRW
		}
		slot.invokedNow = append(slot.invokedNow, reqCap)
		if !slot.capSet[reqCap] {
			slot.summary.CapabilityDenials++
			rc := ComponentInvocationReceipt{
				ReceiptID:           rcID,
				SandboxID:           slot.spec.SandboxID,
				Preset:              slot.spec.Preset,
				Verdict:             "denied_capability",
				HTTPStatus:          403,
				HostcallsInvoked:    slices.Clone(slot.invokedNow),
				DeniedCapability:    reqCap,
				BaselineSnapshotSHA: slot.goldenSHA,
				Reason:              fmt.Sprintf("WIT filesystem capability %s is not granted", reqCap),
				ExecutedAt:          now,
			}
			appendComponentReceipt(&slot.summary, rc)
			return rc, slot.summary, nil
		}
		if _, errno := slot.wasiFS.ValidateSandboxPath(3, probe, in.ProbeFSWrite); errno != 0 {
			slot.summary.FilesystemDenials++
			rc := ComponentInvocationReceipt{
				ReceiptID:           rcID,
				SandboxID:           slot.spec.SandboxID,
				Preset:              slot.spec.Preset,
				Verdict:             "denied_fs_escape",
				HTTPStatus:          403,
				HostcallsInvoked:    slices.Clone(slot.invokedNow),
				WASIPathErrno:       errno,
				BaselineSnapshotSHA: slot.goldenSHA,
				Reason:              fmt.Sprintf("WASI preopen FD 3 blocked path %q with errno %d (ENOTCAPABLE)", probe, errno),
				ExecutedAt:          now,
			}
			appendComponentReceipt(&slot.summary, rc)
			return rc, slot.summary, nil
		}
	}

	// 2. Write input payload into linear memory at offset 64 and invoke exported entrypoint
	payload := []byte(strings.TrimSpace(in.RequestPath) + "|" + strings.TrimSpace(in.HeaderToken))
	const inputPtr uint32 = 64
	_ = slot.inst.WriteMemory(inputPtr, payload)
	slot.inst.fuelUsed = 0

	entry := "handle_component"
	if slot.spec.Preset == "infinite_loop" {
		entry = "handle"
	}
	res, execErr := slot.inst.Call(ctx, entry, uint64(inputPtr), uint64(len(payload)))
	fuelUsed := res.FuelConsumed
	if fuelUsed == 0 {
		fuelUsed = slot.inst.fuelUsed
	}
	fuelRem := uint64(0)
	if slot.spec.MaxFuel > fuelUsed {
		fuelRem = slot.spec.MaxFuel - fuelUsed
	}
	slot.summary.LastFuelUsed = fuelUsed

	var globalCounter uint64
	if len(slot.inst.globals) > 0 {
		globalCounter = slot.inst.globals[0]
	}

	var (
		restored       bool
		postRestoreSHA string
	)
	if slot.spec.DeterministicRestore && slot.goldenSnap != nil {
		if rErr := slot.inst.RestoreSnapshot(slot.goldenSnap); rErr == nil {
			restored = true
			slot.summary.SnapshotRestores++
			if afterSnap, cErr := slot.inst.CaptureSnapshot(); cErr == nil {
				postRestoreSHA = hex.EncodeToString(afterSnap.Digest[:])
			}
		}
	}

	rc := ComponentInvocationReceipt{
		ReceiptID:           rcID,
		SandboxID:           slot.spec.SandboxID,
		Preset:              slot.spec.Preset,
		FuelUsed:            fuelUsed,
		FuelRemaining:       fuelRem,
		HostcallsInvoked:    slices.Clone(slot.invokedNow),
		GlobalCounterAfter:  globalCounter,
		SnapshotRestored:    restored,
		BaselineSnapshotSHA: slot.goldenSHA,
		PostRestoreSHA:      postRestoreSHA,
		ExecutedAt:          now,
	}

	switch {
	case errors.Is(execErr, ErrCapabilityDenied):
		slot.summary.CapabilityDenials++
		rc.Verdict = "denied_capability"
		rc.HTTPStatus = 403
		rc.DeniedCapability = slot.deniedCapNow
		rc.Reason = fmt.Sprintf("WIT capability host denied ungranted import %s", slot.deniedCapNow)
	case errors.Is(execErr, ErrFuelExhausted):
		slot.summary.FuelExhaustions++
		rc.Verdict = "trapped_fuel"
		rc.HTTPStatus = 504
		rc.Reason = fmt.Sprintf("Deterministic instruction fuel budget exhausted (%d / %d fuel)", fuelUsed, slot.spec.MaxFuel)
	case execErr != nil:
		rc.Verdict = "rejected_http"
		rc.HTTPStatus = 500
		rc.Reason = execErr.Error()
	default:
		code := 200
		if len(res.Results) > 0 && res.Results[0] > 0 {
			code = int(res.Results[0])
		}
		rc.HTTPStatus = code
		if code >= 400 {
			rc.Verdict = "rejected_http"
			rc.Reason = fmt.Sprintf("Component returned HTTP gate status %d", code)
		} else {
			slot.summary.AllowedInvocations++
			rc.Verdict = "allowed"
			rc.Reason = fmt.Sprintf("Component allowed request in %d fuel (snapshot_restored=%t)", fuelUsed, restored)
		}
	}

	appendComponentReceipt(&slot.summary, rc)
	return rc, slot.summary, nil
}

func appendComponentReceipt(sum *ComponentSandboxSummary, rc ComponentInvocationReceipt) {
	sum.UpdatedAt = rc.ExecutedAt
	sum.RecentReceipts = append([]ComponentInvocationReceipt{rc}, sum.RecentReceipts...)
	if len(sum.RecentReceipts) > 10 {
		sum.RecentReceipts = sum.RecentReceipts[:10]
	}
}

// Summary returns the latest ComponentSandboxSummary for sandboxID.
func (h *ComponentCapabilityHost) Summary(sandboxID string) (ComponentSandboxSummary, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	slot, ok := h.slots[strings.TrimSpace(sandboxID)]
	if !ok {
		return ComponentSandboxSummary{}, false
	}
	return slot.summary, true
}
