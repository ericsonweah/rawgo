// Package lsp provides RawGo's standalone, zero-third-party-dependency Language
// Server Protocol (LSP 3.17) primitive, JSON-RPC 2.0 Content-Length framing,
// UTF-16 position translation, full-stack workspace indexing, and pluggable
// language intelligence providers.
//
// Importing this package never starts background goroutines, opens network
// sockets, or mutates global state. All I/O and server/client sessions run
// explicitly under caller-supplied context.Context lifecycles.
package lsp

// Version is the semantic version of the RawGo lsp primitive.
const Version = "v0.2.0"
