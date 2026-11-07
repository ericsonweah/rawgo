# Accessibility & Modern Web Conformance (`rawgo-editor`)

`rawgo-editor` is engineered for full keyboard operability, assistive technology compatibility, and adaptive light/dark/high-contrast visual presentation.

## 1. Semantic HTML, Landmarks & ARIA Contracts

- **Progressive Native Baseline (`RenderTextareaWidget`)**: Every progressively enhanced editor starts as an explicit `<label for="id">` + `<textarea id="id" name="...">` pair. When JavaScript enhances the field, the original `<textarea>` is hidden using the `.rge-visually-hidden` utility and kept synchronized for native `<form>` submission and reset.
- **Editor Surface**: Exposes `role="textbox"`, `aria-multiline="true"`, `aria-label="<Document Title> editor content"`, and reflects `readOnly` state natively.
- **Formatting Toolbar**: Uses `role="toolbar"` with `aria-label="Editor formatting and tools"` and implements **roving `tabindex`** (`ArrowRight`, `ArrowLeft`, `Home`, `End`) so keyboard users can Tab into the toolbar and Tab directly into the editing surface with a single Tab stop.
- **Toggle & Disabled States**: Toggle controls (`Wrap`, `Preview`, `Find`) expose `aria-pressed="true|false"`. Undo/Redo controls expose `aria-disabled="true|false"` so assistive technology users can discover disabled controls without losing focus position.
- **Live Regions**:
  - Save status badge uses `role="status"` and `aria-live="polite"` for non-disruptive status updates (`Saved`, `Unsaved changes`, `Saving…`).
  - Optimistic concurrency conflict banner uses `role="alert"` (`assertive` urgency) so revision conflicts are announced immediately with keyboard-accessible resolution buttons (`Keep Local (Overwrite Server)` and `Accept Server Revision`).

## 2. Keyboard Navigation & Escape Hatches

| Shortcut | Action |
| :--- | :--- |
| `ArrowLeft` / `ArrowRight` / `Home` / `End` (in Toolbar) | Roving `tabindex` navigation across toolbar buttons |
| `Mod-Z` | Undo last edit transaction |
| `Mod-Shift-Z` / `Mod-Y` | Redo last undone transaction |
| `Mod-F` | Open / toggle literal Find & Replace bar |
| `Mod-B` / `Mod-I` / `Mod-E` / `Mod-K` | Toggle Bold / Italic / Inline Code / Link (`markdown` & `richtext`) |
| `Tab` / `Shift-Tab` (in Editor) | Indent / Outdent selected line(s) |
| `Mod-/` | Toggle line comment for active language |
| `Alt-Z` | Toggle word wrap |
| `Mod-S` | Trigger explicit document save |

**Keyboard Trap Escape**: When `readOnly` is active, `Tab` and `Shift-Tab` move focus naturally across the page. Inside editable mode, users can navigate out of the editor via browser focus controls or toolbar focus shortcuts, and all toolbar/find-bar/conflict controls follow standard sequential `Tab` / `Shift-Tab` focus order with zero positive `tabindex` values.

## 3. Adaptive Color Scheme, Contrast & Motion

- **Light & Dark Mode (`color-scheme: light dark`)**: Uses CSS `light-dark()` color tokens with `@media (prefers-color-scheme: dark)` fallbacks, maintaining `>= 4.5:1` text contrast and `>= 3:1` UI boundary and `:focus-visible` ring contrast (`2.5px solid var(--rge-focus)` with `2px` offset).
- **Target Sizes**: All interactive buttons enforce `min-inline-size: 28px; min-block-size: 28px` (`>= 24x24 CSS px` WCAG 2.2 AA 2.5.8 minimum) and expand to `36x36 CSS px` on `@media (pointer: coarse)`.
- **Forced Colors Mode**: Supports `@media (forced-colors: active)` using system color keywords (`CanvasText`, `Highlight`), applying `forced-color-adjust: none` solely to syntax-highlighting token spans where color differentiates token categories.
- **Reduced Motion**: Honors `@media (prefers-reduced-motion: reduce)` by disabling all transitions and animations.
