# `github.com/ericsonweah/rawgo/primitives/iam` — Enterprise IAM, SCIM 2.0 Provisioning & SAML 2.0 Federation Engine

`github.com/ericsonweah/rawgo/primitives/iam` is a 100% zero-third-party-dependency standalone Go primitive providing enterprise directory provisioning, federation, and Just-In-Time (JIT) role mapping:

- **RFC 7643 / RFC 7644 SCIM 2.0 Provisioning Protocol**:
  - Core `User` (`urn:ietf:params:scim:schemas:core:2.0:User`) and `Group` (`urn:ietf:params:scim:schemas:core:2.0:Group`) schemas with ETag optimistic concurrency (`W/"v1"`, `If-Match`, `412 Precondition Failed`).
  - Complete RFC 7644 SCIM 2.0 Filter AST Lexer, Parser & Evaluator (`eq`, `ne`, `co`, `sw`, `ew`, `pr`, `gt`, `ge`, `lt`, `le`, `and`, `or`, `not`, parentheses, and nested dot/value paths).
  - RFC 7644 `PATCH` JSON Path operations (`add`, `replace`, `remove` with value filter selectors such as `members[value eq "u-1"]`).
  - RFC 7644 `/Bulk` atomic/best-effort batch operations with `bulkId:` cross-reference resolution and `failOnErrors` threshold enforcement.
- **Enterprise SAML 2.0 IdP/SP Federation Engine**:
  - Canonical SAML 2.0 `AuthnRequest` and signed `Response` / `Assertion` builder, XML parser, XSW-hardened signature verifier (`HMAC-SHA256` & `Ed25519`), `Conditions` (`NotBefore` / `NotOnOrAfter` + clock-skew tolerance), `AudienceRestriction`, and `InResponseTo` replay guard.
- **Directory Sync Reconciliation & JIT Tenant Role Mapping**:
  - Declarative `RoleMappingRule`s mapping IdP groups and attributes (`groups`, `department`, `title`) to tenant roles and scopes, plus incremental directory snapshot diffing (`ReconcileDirectorySnapshot`).
