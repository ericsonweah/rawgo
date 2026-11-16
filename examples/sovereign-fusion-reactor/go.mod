module github.com/ericsonweah/rawgo/examples/sovereign-fusion-reactor

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/control v0.3.0
	github.com/ericsonweah/rawgo/primitives/dsp v0.1.0
	github.com/ericsonweah/rawgo/primitives/mtl v0.2.0
	github.com/ericsonweah/rawgo/primitives/ode v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/tda v0.3.0
	github.com/ericsonweah/rawgo/primitives/vass v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/control => ../../primitives/control
	github.com/ericsonweah/rawgo/primitives/dsp => ../../primitives/dsp
	github.com/ericsonweah/rawgo/primitives/mtl => ../../primitives/mtl
	github.com/ericsonweah/rawgo/primitives/ode => ../../primitives/ode
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tda => ../../primitives/tda
	github.com/ericsonweah/rawgo/primitives/vass => ../../primitives/vass
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
