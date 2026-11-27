module github.com/ericsonweah/rawgo/examples/sovereign-materials-discovery

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/gp v0.1.0
	github.com/ericsonweah/rawgo/primitives/opt v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/tensor v0.3.0
	github.com/ericsonweah/rawgo/primitives/timedauto v0.2.0
	github.com/ericsonweah/rawgo/primitives/tucker v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/workflow v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/gp => ../../primitives/gp
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tensor => ../../primitives/tensor
	github.com/ericsonweah/rawgo/primitives/timedauto => ../../primitives/timedauto
	github.com/ericsonweah/rawgo/primitives/tucker => ../../primitives/tucker
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/workflow => ../../primitives/workflow
)
