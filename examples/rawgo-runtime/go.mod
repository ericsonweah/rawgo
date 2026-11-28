module github.com/ericsonweah/rawgo/examples/rawgo-runtime

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/access v0.3.0
	github.com/ericsonweah/rawgo/primitives/acme v0.2.1
	github.com/ericsonweah/rawgo/primitives/bridge v0.2.1
	github.com/ericsonweah/rawgo/primitives/discovery v0.2.1
	github.com/ericsonweah/rawgo/primitives/event v0.2.1
	github.com/ericsonweah/rawgo/primitives/pm v0.1.1
	github.com/ericsonweah/rawgo/primitives/queue v0.3.0
	github.com/ericsonweah/rawgo/primitives/quic v0.3.1
	github.com/ericsonweah/rawgo/primitives/reconcile v0.3.2
	github.com/ericsonweah/rawgo/primitives/resilience v0.2.1
	github.com/ericsonweah/rawgo/primitives/store v0.2.0
	github.com/ericsonweah/rawgo/primitives/telemetry v0.2.1
	github.com/ericsonweah/rawgo/primitives/unified v0.12.1
	github.com/ericsonweah/rawgo/primitives/vault v0.2.1
	github.com/ericsonweah/rawgo/primitives/waf v0.2.1
)

replace (
	github.com/ericsonweah/rawgo/primitives/access => ../../primitives/access
	github.com/ericsonweah/rawgo/primitives/acme => ../../primitives/acme
	github.com/ericsonweah/rawgo/primitives/bridge => ../../primitives/bridge
	github.com/ericsonweah/rawgo/primitives/discovery => ../../primitives/discovery
	github.com/ericsonweah/rawgo/primitives/event => ../../primitives/event
	github.com/ericsonweah/rawgo/primitives/pm => ../../primitives/pm
	github.com/ericsonweah/rawgo/primitives/queue => ../../primitives/queue
	github.com/ericsonweah/rawgo/primitives/quic => ../../primitives/quic
	github.com/ericsonweah/rawgo/primitives/reconcile => ../../primitives/reconcile
	github.com/ericsonweah/rawgo/primitives/resilience => ../../primitives/resilience
	github.com/ericsonweah/rawgo/primitives/store => ../../primitives/store
	github.com/ericsonweah/rawgo/primitives/telemetry => ../../primitives/telemetry
	github.com/ericsonweah/rawgo/primitives/unified => ../../primitives/unified
	github.com/ericsonweah/rawgo/primitives/vault => ../../primitives/vault
	github.com/ericsonweah/rawgo/primitives/waf => ../../primitives/waf
)
