module github.com/ericsonweah/rawgo/examples/sovereign-quantum-lab

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/cas v0.1.0
	github.com/ericsonweah/rawgo/primitives/egraph v0.3.1
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.1
	github.com/ericsonweah/rawgo/primitives/ode v0.1.0
	github.com/ericsonweah/rawgo/primitives/ot v0.2.0
	github.com/ericsonweah/rawgo/primitives/quantum v0.1.0
	github.com/ericsonweah/rawgo/primitives/tda v0.3.1
)

replace (
	github.com/ericsonweah/rawgo/primitives/cas => ../../primitives/cas
	github.com/ericsonweah/rawgo/primitives/egraph => ../../primitives/egraph
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/ode => ../../primitives/ode
	github.com/ericsonweah/rawgo/primitives/ot => ../../primitives/ot
	github.com/ericsonweah/rawgo/primitives/quantum => ../../primitives/quantum
	github.com/ericsonweah/rawgo/primitives/tda => ../../primitives/tda
)
