module github.com/ericsonweah/rawgo/examples/sovereign-smt-dpllt

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/bdd v0.0.0
	github.com/ericsonweah/rawgo/primitives/cdcl v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/pdr v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/smt v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/bdd => ../../primitives/bdd
	github.com/ericsonweah/rawgo/primitives/cdcl => ../../primitives/cdcl
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/pdr => ../../primitives/pdr
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/smt => ../../primitives/smt
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
