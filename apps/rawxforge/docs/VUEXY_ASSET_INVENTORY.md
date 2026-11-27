# Vuexy Vendor Asset Inventory & License Boundary

## 1. Scoped Application Allowance (Boundary B)

Per Section 4 & Section 12 of the RawXForge Production Implementation Assignment:
- **Source Reference (Read-Only, Unmodified)**: `/Users/ericsonweah/sites/projects/GoLang/vuexy` (Vuexy HTML Bootstrap 5 Admin Template `v3.1.0`, `vertical-menu-template`).
- **Scoped Destination**: `apps/rawxforge/web/vendor/vuexy/` (completely outside RawGo's `primitives/*`, `mvc/`, `frontend/`, and `examples/*` distributions).
- **First-Party Separation**: RawXForge's own templates (`apps/rawxforge/web/views/`), progressive-enhancement script (`apps/rawxforge/web/forge/forge.js`), and stylesheet (`apps/rawxforge/web/forge/forge.css`) live separately from `web/vendor/vuexy/` and use zero third-party packages, bundlers, or CDN assets.
- **Automated Verification**: `rawxforge verify-boundaries` (`internal/boundary/verifier.go`) recomputes the SHA-256 digest of every file under `web/vendor/vuexy/` and verifies an exact 1-to-1 match against [`VENDOR_INVENTORY.json`](../web/vendor/vuexy/VENDOR_INVENTORY.json) (`21` files total) plus [`NOTICE.md`](../web/vendor/vuexy/NOTICE.md), while also verifying zero external CDN script/stylesheet/image URLs in `web/views/*.html` and `web/forge/*`.

---

## 2. Copied Asset Inventory (21 Files)

All 21 files (core vertical-menu CSS, authentication page CSS, Perfect Scrollbar CSS, self-hosted Tabler icon font CSS + `.woff2`/`.woff`/`.ttf` fonts, Vuexy JS helpers/menu, favicon, and auth illustrations) are enumerated with byte sizes and SHA-256 digests in [`VENDOR_INVENTORY.json`](../web/vendor/vuexy/VENDOR_INVENTORY.json). No Google Fonts CDN or external script/stylesheet URLs are referenced, ensuring strict `Content-Security-Policy` (`default-src 'self'`) compliance and offline operation.

---

## 3. Commercial License Verification Note

Vuexy is a commercial template authored by **Pixinvent** (`https://pixinvent.com`). Preserved copyright notices are maintained in [`NOTICE.md`](../web/vendor/vuexy/NOTICE.md). Before public SaaS launch or external distribution of RawXForge, **FIRST PRINCIPLE LAB, LLC** must confirm that the appropriate Pixinvent / Envato commercial license tier (e.g., Extended License where end users are charged for access to the hosted application) is recorded on file.
