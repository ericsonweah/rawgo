# Security, Sanitization & Content Security Policy (`rawgo-editor`)

## 1. Strict Content Security Policy (CSP) Compatibility

`rawgo-editor` (`rawgo-editor.js` and `rawgo-editor.css`) executes with **zero `eval()`**, **zero `new Function()`**, and **zero inline event handler attributes (`onclick`, `onload`, `onerror`)**.

Recommended HTTP `Content-Security-Policy` header:

```http
Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' https: data:; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'sameorigin'
```

## 2. Markdown Preview & Rich-Text HTML Paste Sanitization

Both the Go backend (`RenderMarkdown`, `ImportRichHTML`, `SanitizeHTML`, `SanitizeURL`) and the browser runtime (`RawGoEditor.renderMarkdownSafe`, `RawGoEditor.importRichHTMLInBrowser`, `RawGoEditor.sanitizeURL`) enforce defense-in-depth sanitization:

1. **Dropped Subtree Elements**: `<script>`, `<style>`, `<iframe>`, `<object>`, `<embed>`, `<applet>`, `<svg>`, `<math>`, `<head>`, `<meta>`, `<link>`, `<base>`, `<form>`, `<input>`, `<button>`, `<textarea>`, `<select>`, `<noscript>`, and `<template>` are completely stripped along with their child subtrees.
2. **Attribute Stripping**: Every `on*` event handler (`onerror`, `onload`, `onclick`, `onmouseover`, etc.) and arbitrary `style` attributes are unconditionally stripped.
3. **URL Scheme Allowlist (`SanitizeURL`)**:
   - Permitted link schemes: `http:`, `https:`, `mailto:`, `tel:`, relative paths (`/path`, `./path`, `../path`), and fragment anchors (`#section`).
   - Protocol-relative URLs (`//evil.example`), `javascript:`, `vbscript:`, `data:text/html`, and control-character obfuscated schemes (`ja\tvascript:`) are rejected and rewritten to `#unsafe-url`.
   - All rendered `<a>` elements include `rel="noopener noreferrer"`.

## 3. Endpoint Hardening, Path Boundaries & Optimistic Concurrency

- **Document ID Validation (`ValidateDocumentID`)**: Rejects empty IDs, IDs > 128 bytes, leading dots (`.hidden`), `..` segments, `/`, `\`, and non-`[a-zA-Z0-9._-]` characters. `FileStore` additionally verifies containment within `rootDir` via `filepath.Rel`.
- **Payload Size Limits**: `ServerConfig.MaxRequestBytes` (default 2 MiB) bounds incoming HTTP request bodies with `io.LimitReader`, returning `413 Request Entity Too Large` when exceeded.
- **CSRF & Authorization Hooks**: `ServerConfig.CSRFValidator` and `ServerConfig.Authorizer` guard state-mutating (`POST`, `PUT`, `DELETE`) and read operations.
- **Optimistic Concurrency (`409 Conflict`)**: Saves require `BaseRevision` matching the stored revision unless `ForceOverwrite: true` is explicitly set. Stale saves return `409 Conflict` with a `ConflictReport` and LCS line diff without overwriting server state.

## 4. Local Draft Storage Privacy & Isolation

- Local drafts in `localStorage` are keyed by `${storagePrefix}:${storageScope}:${documentId}` so multi-tenant or multi-user applications can isolate drafts per user/tenant session and purge them on logout via `RawGoEditor.clearLocalDrafts('rawgo_editor_draft', userScope)`.
- Drafts exceeding `maxDraftBytes` (default 256 KB) or older than `draftTTLMs` (default 24 hours) are automatically skipped/evicted.
- Sensitive documents can disable local draft persistence completely via `recoverDraft: false` (or `data-recover-draft="false"` on `<textarea>`).
