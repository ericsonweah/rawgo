package wasm_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/wasm"
)

func FuzzParseAndValidateWasmModule(f *testing.F) {
	validSimple := wasm.NewModuleBuilder().
		WithMemory(1, 2).
		AddDataSegment(0, []byte("hello")).
		Build()

	mb := wasm.NewModuleBuilder().
		WithMemory(1, 2).
		WithTable(2, 4)
	fn := mb.AddFunction("fib_iter", []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32, wasm.ValI32}, []byte{
		wasm.OpI32Const, 1, wasm.OpLocalSet, 2,
		wasm.OpBlock, wasm.BlockEmptyType,
		wasm.OpLoop, wasm.BlockEmptyType,
		wasm.OpLocalGet, 0, wasm.OpI32Eqz, wasm.OpBrIf, 1,
		wasm.OpLocalGet, 1, wasm.OpLocalGet, 2, wasm.OpI32Add,
		wasm.OpLocalGet, 2, wasm.OpLocalSet, 1,
		wasm.OpLocalSet, 2,
		wasm.OpLocalGet, 0, wasm.OpI32Const, 1, wasm.OpI32Sub, wasm.OpLocalSet, 0,
		wasm.OpBr, 0,
		wasm.OpEnd,
		wasm.OpEnd,
		wasm.OpLocalGet, 1,
		wasm.OpEnd,
	})
	mb.AddElementSegment(0, []uint32{fn})

	f.Add(validSimple)
	f.Add(mb.Build())
	f.Add([]byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00})
	f.Add([]byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00, 0x0a, 0x04, 0x01, 0x02, 0x00, wasm.OpBrTable})
	f.Add([]byte("not-a-wasm-binary"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		mod, err := wasm.ParseModule(raw)
		if err != nil {
			return
		}
		_ = wasm.ValidateModule(mod)
	})
}

func BenchmarkWasmCallFibonacciOrLoop(b *testing.B) {
	ctx := context.Background()
	mb := wasm.NewModuleBuilder().WithMemory(1, 1)
	// Iterative fib(n): local 0 = n, local 1 = a, local 2 = b, local 3 = tmp
	mb.AddFunction("fib", []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32, wasm.ValI32, wasm.ValI32}, []byte{
		wasm.OpI32Const, 1, wasm.OpLocalSet, 2,
		wasm.OpBlock, wasm.BlockEmptyType,
		wasm.OpLoop, wasm.BlockEmptyType,
		wasm.OpLocalGet, 0, wasm.OpI32Eqz, wasm.OpBrIf, 1,
		wasm.OpLocalGet, 1, wasm.OpLocalGet, 2, wasm.OpI32Add, wasm.OpLocalSet, 3,
		wasm.OpLocalGet, 2, wasm.OpLocalSet, 1,
		wasm.OpLocalGet, 3, wasm.OpLocalSet, 2,
		wasm.OpLocalGet, 0, wasm.OpI32Const, 1, wasm.OpI32Sub, wasm.OpLocalSet, 0,
		wasm.OpBr, 0,
		wasm.OpEnd,
		wasm.OpEnd,
		wasm.OpLocalGet, 1,
		wasm.OpEnd,
	})
	mod, err := wasm.ParseAndValidateModule(mb.Build())
	if err != nil {
		b.Fatal(err)
	}
	inst, err := wasm.Instantiate(mod)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := inst.Call(ctx, "fib", 20)
		if err != nil || len(res.Results) != 1 || res.Results[0] != 6765 {
			b.Fatalf("fib(20) = %+v, err=%v; want 6765", res, err)
		}
	}
}

func TestMemoryViewAndReentrantHostCall(t *testing.T) {
	ctx := context.Background()
	mb := wasm.NewModuleBuilder().
		WithMemory(1, 2).
		AddDataSegment(16, []byte("zero-copy-view"))
	hostIdx := mb.AddImport("env", "inspect", []wasm.ValType{wasm.ValI32, wasm.ValI32}, []wasm.ValType{wasm.ValI32})
	mb.AddFunction("check", nil, []wasm.ValType{wasm.ValI32}, nil, []byte{
		wasm.OpI32Const, 16,
		wasm.OpI32Const, 14,
		wasm.OpCall, byte(hostIdx),
		wasm.OpEnd,
	})
	// Recursive fib to verify slice watermark isolation across nested calls
	var recCode []byte
	// if n <= 1 { return n } else { return rfib(n-1) + rfib(n-2) }
	recCode = append(recCode,
		wasm.OpLocalGet, 0,
		wasm.OpI32Const, 2,
		wasm.OpI32LtS,
		wasm.OpIf, byte(wasm.ValI32),
		wasm.OpLocalGet, 0,
		wasm.OpElse,
		wasm.OpLocalGet, 0, wasm.OpI32Const, 1, wasm.OpI32Sub, wasm.OpCall, 2,
		wasm.OpLocalGet, 0, wasm.OpI32Const, 2, wasm.OpI32Sub, wasm.OpCall, 2,
		wasm.OpI32Add,
		wasm.OpEnd,
		wasm.OpEnd,
	)
	mb.AddFunction("rfib", []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, recCode)

	mod, err := wasm.ParseAndValidateModule(mb.Build())
	if err != nil {
		t.Fatalf("ParseAndValidateModule: %v", err)
	}
	cfg := wasm.DefaultSandboxConfig()
	cfg.CustomImports = map[string]map[string]wasm.HostFunc{
		"env": {
			"inspect": func(_ context.Context, vm *wasm.Instance, args []uint64) ([]uint64, error) {
				view, err := vm.MemoryView(uint32(args[0]), uint32(args[1]))
				if err != nil {
					return nil, err
				}
				if !bytes.Equal(view, []byte("zero-copy-view")) {
					t.Fatalf("unexpected MemoryView bytes: %q", string(view))
				}
				view[0] = 'Z' // mutates linear memory in-place
				return []uint64{uint64(len(view))}, nil
			},
		},
	}
	inst, err := wasm.Instantiate(mod, cfg)
	if err != nil {
		t.Fatalf("Instantiate: %v", err)
	}
	res, err := inst.Call(ctx, "check")
	if err != nil || res.Results[0] != 14 {
		t.Fatalf("check failed: %+v err=%v", res, err)
	}
	copied, err := inst.ReadMemory(16, 14)
	if err != nil || string(copied) != "Zero-copy-view" {
		t.Fatalf("expected in-place MemoryView mutation reflected in linear memory, got %q err=%v", string(copied), err)
	}
	if _, err := inst.MemoryView(uint32(wasm.PageSize), 1); !errors.Is(err, wasm.ErrMemoryOutOfBounds) {
		t.Fatalf("expected ErrMemoryOutOfBounds on OOB MemoryView, got %v", err)
	}

	rfibRes, err := inst.Call(ctx, "rfib", 10)
	if err != nil || rfibRes.Results[0] != 55 {
		t.Fatalf("rfib(10) = %+v, err=%v; want 55", rfibRes, err)
	}
}

func TestWasmCLISelfTestJSON(t *testing.T) {
	var out, errBuf strings.Builder
	code := wasm.RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("RunCLI exit=%d stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true in JSON output, got %s", out.String())
	}
}
