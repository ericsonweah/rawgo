module github.com/ericsonweah/rawgo/examples/sovereign-sylvester-gentzen

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/cdcl v0.2.0
	github.com/ericsonweah/rawgo/primitives/control v0.3.0
	github.com/ericsonweah/rawgo/primitives/gentzen v0.10.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/lyapunov v0.1.0
	github.com/ericsonweah/rawgo/primitives/riccati v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/smt v0.3.0
	github.com/ericsonweah/rawgo/primitives/sylvester v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/cdcl => ../../primitives/cdcl
	github.com/ericsonweah/rawgo/primitives/control => ../../primitives/control
	github.com/ericsonweah/rawgo/primitives/gentzen => ../../primitives/gentzen
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/lyapunov => ../../primitives/lyapunov
	github.com/ericsonweah/rawgo/primitives/riccati => ../../primitives/riccati
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/smt => ../../primitives/smt
	github.com/ericsonweah/rawgo/primitives/sylvester => ../../primitives/sylvester
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
