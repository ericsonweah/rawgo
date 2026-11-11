module rawgo.local/examples/sovereign-dmd-koopman

go 1.27

require (
	rawgo.local/primitives/dmd v0.0.0
	rawgo.local/primitives/dsp v0.0.0
	rawgo.local/primitives/lbm v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/lyapunov v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/dmd => ../../primitives/dmd
	rawgo.local/primitives/dsp => ../../primitives/dsp
	rawgo.local/primitives/lbm => ../../primitives/lbm
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/lyapunov => ../../primitives/lyapunov
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
