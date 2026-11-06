package colors

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrInvalidColor is returned when a caller supplies an out-of-range color index,
// malformed hexadecimal color string, or corrupted Color value.
var ErrInvalidColor = errors.New("colors: invalid color value")

// ColorKind identifies the representation of a terminal Color value.
type ColorKind uint8

const (
	// ColorNone represents an unset color (inherits enclosing color or terminal default).
	ColorNone ColorKind = iota
	// ColorDefault explicitly restores the terminal's default foreground (SGR 39)
	// or default background (SGR 49), overriding any enclosing span color.
	ColorDefault
	// ColorBasic16 represents one of the 16 standard/bright 4-bit ANSI colors (indices 0..15).
	// Indices 0..7 emit SGR 30..37 (fg) / 40..47 (bg).
	// Indices 8..15 emit SGR 90..97 (fg) / 100..107 (bg) without setting SGR 1 (Bold).
	ColorBasic16
	// ColorANSI256 represents an 8-bit indexed 256-color palette entry (indices 0..255).
	// Emits SGR 38;5;n (fg) or 48;5;n (bg).
	ColorANSI256
	// ColorTrueColor represents a 24-bit RGB color (r, g, b in 0..255).
	// Emits SGR 38;2;r;g;b (fg) or 48;2;r;g;b (bg).
	ColorTrueColor
)

// String returns the human-readable name of the ColorKind.
func (k ColorKind) String() string {
	switch k {
	case ColorNone:
		return "none"
	case ColorDefault:
		return "default"
	case ColorBasic16:
		return "basic16"
	case ColorANSI256:
		return "ansi256"
	case ColorTrueColor:
		return "truecolor"
	default:
		return fmt.Sprintf("unknown(%d)", uint8(k))
	}
}

// ColorDepth specifies the maximum color palette depth supported by a destination.
type ColorDepth uint8

const (
	// DepthNone disables all color SGR sequences.
	DepthNone ColorDepth = iota
	// DepthBasic16 permits standard and bright 16-color SGR codes (30-37, 40-47, 90-97, 100-107).
	DepthBasic16
	// DepthANSI256 permits 8-bit 256-color SGR codes (38;5;n, 48;5;n) and 16-color codes.
	DepthANSI256
	// DepthTrueColor permits 24-bit RGB SGR codes (38;2;r;g;b, 48;2;r;g;b) and all lower depths.
	DepthTrueColor
)

// String returns the canonical name of the ColorDepth.
func (d ColorDepth) String() string {
	switch d {
	case DepthNone:
		return "none"
	case DepthBasic16:
		return "basic16"
	case DepthANSI256:
		return "ansi256"
	case DepthTrueColor:
		return "truecolor"
	default:
		return fmt.Sprintf("unknown(%d)", uint8(d))
	}
}

// Color is an immutable, comparable value representing a terminal color.
// The zero value is NoColor() (unset/inherit).
type Color struct {
	kind    ColorKind
	index   uint8
	r, g, b uint8
	invalid bool
}

// Standard 8 ANSI colors (SGR 30..37 foreground, 40..47 background) and
// Bright 8 ANSI colors (SGR 90..97 foreground, 100..107 background).
// Bright colors are distinct from Bold intensity (SGR 1).
var (
	Black   = Color{kind: ColorBasic16, index: 0}
	Red     = Color{kind: ColorBasic16, index: 1}
	Green   = Color{kind: ColorBasic16, index: 2}
	Yellow  = Color{kind: ColorBasic16, index: 3}
	Blue    = Color{kind: ColorBasic16, index: 4}
	Magenta = Color{kind: ColorBasic16, index: 5}
	Cyan    = Color{kind: ColorBasic16, index: 6}
	White   = Color{kind: ColorBasic16, index: 7}

	BrightBlack   = Color{kind: ColorBasic16, index: 8}
	Gray          = BrightBlack
	BrightRed     = Color{kind: ColorBasic16, index: 9}
	BrightGreen   = Color{kind: ColorBasic16, index: 10}
	BrightYellow  = Color{kind: ColorBasic16, index: 11}
	BrightBlue    = Color{kind: ColorBasic16, index: 12}
	BrightMagenta = Color{kind: ColorBasic16, index: 13}
	BrightCyan    = Color{kind: ColorBasic16, index: 14}
	BrightWhite   = Color{kind: ColorBasic16, index: 15}
)

// NoColor returns the zero-value Color, indicating no color override is set.
func NoColor() Color {
	return Color{}
}

// DefaultColor returns a Color that explicitly resets the foreground (SGR 39)
// or background (SGR 49) to the terminal's default color.
func DefaultColor() Color {
	return Color{kind: ColorDefault}
}

// Basic16 constructs a validated 16-color ANSI value for index in 0..15.
// Indices 0..7 are standard colors; indices 8..15 are bright variants.
func Basic16(index int) (Color, error) {
	if index < 0 || index > 15 {
		return Color{invalid: true}, fmt.Errorf("%w: basic16 index %d out of range [0, 15]", ErrInvalidColor, index)
	}
	return Color{kind: ColorBasic16, index: uint8(index)}, nil
}

// ANSI256 constructs a validated 256-color indexed value for index in 0..255.
func ANSI256(index int) (Color, error) {
	if index < 0 || index > 255 {
		return Color{invalid: true}, fmt.Errorf("%w: ansi256 index %d out of range [0, 255]", ErrInvalidColor, index)
	}
	return Color{kind: ColorANSI256, index: uint8(index)}, nil
}

// Index256 constructs a 256-color indexed value from a uint8 index (0..255).
func Index256(index uint8) Color {
	return Color{kind: ColorANSI256, index: index}
}

// RGB constructs a 24-bit TrueColor value from 8-bit red, green, and blue channels.
func RGB(r, g, b uint8) Color {
	return Color{kind: ColorTrueColor, r: r, g: g, b: b}
}

// RGBChecked constructs a validated 24-bit TrueColor value from integer channels in 0..255.
func RGBChecked(r, g, b int) (Color, error) {
	if r < 0 || r > 255 || g < 0 || g > 255 || b < 0 || b > 255 {
		return Color{invalid: true}, fmt.Errorf("%w: RGB(%d, %d, %d) channels must be in [0, 255]", ErrInvalidColor, r, g, b)
	}
	return Color{kind: ColorTrueColor, r: uint8(r), g: uint8(g), b: uint8(b)}, nil
}

// ParseHex parses a hexadecimal RGB string in "#RRGGBB", "RRGGBB", "#RGB", or "RGB"
// format into a 24-bit TrueColor value.
func ParseHex(hexStr string) (Color, error) {
	s := strings.TrimSpace(hexStr)
	s = strings.TrimPrefix(s, "#")
	switch len(s) {
	case 3:
		r, err1 := parseHexNibble(s[0])
		g, err2 := parseHexNibble(s[1])
		b, err3 := parseHexNibble(s[2])
		if err1 != nil || err2 != nil || err3 != nil {
			return Color{invalid: true}, fmt.Errorf("%w: invalid 3-digit hex color %q", ErrInvalidColor, hexStr)
		}
		return RGB(r*17, g*17, b*17), nil
	case 6:
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return Color{invalid: true}, fmt.Errorf("%w: invalid 6-digit hex color %q: %v", ErrInvalidColor, hexStr, err)
		}
		return RGB(uint8(v>>16), uint8((v>>8)&0xff), uint8(v&0xff)), nil
	default:
		return Color{invalid: true}, fmt.Errorf("%w: hex color %q must be 3 or 6 hex digits", ErrInvalidColor, hexStr)
	}
}

func parseHexNibble(b byte) (uint8, error) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', nil
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, nil
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, nil
	default:
		return 0, ErrInvalidColor
	}
}

// Kind returns the ColorKind of c.
func (c Color) Kind() ColorKind {
	return c.kind
}

// IsZero reports whether c is the unset NoColor() value.
func (c Color) IsZero() bool {
	return c.kind == ColorNone && !c.invalid
}

// Index returns the palette index for ColorBasic16 (0..15) or ColorANSI256 (0..255).
func (c Color) Index() uint8 {
	return c.index
}

// Channels returns the (r, g, b) channels of a ColorTrueColor, or the nominal xterm
// RGB approximation for ColorBasic16 and ColorANSI256.
func (c Color) Channels() (r, g, b uint8) {
	switch c.kind {
	case ColorTrueColor:
		return c.r, c.g, c.b
	case ColorANSI256:
		return ansi256ToRGB(c.index)
	case ColorBasic16:
		if c.index < 16 {
			rgb := basic16NominalPalette[c.index]
			return rgb[0], rgb[1], rgb[2]
		}
	}
	return 0, 0, 0
}

// Validate checks whether c is a well-formed Color value.
func (c Color) Validate() error {
	if c.invalid {
		return ErrInvalidColor
	}
	switch c.kind {
	case ColorNone, ColorDefault:
		if c.index != 0 || c.r != 0 || c.g != 0 || c.b != 0 {
			return fmt.Errorf("%w: non-zero fields on %s color", ErrInvalidColor, c.kind)
		}
		return nil
	case ColorBasic16:
		if c.index > 15 {
			return fmt.Errorf("%w: basic16 index %d out of range [0, 15]", ErrInvalidColor, c.index)
		}
		return nil
	case ColorANSI256, ColorTrueColor:
		return nil
	default:
		return fmt.Errorf("%w: unknown color kind %d", ErrInvalidColor, uint8(c.kind))
	}
}

// Downgrade maps c deterministically to the target ColorDepth.
//
// Palette assumptions:
//   - DepthTrueColor preserves all valid colors unchanged.
//   - DepthANSI256 preserves ColorDefault, ColorBasic16, and ColorANSI256, and maps
//     ColorTrueColor to the nearest entry in the xterm 6x6x6 color cube (16..231) or
//     24-step grayscale ramp (232..255) using integer redmean perceptual distance.
//   - DepthBasic16 preserves ColorDefault and ColorBasic16, and maps ColorTrueColor
//     and ColorANSI256 to the nearest of the 16 nominal xterm ANSI colors (0..15).
//     Because terminal emulators allow users to customize their 16-color theme,
//     downgrading to DepthBasic16 is a structural approximation and cannot guarantee
//     exact visual equivalence across custom user palettes.
//   - DepthNone maps all colors (including ColorDefault) to NoColor().
func (c Color) Downgrade(depth ColorDepth) Color {
	if c.Validate() != nil {
		return NoColor()
	}
	if c.kind == ColorNone {
		return NoColor()
	}
	if depth <= DepthNone {
		return NoColor()
	}
	if c.kind == ColorDefault {
		return c
	}
	if depth >= DepthTrueColor {
		return c
	}
	if depth == DepthANSI256 {
		if c.kind == ColorBasic16 || c.kind == ColorANSI256 {
			return c
		}
		return Color{kind: ColorANSI256, index: rgbToANSI256(c.r, c.g, c.b)}
	}
	// DepthBasic16
	if c.kind == ColorBasic16 {
		return c
	}
	if c.kind == ColorANSI256 && c.index < 16 {
		return Color{kind: ColorBasic16, index: c.index}
	}
	r, g, b := c.Channels()
	return Color{kind: ColorBasic16, index: rgbToBasic16(r, g, b)}
}

// Nominal xterm 16-color RGB coordinates used for deterministic downgrade.
var basic16NominalPalette = [16][3]uint8{
	0:  {0, 0, 0},       // Black
	1:  {205, 0, 0},     // Red
	2:  {0, 205, 0},     // Green
	3:  {205, 205, 0},   // Yellow
	4:  {0, 0, 238},     // Blue
	5:  {205, 0, 205},   // Magenta
	6:  {0, 205, 205},   // Cyan
	7:  {229, 229, 229}, // White
	8:  {127, 127, 127}, // BrightBlack (Gray)
	9:  {255, 0, 0},     // BrightRed
	10: {0, 255, 0},     // BrightGreen
	11: {255, 255, 0},   // BrightYellow
	12: {92, 92, 255},   // BrightBlue
	13: {255, 0, 255},   // BrightMagenta
	14: {0, 255, 255},   // BrightCyan
	15: {255, 255, 255}, // BrightWhite
}

var cube6Levels = [6]uint8{0, 95, 135, 175, 215, 255}

func ansi256ToRGB(idx uint8) (r, g, b uint8) {
	if idx < 16 {
		rgb := basic16NominalPalette[idx]
		return rgb[0], rgb[1], rgb[2]
	}
	if idx >= 232 {
		v := uint8(8 + int(idx-232)*10)
		return v, v, v
	}
	n := idx - 16
	ri := n / 36
	gi := (n % 36) / 6
	bi := n % 6
	return cube6Levels[ri], cube6Levels[gi], cube6Levels[bi]
}

func nearestCubeIndex(v uint8) int {
	bestIdx := 0
	bestDiff := absInt(int(v) - int(cube6Levels[0]))
	for i := 1; i < 6; i++ {
		d := absInt(int(v) - int(cube6Levels[i]))
		if d < bestDiff {
			bestDiff = d
			bestIdx = i
		}
	}
	return bestIdx
}

func rgbToANSI256(r, g, b uint8) uint8 {
	ri := nearestCubeIndex(r)
	gi := nearestCubeIndex(g)
	bi := nearestCubeIndex(b)
	cubeIdx := uint8(16 + 36*ri + 6*gi + bi)
	cr, cg, cb := cube6Levels[ri], cube6Levels[gi], cube6Levels[bi]
	bestDist := redmeanDistSq(r, g, b, cr, cg, cb)
	bestIdx := cubeIdx

	// Compare with nearest 24-step grayscale entry (232..255 -> 8, 18, ..., 238)
	avg := (int(r) + int(g) + int(b)) / 3
	grayStep := (avg - 8 + 5) / 10
	if grayStep < 0 {
		grayStep = 0
	} else if grayStep > 23 {
		grayStep = 23
	}
	gv := uint8(8 + grayStep*10)
	grayDist := redmeanDistSq(r, g, b, gv, gv, gv)
	if grayDist < bestDist {
		bestIdx = uint8(232 + grayStep)
	}
	return bestIdx
}

func rgbToBasic16(r, g, b uint8) uint8 {
	bestIdx := uint8(0)
	bestDist := int(^uint(0) >> 1)
	for i := 0; i < 16; i++ {
		p := basic16NominalPalette[i]
		d := redmeanDistSq(r, g, b, p[0], p[1], p[2])
		if d < bestDist {
			bestDist = d
			bestIdx = uint8(i)
		}
	}
	return bestIdx
}

// redmeanDistSq computes a human-perception-weighted RGB squared distance using integer math.
func redmeanDistSq(r1, g1, b1, r2, g2, b2 uint8) int {
	rmean := (int(r1) + int(r2)) / 2
	dr := int(r1) - int(r2)
	dg := int(g1) - int(g2)
	db := int(b1) - int(b2)
	return (((512 + rmean) * dr * dr) >> 8) + 4*dg*dg + (((767 - rmean) * db * db) >> 8)
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// appendSGRParams appends the SGR parameter digits for c (either foreground or background)
// to dst. Ifdst already ends with a parameter digit, a ';' separator is appended first.
func (c Color) appendSGRParams(dst []byte, background bool) []byte {
	switch c.kind {
	case ColorDefault:
		dst = appendSepIfNeeded(dst)
		if background {
			return strconv.AppendInt(dst, 49, 10)
		}
		return strconv.AppendInt(dst, 39, 10)
	case ColorBasic16:
		if c.index > 15 {
			return dst
		}
		dst = appendSepIfNeeded(dst)
		var code int
		if c.index < 8 {
			code = 30 + int(c.index)
			if background {
				code += 10
			}
		} else {
			code = 90 + int(c.index-8)
			if background {
				code += 10
			}
		}
		return strconv.AppendInt(dst, int64(code), 10)
	case ColorANSI256:
		dst = appendSepIfNeeded(dst)
		if background {
			dst = append(dst, "48;5;"...)
		} else {
			dst = append(dst, "38;5;"...)
		}
		return strconv.AppendInt(dst, int64(c.index), 10)
	case ColorTrueColor:
		dst = appendSepIfNeeded(dst)
		if background {
			dst = append(dst, "48;2;"...)
		} else {
			dst = append(dst, "38;2;"...)
		}
		dst = strconv.AppendInt(dst, int64(c.r), 10)
		dst = append(dst, ';')
		dst = strconv.AppendInt(dst, int64(c.g), 10)
		dst = append(dst, ';')
		return strconv.AppendInt(dst, int64(c.b), 10)
	default:
		return dst
	}
}

func appendSepIfNeeded(dst []byte) []byte {
	if len(dst) > 0 && dst[len(dst)-1] != '[' && dst[len(dst)-1] != ';' {
		return append(dst, ';')
	}
	return dst
}
