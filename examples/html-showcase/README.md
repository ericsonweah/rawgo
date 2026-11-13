# `examples/html-showcase` — Standalone `rawgo-html` Demonstration

This example proves that `rawgo-html` (`github.com/ericsonweah/rawgo/primitives/html`) works directly in an ordinary `net/http` Go application without requiring RawGo MVC, a container, or any sibling RawGo primitive.

## Capabilities Demonstrated
1. **Complete HTML5 Document**: `html.Document` with `<!DOCTYPE html>`, `<meta charset="utf-8">`, viewport, CSP nonce, inline `<style nonce="...">`, and breakout-safe `<script type="application/json">` initial state.
2. **Reusable Components & Semantic Landmarks**: Functional `StatusBadge` component, `Breadcrumbs`, `AlertBanner`, `Card`, and generic `RenderDataTable[DeploymentRecord]`.
3. **Accessible Form Workflow**: `ErrorSummary`, `FormField`, `SelectField`, and `CSRFInput` with automatic `for`/`id`, `aria-required`, `aria-invalid`, and `aria-describedby` linkage on validation failure (`422 Unprocessable Entity`).
4. **Context-Validated Partial Fragment**: `GET /fragments/row` renders a `<tr>` partial validated against `html.ContextTableSection`.
5. **Allowlist Fragment Sanitizer & `html/template` Interop**: `SanitizeFragment` for user-supplied release notes and `ExecuteTemplate` + `TemplateFuncs` (`{{renderHTML .Badge}}`).

## Verification

```bash
cd examples/html-showcase
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=1 go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go run .
```
