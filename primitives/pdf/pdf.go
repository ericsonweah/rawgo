package pdf

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"strings"
)

var (
	// ErrInvalidPDF is returned when InspectPDF encounters a malformed PDF file.
	ErrInvalidPDF = errors.New("pdf: invalid or truncated PDF 1.7 document")
	// ErrInvalidImage is returned when an embedded image cannot be decoded.
	ErrInvalidImage = errors.New("pdf: invalid image bytes or oversized dimensions")
)

// PageSize defines PDF page dimensions in points (1/72 inch).
type PageSize struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

var (
	PageA4     = PageSize{Width: 595.28, Height: 841.89}
	PageLetter = PageSize{Width: 612.0, Height: 792.0}
)

// Options configures a PDF Document.
type Options struct {
	Title           string   `json:"title"`
	Author          string   `json:"author"`
	Subject         string   `json:"subject"`
	HeaderText      string   `json:"header_text"`
	FooterText      string   `json:"footer_text"`
	PageSize        PageSize `json:"page_size"`
	Margin          float64  `json:"margin"`
	CompressStreams bool     `json:"compress_streams"`
}

type embeddedImage struct {
	Name   string
	Width  int
	Height int
	RGBZ   []byte
}

type pageBuffer struct {
	ops    bytes.Buffer
	images []string
}

// Document builds a multi-page PDF 1.7 file.
type Document struct {
	opts    Options
	pages   []*pageBuffer
	images  []embeddedImage
	cursorY float64
}

// Result contains the rendered PDF 1.7 bytes and verification metadata.
type Result struct {
	Bytes     []byte `json:"-"`
	PageCount int    `json:"page_count"`
	ByteSize  int    `json:"byte_size"`
	SHA256    string `json:"sha256"`
}

// NewDocument creates a new PDF 1.7 Document with sensible defaults.
func NewDocument(opts Options) *Document {
	if opts.PageSize.Width <= 0 || opts.PageSize.Height <= 0 {
		opts.PageSize = PageA4
	}
	if opts.Margin <= 0 {
		opts.Margin = 48.0
	}
	d := &Document{
		opts: opts,
	}
	d.AddPage()
	return d
}

// AddPage starts a new page in the PDF document.
func (d *Document) AddPage() {
	p := &pageBuffer{}
	d.pages = append(d.pages, p)
	d.cursorY = d.opts.PageSize.Height - d.opts.Margin - 20.0
}

func (d *Document) currentPage() *pageBuffer {
	if len(d.pages) == 0 {
		d.AddPage()
	}
	return d.pages[len(d.pages)-1]
}

func (d *Document) ensureVerticalSpace(needed float64) {
	minY := d.opts.Margin + 28.0
	if d.cursorY-needed < minY {
		d.AddPage()
	}
}

// EscapePDFText escapes characters for a PDF literal string `(...)`.
func EscapePDFText(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '(':
			b.WriteString(`\(`)
		case ')':
			b.WriteString(`\)`)
		case '\r', '\n', '\t':
			b.WriteByte(' ')
		default:
			if r >= 32 && r <= 126 {
				b.WriteByte(byte(r))
			} else if r >= 160 && r <= 255 {
				// WinAnsi / Latin-1 octal escape
				fmt.Fprintf(&b, "\\%03o", int(r))
			} else {
				b.WriteByte('?')
			}
		}
	}
	return b.String()
}

func wrapLines(text string, maxChars int) []string {
	if maxChars <= 10 {
		maxChars = 40
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	curr := words[0]
	for _, w := range words[1:] {
		if len(curr)+1+len(w) <= maxChars {
			curr += " " + w
		} else {
			lines = append(lines, curr)
			curr = w
		}
	}
	lines = append(lines, curr)
	return lines
}

// AddHeading writes a bold section heading to the document.
func (d *Document) AddHeading(text string, level int) {
	fontSize := 18.0
	switch level {
	case 2:
		fontSize = 14.0
	case 3:
		fontSize = 12.0
	}
	lineHeight := fontSize * 1.4
	d.ensureVerticalSpace(lineHeight + 6)
	p := d.currentPage()
	fmt.Fprintf(&p.ops, "BT /F2 %.2f Tf 0.10 0.14 0.22 rg %.2f %.2f Td (%s) Tj ET\n",
		fontSize, d.opts.Margin, d.cursorY, EscapePDFText(text))
	d.cursorY -= lineHeight + 4
}

// AddParagraph word-wraps and writes a body paragraph to the document.
func (d *Document) AddParagraph(text string) {
	const fontSize = 10.5
	const lineHeight = 14.5
	usableWidth := d.opts.PageSize.Width - 2*d.opts.Margin
	maxChars := int(usableWidth / (fontSize * 0.52))
	for _, rawLine := range strings.Split(text, "\n") {
		for _, line := range wrapLines(rawLine, maxChars) {
			d.ensureVerticalSpace(lineHeight)
			p := d.currentPage()
			fmt.Fprintf(&p.ops, "BT /F1 %.2f Tf 0.15 0.18 0.24 rg %.2f %.2f Td (%s) Tj ET\n",
				fontSize, d.opts.Margin, d.cursorY, EscapePDFText(line))
			d.cursorY -= lineHeight
		}
	}
	d.cursorY -= 6
}

// AddHorizontalRule draws a subtle horizontal divider rule across the content width.
func (d *Document) AddHorizontalRule() {
	d.ensureVerticalSpace(12)
	p := d.currentPage()
	x1 := d.opts.Margin
	x2 := d.opts.PageSize.Width - d.opts.Margin
	y := d.cursorY
	fmt.Fprintf(&p.ops, "0.82 0.85 0.90 RG 0.75 w %.2f %.2f m %.2f %.2f l S\n", x1, y, x2, y)
	d.cursorY -= 10
}

// AddTable renders a bordered, header-shaded data table with automatic page breaks.
func (d *Document) AddTable(headers []string, rows [][]string) {
	if len(headers) == 0 {
		return
	}
	usableWidth := d.opts.PageSize.Width - 2*d.opts.Margin
	colWidth := usableWidth / float64(len(headers))
	const rowHeight = 20.0

	drawRow := func(cells []string, isHeader bool) {
		d.ensureVerticalSpace(rowHeight + 4)
		p := d.currentPage()
		topY := d.cursorY
		bottomY := topY - rowHeight
		if isHeader {
			fmt.Fprintf(&p.ops, "0.92 0.95 0.99 rg %.2f %.2f %.2f %.2f re f\n",
				d.opts.Margin, bottomY, usableWidth, rowHeight)
		}
		fmt.Fprintf(&p.ops, "0.75 0.80 0.86 RG 0.5 w %.2f %.2f %.2f %.2f re S\n",
			d.opts.Margin, bottomY, usableWidth, rowHeight)

		fontRef := "/F1"
		if isHeader {
			fontRef = "/F2"
		}
		maxCellChars := int(colWidth / 5.5)
		if maxCellChars < 4 {
			maxCellChars = 4
		}
		for cIdx, cell := range cells {
			if cIdx >= len(headers) {
				break
			}
			x := d.opts.Margin + float64(cIdx)*colWidth + 6.0
			trimmed := strings.TrimSpace(cell)
			if len(trimmed) > maxCellChars {
				trimmed = trimmed[:maxCellChars-1] + "."
			}
			fmt.Fprintf(&p.ops, "BT %s 9.5 Tf 0.12 0.15 0.20 rg %.2f %.2f Td (%s) Tj ET\n",
				fontRef, x, bottomY+6.0, EscapePDFText(trimmed))
		}
		d.cursorY -= rowHeight
	}

	drawRow(headers, true)
	for _, r := range rows {
		drawRow(r, false)
	}
	d.cursorY -= 8
}

// AddImageBytes decodes a PNG or JPEG image and embeds it as a `/FlateDecode` RGB `/XObject` `/Image`.
func (d *Document) AddImageBytes(imgBytes []byte, displayW, displayH float64) error {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(imgBytes))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 4096 || cfg.Height > 4096 {
		return ErrInvalidImage
	}
	img, _, err := image.Decode(bytes.NewReader(imgBytes))
	if err != nil {
		return ErrInvalidImage
	}
	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()
	rawRGB := make([]byte, 0, w*h*3)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			// Composite over white if semi-transparent
			if a == 0 {
				rawRGB = append(rawRGB, 255, 255, 255)
			} else {
				rawRGB = append(rawRGB, byte(r>>8), byte(g>>8), byte(b>>8))
			}
		}
	}
	var zBuf bytes.Buffer
	zw := zlib.NewWriter(&zBuf)
	_, _ = zw.Write(rawRGB)
	_ = zw.Close()

	imgName := fmt.Sprintf("Im%d", len(d.images)+1)
	d.images = append(d.images, embeddedImage{
		Name:   imgName,
		Width:  w,
		Height: h,
		RGBZ:   zBuf.Bytes(),
	})

	if displayW <= 0 {
		displayW = 120
	}
	if displayH <= 0 {
		displayH = displayW * float64(h) / float64(w)
	}
	d.ensureVerticalSpace(displayH + 8)
	p := d.currentPage()
	p.images = append(p.images, imgName)
	bottomY := d.cursorY - displayH
	fmt.Fprintf(&p.ops, "q %.2f 0 0 %.2f %.2f %.2f cm /%s Do Q\n",
		displayW, displayH, d.opts.Margin, bottomY, imgName)
	d.cursorY = bottomY - 8
	return nil
}

// Render compiles the complete PDF 1.7 document, cross-reference table, and SHA-256 digest.
func (d *Document) Render() (Result, error) {
	if len(d.pages) == 0 {
		d.AddPage()
	}

	// Object numbering layout:
	// 1: Catalog
	// 2: Pages
	// 3: Font F1 (Helvetica)
	// 4: Font F2 (Helvetica-Bold)
	// 5: Font F3 (Courier)
	// 6: Info dictionary
	// 7 .. 6+len(images): XObject images
	// Then for each page i: contentObj, pageObj
	nextObj := 7
	imgObjIDs := make(map[string]int, len(d.images))
	for _, im := range d.images {
		imgObjIDs[im.Name] = nextObj
		nextObj++
	}
	pageContentIDs := make([]int, len(d.pages))
	pageObjIDs := make([]int, len(d.pages))
	for i := range d.pages {
		pageContentIDs[i] = nextObj
		nextObj++
		pageObjIDs[i] = nextObj
		nextObj++
	}
	totalObjs := nextObj - 1
	offsets := make([]int, totalObjs+1)

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")

	writeObj := func(id int, body []byte) {
		offsets[id] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n", id)
		buf.Write(body)
		if len(body) == 0 || body[len(body)-1] != '\n' {
			buf.WriteByte('\n')
		}
		buf.WriteString("endobj\n")
	}

	// 1: Catalog
	writeObj(1, []byte("<< /Type /Catalog /Pages 2 0 R >>"))

	// 2: Pages
	var kids strings.Builder
	kids.WriteByte('[')
	for i, pid := range pageObjIDs {
		if i > 0 {
			kids.WriteByte(' ')
		}
		fmt.Fprintf(&kids, "%d 0 R", pid)
	}
	kids.WriteByte(']')
	writeObj(2, []byte(fmt.Sprintf("<< /Type /Pages /Kids %s /Count %d >>", kids.String(), len(d.pages))))

	// 3, 4, 5: Standard Type1 Fonts
	writeObj(3, []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"))
	writeObj(4, []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>"))
	writeObj(5, []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /WinAnsiEncoding >>"))

	// 6: Info dictionary
	infoStr := fmt.Sprintf("<< /Title (%s) /Author (%s) /Subject (%s) /Producer (RawGo PDF 1.7 Engine) >>",
		EscapePDFText(d.opts.Title), EscapePDFText(d.opts.Author), EscapePDFText(d.opts.Subject))
	writeObj(6, []byte(infoStr))

	// XObject images
	for _, im := range d.images {
		objID := imgObjIDs[im.Name]
		var ib bytes.Buffer
		fmt.Fprintf(&ib, "<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n",
			im.Width, im.Height, len(im.RGBZ))
		ib.Write(im.RGBZ)
		ib.WriteString("\nendstream")
		writeObj(objID, ib.Bytes())
	}

	// Pages & Content streams
	totalPages := len(d.pages)
	for i, p := range d.pages {
		var fullStream bytes.Buffer
		if d.opts.HeaderText != "" {
			fmt.Fprintf(&fullStream, "BT /F1 8.5 Tf 0.45 0.48 0.54 rg %.2f %.2f Td (%s) Tj ET\n",
				d.opts.Margin, d.opts.PageSize.Height-d.opts.Margin+4.0, EscapePDFText(d.opts.HeaderText))
		}
		fullStream.Write(p.ops.Bytes())
		footer := fmt.Sprintf("Page %d of %d", i+1, totalPages)
		if d.opts.FooterText != "" {
			footer = d.opts.FooterText + "  |  " + footer
		}
		fmt.Fprintf(&fullStream, "BT /F1 8.5 Tf 0.45 0.48 0.54 rg %.2f %.2f Td (%s) Tj ET\n",
			d.opts.Margin, d.opts.Margin-18.0, EscapePDFText(footer))

		streamBytes := fullStream.Bytes()
		filterDict := ""
		if d.opts.CompressStreams {
			var zBuf bytes.Buffer
			zw := zlib.NewWriter(&zBuf)
			_, _ = zw.Write(streamBytes)
			_ = zw.Close()
			streamBytes = zBuf.Bytes()
			filterDict = " /Filter /FlateDecode"
		}

		var cb bytes.Buffer
		fmt.Fprintf(&cb, "<< /Length %d%s >>\nstream\n", len(streamBytes), filterDict)
		cb.Write(streamBytes)
		cb.WriteString("\nendstream")
		writeObj(pageContentIDs[i], cb.Bytes())

		var xobjDict strings.Builder
		if len(p.images) > 0 {
			xobjDict.WriteString(" /XObject <<")
			for _, imName := range p.images {
				fmt.Fprintf(&xobjDict, " /%s %d 0 R", imName, imgObjIDs[imName])
			}
			xobjDict.WriteString(" >>")
		}
		pageDict := fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /Font << /F1 3 0 R /F2 4 0 R /F3 5 0 R >>%s >> /Contents %d 0 R >>",
			d.opts.PageSize.Width, d.opts.PageSize.Height, xobjDict.String(), pageContentIDs[i])
		writeObj(pageObjIDs[i], []byte(pageDict))
	}

	xrefOffset := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", totalObjs+1)
	for id := 1; id <= totalObjs; id++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[id])
	}

	digest := sha256.Sum256(buf.Bytes())
	fileIDHex := hex.EncodeToString(digest[:16])
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info 6 0 R /ID [<%s> <%s>] >>\nstartxref\n%d\n%%%%EOF\n",
		totalObjs+1, fileIDHex, fileIDHex, xrefOffset)

	finalBytes := buf.Bytes()
	finalHash := sha256.Sum256(finalBytes)
	return Result{
		Bytes:     finalBytes,
		PageCount: totalPages,
		ByteSize:  len(finalBytes),
		SHA256:    hex.EncodeToString(finalHash[:]),
	}, nil
}

// Inspection summarizes the verified structure and extracted text of a PDF 1.7 document.
type Inspection struct {
	Version      string   `json:"version"`
	PageCount    int      `json:"page_count"`
	HasXref      bool     `json:"has_xref"`
	HasEOF       bool     `json:"has_eof"`
	TextSnippets []string `json:"text_snippets"`
}

// InspectPDF verifies a PDF 1.7 byte slice and extracts literal text strings from content streams.
func InspectPDF(data []byte) (Inspection, error) {
	if !bytes.HasPrefix(data, []byte("%PDF-1.7")) {
		return Inspection{}, ErrInvalidPDF
	}
	if !bytes.Contains(data, []byte("\nxref\n")) || !bytes.Contains(data, []byte("%%EOF")) {
		return Inspection{}, ErrInvalidPDF
	}
	pageCount := bytes.Count(data, []byte("/Type /Page "))
	var snippets []string
	collectLiterals := func(stream []byte) {
		i := 0
		for i < len(stream) {
			if stream[i] == '(' {
				i++
				var sb strings.Builder
				for i < len(stream) && stream[i] != ')' {
					if stream[i] == '\\' && i+1 < len(stream) {
						i++
					}
					sb.WriteByte(stream[i])
					i++
				}
				if s := strings.TrimSpace(sb.String()); s != "" {
					snippets = append(snippets, s)
				}
			}
			i++
		}
	}

	collectLiterals(data)

	// Also decompress any /FlateDecode streams to extract compressed text
	searchIdx := 0
	for {
		idx := bytes.Index(data[searchIdx:], []byte("/Filter /FlateDecode"))
		if idx < 0 {
			break
		}
		pos := searchIdx + idx
		sStart := bytes.Index(data[pos:], []byte("stream\n"))
		if sStart < 0 {
			break
		}
		payloadStart := pos + sStart + len("stream\n")
		sEnd := bytes.Index(data[payloadStart:], []byte("\nendstream"))
		if sEnd < 0 {
			break
		}
		compressed := data[payloadStart : payloadStart+sEnd]
		if zr, err := zlib.NewReader(bytes.NewReader(compressed)); err == nil {
			if decomp, err := io.ReadAll(io.LimitReader(zr, 4<<20)); err == nil {
				collectLiterals(decomp)
			}
			_ = zr.Close()
		}
		searchIdx = payloadStart + sEnd + len("\nendstream")
	}

	return Inspection{
		Version:      "1.7",
		PageCount:    pageCount,
		HasXref:      true,
		HasEOF:       true,
		TextSnippets: snippets,
	}, nil
}
