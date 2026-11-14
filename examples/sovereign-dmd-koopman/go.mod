module github.com/ericsonweah/rawgo/examples/sovereign-dmd-koopman

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/dmd v0.0.0
	github.com/ericsonweah/rawgo/primitives/dsp v0.0.0
	github.com/ericsonweah/rawgo/primitives/lbm v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/lyapunov v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/dmd => ../../primitives/dmd
	github.com/ericsonweah/rawgo/primitives/dsp => ../../primitives/dsp
	github.com/ericsonweah/rawgo/primitives/lbm => ../../primitives/lbm
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/lyapunov => ../../primitives/lyapunov
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
