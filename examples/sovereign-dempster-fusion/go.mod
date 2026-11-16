module github.com/ericsonweah/rawgo/examples/sovereign-dempster-fusion

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/ai v0.1.0
	github.com/ericsonweah/rawgo/primitives/belief v0.2.0
	github.com/ericsonweah/rawgo/primitives/hypergraph v0.1.0
	github.com/ericsonweah/rawgo/primitives/kalmansmooth v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/ai => ../../primitives/ai
	github.com/ericsonweah/rawgo/primitives/belief => ../../primitives/belief
	github.com/ericsonweah/rawgo/primitives/hypergraph => ../../primitives/hypergraph
	github.com/ericsonweah/rawgo/primitives/kalmansmooth => ../../primitives/kalmansmooth
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
