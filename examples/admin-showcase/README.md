# `examples/admin-showcase`

Standalone ordinary-Go reference application demonstrating `github.com/ericsonweah/rawgo/primitives/admin` (`v0.4.0`) mounted directly on standard library `net/http.ServeMux` with **zero MVC imports** and **zero third-party dependencies** — featuring Multilingual `i18n` Content Translations (`/?lang=es`), Zero-Cookie Privacy Analytics (`/admin/analytics` + `/admin/beacon`), Editorial Co-Pilot (`/admin/api/ai/assist`), Relational `BelongsTo`/`HasMany` (`services` -> `deployments`), Saved Views, Resource State-Machine Workflows, Public Form Builder & Submissions (`/forms/contact`), RSS 2.0 / Atom 1.0 / JSON Feed 1.1 / XML Sitemap, Headless Delivery API, Signed Webhooks, `.tar.gz` Static Site Exporter, Rich Multi-Attribute Block Studio, Visual Menu Builder, Theme Switcher, and Signed Draft Previews.

## Run Tests

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
