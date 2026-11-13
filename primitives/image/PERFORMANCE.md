# Performance — `github.com/ericsonweah/rawgo/primitives/image`

- **Two-Pass Separable Lanczos-3 Resampling**: Executes horizontal and vertical 1D convolutions (`O(W*H*K)`) rather than a 2D `K*K` convolution.
- **Core Web Vitals (LCP & CLS)**: `RenderImageTag` emits intrinsic `width`/`height` dimensions and applies `fetchpriority="high"` exclusively to LCP targets while reserving `fetchpriority="low"` for hidden above-the-fold elements.
