module github.com/ericsonweah/rawgo/examples/sovereign-autonomous-cloud

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/deploy v0.7.0
	github.com/ericsonweah/rawgo/primitives/discovery v0.2.0
	github.com/ericsonweah/rawgo/primitives/raft v0.3.0
	github.com/ericsonweah/rawgo/primitives/reconcile v0.3.0
	github.com/ericsonweah/rawgo/primitives/resilience v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/telemetry v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/deploy => ../../primitives/deploy
	github.com/ericsonweah/rawgo/primitives/discovery => ../../primitives/discovery
	github.com/ericsonweah/rawgo/primitives/raft => ../../primitives/raft
	github.com/ericsonweah/rawgo/primitives/reconcile => ../../primitives/reconcile
	github.com/ericsonweah/rawgo/primitives/resilience => ../../primitives/resilience
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/telemetry => ../../primitives/telemetry
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
