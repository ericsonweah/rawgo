module github.com/ericsonweah/rawgo/examples/sovereign-smart-city

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/actor v0.2.0
	github.com/ericsonweah/rawgo/primitives/geo v0.1.1
	github.com/ericsonweah/rawgo/primitives/processmine v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/sketch v0.1.1
	github.com/ericsonweah/rawgo/primitives/stm v0.2.0
	github.com/ericsonweah/rawgo/primitives/tsdb v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/actor => ../../primitives/actor
	github.com/ericsonweah/rawgo/primitives/geo => ../../primitives/geo
	github.com/ericsonweah/rawgo/primitives/processmine => ../../primitives/processmine
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sketch => ../../primitives/sketch
	github.com/ericsonweah/rawgo/primitives/stm => ../../primitives/stm
	github.com/ericsonweah/rawgo/primitives/tsdb => ../../primitives/tsdb
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
