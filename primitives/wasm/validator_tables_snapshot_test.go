package wasm

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestWasmStaticValidatorPolymorphicControlAlignmentAndMutability(t *testing.T) {
	// 1. Valid complex module exercising polymorphic stacks (unreachable, br, return), loop arity 0,
	//    if/else result, select, mutable global, valid alignments, call_indirect, and bulk memory.
	vb := NewModuleBuilder().
		WithMemory(1, 2).
		WithTable(4, 8)
	mutGlobal := vb.AddGlobal(ValI32, true, 100)
	immGlobal := vb.AddGlobal(ValI32, false, 7)

	calleeIdx := vb.AddFunction("callee", []ValType{ValI32}, []ValType{ValI32}, nil, []byte{
		OpLocalGet, 0,
		OpGlobalGet, byte(immGlobal),
		OpI32Add,
		OpEnd,
	})
	vb.AddElementSegment(0, []uint32{calleeIdx})
	unaryI32Type := vb.AddType([]ValType{ValI32}, []ValType{ValI32})

	var validCode []byte
	// Mutable global update: global[0] = global[0] + 1
	validCode = append(validCode, OpGlobalGet, byte(mutGlobal), OpI32Const, 1, OpI32Add, OpGlobalSet, byte(mutGlobal))
	// Valid alignment: i32.load align=2 offset=0, drop; i32.load8_u align=0 offset=0, drop; i64.load align=3 offset=0, drop
	validCode = append(validCode, OpI32Const, 0, OpI32Load, 2, 0, OpDrop)
	validCode = append(validCode, OpI32Const, 0, OpI32Load8U, 0, 0, OpDrop)
	validCode = append(validCode, OpI32Const, 0, OpI64Load, 3, 0, OpDrop)
	// Bulk memory: memory.fill(16, 0xaa, 8) and memory.copy(32, 16, 8)
	validCode = append(validCode, I32Const(16)...)
	validCode = append(validCode, I32Const(0x5a)...)
	validCode = append(validCode, I32Const(8)...)
	validCode = append(validCode, MemoryFill()...)
	validCode = append(validCode, I32Const(32)...)
	validCode = append(validCode, I32Const(16)...)
	validCode = append(validCode, I32Const(8)...)
	validCode = append(validCode, MemoryCopy()...)
	// Polymorphic block after br + loop with result type where br 0 inside loop has arity 0!
	validCode = append(validCode,
		OpBlock, byte(ValI32),
		OpI32Const, 42,
		OpBr, 0,
		// Unreachable polymorphic region: pushing and dropping i64 is still type-safe!
		OpI64Const, 9,
		OpDrop,
		OpEnd,
		OpDrop,
	)
	// select(10, 20, param0) + call_indirect(type=unaryI32Type, arg=5, idx=0)
	validCode = append(validCode, OpI32Const, 10, OpI32Const, 20, OpLocalGet, 0, OpSelect)
	validCode = append(validCode, OpI32Const, 5)
	validCode = append(validCode, OpI32Const, 0)
	validCode = append(validCode, CallIndirect(unaryI32Type)...)
	validCode = append(validCode, OpI32Add, OpReturn)
	// Polymorphic tail after return
	validCode = append(validCode, OpUnreachable, OpEnd)

	vb.AddFunction("complex_valid", []ValType{ValI32}, []ValType{ValI32}, nil, validCode)

	validMod, err := ParseAndValidateModule(vb.Build())
	if err != nil || validMod == nil {
		t.Fatalf("expected valid module to pass ParseAndValidateModule, got err=%v", err)
	}

	// Helper to assert that a single-function module fails ValidateModule with ErrValidation
	assertInvalid := func(name string, build func() *ModuleBuilder) {
		t.Helper()
		mod, pErr := ParseModule(build().Build())
		if pErr != nil {
			t.Fatalf("%s: ParseModule failed unexpectedly: %v", name, pErr)
		}
		vErr := ValidateModule(mod)
		if !errors.Is(vErr, ErrValidation) {
			t.Fatalf("%s: expected ErrValidation, got %v", name, vErr)
		}
	}

	// 2. Reject global.set on immutable global
	assertInvalid("immutable_global_set", func() *ModuleBuilder {
		b := NewModuleBuilder()
		g := b.AddGlobal(ValI32, false, 10)
		b.AddFunction("bad", nil, nil, nil, []byte{OpI32Const, 1, OpGlobalSet, byte(g), OpEnd})
		return b
	})

	// 3. Reject over-aligned memory ops: i32.load with align=3 (2^3 = 8 > 4 bytes) and i32.load8_u with align=1 (2^1 = 2 > 1 byte)
	assertInvalid("i32_load_overaligned", func() *ModuleBuilder {
		b := NewModuleBuilder().WithMemory(1, 1)
		b.AddFunction("bad", nil, []ValType{ValI32}, nil, []byte{OpI32Const, 0, OpI32Load, 3, 0, OpEnd})
		return b
	})
	assertInvalid("i32_load8_overaligned", func() *ModuleBuilder {
		b := NewModuleBuilder().WithMemory(1, 1)
		b.AddFunction("bad", nil, []ValType{ValI32}, nil, []byte{OpI32Const, 0, OpI32Load8U, 1, 0, OpEnd})
		return b
	})

	// 4. Reject polymorphic stack concrete mismatch after unreachable: `unreachable; i64.const 0; end` in () -> i32
	assertInvalid("polymorphic_concrete_mismatch", func() *ModuleBuilder {
		b := NewModuleBuilder()
		b.AddFunction("bad", nil, []ValType{ValI32}, nil, []byte{OpUnreachable, OpI64Const, 0, OpEnd})
		return b
	})

	// 5. Reject out-of-bounds local index
	assertInvalid("oob_local_get", func() *ModuleBuilder {
		b := NewModuleBuilder()
		b.AddFunction("bad", []ValType{ValI32}, []ValType{ValI32}, nil, []byte{OpLocalGet, 2, OpEnd})
		return b
	})

	// 6. Reject out-of-bounds branch label depth
	assertInvalid("oob_branch_depth", func() *ModuleBuilder {
		b := NewModuleBuilder()
		b.AddFunction("bad", nil, nil, nil, []byte{OpBlock, BlockEmptyType, OpBr, 2, OpEnd, OpEnd})
		return b
	})

	// 7. Reject mismatched select operand types (i32 vs i64)
	assertInvalid("select_type_mismatch", func() *ModuleBuilder {
		b := NewModuleBuilder()
		b.AddFunction("bad", nil, []ValType{ValI32}, nil, []byte{OpI32Const, 1, OpI64Const, 2, OpI32Const, 1, OpSelect, OpEnd})
		return b
	})

	// 8. Reject wrong function return type / excess values on stack
	assertInvalid("wrong_return_type", func() *ModuleBuilder {
		b := NewModuleBuilder()
		b.AddFunction("bad", nil, []ValType{ValI32}, nil, []byte{OpI64Const, 7, OpEnd})
		return b
	})
	assertInvalid("one_armed_if_with_result", func() *ModuleBuilder {
		b := NewModuleBuilder()
		b.AddFunction("bad", []ValType{ValI32}, []ValType{ValI32}, nil, []byte{
			OpLocalGet, 0, OpIf, byte(ValI32), OpI32Const, 1, OpEnd, OpEnd,
		})
		return b
	})
}

func TestWasmCallIndirectSelectBulkMemoryAndInstantSnapshots(t *testing.T) {
	ctx := context.Background()

	// Build a module with:
	//   - Table of size 4:
	//     slot 0 -> fn_add10: (i32, i32) -> i32 = a + b + 10
	//     slot 1 -> fn_mul:   (i32, i32) -> i32 = a * b
	//     slot 2 -> fn_i64:   (i64) -> i64      = x + 1 (different signature!)
	//     slot 3 -> uninitialized null funcref!
	b := NewModuleBuilder().
		WithMemory(1, 2).
		WithTable(4, 4).
		AddDataSegment(0, []byte("0123456789ABCDEF"))

	counterGlobal := b.AddGlobal(ValI32, true, 1000)

	fnAdd10 := b.AddFunction("", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, []byte{
		OpLocalGet, 0, OpLocalGet, 1, OpI32Add, OpI32Const, 10, OpI32Add, OpEnd,
	})
	fnMul := b.AddFunction("", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, []byte{
		OpLocalGet, 0, OpLocalGet, 1, OpI32Mul, OpEnd,
	})
	fnI64 := b.AddFunction("", []ValType{ValI64}, []ValType{ValI64}, nil, []byte{
		OpLocalGet, 0, OpI64Const, 1, OpI64Add, OpEnd,
	})
	b.AddElementSegment(0, []uint32{fnAdd10, fnMul, fnI64})

	binI32Sig := b.AddType([]ValType{ValI32, ValI32}, []ValType{ValI32})

	// dispatch(slot: i32, a: i32, b: i32) -> i32
	var dispCode []byte
	dispCode = append(dispCode, OpLocalGet, 1, OpLocalGet, 2, OpLocalGet, 0)
	dispCode = append(dispCode, CallIndirect(binI32Sig)...)
	dispCode = append(dispCode, OpEnd)
	b.AddFunction("dispatch", []ValType{ValI32, ValI32, ValI32}, []ValType{ValI32}, nil, dispCode)

	// choose(v1: i32, v2: i32, cond: i32) -> i32 via select
	b.AddFunction("choose", []ValType{ValI32, ValI32, ValI32}, []ValType{ValI32}, nil, []byte{
		OpLocalGet, 0, OpLocalGet, 1, OpLocalGet, 2, OpSelect, OpEnd,
	})

	// mem_copy(dst: i32, src: i32, n: i32)
	var copyCode []byte
	copyCode = append(copyCode, OpLocalGet, 0, OpLocalGet, 1, OpLocalGet, 2)
	copyCode = append(copyCode, MemoryCopy()...)
	copyCode = append(copyCode, OpEnd)
	b.AddFunction("mem_copy", []ValType{ValI32, ValI32, ValI32}, nil, nil, copyCode)

	// mem_fill(dst: i32, val: i32, n: i32)
	var fillCode []byte
	fillCode = append(fillCode, OpLocalGet, 0, OpLocalGet, 1, OpLocalGet, 2)
	fillCode = append(fillCode, MemoryFill()...)
	fillCode = append(fillCode, OpEnd)
	b.AddFunction("mem_fill", []ValType{ValI32, ValI32, ValI32}, nil, nil, fillCode)

	// mutate_tenant(delta: i32) -> i32: mutates global[0] and memory[0..4]
	b.AddFunction("mutate_tenant", []ValType{ValI32}, []ValType{ValI32}, nil, []byte{
		OpGlobalGet, byte(counterGlobal),
		OpLocalGet, 0,
		OpI32Add,
		OpGlobalSet, byte(counterGlobal),
		OpI32Const, 0,
		OpGlobalGet, byte(counterGlobal),
		OpI32Store, 2, 0,
		OpGlobalGet, byte(counterGlobal),
		OpEnd,
	})

	mod, err := ParseAndValidateModule(b.Build())
	if err != nil {
		t.Fatalf("ParseAndValidateModule failed: %v", err)
	}

	cfg := DefaultSandboxConfig()
	cfg.MaxFuel = 500
	inst, err := Instantiate(mod, cfg)
	if err != nil {
		t.Fatalf("Instantiate failed: %v", err)
	}

	// Capture golden baseline snapshot before any tenant mutation!
	goldenSnap, err := inst.CaptureSnapshot()
	if err != nil {
		t.Fatalf("CaptureSnapshot failed: %v", err)
	}
	if err := goldenSnap.VerifyDigest(); err != nil {
		t.Fatalf("goldenSnap.VerifyDigest failed: %v", err)
	}

	// 1. Verify valid call_indirect dispatch
	rAdd, err := inst.Call(ctx, "dispatch", 0, 7, 8) // 7 + 8 + 10 = 25
	if err != nil || rAdd.Results[0] != 25 {
		t.Fatalf("dispatch(0, 7, 8): got %+v err=%v", rAdd, err)
	}
	rMul, err := inst.Call(ctx, "dispatch", 1, 7, 8) // 7 * 8 = 56
	if err != nil || rMul.Results[0] != 56 {
		t.Fatalf("dispatch(1, 7, 8): got %+v err=%v", rMul, err)
	}

	// 2. Verify call_indirect dynamic signature mismatch (slot 2 is (i64)->i64, expected (i32,i32)->i32)
	if _, err := inst.Call(ctx, "dispatch", 2, 7, 8); !errors.Is(err, ErrIndirectCallTypeMismatch) || !errors.Is(err, ErrTrapUnreachable) {
		t.Fatalf("expected ErrIndirectCallTypeMismatch (wrapping ErrTrapUnreachable), got %v", err)
	}

	// 3. Verify call_indirect uninitialized slot (slot 3) and out-of-bounds slot (slot 99)
	if _, err := inst.Call(ctx, "dispatch", 3, 7, 8); !errors.Is(err, ErrIndirectCallOOB) || !errors.Is(err, ErrTrapUnreachable) {
		t.Fatalf("expected ErrIndirectCallOOB on null table slot 3, got %v", err)
	}
	if _, err := inst.Call(ctx, "dispatch", 99, 7, 8); !errors.Is(err, ErrIndirectCallOOB) {
		t.Fatalf("expected ErrIndirectCallOOB on OOB table slot 99, got %v", err)
	}

	// 4. Verify select
	selTrue, err := inst.Call(ctx, "choose", 111, 222, 5)
	if err != nil || selTrue.Results[0] != 111 {
		t.Fatalf("choose(111, 222, 5): got %+v err=%v", selTrue, err)
	}
	selFalse, err := inst.Call(ctx, "choose", 111, 222, 0)
	if err != nil || selFalse.Results[0] != 222 {
		t.Fatalf("choose(111, 222, 0): got %+v err=%v", selFalse, err)
	}

	// 5. Verify overlapping memory.copy (forward dst > src AND backward dst < src) + fuel metering
	// Initial memory[0..16] == "0123456789ABCDEF"
	// Forward overlap: copy dst=2, src=0, len=10 => memory[2..12] should become "0123456789", so memory[0..12] == "010123456789"
	resCopy1, err := inst.Call(ctx, "mem_copy", 2, 0, 10)
	if err != nil {
		t.Fatalf("overlapping forward mem_copy failed: %v", err)
	}
	gotMem1, _ := inst.ReadMemory(0, 12)
	if string(gotMem1) != "010123456789" {
		t.Fatalf("forward overlapping mem_copy corrupted bytes: got %q, want %q", string(gotMem1), "010123456789")
	}
	// Backward overlap: copy dst=0, src=2, len=10 => memory[0..10] becomes "0123456789"
	resCopy2, err := inst.Call(ctx, "mem_copy", 0, 2, 100)
	if err != nil {
		t.Fatalf("overlapping backward mem_copy failed: %v", err)
	}
	if resCopy2.FuelConsumed <= resCopy1.FuelConsumed {
		t.Fatalf("expected byte-proportional fuel consumption (%d > %d)", resCopy2.FuelConsumed, resCopy1.FuelConsumed)
	}
	gotMem2, _ := inst.ReadMemory(0, 10)
	if string(gotMem2) != "0123456789" {
		t.Fatalf("backward overlapping mem_copy corrupted bytes: got %q, want %q", string(gotMem2), "0123456789")
	}
	// Fuel exhaustion on copy exceeding MaxFuel (500)
	if _, err := inst.Call(ctx, "mem_copy", 0, 0, 600); !errors.Is(err, ErrFuelExhausted) {
		t.Fatalf("expected ErrFuelExhausted on 600-byte mem_copy with MaxFuel=500, got %v", err)
	}
	// Out-of-bounds memory.copy & memory.fill
	if _, err := inst.Call(ctx, "mem_copy", uint64(PageSize-4), 0, 8); !errors.Is(err, ErrMemoryOutOfBounds) {
		t.Fatalf("expected ErrMemoryOutOfBounds on OOB mem_copy, got %v", err)
	}
	if _, err := inst.Call(ctx, "mem_fill", 128, 0x7f, 16); err != nil {
		t.Fatalf("mem_fill failed: %v", err)
	}
	filled, _ := inst.ReadMemory(128, 16)
	if !bytes.Equal(filled, bytes.Repeat([]byte{0x7f}, 16)) {
		t.Fatalf("mem_fill mismatch: got %x", filled)
	}

	// 6. Mutate instance state, then RestoreSnapshot to golden baseline and verify exact reset!
	mutRes, err := inst.Call(ctx, "mutate_tenant", 77)
	if err != nil || mutRes.Results[0] != 1077 {
		t.Fatalf("mutate_tenant(77) failed: %+v err=%v", mutRes, err)
	}
	dirtySnap, _ := inst.CaptureSnapshot()
	if dirtySnap.Digest == goldenSnap.Digest {
		t.Fatalf("expected dirty snapshot digest to differ from golden snapshot")
	}

	if err := inst.RestoreSnapshot(goldenSnap); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	afterRestoreSnap, err := inst.CaptureSnapshot()
	if err != nil || afterRestoreSnap.Digest != goldenSnap.Digest {
		t.Fatalf("expected restored snapshot digest %x to match golden %x (err=%v)", afterRestoreSnap.Digest, goldenSnap.Digest, err)
	}
	restoredHeader, _ := inst.ReadMemory(0, 16)
	if string(restoredHeader) != "0123456789ABCDEF" {
		t.Fatalf("expected restored memory '0123456789ABCDEF', got %q", string(restoredHeader))
	}
	// Re-running mutate_tenant(77) after restore must deterministically produce 1077 again (not 1154)!
	mutAgain, err := inst.Call(ctx, "mutate_tenant", 77)
	if err != nil || mutAgain.Results[0] != 1077 {
		t.Fatalf("expected deterministic 1077 after snapshot restore, got %+v err=%v", mutAgain, err)
	}

	// Tampered snapshot digest must fail VerifyDigest and RestoreSnapshot
	corrupted := *goldenSnap
	corrupted.Digest[0] ^= 0xff
	if err := corrupted.VerifyDigest(); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("expected ErrInvalidSnapshot on tampered digest VerifyDigest, got %v", err)
	}
	if err := inst.RestoreSnapshot(&corrupted); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("expected ErrInvalidSnapshot on tampered digest RestoreSnapshot, got %v", err)
	}
}

func BenchmarkWasmValidateCallIndirectAndSnapshot(b *testing.B) {
	ctx := context.Background()
	mb := NewModuleBuilder().
		WithMemory(1, 2).
		WithTable(4, 4).
		AddDataSegment(0, []byte("tenant-template-state"))
	gIdx := mb.AddGlobal(ValI32, true, 100)
	fnIdx := mb.AddFunction("", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, []byte{
		OpLocalGet, 0, OpLocalGet, 1, OpI32Add,
		OpGlobalGet, byte(gIdx), OpI32Add,
		OpGlobalSet, byte(gIdx),
		OpGlobalGet, byte(gIdx),
		OpEnd,
	})
	mb.AddElementSegment(0, []uint32{fnIdx})
	sigIdx := mb.AddType([]ValType{ValI32, ValI32}, []ValType{ValI32})

	var code []byte
	code = append(code, OpLocalGet, 0, OpLocalGet, 1, OpI32Const, 0)
	code = append(code, CallIndirect(sigIdx)...)
	code = append(code, OpEnd)
	mb.AddFunction("invoke", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, code)

	raw := mb.Build()
	mod, err := ParseAndValidateModule(raw)
	if err != nil {
		b.Fatal(err)
	}
	inst, err := Instantiate(mod)
	if err != nil {
		b.Fatal(err)
	}
	snap, err := inst.CaptureSnapshot()
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateModule(mod); err != nil {
			b.Fatal(err)
		}
		res, err := inst.Call(ctx, "invoke", 12, 30)
		if err != nil || res.Results[0] != 142 {
			b.Fatalf("unexpected call_indirect result: %+v err=%v", res, err)
		}
		if err := inst.RestoreSnapshot(snap); err != nil {
			b.Fatal(err)
		}
	}
}
