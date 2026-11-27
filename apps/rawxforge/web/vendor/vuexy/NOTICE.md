# Third-Party Application UI Asset Notice (`Vuexy v3.1.0`)

## Scope & Architectural Boundary

The files under `apps/rawxforge/web/vendor/vuexy/assets/` are retained vendor assets copied read-only from the supplied **Vuexy HTML Admin Template (`v3.1.0`, `vertical-menu-template`)** solely for the **RawXForge Application UI** under Explicit Dependency Policy Boundary B.

- **Zero Framework Contamination**: None of these files are imported, bundled, referenced, or distributed by any RawGo standalone primitive (`primitives/*`), `mvc`, `mvc/core`, `frontend/`, or `examples/*`.
- **Strict Separation**: First-party RawXForge styles, progressive-enhancement ES modules, and server-rendered templates live separately under `apps/rawxforge/web/forge/` and `apps/rawxforge/web/views/`.
- **Integrity Verification**: Every retained vendor file is recorded with its exact byte length and SHA-256 digest in `VENDOR_INVENTORY.json` and checked by `rawxforge verify-boundaries`.

## Preserved Notices & Pre-Launch Licensing Prerequisite

- **Vuexy Bootstrap 5 Admin Template (`v3.1.0`)**: Copyright Pixinvent (`https://pixinvent.com`). Supplied under Pixinvent / ThemeForest Commercial licensing (`"license": "Commercial"` in upstream `package.json`).
- **Bundled Upstream UI Libraries Inside Compiled Vendor Assets**:
  - Bootstrap `5.3.8` (MIT)
  - Popper (`@popperjs/core` `2.11.8`, MIT)
  - Perfect Scrollbar `1.5.6` (MIT)
  - Node Waves `0.7.6` (MIT)
  - Tabler Icons / Iconify CSS (`iconify-icons.css`, MIT)
- **Pre-Launch Commercial Activation Requirement**: Before exposing RawXForge publicly or charging paying customers, FIRST PRINCIPLE LAB, LLC must confirm that its ThemeForest / Pixinvent license tier (e.g., Extended License where end users are charged for access to the application) covers commercial SaaS deployment of RawXForge. Do not redistribute raw Vuexy template source archives as open-source software.
