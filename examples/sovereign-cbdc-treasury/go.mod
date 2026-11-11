module rawgo.local/examples/sovereign-cbdc-treasury

go 1.27

require (
	rawgo.local/primitives/bft v0.0.0
	rawgo.local/primitives/ipa v0.0.0
	rawgo.local/primitives/ledger v0.0.0
	rawgo.local/primitives/orderbook v0.0.0
	rawgo.local/primitives/payment v0.0.0
	rawgo.local/primitives/reedsolomon v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/bft => ../../primitives/bft
	rawgo.local/primitives/ipa => ../../primitives/ipa
	rawgo.local/primitives/ledger => ../../primitives/ledger
	rawgo.local/primitives/orderbook => ../../primitives/orderbook
	rawgo.local/primitives/payment => ../../primitives/payment
	rawgo.local/primitives/reedsolomon => ../../primitives/reedsolomon
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
