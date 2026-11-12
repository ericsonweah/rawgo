module rawgo.local/examples/rawgo-runtime

go 1.27

require (
	rawgo.local/primitives/access v0.2.0
	rawgo.local/primitives/acme v0.1.0
	rawgo.local/primitives/bridge v0.3.0
	rawgo.local/primitives/discovery v0.1.0
	rawgo.local/primitives/event v0.1.0
	rawgo.local/primitives/pm v0.1.0
	rawgo.local/primitives/queue v0.1.0
	rawgo.local/primitives/quic v0.1.0
	rawgo.local/primitives/reconcile v0.1.0
	rawgo.local/primitives/resilience v0.1.0
	rawgo.local/primitives/store v0.1.0
	rawgo.local/primitives/telemetry v0.1.0
	rawgo.local/primitives/unified v0.3.0
	rawgo.local/primitives/vault v0.1.0
	rawgo.local/primitives/waf v0.1.0
)

replace (
	rawgo.local/primitives/access => ../../primitives/access
	rawgo.local/primitives/acme => ../../primitives/acme
	rawgo.local/primitives/bridge => ../../primitives/bridge
	rawgo.local/primitives/discovery => ../../primitives/discovery
	rawgo.local/primitives/event => ../../primitives/event
	rawgo.local/primitives/pm => ../../primitives/pm
	rawgo.local/primitives/queue => ../../primitives/queue
	rawgo.local/primitives/quic => ../../primitives/quic
	rawgo.local/primitives/reconcile => ../../primitives/reconcile
	rawgo.local/primitives/resilience => ../../primitives/resilience
	rawgo.local/primitives/store => ../../primitives/store
	rawgo.local/primitives/telemetry => ../../primitives/telemetry
	rawgo.local/primitives/unified => ../../primitives/unified
	rawgo.local/primitives/vault => ../../primitives/vault
	rawgo.local/primitives/waf => ../../primitives/waf
)
