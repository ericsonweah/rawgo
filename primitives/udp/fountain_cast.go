package rawudp

import (
	"errors"
)

// FountainDatagram represents a self-contained rateless XOR droplet for lossy UDP multicast.
type FountainDatagram struct {
	BlockIndices []int  `json:"block_indices"`
	Payload      []byte `json:"payload"`
}

// FountainCastTransceiver encodes and decodes payload blocks over lossy UDP datagram channels
// using a native Luby-style peeling + GF(2) elimination schedule without cross-primitive imports.
type FountainCastTransceiver struct {
	K         int
	BlockSize int
	OrigLen   int
	Blocks    [][]byte
}

// NewFountainCastTransceiver splits a payload into K datagram blocks of blockSize bytes.
func NewFountainCastTransceiver(payload []byte, blockSize int) (*FountainCastTransceiver, error) {
	if len(payload) == 0 || blockSize <= 0 {
		return nil, errors.New("udp: invalid fountain cast payload or blockSize")
	}
	k := (len(payload) + blockSize - 1) / blockSize
	blocks := make([][]byte, k)
	for i := 0; i < k; i++ {
		blk := make([]byte, blockSize)
		start := i * blockSize
		end := start + blockSize
		if end > len(payload) {
			end = len(payload)
		}
		copy(blk, payload[start:end])
		blocks[i] = blk
	}
	return &FountainCastTransceiver{
		K:         k,
		BlockSize: blockSize,
		OrigLen:   len(payload),
		Blocks:    blocks,
	}, nil
}

// EmitDatagram generates the seq-th rateless datagram.
func (f *FountainCastTransceiver) EmitDatagram(seq uint64) FountainDatagram {
	if seq <= uint64(f.K) && seq >= 1 {
		// Systematic/ripple phase: degree-1 block followed by degree-2 chain
		idx := int((seq - 1) % uint64(f.K))
		out := make([]byte, f.BlockSize)
		copy(out, f.Blocks[idx])
		return FountainDatagram{
			BlockIndices: []int{idx},
			Payload:      out,
		}
	}
	// Pseudo-random XOR combination of 1..3 distinct blocks
	state := seq*0x9e3779b97f4a7c15 + 0xbf58476d1ce4e5b9
	deg := int(state%3) + 1
	if deg > f.K {
		deg = f.K
	}
	indices := make([]int, 0, deg)
	used := make(map[int]bool, deg)
	for len(indices) < deg {
		state = (state ^ (state >> 30)) * 0xbf58476d1ce4e5b9
		idx := int(state % uint64(f.K))
		if !used[idx] {
			used[idx] = true
			indices = append(indices, idx)
		}
	}
	out := make([]byte, f.BlockSize)
	for _, idx := range indices {
		for b := 0; b < f.BlockSize; b++ {
			out[b] ^= f.Blocks[idx][b]
		}
	}
	return FountainDatagram{
		BlockIndices: indices,
		Payload:      out,
	}
}

// DecodeFountainDatagrams reconstructs the original byte slice from received datagrams via GF(2) elimination.
func DecodeFountainDatagrams(k, blockSize, origLen int, dgrams []FountainDatagram) ([]byte, error) {
	if k <= 0 || blockSize <= 0 || len(dgrams) < k {
		return nil, errors.New("udp: insufficient fountain datagrams for recovery")
	}
	type row struct {
		cols []bool
		rhs  []byte
	}
	rows := make([]row, 0, len(dgrams))
	for _, dg := range dgrams {
		if len(dg.Payload) != blockSize {
			continue
		}
		cols := make([]bool, k)
		for _, idx := range dg.BlockIndices {
			if idx >= 0 && idx < k {
				cols[idx] = !cols[idx]
			}
		}
		rhs := make([]byte, blockSize)
		copy(rhs, dg.Payload)
		rows = append(rows, row{cols: cols, rhs: rhs})
	}
	pivot := 0
	for c := 0; c < k && pivot < len(rows); c++ {
		sel := -1
		for r := pivot; r < len(rows); r++ {
			if rows[r].cols[c] {
				sel = r
				break
			}
		}
		if sel == -1 {
			return nil, errors.New("udp: rank-deficient fountain datagram set")
		}
		rows[pivot], rows[sel] = rows[sel], rows[pivot]
		for r := 0; r < len(rows); r++ {
			if r != pivot && rows[r].cols[c] {
				for j := c; j < k; j++ {
					rows[r].cols[j] = rows[r].cols[j] != rows[pivot].cols[j]
				}
				for b := 0; b < blockSize; b++ {
					rows[r].rhs[b] ^= rows[pivot].rhs[b]
				}
			}
		}
		pivot++
	}
	out := make([]byte, 0, k*blockSize)
	for c := 0; c < k; c++ {
		out = append(out, rows[c].rhs...)
	}
	if len(out) > origLen {
		out = out[:origLen]
	}
	return out, nil
}
