package wasm

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	// ElemFuncRef is the Wasm 1.0 funcref element type byte (0x70).
	ElemFuncRef byte = 0x70

	// OpBrTable is the jump-table branch instruction (0x0e).
	OpBrTable byte = 0x0e
	// OpCallIndirect invokes a function through a dynamic table index with runtime signature check (0x11).
	OpCallIndirect byte = 0x11
	// OpPrefixFC introduces bulk-memory and saturating-truncation instructions (0xfc).
	OpPrefixFC byte = 0xfc

	// BulkOpMemoryCopy is the 0xfc sub-opcode for memory.copy (0x0a).
	BulkOpMemoryCopy uint32 = 0x0a
	// BulkOpMemoryFill is the 0xfc sub-opcode for memory.fill (0x0b).
	BulkOpMemoryFill uint32 = 0x0b
)

var (
	// ErrValidation is returned by ValidateModule when a Wasm module violates W3C WebAssembly 1.0 validation rules.
	ErrValidation = errors.New("wasm: module validation failed")
	// ErrIndirectCallOOB is returned when call_indirect indexes outside table bounds or hits a null funcref slot.
	ErrIndirectCallOOB = fmt.Errorf("%w: indirect call table index out of bounds or uninitialized", ErrTrapUnreachable)
	// ErrIndirectCallTypeMismatch is returned when call_indirect targets a function whose signature differs from expected FuncType.
	ErrIndirectCallTypeMismatch = fmt.Errorf("%w: indirect call signature mismatch", ErrTrapUnreachable)
	// ErrInvalidSnapshot is returned when restoring a nil, mismatched, or corrupted InstanceSnapshot.
	ErrInvalidSnapshot = errors.New("wasm: invalid or mismatched instance snapshot")
)

// ElementSegment represents an active table initialization segment (Section 9).
type ElementSegment struct {
	TableIdx uint32   `json:"table_idx"`
	Offset   uint32   `json:"offset"`
	FuncIdxs []uint32 `json:"func_idxs"`
}

func (m *Module) funcSignature(funcIdx uint32) (FuncType, bool) {
	if int(funcIdx) < len(m.Imports) {
		return m.Imports[funcIdx].Sig, true
	}
	defIdx := int(funcIdx) - len(m.Imports)
	if defIdx < 0 || defIdx >= len(m.FuncTypeIdxs) {
		return FuncType{}, false
	}
	tIdx := m.FuncTypeIdxs[defIdx]
	if int(tIdx) >= len(m.Types) {
		return FuncType{}, false
	}
	return m.Types[tIdx], true
}

func funcTypesEqual(a, b FuncType) bool {
	if len(a.Params) != len(b.Params) || len(a.Results) != len(b.Results) {
		return false
	}
	for i := range a.Params {
		if a.Params[i] != b.Params[i] {
			return false
		}
	}
	for i := range a.Results {
		if a.Results[i] != b.Results[i] {
			return false
		}
	}
	return true
}

func isValidValType(vt ValType) bool {
	switch vt {
	case ValI32, ValI64, ValF32, ValF64:
		return true
	default:
		return false
	}
}

// ParseAndValidateModule decodes a WebAssembly 1.0 binary module and runs full static W3C Appendix A validation.
func ParseAndValidateModule(raw []byte) (*Module, error) {
	mod, err := ParseModule(raw)
	if err != nil {
		return nil, err
	}
	if err := ValidateModule(mod); err != nil {
		return nil, err
	}
	return mod, nil
}

const (
	valUnknown  ValType = 0x00
	opFuncFrame byte    = 0xff
)

type valCtrlFrame struct {
	opcode      byte
	startTypes  []ValType
	endTypes    []ValType
	height      int
	unreachable bool
}

func (f valCtrlFrame) labelTypes() []ValType {
	if f.opcode == OpLoop {
		return f.startTypes
	}
	return f.endTypes
}

// ValidateModule performs static W3C WebAssembly 1.0 bytecode and module validation (Appendix A),
// checking operand stack types, polymorphic unreachable/br/br_table/return states, structured control frames,
// local/global indices, global mutability, memory presence & natural alignment (2^align <= memop_width),
// direct & indirect call signatures, and function return arities/types before execution.
func ValidateModule(mod *Module) error {
	if mod == nil {
		return fmt.Errorf("%w: nil module", ErrValidation)
	}

	for ti, ft := range mod.Types {
		for _, p := range ft.Params {
			if !isValidValType(p) {
				return fmt.Errorf("%w: invalid param value type 0x%02x in type %d", ErrValidation, byte(p), ti)
			}
		}
		for _, r := range ft.Results {
			if !isValidValType(r) {
				return fmt.Errorf("%w: invalid result value type 0x%02x in type %d", ErrValidation, byte(r), ti)
			}
		}
	}

	for ii, imp := range mod.Imports {
		if int(imp.TypeIdx) >= len(mod.Types) {
			return fmt.Errorf("%w: import %d type index %d out of bounds", ErrValidation, ii, imp.TypeIdx)
		}
	}

	if len(mod.FuncTypeIdxs) != len(mod.Codes) {
		return fmt.Errorf("%w: function count (%d) != code count (%d)", ErrValidation, len(mod.FuncTypeIdxs), len(mod.Codes))
	}
	for fi, tIdx := range mod.FuncTypeIdxs {
		if int(tIdx) >= len(mod.Types) {
			return fmt.Errorf("%w: function %d type index %d out of bounds", ErrValidation, fi, tIdx)
		}
	}

	if mod.HasTable && mod.TableHasMax && mod.TableMin > mod.TableMax {
		return fmt.Errorf("%w: table min (%d) > max (%d)", ErrValidation, mod.TableMin, mod.TableMax)
	}

	if mod.HasMemory {
		if mod.MemoryMin > 65536 || (mod.MemoryHasMax && (mod.MemoryMin > mod.MemoryMax || mod.MemoryMax > 65536)) {
			return fmt.Errorf("%w: invalid memory limits min=%d max=%d", ErrValidation, mod.MemoryMin, mod.MemoryMax)
		}
	}

	for gi, g := range mod.Globals {
		if !isValidValType(g.Type) {
			return fmt.Errorf("%w: global %d has invalid value type 0x%02x", ErrValidation, gi, byte(g.Type))
		}
	}

	totalFuncs := len(mod.Imports) + len(mod.Codes)

	for name, exp := range mod.Exports {
		switch exp.Kind {
		case ExportFunc:
			if int(exp.Index) >= totalFuncs {
				return fmt.Errorf("%w: export %q func index %d out of bounds", ErrValidation, name, exp.Index)
			}
		case ExportTable:
			if !mod.HasTable || exp.Index != 0 {
				return fmt.Errorf("%w: export %q table index %d invalid", ErrValidation, name, exp.Index)
			}
		case ExportMemory:
			if !mod.HasMemory || exp.Index != 0 {
				return fmt.Errorf("%w: export %q memory index %d invalid", ErrValidation, name, exp.Index)
			}
		case ExportGlobal:
			if int(exp.Index) >= len(mod.Globals) {
				return fmt.Errorf("%w: export %q global index %d out of bounds", ErrValidation, name, exp.Index)
			}
		default:
			return fmt.Errorf("%w: export %q unknown kind 0x%02x", ErrValidation, name, byte(exp.Kind))
		}
	}

	for ei, es := range mod.ElementSegments {
		if !mod.HasTable || es.TableIdx != 0 {
			return fmt.Errorf("%w: element segment %d requires table 0", ErrValidation, ei)
		}
		for _, fnIdx := range es.FuncIdxs {
			if int(fnIdx) >= totalFuncs {
				return fmt.Errorf("%w: element segment %d func index %d out of bounds", ErrValidation, ei, fnIdx)
			}
		}
	}

	for di := range mod.DataSegments {
		if !mod.HasMemory {
			return fmt.Errorf("%w: data segment %d requires linear memory", ErrValidation, di)
		}
	}

	var st validatorState
	for ci, body := range mod.Codes {
		sig := mod.Types[mod.FuncTypeIdxs[ci]]
		if err := st.validateFunctionBody(mod, ci, sig, body); err != nil {
			return err
		}
	}
	return nil
}

var (
	singleValI32 = [...]ValType{ValI32}
	singleValI64 = [...]ValType{ValI64}
	singleValF32 = [...]ValType{ValF32}
	singleValF64 = [...]ValType{ValF64}
)

func decodeBlockEndTypes(bt byte) ([]ValType, error) {
	switch bt {
	case BlockEmptyType:
		return nil, nil
	case byte(ValI32):
		return singleValI32[:], nil
	case byte(ValI64):
		return singleValI64[:], nil
	case byte(ValF32):
		return singleValF32[:], nil
	case byte(ValF64):
		return singleValF64[:], nil
	default:
		return nil, fmt.Errorf("%w: invalid block result type 0x%02x", ErrValidation, bt)
	}
}

type validatorState struct {
	localBuf  [64]ValType
	valBuf    [128]ValType
	ctrlBuf   [32]valCtrlFrame
	locals    []ValType
	valStack  []ValType
	ctrlStack []valCtrlFrame
	defIdx    int
}

func (s *validatorState) reset(defIdx int) {
	s.defIdx = defIdx
	if s.locals == nil {
		s.locals = s.localBuf[:0]
	} else {
		s.locals = s.locals[:0]
	}
	if s.valStack == nil {
		s.valStack = s.valBuf[:0]
	} else {
		s.valStack = s.valStack[:0]
	}
	if s.ctrlStack == nil {
		s.ctrlStack = s.ctrlBuf[:0]
	} else {
		s.ctrlStack = s.ctrlStack[:0]
	}
}

func (s *validatorState) push1(t ValType) {
	s.valStack = append(s.valStack, t)
}

func (s *validatorState) pushVals(ts []ValType) {
	s.valStack = append(s.valStack, ts...)
}

func (s *validatorState) popVal() (ValType, error) {
	if len(s.ctrlStack) == 0 {
		return 0, fmt.Errorf("%w: func %d empty control stack", ErrValidation, s.defIdx)
	}
	top := s.ctrlStack[len(s.ctrlStack)-1]
	if len(s.valStack) == top.height {
		if top.unreachable {
			return valUnknown, nil
		}
		return 0, fmt.Errorf("%w: func %d operand stack underflow", ErrValidation, s.defIdx)
	}
	v := s.valStack[len(s.valStack)-1]
	s.valStack = s.valStack[:len(s.valStack)-1]
	return v, nil
}

func (s *validatorState) popExpect(expect ValType) (ValType, error) {
	actual, err := s.popVal()
	if err != nil {
		return 0, err
	}
	if actual == valUnknown {
		return expect, nil
	}
	if expect == valUnknown {
		return actual, nil
	}
	if actual != expect {
		return 0, fmt.Errorf("%w: func %d type mismatch: expected 0x%02x, got 0x%02x", ErrValidation, s.defIdx, byte(expect), byte(actual))
	}
	return actual, nil
}

func (s *validatorState) pop1(expect ValType) error {
	_, err := s.popExpect(expect)
	return err
}

func (s *validatorState) pop2(e1, e2 ValType) error {
	if _, err := s.popExpect(e2); err != nil {
		return err
	}
	_, err := s.popExpect(e1)
	return err
}

func (s *validatorState) pop3(e1, e2, e3 ValType) error {
	if _, err := s.popExpect(e3); err != nil {
		return err
	}
	if _, err := s.popExpect(e2); err != nil {
		return err
	}
	_, err := s.popExpect(e1)
	return err
}

func (s *validatorState) popVals(expects []ValType) error {
	for i := len(expects) - 1; i >= 0; i-- {
		if _, err := s.popExpect(expects[i]); err != nil {
			return err
		}
	}
	return nil
}

func (s *validatorState) pushCtrl(opcode byte, in, out []ValType) {
	s.ctrlStack = append(s.ctrlStack, valCtrlFrame{
		opcode:     opcode,
		startTypes: in,
		endTypes:   out,
		height:     len(s.valStack),
	})
	s.pushVals(in)
}

func (s *validatorState) popCtrl() (valCtrlFrame, error) {
	if len(s.ctrlStack) == 0 {
		return valCtrlFrame{}, fmt.Errorf("%w: func %d unexpected end with empty control stack", ErrValidation, s.defIdx)
	}
	frame := s.ctrlStack[len(s.ctrlStack)-1]
	if err := s.popVals(frame.endTypes); err != nil {
		return valCtrlFrame{}, err
	}
	if len(s.valStack) != frame.height {
		return valCtrlFrame{}, fmt.Errorf("%w: func %d stack height mismatch at block end: have %d, want %d", ErrValidation, s.defIdx, len(s.valStack), frame.height)
	}
	s.ctrlStack = s.ctrlStack[:len(s.ctrlStack)-1]
	return frame, nil
}

func (s *validatorState) markUnreachable() {
	top := &s.ctrlStack[len(s.ctrlStack)-1]
	s.valStack = s.valStack[:top.height]
	top.unreachable = true
}

func checkMemArg(hasMemory bool, defIdx int, code []byte, pc int, maxAlignLog2 uint32) (int, error) {
	if !hasMemory {
		return 0, fmt.Errorf("%w: func %d memory instruction without declared memory", ErrValidation, defIdx)
	}
	align, n1, err := decodeULEB128Slice(code[pc:])
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if align > maxAlignLog2 {
		return 0, fmt.Errorf("%w: func %d alignment 2^%d exceeds natural access width 2^%d", ErrValidation, defIdx, align, maxAlignLog2)
	}
	_, n2, err := decodeULEB128Slice(code[pc+n1:])
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	return pc + n1 + n2, nil
}

func (s *validatorState) validateFunctionBody(mod *Module, defIdx int, sig FuncType, body CodeBody) error {
	for li, lt := range body.Locals {
		if !isValidValType(lt) {
			return fmt.Errorf("%w: func %d local %d invalid type 0x%02x", ErrValidation, defIdx, li, byte(lt))
		}
	}
	s.reset(defIdx)
	s.locals = append(s.locals, sig.Params...)
	s.locals = append(s.locals, body.Locals...)
	localTypes := s.locals

	code := body.Code
	if len(code) == 0 {
		return fmt.Errorf("%w: func %d empty code body", ErrValidation, defIdx)
	}

	s.pushCtrl(opFuncFrame, nil, sig.Results)

	pc := 0
	for pc < len(code) {
		if len(s.ctrlStack) == 0 {
			return fmt.Errorf("%w: func %d trailing instructions after function end", ErrValidation, defIdx)
		}
		op := code[pc]
		pc++

		switch op {
		case OpUnreachable:
			s.markUnreachable()

		case OpNop:
			// valid no-op

		case OpBlock, OpLoop:
			if pc >= len(code) {
				return fmt.Errorf("%w: func %d truncated block header", ErrValidation, defIdx)
			}
			endTypes, err := decodeBlockEndTypes(code[pc])
			if err != nil {
				return err
			}
			pc++
			s.pushCtrl(op, nil, endTypes)

		case OpIf:
			if pc >= len(code) {
				return fmt.Errorf("%w: func %d truncated if header", ErrValidation, defIdx)
			}
			endTypes, err := decodeBlockEndTypes(code[pc])
			if err != nil {
				return err
			}
			pc++
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			s.pushCtrl(OpIf, nil, endTypes)

		case OpElse:
			frame, err := s.popCtrl()
			if err != nil {
				return err
			}
			if frame.opcode != OpIf {
				return fmt.Errorf("%w: func %d else without matching if", ErrValidation, defIdx)
			}
			s.pushCtrl(OpElse, frame.startTypes, frame.endTypes)

		case OpEnd:
			frame, err := s.popCtrl()
			if err != nil {
				return err
			}
			if frame.opcode == OpIf && len(frame.endTypes) != len(frame.startTypes) {
				return fmt.Errorf("%w: func %d one-armed if without else cannot produce result values", ErrValidation, defIdx)
			}
			if len(s.ctrlStack) > 0 {
				s.pushVals(frame.endTypes)
			}

		case OpBr:
			depth, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			if int(depth) >= len(s.ctrlStack) {
				return fmt.Errorf("%w: func %d br depth %d out of range", ErrValidation, defIdx, depth)
			}
			lt := s.ctrlStack[len(s.ctrlStack)-1-int(depth)].labelTypes()
			if err := s.popVals(lt); err != nil {
				return err
			}
			s.markUnreachable()

		case OpBrIf:
			depth, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			if int(depth) >= len(s.ctrlStack) {
				return fmt.Errorf("%w: func %d br_if depth %d out of range", ErrValidation, defIdx, depth)
			}
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			lt := s.ctrlStack[len(s.ctrlStack)-1-int(depth)].labelTypes()
			if err := s.popVals(lt); err != nil {
				return err
			}
			s.pushVals(lt)

		case OpBrTable:
			vecLen, n0, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n0
			if uint64(vecLen) > uint64(len(code)-pc) {
				return fmt.Errorf("%w: func %d truncated br_table targets", ErrValidation, defIdx)
			}
			var depthBuf [32]uint32
			var depths []uint32
			if uint64(vecLen)+1 <= uint64(len(depthBuf)) {
				depths = depthBuf[:vecLen+1]
			} else {
				depths = make([]uint32, uint64(vecLen)+1)
			}
			for i := uint64(0); i <= uint64(vecLen); i++ {
				d, nl, err := decodeULEB128Slice(code[pc:])
				if err != nil {
					return fmt.Errorf("%w: %v", ErrValidation, err)
				}
				pc += nl
				if int(d) >= len(s.ctrlStack) {
					return fmt.Errorf("%w: func %d br_table depth %d out of range", ErrValidation, defIdx, d)
				}
				depths[i] = d
			}
			defaultTypes := s.ctrlStack[len(s.ctrlStack)-1-int(depths[vecLen])].labelTypes()
			for i := uint64(0); i < uint64(vecLen); i++ {
				lt := s.ctrlStack[len(s.ctrlStack)-1-int(depths[i])].labelTypes()
				if len(lt) != len(defaultTypes) {
					return fmt.Errorf("%w: func %d br_table label arity mismatch", ErrValidation, defIdx)
				}
				for k := range lt {
					if lt[k] != defaultTypes[k] {
						return fmt.Errorf("%w: func %d br_table label type mismatch", ErrValidation, defIdx)
					}
				}
			}
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			if err := s.popVals(defaultTypes); err != nil {
				return err
			}
			s.markUnreachable()

		case OpReturn:
			if err := s.popVals(s.ctrlStack[0].endTypes); err != nil {
				return err
			}
			s.markUnreachable()

		case OpCall:
			calleeIdx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			calleeSig, ok := mod.funcSignature(calleeIdx)
			if !ok {
				return fmt.Errorf("%w: func %d call target %d out of bounds", ErrValidation, defIdx, calleeIdx)
			}
			if err := s.popVals(calleeSig.Params); err != nil {
				return err
			}
			s.pushVals(calleeSig.Results)

		case OpCallIndirect:
			typeIdx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			if pc >= len(code) {
				return fmt.Errorf("%w: func %d truncated call_indirect", ErrValidation, defIdx)
			}
			tblIdx := code[pc]
			pc++
			if !mod.HasTable || tblIdx != 0 {
				return fmt.Errorf("%w: func %d call_indirect requires table 0", ErrValidation, defIdx)
			}
			if int(typeIdx) >= len(mod.Types) {
				return fmt.Errorf("%w: func %d call_indirect type index %d out of bounds", ErrValidation, defIdx, typeIdx)
			}
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			calleeSig := mod.Types[typeIdx]
			if err := s.popVals(calleeSig.Params); err != nil {
				return err
			}
			s.pushVals(calleeSig.Results)

		case OpDrop:
			if _, err := s.popVal(); err != nil {
				return err
			}

		case OpSelect:
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			t2, err := s.popVal()
			if err != nil {
				return err
			}
			t1, err := s.popVal()
			if err != nil {
				return err
			}
			if t1 != valUnknown && t2 != valUnknown && t1 != t2 {
				return fmt.Errorf("%w: func %d select operand types 0x%02x and 0x%02x do not match", ErrValidation, defIdx, byte(t1), byte(t2))
			}
			if t1 == valUnknown {
				s.push1(t2)
			} else {
				s.push1(t1)
			}

		case OpLocalGet:
			idx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			if int(idx) >= len(localTypes) {
				return fmt.Errorf("%w: func %d local.get index %d out of bounds", ErrValidation, defIdx, idx)
			}
			s.push1(localTypes[idx])

		case OpLocalSet:
			idx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			if int(idx) >= len(localTypes) {
				return fmt.Errorf("%w: func %d local.set index %d out of bounds", ErrValidation, defIdx, idx)
			}
			if err := s.pop1(localTypes[idx]); err != nil {
				return err
			}

		case OpLocalTee:
			idx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			if int(idx) >= len(localTypes) {
				return fmt.Errorf("%w: func %d local.tee index %d out of bounds", ErrValidation, defIdx, idx)
			}
			vt := localTypes[idx]
			if err := s.pop1(vt); err != nil {
				return err
			}
			s.push1(vt)

		case OpGlobalGet:
			idx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			if int(idx) >= len(mod.Globals) {
				return fmt.Errorf("%w: func %d global.get index %d out of bounds", ErrValidation, defIdx, idx)
			}
			s.push1(mod.Globals[idx].Type)

		case OpGlobalSet:
			idx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			if int(idx) >= len(mod.Globals) {
				return fmt.Errorf("%w: func %d global.set index %d out of bounds", ErrValidation, defIdx, idx)
			}
			if !mod.Globals[idx].Mutable {
				return fmt.Errorf("%w: func %d global.set on immutable global %d", ErrValidation, defIdx, idx)
			}
			if err := s.pop1(mod.Globals[idx].Type); err != nil {
				return err
			}

		case OpI32Load:
			nextPC, err := checkMemArg(mod.HasMemory, defIdx, code, pc, 2)
			if err != nil {
				return err
			}
			pc = nextPC
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpI64Load:
			nextPC, err := checkMemArg(mod.HasMemory, defIdx, code, pc, 3)
			if err != nil {
				return err
			}
			pc = nextPC
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			s.push1(ValI64)

		case OpI32Load8S, OpI32Load8U:
			nextPC, err := checkMemArg(mod.HasMemory, defIdx, code, pc, 0)
			if err != nil {
				return err
			}
			pc = nextPC
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpI32Store:
			nextPC, err := checkMemArg(mod.HasMemory, defIdx, code, pc, 2)
			if err != nil {
				return err
			}
			pc = nextPC
			if err := s.pop2(ValI32, ValI32); err != nil {
				return err
			}

		case OpI64Store:
			nextPC, err := checkMemArg(mod.HasMemory, defIdx, code, pc, 3)
			if err != nil {
				return err
			}
			pc = nextPC
			if err := s.pop2(ValI32, ValI64); err != nil {
				return err
			}

		case OpI32Store8:
			nextPC, err := checkMemArg(mod.HasMemory, defIdx, code, pc, 0)
			if err != nil {
				return err
			}
			pc = nextPC
			if err := s.pop2(ValI32, ValI32); err != nil {
				return err
			}

		case OpMemorySize:
			if !mod.HasMemory || pc >= len(code) || code[pc] != 0x00 {
				return fmt.Errorf("%w: func %d invalid memory.size", ErrValidation, defIdx)
			}
			pc++
			s.push1(ValI32)

		case OpMemoryGrow:
			if !mod.HasMemory || pc >= len(code) || code[pc] != 0x00 {
				return fmt.Errorf("%w: func %d invalid memory.grow", ErrValidation, defIdx)
			}
			pc++
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpI32Const:
			_, n, err := decodeSLEB128Slice(code[pc:], 32)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			s.push1(ValI32)

		case OpI64Const:
			_, n, err := decodeSLEB128Slice(code[pc:], 64)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += n
			s.push1(ValI64)

		case OpF32Const:
			if pc+4 > len(code) {
				return fmt.Errorf("%w: func %d truncated f32.const", ErrValidation, defIdx)
			}
			pc += 4
			s.push1(ValF32)

		case OpF64Const:
			if pc+8 > len(code) {
				return fmt.Errorf("%w: func %d truncated f64.const", ErrValidation, defIdx)
			}
			pc += 8
			s.push1(ValF64)

		case OpI32Eqz:
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpI32Eq, OpI32Ne, OpI32LtS, OpI32LtU, OpI32GtS, OpI32GtU, OpI32LeS, OpI32LeU, OpI32GeS, OpI32GeU:
			if err := s.pop2(ValI32, ValI32); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpI64Eqz:
			if err := s.pop1(ValI64); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpI64Eq, OpI64Ne, OpI64LtS, OpI64GtS, OpI64LeS, OpI64GeS:
			if err := s.pop2(ValI64, ValI64); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpF64Eq, OpF64Ne, OpF64Lt, OpF64Gt, OpF64Le, OpF64Ge:
			if err := s.pop2(ValF64, ValF64); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpI32Add, OpI32Sub, OpI32Mul, OpI32DivS, OpI32DivU, OpI32RemS, OpI32RemU, OpI32And, OpI32Or, OpI32Xor, OpI32Shl, OpI32ShrS, OpI32ShrU:
			if err := s.pop2(ValI32, ValI32); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpI64Add, OpI64Sub, OpI64Mul, OpI64DivS, OpI64And, OpI64Or, OpI64Xor:
			if err := s.pop2(ValI64, ValI64); err != nil {
				return err
			}
			s.push1(ValI64)

		case OpF64Add, OpF64Sub, OpF64Mul, OpF64Div:
			if err := s.pop2(ValF64, ValF64); err != nil {
				return err
			}
			s.push1(ValF64)

		case OpI32WrapI64:
			if err := s.pop1(ValI64); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpI32TruncF64S:
			if err := s.pop1(ValF64); err != nil {
				return err
			}
			s.push1(ValI32)

		case OpI64ExtendI32S, OpI64ExtendI32U:
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			s.push1(ValI64)

		case OpF64ConvertI32S:
			if err := s.pop1(ValI32); err != nil {
				return err
			}
			s.push1(ValF64)

		case OpF64ConvertI64S:
			if err := s.pop1(ValI64); err != nil {
				return err
			}
			s.push1(ValF64)

		case OpPrefixFC:
			subOp, nSub, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrValidation, err)
			}
			pc += nSub
			switch subOp {
			case BulkOpMemoryCopy:
				if !mod.HasMemory || pc+2 > len(code) || code[pc] != 0x00 || code[pc+1] != 0x00 {
					return fmt.Errorf("%w: func %d invalid memory.copy", ErrValidation, defIdx)
				}
				pc += 2
				if err := s.pop3(ValI32, ValI32, ValI32); err != nil {
					return err
				}
			case BulkOpMemoryFill:
				if !mod.HasMemory || pc+1 > len(code) || code[pc] != 0x00 {
					return fmt.Errorf("%w: func %d invalid memory.fill", ErrValidation, defIdx)
				}
				pc += 1
				if err := s.pop3(ValI32, ValI32, ValI32); err != nil {
					return err
				}
			default:
				return fmt.Errorf("%w: func %d unknown 0xfc sub-opcode 0x%x", ErrValidation, defIdx, subOp)
			}

		default:
			return fmt.Errorf("%w: func %d unsupported opcode 0x%02x", ErrValidation, defIdx, op)
		}
	}

	if len(s.ctrlStack) != 0 {
		return fmt.Errorf("%w: func %d unclosed control frame(s) at end of bytecode", ErrValidation, defIdx)
	}
	return nil
}

// =============================================================================
// ModuleBuilder Table / Element / Bulk-Memory / Indirect-Call Helpers
// =============================================================================

// WithTable configures the module's Section 4 funcref table limits.
// If maxEntries > 0 (or minEntries == 0 && maxEntries == 0 is unbounded unless maxEntries > 0), max bound is encoded when maxEntries >= minEntries && maxEntries > 0.
func (b *ModuleBuilder) WithTable(minEntries, maxEntries uint32) *ModuleBuilder {
	b.hasTable = true
	b.tableMin = minEntries
	b.tableMax = maxEntries
	b.tableHasMax = maxEntries > 0
	return b
}

// AddElementSegment appends an active Section 9 funcref table initialization segment at offset.
func (b *ModuleBuilder) AddElementSegment(offset uint32, funcIdxs []uint32) *ModuleBuilder {
	b.elementSegments = append(b.elementSegments, ElementSegment{
		TableIdx: 0,
		Offset:   offset,
		FuncIdxs: append([]uint32(nil), funcIdxs...),
	})
	return b
}

// AddType registers a FuncType in Section 1 and returns its type index (for use with CallIndirect).
func (b *ModuleBuilder) AddType(params, results []ValType) uint32 {
	cand := FuncType{
		Params:  append([]ValType(nil), params...),
		Results: append([]ValType(nil), results...),
	}
	for i, existing := range b.types {
		if funcTypesEqual(existing, cand) {
			return uint32(i)
		}
	}
	idx := uint32(len(b.types))
	b.types = append(b.types, cand)
	return idx
}

// CallIndirect encodes OpCallIndirect (0x11) followed by ULEB128(typeIdx) and table index 0x00.
func CallIndirect(typeIdx uint32) []byte {
	out := make([]byte, 0, 7)
	out = append(out, OpCallIndirect)
	out = append(out, EncodeULEB128(typeIdx)...)
	out = append(out, 0x00)
	return out
}

// MemoryCopy encodes the bulk-memory `memory.copy` instruction (0xfc 0x0a 0x00 0x00).
func MemoryCopy() []byte {
	return []byte{OpPrefixFC, byte(BulkOpMemoryCopy), 0x00, 0x00}
}

// MemoryFill encodes the bulk-memory `memory.fill` instruction (0xfc 0x0b 0x00).
func MemoryFill() []byte {
	return []byte{OpPrefixFC, byte(BulkOpMemoryFill), 0x00}
}

// =============================================================================
// Instant Deterministic Sandbox Snapshot & Restore
// =============================================================================

// InstanceSnapshot captures linear memory, mutable globals, funcref table entries, and bump allocator state
// sealed by a canonical SHA-256 digest for instant deterministic reset between tenant invocations.
type InstanceSnapshot struct {
	ModuleSHA256 string   `json:"module_sha256"`
	Memory       []byte   `json:"memory"`
	Globals      []uint64 `json:"globals"`
	Table        []int32  `json:"table,omitempty"`
	BumpPtr      uint32   `json:"bump_ptr"`
	Digest       [32]byte `json:"digest"`
	sealedDigest [32]byte
}

func computeSnapshotDigest(modSHA string, mem []byte, globals []uint64, table []int32, bumpPtr uint32) [32]byte {
	h := sha256.New()
	h.Write([]byte("rawgo-wasm-snapshot-v1\x00"))
	h.Write([]byte(modSHA))
	var b8 [8]byte
	binary.LittleEndian.PutUint64(b8[:], uint64(len(mem)))
	h.Write(b8[:])
	h.Write(mem)

	binary.LittleEndian.PutUint64(b8[:], uint64(len(globals)))
	h.Write(b8[:])
	for _, g := range globals {
		binary.LittleEndian.PutUint64(b8[:], g)
		h.Write(b8[:])
	}

	binary.LittleEndian.PutUint64(b8[:], uint64(len(table)))
	h.Write(b8[:])
	var b4 [4]byte
	for _, entry := range table {
		binary.LittleEndian.PutUint32(b4[:], uint32(entry))
		h.Write(b4[:])
	}

	binary.LittleEndian.PutUint32(b4[:], bumpPtr)
	h.Write(b4[:])

	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// VerifyDigest recomputes the full SHA-256 over the snapshot's memory, globals, and table
// to verify external or serialized snapshot integrity.
func (s *InstanceSnapshot) VerifyDigest() error {
	if s == nil || s.Digest == ([32]byte{}) {
		return ErrInvalidSnapshot
	}
	got := computeSnapshotDigest(s.ModuleSHA256, s.Memory, s.Globals, s.Table, s.BumpPtr)
	if got != s.Digest {
		return ErrInvalidSnapshot
	}
	return nil
}

// CaptureSnapshot captures a deterministic copy of the instance's linear memory, globals, and funcref table
// with a SHA-256 state digest.
func (inst *Instance) CaptureSnapshot() (*InstanceSnapshot, error) {
	if inst == nil || inst.mod == nil {
		return nil, ErrInvalidSnapshot
	}
	inst.mu.Lock()
	defer inst.mu.Unlock()

	memCopy := make([]byte, len(inst.memory))
	copy(memCopy, inst.memory)

	globCopy := make([]uint64, len(inst.globals))
	copy(globCopy, inst.globals)

	var tblCopy []int32
	if len(inst.table) > 0 {
		tblCopy = make([]int32, len(inst.table))
		copy(tblCopy, inst.table)
	}

	digest := computeSnapshotDigest(inst.mod.SHA256, memCopy, globCopy, tblCopy, inst.bumpPtr)
	return &InstanceSnapshot{
		ModuleSHA256: inst.mod.SHA256,
		Memory:       memCopy,
		Globals:      globCopy,
		Table:        tblCopy,
		BumpPtr:      inst.bumpPtr,
		Digest:       digest,
		sealedDigest: digest,
	}, nil
}

// RestoreSnapshot resets the instance's linear memory, mutable globals, funcref table, fuel, and output buffers
// in-place with zero heap allocations when memory capacity already accommodates the snapshot.
func (inst *Instance) RestoreSnapshot(snap *InstanceSnapshot) error {
	if inst == nil || inst.mod == nil || snap == nil {
		return ErrInvalidSnapshot
	}
	if snap.ModuleSHA256 != inst.mod.SHA256 || snap.Digest == ([32]byte{}) {
		return ErrInvalidSnapshot
	}
	if snap.sealedDigest != ([32]byte{}) && snap.Digest != snap.sealedDigest {
		return ErrInvalidSnapshot
	}
	if len(snap.Globals) != len(inst.mod.Globals) {
		return ErrInvalidSnapshot
	}
	if len(snap.Memory)%PageSize != 0 || uint32(len(snap.Memory)/PageSize) > inst.cfg.MaxMemoryPages {
		return ErrInvalidSnapshot
	}
	if inst.mod.HasTable && len(snap.Table) < int(inst.mod.TableMin) {
		return ErrInvalidSnapshot
	}

	inst.mu.Lock()
	defer inst.mu.Unlock()

	if cap(inst.memory) >= len(snap.Memory) {
		inst.memory = inst.memory[:len(snap.Memory)]
	} else {
		inst.memory = make([]byte, len(snap.Memory))
	}
	copy(inst.memory, snap.Memory)

	for i, decl := range inst.mod.Globals {
		if decl.Mutable {
			inst.globals[i] = snap.Globals[i]
		} else {
			inst.globals[i] = decl.InitVal
		}
	}

	if len(snap.Table) > 0 {
		if cap(inst.table) >= len(snap.Table) {
			inst.table = inst.table[:len(snap.Table)]
		} else {
			inst.table = make([]int32, len(snap.Table))
		}
		copy(inst.table, snap.Table)
	} else if !inst.mod.HasTable {
		inst.table = nil
	}

	inst.bumpPtr = snap.BumpPtr
	inst.fuelUsed = 0
	inst.logs = inst.logs[:0]
	inst.stdout.Reset()
	return nil
}
