# Security Policy — `github.com/ericsonweah/rawgo/primitives/image`

- **Decompression Bomb Protection**: `Processor.Decode` and `Processor.DecodeBytes` inspect `image.DecodeConfig` dimensions before decoding pixel data, rejecting payloads exceeding `MaxDimension` or `MaxPixels`.
- **EXIF/GPS Privacy Protection**: `StripJPEGMetadata` strips `APP1`..`APP15` and `COM` markers so user-uploaded photos do not leak GPS coordinates or camera serial numbers.
- **HTML Attribute Escaping**: `RenderImageTag` and `RenderResponsivePicture` escape all attributes (`src`, `alt`, `srcset`, `sizes`, `class`).
