# Security Policy — `github.com/ericsonweah/rawgo/primitives/pdf`

- **PDF Injection Prevention**: `EscapePDFText` escapes all literal delimiters `(`, `)`, `\`, and control characters so untrusted user strings cannot inject PDF operators into content streams or document info dictionaries.
- **Bounded Image & Stream Inspection**: `AddImageBytes` validates image dimensions (`<= 4096x4096`) via `image.DecodeConfig` prior to allocation, and `InspectPDF` bounds zlib stream decompression to `4 MiB` per stream.
