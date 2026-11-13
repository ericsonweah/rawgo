module github.com/ericsonweah/rawgo/examples/sovereign-aviation-rail

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/crdt v0.2.0
	github.com/ericsonweah/rawgo/primitives/eventsource v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/opt v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/solver v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
	github.com/ericsonweah/rawgo/primitives/workflow v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/crdt => ../../primitives/crdt
	github.com/ericsonweah/rawgo/primitives/eventsource => ../../primitives/eventsource
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/solver => ../../primitives/solver
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/workflow => ../../primitives/workflow
)
