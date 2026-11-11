module rawgo.local/examples/sovereign-autonomous-cloud

go 1.27

require (
	rawgo.local/primitives/deploy v0.1.0
	rawgo.local/primitives/discovery v0.1.0
	rawgo.local/primitives/raft v0.1.0
	rawgo.local/primitives/reconcile v0.1.0
	rawgo.local/primitives/resilience v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/telemetry v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/deploy => ../../primitives/deploy
	rawgo.local/primitives/discovery => ../../primitives/discovery
	rawgo.local/primitives/raft => ../../primitives/raft
	rawgo.local/primitives/reconcile => ../../primitives/reconcile
	rawgo.local/primitives/resilience => ../../primitives/resilience
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/telemetry => ../../primitives/telemetry
	rawgo.local/primitives/view => ../../primitives/view
)
