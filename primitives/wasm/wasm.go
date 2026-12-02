package wasm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalidMagic is returned when a binary does not begin with \x00asm\x01\x00\x00\x00.
	ErrInvalidMagic = errors.New("wasm: invalid binary magic or version header")
	// ErrMalformedModule is returned when a Wasm section or LEB128 value is malformed.
	ErrMalformedModule = errors.New("wasm: malformed binary module")
	// ErrExportNotFound is returned when invoking an unknown exported function.
	ErrExportNotFound = errors.New("wasm: exported function not found")
	// ErrFuelExhausted is returned when execution exceeds the configured deterministic fuel limit.
	ErrFuelExhausted = errors.New("wasm: instruction fuel budget exhausted")
	// ErrMemoryOutOfBounds is returned when a load/store or host memory access exceeds linear memory bounds.
	ErrMemoryOutOfBounds = errors.New("wasm: linear memory access out of bounds")
	// ErrTrapUnreachable is returned when the Wasm unreachable opcode (0x00) or division by zero traps.
	ErrTrapUnreachable = errors.New("wasm: execution trapped (unreachable or division by zero)")
	// ErrCapabilityDenied is returned when a Wasm module invokes a host import not permitted by SandboxConfig.
	ErrCapabilityDenied = errors.New("wasm: host capability import denied by sandbox policy")
	// ErrPluginNotFound is returned when looking up an unregistered plugin in Runtime.
	ErrPluginNotFound = errors.New("wasm: plugin not found")
)

// PageSize is the standard WebAssembly linear memory page size (64 KiB = 65,536 bytes).
const PageSize = 65536

// ValType represents a WebAssembly value type byte.
type ValType byte

const (
	ValI32 ValType = 0x7f
	ValI64 ValType = 0x7e
	ValF32 ValType = 0x7d
	ValF64 ValType = 0x7c
)

// Opcodes for WebAssembly 1.0 MVP bytecode.
const (
	OpUnreachable byte = 0x00
	OpNop         byte = 0x01
	OpBlock       byte = 0x02
	OpLoop        byte = 0x03
	OpIf          byte = 0x04
	OpElse        byte = 0x05
	OpEnd         byte = 0x0b
	OpBr          byte = 0x0c
	OpBrIf        byte = 0x0d
	OpReturn      byte = 0x0f
	OpCall        byte = 0x10
	OpDrop        byte = 0x1a
	OpSelect      byte = 0x1b

	OpLocalGet  byte = 0x20
	OpLocalSet  byte = 0x21
	OpLocalTee  byte = 0x22
	OpGlobalGet byte = 0x23
	OpGlobalSet byte = 0x24

	OpI32Load   byte = 0x28
	OpI64Load   byte = 0x29
	OpI32Load8S byte = 0x2c
	OpI32Load8U byte = 0x2d
	OpI32Store  byte = 0x36
	OpI64Store  byte = 0x37
	OpI32Store8 byte = 0x3a

	OpMemorySize byte = 0x3f
	OpMemoryGrow byte = 0x40

	OpI32Const byte = 0x41
	OpI64Const byte = 0x42
	OpF32Const byte = 0x43
	OpF64Const byte = 0x44

	OpI32Eqz byte = 0x45
	OpI32Eq  byte = 0x46
	OpI32Ne  byte = 0x47
	OpI32LtS byte = 0x48
	OpI32LtU byte = 0x49
	OpI32GtS byte = 0x4a
	OpI32GtU byte = 0x4b
	OpI32LeS byte = 0x4c
	OpI32LeU byte = 0x4d
	OpI32GeS byte = 0x4e
	OpI32GeU byte = 0x4f

	OpI64Eqz byte = 0x50
	OpI64Eq  byte = 0x51
	OpI64Ne  byte = 0x52
	OpI64LtS byte = 0x53
	OpI64GtS byte = 0x55
	OpI64LeS byte = 0x57
	OpI64GeS byte = 0x59

	OpF64Eq byte = 0x61
	OpF64Ne byte = 0x62
	OpF64Lt byte = 0x63
	OpF64Gt byte = 0x64
	OpF64Le byte = 0x65
	OpF64Ge byte = 0x66

	OpI32Add  byte = 0x6a
	OpI32Sub  byte = 0x6b
	OpI32Mul  byte = 0x6c
	OpI32DivS byte = 0x6d
	OpI32DivU byte = 0x6e
	OpI32RemS byte = 0x6f
	OpI32RemU byte = 0x70
	OpI32And  byte = 0x71
	OpI32Or   byte = 0x72
	OpI32Xor  byte = 0x73
	OpI32Shl  byte = 0x74
	OpI32ShrS byte = 0x75
	OpI32ShrU byte = 0x76

	OpI64Add  byte = 0x7c
	OpI64Sub  byte = 0x7d
	OpI64Mul  byte = 0x7e
	OpI64DivS byte = 0x7f
	OpI64And  byte = 0x83
	OpI64Or   byte = 0x84
	OpI64Xor  byte = 0x85

	OpF64Add byte = 0xa0
	OpF64Sub byte = 0xa1
	OpF64Mul byte = 0xa2
	OpF64Div byte = 0xa3

	OpI32WrapI64    byte = 0xa7
	OpI32TruncF64S  byte = 0xaa
	OpI64ExtendI32S byte = 0xac
	OpI64ExtendI32U byte = 0xad
	OpF64ConvertI32S byte = 0xb7
	OpF64ConvertI64S byte = 0xb9
)

// BlockEmptyType indicates a block/loop/if with no result value.
const BlockEmptyType byte = 0x40

// FuncType describes a Wasm function signature.
type FuncType struct {
	Params  []ValType `json:"params"`
	Results []ValType `json:"results"`
}

// ImportDesc describes an imported host function.
type ImportDesc struct {
	Module  string   `json:"module"`
	Name    string   `json:"name"`
	TypeIdx uint32   `json:"type_idx"`
	Sig     FuncType `json:"sig"`
}

// ExportKind identifies the kind of a Wasm export.
type ExportKind byte

const (
	ExportFunc   ExportKind = 0x00
	ExportTable  ExportKind = 0x01
	ExportMemory ExportKind = 0x02
	ExportGlobal ExportKind = 0x03
)

// ExportDesc describes an exported function, memory, or global.
type ExportDesc struct {
	Name  string     `json:"name"`
	Kind  ExportKind `json:"kind"`
	Index uint32     `json:"index"`
}

// GlobalDecl describes a module-level global variable.
type GlobalDecl struct {
	Type    ValType `json:"type"`
	Mutable bool    `json:"mutable"`
	InitVal uint64  `json:"init_val"`
}

// CodeBody holds the locals and raw bytecode of a defined function.
type CodeBody struct {
	Locals   []ValType `json:"locals"`
	Code     []byte    `json:"code"`
	targets  bool
	endPC    []int32
	elsePC   []int32
	parseErr error
}

// DataSegment represents an active linear memory initialization segment.
type DataSegment struct {
	Offset uint32 `json:"offset"`
	Bytes  []byte `json:"bytes"`
}

// Module is a parsed, validated WebAssembly 1.0 binary module.
type Module struct {
	SHA256          string                `json:"sha256"`
	SizeBytes       int                   `json:"size_bytes"`
	Types           []FuncType            `json:"types"`
	Imports         []ImportDesc          `json:"imports"`
	FuncTypeIdxs    []uint32              `json:"func_type_idxs"`
	HasTable        bool                  `json:"has_table"`
	TableMin        uint32                `json:"table_min"`
	TableMax        uint32                `json:"table_max"`
	TableHasMax     bool                  `json:"table_has_max"`
	MemoryMin       uint32                `json:"memory_min"`
	MemoryMax       uint32                `json:"memory_max"`
	MemoryHasMax    bool                  `json:"memory_has_max"`
	HasMemory       bool                  `json:"has_memory"`
	Globals         []GlobalDecl          `json:"globals"`
	Exports         map[string]ExportDesc `json:"exports"`
	ElementSegments []ElementSegment      `json:"element_segments,omitempty"`
	Codes           []CodeBody            `json:"codes"`
	DataSegments    []DataSegment         `json:"data_segments"`
}

// ParseModule decodes and validates a standard WebAssembly 1.0 binary module (\x00asm\x01\x00\x00\x00).
func ParseModule(raw []byte) (*Module, error) {
	if len(raw) < 8 {
		return nil, ErrInvalidMagic
	}
	if !bytes.Equal(raw[:4], []byte{0x00, 'a', 's', 'm'}) || !bytes.Equal(raw[4:8], []byte{0x01, 0x00, 0x00, 0x00}) {
		return nil, ErrInvalidMagic
	}
	sum := sha256.Sum256(raw)
	mod := &Module{
		SHA256:    hex.EncodeToString(sum[:]),
		SizeBytes: len(raw),
		Exports:   make(map[string]ExportDesc),
	}

	r := bytes.NewReader(raw[8:])
	for r.Len() > 0 {
		secID, err := r.ReadByte()
		if err != nil {
			return nil, ErrMalformedModule
		}
		secLen, err := readULEB128(r)
		if err != nil || int(secLen) > r.Len() {
			return nil, ErrMalformedModule
		}
		secBytes := make([]byte, secLen)
		if _, err := io.ReadFull(r, secBytes); err != nil {
			return nil, ErrMalformedModule
		}
		sr := bytes.NewReader(secBytes)

		switch secID {
		case 0:
			// Custom section: skip
		case 1: // Type section
			count, err := readULEB128(sr)
			if err != nil || uint64(count) > uint64(sr.Len()) {
				return nil, ErrMalformedModule
			}
			for i := uint32(0); i < count; i++ {
				form, err := sr.ReadByte()
				if err != nil || form != 0x60 {
					return nil, ErrMalformedModule
				}
				pCount, err := readULEB128(sr)
				if err != nil || uint64(pCount) > uint64(sr.Len()) {
					return nil, ErrMalformedModule
				}
				params := make([]ValType, pCount)
				for j := uint32(0); j < pCount; j++ {
					b, err := sr.ReadByte()
					if err != nil {
						return nil, ErrMalformedModule
					}
					params[j] = ValType(b)
				}
				rCount, err := readULEB128(sr)
				if err != nil || uint64(rCount) > uint64(sr.Len()) {
					return nil, ErrMalformedModule
				}
				results := make([]ValType, rCount)
				for j := uint32(0); j < rCount; j++ {
					b, err := sr.ReadByte()
					if err != nil {
						return nil, ErrMalformedModule
					}
					results[j] = ValType(b)
				}
				mod.Types = append(mod.Types, FuncType{Params: params, Results: results})
			}

		case 2: // Import section
			count, err := readULEB128(sr)
			if err != nil || uint64(count) > uint64(sr.Len()) {
				return nil, ErrMalformedModule
			}
			for i := uint32(0); i < count; i++ {
				mName, err := readWasmString(sr)
				if err != nil {
					return nil, ErrMalformedModule
				}
				fName, err := readWasmString(sr)
				if err != nil {
					return nil, ErrMalformedModule
				}
				kind, err := sr.ReadByte()
				if err != nil || kind != 0x00 { // function import
					return nil, ErrMalformedModule
				}
				typeIdx, err := readULEB128(sr)
				if err != nil || int(typeIdx) >= len(mod.Types) {
					return nil, ErrMalformedModule
				}
				mod.Imports = append(mod.Imports, ImportDesc{
					Module:  mName,
					Name:    fName,
					TypeIdx: typeIdx,
					Sig:     mod.Types[typeIdx],
				})
			}

		case 3: // Function section
			count, err := readULEB128(sr)
			if err != nil || uint64(count) > uint64(sr.Len()) {
				return nil, ErrMalformedModule
			}
			for i := uint32(0); i < count; i++ {
				tIdx, err := readULEB128(sr)
				if err != nil || int(tIdx) >= len(mod.Types) {
					return nil, ErrMalformedModule
				}
				mod.FuncTypeIdxs = append(mod.FuncTypeIdxs, tIdx)
			}

		case 4: // Table section
			count, err := readULEB128(sr)
			if err != nil || count > 1 {
				return nil, ErrMalformedModule
			}
			for i := uint32(0); i < count; i++ {
				elemType, err := sr.ReadByte()
				if err != nil || elemType != ElemFuncRef {
					return nil, ErrMalformedModule
				}
				flags, err := readULEB128(sr)
				if err != nil {
					return nil, ErrMalformedModule
				}
				minEntries, err := readULEB128(sr)
				if err != nil {
					return nil, ErrMalformedModule
				}
				var maxEntries uint32
				hasMax := (flags & 0x01) != 0
				if hasMax {
					maxEntries, err = readULEB128(sr)
					if err != nil {
						return nil, ErrMalformedModule
					}
				}
				mod.HasTable = true
				mod.TableMin = minEntries
				mod.TableMax = maxEntries
				mod.TableHasMax = hasMax
			}

		case 5: // Memory section
			count, err := readULEB128(sr)
			if err != nil || uint64(count) > uint64(sr.Len()) {
				return nil, ErrMalformedModule
			}
			for i := uint32(0); i < count; i++ {
				flags, err := readULEB128(sr)
				if err != nil {
					return nil, ErrMalformedModule
				}
				minPages, err := readULEB128(sr)
				if err != nil {
					return nil, ErrMalformedModule
				}
				var maxPages uint32
				hasMax := (flags & 0x01) != 0
				if hasMax {
					maxPages, err = readULEB128(sr)
					if err != nil {
						return nil, ErrMalformedModule
					}
				}
				mod.HasMemory = true
				mod.MemoryMin = minPages
				mod.MemoryMax = maxPages
				mod.MemoryHasMax = hasMax
			}

		case 6: // Global section
			count, err := readULEB128(sr)
			if err != nil || uint64(count) > uint64(sr.Len()) {
				return nil, ErrMalformedModule
			}
			for i := uint32(0); i < count; i++ {
				vt, err := sr.ReadByte()
				if err != nil {
					return nil, ErrMalformedModule
				}
				mutByte, err := sr.ReadByte()
				if err != nil {
					return nil, ErrMalformedModule
				}
				initVal, err := evalConstExpr(sr)
				if err != nil {
					return nil, err
				}
				mod.Globals = append(mod.Globals, GlobalDecl{
					Type:    ValType(vt),
					Mutable: mutByte != 0,
					InitVal: initVal,
				})
			}

		case 7: // Export section
			count, err := readULEB128(sr)
			if err != nil || uint64(count) > uint64(sr.Len()) {
				return nil, ErrMalformedModule
			}
			for i := uint32(0); i < count; i++ {
				name, err := readWasmString(sr)
				if err != nil {
					return nil, ErrMalformedModule
				}
				kind, err := sr.ReadByte()
				if err != nil {
					return nil, ErrMalformedModule
				}
				idx, err := readULEB128(sr)
				if err != nil {
					return nil, ErrMalformedModule
				}
				mod.Exports[name] = ExportDesc{
					Name:  name,
					Kind:  ExportKind(kind),
					Index: idx,
				}
			}

		case 9: // Element section
			count, err := readULEB128(sr)
			if err != nil || uint64(count) > uint64(sr.Len()) {
				return nil, ErrMalformedModule
			}
			for i := uint32(0); i < count; i++ {
				tblIdx, err := readULEB128(sr)
				if err != nil || tblIdx != 0 {
					return nil, ErrMalformedModule
				}
				offsetVal, err := evalConstExpr(sr)
				if err != nil {
					return nil, err
				}
				fnCount, err := readULEB128(sr)
				if err != nil || uint64(fnCount) > uint64(sr.Len()) {
					return nil, ErrMalformedModule
				}
				funcIdxs := make([]uint32, fnCount)
				for j := uint32(0); j < fnCount; j++ {
					fnIdx, err := readULEB128(sr)
					if err != nil {
						return nil, ErrMalformedModule
					}
					funcIdxs[j] = fnIdx
				}
				mod.ElementSegments = append(mod.ElementSegments, ElementSegment{
					TableIdx: tblIdx,
					Offset:   uint32(offsetVal),
					FuncIdxs: funcIdxs,
				})
			}

		case 10: // Code section
			count, err := readULEB128(sr)
			if err != nil || uint64(count) > uint64(sr.Len()) {
				return nil, ErrMalformedModule
			}
			const maxFunctionLocals = 65536
			for i := uint32(0); i < count; i++ {
				bodySize, err := readULEB128(sr)
				if err != nil || uint64(bodySize) > uint64(sr.Len()) {
					return nil, ErrMalformedModule
				}
				bodyBytes := make([]byte, bodySize)
				if _, err := io.ReadFull(sr, bodyBytes); err != nil {
					return nil, ErrMalformedModule
				}
				br := bytes.NewReader(bodyBytes)
				localGroupCount, err := readULEB128(br)
				if err != nil || uint64(localGroupCount) > uint64(br.Len()) {
					return nil, ErrMalformedModule
				}
				var locals []ValType
				for j := uint32(0); j < localGroupCount; j++ {
					rep, err := readULEB128(br)
					if err != nil || uint64(len(locals))+uint64(rep) > maxFunctionLocals {
						return nil, ErrMalformedModule
					}
					vt, err := br.ReadByte()
					if err != nil {
						return nil, ErrMalformedModule
					}
					for k := uint32(0); k < rep; k++ {
						locals = append(locals, ValType(vt))
					}
				}
				code := make([]byte, br.Len())
				if _, err := io.ReadFull(br, code); err != nil {
					return nil, ErrMalformedModule
				}
				endPC, elsePC, tErr := precomputeBlockTargetsFlat(code)
				mod.Codes = append(mod.Codes, CodeBody{
					Locals:   locals,
					Code:     code,
					targets:  true,
					endPC:    endPC,
					elsePC:   elsePC,
					parseErr: tErr,
				})
			}

		case 11: // Data section
			count, err := readULEB128(sr)
			if err != nil || uint64(count) > uint64(sr.Len()) {
				return nil, ErrMalformedModule
			}
			for i := uint32(0); i < count; i++ {
				memIdx, err := readULEB128(sr)
				if err != nil || memIdx != 0 {
					return nil, ErrMalformedModule
				}
				offsetVal, err := evalConstExpr(sr)
				if err != nil {
					return nil, err
				}
				dLen, err := readULEB128(sr)
				if err != nil || int(dLen) > sr.Len() {
					return nil, ErrMalformedModule
				}
				dBytes := make([]byte, dLen)
				if _, err := io.ReadFull(sr, dBytes); err != nil {
					return nil, ErrMalformedModule
				}
				mod.DataSegments = append(mod.DataSegments, DataSegment{
					Offset: uint32(offsetVal),
					Bytes:  dBytes,
				})
			}
		}
	}

	if len(mod.FuncTypeIdxs) != len(mod.Codes) {
		return nil, ErrMalformedModule
	}
	return mod, nil
}

func evalConstExpr(r *bytes.Reader) (uint64, error) {
	op, err := r.ReadByte()
	if err != nil {
		return 0, ErrMalformedModule
	}
	var val uint64
	switch op {
	case OpI32Const:
		v, err := readSLEB128(r, 32)
		if err != nil {
			return 0, err
		}
		val = uint64(uint32(int32(v)))
	case OpI64Const:
		v, err := readSLEB128(r, 64)
		if err != nil {
			return 0, err
		}
		val = uint64(v)
	case OpF64Const:
		var b [8]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, ErrMalformedModule
		}
		val = binary.LittleEndian.Uint64(b[:])
	default:
		return 0, ErrMalformedModule
	}
	endByte, err := r.ReadByte()
	if err != nil || endByte != OpEnd {
		return 0, ErrMalformedModule
	}
	return val, nil
}

// =============================================================================
// Sandbox Configuration, Host Capabilities & Wasm Instance Execution
// =============================================================================

// HostFunc is the signature for host-imported functions callable from Wasm bytecode.
type HostFunc func(ctx context.Context, inst *Instance, args []uint64) ([]uint64, error)

// SandboxConfig defines resource limits and capability permissions for a Wasm Instance.
type SandboxConfig struct {
	MaxFuel        uint64                        `json:"max_fuel"`
	MaxMemoryPages uint32                        `json:"max_memory_pages"`
	AllowLog       bool                          `json:"allow_log"`
	AllowKV        bool                          `json:"allow_kv"`
	AllowHTTP      bool                          `json:"allow_http"`
	AllowedHosts   []string                      `json:"allowed_hosts,omitempty"`
	KVStore        map[string][]byte             `json:"-"`
	HTTPFetcher    func(ctx context.Context, url string) (int, []byte, error) `json:"-"`
	CustomImports  map[string]map[string]HostFunc `json:"-"`
}

// DefaultSandboxConfig returns a secure default SandboxConfig (100,000 fuel units, 16 pages = 1 MiB max memory).
func DefaultSandboxConfig() SandboxConfig {
	return SandboxConfig{
		MaxFuel:        100_000,
		MaxMemoryPages: 16,
		AllowLog:       true,
		AllowKV:        true,
		AllowHTTP:      false,
		KVStore:        make(map[string][]byte),
	}
}

// ExecutionResult captures the return values, fuel consumption, and logs from a Wasm invocation.
type ExecutionResult struct {
	ExportName      string   `json:"export_name"`
	Results         []uint64 `json:"results"`
	FuelLimit       uint64   `json:"fuel_limit"`
	FuelConsumed    uint64   `json:"fuel_consumed"`
	FuelRemaining   uint64   `json:"fuel_remaining"`
	MemoryPages     uint32   `json:"memory_pages"`
	MemoryByteSize  int      `json:"memory_byte_size"`
	Logs            []string `json:"logs,omitempty"`
	Stdout          string   `json:"stdout,omitempty"`
	DurationMicros  int64    `json:"duration_micros"`
}

// Instance is an instantiated, memory-sandboxed WebAssembly virtual machine.
type Instance struct {
	mu          sync.Mutex
	mod         *Module
	cfg         SandboxConfig
	memory      []byte
	globals     []uint64
	table       []int32
	fuelUsed    uint64
	logs        []string
	stdout      bytes.Buffer
	bumpPtr     uint32
	hostImports []HostFunc
	operandBuf  []uint64
	localsBuf   []uint64
	ctrlBuf     []controlFrame
}

// Instantiate creates a new sandboxed Instance from a parsed Module and SandboxConfig.
func Instantiate(mod *Module, cfg ...SandboxConfig) (*Instance, error) {
	if mod == nil {
		return nil, ErrMalformedModule
	}
	sc := DefaultSandboxConfig()
	if len(cfg) > 0 {
		sc = cfg[0]
		if sc.MaxFuel == 0 {
			sc.MaxFuel = 100_000
		}
		if sc.MaxMemoryPages == 0 {
			sc.MaxMemoryPages = 16
		}
		if sc.KVStore == nil {
			sc.KVStore = make(map[string][]byte)
		}
	}

	minPages := mod.MemoryMin
	if !mod.HasMemory {
		minPages = 1
	}
	if minPages > sc.MaxMemoryPages {
		return nil, ErrMemoryOutOfBounds
	}

	inst := &Instance{
		mod:        mod,
		cfg:        sc,
		memory:     make([]byte, int(minPages)*PageSize),
		globals:    make([]uint64, len(mod.Globals)),
		bumpPtr:    4096, // Default scratch allocator base at 4 KiB
		operandBuf: make([]uint64, 0, 128),
		localsBuf:  make([]uint64, 0, 64),
		ctrlBuf:    make([]controlFrame, 0, 32),
	}
	for i, g := range mod.Globals {
		inst.globals[i] = g.InitVal
	}
	if mod.HasTable {
		if mod.TableHasMax && mod.TableMin > mod.TableMax {
			return nil, ErrMalformedModule
		}
		inst.table = make([]int32, int(mod.TableMin))
		for i := range inst.table {
			inst.table[i] = -1
		}
		totalFuncs := len(mod.Imports) + len(mod.Codes)
		for _, seg := range mod.ElementSegments {
			end := uint64(seg.Offset) + uint64(len(seg.FuncIdxs))
			if end > uint64(len(inst.table)) {
				return nil, ErrIndirectCallOOB
			}
			for j, fnIdx := range seg.FuncIdxs {
				if int(fnIdx) >= totalFuncs {
					return nil, ErrMalformedModule
				}
				inst.table[int(seg.Offset)+j] = int32(fnIdx)
			}
		}
	}
	for _, seg := range mod.DataSegments {
		end := int(seg.Offset) + len(seg.Bytes)
		if end > len(inst.memory) {
			return nil, ErrMemoryOutOfBounds
		}
		copy(inst.memory[seg.Offset:end], seg.Bytes)
		if uint32(end)+64 > inst.bumpPtr {
			inst.bumpPtr = uint32(end) + 64
		}
	}

	// Bind host imports
	inst.hostImports = make([]HostFunc, len(mod.Imports))
	for i, imp := range mod.Imports {
		fn, err := inst.resolveHostImport(imp)
		if err != nil {
			return nil, err
		}
		inst.hostImports[i] = fn
	}

	return inst, nil
}

func (inst *Instance) resolveHostImport(imp ImportDesc) (HostFunc, error) {
	if inst.cfg.CustomImports != nil {
		if mMap, ok := inst.cfg.CustomImports[imp.Module]; ok {
			if fn, ok := mMap[imp.Name]; ok {
				return fn, nil
			}
		}
	}

	switch imp.Module {
	case "env":
		switch imp.Name {
		case "log":
			// env.log(ptr: i32, len: i32) -> () or (i32)
			return func(_ context.Context, vm *Instance, args []uint64) ([]uint64, error) {
				if !vm.cfg.AllowLog {
					return nil, fmt.Errorf("%w: env.log", ErrCapabilityDenied)
				}
				if len(args) < 2 {
					return nil, ErrMalformedModule
				}
				data, err := vm.ReadMemory(uint32(args[0]), uint32(args[1]))
				if err != nil {
					return nil, err
				}
				vm.logs = append(vm.logs, string(data))
				if len(imp.Sig.Results) > 0 {
					return []uint64{uint64(len(data))}, nil
				}
				return nil, nil
			}, nil

		case "kv_get":
			// env.kv_get(keyPtr: i32, keyLen: i32, outPtr: i32, outCap: i32) -> i32 (bytes written, or -1 if not found)
			return func(_ context.Context, vm *Instance, args []uint64) ([]uint64, error) {
				if !vm.cfg.AllowKV {
					return nil, fmt.Errorf("%w: env.kv_get", ErrCapabilityDenied)
				}
				if len(args) < 4 {
					return nil, ErrMalformedModule
				}
				keyBytes, err := vm.ReadMemory(uint32(args[0]), uint32(args[1]))
				if err != nil {
					return nil, err
				}
				val, ok := vm.cfg.KVStore[string(keyBytes)]
				if !ok {
					negOne := int32(-1)
					return []uint64{uint64(uint32(negOne))}, nil
				}
				outPtr := uint32(args[2])
				outCap := uint32(args[3])
				n := uint32(len(val))
				if n > outCap {
					n = outCap
				}
				if err := vm.WriteMemory(outPtr, val[:n]); err != nil {
					return nil, err
				}
				return []uint64{uint64(n)}, nil
			}, nil

		case "kv_set":
			// env.kv_set(keyPtr: i32, keyLen: i32, valPtr: i32, valLen: i32) -> i32 (0 = ok)
			return func(_ context.Context, vm *Instance, args []uint64) ([]uint64, error) {
				if !vm.cfg.AllowKV {
					return nil, fmt.Errorf("%w: env.kv_set", ErrCapabilityDenied)
				}
				if len(args) < 4 {
					return nil, ErrMalformedModule
				}
				keyBytes, err := vm.ReadMemory(uint32(args[0]), uint32(args[1]))
				if err != nil {
					return nil, err
				}
				valBytes, err := vm.ReadMemory(uint32(args[2]), uint32(args[3]))
				if err != nil {
					return nil, err
				}
				cp := make([]byte, len(valBytes))
				copy(cp, valBytes)
				vm.cfg.KVStore[string(keyBytes)] = cp
				if len(imp.Sig.Results) > 0 {
					return []uint64{0}, nil
				}
				return nil, nil
			}, nil

		case "http_fetch":
			// env.http_fetch(urlPtr: i32, urlLen: i32, outPtr: i32, outCap: i32) -> i32 (bytes written or negative status/error)
			return func(ctx context.Context, vm *Instance, args []uint64) ([]uint64, error) {
				if !vm.cfg.AllowHTTP {
					return nil, fmt.Errorf("%w: env.http_fetch", ErrCapabilityDenied)
				}
				if len(args) < 4 {
					return nil, ErrMalformedModule
				}
				urlBytes, err := vm.ReadMemory(uint32(args[0]), uint32(args[1]))
				if err != nil {
					return nil, err
				}
				urlStr := strings.TrimSpace(string(urlBytes))
				if len(vm.cfg.AllowedHosts) > 0 {
					allowed := false
					for _, h := range vm.cfg.AllowedHosts {
						if strings.Contains(urlStr, h) {
							allowed = true
							break
						}
					}
					if !allowed {
						return nil, fmt.Errorf("%w: host not in AllowedHosts for %s", ErrCapabilityDenied, urlStr)
					}
				}
				var body []byte
				if vm.cfg.HTTPFetcher != nil {
					_, body, err = vm.cfg.HTTPFetcher(ctx, urlStr)
					if err != nil {
						negErr := int32(-500)
						return []uint64{uint64(uint32(negErr))}, nil
					}
				} else {
					req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
					if rErr != nil {
						negErr := int32(-400)
						return []uint64{uint64(uint32(negErr))}, nil
					}
					resp, hErr := http.DefaultClient.Do(req)
					if hErr != nil {
						negErr := int32(-502)
						return []uint64{uint64(uint32(negErr))}, nil
					}
					defer resp.Body.Close()
					body, _ = io.ReadAll(io.LimitReader(resp.Body, 64*1024))
				}
				outPtr := uint32(args[2])
				outCap := uint32(args[3])
				n := uint32(len(body))
				if n > outCap {
					n = outCap
				}
				if err := vm.WriteMemory(outPtr, body[:n]); err != nil {
					return nil, err
				}
				return []uint64{uint64(n)}, nil
			}, nil
		}

	case "wasi_snapshot_preview1":
		switch imp.Name {
		case "fd_write":
			// fd_write(fd: i32, iovs_ptr: i32, iovs_len: i32, nwritten_ptr: i32) -> i32 (errno)
			return func(_ context.Context, vm *Instance, args []uint64) ([]uint64, error) {
				if len(args) < 4 {
					return nil, ErrMalformedModule
				}
				iovsPtr := uint32(args[1])
				iovsLen := uint32(args[2])
				nwrittenPtr := uint32(args[3])
				var totalWritten uint32
				for i := uint32(0); i < iovsLen; i++ {
					iovBytes, err := vm.ReadMemory(iovsPtr+i*8, 8)
					if err != nil {
						return nil, err
					}
					bufPtr := binary.LittleEndian.Uint32(iovBytes[0:4])
					bufLen := binary.LittleEndian.Uint32(iovBytes[4:8])
					chunk, err := vm.ReadMemory(bufPtr, bufLen)
					if err != nil {
						return nil, err
					}
					vm.stdout.Write(chunk)
					totalWritten += bufLen
				}
				var nw [4]byte
				binary.LittleEndian.PutUint32(nw[:], totalWritten)
				if err := vm.WriteMemory(nwrittenPtr, nw[:]); err != nil {
					return nil, err
				}
				return []uint64{0}, nil
			}, nil

		case "clock_time_get":
			// clock_time_get(id: i32, precision: i64, out_ptr: i32) -> i32
			return func(_ context.Context, vm *Instance, args []uint64) ([]uint64, error) {
				if len(args) < 3 {
					return nil, ErrMalformedModule
				}
				outPtr := uint32(args[2])
				var ts [8]byte
				binary.LittleEndian.PutUint64(ts[:], uint64(time.Now().UTC().UnixNano()))
				if err := vm.WriteMemory(outPtr, ts[:]); err != nil {
					return nil, err
				}
				return []uint64{0}, nil
			}, nil
		}
	}

	return func(_ context.Context, _ *Instance, _ []uint64) ([]uint64, error) {
		return nil, fmt.Errorf("%w: unresolved import %s.%s", ErrCapabilityDenied, imp.Module, imp.Name)
	}, nil
}

// MemoryView returns a bounds-checked zero-copy slice view into the instance's linear memory
// (`inst.memory[offset : offset+length : offset+length]`). The view remains valid until the next
// linear memory growth (`memory.grow`) or snapshot restore.
func (inst *Instance) MemoryView(offset, length uint32) ([]byte, error) {
	if inst == nil {
		return nil, ErrMemoryOutOfBounds
	}
	end := uint64(offset) + uint64(length)
	if end > uint64(len(inst.memory)) {
		return nil, ErrMemoryOutOfBounds
	}
	return inst.memory[offset:end:end], nil
}

// ReadMemory safely reads length bytes from linear memory at offset.
func (inst *Instance) ReadMemory(offset, length uint32) ([]byte, error) {
	end := uint64(offset) + uint64(length)
	if end > uint64(len(inst.memory)) {
		return nil, ErrMemoryOutOfBounds
	}
	out := make([]byte, length)
	copy(out, inst.memory[offset:end])
	return out, nil
}

// WriteMemory safely writes data into linear memory at offset.
func (inst *Instance) WriteMemory(offset uint32, data []byte) error {
	end := uint64(offset) + uint64(len(data))
	if end > uint64(len(inst.memory)) {
		return ErrMemoryOutOfBounds
	}
	copy(inst.memory[offset:end], data)
	return nil
}

// WriteBytesAlloc writes data into the instance's linear memory (using exported `alloc` if present,
// or the sandbox bump pointer otherwise) and returns `(offset, length)`.
func (inst *Instance) WriteBytesAlloc(ctx context.Context, data []byte) (uint32, uint32, error) {
	length := uint32(len(data))
	if _, hasAlloc := inst.mod.Exports["alloc"]; hasAlloc {
		res, err := inst.Call(ctx, "alloc", uint64(length))
		if err != nil {
			return 0, 0, err
		}
		if len(res.Results) > 0 {
			ptr := uint32(res.Results[0])
			if err := inst.WriteMemory(ptr, data); err != nil {
				return 0, 0, err
			}
			return ptr, length, nil
		}
	}
	inst.mu.Lock()
	ptr := inst.bumpPtr
	if uint64(ptr)+uint64(length) > uint64(len(inst.memory)) {
		// Reset bump pointer to 4096 if it fits
		ptr = 4096
	}
	inst.bumpPtr = ptr + length + 16
	inst.mu.Unlock()
	if err := inst.WriteMemory(ptr, data); err != nil {
		return 0, 0, err
	}
	return ptr, length, nil
}

// Call invokes the exported function named exportName with args and returns an ExecutionResult.
func (inst *Instance) Call(ctx context.Context, exportName string, args ...uint64) (ExecutionResult, error) {
	start := time.Now()
	inst.mu.Lock()
	defer inst.mu.Unlock()

	exp, ok := inst.mod.Exports[strings.TrimSpace(exportName)]
	if !ok || exp.Kind != ExportFunc {
		return ExecutionResult{}, fmt.Errorf("%w: %s", ErrExportNotFound, exportName)
	}

	inst.fuelUsed = 0
	inst.logs = inst.logs[:0]
	inst.stdout.Reset()
	inst.operandBuf = inst.operandBuf[:0]
	inst.localsBuf = inst.localsBuf[:0]
	inst.ctrlBuf = inst.ctrlBuf[:0]

	results, err := inst.execFuncLocked(ctx, exp.Index, args)
	fuelRemaining := uint64(0)
	if inst.cfg.MaxFuel >= inst.fuelUsed {
		fuelRemaining = inst.cfg.MaxFuel - inst.fuelUsed
	}
	var logsCopy []string
	if len(inst.logs) > 0 {
		logsCopy = append([]string(nil), inst.logs...)
	}
	res := ExecutionResult{
		ExportName:     exportName,
		Results:        results,
		FuelLimit:      inst.cfg.MaxFuel,
		FuelConsumed:   inst.fuelUsed,
		FuelRemaining:  fuelRemaining,
		MemoryPages:    uint32(len(inst.memory) / PageSize),
		MemoryByteSize: len(inst.memory),
		Logs:           logsCopy,
		Stdout:         inst.stdout.String(),
		DurationMicros: time.Since(start).Microseconds(),
	}
	return res, err
}

type controlFrame struct {
	opcode     byte // OpBlock, OpLoop, OpIf
	blockType  byte // BlockEmptyType or ValType
	startPC    int  // PC right after block header (used by OpLoop)
	elsePC     int  // PC of OpElse (or -1)
	endPC      int  // PC of matching OpEnd
	stackDepth int  // Operand stack depth on entry
}

func (inst *Instance) consumeFuel(n uint64) error {
	inst.fuelUsed += n
	if inst.fuelUsed > inst.cfg.MaxFuel {
		return ErrFuelExhausted
	}
	return nil
}

func (inst *Instance) execFuncLocked(ctx context.Context, funcIdx uint32, args []uint64) ([]uint64, error) {
	numImports := uint32(len(inst.mod.Imports))
	if funcIdx < numImports {
		if err := inst.consumeFuel(1); err != nil {
			return nil, err
		}
		return inst.hostImports[funcIdx](ctx, inst, args)
	}
	defIdx := int(funcIdx - numImports)
	if defIdx < 0 || defIdx >= len(inst.mod.Codes) {
		return nil, ErrMalformedModule
	}
	sig := inst.mod.Types[inst.mod.FuncTypeIdxs[defIdx]]
	stackBase := len(inst.operandBuf)
	for i := 0; i < len(sig.Params); i++ {
		if i < len(args) {
			inst.operandBuf = append(inst.operandBuf, args[i])
		} else {
			inst.operandBuf = append(inst.operandBuf, 0)
		}
	}
	if err := inst.execCallLocked(ctx, funcIdx); err != nil {
		inst.operandBuf = inst.operandBuf[:stackBase]
		return nil, err
	}
	resSlice := inst.operandBuf[stackBase:]
	var out []uint64
	if len(resSlice) > 0 {
		out = make([]uint64, len(resSlice))
		copy(out, resSlice)
	}
	inst.operandBuf = inst.operandBuf[:stackBase]
	return out, nil
}

func (inst *Instance) execCallLocked(ctx context.Context, funcIdx uint32) error {
	numImports := uint32(len(inst.mod.Imports))
	if funcIdx < numImports {
		if err := inst.consumeFuel(1); err != nil {
			return err
		}
		impSig := inst.mod.Imports[funcIdx].Sig
		nParams := len(impSig.Params)
		if len(inst.operandBuf) < nParams {
			return ErrMalformedModule
		}
		argStart := len(inst.operandBuf) - nParams
		var hostArgsBuf [8]uint64
		var hostArgs []uint64
		if nParams <= len(hostArgsBuf) {
			copy(hostArgsBuf[:nParams], inst.operandBuf[argStart:])
			hostArgs = hostArgsBuf[:nParams]
		} else {
			hostArgs = make([]uint64, nParams)
			copy(hostArgs, inst.operandBuf[argStart:])
		}
		inst.operandBuf = inst.operandBuf[:argStart]
		hRes, err := inst.hostImports[funcIdx](ctx, inst, hostArgs)
		if err != nil {
			return err
		}
		inst.operandBuf = append(inst.operandBuf, hRes...)
		return nil
	}

	defIdx := int(funcIdx - numImports)
	if defIdx < 0 || defIdx >= len(inst.mod.Codes) {
		return ErrMalformedModule
	}
	sig := inst.mod.Types[inst.mod.FuncTypeIdxs[defIdx]]
	body := &inst.mod.Codes[defIdx]
	if body.parseErr != nil {
		return body.parseErr
	}

	nParams := len(sig.Params)
	if len(inst.operandBuf) < nParams {
		return ErrMalformedModule
	}
	stackBase := len(inst.operandBuf) - nParams

	localsBase := len(inst.localsBuf)
	numLocals := nParams + len(body.Locals)
	needLocals := localsBase + numLocals
	if needLocals <= cap(inst.localsBuf) {
		inst.localsBuf = inst.localsBuf[:needLocals]
	} else {
		newCap := cap(inst.localsBuf) * 2
		if newCap < needLocals {
			newCap = needLocals + 32
		}
		grown := make([]uint64, needLocals, newCap)
		copy(grown, inst.localsBuf)
		inst.localsBuf = grown
	}
	copy(inst.localsBuf[localsBase:localsBase+nParams], inst.operandBuf[stackBase:stackBase+nParams])
	clear(inst.localsBuf[localsBase+nParams : needLocals])
	inst.operandBuf = inst.operandBuf[:stackBase]

	ctrlBase := len(inst.ctrlBuf)

	code := body.Code
	endTbl := body.endPC
	elseTbl := body.elsePC
	if !body.targets {
		var err error
		endTbl, elseTbl, err = precomputeBlockTargetsFlat(code)
		if err != nil {
			inst.localsBuf = inst.localsBuf[:localsBase]
			return err
		}
	}

	cleanupErr := func(err error) error {
		inst.operandBuf = inst.operandBuf[:stackBase]
		inst.localsBuf = inst.localsBuf[:localsBase]
		inst.ctrlBuf = inst.ctrlBuf[:ctrlBase]
		return err
	}

	locals := inst.localsBuf[localsBase:needLocals]
	push := func(v uint64) {
		inst.operandBuf = append(inst.operandBuf, v)
	}
	pop := func() (uint64, error) {
		if len(inst.operandBuf) <= stackBase {
			return 0, ErrMalformedModule
		}
		v := inst.operandBuf[len(inst.operandBuf)-1]
		inst.operandBuf = inst.operandBuf[:len(inst.operandBuf)-1]
		return v, nil
	}

	pc := 0
	for pc < len(code) {
		if err := inst.consumeFuel(1); err != nil {
			return cleanupErr(err)
		}
		op := code[pc]
		pc++

		switch op {
		case OpUnreachable:
			return cleanupErr(ErrTrapUnreachable)
		case OpNop:
			// no-op
		case OpBlock, OpLoop:
			if pc >= len(code) {
				return cleanupErr(ErrMalformedModule)
			}
			bt := code[pc]
			blockOpPos := pc - 1
			pc++
			if endTbl == nil || blockOpPos >= len(endTbl) || endTbl[blockOpPos] < 0 {
				return cleanupErr(ErrMalformedModule)
			}
			endPos := int(endTbl[blockOpPos])
			inst.ctrlBuf = append(inst.ctrlBuf, controlFrame{
				opcode:     op,
				blockType:  bt,
				startPC:    pc,
				elsePC:     -1,
				endPC:      endPos,
				stackDepth: len(inst.operandBuf),
			})

		case OpIf:
			if pc >= len(code) {
				return cleanupErr(ErrMalformedModule)
			}
			bt := code[pc]
			ifOpPos := pc - 1
			pc++
			if endTbl == nil || ifOpPos >= len(endTbl) || endTbl[ifOpPos] < 0 {
				return cleanupErr(ErrMalformedModule)
			}
			endPos := int(endTbl[ifOpPos])
			elsePos := -1
			if elseTbl != nil && ifOpPos < len(elseTbl) && elseTbl[ifOpPos] >= 0 {
				elsePos = int(elseTbl[ifOpPos])
			}
			cond, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			inst.ctrlBuf = append(inst.ctrlBuf, controlFrame{
				opcode:     OpIf,
				blockType:  bt,
				startPC:    pc,
				elsePC:     elsePos,
				endPC:      endPos,
				stackDepth: len(inst.operandBuf),
			})
			if uint32(cond) == 0 {
				if elsePos >= 0 {
					pc = elsePos + 1
				} else {
					pc = endPos
				}
			}

		case OpElse:
			if len(inst.ctrlBuf) <= ctrlBase {
				return cleanupErr(ErrMalformedModule)
			}
			top := inst.ctrlBuf[len(inst.ctrlBuf)-1]
			pc = top.endPC

		case OpEnd:
			if len(inst.ctrlBuf) > ctrlBase {
				inst.ctrlBuf = inst.ctrlBuf[:len(inst.ctrlBuf)-1]
			} else {
				// Function-level end
				pc = len(code)
			}

		case OpBr, OpBrIf:
			depth, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return cleanupErr(err)
			}
			pc += n
			if op == OpBrIf {
				cond, err := pop()
				if err != nil {
					return cleanupErr(err)
				}
				if uint32(cond) == 0 {
					continue
				}
			}
			ctrlLen := len(inst.ctrlBuf) - ctrlBase
			if int(depth) >= ctrlLen {
				// Branch out of the function itself
				pc = len(code)
				break
			}
			targetIdx := len(inst.ctrlBuf) - 1 - int(depth)
			target := inst.ctrlBuf[targetIdx]
			if target.opcode == OpLoop {
				inst.operandBuf = inst.operandBuf[:target.stackDepth]
				inst.ctrlBuf = inst.ctrlBuf[:targetIdx+1]
				pc = target.startPC
			} else {
				var resVal uint64
				hasRes := target.blockType != BlockEmptyType
				if hasRes && len(inst.operandBuf) > target.stackDepth {
					resVal = inst.operandBuf[len(inst.operandBuf)-1]
				}
				inst.operandBuf = inst.operandBuf[:target.stackDepth]
				if hasRes {
					push(resVal)
				}
				inst.ctrlBuf = inst.ctrlBuf[:targetIdx]
				pc = target.endPC + 1
			}

		case OpBrTable:
			vecLen, n0, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return cleanupErr(err)
			}
			pc += n0
			if uint64(vecLen) > uint64(len(code)-pc) {
				return cleanupErr(ErrMalformedModule)
			}
			var labelStack [32]uint32
			var labels []uint32
			if uint64(vecLen)+1 <= uint64(len(labelStack)) {
				labels = labelStack[:vecLen+1]
			} else {
				labels = make([]uint32, uint64(vecLen)+1)
			}
			for i := uint64(0); i <= uint64(vecLen); i++ {
				lbl, nl, err := decodeULEB128Slice(code[pc:])
				if err != nil {
					return cleanupErr(err)
				}
				pc += nl
				labels[i] = lbl
			}
			idxVal, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			idx32 := uint32(idxVal)
			chosen := labels[vecLen]
			if idx32 < vecLen {
				chosen = labels[idx32]
			}
			ctrlLen := len(inst.ctrlBuf) - ctrlBase
			if int(chosen) >= ctrlLen {
				pc = len(code)
				break
			}
			targetIdx := len(inst.ctrlBuf) - 1 - int(chosen)
			target := inst.ctrlBuf[targetIdx]
			if target.opcode == OpLoop {
				inst.operandBuf = inst.operandBuf[:target.stackDepth]
				inst.ctrlBuf = inst.ctrlBuf[:targetIdx+1]
				pc = target.startPC
			} else {
				var resVal uint64
				hasRes := target.blockType != BlockEmptyType
				if hasRes && len(inst.operandBuf) > target.stackDepth {
					resVal = inst.operandBuf[len(inst.operandBuf)-1]
				}
				inst.operandBuf = inst.operandBuf[:target.stackDepth]
				if hasRes {
					push(resVal)
				}
				inst.ctrlBuf = inst.ctrlBuf[:targetIdx]
				pc = target.endPC + 1
			}

		case OpReturn:
			pc = len(code)

		case OpCall:
			calleeIdx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return cleanupErr(err)
			}
			pc += n
			calleeSig, ok := inst.mod.funcSignature(calleeIdx)
			if !ok {
				return cleanupErr(ErrMalformedModule)
			}
			if len(inst.operandBuf)-stackBase < len(calleeSig.Params) {
				return cleanupErr(ErrMalformedModule)
			}
			if err := inst.execCallLocked(ctx, calleeIdx); err != nil {
				return cleanupErr(err)
			}
			locals = inst.localsBuf[localsBase:needLocals]

		case OpCallIndirect:
			typeIdx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil || int(typeIdx) >= len(inst.mod.Types) {
				return cleanupErr(ErrMalformedModule)
			}
			pc += n
			if pc >= len(code) {
				return cleanupErr(ErrMalformedModule)
			}
			tableIdx := code[pc]
			pc++
			if tableIdx != 0 || !inst.mod.HasTable {
				return cleanupErr(ErrMalformedModule)
			}
			elemIdx64, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			elemIdx := uint32(elemIdx64)
			if uint64(elemIdx) >= uint64(len(inst.table)) || inst.table[elemIdx] < 0 {
				return cleanupErr(ErrIndirectCallOOB)
			}
			calleeIdx := uint32(inst.table[elemIdx])
			expectedSig := inst.mod.Types[typeIdx]
			actualSig, ok := inst.mod.funcSignature(calleeIdx)
			if !ok {
				return cleanupErr(ErrMalformedModule)
			}
			if !funcTypesEqual(expectedSig, actualSig) {
				return cleanupErr(ErrIndirectCallTypeMismatch)
			}
			if len(inst.operandBuf)-stackBase < len(expectedSig.Params) {
				return cleanupErr(ErrMalformedModule)
			}
			if err := inst.execCallLocked(ctx, calleeIdx); err != nil {
				return cleanupErr(err)
			}
			locals = inst.localsBuf[localsBase:needLocals]

		case OpDrop:
			if _, err := pop(); err != nil {
				return cleanupErr(err)
			}

		case OpSelect:
			c, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			v2, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			v1, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			if uint32(c) != 0 {
				push(v1)
			} else {
				push(v2)
			}

		case OpLocalGet:
			idx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil || int(idx) >= len(locals) {
				return cleanupErr(ErrMalformedModule)
			}
			pc += n
			push(locals[idx])

		case OpLocalSet:
			idx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil || int(idx) >= len(locals) {
				return cleanupErr(ErrMalformedModule)
			}
			pc += n
			v, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			locals[idx] = v

		case OpLocalTee:
			idx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil || int(idx) >= len(locals) || len(inst.operandBuf) <= stackBase {
				return cleanupErr(ErrMalformedModule)
			}
			pc += n
			locals[idx] = inst.operandBuf[len(inst.operandBuf)-1]

		case OpGlobalGet:
			idx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil || int(idx) >= len(inst.globals) {
				return cleanupErr(ErrMalformedModule)
			}
			pc += n
			push(inst.globals[idx])

		case OpGlobalSet:
			idx, n, err := decodeULEB128Slice(code[pc:])
			if err != nil || int(idx) >= len(inst.globals) {
				return cleanupErr(ErrMalformedModule)
			}
			pc += n
			v, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			inst.globals[idx] = v

		case OpI32Load, OpI64Load, OpI32Load8S, OpI32Load8U:
			_, n1, err := decodeULEB128Slice(code[pc:]) // align
			if err != nil {
				return cleanupErr(err)
			}
			pc += n1
			memOffset, n2, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return cleanupErr(err)
			}
			pc += n2
			baseAddr, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			eff := uint64(uint32(baseAddr)) + uint64(memOffset)
			switch op {
			case OpI32Load:
				if eff+4 > uint64(len(inst.memory)) {
					return cleanupErr(ErrMemoryOutOfBounds)
				}
				push(uint64(binary.LittleEndian.Uint32(inst.memory[eff : eff+4])))
			case OpI64Load:
				if eff+8 > uint64(len(inst.memory)) {
					return cleanupErr(ErrMemoryOutOfBounds)
				}
				push(binary.LittleEndian.Uint64(inst.memory[eff : eff+8]))
			case OpI32Load8S:
				if eff+1 > uint64(len(inst.memory)) {
					return cleanupErr(ErrMemoryOutOfBounds)
				}
				push(uint64(uint32(int32(int8(inst.memory[eff])))))
			case OpI32Load8U:
				if eff+1 > uint64(len(inst.memory)) {
					return cleanupErr(ErrMemoryOutOfBounds)
				}
				push(uint64(inst.memory[eff]))
			}

		case OpI32Store, OpI64Store, OpI32Store8:
			_, n1, err := decodeULEB128Slice(code[pc:]) // align
			if err != nil {
				return cleanupErr(err)
			}
			pc += n1
			memOffset, n2, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return cleanupErr(err)
			}
			pc += n2
			val, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			baseAddr, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			eff := uint64(uint32(baseAddr)) + uint64(memOffset)
			switch op {
			case OpI32Store:
				if eff+4 > uint64(len(inst.memory)) {
					return cleanupErr(ErrMemoryOutOfBounds)
				}
				binary.LittleEndian.PutUint32(inst.memory[eff:eff+4], uint32(val))
			case OpI64Store:
				if eff+8 > uint64(len(inst.memory)) {
					return cleanupErr(ErrMemoryOutOfBounds)
				}
				binary.LittleEndian.PutUint64(inst.memory[eff:eff+8], val)
			case OpI32Store8:
				if eff+1 > uint64(len(inst.memory)) {
					return cleanupErr(ErrMemoryOutOfBounds)
				}
				inst.memory[eff] = byte(val)
			}

		case OpMemorySize:
			if pc >= len(code) {
				return cleanupErr(ErrMalformedModule)
			}
			pc++ // reserved 0x00 byte
			push(uint64(len(inst.memory) / PageSize))

		case OpMemoryGrow:
			if pc >= len(code) {
				return cleanupErr(ErrMalformedModule)
			}
			pc++ // reserved 0x00 byte
			delta, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			curPages := uint32(len(inst.memory) / PageSize)
			newPages := curPages + uint32(delta)
			maxAllowed := inst.cfg.MaxMemoryPages
			if inst.mod.MemoryMax > 0 && inst.mod.MemoryMax < maxAllowed {
				maxAllowed = inst.mod.MemoryMax
			}
			if newPages > maxAllowed {
				negOne := int32(-1)
				push(uint64(uint32(negOne)))
			} else {
				inst.memory = append(inst.memory, make([]byte, int(uint32(delta))*PageSize)...)
				push(uint64(curPages))
			}

		case OpI32Const:
			v, n, err := decodeSLEB128Slice(code[pc:], 32)
			if err != nil {
				return cleanupErr(err)
			}
			pc += n
			push(uint64(uint32(int32(v))))

		case OpI64Const:
			v, n, err := decodeSLEB128Slice(code[pc:], 64)
			if err != nil {
				return cleanupErr(err)
			}
			pc += n
			push(uint64(v))

		case OpF32Const:
			if pc+4 > len(code) {
				return cleanupErr(ErrMalformedModule)
			}
			bits := binary.LittleEndian.Uint32(code[pc : pc+4])
			pc += 4
			push(uint64(bits))

		case OpF64Const:
			if pc+8 > len(code) {
				return cleanupErr(ErrMalformedModule)
			}
			bits := binary.LittleEndian.Uint64(code[pc : pc+8])
			pc += 8
			push(bits)

		case OpI32Eqz:
			v, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			if uint32(v) == 0 {
				push(1)
			} else {
				push(0)
			}

		case OpI32Eq, OpI32Ne, OpI32LtS, OpI32LtU, OpI32GtS, OpI32GtU, OpI32LeS, OpI32LeU, OpI32GeS, OpI32GeU:
			b, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			a, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			au, bu := uint32(a), uint32(b)
			as, bs := int32(au), int32(bu)
			var res bool
			switch op {
			case OpI32Eq:
				res = au == bu
			case OpI32Ne:
				res = au != bu
			case OpI32LtS:
				res = as < bs
			case OpI32LtU:
				res = au < bu
			case OpI32GtS:
				res = as > bs
			case OpI32GtU:
				res = au > bu
			case OpI32LeS:
				res = as <= bs
			case OpI32LeU:
				res = au <= bu
			case OpI32GeS:
				res = as >= bs
			case OpI32GeU:
				res = au >= bu
			}
			if res {
				push(1)
			} else {
				push(0)
			}

		case OpI64Eqz:
			v, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			if v == 0 {
				push(1)
			} else {
				push(0)
			}

		case OpI64Eq, OpI64Ne, OpI64LtS, OpI64GtS, OpI64LeS, OpI64GeS:
			b, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			a, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			var res bool
			switch op {
			case OpI64Eq:
				res = a == b
			case OpI64Ne:
				res = a != b
			case OpI64LtS:
				res = int64(a) < int64(b)
			case OpI64GtS:
				res = int64(a) > int64(b)
			case OpI64LeS:
				res = int64(a) <= int64(b)
			case OpI64GeS:
				res = int64(a) >= int64(b)
			}
			if res {
				push(1)
			} else {
				push(0)
			}

		case OpF64Eq, OpF64Ne, OpF64Lt, OpF64Gt, OpF64Le, OpF64Ge:
			b, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			a, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			fa, fb := math.Float64frombits(a), math.Float64frombits(b)
			var res bool
			switch op {
			case OpF64Eq:
				res = fa == fb
			case OpF64Ne:
				res = fa != fb
			case OpF64Lt:
				res = fa < fb
			case OpF64Gt:
				res = fa > fb
			case OpF64Le:
				res = fa <= fb
			case OpF64Ge:
				res = fa >= fb
			}
			if res {
				push(1)
			} else {
				push(0)
			}

		case OpI32Add, OpI32Sub, OpI32Mul, OpI32DivS, OpI32DivU, OpI32RemS, OpI32RemU, OpI32And, OpI32Or, OpI32Xor, OpI32Shl, OpI32ShrS, OpI32ShrU:
			b, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			a, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			au, bu := uint32(a), uint32(b)
			as, bs := int32(au), int32(bu)
			var out uint32
			switch op {
			case OpI32Add:
				out = au + bu
			case OpI32Sub:
				out = au - bu
			case OpI32Mul:
				out = au * bu
			case OpI32DivS:
				if bs == 0 {
					return cleanupErr(ErrTrapUnreachable)
				}
				out = uint32(as / bs)
			case OpI32DivU:
				if bu == 0 {
					return cleanupErr(ErrTrapUnreachable)
				}
				out = au / bu
			case OpI32RemS:
				if bs == 0 {
					return cleanupErr(ErrTrapUnreachable)
				}
				out = uint32(as % bs)
			case OpI32RemU:
				if bu == 0 {
					return cleanupErr(ErrTrapUnreachable)
				}
				out = au % bu
			case OpI32And:
				out = au & bu
			case OpI32Or:
				out = au | bu
			case OpI32Xor:
				out = au ^ bu
			case OpI32Shl:
				out = au << (bu & 31)
			case OpI32ShrS:
				out = uint32(as >> (bu & 31))
			case OpI32ShrU:
				out = au >> (bu & 31)
			}
			push(uint64(out))

		case OpI64Add, OpI64Sub, OpI64Mul, OpI64DivS, OpI64And, OpI64Or, OpI64Xor:
			b, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			a, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			var out uint64
			switch op {
			case OpI64Add:
				out = a + b
			case OpI64Sub:
				out = a - b
			case OpI64Mul:
				out = a * b
			case OpI64DivS:
				if int64(b) == 0 {
					return cleanupErr(ErrTrapUnreachable)
				}
				out = uint64(int64(a) / int64(b))
			case OpI64And:
				out = a & b
			case OpI64Or:
				out = a | b
			case OpI64Xor:
				out = a ^ b
			}
			push(out)

		case OpF64Add, OpF64Sub, OpF64Mul, OpF64Div:
			b, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			a, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			fa, fb := math.Float64frombits(a), math.Float64frombits(b)
			var out float64
			switch op {
			case OpF64Add:
				out = fa + fb
			case OpF64Sub:
				out = fa - fb
			case OpF64Mul:
				out = fa * fb
			case OpF64Div:
				out = fa / fb
			}
			push(math.Float64bits(out))

		case OpI32WrapI64:
			v, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			push(uint64(uint32(v)))

		case OpI64ExtendI32S:
			v, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			push(uint64(int64(int32(uint32(v)))))

		case OpI64ExtendI32U:
			v, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			push(uint64(uint32(v)))

		case OpF64ConvertI32S:
			v, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			push(math.Float64bits(float64(int32(uint32(v)))))

		case OpF64ConvertI64S:
			v, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			push(math.Float64bits(float64(int64(v))))

		case OpI32TruncF64S:
			v, err := pop()
			if err != nil {
				return cleanupErr(err)
			}
			push(uint64(uint32(int32(math.Trunc(math.Float64frombits(v))))))

		case OpPrefixFC:
			subOp, nSub, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return cleanupErr(err)
			}
			pc += nSub
			switch subOp {
			case BulkOpMemoryCopy:
				if pc+2 > len(code) {
					return cleanupErr(ErrMalformedModule)
				}
				dstMem, srcMem := code[pc], code[pc+1]
				pc += 2
				if dstMem != 0 || srcMem != 0 {
					return cleanupErr(ErrMalformedModule)
				}
				n64, err := pop()
				if err != nil {
					return cleanupErr(err)
				}
				src64, err := pop()
				if err != nil {
					return cleanupErr(err)
				}
				dst64, err := pop()
				if err != nil {
					return cleanupErr(err)
				}
				nLen := uint64(uint32(n64))
				src := uint64(uint32(src64))
				dst := uint64(uint32(dst64))
				if dst+nLen > uint64(len(inst.memory)) || src+nLen > uint64(len(inst.memory)) {
					return cleanupErr(ErrMemoryOutOfBounds)
				}
				if err := inst.consumeFuel(nLen); err != nil {
					return cleanupErr(err)
				}
				if nLen > 0 {
					copy(inst.memory[dst:dst+nLen], inst.memory[src:src+nLen])
				}

			case BulkOpMemoryFill:
				if pc+1 > len(code) {
					return cleanupErr(ErrMalformedModule)
				}
				memIdx := code[pc]
				pc++
				if memIdx != 0 {
					return cleanupErr(ErrMalformedModule)
				}
				n64, err := pop()
				if err != nil {
					return cleanupErr(err)
				}
				val64, err := pop()
				if err != nil {
					return cleanupErr(err)
				}
				dst64, err := pop()
				if err != nil {
					return cleanupErr(err)
				}
				nLen := uint64(uint32(n64))
				dst := uint64(uint32(dst64))
				if dst+nLen > uint64(len(inst.memory)) {
					return cleanupErr(ErrMemoryOutOfBounds)
				}
				if err := inst.consumeFuel(nLen); err != nil {
					return cleanupErr(err)
				}
				fillByte := byte(val64)
				sub := inst.memory[dst : dst+nLen]
				for i := range sub {
					sub[i] = fillByte
				}

			default:
				return cleanupErr(fmt.Errorf("%w: unsupported 0xfc sub-opcode 0x%x", ErrMalformedModule, subOp))
			}

		default:
			return cleanupErr(fmt.Errorf("%w: unsupported opcode 0x%02x", ErrMalformedModule, op))
		}
	}

	numRes := len(sig.Results)
	if len(inst.operandBuf)-stackBase < numRes {
		return cleanupErr(ErrMalformedModule)
	}
	top := len(inst.operandBuf)
	if top-numRes != stackBase {
		copy(inst.operandBuf[stackBase:stackBase+numRes], inst.operandBuf[top-numRes:top])
	}
	inst.operandBuf = inst.operandBuf[:stackBase+numRes]
	inst.localsBuf = inst.localsBuf[:localsBase]
	inst.ctrlBuf = inst.ctrlBuf[:ctrlBase]
	return nil
}

func precomputeBlockTargetsFlat(code []byte) ([]int32, []int32, error) {
	var blockStackBuf [32]int
	blockStack := blockStackBuf[:0]
	var endPC []int32
	var elsePC []int32

	ensureEnd := func() {
		if endPC == nil {
			endPC = make([]int32, len(code))
			for i := range endPC {
				endPC[i] = -1
			}
		}
	}
	ensureElse := func() {
		if elsePC == nil {
			elsePC = make([]int32, len(code))
			for i := range elsePC {
				elsePC[i] = -1
			}
		}
	}

	pc := 0
	for pc < len(code) {
		op := code[pc]
		opPos := pc
		pc++
		switch op {
		case OpBlock, OpLoop, OpIf:
			if pc >= len(code) {
				return nil, nil, ErrMalformedModule
			}
			pc++ // block type byte
			ensureEnd()
			blockStack = append(blockStack, opPos)
		case OpElse:
			if len(blockStack) == 0 {
				return nil, nil, ErrMalformedModule
			}
			ensureElse()
			elsePC[blockStack[len(blockStack)-1]] = int32(opPos)
		case OpEnd:
			if len(blockStack) > 0 {
				openPos := blockStack[len(blockStack)-1]
				blockStack = blockStack[:len(blockStack)-1]
				endPC[openPos] = int32(opPos)
			}
		case OpBr, OpBrIf, OpCall, OpLocalGet, OpLocalSet, OpLocalTee, OpGlobalGet, OpGlobalSet:
			_, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return nil, nil, err
			}
			pc += n
		case OpBrTable:
			vecLen, n0, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return nil, nil, err
			}
			pc += n0
			if uint64(vecLen) > uint64(len(code)-pc) {
				return nil, nil, ErrMalformedModule
			}
			for i := uint64(0); i <= uint64(vecLen); i++ {
				_, nl, err := decodeULEB128Slice(code[pc:])
				if err != nil {
					return nil, nil, err
				}
				pc += nl
			}
		case OpCallIndirect:
			_, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return nil, nil, err
			}
			pc += n
			if pc >= len(code) {
				return nil, nil, ErrMalformedModule
			}
			pc++
		case OpPrefixFC:
			subOp, n, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return nil, nil, err
			}
			pc += n
			switch subOp {
			case BulkOpMemoryCopy:
				if pc+2 > len(code) {
					return nil, nil, ErrMalformedModule
				}
				pc += 2
			case BulkOpMemoryFill:
				if pc+1 > len(code) {
					return nil, nil, ErrMalformedModule
				}
				pc += 1
			default:
				return nil, nil, ErrMalformedModule
			}
		case OpI32Load, OpI64Load, OpI32Load8S, OpI32Load8U, OpI32Store, OpI64Store, OpI32Store8:
			_, n1, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return nil, nil, err
			}
			pc += n1
			_, n2, err := decodeULEB128Slice(code[pc:])
			if err != nil {
				return nil, nil, err
			}
			pc += n2
		case OpMemorySize, OpMemoryGrow:
			if pc >= len(code) {
				return nil, nil, ErrMalformedModule
			}
			pc++
		case OpI32Const:
			_, n, err := decodeSLEB128Slice(code[pc:], 32)
			if err != nil {
				return nil, nil, err
			}
			pc += n
		case OpI64Const:
			_, n, err := decodeSLEB128Slice(code[pc:], 64)
			if err != nil {
				return nil, nil, err
			}
			pc += n
		case OpF32Const:
			if pc+4 > len(code) {
				return nil, nil, ErrMalformedModule
			}
			pc += 4
		case OpF64Const:
			if pc+8 > len(code) {
				return nil, nil, ErrMalformedModule
			}
			pc += 8
		}
	}
	return endPC, elsePC, nil
}

// =============================================================================
// Hot-Swappable Sandboxed Plugin Registry (`Runtime`)
// =============================================================================

// PluginKind categorizes how a Wasm plugin integrates with the host application.
type PluginKind string

const (
	PluginMiddleware   PluginKind = "middleware"
	PluginWebhook      PluginKind = "webhook"
	PluginCEPUDF       PluginKind = "cep_udf"
	PluginEdgeFunction PluginKind = "edge_function"
)

// PluginSpec configures a hot-swappable Wasm plugin in Runtime.
type PluginSpec struct {
	Name        string        `json:"name"`
	Kind        PluginKind    `json:"kind"`
	Entrypoint  string        `json:"entrypoint,omitempty"`
	WasmBytes   []byte        `json:"-"`
	Sandbox     SandboxConfig `json:"sandbox"`
	Description string        `json:"description,omitempty"`
}

// PluginInfo summarizes a registered Wasm plugin and its hot-swap revision history.
type PluginInfo struct {
	Name            string     `json:"name"`
	Kind            PluginKind `json:"kind"`
	Entrypoint      string     `json:"entrypoint"`
	SHA256          string     `json:"sha256"`
	SizeBytes       int        `json:"size_bytes"`
	Revision        int        `json:"revision"`
	MaxFuel         uint64     `json:"max_fuel"`
	MaxMemoryPages  uint32     `json:"max_memory_pages"`
	Exports         []string   `json:"exports"`
	Invocations     uint64     `json:"invocations"`
	FuelExhaustions uint64     `json:"fuel_exhaustions"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type registeredPlugin struct {
	info        PluginInfo
	mod         *Module
	sandbox     SandboxConfig
	invocations uint64
	exhaustions uint64
}

// Runtime manages hot-swappable Wasm plugins, shared host KV state, and telemetry.
type Runtime struct {
	mu          sync.RWMutex
	plugins     map[string]*registeredPlugin
	sharedKV    map[string][]byte
	httpFetcher func(ctx context.Context, url string) (int, []byte, error)
}

// NewRuntime creates a new Wasm plugin Runtime.
func NewRuntime() *Runtime {
	return &Runtime{
		plugins:  make(map[string]*registeredPlugin),
		sharedKV: make(map[string][]byte),
	}
}

// SetHTTPFetcher overrides the HTTP client function used when a plugin with AllowHTTP=true calls env.http_fetch.
func (rt *Runtime) SetHTTPFetcher(fn func(ctx context.Context, url string) (int, []byte, error)) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.httpFetcher = fn
}

// SetKV sets a key-value entry in the runtime's shared host KV store accessible via env.kv_get / env.kv_set.
func (rt *Runtime) SetKV(key string, val []byte) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	cp := make([]byte, len(val))
	copy(cp, val)
	rt.sharedKV[key] = cp
}

// GetKV retrieves a key-value entry from the runtime's shared host KV store.
func (rt *Runtime) GetKV(key string) ([]byte, bool) {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	v, ok := rt.sharedKV[key]
	if !ok {
		return nil, false
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, true
}

// Deploy compiles, validates, and atomically registers or hot-swaps a Wasm plugin in Runtime.
func (rt *Runtime) Deploy(spec PluginSpec) (PluginInfo, error) {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return PluginInfo{}, ErrMalformedModule
	}
	mod, err := ParseModule(spec.WasmBytes)
	if err != nil {
		return PluginInfo{}, err
	}
	kind := spec.Kind
	if kind == "" {
		kind = PluginEdgeFunction
	}
	entry := strings.TrimSpace(spec.Entrypoint)
	if entry == "" {
		for _, candidate := range []string{"handle", "transform", "eval", "main"} {
			if _, ok := mod.Exports[candidate]; ok {
				entry = candidate
				break
			}
		}
	}
	sandbox := spec.Sandbox
	if sandbox.MaxFuel == 0 {
		sandbox.MaxFuel = 100_000
	}
	if sandbox.MaxMemoryPages == 0 {
		sandbox.MaxMemoryPages = 16
	}

	exports := make([]string, 0, len(mod.Exports))
	for k := range mod.Exports {
		exports = append(exports, k)
	}
	sort.Strings(exports)

	rt.mu.Lock()
	defer rt.mu.Unlock()

	rev := 1
	var prevInv, prevExh uint64
	if existing, ok := rt.plugins[name]; ok {
		rev = existing.info.Revision + 1
		prevInv = existing.invocations
		prevExh = existing.exhaustions
	}
	info := PluginInfo{
		Name:            name,
		Kind:            kind,
		Entrypoint:      entry,
		SHA256:          mod.SHA256,
		SizeBytes:       mod.SizeBytes,
		Revision:        rev,
		MaxFuel:         sandbox.MaxFuel,
		MaxMemoryPages:  sandbox.MaxMemoryPages,
		Exports:         exports,
		Invocations:     prevInv,
		FuelExhaustions: prevExh,
		UpdatedAt:       time.Now().UTC(),
	}
	rt.plugins[name] = &registeredPlugin{
		info:        info,
		mod:         mod,
		sandbox:     sandbox,
		invocations: prevInv,
		exhaustions: prevExh,
	}
	return info, nil
}

// Invoke instantiates a fresh memory-isolated Instance of pluginName and calls exportName (or the plugin's default Entrypoint) with args.
func (rt *Runtime) Invoke(ctx context.Context, pluginName, exportName string, args ...uint64) (ExecutionResult, error) {
	rt.mu.RLock()
	p, ok := rt.plugins[strings.TrimSpace(pluginName)]
	if !ok {
		rt.mu.RUnlock()
		return ExecutionResult{}, fmt.Errorf("%w: %s", ErrPluginNotFound, pluginName)
	}
	mod := p.mod
	sandbox := p.sandbox
	entry := strings.TrimSpace(exportName)
	if entry == "" {
		entry = p.info.Entrypoint
	}
	fetcher := rt.httpFetcher
	rt.mu.RUnlock()

	// Provide access to shared KV via a synchronized proxy map
	rt.mu.Lock()
	kvCopy := make(map[string][]byte, len(rt.sharedKV))
	for k, v := range rt.sharedKV {
		kvCopy[k] = v
	}
	rt.mu.Unlock()
	sandbox.KVStore = kvCopy
	if sandbox.HTTPFetcher == nil && fetcher != nil {
		sandbox.HTTPFetcher = fetcher
	}

	inst, err := Instantiate(mod, sandbox)
	if err != nil {
		return ExecutionResult{}, err
	}
	res, callErr := inst.Call(ctx, entry, args...)

	rt.mu.Lock()
	for k, v := range sandbox.KVStore {
		rt.sharedKV[k] = v
	}
	if cur, exists := rt.plugins[strings.TrimSpace(pluginName)]; exists {
		cur.invocations++
		cur.info.Invocations = cur.invocations
		if errors.Is(callErr, ErrFuelExhausted) {
			cur.exhaustions++
			cur.info.FuelExhaustions = cur.exhaustions
		}
	}
	rt.mu.Unlock()

	return res, callErr
}

// InvokeWithBytes writes input payload bytes into linear memory at (ptr, len), calls exportName(ptr, len),
// and returns the ExecutionResult along with any output written to stdout or logs.
func (rt *Runtime) InvokeWithBytes(ctx context.Context, pluginName, exportName string, payload []byte) (ExecutionResult, error) {
	rt.mu.RLock()
	p, ok := rt.plugins[strings.TrimSpace(pluginName)]
	if !ok {
		rt.mu.RUnlock()
		return ExecutionResult{}, fmt.Errorf("%w: %s", ErrPluginNotFound, pluginName)
	}
	mod := p.mod
	sandbox := p.sandbox
	entry := strings.TrimSpace(exportName)
	if entry == "" {
		entry = p.info.Entrypoint
	}
	fetcher := rt.httpFetcher
	rt.mu.RUnlock()

	rt.mu.Lock()
	kvCopy := make(map[string][]byte, len(rt.sharedKV))
	for k, v := range rt.sharedKV {
		kvCopy[k] = v
	}
	rt.mu.Unlock()
	sandbox.KVStore = kvCopy
	if sandbox.HTTPFetcher == nil && fetcher != nil {
		sandbox.HTTPFetcher = fetcher
	}

	inst, err := Instantiate(mod, sandbox)
	if err != nil {
		return ExecutionResult{}, err
	}
	ptr, length, err := inst.WriteBytesAlloc(ctx, payload)
	if err != nil {
		return ExecutionResult{}, err
	}
	res, callErr := inst.Call(ctx, entry, uint64(ptr), uint64(length))

	rt.mu.Lock()
	for k, v := range sandbox.KVStore {
		rt.sharedKV[k] = v
	}
	if cur, exists := rt.plugins[strings.TrimSpace(pluginName)]; exists {
		cur.invocations++
		cur.info.Invocations = cur.invocations
		if errors.Is(callErr, ErrFuelExhausted) {
			cur.exhaustions++
			cur.info.FuelExhaustions = cur.exhaustions
		}
	}
	rt.mu.Unlock()

	return res, callErr
}

// ListPlugins returns metadata for all deployed Wasm plugins sorted by name.
func (rt *Runtime) ListPlugins() []PluginInfo {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	out := make([]PluginInfo, 0, len(rt.plugins))
	for _, p := range rt.plugins {
		out = append(out, p.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// GetPlugin returns metadata for a specific deployed Wasm plugin.
func (rt *Runtime) GetPlugin(name string) (PluginInfo, bool) {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	p, ok := rt.plugins[strings.TrimSpace(name)]
	if !ok {
		return PluginInfo{}, false
	}
	return p.info, true
}

// Stats returns a summary map of the Wasm Runtime state.
func (rt *Runtime) Stats() map[string]any {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	var totalInv, totalExh uint64
	for _, p := range rt.plugins {
		totalInv += p.invocations
		totalExh += p.exhaustions
	}
	return map[string]any{
		"plugin_count":          len(rt.plugins),
		"kv_keys":               len(rt.sharedKV),
		"total_invocations":     totalInv,
		"total_fuel_exhaustion": totalExh,
	}
}

// =============================================================================
// Programmatic Wasm 1.0 Binary Assembler (`ModuleBuilder`) & LEB128 Helpers
// =============================================================================

// ModuleBuilder programmatically constructs spec-compliant WebAssembly 1.0 binary modules (.wasm).
type ModuleBuilder struct {
	types           []FuncType
	imports         []ImportDesc
	funcTypes       []uint32
	codes           []CodeBody
	exports         []ExportDesc
	globals         []GlobalDecl
	elementSegments []ElementSegment
	dataSegments    []DataSegment
	hasTable        bool
	tableMin        uint32
	tableMax        uint32
	tableHasMax     bool
	hasMemory       bool
	memMin          uint32
	memMax          uint32
}

// NewModuleBuilder creates a new programmatic Wasm binary assembler.
func NewModuleBuilder() *ModuleBuilder {
	return &ModuleBuilder{}
}

// WithMemory configures the module's linear memory section (and exports it as "memory").
func (b *ModuleBuilder) WithMemory(minPages, maxPages uint32) *ModuleBuilder {
	b.hasMemory = true
	b.memMin = minPages
	b.memMax = maxPages
	b.exports = append(b.exports, ExportDesc{
		Name:  "memory",
		Kind:  ExportMemory,
		Index: 0,
	})
	return b
}

// AddImport adds a host function import and returns its function index.
func (b *ModuleBuilder) AddImport(module, name string, params, results []ValType) uint32 {
	tIdx := uint32(len(b.types))
	b.types = append(b.types, FuncType{Params: params, Results: results})
	fIdx := uint32(len(b.imports))
	b.imports = append(b.imports, ImportDesc{
		Module:  module,
		Name:    name,
		TypeIdx: tIdx,
		Sig:     FuncType{Params: params, Results: results},
	})
	return fIdx
}

// AddFunction adds a defined Wasm function (automatically ending its bytecode with OpEnd if not already present)
// and optionally exports it if exportName is non-empty. Returns its function index.
func (b *ModuleBuilder) AddFunction(exportName string, params, results []ValType, locals []ValType, code []byte) uint32 {
	tIdx := uint32(len(b.types))
	b.types = append(b.types, FuncType{Params: params, Results: results})
	b.funcTypes = append(b.funcTypes, tIdx)
	cpCode := append([]byte(nil), code...)
	if len(cpCode) == 0 || cpCode[len(cpCode)-1] != OpEnd {
		cpCode = append(cpCode, OpEnd)
	}
	b.codes = append(b.codes, CodeBody{
		Locals: locals,
		Code:   cpCode,
	})
	funcIdx := uint32(len(b.imports) + len(b.codes) - 1)
	if strings.TrimSpace(exportName) != "" {
		b.exports = append(b.exports, ExportDesc{
			Name:  strings.TrimSpace(exportName),
			Kind:  ExportFunc,
			Index: funcIdx,
		})
	}
	return funcIdx
}

// AddGlobal adds a module global variable and returns its global index.
func (b *ModuleBuilder) AddGlobal(vt ValType, mutable bool, initVal uint64) uint32 {
	idx := uint32(len(b.globals))
	b.globals = append(b.globals, GlobalDecl{
		Type:    vt,
		Mutable: mutable,
		InitVal: initVal,
	})
	return idx
}

// AddDataSegment adds an active linear memory segment initialized at offset.
func (b *ModuleBuilder) AddDataSegment(offset uint32, data []byte) *ModuleBuilder {
	b.dataSegments = append(b.dataSegments, DataSegment{
		Offset: offset,
		Bytes:  append([]byte(nil), data...),
	})
	return b
}

// Build serializes the ModuleBuilder into a valid WebAssembly 1.0 binary (.wasm).
func (b *ModuleBuilder) Build() []byte {
	var out bytes.Buffer
	out.Write([]byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00})

	// Section 1: Type
	if len(b.types) > 0 {
		var sec bytes.Buffer
		writeULEB128(&sec, uint32(len(b.types)))
		for _, ft := range b.types {
			sec.WriteByte(0x60)
			writeULEB128(&sec, uint32(len(ft.Params)))
			for _, p := range ft.Params {
				sec.WriteByte(byte(p))
			}
			writeULEB128(&sec, uint32(len(ft.Results)))
			for _, r := range ft.Results {
				sec.WriteByte(byte(r))
			}
		}
		writeSection(&out, 1, sec.Bytes())
	}

	// Section 2: Import
	if len(b.imports) > 0 {
		var sec bytes.Buffer
		writeULEB128(&sec, uint32(len(b.imports)))
		for _, imp := range b.imports {
			writeWasmString(&sec, imp.Module)
			writeWasmString(&sec, imp.Name)
			sec.WriteByte(0x00)
			writeULEB128(&sec, imp.TypeIdx)
		}
		writeSection(&out, 2, sec.Bytes())
	}

	// Section 3: Function
	if len(b.funcTypes) > 0 {
		var sec bytes.Buffer
		writeULEB128(&sec, uint32(len(b.funcTypes)))
		for _, tIdx := range b.funcTypes {
			writeULEB128(&sec, tIdx)
		}
		writeSection(&out, 3, sec.Bytes())
	}

	// Section 4: Table
	if b.hasTable {
		var sec bytes.Buffer
		writeULEB128(&sec, 1)
		sec.WriteByte(ElemFuncRef)
		if b.tableHasMax {
			writeULEB128(&sec, 1)
			writeULEB128(&sec, b.tableMin)
			writeULEB128(&sec, b.tableMax)
		} else {
			writeULEB128(&sec, 0)
			writeULEB128(&sec, b.tableMin)
		}
		writeSection(&out, 4, sec.Bytes())
	}

	// Section 5: Memory
	if b.hasMemory {
		var sec bytes.Buffer
		writeULEB128(&sec, 1)
		if b.memMax > 0 {
			writeULEB128(&sec, 1)
			writeULEB128(&sec, b.memMin)
			writeULEB128(&sec, b.memMax)
		} else {
			writeULEB128(&sec, 0)
			writeULEB128(&sec, b.memMin)
		}
		writeSection(&out, 5, sec.Bytes())
	}

	// Section 6: Global
	if len(b.globals) > 0 {
		var sec bytes.Buffer
		writeULEB128(&sec, uint32(len(b.globals)))
		for _, g := range b.globals {
			sec.WriteByte(byte(g.Type))
			if g.Mutable {
				sec.WriteByte(1)
			} else {
				sec.WriteByte(0)
			}
			switch g.Type {
			case ValI64:
				sec.WriteByte(OpI64Const)
				writeSLEB128(&sec, int64(g.InitVal))
			default:
				sec.WriteByte(OpI32Const)
				writeSLEB128(&sec, int64(int32(uint32(g.InitVal))))
			}
			sec.WriteByte(OpEnd)
		}
		writeSection(&out, 6, sec.Bytes())
	}

	// Section 7: Export
	if len(b.exports) > 0 {
		var sec bytes.Buffer
		writeULEB128(&sec, uint32(len(b.exports)))
		for _, exp := range b.exports {
			writeWasmString(&sec, exp.Name)
			sec.WriteByte(byte(exp.Kind))
			writeULEB128(&sec, exp.Index)
		}
		writeSection(&out, 7, sec.Bytes())
	}

	// Section 9: Element
	if len(b.elementSegments) > 0 {
		var sec bytes.Buffer
		writeULEB128(&sec, uint32(len(b.elementSegments)))
		for _, es := range b.elementSegments {
			writeULEB128(&sec, es.TableIdx)
			sec.WriteByte(OpI32Const)
			writeSLEB128(&sec, int64(es.Offset))
			sec.WriteByte(OpEnd)
			writeULEB128(&sec, uint32(len(es.FuncIdxs)))
			for _, fnIdx := range es.FuncIdxs {
				writeULEB128(&sec, fnIdx)
			}
		}
		writeSection(&out, 9, sec.Bytes())
	}

	// Section 10: Code
	if len(b.codes) > 0 {
		var sec bytes.Buffer
		writeULEB128(&sec, uint32(len(b.codes)))
		for _, cb := range b.codes {
			var body bytes.Buffer
			writeULEB128(&body, uint32(len(cb.Locals)))
			for _, lt := range cb.Locals {
				writeULEB128(&body, 1)
				body.WriteByte(byte(lt))
			}
			body.Write(cb.Code)
			writeULEB128(&sec, uint32(body.Len()))
			sec.Write(body.Bytes())
		}
		writeSection(&out, 10, sec.Bytes())
	}

	// Section 11: Data
	if len(b.dataSegments) > 0 {
		var sec bytes.Buffer
		writeULEB128(&sec, uint32(len(b.dataSegments)))
		for _, ds := range b.dataSegments {
			writeULEB128(&sec, 0)
			sec.WriteByte(OpI32Const)
			writeSLEB128(&sec, int64(ds.Offset))
			sec.WriteByte(OpEnd)
			writeULEB128(&sec, uint32(len(ds.Bytes)))
			sec.Write(ds.Bytes)
		}
		writeSection(&out, 11, sec.Bytes())
	}

	return out.Bytes()
}

func writeSection(out *bytes.Buffer, id byte, payload []byte) {
	out.WriteByte(id)
	writeULEB128(out, uint32(len(payload)))
	out.Write(payload)
}

func writeWasmString(out *bytes.Buffer, s string) {
	writeULEB128(out, uint32(len(s)))
	out.WriteString(s)
}

func readWasmString(r *bytes.Reader) (string, error) {
	n, err := readULEB128(r)
	if err != nil || int(n) > r.Len() {
		return "", ErrMalformedModule
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", ErrMalformedModule
	}
	return string(b), nil
}

// EncodeULEB128 encodes v as an unsigned LEB128 byte slice.
func EncodeULEB128(v uint32) []byte {
	var buf bytes.Buffer
	writeULEB128(&buf, v)
	return buf.Bytes()
}

// EncodeSLEB128 encodes v as a signed LEB128 byte slice.
func EncodeSLEB128(v int64) []byte {
	var buf bytes.Buffer
	writeSLEB128(&buf, v)
	return buf.Bytes()
}

// I32Const returns the OpI32Const instruction followed by the signed LEB128 encoding of v.
func I32Const(v int32) []byte {
	var buf bytes.Buffer
	buf.WriteByte(OpI32Const)
	writeSLEB128(&buf, int64(v))
	return buf.Bytes()
}

// I64Const returns the OpI64Const instruction followed by the signed LEB128 encoding of v.
func I64Const(v int64) []byte {
	var buf bytes.Buffer
	buf.WriteByte(OpI64Const)
	writeSLEB128(&buf, v)
	return buf.Bytes()
}

func writeULEB128(out *bytes.Buffer, v uint32) {
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out.WriteByte(b)
		if v == 0 {
			break
		}
	}
}

func writeSLEB128(out *bytes.Buffer, v int64) {
	more := true
	for more {
		b := byte(v & 0x7f)
		v >>= 7
		if (v == 0 && (b&0x40) == 0) || (v == -1 && (b&0x40) != 0) {
			more = false
		} else {
			b |= 0x80
		}
		out.WriteByte(b)
	}
}

func readULEB128(r *bytes.Reader) (uint32, error) {
	var res uint32
	var shift uint
	for i := 0; i < 5; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, ErrMalformedModule
		}
		res |= uint32(b&0x7f) << shift
		if (b & 0x80) == 0 {
			return res, nil
		}
		shift += 7
	}
	return 0, ErrMalformedModule
}

func readSLEB128(r *bytes.Reader, bits uint) (int64, error) {
	var res int64
	var shift uint
	var b byte
	var err error
	for i := 0; i < 10; i++ {
		b, err = r.ReadByte()
		if err != nil {
			return 0, ErrMalformedModule
		}
		res |= int64(b&0x7f) << shift
		shift += 7
		if (b & 0x80) == 0 {
			break
		}
	}
	if shift < bits && (b&0x40) != 0 {
		res |= -(int64(1) << shift)
	}
	return res, nil
}

func decodeULEB128Slice(b []byte) (uint32, int, error) {
	var res uint32
	var shift uint
	for i := 0; i < len(b) && i < 5; i++ {
		by := b[i]
		res |= uint32(by&0x7f) << shift
		if (by & 0x80) == 0 {
			return res, i + 1, nil
		}
		shift += 7
	}
	return 0, 0, ErrMalformedModule
}

func decodeSLEB128Slice(b []byte, bits uint) (int64, int, error) {
	var res int64
	var shift uint
	for i := 0; i < len(b) && i < 10; i++ {
		by := b[i]
		res |= int64(by&0x7f) << shift
		shift += 7
		if (by & 0x80) == 0 {
			if shift < bits && (by&0x40) != 0 {
				res |= -(int64(1) << shift)
			}
			return res, i + 1, nil
		}
	}
	return 0, 0, ErrMalformedModule
}

// MarshalJSONSummary returns a JSON summary of a parsed Module.
func (m *Module) MarshalJSONSummary() ([]byte, error) {
	return json.Marshal(m)
}
