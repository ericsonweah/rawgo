module github.com/ericsonweah/rawgo/examples/sovereign-stoerwagner-mincut

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/gomoryhu v0.1.0
	github.com/ericsonweah/rawgo/primitives/graph v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/mincostflow v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/stoerwagner v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/gomoryhu => ../../primitives/gomoryhu
	github.com/ericsonweah/rawgo/primitives/graph => ../../primitives/graph
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/mincostflow => ../../primitives/mincostflow
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/stoerwagner => ../../primitives/stoerwagner
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
