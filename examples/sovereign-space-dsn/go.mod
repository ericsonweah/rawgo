module rawgo.local/examples/sovereign-space-dsn

go 1.27

require (
	rawgo.local/primitives/bft v0.1.0
	rawgo.local/primitives/control v0.1.0
	rawgo.local/primitives/dsp v0.1.0
	rawgo.local/primitives/fountain v0.1.0
	rawgo.local/primitives/netcalc v0.1.0
	rawgo.local/primitives/ode v0.1.0
	rawgo.local/primitives/pqc v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/bft => ../../primitives/bft
	rawgo.local/primitives/control => ../../primitives/control
	rawgo.local/primitives/dsp => ../../primitives/dsp
	rawgo.local/primitives/fountain => ../../primitives/fountain
	rawgo.local/primitives/netcalc => ../../primitives/netcalc
	rawgo.local/primitives/ode => ../../primitives/ode
	rawgo.local/primitives/pqc => ../../primitives/pqc
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
