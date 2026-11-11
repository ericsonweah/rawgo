module rawgo.local/examples/sovereign-materials-discovery

go 1.27

require (
	rawgo.local/primitives/gp v0.1.0
	rawgo.local/primitives/opt v0.1.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/tensor v0.1.0
	rawgo.local/primitives/timedauto v0.1.0
	rawgo.local/primitives/tucker v0.1.0
	rawgo.local/primitives/view v0.1.0
	rawgo.local/primitives/workflow v0.1.0
)

replace (
	rawgo.local/primitives/gp => ../../primitives/gp
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tensor => ../../primitives/tensor
	rawgo.local/primitives/timedauto => ../../primitives/timedauto
	rawgo.local/primitives/tucker => ../../primitives/tucker
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/workflow => ../../primitives/workflow
)
