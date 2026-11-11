module rawgo.local/examples/sovereign-lyapunov-flight

go 1.27

require (
	rawgo.local/primitives/control v0.0.0
	rawgo.local/primitives/kalmansmooth v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/lyapunov v0.0.0
	rawgo.local/primitives/mincostflow v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/control => ../../primitives/control
	rawgo.local/primitives/kalmansmooth => ../../primitives/kalmansmooth
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/lyapunov => ../../primitives/lyapunov
	rawgo.local/primitives/mincostflow => ../../primitives/mincostflow
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
