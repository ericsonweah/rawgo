module github.com/ericsonweah/rawgo/examples/sovereign-energy-grid

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/actor v0.1.0
	github.com/ericsonweah/rawgo/primitives/eventsource v0.1.0
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.0
	github.com/ericsonweah/rawgo/primitives/servicemesh v0.1.0
	github.com/ericsonweah/rawgo/primitives/sketch v0.1.0
	github.com/ericsonweah/rawgo/primitives/stm v0.1.0
	github.com/ericsonweah/rawgo/primitives/wire v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/actor => ../../primitives/actor
	github.com/ericsonweah/rawgo/primitives/eventsource => ../../primitives/eventsource
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/servicemesh => ../../primitives/servicemesh
	github.com/ericsonweah/rawgo/primitives/sketch => ../../primitives/sketch
	github.com/ericsonweah/rawgo/primitives/stm => ../../primitives/stm
	github.com/ericsonweah/rawgo/primitives/wire => ../../primitives/wire
)
