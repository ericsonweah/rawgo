module github.com/ericsonweah/rawgo/examples/sovereign-cbdc-treasury

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/bft v0.2.0
	github.com/ericsonweah/rawgo/primitives/ipa v0.2.0
	github.com/ericsonweah/rawgo/primitives/ledger v0.14.0
	github.com/ericsonweah/rawgo/primitives/orderbook v0.2.0
	github.com/ericsonweah/rawgo/primitives/payment v0.1.0
	github.com/ericsonweah/rawgo/primitives/reedsolomon v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/bft => ../../primitives/bft
	github.com/ericsonweah/rawgo/primitives/ipa => ../../primitives/ipa
	github.com/ericsonweah/rawgo/primitives/ledger => ../../primitives/ledger
	github.com/ericsonweah/rawgo/primitives/orderbook => ../../primitives/orderbook
	github.com/ericsonweah/rawgo/primitives/payment => ../../primitives/payment
	github.com/ericsonweah/rawgo/primitives/reedsolomon => ../../primitives/reedsolomon
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
