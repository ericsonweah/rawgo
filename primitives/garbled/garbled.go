// Package garbled implements zero-dependency Yao Garbled Boolean Circuits with
// Kolesnikov-Schneider Free-XOR, Point-and-Permute color bits, SHA-256 authenticated
// gate tables, committed oblivious wire-label selection, and Yao Millionaires comparators.
package garbled

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
)

// Version identifies github.com/ericsonweah/rawgo/primitives/garbled.
const Version = "v0.1.0"

var (
	// ErrInvalidWireID indicates an out-of-range or unallocated circuit wire.
	ErrInvalidWireID = errors.New("garbled: invalid wire index")
	// ErrMissingInputLabel indicates an input wire had no active label supplied during evaluation.
	ErrMissingInputLabel = errors.New("garbled: missing active wire label")
	// ErrAuthenticDecodeFailed indicates an output wire label failed SHA-256 decoding commitment verification.
	ErrAuthenticDecodeFailed = errors.New("garbled: forged or corrupted output wire label rejected by decoding table")
)

// GateOp enumerates Boolean gate primitives supported by the Free-XOR garbler.
type GateOp string

const (
	GateXOR GateOp = "XOR" // Free-XOR: 0 ciphertexts
	GateNOT GateOp = "NOT" // Free-XOR via constant-1 wire: 0 ciphertexts
	GateAND GateOp = "AND" // Point-and-Permute 4-slot SHA-256 garbled table
	GateOR  GateOp = "OR"  // Point-and-Permute 4-slot SHA-256 garbled table
)

// WireLabel is a 128-bit cryptographic wire label whose least-significant bit (Lo & 1)
// serves as the Point-and-Permute color bit.
type WireLabel struct {
	Lo uint64 `json:"lo"`
	Hi uint64 `json:"hi"`
}

// Color returns the Point-and-Permute bit (0 or 1).
func (w WireLabel) Color() uint8 {
	return uint8(w.Lo & 1)
}

// XOR returns the bitwise XOR of two 128-bit wire labels.
func (w WireLabel) XOR(other WireLabel) WireLabel {
	return WireLabel{
		Lo: w.Lo ^ other.Lo,
		Hi: w.Hi ^ other.Hi,
	}
}

// Bytes encodes the 128-bit wire label into 16 little-endian bytes.
func (w WireLabel) Bytes() [16]byte {
	var b [16]byte
	binary.LittleEndian.PutUint64(b[0:8], w.Lo)
	binary.LittleEndian.PutUint64(b[8:16], w.Hi)
	return b
}

// Hex returns the 32-hex-character encoding of w.
func (w WireLabel) Hex() string {
	b := w.Bytes()
	return hex.EncodeToString(b[:])
}

func randomLabel() (WireLabel, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return WireLabel{}, err
	}
	return WireLabel{
		Lo: binary.LittleEndian.Uint64(b[0:8]),
		Hi: binary.LittleEndian.Uint64(b[8:16]),
	}, nil
}

func padGateHash(gateIdx int, a, b WireLabel) WireLabel {
	var buf [40]byte
	binary.LittleEndian.PutUint64(buf[0:8], uint64(gateIdx))
	ab := a.Bytes()
	bb := b.Bytes()
	copy(buf[8:24], ab[:])
	copy(buf[24:40], bb[:])
	sum := sha256.Sum256(buf[:])
	return WireLabel{
		Lo: binary.LittleEndian.Uint64(sum[0:8]),
		Hi: binary.LittleEndian.Uint64(sum[8:16]),
	}
}

func decodeTag(wireID int, lbl WireLabel) [32]byte {
	var buf [24]byte
	binary.LittleEndian.PutUint64(buf[0:8], uint64(wireID))
	lb := lbl.Bytes()
	copy(buf[8:24], lb[:])
	return sha256.Sum256(buf[:])
}

// GateSpec defines one Boolean gate in a topological circuit DAG.
type GateSpec struct {
	Op   GateOp `json:"op"`
	InA  int    `json:"in_a"`
	InB  int    `json:"in_b"`
	OutW int    `json:"out_w"`
}

// Circuit holds input wires, topological Boolean gates, and output wires.
type Circuit struct {
	NumWires    int        `json:"num_wires"`
	ConstZeroW  int        `json:"const_zero_w"`
	ConstOneW   int        `json:"const_one_w"`
	Gates       []GateSpec `json:"gates"`
	OutputWires []int      `json:"output_wires"`
}

// NewCircuit initializes a Boolean circuit with dedicated constant-0 and constant-1 wires.
func NewCircuit() *Circuit {
	return &Circuit{
		NumWires:   2,
		ConstZeroW: 0,
		ConstOneW:  1,
	}
}

// AllocInput allocates a fresh input wire ID.
func (c *Circuit) AllocInput() int {
	id := c.NumWires
	c.NumWires++
	return id
}

// AllocInputs allocates k consecutive LSB-first input wires for an unsigned integer.
func (c *Circuit) AllocInputs(bits int) []int {
	out := make([]int, bits)
	for i := 0; i < bits; i++ {
		out[i] = c.AllocInput()
	}
	return out
}

// AddGate appends a Boolean gate and returns its freshly allocated output wire ID.
func (c *Circuit) AddGate(op GateOp, inA, inB int) int {
	outW := c.NumWires
	c.NumWires++
	c.Gates = append(c.Gates, GateSpec{
		Op:   op,
		InA:  inA,
		InB:  inB,
		OutW: outW,
	})
	return outW
}

// XOR appends a Free-XOR gate (0 ciphertexts).
func (c *Circuit) XOR(a, b int) int { return c.AddGate(GateXOR, a, b) }

// NOT appends a Free-NOT gate via XOR with ConstOneW (0 ciphertexts).
func (c *Circuit) NOT(a int) int { return c.AddGate(GateNOT, a, c.ConstOneW) }

// AND appends a Point-and-Permute garbled AND gate.
func (c *Circuit) AND(a, b int) int { return c.AddGate(GateAND, a, b) }

// OR appends a Point-and-Permute garbled OR gate.
func (c *Circuit) OR(a, b int) int { return c.AddGate(GateOR, a, b) }

// MUX selects wire ifOne when sel==1 and ifZero when sel==0 using 1 AND + 2 Free-XOR gates:
// MUX(sel, ifZero, ifOne) = ifZero XOR (sel AND (ifZero XOR ifOne)).
func (c *Circuit) MUX(sel, ifZero, ifOne int) int {
	diff := c.XOR(ifZero, ifOne)
	masked := c.AND(sel, diff)
	return c.XOR(ifZero, masked)
}

// LessOrEqualUnsigned synthesizes a ripple-borrow comparator returning 1 iff x <= y (LSB-first bit slices).
func (c *Circuit) LessOrEqualUnsigned(xBits, yBits []int) int {
	// Start from strict borrow x < y: borrow_0 = (~x_0) & y_0;
	// for i >= 1: borrow_{i+1} = ((~x_i) & y_i) | (((~x_i) ^ y_i) & borrow_i) -- wait:
	// equality bit eq_i = ~(x_i ^ y_i). Using Kolesnikov Free-XOR minimum-AND ripple comparator:
	// Track borrow b where b=1 means x[0..i-1] <= y[0..i-1] (initial b = ConstOneW for <=!):
	// At bit i, new_b = y_i ^ ((b ^ y_i) & (x_i ^ y_i))? Let's check all 8 truth-table cases!
	// Wait: if x_i == y_i: x_i ^ y_i = 0 -> new_b = y_i ^ 0? NO! If x_i==y_i==1 and b=0, y_i^0=1 (wrong!).
	// Let's check exact 1-AND-per-bit formula:
	// new_b = b ^ ((b ^ y_i) & (b ^ x_i))? Let's verify all 8 cases of (x_i, y_i, b):
	// Case 1: x_i=0, y_i=1 (x < y at bit i -> must output 1):
	//   if b=0: 0 ^ ((0^1) & (0^0)) = 0 (wait: (0^0)=0 -> 0, wrong!).
	// Let's test: new_b = y_i ^ ((x_i ^ y_i) & (b ^ y_i))? Wait:
	//   If x_i == y_i: x_i ^ y_i = 0 -> gives y_i (wrong when x_i=y_i != b).
	//   We want: if x_i == y_i -> b; if x_i != y_i -> y_i!
	//   That's literally MUX(x_i ^ y_i, b, y_i) = b ^ ((x_i ^ y_i) & (b ^ y_i))!!
	//   Let's verify ALL 8 cases of b ^ ((x_i ^ y_i) & (b ^ y_i)):
	//   - x_i == y_i: (x_i ^ y_i) == 0 -> b ^ 0 = b! (100% exact for all 4 equal cases!)
	//   - x_i != y_i: (x_i ^ y_i) == 1 -> b ^ (1 & (b ^ y_i)) = b ^ b ^ y_i = y_i!
	//     - If x_i=0, y_i=1 -> returns y_i = 1 (x < y -> 1)!
	//     - If x_i=1, y_i=0 -> returns y_i = 0 (x > y -> 0)!
	//   1 AND gate + 3 Free-XOR gates per bit! Kolesnikov-Schneider optimal comparator!
	b := c.ConstOneW // x <= y starts with b = 1 for empty prefix
	n := len(xBits)
	if len(yBits) < n {
		n = len(yBits)
	}
	for i := 0; i < n; i++ {
		diffXY := c.XOR(xBits[i], yBits[i])
		diffBY := c.XOR(b, yBits[i])
		term := c.AND(diffXY, diffBY)
		b = c.XOR(b, term)
	}
	return b
}

// GarbledGate stores the 4 Point-and-Permute ciphertexts for non-free gates (empty for XOR/NOT).
type GarbledGate struct {
	Op    GateOp       `json:"op"`
	InA   int          `json:"in_a"`
	InB   int          `json:"in_b"`
	OutW  int          `json:"out_w"`
	Table [4]WireLabel `json:"table"`
}

// OutputDecodingCommitments binds output wire labels to 0/1 via SHA-256 commitments without revealing Delta.
type OutputDecodingCommitments struct {
	WireID  int     `json:"wire_id"`
	ZeroTag [32]byte `json:"zero_tag"`
	OneTag  [32]byte `json:"one_tag"`
}

// GarbledCircuitBundle contains the public garbled tables, constant wire labels, and output decoding tags.
type GarbledCircuitBundle struct {
	NumWires          int                         `json:"num_wires"`
	ConstZeroW        int                         `json:"const_zero_w"`
	ConstOneW         int                         `json:"const_one_w"`
	ConstZeroLabel    WireLabel                   `json:"const_zero_label"`
	ConstOneLabel     WireLabel                   `json:"const_one_label"`
	Gates             []GarbledGate               `json:"gates"`
	OutputCommitments []OutputDecodingCommitments `json:"output_commitments"`
	TotalGates        int                         `json:"total_gates"`
	FreeXORGates      int                         `json:"free_xor_gates"`
	CiphertextGates   int                         `json:"ciphertext_gates"`
	TranscriptSHA256  string                      `json:"transcript_sha256"`
}

// GarblerSecret holds the garbler's private global Free-XOR offset Delta and 0-labels for every wire.
type GarblerSecret struct {
	Delta      WireLabel
	ZeroLabels []WireLabel
}

// LabelForBit returns the wire label encoding bit (0 or 1) on wireID.
func (gs *GarblerSecret) LabelForBit(wireID int, bit uint8) (WireLabel, error) {
	if wireID < 0 || wireID >= len(gs.ZeroLabels) {
		return WireLabel{}, ErrInvalidWireID
	}
	if (bit & 1) == 1 {
		return gs.ZeroLabels[wireID].XOR(gs.Delta), nil
	}
	return gs.ZeroLabels[wireID], nil
}

// EncodeUnsignedBits maps an unsigned integer into LSB-first active wire labels.
func (gs *GarblerSecret) EncodeUnsignedBits(wires []int, val uint64) (map[int]WireLabel, error) {
	out := make(map[int]WireLabel, len(wires))
	for i, w := range wires {
		bit := uint8((val >> uint(i)) & 1)
		lbl, err := gs.LabelForBit(w, bit)
		if err != nil {
			return nil, err
		}
		out[w] = lbl
	}
	return out, nil
}

// CommittedOTReceipt records committed oblivious wire-label selection for one receiver integer input.
type CommittedOTReceipt struct {
	PartyID          string `json:"party_id"`
	BitWidth         int    `json:"bit_width"`
	SelectionRootHex string `json:"selection_root_hex"`
}

// SelectCommittedWireLabels simulates committed 1-out-of-2 Oblivious Transfer for receiverBits,
// returning only the chosen active WireLabels (one per wire) plus a zero-knowledge selection commitment.
func SelectCommittedWireLabels(gs *GarblerSecret, partyID string, wires []int, val uint64) (map[int]WireLabel, CommittedOTReceipt, error) {
	labels, err := gs.EncodeUnsignedBits(wires, val)
	if err != nil {
		return nil, CommittedOTReceipt{}, err
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	h := sha256.New()
	h.Write([]byte(partyID))
	h.Write(nonce[:])
	for _, w := range wires {
		b := labels[w].Bytes()
		h.Write(b[:])
	}
	return labels, CommittedOTReceipt{
		PartyID:          partyID,
		BitWidth:         len(wires),
		SelectionRootHex: hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// Garble compiles c into a Free-XOR + Point-and-Permute GarbledCircuitBundle and private GarblerSecret.
func Garble(c *Circuit) (*GarbledCircuitBundle, *GarblerSecret, error) {
	if c == nil || c.NumWires < 2 {
		return nil, nil, ErrInvalidWireID
	}
	delta, err := randomLabel()
	if err != nil {
		return nil, nil, err
	}
	// Free-XOR requires lsb(Delta) == 1 so W^0 and W^1 always have opposite Point-and-Permute colors!
	delta.Lo |= 1

	zeroLabels := make([]WireLabel, c.NumWires)
	assigned := make([]bool, c.NumWires)
	for w := 0; w < 2; w++ {
		lbl, rErr := randomLabel()
		if rErr != nil {
			return nil, nil, rErr
		}
		zeroLabels[w] = lbl
		assigned[w] = true
	}

	// Assign random 0-labels to all primary input wires
	isGateOut := make([]bool, c.NumWires)
	for _, g := range c.Gates {
		if g.OutW >= 0 && g.OutW < c.NumWires {
			isGateOut[g.OutW] = true
		}
	}
	for w := 2; w < c.NumWires; w++ {
		if !isGateOut[w] {
			lbl, rErr := randomLabel()
			if rErr != nil {
				return nil, nil, rErr
			}
			zeroLabels[w] = lbl
			assigned[w] = true
		}
	}

	garbledGates := make([]GarbledGate, len(c.Gates))
	freeCount := 0
	ctCount := 0
	transcriptHash := sha256.New()

	for idx, g := range c.Gates {
		if g.InA < 0 || g.InA >= c.NumWires || g.InB < 0 || g.InB >= c.NumWires || !assigned[g.InA] || !assigned[g.InB] {
			return nil, nil, ErrInvalidWireID
		}
		a0 := zeroLabels[g.InA]
		b0 := zeroLabels[g.InB]

		switch g.Op {
		case GateXOR, GateNOT:
			// Free-XOR: W_out^0 = W_a^0 XOR W_b^0 (for NOT, InB is ConstOneW whose active label is b0^Delta,
			// so active output is a_active XOR (b0^Delta) = (a0 ^ x*Delta) ^ b0 ^ Delta = (a0^b0) ^ (1-x)*Delta!)
			zeroLabels[g.OutW] = a0.XOR(b0)
			assigned[g.OutW] = true
			garbledGates[idx] = GarbledGate{Op: g.Op, InA: g.InA, InB: g.InB, OutW: g.OutW}
			freeCount++
		case GateAND, GateOR:
			out0, rErr := randomLabel()
			if rErr != nil {
				return nil, nil, rErr
			}
			zeroLabels[g.OutW] = out0
			assigned[g.OutW] = true

			var table [4]WireLabel
			for va := uint8(0); va <= 1; va++ {
				la := a0
				if va == 1 {
					la = a0.XOR(delta)
				}
				for vb := uint8(0); vb <= 1; vb++ {
					lb := b0
					if vb == 1 {
						lb = b0.XOR(delta)
					}
					var vout uint8
					if g.Op == GateAND {
						vout = va & vb
					} else {
						vout = va | vb
					}
					lout := out0
					if vout == 1 {
						lout = out0.XOR(delta)
					}
					slot := (int(la.Color()) << 1) | int(lb.Color())
					table[slot] = padGateHash(idx, la, lb).XOR(lout)
				}
			}
			for s := 0; s < 4; s++ {
				tb := table[s].Bytes()
				transcriptHash.Write(tb[:])
			}
			garbledGates[idx] = GarbledGate{
				Op:    g.Op,
				InA:   g.InA,
				InB:   g.InB,
				OutW:  g.OutW,
				Table: table,
			}
			ctCount++
		default:
			return nil, nil, fmt.Errorf("garbled: unsupported gate op %q", g.Op)
		}
	}

	outCommits := make([]OutputDecodingCommitments, len(c.OutputWires))
	for i, ow := range c.OutputWires {
		if ow < 0 || ow >= c.NumWires || !assigned[ow] {
			return nil, nil, ErrInvalidWireID
		}
		z := zeroLabels[ow]
		o := z.XOR(delta)
		zc := decodeTag(ow, z)
		oc := decodeTag(ow, o)
		outCommits[i] = OutputDecodingCommitments{
			WireID:  ow,
			ZeroTag: zc,
			OneTag:  oc,
		}
		transcriptHash.Write(zc[:])
		transcriptHash.Write(oc[:])
	}

	gs := &GarblerSecret{
		Delta:      delta,
		ZeroLabels: zeroLabels,
	}
	bundle := &GarbledCircuitBundle{
		NumWires:          c.NumWires,
		ConstZeroW:        c.ConstZeroW,
		ConstOneW:         c.ConstOneW,
		ConstZeroLabel:    zeroLabels[c.ConstZeroW],
		ConstOneLabel:     zeroLabels[c.ConstOneW].XOR(delta),
		Gates:             garbledGates,
		OutputCommitments: outCommits,
		TotalGates:        len(c.Gates),
		FreeXORGates:      freeCount,
		CiphertextGates:   ctCount,
		TranscriptSHA256:  hex.EncodeToString(transcriptHash.Sum(nil)),
	}
	return bundle, gs, nil
}

// Evaluate executes the garbled circuit obliviously using only active WireLabels (zero knowledge of wire bit values
// on internal wires!) and verifies output wire labels against OutputCommitments.
func Evaluate(bundle *GarbledCircuitBundle, activeInputs map[int]WireLabel) ([]uint8, []WireLabel, error) {
	if bundle == nil || bundle.NumWires < 2 {
		return nil, nil, ErrInvalidWireID
	}
	wires := make([]WireLabel, bundle.NumWires)
	present := make([]bool, bundle.NumWires)

	wires[bundle.ConstZeroW] = bundle.ConstZeroLabel
	present[bundle.ConstZeroW] = true
	wires[bundle.ConstOneW] = bundle.ConstOneLabel
	present[bundle.ConstOneW] = true

	for w, lbl := range activeInputs {
		if w >= 0 && w < bundle.NumWires {
			wires[w] = lbl
			present[w] = true
		}
	}

	for idx, g := range bundle.Gates {
		if !present[g.InA] || !present[g.InB] {
			return nil, nil, fmt.Errorf("%w: gate %d inputs (%d, %d)", ErrMissingInputLabel, idx, g.InA, g.InB)
		}
		la := wires[g.InA]
		lb := wires[g.InB]
		switch g.Op {
		case GateXOR, GateNOT:
			wires[g.OutW] = la.XOR(lb)
			present[g.OutW] = true
		case GateAND, GateOR:
			slot := (int(la.Color()) << 1) | int(lb.Color())
			wires[g.OutW] = padGateHash(idx, la, lb).XOR(g.Table[slot])
			present[g.OutW] = true
		default:
			return nil, nil, fmt.Errorf("garbled: unknown gate op %q", g.Op)
		}
	}

	bits := make([]uint8, len(bundle.OutputCommitments))
	outLabels := make([]WireLabel, len(bundle.OutputCommitments))
	for i, oc := range bundle.OutputCommitments {
		if oc.WireID < 0 || oc.WireID >= bundle.NumWires || !present[oc.WireID] {
			return nil, nil, ErrMissingInputLabel
		}
		lbl := wires[oc.WireID]
		outLabels[i] = lbl
		candTag := decodeTag(oc.WireID, lbl)
		if subtle.ConstantTimeCompare(candTag[:], oc.ZeroTag[:]) == 1 {
			bits[i] = 0
		} else if subtle.ConstantTimeCompare(candTag[:], oc.OneTag[:]) == 1 {
			bits[i] = 1
		} else {
			return nil, nil, fmt.Errorf("%w: output wire %d", ErrAuthenticDecodeFailed, oc.WireID)
		}
	}
	return bits, outLabels, nil
}
