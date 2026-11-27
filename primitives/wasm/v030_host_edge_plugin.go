package wasm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// BuildPresetEdgeWasmModule compiles a deterministic WebAssembly 1.0 MVP binary module (`\x00asm\x01\x00\x00\x00`)
// for common edge middleware filters so operators and tests can deploy fuel-metered Wasm hooks without external toolchains:
//   - "header_stamp": exports `handle(ptr, len) -> i32(0)` (allow + stamp configured headers)
//   - "deny_403": exports `handle(ptr, len) -> i32(403)` (immediate HTTP 403 block)
//   - "canary_redirect": exports `handle(ptr, len) -> i32(307)` (HTTP 307 temporary redirect)
//   - "require_gate_header": exports `handle(ptr, len) -> i32` returning 0 when memory[ptr] == '1', else 403
//   - "infinite_loop": exports `handle(ptr, len) -> i32` spinning in `loop br 0 end` to test deterministic fuel exhaustion
func BuildPresetEdgeWasmModule(preset string) ([]byte, error) {
	b := NewModuleBuilder().WithMemory(1, 4)
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "", "header_stamp":
		var code bytes.Buffer
		code.Write(I32Const(0))
		code.WriteByte(OpEnd)
		b.AddFunction("handle", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, code.Bytes())
	case "deny_403":
		var code bytes.Buffer
		code.Write(I32Const(403))
		code.WriteByte(OpEnd)
		b.AddFunction("handle", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, code.Bytes())
	case "canary_redirect":
		var code bytes.Buffer
		code.Write(I32Const(307))
		code.WriteByte(OpEnd)
		b.AddFunction("handle", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, code.Bytes())
	case "require_gate_header":
		// If len > 0 && mem[ptr] == '1' (49), return 0; else return 403.
		var code bytes.Buffer
		code.WriteByte(OpLocalGet)
		code.Write(EncodeULEB128(1)) // len
		code.Write(I32Const(0))
		code.WriteByte(OpI32GtU)
		code.WriteByte(OpIf)
		code.WriteByte(byte(ValI32))
		// load8_u mem[ptr]
		code.WriteByte(OpLocalGet)
		code.Write(EncodeULEB128(0)) // ptr
		code.WriteByte(OpI32Load8U)
		code.Write(EncodeULEB128(0)) // align
		code.Write(EncodeULEB128(0)) // offset
		code.Write(I32Const(49))     // ASCII '1'
		code.WriteByte(OpI32Eq)
		code.WriteByte(OpIf)
		code.WriteByte(byte(ValI32))
		code.Write(I32Const(0))
		code.WriteByte(OpElse)
		code.Write(I32Const(403))
		code.WriteByte(OpEnd)
		code.WriteByte(OpElse)
		code.Write(I32Const(403))
		code.WriteByte(OpEnd)
		code.WriteByte(OpEnd)
		b.AddFunction("handle", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, code.Bytes())
	case "infinite_loop":
		var code bytes.Buffer
		code.WriteByte(OpLoop)
		code.WriteByte(0x40) // empty block type
		code.WriteByte(OpBr)
		code.Write(EncodeULEB128(0))
		code.WriteByte(OpEnd)
		code.Write(I32Const(0))
		code.WriteByte(OpEnd)
		b.AddFunction("handle", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, code.Bytes())
	default:
		return nil, fmt.Errorf("wasm: unknown preset %q", preset)
	}
	return b.Build(), nil
}

// HostWasmPluginPolicy configures a fuel-metered WebAssembly edge HTTP plugin on a host.
type HostWasmPluginPolicy struct {
	Host             string            `json:"host"`
	Enabled          bool              `json:"enabled"`
	PluginName       string            `json:"plugin_name"`
	Preset           string            `json:"preset,omitempty"`
	WasmBytes        []byte            `json:"wasm_bytes,omitempty"`
	Entrypoint       string            `json:"entrypoint,omitempty"`
	MaxFuel          uint64            `json:"max_fuel"`
	MaxMemoryPages   uint32            `json:"max_memory_pages"`
	FailOpen         bool              `json:"fail_open"`
	GateHeaderName   string            `json:"gate_header_name,omitempty"`
	GateHeaderValue  string            `json:"gate_header_value,omitempty"`
	ResponseHeaders  map[string]string `json:"response_headers,omitempty"`
	RedirectLocation string            `json:"redirect_location,omitempty"`
}

// HostWasmPluginMetrics reports fuel-metered invocation, decision, and trap counters for a host Wasm plugin.
type HostWasmPluginMetrics struct {
	Host               string `json:"host"`
	Enabled            bool   `json:"enabled"`
	PluginName         string `json:"plugin_name"`
	ModuleSHA256       string `json:"module_sha256"`
	SizeBytes          int    `json:"size_bytes"`
	MaxFuel            uint64 `json:"max_fuel"`
	MaxMemoryPages     uint32 `json:"max_memory_pages"`
	Invocations        int64  `json:"invocations"`
	AllowedCount       int64  `json:"allowed_count"`
	DeniedCount        int64  `json:"denied_count"`
	RedirectedCount    int64  `json:"redirected_count"`
	FuelExhaustions    int64  `json:"fuel_exhaustions"`
	LastFuelUsed       uint64 `json:"last_fuel_used"`
	LastDurationMicros int64  `json:"last_duration_micros"`
}

type hostEdgeWasmSlot struct {
	policy       HostWasmPluginPolicy
	rt           *Runtime
	info         PluginInfo
	invocations  atomic.Int64
	allowed      atomic.Int64
	denied       atomic.Int64
	redirected   atomic.Int64
	fuelTraps    atomic.Int64
	lastFuel     atomic.Uint64
	lastDuration atomic.Int64
}

// HostEdgeWasmRegistry executes sandboxed, instruction-fuel-metered WebAssembly HTTP edge plugins per host.
type HostEdgeWasmRegistry struct {
	mu    sync.RWMutex
	hosts map[string]*hostEdgeWasmSlot
}

// NewHostEdgeWasmRegistry constructs an empty multi-host Wasm edge plugin registry.
func NewHostEdgeWasmRegistry() *HostEdgeWasmRegistry {
	return &HostEdgeWasmRegistry{
		hosts: make(map[string]*hostEdgeWasmSlot),
	}
}

func normalizeWasmHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	if hostOnly, _, err := net.SplitHostPort(h); err == nil && hostOnly != "" {
		h = hostOnly
	}
	return strings.TrimSuffix(h, ".")
}

// DeployHostPlugin validates, compiles, and installs or hot-swaps a fuel-metered `.wasm` plugin for p.Host.
func (r *HostEdgeWasmRegistry) DeployHostPlugin(p HostWasmPluginPolicy) (HostWasmPluginMetrics, error) {
	if r == nil {
		return HostWasmPluginMetrics{}, ErrMalformedModule
	}
	host := normalizeWasmHost(p.Host)
	if host == "" {
		return HostWasmPluginMetrics{}, ErrMalformedModule
	}
	p.Host = host
	if !p.Enabled {
		r.ClearHostPlugin(host)
		return HostWasmPluginMetrics{Host: host, Enabled: false}, nil
	}
	wasmBytes := p.WasmBytes
	if len(wasmBytes) == 0 {
		built, err := BuildPresetEdgeWasmModule(p.Preset)
		if err != nil {
			return HostWasmPluginMetrics{}, err
		}
		wasmBytes = built
		p.WasmBytes = built
	}
	name := strings.TrimSpace(p.PluginName)
	if name == "" {
		name = "edge-" + host
	}
	p.PluginName = name
	if p.MaxFuel == 0 {
		p.MaxFuel = 50_000
	}
	if p.MaxMemoryPages == 0 {
		p.MaxMemoryPages = 4
	}
	entry := strings.TrimSpace(p.Entrypoint)
	if entry == "" {
		entry = "handle"
	}
	p.Entrypoint = entry

	rt := NewRuntime()
	info, err := rt.Deploy(PluginSpec{
		Name:       name,
		Kind:       PluginMiddleware,
		Entrypoint: entry,
		WasmBytes:  wasmBytes,
		Sandbox: SandboxConfig{
			MaxFuel:        p.MaxFuel,
			MaxMemoryPages: p.MaxMemoryPages,
		},
	})
	if err != nil {
		return HostWasmPluginMetrics{}, err
	}

	r.mu.Lock()
	slot := r.hosts[host]
	if slot == nil {
		slot = &hostEdgeWasmSlot{}
		r.hosts[host] = slot
	}
	slot.policy = p
	slot.rt = rt
	slot.info = info
	r.mu.Unlock()

	return r.HostMetrics(host), nil
}

// ClearHostPlugin removes any Wasm edge plugin bound to host.
func (r *HostEdgeWasmRegistry) ClearHostPlugin(host string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.hosts, normalizeWasmHost(host))
	r.mu.Unlock()
}

// HostMetrics returns live fuel and execution metrics for host's Wasm plugin.
func (r *HostEdgeWasmRegistry) HostMetrics(host string) HostWasmPluginMetrics {
	h := normalizeWasmHost(host)
	if r == nil || h == "" {
		return HostWasmPluginMetrics{Host: h}
	}
	r.mu.RLock()
	slot := r.hosts[h]
	if slot == nil {
		r.mu.RUnlock()
		return HostWasmPluginMetrics{Host: h}
	}
	pol := slot.policy
	info := slot.info
	r.mu.RUnlock()

	return HostWasmPluginMetrics{
		Host:               h,
		Enabled:            pol.Enabled,
		PluginName:         pol.PluginName,
		ModuleSHA256:       info.SHA256,
		SizeBytes:          info.SizeBytes,
		MaxFuel:            pol.MaxFuel,
		MaxMemoryPages:     pol.MaxMemoryPages,
		Invocations:        slot.invocations.Load(),
		AllowedCount:       slot.allowed.Load(),
		DeniedCount:        slot.denied.Load(),
		RedirectedCount:    slot.redirected.Load(),
		FuelExhaustions:    slot.fuelTraps.Load(),
		LastFuelUsed:       slot.lastFuel.Load(),
		LastDurationMicros: slot.lastDuration.Load(),
	}
}

// Middleware executes the host's fuel-metered WebAssembly plugin before forwarding to next.
func (r *HostEdgeWasmRegistry) Middleware(next http.Handler) http.Handler {
	if r == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := normalizeWasmHost(req.Host)
		r.mu.RLock()
		slot := r.hosts[host]
		var pol HostWasmPluginPolicy
		var rt *Runtime
		if slot != nil {
			pol = slot.policy
			rt = slot.rt
		}
		r.mu.RUnlock()

		if slot == nil || !pol.Enabled || rt == nil {
			next.ServeHTTP(w, req)
			return
		}

		slot.invocations.Add(1)
		gateFlag := "0"
		if pol.GateHeaderName != "" {
			got := strings.TrimSpace(req.Header.Get(pol.GateHeaderName))
			if (pol.GateHeaderValue == "" && got != "") || (pol.GateHeaderValue != "" && got == pol.GateHeaderValue) {
				gateFlag = "1"
			}
		}
		payload := []byte(gateFlag + " " + req.Method + " " + req.URL.Path)

		res, err := rt.InvokeWithBytes(req.Context(), pol.PluginName, pol.Entrypoint, payload)
		slot.lastFuel.Store(res.FuelConsumed)
		slot.lastDuration.Store(res.DurationMicros)
		w.Header().Set("X-RawGo-Wasm-Plugin", pol.PluginName)
		w.Header().Set("X-RawGo-Wasm-Fuel", strconv.FormatUint(res.FuelConsumed, 10))

		if err != nil {
			if errors.Is(err, ErrFuelExhausted) {
				slot.fuelTraps.Add(1)
			}
			if pol.FailOpen {
				w.Header().Set("X-RawGo-Wasm-Verdict", "fail_open")
				slot.allowed.Add(1)
				next.ServeHTTP(w, req)
				return
			}
			w.Header().Set("X-RawGo-Wasm-Verdict", "trap_503")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":         "sandboxed edge Wasm plugin trapped",
				"plugin":        pol.PluginName,
				"fuel_consumed": res.FuelConsumed,
				"detail":        err.Error(),
			})
			return
		}

		for k, v := range pol.ResponseHeaders {
			cleanK := strings.TrimSpace(k)
			if cleanK != "" && !strings.ContainsAny(cleanK, "\r\n") && !strings.ContainsAny(v, "\r\n") {
				w.Header().Set(cleanK, v)
			}
		}

		var code uint64
		if len(res.Results) > 0 {
			code = res.Results[0]
		}
		switch code {
		case 301, 302, 307, 308:
			slot.redirected.Add(1)
			loc := strings.TrimSpace(pol.RedirectLocation)
			if loc == "" {
				loc = "/"
			}
			w.Header().Set("X-RawGo-Wasm-Verdict", "redirect")
			http.Redirect(w, req, loc, int(code))
			return
		case 401, 403, 429:
			slot.denied.Add(1)
			w.Header().Set("X-RawGo-Wasm-Verdict", "deny")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(int(code))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":  "request denied by RawGo Edge Wasm plugin",
				"plugin": pol.PluginName,
				"code":   code,
			})
			return
		default:
			slot.allowed.Add(1)
			w.Header().Set("X-RawGo-Wasm-Verdict", "allow")
			next.ServeHTTP(w, req)
		}
	})
}
