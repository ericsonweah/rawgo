module rawgo.local/examples/sovereign-dempster-fusion

go 1.27

require (
	rawgo.local/primitives/ai v0.0.0
	rawgo.local/primitives/belief v0.0.0
	rawgo.local/primitives/hypergraph v0.0.0
	rawgo.local/primitives/kalmansmooth v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/ai => ../../primitives/ai
	rawgo.local/primitives/belief => ../../primitives/belief
	rawgo.local/primitives/hypergraph => ../../primitives/hypergraph
	rawgo.local/primitives/kalmansmooth => ../../primitives/kalmansmooth
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
