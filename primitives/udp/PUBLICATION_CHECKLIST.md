# `rawgo-udp` (`v0.1.0`) Publication & Release Checklist

## 1. Zero-Dependency & Standalone Isolation Gates
- [x] `primitives/udp/go.mod` contains zero `require` and zero `replace` directives.
- [x] Zero imports of `golang.org/x/...`, third-party packages, CGo libraries, or sibling RawGo primitives.
- [x] Passes isolated out-of-tree copy build, `go vet`, and `go test -race` with `GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0` and an empty `GOMODCACHE`.

## 2. Correctness, Security & Fuzzing Gates
- [x] IPv4 (`127.0.0.1:0`) and IPv6 (`[::1]:0`) socket binding, raw datagram echo, and borrowed `net.PacketConn` ownership (`ownConn=false`) verified.
- [x] Truncated datagram (`syscall.MSG_TRUNC` and `> MaxPacketBytes`) rejection verified (`TruncatedDropped`, `OversizedDropped`).
- [x] Spoofed response peer IP/port rejection (`SpoofedResponsesRejected`) verified.
- [x] Cooperative wire-level `MsgCancel` server handler context cancellation verified (`RemoteCancelsReceived`).
- [x] Stateless HMAC-SHA256 `CookieChallengeMiddleware` + `MaxAmplificationFactor` anti-amplification verified.
- [x] `PacketProtector` (`AES-256-GCM` & `HMAC-SHA256`) + `ReplayProtector` (`ErrReplayDetected`) verified.
- [x] Multi-datagram `FragmentAssembler` with overlap rejection (`ErrFragmentOverlap`) verified.
- [x] Fuzz targets (`FuzzDecodeEnvelope`, `FuzzFragmentAssembler`, `FuzzRouterMatch`) executed cleanly.

## 3. Unresolved Public Release Metadata
- Local module path: `github.com/ericsonweah/rawgo/primitives/udp` (`v0.1.0` candidate).
- Before tagging a public module path, confirm final public module host and SPDX license file header.
