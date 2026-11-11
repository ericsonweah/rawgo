module rawgo.local/examples/sovereign-aviation-rail

go 1.27

require (
	rawgo.local/primitives/crdt v0.0.0
	rawgo.local/primitives/eventsource v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/opt v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/solver v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/workflow v0.0.0
)

replace (
	rawgo.local/primitives/crdt => ../../primitives/crdt
	rawgo.local/primitives/eventsource => ../../primitives/eventsource
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/solver => ../../primitives/solver
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/workflow => ../../primitives/workflow
)
