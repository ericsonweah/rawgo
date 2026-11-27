# RawGo Auth Standalone Showcase (`examples/auth-showcase`)

This standalone Go application demonstrates [`github.com/ericsonweah/rawgo/primitives/auth`](../../primitives/auth) operating directly with the Go standard library (`net/http`) and **zero dependency on `github.com/ericsonweah/rawgo/mvc` or any other RawGo primitive**.

## Capabilities Demonstrated

- **Account Registration & Single-Use Email Verification**: `POST /register` and `POST /verify-email`
- **Browser Login with Open-Redirect Validation & Session Fixation Rotation**: `POST /login`
- **Two-Phase TOTP MFA Enrollment, Confirmation & AAL2 Elevation**: `POST /mfa/enroll`, `POST /mfa/confirm`, `POST /login/mfa`, and `GET /admin/audit`
- **Scoped Opaque API Keys (`rgo_live_...`) & Multi-Tenant `Gate` Authorization**: `POST /api/keys` and `GET /api/projects?tenant_id=...`

## Verification

```bash
cd examples/auth-showcase
GOWORK=off GOPROXY=off GOSUMDB=off go test -v -race ./...
```
