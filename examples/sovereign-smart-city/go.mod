module rawgo.local/examples/sovereign-smart-city

go 1.27

require (
	rawgo.local/primitives/actor v0.1.0
	rawgo.local/primitives/geo v0.1.0
	rawgo.local/primitives/processmine v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/sketch v0.1.0
	rawgo.local/primitives/stm v0.1.0
	rawgo.local/primitives/tsdb v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/actor => ../../primitives/actor
	rawgo.local/primitives/geo => ../../primitives/geo
	rawgo.local/primitives/processmine => ../../primitives/processmine
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sketch => ../../primitives/sketch
	rawgo.local/primitives/stm => ../../primitives/stm
	rawgo.local/primitives/tsdb => ../../primitives/tsdb
	rawgo.local/primitives/view => ../../primitives/view
)
