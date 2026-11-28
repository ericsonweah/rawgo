module github.com/ericsonweah/rawgo/examples/sovereign-energy-market

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/auction v0.2.1
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/orderbook v0.2.0
	github.com/ericsonweah/rawgo/primitives/queueing v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/shapley v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/auction => ../../primitives/auction
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/orderbook => ../../primitives/orderbook
	github.com/ericsonweah/rawgo/primitives/queueing => ../../primitives/queueing
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/shapley => ../../primitives/shapley
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
