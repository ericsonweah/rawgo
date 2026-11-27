package control

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
)

// Pure-Go ISO/IEC 18004 QR Code Version 6-L (41x41) Byte-mode SVG encoder.
// Zero third-party dependencies; supports payloads up to 134 bytes (covering all RawXForge TOTP URIs)
// and emits CSP-safe `data:image/svg+xml;base64,...` data URIs.

const (
	qrV6Size          = 41
	qrV6DataCodewords = 136 // 2 blocks x 68 data codewords
	qrV6BlockDataLen  = 68
	qrV6BlockECLen    = 18 // RS(86, 68) per block
	qrQuietZone       = 4
)

var (
	ErrQRPayloadEmpty   = errors.New("qr: payload must not be empty")
	ErrQRPayloadTooLong = errors.New("qr: payload exceeds Version 6-L capacity (134 bytes)")
)

var (
	gfExpTable [512]byte
	gfLogTable [256]byte
	rsGen18    [19]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExpTable[i] = byte(x)
		gfLogTable[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d // x^8 + x^4 + x^3 + x^2 + 1
		}
	}
	for i := 255; i < 512; i++ {
		gfExpTable[i] = gfExpTable[i-255]
	}

	poly := []byte{1}
	for i := 0; i < qrV6BlockECLen; i++ {
		next := make([]byte, len(poly)+1)
		alphaPow := gfExpTable[i]
		for j, coeff := range poly {
			next[j] ^= coeff
			next[j+1] ^= gfMul(coeff, alphaPow)
		}
		poly = next
	}
	copy(rsGen18[:], poly)
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExpTable[int(gfLogTable[a])+int(gfLogTable[b])]
}

func computeRS18(data []byte) [qrV6BlockECLen]byte {
	var rem [qrV6BlockECLen]byte
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem[:], rem[1:])
		rem[qrV6BlockECLen-1] = 0
		if factor != 0 {
			for j := 0; j < qrV6BlockECLen; j++ {
				rem[j] ^= gfMul(rsGen18[j+1], factor)
			}
		}
	}
	return rem
}

// EncodeQRMatrixV6L encodes up to 134 bytes into a 41x41 ISO/IEC 18004 Version 6-L QR matrix.
func EncodeQRMatrixV6L(payload []byte) ([qrV6Size][qrV6Size]bool, error) {
	var empty [qrV6Size][qrV6Size]bool
	if len(payload) == 0 {
		return empty, ErrQRPayloadEmpty
	}
	if len(payload) > 134 {
		return empty, ErrQRPayloadTooLong
	}

	// 1. Build 136 Byte-mode data codewords
	bits := make([]bool, 0, qrV6DataCodewords*8)
	appendBits := func(val int, count int) {
		for i := count - 1; i >= 0; i-- {
			bits = append(bits, ((val>>i)&1) == 1)
		}
	}
	appendBits(0b0100, 4) // Byte mode indicator
	appendBits(len(payload), 8)
	for _, b := range payload {
		appendBits(int(b), 8)
	}
	for i := 0; i < 4 && len(bits) < qrV6DataCodewords*8; i++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	dataWords := make([]byte, 0, qrV6DataCodewords)
	for i := 0; i < len(bits); i += 8 {
		var cw byte
		for b := 0; b < 8; b++ {
			cw <<= 1
			if bits[i+b] {
				cw |= 1
			}
		}
		dataWords = append(dataWords, cw)
	}
	padBytes := [2]byte{0xEC, 0x11}
	for padIdx := 0; len(dataWords) < qrV6DataCodewords; padIdx++ {
		dataWords = append(dataWords, padBytes[padIdx%2])
	}

	// 2. Compute RS(86, 68) EC blocks and interleave
	blk0 := dataWords[:qrV6BlockDataLen]
	blk1 := dataWords[qrV6BlockDataLen:]
	ec0 := computeRS18(blk0)
	ec1 := computeRS18(blk1)

	interleaved := make([]byte, 0, qrV6DataCodewords+2*qrV6BlockECLen)
	for i := 0; i < qrV6BlockDataLen; i++ {
		interleaved = append(interleaved, blk0[i], blk1[i])
	}
	for i := 0; i < qrV6BlockECLen; i++ {
		interleaved = append(interleaved, ec0[i], ec1[i])
	}

	stream := make([]bool, 0, len(interleaved)*8+7)
	for _, cw := range interleaved {
		for i := 7; i >= 0; i-- {
			stream = append(stream, ((cw>>i)&1) == 1)
		}
	}
	for i := 0; i < 7; i++ {
		stream = append(stream, false) // Version 6 remainder bits
	}

	// 3. Construct base function patterns & reservation map
	var base [qrV6Size][qrV6Size]bool
	var reserved [qrV6Size][qrV6Size]bool

	placeFinder := func(topRow, leftCol int) {
		for dr := -1; dr <= 7; dr++ {
			r := topRow + dr
			if r < 0 || r >= qrV6Size {
				continue
			}
			for dc := -1; dc <= 7; dc++ {
				c := leftCol + dc
				if c < 0 || c >= qrV6Size {
					continue
				}
				reserved[r][c] = true
				inOuter := dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6 && (dr == 0 || dr == 6 || dc == 0 || dc == 6)
				inCenter := dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4
				base[r][c] = inOuter || inCenter
			}
		}
	}
	placeFinder(0, 0)
	placeFinder(0, qrV6Size-7)
	placeFinder(qrV6Size-7, 0)

	// Alignment pattern at (34, 34) for Version 6 ({6, 34} where finder-overlapping pairs are skipped)
	for dr := -2; dr <= 2; dr++ {
		for dc := -2; dc <= 2; dc++ {
			r, c := 34+dr, 34+dc
			reserved[r][c] = true
			base[r][c] = dr == -2 || dr == 2 || dc == -2 || dc == 2 || (dr == 0 && dc == 0)
		}
	}

	// Timing patterns on row 6 and col 6
	for i := 8; i < qrV6Size-8; i++ {
		if !reserved[6][i] {
			reserved[6][i] = true
			base[6][i] = i%2 == 0
		}
		if !reserved[i][6] {
			reserved[i][6] = true
			base[i][6] = i%2 == 0
		}
	}

	// Reserve format info strips & dark module (33, 8)
	for i := 0; i <= 8; i++ {
		reserved[8][i] = true
		reserved[i][8] = true
	}
	for i := qrV6Size - 8; i < qrV6Size; i++ {
		reserved[8][i] = true
		reserved[i][8] = true
	}
	base[qrV6Size-8][8] = true // Always-dark module at (4*6 + 9, 8) = (33, 8)

	// 4. Zig-zag placement of data + EC + remainder bits
	bitIdx := 0
	upward := true
	for col := qrV6Size - 1; col > 0; col -= 2 {
		if col == 6 {
			col-- // Skip vertical timing column
		}
		for step := 0; step < qrV6Size; step++ {
			row := step
			if upward {
				row = qrV6Size - 1 - step
			}
			for dx := 0; dx < 2; dx++ {
				c := col - dx
				if !reserved[row][c] {
					if bitIdx < len(stream) {
						base[row][c] = stream[bitIdx]
						bitIdx++
					}
				}
			}
		}
		upward = !upward
	}

	// 5. Evaluate all 8 ISO/IEC 18004 masks and pick the lowest penalty score
	bestScore := int(^uint(0) >> 1)
	var bestGrid [qrV6Size][qrV6Size]bool
	for mask := 0; mask < 8; mask++ {
		cand := applyQRMaskAndFormat(base, reserved, mask)
		score := scoreQRPenalty(cand)
		if score < bestScore {
			bestScore = score
			bestGrid = cand
		}
	}
	return bestGrid, nil
}

func applyQRMaskAndFormat(base, reserved [qrV6Size][qrV6Size]bool, mask int) [qrV6Size][qrV6Size]bool {
	out := base
	for r := 0; r < qrV6Size; r++ {
		for c := 0; c < qrV6Size; c++ {
			if reserved[r][c] {
				continue
			}
			var invert bool
			switch mask {
			case 0:
				invert = (r+c)%2 == 0
			case 1:
				invert = r%2 == 0
			case 2:
				invert = c%3 == 0
			case 3:
				invert = (r+c)%3 == 0
			case 4:
				invert = (r/2+c/3)%2 == 0
			case 5:
				invert = (r*c)%2+(r*c)%3 == 0
			case 6:
				invert = ((r*c)%2+(r*c)%3)%2 == 0
			case 7:
				invert = ((r+c)%2+(r*c)%3)%2 == 0
			}
			if invert {
				out[r][c] = !out[r][c]
			}
		}
	}

	// BCH(15, 5) format word for EC Level L (01) + 3-bit mask, XORed with 0x5412
	data5 := (0b01 << 3) | (mask & 0x7)
	rem := data5 << 10
	for i := 14; i >= 10; i-- {
		if ((rem >> i) & 1) != 0 {
			rem ^= 0x537 << (i - 10)
		}
	}
	formatBits := ((data5 << 10) | rem) ^ 0x5412
	fbit := func(idx int) bool {
		return ((formatBits >> idx) & 1) == 1
	}

	// Copy 1: around top-left finder
	tlRowCols := [8]int{0, 1, 2, 3, 4, 5, 7, 8}
	for i, col := range tlRowCols {
		out[8][col] = fbit(14 - i)
	}
	tlColRows := [7]int{7, 5, 4, 3, 2, 1, 0}
	for i, row := range tlColRows {
		out[row][8] = fbit(6 - i)
	}

	// Copy 2: bottom-left col 8 (bits 14..8) + top-right row 8 (bits 7..0)
	for i := 0; i < 7; i++ {
		out[qrV6Size-1-i][8] = fbit(14 - i)
	}
	for i := 0; i < 8; i++ {
		out[8][qrV6Size-8+i] = fbit(7 - i)
	}
	out[qrV6Size-8][8] = true
	return out
}

func scoreQRPenalty(g [qrV6Size][qrV6Size]bool) int {
	score := 0
	// Rule 1: runs of >= 5 identical modules in rows and cols
	for i := 0; i < qrV6Size; i++ {
		runR, runC := 1, 1
		for j := 1; j < qrV6Size; j++ {
			if g[i][j] == g[i][j-1] {
				runR++
				if runR == 5 {
					score += 3
				} else if runR > 5 {
					score++
				}
			} else {
				runR = 1
			}
			if g[j][i] == g[j-1][i] {
				runC++
				if runC == 5 {
					score += 3
				} else if runC > 5 {
					score++
				}
			} else {
				runC = 1
			}
		}
	}
	// Rule 2: 2x2 blocks of identical color
	for r := 0; r < qrV6Size-1; r++ {
		for c := 0; c < qrV6Size-1; c++ {
			v := g[r][c]
			if g[r][c+1] == v && g[r+1][c] == v && g[r+1][c+1] == v {
				score += 3
			}
		}
	}
	return score
}

// RenderQRSVG renders a Version 6-L QR code as a compact, crisp SVG document.
func RenderQRSVG(payload string) ([]byte, error) {
	grid, err := EncodeQRMatrixV6L([]byte(payload))
	if err != nil {
		return nil, err
	}
	dim := qrV6Size + 2*qrQuietZone
	var buf bytes.Buffer
	fmt.Fprintf(&buf, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="220" height="220" shape-rendering="crispEdges" role="img" aria-label="Authenticator QR code">`, dim, dim)
	fmt.Fprintf(&buf, `<rect width="%d" height="%d" fill="#ffffff"/>`, dim, dim)
	buf.WriteString(`<path fill="#0f172a" d="`)
	for r := 0; r < qrV6Size; r++ {
		for c := 0; c < qrV6Size; c++ {
			if grid[r][c] {
				fmt.Fprintf(&buf, "M%d %dh1v1h-1z", c+qrQuietZone, r+qrQuietZone)
			}
		}
	}
	buf.WriteString(`"/></svg>`)
	return buf.Bytes(), nil
}

// EncodeQRSVGDataURI encodes payload into a CSP-safe `data:image/svg+xml;base64,...` URI.
func EncodeQRSVGDataURI(payload string) (string, error) {
	svg, err := RenderQRSVG(payload)
	if err != nil {
		return "", err
	}
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(svg), nil
}
