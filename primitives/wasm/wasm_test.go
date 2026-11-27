package wasm

import (
	"context"
	"errors"
	"testing"
)

func TestWasmBinaryInterpreterControlFlowFuelMeteringMemorySandboxAndHostCapabilities(t *testing.T) {
	ctx := context.Background()

	// 1. Assemble a Wasm module with:
	//    - Imported host capabilities:
	//      func 0: env.log(ptr: i32, len: i32)
	//      func 1: env.kv_set(kPtr: i32, kLen: i32, vPtr: i32, vLen: i32) -> i32
	//      func 2: env.kv_get(kPtr: i32, kLen: i32, outPtr: i32, outCap: i32) -> i32
	//      func 3: env.http_fetch(uPtr: i32, uLen: i32, outPtr: i32, outCap: i32) -> i32
	//    - Defined functions:
	//      func 4 ("fib_loop"): iterative Fibonacci using loop + br_if + locals
	//      func 5 ("infinite_loop"): infinite loop to verify deterministic fuel metering (ErrFuelExhausted)
	//      func 6 ("host_workflow"): calls env.log, env.kv_set, env.kv_get, env.http_fetch and reads linear memory
	b := NewModuleBuilder().
		WithMemory(1, 2).
		AddDataSegment(0, []byte("wasm-plugin initialized")).   // [0..23)
		AddDataSegment(32, []byte("rate_limit_tier")).          // [32..47)
		AddDataSegment(64, []byte("enterprise")).               // [64..74)
		AddDataSegment(128, []byte("https://api.internal/cfg")) // [128..152)

	logIdx := b.AddImport("env", "log", []ValType{ValI32, ValI32}, nil)
	kvSetIdx := b.AddImport("env", "kv_set", []ValType{ValI32, ValI32, ValI32, ValI32}, []ValType{ValI32})
	kvGetIdx := b.AddImport("env", "kv_get", []ValType{ValI32, ValI32, ValI32, ValI32}, []ValType{ValI32})
	httpIdx := b.AddImport("env", "http_fetch", []ValType{ValI32, ValI32, ValI32, ValI32}, []ValType{ValI32})

	// func "compute_weighted": (a: i32, b: i32) -> i32 = (a * 10) + b
	b.AddFunction("compute_weighted", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, []byte{
		OpLocalGet, 0,
		OpI32Const, 10,
		OpI32Mul,
		OpLocalGet, 1,
		OpI32Add,
		OpEnd,
	})

	// func "sum_1_to_n": (n: i32) -> i32 using loop + block + br_if
	// local 0 = n, local 1 = acc
	b.AddFunction("sum_1_to_n", []ValType{ValI32}, []ValType{ValI32}, []ValType{ValI32}, []byte{
		OpBlock, BlockEmptyType,
		OpLoop, BlockEmptyType,
		// if n <= 0: br 1 (break out of outer block)
		OpLocalGet, 0,
		OpI32Eqz,
		OpBrIf, 1,
		// acc = acc + n
		OpLocalGet, 1,
		OpLocalGet, 0,
		OpI32Add,
		OpLocalSet, 1,
		// n = n - 1
		OpLocalGet, 0,
		OpI32Const, 1,
		OpI32Sub,
		OpLocalSet, 0,
		// br 0 (continue loop)
		OpBr, 0,
		OpEnd,
		OpEnd,
		OpLocalGet, 1,
		OpEnd,
	})

	// func "infinite_spin": () -> i32
	b.AddFunction("infinite_spin", nil, []ValType{ValI32}, nil, []byte{
		OpLoop, BlockEmptyType,
		OpBr, 0,
		OpEnd,
		OpI32Const, 0,
		OpEnd,
	})

	// func "host_workflow": () -> i32
	// 1. env.log(0, 23)
	// 2. env.kv_set(32, 15, 64, 10) -> drop
	// 3. env.kv_get(32, 15, 256, 64) -> local 0 (should be 10)
	// 4. env.http_fetch(128, 24, 512, 64) -> local 1
	// returns local 0 + local 1
	var hostCode []byte
	hostCode = append(hostCode, I32Const(0)...)
	hostCode = append(hostCode, I32Const(23)...)
	hostCode = append(hostCode, OpCall, byte(logIdx))

	hostCode = append(hostCode, I32Const(32)...)
	hostCode = append(hostCode, I32Const(15)...)
	hostCode = append(hostCode, I32Const(64)...)
	hostCode = append(hostCode, I32Const(10)...)
	hostCode = append(hostCode, OpCall, byte(kvSetIdx), OpDrop)

	hostCode = append(hostCode, I32Const(32)...)
	hostCode = append(hostCode, I32Const(15)...)
	hostCode = append(hostCode, I32Const(256)...)
	hostCode = append(hostCode, I32Const(64)...)
	hostCode = append(hostCode, OpCall, byte(kvGetIdx), OpLocalSet, 0)

	hostCode = append(hostCode, I32Const(128)...)
	hostCode = append(hostCode, I32Const(24)...)
	hostCode = append(hostCode, I32Const(512)...)
	hostCode = append(hostCode, I32Const(64)...)
	hostCode = append(hostCode, OpCall, byte(httpIdx), OpLocalSet, 1)

	hostCode = append(hostCode, OpLocalGet, 0, OpLocalGet, 1, OpI32Add, OpEnd)
	b.AddFunction("host_workflow", nil, []ValType{ValI32}, []ValType{ValI32, ValI32}, hostCode)

	wasmBytes := b.Build()
	mod, err := ParseModule(wasmBytes)
	if err != nil {
		t.Fatalf("ParseModule failed: %v", err)
	}

	// 2. Instantiate with HTTP capability enabled and a deterministic mock HTTPFetcher
	cfg := DefaultSandboxConfig()
	cfg.MaxFuel = 500
	cfg.MaxMemoryPages = 2
	cfg.AllowHTTP = true
	cfg.AllowedHosts = []string{"api.internal"}
	cfg.HTTPFetcher = func(_ context.Context, url string) (int, []byte, error) {
		return 200, []byte(`{"ok":true}`), nil // 11 bytes
	}

	inst, err := Instantiate(mod, cfg)
	if err != nil {
		t.Fatalf("Instantiate failed: %v", err)
	}

	// Verify compute_weighted(7, 5) == 75
	res1, err := inst.Call(ctx, "compute_weighted", 7, 5)
	if err != nil || len(res1.Results) != 1 || res1.Results[0] != 75 {
		t.Fatalf("compute_weighted(7, 5): got %+v err=%v", res1, err)
	}

	// Verify sum_1_to_n(10) == 55
	res2, err := inst.Call(ctx, "sum_1_to_n", 10)
	if err != nil || len(res2.Results) != 1 || res2.Results[0] != 55 {
		t.Fatalf("sum_1_to_n(10): got %+v err=%v", res2, err)
	}
	if res2.FuelConsumed == 0 || res2.FuelConsumed > 500 {
		t.Fatalf("expected deterministic fuel metering on sum_1_to_n, got %+v", res2)
	}

	// Verify deterministic fuel exhaustion on infinite_spin
	resSpin, err := inst.Call(ctx, "infinite_spin")
	if !errors.Is(err, ErrFuelExhausted) {
		t.Fatalf("expected ErrFuelExhausted on infinite_spin, got res=%+v err=%v", resSpin, err)
	}

	// Verify host capability imports (env.log, env.kv_set, env.kv_get, env.http_fetch)
	resHost, err := inst.Call(ctx, "host_workflow")
	if err != nil {
		t.Fatalf("host_workflow failed: %v", err)
	}
	// kv_get wrote 10 bytes ("enterprise"), http_fetch wrote 11 bytes (`{"ok":true}`) -> 21
	if len(resHost.Results) != 1 || resHost.Results[0] != 21 {
		t.Fatalf("expected host_workflow result 21 (10 + 11), got %+v", resHost)
	}
	if len(resHost.Logs) != 1 || resHost.Logs[0] != "wasm-plugin initialized" {
		t.Fatalf("expected log 'wasm-plugin initialized', got %+v", resHost.Logs)
	}
	kvVal, err := inst.ReadMemory(256, 10)
	if err != nil || string(kvVal) != "enterprise" {
		t.Fatalf("expected 'enterprise' at memory[256..266], got %q (err=%v)", string(kvVal), err)
	}

	// Verify memory sandbox out-of-bounds enforcement
	if _, err := inst.ReadMemory(uint32(PageSize*2), 4); !errors.Is(err, ErrMemoryOutOfBounds) {
		t.Fatalf("expected ErrMemoryOutOfBounds on out-of-range ReadMemory, got %v", err)
	}
}

func TestWasmRuntimeHotSwappablePlugins(t *testing.T) {
	ctx := context.Background()
	rt := NewRuntime()

	// Deploy v1 of a CEP UDF plugin: score(x) = x * 2
	v1Builder := NewModuleBuilder().WithMemory(1, 2)
	v1Builder.AddFunction("eval", []ValType{ValI32}, []ValType{ValI32}, nil, []byte{
		OpLocalGet, 0,
		OpI32Const, 2,
		OpI32Mul,
		OpEnd,
	})
	info1, err := rt.Deploy(PluginSpec{
		Name:       "fraud_score_udf",
		Kind:       PluginCEPUDF,
		Entrypoint: "eval",
		WasmBytes:  v1Builder.Build(),
	})
	if err != nil || info1.Revision != 1 {
		t.Fatalf("Deploy v1 failed: info=%+v err=%v", info1, err)
	}

	r1, err := rt.Invoke(ctx, "fraud_score_udf", "eval", 25)
	if err != nil || r1.Results[0] != 50 {
		t.Fatalf("Invoke v1 failed: %+v err=%v", r1, err)
	}

	// Hot-swap v2 of the same plugin: score(x) = (x * 3) + 10
	v2Builder := NewModuleBuilder().WithMemory(1, 2)
	v2Builder.AddFunction("eval", []ValType{ValI32}, []ValType{ValI32}, nil, []byte{
		OpLocalGet, 0,
		OpI32Const, 3,
		OpI32Mul,
		OpI32Const, 10,
		OpI32Add,
		OpEnd,
	})
	info2, err := rt.Deploy(PluginSpec{
		Name:       "fraud_score_udf",
		Kind:       PluginCEPUDF,
		Entrypoint: "eval",
		WasmBytes:  v2Builder.Build(),
	})
	if err != nil || info2.Revision != 2 || info2.SHA256 == info1.SHA256 {
		t.Fatalf("Hot-swap Deploy v2 failed: info2=%+v err=%v", info2, err)
	}

	r2, err := rt.Invoke(ctx, "fraud_score_udf", "eval", 25)
	if err != nil || r2.Results[0] != 85 {
		t.Fatalf("Invoke v2 after hot-swap failed: %+v err=%v", r2, err)
	}
}
