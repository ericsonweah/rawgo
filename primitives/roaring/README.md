# `primitives/roaring` — Zero-Dependency Compressed Roaring Bitmaps & Faceted Inverted Index Engine

`github.com/ericsonweah/rawgo/primitives/roaring` provides a 100% zero-dependency 3-container Roaring Bitmap engine (`ArrayContainer`, `BitsetContainer` `[1024]uint64`, and `RunContainer` RLE intervals), fast bitwise `And`, `Or`, `Xor`, `AndNot`, binary serialization, and a multi-attribute `FacetIndex` for sub-millisecond faceted filtering.
