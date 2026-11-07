package image

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
)

var (
	// ErrImageTooLarge is returned when an image exceeds MaxDimension or MaxPixels.
	ErrImageTooLarge = errors.New("image: dimensions exceed decompression-bomb safety limits")
	// ErrInvalidImage is returned when an input stream is not a valid image or JPEG.
	ErrInvalidImage = errors.New("image: invalid or corrupted image stream")
	// ErrInvalidDimensions is returned when target resize/crop dimensions are non-positive.
	ErrInvalidDimensions = errors.New("image: target width and height must be positive")
)

// ResampleFilter specifies the interpolation kernel for image resizing.
type ResampleFilter string

const (
	FilterNearest  ResampleFilter = "nearest"
	FilterBilinear ResampleFilter = "bilinear"
	FilterLanczos3 ResampleFilter = "lanczos3"
)

// ProcessorOptions configures safety bounds and encoding defaults for a Processor.
type ProcessorOptions struct {
	MaxDimension       int   `json:"max_dimension"`
	MaxPixels          int64 `json:"max_pixels"`
	DefaultJPEGQuality int   `json:"default_jpeg_quality"`
}

// Processor executes bounded image decoding, transformations, and metadata stripping.
type Processor struct {
	opts ProcessorOptions
}

// NewProcessor creates a new Processor with safe defaults (8192px max dimension, 32MP max pixels).
func NewProcessor(opts ProcessorOptions) *Processor {
	if opts.MaxDimension <= 0 {
		opts.MaxDimension = 8192
	}
	if opts.MaxPixels <= 0 {
		opts.MaxPixels = 33_554_432 // 32 megapixels
	}
	if opts.DefaultJPEGQuality <= 0 || opts.DefaultJPEGQuality > 100 {
		opts.DefaultJPEGQuality = 85
	}
	return &Processor{opts: opts}
}

// Options returns a copy of the Processor's active configuration.
func (p *Processor) Options() ProcessorOptions {
	return p.opts
}

// Decode safely inspects image header dimensions before decoding the full pixel buffer.
func (p *Processor) Decode(r io.Reader) (image.Image, string, error) {
	data, err := io.ReadAll(io.LimitReader(r, 64<<20))
	if err != nil {
		return nil, "", err
	}
	return p.DecodeBytes(data)
}

// DecodeBytes safely inspects image header dimensions from a byte slice before decoding.
func (p *Processor) DecodeBytes(data []byte) (image.Image, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", ErrInvalidImage
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > p.opts.MaxDimension || cfg.Height > p.opts.MaxDimension ||
		int64(cfg.Width)*int64(cfg.Height) > p.opts.MaxPixels {
		return nil, format, ErrImageTooLarge
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", ErrInvalidImage
	}
	return img, format, nil
}

func toNRGBA(src image.Image) *image.NRGBA {
	if nrgba, ok := src.(*image.NRGBA); ok && nrgba.Bounds().Min.X == 0 && nrgba.Bounds().Min.Y == 0 {
		return nrgba
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func sinc(x float64) float64 {
	if math.Abs(x) < 1e-9 {
		return 1.0
	}
	px := math.Pi * x
	return math.Sin(px) / px
}

func lanczos3Kernel(x float64) float64 {
	ax := math.Abs(x)
	if ax >= 3.0 {
		return 0.0
	}
	return sinc(x) * sinc(x/3.0)
}

// Resize resamples src to exact width x height using the specified ResampleFilter.
func Resize(src image.Image, width, height int, filter ResampleFilter) (*image.NRGBA, error) {
	if src == nil || width <= 0 || height <= 0 {
		return nil, ErrInvalidDimensions
	}
	in := toNRGBA(src)
	srcW := in.Bounds().Dx()
	srcH := in.Bounds().Dy()
	if srcW == 0 || srcH == 0 {
		return nil, ErrInvalidDimensions
	}

	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	scaleX := float64(srcW) / float64(width)
	scaleY := float64(srcH) / float64(height)

	switch filter {
	case FilterNearest:
		for y := 0; y < height; y++ {
			sy := int((float64(y)+0.5)*scaleY)
			if sy >= srcH {
				sy = srcH - 1
			}
			for x := 0; x < width; x++ {
				sx := int((float64(x)+0.5)*scaleX)
				if sx >= srcW {
					sx = srcW - 1
				}
				dst.SetNRGBA(x, y, in.NRGBAAt(sx, sy))
			}
		}

	case FilterBilinear:
		for y := 0; y < height; y++ {
			fy := (float64(y)+0.5)*scaleY - 0.5
			y0 := int(math.Floor(fy))
			wy := fy - float64(y0)
			y1 := y0 + 1
			if y0 < 0 {
				y0, wy = 0, 0
			}
			if y1 >= srcH {
				y1 = srcH - 1
			}
			for x := 0; x < width; x++ {
				fx := (float64(x)+0.5)*scaleX - 0.5
				x0 := int(math.Floor(fx))
				wx := fx - float64(x0)
				x1 := x0 + 1
				if x0 < 0 {
					x0, wx = 0, 0
				}
				if x1 >= srcW {
					x1 = srcW - 1
				}
				c00 := in.NRGBAAt(x0, y0)
				c10 := in.NRGBAAt(x1, y0)
				c01 := in.NRGBAAt(x0, y1)
				c11 := in.NRGBAAt(x1, y1)

				interp := func(v00, v10, v01, v11 uint8) uint8 {
					top := (1-wx)*float64(v00) + wx*float64(v10)
					bot := (1-wx)*float64(v01) + wx*float64(v11)
					return clampByte((1-wy)*top + wy*bot)
				}
				dst.SetNRGBA(x, y, color.NRGBA{
					R: interp(c00.R, c10.R, c01.R, c11.R),
					G: interp(c00.G, c10.G, c01.G, c11.G),
					B: interp(c00.B, c10.B, c01.B, c11.B),
					A: interp(c00.A, c10.A, c01.A, c11.A),
				})
			}
		}

	default: // FilterLanczos3
		// Two-pass separable Lanczos-3 resampling (horizontal then vertical)
		tmp := image.NewNRGBA(image.Rect(0, 0, width, srcH))
		filterScaleX := math.Max(1.0, scaleX)
		supportX := 3.0 * filterScaleX

		for y := 0; y < srcH; y++ {
			for x := 0; x < width; x++ {
				center := (float64(x)+0.5)*scaleX - 0.5
				left := int(math.Floor(center - supportX))
				right := int(math.Ceil(center + supportX))
				var rSum, gSum, bSum, aSum, wSum float64
				for sx := left; sx <= right; sx++ {
					clampedX := sx
					if clampedX < 0 {
						clampedX = 0
					} else if clampedX >= srcW {
						clampedX = srcW - 1
					}
					w := lanczos3Kernel((float64(sx) - center) / filterScaleX)
					if w == 0 {
						continue
					}
					c := in.NRGBAAt(clampedX, y)
					rSum += float64(c.R) * w
					gSum += float64(c.G) * w
					bSum += float64(c.B) * w
					aSum += float64(c.A) * w
					wSum += w
				}
				if wSum == 0 {
					wSum = 1
				}
				tmp.SetNRGBA(x, y, color.NRGBA{
					R: clampByte(rSum / wSum),
					G: clampByte(gSum / wSum),
					B: clampByte(bSum / wSum),
					A: clampByte(aSum / wSum),
				})
			}
		}

		filterScaleY := math.Max(1.0, scaleY)
		supportY := 3.0 * filterScaleY
		for y := 0; y < height; y++ {
			center := (float64(y)+0.5)*scaleY - 0.5
			top := int(math.Floor(center - supportY))
			bottom := int(math.Ceil(center + supportY))
			for x := 0; x < width; x++ {
				var rSum, gSum, bSum, aSum, wSum float64
				for sy := top; sy <= bottom; sy++ {
					clampedY := sy
					if clampedY < 0 {
						clampedY = 0
					} else if clampedY >= srcH {
						clampedY = srcH - 1
					}
					w := lanczos3Kernel((float64(sy) - center) / filterScaleY)
					if w == 0 {
						continue
					}
					c := tmp.NRGBAAt(x, clampedY)
					rSum += float64(c.R) * w
					gSum += float64(c.G) * w
					bSum += float64(c.B) * w
					aSum += float64(c.A) * w
					wSum += w
				}
				if wSum == 0 {
					wSum = 1
				}
				dst.SetNRGBA(x, y, color.NRGBA{
					R: clampByte(rSum / wSum),
					G: clampByte(gSum / wSum),
					B: clampByte(bSum / wSum),
					A: clampByte(aSum / wSum),
				})
			}
		}
	}

	return dst, nil
}

// Fit scales src proportionally so it fits within maxW x maxH while preserving aspect ratio.
func Fit(src image.Image, maxW, maxH int, filter ResampleFilter) (*image.NRGBA, error) {
	if src == nil || maxW <= 0 || maxH <= 0 {
		return nil, ErrInvalidDimensions
	}
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, ErrInvalidDimensions
	}
	ratio := math.Min(float64(maxW)/float64(srcW), float64(maxH)/float64(srcH))
	targetW := int(math.Max(1.0, math.Round(float64(srcW)*ratio)))
	targetH := int(math.Max(1.0, math.Round(float64(srcH)*ratio)))
	return Resize(src, targetW, targetH, filter)
}

// CropCenter extracts a centered width x height region from src.
func CropCenter(src image.Image, width, height int) (*image.NRGBA, error) {
	if src == nil || width <= 0 || height <= 0 {
		return nil, ErrInvalidDimensions
	}
	in := toNRGBA(src)
	srcW := in.Bounds().Dx()
	srcH := in.Bounds().Dy()
	if width > srcW {
		width = srcW
	}
	if height > srcH {
		height = srcH
	}
	startX := (srcW - width) / 2
	startY := (srcH - height) / 2
	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.Draw(dst, dst.Bounds(), in, image.Point{X: startX, Y: startY}, draw.Src)
	return dst, nil
}

// Grayscale converts src to luminance-preserving grayscale (ITU-R BT.709 coefficients).
func Grayscale(src image.Image) *image.NRGBA {
	in := toNRGBA(src)
	b := in.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			c := in.NRGBAAt(x, y)
			lum := clampByte(0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B))
			dst.SetNRGBA(x, y, color.NRGBA{R: lum, G: lum, B: lum, A: c.A})
		}
	}
	return dst
}

// AdjustBrightnessContrast adjusts pixel brightness (-100..+100) and contrast (-100..+100).
func AdjustBrightnessContrast(src image.Image, brightness, contrast float64) *image.NRGBA {
	in := toNRGBA(src)
	b := in.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	bOffset := (brightness / 100.0) * 255.0
	cFactor := math.Pow((contrast+100.0)/100.0, 2)
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			c := in.NRGBAAt(x, y)
			adj := func(v uint8) uint8 {
				f := ((float64(v)/255.0-0.5)*cFactor+0.5)*255.0 + bOffset
				return clampByte(f)
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: adj(c.R),
				G: adj(c.G),
				B: adj(c.B),
				A: c.A,
			})
		}
	}
	return dst
}

// ReadEXIFOrientation inspects a JPEG byte stream for an APP1 Exif IFD0 Orientation tag (0x0112).
// Returns 1 (normal) when no EXIF orientation tag is present.
func ReadEXIFOrientation(jpegData []byte) int {
	if len(jpegData) < 4 || jpegData[0] != 0xFF || jpegData[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(jpegData) {
		if jpegData[i] != 0xFF {
			return 1
		}
		marker := jpegData[i+1]
		if marker == 0xFF {
			i++
			continue
		}
		if marker == 0xDA || marker == 0xD9 { // SOS or EOI
			break
		}
		segLen := int(binary.BigEndian.Uint16(jpegData[i+2 : i+4]))
		if segLen < 2 || i+2+segLen > len(jpegData) {
			return 1
		}
		if marker == 0xE1 && segLen >= 16 {
			payload := jpegData[i+4 : i+2+segLen]
			if bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
				tiff := payload[6:]
				if len(tiff) >= 14 {
					var bo binary.ByteOrder
					if tiff[0] == 'I' && tiff[1] == 'I' {
						bo = binary.LittleEndian
					} else if tiff[0] == 'M' && tiff[1] == 'M' {
						bo = binary.BigEndian
					}
					if bo != nil && bo.Uint16(tiff[2:4]) == 0x002A {
						ifdOffset := int(bo.Uint32(tiff[4:8]))
						if ifdOffset >= 8 && ifdOffset+2 <= len(tiff) {
							numEntries := int(bo.Uint16(tiff[ifdOffset : ifdOffset+2]))
							pos := ifdOffset + 2
							for e := 0; e < numEntries && pos+12 <= len(tiff); e++ {
								tag := bo.Uint16(tiff[pos : pos+2])
								if tag == 0x0112 {
									val := int(bo.Uint16(tiff[pos+8 : pos+10]))
									if val >= 1 && val <= 8 {
										return val
									}
								}
								pos += 12
							}
						}
					}
				}
			}
		}
		i += 2 + segLen
	}
	return 1
}

// StripJPEGMetadata removes privacy-sensitive APP1..APP15 (EXIF/GPS/XMP) and COM segments from a JPEG byte slice.
func StripJPEGMetadata(jpegData []byte) ([]byte, error) {
	if len(jpegData) < 4 || jpegData[0] != 0xFF || jpegData[1] != 0xD8 {
		return nil, ErrInvalidImage
	}
	var out bytes.Buffer
	out.Grow(len(jpegData))
	out.WriteByte(0xFF)
	out.WriteByte(0xD8)

	i := 2
	for i < len(jpegData) {
		if jpegData[i] != 0xFF {
			return nil, ErrInvalidImage
		}
		for i < len(jpegData) && jpegData[i] == 0xFF {
			i++
		}
		if i >= len(jpegData) {
			break
		}
		marker := jpegData[i]
		i++

		// Standalone markers without length
		if marker == 0xD8 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01 {
			out.WriteByte(0xFF)
			out.WriteByte(marker)
			continue
		}
		if marker == 0xD9 { // EOI
			out.WriteByte(0xFF)
			out.WriteByte(0xD9)
			break
		}
		if i+2 > len(jpegData) {
			return nil, ErrInvalidImage
		}
		segLen := int(binary.BigEndian.Uint16(jpegData[i : i+2]))
		if segLen < 2 || i+segLen > len(jpegData) {
			return nil, ErrInvalidImage
		}

		// Strip APP1..APP15 (0xE1..0xEF) and COM (0xFE)
		isPrivateMeta := (marker >= 0xE1 && marker <= 0xEF) || marker == 0xFE
		if !isPrivateMeta {
			out.WriteByte(0xFF)
			out.WriteByte(marker)
			out.Write(jpegData[i : i+segLen])
		}
		i += segLen

		// Start of Scan (0xDA): copy entropy-coded scan data until end of file
		if marker == 0xDA {
			out.Write(jpegData[i:])
			break
		}
	}
	return out.Bytes(), nil
}

// GenerateLQIPDataURI creates a compact 16px-wide PNG data URI for low-quality image placeholders.
func GenerateLQIPDataURI(src image.Image) (string, error) {
	thumb, err := Fit(src, 16, 16, FilterBilinear)
	if err != nil {
		return "", err
	}
	pngBytes, err := EncodePNG(thumb)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("data:image/png;base64,%s", base64.StdEncoding.EncodeToString(pngBytes)), nil
}

// EncodePNG encodes img as a standard PNG byte slice.
func EncodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// EncodeJPEG encodes img as a baseline JPEG with the given quality (1..100).
func EncodeJPEG(img image.Image, quality int) ([]byte, error) {
	if quality <= 0 || quality > 100 {
		quality = 85
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// EncodeGIF encodes img as a paletted GIF with up to numColors (1..256).
func EncodeGIF(img image.Image, numColors int) ([]byte, error) {
	if numColors <= 0 || numColors > 256 {
		numColors = 256
	}
	b := img.Bounds()
	pal := palette.Plan9[:numColors]
	palImg := image.NewPaletted(b, pal)
	draw.FloydSteinberg.Draw(palImg, b, img, b.Min)
	var buf bytes.Buffer
	if err := gif.Encode(&buf, palImg, &gif.Options{NumColors: numColors}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
