module rawgo.local/examples/sovereign-quantum-lab

go 1.27

require (
	rawgo.local/primitives/cas v0.1.0
	rawgo.local/primitives/egraph v0.1.0
	rawgo.local/primitives/nexosjs v0.2.0
	rawgo.local/primitives/ode v0.1.0
	rawgo.local/primitives/ot v0.1.0
	rawgo.local/primitives/quantum v0.1.0
	rawgo.local/primitives/tda v0.1.0
)

replace (
	rawgo.local/primitives/cas => ../../primitives/cas
	rawgo.local/primitives/egraph => ../../primitives/egraph
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/ode => ../../primitives/ode
	rawgo.local/primitives/ot => ../../primitives/ot
	rawgo.local/primitives/quantum => ../../primitives/quantum
	rawgo.local/primitives/tda => ../../primitives/tda
)
