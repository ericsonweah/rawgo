module rawgo.local/examples/sovereign-fusion-reactor

go 1.27

require (
	rawgo.local/primitives/control v0.0.0
	rawgo.local/primitives/dsp v0.0.0
	rawgo.local/primitives/mtl v0.0.0
	rawgo.local/primitives/ode v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tda v0.0.0
	rawgo.local/primitives/vass v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/control => ../../primitives/control
	rawgo.local/primitives/dsp => ../../primitives/dsp
	rawgo.local/primitives/mtl => ../../primitives/mtl
	rawgo.local/primitives/ode => ../../primitives/ode
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tda => ../../primitives/tda
	rawgo.local/primitives/vass => ../../primitives/vass
	rawgo.local/primitives/view => ../../primitives/view
)
