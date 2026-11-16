module github.com/ericsonweah/rawgo/examples/sovereign-telco-5g

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/gossip v0.2.0
	github.com/ericsonweah/rawgo/primitives/netcalc v0.2.0
	github.com/ericsonweah/rawgo/primitives/phone v0.2.0
	github.com/ericsonweah/rawgo/primitives/quic v0.3.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/servicemesh v0.2.0
	github.com/ericsonweah/rawgo/primitives/sharding v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/gossip => ../../primitives/gossip
	github.com/ericsonweah/rawgo/primitives/netcalc => ../../primitives/netcalc
	github.com/ericsonweah/rawgo/primitives/phone => ../../primitives/phone
	github.com/ericsonweah/rawgo/primitives/quic => ../../primitives/quic
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/servicemesh => ../../primitives/servicemesh
	github.com/ericsonweah/rawgo/primitives/sharding => ../../primitives/sharding
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
