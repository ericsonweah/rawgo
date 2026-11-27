# `github.com/ericsonweah/rawgo/primitives/pdf` (`v0.1.0`)

Pure-Go ISO 32000-1 PDF 1.7 document, invoice, and report generation engine with zero third-party dependencies.

## Capabilities

- **Multi-Page Document Layout**: `PageA4`, `PageLetter`, automatic page overflow, running headers and footers, section headings, word-wrapped paragraphs, horizontal rules, and bordered/shaded data tables.
- **Standard 14 Type1 Fonts & WinAnsi Escaping**: Built-in `/Helvetica`, `/Helvetica-Bold`, and `/Courier` resources with safe literal string escaping (`EscapePDFText`).
- **PNG/JPEG Image Embedding**: Decodes PNG/JPEG byte streams into `/FlateDecode` `/DeviceRGB` `/XObject` `/Image` dictionaries (`AddImageBytes`).
- **FlateDecode Stream Compression & Cryptographic Trailers**: Optional zlib stream compression, exact byte-offset `xref` table, deterministic `/ID` trailer array, and SHA-256 verification (`InspectPDF`).
