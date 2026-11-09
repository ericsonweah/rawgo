// Package mpc provides a zero-dependency Secure Multi-Party Computation (MPC) engine
// implementing additive secret sharing, Beaver-triple multiplication over F_{2^31-1},
// and Point-and-Permute Yao Garbled Circuit boolean evaluation.
package mpc

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
)

// FieldPrime is the Mersenne prime 2^31 - 1 (2147483647).
const FieldPrime uint64 = 2147483647

var (
	// ErrInvalidPartyCount is returned when fewer than 2 parties are specified for MPC.
	ErrInvalidPartyCount = errors.New("mpc: require at least 2 parties")
	// ErrShareCountMismatch is returned when share slices have mismatched party lengths.
	ErrShareCountMismatch = errors.New("mpc: share slice length mismatch")
	// ErrInvalidGarbledWire is returned when an input wire label is missing or malformed.
	ErrInvalidGarbledWire = errors.New("mpc: invalid or missing wire label during garbled evaluation")
)

func fpAdd(a, b uint64) uint64 { return (a + b) % FieldPrime }
func fpSub(a, b uint64) uint64 { return (a + FieldPrime - (b % FieldPrime)) % FieldPrime }
func fpMul(a, b uint64) uint64 { return ((a % FieldPrime) * (b % FieldPrime)) % FieldPrime }

func randomFieldElement() (uint64, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(buf[:]) % FieldPrime, nil
}

// ShareSecret splits secret (mod 2^31-1) into numParties additive shares whose sum mod FieldPrime equals secret.
func ShareSecret(secret uint64, numParties int) ([]uint64, error) {
	if numParties < 2 {
		return nil, ErrInvalidPartyCount
	}
	shares := make([]uint64, numParties)
	var sum uint64
	for i := 0; i < numParties-1; i++ {
		r, err := randomFieldElement()
		if err != nil {
			return nil, err
		}
		shares[i] = r
		sum = fpAdd(sum, r)
	}
	shares[numParties-1] = fpSub(secret%FieldPrime, sum)
	return shares, nil
}

// ReconstructSecret reconstructs the secret from all additive shares modulo FieldPrime.
func ReconstructSecret(shares []uint64) uint64 {
	var sum uint64
	for _, s := range shares {
		sum = fpAdd(sum, s%FieldPrime)
	}
	return sum
}

// AddShares computes local party-by-party addition [x + y] = [x] + [y] (mod FieldPrime).
func AddShares(xShares, yShares []uint64) ([]uint64, error) {
	if len(xShares) != len(yShares) || len(xShares) < 2 {
		return nil, ErrShareCountMismatch
	}
	out := make([]uint64, len(xShares))
	for i := range xShares {
		out[i] = fpAdd(xShares[i], yShares[i])
	}
	return out, nil
}

// ScalarMulShares multiplies each party's share by a public constant scalar modulo FieldPrime.
func ScalarMulShares(xShares []uint64, scalar uint64) []uint64 {
	out := make([]uint64, len(xShares))
	for i, s := range xShares {
		out[i] = fpMul(s, scalar)
	}
	return out
}

// BeaverTriple holds correlated additive shares ([a], [b], [c]) where a * b == c (mod FieldPrime).
type BeaverTriple struct {
	AShares []uint64 `json:"a_shares"`
	BShares []uint64 `json:"b_shares"`
	CShares []uint64 `json:"c_shares"`
}

// GenerateBeaverTriple generates a correlated multiplication triple ([a], [b], [c]) for numParties.
func GenerateBeaverTriple(numParties int) (*BeaverTriple, error) {
	if numParties < 2 {
		return nil, ErrInvalidPartyCount
	}
	a, err := randomFieldElement()
	if err != nil {
		return nil, err
	}
	b, err := randomFieldElement()
	if err != nil {
		return nil, err
	}
	c := fpMul(a, b)

	aShares, err := ShareSecret(a, numParties)
	if err != nil {
		return nil, err
	}
	bShares, err := ShareSecret(b, numParties)
	if err != nil {
		return nil, err
	}
	cShares, err := ShareSecret(c, numParties)
	if err != nil {
		return nil, err
	}
	return &BeaverTriple{
		AShares: aShares,
		BShares: bShares,
		CShares: cShares,
	}, nil
}

// MultiplyWithBeaverTriple computes secret-shared product shares [x * y] from [x], [y] and a BeaverTriple:
// each party masks d_i = x_i - a_i and e_i = y_i - b_i, opens d = sum(d_i) and e = sum(e_i),
// and computes z_i = c_i + d*b_i + e*a_i (+ d*e for party 0).
func MultiplyWithBeaverTriple(xShares, yShares []uint64, triple *BeaverTriple) ([]uint64, error) {
	n := len(xShares)
	if n < 2 || len(yShares) != n || triple == nil || len(triple.AShares) != n || len(triple.BShares) != n || len(triple.CShares) != n {
		return nil, ErrShareCountMismatch
	}
	var d, e uint64
	for i := 0; i < n; i++ {
		di := fpSub(xShares[i], triple.AShares[i])
		ei := fpSub(yShares[i], triple.BShares[i])
		d = fpAdd(d, di)
		e = fpAdd(e, ei)
	}

	zShares := make([]uint64, n)
	for i := 0; i < n; i++ {
		term := fpAdd(triple.CShares[i], fpAdd(fpMul(d, triple.BShares[i]), fpMul(e, triple.AShares[i])))
		if i == 0 {
			term = fpAdd(term, fpMul(d, e))
		}
		zShares[i] = term
	}
	return zShares, nil
}

// GateOp identifies a boolean logic gate in a Yao Garbled Circuit.
type GateOp string

const (
	GateAND GateOp = "AND"
	GateXOR GateOp = "XOR"
	GateOR  GateOp = "OR"
)

// Gate defines a 2-input boolean gate (LeftWire, RightWire -> OutWire).
type Gate struct {
	ID        int    `json:"id"`
	Op        GateOp `json:"op"`
	LeftWire  int    `json:"left_wire"`
	RightWire int    `json:"right_wire"`
	OutWire   int    `json:"out_wire"`
}

// GarbledGate holds the 4 permuted 16-byte ciphertexts indexed by (2*color(L_left) + color(L_right)).
type GarbledGate struct {
	ID        int         `json:"id"`
	LeftWire  int         `json:"left_wire"`
	RightWire int         `json:"right_wire"`
	OutWire   int         `json:"out_wire"`
	Table     [4][16]byte `json:"table"`
}

// GarbledPackage contains the garbled gate tables and output decoding hashes.
type GarbledPackage struct {
	Gates          []GarbledGate            `json:"gates"`
	OutputWires    []int                    `json:"output_wires"`
	OutputDecoders map[int]map[string]uint8 `json:"output_decoders"` // wire -> sha256Hex(label) -> 0|1
}

// GarbledCircuit builds and garbles a boolean circuit using Point-and-Permute Yao Garbled Circuits.
type GarbledCircuit struct {
	numWires    int
	gates       []Gate
	outputWires []int
}

// NewGarbledCircuit creates a new boolean circuit with numWires total wires.
func NewGarbledCircuit(numWires int, outputWires []int) *GarbledCircuit {
	return &GarbledCircuit{
		numWires:    numWires,
		outputWires: append([]int(nil), outputWires...),
	}
}

// AddGate appends a boolean gate in topological order.
func (gc *GarbledCircuit) AddGate(op GateOp, leftWire, rightWire, outWire int) {
	gc.gates = append(gc.gates, Gate{
		ID:        len(gc.gates),
		Op:        op,
		LeftWire:  leftWire,
		RightWire: rightWire,
		OutWire:   outWire,
	})
}

func evalGateBit(op GateOp, a, b uint8) uint8 {
	switch op {
	case GateAND:
		return a & b
	case GateXOR:
		return a ^ b
	case GateOR:
		return a | b
	default:
		return 0
	}
}

func padGateMask(gateID int, leftLabel, rightLabel [16]byte) [16]byte {
	h := sha256.New()
	var idBuf [4]byte
	binary.LittleEndian.PutUint32(idBuf[:], uint32(gateID))
	h.Write(idBuf[:])
	h.Write(leftLabel[:])
	h.Write(rightLabel[:])
	sum := h.Sum(nil)
	var out [16]byte
	copy(out[:], sum[:16])
	return out
}

func outputDecodeTag(wire int, label [16]byte) string {
	h := sha256.New()
	fmt.Fprintf(h, "out:%d:", wire)
	h.Write(label[:])
	return hex.EncodeToString(h.Sum(nil))
}

// Garble generates random 128-bit wire label pairs with opposite Point-and-Permute color bits
// (LSB of byte 15) and returns the GarbledPackage along with the garbler's wire labels.
func (gc *GarbledCircuit) Garble() (*GarbledPackage, [][2][16]byte, error) {
	labels := make([][2][16]byte, gc.numWires)
	for w := 0; w < gc.numWires; w++ {
		if _, err := rand.Read(labels[w][0][:]); err != nil {
			return nil, nil, err
		}
		if _, err := rand.Read(labels[w][1][:]); err != nil {
			return nil, nil, err
		}
		// Enforce opposite Point-and-Permute color bit in LSB of byte 15
		c0 := labels[w][0][15] & 1
		labels[w][1][15] = (labels[w][1][15] & 0xFE) | (c0 ^ 1)
	}

	gGates := make([]GarbledGate, len(gc.gates))
	for i, g := range gc.gates {
		var gg GarbledGate
		gg.ID = g.ID
		gg.LeftWire = g.LeftWire
		gg.RightWire = g.RightWire
		gg.OutWire = g.OutWire

		for bu := uint8(0); bu <= 1; bu++ {
			for bv := uint8(0); bv <= 1; bv++ {
				lu := labels[g.LeftWire][bu]
				lv := labels[g.RightWire][bv]
				colorU := lu[15] & 1
				colorV := lv[15] & 1
				slot := int(2*colorU + colorV)

				outBit := evalGateBit(g.Op, bu, bv)
				lw := labels[g.OutWire][outBit]
				mask := padGateMask(g.ID, lu, lv)
				for b := 0; b < 16; b++ {
					gg.Table[slot][b] = lw[b] ^ mask[b]
				}
			}
		}
		gGates[i] = gg
	}

	decoders := make(map[int]map[string]uint8, len(gc.outputWires))
	for _, outW := range gc.outputWires {
		decoders[outW] = map[string]uint8{
			outputDecodeTag(outW, labels[outW][0]): 0,
			outputDecodeTag(outW, labels[outW][1]): 1,
		}
	}

	return &GarbledPackage{
		Gates:          gGates,
		OutputWires:    append([]int(nil), gc.outputWires...),
		OutputDecoders: decoders,
	}, labels, nil
}

// EvaluateGarbled obliviously evaluates a GarbledPackage given the active 128-bit wire labels
// for the input wires, using O(1) Point-and-Permute table lookup at each gate.
func EvaluateGarbled(pkg *GarbledPackage, inputLabels map[int][16]byte) (map[int]uint8, error) {
	active := make(map[int][16]byte, len(inputLabels)+len(pkg.Gates))
	for w, lbl := range inputLabels {
		active[w] = lbl
	}

	for _, gg := range pkg.Gates {
		lu, okU := active[gg.LeftWire]
		lv, okV := active[gg.RightWire]
		if !okU || !okV {
			return nil, ErrInvalidGarbledWire
		}
		slot := int(2*(lu[15]&1) + (lv[15] & 1))
		mask := padGateMask(gg.ID, lu, lv)
		var lw [16]byte
		for b := 0; b < 16; b++ {
			lw[b] = gg.Table[slot][b] ^ mask[b]
		}
		active[gg.OutWire] = lw
	}

	outputs := make(map[int]uint8, len(pkg.OutputWires))
	for _, outW := range pkg.OutputWires {
		lbl, ok := active[outW]
		if !ok {
			return nil, ErrInvalidGarbledWire
		}
		bit, decOK := pkg.OutputDecoders[outW][outputDecodeTag(outW, lbl)]
		if !decOK {
			return nil, ErrInvalidGarbledWire
		}
		outputs[outW] = bit
	}
	return outputs, nil
}
