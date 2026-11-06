# Accessibility Contract (`rawgo-js`)

`rawgo-js` treats semantic HTML and keyboard/assistive-technology usability as baseline requirements rather than optional add-ons.

## 1. Progressive Enhancement & Baseline Semantics
- Enhanced pages use native `<button>`, `<a href="...">`, `<form>`, `<input>`, `<label>`, `<dialog>`, and `<details>` elements.
- Links enhanced with `data-rg-link` or `data-rg-target` preserve standard browser behavior for modified clicks (`Ctrl+Click`, `Meta+Click`, `Shift+Click`, `Alt+Click`, middle-click), `download` attributes, and `target="_blank"`.
- Forms enhanced with `data-rg-form` remain standard HTML `<form action="..." method="...">` elements that function without JavaScript when server endpoints handle full-page submissions.

## 2. Keyboard Focus Routing (`routeFocus`)
- When a partial fragment swap (`swapFragment`) or form validation error occurs, `routeFocus(container)` deterministically moves focus in priority order:
  1. Explicit `[data-rg-autofocus]` or `[autofocus]` inside the updated container.
  2. The first invalid form control (`[aria-invalid="true"]`).
  3. The primary heading or focus target (`[data-rg-focus-target], h1, h2`).
- Non-interactive headings automatically receive `tabindex="-1"` before `.focus()` so screen readers and keyboard navigation continue from the newly swapped region without trapping Tab order.

## 3. Accessible Form Validation (`bindFormValidationErrors`)
- Native HTML5 constraint validation (`form.checkValidity()`) marks invalid controls with `aria-invalid="true"` and focuses the first invalid control.
- Server `422 Unprocessable Entity` JSON responses (`{ message, errors: { field: ["..."] } }`) are bound to matching `[name="<field>"]` inputs:
  - Sets `aria-invalid="true"` on each invalid control.
  - Populates `[data-rg-error-for="<field>"]` and links its `id` to the control's `aria-describedby` attribute.
  - Populates `[data-rg-form-summary]` with `role="alert"`.
  - Sets `aria-busy="true"` on the `<form>` and disables submit buttons during in-flight submission to prevent double submits.

## 4. Screen-Reader Live Announcements (`announce`)
- `announce(message, politeness)` manages a single off-screen visually hidden ARIA live region per politeness level (`aria-live="polite"` with `role="status"` and `aria-live="assertive"` with `role="alert"`), avoiding duplicate live regions in the DOM.

## 5. Reduced Motion (`prefersReducedMotion` & `withViewTransition`)
- `withViewTransition` checks `window.matchMedia('(prefers-reduced-motion: reduce)').matches` before invoking `document.startViewTransition`. When reduced motion is active, DOM updates and focus routing execute immediately without animation.
