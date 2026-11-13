# Changelog — `rawgo-html` (`github.com/ericsonweah/rawgo/primitives/html`)

All notable changes to `rawgo-html` are documented in this file. This module adheres to Semantic Versioning (`v0.1.0` initial feature release).

## [v0.1.0] — 2026-11-06

### Added
- **HTML5 Documents & Fragments**: `Document`, `DocumentConfig`, `Doctype`, `Fragment`, `MetaCharset`, `MetaName`, `MetaProperty`, `Canonical`, `Stylesheet`, `ScriptSrc`, `TrustedStyle`, `TrustedScript`, and `JSONScript`.
- **Elements, Attributes & Composition**: Complete HTML5 element constructors (`Div`, `Main`, `Header`, `Footer`, `Nav`, `Section`, `Article`, `Aside`, `H1`–`H6`, `P`, `Span`, `A`, `Img`, `Ul`, `Ol`, `Li`, `Dl`, `Dt`, `Dd`, `Figure`, `Figcaption`, `Details`, `Summary`, `Dialog`, `Template`, `Slot`, `Picture`, `Source`, `Video`, `Audio`, `Canvas`, `Iframe`, `IframeSrcdoc`, etc.), void element enforcement (`ErrVoidElementChildren`), custom element validation (`CustomElement`), SVG/MathML foreign content (`SVG`, `SVGEl`, `Math`, `MathEl`), `Class`/`Classes`/`ClassIf`/`ClassMap` token deduplication, `Data`/`DataMap`, `Aria`/`AriaBool`/`Role`, boolean attributes, `If`/`IfElse`/`Unless`/`IfFunc`, `Each`/`Map`, and `Component`/`ComponentFunc`.
- **Accessible Form & Semantic UI Helpers**: `FormField`, `TextareaField`, `SelectField`, `CheckboxField`, `FieldErrors`, `ErrorSummary`, `CSRFInput`, `MethodInput`, `RenderDataTable[T]`, `Breadcrumbs`, `Pagination`, `AlertBanner`, and `Card`.
- **Context-Aware Security & Sanitizer**: Strict lexical validation of tags and attributes, default blocking of inline `on*` event attributes (`ErrInlineEventBlocked`), HTML-entity-aware URL & `srcset` scheme validation (`ErrUnsafeURLScheme`), inline `style` validation (`ErrUnsafeStyleAttribute`), `<script>`/`<style>`/`<!--` breakout prevention (`ErrScriptBreakout`, `ErrStyleBreakout`, `ErrInvalidComment`), and allowlist HTML fragment sanitization (`SanitizeFragment`, `SanitizeFragmentWithPolicy`).
- **Reliability & Interoperability**: Pooled render buffers (`<= 64 KiB` cap), `MaxDepth`, `MaxOutputBytes`, `MaxAttributesPerElement`, `MaxChildrenPerElement`, short-write detection (`io.ErrShortWrite`), `WriteHTTP` (buffered pre-commit) and `StreamHTTP` (`net/http`), and bidirectional `html/template` integration (`ExecuteTemplate`, `TemplateFuncs`, `ToTemplateHTML`).
