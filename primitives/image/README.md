# `github.com/ericsonweah/rawgo/primitives/image` (`v0.1.0`)

Pure-Go image processing, decompression-bomb protection, Lanczos-3 resampling, EXIF privacy stripping, LQIP generation, and Core Web Vitals responsive HTML markup generation with zero third-party dependencies.

## Capabilities

- **Bounded Image Decoding**: Inspects image headers via `image.DecodeConfig` and enforces `MaxDimension` and `MaxPixels` before allocating pixel buffers (`ErrImageTooLarge`).
- **Two-Pass Separable Resampling**: `FilterLanczos3`, `FilterBilinear`, and `FilterNearest` (`Resize`, `Fit`, `CropCenter`, `Grayscale`, `AdjustBrightnessContrast`).
- **EXIF Orientation & Privacy Metadata Stripping**: `ReadEXIFOrientation` parses TIFF IFD0 orientation tags (`0x0112`), and `StripJPEGMetadata` strips `APP1`..`APP15` (EXIF/GPS/XMP) and `COM` segments from uploaded JPEGs.
- **Core Web Vitals HTML Priority Markup (`optimize-image-priority`)**: `RenderImageTag` and `RenderResponsivePicture` enforce LCP `fetchpriority="high"` without `loading="lazy"`, standard below-the-fold `loading="lazy"` without redundant `fetchpriority="low"`, and `PriorityHiddenAboveFold` for off-screen carousel/mega-menu slides.
