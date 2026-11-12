module rawgo.local/examples/sovereign-sylvester-gentzen

go 1.27

require (
	rawgo.local/primitives/cdcl v0.0.0
	rawgo.local/primitives/control v0.0.0
	rawgo.local/primitives/gentzen v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/lyapunov v0.0.0
	rawgo.local/primitives/riccati v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/smt v0.0.0
	rawgo.local/primitives/sylvester v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/cdcl => ../../primitives/cdcl
	rawgo.local/primitives/control => ../../primitives/control
	rawgo.local/primitives/gentzen => ../../primitives/gentzen
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/lyapunov => ../../primitives/lyapunov
	rawgo.local/primitives/riccati => ../../primitives/riccati
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/smt => ../../primitives/smt
	rawgo.local/primitives/sylvester => ../../primitives/sylvester
	rawgo.local/primitives/view => ../../primitives/view
)
