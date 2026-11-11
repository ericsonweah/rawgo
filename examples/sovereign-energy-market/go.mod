module rawgo.local/examples/sovereign-energy-market

go 1.27

require (
	rawgo.local/primitives/auction v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/orderbook v0.0.0
	rawgo.local/primitives/queueing v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/shapley v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/auction => ../../primitives/auction
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/orderbook => ../../primitives/orderbook
	rawgo.local/primitives/queueing => ../../primitives/queueing
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/shapley => ../../primitives/shapley
	rawgo.local/primitives/view => ../../primitives/view
)
