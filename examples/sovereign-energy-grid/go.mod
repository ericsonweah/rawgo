module rawgo.local/examples/sovereign-energy-grid

go 1.27

require (
	rawgo.local/primitives/actor v0.1.0
	rawgo.local/primitives/eventsource v0.1.0
	rawgo.local/primitives/nexosjs v0.2.0
	rawgo.local/primitives/servicemesh v0.1.0
	rawgo.local/primitives/sketch v0.1.0
	rawgo.local/primitives/stm v0.1.0
	rawgo.local/primitives/wire v0.1.0
)

replace (
	rawgo.local/primitives/actor => ../../primitives/actor
	rawgo.local/primitives/eventsource => ../../primitives/eventsource
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/servicemesh => ../../primitives/servicemesh
	rawgo.local/primitives/sketch => ../../primitives/sketch
	rawgo.local/primitives/stm => ../../primitives/stm
	rawgo.local/primitives/wire => ../../primitives/wire
)
