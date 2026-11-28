module github.com/ericsonweah/rawgo/examples/sovereign-space-dsn

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/bft v0.2.1
	github.com/ericsonweah/rawgo/primitives/control v0.3.1
	github.com/ericsonweah/rawgo/primitives/dsp v0.1.0
	github.com/ericsonweah/rawgo/primitives/fountain v0.2.0
	github.com/ericsonweah/rawgo/primitives/netcalc v0.2.0
	github.com/ericsonweah/rawgo/primitives/ode v0.1.0
	github.com/ericsonweah/rawgo/primitives/pqc v0.2.1
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/bft => ../../primitives/bft
	github.com/ericsonweah/rawgo/primitives/control => ../../primitives/control
	github.com/ericsonweah/rawgo/primitives/dsp => ../../primitives/dsp
	github.com/ericsonweah/rawgo/primitives/fountain => ../../primitives/fountain
	github.com/ericsonweah/rawgo/primitives/netcalc => ../../primitives/netcalc
	github.com/ericsonweah/rawgo/primitives/ode => ../../primitives/ode
	github.com/ericsonweah/rawgo/primitives/pqc => ../../primitives/pqc
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
