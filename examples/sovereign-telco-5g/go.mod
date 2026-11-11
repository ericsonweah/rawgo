module rawgo.local/examples/sovereign-telco-5g

go 1.27

require (
	rawgo.local/primitives/gossip v0.1.0
	rawgo.local/primitives/netcalc v0.1.0
	rawgo.local/primitives/phone v0.1.0
	rawgo.local/primitives/quic v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/servicemesh v0.1.0
	rawgo.local/primitives/sharding v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/gossip => ../../primitives/gossip
	rawgo.local/primitives/netcalc => ../../primitives/netcalc
	rawgo.local/primitives/phone => ../../primitives/phone
	rawgo.local/primitives/quic => ../../primitives/quic
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/servicemesh => ../../primitives/servicemesh
	rawgo.local/primitives/sharding => ../../primitives/sharding
	rawgo.local/primitives/view => ../../primitives/view
)
