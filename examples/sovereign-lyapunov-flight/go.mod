module github.com/ericsonweah/rawgo/examples/sovereign-lyapunov-flight

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/control v0.3.1
	github.com/ericsonweah/rawgo/primitives/kalmansmooth v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/lyapunov v0.1.0
	github.com/ericsonweah/rawgo/primitives/mincostflow v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/control => ../../primitives/control
	github.com/ericsonweah/rawgo/primitives/kalmansmooth => ../../primitives/kalmansmooth
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/lyapunov => ../../primitives/lyapunov
	github.com/ericsonweah/rawgo/primitives/mincostflow => ../../primitives/mincostflow
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
