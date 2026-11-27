// Package acme provides a standalone, zero-third-party-dependency RFC 8555 ACME v2
// automated TLS certificate lifecycle client, challenge responder (HTTP-01, RFC 8737
// TLS-ALPN-01 "acme-tls/1", and DNS-01), AES-256-GCM at-rest certificate store,
// renewal manager, and deterministic in-process RFC 8555 test CA.
//
// Importing package acme starts zero background goroutines, opens zero sockets,
// and mutates zero global state. Start and Shutdown on Manager control background
// renewal explicitly.
package acme
