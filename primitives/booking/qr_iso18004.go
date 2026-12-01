package booking

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrQRPayloadTooLarge is returned when input exceeds ISO/IEC 18004 Version 10 capacity.
	ErrQRPayloadTooLarge = errors.New("booking: QR payload exceeds clean-room ISO/IEC 18004 Version 10 capacity")
	// ErrInvalidTicketToken is returned when a signed QR ticket or portal token fails HMAC verification.
	ErrInvalidTicketToken = errors.New("booking: invalid, tampered, or expired cryptographic token")
)

// QRECLevel selects the ISO/IEC 18004 Reed-Solomon Error Correction Level.
type QRECLevel int

const (
	QRECLevelL QRECLevel = iota // ~7% recovery
	QRECLevelM                  // ~15% recovery
)

type qrVersionSpec struct {
	version      int
	totalDataCW  int
	ecCWPerBlock int
	g1Blocks     int
	g1DataCW     int
	g2Blocks     int
	g2DataCW     int
	alignCenters []int
}

// ISO/IEC 18004 Table 9 & Annex E specifications for Versions 1..10 (Byte mode).
var qrSpecsLevelL = []qrVersionSpec{
	{1, 19, 7, 1, 19, 0, 0, nil},
	{2, 34, 10, 1, 34, 0, 0, []int{6, 18}},
	{3, 55, 15, 1, 55, 0, 0, []int{6, 22}},
	{4, 80, 20, 1, 80, 0, 0, []int{6, 26}},
	{5, 108, 26, 1, 108, 0, 0, []int{6, 30}},
	{6, 136, 18, 2, 68, 0, 0, []int{6, 34}},
	{7, 156, 20, 2, 78, 0, 0, []int{6, 22, 38}},
	{8, 194, 24, 2, 97, 0, 0, []int{6, 24, 42}},
	{9, 232, 30, 2, 116, 0, 0, []int{6, 26, 46}},
	{10, 274, 18, 2, 68, 2, 69, []int{6, 28, 50}},
}

var qrSpecsLevelM = []qrVersionSpec{
	{1, 16, 10, 1, 16, 0, 0, nil},
	{2, 28, 16, 1, 28, 0, 0, []int{6, 18}},
	{3, 44, 26, 1, 44, 0, 0, []int{6, 22}},
	{4, 64, 18, 2, 32, 0, 0, []int{6, 26}},
	{5, 86, 24, 2, 43, 0, 0, []int{6, 30}},
	{6, 108, 16, 4, 27, 0, 0, []int{6, 34}},
	{7, 124, 18, 4, 31, 0, 0, []int{6, 22, 38}},
	{8, 154, 22, 2, 38, 2, 39, []int{6, 24, 42}},
	{9, 182, 22, 3, 36, 2, 37, []int{6, 26, 46}},
	{10, 216, 26, 4, 43, 1, 44, []int{6, 28, 50}},
}

// QRMatrix holds a finalized dark/light ISO/IEC 18004 QR Code module grid.
type QRMatrix struct {
	Version int      `json:"version"`
	Size    int      `json:"size"`
	Mask    int      `json:"mask"`
	Modules [][]bool `json:"modules"`
}

// Galois Field GF(256) with ISO/IEC 18004 primitive polynomial x^8 + x^4 + x^3 + x^2 + 1 (0x11D).
func buildGF256Tables() (exp [512]byte, log [256]byte) {
	x := 1
	for i := 0; i < 255; i++ {
		exp[i] = byte(x)
		log[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		exp[i] = exp[i-255]
	}
	return exp, log
}

func gfMul(a, b byte, exp *[512]byte, log *[256]byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return exp[int(log[a])+int(log[b])]
}

func reedSolomonGenerator(degree int, exp *[512]byte, log *[256]byte) []byte {
	gen := []byte{1}
	for i := 0; i < degree; i++ {
		next := make([]byte, len(gen)+1)
		factor := exp[i]
		for j, coeff := range gen {
			next[j] ^= coeff
			next[j+1] ^= gfMul(coeff, factor, exp, log)
		}
		gen = next
	}
	return gen
}

func reedSolomonRemainder(data []byte, degree int, exp *[512]byte, log *[256]byte) []byte {
	gen := reedSolomonGenerator(degree, exp, log)
	rem := make([]byte, degree)
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[degree-1] = 0
		if factor != 0 {
			for j := 0; j < degree; j++ {
				rem[j] ^= gfMul(gen[j+1], factor, exp, log)
			}
		}
	}
	return rem
}

type bitBuffer struct {
	bits []bool
}

func (bb *bitBuffer) appendBits(val uint32, length int) {
	for i := length - 1; i >= 0; i-- {
		bb.bits = append(bb.bits, ((val>>i)&1) != 0)
	}
}

func (bb *bitBuffer) bytes() []byte {
	out := make([]byte, (len(bb.bits)+7)/8)
	for i, bit := range bb.bits {
		if bit {
			out[i/8] |= 1 << (7 - (i % 8))
		}
	}
	return out
}

// EncodeQRMatrix encodes payload into an ISO/IEC 18004 QRMatrix (automatic version 1..10 selection).
func EncodeQRMatrix(payload string, level QRECLevel) (QRMatrix, error) {
	rawBytes := []byte(payload)
	table := qrSpecsLevelM
	if level == QRECLevelL {
		table = qrSpecsLevelL
	}

	var chosen *qrVersionSpec
	for i := range table {
		sp := &table[i]
		charCountBits := 8
		if sp.version >= 10 {
			charCountBits = 16
		}
		neededBits := 4 + charCountBits + len(rawBytes)*8
		if neededBits <= sp.totalDataCW*8 {
			chosen = sp
			break
		}
	}
	if chosen == nil && level == QRECLevelM {
		// Fall back automatically to Level L for longer tokens up to 271 bytes
		return EncodeQRMatrix(payload, QRECLevelL)
	}
	if chosen == nil {
		return QRMatrix{}, ErrQRPayloadTooLarge
	}

	charCountBits := 8
	if chosen.version >= 10 {
		charCountBits = 16
	}
	var bb bitBuffer
	bb.appendBits(0b0100, 4) // Byte mode indicator
	bb.appendBits(uint32(len(rawBytes)), charCountBits)
	for _, b := range rawBytes {
		bb.appendBits(uint32(b), 8)
	}
	capacityBits := chosen.totalDataCW * 8
	term := min(4, capacityBits-len(bb.bits))
	bb.appendBits(0, term)
	for len(bb.bits)%8 != 0 {
		bb.bits = append(bb.bits, false)
	}
	padBytes := [2]byte{0xEC, 0x11}
	for padIdx := 0; len(bb.bits) < capacityBits; padIdx++ {
		bb.appendBits(uint32(padBytes[padIdx%2]), 8)
	}
	dataCW := bb.bytes()

	expTbl, logTbl := buildGF256Tables()
	totalBlocks := chosen.g1Blocks + chosen.g2Blocks
	dataBlocks := make([][]byte, 0, totalBlocks)
	ecBlocks := make([][]byte, 0, totalBlocks)
	cursor := 0
	for b := 0; b < chosen.g1Blocks; b++ {
		blk := dataCW[cursor : cursor+chosen.g1DataCW]
		cursor += chosen.g1DataCW
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, reedSolomonRemainder(blk, chosen.ecCWPerBlock, &expTbl, &logTbl))
	}
	for b := 0; b < chosen.g2Blocks; b++ {
		blk := dataCW[cursor : cursor+chosen.g2DataCW]
		cursor += chosen.g2DataCW
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, reedSolomonRemainder(blk, chosen.ecCWPerBlock, &expTbl, &logTbl))
	}

	// Interleave data codewords followed by EC codewords per ISO/IEC 18004 §8.6
	maxDataLen := chosen.g1DataCW
	if chosen.g2DataCW > maxDataLen {
		maxDataLen = chosen.g2DataCW
	}
	interleaved := make([]byte, 0, chosen.totalDataCW+totalBlocks*chosen.ecCWPerBlock)
	for col := 0; col < maxDataLen; col++ {
		for _, blk := range dataBlocks {
			if col < len(blk) {
				interleaved = append(interleaved, blk[col])
			}
		}
	}
	for col := 0; col < chosen.ecCWPerBlock; col++ {
		for _, eblk := range ecBlocks {
			interleaved = append(interleaved, eblk[col])
		}
	}

	size := 17 + 4*chosen.version
	baseGrid := make([][]bool, size)
	isFunc := make([][]bool, size)
	for r := 0; r < size; r++ {
		baseGrid[r] = make([]bool, size)
		isFunc[r] = make([]bool, size)
	}

	setFunc := func(r, c int, dark bool) {
		if r >= 0 && r < size && c >= 0 && c < size {
			baseGrid[r][c] = dark
			isFunc[r][c] = true
		}
	}

	drawFinder := func(topR, leftC int) {
		for dr := -1; dr <= 7; dr++ {
			for dc := -1; dc <= 7; dc++ {
				r, c := topR+dr, leftC+dc
				if r < 0 || r >= size || c < 0 || c >= size {
					continue
				}
				inOuter := dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6 && (dr == 0 || dr == 6 || dc == 0 || dc == 6)
				inCenter := dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4
				setFunc(r, c, inOuter || inCenter)
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(0, size-7)
	drawFinder(size-7, 0)

	// Timing patterns
	for i := 8; i < size-8; i++ {
		if !isFunc[6][i] {
			setFunc(6, i, i%2 == 0)
		}
		if !isFunc[i][6] {
			setFunc(i, 6, i%2 == 0)
		}
	}

	// Alignment patterns
	for _, cy := range chosen.alignCenters {
		for _, cx := range chosen.alignCenters {
			// Skip the 3 corners occupied by finder patterns
			if (cy == 6 && cx == 6) || (cy == 6 && cx == size-7) || (cy == size-7 && cx == 6) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					dark := dy == -2 || dy == 2 || dx == -2 || dx == 2 || (dy == 0 && dx == 0)
					setFunc(cy+dy, cx+dx, dark)
				}
			}
		}
	}

	// Dark module + reserve format & version info regions
	setFunc(4*chosen.version+9, 8, true)
	for i := 0; i <= 8; i++ {
		if i != 6 {
			isFunc[8][i] = true
			isFunc[i][8] = true
		}
	}
	for i := 0; i < 8; i++ {
		isFunc[8][size-1-i] = true
		isFunc[size-1-i][8] = true
	}
	if chosen.version >= 7 {
		vBits := computeQRVersionBits(chosen.version)
		bitIdx := 0
		for i := 0; i < 6; i++ {
			for j := 0; j < 3; j++ {
				dark := ((vBits >> bitIdx) & 1) != 0
				bitIdx++
				setFunc(size-11+j, i, dark)
				setFunc(i, size-11+j, dark)
			}
		}
	}

	// Place interleaved data + EC bits in 2-column upward/downward zig-zag (skipping vertical timing column 6)
	bitIdx := 0
	totalBits := len(interleaved) * 8
	upward := true
	for rightCol := size - 1; rightCol >= 1; rightCol -= 2 {
		if rightCol == 6 {
			rightCol = 5
		}
		for step := 0; step < size; step++ {
			r := step
			if upward {
				r = size - 1 - step
			}
			for dx := 0; dx < 2; dx++ {
				c := rightCol - dx
				if isFunc[r][c] {
					continue
				}
				dark := false
				if bitIdx < totalBits {
					b := interleaved[bitIdx/8]
					dark = ((b >> (7 - (bitIdx % 8))) & 1) != 0
					bitIdx++
				}
				baseGrid[r][c] = dark
			}
		}
		upward = !upward
	}

	// Evaluate all 8 ISO/IEC 18004 masks and pick the lowest penalty score
	bestMask := 0
	bestScore := int(^uint(0) >> 1)
	var bestModules [][]bool

	for mask := 0; mask < 8; mask++ {
		cand := make([][]bool, size)
		for r := 0; r < size; r++ {
			cand[r] = make([]bool, size)
			for c := 0; c < size; c++ {
				val := baseGrid[r][c]
				if !isFunc[r][c] && qrMaskCondition(mask, r, c) {
					val = !val
				}
				cand[r][c] = val
			}
		}
		writeQRFormatBits(cand, level, mask)
		score := computeQRPenalty(cand)
		if score < bestScore {
			bestScore = score
			bestMask = mask
			bestModules = cand
		}
	}

	return QRMatrix{
		Version: chosen.version,
		Size:    size,
		Mask:    bestMask,
		Modules: bestModules,
	}, nil
}

func qrMaskCondition(mask, r, c int) bool {
	switch mask {
	case 0:
		return (r+c)%2 == 0
	case 1:
		return r%2 == 0
	case 2:
		return c%3 == 0
	case 3:
		return (r+c)%3 == 0
	case 4:
		return (r/2+c/3)%2 == 0
	case 5:
		return (r*c)%2+(r*c)%3 == 0
	case 6:
		return ((r*c)%2+(r*c)%3)%2 == 0
	case 7:
		return ((r+c)%2+(r*c)%3)%2 == 0
	default:
		return false
	}
}

func computeQRFormatBits(level QRECLevel, mask int) uint32 {
	ecBits := 0b00 // Level M
	if level == QRECLevelL {
		ecBits = 0b01
	}
	data := uint32((ecBits << 3) | (mask & 0x07))
	rem := data << 10
	for i := 4; i >= 0; i-- {
		if (rem & (1 << (i + 10))) != 0 {
			rem ^= 0x537 << i
		}
	}
	return ((data << 10) | rem) ^ 0x5412
}

func computeQRVersionBits(version int) uint32 {
	rem := uint32(version) << 12
	for i := 5; i >= 0; i-- {
		if (rem & (1 << (i + 12))) != 0 {
			rem ^= 0x1F25 << i
		}
	}
	return (uint32(version) << 12) | rem
}

func writeQRFormatBits(grid [][]bool, level QRECLevel, mask int) {
	size := len(grid)
	bits := computeQRFormatBits(level, mask)
	bit := func(i int) bool { return ((bits >> i) & 1) != 0 }

	// Top-left copy
	for i := 0; i <= 5; i++ {
		grid[i][8] = bit(i)
	}
	grid[7][8] = bit(6)
	grid[8][8] = bit(7)
	grid[8][7] = bit(8)
	for i := 9; i < 15; i++ {
		grid[8][14-i] = bit(i)
	}

	// Top-right & bottom-left split copy
	for i := 0; i < 8; i++ {
		grid[8][size-1-i] = bit(i)
	}
	for i := 8; i < 15; i++ {
		grid[size-15+i][8] = bit(i)
	}
}

func computeQRPenalty(grid [][]bool) int {
	n := len(grid)
	score := 0

	// N1: 5+ consecutive same-color modules in row or column
	scoreLine := func(get func(int) bool) {
		runColor := get(0)
		runLen := 1
		for i := 1; i < n; i++ {
			c := get(i)
			if c == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					score += 3 + (runLen - 5)
				}
				runColor = c
				runLen = 1
			}
		}
		if runLen >= 5 {
			score += 3 + (runLen - 5)
		}
	}
	for r := 0; r < n; r++ {
		row := r
		scoreLine(func(c int) bool { return grid[row][c] })
	}
	for c := 0; c < n; c++ {
		col := c
		scoreLine(func(r int) bool { return grid[r][col] })
	}

	// N2: 2x2 blocks of identical color
	for r := 0; r < n-1; r++ {
		for c := 0; c < n-1; c++ {
			v := grid[r][c]
			if grid[r][c+1] == v && grid[r+1][c] == v && grid[r+1][c+1] == v {
				score += 3
			}
		}
	}

	// N4: Dark module balance from 50%
	darkCount := 0
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			if grid[r][c] {
				darkCount++
			}
		}
	}
	total := n * n
	pct := (darkCount * 100) / total
	diff5 := (pct - 50)
	if diff5 < 0 {
		diff5 = -diff5
	}
	score += (diff5 / 5) * 10
	return score
}

// RenderQRCodeSVG renders a crisp, zero-inline-style, accessible ISO/IEC 18004 SVG QR Code.
func RenderQRCodeSVG(payload string, pixelSize int, ariaLabel string) (string, error) {
	mat, err := EncodeQRMatrix(payload, QRECLevelM)
	if err != nil {
		return "", err
	}
	if pixelSize <= 0 {
		pixelSize = 192
	}
	const quiet = 4
	total := mat.Size + 2*quiet

	var path strings.Builder
	path.Grow(mat.Size * mat.Size * 8)
	for r := 0; r < mat.Size; r++ {
		for c := 0; c < mat.Size; c++ {
			if mat.Modules[r][c] {
				path.WriteByte('M')
				path.WriteString(strconv.Itoa(c + quiet))
				path.WriteByte(' ')
				path.WriteString(strconv.Itoa(r + quiet))
				path.WriteString("h1v1h-1z")
			}
		}
	}

	label := strings.TrimSpace(ariaLabel)
	if label == "" {
		label = "Booking verification QR code"
	}
	escapedLabel := strings.NewReplacer(`&`, `&amp;`, `"`, `&quot;`, `<`, `&lt;`, `>`, `&gt;`).Replace(label)

	var svg strings.Builder
	fmt.Fprintf(&svg, `<svg class="rg-qr-svg" xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" role="img" aria-label="%s" shape-rendering="crispEdges">`,
		pixelSize, pixelSize, total, total, escapedLabel)
	fmt.Fprintf(&svg, `<rect width="%d" height="%d" fill="#ffffff"/>`, total, total)
	fmt.Fprintf(&svg, `<path d="%s" fill="#111827"/>`, path.String())
	svg.WriteString(`</svg>`)
	return svg.String(), nil
}

// RenderQRCodePNG renders an ISO/IEC 18004 QR Code as lossless PNG bytes (suitable for PDF 1.7 embedding).
func RenderQRCodePNG(payload string, modulePixels int) ([]byte, error) {
	mat, err := EncodeQRMatrix(payload, QRECLevelM)
	if err != nil {
		return nil, err
	}
	if modulePixels <= 0 {
		modulePixels = 6
	}
	const quiet = 4
	totalModules := mat.Size + 2*quiet
	dim := totalModules * modulePixels

	img := image.NewPaletted(image.Rect(0, 0, dim, dim), color.Palette{
		color.RGBA{R: 255, G: 255, B: 255, A: 255},
		color.RGBA{R: 17, G: 24, B: 39, A: 255},
	})
	for r := 0; r < mat.Size; r++ {
		for c := 0; c < mat.Size; c++ {
			if !mat.Modules[r][c] {
				continue
			}
			y0 := (r + quiet) * modulePixels
			x0 := (c + quiet) * modulePixels
			for dy := 0; dy < modulePixels; dy++ {
				for dx := 0; dx < modulePixels; dx++ {
					img.SetColorIndex(x0+dx, y0+dy, 1)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ============================================================================
// Cryptographic HMAC-SHA256 Ticket, Customer Portal & Provider Portal Tokens
// ============================================================================

// SignedTokenClaims carries tamper-evident claims for QR tickets, customer magic links,
// waitlist priority claim holds, and scoped provider self-service links.
type SignedTokenClaims struct {
	Kind          string `json:"k"`             // "ticket" | "booking_portal" | "provider_portal" | "waitlist_claim"
	ID            string `json:"id"`            // TicketID, AppointmentID, ProviderID, or WaitlistID
	EventID       string `json:"eid,omitempty"` // EventID for event tickets
	OccurrenceKey string `json:"occ,omitempty"` // Specific occurrence key if recurring
	TenantID      string `json:"ten,omitempty"`
	HoldID        string `json:"hid,omitempty"` // Priority hold ID for waitlist claim tokens
	Nonce         string `json:"nce,omitempty"` // Cryptographic rotation nonce on transfer/reissue
	IssuedUnix    int64  `json:"iat"`
	ExpiresUnix   int64  `json:"exp,omitempty"`
}

// SignToken signs claims with HMAC-SHA256 using prefix "rg_bk1.".
func SignToken(secret []byte, claims SignedTokenClaims) (string, error) {
	if len(secret) == 0 {
		return "", errors.New("booking: non-empty signing secret required")
	}
	if claims.IssuedUnix == 0 {
		claims.IssuedUnix = time.Now().UTC().Unix()
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("rg_bk1."))
	mac.Write([]byte(payload))
	// Use 16-byte (128-bit) truncated HMAC tag so QR tokens fit compactly inside Version 4..6 QR matrices while maintaining 2^128 forgery resistance
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
	return "rg_bk1." + payload + "." + sig, nil
}

// VerifyToken verifies an HMAC-SHA256 token produced by SignToken against expectedKind (if non-empty) and clock now.
func VerifyToken(secret []byte, token, expectedKind string, now time.Time) (SignedTokenClaims, error) {
	if len(secret) == 0 {
		return SignedTokenClaims{}, ErrInvalidTicketToken
	}
	t := strings.TrimSpace(token)
	if !strings.HasPrefix(t, "rg_bk1.") {
		return SignedTokenClaims{}, ErrInvalidTicketToken
	}
	rest := strings.TrimPrefix(t, "rg_bk1.")
	parts := strings.Split(rest, ".")
	if len(parts) != 2 {
		return SignedTokenClaims{}, ErrInvalidTicketToken
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("rg_bk1."))
	mac.Write([]byte(parts[0]))
	wantTag := mac.Sum(nil)[:16]
	gotTag, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(gotTag, wantTag) {
		return SignedTokenClaims{}, ErrInvalidTicketToken
	}
	rawJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return SignedTokenClaims{}, ErrInvalidTicketToken
	}
	var claims SignedTokenClaims
	if err := json.Unmarshal(rawJSON, &claims); err != nil {
		return SignedTokenClaims{}, ErrInvalidTicketToken
	}
	if expectedKind != "" && claims.Kind != expectedKind {
		return SignedTokenClaims{}, ErrInvalidTicketToken
	}
	if claims.ExpiresUnix > 0 && now.UTC().Unix() > claims.ExpiresUnix {
		return SignedTokenClaims{}, ErrInvalidTicketToken
	}
	return claims, nil
}
