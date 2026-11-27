# Security & Supply-Chain Policy — `rawgo-cicd` (`v0.2.0`)

## 1. Zero Supply-Chain Surface
`github.com/ericsonweah/rawgo/primitives/cicd` uses exclusively the Go standard library (`CGO_ENABLED=0`, zero `require`/`replace` directives).

## 2. Execution Trust Boundaries & Command Injection Defense
- **Explicit Argv Execution**: The built-in `"exec"` action passes `TaskSpec.Command[0]` and `TaskSpec.Command[1:]` directly to `os/exec.CommandContext` without invoking a shell (`sh -c`), preventing shell metacharacter injection.
- **Honest Isolation Disclosure**: Subprocesses launched via `"exec"` inherit the OS user/container boundary of the host worker process; `rawgo-cicd` does not claim that `os/exec` is a kernel namespace or hypervisor sandbox.
- **Automatic Secret Scrubbing (`SecretScrubber`)**: All values passed in `RunOptions.Secrets` (length $\ge 3$) are sorted longest-first and replaced with `"[REDACTED]"` across task logs and error strings prior to state storage or dashboard rendering.
- **Constant-Time Webhook & Provenance Verification**: `VerifyWebhookSignature` and `VerifyProvenanceHMAC` use `crypto/subtle.ConstantTimeCompare`, and `VerifyProvenanceEd25519` uses `crypto/ed25519.Verify`.
- **Content-Addressable Integrity**: `ArtifactStore.Get` recomputes the SHA-256 digest of stored blobs on every read and returns `ErrArtifactCorrupted` on any mismatch.
